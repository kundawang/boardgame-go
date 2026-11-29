package ccg_test

// End-to-end checks for the selective opening mulligan: the exact
// "5-card hand, return 2" scenario from the feature request, plus a
// replay through the real reducer so the "single replayable state
// transition" property is exercised rather than assumed.

import (
	"testing"

	"github.com/tjcran/boardgame-go/core"
	"github.com/tjcran/boardgame-go/modules/ccg"
	"github.com/tjcran/boardgame-go/plugins/random"
)

// mulliganGame is a minimal engine game whose only opening move is a
// selective mulligan. G embeds *ccg.State; the deck and hands are dealt
// deterministically in Setup so a given seed always produces the same
// fixture.
type mulliganGame struct {
	*ccg.State
}

// newMulliganEngineGame builds the test game: each seat gets a 5-card
// hand (IDs 1..5 / 11..15) and a 5-card deck (6..10 / 16..20). Card
// attrs carry a stable "slot" the test uses to detect leaks.
func newMulliganEngineGame() *core.Game {
	return &core.Game{
		Name:       "ccg-selective-mulligan-e2e",
		MinPlayers: 2,
		MaxPlayers: 2,
		Plugins:    []core.Plugin{random.New("mulligan-e2e")},
		Setup: func(_ core.Ctx, _ any) core.G {
			s := ccg.NewState()
			s.NewZone("hand:0", false)
			s.NewZone("hand:1", false)
			s.NewZone("deck:0", true)
			s.NewZone("deck:1", true)
			for seat := 0; seat < 2; seat++ {
				pid := string(rune('0' + seat))
				for i := 0; i < 5; i++ {
					id := s.NewEntity("card", pid, map[string]any{"slot": "hand", "seat": seat, "index": i})
					s.SetVisibility(id, ccg.OwnerOnly)
					_ = s.Add(ccg.ZoneName("hand:"+pid), id)
				}
				for i := 0; i < 5; i++ {
					id := s.NewEntity("card", pid, map[string]any{"slot": "deck", "seat": seat, "index": i})
					s.SetVisibility(id, ccg.Hidden)
					_ = s.Add(ccg.ZoneName("deck:"+pid), id)
				}
			}
			if err := s.ConfigureMulligan(ccg.DefaultMulliganConfig()); err != nil {
				panic(err)
			}
			if err := s.BeginMulligans([]string{"0", "1"}); err != nil {
				panic(err)
			}
			return &mulliganGame{State: s}
		},
		Moves: map[string]any{
			// Opening decisions happen before anyone's turn, so both
			// moves are AnyPlayer: the engine's turn gate must not stop
			// seat 1 from mulliganing while it is "seat 0's turn".
			//
			// selectiveMulligan takes args[0] = []ccg.EntityID to return.
			"selectiveMulligan": core.Move{AnyPlayer: true, Move: func(mc *core.MoveContext, args ...any) (core.G, error) {
				g := mc.G.(*mulliganGame)
				var returned []ccg.EntityID
				if len(args) > 0 {
					returned, _ = args[0].([]ccg.EntityID)
				}
				_, err := g.SelectiveMulligan(
					mc.PlayerID,
					ccg.ZoneName("hand:"+mc.PlayerID),
					ccg.ZoneName("deck:"+mc.PlayerID),
					returned,
					mc.Random,
				)
				if err != nil {
					return g, err
				}
				return g, nil
			}},
			"finishMulligan": core.Move{AnyPlayer: true, Move: func(mc *core.MoveContext, args ...any) (core.G, error) {
				g := mc.G.(*mulliganGame)
				return g, g.FinishMulligan(mc.PlayerID)
			}},
		},
	}
}

// applyMove drives one move through the real reducer.
func applyMove(t *testing.T, game *core.Game, state core.State, player, move string, args ...any) core.State {
	t.Helper()
	next, err := core.Apply(game, state, core.MoveRequest{PlayerID: player, Move: move, Args: args})
	if err != nil {
		t.Fatalf("apply %s by %s: %v", move, player, err)
	}
	return next
}

