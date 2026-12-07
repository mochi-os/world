// Mochi world: Scripted doctrine - the bandit's one fixed fight
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package air

import (
	"math"

	"world/games/air/battle"
	"world/games/air/flight"
)

// The scripted doctrine: single player's bandit flies one fixed fight in a guns
// or heater match instead of choosing among rehearsed plays; server bots, and
// the bandit in a BVR fight, fly the planner (duel.go). It is plan step 6 of the difficulty
// target (claude/plans/air-bot-arbiter.md): five changes inside the planner left
// the expert winning about half its fights against mimic, the scripted pilot of the
// user's own fights, where the target is nine in ten, and every one of the
// expert's deaths at stage 0 came while the planner flew `high` away from a
// heater-armed pilot. mimic itself beats the stage 0 novice and intermediate and draws
// with the expert, so its fight is where this starts.
//
// The law is mimic's (pointing_probe_test.go, hornet.fly), copied rather than
// shared: mimic is the yardstick, and a yardstick that moved whenever the
// bandit was tuned would measure nothing. What differs is what a bandit has
// and mimic does not: the brain's own perception of him (the tier's delay and
// staleness), its sighting of inbound rounds, its heater trigger and pairing
// discipline, its flare programme, and its gun, aimed at the led solution and
// fired on the brain's wager.
type routine struct {
	regaining bool        // below the floor or past the ceiling: unloaded until the band is back
	beam      flight.Vec3 // the break being flown across an inbound round, latched
	until     uint64      // the tick the break may be re-picked
	incoming  flight.Vec3 // the round being defended, as decide() last sighted it; zero while none is
	side      flight.Vec3 // my side of him at the pass, world horizontal: chosen once per run-in
	course    flight.Vec3 // the line held on the way in, level
	turning   bool        // the lead turn has begun
	judged    bool        // the first look has said whether this is a head-on meeting at all
	passed    bool        // he has gone by: the run-in is over and the fight is on
	branch    string      // the law that set the stick this tick
	velocity  flight.Vec3 // mine a tick ago: the turn I am flying, for the pass
	away      flight.Vec3 // the way a pass inside the bubble is being cleared, latched until the range opens; zero while none is
	running   int         // ticks he has been running away from me: faster, not turning, the range opening beyond 600 m
	chasing   bool        // pursuing him, from three seconds of his running until he is inside gun range or turns
	behind    int         // ticks I have been in his rear quarter beyond 600 m while he flew straight, whatever his speed
	trailing  bool        // in the rear quarter of a jet flying straight: the power holds the closure, from the chase or three seconds there until he turns, or I break or jink; a clear only suspends it
}

