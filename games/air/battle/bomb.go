// Mochi world: Battle bombs
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package battle

import (
	"math"

	"world/games/air/flight"
)

// Ballistics is a bomb's free flight: its drag coefficient against Mach
// number, reckoned on its body's cross-section, what its carriage adds to it,
// its charge, and the case its burst breaks into fragments (burst.go).
type Ballistics struct {
	Drag      [][2]float64 // (Mach, drag coefficient), Mach rising; held flat beyond either end
	Lugs      float64      // the drag its suspension lugs multiply Drag's by: 1 where the table has them
	Retarded  [][2]float64 // as Drag, with its retarding tail open, lugs and all; none for a tail that cannot open
	Opening   float64      // s from a retarded release until its tail stands open, its drag rising through it
	Unfolding float64      // s from any release until its folded wings stand open; 0 for a store with none
	Seeker    bool         // a laser seeker fills its nose well: no DSU-33, so proximity fuzing senses nothing
	Charge    float64      // kg of explosive, for the burst
	Case      float64      // kg of steel case the burst throws as fragments
	Mott      float64      // kg, Mott's mass for the case's fragments: half their mean mass
}

// mk82 is the Mk 82 low-drag bomb's zero-incidence drag coefficient on its
// body's cross-section, clean: the database of DSTO-TR-0554 (DTIC ADA329921,
// 1997, table 6), smoothed from the Salisbury subsonic and Melbourne transonic
// tunnels.
var mk82 = [][2]float64{
	{0.40, 0.1499}, {0.50, 0.1508}, {0.60, 0.1504}, {0.70, 0.1509}, {0.80, 0.1498}, {0.85, 0.1506}, {0.90, 0.1529},
	{0.95, 0.1607}, {1.00, 0.1918}, {1.05, 0.3173}, {1.10, 0.3550}, {1.15, 0.3514}, {1.20, 0.3638},
}

// mk83 is the Mk 83 low-drag bomb's drag coefficient on its body's
// cross-section, with its fins and suspension lugs: NWL Report 1773 (DTIC
// AD325708, 1961, table 2), Aberdeen's fit to drops of the Mk 83 Mod 2 with its
// nose fuze plug at Edwards to Mach 1.5, and the Naval Ordnance Laboratory's
// tunnels beyond. The report gives the ballistic K_D (drag over air density,
// diameter squared and speed squared), 8/π of it the coefficient.
var mk83 = ballistic([][2]float64{
	{0.80, 0.0428}, {0.85, 0.0441}, {0.88, 0.0479}, {0.90, 0.0527}, {0.92, 0.0595}, {0.94, 0.0671}, {0.96, 0.0756},
	{0.98, 0.0852}, {1.00, 0.0958}, {1.02, 0.1074}, {1.04, 0.1193}, {1.06, 0.1263}, {1.08, 0.1290}, {1.10, 0.1307},
	{1.20, 0.1339}, {1.30, 0.1365}, {1.40, 0.1391}, {1.44, 0.1395}, {1.50, 0.1387}, {1.60, 0.1358}, {1.70, 0.1340},
})

// plate is a flat plate's drag coefficient square to the flow, on its own
// area: 1.17 for a square plate (Hoerner, Fluid-Dynamic Drag, 1965, p3-16), a
// little more for longer ones, an estimate for a retarding tail's blades.
const plate = 1.17

// opened is a retarding tail's drag open, on its body's cross-section: the
// shut table with its lugs, and its open blades' and struts' frontal area
// outside the case, area m², as flat plates, on a body radius m round.
func opened(table [][2]float64, lugs, area, radius float64) [][2]float64 {
	out := make([][2]float64, len(table))
	more := plate * area / (math.Pi * radius * radius)
	for k, row := range table {
		out[k] = [2]float64{row[0], row[1]*lugs + more}
	}
	return out
}

// ballistic turns a table of ballistic K_D against Mach into drag coefficients
// on the body's cross-section.
func ballistic(table [][2]float64) [][2]float64 {
	out := make([][2]float64, len(table))
	for k, row := range table {
		out[k] = [2]float64{row[0], row[1] * 8 / math.Pi}
	}
	return out
}

