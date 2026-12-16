// Mochi world: Browser battle boundary (WebAssembly)
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

//go:build js && wasm

// Single-player damage runs the SAME battle package the multiplayer server runs
// natively. Hulks are model-less target bodies for the AI aircraft; the
// ownship's body binds into the flight model's damage state, so hits change the
// aero. The gun's volley and fly carry their layouts on their own functions.
//
// blast input words: 0 target, 1-3 burst point, 4-6 target position, 7-10
// attitude, 11 shooter identity, 12 tick. Output: 0 kill, 1 mask.
//
// progress input words: 0 ownship throttle, 1 tick, 2 reset (1 clears all
// battle state on mission start), 3 the fire drill (1 port engine secured, 2
// starboard, 4 the extinguisher discharged this frame). Output: 0-5 ownship
// (fire left, fire right, burning, killed, event mask, leak), then 9 words per
// hulk from 6: fire left, fire right, burning, killed, event mask, thrust loss,
// wing loss, element total, leak; 60 the seconds since the ownship last
// damaged hulk 0, -1 if it never has or another has since; 61 and 64 the
// seconds since the ownship and hulk 0 last damaged themselves (a mission open
// to air-to-ground), -1 likewise; 62 and 63 the stores burning on the
// ownship's and hulk 0's rails, as attach masks; 65 the seconds since hulk 0
// last damaged the ownship, -1 if it never has or another has since.
package main

import (
	"math"
	"syscall/js"

	"world/games/air/aircraft"
	"world/games/air/battle"
	"world/games/air/flight"
)

// The event mask bits shared with the client. A leak is no event: it crosses
// as a word of its own.
const (
	mask_fire = 1 << iota
	mask_pilot
	mask_explode
	mask_jam
	mask_shed
)

// hulks is how many target bodies rig accepts: the bandit and up to five
// neutral traffic aircraft, which is what progress's 65 words hold - the
// ownship's six, nine for each hulk, the bandit's damage age at 60, the
// ownship's own at 61, the two cook-off masks at 62 and 63, the bandit's
// own damage age at 64 and the ownship's age of the bandit's damage at 65.
// It used to accept nine, and the first used hulk past the sixth indexed off
// the buffer, so the client read the previous frame's fires and kills for
// every aircraft.
const hulks = 6

// progress_words is the progress output's length, and the client's
// battle_output (apps/air flight.ts) is that long. The constant below does not
// compile if a hulk's block would reach the damage age.
const progress_words = 66

const _ = uint(60 - (6 + hulks*9))

type hulk struct {
	body      battle.Body
	condition battle.Condition
	damage    flight.DamageState
	fitting   string // the fitting text its geometry was built for (racks)
	used      bool
}

var (
	fleet     [hulks]hulk
	condition battle.Condition // the ownship's fires and pilot
	arsenal   []float64        // battle buffer scratch
	airborne  []battle.Round   // gun rounds in flight, both shooters' (#real-TOF)
)

func battles() map[string]any {
	arsenal = make([]float64, progress_words)
	return map[string]any{
		"hulk":     guard(rig),
		"racks":    guard(racks), // NOT "stores": every table here merges into ONE flat export map, and main.go already owns that name for the ownship's store mask — a collision would silently replace it
		"volley":   guard(volley),
		"fly":      guard(fly),
		"blast":    guard(blast),
		"progress": guard(progress),
	}
}

// rig builds or resets the hulk at an index: hulk(index, aircraft) -> bool.
func rig(this js.Value, arguments []js.Value) any {
	index := arguments[0].Int()
	if index < 0 || index >= hulks {
		return false
	}
	airframe := aircraft.Get(arguments[1].String())
	if airframe == nil {
		return false
	}
	h := &fleet[index]
	h.damage = flight.DamageState{}
	h.condition = battle.Condition{Damager: -1}
	bare, _, _ := airframe.Loading(airframe.Default...)
	h.body = battle.Body{Airframe: airframe, Parts: battle.Parts(airframe, bare), Damage: &h.damage, Condition: &h.condition}
	h.fitting = ""
	if len(arguments) > 2 {
		h.body.Stores = uint64(arguments[2].Float()) // the rig may declare the rack it starts with; battle.stores keeps it in step
	}
	if len(arguments) > 3 {
		h.fit(arguments[3])
	}
	h.used = true
	return true
}

