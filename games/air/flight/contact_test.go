// Mochi world: Contact gates
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package flight

import (
	"fmt"
	"math"
	"testing"
)

// harbor is the test world: a carrier at the origin and an island runway
// well clear of it.
func harbor() World {
	deck := []Vec3{{X: -165, Z: -22}, {X: -165, Z: 22}, {X: 165, Z: 22}, {X: 165, Z: -22}}
	return World{
		Carrier: &Carrier{Chart: scene,
			Position: Vec3{Y: 19},
			Deck:     deck,
			Catapults: []Catapult{
				{Position: Vec3{X: 48, Z: -0.6}, Heading: 0.028, Stroke: 85, Speed: 88},
			},
			Wires: []Wire{
				{A: Vec3{X: -97, Z: -14}, B: Vec3{X: -97, Z: 14}},
				{A: Vec3{X: -87, Z: -14}, B: Vec3{X: -87, Z: 14}},
				{A: Vec3{X: -72, Z: -14}, B: Vec3{X: -72, Z: 14}},
			},
		},
		Fields: []Field{{
			Height: 3.5,
			Strips: []Strip{{A: Vec3{X: -1500, Z: 8000}, B: Vec3{X: 1500, Z: 8000}, Width: 46}},
			Coast:  []Vec3{{X: -2500, Z: 7000}, {X: 2500, Z: 7000}, {X: 2500, Z: 9000}, {X: -2500, Z: 9000}},
		}},
	}
}

// park places the model resting on the ship's deck at a carrier-local spot,
// standing as Rest stands it: its datum at the height its struts carry it
// over the deck's plane under its weight, at the pitch they settle it to (a
// spot past the deck's edge stands at the same height, to fall from it).
func park(m *Model, x float64, z float64) {
	m.State.Velocity = Vec3{}
	m.State.Omega = Vec3{}
	m.State.Fcs = FcsState{}
	m.State.Gear = GearState{Extension: 1, Catapult: -1, Stroke: -1, Wire: -1, Contact: -1}
	height, pitch := m.Rest()
	m.State.Attitude = Axis(Vec3{Z: 1}, pitch)
	m.State.Position = Vec3{X: x, Y: m.World.Carrier.Position.Y + height, Z: z}.Add(m.State.Attitude.Rotate(m.Center()))
}

func aboard() *Model { return New(Fighter, Environment{Frame: scene, Chart: scene}, harbor()) }

// TestRest: sixty seconds parked on deck with the brakes held — no drift,
// no bounce, no NaN. (Brakes are required: flight idle makes real thrust.)
func TestRest(t *testing.T) {
	m := aboard()
	park(m, -30, 5)
	for i := 0; i < 240*60; i++ {
		m.Step(Inputs{Gear: true, Brake: true})
	}
	if !m.State.Gear.Wow {
		t.Fatal("no weight on wheels at rest")
	}
	dx := m.State.Position.X + 30
	dz := m.State.Position.Z - 5
	if math.Abs(dx) > 0.05 || math.Abs(dz) > 0.05 {
		t.Fatalf("drifted %.3f, %.3f m in a minute", dx, dz)
	}
	if math.IsNaN(m.State.Position.Y) {
		t.Fatal("diverged")
	}
}

