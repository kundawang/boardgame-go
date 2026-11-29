package ccg_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/tjcran/boardgame-go/core"
	"github.com/tjcran/boardgame-go/modules/ccg"
)

// zoneSnapshot captures every piece of state MillAtomic promises to
// preserve on failure: both piles' exact order, every entity's owning
// zone, and the PRNG stream position.
type zoneSnapshot struct {
	deck    []ccg.EntityID
	discard []ccg.EntityID
	zones   map[ccg.EntityID]ccg.ZoneName
	random  uint64
}

func snapshotZones(t *testing.T, s *ccg.State, pile *ccg.DeckPile, r *core.Random) zoneSnapshot {
	t.Helper()
	snap := zoneSnapshot{
		deck:    append([]ccg.EntityID(nil), s.Zones[pile.DeckZone].Members...),
		discard: append([]ccg.EntityID(nil), s.Zones[pile.DiscardZone].Members...),
		zones:   make(map[ccg.EntityID]ccg.ZoneName, len(s.Entities)),
	}
	for id, e := range s.Entities {
		snap.zones[id] = e.Zone
	}
	if r != nil {
		snap.random = r.State()
	}
	return snap
}

func assertStateRestored(t *testing.T, s *ccg.State, pile *ccg.DeckPile, r *core.Random, want zoneSnapshot, label string) {
	t.Helper()
	if got := s.Zones[pile.DeckZone].Members; !entityIDsEqual(got, want.deck) {
		t.Fatalf("%s: deck order changed: got %v want %v", label, got, want.deck)
	}
	if got := s.Zones[pile.DiscardZone].Members; !entityIDsEqual(got, want.discard) {
		t.Fatalf("%s: discard order changed: got %v want %v", label, got, want.discard)
	}
	for id, e := range s.Entities {
		if e.Zone != want.zones[id] {
			t.Fatalf("%s: entity %d zone changed: got %q want %q", label, id, e.Zone, want.zones[id])
		}
	}
	if r != nil && r.State() != want.random {
		t.Fatalf("%s: PRNG state changed: got %d want %d", label, r.State(), want.random)
	}
}

func entityIDsEqual(a, b []ccg.EntityID) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// buildMillPile lays down `deckN` cards in the deck. Deck members are
// appended bottom-to-top, so the last card added is the top card.
func buildMillPile(t *testing.T, deckN int) (*ccg.State, *ccg.DeckPile) {
	t.Helper()
	s := ccg.NewState()
	pile := s.NewDeckPile("deck", "discard")
	for i := 0; i < deckN; i++ {
		if err := s.Add("deck", s.NewEntity("card", "0", nil)); err != nil {
			t.Fatalf("seed deck: %v", err)
		}
	}
	return s, pile
}

// TestMillAtomicDiscardFullRollsBack is the headline scenario from the
// request: two cards on top of the deck, one slot of discard
// capacity, mill two — the error comes back with the deck order, the
// discard contents and every card's owning zone exactly as they were.
func TestMillAtomicDiscardFullRollsBack(t *testing.T) {
	s, pile := buildMillPile(t, 2)
	s.Zones["discard"].Capacity = 1 // exactly one slot, mill of two cannot fit

	r := testRandom(11)
	before := snapshotZones(t, s, pile, r)

	milled, err := pile.MillAtomic(s, 2, r)
	if !errors.Is(err, ccg.ErrZoneFull) {
		t.Fatalf("want ErrZoneFull, got %v (milled=%v)", err, milled)
	}
	if milled != nil {
		t.Fatalf("failed atomic mill must not return partial ids, got %v", milled)
	}
	assertStateRestored(t, s, pile, r, before, "discard-full rollback")

	// No card was left zone-less by the rejected mill.
	for id, e := range s.Entities {
		if e.Zone != "deck" {
			t.Fatalf("entity %d lost its zone: %q", id, e.Zone)
		}
	}
}

