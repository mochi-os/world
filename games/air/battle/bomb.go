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

// Ballistics is a bomb's free flight: its clean drag coefficient against Mach
// number, reckoned on its body's cross-section, what its carriage adds to it,
// and its charge.
type Ballistics struct {
	Drag   [][2]float64 // (Mach, drag coefficient), Mach rising; held flat beyond either end
	Lugs   float64      // the drag its suspension lugs multiply the clean bomb's by
	Charge float64      // kg of explosive, for the burst
}

// mk82 is the Mk 82 low-drag bomb's zero-incidence drag coefficient on its
// body's cross-section, clean: the database of DSTO-TR-0554 (DTIC ADA329921,
// 1997, table 6), smoothed from the Salisbury subsonic and Melbourne transonic
// tunnels.
var mk82 = [][2]float64{
	{0.40, 0.1499}, {0.50, 0.1508}, {0.60, 0.1504}, {0.70, 0.1509}, {0.80, 0.1498}, {0.85, 0.1506}, {0.90, 0.1529},
	{0.95, 0.1607}, {1.00, 0.1918}, {1.05, 0.3173}, {1.10, 0.3550}, {1.15, 0.3514}, {1.20, 0.3638},
}

// Bombs is the free flight of each bomb a jet releases, by its catalogue kind;
// its mass and size are the catalogue's (flight.Store).
var Bombs = map[string]Ballistics{
	// The BLU-111 is the Mk 82's case, with 89 kg of PBXN-109 (the catalogue's
	// entry). The F/A-18 hangs it by D-lugs, which add about a quarter to the
	// clean bomb's drag in DSTO's aeroballistic range trials of half-scale
	// models, Mach 0.5 to 0.8 (DTIC ADA329918).
	"blu111": {Drag: mk82, Lugs: 1.25, Charge: 89},
}

// coefficient is the bomb's drag coefficient at a Mach number, its lugs'
// included: the table's, between its rows in a straight line.
func (b Ballistics) coefficient(mach float64) float64 {
	table := b.Drag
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
	return value * b.Lugs
}

// Fuze is how a bomb's fuze functions: armed Arm seconds after the release,
// and bursting Delay seconds after the bomb meets something. One released with
// no fuzing selected (Live false) never functions.
type Fuze struct {
	Live  bool
	Arm   float64 // s
	Delay float64 // s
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

// Fuzing is the fuze a release sets from the delivery program's choices
// (apps/air delivery.ts): the mechanical fuzing (MFUZ: off, nose, tail, both)
// and the electronic (EFUZ: off, instant, delay1, delay2). The electronic
// fuze's delay is the burst's, and a mechanical fuze alone bursts on impact;
// with both off the bomb leaves safe. A choice it does not know is off.
func Fuzing(mechanical, electronic string) Fuze {
	delay, electric := Delays[electronic]
	struck := mechanical == "nose" || mechanical == "tail" || mechanical == "both"
	if !electric && !struck {
		return Fuze{}
	}
	return Fuze{Live: true, Arm: Arming, Delay: delay}
}

// Ejection is the push the rack's ejector gives a released store away from
// the airframe, m/s. No public source gives the BRU-32's; this is the push a
// jettisoned store leaves with (apps/air separate_debris).
const Ejection = 2.0

// Step is the fixed step a bomb falls in, s: the server's tick. Every host
// flies a bomb in these steps on its own clock, whatever its frame rate, so a
// client flies another jet's bomb as the server does, and the aiming (#21)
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
	Struck   float64     // its age when it met something
	Impact   flight.Vec3 // where it met it
}

// Release is a bomb leaving a jet's point, with the fuze given: from where
// the store hangs, at the jet's velocity there, pushed down from the airframe
// by the ejector. False when the jet does not carry that store there, fitted
// and attached, or it is not a bomb this package flies.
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

// Fall flies the bomb on by dt, in whole steps, through the environment's air
// over the world, and says how it stands. A bomb that meets something rests
// where it met it, and its fuze functions there after its delay if it was
// armed when it met it.
func Fall(b *Bomb, dt float64, environment flight.Environment, world *flight.World) Fate {
	b.Owed += dt
	frame, place := environment.Theatre(), environment.Placement()
	for b.Owed >= Step {
		b.Owed -= Step
		if b.Met {
			b.Age += Step
			if b.Age >= b.Struck+b.Fuze.Delay {
				return Burst
			}
			continue
		}
		before, age := b.Position, b.Age
		b.fly(environment, frame)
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
			pull = pull.Subtract(through.Scale(0.5 * air.Density * speed * ballistics.coefficient(speed/air.Sound) * b.Area / b.Mass))
		}
		return pull
	}
	middle := b.Velocity.Add(accelerate(b.Velocity).Scale(Step / 2))
	b.Position = b.Position.Add(middle.Scale(Step))
	b.Velocity = b.Velocity.Add(accelerate(middle).Scale(Step))
	b.Age += Step
}

// Carry moves the bomb into another frame: m is the motion there.
func (b *Bomb) Carry(m flight.Rigid) {
	b.Position, b.Velocity, b.Wind, b.Up, b.Impact = m.Point(b.Position), m.Vector(b.Velocity), m.Vector(b.Wind), m.Vector(b.Up), m.Point(b.Impact)
}
