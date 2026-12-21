// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

// Package round is the AIM-120C's flight and guidance core: one integrator
// shared by the server's missiles, the client's wasm rounds, and the
// launch-zone arithmetic. Numbers come from the Zaretto AIM-120C-5 assessment;
// round_test.go pins them.
package round

import (
	"math"

	"world/games/air/flight"
)

// The missile, per the public record.
const (
	Mass       = 157.0        // kg at launch (AIM-120C-5)
	Propellant = 51.26        // kg, burned linearly over the boost
	Burn       = 7.75         // s — the all-boost WPU-16/B
	Thrust     = 16700.0      // N, constant across the burn
	Reference  = 0.4          // m² — the drag reference area PAIRED with the Cd table below
	Lift       = 0.173        // m² — lift area (CLmax·S): sized so 30 g runs out below ~700 m/s at medium altitude, matching the CFD
	Induced    = 0.45         // m² — the induced-drag area: drag-due-to-lift is QUADRATIC (lift² / (q·Induced)), so a 1 g level-hold costs almost nothing while a 30 g pull bleeds hard, sized for a max-AoA lift-to-drag near 2.5
	Structure  = 30 * 9.80665 // m/s² — the structural lateral ceiling
	Activation = 18000.0      // m — the seeker goes active (HUSKY) at this estimated range
	Terminal   = 9000.0       // m — the seeker holds its own track (PITBULL) inside this
	Gimbal     = 0.5          // cos 60°: the seeker's look cone about the velocity vector
	Field      = 0.9914       // cos 7.5°: the AIM-120's field-of-view circle about its boresight, all a seeker hunting with nothing in view searches (#307, the DCS guide)
	Battery    = 100.0        // s — thermal battery life, the default Life
	Fuse       = 20.0         // m — proximity fuse trigger, sized to the 22 kg warhead it carries (battle's Radar class fragments to ~24 m; the trigger sits just inside)
	Arming     = 1.5          // s — the fuse arms this long after launch
	Warhead    = 22.0         // kg — blast-fragmentation class, consumed by battle
)

// Chaff (#29). A bloomed cloud stops within seconds and then rides the air, so
// a pulse-doppler seeker rejects it on velocity unless the defender is beaming
// it: a jet crossing the line of sight at the cloud's own speed along it shares
// the cloud's range-doppler cell, and the gate cannot tell them apart, whether
// the sea or the sky is behind him (#258). The sea behind him is what hides him
// from a seeker still looking for him (Notched); the cloud needs only the beam.
const (
	Notch   = 60.0   // m/s — the defender's radial speed against the sea's (the notch) or the cloud's (chaff) must sit inside this
	Hold    = 2.5    // s — how long the seeker stares at the cloud before the velocity gate shakes it off
	Window  = 2.0    // s — a bloom older than this has dispersed below a useful cell (callers stop offering it)
	Resolve = 2500.0 // m — inside this the seeker RESOLVES the jet from its cloud: the skin return dominates the cell and no bloom seduces, however perfect the beam. Chaff is a mid-game defence (the historical record shows no close-range chaff defeats of active seekers); the endgame belongs to the notch and geometry.
)

// The jammer (#31). Track deception lives in the radar and datalink layers;
// what lives here is home-on-jam: a radiating target gives the seeker perfect
// angle at any range but no range or closing velocity, so the round flies
// degraded pursuit.
const Burnthrough = 9000.0 // m — inside this the echo wins and jamming stops working on the radar

// Beckoned is whether a jammer draws the round home (#337): every round this
// package flies is an AIM-120C, whose seeker takes a radiating target's angle
// (Beacon) past the beam and the chaff. A jet facing it gives itself away by
// jamming (hunt.go jam).
const Beckoned = true

// Guidance phases, in flight order.
const (
	Midcourse = iota // command inertial toward the datalinked prediction, loft available
	Active           // HUSKY: the seeker is on and hunting; datalink still corrects the estimate
	Pitbull          // the seeker holds the target: self-guiding, the supporter is free
	Loose            // no estimate worth flying and nothing in the seeker: ballistic, fuse live
)

// Reasons are why a round goes Loose (#345), in the order the browser's
// bridge and the match's dart number them from 1: it reached the chaff cloud
// its seeker held, it arrived active at an estimate nothing occupies, its
// target was gone from the truth in pitbull, the target beat the seeker's
// look cone, or its battery ran out.
var Reasons = []string{"chaff", "stale", "lost", "gimbal", "battery"}

