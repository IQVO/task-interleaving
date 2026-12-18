package usecases_test

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/task-interleaving/internal/adapters/outbound/memory"
	"github.com/claudioed/task-interleaving/internal/application/repository"
	"github.com/claudioed/task-interleaving/internal/application/usecases"
	"github.com/claudioed/task-interleaving/internal/domain/policy"
	"github.com/claudioed/task-interleaving/internal/domain/recommend"
	"github.com/claudioed/task-interleaving/internal/domain/stationtrip"
	"github.com/claudioed/task-interleaving/internal/domain/travel"
)

// propHint is what the oracle knows about one issued hint.
type propHint struct {
	id       string
	station  string
	site     string
	issuedAt time.Time
	state    stationtrip.HintState
}

// seedHints issues hints to a few stations of two sites through the repository, the way the
// completion use case does (load, complete, issue, save guarded by the loaded version), and
// returns the oracle: every hint with its final state (the newest of a station is Active, the
// earlier ones Superseded).
func seedHints(t *rapid.T, trips *memory.StationTripRepo) []propHint {
	var all []propHint
	n := 0
	for s := range rapid.IntRange(1, 6).Draw(t, "stations") {
		site := policy.SiteID(rapid.SampledFrom([]string{"SITE-1", "SITE-2"}).Draw(t, "site"))
		station := stationtrip.StationID(fmt.Sprintf("STN-%d", s))
		pol, err := policy.New(site, policy.Settings{MaxDetourM: 50, MaxCandidates: 2, HintTTL: time.Hour, EligibleTaskTypes: []policy.TaskType{policy.TaskPick}, VerticalWeight: 1})
		if err != nil {
			t.Fatalf("policy: %v", err)
		}
		var mine []int
		for round := range rapid.IntRange(1, 3).Draw(t, "rounds") {
			trip, loaded := loadOrNew(t, trips, station)
			at := t0.Add(time.Duration(round+1) * time.Hour)
			pos := stationtrip.Position{Site: site, Place: travel.Place{Location: "A", Point: &travel.Point{}}}
			if _, err := trip.RecordCompletion(recommend.TaskID(fmt.Sprintf("task-%d", round)), at, pos); err != nil {
				t.Fatalf("RecordCompletion: %v", err)
			}
			// few distinct issue instants and unordered ids, so the id tie-break is exercised
			issued := t0.Add(time.Duration(rapid.IntRange(0, 4).Draw(t, "issuedMin")) * time.Minute)
			n++
			id := stationtrip.HintID(fmt.Sprintf("hint-%03d", n*7919%1000)) // unique, in no particular order
			cands := []recommend.Candidate{{Rank: 1, TaskID: "c-1", TaskType: policy.TaskPick, Location: "B", DetourM: 5}}
			if err := trip.IssueHint(id, cands, pol, issued); err != nil {
				t.Fatalf("IssueHint: %v", err)
			}
			trip.ClearDomainEvents()
			if err := trips.Save(bg, trip, loaded); err != nil {
				t.Fatalf("Save(%s): %v", station, err)
			}
			mine = append(mine, len(all))
			all = append(all, propHint{id: string(id), station: string(station), site: string(site), issuedAt: issued.UTC(), state: stationtrip.StateSuperseded})
		}
		all[mine[len(mine)-1]].state = stationtrip.StateActive
	}
	return all
}

func loadOrNew(t *rapid.T, trips *memory.StationTripRepo, id stationtrip.StationID) (*stationtrip.StationTrip, int64) {
	trip, err := trips.Get(bg, id)
	if errors.Is(err, repository.ErrStationNotFound) {
		fresh, nerr := stationtrip.New(id)
		if nerr != nil {
			t.Fatalf("New: %v", nerr)
		}
		return fresh, 0
	}
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	return trip, trip.Version()
}

func (h propHint) matches(q usecases.ListHintsQuery) bool {
	return (q.StationID == "" || q.StationID == h.station) && (q.SiteID == "" || q.SiteID == h.site) &&
		(q.State == "" || stationtrip.HintState(q.State) == h.state)
}

// expectedHints is the oracle: the ids of the hints matching the filter, newest first.
func expectedHints(all []propHint, q usecases.ListHintsQuery) []string {
	matching := slices.DeleteFunc(slices.Clone(all), func(h propHint) bool { return !h.matches(q) })
	slices.SortFunc(matching, func(a, b propHint) int { return cmp.Or(b.issuedAt.Compare(a.issuedAt), strings.Compare(b.id, a.id)) })
	var ids []string
	for _, h := range matching {
		ids = append(ids, h.id)
	}
	return ids
}