// Bombs is the free flight of each bomb a jet releases, by its catalogue kind;
// its mass and size are the catalogue's (flight.Store).
var Bombs = map[string]Ballistics{
	// The BLU-111 is the Mk 82's case, with 89 kg of PBXN-109 (the catalogue's
	// entry). The F/A-18 hangs it by D-lugs, which add about a quarter to the
	// clean bomb's drag in DSTO's aeroballistic range trials of half-scale
	// models, Mach 0.5 to 0.8 (DTIC ADA329918).
	//
	// Its case is the catalogue's 241 kg less the charge, the tail and the fuze;
	// Mott's mass for a heavy-walled case like it is an estimate, 8 g, which
	// breaks it into some 8,000 fragments. The danger range they make (Danger),
	// about 250 m at sea level, sits where simulator testers put the Mk 82's
	// minimum level release, near 700 to 850 ft.
	"blu111": {Drag: mk82, Lugs: 1.25, Charge: 89, Case: 135, Mott: 0.008},
	// The BLU-111 on its BSU-86A/B retarding fin (the catalogue's bsu86, 0.137
	// m round). Released low drag its shut fin flies on the BLU-111's table
	// and lugs: no table of the Snakeye family's unretarded drag is public,
	// and what its shut X of wing pairs adds is guessed to be nothing.
	// Released retarded its blades open in 0.2 s, guessed (the airstream
	// drives them open "at a high rate of speed", NAVAIR 11-5A-17 p3-17, no
	// time given), to stand 85 deg to the axis, adding their and their
	// struts' frontal area outside the case, 0.477 m² (its drawn model's
	// points file), as flat plates: the projected area of wings standing 45
	// deg to the flow, at a plate's coefficient, about 9.5 on the body's
	// face. Its case, charge and fragments are the BLU-111's.
	"bsu86": {Drag: mk82, Lugs: 1.25, Retarded: opened(mk82, 1.25, 0.477, 0.137), Opening: 0.2, Charge: 89, Case: 135, Mott: 0.008},
	// The GBU-38 (the catalogue's gbu38): the BLU-111 with the JDAM kit. With
	// no guidance yet it falls on the BLU-111's table and lugs: no table of
	// its own drag is public, and NAVAIR's wind tunnel found its and the Mk
	// 82's trajectories alike (Cenko, ICAS 2006-279). Its case, charge and
	// fragments are the BLU-111's.
	"gbu38": {Drag: mk82, Lugs: 1.25, Charge: 89, Case: 135, Mott: 0.008},
	// The GBU-12 (the catalogue's gbu12): the BLU-111 with the Paveway II
	// kit. With no guidance yet it falls on the BLU-111's table and lugs, no
	// table of its own drag being public. The arming wire pulls the wing
	// group's pop-out pin as it leaves (NAVEDTRA 14313 fig 13-17) and its
	// wings spring open in 0.3 s, guessed, no source giving the time; they
	// stand in line with the flow and their drag is not reckoned. Its
	// guidance group fills the nose well, so it has no DSU-33. Its case,
	// charge and fragments are the BLU-111's.
	"gbu12": {Drag: mk82, Lugs: 1.25, Unfolding: 0.3, Seeker: true, Charge: 89, Case: 135, Mott: 0.008},
	// The GBU-16 and GBU-10 (gbu16, gbu10): the BLU-110 and BLU-117 with the
	// Paveway II kit, falling on their bombs' tables, unfolding and fuzed as
	// the GBU-12. Their cases, charges and fragments are their bombs'.
	"gbu16": {Drag: mk83, Lugs: 1, Unfolding: 0.3, Seeker: true, Charge: 202, Case: 218, Mott: 0.011},
	"gbu10": {Drag: mk83, Lugs: 1, Unfolding: 0.3, Seeker: true, Charge: 409, Case: 440, Mott: 0.015},
	// The BLU-110 is the Mk 83's case, with 202 kg of PBXN-109 (the
	// catalogue's entry), flying on the Mk 83's own table, its lugs already in
	// it; its DSU-33 is rounder than the plug the table's bombs flew with,
	// not reckoned.
	//
	// Its case is the catalogue's 447 kg less the charge, the conical fin and
	// the fuze, about 27 kg (an estimate, the BLU-111's 17 kg scaled by its
	// fin); Mott's mass is the BLU-111's scaled as Mott's formula scales it
	// with a case of the same proportions 1.3 times the size, 11 g.
	"blu110": {Drag: mk83, Lugs: 1, Charge: 202, Case: 218, Mott: 0.011},
	// The BLU-117 is the Mk 84's case, with 409 kg of PBXN-109 (the
	// catalogue's entry). No public table gives the Mk 84's drag: it flies on
	// the Mk 83's over its own cross-section, an estimate, the two the same
	// shape at another size (8.42 and 8.49 diameters long with their plugs,
	// fins 1.41 and 1.43 diameters across), its Mk 3 lugs taken as the
	// table's. Its case is the catalogue's 894 kg less the charge, the conical
	// fin and the fuze, about 45 kg (an estimate, scaled by the fin as the
	// BLU-110's); Mott's mass is the BLU-111's scaled by Mott's formula for a
	// case 1.67 times the size, 15 g.
	"blu117": {Drag: mk83, Lugs: 1, Charge: 409, Case: 440, Mott: 0.015},
	// The GBU-32 and GBU-31 (the catalogue's gbu32 and gbu31): the BLU-110
	// and BLU-117 with the JDAM kit, falling with no guidance yet on their
	// cases' tables as the GBU-38 falls on the BLU-111's: no table of a
	// JDAM's own drag is public. Their cases, charges and fragments are their
	// bodies'.
	"gbu32": {Drag: mk83, Lugs: 1, Charge: 202, Case: 218, Mott: 0.011},
	"gbu31": {Drag: mk83, Lugs: 1, Charge: 409, Case: 440, Mott: 0.015},
}

