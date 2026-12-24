package policy_test

import (
	"errors"
	"math"
	"reflect"
	"slices"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/task-interleaving/internal/domain/policy"
)

// chainTypesSorted is the set of known task types in byte order, written out by hand: the model's
// normalisation walks it and keeps what the input holds, so it never calls slices.Sort/Compact.
var chainTypesSorted = []policy.TaskType{"PACK", "PICK", "REBIN", "RELOCATE", "REPLENISH", "SLAM"}

var chainTTLCeiling = time.Duration(policy.MaxHintTTLSeconds) * time.Second

// chainFaults lists the settings rules; a draw breaks at most one, so the expected error does not
// depend on the order the aggregate checks them in.
var chainFaults = []string{"detour", "candidates", "ttl", "ttlCeiling", "weight", "types"}

// chainView is everything a Policy exposes, read through its getters.
type chainView struct {
	Site       policy.SiteID
	Version    int64
	MaxDetourM float64
	MaxCands   int
	TTL        time.Duration
	Weight     float64
	Types      []policy.TaskType
	Settings   policy.Settings
}

func viewOfPolicy(p policy.Policy) chainView {
	return chainView{
		Site: p.SiteID(), Version: p.Version(), MaxDetourM: p.MaxDetourM(), MaxCands: p.MaxCandidates(),
		TTL: p.HintTTL(), Weight: p.VerticalWeight(), Types: p.EligibleTaskTypes(), Settings: p.Settings(),
	}
}

// chainExpect is the model's view of a policy: the declared settings with the types normalised.
func chainExpect(site policy.SiteID, s policy.Settings, version int64) chainView {
	var types []policy.TaskType
	for _, known := range chainTypesSorted {
		if slices.Contains(s.EligibleTaskTypes, known) {
			types = append(types, known)
		}
	}
	norm := policy.Settings{
		MaxDetourM: s.MaxDetourM, MaxCandidates: s.MaxCandidates, HintTTL: s.HintTTL,
		EligibleTaskTypes: types, VerticalWeight: s.VerticalWeight,
	}
	return chainView{
		Site: site, Version: version, MaxDetourM: s.MaxDetourM, MaxCands: s.MaxCandidates,
		TTL: s.HintTTL, Weight: s.VerticalWeight, Types: types, Settings: norm,
	}
}

// chainSettings draws valid settings on and inside the documented bounds, then breaks the named rule.
func chainSettings(t *rapid.T, fault string) (policy.Settings, error) {
	s := policy.Settings{
		MaxDetourM:    rapid.SampledFrom([]float64{math.SmallestNonzeroFloat64, 0.1, 1, 25, 500, math.MaxFloat64}).Draw(t, "detour"),
		MaxCandidates: rapid.IntRange(1, 5).Draw(t, "cands"),
		HintTTL: rapid.OneOf(
			rapid.SampledFrom([]time.Duration{1, time.Second, chainTTLCeiling}),
			rapid.Custom(func(t *rapid.T) time.Duration {
				return time.Duration(rapid.Int64Range(1, 7200).Draw(t, "ttlS")) * time.Second
			}),
		).Draw(t, "ttl"),
		VerticalWeight:    rapid.SampledFrom([]float64{0, math.SmallestNonzeroFloat64, 1, 2.5, math.MaxFloat64}).Draw(t, "weight"),
		EligibleTaskTypes: rapid.SliceOfN(rapid.SampledFrom(chainTypesSorted), 1, 8).Draw(t, "types"),
	}
	switch fault {
	case "detour":
		s.MaxDetourM = rapid.SampledFrom([]float64{0, -1, math.NaN(), math.Inf(1), math.Inf(-1)}).Draw(t, "badDetour")
		return s, policy.ErrInvalidMaxDetour
	case "candidates":
		s.MaxCandidates = rapid.SampledFrom([]int{-1, 0, 6, 7}).Draw(t, "badCands")
		return s, policy.ErrInvalidCandidates
	case "ttl":
		s.HintTTL = rapid.SampledFrom([]time.Duration{0, -1, -time.Hour}).Draw(t, "badTTL")
		return s, policy.ErrInvalidHintTTL
	case "ttlCeiling":
		s.HintTTL = chainTTLCeiling + rapid.SampledFrom([]time.Duration{1, time.Second}).Draw(t, "overTTL")
		return s, policy.ErrHintTTLTooLarge
	case "weight":
		s.VerticalWeight = rapid.SampledFrom([]float64{-math.SmallestNonzeroFloat64, -1, math.NaN(), math.Inf(1)}).Draw(t, "badWeight")
		return s, policy.ErrInvalidWeight
	case "types":
		bad := rapid.SampledFrom([]policy.TaskType{"", "pick", "BOGUS"}).Draw(t, "badType")
		s.EligibleTaskTypes = rapid.SampledFrom([][]policy.TaskType{nil, {}, {bad}, {policy.TaskPick, bad}}).Draw(t, "badTypes")
		return s, policy.ErrInvalidTaskTypes
	}
	return s, nil
}

