// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

// The acceptance gates: the model pinned to the Zaretto AIM-120C-5 assessment's
// CFD scenarios, bands +/-15%. Kinematic gates run with the battery extended,
// and the loft gates fly the model's own autopilot, not the reference's
// profile.

package round

import (
	"math"
	"testing"
	"time"

	"world/games/air/flight"
)

const dt = 1.0 / 240

// launch builds a round flying level along +X at the given Mach and
// altitude, aimed at a distant co-altitude estimate so guidance holds level.
func launch(altitude float64, mach float64, lofting bool) *Model {
	_, sound := atmosphere(altitude)
	m := New(
		flight.Vec3{Y: altitude},
		flight.Vec3{X: mach * sound},
		&Target{Position: flight.Vec3{X: 500000, Y: altitude}},
		flight.Environment{Frame: scene, Chart: scene}, 0,
	)
	m.Loft = lofting
	m.Life = 1e9
	return m
}

// glide steps the round until it decays through Mach 1 (or the limit) and
// returns the distance flown and the elapsed time.
func glide(m *Model) (float64, float64) {
	start := m.Position
	for m.Time < 300 {
		m.Step(dt, nil, nil)
		_, sound := atmosphere(m.Position.Y)
		if m.Time > Burn && m.Velocity.Length() < sound {
			break
		}
	}
	return m.Position.Subtract(start).Length(), m.Time
}

// TestBurnout: an M0.83 launch at 10 000 m peaks around Mach 4 at the end
// of the 7.75 s boost.
func TestBurnout(t *testing.T) {
	m := launch(10000, 0.83, false)
	for m.Time < Burn {
		m.Step(dt, nil, nil)
	}
	_, sound := atmosphere(m.Position.Y)
	mach := m.Velocity.Length() / sound
	if mach < 3.5 || mach > 4.4 {
		t.Fatalf("burnout Mach %.2f, want ~4", mach)
	}
}

// TestLevelRange: aerodynamic range (launch to decay through Mach 1) in level
// flight. The 5 km figure is the reference's scenario 1; density scaling pins
// the low-altitude ratio near 3x once the high gate holds.
func TestLevelRange(t *testing.T) {
	high, _ := glide(launch(10000, 0.83, false))
	if high < 55000 || high > 78000 {
		t.Fatalf("10 km level range %.1f km, want ~65", high/1000)
	}
	medium, _ := glide(launch(5000, 0.83, false))
	if medium < 29000 || medium > 42000 {
		t.Fatalf("5 km level range %.1f km, want ~35", medium/1000)
	}
	low, when := glide(launch(500, 0.83, false))
	if low < 18000 || low > 28000 {
		t.Fatalf("500 m level range %.1f km, want ~22", low/1000)
	}
	if when > 50 {
		t.Fatalf("500 m shot stayed supersonic %.0f s, want under ~45", when)
	}
}

// TestSupersonicLaunch: an M1.5 launch buys about 15% more range than
// M0.83 at the same altitude.
func TestSupersonicLaunch(t *testing.T) {
	slow, _ := glide(launch(10000, 0.83, false))
	fast, _ := glide(launch(10000, 1.5, false))
	if gain := fast / slow; gain < 1.08 || gain > 1.35 {
		t.Fatalf("supersonic launch gain %.2f, want ~1.15", gain)
	}
}

// chase flies the round with a periodic datalink against a target, returns
// the closest approach, the speed there (in Mach), and the peak altitude.
func chase(m *Model, target Target, seconds float64) (float64, float64, float64) {
	closest, speed, apogee := math.MaxFloat64, 0.0, 0.0
	for m.Time < seconds {
		support := &Target{Position: target.Position, Velocity: target.Velocity}
		if !m.Step(dt, support, &target) {
			break
		}
		target.Position = target.Position.Add(target.Velocity.Scale(dt))
		if m.Position.Y > apogee {
			apogee = m.Position.Y
		}
		if miss := m.Position.Subtract(target.Position).Length(); miss < closest {
			closest = miss
			_, sound := atmosphere(m.Position.Y)
			speed = m.Velocity.Length() / sound
		}
	}
	return closest, speed, apogee
}

// TestLoft: the reference's three loft scenarios, flown by the model's own
// autopilot against stationary intercept points.
func TestLoft(t *testing.T) {
	cases := []struct {
		name           string
		altitude, mach float64
		target         flight.Vec3
		arrive         float64 // minimum arrival Mach
		roof           [2]float64
	}{
		{"medium 60 km", 6000, 0.83, flight.Vec3{X: 60000, Y: 6000}, 0.75, [2]float64{9000, 19000}},
		{"maximum 90 km", 13000, 1.5, flight.Vec3{X: 90000, Y: 6000}, 0.75, [2]float64{15000, 26000}},
		{"low 45 km", 500, 1.1, flight.Vec3{X: 45000, Y: 500}, 0.75, [2]float64{5000, 14000}},
	}
	for _, c := range cases {
		m := launch(c.altitude, c.mach, true)
		m.Estimate = c.target
		m.Drift = flight.Vec3{}
		miss, arrival, apogee := chase(m, Target{Position: c.target}, 280)
		if miss > 300 {
			t.Fatalf("%s: closest approach %.0f m — never arrived (apogee %.0f m)", c.name, miss, apogee)
		}
		if arrival < c.arrive {
			t.Fatalf("%s: arrived at Mach %.2f, want ≥ %.2f", c.name, arrival, c.arrive)
		}
		if apogee < c.roof[0] || apogee > c.roof[1] {
			t.Fatalf("%s: apogee %.0f m outside [%.0f, %.0f]", c.name, apogee, c.roof[0], c.roof[1])
		}
	}
}

// TestCeiling: the turn-capability collapse — 30 g lives above ~700 m/s at
// medium altitude and is gone below it; transonic at sea level manages
// about 10 g. This collapse is what makes range escapable.
func TestCeiling(t *testing.T) {
	empty := Mass - Propellant
	if g := Ceiling(1200, 500, empty, flight.Environment{}) / 9.80665; g < 29.9 {
		t.Fatalf("Mach-4-class at 500 m gives %.1f g, want the structural 30", g)
	}
	if g := Ceiling(650, 5000, empty, flight.Environment{}) / 9.80665; g >= 30 {
		t.Fatalf("650 m/s at 5 km still gives %.1f g, want under 30", g)
	}
	if g := Ceiling(750, 5000, empty, flight.Environment{}) / 9.80665; g < 29.9 {
		t.Fatalf("750 m/s at 5 km gives %.1f g, want the structural 30", g)
	}
	if g := Ceiling(340, 0, empty, flight.Environment{}) / 9.80665; g < 9 || g > 14 {
		t.Fatalf("transonic sea level gives %.1f g, want ~10-12", g)
	}
}

// TestIntercept: the guidance phases end in a fuse against a real closing
// target — Midcourse under datalink, Active at the gate, Pitbull to the
// merge — and the datalink dropping mid-flight still arrives (the estimate
// coasts).
func TestIntercept(t *testing.T) {
	for _, supported := range []bool{true, false} {
		_, sound := atmosphere(8000)
		m := New(flight.Vec3{Y: 8000}, flight.Vec3{X: 0.9 * sound}, &Target{
			Position: flight.Vec3{X: 30000, Y: 8000},
			Velocity: flight.Vec3{X: -250},
		}, flight.Environment{Frame: scene, Chart: scene}, 0)
		target := Target{Position: flight.Vec3{X: 30000, Y: 8000}, Velocity: flight.Vec3{X: -250}}
		phases := map[int]bool{}
		fused := false
		for m.Time < Battery {
			var support *Target
			if supported || m.Time < 5 {
				support = &Target{Position: target.Position, Velocity: target.Velocity}
			}
			if !m.Step(dt, support, &target) {
				break
			}
			target.Position = target.Position.Add(target.Velocity.Scale(dt))
			phases[m.Phase] = true
			if fired, _ := m.Fused(dt, target); fired {
				fused = true
				break
			}
		}
		if !phases[Midcourse] || !phases[Active] || !phases[Pitbull] {
			t.Fatalf("supported=%v: phases %v, want Midcourse, Active and Pitbull all visited", supported, phases)
		}
		if !fused {
			t.Fatalf("supported=%v: never fused", supported)
		}
	}
}

// TestVisual: a no-estimate launch is active off the rail and takes what it
// finds ahead — and never lofts.
func TestVisual(t *testing.T) {
	_, sound := atmosphere(3000)
	m := New(flight.Vec3{Y: 3000}, flight.Vec3{X: 0.8 * sound}, nil, flight.Environment{Frame: scene, Chart: scene}, 0)
	if m.Phase != Active || m.Loft {
		t.Fatalf("visual launch starts phase %d loft %v, want Active and no loft", m.Phase, m.Loft)
	}
	target := Target{Position: flight.Vec3{X: 8000, Y: 3000}, Velocity: flight.Vec3{X: -200}}
	fused := false
	for m.Time < 60 {
		if !m.Step(dt, nil, &target) {
			break
		}
		target.Position = target.Position.Add(target.Velocity.Scale(dt))
		if fired, _ := m.Fused(dt, target); fired {
			fused = true
			break
		}
	}
	if !fused {
		t.Fatalf("visual shot never fused (phase %d)", m.Phase)
	}
}

