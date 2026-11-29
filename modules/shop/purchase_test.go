package shop_test

import (
	"errors"
	"testing"

	"github.com/tjcran/boardgame-go/modules/ccg"
	"github.com/tjcran/boardgame-go/modules/economy"
	"github.com/tjcran/boardgame-go/modules/shop"
)

// newPurchaseState builds a fixed shop: two equally priced cards in the
// market Slots, a capped hand zone, and a two-kind basket (sun/moon)
// owned by one player. Returns the shop, state, slot ids, and basket.
func newPurchaseState(t *testing.T, handCap int) (shop.Shop, *ccg.State, ccg.EntityID, ccg.EntityID, economy.Basket) {
	t.Helper()
	s := ccg.NewState()
	s.NewZone("market", false)
	s.NewZone("stock", true)
	s.NewZone("hand", false)
	if handCap > 0 {
		s.Zones["hand"].Capacity = handCap
	}
	playerID := s.NewEntity("player", "0", nil)

	cardA := s.NewEntity("card", "", map[string]any{"cost": 2})
	cardB := s.NewEntity("card", "", map[string]any{"cost": 2})
	if err := s.Add("market", cardA); err != nil {
		t.Fatalf("Add cardA: %v", err)
	}
	if err := s.Add("market", cardB); err != nil {
		t.Fatalf("Add cardB: %v", err)
	}

	basket := economy.Basket{Pools: map[string]economy.Pool{
		"sun":  {Owner: playerID, Kind: "sun"},
		"moon": {Owner: playerID, Kind: "moon"},
	}}
	sh := shop.Shop{Slots: "market", Stock: "stock", Size: 5}
	return sh, s, cardA, cardB, basket
}

// counterEventKinds returns the kinds of every counter_changed event
// in publish order, mirroring the economy basket tests.
func counterEventKinds(s *ccg.State) []string {
	var kinds []string
	for _, ev := range s.Events {
		if ev.Type == ccg.EventCounterChanged {
			kinds = append(kinds, ev.Data["kind"].(string))
		}
	}
	return kinds
}

// TestBuyAtomicSuccessChargesOnceAndMoves is the happy path: balances
// are deducted exactly once, the item lands in the destination, and its
// freeze flag is cleared.
func TestBuyAtomicSuccessChargesOnceAndMoves(t *testing.T) {
	sh, s, cardA, _, basket := newPurchaseState(t, 0)
	basket.Pools["sun"].Set(s, 5)
	cost := economy.Cost{"sun": 2}
	eventsBefore := len(s.Events)

	if err := sh.BuyAtomic(s, cardA, "hand", basket, cost); err != nil {
		t.Fatalf("BuyAtomic: %v", err)
	}
	if got := basket.Pools["sun"].Current(s); got != 3 {
		t.Errorf("sun after buying a 2-cost card with 5 = %d, want 3", got)
	}
	if s.Contains("market", cardA) {
		t.Errorf("bought item should leave Slots")
	}
	if !s.Contains("hand", cardA) {
		t.Errorf("bought item should land in hand")
	}
	// Exactly one sun deduction event from the purchase itself —
	// settled once (Set at setup already fired its own event).
	got := counterEventKinds(s)[eventsBefore:]
	if len(got) != 1 || got[0] != "sun" {
		t.Errorf("expected exactly one sun counter event from the buy, got %v", got)
	}
}

// TestBuyAtomicExactBalanceSucceeds: balance equal to price is legal
// and lands the pool on exactly zero.
func TestBuyAtomicExactBalanceSucceeds(t *testing.T) {
	sh, s, cardA, _, basket := newPurchaseState(t, 0)
	basket.Pools["sun"].Set(s, 2)

	if err := sh.BuyAtomic(s, cardA, "hand", basket, economy.Cost{"sun": 2}); err != nil {
		t.Fatalf("BuyAtomic at exact balance: %v", err)
	}
	if got := basket.Pools["sun"].Current(s); got != 0 {
		t.Errorf("sun after exact-balance buy = %d, want 0", got)
	}
	if !s.Contains("hand", cardA) {
		t.Errorf("bought item should land in hand")
	}
}

