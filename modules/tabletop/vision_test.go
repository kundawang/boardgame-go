package tabletop_test

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/tjcran/boardgame-go/modules/tabletop"
)

// wallBlocks is the blocker predicate for single-cell blockers: one
// terrain cell with the conventional LOS-blocking tag.
func wallBlocks(wall tabletop.Pos) func(tabletop.Pos) bool {
	return func(p tabletop.Pos) bool { return p == wall }
}

// wallColumn marks every cell in column x on a 3-row board as blocking
// — a full-height wall that splits a 5×3 map in two.
func wallColumn(x int) func(tabletop.Pos) bool {
	return func(p tabletop.Pos) bool { return p.X == x }
}

// TestVisionWallHidesCellsBehindIt is the task's 5×3 wall scenario: a
// full-height wall splits the map, so everything behind it is hidden
// from a unit on the near side, the wall's own column stays visible,
// and the whole near side is seen.
func TestVisionWallHidesCellsBehindIt(t *testing.T) {
	b := tabletop.NewSquareBoard(5, 3)
	at := tabletop.Pos{X: 0, Y: 1}
	blocks := wallColumn(2)

	v := tabletop.NewVision()
	v.Update(b, []tabletop.VisionSource{{Pos: at, Radius: 4}}, blocks)

	// Everything in columns 0 and 1 is visible; column 2 (the wall) is
	// visible as a target; everything in columns 3 and 4 is hidden.
	for _, near := range []tabletop.Pos{{X: 0, Y: 1}, {X: 1, Y: 0}, {X: 1, Y: 2}, {X: 2, Y: 1}} {
		if !v.IsVisible(near) {
			t.Errorf("near-side cell %v should be visible", near)
		}
	}
	for _, behind := range []tabletop.Pos{
		{X: 3, Y: 0}, {X: 3, Y: 1}, {X: 3, Y: 2},
		{X: 4, Y: 0}, {X: 4, Y: 1}, {X: 4, Y: 2},
	} {
		if v.IsVisible(behind) {
			t.Errorf("cell %v behind the full-height wall must not be visible from %v", behind, at)
		}
		if v.IsExplored(behind) {
			t.Errorf("cell %v behind the wall must not be explored yet", behind)
		}
	}
}

// TestVisionMoveBesideWallRevealsAndKeepsExplored walks the unit from
// the near side of the full-height wall to a cell on the far side:
// previously hidden cells become visible, old explored cells survive,
// and the accumulated set is the union.
func TestVisionMoveBesideWallRevealsAndKeepsExplored(t *testing.T) {
	b := tabletop.NewSquareBoard(5, 3)
	blocks := wallColumn(2)

	start := tabletop.Pos{X: 0, Y: 1}
	v := tabletop.NewVision()
	v.Update(b, []tabletop.VisionSource{{Pos: start, Radius: 4}}, blocks)

	hiddenBefore := tabletop.Pos{X: 4, Y: 1}
	if v.IsExplored(hiddenBefore) {
		t.Fatalf("cell %v must not be explored before the move", hiddenBefore)
	}
	nearCell := tabletop.Pos{X: 0, Y: 0}
	if !v.IsExplored(nearCell) {
		t.Fatalf("cell %v should be explored from the start", nearCell)
	}

	// Move to the far side of the wall — the unit can now see the cells
	// that were hidden behind it.
	v.Update(b, []tabletop.VisionSource{{Pos: tabletop.Pos{X: 3, Y: 1}, Radius: 4}}, blocks)

	farCells := []tabletop.Pos{{X: 3, Y: 0}, {X: 3, Y: 2}, {X: 4, Y: 0}, {X: 4, Y: 1}, {X: 4, Y: 2}}
	for _, p := range farCells {
		if !v.IsVisible(p) {
			t.Errorf("cell %v should be visible after moving past the wall", p)
		}
		if !v.IsExplored(p) {
			t.Errorf("cell %v should now be explored", p)
		}
	}
	if !v.IsExplored(nearCell) {
		t.Errorf("old explored cell %v must survive the move", nearCell)
	}
	if v.IsVisible(nearCell) {
		t.Errorf("cell %v is now behind the wall and should not stay visible", nearCell)
	}
}