// Cause is the round's Reason numbered as Reasons are, from 1; 0 while it
// guides.
func (m *Model) Cause() int {
	for k, reason := range Reasons {
		if reason == m.Reason {
			return k + 1
		}
	}
	return 0
}

// loosen turns the round ballistic for reason.
func (m *Model) loosen(reason string) {
	m.Phase, m.Reason = Loose, reason
}

// Target is a position and velocity pair: a datalink estimate or the truth.
type Target struct {
	Position flight.Vec3
	Velocity flight.Vec3
}

// Model is one round in flight. Positions are metres and velocities m/s, in
// the environment's frame; each step is flown level under the round, where
// +Y is up (lay).
type Model struct {
	Position flight.Vec3
	Velocity flight.Vec3
	Time     float64 // seconds since launch
	Life     float64 // seconds of battery remaining
	Fuel     float64 // propellant remaining, kg
	Phase    int
	Loft     bool // the loft autopilot (off for VISUAL/boresight shots)

	// Reason is why the round went Loose (#345), one of Reasons, empty while
	// it guides. It names the first cause: a round already ballistic when its
	// battery runs out keeps the reason it went for, and one the beacon takes
	// back up guides again with none.
	Reason string

	// Boresight marks a VISUAL shot launched with no jet in the shooter's
	// circle (#307), set by the caller: until its seeker takes a jet it searches
	// only the Field circle about its flight path, and takes whatever flies
	// into it; then it tracks him across its whole Gimbal. A VISUAL shot after
	// a jet in the circle searches its whole Gimbal for him from the rail.
	Boresight bool

	Environment flight.Environment // the weather it flies through: the wind carries the round as it carries the jets
	Clock       float64            // the session time at launch, the wind's own clock

	Least    float64     // closest approach to the truth seen so far, m (0 = never measured)
	Struck   flight.Vec3 // where the target was at the instant the fuse fired: the burst is read against the jet there
	Beacon   bool        // the target is RADIATING this step (#31): the seeker homes on the jam — set by the caller, who owns emission truth
	Estimate flight.Vec3 // where the round believes the target is (datalinked, then coasted)
	Drift    flight.Vec3 // the estimate's velocity
	Stale    float64     // seconds since the last datalink update

	sight flight.Vec3 // last seeker line-of-sight unit vector (the PN rate measurement)
	moved flight.Vec3 // last seen target velocity (the augmentation's acceleration estimate)
	accel flight.Vec3 // estimated target acceleration, averaged across samples
	since float64     // time since the last distinct velocity sample
	seen  bool        // moved holds a real sample
	held  float64     // seconds left staring at a chaff cloud (0 = clean)

	line      flight.Vec3 // a maddog's search line (#301): the way it left the rail, flown until its seeker finds a jet
	searching bool        // launched with no estimate, and still finding nothing

	level flight.Frame // the tangent frame the round flies in, laid under it
	laid  flight.Vec3  // where, in the environment's frame, it was laid
}

// Lay is how far a round flies before the frame it works in is laid under it
// again: a kilometre leans that frame's up a sixth of a milliradian off the
// round's own, and its sea 8 cm off the ellipsoid's.
const Lay = 1000.0

// lay carries the round, and the targets it is steering by, into the tangent
// frame under it, where every law below holds with +Y up, the sea at y = 0
// and the air the environment's; it returns the motion back.
func (m *Model) lay(targets ...*Target) flight.Rigid {
	theatre := m.Environment.Theatre()
	if !m.level.Set() || m.Position.Subtract(m.laid).Length() > Lay {
		m.level, m.laid = theatre.Level(m.Position), m.Position
	}
	into := flight.Between(theatre, m.level)
	m.carry(into)
	for _, t := range targets {
		if t != nil {
			t.Position, t.Velocity = into.Point(t.Position), into.Vector(t.Velocity)
		}
	}
	m.Environment.Frame = m.level
	return into.Inverse()
}

// unlay carries the round back to the frame it came from.
func (m *Model) unlay(out flight.Rigid, frame flight.Frame) {
	m.carry(out)
	m.Environment.Frame = frame
}

// Carry moves the round into another frame of its environment: r is the
// motion there, and frame names it.
func (m *Model) Carry(r flight.Rigid, frame flight.Frame) {
	m.carry(r)
	m.laid = r.Point(m.laid)
	m.Environment.Frame = frame
}