// racks sets a hulk's attached-point mask (bit i = Airframe.Points[i]) and,
// as its third argument, its fitting, spelt as stores() reads it. A hulk has
// no flight model to derive rails from, so the client pushes the bandit's
// mask as rounds leave; without it the empty rails keep cooking off.
func racks(this js.Value, arguments []js.Value) any {
	index := arguments[0].Int()
	if index < 0 || index >= hulks || !fleet[index].used {
		return false
	}
	if len(arguments) > 2 {
		fleet[index].fit(arguments[2])
	}
	fleet[index].body.Stores = uint64(arguments[1].Float())
	return true
}

// fit gives a hulk the hit geometry of what it carries; a fitting it already
// has, or one it cannot read, changes nothing.
func (h *hulk) fit(value js.Value) {
	if value.Type() != js.TypeString {
		return
	}
	text := value.String()
	if text == h.fitting {
		return
	}
	if fitting, ok := fitting_parse(text, h.body.Airframe); ok {
		h.body.Fit(fitting)
		h.fitting = text
	}
}

// events folds battle events into the client's bitmask.
func events(list []battle.Event) float64 {
	mask := 0
	for _, e := range list {
		switch e.Kind {
		case "fire":
			mask |= mask_fire
		case "pilot":
			mask |= mask_pilot
		case "explode":
			mask |= mask_explode
		case "jam":
			mask |= mask_jam
		case "shed":
			mask |= mask_shed
		}
	}
	return float64(mask)
}

// aim resolves a target selector into its body and pose.
func aim(words []float64) (*battle.Body, flight.Vec3, flight.Quat) {
	target := int(words[0])
	if target < 0 {
		if model == nil {
			return nil, flight.Vec3{}, flight.Quat{}
		}
		return own(), model.State.Position, model.State.Attitude
	}
	if target >= hulks || !fleet[target].used {
		return nil, flight.Vec3{}, flight.Quat{}
	}
	return &fleet[target].body,
		flight.Vec3{X: words[10], Y: words[11], Z: words[12]},
		flight.Quat{W: words[13], X: words[14], Y: words[15], Z: words[16]}
}

// own is the ownship's battle body: its geometry, its damage and fires, and
// the stores its model carries, so a round on its rail is there to be hit.
func own() *battle.Body {
	return &battle.Body{Airframe: model.Airframe, Parts: parts(), Damage: &model.State.Damage, Condition: &condition, Stores: model.Attached()}
}

// cache of the ownship's part geometry (rebuilt when the model or what it
// carries changes).
var (
	geometry []battle.Part
	geared   *flight.Model
)

func parts() []battle.Part {
	if geared != model {
		geometry = battle.Parts(model.Airframe, model.Fitted())
		geared = model
	}
	return geometry
}

// volley spawns one burst of REAL rounds: [0 shooter identity (0 ownship, 1
// bandit), 1-3 muzzle position, 4-6 forward, 7-9 up, 10-12 right, 13-15
// shooter velocity, 16 rounds, 17 tick, 18 ground (1: a mission open to
// air-to-ground, whose rounds live battle.Long)]. The rounds join the shared
// airborne set; fly() resolves them.
func volley(this js.Value, arguments []js.Value) any {
	receive(arguments[0], arsenal[:19])
	shooter := battle.Pose{
		Position: flight.Vec3{X: arsenal[1], Y: arsenal[2], Z: arsenal[3]},
		Forward:  flight.Vec3{X: arsenal[4], Y: arsenal[5], Z: arsenal[6]},
		Up:       flight.Vec3{X: arsenal[7], Y: arsenal[8], Z: arsenal[9]},
		Right:    flight.Vec3{X: arsenal[10], Y: arsenal[11], Z: arsenal[12]},
		Velocity: flight.Vec3{X: arsenal[13], Y: arsenal[14], Z: arsenal[15]},
	}
	seed := uint64(0)
	if model != nil {
		seed = model.Environment.Seed
		shooter.Wind = flight.Wind(shooter.Position, model.State.Time, model.Environment) // the air the rounds fly through
		place, level := model.Environment.Theatre().Survey(shooter.Position)
		shooter.Level, shooter.Altitude = flight.Between(level, model.Environment.Theatre()).Vector(flight.Vec3{Y: 1}), place.Altitude // they fall down the level up at the muzzle
	}
	born := battle.Volley(shooter, int(arsenal[16]), seed, uint64(arsenal[0]), uint64(arsenal[17]))
	if arsenal[18] > 0.5 {
		for r := range born {
			born[r].Span = battle.Long // long enough for a jet to fly into its own rounds
		}
	}
	airborne = append(airborne, born...)
	return len(airborne)
}