// TestVisionExploredNeverShrinks checks the monotonic contract: turning
// a wall on after a cell was seen hides it but does not un-explore it.
func TestVisionExploredNeverShrinks(t *testing.T) {
	b := tabletop.NewSquareBoard(4, 1)
	cell := tabletop.Pos{X: 3, Y: 0}
	src := tabletop.Pos{X: 0, Y: 0}

	v := tabletop.NewVision()
	v.Update(b, []tabletop.VisionSource{{Pos: src, Radius: 5}}, nil)
	if !v.IsVisible(cell) {
		t.Fatalf("cell %v should be visible with no blockers", cell)
	}

	// A wall appears between source and cell (blocking changes).
	v.Update(b, []tabletop.VisionSource{{Pos: src, Radius: 5}}, wallBlocks(tabletop.Pos{X: 2, Y: 0}))
	if v.IsVisible(cell) {
		t.Fatalf("cell %v should be hidden once the wall appears", cell)
	}
	if !v.IsExplored(cell) {
		t.Fatalf("cell %v was seen before and must stay explored", cell)
	}

	// Remove the wall; it is visible again.
	v.Update(b, []tabletop.VisionSource{{Pos: src, Radius: 5}}, nil)
	if !v.IsVisible(cell) {
		t.Fatalf("cell %v should be visible again after the wall is removed", cell)
	}
}

// TestVisionMergesMultipleFriendlySources verifies that a player's view
// is the union of every source's sightline: neither source sees the
// middle of the board, but together they see both flanks.
func TestVisionMergesMultipleFriendlySources(t *testing.T) {
	b := tabletop.NewSquareBoard(7, 1)
	sources := []tabletop.VisionSource{
		{Pos: tabletop.Pos{X: 0, Y: 0}, Radius: 2},
		{Pos: tabletop.Pos{X: 6, Y: 0}, Radius: 2},
	}

	v := tabletop.NewVision()
	v.Update(b, sources, nil)

	want := []tabletop.Pos{
		{X: 0, Y: 0}, {X: 1, Y: 0}, {X: 2, Y: 0},
		{X: 4, Y: 0}, {X: 5, Y: 0}, {X: 6, Y: 0},
	}
	if !reflect.DeepEqual(v.VisibleCells(), want) {
		t.Fatalf("merged view = %v, want %v", v.VisibleCells(), want)
	}
	// The middle cell is out of range for both sources.
	if v.IsVisible(tabletop.Pos{X: 3, Y: 0}) {
		t.Fatalf("cell (3,0) is beyond both radii and must not be visible")
	}
}

// TestVisionMergedSourceSeesPastAnothersWall confirms a second friendly
// source is not blocked by the wall that blocks the first.
func TestVisionMergedSourceSeesPastAnothersWall(t *testing.T) {
	b := tabletop.NewSquareBoard(7, 1)
	wall := tabletop.Pos{X: 3, Y: 0}
	blocks := wallBlocks(wall)
	sources := []tabletop.VisionSource{
		{Pos: tabletop.Pos{X: 0, Y: 0}, Radius: 3},
		{Pos: tabletop.Pos{X: 6, Y: 0}, Radius: 3},
	}

	v := tabletop.NewVision()
	v.Update(b, sources, blocks)

	// (2,0) is on the source-0 side of the wall; (4,0) on the source-6
	// side. Each is hidden from the far source by the wall but visible
	// to its own — the union keeps both.
	for _, p := range []tabletop.Pos{{X: 2, Y: 0}, {X: 4, Y: 0}} {
		if !v.IsVisible(p) {
			t.Errorf("cell %v should be visible to the near source", p)
		}
	}
	if !v.IsVisible(wall) {
		t.Fatalf("the blocking wall cell is visible to both sources")
	}
	// Nothing in this 1-row board is hidden from both sources.
}

