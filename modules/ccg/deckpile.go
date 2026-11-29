package ccg

import (
	"errors"

	"github.com/tjcran/boardgame-go/core"
)

// PeekID is the stable handle for an open look-at-the-top session
// (see DeckPile.PeekTop). Like every other ccg ID it is minted from
// State.IDs and therefore replay-safe: equal setup + equal moves mint
// equal PeekIDs.
type PeekID uint64

// PeekSession records that Viewer looked at the top Cards of the
// session's zone and still has to put them back. It is the persisted
// half of a scry / "look at the top N, then put them back" effect:
// the look itself is free, but the reorder is a player decision that
// has to survive a pause (or a server restart) before it is made.
//
// Cards are stored top-first, exactly as PeekTop returns them, so a
// submission expressed in the same order needs no reversal when the
// session is restored from JSON.
//
// Sessions are opened by DeckPile.PeekTop and closed by DeckPile.Reorder
// (or CancelPeek). While one is open, RedactForViewer shows the
// covered cards face-up only to Viewer; every other viewer sees the
// same stubs they saw before the peek (see State.RedactForViewer).
type PeekSession struct {
	ID PeekID `json:"id"`
	// Viewer is the player the cards are revealed to. Empty means the
	// cards are exposed to no one — legal for "look and reorder
	// yourself" effects; the session is still resolvable by the game
	// but reveals nothing in any redacted view.
	Viewer string `json:"viewer,omitempty"`
	// Zone is the zone the cards were looked at in.
	Zone ZoneName `json:"zone"`
	// Cards is the covered slice, top-first. It is exactly the zone's
	// top len(Cards) members, in order, when the session was opened;
	// any zone movement that changes that slice makes the session
	// stale (see Reorder / ErrPeekStale).
	Cards []EntityID `json:"cards,omitempty"`
}

// ErrUnknownPeek is returned by Reorder / CancelPeek for an ID
// with no open session.
var ErrUnknownPeek = errors.New("ccg: unknown peek session")

// ErrPeekStale is returned by Reorder when the covered cards are no
// longer the zone's top cards in the same order — something else
// drew, milled, shuffled, or otherwise moved state between PeekTop
// and the submission. The session is left open so the game can decide
// whether to re-reveal it or cancel it; the zone is never touched.
var ErrPeekStale = errors.New("ccg: peek session is stale")

// ErrPeekLength is returned by DeckPile.PeekTop when the requested
// count is negative or exceeds the zone.
var ErrPeekLength = errors.New("ccg: peek count out of range")

// ErrPeekOrder is returned by DeckPile.Reorder when the submitted ids
// are not a duplicate-free permutation of exactly the session's cards.
var ErrPeekOrder = errors.New("ccg: peek submission must list each looked-at card exactly once")

// DeckPile labels a (deck, discard) zone pair and provides the
// composite operations every CCG re-implements: drawing with optional
// auto-reshuffle when the deck runs dry, discarding a batch, milling
// the top N cards, shuffling the discard pile back into the deck, and
// looking at the top N cards before putting them back (PeekTop /
// Reorder).
//
// DeckPile does not own its zones — it is a *label* that names two
// ZoneNames already (or about-to-be) registered in the State. Games
// can mix direct zone calls (state.Draw(deckName, n)) with pile
// methods freely.
//
// The pile struct itself is value-typed and JSON-friendly. Games
// typically embed a *DeckPile in their G or build one fresh each
// move from known zone names — both are fine.
type DeckPile struct {
	// DeckZone is the ZoneName for the draw pile.
	DeckZone ZoneName `json:"deck"`
	// DiscardZone is the ZoneName for the discard pile.
	DiscardZone ZoneName `json:"discard"`

	// AutoReshuffleOnEmpty, when true, makes Draw and Mill shuffle the
	// Discard back into Deck (using the passed *core.Random) whenever
	// they start a call against an empty deck. Default false — MTG /
	// Pokemon style, where an empty library has a game-specific
	// consequence (fatigue, deck-out loss) that the library should not
	// auto-resolve. Hearthstone-style "deck wraps around" games flip
	// this to true at construction.
	AutoReshuffleOnEmpty bool `json:"auto_reshuffle_on_empty,omitempty"`
}

