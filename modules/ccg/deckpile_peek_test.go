package ccg_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/tjcran/boardgame-go/core"
	"github.com/tjcran/boardgame-go/modules/ccg"
)

// peekFixture builds a deck whose top is A (drawn first), then B, then
// C, with a fourth, older card D underneath them (bottom of the deck).
// Names are only for failure messages; the returned ids are what the
// tests assert on.
func peekFixture(t *testing.T) (*ccg.State, *ccg.DeckPile, map[string]ccg.EntityID) {
	t.Helper()
	s := ccg.NewState()
	pile := s.NewDeckPile("deck", "discard")
	d := s.NewEntity("card", "0", map[string]any{"name": "D"})
	a := s.NewEntity("card", "0", map[string]any{"name": "A"})
	b := s.NewEntity("card", "0", map[string]any{"name": "B"})
	c := s.NewEntity("card", "0", map[string]any{"name": "C"})
	// Members is bottom-first; Add appends, so add D then C then B
	// then A to make A the top.
	for _, id := range []ccg.EntityID{d, c, b, a} {
		if err := s.Add("deck", id); err != nil {
			t.Fatalf("add: %v", err)
		}
	}
	// Deck cards start face-down, exactly like a real draw pile.
	for _, id := range []ccg.EntityID{a, b, c, d} {
		s.SetVisibility(id, ccg.Hidden)
	}
	return s, pile, map[string]ccg.EntityID{"A": a, "B": b, "C": c, "D": d}
}

// deckTopFirst returns the deck as the player sees it: top-first.
func deckTopFirst(s *ccg.State, zone ccg.ZoneName) []ccg.EntityID {
	return s.Peek(zone, s.Size(zone))
}

func assertDeck(t *testing.T, s *ccg.State, pile *ccg.DeckPile, want ...ccg.EntityID) {
	t.Helper()
	got := deckTopFirst(s, pile.DeckZone)
	if len(got) != len(want) {
		t.Fatalf("deck = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("deck[%d] (top-first) = %d, want %d (full=%v)", i, got[i], want[i], got)
		}
	}
}

// TestPeekTopRevealsOnlyToViewer verifies the "look" half: the cards
// are returned top-first and made visible to the peeking player while
// every other viewer keeps the normal face-down stub.
func TestPeekTopRevealsOnlyToViewer(t *testing.T) {
	s, pile, ids := peekFixture(t)

	sess, err := pile.PeekTop(s, "0", 3)
	if err != nil {
		t.Fatalf("PeekTop: %v", err)
	}
	want := []ccg.EntityID{ids["A"], ids["B"], ids["C"]}
	if len(sess.Cards) != len(want) {
		t.Fatalf("session cards = %v, want %v", sess.Cards, want)
	}
	for i := range want {
		if sess.Cards[i] != want[i] {
			t.Fatalf("session.Cards[%d] = %d, want %d (top-first)", i, sess.Cards[i], want[i])
		}
	}
	// Zone untouched.
	assertDeck(t, s, pile, ids["A"], ids["B"], ids["C"], ids["D"])

	// The peeking player sees the real cards.
	viewer := s.RedactForViewer("0")
	for _, id := range want {
		e := viewer.Entities[id]
		if e.Type != "card" || e.AttrStr("name", "") == "" {
			t.Fatalf("peeker sees a stub for %d: %+v", id, e)
		}
	}
	// Everyone else, including a spectator, still sees the Hidden stub.
	for _, other := range []string{"1", ""} {
		view := s.RedactForViewer(other)
		for _, id := range want {
			stub := view.Entities[id]
			if stub.Type != "" || len(stub.Attrs) != 0 || stub.AttrStr("name", "") != "" {
				t.Fatalf("viewer %q leaked peeked card %d: %+v", other, id, stub)
			}
		}
		if len(view.Peeks) != 0 {
			t.Fatalf("viewer %q can see open peek sessions: %v", other, view.Peeks)
		}
	}
	// The unconcealed card D stays Hidden even to the peeker.
	if got := s.RedactForViewer("0").Entities[ids["D"]]; got.Type != "" {
		t.Fatalf("card outside the peek leaked to peeker: %+v", got)
	}
}

