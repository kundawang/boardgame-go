package ccg

import (
	"errors"
	"fmt"

	"github.com/tjcran/boardgame-go/core"
)

// Selective opening mulligan.
//
// State.Mulligan (helpers.go) is the legacy helper: it sweeps the whole
// hand, shuffles, and redraws. SelectiveMulligan is the opening-time
// alternative: each player returns only the cards they choose, keeping
// the rest, and every use permanently shrinks that player's opening
// hand cap by an explicit, configurable amount. Usage is recorded in
// State.Mulligans, which is plain JSON, so the bookkeeping survives a
// save/restore (and a replay re-derives it the same way).
//
// The whole operation — validate, return, shuffle, refill — is one
// all-or-nothing call. Every failure mode is checked before the first
// mutation, and the PRNG state is restored on error, so a rejected
// call never leaves a half-used mulligan behind and never burns a
// random step.
//
// Hand-limit rule (explicit):
//
//	initial   = hand size at the player's first *used* mulligan
//	used      = number of successful (non-empty) mulligans so far
//	penalised = max(0, used - FreeUses)
//	cap       = max(MinHand, initial - PenaltyPerUse*penalised)
//
// where `used` counts the mulligan currently being taken. The player
// draws `max(0, cap - kept)` cards, `kept` being the hand size after
// the selected cards have been returned. The final hand size is
// therefore `max(kept, cap)`: the library never forces a discard to
// meet a shrunken cap, so a player who keeps more than the cap simply
// stays over it for that mulligan. Returned cards that are not
// redrawn stay in the deck, so the total card count is conserved.
//
// Card visibility is left untouched, exactly as the legacy Mulligan
// helper leaves it: a game that keeps its deck Hidden and its hand
// OwnerOnly should reveal drawn cards itself (or seed the two zones
// with the visibility it wants). The mulligan never widens or narrows
// what a card's Visibility already permits.
//
// With FreeUses 0 and PenaltyPerUse 1 a 5-card opening that returns 2
// draws 1 and ends at 4 cards: the first use already costs one card of
// hand size. DefaultMulliganConfig supplies exactly that policy. Set
// FreeUses: 1 for the common "first mulligan is free, later ones cost
// a card" rule, or PenaltyPerUse: 0 for plain "redraw as many as you
// return".

// MulliganConfig is the per-match selective-mulligan policy. The zero
// value is inert: MaxUses 0 disables selective mulligans entirely, so
// games that never opt in keep their old State.Mulligan behaviour.
// PenaltyPerUse 0 means the hand cap never shrinks; use
// DefaultMulliganConfig for the "one card per use" rule.
type MulliganConfig struct {
	// MaxUses is how many selective mulligans each player may take
	// during the opening. 0 disables the feature; a negative value
	// means unlimited.
	MaxUses int `json:"max_uses,omitempty"`
	// FreeUses is the number of mulligans, counted from the first,
	// that do not shrink the hand cap. Default 0 — the first use
	// costs a card.
	FreeUses int `json:"free_uses,omitempty"`
	// PenaltyPerUse is how many cards the opening hand cap loses per
	// penalised use. Values <= 0 mean no penalty (the cap stays at
	// the initial hand size).
	PenaltyPerUse int `json:"penalty_per_use,omitempty"`
	// MinHand floors the reduced cap so a player can always keep
	// (though not necessarily refill to) a minimum hand. Values <= 0
	// mean a floor of zero.
	MinHand int `json:"min_hand,omitempty"`
}

// validate rejects configurations that cannot describe a sane rule.
// Called by ConfigureMulligan; SelectiveMulligan trusts the stored copy.
func (c MulliganConfig) validate() error {
	if c.FreeUses < 0 {
		return fmt.Errorf("%w: FreeUses %d", ErrBadMulliganConfig, c.FreeUses)
	}
	if c.PenaltyPerUse < 0 {
		return fmt.Errorf("%w: PenaltyPerUse %d", ErrBadMulliganConfig, c.PenaltyPerUse)
	}
	if c.MinHand < 0 {
		return fmt.Errorf("%w: MinHand %d", ErrBadMulliganConfig, c.MinHand)
	}
	return nil
}