// TestVisionBlockedFromAllSourcesIsHidden checks that a cell behind a
// wall relative to every source is hidden even when there are several
// sources on the same side.
func TestVisionBlockedFromAllSourcesIsHidden(t *testing.T) {
	b := tabletop.NewSquareBoard(7, 1)
	blocks := wallBlocks(tabletop.Pos{X: 3, Y: 0})
	sources := []tabletop.VisionSource{
		{Pos: tabletop.Pos{X: 0, Y: 0}, Radius: 6},
		{Pos: tabletop.Pos{X: 1, Y: 0}, Radius: 6},
	}
	v := tabletop.NewVision()
	v.Update(b, sources, blocks)
	for _, p := range []tabletop.Pos{{X: 4, Y: 0}, {X: 5, Y: 0}, {X: 6, Y: 0}} {
		if v.IsVisible(p) {
			t.Errorf("cell %v is behind the wall from every source and must be hidden", p)
		}
	}
}

// TestVisionRespectsBoardBounds confirms a radius larger than the board
// never emits out-of-bounds cells.
func TestVisionRespectsBoardBounds(t *testing.T) {
	b := tabletop.NewSquareBoard(3, 3)
	v := tabletop.NewVision()
	v.Update(b, []tabletop.VisionSource{{Pos: tabletop.Pos{X: 1, Y: 1}, Radius: 99}}, nil)

	if len(v.VisibleCells()) != 9 {
		t.Fatalf("visible cells = %v, want all 9 in-bounds cells", v.VisibleCells())
	}
	for _, p := range v.VisibleCells() {
		if !b.InBounds(p) {
			t.Errorf("visible cell %v is out of bounds", p)
		}
	}
}

// TestVisionSourceOutOfBoundsIsIgnored ensures a misplaced unit is not a
// vision source.
func TestVisionSourceOutOfBoundsIsIgnored(t *testing.T) {
	b := tabletop.NewSquareBoard(3, 3)
	v := tabletop.NewVision()
	v.Update(b, []tabletop.VisionSource{{Pos: tabletop.Pos{X: -1, Y: 0}, Radius: 5}}, nil)
	if len(v.VisibleCells()) != 0 {
		t.Fatalf("out-of-bounds source should contribute nothing, got %v", v.VisibleCells())
	}
}

// TestVisionHexLineOfSight confirms the same blocking semantics hold on
// the hex board.
func TestVisionHexLineOfSight(t *testing.T) {
	b := tabletop.NewHexBoard(5, 3)
	blocks := wallBlocks(tabletop.Pos{X: 1, Y: 0})
	src := tabletop.Pos{X: 0, Y: 0}

	v := tabletop.NewVision()
	v.Update(b, []tabletop.VisionSource{{Pos: src, Radius: 4}}, blocks)

	if !v.IsVisible(tabletop.Pos{X: 1, Y: 0}) {
		t.Fatalf("hex blocker cell should be visible")
	}
	if v.IsVisible(tabletop.Pos{X: 2, Y: 0}) {
		t.Fatalf("hex cell behind the blocker must be hidden")
	}
	// No blocker: the same cell is visible.
	v2 := tabletop.NewVision()
	v2.Update(b, []tabletop.VisionSource{{Pos: src, Radius: 4}}, nil)
	if !v2.IsVisible(tabletop.Pos{X: 2, Y: 0}) {
		t.Fatalf("hex cell should be visible with no blocker")
	}
}

// TestVisionJSONRoundTripStable ensures save/restore preserves Visible
// and Explored, and that re-encoding is byte-identical.
func TestVisionJSONRoundTripStable(t *testing.T) {
	b := tabletop.NewSquareBoard(5, 3)
	blocks := wallBlocks(tabletop.Pos{X: 2, Y: 1})
	v := tabletop.NewVision()
	v.Update(b, []tabletop.VisionSource{{Pos: tabletop.Pos{X: 0, Y: 1}, Radius: 4}}, blocks)
	v.Update(b, []tabletop.VisionSource{{Pos: tabletop.Pos{X: 3, Y: 1}, Radius: 4}}, blocks)

	raw1, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	raw2, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal 2: %v", err)
	}
	if !bytes.Equal(raw1, raw2) {
		t.Fatalf("Vision JSON is non-deterministic:\n  %s\n  %s", raw1, raw2)
	}

	got := tabletop.NewVision()
	if err := json.Unmarshal(raw1, got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !reflect.DeepEqual(v.VisibleCells(), got.VisibleCells()) {
		t.Fatalf("Visible after round-trip = %v, want %v", got.VisibleCells(), v.VisibleCells())
	}
	if !reflect.DeepEqual(v.ExploredCells(), got.ExploredCells()) {
		t.Fatalf("Explored after round-trip = %v, want %v", got.ExploredCells(), v.ExploredCells())
	}

	// A zero-value Vision must marshall and restore as empty, not error.
	var zero tabletop.Vision
	rawZero, err := json.Marshal(zero)
	if err != nil {
		t.Fatalf("marshal zero Vision: %v", err)
	}
	var back tabletop.Vision
	if err := json.Unmarshal(rawZero, &back); err != nil {
		t.Fatalf("unmarshal zero Vision: %v", err)
	}
	if len(back.VisibleCells()) != 0 || len(back.ExploredCells()) != 0 {
		t.Fatalf("zero Vision round-trip = %v / %v, want empty", back.VisibleCells(), back.ExploredCells())
	}
}

