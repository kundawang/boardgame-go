package regions

import (
	"encoding/json"
	"testing"

	"github.com/tjcran/boardgame-go/modules/tabletop"
)

// chainedMap is the fixed map the supply tests share: three regions
// in a row on a 3×2 square board.
//
//	region A (base) | region B | region C
//	(0,0) (0,1)     | (1,0)    | (2,0) (2,1)
//	                | (1,1)    |
//
// The strip is one cell wide at the B column, so the only way from A
// to C is through B — the narrow-corridor shape a front line makes.
func chainedMap(t *testing.T) *Map {
	t.Helper()
	m, err := NewMap([]Region{
		{ID: "a", Cells: []tabletop.Pos{{X: 0, Y: 0}, {X: 0, Y: 1}}},
		{ID: "b", Cells: []tabletop.Pos{{X: 1, Y: 0}, {X: 1, Y: 1}}},
		{ID: "c", Cells: []tabletop.Pos{{X: 2, Y: 0}, {X: 2, Y: 1}}},
	})
	if err != nil {
		t.Fatalf("NewMap: %v", err)
	}
	return m
}

// testOwner is a mutable UnitID → playerID table for the supply tests;
// tests add owners by assigning into it after the fact.
type testOwner map[tabletop.UnitID]string

func (o testOwner) fn(u tabletop.UnitID) string { return o[u] }

// chainedWorld builds the shared corridor map, its 3×2 square board,
// and a state with the given units placed.
func chainedWorld(t *testing.T, units map[tabletop.UnitID]tabletop.Pos) (*Map, tabletop.Board, *tabletop.State) {
	t.Helper()
	m := chainedMap(t)
	board := tabletop.NewSquareBoard(3, 2)
	s := tabletop.NewState()
	for u, p := range units {
		s.Place(u, p)
	}
	return m, board, s
}

// TestSupplyMiddleRegionHeldByEnemy pins the headline case: with the
// middle region held by the opponent, the far region's units stop
// scoring; lift the occupation and the far score returns.
func TestSupplyMiddleRegionHeldByEnemy(t *testing.T) {
	m, board, s := chainedWorld(t, map[tabletop.UnitID]tabletop.Pos{
		1: {X: 0, Y: 0}, // alice in A
		2: {X: 2, Y: 0}, // alice in C
		3: {X: 1, Y: 0}, // bob in B
		4: {X: 1, Y: 1}, // bob in B
	})
	rule := ScoringRule{Kind: Plurality, PerPlace: []int{1}, TieBreak: Split}
	owner := testOwner(map[tabletop.UnitID]string{1: "alice", 2: "alice", 3: "bob", 4: "bob"})

	supply := &SupplyRule{Bases: map[string][]tabletop.Pos{
		"alice": {{X: 0, Y: 0}},
		"bob":   {{X: 1, Y: 0}},
	}}

	plain := m.ScoreAll(s, owner.fn, rule)
	if plain["alice"] != 2 {
		t.Fatalf("unconnected alice = %d, want 2 (A and C)", plain["alice"])
	}

	cut := m.ScoreAllConnected(board, s, owner.fn, supply, rule)
	if cut["alice"] != 1 {
		t.Fatalf("supplied alice = %d, want 1 (A only; B cut the path to C)", cut["alice"])
	}

	// bob's supply runs through B; his ownership of B is untouched.
	if cut["bob"] != 1 {
		t.Errorf("supplied bob = %d, want 1 (B)", cut["bob"])
	}

	// Remove the blockade: B is now alice's, and C scores again.
	s.Remove(3)
	s.Remove(4)
	s.Place(5, tabletop.Pos{X: 1, Y: 0})
	s.Place(6, tabletop.Pos{X: 1, Y: 1})
	owner[5], owner[6] = "alice", "alice"
	open := m.ScoreAllConnected(board, s, owner.fn, supply, rule)
	if open["alice"] != 3 {
		t.Fatalf("alice after the blockade lifts = %d, want 3 (A, B, C)", open["alice"])
	}
}

