package money

import (
	"errors"
	"math"
	"math/rand/v2"
	"testing"
)

func TestSubAndNegate(t *testing.T) {
	a, _ := New(100, "BRL")
	b, _ := New(30, "BRL")
	diff, err := a.Sub(b)
	if err != nil || diff.Amount() != 70 {
		t.Fatalf("sub = %v, %v", diff, err)
	}
	minimum, _ := New(math.MinInt64, "BRL")
	if _, err := minimum.Negate(); !errors.Is(err, ErrOverflow) {
		t.Fatalf("negate min: %v", err)
	}
}

func TestCompare(t *testing.T) {
	a, _ := New(1, "BRL")
	b, _ := New(2, "BRL")
	if c, _ := a.Compare(b); c != -1 {
		t.Fatalf("compare = %d", c)
	}
	usd, _ := New(1, "USD")
	if _, err := a.Compare(usd); !errors.Is(err, ErrAssetMismatch) {
		t.Fatalf("compare mismatch: %v", err)
	}
}

func TestPropertyAddIsCommutativeAndSubIsInverse(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 13))
	for range 10_000 {
		a, _ := New(r.Int64N(1<<52)-(1<<51), "BRL")
		b, _ := New(r.Int64N(1<<52)-(1<<51), "BRL")
		ab, err1 := a.Add(b)
		ba, err2 := b.Add(a)
		if err1 != nil || err2 != nil || ab != ba {
			t.Fatalf("commutativity: %v %v", ab, ba)
		}
		back, err := ab.Sub(b)
		if err != nil || back != a {
			t.Fatalf("inverse: (%v+%v)-%v = %v", a, b, b, back)
		}
	}
}
