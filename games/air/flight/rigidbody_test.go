// Mochi world: Rigid-body tests
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package flight

import (
	"math"
	"testing"
)

// block is a bare test airframe: a 1000 kg body with an asymmetric inertia
// tensor (distinct principal moments for the Dzhanibekov test), no fuel.
func block() *Airframe {
	a := &Airframe{}
	a.Mass.Empty = 1000
	a.Inertia = Mat3{{200, 0, 0}, {0, 1000, 0}, {0, 0, 600}}
	return a
}

// TestParabola: with no aero forces a thrown body follows the closed-form
// ballistic arc.
func TestParabola(t *testing.T) {
	m := New(block(), Environment{Frame: scene, Chart: scene}, World{})
	m.State.Velocity = Vec3{X: 100, Y: 50}
	steps := 240 * 4 // four seconds
	for i := 0; i < steps; i++ {
		m.Step(Inputs{})
	}
	elapsed := float64(steps) * Dt
	wantX := 100 * elapsed
	wantY := 50*elapsed - 0.5*m.Gravity*elapsed*elapsed
	// Gravity points down the ellipsoid's normal, which leans back toward
	// Midway as the block flies east of it: 400 m out it has pulled it 1.6 mm
	// short of the flat parabola, and the integrator answers to that.
	if math.Abs(m.State.Position.X-wantX) > 0.003 || math.Abs(m.State.Position.Y-wantY) > 1e-4 {
		t.Fatalf("got (%f, %f), want (%f, %f)", m.State.Position.X, m.State.Position.Y, wantX, wantY)
	}
	if m.State.Time < elapsed-1e-9 {
		t.Fatalf("time not advanced: %f", m.State.Time)
	}
}

// TestMomentum: with zero applied moment, world-frame angular momentum is
// conserved even while the body tumbles.
func TestMomentum(t *testing.T) {
	m := New(block(), Environment{Frame: scene, Chart: scene}, World{})
	m.Gravity = 0
	m.State.Omega = Vec3{X: 1.0, Y: 0.3, Z: 2.0}
	m.weigh()
	initial := m.State.Attitude.Rotate(m.inertia.Apply(m.State.Omega))
	for i := 0; i < 240*10; i++ {
		m.Step(Inputs{})
	}
	final := m.State.Attitude.Rotate(m.inertia.Apply(m.State.Omega))
	if final.Subtract(initial).Length() > 1e-3*initial.Length() {
		t.Fatalf("angular momentum drifted: %+v -> %+v", initial, final)
	}
}

// TestDzhanibekov: a spin about the intermediate principal axis (z here:
// 600 between 200 and 1000) is unstable and must flip, proving the inertia
// coupling terms are right.
func TestDzhanibekov(t *testing.T) {
	m := New(block(), Environment{Frame: scene, Chart: scene}, World{})
	m.Gravity = 0
	m.State.Omega = Vec3{X: 0.001, Y: 0.001, Z: 3.0} // intermediate axis + tiny perturbation
	flipped := false
	for i := 0; i < 240*120 && !flipped; i++ {
		m.Step(Inputs{})
		if m.State.Omega.Z < -1.0 {
			flipped = true // the tumble reversed the spin axis
		}
	}
	if !flipped {
		t.Fatal("no Dzhanibekov flip: inertia coupling is wrong")
	}
	// A stable-axis spin (largest moment, y) must NOT flip.
	m = New(block(), Environment{Frame: scene, Chart: scene}, World{})
	m.Gravity = 0
	m.State.Omega = Vec3{X: 0.001, Y: 3.0, Z: 0.001}
	for i := 0; i < 240*120; i++ {
		m.Step(Inputs{})
		if m.State.Omega.Y < 0 {
			t.Fatal("stable-axis spin flipped")
		}
	}
}

// TestHold: a no-force, no-gravity, no-rotation run holds state constant.
func TestHold(t *testing.T) {
	m := New(block(), Environment{Frame: scene, Chart: scene}, World{})
	m.Gravity = 0
	m.State.Position = Vec3{X: 5000, Y: 3000, Z: -2000}
	m.State.Velocity = Vec3{}
	before := m.State
	for i := 0; i < 240; i++ {
		m.Step(Inputs{})
	}
	after := m.State
	// Each step works level under the block and goes back: the round trip
	// costs the last bits of a coordinate, and nothing more.
	if after.Position.Subtract(before.Position).Length() > 1e-9 || after.Velocity != before.Velocity ||
		math.Abs(after.Attitude.W-before.Attitude.W)+math.Abs(after.Attitude.X-before.Attitude.X)+math.Abs(after.Attitude.Y-before.Attitude.Y)+math.Abs(after.Attitude.Z-before.Attitude.Z) > 1e-12 ||
		after.Omega != before.Omega || after.Fuel != before.Fuel {
		t.Fatalf("state drifted with no forces:\n%+v\n%+v", before, after)
	}
}

