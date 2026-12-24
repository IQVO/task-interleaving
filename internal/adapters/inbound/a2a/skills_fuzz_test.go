package a2a

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/claudioed/task-interleaving/internal/adapters/outbound/memory"
	"github.com/claudioed/task-interleaving/internal/application/repository"
	"github.com/claudioed/task-interleaving/internal/application/usecases"
	"github.com/claudioed/task-interleaving/internal/domain/policy"
	"github.com/claudioed/task-interleaving/internal/domain/recommend"
	"github.com/claudioed/task-interleaving/internal/domain/stationtrip"
	"github.com/claudioed/task-interleaving/internal/domain/travel"
)

// fuzzDeps: the read use cases over in-memory repositories holding one policy (SITE-1) and one
// station (STN-07) with an Active hint, so mutated arguments reach the success paths too.
func fuzzDeps(t testing.TB) Deps {
	t.Helper()
	ctx := context.Background()
	at := time.Date(2026, 10, 17, 9, 0, 0, 0, time.UTC)
	policies, trips := memory.NewPolicyRepo(), memory.NewStationTripRepo()
	pol, err := policy.New("SITE-1", policy.Settings{
		MaxDetourM: 25, MaxCandidates: 3, HintTTL: time.Minute, EligibleTaskTypes: []policy.TaskType{policy.TaskPick}, VerticalWeight: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := policies.Save(ctx, repository.PolicyRecord{Policy: pol, DeclaredAt: at}, 0); err != nil {
		t.Fatal(err)
	}
	trip, err := stationtrip.New("STN-07")
	if err != nil {
		t.Fatal(err)
	}
	pos := stationtrip.Position{Site: "SITE-1", Place: travel.Place{Location: "A-01", Point: &travel.Point{X: 1, Y: 2, Z: 3}}}
	if _, err := trip.RecordCompletion("task-1", at, pos); err != nil {
		t.Fatal(err)
	}
	cands := []recommend.Candidate{{Rank: 1, TaskID: "task-2", TaskType: policy.TaskPick, Location: "B-01", DetourM: 4}}
	if err := trip.IssueHint("hint-1", cands, pol, at); err != nil {
		t.Fatal(err)
	}
	trip.ClearDomainEvents()
	if err := trips.Save(ctx, trip, 0); err != nil {
		t.Fatal(err)
	}
	return Deps{
		GetPolicy: &usecases.GetPolicy{Policies: policies}, ListHints: &usecases.ListHints{Trips: trips},
		GetStation: &usecases.GetStation{Trips: trips},
	}
}

// FuzzSkillArguments: the raw `arguments` of a skill request never panic a skill. With healthy
// repositories the outcome is an answer or a 400 / 404 problem, never the 500 internal-error one.
func FuzzSkillArguments(f *testing.F) {
	for _, s := range []string{
		`{"stationId":"STN-07"}`, `{"siteId":"SITE-1"}`, `{"siteId":"SITE-1","limit":5}`, `{"siteId":"SITE-1","limit":0}`,
		`{"siteId":"SITE-1","limit":null}`, `{"siteId":"SITE-1","extra":1}`, ``, `null`, `[]`, `{"stationId":" "}`,
		`{"siteId":"SITE-1","limit":1e999}`, `{"siteId":"a/b"}`,
	} {
		f.Add([]byte(s))
	}
	deps := fuzzDeps(f)
	f.Fuzz(func(t *testing.T, raw []byte) {
		ctx := context.Background()
		if _, p := deps.stationHintStatus(ctx, raw); p != nil && p.Status != http.StatusBadRequest && p.Status != http.StatusNotFound {
			t.Fatalf("station_hint_status(%q) = problem %+v", raw, p)
		}
		if _, p := deps.siteInterleavingOverview(ctx, raw); p != nil && p.Status != http.StatusBadRequest && p.Status != http.StatusNotFound {
			t.Fatalf("site_interleaving_overview(%q) = problem %+v", raw, p)
		}
	})
}
