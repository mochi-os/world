// Mochi world: Bot radar and AMRAAM employment (BVR behaviours 1 and 2).
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

// A bot's radar drives the same craft fields a human's client reports - emitter
// and lock - so the pose wire, RWR escalation, fox3() and the datalink work
// against bots unchanged. Everything here is gated on the match's weapons
// class, so the fox2-pinned dogfight batteries never enter this file.

package air

import (
	"math"

	"world/games/air/battle"
	"world/games/air/flight"
	"world/games/air/round"
)

// press is the per-level BVR employment character. Depth positions the shot
// between the no-escape rung (0) and the maximum rung (1). Look is the
// shoot-look-shoot spacing in ticks. Salvo is how many rounds go before the
// look: the novice's pair, a single round for the disciplined tiers. Support
// keeps the STT on the target while a volley is in midcourse; the novice lets
// it go once its pair is away, and its rounds fly on to their last estimate.
// Withhold holds SEARCH and denies the STT until commit range; it never means
// radiating nothing.
type press struct {
	depth    float64
	look     uint64
	salvo    int
	support  bool
	withhold bool
}

func pressing(library int) press {
	switch {
	case library <= 1:
		return press{depth: 1.0, look: 120, salvo: 2, support: false, withhold: false}
	case library == 2:
		return press{depth: 0.7, look: 180, salvo: 1, support: true, withhold: false}
	default:
		// The expert and the machine share this rung, and the sharing is the
		// point. The machine used to withhold to 0.15 on its own branch, on
		// the reasoning that a perfect pilot can afford to hold for the
		// no-escape shot. Against a SYMMETRIC opponent that is a losing trade:
		// depth positions the shot between Escape and Max, so a lower one
		// fires LATER, and at a 30,000 ft head-on the expert's 0.35 puts its
		// missile away about 10 km of closure earlier -- every time. The
		// superhuman was therefore always the one defending first, and a jet
		// cranking off a launch warning is not pointing at anything it can
		// shoot. Measured at 48 seeds, superhuman v expert: 0.15 lost 18-29, 0.25
		// still lost 15-25, 0.35 neutralises at 21-21 (#106). BVR shot depth
		// cannot be a tier axis, so the machine's branch was left returning
		// exactly this struct and has now been deleted along with the flag it
		// switched on: the top two tiers differ by their human dials, not by
		// their doctrine.
		return press{depth: 0.35, look: 180, salvo: 1, support: true, withhold: true}
	}
}

// The bot's radar is the pilot's (apps/air/web/src/game/radar.ts): the same
// detection range by aspect and against the sea, the same doppler notch on the
// target's own speed along the line of sight with the sea behind it
// (round.Notched), one look per antenna frame at
// the same odds, a jammer outside burnthrough starving the lock as the notch
// does, and the same memory before a starved lock drops. The scan
// cone matches the seeker's gimbal constant, and in elevation it covers the
// pilot's default four bars, a beam each, about where the antenna points.
// hunt_test.go holds the two in step.
const (
	radar_base    = 55 * 1852.0 // m: beam-aspect range at which half the looks paint a fighter, 44 nm nose-on
	radar_clutter = 0.35        // how much of its range a target seen against the sea loses
	radar_hold    = 1.15        // an STT holds its lock out to this multiple of the detection range
	radar_memory  = 4 * 60      // ticks a starved STT coasts on memory before the lock drops
	radar_track   = 8 * 60      // ticks a search track stays good to shoot from without a fresh look, as a TWS trackfile does (radar.ts TRACK_AGE)
	radar_beam    = 0.0576      // rad: one bar's height, the beam's (3.3°)
	radar_bars    = 4           // the bars a bot's search stacks
	radar_sweep   = 112         // ticks per bar, ±70° at 75°/s
	radar_tilt    = 1.047       // rad: the antenna's elevation gimbal
	radar_commit  = 1.25        // the withholding tiers light the STT inside this multiple of the maximum rung
	radar_seam    = 10000.0     // m: inside this the tuned WVR arbiter owns the flight path and the crank yields
)

// radar_frame is the ticks per antenna frame, every bar swept once: one look at
// each target in the volume per frame.
const radar_frame = radar_bars * radar_sweep

// radar_reach is the most a pilot's search reaches off the horizontal, rad: the
// antenna tilted to its gimbal and the widest scan, six bars, half above it
// (radar.ts: TILT and count*BEAM/2).
const radar_reach = radar_tilt + 6*radar_beam/2

// aspect scales detection by the target's aspect: a beam-on fighter is the
// biggest reflector (1), nose or tail the smallest (0.8), and a near-stationary
// target has no meaningful aspect - the middle value.
func aspect(line flight.Vec3, velocity flight.Vec3) float64 {
	speed := velocity.Length()
	if speed < 20 {
		return 0.85
	}
	return 1 - 0.2*math.Abs(velocity.Dot(line))/speed
}

// detection is how far this target paints at all, this look. Its aspect is
// read off its track, as the pilot's radar (radar.ts) reads it: the two radars
// hold the same numbers, and in the match's breeze the drift moves the aspect
// term by up to 3% of the range.
func (i *instance) detection(a, c *craft) float64 {
	line, _ := i.bearing(a.model.State.Position, c.model.State.Position)
	return extent(line, c.model.State.Velocity, round.Clutter(i.environment, a.model.State.Position, c.model.State.Position))
}