// TestBuyAtomicTwoKindsSecondKindShortfallChangesNothing is the
// fixed-shop, two-resource rejection the brief calls out: sun covers
// the first kind but moon cannot cover the second. After the refusal
// BOTH balances must be intact, the item must stay in its slot, the
// freeze flag must survive, and no event may have fired.
func TestBuyAtomicTwoKindsSecondKindShortfallChangesNothing(t *testing.T) {
	sh, s, cardA, cardB, basket := newPurchaseState(t, 0)
	basket.Pools["sun"].Set(s, 3)
	basket.Pools["moon"].Set(s, 0)
	if err := sh.Freeze(s, cardA); err != nil {
		t.Fatalf("Freeze: %v", err)
	}
	eventsBefore := len(s.Events)

	cost := economy.Cost{"sun": 1, "moon": 2}
	err := sh.BuyAtomic(s, cardA, "hand", basket, cost)
	if !errors.Is(err, economy.ErrInsufficient) {
		t.Fatalf("shortfall should wrap ErrInsufficient, got %v", err)
	}

	// Both balances unchanged — the affordable kind was not deducted
	// ahead of the failing one.
	if got := basket.Pools["sun"].Current(s); got != 3 {
		t.Errorf("sun after rejected buy = %d, want 3 (no partial spend)", got)
	}
	if got := basket.Pools["moon"].Current(s); got != 0 {
		t.Errorf("moon after rejected buy = %d, want 0", got)
	}
	// Slot untouched: cardA still in market alongside cardB.
	if !s.Contains("market", cardA) || !s.Contains("market", cardB) {
		t.Errorf("rejected buy must leave both items in their slots")
	}
	if s.Contains("hand", cardA) {
		t.Errorf("rejected buy must not move the item")
	}
	if s.Size("market") != 2 {
		t.Errorf("market size after rejected buy = %d, want 2", s.Size("market"))
	}
	// Freeze marker preserved.
	if !sh.IsFrozen(s, cardA) {
		t.Errorf("rejected buy must preserve the freeze flag")
	}
	// No counter events from the refused transaction.
	if len(s.Events) != eventsBefore {
		t.Errorf("rejected buy must publish no events; got %d new", len(s.Events)-eventsBefore)
	}

	// Now fund moon fully and retry the same item: it must settle
	// exactly once and succeed.
	basket.Pools["moon"].Set(s, 2)
	retryEventsBefore := len(s.Events)
	if err := sh.BuyAtomic(s, cardA, "hand", basket, cost); err != nil {
		t.Fatalf("retry after funding: %v", err)
	}
	if got := basket.Pools["sun"].Current(s); got != 2 {
		t.Errorf("sun after successful retry = %d, want 2", got)
	}
	if got := basket.Pools["moon"].Current(s); got != 0 {
		t.Errorf("moon after successful retry = %d, want 0", got)
	}
	if !s.Contains("hand", cardA) {
		t.Errorf("retry should move cardA to hand")
	}
	if sh.IsFrozen(s, cardA) {
		t.Errorf("successful buy should clear the freeze flag")
	}
	// Sorted-kind event order, one deduction per kind — single settlement.
	got := counterEventKinds(s)[retryEventsBefore:]
	want := []string{"moon", "sun"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("payment event order = %v, want %v", got, want)
		}
	}
}

// TestBuyAtomicSamePriceTwoItemsAreIndependent: two items sharing one
// price each have a determined result — first buy succeeds, the second
// buys the other slot; neither item's purchase affects the other's
// price or placement.
func TestBuyAtomicSamePriceTwoItemsAreIndependent(t *testing.T) {
	sh, s, cardA, cardB, basket := newPurchaseState(t, 0)
	basket.Pools["sun"].Set(s, 4) // exactly two 2-cost purchases

	if err := sh.BuyAtomic(s, cardA, "hand", basket, economy.Cost{"sun": 2}); err != nil {
		t.Fatalf("first BuyAtomic: %v", err)
	}
	if err := sh.BuyAtomic(s, cardB, "hand", basket, economy.Cost{"sun": 2}); err != nil {
		t.Fatalf("second BuyAtomic: %v", err)
	}
	if got := basket.Pools["sun"].Current(s); got != 0 {
		t.Errorf("sun after two 2-cost buys = %d, want 0", got)
	}
	if !s.Contains("hand", cardA) || !s.Contains("hand", cardB) {
		t.Errorf("both same-priced items should be in hand")
	}
	if s.Size("market") != 0 {
		t.Errorf("market should be empty, size = %d", s.Size("market"))
	}
}