// TestMillAtomicDeckShortageRollsBack covers a non-empty deck that
// simply does not hold enough cards, and an empty deck with no
// reshuffle path. Neither may touch state or the PRNG.
func TestMillAtomicDeckShortageRollsBack(t *testing.T) {
	s, pile := buildMillPile(t, 1)
	r := testRandom(23)
	before := snapshotZones(t, s, pile, r)

	milled, err := pile.MillAtomic(s, 2, r)
	if !errors.Is(err, ccg.ErrZoneEmpty) {
		t.Fatalf("want ErrZoneEmpty, got %v", err)
	}
	if milled != nil {
		t.Fatalf("failed atomic mill must not return partial ids, got %v", milled)
	}
	assertStateRestored(t, s, pile, r, before, "deck-shortage rollback")

	// Empty deck, auto-reshuffle off: same error, same guarantee.
	empty, emptyPile := buildMillPile(t, 0)
	r2 := testRandom(23)
	before2 := snapshotZones(t, empty, emptyPile, r2)
	if _, err := emptyPile.MillAtomic(empty, 1, r2); !errors.Is(err, ccg.ErrZoneEmpty) {
		t.Fatalf("empty deck: want ErrZoneEmpty, got %v", err)
	}
	assertStateRestored(t, empty, emptyPile, r2, before2, "empty-deck rollback")
}

// TestMillAtomicAutoReshuffle exercises the empty-deck path twice:
// once successfully (discard swept in, shuffled, milled) and once
// where the reshuffled deck still comes up short — the rejected call
// must not shuffle (PRNG untouched) and must leave the discard piled
// up exactly as before.
func TestMillAtomicAutoReshuffle(t *testing.T) {
	// Success path: empty deck, three cards in discard, reshuffle + mill 2.
	s, pile := buildMillPile(t, 0)
	pile.AutoReshuffleOnEmpty = true
	var discarded []ccg.EntityID
	for i := 0; i < 3; i++ {
		id := s.NewEntity("card", "0", nil)
		if err := s.Add("discard", id); err != nil {
			t.Fatalf("seed discard: %v", err)
		}
		discarded = append(discarded, id)
	}
	r := testRandom(7)
	milled, err := pile.MillAtomic(s, 2, r)
	if err != nil {
		t.Fatalf("reshuffle mill: %v", err)
	}
	if len(milled) != 2 {
		t.Fatalf("milled count: want 2, got %d", len(milled))
	}
	if pile.DeckSize(s) != 1 || pile.DiscardSize(s) != 2 {
		t.Fatalf("post-mill sizes: deck=%d discard=%d (want 1 / 2)",
			pile.DeckSize(s), pile.DiscardSize(s))
	}
	for _, id := range milled {
		if !s.Contains("discard", id) {
			t.Fatalf("milled %d not in discard", id)
		}
		if e, ok := s.Get(id); !ok || e.Zone != "discard" {
			t.Fatalf("milled %d zone = %v, want discard", id, e)
		}
	}
	// Every original card is still accounted for across the two piles.
	all := append(append([]ccg.EntityID(nil), s.Zones["deck"].Members...), s.Zones["discard"].Members...)
	if len(all) != len(discarded) {
		t.Fatalf("card count changed: got %d want %d", len(all), len(discarded))
	}

	// Failure path: only one card available after the reshuffle.
	s2, pile2 := buildMillPile(t, 0)
	pile2.AutoReshuffleOnEmpty = true
	only := s2.NewEntity("card", "0", nil)
	_ = s2.Add("discard", only)
	r2 := testRandom(7)
	before := snapshotZones(t, s2, pile2, r2)
	if _, err := pile2.MillAtomic(s2, 2, r2); !errors.Is(err, ccg.ErrZoneEmpty) {
		t.Fatalf("short-after-reshuffle: want ErrZoneEmpty, got %v", err)
	}
	assertStateRestored(t, s2, pile2, r2, before, "reshuffle-shortage rollback")
	if e, _ := s2.Get(only); e.Zone != "discard" {
		t.Fatalf("card moved out of discard by failed reshuffle mill: %q", e.Zone)
	}

	// Discard too small to accept the mill even after being swept: the
	// reshuffle itself is suppressed, so the PRNG stream must not move.
	s3, pile3 := buildMillPile(t, 0)
	pile3.AutoReshuffleOnEmpty = true
	for i := 0; i < 3; i++ {
		_ = s3.Add("discard", s3.NewEntity("card", "0", nil))
	}
	s3.Zones["discard"].Capacity = 1 // mill of 2 can never fit
	r3 := testRandom(7)
	before3 := snapshotZones(t, s3, pile3, r3)
	if _, err := pile3.MillAtomic(s3, 2, r3); !errors.Is(err, ccg.ErrZoneFull) {
		t.Fatalf("capped-discard reshuffle: want ErrZoneFull, got %v", err)
	}
	assertStateRestored(t, s3, pile3, r3, before3, "capped-discard rollback")
}

