// Mochi world: Damage application tests
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

// Stage-1 gates for #78: the flight core APPLIES damage correctly. Damage
// decisions are the battle package's business and are tested there.

package flight_test

import (
	"math"
	"testing"

	"world/games/air/aircraft/fa18c"
	"world/games/air/flight"
)

func cruising(t *testing.T) *flight.Model {
	t.Helper()
	m := flight.New(fa18c.Airframe, flight.Environment{Frame: scene, Chart: scene}, flight.World{Sea: 0})
	m.State = flight.Level(m, flight.Vec3{Y: 2000}, flight.Vec3{X: 1}, 180, fa18c.Airframe.Mass.Fuel*0.7)
	return m
}

// wing returns the flattened element index range of the wing on one side.
func wing(a *flight.Airframe, side float64) (int, int) {
	base := 0
	for si := range a.Surfaces {
		s := &a.Surfaces[si]
		if s.Kind == flight.Wing && s.Side == side {
			return base, base + len(s.Elements)
		}
		base += len(s.Elements)
	}
	return -1, -1
}

// TestElementLossRolls: killing one wing's outboard elements must roll the
// jet toward that wing, mirror-symmetric between sides — lift asymmetry
// emerging from geometry, not scripted moments. The absolute visual sign is
// a stage-4 (eyes-on) check; here we gate on asymmetry and symmetry.
func TestElementLossRolls(t *testing.T) {
	rate := func(side float64) float64 {
		m := cruising(t)
		m.Direct = true // raw airframe: the FCS would fight the asymmetry and mask the physics
		first, last := wing(fa18c.Airframe, side)
		if first < 0 {
			t.Fatalf("no wing found for side %+.0f", side)
		}
		m.State.Damage.Element = make([]float64, flight.Elements)
		for i := (first + last) / 2; i < last; i++ {
			m.State.Damage.Element[i] = 1 // outboard half gone
		}
		// One second: long enough for roll inertia to answer the lost lift. A shorter
		// window reads the spawn transient instead of the damage.
		for i := 0; i < 240; i++ {
			m.Step(flight.Inputs{Throttle: 0.5})
		}
		return m.State.Omega.X
	}
	left, right := rate(-1), rate(1)
	if math.Abs(left) < 0.2 {
		t.Fatalf("wing loss produced no meaningful roll: %.3f rad/s after 1 s", left)
	}
	if math.Abs(left+right) > 0.02 {
		t.Fatalf("wing loss must be mirror-symmetric: left-damaged %.3f, right-damaged %.3f", left, right)
	}
}

// TestJamFreezes: a fully jammed stabilator holds its deflection against
// commands; the healthy one keeps moving.
func TestJamFreezes(t *testing.T) {
	m := cruising(t)
	for i := 0; i < 60; i++ {
		m.Step(flight.Inputs{Throttle: 0.5})
	}
	m.State.Damage.Jam = make([]float64, flight.Channels)
	m.State.Damage.Jam[flight.ChannelStabilatorLeft] = 1
	held := m.State.Fcs.Stabilator.Left
	for i := 0; i < 240; i++ {
		m.Step(flight.Inputs{Throttle: 0.5, Pitch: 1})
	}
	if math.Abs(m.State.Fcs.Stabilator.Left-held) > 1e-9 {
		t.Fatalf("jammed stabilator moved: %.4f -> %.4f", held, m.State.Fcs.Stabilator.Left)
	}
	if math.Abs(m.State.Fcs.Stabilator.Right-held) < 1e-3 {
		t.Fatal("healthy stabilator should have answered the pitch command")
	}
}

// TestLeakFlameout: a leak drains the tanks and the engines flame out —
// no thrust, no reheat, forever.
func TestLeakFlameout(t *testing.T) {
	m := cruising(t)
	m.State.Fuel = 20
	m.State.Damage.Leak = 50 // catastrophic leak: dry in under a second
	full := flight.Inputs{Throttle: 1, Reheat: 1}
	for i := 0; i < 240*3; i++ {
		m.Step(full)
	}
	if m.State.Fuel > 0 {
		t.Fatalf("leak failed to drain the tanks: %.1f kg left", m.State.Fuel)
	}
	if m.State.Engine[0].Spool > 0.05 || m.State.Engine[0].Reheat > 0.01 {
		t.Fatalf("flameout failed: spool %.3f reheat %.3f on dry tanks", m.State.Engine[0].Spool, m.State.Engine[0].Reheat)
	}
}

