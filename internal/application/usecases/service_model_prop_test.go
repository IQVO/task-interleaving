package usecases_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/task-interleaving/internal/adapters/kafka/cloudevents"
	"github.com/claudioed/task-interleaving/internal/adapters/outbound/events"
	"github.com/claudioed/task-interleaving/internal/adapters/outbound/memory"
	"github.com/claudioed/task-interleaving/internal/application/outbox"
	"github.com/claudioed/task-interleaving/internal/application/repository"
	"github.com/claudioed/task-interleaving/internal/application/usecases"
	"github.com/claudioed/task-interleaving/internal/domain/policy"
	"github.com/claudioed/task-interleaving/internal/domain/recommend"
	"github.com/claudioed/task-interleaving/internal/domain/stationtrip"
	"github.com/claudioed/task-interleaving/internal/domain/travel"
)

// The service model's floor: one site, five locations on a line (x in metres, y = z = 0, so a
// detour is |dx|), six tasks and two stations. Written out by hand: the model never asks the
// location book or the recommender.
const (
	svcSite      = "S1"
	svcTypePfx   = "com.warehouse.wes.task-interleaving."
	svcIssued    = svcTypePfx + "stationtrip.InterleavingHintIssued"
	svcConsumed  = svcTypePfx + "stationtrip.InterleavingHintConsumed"
	svcExpired   = svcTypePfx + "stationtrip.InterleavingHintExpired"
	svcPolicyEvt = svcTypePfx + "policy.InterleavingPolicyDeclared"
)

var svcX = map[string]float64{"L0": 0, "L1": 5, "L2": 10, "L3": 20, "L4": 40}

type svcTaskDef struct {
	id, typ, from, to string
}

// T1 and T6 start at the same place (a detour tie broken by task id); T2, T6 and T8 are PACK.
var svcTasks = []svcTaskDef{
	{"T1", "PICK", "L1", "L2"}, {"T2", "PACK", "L2", "L0"}, {"T3", "PICK", "L3", "L1"},
	{"T4", "PICK", "L4", "L3"}, {"T5", "PICK", "L0", "L4"}, {"T6", "PACK", "L1", "L1"},
	{"T7", "PICK", "L2", "L3"}, {"T8", "PACK", "L0", "L2"}, {"T10", "PICK", "L3", "L0"},
	{"T11", "PICK", "L1", "L4"},
}

var svcTaskIDs = []string{"T1", "T2", "T3", "T4", "T5", "T6", "T7", "T8", "T10", "T11"}

var svcStations = []string{"STN-1", "STN-2"}

type svcClock struct{ now time.Time }

func (c *svcClock) Now() time.Time { return c.now }

type svcIDs struct{ n int }

func (s *svcIDs) NewHintID() string {
	s.n++
	return fmt.Sprintf("hint-svc-%d", s.n)
}

// svcOutbox is the outbox the real events.Sink writes to; it takes part in the unit of work, so a
// rolled-back command leaves no row behind.
type svcOutbox struct{ rows []outbox.Message }

func (o *svcOutbox) Insert(_ context.Context, msgs ...outbox.Message) error {
	o.rows = append(o.rows, msgs...)
	return nil
}

func (o *svcOutbox) Snapshot() func() {
	n := len(o.rows)
	return func() { o.rows = o.rows[:n] }
}

// svcRow is a published CloudEvent as the model predicts it.
type svcRow struct {
	typ, subject, topic string
}

type svcHint struct {
	id                  stationtrip.HintID
	state               stationtrip.HintState
	cands               []recommend.Candidate
	issuedAt, expiresAt time.Time
	afterTask           recommend.TaskID
	origin              string
	policyVersion       int64
	consumedTask        recommend.TaskID
	consumedAt          time.Time
}

type svcTrip struct {
	lastTask recommend.TaskID
	lastAt   time.Time
	loc      string
	version  int64
	hint     *svcHint
}

