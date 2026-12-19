// Mochi world: Single-opponent bandit harness
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

// The SP joust opponent: the SAME brain the server flies, wrapped around a
// private two-craft arena (mirrored player at slot 0, bandit at slot 1). The
// client owns the player model, weapons, and damage; this owns the bandit.

package air

import (
	"math"

	"world/game"
	"world/games/air/aircraft"
	"world/games/air/battle"
	"world/games/air/flight"
	"world/games/air/round"
)

type Bandit struct {
	arena    *instance
	craft    *craft
	tick     uint64
	tank     float64       // spawn fuel, kg: the player's own load, so the single-player joust is fought on equal tanks
	aim      *round.Target // what the AMRAAM it launched this frame was handed of the player: nil for none, or a round sent with its seeker live
	hunting  bool          // that AMRAAM left with no estimate as a VISUAL shot after nothing, and hunts the circle about its boresight (#307)
	declared int           // the rounds the client declared (Menace), first in the arena's list: the brain's own launches follow them
}

// Stride is the menace wire's words per round (Menace).
const Stride = 10

// NewBandit builds the harness. Unknown levels fly as expert. `missiles` says
// whether the PLAYER can shoot, which the bandit's defensive doctrine reacts to
// (#211); `weapons` is the match's class, and "open" wakes the BVR brain.
// `hold` is the joust's weapons hold: true holds the brain's gun and missiles
// until either jet crosses the other's 3/9 line, the rule the server's joust
// and the client's own trigger keep; false is the BVR start, free from spawn.
func NewBandit(level string, seed uint64, sky string, night bool, missiles bool, weapons string, tank float64, hold bool) *Bandit {
	if weapons == "" {
		if missiles {
			weapons = "fox2"
		} else {
			weapons = "guns"
		}
	}
	environment := flight.Environment{Frame: setting.Frame, Chart: setting.Chart, Seed: seed}
	flares, chaff := load(weapons, !hold) // no hold is the BVR start, free from spawn
	mirror := &craft{player: game.Player{Name: "player", Slot: 0}, kind: "fa18c",
		model: flight.New(aircraft.Get("fa18c"), environment, flight.World{Sea: sea}), alive: true, flared: 1e9, clouded: 1e9}
	mirror.arm(flares, chaff)
	thought := mind(level)
	if thought == nil {
		thought = mind("expert")
	}
	thought.journal = &journal{} // one bot, and the only place a journal is ever allocated: the server's rosters fly without one
	thought.scripted = true      // single player's bandit flies the scripted doctrine; the server's rosters fly the planner
	fighter := &craft{player: game.Player{Name: "bandit", Slot: 1}, kind: "fa18c",
		model: flight.New(aircraft.Get("fa18c"), environment, flight.World{Sea: sea}), alive: true, flared: 1e9, clouded: 1e9,
		bot: true, brain: thought, lock: -1, loadout: bots_loadout(weapons)}
	fighter.arm(flares, chaff)
	if tank <= 0 {
		tank = bots_fuel(weapons) // what a server bot of this class carries; the client passed the player's own until 2026-10-12, and his choice may be the wrong one
	}
	tank = math.Min(tank, fighter.model.Airframe.Mass.Fuel) // the tank's capacity bounds the bandit's load as stores_fuel bounds a player's
	// A started joust, so free() and merge() hold the brain exactly as they hold
	// it on the server. The arena was a furball, whose weapons are always free:
	// the client held its own trigger and the bandit's gun, and the brain fired
	// heaters head-on through the merge nobody had reached.
	return &Bandit{
		arena: &instance{mode: "joust", started: true, merged: !hold, beyond: !hold, environment: environment, sky: sky, night: night,
			missiles: missiles || weapons == "open", weapons: weapons,
			aircraft: map[int]*craft{0: mirror, 1: fighter}},
		craft: fighter,
		tank:  tank,
	}
}

// Place resets the bandit to a fresh state (spawn or respawn) and clears the
// brain's per-life memory.
func (b *Bandit) place(words []float64) {
	b.craft.model.State = flight.Decode(words)
	b.craft.brain.reborn()
	b.craft.alive = true
}

// Air gives the bandit the air the player flies in: the single-player weather
// (wind, turbulence, cloud), with its seed so the gust field is the same one.
// It flew in still air, while the player drifted 62 kt downwind of it at
// 15,000 ft, and every forecast it made of him read that drift as his own
// manoeuvring. The arena keeps its own seed, which the brain's draws run on.
func (b *Bandit) Air(air flight.Environment) {
	air.Frame = b.arena.environment.Frame
	for _, c := range b.arena.aircraft {
		c.model.Environment = air
	}
}