// TestSupplyEmptyMiddleRegionBreaksChain covers an unoccupied gap: the
// middle region has no units at all, but it is still not traversable
// because only continuous friendly control conducts supply. The far
// region therefore stops scoring even though nobody contests it.
func TestSupplyEmptyMiddleRegionBreaksChain(t *testing.T) {
	m := chainedMap(t)
	board := tabletop.NewSquareBoard(3, 2)
	rule := ScoringRule{Kind: Plurality, PerPlace: []int{1}, TieBreak: Split}
	s := tabletop.NewState()
	s.Place(1, tabletop.Pos{X: 0, Y: 0}) // alice in A
	s.Place(2, tabletop.Pos{X: 2, Y: 0}) // alice in C, across the empty B
	owner := testOwner(map[tabletop.UnitID]string{1: "alice", 2: "alice"})
	supply := &SupplyRule{Bases: map[string][]tabletop.Pos{"alice": {{X: 0, Y: 0}}}}

	if got := m.ScoreAll(s, owner.fn, rule); got["alice"] != 2 {
		t.Fatalf("unconnected alice = %d, want 2 (A and C)", got["alice"])
	}
	if got := m.ScoreAllConnected(board, s, owner.fn, supply, rule); got["alice"] != 1 {
		t.Fatalf("supplied alice = %d, want 1 (empty B breaks the chain)", got["alice"])
	}
	// Occupy the gap with alice: the far region is back in supply.
	s.Place(3, tabletop.Pos{X: 1, Y: 0})
	owner[3] = "alice"
	if got := m.ScoreAllConnected(board, s, owner.fn, supply, rule); got["alice"] != 3 {
		t.Fatalf("supplied alice with B filled = %d, want 3 (A, B, C)", got["alice"])
	}
}

// TestSupplyInfluenceCountsOnlyConnectedCells checks the influence
// level: a region currently cut off contributes nothing, while a
// reachable region still contributes its full count.
func TestSupplyInfluenceCountsOnlyConnectedCells(t *testing.T) {
	m := chainedMap(t)
	board := tabletop.NewSquareBoard(3, 2)
	s := tabletop.NewState()
	s.Place(1, tabletop.Pos{X: 0, Y: 0})
	s.Place(2, tabletop.Pos{X: 2, Y: 0})
	s.Place(3, tabletop.Pos{X: 2, Y: 1})
	s.Place(4, tabletop.Pos{X: 1, Y: 0}) // bob blocks B
	owner := testOwner(map[tabletop.UnitID]string{1: "alice", 2: "alice", 3: "alice", 4: "bob"})

	plain := m.Influence(s, owner.fn)
	if plain["c"]["alice"] != 2 {
		t.Fatalf("plain c/alice = %d, want 2", plain["c"]["alice"])
	}

	infl := (&SupplyRule{Bases: map[string][]tabletop.Pos{"alice": {{X: 0, Y: 0}}}}).
		Connected(board, s, m, owner.fn)
	if got := infl["a"]["alice"]; got != 1 {
		t.Errorf("supplied a/alice = %d, want 1", got)
	}
	if got := infl["c"]["alice"]; got != 0 {
		t.Errorf("supplied c/alice = %d, want 0 (cut off)", got)
	}
	if _, ok := infl["c"]["alice"]; ok {
		t.Errorf("supplied c/alice present with %d, want absent", infl["c"]["alice"])
	}
	// The outer map still names every region, like Influence.
	for _, id := range []RegionID{"a", "b", "c"} {
		if _, ok := infl[id]; !ok {
			t.Errorf("supplied influence missing region %q", id)
		}
	}
}

