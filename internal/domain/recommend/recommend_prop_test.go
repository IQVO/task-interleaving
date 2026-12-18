package recommend_test

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/task-interleaving/internal/domain/policy"
	"github.com/claudioed/task-interleaving/internal/domain/recommend"
	"github.com/claudioed/task-interleaving/internal/domain/travel"
)

var propTypes = []policy.TaskType{
	policy.TaskPick, policy.TaskPack, policy.TaskRebin, policy.TaskSlam, policy.TaskRelocate, policy.TaskReplenish,
}

func propPolicy(t *rapid.T) policy.Policy {
	p, err := policy.New(site, policy.Settings{
		MaxDetourM:        float64(rapid.IntRange(1, 60).Draw(t, "maxDetour")),
		MaxCandidates:     rapid.IntRange(1, 5).Draw(t, "maxCandidates"),
		HintTTL:           time.Minute,
		EligibleTaskTypes: rapid.SliceOfNDistinct(rapid.SampledFrom(propTypes), 1, 5, func(tt policy.TaskType) policy.TaskType { return tt }).Draw(t, "eligible"),
		VerticalWeight:    float64(rapid.IntRange(0, 3).Draw(t, "weight")),
	})
	if err != nil {
		t.Fatalf("policy: %v", err)
	}
	return p
}

// propPool draws an open-task pool on a small integer grid (so detours tie often). With
// distinctIDs every task id is unique, as in the real pool (keyed by task id).
func propPool(t *rapid.T, distinctIDs bool) []recommend.OpenTask {
	n := rapid.IntRange(0, 14).Draw(t, "poolSize")
	pool := make([]recommend.OpenTask, n)
	for i := range pool {
		id := rapid.IntRange(0, 9).Draw(t, "id")
		if distinctIDs {
			id = i
		}
		var pt *travel.Point
		if rapid.IntRange(0, 5).Draw(t, "geometry") != 0 {
			pt = &travel.Point{X: float64(rapid.IntRange(0, 12).Draw(t, "x")), Y: float64(rapid.IntRange(0, 12).Draw(t, "y")), Z: float64(rapid.IntRange(0, 3).Draw(t, "z"))}
		}
		pool[i] = recommend.OpenTask{
			ID: recommend.TaskID(fmt.Sprintf("t-%d", id)), Type: rapid.SampledFrom(propTypes).Draw(t, "type"),
			Site:         rapid.SampledFrom([]policy.SiteID{site, site, site, "SITE-2"}).Draw(t, "site"),
			FromLocation: fmt.Sprintf("L-%d", i), FromPoint: pt, ToLocation: "END",
		}
	}
	return pool
}

func propInput(t *rapid.T, distinctIDs bool) recommend.Input {
	p := propPolicy(t)
	return recommend.Input{
		Site:      site,
		Origin:    travel.Place{Location: "O", Point: &travel.Point{X: float64(rapid.IntRange(0, 12).Draw(t, "ox")), Y: float64(rapid.IntRange(0, 12).Draw(t, "oy")), Z: float64(rapid.IntRange(0, 3).Draw(t, "oz"))}},
		Pool:      propPool(t, distinctIDs),
		Policy:    p,
		Completed: recommend.TaskID(fmt.Sprintf("t-%d", rapid.IntRange(0, 9).Draw(t, "completed"))),
		Model:     recommend.RectilinearFor(p),
	}
}

type propPair struct {
	id recommend.TaskID
	d  float64
}

// propOracle recomputes the documented selection with a different algorithm: the best detour
// per task id, sorted by detour then id, cut to MaxCandidates.
func propOracle(in recommend.Input) []propPair {
	best := map[recommend.TaskID]float64{}
	for _, task := range in.Pool {
		if task.Site != in.Site || !in.Policy.Eligible(task.Type) || task.ID == in.Completed {
			continue
		}
		d, ok := in.Model.Distance(in.Origin, travel.Place{Location: task.FromLocation, Point: task.FromPoint})
		if !ok || d > in.Policy.MaxDetourM() {
			continue
		}
		if old, seen := best[task.ID]; !seen || d < old {
			best[task.ID] = d
		}
	}
	out := make([]propPair, 0, len(best))
	for id, d := range best {
		out = append(out, propPair{id, d})
	}
	slices.SortFunc(out, func(a, b propPair) int { return cmp.Or(cmp.Compare(a.d, b.d), cmp.Compare(a.id, b.id)) })
	return out[:min(len(out), in.Policy.MaxCandidates())]
}