// TestNotched: the clutter notch needs the sea behind the target. A beaming
// jet level with the radar has the sky behind it and paints; the same jet well
// below it has the sea behind it and sits in the notch; a jet below flying at
// the radar paints against the sea; a slow jet above, the pilot's #97 lock,
// paints. The seeker acquires by the same rule.
func TestNotched(t *testing.T) {
	own := flight.Vec3{Y: 3000}
	beam := flight.Vec3{Z: 250}
	air := flight.Environment{Frame: scene}
	if Notched(air, own, flight.Vec3{X: 8000, Y: 3000}, beam) {
		t.Error("a beaming jet level with the radar sits in the notch with the sky behind it")
	}
	if !Notched(air, own, flight.Vec3{X: 8000, Y: 500}, beam) {
		t.Error("a beaming jet below the radar, the sea behind it, is out of the notch")
	}
	if Notched(air, own, flight.Vec3{X: 8000, Y: 500}, flight.Vec3{X: -250}) {
		t.Error("a jet below flying at the radar sits in the notch")
	}
	if Notched(air, own, flight.Vec3{X: 300, Y: 3500}, flight.Vec3{X: 30, Z: 50}) {
		t.Error("a slow jet above the radar sits in the notch")
	}
	acquired := func(height float64) bool {
		m := New(flight.Vec3{Y: 3000}, flight.Vec3{X: 250}, nil, flight.Environment{Frame: scene, Chart: scene}, 0)
		target := Target{Position: flight.Vec3{X: 8000, Y: height}, Velocity: beam}
		m.Step(dt, nil, &target)
		return m.Phase == Pitbull
	}
	if !acquired(3000) {
		t.Error("the seeker could not acquire a beaming jet with the sky behind it")
	}
	if acquired(500) {
		t.Error("the seeker acquired a beaming jet in the notch against the sea")
	}
}

// TestClutterAnyFrame (#551, #553, #560): the sea behind a target is read
// level under the radar, by the earth's up and the radar's height there, so
// one geometry answers the same laid in the tangent frame under the radar, in
// a tangent frame 2,000 km off, where that frame's y leans 18 degrees off the
// radar's up, and Earth-centred, as the server keeps its state, where y is up
// nowhere: at Midway the Earth frame's +Y points west and the radar's y is
// -258 km. Read off the frame's y, a jet level with the radar sat against the
// sea one way and a jet low over the sea against the sky the other.
func TestClutterAnyFrame(t *testing.T) {
	far, level := scene.Sea(2000000, -500000)
	earth := flight.Between(scene, flight.Earth)
	same := func(v flight.Vec3) flight.Vec3 { return v }
	frames := []struct {
		name        string
		environment flight.Environment
		point       func(flight.Vec3) flight.Vec3
		vector      func(flight.Vec3) flight.Vec3
	}{
		{"in the frame under the radar", flight.Environment{Frame: scene}, same, same},
		{"in a frame 2,000 km off", flight.Environment{Frame: scene}, func(p flight.Vec3) flight.Vec3 { return far.Add(level.Rotate(p)) }, level.Rotate},
		{"Earth-centred", flight.Environment{}, earth.Point, earth.Vector},
	}
	own := flight.Vec3{Y: 3000}
	edge := 3000 - 20000*math.Tan(math.Acos(Earth/(Earth+3000))) - 20 // a jet 20 km off a milliradian under the horizon: the sea coming in behind it
	north := flight.Vec3{Z: -1}
	cases := []struct {
		name             string
		target, velocity flight.Vec3 // in the frame under the radar
		sea              int         // 0 the sky behind it, 1 the sea, -1 between
		notched          bool
	}{
		{"level 20 km east, crossing", flight.Vec3{X: 20000, Y: 3000}, south.Scale(250), 0, false},
		{"level 20 km west, crossing", flight.Vec3{X: -20000, Y: 3000}, south.Scale(250), 0, false},
		{"level 20 km north, crossing", flight.Vec3{Z: -20000, Y: 3000}, east.Scale(250), 0, false},
		{"level 20 km south, crossing", flight.Vec3{Z: 20000, Y: 3000}, east.Scale(250), 0, false},
		{"low 20 km east, crossing", flight.Vec3{X: 20000, Y: 300}, north.Scale(250), 1, true},
		{"low 20 km west, crossing", flight.Vec3{X: -20000, Y: 300}, north.Scale(250), 1, true},
		{"low 20 km north, crossing", flight.Vec3{Z: -20000, Y: 300}, west.Scale(250), 1, true},
		{"low 20 km south, crossing", flight.Vec3{Z: 20000, Y: 300}, west.Scale(250), 1, true},
		{"low 20 km east, flying at the radar", flight.Vec3{X: 20000, Y: 300}, west.Scale(250), 1, false},
		{"20 km east just under the horizon, crossing", flight.Vec3{X: 20000, Y: edge}, south.Scale(250), -1, true},
	}
	for _, c := range cases {
		want := Clutter(frames[0].environment, own, c.target)
		if sea := map[int]bool{0: want == 0, 1: want == 1, -1: want > 0.05 && want < 0.95}[c.sea]; !sea {
			t.Errorf("%s: clutter %.3f in the frame under the radar, want the %s", c.name, want, map[int]string{0: "sky behind it", 1: "sea behind it", -1: "sea coming in behind it"}[c.sea])
		}
		for _, f := range frames {
			if got := Clutter(f.environment, f.point(own), f.point(c.target)); math.Abs(got-want) > 1e-6 {
				t.Errorf("%s %s: clutter %.6f, %.6f in the frame under the radar", c.name, f.name, got, want)
			}
			if got := Notched(f.environment, f.point(own), f.point(c.target), f.vector(c.velocity)); got != c.notched {
				t.Errorf("%s %s: notched %v, want %v", c.name, f.name, got, c.notched)
			}
		}
	}
}

// TestSeesEarthCentred (#560): a round's seeker judges a jet in the frame its
// environment names, as the server's rounds ask it Earth-centred, the
// boresight hunt among them: a jet ahead level with it, crossing, is seen,
// and one crossing ahead low over the sea is not, whichever way it flies.
func TestSeesEarthCentred(t *testing.T) {
	earth := flight.Between(scene, flight.Earth)
	for _, heading := range []float64{0, 90, 180, 270} {
		angle := heading * math.Pi / 180
		ahead := flight.Vec3{X: math.Cos(angle), Z: -math.Sin(angle)}
		across := flight.Vec3{X: -ahead.Z, Z: ahead.X}
		m := New(earth.Point(flight.Vec3{Y: 5000}), earth.Vector(ahead.Scale(270)), nil, flight.Environment{}, 0)
		for _, c := range []struct {
			name   string
			height float64
			sees   bool
		}{{"level with it", 5000, true}, {"low over the sea", 500, false}} {
			truth := Target{Position: earth.Point(ahead.Scale(12000).Add(flight.Vec3{Y: c.height})), Velocity: earth.Vector(across.Scale(250))}
			if got := m.Sees(truth); got != c.sees {
				t.Errorf("a round flying %.0f degrees from east sees a jet crossing 12 km ahead %s: %v, want %v", heading, c.name, got, c.sees)
			}
		}
	}
}

// TestDeterminism: the same launch and the same world produce the same
// flight — the server's requirement.
func TestDeterminism(t *testing.T) {
	fly := func() flight.Vec3 {
		m := launch(6000, 0.83, true)
		m.Estimate = flight.Vec3{X: 60000, Y: 6000}
		m.Drift = flight.Vec3{}
		for m.Time < 60 {
			m.Step(dt, nil, &Target{Position: flight.Vec3{X: 60000, Y: 6000}})
		}
		return m.Position
	}
	a, b := fly(), fly()
	if a != b {
		t.Fatalf("two identical flights diverged: %+v vs %+v", a, b)
	}
}

// TestBattery: the default life ends the flight.
func TestBattery(t *testing.T) {
	m := New(flight.Vec3{Y: 5000}, flight.Vec3{X: 300}, &Target{Position: flight.Vec3{X: 400000, Y: 5000}}, flight.Environment{Frame: scene, Chart: scene}, 0)
	steps := 0
	for m.Step(dt, nil, nil) {
		steps++
		if steps > 300*240 {
			t.Fatalf("battery never expired")
		}
	}
	if m.Time < Battery-1 || m.Time > Battery+1 {
		t.Fatalf("battery died at %.1f s, want ~%.0f", m.Time, Battery)
	}
}