// TestBuyAtomicSoldOutThenRepeatBuyRejectsCleanly models the
// concurrent-same-item / repeat-purchase case: after the item leaves
// its slot, the second transaction must be refused with ErrNotInSlots
// and must not charge anything.
func TestBuyAtomicSoldOutThenRepeatBuyRejectsCleanly(t *testing.T) {
	sh, s, cardA, cardB, basket := newPurchaseState(t, 0)
	basket.Pools["sun"].Set(s, 5)
	cost := economy.Cost{"sun": 2}

	if err := sh.BuyAtomic(s, cardA, "hand", basket, cost); err != nil {
		t.Fatalf("first BuyAtomic: %v", err)
	}
	sunAfterFirst := basket.Pools["sun"].Current(s)
	eventsBefore := len(s.Events)

	// Repeat the same purchase — the item is no longer in Slots (as it
	// would also look to a racing move that lost the item).
	err := sh.BuyAtomic(s, cardA, "hand", basket, cost)
	if !errors.Is(err, shop.ErrNotInSlots) {
		t.Fatalf("repeat buy should return ErrNotInSlots, got %v", err)
	}
	if got := basket.Pools["sun"].Current(s); got != sunAfterFirst {
		t.Errorf("refused repeat buy changed balance: %d -> %d", sunAfterFirst, got)
	}
	if len(s.Events) != eventsBefore {
		t.Errorf("refused repeat buy must publish no events")
	}
	// The other slot is unaffected and remains purchasable.
	if err := sh.BuyAtomic(s, cardB, "hand", basket, cost); err != nil {
		t.Fatalf("buying the remaining slot: %v", err)
	}
	if got := basket.Pools["sun"].Current(s); got != 1 {
		t.Errorf("sun after two successful buys = %d, want 1", got)
	}
}

// TestBuyAtomicRejectsUnknownDestinationBeforePayment: a missing
// destination zone must fail with ccg.ErrUnknownZone without touching
// balances, slots, or events.
func TestBuyAtomicRejectsUnknownDestinationBeforePayment(t *testing.T) {
	sh, s, cardA, cardB, basket := newPurchaseState(t, 0)
	basket.Pools["sun"].Set(s, 5)
	eventsBefore := len(s.Events)

	err := sh.BuyAtomic(s, cardA, "void", basket, economy.Cost{"sun": 2})
	if !errors.Is(err, ccg.ErrUnknownZone) {
		t.Fatalf("unknown destination should return ccg.ErrUnknownZone, got %v", err)
	}
	if got := basket.Pools["sun"].Current(s); got != 5 {
		t.Errorf("failed destination must not charge; sun = %d, want 5", got)
	}
	if !s.Contains("market", cardA) || !s.Contains("market", cardB) {
		t.Errorf("items must stay in Slots after failed destination")
	}
	if len(s.Events) != eventsBefore {
		t.Errorf("failed destination must publish no events")
	}
}