// TestStandsAtRest: a jet placed as Rest has it stands there: on the runway
// with its brakes held, and on a catapult at military power against the
// holdback, clean or with every store hung. The datum at Rest's height and
// the attitude at its pitch, it neither falls, rises nor rocks once its
// weight is on the wheels (#188: placed at a clean jet's stance, a loaded one
// fell 3 cm, and placed with its centre of mass there, 20; on the catapult,
// rested on its weight alone, the thrust against the holdback stood it up
// 1.9 cm).
func TestStandsAtRest(t *testing.T) {
	for _, catapult := range []bool{false, true} {
		for _, loaded := range []bool{false, true} {
			name := fmt.Sprintf("catapult %v, loaded %v", catapult, loaded)
			m := New(Fighter, Environment{Frame: scene, Chart: scene}, harbor())
			if loaded {
				m.Stores(fitted(t, m, "twin2", "9m2a", "9m2b", "twin3", "120c3a", "120c3b", "ejector4", "120c4", "centreline5", "tank5", "ejector6", "120c6", "twin7", "120c7a", "120c7b", "twin8", "9m8a", "9m8b")) // the heaviest load the stations take
			}
			// spawned as a host spawns it: not yet hooked up, its engines at
			// the lever's power, then placed by its datum
			spot := Vec3{Z: 8000} // on the runway
			in := Inputs{Gear: true, Brake: true}
			if catapult {
				spot = Vec3{X: 48 - m.Airframe.Gear.Nose.Attach.X, Z: -0.6} // the nose leg over the shuttle
				in = Inputs{Gear: true, Throttle: 1}
			}
			park(m, spot.X, spot.Z)
			if catapult {
				m.State.Engine[0] = EngineState{Spool: 1}
				m.State.Engine[1] = EngineState{Spool: 1}
			}
			ground, _, _, found := m.World.surface(Vec3{X: spot.X, Y: 25, Z: spot.Z}, 0, m.place)
			if !found {
				t.Fatalf("%s: no surface under the spot", name)
			}
			m.State.Position = Vec3{X: spot.X, Y: ground + 2.5, Z: spot.Z}
			height, pitch := m.Rest()
			// NATOPS's static heights stand the datum (FS 456, WL 105) 1.84 m
			// over the ground under the mains and the jet 0.9° nose down with
			// the airframe's own load and full fuel (fa18c.go Gear); every
			// store on its rail sinks it 4 cm more, and held at power on a
			// catapult the holdback's couple kneels it a degree more
			if height < 1.75 || height > 1.9 || math.Abs(pitch) > 0.035 {
				t.Fatalf("%s: rest at %.3f m, pitch %.4f rad: not a standing jet", name, height, pitch)
			}
			m.State.Attitude = Axis(Vec3{Z: 1}, pitch)
			datum := func() float64 { return m.State.Position.Subtract(m.State.Attitude.Rotate(m.Center())).Y }
			m.State.Position = Vec3{X: spot.X, Y: ground + height, Z: spot.Z}.Add(m.State.Attitude.Rotate(m.Center()))
			start := datum()
			low, high := start, start
			for i := 0; i < 240*3; i++ {
				m.Step(in)
				low = math.Min(low, datum())
				high = math.Max(high, datum())
			}
			if catapult && m.State.Gear.Catapult != 0 {
				t.Fatalf("%s: not hooked up: %d", name, m.State.Gear.Catapult)
			}
			// On the catapult the holdback is a spring the thrust stretches 0.4 m
			// as the jet surges onto it (holdback), and until it carries the
			// whole thrust the couple is part made: the jet rocks 6 mm on its
			// struts while it takes up the stretch, then stands where Rest put it.
			rock, tilt := 0.005, 0.002
			if catapult {
				rock, tilt = 0.01, 0.004
			}
			if fall := start - low; fall > rock {
				t.Errorf("%s: fell %.3f m below where it was placed", name, fall)
			}
			if rise := high - start; rise > rock {
				t.Errorf("%s: rose %.3f m above where it was placed", name, rise)
			}
			if settle := math.Abs(datum() - start); settle > 0.005 {
				t.Errorf("%s: settled %.3f m from where it was placed", name, settle)
			}
			if turned := math.Abs(math.Asin(m.State.Attitude.Rotate(Vec3{X: 1}).Y) - pitch); turned > tilt {
				t.Errorf("%s: pitched %.4f rad from its rest", name, turned)
			}
		}
	}
}

// TestFootingIsTheDecks: a point resting on the deck of a ship under way
// moves as that spot of her deck does, through a turn too; the runway, the
// sea and the air above the deck stand still.
func TestFootingIsTheDecks(t *testing.T) {
	w := harbor()
	spot := Vec3{X: 43, Y: 2.5, Z: -0.6} // the catapult spot, the jet's origin above the deck
	moving := func(at float64) Vec3 {    // that spot's own motion over the sea, measured from where she has it either side: 10 ms, so the nanometres the sea's place is found to stay below the micrometre a second asked of it
		ahead, behind := w.Carrier.world(spot, at+0.01, Identity), w.Carrier.world(spot, at-0.01, Identity)
		return ahead.Subtract(behind).Scale(1 / 0.02)
	}
	w.Carrier.Heading, w.Carrier.Speed = 0.4, 2.6
	if got, want := w.Footing(w.Carrier.world(spot, 30, Identity), 30, Identity), moving(30); got.Subtract(want).Length() > 1e-6 {
		t.Fatalf("on the deck of a ship steaming 2.6 m/s the footing is %v, the deck moves %v", got, want)
	}
	w.Carrier.Track = []Leg{{Start: 0, Position: Vec3{Y: 19}, Heading: 0.4, Speed: 15.4, Turn: 15.4 / 700}}
	if got, want := w.Footing(w.Carrier.world(spot, 30, Identity), 30, Identity), moving(30); got.Subtract(want).Length() > 1e-3 {
		t.Fatalf("on the deck of a ship turning at 30 kt the footing is %v, the deck moves %v", got, want)
	}
	for name, p := range map[string]Vec3{
		"the runway": {X: 0, Y: 4, Z: 8000}, "the sea": {X: 0, Y: 1, Z: 3000}, "the air over the deck": w.Carrier.world(spot, 30, Identity).Add(Vec3{Y: 500}),
	} {
		if got := w.Footing(p, 30, Identity); got.Length() != 0 {
			t.Errorf("%s moves at %v", name, got)
		}
	}
}