// drive flies the scripted doctrine for one tick, from what decide() last saw.
func (i *instance) drive(slot int, a *craft, tick uint64) flight.Inputs {
	b, m := a.brain, a.model
	me := &m.State
	s := &b.routine
	own := flight.Vec3{} // the acceleration I am flying: my own turn, for the pass
	if s.velocity.Length() > 1 {
		own = me.Velocity.Subtract(s.velocity).Scale(60)
	}
	s.velocity = me.Velocity
	if b.prey == nil || b.recovers(me, airflow(me, m.Environment)) {
		s.branch = "deck"
		b.play = s.branch       // the recording's Doctrine channel reads it
		return b.steer(m, tick) // the recovery owns the stick near the water, whatever the plan
	}
	age := float64(tick-b.prey.when) / 60
	horizon := 0.0
	if b.skill.library >= 2 {
		horizon = age
	}
	spot := predict(b.prey, horizon, b.skill.library >= 3)
	want, span := i.bearing(me.Position, spot)
	b.distance = span
	if span < 1 {
		return b.steer(m, tick)
	}
	n := &b.tactics.script
	axis := me.Attitude.Rotate(flight.Vec3{X: 1})
	up := me.Attitude.Rotate(flight.Vec3{Y: 1})
	right := me.Attitude.Rotate(flight.Vec3{Z: 1})
	// AIRSPEED, not speed over the ground: the regain's floor and exit, the pull
	// limit and the roll fade are all the wing's numbers. In single player the
	// bandit flies the pilot's air, and with the ground speed the regain began at
	// 172 kt into a 40 kt headwind and held until 268 kt, 12.8 s unloaded with its
	// tail to him (01a10e19). The geometry below stays over the ground, where
	// both jets' tracks are; where a jet points, his nose or my tail, goes with
	// its heading through the air. The wing's numbers are equivalent airspeeds,
	// as the corner is; the speed set against his is the true one.
	wind := flight.Wind(me.Position, me.Time, m.Environment) // the steady air at me: the model's own sample is its last step's, and a jet yet to step has none
	speed := me.Velocity.Subtract(wind).Length()
	equivalent := flight.Equivalent(speed, me.Position.Y, m.Environment)

	// The run-in: a line 400 m beside him, then the lead turn toward his side at
	// mimic's 1.6 km, held until he has gone by. Flown through steer(), which
	// holds a line well; the fight's own law below is for the fight.
	// The run-in is a head-on meeting's: a pilot whose flight path at the first
	// look does not point within 60 degrees of me is a fight from that look. A
	// tail chase at matched speed never closes and never goes by, and flown as a
	// run-in the bandit held a line 400 m beside a target in its gun range and
	// never fired.
	if !s.judged {
		s.judged = true
		if his := b.prey.velocity.Subtract(b.prey.blown); his.Length() < 1 || his.Normalize().Dot(want.Scale(-1)) < 0.5 { // his look is his heading through the air
			s.passed = true
		}
	}
	if !s.passed {
		closing := me.Velocity.Subtract(b.prey.velocity).Dot(want)
		if want.Dot(axis) < 0 || closing < 0 {
			s.passed = true
		} else {
			return i.approach(slot, a, spot, want, span, tick)
		}
	}
	b.shoot = true

	// THE BREAK: an inbound round goes on the 3/9 line, where its sight-line
	// rate is highest and its gimbal runs out, latched for a second and a half
	// so a bearing that swings as the round passes is not chased.
	breaking := false
	if s.incoming.Length() > 0.5 {
		if tick >= s.until || s.beam.Length() < 0.5 {
			path := airflow(me, m.Environment).Normalize() // the round's sight-line rate and gimbal go with the path through the air it flies in
			beam := path.Subtract(s.incoming.Scale(path.Dot(s.incoming)))
			if beam.Length() <= 1e-3 {
				beam = right // dead on the nose or the tail: pick the wing line
			}
			s.beam, s.until = beam.Normalize(), tick+90
		}
		want, breaking = s.beam, true
	} else {
		s.beam = flight.Vec3{}
	}

	// The gun: inside its reach, the lift vector goes on the led solution
	// rather than on him, so the nose sweeps through the point the rounds must
	// go to and the brain's wager decides each burst.
	gunning := false
	if !breaking && b.magazine > 0 && span < b.skill.open*1.4 {
		if direction, _, _, _ := b.pipper(m, tick); direction.Dot(axis) > 0.5 {
			want, gunning = direction, true
		}
	}
	if !breaking {
		aside := want.Cross(flight.Vec3{Y: 1}).Normalize()
		rise := aside.Cross(want).Normalize()
		want = want.Add(aside.Scale(b.offset[0])).Add(rise.Scale(b.offset[1])).Normalize() // the tier's aim wander
	}

	// The bubble after the merge. Once the closest approach, both jets flown
	// on as turns at the rates they are flying (nearest), would come inside
	// 1.6 bubbles within five seconds, the lift vector goes the way escape
	// chooses and the gun waits, latched until the range opens. The intermediate tier
	// and the novice fly it throughout the fight; the instructor tiers only on
	// the gun from behind him, an overtake, or it takes their turning fight.
	// Against mimic, 32 fights per tier, still air and wind, the fights with a
	// close approach inside 150 m after the merge went from 4 of 256 to 1, and
	// with the slow clear below to none; every circle fight and the ladder held.
	//
	// A slow wing needs longer. The last of those, the novice in wind at 145 m,
	// cleared at its fighting alpha at 160 kt, where that alpha makes one g,
	// and a bandit at 146-233 kt let a jet crossing it on a collision course,
	// found 5 to 8 s out, by inside the bubble in 298 of 576 crossings, the
	// nearest at 31 m. Below three g of wing the look goes on to eight seconds,
	// escape counts gravity, and a clear below the wings is pushed: found 7 s
	// or more out, 2 of 288 still go by inside it (118 and 131 m, a jet
	// climbing at it at 292 kt). Found 5 s out, a wing that slow cannot open
	// 150 m (94-120 m).
	//
	// Declined on the way, against mimic over the same fights: flown by every
	// tier through the whole fight it took the expert's fast one-circle from 21
	// won and 2 lost to 2 and 10 (the superhuman 19/3 to 8/9); on every gun pass
	// for the instructor tiers, the slow one-circle to 9/13 and the fast to 2/8.
	// Three seconds ahead and unlatched it fluttered, turning away until the
	// projection read clear and straight back in; on a collision course the
	// miss's own direction pointed back across his path; at 1.3 bubbles the
	// novice was already too close to open it. Judged on the present line with
	// his turn alone, or only as a pass of 100 m/s or more, it missed the
	// crossings and slow drifts together that most of them were. The look
	// stretched by corner speed over speed, up to 1.6 times, read 250 kt at
	// 14,000 ft as slow and cost the intermediate tier 11 of 128 fights (72 won and
	// 54 lost to 61 and 62); the clear held over the regain's floor changed
	// nothing in 256 fights once the slow clear was pushed.
	clearing := false
	// Where he is, whatever the tier's reaction time: inside a kilometre he is
	// in plain sight, so the bubble is kept on where he really is, and further
	// out on the last look carried on. On its once-a-second look the novice's
	// projected miss moved 40 m at every look, and with the guard flying all
	// the way in it went by at 142 m.
	seen := *b.prey
	seen.position = predict(b.prey, age, true)
	if quarry := i.aircraft[b.target]; quarry != nil && quarry.alive && quarry.model != nil {
		if direction, gap := i.bearing(me.Position, quarry.model.State.Position); gap < 1000 {
			seen.position, seen.velocity = me.Position.Add(direction.Scale(gap)), quarry.model.State.Velocity
		}
	}
	now := seen.position
	astern := gunning && me.Position.Subtract(now).Dot(seen.velocity.Subtract(seen.blown)) < 0 // on the gun from behind him, astern of his heading: an overtake
	// Fast in a guns match: closing faster than 60 m/s with no missiles in the
	// match. With no missiles the fight comes back round to a second merge,
	// and the instructor tiers met it on the gun at 98-139 m and crossed later
	// at 14-63 m: against mimic with the missiles off, 76 of 128 fights had a
	// pass inside the bubble after the merge, and 1 with this (in the deck
	// recovery, which outranks every branch near the water). At 100 m/s it
	// tripped late on a jet climbing nose on at the bandit and left 3; held to
	// head-on, both noses within 30 degrees of the other jet, it left 9.
	// Declined: in every match, on every gun pass closing faster than 100 m/s, it left 19
	// (15 with the five-second look) but took the circles, the expert's fast
	// one-circle from 21/1 to 7/3, the superhuman's to 7/11, the expert's slow
	// one-circle to 15/6; on every fast pass, gun or not, the superhuman's
	// heater jousts went from 29/2 and 32/0 to 16/12 and 20/11; head-on in a
	// heater match as well, the superhuman's in wind to 20/11. A floor of 1.5 s
	// before the pass on the trip, which the gun-tied form needed, read the
	// same 128 fights here.
	//
	// Slow on the gun, in a heater match: on the gun but not astern of him,
	// closing faster than 100 m/s, with under three g of wing. When both jets
	// flew their fight weight (bots_fuel, the presets' fuel, 2026-10-12) the
	// superhuman met mimic nose to nose on the gun at 165-200 kt, 32 degrees
	// of alpha and under 2 g, and went by inside the bubble in 11 of 64 heater
	// jousts at about 32 s (closest 55 m). With this it is none, the expert's one
	// pass at 58 m apart, at a price: the superhuman lost 10 of 64 in still air
	// where it lost 2, and the slow one-circles stayed red (expert 13/6,
	// superhuman 15/7). The bubble outranks the record (ruled 2026-10-09, and
	// for this trade 2026-10-12). Declined, the same 64 fights a tier, still
	// air and wind, expert then superhuman: fast in every match at 60 m/s, 33/29
	// 30/33 and 40/22 37/27; fast in a heater match only above 100 m/s, 34/28
	// 30/31 and 41/22 37/27; the slow condition left out, the fast one-circle
	// went from 24/0 to 1/23; a three or two second look never caught the pass.
	// Declined too, the instructor tiers clearing as a yo-yo, the lift vector
	// kept on him with the nose 1.5 or 3 parts above or below his height and
	// no push: it won the slow one-circles back (expert 13/6 to 21/2, superhuman
	// 15/7 to 22/2) and the superhuman's still-air jousts went 53/10 to 54/7,
	// but 22 of those 64 passed inside the bubble (closest 19 m), the guns
	// jousts 60-70 of 256 against 21, and the expert's still air 62/1 to 59/5.
	// Flown as a yo-yo until 2.5 or 3.5 s before the pass and as this clear
	// after it, the superhuman read 45/14 and 42/18 with 22 inside; as a yo-yo
	// only away from this pass and the guns jousts, 51/12, the circles red.
	// Not with him behind me, whatever the tier: there the way out of his miss
	// is straight ahead of his nose. The novice and the intermediate cleared
	// whenever he closed, and extended 7 s at 186-351 m in front of a
	// heater-armed pilot; the fight law's turn opens that miss instead, as it
	// does for the instructor tiers.
	pursued := now.Subtract(me.Position).Dot(me.Velocity.Subtract(wind)) < 0 // behind my 3/9 line, which my heading through the air sets
	fast, slow := false, false
	if gap := now.Subtract(me.Position); gap.Length() > 1 {
		closure := me.Velocity.Subtract(seen.velocity).Dot(gap.Normalize())
		fast = !i.missiles && closure > 60
		slow = i.missiles && gunning && !astern && closure > 100 && m.Airframe.Limit.Positive*math.Pow(equivalent/corner(m), 2) < 3
	}
	if !breaking && (b.skill.library < 3 && !pursued || astern || fast || slow || s.away.Length() > 0.5) {
		if now.Subtract(me.Position).Dot(seen.velocity.Subtract(me.Velocity)) >= 0 {
			s.away = flight.Vec3{} // the range is opening: the pass is over
		}
		if s.away.Length() < 0.5 {
			wing := math.Min(b.skill.pull, m.Airframe.Limit.Positive*math.Pow(equivalent/corner(m), 2)) // the g the wing has at this speed
			// The five-second look on a fast pass as well: with the overtake's
			// three seconds, 5 of the 36 head-on passes went inside the bubble.
			//
			// On their fight weight (bots_fuel, the presets' fuel, 2026-10-12)
			// mimic, lighter and pointing at the bandit, followed those clears:
			// the guns jousts had a pass inside the bubble in 59 of 1,024 fights
			// (seeds 1-128, every tier, still air and wind), closest 20 m. A
			// seven-second look clearing to 2 bubbles left 36, the records the
			// same (0-3 either way a tier); six seconds and 1.8 bubbles read 38
			// on seeds 1-64 alone, where five read 31 and seven 21. The margin
			// is what clears them: the seven-second look alone read 73 of the
			// 1,024 and a nine-second one 74. Declined with it, against the
			// passes this margin opens: choosing a clear again once he begins
			// to chase it, and never taking a way back across the miss (31 to
			// 28 on seeds 1-64, the expert's heater pass from 58 m to 37).
			// Declined too, the clear let go once the miss it makes is past 1.3
			// times the margin: the superhuman held one for 3.5 s from 600 m
			// and went by at 364 m, its nose swung 129 degrees off him, and
			// lost to his heater at 34.5 s; released, its still-air heater
			// jousts read 53/9 for 53/10, with 2 passes inside the bubble where
			// there were none, and the guns jousts 28 on seeds 1-64 for 21.
			ahead, room := 5.0, 1.6*bubble
			if fast {
				ahead, room = 7, 2*bubble
			}
			switch {
			case b.skill.library < 3 || slow:
				ahead += 3 * clamp((3-wing)/2, 0, 1)
			case !fast:
				ahead, room = 3, 1.2*bubble // the overtake alone: a gun held from 300 m astern of him is a gun attack, not a pass
			}
			// On the trail the look takes a miss at its own end as well: a
			// closure from astern on his line meets him at the end of every
			// look, so the guard waited until three seconds from him, and
			// behind a jet slowing faster than the boards slow it went by at
			// 25 m (TestScriptTrailClearsAJetThatSlows).
			if miss, when := nearest(&seen, me, now, own, wind, math.Max(ahead, 5)); when > 0.1 && (when < ahead || s.trailing) && miss.Length() < room {
				// Chased: his nose within 30 degrees of me and his turn carrying
				// it toward me. A jet crossing on a straight line to the meeting
				// point has its nose on me too, and does not follow.
				from := me.Position.Subtract(now) // him to me
				chased := false
				if from.Length() > 1 && bending(&seen) > 10 {
					from = from.Normalize()
					path := seen.velocity.Subtract(seen.blown).Normalize() // a jet turns its velocity through the air
					toward := from.Subtract(path.Scale(from.Dot(path)))
					chased = b.prey.nose.Dot(from) > math.Cos(30*math.Pi/180) && seen.swing.Dot(toward) > 0
				}
				s.away = escape(miss, when, me, wind, me.Position.Y < height(now, a.model.Environment)-tie, chased, wing)
			}
		}
		if s.away.Length() > 0.5 {
			want, gunning, clearing = axis.Add(s.away.Scale(2)).Normalize(), false, true
		}
	} else {
		s.away = flight.Vec3{}
	}

	// THE CHASE: a jet faster than me, flying straight and opening the range
	// beyond 600 m cannot be caught by turning, and the fight law's full alpha
	// behind him bled the expert to the regain's floor and back for minutes (87 s
	// of four below 194 kt, and him 44 km away at the end), handing a pilot who
	// turns back a slow bandit; pursuing, none, and the guns by 104 s. Once
	// he has run for three seconds the bandit pursues: the near-nose blend of
	// the gun, and a pull only as hard as the speed affords, the fighting
	// alpha scaled by the speed over corner squared, until he stops running.
	// Three seconds keeps it out of the turning fight, where his regain opens
	// the range for a second or two: the fights against mimic read as they did
	// without it. A cap of two g lost him (21 km behind at 650 kt), and a
	// floor on the push changed nothing, both measured against a target that
	// flew at a quarter of the speed it reported. Held only while he ran, rather than
	// to gun range or his turn, a novice fight went by at 94 m in its deck
	// recovery: 2 of 256 with a close approach after the merge against 1.
	//
	// The chase points the track at him, not the nose. Measured from the nose,
	// as the gun's aim is, the aim sat the alpha below the nose, past `fine`
	// the near-nose blend never came in, and the pull sized by the angle held
	// the alpha that made it: behind a jet 20 m/s faster flying straight away
	// (TestScriptKillsTheDuck) the expert flew 150-168 m/s at 15-22 degrees for
	// 190 s in full burner while the range opened from 4.5 km to 12.3, and on
	// four seeds of eight never fired. From the track the pull holds a g and
	// the burner buys the speed. Its power, from the chase or three seconds in
	// his rear quarter until he turns, is trail's.
	steady := !breaking && !gunning && !clearing && span > 600 && bending(&seen) <= 15
	if steady && seen.velocity.Subtract(seen.blown).Length() > speed && now.Subtract(me.Position).Dot(seen.velocity.Subtract(me.Velocity)) > 0 {
		s.running++
	} else {
		s.running = 0
	}
	s.chasing = steady && (s.chasing || s.running >= 180) // held until he is inside gun range or turns

	// Behind him, a stern conversion: within 45 degrees of his tail, by his
	// heading through the air. Behind his 3/9 line alone took a beam, where
	// turning in closed the range at 59 m/s while he outran it, and the trail
	// pulled the boards at 113 kt.
	quarter := false
	if line, heading := now.Subtract(me.Position), seen.velocity.Subtract(seen.blown); line.Length() > 1 && heading.Length() > 1 {
		quarter = line.Normalize().Dot(heading.Normalize()) > math.Cos(45*math.Pi/180)
	}
	if steady && quarter {
		s.behind++
	} else {
		s.behind = 0
	}
	// Trailing him short of the gun, the chase's law flies the approach as
	// well: the fight law aims by the nose, and behind a jet slower than it
	// the expert rode 100-330 m above his line and came onto the gun at 820 m
	// porpoising, its alpha 9-20 degrees, until it had bled to 145 m/s.
	pursuing := (s.chasing || s.trailing && !gunning) && !clearing // a trail held through a clear: the clear flies first
	// THE JINK: his gun lining up on me, read by flinch() at the tier's own
	// cadence and cue, gets the planner's guns defence, the jet loaded where its
	// lift already points, or ninety degrees off it every second window so the
	// displacement changes plane, for 0.75-1.25 s. A missile's break and the
	// bubble outrank it, and the gun holds while it flies.
	jinking := tick < b.dodge && !breaking && !clearing
	if jinking {
		lift := up.Subtract(axis.Scale(up.Dot(axis))).Normalize()
		side := axis.Cross(lift).Normalize()
		switch (b.dodge / 15) % 4 {
		case 1:
			want = axis.Add(side.Scale(0.5)).Normalize()
		case 3:
			want = axis.Subtract(side.Scale(0.5)).Normalize()
		default:
			want = axis.Add(lift.Scale(0.5)).Normalize()
		}
		gunning, pursuing = false, false
	}
	// Conceded height. Under a jet perched 300 m or more above with the energy
	// to stay there, the fight law zooms at a climb it cannot finish and bleeds
	// to the regain's floor: in the perch probes (guns, 24 fights each) the
	// script lingered beneath him 77.6% and 44.2% of the fight, handing the
	// pouncer 2.1 s of gun windows a fight, and lost none. Declined: extending
	// level away while he held the height and was not pointing at it, beyond
	// 2 km or turning under a g, in matches without missiles, took that to
	// 10.9%, 27.8% and 0.2 s, but in guns jousts against mimic he came down on
	// its tail and the fights with a pass inside 150 m went from 5 to 18 of
	// 256 (closest 12 m); flown as a level turn in heater matches at every
	// range, the expert's heater jousts fell from 32/0 31/1 to 23/7 19/13.
	// A nose-low slice, the lift vector 20 or 35 degrees below him while he sat
	// more than 45 degrees off, read 8/8 and 9/7 over the joust's 16 against
	// 8/8, and in the replay of 01a10e335a moved the expert's first heater from
	// 19.6 s, a second before the pilot's, to 21.7 s. Declined.
	// Declined for the novice (2026-10-14), the flat fight real novices fly,
	// the lift vector's height outside the gun, a clear and a break scaled to
	// 0.3 or to none: 31/0 and 32/0, then 28/4 and 31/1, against unwarned
	// slicing at 35 degrees, where the novice read 30/2 and 26/6 (32 fights,
	// still air and wind). A jet that never points is beaten flat as well.
	bore, normal := axis, up // what the aim is measured from: the nose, which the gun points
	if pursuing {
		bore = me.Velocity.Normalize() // the chase points the track at him, not the nose: see THE CHASE
		normal = up.Subtract(bore.Scale(up.Dot(bore))).Normalize()
	}
	angle := math.Acos(clamp(want.Dot(bore), -1, 1)) * 180 / math.Pi
	riding := m.Alpha() * 180 / math.Pi
	// The lift vector onto him, wherever he sits round the nose, and the pull
	// sized by how far off he is; inside 1.5 km the fighting alpha is held
	// whatever the nose is doing, which is what sustains the turn.
	//
	// On the gun, near the nose, the direction of a small offset means nothing:
	// him 3 degrees low asked for the lift vector rolled under the canopy, and
	// behind a jet 300 m dead ahead the bandit barrel-rolled through 360
	// degrees at full roll stick, its nose 33 degrees off him, and never fired.
	// So inside `fine` of the nose on the gun the lift vector blends to wings
	// level against gravity and the pull to the alpha that holds a g, plus
	// twice the offset in the plane of the wings, signed: a push when he sits
	// below. It fires on 135 frames of 240 there, within 1.1 degrees (116 and
	// 1.9 at the offset's own gain).
	//
	// Flown away from the gun as well against a jet that is not turning, with
	// the pull eased below corner speed while he outran it beyond a kilometre,
	// it cut the chase of a jet flying straight away from 93 s of four minutes
	// below 194 kt to 54 s (a target flying at a quarter of the speed it
	// reported), but the fights with a close approach inside 150 m after the
	// merge went from 1 of 256 to 6 against mimic. Declined.
	const fine = 10.0
	w := 1.0
	if gunning || pursuing {
		w = clamp(angle/fine, 0, 1)
	}
	roll := 0.0
	lift := flight.Vec3{}
	if aside := want.Subtract(bore.Scale(want.Dot(bore))); aside.Length() > 1e-6 {
		lift = aside.Normalize().Scale(w)
	}
	if w < 1 {
		if sky := (flight.Vec3{Y: 1}).Subtract(bore.Scale(bore.Y)); sky.Length() > 1e-6 {
			lift = lift.Add(sky.Normalize().Scale(1 - w))
		}
	}
	// The roll rate the jet carries is fed back (2026-11-24): proportional on
	// the angle alone, the roll overran the lift vector it was asked for once
	// the roll law shared the command with flaps that lag it by a second and cut
	// the ailerons and differential stabilators above 8 degrees alpha
	// (TM-107601 functions 35 and 41). A bank step at 350 kt and 14-17 degrees
	// alpha overshot by 23-25% where it had overshot by 7%, and on the gun
	// behind a jet flying straight the pull sized by the angle then went into
	// the wrong plane: the bandit barrel-rolled round the solution for 80 s
	// where it had settled in 12, and TestScriptKillsTheDuck's duck at 220 m/s,
	// seed 5, lived the four minutes. Fed back at 0.6 of the rate the step
	// overshoots by 9%, the duck dies at 104.7 s and every one of the 24 is
	// killed; the slow one-circle reads 27/39 for the expert and 36/34 for the
	// superhuman, against 27/40 and 33/36 at 0.3, and the expert's 25/41
	// without it.
	if lift.Length() > 1e-6 {
		lift = lift.Normalize()
		roll = clamp(math.Atan2(lift.Dot(right), lift.Dot(up))*2.5-0.6*me.Omega.X, -1, 1)
	}
	limit := clamp((equivalent-tuned(60))/tuned(90), 0.15, 1)
	goal := clamp(angle/180*math.Pi*3, 0, 1) * b.skill.alpha
	// The chase unloads to roll: with the lift vector more than 46 degrees off
	// him the pull eases, to none at 78. Pulled while rolling, the bandit
	// turning round after the merge to chase a jet flying straight away rode
	// its alpha regulator's porpoise between 0 and 25 degrees for 30 s, the
	// lift vector going round with full roll stick, and let him reach 4.0 km;
	// unloaded, 2.7 km. The roll law limits the rolling surfaces above 8
	// degrees alpha (TM-107601 functions 35 and 41), which had let it roll out
	// of the porpoise by 40 s (2.65 km).
	if pursuing && lift.Length() > 1e-6 {
		goal *= clamp((lift.Dot(up)-0.2)/0.5, 0, 1)
	}
	if w < 1 {
		one := riding * math.Max(up.Y, 0) / math.Max(m.Nz(), 0.5) // the alpha that holds a g in the plane of the wings
		offset := math.Atan2(want.Dot(normal), want.Dot(bore)) * 180 / math.Pi
		goal = goal*w + (one+2*offset)*(1-w)
	}
	if pursuing {
		goal = math.Min(goal, b.skill.alpha*clamp(math.Pow(equivalent/corner(m), 2), 0.3, 1)) // only as hard as the speed affords
	}
	// Inside 1.5 km the fighting alpha is held whatever the nose is doing, which
	// is what sustains a turning fight; against a jet that is not turning the
	// pull is sized by the angle as it is further out. Held at the full alpha,
	// the nose went straight through a target flying ahead at its own speed,
	// 300 m off, and the trigger never came; against a target flying straight
	// away the bandit spent 122 s of four minutes below 194 kt. Sizing it by the
	// angle on the gun's led solution as well let the slow one-circle fight go:
	// the expert's alpha fell from 32 to 17 degrees at 430 m with its heater pair a
	// tick from the rail, and it won 1 and lost 17 of 24 against 19 and 1 (the
	// superhuman 3 and 17 against 17 and 5).
	if span < 1500 && bending(b.prey) > 15 || jinking {
		goal = b.skill.alpha
	}
	// The regulator is proportional on alpha alone and the flight control law
	// takes the stick as g, so at no error the stick asks for one g: above
	// about 250 kt the pull droops and the bandit porpoises, alpha 28 to 2
	// degrees and back every 1.8 s with the stick at 0.9. Declined, the stick
	// that holds the present g fed forward, (nz - 1) / (limit - 1): the alpha
	// held steady and the circles strengthened (slow one-circle, expert 18/2 to
	// 23/0, superhuman 18/3 to 24/0), but the tighter fights brought passes
	// inside the bubble in 4 of 256 heater jousts against none and 12 of 256
	// guns jousts against 7, and the fast-pass guard in every match that would
	// hold them took the slow two-circle to 0/19. Fed forward only while
	// clearing it left 9 of 256 guns jousts.
	pitch := clamp((goal-riding)/8, -1, limit)
	// A clear below the wings is pushed, rolled so the push goes the way it
	// lies. Rolled inverted to pull, a slow wing spent the clear in the roll,
	// a quarter of the stick at 165 kt, pulling up the while: 64 m by the
	// pass where the push gave 118. Below the wings is the jet's own frame, so
	// a banked jet pushes a clear that is level or climbing in the world too,
	// at -0.3 to -1 g against the 2 g its pull had (2026-10-13). Pushed only
	// when the clear goes down in the world, the superhuman's still-air heater
	// jousts read 54/7 for 53/10, but 5 passed inside the bubble where none
	// had, the guns jousts 48 on seeds 1-64 for 21, and the slow gun pass came
	// back inside it. Declined. So was crediting the push in escape() with the
	// third of the pull it delivers (full forward stick at 165 kt gave -0.36 g,
	// at 272 kt -0.93): 13 of the crossings went inside the bubble.
	if clearing && s.away.Dot(up) < -0.3 {
		if under := s.away.Scale(-1).Subtract(axis.Scale(-s.away.Dot(axis))); under.Length() > 1e-6 {
			roll = clamp(math.Atan2(under.Dot(right), under.Dot(up))*2.5, -1, 1)
		}
		pitch = -1
	}
	s.branch = "fight"
	if breaking {
		s.branch = "break"
	} else if jinking {
		s.branch = "jink"
	} else if pursuing {
		s.branch = "pursue"
	} else if clearing {
		s.branch = "clear"
	} else if gunning {
		s.branch = "guns"
	}
	// The regain: below the floor, or past the ceiling, the stick comes forward
	// whatever the geometry and the band is bought back in burner, with the
	// nose 30 degrees below the horizon and the more forward of that and the
	// alpha regulator's own command. Nose-low, gravity adds half a g to the
	// burner. Flown to the horizon on four tenths of the stick, buying back 134
	// to 214 kt took 5.9 s level at 15,000 ft and 9.0 s from a 30 degree climb
	// (12.5 s recorded, 01a15b43), straight and unloaded in front of a
	// heater-armed pilot; pushed over on the whole stick, 4.7 and 7.0 s. A slice,
	// the lift vector rolled below the horizon away from his nose, turned the
	// path 5 degrees and took 7.4 s: at 134 kt there is no turn to be had, and
	// the regain is as short as gravity makes it.
	if equivalent < tuned(n.floor) || riding > n.ceiling {
		s.regaining = true
	} else if equivalent > tuned(n.band) && riding < 20 {
		s.regaining = false
	}
	if s.regaining {
		pitch, roll = math.Min(clamp((-0.5-axis.Y)*1.5, -1, 0.1), clamp((goal-riding)/8, -1, limit)), roll*0.3
		s.branch = "regain"
	}
	// Roll with the speed there is, and a nudge only at high alpha: a lift
	// vector flipping as he crosses the nose departs a jet at the limiter.
	roll *= clamp((equivalent-tuned(60))/tuned(100), 0.15, 1)
	roll *= clamp((36-riding)/8, 0.1, 1)
	if pitch > 0 {
		pitch *= clamp((44-riding)/10, 0.08, 1)
	}
	// No floor below 8,200 ft: mimic pulls at least a third of the stick along
	// its lift vector anywhere under 2,500 m, its one concession to the water,
	// and copied here it pinned the bandit's nose up and the gun off a jet
	// ahead of it (`sea` in 01a108b8 and 01a10e5e). The water belongs to the
	// deck recovery above, sized on the dive. The circle fights flown at 4,900
	// ft read the same with the floor and without it, crashes into the water
	// included.
	// Trailing him, the trigger waits for `hold`: the wager fired from 800 m,
	// where the rounds spread five times as thin as at the stand, and in five
	// of TestScriptKillsTheDuck's 24 fights spent the magazine without coming
	// inside 500 m, the duck alive.
	fire := gunning && (!s.trailing || span < hold) && b.squeeze(m, tick)
	b.play, b.rolled = s.branch, roll
	b.demand.Stick = pitch
	throttle, reheat, brake := 1.0, i.reheat(b, me, span, equivalent, wind, tick), 0.0
	// A clear suspends the trail rather than ending it: ended, the gun that
	// followed the clear flew at full power, and behind a jet slowing at 4 m/s2
	// it pulled back up at him from below and went by at 124 m (2026-11-12, the
	// trail's station 5 m lower on the jet's flaps, so the clear pushed under
	// him instead of rolling off); held, the trail's power comes back with the
	// gun and it goes by at 175 m.
	s.trailing = (s.trailing || s.chasing || s.behind >= 180) && !breaking && !jinking && bending(&seen) <= 15 && quarter
	if s.trailing && !s.regaining && !clearing {
		closure := me.Velocity.Subtract(seen.velocity).Dot(now.Subtract(me.Position).Normalize())
		throttle, reheat, brake = trail(span, closure, equivalent > tuned(n.band))
	}
	return flight.Inputs{Pitch: pitch, Roll: roll, Throttle: throttle, Reheat: reheat, Speedbrake: brake, Fire: fire}
}