// TestRecommendMatchesOracleProp: the ranked candidates are exactly the eligible, same-site,
// geometry-known, within-detour tasks other than the completed one, one per task id, ordered by
// detour then id, cut to MaxCandidates, ranked 1..n; each candidate carries its own type and
// location.
func TestRecommendMatchesOracleProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		in := propInput(t, false)
		got, err := recommend.Recommend(in)
		if err != nil {
			t.Fatalf("Recommend: %v", err)
		}
		want := propOracle(in)
		if len(got) != len(want) {
			t.Fatalf("got %d candidates %+v, want %v", len(got), got, want)
		}
		for i, c := range got {
			if c.Rank != i+1 || c.TaskID != want[i].id || c.DetourM != want[i].d {
				t.Fatalf("candidate %d = %+v, want %v", i, c, want[i])
			}
			if !in.Policy.Eligible(c.TaskType) || c.DetourM < 0 || c.DetourM > in.Policy.MaxDetourM() || math.IsNaN(c.DetourM) {
				t.Fatalf("candidate %+v breaks the policy", c)
			}
		}
	})
}

// TestRecommendIgnoresPoolOrderProp: the pool order never changes the answer (task ids are
// unique in the real pool, so the drawn pool has unique ids).
func TestRecommendIgnoresPoolOrderProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		in := propInput(t, true)
		want, err := recommend.Recommend(in)
		if err != nil {
			t.Fatalf("Recommend: %v", err)
		}
		shuffled := rapid.Permutation(in.Pool).Draw(t, "shuffled")
		in.Pool = shuffled
		got, err := recommend.Recommend(in)
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("shuffled pool: %+v %v, want %+v", got, err, want)
		}
	})
}

// TestRecommendCandidateLimitIsAPrefixProp: raising MaxCandidates only appends: the shorter list
// is a prefix of the longer one.
func TestRecommendCandidateLimitIsAPrefixProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		in := propInput(t, true)
		small, err := recommend.Recommend(in)
		if err != nil {
			t.Fatalf("Recommend: %v", err)
		}
		s := in.Policy.Settings()
		s.MaxCandidates = min(5, s.MaxCandidates+rapid.IntRange(0, 4).Draw(t, "more"))
		bigger, err := policy.New(site, s)
		if err != nil {
			t.Fatalf("policy: %v", err)
		}
		in.Policy = bigger
		big, err := recommend.Recommend(in)
		if err != nil || len(big) < len(small) || !slices.Equal(big[:len(small)], small) {
			t.Fatalf("limit %d: %+v %v is not an extension of %+v", s.MaxCandidates, big, err, small)
		}
	})
}

// TestRecommendPreconditionsProp: no model and an origin without geometry are refused with their
// own error, whatever the pool.
func TestRecommendPreconditionsProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		in := propInput(t, false)
		noModel := in
		noModel.Model = nil
		if got, err := recommend.Recommend(noModel); !errors.Is(err, recommend.ErrNoModel) || got != nil {
			t.Fatalf("no model: %+v %v", got, err)
		}
		in.Origin = travel.Place{Location: "O", Point: rapid.SampledFrom([]*travel.Point{nil, {X: math.NaN()}, {Y: math.Inf(1)}, {Z: math.Inf(-1)}}).Draw(t, "origin")}
		if got, err := recommend.Recommend(in); !errors.Is(err, recommend.ErrOriginUnknown) || got != nil {
			t.Fatalf("unknown origin: %+v %v", got, err)
		}
	})
}