// NewDeckPile registers (or finds, if already declared) the deck and
// discard zones — both ordered, so position-on-top-of-pile is stable
// and shuffles are well-defined — and returns a DeckPile labelling
// them. Idempotent: re-declaring with a different `ordered` flag is a
// no-op because NewZone is idempotent.
func (s *State) NewDeckPile(deck, discard ZoneName) *DeckPile {
	s.NewZone(deck, true)
	s.NewZone(discard, true)
	return &DeckPile{DeckZone: deck, DiscardZone: discard}
}

// Draw pops the top n entities off the deck and returns them in
// draw order. When AutoReshuffleOnEmpty is set and the deck is empty
// at the start of the call, the discard is first shuffled back into
// the deck via the passed *core.Random; the reshuffle happens once
// per call, not per drawn card. Returns ErrZoneEmpty when both deck
// and discard are empty (or the deck is empty and auto-reshuffle is
// off).
//
// The drawn entities have Entity.Zone cleared — callers typically
// follow up by Transition(drawn, handZone). Use Mill if the
// destination is the discard.
func (p *DeckPile) Draw(s *State, n int, r *core.Random) ([]EntityID, error) {
	if s.Size(p.DeckZone) == 0 && p.AutoReshuffleOnEmpty && s.Size(p.DiscardZone) > 0 {
		if err := p.ReshuffleDiscardIntoDeck(s, r); err != nil {
			return nil, err
		}
	}
	return s.Draw(p.DeckZone, n)
}

// Discard moves the given entity ids into the discard zone with the
// same pre-flight all-or-nothing semantics as Transition: if any id
// is unknown or the discard is at capacity, state stays untouched and
// the error is returned.
func (p *DeckPile) Discard(s *State, ids ...EntityID) error {
	return s.Transition(ids, p.DiscardZone)
}

// Mill draws the top n entities off the deck and moves them directly
// to the discard zone, returning the milled ids in draw order. Same
// AutoReshuffleOnEmpty behaviour as Draw. If Draw succeeds but the
// follow-up Discard fails (e.g. discard at capacity), the drawn
// entities are returned alongside the error so the caller can
// recover — they currently sit zone-less (Draw cleared Entity.Zone)
// and require an explicit MoveTo to land somewhere.
func (p *DeckPile) Mill(s *State, n int, r *core.Random) ([]EntityID, error) {
	drawn, err := p.Draw(s, n, r)
	if err != nil {
		return nil, err
	}
	if err := s.Transition(drawn, p.DiscardZone); err != nil {
		return drawn, err
	}
	return drawn, nil
}

// ReshuffleDiscardIntoDeck moves every entity from the discard into
// the deck and shuffles the deck via the engine PRNG. Used directly
// for explicit "shuffle your graveyard into your library" effects;
// also called internally by Draw / Mill when AutoReshuffleOnEmpty is
// set.
//
// No-op (returns nil) when the discard is empty.
func (p *DeckPile) ReshuffleDiscardIntoDeck(s *State, r *core.Random) error {
	if s.Size(p.DiscardZone) == 0 {
		return nil
	}
	if err := s.MoveAllTo(p.DeckZone, p.DiscardZone); err != nil {
		return err
	}
	return s.Shuffle(p.DeckZone, r)
}

// DeckSize / DiscardSize report current counts. Convenience for "is
// the deck about to run out?" style guards.
func (p *DeckPile) DeckSize(s *State) int    { return s.Size(p.DeckZone) }
func (p *DeckPile) DiscardSize(s *State) int { return s.Size(p.DiscardZone) }