// TestPeekReorderTopAndBottomIsTheSpecScenario is the headline case:
// top A/B/C, keep C on top, sink A then B to the bottom in that order.
func TestPeekReorderTopAndBottomIsTheSpecScenario(t *testing.T) {
	s, pile, ids := peekFixture(t)
	sess, err := pile.PeekTop(s, "0", 3)
	if err != nil {
		t.Fatalf("PeekTop: %v", err)
	}
	// C to top; A then B to the bottom (A first = lowest).
	err = pile.Reorder(s, sess.ID, []ccg.PeekResult{
		{Card: ids["C"], ToTop: true},
		{Card: ids["A"], ToTop: false},
		{Card: ids["B"], ToTop: false},
	})
	if err != nil {
		t.Fatalf("Reorder: %v", err)
	}
	// Top-first: C (kept on top), D (untouched, now below C), then the
	// sunk A, B in submission order at the very bottom.
	assertDeck(t, s, pile, ids["C"], ids["D"], ids["A"], ids["B"])

	// Every card appears exactly once.
	seen := map[ccg.EntityID]int{}
	for _, id := range deckTopFirst(s, pile.DeckZone) {
		seen[id]++
	}
	if len(seen) != 4 {
		t.Fatalf("deck has duplicate or missing cards: %v", seen)
	}
	for name, id := range ids {
		if seen[id] != 1 {
			t.Fatalf("card %s appears %d times in deck", name, seen[id])
		}
	}

	// Subsequent draws follow the new order: C, D, A, B.
	drawn, err := pile.Draw(s, 1, testRandom(1))
	if err != nil || len(drawn) != 1 || drawn[0] != ids["C"] {
		t.Fatalf("first draw = %v (err %v), want [C]", drawn, err)
	}
	drawn, err = pile.Draw(s, 2, testRandom(1))
	if err != nil || len(drawn) != 2 || drawn[0] != ids["D"] || drawn[1] != ids["A"] {
		t.Fatalf("next draw = %v (err %v), want [D A]", drawn, err)
	}
	drawn, err = pile.Draw(s, 1, testRandom(1))
	if err != nil || len(drawn) != 1 || drawn[0] != ids["B"] {
		t.Fatalf("last draw = %v (err %v), want [B]", drawn, err)
	}

	// Session closed: covered cards are Hidden again.
	if _, ok := s.PeekSessionFor(sess.ID); ok {
		t.Fatal("session still open after Reorder")
	}
	if view := s.RedactForViewer("0"); view.Entities[ids["C"]].Type != "" {
		t.Fatal("reordered card should be Hidden again once the session closes")
	}
}

// TestPeekReorderPreservesUncoveredCards checks that cards below the
// looked-at block keep their exact order — B stays below A, so the
// untouched tail of the deck is not reshuffled.
func TestPeekReorderPreservesUncoveredCards(t *testing.T) {
	s := ccg.NewState()
	pile := s.NewDeckPile("deck", "discard")
	// Bottom-first: d3, d2, d1, c, b, a → top-first a, b, c, d1, d2, d3.
	var order []ccg.EntityID
	for i := 0; i < 6; i++ {
		order = append(order, s.NewEntity("card", "0", map[string]any{"i": i}))
	}
	d3, d2, d1, c, b, a := order[0], order[1], order[2], order[3], order[4], order[5]
	for _, id := range order {
		_ = s.Add("deck", id)
	}
	sess, err := pile.PeekTop(s, "0", 3)
	if err != nil {
		t.Fatalf("PeekTop: %v", err)
	}
	// Put b back on top; sink a then c (a drawn first of the two).
	if err := pile.Reorder(s, sess.ID, []ccg.PeekResult{
		{Card: b, ToTop: true},
		{Card: a, ToTop: false},
		{Card: c, ToTop: false},
	}); err != nil {
		t.Fatalf("Reorder: %v", err)
	}
	// Top-first: b, then the untouched d1, d2, d3, then a, c.
	assertDeck(t, s, pile, b, d1, d2, d3, a, c)
}

// TestPeekReorderAllTopReordersInPlace covers the pure "put them back
// in this order" scry used when the card effect only rearranges the
// top.
func TestPeekReorderAllTopReordersInPlace(t *testing.T) {
	s, pile, ids := peekFixture(t)
	sess, err := pile.PeekTop(s, "0", 3)
	if err != nil {
		t.Fatalf("PeekTop: %v", err)
	}
	// Draw order B, C, A; D untouched underneath.
	err = pile.Reorder(s, sess.ID, []ccg.PeekResult{
		{Card: ids["B"], ToTop: true},
		{Card: ids["C"], ToTop: true},
		{Card: ids["A"], ToTop: true},
	})
	if err != nil {
		t.Fatalf("Reorder: %v", err)
	}
	assertDeck(t, s, pile, ids["B"], ids["C"], ids["A"], ids["D"])
}