type svcPolicy struct {
	version   int64
	maxDetour float64
	maxCands  int
	ttl       time.Duration
	types     []string
}

// svcMsg is a consumed fulfillment message, kept so it can be redelivered.
type svcMsg struct {
	kind, id, task, station string
}

// svcModel is the harness of the use-case service over the in-memory adapters.
type svcModel struct {
	cov       *modelCoverage
	clock     *svcClock
	pool      *memory.TaskPool
	trips     *memory.StationTripRepo
	policies  *memory.PolicyRepo
	out       *svcOutbox
	available *usecases.ApplyTaskAvailable
	claimed   *usecases.ApplyTaskClaimed
	completed *usecases.ApplyTaskCompleted
	expirer   *usecases.ExpireHints
	declarer  *usecases.DeclarePolicy

	tasks    map[string]repository.Task
	stations map[string]*svcTrip
	pol      *svcPolicy
	want     []svcRow
	seenRows int
	hintIDs  map[stationtrip.HintID]bool
	last     *svcMsg
	nextEvt  int
}

func newSvcModel(cov *modelCoverage) *svcModel {
	pool, trips, policies := memory.NewTaskPool(), memory.NewStationTripRepo(), memory.NewPolicyRepo()
	book, processed, out := memory.NewLocationBook(), memory.NewProcessedEventRepo(), &svcOutbox{}
	for code, x := range svcX {
		svcMust(book.SaveLocation(bg, code, "z1"), book.SaveGeometry(bg, code, x, 0, 0))
	}
	svcMust(book.SaveZone(bg, repository.Zone{ID: "z1", SiteCode: svcSite, ZoneCode: "FWD"}))
	uow := memory.NewUnitOfWork(pool, trips, policies, book, processed, out)
	sink := events.NewSink(out)
	n := 0
	sink.NewID = func() string { n++; return fmt.Sprintf("evt-%d", n) }
	clock := &svcClock{now: t0}
	intake := usecases.Intake{UoW: uow, Processed: processed}
	writer := usecases.TripWriter{Trips: trips, Events: sink}
	ranker := usecases.NewRanker(pool, book)
	return &svcModel{
		cov: cov, clock: clock, pool: pool, trips: trips, policies: policies, out: out,
		available: &usecases.ApplyTaskAvailable{Intake: intake, Pool: pool},
		claimed:   &usecases.ApplyTaskClaimed{Intake: intake, TripWriter: writer, Pool: pool, Clock: clock},
		completed: &usecases.ApplyTaskCompleted{
			Intake: intake, TripWriter: writer, Policies: policies, Pool: pool, Ranker: ranker, Clock: clock, IDs: &svcIDs{},
		},
		expirer:  &usecases.ExpireHints{TripWriter: writer, UoW: uow, Clock: clock},
		declarer: &usecases.DeclarePolicy{Policies: policies, Events: sink, UoW: uow, Clock: clock},
		tasks:    map[string]repository.Task{}, stations: map[string]*svcTrip{}, hintIDs: map[stationtrip.HintID]bool{},
	}
}

func svcMust(errs ...error) {
	if err := errors.Join(errs...); err != nil {
		panic(err)
	}
}

func svcDef(id string) svcTaskDef {
	for _, d := range svcTasks {
		if d.id == id {
			return d
		}
	}
	return svcTaskDef{id: id, typ: "PICK"}
}

func (m *svcModel) freshEvent() string {
	m.nextEvt++
	return fmt.Sprintf("ce-%d", m.nextEvt)
}

// drawTask draws one of the floor's tasks; claims and completions may also name T9, a task this
// service never saw available (an availability needs its locations, so it never names T9).
func (m *svcModel) drawTask(t *rapid.T, kind string) string {
	ids := slices.Clone(svcTaskIDs)
	if kind != "available" {
		ids = append(ids, "T9")
	}
	return rapid.SampledFrom(ids).Draw(t, "task")
}

