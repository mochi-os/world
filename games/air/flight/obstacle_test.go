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

// TestMeetsEarthCentred: the server asks Meets in the Earth-centred frame
// (battle.Fall with the environment's own), where a point's y is no height.
// Read as one, a chart whose Earth y is above the top of the world, as it is
// everywhere east of Greenwich short of the antimeridian, had every lookup
// skipped, and a store fell through the ground and the deck to the sea where
// the browser, flying the chart's own frame, met them.
func TestMeetsEarthCentred(t *testing.T) {
	east := Tangent(scene.Latitude, -scene.Longitude) // the scene mirrored east of Greenwich
	if east.Centred(Vec3{}).Y < 1000 {
		t.Fatalf("CONTROL: the mirrored chart's Earth y is %.0f m, want it far above the world", east.Centred(Vec3{}).Y)
	}
	for _, chart := range []Frame{scene, east} {
		w := built()
		w.Sea = 3
		w.Carrier.Chart = chart
		own := Environment{Frame: chart, Chart: chart}.Placement()
		earth := Environment{Frame: Earth, Chart: chart}.Placement()
		for _, c := range []struct {
			name  string
			point Vec3
			met   bool
		}{
			{"inside the hangar", Vec3{X: 1000, Y: 20, Z: 1000}, true},
			{"over the hangar's roof", Vec3{X: 1000, Y: 35, Z: 1000}, false},
			{"under the island's ground", Vec3{X: 0, Y: 3, Z: 7500}, true},
			{"over the island's ground", Vec3{X: 0, Y: 4, Z: 7500}, false},
			{"in the runway's slab", Vec3{X: 0, Y: 2.5, Z: 8000}, true},
			{"over the runway", Vec3{X: 0, Y: 5, Z: 8000}, false},
			{"under the deck", Vec3{X: 0, Y: 18.5, Z: 0}, true},
			{"over the deck", Vec3{X: 0, Y: 19.5, Z: 0}, false},
			{"high over the runway", Vec3{X: 0, Y: 5000, Z: 8000}, false},
		} {
			if met := w.Meets(c.point, 0, chart, own); met != c.met {
				t.Errorf("CONTROL: chart at Earth y %.0f km, %s: met %v in the chart's frame, want %v", chart.Centred(Vec3{}).Y/1000, c.name, met, c.met)
			}
			if met := w.Meets(chart.Centred(c.point), 0, Earth, earth); met != c.met {
				t.Errorf("chart at Earth y %.0f km, %s: met %v in the Earth-centred frame, want %v", chart.Centred(Vec3{}).Y/1000, c.name, met, c.met)
			}
		}
	}
}
