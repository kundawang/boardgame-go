// Package draft is a multiplayer card-drafting game (the 7 Wonders
// booster-draft flow) built on the boardgame-go engine. It is the
// reference example for *sealed picks with pack passing*: every round
// each player secretly chooses one card from the pack in front of
// them; once every player has locked in, the engine commits all picks
// atomically and passes each depleted pack to the neighbouring seat,
// all in a single reducer pass.
//
// The flow composes entirely from existing engine primitives — no
// engine changes:
//
//   - Turn.ActivePlayers = ActivePlayersAllOnce makes every player
//     active with a one-move budget, so the engine removes a player
//     from the active set as soon as they pick and rejects a second
//     pick with ErrInactivePlayer (core/stage.go, core/reducer.go).
//   - The pick move buffers each choice in G.Pending, keyed by player.
//     PlayerView hides other seats' pending picks and every card face
//     down to the viewer; Move.Redact keeps the chosen card out of the
//     move log seen by other seats.
//   - When the last player picks (len(Pending) == NumPlayers), pick
//     queues the server-only "reveal" move via mc.Queue.Push. It drains
//     in the same reducer pass as the final pick, so the commit —
//     selected cards into picked zones, depleted packs rotated to the
//     next seat, round/direction bookkeeping — is one atomic state
//     update. A validation failure inside reveal rolls the whole pass
//     back to the pre-pick state (core/reducer.go), so no card is ever
//     lost or duplicated.
//
// Hidden information rides on ccg visibility: a pack card is Hidden to
// the world but carries a RevealTo grant for the seat currently
// drafting from that pack; picking a card clears the grants, stamps
// its Owner, and flips it to OwnerOnly. ccg.State.RedactForViewer then
// projects the right face-down view per seat with no per-game card
// filtering.
//
// Determinism: setup takes a seed (setup-time shuffle uses the same
// fixed-seed helper pattern as hearts/loveletter because Setup has no
// MoveContext), and every later step is pure reducer work. A fixed
// seed plus a fixed move log replays byte-identically via core.Replay.
package draft

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/tjcran/boardgame-go/core"
	"github.com/tjcran/boardgame-go/modules/ccg"
)

// Direction names the way depleted packs travel between rounds.
type Direction string

const (
	// DirectionLeft passes each pack toward the previous seat in
	// PlayOrder (index-1, wrapping). This is the conventional
	// first-direction of a booster draft.
	DirectionLeft Direction = "left"
	// DirectionRight passes each pack toward the next seat (index+1).
	DirectionRight Direction = "right"
)

// SetupData configures a fresh draft match. The zero value drafts six
// cards per player with leftward passing, shuffled off seed 0.
type SetupData struct {
	// CardsPerPlayer is the initial pack size; it also fixes the number
	// of draft rounds (each round consumes one card per pack).
	CardsPerPlayer int `json:"cardsPerPlayer"`
	// Seed makes the opening shuffle reproducible. Zero is a valid
	// deterministic seed, not "pick randomly".
	Seed uint64 `json:"seed"`
	// FirstDirection overrides the default (left) pass direction for
	// round 1. Empty means left.
	FirstDirection Direction `json:"firstDirection,omitempty"`
	// SwitchDirection, when true, flips the pass direction after every
	// round. When false every round passes the same way.
	SwitchDirection bool `json:"switchDirection,omitempty"`
}

// State is the draft G payload. It embeds *ccg.State for the
// entity/zone/visibility bookkeeping and adds the sealed-pick fields.
type State struct {
	*ccg.State

	// Pending holds each player's secret pick for the round currently
	// open for submissions, keyed by player ID. Hidden from other seats
	// by PlayerView and cleared on reveal. A present key means that
	// player has locked in.
	Pending map[string]ccg.EntityID `json:"pending"`

	// Picks records, for each completed round, the card each player
	// committed (keyed by player ID). Public once revealed — the cards
	// themselves also sit in that player's picked zone.
	Picks []map[string]ccg.EntityID `json:"picks,omitempty"`

	// Round is the 1-based index of the round currently open for
	// submissions.
	Round int `json:"round"`

	// RoundsTotal is the planned number of rounds (setup pack size).
	RoundsTotal int `json:"roundsTotal"`

	// Direction is the direction packs travel when the current round
	// commits.
	Direction Direction `json:"direction"`

	// SwitchDirection records the setup choice to flip Direction after
	// each commit.
	SwitchDirection bool `json:"switchDirection,omitempty"`

	// AutoPick logs, for the just-committed round, the seats whose pick
	// was substituted by reveal because their submission was missing or
	// invalid. Deterministic record for audit/replay; empty in a clean
	// game. Rewritten each reveal.
	AutoPick []AutoPickRecord `json:"autoPick,omitempty"`
}

