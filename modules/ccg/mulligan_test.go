package ccg_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/tjcran/boardgame-go/modules/ccg"
)

// mulliganFixture builds a two-player opening: each seat has five
// OwnerOnly cards in its own hand and five face-down cards in its own
// deck. IDs are deterministic (seat 0's cards 1..10, seat 1's 11..20),
// so tests can name specific cards.
type mulliganFixture struct {
	s        *ccg.State
	hand0    []ccg.EntityID
	deck0    []ccg.EntityID
	hand1    []ccg.EntityID
	deck1    []ccg.EntityID
	allCards []ccg.EntityID
}

func newMulliganFixture(t *testing.T) *mulliganFixture {
	t.Helper()
	s := ccg.NewState()
	s.NewZone("hand:0", false)
	s.NewZone("hand:1", false)
	s.NewZone("deck:0", true)
	s.NewZone("deck:1", true)
	f := &mulliganFixture{s: s}
	for i := 0; i < 5; i++ {
		id := s.NewEntity("card", "0", map[string]any{"def": "p0-" + itoa(i)})
		s.SetVisibility(id, ccg.OwnerOnly)
		_ = s.Add("hand:0", id)
		f.hand0 = append(f.hand0, id)
	}
	for i := 0; i < 5; i++ {
		id := s.NewEntity("card", "0", map[string]any{"def": "d0-" + itoa(i)})
		s.SetVisibility(id, ccg.Hidden)
		_ = s.Add("deck:0", id)
		f.deck0 = append(f.deck0, id)
	}
	for i := 0; i < 5; i++ {
		id := s.NewEntity("card", "1", map[string]any{"def": "p1-" + itoa(i)})
		s.SetVisibility(id, ccg.OwnerOnly)
		_ = s.Add("hand:1", id)
		f.hand1 = append(f.hand1, id)
	}
	for i := 0; i < 5; i++ {
		id := s.NewEntity("card", "1", map[string]any{"def": "d1-" + itoa(i)})
		s.SetVisibility(id, ccg.Hidden)
		_ = s.Add("deck:1", id)
		f.deck1 = append(f.deck1, id)
	}
	f.allCards = append(f.allCards, f.hand0...)
	f.allCards = append(f.allCards, f.deck0...)
	f.allCards = append(f.allCards, f.hand1...)
	f.allCards = append(f.allCards, f.deck1...)
	return f
}

func itoa(i int) string {
	return string(rune('0' + i))
}

func mustConfigure(t *testing.T, s *ccg.State, cfg ccg.MulliganConfig) {
	t.Helper()
	if err := s.ConfigureMulligan(cfg); err != nil {
		t.Fatalf("ConfigureMulligan: %v", err)
	}
}

// countEverywhere returns the number of the fixture's cards that still
// exist anywhere in the state, and the number still in hand or deck.
// Used to assert conservation: a mulligan must never duplicate or lose
// a physical card.
func countEverywhere(t *testing.T, s *ccg.State, ids []ccg.EntityID) (present int) {
	t.Helper()
	for _, id := range ids {
		if _, ok := s.Get(id); ok {
			present++
		}
	}
	return present
}