// trail is the power in the rear quarter of a jet flying straight: the
// closure that one steady deceleration spends by the stand, idle and the
// boards above it and the burner well below it, so the jet arrives at the
// gun's range with the overtake gone and sits there. The chase needs a hundred
// metres a second and more to catch a jet that ran, and carried into the gun
// in full burner it tripped the guard against flying into him at 470-790 m:
// from 180 m/s in TestScriptKillsTheDuck six seeds of eight lived, and two
// came inside the bubble. The jet slows badly: at 15,000 ft idle and the boards take 2 m/s2
// off it at 640 kt, 1 at 500 and 0.75 at 430, so the closure falls on a little
// under the slowest of those. The boards come out only above the regain's
// band.
func trail(span, closure float64, fast bool) (throttle, reheat, brake float64) {
	const slowing = 0.6 // m/s2
	want := math.Copysign(math.Sqrt(2*slowing*math.Abs(span-stand)), span-stand)
	want = clamp(want, -20, 150)
	throttle = clamp(0.5+(want-closure)*0.1, 0, 1)
	if closure < want-15 {
		throttle, reheat = 1, 1
	}
	if fast {
		brake = clamp((closure-want)/5, 0, 1)
	}
	return throttle, reheat, brake
}

// reheat is the fight's burner: COLD, military power, inside the heater span
// while his nose bears on me, and lit otherwise, for the tiers that know what
// a plume does (library 3 and up); stage 0's instructor tiers fly cold inside
// the span whatever his nose is doing. A lit plume stretches his heater's head-on reach from about 750 m to
// 2.5 km and halves every flare's pull, and the plume takes 1.5 s to cool past
// the seduction's threshold (stage_lag), so cutting it once a round is seen is
// too late. Cold everywhere inside the span starves the slow fight instead;
// below 130 m/s the cone narrows to where his seeker can see me now.
//
// Measured against mimic over 24 fights each (won/lost, expert), after the zone
// and the launch were put on the nose (launcher): fast one-circle (450 kt line
// abreast), slow one-circle and slow two-circle (210 kt), and the joust's
// 16 (mimic's deaths/the bandit's):
//   - lit throughout: 5/17, 22/2, 17/7, 9/7
//   - military only while breaking a seen round: 9/12, 22/2, 15/8, 10/6
//   - cold anywhere inside the span: 22/2, 9/10, 17/6, 11/4; with a 130 m/s
//     floor 16/8, 22/2, 17/7, 11/5; 160 m/s 19/5, 22/2, 17/7, 8/8
//   - cold while his nose is within 40 deg: 14/9, 22/1, 23/1, 11/5; 60 deg
//     23/1, 16/6, 20/3, 12/4; 90 deg 21/3, 11/9, 22/1, 11/4
//   - 40 deg, 60 above 130 m/s (this): 23/1, 22/1, 23/1, 13/2; 60 above
//     150 m/s 22/2, 22/1, 23/1, 13/2; 90 above 150 m/s 21/2, 22/1, 23/1, 11/4
//
// The intermediate tier flies three-quarters of that cone (plume): against mimic, 32
// fights in still air and wind, it won 41 and lost 18 where it won 34 and lost
// 29 without the plume, the two in three the target asks for; with the whole
// cone 45 and 10, with half 37 and 23. Flown cold through a clear as well, a
// clear tripped and short of speed met him at 106 m, so a clear is lit.
func (i *instance) reheat(b *brain, me *flight.State, span, speed float64, wind flight.Vec3, tick uint64) float64 {
	n := &b.tactics.script.cold
	if b.skill.plume == 0 || !i.missiles || span >= b.tactics.missile.span || b.routine.regaining || b.routine.away.Length() > 0.5 {
		return 1 // and lit while clearing a pass: the speed is what opens it
	}
	cone := n.cone * b.skill.plume
	if speed > tuned(n.speed) { // equivalent, as the floors are
		cone = n.wide * b.skill.plume
	}
	if back, _ := i.bearing(b.prey.carried(float64(tick)/60), me.Position); b.prey.nose.Dot(back) > math.Cos(cone*math.Pi/180) {
		// Inside his heater's fuse floor the plume hides nothing he can shoot,
		// and the gun is the threat: the burner buys the turn.
		tail := 0.0
		if heading := me.Velocity.Subtract(wind); heading.Length() > 1 { // my tailpipe points down my heading through the air
			tail = math.Max(0, back.Dot(heading.Normalize()))
		}
		if span < arming(b.prey.velocity.Subtract(me.Velocity).Dot(back), tail, 1) {
			return 1
		}
		return 0
	}
	return 1
}

