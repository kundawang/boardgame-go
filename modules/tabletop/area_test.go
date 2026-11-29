package tabletop_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/tjcran/boardgame-go/modules/tabletop"
)

// posSet makes unordered membership checks on cell slices readable.
func posSet(cells []tabletop.Pos) map[tabletop.Pos]bool {
	out := make(map[tabletop.Pos]bool, len(cells))
	for _, p := range cells {
		out[p] = true
	}
	return out
}

// hitUnits flattens Area hits to pos → units.
func hitUnits(hits []tabletop.AreaHit) map[tabletop.Pos][]tabletop.UnitID {
	out := make(map[tabletop.Pos][]tabletop.UnitID, len(hits))
	for _, h := range hits {
		out[h.Pos] = h.Units
	}
	return out
}

// east5x5Scenario is the fixed board used by the headline tests: a
// 5×5 square map, caster on the middle of the west edge facing east.
//
//	. . . . .   y=0
//	. . . . U5  y=1   U5 (4,1) — cone flank target
//	U1 . . . .   y=2   caster (0,2); U1 stacked on the caster
//	. . . U4 U6  y=3   U4 (3,3) wall cell; U6 (4,3) behind the wall
//	. . . . .   y=4
func east5x5Scenario() (*tabletop.SquareBoard, *tabletop.State, tabletop.Pos, tabletop.Pos) {
	b := tabletop.NewSquareBoard(5, 5)
	s := tabletop.NewState()
	origin := tabletop.Pos{X: 0, Y: 2}
	east := tabletop.Pos{X: 1, Y: 0}
	// IDs are deliberately out of insertion order to prove the sort.
	s.Place(tabletop.UnitID(2), tabletop.Pos{X: 4, Y: 2})
	s.Place(tabletop.UnitID(3), tabletop.Pos{X: 2, Y: 2})
	s.Place(tabletop.UnitID(5), tabletop.Pos{X: 4, Y: 1})
	s.Place(tabletop.UnitID(4), tabletop.Pos{X: 3, Y: 3})
	s.Place(tabletop.UnitID(6), tabletop.Pos{X: 4, Y: 3})
	s.Place(tabletop.UnitID(1), origin) // attacker, plus a stacked friendly
	s.Place(tabletop.UnitID(7), origin) // same cell, two units total
	return b, s, origin, east
}

// TestAreaLineHitsOnlySameRow fixes targets on an east-facing 5×5 map
// and checks that a line area hits exactly the units sharing the
// caster's row, in stable distance order, never the caster itself.
func TestAreaLineHitsOnlySameRow(t *testing.T) {
	b, s, origin, east := east5x5Scenario()

	q, err := tabletop.Line(b, origin, east, 4)
	if err != nil {
		t.Fatalf("Line: %v", err)
	}
	cells, err := q.Cells(b)
	if err != nil {
		t.Fatalf("Cells: %v", err)
	}
	wantCells := []tabletop.Pos{{1, 2}, {2, 2}, {3, 2}, {4, 2}}
	if !reflect.DeepEqual(cells, wantCells) {
		t.Fatalf("line cells = %v, want %v", cells, wantCells)
	}

	hits, err := s.Area(b, q)
	if err != nil {
		t.Fatalf("Area: %v", err)
	}
	units := hitUnits(hits)
	// Same-row units only: U3 at (2,2), U2 at (4,2). Flank/behind
	// targets U5/U4/U6 and the caster-stack U1/U7 are excluded.
	if got := units[tabletop.Pos{2, 2}]; !reflect.DeepEqual(got, []tabletop.UnitID{3}) {
		t.Errorf("(2,2) units = %v, want [3]", got)
	}
	if got := units[tabletop.Pos{4, 2}]; !reflect.DeepEqual(got, []tabletop.UnitID{2}) {
		t.Errorf("(4,2) units = %v, want [2]", got)
	}
	for _, p := range []tabletop.Pos{{4, 1}, {3, 3}, {4, 3}, origin} {
		if u, ok := units[p]; ok {
			t.Errorf("cell %v must not be hit by the line, got units %v", p, u)
		}
	}
	// Hit ordering follows cell ordering: (2,2) before (4,2).
	if hits[1].Pos != (tabletop.Pos{2, 2}) || hits[3].Pos != (tabletop.Pos{4, 2}) {
		t.Errorf("hit order = %v, want depth-first (2,2) then (4,2)", hits)
	}
	// Empty covered cells still appear in the result.
	if len(hits) != 4 {
		t.Fatalf("want one hit per covered cell (4), got %d: %v", len(hits), hits)
	}
}

