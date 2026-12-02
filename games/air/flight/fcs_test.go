// Mochi world: FCS gates
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package flight

import (
	"math"
	"testing"
)

// launch puts the model in clean level flight at speed, engines at mil.
func launch(m *Model, speed float64) {
	m.State.Position = Vec3{Y: 3000}
	m.State.Velocity = Vec3{X: speed}
	m.State.Attitude = Axis(Vec3{Z: 1}, 0.04)
	m.State.Omega = Vec3{}
	m.State.Fcs = FcsState{}
	m.State.Engine[0] = EngineState{Spool: 1}
	m.State.Engine[1] = EngineState{Spool: 1}
	m.State.Fcs.Normal = 1
}

// TestLimiter: full aft stick parks at the g and alpha limits without
// departing; releasing the stick returns the jet toward 1 g.
func TestLimiter(t *testing.T) {
	m := calm()
	launch(m, 240)
	peak, worstAlpha, worstBeta := 0.0, 0.0, 0.0
	for i := 0; i < 240*6; i++ {
		m.Step(Inputs{Pitch: 1, Throttle: 1, Reheat: 1})
		v := m.State.Attitude.Unrotate(m.State.Velocity)
		peak = math.Max(peak, m.State.Fcs.Normal)
		worstAlpha = math.Max(worstAlpha, alpha(v))
		worstBeta = math.Max(worstBeta, math.Abs(beta(v)))
	}
	if peak > m.Airframe.Limit.Positive+0.6 {
		t.Fatalf("g limiter busted: peak %f", peak)
	}
	if peak < 4.0 {
		t.Fatalf("full aft stick should reach serious g: peak %f", peak)
	}
	if worstAlpha > m.Airframe.Limit.Alpha+6*math.Pi/180 {
		t.Fatalf("alpha limiter busted: %f rad", worstAlpha)
	}
	if worstBeta > 20*math.Pi/180 {
		t.Fatalf("departed in yaw: beta %f", worstBeta)
	}
}

// TestOverride: the paddle switch buys g beyond the limiter and records the
// overstress exposure.
func TestOverride(t *testing.T) {
	// At high dynamic pressure the g limiter is the binding constraint
	// (lift could pull far past it) — which is exactly where the paddle
	// switch matters. At lower speeds physics binds first and the paddle
	// honestly buys nothing.
	m := calm()
	launch(m, 310)
	limited := 0.0
	for i := 0; i < 240*4; i++ {
		m.Step(Inputs{Pitch: 1, Throttle: 1, Reheat: 1})
		limited = math.Max(limited, m.State.Fcs.Normal)
	}
	launch(m, 310)
	m.State.Damage.Stress = 0
	overridden := 0.0
	for i := 0; i < 240*4; i++ {
		m.Step(Inputs{Pitch: 1, Override: true, Throttle: 1, Reheat: 1})
		overridden = math.Max(overridden, m.State.Fcs.Normal)
	}
	if overridden < limited+0.8 {
		t.Fatalf("override bought nothing: %f vs %f", overridden, limited)
	}
	if m.State.Damage.Stress <= 0 {
		t.Fatal("overstress exposure not recorded")
	}
}

// TestHandsOff: stick free, the FCS holds ~1 g wings level while the jet
// decelerates power-off.
func TestHandsOff(t *testing.T) {
	m := calm()
	launch(m, 200)
	for i := 0; i < 240*8; i++ {
		m.Step(Inputs{Throttle: 0.62})
	}
	if math.IsNaN(m.State.Position.Y) {
		t.Fatal("diverged")
	}
	if math.Abs(m.State.Fcs.Normal-1) > 0.4 {
		t.Fatalf("not holding 1 g hands-off: %f", m.State.Fcs.Normal)
	}
	p, _, r := rates(m.State.Omega)
	if math.Abs(p) > 0.15 || math.Abs(r) > 0.15 {
		t.Fatalf("wandering hands-off: p %f r %f", p, r)
	}
}

// TestRoll: the roll-rate command delivers fighter-class rate and stops
// crisply on release.
func TestRoll(t *testing.T) {
	m := calm()
	launch(m, 200)
	best := 0.0
	for i := 0; i < 240*2; i++ {
		m.Step(Inputs{Roll: 1, Throttle: 0.8})
		p, _, _ := rates(m.State.Omega)
		best = math.Max(best, p)
	}
	t.Logf("peak roll rate %.0f°/s", best*180/math.Pi)
	if best < 2.3 || best > 4.4 {
		t.Fatalf("roll rate %.0f°/s outside the NATOPS-class 132-252°/s full-stick band", best*180/math.Pi)
	}
	for i := 0; i < 240*2; i++ {
		m.Step(Inputs{})
	}
	p, _, _ := rates(m.State.Omega)
	if math.Abs(p) > 0.3 {
		t.Fatalf("roll does not stop on release: %f", p)
	}
}

// TestProSpin: crossed controls at low speed and high alpha are refused —
// no yaw departure, and neutral sticks recover.
func TestProSpin(t *testing.T) {
	m := calm()
	launch(m, 95)
	worst := 0.0
	for i := 0; i < 240*5; i++ {
		m.Step(Inputs{Pitch: 1, Roll: 1, Yaw: -1, Throttle: 0.8})
		v := m.State.Attitude.Unrotate(m.State.Velocity)
		worst = math.Max(worst, math.Abs(beta(v)))
	}
	if worst > 25*math.Pi/180 {
		t.Fatalf("yaw departure: beta %f rad", worst)
	}
	for i := 0; i < 240*4; i++ {
		m.Step(Inputs{})
	}
	_, _, r := rates(m.State.Omega)
	if math.Abs(r) > 0.4 || math.IsNaN(m.State.Position.Y) {
		t.Fatalf("no clean recovery: r %f", r)
	}
}