// coefficient is the bomb's drag coefficient at a Mach number with its tail
// shut, its lugs' included.
func (b Ballistics) coefficient(mach float64) float64 {
	return lookup(b.Drag, mach) * b.Lugs
}

// drag is a falling bomb's drag coefficient at a Mach number: its tail's,
// shut, open (Retarded), or between them in proportion as it opens. Wings
// that unfold leave it as it is.
func (b *Bomb) drag(ballistics Ballistics, mach float64) float64 {
	shut := ballistics.coefficient(mach)
	open := b.Open()
	if open == 0 || !b.Retarded() {
		return shut
	}
	return shut + open*(lookup(ballistics.Retarded, mach)-shut)
}

// Open is how far the bomb's tail stands open, 0 to 1, in proportion through
// its opening: a retarding tail from shut at a retarded release to open
// Opening seconds after it, folded wings from any release to open Unfolding
// seconds after it; 0 for one released low-drag or a tail that cannot open.
func (b *Bomb) Open() float64 {
	ballistics := Bombs[b.Store]
	time := ballistics.Unfolding
	if b.Retarded() {
		time = ballistics.Opening
	} else if time <= 0 {
		return 0
	}
	if time <= 0 || b.Age >= time {
		return 1
	}
	return b.Age / time
}

// Retarded reports whether the bomb's tail opens: released retarded with a
// tail that can.
func (b *Bomb) Retarded() bool {
	return b.Fuze.Retard && len(Bombs[b.Store].Retarded) > 0
}

// lookup is a table's value at a Mach number, between its rows in a straight
// line and held flat beyond its ends; 0 for no table.
func lookup(table [][2]float64, mach float64) float64 {
	if len(table) == 0 {
		return 0
	}
	value := table[len(table)-1][1]
	if mach <= table[0][0] {
		value = table[0][1]
	}
	for k := 1; k < len(table); k++ {
		if mach < table[k][0] && mach > table[k-1][0] {
			f := (mach - table[k-1][0]) / (table[k][0] - table[k-1][0])
			value = table[k-1][1] + f*(table[k][1]-table[k-1][1])
			break
		}
		if mach == table[k][0] {
			value = table[k][1]
			break
		}
	}
	return value
}

// Fuze is how the rack arms a bomb as it lets it go: its fuze armed Arm
// seconds after the release, and bursting Delay seconds after the bomb meets
// something, or in the air Height over what lies under it when its proximity
// sensor fires it. One released with no fuzing selected (Live false) never
// functions. Retard holds a retarding tail's release wire on the rack's tail
// arming solenoid, which pulls it from the tail's band so its blades open;
// without it the tail falls shut, low-drag (NAVEDTRA 14313, the Snakeye's and
// BSU-86/B's modes).
type Fuze struct {
	Live   bool
	Arm    float64 // s
	Delay  float64 // s
	Height float64 // m over what lies under the bomb at which the proximity sensor fires the armed fuze; 0 without proximity fuzing
	Retard bool
}