// carry moves every point and direction the round keeps through a motion.
func (m *Model) carry(r flight.Rigid) {
	m.Position, m.Velocity, m.Struck = r.Point(m.Position), r.Vector(m.Velocity), r.Point(m.Struck)
	m.Estimate, m.Drift = r.Point(m.Estimate), r.Vector(m.Drift)
	m.sight, m.moved, m.accel = r.Vector(m.sight), r.Vector(m.moved), r.Vector(m.accel)
	m.line = r.Vector(m.line)
}

// Distract offers the seeker a chaff bloom, taken only when the seeker is
// looking, not already deceived, and the defender is beaming the cloud: his
// speed along the line of sight within Notch of the cloud's, with the sea or
// the sky behind him (#258). On seduction the cloud becomes the track until the
// hold releases.
func (m *Model) Distract(bloom flight.Vec3, truth Target) bool {
	if m.Phase != Active && m.Phase != Pitbull {
		return false
	}
	if m.held > 0 {
		return false // already on a cloud
	}
	if m.Boresight && m.searching && !m.Sees(truth) {
		return false // a round hunting its boresight (#307) takes only what it sees: a bloom beside a jet outside its circle, or one in the notch, where the cloud's own slow return is clutter too, is never seen
	}
	sight := m.relative(m.Position, truth.Position)
	reach := sight.Length()
	if reach < Resolve || reach > Activation {
		return false // too close: the seeker resolves the jet from the cloud — burn-through, chaff's version
	}
	drift := Cloud(bloom, m.Clock+m.Time, m.Environment)
	if !Beaming(m.Position, truth.Position, truth.Velocity.Subtract(drift)) {
		return false // not crossing the line at the cloud's speed: the velocity gate rejects the cloud outright
	}
	m.Phase = Active
	m.held = Hold
	m.searching = false
	m.Estimate = bloom
	m.Drift = drift
	m.Stale = 0
	return true
}

// Cloud is how a chaff cloud bloomed at `at` moves at time: it hangs in the
// air, sinking, and goes where the wind takes it.
func Cloud(at flight.Vec3, time float64, environment flight.Environment) flight.Vec3 {
	return flight.Wind(at, time, environment).Subtract(environment.Theatre().Up(at))
}

// New launches a round from the shooter's position and velocity (launch
// mechanics are the caller's, already applied to velocity) with an initial
// target estimate, into the environment's air at the session time clock. A
// nil estimate is a VISUAL shot: the seeker is active immediately.
func New(position flight.Vec3, velocity flight.Vec3, estimate *Target, environment flight.Environment, clock float64) *Model {
	m := &Model{Position: position, Velocity: velocity, Life: Battery, Fuel: Propellant, Environment: environment, Clock: clock, Loft: true}
	if estimate != nil {
		m.Estimate = estimate.Position
		m.Drift = estimate.Velocity
	} else {
		// A maddog (#301): nothing to fly at but the way it left the rail,
		// its seeker hunting along it. Left at zero, the estimate steered
		// every maddog that found nothing at the frame's origin, into the sea.
		m.Phase = Active
		m.Loft = false
		m.searching = true
		m.line = velocity.Normalize()
		m.Estimate = position.Add(m.line.Scale(Activation))
	}
	return m
}

// The sea behind a target. A pulse-doppler radar or seeker rejects the sea's
// return by its doppler, and a target whose own speed along the line of sight
// is as slow as the sea's goes with it: the clutter notch. With the sky behind
// the target nothing competes with its return, so it paints however it flies.
const (
	Earth = 6371000.0 // m, the earth's radius
	Edge  = 0.005     // rad: the band either side of the horizon over which the sea comes in behind a target
)

// Clutter is how far a target is seen against the sea from a radar at own, 0
// to 1, both anywhere in the environment's frame. It is worked level under
// the radar, by the earth's up and the radar's height there, never by the
// frame's y, which is up and height only in the tangent frame under the radar
// (the server's Earth-centred frame has neither): its line of sight runs
// below the horizon, which dips further the higher the radar flies. The world
// is the curved earth, so a distant target already sits lower along the line
// for the curve. A jet at the same height, or a little below at long range,
// has the sky behind it. The pilot's radar has the same (radar.ts clutter).
func Clutter(environment flight.Environment, own flight.Vec3, target flight.Vec3) float64 {
	theatre := environment.Theatre()
	place := theatre.Place(own)
	up := theatre.Normal(place)
	sight := target.Subtract(own)
	rise := sight.Dot(up)
	below := math.Atan2(-rise, sight.Subtract(up.Scale(rise)).Length())
	horizon := math.Acos(Earth / (Earth + math.Max(0, place.Altitude)))
	t := math.Max(0, math.Min(1, (below-horizon+Edge)/(2*Edge)))
	return t * t * (3 - 2*t)
}