// TestAreaConeCatchesFlankTargets checks the widening wedge on the same
// map: a Length-4 Width-1 cone covers one cell per side at the far edge
// (including U5 on the north flank and the wall cell (3,3)), while
// staying off rear cells and the origin.
func TestAreaConeCatchesFlankTargets(t *testing.T) {
	b, s, origin, east := east5x5Scenario()

	q, err := tabletop.Cone(b, origin, east, 4, 1)
	if err != nil {
		t.Fatalf("Cone: %v", err)
	}
	cells, err := q.Cells(b)
	if err != nil {
		t.Fatalf("Cells: %v", err)
	}
	wantCells := []tabletop.Pos{
		{1, 2}, {2, 2}, {3, 2},
		{4, 1}, {4, 2}, {4, 3},
	}
	if !reflect.DeepEqual(cells, wantCells) {
		t.Fatalf("cone cells = %v, want %v", cells, wantCells)
	}

	hits, err := s.Area(b, q)
	if err != nil {
		t.Fatalf("Area: %v", err)
	}
	units := hitUnits(hits)
	// Flank target U5 is caught; straight-line targets still are.
	if got := units[tabletop.Pos{4, 1}]; !reflect.DeepEqual(got, []tabletop.UnitID{5}) {
		t.Errorf("flank (4,1) units = %v, want [5]", got)
	}
	if got := units[tabletop.Pos{4, 2}]; !reflect.DeepEqual(got, []tabletop.UnitID{2}) {
		t.Errorf("center (4,2) units = %v, want [2]", got)
	}
	// U4 at (3,3) is NOT in this cone (the flank only opens at depth 4).
	if _, ok := units[tabletop.Pos{3, 3}]; ok {
		t.Errorf("(3,3) is outside a width-1 cone until the last ring")
	}
	// Rear/side cells outside the wedge stay empty.
	if _, ok := units[tabletop.Pos{0, 1}]; ok {
		t.Errorf("rear cell (0,1) must never be in an eastward cone")
	}
	if _, ok := units[origin]; ok {
		t.Errorf("origin must never be in the area, even with stacked units")
	}
}

// TestAreaLOSCullsBehindWall places a blocking cell on the covered
// center ray at (3,2). The unit standing on the wall (U8) remains
// hittable; U2 directly behind it at (4,2) is excluded; both flank
// targets U5/U6 have their own clear paths and survive. Without
// WithLOS the full geometric cone is returned unchanged.
func TestAreaLOSCullsBehindWall(t *testing.T) {
	b, s, origin, east := east5x5Scenario()
	wall := tabletop.Pos{X: 3, Y: 2}
	s.Place(tabletop.UnitID(8), wall) // unit standing in the blocking cell
	blocks := func(p tabletop.Pos) bool { return p == wall }

	q, err := tabletop.Cone(b, origin, east, 4, 1)
	if err != nil {
		t.Fatalf("Cone: %v", err)
	}

	full, err := s.Area(b, q)
	if err != nil {
		t.Fatalf("Area without LOS: %v", err)
	}
	culled, err := s.Area(b, q, tabletop.WithLOS(blocks))
	if err != nil {
		t.Fatalf("Area with LOS: %v", err)
	}

	fullSet := posSet(hitCells(full))
	culledSet := posSet(hitCells(culled))
	// (4,2) is the only cell whose line passes through the wall; the
	// wall cell itself and both flanks stay.
	wantRemoved := map[tabletop.Pos]bool{{4, 2}: true}
	for p := range fullSet {
		_, gone := wantRemoved[p]
		if gone && culledSet[p] {
			t.Errorf("cell %v behind the wall must be culled", p)
		}
		if !gone && !culledSet[p] {
			t.Errorf("cell %v must survive LOS culling", p)
		}
	}
	if len(culled) != len(full)-1 {
		t.Fatalf("culled = %d hits, want %d", len(culled), len(full)-1)
	}
	units := hitUnits(culled)
	if u, ok := units[wall]; !ok || !reflect.DeepEqual(u, []tabletop.UnitID{8}) {
		t.Errorf("wall cell %v should still be hittable with U8, got %v", wall, u)
	}
	if u, ok := units[tabletop.Pos{4, 1}]; !ok || !reflect.DeepEqual(u, []tabletop.UnitID{5}) {
		t.Errorf("clear-flank U5 must survive, got %v", u)
	}
	if u, ok := units[tabletop.Pos{4, 3}]; !ok || !reflect.DeepEqual(u, []tabletop.UnitID{6}) {
		t.Errorf("clear-flank U6 must survive, got %v", u)
	}
	if _, ok := units[tabletop.Pos{4, 2}]; ok {
		t.Errorf("U2 behind the wall must be excluded")
	}
}