// TestTaxi: throttle rolls the jet, brakes stop it, the nosewheel steers.
func TestTaxi(t *testing.T) {
	m := aboard()
	park(m, -150, 5)
	m.State.Engine[0] = EngineState{Spool: 0.18}
	m.State.Engine[1] = EngineState{Spool: 0.18}
	for i := 0; i < 240*6; i++ {
		m.Step(Inputs{Gear: true, Throttle: 0.18})
	}
	rolling := m.State.Velocity.Length()
	if rolling < 2 {
		t.Fatalf("throttle does not taxi: %.2f m/s", rolling)
	}
	heading := math.Atan2(-m.State.Velocity.Z, m.State.Velocity.X)
	// 1.5 s of pedal: with LOW-mode taxi authority (16°, ~19 m radius) a longer
	// full-pedal turn arcs the jet off the deck before the brake phase.
	for i := 0; i < 240*3/2; i++ {
		m.Step(Inputs{Gear: true, Throttle: 0.18, Yaw: 1})
	}
	turned := math.Atan2(-m.State.Velocity.Z, m.State.Velocity.X)
	if math.Abs(turned-heading) < 0.05 {
		t.Fatal("nosewheel does not steer")
	}
	for i := 0; i < 240*10; i++ {
		m.Step(Inputs{Gear: true, Brake: true})
	}
	if m.State.Velocity.Length() > 0.5 {
		t.Fatalf("brakes do not stop the jet: %.2f m/s", m.State.Velocity.Length())
	}
}

// TestSteeringModes: the nosewheel steering modes (NATOPS 2.10.2). LOW throws
// the nosewheel ±16°, HI the leg's full ±75°, and off leaves it castoring: the
// pedal turns nothing at taxi speed and the nose tyre carries no side force.
func TestSteeringModes(t *testing.T) {
	nose := &Fighter.Gear.Nose
	if low, high := nose.limit(0)*180/math.Pi, nose.limit(1)*180/math.Pi; math.Abs(low-16) > 1e-9 || math.Abs(high-75) > 1e-9 {
		t.Fatalf("throws LOW %.2f° HI %.2f°, want 16° and 75°", low, high)
	}
	if short := (&Strut{Steer: 10 * math.Pi / 180}).limit(0) * 180 / math.Pi; math.Abs(short-10) > 1e-9 {
		t.Fatalf("a 10° leg's LOW throw %.2f°, want the leg's own 10°", short)
	}
	// The same spotting-speed taxi in each mode, then 1.5 s of full right
	// pedal: the heading it turns and the radius it ends on.
	turn := func(mode int) (float64, float64, float64) {
		m := aboard()
		park(m, -150, 5)
		m.State.Engine[0] = EngineState{Spool: 0.18}
		m.State.Engine[1] = EngineState{Spool: 0.18}
		for i := 0; i < 240; i++ {
			m.Step(Inputs{Gear: true, Throttle: 0.18, Steering: mode})
		}
		heading := math.Atan2(-m.State.Velocity.Z, m.State.Velocity.X)
		for i := 0; i < 240*3/2; i++ {
			m.Step(Inputs{Gear: true, Throttle: 0.18, Yaw: 1, Steering: mode})
		}
		speed := m.State.Velocity.Length()
		return math.Abs(math.Atan2(-m.State.Velocity.Z, m.State.Velocity.X) - heading), speed / math.Max(math.Abs(m.State.Omega.Y), 1e-9), speed
	}
	off, _, _ := turn(-1)
	low, wide, speed := turn(0)
	_, tight, _ := turn(1)
	t.Logf("1.5 s of full pedal from 1 m/s: off turned %.3f rad; LOW %.3f rad on a %.1f m radius at %.1f m/s; HI a %.1f m radius", off, low, wide, speed, tight)
	if off > 0.01 {
		t.Errorf("steering off turned the jet %.3f rad on the pedal; the nosewheel must castor", off)
	}
	// LOW's 16° on the 5.4 m wheelbase is a 19 m radius; 22.5° was 13 m.
	if wide < 17 || wide > 24 {
		t.Errorf("LOW turned on a %.1f m radius, want about 19 m", wide)
	}
	if tight > wide/2 {
		t.Errorf("HI turned on a %.1f m radius against LOW's %.1f m, want under half", tight, wide)
	}
	// The nose tyre's side force with the jet sliding sideways at the nose.
	side := func(mode int) float64 {
		m := aboard()
		park(m, -150, 5)
		for i := 0; i < 240; i++ {
			m.Step(Inputs{Gear: true, Brake: true})
		}
		m.State.Velocity = Vec3{X: 3, Z: 1}
		var total Forces
		out := m.level() // the tyres are worked level under the jet, as a step works them
		m.strut(&m.State, &m.Airframe.Gear.Nose, Inputs{Gear: true, Steering: mode}, 1, true, 0, &total)
		m.unlevel(out)
		return total.Force.Z
	}
	// The deck is level on the sea under the ship, which leans by a few
	// hundred-thousandths of a radian against level 150 m away: that much of
	// the strut's load lies along the wing, a few hundredths of a newton.
	if force := side(-1); math.Abs(force) > 0.1 {
		t.Errorf("a castoring nosewheel carried %.3f N of side force", force)
	}
	if force := side(0); math.Abs(force) < 1000 {
		t.Errorf("LOW's nose tyre carried %.1f N of side force sliding at 1 m/s, want it to grip", force)
	}
}

