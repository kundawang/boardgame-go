package tabletop_test

import (
	"reflect"
	"testing"

	"github.com/tjcran/boardgame-go/modules/tabletop"
)

// detourBoard is the 3×3 scenario from the task: the center cell is an
// obstacle and one flanking cell is high-cost terrain, so the cheapest
// route around the middle is forced onto the cheap flank.
//
//	(0,0) (1,0) (2,0)     .  c1  .
//	(0,1) (1,1) (2,1)     S  ##  G
//	(0,2) (1,2) (2,2)     .  c5  .
func detourEnter(p tabletop.Pos) (int, bool) {
	switch p {
	case tabletop.Pos{X: 1, Y: 1}:
		return 0, false // obstacle
	case tabletop.Pos{X: 1, Y: 2}:
		return 5, true // high-cost terrain
	default:
		return 1, true
	}
}

func TestPathDetoursAroundObstacleAndHighCost(t *testing.T) {
	b := tabletop.NewSquareBoard(3, 3)
	start := tabletop.Pos{X: 0, Y: 1}
	goal := tabletop.Pos{X: 2, Y: 1}
	const budget = 3

	path, cost, ok := tabletop.Path(b, start, goal, budget, detourEnter)
	if !ok {
		t.Fatalf("expected a route around the obstacle within budget %d", budget)
	}
	want := []tabletop.Pos{{X: 0, Y: 1}, {X: 1, Y: 0}, {X: 2, Y: 1}}
	if !reflect.DeepEqual(path, want) {
		t.Fatalf("path = %v, want %v (cheap flank, not the cost-5 cell)", path, want)
	}
	if cost != 2 {
		t.Fatalf("cost = %d, want 2", cost)
	}
	if remaining := budget - cost; remaining != 1 {
		t.Fatalf("remaining action points = %d, want 1", remaining)
	}
}

func TestPathTakesExpensiveCellWhenItIsTheOnlyRoute(t *testing.T) {
	b := tabletop.NewSquareBoard(3, 3)
	enter := func(p tabletop.Pos) (int, bool) {
		if p == (tabletop.Pos{X: 1, Y: 0}) {
			return 0, false // block the cheap flank too
		}
		return detourEnter(p)
	}
	path, cost, ok := tabletop.Path(b, tabletop.Pos{X: 0, Y: 1}, tabletop.Pos{X: 2, Y: 1}, 6, enter)
	if !ok {
		t.Fatalf("expected the cost-5 detour to be reachable with budget 6")
	}
	want := []tabletop.Pos{{X: 0, Y: 1}, {X: 1, Y: 2}, {X: 2, Y: 1}}
	if !reflect.DeepEqual(path, want) {
		t.Fatalf("path = %v, want %v", path, want)
	}
	if cost != 6 {
		t.Fatalf("cost = %d, want 6", cost)
	}
	// One point short and the route must fail.
	if _, _, ok := tabletop.Path(b, tabletop.Pos{X: 0, Y: 1}, tabletop.Pos{X: 2, Y: 1}, 5, enter); ok {
		t.Fatalf("expected budget 5 to be insufficient for the cost-6 route")
	}
}

func TestReachableAroundObstacle(t *testing.T) {
	b := tabletop.NewSquareBoard(3, 3)
	start := tabletop.Pos{X: 0, Y: 1}

	got := tabletop.Reachable(b, start, 2, detourEnter)
	want := []tabletop.ReachableCell{
		{Pos: tabletop.Pos{X: 0, Y: 1}, Cost: 0},
		{Pos: tabletop.Pos{X: 0, Y: 0}, Cost: 1},
		{Pos: tabletop.Pos{X: 0, Y: 2}, Cost: 1},
		{Pos: tabletop.Pos{X: 1, Y: 0}, Cost: 1},
		{Pos: tabletop.Pos{X: 2, Y: 0}, Cost: 2},
		{Pos: tabletop.Pos{X: 2, Y: 1}, Cost: 2},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Reachable = %v, want %v", got, want)
	}
	for _, c := range got {
		if c.Pos == (tabletop.Pos{X: 1, Y: 1}) {
			t.Fatalf("obstacle cell must not be reachable")
		}
		if c.Pos == (tabletop.Pos{X: 1, Y: 2}) {
			t.Fatalf("cost-5 cell must not be reachable within budget 2")
		}
	}

	// Budget boundary: (2,1) costs exactly 2 — included at 2, gone at 1.
	atBudget := tabletop.Reachable(b, start, 2, detourEnter)
	if atBudget[len(atBudget)-1].Pos != (tabletop.Pos{X: 2, Y: 1}) {
		t.Fatalf("cell costing exactly the budget should be included")
	}
	under := tabletop.Reachable(b, start, 1, detourEnter)
	for _, c := range under {
		if c.Cost > 1 {
			t.Fatalf("cell with cost %d exceeds budget 1", c.Cost)
		}
	}
	if len(under) != 4 {
		t.Fatalf("budget 1 reachable = %v, want start + 3 cheap neighbors", under)
	}
}

func TestReachableOrderIsStable(t *testing.T) {
	b := tabletop.NewSquareBoard(3, 3)
	first := tabletop.Reachable(b, tabletop.Pos{X: 0, Y: 1}, 4, detourEnter)
	for i := 0; i < 50; i++ {
		got := tabletop.Reachable(b, tabletop.Pos{X: 0, Y: 1}, 4, detourEnter)
		if !reflect.DeepEqual(got, first) {
			t.Fatalf("iteration %d: order changed: %v vs %v", i, got, first)
		}
	}
	// Sorted by cost, then (X, Y).
	for i := 1; i < len(first); i++ {
		a, c := first[i-1], first[i]
		if a.Cost > c.Cost || (a.Cost == c.Cost && (a.Pos.X > c.Pos.X || (a.Pos.X == c.Pos.X && a.Pos.Y >= c.Pos.Y))) {
			t.Fatalf("result not sorted at %d: %v then %v", i, a, c)
		}
	}
}