// TestEncodeDamage: the full damage state survives the wire bit-exact, and
// a pristine state round-trips to nil slices (no allocation, stable).
func TestEncodeDamage(t *testing.T) {
	s := flight.State{}
	s.Damage.Element = make([]float64, flight.Elements)
	s.Damage.Element[7] = 0.5
	s.Damage.Element[33] = 1
	s.Damage.Jam = make([]float64, flight.Channels)
	s.Damage.Jam[flight.ChannelRudder] = 0.5
	s.Damage.Loss = 300
	s.Damage.Stress = 2.5
	s.Damage.Shift = flight.Vec3{Z: -0.08} // the shed-wing CG walk
	buffer := make([]float64, flight.Size)
	if n := s.Encode(buffer); n != flight.Size {
		t.Fatalf("Encode returned %d, want %d", n, flight.Size)
	}
	back := flight.Decode(buffer)
	if back.Damage.Element[7] != 0.5 || back.Damage.Element[33] != 1 || back.Damage.Jam[flight.ChannelRudder] != 0.5 || back.Damage.Loss != 300 || back.Damage.Stress != 2.5 {
		t.Fatal("damage did not survive the round trip")
	}
	if back.Damage.Shift != (flight.Vec3{Z: -0.08}) {
		t.Fatal("the CG shift did not survive the round trip")
	}
	clean := flight.Decode(make([]float64, flight.Size))
	if clean.Damage.Element != nil || clean.Damage.Jam != nil {
		t.Fatal("a pristine wire must decode to nil slices")
	}
}

// TestShiftRolls: the shed-wing CG walk (Damage.Shift) must roll the jet,
// mirror-symmetric. No element damage, so the CG path is isolated.
func TestShiftRolls(t *testing.T) {
	rate := func(shift float64) float64 {
		m := cruising(t)
		m.Direct = true
		m.State.Damage.Shift = flight.Vec3{Z: shift}
		for i := 0; i < 48; i++ { // 0.2 s
			m.Step(flight.Inputs{Throttle: 0.5})
		}
		return m.State.Omega.X
	}
	left, right := rate(-0.3), rate(0.3)
	if math.Abs(left) < 0.05 {
		t.Fatalf("a 30 cm CG walk produced no meaningful roll: %.3f rad/s after 0.2 s", left)
	}
	if math.Abs(left+right) > 0.01 {
		t.Fatalf("the CG roll must be mirror-symmetric: %.3f vs %.3f", left, right)
	}
}

// TestEngineLossSlows: a dead engine must cost measurable acceleration —
// probed like TestLossLightens, in Direct mode at full throttle.
func TestEngineLossSlows(t *testing.T) {
	gain := func(damage float64) float64 {
		m := cruising(t)
		m.Direct = true
		m.State.Damage.Engine[0] = damage
		start := m.State.Velocity.Length()
		for i := 0; i < 240; i++ { // 1 s at full throttle
			m.Step(flight.Inputs{Throttle: 1})
		}
		return m.State.Velocity.Length() - start
	}
	healthy, wounded := gain(0), gain(1)
	if wounded >= healthy*0.75 {
		t.Fatalf("losing an engine must cost real acceleration: %.2f vs %.2f m/s gained", wounded, healthy)
	}
}