// TestCatapult: taxi onto the shuttle, attach, run up, launch — a clean end
// speed and a flying jet.
func TestCatapult(t *testing.T) {
	m := aboard()
	park(m, 42.7, -0.6) // the NOSE GEAR (5.3 m ahead of the CG) lands on the shuttle
	for i := 0; i < 240*2; i++ {
		m.Step(Inputs{Gear: true})
	}
	if m.State.Gear.Catapult != 0 {
		t.Fatalf("did not attach: %d", m.State.Gear.Catapult)
	}
	m.State.Engine[0] = EngineState{Spool: 1}
	m.State.Engine[1] = EngineState{Spool: 1}
	// Full reheat against the holdback for two seconds: the bar restrains
	// max thrust, so the jet must stay put until the shot is fired.
	held := m.State.Position
	for i := 0; i < 240*2; i++ {
		m.Step(Inputs{Gear: true, Throttle: 1, Reheat: 1})
	}
	if m.State.Gear.Catapult != 0 {
		t.Fatalf("detached under tension: %d", m.State.Gear.Catapult)
	}
	if crept := m.State.Position.Subtract(held).Length(); crept > 1 {
		t.Fatalf("crept %.2f m against the holdback at full reheat", crept)
	}
	if speed := m.State.Velocity.Length(); speed > 0.5 {
		t.Fatalf("moving %.2f m/s against the holdback", speed)
	}
	launched := false
	for i := 0; i < 240*6; i++ {
		m.Step(Inputs{Gear: true, Throttle: 1, Reheat: 1, Launch: i > 240})
		if m.State.Gear.Catapult < 0 && !launched && i > 240 {
			launched = true
			speed := m.State.Velocity.Length()
			if speed < 60 {
				t.Fatalf("limp cat shot: %.1f m/s at release", speed)
			}
		}
	}
	if !launched {
		t.Fatal("the catapult never released")
	}
	if m.State.Position.Y < 15 || math.IsNaN(m.State.Position.Y) {
		t.Fatalf("did not fly away: y=%.1f", m.State.Position.Y)
	}
}

// TestUnhook: steering away at low power releases the catapult so the
// aircraft can taxi off instead of launching.
func TestUnhook(t *testing.T) {
	m := aboard()
	park(m, 42.7, -0.6)
	for i := 0; i < 240*2; i++ {
		m.Step(Inputs{Gear: true})
	}
	if m.State.Gear.Catapult != 0 {
		t.Fatalf("did not attach: %d", m.State.Gear.Catapult)
	}
	for i := 0; i < 240; i++ {
		m.Step(Inputs{Gear: true, Yaw: 1, Throttle: 0.2})
	}
	if m.State.Gear.Catapult >= 0 {
		t.Fatal("still attached after steering away at low power")
	}
	if m.State.Gear.Stroke >= 0 {
		t.Fatal("unhooking must not fire the stroke")
	}
}

