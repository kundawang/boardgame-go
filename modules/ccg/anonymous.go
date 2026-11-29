package ccg

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"sort"
)

// Anonymous zone views
//
// A hidden zone (deck, face-down row, sealed pile) still has to be
// addressable by clients: a player picks which face-down card to turn
// over, and every viewer should see "there are three cards, the chosen
// one is second from the top." The ordinary redacted view already
// preserves that shape, but it does so with the real EntityID, which is
// a stable handle that survives shuffles — an opponent can tag the same
// ID before and after a shuffle and learn that "the card I saw second
// from the top is now on top." That is an identity leak even though the
// card's face never appeared.
//
// Enabling anonymous mode on a zone replaces those handles, for each
// viewer independently, with synthetic EntityIDs derived from:
//
//   - a per-state secret key (AnonymousKey),
//   - the viewer's ID,
//   - the zone's name,
//   - the ordered sequence of that viewer's hidden members in the zone,
//   - the member's position in that sequence.
//
// The derivation is an HMAC, so a client holding an alias cannot invert
// it to a real EntityID without the key (the server can, via
// ResolveAnonymousID). Including the whole hidden sequence is what makes
// the aliases rotate whenever hidden order or membership changes: draw,
// mill, shuffle, a direct swap of Zone.Members, a reveal, or a zone move
// all produce a different sequence, hence different aliases. A card
// cannot be tracked from before such a change to after it.
//
// Public entities and entities legitimately revealed to the viewer
// (Visibility Public, OwnerOnly with Owner == viewer, or RevealedTo)
// keep their real EntityIDs inside an anonymous zone — the old rules
// still apply to cards whose face is already known. Only cards that
// would have been collapsed to a stub are aliased.
//
// Anonymous mode is opt-in and off by default: a State that never calls
// EnableAnonymousZone produces byte-for-byte the same redacted view as
// before. The key and the zone configuration are serialised with the
// State, so a saved match restores the same aliases and cannot leak
// real IDs after a reload; RedactForViewer never copies either into the
// viewer-facing State.

// AnonymousEntityFlag is the high bit set on every synthetic EntityID
// minted by RedactForViewer for an anonymous card. Real IDs minted by
// State.NewEntity / Instantiate start at 1 and are incremented by one,
// so in practice they never reach this namespace; RedactForViewer still
// probes past a collision if one somehow exists.
const AnonymousEntityFlag EntityID = 1 << 63

// ErrAnonymousKeyRequired is returned by EnableAnonymousZone when the
// supplied key is empty. A guessable key would let a client compute the
// alias of a candidate EntityID and thereby recover which cards are
// hidden, defeating the point of anonymous mode.
var ErrAnonymousKeyRequired = errors.New("ccg: anonymous zones require a non-empty key")

// IsAnonymousEntityID reports whether id is one of the synthetic,
// viewer-specific identifiers RedactForViewer emits for a hidden card
// in an anonymous zone. Such an ID is only meaningful to the viewer
// whose redacted state contained it (and to ResolveAnonymousID on the
// authoritative state).
func IsAnonymousEntityID(id EntityID) bool { return id&AnonymousEntityFlag != 0 }

// AnonymousKeyFromSeed derives a 32-byte alias key from a per-match
// secret seed. Games normally have one in core.Ctx.Seed (or can draw
// one from the seeded Random plugin at setup). The seed itself must be
// unguessable: the key's only purpose is to keep a client from
// enumerating candidate EntityIDs and matching aliases.
func AnonymousKeyFromSeed(seed uint64) []byte {
	h := sha256.New()
	h.Write([]byte("ccg-anonymous-key-v1\x00"))
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], seed)
	h.Write(b[:])
	return h.Sum(nil)
}

// EnableAnonymousZone marks zone for anonymous redaction. Hidden members
// of that zone are projected to each viewer as synthetic EntityIDs by
// RedactForViewer instead of being stubbed under their real IDs (see
// the package comment on anonymous views).
//
// key seeds the aliases and must be non-empty; use AnonymousKeyFromSeed
// to derive one from the match seed. Calling again with a different key
// re-keys every anonymous zone (all aliases rotate). Calling with the
// same key is idempotent. The zone need not exist yet: the setting
// applies whenever a zone of that name is present.
//
// The key and the configured zone names are persisted with the State so
// save/reload and replay keep producing the same aliases. They are
// never copied into a RedactForViewer result.
func (s *State) EnableAnonymousZone(zone ZoneName, key []byte) error {
	if len(key) == 0 {
		return ErrAnonymousKeyRequired
	}
	if len(s.AnonymousZones) == 0 || s.AnonymousZones == nil {
		s.AnonymousZones = map[ZoneName]bool{}
	}
	s.AnonymousZones[zone] = true
	if !bytes.Equal(s.AnonymousKey, key) {
		s.AnonymousKey = append([]byte(nil), key...)
	}
	return nil
}

// DisableAnonymousZone removes zone from anonymous mode. Hidden members
// revert to the ordinary {ID, Zone, Visibility} stub shape. It is a
// no-op when the zone was never configured or already disabled. The key
// is retained (other zones may still use it); use ClearAnonymousZones
// to drop both.
func (s *State) DisableAnonymousZone(zone ZoneName) {
	delete(s.AnonymousZones, zone)
}

// ClearAnonymousZones turns anonymous redaction off entirely and
// forgets the key. RedactForViewer output then matches the pre-feature
// behaviour.
func (s *State) ClearAnonymousZones() {
	s.AnonymousZones = nil
	s.AnonymousKey = nil
}

// AnonymousZone reports whether zone is configured for anonymous
// redaction.
func (s *State) AnonymousZone(zone ZoneName) bool {
	return s.AnonymousZones[zone]
}