// PeekTop opens a look-at-the-top session over the top n cards of the
// deck zone. It reveals the cards to viewer only (via RedactForViewer)
// and returns their EntityIDs top-first, without moving or otherwise
// touching the zone. The returned session must be closed with either
// Reorder (the player put the cards back) or CancelPeek (abandon the
// looked-at order and leave the deck as it was).
//
// n must be in [0, DeckSize]; n == 0 is a no-op that returns the zero
// session and no error. n > DeckSize returns ErrPeekLength and leaves
// state untouched. A nil *State returns ErrUnknownZone.
//
// Only one session may cover a given card at a time: opening a second
// session over cards another live session already covers returns
// ErrPeekOverlap, because two contradictory submissions could
// otherwise both claim "the top of the deck". Sessions over disjoint
// slices — two players scrying different depths — are fine.
//
// Viewer is the player the cards are revealed to. "" is legal and
// means "reveal to nobody" — the cards stay Hidden in every redacted
// view, including the spectator view, and the game resolves the
// session itself (e.g. a deterministic "put the cheapest card on top"
// effect that must not inform any player).
func (p *DeckPile) PeekTop(s *State, viewer string, n int) (PeekSession, error) {
	if s == nil {
		return PeekSession{}, ErrUnknownZone
	}
	z, ok := s.Zones[p.DeckZone]
	if !ok {
		return PeekSession{}, ErrUnknownZone
	}
	if n < 0 || n > len(z.Members) {
		return PeekSession{}, ErrPeekLength
	}
	if n == 0 {
		return PeekSession{}, nil
	}
	cards := make([]EntityID, n)
	for i := 0; i < n; i++ {
		cards[i] = z.Members[len(z.Members)-1-i]
	}
	for _, open := range s.Peeks {
		for _, covered := range open.Cards {
			for _, want := range cards {
				if covered == want {
					return PeekSession{}, ErrPeekOverlap
				}
			}
		}
	}
	s.IDs.NextPeekID++
	sess := PeekSession{
		ID:     PeekID(s.IDs.NextPeekID),
		Viewer: viewer,
		Zone:   p.DeckZone,
		Cards:  cards,
	}
	if s.Peeks == nil {
		s.Peeks = map[PeekID]PeekSession{}
	}
	s.Peeks[sess.ID] = sess
	return sess, nil
}

// PeekResult is one entry of a Reorder submission: a card the player
// looked at, and where they want it.
type PeekResult struct {
	Card  EntityID `json:"card"`
	ToTop bool     `json:"to_top"` // true = top of deck, false = bottom
}

