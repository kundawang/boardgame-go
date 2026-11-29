package tabletop

import (
	"encoding/json"
	"sort"
)

// VisionSource is one friendly unit's contribution to a player's sight:
// the cell the unit stands on and how far — in board distance — it can
// see. A player's current view is the union of every friendly source's
// view.
//
// Sources are supplied by the game, not looked up from State: the
// library does not know which units belong to which player. Pair this
// with State.PositionOf (or a ccg owner attribute) to build the slice.
type VisionSource struct {
	Pos    Pos
	Radius int
}

// Vision is one player's fog-of-war memory. Visible is replaced every
// time Update runs; Explored is the union of every Visible set the
// player has ever had and therefore never shrinks. Cells that drop out
// of sight (a unit walks away, a wall goes up) stay Explored — that is
// the difference between "I saw that earlier" and "I can see it now".
//
// A Vision is game state: keep one per player on G, call Update at the
// start of that player's turn (or after every move), and render
// Explored cells dimmed / enemies only in Visible cells. Vision is not
// safe for concurrent use, matching State and TerrainMap.
//
// The zero value is usable: nil Visible/Explored maps read as empty,
// and Update initialises them.
type Vision struct {
	// Visible is the set of in-bounds cells the player currently sees.
	Visible map[Pos]bool `json:"-"`
	// Explored is every cell the player has ever seen. It only grows.
	Explored map[Pos]bool `json:"-"`
}

// NewVision returns an empty Vision with initialised cell sets.
func NewVision() *Vision {
	return &Vision{
		Visible:  map[Pos]bool{},
		Explored: map[Pos]bool{},
	}
}

// Update recomputes the player's current view from the given sources and
// terrain, replacing Visible. Every newly visible cell is also added to
// Explored, which keeps cells seen on earlier turns.
//
// A cell is visible when it is in bounds, within a source's radius as
// measured by Board.Distance, and LineOfSight is clear from that source
// to the cell. Both SquareBoard and HexBoard therefore use the package's
// existing line and blocking semantics. Blocking cells themselves are
// visible (LineOfSight ignores the target endpoint); cells behind them
// are not, unless another source or another line around the obstacle
// sees them. Sources that are out of bounds or have a negative radius
// contribute nothing. Nil blocks means "nothing blocks sight".
func (v *Vision) Update(b Board, sources []VisionSource, blocks func(Pos) bool) {
	visible := computeVisible(b, sources, blocks)
	if v.Visible == nil {
		v.Visible = make(map[Pos]bool, len(visible))
	} else {
		for p := range v.Visible {
			delete(v.Visible, p)
		}
	}
	if v.Explored == nil {
		v.Explored = make(map[Pos]bool, len(visible))
	}
	for p := range visible {
		v.Visible[p] = true
		v.Explored[p] = true
	}
}

// UpdateFromState recomputes the view from every unit in s for which
// friendly reports true, all sharing the same radius. It is the common
// case behind Update: build sources from the live State, merge their
// sightlines, accumulate into Explored. A nil friendly predicate
// contributes no sources (an empty view), which is the safe default for
// a player who controls nothing on the board.
func (v *Vision) UpdateFromState(b Board, s *State, radius int, friendly func(UnitID) bool, blocks func(Pos) bool) {
	v.Update(b, SourcesFromState(s, radius, friendly), blocks)
}

// SourcesFromState collects one VisionSource per unit in s whose
// friendly predicate reports true, ordered by UnitID for deterministic
// replay. A nil State or nil predicate yields no sources.
func SourcesFromState(s *State, radius int, friendly func(UnitID) bool) []VisionSource {
	if s == nil || friendly == nil {
		return nil
	}
	units := make([]UnitID, 0, len(s.Positions))
	for unit := range s.Positions {
		if friendly(unit) {
			units = append(units, unit)
		}
	}
	sort.Slice(units, func(i, j int) bool { return units[i] < units[j] })
	out := make([]VisionSource, 0, len(units))
	for _, unit := range units {
		out = append(out, VisionSource{Pos: s.Positions[unit], Radius: radius})
	}
	return out
}

// VisibleFrom returns the sorted set of cells visible from any of the
// given sources, without touching a Vision. It is the pure half of
// Update: useful for previews ("what would this unit see from here?")
// and for tests. The result is ordered by (X, Y) for replay stability.
func VisibleFrom(b Board, sources []VisionSource, blocks func(Pos) bool) []Pos {
	return sortedPositions(computeVisible(b, sources, blocks))
}

