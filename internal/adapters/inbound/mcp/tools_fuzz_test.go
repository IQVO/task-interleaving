package mcp

import (
	"context"
	"strings"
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

// fuzzDeps are the four read use cases over in-memory repositories holding one policy
// (SITE-1) and one station (STN-07) with an Active hint (hint-1), so a mutated argument can
// reach the success path as well as every rejection.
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
		GetHint: &usecases.GetHint{Trips: trips}, GetStation: &usecases.GetStation{Trips: trips},
	}
}

// FuzzReadToolArguments: whatever a model sends as tool arguments, no read tool panics and no
// failure is the generic internal error: with healthy repositories every failure is a typed
// rejection (invalid id / cursor / limit / state, or not found).
func FuzzReadToolArguments(f *testing.F) {
	f.Add("SITE-1", "STN-07", "hint-1", "Active", "", 0)
	f.Add("SITE-1", "STN-07", "hint-1", "", "aGludC0x", 1)
	f.Add("", "", "", "Bogus", "!!", -1)
	f.Add("a/b", " ", "hint-", "active", "====", 501)
	deps := fuzzDeps(f)
	f.Fuzz(func(t *testing.T, site, station, hint, state, cursor string, limit int) {
		ctx := context.Background()
		calls := map[string]func() error{
			"get_site_policy": func() error { _, err := deps.getSitePolicy(ctx, siteInput{SiteID: site}); return err },
			"get_hint":        func() error { _, err := deps.getHint(ctx, hintIDInput{HintID: hint}); return err },
			"get_station":     func() error { _, err := deps.getStation(ctx, stationInput{StationID: station}); return err },
			"list_hints": func() error {
				_, err := deps.listHints(ctx, listHintsInput{StationID: station, SiteID: site, State: state, Limit: limit, Cursor: cursor})
				return err
			},
		}
		for name, call := range calls {
			if err := call(); err != nil && strings.HasPrefix(err.Error(), "internal-error") {
				t.Fatalf("%s failed with the generic internal error for site %q station %q hint %q state %q cursor %q limit %d", name, site, station, hint, state, cursor, limit)
			}
		}
	})
}

// FuzzParsePolicyURI: any string either parses to the single non-empty siteId after the
// warehouse://task-interleaving/policies/ prefix, or is rejected; a well-formed URI round-trips.
func FuzzParsePolicyURI(f *testing.F) {
	const prefix = "warehouse://task-interleaving/policies/"
	for _, s := range []string{prefix + "SITE-1", prefix, prefix + "a/b", "", "warehouse://other/policies/x", prefix + "%2F", prefix + "SITE 1"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, uri string) {
		site, err := parsePolicyURI(uri)
		if err != nil {
			if site != "" {
				t.Fatalf("parsePolicyURI(%q) = %q with an error %v", uri, site, err)
			}
			return
		}
		if site == "" || strings.Contains(site, "/") || uri != prefix+site {
			t.Fatalf("parsePolicyURI(%q) accepted site %q", uri, site)
		}
	})
}