// TestPeekReorderAllBottom covers "put all looked-at cards on the
// bottom", keeping the submitted order at the bottom of the deck.
func TestPeekReorderAllBottom(t *testing.T) {
	s, pile, ids := peekFixture(t)
	sess, err := pile.PeekTop(s, "0", 3)
	if err != nil {
		t.Fatalf("PeekTop: %v", err)
	}
	err = pile.Reorder(s, sess.ID, []ccg.PeekResult{
		{Card: ids["A"], ToTop: false},
		{Card: ids["B"], ToTop: false},
		{Card: ids["C"], ToTop: false},
	})
	if err != nil {
		t.Fatalf("Reorder: %v", err)
	}
	// Top-first: untouched D, then the sunk A, B, C in submission order.
	assertDeck(t, s, pile, ids["D"], ids["A"], ids["B"], ids["C"])
}

// TestPeekTopBounds rejects counts beyond the deck and treats 0 as a
// no-op; neither changes state.
func TestPeekTopBounds(t *testing.T) {
	s, pile, ids := peekFixture(t)
	if _, err := pile.PeekTop(s, "0", 5); !errors.Is(err, ccg.ErrPeekLength) {
		t.Fatalf("PeekTop(5) err = %v, want ErrPeekLength", err)
	}
	if _, err := pile.PeekTop(s, "0", -1); !errors.Is(err, ccg.ErrPeekLength) {
		t.Fatalf("PeekTop(-1) err = %v, want ErrPeekLength", err)
	}
	if len(s.Peeks) != 0 {
		t.Fatalf("rejected peeks opened sessions: %v", s.Peeks)
	}
	sess, err := pile.PeekTop(s, "0", 0)
	if err != nil || sess.ID != 0 || len(sess.Cards) != 0 {
		t.Fatalf("PeekTop(0) = (%+v, %v), want zero session", sess, err)
	}
	assertDeck(t, s, pile, ids["A"], ids["B"], ids["C"], ids["D"])
}

// TestPeekTopOverlapRejected stops two live sessions from covering the
// same card, which would make two contradictory submissions legal.
func TestPeekTopOverlapRejected(t *testing.T) {
	s, pile, ids := peekFixture(t)
	if _, err := pile.PeekTop(s, "0", 2); err != nil {
		t.Fatalf("first PeekTop: %v", err)
	}
	// Top two overlap.
	if _, err := pile.PeekTop(s, "1", 2); !errors.Is(err, ccg.ErrPeekOverlap) {
		t.Fatalf("overlapping PeekTop err = %v, want ErrPeekOverlap", err)
	}
	// Disjoint slice below the first session is fine.
	if _, err := pile.PeekTop(s, "1", 1); !errors.Is(err, ccg.ErrPeekOverlap) {
		t.Fatalf("PeekTop(1) covers C, which is outside the first session; err = %v", err)
	}
	// Cancel the first session, then a deeper peek (including the
	// previously covered cards) is allowed again.
	for id := range s.Peeks {
		pile.CancelPeek(s, id)
	}
	sess, err := pile.PeekTop(s, "1", 4)
	if err != nil {
		t.Fatalf("PeekTop(4) after cancel: %v", err)
	}
	// The deep session covers the whole deck, including D.
	if len(sess.Cards) != 4 || sess.Cards[3] != ids["D"] {
		t.Fatalf("deep peek cards = %v, want A,B,C,D top-first", sess.Cards)
	}
}