// TestReason (#345): a round going Loose names why, the first cause standing
// through a battery that runs out after it, and the beacon taking a loose
// round back up clears it. Cause numbers Reasons from 1 for the bridge and the
// match's dart, 0 for none.
func TestReason(t *testing.T) {
	_, sound := atmosphere(6000)
	environment := flight.Environment{Frame: scene, Chart: scene}
	loose := func(m *Model, support func() *Target, truth func() *Target) {
		for m.Time < 60 && m.Phase != Loose {
			m.Step(dt, support(), truth())
		}
	}
	none := func() *Target { return nil }

	// An estimate nothing occupies, with no datalink: the round arrives active
	// at it and finds nothing there.
	m := New(flight.Vec3{Y: 6000}, flight.Vec3{X: 300}, &Target{Position: flight.Vec3{X: 3000, Y: 6000}}, environment, 0)
	loose(m, none, none)
	if m.Phase != Loose || m.Reason != "stale" {
		t.Errorf("a round arriving at a stale estimate went phase %d for %q, want Loose for \"stale\"", m.Phase, m.Reason)
	}

	// The beacon takes that round back up, guiding again with no reason.
	jammer := Target{Position: m.Position.Add(m.Velocity.Normalize().Scale(8000)), Velocity: m.Velocity.Normalize().Scale(-250)}
	m.Beacon = true
	m.Step(dt, nil, &jammer)
	if m.Phase != Active || m.Reason != "" {
		t.Errorf("a loose round the beacon took up is phase %d with reason %q, want Active with none", m.Phase, m.Reason)
	}

	// A cloud a kilometre ahead, offered by a jet beaming 6 km off: the
	// seeker holds the cloud and reaches it.
	target := Target{Position: flight.Vec3{X: 6000, Y: 6000}, Velocity: flight.Vec3{Z: 250}}
	m = New(flight.Vec3{Y: 6000}, flight.Vec3{X: 300}, &Target{Position: target.Position}, environment, 0)
	m.Step(dt, nil, nil)
	if !m.Distract(flight.Vec3{X: 1000, Y: 6000}, target) {
		t.Fatalf("the beaming jet's cloud did not seduce the active round (phase %d)", m.Phase)
	}
	loose(m, none, func() *Target { return &target })
	if m.Phase != Loose || m.Reason != "chaff" {
		t.Errorf("a round that reached the cloud it held went phase %d for %q, want Loose for \"chaff\"", m.Phase, m.Reason)
	}

	// pitbull flies a supported round to its own track on a jet coming head on.
	pitbull := func() (*Model, *Target) {
		target := &Target{Position: flight.Vec3{X: 14000, Y: 6000}, Velocity: flight.Vec3{X: -0.9 * sound}}
		m := New(flight.Vec3{Y: 6000}, flight.Vec3{X: 0.9 * sound}, &Target{Position: target.Position, Velocity: target.Velocity}, environment, 0)
		for m.Time < 60 && m.Phase != Pitbull {
			m.Step(dt, &Target{Position: target.Position, Velocity: target.Velocity}, target)
			target.Position = target.Position.Add(target.Velocity.Scale(dt))
		}
		if m.Phase != Pitbull {
			t.Fatalf("never reached Pitbull (phase %d)", m.Phase)
		}
		return m, target
	}

	// Its target gone from the truth: nothing left to hold.
	m, _ = pitbull()
	m.Step(dt, nil, nil)
	if m.Phase != Loose || m.Reason != "lost" {
		t.Errorf("a pitbull round whose target is gone went phase %d for %q, want Loose for \"lost\"", m.Phase, m.Reason)
	}

	// The jet past the look cone, behind the round.
	m, target2 := pitbull()
	target2.Position = m.Position.Subtract(m.Velocity.Normalize().Scale(3000))
	m.Step(dt, nil, target2)
	if m.Phase != Loose || m.Reason != "gimbal" {
		t.Errorf("a pitbull round its target beat for the cone went phase %d for %q, want Loose for \"gimbal\"", m.Phase, m.Reason)
	}
	// Its battery running out after keeps the cause it went loose for.
	for m.Life > -1 {
		m.Advance(dt, nil, target2)
	}
	if m.Reason != "gimbal" {
		t.Errorf("a round loose on the gimbal whose battery then ran out reads %q, want \"gimbal\"", m.Reason)
	}

	// Still guiding when the battery runs out.
	m = New(flight.Vec3{Y: 5000}, flight.Vec3{X: 300}, &Target{Position: flight.Vec3{X: 400000, Y: 5000}}, environment, 0)
	for m.Life > -1 {
		if m.Phase == Loose && m.Life > 0 {
			t.Fatalf("the round went loose for %q at %.1f s, before its battery ran out", m.Reason, m.Time)
		}
		m.Advance(dt, nil, nil)
	}
	if m.Phase != Loose || m.Reason != "battery" {
		t.Errorf("a round still guiding when its battery ran out went phase %d for %q, want Loose for \"battery\"", m.Phase, m.Reason)
	}

	for k, reason := range append([]string{""}, Reasons...) {
		if got := (&Model{Reason: reason}).Cause(); got != k {
			t.Errorf("Cause of %q is %d, want %d", reason, got, k)
		}
	}
}

// TestPredict (#309): the fire control's forecast of a round in flight. A
// supported shot flown with the model goes active and fuses when the forecast
// made at launch said, and when the one made from its own state 12 s into the
// flight said; a round already inside activation reads 0, and one whose battery
// is nearly spent is forecast to come to neither.
func TestPredict(t *testing.T) {
	environment := flight.Environment{Frame: scene, Chart: scene}
	_, sound := atmosphere(8000)
	target := Target{Position: flight.Vec3{X: 40000, Y: 8000}, Velocity: flight.Vec3{X: -250}}
	m := New(flight.Vec3{Y: 8000}, flight.Vec3{X: 0.9 * sound}, &target, environment, 0)
	launch := Predict(m.Position, m.Velocity, 0, target, environment, 0)
	var middle Forecast
	asked, active, fused := -1.0, -1.0, -1.0
	for m.Time < Battery && fused < 0 {
		if asked < 0 && m.Time >= 12 {
			asked, middle = m.Time, Predict(m.Position, m.Velocity, m.Time, target, environment, 0)
		}
		support := target
		if !m.Step(dt, &support, &target) {
			break
		}
		target.Position = target.Position.Add(target.Velocity.Scale(dt))
		if active < 0 && m.Phase != Midcourse {
			active = m.Time
		}
		if fired, _ := m.Fused(dt, target); fired {
			fused = m.Time
		}
	}
	if active < 0 || fused < 0 {
		t.Fatalf("the supported round went active at %.1f s and fused at %.1f s, want both", active, fused)
	}
	for _, c := range []struct {
		name      string
		got, want float64
	}{
		{"the launch forecast's time to active", launch.Active, active},
		{"the launch forecast's time to go", launch.Impact, fused},
		{"the forecast at 12 s's time to active", asked + middle.Active, active},
		{"the forecast at 12 s's time to go", asked + middle.Impact, fused},
	} {
		if math.Abs(c.got-c.want) > 0.6 {
			t.Errorf("%s reads %.2f s, the round flew %.2f s", c.name, c.got, c.want)
		}
	}

	inside := Predict(flight.Vec3{Y: 8000}, flight.Vec3{X: 900}, 20, Target{Position: flight.Vec3{X: 10000, Y: 8000}, Velocity: flight.Vec3{X: -250}}, environment, 0)
	if inside.Active != 0 || inside.Impact <= 0 {
		t.Errorf("a round 10 km out is forecast %+v, want active 0 and an impact", inside)
	}
	spent := Predict(flight.Vec3{Y: 8000}, flight.Vec3{X: 700}, Battery-5, Target{Position: flight.Vec3{X: 30000, Y: 8000}, Velocity: flight.Vec3{X: -250}}, environment, 0)
	if spent.Active != -1 || spent.Impact != -1 {
		t.Errorf("a round 5 s from the end of its battery 30 km out is forecast %+v, want neither", spent)
	}
}

// TestPredictBounded: the page hands Predict a time since launch it does not
// check, and the core serves every export from one goroutine. A time that is
// not a number made the round's life, fuel and position NaN, so no step ended
// the flight and no miss compared, and the call never returned: it now
// forecasts nothing. A time before launch is taken as launch, not as a motor
// fuller than it holds.
func TestPredictBounded(t *testing.T) {
	environment := flight.Environment{Frame: scene, Chart: scene}
	target := Target{Position: flight.Vec3{X: 40000, Y: 8000}, Velocity: flight.Vec3{X: -250}}
	predict := func(since float64) Forecast {
		done := make(chan Forecast, 1)
		go func() { done <- Predict(flight.Vec3{Y: 8000}, flight.Vec3{X: 270}, since, target, environment, 0) }()
		select {
		case forecast := <-done:
			return forecast
		case <-time.After(10 * time.Second):
			t.Fatalf("THE POINT: Predict with time %v has not returned after 10 s", since)
			return Forecast{}
		}
	}
	if forecast := predict(math.NaN()); forecast.Active != -1 || forecast.Impact != -1 {
		t.Errorf("a time that is not a number is forecast %+v, want neither", forecast)
	}
	launch := predict(0)
	if launch.Active <= 0 || launch.Impact <= 0 {
		t.Fatalf("CONTROL: the launch forecast is %+v, want both", launch)
	}
	if early := predict(-50); early != launch {
		t.Errorf("a time 50 s before launch is forecast %+v, want the launch's %+v", early, launch)
	}
}

