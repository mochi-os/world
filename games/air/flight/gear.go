// Mochi world: Undercarriage and airframe contact
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

// Per-wheel contact: each strut independently queries the surface under its
// own contact point, so the moment balance — and toppling off a deck edge —
// emerges from the physics. Contact rule (project decision): wheels are
// simulated; the belly is a permitted low-friction skid for gear-up
// arrivals; the tailhook is the trap; ANY other airframe contact (the crash
// probes) is reported for the host to call a crash, with no force response.

package flight

import (
	"math"
)

const (
	regular   = 0.1  // m/s: regularised-Coulomb knee (no stiction chatter)
	rolling   = 0.02 // tyre rolling-resistance coefficient
	braking   = 0.45 // braking friction, both mains
	cornering = 0.8  // lateral tyre friction
	sliding   = 0.25 // belly-skid friction
	soft_drag = 0.18 // extra rolling coefficient on unpaved ground
	flat      = 0.12 // extra rolling coefficient of a blown tyre grinding on the rim (#78), scaled by the leg's damage
	tolerable = 7.0
	// Gear overspeed exposure per knot-second past the 250 KCAS placard: the limit
	// is where damage becomes POSSIBLE, not instant - ~45 s at 275 kt to blow a
	// tyre, ~8 s at 400 kt and a folded leg if held.
	gearoverspeed = 0.00025 // m/s: sink the oleo absorbs without harm (the type's carrier-rated ~7.3 with margin shaved for gameplay)
	overload      = 18.0    // damage per (m/s beyond tolerable)·s while a hard strike lasts (#78): ~9 m/s blows the tyre, ~12 folds the leg
	// Unprotected braking (NATOPS 2.10.3.2): with anti-skid bypassed a firm pedal at high speed locks the wheels and
	// blows the tyres. NATOPS names the risk, not a speed, so the threshold is a judgement at the top of the
	// anti-skid's own working range; the game's brake is all or nothing, so past it a held brake blows each main
	// tyre in half a second and stops there, the strut intact.
	unprotected = 100.0 // kt ground speed
	blowout     = 0.6   // tyre damage per second of it
	blown       = 0.5   // where it stops: past GearTyre, short of GearCollapse
	// freefall is the emergency extension's travel time, s (NATOPS 2.10.1.6: the
	// gear free-falls, aided by airloads, the side brace downlock actuator and the
	// compressed shock absorbers) - a judgement: NATOPS gives no time.
	freefall = 8.0
)

// contact accumulates gear, belly, catapult, and cable forces for a trial
// state. Forces are continuous in the trial motion (spring-dampers and
// regularised friction), so they live inside the RK4 derivative; all
// discrete transitions happen in events().
func (m *Model) contact(s *State, in Inputs, total *Forces) {
	a := m.Airframe
	down := s.Gear.Extension
	if down > 0.05 {
		m.strut(s, &a.Gear.Nose, in, down, true, s.Damage.Gear[0], total)
		m.strut(s, &a.Gear.Left, in, down, false, s.Damage.Gear[1], total)
		m.strut(s, &a.Gear.Right, in, down, false, s.Damage.Gear[2], total)
	}
	if s.Gear.Wow {
		// Ground roll stability: the contact patches cannot scrub sideways, so a
		// restoring + damping roll moment that does NOT depend on airspeed - the
		// low-speed arrest has no air for the flaperons. Scaled by extension.
		// bank is NEGATIVE with the right wing down (right.Y falls below zero)
		// and +X rolls right, so the restoring term carries bank's own sign.
		// Only while all three wheels have a surface under them (stance): with
		// one past a deck's edge it would hold up a jet that is falling.
		if m.stance(s) {
			up := s.Attitude.Rotate(Vec3{Y: 1})
			right := s.Attitude.Rotate(Vec3{Z: 1})
			bank := math.Atan2(right.Y, up.Y)
			total.Moment = total.Moment.Add(Vec3{X: (bank*6e5 - s.Omega.X*1.2e6) * down})
		}
		if s.Gear.Wire >= 0 {
			// Pitch RATE damping DURING THE ARREST only: the wire decelerates through a
			// hook below the CG and the nose strut rebounds. Gated on the wire so it
			// never resists hook contact or takeoff rotation.
			total.Moment = total.Moment.Add(Vec3{Z: -s.Omega.Z * 1.5e6})
		}
	}
	if down < 0.95 || s.Damage.Gear[0] > GearCollapse || s.Damage.Gear[1] > GearCollapse || s.Damage.Gear[2] > GearCollapse { // belly skids carry a gear-up arrival — or the corner a collapsed leg dropped (#78)
		carried := m.carried(s)
		nose := s.Attitude.Rotate(Vec3{X: 1}).Y
		for i := range a.Belly {
			if math.Abs(a.Belly[i].Z) > 3 && !carried && s.Velocity.Length() >= 20 {
				continue // an unsupported tip in the dirt at flying speed is the crash probes' business — but once the BELLY bears the jet, a tip grinding out the end of the slide is structure at any speed
			}
			if a.Belly[i].X > 4 && nose < -0.08 {
				continue // nose-first beyond the keel's flat range: the nose barrel is no load path — the crash probes judge that arrival (the measured deep nose point otherwise cushioned a crash dive)
			}
			m.skid(s, a.Belly[i], total)
		}
	}
	m.holdback(s, total)
	m.cable(s, in, total)
}

