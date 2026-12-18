package recommend_test

import (
	"math"
	"testing"

	"github.com/claudioed/task-interleaving/internal/domain/policy"
	"github.com/claudioed/task-interleaving/internal/domain/recommend"
)

// An infinite vertical gap at vertical weight 0 makes the model answer NaN (0 * +Inf). NaN
// compares false with the bound, so it used to pass as "within the detour" and was ranked
// first; StationTrip.IssueHint then refused the candidate and the completion was retried.
func TestRecommendNeverRanksANaNDetour(t *testing.T) {
	in := input(t,
		task("far", policy.TaskPick, 10, 10, 1e308),
		task("near", policy.TaskPick, 11, 10, 1),
	)
	in.Origin.Point.Z = -1e308
	p := testPolicy(t, 1e300, 3, 0)
	in.Policy, in.Model = p, recommend.RectilinearFor(p)

	for _, c := range run(t, in) {
		if math.IsNaN(c.DetourM) {
			t.Fatalf("a NaN detour was ranked: %+v", c)
		}
	}
}