// TestLadder: the launch zone against real geometries — the rungs order
// (Escape ≤ Max ≤ Aero), head-on beats tail-chase, altitude stretches every
// rung, and the floor sits under them all.
func TestLadder(t *testing.T) {
	_, high := atmosphere(10000)
	head := Ladder(
		Target{Position: flight.Vec3{Y: 10000}, Velocity: flight.Vec3{X: 0.9 * high}},
		Target{Position: flight.Vec3{X: 70000, Y: 10000}, Velocity: flight.Vec3{X: -0.9 * high}},
		flight.Environment{Frame: scene, Chart: scene}, 0,
	)
	if !(head.Minimum < head.Escape && head.Escape <= head.Max && head.Max <= head.Aero) {
		t.Fatalf("head-on rungs disordered: %+v", head)
	}
	if head.Max < 40000 || head.Max > 115000 {
		t.Fatalf("head-on Rmax %.0f km outside a plausible band", head.Max/1000)
	}
	if head.Active <= 0 {
		t.Fatalf("A-time preview missing at %.0f km", 70.0)
	}

	tail := Ladder(
		Target{Position: flight.Vec3{Y: 10000}, Velocity: flight.Vec3{X: 0.9 * high}},
		Target{Position: flight.Vec3{X: 40000, Y: 10000}, Velocity: flight.Vec3{X: 0.9 * high}},
		flight.Environment{Frame: scene, Chart: scene}, 0,
	)
	if tail.Max >= head.Max*0.7 {
		t.Fatalf("tail-chase Rmax %.0f km should sit well under head-on %.0f km", tail.Max/1000, head.Max/1000)
	}

	_, low := atmosphere(1000)
	deck := Ladder(
		Target{Position: flight.Vec3{Y: 1000}, Velocity: flight.Vec3{X: 0.9 * low}},
		Target{Position: flight.Vec3{X: 40000, Y: 1000}, Velocity: flight.Vec3{X: -0.9 * low}},
		flight.Environment{Frame: scene, Chart: scene}, 0,
	)
	if deck.Max >= head.Max {
		t.Fatalf("deck Rmax %.0f km should sit under high-altitude %.0f km", deck.Max/1000, head.Max/1000)
	}
	if deck.Escape > deck.Max || deck.Aero < deck.Max {
		t.Fatalf("deck rungs disordered: %+v", deck)
	}
}

// TestLadderInnerEdge: the band under the first arriving rung is flown, not taken
// on trust down to the floor. With the shooter's nose on a target 1,500 m out
// crossing at 300 m/s, the round misses by more than 500 m from every range
// between 800 and 1,800 m; crossing at 250 m/s it misses from 1,200 and 1,400 m
// with the shorter shots arriving under that hole. Neither shot is in the zone.
func TestLadderInnerEdge(t *testing.T) {
	shooter := Target{Position: flight.Vec3{Y: 6000}, Velocity: flight.Vec3{X: 250}}
	for _, crossing := range []float64{300, 250} {
		z := Ladder(shooter, Target{Position: flight.Vec3{X: 1500, Y: 6000}, Velocity: flight.Vec3{Z: crossing}}, flight.Environment{Frame: scene, Chart: scene}, 0)
		if z.Minimum <= 1500 || z.Minimum >= z.Max {
			t.Errorf("crossing at %.0f m/s: the zone endorses the 1,500 m shot its round misses: %+v", crossing, z)
		}
	}

	// The positive control: a stern chase at the same range arrives, and keeps
	// the floor as its inner edge.
	if z := Ladder(shooter, Target{Position: flight.Vec3{X: 1500, Y: 6000}, Velocity: flight.Vec3{X: 200}}, flight.Environment{Frame: scene, Chart: scene}, 0); !(z.Minimum < 1500 && 1500 <= z.Max) {
		t.Errorf("a stern chase at 1,500 m should still be a shot, got %+v", z)
	}
}

// TestTerminalMiss: the endgame must be TIGHT — a well-guided round passes
// close enough that the warhead does the rest, against a straight target and
// against one breaking hard. A graze at 8-12 m is a miss in everything but
// name: the fragments spray past a fighter-sized body.
func TestTerminalMiss(t *testing.T) {
	fly := func(evading bool) float64 {
		_, sound := atmosphere(6000)
		start := Target{Position: flight.Vec3{X: 20000, Y: 6000}, Velocity: flight.Vec3{X: -0.9 * sound}}
		m := New(flight.Vec3{Y: 6000}, flight.Vec3{X: 0.9 * sound}, &Target{Position: start.Position, Velocity: start.Velocity}, flight.Environment{Frame: scene, Chart: scene}, 0)
		target := start
		closest := math.MaxFloat64
		for m.Time < 60 {
			if !m.Step(dt, &Target{Position: target.Position, Velocity: target.Velocity}, &target) {
				break
			}
			if evading && m.Time > 3 {
				// A 7.5 g level break away from the shot.
				speed := target.Velocity.Length()
				turn := flight.Vec3{X: -target.Velocity.Z, Z: target.Velocity.X}.Normalize().Scale(7.5 * 9.80665 * dt)
				target.Velocity = target.Velocity.Add(turn).Normalize().Scale(speed)
			}
			target.Position = target.Position.Add(target.Velocity.Scale(dt))
			if miss := m.Position.Subtract(target.Position).Length(); miss < closest {
				closest = miss
			}
		}
		return closest
	}
	if miss := fly(false); miss > 3 {
		t.Fatalf("straight target: closest approach %.1f m, want under 3", miss)
	}
	// Augmented PN is what earns this number: plain proportional navigation
	// grazes a breaking target at 8-15 m, which the fragments spray past.
	if miss := fly(true); miss > 4 {
		t.Fatalf("breaking target: closest approach %.1f m, want under 4", miss)
	}
}

// TestAdvanceFusesOnTheTargetWhereItIs: Advance flies the target along each
// slice with the round, and the fuse rewinds both across the slice from where
// they are at its end, so the target is moved on before the fuse reads it. A
// round passing 6 m from a jet crossing at 400 m/s measures a 6 m pass and
// records where the jet was as it burst; read a slice behind, the jet stood
// 1.7 m back along its path and the pass measured 6.2 m.
func TestAdvanceFusesOnTheTargetWhereItIs(t *testing.T) {
	crossing := flight.Vec3{X: 400}
	m := New(flight.Vec3{Y: 3000}, crossing.Add(flight.Vec3{Z: 1000}), nil, flight.Environment{Frame: scene, Chart: scene}, 0)
	m.Time = 10
	truth := Target{Position: flight.Vec3{Y: 3006, Z: 1}, Velocity: crossing} // closing along Z alone: the pass is the 6 m in Y
	_, fired, burst := m.Advance(1.0/60, nil, &truth)
	if !fired {
		t.Fatalf("a pass 6 m from the jet never fused (closest %.2f m)", m.Least)
	}
	if math.Abs(m.Least-6) > 0.05 {
		t.Errorf("a pass 6 m from a crossing jet measured %.2f m", m.Least)
	}
	if off := burst.Subtract(m.Struck); math.Abs(off.Length()-6) > 0.05 || math.Abs(off.X) > 0.05 {
		t.Errorf("the burst sits %.2f m from the jet where it was as it burst (%.2f m along his path), want 6 m square to it", off.Length(), off.X)
	}
}

// TestFuseClosest: the fuse fires at the closest approach, not where the round
// enters its radius, so a round passing 3 m from the target bursts 3 m from it.
// Firing on entry burst every round 15-20 m out, beyond the 16.8 m its
// fragments reach.
func TestFuseClosest(t *testing.T) {
	for _, miss := range []float64{0.5, 3, 12} {
		m := &Model{Position: flight.Vec3{X: -300}, Velocity: flight.Vec3{X: 1100}, Time: 10}
		truth := Target{Position: flight.Vec3{Y: miss}}
		fired := false
		for step := 0; step < 240 && !fired; step++ {
			m.Position = m.Position.Add(m.Velocity.Scale(dt))
			var burst flight.Vec3
			if fired, burst = m.Fused(dt, truth); fired {
				if off := burst.Subtract(truth.Position).Length(); math.Abs(off-miss) > 0.5 {
					t.Errorf("a pass %.1f m from the target burst %.1f m from it", miss, off)
				}
			}
		}
		if !fired {
			t.Errorf("a pass %.1f m from the target never fused", miss)
		}
	}
	// Outside the radius it stays quiet however close the pass is to it.
	m := &Model{Position: flight.Vec3{X: -300}, Velocity: flight.Vec3{X: 1100}, Time: 10}
	for step := 0; step < 240; step++ {
		m.Position = m.Position.Add(m.Velocity.Scale(dt))
		if fired, _ := m.Fused(dt, Target{Position: flight.Vec3{Y: Fuse + 1}}); fired {
			t.Fatalf("a pass %.0f m out fused", Fuse+1)
		}
	}
}