// IsVisible reports whether p is in the player's current view.
func (v *Vision) IsVisible(p Pos) bool {
	return v != nil && v.Visible[p]
}

// IsExplored reports whether p has ever been in the player's view.
func (v *Vision) IsExplored(p Pos) bool {
	return v != nil && v.Explored[p]
}

// VisibleCells returns the currently visible cells sorted by (X, Y).
func (v *Vision) VisibleCells() []Pos {
	if v == nil {
		return nil
	}
	return sortedPositions(v.Visible)
}

// ExploredCells returns every explored cell sorted by (X, Y).
func (v *Vision) ExploredCells() []Pos {
	if v == nil {
		return nil
	}
	return sortedPositions(v.Explored)
}

// RedactForViewer returns a copy of s holding only the units the player
// is allowed to know about: every friendly unit (whose predicate reports
// true) plus enemy units standing in a currently visible cell. Enemy
// units in explored-but-now-hidden cells are omitted, so their current
// positions never reach the viewer — explored cells remember the terrain,
// not who is standing there now. A nil friendly predicate treats every
// unit as an enemy. The result is a fresh State; s is untouched.
func (v *Vision) RedactForViewer(s *State, friendly func(UnitID) bool) *State {
	out := NewState()
	if s == nil {
		return out
	}
	for unit, p := range s.Positions {
		if (friendly != nil && friendly(unit)) || v.IsVisible(p) {
			out.Place(unit, p)
		}
	}
	return out
}

// computeVisible unions the view of every source into a cell set.
func computeVisible(b Board, sources []VisionSource, blocks func(Pos) bool) map[Pos]bool {
	out := map[Pos]bool{}
	if b == nil {
		return out
	}
	for _, src := range sources {
		if src.Radius < 0 || !b.InBounds(src.Pos) {
			continue
		}
		addVisibleFrom(b, src, blocks, out)
	}
	return out
}

// addVisibleFrom walks every cell within src.Radius of src.Pos — a
// geometric BFS over Board.Neighbors, which never stops at blockers —
// and marks each cell whose line of sight to the source is clear.
func addVisibleFrom(b Board, src VisionSource, blocks func(Pos) bool, out map[Pos]bool) {
	seen := map[Pos]bool{src.Pos: true}
	queue := []Pos{src.Pos}
	for i := 0; i < len(queue); i++ {
		cur := queue[i]
		if LineOfSight(b, src.Pos, cur, blocks) {
			out[cur] = true
		}
		for _, n := range b.Neighbors(cur) {
			if seen[n] {
				continue
			}
			if b.Distance(src.Pos, n) > src.Radius {
				continue
			}
			seen[n] = true
			queue = append(queue, n)
		}
	}
}

// sortedPositions returns the true members of set ordered by (X, Y).
// The slice is always non-nil so JSON encodes an empty set as [].
func sortedPositions(set map[Pos]bool) []Pos {
	out := make([]Pos, 0, len(set))
	for p, ok := range set {
		if ok {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].X != out[j].X {
			return out[i].X < out[j].X
		}
		return out[i].Y < out[j].Y
	})
	return out
}

// posSet converts a position slice into a set, ignoring duplicates.
func posSet(ps []Pos) map[Pos]bool {
	set := make(map[Pos]bool, len(ps))
	for _, p := range ps {
		set[p] = true
	}
	return set
}

// visionJSON is the on-wire shape of a Vision. Cell sets are sorted
// slices rather than map[Pos]… because encoding/json cannot use a struct
// as a map key. Sorting the cells makes the encoding byte-identical for
// identical sets regardless of Go map iteration order, so persisted
// state and replay digests stay stable.
type visionJSON struct {
	Visible  []Pos `json:"visible"`
	Explored []Pos `json:"explored"`
}

// MarshalJSON encodes the cell sets as sorted position arrays.
func (v Vision) MarshalJSON() ([]byte, error) {
	return json.Marshal(visionJSON{
		Visible:  v.VisibleCells(),
		Explored: v.ExploredCells(),
	})
}

// UnmarshalJSON restores both cell sets from the arrays written by
// MarshalJSON.
func (v *Vision) UnmarshalJSON(data []byte) error {
	var j visionJSON
	if err := json.Unmarshal(data, &j); err != nil {
		return err
	}
	v.Visible = posSet(j.Visible)
	v.Explored = posSet(j.Explored)
	return nil
}
