// Mochi world: Rigid body
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

// Newton–Euler six-degree-of-freedom dynamics with the full inertia tensor
// (including the roll–yaw cross-term — Mat3[0][1] in our y-up frame), RK4
// integration at the fixed timestep, quaternion attitude kinematics, and
// mass properties recomputed from fuel each step.

package flight

import (
	"math"
)

// Model binds the immutable airframe, environment, and world geometry to a
// mutable State and steps it. One Model per aircraft; prediction rewind is
// an assignment to State.
type Model struct {
	Airframe    *Airframe
	Environment Environment
	World       World
	State       State
	Direct      bool    // no augmentation: stick drives surfaces (validation)
	Gravity     float64 // m/s²; New sets standard, tests may zero it
	Interval    float64 // seconds each Step advances; zero is Dt. Single player's time compression alone lengthens it, to as much as 1/60 s, and every rate in the model follows it

	// FCS law memory - unencoded, NOT part of the snapshot: a restore re-derives
	// it on the next step, and the client core is a corrected predictor, so one
	// re-derivation inside the hysteresis band is harmless.
	pa       bool
	fast     bool // above the ~240 KCAS AUTO-mode switch, with hysteresis
	lawInit  bool
	halfleg  bool    // takeoff flap HALF latched on deck, held through the clean-up climb whatever the gear handle does (#44 regression: droop halved at gear-up), standing down once airborne with the switch at HALF or FULL
	launch   bool    // the catapult takeoff trim is set: from the stroke until the wheels leave the deck
	flyaway  bool    // airborne off a catapult shot: the PA law holds the trimmed reference alpha until the law changes or the wheels touch
	path     float64 // PA flight-path hold datum, rad: the stick-free auto-trim past the approach band
	settle   float64 // s left of the path hold's full push authority after the gear or flaps last moved
	drift    float64 // the path hold's integrated error, rad of alpha: the steady offset proportional alone left as a climb
	launder  float64
	spin     float64 // the direction the spin recovery display asks the stick for this step: -1 left, +1 right, 0 no display (NATOPS 2.8.2.6.2)
	reverted bool    // the last step flew MECH ON
	mismatch float64 // MECH ON: the stabilator's remaining offset from the mechanical command, rad, fading out

	// PA level-flight datum secant (#86) - unencoded like the law memory: the
	// scratch model exists because Evaluate composes its own state and must
	// never run on the flying one.
	static   *Model
	cruise   *Model // Cruise's scratch model, for the same reason: its trim solve composes its own state
	book     *Model // Power's scratch model, for the same reason: Approach composes its own state
	fitAlpha float64
	fitClock float64
	rolling  float64 // ground-gains hold, s: weight-on-wheels keyed the law directly and a strut bounce flickered it mid-rollout (#86)

	// Deployable and store memory - unencoded for the same reason: the slews
	// re-derive within seconds and the mask is re-asserted by its owner.
	probe    float64    // refuelling probe extension 0..1 (~5 s hydraulic stroke)
	arrestor float64    // arrestor hook extension 0..1 (~2 s swing); named for the carrier hook() method
	skip     float64    // hook-bounce time remaining, s: a flat arrival skips the hook over the wires
	scrape   bool       // the hook tip was on the deck last step (the bounce triggers on FIRST contact)
	starved  float64    // accumulated zero/negative-g time, s: the oil and boost pickups uncover (NATOPS ten-second limit)
	stores   uint64     // attached-point bitmask (bit i = Airframe.Points[i]); New arms the airframe's Default
	fitting  Fitting    // the store each point carries (Fit)
	fitted   []Carriage // that store as it hangs on its point, by point; zero where there is none
	fits     uint64     // the points that carry a store: no other bit can attach

	// Wake is the pieces of other aircraft's wakes - and of this one's own,
	// once it is old enough - that the host hands the model through Meet
	// (Wakes.Near), in the chart. Empty flies clean air.
	Wake []Vortex
	met  float64  // State.Time when the host handed over Wake: each piece is moved on with its air from here
	held []Vortex // the wake as the air has carried it to this step

	// place carries the frame the model is working in to the chart, where the map,
	// the carrier, the wakes and the weather are fixed: during a step the
	// tangent frame under the jet, between steps the environment's frame.
	place    Rigid
	stepping bool // inside Step, working level under the jet

	// What each element's geometry fixes for good, which the aero loop would
	// otherwise recompute for every element at every substep: built by
	// prepare for the airframe flown, and again if it is swapped.
	constants []constant
	prepared  *Airframe

	// Per-step caches:
	mass    float64
	center  Vec3 // combined CG, body, from datum
	inertia Mat3 // about the combined CG
	inverse Mat3
	gust    Vec3      // wind at the pre-step position (frozen per step), the wake's swirl included; the environment's frame between steps
	swirl   Vec3      // the air the wake induces at the CG this step, m/s (part of gust), in the same frame as gust
	swirls  []Vec3    // per element, what the wake induces there beyond the swirl at the CG: body m/s, frozen per step
	near    []Vortex  // the wake's pieces close enough to reach some element this step
	lift    []float64 // pass-one surface lift coefficients
	base    []int     // per-surface offset into the flattened element index (damage addressing)
	first   bool      // capture flag: record normal on the k1 stage only
}