// TestTrap: an on-speed pass over the wires with the hook down lands on the
// deck, meets nothing but the wire, and stops within the deck run.
func TestTrap(t *testing.T) {
	m := aboard()
	approach(m, 0)
	caught := false
	for i := 0; i < 240*10; i++ {
		throttle := 0.5
		if caught {
			throttle = 0 // throttle to idle in the wire, as the real procedure has it — the gentler low-energy arrest otherwise lets approach power creep the trapped jet
		}
		m.Step(Inputs{Gear: true, Hook: true, Flap: 2, Throttle: throttle})
		if m.State.Gear.Contact >= 0 {
			t.Fatalf("probe %d fired at %.2f s, x=%.0f y=%.1f", m.State.Gear.Contact, float64(i)/240, m.State.Position.X, m.State.Position.Y)
		}
		if m.State.Gear.Wire >= 0 {
			caught = true
		}
	}
	if !caught {
		t.Fatal("hook never found a wire")
	}
	if speed := m.State.Velocity.Length(); speed > 3 {
		t.Fatalf("trap did not stop the jet: %.1f m/s", speed)
	}
	if m.State.Position.X > 60 {
		t.Fatalf("rollout past the deck: x=%.0f", m.State.Position.X)
	}
}

// approach sets up the trimmed pass the trap tests fly: on speed with full
// flaps, sinking 3.5 m/s on a path that touches down short of the wires,
// `offset` metres left of the landing line. A slower or steeper pass sinks
// below the deck and meets the stern, where the from-below strut clamp
// bounces it onto the deck: a probe, never a landing.
func approach(m *Model, offset float64) {
	m.State.Position = Vec3{X: -260, Y: 30.1, Z: -offset}
	m.State.Velocity = Vec3{X: 70, Y: -3.5}
	m.State.Attitude = Axis(Vec3{Z: 1}, 0.09)
	m.State.Gear = GearState{Extension: 1, Catapult: -1, Stroke: -1, Wire: -1, Contact: -1}
	m.State.Engine[0] = EngineState{Spool: 0.5}
	m.State.Engine[1] = EngineState{Spool: 0.5}
	full(m)
}

// full sets a scripted pass's flaps and ailerons where FULL holds them at its
// speed, as a jet on final flies with them: spawned up, they ran out at their
// 18 deg/s across the pass and its lift and drag changed under the trap.
func full(m *Model) {
	speed := m.State.Velocity.Length()
	share, slat := m.Approaching(0.5 * air(m.State.Position.Y, m.Environment).Density * speed * speed)
	c := m.Airframe.Control.Flaps.Full
	m.State.Fcs.Trailing = Pair{c.Trailing * share, c.Trailing * share}
	m.State.Fcs.Aileron = Pair{c.Aileron * share, c.Aileron * share}
	m.State.Fcs.Flap, m.State.Fcs.Slat = c.Trailing*share, slat
}

// TestTrapOffset: a catch five metres left of the wire's centre. The V pulls
// the tail toward the centre and the nose swings away, but the jet stays
// close to level and stops upright. The swing is set by where the V pulls,
// at the hook's pivot, against the mains (fa18c.json): with the pivot 4.86 m
// aft of the centre of mass and 0.71 m below it, the hook 1.73 m long and
// the mains 0.94 m aft, the nose swings 17.4° and the jet leans 4.0°; the
// pivot 1.14 m further aft and 0.16 m higher swings it 14.5°, and one level
// with the centre never reaches a wire. The bound is a degree over the
// measured swing.
func TestTrapOffset(t *testing.T) {
	m := aboard()
	approach(m, 5)
	caught := false
	leaned, swung := 0.0, 0.0
	for i := 0; i < 240*12; i++ {
		throttle := 0.5
		if caught {
			throttle = 0
		}
		m.Step(Inputs{Gear: true, Hook: true, Flap: 2, Throttle: throttle})
		if m.State.Gear.Contact >= 0 {
			t.Fatalf("probe %d fired at %.2f s", m.State.Gear.Contact, float64(i)/240)
		}
		if m.State.Gear.Wire >= 0 {
			caught = true
		}
		if !caught {
			continue
		}
		leaned = math.Max(leaned, math.Abs(bank(m)))
		nose := m.State.Attitude.Rotate(Vec3{X: 1})
		swung = math.Max(swung, math.Abs(math.Atan2(-nose.Z, nose.X)))
	}
	if !caught {
		t.Fatal("hook never found a wire")
	}
	if speed := m.State.Velocity.Length(); speed > 3 {
		t.Fatalf("trap did not stop the jet: %.1f m/s", speed)
	}
	if leaned > 8*math.Pi/180 {
		t.Fatalf("leaned %.1f° on the wire", leaned*180/math.Pi)
	}
	if swung > (17.4+1)*math.Pi/180 {
		t.Fatalf("swung %.1f° off the landing line", swung*180/math.Pi)
	}
}