// TestSupplyBothSidesKeepReachableCells covers contested occupation:
// where each player controls some cells of the same region, each keeps
// exactly the influence they can supply. A tied cell is controlled by
// nobody and breaks the chain.
func TestSupplyBothSidesKeepReachableCells(t *testing.T) {
	m, _ := NewMap([]Region{
		{ID: "a", Cells: []tabletop.Pos{{X: 0, Y: 0}}},
		{ID: "b", Cells: []tabletop.Pos{{X: 1, Y: 0}, {X: 2, Y: 0}}},
	})
	board := tabletop.NewSquareBoard(3, 1)
	s := tabletop.NewState()
	s.Place(1, tabletop.Pos{X: 0, Y: 0}) // alice base/unit
	s.Place(2, tabletop.Pos{X: 1, Y: 0}) // alice, connected through (0,0)
	s.Place(3, tabletop.Pos{X: 2, Y: 0}) // bob, alone on (2,0)
	s.Place(4, tabletop.Pos{X: 2, Y: 0}) // ... plus a second bob unit
	s.Place(5, tabletop.Pos{X: 2, Y: 0}) // alice ties? no: bob 2 vs alice 1
	owner := testOwner(map[tabletop.UnitID]string{
		1: "alice", 2: "alice", 3: "bob", 4: "bob", 5: "alice",
	})
	// (2,0) is bob 2 : alice 1 — bob controls it. (1,0) is alice-only.
	supply := &SupplyRule{Bases: map[string][]tabletop.Pos{
		"alice": {{X: 0, Y: 0}},
		"bob":   {{X: 2, Y: 0}},
	}}
	infl := supply.Connected(board, s, m, owner.fn)
	if got := infl["b"]["alice"]; got != 1 {
		t.Errorf("supplied b/alice = %d, want 1 (only (1,0))", got)
	}
	if got := infl["b"]["bob"]; got != 2 {
		t.Errorf("supplied b/bob = %d, want 2 (both bob units on his base cell)", got)
	}
	if got := infl["a"]["bob"]; got != 0 {
		t.Errorf("supplied a/bob = %d, want 0", got)
	}

	// A tie turns (2,0) contested: bob's supply to it stops.
	s.Place(6, tabletop.Pos{X: 2, Y: 0})
	owner[6] = "alice" // bob 2 : alice 2 on (2,0)
	infl = supply.Connected(board, s, m, owner.fn)
	if got := infl["b"]["bob"]; got != 0 {
		t.Errorf("contested b/bob = %d, want 0 (tied cell conducts no supply)", got)
	}
	if got := infl["b"]["alice"]; got != 1 {
		t.Errorf("contested b/alice = %d, want 1 (only the unit on (1,0) is in supply)", got)
	}
}

// TestSupplyMultipleBases verifies reachability starts from every base
// a player owns, and that a base need not be occupied by a unit. alice
// holds both ends of a corridor with an enemy in the middle: only the
// union of her two bases keeps both ends in supply.
func TestSupplyMultipleBases(t *testing.T) {
	m, _ := NewMap([]Region{
		{ID: "row", Cells: []tabletop.Pos{
			{X: 0, Y: 0}, {X: 1, Y: 0}, {X: 2, Y: 0}, {X: 3, Y: 0}, {X: 4, Y: 0},
		}},
	})
	board := tabletop.NewSquareBoard(5, 1)
	s := tabletop.NewState()
	s.Place(1, tabletop.Pos{X: 1, Y: 0}) // alice, near her left base
	s.Place(2, tabletop.Pos{X: 2, Y: 0}) // bob, the cut
	s.Place(3, tabletop.Pos{X: 3, Y: 0}) // alice, near her right base
	owner := testOwner(map[tabletop.UnitID]string{1: "alice", 2: "bob", 3: "alice"})
	// Neither base holds a unit: bases are anchors, not garrisons.
	supply := &SupplyRule{Bases: map[string][]tabletop.Pos{
		"alice": {{X: 0, Y: 0}, {X: 4, Y: 0}},
	}}
	infl := supply.Connected(board, s, m, owner.fn)
	if got := infl["row"]["alice"]; got != 2 {
		t.Errorf("row/alice = %d, want 2 (both ends reach their own base)", got)
	}
	if got := infl["row"]["bob"]; got != 0 {
		t.Errorf("row/bob = %d, want 0 (no base for bob)", got)
	}

	// Drop the right-hand base: the right-hand unit loses its anchor.
	supply = &SupplyRule{Bases: map[string][]tabletop.Pos{"alice": {{X: 0, Y: 0}}}}
	infl = supply.Connected(board, s, m, owner.fn)
	if got := infl["row"]["alice"]; got != 1 {
		t.Errorf("single-base row/alice = %d, want 1 (only the left end)", got)
	}
}