// extent is the detection edge for a target on this line, flying this velocity,
// this much against the sea: past it no look paints, and radar_base, scaled
// the same way, is where half of them do.
func extent(line, velocity flight.Vec3, sea float64) float64 {
	return radar_base * aspect(line, velocity) * (1 - radar_clutter*sea) / radar_half
}

// radar_half is where probability gives even odds, as a fraction of the
// detection edge.
const radar_half = 0.55 + 0.45*(0.97-0.5)/(0.97-0.15)

// probability is the chance one frame's look paints a target at this span
// against its detection range: all but sure well inside, marginal at the edge.
func probability(span float64, detection float64) float64 {
	if span >= detection {
		return 0
	}
	if span < 0.55*detection {
		return 0.97
	}
	return 0.97 - (0.97-0.15)*(span-0.55*detection)/(0.45*detection)
}

// soar points a horizontal direction with the climb that walks the jet back to
// the BVR block. Altitude is the DLZ's biggest lever, and a level() aim under
// low g lets the jet sag until every rung collapses.
func soar(direction flight.Vec3, altitude float64) flight.Vec3 {
	d := level(direction)
	d.Y = clamp((bvraltitude-altitude)/4000, -0.1, 0.35)
	return d.Normalize()
}

// painted reports whether a bot's own radar paints this contact this look:
// radiating, inside the scan cone and out of the notch, and the frame's look
// landing at the odds its range against the detection range gives. Order dependency,
// deliberate: perception runs inside decide() at the skill's cadence and hunt()
// every tick after it, so last tick's emitter admits this tick's contacts.
func (i *instance) painted(a, c *craft, tick uint64) bool {
	if a.brain == nil || i.weapons != "open" || a.emitter < 1 {
		return false
	}
	if !c.alive || c.model == nil || !hostile(a, c) {
		return false
	}
	line, span := i.bearing(a.model.State.Position, c.model.State.Position)
	if a.model.State.Attitude.Rotate(flight.Vec3{X: 1}).Dot(line) < round.Gimbal || round.Notched(i.environment, a.model.State.Position, c.model.State.Position, c.model.State.Velocity) {
		return false
	}
	if math.Abs(math.Asin(clamp(line.Y, -1, 1))-i.antenna(a, tick)) > radar_bars*radar_beam/2 {
		return false // above or below the bars
	}
	pair := uint64(a.player.Slot)*131 + uint64(c.player.Slot)
	return battle.Roll(i.environment.Seed, pair, tick/radar_frame, 0x72616461) < probability(span, i.detection(a, c)) // stable through a frame: one look, however often perception asks
}

// antenna is the elevation a bot points its search at: its target's last
// known position carried on to now, as the pilot's TWS follows the L&S, and
// level when it has none - the bars then reach well past any block split at
// the ranges a fighter first paints.
func (i *instance) antenna(a *craft, tick uint64) float64 {
	b := a.brain
	t, found := b.known[b.target]
	if b.target < 0 || !found || tick < t.when {
		return 0
	}
	where := t.position.Add(t.velocity.Scale(float64(tick-t.when) / 60))
	line, _ := i.bearing(a.model.State.Position, where)
	return clamp(math.Asin(clamp(line.Y, -1, 1)), -radar_tilt, radar_tilt)
}

// trackable reports whether a bot's radar can hold an STT on the prey, on the
// jet as it is: inside the gimbal cone, inside the detection range - or
// radar_hold of it for a lock already held - and fed, or starved for no
// longer than the memory, after which the lock drops. The notch starves it,
// and so does a jammer radiating from outside burnthrough: without that the
// jammer cost its pilot home-on-jam against a bot's round and denied the
// bot nothing.
func (i *instance) trackable(a, prey *craft, locked bool, tick uint64) bool {
	line, _ := i.bearing(a.model.State.Position, prey.model.State.Position)
	held := i.tracked(a, prey, locked, tick, &a.brain.notching)
	return a.model.State.Attitude.Rotate(flight.Vec3{X: 1}).Dot(line) >= round.Gimbal && held
}

// tracked is the range and starvation half of an STT, a bot's and a human's
// alike: inside the detection range - or radar_hold of it for a lock already
// held - and fed, or starved for no longer than radar_memory. The notch
// starves it, and so does a jammer radiating from outside burnthrough.
// notching keeps the tick the starvation began, 0 while the lock is fed. A
// fed look is kept as the radar's echo (a.fix), which is all a lock on memory
// knows of him.
func (i *instance) tracked(a, prey *craft, locked bool, tick uint64, notching *uint64) bool {
	_, span := i.bearing(a.model.State.Position, prey.model.State.Position)
	reach := i.detection(a, prey)
	if locked {
		reach *= radar_hold
	}
	starved := round.Notched(i.environment, a.model.State.Position, prey.model.State.Position, prey.model.State.Velocity) || (prey.loud && span > round.Burnthrough)
	if !locked || !starved {
		*notching = 0
	} else if *notching == 0 {
		*notching = tick
	}
	if span <= reach && !starved {
		a.fix = echo{prey: prey, deaths: prey.deaths, position: prey.model.State.Position, velocity: prey.model.State.Velocity, time: prey.model.State.Time}
	}
	return span <= reach && (!starved || (*notching > 0 && tick-*notching <= radar_memory)) // a fresh lock never starts starved
}