// Reframe moves the bandit's whole arena into another frame: the client's own
// frame has moved, and the bandit, its rounds and the brain's memories go
// with it.
func (b *Bandit) Reframe(frame flight.Frame) {
	b.arena.reframe(frame)
}

// Pace sets the seconds each of the bandit's model steps covers: Dt, or as much
// as 1/60 s under single player's time compression, as the pilot's own model.
// A brain tick stays 1/60 s and takes as many steps as fill it.
func (b *Bandit) Pace(seconds float64) {
	b.craft.model.Interval = seconds
}

// Spawn places the bandit fresh: trimmed on the velocity, engines spooled,
// clean airframe — the client's joust merge entry and every respawn.
func (b *Bandit) Spawn(position, velocity flight.Vec3) {
	// Level, not a hand-rolled literal: a nose-on-velocity spawn carries zero
	// alpha, sits off trim, and rides the barely-damped phugoid - accidental
	// gun-target armour.
	// Its stores hung first, as the server re-arms every jet before laying it
	// down: the bare model carries only the wingtip rails, so the bandit flew a
	// heater joust 1,100 kg light, at 7.5 g where its weight allows 6.6, until
	// its first launch hung the rest of its missiles on it.
	b.craft.rearm()
	s := &b.craft.model.State
	*s = flight.Level(b.craft.model, position, velocity, velocity.Length(), b.tank)
	s.Engine[0] = flight.EngineState{Spool: 0.9}
	s.Engine[1] = flight.EngineState{Spool: 0.9}
	b.craft.arm(b.arena.dispenser())
	b.craft.flared = 1e9
	b.craft.brain.reborn()
	b.craft.alive = true
}

// Mirror updates the player's reflection: encoded state words, whether the
// player is firing (tracer perception), whether the player still flies, and
// whether his radar holds an STT on the bandit, fed or on memory. The brain
// hears that lock as a server bot hears a player's: its warning receiver's
// spike, which the crank reads, and the paint its own jammer answers (#246).
func (b *Bandit) Mirror(words []float64, firing bool, alive bool, locked bool) {
	reflection := b.arena.aircraft[0]
	reflection.model.State = flight.Decode(words)
	reflection.latest.Fire = firing
	reflection.alive = alive
	reflection.emitter, reflection.lock = 0, -1
	if locked {
		reflection.emitter, reflection.lock = 2, 1
	}
}

// Search says whether the player's radar is radiating with no lock on the
// bandit, a search the expert and the superhuman take for a track-while-scan
// shot already on its way, as a server bot takes a human's (#338). Called after
// Mirror, whose lock it leaves standing.
func (b *Bandit) Search(on bool) {
	if reflection := b.arena.aircraft[0]; on && reflection.emitter == 0 {
		reflection.emitter = 1
	}
}

// Radiate says whether the player's jammer is radiating this frame, armed and
// painted as the client judges it: the server's loud truth, so the bandit's
// radar starves on it outside burnthrough as a server bot's does.
func (b *Bandit) Radiate(loud bool) {
	b.arena.aircraft[0].loud = loud
}

// Menace declares every missile in the air, ten words each (Stride):
// position, velocity, shooter (0 player, 1 bandit), phase (-1 live heater, -2
// already beaten, else the radar round's guidance phase), the round's number
// and its seconds since launch. Rebuilt every frame. The number is the
// client's own for the round, the same every frame it flies (#313): the brain
// keys what it holds of a round by it - its sighting of the launch, its
// notice of a heater, the lapse it drew for the beam - and a server bot's
// rounds carry theirs from the launch. Declared without, every round read as
// the first, and the reach the expert judged for the first round it saw fired
// it judged for each round after.
func (b *Bandit) Menace(words []float64) {
	b.arena.flying = b.arena.flying[:0]
	for at := 0; at+Stride <= len(words); at += Stride {
		shooter := 0
		if words[at+6] > 0.5 {
			shooter = 1
		}
		age := max(0, words[at+9])
		launcher := b.arena.aircraft[shooter] // the life each side flies now: the client's rounds are this match's, which has one
		m := &missile{shooter: shooter, target: 1 - shooter, life: missile_life, number: uint64(max(0, words[at+8])),
			launcher: launcher, deaths: launcher.deaths,
			position: flight.Vec3{X: words[at], Y: words[at+1], Z: words[at+2]},
			velocity: flight.Vec3{X: words[at+3], Y: words[at+4], Z: words[at+5]}}
		if phase := int(words[at+7]); phase >= 0 {
			// Life and Wrap are not optional (#135). round.Model.Step returns
			// false on Life <= 0, and round.Lethal's only loop exit is that
			// return, so a round mirrored with a flat battery made Lethal
			// answer false for EVERY geometry -- measured 0 credible ticks
			// across 2/8/18 km launches -- and counterfire's credibility gate
			// could never be satisfied in single player. The superhuman sat
			// silent under AMRAAM attack for the whole engagement. Fuel stays
			// zero deliberately: the client sends no remaining-propellant
			// word, and re-boosting a round that is already coasting would
			// flatter its arrival speed (measured: it changes no verdict at
			// 3, 12 or 30 km, so this is honesty, not tuning). Its battery
			// is what its flight has left of it, and its time the flight's.
			m.radar = &round.Model{Phase: phase, Position: m.position, Velocity: m.velocity, Time: age,
				Life: max(0, round.Battery-age), Fuel: 0, Environment: b.craft.model.Environment, Clock: b.craft.model.State.Time - age} // the player's air, which Air gave the bandit's jet; its clock the session's at launch, so its wind is the wind it flies now
		} else if phase <= -2 {
			m.loose = true // seduced onto a flare, or gimballed off and gone ballistic
		}
		b.arena.flying = append(b.arena.flying, m)
	}
	b.declared = len(b.arena.flying)
}

