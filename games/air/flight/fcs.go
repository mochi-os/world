// Mochi world: Flight control system
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

// An augmenter and limiter on an airframe that flies honestly bare-handed: C*
// pitch with auto-trim, roll-rate command, yaw damping, scheduled slats, a
// powered-approach mode, and the carefree limiter. Model.Direct bypasses all.

package flight

import (
	"math"
)

// automatic is the AUTO flaps' command at a flight condition: the schedule
// against alpha and Mach, under the ceiling impact pressure sets (subsonic
// isentropic; the flaps are up above Mach 1 anyway). The flaps' actuator
// paces them (Rate.Trailing), as it paces every selection.
func (c *Control) automatic(a float64, local Air, speed float64) float64 {
	mach := speed / math.Max(local.Sound, 1)
	impact := local.Pressure * (math.Pow(1+0.2*mach*mach, 3.5) - 1)
	return math.Min(c.Flaps.Automatic(a, mach), c.Flaps.Ceiling.At(impact))
}

// authority is the production roll law's schedules on its rolling surfaces,
// each a share of the surface's full authority (NASA TM-107601, Buttrill
// 1992, figure 9.4, after MDC A4107's lateral functions), with impact and
// static pressure in psf and their ratio, Ri, standing in for Mach, and the
// limit on the ailerons' and differential stabilators' commands.
//   - Function 36 fades the ailerons out across 200 psf of impact pressure up
//     to 955 + 540 Ri psf, about 570 KCAS at sea level: "the ailerons do not
//     deflect above 600 knots" (NATOPS 2.8.2), where the wing's twist would
//     reverse them. Its other branch trims them through the transonic range
//     low and mid down, held from Ri 0.8 (Mach 0.96).
//   - Function 35 cuts the ailerons to 0.35 past 24 deg alpha and below -7.7,
//     where they raise adverse sideslip.
//   - Function 6 cuts the differential stabilator and function 31 the
//     differential flaps back at high Mach low down, where NATOPS has their
//     travel "reduced at high speed to prevent exceeding structural limits".
//   - Function 41 limits the ailerons' and differential stabilators' commands
//     from 8 deg alpha down to 0.1 of their travel at 16.7-19 deg, or 0.25 at
//     22 deg below Ri 0.27 (Mach 0.6), for roll coordination.
//
// The law's own command gains (functions 7 and 13) are the rate loop's, and
// function 34, the differential flaps' alpha schedule, is the airframe's
// Flaps.Differential.Gain.
func authority(local Air, speed float64, a float64) (aileron, stabilator, flap, limit float64) {
	const psf = 47.880259
	deg := a * 180 / math.Pi
	mach := speed / math.Max(local.Sound, 1)
	static := local.Pressure / psf
	impact := static * (math.Pow(1+0.2*mach*mach, 3.5) - 1)
	ratio := impact / math.Max(static, 1)
	dynamic := clamp((955+540*clamp(ratio, 0.7, 1.9)-impact)/200, 0, 1)
	transonic := math.Min(1+(math.Min(ratio, 0.8)-0.788+1.69e-4*static)*7.46e-3*(440-clamp(static, 440, 640)), 1)
	aileron = math.Min(dynamic, transonic) * Curve{{-7.7, 0.35}, {0, 1}, {14, 1}, {24, 0.35}}.At(deg)
	stabilator = (0.511 - clamp(0.22*math.Min(ratio, 1.12)+1.04e-4*static, 0.311, 0.431)) / 0.2
	// between plotted curves, read linearly in the second variable
	between := func(x float64, curves []float64, at func(i int) float64) float64 {
		if x <= curves[0] {
			return at(0)
		}
		for i := 1; i < len(curves); i++ {
			if x < curves[i] {
				low, high := at(i-1), at(i)
				return low + (high-low)*(x-curves[i-1])/(curves[i]-curves[i-1])
			}
		}
		return at(len(curves) - 1)
	}
	// function 31's curves, one per static pressure, the gain over its 0.16
	// at low Mach
	flaps := []Curve{
		{{1.058, 0.16}, {1.379, 0.1249}},
		{{0.717, 0.16}, {1.379, 0.0870}},
		{{0.674, 0.16}, {0.717, 0.1296}, {1.379, 0.0555}},
		{{0.518, 0.16}, {0.717, 0.0864}, {1.379, 0.0123}},
	}
	flap = between(static, []float64{392, 973, 1455, 2116}, func(i int) float64 { return flaps[i].At(ratio) }) / 0.16
	// function 41's curves, one per Ri
	limits := []Curve{
		{{8, 1}, {22, 0.25}},
		{{8, 1}, {19, 0.1}},
		{{8, 1}, {16.7, 0.1}},
	}
	limit = between(ratio, []float64{0.27, 0.39, 0.48}, func(i int) float64 { return limits[i].At(deg) })
	return aileron, stabilator, flap, limit
}

// shares is the rolling surfaces' shares of the roll command under the law
// flying now: authority's schedules are the AUTO law's. The takeoff and
// landing modes', which the report doesn't give, run at speeds where its air
// data shares are whole; spin recovery has full authority (NATOPS 2.8.2.6);
// direct and the mechanical linkage have no computer.
func (m *Model) shares(local Air, speed float64, a float64, mechanical bool) (aileron, stabilator, flap, limit float64) {
	if m.Direct || m.pa || m.State.Fcs.Recovery || mechanical {
		return 1, 1, 1, 1
	}
	return authority(local, speed, a)
}

// envelope is the up-and-away pitch law's command range THIS tick: `level`, the
// load a centred stick asks for, and `ceiling`, the load full aft stick asks
// for. A stick fraction s >= 0 demands level + s*(ceiling-level).
//
// Neither end is the round number it looks like. The ceiling schedules DOWN
// with gross weight (NATOPS: the 7.5 g placard is written at Limit.Reference,
// 14,700 kg, and a combat-loaded jet flies near 16,000) and again while
// rolling (#46, NATOPS 11.1.7/2.8.2.3: 80% of NzREF from a quarter of lateral
// stick to full - a rolling pull is limited BELOW a straight one); the paddle
// defeats the limiter, rolling reduction included, but rides the same weight
// schedule. And `level` is not cos γ once the wing is working: above 0.15 rad
// of alpha it is BACKED OFF, so that a centred stick lets the nose fall rather
// than mush when too slow.
//
// One function, because whatever turns a wanted load into a stick has to
// invert exactly this: the bot's compose() reads its range through Envelope.
// Inverting a simpler law - level as cos γ, ceiling as the bare placard -
// makes every partial g command arrive short: on the expert below corner
// speed a 2.62 g command became a 2.11 g turn (TestDeliveryProbe).
func (m *Model) envelope(a, speed, roll float64, override, reverted bool) (level, ceiling float64) {
	schedule := 1.0
	if m.Airframe.Limit.Reference > 0 && !reverted { // without mission computer 1 the limiter knows no weight: the placard, whatever the jet weighs (NATOPS 25.1)
		schedule = math.Min(1, m.Airframe.Limit.Reference/m.mass)
	}
	ceiling = m.Airframe.Limit.Positive * schedule
	ceiling *= 1 - 0.2*clamp((math.Abs(roll)-0.25)/0.75, 0, 1)
	if override {
		ceiling = m.Airframe.Limit.Override * schedule
	}
	// Neutral-stick feedforward: the load that holds the current flight path
	// (cos γ), less the alpha backstop.
	gamma := math.Asin(clamp(m.State.Velocity.Dot(m.Up())/math.Max(speed, 1), -1, 1))
	level = math.Cos(gamma)
	level -= clamp((a-0.15)*5, 0, 0.8)
	return level, ceiling
}