// grazed is where the near-miss block sits in fly's output: after the whole
// impact table, at a FIXED offset, so a reader finds it without counting
// impacts. Four slots — the gap in metres then the miss in the bandit's body
// frame — and the gap is negative when no round came near enough to measure.
const grazed = 3 + 3*battle.ImpactPoints

// aloft is where fly says how many rounds are still in the air after the
// step: the ownship's, then the bandit's. A joust the pilot has lost waits on
// his (the server's reckon), and gun rounds are the one part of what he left
// flying that the engine cannot see.
const aloft = grazed + 4

// flown is fly's whole output length. It is written in full on every path,
// including the early returns: CopyBytesToJS fills only as many bytes as it is
// given, so a short write would leave the previous tick's numbers standing in
// the slots it skipped.
const flown = aloft + 2

// fly advances every airborne round one step and resolves arrivals: ownship
// rounds (identity 0) against the bandit hulk, bandit rounds (identity 1)
// against the ownship model, and in a mission open to air-to-ground each
// round against the jet that fired it too, once clear of its gun
// (battle.Round.Free). Input: [0 dt, 1 invulnerable (rounds pass through the
// ownship), 2 bandit present, 3-5 bandit position, 6-9 bandit attitude, 10-12
// bandit velocity, 13 the burst's opening tick (below), 14 ground]. Output: [0 hits on the bandit, 1 hits on
// the ownship, 2 impact count, then x|y|z per impact in the BANDIT's body
// frame, then at `grazed` the closest MISS of an ownship round this tick:
// gap in metres (negative for none) and the point in the bandit's body frame,
// then at `aloft` the ownship's and the bandit's rounds still in the air]
// — ownship damage itself flows through the model and progress() as always.
//
// The miss is here because Strike reports nothing at all when a round goes
// past, so a burst that connected was fully described and a burst that missed
// was silent. It is the gun's answer to the missiles' Least and Off.
func fly(this js.Value, arguments []js.Value) any {
	receive(arguments[0], arsenal[:15])
	dt := arsenal[0]
	// arsenal[13]: the tick the current burst opened on. A 20 mm round flies
	// for four seconds and bursts come closer together than that, so without
	// this the last burst's rounds are still in the air and quietly set the
	// next burst's "closest miss". Negative measures nothing, which is the
	// state before a trigger has ever been pulled.
	since := arsenal[13]
	if dt <= 0 || len(airborne) == 0 {
		empty := make([]float64, flown)
		empty[grazed] = -1
		send(empty, arguments[1])
		return 0
	}
	invulnerable := arsenal[1] > 0.5
	present := arsenal[2] > 0.5 && fleet[0].used
	ground := arsenal[14] > 0.5
	position := flight.Vec3{X: arsenal[3], Y: arsenal[4], Z: arsenal[5]}
	attitude := flight.Quat{W: arsenal[6], X: arsenal[7], Y: arsenal[8], Z: arsenal[9]}
	velocity := flight.Vec3{X: arsenal[10], Y: arsenal[11], Z: arsenal[12]}
	seed := uint64(0)
	if model != nil {
		seed = model.Environment.Seed
	}
	bandit_hits, own_hits := 0, 0
	var impacts []flight.Vec3
	closest, spot, measured := 0.0, flight.Vec3{}, false
	alive := airborne[:0]
	for r := range airborne {
		round := &airborne[r]
		landed := false
		if (round.Shooter == 0 || round.Free(ground)) && present {
			hit, _, impact := battle.Strike(round, position, attitude, velocity, &fleet[0].body, dt, seed)
			if hit {
				bandit_hits++
				if len(impacts) < battle.ImpactPoints {
					impacts = append(impacts, impact)
				}
				fleet[0].condition.Damager = round.Shooter // the pilot's round, or in a mission open to air-to-ground the bandit's own
				fleet[0].condition.Damaged = 0
				landed = true
			} else if round.Shooter == 0 && since >= 0 && float64(round.Born) >= since {
				if gap, at, near := battle.Near(round, position, attitude, velocity, &fleet[0].body, dt); near && (!measured || gap < closest) {
					closest, spot, measured = gap, at, true
				}
			}
		}
		if !landed && (round.Shooter != 0 || round.Free(ground)) && model != nil && !invulnerable {
			body := own()
			hit, _, _ := battle.Strike(round, model.State.Position, model.State.Attitude, model.State.Velocity, body, dt, seed)
			if hit {
				own_hits++
				condition.Damager = round.Shooter // the bandit's round, or in a mission open to air-to-ground the pilot's own
				condition.Damaged = 0
				landed = true
			}
		}
		if landed {
			continue
		}
		if model != nil {
			round.Feel(model.Environment, model.State.Time)
		}
		if !battle.Fly(round, dt) {
			alive = append(alive, *round)
		}
	}
	airborne = alive
	out := make([]float64, flown)
	out[0], out[1], out[2] = float64(bandit_hits), float64(own_hits), float64(len(impacts))
	for n, point := range impacts {
		out[3+3*n], out[4+3*n], out[5+3*n] = point.X, point.Y, point.Z
	}
	out[grazed] = -1
	if measured {
		out[grazed] = closest
		out[grazed+1], out[grazed+2], out[grazed+3] = spot.X, spot.Y, spot.Z
	}
	for _, round := range airborne {
		if round.Shooter == 0 {
			out[aloft]++
		} else {
			out[aloft+1]++
		}
	}
	send(out, arguments[1])
	return bandit_hits + own_hits
}