// stalls decelerates at idle under an altitude-holding stick and returns the
// speed at sink onset — the operational stall, damaged or not. Symmetric
// damage keeps the wings level so the same governor serves both cases.
func stalls(t *testing.T, wound func(*flight.Model)) float64 {
	t.Helper()
	m := flight.New(fa18c.Airframe, flight.Environment{Frame: scene, Chart: scene}, flight.World{Sea: 0})
	m.State = flight.Level(m, flight.Vec3{Y: 2000}, flight.Vec3{X: 1}, 145, fa18c.Airframe.Mass.Fuel*0.5)
	wound(m)
	altitude := m.State.Position.Y
	// The slowest speed at which the jet still ARRESTS its descent. A fixed
	// height-loss rule cannot separate the stall from the entry: the idle entry
	// dips ~60 m, then holds altitude for another 15 s.
	held := m.State.Velocity.Length()
	stick := 0.0
	for i := 0; i < 240*180; i++ {
		s := &m.State
		stick = clamped(stick+clamped(((altitude-s.Position.Y)*0.002-s.Velocity.Y*0.02-stick*4)*0.002, -0.004, 0.004), -0.5, 1)
		m.Step(flight.Inputs{Throttle: 0, Pitch: stick})
		if s.Velocity.Y >= 0 {
			held = s.Velocity.Length()
		}
		if altitude-s.Position.Y > 400 {
			return held // departed for good; nothing later is level flight
		}
	}
	return held
}

func clamped(v float64, low float64, high float64) float64 {
	return math.Max(low, math.Min(high, v))
}

// TestWingLossStalls: losing the INBOARD wing structure (both sides, so the jet
// stays level) must wreck slow flight. Inboard is the gate because symmetric
// OUTBOARD clipping inverts the flown onset - see aero.go pass 1.
func TestWingLossStalls(t *testing.T) {
	pristine := stalls(t, func(m *flight.Model) {})
	clipped := stalls(t, func(m *flight.Model) {
		m.State.Damage.Element = make([]float64, flight.Elements)
		for _, side := range []float64{-1, 1} {
			first, last := wing(fa18c.Airframe, side)
			if first < 0 {
				t.Fatalf("no wing found for side %+.0f", side)
			}
			for i := first; i < (first+last)/2; i++ {
				m.State.Damage.Element[i] = 1
			}
		}
	})
	if clipped < pristine*1.2 {
		t.Fatalf("gutted wings must wreck slow flight: sink onset %.1f vs %.1f m/s pristine", clipped, pristine)
	}
}

// TestJamBluntsPitch: with BOTH stabilators frozen the full-aft pull must
// lose most of its pitch rate — the surface-level freeze (TestJamFreezes)
// has to become a flying consequence.
func TestJamBluntsPitch(t *testing.T) {
	pull := func(jam bool) float64 {
		m := cruising(t)
		for i := 0; i < 240; i++ { // settle the trim first
			m.Step(flight.Inputs{Throttle: 0.5})
		}
		if jam {
			m.State.Damage.Jam = make([]float64, flight.Channels)
			m.State.Damage.Jam[flight.ChannelStabilatorLeft] = 1
			m.State.Damage.Jam[flight.ChannelStabilatorRight] = 1
		}
		peak := 0.0
		for i := 0; i < 240*3/2; i++ { // 1.5 s of full aft stick
			m.Step(flight.Inputs{Throttle: 0.5, Pitch: 1})
			if rate := math.Abs(m.State.Omega.Z); rate > peak {
				peak = rate
			}
		}
		return peak
	}
	healthy, jammed := pull(false), pull(true)
	if jammed >= healthy*0.35 {
		t.Fatalf("jammed stabilators must blunt the pull: peak %.3f vs %.3f rad/s", jammed, healthy)
	}
}

// TestLossLightens: shed mass reduces total weight — probed through thrust
// response (F = ma) in Direct mode, where no control loop can mask it.
func TestLossLightens(t *testing.T) {
	gain := func(loss float64) float64 {
		m := cruising(t)
		m.Direct = true
		m.State.Damage.Loss = loss
		start := m.State.Velocity.Length()
		for i := 0; i < 240; i++ { // 1 s at full throttle
			m.Step(flight.Inputs{Throttle: 1})
		}
		return m.State.Velocity.Length() - start
	}
	pristine, lighter := gain(0), gain(3000)
	if lighter <= pristine*1.05 {
		t.Fatalf("a 3 t lighter jet must out-accelerate the pristine one: %.2f vs %.2f m/s gained", lighter, pristine)
	}
}