// New builds a model at rest at the origin. Airframes declare at most four
// engines — the encoded state carries four fixed slots; gang a larger count
// into pods (a B-52's eight engines are four pods of two).
func New(airframe *Airframe, environment Environment, world World) *Model {
	if len(airframe.Engines) > len((&State{}).Engine) {
		panic("flight: airframe " + airframe.Name + " declares more than four engines — gang them into pods")
	}
	if len(airframe.Points) > Attachments {
		panic("flight: airframe " + airframe.Name + " declares more points than the attach mask can carry")
	}
	bare, mask, refused := airframe.Loading(airframe.Default...)
	if refused != "" {
		panic("flight: airframe " + airframe.Name + " cannot fit its default store " + refused)
	}
	m := &Model{Airframe: airframe, Environment: environment, World: world, Gravity: gravity, place: environment.Placement()}
	m.State.Attitude = Quat{W: 1}
	m.State.Gear = GearState{Extension: 1, Catapult: -1, Stroke: -1, Wire: -1, Contact: -1}
	m.mount(bare)
	m.stores = mask // the airframe's bare configuration; the mask owner fits and asserts the flown loadout (fa18c: wingtips)
	m.State.Fuel = airframe.Mass.Fuel
	m.lift = make([]float64, len(airframe.Surfaces))
	m.base = make([]int, len(airframe.Surfaces))
	total := 0
	for si := range airframe.Surfaces {
		m.base[si] = total
		total += len(airframe.Surfaces[si].Elements)
	}
	if total > Elements {
		panic("flight: airframe " + airframe.Name + " declares more elements than the encoded damage budget")
	}
	return m
}

// Attached reports the attached-point bitmask (bit i = Airframe.Points[i]).
// battle reads it to know which rounds are still on the rails.
func (m *Model) Attached() uint64 { return m.stores }

// Fitted reports the store each point carries.
func (m *Model) Fitted() Fitting { return append(Fitting(nil), m.fitting...) }

// Carrying is the store a point carries, -1 for none.
func (m *Model) Carrying(point int) int { return m.fitting.Of(point) }

// Fit sets the store each point carries: a fixture fits only a fixture
// point, and a store that does not fit leaves its point empty. A point whose
// store changes while it is attached departs first, as Stores takes a store
// off; Stores attaches what Fit placed. Re-fitting the same stores changes
// nothing.
func (m *Model) Fit(fitting Fitting) {
	var changed uint64
	for i := range m.Airframe.Points {
		if fitting.Of(i) != m.fitting.Of(i) {
			changed |= 1 << uint(i)
		}
	}
	m.Stores(m.stores &^ changed)
	m.mount(fitting)
}

// carry gives a scratch model the stores another flies: its fitting and its
// mask, re-mounted only when the fitting differs, so a trim asked every frame
// does not allocate.
func (m *Model) carry(of *Model) {
	same := len(m.fitting) == len(of.fitting)
	for i := 0; same && i < len(of.fitting); i++ {
		same = m.fitting[i] == of.fitting[i]
	}
	if !same {
		m.mount(of.fitting)
	}
	m.stores = of.stores
}

