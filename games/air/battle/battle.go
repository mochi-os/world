// Mochi world: Battle damage determination
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

// The battle package DECIDES damage - hits, fires, shedding, pilot fate - and
// writes it into flight.DamageState. It serves the server natively and the
// client through wasm, so it is fully deterministic: no clock, no math/rand.

package battle

import (
	"math"

	"world/games/air/flight"
)

// Condition is the host-side damage state that the flight core never needs:
// fires, the pilot, and kill-credit bookkeeping. The zero value is healthy.
type Condition struct {
	Fire    [2]float64  // per-engine fire intensity 0..1 (0 = not burning)
	Burning bool        // fuel fire: unsuppressable, ends in an explosion
	Fuse    float64     // seconds of fuel fire remaining until the explosion
	Killed  bool        // the pilot is dead
	Cook    [64]float64 // seconds until each burning store's warhead cooks off, by its point's Stores bit (Airframe.Points index); 0 is a store not burning
	Damager int         // slot of the last player to damage this aircraft, -1 none
	Damaged float64     // seconds since that damage
}

// Body binds an airframe's part geometry to the damage stores it strikes
// into. For a real aircraft Damage points into the model's State; for a
// single-player hulk (the AI bandit, neutral traffic) it stands alone.
type Body struct {
	Airframe  *flight.Airframe
	Parts     []Part // the geometry for what it carries (Parts, Fit)
	Damage    *flight.DamageState
	Condition *Condition
	Belt      float64 // rounds left in the gun as a fraction of a full drum, kept in step by the host: nothing left, nothing to cook off
	Stores    uint64  // attached-point bitmask (bit i = Airframe.Points[i]), kept in step with the flight model by the host: an unset bit is an empty rail, and a round that is not there cannot cook off
}

// Event reports a notable outcome for presentation and scoring. Kind is one
// of: hit, fire, leak, pilot, explode, shed, jam, store.
type Event struct {
	Kind    string
	Engine  int // burning/damaged engine, -1 when not engine-related
	Surface int // shed/hit surface index, -1 when not surface-related
	Count   int // hits in this burst (hit events)
	Store   int // the point whose round's motor caught fire on the rail, by its Stores bit (store events)
}

// Advance runs one tick of the damage cascade at rate ticks per second:
// fire growth and the idle-throttle extinguish drill, burn-through, the
// fuel-fire fuse, and the over-g structural shed. Both hosts call it every
// tick for every living aircraft.
func Advance(body *Body, model *flight.Model, throttle float64, secure [2]bool, rate float64, seed uint64, slot uint64, tick uint64) []Event {
	var events []Event
	condition := body.Condition
	damage := body.Damage
	step := 1 / rate
	condition.Damaged += step
	if model != nil {
		body.Stores = model.Attached() // a real aircraft's rails are the model's; a standalone hulk's host sets the mask itself
	}

	// Engine fires: feed on fuel, starve without it. The drill is either the
	// per-engine cutoff (Inputs.Secure — the real NATOPS 15.1 answer, which
	// keeps the good engine fighting) or pulling the one throttle to idle.
	for i := range condition.Fire {
		if condition.Fire[i] <= 0 {
			continue
		}
		fed := throttle > 0.1 && !(i < len(secure) && secure[i])
		// A burning engine is a DEAD engine: the fire drill extinguishes by shutdown,
		// and nothing relights a fire-damaged turbine in flight. What the drill saves
		// is the AIRFRAME - an unfought fire reaches the fuel.
		damage.Engine[i] = 1
		if fed {
			condition.Fire[i] += 0.05 * step
		} else {
			condition.Fire[i] -= 0.08 * step
		}
		if condition.Fire[i] <= 0 {
			condition.Fire[i] = 0 // extinguished — the engine stays dead
			continue
		}
		if condition.Fire[i] >= 1 {
			condition.Fire[i] = 1
			// Burn-through: a fully developed engine fire reaches the fuel.
			if !condition.Burning && roll(seed, slot, tick, 11)*rate < 0.10 {
				ignite(body, seed, slot, tick)
				events = append(events, Event{Kind: "fire", Engine: -1, Surface: -1})
			}
		}
	}

	// Fuel fire: the fuse runs to the explosion; ejection is the out.
	if condition.Burning {
		condition.Fuse -= step
		if condition.Fuse <= 0 {
			events = append(events, Event{Kind: "explode", Engine: -1, Surface: -1})
		}
	}

	// Store fires: a round burning on the rail cooks its warhead off when its
	// fuse runs out. One that has left the rail, fired off or jettisoned, took
	// its fire with it.
	for i := range condition.Cook {
		if condition.Cook[i] <= 0 {
			continue
		}
		if body.Stores&(1<<uint(i)) == 0 {
			condition.Cook[i] = 0
			continue
		}
		condition.Cook[i] -= step
		if condition.Cook[i] <= 0 {
			condition.Cook[i] = 0
			blow(body, seed, slot, tick)
			events = append(events, Event{Kind: "fire", Engine: -1, Surface: -1})
		}
	}

	// Structural failure: ultimate load carries the classic 1.5 safety
	// factor over the limiter, weakened by accumulated overstress exposure
	// and by root damage. Exceeding it sheds the weaker wing's outboard
	// half — usually unrecoverable, and that is the point.
	if model != nil {
		ultimate := 1.5 * body.Airframe.Limit.Positive
		normal := math.Abs(model.State.Fcs.Normal)
		weaker, health := weakest(body)
		strength := clamp(1-0.05*damage.Stress-0.6*(1-health), 0.35, 1)
		if health <= 0 {
			strength = 0.12 // spar severed (#144): the wing folds in any real maneuver — flying gently no longer keeps ten rounds through a root survivable
		}
		if normal > ultimate*strength && weaker >= 0 && shed(body, weaker) {
			events = append(events, Event{Kind: "shed", Engine: -1, Surface: weaker})
			// Break-up: a wing leaving at high dynamic pressure takes the aircraft apart
			// rather than starting a spin. Below the threshold it departs and falls.
			if model.Cas() > breakup {
				blow(body, seed, slot, tick)
				events = append(events, Event{Kind: "explode", Engine: -1, Surface: -1})
			}
		}
	}
	return events
}