// advance moves the clock: not at all (a completion at the same instant is stale), by 1ns, or
// across a hint's whole lifetime.
func (m *svcModel) advance(t *rapid.T) {
	d := rapid.SampledFrom([]time.Duration{0, time.Nanosecond, 10 * time.Second, 30 * time.Second, 61 * time.Second}).Draw(t, "dt")
	m.clock.now = m.clock.now.Add(d)
}

// send runs one consumer message through its use case.
func (m *svcModel) send(msg svcMsg) (usecases.Outcome, error) {
	now := m.clock.now
	switch msg.kind {
	case "available":
		d := svcDef(msg.task)
		return m.available.Handle(bg, msg.id, usecases.TaskAvailability{
			TaskID: msg.task, TaskType: d.typ, SiteID: svcSite, FromLocation: d.from, ToLocation: d.to,
		})
	case "claimed":
		return m.claimed.Handle(bg, msg.id, usecases.TaskClaim{TaskID: msg.task, TaskType: svcDef(msg.task).typ, StationID: msg.station, At: now})
	default:
		return m.completed.Handle(bg, msg.id, usecases.TaskCompletion{TaskID: msg.task, StationID: msg.station, At: now})
	}
}

func (m *svcModel) consume(t *rapid.T, kind string) {
	msg := svcMsg{kind: kind, id: m.freshEvent(), task: m.drawTask(t, kind)}
	if kind != "available" {
		msg.station = rapid.SampledFrom(append([]string{""}, svcStations...)).Draw(t, "station")
		if kind == "claimed" && msg.station == "" {
			msg.station = svcStations[0]
		}
	}
	m.consumeMsg(t, msg)
}

// consumeMsg sends msg and checks the outcome against the model's prediction.
func (m *svcModel) consumeMsg(t *rapid.T, msg svcMsg) {
	kind := msg.kind
	var want usecases.Outcome
	switch kind {
	case "available":
		want = m.predictAvailable(msg)
	case "claimed":
		want = m.predictClaimed(msg)
	default:
		want = m.predictCompleted(t, msg)
	}
	got, err := m.send(msg)
	if err != nil || got != want {
		t.Fatalf("%s %+v = %q, %v; want %q", kind, msg, got, err, want)
	}
	m.captureHint(t)
	m.last = &msg
	m.cov.ran(string(want) + ":" + kind)
}

func (m *svcModel) predictAvailable(msg svcMsg) usecases.Outcome {
	if m.tasks[msg.task].State == repository.TaskCompleted {
		return usecases.OutcomeStale
	}
	d := svcDef(msg.task)
	m.tasks[msg.task] = repository.Task{
		ID: msg.task, Type: d.typ, SiteID: svcSite, FromLocation: d.from, ToLocation: d.to, State: repository.TaskAvailable,
	}
	return usecases.OutcomeApplied
}

func (m *svcModel) predictClaimed(msg svcMsg) usecases.Outcome {
	task, found := m.tasks[msg.task]
	if task.State == repository.TaskCompleted {
		return usecases.OutcomeStale
	}
	if !found {
		task = repository.Task{ID: msg.task, Type: svcDef(msg.task).typ}
	}
	task.State, task.ClaimedBy = repository.TaskClaimed, msg.station
	m.tasks[msg.task] = task
	trip := m.stations[msg.station]
	if trip == nil || trip.hint == nil || trip.hint.state != stationtrip.StateActive {
		return usecases.OutcomeApplied
	}
	h, now := trip.hint, m.clock.now
	i := slices.IndexFunc(h.cands, func(c recommend.Candidate) bool { return string(c.TaskID) == msg.task })
	if i < 0 || now.Before(h.issuedAt) || !now.Before(h.expiresAt) {
		return usecases.OutcomeApplied
	}
	h.state, h.consumedTask, h.consumedAt = stationtrip.StateConsumed, recommend.TaskID(msg.task), now
	trip.version++
	m.want = append(m.want, svcRow{svcConsumed, msg.station, events.TopicAnalytics})
	m.cov.ran("consumed")
	return usecases.OutcomeApplied
}

