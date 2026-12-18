// Mochi world: Discrete contact events
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

// Everything discrete happens here, once per step, outside the RK4 derivative.
// The wire capture sweeps the hook path across the step, so no rollout speed
// can tunnel through a cable.

package flight

import (
	"math"
)

func (m *Model) events(in Inputs) {
	s := &m.State
	// Gear travels in ~5 s on HYD 2; with it gone, a dead or secured right
	// engine, the normal gear neither extends nor retracts (NATOPS 15, HYD 2
	// failure). The emergency extension, the handle turned and pulled, lets it
	// free-fall down whatever the hydraulics, and it stays down while held.
	target := 0.0
	if in.Gear {
		target = 1
	}
	if in.Emergency {
		s.Gear.Extension = math.Min(1, s.Gear.Extension+m.Stride()/freefall)
	} else if m.pumped() {
		s.Gear.Extension += clamp(target-s.Gear.Extension, -m.Stride()/5, m.Stride()/5)
	}
	// Gear speed limit, 250 KCAS (NATOPS figure 4-2). Over-speed extension wounds
	// the legs rather than refusing the handle: the thresholds blow a tyre at 0.3
	// and fold the strut at 0.7.
	if s.Gear.Extension > 0.02 && !s.Gear.Wow {
		if over := m.Cas()*1.9438 - 250; over > 0 {
			for leg := range s.Damage.Gear {
				s.Damage.Gear[leg] = math.Min(1, s.Damage.Gear[leg]+over*gearoverspeed*m.Stride())
			}
		}
	}

	m.touch(s)
	m.skidding(s, in)
	m.probes(s)
	m.catapult(s, in)
	m.wire(s, in)
}

// skidding blows the main tyres under a held brake with anti-skid bypassed on the
// ground past the unprotected speed, relative to the surface (a deck moves).
func (m *Model) skidding(s *State, in Inputs) {
	if !in.Brake || !in.Bypass || !s.Gear.Wow || s.Gear.Extension < 0.95 {
		return
	}
	_, _, carried, found := m.World.surface(s.Position, s.Time, m.place)
	if !found {
		return
	}
	ground := s.Velocity.Subtract(carried)
	if math.Hypot(ground.X, ground.Z)*1.9438 <= unprotected {
		return
	}
	for _, leg := range []int{1, 2} { // the mains: the nose wheel has no brake
		if s.Damage.Gear[leg] < blown {
			s.Damage.Gear[leg] += blowout * m.Stride()
		}
	}
}

// pumped reports HYD 2 up: its pump is on the right engine (NATOPS 2.7.1),
// which must be turning - the health-weighted spool the client's gauges and
// brakes read.
func (m *Model) pumped() bool {
	i := len(m.Airframe.Engines) - 1
	if i < 0 {
		return true
	}
	i = min(i, 1)
	return m.State.Engine[i].Spool*m.State.Damage.engine(i) > 0.03
}

// touch maintains weight-on-wheels and records the first contact of an
// arrival for the host's verdict gates.
func (m *Model) touch(s *State) {
	a := m.Airframe
	wow := false
	kind := 0
	sink := 0.0
	points := [3]Vec3{a.Gear.Nose.Attach, a.Gear.Left.Attach, a.Gear.Right.Attach}
	if s.Gear.Extension < 0.95 {
		if len(a.Belly) < 3 {
			s.Gear.Wow = false
			return
		}
		points = [3]Vec3{a.Belly[0], a.Belly[1], a.Belly[2]}
	}
	gear := s.Gear.Extension >= 0.95
	for leg, at := range points {
		body := at.Subtract(m.center)
		point := s.Position.Add(s.Attitude.Rotate(body))
		height, k, carried, found := m.World.surface(point, s.Time, m.place)
		if !found || point.Y > height {
			continue
		}
		wow = true
		kind = k
		velocity := s.Velocity.Add(s.Attitude.Rotate(s.Omega.Cross(body))).Subtract(carried)
		// A crater's far wall rising under the point as it rolls across it
		// closes on the leg as a sink would.
		if k != Deck {
			velocity.Y -= m.World.rise(point, Vec3{X: velocity.X, Z: velocity.Z}.Scale(m.Stride()), m.place) / m.Stride()
		}
		if -velocity.Y > sink {
			sink = -velocity.Y
		}
		// Hard-touchdown overload (#78): closure beyond what the oleo absorbs
		// wounds THAT leg, integrating while the strike lasts — a mechanical
		// exposure the airframe measures itself, like Stress. The 7 m/s
		// tolerance is the type's carrier-rated sink.
		if gear && -velocity.Y > tolerable {
			s.Damage.Gear[leg] = math.Min(1, s.Damage.Gear[leg]+(-velocity.Y-tolerable)*overload*m.Stride())
		}
	}
	if wow && !s.Gear.Wow {
		right := s.Attitude.Rotate(Vec3{Z: 1})
		s.Gear.Touch = Touch{
			Occurred: true,
			Sink:     sink,
			Bank:     math.Asin(clamp(-right.Y, -1, 1)),
			Kind:     kind,
		}
	}
	s.Gear.Wow = wow
}