// echo is a radar's last fed look at a jet: which, in which of its lives
// (its deaths then), where it was, how it flew and when (its model time). A
// lock the notch or a jammer starves coasts on it.
type echo struct {
	prey     *craft
	deaths   int
	position flight.Vec3
	velocity flight.Vec3
	time     float64
}

// recent is the echo of prey carried on to time, where it is one a lock now
// held can have taken (#252): of this prey in its present life, and no older
// than the memory a starved lock coasts on (the tick of its last fed look,
// and radar_memory ticks starved after it). A lock starved since it formed
// has none, and a look from before the lock, or before he last died, is not
// what it saw of him.
func (e echo) recent(prey *craft, time float64) (round.Target, bool) {
	return e.within(prey, time, radar_memory)
}

// within is the echo of prey carried on to time, where it is of this prey in
// his present life and no more than limit ticks older than the tick it was
// taken on.
func (e echo) within(prey *craft, time float64, limit uint64) (round.Target, bool) {
	if e.prey != prey || e.deaths != prey.deaths || time-e.time > float64(limit+1)/60 {
		return round.Target{}, false
	}
	return e.at(time), true
}

// carry moves the echo through a motion of the frame it was taken in: a
// bot's radar looks in the frame the bot thinks in, which is laid again as it
// flies on.
func (e *echo) carry(r flight.Rigid) {
	if e.prey != nil {
		e.position, e.velocity = r.Point(e.position), r.Vector(e.velocity)
	}
}

// at is where the echo puts its jet at time, carried on by the velocity it
// had then: what a lock on memory hands a round, never the jet itself.
func (e echo) at(time float64) round.Target {
	return round.Target{Position: e.position.Add(e.velocity.Scale(time - e.time)), Velocity: e.velocity}
}

// fed reports whether a's STT was fed this tick: a lock the notch or a jammer
// starves coasts on memory, and paints nothing a round could be told.
func (a *craft) fed() bool {
	if a.brain != nil {
		return a.brain.notching == 0
	}
	return a.starved == 0
}

// searched is a bot's search track on a jammer it may shoot from (#266): his
// jammer outside burnthrough starves its STT, and a fresh one never forms, but
// its search still paints him, as the pilot's TWS paints a jamming bot and he
// fires from that track. Its own radar's track, not a call on the radio or a
// sighting alone: its radar painted him inside radar_track, and the latest
// look, by eye or radar, is carried on to now. False when he is not jamming, is
// inside burnthrough or outside the scan cone, or the radar is silent: no
// round goes at a jet abeam or behind.
func (i *instance) searched(a *craft, target int, tick uint64) (round.Target, bool) {
	prey := i.aircraft[target]
	seen, found := a.brain.known[target]
	if prey == nil || !prey.alive || prey.model == nil || !found || seen.heard || a.emitter < 1 || tick < seen.when || tick-seen.when > radar_track {
		return round.Target{}, false
	}
	if seen.painted == 0 || tick+1-seen.painted > radar_track {
		return round.Target{}, false // seen, but not by its radar, or not lately
	}
	if !prey.loud || i.span(a.model, prey.model) <= round.Burnthrough {
		return round.Target{}, false
	}
	if line, _ := i.bearing(a.model.State.Position, prey.model.State.Position); a.model.State.Attitude.Rotate(flight.Vec3{X: 1}).Dot(line) < round.Gimbal {
		return round.Target{}, false // outside the cone its search scans, as painted judges it
	}
	age := float64(tick-seen.when) / 60
	return round.Target{Position: seen.position.Add(seen.velocity.Scale(age)), Velocity: seen.velocity}, true
}

// radar_gimbal is the pilot's STT gimbal in azimuth off the nose (radar.ts
// GIMBAL, ±70°): wider than the cone the bots scan, and what a human's own
// radar breaks its lock at.
const radar_gimbal = 1.222

// locks holds every human's reported STT to what the radar the client flies
// can hold - inside its gimbal in azimuth and in elevation off the jet's own
// nose, inside its range, and out of the notch and a
// jammer's starvation past the memory - by the physics the bots' locks are
// held to. The lock was whatever the client said, so a modified client locked
// and fired on a jet behind it, far outside its scan or beaming in the notch,
// was handed that jet's exact position and velocity for its round, and the
// lock never broke. One that fails drops to search, so the AMRAAM's launch,
// its datalink and every RWR read only a lock the server has confirmed, and
// the pilot is told with an "unlock" event, or his own radar would go on
// showing the lock the server has dropped. It names the target too: by the
// time it arrives he may have locked another, which it does not break; and the
// sequence of the report the broken lock was judged on, so a client whose
// newer report has crossed it, retaking the same jet, can tell it is stale.
// At most
// one goes in each relay_cooldown, the latest broken lock held until it may; a
// lock the server goes on to hold takes back the one due for its target. Slot
// order, so two locks dropped in one tick are told the same way every run.
func (i *instance) locks(tick uint64) {
	for _, slot := range i.slots() {
		a := i.aircraft[slot]
		if a.bot {
			continue
		}
		if a.emitter == 2 && a.lock >= 0 {
			prey := i.aircraft[a.lock]
			if !a.alive || a.model == nil || prey == nil || !prey.alive || prey.model == nil || !i.gimballed(a, prey) || i.tilted(a, prey) || !i.tracked(a, prey, true, tick, &a.starved) {
				a.due, a.broken = a.lock+1, a.reported
				a.emitter, a.lock, a.starved = 1, -1, 0
			} else if a.due == a.lock+1 {
				a.due = 0
			}
		}
		if a.due > 0 && !cooling(a.unlocked, tick) {
			i.events = append(i.events, map[string]any{"kind": "unlock", "slot": slot, "target": a.due - 1, "sequence": a.broken})
			a.due, a.unlocked = 0, tick+1
		}
		if a.alive && a.model != nil && a.emitter == 1 {
			i.sweep(a)
		}
	}
}