// Notched reports a target in the clutter notch of a radar or seeker at own,
// both anywhere in the environment's frame: its own speed along the line of
// sight inside Notch, and seen against the sea. The pilot's radar has the
// same (radar.ts notched).
func Notched(environment flight.Environment, own flight.Vec3, target flight.Vec3, velocity flight.Vec3) bool {
	return Beaming(own, target, velocity) && Clutter(environment, own, target) > 0.5
}

// Beaming reports a target crossing the line of sight from a radar or seeker
// at own: velocity, against whatever its return is to be told from (the sea's
// stillness for the notch, a chaff cloud's drift for chaff), inside Notch
// along the line. Any frame will do: it is one rigid motion away from another.
func Beaming(own flight.Vec3, target flight.Vec3, velocity flight.Vec3) bool {
	sight := target.Subtract(own)
	reach := sight.Length()
	return reach < 1 || math.Abs(velocity.Dot(sight.Scale(1/reach))) <= Notch
}

// burns reports whether the seeker holds, or can take, the jet by its own
// return through his jamming (#246): already on its own track, or inside
// terminal range with him in its cone and out of the clutter notch - where an
// ACTIVE seeker would go PITBULL on a quiet jet.
func (m *Model) burns(truth *Target, forward flight.Vec3) bool {
	if m.Phase == Pitbull {
		return true
	}
	if m.Phase != Active {
		return false
	}
	sight := m.relative(m.Position, truth.Position)
	reach := sight.Length()
	return reach <= Terminal && sight.Scale(1/math.Max(reach, 1)).Dot(forward) >= Gimbal && !Notched(m.Environment, m.Position, truth.Position, truth.Velocity)
}

func (m *Model) relative(from flight.Vec3, to flight.Vec3) flight.Vec3 {
	return to.Subtract(from)
}

// Held reports whether the round is flying on a chaff cloud it took.
func (m *Model) Held() bool { return m.held > 0 }

// Searching reports whether the round still hunts with nothing in view: a
// VISUAL shot its seeker has not yet taken anything for, nor a datalink.
func (m *Model) Searching() bool { return m.searching }

// cone is the cosine of the cone about its flight path in which the seeker
// takes a jet: the Field circle while a Boresight round hunts, else its Gimbal.
func (m *Model) cone() float64 {
	if m.Boresight && m.searching {
		return Field
	}
	return Gimbal
}

// Sees reports whether the seeker would take a jet in truth's state now, in
// the round's environment's frame, whatever frame that is: active, its
// battery live and not on a cloud, the jet inside Activation and its cone,
// and out of the clutter notch - the rule its step acquires by. A caller with
// several jets hands a Boresight round (#307) one it sees.
func (m *Model) Sees(truth Target) bool {
	if m.Phase != Active || m.held > 0 || m.Life <= 0 {
		return false
	}
	sight := m.relative(m.Position, truth.Position)
	reach := sight.Length()
	if reach > Activation {
		return false
	}
	air := m.Velocity.Subtract(m.Wind())
	return sight.Dot(air) >= m.cone()*math.Max(reach, 1)*math.Max(air.Length(), 1) && !Notched(m.Environment, m.Position, truth.Position, truth.Velocity)
}

// Range is the distance to the current estimate.
func (m *Model) Range() float64 { return m.relative(m.Position, m.Estimate).Length() }

// Wind is the air's own velocity where the round is now.
func (m *Model) Wind() flight.Vec3 {
	return flight.Wind(m.Position, m.Clock+m.Time, m.Environment)
}

// Mach is the round's speed through the air over the speed of sound there.
func (m *Model) Mach() float64 {
	sound := flight.Atmosphere(m.Environment.Theatre().Altitude(m.Position), m.Environment).Sound
	return m.Velocity.Subtract(m.Wind()).Length() / sound
}

// Step advances the round by dt seconds. support is a fresh datalink estimate
// (nil when unsupported); truth is the target's actual state. Returns false
// once the round is spent; the fuse is the caller's, via Fused. The step is
// flown level under the round (lay); the caller's targets are not touched.
func (m *Model) Step(dt float64, support *Target, truth *Target) bool {
	if m.Life <= 0 {
		return false
	}
	var feed, seen *Target
	if support != nil {
		copied := *support
		feed = &copied
	}
	if truth != nil {
		copied := *truth
		seen = &copied
	}
	frame := m.Environment.Frame
	out := m.lay(feed, seen)
	alive := m.step(dt, feed, seen)
	m.unlay(out, frame)
	return alive
}