// DefaultMulliganConfig returns the canonical selective-mulligan rule:
// one use per player, hand cap shrinking by one card per use (no free
// first use). This is the "each mulligan costs a card" rule.
func DefaultMulliganConfig() MulliganConfig {
	return MulliganConfig{MaxUses: 1, PenaltyPerUse: 1}
}

// handCap returns the post-mulligan hand cap for a player who has just
// taken their `used`-th (1-based) selective mulligan. The cap never
// exceeds the opening hand size, so a MinHand above it cannot make a
// mulligan grow the hand.
func (c MulliganConfig) handCap(initial, used int) int {
	penalised := used - c.FreeUses
	if penalised < 0 {
		penalised = 0
	}
	cap := initial - c.PenaltyPerUse*penalised
	if cap < c.MinHand {
		cap = c.MinHand
	}
	if cap > initial {
		cap = initial
	}
	if cap < 0 {
		cap = 0
	}
	return cap
}

// MulliganUsage is one player's persisted selective-mulligan
// bookkeeping.
type MulliganUsage struct {
	// InitialHand is the hand size captured at the player's first
	// successful mulligan. The cap shrinks from this value, not from
	// the current (already reduced) hand size.
	InitialHand int `json:"initial_hand,omitempty"`
	// Uses is the number of successful selective mulligans taken.
	Uses int `json:"uses,omitempty"`
	// Pending is true while it is this player's turn to decide in an
	// order started by BeginMulligans; false once they have finished.
	Pending bool `json:"pending,omitempty"`
}

// MulliganState is the persisted selective-mulligan tracker. It is
// JSON-friendly with no custom codec, so it rides along inside State
// (and inside any game struct embedding *State) through save/restore.
type MulliganState struct {
	Config MulliganConfig `json:"config"`
	// Order is the opening decision order set by BeginMulligans. When
	// non-empty, only Order[Current] may act; pass nil/empty for a
	// free-form opening where every player acts independently.
	Order []string `json:"order,omitempty"`
	// Current indexes Order at the player whose decision is pending.
	Current int `json:"current,omitempty"`
	// Players holds per-player usage keyed by player ID.
	Players map[string]*MulliganUsage `json:"players,omitempty"`
}

// MulliganResult describes one applied selective mulligan.
type MulliganResult struct {
	// Player is the player who took the mulligan.
	Player string `json:"player"`
	// Returned is the slice of entity IDs moved from hand to deck, in
	// the order the caller supplied them (after validation).
	Returned []EntityID `json:"returned,omitempty"`
	// Drawn is the slice of entity IDs drawn from the deck into hand,
	// in draw order (top of deck first).
	Drawn []EntityID `json:"drawn,omitempty"`
	// Kept is how many of the player's cards stayed in hand (the hand
	// size after the return, before the refill).
	Kept int `json:"kept"`
	// HandSize is the final hand size after the refill.
	HandSize int `json:"hand_size"`
	// Cap is the hand cap applied to this mulligan.
	Cap int `json:"cap"`
	// Uses is the player's total successful mulligan count, this one
	// included.
	Uses int `json:"uses"`
}

// EventMulliganTaken is published by every applied SelectiveMulligan.
// The payload carries counts and the player ID only — never the
// identity of the returned or drawn cards — so the event is safe to
// surface to opponents whose view redacts the hand.
//
//	player     string — who took the mulligan
//	returned   int    — number of cards returned to the deck
//	drawn      int    — number of cards drawn back
//	hand_size  int    — final hand size
//	uses       int    — total successful mulligans by that player
const EventMulliganTaken = "mulligan_taken"