// sweep keeps a human's search's last look at each jet his client reports as a
// track, where the server's physics says the search paints it (scanned): what a
// TWS shot on a trackfile coasting through a notch or past the detection edge
// is taken on (remembered).
func (i *instance) sweep(a *craft) {
	for _, target := range a.status.tracks {
		if _, ok := i.scanned(a, target); ok {
			prey := i.aircraft[target]
			if a.looks == nil {
				a.looks = map[int]echo{}
			}
			a.looks[target] = echo{prey: prey, deaths: prey.deaths, position: prey.model.State.Position, velocity: prey.model.State.Velocity, time: prey.model.State.Time}
		}
	}
}

// tilted reports whether the prey lies past the antenna's elevation gimbal,
// radar_tilt above or below the pilot's own nose: a lock's antenna points from
// the airframe, so a jet overhead holds while the nose is on him, and one
// straight above a level jet, or behind a jet pitched away, does not.
func (i *instance) tilted(a, prey *craft) bool {
	line, _ := i.bearing(a.model.State.Position, prey.model.State.Position)
	body := a.model.State.Attitude.Unrotate(line)
	return math.Abs(math.Atan2(body.Y, body.X)) > radar_tilt
}

// gimballed reports whether the prey sits inside the pilot's radar gimbal: its
// bearing off the nose, both laid flat in the level under the jet as the
// client's radar measures azimuth against its heading.
func (i *instance) gimballed(a, prey *craft) bool {
	line, _ := i.bearing(a.model.State.Position, prey.model.State.Position)
	up := a.model.Up()
	flat := func(v flight.Vec3) flight.Vec3 { return v.Subtract(up.Scale(v.Dot(up))) }
	nose, toward := flat(a.model.State.Attitude.Rotate(flight.Vec3{X: 1})), flat(line)
	if nose.Length() < 1e-6 || toward.Length() < 1e-6 {
		return true // straight up or down: no azimuth to judge, as the client has none
	}
	return math.Acos(clamp(nose.Normalize().Dot(toward.Normalize()), -1, 1)) <= radar_gimbal
}

// incoming reports whether a radar round is a threat to a jet: its seeker
// painting it, as the RWR hears it, and the round still closing. One that has
// gone by flies on until its battery dies, and defending against that held an
// expert in the notch for 50 s, five rounds aboard, while the pilot who fired it
// closed and shot again. A Loose round has nothing in its seeker and flies
// ballistic, so it paints no one, as radiate() and jam() judge it (#221).
func (i *instance) incoming(m *missile, position, velocity flight.Vec3) bool {
	if m.radar == nil || (m.radar.Phase != round.Active && m.radar.Phase != round.Pitbull) {
		return false
	}
	line, _ := i.bearing(m.position, position)
	return m.velocity.Subtract(velocity).Dot(line) > 0
}

// counterfire: a withholding tier forced defensive takes the one shot it has
// before committing to the notch, since its commit range arrives later than an
// aggressor's first credible shot. Full rack only - once anything has left the
// rails, normal doctrine owns the fight.
func (i *instance) counterfire(slot int, a *craft, tick uint64) {
	b := a.brain
	if i.weapons != "open" || a.amraams == 0 || !i.free() {
		return
	}
	if a.amraams != len(stores_amraams(a.loadout)) {
		return
	}
	if !pressing(b.skill.library).withhold {
		return
	}
	if b.countered >= b.alerted || (b.launched > 0 && tick-b.launched <= 60) {
		return
	}
	// The credibility gate: answer only a round that would still arrive
	// supersonic, or a max-range spray buys the one licensed round for free.
	credible := false
	for _, m := range i.flying {
		if m.target != slot || !i.incoming(m, a.model.State.Position, a.model.State.Velocity) {
			continue
		}
		if round.Lethal(*m.radar, round.Target{Position: a.model.State.Position,
			Velocity: a.model.State.Velocity}, 0.2) {
			credible = true
			break
		}
	}
	if !credible {
		return
	}
	target := b.target
	if target < 0 {
		return
	}
	prey := i.aircraft[target]
	if prey == nil || !prey.alive || prey.model == nil || !hostile(a, prey) {
		return
	}
	track, jammed := i.searched(a, target, tick) // his jammer denies the lock: the answer is off the search track (#266)
	if !jammed && !i.trackable(a, prey, false, tick) {
		return
	}
	_, span := i.bearing(a.model.State.Position, prey.model.State.Position)
	zone := round.Ladder(
		fired(a),
		round.Target{Position: prey.model.State.Position, Velocity: prey.model.State.Velocity},
		a.model.Environment, a.model.State.Time) // the air the jet flies, which the round will
	if span > zone.Max || span < zone.Minimum {
		return
	}
	launched := false
	if jammed {
		launched = i.fox3_track(slot, a, target, track)
	} else {
		a.emitter, a.lock = 2, target
		launched = i.fox3(slot, a, false)
	}
	if launched {
		if !i.cheat.ammunition {
			a.amraams--
			a.model.Stores(a.attach())
		}
		a.release = 0
		b.supported = tick
		b.countered = tick
	}
}