// TestSelectiveMulliganFiveCardReturnTwoE2E is the request's scenario
// end to end: a fixed deck and seed, 5 opening cards, 2 returned.
func TestSelectiveMulliganFiveCardReturnTwoE2E(t *testing.T) {
	game := newMulliganEngineGame()
	state := core.NewMatchSeeded(game, 2, nil, 1234)
	g := state.G.(*mulliganGame)

	const totalCards = 20
	// Record the full ID set from setup for conservation checks.
	var allIDs []ccg.EntityID
	for id := range g.Entities {
		allIDs = append(allIDs, id)
	}
	if len(allIDs) != totalCards {
		t.Fatalf("setup minted %d entities, want %d", len(allIDs), totalCards)
	}

	// Seat 0's first two hand cards.
	hand0 := append([]ccg.EntityID(nil), g.Zones["hand:0"].Members...)
	if len(hand0) != 5 {
		t.Fatalf("opening hand = %d, want 5", len(hand0))
	}
	returned := []ccg.EntityID{hand0[0], hand0[1]}

	state = applyMove(t, game, state, "0", "selectiveMulligan", returned)
	g = state.G.(*mulliganGame)

	// Draw count: cap = 5-1 = 4, kept = 3, so exactly 1 drawn.
	if got := g.Size("hand:0"); got != 4 {
		t.Fatalf("hand after mulligan = %d, want 4", got)
	}

	// Total conservation: hand + deck across both seats is still 20,
	// every entity survives exactly once.
	total := g.Size("hand:0") + g.Size("deck:0") + g.Size("hand:1") + g.Size("deck:1")
	if total != totalCards {
		t.Fatalf("zone total = %d, want %d", total, totalCards)
	}
	for _, id := range allIDs {
		if _, ok := g.Get(id); !ok {
			t.Fatalf("entity %d vanished", id)
		}
	}

	// Unselected opening cards are still in seat 0's hand.
	for _, id := range hand0[2:] {
		if !g.Contains("hand:0", id) {
			t.Fatalf("unselected card %d left the hand", id)
		}
	}

	// Scan the opponent's redacted view: no seat-0 card identity or
	// attrs may survive the mulligan.
	view1 := g.RedactForViewer("1")
	for _, id := range append(append([]ccg.EntityID(nil), hand0...), g.Zones["deck:0"].Members...) {
		e, ok := view1.Get(id)
		if !ok {
			continue
		}
		if e.Type != "" || e.Owner != "" || e.DefID != "" {
			t.Fatalf("opponent view leaked identity of card %d: %+v", id, e)
		}
		if slot := e.AttrStr("slot", ""); slot != "" {
			t.Fatalf("opponent view leaked attrs of card %d: slot=%q", id, slot)
		}
	}
	// The owner's view still carries the full card.
	view0 := g.RedactForViewer("0")
	if e, ok := view0.Get(hand0[2]); !ok || e.AttrStr("slot", "") != "hand" {
		t.Fatalf("owner view lost card %d: %+v", hand0[2], e)
	}
}

// TestSelectiveMulliganReplaysThroughReducer pins determinism: applying
// the same log from the same seed reproduces the exact state, including
// the tracker and the drawn card identities.
func TestSelectiveMulliganReplaysThroughReducer(t *testing.T) {
	game := newMulliganEngineGame()
	seed := uint64(777)
	state := core.NewMatchSeeded(game, 2, nil, seed)
	g := state.G.(*mulliganGame)

	hand0 := append([]ccg.EntityID(nil), g.Zones["hand:0"].Members...)
	state = applyMove(t, game, state, "0", "selectiveMulligan", []ccg.EntityID{hand0[0], hand0[2], hand0[4]})
	state = applyMove(t, game, state, "0", "finishMulligan")
	state = applyMove(t, game, state, "1", "selectiveMulligan", []ccg.EntityID{g.Zones["hand:1"].Members[1]})

	replayed, err := core.ReplaySeeded(game, state.Log, 2, nil, seed)
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	rg := replayed.G.(*mulliganGame)
	for _, zone := range []ccg.ZoneName{"hand:0", "deck:0", "hand:1", "deck:1"} {
		got := rg.Zones[zone].Members
		want := g.Zones[zone].Members
		if len(got) != len(want) {
			t.Fatalf("replay zone %q size %d, want %d", zone, len(got), len(want))
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("replay zone %q diverges at %d: %d vs %d", zone, i, got[i], want[i])
			}
		}
	}
	if rg.Mulligans == nil {
		t.Fatal("replay lost the mulligan tracker")
	}
	for _, pid := range []string{"0", "1"} {
		gotU, _ := rg.MulliganUsage(pid)
		wantU, _ := g.MulliganUsage(pid)
		if gotU != wantU {
			t.Fatalf("replay usage[%s] = %+v, want %+v", pid, gotU, wantU)
		}
	}
	if rg.CurrentMulliganPlayer() != g.CurrentMulliganPlayer() {
		t.Fatalf("replay current player = %q, want %q", rg.CurrentMulliganPlayer(), g.CurrentMulliganPlayer())
	}
}