// TestFrameRate: the flight is the same whatever the caller's stride —
// Advance dices dt into fixed slices, so a 30 Hz client and a 240 Hz server
// fly the same missile to the same terminal accuracy.
func TestFrameRate(t *testing.T) {
	fly := func(stride float64) (flight.Vec3, bool) {
		_, sound := atmosphere(6000)
		target := Target{Position: flight.Vec3{X: 20000, Y: 6000}, Velocity: flight.Vec3{X: -0.9 * sound}}
		m := New(flight.Vec3{Y: 6000}, flight.Vec3{X: 0.9 * sound}, &Target{Position: target.Position, Velocity: target.Velocity}, flight.Environment{Frame: scene, Chart: scene}, 0)
		fused := false
		for m.Time < 60 {
			alive, fired, _ := m.Advance(stride, &Target{Position: target.Position, Velocity: target.Velocity}, &target)
			target.Position = target.Position.Add(target.Velocity.Scale(stride))
			if fired {
				fused = true
				break
			}
			if !alive {
				break
			}
		}
		return m.Position, fused
	}
	// The claim is that a slow caller flies the same missile: both strides
	// arrive inside the warhead envelope (the fuse ends both flights at the
	// same trigger), and the flown paths agree. The PRECISION claim lives in
	// TestTerminalMiss at the core stride.
	slow, slowFused := fly(1.0 / 30)
	fast, fastFused := fly(1.0 / 240)
	if !slowFused || !fastFused {
		t.Fatalf("fused at 30 Hz: %v, at 240 Hz: %v — both strides must arrive", slowFused, fastFused)
	}
	if drift := slow.Subtract(fast).Length(); drift > 60 {
		t.Fatalf("30 Hz and 240 Hz flights diverged by %.0f m", drift)
	}
}

// TestChaff (#29): a beaming defender's chaff takes the seeker with the sea or
// the sky behind him (#258), and a hot or cold defender's is rejected; a
// seduced seeker that reaches its cloud reacquires.
func TestChaff(t *testing.T) {
	_, sound := atmosphere(6000)
	launch := func(beaming bool, height float64) (*Model, Target) {
		// Approach HOT to Pitbull: a beaming target cannot be freshly acquired. The
		// established track holds through the notch; only chaff steals it.
		target := Target{Position: flight.Vec3{X: 14000, Y: height}, Velocity: flight.Vec3{X: -0.9 * sound}}
		m := New(flight.Vec3{Y: 6000}, flight.Vec3{X: 0.9 * sound}, &Target{Position: target.Position, Velocity: target.Velocity}, flight.Environment{Frame: scene, Chart: scene}, 0)
		for m.Time < 60 && m.Phase != Pitbull {
			if !m.Step(dt, &Target{Position: target.Position, Velocity: target.Velocity}, &target) {
				break
			}
			target.Position = target.Position.Add(target.Velocity.Scale(dt))
		}
		if m.Phase != Pitbull {
			t.Fatalf("never reached Pitbull (phase %d)", m.Phase)
		}
		if beaming {
			target.Velocity = flight.Vec3{Z: 0.9 * sound}
		}
		return m, target
	}

	// Out of the notch: rejected, and the intercept continues to a fuse.
	m, target := launch(false, 2000)
	if m.Distract(target.Position, target) {
		t.Fatalf("a hot target's chaff seduced the seeker — the velocity gate must reject it")
	}
	if m.Phase != Pitbull {
		t.Fatalf("a rejected bloom disturbed the track (phase %d)", m.Phase)
	}

	// Beaming with the sky behind him: the cloud shares his doppler cell all
	// the same, so it seduces (#258). The sea is what hides him from a seeker
	// still looking for him, not what lets the chaff work.
	m, target = launch(true, 6000)
	if !m.Distract(target.Position, target) {
		t.Fatalf("a beaming target's chaff failed to seduce the seeker with the sky behind him")
	}

	// In the notch, the sea behind him: seduced — the track becomes the
	// cloud, immune to truth capture and datalink while held.
	m, target = launch(true, 2000)
	bloom := target.Position
	if !m.Distract(bloom, target) {
		t.Fatalf("a beaming target's chaff failed to seduce")
	}
	if m.Phase != Active {
		t.Fatalf("seduction left phase %d, want Active", m.Phase)
	}
	if again := m.Distract(bloom, target); again {
		t.Fatalf("a held seeker took a second bloom")
	}
	// While held, the round closes on the CLOUD, not the defender: feed it
	// perfect datalink on the real target and watch it ignore the feed.
	for i := 0; i < int(1.0/dt); i++ {
		m.Step(dt, &Target{Position: target.Position, Velocity: target.Velocity}, &target)
		target.Position = target.Position.Add(target.Velocity.Scale(dt))
	}
	if drift := m.relative(m.Estimate, bloom).Length(); drift > 200 {
		t.Fatalf("held estimate wandered %.0f m from the cloud — datalink or truth capture leaked through", drift)
	}

	// The release: past the hold, a defender still in the cone and now out
	// of the notch is reacquired — and the miss it bought is real distance.
	for m.Time < Battery && m.held > 0 {
		m.Step(dt, nil, &target)
		target.Position = target.Position.Add(target.Velocity.Scale(dt))
	}
	target.Velocity = flight.Vec3{X: -0.7 * sound, Z: 0.3 * sound} // out of the notch, turning back hot
	recaptured := false
	for i := 0; i < int(8.0/dt); i++ {
		m.Step(dt, nil, &target)
		target.Position = target.Position.Add(target.Velocity.Scale(dt))
		if m.Phase == Pitbull {
			recaptured = true
			break
		}
	}
	if !recaptured {
		t.Fatalf("the seeker never reacquired a co-cone defender after the hold (phase %d)", m.Phase)
	}
}

// TestChaffDefeat (#29): flown end to end, the notch-and-chaff defence below
// the round turns a killing shot into a miss. The same geometry without chaff
// fuses, and so does the same defence flown level with the round: the cloud
// takes the seeker there too (#258), but with the sky behind the defender
// nothing hides him when the hold lets go, and the seeker takes him back.
func TestChaffDefeat(t *testing.T) {
	_, sound := atmosphere(6000)
	fly := func(dispensing bool, height float64) (bool, float64, bool) {
		// The defender starts HOT (so the seeker can build its track), then
		// breaks into the beam and dispenses as the seeker goes terminal —
		// the notch-and-chaff defence flown as briefed.
		target := Target{Position: flight.Vec3{X: 16000, Y: height}, Velocity: flight.Vec3{X: -0.85 * sound}}
		m := New(flight.Vec3{Y: 6000}, flight.Vec3{X: 0.9 * sound}, &Target{Position: target.Position, Velocity: target.Velocity}, flight.Environment{Frame: scene, Chart: scene}, 0)
		offered, broke := false, false
		for m.Time < Battery {
			if !m.Step(dt, nil, &target) {
				break
			}
			target.Position = target.Position.Add(target.Velocity.Scale(dt))
			// The beam is FLOWN, not set once: each step re-squares the defender's
			// velocity to the current line of sight. A fixed heading drifts out of the
			// notch as the geometry rotates and the seeker reacquires.
			if m.Phase == Pitbull {
				broke = true // the RWR terminal call: break into the beam NOW
			}
			if broke {
				sight := target.Position.Subtract(m.Position).Normalize()
				beam := flight.Vec3{X: -sight.Z, Z: sight.X}
				if beam.Dot(target.Velocity) < 0 && (beam.Z != 0 || beam.X != 0) {
					beam = beam.Scale(-1)
				}
				target.Velocity = beam.Scale(0.85 * sound)
			}
			// Chaff AFTER the velocity is squared to the line of sight: beam
			// first, then dispense — the order is the doctrine, and a bloom
			// dropped while still hot is rejected on doppler (TestChaff).
			if broke && !offered && dispensing {
				offered = m.Distract(target.Position, target)
			}
			if fired, _ := m.Fused(dt, target); fired {
				return true, m.Least, offered
			}
		}
		return false, m.Least, offered
	}
	fused, _, _ := fly(false, 2000)
	if !fused {
		t.Fatalf("the control shot (no chaff) never fused — the test geometry is broken")
	}
	fused, closest, took := fly(true, 2000)
	if fused || !took {
		t.Fatalf("the chaff-in-the-notch shot fused %v, the cloud taken %v (closest %.0f m)", fused, took, closest)
	}
	if closest < 100 {
		t.Fatalf("the deceived round still passed within %.0f m", closest)
	}
	if fused, closest, took := fly(true, 6000); !fused || !took {
		t.Fatalf("beam and chaff level with the round, the sky behind the defender: fused %v, the cloud taken %v (closest %.0f m); want the cloud taken and the defender taken back", fused, took, closest)
	}
}

