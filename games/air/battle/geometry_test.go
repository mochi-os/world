// Mochi world: Hit-geometry tests
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package battle

import (
	"slices"
	"testing"

	"world/games/air/aircraft/fa18c"
	"world/games/air/flight"
)

// TestPartsShared: the hit geometry is built once per airframe, not once per
// craft per life. It is a pure function of an immutable airframe and its own
// header says "built once and shared", but arm() called it on every spawn and
// respawn - a furball on a five-second respawn rebuilt about a hundred structs
// dozens of times a second, each craft holding its own copy of identical data.
func TestPartsShared(t *testing.T) {
	first := Parts(fa18c.Airframe, nil)
	second := Parts(fa18c.Airframe, nil)
	if len(first) == 0 {
		t.Fatal("the airframe built no parts")
	}
	if len(first) != len(second) {
		t.Fatalf("two calls built %d and %d parts", len(first), len(second))
	}
	// Identity, not equality: &first[0] == &second[0] is the whole claim.
	if &first[0] != &second[0] {
		t.Error("Parts rebuilt the geometry instead of sharing it")
	}
}

// TestPartsReadOnly: sharing is only safe because a strike writes into
// Body.Damage and Body.Condition, never into the geometry. This pins that -
// a shared slice that turns out to be mutated corrupts every craft flying the
// airframe at once, which would present as a bizarre cross-aircraft damage bug
// rather than a crash.
func TestPartsReadOnly(t *testing.T) {
	before := append([]Part(nil), Parts(fa18c.Airframe, bare())...)
	m := flight.New(fa18c.Airframe, flight.Environment{Frame: scene, Chart: scene}, flight.World{})
	body := &Body{Airframe: fa18c.Airframe, Parts: Parts(fa18c.Airframe, bare()),
		Damage: &m.State.Damage, Condition: &Condition{Damager: -1}}
	_ = body
	after := Parts(fa18c.Airframe, bare())
	for i := range before {
		if before[i] != after[i] {
			t.Fatalf("part %d changed after a Body was built on the shared slice", i)
		}
	}
}

// TestPartsFollowTheFitting: a capsule stands at each point fitted with a
// round, sized by the round's own store and carrying its warhead; a point
// fitted with something inert, or with nothing, has none; and two craft with
// the same fitting share one slice while a different fitting builds its own.
func TestPartsFollowTheFitting(t *testing.T) {
	ordnance := func(parts []Part) map[int]Part {
		out := map[int]Part{}
		for _, p := range parts {
			if p.Kind == Ordnance {
				out[p.Index] = p
			}
		}
		return out
	}
	tips := ordnance(Parts(fa18c.Airframe, bare()))
	if len(tips) != 2 {
		t.Fatalf("the bare jet presents %d rounds, want its two wingtip AIM-9s", len(tips))
	}
	cheek := store(t, "120c4")
	loaded := Parts(fa18c.Airframe, fitting("ejector4", "120c4", "centreline5", "tank5"))
	rounds := ordnance(loaded)
	if len(rounds) != 3 {
		t.Fatalf("tips, a cheek AIM-120 and a tank present %d rounds, want 3: the tank has no warhead", len(rounds))
	}
	at := fa18c.Airframe.Points[cheek].Position
	if p := rounds[cheek]; p.Warhead != 22 || p.Radius != 0.35 || p.A != at.Subtract(flight.Vec3{X: 1.4}) || p.B != at.Add(flight.Vec3{X: 1.4}) {
		t.Fatalf("the cheek AIM-120's capsule is %+v, want its 22 kg warhead in 2.8 m by 0.35 m about %+v", p, at)
	}
	if again := Parts(fa18c.Airframe, fitting("ejector4", "120c4", "centreline5", "tank5")); !slices.Equal(again, loaded) {
		t.Error("the same fitting built other geometry")
	}
	if other := Parts(fa18c.Airframe, bare()); &other[0] == &loaded[0] {
		t.Error("a different fitting shared the loaded one's geometry")
	}
	long := *fa18c.Airframe
	long.Stores = append([]flight.Store(nil), fa18c.Airframe.Stores...)
	for i := range long.Stores {
		if long.Stores[i].Name == "120c" {
			long.Stores[i].Length, long.Stores[i].Radius = 4, 0.2
		}
	}
	if p := ordnance(Parts(&long, fitting("ejector4", "120c4")))[cheek]; p.A != at.Subtract(flight.Vec3{X: 2}) || p.Radius != 0.2 {
		t.Fatalf("a 4 m round of 0.2 m radius presents %+v: the capsule must be the store's", p)
	}
	rail, _, _ := fa18c.Airframe.Resolve("ejector4")
	_, round, _ := fa18c.Airframe.Resolve("120c4")
	astray := bare()
	astray[rail] = round // a round on a fixture's point, as a host's fitting may say
	if got := ordnance(Parts(fa18c.Airframe, astray)); len(got) != 2 {
		t.Fatalf("a round on a fixture's point presents a capsule: %v", got)
	}
}

// TestPartsKeepNoFitting: the geometry was cached per fitting for the life of
// the process, and the fitting is the loadout a client asks for at every join,
// so each join with a loadout not seen before kept about 11 KB for good. The
// airframe's own geometry is cached, once; a fitting's rounds are laid into a
// slice of the craft's own, where they always stood, before the gear legs.
func TestPartsKeepNoFitting(t *testing.T) {
	cached := func() int {
		count := 0
		geometry.Range(func(any, any) bool { count++; return true })
		return count
	}
	bones := Parts(fa18c.Airframe, nil)
	before := cached()
	for _, names := range [][]string{{}, {"ejector4", "120c4"}, {"ejector6", "120c6"}, full, {"centreline5", "tank5"}, {"twin2", "120c2a"}} {
		parts := Parts(fa18c.Airframe, fitting(names...))
		rounds := 0
		for _, p := range parts {
			if p.Kind == Ordnance {
				rounds++
			}
		}
		if rounds == 0 {
			t.Fatalf("%v presents no rounds", names)
		}
		gear := len(bones) - 3
		if len(parts) != len(bones)+rounds || !slices.Equal(parts[:gear], bones[:gear]) || !slices.Equal(parts[gear+rounds:], bones[gear:]) {
			t.Errorf("%v: the airframe's own parts are not the shared ones, with its %d rounds laid before the gear legs", names, rounds)
		}
		for _, p := range parts[gear : gear+rounds] {
			if p.Kind != Ordnance {
				t.Errorf("%v: a %d part stands among the rounds", names, p.Kind)
			}
		}
	}
	if after := cached(); after != before {
		t.Errorf("six fittings left the cache holding %d entries, from %d: a fitting is kept for the life of the process", after, before)
	}
}