// hunt is a bot's whole BVR offence, run every tick from think() between decide
// and steer: hold the emitter state, take the DLZ-judged shot through fox3(),
// and crank while an own round wants datalink. The only range floor is
// Zone.Minimum.
func (i *instance) hunt(slot int, a *craft, tick uint64) {
	b := a.brain
	if i.defend(slot, a, tick) {
		// Defence owns the flight path; the radar drops to search (silence with an
		// empty rack) - a beaming defender cannot hold an STT anyway.
		i.counterfire(slot, a, tick)
		if a.amraams > 0 && i.missiles {
			a.emitter, a.lock = 1, -1
		} else if a.emitter != 0 {
			a.emitter, a.lock = 0, -1
		}
		return
	}
	if i.weapons != "open" {
		// A fox2 or guns match never radiates. The gate is the EQUIPMENT, not the
		// rounds remaining: a Winchester bot keeps its radar and its picture, or the
		// pair goes blind and the fight never ends.
		if a.emitter != 0 {
			a.emitter, a.lock = 0, -1
		}
		return
	}

	target := b.target
	prey := (*craft)(nil)
	if target >= 0 {
		prey = i.aircraft[target] // a map: absent slots read nil, no bounds to check
	}
	seen, found := b.known[target]
	if prey == nil || !prey.alive || prey.model == nil || !hostile(a, prey) || !found {
		a.emitter, a.lock, b.notching = 1, -1, 0 // armed and wanting: search — this is what lets painted() bootstrap the first contact
		if b.contacted > 0 && tick-b.contacted < 10800 {
			// Investigate the last contact: a mutual defence staleness both pictures at
			// once, and the course a defence ends on points at the beam, not the fight.
			// Three minutes of memory lets the pair re-commit.
			b.lane = flight.Vec3{}
			to := b.contact.Subtract(a.model.State.Position)
			if to.Length() > 1 {
				b.aim = soar(to.Normalize(), a.model.State.Position.Y)
				b.g = 2
			}
		} else if b.mode == "cruise" {
			// Hold the lane: with nothing known, cruise walks every bot onto the same
			// patrol track and the joust becomes a tail-chase that never closes. An
			// armed searcher flies the course it is on, taken as the search begins.
			// Re-read from its own track every tick, it turned with every crab: in the
			// trades a novice opening a BVR joust walked thirty degrees downwind in two
			// minutes, its target slid off the radar's scan, and it never locked.
			if b.lane == (flight.Vec3{}) && a.model.State.Velocity.Length() > 1 {
				b.lane = level(airflow(&a.model.State, a.model.Environment)) // the heading it flies, onto which the aim is flown
			}
			if b.lane != (flight.Vec3{}) {
				b.aim = soar(b.lane, a.model.State.Position.Y)
				b.g = 1.4
			}
		}
		return
	}
	b.lane = flight.Vec3{} // a contact: the next search takes the course it is on then

	nose := a.model.State.Attitude.Rotate(flight.Vec3{X: 1})
	locked := a.emitter == 2 && a.lock == target
	trackable := i.trackable(a, prey, locked, tick)

	// The picture flown and fought from: the STT's live track while the lock
	// holds, otherwise the last look carried on by its velocity - a notch, a
	// drag or a turn out of the scan costs the bot the picture, not only the
	// lock.
	position, velocity := prey.model.State.Position, prey.model.State.Velocity
	if !locked || !trackable {
		age := float64(tick-seen.when) / 60
		position, velocity = seen.position.Add(seen.velocity.Scale(age)), seen.velocity
	} else if !a.fed() && a.fix.prey == prey {
		held := a.fix.at(prey.model.State.Time) // a lock on memory: the radar's last echo, carried on
		position, velocity = held.Position, held.Velocity
	}
	b.contact, b.contacted = position, tick
	line, span := i.bearing(a.model.State.Position, position)

	// The DLZ, refreshed at most once a second: the same arithmetic the
	// human HUD shows, so bot and human judge every shot by one truth.
	if tick-b.assessed >= 60 || b.assessed == 0 {
		b.assessed = tick
		b.zone = round.Ladder(
			fired(a),
			round.Target{Position: position, Velocity: velocity},
			a.model.Environment, a.model.State.Time) // the air the jet flies, which the round will
	}

	d := pressing(b.skill.library)
	committed := span <= b.zone.Max*radar_commit
	unsupported := false // a tier that does not support its shots, its volley away and still in midcourse
	if !d.support && b.volley >= d.salvo {
		for _, m := range i.flying {
			if m.radar != nil && m.shooter == slot && m.target == target && m.radar.Phase < round.Active {
				unsupported = true
				break
			}
		}
	}
	if trackable && (committed || !d.withhold) && !unsupported {
		a.emitter, a.lock = 2, target
	} else {
		// Search: the target is in the notch, outside the cone, the
		// disciplined tiers are denying the hard-lock warning until
		// commit, or the novice has let its volley go unsupported. Losing a
		// track mid-support is fly_radar's business - the round coasts on
		// memory and goes active on schedule.
		a.emitter, a.lock = 1, -1
	}

	// The shot: STT up, inside the depth-positioned rung, above the
	// physics floor, spaced from the last launch of either magazine.
	// Everything else — fratricide, capacity, the lock's validity — is
	// fox3()'s to judge, the same as a human squeeze.
	if b.futiled != target {
		b.futiled, b.futile = target, 0
	}
	spaced := a.release > float64(d.look)/60 && (b.launched == 0 || tick-b.launched > 60)
	if b.skill.library >= 3 && b.futile >= 2 && span > radar_seam {
		// The LEARN half of the look: two rounds have already died against this
		// target's defence and the ladder cannot see why, so hold the rest of the
		// rack for the merge instead of feeding the same defence.
		spaced = false
	}
	// The LOOK of shoot-look-shoot: a volley of the tier's salvo, then nothing
	// more until every round of it has gone pitbull or died. The disciplined
	// tiers watch one round home before committing the next; the novice fires
	// a pair, the pilot's habit that wastes rounds without emptying the rack in
	// the opening exchange.
	pending := false
	for _, m := range i.flying {
		if m.radar != nil && m.shooter == slot && m.radar.Phase < round.Pitbull {
			pending = true
			break
		}
	}
	if !pending {
		b.volley = 0
	}
	if b.volley >= d.salvo {
		spaced = false
	}
	// Against a jammer outside burnthrough the STT starves on him and a fresh
	// one never forms, so a bot that shot only on its lock got a lock, and a
	// shot, for the four seconds of memory in each cycle of his jammer's hold
	// (#266). It shoots from its search track then, as the pilot shoots a
	// jamming bot from his TWS: the round is handed the track and homes on the
	// jamming.
	track, jammed := round.Target{}, false
	if a.emitter == 1 {
		track, jammed = i.searched(a, target, tick)
	}
	if a.amraams > 0 && ((a.emitter == 2 && a.lock == target) || jammed) && i.free() && spaced {
		want := b.zone.Escape + d.depth*math.Max(b.zone.Max-b.zone.Escape, 0)
		// THE SHOT HAS A HEADING, not just a range (#217). The window above is
		// pure range, and fox3() checks the magazine, the emitter, the lock and
		// the team - nothing anywhere in the AMRAAM path asked where the target
		// sat relative to the nose. Measured over 12 BVR seeds, superhuman v
		// expert: both released at the same distance (13,282 m against 13,735 m)
		// and the same depth in the window (51% against 40%), but the machine
		// fired with the target 40.9 degrees off the nose against the expert's
		// 22.9, and converted 0.057 kills per round against 0.209. A round
		// inherits the shooter's velocity (round.New), so one released well off
		// boresight turns hard off the rail and spends the energy it needed for
		// the endgame.
		//
		// The limit READS THE LADDER rather than picking a degree: round.Ladder
		// already flies a virtual round and reports the ranges from which it
		// arrives, so shrinking the usable window by the cosine of the angle
		// asks that same question of this heading - a shot 40 degrees off must
		// be that much closer to carry. It is the heater gate's lesson (#48,
		// #47: a launch gate that reads only tone or only range endorses shots
		// the weapon cannot fly), and it is a DOCTRINE number shared by every
		// tier, not a tier axis - #106 established that BVR shot quality cannot
		// be one.
		if span > 1 {
			if line.Dot(nose) > 0 {
				// Half the cosine's bite, not all of it. The full cos(off) fixed
				// the top rung (superhuman v expert 1-5 -> 5-1) but cost the expert
				// six wins against the intermediate at 48 seeds (33-13 -> 27-21): an
				// off-angle shot is worse, not worthless, and the AMRAAM has a
				// datalink and its own radar to recover what the turn costs.
				want *= 0.5 + 0.5*line.Dot(nose)
			} else {
				want = 0 // behind the wing there is no shot at all
			}
		}
		launched := false
		if span <= want && span >= b.zone.Minimum {
			if jammed {
				launched = i.fox3_track(slot, a, target, track)
			} else {
				launched = i.fox3(slot, a, false)
			}
		}
		if launched {
			if !i.cheat.ammunition {
				a.amraams--
				a.model.Stores(a.attach())
			}
			a.release = 0
			b.supported = tick
			b.volley++
		}
	}

	// The crank: while an own round is in midcourse beyond the merge seam, offset
	// the nose toward the gimbal edge - closure drops, the lock survives, the
	// datalink holds. It serves spike awareness too. Inside the seam the WVR
	// arbiter owns the flight path and this yields; the trigger stays live. The
	// bot cranks on its picture, but the seam is the range, as the defence judges
	// it: a last look carried on past the target's turn read beyond the seam with
	// the jet five kilometres off, and the crank took the merge from the arbiter.
	if span > radar_seam && i.span(a.model, prey.model) > radar_seam && b.skill.library >= 2 {
		// The novice does not crank: it keeps pressing straight after launch, which
		// keeps its own geometry honest as well as its toolkit incomplete.
		overlay := false
		for _, m := range i.flying {
			if m.radar != nil && m.shooter == slot && m.target == target && m.radar.Phase < round.Active {
				overlay = true
				break
			}
		}
		if !overlay && b.skill.library >= 3 {
			// Spiked on the approach: fly the offset, deny him the clean
			// geometry.
			for other, c := range i.aircraft {
				if other != slot && c.alive && hostile(a, c) && c.emitter == 2 && c.lock == slot {
					overlay = true
					break
				}
			}
		}
		if overlay {
			side := 1.0
			if b.turning < 0 {
				side = -1
			}
			crank := soar(flight.Vec3{
				X: line.X*math.Cos(side*0.7) - line.Z*math.Sin(side*0.7),
				Y: 0,
				Z: line.X*math.Sin(side*0.7) + line.Z*math.Cos(side*0.7),
			}, a.model.State.Position.Y)
			b.aim = crank
			b.g = 3
			b.cranked = tick
		}
	}
}

