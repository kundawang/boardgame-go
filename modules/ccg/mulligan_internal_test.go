package ccg

import (
	"errors"
	"testing"

	"github.com/tjcran/boardgame-go/core"
)

// coreRandom mirrors the ccg_test helper: a *core.Random wrapping a
// caller-owned state cell so the test can read the advanced state.
func coreRandom(seed *uint64) *core.Random {
	return core.NewRandomFromState(seed)
}

// White-box tests for the cap formula and the PRNG-restore guarantee.
// These live in the package (not ccg_test) only because the formula
// helper is unexported; everything else is exercised through the public
// API from mulligan_test.go.

func TestHandCapFormula(t *testing.T) {
	cases := []struct {
		name          string
		cfg           MulliganConfig
		initial, used int
		want          int
	}{
		{"first use costs a card", MulliganConfig{PenaltyPerUse: 1}, 5, 1, 4},
		{"second use costs another", MulliganConfig{PenaltyPerUse: 1}, 5, 2, 3},
		{"no penalty", MulliganConfig{PenaltyPerUse: 0}, 5, 3, 5},
		{"free first use", MulliganConfig{FreeUses: 1, PenaltyPerUse: 1}, 5, 1, 5},
		{"penalty after free use", MulliganConfig{FreeUses: 1, PenaltyPerUse: 1}, 5, 2, 4},
		{"free uses beyond current", MulliganConfig{FreeUses: 4, PenaltyPerUse: 1}, 5, 2, 5},
		{"min floors", MulliganConfig{PenaltyPerUse: 3, MinHand: 2}, 5, 2, 2},
		{"min cannot exceed initial", MulliganConfig{MinHand: 9}, 5, 1, 5},
		{"never negative", MulliganConfig{PenaltyPerUse: 100}, 5, 2, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.cfg.handCap(tc.initial, tc.used); got != tc.want {
				t.Fatalf("handCap(%d, %d) with %+v = %d, want %d",
					tc.initial, tc.used, tc.cfg, got, tc.want)
			}
		})
	}
}

// TestSelectiveMulliganFailureDoesNotAdvancePRNG pins the "no half
// mulligan, no burned random step" guarantee on the validation-failure
// path: a rejected selection must leave the PRNG cell untouched, so the
// next legitimately-drawn shuffle is identical to one that never saw the
// failed attempt.
func TestSelectiveMulliganFailureDoesNotAdvancePRNG(t *testing.T) {
	build := func() *State {
		s := NewState()
		s.NewZone("hand", false)
		s.NewZone("deck", true)
		if err := s.ConfigureMulligan(DefaultMulliganConfig()); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 5; i++ {
			_ = s.Add("hand", s.NewEntity("card", "0", nil))
		}
		for i := 0; i < 10; i++ {
			_ = s.Add("deck", s.NewEntity("card", "0", nil))
		}
		return s
	}

	// Path A: fail a duplicate selection, then take a real mulligan.
	a := build()
	seedA := uint64(42)
	rA := coreRandom(&seedA)
	hand := append([]EntityID(nil), a.Zones["hand"].Members...)
	if _, err := a.SelectiveMulligan("0", "hand", "deck", []EntityID{hand[0], hand[0]}, rA); !errors.Is(err, ErrMulliganDuplicate) {
		t.Fatalf("expected duplicate rejection, got %v", err)
	}
	if got := rA.State(); got != seedA {
		t.Fatalf("failed mulligan advanced the PRNG: state %d, want %d", got, seedA)
	}
	resA, err := a.SelectiveMulligan("0", "hand", "deck", []EntityID{hand[0]}, rA)
	if err != nil {
		t.Fatalf("real mulligan A: %v", err)
	}

	// Path B: no failed attempt, same seed.
	b := build()
	seedB := uint64(42)
	rB := coreRandom(&seedB)
	resB, err := b.SelectiveMulligan("0", "hand", "deck", []EntityID{hand[0]}, rB)
	if err != nil {
		t.Fatalf("real mulligan B: %v", err)
	}

	// Identical draws prove the PRNG stream was not disturbed by the
	// rejected call.
	if len(resA.Drawn) != len(resB.Drawn) {
		t.Fatalf("draw counts diverge: %d vs %d", len(resA.Drawn), len(resB.Drawn))
	}
	for i := range resA.Drawn {
		if resA.Drawn[i] != resB.Drawn[i] {
			t.Fatalf("draw[%d] diverges: %d vs %d", i, resA.Drawn[i], resB.Drawn[i])
		}
	}
	if rA.State() != rB.State() {
		t.Fatalf("PRNG end state diverges: %d vs %d", rA.State(), rB.State())
	}
}
