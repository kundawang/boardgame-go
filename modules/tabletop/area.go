package tabletop

import (
	"errors"
	"sort"
)

// AreaKind enumerates the attack-area shapes the package supports.
type AreaKind int

const (
	// LineShape is a single-file shot from the origin along dir. The
	// area covers the cells at board-distance 1..Length from origin.
	LineShape AreaKind = iota

	// ConeShape widens as it travels: the half-width at distance k is
	// k*Width/Length (floor), so the tip stays narrow and the far edge
	// reaches Width cells to each side. Width <= 0 degenerates to a
	// LineShape of the same Length.
	ConeShape

	// RingShape is the full annulus of cells whose board-distance from
	// origin is in [MinRadius, MaxRadius]. A RingShape has no direction.
	RingShape
)

// Sentinel errors returned by the area constructors and AreaQuery.Cells.
var (
	// ErrInvalidDirection means dir is the zero vector or not a unit
	// step on the board (for SquareBoard one of the 8 king-move
	// offsets, for HexBoard one of the 6 axial offsets).
	ErrInvalidDirection = errors.New("tabletop: area direction must be a unit step")

	// ErrInvalidRadius means a radius is negative, or MaxRadius <
	// MinRadius.
	ErrInvalidRadius = errors.New("tabletop: ring radii invalid")
)

// AreaQuery describes one reusable attack area. Build it with Line,
// Cone, or Ring — the struct is plain JSON-safe data, so a query can be
// stored on game state, marshalled, and replayed. The same query can be
// evaluated repeatedly against any State: results depend only on the
// query, the board, and the positions/blockers seen at call time, so
// repeated calls return identical, stably-ordered output.
//
// The origin cell is never part of the area — the attacker does not
// hit itself.
type AreaQuery struct {
	Kind      AreaKind `json:"kind"`
	Origin    Pos      `json:"origin"`
	Dir       Pos      `json:"dir"`
	Length    int      `json:"length,omitempty"`
	Width     int      `json:"width,omitempty"`
	MinRadius int      `json:"min_radius,omitempty"`
	MaxRadius int      `json:"max_radius,omitempty"`
}

// AreaOption customises an area evaluation. The only option today is
// WithLOS.
type AreaOption func(*areaConfig)

type areaConfig struct {
	blocks func(Pos) bool
}

// WithLOS enables line-of-sight culling. For each candidate cell the
// board.Line path from the origin is walked; the first blocking cell on
// a path is retained — you can always hit what you can see — and cells
// behind it are dropped. Pass nil blocks (or omit the option) to
// retrieve the full geometric area.
func WithLOS(blocks func(Pos) bool) AreaOption {
	return func(c *areaConfig) { c.blocks = blocks }
}

func configFor(opts []AreaOption) areaConfig {
	cfg := areaConfig{}
	for _, o := range opts {
		o(&cfg)
	}
	return cfg
}

// Line builds a single-file area from origin along dir, Length cells
// deep. Length <= 0 yields an empty (but valid) area; a zero or
// non-unit dir yields ErrInvalidDirection.
func Line(board Board, origin, dir Pos, length int) (AreaQuery, error) {
	if err := validateDirection(board, dir); err != nil {
		return AreaQuery{}, err
	}
	return AreaQuery{Kind: LineShape, Origin: origin, Dir: dir, Length: length}, nil
}

// Cone builds a widening area from origin along dir, Length cells deep
// and Width cells to each side at the far edge. Width <= 0 behaves as
// a Line. Length <= 0 yields an empty area; a zero or non-unit dir
// yields ErrInvalidDirection.
func Cone(board Board, origin, dir Pos, length, width int) (AreaQuery, error) {
	if err := validateDirection(board, dir); err != nil {
		return AreaQuery{}, err
	}
	return AreaQuery{
		Kind: ConeShape, Origin: origin, Dir: dir, Length: length, Width: width,
	}, nil
}

// Ring builds an annulus of cells at board-distance [minRadius,
// maxRadius] from origin. minRadius < 1 is treated as 1 (the origin
// itself is never included). Negative radii or maxRadius < minRadius
// are rejected.
func Ring(board Board, origin Pos, minRadius, maxRadius int) (AreaQuery, error) {
	if minRadius < 0 || maxRadius < 0 || maxRadius < minRadius {
		return AreaQuery{}, ErrInvalidRadius
	}
	if minRadius < 1 {
		minRadius = 1
	}
	return AreaQuery{
		Kind: RingShape, Origin: origin, MinRadius: minRadius, MaxRadius: maxRadius,
	}, nil
}