// bending is how hard he is turning as the track last saw him, m/s2: his
// acceleration across his own flight path. 15 is about a g and a half.
func bending(t *track) float64 {
	path := t.velocity.Subtract(t.blown) // the turn is the swing across his path through the air
	if path.Length() < 1 {
		return 0
	}
	path = path.Normalize()
	return t.swing.Subtract(path.Scale(t.swing.Dot(path))).Length()
}

// projected is where he goes by me, on my present line, WITH his measured turn
// carried on through the last few seconds: a pass projected as if he flew
// straight saw a pilot's lead turn onto my line only once it had closed the
// pass, and met him at 59-137 m. What is left along the line of closure is the
// range still to run, not the miss, so it is taken out: my position less the
// pass is the miss.
func projected(prey *track, me *flight.State, spot flight.Vec3) flight.Vec3 {
	relative := prey.velocity.Subtract(me.Velocity)
	at := 0.0
	if speed := relative.Dot(relative); speed > 1 {
		at = clamp(-spot.Subtract(me.Position).Dot(relative)/speed, 0, 60)
	}
	pass, least := spot.Add(relative.Scale(at)), math.Inf(1)
	for k := math.Max(0, at-3); k <= at+3; k += 0.05 {
		his := spot.Add(relative.Scale(k)).Add(prey.swing.Scale(0.5 * k * k))
		if gap := his.Subtract(me.Position).Length(); gap < least {
			pass, least = his, gap
		}
	}
	if closure := relative.Length(); closure > 1 {
		along := relative.Scale(1 / closure)
		pass = pass.Subtract(along.Scale(pass.Subtract(me.Position).Dot(along)))
	}
	return pass
}