// runway builds a jet standing (or descending onto) a paved strip.
func runway(sink float64, speed float64) *flight.Model {
	world := flight.World{Sea: -10, Fields: []flight.Field{{Height: 0, Strips: []flight.Strip{{A: flight.Vec3{X: -2000}, B: flight.Vec3{X: 4000}, Width: 60}}}}}
	m := flight.New(fa18c.Airframe, flight.Environment{Frame: scene, Chart: scene}, world)
	m.State.Position = flight.Vec3{Y: 0.37 - fa18c.Airframe.Gear.Left.Attach.Y} // the mains 0.37 m off the pavement: the fall must not add sink the test didn't ask for
	m.State.Velocity = flight.Vec3{X: speed, Y: -sink}
	m.State.Attitude = flight.Look(flight.Vec3{X: 1})
	m.State.Fuel = 2000
	m.State.Gear = flight.GearState{Extension: 1, Catapult: -1, Stroke: -1, Wire: -1, Contact: -1}
	return m
}

func worst(m *flight.Model) float64 {
	return math.Max(m.State.Damage.Gear[0], math.Max(m.State.Damage.Gear[1], m.State.Damage.Gear[2]))
}

// TestHardLandingWounds: the land-or-crash binary becomes gear STATES — a
// firm carrier-style arrival is free, a hard one blows tyres, a brutal one
// folds the leg (#78).
func TestHardLandingWounds(t *testing.T) {
	arrive := func(sink float64) float64 {
		m := runway(sink, 60)
		for i := 0; i < 240*3; i++ {
			m.Step(flight.Inputs{Gear: true})
		}
		return worst(m)
	}
	if d := arrive(5); d != 0 {
		t.Fatalf("a 5 m/s arrival is inside the oleo rating and must be free: damage %.2f", d)
	}
	hard := arrive(9)
	if hard <= flight.GearTyre || hard > flight.GearCollapse {
		t.Fatalf("a 9 m/s arrival should blow tyres without folding: damage %.2f", hard)
	}
	brutal := arrive(13)
	if brutal <= flight.GearCollapse {
		t.Fatalf("a 13 m/s arrival must fold the gear: damage %.2f", brutal)
	}
}

// TestCraterBreaksGear: a BLU-111's contact crater (4 m across, 1.3 m deep) on
// the runway ahead closes it (#40): a jet rolling into it at speed on its take-off roll
// strikes its far wall hard enough to fold a leg, one crawling through at
// taxi speed comes out whole, and an unbroken runway does the jet no harm.
func TestCraterBreaksGear(t *testing.T) {
	roll := func(speed float64, crater bool) float64 {
		m := runway(0, speed)
		if crater {
			m.World.Craters = []flight.Crater{{Position: flight.Vec3{X: 150}, Radius: 2, Depth: 1.3}}
		}
		for i := 0; i < 240*4; i++ {
			m.Step(flight.Inputs{Gear: true})
			if crater && speed > 50 && i%6 == 0 && m.State.Position.X > 130 && m.State.Position.X < 170 {
				t.Logf("x %.2f y %.3f vy %.2f wow %v gear %v", m.State.Position.X, m.State.Position.Y, m.State.Velocity.Y, m.State.Gear.Wow, m.State.Damage.Gear)
			}
		}
		return worst(m)
	}
	if d := roll(60, false); d != 0 {
		t.Fatalf("a clear runway at 60 m/s wounded the gear: damage %.2f", d)
	}
	if d := roll(60, true); d <= flight.GearCollapse {
		t.Fatalf("a crater met at 60 m/s must fold a leg: damage %.2f", d)
	}
	if d := roll(3, true); d > flight.GearTyre {
		t.Fatalf("a crater crawled through at 3 m/s blew a tyre: damage %.2f", d)
	}
}