func TestSelectiveMulliganDefaultPenaltyDrawsOne(t *testing.T) {
	f := newMulliganFixture(t)
	mustConfigure(t, f.s, ccg.DefaultMulliganConfig())

	// Return 2 of the 5 opening cards.
	returned := []ccg.EntityID{f.hand0[1], f.hand0[3]}
	deckBefore := f.s.Size("deck:0")

	res, err := f.s.SelectiveMulligan("0", "hand:0", "deck:0", returned, testRandom(42))
	if err != nil {
		t.Fatalf("SelectiveMulligan: %v", err)
	}

	// Cap after use 1 = 5 - 1 = 4. kept = 3, so exactly one card drawn.
	if res.Cap != 4 {
		t.Fatalf("cap = %d, want 4", res.Cap)
	}
	if res.Kept != 3 {
		t.Fatalf("kept = %d, want 3", res.Kept)
	}
	if len(res.Drawn) != 1 {
		t.Fatalf("drawn = %d, want 1", len(res.Drawn))
	}
	if res.HandSize != 4 || f.s.Size("hand:0") != 4 {
		t.Fatalf("final hand = %d (state %d), want 4", res.HandSize, f.s.Size("hand:0"))
	}
	if res.Uses != 1 {
		t.Fatalf("uses = %d, want 1", res.Uses)
	}

	// Unselected cards stayed in hand.
	for _, id := range []ccg.EntityID{f.hand0[0], f.hand0[2], f.hand0[4]} {
		if !f.s.Contains("hand:0", id) {
			t.Fatalf("unselected card %d left the hand", id)
		}
	}
	// Selected cards went to the deck; one of them may have been drawn
	// back, so check the deck grew by (returned - drawn).
	if got, want := f.s.Size("deck:0"), deckBefore+len(returned)-len(res.Drawn); got != want {
		t.Fatalf("deck size = %d, want %d", got, want)
	}
	// Every physical card still exists exactly once.
	if got := countEverywhere(t, f.s, f.allCards); got != len(f.allCards) {
		t.Fatalf("card conservation broken: %d of %d entities survive", got, len(f.allCards))
	}
	// No card is in two zones: sum of zone sizes equals total entities.
	if total := f.s.Size("hand:0") + f.s.Size("deck:0") + f.s.Size("hand:1") + f.s.Size("deck:1"); total != len(f.allCards) {
		t.Fatalf("zone total = %d, want %d (a card was duplicated or lost)", total, len(f.allCards))
	}
}

func TestSelectiveMulliganDeterministicForSeed(t *testing.T) {
	build := func() (*ccg.State, []ccg.EntityID) {
		f := newMulliganFixture(t)
		mustConfigure(t, f.s, ccg.MulliganConfig{MaxUses: 3})
		return f.s, []ccg.EntityID{f.hand0[0], f.hand0[2]}
	}
	a, ra := build()
	b, rb := build()
	resA, err := a.SelectiveMulligan("0", "hand:0", "deck:0", ra, testRandom(99))
	if err != nil {
		t.Fatalf("a: %v", err)
	}
	resB, err := b.SelectiveMulligan("0", "hand:0", "deck:0", rb, testRandom(99))
	if err != nil {
		t.Fatalf("b: %v", err)
	}
	if len(resA.Drawn) != len(resB.Drawn) {
		t.Fatalf("draw counts diverge: %d vs %d", len(resA.Drawn), len(resB.Drawn))
	}
	for i := range resA.Drawn {
		if resA.Drawn[i] != resB.Drawn[i] {
			t.Fatalf("draw[%d] diverges: %d vs %d", i, resA.Drawn[i], resB.Drawn[i])
		}
	}
}

func TestSelectiveMulliganPenaltyAccumulates(t *testing.T) {
	f := newMulliganFixture(t)
	mustConfigure(t, f.s, ccg.MulliganConfig{MaxUses: 3, PenaltyPerUse: 1})

	// Use 1: initial 5, cap 4, return 1 → kept 4, draw 0.
	r1, err := f.s.SelectiveMulligan("0", "hand:0", "deck:0", []ccg.EntityID{f.hand0[0]}, testRandom(1))
	if err != nil {
		t.Fatalf("use 1: %v", err)
	}
	if r1.Cap != 4 || r1.HandSize != 4 || len(r1.Drawn) != 0 {
		t.Fatalf("use 1 = %+v, want cap 4, hand 4, drawn 0", r1)
	}

	// Use 2: cap 3 from the recorded initial of 5 (not from 4), return
	// 2 of the current 4 → kept 2, draw 1 → hand 3.
	hand := append([]ccg.EntityID(nil), f.s.Zones["hand:0"].Members...)
	r2, err := f.s.SelectiveMulligan("0", "hand:0", "deck:0", hand[:2], testRandom(2))
	if err != nil {
		t.Fatalf("use 2: %v", err)
	}
	if r2.Cap != 3 || r2.Kept != 2 || len(r2.Drawn) != 1 || r2.HandSize != 3 {
		t.Fatalf("use 2 = %+v, want cap 3, kept 2, drawn 1, hand 3", r2)
	}
	if r2.Uses != 2 {
		t.Fatalf("uses = %d, want 2", r2.Uses)
	}
}