// probes reports any non-permitted airframe contact; the host judges (the
// project rule: anything but wheels, belly, and hook touching anything is a
// crash).
func (m *Model) probes(s *State) {
	s.Gear.Contact = -1
	sliding := s.Gear.Extension < 0.95 && m.carried(s) // riding the belly (carried excludes slamming arrivals): contact while the belly bears the jet is grinding, not arriving
	ship := m.World.lay(s.Time)                        // laid on the sea once for every probe
	for i, at := range m.Airframe.Probes {
		if sliding {
			continue // every probe yields while the belly carries — the deep measured keel otherwise walks the nose probe onto the ground during an ordinary slide
		}
		body := at.Subtract(m.center)
		point := s.Position.Add(s.Attitude.Rotate(body))
		if m.World.hits(point, ship, m.place) {
			s.Gear.Contact = i // a building or a mast is solid at any speed
			return
		}
		height, _, _, found := m.World.surface(point, s.Time, m.place)
		if found && point.Y <= height {
			// The probes judge contact at FLYING speed — that is what cartwheels
			// an airframe. Below it (the wingtip dropping at the end of a belly
			// slide, a slow taxi scrape) contact is ground handling, not a crash.
			if s.Velocity.Add(s.Attitude.Rotate(s.Omega.Cross(body))).Length() < 20 {
				continue
			}
			s.Gear.Contact = i
			return
		}
	}
}

// slot is the catapult whose shuttle the crew would hook the jet up to as it
// stands, or -1: its nose leg within reach of the shuttle, on the track line
// and pointing down it, and the jet at no more than a walk over the deck.
func (m *Model) slot(s *State) int {
	c := m.World.Carrier
	if c == nil {
		return -1
	}
	relative := s.Velocity.Subtract(c.velocity(s.Position, s.Time, m.place))
	if relative.Length() > 4 {
		return -1
	}
	nose := s.Position.Add(s.Attitude.Rotate(m.Airframe.Gear.Nose.Attach.Subtract(m.center)))
	forward := s.Attitude.Rotate(Vec3{X: 1})
	for i := range c.Catapults {
		shuttle := c.world(c.Catapults[i].Position, s.Time, m.place)
		dx := shuttle.X - nose.X
		dz := shuttle.Z - nose.Z
		if dx*dx+dz*dz >= capture*capture {
			continue
		}
		// The crew only hook up an ALIGNED aircraft, its nose gear on the track
		// line and pointing down it - the launch bar has to drop into the
		// shuttle. A 25° gate on proximity alone let the slot haul a crossing
		// jet's nose sideways, which swung it into a 20° crab that mil power
		// then rolled over (the holdback is a jackknife under thrust).
		track := c.track(c.Catapults[i].Heading, s.Time, m.place)
		if math.Abs(dx*track.Z-dz*track.X) > lateral || forward.X*track.X+forward.Z*track.Z < aligned {
			continue
		}
		return i
	}
	return -1
}