// strut is one landing-gear leg: a spring-damper normal force plus tyre
// friction at the wheel's own contact point. harm softens the spring and adds
// blown-tyre drag and pull; past collapse the leg carries nothing.
func (m *Model) strut(s *State, leg *Strut, in Inputs, down float64, nose bool, harm float64, total *Forces) {
	if harm > GearCollapse {
		return
	}
	body := leg.Attach.Subtract(m.center)
	point := s.Position.Add(s.Attitude.Rotate(body))
	height, kind, carried, found := m.World.surface(point, s.Time, m.place)
	if !found {
		return
	}
	depth := height - point.Y
	if depth <= 0 {
		return
	}
	if depth > leg.Travel*3 {
		depth = leg.Travel * 3 // bottomed out — the wheel never vanishes underground
	}
	velocity := s.Velocity.Add(s.Attitude.Rotate(s.Omega.Cross(body))).Subtract(carried)
	soft := 1 - 0.4*harm // a wounded strut gives: less spring, less damping
	normal := (leg.Stiffness*soft*depth - leg.Damping*soft*velocity.Y) * down
	if normal <= 0 {
		return
	}
	force := Vec3{Y: normal}
	// Tyre friction in the surface plane, relative to the deck.
	slip := Vec3{X: velocity.X, Z: velocity.Z}
	roll := s.Attitude.Rotate(Vec3{X: 1})
	castor := nose && leg.Steer != 0 && in.Steering < 0 // steering off: the nosewheel trails its own track
	if nose && leg.Steer != 0 && !castor {
		steer := clamp(in.Yaw, -1, 1) * leg.limit(in.Steering) * clamp(1-slip.Length()/60, 0.1, 1)
		roll = s.Attitude.Rotate(Vec3{X: math.Cos(steer), Z: math.Sin(steer)})
	}
	roll = Vec3{X: roll.X, Z: roll.Z}.Normalize()
	along := slip.Dot(roll)
	side := slip.Subtract(roll.Scale(along))
	grip := rolling
	knee := regular
	if kind == Soft {
		grip += soft_drag
	}
	if harm > GearTyre {
		grip += flat * harm // a blown tyre grinds on the rim: rolling drag on THIS leg pulls the jet toward it
	}
	if in.Brake && !nose {
		grip += braking * (1 - harm) // the wounded leg brakes weakly — asymmetric under a blown tyre
		knee = regular / 10          // held brakes approximate stiction: idle thrust must not creep the parked jet
	}
	force = force.Add(roll.Scale(-grip * normal * along / math.Max(math.Abs(along), knee)))
	corner := cornering * (1 - 0.6*harm)
	if castor {
		corner = 0 // a castoring wheel turns to its slip and carries no side force
	}
	if s.Gear.Catapult >= 0 && s.Gear.Stroke < 0 {
		if nose {
			corner = cornering * 0.2 // hookup: the nosewheel mostly casters while the bar rides the slot (full grip fights the lateral tow and parks the jet crabbed) — but not freely: some cornering keeps lateral damping in the nose, or the capture rolls and wobbles
		} else {
			corner = cornering * 0.3 // the bar squares the jet about the shuttle and the mains scrub, as they do under a tow bar: at full grip they held a parked 5° crab against the squaring couple, and the crab it left at mil was what the tyres turned into roll
		}
	}
	force = force.Add(side.Scale(-corner * normal / math.Max(side.Length(), regular)))
	m.apply(s, force, point, total)
}