// TestVisionRepeatedUpdateIsStable runs Update repeatedly and confirms
// the cell sets do not drift.
func TestVisionRepeatedUpdateIsStable(t *testing.T) {
	b := tabletop.NewHexBoard(6, 5)
	blocks := wallBlocks(tabletop.Pos{X: 3, Y: 2})
	sources := []tabletop.VisionSource{
		{Pos: tabletop.Pos{X: 1, Y: 1}, Radius: 3},
		{Pos: tabletop.Pos{X: 4, Y: 3}, Radius: 2},
	}
	v := tabletop.NewVision()
	v.Update(b, sources, blocks)
	wantVisible := v.VisibleCells()
	wantExplored := v.ExploredCells()
	for i := 0; i < 50; i++ {
		v.Update(b, sources, blocks)
		if !reflect.DeepEqual(v.VisibleCells(), wantVisible) ||
			!reflect.DeepEqual(v.ExploredCells(), wantExplored) {
			t.Fatalf("iteration %d drifted:\n visible %v\n want    %v\n explored %v\n want     %v",
				i, v.VisibleCells(), wantVisible, v.ExploredCells(), wantExplored)
		}
	}
	// Results are sorted by (X, Y) for replay stability.
	for i := 1; i < len(wantVisible); i++ {
		a, c := wantVisible[i-1], wantVisible[i]
		if a.X > c.X || (a.X == c.X && a.Y >= c.Y) {
			t.Fatalf("visible cells not sorted at %d: %v then %v", i, a, c)
		}
	}
}

// TestVisionRedactHidesInvisibleEnemies checks the anti-leak rule: an
// enemy behind a wall is dropped from the redacted state, an enemy in
// plain sight is kept, and friendly units are always kept.
func TestVisionRedactHidesInvisibleEnemies(t *testing.T) {
	b := tabletop.NewSquareBoard(5, 3)
	wall := tabletop.Pos{X: 2, Y: 1}
	blocks := wallBlocks(wall)

	space := tabletop.NewState()
	friend := tabletop.UnitID(1)
	hiddenEnemy := tabletop.UnitID(2)
	seenEnemy := tabletop.UnitID(3)
	space.Place(friend, tabletop.Pos{X: 0, Y: 1})
	space.Place(hiddenEnemy, tabletop.Pos{X: 4, Y: 1}) // behind the wall
	space.Place(seenEnemy, tabletop.Pos{X: 1, Y: 0})   // open sightline

	v := tabletop.NewVision()
	v.UpdateFromState(b, space, 4, func(u tabletop.UnitID) bool { return u == friend }, blocks)

	redacted := v.RedactForViewer(space, func(u tabletop.UnitID) bool { return u == friend })

	if _, ok := redacted.PositionOf(friend); !ok {
		t.Errorf("friendly unit must always be present in the view")
	}
	if _, ok := redacted.PositionOf(seenEnemy); !ok {
		t.Errorf("enemy in a visible cell should be present")
	}
	if p, ok := redacted.PositionOf(hiddenEnemy); ok {
		t.Fatalf("enemy behind the wall leaked into the view at %v", p)
	}

	// The source state is untouched.
	if _, ok := space.PositionOf(hiddenEnemy); !ok {
		t.Fatalf("RedactForViewer must not mutate the source state")
	}

	// An enemy in an explored-but-hidden cell stays hidden: the view
	// remembers terrain, not stale enemy positions.
	v.Explored[tabletop.Pos{X: 4, Y: 1}] = true
	if p, ok := v.RedactForViewer(space, func(u tabletop.UnitID) bool { return u == friend }).PositionOf(hiddenEnemy); ok {
		t.Fatalf("enemy in an explored but unseen cell leaked at %v", p)
	}
}