// Reorder closes a look-at-the-top session by partitioning the
// session's cards exactly as submitted: every card marked ToTop goes
// back on top of the deck, every card marked bottom goes to the bottom
// of the deck.
//
// Submission order is draw order within each destination group: the
// first ToTop card is drawn first, and among the sunk cards the first
// listed is drawn before the others while the last listed sits at the
// very bottom of the deck. So on a deck whose top is A, B, C with D
// untouched beneath, {"C" to top, "A" bottom, "B" bottom} leaves the
// deck C, D, A, B (top-first): C above every card that stayed, D in
// place under C, and A above B at the very bottom.
//
// Submitting every card with ToTop is the plain "reorder the top N"
// scry; submitting none with ToTop is "put them all on the bottom".
// Cards outside the session keep their relative order, and every card
// appears in the deck exactly once.
//
// results must name each session card exactly once. A missing card, a
// duplicate, or an id the session never covered returns ErrPeekOrder
// and leaves the zone untouched. An unknown (or already closed)
// session returns ErrUnknownPeek. A session whose cards are no longer
// the zone's top slice in the same order — something drew, milled,
// shuffled, or moved a covered card in between — returns ErrPeekStale,
// also without touching the zone. On every error the session stays
// open so the caller can re-reveal, retry, or CancelPeek.
//
// Reorder does not change card Visibility: a card that was Hidden
// before the peek is Hidden again the moment the session closes.
func (p *DeckPile) Reorder(s *State, id PeekID, results []PeekResult) error {
	if s == nil {
		return ErrUnknownPeek
	}
	sess, ok := s.Peeks[id]
	if !ok {
		return ErrUnknownPeek
	}
	if err := validatePeekResults(sess.Cards, results); err != nil {
		return err
	}
	z, ok := s.Zones[sess.Zone]
	if !ok {
		return ErrUnknownZone
	}
	// The session is only applicable while its cards are still exactly
	// the zone's top len(Cards) members, in the same order. Member
	// slices are bottom-first while session Cards are top-first, so
	// compare the reversed tail. Comparing the full ordered slice (not
	// just the set) catches a shuffle or reorder performed by
	// something else between PeekTop and this call; applying a stale
	// submission could duplicate or drop cards.
	cut := len(z.Members) - len(sess.Cards)
	if cut < 0 || !slicesEqual(reversed(z.Members[cut:]), sess.Cards) {
		return ErrPeekStale
	}
	top := make([]EntityID, 0, len(results))
	bottom := make([]EntityID, 0, len(results))
	for _, r := range results {
		if r.ToTop {
			top = append(top, r.Card)
		} else {
			bottom = append(bottom, r.Card)
		}
	}
	// Desired deck, top-first: the kept cards in submission order, then
	// every untouched card in its current order, then the sunk cards in
	// submission order. Members is bottom-first, so lay the same groups
	// down reversed: sunk group reversed, untouched slice as-is, kept
	// group reversed.
	members := make([]EntityID, 0, len(z.Members))
	for i := len(bottom) - 1; i >= 0; i-- {
		members = append(members, bottom[i])
	}
	members = append(members, z.Members[:cut]...)
	for i := len(top) - 1; i >= 0; i-- {
		members = append(members, top[i])
	}
	z.Members = members
	delete(s.Peeks, id)
	return nil
}

// CancelPeek closes a session without reordering: the looked-at cards
// keep their current positions and are hidden again under their own
// Visibility. Unknown ids are a no-op so cleanup paths can call it
// unconditionally.
func (p *DeckPile) CancelPeek(s *State, id PeekID) {
	if s == nil {
		return
	}
	delete(s.Peeks, id)
}

// PeekSessionFor returns the open session with the given id, if any.
func (s *State) PeekSessionFor(id PeekID) (PeekSession, bool) {
	sess, ok := s.Peeks[id]
	if !ok {
		return PeekSession{}, false
	}
	sess.Cards = append([]EntityID(nil), sess.Cards...)
	return sess, true
}

// PeekedBy reports whether entity id is currently covered by an open
// peek session and returns that session. A nil *State reports false.
func (s *State) PeekedBy(id EntityID) (PeekSession, bool) {
	if s == nil {
		return PeekSession{}, false
	}
	for _, sess := range s.Peeks {
		for _, covered := range sess.Cards {
			if covered == id {
				return sess, true
			}
		}
	}
	return PeekSession{}, false
}

// ErrPeekOverlap is returned by PeekTop when the requested cards are
// already covered by another live session.
var ErrPeekOverlap = errors.New("ccg: cards already covered by an open peek session")

// validatePeekResults reports whether results names each of the
// session's cards exactly once.
func validatePeekResults(cards []EntityID, results []PeekResult) error {
	if len(results) != len(cards) {
		return ErrPeekOrder
	}
	want := make(map[EntityID]bool, len(cards))
	for _, id := range cards {
		want[id] = true
	}
	seen := make(map[EntityID]bool, len(results))
	for _, r := range results {
		if !want[r.Card] || seen[r.Card] {
			return ErrPeekOrder
		}
		seen[r.Card] = true
	}
	return nil
}

// reversed returns a new slice holding src top-first from a
// bottom-first Members-style slice.
func reversed(src []EntityID) []EntityID {
	out := make([]EntityID, len(src))
	for i, id := range src {
		out[len(src)-1-i] = id
	}
	return out
}

// slicesEqual reports whether a and b hold the same ids in the same
// order.
func slicesEqual(a, b []EntityID) bool {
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