func hitCells(hits []tabletop.AreaHit) []tabletop.Pos {
	out := make([]tabletop.Pos, len(hits))
	for i, h := range hits {
		out[i] = h.Pos
	}
	return out
}

// TestAreaLineClipsAtMapEdgeAndZeroLength pins the degenerate inputs:
// an over-long line simply stops at the edge, a zero-length area is
// empty, and repeated queries over the same state return identical
// slices.
func TestAreaLineClipsAtMapEdgeAndZeroLength(t *testing.T) {
	b, s, origin, east := east5x5Scenario()

	long, err := tabletop.Line(b, origin, east, 9)
	if err != nil {
		t.Fatalf("Line: %v", err)
	}
	cells, err := long.Cells(b)
	if err != nil {
		t.Fatalf("Cells: %v", err)
	}
	if len(cells) != 4 || cells[3] != (tabletop.Pos{4, 2}) {
		t.Fatalf("edge clip = %v, want the four in-bounds row cells", cells)
	}

	zero, err := tabletop.Line(b, origin, east, 0)
	if err != nil {
		t.Fatalf("zero-length Line should construct, got %v", err)
	}
	zcells, err := zero.Cells(b)
	if err != nil {
		t.Fatalf("zero Cells: %v", err)
	}
	if len(zcells) != 0 {
		t.Fatalf("zero-length area = %v, want empty", zcells)
	}
	zhits, err := s.Area(b, zero)
	if err != nil {
		t.Fatalf("zero Area: %v", err)
	}
	if len(zhits) != 0 {
		t.Fatalf("zero-length hits = %v, want empty", zhits)
	}

	// Repeated evaluation is deterministic: same cells, same order.
	first, _ := s.Area(b, long)
	second, _ := s.Area(b, long)
	if !reflect.DeepEqual(hitCells(first), hitCells(second)) {
		t.Fatalf("repeated Area calls differ:\n%v\n%v", first, second)
	}
}

// TestAreaReverseDirectionExcludesForwardTargets faces west from the
// east edge and confirms the rear/forward cells are never swept in —
// the cross product alone is zero on the opposite axis, so the forward
// dot-product guard is what makes this deterministic.
func TestAreaReverseDirectionExcludesForwardTargets(t *testing.T) {
	b, s, _, _ := east5x5Scenario()
	westOrigin := tabletop.Pos{X: 4, Y: 2}
	west := tabletop.Pos{X: -1, Y: 0}

	line, err := tabletop.Line(b, westOrigin, west, 3)
	if err != nil {
		t.Fatalf("Line: %v", err)
	}
	lcells, _ := line.Cells(b)
	if want := []tabletop.Pos{{3, 2}, {2, 2}, {1, 2}}; !reflect.DeepEqual(lcells, want) {
		t.Fatalf("west line = %v, want %v", lcells, want)
	}
	cone, err := tabletop.Cone(b, westOrigin, west, 3, 1)
	if err != nil {
		t.Fatalf("Cone: %v", err)
	}
	ccells, _ := cone.Cells(b)
	wantCone := []tabletop.Pos{
		{3, 2}, {2, 2},
		{1, 1}, {1, 2}, {1, 3},
	}
	if !reflect.DeepEqual(ccells, wantCone) {
		t.Fatalf("west cone = %v, want %v", ccells, wantCone)
	}
	hits, _ := s.Area(b, cone)
	units := hitUnits(hits)
	// U2 sits at (4,2), the origin-facing cell behind the caster: gone.
	if _, ok := units[tabletop.Pos{4, 2}]; ok {
		t.Errorf("east-edge cell must not be swept by a westward cone")
	}
	if _, ok := units[westOrigin]; ok {
		t.Errorf("west origin must not hit itself")
	}
}