// TestSupplyImpassableTerrain checks that an impassable cell breaks a
// path even when the player controls it, and that amending the terrain
// restores the route.
func TestSupplyImpassableTerrain(t *testing.T) {
	m := chainedMap(t)
	board := tabletop.NewSquareBoard(3, 2)
	s := tabletop.NewState()
	s.Place(1, tabletop.Pos{X: 0, Y: 0})
	s.Place(2, tabletop.Pos{X: 1, Y: 0})
	s.Place(3, tabletop.Pos{X: 2, Y: 0})
	owner := testOwner(map[tabletop.UnitID]string{1: "alice", 2: "alice", 3: "alice"})
	supply := &SupplyRule{
		Bases: map[string][]tabletop.Pos{"alice": {{X: 0, Y: 0}}},
		Passable: func(p tabletop.Pos) bool {
			return p != (tabletop.Pos{X: 1, Y: 0})
		},
	}
	infl := supply.Connected(board, s, m, owner.fn)
	if got := infl["c"]["alice"]; got != 0 {
		t.Fatalf("c/alice = %d, want 0 (mountain at (1,0))", got)
	}
	// (1,1) is still open, so the path can bend around the mountain.
	s.Place(4, tabletop.Pos{X: 1, Y: 1})
	owner[4] = "alice"
	infl = supply.Connected(board, s, m, owner.fn)
	if got := infl["c"]["alice"]; got != 1 {
		t.Fatalf("c/alice = %d, want 1 ((1,1) routes around the mountain)", got)
	}
	if got := infl["b"]["alice"]; got != 1 {
		t.Errorf("b/alice = %d, want 1 ((1,1) only)", got)
	}
}

// TestSupplyDisabledMatchesPlainScoring is the backward-compatibility
// guarantee: with no supply rule (nil, empty bases, or nil board) both
// Influence and the scoring output are byte-for-byte the old result.
func TestSupplyDisabledMatchesPlainScoring(t *testing.T) {
	m := chainedMap(t)
	board := tabletop.NewSquareBoard(3, 2)
	s := tabletop.NewState()
	s.Place(1, tabletop.Pos{X: 0, Y: 0})
	s.Place(2, tabletop.Pos{X: 2, Y: 1})
	s.Place(3, tabletop.Pos{X: 1, Y: 0})
	owner := testOwner(map[tabletop.UnitID]string{1: "alice", 2: "alice", 3: "bob"})
	rules := []ScoringRule{
		{Kind: Plurality, PerPlace: []int{3}, TieBreak: Split},
		{Kind: TopN, PerPlace: []int{5, 2}, TieBreak: NoAward},
		{Kind: Threshold, Threshold: 1, Payout: 4},
	}
	for _, rule := range rules {
		want := m.ScoreAll(s, owner.fn, rule)
		for name, got := range map[string]map[string]int{
			"nil rule":    m.ScoreAllConnected(board, s, owner.fn, nil, rule),
			"empty bases": m.ScoreAllConnected(board, s, owner.fn, &SupplyRule{}, rule),
			"nil board":   m.ScoreAllConnected(nil, s, owner.fn, &SupplyRule{Bases: map[string][]tabletop.Pos{"alice": {{X: 0, Y: 0}}}}, rule),
		} {
			if !equalIntMaps(want, got) {
				t.Errorf("%s: ScoreAllConnected = %v, ScoreAll = %v", name, got, want)
			}
		}
	}

	if got, want := m.Influence(s, owner.fn), (&SupplyRule{}).Connected(board, s, m, owner.fn); !equalInfluence(want, got) {
		t.Errorf("empty supply rule changed Influence: got %v, want %v", got, want)
	}
}