// TestBuyAtomicRejectsFullDestinationBeforePayment: a capped, full
// destination fails with ccg.ErrZoneFull and charges nothing.
func TestBuyAtomicRejectsFullDestinationBeforePayment(t *testing.T) {
	sh, s, cardA, _, basket := newPurchaseState(t, 1)
	basket.Pools["sun"].Set(s, 5)
	// Fill the hand to its cap with an unrelated entity.
	blocker := s.NewEntity("token", "", nil)
	if err := s.Add("hand", blocker); err != nil {
		t.Fatalf("fill hand: %v", err)
	}
	eventsBefore := len(s.Events)

	err := sh.BuyAtomic(s, cardA, "hand", basket, economy.Cost{"sun": 2})
	if !errors.Is(err, ccg.ErrZoneFull) {
		t.Fatalf("full destination should return ccg.ErrZoneFull, got %v", err)
	}
	if got := basket.Pools["sun"].Current(s); got != 5 {
		t.Errorf("full destination must not charge; sun = %d, want 5", got)
	}
	if !s.Contains("market", cardA) {
		t.Errorf("item must stay in its slot after full-destination refusal")
	}
	if s.Size("hand") != 1 {
		t.Errorf("hand must remain at cap, size = %d", s.Size("hand"))
	}
	if len(s.Events) != eventsBefore {
		t.Errorf("full-destination refusal must publish no events")
	}
}

// TestBuyAtomicUnknownKindAndNegativeCostReject: payment validation
// errors propagate and leave state untouched.
func TestBuyAtomicUnknownKindAndNegativeCostReject(t *testing.T) {
	sh, s, cardA, _, basket := newPurchaseState(t, 0)
	basket.Pools["sun"].Set(s, 5)

	if err := sh.BuyAtomic(s, cardA, "hand", basket, economy.Cost{"star": 1}); !errors.Is(err, economy.ErrUnknownKind) {
		t.Fatalf("unknown kind should wrap ErrUnknownKind, got %v", err)
	}
	if err := sh.BuyAtomic(s, cardA, "hand", basket, economy.Cost{"sun": -1}); !errors.Is(err, economy.ErrNegativeCost) {
		t.Fatalf("negative cost should wrap ErrNegativeCost, got %v", err)
	}
	if got := basket.Pools["sun"].Current(s); got != 5 {
		t.Errorf("rejected payments must not charge; sun = %d, want 5", got)
	}
	if !s.Contains("market", cardA) {
		t.Errorf("item must stay in Slots after payment refusals")
	}
}

// TestBuyAtomicFreeCostMovesWithoutCharging: a nil/zero cost is free —
// no counter events, item still moves.
func TestBuyAtomicFreeCostMovesWithoutCharging(t *testing.T) {
	sh, s, cardA, _, basket := newPurchaseState(t, 0)
	basket.Pools["sun"].Set(s, 5)
	eventsBefore := len(s.Events)

	if err := sh.BuyAtomic(s, cardA, "hand", basket, nil); err != nil {
		t.Fatalf("free BuyAtomic: %v", err)
	}
	if got := basket.Pools["sun"].Current(s); got != 5 {
		t.Errorf("free purchase must not charge; sun = %d, want 5", got)
	}
	if !s.Contains("hand", cardA) {
		t.Errorf("free purchase should still move the item")
	}
	if len(s.Events) != eventsBefore {
		t.Errorf("free purchase must publish no counter events")
	}
}

// TestBuyAtomicWithGenericShortfallRestoresEverything: the generic
// remainder cannot be absorbed after the specific reservation, so the
// whole transaction refuses — balances, slots, freeze flag, events.
func TestBuyAtomicWithGenericShortfallRestoresEverything(t *testing.T) {
	sh, s, cardA, cardB, basket := newPurchaseState(t, 0)
	basket.Pools["sun"].Set(s, 2)
	basket.Pools["moon"].Set(s, 0)
	if err := sh.Freeze(s, cardA); err != nil {
		t.Fatalf("Freeze: %v", err)
	}
	eventsBefore := len(s.Events)

	// Specific sun=2 is covered, but 1 generic unit has no fallback
	// liquidity.
	err := sh.BuyAtomicWithGeneric(s, cardA, "hand", basket, economy.Cost{"sun": 2}, 1, []string{"sun", "moon"})
	if !errors.Is(err, economy.ErrInsufficient) {
		t.Fatalf("generic shortfall should wrap ErrInsufficient, got %v", err)
	}
	if got := basket.Pools["sun"].Current(s); got != 2 {
		t.Errorf("sun after generic shortfall = %d, want 2", got)
	}
	if got := basket.Pools["moon"].Current(s); got != 0 {
		t.Errorf("moon after generic shortfall = %d, want 0", got)
	}
	if !s.Contains("market", cardA) || !s.Contains("market", cardB) {
		t.Errorf("items must stay in Slots after generic shortfall")
	}
	if !sh.IsFrozen(s, cardA) {
		t.Errorf("freeze flag must survive generic shortfall")
	}
	if len(s.Events) != eventsBefore {
		t.Errorf("generic shortfall must publish no events")
	}
}