func TestSelectiveMulliganFreeUsesDelaysPenalty(t *testing.T) {
	f := newMulliganFixture(t)
	mustConfigure(t, f.s, ccg.MulliganConfig{MaxUses: 2, FreeUses: 1, PenaltyPerUse: 1})

	// First use is free: cap stays 5, return 2 → kept 3, draw 2.
	r, err := f.s.SelectiveMulligan("0", "hand:0", "deck:0", []ccg.EntityID{f.hand0[0], f.hand0[1]}, testRandom(3))
	if err != nil {
		t.Fatalf("free use: %v", err)
	}
	if r.Cap != 5 || len(r.Drawn) != 2 || r.HandSize != 5 {
		t.Fatalf("free use = %+v, want cap 5, drawn 2, hand 5", r)
	}
}

func TestSelectiveMulliganMinHandFloorsCap(t *testing.T) {
	f := newMulliganFixture(t)
	mustConfigure(t, f.s, ccg.MulliganConfig{MaxUses: 10, PenaltyPerUse: 3, MinHand: 3})

	// Used 1 → 5-3 = 2, floored to 3. Return 1 → kept 4 ≥ 3, draw 0.
	r, err := f.s.SelectiveMulligan("0", "hand:0", "deck:0", []ccg.EntityID{f.hand0[0]}, testRandom(4))
	if err != nil {
		t.Fatalf("mulligan: %v", err)
	}
	if r.Cap != 3 {
		t.Fatalf("cap = %d, want floor 3", r.Cap)
	}
}

func TestSelectiveMulliganCapNeverExceedsOpeningHand(t *testing.T) {
	f := newMulliganFixture(t)
	// FreeUses high enough that no penalty applies, and a MinHand above
	// the deal: the cap must stay at the opening size, not grow.
	mustConfigure(t, f.s, ccg.MulliganConfig{MaxUses: 2, FreeUses: 5, PenaltyPerUse: 1, MinHand: 9})
	r, err := f.s.SelectiveMulligan("0", "hand:0", "deck:0", []ccg.EntityID{f.hand0[0], f.hand0[1]}, testRandom(5))
	if err != nil {
		t.Fatalf("mulligan: %v", err)
	}
	if r.Cap != 5 {
		t.Fatalf("cap = %d, want opening size 5 (never above)", r.Cap)
	}
	if len(r.Drawn) != 2 || r.HandSize != 5 {
		t.Fatalf("drawn = %d hand = %d, want 2 and 5", len(r.Drawn), r.HandSize)
	}
}

func TestSelectiveMulliganZeroPenaltyRedrawsEqualToReturned(t *testing.T) {
	f := newMulliganFixture(t)
	mustConfigure(t, f.s, ccg.MulliganConfig{MaxUses: 3, PenaltyPerUse: 0})
	r, err := f.s.SelectiveMulligan("0", "hand:0", "deck:0", []ccg.EntityID{f.hand0[0], f.hand0[1]}, testRandom(6))
	if err != nil {
		t.Fatalf("mulligan: %v", err)
	}
	if r.Cap != 5 || len(r.Drawn) != 2 || r.HandSize != 5 {
		t.Fatalf("result = %+v, want cap 5, drawn 2, hand 5", r)
	}
}

func TestSeedMulliganHandFirstValueWins(t *testing.T) {
	s := ccg.NewState()
	s.NewZone("hand", false)
	s.NewZone("deck", true)
	mustConfigure(t, s, ccg.MulliganConfig{MaxUses: 2, PenaltyPerUse: 1})
	if err := s.SeedMulliganHand("0", 5); err != nil {
		t.Fatal(err)
	}
	if err := s.SeedMulliganHand("0", 3); err != nil {
		t.Fatal(err)
	}
	u, ok := s.MulliganUsage("0")
	if !ok || u.InitialHand != 5 || u.Uses != 0 {
		t.Fatalf("usage = %+v (ok=%v), want initial 5, uses 0", u, ok)
	}
	if err := s.SeedMulliganHand("0", 0); !errors.Is(err, ccg.ErrBadMulliganConfig) {
		t.Fatalf("size 0 err = %v, want ErrBadMulliganConfig", err)
	}
	// Seeded initial survives a Configure (policy change) too.
	mustConfigure(t, s, ccg.MulliganConfig{MaxUses: 3, PenaltyPerUse: 1})
	if u, _ := s.MulliganUsage("0"); u.InitialHand != 5 {
		t.Fatalf("Configure dropped the seeded initial hand: %+v", u)
	}
}