// poise is the per-level defensive execution character. The syllabus is
// knowledge-uniform from the intermediate up - beam, dispense, re-square - and only
// execution separates the levels. The novice never beams, and drags only in a
// short panic (flinch).
type poise struct {
	tolerance float64 // beam error bound, radians: sampled once per engagement
	cadence   uint64  // ticks between re-squares; the beam drifts in between
	lapse     float64 // chance this engagement's defence reverts to drag
}

func poising(library int) poise {
	switch {
	case library == 2:
		// Measured against the BVR stand-in over 72 jousts (2026-10-21): at a
		// 0.5 rad tolerance and a lapse one engagement in four the pilot beat the
		// intermediate 34-38, where the target is that the intermediate wins most.
		// Here it wins 52-20; the shot depth instead, 0.7 to 0.5, gave 44-28.
		return poise{tolerance: 0.3, cadence: 300, lapse: 0.12}
	case library >= 3:
		return poise{tolerance: 0.17, cadence: 150, lapse: 0.08}
	default:
		return poise{} // the novice never beams; the zero value is unused
	}
}

// flinch is how long the novice turns tail from a radar round once it has
// noticed the warning, ticks: its panic.
const flinch = 6 * 60

// chance is a deterministic per-engagement roll, seeded like the flare
// rolls: same instance, slot, round and salt — same outcome, every replay.
func chance(seed uint64, slot int, number uint64, salt uint64) float64 {
	x := seed ^ uint64(slot)*0x9E3779B97F4A7C15 ^ number*0xBF58476D1CE4E5B9 ^ salt*0x94D049BB133111EB
	x ^= x >> 30
	x *= 0xBF58476D1CE4E5B9
	x ^= x >> 27
	x *= 0x94D049BB133111EB
	x ^= x >> 31
	return float64(x>>11) / float64(1<<53)
}

