package stationtrip_test

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"

	"pgregory.net/rapid"

	"github.com/claudioed/task-interleaving/internal/domain/policy"
	"github.com/claudioed/task-interleaving/internal/domain/recommend"
	"github.com/claudioed/task-interleaving/internal/domain/stationtrip"
	"github.com/claudioed/task-interleaving/internal/domain/travel"
)

const propOtherSite policy.SiteID = "SITE-2"

var propAllTypes = []policy.TaskType{
	policy.TaskPick, policy.TaskPack, policy.TaskRebin, policy.TaskSlam, policy.TaskRelocate, policy.TaskReplenish,
}

// propHint is the model of the most recent hint.
type propHint struct {
	id        stationtrip.HintID
	state     stationtrip.HintState
	issuedAt  time.Time
	expiresAt time.Time
	cands     []recommend.Candidate
	consumed  recommend.TaskID
}

// tripModel is the oracle of one StationTrip: what the documented rules say its state is
// after each accepted or refused action.
type tripModel struct {
	trip *stationtrip.StationTrip
	pol  policy.Policy
	// polOther has the same settings as pol but belongs to another site.
	polOther policy.Policy

	hasPos   bool
	pos      stationtrip.Position
	lastAt   time.Time
	lastTask recommend.TaskID
	version  int64
	hint     *propHint
	events   []string
	seq      int
}

func propMinutes(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }

// complete drives RecordCompletion: at most ONE fault per call, so the expected error does not
// depend on the order the aggregate checks its inputs in.
func (m *tripModel) complete(t *rapid.T) {
	fault := rapid.SampledFrom([]string{"", "", "", "task", "time", "site", "place"}).Draw(t, "fault")
	task := recommend.TaskID(rapid.SampledFrom([]string{"task-1", "task-2", "task-3"}).Draw(t, "task"))
	at := propMinutes(rapid.IntRange(-5, 60).Draw(t, "at"))
	site := rapid.SampledFrom([]policy.SiteID{siteID, siteID, propOtherSite}).Draw(t, "site")
	loc := rapid.SampledFrom([]string{"LOC-A", "LOC-B", "LOC-C"}).Draw(t, "loc")
	var point *travel.Point
	if rapid.Bool().Draw(t, "hasPoint") {
		point = &travel.Point{X: rapid.Float64Range(0, 50).Draw(t, "x"), Y: rapid.Float64Range(0, 50).Draw(t, "y"), Z: 0}
	}
	var want error
	switch fault {
	case "task":
		task, want = rapid.SampledFrom([]recommend.TaskID{"", " ", "\t"}).Draw(t, "badTask"), stationtrip.ErrInvalidTask
	case "time":
		at, want = time.Time{}, stationtrip.ErrInvalidTime
	case "site":
		site, want = rapid.SampledFrom([]policy.SiteID{"", "S 1", "a/b", "S\n"}).Draw(t, "badSite"), stationtrip.ErrInvalidPosition
	case "place":
		loc, want = rapid.SampledFrom([]string{"", " ", "\t\n"}).Draw(t, "badLoc"), stationtrip.ErrInvalidPosition
	}
	pos := stationtrip.Position{Site: site, Place: travel.Place{Location: loc, Point: point}}
	before := m.trip.Snapshot()
	applied, err := m.trip.RecordCompletion(task, at, pos)
	if want != nil {
		if !errors.Is(err, want) || applied {
			t.Fatalf("RecordCompletion(fault %q) = %v, %v; want %v", fault, applied, err, want)
		}
		m.requireUnchanged(t, before)
		return
	}
	if err != nil {
		t.Fatalf("RecordCompletion refused a valid completion: %v", err)
	}
	wantApplied := !m.hasPos || at.After(m.lastAt)
	if applied != wantApplied {
		t.Fatalf("RecordCompletion applied=%v, want %v (last %v, at %v)", applied, wantApplied, m.lastAt, at)
	}
	if !applied {
		m.requireUnchanged(t, before)
		return
	}
	m.hasPos, m.pos, m.lastAt, m.lastTask = true, pos, at.UTC(), task
	m.version++
}

// requireUnchanged: a refused or ignored action changes nothing, not even the pending events.
func (m *tripModel) requireUnchanged(t *rapid.T, before stationtrip.Snapshot) {
	if after := m.trip.Snapshot(); !reflect.DeepEqual(before, after) {
		t.Fatalf("a refused action changed the aggregate:\nbefore %+v\nafter  %+v", before, after)
	}
	if got := m.eventNames(); !slices.Equal(got, m.events) {
		t.Fatalf("a refused action changed the pending events: %v, want %v", got, m.events)
	}
}

