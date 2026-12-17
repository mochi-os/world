// Mochi world: Catapult flyaway
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package flight

import (
	"math"
	"testing"
)

// flyaway is one hands-off catapult shot: the settle below the release
// height, the pitch at release, the peak alpha after it, the alpha each
// second after release, whether the takeoff trim latch was still set once
// airborne, and whether the flyaway capture outlived the approach law. With
// the clean-up flown, from it to the end: how long the takeoff law outlived it
// (NaN if it never yielded), the climb's steepest and flattest pitch and its
// slowest airspeed, beside the airspeed at release.
type flyaway struct {
	settle, pitch, peak                           float64
	alphas                                        []float64
	latched, lingered, held                       bool
	handed, steepest, flattest, slowest, endspeed float64
}

// shoot flies the game's deck start: the Fox 3 fit with its centreline tank,
// HALF flap, military power short of the burner and the ship's 25 kt down the
// deck. stroke is the catapult's run; the harbor deck edge is 117 m ahead of
// the shuttle. With clean set the pilot raises the gear and selects AUTO six
// seconds after a positive rate, and the flight runs on for 40 s.
func shoot(t *testing.T, fuel float64, stroke float64, clean bool) flyaway {
	t.Helper()
	world := harbor()
	world.Carrier.Catapults[0].Stroke = stroke
	m := New(Fighter, Environment{Frame: scene, Chart: scene, Wind: Vec3{X: -12.9}}, world)
	park(m, 42.7, -0.6)
	m.Stores(fitted(t, m, "rail2", "120c2", "pylon3", "120c3", "ejector4", "120c4", "centreline5", "tank5", "ejector6", "120c6", "pylon7", "120c7", "rail8", "120c8"))
	m.State.Fuel = fuel
	for i := 0; i < 240*2; i++ {
		m.Step(Inputs{Gear: true, Flap: 1})
	}
	if m.State.Gear.Catapult != 0 {
		t.Fatalf("did not attach: %d", m.State.Gear.Catapult)
	}
	for i := 0; i < 240*4; i++ {
		m.Step(Inputs{Gear: true, Flap: 1, Throttle: 0.93})
	}
	duration := 12
	if clean {
		duration = 40
	}
	result := flyaway{handed: math.NaN(), steepest: math.Inf(-1), flattest: math.Inf(1), slowest: math.Inf(1)}
	release, lowest := math.NaN(), math.Inf(1)
	released, positive, cleaned := -1, -1, -1
	gear, flap := true, 1.0
	airborne := false // off the deck since the previous step, so the FCS has run once without weight on wheels
	for i := 0; i < 240*duration; i++ {
		m.Step(Inputs{Gear: gear, Flap: flap, Throttle: 0.93, Launch: i < 240})
		if math.IsNaN(release) {
			if i > 0 && m.State.Gear.Catapult < 0 && m.State.Gear.Stroke < 0 {
				release, released = m.State.Position.Y, i
				forward := m.State.Attitude.Rotate(Vec3{X: 1})
				result.pitch = math.Asin(clamp(forward.Y, -1, 1))
				result.endspeed = m.State.Velocity.Subtract(m.gust).Length()
			}
			continue
		}
		body := m.State.Attitude.Unrotate(m.State.Velocity.Subtract(m.gust))
		lowest = math.Min(lowest, m.State.Position.Y)
		result.peak = math.Max(result.peak, alpha(body))
		if (i-released)%240 == 0 {
			result.alphas = append(result.alphas, alpha(body))
		}
		if airborne && m.launch {
			result.latched = true
		}
		airborne = !m.State.Gear.Wow
		if positive < 0 && airborne && m.State.Velocity.Y > 0.5 {
			positive = i
		}
		if cleaned >= 0 {
			forward := m.State.Attitude.Rotate(Vec3{X: 1})
			pitch := math.Asin(clamp(forward.Y, -1, 1))
			result.steepest = math.Max(result.steepest, pitch)
			result.flattest = math.Min(result.flattest, pitch)
			result.slowest = math.Min(result.slowest, m.State.Velocity.Subtract(m.gust).Length())
			if math.IsNaN(result.handed) && !m.pa {
				result.handed = float64(i-cleaned) / 240
			}
		}
		if clean && cleaned < 0 && positive >= 0 && i-positive >= 240*6 {
			gear, flap, cleaned = false, 0, i
			result.held = m.pa // the takeoff law still in force as the pilot cleans up, so handed times its handover
		}
		if !m.pa && m.flyaway {
			result.lingered = true
		}
	}
	if math.IsNaN(release) {
		t.Fatal("the catapult never released")
	}
	result.settle = release - lowest
	return result
}