// Envelope is envelope() for a caller outside the law: it measures alpha and
// airspeed the way fcs() does, against the same gust.
func (m *Model) Envelope(roll float64, override bool) (level, ceiling float64) {
	v := m.State.Attitude.Unrotate(m.State.Velocity.Subtract(m.gust))
	return m.envelope(alpha(v), v.Length(), roll, override, false)
}

func (m *Model) fcs(in Inputs, local Air) {
	c := &m.Airframe.Control
	f := &m.State.Fcs
	v := m.State.Attitude.Unrotate(m.State.Velocity.Subtract(m.gust))
	speed := v.Length()
	pressure := 0.5 * local.Density * speed * speed
	a := alpha(v)
	b := beta(v)
	p, q, r := rates(m.State.Omega)

	// The configuration gates below are CALIBRATED airspeed, not TAS: the real
	// gear/flap regime is CAS and a TAS gate would move with altitude. EAS stands
	// in - the compressibility gap is negligible below M0.5.
	calibrated := math.Sqrt(2 * pressure / 1.225)

	stick := clamp(in.Pitch, -1, 1)
	lateral := clamp(in.Roll, -1, 1)
	pedal := clamp(in.Yaw, -1, 1)

	// flapTarget is the roll command, rad: the ailerons take it whole and, in
	// AUTO at low alpha, the flaps a share of it (spread). trailing and droop
	// are the flaps' and the ailerons' collective schedule.
	var stabTarget, flapTarget, rudderTarget, trailing, droop, spread, toe, slatFloor float64
	brakeTarget := clamp(in.Speedbrake, 0, 1)
	m.spin = 0
	if !m.Direct {
		m.spin = m.recovery(calibrated, r, pedal, lateral, in.Spin)
	}

	// Law selection follows the FLAP SWITCH, as the real jet's does (#86):
	// HALF or FULL selects the powered-approach gains, AUTO keeps up-and-away
	// whatever the gear handle says — the real FCS has no speed threshold that
	// flips a law under the pilot's hand. The old gear-and-CAS trigger put a
	// hysteresis band at 243-250 KCAS, exactly where a dirty arrival flies,
	// and laundered the trim on every crossing. The deck's HALF latch counts
	// as a selection for a switch left at AUTO: the jet is handed over
	// configured for the takeoff leg, and the clean-up passing 180 KCAS clean
	// returns it to AUTO. A switch at HALF or FULL airborne keys the law itself,
	// so the latch stands down and moving the switch to AUTO is the clean-up:
	// NATOPS 2.8.2.2.1 puts the controls in auto flap up mode at AUTO, and held
	// past it the catapult capture flew a light jet's climb up to 53 degrees
	// and down to 29 m/s, the 180 KCAS it waited for never coming. Launder the
	// integral across ANY law change - it means a pitch-RATE bias up-and-away
	// and a direct stabilator add in PA.
	if m.State.Gear.Wow && m.State.Velocity.Length() < 40 {
		m.halfleg = true // HALF flap set on deck, held through the clean-up climb
	}
	if !in.Gear && calibrated > 92.6 && in.Flap < 1 {
		m.halfleg = false // the clean-up ended the takeoff leg
	}
	if !m.State.Gear.Wow && in.Flap >= 1 {
		m.halfleg = false // the switch, at HALF or FULL airborne, keys the law from here
	}
	// The catapult takeoff trim (NATOPS 8.2.5): the stabilator is set before the
	// shot for the flyaway, and at the end of the stroke its moment is what
	// rotates the jet off the bow. The launch bar holds the deck attitude down
	// the stroke, so the trim bites once the bar leaves the shuttle, and the
	// flyaway law inherits it when the wheels leave the deck. Untrimmed, the
	// ground law's zero surface left the deck at under 1 degree of alpha and the
	// jet sank 14 ft light and 40 ft at full fuel, where NATOPS has little to
	// no sink below 44,000 lb. Airborne, the trim is a reference alpha
	// (NATOPS 8.2.8): the FCS rotates the jet to it and holds it hands off
	// until the configuration changes.
	if m.State.Gear.Catapult >= 0 && m.State.Gear.Stroke >= 0 {
		m.launch = true
	} else if !m.State.Gear.Wow {
		m.flyaway = m.flyaway || m.launch
		m.launch = false
	} else if !m.launch {
		m.flyaway = false
	}
	// Weight on wheels selects the ground gains whatever the switch says —
	// the real FCS changes gains on the WoW switch, and the alpha-follow that
	// keeps the stabilator sane on deck lives in the PA branch. Held for half
	// a second past the last contact: a strut bounce on the rollout otherwise
	// flickers the law and the flicker showed up as a lateral pull (#86).
	if m.State.Gear.Wow {
		m.rolling = 3 // long enough to bridge a floated rollout: a light jet with full droop lifts off at rollout speed, and the UA attitude-hold flew it away where the ground mode's idle derotation resettles it
	} else {
		m.rolling = math.Max(0, m.rolling-m.Stride())
	}
	// NATOPS 11.1.1: above approximately 240 KCAS the flight controls switch
	// to the AUTO mode regardless of the FLAP switch position. The band either
	// side of it keeps a speed held on the line from flipping the law.
	if calibrated > 126 {
		m.fast = true
	} else if calibrated < 121 {
		m.fast = false
	}
	pa := ((in.Flap >= 1 || m.halfleg) && !m.fast) || m.rolling > 0
	if !m.lawInit {
		m.pa = pa // initialisation is NOT a law change: leaving m.pa at its zero value made the first step of every fresh model read as a flip and launder the trim for its first two seconds (TestTrap's scripted pass missed the wires)
		m.lawInit = true
	}
	if pa != m.pa {
		m.launder = 2 // a deliberate configuration change still re-learns its trim behind the demand faders
	}
	m.pa = pa
	if !pa {
		m.flyaway = false
	}
	if extension := m.State.Gear.Extension; extension > 0.02 && extension < 0.98 {
		m.launder = math.Max(m.launder, m.Stride()) // gear in transit keeps the laundering alive step by step — expiring WITH the transit, exactly like the old transit-gated decay, and without stacking a second rate on top of a law-flip launder
	}
	if m.launder > 0 {
		m.launder -= m.Stride()
		f.Integral *= 1 - 1.2*m.Stride() // gentle: fully laundered over a couple of seconds (the units change between laws), but slow enough that the attitude hold keeps most of its trim — 3/s sagged the nose ~2 deg at gear-up
	}

	// The trim hat's roll half: a standing differential-flaperon bias walked
	// at a fixed rate while held, for asymmetry the roll law would otherwise
	// fight forever. The reset is the whole hat: both datums to zero and the
	// attitude hold re-datumed to here (idempotent, so a held key is safe).
	if in.Lean != 0 {
		f.Bank = clamp(f.Bank+clamp(in.Lean, -1, 1)*0.02*m.Stride(), -0.06, 0.06)
	}
	if in.Reset {
		f.Datum, f.Bank = 0, 0
		forward := m.State.Attitude.Rotate(Vec3{X: 1})
		f.Reference = math.Asin(clamp(forward.Y, -1, 1))
	}
	if in.Onspeed {
		f.Datum = 0 // the pitch half alone: on-speed again, a roll trim held against an asymmetric load kept
	}

	if m.Direct {
		// Geared surfaces, no augmentation — the bare-airframe validation path.
		stabTarget = -stick * c.Gearing.Pitch
		flapTarget = lateral * c.Gearing.Roll
		rudderTarget = -pedal * c.Gearing.Yaw
		f.Integral = 0
	} else if m.pa {
		// Powered approach: the stick commands alpha about on-speed, capped at the
		// alpha LEVEL FLIGHT needs in the CURRENT configuration (droop lift
		// included), converging on on-speed exactly at on-speed. The stick is
		// squared, sign-preserved: linear is unflyable on a keyboard.
		// Linear, as the real PA stick is (#86): the squared shaping made 35%
		// stick command ~1 degree of alpha and deadened every fine correction
		// on approach. The keyboard's soft onset lives in the client's input
		// ramp, where it belongs, not in the law every device flies.
		fine := stick
		// The pitch trim switch, PA sense: it biases the ALPHA datum (the real
		// law trims an on-speed AoA reference), so "trim to on-speed, fly the
		// ball with power" is a real technique here rather than an automatic.
		if in.Trim != 0 {
			f.Datum = clamp(f.Datum+clamp(in.Trim, -1, 1)*0.012*m.Stride(), -4*math.Pi/180, 4*math.Pi/180)
		}
		var setting Setting
		if in.Flap >= 2 {
			// FULL selected: the heavy shot's and the short field's setting —
			// honoured even on deck.
			setting = c.Flaps.Full
		} else if m.halfleg || in.Flap >= 1 {
			// Takeoff flap: HALF from the deck through the clean-up climb, or when
			// selected.
			setting = c.Flaps.Half
		}
		// AUTO with weight on the wheels, the one way the ground selects this
		// law at AUTO, sets the flaps and the droop to 0 (NATOPS 2.8.4.1)
		var wash float64
		wash, slatFloor = m.Approaching(pressure)
		trailing, droop = setting.Trailing*wash, setting.Aileron*wash
		// the flaps actually out there
		out := (f.Trailing.Left + f.Trailing.Right) / 2
		need := m.mass * gravity / math.Max(pressure*m.Airframe.Reference.Area, 1)
		// The level-flight alpha from the airframe's own statics rather than a
		// straight-line fit (#86): the 4.5/rad fit disagreed with the real
		// aerodynamics by over a degree across the envelope, and hands-off the
		// "trimmed" jet ballooned +1,500 fpm at pattern speeds. A secant walks
		// CL(alpha) onto the demand four times a second, on a scratch model
		// because Evaluate composes its own state and must never run on the
		// flying one, with the flaps, ailerons and leading edges where they
		// stand: a price linear in the flaps' angle under-priced the partial
		// flaps of the washout by a fifth of the wing's lift, and the jet
		// climbed, slowed and ran them further out until the stabilators
		// stopped against the climb.
		if m.static == nil {
			m.static = New(m.Airframe, m.Environment, m.World)
			m.fitAlpha = clamp(need/4.5, 0, c.Onspeed)
			m.fitClock = 0
		}
		m.fitClock -= m.Stride()
		if m.fitClock <= 0 && speed >= 1 {
			// Below the same 1 m/s floor the aero pass sits out there is nothing
			// to fit: at rest in calm air the relative airspeed is exactly zero,
			// and the static evaluation divided the summed force by a zero
			// dynamic pressure, so the fit read 0/0 and the clamp carried the
			// NaN into the alpha datum and the stabilators for the model's life.
			m.fitClock = 0.25
			m.static.State.Fuel = m.State.Fuel
			cl, _ := m.static.configured(speed, m.fitAlpha, m.State.Position.Y, FcsState{Trailing: Pair{trailing, trailing}, Aileron: Pair{droop, droop}, Slat: f.Slat})
			m.fitAlpha = clamp(m.fitAlpha+(need-cl)/4.5, -0.05, 0.45)
		}
		// below zero where the flaps out there lift more than level flight needs
		grade := clamp(m.fitAlpha, -0.05, c.Onspeed)
		// The cap serves the ARRIVE-DIRTY regime, not the ball: near on-speed `need`
		// moves as 1/v² and a hard min() walks the datum with every power correction.
		// Blended ~160-190 kt: AoA-referenced inside, level-flight auto-trim beyond.
		anchor := c.Flaps.Lift + 4.5*c.Onspeed // the trimmed on-speed CL, from the same fit
		blend := clamp((0.80*anchor-need)/(0.18*anchor), 0, 1)
		level := c.Onspeed - blend*math.Max(c.Onspeed-grade, 0)
		if m.flyaway {
			level = c.Capture
		}
		// Full authority, as the real PA law gives (#86): the alpha/g limiter
		// is an up-and-away feature, and NATOPS's gear/flaps +2.0/0 g is a
		// placard the pilot observes, not a wire — the old fixed 9-degree span
		// priced the placard into the stick and pinned every dirty pull at
		// ~2 g. Aft stick commands to the pre-stall schedule; the exposure
		// beyond the placard is recorded below, like the up-and-away limits.
		span := 22*math.Pi/180 - level
		if fine < 0 {
			span = level + 5*math.Pi/180
		}
		demand := level + fine*span + f.Datum
		forward := m.State.Attitude.Rotate(Vec3{X: 1})
		pitch := math.Asin(clamp(forward.Y, -1, 1))
		f.Reference = pitch // keep the attitude-hold datum CURRENT: crossing the 130 m/s law boundary otherwise handed the UA hold a stale deck pitch, and it flew the nose back down from the flyaway attitude ("suddenly pitches down" a few seconds after launch)
		// Stick-free past the approach band the auto-trim holds the FLIGHT PATH
		// (NATOPS 11.1.1 flies AUTO's 1 g law above ~240 KCAS whatever the flap
		// switch says). The level-flight alpha below it is open loop, and on its
		// own a dirty jet fast on the downwind drifted into a climb that
		// steepened until it stalled over the top. The datum is level flight,
		// which the blend has always meant, and the stick or trim sets another
		// path. The hold pulls as hard as a sink needs but pushes little, so
		// excess power still climbs as the approach law's does, rather than
		// running the dirty jet out to its drag speed. The catapult flyaway is
		// an alpha capture and holds no path.
		flying := clamp(math.Abs(stick)*3.3, 0, 1)
		gamma := math.Asin(clamp(m.State.Velocity.Y/math.Max(speed, 1), -1, 1))
		if m.flyaway || blend == 0 {
			m.path, m.drift = 0, 0
		} else if flying > 0 || in.Trim != 0 {
			m.path, m.drift = gamma, 0
		} else {
			m.drift = clamp(m.drift+(m.path-gamma)*0.5*m.Stride(), -2*math.Pi/180, 2*math.Pi/180)
		}
		if !m.flyaway {
			if extension := m.State.Gear.Extension; (extension > 0.02 && extension < 0.98) || math.Abs(trailing-out) > 0.5*math.Pi/180 {
				m.settle = 3
			} else {
				m.settle = math.Max(0, m.settle-m.Stride())
			}
			push := 1.5 * math.Pi / 180
			if m.settle > 0 {
				push = 5 * math.Pi / 180
			}
			demand += blend * (1 - flying) * clamp((m.path-gamma)*2+m.drift, -push, 4*math.Pi/180)
		}
		if m.State.Gear.Wow {
			// Ground mode: the alpha law would wind the stabilator full nose-up down the
			// stroke (deck alpha is far below approach alpha) and rotate the jet off the
			// shuttle. Follow current alpha instead.
			demand = a + fine*(12*math.Pi/180) // full aft stick rotates ~12° above deck alpha — field takeoffs need real rotation authority
			if in.Throttle < 0.3 && m.State.Gear.Wire < 0 {
				// Rollout derotation: pure alpha-follow is a RATCHET - every nose-up
				// disturbance becomes the setpoint and by ~11° the wing re-flies. At idle
				// the nose flies gently down instead.
				demand -= 2.5 * math.Pi / 180
			}
			f.Integral = 0
			if m.launch && m.State.Gear.Catapult < 0 {
				f.Integral = c.Flyaway // the takeoff trim, trailing edge up, off the shuttle
			}
			f.Reference = pitch // leave the deck holding the deck attitude
		}
		errorTerm := (demand-a)*2.2 - q*1.8
		// The integrator nulls the alpha error (NATOPS 11.1.1: "The computer
		// nulls the difference between the trim AOA and actual AOA"): on the
		// whole pitch rate too it held the alpha 0.8·q short wherever the path
		// curved, 2 deg in a light jet's catapult climb. The catapult capture
		// (NATOPS 8.2.8) damps the rotation on the pitch rate beyond the steady
		// pull's (g/V)·(n − upright), half as hard: undamped the heavy jet's
		// rotation overshot to 15.1 deg against the flaps' 15 deg limit
		damping := 0.0
		if m.flyaway {
			upright := clamp(m.State.Attitude.Rotate(Vec3{Y: 1}).Y, -1, 1)
			damping = (q - (f.Normal-upright)*gravity/math.Max(speed, 60)) * 0.9
		}
		f.Integral = clamp(f.Integral+((demand-a)*2.2-damping)*0.45*m.Stride(), -0.45, 0.45) // clamp re-sized for the honest single-count droop moment (the old ±0.3 pinned alpha 2.5° shy of on-speed)
		stabTarget = -(errorTerm*0.34 + f.Integral) - fine*0.10                              // direct stick path, like the UA feedforward: the surface bites immediately while the alpha loop trims behind it — without it PA full stick moved the stabilator ~2° and read as dead elevators
		if !m.State.Gear.Wow {
			brakeTarget = 0 // the landing configuration auto-retracts the speedbrake in flight (NATOPS 2.8.4.8: not in auto flaps up, it retracts below 250 knots); on the ground the speedbrake operates normally, whatever law the wheels select
		}
		// The dirty placard, procedural like the real jet's (#86): nothing
		// here stops the pull — the exposure beyond gear/flaps +2.0/0 g feeds
		// the same structural weakness the up-and-away limits do.
		if !m.State.Gear.Wow {
			if m.State.Fcs.Normal > 2.0 {
				m.State.Damage.Stress += (m.State.Fcs.Normal - 2.0) * m.Stride()
			}
			if m.State.Fcs.Normal < 0 {
				m.State.Damage.Stress -= m.State.Fcs.Normal * m.Stride()
			}
		}
		// Wing leveler on deck: as lift builds down the stroke the wheels
		// unload and the crosswind's rolling moment grows — with no roll
		// channel the jet left the catapult at 17° bank, 1 rad/s (measured).
		// The real FCS wing-levels on the cat; stick can still command roll.
		up := m.State.Attitude.Rotate(Vec3{Y: 1})
		starboard := m.State.Attitude.Rotate(Vec3{Z: 1})
		bank := math.Atan2(starboard.Y, up.Y) // heading-independent roll: the old atan2(-up.Z, up.Y) is world-frame and reads pitch as PHANTOM BANK on any off-axis heading — on the carrier strip (~30 deg off world X) at the trap runout's -8 deg pitch the leveler chased ~4 deg of fiction at gain 2.5 and ground-looped the rollout (#72 scenario 9)
		leveler := 0.0
		if m.State.Gear.Wow || m.State.Gear.Catapult >= 0 {
			leveler = bank * 2.5 // the wing leveler belongs to the DECK alone (its own comment always said so): airborne it fought every bank the pilot held at gain 2.5, so entering PA in the turn to final snapped the jet toward wings-level at 1.5 rad/s — the uncommanded roll the pilot reported at ~250 KCAS, which is exactly the PA entry speed with the gear down
		}
		flapTarget = clamp(lateral+leveler-m.State.Omega.X*1.2, -1, 1)*0.35 + f.Bank // full stick the full roll command, as up and away: NATOPS's control check gives full lateral stick its 20 units of differential stabilator, which 0.30 stopped short of (and the drooped ailerons have 3 deg left below their 45 deg stop). +bank: right roll gives bank<0 and needs a left (negative) command; the roll-trim datum rides outside the clamp so full stick retains full authority
		rudderTarget = m.yaw(pedal, lateral, a, b, r, f)
	} else {
		// Up and away: C* command with the carefree limiter. The symmetric limits
		// schedule with gross weight (NATOPS) - the placard's g is written at
		// Limit.Reference; the paddle rides the same schedule.
		// Both ends of the command range come from envelope(), so anything that
		// needs the law's range (Model.Envelope) reads the one the law flies.
		level, ceiling := m.envelope(a, speed, in.Roll, in.Override, in.Reverted)
		// The negative command floor is FIXED at -3 g for all gross weights
		// (NATOPS 11.1.7) — only the positive side schedules with mass.
		floor := m.Airframe.Limit.Negative
		forward := m.State.Attitude.Rotate(Vec3{X: 1})
		theta := math.Asin(clamp(forward.Y, -1, 1))
		up := m.State.Attitude.Rotate(Vec3{Y: 1})
		upright := clamp(up.Y, -1, 1) // gravity's share of the sensed load: the steady-manoeuvre pitch rate is (g/V)·(n − upright) in ANY attitude (upright ≈ 1 wings level, ≈ 1/n in a level turn, −1 inverted)
		// Stick-free = ATTITUDE HOLD. While the stick is displaced the held reference
		// follows the jet; on release it freezes and the error feeds the rate loop.
		// It follows the nose only while motion moves AWAY.
		flying := clamp(math.Abs(stick)*3.3, 0, 1)
		if flying > 0 {
			f.Reference = theta
		} else if in.Trim != 0 {
			// The pitch trim switch, UA sense: stick-free it walks the held
			// attitude datum — the chase pauses so the nudge is not undone.
			f.Reference = clamp(f.Reference+clamp(in.Trim, -1, 1)*0.0105*m.Stride(), -0.6, 0.6)
		} else {
			// After release the reference CHASES the nose at a fraction of the pitch
			// rate (deadbanded), pinning where motion dies. A powered pitch-up outruns
			// the chase, so it cannot ratchet around a loop.
			chase := 0.92 * math.Max(0, math.Abs(q)-0.015) * m.Stride()
			if ext := m.State.Gear.Extension; ext > 0.02 && ext < 0.98 {
				chase = 0 // configuration change in transit: hold the datum FIRM — the trim is re-learning (decayed across the law switch), and chasing the un-trimmed sag walked the flyaway climb down to bare-airframe trim (the post-launch sudden pitch-down)
			}
			f.Reference += clamp(theta-f.Reference, -chase, chase)
		}
		hold := clamp((f.Reference-theta)*2.0, -0.35, 0.35) - q*0.7 - clamp((a-0.30)*1.5, 0, 0.5)
		demand := level
		if stick >= 0 {
			demand = level + stick*(ceiling-level)
		} else {
			demand = level + stick*(level-floor)
		}
		// The gear placard is procedural, like the flap one (#86): NATOPS
		// 4.1.8's +2.0 g with the gear out stops nothing here — the old caps
		// wired it into the stick, and below 252 kt gear-down they clamped the
		// demand to bare level flight, a dead stick the pilot met the moment
		// the flap-switch law keying exposed this regime. The exposure beyond
		// the placard feeds the same structural weakness the other limits do,
		// scaled by how far out the gear is.
		if ext := m.State.Gear.Extension; ext > 0.02 && m.State.Fcs.Normal > 2.0 {
			m.State.Damage.Stress += (m.State.Fcs.Normal - 2.0) * ext * m.Stride()
		}
		shaping := 25.0
		if math.Abs(demand-level) < math.Abs(f.Demand-level) {
			shaping = 50
		}
		asked := demand // the stick's own ask, pre-shaping: the release window below is scoped on sensed-minus-ASKED, which is zero in a steady tracked turn and large only when the stick has actually come off a pull
		f.Demand += clamp(demand-f.Demand, -shaping*m.Stride(), shaping*m.Stride())
		demand = f.Demand
		// Cascaded pitch: the g error commands a PITCH RATE, and the carefree limits
		// shape that demand - the limiter is a smooth property of the command path,
		// not a switched override. C*: pitch rate blends in at the Vco 122 m/s
		// crossover, command scaled by the same blend.
		vco := 122.0
		// The command-side blend must mirror the steady rate the feedback will carry:
		// (g/V)·(demand − upright). Anchored to `level` instead it under-compensates
		// every steady turn and the C* fixed point droops.
		star := (demand + vco/math.Max(speed, 60)*(demand-upright)) - (m.State.Fcs.Normal + vco/gravity*q)
		rateBound := math.Min(1.0, 150/math.Max(speed, 60)) // ~0.58 rad/s at 260 m/s, opening up low and slow
		// The g error commands the rate that closes it at a fixed loop
		// bandwidth: a rad/s of pitch rate yields V/g g's, so the gain must
		// carry g/V or the loop crossover climbs with speed past the alpha
		// lag and limit-cycles about 1g.
		gain := 30 / (math.Max(speed, 60) + vco) // biased hot at low speed: fully normalised the nz tracking went sloppy below ~150 kt and the phugoid ballooned                                       // normalised by the C* blend: star is scaled by (V+Vco)/V, so this keeps the nz-loop crossover speed-invariant (unnormalised, low-speed gain tripled = residual oscillation)
		delta := clamp(star, -0.25, 0.25)
		if star*f.Integral < 0 {
			delta = clamp(star, -1.5, 1.5) // unwinding: release trim fast — clamping both ways held wound-up nose-up trim through a deceleration (the low-power balloon)
		}
		fast := 0.0 // the boundary-hold rate: a full-stick pull PINS the demand at the g limit, and only there does the trim need to hurry — at a flat 0.3 sustained pulls parked ~1 g short for ~15 s; anything error-based misfires on fine tracking, whose small stick wiggles are LARGE demand swings
		if f.Demand > ceiling-0.5 || f.Demand < floor+0.5 {
			fast = 0.7
		}
		f.Integral = clamp(f.Integral+flying*delta*gain*(0.3+fast)*m.Stride(), -0.5, 0.5) // trim learns only while the stick flies the jet; stick-free the attitude loop owns the state // conditional integration: trim tracks steady errors but big transients don't wind it (release-bounce). ERROR-ADAPTIVE rate (#131): the gentle 0.3 keeps fine tracking calm, but against a large persistent error it triples — at a flat 0.3 the boundary trim needed ~15 s to close the last g and sustained pulls parked at 6.5
		// Kinematic feedforward: sustaining n at this speed already needs q =
		// (g/V)·(n − upright) before any closure. It reads the DEMAND, never the
		// sensed n - fed the sensed load an overshoot sustains itself and the
		// boundary becomes a relaxation oscillator.
		steady := (m.State.Fcs.Normal - upright) * gravity / math.Max(speed, 60)
		excess := q - steady
		wanted := (demand - upright) * gravity / math.Max(speed, 60)
		// The RELEASE transient flies the g loop, not the hold: release means 1 g and
		// the g feedback kills the rotation at surface bandwidth. Blending on the
		// DEMAND's distance from level scopes it to that moment.
		release := clamp(math.Abs(m.State.Fcs.Normal-asked)/0.8, 0, 1) * (1 - flying) // sensed minus ASKED: |n−level| also fired during fine tracking in a turn (high g, light corrective stick) and detuned the tracking law at exactly the on-the-pipper moments — the veteran's gunnery went 0/12 on the conversion referendum before this scoping
		blend := math.Max(flying, release)
		// The trim integral rides at its own stick weight, OUTSIDE the blend product:
		// inside it the weight becomes flying² and partial-stick trim goes limp. At
		// full release it stays out entirely.
		rateDemand := clamp(blend*(wanted+star*gain)+flying*f.Integral+(1-blend)*hold, -rateBound, rateBound)
		// Rate anticipation on the EXCESS pitch rate only: q above the steady turn
		// rate is what is still building g. The carefree caps are rate headroom ABOVE
		// it - referenced to zero, the pull parks below ceiling.
		capG := steady + (ceiling-m.State.Fcs.Normal)*0.9 - excess*(pressure/14000)
		capA := (m.Airframe.Limit.Alpha - a) * 2.2
		capFloor := steady + (m.Airframe.Limit.Negative-m.State.Fcs.Normal)*0.9 - excess*(pressure/14000) // mirrored anticipation: without it the negative boundary chatters
		capB := (-m.Airframe.Limit.Floor - a) * 2.2                                                       // negative-alpha protection: at low q̄ the -3g floor is unreachable and an unbounded push winds the wing into deep negative stall (mushy, ballistic pushover)
		shaped := clamp(rateDemand, math.Max(capFloor, capB), math.Min(capG, capA))
		// Boundary-recovery demands are proportional to the violation, so a
		// large external upset (transonic pitch-up, gust) can ask for tens of
		// rad/s — far beyond the airframe. Unbounded, those slams pump the
		// upset instead of damping it.
		envelope := math.Min(3*rateBound, 1.2)
		shaped = clamp(shaped, -envelope, envelope)
		// Low-q tracking damper, WASHED OUT (acceptance: pio_test.go). Plain damping
		// clears the tracking band but breaks the idle-decel sink arrest - both live
		// in the same q band; the washout separates them.
		washed := excess - m.State.Fcs.Pitchwash
		m.State.Fcs.Pitchwash += (excess - m.State.Fcs.Pitchwash) * m.Stride() / 0.8
		shaped -= washed * 0.75 * clamp((20000-pressure)/14000, 0, 1)
		// Back-calculation anti-windup: pull the g-trim integral toward what
		// the limits actually allow. (A blanket decay here oscillates at a
		// sustained boundary: bind → bleed → g sags → unbind → rebuild.)
		f.Integral += (shaped - rateDemand) * 3 * m.Stride()
		inner := shaped - q
		// Air-data gain scheduling: stabilator power grows with dynamic
		// pressure, so a fixed inner gain that is crisp at 20 kPa rings past
		// ~60 kPa (a supersonic dive on the deck). Scale the surface loop
		// down as q̄ rises, exactly as the real jet's control law does.
		authority := clamp(20000/math.Max(pressure, 1), 0.25, 1)
		saturated := math.Abs(f.Stabilator.Left) > 0.95*c.Throw.Down*clamp(c.Blowdown/math.Max(pressure, 1), 0, 1)
		if !saturated {
			// The trim integrator walks the alpha-trim curve; stick-flown its rate
			// triples so the pull's tail is not trim-limited. The P path must NOT get
			// the same treatment - 3× P limit-cycles the actuator.
			f.Trim = clamp(f.Trim+inner*(0.25+0.50*flying)*authority*m.Stride(), -0.35, 0.35)
		}
		command := -(inner*0.30*authority + f.Trim)
		// Overstress accounting for the damage model: exposure beyond the
		// positive and negative g limits, plus an overspeed term above the
		// airframe's placard (~740 KCAS equivalent) — battle converts the
		// accumulated exposure into structural weakness.
		if m.State.Fcs.Normal > m.Airframe.Limit.Positive {
			m.State.Damage.Stress += (m.State.Fcs.Normal - m.Airframe.Limit.Positive) * m.Stride()
		}
		if m.State.Fcs.Normal < m.Airframe.Limit.Negative {
			m.State.Damage.Stress += (m.Airframe.Limit.Negative - m.State.Fcs.Normal) * m.Stride()
		}
		if equivalent := speed * math.Sqrt(local.Density/1.225); equivalent > 380 {
			m.State.Damage.Stress += (equivalent - 380) * 0.02 * m.Stride()
		}
		stabTarget = command
		// AUTO: the flaps schedule with alpha and Mach under the impact
		// pressure's ceiling, the ailerons undrooped, and at low alpha the
		// flaps share the roll command (NATOPS 2.8.4.1, 2.8.2.8)
		trailing = c.automatic(a, local, speed)
		spread = c.Flaps.Differential.Gain.At(a)
		// NATOPS 2.8.4.8: airborne in AUTO FLAPS UP the speedbrake retracts itself
		// above 6.0 g or 28° alpha. The game's brake command is maintained, so the
		// board re-extends when the condition clears.
		if !m.State.Gear.Wow && (m.State.Fcs.Normal > 6.0 || a > 28*math.Pi/180) {
			brakeTarget = 0
		}
		// Roll-rate command, tempered at low speed and high alpha.
		limit := 3.8 * clamp(speed/200, 0.35, 1) * taper(a, m.Airframe.Limit.Alpha)
		limit *= clamp(1-math.Abs(b)/0.30, 0.05, 1) // sideslip strips roll authority: no spin fuel
		// R-LIM (NATOPS 2.8.2.8): wing-pylon tanks or air-to-ground stores
		// with their rack hooks closed cut the maximum roll rate by about a
		// third. The catalog flags the stores that engage it, so the
		// reduction rides the live mask and ends when the tanks depart; the
		// store says whether it limits and its point whether it is under the wing.
		// It is stores data the flight control computer has from mission
		// computer 1, and without it there is none to limit for (25.1).
		for i := range m.fitted {
			if !in.Reverted && m.fitted[i].Roll && m.stores&(1<<uint(i)) != 0 {
				limit *= 0.67
				break
			}
		}
		// Rudder-to-rolling-surface interconnect (NATOPS 11.1.8): above 25° AoA pedal
		// and lateral stick roll alike, so the pedal feeds the same roll-rate
		// command, blended in across 25-35° alpha.
		rolling := clamp(lateral+pedal*clamp((a-0.44)/0.17, 0, 1), -1, 1)
		flapTarget = (rolling*limit-p)*0.184 + f.Bank // the gain is the roll power's inverse: 0.22 when the jet rolled on full-span flaperons and 5 deg of differential stabilator, 0.184 on ailerons, differential flaps and the full 10 deg, which roll 1/0.837 as hard per radian of command at every speed. The roll-trim datum rides outside the rate loop: a rate-command law re-trims itself, so the datum acts as a standing surface bias, exactly like the real jet's trim follow-up
		rudderTarget = m.yaw(pedal, lateral, a, b, r, f)
		// Insufficient-airspeed departure (NATOPS 11.1.8.1): the one departure the
		// FCS does not prevent. A seeded wander on rudder and stabilator, fading in
		// below ~2.5 kPa. Seeded so prediction replays it exactly.
		if ballistic := clamp((2500-pressure)/1500, 0, 1); ballistic > 0 && !m.State.Gear.Wow {
			cycle := m.State.Time
			slew := func(index uint64, fast float64) float64 {
				return 0.6*math.Sin(fast*cycle+6.283*noise(m.Environment.Seed, index)) + 0.4*math.Sin(1.7*fast*cycle+6.283*noise(m.Environment.Seed, index+1))
			}
			rudderTarget += ballistic * slew(700, 0.5) * c.Throw.Rudder
			stabTarget += ballistic * slew(702, 0.4) * 0.7 * c.Throw.Down
			flapTarget += ballistic * slew(704, 0.6) * c.Throw.Aileron.Down
		}
	}

	// Spin recovery mode (NATOPS 2.8.2.6): full aileron, rudder and stabilator
	// authority with no interconnects and no rate or acceleration feedback; the
	// leading edge flaps go to 33° down and the trailing edge flaps to 0°.
	if f.Recovery {
		stabTarget = -stick * c.Throw.Down
		flapTarget = lateral * 0.35
		rudderTarget = -pedal * c.Throw.Rudder
		trailing, droop, spread = 0, 0, 0
		f.Integral = 0
	}

	// MECH ON (NATOPS 2.8.2.10, 15.17): the stick drives the stabilators through
	// the mechanical linkage, symmetric for pitch and differential for roll, with
	// no computer, air data or motion feedback between. A ratio changer raises
	// the pitch gearing with the FLAP switch at HALF or FULL - two thirds of the
	// full throw at AUTO is a judgement, NATOPS gives no ratio. At the reversion
	// the stabilator fades from where the computers left it into the mechanical
	// command at 1/2 to 1°/s (0.75 here). The ailerons and rudders are
	// inoperative and run to neutral; the leading edge flaps and the speedbrake,
	// electrically commanded, hold where they are. There is no mechanical
	// lateral trim; the pitch trim that moves the stick is not modelled.
	mechanical := in.Mechanical && !m.Direct
	if mechanical {
		gain := c.Gearing.Pitch * 2 / 3
		if in.Flap >= 1 {
			gain = c.Gearing.Pitch
		}
		pitch := -stick * gain
		if !m.reverted {
			m.mismatch = (f.Stabilator.Left+f.Stabilator.Right)/2 - pitch
		}
		fade := 0.75 * math.Pi / 180 * m.Stride()
		m.mismatch -= clamp(m.mismatch, -fade, fade)
		stabTarget = pitch + m.mismatch
		flapTarget = lateral * c.Gearing.Roll
		rudderTarget, trailing, droop, spread, brakeTarget = 0, 0, 0, 0, f.Speedbrake
		f.Recovery, f.Integral, m.spin = false, 0, 0
	}
	m.reverted = mechanical

	// Leading-edge flaps schedule with alpha (plus the PA floor set in the gear-down branch).
	slatTarget := math.Max(clamp(c.Slat.Slope*(a-c.Slat.Offset), 0, c.Slat.Limit), slatFloor)
	if m.Direct {
		slatTarget = 0
	}
	if f.Recovery {
		slatTarget = 33 * math.Pi / 180
	}
	if mechanical {
		slatTarget = f.Slat
	}

	// Blowdown: available deflection falls with dynamic pressure.
	available := clamp(c.Blowdown/math.Max(pressure, 1), 0, 1)

	// Rudder toe-in (NATOPS 2.8.2.8): in the takeoff and landing modes both
	// trailing edges go inboard with weight on the wheels or at low alpha,
	// fading through zero to toe-out as alpha builds; none in AUTO, in
	// direct, through the mechanical linkage or in spin recovery
	if m.pa && !m.Direct && !mechanical && !f.Recovery {
		toe = c.Toe.At(a)
		if m.State.Gear.Wow {
			toe = c.Toe.At(math.Inf(-1))
		}
	}

	// Actuators: rate-limited slew toward the commanded positions.
	slew := func(current float64, target float64, rate float64, limit float64) float64 {
		bound := limit * math.Min(available, 1)
		target = clamp(target, -bound, bound)
		return current + clamp(target-current, -rate*m.Stride(), rate*m.Stride())
	}
	symmetric := clamp(stabTarget, -c.Throw.Down, c.Throw.Up)
	differential := clamp(flapTarget, -0.35, 0.35)
	// the ailerons' and differential stabilators' shares of the roll command,
	// each under function 41's limit, and none of the ailerons through the
	// mechanical linkage
	ailerons, stabilators, flaps, limit := m.shares(local, speed, a, mechanical)
	// The wing fold (NATOPS 2.11): the ailerons are faired before the wings
	// fold and locked in neutral while they are folded, so the stabilators
	// take the whole of the roll. The takeoff and landing modes' full lateral
	// stick gives 16 units of differential stabilator with the wings spread
	// and 20 with them folded (the full stabilator travel check, flaps FULL);
	// the AUTO law's own share already gives 20 on deck (before taxi, 7.x).
	if m.pa && in.Flap >= 1 && !in.Unlocked && !m.Direct && !f.Recovery && !mechanical {
		stabilators = 0.8
	}
	aileron := 0.35 * clamp(differential/0.35*ailerons, -limit, limit)
	if mechanical {
		aileron = 0
	}
	// The flaps' share of the roll command, through a lag no faster than they
	// can move (their limit over their rate, from where they stand): fed the
	// loop's command directly they ran into their rate limit and the roll
	// capture rang while the ailerons and stabilators were still settling
	split := clamp(spread*flaps*differential, -c.Flaps.Differential.Limit, c.Flaps.Differential.Limit)
	if lag := c.Flaps.Differential.Limit / math.Max(c.Rate.Trailing, 1e-9); lag > 0 {
		now := (f.Trailing.Left - f.Trailing.Right) / 2
		split = now + (split-now)*clamp(m.Stride()/lag, 0, 1)
	}
	// Battle damage: a jammed actuator slews slower, and a fully jammed one
	// freezes AT ITS CURRENT DEFLECTION — the surface holds whatever it was
	// commanding when hit, and the FCS fights it with the others.
	d := &m.State.Damage
	// the stabilators' differential reaches its limit at the full command
	twist := clamp(differential/0.35*stabilators, -limit, limit) * c.Throw.Differential
	f.Stabilator.Left = slew(f.Stabilator.Left, symmetric+twist, c.Rate.Stabilator*d.jam(ChannelStabilatorLeft), c.Throw.Down)
	f.Stabilator.Right = slew(f.Stabilator.Right, symmetric-twist, c.Rate.Stabilator*d.jam(ChannelStabilatorRight), c.Throw.Down)
	// The ailerons hold the commanded difference while either has travel
	// left: drooped 42 deg, the falling one meets its 45 deg stop within 3 deg,
	// and the rising one takes the rest, as an allocator redistributes a
	// saturated surface's share (NASA's HARV lateral law's Distributor)
	left, right := droop+aileron, droop-aileron
	if in.Unlocked { // faired at neutral, the droop too
		left, right = 0, 0
	}
	if over := math.Max(left, right) - c.Throw.Aileron.Down; over > 0 {
		left, right = left-over, right-over
	}
	if under := -c.Throw.Aileron.Up - math.Min(left, right); under > 0 {
		left, right = left+under, right+under
	}
	f.Aileron.Left = slew(f.Aileron.Left, clamp(left, -c.Throw.Aileron.Up, c.Throw.Aileron.Down), c.Rate.Aileron*d.jam(ChannelWingLeft), c.Throw.Aileron.Down)
	f.Aileron.Right = slew(f.Aileron.Right, clamp(right, -c.Throw.Aileron.Up, c.Throw.Aileron.Down), c.Rate.Aileron*d.jam(ChannelWingRight), c.Throw.Aileron.Down)
	f.Trailing.Left = slew(f.Trailing.Left, clamp(trailing+split, -c.Throw.Trailing.Up, c.Throw.Trailing.Down), c.Rate.Trailing*d.jam(ChannelWingLeft), c.Throw.Trailing.Down)
	f.Trailing.Right = slew(f.Trailing.Right, clamp(trailing-split, -c.Throw.Trailing.Up, c.Throw.Trailing.Down), c.Rate.Trailing*d.jam(ChannelWingRight), c.Throw.Trailing.Down)
	f.Rudder = slew(f.Rudder, rudderTarget, c.Rate.Rudder*d.jam(ChannelRudder), c.Throw.Rudder)
	f.Toe = slew(f.Toe, toe, c.Rate.Rudder*d.jam(ChannelRudder), c.Throw.Rudder)
	f.Slat += clamp(slatTarget-f.Slat, -c.Rate.Slat*d.jam(ChannelSlat)*m.Stride(), c.Rate.Slat*d.jam(ChannelSlat)*m.Stride())
	// The readout is the commanded schedule itself, never derived from an
	// actuator position: a poisoned position must not reach it and ride the
	// wire in the encoded state (#136).
	f.Flap = trailing
	f.Speedbrake += clamp(brakeTarget-f.Speedbrake, -c.Rate.Brake*d.jam(ChannelSpeedbrake)*m.Stride(), c.Rate.Brake*d.jam(ChannelSpeedbrake)*m.Stride())
}