// Arming is the fuze's arming time, s. The FMU-139 arms 2.6, 5.5 or 10.0 s
// after release, selected in flight (NAVEDTRA 12309; DTIC ADA388313); the
// delivery program does not choose one yet, so the middle.
const Arming = 5.5

// Delays is the burst's delay after impact for each electronic fuzing the
// delivery program offers (EFUZ), s. The FMU-139 functions on impact or 10,
// 25 or 60 ms after it, its delays set at the weapon's assembly (NAVEDTRA
// 12309); which two DLY1 and DLY2 name is the loading's, here 25 and 60 ms.
var Delays = map[string]float64{"instant": 0, "delay1": 0.025, "delay2": 0.060}

// Proximity is the height over the surface at which the DSU-33 proximity
// sensor fires the fuze, m: 20 ft, its nominal, set at the factory (USAF
// Precision Strike SPO, NDIA fuze conference 2003). Tolerance is how far
// either side of it one sensor's own preset may lie: the DSU-33D/B's sheet
// gives 14 to 26 ft (Northrop Grumman, 2024).
const (
	Proximity = 20 * 0.3048
	Tolerance = 6 * 0.3048
)

// sensing keys the roll of a sensor's preset apart from the battle's others.
const sensing = 70

// Sensed is the height one bomb's sensor fires its fuze at, m: its own
// preset, anywhere in the sheet's span about the nominal with equal chance,
// the same for a match's seed and a bomb's number on every host.
func Sensed(seed, number uint64) float64 {
	return Proximity + Tolerance*(2*roll(seed, number, sensing)-1)
}

// Fuzing is the fuze a release sets from the delivery program's choices
// (apps/air delivery.ts): the mechanical fuzing (MFUZ: off, nose, tail, both)
// and the electronic (EFUZ: off, proximity, instant, delay1, delay2). The
// electronic fuze's delay is the burst's, and the tail's mechanical arming
// alone bursts on impact; with both off the bomb leaves safe. The bombs carry
// their fuze in the tail and a DSU-33 proximity sensor in the nose
// (claude/plans/air-ground.md, Stores): MFUZ NOSE alone arms nothing, the
// sensor being no fuze, and EFUZ VT (proximity) has it fire the tail fuze
// Proximity over what lies under the bomb, which still bursts on anything it
// meets first. A choice it does not know is off.
func Fuzing(mechanical, electronic string) Fuze {
	if electronic == "proximity" {
		return Fuze{Live: true, Arm: Arming, Height: Proximity}
	}
	delay, electric := Delays[electronic]
	struck := mechanical == "tail" || mechanical == "both"
	if !electric && !struck {
		return Fuze{}
	}
	return Fuze{Live: true, Arm: Arming, Delay: delay}
}

// Excavated is the crater a bomb bursting on the ground leaves, m: its radius
// at the ground's level and its depth. A contact burst (an instant fuze, or
// the tail fuze on impact) scoops a shallow bowl; a delay lets the bomb bury
// itself first and throw out far more. Both grow with the cube root of the
// charge, as a blast's reach does. No public source found gives a Mk 82's
// crater: ours, a BLU-111's 4 m across and 1.3 m deep on contact, 8 m and
// 3 m with a delay.
func Excavated(b *Bomb) (radius, depth float64) {
	if !b.Fuze.Live || b.Aloft {
		return 0, 0
	}
	scale := math.Cbrt(Bombs[b.Store].Charge)
	if b.Fuze.Delay > 0 {
		return 0.9 * scale, 0.67 * scale
	}
	return 0.45 * scale, 0.3 * scale
}

// Ejection is the push the rack's ejector gives a released store away from
// the airframe, m/s. No public source gives the BRU-32's; this is the push a
// jettisoned store leaves with (apps/air separate_debris).
const Ejection = 2.0

// Step is the fixed step a bomb falls in, s: the server's tick. Every host
// flies a bomb in these steps on its own clock, whatever its frame rate, so a
// client flies another jet's bomb as the server does, and the aiming
// predicts the fall the release then flies.
const Step = 1.0 / 60

// Fallen is how long a bomb may fall without meeting anything, s: one dropped
// where the world has no sea under it is done with then.
const Fallen = 180.0

// gravity is standard gravity, m/s², as the flight core's.
const gravity = 9.80665

// Fate is how a bomb stands after a fall.
type Fate int