// TestSupplyHexBoard proves the rule is geometry-agnostic: the same
// corridor cut scores the same on a hex board.
func TestSupplyHexBoard(t *testing.T) {
	m, _ := NewMap([]Region{
		{ID: "home", Cells: []tabletop.Pos{{X: 0, Y: 0}}},
		{ID: "gate", Cells: []tabletop.Pos{{X: 1, Y: 0}}},
		{ID: "far", Cells: []tabletop.Pos{{X: 2, Y: 0}}},
	})
	// A 3×1 rectangular axial extent is a single-file hex corridor:
	// (0,0) neighbors only (1,0), and (1,0) neighbors (2,0).
	board := tabletop.NewHexBoard(3, 1)
	rule := ScoringRule{Kind: Plurality, PerPlace: []int{2}, TieBreak: Split}
	s := tabletop.NewState()
	s.Place(1, tabletop.Pos{X: 0, Y: 0})
	s.Place(2, tabletop.Pos{X: 2, Y: 0})
	s.Place(3, tabletop.Pos{X: 1, Y: 0}) // bob on the gate
	owner := testOwner(map[tabletop.UnitID]string{1: "alice", 2: "alice", 3: "bob"})
	supply := &SupplyRule{Bases: map[string][]tabletop.Pos{"alice": {{X: 0, Y: 0}}}}

	if got := m.ScoreAllConnected(board, s, owner.fn, supply, rule); got["alice"] != 2 {
		t.Fatalf("hex alice cut = %d, want 2 (home only)", got["alice"])
	}
	// An empty gate breaks the chain just like an enemy one; only
	// alice's own control reopens the corridor.
	s.Remove(3)
	if got := m.ScoreAllConnected(board, s, owner.fn, supply, rule); got["alice"] != 2 {
		t.Fatalf("hex alice empty gate = %d, want 2 (empty cells break supply)", got["alice"])
	}
	s.Place(5, tabletop.Pos{X: 1, Y: 0})
	owner[5] = "alice"
	if got := m.ScoreAllConnected(board, s, owner.fn, supply, rule); got["alice"] != 6 {
		t.Fatalf("hex alice open = %d, want 6 (home, gate, far)", got["alice"])
	}
}

// TestSupplySurvivesSaveRestore rehydrates both the Map and the
// tabletop.State through their JSON codecs and checks the supplied
// score is identical to the in-memory one.
func TestSupplySurvivesSaveRestore(t *testing.T) {
	m := chainedMap(t)
	board := tabletop.NewSquareBoard(3, 2)
	rule := ScoringRule{Kind: Plurality, PerPlace: []int{1}, TieBreak: Split}
	s := tabletop.NewState()
	s.Place(1, tabletop.Pos{X: 0, Y: 0})
	s.Place(2, tabletop.Pos{X: 2, Y: 1})
	s.Place(3, tabletop.Pos{X: 1, Y: 1}) // bob blocks the corridor
	owner := testOwner(map[tabletop.UnitID]string{1: "alice", 2: "alice", 3: "bob"})
	supply := &SupplyRule{Bases: map[string][]tabletop.Pos{"alice": {{X: 0, Y: 0}}}}
	want := m.ScoreAllConnected(board, s, owner.fn, supply, rule)

	mapJSON, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal map: %v", err)
	}
	var wire struct {
		Regions []Region `json:"regions"`
	}
	if err := json.Unmarshal(mapJSON, &wire); err != nil {
		t.Fatalf("unmarshal map: %v", err)
	}
	restoredMap, err := NewMap(wire.Regions)
	if err != nil {
		t.Fatalf("NewMap(restored): %v", err)
	}

	stateJSON, err := json.Marshal(s)
	if err != nil {
		t.Fatalf("marshal state: %v", err)
	}
	restoredState := tabletop.NewState()
	if err := json.Unmarshal(stateJSON, restoredState); err != nil {
		t.Fatalf("unmarshal state: %v", err)
	}

	got := restoredMap.ScoreAllConnected(board, restoredState, owner.fn, supply, rule)
	if !equalIntMaps(want, got) {
		t.Fatalf("restored score = %v, want %v", got, want)
	}

	// The rule persists too: its base table round-trips through the same
	// JSON map a game stores on G, while the Passable func is skipped.
	ruleJSON, err := json.Marshal(supply)
	if err != nil {
		t.Fatalf("marshal supply: %v", err)
	}
	var restoredSupply SupplyRule
	if err := json.Unmarshal(ruleJSON, &restoredSupply); err != nil {
		t.Fatalf("unmarshal supply: %v", err)
	}
	if got := restoredMap.ScoreAllConnected(board, restoredState, owner.fn, &restoredSupply, rule); !equalIntMaps(want, got) {
		t.Fatalf("restored rule score = %v, want %v", got, want)
	}
}