// mount records a fitting and each point's store as it hangs there.
func (m *Model) mount(fitting Fitting) {
	a := m.Airframe
	m.fitting = make(Fitting, len(a.Points))
	m.fitted = make([]Carriage, len(a.Points))
	m.fits = 0
	for i := range a.Points {
		store := fitting.Of(i)
		if store < 0 || store >= len(a.Stores) || a.Stores[store].Fixture != a.Points[i].Fixture {
			m.fitting[i] = -1
			continue
		}
		m.fitting[i] = store
		m.fitted[i] = a.Carriage(i, store)
		m.fits |= 1 << uint(i)
	}
}

// Stores sets the attached-point bitmask (bit i = Airframe.Points[i]); a
// point that carries no store does not attach. A fuel-bearing store arriving
// comes full; one departing takes its group's proportional share of
// State.External - exact, because a group's tanks drain in step.
// Re-asserting an unchanged mask is a no-op.
func (m *Model) Stores(mask uint64) {
	mask &= m.fits
	if mask != m.stores {
		before, after := m.capacity(m.stores), m.capacity(mask)
		fill := Tanks{}
		if before.Wing > 0 {
			fill.Wing = m.State.External.Wing / before.Wing
		}
		if before.Centre > 0 {
			fill.Centre = m.State.External.Centre / before.Centre
		}
		for i := range m.fitted {
			entry := &m.fitted[i]
			if entry.Fuel <= 0 {
				continue
			}
			group, share := &m.State.External.Wing, fill.Wing
			if entry.centreline() {
				group, share = &m.State.External.Centre, fill.Centre
			}
			if mask&(1<<uint(i)) != 0 && m.stores&(1<<uint(i)) == 0 {
				*group += entry.Fuel // a fresh tank mounts full
			} else if mask&(1<<uint(i)) == 0 && m.stores&(1<<uint(i)) != 0 {
				*group -= entry.Fuel * share // a departing tank leaves with its share
			}
		}
		// float dust, and the invariant the fuel system assumes
		m.State.External.Wing = math.Min(math.Max(m.State.External.Wing, 0), after.Wing)
		m.State.External.Centre = math.Min(math.Max(m.State.External.Centre, 0), after.Centre)
	}
	m.stores = mask
}

// centreline reports a store on the aircraft's centreline: its fuel, if it
// carries any, is the CTR group's of the EXT TANKS switches, and every other
// tank's is the WING group's (NATOPS 2.2.4.1).
func (s *Carriage) centreline() bool { return math.Abs(s.Position.Z) < 0.1 }

// capacity is the usable fuel the tanks attached under mask hold, by group.
func (m *Model) capacity(mask uint64) Tanks {
	var t Tanks
	for i := range m.fitted {
		entry := &m.fitted[i]
		if entry.Fuel <= 0 || mask&(1<<uint(i)) == 0 {
			continue
		}
		if entry.centreline() {
			t.Centre += entry.Fuel
		} else {
			t.Wing += entry.Fuel
		}
	}
	return t
}

// share is the fuel one attached tank holds: its group drains in step, so each
// tank carries the group's fill of its own capacity.
func (m *Model) share(store *Carriage, held Tanks) float64 {
	if store.centreline() {
		if held.Centre > 0 {
			return m.State.External.Centre * store.Fuel / held.Centre
		}
		return 0
	}
	if held.Wing > 0 {
		return m.State.External.Wing * store.Fuel / held.Wing
	}
	return 0
}

// Mass is the current flown mass, kilograms: structure less shed damage,
// internal and external fuel, and every attached store — the number weigh()
// maintains each step. Zero before the first step; callers needing a value
// pre-flight fall back to the empty-plus-fuel approximation.
func (m *Model) Mass() float64 { return m.mass }

// Stride is the seconds each Step advances: the Interval a host set, or Dt.
func (m *Model) Stride() float64 {
	if m.Interval > 0 {
		return m.Interval
	}
	return Dt
}

