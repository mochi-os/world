// Mochi world: Battle bomb bursts
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

// A bomb's burst reaches every aircraft near it (#33): its blast at once, a
// certain kill within a radius scaled from the AIM-9M's by the charge, and
// its fragments as a shell thrown out from the case, each class of them slowed
// by its own drag, so a jet far enough away when they arrive escapes them. A
// bomb that strikes a jet in its fall smashes what it meets there, and bursts
// on it if its fuze has armed.
//
// The Mk 82's arena figures are not public. The fragments here are estimates
// from the physics: the case's speed from the Gurney equation, its fragment
// masses from Mott's distribution, the explosive safety boards' 79 J and one
// fragment per 600 square feet for what endangers a person, and the side spray
// most of a cased bomb's fragments go out in.

package battle

import (
	"math"

	"world/games/air/flight"
)

const (
	gurney    = 2300.0  // m/s, the Gurney constant of an aluminised explosive such as PBXN-109; Tritonal's is about 2,320
	tumbling  = 0.0059  // m²/kg^(2/3): a steel fragment's drag coefficient tumbling (1.3) times its mean presented area over its mass to the two-thirds (0.0045)
	unit      = 20000.0 // J: a fragment striking with this energy does as much as a 20 mm HEI hit, severity 1; its severity goes with the square root of the energy
	heaviest  = 2.5     // the most severity one fragment strikes with, however heavy and fast
	reflected = 1.8     // a surface burst's blast reflected off the ground acts as this much more charge
	heater    = 9.4     // kg, the AIM-9M's charge, which blast.go's lethal radius is for
	exposure  = 30.0    // m², the area a jet presents to a burst, for the danger range (Danger)
	seldom    = 0.05    // expected fragment strikes on that area below which a jet is clear of a burst
	crushing  = 4.0     // severity of a falling bomb striking a part: 240 kg at hundreds of metres a second smashes what it meets
	smashed   = 3       // parts a falling bomb smashes through on its way
	lasting   = 10.0    // s: no fragment flies longer than this
	strikes   = 8       // strikes one part takes from one class of a cloud: a jet that close is inside the blast
)

// Away is how long after its release a bomb may strike the jet that released
// it, s: the ejector throws it clear, and Air does not model the moment of
// separation, so a bomb still at its rack never counts.
const Away = 1.0

// zones divide the fragments by their angle from the bomb's nose, with the
// share that goes into each: the nose spray ahead of 60 degrees, the side
// spray between 60 and 110 that most of a cased bomb's fragments go out in,
// and the tail spray behind.
var zones = [3]struct{ edge, share float64 }{
	{60 * math.Pi / 180, 0.10},
	{110 * math.Pi / 180, 0.75},
	{math.Pi, 0.15},
}

// spray is the share of a burst's fragments going out per steradian at an
// angle from the bomb's nose.
func spray(angle float64) float64 {
	low := 0.0
	for _, z := range zones {
		if angle <= z.edge {
			return z.share / (2 * math.Pi * (math.Cos(low) - math.Cos(z.edge)))
		}
		low = z.edge
	}
	return 0
}

// fragment is one class of a burst's fragments: how many, the mass of each,
// how fast they leave the case and how far they fly before their drag slows
// them by a factor of e.
type fragment struct {
	count  float64
	mass   float64 // kg
	speed  float64 // m/s, leaving the case
	length float64 // m
}

// shards are the classes a burst of a bomb throws in air of a density,
// kg/m³: its case broken by Mott's distribution, the number heavier than m
// falling as exp(-sqrt(m/Mott)), in seven classes a unit of sqrt(m/Mott)
// apart, the last everything heavier.
func shards(b Ballistics, density float64) []fragment {
	if b.Case <= 0 || b.Mott <= 0 || density <= 0 {
		return nil
	}
	speed := gurney * math.Sqrt(b.Charge/b.Case/(1+b.Charge/(2*b.Case)))
	total := b.Case / (2 * b.Mott)
	out := make([]fragment, 7)
	for k := range out {
		low, high, middle := float64(k), float64(k+1), float64(k)+0.5
		share := math.Exp(-low) - math.Exp(-high)
		if k == len(out)-1 {
			share, middle = math.Exp(-low), low+0.5
		}
		mass := b.Mott * middle * middle
		out[k] = fragment{count: total * share, mass: mass, speed: speed, length: 2 * math.Cbrt(mass) / (density * tumbling)}
	}
	return out
}

// radius is how far the class has flown at an age, m.
func (f fragment) radius(age float64) float64 {
	return f.length * math.Log1p(f.speed*age/f.length)
}