// TestTipped: a jet set down on one main, leaning 24° with the brakes on,
// falls back onto both wheels. Gravity restores anything short of the
// geometric tip-over (half the track over the CG height: ~32°), and the
// weight-on-wheels roll moment must help it, not push the other way.
func TestTipped(t *testing.T) {
	m := aboard()
	park(m, -30, 5)
	for i := 0; i < 240*3; i++ {
		m.Step(Inputs{Gear: true, Brake: true})
	}
	lean := 24 * math.Pi / 180
	wheel := m.Airframe.Gear.Right.Attach.Subtract(m.center)
	m.State.Attitude = Axis(Vec3{X: 1}, lean) // right wing down
	m.State.Position.Y = m.World.Carrier.Position.Y - (wheel.Y*math.Cos(lean) - wheel.Z*math.Sin(lean)) - 0.10
	m.State.Velocity, m.State.Omega = Vec3{}, Vec3{}
	for i := 0; i < 240*8; i++ {
		m.Step(Inputs{Gear: true, Brake: true})
		if b := bank(m); math.Abs(b) > 0.5 || m.State.Gear.Contact >= 0 {
			t.Fatalf("went over at %.1f s: bank %.1f°, probe %d", float64(i)/240, b*180/math.Pi, m.State.Gear.Contact)
		}
	}
	if b := bank(m); math.Abs(b) > 0.02 {
		t.Fatalf("still leaning %.1f° after eight seconds", b*180/math.Pi)
	}
}

// TestBolter: the same pass with the hook up crosses every wire and flies on.
func TestBolter(t *testing.T) {
	m := aboard()
	m.State.Position = Vec3{X: -300, Y: 29.5, Z: 0}
	m.State.Velocity = Vec3{X: 65, Y: -3.4}
	m.State.Attitude = Axis(Vec3{Z: 1}, 0.10)
	m.State.Gear = GearState{Extension: 1, Catapult: -1, Stroke: -1, Wire: -1, Contact: -1}
	m.State.Engine[0] = EngineState{Spool: 1}
	m.State.Engine[1] = EngineState{Spool: 1}
	for i := 0; i < 240*8; i++ {
		m.Step(Inputs{Gear: true, Flap: 2, Throttle: 1, Reheat: 1})
		if m.State.Gear.Wire >= 0 {
			t.Fatal("caught a wire with the hook up")
		}
	}
	if m.State.Velocity.Length() < 40 {
		t.Fatalf("bolter died on deck: %.1f m/s", m.State.Velocity.Length())
	}
}

// TestBelly: a gentle gear-up arrival on the runway skids to a stop —
// permitted contact, touchdown recorded, no crash probe.
func TestBelly(t *testing.T) {
	m := aboard()
	m.State.Position = Vec3{X: -400, Y: 8, Z: 8000}
	m.State.Velocity = Vec3{X: 62, Y: -1.2}
	m.State.Attitude = Axis(Vec3{Z: 1}, 0.05)
	m.State.Gear = GearState{Extension: 0, Catapult: -1, Stroke: -1, Wire: -1, Contact: -1}
	touched := false
	for i := 0; i < 240*30; i++ { // idle thrust stretches the float before the skid

		m.Step(Inputs{})
		if m.State.Gear.Touch.Occurred {
			touched = true
		}
		if m.State.Gear.Contact >= 0 {
			t.Fatalf("crash probe fired on a belly slide: %d", m.State.Gear.Contact)
		}
	}
	if !touched {
		t.Fatal("no touchdown recorded")
	}
	if m.State.Velocity.Length() > 2 {
		t.Fatalf("belly slide never stopped: %.1f m/s", m.State.Velocity.Length())
	}
}

// TestTopple: parked with a wheel past the deck's edge (z=22), the jet rolls
// over and falls into the sea - emergent, no scripting. With its right main
// past the edge and its centreline 0.8 m inside it, its centre of mass
// stands 1.3 m outboard of the line through the nose and left wheels, so
// nothing stands it up (stance): it rolls over that line and is 4 m under
// the deck in 3.2 s, the right main, swung in under the edge, thrown up by
// the deck from below on the way, and not righted by it (with a leg under the
// deck counted as standing it takes 3.7 s). With its centreline 0.5 m past
// the edge it is there in 1.9 s.
func TestTopple(t *testing.T) {
	for _, c := range []struct{ z, within float64 }{{21.2, 3.4}, {22.5, 2.3}} {
		m := aboard()
		park(m, -30, c.z)
		fallen := false
		for i := 0; float64(i) < 240*c.within && !fallen; i++ {
			m.Step(Inputs{Gear: true})
			fallen = m.State.Position.Y < m.World.Carrier.Position.Y-4
		}
		if !fallen {
			t.Errorf("parked at z=%.1f: still aboard after %.1f s, y=%.1f z=%.1f bank=%.1f°", c.z, c.within, m.State.Position.Y, m.State.Position.Z, bank(m)*180/math.Pi)
		}
	}
}