func (m *svcModel) predictCompleted(t *rapid.T, msg svcMsg) usecases.Outcome {
	task := m.tasks[msg.task]
	if task.State == repository.TaskCompleted {
		return usecases.OutcomeStale
	}
	task.ID, task.State = msg.task, repository.TaskCompleted
	m.tasks[msg.task] = task
	station := msg.station
	if station == "" {
		station = task.ClaimedBy
	}
	if station == "" || task.ToLocation == "" || task.SiteID == "" {
		return usecases.OutcomeIgnored
	}
	trip := m.stations[station]
	if trip == nil {
		trip = &svcTrip{}
		m.stations[station] = trip
	}
	now := m.clock.now
	if !trip.lastAt.IsZero() && !now.After(trip.lastAt) {
		return usecases.OutcomeStale
	}
	trip.lastTask, trip.lastAt, trip.loc = recommend.TaskID(msg.task), now, task.ToLocation
	trip.version++
	m.predictHint(t, station, trip)
	return usecases.OutcomeApplied
}

// predictHint: with a declared policy, the hint lists the AVAILABLE tasks of the site whose type
// is eligible and whose start is within MaxDetourM of where the station now stands, nearest first
// (then by task id), at most MaxCandidates; no candidate issues no hint.
func (m *svcModel) predictHint(_ *rapid.T, station string, trip *svcTrip) {
	if m.pol == nil {
		return
	}
	var cands []recommend.Candidate
	for _, d := range svcTasks {
		task := m.tasks[d.id]
		if task.State != repository.TaskAvailable || !slices.Contains(m.pol.types, d.typ) {
			continue
		}
		detour := math.Abs(svcX[d.from] - svcX[trip.loc])
		if detour <= m.pol.maxDetour {
			cands = append(cands, recommend.Candidate{TaskID: recommend.TaskID(d.id), TaskType: policy.TaskType(d.typ), Location: d.from, DetourM: detour})
		}
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].DetourM != cands[j].DetourM {
			return cands[i].DetourM < cands[j].DetourM
		}
		return cands[i].TaskID < cands[j].TaskID
	})
	if len(cands) > m.pol.maxCands {
		cands = cands[:m.pol.maxCands]
	}
	for i := range cands {
		cands[i].Rank = i + 1
	}
	if len(cands) == 0 {
		m.cov.ran("noHint")
		return
	}
	if trip.hint != nil && trip.hint.state == stationtrip.StateActive {
		trip.hint.state = stationtrip.StateSuperseded
		m.cov.ran("superseded")
	}
	trip.hint = &svcHint{
		state: stationtrip.StateActive, cands: cands, issuedAt: m.clock.now, expiresAt: m.clock.now.Add(m.pol.ttl),
		afterTask: trip.lastTask, origin: trip.loc, policyVersion: m.pol.version,
	}
	trip.version++
	m.want = append(m.want, svcRow{svcIssued, station, events.TopicEvents}, svcRow{svcIssued, station, events.TopicAnalytics})
	m.cov.ran(fmt.Sprintf("issued:%d", len(cands)))
}

// captureHint records the id the service minted for a hint the model just predicted, and checks it
// is fresh: ids are minted by the service, so the model asserts freshness instead of a value.
func (m *svcModel) captureHint(t *rapid.T) {
	for _, st := range svcStations {
		trip := m.stations[st]
		if trip == nil || trip.hint == nil || trip.hint.id != "" {
			continue
		}
		got, err := m.trips.Get(bg, stationtrip.StationID(st))
		if err != nil {
			t.Fatalf("Get(%s): %v", st, err)
		}
		h, ok := got.Hint()
		if !ok || m.hintIDs[h.ID] || !strings.HasPrefix(string(h.ID), "hint-") {
			t.Fatalf("issued hint id %q is not fresh (%v)", h.ID, ok)
		}
		m.hintIDs[h.ID] = true
		trip.hint.id = h.ID
	}
}

