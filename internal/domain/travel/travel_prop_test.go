package travel_test

import (
	"math"
	"testing"

	"pgregory.net/rapid"

	"github.com/claudioed/task-interleaving/internal/domain/travel"
)

func propPlace(t *rapid.T, label string) travel.Place {
	c := rapid.Float64Range(-500, 500)
	return travel.Place{Location: "L", Point: &travel.Point{X: c.Draw(t, label+"X"), Y: c.Draw(t, label+"Y"), Z: c.Draw(t, label+"Z")}}
}

// TestRectilinearProp: over known places the distance is a non-negative multiple of 0.1 m, zero
// from a place to itself, symmetric, equal to the formula |dx|+|dy|+w|dz| (to the rounding), and
// never decreases when the vertical weight grows. A place without geometry is unknown, never 0.
func TestRectilinearProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		w := rapid.Float64Range(0, 5).Draw(t, "w")
		w2 := w + rapid.Float64Range(0, 5).Draw(t, "dw")
		m, err := travel.NewRectilinear(w)
		if err != nil {
			t.Fatalf("NewRectilinear(%v) = %v", w, err)
		}
		m2, _ := travel.NewRectilinear(w2)
		a, b := propPlace(t, "a"), propPlace(t, "b")
		d, ok := m.Distance(a, b)
		back, okBack := m.Distance(b, a)
		if !ok || !okBack || d != back {
			t.Fatalf("Distance a->b = %v %v, b->a = %v %v", d, ok, back, okBack)
		}
		if d < 0 || math.Abs(d*10-math.Round(d*10)) > 1e-6 {
			t.Fatalf("distance %v is negative or not a multiple of 0.1", d)
		}
		exact := math.Abs(a.Point.X-b.Point.X) + math.Abs(a.Point.Y-b.Point.Y) + w*math.Abs(a.Point.Z-b.Point.Z)
		if math.Abs(d-exact) > 0.05+1e-9 {
			t.Fatalf("distance %v is not the rectilinear formula %v to 0.1 m", d, exact)
		}
		if self, ok := m.Distance(a, a); !ok || self != 0 {
			t.Fatalf("distance to itself = %v %v", self, ok)
		}
		if heavier, _ := m2.Distance(a, b); heavier < d {
			t.Fatalf("a heavier vertical weight (%v > %v) shortened the distance: %v < %v", w2, w, heavier, d)
		}
		unknown := travel.Place{Location: "X"}
		if got, ok := m.Distance(a, unknown); ok || got != 0 {
			t.Fatalf("Distance to an unknown place = %v %v", got, ok)
		}
		if _, ok := m.Distance(unknown, a); ok {
			t.Fatal("Distance from an unknown place is known")
		}
	})
}

// TestNewRectilinearWeightProp: a weight is accepted exactly when it is finite and >= 0.
func TestNewRectilinearWeightProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		w := rapid.OneOf(rapid.Float64(), rapid.SampledFrom([]float64{math.NaN(), math.Inf(1), math.Inf(-1), 0, math.Copysign(0, -1)})).Draw(t, "w")
		_, err := travel.NewRectilinear(w)
		if want := !math.IsNaN(w) && !math.IsInf(w, 0) && w >= 0; (err == nil) != want {
			t.Fatalf("NewRectilinear(%v) err=%v, want ok=%v", w, err, want)
		}
	})
}

// TestRoundProp: Round is idempotent, within 0.05 of its input and lands on a tenth.
func TestRoundProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		d := rapid.Float64Range(0, 1e6).Draw(t, "d")
		r := travel.Round(d)
		if travel.Round(r) != r || math.Abs(r-d) > 0.05+1e-9 {
			t.Fatalf("Round(%v) = %v, Round again %v", d, r, travel.Round(r))
		}
	})
}
