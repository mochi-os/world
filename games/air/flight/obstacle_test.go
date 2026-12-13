// Mochi world: Obstacles are solid
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package flight

import "testing"

// built is the harbor with a hangar and a mast on the island's plain.
func built() World {
	w := harbor()
	w.Prisms = []Prism{{Outline: []Vec3{{X: 900, Z: 900}, {X: 1100, Z: 900}, {X: 1100, Z: 1100}, {X: 900, Z: 1100}}, Top: 30}}
	w.Posts = []Post{{Position: Vec3{X: 2000, Z: 2000}, Radius: 2, Top: 40}}
	return w
}

// flown poses the model level, gear up, heading +X at a speed, steps once and
// reports the crash probe that met something, -1 for none.
func flown(m *Model, position Vec3, speed float64) int {
	m.State.Position = position
	m.State.Velocity = Vec3{X: speed}
	m.State.Attitude = Quat{W: 1}
	m.State.Omega = Vec3{}
	m.State.Fcs = FcsState{}
	m.State.Gear = GearState{Extension: 0, Catapult: -1, Stroke: -1, Wire: -1, Contact: -1}
	m.Step(Inputs{})
	return m.State.Gear.Contact
}

// TestObstacles: a building is a solid from the ground to its roof and a mast
// from the ground to its top; the crash probes meet them at any speed, and
// clear them by flying over or beside.
func TestObstacles(t *testing.T) {
	m := New(Fighter, Environment{Frame: scene, Chart: scene}, built())
	if flown(m, Vec3{X: 1000, Y: 20, Z: 1000}, 150) < 0 {
		t.Errorf("through the hangar at 150 m/s: no contact")
	}
	if flown(m, Vec3{X: 1000, Y: 20, Z: 1000}, 5) < 0 {
		t.Errorf("into the hangar at a taxi's 5 m/s: no contact - a wall is solid at any speed")
	}
	if c := flown(m, Vec3{X: 1000, Y: 45, Z: 1000}, 150); c >= 0 {
		t.Errorf("over the roof: probe %d met it", c)
	}
	if c := flown(m, Vec3{X: 1250, Y: 20, Z: 1000}, 150); c >= 0 {
		t.Errorf("beside the hangar: probe %d met it", c)
	}
	if flown(m, Vec3{X: 2000 - m.Airframe.Probes[0].X, Y: 20, Z: 2000}, 150) < 0 { // the nose's probe on the mast's axis
		t.Errorf("nose on the mast: no contact")
	}
	if c := flown(m, Vec3{X: 2000 - m.Airframe.Probes[0].X, Y: 50, Z: 2000}, 150); c >= 0 {
		t.Errorf("over the mast: probe %d met it", c)
	}
}

// TestMeets: a falling store meets a building up to its roof, a mast up to its
// top, the island's ground, the carrier's deck and the sea, and nothing in the
// air above or beside them.
func TestMeets(t *testing.T) {
	w := built()
	w.Sea = 3 // a jet's floor, as the map sets it: a store falls on through it to the water
	place := Environment{Frame: scene, Chart: scene}.Placement()
	cases := []struct {
		name  string
		point Vec3
		met   bool
	}{
		{"inside the hangar", Vec3{X: 1000, Y: 20, Z: 1000}, true},
		{"over the hangar's roof", Vec3{X: 1000, Y: 35, Z: 1000}, false},
		{"on the mast's axis", Vec3{X: 2000, Y: 30, Z: 2000}, true},
		{"over the mast", Vec3{X: 2000, Y: 45, Z: 2000}, false},
		{"under the island's ground", Vec3{X: 0, Y: 3, Z: 7500}, true},
		{"over the island's ground", Vec3{X: 0, Y: 4, Z: 7500}, false},
		{"under the deck", Vec3{X: 0, Y: 18.5, Z: 0}, true},
		{"over the deck", Vec3{X: 0, Y: 19.5, Z: 0}, false},
		{"under the sea", Vec3{X: 0, Y: -2, Z: 3000}, true}, // the sea falls 0.7 m below the tangent plane 3 km out
		{"over the sea", Vec3{X: 0, Y: 1, Z: 3000}, false},
	}
	for _, c := range cases {
		if met := w.Meets(c.point, 0, scene, place); met != c.met {
			t.Errorf("%s: met %v, want %v", c.name, met, c.met)
		}
	}
}