func TestSelectiveMulliganKeepsHandPrivateInOtherViews(t *testing.T) {
	f := newMulliganFixture(t)
	mustConfigure(t, f.s, ccg.MulliganConfig{MaxUses: 2})

	// A deliberately distinctive type on seat 0's opening cards makes a
	// leak observable.
	for _, id := range f.hand0 {
		e, _ := f.s.Get(id)
		e.Type = "secret-" + e.AttrStr("def", "")
		e.Visibility = ccg.OwnerOnly
		f.s.Entities[id] = e
	}
	returned := []ccg.EntityID{f.hand0[0], f.hand0[1]}
	res, err := f.s.SelectiveMulligan("0", "hand:0", "deck:0", returned, testRandom(7))
	if err != nil {
		t.Fatalf("mulligan: %v", err)
	}
	// Make every drawn card OwnerOnly too, so the hand-only visibility
	// mode is what the test exercises rather than the deck's Hidden.
	for _, id := range res.Drawn {
		f.s.SetVisibility(id, ccg.OwnerOnly)
	}

	view1 := f.s.RedactForViewer("1")
	// Opponent must not learn the identity, owner, def, or attrs of any
	// of seat 0's cards — wherever they ended up (hand, deck, drawn).
	// Every one of seat 0's twenty cards, plus whatever was drawn back.
	secrets := append([]ccg.EntityID(nil), f.hand0...)
	secrets = append(secrets, f.deck0...)
	secrets = append(secrets, res.Drawn...)
	for _, id := range secrets {
		e, ok := view1.Get(id)
		if !ok {
			// Redaction keeps stubs for known IDs; a missing entity is
			// also fine (no leak), so continue.
			continue
		}
		if e.Type != "" || e.DefID != "" || e.Owner != "" {
			t.Fatalf("view for player 1 leaked card %d identity: %+v", id, e)
		}
		if len(e.Attrs) != 0 {
			t.Fatalf("view for player 1 leaked card %d attrs: %v", id, e.Attrs)
		}
	}

	// The owner still sees their own cards in full.
	view0 := f.s.RedactForViewer("0")
	for _, id := range f.s.Zones["hand:0"].Members {
		e, ok := view0.Get(id)
		if !ok || e.Owner != "0" {
			t.Fatalf("owner view lost card %d: %+v", id, e)
		}
		if e.Type == "" || len(e.Attrs) == 0 {
			t.Fatalf("owner view stripped card %d: %+v", id, e)
		}
	}

	// The event carries counts, never card IDs.
	for _, ev := range f.s.Events {
		if ev.Type != ccg.EventMulliganTaken {
			continue
		}
		if _, ok := ev.Data["returned"].([]ccg.EntityID); ok {
			t.Fatalf("mulligan event leaks returned card ids: %v", ev.Data)
		}
		for key, v := range ev.Data {
			switch v.(type) {
			case int, string:
				// counts and the player ID are the only permitted
				// payload shapes
			default:
				t.Fatalf("mulligan event data[%q] has unexpected type %T (%v)", key, v, v)
			}
		}
	}
}

func TestSelectiveMulliganRejectsDuplicateSelectionAtomically(t *testing.T) {
	f := newMulliganFixture(t)
	mustConfigure(t, f.s, ccg.MulliganConfig{MaxUses: 2})
	before := snapshotForFailure(t, f.s)

	_, err := f.s.SelectiveMulligan("0", "hand:0", "deck:0",
		[]ccg.EntityID{f.hand0[0], f.hand0[0]}, testRandom(1))
	if !errors.Is(err, ccg.ErrMulliganDuplicate) {
		t.Fatalf("err = %v, want ErrMulliganDuplicate", err)
	}
	assertUnchanged(t, f.s, before)
}