// step is Step worked level under the round.
func (m *Model) step(dt float64, support *Target, truth *Target) bool {
	m.Time += dt
	m.Life -= dt

	// A deceived seeker takes no datalink or truth correction until the hold
	// releases. A timeout returns it to its basket; reaching the cloud is an
	// overshoot with no recovery - without it the round orbits and re-attacks.
	if m.held > 0 {
		m.held -= dt
		if m.Range() < 150 {
			m.held = 0
			m.loosen("chaff")
		}
	}

	// Datalink: a fresh estimate replaces the coasted one; otherwise the
	// prediction flies on under its own remembered velocity. A round hunting
	// its boresight (#307) was fired after no track, so no datalink speaks to
	// it until its own seeker has taken a jet.
	if m.Boresight && m.searching {
		support = nil
	}
	if support != nil && m.Phase <= Active && m.held <= 0 {
		m.Estimate = support.Position
		m.Drift = support.Velocity
		m.Stale = 0
	} else {
		m.Estimate = m.Estimate.Add(m.Drift.Scale(dt))
		m.Stale += dt
	}
	if m.searching {
		if support != nil {
			m.searching = false // a datalink took it up: it flies the estimate it is handed
		} else {
			// The search line: the line it left the rail on, standing in the
			// air (its point drifts with the wind, above), flown at a seeker's
			// reach ahead of the round's place along it. Laid ahead of the
			// round itself, the point sagged with it and the round sank 11 m/s
			// for its whole flight; held on the line, the round climbs back.
			on := m.Estimate.Add(m.line.Scale(m.Position.Subtract(m.Estimate).Dot(m.line)))
			m.Estimate, m.Drift, m.Stale = on.Add(m.line.Scale(Activation)), m.Wind(), 0
		}
	}

	// Phase transitions. The seeker turns on at the activation range against
	// the ESTIMATE — a coasted estimate still schedules activation, which is
	// how a shot survives a dropped track. It holds the target (Pitbull)
	// once the truth sits inside the look cone at seeker range.
	//
	// The round flies through the air, and the air moves: its speed, the axis
	// it points along, its drag and its lift are the air's, and the wind
	// carries it as it carries the target. Over the ground they would make a
	// shot downwind come up short and one upwind reach further.
	wind := m.Wind()
	speed := m.Velocity.Subtract(wind).Length()
	if speed < 1 {
		speed = 1
	}
	forward := m.Velocity.Subtract(wind).Scale(1 / speed)

	// HOME-ON-JAM (#31): the beacon overrides the chaff hold, the notch and
	// the datalink, but gives angle only - pursuit, no lead, no loft. The
	// toggle stays live for the whole flight, until the seeker can take the
	// jet itself: inside its terminal range it burns through the jamming as
	// the fighter's radar does inside burnthrough, and its own track guides
	// far tighter than the angle (#246). Flown on the angle all the way in,
	// a round passed a jet turning in the endgame at 22-58 m, outside the
	// fuse, every time. Where the seeker cannot take him - in the notch, or
	// outside its cone - the angle still guides, so the beam and the chaff
	// stay no defence against a round homing on a jammer.
	if m.Beacon && truth != nil {
		m.held = 0
	}
	if m.Beacon && truth != nil && !m.burns(truth, forward) {
		sight := m.relative(m.Position, truth.Position)
		reach := sight.Length()
		unit := sight.Scale(1 / math.Max(reach, 1))
		// Bearing-only PN: the strobe gives an angle RATE, so the round still leads
		// the turn; without range or closing velocity it cannot compute a
		// lead-collision point or a loft. Pure pursuit loses a crossing defender.
		command := unit.Subtract(forward.Scale(unit.Dot(forward))).Scale(speed / steering)
		if m.sight.Length() > 0.5 {
			rate := unit.Subtract(m.sight).Scale(1 / dt)
			rate = rate.Subtract(unit.Scale(rate.Dot(unit)))
			command = command.Add(rate.Scale(3 * speed))
		}
		m.Estimate = truth.Position
		m.Drift = truth.Velocity
		m.Stale = 0
		m.searching = false
		m.sight = unit // also keeps the PN state fresh so a beacon-drop hands over cleanly
		// Homing on a jam is listening, not transmitting: the seeker turns its
		// own radar on only inside the reach it has against a quiet target, as
		// the schedule turns on a datalinked one, and a ballistic round
		// recovers there through the beacon. Farther out the round stays in
		// midcourse, so the jam stopping hands it back to its datalink, and
		// nothing that reads the phase (the target's warning receiver, the
		// shooter's support) takes it for an active seeker.
		if (m.Phase == Midcourse || m.Phase == Loose) && reach <= Activation {
			m.Phase, m.Reason = Active, ""
		}
		return m.integrate(dt, command, speed, forward)
	}
	if m.Phase == Midcourse && m.Range() <= Activation {
		m.Phase = Active
	}
	// An ACTIVE round arriving at a STALE estimate has flown through a point
	// nothing occupies and cannot look behind its gimbal. Without this it orbits
	// the stale point; a fresh estimate is real and fuses on proximity.
	if m.Phase == Active && m.Stale > 1 && m.Range() < 150 {
		m.loosen("stale")
	}
	if m.Phase == Active && truth != nil && m.held <= 0 {
		sight := m.relative(m.Position, truth.Position)
		reach := sight.Length()
		unit := sight.Scale(1 / math.Max(reach, 1))
		// Acquisition respects the clutter notch: a searching seeker cannot pick up a
		// near-zero radial velocity return against the sea. An established Pitbull
		// track holds through the notch, so beaming alone never breaks a lock.
		if reach <= Activation && unit.Dot(forward) >= m.cone() && !Notched(m.Environment, m.Position, truth.Position, truth.Velocity) {
			// HUSKY: the seeker sees the target and becomes the estimate's
			// source — datalink no longer matters. PITBULL at terminal range.
			m.Estimate = truth.Position
			m.Drift = truth.Velocity
			m.Stale = 0
			m.searching = false
			if reach <= Terminal {
				m.Phase = Pitbull
				m.sight = unit
			}
		}
	}

	// Guidance: the commanded lateral acceleration.
	var command flight.Vec3
	switch m.Phase {
	case Pitbull:
		if truth == nil {
			m.loosen("lost")
			break
		}
		sight := m.relative(m.Position, truth.Position)
		reach := sight.Length()
		unit := sight.Scale(1 / math.Max(reach, 1))
		if unit.Dot(forward) < Gimbal {
			m.loosen("gimbal") // the target beat the look cone: ballistic
			break
		}
		// Augmented proportional navigation, N=4. Plain PN leaves a steady miss
		// against a turning target; feeding the target's own lateral acceleration
		// forward at half the navigation gain is the textbook correction.
		closing := truth.Velocity.Subtract(m.Velocity).Dot(unit) * -1
		if closing < 0 {
			closing = 0
		}
		rate := unit.Subtract(m.sight).Scale(1 / dt)
		m.sight = unit
		gain := 4 * math.Max(closing, speed*0.3)
		command = rate.Scale(gain)
		// Estimate the target's acceleration over the time the sample actually spans:
		// the caller may hand the same truth to several slices, and dividing by a
		// slice would inflate it and fly the round on noise.
		m.since += dt
		if !m.seen {
			m.moved, m.seen, m.since = truth.Velocity, true, 0
		} else if change := truth.Velocity.Subtract(m.moved); change.Length() > 1e-6 && m.since > 1e-6 {
			sample := change.Scale(1 / m.since)
			if pull := sample.Length(); pull > 9*9.80665 {
				sample = sample.Scale(9 * 9.80665 / pull)
			}
			m.accel = m.accel.Scale(0.5).Add(sample.Scale(0.5))
			m.moved, m.since = truth.Velocity, 0
		}
		lateral := m.accel.Subtract(unit.Scale(m.accel.Dot(unit))) // only the part that bends the target's path
		command = command.Add(lateral.Scale(2))                    // N/2
	case Midcourse, Active:
		// Command inertial: fly a lead collision against the estimate — two
		// fixed-point passes on time-to-go — with the loft's climb bias
		// while far out. This is what makes the shooter's crank work: the
		// round needs no line of sight, only the datalinked prediction.
		sight := m.relative(m.Position, m.Estimate)
		reach := sight.Length()
		predicted := m.Estimate
		drift := m.Drift.Subtract(wind) // the estimate's motion through the air the round flies in: the collision is the same in it
		for i := 0; i < 2; i++ {
			togo := m.relative(m.Position, predicted).Length() / speed
			predicted = m.Estimate.Add(drift.Scale(togo))
		}
		desired := m.relative(m.Position, predicted).Normalize()
		if m.Loft && m.Phase == Midcourse {
			// The energy-buying climb: full angle far out, fading to level
			// by the activation gate, applied above the line of sight and
			// capped at the flight-path ceiling.
			angle := loft * math.Min(1, math.Max(0, (reach-fade)/(full-fade)))
			flat := math.Hypot(desired.X, desired.Z)
			if angle > 0 && flat > 1e-6 {
				pitch := math.Min(math.Atan2(desired.Y, flat)+angle, climb)
				desired = flight.Vec3{X: desired.X / flat * math.Cos(pitch), Y: math.Sin(pitch), Z: desired.Z / flat * math.Cos(pitch)}
			}
		}
		// Steer the velocity vector toward the desired direction.
		across := desired.Subtract(forward.Scale(desired.Dot(forward)))
		command = across.Scale(speed / steering)
	case Loose:
		// Ballistic: gravity and drag only.
	}

	return m.integrate(dt, command, speed, forward)
}

