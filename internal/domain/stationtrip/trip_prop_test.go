package stationtrip_test

import (
	"errors"
	"fmt"
	"math"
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

// propHint is the model of the most recent hint: plain fields, written from the command arguments.
type propHint struct {
	id            stationtrip.HintID
	state         stationtrip.HintState
	afterTask     recommend.TaskID
	origin        string
	issuedAt      time.Time
	expiresAt     time.Time
	policyVersion int64
	cands         []recommend.Candidate
	consumedTask  recommend.TaskID
	consumedAt    time.Time
}

// tripModel is the oracle of one StationTrip: what the documented rules say its state, its
// return values and its pending events are after each accepted, ignored or refused command.
type tripModel struct {
	trip *stationtrip.StationTrip
	cov  *modelCoverage
	// pol and polOther have the same settings at the same version, for two sites.
	pol, polOther policy.Policy
	ttl           time.Duration
	maxCands      int
	maxDetour     float64
	eligible      []policy.TaskType
	polVersion    int64

	hasPos   bool
	site     policy.SiteID
	loc      string
	point    *travel.Point
	lastAt   time.Time
	lastTask recommend.TaskID
	version  int64
	hint     *propHint
	events   []stationtrip.Event
	seq      int
}

func propMinutes(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }

func (m *tripModel) header(at time.Time) stationtrip.Header {
	return stationtrip.Header{Station: stationID, Site: m.site, Version: m.version, At: at.UTC()}
}

// completionAt draws an instant: uniform, or exactly at / 1ns after the recorded completion
// (the "strictly newer" boundary).
func (m *tripModel) completionAt(t *rapid.T) time.Time {
	at := propMinutes(rapid.IntRange(-5, 60).Draw(t, "at"))
	if m.hasPos {
		switch rapid.IntRange(0, 3).Draw(t, "atAnchor") {
		case 1:
			at = m.lastAt
		case 2:
			at = m.lastAt.Add(time.Nanosecond)
		}
	}
	return at
}

// complete drives RecordCompletion: at most ONE fault per call, so the expected error does not
// depend on the order the aggregate checks its inputs in.
func (m *tripModel) complete(t *rapid.T) {
	fault := rapid.SampledFrom([]string{"", "", "", "", "task", "time", "site", "place"}).Draw(t, "fault")
	task := recommend.TaskID(rapid.SampledFrom([]string{"task-1", "task-2", "task-3"}).Draw(t, "task"))
	at := m.completionAt(t)
	site := rapid.SampledFrom([]policy.SiteID{siteID, siteID, propOtherSite}).Draw(t, "site")
	loc := rapid.SampledFrom([]string{"LOC-A", "LOC-B", "LOC-C"}).Draw(t, "loc")
	var point *travel.Point
	if rapid.Bool().Draw(t, "hasPoint") {
		point = &travel.Point{X: rapid.Float64Range(0, 50).Draw(t, "x"), Y: rapid.Float64Range(0, 50).Draw(t, "y"), Z: rapid.Float64Range(0, 3).Draw(t, "z")}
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
		m.cov.ran("refused:complete:" + fault)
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
		m.cov.ran("ignored:complete")
		return
	}
	m.hasPos, m.site, m.loc, m.lastAt, m.lastTask = true, site, loc, at.UTC(), task
	m.point = nil
	if point != nil {
		kept := *point
		m.point = &kept
		point.X = -999 // the caller reuses its point: the aggregate keeps its own copy
	}
	m.version++
	m.cov.ran("ok:complete")
}

// requireUnchanged: a refused or ignored command changes nothing, not even the pending events.
func (m *tripModel) requireUnchanged(t *rapid.T, before stationtrip.Snapshot) {
	if after := m.trip.Snapshot(); !reflect.DeepEqual(before, after) {
		t.Fatalf("a refused command changed the aggregate:\nbefore %+v\nafter  %+v", before, after)
	}
	m.checkEvents(t)
}

// drawCandidates builds a candidate set that is valid under the policy (1..MaxCandidates, at the
// detour bounds 0 and MaxDetourM in some draws, with detour ties ordered by id), then breaks exactly
// one rule when kind names one; it returns the set and the error that rule must produce.
func (m *tripModel) drawCandidates(t *rapid.T, kind string) ([]recommend.Candidate, error) {
	n := rapid.IntRange(1, m.maxCands).Draw(t, "n")
	switch kind {
	case "tooMany":
		n = m.maxCands + 1
	case "dup", "order", "tieOrder":
		n = max(n, 2)
	}
	cs := make([]recommend.Candidate, n)
	for i := range cs {
		cs[i] = recommend.Candidate{
			Rank:     i + 1,
			TaskID:   recommend.TaskID(fmt.Sprintf("c-%d", i)),
			TaskType: rapid.SampledFrom(m.eligible).Draw(t, "type"),
			Location: fmt.Sprintf("LOC-%d", i),
			DetourM:  m.maxDetour * float64(i+1) / float64(n+1),
		}
	}
	if kind == "" {
		m.validShape(t, cs)
		return cs, nil
	}
	if n > m.maxCands {
		// dup/order need two candidates; a policy that allows one refuses the count first.
		return cs, stationtrip.ErrTooManyCandidates
	}
	return cs, breakCandidates(cs, kind, m.maxDetour)
}

// validShape moves a valid set onto the boundaries the policy allows: a first detour of 0, a last
// detour of exactly MaxDetourM, or a detour tie broken by task id.
func (m *tripModel) validShape(t *rapid.T, cs []recommend.Candidate) {
	n := len(cs)
	switch rapid.IntRange(0, 3).Draw(t, "shape") {
	case 1:
		cs[0].DetourM = 0
	case 2:
		cs[n-1].DetourM = m.maxDetour
	case 3:
		if n >= 2 {
			cs[1].DetourM = cs[0].DetourM
		}
	}
}

func breakCandidates(cs []recommend.Candidate, kind string, maxDetour float64) error {
	n := len(cs)
	switch kind {
	case "empty":
		return stationtrip.ErrNoCandidates
	case "tooMany":
		return stationtrip.ErrTooManyCandidates
	case "dup":
		cs[1].TaskID, cs[1].DetourM = cs[0].TaskID, cs[0].DetourM
		return stationtrip.ErrDuplicateCandidate
	case "rank":
		cs[n-1].Rank = n + 1
		return stationtrip.ErrCandidateRanking
	case "order":
		cs[0].DetourM, cs[1].DetourM = cs[1].DetourM, cs[0].DetourM
		return stationtrip.ErrCandidateRanking
	case "tieOrder":
		cs[0].DetourM = cs[1].DetourM
		cs[0].TaskID, cs[1].TaskID = cs[1].TaskID, cs[0].TaskID
		return stationtrip.ErrCandidateRanking
	case "type":
		cs[n-1].TaskType = "UNKNOWN"
		return stationtrip.ErrCandidateNotEligible
	case "blankTask":
		cs[0].TaskID = " "
		return stationtrip.ErrInvalidTask
	case "detourOver":
		cs[n-1].DetourM = math.Nextafter(maxDetour, math.Inf(1))
		return stationtrip.ErrCandidateDetour
	case "detourNeg":
		cs[0].DetourM = -math.SmallestNonzeroFloat64
		return stationtrip.ErrCandidateDetour
	case "detourNaN":
		cs[n-1].DetourM = math.NaN()
		return stationtrip.ErrCandidateDetour
	}
	return nil
}

var propIssueKinds = []string{
	"", "", "", "", "", "", "empty", "tooMany", "dup", "rank", "order", "tieOrder", "type", "blankTask",
	"detourOver", "detourNeg", "detourNaN", "badID", "zeroNow", "otherSite",
}

// policyFor is the policy of the station's own site (or of the other site when other is set).
func (m *tripModel) policyFor(other bool) policy.Policy {
	own := m.site == m.pol.SiteID() || !m.hasPos
	if own != other {
		return m.pol
	}
	return m.polOther
}

func (m *tripModel) issue(t *rapid.T) {
	kind := rapid.SampledFrom(propIssueKinds).Draw(t, "kind")
	cands, want := m.drawCandidates(t, kind)
	if kind == "empty" {
		cands = rapid.SampledFrom([][]recommend.Candidate{nil, {}}).Draw(t, "emptySet")
	}
	m.seq++
	id := stationtrip.HintID(fmt.Sprintf("hint-%d", m.seq))
	now := propMinutes(rapid.IntRange(0, 120).Draw(t, "now"))
	pol := m.policyFor(false)
	switch kind {
	case "badID":
		id, want = stationtrip.HintID(rapid.SampledFrom([]string{"", "hint-", "x-1", "hint- 1", "hint-a/b"}).Draw(t, "badID")), stationtrip.ErrInvalidHintID
	case "zeroNow":
		now, want = time.Time{}, stationtrip.ErrInvalidTime
	case "otherSite":
		pol, want = m.policyFor(true), stationtrip.ErrSiteMismatch
	}
	if !m.hasPos {
		kind, want = "noPosition", stationtrip.ErrNoPosition
	}
	before := m.trip.Snapshot()
	err := m.trip.IssueHint(id, cands, pol, now)
	if want != nil {
		if !errors.Is(err, want) {
			t.Fatalf("IssueHint(kind %q) = %v, want %v", kind, err, want)
		}
		m.requireUnchanged(t, before)
		m.cov.ran("refused:issue:" + kind)
		return
	}
	if err != nil {
		t.Fatalf("IssueHint refused a valid hint: %v (%+v)", err, cands)
	}
	kept := slices.Clone(cands)
	cands[0].TaskID = "caller-changed-it" // the aggregate keeps its own copy
	var superseded stationtrip.HintID
	if m.hint != nil && m.hint.state == stationtrip.StateActive {
		m.hint.state, superseded = stationtrip.StateSuperseded, m.hint.id
		m.cov.ran("ok:issue:supersede")
	}
	expires := now.UTC().Add(m.ttl)
	m.hint = &propHint{
		id: id, state: stationtrip.StateActive, afterTask: m.lastTask, origin: m.loc,
		issuedAt: now.UTC(), expiresAt: expires, policyVersion: m.polVersion, cands: kept,
	}
	m.version++
	m.events = append(m.events, stationtrip.HintIssued{
		Header: m.header(now), HintID: id, AfterTask: m.lastTask, Origin: m.loc, ExpiresAt: expires,
		PolicyVersion: m.polVersion, Candidates: slices.Clone(kept), SupersededHintID: superseded,
	})
	m.cov.ran("ok:issue")
}

// claimAt draws an instant: uniform, or on the edges of the hint's window [issuedAt, expiresAt).
func (m *tripModel) claimAt(t *rapid.T) time.Time {
	now := propMinutes(rapid.IntRange(-5, 130).Draw(t, "now"))
	if m.hint == nil {
		return now
	}
	switch rapid.IntRange(0, 5).Draw(t, "claimAnchor") {
	case 1:
		return m.hint.issuedAt.Add(-time.Nanosecond)
	case 2:
		return m.hint.issuedAt
	case 3:
		return m.hint.expiresAt.Add(-time.Nanosecond)
	case 4:
		return m.hint.expiresAt
	}
	return now
}

func (m *tripModel) claim(t *rapid.T) {
	ids := []string{"c-0", "c-1", "c-2", "c-3", "c-4", "other", ""}
	if m.hint != nil {
		for _, c := range m.hint.cands {
			ids = append(ids, string(c.TaskID), string(c.TaskID))
		}
	}
	task := recommend.TaskID(rapid.SampledFrom(ids).Draw(t, "task"))
	now := m.claimAt(t)
	c := m.candidate(task)
	want := m.hint != nil && m.hint.state == stationtrip.StateActive &&
		!now.Before(m.hint.issuedAt) && now.Before(m.hint.expiresAt) && c != nil
	before := m.trip.Snapshot()
	got := m.trip.RecordClaim(task, now)
	if got != want {
		t.Fatalf("RecordClaim(%s, %v) = %v, want %v (hint %+v)", task, now, got, want, m.hint)
	}
	if !got {
		m.requireUnchanged(t, before)
		m.cov.ran("noop:claim")
		return
	}
	m.hint.state, m.hint.consumedTask, m.hint.consumedAt = stationtrip.StateConsumed, task, now.UTC()
	m.version++
	m.events = append(m.events, stationtrip.HintConsumed{
		Header: m.header(now), HintID: m.hint.id, TaskID: task, Rank: c.Rank, DetourM: c.DetourM,
	})
	m.cov.ran("ok:claim")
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
	if m.hint != nil {
		switch rapid.IntRange(0, 3).Draw(t, "expireAnchor") {
		case 1:
			now = m.hint.expiresAt.Add(-time.Nanosecond)
		case 2:
			now = m.hint.expiresAt
		}
	}
	want := m.hint != nil && m.hint.state == stationtrip.StateActive && !now.Before(m.hint.expiresAt)
	before := m.trip.Snapshot()
	if got := m.trip.Expire(now); got != want {
		t.Fatalf("Expire(%v) = %v, want %v (hint %+v)", now, got, want, m.hint)
	}
	if !want {
		m.requireUnchanged(t, before)
		m.cov.ran("noop:expire")
		return
	}
	m.hint.state = stationtrip.StateExpired
	m.version++
	m.events = append(m.events, stationtrip.HintExpired{Header: m.header(now), HintID: m.hint.id, ExpiresAt: m.hint.expiresAt})
	m.cov.ran("ok:expire")
}

func (m *tripModel) clearEvents(*rapid.T) {
	m.trip.ClearDomainEvents()
	m.events = nil
}

// observe reads every getter and scribbles over what it got back: the aggregate hands out copies,
// so the next check still sees the model's state.
func (m *tripModel) observe(t *rapid.T) {
	if pos, ok := m.trip.Position(); ok && pos.Place.Point != nil {
		pos.Place.Point.X = math.Inf(1)
	}
	if h, ok := m.trip.Hint(); ok {
		h.Candidates[0].TaskID = "scribbled"
	}
	if h, ok := m.trip.ActiveHint(); ok {
		h.Candidates[len(h.Candidates)-1].DetourM = -1
	}
	if evs := m.trip.DomainEvents(); len(evs) > 0 {
		evs[0] = nil
	}
	snap := m.trip.Snapshot()
	if snap.Hint != nil {
		snap.Hint.Candidates[0].Rank = 99
	}
	if snap.Position.Place.Point != nil {
		snap.Position.Place.Point.Y = -1
	}
	m.check(t)
}

// check holds after every step: the aggregate equals its model, at most one hint is Active, a
// terminal hint stays terminal, and the persisted state always restores to an identical aggregate.
func (m *tripModel) check(t *rapid.T) {
	if m.trip.ID() != stationID || m.trip.Version() != m.version {
		t.Fatalf("id/version = %s/%d, want %s/%d", m.trip.ID(), m.trip.Version(), stationID, m.version)
	}
	task, at := m.trip.LastCompleted()
	if task != m.lastTask || !at.Equal(m.lastAt) {
		t.Fatalf("LastCompleted = %s %v, want %s %v", task, at, m.lastTask, m.lastAt)
	}
	m.checkPosition(t)
	m.checkEvents(t)
	m.checkHint(t)
	m.checkRestore(t)
}

func (m *tripModel) checkPosition(t *rapid.T) {
	pos, ok := m.trip.Position()
	var want stationtrip.Position
	if m.hasPos {
		want = stationtrip.Position{Site: m.site, Place: travel.Place{Location: m.loc, Point: m.point}}
	}
	if ok != m.hasPos || !reflect.DeepEqual(pos, want) {
		t.Fatalf("Position = %+v %v, want %+v %v", pos, ok, want, m.hasPos)
	}
}

func (m *tripModel) checkEvents(t *rapid.T) {
	got := m.trip.DomainEvents()
	if len(got) == 0 && len(m.events) == 0 {
		return
	}
	if !reflect.DeepEqual(got, m.events) {
		t.Fatalf("events =\n%+v\nwant\n%+v", got, m.events)
	}
}

func (m *tripModel) checkHint(t *rapid.T) {
	h, has := m.trip.Hint()
	active, isActive := m.trip.ActiveHint()
	if has != (m.hint != nil) {
		t.Fatalf("Hint present = %v, model %v", has, m.hint != nil)
	}
	if !has {
		if isActive {
			t.Fatal("ActiveHint without a hint")
		}
		return
	}
	want := stationtrip.Hint{
		ID: m.hint.id, AfterTask: m.hint.afterTask, Origin: m.hint.origin, IssuedAt: m.hint.issuedAt,
		ExpiresAt: m.hint.expiresAt, PolicyVersion: m.hint.policyVersion, Candidates: m.hint.cands,
		State: m.hint.state, ConsumedTask: m.hint.consumedTask, ConsumedAt: m.hint.consumedAt,
	}
	if !reflect.DeepEqual(h, want) {
		t.Fatalf("Hint =\n%+v\nmodel\n%+v", h, want)
	}
	wantActive := m.hint.state == stationtrip.StateActive
	if isActive != wantActive || (isActive && !reflect.DeepEqual(active, want)) {
		t.Fatalf("ActiveHint = %+v %v for a hint in state %s", active, isActive, h.State)
	}
	if h.State.Terminal() == wantActive || !h.State.Valid() {
		t.Fatalf("state %s: Terminal()=%v Valid()=%v", h.State, h.State.Terminal(), h.State.Valid())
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

func (m *tripModel) states() []string {
	var s []string
	if m.hasPos {
		s = append(s, "positioned")
	}
	if m.hint != nil {
		s = append(s, "hint:"+string(m.hint.state))
	}
	if len(m.events) >= 2 {
		s = append(s, "events:2+")
	}
	return s
}

func propSettings(t *rapid.T) policy.Settings {
	return policy.Settings{
		MaxDetourM:        rapid.Float64Range(10, 200).Draw(t, "maxDetour"),
		MaxCandidates:     rapid.IntRange(1, 5).Draw(t, "maxCandidates"),
		HintTTL:           time.Duration(rapid.SampledFrom([]int{1, 30, 60, 90, 120, 600, 3000}).Draw(t, "ttlSeconds")) * time.Second,
		EligibleTaskTypes: rapid.SliceOfNDistinct(rapid.SampledFrom(propAllTypes), 1, 4, func(tt policy.TaskType) policy.TaskType { return tt }).Draw(t, "eligible"),
		VerticalWeight:    rapid.Float64Range(0, 3).Draw(t, "weight"),
	}
}

// propPolicy declares the settings for site and replaces them changes times (same settings), so
// hints carry policy versions above 1.
func propPolicy(t *rapid.T, site policy.SiteID, s policy.Settings, changes int) policy.Policy {
	p, err := policy.New(site, s)
	if err != nil {
		t.Fatalf("policy: %v", err)
	}
	for range changes {
		if p, err = p.WithChanges(s); err != nil {
			t.Fatalf("policy: %v", err)
		}
	}
	return p
}

func runStationTripModel(t *testing.T, cov *modelCoverage) {
	rapid.Check(t, func(t *rapid.T) {
		s := propSettings(t)
		changes := rapid.IntRange(0, 2).Draw(t, "policyChanges")
		trip, err := stationtrip.New(stationID)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		m := &tripModel{
			trip: trip, cov: cov,
			pol: propPolicy(t, siteID, s, changes), polOther: propPolicy(t, propOtherSite, s, changes),
			ttl: s.HintTTL, maxCands: s.MaxCandidates, maxDetour: s.MaxDetourM, polVersion: int64(1 + changes),
		}
		m.eligible = slices.Clone(s.EligibleTaskTypes)
		actions := map[string]func(*rapid.T){
			"complete": m.complete, "issue": m.issue, "claim": m.claim, "expire": m.expire,
			"clear": m.clearEvents, "observe": m.observe,
		}
		if cov == nil {
			actions[""] = m.check
			t.Repeat(actions)
			return
		}
		cov.repeat(t, actions, m.check, m.states)
	})
}

// TestStationTripModelProp: random sequences of completion, hint issue (valid, on the policy's
// bounds, or broken in exactly one way), claim, expiry, event clearing and reads keep the aggregate
// equal to an independent model: every return value, error (errors.Is) and emitted event (all
// fields, header included) is the predicted one; a refused or ignored command changes neither the
// state nor the pending events; getters hand out copies; Restore(Snapshot()) is the same aggregate.
func TestStationTripModelProp(t *testing.T) {
	runStationTripModel(t, nil)
}

// TestStationTripModelPropCoverage: the generator of TestStationTripModelProp runs every command,
// every refusal kind and every outcome (a supersede of an Active hint included), and reaches every
// state of the current hint (Active, Consumed, Expired), at rapid's default 100 checks. Two
// rapid.Check runs feed one counter so the rarest refusal kinds (about 1 in 600 single runs missed
// one) are reached every time.
func TestStationTripModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	for range 2 {
		runStationTripModel(t, cov)
	}
	for _, f := range []string{"task", "time", "site", "place"} {
		cov.declare("refused:complete:" + f)
	}
	for _, k := range propIssueKinds[6:] {
		cov.declare("refused:issue:" + k)
	}
	for _, o := range []string{"ok:complete", "ignored:complete", "refused:issue:noPosition", "ok:issue", "ok:issue:supersede", "ok:claim", "noop:claim", "ok:expire", "noop:expire"} {
		cov.declare(o)
	}
	cov.require(t, "positioned", "hint:Active", "hint:Consumed", "hint:Expired", "events:2+")
}

// TestStationIDAndHintIDProp: a valid id round-trips unchanged; an id is valid exactly when it
// is 1..64 characters with no whitespace, control character or '/'; a hint id also needs the
// "hint-" prefix and a non-empty suffix; New accepts exactly the valid station ids. Nothing panics.
func TestStationIDAndHintIDProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := rapid.OneOf(rapid.String(), rapid.StringMatching(`(hint-)?[A-Za-z0-9-]{0,66}`)).Draw(t, "s")
		wantOK := s != "" && len([]rune(s)) <= 64 && !strings.ContainsFunc(s, func(r rune) bool {
			return r == '/' || unicode.IsSpace(r) || unicode.IsControl(r)
		})
		propCheckStationID(t, s, wantOK)
		hid, herr := stationtrip.NewHintID(s)
		wantHint := wantOK && strings.HasPrefix(s, "hint-") && len(s) > len("hint-")
		if wantHint != (herr == nil) || (herr == nil && hid != stationtrip.HintID(s)) || (herr != nil && !errors.Is(herr, stationtrip.ErrInvalidHintID)) {
			t.Fatalf("NewHintID(%q) = %q, %v, want ok=%v", s, hid, herr, wantHint)
		}
	})
}

func propCheckStationID(t *rapid.T, s string, wantOK bool) {
	id, err := stationtrip.NewStationID(s)
	if err == nil && id != stationtrip.StationID(s) {
		t.Fatalf("NewStationID(%q) = %q", s, id)
	}
	if wantOK != (err == nil) || (err != nil && !errors.Is(err, stationtrip.ErrInvalidStationID)) {
		t.Fatalf("NewStationID(%q) err=%v, want ok=%v", s, err, wantOK)
	}
	trip, err := stationtrip.New(stationtrip.StationID(s))
	if wantOK != (err == nil) || (wantOK && (trip.ID() != stationtrip.StationID(s) || trip.Version() != 0)) {
		t.Fatalf("New(%q) = %v, %v; want ok=%v", s, trip, err, wantOK)
	}
}