const (
	Falling Fate = iota // in the air, or met and its fuze's delay running
	Burst               // its fuze has functioned, at Impact
	Dud                 // it met something unarmed or safe, or fell for Fallen
)

// Bomb is one released bomb: its real position and velocity in the host's
// frame, falling under its drag through the air and the wind, down the level
// up where it left the jet. A bomb's flight lies within a few kilometres of
// its release, where the sea's curve departs from that level by metres, and
// it meets the sea where the frame measures it.
type Bomb struct {
	Position flight.Vec3
	Velocity flight.Vec3
	Store    string  // its catalogue kind (Bombs)
	Mass     float64 // kg
	Area     float64 // m², its body's cross-section, which its drag is reckoned on
	Shooter  int     // slot identity, for the burst's credit
	Number   uint64  // its release's number in the match
	Released float64 // the match's clock at the release, s
	Age      float64 // s since the release, in whole steps
	Owed     float64 // time handed to Fall not yet flown in a whole step, s
	Wind     flight.Vec3
	Felt     float64 // its age when it last took the wind
	Up       flight.Vec3
	Fuze     Fuze
	Met      bool
	Aloft    bool        // it met a jet in the air (Smash) or its proximity sensor fired it over the surface: its burst is in the air, not on the ground or the sea
	Struck   float64     // its age when it met something
	Impact   flight.Vec3 // where it met it
}

// Release is a bomb leaving a jet's point, with the fuze given: from where
// the store hangs, at the jet's velocity there, pushed down from the airframe
// by the ejector. One fuzed for proximity takes its own sensor's height
// (Sensed) for the fuze's nominal, and one with a seeker in its nose, no
// sensor, bursts on impact instead. False when the jet does not carry that
// store there, fitted and attached, or it is not a bomb this package flies.
func Release(m *flight.Model, point, store int, shooter int, number uint64, fuze Fuze) (Bomb, bool) {
	a := m.Airframe
	if point < 0 || point >= len(a.Points) || store < 0 || store >= len(a.Stores) {
		return Bomb{}, false
	}
	if m.Fitted().Of(point) != store || m.Attached()&(1<<uint(point)) == 0 {
		return Bomb{}, false
	}
	s := &m.State
	arm := a.Carriage(point, store).Position.Subtract(m.Center())
	position := s.Position.Add(s.Attitude.Rotate(arm))
	velocity := s.Velocity.Add(s.Attitude.Rotate(s.Omega.Cross(arm).Add(flight.Vec3{Y: -Ejection})))
	if fuze.Height > 0 {
		fuze.Height = Sensed(m.Environment.Seed, number)
		if Bombs[a.Stores[store].Name].Seeker {
			fuze.Height = 0 // no sensor in its nose: the tail fuze bursts it on impact
		}
	}
	return Released(a, m.Environment.Theatre(), a.Stores[store].Name, position, velocity, s.Time, shooter, number, fuze)
}

// Released is a bomb of a kind in the airframe's catalogue as it left a jet,
// from the state it left at and the match's clock then, in frame: Release's,
// or another host's (a client flying the bomb the server says a jet let go).
// False for a kind the catalogue or this package does not know.
func Released(a *flight.Airframe, frame flight.Frame, store string, position, velocity flight.Vec3, clock float64, shooter int, number uint64, fuze Fuze) (Bomb, bool) {
	if _, known := Bombs[store]; !known {
		return Bomb{}, false
	}
	for k := range a.Stores {
		kind := &a.Stores[k]
		if kind.Name != store {
			continue
		}
		_, level := frame.Survey(position)
		return Bomb{
			Position: position,
			Velocity: velocity,
			Store:    store,
			Mass:     kind.Mass,
			Area:     math.Pi * kind.Radius * kind.Radius,
			Shooter:  shooter,
			Number:   number,
			Released: clock,
			Felt:     -Sampled, // the first step takes the wind
			Up:       flight.Between(level, frame).Vector(flight.Vec3{Y: 1}),
			Fuze:     fuze,
		}, true
	}
	return Bomb{}, false
}

// Ground is what a falling bomb meets: the world itself (flight.World), or the
// level the aiming takes the ground for (Level).
type Ground interface {
	Meets(p flight.Vec3, t float64, frame flight.Frame, place flight.Rigid) bool
}