// integrate applies one slice of physics for a commanded lateral
// acceleration: the shared tail of every guidance mode, including the
// home-on-jam pursuit that bypasses the phase machine entirely. speed and
// forward are the round's through the air.
func (m *Model) integrate(dt float64, command flight.Vec3, speed float64, forward flight.Vec3) bool {
	// The lateral channel, capped by structure and by what the air gives.
	local := flight.Atmosphere(m.Position.Y, m.Environment)
	density, sound := local.Density, local.Sound
	dynamic := 0.5 * density * speed * speed
	mass := Mass - Propellant + m.Fuel
	ceiling := Ceiling(speed, m.Position.Y, mass, m.Environment)
	lateral := command.Subtract(forward.Scale(command.Dot(forward))) // guidance never commands along the axis
	demand := lateral.Length()
	if demand > ceiling {
		lateral = lateral.Scale(ceiling / demand)
		demand = ceiling
	}

	// The axial channel: thrust while the motor burns, parasite drag off the
	// Mach table (the plume fills the base while burning), induced drag
	// charged for every newton of turning.
	axial := 0.0
	if m.Fuel > 0 {
		axial += Thrust / mass
		m.Fuel = math.Max(0, m.Fuel-Propellant/Burn*dt)
	}
	mach := speed / sound
	parasite := drag(mach) * dynamic * Reference
	if m.Fuel > 0 {
		parasite *= 0.85
	}
	induced := 0.0
	if dynamic > 1 {
		induced = (demand * mass) * (demand * mass) / (dynamic * Induced)
	}
	axial -= (parasite + induced) / mass

	acceleration := forward.Scale(axial).Add(lateral).Add(flight.Vec3{Y: -9.80665})
	m.Velocity = m.Velocity.Add(acceleration.Scale(dt))
	m.Position = m.Position.Add(m.Velocity.Scale(dt))
	return true
}

