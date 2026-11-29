package modulebridge

import (
	"testing"

	"github.com/tjcran/boardgame-go/modules/ccg"
	"github.com/tjcran/boardgame-go/modules/tabletop"
)

// TestRegionsScoreAllSupply mirrors the in-Go corridor test over the
// wire: a three-region strip, alice's far unit cut off by bob on the
// middle region. score_all counts both alice regions; score_all_supply
// drops the far one. With no supply argument the op is score_all.
func TestRegionsScoreAllSupply(t *testing.T) {
	mods := fixtureModules(t)
	callOp(t, mods, "regions", "new_map", map[string]any{
		"regions": []any{
			map[string]any{"id": "a", "cells": []any{[]any{0, 0}, []any{0, 1}}},
			map[string]any{"id": "b", "cells": []any{[]any{1, 0}, []any{1, 1}}},
			map[string]any{"id": "c", "cells": []any{[]any{2, 0}, []any{2, 1}}},
		},
	})
	ts := mods["tabletop"].(*tabletopState)
	ts.Board = tabletop.NewSquareBoard(3, 2)
	cs := mods["ccg"].(*ccg.State)
	far := cs.NewEntity("unit", "", map[string]any{"owner": "alice"})
	near := cs.NewEntity("unit", "", map[string]any{"owner": "alice"})
	block := cs.NewEntity("unit", "", map[string]any{"owner": "bob"})
	ts.Space.Place(tabletop.UnitID(far), tabletop.Pos{X: 2, Y: 0})
	ts.Space.Place(tabletop.UnitID(near), tabletop.Pos{X: 0, Y: 0})
	ts.Space.Place(tabletop.UnitID(block), tabletop.Pos{X: 1, Y: 0})

	rule := map[string]any{
		"kind": "plurality", "perPlace": []any{int64(1)}, "tieBreak": "split",
	}
	plain := callOp(t, mods, "regions", "score_all", map[string]any{"rule": rule}).(map[string]any)
	if plain["alice"] != int64(2) {
		t.Fatalf("score_all alice = %v, want 2 (a and c)", plain["alice"])
	}

	supplyArgs := map[string]any{
		"rule": rule,
		"supply": map[string]any{"bases": map[string]any{
			"alice": []any{[]any{0, 0}},
			"bob":   []any{[]any{1, 0}},
		}},
	}
	cut := callOp(t, mods, "regions", "score_all_supply", supplyArgs).(map[string]any)
	if cut["alice"] != int64(1) {
		t.Fatalf("score_all_supply alice = %v, want 1 (a only)", cut["alice"])
	}

	// No supply argument is the old behaviour, exactly.
	off := callOp(t, mods, "regions", "score_all_supply", map[string]any{"rule": rule}).(map[string]any)
	for pid, want := range plain {
		if off[pid] != want {
			t.Errorf("score_all_supply without supply, %s = %v, want %v", pid, off[pid], want)
		}
	}

	// An impassable wall on the corridor also cuts the far region.
	callOp(t, mods, "tabletop", "tag_terrain", map[string]any{
		"x": int64(1), "y": int64(0), "tag": tabletop.TerrainTagImpassable,
	})
	ts.Space.Remove(tabletop.UnitID(block))
	walled := callOp(t, mods, "regions", "score_all_supply", map[string]any{
		"rule": rule,
		"supply": map[string]any{"bases": map[string]any{
			"alice": []any{[]any{0, 0}},
		}},
	}).(map[string]any)
	if walled["alice"] != int64(1) {
		t.Errorf("score_all_supply over an impassable wall = %v, want 1", walled["alice"])
	}
}