func (m *Model) Step(in Inputs) {
	// Deployable slews: the probe's ~5 s hydraulic stroke and the hook's ~2 s
	// swing, feeding the flat-plate drag in aero.
	if in.Probe {
		m.probe = math.Min(1, m.probe+m.Stride()/5)
	} else {
		m.probe = math.Max(0, m.probe-m.Stride()/5)
	}
	if in.Hook {
		m.arrestor = math.Min(1, m.arrestor+m.Stride()/2)
	} else {
		m.arrestor = math.Max(0, m.arrestor-m.Stride()/2)
	}
	m.weigh()
	out := m.level()
	s := &m.State
	local := air(s.Position.Y, m.Environment)
	m.gust = field(m.place.Point(s.Position), s.Position.Y, s.Time, m.Environment, m.World.Carrier, m.place)
	m.stir()
	m.fcs(in, local)
	m.spool(in)
	m.events(in)
	m.integrate(in, local)
	m.burn(in)
	m.shake(local)
	m.unlevel(out)
	m.State.Time += m.Stride()
}

// level carries the state into the tangent frame under the jet, where a
// step works: gravity is straight down there, the sea is y = 0 to well
// under a millimetre across the airframe, and every law in this package
// holds as written. It returns the motion back to the environment's frame.
func (m *Model) level() Rigid {
	s := &m.State
	theatre := m.Environment.Theatre()
	_, under := theatre.Survey(s.Position)
	into := Between(theatre, under)
	out := into.Inverse()
	s.Position, s.Velocity, s.Attitude = into.Point(s.Position), into.Vector(s.Velocity), into.Attitude(s.Attitude)
	m.place, m.stepping = out.Then(m.Environment.Placement()), true
	return out
}

// unlevel carries the state, and the air it flew in, back to the
// environment's frame.
func (m *Model) unlevel(out Rigid) {
	s := &m.State
	s.Position, s.Velocity, s.Attitude = out.Point(s.Position), out.Vector(s.Velocity), out.Attitude(s.Attitude)
	m.gust, m.swirl = out.Vector(m.gust), out.Vector(m.swirl)
	m.place, m.stepping = m.Environment.Placement(), false
}

// Altitude is the jet's height above the sea, m.
func (m *Model) Altitude() float64 {
	if m.stepping {
		return m.State.Position.Y // a step works level under the jet
	}
	return m.Environment.Theatre().Altitude(m.State.Position)
}

// Up is the level up at the jet, in the frame its state is in.
func (m *Model) Up() Vec3 {
	if m.stepping {
		return Vec3{Y: 1}
	}
	return m.Environment.Theatre().Up(m.State.Position)
}

// Reframe moves the model into another frame: its state, the air it last
// flew in and the frame its environment names, so a host can work with it
// somewhere else on the earth and every accessor still reads true.
func (m *Model) Reframe(to Frame) {
	m.Carry(Between(m.Environment.Theatre(), to), to, Environment{Frame: to, Chart: m.Environment.Chart}.Placement())
}

// Carry is Reframe for a host moving many models from one frame into
// another, with the work they share done once: r is the motion from the
// frame the model is in to the frame to, and place the placement of the
// model's chart in to (Environment.Placement).
func (m *Model) Carry(r Rigid, to Frame, place Rigid) {
	s := &m.State
	s.Position, s.Velocity, s.Attitude = r.Point(s.Position), r.Vector(s.Velocity), r.Attitude(s.Attitude)
	m.gust, m.swirl = r.Vector(m.gust), r.Vector(m.swirl)
	m.Environment.Frame = to
	m.place = place
}

// Meet hands the model the wake pieces near it, as they stand now (Wakes.Near).
// A host meets once a tick and steps several times: each piece is moved on with
// the air it drifts in for the time flown since, so the substeps fly through
// the wake where the air has carried it rather than where it stood at the
// tick's start.
func (m *Model) Meet(wake []Vortex) {
	m.Wake, m.met = wake, m.State.Time
}

