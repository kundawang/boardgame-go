package draft

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/tjcran/boardgame-go/core"
	"github.com/tjcran/boardgame-go/modules/ccg"
)

// --- helpers -----------------------------------------------------------

func newMatch(t testing.TB, numPlayers int, setupData any) (*core.Game, core.State) {
	if t != nil {
		t.Helper()
	}
	g := New()
	s := core.NewMatch(g, numPlayers, setupData)
	return g, s
}

func pickReq(pid string, card ccg.EntityID) core.MoveRequest {
	return core.MoveRequest{PlayerID: pid, Move: "pick", Args: []any{card}}
}

func mustApply(t testing.TB, g *core.Game, s core.State, req core.MoveRequest) core.State {
	if t != nil {
		t.Helper()
	}
	next, err := core.Apply(g, s, req)
	if err != nil {
		t.Fatalf("apply %s by %s: %v", req.Move, req.PlayerID, err)
	}
	return next
}

func stateOf(s core.State) *State { return s.G.(*State) }

func packMembers(s *State, pid string) []ccg.EntityID {
	return append([]ccg.EntityID(nil), s.Zones[packZone(pid)].Members...)
}

func pickedMembers(s *State, pid string) []ccg.EntityID {
	z, ok := s.Zones[pickedZone(pid)]
	if !ok {
		return nil
	}
	return append([]ccg.EntityID(nil), z.Members...)
}