// TestRudderAlphaSchedule: pedal authority GROWS with alpha (#45, NATOPS
// 2.8.2.8) - half throw low, full available high.
func TestRudderAlphaSchedule(t *testing.T) {
	m := New(Fighter, Environment{Frame: scene, Chart: scene, Seed: 1}, World{Sea: 0})
	var f FcsState
	deflect := func(alpha float64) float64 {
		f = FcsState{}
		return math.Abs(m.yaw(1, 0, alpha, 0, 0, &f))
	}
	low, high := deflect(0.05), deflect(0.60)
	throw := Fighter.Control.Throw.Rudder
	if low > 0.65*throw {
		t.Fatalf("low alpha should give roughly half throw: %.1f of %.1f deg", low*180/math.Pi, throw*180/math.Pi)
	}
	if high <= low*1.4 {
		t.Fatalf("authority must GROW with alpha: %.2f rad at 34 deg vs %.2f at 3 deg", high, low)
	}
}

// TestPedalRollsAtHighAlpha: above 25 deg alpha the pedal feeds the roll
// command like the stick (NATOPS 11.1.8) — before #45 combined stick+pedal
// measured identical to stick alone at every alpha.
func TestPedalRollsAtHighAlpha(t *testing.T) {
	differential := func(alpha, pedal float64) float64 {
		m := New(Fighter, Environment{Frame: scene, Chart: scene, Seed: 1}, World{Sea: 0})
		m.State = Level(m, Vec3{Y: 3000}, Vec3{X: 1}, 90, Fighter.Mass.Fuel*0.5)
		// Pitch the nose up so the flow arrives alpha below it.
		m.State.Attitude = Axis(Vec3{Z: 1}, alpha).Multiply(m.State.Attitude)
		for i := 0; i < 30; i++ {
			m.Step(Inputs{Throttle: 0.8, Yaw: pedal})
		}
		return math.Abs(m.State.Fcs.Aileron.Left - m.State.Fcs.Aileron.Right)
	}
	if high := differential(0.55, 1); high < 0.02 {
		t.Fatalf("full pedal at 31 deg alpha must move the rolling surfaces: %.3f rad differential", high)
	}
	// At low alpha the interconnect is off: what differential remains is the
	// roll damper trimming the dihedral roll the pedal's sideslip induces (Cl_beta
	// at its flight-measured value), a small fraction of the interconnect's.
	if high, low := differential(0.55, 1), differential(0.05, 1); low > 0.15*high {
		t.Fatalf("pedal at 3 deg alpha commands roll: %.3f rad differential against %.3f at 31 deg", low, high)
	}
}

// TestRollingReduction: a rolling pull is limited BELOW a straight one (#46,
// NATOPS 11.1.7 — up to 80% NzREF at full lateral stick). It measured the
// opposite before: full-lateral pulls exceeded the straight ceiling by half
// a g through the differential stabilator.
func TestRollingReduction(t *testing.T) {
	peak := func(roll float64) float64 {
		m := New(Fighter, Environment{Frame: scene, Chart: scene, Seed: 1}, World{Sea: 0})
		m.State = Level(m, Vec3{Y: 3000}, Vec3{X: 1}, 300, Fighter.Mass.Fuel*0.7)
		top := 0.0
		for i := 0; i < 240*4; i++ { // 4 s of full aft stick
			m.Step(Inputs{Throttle: 1, Pitch: 1, Roll: roll})
			if m.State.Fcs.Normal > top {
				top = m.State.Fcs.Normal
			}
		}
		return top
	}
	straight, rolling := peak(0), peak(1)
	if rolling >= straight {
		t.Fatalf("full-lateral pull must peak BELOW the straight pull: %.2f vs %.2f g", rolling, straight)
	}
	if rolling < straight*0.72 || rolling > straight*0.92 {
		t.Fatalf("the rolling reduction is ~20%%: %.2f vs %.2f g (%.0f%%)", rolling, straight, 100*rolling/straight)
	}
}

// TestNegativeFloorFixed: the negative command floor does not schedule with
// gross weight (NATOPS 11.1.7: "fixed at negative 3 g's for all gross
// weights") — only the positive side does.
func TestNegativeFloorFixed(t *testing.T) {
	m := New(Fighter, Environment{Frame: scene, Chart: scene, Seed: 1}, World{Sea: 0})
	m.State = Level(m, Vec3{Y: 3000}, Vec3{X: 1}, 250, Fighter.Mass.Fuel)                        // full internal...
	m.Stores(Fighter.Default | mask(t, "pylon3", "tank3", "pylon5", "tank5", "pylon7", "tank7")) // ...plus three tanks: heavy enough that a weight-scaled floor would stop at -2.4
	least := 1.0
	for i := 0; i < 240*3; i++ {
		m.Step(Inputs{Throttle: 1, Pitch: -1})
		if m.State.Fcs.Normal < least {
			least = m.State.Fcs.Normal
		}
	}
	if least > -2.55 {
		t.Fatalf("heavy jet must still command toward -3 g, not a weight-scaled floor: reached %.2f g", least)
	}
}