func blast(this js.Value, arguments []js.Value) any {
	receive(arguments[0], arsenal[:15])
	// blast reuses the aim layout with the pose at different offsets.
	selector := [17]float64{arsenal[0]}
	copy(selector[10:13], arsenal[4:7])
	copy(selector[13:17], arsenal[7:11])
	body, position, attitude := aim(selector[:])
	if body == nil {
		out := [3]float64{0, 0, 0}
		send(out[:], arguments[1]) // an unresolved target must still write the output: a stale buffer read as the previous blast's verdict
		return 0
	}
	point := flight.Vec3{X: arsenal[1], Y: arsenal[2], Z: arsenal[3]}
	// The seed only once a model exists, as fly does: a hulk target with no
	// model - aim resolves one out of `fleet` without touching model - would
	// panic, and the recovery returns a "panic: ..." string without writing
	// the output buffer: exactly the stale-verdict hazard the
	// unresolved-target branch above exists to prevent. No export may
	// require another to have run first (see scratch).
	seed := uint64(0)
	if model != nil {
		seed = model.Environment.Seed
	}
	class := battle.Heater // word 13: the warhead class, defaulting to the 9M's charge
	if arsenal[13] > 1 {
		class = arsenal[13]
	}
	closure := arsenal[14] // word 14: missile-target relative speed at the fuse, m/s; 0 = the 650 anchor (#57)
	kill, raised, struck := battle.Warhead(class, point, closure, position, attitude, body,
		seed, uint64(arsenal[11]), uint64(arsenal[12]))
	if kill || len(raised) > 0 {
		body.Condition.Damager = int(arsenal[11])
		body.Condition.Damaged = 0
	}
	// Output: kill, event mask, then the fragment impact points in the
	// target's body frame — the client draws the connecting evidence there.
	var out [37]float64
	if kill {
		out[0] = 1
	}
	out[1] = events(raised)
	out[2] = float64(len(struck))
	for h, hit := range struck {
		out[3+h*3], out[4+h*3], out[5+h*3] = hit.X, hit.Y, hit.Z
	}
	// Diagnostic tail (#85): the miss and the target position AS THIS JUDGE
	// MEASURED THEM. A fusing the client recorded at 2.0 m returned nothing,
	// and the only way that happens is this measurement disagreeing with the
	// client's — rotation preserves length, so the relative vector's length is
	// exactly the miss Warhead judged.
	relative := point.Subtract(position)
	tail := 3 + len(struck)*3
	out[tail] = relative.Length()
	out[tail+1], out[tail+2], out[tail+3] = position.X, position.Y, position.Z
	send(out[:tail+4], arguments[1])
	return kill
}