// Level is ground as the aiming knows it: flat, at an altitude, m. The mission
// computer has no map of the ground: it takes the target's elevation from the
// radar's ranging or the barometric altitude (apps/air engine.ts).
type Level float64

// Meets reports whether a point is at or under the level.
func (l Level) Meets(p flight.Vec3, t float64, frame flight.Frame, place flight.Rigid) bool {
	return frame.Altitude(p) <= float64(l)
}

// Fall flies the bomb on by dt, in whole steps, through the environment's air
// over the ground, and says how it stands. A bomb that meets something rests
// where it met it, and its fuze functions there after its delay if it was
// armed when it met it: a jet it struck (Smash) as the ground. One fuzed for
// proximity bursts in the air where it comes within its fuze's Height of what
// lies under it (the ground, the sea, a deck, a building), once armed; armed
// only after that, it bursts where it is then; never armed, it falls on, a
// dud where it lands.
func Fall(b *Bomb, dt float64, environment flight.Environment, world Ground) Fate {
	b.Owed += dt
	frame, place := environment.Theatre(), environment.Placement()
	for b.Owed >= Step {
		b.Owed -= Step
		if b.Met {
			if !b.Armed() {
				return Dud // it struck a jet unarmed: Smash met it outside the fall
			}
			b.Age += Step
			if b.Age >= b.Struck+b.Fuze.Delay {
				return Burst
			}
			continue
		}
		before, age := b.Position, b.Age
		b.fly(environment, frame)
		if b.Fuze.Live && b.Fuze.Height > 0 && b.Age >= b.Fuze.Arm {
			// The sensor ranges what lies under the bomb: the world, met
			// Height straight down from it.
			under := b.Up.Scale(-b.Fuze.Height)
			if world.Meets(b.Position.Add(under), b.Released+b.Age, frame, place) {
				b.Met, b.Aloft, b.Struck, b.Impact = true, true, b.Age, b.Position
				if !world.Meets(before.Add(under), b.Released+age, frame, place) && age >= b.Fuze.Arm {
					// Where along the step it came within the height, halved as a meeting is below.
					low, high := 0.0, 1.0
					path := b.Position.Subtract(before)
					for range 10 {
						middle := (low + high) / 2
						if world.Meets(before.Add(path.Scale(middle)).Add(under), b.Released+age+middle*Step, frame, place) {
							high = middle
						} else {
							low = middle
						}
					}
					b.Struck, b.Impact = age+high*Step, before.Add(path.Scale(high))
				}
				b.Position = b.Impact
				return Burst
			}
		}
		if world.Meets(b.Position, b.Released+b.Age, frame, place) {
			// Where along the step it met: halved down to a centimetre or so
			// of a step a bomb crosses in four metres at most.
			low, high := 0.0, 1.0
			path := b.Position.Subtract(before)
			for range 10 {
				middle := (low + high) / 2
				if world.Meets(before.Add(path.Scale(middle)), b.Released+age+middle*Step, frame, place) {
					high = middle
				} else {
					low = middle
				}
			}
			b.Met, b.Struck, b.Impact = true, age+high*Step, before.Add(path.Scale(high))
			b.Position = b.Impact
			if !b.Fuze.Live || b.Struck < b.Fuze.Arm {
				return Dud
			}
			if b.Age >= b.Struck+b.Fuze.Delay {
				return Burst
			}
			continue
		}
		if b.Age >= Fallen {
			return Dud
		}
	}
	return Falling
}

// fly moves the bomb one step: the wind where it is, every Sampled seconds as a
// gun round takes it; its drag through that air at its Mach number there, in
// the air where the step starts; and gravity down its level. The step is the
// midpoint's, whose path is exact under gravity alone: a step that moved the
// bomb at its new velocity would fall it two metres short of a 25 s fall.
func (b *Bomb) fly(environment flight.Environment, frame flight.Frame) {
	if b.Age-b.Felt >= Sampled {
		b.Wind, b.Felt = flight.Wind(b.Position, b.Released+b.Age, environment), b.Age
	}
	air := flight.Atmosphere(frame.Altitude(b.Position), environment)
	ballistics := Bombs[b.Store]
	accelerate := func(velocity flight.Vec3) flight.Vec3 {
		pull := b.Up.Scale(-gravity)
		through := velocity.Subtract(b.Wind)
		if speed := through.Length(); speed > 0 && air.Sound > 0 && b.Mass > 0 {
			pull = pull.Subtract(through.Scale(0.5 * air.Density * speed * b.drag(ballistics, speed/air.Sound) * b.Area / b.Mass))
		}
		return pull
	}
	middle := b.Velocity.Add(accelerate(b.Velocity).Scale(Step / 2))
	b.Position = b.Position.Add(middle.Scale(Step))
	b.Velocity = b.Velocity.Add(accelerate(middle).Scale(Step))
	b.Age += Step
}