// TestBrakeAutoRetract: airborne in the AUTO FLAPS UP mode the speedbrake
// stows itself above 6.0 g (NATOPS 2.8.4.8) and re-extends when the g clears
// with the command still held — the maintained-command reading of the real
// jet's momentary switch.
func TestBrakeAutoRetract(t *testing.T) {
	m := calm()
	launch(m, 240)
	// Clean up first: the takeoff leg holds HALF flap (the PA law) until 180
	// KCAS clean, and the landing configuration auto-stows the board (#86) —
	// the pull that exercises the retract belongs to the up-and-away law.
	for i := 0; i < 240*8; i++ {
		m.Step(Inputs{Throttle: 1, Reheat: 1})
	}
	// Board out first, straight and level: extension takes over a second, and
	// the un-capped pull crosses the retract threshold faster than the board
	// can travel, so extending mid-pull never shows a fully-out board.
	for i := 0; i < 240*3; i++ {
		m.Step(Inputs{Throttle: 1, Reheat: 1, Speedbrake: 1})
	}
	// One continuous full-aft pull with the board out: it stays out through
	// the sub-6 g phase and the retract engages as the g crosses the
	// threshold.
	extended, stowed, peak := 0.0, 1.0, 0.0
	for i := 0; i < 240*10; i++ {
		m.Step(Inputs{Throttle: 1, Reheat: 1, Pitch: 1, Speedbrake: 1})
		if m.State.Fcs.Normal < 5 {
			extended = math.Max(extended, m.State.Fcs.Speedbrake)
		}
		if m.State.Fcs.Normal > 6.2 {
			stowed = math.Min(stowed, m.State.Fcs.Speedbrake)
		}
		peak = math.Max(peak, m.State.Fcs.Normal)
	}
	if extended < 0.9 {
		t.Fatalf("the board must be out below the threshold: %.2f", extended)
	}
	if peak < 6.2 {
		t.Fatalf("the pull must exceed the 6 g threshold to exercise the retract: peak %.1f g", peak)
	}
	if stowed > 0.1 {
		t.Fatalf("the board must auto-retract above 6 g: still %.2f out", stowed)
	}
	for i := 0; i < 240*3; i++ {
		m.Step(Inputs{Throttle: 0.6, Speedbrake: 1})
	}
	if m.State.Fcs.Speedbrake < 0.5 {
		t.Fatalf("the held command must re-extend the board once the g clears: %.2f", m.State.Fcs.Speedbrake)
	}
}

// TestRestCalmHalfFlap: parked at rest in calm air with the flap switch at
// HALF, as every runway and carrier start is handed over. The landing law's
// secant fit once evaluated the static model at zero airspeed, divided the
// summed force by a zero dynamic pressure, and carried the NaN into the alpha
// datum and the stabilators from the first step; and below the aero floor the
// coefficients are zero by construction, so a fit that ran there wound the
// datum to its clamp while the jet sat still.
func TestRestCalmHalfFlap(t *testing.T) {
	m := aboard()
	park(m, -30, 5)
	for i := 0; i < 240*5; i++ {
		m.Step(Inputs{Gear: true, Brake: true, Flap: 1})
		f := &m.State.Fcs
		for _, v := range []float64{f.Stabilator.Left, f.Stabilator.Right, f.Integral, m.State.Position.Y, m.State.Velocity.Length()} {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				t.Fatalf("step %d: the state went non-finite at rest in calm air with HALF flap: stabilator %+v integral %v altitude %v", i+1, f.Stabilator, f.Integral, m.State.Position.Y)
			}
		}
	}
	if !m.State.Gear.Wow {
		t.Fatal("no weight on wheels at rest")
	}
	if onspeed := m.Airframe.Control.Onspeed; m.fitAlpha < 0 || m.fitAlpha > onspeed+1e-9 {
		t.Fatalf("the alpha fit wound to %.3f rad while parked; nothing flows to fit under the aero floor, so it must hold its seed inside 0..on-speed %.3f", m.fitAlpha, onspeed)
	}
}

// TestRollLimitTanks: R-LIM (NATOPS 2.8.2.8) — wing-pylon tanks cut the
// maximum roll rate by about a third. The centreline tank is not a wing-pylon
// store and must not engage it.
func TestRollLimitTanks(t *testing.T) {
	reverted := false
	peak := func(names ...string) float64 {
		m := New(Fighter, Environment{Frame: scene, Chart: scene, Seed: 1}, World{Sea: 0})
		m.State = Level(m, Vec3{Y: 3000}, Vec3{X: 1}, 200, Fighter.Mass.Fuel)
		if len(names) > 0 {
			m.Stores(Fighter.Default | mask(t, names...))
		}
		best := 0.0
		for i := 0; i < 240*2; i++ {
			m.Step(Inputs{Roll: 1, Throttle: 0.8, Reverted: reverted})
			p, _, _ := rates(m.State.Omega)
			best = math.Max(best, p)
		}
		return best
	}
	clean := peak()
	wing := peak("pylon3", "tank3", "pylon7", "tank7")
	centre := peak("pylon5", "tank5")
	t.Logf("peak roll: clean %.0f°/s, wing tanks %.0f°/s, centreline %.0f°/s", clean*180/math.Pi, wing*180/math.Pi, centre*180/math.Pi)
	if wing > clean*0.75 || wing < clean*0.50 {
		t.Fatalf("wing tanks must cut the peak roll rate about a third: %.0f vs %.0f°/s", wing*180/math.Pi, clean*180/math.Pi)
	}
	if centre < clean*0.85 {
		t.Fatalf("the centreline tank must not engage R-LIM: %.0f vs %.0f°/s clean", centre*180/math.Pi, clean*180/math.Pi)
	}
	// Mission computer 1 lost, the flight control computer has no stores data to
	// limit for (NATOPS 25.1): the same tanks roll as the centreline one does.
	reverted = true
	free := peak("pylon3", "tank3", "pylon7", "tank7")
	t.Logf("peak roll, wing tanks without mission computer 1: %.0f°/s", free*180/math.Pi)
	if free < wing*1.25 || free < clean*0.85 {
		t.Fatalf("without mission computer 1 the wing tanks must not limit the roll: %.0f°/s against %.0f limited and %.0f clean", free*180/math.Pi, wing*180/math.Pi, clean*180/math.Pi)
	}
}