// Coast flies a dead bandit for one frame: no thinking, stick free so the FCS
// holds attitude, throttle as the pilot left it, and a small standing roll so
// the jet spirals instead of gliding flat. The server's wrecks fly the same.
func (b *Bandit) Coast(lean float64) {
	b.tick++
	held := flight.Inputs{Throttle: b.craft.latest.Throttle, Reheat: b.craft.latest.Reheat, Lean: lean}
	b.craft.latest = held
	for substep := 0; substep < 4; substep++ {
		b.craft.model.Step(held)
	}
}

// Step advances the bandit one 60 Hz frame and reports what left the aircraft:
// the trigger, a flare, an AMRAAM, a heater, and a chaff bloom. The client
// flies every round the brain launches.
func (b *Bandit) Step() (fire bool, flare bool, launch bool, heater bool, chaff bool) {
	b.tick++
	// The single-player bandit drives think() directly rather than through
	// instance.Step, so it owns the per-tick arbiter allowance reset (#256).
	b.arena.rehearsals = 0
	b.arena.merge() // the mirror and the bandit, as they stand: the 3/9 crossing frees the brain's weapons before it thinks
	b.arena.think(1, b.craft, b.tick)
	b.arena.radiate(1, b.craft, b.tick) // its own jammer, after the brain has set the knob, as the server's tick settles it after minds()
	b.aim, b.hunting = nil, false
	for _, event := range b.arena.events {
		if event["kind"] == "flare" {
			flare = true
		}
		if event["kind"] == "chaff" {
			chaff = true // its own magazine and its own bloom (#43): the client stamps the chaff window without a flare
		}
		if event["kind"] == "fox3" {
			launch = true
			number, _ := event["number"].(uint64)                                     // the event's own round: a heater the same think launched after it has counted on past it
			for _, m := range b.arena.flying[min(b.declared, len(b.arena.flying)):] { // its own launches, never a round the client declared under the client's numbers (#313)
				if m.number == number && m.radar != nil && m.radar.Phase == round.Midcourse { // the round just launched, sent with an estimate
					b.aim = &round.Target{Position: m.radar.Estimate, Velocity: m.radar.Drift}
				}
				if m.number == number && m.radar != nil && m.radar.Boresight { // or with none, after nothing in the circle: the client's round must hunt it as this one does
					b.hunting = true
				}
			}
		}
		if event["kind"] == "missile" {
			heater = true
		}
	}
	b.arena.events = b.arena.events[:0]
	fed := b.craft.trigger(b.arena.free()) // the brain reads its belt (Load) and never presses dry; the hold is what can still mask the button, as on the server
	// A brain tick is 1/60 s however long the model's step: four at Dt, and one
	// when single player's time compression stretches the step to 1/60 s.
	for substeps := max(1, int(math.Round(1.0/60/b.craft.model.Stride()))); substeps > 0; substeps-- {
		b.craft.model.Step(fed)
	}
	b.craft.flared += 1.0 / 60
	b.craft.clouded += 1.0 / 60
	b.craft.release += 1.0 / 60
	return b.craft.latest.Fire, flare, launch, heater, chaff
}

// Aim reports what the AMRAAM the bandit launched this frame was handed of the
// player, which the client launches its round with: the STT's look at him, a
// lock on memory's last echo carried on, or its search track when his jammer
// denies the lock (#266). False when no round left, or one left with its
// seeker live and nothing to fly to.
func (b *Bandit) Aim() (round.Target, bool) {
	if b.aim == nil {
		return round.Target{}, false
	}
	return *b.aim, true
}