func (m *svcModel) taskAvailable(t *rapid.T) { m.consume(t, "available") }
func (m *svcModel) taskClaimed(t *rapid.T)   { m.consume(t, "claimed") }
func (m *svcModel) taskCompleted(t *rapid.T) { m.consume(t, "completed") }

// redeliver re-sends the previous message with the same CloudEvents id (as it was, or with
// another payload): the id was processed, so nothing changes and nothing is published.
func (m *svcModel) redeliver(t *rapid.T) {
	if m.last == nil {
		return
	}
	msg := *m.last
	if rapid.Bool().Draw(t, "otherPayload") {
		msg.kind = rapid.SampledFrom([]string{"available", "claimed", "completed"}).Draw(t, "otherKind")
		msg.task = m.drawTask(t, msg.kind)
		if msg.kind == "claimed" && msg.station == "" {
			msg.station = svcStations[1]
		}
	}
	got, err := m.send(msg)
	if err != nil || got != usecases.OutcomeDuplicate {
		t.Fatalf("redelivery of %+v = %q, %v; want duplicate", msg, got, err)
	}
	m.cov.ran("duplicate")
}

// invalid sends a message that can never be applied: refused before the id is claimed.
func (m *svcModel) invalid(t *rapid.T) {
	msg := svcMsg{kind: rapid.SampledFrom([]string{"available", "claimed", "completed"}).Draw(t, "kind"), id: m.freshEvent(), task: " "}
	if rapid.Bool().Draw(t, "noID") {
		msg.task, msg.id = "T1", ""
	}
	if msg.kind == "claimed" {
		msg.station = svcStations[0]
	}
	if _, err := m.send(msg); !errors.Is(err, usecases.ErrInvalidEvent) {
		t.Fatalf("%+v = %v, want ErrInvalidEvent", msg, err)
	}
	m.cov.ran("invalid")
}

func (m *svcModel) expire(t *rapid.T) {
	want := 0
	for _, st := range svcStations {
		trip := m.stations[st]
		if trip == nil || trip.hint == nil || trip.hint.state != stationtrip.StateActive || trip.hint.expiresAt.After(m.clock.now) {
			continue
		}
		trip.hint.state = stationtrip.StateExpired
		trip.version++
		want++
		m.want = append(m.want, svcRow{svcExpired, st, events.TopicAnalytics})
	}
	got, err := m.expirer.Handle(bg)
	if err != nil || got != want {
		t.Fatalf("ExpireHints = %d, %v; want %d", got, err, want)
	}
	m.cov.ran(fmt.Sprintf("expired:%d", min(want, 1)))
}

// declare declares or replaces the site's policy with an If-Match that is absent, current or stale.
func (m *svcModel) declare(t *rapid.T) {
	m.declareMatch(t, rapid.SampledFrom([]string{"current", "current", "none", "stale", "invalid"}).Draw(t, "ifMatch"))
}