// recovery runs the spin recovery system (NATOPS 2.8.2.6). With its switch
// in NORM: with airspeed at 120 ±15 kt and an uncommanded yaw rate of 15°/s
// or more, the DDIs ask for lateral stick: into a left yaw with positive g, or
// a right yaw with negative g, STICK LEFT, and for the other two STICK RIGHT.
// The stick placed as asked engages the spin recovery mode, which holds until
// the stick goes prospin, the airspeed passes about 245 kt or the yaw rate
// falls under 15°/s. The yaw counts as uncommanded unless the pedals push
// with it; NATOPS asks it be sustained, which a model without a sensor lag
// takes as present. With it in RCVY (rcvy): the mode engages at 120 ±15 kt
// whatever the yaw and the stick, and holds until about 245 kt, full
// authority prospin or not; a sustained yaw still asks for the stick. Neither
// engages with the weight on the wheels. It returns the direction the display
// asks for: -1 left, +1 right, 0 no display.
func (m *Model) recovery(calibrated, r, pedal, lateral float64, rcvy bool) float64 {
	f := &m.State.Fcs
	knots := calibrated * 1.9438
	yawing := math.Abs(r) >= 15*math.Pi/180 && !m.State.Gear.Wow
	direction := math.Copysign(1, r) * math.Copysign(1, f.Normal)
	if rcvy {
		if f.Recovery && (knots > 245 || m.State.Gear.Wow) {
			f.Recovery = false
		} else if !f.Recovery && !m.State.Gear.Wow && math.Abs(knots-120) <= 15 {
			f.Recovery = true
		}
		if yawing {
			return direction
		}
		return 0
	}
	if f.Recovery {
		if !yawing || knots > 245 || lateral*direction < -0.5 {
			f.Recovery = false
		}
	} else if yawing && pedal*math.Copysign(1, r) <= 0.1 && math.Abs(knots-120) <= 15 {
		if lateral*direction > 0.5 {
			f.Recovery = true
		} else {
			return direction
		}
	}
	if f.Recovery {
		return direction
	}
	return 0
}