// TestAreaInvalidDirectionAndRadius covers the constructor rejections.
func TestAreaInvalidDirectionAndRadius(t *testing.T) {
	b := tabletop.NewSquareBoard(5, 5)
	origin := tabletop.Pos{2, 2}

	for _, bad := range []tabletop.Pos{{0, 0}, {2, 0}, {1, 2}} {
		if _, err := tabletop.Line(b, origin, bad, 3); !errors.Is(err, tabletop.ErrInvalidDirection) {
			t.Errorf("Line dir %v: err = %v, want ErrInvalidDirection", bad, err)
		}
		if _, err := tabletop.Cone(b, origin, bad, 3, 1); !errors.Is(err, tabletop.ErrInvalidDirection) {
			t.Errorf("Cone dir %v: err = %v, want ErrInvalidDirection", bad, err)
		}
	}
	// A unit step pointing off the map edge is still a legal direction.
	if _, err := tabletop.Line(b, origin, tabletop.Pos{1, 0}, 100); err != nil {
		t.Errorf("edge-facing direction rejected: %v", err)
	}
	for _, tc := range []struct{ lo, hi int }{
		{-1, 2}, {2, -1}, {3, 2},
	} {
		if _, err := tabletop.Ring(b, origin, tc.lo, tc.hi); !errors.Is(err, tabletop.ErrInvalidRadius) {
			t.Errorf("Ring(%d,%d): err = %v, want ErrInvalidRadius", tc.lo, tc.hi, err)
		}
	}
}

// TestAreaRingIsAnnulusOnSquareAndHex checks ring geometry on both
// boards: ring sizes follow the Chebyshev/hex growth formulas, the
// origin is excluded, and the output ordering is stable across calls.
func TestAreaRingIsAnnulusOnSquareAndHex(t *testing.T) {
	sq := tabletop.NewSquareBoard(9, 9)
	sqOrigin := tabletop.Pos{4, 4}
	rq, err := tabletop.Ring(sq, sqOrigin, 1, 2)
	if err != nil {
		t.Fatalf("square Ring: %v", err)
	}
	rcells, _ := rq.Cells(sq)
	// Chebyshev perimeters: 8 at distance 1, 16 at distance 2.
	if len(rcells) != 24 {
		t.Fatalf("square ring 1..2 = %d cells, want 24: %v", len(rcells), rcells)
	}
	for _, p := range rcells {
		d := sq.Distance(sqOrigin, p)
		if d < 1 || d > 2 {
			t.Errorf("cell %v at distance %d outside [1,2]", p, d)
		}
	}
	if posSet(rcells)[sqOrigin] {
		t.Errorf("origin must not appear in the ring")
	}

	hex := tabletop.NewHexBoard(9, 9)
	hOrigin := tabletop.Pos{4, 4}
	hq, err := tabletop.Ring(hex, hOrigin, 1, 2)
	if err != nil {
		t.Fatalf("hex Ring: %v", err)
	}
	hcells, _ := hq.Cells(hex)
	// Hex perimeters: 6 at distance 1, 12 at distance 2.
	if len(hcells) != 18 {
		t.Fatalf("hex ring 1..2 = %d cells, want 18: %v", len(hcells), hcells)
	}
	// Stable ordering: distance non-decreasing throughout.
	for i := 1; i < len(hcells); i++ {
		if hex.Distance(hOrigin, hcells[i]) < hex.Distance(hOrigin, hcells[i-1]) {
			t.Fatalf("ring order not depth-first at %d: %v", i, hcells)
		}
	}
	again, _ := hq.Cells(hex)
	if !reflect.DeepEqual(hcells, again) {
		t.Fatalf("repeated Cells calls differ:\n%v\n%v", hcells, again)
	}

	// A single-radius ring (lo == hi) returns just that perimeter.
	one, _ := tabletop.Ring(hex, hOrigin, 1, 1)
	ones, _ := one.Cells(hex)
	if len(ones) != 6 {
		t.Fatalf("hex radius-1 ring = %d cells, want 6: %v", len(ones), ones)
	}
}