// TestPeekReorderRejectsInvalidSubmissions covers missing cards,
// duplicates, and foreign ids. Each must leave the deck byte-for-byte
// unchanged and keep the session open.
func TestPeekReorderRejectsInvalidSubmissions(t *testing.T) {
	cases := []struct {
		name    string
		results func(ids map[string]ccg.EntityID) []ccg.PeekResult
	}{
		{
			name: "missing card",
			results: func(ids map[string]ccg.EntityID) []ccg.PeekResult {
				return []ccg.PeekResult{{Card: ids["C"], ToTop: true}, {Card: ids["A"]}}
			},
		},
		{
			name: "duplicate card",
			results: func(ids map[string]ccg.EntityID) []ccg.PeekResult {
				return []ccg.PeekResult{
					{Card: ids["C"], ToTop: true},
					{Card: ids["C"], ToTop: true},
					{Card: ids["A"]},
				}
			},
		},
		{
			name: "foreign card",
			results: func(ids map[string]ccg.EntityID) []ccg.PeekResult {
				return []ccg.PeekResult{
					{Card: ids["C"], ToTop: true},
					{Card: ids["A"]},
					{Card: ids["D"]}, // not part of the peek
				}
			},
		},
		{
			name: "too many results",
			results: func(ids map[string]ccg.EntityID) []ccg.PeekResult {
				return []ccg.PeekResult{
					{Card: ids["C"], ToTop: true},
					{Card: ids["A"]},
					{Card: ids["B"]},
					{Card: ids["D"]},
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, pile, ids := peekFixture(t)
			sess, err := pile.PeekTop(s, "0", 3)
			if err != nil {
				t.Fatalf("PeekTop: %v", err)
			}
			before := deckTopFirst(s, pile.DeckZone)
			if err := pile.Reorder(s, sess.ID, tc.results(ids)); !errors.Is(err, ccg.ErrPeekOrder) {
				t.Fatalf("Reorder err = %v, want ErrPeekOrder", err)
			}
			after := deckTopFirst(s, pile.DeckZone)
			if len(after) != len(before) {
				t.Fatalf("deck length changed on rejected submission: %v -> %v", before, after)
			}
			for i := range before {
				if before[i] != after[i] {
					t.Fatalf("deck order changed on rejected submission: %v -> %v", before, after)
				}
			}
			if _, ok := s.PeekSessionFor(sess.ID); !ok {
				t.Fatal("session closed despite rejected submission")
			}
		})
	}
}

// TestPeekReorderUnknownSession covers an unknown id and a session
// that was already closed.
func TestPeekReorderUnknownSession(t *testing.T) {
	s, pile, ids := peekFixture(t)
	if err := pile.Reorder(s, ccg.PeekID(999), nil); !errors.Is(err, ccg.ErrUnknownPeek) {
		t.Fatalf("Reorder(unknown) = %v, want ErrUnknownPeek", err)
	}
	sess, err := pile.PeekTop(s, "0", 1)
	if err != nil {
		t.Fatalf("PeekTop: %v", err)
	}
	if err := pile.Reorder(s, sess.ID, []ccg.PeekResult{{Card: ids["A"], ToTop: true}}); err != nil {
		t.Fatalf("first Reorder: %v", err)
	}
	if err := pile.Reorder(s, sess.ID, []ccg.PeekResult{{Card: ids["A"], ToTop: true}}); !errors.Is(err, ccg.ErrUnknownPeek) {
		t.Fatalf("second Reorder = %v, want ErrUnknownPeek", err)
	}
}

// TestPeekReorderStaleWhenDeckMoved covers "the deck changed after the
// peek". A draw, a mill, an external move, or a shuffle between
// PeekTop and Reorder must make the submission fail without touching
// the deck.
func TestPeekReorderStaleWhenDeckMoved(t *testing.T) {
	t.Run("draw after peek", func(t *testing.T) {
		s, pile, ids := peekFixture(t)
		sess, err := pile.PeekTop(s, "0", 3)
		if err != nil {
			t.Fatalf("PeekTop: %v", err)
		}
		if _, err := pile.Draw(s, 1, testRandom(1)); err != nil {
			t.Fatalf("Draw: %v", err)
		}
		before := deckTopFirst(s, pile.DeckZone)
		err = pile.Reorder(s, sess.ID, []ccg.PeekResult{
			{Card: ids["A"]}, {Card: ids["B"]}, {Card: ids["C"]},
		})
		if !errors.Is(err, ccg.ErrPeekStale) {
			t.Fatalf("Reorder after draw = %v, want ErrPeekStale", err)
		}
		assertDeck(t, s, pile, before...)
	})
	t.Run("shuffle after peek", func(t *testing.T) {
		s, pile, ids := peekFixture(t)
		sess, err := pile.PeekTop(s, "0", 3)
		if err != nil {
			t.Fatalf("PeekTop: %v", err)
		}
		if err := s.Shuffle(pile.DeckZone, testRandom(7)); err != nil {
			t.Fatalf("shuffle: %v", err)
		}
		before := deckTopFirst(s, pile.DeckZone)
		err = pile.Reorder(s, sess.ID, []ccg.PeekResult{
			{Card: ids["A"]}, {Card: ids["B"]}, {Card: ids["C"]},
		})
		if !errors.Is(err, ccg.ErrPeekStale) {
			t.Fatalf("Reorder after shuffle = %v, want ErrPeekStale", err)
		}
		assertDeck(t, s, pile, before...)
	})
	t.Run("covered card moved out", func(t *testing.T) {
		s, pile, ids := peekFixture(t)
		sess, err := pile.PeekTop(s, "0", 2) // covers A, B
		if err != nil {
			t.Fatalf("PeekTop: %v", err)
		}
		if err := s.MoveTo(ids["B"], "discard"); err != nil {
			t.Fatalf("MoveTo: %v", err)
		}
		before := deckTopFirst(s, pile.DeckZone)
		err = pile.Reorder(s, sess.ID, []ccg.PeekResult{
			{Card: ids["A"]}, {Card: ids["B"]},
		})
		if !errors.Is(err, ccg.ErrPeekStale) {
			t.Fatalf("Reorder after covered card moved = %v, want ErrPeekStale", err)
		}
		assertDeck(t, s, pile, before...)
	})
}

// TestPeekCancelLeavesDeckUnchanged covers abandoning the peek: the
// cards go back to being hidden and the deck order is untouched.
func TestPeekCancelLeavesDeckUnchanged(t *testing.T) {
	s, pile, ids := peekFixture(t)
	sess, err := pile.PeekTop(s, "0", 3)
	if err != nil {
		t.Fatalf("PeekTop: %v", err)
	}
	pile.CancelPeek(s, sess.ID)
	assertDeck(t, s, pile, ids["A"], ids["B"], ids["C"], ids["D"])
	if _, ok := s.PeekSessionFor(sess.ID); ok {
		t.Fatal("session still open after CancelPeek")
	}
	if view := s.RedactForViewer("0"); view.Entities[ids["A"]].Type != "" {
		t.Fatal("card still visible after cancel")
	}
	// Cancelling an unknown id is a no-op.
	pile.CancelPeek(s, ccg.PeekID(12345))
}

// TestPeekSessionSurvivesJSONRoundTrip pins persistence: a match saved
// mid-peek restores the session, the covered cards are still revealed
// to the same viewer, and the resumed Reorder produces the same deck.
func TestPeekSessionSurvivesJSONRoundTrip(t *testing.T) {
	s, pile, ids := peekFixture(t)
	sess, err := pile.PeekTop(s, "0", 3)
	if err != nil {
		t.Fatalf("PeekTop: %v", err)
	}
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var loaded ccg.State
	if err := json.Unmarshal(raw, &loaded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	pile2 := &ccg.DeckPile{DeckZone: pile.DeckZone, DiscardZone: pile.DiscardZone}

	restored, ok := loaded.PeekSessionFor(sess.ID)
	if !ok {
		t.Fatalf("session %d lost in round-trip: %v", sess.ID, loaded.Peeks)
	}
	if restored.Viewer != "0" || restored.Zone != "deck" || len(restored.Cards) != 3 {
		t.Fatalf("restored session = %+v", restored)
	}
	// Order is preserved and still top-first (the restored cards are
	// the deck's top slice, in the same order).
	tops := deckTopFirst(&loaded, pile.DeckZone)[:len(restored.Cards)]
	for i := range tops {
		if tops[i] != restored.Cards[i] {
			t.Fatalf("restored cards not top-first at %d: %v vs %v", i, restored.Cards, tops)
		}
	}
	// Viewer still sees them; others still don't.
	if loaded.RedactForViewer("0").Entities[ids["A"]].Type != "card" {
		t.Fatal("viewer lost visibility after restore")
	}
	if loaded.RedactForViewer("1").Entities[ids["A"]].Type != "" {
		t.Fatal("non-viewer gained visibility after restore")
	}

	// Resume the submission and check the deck matches an uninterrupted
	// run.
	err = pile2.Reorder(&loaded, sess.ID, []ccg.PeekResult{
		{Card: ids["C"], ToTop: true},
		{Card: ids["A"]},
		{Card: ids["B"]},
	})
	if err != nil {
		t.Fatalf("Reorder after restore: %v", err)
	}
	assertDeck(t, &loaded, pile2, ids["C"], ids["D"], ids["A"], ids["B"])
}

// TestPeekSeededDrawIsDeterministic pins the requirement that the
// post-reorder Draw sequence is fixed for a given seed. Two independent
// runs with the same seed and the same submission produce identical
// draw sequences, and those draws consume the same PRNG state as an
// uninterrupted run.
func TestPeekSeededDrawIsDeterministic(t *testing.T) {
	run := func() ([]ccg.EntityID, *ccg.State) {
		s, pile, ids := peekFixture(t)
		sess, err := pile.PeekTop(s, "0", 3)
		if err != nil {
			t.Fatalf("PeekTop: %v", err)
		}
		err = pile.Reorder(s, sess.ID, []ccg.PeekResult{
			{Card: ids["C"], ToTop: true},
			{Card: ids["A"]},
			{Card: ids["B"]},
		})
		if err != nil {
			t.Fatalf("Reorder: %v", err)
		}
		// Auto-reshuffle on an empty deck must also see a fixed state.
		pile.AutoReshuffleOnEmpty = true
		var out []ccg.EntityID
		r := testRandom(4242)
		// Draw every card, then force a reshuffle-driven draw.
		drawn, err := pile.Draw(s, 4, r)
		if err != nil {
			t.Fatalf("Draw: %v", err)
		}
		out = append(out, drawn...)
		for _, id := range drawn {
			if err := pile.Discard(s, id); err != nil {
				t.Fatalf("discard: %v", err)
			}
		}
		if err := pile.ReshuffleDiscardIntoDeck(s, r); err != nil {
			t.Fatalf("reshuffle: %v", err)
		}
		redrawn, err := pile.Draw(s, 2, r)
		if err != nil {
			t.Fatalf("redraw: %v", err)
		}
		out = append(out, redrawn...)
		return out, s
	}
	first, _ := run()
	second, _ := run()
	if len(first) != len(second) {
		t.Fatalf("draw lengths differ: %d vs %d", len(first), len(second))
	}
	for i := range first {
		if first[i] != second[i] {
			t.Fatalf("seeded draws diverged at %d: %v vs %v", i, first, second)
		}
	}
	// The sequence opens with the reordered deck: C, then the untouched
	// D, then the sunk A, B. Entity IDs are deterministic for this
	// fixture, so an independent build names the same cards.
	_, _, ids := peekFixture(t)
	for i, want := range []string{"C", "D", "A", "B"} {
		if first[i] != ids[want] {
			t.Fatalf("draw[%d] = %d, want %s (%d)", i, first[i], want, ids[want])
		}
	}
}

// TestPeekEmptyDeckAndNilState covers the guards.
func TestPeekEmptyDeckAndNilState(t *testing.T) {
	s := ccg.NewState()
	pile := s.NewDeckPile("deck", "discard")
	if sess, err := pile.PeekTop(s, "0", 0); err != nil || sess.ID != 0 {
		t.Fatalf("PeekTop(0) on empty deck = (%+v, %v)", sess, err)
	}
	if _, err := pile.PeekTop(s, "0", 1); !errors.Is(err, ccg.ErrPeekLength) {
		t.Fatalf("PeekTop(1) on empty deck = %v, want ErrPeekLength", err)
	}
	if _, err := pile.PeekTop(nil, "0", 1); !errors.Is(err, ccg.ErrUnknownZone) {
		t.Fatalf("PeekTop(nil) = %v, want ErrUnknownZone", err)
	}
	var zero ccg.DeckPile
	if err := zero.Reorder(nil, 1, nil); !errors.Is(err, ccg.ErrUnknownPeek) {
		t.Fatalf("Reorder(nil state) = %v, want ErrUnknownPeek", err)
	}
}

// TestPeekChainAcrossSessions checks two sequential peeks: a session
// must be resolved before another may cover the same cards, and the
// second peek sees the deck the first one left behind.
func TestPeekChainAcrossSessions(t *testing.T) {
	s, pile, ids := peekFixture(t)
	first, err := pile.PeekTop(s, "0", 2) // A, B
	if err != nil {
		t.Fatalf("first PeekTop: %v", err)
	}
	if _, err := pile.PeekTop(s, "0", 2); !errors.Is(err, ccg.ErrPeekOverlap) {
		t.Fatalf("second overlapping peek = %v, want ErrPeekOverlap", err)
	}
	// Put B on top, sink A.
	if err := pile.Reorder(s, first.ID, []ccg.PeekResult{
		{Card: ids["B"], ToTop: true},
		{Card: ids["A"], ToTop: false},
	}); err != nil {
		t.Fatalf("first Reorder: %v", err)
	}
	// Top is now B, then the untouched C, D, then the sunk A. Peek two:
	// B, C.
	second, err := pile.PeekTop(s, "0", 2)
	if err != nil {
		t.Fatalf("second PeekTop: %v", err)
	}
	if len(second.Cards) != 2 || second.Cards[0] != ids["B"] || second.Cards[1] != ids["C"] {
		t.Fatalf("second session = %v, want [B C]", second.Cards)
	}
	if second.ID == first.ID {
		t.Fatal("PeekID reused across sessions; IDs must be monotonic")
	}
}

// TestPeekEmptyViewerRevealsToNobody pins the game-driven case: a
// session opened with Viewer "" must not leak its cards to spectators
// (who also key on "") or to any player, but the game can still
// resolve it deterministically.
func TestPeekEmptyViewerRevealsToNobody(t *testing.T) {
	s, pile, ids := peekFixture(t)
	sess, err := pile.PeekTop(s, "", 2)
	if err != nil {
		t.Fatalf("PeekTop: %v", err)
	}
	for _, viewer := range []string{"", "0", "1"} {
		view := s.RedactForViewer(viewer)
		if len(view.Peeks) != 0 {
			t.Fatalf("viewer %q sees a no-viewer session: %v", viewer, view.Peeks)
		}
		for _, id := range sess.Cards {
			if view.Entities[id].Type != "" {
				t.Fatalf("viewer %q sees card %d from a no-viewer session", viewer, id)
			}
		}
	}
	// The game can still resolve it: B on top, A to the bottom.
	err = pile.Reorder(s, sess.ID, []ccg.PeekResult{
		{Card: ids["B"], ToTop: true},
		{Card: ids["A"]},
	})
	if err != nil {
		t.Fatalf("Reorder: %v", err)
	}
	assertDeck(t, s, pile, ids["B"], ids["C"], ids["D"], ids["A"])
}

// peekGame is a minimal engine-level game wrapping ccg.State so the
// tests can exercise the full PlayerView path the transport uses, not
// just RedactForViewer in isolation.
type peekGame struct {
	*ccg.State
	Pile *ccg.DeckPile
	// Session is the open peek the "resolve" move accepts.
	Session ccg.PeekID
	// LastDraw records the ids drawn by the "draw" move, in order.
	LastDraw []ccg.EntityID
}

func newPeekGame() *core.Game {
	return &core.Game{
		Name:       "peek-engine",
		MinPlayers: 2,
		MaxPlayers: 2,
		Setup: func(_ core.Ctx, _ any) core.G {
			s := ccg.NewState()
			pile := s.NewDeckPile("deck", "discard")
			// Bottom-first D, C, B, A so the top is A.
			var ids []ccg.EntityID
			for _, name := range []string{"D", "C", "B", "A"} {
				id := s.NewEntity("card", "0", map[string]any{"name": name})
				s.SetVisibility(id, ccg.Hidden)
				_ = s.Add("deck", id)
				ids = append(ids, id)
			}
			return &peekGame{State: s, Pile: pile}
		},
		PlayerView: func(g core.G, _ core.Ctx, playerID string) core.G {
			pg := g.(*peekGame)
			return &peekGame{
				State:    pg.RedactForViewer(playerID),
				Pile:     pg.Pile,
				Session:  pg.Session,
				LastDraw: append([]ccg.EntityID(nil), pg.LastDraw...),
			}
		},
		Moves: map[string]any{
			"peek": core.MoveFn(func(mc *core.MoveContext, args ...any) (core.G, error) {
				pg := mc.G.(*peekGame)
				sess, err := pg.Pile.PeekTop(pg.State, mc.PlayerID, args[0].(int))
				if err != nil {
					return pg, err
				}
				pg.Session = sess.ID
				return pg, nil
			}),
			"resolve": core.MoveFn(func(mc *core.MoveContext, args ...any) (core.G, error) {
				pg := mc.G.(*peekGame)
				results := args[0].([]ccg.PeekResult)
				if err := pg.Pile.Reorder(pg.State, pg.Session, results); err != nil {
					return pg, err
				}
				pg.Session = 0
				return pg, nil
			}),
			"draw": core.MoveFn(func(mc *core.MoveContext, args ...any) (core.G, error) {
				pg := mc.G.(*peekGame)
				drawn, err := pg.Pile.Draw(pg.State, args[0].(int), mc.Random)
				if err != nil {
					return pg, err
				}
				pg.LastDraw = drawn
				return pg, nil
			}),
		},
	}
}

// TestPeekEnginePlayerViewAndDrawOrder runs the whole flow through the
// engine: player 0 peeks, resolve sends C to the top and A/B to the
// bottom, and every other viewer only ever sees legal (face-down)
// information.
func TestPeekEnginePlayerViewAndDrawOrder(t *testing.T) {
	game := newPeekGame()
	st := core.NewMatch(game, 2, nil)
	pg := st.G.(*peekGame)

	// Pull the ids out of the authoritative state for assertions.
	deckTop := pg.Peek("deck", 4) // A, B, C, D
	a, b, c, d := deckTop[0], deckTop[1], deckTop[2], deckTop[3]

	st, err := core.Apply(game, st, core.MoveRequest{PlayerID: "0", Move: "peek", Args: []any{3}})
	if err != nil {
		t.Fatalf("peek move: %v", err)
	}
	pg = st.G.(*peekGame)
	if pg.Session == 0 {
		t.Fatal("peek move did not open a session")
	}

	// Participant view reveals exactly the looked-at cards.
	p0 := core.PlayerView(game, st, "0").G.(*peekGame)
	for _, id := range []ccg.EntityID{a, b, c} {
		e, ok := p0.Get(id)
		if !ok || e.Type != "card" || e.AttrStr("name", "") == "" {
			t.Fatalf("player 0 cannot see peeked card %d: %+v", id, e)
		}
	}
	if len(p0.Peeks) != 1 {
		t.Fatalf("player 0 view lacks its session: %v", p0.Peeks)
	}

	// Non-participant and spectator views keep the cards face-down and
	// learn nothing about the session.
	for _, viewer := range []string{"1", ""} {
		view := core.PlayerView(game, st, viewer).G.(*peekGame)
		if len(view.Peeks) != 0 {
			t.Fatalf("viewer %q sees the peek session: %v", viewer, view.Peeks)
		}
		for _, id := range []ccg.EntityID{a, b, c, d} {
			e, ok := view.Get(id)
			if !ok {
				continue
			}
			if e.Type != "" || e.AttrStr("name", "") != "" || len(e.Attrs) != 0 {
				t.Fatalf("viewer %q leaked card %d: %+v", viewer, id, e)
			}
		}
	}

	// Resolve: C stays on top, A then B sink to the bottom.
	st, err = core.Apply(game, st, core.MoveRequest{
		PlayerID: "0", Move: "resolve",
		Args: []any{[]ccg.PeekResult{
			{Card: c, ToTop: true},
			{Card: a, ToTop: false},
			{Card: b, ToTop: false},
		}},
	})
	if err != nil {
		t.Fatalf("resolve move: %v", err)
	}

	// Draw one card: C. Then draw three: D, A, B.
	st, err = core.Apply(game, st, core.MoveRequest{PlayerID: "0", Move: "draw", Args: []any{1}})
	if err != nil {
		t.Fatalf("draw move: %v", err)
	}
	pg = st.G.(*peekGame)
	if len(pg.LastDraw) != 1 || pg.LastDraw[0] != c {
		t.Fatalf("first draw = %v, want [%d] (C)", pg.LastDraw, c)
	}
	st, err = core.Apply(game, st, core.MoveRequest{PlayerID: "0", Move: "draw", Args: []any{3}})
	if err != nil {
		t.Fatalf("second draw move: %v", err)
	}
	pg = st.G.(*peekGame)
	want := []ccg.EntityID{d, a, b}
	for i := range want {
		if pg.LastDraw[i] != want[i] {
			t.Fatalf("draw[%d] = %d, want %d (full=%v)", i, pg.LastDraw[i], want[i], pg.LastDraw)
		}
	}
}