// nearest flies both jets on as turns at the rates they are flying, his from
// his measured swing and mine from the acceleration I am flying, and returns
// the miss at the closest point inside the horizon (my position less his) and
// when it comes. Two jets in a hard turning fight each turn a quarter
// circle or more in that time, which a straight line, or a parabola, does not
// follow. Each turns its velocity through the air, and the wind it flies in,
// mine the wind at me, carries the whole circle.
func nearest(prey *track, me *flight.State, spot, own, wind flight.Vec3, horizon float64) (miss flight.Vec3, when float64) {
	const dt = 0.05
	rate := func(velocity, swing flight.Vec3) flight.Vec3 { // the turn's rate vector, rad/s
		speed := velocity.Dot(velocity)
		if speed < 1 {
			return flight.Vec3{}
		}
		return velocity.Cross(swing).Scale(1 / speed)
	}
	mine, his, fly, flown := me.Position, spot, me.Velocity.Subtract(wind), prey.velocity.Subtract(prey.blown)
	spin, turn := rate(fly, own), rate(flown, prey.swing)
	least := math.Inf(1)
	for k := 0.0; k <= horizon; k += dt {
		if gap := mine.Subtract(his); gap.Length() < least {
			least, miss, when = gap.Length(), gap, k
		}
		fly = fly.Add(spin.Cross(fly).Scale(dt)).Normalize().Scale(fly.Length())
		flown = flown.Add(turn.Cross(flown).Scale(dt)).Normalize().Scale(flown.Length())
		mine, his = mine.Add(fly.Add(wind).Scale(dt)), his.Add(flown.Add(prey.blown).Scale(dt))
	}
	return miss, when
}