func (m *svcModel) declareMatch(t *rapid.T, match string) {
	p := &svcPolicy{
		maxDetour: rapid.SampledFrom([]float64{10, 15, 40}).Draw(t, "maxDetour"),
		maxCands:  rapid.IntRange(1, 3).Draw(t, "maxCands"),
		ttl:       rapid.SampledFrom([]time.Duration{30 * time.Second, 60 * time.Second}).Draw(t, "ttl"),
		types:     rapid.SampledFrom([][]string{{"PICK"}, {"PACK", "PICK"}}).Draw(t, "types"),
	}
	in := usecases.DeclarePolicyInput{SiteID: svcSite, MaxDetourM: p.maxDetour, MaxCandidates: p.maxCands, HintTTL: p.ttl, EligibleTaskTypes: p.types}
	cur := int64(0)
	if m.pol != nil {
		cur = m.pol.version
	}
	var want error
	switch {
	case match == "none" && cur > 0, match == "stale":
		want = usecases.ErrVersionMismatch
	case match == "invalid":
		in.MaxCandidates, want = 0, policy.ErrInvalidCandidates
	}
	if match == "stale" || (match != "none" && cur > 0) {
		v := cur
		if match == "stale" {
			v = cur + 1
		}
		in.IfMatch = &v
	}
	rec, err := m.declarer.Handle(bg, in)
	if want != nil {
		if !errors.Is(err, want) {
			t.Fatalf("DeclarePolicy(%s, v%d) = %v, want %v", match, cur, err, want)
		}
		m.cov.ran("refused:declare:" + match)
		return
	}
	if err != nil || rec.Policy.Version() != cur+1 {
		t.Fatalf("DeclarePolicy(%s, v%d) = v%d, %v", match, cur, rec.Policy.Version(), err)
	}
	p.version = cur + 1
	m.pol = p
	m.want = append(m.want, svcRow{svcPolicyEvt, svcSite, events.TopicAnalytics})
	m.cov.ran("ok:declare")
}

// check: the published CloudEvents since the last step are exactly the predicted ones (type,
// subject, topic, count; the two rows of one HintIssued share one id) and the repositories hold
// exactly the model's tasks, trips and policy.
func (m *svcModel) check(t *rapid.T) {
	m.checkRows(t)
	m.checkTasks(t)
	for _, st := range svcStations {
		m.checkTrip(t, st)
	}
	m.checkPolicy(t)
}

func (m *svcModel) checkRows(t *rapid.T) {
	rows := m.out.rows[m.seenRows:]
	if len(rows) != len(m.want) {
		t.Fatalf("published %d CloudEvents, want %d (%+v)", len(rows), len(m.want), m.want)
	}
	for i, row := range rows {
		ev, err := cloudevents.Decode(row.Value)
		if err != nil {
			t.Fatalf("row %d is not a CloudEvent: %v", i, err)
		}
		got := svcRow{ev.Type(), ev.Subject(), row.Topic}
		if got != m.want[i] || row.EventType != ev.Type() || ev.SpecVersion() != "1.0" {
			t.Fatalf("row %d = %+v (%s), want %+v", i, got, row.EventType, m.want[i])
		}
		if got.typ == svcIssued {
			m.checkIssuedData(t, got.subject, ev.Data())
		}
		if i > 0 && got.typ == svcIssued && m.want[i-1].typ == svcIssued && rows[i-1].EventID != row.EventID {
			t.Fatalf("the two rows of one HintIssued carry ids %s and %s", rows[i-1].EventID, row.EventID)
		}
	}
	m.seenRows, m.want = len(m.out.rows), nil
}