// Hunting reports whether the AMRAAM the bandit launched this frame left with
// no estimate as a VISUAL shot after nothing (#307): its seeker acts only on a
// jet inside the circle about its boresight, as release3 flies it on the
// server, and the client launches its round with that rule.
func (b *Bandit) Hunting() bool { return b.hunting }

// Loud reports whether the bandit's jammer is radiating this frame (#246): the
// client strobes the pilot's radar with it, starves his lock outside
// burnthrough and lets his AMRAAM home on it, as it does a remote's.
func (b *Bandit) Loud() bool { return b.craft.loud }

// Armed reports whether the bandit's ECM knob is at XMIT (#246, jam). The
// recording writes it, so a debrief sees the switch.
func (b *Bandit) Armed() bool { return b.craft.latest.Jammer }

// Free reports whether the joust's weapons are free: the merge has been made,
// or the match began without a hold. The client releases its own hold on it,
// so the player's trigger and the brain's open on the same frame.
func (b *Bandit) Free() bool { return b.arena.free() }

// Load sets the bandit's magazine. The single-player client keeps the belt
// (its fire_gun spends it, round by round, the same counter the HUD reads)
// and mirrors it in before each frame, so the core's recoil stops when the
// tracers do.
func (b *Bandit) Load(rounds int) { b.craft.ammunition = rounds }

// State exposes the bandit's flight state for the client to render.
func (b *Bandit) State() *flight.State { return &b.craft.model.State }

// Model is the bandit's flight model: the browser hands it the wake it flies
// through and lays the bandit's own from it.
func (b *Bandit) Model() *flight.Model { return b.craft.model }

// Instruments is the bandit's own instrument tail — the same five words the
// player's flight frame carries after its state (alpha, beta, load factor,
// Mach, calibrated airspeed) — so the client can record the bandit's
// telemetry from the indices it already uses for the ownship (#33 debrief).
func (b *Bandit) Instruments() (alpha, beta, nz, mach, cas float64) {
	m := b.craft.model
	return m.Alpha(), m.Beta(), m.Nz(), m.Mach(), m.Cas()
}

// Journal drains the brain's decision journal (journal.go) - the developer
// recording's view of what the arbiter weighed, how wrong its forecasts were,
// and how much of the wing its command asked for. Nil when no brain is flying.
func (b *Bandit) Journal() *Journal {
	if b.craft == nil || b.craft.brain == nil || b.craft.brain.journal == nil {
		return nil
	}
	drained := b.craft.brain.journal.drain(b.craft.brain.demand)
	return &drained
}

// Mode is the doctrine state the brain last chose (#212 flight recorder, and
// the #206 human-fight diagnostic). Empty for a drone with no brain.
func (b *Bandit) Mode() string {
	if b.craft == nil || b.craft.brain == nil {
		return ""
	}
	if b.craft.brain.mode == "script" {
		return b.craft.brain.play // the scripted doctrine's branch this tick (script.go)
	}
	return b.craft.brain.mode
}

// Wound mirrors the client's damage authority into the harness: the wasm battle
// hulk owns the bandit's damage, and copying it here is what lets the brain fly
// wounded (#130) on the honest degraded dynamics.
func (b *Bandit) Wound(damage flight.DamageState, condition battle.Condition) {
	b.craft.model.State.Damage = damage
	b.craft.condition = condition
}

// Throttle reports the brain's current commanded throttle: the client's fire
// cascade feeds engine fires on it, so the fire drill can actually starve
// them (a hardcoded cascade throttle would burn a drilling bandit forever).
func (b *Bandit) Throttle() float64 { return b.craft.latest.Throttle }

// Emitter reports the bandit's radar state for the player's RWR: the same
// craft field a server pose relays, driven by the same hunt.go.
func (b *Bandit) Emitter() int { return b.craft.emitter }

// Locked reports whether the bandit's STT holds the player, fed or coasting
// on memory: what its radar shows and the recording says.
func (b *Bandit) Locked() bool { return b.craft.emitter == 2 && b.craft.lock == 0 }

// Fed reports whether the bandit's radar supports a round at the player this
// tick: the datalink truth for a bandit-shot round the client is flying. Its
// STT holding him, fed: a lock the notch or a jammer starves coasts on
// memory, and paints nothing a round could be told; or the search track the
// expert and the superhuman shoot from (#313), fresh and out of the notch.
func (b *Bandit) Fed() bool {
	return b.Locked() && b.craft.brain.notching == 0 || b.arena.followed(b.craft, 0, b.tick)
}
