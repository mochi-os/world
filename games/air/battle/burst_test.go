// Mochi world: Battle bomb burst tests
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package battle

import (
	"math"
	"testing"

	"world/games/air/flight"
)

// cloud is a BLU-111's burst at the origin, its nose along axis, in sea-level
// air: on the ground, or on a jet in the air.
func cloud(surface bool, axis flight.Vec3) Cloud {
	return Cloud{Axis: axis, Up: flight.Vec3{Y: 1}, Surface: surface, Density: 1.225, Store: "blu111", Number: 1}
}

// felt spreads a fresh cloud past a fresh jet at a point, a tick at a time
// until the cloud is spent, and reports whether the blast killed it, the
// fragment strikes it took and the cloud's age at the first of them (-1 none).
// The jet holds its place, but meets the fragments at its velocity.
func felt(c Cloud, at, velocity flight.Vec3, seed uint64) (bool, int, float64) {
	body, m := target()
	kill, hits, first := false, 0, -1.0
	for {
		k, events, _ := Reach(&c, at, m.State.Attitude, velocity, body, 1.0/60, seed, 1)
		kill = kill || k
		for _, e := range events {
			if e.Kind == "hit" {
				hits += e.Count
				if first < 0 {
					first = c.Age
				}
			}
		}
		if !Spread(&c, 1.0/60) {
			return kill, hits, first
		}
	}
}

// tally is the strikes a jet at a point takes from twenty bursts, each on its
// own seed.
func tally(c Cloud, at, velocity flight.Vec3) int {
	total := 0
	for seed := uint64(1); seed <= 20; seed++ {
		_, hits, _ := felt(c, at, velocity, seed)
		total += hits
	}
	return total
}

// TestBurstBlast (#33): the blast is a certain kill inside the AIM-9M's lethal
// radius scaled by the cube root of the charge, a surface burst's reflected
// off the ground acting as more charge, on the burst's first step alone.
func TestBurstBlast(t *testing.T) {
	side := flight.Vec3{X: 1}
	if kill, _, _ := felt(cloud(true, side), flight.Vec3{Y: 13}, flight.Vec3{}, 1); !kill {
		t.Error("a jet 13 m above a surface burst lived through its blast")
	}
	if kill, _, _ := felt(cloud(false, side), flight.Vec3{Y: 13}, flight.Vec3{}, 1); kill {
		t.Error("a burst in the air killed a jet 13 m away: its blast reflects off nothing")
	}
	if kill, _, _ := felt(cloud(true, side), flight.Vec3{Y: 16}, flight.Vec3{}, 1); kill {
		t.Error("a jet 16 m above a surface burst was killed by its blast")
	}
	late := cloud(true, side)
	late.Age = 0.1
	body, m := target()
	if kill, _, _ := Reach(&late, flight.Vec3{Y: 5}, m.State.Attitude, flight.Vec3{}, body, 1.0/60, 1, 1); kill {
		t.Error("a jet flying into a burst a tenth of a second old was killed by its blast")
	}
}

// TestBurstFragmentsByRange: a burst's fragments strike a jet less the further
// it is, and none past the heaviest's reach; they arrive with their shell, not
// at the burst.
func TestBurstFragmentsByRange(t *testing.T) {
	side := flight.Vec3{X: 1} // the jets above it are in its side spray
	near, middle, far := tally(cloud(true, side), flight.Vec3{Y: 60}, flight.Vec3{}), tally(cloud(true, side), flight.Vec3{Y: 150}, flight.Vec3{}), tally(cloud(true, side), flight.Vec3{Y: 800}, flight.Vec3{})
	if near <= middle || middle == 0 || far != 0 {
		t.Errorf("strikes in twenty bursts at 60, 150 and 800 m: %d, %d, %d", near, middle, far)
	}
	earliest := math.Inf(1)
	for seed := uint64(1); seed <= 20; seed++ {
		if _, _, first := felt(cloud(true, side), flight.Vec3{Y: 100}, flight.Vec3{}, seed); first >= 0 {
			earliest = math.Min(earliest, first)
		}
	}
	if earliest < 0.055 || math.IsInf(earliest, 1) {
		t.Errorf("fragments first struck a jet 100 m away %.3f s after the burst: the fastest reach it after some 0.06 s", earliest)
	}
	// Between two ranges inside the reach of the same classes, the fragments
	// thin as the square of the range: (230/160)² is 2.07.
	inner, outer := 0, 0
	for seed := uint64(1); seed <= 400; seed++ {
		_, near, _ := felt(cloud(true, side), flight.Vec3{Y: 160}, flight.Vec3{}, seed)
		_, far, _ := felt(cloud(true, side), flight.Vec3{Y: 230}, flight.Vec3{}, seed)
		inner, outer = inner+near, outer+far
	}
	if outer == 0 || float64(inner)/float64(outer) < 1.75 {
		t.Errorf("strikes in 400 bursts at 160 m %d, at 230 m %d: they thin as the square of the range", inner, outer)
	}
}