// TestAreaHexShapesOnAxialBoard exercises line/cone/LOS on an axial hex
// board so both grid families are covered end-to-end.
func TestAreaHexShapesOnAxialBoard(t *testing.T) {
	hex := tabletop.NewHexBoard(7, 7)
	s := tabletop.NewState()
	origin := tabletop.Pos{3, 3}
	east := tabletop.Pos{1, 0}
	s.Place(tabletop.UnitID(10), tabletop.Pos{6, 3}) // far end of the east ray
	s.Place(tabletop.UnitID(11), tabletop.Pos{6, 2}) // upper flank
	s.Place(tabletop.UnitID(12), tabletop.Pos{3, 3}) // caster cell

	line, err := tabletop.Line(hex, origin, east, 3)
	if err != nil {
		t.Fatalf("hex Line: %v", err)
	}
	lcells, _ := line.Cells(hex)
	if want := []tabletop.Pos{{4, 3}, {5, 3}, {6, 3}}; !reflect.DeepEqual(lcells, want) {
		t.Fatalf("hex line = %v, want %v", lcells, want)
	}

	cone, err := tabletop.Cone(hex, origin, east, 3, 1)
	if err != nil {
		t.Fatalf("hex Cone: %v", err)
	}
	ccells, _ := cone.Cells(hex)
	wantCone := []tabletop.Pos{
		{4, 3},
		{5, 3}, {5, 4},
		{6, 2}, {6, 3},
	}
	if !reflect.DeepEqual(ccells, wantCone) {
		t.Fatalf("hex cone = %v, want %v", ccells, wantCone)
	}
	hits, _ := s.Area(hex, cone)
	units := hitUnits(hits)
	if got := units[tabletop.Pos{6, 2}]; !reflect.DeepEqual(got, []tabletop.UnitID{11}) {
		t.Errorf("hex flank (6,2) = %v, want [11]", got)
	}
	if _, ok := units[origin]; ok {
		t.Errorf("hex origin must not be hit")
	}

	// Wall on the central ray at (5,3): it stays hittable and (6,3)
	// behind it is culled; flank (6,2) keeps its own clear path.
	wall := tabletop.Pos{5, 3}
	culled, err := s.Area(hex, cone, tabletop.WithLOS(func(p tabletop.Pos) bool {
		return p == wall
	}))
	if err != nil {
		t.Fatalf("hex LOS Area: %v", err)
	}
	cset := posSet(hitCells(culled))
	if !cset[wall] {
		t.Errorf("hex wall cell %v should be retained", wall)
	}
	if cset[tabletop.Pos{6, 3}] {
		t.Errorf("cell (6,3) behind hex wall must be culled")
	}
	if !cset[tabletop.Pos{6, 2}] {
		t.Errorf("flank (6,2) has its own line of sight and must survive")
	}
}

// TestAreaStackedUnitsAllReturnedAndSorted puts several units on one
// covered cell and requires all of them, sorted ascending, on the
// single AreaHit for that cell.
func TestAreaStackedUnitsAllReturnedAndSorted(t *testing.T) {
	b := tabletop.NewSquareBoard(5, 5)
	s := tabletop.NewState()
	origin := tabletop.Pos{0, 2}
	target := tabletop.Pos{2, 2}
	s.Place(tabletop.UnitID(30), target)
	s.Place(tabletop.UnitID(21), target)
	s.Place(tabletop.UnitID(22), target)
	s.Place(tabletop.UnitID(1), origin)

	q, _ := tabletop.Line(b, origin, tabletop.Pos{1, 0}, 3)
	hits, err := s.Area(b, q)
	if err != nil {
		t.Fatalf("Area: %v", err)
	}
	units := hitUnits(hits)
	got := units[target]
	want := []tabletop.UnitID{21, 22, 30}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("stacked cell units = %v, want sorted %v", got, want)
	}
	if u, ok := units[origin]; ok {
		t.Fatalf("origin unit leaked into area: %v", u)
	}
}