func (m *tripModel) eventNames() []string {
	var names []string
	for _, e := range m.trip.DomainEvents() {
		names = append(names, e.EventName())
	}
	return names
}

// drawCandidates builds a candidate set that is valid under pol, then breaks exactly one
// rule when kind names one; it returns the set and the error that rule must produce.
func (m *tripModel) drawCandidates(t *rapid.T, kind string) ([]recommend.Candidate, error) {
	n := rapid.IntRange(2, m.pol.MaxCandidates()).Draw(t, "n")
	if kind == "tooMany" {
		n = m.pol.MaxCandidates() + 1
	}
	eligible := m.pol.EligibleTaskTypes()
	cs := make([]recommend.Candidate, n)
	for i := range cs {
		cs[i] = recommend.Candidate{
			Rank:     i + 1,
			TaskID:   recommend.TaskID(fmt.Sprintf("c-%d", i)),
			TaskType: rapid.SampledFrom(eligible).Draw(t, "type"),
			Location: "LOC-X",
			DetourM:  m.pol.MaxDetourM() * float64(i+1) / float64(n+1),
		}
	}
	switch kind {
	case "empty":
		return nil, stationtrip.ErrNoCandidates
	case "tooMany":
		return cs, stationtrip.ErrTooManyCandidates
	case "dup":
		cs[1].TaskID, cs[1].DetourM = cs[0].TaskID, cs[0].DetourM
		return cs, stationtrip.ErrDuplicateCandidate
	case "rank":
		cs[0].Rank = 2
		return cs, stationtrip.ErrCandidateRanking
	case "order":
		cs[0].DetourM, cs[1].DetourM = cs[1].DetourM, cs[0].DetourM
		return cs, stationtrip.ErrCandidateRanking
	case "type":
		cs[0].TaskType = "UNKNOWN"
		return cs, stationtrip.ErrCandidateNotEligible
	case "detourOver":
		cs[n-1].DetourM = m.pol.MaxDetourM() * 1.5
		return cs, stationtrip.ErrCandidateDetour
	case "detourNeg":
		cs[0].DetourM = -1
		return cs, stationtrip.ErrCandidateDetour
	}
	return cs, nil
}

var propIssueKinds = []string{"", "", "", "", "empty", "tooMany", "dup", "rank", "order", "type", "detourOver", "detourNeg", "badID", "zeroNow", "otherSite"}

func (m *tripModel) issue(t *rapid.T) {
	kind := rapid.SampledFrom(propIssueKinds).Draw(t, "kind")
	cands, want := m.drawCandidates(t, kind)
	m.seq++
	id := stationtrip.HintID(fmt.Sprintf("hint-%d", m.seq))
	now := propMinutes(rapid.IntRange(0, 120).Draw(t, "now"))
	// A policy of the station's own site, unless the draw is the site-mismatch one.
	pol := m.pol
	if m.hasPos && m.pos.Site != pol.SiteID() {
		pol = m.polOther
	}
	switch kind {
	case "badID":
		id, want = stationtrip.HintID(rapid.SampledFrom([]string{"", "hint-", "x-1", "hint- 1", "hint-a/b"}).Draw(t, "badID")), stationtrip.ErrInvalidHintID
	case "zeroNow":
		now, want = time.Time{}, stationtrip.ErrInvalidTime
	case "otherSite":
		pol, want = m.polOther, nil
		if m.hasPos && m.pos.Site != pol.SiteID() {
			want = stationtrip.ErrSiteMismatch
		}
	}
	if !m.hasPos {
		want = stationtrip.ErrNoPosition
	}
	before := m.trip.Snapshot()
	err := m.trip.IssueHint(id, cands, pol, now)
	if want != nil {
		if !errors.Is(err, want) {
			t.Fatalf("IssueHint(kind %q) = %v, want %v", kind, err, want)
		}
		m.requireUnchanged(t, before)
		return
	}
	if err != nil {
		t.Fatalf("IssueHint(kind %q) refused a valid hint: %v", kind, err)
	}
	var superseded stationtrip.HintID
	if m.hint != nil && m.hint.state == stationtrip.StateActive {
		superseded = m.hint.id
	}
	m.hint = &propHint{id: id, state: stationtrip.StateActive, issuedAt: now.UTC(), expiresAt: now.UTC().Add(pol.HintTTL()), cands: cands}
	m.version++
	m.events = append(m.events, "HintIssued")
	m.requireIssuedEvent(t, superseded)
}