// TestMillAtomicInvalidCount pins zero and negative counts: they are
// rejected with ErrInvalidCount and perform no work, including no
// PRNG consumption.
func TestMillAtomicInvalidCount(t *testing.T) {
	for _, n := range []int{0, -1, -42} {
		s, pile := buildMillPile(t, 2)
		r := testRandom(31)
		before := snapshotZones(t, s, pile, r)

		milled, err := pile.MillAtomic(s, n, r)
		if !errors.Is(err, ccg.ErrInvalidCount) {
			t.Fatalf("n=%d: want ErrInvalidCount, got %v", n, err)
		}
		if milled != nil {
			t.Fatalf("n=%d: rejected call returned ids %v", n, milled)
		}
		assertStateRestored(t, s, pile, r, before, "invalid-count rollback")
	}
}

// TestMillAtomicSuccessOrderMatchesMill proves the success path keeps
// Mill's exact draw order and discard placement: top card first,
// appended to the discard in draw order.
func TestMillAtomicSuccessOrderMatchesMill(t *testing.T) {
	build := func() (*ccg.State, *ccg.DeckPile, []ccg.EntityID) {
		s := ccg.NewState()
		pile := s.NewDeckPile("deck", "discard")
		var ids []ccg.EntityID
		for i := 0; i < 4; i++ {
			id := s.NewEntity("card", "0", nil)
			_ = s.Add("deck", id)
			ids = append(ids, id)
		}
		return s, pile, ids
	}

	s1, p1, ids1 := build()
	got, err := p1.MillAtomic(s1, 2, testRandom(5))
	if err != nil {
		t.Fatalf("atomic mill: %v", err)
	}
	s2, p2, _ := build()
	want, err := p2.Mill(s2, 2, testRandom(5))
	if err != nil {
		t.Fatalf("legacy mill: %v", err)
	}
	if !entityIDsEqual(got, want) {
		t.Fatalf("milled order diverges from Mill: atomic=%v legacy=%v", got, want)
	}
	// ids are append-order bottom-to-top, so the top two are ids[3], ids[2].
	if !entityIDsEqual(got, []ccg.EntityID{ids1[3], ids1[2]}) {
		t.Fatalf("draw order: got %v want top-to-bottom %v", got, []ccg.EntityID{ids1[3], ids1[2]})
	}
	// Discard receives them in draw order, top card first.
	if !entityIDsEqual(s1.Zones["discard"].Members, got) {
		t.Fatalf("discard order: got %v want %v", s1.Zones["discard"].Members, got)
	}
	if p1.DeckSize(s1) != 2 {
		t.Fatalf("deck size after mill: want 2, got %d", p1.DeckSize(s1))
	}
}