// SelectiveMulligan failure modes. Each leaves State — zones, entities,
// usage counters, and the PRNG state — exactly as it was.
var (
	// ErrMulliganNotConfigured is returned before ConfigureMulligan (or
	// when the configured MaxUses is 0).
	ErrMulliganNotConfigured = errors.New("ccg: selective mulligan not configured")
	// ErrMulliganExhausted is returned once a player has used MaxUses.
	ErrMulliganExhausted = errors.New("ccg: mulligan uses exhausted")
	// ErrMulliganNotYourTurn is returned when an opening order is set
	// and the caller is not the pending player.
	ErrMulliganNotYourTurn = errors.New("ccg: not your mulligan decision")
	// ErrMulliganDuplicate is returned when the same entity ID appears
	// twice in the returned selection.
	ErrMulliganDuplicate = errors.New("ccg: duplicate entity in mulligan selection")
	// ErrMulliganNotInHand is returned when a selected entity is known
	// but not currently in the given hand zone.
	ErrMulliganNotInHand = errors.New("ccg: selected entity is not in that hand")
	// ErrMulliganDeckEmpty is returned when the deck plus the returned
	// cards cannot supply the refill. The transaction is rejected
	// whole; no cards move and no use is recorded.
	ErrMulliganDeckEmpty = errors.New("ccg: deck exhausted during mulligan refill")
	// ErrMulliganSameZone is returned when hand and deck name the same
	// zone.
	ErrMulliganSameZone = errors.New("ccg: mulligan hand and deck must differ")
	// ErrMulliganNoRandom is returned when a non-empty selection is
	// given without a *core.Random to shuffle the deck.
	ErrMulliganNoRandom = errors.New("ccg: mulligan needs a random source")
	// ErrBadMulliganOrder is returned by BeginMulligans for an empty,
	// duplicate-bearing, or blank-player-ID order.
	ErrBadMulliganOrder = errors.New("ccg: invalid mulligan order")
	// ErrBadMulliganConfig is returned by ConfigureMulligan for
	// negative FreeUses / PenaltyPerUse / MinHand.
	ErrBadMulliganConfig = errors.New("ccg: invalid mulligan config")
	// ErrMulliganUnknownPlayer is returned by FinishMulligan when no
	// opening order is in progress or the player is not part of it.
	ErrMulliganUnknownPlayer = errors.New("ccg: player not in mulligan order")
)

// ConfigureMulligan installs the selective-mulligan policy. Existing
// per-player uses, pending flags, and recorded opening hand sizes are
// preserved, so configuration may be re-applied without disturbing an
// opening already in progress or a prior SeedMulliganHand call;
// changing MaxUses mid-opening is the caller's responsibility.
//
// Configuring with MaxUses 0 leaves the feature disabled while still
// recording the policy — SelectiveMulligan returns
// ErrMulliganNotConfigured until MaxUses is non-zero.
func (s *State) ConfigureMulligan(cfg MulliganConfig) error {
	if err := cfg.validate(); err != nil {
		return err
	}
	if s.Mulligans == nil {
		s.Mulligans = &MulliganState{Players: map[string]*MulliganUsage{}}
	}
	s.Mulligans.Config = cfg
	if s.Mulligans.Players == nil {
		s.Mulligans.Players = map[string]*MulliganUsage{}
	}
	return nil
}

// SeedMulliganHand records a player's opening hand size without
// taking a use. SelectiveMulligan normally captures the opening size
// from the hand on the player's first successful mulligan; call this
// when the opening size should be pinned explicitly — for example a
// game that deals 5 but where the first mulligan may happen after
// other setup steps.
//
// The first recorded value wins: calling again before the player's
// first mulligan is ignored, so the cap rule stays stable for the
// whole opening. size <= 0 is rejected with ErrBadMulliganConfig.
func (s *State) SeedMulliganHand(player string, size int) error {
	if size <= 0 {
		return fmt.Errorf("%w: initial hand size %d", ErrBadMulliganConfig, size)
	}
	if s.Mulligans == nil {
		s.Mulligans = &MulliganState{Players: map[string]*MulliganUsage{}}
	}
	if s.Mulligans.Players == nil {
		s.Mulligans.Players = map[string]*MulliganUsage{}
	}
	u := s.Mulligans.Players[player]
	if u == nil {
		u = &MulliganUsage{}
		s.Mulligans.Players[player] = u
	}
	if u.Uses == 0 && u.InitialHand == 0 {
		u.InitialHand = size
	}
	return nil
}