// defend is behaviour 3: the reaction to an inbound radar round, from the
// moment a human's RWR calls MISSILE (the round past Active). Returns true
// while the defence owns the flight path. Beam then dispense, degraded by the
// poise dials.
func (i *instance) defend(slot int, a *craft, tick uint64) bool {
	b := a.brain
	var threat *missile
	span := math.MaxFloat64
	inbound := 0 // radar rounds active against me: the ones behind the nearest each want their share of the chaff (#43)
	for _, m := range i.flying {
		if m.target != slot || !i.incoming(m, a.model.State.Position, a.model.State.Velocity) {
			continue
		}
		inbound++
		if _, d := i.bearing(a.model.State.Position, m.position); d < span {
			span, threat = d, m
		}
	}
	if threat == nil {
		b.alerted, b.guarding, b.fled = 0, 0, 0
		return false
	}
	if b.alerted == 0 {
		b.alerted = tick
	}
	if float64(tick-b.alerted)/60 < b.skill.react {
		return false // not yet noticed: the reaction-delay dial is the skill's own reaction time
	}
	// Inside the merge the beam is no defence (#101): a shooter at two
	// kilometres arrives with his round, and the standoff notch hands him a
	// cold, predictable stern — under the #95 energy model eleven of fifteen
	// wide-BVR losses died mid-notch at ~2 km with rounds still aboard,
	// perfect perception keeping the machine on permanent defence while the
	// half-blind expert fought on. From the intermediate up, once any hostile is inside
	// the seam the WVR arbiter owns the flight path: fight the shooter, and
	// let the terminal evade break the round.
	if b.skill.library >= 2 {
		for other, c := range i.aircraft {
			if other == slot || c == nil || !c.alive || c.model == nil || !hostile(a, c) {
				continue
			}
			if _, d := i.bearing(a.model.State.Position, c.model.State.Position); d < 3000 {
				b.guarding = 0
				return false
			}
		}
	}
	if b.guarding != threat.number {
		// A fresh engagement: roll its character once, deterministically.
		b.guarding = threat.number
		p := poising(b.skill.library)
		b.lapse = chance(i.environment.Seed, slot, threat.number, 1) < p.lapse
		b.askew = (chance(i.environment.Seed, slot, threat.number, 2)*2 - 1) * p.tolerance
		b.squared, b.fled = 0, 0
	}

	line, _ := i.bearing(a.model.State.Position, threat.position)
	if b.skill.library <= 1 || b.lapse {
		// The drag: turn tail and run, dispensing in panic. Against a long
		// shot it is the strongest defence there is: held while the round
		// closed at all, it ran the novice 25-40 s from every long shot
		// the pilot took, a third of each fight a tail chase. The novice
		// holds it only for its panic, then turns back to the fight for
		// the rest of this round's flight, whether or not the round still
		// comes.
		if b.skill.library <= 1 {
			if b.fled == 0 {
				b.fled = tick
			}
			if tick-b.fled >= flinch {
				return false
			}
		}
		b.aim = level(line.Scale(-1))
		b.g = clamp(b.skill.pull*0.9, 2, 7.5)
		b.throttle, b.reheat = 1, 1
		b.mode = "drag"
		if a.clouded > 0.8 && a.chaff > 5*(inbound-1) {
			b.bloom = true // chaff, against a radar round: the split programme (#43) no longer spends flares here
		}
		return true
	}

	// The beam, re-squared at the cadence dial and drifting in between —
	// the LOS rotates as the round closes, so a held heading decays out of
	// the notch and gets reacquired: bought time, not a binary win.
	p := poising(b.skill.library)
	if b.squared == 0 || tick-b.squared >= p.cadence {
		b.squared = tick
		velocity := a.model.State.Velocity
		side := 1.0
		if velocity.Cross(line).Y < 0 {
			side = -1 // the perpendicular nearer the current course: no reversal mid-defence
		}
		angle := side * (math.Pi/2 + b.askew)
		sin, cos := math.Sin(angle), math.Cos(angle)
		b.beam = level(flight.Vec3{
			X: line.X*cos - line.Z*sin,
			Y: 0,
			Z: line.X*sin + line.Z*cos,
		})
	}
	b.aim = crab(b.beam, airspeed(&a.model.State, a.model.Environment), flight.Wind(a.model.State.Position, a.model.State.Time, a.model.Environment)) // the beam over the ground, which the notch is: the aim is flown through the air
	b.g = 4.5
	b.throttle, b.reheat = 1, 0
	b.mode = "notch"
	// A bloom is worth dispensing only outside the seeker's Resolve range, while
	// the jet crosses the round's line of sight at the speed of the cloud it
	// would leave, with the sea or the sky behind it (#258), and never into the
	// five cartridges each other inbound round will want. The 1.4 s cadence is
	// measured: waiting for the seeker's Hold to expire leaves half-second gaps
	// with no fresh cloud.
	cloud := round.Cloud(a.model.State.Position, a.model.State.Time, a.model.Environment)
	if a.clouded > 1.4 && span > round.Resolve && round.Beaming(threat.position, a.model.State.Position, a.model.State.Velocity.Subtract(cloud)) && a.chaff > 5*(inbound-1) {
		b.bloom = true
	}
	return true
}