// TestRollTaperHighAlpha: roll performance is "essentially constant" above 35°
// alpha (NATOPS 11.1.8). Pinned on the schedule directly - the jet cannot
// SUSTAIN those alphas, so a flown test only sees the pitch-up transient.
func TestRollTaperHighAlpha(t *testing.T) {
	at := func(deg float64) float64 { return taper(deg*math.Pi/180, Fighter.Limit.Alpha) }
	if math.Abs(at(36)-at(45)) > 0.02 {
		t.Fatalf("roll authority must hold essentially constant above 35°: %.3f at 36° vs %.3f at 45°", at(36), at(45))
	}
	if at(40) < 0.2 {
		t.Fatalf("the 40° roll crawl is back: fade %.3f", at(40))
	}
	if at(20) < at(35)+0.2 {
		t.Fatalf("the fade below 35° must still taper from real authority: %.3f at 20° vs %.3f at 35°", at(20), at(35))
	}
}

// TestBallisticDeparture: overcooking the vertical is the one departure the FCS
// does not prevent (NATOPS 11.1.8.1). The jet must wander in yaw and pitch with
// the airspeed gone, and still fly away - bounded, not a spin.
func TestBallisticDeparture(t *testing.T) {
	m := New(Fighter, Environment{Frame: scene, Chart: scene, Seed: 1}, World{Sea: 0})
	m.State = Level(m, Vec3{Y: 3000}, Vec3{X: 1}, 250, Fighter.Mass.Fuel*0.5)
	for i := 0; i < 240*3; i++ { // pull hard toward the vertical
		m.Step(Inputs{Pitch: 1, Throttle: 1, Reheat: 1})
	}
	slowest, worstBeta, worstYaw := 1e9, 0.0, 0.0
	for i := 0; i < 240*30; i++ { // idle, light back stick: up, over, and down
		m.Step(Inputs{Pitch: 0.2})
		v := m.State.Velocity.Length()
		slowest = math.Min(slowest, v)
		if v < 90 {
			body := m.State.Attitude.Unrotate(m.State.Velocity)
			worstBeta = math.Max(worstBeta, math.Abs(beta(body)))
			_, _, yaw := rates(m.State.Omega)
			worstYaw = math.Max(worstYaw, math.Abs(yaw))
		}
	}
	t.Logf("slowest %.0f m/s, worst beta %.1f°, worst yaw %.0f°/s", slowest, worstBeta*180/math.Pi, worstYaw*180/math.Pi)
	if slowest > 80 {
		t.Fatalf("the botched vertical must actually starve the jet of airspeed: minimum %.0f m/s", slowest)
	}
	if worstBeta < 6*math.Pi/180 && worstYaw < 15*math.Pi/180 {
		t.Fatalf("no departure at %.0f m/s minimum: beta %.1f°, yaw %.0f°/s — the jet is still perfectly obedient out of airspeed", slowest, worstBeta*180/math.Pi, worstYaw*180/math.Pi)
	}
	for i := 0; i < 240*10; i++ { // military power, hands off: the wander must die with returning speed
		m.Step(Inputs{Throttle: 1})
	}
	if math.IsNaN(m.State.Position.Y) {
		t.Fatal("diverged after the departure")
	}
	if v := m.State.Velocity.Length(); v < 100 {
		t.Fatalf("must fly away once airspeed returns: %.0f m/s", v)
	}
	p, q, r := rates(m.State.Omega)
	if math.Abs(p) > 0.5 || math.Abs(q) > 0.5 || math.Abs(r) > 0.5 {
		t.Fatalf("still tumbling after recovery: p %.2f q %.2f r %.2f rad/s", p, q, r)
	}
}

// TestPoisonedActuatorDoesNotReachTheReadout (#136) — the Flap readout was
// once computed as `f.Flaperon.Left*0 + droopTarget`. Multiplying by zero is not a
// no-op for a non-finite operand: 0*Inf and 0*NaN are both NaN. The term
// contributed nothing except a path for a poisoned actuator position to reach
// Flap, which then rides the wire in the encoded state.
//
// Nothing reachable poisons an actuator today — number() bars NaN and Inf at
// the wire (air.go, #174) and Vec3.Normalize guards the zero vector — so this
// injects the poison directly. That is the point: the guarantee is that a
// poisoned actuator, however it arose, stops at the actuator.
func TestPoisonedActuatorDoesNotReachTheReadout(t *testing.T) {
	for _, poison := range []struct {
		name  string
		value float64
	}{
		{"NaN", math.NaN()},
		{"positive infinity", math.Inf(1)},
		{"negative infinity", math.Inf(-1)},
	} {
		m := calm()
		launch(m, 240)
		m.State.Fcs.Aileron.Left = poison.value
		m.State.Fcs.Trailing.Left = poison.value
		m.Step(Inputs{Throttle: 0.8})
		if math.IsNaN(m.State.Fcs.Flap) || math.IsInf(m.State.Fcs.Flap, 0) {
			t.Errorf("a %s aileron and flap position reached the Flap readout as %v: the poison escapes the actuator "+
				"and is encoded into the state that goes on the wire", poison.name, m.State.Fcs.Flap)
		}
	}
}