// AutoPickRecord explains one reveal-time substitution.
type AutoPickRecord struct {
	Player string       `json:"player"`
	Card   ccg.EntityID `json:"card"`
	// Reason is "missing" (no submission arrived), "unknown" (card ID
	// not in the player's pack), or "duplicate" (the same card was
	// claimed by an earlier seat's submission this round).
	Reason string `json:"reason"`
}

const (
	defaultCardsPerPlayer = 6

	packZonePrefix   = "pack:"
	pickedZonePrefix = "picked:"

	autoMissing   = "missing"
	autoUnknown   = "unknown"
	autoDuplicate = "duplicate"
)

// Sentinel errors wrap core.ErrInvalidMove so callers can errors.Is
// against either.
var (
	errEmptyPack = fmt.Errorf("%w: pack is empty", core.ErrInvalidMove)
	errNotInPack = fmt.Errorf("%w: card is not in your current pack", core.ErrInvalidMove)
)

func packZone(pid string) ccg.ZoneName   { return ccg.ZoneName(packZonePrefix + pid) }
func pickedZone(pid string) ccg.ZoneName { return ccg.ZoneName(pickedZonePrefix + pid) }

// New returns the registered draft Game definition. Pass to a
// match.Manager.
func New() *core.Game {
	return &core.Game{
		Name:       "card-draft",
		MinPlayers: 2,
		MaxPlayers: 7,
		Setup:      setup,
		DecodeG:    decodeG,
		Moves: map[string]any{
			// pick is redacted so a player's choice never appears in the
			// move log seen by other seats before the round commits.
			"pick": core.Move{Move: pick, Redact: true},
			// reveal is server-driven only: clients cannot trigger a
			// commit directly; pick queues it once every seat is in.
			"reveal": core.Move{Move: reveal, ServerOnly: true, NoLimit: true},
		},
		// Every player active with a one-move budget each round. The
		// engine removes a player from the active set after they pick;
		// reveal re-arms the set for the next round.
		Turn: &core.TurnConfig{
			ActivePlayers: &core.ActivePlayersAllOnce,
		},
		PlayerView: playerView,
		// Backstop: the primary end-of-match signal is reveal's
		// EndGame event; EndIf also catches a fully-drafted state if a
		// future move path ever reaches the reducer without it.
		EndIf:     endIf,
		Enumerate: enumerate,
	}
}

// setup builds one shuffled deck of cardsPerPlayer*numPlayers cards,
// deals one pack per seat, grants each seat visibility of its own
// pack, and opens round 1. The shuffle is driven by a deterministic
// splitmix64 stream off the supplied seed — Setup has no MoveContext,
// so the Random plugin isn't available yet (same pattern as hearts and
// loveletter).
func setup(ctx core.Ctx, raw any) core.G {
	cfg := SetupData{
		CardsPerPlayer: defaultCardsPerPlayer,
		FirstDirection: DirectionLeft,
	}
	switch sd := raw.(type) {
	case SetupData:
		cfg = mergeSetup(cfg, sd)
	case *SetupData:
		if sd != nil {
			cfg = mergeSetup(cfg, *sd)
		}
	case map[string]any:
		if v, ok := sd["cardsPerPlayer"].(float64); ok && v > 0 {
			cfg.CardsPerPlayer = int(v)
		}
		if v, ok := sd["seed"].(float64); ok {
			cfg.Seed = uint64(v)
		}
		if v, ok := sd["firstDirection"].(string); ok && v != "" {
			cfg.FirstDirection = Direction(v)
		}
		if v, ok := sd["switchDirection"].(bool); ok {
			cfg.SwitchDirection = v
		}
	}
	if cfg.FirstDirection != DirectionRight {
		cfg.FirstDirection = DirectionLeft
	}

	s := ccg.NewState()
	for _, pid := range ctx.PlayOrder {
		// Packs are ordered so positional tests stay meaningful; picked
		// zones are unordered collections.
		s.NewZone(packZone(pid), true)
		s.NewZone(pickedZone(pid), false)
	}

	// Mint the whole pool. Cards carry a public label so tests and UIs
	// can name them; identity is the EntityID, which stays stable for
	// the card's whole life.
	total := cfg.CardsPerPlayer * ctx.NumPlayers
	ids := make([]ccg.EntityID, 0, total)
	for i := 0; i < total; i++ {
		id := s.NewEntity("card", "", map[string]any{
			"label": fmt.Sprintf("C%02d", i+1),
		})
		// Face-down by default: nobody may inspect a pack they aren't
		// drafting from. A per-seat RevealTo grant is added below.
		s.SetVisibility(id, ccg.Hidden)
		ids = append(ids, id)
	}

	shuffled := deterministicShuffle(ids, cfg.Seed)

	// Deal contiguous cards off the shuffled pool round-robin by seat,
	// so each pack starts with cardsPerPlayer distinct cards.
	packOf := make(map[ccg.EntityID]string, total)
	for i, id := range shuffled {
		seat := ctx.PlayOrder[i%len(ctx.PlayOrder)]
		if err := s.Add(packZone(seat), id); err != nil {
			panic(fmt.Sprintf("draft: setup deal: %v", err))
		}
		s.RevealTo(id, seat)
		packOf[id] = seat
	}

	return &State{
		State:           s,
		Pending:         map[string]ccg.EntityID{},
		Round:           1,
		RoundsTotal:     cfg.CardsPerPlayer,
		Direction:       cfg.FirstDirection,
		SwitchDirection: cfg.SwitchDirection,
	}
}

