// Mochi world: The F/A-18C airframe's points against its drawn model's
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package fa18c

import (
	"encoding/json"
	"math"
	"os"
	"testing"

	"world/games/air/battle"
	"world/games/air/flight"
)

// points is the part of the drawn model's points file (apps/air/tools/fa18c
// build.py points()) the flight model takes its own points from.
type points struct {
	Points struct {
		Gear map[string]struct {
			Axle   [3]float64
			Radius float64
		}
		Hook struct {
			Pivot, Point [3]float64
		}
		Gun struct {
			Muzzle [3]float64
		}
		Seat     [3]float64
		Belly    [][3]float64
		Wingtips map[string][3]float64
		Nozzles  map[string]struct {
			Exit   [3]float64
			Radius float64
		}
		Landmarks map[string][3]float64
	}
}

// The gear's contacts, the hook, the gun, the seat, the belly skids and the
// crash probes are the drawn model's, in its true frame: a hand-measured or
// copied value drifts from the model the player sees, as the old model's
// did (its mains 0.44 m forward of ours and the jet 0.79 m higher on them).
func TestPointsFile(t *testing.T) {
	raw, err := os.ReadFile("../../../../../apps/air/web/src/assets/fa18c.json")
	if err != nil {
		t.Skip("apps/air is not beside world: the points check needs the monorepo")
	}
	var file points
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	p := file.Points
	a := Airframe
	v := func(at [3]float64) flight.Vec3 { return flight.Vec3{X: at[0], Y: at[1], Z: at[2]} }
	near := func(name string, got, want flight.Vec3) {
		t.Helper()
		if got.Subtract(want).Length() > 2e-5 {
			t.Errorf("%s is %+v, the points file's %+v", name, got, want)
		}
	}
	// Each leg stands under its drawn axle, and the airframe's own load with
	// full internal fuel rests each drawn tyre's bottom on the deck: the
	// drawn struts, at their static stroke there, have an inch or so left.
	m := flight.New(a, flight.Environment{}, flight.World{})
	height, pitch := m.Rest()
	turn := flight.Axis(flight.Vec3{Z: 1}, pitch)
	for name, leg := range map[string]flight.Strut{"nose": a.Gear.Nose, "left": a.Gear.Left, "right": a.Gear.Right} {
		g, ok := p.Gear[name]
		if !ok {
			t.Fatalf("the points file has no %s gear", name)
		}
		static := v(g.Axle).Subtract(flight.Vec3{Y: g.Radius})
		if math.Abs(leg.Attach.X-static.X) > 2e-5 || math.Abs(leg.Attach.Z-static.Z) > 2e-5 {
			t.Errorf("%s gear's contact is %+v, not under the points file's axle %+v", name, leg.Attach, v(g.Axle))
		}
		if clear := height + turn.Rotate(static).Y; math.Abs(clear) > 0.002 {
			t.Errorf("%s gear's drawn tyre stands %+.4f m off the deck at rest", name, clear)
		}
	}
	near("hook's pivot", a.Hook.Position, v(p.Hook.Pivot))
	if length := v(p.Hook.Point).Subtract(v(p.Hook.Pivot)).Length(); math.Abs(a.Hook.Length-length) > 2e-5 {
		t.Errorf("hook's length is %g, the points file's pivot to point %g", a.Hook.Length, length)
	}
	near("gun's muzzle", a.Gun.Position, v(p.Gun.Muzzle))
	near("cockpit", a.Cockpit, v(p.Seat))
	if len(a.Belly) != len(p.Belly) {
		t.Fatalf("%d belly skids against the points file's %d", len(a.Belly), len(p.Belly))
	}
	for i := range p.Belly {
		near("belly skid", a.Belly[i], v(p.Belly[i]))
	}
	// Each nozzle's probe at the bottom of its own exit, so a jet rolled
	// either way scrapes the lower nozzle's probe as it scrapes the drawn one
	low := func(side string) flight.Vec3 {
		exit := p.Nozzles[side]
		return v(exit.Exit).Subtract(flight.Vec3{Y: exit.Radius})
	}
	middle := func(side string) flight.Vec3 {
		return v(p.Landmarks["fin_tip_leading_"+side]).Add(v(p.Landmarks["fin_tip_trailing_"+side])).Scale(0.5)
	}
	probes := []flight.Vec3{v(p.Landmarks["apex"]), low("left"), low("right"), v(p.Wingtips["left"]), v(p.Wingtips["right"]), middle("left"), middle("right")}
	if len(a.Probes) != len(probes) {
		t.Fatalf("%d crash probes against the %d the points file places", len(a.Probes), len(probes))
	}
	for i := range probes {
		near("crash probe", a.Probes[i], probes[i])
	}
	// Over-rotated 14° with a wing 10° low, either wing, the lowest probe
	// stands within a centimetre of the drawn nozzles' lowest point, so it
	// meets the runway as they do. Each exit's circle lies across the body's
	// x axis, so its lowest point is its centre less the radius times the
	// share of the world's down across that axis.
	for _, roll := range []float64{-10, 10} {
		turn := flight.Axis(flight.Vec3{Z: 1}, 14*math.Pi/180).Multiply(flight.Axis(flight.Vec3{X: 1}, roll*math.Pi/180))
		down := turn.Unrotate(flight.Vec3{Y: -1})
		drawn, probe := math.Inf(1), math.Inf(1)
		for _, exit := range p.Nozzles {
			drawn = math.Min(drawn, turn.Rotate(v(exit.Exit)).Y-exit.Radius*math.Hypot(down.Y, down.Z))
		}
		for _, at := range a.Probes {
			probe = math.Min(probe, turn.Rotate(at).Y)
		}
		if math.Abs(probe-drawn) > 0.01 {
			t.Errorf("rolled %+.0f° and 14° nose high, the lowest probe stands %+.3f m from the drawn nozzles' lowest point", roll, probe-drawn)
		}
	}
}