// BeginMulligans starts an ordered opening decision phase over the
// given players. Each player in `order` acts while pending; when they
// are done deciding (FinishMulligan, or an empty SelectiveMulligan
// selection) the turn advances to the next player, and after the last
// player the tracker goes idle (Current == len(Order), Pending false
// on everyone).
//
// Rejects an empty order, blank player IDs, and duplicates with
// ErrBadMulliganOrder. Per-player usage recorded so far is reset.
// Configuration (ConfigureMulligan) is preserved.
func (s *State) BeginMulligans(order []string) error {
	if len(order) == 0 {
		return ErrBadMulliganOrder
	}
	seen := make(map[string]bool, len(order))
	for _, pid := range order {
		if pid == "" || seen[pid] {
			return ErrBadMulliganOrder
		}
		seen[pid] = true
	}
	if s.Mulligans == nil {
		s.Mulligans = &MulliganState{Players: map[string]*MulliganUsage{}}
	}
	s.Mulligans.Order = append([]string(nil), order...)
	s.Mulligans.Current = 0
	if s.Mulligans.Players == nil {
		s.Mulligans.Players = map[string]*MulliganUsage{}
	}
	// Reset per-player decision state. InitialHand is preserved: it
	// describes the deal (SeedMulliganHand), not the round, so callers
	// may seed before beginning.
	for _, u := range s.Mulligans.Players {
		if u != nil {
			u.Uses = 0
			u.Pending = false
		}
	}
	u := s.Mulligans.Players[order[0]]
	if u == nil {
		u = &MulliganUsage{}
		s.Mulligans.Players[order[0]] = u
	}
	u.Pending = true
	return nil
}

// CurrentMulliganPlayer returns the player whose opening decision is
// pending, or "" when no ordered opening is active. After the last
// player finishes, the order stays in State (for audit/replay) but no
// player is pending.
func (s *State) CurrentMulliganPlayer() string {
	if s.Mulligans == nil || s.Mulligans.Current < 0 || s.Mulligans.Current >= len(s.Mulligans.Order) {
		return ""
	}
	return s.Mulligans.Order[s.Mulligans.Current]
}

// FinishMulligan records that `player` is done deciding and advances
// the opening order. It is idempotent for a player who is already
// done, and a player may finish before using all their allowed uses
// (they simply forfeit the remainder).
//
// Only valid while an ordered opening is active; with no order, every
// player acts independently and there is nothing to finish — that case
// returns ErrMulliganUnknownPlayer. An unknown or not-yet-pending
// player is rejected the same way.
func (s *State) FinishMulligan(player string) error {
	if s.Mulligans == nil || len(s.Mulligans.Order) == 0 {
		return ErrMulliganUnknownPlayer
	}
	// Already finished (order exhausted) is a no-op.
	if s.Mulligans.Current >= len(s.Mulligans.Order) {
		return nil
	}
	pending := s.Mulligans.Order[s.Mulligans.Current]
	if player != pending {
		// Idempotent for a player earlier in the order who already
		// finished: accept it without advancing.
		for i := 0; i < s.Mulligans.Current; i++ {
			if s.Mulligans.Order[i] == player {
				return nil
			}
		}
		return ErrMulliganUnknownPlayer
	}
	if u := s.Mulligans.Players[player]; u != nil {
		u.Pending = false
	}
	s.Mulligans.Current++
	if s.Mulligans.Current < len(s.Mulligans.Order) {
		next := s.Mulligans.Order[s.Mulligans.Current]
		u := s.Mulligans.Players[next]
		if u == nil {
			u = &MulliganUsage{}
			s.Mulligans.Players[next] = u
		}
		u.Pending = true
	}
	return nil
}