func mergeSetup(base, in SetupData) SetupData {
	out := base
	if in.CardsPerPlayer > 0 {
		out.CardsPerPlayer = in.CardsPerPlayer
	}
	out.Seed = in.Seed
	if in.FirstDirection == DirectionLeft || in.FirstDirection == DirectionRight {
		out.FirstDirection = in.FirstDirection
	}
	out.SwitchDirection = in.SwitchDirection
	return out
}

// deterministicShuffle is the setup-time-only Fisher–Yates over a
// splitmix64 stream (the same construction loveletter uses). After
// setup, the draft performs no further randomness — passing is
// deterministic — so replay needs nothing beyond the seed + move log.
func deterministicShuffle(in []ccg.EntityID, seed uint64) []ccg.EntityID {
	out := make([]ccg.EntityID, len(in))
	copy(out, in)
	state := seed
	next := func() uint64 {
		state += 0x9E3779B97F4A7C15
		z := state
		z = (z ^ (z >> 30)) * 0xBF58476D1CE4E5B9
		z = (z ^ (z >> 27)) * 0x94D049BB133111EB
		return z ^ (z >> 31)
	}
	for i := len(out) - 1; i > 0; i-- {
		j := int(next() % uint64(i+1))
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// pick records the calling player's secret card choice. It only
// validates that the named card is currently in the caller's pack;
// reveal re-validates every submission defensively before committing.
// When the pick completes the round, reveal is queued so commit + pass
// land in the same atomic reducer pass.
func pick(mc *core.MoveContext, args ...any) (core.G, error) {
	if len(args) < 1 {
		return mc.G, fmt.Errorf("%w: missing card id", core.ErrInvalidMove)
	}
	cardID, err := toEntityID(args[0])
	if err != nil {
		return mc.G, fmt.Errorf("%w: %v", core.ErrInvalidMove, err)
	}

	s := clone(mc.G.(*State))
	zone := packZone(mc.PlayerID)
	if s.Size(zone) == 0 {
		return mc.G, errEmptyPack
	}
	if !s.Contains(zone, cardID) {
		return mc.G, errNotInPack
	}
	s.Pending[mc.PlayerID] = cardID

	if len(s.Pending) == mc.Ctx.NumPlayers {
		mc.Queue.Push("", "reveal")
	}
	return s, nil
}

// reveal commits one full round. It is server-only and queued by pick;
// it never runs from a client request.
//
// Resolution order is fixed so every edge case has a deterministic
// outcome:
//
//  1. Seats are walked in PlayOrder. A submission missing, naming an
//     unknown/out-of-pack card, or naming a card already claimed by an
//     earlier seat is replaced by the deterministic fallback (the
//     first card of that seat's current pack) and recorded in
//     AutoPick. The rejected submission never moves a card.
//  2. Every chosen card moves from its pack zone to its player's
//     picked zone: grants are cleared, Owner is stamped, and the
//     visibility flips to OwnerOnly.
//  3. The now-depleted packs rotate one seat in the current direction,
//     preserving each pack's card order, and RevealTo grants move with
//     them so only the receiving seat can see the incoming cards.
//  4. Round/direction bookkeeping advances; the active set re-arms, or
//     the match ends when every pack is empty.
//
// All card movement goes through ccg.MoveTo, whose capacity check runs
// before the source removal: a failure leaves every card in place and
// the error rolls the whole external pick back, so no card is lost or
// duplicated.
func reveal(mc *core.MoveContext, _ ...any) (core.G, error) {
	s := clone(mc.G.(*State))
	order := mc.Ctx.PlayOrder

	// Step 1: resolve each seat's effective pick in seat order.
	claims := make(map[ccg.EntityID]bool, len(order))
	picks := make(map[string]ccg.EntityID, len(order))
	s.AutoPick = nil
	for _, pid := range order {
		zone := packZone(pid)
		chosen, have := s.Pending[pid]
		reason := ""
		switch {
		case !have:
			reason = autoMissing
		case claims[chosen]:
			// Checked before the in-pack rule: with disjoint packs, a
			// card another seat already claimed can never be a legal
			// pick for this seat, and "duplicate" is the more precise
			// diagnosis of why the submission is void.
			reason = autoDuplicate
		case !s.Contains(zone, chosen):
			reason = autoUnknown
		}
		if reason != "" {
			// Deterministic fallback: the first unclaimed member of the
			// seat's own current pack. An empty pack means there is
			// nothing to draft this round — skip the seat rather than
			// invent a card.
			z, ok := s.Zones[zone]
			if !ok || len(z.Members) == 0 {
				continue
			}
			fallback := ccg.EntityID(0)
			for _, id := range z.Members {
				if !claims[id] {
					fallback = id
					break
				}
			}
			if fallback == 0 {
				continue
			}
			s.AutoPick = append(s.AutoPick, AutoPickRecord{
				Player: pid,
				Card:   fallback,
				Reason: reason,
			})
			chosen = fallback
		}
		claims[chosen] = true
		picks[pid] = chosen
	}

	// Step 2: commit picks. Move first, visibility after — MoveTo is
	// all-or-nothing per call and any error aborts before state leaks.
	for _, pid := range order {
		card, ok := picks[pid]
		if !ok {
			continue
		}
		if err := s.MoveTo(card, pickedZone(pid)); err != nil {
			return mc.G, fmt.Errorf("draft: commit pick for %s: %w", pid, err)
		}
		setOwner(s, card, pid)
		clearGrants(s, card)
		s.SetVisibility(card, ccg.OwnerOnly)
	}

	// Step 3: rotate the depleted packs. Snapshot each pack's members
	// first so the rotations below read from stable lists while the
	// live zones mutate. Each card moves exactly once, source zone !=
	// destination, so MoveTo's remove-then-append preserves every
	// snapshot's card order in the receiving zone.
	type packSnapshot struct {
		seat  string
		cards []ccg.EntityID
	}
	snapshots := make([]packSnapshot, 0, len(order))
	for _, pid := range order {
		z := s.Zones[packZone(pid)]
		snapshots = append(snapshots, packSnapshot{
			seat:  pid,
			cards: append([]ccg.EntityID(nil), z.Members...),
		})
	}
	// Destination seat i receives the pack previously held by i-offset
	// under the current direction.
	offset := passOffset(s.Direction)
	for i, dstPid := range order {
		src := snapshots[(i-offset+len(order))%len(order)]
		for _, card := range src.cards {
			if err := s.MoveTo(card, packZone(dstPid)); err != nil {
				return mc.G, fmt.Errorf("draft: pass pack to %s: %w", dstPid, err)
			}
			// The grant travels with the pack: only the receiving seat
			// may see these face-down cards next round.
			s.ConcealFrom(card, src.seat)
			s.RevealTo(card, dstPid)
		}
	}

	// Step 4: bookkeeping.
	s.Picks = append(s.Picks, picks)
	s.Pending = map[string]ccg.EntityID{}
	s.Round++
	if s.SwitchDirection {
		if s.Direction == DirectionLeft {
			s.Direction = DirectionRight
		} else {
			s.Direction = DirectionLeft
		}
	}

	// Re-arm every seat for the next round, or end the match once every
	// pack has been drafted. EndGame (not Game.EndIf) is needed because
	// this runs inside a cascade drain step.
	if draftComplete(s, order) {
		mc.Events.EndGame(endPayload(s, order))
	} else {
		mc.Events.SetActivePlayers(core.ActivePlayersAllOnce)
	}
	return s, nil
}

// passOffset maps a direction to the PlayOrder delta from a
// destination seat to the seat whose pack it receives:
//
//   - left: packs flow index → index-1, so destination i receives
//     from i+1 (offset -1).
//   - right: packs flow index → index+1, so destination i receives
//     from i-1 (offset +1).
func passOffset(dir Direction) int {
	if dir == DirectionRight {
		return 1
	}
	return -1
}

// draftComplete reports whether every pack is empty. Packs shrink by
// one card per round, so this fires exactly after the final round.
func draftComplete(s *State, order []string) bool {
	for _, pid := range order {
		if s.Size(packZone(pid)) > 0 {
			return false
		}
	}
	return true
}

// endPayload builds the public match result: each seat's picked card
// IDs in PlayOrder-derived maps.
func endPayload(s *State, order []string) map[string]any {
	picked := make(map[string][]ccg.EntityID, len(order))
	for _, pid := range order {
		if z, ok := s.Zones[pickedZone(pid)]; ok {
			picked[pid] = append([]ccg.EntityID(nil), z.Members...)
		}
	}
	return map[string]any{
		"picked": picked,
		"rounds": s.RoundsTotal,
	}
}

// endIf is the Game.EndIf backstop for a fully-drafted state. The
// normal end path is reveal's EndGame event.
func endIf(mc *core.MoveContext) any {
	s := mc.G.(*State)
	if !draftComplete(s, mc.Ctx.PlayOrder) {
		return nil
	}
	return endPayload(s, mc.Ctx.PlayOrder)
}

// enumerate lists every card in the active player's current pack as a
// legal pick. Drives bots and "legal moves" client APIs.
func enumerate(g core.G, ctx core.Ctx, playerID string) []core.EnumerateAction {
	if ctx.ActivePlayers == nil {
		return nil
	}
	if _, active := ctx.ActivePlayers[playerID]; !active {
		return nil
	}
	s, ok := g.(*State)
	if !ok {
		return nil
	}
	if _, done := s.Pending[playerID]; done {
		return nil
	}
	z, ok := s.Zones[packZone(playerID)]
	if !ok {
		return nil
	}
	out := make([]core.EnumerateAction, 0, len(z.Members))
	for _, id := range z.Members {
		out = append(out, core.EnumerateAction{
			Move: "pick",
			Args: []any{id},
		})
	}
	return out
}

// playerView redacts G for a seat. It combines two hiding layers:
//
//   - ccg.RedactForViewer collapses every card the viewer may not see
//     to an identity-less stub: other seats' pack cards (Hidden, no
//     grant) and other seats' picked cards (OwnerOnly). The viewer's
//     own pack and picks pass through verbatim.
//   - The Pending submission map is filtered to the viewer's own entry,
//     so neither the content nor the key set of another seat's
//     uncommitted pick leaks beyond the engine's own
//     "still active / already picked" signal in ctx.ActivePlayers.
//
// Spectators (playerID="") see no card identities and no pending picks.
func playerView(g core.G, _ core.Ctx, playerID string) core.G {
	src := g.(*State)
	view := &State{
		State:           src.State.RedactForViewer(playerID),
		Pending:         map[string]ccg.EntityID{},
		Round:           src.Round,
		RoundsTotal:     src.RoundsTotal,
		Direction:       src.Direction,
		SwitchDirection: src.SwitchDirection,
	}
	if playerID != "" {
		if card, ok := src.Pending[playerID]; ok {
			view.Pending[playerID] = card
		}
	}
	if len(src.Picks) > 0 {
		view.Picks = make([]map[string]ccg.EntityID, len(src.Picks))
		for i, round := range src.Picks {
			view.Picks[i] = make(map[string]ccg.EntityID, len(round))
			for pid, card := range round {
				view.Picks[i][pid] = card
			}
		}
	}
	// AutoPick records carry card IDs; strip the ID for anyone but the
	// affected seat while keeping the reason and player public.
	for _, rec := range src.AutoPick {
		card := rec.Card
		if rec.Player != playerID {
			card = 0
		}
		view.AutoPick = append(view.AutoPick, AutoPickRecord{
			Player: rec.Player,
			Card:   card,
			Reason: rec.Reason,
		})
	}
	return view
}

// decodeG reconstructs the typed G after a serializing-store load. The
// draft holds no in-memory subscribers, so a plain unmarshal suffices;
// the hook exists so persisted matches keep their concrete *State type
// instead of arriving as map[string]any.
func decodeG(raw json.RawMessage) (core.G, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	s := &State{State: ccg.NewState()}
	if err := json.Unmarshal(raw, s); err != nil {
		return nil, err
	}
	return s, nil
}

// setOwner stamps the entity's Owner. ccg exposes SetController but
// not SetOwner; re-store the value-typed Entity the same way the
// library's own mutators do.
func setOwner(s *State, id ccg.EntityID, owner string) {
	e, ok := s.Entities[id]
	if !ok {
		return
	}
	e.Owner = owner
	s.Entities[id] = e
}

// clearGrants removes every RevealTo visibility grant on an entity.
// Picked cards rely on OwnerOnly + Owner alone; stale pack-time grants
// would otherwise let every seat that once held the pack keep seeing
// the card.
func clearGrants(s *State, id ccg.EntityID) {
	e, ok := s.Entities[id]
	if !ok {
		return
	}
	e.RevealedTo = nil
	s.Entities[id] = e
}

// clone returns a deep-enough copy of State for one move's mutations.
// The embedded ccg.State gets fresh maps and slices, including
// per-entity Attrs maps and RevealedTo slices, so ccg's value-typed
// re-store mutators can never write through into the pre-move state.
func clone(s *State) *State {
	cp := &State{
		State: &ccg.State{
			Entities:       make(map[ccg.EntityID]ccg.Entity, len(s.Entities)),
			Zones:          make(map[ccg.ZoneName]*ccg.Zone, len(s.Zones)),
			Modifiers:      make(map[ccg.ModifierID]ccg.Modifier, len(s.Modifiers)),
			Events:         append([]ccg.Event(nil), s.Events...),
			PendingEffects: append([]ccg.Effect(nil), s.PendingEffects...),
			StagedTriggers: append([]ccg.Effect(nil), s.StagedTriggers...),
			IDs:            s.IDs,
		},
		Pending:         make(map[string]ccg.EntityID, len(s.Pending)),
		Round:           s.Round,
		RoundsTotal:     s.RoundsTotal,
		Direction:       s.Direction,
		SwitchDirection: s.SwitchDirection,
	}
	for id, e := range s.Entities {
		if e.Attrs != nil {
			attrs := make(map[string]any, len(e.Attrs))
			for k, v := range e.Attrs {
				attrs[k] = v
			}
			e.Attrs = attrs
		}
		if e.RevealedTo != nil {
			e.RevealedTo = append([]string(nil), e.RevealedTo...)
		}
		if e.Mask != nil {
			mask := make(map[string]any, len(e.Mask))
			for k, v := range e.Mask {
				mask[k] = v
			}
			e.Mask = mask
		}
		cp.Entities[id] = e
	}
	for name, z := range s.Zones {
		cp.Zones[name] = &ccg.Zone{
			Name:     z.Name,
			Ordered:  z.Ordered,
			Capacity: z.Capacity,
			Members:  append([]ccg.EntityID(nil), z.Members...),
		}
	}
	for id, m := range s.Modifiers {
		cp.Modifiers[id] = m
	}
	for pid, card := range s.Pending {
		cp.Pending[pid] = card
	}
	if len(s.Picks) > 0 {
		cp.Picks = make([]map[string]ccg.EntityID, len(s.Picks))
		for i, round := range s.Picks {
			cp.Picks[i] = make(map[string]ccg.EntityID, len(round))
			for pid, card := range round {
				cp.Picks[i][pid] = card
			}
		}
	}
	cp.AutoPick = append([]AutoPickRecord(nil), s.AutoPick...)
	return cp
}

// toEntityID coerces the move argument's assorted numeric shapes (live
// Go calls pass ccg.EntityID; transports and replays deliver JSON
// numbers) into an EntityID.
func toEntityID(v any) (ccg.EntityID, error) {
	switch x := v.(type) {
	case ccg.EntityID:
		return x, nil
	case uint64:
		return ccg.EntityID(x), nil
	case int:
		if x >= 0 {
			return ccg.EntityID(x), nil
		}
	case int64:
		if x >= 0 {
			return ccg.EntityID(x), nil
		}
	case float64:
		if x >= 0 {
			return ccg.EntityID(uint64(x)), nil
		}
	}
	return 0, errors.New("not an entity id")
}