// coast flies a spent round one step (#302): its battery is gone, and the
// seeker, the fins and the fuse with it. It falls through the air under drag
// and gravity, Loose, its life counting on below zero, until its caller finds
// it in the sea. Before, the round vanished where its battery ran out.
func (m *Model) coast(dt float64) {
	frame := m.Environment.Frame
	out := m.lay()
	m.Time += dt
	m.Life -= dt
	if m.Phase != Loose {
		m.loosen("battery")
	}
	through := m.Velocity.Subtract(m.Wind())
	speed := math.Max(through.Length(), 1)
	m.integrate(dt, flight.Vec3{}, speed, through.Scale(1/speed))
	m.unlay(out, frame)
}

// Slice is the round's integration stride: every caller's dt is diced into
// slices no longer than this. At Mach 2.5 a 60 Hz guidance step jumps 17 m
// between corrections and the terminal miss grows to tens of metres.
const Slice = 1.0 / 240

// Advance steps the round across dt at the fixed Slice, checking the fuse on
// each slice (a burst is a sub-frame event: sampling only the frame boundary
// walks straight through the envelope). Returns whether the round lives on,
// whether the warhead fired, and where it burst. A round whose battery has run
// out lives on, coasting (#302): its caller ends it where it meets the sea.
func (m *Model) Advance(dt float64, support *Target, truth *Target) (bool, bool, flight.Vec3) {
	// The caller samples the world once per frame, so each slice must fly the
	// target and the datalink estimate along their own velocity: at 700 m/s
	// closure a 20 Hz frame leaves the truth 35 m stale.
	var moving, feed *Target
	if truth != nil && m.Boresight && m.searching && !m.Sees(*truth) {
		truth = nil // a round hunting its boresight (#307) knows no jet it has not seen: neither its seeker nor its fuse acts on one outside the circle
	}
	if truth != nil {
		copied := *truth
		moving = &copied
	}
	if support != nil {
		copied := *support
		feed = &copied
	}
	alive := true
	for left := dt; left > 1e-9 && alive; {
		step := math.Min(Slice, left)
		left -= step
		if m.Life <= 0 {
			m.coast(step) // spent: no seeker, no fins, no fuse
			continue
		}
		alive = m.Step(step, feed, moving)
		if moving != nil {
			// The target to the slice's end before the fuse reads it: the fuse
			// rewinds both across the slice from where they are at its end.
			moving.Position = moving.Position.Add(moving.Velocity.Scale(step))
			if fired, burst := m.Fused(step, *moving); fired {
				return alive, true, burst
			}
		}
		if feed != nil {
			feed.Position = feed.Position.Add(feed.Velocity.Scale(step))
		}
	}
	return alive, false, flight.Vec3{}
}

