package regions

import (
	"github.com/tjcran/boardgame-go/modules/tabletop"
)

// SupplyRule makes a region score only the influence a player can trace
// back to a base across cells that player continuously controls. It is
// the rule most front-line area-control games use: a region held deep
// behind enemy lines does not count until a chain of friendly cells
// links it home.
//
// Reachability is computed on cells, not regions. A player controls a
// cell when the units they own in it outnumber every other owner's
// units there; a cell where two or more owners tie for the most units
// is contested and controlled by nobody. The influence a region
// receives is the count of the player's units standing on cells the
// player has a continuous controlled path to, starting at a base cell.
//
// The path may cross any in-bounds, passable cell — including cells in
// no region (the wasteland between provinces) and cells inside other
// players' regions — as long as every cell on it is controlled by that
// player, and it never crosses an impassable cell. An empty or
// contested cell breaks the chain: only continuous control conducts
// supply. Adjacency comes from tabletop.Board.Neighbors, so square and
// hex boards behave the same way on equivalent geometry.
//
// The rule is opt-in. Influence and ScoreAll never consult it; call
// Map.InfluenceConnected or Map.ScoreAllConnected with a *SupplyRule to
// use it. Passing nil (or leaving Bases empty, or a nil board) returns
// the unconnected result unchanged.
type SupplyRule struct {
	// Bases maps a playerID to the cells that count as that player's
	// supply sources. A player may have several bases; reachability
	// starts from the union of all of them. A base cell need not lie
	// in any region and need not hold a friendly unit — it is the
	// side's home anchor. It must be in bounds and passable to
	// conduct supply.
	Bases map[string][]tabletop.Pos `json:"bases,omitempty"`

	// Passable reports whether a cell can carry a supply path. Nil
	// means every in-bounds cell is passable. Cells outside the board
	// are never traversed, regardless. Typical use: terrain that
	// blocks movement (mountains, water, walls).
	Passable func(tabletop.Pos) bool `json:"-"`
}

// Connected returns the per-region influence that is in supply for
// every player named in r.Bases. The outer map has an entry for every
// region in m (possibly empty), mirroring Map.Influence; only players
// named in r.Bases appear in the inner maps.
//
// A nil rule returns m.Influence(s, owner) unchanged. A nil board also
// returns the unconnected influence, since adjacency cannot be
// established without one.
func (r *SupplyRule) Connected(
	board tabletop.Board,
	s *tabletop.State,
	m *Map,
	owner OwnerFn,
) map[RegionID]map[string]int {
	if r == nil || len(r.Bases) == 0 || board == nil {
		return m.Influence(s, owner)
	}

	control := controlMap(s, owner)
	out := make(map[RegionID]map[string]int, len(m.Regions))
	for _, reg := range m.Regions {
		out[reg.ID] = map[string]int{}
	}
	for pid, bases := range r.Bases {
		for cell := range r.reachableCells(board, pid, bases, control) {
			id, ok := m.Of(cell)
			if !ok {
				continue
			}
			// Preserve Influence's "absence means zero" contract: only
			// record a player who actually has units in supply.
			if n := cellInfluence(s, cell, pid, owner); n > 0 {
				out[id][pid] += n
			}
		}
	}
	return out
}

// InfluenceConnected is Map.Influence with a supply rule, i.e. the
// per-region influence a player can trace back to a base. It is sugar
// for supply.Connected(board, s, m, owner); with a nil supply rule it
// returns Map.Influence unchanged.
func (m *Map) InfluenceConnected(
	board tabletop.Board,
	s *tabletop.State,
	owner OwnerFn,
	supply *SupplyRule,
) map[RegionID]map[string]int {
	return supply.Connected(board, s, m, owner)
}

// reachableCells is a breadth-first search from pid's bases over cells
// pid controls, bounded by the board. A base seeds the search when it
// is in bounds, passable, and not held by another player: an unoccupied
// base is the usual anchor, and a base the player controls is counted
// like any other friendly cell. Every further cell must be in bounds,
// passable, and controlled by pid. Bases outside the board, on
// impassable cells, or held against the player are ignored.
//
// The search never leaves a set the player already controls, so an
// enemy-held or contested choke point ends the branch: nothing beyond
// it is in supply.
func (r *SupplyRule) reachableCells(
	board tabletop.Board,
	pid string,
	bases []tabletop.Pos,
	control map[tabletop.Pos]string,
) map[tabletop.Pos]bool {
	reachable := map[tabletop.Pos]bool{}
	seen := map[tabletop.Pos]bool{}
	queue := make([]tabletop.Pos, 0, len(bases))
	for _, b := range bases {
		if !board.InBounds(b) || !r.passable(b) || seen[b] {
			continue
		}
		if owner := control[b]; owner != "" && owner != pid {
			continue
		}
		seen[b] = true
		if control[b] == pid {
			reachable[b] = true
		}
		queue = append(queue, b)
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, next := range board.Neighbors(cur) {
			if seen[next] || !r.passable(next) {
				continue
			}
			if control[next] != pid {
				continue
			}
			seen[next] = true
			reachable[next] = true
			queue = append(queue, next)
		}
	}
	return reachable
}

// passable applies the rule's Passable predicate, defaulting to "every
// cell is passable" when the rule supplies none.
func (r *SupplyRule) passable(p tabletop.Pos) bool {
	if r.Passable == nil {
		return true
	}
	return r.Passable(p)
}

// controlMap reports, for every occupied cell, the single player who
// owns a strict majority of the units there. Contested cells (two or
// more owners tied for the most units) map to "". Cells holding only
// ownerless units and empty cells are omitted. The tally is independent
// of map iteration order.
func controlMap(s *tabletop.State, owner OwnerFn) map[tabletop.Pos]string {
	if s == nil {
		return map[tabletop.Pos]string{}
	}
	counts := map[tabletop.Pos]map[string]int{}
	for u, p := range s.Positions {
		pid := owner(u)
		if pid == "" {
			continue
		}
		inner, ok := counts[p]
		if !ok {
			inner = map[string]int{}
			counts[p] = inner
		}
		inner[pid]++
	}
	out := make(map[tabletop.Pos]string, len(counts))
	for p, inner := range counts {
		best, bestN, tie := "", 0, false
		for pid, n := range inner {
			switch {
			case n > bestN:
				best, bestN, tie = pid, n, false
			case n == bestN:
				tie = true
			}
		}
		if tie || best == "" {
			continue
		}
		out[p] = best
	}
	return out
}

// cellInfluence counts pid's units in one cell.
func cellInfluence(s *tabletop.State, p tabletop.Pos, pid string, owner OwnerFn) int {
	n := 0
	for _, u := range s.EntitiesAt(p) {
		if owner(u) == pid {
			n++
		}
	}
	return n
}