// stir adds the wake the host handed the model to this step's air: the swirl
// at the CG joins the gust, so alpha, sideslip, Mach and the engines all read
// it, and every element keeps what it meets beyond that, so a vortex under one
// wing and not the other rolls the jet.
func (m *Model) stir() {
	m.swirl = Vec3{}
	if len(m.Wake) == 0 {
		m.swirls = m.swirls[:0]
		return
	}
	s := &m.State
	wake := m.Wake
	if elapsed := s.Time - m.met; elapsed != 0 {
		m.held = m.held[:0]
		for _, v := range m.Wake {
			m.held = append(m.held, v.drifted(elapsed))
		}
		wake = m.held
	}
	m.swirl = Induced(s.Position, wake, m.place)
	m.gust = m.gust.Add(m.swirl)
	// A piece whose line passes further from the CG than its reach and the
	// airframe's own size tapers to nothing along the whole airframe, so the
	// elements are summed over the rest alone: the same air, for less work.
	extent := 0.0
	for si := range m.Airframe.Surfaces {
		for _, e := range m.Airframe.Surfaces[si].Elements {
			extent = math.Max(extent, e.Position.Subtract(m.center).Length())
		}
	}
	m.near = m.near[:0]
	for _, v := range wake {
		if v.distance(m.place.Point(s.Position)) < v.Reach+extent {
			m.near = append(m.near, v)
		}
	}
	m.swirls = m.swirls[:0]
	for si := range m.Airframe.Surfaces {
		for _, e := range m.Airframe.Surfaces[si].Elements {
			at := s.Position.Add(s.Attitude.Rotate(e.Position.Subtract(m.center)))
			m.swirls = append(m.swirls, s.Attitude.Unrotate(Induced(at, m.near, m.place).Subtract(m.swirl)))
		}
	}
}

// swirled is what the wake induces at element ei of surface si beyond the
// swirl at the CG, body frame: zero in clean air.
func (m *Model) swirled(si int, ei int) Vec3 {
	if k := m.base[si] + ei; k < len(m.swirls) {
		return m.swirls[k]
	}
	return Vec3{}
}

// shake grades the aerodynamic buffet: separated-flow roughness from moderate
// alpha, weighted by LEX loading and dynamic pressure. A cue channel for the
// client's camera - it feeds no force back into the model.
func (m *Model) shake(local Air) {
	body := m.State.Attitude.Unrotate(m.State.Velocity.Subtract(m.gust))
	speed := body.Length()
	if speed < 30 {
		m.State.Buffet = 0
		return
	}
	alpha := math.Abs(math.Atan2(-body.Y, body.X))
	onset := math.Pow(clamp((alpha-6*math.Pi/180)/(14*math.Pi/180), 0, 1), 1.2)
	pressure := 0.5 * local.Density * speed * speed
	felt := clamp(math.Sqrt(pressure/12000), 0.15, 1)
	m.State.Buffet = onset * (0.7 + 0.3*loading(alpha)) * felt
}

// Center is the centre of mass from the datum, body axes, metres: the point the
// state's Position is, in the airframe the jet is drawn in. A host draws the
// airframe from its datum, Position less the attitude's turn of this. It is
// weighed from the state now, so it holds before the first step and after a
// host replaces the state, and it changes nothing the step reads.
func (m *Model) Center() Vec3 {
	_, center, _, _ := m.balance()
	return center
}

// Rest is how the airframe stands at rest on level ground under its weight
// now: its datum's height over the ground, metres, and its pitch, radians nose
// up. Each strut is pushed in until together they carry the weight with no
// turn about the centre of mass: the nose leg carries the share its distance
// from the mains puts on it, the mains the rest, each in by its share over its
// stiffness. A host places a jet on the ground here, at the centre of mass the
// datum's place gives (Center), and it stands without falling or rocking.
// Held on a catapult's holdback, or standing where the crew would hook it up
// (slot), the engines' thrust against the holdback is a couple too: the
// holdback pulls at the nose leg's height as the power comes up (holdback),
// the engines push at theirs, and at military power that couple stands the
// mains up 2 cm as it moves weight onto the nose leg.
func (m *Model) Rest() (height, pitch float64) {
	g := &m.Airframe.Gear
	mains := (g.Left.Attach.X + g.Right.Attach.X) / 2
	if g.Nose.Stiffness <= 0 || g.Left.Stiffness <= 0 || g.Right.Stiffness <= 0 || g.Nose.Attach.X == mains {
		return 0, 0 // no undercarriage to stand on
	}
	mass, center, _, _ := m.balance()
	weight := mass * m.Gravity
	nose := (weight*(center.X-mains) - m.restrained(center)) / (g.Nose.Attach.X - mains)
	in := (weight - nose) / 2 * (1/g.Left.Stiffness + 1/g.Right.Stiffness) / 2 // the mains' mean compression
	low := (g.Left.Attach.Y + g.Right.Attach.Y) / 2
	// each contact at the depth its compression gives: height + y + x*pitch = -in
	pitch = (in - nose/g.Nose.Stiffness + low - g.Nose.Attach.Y) / (g.Nose.Attach.X - mains)
	return -in - low - mains*pitch, pitch
}