// Spin is the direction the spin recovery display asks the stick for, from the
// last step: -1 left, +1 right, 0 no display (NATOPS 2.8.2.6.2). With the mode
// engaged (State.Fcs.Recovery) the display reads ENGAGED instead.
func (m *Model) Spin() float64 { return m.spin }

// taper is the roll command's alpha schedule: authority tapers as alpha rises
// toward the limiter, then holds at its 35° value - NATOPS 11.1.8 has roll
// performance "essentially constant" above 35° alpha.
func taper(a float64, limit float64) float64 {
	return clamp(1-0.9*a/limit, 1-0.9*(35*math.Pi/180)/limit, 1)
}

func (m *Model) yaw(pedal float64, lateral float64, a float64, b float64, r float64, f *FcsState) float64 {
	f.Washout += (r - f.Washout) * m.Stride() / 1.0
	damped := r - f.Washout
	// RSRI (NATOPS 2.8.2.8): the interconnect schedules with increasing
	// alpha AND decreasing airspeed — slow and nose-high is where the rudder
	// does the rolling and the coordination.
	slow := 1 + 0.6*clamp((90-m.State.Velocity.Subtract(m.gust).Length())/60, 0, 1)
	interconnect := lateral * clamp(a/0.35, 0, 1) * 0.35 * slow
	// Pedal authority GROWS with alpha (NATOPS 2.8.2.8: half throw at low to
	// medium AoA, full throw available at high) — it faded to 10% at 40°
	// before, the exact opposite schedule, leaving the Hornet's nose-pointing
	// tool inert everywhere it matters (#45).
	pedal *= 0.55 + 0.45*clamp(a/0.55, 0, 1)
	// Signs under the -side rudder geometry (positive rudder yaws the nose LEFT):
	// +damped follows r, -b steers away from beta, -interconnect follows the roll,
	// and the PEDAL term is negated because +pedal is "nose right" everywhere
	// else. The pedal commands rudder DIRECTLY; damper and beta fade. The
	// damper and coordination gains were retuned (2026-09-14, from 1.2 and
	// 3.4) when the fins went to their published area and the forebody got
	// its flight-measured side force: the old gains over-drove the bigger
	// rudder into a saturated sideslip oscillation through the deck burble
	// on a crosswind pass and slowed the post-departure recovery, and a
	// coordination gain above 2 made the bots' merge rolls unreadable
	// (TestMergeRoll) - the sweep that settled them is in the task record.
	// Retuned again 2026-09-15 (from 2.4 and 1.7) when the wing strips took
	// their sweep and the dihedral effect began growing with alpha: the same
	// sweep found the superhuman bandit reversing its merge roll past the
	// readable once a merge with the old gains, and only this pair kept the
	// crosswind, approach-roll and departure gates as well.
	throw := m.Airframe.Control.Throw.Rudder
	weight := 1 - 0.75*math.Abs(pedal)
	return clamp(-pedal*throw*0.85+(damped*2.0-b*1.2-interconnect)*weight, -throw, throw)
}

// Approaching reports the share of the flap switch's setting the PA law
// commands at a dynamic pressure, and the slat floor with it. Shared with the
// Approach trim helper so a spawn cannot disagree with the FCS. Holds through
// the band, then washes out.
func (m *Model) Approaching(pressure float64) (share float64, slat float64) {
	c := &m.Airframe.Control
	share = clamp((c.Flaps.Pressure-pressure)/(c.Flaps.Pressure*0.55), 0, 1) // whole below ~0.45·P, gone at P
	return share, 12 * math.Pi / 180 * share                                 // NATOPS droops the LEADING edge with the flaps (12°)
}