// TestBuyAtomicWithGenericSuccessSettlesOnce: specific kinds reserve
// first and the generic remainder draws from the fallback pools; one
// settlement, deterministic sorted-kind event order.
func TestBuyAtomicWithGenericSuccessSettlesOnce(t *testing.T) {
	sh, s, cardA, _, basket := newPurchaseState(t, 0)
	basket.Pools["sun"].Set(s, 3)
	basket.Pools["moon"].Set(s, 2)
	eventsBefore := len(s.Events)

	if err := sh.BuyAtomicWithGeneric(s, cardA, "hand", basket, economy.Cost{"sun": 2}, 2, []string{"moon", "sun"}); err != nil {
		t.Fatalf("BuyAtomicWithGeneric: %v", err)
	}
	// sun: 2 specific + 0 generic (moon absorbs both) = 1 left.
	if got := basket.Pools["sun"].Current(s); got != 1 {
		t.Errorf("sun after generic buy = %d, want 1", got)
	}
	if got := basket.Pools["moon"].Current(s); got != 0 {
		t.Errorf("moon after generic buy = %d, want 0", got)
	}
	if !s.Contains("hand", cardA) {
		t.Errorf("bought item should land in hand")
	}
	if s.Contains("market", cardA) {
		t.Errorf("bought item should leave Slots")
	}
	got := counterEventKinds(s)[eventsBefore:]
	want := []string{"moon", "sun"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("payment event order = %v, want %v", got, want)
		}
	}
}

// TestBuyAtomicWithGenericRejectsSoldItemBeforePayment: slot validation
// runs before any generic payment attempt.
func TestBuyAtomicWithGenericRejectsSoldItemBeforePayment(t *testing.T) {
	sh, s, cardA, _, basket := newPurchaseState(t, 0)
	basket.Pools["sun"].Set(s, 5)
	eventsBefore := len(s.Events)

	err := sh.BuyAtomicWithGeneric(s, cardA, "hand", basket, nil, 5, []string{"sun"})
	if err != nil {
		t.Fatalf("setup sanity failed: %v", err)
	}
	// Item now in hand; repeating must refuse without charging again.
	err = sh.BuyAtomicWithGeneric(s, cardA, "hand", basket, nil, 1, []string{"sun"})
	if !errors.Is(err, shop.ErrNotInSlots) {
		t.Fatalf("repeat generic buy should return ErrNotInSlots, got %v", err)
	}
	if got := basket.Pools["sun"].Current(s); got != 0 {
		t.Errorf("repeat refusal must not charge; sun = %d, want 0", got)
	}
	if len(s.Events) != eventsBefore+1 {
		t.Errorf("repeat refusal must publish no new events beyond the first settlement")
	}
}

// TestBuyAtomicKeepsLegacyBuyAndPayWorking: the separate Buy and
// Basket.Pay entry points must remain available and behave as before.
func TestBuyAtomicKeepsLegacyBuyAndPayWorking(t *testing.T) {
	sh, s, cardA, _, basket := newPurchaseState(t, 0)
	basket.Pools["sun"].Set(s, 5)

	if err := basket.Pay(s, economy.Cost{"sun": 2}); err != nil {
		t.Fatalf("legacy Pay: %v", err)
	}
	if err := sh.Buy(s, cardA, "hand"); err != nil {
		t.Fatalf("legacy Buy: %v", err)
	}
	if got := basket.Pools["sun"].Current(s); got != 3 {
		t.Errorf("legacy flow sun = %d, want 3", got)
	}
	if !s.Contains("hand", cardA) {
		t.Errorf("legacy Buy should still move the item")
	}
}