// TestBlownTyreVeers: a blown main drags its side — the rollout pulls
// toward the wounded leg, mirror-symmetric.
func TestBlownTyreVeers(t *testing.T) {
	veer := func(leg int) float64 {
		m := runway(0, 55)
		m.State.Position.Y = 0.1
		m.State.Damage.Gear[leg] = 0.6
		for i := 0; i < 240*3; i++ {
			m.Step(flight.Inputs{Gear: true})
		}
		return m.State.Velocity.Z
	}
	left, right := veer(1), veer(2)
	if math.Abs(left) < 0.3 {
		t.Fatalf("a blown tyre pulled nothing: lateral %.2f m/s after 3 s", left)
	}
	if left*right >= 0 {
		t.Fatalf("the pull must mirror with the leg: left-blown %.2f, right-blown %.2f", left, right)
	}
}

// TestCollapsedLegSettles: a folded main drops its corner onto the belly
// skids — the jet leans and rests instead of exploding through the runway.
// The pilot holds the brakes, as on any stop: unbraked, ground idle's 6% of
// military thrust walks a jet along on its other wheels, as it creeps a
// parked one (TestRest holds them too).
func TestCollapsedLegSettles(t *testing.T) {
	m := runway(0, 0)
	m.State.Position.Y = 1
	m.State.Damage.Gear[1] = 1 // left main folded
	for i := 0; i < 240*8; i++ {
		m.Step(flight.Inputs{Gear: true, Brake: true})
	}
	right := m.State.Attitude.Rotate(flight.Vec3{Z: 1})
	bank := math.Atan2(right.Y, m.State.Attitude.Rotate(flight.Vec3{Y: 1}).Y) * 180 / math.Pi
	if math.IsNaN(bank) || m.State.Position.Y < -2 {
		t.Fatalf("the collapse blew up the integration: bank %.1f, y %.1f", bank, m.State.Position.Y)
	}
	if math.Abs(bank) < 1 {
		t.Fatalf("a folded left main must lean the jet: bank %.2f deg", bank)
	}
	if m.State.Velocity.Length() > 1 {
		t.Fatalf("the settled jet is still moving: %.1f m/s", m.State.Velocity.Length())
	}
}

// TestEncodeGear: per-strut damage survives the wire.
func TestEncodeGear(t *testing.T) {
	s := flight.State{}
	s.Damage.Gear = [3]float64{0.2, 0.8, 1}
	buffer := make([]float64, flight.Size)
	s.Encode(buffer)
	back := flight.Decode(buffer)
	if back.Damage.Gear != s.Damage.Gear {
		t.Fatalf("gear damage did not survive the round trip: %v", back.Damage.Gear)
	}
}

// TestEngineLossSavesFuel: a dead engine must stop drinking (#41). The fire
// drill's whole point — and single-engine range — depend on the flow scaling
// with the same health factor as the thrust; before this, a killed engine
// burned its full commanded flow while producing nothing.
func TestEngineLossSavesFuel(t *testing.T) {
	burned := func(damage float64) float64 {
		m := cruising(t)
		m.Direct = true
		m.State.Damage.Engine[0] = damage
		start := m.State.Fuel
		for i := 0; i < 240*10; i++ { // 10 s at full throttle
			m.Step(flight.Inputs{Throttle: 1})
		}
		return start - m.State.Fuel
	}
	healthy, wounded := burned(0), burned(1)
	if healthy <= 0 {
		t.Fatalf("healthy jet burned nothing (%.3f kg) — the probe is broken", healthy)
	}
	ratio := wounded / healthy
	if ratio > 0.65 || ratio < 0.35 {
		t.Fatalf("one dead engine of two should roughly halve the burn: %.2f kg vs %.2f kg (ratio %.2f)", wounded, healthy, ratio)
	}
	// Partial damage scales proportionally, exactly like the thrust does.
	half := burned(0.5)
	if half >= healthy || half <= wounded {
		t.Fatalf("half-damaged burn %.2f kg should sit between wounded %.2f and healthy %.2f", half, wounded, healthy)
	}
}