// Fused reports whether the proximity fuse fires over the step just taken, and
// where. It solves the CLOSEST APPROACH within the step: at Mach 2.5 the round
// crosses 40 m per frame and a sampled range walks through the envelope.
//
// Inside Fuse it is armed, and it fires at the closest approach: in the step
// where the range stops closing. Firing on entry burst every round at the
// trigger radius, 15-20 m out, beyond the 16.8 m the warhead's fragments reach:
// sixty undefended targets took fifty-six fusings and not one kill.
func (m *Model) Fused(dt float64, truth Target) (bool, flight.Vec3) {
	if m.Time < Arming {
		return false, flight.Vec3{}
	}
	relative := m.relative(m.Position, truth.Position)
	closing := truth.Velocity.Subtract(m.Velocity)
	// Rewind to the step's start and walk forward to the minimum of the
	// separation: the pair moved linearly across it.
	back := relative.Subtract(closing.Scale(dt))
	square := closing.Dot(closing)
	at := 0.0
	if square > 1e-9 {
		at = math.Max(0, math.Min(dt, -back.Dot(closing)/square))
	}
	nearest := back.Add(closing.Scale(at))
	if miss := nearest.Length(); miss < m.Least || m.Least == 0 {
		m.Least = miss // the flight's closest approach: the endgame's own report card
	}
	if nearest.Length() > Fuse || at >= dt {
		return false, flight.Vec3{} // outside, or still closing at the step's end
	}
	// The burst: the round's own position at that instant, and the target's.
	m.Struck = truth.Position.Subtract(truth.Velocity.Scale(dt - at))
	return true, m.Position.Subtract(m.Velocity.Scale(dt - at))
}

// Ceiling is the lateral acceleration available at a state: the structural
// limit, or what the air gives through the lift area — whichever runs out
// first. This collapse with falling speed IS range-dependent escapability. The
// air is the flight core's, in the environment's weather, as every jet and
// every other weapon reads it.
func Ceiling(speed float64, altitude float64, mass float64, environment flight.Environment) float64 {
	density := flight.Atmosphere(altitude, environment).Density
	return math.Min(Structure, Lift*0.5*density*speed*speed/mass)
}

// Guidance shaping. steering is the velocity-steering time constant; the
// loft climbs at up to `loft` radians above the line of sight (never past
// the `climb` flight-path ceiling), fading between `full` and `fade` metres
// of range-to-go. Tuned against the acceptance gates, not hand-shaped.
const (
	steering = 1.2
	loft     = 28 * math.Pi / 180
	climb    = 45 * math.Pi / 180
	full     = 20000.0
	fade     = 12000.0
)

// drag is the Cd(Mach) table paired with the 0.4 m² reference: the classic
// transonic story — low subsonic, a sharp peak at the sound barrier, a slow
// supersonic decay — matching the CFD's shape and the record's ranges.
func drag(mach float64) float64 {
	points := [...][2]float64{{0, 0.016}, {0.85, 0.016}, {1.0, 0.045}, {1.5, 0.036}, {2.0, 0.030}, {3.0, 0.025}, {4.0, 0.022}, {6.0, 0.020}}
	if mach <= points[0][0] {
		return points[0][1]
	}
	for i := 1; i < len(points); i++ {
		if mach <= points[i][0] {
			a, b := points[i-1], points[i]
			t := (mach - a[0]) / (b[0] - a[0])
			return a[1] + t*(b[1]-a[1])
		}
	}
	return points[len(points)-1][1]
}
