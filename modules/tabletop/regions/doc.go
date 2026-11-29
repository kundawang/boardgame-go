// Package regions extends modules/tabletop with named cell groups and
// per-region influence scoring — the primitive missing for area-control
// games (El Grande, Blood Rage, Inis, Risk, Scythe).
//
// A Map is a static partition of a Board into named Regions. Each cell
// belongs to at most one region; not every cell needs to belong to one
// (the "wasteland" between provinces is fine).
//
// Influence is computed on demand from the live tabletop.State plus a
// user-supplied OwnerFn that maps a UnitID to a playerID. Games that
// pair ccg + tabletop can use the ByCCGOwner convenience, which reads
// ccg.Entity.Attrs["owner"].
//
// UnitID and EntityID share the underlying uint64 representation. The
// canonical pairing — a tabletop unit IS a ccg entity placed on the
// board — assumes this; ByCCGOwner formalises the reinterpretation.
//
// Scoring rules: Plurality (single winner per region), TopN
// (configurable points per place), Threshold (above-threshold gets
// payout). Tie-breaks: Split, NoAward, BothAward, Custom.
//
// Supply-scored games (front-line rules where a region counts only when
// it links back to your base) opt in with SupplyRule: give it each
// player's base cells and, optionally, a passable-cell predicate, then
// call SupplyRule.Connected or Map.ScoreAllConnected. Reachability is
// computed on cells through tabletop.Board.Neighbors — square and hex
// boards both work — and only continuous friendly control conducts
// supply. Influence and ScoreAll never consult a SupplyRule, so games
// that do not opt in produce exactly the same output as before.
//
// Out of scope (deferred until a driving game asks): dynamic
// membership, overlapping regions, scoring history.
package regions