// TestGearOverspeed: extending the gear past its 250 KCAS placard wounds the
// legs (#49, NATOPS figure 4-2) — it was unlimited, a free speedbrake at any
// speed — while a normal pattern extension costs nothing.
func TestGearOverspeed(t *testing.T) {
	harm := func(speed float64) float64 {
		m := flight.New(fa18c.Airframe, flight.Environment{Frame: scene, Chart: scene, Seed: 1}, flight.World{Sea: 0})
		m.State = flight.Level(m, flight.Vec3{Y: 1000}, flight.Vec3{X: 1}, speed, fa18c.Airframe.Mass.Fuel*0.5)
		// NOT Direct: the FCS holds the attitude, so the speed only falls. In
		// Direct the nose drops at idle and the dive accelerates the jet back
		// through the placard, which is what it is measuring.
		for i := 0; i < 240*14; i++ { // 14 s with the handle down, idle so the speed only falls
			m.Step(flight.Inputs{Throttle: 0, Gear: true})
		}
		worst := 0.0
		for _, leg := range m.State.Damage.Gear {
			if leg > worst {
				worst = leg
			}
		}
		return worst
	}
	if pattern := harm(105); pattern > 0 { // ~196 KCAS falling: inside the placard throughout
		t.Fatalf("a pattern-speed extension must cost nothing: %.3f", pattern)
	}
	fast := harm(215) // ~400 KCAS falling: over the placard throughout
	if fast <= flight.GearTyre {
		t.Fatalf("a 400 kt extension must at least blow a tyre (>%.1f): %.3f", flight.GearTyre, fast)
	}
}

// TestUnprotectedBraking: with the ANTI SKID switch off (Bypass) a held brake on
// the ground past 100 kt blows both main tyres and stops short of folding the
// legs (NATOPS 2.10.3.2); anti-skid on, slower than that, no brake, the gear
// up on the belly, or a deck moving with the jet, and the tyres are untouched.
func TestUnprotectedBraking(t *testing.T) {
	brake := func(m *flight.Model, in flight.Inputs, seconds float64) *flight.Model {
		in.Gear = m.State.Gear.Extension > 0.5
		for i := 0; i < int(seconds*240); i++ {
			m.Step(in)
		}
		return m
	}
	roll := func(name string, m *flight.Model, in flight.Inputs) *flight.Model {
		brake(m, flight.Inputs{}, 0.5) // half a second to settle
		if !m.State.Gear.Wow {
			t.Fatalf("%s: never settled onto the surface", name)
		}
		return brake(m, in, 3)
	}
	m := runway(0, 130/1.9438)
	brake(m, flight.Inputs{}, 0.5)
	brake(m, flight.Inputs{Brake: true, Bypass: true}, 1)
	for _, leg := range []int{1, 2} {
		if d := m.State.Damage.Gear[leg]; d <= flight.GearTyre {
			t.Errorf("main %d after a second's unprotected braking at 130 kt: damage %.2f, want a blown tyre (over %.1f)", leg, d, flight.GearTyre)
		}
	}
	brake(m, flight.Inputs{Brake: true, Bypass: true}, 2)
	for _, leg := range []int{1, 2} {
		if d := m.State.Damage.Gear[leg]; d > flight.GearCollapse {
			t.Errorf("main %d after three seconds of it: damage %.2f, want the strut intact (to %.1f)", leg, d, flight.GearCollapse)
		}
	}
	if d := m.State.Damage.Gear[0]; d != 0 {
		t.Errorf("the nose wheel has no brake, yet took damage %.2f", d)
	}
	air := runway(0, 130/1.9438)
	air.State.Position.Y = 12 // the flare, the wheels ten metres up and the brakes already held
	brake(air, flight.Inputs{Brake: true, Bypass: true}, 0.5)
	if air.State.Gear.Wow {
		t.Fatal("the flare touched down")
	}
	if d := worst(air); d != 0 {
		t.Errorf("braking in the flare: damage %.2f, want none", d)
	}
	belly := runway(0, 130/1.9438)
	belly.State.Gear.Extension = 0
	belly.State.Position.Y = 1.4 // the keel a hand's breadth off the pavement
	// A deck steaming at 20 m/s under a jet rolling 85 kt across it: 124 kt over
	// the sea, but the wheels turn at the deck's speed, not the world's.
	boat := flight.New(fa18c.Airframe, flight.Environment{Frame: scene, Chart: scene}, flight.World{Sea: -10, Carrier: &flight.Carrier{Chart: scene,
		Position: flight.Vec3{Y: 19}, Speed: 20,
		Deck: []flight.Vec3{{X: -165, Z: -22}, {X: -165, Z: 22}, {X: 165, Z: 22}, {X: 165, Z: -22}},
	}})
	boat.State.Position = flight.Vec3{X: -150, Y: 22}
	boat.State.Velocity = flight.Vec3{X: 20 + 85/1.9438}
	boat.State.Attitude = flight.Look(flight.Vec3{X: 1})
	boat.State.Fuel = 2000
	boat.State.Gear = flight.GearState{Extension: 1, Catapult: -1, Stroke: -1, Wire: -1, Contact: -1}
	for name, run := range map[string]*flight.Model{
		"anti-skid on":    roll("anti-skid on", runway(0, 130/1.9438), flight.Inputs{Brake: true}),
		"no brake":        roll("no brake", runway(0, 130/1.9438), flight.Inputs{Bypass: true}),
		"below the speed": roll("below the speed", runway(0, 90/1.9438), flight.Inputs{Brake: true, Bypass: true}),
		"on the belly":    roll("on the belly", belly, flight.Inputs{Brake: true, Bypass: true}),
		"a moving deck":   roll("a moving deck", boat, flight.Inputs{Brake: true, Bypass: true}),
	} {
		if d := worst(run); d != 0 {
			t.Errorf("%s: damage %.2f, want none", name, d)
		}
	}
}