// TestBurstOutrun: a jet flying away from a burst takes only the fragments
// fast enough to catch it, each striking with its speed past the jet: the
// light ones, most of the burst, have slowed below it 100 m out.
func TestBurstOutrun(t *testing.T) {
	side := flight.Vec3{X: 1}
	still, fleeing := tally(cloud(true, side), flight.Vec3{Y: 100}, flight.Vec3{}), tally(cloud(true, side), flight.Vec3{Y: 100}, flight.Vec3{Y: 300})
	if fleeing*2 > still || still == 0 {
		t.Errorf("strikes in twenty bursts 100 m away: %d held still, %d climbing away at 300 m/s", still, fleeing)
	}
}

// TestBurstSpray: most of a cased bomb's fragments go out sideways, and a
// surface burst's downward half goes into the ground.
func TestBurstSpray(t *testing.T) {
	nose := flight.Vec3{X: 1}
	ahead, beside := tally(cloud(false, nose), flight.Vec3{X: 100}, flight.Vec3{}), tally(cloud(false, nose), flight.Vec3{Y: 100}, flight.Vec3{})
	if beside <= 2*ahead {
		t.Errorf("strikes at 100 m off the nose %d, beside it %d: the side spray carries most", ahead, beside)
	}
	if under := tally(cloud(true, nose), flight.Vec3{Y: -100}, flight.Vec3{}); under != 0 {
		t.Errorf("a surface burst struck a point under it %d times", under)
	}
	if under := tally(cloud(false, nose), flight.Vec3{Y: -100}, flight.Vec3{}); under == 0 {
		t.Error("a burst in the air struck nothing under it")
	}
}

// TestBurstSpent: a cloud spreads until its last fragments are spent, well
// inside lasting.
func TestBurstSpent(t *testing.T) {
	c := cloud(true, flight.Vec3{X: 1})
	if !Spread(&c, 0.1) {
		t.Fatal("a fresh burst was spent at once")
	}
	for Spread(&c, 0.1) {
	}
	if c.Age >= lasting || c.Age < 1 {
		t.Errorf("the cloud was spent at %.1f s", c.Age)
	}
	if unknown := (Cloud{Store: "nothing"}); Spread(&unknown, 0.1) {
		t.Error("a cloud of a store with no fragments spread")
	}
}

// TestBombDanger: the danger range of a BLU-111's burst, where its side spray
// strikes a jet seldom enough, is some 250 m at sea level, and longer in thin
// air, where its fragments slow less.
func TestBombDanger(t *testing.T) {
	sea, thin := Danger("blu111", 1.225), Danger("blu111", 0.9)
	if sea < 200 || sea > 320 || thin <= sea {
		t.Errorf("the BLU-111's danger range %.0f m at sea level, %.0f m in thin air", sea, thin)
	}
	if none := Danger("nothing", 1.225); none != 0 {
		t.Errorf("a store with no fragments endangers %.0f m", none)
	}
}