// ResetMulligans clears all selective-mulligan bookkeeping, including
// the configuration and opening order. Use when leaving the opening
// phase so stale state does not travel with the match; State keeps the
// field nil (and JSON omits it) until the game opts in again.
func (s *State) ResetMulligans() {
	s.Mulligans = nil
}

// Usage returns a copy of a player's recorded selective-mulligan
// usage. Unknown players yield a zero value with a false existence
// bool. Mutating the returned struct does not affect State.
func (s *State) MulliganUsage(player string) (MulliganUsage, bool) {
	if s.Mulligans == nil {
		return MulliganUsage{}, false
	}
	u := s.Mulligans.Players[player]
	if u == nil {
		return MulliganUsage{}, false
	}
	return *u, true
}

// SelectiveMulligan applies one selective opening mulligan for
// `player`: the listed `returned` cards leave `hand` for `deck`, the
// deck is shuffled with `r`, and cards are drawn back into `hand`
// until the player's (penalty-reduced) opening hand cap is met.
// Unselected cards never leave the hand.
//
// Preconditions and failure modes — each checked before any mutation,
// so a failed call leaves State and the PRNG untouched:
//
//   - ConfigureMulligan must have set MaxUses != 0
//     (ErrMulliganNotConfigured).
//   - hand and deck must be existing, distinct zones
//     (ErrUnknownZone / ErrMulliganSameZone).
//   - If an ordered opening is active, `player` must be the pending
//     player (ErrMulliganNotYourTurn).
//   - `player` must have uses left (ErrMulliganExhausted).
//   - A non-empty `returned` selection must contain unique, known IDs
//     that are all in `hand` (ErrMulliganDuplicate / ErrUnknownEntity /
//     ErrMulliganNotInHand).
//   - The deck, after receiving the returned cards, must hold at least
//     the refill count (ErrMulliganDeckEmpty).
//   - The hand must end within capacity, and the deck must accept the
//     returned cards through its peak (ErrZoneFull).
//
// An empty selection is the "keep / done" gesture: nothing moves, no
// use is recorded (it remains legal even after the last use), no event
// fires, and — in an ordered opening — the decision passes to the next
// player. It returns a zero-value result.
//
// On success it records the use in State.Mulligans (so the cap
// reduction survives save/restore), publishes EventMulliganTaken with
// counts only, and returns the applied result. In an ordered opening
// the player stays pending so they may take another use; call
// FinishMulligan when done.
//
// The draw count is `max(0, cap - kept)` where `kept` is the hand size
// after the return and `cap` follows MulliganConfig.handCap. Returned
// cards that are not redrawn simply stay in the deck; total card count
// is conserved. All of return/shuffle/refill is deterministic given a
// deterministic *core.Random, so replay reproduces it exactly.
func (s *State) SelectiveMulligan(player string, hand, deck ZoneName, returned []EntityID, r *core.Random) (MulliganResult, error) {
	var zero MulliganResult

	if hand == deck {
		return zero, ErrMulliganSameZone
	}
	handZone, ok := s.Zones[hand]
	if !ok {
		return zero, ErrUnknownZone
	}
	deckZone, ok := s.Zones[deck]
	if !ok {
		return zero, ErrUnknownZone
	}
	if s.Mulligans == nil || s.Mulligans.Config.MaxUses == 0 {
		return zero, ErrMulliganNotConfigured
	}
	cfg := s.Mulligans.Config
	// The order gates only while a decision is actually pending; once
	// every player in it has finished, the tracker goes idle and calls
	// proceed freely (the order remains for audit/replay).
	pending := s.CurrentMulliganPlayer()
	if pending != "" && player != pending {
		return zero, ErrMulliganNotYourTurn
	}

	// Empty selection = keep / done. Does not consume a use (so it is
	// legal even after the player has spent every use). In an ordered
	// opening it passes the decision along.
	if len(returned) == 0 {
		if pending != "" {
			if err := s.FinishMulligan(player); err != nil {
				return zero, err
			}
		}
		return zero, nil
	}
	if cfg.MaxUses > 0 && s.mulliganUses(player) >= cfg.MaxUses {
		return zero, ErrMulliganExhausted
	}
	if r == nil {
		return zero, ErrMulliganNoRandom
	}

	// Validate the selection without mutating: unique, known, in hand.
	seen := make(map[EntityID]bool, len(returned))
	for _, id := range returned {
		if seen[id] {
			return zero, fmt.Errorf("%w: %d", ErrMulliganDuplicate, id)
		}
		seen[id] = true
		if _, ok := s.Entities[id]; !ok {
			return zero, fmt.Errorf("%w: %d", ErrUnknownEntity, id)
		}
		if !s.Contains(hand, id) {
			return zero, fmt.Errorf("%w: %d", ErrMulliganNotInHand, id)
		}
	}
	if len(returned) > len(handZone.Members) {
		// Defensive: Contains would have caught it, but keep the
		// arithmetic sound even if a hand zone is malformed.
		return zero, ErrMulliganNotInHand
	}

	// Usage and the cap this mulligan will apply. initial is captured
	// at the first *successful* mulligan; before that, the current
	// hand size is the opening size.
	usage := s.mulliganUses(player)
	initialHand := len(handZone.Members)
	if u := s.mulliganUsageRef(player); u != nil && u.InitialHand > 0 {
		initialHand = u.InitialHand
	}
	used := usage + 1
	capN := cfg.handCap(initialHand, used)
	kept := len(handZone.Members) - len(returned)
	need := capN - kept
	if need < 0 {
		need = 0
	}

	// Deck must supply the refill after receiving the returned cards.
	if s.Size(deck)+len(returned) < need {
		return zero, fmt.Errorf("%w: need %d, have %d", ErrMulliganDeckEmpty, need, s.Size(deck)+len(returned))
	}
	// Peak occupancy: the returned cards live in the deck until drawn.
	if deckZone.Capacity > 0 && len(deckZone.Members)+len(returned) > deckZone.Capacity {
		return zero, ErrZoneFull
	}
	finalHand := kept + need
	if handZone.Capacity > 0 && finalHand > handZone.Capacity {
		return zero, ErrZoneFull
	}

	// Snapshot everything the mutation phase can touch, so an
	// unexpected mid-mutation error (all known failure modes are
	// pre-checked, so this is defence in depth) restores the exact
	// pre-call state: no moved cards, no burned random step, no lost
	// half-mulligan.
	var rngState uint64
	if r != nil {
		rngState = r.State()
	}
	rollback := s.snapshotMulliganZones(hand, deck)
	rollbackUsage := s.snapshotMulliganUsage(player)
	fail := func(err error) (MulliganResult, error) {
		if r != nil {
			r.SetState(rngState)
		}
		rollback.restore(s)
		rollbackUsage.restore(s, player)
		return zero, err
	}

	for _, id := range returned {
		if err := s.MoveTo(id, deck); err != nil {
			return fail(err)
		}
	}
	if err := s.Shuffle(deck, r); err != nil {
		return fail(err)
	}
	drawn := make([]EntityID, 0, need)
	if need > 0 {
		got, err := s.Draw(deck, need)
		if err != nil {
			return fail(err)
		}
		if len(got) != need {
			// Draw clamps rather than errors when short. We validated
			// the count above, so treat a shortfall as a rejection.
			return fail(fmt.Errorf("%w: drew %d of %d", ErrMulliganDeckEmpty, len(got), need))
		}
		drawn = got
		if err := s.Transition(drawn, hand); err != nil {
			return fail(err)
		}
	}

	// Commit usage last, once the transition has fully succeeded.
	u := s.mulliganUsageRef(player)
	if u == nil {
		u = &MulliganUsage{}
		s.Mulligans.Players[player] = u
	}
	if u.Uses == 0 && u.InitialHand == 0 {
		u.InitialHand = initialHand
	}
	u.Uses++
	// Copy the exported slices in the result so callers can't mutate
	// State's zone order through them.
	returnedCopy := append([]EntityID(nil), returned...)
	drawnCopy := append([]EntityID(nil), drawn...)

	s.Publish(Event{
		Type: EventMulliganTaken,
		Data: map[string]any{
			"player":    player,
			"returned":  len(returned),
			"drawn":     len(drawn),
			"hand_size": s.Size(hand),
			"uses":      u.Uses,
		},
	})

	return MulliganResult{
		Player:   player,
		Returned: returnedCopy,
		Drawn:    drawnCopy,
		Kept:     kept,
		HandSize: s.Size(hand),
		Cap:      capN,
		Uses:     u.Uses,
	}, nil
}