// at is the class's speed when it has flown a distance, m/s.
func (f fragment) at(distance float64) float64 {
	return f.speed * math.Exp(-distance/f.length)
}

// severity is what one of the class does striking at a speed.
func (f fragment) severity(speed float64) float64 {
	if speed <= 0 {
		return 0
	}
	return math.Min(heaviest, math.Sqrt(0.5*f.mass*speed*speed/unit))
}

// reach is how far the class flies before it is spent.
func (f fragment) reach() float64 {
	slowest := math.Sqrt(2 * unit * spent * spent / f.mass) // severity spent
	if f.speed <= slowest {
		return 0
	}
	return f.length * math.Log(f.speed/slowest)
}

// Danger is how far a burst of the store endangers a jet in air of a density,
// m: the range beyond which its side spray strikes a jet presenting exposure
// square metres fewer than seldom times on average. It is the reach the aiming
// keeps a jet beyond (Escape).
func Danger(store string, density float64) float64 {
	classes := shards(Bombs[store], density)
	if classes == nil {
		return 0
	}
	side := spray(math.Pi / 2)
	for r := 1.0; r < 5000; r++ {
		count := 0.0
		for _, f := range classes {
			if f.reach() > r {
				count += f.count
			}
		}
		if exposure*side*count/(r*r) < seldom {
			return r
		}
	}
	return 5000
}

// lethal is the radius inside which the blast of a store's burst is a certain
// kill, m: the AIM-9M's, by the cube root of the charge, a surface burst's
// reflected off the ground.
func (c *Cloud) lethal() float64 {
	charge := Bombs[c.Store].Charge
	if c.Surface {
		charge *= reflected
	}
	return lethal * math.Cbrt(charge/heater)
}

// Cloud is a bomb's burst spreading out, in the host's frame.
type Cloud struct {
	Point   flight.Vec3 // where it burst
	Axis    flight.Vec3 // the bomb's nose there, unit: its fragments spray about it
	Up      flight.Vec3 // the level up there
	Surface bool        // burst on the ground or the sea: what goes downward goes into it
	Density float64     // kg/m³, the air's at the burst, which slows the fragments
	Store   string
	Shooter int    // slot identity, for the credit
	Number  uint64 // its bomb's release number: keys the rolls
	Age     float64
}

// Explode is the cloud of a bomb whose fuze has functioned where it met
// something (Fall's Burst): on the ground or the sea, or on a jet it struck in
// the air (Smash).
func Explode(b *Bomb, environment flight.Environment) Cloud {
	axis := b.Velocity
	if axis.Length() < 1e-6 {
		axis = b.Up.Scale(-1)
	}
	up := b.Up
	if up == (flight.Vec3{}) {
		up = flight.Vec3{Y: 1}
	}
	air := flight.Atmosphere(environment.Theatre().Altitude(b.Impact), environment)
	return Cloud{Point: b.Impact, Axis: axis.Normalize(), Up: up, Surface: !b.Aloft, Density: air.Density,
		Store: b.Store, Shooter: b.Shooter, Number: b.Number}
}

// Reach is what the cloud does to a body at position with attitude and
// velocity over its next dt: a certain kill on its first step to a jet inside
// the blast's lethal radius, and the strikes of every class of fragment whose
// shell crosses the jet on this step - its fragments per square metre there,
// by the share of the spray going the jet's way, times what each part presents
// to the burst, drawn as Poisson counts with the seeded rolls (key: the jet's
// own, so two jets draw apart), each striking with what its speed past the jet
// leaves it. A surface burst's downward half went into the ground. It returns
// whether the blast killed, the events, and where it struck, in the body
// frame.
func Reach(c *Cloud, position flight.Vec3, attitude flight.Quat, velocity flight.Vec3, body *Body, dt float64, seed uint64, key uint64) (bool, []Event, []flight.Vec3) {
	ballistics, known := Bombs[c.Store]
	if !known {
		return false, nil, nil
	}
	offset := position.Subtract(c.Point)
	distance := offset.Length()
	if c.Age == 0 && distance < c.lethal() {
		return true, []Event{{Kind: "explode", Engine: -1, Surface: -1}}, []flight.Vec3{attitude.Unrotate(offset.Scale(-1))}
	}
	if distance < 1e-6 {
		return false, nil, nil
	}
	out := offset.Scale(1 / distance)
	if c.Surface && out.Dot(c.Up) < 0 {
		return false, nil, nil
	}
	share := spray(math.Acos(math.Max(-1, math.Min(1, out.Dot(c.Axis)))))
	inward := attitude.Unrotate(out.Scale(-1)) // from the jet toward the burst, in its body frame
	fleeing := velocity.Dot(out)
	var events []Event
	var hits []flight.Vec3
	struck := 0
	for k, f := range shards(ballistics, c.Density) {
		if distance <= f.radius(c.Age) || distance > f.radius(c.Age+dt) {
			continue // this class's shell does not cross the jet on this step
		}
		severity := f.severity(f.at(distance) - fleeing)
		if severity < spent {
			continue
		}
		per := f.count * share / (distance * distance) // the class's fragments per square metre at the jet
		for pi := range body.Parts {
			p := &body.Parts[pi]
			if !carried(p, body.Stores) {
				continue
			}
			round := uint64(k)<<16 | uint64(pi)<<4
			n := poisson(per*presented(p, inward), roll(seed, key, c.Number, round, 40))
			for h := 0; h < n; h++ {
				events = append(events, strike(body, p, severity, false, seed, key, c.Number, round|uint64(h))...)
			}
			if n > 0 && len(hits) < ImpactPoints {
				hits = append(hits, p.A.Add(p.B).Scale(0.5).Add(inward.Scale(p.Radius)))
			}
			struck += n
		}
	}
	if struck > 0 {
		events = append(events, Event{Kind: "hit", Engine: -1, Surface: -1, Count: struck})
	}
	return false, events, hits
}

