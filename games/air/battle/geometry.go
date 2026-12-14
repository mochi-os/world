// Mochi world: Battle hit geometry
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

// Parts are capsules built from the airframe's real element and station
// geometry — the same positions the aero loop flies — so a round that hits
// "the left outboard wing" damages exactly the elements whose lift then
// disappears. The airframe's own are built once per airframe and shared; the
// rounds on its stations are laid on for each fitting.

package battle

import (
	"math"
	"slices"
	"sort"
	"sync"

	"world/games/air/flight"
)

// Part kinds.
const (
	Structure  = iota // a surface element
	Fuselage          // a body station
	Turbine           // an engine
	Cockpit           // the pilot
	Tank              // the fuel tank
	Gear              // a landing-gear leg (nose, left, right)
	Ordnance          // a live round on a station: hittable only while attached
	Ammunition        // the gun's own belt: the drum ahead of the cockpit
)

// Part is one capsule of hit geometry in the target's body frame.
type Part struct {
	Kind    int
	Index   int // flat element index (Structure), engine index (Turbine), station index (Fuselage), point (Ordnance: its Stores bit)
	Surface int // owning surface (Structure), else -1
	Engine  int // Fuselage only: engine whose span the station encloses (-1 none, 2 both) — the bay a 20 mm burst reaches (#81)
	A, B    flight.Vec3
	Radius  float64
	Root    bool    // innermost element of its surface: actuator territory
	Wet     bool    // inboard wing element: fuel inside
	Flapped bool    // the element carries a control surface
	Warhead float64 // Ordnance: kg of high explosive in the round
}

// Parts is the hit geometry for an airframe carrying a fitting. Part is
// read-only after construction - a strike writes into Body.Damage and
// Body.Condition, never into the geometry - so what the stores do not change,
// about a hundred structs, is built once per airframe and shared, and a
// fitting with no live round reads that very slice. The rounds' capsules are
// the fitting's, and the fitting is the loadout a client asks for at every
// join: they are laid into a slice of the craft's own, freed with it, since a
// cache keyed on the fitting kept one for every loadout anyone named, for the
// life of the process.
func Parts(a *flight.Airframe, fitting flight.Fitting) []Part {
	bones := parts_skeleton(a)
	rounds := parts_ordnance(a, fitting)
	if len(rounds) == 0 {
		return bones.parts
	}
	parts := make([]Part, 0, len(bones.parts)+len(rounds))
	parts = append(parts, bones.parts[:bones.rounds]...)
	parts = append(parts, rounds...)
	return append(parts, bones.parts[bones.rounds:]...)
}

// Fit rebuilds a body's geometry for what it now carries: the host calls it
// with each fitting it gives the flight model.
func (b *Body) Fit(fitting flight.Fitting) { b.Parts = Parts(b.Airframe, fitting) }

// skeleton is an airframe's own hit geometry, everything but the rounds on
// its stations, and where in it a fitting's rounds go: before the gear legs,
// where they have always been laid.
type skeleton struct {
	parts  []Part
	rounds int
}

// parts_skeleton is a's skeleton, built on first use and shared.
func parts_skeleton(a *flight.Airframe) skeleton {
	if shared, found := geometry.Load(a); found {
		return shared.(skeleton)
	}
	built := parts_build(a)
	geometry.Store(a, built)
	return built
}

// geometry caches each airframe's skeleton. sync.Map because the airframe set
// is fixed after start-up: writes stop, reads never contend.
var geometry sync.Map