// TestBeacon (#31): a radiating defender flying the full beam-and-chaff defence
// still dies, and the beacon guides beyond seeker range. Going quiet mid-flight
// hands the round back to its ordinary rules.
func TestBeacon(t *testing.T) {
	_, sound := atmosphere(6000)

	// The chaff defence below the round, radiating: the round eats the beam
	// and the bloom.
	fly := func(radiating func(m *Model) bool) (bool, float64) {
		target := Target{Position: flight.Vec3{X: 16000, Y: 2000}, Velocity: flight.Vec3{X: -0.85 * sound}}
		m := New(flight.Vec3{Y: 6000}, flight.Vec3{X: 0.9 * sound}, &Target{Position: target.Position, Velocity: target.Velocity}, flight.Environment{Frame: scene, Chart: scene}, 0)
		offered, broke := false, false
		for m.Time < Battery {
			m.Beacon = radiating(m)
			if !m.Step(dt, nil, &target) {
				break
			}
			target.Position = target.Position.Add(target.Velocity.Scale(dt))
			if m.Phase == Pitbull || m.Beacon {
				broke = true
			}
			if broke {
				sight := target.Position.Subtract(m.Position).Normalize()
				beam := flight.Vec3{X: -sight.Z, Z: sight.X}
				if beam.Dot(target.Velocity) < 0 {
					beam = beam.Scale(-1)
				}
				target.Velocity = beam.Scale(0.85 * sound)
			}
			if broke && !offered {
				offered = m.Distract(target.Position, target)
			}
			if fired, _ := m.Fused(dt, target); fired {
				return true, m.Least
			}
		}
		return false, m.Least
	}

	fused, _ := fly(func(m *Model) bool { return true })
	if !fused {
		t.Fatalf("the radiating defender's beam-and-chaff defence still worked — HOJ must override both")
	}
	fused, closest := fly(func(m *Model) bool { return false })
	if fused {
		t.Fatalf("the quiet defender died (closest %.0f m) — the control case must match TestChaffDefeat", closest)
	}

	// Angle at any range: a beacon guides a round with NO datalink from far
	// beyond the seeker's activation, where an unsupported quiet shot would
	// coast into nothing.
	long := func(radiating bool, crossing bool) float64 {
		// Each case needs its own geometry: the seeker's 18 km basket and 60-degree
		// cone would eventually acquire a crossing target, so the control drags. The
		// estimate is deliberately wrong in both; only the beacon can find it.
		velocity := flight.Vec3{X: 0.85 * sound} // dragging: run straight away
		start := flight.Vec3{X: 45000, Y: 8000}
		if crossing {
			velocity = flight.Vec3{Z: -0.8 * sound}
			start = flight.Vec3{X: 30000, Y: 8000}
		}
		target := Target{Position: start, Velocity: velocity}
		m := New(flight.Vec3{Y: 8000}, flight.Vec3{X: 0.9 * sound}, &Target{Position: start.Add(flight.Vec3{Z: 3000}), Velocity: flight.Vec3{}}, flight.Environment{Frame: scene, Chart: scene}, 0)
		m.Life = 1e9
		for m.Time < 200 {
			m.Beacon = radiating
			if !m.Step(dt, nil, &target) {
				break
			}
			target.Position = target.Position.Add(target.Velocity.Scale(dt))
			if fired, _ := m.Fused(dt, target); fired {
				break
			}
		}
		return m.Least
	}
	if miss := long(true, true); miss > Fuse {
		t.Fatalf("the beacon-guided long shot missed by %.0f m", miss)
	}
	if miss := long(false, false); miss < 5000 {
		t.Fatalf("the unsupported quiet long shot got within %.0f m — the control is broken", miss)
	}
}

// TestBeaconHandsOver (#246): a round homing on a jammer that breaks hard in
// the endgame still fuses: inside terminal range the seeker takes the jet by
// its own return through the jamming, and its track guides it where the angle
// alone passed tens of metres wide.
func TestBeaconHandsOver(t *testing.T) {
	_, sound := atmosphere(8000)
	fly := func(start float64) (bool, float64) {
		target := Target{Position: flight.Vec3{X: 30000, Y: 8000}, Velocity: flight.Vec3{X: -0.8 * sound}}
		m := New(flight.Vec3{Y: 8000}, flight.Vec3{X: 0.9 * sound}, &Target{Position: target.Position, Velocity: target.Velocity}, flight.Environment{Frame: scene, Chart: scene}, 0)
		for m.Time < Battery {
			m.Beacon = true // jamming throughout, and no datalink
			if !m.Step(dt, nil, &target) {
				break
			}
			if target.Position.Subtract(m.Position).Length() < start {
				// A level break at about 7 g across the round's line.
				speed := target.Velocity.Length()
				side := flight.Vec3{X: -target.Velocity.Z, Z: target.Velocity.X}.Scale(1 / speed)
				target.Velocity = target.Velocity.Add(side.Scale(7 * 9.80665 * dt)).Normalize().Scale(speed)
			}
			target.Position = target.Position.Add(target.Velocity.Scale(dt))
			if fired, _ := m.Fused(dt, target); fired {
				return true, m.Least
			}
		}
		return false, m.Least
	}
	for _, at := range []float64{6000, 4000, 2500} {
		if fused, least := fly(at); !fused {
			t.Errorf("a jammer breaking at 7 g from %.0f m out beat the round, closest %.1f m: the seeker never took him", at, least)
		}
	}
}

// TestBeaconListens: a round homing on a jam far beyond its seeker's reach is
// listening, not transmitting, so it stays in midcourse: the target's warning
// receiver has no active seeker to hear, the shooter's doctrine still sees an
// unsupported midcourse round, and the jam stopping hands it back to its
// datalink. Its own radar comes on only inside the reach it has against a
// quiet target.
func TestBeaconListens(t *testing.T) {
	_, sound := atmosphere(8000)
	fly := func(jam float64) (float64, float64) {
		target := Target{Position: flight.Vec3{X: 50000, Y: 8000}, Velocity: flight.Vec3{X: -0.8 * sound}}
		m := New(flight.Vec3{Y: 8000}, flight.Vec3{X: 0.9 * sound}, &Target{Position: target.Position, Velocity: target.Velocity}, flight.Environment{Frame: scene, Chart: scene}, 0)
		early, woke := -1.0, -1.0 // the farthest it was ever past midcourse beyond the seeker's reach, and the range it woke at
		for m.Time < Battery {
			m.Beacon = m.Time < jam
			if !m.Step(dt, &Target{Position: target.Position, Velocity: target.Velocity}, &target) {
				break
			}
			target.Position = target.Position.Add(target.Velocity.Scale(dt))
			reach := target.Position.Subtract(m.Position).Length()
			if m.Phase != Midcourse && reach > Activation+500 && reach > early {
				early = reach
			}
			if m.Phase != Midcourse && woke < 0 {
				woke = reach
			}
			if fired, _ := m.Fused(dt, target); fired {
				break
			}
		}
		return early, woke
	}
	// Jamming for the first 15 s of a 50 km shot, then quiet.
	if early, _ := fly(15); early >= 0 {
		t.Fatalf("the round homing on a jam left midcourse %.0f m from the jet, beyond its %.0f m seeker reach", early, Activation)
	}
	// Jamming all the way in: the seeker comes on at its reach, not before.
	early, woke := fly(Battery)
	if early >= 0 {
		t.Fatalf("the round homing on a jam all the way in left midcourse %.0f m out", early)
	}
	if woke < 0 || woke > Activation {
		t.Fatalf("the round homing on a jam never turned its seeker on inside %.0f m (woke at %.0f m)", Activation, woke)
	}
}

// TestChaffResolve (#29 addendum): up close the seeker resolves the jet
// from its cloud — the skin return dominates the cell and no bloom seduces,
// however well the defender is beaming. Chaff is a mid-game defence; the
// endgame belongs to geometry.
func TestChaffResolve(t *testing.T) {
	_, sound := atmosphere(6000)
	target := Target{Position: flight.Vec3{X: 14000, Y: 6000}, Velocity: flight.Vec3{X: -0.9 * sound}}
	m := New(flight.Vec3{Y: 6000}, flight.Vec3{X: 0.9 * sound}, &Target{Position: target.Position, Velocity: target.Velocity}, flight.Environment{Frame: scene, Chart: scene}, 0)
	for m.Time < 60 && m.Phase != Pitbull {
		if !m.Step(dt, &Target{Position: target.Position, Velocity: target.Velocity}, &target) {
			break
		}
		target.Position = target.Position.Add(target.Velocity.Scale(dt))
	}
	if m.Phase != Pitbull {
		t.Fatalf("never reached Pitbull")
	}
	// Close to inside the resolve floor, then beam and dispense: rejected.
	for m.relative(m.Position, target.Position).Length() > Resolve-200 {
		if !m.Step(dt, nil, &target) {
			t.Fatalf("round died closing")
		}
		target.Position = target.Position.Add(target.Velocity.Scale(dt))
	}
	target.Velocity = flight.Vec3{Z: 0.9 * sound} // the beam — perfect geometry
	if m.Distract(target.Position, target) {
		t.Fatalf("a bloom seduced inside the resolve floor — the skin return must dominate up close")
	}
	if m.Phase != Pitbull {
		t.Fatalf("the rejected bloom disturbed the track (phase %d)", m.Phase)
	}
}