// jam is a bot's ECM knob (#246), set every tick. At XMIT the set radiates
// only while a threat paints the jet - a hostile STT or a round's own seeker
// on it - and for jam_hold after (radiating), and from outside burnthrough it
// starves that lock, as the Hornet's deception jammer breaks a tracking
// radar's lock. A search or a TWS scan does not set it off and keeps his
// range, so the jammer denies only the lock, and a round in the air at a
// radiating jet homes on the jam (round.go), past the beam and the chaff. A
// bot whose lock a jammer denies shoots from its search track (searched,
// #266), as the pilot shoots a jamming bot from his TWS.
//
// By tier (#256): the novice never jams, so a new pilot learns BVR against
// locks that hold; the intermediate leaves the set at XMIT through every
// launch, so the rounds fired at it home on its jamming; the expert and the
// superhuman leave it in standby, since a pilot who shoots from TWS, or on the
// starved lock's memory, loses nothing to it and his round gains the jammer's
// exact position.
//
// Measured over 72 fights a tier against the stand-in pilot (2026-12-09,
// world 23c8da8 with #256-#258), the stand-in's wins against the expert and
// the superhuman: never jamming 12 and 10; XMIT until a launch was called, then
// REC after the tier's reaction and hand, 27 and 21; XMIT only while every
// radar locked on it stood beyond its own maximum range 19 and 17, beyond 1.25
// times it 18 and 14. Every rule that radiated lost fights to rounds homing on
// it: an expert that jammed until the call flew 8-40 s of each fight radiating
// with a home-on-jam round in the air at it.
//
// The rule reads the match, since the AMRAAM is the only radar round and it
// homes on a jammer: a match with radar rounds is a match against home-on-jam
// rounds, and one without has nothing the jammer would deny, its heater and
// gun fights well inside burnthrough. A radar round that does not home on a
// jammer, if one is added, takes the cost away, and the doctrine for it
// (decided 2026-12-10) is: the novice never jams; the intermediate's mistake is
// lateness, XMIT only once a launch at it is called, so the lock that guided
// the shot held until then, and on from there; the expert and the superhuman
// leave the set at XMIT all fight, since with nothing homing on the jamming it
// costs nothing at any range: outside burnthrough it starves the lock, inside
// it does nothing, and a radar close enough to lock them already has their
// bearing that the strobe gives away. A jet facing both kinds jams by the
// home-on-jam rule, so the rule then reads what each threat carries, not the
// match.
func (i *instance) jam(a *craft) bool {
	return i.weapons == "open" && a.brain.skill.library == 2 // the intermediate's set at XMIT; a heater or gun match has no radar round to deny a lock to
}