// cloneMulligans returns a deep copy safe to hand to a redacted view.
func (m *MulliganState) clone() *MulliganState {
	if m == nil {
		return nil
	}
	out := &MulliganState{
		Config:  m.Config,
		Order:   append([]string(nil), m.Order...),
		Current: m.Current,
	}
	if m.Players != nil {
		out.Players = make(map[string]*MulliganUsage, len(m.Players))
		for k, v := range m.Players {
			if v == nil {
				continue
			}
			cp := *v
			out.Players[k] = &cp
		}
	}
	return out
}

// mulliganUses returns a player's successful mulligan count.
func (s *State) mulliganUses(player string) int {
	if u := s.mulliganUsageRef(player); u != nil {
		return u.Uses
	}
	return 0
}

// mulliganUsageRef returns the mutable per-player record, or nil.
func (s *State) mulliganUsageRef(player string) *MulliganUsage {
	if s.Mulligans == nil || s.Mulligans.Players == nil {
		return nil
	}
	return s.Mulligans.Players[player]
}

// mulliganZoneSnapshot captures the two zones a mulligan mutates plus
// the Zone field of every entity that could have moved between them.
type mulliganZoneSnapshot struct {
	handName, deckName ZoneName
	handMembers        []EntityID
	deckMembers        []EntityID
	// entityZones records the pre-call zone of every entity that was in
	// either zone (returned cards move, drawn cards move).
	entityZones map[EntityID]ZoneName
}