func TestPathTieBreakIsDeterministic(t *testing.T) {
	b := tabletop.NewSquareBoard(3, 3)
	start, goal := tabletop.Pos{X: 0, Y: 0}, tabletop.Pos{X: 2, Y: 2}
	want := []tabletop.Pos{{X: 0, Y: 0}, {X: 1, Y: 1}, {X: 2, Y: 2}}
	for i := 0; i < 50; i++ {
		path, cost, ok := tabletop.Path(b, start, goal, 4, nil)
		if !ok || cost != 2 {
			t.Fatalf("iteration %d: ok=%v cost=%d, want ok cost 2", i, ok, cost)
		}
		if !reflect.DeepEqual(path, want) {
			t.Fatalf("iteration %d: path = %v, want %v", i, path, want)
		}
	}
}

func TestReachableZeroCostCells(t *testing.T) {
	b := tabletop.NewSquareBoard(5, 1)
	free := func(tabletop.Pos) (int, bool) { return 0, true }
	got := tabletop.Reachable(b, tabletop.Pos{X: 0, Y: 0}, 0, free)
	if len(got) != 5 {
		t.Fatalf("zero-cost terrain: reachable = %v, want all 5 cells at budget 0", got)
	}
	for _, c := range got {
		if c.Cost != 0 {
			t.Fatalf("zero-cost terrain: cell %v has cost %d", c.Pos, c.Cost)
		}
	}
}

func TestNegativeEnterCostClampsToZero(t *testing.T) {
	b := tabletop.NewSquareBoard(3, 1)
	neg := func(tabletop.Pos) (int, bool) { return -3, true }
	got := tabletop.Reachable(b, tabletop.Pos{X: 0, Y: 0}, 0, neg)
	if len(got) != 3 {
		t.Fatalf("negative costs clamp to 0: reachable = %v, want all 3 cells", got)
	}
}

func TestUnreachableAndBoundaryCases(t *testing.T) {
	b := tabletop.NewSquareBoard(3, 3)
	start := tabletop.Pos{X: 0, Y: 1}
	goal := tabletop.Pos{X: 2, Y: 1}

	// Goal is an obstacle.
	if _, _, ok := tabletop.Path(b, start, tabletop.Pos{X: 1, Y: 1}, 9, detourEnter); ok {
		t.Fatalf("path into an obstacle must fail")
	}
	// Goal out of bounds.
	if _, _, ok := tabletop.Path(b, start, tabletop.Pos{X: 9, Y: 9}, 99, nil); ok {
		t.Fatalf("path to an out-of-bounds cell must fail")
	}
	// Start out of bounds.
	if got := tabletop.Reachable(b, tabletop.Pos{X: -1, Y: 0}, 5, nil); got != nil {
		t.Fatalf("out-of-bounds start: reachable = %v, want nil", got)
	}
	if _, _, ok := tabletop.Path(b, tabletop.Pos{X: -1, Y: 0}, goal, 5, nil); ok {
		t.Fatalf("out-of-bounds start must not path")
	}
	// Negative budget.
	if got := tabletop.Reachable(b, start, -1, nil); got != nil {
		t.Fatalf("negative budget: reachable = %v, want nil", got)
	}
	if _, _, ok := tabletop.Path(b, start, goal, -1, nil); ok {
		t.Fatalf("negative budget must not path")
	}
	// Start == goal is a zero-cost route.
	path, cost, ok := tabletop.Path(b, start, start, 0, detourEnter)
	if !ok || cost != 0 || !reflect.DeepEqual(path, []tabletop.Pos{start}) {
		t.Fatalf("start==goal: path=%v cost=%d ok=%v", path, cost, ok)
	}
}

func TestNilEnterCostDefaultsToOne(t *testing.T) {
	b := tabletop.NewSquareBoard(3, 3)
	got := tabletop.Reachable(b, tabletop.Pos{X: 0, Y: 0}, 1, nil)
	if len(got) != 4 { // start + 3 in-bounds king-move neighbors
		t.Fatalf("nil enter cost: reachable = %v, want 4 cells", got)
	}
}

func TestReachableOnHexBoard(t *testing.T) {
	b := tabletop.NewHexBoard(3, 3)
	blocked := func(p tabletop.Pos) (int, bool) {
		if p == (tabletop.Pos{X: 1, Y: 0}) {
			return 0, false
		}
		return 1, true
	}
	got := tabletop.Reachable(b, tabletop.Pos{X: 0, Y: 0}, 1, blocked)
	want := []tabletop.ReachableCell{
		{Pos: tabletop.Pos{X: 0, Y: 0}, Cost: 0},
		{Pos: tabletop.Pos{X: 0, Y: 1}, Cost: 1},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("hex reachable = %v, want %v", got, want)
	}

	// Route around the blocked hex: (0,0) → (0,1) → (1,0)… no, (1,0) is
	// blocked; go (0,0) → (0,1) → (1,1)? Check (2,0) is reached around.
	path, cost, ok := tabletop.Path(b, tabletop.Pos{X: 0, Y: 0}, tabletop.Pos{X: 2, Y: 0}, 4, blocked)
	if !ok {
		t.Fatalf("expected a hex route around the blocked cell")
	}
	if cost != 3 {
		t.Fatalf("hex detour cost = %d, want 3", cost)
	}
	for _, p := range path {
		if p == (tabletop.Pos{X: 1, Y: 0}) {
			t.Fatalf("path %v crosses the blocked cell", path)
		}
	}
}