// TestCatapultSettle: NATOPS 8.2.5 - at 44,000 lb and below "little to no
// sink should be observed" off the bow (4 to 6 ft at normal endspeed for the
// heavier boards), and the flyaway rotates to as high as 13 degrees alpha
// before settling on the reference. The Fox 3 fit weighs 32,700 lb with the
// saved 2,100 lb of fuel and 41,400 lb full. Both deck geometries are flown:
// the game's, where the jet rolls 33 m of deck after the stroke, and a stroke
// that ends at the bow.
func TestCatapultSettle(t *testing.T) {
	for _, stroke := range []float64{85, 112} {
		for _, fuel := range []float64{952, 4900} {
			shot := shoot(t, fuel, stroke, false)
			t.Logf("stroke %.0f m, fuel %.0f kg: settle %.1f ft, release pitch %.1f°, peak alpha %.1f°",
				stroke, fuel, shot.settle*3.28084, shot.pitch*180/math.Pi, shot.peak*180/math.Pi)
			if shot.settle > 6/3.28084 {
				t.Errorf("stroke %.0f m, fuel %.0f kg: settled %.1f ft off the bow", stroke, fuel, shot.settle*3.28084)
			}
			// The launch bar holds the deck attitude down the stroke: trim
			// that bit before the release rotated the jet on the shuttle.
			if shot.pitch > 2*math.Pi/180 {
				t.Errorf("stroke %.0f m, fuel %.0f kg: %.1f° nose up at release", stroke, fuel, shot.pitch*180/math.Pi)
			}
			// The rotation reaches the reference region, and does not overshoot
			// into the alpha NATOPS warns costs lateral control.
			if shot.peak < 10*math.Pi/180 || shot.peak > 15*math.Pi/180 {
				t.Errorf("stroke %.0f m, fuel %.0f kg: peak alpha %.1f°", stroke, fuel, shot.peak*180/math.Pi)
			}
			// The trim is the ground law's: once airborne the flyaway law owns
			// the integrator, and a latch left set would trim the next rollout.
			if shot.latched {
				t.Errorf("stroke %.0f m, fuel %.0f kg: takeoff trim still latched airborne", stroke, fuel)
			}
		}
	}
}

// TestFlyawayCapture: NATOPS 8.2.8 - "the longitudinal flight control system
// is designed to rotate the aircraft to a reference or capture AOA following
// catapult launch", the trim setting mapping linearly to it; below 48,000 lb
// a hands-off rotation peaks near 12° and settles toward 10-11°. The 16° trim
// is not an attitude: captured as one, the light jet's alpha bled to 7° by
// six seconds as it accelerated. The capture ends with the approach law at the
// clean-up, and the climb survives the change to the up-and-away law.
//
// The clean-up selects AUTO, the auto flap up mode (NATOPS 2.8.2.2.1), so the
// up-and-away law takes the jet at once and its stick-free hold keeps the
// attitude it took over: a climb, flown at a speed it can hold. Left in the
// capture until 180 KCAS, a speed its climb never let it reach, the light
// jet's 10 degrees of alpha flew it up to 53 degrees of pitch and down to
// 29 m/s by 30 s, and the phugoid after it passed a 6 degree trough at 40 s,
// where one sample of the pitch had read a climb.
func TestFlyawayCapture(t *testing.T) {
	for _, fuel := range []float64{952, 4900} {
		shot := shoot(t, fuel, 85, true)
		for second := 3; second <= 6; second++ {
			a := shot.alphas[second] * 180 / math.Pi
			t.Logf("fuel %.0f kg: alpha %.1f° at t+%d s", fuel, a, second)
			if a < 8.5 || a > 11.5 {
				t.Errorf("fuel %.0f kg: alpha %.1f° at t+%d s, want the ~10° reference", fuel, a, second)
			}
		}
		if shot.lingered {
			t.Errorf("fuel %.0f kg: the flyaway capture outlived the approach law", fuel)
		}
		t.Logf("fuel %.0f kg: up-and-away %.2f s after the clean-up, pitch %.1f° to %.1f°, airspeed down to %.1f m/s from %.1f at release",
			fuel, shot.handed, shot.flattest*180/math.Pi, shot.steepest*180/math.Pi, shot.slowest, shot.endspeed)
		if !shot.held {
			t.Errorf("fuel %.0f kg: the takeoff law had already gone before the clean-up", fuel)
		}
		if math.IsNaN(shot.handed) || shot.handed > 0.5 {
			t.Errorf("fuel %.0f kg: the takeoff law outlived the clean-up's AUTO (%.2f s)", fuel, shot.handed)
		}
		if spread := shot.steepest - shot.flattest; spread > 8*math.Pi/180 {
			t.Errorf("fuel %.0f kg: the climb's pitch wandered %.1f° after the clean-up", fuel, spread*180/math.Pi)
		}
		if shot.flattest < 15*math.Pi/180 {
			t.Errorf("fuel %.0f kg: climb collapsed after the law switch: pitch down to %.1f°", fuel, shot.flattest*180/math.Pi)
		}
		if shot.slowest < 0.8*shot.endspeed {
			t.Errorf("fuel %.0f kg: the climb bled to %.1f m/s from %.1f at release", fuel, shot.slowest, shot.endspeed)
		}
	}
}