// TestSpinRecovery: the spin recovery system in NORM (NATOPS 2.8.2.6). At 120
// ±15 kt with an uncommanded yaw of 15°/s or more the display asks for stick
// into a left yaw with positive g or a right yaw with negative g, and the other
// way otherwise; the stick placed as asked engages the mode, which holds until
// the stick goes prospin, the airspeed passes 245 kt or the yaw dies away.
func TestSpinRecovery(t *testing.T) {
	kt := 1 / 1.9438
	yaw := 30 * math.Pi / 180
	m := calm()
	ask := func(knots, r, g, pedal, lateral float64, engaged bool) (float64, bool) {
		m.State.Fcs.Normal, m.State.Fcs.Recovery, m.State.Gear.Wow = g, engaged, false
		return m.recovery(knots*kt, r, pedal, lateral, false), m.State.Fcs.Recovery
	}
	check := func(name string, direction float64, engaged bool, want float64, on bool) {
		t.Helper()
		if direction != want || engaged != on {
			t.Errorf("%s: direction %v engaged %v, want %v and %v", name, direction, engaged, want, on)
		}
	}
	d, e := ask(120, -yaw, 1, 0, 0, false)
	check("left yaw, positive g", d, e, -1, false)
	d, e = ask(120, yaw, 1, 0, 0, false)
	check("right yaw, positive g", d, e, 1, false)
	d, e = ask(120, yaw, -1, 0, 0, false)
	check("right yaw, negative g", d, e, -1, false)
	d, e = ask(120, -yaw, -1, 0, 0, false)
	check("left yaw, negative g", d, e, 1, false)
	d, e = ask(120, -yaw, 1, -1, 0, false)
	check("yaw the pedals command", d, e, 0, false)
	d, e = ask(150, -yaw, 1, 0, -1, false)
	check("above the window", d, e, 0, false)
	d, e = ask(120, -10*math.Pi/180, 1, 0, -1, false)
	check("under 15°/s", d, e, 0, false)
	d, e = ask(120, -yaw, 1, 0, -1, false)
	check("stick placed", d, e, -1, true)
	d, e = ask(200, -yaw, 1, 0, 0, true)
	check("engaged, recovering at 200 kt, stick released", d, e, -1, true)
	d, e = ask(250, -yaw, 1, 0, -1, true)
	check("engaged, past 245 kt", d, e, 0, false)
	d, e = ask(200, -10*math.Pi/180, 1, 0, -1, true)
	check("engaged, the yaw dying away", d, e, 0, false)
	d, e = ask(120, -yaw, 1, 0, 1, true)
	check("engaged, stick prospin", d, e, 0, false)
	m.State.Gear.Wow = true
	if d := m.recovery(120*kt, -yaw, 0, -1, false); d != 0 || m.State.Fcs.Recovery {
		t.Errorf("on the wheels: direction %v engaged %v", d, m.State.Fcs.Recovery)
	}
}

// TestSpinRecoverySwitch: the spin recovery switch in RCVY (NATOPS 2.8.2.6.1,
// #141). The mode engages at 120 ±15 kt with no yaw and no stick, holds through
// a stick prospin and a yaw dying away, and drops past about 245 kt; a sustained
// yaw still asks for the stick, and the weight on the wheels engages nothing.
func TestSpinRecoverySwitch(t *testing.T) {
	kt := 1 / 1.9438
	yaw := 30 * math.Pi / 180
	m := calm()
	ask := func(knots, r, lateral float64, engaged, wheels bool) (float64, bool) {
		m.State.Fcs.Normal, m.State.Fcs.Recovery, m.State.Gear.Wow = 1, engaged, wheels
		return m.recovery(knots*kt, r, 0, lateral, true), m.State.Fcs.Recovery
	}
	check := func(name string, direction float64, engaged bool, want float64, on bool) {
		t.Helper()
		if direction != want || engaged != on {
			t.Errorf("%s: direction %v engaged %v, want %v and %v", name, direction, engaged, want, on)
		}
	}
	d, e := ask(120, 0, 0, false, false)
	check("at 120 kt, no yaw and no stick", d, e, 0, true)
	d, e = ask(150, 0, 0, false, false)
	check("above the window", d, e, 0, false)
	d, e = ask(200, 0, 0, true, false)
	check("engaged, recovering at 200 kt", d, e, 0, true)
	d, e = ask(120, -yaw, 1, true, false)
	check("engaged, a left yaw and the stick prospin", d, e, -1, true)
	d, e = ask(250, 0, 0, true, false)
	check("engaged, past 245 kt", d, e, 0, false)
	d, e = ask(120, 0, 0, false, true)
	check("on the wheels", d, e, 0, false)
	d, e = ask(120, 0, 0, true, true)
	check("engaged, then on the wheels", d, e, 0, false)
	// and in NORM the same quiet flight at 120 kt engages nothing
	m.State.Fcs.Recovery, m.State.Gear.Wow = false, false
	if d := m.recovery(120*kt, 0, 0, 0, false); d != 0 || m.State.Fcs.Recovery {
		t.Errorf("NORM at 120 kt with no yaw: direction %v engaged %v", d, m.State.Fcs.Recovery)
	}
}

// TestSpinRecoverySwitchInput: the switch reaches the flight computers through
// the frame's inputs: at RCVY a quiet 120 kt engages the mode, at NORM it does not.
func TestSpinRecoverySwitchInput(t *testing.T) {
	for _, rcvy := range []bool{true, false} {
		m := calm()
		launch(m, 62)
		m.State.Position.Y = 100
		m.fcs(Inputs{Spin: rcvy}, air(m.State.Position.Y, m.Environment))
		if m.State.Fcs.Recovery != rcvy {
			t.Errorf("spin switch at RCVY %v, 120 kt: mode engaged %v", rcvy, m.State.Fcs.Recovery)
		}
	}
}