// ResolveAnonymousID maps a viewer-specific alias back to the real
// EntityID, recomputing the same projection RedactForViewer produced
// for that viewer. It lets a server or move handler translate a
// client's face-down selection without ever putting a real ID on the
// wire. Returns false when alias is not a live alias for that viewer
// (unknown, stale after a shuffle, or for someone else).
//
// The alias takes the hidden order of every anonymous zone into
// account, so a stale alias — one captured before a draw, shuffle, or
// reveal — resolves to false rather than silently selecting whichever
// card now happens to share the position.
func (s *State) ResolveAnonymousID(viewer string, alias EntityID) (EntityID, bool) {
	if !IsAnonymousEntityID(alias) {
		return 0, false
	}
	for real, synthetic := range s.anonymousAliases(viewer) {
		if synthetic == alias {
			return real, true
		}
	}
	return 0, false
}

// anonymousAliases builds the viewer's hidden-EntityID → alias map for
// every configured zone. Nil when anonymous mode is off or the viewer
// sees every member of every configured zone.
func (s *State) anonymousAliases(viewer string) map[EntityID]EntityID {
	if len(s.AnonymousZones) == 0 {
		return nil
	}
	zones := make([]ZoneName, 0, len(s.AnonymousZones))
	for name, on := range s.AnonymousZones {
		if !on {
			continue
		}
		if _, ok := s.Zones[name]; !ok {
			// Configured before the zone was declared; nothing to
			// project yet.
			continue
		}
		zones = append(zones, name)
	}
	if len(zones) == 0 {
		return nil
	}
	// Sorted so aliases never depend on map iteration order.
	sort.Slice(zones, func(i, j int) bool { return zones[i] < zones[j] })

	// used holds every real ID plus every alias minted so far, so a
	// synthetic ID can never collide with a real entity or another
	// alias in the same view.
	used := make(map[EntityID]bool, len(s.Entities))
	for id := range s.Entities {
		used[id] = true
	}

	aliases := map[EntityID]EntityID{}
	for _, name := range zones {
		z := s.Zones[name]
		hidden := make([]EntityID, 0, len(z.Members))
		for _, id := range z.Members {
			e, ok := s.Entities[id]
			if !ok || e.IsVisibleTo(viewer) {
				continue
			}
			hidden = append(hidden, id)
		}
		for pos, id := range hidden {
			alias := s.anonymousAliasID(viewer, name, hidden, pos, used)
			aliases[id] = alias
			used[alias] = true
		}
	}

	// Defensive: a hidden entity whose Entity.Zone names an anonymous
	// zone but that is missing from that zone's Members (an
	// inconsistent state a game can construct directly) must not leak
	// its real ID either. Sort for determinism; append these after the
	// member positions.
	var stragglers []EntityID
	for id, e := range s.Entities {
		if _, done := aliases[id]; done {
			continue
		}
		if e.IsVisibleTo(viewer) {
			continue
		}
		if !s.AnonymousZones[e.Zone] {
			continue
		}
		stragglers = append(stragglers, id)
	}
	sort.Slice(stragglers, func(i, j int) bool { return stragglers[i] < stragglers[j] })
	for i, id := range stragglers {
		e := s.Entities[id]
		z := s.Zones[e.Zone]
		var seq []EntityID
		if z != nil {
			for _, m := range z.Members {
				if me, ok := s.Entities[m]; ok && !me.IsVisibleTo(viewer) {
					seq = append(seq, m)
				}
			}
		}
		seq = append(seq, stragglers...)
		alias := s.anonymousAliasID(viewer, e.Zone, seq, len(seq)-len(stragglers)+i, used)
		aliases[id] = alias
		used[alias] = true
	}

	if len(aliases) == 0 {
		return nil
	}
	return aliases
}

// anonymousAliasID derives one synthetic ID. The message is length
// prefixed so no combination of viewer / zone / IDs can collide with
// another concatenation. When no key is configured (a state assembled
// by hand rather than through EnableAnonymousZone) the hidden sequence
// is left out: the resulting alias still carries no real-EntityID
// information and cannot be inverted, but it will not rotate on a
// reorder. Failing closed on identity is more important than rotation
// for that misconfiguration.
func (s *State) anonymousAliasID(viewer string, zone ZoneName, hidden []EntityID, pos int, used map[EntityID]bool) EntityID {
	for attempt := 0; ; attempt++ {
		mac := hmac.New(sha256.New, s.AnonymousKey)
		msg := make([]byte, 0, 64+len(viewer)+len(zone)+8*len(hidden))
		msg = append(msg, "ccg-anonymous-alias-v1\x00"...)
		msg = appendAliasField(msg, viewer)
		msg = appendAliasField(msg, string(zone))
		if len(s.AnonymousKey) > 0 {
			msg = appendAliasIDs(msg, hidden)
		}
		msg = appendAliasInt(msg, pos)
		msg = appendAliasInt(msg, attempt)
		mac.Write(msg)
		sum := mac.Sum(nil)
		id := EntityID(binary.BigEndian.Uint64(sum[:8])) &^ AnonymousEntityFlag
		id |= AnonymousEntityFlag
		if !used[id] {
			return id
		}
	}
}

func appendAliasField(dst []byte, s string) []byte {
	dst = appendAliasInt(dst, len(s))
	return append(dst, s...)
}

func appendAliasIDs(dst []byte, ids []EntityID) []byte {
	dst = appendAliasInt(dst, len(ids))
	for _, id := range ids {
		dst = appendAliasInt(dst, int(id))
	}
	return dst
}

func appendAliasInt(dst []byte, n int) []byte {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], uint64(n))
	return append(dst, b[:]...)
}
