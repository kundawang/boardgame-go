package shop

import (
	"fmt"

	"github.com/tjcran/boardgame-go/modules/ccg"
	"github.com/tjcran/boardgame-go/modules/economy"
)

// BuyAtomic is the all-or-nothing purchase entry. It combines the four
// parts of a shop transaction into one move:
//
//   - the item must currently occupy the Shop's Slots zone,
//   - the destination zone must exist and have room for the item,
//   - basket must be able to cover cost in full,
//   - only then does payment, the Slots → destination move, and the
//     freeze-flag clear happen.
//
// Every failure condition is validated before any state is touched, so
// on error — ErrNotInSlots (item already bought / never slotted),
// ccg.ErrUnknownZone / ccg.ErrZoneFull (bad or full destination), or
// any economy payment error (ErrInsufficient, ErrUnknownKind,
// ErrNegativeCost, each wrapped with the offending kind) — balances,
// zone membership, the freeze flag, and the event history are all
// exactly as they were before the call: no counter_changed event
// fires and the item stays in its slot.
//
// This closes the gap in the Spend-then-Buy sketch: a payment that
// succeeded before a failed move could leave the player charged with
// no item, requiring manual refunds at every call site. Buy and
// economy.Basket.Pay remain available unchanged for games that compose
// them themselves.
//
// On success the event order is deterministic: the basket's
// counter_changed events (sorted by kind, per Basket.Pay) first, then
// the item moves and its freeze flag is cleared exactly as Buy does.
func (sh Shop) BuyAtomic(s *ccg.State, item ccg.EntityID, destination ccg.ZoneName, basket economy.Basket, cost economy.Cost) error {
	if err := sh.preflightBuy(s, item, destination); err != nil {
		return err
	}
	// Basket.Pay validates the whole cost against current balances
	// before deducting anything, so a payment error leaves balances and
	// events untouched — the same all-or-nothing contract as preflight.
	return sh.commitBuy(s, item, destination, func() error { return basket.Pay(s, cost) })
}

// BuyAtomicWithGeneric is BuyAtomic for prices with a generic remainder
// the basket covers from fallbackOrder — same semantics as
// economy.Basket.PayWithGeneric (specific kinds reserved first, then
// the generic amount drawn greedily from the fallback pools), wrapped
// in the same pre-flight transaction. On any failure — including the
// fallback pools being unable to absorb the full generic amount — no
// pool, slot, freeze flag, or event is touched.
func (sh Shop) BuyAtomicWithGeneric(s *ccg.State, item ccg.EntityID, destination ccg.ZoneName, basket economy.Basket, cost economy.Cost, generic int, fallbackOrder []string) error {
	if err := sh.preflightBuy(s, item, destination); err != nil {
		return err
	}
	return sh.commitBuy(s, item, destination, func() error {
		return basket.PayWithGeneric(s, cost, generic, fallbackOrder)
	})
}

// preflightBuy validates the non-payment half of the transaction
// without mutating anything. Capacity is checked exactly as
// ccg.State.MoveTo would: an item already in the destination zone
// does not grow its member count.
func (sh Shop) preflightBuy(s *ccg.State, item ccg.EntityID, destination ccg.ZoneName) error {
	if !s.Contains(sh.Slots, item) {
		return ErrNotInSlots
	}
	toZone, ok := s.Zones[destination]
	if !ok {
		return ccg.ErrUnknownZone
	}
	e, ok := s.Entities[item]
	if !ok {
		return ccg.ErrUnknownEntity
	}
	if toZone.Capacity > 0 && e.Zone != destination && len(toZone.Members) >= toZone.Capacity {
		return ccg.ErrZoneFull
	}
	return nil
}

// commitBuy applies the already-validated transaction: pay performs
// the basket deduction (all-or-nothing itself), then the move and
// freeze clear mirror Buy exactly.
//
// preflightBuy makes MoveTo infallible here — same single-threaded
// state, same capacity pre-check as ccg.State.MoveTo. A payment error
// propagates with zero state changes; a later error would be a broken
// internal invariant rather than a recoverable game condition, so it
// panics instead of half-applying the transaction (the same contract
// economy.Basket.spendReserved relies on).
func (sh Shop) commitBuy(s *ccg.State, item ccg.EntityID, destination ccg.ZoneName, pay func() error) error {
	if err := pay(); err != nil {
		return err
	}
	if err := s.MoveTo(item, destination); err != nil {
		panic(fmt.Sprintf("shop: atomic buy move invariant broken: %v", err))
	}
	_ = sh.Unfreeze(s, item)
	return nil
}