// TestMillAtomicPersistedStateRoundTrips verifies the "save/restore"
// requirement: a state persisted after an atomic mill decodes back
// into an identical pile layout, and a further atomic mill behaves
// identically on both copies.
func TestMillAtomicPersistedStateRoundTrips(t *testing.T) {
	s, pile := buildMillPile(t, 4)
	if _, err := pile.MillAtomic(s, 2, testRandom(13)); err != nil {
		t.Fatalf("first mill: %v", err)
	}

	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var restored ccg.State
	if err := json.Unmarshal(raw, &restored); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	restoredPile := restored.NewDeckPile("deck", "discard")
	if !entityIDsEqual(restored.Zones["deck"].Members, s.Zones["deck"].Members) {
		t.Fatalf("deck differs after restore: %v vs %v",
			restored.Zones["deck"].Members, s.Zones["deck"].Members)
	}
	if !entityIDsEqual(restored.Zones["discard"].Members, s.Zones["discard"].Members) {
		t.Fatalf("discard differs after restore: %v vs %v",
			restored.Zones["discard"].Members, s.Zones["discard"].Members)
	}
	for id, e := range s.Entities {
		re, ok := restored.Get(id)
		if !ok || re.Zone != e.Zone {
			t.Fatalf("entity %d zone after restore: got %q want %q", id, re.Zone, e.Zone)
		}
	}

	// Both copies mill the next top card the same way.
	nextOriginal, err1 := pile.MillAtomic(s, 1, testRandom(99))
	nextRestored, err2 := restoredPile.MillAtomic(&restored, 1, testRandom(99))
	if err1 != nil || err2 != nil {
		t.Fatalf("post-restore mill: original=%v restored=%v", err1, err2)
	}
	if !entityIDsEqual(nextOriginal, nextRestored) {
		t.Fatalf("post-restore mill diverged: %v vs %v", nextOriginal, nextRestored)
	}
}

// TestLegacyMillKeepsPartialFailureBehaviour locks in backwards
// compatibility: the old Mill still draws first and surfaces the
// zone-less cards alongside the capacity error.
func TestLegacyMillKeepsPartialFailureBehaviour(t *testing.T) {
	s, pile := buildMillPile(t, 2)
	s.Zones["discard"].Capacity = 1

	drawn, err := pile.Mill(s, 2, testRandom(1))
	if !errors.Is(err, ccg.ErrZoneFull) {
		t.Fatalf("legacy mill: want ErrZoneFull, got %v", err)
	}
	if len(drawn) != 2 {
		t.Fatalf("legacy mill should still return the drawn ids on failure, got %v", drawn)
	}
	// The historical wart: cards are popped from the deck and zone-less.
	if pile.DeckSize(s) != 0 {
		t.Fatalf("legacy partial-failure deck size: want 0, got %d", pile.DeckSize(s))
	}
	for _, id := range drawn {
		if e, ok := s.Get(id); !ok || e.Zone != "" {
			t.Fatalf("legacy mill should leave %d zone-less, zone=%q", id, e.Zone)
		}
	}
}

// TestMillAtomicUnknownZoneAndEntity covers the remaining pre-flight
// branches: an unregistered pile zone and a dangling member id.
func TestMillAtomicUnknownZoneAndEntity(t *testing.T) {
	s := ccg.NewState()
	pile := &ccg.DeckPile{DeckZone: "missing-deck", DiscardZone: "discard"}
	if _, err := pile.MillAtomic(s, 1, testRandom(1)); !errors.Is(err, ccg.ErrUnknownZone) {
		t.Fatalf("unknown deck: want ErrUnknownZone, got %v", err)
	}

	s2, pile2 := buildMillPile(t, 2)
	pile2.DiscardZone = "missing-discard"
	if _, err := pile2.MillAtomic(s2, 1, testRandom(1)); !errors.Is(err, ccg.ErrUnknownZone) {
		t.Fatalf("unknown discard: want ErrUnknownZone, got %v", err)
	}

	// A top-of-deck id that no longer resolves to an entity.
	s3, pile3 := buildMillPile(t, 2)
	dangling := s3.Zones["deck"].Members[1]
	delete(s3.Entities, dangling)
	if _, err := pile3.MillAtomic(s3, 1, testRandom(1)); !errors.Is(err, ccg.ErrUnknownEntity) {
		t.Fatalf("dangling member: want ErrUnknownEntity, got %v", err)
	}
	if !s3.Contains("deck", dangling) {
		t.Fatalf("dangling member must stay in the deck on rejection")
	}
}