func progress(this js.Value, arguments []js.Value) any {
	receive(arguments[0], arsenal[:4])
	// Read before the output is cleared: it is written into the same buffer,
	// which zeroed the throttle and the drill before the cascade read them, so
	// every ownship engine fire starved and the bottle never fired.
	throttle, tick, drill := arsenal[0], uint64(arsenal[1]), int(arsenal[3])
	if arsenal[2] != 0 { // mission reset: everything pristine
		airborne = airborne[:0]
		bomb_reset()
		condition = battle.Condition{Damager: -1}
		if model != nil {
			model.State.Damage = flight.DamageState{} // the ownship's flight damage too: "pristine" excluded it, which only a full remount cleared
		}
		for i := range fleet {
			if fleet[i].used {
				fleet[i].damage = flight.DamageState{}
				fleet[i].condition = battle.Condition{Damager: -1}
			}
		}
	}
	// Same reason as blast: the hulk loop below advances bodies out of `fleet`
	// and needs the seed whether or not a model was ever built.
	seed := uint64(0)
	if model != nil {
		seed = model.Environment.Seed
	}
	out := arsenal[:progress_words]
	for i := range out {
		out[i] = 0
	}
	if model != nil {
		body := own()
		secure := [2]bool{drill&1 != 0, drill&2 != 0}
		if drill&4 != 0 {
			battle.Extinguish(body, secure) // the FIRE EXTGH pushbutton this frame (NATOPS 2.14.2): the host holds the bottle and raises the bit once
		}
		raised := battle.Advance(body, model, throttle, secure, 60, model.Environment.Seed, 0, tick)
		out[0], out[1] = condition.Fire[0], condition.Fire[1]
		out[2], out[3] = bit(condition.Burning), bit(condition.Killed)
		out[4] = events(raised)
		out[5] = model.State.Damage.Leak
	}
	for i := range fleet {
		h := &fleet[i]
		if !h.used {
			continue
		}
		throttle := 0.8
		if i == 0 && bandit != nil {
			throttle = bandit.Throttle() // the bandit's fires feed on ITS lever, so the brain's fire drill (#130) can starve them
		}
		raised := battle.Advance(&h.body, nil, throttle, [2]bool{}, 60, seed, uint64(i+1), tick)
		base := 6 + i*9
		out[base], out[base+1] = h.condition.Fire[0], h.condition.Fire[1]
		out[base+2], out[base+3] = bit(h.condition.Burning), bit(h.condition.Killed)
		out[base+4] = events(raised)
		out[base+5] = (h.damage.Engine[0] + h.damage.Engine[1]) / 2
		out[base+6] = wings(h)
		out[base+7] = sum(h.damage.Element)
		out[base+8] = h.damage.Leak // the visible wound the client streams as fuel mist (#244)
	}
	// How long since the ownship last damaged the bandit, by gun or by a blast
	// that hurt it: the client credits the bandit's fall to the pilot inside
	// the minute the server gives a match's killer (games/air credit).
	out[60] = -1
	if fleet[0].used && fleet[0].condition.Damager == 0 {
		out[60] = fleet[0].condition.Damaged
	}
	// How long since each jet last damaged itself, by its own rounds or its
	// own missile's burst: its death inside the minute is its own weapon's.
	out[61], out[64] = -1, -1
	if model != nil && condition.Damager == 0 {
		out[61] = condition.Damaged
	}
	if fleet[0].used && fleet[0].condition.Damager == 1 {
		out[64] = fleet[0].condition.Damaged
	}
	// How long since the bandit last damaged the ownship: the pilot's fall
	// inside the minute, the sea's or the ground's included, is its kill, as a
	// match's credit names it.
	out[65] = -1
	if model != nil && condition.Damager == 1 {
		out[65] = condition.Damaged
	}
	// The stores burning on the rails, as attach masks: the ownship's and
	// the bandit's, in the last two words.
	if model != nil {
		out[62] = cooking(&condition)
	}
	if fleet[0].used {
		out[63] = cooking(&fleet[0].condition)
	}
	send(out, arguments[1])
	return nil
}

// cooking is the mask of the stores burning on a jet's rails, bit i the
// airframe's point i, as a float64 the way the store masks cross: exact well
// past the points' bit count.
func cooking(c *battle.Condition) float64 {
	mask := 0.0
	for i, fuse := range c.Cook {
		if fuse > 0 && i < 53 {
			mask += math.Pow(2, float64(i))
		}
	}
	return mask
}

// wings reports the worst per-wing outboard loss for the AI's spiral logic.
func wings(h *hulk) float64 {
	worst, base := 0.0, 0
	for si := range h.body.Airframe.Surfaces {
		s := &h.body.Airframe.Surfaces[si]
		if s.Kind == flight.Wing && h.damage.Element != nil {
			loss, count := 0.0, 0
			for ei := len(s.Elements) / 2; ei < len(s.Elements); ei++ {
				if base+ei < len(h.damage.Element) {
					loss += h.damage.Element[base+ei]
					count++
				}
			}
			if count > 0 && loss/float64(count) > worst {
				worst = loss / float64(count)
			}
		}
		base += len(s.Elements)
	}
	return worst
}

func sum(values []float64) float64 {
	total := 0.0
	for _, v := range values {
		total += v
	}
	return total
}

func bit(b bool) float64 {
	if b {
		return 1
	}
	return 0
}