// TestEscapeTurnFromExactlyHeadOn is #105's gate. The escape rung flies the
// target away at 7.5 g, and it aims at the component of the flee direction
// PERPENDICULAR to the present heading. A target flying exactly down the line
// of sight at the shooter makes that component the zero vector, so Normalize()
// has nothing to point at and the break silently never happens: Escape then
// reads identically to Max, and the target's velocity is unchanged after a
// hundred seconds of nominal 7.5 g. Real geometry carries enough float noise to
// step around it -- building the same shot as {X: 250*cos(pi), Z: 250*sin(pi)}
// leaves ~3e-14 of perpendicular component, which is plenty -- so this is
// reachable only from an exactly axis-aligned setup. Which is precisely what a
// test writes.
func TestEscapeTurnFromExactlyHeadOn(t *testing.T) {
	shooter := Target{Position: flight.Vec3{Y: 9144}, Velocity: flight.Vec3{X: 250}}
	// EXACTLY anti-parallel: no perpendicular component whatsoever.
	target := Target{Position: flight.Vec3{X: 30000, Y: 9144}, Velocity: flight.Vec3{X: -250}}
	zone := Ladder(shooter, target, flight.Environment{Frame: scene, Chart: scene}, 0)
	if zone.Escape >= zone.Max {
		t.Errorf("an exactly head-on target never broke: Escape %.0f, Max %.0f — the escape turn is degenerate",
			zone.Escape, zone.Max)
	}
	// And it must be a real break rather than a rounding: a sustained 7.5 g
	// reversal over the round's whole flight costs a large share of the reach.
	if zone.Escape > zone.Max*0.8 {
		t.Errorf("the break barely moved the rung: Escape %.0f is %.0f%% of Max %.0f",
			zone.Escape, 100*zone.Escape/zone.Max, zone.Max)
	}
	// The control: an oblique shot has always worked, and must still. If this
	// fails too, the guard broke the ordinary path rather than fixing the edge.
	oblique := Target{Position: flight.Vec3{X: 30000, Y: 9144},
		Velocity: flight.Vec3{X: 250 * math.Cos(2.356), Z: 250 * math.Sin(2.356)}}
	if z := Ladder(shooter, oblique, flight.Environment{Frame: scene, Chart: scene}, 0); z.Escape >= z.Max {
		t.Errorf("the oblique escape regressed: Escape %.0f, Max %.0f", z.Escape, z.Max)
	}
}

// atmosphere is the standard air at altitude, density and the speed of sound,
// as the round reads it.
func atmosphere(altitude float64) (float64, float64) {
	air := flight.Atmosphere(altitude, flight.Environment{})
	return air.Density, air.Sound
}

// TestRoundFliesTheWeather: the round carried an ISA of its own with no
// environment, while every jet and every other weapon reads the flight core's
// in the session's weather - so on a day of non-standard air the AMRAAM alone
// flew standard air, and its launch zone disagreed with the round the HUD
// flies.
func TestRoundFliesTheWeather(t *testing.T) {
	empty := Mass - Propellant
	standard := Ceiling(650, 5000, empty, flight.Environment{})
	var warm flight.Environment
	warm.Temperature = 30
	if hot := Ceiling(650, 5000, empty, warm); hot >= standard {
		t.Errorf("the round turns at %.1f g in air 30 K warmer and %.1f g in standard air: it does not read the weather", hot/9.80665, standard/9.80665)
	}
}

// TestMaddogHoldsItsLine (#301): a round launched with no estimate searches
// along the line it left the rail on until its seeker finds a jet. With the
// estimate left at zero it steered at the frame's origin and dived into the
// sea from wherever it was fired.
func TestMaddogHoldsItsLine(t *testing.T) {
	_, sound := atmosphere(5000)
	m := New(flight.Vec3{X: 20000, Y: 5000, Z: -8000}, flight.Vec3{X: 0.9 * sound}, nil, flight.Environment{Frame: scene, Chart: scene}, 0)
	lowest := m.Position.Y
	for m.Time < 60 {
		if alive, _, _ := m.Advance(1.0/60, nil, nil); !alive {
			t.Fatalf("the maddog died at %.1f s", m.Time)
		}
		lowest = math.Min(lowest, m.Position.Y)
	}
	if heading := m.Velocity.Normalize(); heading.X < 0.98 {
		t.Errorf("the maddog turned off its line: heading %+v at 60 s", heading)
	}
	if lowest < 4500 {
		t.Errorf("the maddog sank to %.0f m from its 5000 m launch", lowest)
	}

	// And it still takes a jet it finds ahead: the search line gives way to
	// the seeker (TestVisual flies the head-on case from the rail).
	m = New(flight.Vec3{Y: 5000}, flight.Vec3{X: 0.9 * sound}, nil, flight.Environment{Frame: scene, Chart: scene}, 0)
	target := Target{Position: flight.Vec3{X: 9000, Y: 5000, Z: 1500}, Velocity: flight.Vec3{Z: 200}}
	fused := false
	for m.Time < 40 && !fused {
		_, fused, _ = m.Advance(1.0/60, nil, &target)
		target.Position = target.Position.Add(target.Velocity.Scale(1.0 / 60))
	}
	if !fused {
		t.Errorf("the maddog never took a crossing jet ahead of it (phase %d)", m.Phase)
	}

	// Whatever takes it up for a moment - a datalink, a jammer's strobe, its
	// own seeker - ends the search: when that falls silent the round flies on
	// at the estimate it was left, never back to the line it left the rail on.
	jet := Target{Position: flight.Vec3{X: 14000, Y: 5000, Z: 4000}, Velocity: flight.Vec3{X: -200}}
	beam := Target{Position: flight.Vec3{X: 12000, Y: 5000, Z: 4000}, Velocity: flight.Vec3{X: -79, Z: 237}}
	for _, c := range []struct {
		name           string
		support, truth *Target
		beacon, chaff  bool
	}{
		{"a datalink", &Target{Position: flight.Vec3{X: 30000, Y: 5000, Z: 15000}}, nil, false, false},
		{"a jammer", nil, &jet, true, false},
		{"its seeker", nil, &jet, false, false},
		{"a chaff bloom", nil, nil, false, true},
	} {
		m = New(flight.Vec3{Y: 5000}, flight.Vec3{X: 0.9 * sound}, nil, flight.Environment{Frame: scene, Chart: scene}, 0)
		m.Beacon = c.beacon
		if c.chaff {
			m.Advance(1.0/60, nil, nil)
			if !m.Distract(beam.Position, beam) {
				t.Fatalf("a searching maddog refused a bloom beside a beaming jet (phase %d)", m.Phase)
			}
		}
		for m.Time < 1 {
			m.Advance(1.0/60, c.support, c.truth)
		}
		m.Beacon = false
		left, drift, since := m.Estimate, m.Drift, m.Time
		for m.Time < 6 {
			m.Advance(1.0/60, nil, nil)
		}
		if off := m.Estimate.Subtract(left.Add(drift.Scale(m.Time - since))).Length(); off > 1 || m.Phase == Loose {
			t.Errorf("%s took the maddog up for a second, then it went back to searching along its line: its estimate %.0f m off the one it was left, phase %d", c.name, off, m.Phase)
		}
	}

	// In a crosswind its line drifts with the air, at the wind's own speed.
	windy := flight.Environment{Frame: scene, Chart: scene}
	windy.Wind = flight.Vec3{Z: 8}
	m = New(flight.Vec3{Y: 5000}, flight.Vec3{X: 0.9 * sound}, nil, windy, 0)
	m.Advance(1.0/60, nil, nil)
	start := m.Estimate
	var carried flight.Vec3
	for m.Time < 20 {
		carried = carried.Add(m.Wind().Scale(1.0 / 60))
		m.Advance(1.0/60, nil, nil)
	}
	across := func(v flight.Vec3) flight.Vec3 { return v.Subtract(m.line.Scale(v.Dot(m.line))) }
	drifted, want := across(m.Estimate.Subtract(start)), across(carried)
	if want.Length() < 100 || drifted.Subtract(want).Length() > 0.1*want.Length() {
		t.Errorf("the search line drifted %.0f m across in 20 s where the wind carried the air %.0f m", drifted.Length(), want.Length())
	}

	// Carried into another frame, its line turns with it.
	m = New(flight.Vec3{Y: 5000}, flight.Vec3{X: 0.9 * sound}, nil, flight.Environment{Frame: scene, Chart: scene}, 0)
	m.Advance(1.0/60, nil, nil)
	m.Carry(flight.Rigid{Turn: flight.Quat{W: math.Sqrt(0.5), Y: math.Sqrt(0.5)}}, m.Environment.Frame)
	along := m.Velocity.Normalize()
	for m.Time < 6 {
		m.Advance(1.0/60, nil, nil)
	}
	if heading := m.Velocity.Normalize(); heading.Dot(along) < 0.98 {
		t.Errorf("a maddog carried a quarter turn flew back toward its old line: heading %+v, carried along %+v", heading, along)
	}
}