func drawChainFault(t *rapid.T) string {
	if rapid.IntRange(0, 2).Draw(t, "faulty") == 0 {
		return rapid.SampledFrom(chainFaults).Draw(t, "fault")
	}
	return ""
}

// policyChain is the harness of the declaration chain as DeclarePolicy runs it: a first New, then
// WithChanges against the current version; a refused change keeps the current version.
type policyChain struct {
	cov  *modelCoverage
	cur  policy.Policy
	want chainView
	// prev is the version before the last accepted change, with what it must still read.
	prev     *policy.Policy
	prevWant chainView
	sites    int
}

func (h *policyChain) declare(t *rapid.T) {
	h.sites++
	site := policy.SiteID(rapid.SampledFrom([]string{"SITE-1", "S", "WH-07", "a\u00e9b"}).Draw(t, "site"))
	var want error
	if bad := rapid.IntRange(0, 4).Draw(t, "badSite"); bad == 0 {
		site, want = policy.SiteID(rapid.SampledFrom([]string{"", "S 1", "a/b", "S\x00"}).Draw(t, "badSiteID")), policy.ErrInvalidSiteID
	}
	fault := ""
	if want == nil {
		fault = drawChainFault(t)
	}
	s, sErr := chainSettings(t, fault)
	if want == nil {
		want = sErr
	}
	p, err := policy.New(site, s)
	if want != nil {
		if !errors.Is(err, want) {
			t.Fatalf("New(%q, %+v) = %v, want %v", site, s, err, want)
		}
		h.cov.ran("refused:declare")
		return
	}
	if err != nil {
		t.Fatalf("New(%q, %+v) = %v, want success", site, s, err)
	}
	s.EligibleTaskTypes = append(s.EligibleTaskTypes, "BOGUS") // the caller's slice is not the policy's
	h.cur, h.want, h.prev = p, chainExpect(site, s, 1), nil
	h.cov.ran("ok:declare")
}

func (h *policyChain) change(t *rapid.T) {
	fault := drawChainFault(t)
	s, want := chainSettings(t, fault)
	before := h.cur
	next, err := h.cur.WithChanges(s)
	if want != nil {
		if !errors.Is(err, want) {
			t.Fatalf("WithChanges(%+v) = %v, want %v", s, err, want)
		}
		h.cov.ran("refused:change:" + fault)
		return
	}
	if err != nil {
		t.Fatalf("WithChanges(%+v) = %v, want success", s, err)
	}
	h.prev, h.prevWant = &before, h.want
	h.cur, h.want = next, chainExpect(h.want.Site, s, h.want.Version+1)
	h.cov.ran("ok:change")
}

// restore round-trips the current policy through Restore(site, settings, version), and refuses a
// version below 1 or a bad site with their own error.
func (h *policyChain) restore(t *rapid.T) {
	site, version := h.cur.SiteID(), h.cur.Version()
	var want error
	switch rapid.IntRange(0, 3).Draw(t, "restoreKind") {
	case 1:
		version, want = rapid.SampledFrom([]int64{0, -1, math.MinInt64}).Draw(t, "badVersion"), policy.ErrInvalidVersion
	case 2:
		site, want = "", policy.ErrInvalidSiteID
	}
	r, err := policy.Restore(site, h.cur.Settings(), version)
	if want != nil {
		if !errors.Is(err, want) {
			t.Fatalf("Restore(%q, v%d) = %v, want %v", site, version, err, want)
		}
		h.cov.ran("refused:restore")
		return
	}
	if err != nil || !reflect.DeepEqual(viewOfPolicy(r), h.want) {
		t.Fatalf("Restore(Settings(), Version()) = %+v, %v; want %+v", viewOfPolicy(r), err, h.want)
	}
	h.cov.ran("ok:restore")
}