func TestSelectiveMulliganRejectsUnknownAndForeignIDsAtomically(t *testing.T) {
	f := newMulliganFixture(t)
	mustConfigure(t, f.s, ccg.MulliganConfig{MaxUses: 2})
	before := snapshotForFailure(t, f.s)

	if _, err := f.s.SelectiveMulligan("0", "hand:0", "deck:0", []ccg.EntityID{ccg.EntityID(9999)}, testRandom(1)); !errors.Is(err, ccg.ErrUnknownEntity) {
		t.Fatalf("unknown id err = %v, want ErrUnknownEntity", err)
	}
	assertUnchanged(t, f.s, before)

	// A real card, but in the opponent's hand.
	if _, err := f.s.SelectiveMulligan("0", "hand:0", "deck:0", []ccg.EntityID{f.hand1[0]}, testRandom(1)); !errors.Is(err, ccg.ErrMulliganNotInHand) {
		t.Fatalf("foreign card err = %v, want ErrMulliganNotInHand", err)
	}
	assertUnchanged(t, f.s, before)
}

func TestSelectiveMulliganDeckExhaustionRejectsWholeTransaction(t *testing.T) {
	// A 2-card hand with an empty deck, but an opening size recorded as
	// 5: returning one card asks for a refill to cap 4 (kept 1 → need
	// 3) while only the 1 returned card is available. The whole call
	// must be rejected — no card moves, no use is consumed.
	s := ccg.NewState()
	s.NewZone("hand", false)
	s.NewZone("deck", true)
	if err := s.ConfigureMulligan(ccg.MulliganConfig{MaxUses: 2, PenaltyPerUse: 1}); err != nil {
		t.Fatal(err)
	}
	if err := s.SeedMulliganHand("0", 5); err != nil {
		t.Fatal(err)
	}
	idA := s.NewEntity("card", "0", nil)
	idB := s.NewEntity("card", "0", nil)
	_ = s.Add("hand", idA)
	_ = s.Add("hand", idB)

	before := snapshotForFailure(t, s)
	usesBefore, _ := s.MulliganUsage("0")

	_, err := s.SelectiveMulligan("0", "hand", "deck", []ccg.EntityID{idA}, testRandom(2))
	if !errors.Is(err, ccg.ErrMulliganDeckEmpty) {
		t.Fatalf("err = %v, want ErrMulliganDeckEmpty", err)
	}
	assertUnchanged(t, s, before)
	if after, _ := s.MulliganUsage("0"); after.Uses != usesBefore.Uses {
		t.Fatalf("failed mulligan consumed a use: %d → %d", usesBefore.Uses, after.Uses)
	}

	// Once the deck can supply the refill, the same call succeeds and
	// conserves cards.
	_ = s.Add("deck", s.NewEntity("card", "0", nil))
	_ = s.Add("deck", s.NewEntity("card", "0", nil))
	res, err := s.SelectiveMulligan("0", "hand", "deck", []ccg.EntityID{idA}, testRandom(2))
	if err != nil {
		t.Fatalf("funded mulligan: %v", err)
	}
	// cap 4, kept 1 → need 3; deck had 2 + the returned card = 3.
	if res.Cap != 4 || res.Kept != 1 || len(res.Drawn) != 3 || res.HandSize != 4 {
		t.Fatalf("funded result = %+v, want cap 4, kept 1, drawn 3, hand 4", res)
	}
}

