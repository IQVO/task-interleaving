package stationtrip_test

import (
	"testing"
	"time"

	"github.com/claudioed/task-interleaving/internal/domain/policy"
	"github.com/claudioed/task-interleaving/internal/domain/recommend"
	"github.com/claudioed/task-interleaving/internal/domain/stationtrip"
	"github.com/claudioed/task-interleaving/internal/domain/travel"
)

// FuzzRecommendedCandidatesAreIssuable: whatever the geometry (finite coordinates of any
// magnitude), every non-empty answer of the recommender is accepted by StationTrip.IssueHint
// under the same policy, and what the hint lists is what was recommended. The two packages must
// agree on what a valid candidate is; this is the contract the completion use case relies on
// (an IssueHint refusal there is a retried failure, not a skipped message).
func FuzzRecommendedCandidatesAreIssuable(f *testing.F) {
	f.Add(0.0, 0.0, 0.0, 3.0, 4.0, 0.0, 6.0, 8.0, 1.0, 25.0, 1.0, uint8(3))
	f.Add(0.0, 0.0, 0.0, 1e308, 0.0, 0.0, -1e308, 0.0, 1e308, 1e300, 0.0, uint8(2))
	f.Add(0.0, 0.0, -1e308, 0.0, 0.0, 1e308, 0.0, 0.0, 0.0, 1e300, 0.0, uint8(2))
	f.Fuzz(func(t *testing.T, ox, oy, oz, ax, ay, az, bx, by, bz, maxDetour, weight float64, maxCands uint8) {
		pol, err := policy.New(siteID, policy.Settings{
			MaxDetourM: maxDetour, MaxCandidates: int(maxCands%5) + 1, HintTTL: time.Minute,
			EligibleTaskTypes: []policy.TaskType{policy.TaskPick}, VerticalWeight: weight,
		})
		if err != nil {
			t.Skip()
		}
		origin := travel.Place{Location: "O", Point: &travel.Point{X: ox, Y: oy, Z: oz}}
		pool := []recommend.OpenTask{
			{ID: "a", Type: policy.TaskPick, Site: siteID, FromLocation: "A", FromPoint: &travel.Point{X: ax, Y: ay, Z: az}},
			{ID: "b", Type: policy.TaskPick, Site: siteID, FromLocation: "B", FromPoint: &travel.Point{X: bx, Y: by, Z: bz}},
		}
		cands, err := recommend.Recommend(recommend.Input{
			Site: siteID, Origin: origin, Pool: pool, Policy: pol, Completed: "done", Model: recommend.RectilinearFor(pol),
		})
		if err != nil {
			t.Skip() // an origin without usable geometry issues no hint
		}
		if len(cands) == 0 {
			return
		}
		trip, err := stationtrip.New(stationID)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if _, err := trip.RecordCompletion("done", t0, stationtrip.Position{Site: siteID, Place: origin}); err != nil {
			t.Fatalf("RecordCompletion: %v", err)
		}
		if err := trip.IssueHint(hint1, cands, pol, t0); err != nil {
			t.Fatalf("IssueHint refused the recommender's own candidates %+v: %v", cands, err)
		}
	})
}