// TestFuelShift: burning fuel moves the CG toward the empty CG and reduces
// mass (weigh coherence).
func TestFuelShift(t *testing.T) {
	a := block()
	a.Mass.Fuel = 500
	a.Center = Vec3{X: 1}
	a.Tank = Vec3{X: -2}
	m := New(a, Environment{Frame: scene, Chart: scene}, World{})
	m.weigh()
	if math.Abs(m.mass-1500) > 1e-9 {
		t.Fatalf("mass %f", m.mass)
	}
	full := m.center.X
	m.State.Fuel = 0
	m.weigh()
	if m.center.X <= full {
		t.Fatalf("CG did not move toward the empty CG: %f -> %f", full, m.center.X)
	}
}

// TestCenter: the centre of mass a host draws the airframe from is the one the
// step flies about, before any step and after the stores change, and a store
// hung below the datum pulls it down by its share of the mass.
func TestCenter(t *testing.T) {
	a := block()
	a.Mass.Fuel = 0
	a.Stores = []Store{{Name: "tank", Mass: 250}}
	a.Points = []Point{{Name: "1", Position: Vec3{X: 0.5, Y: -1}}}
	m := New(a, Environment{Frame: scene, Chart: scene}, World{})
	if c := m.Center(); c != (Vec3{}) {
		t.Fatalf("clean: centre %+v, want the empty jet's, the datum", c)
	}
	m.Fit(Fitting{0})
	m.Stores(1)
	got := m.Center()
	want := Vec3{X: 0.5 * 250 / 1250, Y: -250.0 / 1250}
	if math.Abs(got.X-want.X) > 1e-12 || math.Abs(got.Y-want.Y) > 1e-12 || got.Z != 0 {
		t.Fatalf("loaded, before a step: centre %+v, want %+v", got, want)
	}
	m.Step(Inputs{})
	if m.Center() != m.center {
		t.Fatalf("after a step: Center %+v, the step's %+v", m.Center(), m.center)
	}
}

// TestAllocations: the hot path must not allocate.
func TestAllocations(t *testing.T) {
	m := New(block(), Environment{Frame: scene, Chart: scene}, World{})
	in := Inputs{Throttle: 0.8, Pitch: 0.2}
	if avg := testing.AllocsPerRun(1000, func() { m.Step(in) }); avg != 0 {
		t.Fatalf("Step allocates: %f allocations per run", avg)
	}
}

// TestEngineGuard: an airframe declaring more than four engines must fail
// loudly at construction, not index out of range mid-flight.
func TestEngineGuard(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("five engines were accepted")
		}
	}()
	a := block()
	a.Engines = make([]Engine, 5)
	New(a, Environment{Frame: scene, Chart: scene}, World{})
}

// TestStoreGuard: points past the attach mask's reach must fail loudly at
// construction. Both overruns beyond it are silent - the client drops the low
// bits of a mask spanning more than a double's mantissa, and Go's own shift
// yields zero past bit 63 - so the store simply never attaches, weighs or
// drags, and every test still passes.
func TestStoreGuard(t *testing.T) {
	refused := func(count int) (refused bool) {
		defer func() { refused = recover() != nil }()
		a := block()
		a.Points = make([]Point, count)
		New(a, Environment{Frame: scene, Chart: scene}, World{})
		return
	}
	if refused(Attachments) {
		t.Fatalf("exactly %d points were refused", Attachments)
	}
	if !refused(Attachments + 1) {
		t.Fatalf("%d points were accepted", Attachments+1)
	}
}

// TestStoreMaskRoundTrips: the ceiling is where it is because the mask crosses
// to the client as a JavaScript number and comes back composed of added powers
// of two. This asserts that arithmetic directly: every bit the ceiling allows
// survives a float64 round trip, and the first bit past it does not - so a
// ceiling raised without changing how the mask travels fails here rather than
// in a fight.
func TestStoreMaskRoundTrips(t *testing.T) {
	full := uint64(0)
	for bit := 0; bit < Attachments; bit++ {
		full |= 1 << uint(bit)
	}
	if uint64(float64(full)) != full {
		t.Fatalf("a full %d-bit mask does not survive a float64: %d became %d", Attachments, full, uint64(float64(full)))
	}
	// The shift count is deliberately a variable: as a constant, 1<<64 does not
	// compile, and a package that fails to build reports a raised ceiling as a
	// broken test file rather than as the assertion it is.
	past := Attachments
	over := full | uint64(1)<<uint(past)
	if uint64(float64(over)) == over {
		t.Fatalf("bit %d survives a float64, so the ceiling is too low", past)
	}
}