// TestSpinRecoveryMode: engaged, the FCS gives full aileron, rudder and
// stabilator authority straight from the controls, with no interconnect, and
// drives the leading edge flaps to 33° down and the trailing edge flaps to 0°
// (NATOPS 2.8.2.6).
func TestSpinRecoveryMode(t *testing.T) {
	m := calm()
	launch(m, 62)
	m.State.Position.Y = 100
	m.State.Omega = Vec3{Y: 0.5} // a 29°/s left yaw
	c := &m.Airframe.Control
	for i := 0; i < 480; i++ {
		m.fcs(Inputs{Pitch: 0.5, Roll: -1}, air(m.State.Position.Y, m.Environment))
	}
	f := m.State.Fcs
	if !f.Recovery || m.Spin() != -1 {
		t.Fatalf("the stick placed as asked: engaged %v, display asking %v, want the mode engaged into a left yaw", f.Recovery, m.Spin())
	}
	if math.Abs(f.Slat-33*math.Pi/180) > 1e-6 || f.Flap != 0 {
		t.Errorf("flaps: leading edge %.1f°, trailing edge %.1f°, want 33 and 0", f.Slat*180/math.Pi, f.Flap*180/math.Pi)
	}
	symmetric := -0.5 * c.Throw.Down
	// full roll command: the stabilators' whole differential
	if math.Abs(f.Stabilator.Left-(symmetric-c.Throw.Differential)) > 1e-6 || math.Abs(f.Stabilator.Right-(symmetric+c.Throw.Differential)) > 1e-6 {
		t.Errorf("stabilators %.3f %.3f, want %.3f either side of %.3f", f.Stabilator.Left, f.Stabilator.Right, c.Throw.Differential, symmetric)
	}
	if math.Abs(f.Aileron.Left+0.35) > 1e-6 || math.Abs(f.Aileron.Right-0.35) > 1e-6 {
		t.Errorf("ailerons %.3f %.3f, want full aileron", f.Aileron.Left, f.Aileron.Right)
	}
	if f.Trailing.Left != 0 || f.Trailing.Right != 0 {
		t.Errorf("flaps %.3f %.3f, want 0 with no share of the roll", f.Trailing.Left, f.Trailing.Right)
	}
	for i := 0; i < 480; i++ { // the pedals alone: rudder, and nothing on the rolling surfaces
		m.fcs(Inputs{Yaw: -0.5, Roll: -0.6}, air(m.State.Position.Y, m.Environment))
	}
	f = m.State.Fcs
	if math.Abs(f.Rudder-0.5*c.Throw.Rudder) > 1e-6 || math.Abs(f.Aileron.Left+0.6*0.35) > 1e-6 {
		t.Errorf("rudder %.3f and left aileron %.3f, want %.3f and %.3f straight from the controls", f.Rudder, f.Aileron.Left, 0.5*c.Throw.Rudder, -0.6*0.35)
	}
}

// TestMechanical: MECH ON (NATOPS 2.8.2.10, 15.17). The stabilators fade at
// 0.75°/s from where the computers left them into the mechanical command, then
// follow the stick directly - symmetric for pitch, differential for roll, the
// pitch gearing higher with the flaps down; the ailerons and rudders run to
// neutral, the leading edge flaps and the speedbrake hold, and the spin
// recovery mode drops out.
func TestMechanical(t *testing.T) {
	m := calm()
	launch(m, 100)
	f := &m.State.Fcs
	f.Stabilator = Pair{Left: -0.2, Right: -0.2} // where the computers left it
	f.Aileron, f.Trailing, f.Rudder, f.Slat, f.Speedbrake, f.Recovery = Pair{Left: 0.1, Right: -0.1}, Pair{Left: 0.1, Right: 0.1}, 0.2, 0.1, 0.5, true
	m.State.Omega = Vec3{Y: 0.5} // a left yaw the spin recovery mode, left to itself, would stay engaged in
	local := air(m.State.Position.Y, m.Environment)
	c := &m.Airframe.Control
	run := func(in Inputs, seconds float64) {
		for i := 0; i < int(seconds*240); i++ {
			m.fcs(in, local)
		}
	}
	in := Inputs{Mechanical: true, Pitch: 0.5, Roll: 0.4, Yaw: 1, Speedbrake: 1}
	pitch := -0.5 * c.Gearing.Pitch * 2 / 3
	symmetric := func() float64 { return (f.Stabilator.Left + f.Stabilator.Right) / 2 }
	run(in, 2)
	if want := pitch + (-0.2 - pitch) + 2*0.75*math.Pi/180; math.Abs(symmetric()-want) > 1e-3 {
		t.Errorf("two seconds into the fade: stabilator %.4f, want %.4f", symmetric(), want)
	}
	run(in, 8)
	if math.Abs(symmetric()-pitch) > 1e-6 {
		t.Errorf("faded: stabilator %.4f, want the mechanical %.4f", symmetric(), pitch)
	}
	// the roll command's share of the full 0.35, of the stabilators' differential
	if want := 2 * 0.4 * c.Gearing.Roll / 0.35 * c.Throw.Differential; math.Abs(f.Stabilator.Left-f.Stabilator.Right-want) > 1e-6 {
		t.Errorf("roll through the stabilators: split %.4f, want %.4f", f.Stabilator.Left-f.Stabilator.Right, want)
	}
	if f.Aileron.Left != 0 || f.Aileron.Right != 0 || f.Rudder != 0 {
		t.Errorf("ailerons %.3f %.3f and rudder %.3f, want neutral", f.Aileron.Left, f.Aileron.Right, f.Rudder)
	}
	if f.Slat != 0.1 || f.Speedbrake != 0.5 {
		t.Errorf("leading edge flaps %.3f and speedbrake %.3f moved, want them held", f.Slat, f.Speedbrake)
	}
	if f.Recovery || m.Spin() != 0 {
		t.Error("the spin recovery mode outlived the computers")
	}
	in.Flap = 1
	run(in, 1)
	if want := -0.5 * c.Gearing.Pitch; math.Abs(symmetric()-want) > 1e-6 {
		t.Errorf("flaps HALF: stabilator %.4f, want the higher gearing's %.4f", symmetric(), want)
	}
}