func parts_build(a *flight.Airframe) skeleton {
	var parts []Part
	base := 0
	for si := range a.Surfaces {
		s := &a.Surfaces[si]
		for ei := range s.Elements {
			e := &s.Elements[ei]
			length := 0.0
			if e.Chord > 0 {
				length = e.Area / e.Chord
			}
			half := e.Axis.Scale(length / 2)
			parts = append(parts, Part{
				Kind:    Structure,
				Index:   base + ei,
				Surface: si,
				A:       e.Position.Subtract(half),
				B:       e.Position.Add(half),
				Radius:  math.Max(0.35*e.Chord, 0.25),
				Root:    ei == 0,
				Wet:     s.Kind == flight.Wing && ei < 3,
				Flapped: e.Flap > 0,
			})
		}
		base += len(s.Elements)
	}
	for bi := range a.Body {
		b := &a.Body[bi]
		reach := 1.0
		if b.Area > 0 && b.Plan > 0 {
			reach = b.Plan / (2 * math.Sqrt(b.Area/math.Pi)) / 2
		}
		parts = append(parts, Part{
			Kind:    Fuselage,
			Index:   bi,
			Surface: -1,
			A:       b.Position.Subtract(flight.Vec3{X: reach}),
			B:       b.Position.Add(flight.Vec3{X: reach}),
			Radius:  math.Max(math.Sqrt(b.Area/math.Pi), 0.4),
		})
	}
	for gi := range a.Engines {
		parts = append(parts, Part{
			Kind:    Turbine,
			Index:   gi,
			Surface: -1,
			A:       a.Engines[gi].Position.Subtract(flight.Vec3{X: 1.2}),
			B:       a.Engines[gi].Position.Add(flight.Vec3{X: 1.2}),
			Radius:  0.45,
		})
	}
	parts = append(parts, Part{Kind: Cockpit, Index: 0, Surface: -1, A: a.Cockpit, B: a.Cockpit, Radius: 0.7})
	// The gun's belt: the M61 and its drum sit in the nose ahead of the cockpit,
	// where a front-quarter burst lands. Whether anything is left to cook off is
	// Body.Belt at strike time.
	parts = append(parts, Part{Kind: Ammunition, Index: 0, Surface: -1,
		A: a.Cockpit.Add(flight.Vec3{X: 0.8}), B: a.Cockpit.Add(flight.Vec3{X: 2.4}), Radius: 0.45})
	parts = append(parts, Part{Kind: Tank, Index: 0, Surface: -1,
		A: a.Tank.Subtract(flight.Vec3{X: 1.8}), B: a.Tank.Add(flight.Vec3{X: 1.8}), Radius: 0.8})
	// Mark what each body station encloses (#81): a 20 mm HEI shell detonates
	// at the skin and sprays the bay it opened, so a station hit must reach
	// the systems inside its span — the accessory runs around an engine, the
	// fuel lines along the tank bay. Engine is meaningful for Fuselage parts
	// only; everything else leaves the zero value unread.
	for pi := range parts {
		p := &parts[pi]
		if p.Kind != Fuselage {
			continue
		}
		over := func(x, half float64) bool { return x+half >= p.A.X && x-half <= p.B.X }
		p.Engine = -1
		for gi := range a.Engines {
			if over(a.Engines[gi].Position.X, 1.2) {
				if p.Engine >= 0 {
					p.Engine = 2 // the bay spans both engines
				} else {
					p.Engine = gi
				}
			}
		}
		p.Wet = over(a.Tank.X, 1.8)
	}
	rounds := len(parts)
	for gi, leg := range [3]flight.Strut{a.Gear.Nose, a.Gear.Left, a.Gear.Right} {
		parts = append(parts, Part{Kind: Gear, Index: gi, Surface: -1,
			A: leg.Attach, B: leg.Attach.Add(flight.Vec3{Y: -1.2}), Radius: 0.3}) // the bay and the leg below it: hittable stowed too — doors are no armour
	}
	return skeleton{parts: slices.Clip(parts), rounds: rounds}
}