// TestProbe: flying the nose into the runway fires a crash probe.
func TestProbe(t *testing.T) {
	m := aboard()
	m.State.Position = Vec3{X: -200, Y: 12, Z: 8000}
	m.State.Velocity = Vec3{X: 80, Y: -12}
	m.State.Attitude = Axis(Vec3{Z: 1}, -0.25) // nose down
	m.State.Gear = GearState{Extension: 0, Catapult: -1, Stroke: -1, Wire: -1, Contact: -1}
	m.Direct = true
	fired := false
	for i := 0; i < 240*3; i++ {
		m.Step(Inputs{})
		if m.State.Gear.Contact >= 0 {
			fired = true
			break
		}
	}
	if !fired {
		t.Fatal("nose-first arrival fired no crash probe")
	}
}

// TestTaxiUpSlow: rolling onto the shuttle at taxi speed must gather, not
// slingshot — the parked-capture holdback tuning once pitched a 3-4 m/s
// arrival onto its tail probe (grip is now speed-scheduled).
func TestTaxiUpSlow(t *testing.T) {
	for _, offset := range []float64{0, 1.5, -1.5} {
		m := aboard()
		park(m, 42.7-12, -0.6+offset)
		for i := 0; i < 240*2; i++ {
			m.Step(Inputs{Gear: true})
		}
		attached := false
		for i := 0; i < 240*30; i++ {
			th := 0.12
			if m.State.Velocity.Length() > 2.5 {
				th = 0.0
			}
			m.Step(Inputs{Gear: true, Throttle: th})
			if m.State.Gear.Contact >= 0 {
				t.Fatalf("offset %.1f: CRASH t=%.1fs probe %d", offset, float64(i)/240, m.State.Gear.Contact)
			}
			if m.State.Gear.Catapult >= 0 && m.State.Velocity.Length() < 0.2 && i > 240*4 {
				t.Logf("offset %.1f: attached cleanly at t=%.1fs", offset, float64(i)/240)
				attached = true
				break
			}
		}
		if !attached {
			t.Fatalf("offset %.1f: never attached", offset)
		}
		// settle, then the jet must sit ON the spot, aligned down the track
		for i := 0; i < 240*4; i++ {
			m.Step(Inputs{Gear: true})
		}
		cat := m.World.Carrier.Catapults[m.State.Gear.Catapult]
		shuttle := m.World.Carrier.world(cat.Position, m.State.Time, Identity)
		nose := m.State.Position.Add(m.State.Attitude.Rotate(m.Airframe.Gear.Nose.Attach.Subtract(m.center)))
		off := Vec3{X: nose.X - shuttle.X, Z: nose.Z - shuttle.Z}.Length()
		heading := m.World.Carrier.Heading + cat.Heading
		track := Vec3{X: math.Cos(heading), Z: -math.Sin(heading)}
		forward := m.State.Attitude.Rotate(Vec3{X: 1})
		align := forward.X*track.X + forward.Z*track.Z
		if off > 0.5 || align < 0.97 { // within 0.5 m and ~14°: a sloppy offset approach parks visibly crabbed (alignment decays with distance ROLLED in the slot; the caster/damping balance favours a calm capture over a square park) — cosmetic, because the TENSION phase squares the jet on Launch (asserted below)
			t.Fatalf("offset %.1f: poor spotting: %.2f m off the shuttle, alignment %.5f", offset, off, align)
		}
		t.Logf("offset %.1f: spotted %.2f m off, alignment %.5f", offset, off, align)
		// The launch must run straight regardless of the parked crab: measure
		// LATE IN THE STROKE while still captive — the release frame itself
		// carries a legitimate weathervane transient in the test crosswind,
		// and later samples just read wind drift.
		for i := 0; i < 240*8 && (m.State.Gear.Stroke < 0 || m.State.Gear.Stroke < 60); i++ {
			m.Step(Inputs{Gear: true, Throttle: 1, Reheat: 1, Launch: true})
		}
		heading = m.World.Carrier.Heading + cat.Heading
		track = Vec3{X: math.Cos(heading), Z: -math.Sin(heading)}
		v := m.State.Velocity
		lateral := v.X*track.Z - v.Z*track.X
		forward = m.State.Attitude.Rotate(Vec3{X: 1})
		align = forward.X*track.X + forward.Z*track.Z
		// Yaw RATE is deliberately not asserted: a crabbed start actively
		// swings into line during the run (that rotation is the fix working);
		// what must hold is the PATH (lateral) and the late-stroke HEADING.
		if m.State.Gear.Contact >= 0 || math.Abs(lateral) > 2.5 || align < 0.99 { // the captive jet crabs a few degrees INTO the test crosswind while the slot holds its path — nose pinned, tail blown downwind
			t.Fatalf("offset %.1f: crooked launch: lateral %.2f m/s heading %.5f contact %d", offset, lateral, align, m.State.Gear.Contact)
		}
		t.Logf("offset %.1f: stroke straight: lateral %.2f m/s heading %.5f", offset, lateral, align)
	}
}