// TestAreaQueryJSONRoundTrip proves an AreaQuery is storable game data:
// marshal/unmarshal preserves the shape and its evaluation.
func TestAreaQueryJSONRoundTrip(t *testing.T) {
	b := tabletop.NewHexBoard(7, 7)
	q, err := tabletop.Cone(b, tabletop.Pos{3, 3}, tabletop.Pos{1, 0}, 4, 2)
	if err != nil {
		t.Fatalf("Cone: %v", err)
	}
	raw, err := json.Marshal(q)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back tabletop.AreaQuery
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	before, _ := q.Cells(b)
	after, err := back.Cells(b)
	if err != nil {
		t.Fatalf("reloaded Cells: %v", err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("round-trip changed cells:\nbefore %v\nafter  %v", before, after)
	}
}

// TestAreaMalformedQueryErrors rather than panics when a stored query
// carries an unknown kind or an invalid embedded direction/radius — the
// kind value is plain JSON data, so a hand-built struct can be bad.
func TestAreaMalformedQueryErrors(t *testing.T) {
	b := tabletop.NewSquareBoard(5, 5)
	s := tabletop.NewState()

	badKind := tabletop.AreaQuery{Kind: tabletop.AreaKind(99), Origin: tabletop.Pos{2, 2}}
	if _, err := badKind.Cells(b); err == nil {
		t.Error("unknown AreaKind must error")
	}
	if _, err := s.Area(b, badKind); err == nil {
		t.Error("Area with unknown kind must error")
	}

	badDir := tabletop.AreaQuery{
		Kind: tabletop.LineShape, Origin: tabletop.Pos{2, 2},
		Dir: tabletop.Pos{2, 0}, Length: 3,
	}
	if _, err := badDir.Cells(b); !errors.Is(err, tabletop.ErrInvalidDirection) {
		t.Errorf("stored bad direction: err = %v, want ErrInvalidDirection", err)
	}

	badRing := tabletop.AreaQuery{
		Kind: tabletop.RingShape, Origin: tabletop.Pos{2, 2},
		MinRadius: 4, MaxRadius: 2,
	}
	if _, err := badRing.Cells(b); !errors.Is(err, tabletop.ErrInvalidRadius) {
		t.Errorf("inverted stored ring: err = %v, want ErrInvalidRadius", err)
	}
}

// TestAreaConvenienceWrappersMatchQuery confirms LineArea/ConeArea/
// RingArea return the same hits as building + evaluating the query.
func TestAreaConvenienceWrappersMatchQuery(t *testing.T) {
	b, s, origin, east := east5x5Scenario()

	q, _ := tabletop.Cone(b, origin, east, 4, 1)
	want, err := s.Area(b, q)
	if err != nil {
		t.Fatalf("Area: %v", err)
	}
	got, err := s.ConeArea(b, origin, east, 4, 1)
	if err != nil {
		t.Fatalf("ConeArea: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ConeArea = %v, want %v", got, want)
	}

	lineHits, err := s.LineArea(b, origin, east, 2)
	if err != nil {
		t.Fatalf("LineArea: %v", err)
	}
	if len(lineHits) != 2 {
		t.Fatalf("LineArea = %d hits, want 2", len(lineHits))
	}

	ringHits, err := s.RingArea(b, origin, 1, 1)
	if err != nil {
		t.Fatalf("RingArea: %v", err)
	}
	// Distance-1 Chebyshev perimeter around a west-edge origin: 8
	// neighbors exist geometrically, but the three with X = -1 fall off
	// the map, leaving the five in-bounds cells (edge clipping again).
	if len(ringHits) != 5 {
		t.Fatalf("edge RingArea = %d hits, want 5: %v", len(ringHits), ringHits)
	}
}