// catapult handles attach (roll slowly over a shuttle, gear down), fire
// (Launch while held back), stroke advance, and end-of-stroke release.
func (m *Model) catapult(s *State, in Inputs) {
	c := m.World.Carrier
	if c == nil {
		return
	}
	if s.Gear.Catapult < 0 {
		if !s.Gear.Wow || s.Gear.Extension < 0.95 {
			return
		}
		nose := s.Position.Add(s.Attitude.Rotate(m.Airframe.Gear.Nose.Attach.Subtract(m.center)))
		if s.Gear.Stroke <= -2 {
			// Unhooked: stay released until the nose gear has taxied clear of
			// every shuttle, then re-arm — without the latch the crew would
			// hook you straight back up on the spot you just left.
			for i := range c.Catapults {
				shuttle := c.world(c.Catapults[i].Position, s.Time, m.place)
				dx := shuttle.X - nose.X
				dz := shuttle.Z - nose.Z
				if dx*dx+dz*dz < capture*capture {
					return
				}
			}
			s.Gear.Stroke = -1
			return
		}
		if in.Retract {
			return // the launch bar is up: nothing drops over the shuttle (NATOPS 2.10.4)
		}
		if in.Yaw > 0.5 || in.Yaw < -0.5 {
			return // steering away is not asking to hook up
		}
		if i := m.slot(s); i >= 0 {
			s.Gear.Catapult = i
			s.Gear.Stroke = -1
		}
		return
	}
	cat := &c.Catapults[s.Gear.Catapult]
	if s.Gear.Stroke <= -3 {
		track := c.track(cat.Heading, s.Time, m.place)
		forward := s.Attitude.Rotate(Vec3{X: 1})
		swing := forward.X*track.Z - forward.Z*track.X
		if (in.Yaw > 0.5 || in.Yaw < -0.5) && in.Throttle < 0.3 {
			s.Gear.Catapult = -1 // tension abort: steering away at idle releases the cat — without this, one Enter press was a one-way door and the jet could never taxi off again
			s.Gear.Stroke = -2
			return
		}
		straight := math.Abs(swing) < 0.026 || (math.Abs(swing) < 0.09 && math.Abs(s.Omega.Y) < 0.004)
		s.Gear.Stroke -= m.Stride() // the tension clock: Stroke decays from -3 while holding
		// Fire on straightness alone: the nose-offset gate blocked
		// convergence-firing, and firing crabbed is the real danger - tire slip at
		// deck level ROLLS the jet. The timeout refuses beyond ~3.4°.
		if straight || (s.Gear.Stroke < -7 && math.Abs(swing) < 0.06) {
			s.Gear.Stroke = 0
		}
		return
	}
	if s.Gear.Stroke < 0 {
		if in.Retract {
			s.Gear.Catapult = -1 // the launch bar raised before the tension: it lifts off the shuttle and the crew unhooks; extended again, it drops back on
			s.Gear.Stroke = -1
		} else if in.Launch {
			if s.Gear.Stroke == -1 {
				s.Gear.Stroke = -3 // tension first: the couple squares the jet (holdback applies the forces), events fires the shot when straight
			}
		} else if (in.Yaw > 0.5 || in.Yaw < -0.5) && in.Throttle < 0.3 {
			s.Gear.Catapult = -1 // deliberate steer-away at low power: the crew unhooks and you taxi off
			s.Gear.Stroke = -2   // released latch: no re-attach until clear of the shuttle
		}
		return
	}
	track := c.track(cat.Heading, s.Time, m.place)
	relative := s.Velocity.Subtract(c.velocity(s.Position, s.Time, m.place))
	s.Gear.Stroke += math.Max(relative.Dot(track), 0) * m.Stride()
	if s.Gear.Stroke >= cat.Stroke {
		s.Gear.Catapult = -1
		s.Gear.Stroke = -1
	}
}

// wire captures on a swept hook-path crossing and releases when the hook is
// raised.
func (m *Model) wire(s *State, in Inputs) {
	c := m.World.Carrier
	if c == nil {
		return
	}
	if s.Gear.Wire >= 0 {
		if !in.Hook {
			s.Gear.Wire = -1
		}
		return
	}
	if !in.Hook {
		m.scrape, m.skip = false, 0 // a raised hook forgets the pass
		return
	}
	relative := s.Velocity.Subtract(c.velocity(s.Position, s.Time, m.place))
	if relative.Length() < 15 { // taxiing over a wire does not catch
		return
	}
	now := m.hook(s)
	before := now.Subtract(s.Velocity.Scale(m.Stride())) // the swept path, derived — nothing stored
	local := c.local(now, s.Time, m.place)
	touching := local.Y >= -1 && local.Y <= 0.15
	// Hook skip: a FLAT arrival bounces the point over the wires instead of
	// driving it through. Only a gentle DESCENT bounces; a climbing jet takes the
	// wire. The bounce re-arms while floating, but not once weight is on.
	if touching && !m.scrape && s.Velocity.Y > -1.8 && s.Velocity.Y < 0.5 && !s.Gear.Wow {
		m.skip = 0.8
	}
	if m.skip > 0 {
		m.skip -= m.Stride()
		m.scrape = false // the point is airborne between bounces
		return
	}
	m.scrape = touching
	if !touching {
		return // the wires sit centimetres proud of the deck: the tip must be SCRAPING, not passing overhead — the old 4 m band snagged wires in mid-air and yanked the jet down mid-flight (the scenario-9 topple)
	}
	previous := c.local(before, s.Time, m.place)
	for i := range c.Wires {
		w := &c.Wires[i]
		if crossing(previous.X, previous.Z, local.X, local.Z, w.A.X, w.A.Z, w.B.X, w.B.Z) {
			s.Gear.Wire = i
			return
		}
	}
}

// crossing is a 2D segment-intersection test.
func crossing(ax, az, bx, bz, cx, cz, dx, dz float64) bool {
	side := func(px, pz, qx, qz, rx, rz float64) float64 {
		return (qx-px)*(rz-pz) - (qz-pz)*(rx-px)
	}
	d1 := side(cx, cz, dx, dz, ax, az)
	d2 := side(cx, cz, dx, dz, bx, bz)
	d3 := side(ax, az, bx, bz, cx, cz)
	d4 := side(ax, az, bx, bz, dx, dz)
	return ((d1 > 0 && d2 < 0) || (d1 < 0 && d2 > 0)) && ((d3 > 0 && d4 < 0) || (d3 < 0 && d4 > 0))
}