// overtake is the planner's reflex against flying into its target from
// behind: once the pass, both jets flown on as turns, would come inside 1.2
// bubbles within three seconds while it closes on him from astern faster than
// 100 m/s, the aim
// goes the way escape chooses at the full pull and the gun waits, latched
// until the range opens. The planner's rehearsal scores a line inside 70 m
// down, but against a constant arc: in TestJink the expert overtook a jinker
// reversing every second or two at 170 m/s through high, low, saddle, lag and
// screw and rammed it. With this nobody rams it and the rounds landed still
// climb the ladder (intermediate 97, expert 184, superhuman 314). At any closure it broke
// off ordinary gun attacks on a drone flying straight, whose pass projects as
// a collision course: TestDroneKill's kills fell from 3, 12, 11 and 12 to 1,
// 9, 12 and 10, and the ladder inverted.
func (i *instance) overtake(a *craft, b *brain) {
	s := &b.routine
	me := &a.model.State
	if b.prey == nil || b.target < 0 {
		s.away = flight.Vec3{}
		return
	}
	quarry := i.aircraft[b.target]
	if quarry == nil || !quarry.alive || quarry.model == nil {
		s.away = flight.Vec3{}
		return
	}
	him := &quarry.model.State
	gap := him.Position.Subtract(me.Position)
	if gap.Length() > 1500 || gap.Dot(him.Velocity.Subtract(me.Velocity)) >= 0 {
		s.away = flight.Vec3{} // far, or the range is opening: the pass is over
		return
	}
	if s.away.Length() < 0.5 && me.Position.Subtract(him.Position).Dot(him.Velocity.Subtract(flight.Wind(him.Position, him.Time, quarry.model.Environment))) < 0 && me.Velocity.Subtract(him.Velocity).Dot(gap.Normalize()) > 100 { // astern of his heading, closing fast; the wind at him sampled here, since single player's mirrored pilot never steps to sample it
		seen := *b.prey
		seen.position, seen.velocity = him.Position, him.Velocity // in plain sight this close
		wind := flight.Wind(me.Position, me.Time, a.model.Environment)
		if miss, when := nearest(&seen, me, him.Position, flight.Vec3{}, wind, 3); when > 0.1 && when < 3 && miss.Length() < 1.2*bubble {
			speed := flight.Equivalent(me.Velocity.Subtract(wind).Length(), me.Position.Y, a.model.Environment)
			wing := math.Min(b.skill.pull, a.model.Airframe.Limit.Positive*math.Pow(speed/corner(a.model), 2))
			s.away = escape(miss, when, me, wind, me.Position.Y < height(him.Position, a.model.Environment)-tie, false, wing)
		}
	}
	if s.away.Length() > 0.5 {
		b.aim = airflow(me, a.model.Environment).Normalize().Add(s.away.Scale(2)).Normalize()
		b.g, b.shoot = b.skill.pull, false
	}
}