func (s *State) snapshotMulliganZones(hand, deck ZoneName) mulliganZoneSnapshot {
	snap := mulliganZoneSnapshot{
		handName:    hand,
		deckName:    deck,
		entityZones: map[EntityID]ZoneName{},
	}
	if z, ok := s.Zones[hand]; ok {
		snap.handMembers = append([]EntityID(nil), z.Members...)
		for _, id := range z.Members {
			snap.entityZones[id] = hand
		}
	}
	if z, ok := s.Zones[deck]; ok {
		snap.deckMembers = append([]EntityID(nil), z.Members...)
		for _, id := range z.Members {
			snap.entityZones[id] = deck
		}
	}
	return snap
}

func (snap *mulliganZoneSnapshot) restore(s *State) {
	if z, ok := s.Zones[snap.handName]; ok {
		z.Members = append([]EntityID(nil), snap.handMembers...)
	}
	if z, ok := s.Zones[snap.deckName]; ok {
		z.Members = append([]EntityID(nil), snap.deckMembers...)
	}
	for id, zone := range snap.entityZones {
		if e, ok := s.Entities[id]; ok {
			e.Zone = zone
			s.Entities[id] = e
		}
	}
}

// mulliganUsageSnapshot captures one player's usage record (including
// its absence) so a rollback can restore it exactly.
type mulliganUsageSnapshot struct {
	present bool
	usage   MulliganUsage
}

func (s *State) snapshotMulliganUsage(player string) mulliganUsageSnapshot {
	if u := s.mulliganUsageRef(player); u != nil {
		return mulliganUsageSnapshot{present: true, usage: *u}
	}
	return mulliganUsageSnapshot{}
}

func (snap mulliganUsageSnapshot) restore(s *State, player string) {
	if s.Mulligans == nil {
		return
	}
	if !snap.present {
		delete(s.Mulligans.Players, player)
		return
	}
	u := snap.usage
	s.Mulligans.Players[player] = &u
}