// observe scribbles over every slice a getter returns and asks Eligible about every type.
func (h *policyChain) observe(t *rapid.T) {
	types := h.cur.EligibleTaskTypes()
	for i := range types {
		types[i] = "BOGUS"
	}
	st := h.cur.Settings()
	for i := range st.EligibleTaskTypes {
		st.EligibleTaskTypes[i] = "BOGUS"
	}
	for _, tt := range append(slices.Clone(chainTypesSorted), "", "pick", "BOGUS") {
		if got := h.cur.Eligible(tt); got != slices.Contains(h.want.Types, tt) {
			t.Fatalf("Eligible(%q) = %v for types %v", tt, got, h.want.Types)
		}
		if tt.Valid() != slices.Contains(chainTypesSorted, tt) {
			t.Fatalf("TaskType(%q).Valid() = %v", tt, tt.Valid())
		}
	}
	h.check(t)
}

// check: the current policy reads exactly the model; the previous version is untouched by the
// change that followed it (immutability); versions start at 1.
func (h *policyChain) check(t *rapid.T) {
	if got := viewOfPolicy(h.cur); !reflect.DeepEqual(got, h.want) {
		t.Fatalf("policy =\n%+v\nmodel\n%+v", got, h.want)
	}
	if h.prev != nil {
		if got := viewOfPolicy(*h.prev); !reflect.DeepEqual(got, h.prevWant) || h.prevWant.Version+1 != h.want.Version {
			t.Fatalf("previous version changed: %+v, model %+v", got, h.prevWant)
		}
	}
	if h.want.Version < 1 {
		t.Fatalf("version %d below 1", h.want.Version)
	}
}

func (h *policyChain) states() []string {
	s := []string{"version:1"}
	if h.want.Version >= 2 {
		s = append(s, "version:2+")
	}
	if h.want.Version >= 4 {
		s = append(s, "version:4+")
	}
	if h.sites >= 2 {
		s = append(s, "redeclared")
	}
	return s
}

func runPolicyChain(t *testing.T, cov *modelCoverage) {
	rapid.Check(t, func(t *rapid.T) {
		s, _ := chainSettings(t, "")
		p, err := policy.New("SITE-1", s)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		h := &policyChain{cov: cov, cur: p, want: chainExpect("SITE-1", s, 1), sites: 1}
		actions := map[string]func(*rapid.T){
			"declare": h.declare, "change": h.change, "change2": h.change, "restore": h.restore, "observe": h.observe,
		}
		if cov == nil {
			actions[""] = h.check
			t.Repeat(actions)
			return
		}
		cov.repeat(t, actions, h.check, h.states)
	})
}

// TestPolicyChainModelProp: a declaration chain (New, then WithChanges against the current
// version, Restore of what is stored, redeclaring on another site) keeps every policy equal to the
// model: settings read back as declared with the types sorted and de-duplicated, the version is 1
// at declaration and +1 per accepted change, a refused declaration or change answers the broken
// rule's error and leaves the current version as it was, an earlier version never changes, and
// Restore(SiteID(), Settings(), Version()) rebuilds the same policy.
func TestPolicyChainModelProp(t *testing.T) {
	runPolicyChain(t, nil)
}

// TestPolicyChainModelPropCoverage: the chain generator runs every command, every refusal rule and
// both outcomes of each command, and reaches long chains (version 4+) and redeclarations, at
// rapid's default 100 checks.
func TestPolicyChainModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	runPolicyChain(t, cov)
	for _, f := range chainFaults {
		cov.declare("refused:change:" + f)
	}
	for _, o := range []string{"ok:change", "ok:declare", "refused:declare", "ok:restore", "refused:restore"} {
		cov.declare(o)
	}
	cov.require(t, "version:1", "version:2+", "version:4+", "redeclared")
}