// Predict is the fall a bomb released now from the jet's point, with the fuze
// given, would fly, step for step as the release flies it, to where it meets
// the ground: Impact, after Struck seconds. A proximity fuze is predicted at
// its nominal height: the aiming cannot know one sensor's own. False as
// Release is, or when it falls Fallen seconds without meeting anything.
func Predict(m *flight.Model, point, store int, fuze Fuze, world Ground) (Bomb, bool) {
	b, ok := Release(m, point, store, 0, 0, fuze)
	if !ok {
		return Bomb{}, false
	}
	b.Fuze = fuze
	Fall(&b, Fallen+Step, m.Environment, world) // done at the step it meets the world, or at Fallen
	return b, b.Met
}

// Armed reports whether the bomb's fuze functions where it meets the world:
// live, and armed by then.
func (b *Bomb) Armed() bool {
	return b.Fuze.Live && b.Met && b.Struck >= b.Fuze.Arm
}

// Recovery is the pull the safe escape assumes the pilot makes from a release,
// g, wings level, until the jet climbs at Climb, held at its speed. No public
// source gives the Hornet's; 4 g to 30 degrees is ours.
const (
	Recovery = 4.0
	Climb    = 30 * math.Pi / 180
)

// escaped is the step the recovery is flown in, s.
const escaped = 0.05

// Escape is how far the jet clears a bomb's fragments as it bursts, m: its
// distance then from where the bomb met the world, less the fragments' danger
// range in the air there (Danger), negative within it, the jet flying the recovery from the release. low reports
// that the recovery meets the world before it bottoms out or the bomb bursts,
// whichever is later. b is the fall the release flies (Predict) onto the same
// ground; a bomb that meets nothing clears everything.
func Escape(m *flight.Model, b Bomb, world Ground) (clear float64, low bool) {
	if !b.Met {
		return math.Inf(1), false
	}
	s := &m.State
	frame, place := m.Environment.Theatre(), m.Environment.Placement()
	speed := s.Velocity.Length()
	if speed < 1 {
		return math.Inf(1), false
	}
	up := b.Up
	along := s.Velocity.Subtract(up.Scale(s.Velocity.Dot(up)))
	if along.Length() < 1e-6 {
		along = s.Attitude.Rotate(flight.Vec3{X: 1})
		along = along.Subtract(up.Scale(along.Dot(up)))
	}
	along = along.Normalize()
	path := math.Asin(math.Max(-1, math.Min(1, s.Velocity.Dot(up)/speed)))
	position, burst := s.Position, b.Struck+b.Fuze.Delay
	danger := Danger(b.Store, flight.Atmosphere(frame.Altitude(b.Impact), m.Environment).Density)
	clear = math.Inf(1)
	for t := 0.0; (t < burst || path < 0) && t < Fallen && !low; t += escaped {
		dt := escaped
		if t < burst {
			dt = math.Min(escaped, burst-t)
		}
		if path < Climb {
			path = math.Min(Climb, path+(Recovery-math.Cos(path))*gravity/speed*dt)
		}
		position = position.Add(along.Scale(math.Cos(path) * speed * dt)).Add(up.Scale(math.Sin(path) * speed * dt))
		low = world.Meets(position, s.Time+t+dt, frame, place)
		if t+dt >= burst && math.IsInf(clear, 1) {
			clear = position.Subtract(b.Impact).Length() - danger
		}
	}
	if math.IsInf(clear, 1) { // the recovery met the world first: its fragments catch it there
		clear = position.Subtract(b.Impact).Length() - danger
	}
	return clear, low
}

// Carry moves the bomb into another frame: m is the motion there.
func (b *Bomb) Carry(m flight.Rigid) {
	b.Position, b.Velocity, b.Wind, b.Up, b.Impact = m.Point(b.Position), m.Vector(b.Velocity), m.Vector(b.Wind), m.Vector(b.Up), m.Point(b.Impact)
}