// TestGearHydraulics: the gear moves on HYD 2, the right engine's pump (NATOPS
// 2.7.1); with the right engine dead it neither extends nor retracts (NATOPS
// 15, HYD 2 failure), and the emergency extension free-falls it down in about
// 8 s whatever the hydraulics and holds it there against the handle (NATOPS
// 2.10.1.6).
func TestGearHydraulics(t *testing.T) {
	airborne := func(engine int) *flight.Model {
		m := flight.New(fa18c.Airframe, flight.Environment{Frame: scene, Chart: scene}, flight.World{Sea: -10})
		m.State = flight.Level(m, flight.Vec3{Y: 2000}, flight.Vec3{X: 1}, 120, 3000)
		if engine >= 0 {
			m.State.Damage.Engine[engine] = 1
		}
		return m
	}
	fly := func(m *flight.Model, in flight.Inputs, seconds float64) float64 {
		in.Throttle = 0.8
		for i := 0; i < int(seconds*240); i++ {
			m.Step(in)
		}
		return m.State.Gear.Extension
	}
	if e := fly(airborne(-1), flight.Inputs{Gear: true}, 5.5); e < 0.999 {
		t.Errorf("healthy jet: the gear came down to %.2f in 5.5 s", e)
	}
	if e := fly(airborne(0), flight.Inputs{Gear: true}, 5.5); e < 0.999 {
		t.Errorf("left engine dead, HYD 2 up: the gear came down to %.2f", e)
	}
	if e := fly(airborne(1), flight.Inputs{Gear: true}, 5.5); e != 0 {
		t.Errorf("right engine dead: the gear moved to %.2f without HYD 2", e)
	}
	down := airborne(1)
	down.State.Gear.Extension = 1
	if e := fly(down, flight.Inputs{}, 5.5); e != 1 {
		t.Errorf("right engine dead: the gear retracted to %.2f without HYD 2", e)
	}
	falling := airborne(1)
	if e := fly(falling, flight.Inputs{Emergency: true}, 4); e < 0.45 || e > 0.55 {
		t.Errorf("emergency extension at 4 s: %.2f, want about half of the 8 s free fall", e)
	}
	if e := fly(falling, flight.Inputs{Emergency: true}, 4.5); e != 1 {
		t.Errorf("emergency extension at 8.5 s: %.2f, want down and locked", e)
	}
	held := airborne(-1)
	fly(held, flight.Inputs{Emergency: true}, 9)
	if e := fly(held, flight.Inputs{Emergency: true, Gear: false}, 6); e != 1 {
		t.Errorf("handle UP after the emergency extension, HYD 2 up: the gear went to %.2f", e)
	}
}
