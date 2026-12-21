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
// Tws keeps the radar in SEARCH beyond the seam, and shoots and supports from
// its track as the pilot's TWS does (#313): his warning receiver hears a
// search, never a lock or a launch, until the round's seeker wakes. Answer
// fires sooner once fired upon (#313): at the zone's maximum from then on,
// and a round for each round at it, over the look (owed).
type press struct {
	depth   float64
	look    uint64
	salvo   int
	support bool
	tws     bool
	answer  bool
}

func pressing(library int) press {
	switch {
	case library <= 1:
		return press{depth: 1.0, look: 120, salvo: 2, support: false}
	case library == 2:
		return press{depth: 0.7, look: 180, salvo: 1, support: true, answer: true}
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
		return press{depth: 0.35, look: 180, salvo: 1, support: true, tws: true, answer: true}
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
// its block. Altitude is the DLZ's biggest lever, and a level() aim under low g
// lets the jet sag until every rung collapses.
func soar(direction flight.Vec3, altitude, block float64) flight.Vec3 {
	d := level(direction)
	d.Y = clamp((block-altitude)/4000, -0.1, 0.35)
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
// known position carried on to now, as the pilot's TWS follows the L&S; with
// no target, the contact it is flying to investigate (hunt), as a pilot
// searching for a lost contact points the antenna at the altitude he last
// saw it at (#313: an expert searched level for a pilot 15,000 ft above it,
// outside its bars, and found him only by eye at 6.5 nm); and level when it
// has neither - the bars then reach well past any block split at the ranges
// a fighter first paints.
func (i *instance) antenna(a *craft, tick uint64) float64 {
	b := a.brain
	var where flight.Vec3
	if t, found := b.known[b.target]; b.target >= 0 && found {
		if tick < t.when {
			return 0
		}
		where = t.position.Add(t.velocity.Scale(float64(tick-t.when) / 60))
	} else if b.contacted > 0 && tick-b.contacted < 10800 {
		where = b.contact // the leg hunt flies to it holds the same three minutes
	} else {
		return 0
	}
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

// searched is a bot's search track it may shoot from and support a round on,
// as the pilot's TWS trackfile is his. The tiers that shoot from TWS (press
// tws, #313) use it always; the others only on a jammer (#266), whose jamming
// outside burnthrough starves their STT, and a fresh one never forms, but
// their search still paints him, as the pilot's TWS paints a jamming bot and
// he fires from that track. Its own radar's track, not a call on the radio or
// a sighting alone: its radar painted him inside radar_track, and the latest
// look, by eye or radar, is carried on to now. False when the tier needs a
// jammer and he is not jamming or is inside burnthrough, when he is outside
// the scan cone, or when the radar is silent: no round goes at a jet abeam or
// behind.
func (i *instance) searched(a *craft, target int, tick uint64) (round.Target, bool) {
	prey := i.aircraft[target]
	seen, found := a.brain.known[target]
	if prey == nil || !prey.alive || prey.model == nil || !found || seen.heard || a.emitter < 1 || tick < seen.when || tick-seen.when > radar_track {
		return round.Target{}, false
	}
	if seen.painted == 0 || tick+1-seen.painted > radar_track {
		return round.Target{}, false // seen, but not by its radar, or not lately
	}
	if !pressing(a.brain.skill.library).tws && (!prey.loud || i.span(a.model, prey.model) <= round.Burnthrough) {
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
			// Held only if this pass's lock is the one the last pass held: a
			// fresh one is held to the detection range and refused while
			// starved, as a bot's is, and the hold range and the memory are
			// for a lock the server has already held.
			held := a.confirmed == a.lock+1
			if !a.alive || a.model == nil || prey == nil || !prey.alive || prey.model == nil || !i.gimballed(a, prey) || i.tilted(a, prey) || !i.tracked(a, prey, held, tick, &a.starved) {
				a.due, a.broken = a.lock+1, a.reported
				a.emitter, a.lock, a.starved, a.confirmed = 1, -1, 0, 0
			} else {
				a.confirmed = a.lock + 1
				if a.due == a.lock+1 {
					a.due = 0
				}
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

// guided reports whether the jet a radar round is after hears the round's
// shooter holding it in an STT (#313): the warning receiver's lock, all a
// pilot knows of whether the round is guided. A human's TWS trackfile
// supports his round with nothing the receiver hears.
func (i *instance) guided(m *missile) bool {
	c, target := i.aircraft[m.shooter], i.aircraft[m.target]
	return c != nil && target != nil && c.alive && c.emitter == 2 && c.lock == m.target && hostile(target, c)
}

// sighting is what a bot held of a radar round's launch at it (#313). The
// expert and the superhuman picture the round leaving the rail of the shooter
// as their own picture had him then, fly it on each second, supported onto
// them while their warning receiver hears his lock (guided), and stop
// defending once it cannot reach them: their sensors judge the round, never
// its true state, which no pilot has. own is in the frame the brain thinks
// in, carried with it (rebase); the pictured round names its own frame, and
// follow carries it to the brain's.
type sighting struct {
	pictured *round.Model // the round as the bot pictures it; nil when it held no fresh picture of the shooter at the launch, so has no range to judge from and defends the round
	own      flight.Vec3  // where the bot was when the pictured round was last flown: it flies over the bot's path since, straight from there to here
	flown    uint64       // the tick the pictured round stands at
	judged   bool         // judged at least once: the first judgement comes once the round closes on the bot with its seeker awake
	verdict  uint64       // the tick of its last judgement
	beaten   bool         // its last judgement: the round cannot reach the bot flying straight at it at the speed the bot had
}

// sight records a radar round's launch at the expert or the superhuman, once
// per round. It knows of a launch only as its warning receiver does: from the
// shooter's lock on it as the round leaves the rail, or from the round's own
// seeker searching from the rail, as a VISUAL shot's does. A round fired off
// a TWS trackfile flies silent until its seeker wakes near the bot, and one
// it first sees after it left the rail (a VISUAL shot that took the bot in
// flight) was not seen fired either: it holds nothing to judge them by.
//
// The picture leaves the shooter where the bot's track of him has him now,
// at his speed off the rail, straight at the bot: a launch it hears is a
// round aimed at it, and that is the round's best case. Launched along the
// track's heading, the picture left up to 36 degrees off the real round when
// the track was a few seconds old or the shooter fired off his flight path,
// and lost the energy of the turn the real round never flew. Over 48 BVR
// fights (2026-12-14) it called a round beaten for 270 of the 5,069 seconds
// in which the round could still reach the bot, three of the twelve that
// killed it among them; launched at the bot, for 76 seconds and one. The
// price is fewer rounds dismissed that could not reach it: 392 of 1,048
// seconds against 632.
func (i *instance) sight(a *craft, m *missile, tick uint64) {
	b := a.brain
	if _, found := b.sightings[m.number]; found {
		return
	}
	if b.sightings == nil {
		b.sightings = map[uint64]*sighting{}
	}
	me := &a.model.State
	s := &sighting{own: me.Position, flown: tick}
	b.sightings[m.number] = s
	heard := i.guided(m) || m.radar.Phase == round.Active || m.radar.Phase == round.Pitbull
	t, found := b.known[m.shooter]
	if !heard || m.radar.Time > 0.25 || !found || t.when > tick || tick-t.when > radar_track {
		return
	}
	air := t.velocity.Subtract(t.blown)
	if air.Length() < 1 {
		return
	}
	shooter := t.position.Add(t.velocity.Scale(float64(tick-t.when) / 60))
	s.pictured = round.New(shooter, rail(me.Position.Subtract(shooter), air.Length()).Add(t.blown), &round.Target{Position: me.Position, Velocity: me.Velocity}, a.model.Environment, me.Time)
}

// follow flies a sighted round's picture on to now (#313), over the bot's
// own path since it was last flown, which it knows, as straight from where it
// was then to where it is: supported onto that path while the bot hears the
// shooter's lock, and coasting on its last estimate while it does not. It
// runs each second from the launch, before the round's seeker wakes as after,
// so the support follows the lock as the bot heard it; due flies it to now
// however little time has passed, for a judgement. A picture that reaches the
// bot is let go: flown on unfused it would pass and read beaten while the
// real round, launched from a little further than the picture had the
// shooter, is still seconds out, so the bot judges nothing more and defends
// while the round closes.
func (i *instance) follow(a *craft, m *missile, tick uint64, due bool) {
	s := a.brain.sightings[m.number]
	if s == nil || s.pictured == nil || tick <= s.flown || (!due && tick-s.flown < 60) {
		return
	}
	me, air := &a.model.State, a.model.Environment
	p := s.pictured
	if here := air.Theatre(); !p.Environment.Theatre().Same(here) {
		p.Carry(flight.Between(p.Environment.Theatre(), here), here)
	}
	const dt = 0.2
	elapsed := float64(tick-s.flown) / 60
	steps := math.Ceil(elapsed / dt)
	from, path := s.own, me.Position.Subtract(s.own)
	guided := i.guided(m)
	s.own, s.flown = me.Position, tick
	for k := 1.0; k <= steps; k++ {
		truth := round.Target{Position: from.Add(path.Scale(k / steps)), Velocity: path.Scale(1 / elapsed)}
		support := &truth
		if !guided {
			support = nil
		}
		if !p.Step(elapsed/steps, support, &truth) {
			return // spent: round.Lethal reads it beaten
		}
		if p.Position.Subtract(truth.Position).Length() <= 500 {
			s.pictured = nil // reached, as round.Lethal counts a reach
			return
		}
	}
}

// beaten reports whether the expert or the superhuman judges a radar round
// unable to reach it (#313), from its sighting of the launch: the pictured
// round, flown on to now (follow), is judged as round.Lethal judges a round
// against the bot flying level straight at it at the speed it has: the
// round's best case at that speed. Judged at the launch and then afresh once
// a second, so a round that fell short of the jet is defended again if the
// bot speeds up into its reach, and one whose picture is spent is beaten
// whatever the bot flies. A round the bot did not see fired is never beaten,
// and a beaten one is defended again in its last seconds (endgame).
// Before this it defended every round still closing, and a maddog from 43 nm
// that passed 23 km off held an expert in the notch for 99.6 s, 58.6% of the
// fight. With its picture supported all the way, the picture chased every
// turn the bot flew, lofted higher and bled: a novice's round that coasted
// while the superhuman cranked ran 8 km ahead of the picture and 100 m/s
// faster, and killed a superhuman that had judged it beaten 30 s before.
func (i *instance) beaten(a *craft, m *missile, tick uint64) bool {
	s := a.brain.sightings[m.number]
	if s == nil || s.pictured == nil {
		return false
	}
	me, air := &a.model.State, a.model.Environment
	if !s.judged || tick-s.verdict >= 60 {
		i.follow(a, m, tick, true)
		if s.pictured == nil {
			return false
		}
		p := s.pictured
		hot := level(p.Position.Subtract(me.Position)).Scale(airspeed(me, air)).Add(flight.Wind(me.Position, me.Time, air))
		s.judged, s.verdict = true, tick
		s.beaten = !round.Lethal(*p, round.Target{Position: me.Position, Velocity: hot}, 0.2)
	}
	if !s.beaten {
		return false
	}
	p := s.pictured
	near := flight.Between(p.Environment.Theatre(), air.Theatre()).Point(p.Position).Subtract(me.Position).Length()
	due := near / (p.Velocity.Length() + airspeed(me, air))
	return due > endgame || due > p.Life
}

// endgame is how many seconds out a beaten round is defended again (#313):
// its time to the bot at its own speed and the bot's, as if the bot flew
// straight at it, while its battery lasts that long. round.Lethal counts a
// round arriving below Mach 1 beaten, the launch zone's rule, and such a
// round still pulls a few g: a novice's AMRAAM the superhuman dismissed at
// 12.6 km arrived at 270 m/s, about 3.3 g at 25,000 ft, and killed it
// cruising at 2 g, the picture let go only 500 m out. The bot fights on while a beaten round closes, and beams
// it for its last seconds, where a slow round cannot follow a 4.5 g notch.
// Over 48 BVR fights of the superhuman against the novice (2026-12-14), two
// of thirteen deaths came from a round judged beaten with no end game, none
// with 8, 12 or 16 s: 10, 11 and 10 deaths in all, beaming 28.6%, 28.8% and
// 29.2% of the fight against 27.9% without.
const endgame = 12.0

// stoke is the energy floor of a bot's BVR legs (#313): the beam, the
// investigation of a lost contact and the search's lane. They fly in military
// power, and the beam held 4.5 g level while it squared up, so an expert at
// 25,000 ft notched at 93-110 kt and 33-36 degrees of alpha, and climbed to
// investigate at 100-130 kt: hunt runs after decide, so the rebuild reflex
// decide chose was overridden every tick. Below 0.8 of corner the burner
// lights, the pull eases to 2 g and the nose sits a little below the horizon,
// until the jet is back to corner. None of those legs needs a slow jet: the
// beam is a heading, and the search a course.
func stoke(a *craft) {
	b := a.brain
	speed, pace := equivalent(a.model), corner(a.model)
	if speed < 0.8*pace {
		b.stoked = true
	} else if speed >= pace && b.stoked {
		b.stoked = false
		b.reheat = 0 // back to the power the leg flew: the search legs set none of their own
	}
	if !b.stoked {
		return
	}
	b.throttle, b.reheat = 1, 1
	b.g = math.Min(b.g, 2)
	flat := flight.Vec3{X: b.aim.X, Z: b.aim.Z}
	if flat.Length() < 1e-6 {
		return
	}
	dip := 0.0
	if a.model.State.Position.Y > 1500 {
		dip = -0.1
	}
	if b.aim.Y > dip {
		b.aim = flat.Normalize().Add(flight.Vec3{Y: dip}).Normalize()
	}
}

// assail reads the radar rounds fired at a bot that it knows were fired
// (#313), as its warning receiver knows them: the shooter's lock on it as the
// round left the rail, a seeker searching from the rail, or a seeker woken on
// it. The first makes it a jet fired upon for the rest of its life, and each
// is a round it may answer with one of its own. A round fired off a TWS
// trackfile is known only once its seeker wakes.
func (i *instance) assail(slot int, a *craft, tick uint64) {
	b := a.brain
	for _, m := range i.flying {
		if m.radar == nil || m.target != slot {
			continue
		}
		if shooter := i.aircraft[m.shooter]; shooter == nil || !hostile(a, shooter) {
			continue
		}
		awake := m.radar.Phase == round.Active || m.radar.Phase == round.Pitbull
		if _, found := b.heard[m.number]; !found && (awake || (m.radar.Time <= 0.25 && i.guided(m))) {
			if b.heard == nil {
				b.heard = map[uint64]uint64{}
			}
			b.heard[m.number] = tick
		}
		if _, found := b.woken[m.number]; !found && awake {
			if b.woken == nil {
				b.woken = map[uint64]uint64{}
			}
			b.woken[m.number] = tick
		}
	}
}

// counterfire is the answer a bot forced onto the defensive fires before it
// turns away (#313): a round for the newest round it knows was fired at it,
// from the zone's maximum, over the look and the rack's lessons, while the
// target is still where its radar can shoot from and it has fired fewer
// rounds than it heard fired at it (owed). The tiers that shoot from TWS fire off their search
// track, the intermediate off its STT, or its search track on a jammer (#266).
func (i *instance) counterfire(slot int, a *craft, tick uint64) {
	b := a.brain
	d := pressing(b.skill.library)
	if i.weapons != "open" || a.amraams == 0 || !i.free() || !d.answer || !b.owed() {
		return
	}
	if a.release <= 1 {
		return // a second from its last launch of either magazine
	}
	target := b.target
	if target < 0 {
		return
	}
	prey := i.aircraft[target]
	if prey == nil || !prey.alive || prey.model == nil || !hostile(a, prey) {
		return
	}
	track, tracked := i.searched(a, target, tick)
	if !tracked {
		if d.tws || !i.trackable(a, prey, false, tick) {
			return
		}
		track = round.Target{Position: prey.model.State.Position, Velocity: prey.model.State.Velocity} // the STT's own measure of him
	}
	line, span := i.bearing(a.model.State.Position, track.Position)
	off := line.Dot(a.model.State.Attitude.Rotate(flight.Vec3{X: 1}))
	if off <= 0 {
		return // behind its wing line: no zone to fly first
	}
	zone := round.Ladder(fired(a), track, a.model.Environment, a.model.State.Time) // the air the jet flies, which the round will
	if span > zone.Max*(0.5+0.5*off) || span < zone.Minimum {
		return
	}
	launched := false
	if tracked {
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
		b.launches++
	}
}

// owed reports whether a bot owes an answer to a round it heard fired at it
// (#313): it has fired fewer radar rounds this life than it has heard fired at
// it. Every round it fires counts, its own shots as well as its answers, so
// two bots settle after one answer: his shot, mine back, and neither owes. A
// count of answers alone made each answer a debt the other side paid with an
// answer of its own, and two bots emptied both racks in most fights
// (superhuman v expert, 18.3 AMRAAMs a fight of 20 over 12 seeds); counting
// every round, 8.0. A pilot who fires on his own clock is answered round for
// round, his rounds still in the air or not.
func (b *brain) owed() bool {
	return b.launches < len(b.heard)
}

// aloft reports whether a radar round the bot fired at him is still reaching
// him as its fire control sees it (#313): not loose, which flies ballistic and
// threatens no one it must find, and not one its forecast has missing (reach).
// Pressed, the bot keeps one such round coming at him (hunt): a round fired
// at the zone's edge flies guided for a minute after he turns away, and one
// that counted for as long as it was guided held its fire for that minute.
// A round of a life it has lost is none of this one's.
func (i *instance) aloft(a *craft, slot, target int, tick uint64) bool {
	b := a.brain
	for _, m := range i.flying {
		if m.radar == nil || m.shooter != slot || m.launcher != a || m.deaths != a.deaths || m.target != target || m.radar.Phase == round.Loose {
			continue
		}
		last, found := b.reckoned[m.number]
		if !found || tick < last.tick || tick-last.tick >= 60 {
			if b.reckoned == nil {
				b.reckoned = map[uint64]reckoning{}
			}
			last = reckoning{tick: tick, reaching: i.reach(a, m, target, tick)}
			b.reckoned[m.number] = last
		}
		if last.reaching {
			return true
		}
	}
	return false
}

// reckoning is a bot's fire-control forecast of a round of its own: the tick
// it was made, and whether the round reaches him (aloft).
type reckoning struct {
	tick     uint64
	reaching bool
}

// reach is a bot's fire-control forecast for a round of its own (#313): the
// cockpit's time to go (round.Predict, as the weapon view shows it), the round
// flown on from where it is against the bot's track of him flying straight on.
// It reads nothing of the round's seeker. With no fresh track of him the
// cockpit has nothing to forecast against, and the round is counted reaching:
// the bot cannot shoot him then anyway.
func (i *instance) reach(a *craft, m *missile, target int, tick uint64) bool {
	t, found := a.brain.known[target]
	if !found || t.when > tick || tick-t.when > radar_track {
		return true
	}
	air := a.model.Environment
	carry := flight.Between(m.radar.Environment.Theatre(), air.Theatre())
	him := round.Target{Position: t.position.Add(t.velocity.Scale(float64(tick-t.when) / 60)), Velocity: t.velocity}
	return round.Predict(carry.Point(m.radar.Position), carry.Vector(m.radar.Velocity), m.radar.Time, him, air, m.radar.Clock).Impact >= 0
}

// hunt is a bot's whole BVR offence, run every tick from think() between decide
// and steer: hold the emitter state, take the DLZ-judged shot through fox3(),
// and crank while an own round wants datalink. The only range floor is
// Zone.Minimum.
func (i *instance) hunt(slot int, a *craft, tick uint64) {
	b := a.brain
	i.assail(slot, a, tick)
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
				b.aim = soar(to.Normalize(), a.model.State.Position.Y, bvraltitude)
				b.g = 2
				stoke(a)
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
				b.aim = soar(b.lane, a.model.State.Position.Y, bvraltitude)
				b.g = 1.4
				stoke(a)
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
	depth := d.depth
	// Pressed (#313), the expert and the superhuman: fired upon, or a hot
	// opponent radiating with no lock on them, whose track-while-scan shot
	// leaves the rail with no warning, so a pilot who knows the mode takes
	// him for already shooting. Against a lock the warning receiver hears
	// his launch, and being fired upon serves. The intermediate answers a
	// round with a round and holds to its depth.
	pressed := b.skill.library >= 3 && d.answer && len(b.heard) > 0 ||
		d.tws && prey.emitter == 1 && velocity.Dot(line) < -0.7*velocity.Length()
	if pressed {
		depth = 1 // he means to shoot, and a round in the air at him is what makes him defend
	}
	unsupported := false // a tier that does not support its shots, its volley away and still in midcourse
	if !d.support && b.volley >= d.salvo {
		for _, m := range i.flying {
			if m.radar != nil && m.shooter == slot && m.target == target && m.radar.Phase < round.Active {
				unsupported = true
				break
			}
		}
	}
	if trackable && !unsupported && (!d.tws || span <= radar_seam) {
		a.emitter, a.lock = 2, target
	} else {
		// Search: the target is in the notch, outside the cone, the tiers
		// that shoot from TWS are outside the seam, or the novice has let
		// its volley go unsupported. Losing a track mid-support is
		// fly_radar's business - the round coasts on memory and goes active
		// on schedule.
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
	// The answer (#313): a round for each round it knows was fired at it,
	// over the look and the rack's lessons, a second from its last launch
	// (owed).
	due := d.answer && b.owed()
	if due && a.release > 1 {
		spaced = true
	}
	if pressed && a.release > suppression && (b.launched == 0 || tick-b.launched > 60) && !i.aloft(a, slot, target, tick) {
		// Pressed, it keeps a round coming at him over the rack's lessons,
		// one reaching him at a time: a pilot with a round at him defends and does
		// not shoot, and one left alone fires every twenty seconds.
		spaced = true
	}
	// The search track (searched): the expert and the superhuman shoot from
	// it beyond the seam, as the pilot shoots from his TWS (#313), and the
	// others against a jammer outside burnthrough, where the STT starves on
	// him and a fresh one never forms, so a bot that shot only on its lock got
	// a lock, and a shot, for the four seconds of memory in each cycle of his
	// jammer's hold (#266): the round is handed the track and homes on the
	// jamming.
	track, tracked := round.Target{}, false
	if a.emitter == 1 {
		track, tracked = i.searched(a, target, tick)
	}
	if a.amraams > 0 && ((a.emitter == 2 && a.lock == target) || tracked) && i.free() && spaced {
		want := b.zone.Escape + depth*math.Max(b.zone.Max-b.zone.Escape, 0)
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
			if tracked {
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
			b.volley++
			b.launches++
		}
	}

	// Beyond the merge seam the BVR legs own the flight path; inside it the WVR
	// arbiter does, and these yield while the trigger stays live. The bot flies
	// them on its picture, but the seam is the range, as the defence judges it:
	// a last look carried on past the target's turn read beyond the seam with the
	// jet five kilometres off, and the crank took the merge from the arbiter.
	// A reflex decide() handed the controls to (#344) keeps them, as defence
	// does: the approach flew the novice's evade from a round 3 km off as a 2 g
	// climb along the line to the pilot. Each leg names itself, so the recorded
	// doctrine, the journal and the demand say what flew.
	if span > radar_seam && i.span(a.model, prey.model) > radar_seam && !reflexes[b.mode] {
		// The crank: while an own round is in midcourse, offset the nose toward
		// the gimbal edge - closure drops, the lock survives, the datalink holds.
		// It serves spike awareness too. The novice does not crank: it keeps
		// pressing straight after launch, which keeps its own geometry honest as
		// well as its toolkit incomplete.
		overlay := false
		if b.skill.library >= 2 {
			for _, m := range i.flying {
				if m.radar != nil && m.shooter == slot && m.target == target && m.radar.Phase < round.Active {
					overlay = true
					break
				}
			}
		}
		if !overlay && pressed {
			// Pressed (#313): a round may be coming that the warning receiver
			// never heard leave, so it flies the offset, as spiked, and the
			// turn onto the beam when the round wakes is the shorter.
			overlay = true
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
		block := bvraltitude
		if b.skill.library >= 3 && position.Y > block {
			// Level with him (#313): his rounds come down to a jet below him
			// with the height to spend, and its own climb to him with none.
			block = math.Min(position.Y, ceiling)
		}
		if overlay {
			side := 1.0
			if b.turning < 0 {
				side = -1
			}
			b.aim = soar(flight.Vec3{
				X: line.X*math.Cos(side*0.7) - line.Z*math.Sin(side*0.7),
				Y: 0,
				Z: line.X*math.Sin(side*0.7) + line.Z*math.Cos(side*0.7),
			}, a.model.State.Position.Y, block)
			b.g = 3
			if pressed {
				// In burner (#313): the speed it carries is the reach of the
				// round it answers with and the turn onto the beam it owes.
				b.throttle, b.reheat = 1, 1
			}
			b.mode, b.cranked = "crank", tick
		} else {
			// The approach (#342): with nothing to crank for it holds a line on
			// him at its block, as a pilot closing to his shot does. Left to the
			// arbiter, its plays rehearsed 2.5 s against a jet 80 km off differ
			// by noise: the novice flipped press, left and right at every
			// re-plan at 4-6 g in burner and lost 135 kt at 38-46 nm with
			// nothing near it. A modest pull holds the line; getting onto it,
			// back from the beam, takes a firm one, or the 2 g pull-out from a
			// 55 degree dive at 700 kt gave up 14,000 ft. Out of a dive it pulls
			// as hard as the tier does (#350): at the firm 4 g the novice took
			// 13 s to come out of its drag's 48 degree dive at 607 kt and gave
			// up 6,350 ft, ending 12,000 ft below the pilot.
			b.aim = soar(line, a.model.State.Position.Y, block)
			b.g = 2
			if path := airflow(&a.model.State, a.model.Environment); path.Length() > 1 {
				path = path.Normalize()
				if path.Dot(b.aim) < math.Cos(0.35) {
					b.g = 4
				}
				if math.Asin(clamp(b.aim.Y, -1, 1))-math.Asin(clamp(path.Y, -1, 1)) > 0.5 {
					b.g = b.skill.pull
				}
			}
			stoke(a)
			b.mode, b.approach = "approach", tick
		}
		b.demand.Law, b.demand.Corner, b.demand.Capped = b.g, b.g, b.g // the leg's own command is the whole stack, as a bypass's is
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

func poising(s skill) poise {
	switch {
	case s.library == 2:
		// Measured against the BVR stand-in over 72 jousts (2026-10-21): at a
		// 0.5 rad tolerance and a lapse one engagement in four the pilot beat the
		// intermediate 34-38, where the target is that the intermediate wins most.
		// Here it wins 52-20; the shot depth instead, 0.7 to 0.5, gave 44-28.
		return poise{tolerance: 0.3, cadence: 300, lapse: 0.12}
	case s.library >= 3 && s.machine:
		// The machine misjudges no beam and never lapses (#338): both are a
		// pilot's execution, and the superhuman carries no human factor
		// (skills). Rolled as the expert's they cost it most of its deaths:
		// over 24 fights the user's style won 10 against it, and 7 with 3
		// traded with the beam squared in the round's plane; with neither, 5
		// with 1 traded, every round that still killed it the second of two
		// closing 17-41 degrees apart, which no one beam notches. The expert
		// with them halved or the lapse gone still lost 7-9 (2026-12-16).
		return poise{cadence: 1}
	case s.library >= 3:
		// Re-squared every tick (#313). Only an active seeker is defended
		// (incoming), and it takes the jet on the first tick its radial speed
		// leaves the notch, holding it through every notch after (round.go). At
		// the speed the energy floor keeps (stoke) the notch is a band
		// asin(round.Notch/speed) wide, 12-20 degrees from 280 down to 180 m/s,
		// and the 2.5 s drift this cadence once allowed carried the expert out of
		// it: eight of 48 wide BVR fights against the intermediate lost in the
		// notch at 180-275 m/s, one of 48 with the beam held, as a pilot holds
		// the RWR's symbol at 3 or 9 o'clock. Below about 60 m/s, where the
		// expert notched before the floor, no heading leaves the band.
		return poise{tolerance: 0.17, cadence: 1, lapse: 0.08}
	default:
		return poise{} // the novice never beams; the zero value is unused
	}
}

// The notch's dive (#313): the beam's descent while the sea is not yet behind
// the jet as the round sees it, about 19 degrees, the stand-in pilot's, and the
// height it stops at, metres, clear of the deck recovery.
const (
	notch_dive  = -0.35
	notch_floor = 2000.0
)

// notch_pull is the g the beam is turned onto and held at (#313).
const notch_pull = 4.5

// ceiling is the highest a cranking bot climbs to meet a jet above it, m
// (35,000 ft) (#313).
const ceiling = 10668.0

// suppression is the most time a pressed bot lets pass between its rounds,
// seconds (#313).
const suppression = 20.0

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
	span, soonest, ranked := math.MaxFloat64, math.MaxFloat64, 0
	inbound := 0 // radar rounds active against me: the ones behind the nearest each want their share of the chaff (#43)
	// The expert and the superhuman judge a round's reach (#313); the novice
	// and the intermediate defend every round that closes.
	judges := b.skill.library >= 3
	aimed := false
	for _, m := range i.flying {
		if m.target != slot {
			continue
		}
		if judges && m.radar != nil {
			aimed = true
			i.sight(a, m, tick)
			i.follow(a, m, tick, false)
		}
		if !i.incoming(m, a.model.State.Position, a.model.State.Velocity) || (judges && i.beaten(a, m, tick)) {
			continue
		}
		inbound++
		line, d := i.bearing(a.model.State.Position, m.position)
		due, rank := d, 0
		if judges {
			// The soonest round, not the nearest (#313): a spent round
			// lingering two kilometres off holds the beam while a fast one
			// behind it comes in off the beam and locks.
			due = d / math.Max(a.model.State.Velocity.Subtract(m.velocity).Dot(line), 50)
			if d <= round.Resolve {
				// Inside the chaff's floor a seeker that has the jet holds
				// it through the beam and the chaff, so the beam buys only
				// the round's last few g: a round still outside, whose lock
				// the beam denies or the chaff breaks, comes first. Beaming
				// the near one, the superhuman let a second round 40-70
				// degrees off go pitbull at 8 km unchaffed in seven of the
				// ten fights the user's style won or traded against it, 8
				// of 24; ranked after it, 3 (2026-12-14).
				rank = 1
			}
		}
		if threat == nil || rank < ranked || rank == ranked && due < soonest {
			ranked, soonest, span, threat = rank, due, d, m
		}
	}
	if !aimed {
		b.sightings = nil // nothing in the air at it: no launch left to remember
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
	if b.skill.library >= 2 && i.guiding(slot, a, threat, tick) {
		return false // its own round wakes before this one is due: it supports it, and defends after
	}
	if b.guarding != threat.number {
		// A fresh engagement: roll its character once, deterministically.
		b.guarding = threat.number
		p := poising(b.skill)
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
	p := poising(b.skill)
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
	speed, wind := airspeed(&a.model.State, a.model.Environment), flight.Wind(a.model.State.Position, a.model.State.Time, a.model.Environment)
	b.aim = crab(b.beam, speed, wind) // the beam over the ground, which the notch is: the aim is flown through the air
	if judges && a.model.State.Position.Y > notch_floor && round.Clutter(a.model.Environment, threat.position, a.model.State.Position) < 0.75 {
		// The sea at its back (#313): the notch hides a jet only against
		// the sea as the seeker sees it, and a round closing level, as a
		// lofted round does in its last seconds, has the sky behind the jet,
		// so the beam goes down until the sea is behind it, as the pilot's
		// does. The expert and the superhuman only, as the full pull onto
		// the beam below and the pressed depth: with all three the
		// intermediate beat the stand-in 22 fights to 5 of 32, where its tier
		// is to be about even, and 16-11 without (2026-12-14). The dive
		// flies the level share of the airspeed, so the crab is sized for
		// that share and the track over the ground stays on the beam.
		share := 1 / math.Hypot(1, notch_dive)
		b.aim = crab(b.beam, speed*share, wind).Scale(share).Add(flight.Vec3{Y: notch_dive * share})
	}
	b.g = notch_pull
	b.throttle, b.reheat = 1, 0
	stoke(a)
	if rise := math.Hypot(line.X, line.Z); judges && rise > 0.5 {
		// The beam square to the round in its own plane (#338): a jet
		// sinking under a round that looks down on it opens from the round
		// by its sink times the sine of the round's elevation, which the
		// level beam does not see. The expert and the superhuman lean
		// toward the round in the level by as much, so the sink the floor
		// asks for (stoke) and the dive cost the notch nothing. Sinking 6-12
		// degrees under rounds 30-45 degrees up, they opened 12-29 m/s more
		// than the level beam's 32-49, and the round's seeker took them at
		// the notch's 60 m/s edge in eight of the 11 fights a notched round
		// won against them for the user's style (2026-12-16).
		velocity := a.model.State.Velocity
		sink := velocity.Y / math.Max(velocity.Length(), 1)
		lean := clamp(-sink*line.Y/rise, -0.5, 0.5)
		b.aim = b.aim.Add(flight.Vec3{X: line.X / rise * lean, Z: line.Z / rise * lean}).Normalize()
	}
	if judges && !round.Beaming(threat.position, a.model.State.Position, a.model.State.Velocity) {
		// Off the beam, the turn onto it is the defence (#313): at the
		// floor's 2 g a slow jet needed 16 s for the 73 degrees a round
		// that woke at 18 km gave it 7 s for, and the round took it at 9 km
		// with the beam still ahead. It pulls in burner until it is there.
		b.g = notch_pull
	}
	b.mode = "notch"
	// A bloom is worth dispensing only outside the seeker's Resolve range, while
	// the jet crosses the round's line of sight at the speed of the cloud it
	// would leave, with the sea or the sky behind it (#258), and never into the
	// five cartridges each other inbound round will want. The 1.4 s cadence is
	// measured: waiting for the seeker's Hold to expire leaves half-second gaps
	// with no fresh cloud.
	cloud := round.Cloud(a.model.State.Position, a.model.State.Time, a.model.Environment)
	if a.clouded > 1.4 && span > round.Resolve && (!judges || span <= round.Terminal) && round.Beaming(threat.position, a.model.State.Position, a.model.State.Velocity.Subtract(cloud)) && a.chaff > 5*(inbound-1) {
		b.bloom = true
	}
	return true
}

// guiding reports whether a bot under fire supports its own round on before
// it defends (#313): a round of its own at its target is in midcourse,
// supported, and wakes on its own seeker before the bot must turn onto the
// beam of the round at it to be there as that round comes inside its seeker's
// terminal range (#338), where it takes a jet off the beam. The pilot holds
// his TWS on the target through the round's last seconds of midcourse and
// then beams: a defence that turned away the moment a round woke on it left
// the round it had in the air unsupported, and the pilot it was fired at
// never defended. A round that needs nothing more from its shooter, or one
// starved of him, holds no beam off, and neither does a defence already
// begun, so the turn is never thrown away for the support.
//
// Held until the round at it was due with the end game to spare, impact less
// 12 s, the bot turned with the round 0.75 s from terminal range and was
// still turning when its seeker took it: the expert's guiding cost it three of
// the 11 fights the user's style won or traded against it, each round woken
// at 18 km and pitbull at 9 km with the jet 60-90 degrees off the beam
// (2026-12-16).
//
// The round's wake is judged against the bot's own track of the target, the
// picture its datalink sends, never the round's estimate, which the browser's
// rounds reach the bandit without (Menace).
func (i *instance) guiding(slot int, a *craft, threat *missile, tick uint64) bool {
	target := a.brain.target
	if target < 0 || a.brain.guarding == threat.number || !((a.emitter == 2 && a.lock == target && a.fed()) || i.followed(a, target, tick)) {
		return false
	}
	t, found := a.brain.known[target]
	if !found || t.when > tick || tick-t.when > radar_track {
		return false
	}
	him := t.position.Add(t.velocity.Scale(float64(tick-t.when) / 60))
	air := a.model.Environment.Theatre()
	soonest := math.Inf(1)
	for _, m := range i.flying {
		if m.radar == nil || m.shooter != slot || m.launcher != a || m.deaths != a.deaths || m.target != target || m.radar.Phase != round.Midcourse {
			continue // a round of a life it has lost is supported by none of this one's
		}
		carry := flight.Between(m.radar.Environment.Theatre(), air)
		line := him.Subtract(carry.Point(m.radar.Position))
		gap := line.Length() - round.Activation
		if gap <= 0 {
			soonest = 0
			break
		}
		if closure := carry.Vector(m.radar.Velocity).Subtract(t.velocity).Dot(line.Normalize()); closure > 1 {
			soonest = math.Min(soonest, gap/closure)
		}
	}
	line, _ := i.bearing(a.model.State.Position, threat.position)
	return soonest <= i.due(a, threat, tick, round.Terminal)-swing(a, line)
}

// swing is how long a bot takes to turn onto the beam of a round along line,
// seconds (#338): the angle from its course to the nearer perpendicular at the
// notch's pull, and a second to roll into it.
func swing(a *craft, line flight.Vec3) float64 {
	velocity := a.model.State.Velocity
	course, toward := flight.Vec3{X: velocity.X, Z: velocity.Z}, flight.Vec3{X: line.X, Z: line.Z}
	if course.Length() < 1 || toward.Length() < 1e-6 {
		return 1
	}
	off := math.Abs(math.Asin(clamp(course.Normalize().Dot(toward.Normalize()), -1, 1))) // 0 on the beam, a right angle flying at the round or away
	rate := 9.80665 * math.Sqrt(notch_pull*notch_pull-1) / math.Max(airspeed(&a.model.State, a.model.Environment), 50)
	return off/rate + 1
}

// due is how long a round closing on a bot has before it comes within short
// metres of it, as the bot reckons it (#313, #338). A round it saw fired it
// flies as it pictures it, at the speed it has, to the bot as though the bot
// flew straight at it; one it first heard as its seeker woke, by the time
// since then, from the seeker's activation range at the speed such a round
// closes from there. One it knows nothing of is due now.
func (i *instance) due(a *craft, m *missile, tick uint64, short float64) float64 {
	b := a.brain
	if s := b.sightings[m.number]; s != nil && s.pictured != nil {
		i.follow(a, m, tick, true)
		if p := s.pictured; p != nil {
			me, air := &a.model.State, a.model.Environment
			near := flight.Between(p.Environment.Theatre(), air.Theatre()).Point(p.Position).Subtract(me.Position).Length()
			return math.Max(near-short, 0) / (p.Velocity.Length() + airspeed(me, air))
		}
	}
	if woke, found := b.woken[m.number]; found && tick >= woke {
		return (round.Activation-short)/onrush - float64(tick-woke)/60
	}
	return 0
}

// onrush is how fast a radar round closes on a jet from where its seeker
// wakes, m/s: 657-881 in the stand-in's rounds at the expert, measured at the
// wake (2026-12-14).
const onrush = 800.0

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
// locks that hold; the expert and the superhuman leave it in standby, since a
// pilot who shoots from TWS, or on the starved lock's memory, loses nothing to
// it and his round gains the jammer's exact position. Against a round a
// jammer draws home (round.Beckoned) the intermediate leaves it in standby
// too (#337): it left the set at XMIT through every launch, the one tier that
// jammed, and the user ruled that poor balance (2026-12-14).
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
// The rule reads the match and the round, since the AMRAAM is the only radar
// round and a jammer draws it home: a match with radar rounds is a match
// against home-on-jam rounds, and one without has nothing the jammer would
// deny, its heater and gun fights well inside burnthrough. A radar round that
// does not home on a jammer, if one is added, takes the cost away, and the
// doctrine for it (decided 2026-12-10) is: the novice never jams; the
// intermediate's mistake is lateness, XMIT only once a launch at it is called,
// so the lock that guided the shot held until then, and on from there; the
// expert and the superhuman leave the set at XMIT all fight, since with
// nothing homing on the jamming it costs nothing at any range: outside
// burnthrough it starves the lock, inside it does nothing, and a radar close
// enough to lock them already has their bearing that the strobe gives away. A
// jet facing both kinds jams by the home-on-jam rule, so the rule then reads
// what each threat carries, not the round package.
func (i *instance) jam(a *craft) bool {
	if i.weapons != "open" || round.Beckoned {
		return false // a heater or gun match has no radar round to deny a lock to, and a round a jammer draws home is no round to radiate at
	}
	return a.brain.skill.library >= 3 || a.brain.skill.library == 2 && len(a.brain.heard) > 0
}