// breakup is the calibrated airspeed above which shedding a wing tears the
// airframe apart rather than merely spinning it: 180 m/s is ~350 knots, the
// speed band a turning fight lives in.
const breakup = 180.0

// blow is the CATASTROPHIC kill: the fuel-air explosion, or a warhead cooking
// off on the rail. It is ignite()'s fuel fire with the fuse cut to a fraction
// of a second, so there is one path to the explosion and one set of events.
func blow(body *Body, seed uint64, slot uint64, tick uint64) {
	ignite(body, seed, slot, tick)
	body.Condition.Burning = true
	body.Condition.Fuse = math.Min(body.Condition.Fuse, 0.3)
}

// light sets a store's motor burning on the rail with a deterministic fuse
// of 8-20 s before the warhead cooks off: time to see the fire and fire the
// round off or jettison it, and not long enough to fly home with it.
func light(body *Body, store int, seed uint64, slot uint64, tick uint64) {
	if store < 0 || store >= len(body.Condition.Cook) || body.Condition.Cook[store] > 0 {
		return
	}
	body.Condition.Cook[store] = 8 + 12*roll(seed, slot, tick, 16, uint64(store))
}

// ignite starts the unsuppressable fuel fire with a deterministic fuse.
func ignite(body *Body, seed uint64, slot uint64, tick uint64) {
	if body.Condition.Burning {
		return
	}
	body.Condition.Burning = true
	body.Condition.Fuse = 10 + 20*roll(seed, slot, tick, 12)
	body.Damage.Leak += 1
}

// Extinguish discharges the aircraft's one fire extinguisher bottle (NATOPS
// 2.14.4): into the engine bay whose fuel is secured, where it puts the fire
// out at once - the engine stays dead. Shared between two bays the agent is
// too thin to put either out. It reports whether a fire went out.
func Extinguish(body *Body, secure [2]bool) bool {
	if secure[0] == secure[1] {
		return false
	}
	bay := 0
	if secure[1] {
		bay = 1
	}
	out := body.Condition.Fire[bay] > 0
	body.Condition.Fire[bay] = 0
	return out
}

// weakest finds the wing whose inboard elements carry the most damage,
// returning its surface index and the worst inboard health (1 = pristine).
func weakest(body *Body) (int, float64) {
	surface, health := -1, 1.0
	base := 0
	for si := range body.Airframe.Surfaces {
		s := &body.Airframe.Surfaces[si]
		if s.Kind == flight.Wing {
			inboard := 1.0
			for ei := 0; ei < len(s.Elements) && ei < 3; ei++ {
				loss := 0.0
				if body.Damage.Element != nil && base+ei < len(body.Damage.Element) {
					loss = body.Damage.Element[base+ei]
				}
				if 1-loss < inboard {
					inboard = 1 - loss
				}
			}
			if surface < 0 || inboard < health {
				surface, health = si, inboard
			}
		}
		base += len(s.Elements)
	}
	return surface, health
}

// shed tears off the outboard half of a wing: elements go, drag rises, the CG
// walks, mass leaves. Reports whether anything was left to tear - re-shedding a
// stump every tick piles up phantom drag and mass (#144).
func shed(body *Body, surface int) bool {
	s := &body.Airframe.Surfaces[surface]
	base := 0
	for si := 0; si < surface; si++ {
		base += len(body.Airframe.Surfaces[si].Elements)
	}
	if body.Damage.Element == nil {
		body.Damage.Element = make([]float64, flight.Elements)
	}
	torn := false
	for ei := len(s.Elements) / 2; ei < len(s.Elements); ei++ {
		if body.Damage.Element[base+ei] < 1 {
			torn = true
		}
		body.Damage.Element[base+ei] = 1
	}
	if !torn {
		return false
	}
	body.Damage.Drag += 0.15
	body.Damage.Shift.Z += -s.Side * 0.08
	body.Damage.Loss += 300
	return true
}

func clamp(v float64, low float64, high float64) float64 {
	return math.Min(math.Max(v, low), high)
}