// allCardIDs returns every card entity ID in the match, sorted by ID.
func allCardIDs(s *State) []ccg.EntityID {
	out := make([]ccg.EntityID, 0, len(s.Entities))
	for id, e := range s.Entities {
		if e.Type == "card" {
			out = append(out, id)
		}
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// assertNoCardLost verifies the conservation invariant: every card
// exists exactly once, in exactly one zone, with no zone holding a
// duplicate ID.
func assertNoCardLost(t *testing.T, s *State) {
	t.Helper()
	seen := map[ccg.EntityID]string{}
	for name, z := range s.Zones {
		for _, id := range z.Members {
			if other, dup := seen[id]; dup {
				t.Fatalf("card %d in two zones: %s and %s", id, other, name)
			}
			seen[id] = string(name)
		}
	}
	for _, id := range allCardIDs(s) {
		if _, ok := seen[id]; !ok {
			t.Fatalf("card %d is not in any zone", id)
		}
	}
}

// playRound drives one complete round using each active player's
// first-listed pack card, submitting in the given seat order. Returns
// the resulting state and the card each player picked.
func playRound(t testing.TB, g *core.Game, s core.State, submitOrder ...string) (core.State, map[string]ccg.EntityID) {
	if t != nil {
		t.Helper()
	}
	before := stateOf(s)
	choices := map[string]ccg.EntityID{}
	for _, pid := range submitOrder {
		card := before.Zones[packZone(pid)].Members[0]
		choices[pid] = card
		s = mustApply(t, g, s, pickReq(pid, card))
	}
	return s, choices
}

// --- setup -------------------------------------------------------------

// Three players, two cards each: the exact shape the task asks for.
func TestSetupThreePlayersTwoCardsEach(t *testing.T) {
	g, s := newMatch(t, 3, SetupData{CardsPerPlayer: 2, Seed: 42})
	st := stateOf(s)

	if len(s.Ctx.ActivePlayers) != 3 {
		t.Fatalf("expected 3 active players at start, got %d", len(s.Ctx.ActivePlayers))
	}
	if st.Round != 1 || st.RoundsTotal != 2 || st.Direction != DirectionLeft {
		t.Fatalf("unexpected round/direction: round=%d total=%d dir=%s", st.Round, st.RoundsTotal, st.Direction)
	}
	total := 0
	for _, pid := range s.Ctx.PlayOrder {
		members := packMembers(st, pid)
		if len(members) != 2 {
			t.Fatalf("%s starts with %d cards, want 2", pid, len(members))
		}
		total += len(members)
	}
	if total != 6 {
		t.Fatalf("dealt %d cards total, want 6", total)
	}
	assertNoCardLost(t, st)
	_ = g
}

// --- required scenario: one full round, 3 players × 2 cards -----------

// TestThreePlayerRoundAtomicCommitAndRotation checks the whole round
// contract: nothing moves before all picks are in, the final pick
// atomically gives each player exactly one card and rotates the
// depleted packs one seat in the pass direction.
func TestThreePlayerRoundAtomicCommitAndRotation(t *testing.T) {
	g, s := newMatch(t, 3, SetupData{CardsPerPlayer: 2, Seed: 7})

	// Snapshot every pack before submission.
	before := map[string][]ccg.EntityID{}
	st0 := stateOf(s)
	for _, pid := range s.Ctx.PlayOrder {
		before[pid] = packMembers(st0, pid)
	}

	// First two players pick: their packs and every other zone must be
	// unchanged — the picks are buffered, not committed.
	s = mustApply(t, g, s, pickReq("0", before["0"][0]))
	mid := stateOf(s)
	if _, ok := mid.Pending["0"]; !ok || len(mid.Pending) != 1 {
		t.Fatalf("pending buffer = %v, want only player 0's pick", mid.Pending)
	}
	for _, pid := range s.Ctx.PlayOrder {
		if got := packMembers(mid, pid); fmt.Sprint(got) != fmt.Sprint(before[pid]) {
			t.Fatalf("pack %s changed before commit: got %v want %v", pid, got, before[pid])
		}
		if n := len(pickedMembers(mid, pid)); n != 0 {
			t.Fatalf("picked zone for %s populated early with %d cards", pid, n)
		}
	}
	if len(mid.Picks) != 0 {
		t.Fatalf("Picks recorded before the round committed: %v", mid.Picks)
	}

	s = mustApply(t, g, s, pickReq("1", before["1"][0]))
	for _, pid := range s.Ctx.PlayOrder {
		if got := packMembers(stateOf(s), pid); fmt.Sprint(got) != fmt.Sprint(before[pid]) {
			t.Fatalf("pack %s changed after second pick: got %v want %v", pid, got, before[pid])
		}
	}

	// Final pick → reveal drains in the same Apply: commit + rotation.
	s = mustApply(t, g, s, pickReq("2", before["2"][0]))
	after := stateOf(s)

	if len(after.Pending) != 0 {
		t.Fatalf("pending buffer not cleared: %v", after.Pending)
	}
	if len(after.Picks) != 1 {
		t.Fatalf("expected one committed round, got %d", len(after.Picks))
	}
	// Each player now owns exactly one picked card — the one they chose.
	for _, pid := range s.Ctx.PlayOrder {
		got := pickedMembers(after, pid)
		if len(got) != 1 {
			t.Fatalf("%s picked %d cards, want 1", pid, len(got))
		}
		if got[0] != before[pid][0] {
			t.Fatalf("%s picked %d, want chosen card %d", pid, got[0], before[pid][0])
		}
	}
	// Each remaining pack holds exactly one card.
	for _, pid := range s.Ctx.PlayOrder {
		if n := len(packMembers(after, pid)); n != 1 {
			t.Fatalf("pack for %s holds %d cards after commit, want 1", pid, n)
		}
	}
	// Leftward rotation: destination i receives the remainder of the
	// pack previously at i+1 (each source pack's one leftover card).
	for i, pid := range s.Ctx.PlayOrder {
		srcSeat := s.Ctx.PlayOrder[(i+1)%3]
		want := before[srcSeat][1]
		got := packMembers(after, pid)
		if len(got) != 1 || got[0] != want {
			t.Fatalf("pack at %s = %v, want leftover card %d from %s", pid, got, want, srcSeat)
		}
	}
	assertNoCardLost(t, after)
	if after.Round != 2 {
		t.Fatalf("round counter = %d, want 2", after.Round)
	}
	// Next round re-armed.
	if len(s.Ctx.ActivePlayers) != 3 {
		t.Fatalf("expected 3 active players for round 2, got %d", len(s.Ctx.ActivePlayers))
	}
}

// A full two-round draft exhausts every pack and ends the match with
// each player holding two cards.
func TestFullDraftEndsMatch(t *testing.T) {
	g, s := newMatch(t, 3, SetupData{CardsPerPlayer: 2, Seed: 7})
	s, _ = playRound(t, g, s, "0", "1", "2")
	s, _ = playRound(t, g, s, "0", "1", "2")

	st := stateOf(s)
	if s.Ctx.Gameover == nil {
		t.Fatal("match should be over after both rounds")
	}
	if !draftComplete(st, s.Ctx.PlayOrder) {
		t.Fatal("packs not exhausted")
	}
	for _, pid := range s.Ctx.PlayOrder {
		if n := len(pickedMembers(st, pid)); n != 2 {
			t.Fatalf("%s ended with %d picked cards, want 2", pid, n)
		}
	}
	assertNoCardLost(t, st)
	if s.Ctx.ActivePlayers != nil {
		t.Fatalf("active set should be cleared at game over, got %v", s.Ctx.ActivePlayers)
	}
}

// --- hidden information ------------------------------------------------

// A non-owner sees neither another seat's uncommitted pick nor the
// face-down cards in a pack they aren't drafting from.
func TestPlayerViewHidesPicksAndFaceDownCards(t *testing.T) {
	g, s := newMatch(t, 3, SetupData{CardsPerPlayer: 2, Seed: 11})
	st := stateOf(s)
	myCard := packMembers(st, "0")[0]
	s = mustApply(t, g, s, pickReq("0", myCard))

	// Player 1's view: no pending picks but their own (they have none).
	view1 := core.PlayerView(g, s, "1").G.(*State)
	if len(view1.Pending) != 0 {
		t.Fatalf("player 0's pick leaked to player 1: %v", view1.Pending)
	}
	// Player 1 can still see the cards in their OWN pack (identity
	// preserved by the RevealTo grant through RedactForViewer).
	ownPack := packMembers(stateOf(s), "1")
	for _, id := range ownPack {
		e, ok := view1.Entities[id]
		if !ok {
			t.Fatalf("own pack card %d missing from view", id)
		}
		if e.DefID == "" && e.Attrs["label"] == nil {
			// Owner-view entities keep their attrs; a stub would have none.
			t.Fatalf("own pack card %d redacted as face-down: %+v", id, e)
		}
	}
	// Player 0's pack cards are stubs to player 1: present by ID/zone
	// but with identity attrs stripped.
	for _, id := range packMembers(stateOf(s), "0") {
		e, ok := view1.Entities[id]
		if !ok {
			t.Fatalf("face-down card %d missing entirely from view", id)
		}
		if e.Attrs["label"] != nil {
			t.Fatalf("face-down card %d leaked label to player 1: %+v", id, e)
		}
	}
	// Player 0 sees their own buffered pick.
	view0 := core.PlayerView(g, s, "0").G.(*State)
	if view0.Pending["0"] != myCard {
		t.Fatalf("player 0 should see own pending pick, got %v", view0.Pending)
	}
	// Spectator sees no pending picks and no card identities.
	viewS := core.PlayerView(g, s, "").G.(*State)
	if len(viewS.Pending) != 0 {
		t.Fatalf("spectator saw pending picks: %v", viewS.Pending)
	}
	for _, id := range allCardIDs(stateOf(s)) {
		if e := viewS.Entities[id]; e.Attrs["label"] != nil {
			t.Fatalf("spectator saw card identity for %d: %+v", id, e)
		}
	}
}

// Picked cards become OwnerOnly: the owner keeps seeing them, other
// seats get stubs.
func TestPickedCardsAreOwnerOnly(t *testing.T) {
	g, s := newMatch(t, 3, SetupData{CardsPerPlayer: 2, Seed: 11})
	s, choices := playRound(t, g, s, "0", "1", "2")

	view1 := core.PlayerView(g, s, "1").G.(*State)
	// Player 1's own picked card is fully visible.
	own := choices["1"]
	if e := view1.Entities[own]; e.Attrs["label"] == nil {
		t.Fatalf("own picked card %d redacted from owner view", own)
	}
	// Player 0's picked card is a stub to player 1.
	other := choices["0"]
	if e := view1.Entities[other]; e.Attrs["label"] != nil {
		t.Fatalf("opponent's picked card %d leaked identity: %+v", other, e)
	}
}

// The pick move's args are redacted from the move log seen by other
// seats, while the actor's own log keeps them.
func TestPickArgsRedactedForOthers(t *testing.T) {
	g, s := newMatch(t, 3, SetupData{CardsPerPlayer: 2, Seed: 11})
	card := packMembers(stateOf(s), "0")[0]
	s = mustApply(t, g, s, pickReq("0", card))

	findLog := func(view core.State) core.LogEntry {
		for _, e := range view.Log {
			if e.Move == "pick" && e.PlayerID == "0" {
				return e
			}
		}
		t.Fatal("no pick log entry found")
		return core.LogEntry{}
	}
	if entry := findLog(core.PlayerView(g, s, "1")); len(entry.Args) != 0 {
		t.Fatalf("pick args leaked to player 1: %v", entry.Args)
	}
	if entry := findLog(core.PlayerView(g, s, "0")); len(entry.Args) != 1 {
		t.Fatalf("actor's own pick args missing: %v", entry.Args)
	}
}

// --- move validation ---------------------------------------------------

// The engine rejects a second pick in the same round (one-move budget).
func TestRejectDoublePick(t *testing.T) {
	g, s := newMatch(t, 3, SetupData{CardsPerPlayer: 2, Seed: 3})
	cards := packMembers(stateOf(s), "0")
	s = mustApply(t, g, s, pickReq("0", cards[0]))
	if _, err := core.Apply(g, s, pickReq("0", cards[1])); !errors.Is(err, core.ErrInactivePlayer) {
		t.Fatalf("double pick err = %v, want ErrInactivePlayer", err)
	}
}

// A card outside the caller's pack is rejected, state untouched.
func TestRejectCardNotInPack(t *testing.T) {
	g, s := newMatch(t, 3, SetupData{CardsPerPlayer: 2, Seed: 3})
	foreign := packMembers(stateOf(s), "1")[0]
	_, err := core.Apply(g, s, pickReq("0", foreign))
	if !errors.Is(err, errNotInPack) {
		t.Fatalf("foreign-card pick err = %v, want errNotInPack", err)
	}
	// An unknown / zero card ID is rejected too.
	if _, err := core.Apply(g, s, pickReq("0", ccg.EntityID(9999))); !errors.Is(err, errNotInPack) {
		t.Fatalf("unknown-card pick err = %v, want errNotInPack", err)
	}
}

// A non-seated / inactive player cannot pick.
func TestRejectWrongPlayer(t *testing.T) {
	g, s := newMatch(t, 3, SetupData{CardsPerPlayer: 2, Seed: 3})
	card := packMembers(stateOf(s), "0")[0]
	_, err := core.Apply(g, s, core.MoveRequest{PlayerID: "9", Move: "pick", Args: []any{card}})
	if !errors.Is(err, core.ErrInactivePlayer) {
		t.Fatalf("unknown seat pick err = %v, want ErrInactivePlayer", err)
	}
}

// The server-only reveal move is registered with the ServerOnly flag
// so the match manager refuses client dispatches.
func TestRevealIsServerOnly(t *testing.T) {
	g := New()
	raw, ok := g.Moves["reveal"]
	if !ok {
		t.Fatal("reveal move not registered")
	}
	mv, ok := raw.(core.Move)
	if !ok {
		t.Fatalf("reveal registered as %T, want core.Move", raw)
	}
	if !mv.ServerOnly {
		t.Fatal("reveal must be ServerOnly")
	}
}

// --- reveal-time edge cases: deterministic, no card loss --------------

// A missing submission (seat never picked — reachable via direct state
// construction / restored mid-round state) is replaced by the
// deterministic first-card fallback and recorded.
func TestRevealMissingPickFallsBack(t *testing.T) {
	g, s := newMatch(t, 3, SetupData{CardsPerPlayer: 2, Seed: 5})
	st := stateOf(s)
	packs := map[string][]ccg.EntityID{}
	for _, pid := range s.Ctx.PlayOrder {
		packs[pid] = packMembers(st, pid)
	}
	// Only players 0 and 1 buffered a pick; player 2's is missing, then
	// reveal is invoked directly the way the queued cascade would.
	st.Pending["0"] = packs["0"][0]
	st.Pending["1"] = packs["1"][0]
	next, err := core.Apply(g, s, core.MoveRequest{PlayerID: "2", Move: "reveal"})
	if err != nil {
		t.Fatalf("direct reveal: %v", err)
	}
	after := stateOf(next)
	if len(after.AutoPick) != 1 || after.AutoPick[0].Player != "2" || after.AutoPick[0].Reason != autoMissing {
		t.Fatalf("auto-pick record = %v, want one missing record for 2", after.AutoPick)
	}
	if after.AutoPick[0].Card != packs["2"][0] {
		t.Fatalf("fallback picked %d, want first pack card %d", after.AutoPick[0].Card, packs["2"][0])
	}
	for _, pid := range s.Ctx.PlayOrder {
		if n := len(pickedMembers(after, pid)); n != 1 {
			t.Fatalf("%s has %d picked cards after fallback reveal, want 1", pid, n)
		}
	}
	assertNoCardLost(t, after)
}

// A submission naming a card not in the player's current pack (e.g. a
// stale client replaying an old choice after restore) is replaced by
// the fallback.
func TestRevealUnknownPickFallsBack(t *testing.T) {
	g, s := newMatch(t, 3, SetupData{CardsPerPlayer: 2, Seed: 5})
	st := stateOf(s)
	packs := map[string][]ccg.EntityID{}
	for _, pid := range s.Ctx.PlayOrder {
		packs[pid] = packMembers(st, pid)
	}
	st.Pending["0"] = packs["0"][0]
	st.Pending["1"] = packs["1"][0]
	// Player 2 names a card sitting in player 0's pack instead.
	st.Pending["2"] = packs["0"][1]
	next, err := core.Apply(g, s, core.MoveRequest{PlayerID: "2", Move: "reveal"})
	if err != nil {
		t.Fatalf("direct reveal: %v", err)
	}
	after := stateOf(next)
	if len(after.AutoPick) != 1 || after.AutoPick[0].Reason != autoUnknown || after.AutoPick[0].Player != "2" {
		t.Fatalf("auto-pick record = %v, want one unknown record for 2", after.AutoPick)
	}
	if after.AutoPick[0].Card != packs["2"][0] {
		t.Fatalf("fallback = %d, want %d", after.AutoPick[0].Card, packs["2"][0])
	}
	// Player 0 still gets their real pick; no card double-assigned.
	if got := pickedMembers(after, "0"); len(got) != 1 || got[0] != packs["0"][0] {
		t.Fatalf("player 0 pick corrupted: %v", got)
	}
	assertNoCardLost(t, after)
}

// Two submissions naming the same card ID resolve deterministically:
// the earlier seat (PlayOrder order) keeps the claim, the later seat
// falls back, and no card is picked twice or lost.
func TestRevealDuplicateCardIDFallsBack(t *testing.T) {
	g, s := newMatch(t, 3, SetupData{CardsPerPlayer: 2, Seed: 9})
	st := stateOf(s)
	packs := map[string][]ccg.EntityID{}
	for _, pid := range s.Ctx.PlayOrder {
		packs[pid] = packMembers(st, pid)
	}
	// Players 0 and 1 both name player 0's first card.
	st.Pending["0"] = packs["0"][0]
	st.Pending["1"] = packs["0"][0]
	st.Pending["2"] = packs["2"][0]
	next, err := core.Apply(g, s, core.MoveRequest{PlayerID: "2", Move: "reveal"})
	if err != nil {
		t.Fatalf("direct reveal: %v", err)
	}
	after := stateOf(next)
	if len(after.AutoPick) != 1 || after.AutoPick[0].Player != "1" || after.AutoPick[0].Reason != autoDuplicate {
		t.Fatalf("auto-pick record = %v, want one duplicate record for 1", after.AutoPick)
	}
	if after.AutoPick[0].Card != packs["1"][0] {
		t.Fatalf("fallback = %d, want player 1's first card %d", after.AutoPick[0].Card, packs["1"][0])
	}
	if got := pickedMembers(after, "0"); got[0] != packs["0"][0] {
		t.Fatalf("player 0 lost their claim: %v", got)
	}
	assertNoCardLost(t, after)
}

// Pack exhaustion: a seat whose pack is already empty when reveal runs
// is skipped cleanly — no invented card, nothing lost.
func TestRevealEmptyPackSkipsSeat(t *testing.T) {
	g, s := newMatch(t, 3, SetupData{CardsPerPlayer: 2, Seed: 5})
	st := stateOf(s)
	packs := map[string][]ccg.EntityID{}
	for _, pid := range s.Ctx.PlayOrder {
		packs[pid] = packMembers(st, pid)
	}
	// Empty player 2's pack by moving both cards into their picked zone
	// the way an earlier abnormal resolution might have.
	for _, id := range packs["2"] {
		if err := st.MoveTo(id, pickedZone("2")); err != nil {
			t.Fatalf("seed empty pack: %v", err)
		}
	}
	st.Pending["0"] = packs["0"][0]
	st.Pending["1"] = packs["1"][0]
	// No pending entry for 2 at all.
	next, err := core.Apply(g, s, core.MoveRequest{PlayerID: "2", Move: "reveal"})
	if err != nil {
		t.Fatalf("reveal with empty pack: %v", err)
	}
	after := stateOf(next)
	if n := len(pickedMembers(after, "0")); n != 1 {
		t.Fatalf("player 0 picked %d cards, want 1", n)
	}
	if n := len(pickedMembers(after, "2")); n != 2 {
		t.Fatalf("player 2 should keep their 2 pre-existing cards, got %d", n)
	}
	assertNoCardLost(t, after)
}

// --- direction switching -----------------------------------------------

func TestDirectionSwitching(t *testing.T) {
	g, s := newMatch(t, 3, SetupData{
		CardsPerPlayer:  3,
		Seed:            13,
		SwitchDirection: true,
	})
	if dir := stateOf(s).Direction; dir != DirectionLeft {
		t.Fatalf("initial direction = %s, want left", dir)
	}
	s, _ = playRound(t, g, s, "0", "1", "2")
	if dir := stateOf(s).Direction; dir != DirectionRight {
		t.Fatalf("direction after round 1 = %s, want right", dir)
	}

	// Round 2 packs: after the leftward rotation, seat i holds the
	// remainder of original seat i+1's pack. Record pre-round-2 packs,
	// then verify round 2 rotates RIGHT: destination i receives from
	// i-1.
	before := map[string][]ccg.EntityID{}
	for _, pid := range s.Ctx.PlayOrder {
		before[pid] = packMembers(stateOf(s), pid)
	}
	s, _ = playRound(t, g, s, "0", "1", "2")
	after := stateOf(s)
	for i, pid := range s.Ctx.PlayOrder {
		srcSeat := s.Ctx.PlayOrder[(i-1+3)%3]
		want := before[srcSeat][1]
		got := packMembers(after, pid)
		if len(got) != 1 || got[0] != want {
			t.Fatalf("rightward rotation at %s = %v, want leftover %d from %s", pid, got, want, srcSeat)
		}
	}
	if dir := after.Direction; dir != DirectionLeft {
		t.Fatalf("direction after round 2 = %s, want left", dir)
	}
	assertNoCardLost(t, after)
}

// Explicit right-first setup rotates right from round 1.
func TestFirstDirectionRight(t *testing.T) {
	g, s := newMatch(t, 3, SetupData{
		CardsPerPlayer: 2,
		Seed:           17,
		FirstDirection: DirectionRight,
	})
	before := map[string][]ccg.EntityID{}
	for _, pid := range s.Ctx.PlayOrder {
		before[pid] = packMembers(stateOf(s), pid)
	}
	s, _ = playRound(t, g, s, "2", "0", "1") // submission order must not affect rotation
	after := stateOf(s)
	for i, pid := range s.Ctx.PlayOrder {
		srcSeat := s.Ctx.PlayOrder[(i-1+3)%3]
		want := before[srcSeat][1]
		got := packMembers(after, pid)
		if len(got) != 1 || got[0] != want {
			t.Fatalf("right rotation at %s = %v, want %d from %s", pid, got, want, srcSeat)
		}
	}
}

// --- determinism, replay, persistence ----------------------------------

// Same seed + same move sequence produces byte-identical serialized
// state — including after reveal's rotation and visibility changes.
func TestFixedSeedAndMovesAreReplayable(t *testing.T) {
	script := func() []byte {
		g, s := newMatch(nil, 3, SetupData{CardsPerPlayer: 2, Seed: 77})
		s, _ = playRound(nil, g, s, "2", "0", "1")
		s, _ = playRound(nil, g, s, "1", "2", "0")
		raw, err := json.Marshal(s.G)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		return raw
	}
	a, b := script(), script()
	if string(a) != string(b) {
		t.Fatalf("identical seed+script serialized differently")
	}
}

// Replaying the recorded move log through core.ReplaySeeded reaches
// the same state as the live run.
func TestCoreReplayReproducesState(t *testing.T) {
	g, s := newMatch(t, 3, SetupData{CardsPerPlayer: 2, Seed: 77})
	s, _ = playRound(t, g, s, "2", "0", "1")
	s, _ = playRound(t, g, s, "1", "2", "0")

	replayed, err := core.ReplaySeeded(g, s.Log, 3, SetupData{CardsPerPlayer: 2, Seed: 77}, 77)
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	want, _ := json.Marshal(s.G)
	got, _ := json.Marshal(replayed.G)
	if string(want) != string(got) {
		t.Fatalf("replay state mismatch\nwant: %s\ngot:  %s", want, got)
	}
	if replayed.Ctx.Gameover == nil {
		t.Fatal("replayed match should be over")
	}
}

// A mid-round state survives a JSON round-trip through DecodeG (the
// path a Postgres/SQLite restore takes) and the draft then completes
// identically.
func TestRestoreMidRound(t *testing.T) {
	g, s := newMatch(t, 3, SetupData{CardsPerPlayer: 2, Seed: 77})
	// Two picks in, one outstanding.
	st := stateOf(s)
	c0 := packMembers(st, "0")[0]
	c1 := packMembers(st, "1")[0]
	s = mustApply(t, g, s, pickReq("0", c0))
	s = mustApply(t, g, s, pickReq("1", c1))

	raw, err := json.Marshal(s.G)
	if err != nil {
		t.Fatalf("marshal mid-round: %v", err)
	}
	restoredG, err := g.DecodeG(raw)
	if err != nil {
		t.Fatalf("DecodeG: %v", err)
	}
	rs := restoredG.(*State)
	if rs.Pending["0"] != c0 || rs.Pending["1"] != c1 {
		t.Fatalf("restored pending picks lost: %v", rs.Pending)
	}
	s.G = rs

	// Finish the round on the restored state and verify normal commit.
	c2 := packMembers(rs, "2")[0]
	s = mustApply(t, g, s, pickReq("2", c2))
	after := stateOf(s)
	if len(after.Pending) != 0 || len(after.Picks) != 1 {
		t.Fatalf("commit after restore failed: pending=%v picks=%d", after.Pending, len(after.Picks))
	}
	assertNoCardLost(t, after)
}

// Enumerate lists exactly the active player's pack cards and nothing
// once they've picked.
func TestEnumerateListsPackCards(t *testing.T) {
	g, s := newMatch(t, 3, SetupData{CardsPerPlayer: 2, Seed: 3})
	actions := g.Enumerate(s.G, s.Ctx, "0")
	if len(actions) != 2 {
		t.Fatalf("enumerate returned %d actions, want 2", len(actions))
	}
	for _, a := range actions {
		if a.Move != "pick" || len(a.Args) != 1 {
			t.Fatalf("bad action shape: %+v", a)
		}
	}
	// Inactive seat gets nothing.
	if acts := g.Enumerate(s.G, s.Ctx, "9"); acts != nil {
		t.Fatalf("enumerate for inactive seat = %v, want nil", acts)
	}
	// After picking, the seat is removed from the active set.
	card := packMembers(stateOf(s), "0")[0]
	s = mustApply(t, g, s, pickReq("0", card))
	if acts := g.Enumerate(s.G, s.Ctx, "0"); len(acts) != 0 {
		t.Fatalf("enumerate after pick = %v, want empty", acts)
	}
}