// validateDirection confirms dir is a unit step of board. It does NOT
// require the step to land in bounds — facing a wall or the map edge is
// legal — so it checks geometry rather than calling Neighbors (which
// filters).
func validateDirection(board Board, dir Pos) error {
	if dir == (Pos{}) {
		return ErrInvalidDirection
	}
	switch b := board.(type) {
	case *SquareBoard:
		ax, ay := abs(dir.X), abs(dir.Y)
		if ax > 1 || ay > 1 || ax+ay == 0 {
			return ErrInvalidDirection
		}
	case *HexBoard:
		// The six axial unit steps are exactly the hex-1 ring: the hex
		// distance from the origin to dir must be 1.
		if b.Distance(Pos{}, dir) != 1 {
			return ErrInvalidDirection
		}
	default:
		// Board-agnostic fallback for custom geometries: dir must be a
		// single neighbor step.
		if board.Distance(Pos{}, dir) != 1 {
			return ErrInvalidDirection
		}
	}
	return nil
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// Cells returns the in-bounds cells covered by q on board. The slice is
// stably ordered by ascending board-distance from the origin (the
// natural "depth" order), then X, then Y. The origin is never
// included.
func (q AreaQuery) Cells(board Board) ([]Pos, error) {
	switch q.Kind {
	case LineShape:
		if err := validateDirection(board, q.Dir); err != nil {
			return nil, err
		}
		if q.Length <= 0 {
			return nil, nil
		}
		return orientedCells(board, q.Origin, q.Dir, q.Length, 0), nil
	case ConeShape:
		if err := validateDirection(board, q.Dir); err != nil {
			return nil, err
		}
		if q.Length <= 0 {
			return nil, nil
		}
		width := q.Width
		if width < 0 {
			width = 0
		}
		return orientedCells(board, q.Origin, q.Dir, q.Length, width), nil
	case RingShape:
		if q.MinRadius < 0 || q.MaxRadius < 0 || q.MaxRadius < q.MinRadius {
			return nil, ErrInvalidRadius
		}
		minR := q.MinRadius
		if minR < 1 {
			minR = 1
		}
		return ringCells(board, q.Origin, minR, q.MaxRadius), nil
	default:
		return nil, errors.New("tabletop: unknown area kind")
	}
}

// AreaHit pairs a covered cell with the units currently standing on
// it. Empty cells still appear (with Units == nil) when they belong to
// the area, so callers can render the template even before anyone
// occupies it.
type AreaHit struct {
	Pos   Pos
	Units []UnitID
}

// Area evaluates q against the spatial state and returns one AreaHit
// per covered cell, in the same stable order as q.Cells. Units within a
// cell are sorted by UnitID ascending; multiple units stacked on one
// cell are all returned on the single hit for that cell.
//
// WithLOS prunes cells hidden behind a blocking cell (the blocking
// cell itself is kept). The origin is never hit, so an attacker
// standing on the origin cannot damage itself regardless of stacking.
func (s *State) Area(board Board, q AreaQuery, opts ...AreaOption) ([]AreaHit, error) {
	cells, err := q.Cells(board)
	if err != nil {
		return nil, err
	}
	cfg := configFor(opts)
	if cfg.blocks != nil {
		cells = cullByLOS(board, q.Origin, cells, cfg.blocks)
	}
	out := make([]AreaHit, 0, len(cells))
	for _, p := range cells {
		out = append(out, AreaHit{Pos: p, Units: s.EntitiesAt(p)})
	}
	return out, nil
}

// LineArea is the convenience wrapper for the Line shape: builds the
// query and evaluates it in one call.
func (s *State) LineArea(board Board, origin, dir Pos, length int, opts ...AreaOption) ([]AreaHit, error) {
	q, err := Line(board, origin, dir, length)
	if err != nil {
		return nil, err
	}
	return s.Area(board, q, opts...)
}

// ConeArea is the convenience wrapper for the Cone shape.
func (s *State) ConeArea(board Board, origin, dir Pos, length, width int, opts ...AreaOption) ([]AreaHit, error) {
	q, err := Cone(board, origin, dir, length, width)
	if err != nil {
		return nil, err
	}
	return s.Area(board, q, opts...)
}

// RingArea is the convenience wrapper for the Ring shape.
func (s *State) RingArea(board Board, origin Pos, minRadius, maxRadius int, opts ...AreaOption) ([]AreaHit, error) {
	q, err := Ring(board, origin, minRadius, maxRadius)
	if err != nil {
		return nil, err
	}
	return s.Area(board, q, opts...)
}

// orientedCells walks the board in BFS rings from origin and keeps the
// cells at distance 1..length that fall inside the oriented wedge
// described by dir and width. width == 0 gives a single-file line. BFS
// + distance filtering works identically on square (Chebyshev) and
// axial hex boards and naturally clips at the map edge.
func orientedCells(board Board, origin, dir Pos, length, width int) []Pos {
	seen := map[Pos]bool{origin: true}
	frontier := []Pos{origin}
	out := make([]Pos, 0)
	for dist := 1; dist <= length; dist++ {
		next := make([]Pos, 0)
		for _, p := range frontier {
			for _, n := range board.Neighbors(p) {
				if seen[n] {
					continue
				}
				seen[n] = true
				next = append(next, n)
			}
		}
		frontier = next
		half := 0
		if width > 0 {
			// Floor of width*dist/length: the wedge reaches its full
			// Width only at the far edge and never widens past dist.
			half = width * dist / length
			if half > dist {
				half = dist
			}
		}
		for _, p := range next {
			if board.Distance(origin, p) != dist {
				continue
			}
			// forward > 0 excludes the rear hemisphere: the cross
			// product alone is zero on the opposite axis too, so a
			// west-facing cell would otherwise join an eastward line.
			if forward(board, dir, origin, p) > 0 &&
				lateral(board, dir, origin, p) <= half {
				out = append(out, p)
			}
		}
	}
	sortCells(board, origin, out)
	return out
}

// ringCells returns the in-bounds cells at board-distance
// [minRadius, maxRadius] from origin, via the same BFS ring walk used
// by orientedCells so both board types share one traversal.
func ringCells(board Board, origin Pos, minRadius, maxRadius int) []Pos {
	seen := map[Pos]bool{origin: true}
	frontier := []Pos{origin}
	out := make([]Pos, 0)
	for dist := 1; dist <= maxRadius; dist++ {
		next := make([]Pos, 0)
		for _, p := range frontier {
			for _, n := range board.Neighbors(p) {
				if seen[n] {
					continue
				}
				seen[n] = true
				next = append(next, n)
			}
		}
		frontier = next
		if dist >= minRadius {
			for _, p := range next {
				if board.Distance(origin, p) == dist {
					out = append(out, p)
				}
			}
		}
	}
	sortCells(board, origin, out)
	return out
}

// forward is the dot product of the origin→p vector with the axis
// vector dir, in board-native integer coordinates. Positive means p is
// in the forward hemisphere of dir; zero is perpendicular/behind and
// excluded so a wedge never wraps around the origin.
//
// On hex boards both vectors are lifted to cube coordinates (cube
// y = -x - z) first; the cube dot expands to
// dq*(2*dx+dy) + dr*(dx+2*dy), which stays integral.
func forward(board Board, dir, origin, p Pos) int {
	dx := p.X - origin.X
	dy := p.Y - origin.Y
	switch board.(type) {
	case *HexBoard:
		// Cube dot product of dir and (dx, dy), kept integer.
		return dir.X*(2*dx+dy) + dir.Y*(dx+2*dy)
	default:
		return dir.X*dx + dir.Y*dy
	}
}

// lateral measures the integer "sideways" distance of p relative to
// the axis origin→dir, in board-native units, so that lateral == 0 is
// exactly the central ray and equal values form the symmetric side
// bands of a cone. Square boards use the 2D cross-product magnitude
// (axis steps are unit king-move vectors); hex boards use the
// cube-coordinate cross product, which for axial inputs simplifies to
// |dr*dx - dq*dy| and already equals the hex band index.
func lateral(board Board, dir, origin, p Pos) int {
	dx := p.X - origin.X
	dy := p.Y - origin.Y
	cross := dir.Y*dx - dir.X*dy
	if cross < 0 {
		cross = -cross
	}
	return cross
}

// cullByLOS drops every cell whose board.Line path from origin crosses
// a blocking cell before reaching it. The blocking cell itself is
// retained: a target in cover is hittable, targets behind it are not.
func cullByLOS(board Board, origin Pos, cells []Pos, blocks func(Pos) bool) []Pos {
	out := make([]Pos, 0, len(cells))
	for _, target := range cells {
		path := board.Line(origin, target)
		blocked := false
		// Endpoints excluded — origin is the attacker, target is the
		// cell under test. len <= 2 means the cells are adjacent (or
		// identical): there are no intermediates to block the path.
		if len(path) > 2 {
			for _, mid := range path[1 : len(path)-1] {
				if blocks(mid) {
					blocked = true
					break
				}
			}
		}
		if !blocked {
			out = append(out, target)
		}
	}
	return out
}

// sortCells orders cells deterministically by board-distance from the
// origin first (the natural "depth" order), then X, then Y.
func sortCells(board Board, origin Pos, cells []Pos) {
	sort.Slice(cells, func(i, j int) bool {
		di := board.Distance(origin, cells[i])
		dj := board.Distance(origin, cells[j])
		if di != dj {
			return di < dj
		}
		if cells[i].X != cells[j].X {
			return cells[i].X < cells[j].X
		}
		return cells[i].Y < cells[j].Y
	})
}
