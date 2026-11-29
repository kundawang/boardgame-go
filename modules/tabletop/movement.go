package tabletop

import (
	"container/heap"
	"sort"
)

// EnterCost is the caller-provided movement rule layered on top of a
// Board's pure geometry: it reports the cost of moving INTO cell p and
// whether p may be entered at all. Return ok=false for obstacles and
// cells occupied by other units. Costs must be non-negative; negative
// values are clamped to 0. The start cell's own cost is never
// consulted — a unit may always leave the cell it occupies. A nil
// EnterCost means "every in-bounds cell costs 1".
type EnterCost func(p Pos) (cost int, ok bool)

// ReachableCell is one cell within movement budget: its position and
// the minimum total enter cost of reaching it from the start. The
// remaining action points after moving there are budget - Cost.
type ReachableCell struct {
	Pos  Pos
	Cost int
}

// Reachable lists every cell a unit at start can enter within budget,
// running Dijkstra over b.Neighbors with per-cell enter costs. The
// start cell is included with Cost 0. Blocked cells (enter reports
// ok=false) are excluded, as are cells whose cheapest route exceeds
// budget — a cell costing exactly budget IS included.
//
// The result order is deterministic: ascending Cost, ties broken by
// (X, Y). Reachable is board-agnostic and does not change the Board's
// geometric semantics — Distance and Neighbors are untouched.
func Reachable(b Board, start Pos, budget int, enter EnterCost) []ReachableCell {
	if budget < 0 || !b.InBounds(start) {
		return nil
	}
	dist, _ := dijkstra(b, start, budget, enter)
	out := make([]ReachableCell, 0, len(dist))
	for p, c := range dist {
		out = append(out, ReachableCell{Pos: p, Cost: c})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Cost != out[j].Cost {
			return out[i].Cost < out[j].Cost
		}
		if out[i].Pos.X != out[j].Pos.X {
			return out[i].Pos.X < out[j].Pos.X
		}
		return out[i].Pos.Y < out[j].Pos.Y
	})
	return out
}

// Path returns a minimum-cost route from start to goal within budget.
// The returned slice includes start (first) and goal (last); cost is
// the total enter cost along the route, so the remaining action points
// are budget - cost. ok is false when goal is out of bounds, impassable,
// or unreachable within budget. Among equal-cost routes the choice is
// deterministic (cells are expanded in ascending cost, then (X, Y)
// order, and the first cheapest predecessor wins).
func Path(b Board, start, goal Pos, budget int, enter EnterCost) (path []Pos, cost int, ok bool) {
	if budget < 0 || !b.InBounds(start) {
		return nil, 0, false
	}
	if start == goal {
		return []Pos{start}, 0, true
	}
	if !b.InBounds(goal) {
		return nil, 0, false
	}
	dist, prev := dijkstra(b, start, budget, enter)
	total, reached := dist[goal]
	if !reached {
		return nil, 0, false
	}
	// Reconstruct by walking predecessors goal → start, then reverse.
	rev := []Pos{goal}
	for cur := goal; cur != start; {
		cur = prev[cur]
		rev = append(rev, cur)
	}
	path = make([]Pos, len(rev))
	for i, p := range rev {
		path[len(rev)-1-i] = p
	}
	return path, total, true
}

// dijkstra computes minimum enter costs from start to every cell
// within budget. dist holds the cheapest cost per reached cell (start
// is 0); prev holds each cell's predecessor on a cheapest route. Both
// are deterministic: the priority queue pops by (cost, X, Y) and
// predecessors are only replaced by strictly cheaper routes.
func dijkstra(b Board, start Pos, budget int, enter EnterCost) (dist map[Pos]int, prev map[Pos]Pos) {
	dist = map[Pos]int{start: 0}
	prev = map[Pos]Pos{}
	pq := &moveQueue{{pos: start, cost: 0}}
	for pq.Len() > 0 {
		cur := heap.Pop(pq).(moveItem)
		if cur.cost > dist[cur.pos] {
			continue // stale queue entry superseded by a cheaper route
		}
		for _, n := range b.Neighbors(cur.pos) {
			c, ok := enterCost(enter, n)
			if !ok {
				continue
			}
			nc := cur.cost + c
			if nc > budget {
				continue
			}
			if old, seen := dist[n]; seen && old <= nc {
				continue
			}
			dist[n] = nc
			prev[n] = cur.pos
			heap.Push(pq, moveItem{pos: n, cost: nc})
		}
	}
	return dist, prev
}

// enterCost resolves the enter rule, applying the nil default and the
// non-negative clamp.
func enterCost(enter EnterCost, p Pos) (int, bool) {
	if enter == nil {
		return 1, true
	}
	c, ok := enter(p)
	if !ok {
		return 0, false
	}
	if c < 0 {
		c = 0
	}
	return c, true
}

// moveItem is one queued cell expansion.
type moveItem struct {
	pos  Pos
	cost int
}

// moveQueue is a min-heap ordered by (cost, X, Y) so expansion order —
// and therefore tie-breaking among equal-cost routes — is deterministic.
type moveQueue []moveItem

func (q moveQueue) Len() int { return len(q) }

func (q moveQueue) Less(i, j int) bool {
	if q[i].cost != q[j].cost {
		return q[i].cost < q[j].cost
	}
	if q[i].pos.X != q[j].pos.X {
		return q[i].pos.X < q[j].pos.X
	}
	return q[i].pos.Y < q[j].pos.Y
}

func (q moveQueue) Swap(i, j int) { q[i], q[j] = q[j], q[i] }

func (q *moveQueue) Push(x any) { *q = append(*q, x.(moveItem)) }

func (q *moveQueue) Pop() any {
	old := *q
	n := len(old)
	it := old[n-1]
	*q = old[:n-1]
	return it
}