func (m *svcModel) checkIssuedData(t *rapid.T, station string, data []byte) {
	var got struct {
		HintID        string `json:"hint_id"`
		AfterTaskID   string `json:"after_task_id"`
		PolicyVersion int64  `json:"policy_version"`
		Candidates    []struct {
			Rank   int    `json:"rank"`
			TaskID string `json:"task_id"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("HintIssued data: %v", err)
	}
	h := m.stations[station].hint
	if got.HintID != string(h.id) || got.AfterTaskID != string(h.afterTask) || got.PolicyVersion != h.policyVersion || len(got.Candidates) != len(h.cands) {
		t.Fatalf("HintIssued data %+v, want hint %+v", got, h)
	}
	for i, c := range got.Candidates {
		if c.Rank != i+1 || c.TaskID != string(h.cands[i].TaskID) {
			t.Fatalf("HintIssued candidate %d = %+v, want %+v", i, c, h.cands[i])
		}
	}
}

func (m *svcModel) checkTasks(t *rapid.T) {
	for _, id := range append(slices.Clone(svcTaskIDs), "T9") {
		got, found, err := m.pool.Get(bg, id)
		want, known := m.tasks[id]
		if err != nil || found != known || !reflect.DeepEqual(got, want) {
			t.Fatalf("task %s = %+v %v %v, model %+v %v", id, got, found, err, want, known)
		}
	}
}

// svcTripView is what a stored trip exposes, read through its getters.
type svcTripView struct {
	Version  int64
	LastTask recommend.TaskID
	LastAt   time.Time
	Position stationtrip.Position
	Hint     *stationtrip.Hint
}

func (m *svcModel) checkTrip(t *rapid.T, st string) {
	want := m.stations[st]
	got, err := m.trips.Get(bg, stationtrip.StationID(st))
	if want == nil || want.version == 0 {
		if !errors.Is(err, repository.ErrStationNotFound) {
			t.Fatalf("trip %s = %v, %v; want not found", st, got, err)
		}
		return
	}
	if err != nil {
		t.Fatalf("trip %s: %v", st, err)
	}
	task, at := got.LastCompleted()
	pos, _ := got.Position()
	view := svcTripView{Version: got.Version(), LastTask: task, LastAt: at, Position: pos}
	if h, ok := got.Hint(); ok {
		view.Hint = &h
	}
	if exp := want.view(); !reflect.DeepEqual(view, exp) {
		t.Fatalf("trip %s =\n%+v\nmodel\n%+v", st, view, exp)
	}
}

// view is the model's trip as the getters must show it.
func (tr *svcTrip) view() svcTripView {
	v := svcTripView{
		Version: tr.version, LastTask: tr.lastTask, LastAt: tr.lastAt,
		Position: stationtrip.Position{Site: svcSite, Place: travel.Place{Location: tr.loc, Point: &travel.Point{X: svcX[tr.loc]}}},
	}
	if h := tr.hint; h != nil {
		v.Hint = &stationtrip.Hint{
			ID: h.id, AfterTask: h.afterTask, Origin: h.origin, IssuedAt: h.issuedAt, ExpiresAt: h.expiresAt,
			PolicyVersion: h.policyVersion, Candidates: h.cands, State: h.state, ConsumedTask: h.consumedTask, ConsumedAt: h.consumedAt,
		}
	}
	return v
}

func (m *svcModel) checkPolicy(t *rapid.T) {
	rec, err := m.policies.Get(bg, svcSite)
	if m.pol == nil {
		if !errors.Is(err, repository.ErrPolicyNotFound) {
			t.Fatalf("policy = %+v, %v; want not found", rec, err)
		}
		return
	}
	p := rec.Policy
	types := make([]string, 0, len(p.EligibleTaskTypes()))
	for _, tt := range p.EligibleTaskTypes() {
		types = append(types, string(tt))
	}
	if err != nil || p.Version() != m.pol.version || p.MaxDetourM() != m.pol.maxDetour || p.MaxCandidates() != m.pol.maxCands ||
		p.HintTTL() != m.pol.ttl || !slices.Equal(types, m.pol.types) || p.VerticalWeight() != usecases.DefaultVerticalWeight {
		t.Fatalf("policy = %+v, %v; model %+v", p.Settings(), err, m.pol)
	}
}

func (m *svcModel) states() []string {
	var s []string
	if m.pol != nil && m.pol.version >= 2 {
		s = append(s, "policy:v2+")
	}
	for _, st := range svcStations {
		if trip := m.stations[st]; trip != nil && trip.hint != nil {
			s = append(s, "hint:"+string(trip.hint.state))
		}
	}
	return s
}

// journey runs the floor's happy path through the same checked commands: a station claims an
// available task, completes it a moment later (which issues a hint when the policy finds
// candidates) and, in most journeys, claims one of the hinted tasks while the hint is live.
// Uniform draws alone almost never get a completion that issues a three-candidate hint and is
// then consumed at rapid's default 100 checks.
func (m *svcModel) journey(t *rapid.T) {
	var open []string
	for _, id := range svcTaskIDs {
		if m.tasks[id].State == repository.TaskAvailable {
			open = append(open, id)
		}
	}
	if len(open) == 0 {
		return
	}
	station := rapid.SampledFrom(svcStations).Draw(t, "journeyStation")
	task := rapid.SampledFrom(open).Draw(t, "journeyTask")
	m.consumeMsg(t, svcMsg{kind: "claimed", id: m.freshEvent(), task: task, station: station})
	m.clock.now = m.clock.now.Add(time.Second)
	m.consumeMsg(t, svcMsg{kind: "completed", id: m.freshEvent(), task: task, station: station})
	trip := m.stations[station]
	if trip == nil || trip.hint == nil || trip.hint.state != stationtrip.StateActive || rapid.IntRange(0, 3).Draw(t, "takeHint") == 0 {
		return
	}
	next := rapid.SampledFrom(trip.hint.cands).Draw(t, "hinted")
	m.consumeMsg(t, svcMsg{kind: "claimed", id: m.freshEvent(), task: string(next.TaskID), station: station})
}

// warmUp declares the policy and makes some tasks available in most runs, through the checked
// commands, so the deep states are not spent waiting for setup.
func (m *svcModel) warmUp(t *rapid.T) {
	if rapid.IntRange(0, 3).Draw(t, "warmUp") == 0 {
		return
	}
	m.declareMatch(t, "none")
	for _, id := range svcTaskIDs {
		if rapid.IntRange(0, 2).Draw(t, "warmTask") > 0 {
			m.consumeMsg(t, svcMsg{kind: "available", id: m.freshEvent(), task: id})
		}
	}
	m.check(t)
}

func runServiceModel(t *testing.T, cov *modelCoverage) {
	rapid.Check(t, func(t *rapid.T) {
		m := newSvcModel(cov)
		m.warmUp(t)
		actions := map[string]func(*rapid.T){
			"available": m.taskAvailable, "available2": m.taskAvailable, "claimed": m.taskClaimed, "completed": m.taskCompleted,
			"completed2": m.taskCompleted, "redeliver": m.redeliver, "invalid": m.invalid, "expire": m.expire,
			"declare": m.declare, "advance": m.advance, "journey": m.journey, "journey2": m.journey,
		}
		if cov == nil {
			actions[""] = m.check
			t.Repeat(actions)
			return
		}
		cov.repeat(t, actions, m.check, m.states)
	})
}

// TestServiceModelProp: random sequences of TaskAvailable / TaskClaimed / TaskCompleted messages,
// redeliveries of the same CloudEvents id, invalid messages, hint expiry runs, policy declarations
// (If-Match absent, current, stale) and clock moves, run through the real use cases over the
// in-memory adapters and the real CloudEvents encoder, agree with an independent model: every
// outcome is the predicted one; a redelivered id is a duplicate that changes nothing and publishes
// nothing; the hint a completion issues lists exactly the model's candidates; the published
// CloudEvents (type, subject, topic, count, HintIssued data) and the stored tasks, trips and policy
// are the model's.
func TestServiceModelProp(t *testing.T) {
	runServiceModel(t, nil)
}

// TestServiceModelPropCoverage: the service generator reaches every outcome of every consumer, a
// consumed, an expired and a superseded hint, a replaced policy and every refusal, at rapid's
// default 100 checks.
func TestServiceModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	runServiceModel(t, cov)
	for _, o := range []string{
		"applied:available", "stale:available", "applied:claimed", "stale:claimed", "applied:completed", "stale:completed",
		"ignored:completed", "duplicate", "invalid", "consumed", "superseded", "noHint", "issued:1", "issued:2", "issued:3",
		"expired:0", "expired:1", "ok:declare", "refused:declare:none", "refused:declare:stale", "refused:declare:invalid",
	} {
		cov.declare(o)
	}
	cov.require(t, "policy:v2+", "hint:Active", "hint:Consumed", "hint:Expired")
}