// parts_ordnance is the capsules of the live rounds a fitting hangs on a.
// Every point fitted with a store that has a warhead gets a capsule, its
// length and radius the store's; whether it is actually THERE is Body.Stores
// at strike time, so a jet that has shot its rack presents empty rails and
// stops being a cook-off target.
func parts_ordnance(a *flight.Airframe, fitting flight.Fitting) []Part {
	var parts []Part
	for pi := range a.Points {
		store := fitting.Of(pi)
		if store < 0 || store >= len(a.Stores) || a.Stores[store].Fixture != a.Points[pi].Fixture {
			continue
		}
		c := a.Carriage(pi, store)
		if c.Warhead <= 0 {
			continue
		}
		parts = append(parts, Part{
			Kind:    Ordnance,
			Index:   pi,
			Surface: -1,
			A:       c.Position.Subtract(flight.Vec3{X: c.Length / 2}),
			B:       c.Position.Add(flight.Vec3{X: c.Length / 2}),
			Radius:  c.Radius,
			Warhead: c.Warhead,
		})
	}
	return parts
}

// pierce returns the parts a ray meets, nearest first, and how far along the
// ray each was met - a 20 mm SAPHEI round does not stop at the first thing it
// meets, and the distances put the hit flash on the airframe rather than at its
// centre.
func pierce(body *Body, origin flight.Vec3, direction flight.Vec3, reach float64) ([]int, []float64) {
	type met struct {
		part  int
		along float64
	}
	found := []met{}
	parts := body.Parts
	for pi := range parts {
		if !carried(&parts[pi], body.Stores) {
			continue // a fired station is empty air, as Near and Contact already treat it
		}
		if t := capsule(origin, direction, parts[pi].A, parts[pi].B, parts[pi].Radius, reach); t >= 0 {
			found = append(found, met{pi, t})
		}
	}
	sort.Slice(found, func(x, y int) bool { return found[x].along < found[y].along })
	order := make([]int, len(found))
	along := make([]float64, len(found))
	for n, f := range found {
		order[n] = f.part
		along[n] = f.along
	}
	return order, along
}

// trace finds the first part a ray hits: origin and direction in the
// target's BODY frame, direction unit length. Returns the part index and
// the distance along the ray, or (-1, 0) for a miss.
func trace(body *Body, origin flight.Vec3, direction flight.Vec3, reach float64) (int, float64) {
	best, nearest := -1, reach
	for pi := range body.Parts {
		p := &body.Parts[pi]
		if !carried(p, body.Stores) {
			continue
		}
		t := capsule(origin, direction, p.A, p.B, p.Radius, nearest)
		if t >= 0 && t < nearest {
			best, nearest = pi, t
		}
	}
	if best < 0 {
		return -1, 0
	}
	return best, nearest
}

// capsule intersects a ray with a capsule, returning the smallest positive
// distance along the ray within limit, or -1. Conservative and cheap: it
// samples the closest approach between the ray and the capsule's segment.
func capsule(origin flight.Vec3, direction flight.Vec3, a flight.Vec3, b flight.Vec3, radius float64, limit float64) float64 {
	// Ray: origin + direction·t. Segment: a + (b-a)·u, u in [0,1].
	d := b.Subtract(a)
	w := origin.Subtract(a)
	dd := d.Dot(d)
	rd := direction.Dot(d)
	wd := w.Dot(d)
	wr := w.Dot(direction)
	denominator := dd - rd*rd // |d|²·sin²(angle) — 0 when parallel
	t, u := 0.0, 0.0
	if denominator > 1e-9 {
		t = (rd*wd - dd*wr) / denominator
		u = (t*rd + wd) / dd
	} else {
		t = -wr // parallel: closest approach of origin to the line
		u = wd / math.Max(dd, 1e-9)
	}
	u = clamp(u, 0, 1)
	// Re-derive t against the clamped segment point for correctness at the caps.
	point := a.Add(d.Scale(u))
	t = point.Subtract(origin).Dot(direction)
	if t < 0 || t > limit {
		return -1
	}
	along := origin.Add(direction.Scale(t))
	if along.Subtract(point).Length() <= radius {
		return t
	}
	return -1
}