// Trailing a jet, the gun's range: the stand the power holds, and the range
// inside which the trigger is free while closing on it.
const (
	stand = 350.0 // m
	hold  = 450.0 // m
)

// tie is how close two heights are to count as one. Two jets level with each
// other read apart by the lean of the level and the wind along it, a few
// millimetres, and by the curve of the earth under a line held straight
// rather than at a height: a jet flown straight and level from 2.8 km out
// arrives over the middle of a joust 0.6 m lower than he started, and one
// 5.5 km off stands 2.4 m above a line level where the other jet is. A choice
// hung on those metres would turn on how a line was flown rather than on the
// geometry. Level, the run-in's line goes under him and a close pass is
// cleared over him, the ways each fell when they were first flown.
const tie = 3 // m

// escape is the way to clear a pass coming inside the bubble: the way the miss
// already lies, or over him, or under when below, when the miss is too small
// to have a direction, kept while the wing can open the pass to 1.6 bubbles by
// the time it comes. A slow wing that cannot takes whichever of that, over and
// under opens it most, gravity counted: over him the lift is spent holding the
// jet up, under him gravity adds to it. At 165 kt over him came to 71 m by a
// pass 5 s out. The water is the deck recovery's.
//
// Chased, his nose within 30 degrees of me, his path follows mine, and the way
// across his height meets him: the expert at 151 kt, 950 ft above mimic climbing
// at it nose on, took under for gravity and passed him at 66 m. So chased, the
// choice is the vertical away from him or the miss's own way kept level. Held to that
// against every jet, 28 of the 84 crossings in TestScriptClearsTheCrossing went
// inside the bubble: a jet crossing in a straight line from below carries on
// above the meeting point, and under is the way out.
func escape(miss flight.Vec3, when float64, me *flight.State, wind flight.Vec3, below, chased bool, wing float64) flight.Vec3 {
	away := miss.Normalize()
	if miss.Length() < bubble/2 {
		away = flight.Vec3{Y: 1}
		if below {
			away = flight.Vec3{Y: -1}
		}
	}
	path := me.Velocity.Subtract(wind).Normalize()        // the lift that opens the miss is square to my path through the air
	reach := func(d flight.Vec3) (flight.Vec3, float64) { // the way, across my path, and the miss it makes by the pass
		d = d.Subtract(path.Scale(d.Dot(path)))
		if d.Length() < 0.1 {
			return d, -1
		}
		d = d.Normalize()
		return d, miss.Add(d.Scale(0.5 * 9.81 * math.Max(wing-d.Y, 0) * when * when)).Length()
	}
	if _, kept := reach(away); kept < 1.6*bubble {
		best := kept
		ways := []flight.Vec3{{Y: 1}, {Y: -1}, miss}
		if chased { // over him or under when below, or the miss's own way kept level
			ways = []flight.Vec3{{Y: 1}, {X: miss.X, Z: miss.Z}}
			if below {
				ways[0] = flight.Vec3{Y: -1}
			}
		}
		for _, c := range ways {
			if d, far := reach(c); far > best {
				best, away = far, d
			}
		}
	}
	return away
}