// TestBombEscapeThinAir: the aiming keeps a jet beyond the danger range in the
// air where the bomb bursts, longer over high ground.
func TestBombEscapeThinAir(t *testing.T) {
	point, store := 0, 0
	escaped := func(height, ground float64) float64 {
		m := bomber(t, ground+height, 250, flight.World{Sea: 0})
		point, store, _ = m.Airframe.Resolve("blu1112")
		b, ok := Predict(m, point, store, Fuzing("nose", "instant"), Level(ground))
		if !ok {
			t.Fatal("no prediction")
		}
		clear, _ := Escape(m, b, Level(ground))
		return clear
	}
	if sea, high := escaped(300, 0), escaped(300, 3000); high > sea-20 {
		t.Errorf("released 300 m over the sea the jet clears by %.0f m, over ground 3,000 m high by %.0f m", sea, high)
	}
}

// TestBombSmash: a falling bomb that strikes a jet smashes what it meets and
// meets the jet there in the air, bursting after its fuze's delay if armed and
// falling dead if not.
func TestBombSmash(t *testing.T) {
	for _, armed := range []bool{false, true} {
		b := dropped(t, bomber(t, 3000, 250, flight.World{Sea: 0}), Fuzing("nose", "instant"))
		if armed {
			b.Age = Arming + 1
		}
		body, _ := target()
		at := b.Position.Subtract(b.Velocity.Normalize().Scale(2)) // the jet held still two metres back along the step the bomb has just flown
		upright := flight.Axis(flight.Vec3{Z: 1}, math.Pi/2)       // nose up, its fuselage across the bomb's path: only the step behind the bomb meets it
		hit, events, _ := Smash(&b, at, upright, flight.Vec3{}, body, 1.0/60, 7, 1)
		if !hit || !b.Met || !b.Aloft || b.Impact.Subtract(at).Length() > 10 {
			t.Fatalf("armed %v: a bomb falling into a jet struck %v, met %v aloft %v %.1f m from it", armed, hit, b.Met, b.Aloft, b.Impact.Subtract(at).Length())
		}
		counted := 0
		for _, e := range events {
			if e.Kind == "hit" {
				counted += e.Count
			}
		}
		if counted != 1 || len(events) < 2 {
			t.Errorf("armed %v: the strike raised %v", armed, events)
		}
		if again, _, _ := Smash(&b, at, upright, flight.Vec3{}, body, 1.0/60, 7, 1); again {
			t.Errorf("armed %v: a bomb that met a jet struck again", armed)
		}
		fate := Fall(&b, Step, flight.Environment{Frame: scene, Chart: scene}, Level(0))
		if want := map[bool]Fate{false: Dud, true: Burst}[armed]; fate != want {
			t.Errorf("armed %v: the bomb that struck the jet fell %v, want %v", armed, fate, want)
		}
	}
	b := dropped(t, bomber(t, 3000, 250, flight.World{Sea: 0}), Fuzing("nose", "instant"))
	body, m := target()
	if hit, _, _ := Smash(&b, b.Position.Add(flight.Vec3{Z: 40}), m.State.Attitude, flight.Vec3{}, body, 1.0/60, 7, 1); hit || b.Met {
		t.Error("a bomb struck a jet 40 m beside its path")
	}
}

// TestBurstFromBomb: a burst bomb's cloud is where it met something, its nose
// along its flight, on the ground unless it met a jet in the air.
func TestBurstFromBomb(t *testing.T) {
	b := dropped(t, bomber(t, 3000, 250, flight.World{Sea: 0}), Fuzing("nose", "instant"))
	b.Met, b.Impact, b.Velocity = true, flight.Vec3{X: 5, Z: 3}, flight.Vec3{X: 100, Y: -100}
	c := Explode(&b, flight.Environment{Frame: scene, Chart: scene})
	if c.Point != b.Impact || !c.Surface || math.Abs(c.Axis.Y+math.Sqrt(0.5)) > 1e-9 || c.Shooter != 3 || c.Number != 9 || c.Density < 1.1 {
		t.Errorf("a ground burst's cloud %+v", c)
	}
	b.Aloft = true
	if c := Explode(&b, flight.Environment{Frame: scene, Chart: scene}); c.Surface {
		t.Error("a bomb that burst on a jet in the air left a surface burst")
	}
}