// Each bomb's length in the catalogue is its drawn model's, the DSU-33's tip
// to the fin's end (apps/air/tools/bombs build.py), and a retarding tail's open
// drag is its model's open blades' frontal area as flat plates on the
// catalogue's body. The model's points file is a build product kept beside the
// game's assets until the model ships.
func TestBombPointsFile(t *testing.T) {
	for _, bomb := range []string{"blu111", "bsu86", "gbu38", "gbu12", "blu110", "gbu32", "gbu16", "blu117", "gbu31", "gbu10"} {
		raw, err := os.ReadFile("../../../../../apps/air/web/src/assets/" + bomb + "-new.json")
		if err != nil {
			t.Logf("no built %s beside world: its check needs the monorepo and the bomb's build", bomb)
			continue
		}
		var file struct {
			Points struct {
				Length float64
				Open   struct{ Area float64 }
			}
		}
		if err := json.Unmarshal(raw, &file); err != nil {
			t.Fatal(err)
		}
		found := false
		for k := range Airframe.Stores {
			if store := &Airframe.Stores[k]; store.Name == bomb {
				found = true
				if file.Points.Length <= 0 || math.Abs(store.Length-file.Points.Length) > 0.01 {
					t.Errorf("the catalogue's %s is %g m long, its model %g m", bomb, store.Length, file.Points.Length)
				}
				ballistics := battle.Bombs[bomb]
				if len(ballistics.Retarded) == 0 {
					continue
				}
				face := math.Pi * store.Radius * store.Radius
				for k, row := range ballistics.Retarded {
					area := (row[1] - ballistics.Drag[k][1]*ballistics.Lugs) * face / 1.17
					if file.Points.Open.Area <= 0 || math.Abs(area-file.Points.Open.Area) > 0.005 {
						t.Errorf("%s's open drag at Mach %.2f holds %.3f m² of blades, its model %.3f m²", bomb, row[0], area, file.Points.Open.Area)
					}
				}
			}
		}
		if !found {
			t.Errorf("no %s in the catalogue", bomb)
		}
	}
}