// TestSupplyDeterministic repeats a supplied score on a contested map
// and checks every run agrees, exercising the map-iteration paths in
// controlMap and the BFS.
func TestSupplyDeterministic(t *testing.T) {
	m := chainedMap(t)
	board := tabletop.NewSquareBoard(3, 2)
	rule := ScoringRule{Kind: TopN, PerPlace: []int{2, 1}, TieBreak: Split}
	s := tabletop.NewState()
	s.Place(1, tabletop.Pos{X: 0, Y: 0})
	s.Place(2, tabletop.Pos{X: 0, Y: 0})
	s.Place(3, tabletop.Pos{X: 1, Y: 0})
	s.Place(4, tabletop.Pos{X: 1, Y: 0})
	s.Place(5, tabletop.Pos{X: 2, Y: 0})
	s.Place(6, tabletop.Pos{X: 2, Y: 0})
	owner := testOwner(map[tabletop.UnitID]string{
		1: "alice", 2: "bob", 3: "alice", 4: "bob", 5: "alice", 6: "bob",
	})
	supply := &SupplyRule{Bases: map[string][]tabletop.Pos{
		"alice": {{X: 0, Y: 0}},
		"bob":   {{X: 2, Y: 0}},
	}}
	first := m.ScoreAllConnected(board, s, owner.fn, supply, rule)
	for i := 0; i < 50; i++ {
		if got := m.ScoreAllConnected(board, s, owner.fn, supply, rule); !equalIntMaps(first, got) {
			t.Fatalf("run %d = %v, want %v", i, got, first)
		}
	}
}

// TestSupplyOutOfBoundsBaseIgnored checks a garbage base cannot seed
// the search.
func TestSupplyOutOfBoundsBaseIgnored(t *testing.T) {
	m := chainedMap(t)
	board := tabletop.NewSquareBoard(3, 2)
	s := tabletop.NewState()
	s.Place(1, tabletop.Pos{X: 2, Y: 0})
	owner := testOwner(map[tabletop.UnitID]string{1: "alice"})
	supply := &SupplyRule{Bases: map[string][]tabletop.Pos{"alice": {{X: 99, Y: 99}}}}
	infl := supply.Connected(board, s, m, owner.fn)
	if got := infl["c"]["alice"]; got != 0 {
		t.Fatalf("c/alice = %d, want 0 (base is off the board)", got)
	}
}

func equalIntMaps(a, b map[string]int) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func equalInfluence(a, b map[RegionID]map[string]int) bool {
	if len(a) != len(b) {
		return false
	}
	for id, per := range a {
		other, ok := b[id]
		if !ok || !equalIntMaps(per, other) {
			return false
		}
	}
	return true
}