func (m *tripModel) requireIssuedEvent(t *rapid.T, superseded stationtrip.HintID) {
	evs := m.trip.DomainEvents()
	ev, ok := evs[len(evs)-1].(stationtrip.HintIssued)
	if !ok {
		t.Fatalf("last event is %T, want HintIssued", evs[len(evs)-1])
	}
	if ev.HintID != m.hint.id || ev.SupersededHintID != superseded || !ev.ExpiresAt.Equal(m.hint.expiresAt) ||
		ev.AfterTask != m.lastTask || ev.Version != m.version || ev.Station != stationID {
		t.Fatalf("HintIssued = %+v, want hint %s superseding %q expiring %v after %s at version %d", ev, m.hint.id, superseded, m.hint.expiresAt, m.lastTask, m.version)
	}
}

func (m *tripModel) claim(t *rapid.T) {
	task := recommend.TaskID(rapid.SampledFrom([]string{"c-0", "c-1", "c-2", "c-3", "other"}).Draw(t, "task"))
	now := propMinutes(rapid.IntRange(-5, 130).Draw(t, "now"))
	want := m.hint != nil && m.hint.state == stationtrip.StateActive &&
		!now.Before(m.hint.issuedAt) && now.Before(m.hint.expiresAt) && m.candidate(task) != nil
	before := m.trip.Snapshot()
	got := m.trip.RecordClaim(task, now)
	if got != want {
		t.Fatalf("RecordClaim(%s, %v) = %v, want %v (hint %+v)", task, now, got, want, m.hint)
	}
	if !got {
		m.requireUnchanged(t, before)
		return
	}
	c := m.candidate(task)
	m.hint.state, m.hint.consumed = stationtrip.StateConsumed, task
	m.version++
	m.events = append(m.events, "HintConsumed")
	evs := m.trip.DomainEvents()
	ev, ok := evs[len(evs)-1].(stationtrip.HintConsumed)
	if !ok || ev.HintID != m.hint.id || ev.TaskID != task || ev.Rank != c.Rank || ev.DetourM != c.DetourM {
		t.Fatalf("last event %#v, want HintConsumed of %s by %s at rank %d", evs[len(evs)-1], m.hint.id, task, c.Rank)
	}
}

func (m *tripModel) candidate(task recommend.TaskID) *recommend.Candidate {
	if m.hint == nil {
		return nil
	}
	for i := range m.hint.cands {
		if m.hint.cands[i].TaskID == task {
			return &m.hint.cands[i]
		}
	}
	return nil
}

func (m *tripModel) expire(t *rapid.T) {
	now := propMinutes(rapid.IntRange(0, 130).Draw(t, "now"))
	want := m.hint != nil && m.hint.state == stationtrip.StateActive && !now.Before(m.hint.expiresAt)
	before := m.trip.Snapshot()
	if got := m.trip.Expire(now); got != want {
		t.Fatalf("Expire(%v) = %v, want %v (hint %+v)", now, got, want, m.hint)
	}
	if !want {
		m.requireUnchanged(t, before)
		return
	}
	m.hint.state = stationtrip.StateExpired
	m.version++
	m.events = append(m.events, "HintExpired")
}

func (m *tripModel) clearEvents(*rapid.T) {
	m.trip.ClearDomainEvents()
	m.events = nil
}

// check holds after every step: the aggregate equals its model, at most one hint is Active, and
// the persisted state always restores to an identical aggregate.
func (m *tripModel) check(t *rapid.T) {
	if m.trip.Version() != m.version {
		t.Fatalf("version = %d, want %d", m.trip.Version(), m.version)
	}
	task, at := m.trip.LastCompleted()
	if task != m.lastTask || !at.Equal(m.lastAt) {
		t.Fatalf("LastCompleted = %s %v, want %s %v", task, at, m.lastTask, m.lastAt)
	}
	pos, ok := m.trip.Position()
	if ok != m.hasPos || (ok && (pos.Site != m.pos.Site || pos.Place.Location != m.pos.Place.Location)) {
		t.Fatalf("Position = %+v %v, want %+v %v", pos, ok, m.pos, m.hasPos)
	}
	if got := m.eventNames(); !slices.Equal(got, m.events) {
		t.Fatalf("events = %v, want %v", got, m.events)
	}
	m.checkHint(t)
	m.checkRestore(t)
}