// restrained is the nose-up moment the holdback and the engines' thrust against it
// put on the airframe at rest, N m about any point (the two pull level and
// cancel: a couple), with its centre of mass at center; 0 unless the jet is
// held on a catapult or stands where it would be hooked up.
func (m *Model) restrained(center Vec3) float64 {
	s := &m.State
	if s.Gear.Catapult < 0 && (s.Gear.Stroke <= -2 || s.Gear.Extension < 0.95 || m.slot(s) < 0) {
		return 0
	}
	if s.Gear.Catapult >= 0 && s.Gear.Stroke >= 0 {
		return 0 // fired: the shuttle tows, nothing holds
	}
	local := air(s.Position.Y, m.Environment)
	power := clamp((s.Engine[0].Spool-0.2)/0.5, 0, 1)
	hold := (m.Airframe.Gear.Nose.Attach.Y - center.Y) * power // the holdback's height over the centre (holdback)
	couple := 0.0
	for i := range m.Airframe.Engines {
		couple += m.thrust(s, local, i) * (hold - (m.Airframe.Engines[i].Position.Y - center.Y))
	}
	return couple
}

// balance is the flown mass and its centre (Center), with the empty
// structure's mass and the external tanks' holding that weigh() goes on with.
// External fuel rides at the attached tanks, each group's split over its
// tanks by capacity: a group's tanks drain in step.
func (m *Model) balance() (mass float64, center Vec3, empty float64, held Tanks) {
	a := m.Airframe
	fuel := m.State.Fuel
	empty = math.Max(a.Mass.Empty*0.7, a.Mass.Empty-m.State.Damage.Loss) // shed structure leaves; the floor keeps the model sane
	held = m.capacity(m.stores)
	mass = empty + fuel
	moment := a.Center.Scale(empty).Add(a.Tank.Scale(fuel))
	for i := range m.fitted {
		if m.stores&(1<<uint(i)) == 0 {
			continue // fired or jettisoned: the station's mass left with the store
		}
		store := &m.fitted[i]
		carried := store.Mass
		if store.Fuel > 0 {
			carried += m.share(store, held)
		}
		mass += carried
		moment = moment.Add(store.Position.Scale(carried))
	}
	return mass, moment.Scale(1 / mass).Add(m.State.Damage.Shift), empty, held
}

// weigh caches mass, combined CG (balance), and the inertia tensor (and
// inverse) for the step.
func (m *Model) weigh() {
	a := m.Airframe
	fuel := m.State.Fuel
	var empty float64
	var held Tanks
	m.mass, m.center, empty, held = m.balance()
	// Parallel-axis: empty tensor is about the empty CG; move every mass to
	// the combined CG. The empty tensor is deliberately NOT reduced with
	// Loss — a conservative, documented approximation.
	tensor := a.Inertia.Add(parallel(a.Center.Subtract(m.center), empty))
	tensor = tensor.Add(parallel(a.Tank.Subtract(m.center), fuel))
	for i := range m.fitted {
		if m.stores&(1<<uint(i)) != 0 {
			store := &m.fitted[i]
			carried := store.Mass
			if store.Fuel > 0 {
				carried += m.share(store, held)
			}
			tensor = tensor.Add(parallel(store.Position.Subtract(m.center), carried))
		}
	}
	m.inertia = tensor
	m.inverse = tensor.Inverse()
}