// visionHolder mirrors how a game embeds a per-player Vision in G.
type visionHolder struct {
	Player string           `json:"player"`
	Vision *tabletop.Vision `json:"vision"`
}

// TestVisionEmbeddedInGameState checks the documented usage: a Vision
// pointer embedded in game state survives a JSON round-trip as part of
// the surrounding object.
func TestVisionEmbeddedInGameState(t *testing.T) {
	b := tabletop.NewSquareBoard(5, 3)
	blocks := wallColumn(2)
	g := visionHolder{Player: "p1", Vision: tabletop.NewVision()}
	g.Vision.Update(b, []tabletop.VisionSource{{Pos: tabletop.Pos{X: 0, Y: 1}, Radius: 4}}, blocks)

	raw, err := json.Marshal(g)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var got visionHolder
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.Player != "p1" {
		t.Fatalf("sibling field lost: %q", got.Player)
	}
	if got.Vision == nil {
		t.Fatalf("embedded Vision is nil after round-trip")
	}
	if !reflect.DeepEqual(g.Vision.VisibleCells(), got.Vision.VisibleCells()) ||
		!reflect.DeepEqual(g.Vision.ExploredCells(), got.Vision.ExploredCells()) {
		t.Fatalf("embedded Vision drifted: %v/%v vs %v/%v",
			got.Vision.VisibleCells(), got.Vision.ExploredCells(),
			g.Vision.VisibleCells(), g.Vision.ExploredCells())
	}

	// Marshalling a Vision value (not pointer) must produce the same
	// bytes as the pointer form, since games may store either.
	byPtr, err := json.Marshal(g.Vision)
	if err != nil {
		t.Fatalf("marshal pointer: %v", err)
	}
	byVal, err := json.Marshal(*g.Vision)
	if err != nil {
		t.Fatalf("marshal value: %v", err)
	}
	if !bytes.Equal(byPtr, byVal) {
		t.Fatalf("pointer and value JSON differ:\n  %s\n  %s", byPtr, byVal)
	}
}

// TestVisibleFromPureHelper checks the pure query matches Update.
func TestVisibleFromPureHelper(t *testing.T) {
	b := tabletop.NewSquareBoard(4, 1)
	src := []tabletop.VisionSource{{Pos: tabletop.Pos{X: 0, Y: 0}, Radius: 2}}
	blocks := wallBlocks(tabletop.Pos{X: 1, Y: 0})

	want := tabletop.VisibleFrom(b, src, blocks)
	if !reflect.DeepEqual(want, []tabletop.Pos{{X: 0, Y: 0}, {X: 1, Y: 0}}) {
		t.Fatalf("VisibleFrom = %v, want [(0,0) (1,0)]", want)
	}

	v := tabletop.NewVision()
	v.Update(b, src, blocks)
	if !reflect.DeepEqual(v.VisibleCells(), want) {
		t.Fatalf("Update visible = %v, VisibleFrom = %v", v.VisibleCells(), want)
	}
}

// TestSourcesFromStateFiltersAndOrders checks the convenience builder.
func TestSourcesFromStateFiltersAndOrders(t *testing.T) {
	s := tabletop.NewState()
	s.Place(tabletop.UnitID(7), tabletop.Pos{X: 3, Y: 0})
	s.Place(tabletop.UnitID(2), tabletop.Pos{X: 1, Y: 0})
	s.Place(tabletop.UnitID(9), tabletop.Pos{X: 5, Y: 0}) // enemy

	got := tabletop.SourcesFromState(s, 2, func(u tabletop.UnitID) bool { return u != 9 })
	want := []tabletop.VisionSource{
		{Pos: tabletop.Pos{X: 1, Y: 0}, Radius: 2},
		{Pos: tabletop.Pos{X: 3, Y: 0}, Radius: 2},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("SourcesFromState = %v, want %v", got, want)
	}
	if tabletop.SourcesFromState(s, 2, nil) != nil {
		t.Fatalf("nil friendly predicate should yield no sources")
	}
}