// TestBoresight (#307): a VISUAL shot launched with nothing in the shooter's
// circle hunts the 7.5° circle about its own flight path for as long as it
// flies. It takes a jet that comes into that circle, and no jet outside it,
// however long he sits in its wider cone; once it has taken him it tracks him
// across its whole gimbal. Neither its seeker nor its fuse acts on a jet it
// has not seen, nor chaff beside one, nor a datalink.
func TestBoresight(t *testing.T) {
	_, sound := atmosphere(5000)
	hunter := func(boresight bool) *Model {
		m := New(flight.Vec3{Y: 5000}, flight.Vec3{X: 0.9 * sound}, nil, flight.Environment{Frame: scene, Chart: scene}, 0)
		m.Boresight = boresight
		return m
	}
	// bearing is the unit vector the given number of degrees to the right of
	// the round's flight path, level.
	bearing := func(m *Model, degrees float64) flight.Vec3 {
		air := m.Velocity.Subtract(m.Wind()).Normalize()
		side := flight.Vec3{X: -air.Z, Z: air.X}.Normalize()
		angle := degrees * math.Pi / 180
		return air.Scale(math.Cos(angle)).Add(side.Scale(math.Sin(angle)))
	}
	// held is a jet at that bearing and range from the round, flying at it.
	held := func(m *Model, degrees float64, reach float64) Target {
		line := bearing(m, degrees)
		return Target{Position: m.Position.Add(line.Scale(reach)), Velocity: line.Scale(-200)}
	}

	m := hunter(true)
	below := math.Tan(5 * math.Pi / 180)
	for _, c := range []struct {
		name  string
		truth Target
		sees  bool
	}{
		{"a jet 5° off its nose", held(m, 5, 12000), true},
		{"a jet 20° off its nose", held(m, 20, 12000), false},
		{"a jet in its circle beyond its reach", held(m, 0, Activation+500), false},
		{"a jet in its circle beaming against the sea", Target{Position: flight.Vec3{X: 9000, Y: 5000 - 9000*below}, Velocity: flight.Vec3{Z: 250}}, false},
	} {
		if got := m.Sees(c.truth); got != c.sees {
			t.Errorf("a round hunting its boresight sees %s: %v, want %v", c.name, got, c.sees)
		}
	}
	spent := hunter(true)
	spent.Life = 0
	if spent.Sees(held(spent, 0, 12000)) {
		t.Error("a round whose battery is spent sees a jet dead ahead")
	}
	midcourse := New(flight.Vec3{Y: 5000}, flight.Vec3{X: 0.9 * sound}, &Target{Position: flight.Vec3{X: 60000, Y: 5000}}, flight.Environment{Frame: scene, Chart: scene}, 0)
	if midcourse.Sees(held(midcourse, 0, 12000)) {
		t.Error("a round in midcourse, its seeker not yet on, sees a jet dead ahead")
	}
	clouded := hunter(true)
	clouded.Advance(1.0/60, nil, nil)
	if beam := (Target{Position: flight.Vec3{X: 12000, Y: 5000, Z: 1000}, Velocity: flight.Vec3{X: -1000, Z: 12000}.Normalize().Scale(250)}); !clouded.Distract(beam.Position, beam) {
		t.Fatal("a hunting round refused a bloom beside a beaming jet in its circle")
	}
	if clouded.Sees(held(clouded, 0, 12000)) {
		t.Error("a round flying on a chaff cloud sees a jet dead ahead")
	}
	// A bloom beside a jet beaming 18° off its nose, outside the circle: the
	// seeker never looks there, so it hunts on, and the jet is never handed it
	// when the cloud's hold would have ended.
	aside := hunter(true)
	aside.Advance(1.0/60, nil, nil)
	if beam := (Target{Position: flight.Vec3{X: 12000, Y: 5000, Z: 4000}, Velocity: flight.Vec3{X: -79, Z: 237}}); aside.Distract(beam.Position, beam) || !aside.Searching() {
		t.Error("a round hunting its boresight took a bloom beside a jet 18° off its nose, outside its circle")
	}
	// A datalink while it hunts: it was fired after no track, so nothing
	// speaks to it, and a jet 40° off its nose is not handed it that way.
	linked := hunter(true)
	for linked.Time < 1 {
		feed := held(linked, 40, 12000)
		linked.Advance(1.0/60, &feed, nil)
	}
	if !linked.Searching() {
		t.Error("a datalink ended the hunt of a round hunting its boresight")
	}
	if heading := linked.Velocity.Normalize(); heading.X < 0.999 {
		t.Errorf("a round hunting its boresight turned toward a jet a datalink named: heading %+v", heading)
	}
	if !hunter(false).Sees(held(m, 20, 12000)) {
		t.Error("a VISUAL round after a jet in the circle does not see one 20° off its nose, inside its 60° cone")
	}

	// A jet sitting 20° off its nose for ten seconds, inside its cone and
	// reach and out of the notch: never taken, and the round holds its line.
	m = hunter(true)
	for m.Time < 10 {
		truth := held(m, 20, 12000)
		m.Advance(1.0/60, nil, &truth)
	}
	if !m.Searching() || m.Phase != Active {
		t.Errorf("a round hunting its boresight took a jet 20° off its nose: searching %v, phase %d", m.Searching(), m.Phase)
	}
	if heading := m.Velocity.Normalize(); heading.X < 0.999 {
		t.Errorf("a round hunting its boresight turned toward a jet it never saw: heading %+v", heading)
	}
	control := hunter(false)
	truth := held(control, 20, 12000)
	control.Advance(1.0/60, nil, &truth)
	if control.Searching() {
		t.Error("a VISUAL round after a jet in the circle did not take one 20° off its nose")
	}

	// A jet swinging in from 20° off its nose at 2° a second: taken once he
	// is inside its circle, and not a tick before.
	m = hunter(true)
	took := -1.0
	for m.Time < 12 && took < 0 {
		degrees := 20 - 2*m.Time
		truth := held(m, degrees, 12000)
		m.Advance(1.0/60, nil, &truth)
		if !m.Searching() {
			took = degrees
		}
	}
	if circle := math.Acos(Field) * 180 / math.Pi; took < 0 || took > circle || took <= circle-2.0/60 {
		t.Errorf("a round hunting its boresight took a jet swinging into its circle at %.3f° off its nose, want the tick he crossed %.3f°", took, circle)
	}

	// Taken, it tracks him across its whole gimbal: a jet now 20° off its
	// nose is its estimate.
	truth = held(m, 20, 12000)
	m.Advance(1.0/60, nil, &truth)
	if miss := m.Estimate.Subtract(truth.Position.Add(truth.Velocity.Scale(1.0 / 60))).Length(); miss > 1 {
		t.Errorf("a round that took its jet lost him 20° off its nose: estimate %.0f m from him", miss)
	}

	// A jet on a collision course 20° off its nose, closing at 700 m/s with
	// the fuse armed: neither its seeker nor its fuse acts on him.
	m = hunter(true)
	for m.Time < 2 {
		m.Advance(1.0/60, nil, nil)
	}
	fused := false
	for reach := 2000.0; reach > -50 && !fused; reach -= 700.0 / 60 {
		line := bearing(m, 20)
		truth := Target{Position: m.Position.Add(line.Scale(reach)), Velocity: m.Velocity.Subtract(line.Scale(700))}
		_, fused, _ = m.Advance(1.0/60, nil, &truth)
	}
	if fused || m.Least != 0 || !m.Searching() {
		t.Errorf("a round hunting its boresight acted on a jet on a collision course 20° off its nose: fused %v, closest %.1f m, searching %v", fused, m.Least, m.Searching())
	}

	// Its own step searches the circle alone too, for a caller that steps it.
	m = hunter(true)
	truth = held(m, 20, 12000)
	m.Step(dt, nil, &truth)
	if !m.Searching() {
		t.Error("a round hunting its boresight took a jet 20° off its nose in a step of its own")
	}
}

// TestSpentRoundCoasts (#302): when the battery runs out the round is not
// gone. Its seeker, fins and fuse die and it coasts on, Loose, falling under
// gravity until its caller finds it in the sea. Step still answers false once
// the battery is gone: the launch zone's trial rounds end there.
func TestSpentRoundCoasts(t *testing.T) {
	_, sound := atmosphere(5000)
	m := New(flight.Vec3{Y: 5000}, flight.Vec3{X: 0.9 * sound}, &Target{Position: flight.Vec3{X: 400000, Y: 5000}}, flight.Environment{Frame: scene, Chart: scene}, 0)
	m.Life = 0.5
	// A jet on its path a second and a half out: a live round would fuse on him.
	ahead := m.Position.Add(m.Velocity.Scale(1.5))
	target := Target{Position: ahead}
	start := m.Position.Y
	for m.Time < 10 {
		alive, fired, _ := m.Advance(1.0/60, &target, &target)
		if !alive {
			t.Fatalf("the spent round died in the air at %.1f s", m.Time)
		}
		if fired {
			t.Fatalf("the spent round fused at %.1f s", m.Time)
		}
	}
	if m.Phase != Loose {
		t.Errorf("the spent round is in phase %d, want Loose", m.Phase)
	}
	if fell := start - m.Position.Y; fell < 100 {
		t.Errorf("the spent round fell %.0f m in nine and a half seconds of coasting", fell)
	}
	if m.Life > -9 {
		t.Errorf("the spent round's life reads %.1f s, want it counting on below zero", m.Life)
	}
	if m.Step(dt, nil, nil) {
		t.Error("Step answers true for a spent round")
	}
}