func (m *tripModel) checkHint(t *rapid.T) {
	h, has := m.trip.Hint()
	if has != (m.hint != nil) {
		t.Fatalf("Hint present = %v, model %v", has, m.hint != nil)
	}
	_, active := m.trip.ActiveHint()
	if !has {
		if active {
			t.Fatal("ActiveHint without a hint")
		}
		return
	}
	if h.ID != m.hint.id || h.State != m.hint.state || !h.IssuedAt.Equal(m.hint.issuedAt) || !h.ExpiresAt.Equal(m.hint.expiresAt) ||
		h.ConsumedTask != m.hint.consumed || !slices.Equal(h.Candidates, m.hint.cands) {
		t.Fatalf("Hint = %+v, model %+v", h, m.hint)
	}
	if active != (h.State == stationtrip.StateActive) {
		t.Fatalf("ActiveHint = %v for a hint in state %s", active, h.State)
	}
	if len(h.Candidates) < 1 || len(h.Candidates) > m.pol.MaxCandidates() || !h.ExpiresAt.After(h.IssuedAt) {
		t.Fatalf("hint %+v breaks its own invariants", h)
	}
}

func (m *tripModel) checkRestore(t *rapid.T) {
	snap := m.trip.Snapshot()
	restored, err := stationtrip.Restore(snap)
	if err != nil {
		t.Fatalf("Restore(Snapshot()) = %v for %+v", err, snap)
	}
	if got := restored.Snapshot(); !reflect.DeepEqual(got, snap) {
		t.Fatalf("Restore(Snapshot()) is not the same aggregate:\n got %+v\nwant %+v", got, snap)
	}
	if len(restored.DomainEvents()) != 0 {
		t.Fatalf("a restored trip carries events %v", restored.DomainEvents())
	}
}

func propSettings(t *rapid.T) policy.Settings {
	return policy.Settings{
		MaxDetourM:        rapid.Float64Range(10, 200).Draw(t, "maxDetour"),
		MaxCandidates:     rapid.IntRange(2, 5).Draw(t, "maxCandidates"),
		HintTTL:           time.Duration(rapid.SampledFrom([]int{30, 60, 90, 120, 600, 3000}).Draw(t, "ttlSeconds")) * time.Second,
		EligibleTaskTypes: rapid.SliceOfNDistinct(rapid.SampledFrom(propAllTypes), 1, 4, func(tt policy.TaskType) policy.TaskType { return tt }).Draw(t, "eligible"),
		VerticalWeight:    rapid.Float64Range(0, 3).Draw(t, "weight"),
	}
}

// TestStationTripModelProp: random sequences of completion, hint issue (valid and broken in
// one way), claim, expiry and event clearing keep the aggregate equal to its model. A refused or
// ignored action changes nothing; a hint is consumed only by a candidate claim inside its
// validity window; the version rises by one per accepted transition; the persisted snapshot
// always restores to the same aggregate.
func TestStationTripModelProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := propSettings(t)
		pol, err := policy.New(siteID, s)
		if err != nil {
			t.Fatalf("policy: %v", err)
		}
		other, err := policy.New(propOtherSite, s)
		if err != nil {
			t.Fatalf("policy: %v", err)
		}
		trip, err := stationtrip.New(stationID)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		m := &tripModel{trip: trip, pol: pol, polOther: other}
		t.Repeat(map[string]func(*rapid.T){
			"complete": m.complete, "issue": m.issue, "claim": m.claim, "expire": m.expire, "clear": m.clearEvents,
			"": m.check,
		})
	})
}

// TestStationIDAndHintIDProp: a valid id round-trips unchanged; an id is valid exactly when it
// is 1..64 characters with no whitespace, control character or '/'; a hint id also needs the
// "hint-" prefix and a non-empty suffix. Neither constructor panics.
func TestStationIDAndHintIDProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := rapid.String().Draw(t, "s")
		wantOK := s != "" && len([]rune(s)) <= 64 && !strings.ContainsFunc(s, func(r rune) bool {
			return r == '/' || unicode.IsSpace(r) || unicode.IsControl(r)
		})
		id, err := stationtrip.NewStationID(s)
		if err == nil && id != stationtrip.StationID(s) {
			t.Fatalf("NewStationID(%q) = %q", s, id)
		}
		if wantOK != (err == nil) {
			t.Fatalf("NewStationID(%q) err=%v, want ok=%v", s, err, wantOK)
		}
		hid, herr := stationtrip.NewHintID(s)
		wantHint := wantOK && strings.HasPrefix(s, "hint-") && len(s) > len("hint-")
		if wantHint != (herr == nil) || (herr == nil && hid != stationtrip.HintID(s)) {
			t.Fatalf("NewHintID(%q) = %q, %v, want ok=%v", s, hid, herr, wantHint)
		}
	})
}