// TestSurfaceIgnoresTheSky: a lookup from more than Reach above the world's
// highest surface finds nothing - so it walks no coastline - and one from
// inside that reach still finds what lies beneath, which ground effect needs
// from up to six spans up.
func TestSurfaceIgnoresTheSky(t *testing.T) {
	w := harbor()
	top := w.top()
	if top != 19 {
		t.Fatalf("the harbour's highest surface is the deck at 19 m; top() says %.1f", top)
	}
	for _, c := range []struct {
		where string
		point Vec3
		kind  int
		found bool
	}{
		{"low over the island", Vec3{X: 2000, Y: 10, Z: 8500}, Soft, true},
		{"just inside the reach over the island", Vec3{X: 2000, Y: top + Reach - 1, Z: 8500}, Soft, true},
		{"just past the reach over the island", Vec3{X: 2000, Y: top + Reach + 1, Z: 8500}, 0, false},
		{"at altitude over the island", Vec3{X: 2000, Y: 4000, Z: 8500}, 0, false},
		{"over the strip at altitude", Vec3{X: 0, Y: 4000, Z: 8000}, 0, false},
		{"just above the deck", Vec3{Y: 25}, Deck, true},
		{"at altitude over the deck", Vec3{Y: 4000}, 0, false},
	} {
		_, kind, _, found := w.surface(c.point, 0, Identity)
		if found != c.found || (found && kind != c.kind) {
			t.Errorf("%s (%.0f m): found %v kind %d, want found %v kind %d", c.where, c.point.Y, found, kind, c.found, c.kind)
		}
	}
}

// TestCraterDug: Dig leaves a crater only for a burst on the ground, not in
// the air or at sea, and the ground under a point follows it: its middle
// Depth below the runway, its lip raised past the edge, level beyond it.
func TestCraterDug(t *testing.T) {
	w := World{Sea: -10, Fields: []Field{{Strips: []Strip{{A: Vec3{X: -2000}, B: Vec3{X: 4000}, Width: 60}}, Coast: []Vec3{{X: -3000, Z: -500}, {X: 5000, Z: -500}, {X: 5000, Z: 500}, {X: -3000, Z: 500}}}}}
	if _, dug := w.Dig(Vec3{X: 100, Y: 30}, 0, Identity, 2, 1.3); dug {
		t.Fatal("a burst 30 m up dug a crater")
	}
	if _, dug := w.Dig(Vec3{X: 100, Z: 5000}, 0, Identity, 2, 1.3); dug {
		t.Fatal("a burst at sea dug a crater")
	}
	if _, dug := w.Dig(Vec3{X: 100}, 0, Identity, 2, 1.3); !dug || len(w.Craters) != 1 {
		t.Fatalf("a burst on the runway dug no crater: %v", w.Craters)
	}
	if _, dug := w.Dig(Vec3{X: 300, Z: 200}, 0, Identity, 2, 1.3); !dug {
		t.Fatal("a burst on soft ground dug no crater")
	}
	ground := func(x float64) float64 {
		height, _, _, _ := w.under(Vec3{X: x}, 0, Identity)
		return height
	}
	if middle := ground(100); math.Abs(middle+1.3) > 1e-9 {
		t.Fatalf("the crater's middle stands at %.3f m, want -1.3", middle)
	}
	if lip := ground(102.5); lip <= 0 {
		t.Fatalf("its lip, past the edge, stands at %.3f m: thrown up, it must rise", lip)
	}
	if beyond := ground(104); beyond != 0 {
		t.Fatalf("the runway past the lip stands at %.3f m, want 0", beyond)
	}
}