// limit is the nosewheel's throw in a steering mode (NATOPS 2.10.2), rad: LOW
// ±16° for taxi and takeoff, HI the leg's full throw for tight spotting.
func (leg *Strut) limit(mode int) float64 {
	if mode > 0 {
		return leg.Steer
	}
	return math.Min(16*math.Pi/180, leg.Steer)
}

// stance reports whether the wheels can stand the jet up: each leg's contact
// over a surface and within its strut's reach of it (strut()'s bottoming
// depth). With a wheel past a deck's edge the jet's weight turns it over the
// line of the other two, and the tyres resist none of that; a leg swung in
// under the edge as the jet rolls off finds the deck far above it, which
// holds it up no more.
func (m *Model) stance(s *State) bool {
	a := m.Airframe
	for _, leg := range [3]*Strut{&a.Gear.Nose, &a.Gear.Left, &a.Gear.Right} {
		point := s.Position.Add(s.Attitude.Rotate(leg.Attach.Subtract(m.center)))
		if height, _, _, found := m.World.surface(point, s.Time, m.place); !found || height-point.Y > leg.Travel*3 {
			return false
		}
	}
	return true
}

// carried reports whether the fuselage belly (the |Z|<3 points) is in ground
// contact - the jet is riding its belly, so wingtip touches are grinding
// scrapes, not arrivals.
func (m *Model) carried(s *State) bool {
	if s.Velocity.Y < -6 {
		return false // slamming, not riding: past a survivable sink the belly is not a load path and the probes judge the arrival
	}
	for i := range m.Airframe.Belly {
		at := m.Airframe.Belly[i]
		if math.Abs(at.Z) > 3 {
			continue
		}
		point := s.Position.Add(s.Attitude.Rotate(at.Subtract(m.center)))
		height, _, _, found := m.World.surface(point, s.Time, m.place)
		if found && height-point.Y > -0.15 {
			return true
		}
	}
	return false
}

func (m *Model) skid(s *State, at Vec3, total *Forces) {
	body := at.Subtract(m.center)
	point := s.Position.Add(s.Attitude.Rotate(body))
	height, _, carried, found := m.World.surface(point, s.Time, m.place)
	if !found {
		return
	}
	depth := height - point.Y
	if depth <= 0 || depth > 1.5 {
		return
	}
	velocity := s.Velocity.Add(s.Attitude.Rotate(s.Omega.Cross(body))).Subtract(carried)
	normal := 2.5e6*depth - 2.5e5*velocity.Y
	if normal <= 0 {
		return
	}
	force := Vec3{Y: normal}
	slip := Vec3{X: velocity.X, Z: velocity.Z}
	force = force.Add(slip.Scale(-sliding * normal / math.Max(slip.Length(), regular)))
	m.apply(s, force, point, total)
}

// apply converts a world-frame contact force at a world point into the
// body-frame force/moment accumulator.
func (m *Model) apply(s *State, force Vec3, point Vec3, total *Forces) {
	local := s.Attitude.Unrotate(force)
	arm := s.Attitude.Unrotate(Vec3{
		X: point.X - s.Position.X,
		Y: point.Y - s.Position.Y,
		Z: point.Z - s.Position.Z,
	})
	total.Force = total.Force.Add(local)
	total.Moment = total.Moment.Add(arm.Cross(local))
}