// walkPages follows NextCursor from the first page to the last and returns every id in order,
// checking each page against the limit and the "cursor iff more items" rule.
func walkPages(t *rapid.T, uc *usecases.ListHints, q usecases.ListHintsQuery, want []string, maxPages int) []string {
	pageSize := q.Limit
	if pageSize == 0 {
		pageSize = usecases.DefaultListLimit
	}
	var got []string
	for pages := 0; pages <= maxPages; pages++ {
		page, err := uc.Handle(bg, q)
		if err != nil {
			t.Fatalf("Handle(%+v) = %v", q, err)
		}
		if len(page.Items) > pageSize {
			t.Fatalf("page of %d items, limit %d", len(page.Items), pageSize)
		}
		for _, rec := range page.Items {
			got = append(got, string(rec.Hint.ID))
		}
		if more := len(got) < len(want); more != (page.NextCursor != "") {
			t.Fatalf("after %d of %d items NextCursor = %q", len(got), len(want), page.NextCursor)
		}
		if page.NextCursor == "" {
			return got
		}
		q.Cursor = page.NextCursor
	}
	t.Fatalf("still paging after %d pages", maxPages)
	return nil
}

// TestListHintsPaginationProp: walking the pages of any filter and page size yields exactly the
// matching hints, newest first (issued-at then id, descending), each once; no page is longer
// than the limit; a next cursor is returned exactly when more hints follow.
func TestListHintsPaginationProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		trips := memory.NewStationTripRepo()
		all := seedHints(t, trips)
		q := usecases.ListHintsQuery{
			StationID: rapid.SampledFrom([]string{"", "", "STN-0", "STN-1", "STN-2"}).Draw(t, "station"),
			SiteID:    rapid.SampledFrom([]string{"", "", "SITE-1", "SITE-2"}).Draw(t, "site"),
			State:     rapid.SampledFrom([]string{"", "", "Active", "Superseded", "Consumed"}).Draw(t, "state"),
			Limit:     rapid.IntRange(0, 7).Draw(t, "limit"),
		}
		want := expectedHints(all, q)
		if got := walkPages(t, &usecases.ListHints{Trips: trips}, q, want, len(all)+1); !slices.Equal(got, want) {
			t.Fatalf("pages gave %v, want %v", got, want)
		}
	})
}

// TestCursorRoundTripProp: a key survives EncodeCursor/DecodeCursor, the cursor is URL-safe, and
// DecodeCursor never accepts a cursor that decodes to nothing.
func TestCursorRoundTripProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		key := rapid.String().Draw(t, "key")
		c := usecases.EncodeCursor(key)
		got, err := usecases.DecodeCursor(c)
		switch {
		case key == "":
			if c != "" || err != nil || got != "" {
				t.Fatalf("empty key: cursor %q, %q, %v", c, got, err)
			}
		case err != nil || got != key:
			t.Fatalf("DecodeCursor(EncodeCursor(%q)) = %q, %v", key, got, err)
		case strings.ContainsAny(c, "+/= \n"):
			t.Fatalf("cursor %q is not URL-safe", c)
		}
	})
}

// FuzzDecodeCursor: any string either is rejected with ErrInvalidCursor or decodes to a key that
// re-encodes to a cursor decoding to the same key; it never panics.
func FuzzDecodeCursor(f *testing.F) {
	for _, s := range []string{``, `aGludC0x`, `!!`, `=`, `aGludC0`, "\x00", `____`, `AA`} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, cursor string) {
		key, err := usecases.DecodeCursor(cursor)
		if err != nil {
			if !errors.Is(err, usecases.ErrInvalidCursor) || key != "" {
				t.Fatalf("DecodeCursor(%q) = %q, %v", cursor, key, err)
			}
			return
		}
		if (cursor == "") != (key == "") {
			t.Fatalf("DecodeCursor(%q) = %q", cursor, key)
		}
		if again, err := usecases.DecodeCursor(usecases.EncodeCursor(key)); err != nil || again != key {
			t.Fatalf("key %q does not survive a re-encode: %q, %v", key, again, err)
		}
	})
}