// TestIntervalCompression: single player's time compression steps the model at
// up to 1/60 s, four times Dt, and the jet must still fly the same flight. Over
// 32 s of each case the longer step stays within 3 degrees of attitude and 1%
// of the distance of the Dt reference (measured worst: 1.6 degrees and 0.4% in
// a 60 degree turn), and on the deck it launches and traps as the reference
// does. At 1/30 s the turn drifts 30 degrees and level cruise breaks at 1/15 s.
func TestIntervalCompression(t *testing.T) {
	type sample struct{ position, nose, up Vec3 }
	fly := func(h float64, speed, height float64, inputs func(float64) Inputs) []sample {
		m := New(Fighter, Environment{Frame: scene, Chart: scene}, World{})
		m.Interval = h
		m.State = Level(m, Vec3{Y: height}, Vec3{X: 1}, speed, 3000)
		out := []sample{}
		every := int(math.Round(0.5 / h))
		for i := 0; i <= int(math.Round(32/h)); i++ {
			if i%every == 0 {
				out = append(out, sample{m.State.Position, m.State.Attitude.Rotate(Vec3{X: 1}), m.State.Attitude.Rotate(Vec3{Y: 1})})
			}
			m.Step(inputs(float64(i) * h))
		}
		return out
	}
	angle := func(a, b Vec3) float64 {
		return math.Acos(math.Max(-1, math.Min(1, a.Normalize().Dot(b.Normalize())))) * 180 / math.Pi
	}
	for _, c := range []struct {
		name          string
		speed, height float64
		inputs        func(float64) Inputs
	}{
		{"cruise", 230, 6000, func(float64) Inputs { return Inputs{Throttle: 0.85} }},
		{"turn", 200, 5000, func(s float64) Inputs {
			if s < 1.2 {
				return Inputs{Throttle: 1, Roll: 0.8}
			}
			return Inputs{Throttle: 1, Pitch: 0.45}
		}},
		{"pull", 230, 5000, func(float64) Inputs { return Inputs{Throttle: 1, Reheat: 1, Pitch: 1} }},
		{"roll", 200, 5000, func(s float64) Inputs {
			if s < 4 {
				return Inputs{Throttle: 0.9, Roll: 1}
			}
			return Inputs{Throttle: 0.9}
		}},
		{"climb", 220, 3000, func(s float64) Inputs {
			if s < 3 {
				return Inputs{Throttle: 1, Reheat: 1, Pitch: 0.4}
			}
			return Inputs{Throttle: 1, Reheat: 1}
		}},
	} {
		reference, compressed := fly(Dt, c.speed, c.height, c.inputs), fly(1.0/60, c.speed, c.height, c.inputs)
		flown, position, attitude := 0.0, 0.0, 0.0
		for i := range reference {
			if i > 0 {
				flown += reference[i].position.Subtract(reference[i-1].position).Length()
			}
			position = math.Max(position, compressed[i].position.Subtract(reference[i].position).Length())
			attitude = math.Max(attitude, math.Max(angle(compressed[i].nose, reference[i].nose), angle(compressed[i].up, reference[i].up)))
		}
		if attitude > 3 || position > 0.01*flown {
			t.Errorf("%s at 1/60 s: %.0f m (%.2f%% of %.0f m) and %.2f degrees from the Dt reference", c.name, position, 100*position/flown, flown, attitude)
		}
	}

	// The deck: the catapult shot and the trap, at Dt and at 1/60 s.
	shot := func(h float64) (release, speed float64) {
		m := aboard()
		m.Interval = h
		park(m, 42.7, -0.6)
		for i := 0; i < int(math.Round(2/h)); i++ {
			m.Step(Inputs{Gear: true})
		}
		m.State.Engine[0] = EngineState{Spool: 1}
		m.State.Engine[1] = EngineState{Spool: 1}
		release = -1
		for i := 0; i < int(math.Round(6/h)); i++ {
			m.Step(Inputs{Gear: true, Throttle: 1, Reheat: 1, Launch: float64(i)*h > 1})
			if m.State.Gear.Catapult < 0 && release < 0 && float64(i)*h > 1 {
				release, speed = float64(i)*h, m.State.Velocity.Length()
			}
		}
		return release, speed
	}
	trap := func(h float64) (wire int, speed, x float64) {
		m := aboard()
		m.Interval = h
		approach(m, 0)
		wire = -1
		for i := 0; i < int(math.Round(10/h)); i++ {
			throttle := 0.5
			if wire >= 0 {
				throttle = 0
			}
			m.Step(Inputs{Gear: true, Hook: true, Flap: 2, Throttle: throttle})
			if m.State.Gear.Contact >= 0 {
				t.Fatalf("trap at %.4f s steps: probe %d fired", h, m.State.Gear.Contact)
			}
			if m.State.Gear.Wire >= 0 {
				wire = m.State.Gear.Wire
			}
		}
		return wire, m.State.Velocity.Length(), m.State.Position.X
	}
	at, speed := shot(Dt)
	stretched, fast := shot(1.0 / 60)
	if stretched < 0 || math.Abs(stretched-at) > 0.05 || math.Abs(fast-speed) > 1 {
		t.Errorf("catapult at 1/60 s released at %.2f s and %.1f m/s, the Dt reference at %.2f s and %.1f m/s", stretched, fast, at, speed)
	}
	wire, _, _ := trap(Dt)
	if caught, stopped, x := trap(1.0 / 60); caught != wire || stopped > 3 || x > 60 {
		t.Errorf("trap at 1/60 s: wire %d (reference %d), %.1f m/s at x=%.0f", caught, wire, stopped, x)
	}
}