// TestRollAuthority: the production roll law's schedules on its surfaces
// (NASA TM-107601 figure 9.4) land on the report's own plotted points and
// its function 36 diagram's values, and full lateral stick at sea level moves
// the ailerons at 300 KEAS and not at 650, where NATOPS 2.8.2 has them still
// ("the ailerons do not deflect above 600 knots"), while the differential
// stabilators and flaps stay within their scheduled shares at every tick.
func TestRollAuthority(t *testing.T) {
	const psf = 47.880259
	// an air at a static pressure, and the speed for an impact to static
	// pressure ratio, the schedules' stand-in for Mach
	at := func(static, ratio float64) (Air, float64) {
		return Air{Pressure: static * psf, Sound: 340}, 340 * math.Sqrt((math.Pow(ratio+1, 1/3.5)-1)/0.2)
	}
	const (
		aileron = iota
		stabilator
		flap
		limit
	)
	for _, c := range []struct {
		name                 string
		static, ratio, alpha float64
		want                 float64
		pick                 int
	}{
		{"function 6 at 2000 psf, Ri 0.468", 2000, 0.468, 2, 0.2 / 0.2, stabilator},
		{"function 6 at 2000 psf, Ri 1.01", 2000, 1.01, 2, 0.08 / 0.2, stabilator},
		{"function 6 at 1000 psf, Ri 1.12", 1000, 1.12, 2, 0.1606 / 0.2, stabilator},
		{"function 31 at 2116 psf, Ri 0.717", 2116, 0.717, 2, 0.0864 / 0.16, flap},
		{"function 31 at 2116 psf, Ri 1.379", 2116, 1.379, 2, 0.0123 / 0.16, flap},
		{"function 31 at 973 psf, Ri 1.379", 973, 1.379, 2, 0.0870 / 0.16, flap},
		{"function 31 at 392 psf, Ri 1.058", 392, 1.058, 2, 1, flap},
		{"function 36 at sea level, Ri 0.3", 2116, 0.3, 2, 1, aileron},
		{"function 36 at sea level, 1336 psf of impact pressure", 2116, 1336.0 / 2116, 2, 0, aileron},
		{"function 36 at 1000 psf, Ri 0.8", 1000, 0.8, 2, 0.730, aileron},
		{"function 36 at 1000 psf, Ri 1.2, held from 0.8", 1000, 1.2, 2, 0.730, aileron},
		{"function 36 at 540 psf, Ri 0.9", 540, 0.9, 2, 0.923, aileron},
		{"function 36 at 400 psf, Ri 1.5", 400, 1.5, 2, 1, aileron},
		{"function 35 at 19 deg", 400, 0.2, 19, 0.675, aileron},
		{"function 35 at 30 deg", 400, 0.2, 30, 0.35, aileron},
		{"function 35 at -10 deg", 400, 0.2, -10, 0.35, aileron},
		{"function 41 at 8 deg", 1000, 0.6, 8, 1, limit},
		{"function 41 at 22 deg, Ri 0.2", 1000, 0.2, 22, 0.25, limit},
		{"function 41 at 19 deg, Ri 0.39", 1000, 0.39, 19, 0.1, limit},
		{"function 41 at 16.7 deg, Ri 0.6", 1000, 0.6, 16.7, 0.1, limit},
		{"function 41 at 13.5 deg, Ri 0.39", 1000, 0.39, 13.5, 0.55, limit},
	} {
		local, speed := at(c.static, c.ratio)
		a, s, f, l := authority(local, speed, c.alpha*math.Pi/180)
		got := []float64{a, s, f, l}[c.pick]
		if math.Abs(got-c.want) > 0.02 {
			t.Errorf("%s: %.3f, the report's %.3f", c.name, got, c.want)
		}
	}
	// the schedules are the AUTO law's alone
	for _, law := range []string{"auto", "direct", "landing", "recovery", "mechanical"} {
		m := New(Fighter, Environment{Frame: scene, Chart: scene}, World{Sea: -1000})
		local := air(0, m.Environment)
		m.Direct, m.pa, m.State.Fcs.Recovery = law == "direct", law == "landing", law == "recovery"
		a, s, f, l := m.shares(local, 650*0.5144, 20*math.Pi/180, law == "mechanical")
		whole := a == 1 && s == 1 && f == 1 && l == 1
		if whole != (law != "auto") {
			t.Errorf("the %s law at 650 KEAS and 20 deg alpha: shares %.2f %.2f %.2f under %.2f", law, a, s, f, l)
		}
	}
	// Full lateral stick at 300 and 650 KEAS level at sea level; at Mach 0.7
	// at 4 km after 3 s of full aft stick, where the roll's first command
	// meets function 41's limit on the ailerons and differential stabilators
	// at 22 deg alpha; and at 180 KEAS at 3 km with the stick full aft into
	// spin recovery's full authority
	const slack = 0.1 * math.Pi / 180
	for _, run := range []struct {
		name                  string
		height, mach, keas    float64
		pitch, pull, duration float64
	}{
		{name: "300 KEAS", keas: 300, duration: 3},
		{name: "650 KEAS", keas: 650, duration: 3},
		{name: "Mach 0.7 at 4 km pulling", height: 4000, mach: 0.7, pitch: 1, pull: 3, duration: 5},
		{name: "180 KEAS at 3 km pulling", height: 3000, keas: 180, pitch: 1, duration: 5},
	} {
		m := New(Fighter, Environment{Frame: scene, Chart: scene}, World{Sea: -1000})
		local := air(run.height, m.Environment)
		speed := run.mach * local.Sound
		if run.keas > 0 {
			speed = run.keas * 0.5144 / math.Sqrt(local.Density/1.225)
		}
		m.State = Level(m, Vec3{Y: run.height}, Vec3{X: 1}, speed, 3000)
		c := m.Airframe.Control
		most, bound, recovered, ratio, ratios := 0.0, 0.0, 0.0, 0.0, 0
		for i := 0; i < int(run.duration/m.Stride()); i++ {
			time := float64(i) * m.Stride()
			roll := 0.0
			if time >= run.pull {
				roll = 1
			}
			m.Step(Inputs{Roll: roll, Pitch: run.pitch, Throttle: lever(m.State.Engine[0].Spool)})
			f := m.State.Fcs
			ailerons, stabilators, flaps, limit := authority(air(m.State.Position.Y, m.Environment), m.State.Velocity.Length(), m.Alpha())
			aileron := math.Abs(f.Aileron.Left-f.Aileron.Right) / 2
			twist := math.Abs(f.Stabilator.Left-f.Stabilator.Right) / 2
			split := math.Abs(f.Trailing.Left-f.Trailing.Right) / 2
			most = math.Max(most, aileron)
			if f.Recovery {
				recovered = math.Max(recovered, aileron)
				continue
			}
			if aileron > 0.35*math.Min(ailerons, limit)+slack {
				t.Fatalf("%s at %.2f s: the ailerons' differential %.2f deg over its share, %.2f under a limit of %.2f of 20 deg", run.name, time, aileron*180/math.Pi, ailerons, limit)
			}
			if twist > c.Throw.Differential*math.Min(stabilators, limit)+slack {
				t.Fatalf("%s at %.2f s: the stabilators' differential %.2f deg over its share, %.2f under a limit of %.2f of %.1f deg", run.name, time, twist*180/math.Pi, stabilators, limit, c.Throw.Differential*180/math.Pi)
			}
			if split > 0.35*flaps+slack {
				t.Fatalf("%s at %.2f s: the flaps' differential %.2f deg over its share, %.2f of 20 deg", run.name, time, split*180/math.Pi, flaps)
			}
			if limit < 0.5 && limit < ailerons {
				bound = math.Max(bound, aileron/(0.35*limit))
			}
			// the flaps settle behind their lag on their share of the
			// stabilators' differential
			if time >= 2 && twist > 1e-3 {
				predicted := c.Flaps.Differential.Gain.At(m.Alpha()) * flaps * 0.35 / (stabilators * c.Throw.Differential)
				ratio += split / twist / predicted
				ratios++
			}
		}
		t.Logf("%s: the ailerons' differential up to %.1f deg", run.name, most*180/math.Pi)
		switch run.name {
		case "300 KEAS":
			if most < 5*math.Pi/180 {
				t.Errorf("300 KEAS: full lateral stick moved the ailerons only %.1f deg", most*180/math.Pi)
			}
		case "650 KEAS":
			if most > slack {
				t.Errorf("650 KEAS: the ailerons deflected %.1f deg", most*180/math.Pi)
			}
			if ratio /= float64(ratios); math.Abs(ratio-1) > 0.15 {
				t.Errorf("650 KEAS: the flaps' differential settled at %.2f of their scheduled share of the stabilators'", ratio)
			}
		case "Mach 0.7 at 4 km pulling":
			if bound < 0.9 {
				t.Errorf("%s: the ailerons reached only %.2f of function 41's limit, which never bound", run.name, bound)
			}
		case "180 KEAS at 3 km pulling":
			if recovered < 18*math.Pi/180 {
				t.Errorf("%s: spin recovery's full authority moved the ailerons only %.1f deg", run.name, recovered*180/math.Pi)
			}
		}
	}
}