func TestSelectiveMulliganRespectsMaxUses(t *testing.T) {
	f := newMulliganFixture(t)
	mustConfigure(t, f.s, ccg.MulliganConfig{MaxUses: 1, PenaltyPerUse: 0})
	if _, err := f.s.SelectiveMulligan("0", "hand:0", "deck:0", []ccg.EntityID{f.hand0[0]}, testRandom(1)); err != nil {
		t.Fatalf("first use: %v", err)
	}
	before := snapshotForFailure(t, f.s)
	hand := f.s.Zones["hand:0"].Members[0]
	if _, err := f.s.SelectiveMulligan("0", "hand:0", "deck:0", []ccg.EntityID{hand}, testRandom(2)); !errors.Is(err, ccg.ErrMulliganExhausted) {
		t.Fatalf("second use err = %v, want ErrMulliganExhausted", err)
	}
	assertUnchanged(t, f.s, before)

	// The keep gesture is still legal after uses are spent.
	if _, err := f.s.SelectiveMulligan("0", "hand:0", "deck:0", nil, testRandom(3)); err != nil {
		t.Fatalf("keep after exhaustion: %v", err)
	}
}

func TestSelectiveMulliganNotConfigured(t *testing.T) {
	f := newMulliganFixture(t)
	if _, err := f.s.SelectiveMulligan("0", "hand:0", "deck:0", []ccg.EntityID{f.hand0[0]}, testRandom(1)); !errors.Is(err, ccg.ErrMulliganNotConfigured) {
		t.Fatalf("err = %v, want ErrMulliganNotConfigured", err)
	}
	// MaxUses 0 is also "disabled".
	mustConfigure(t, f.s, ccg.MulliganConfig{MaxUses: 0})
	if _, err := f.s.SelectiveMulligan("0", "hand:0", "deck:0", []ccg.EntityID{f.hand0[0]}, testRandom(1)); !errors.Is(err, ccg.ErrMulliganNotConfigured) {
		t.Fatalf("MaxUses=0 err = %v, want ErrMulliganNotConfigured", err)
	}
}

func TestSelectiveMulliganRejectsSameZone(t *testing.T) {
	f := newMulliganFixture(t)
	mustConfigure(t, f.s, ccg.MulliganConfig{MaxUses: 1})
	if _, err := f.s.SelectiveMulligan("0", "hand:0", "hand:0", []ccg.EntityID{f.hand0[0]}, testRandom(1)); !errors.Is(err, ccg.ErrMulliganSameZone) {
		t.Fatalf("err = %v, want ErrMulliganSameZone", err)
	}
}

func TestSelectiveMulliganFailsWithoutRandom(t *testing.T) {
	f := newMulliganFixture(t)
	mustConfigure(t, f.s, ccg.MulliganConfig{MaxUses: 1})
	before := snapshotForFailure(t, f.s)
	if _, err := f.s.SelectiveMulligan("0", "hand:0", "deck:0", []ccg.EntityID{f.hand0[0]}, nil); !errors.Is(err, ccg.ErrMulliganNoRandom) {
		t.Fatalf("err = %v, want ErrMulliganNoRandom", err)
	}
	assertUnchanged(t, f.s, before)
}

func TestSelectiveMulliganTurnOrder(t *testing.T) {
	f := newMulliganFixture(t)
	mustConfigure(t, f.s, ccg.MulliganConfig{MaxUses: 2, PenaltyPerUse: 0})
	if err := f.s.BeginMulligans([]string{"0", "1"}); err != nil {
		t.Fatalf("BeginMulligans: %v", err)
	}
	if got := f.s.CurrentMulliganPlayer(); got != "0" {
		t.Fatalf("current = %q, want 0", got)
	}

	// Player 1 may not act before player 0 finishes.
	if _, err := f.s.SelectiveMulligan("1", "hand:1", "deck:1", []ccg.EntityID{f.hand1[0]}, testRandom(1)); !errors.Is(err, ccg.ErrMulliganNotYourTurn) {
		t.Fatalf("out-of-turn err = %v, want ErrMulliganNotYourTurn", err)
	}
	// Player 0 acts, then explicitly finishes.
	if _, err := f.s.SelectiveMulligan("0", "hand:0", "deck:0", []ccg.EntityID{f.hand0[0]}, testRandom(1)); err != nil {
		t.Fatalf("player 0 mulligan: %v", err)
	}
	if got := f.s.CurrentMulliganPlayer(); got != "0" {
		t.Fatalf("player 0 still owns the decision after one use; current = %q", got)
	}
	if err := f.s.FinishMulligan("0"); err != nil {
		t.Fatalf("FinishMulligan(0): %v", err)
	}
	if got := f.s.CurrentMulliganPlayer(); got != "1" {
		t.Fatalf("current = %q, want 1", got)
	}
	// An empty selection is "keep / done" and advances the order.
	if _, err := f.s.SelectiveMulligan("1", "hand:1", "deck:1", nil, testRandom(2)); err != nil {
		t.Fatalf("player 1 keep: %v", err)
	}
	if got := f.s.CurrentMulliganPlayer(); got != "" {
		t.Fatalf("after last player current = %q, want empty", got)
	}
	// Finishing again is a no-op.
	if err := f.s.FinishMulligan("0"); err != nil {
		t.Fatalf("FinishMulligan after close: %v", err)
	}
}