// Spread ages the cloud by dt: false once its last fragments are spent.
func Spread(c *Cloud, dt float64) bool {
	c.Age += dt
	if c.Age >= lasting {
		return false
	}
	for _, f := range shards(Bombs[c.Store], c.Density) {
		if f.radius(c.Age) < f.reach() {
			return true
		}
	}
	return false
}

// Carry moves the cloud into another frame: m is the motion there.
func (c *Cloud) Carry(m flight.Rigid) {
	c.Point, c.Axis, c.Up = m.Point(c.Point), m.Vector(c.Axis), m.Vector(c.Up)
}

// presented is the area a part shows looking along a unit direction, m²: its
// capsule's side, by the sine of the angle the direction makes with it, and
// its ends.
func presented(p *Part, direction flight.Vec3) float64 {
	return 2*p.Radius*p.B.Subtract(p.A).Cross(direction).Length() + math.Pi*p.Radius*p.Radius
}

// poisson is the count a Poisson draw with a mean gives for a roll in [0, 1),
// at most strikes.
func poisson(mean float64, u float64) int {
	if mean <= 0 {
		return 0
	}
	term := math.Exp(-mean)
	total := term
	n := 0
	for total <= u && n < strikes {
		n++
		term *= mean / float64(n)
		total += term
	}
	return n
}

// Smash tests the step of dt a falling bomb has just flown (Fall) against a
// body posed at position with attitude and velocity at the end of it: whether
// it struck the airframe, the events of what it smashed, and where it struck in
// the body frame. Both poses are the step's end, so the sweep runs back along
// the motion between them, as Contact's does. A bomb that strikes meets the jet
// there, in the air: its fuze bursts it after its delay if armed (Fall), or it
// falls dead.
func Smash(b *Bomb, position flight.Vec3, attitude flight.Quat, velocity flight.Vec3, body *Body, dt float64, seed uint64, key uint64) (bool, []Event, flight.Vec3) {
	if b.Met {
		return false, nil, flight.Vec3{}
	}
	step := b.Velocity.Subtract(velocity).Scale(dt)
	origin := attitude.Unrotate(b.Position.Subtract(position).Subtract(step)) // the bomb where the step began, from the jet then
	span := step.Length()
	if span < 1e-9 || origin.Length() > Extent(body.Parts)+span {
		return false, nil, flight.Vec3{}
	}
	direction := attitude.Unrotate(step.Scale(1 / span))
	chain, along := pierce(body, origin, direction, span)
	if len(chain) == 0 {
		return false, nil, flight.Vec3{}
	}
	impact := origin.Add(direction.Scale(along[0]))
	var events []Event
	for n, part := range chain {
		if n >= smashed {
			break
		}
		events = append(events, strike(body, &body.Parts[part], crushing, true, seed, key, b.Number, uint64(50+n))...)
	}
	events = append(events, Event{Kind: "hit", Engine: -1, Surface: -1, Count: 1})
	b.Met, b.Aloft, b.Struck = true, true, b.Age
	b.Impact = position.Add(attitude.Rotate(impact)).Subtract(velocity.Scale((1 - along[0]/span) * dt)) // the jet where the bomb met it
	b.Position = b.Impact
	return true, events, impact
}
