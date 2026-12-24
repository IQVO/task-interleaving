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

var propKnownTypes = []policy.TaskType{
	policy.TaskPick, policy.TaskPack, policy.TaskRebin, policy.TaskSlam, policy.TaskRelocate, policy.TaskReplenish,
}

func propFloat(t *rapid.T, label string) float64 {
	return rapid.OneOf(
		rapid.SampledFrom([]float64{math.NaN(), math.Inf(1), math.Inf(-1), -1, 0, math.SmallestNonzeroFloat64, 1}),
		rapid.Float64Range(0, 500),
	).Draw(t, label)
}

func propSettings(t *rapid.T) policy.Settings {
	ttl := rapid.OneOf(
		rapid.SampledFrom([]time.Duration{-time.Second, 0, 1, time.Duration(policy.MaxHintTTLSeconds) * time.Second, time.Duration(policy.MaxHintTTLSeconds)*time.Second + 1}),
		rapid.Custom(func(t *rapid.T) time.Duration {
			return time.Duration(rapid.Int64Range(1, 100000).Draw(t, "s")) * time.Second
		}),
	).Draw(t, "ttl")
	types := rapid.SliceOfN(rapid.SampledFrom(append(slices.Clone(propKnownTypes), "", "pick", "BOGUS")), 0, 8).Draw(t, "types")
	return policy.Settings{
		MaxDetourM: propFloat(t, "maxDetour"), MaxCandidates: rapid.IntRange(-1, 7).Draw(t, "maxCandidates"),
		HintTTL: ttl, EligibleTaskTypes: types, VerticalWeight: propFloat(t, "weight"),
	}
}

// propWant is the independent oracle: the first rule the settings break, in the documented order.
func propWant(s policy.Settings) error {
	finite := func(f float64) bool { return !math.IsNaN(f) && !math.IsInf(f, 0) }
	switch {
	case !finite(s.MaxDetourM) || s.MaxDetourM <= 0:
		return policy.ErrInvalidMaxDetour
	case s.MaxCandidates < 1 || s.MaxCandidates > 5:
		return policy.ErrInvalidCandidates
	case s.HintTTL <= 0:
		return policy.ErrInvalidHintTTL
	case s.HintTTL > time.Duration(policy.MaxHintTTLSeconds)*time.Second:
		return policy.ErrHintTTLTooLarge
	case !finite(s.VerticalWeight) || s.VerticalWeight < 0:
		return policy.ErrInvalidWeight
	}
	if len(s.EligibleTaskTypes) == 0 || slices.ContainsFunc(s.EligibleTaskTypes, func(tt policy.TaskType) bool { return !slices.Contains(propKnownTypes, tt) }) {
		return policy.ErrInvalidTaskTypes
	}
	return nil
}

// TestPolicySettingsProp: a policy is built exactly when the settings meet every invariant, and
// then it reads back the same settings (types sorted and de-duplicated); it is immutable
// (WithChanges returns the next version and never alters the receiver, a refused change leaves
// it intact); Restore accepts exactly version >= 1 over valid settings.
func TestPolicySettingsProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := propSettings(t)
		want := propWant(s)
		p, err := policy.New("SITE-1", s)
		if want != nil {
			if !errors.Is(err, want) {
				t.Fatalf("New(%+v) = %v, want %v", s, err, want)
			}
			return
		}
		if err != nil {
			t.Fatalf("New(%+v) = %v, want success", s, err)
		}
		if p.Version() != 1 || p.SiteID() != "SITE-1" {
			t.Fatalf("New: version %d site %s", p.Version(), p.SiteID())
		}
		got := p.Settings()
		wantTypes := slices.Clone(s.EligibleTaskTypes)
		slices.Sort(wantTypes)
		wantTypes = slices.Compact(wantTypes)
		if !slices.Equal(got.EligibleTaskTypes, wantTypes) {
			t.Fatalf("types = %v, want %v", got.EligibleTaskTypes, wantTypes)
		}
		s.EligibleTaskTypes = wantTypes
		if !reflect.DeepEqual(got, s) {
			t.Fatalf("Settings() = %+v, want %+v", got, s)
		}
		for _, tt := range propKnownTypes {
			if p.Eligible(tt) != slices.Contains(wantTypes, tt) {
				t.Fatalf("Eligible(%s) disagrees with %v", tt, wantTypes)
			}
		}
		checkNextVersion(t, p)
		checkRestore(t, p, s)
	})
}

func checkNextVersion(t *rapid.T, p policy.Policy) {
	before := p.Settings()
	next := propSettings(t)
	got, err := p.WithChanges(next)
	if want := propWant(next); want != nil {
		if !errors.Is(err, want) {
			t.Fatalf("WithChanges(%+v) = %v, want %v", next, err, want)
		}
	} else {
		if err != nil || got.Version() != p.Version()+1 || got.SiteID() != p.SiteID() {
			t.Fatalf("WithChanges(%+v) = v%d %v", next, got.Version(), err)
		}
	}
	if p.Version() != 1 || !reflect.DeepEqual(p.Settings(), before) {
		t.Fatalf("WithChanges altered the receiver: v%d %+v, was %+v", p.Version(), p.Settings(), before)
	}
}

func checkRestore(t *rapid.T, p policy.Policy, s policy.Settings) {
	version := rapid.Int64Range(-2, 1000).Draw(t, "version")
	r, err := policy.Restore(p.SiteID(), s, version)
	if version < 1 {
		if !errors.Is(err, policy.ErrInvalidVersion) {
			t.Fatalf("Restore(version %d) = %v, want ErrInvalidVersion", version, err)
		}
		return
	}
	if err != nil || r.Version() != version || !reflect.DeepEqual(r.Settings(), p.Settings()) {
		t.Fatalf("Restore(version %d) = %+v, %v", version, r, err)
	}
}

// TestPolicyDoesNotAliasInputProp: mutating the caller's slice or the one returned by an
// accessor never changes the policy.
func TestPolicyDoesNotAliasInputProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		types := rapid.SliceOfNDistinct(rapid.SampledFrom(propKnownTypes), 1, 6, func(tt policy.TaskType) policy.TaskType { return tt }).Draw(t, "types")
		p, err := policy.New("S", policy.Settings{MaxDetourM: 10, MaxCandidates: 3, HintTTL: time.Minute, EligibleTaskTypes: types})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		want := p.EligibleTaskTypes()
		for i := range types {
			types[i] = "BOGUS"
		}
		out := p.EligibleTaskTypes()
		for i := range out {
			out[i] = "BOGUS"
		}
		st := p.Settings()
		for i := range st.EligibleTaskTypes {
			st.EligibleTaskTypes[i] = "BOGUS"
		}
		if got := p.EligibleTaskTypes(); !slices.Equal(got, want) {
			t.Fatalf("policy changed through an alias: %v, want %v", got, want)
		}
	})
}