// approach flies the run-in through steer(): a level line aimed to pass him
// 400 m on one side, re-aimed only when the pass would come inside the margin
// or go wider than a fight can be joined from, then the lead turn toward his
// side. A turn toward him closes the pass, so while the pass would come inside
// the margin the turn holds its line until he has gone by (stage 15's merge
// learnt that at 115 m).
func (i *instance) approach(slot int, a *craft, spot, want flight.Vec3, span float64, tick uint64) flight.Inputs {
	b, m := a.brain, a.model
	me := &m.State
	s := &b.routine
	b.shoot = false // no head-on guns: steer() would take the stick to track him through the pass
	pass := projected(b.prey, me, spot)
	if s.side.Length() < 0.5 {
		miss := me.Position.Subtract(pass)
		miss.Y = 0
		if miss.Length() >= 100 {
			s.side = miss.Normalize() // the side the run-in already gives
		} else {
			flat := flight.Vec3{X: want.X, Z: want.Z}.Normalize()
			s.side = flight.Vec3{X: -flat.Z, Z: flat.X}
			if battle.Roll(i.environment.Seed, uint64(slot)+173, tick) < 0.5 {
				s.side = s.side.Scale(-1)
			}
		}
	}
	apart := me.Position.Subtract(pass).Dot(s.side)
	clear := me.Position.Subtract(pass).Length() // the same miss in three dimensions
	path := airflow(me, m.Environment)
	flat := flight.Vec3{X: path.X, Z: path.Z}.Normalize()
	if span < b.tactics.script.lead && b.skill.library >= 2 {
		s.turning = true // the novice holds its line through the pass and turns after it
	}
	b.g, b.throttle, b.reheat, b.brake = b.skill.pull, 1, 0, 0 // military power, as the user runs in
	closing := math.Max(me.Velocity.Subtract(b.prey.velocity).Dot(want), 50)
	line := func() {
		point := spot.Add(b.prey.velocity.Subtract(b.prey.blown).Scale(span / closing)).Add(s.side.Scale(offset)).Subtract(me.Position) // where we meet in the air we share: the line is flown through it
		s.course = flight.Vec3{X: point.X, Z: point.Z}.Normalize()
	}
	// A full lead turn from 1.6 km moves the jet about 390 m toward him before
	// the pass, the whole offset, so the turn stops at the margin and the jet
	// flies straight on; only a pass he closes himself, turning onto my line,
	// is moved out again. Latching the stop and re-aiming the line to 400 m
	// turned the jet back the other way on every pass, and still met a pilot
	// turning toward it at 59-152 m.
	//
	// The hold costs the most against a pilot lead-turning toward my side: he
	// crosses my line turning while I fly straight, and mimic doing it won all
	// 8 such jousts, first heater at 18.0 s, the bandit 141-154 degrees off him
	// at the pass and he 53. So the instructor tiers (library 3 and up) take the
	// pass's separation in the VERTICAL: the lead turn goes on toward his side
	// with the line raised, or lowered when he is above, 2 parts to its 2, and
	// he goes by over or under the canopy instead of across a held line.
	// Measured with the cold rule (reheat), the joust's 32 against mimic
	// (mimic's deaths/the bandit's): expert 24/7 -> 30/2, superhuman 28/4 -> 32/0,
	// and no pass inside the bubble in TestScriptPass. A gain of 1 read 31/1 and
	// 32/0 but passed inside the bubble 18 times; before the cold rule, gains of
	// 1, 2 and 4 read 11/5, 9/5 and 8/8 over 16 against 8/8, with 24, 1 and 1
	// passes inside it, every tier flying it.
	//
	// Those passes were measured with stages 6, 11, 14 and 15 of the old planner
	// beneath the script. Flown as single player flies it, the merge came
	// inside the bubble in 11 of the expert's 32 fights in still air and 16 in
	// single player's wind (the superhuman 0 and 16, the intermediate tier 6 and 8),
	// closest 93-129 m, and 01a118cd met the pilot at 141 m: the hold judged the
	// pass on the side distance alone and never counted the climb. So the pass
	// is judged in three dimensions, and once it would come inside 1.3 bubbles
	// every tier that lead-turns puts the whole pull into the vertical, four
	// parts up and none toward him; and a tier that sees his turn late stops its
	// lead turn earlier, 300 m further out for each second of perception delay
	// (the intermediate tier's 0.5 s; at 100 m it still met him at 104-115 m). No
	// merge comes inside the bubble in either air, and it costs the instructor
	// tiers about a third of their wins, which they took from the close pass;
	// the user ruled the bubble wins. Won and lost against mimic over 32,
	// still air then wind, before and after: intermediate 21/11 20/11 -> 17/12 21/11,
	// expert 30/0 28/3 -> 19/12 19/6, superhuman 31/1 31/1 -> 19/11 21/8. Declined:
	// the escape with the lead turn kept, four parts up (20/10 17/13, two
	// merges inside in wind), one part toward him and three up (19/11 19/10, one
	// inside), triggered at 1.1 bubbles (20/9 16/15), at the margin (19/11
	// 17/10), and the stick mapping the flight control law flies (stage 6's
	// delivery) for the run-in instead (25/6 24/8, inside the bubble in 16 of
	// 32 fights, closest 39 m).
	//
	// The cost was all in one geometry: a pilot lead-turning toward my side
	// closed the pass inside 1.3 bubbles every time, the escape fired a second
	// or two before it, and the instructor tiers came out of the merge pointing
	// at the sky. Against mimic turning toward it the expert won 3 and lost 12 of
	// 16 (3/6, 7 undecided, in wind) where it had won 14 and lost 1, and fired
	// the first heater in none of them. So the instructor tiers fly their line
	// to a pass `vertical` off his height and the separation is there before he
	// turns: the lead turn goes on, the escape never fires (TestScriptPass:
	// every instructor pass at 247 m or more, 189-195 m without it), and no
	// merge comes inside the bubble. Against mimic over 32: expert 32/0 31/1,
	// superhuman 30/1 32/0, still air then wind, first heater in all 32.
	//
	// Every tier flies that line since both jets flew their fight weight
	// (bots_fuel, the presets' fuel, 2026-10-12). Lighter, mimic's lead turn
	// closed the pass faster than the intermediate tier and the novice, flying their
	// line level, saw it: the intermediate met him at 115-149 m in 9 of 128 heater
	// jousts and 5 of 128 guns jousts, its escape starting 875 m out and
	// diving from wings level, a half roll before any pull; the novice at
	// 93-110 m in 2 and 2, moving its line out from 1 km. On the vertical line
	// no merge came inside the bubble in any of the 512, and won and lost in
	// the heater jousts, still air then wind, went intermediate 41/23 46/18 -> 38/25
	// 55/8, novice 2/62 7/57 -> 3/61 6/57.
	stop := margin + 300*b.skill.delay
	rise, meet := -1.0, height(spot, a.model.Environment) // his height at the pass
	if me.Position.Y > meet+tie {
		rise = 1
	}
	// The line climbs, or dives, to the height of the pass: vertical off his
	// level by the time we meet, at the closure we have, along the path through
	// the air the line is flown onto.
	travel := math.Max(airflow(me, m.Environment).Length()*span/closing, 1)
	climb := clamp((meet+rise*vertical-me.Position.Y)/travel, -0.15, 0.25)
	switch {
	case s.turning && clear < 1.3*bubble:
		s.branch = "hold"
		b.aim = flat.Add(flight.Vec3{Y: 4 * rise}).Normalize()
	case s.turning && apart < stop && b.skill.library >= 3:
		s.branch = "hold"
		b.aim = flat.Add(s.side.Scale(-2)).Add(flight.Vec3{Y: 2 * rise}).Normalize()
	case s.turning && apart < 1.3*bubble:
		s.branch = "hold"
		line()
		b.aim = flight.Vec3{X: s.course.X, Y: climb, Z: s.course.Z}.Normalize()
	case s.turning && apart < stop:
		s.branch = "hold"
		b.aim = flight.Vec3{X: flat.X, Y: climb, Z: flat.Z}.Normalize()
	case s.turning:
		s.branch = "lead"
		b.aim = flat.Add(s.side.Scale(-2)).Normalize() // toward his side of me
	default:
		s.branch = "line"
		if s.course.Length() < 0.5 || apart < margin || apart > 1000 {
			line()
		}
		b.aim = flight.Vec3{X: s.course.X, Y: climb, Z: s.course.Z}.Normalize()
		if apart >= margin {
			b.g = 3 // a line, gently; a pass closing inside the margin is moved out with the whole pull
		}
	}
	b.play = s.branch
	in := b.steer(m, tick)
	// The heaters stay live on the way in: a joust's hold (free) keeps them on
	// the rail until the merge, and where weapons are free from the first tick
	// a head-on 9M is a shot (stage 0 won the free-for-all against the mush
	// 15-0 with it, where holding it lost 2-6).
	b.shoot = true
	return in
}