// TestWingFold: the ailerons are faired before the wings fold and locked in
// neutral while they are folded (NATOPS 2.11), and the roll goes to the
// differential stabilators. Full lateral stick on deck gives 16 units of
// differential stabilator with the wings spread and 20 with them folded, flaps
// FULL (the full stabilator travel check), and 20 with the switch at AUTO (the
// control check before taxi); the flaps are driven as ever.
func TestWingFold(t *testing.T) {
	const deg = math.Pi / 180
	for _, run := range []struct {
		name     string
		flap     float64
		unlocked bool
		units    float64
	}{
		{"FULL, spread", 2, false, 16},
		{"FULL, folded", 2, true, 20},
		{"AUTO, spread", 0, false, 20},
		{"AUTO, folded", 0, true, 20},
	} {
		m := aboard()
		park(m, -30, 5)
		for i := 0; i < 240*3; i++ {
			m.Step(Inputs{Gear: true, Brake: true, Flap: run.flap, Unlocked: run.unlocked, Roll: 1})
		}
		f := m.State.Fcs
		if units := math.Abs(f.Stabilator.Left-f.Stabilator.Right) / deg; math.Abs(units-run.units) > 0.1 {
			t.Errorf("THE POINT: %s: full lateral stick gives %.2f units of differential stabilator, want %.0f", run.name, units, run.units)
		}
		faired := math.Abs(f.Aileron.Left) < 1e-9 && math.Abs(f.Aileron.Right) < 1e-9
		if run.unlocked && !faired {
			t.Errorf("THE POINT: %s: ailerons at %.2f and %.2f deg, want faired at neutral", run.name, f.Aileron.Left/deg, f.Aileron.Right/deg)
		}
		if !run.unlocked && math.Abs(f.Aileron.Left-f.Aileron.Right) < 10*deg {
			t.Errorf("%s: ailerons at %.2f and %.2f deg, want them rolling with the stick", run.name, f.Aileron.Left/deg, f.Aileron.Right/deg)
		}
		if run.flap == 2 && f.Flap < 30*deg {
			t.Errorf("%s: trailing edge flaps scheduled at %.1f deg, want them FULL folded or spread", run.name, f.Flap/deg)
		}
	}
}