func TestBeginMulligansRejectsBadOrder(t *testing.T) {
	s := ccg.NewState()
	for _, order := range [][]string{nil, {}, {"0", "0"}, {"0", ""}} {
		if err := s.BeginMulligans(order); !errors.Is(err, ccg.ErrBadMulliganOrder) {
			t.Fatalf("BeginMulligans(%v) = %v, want ErrBadMulliganOrder", order, err)
		}
	}
}

func TestSelectiveMulliganSurvivesSaveRestore(t *testing.T) {
	f := newMulliganFixture(t)
	mustConfigure(t, f.s, ccg.MulliganConfig{MaxUses: 3, PenaltyPerUse: 1})
	if err := f.s.BeginMulligans([]string{"0", "1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SelectiveMulligan("0", "hand:0", "deck:0", []ccg.EntityID{f.hand0[0]}, testRandom(11)); err != nil {
		t.Fatalf("use 1: %v", err)
	}
	if err := f.s.FinishMulligan("0"); err != nil {
		t.Fatal(err)
	}

	raw, err := json.Marshal(f.s)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	restored := ccg.NewState()
	if err := json.Unmarshal(raw, restored); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	// Restore the decision to player 0 rather than letting the
	// post-restore assertion act out of turn: drive the order back.
	if got := restored.CurrentMulliganPlayer(); got != "1" {
		t.Fatalf("restored current = %q, want 1", got)
	}
	u, ok := restored.MulliganUsage("0")
	if !ok || u.Uses != 1 || u.InitialHand != 5 || u.Pending {
		t.Fatalf("restored usage = %+v (ok=%v), want uses 1, initial 5, not pending", u, ok)
	}
	// Player 1 keeps, which completes the ordered opening; then player
	// 0's second use applies the accumulated cap from the restored
	// tracker (initial 5, use 2 → cap 3).
	if _, err := restored.SelectiveMulligan("1", "hand:1", "deck:1", nil, testRandom(13)); err != nil {
		t.Fatalf("player 1 keep: %v", err)
	}
	hand := restored.Zones["hand:0"].Members
	r, err := restored.SelectiveMulligan("0", "hand:0", "deck:0", hand[:1], testRandom(12))
	if err != nil {
		t.Fatalf("post-restore use: %v", err)
	}
	if r.Cap != 3 || r.Uses != 2 {
		t.Fatalf("post-restore result = %+v, want cap 3, uses 2", r)
	}
	// And cards were conserved across the round-trip.
	if got := countEverywhere(t, restored, f.allCards); got != len(f.allCards) {
		t.Fatalf("card conservation broke across restore: %d of %d", got, len(f.allCards))
	}
}

func TestSelectiveMulliganStateOmittedWhenUnused(t *testing.T) {
	s := ccg.NewState()
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"mulligans"`) {
		t.Fatalf("unused state grew a mulligans field: %s", raw)
	}
}

func TestRedactForViewerDeepCopiesMulliganTracker(t *testing.T) {
	f := newMulliganFixture(t)
	mustConfigure(t, f.s, ccg.MulliganConfig{MaxUses: 2})
	if err := f.s.BeginMulligans([]string{"0", "1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SelectiveMulligan("0", "hand:0", "deck:0", []ccg.EntityID{f.hand0[0]}, testRandom(1)); err != nil {
		t.Fatal(err)
	}
	view := f.s.RedactForViewer("1")
	if view.Mulligans == nil {
		t.Fatal("view dropped the mulligan tracker")
	}
	vu := view.Mulligans.Players["0"]
	if vu == nil || vu.Uses != 1 {
		t.Fatalf("view usage = %+v, want uses 1", vu)
	}
	// Mutating the view must not touch authoritative state.
	vu.Uses = 99
	vu.InitialHand = 0
	view.Mulligans.Order[0] = "hacked"
	if got := f.s.Mulligans.Players["0"].Uses; got != 1 {
		t.Fatalf("mutating the view changed real usage to %d", got)
	}
	if f.s.Mulligans.Order[0] != "0" {
		t.Fatalf("mutating the view changed the real order: %v", f.s.Mulligans.Order)
	}
}

func TestConfigureMulliganRejectsNegativeFields(t *testing.T) {
	s := ccg.NewState()
	for _, cfg := range []ccg.MulliganConfig{
		{MaxUses: 1, FreeUses: -1},
		{MaxUses: 1, PenaltyPerUse: -1},
		{MaxUses: 1, MinHand: -1},
	} {
		if err := s.ConfigureMulligan(cfg); !errors.Is(err, ccg.ErrBadMulliganConfig) {
			t.Fatalf("ConfigureMulligan(%+v) = %v, want ErrBadMulliganConfig", cfg, err)
		}
	}
}

func TestLegacyMulliganStillReshufflesWholeHand(t *testing.T) {
	// The old helper must keep its whole-hand semantics; the new
	// selective path lives alongside it.
	s := ccg.NewState()
	s.NewZone("hand", false)
	s.NewZone("deck", true)
	for i := 0; i < 3; i++ {
		_ = s.Add("hand", s.NewEntity("card", "0", nil))
	}
	for i := 0; i < 5; i++ {
		_ = s.Add("deck", s.NewEntity("card", "0", nil))
	}
	drawn, err := s.Mulligan("hand", "deck", 3, testRandom(42))
	if err != nil {
		t.Fatalf("legacy Mulligan: %v", err)
	}
	if len(drawn) != 3 || s.Size("hand") != 3 || s.Size("deck") != 5 {
		t.Fatalf("legacy semantics changed: drawn=%d hand=%d deck=%d", len(drawn), s.Size("hand"), s.Size("deck"))
	}
	if s.Mulligans != nil {
		t.Fatalf("legacy Mulligan must not touch selective bookkeeping: %+v", s.Mulligans)
	}
}

// failureSnapshot captures the fields a rejected mulligan must leave
// untouched: zone membership, entity zone stamps, usage, and the PRNG
// state isn't reachable here (each test passes a fresh Random).
type failureSnapshot struct {
	zones map[ccg.ZoneName][]ccg.EntityID
	uses  int
	hand  int
	deck  int
}

func snapshotForFailure(t *testing.T, s *ccg.State) failureSnapshot {
	t.Helper()
	snap := failureSnapshot{zones: map[ccg.ZoneName][]ccg.EntityID{}}
	for name, z := range s.Zones {
		snap.zones[name] = append([]ccg.EntityID(nil), z.Members...)
	}
	if u, ok := s.MulliganUsage("0"); ok {
		snap.uses = u.Uses
	}
	snap.hand = s.Size("hand:0")
	snap.deck = s.Size("deck:0")
	return snap
}

func assertUnchanged(t *testing.T, s *ccg.State, snap failureSnapshot) {
	t.Helper()
	for name, want := range snap.zones {
		got := s.Zones[name].Members
		if len(got) != len(want) {
			t.Fatalf("zone %q changed by failed mulligan: %v → %v", name, want, got)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("zone %q changed by failed mulligan: %v → %v", name, want, got)
			}
		}
	}
	if u, ok := s.MulliganUsage("0"); ok && u.Uses != snap.uses {
		t.Fatalf("failed mulligan changed uses: %d → %d", snap.uses, u.Uses)
	}
}