// parallel is the parallel-axis theorem term for a point mass at offset r.
func parallel(r Vec3, mass float64) Mat3 {
	d := r.Dot(r)
	return Mat3{
		{mass * (d - r.X*r.X), -mass * r.X * r.Y, -mass * r.X * r.Z},
		{-mass * r.Y * r.X, mass * (d - r.Y*r.Y), -mass * r.Y * r.Z},
		{-mass * r.Z * r.X, -mass * r.Z * r.Y, mass * (d - r.Z*r.Z)},
	}
}

// motion is the integrated subset of State.
type motion struct {
	position Vec3
	velocity Vec3
	attitude Quat
	omega    Vec3
}

// derivative evaluates the equations of motion at a trial motion state.
func (m *Model) derivative(at motion, in Inputs, local Air) (rate motion) {
	trial := m.State
	trial.Position, trial.Velocity, trial.Attitude, trial.Omega = at.position, at.velocity, at.attitude, at.omega
	total := m.forces(&trial, in, local)
	if m.first {
		m.first = false
		m.State.Fcs.Normal = total.Force.Y / (m.mass * gravity) // the g meter and C* sensor
	}
	rate.position = at.velocity
	rate.velocity = at.attitude.Rotate(total.Force).Scale(1 / m.mass).Add(Vec3{Y: -m.Gravity})
	coriolis := at.omega.Cross(m.inertia.Apply(at.omega))
	rate.omega = m.inverse.Apply(total.Moment.Subtract(coriolis))
	q := at.attitude.Derivative(at.omega)
	rate.attitude = q
	return rate
}

// integrate advances the 13 dynamic variables one stride by classic RK4, then
// renormalises the attitude once.
func (m *Model) integrate(in Inputs, local Air) {
	s := &m.State
	a := motion{s.Position, s.Velocity, s.Attitude, s.Omega}
	m.first = true
	h := m.Stride()
	k1 := m.derivative(a, in, local)
	k2 := m.derivative(advance(a, k1, h/2), in, local)
	k3 := m.derivative(advance(a, k2, h/2), in, local)
	k4 := m.derivative(advance(a, k3, h), in, local)
	s.Position = a.position.Add(combine(k1.position, k2.position, k3.position, k4.position, h))
	s.Velocity = a.velocity.Add(combine(k1.velocity, k2.velocity, k3.velocity, k4.velocity, h))
	s.Omega = a.omega.Add(combine(k1.omega, k2.omega, k3.omega, k4.omega, h))
	s.Attitude = Quat{
		W: a.attitude.W + blend(k1.attitude.W, k2.attitude.W, k3.attitude.W, k4.attitude.W, h),
		X: a.attitude.X + blend(k1.attitude.X, k2.attitude.X, k3.attitude.X, k4.attitude.X, h),
		Y: a.attitude.Y + blend(k1.attitude.Y, k2.attitude.Y, k3.attitude.Y, k4.attitude.Y, h),
		Z: a.attitude.Z + blend(k1.attitude.Z, k2.attitude.Z, k3.attitude.Z, k4.attitude.Z, h),
	}.Normalize()
}

func advance(a motion, k motion, dt float64) motion {
	return motion{
		position: a.position.Add(k.position.Scale(dt)),
		velocity: a.velocity.Add(k.velocity.Scale(dt)),
		attitude: Quat{a.attitude.W + k.attitude.W*dt, a.attitude.X + k.attitude.X*dt, a.attitude.Y + k.attitude.Y*dt, a.attitude.Z + k.attitude.Z*dt},
		omega:    a.omega.Add(k.omega.Scale(dt)),
	}
}

func combine(k1, k2, k3, k4 Vec3, h float64) Vec3 {
	return k1.Add(k2.Scale(2)).Add(k3.Scale(2)).Add(k4).Scale(h / 6)
}

func blend(k1, k2, k3, k4 float64, h float64) float64 {
	return (k1 + 2*k2 + 2*k3 + k4) * h / 6
}

func (m *Model) forces(s *State, in Inputs, local Air) Forces {
	total := Forces{}
	m.aero(s, &total, local)
	m.propulsion(s, &total, local)
	m.recoil(in, &total)
	m.contact(s, in, &total)
	m.stroke(s, &total)
	return total
}

// Forces is one accumulated evaluation, body frame, about the current CG.
type Forces struct {
	Force  Vec3
	Moment Vec3
}
