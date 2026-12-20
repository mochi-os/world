// Mochi world: Air bombs for the browser
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

//go:build js && wasm

package main

import (
	"strconv"
	"syscall/js"

	"world/games/air/battle"
	"world/games/air/flight"
)

// Bombs in their fall (battle/bomb.go), flown by the same Go the world server
// flies them with. Single player releases its own from the model (bomb_drop)
// and their fuzes burst them here. A match's client copies each bomb the
// server says a jet let go (bomb_copy) and flies it only to draw it: the
// copy's fuze is safe, and the server's burst says where it went off.

var (
	falling []battle.Bomb
	clouds  []battle.Cloud // single player's bursts spreading out (bomb_harm)
	copied  [10]float64    // bomb_copy's words
	owed    []float64      // the records of bombs done that no bomb_fall output had room for, oldest first: each is told once, by the next call with room
	report  []float64      // bomb_fall's output, kept between calls
)

// bomb_record is the words bomb_fall gives each bomb: its number, position,
// velocity, fate (0 falling, 1 burst, 2 dud), whether it met something in the
// air (a jet it struck) rather than the ground or the sea, the crater its
// burst dug in the ground, its radius and depth, m (0 for none), and how far
// its retarding tail stands open, 0 to 1 (battle.Bomb.Open).
const bomb_record = 12

// bomb_copies is the most bombs in their fall the client flies before
// bomb_copy refuses another: as many as a bomb_fall the page sizes for
// (apps/air flight.ts BOMBS_TOLD) tells, so an untrusted world server's
// flood of bomb events cannot have the core fly thousands for minutes.
const bomb_copies = 64

func bomb_exports() map[string]any {
	return map[string]any{
		"bomb_drop":    guard(bomb_drop),
		"bomb_copy":    guard(bomb_copy),
		"bomb_fall":    guard(bomb_fall),
		"bomb_predict": guard(bomb_predict),
		"bomb_harm":    guard(bomb_harm),
	}
}

func bomb_reset() {
	falling = falling[:0]
	clouds = clouds[:0]
	owed = owed[:0]
}

// bomb_drop releases the ownship's bomb from a station (store, station,
// number, mechanical fuzing, electronic fuzing, drag; apps/air delivery.ts
// names them): true when the model's point there held that store and it left.
func bomb_drop(this js.Value, arguments []js.Value) any {
	if model == nil {
		return false
	}
	point, store, ok := model.Airframe.Resolve(arguments[0].String() + strconv.Itoa(arguments[1].Int()))
	if !ok {
		return false
	}
	b, ok := battle.Release(model, point, store, 0, uint64(arguments[2].Float()), fuzing(arguments, 3))
	if ok {
		falling = append(falling, b)
	}
	return ok
}

// fuzing is the fuze a release's arguments set from the one at first on: its
// mechanical fuzing, electronic fuzing and drag (battle.Fuzing, Fuze.Retard).
func fuzing(arguments []js.Value, first int) battle.Fuze {
	fuze := battle.Fuzing(arguments[first].String(), arguments[first+1].String())
	fuze.Retard = arguments[first+2].String() == "retarded"
	return fuze
}

// bomb_copy copies a bomb another host released, in the client's frame
// (words: 0 number, 1-3 position, 4-6 velocity, 7 the match's clock when it
// left, 8 the shooter's slot, 9 1 when its retarding tail opens; then the
// store's kind): true when the catalogue knows the kind and fewer than
// bomb_copies bombs are falling.
func bomb_copy(this js.Value, arguments []js.Value) any {
	if model == nil || len(falling) >= bomb_copies {
		return false
	}
	receive(arguments[0], copied[:])
	b, ok := battle.Released(model.Airframe, model.Environment.Theatre(), arguments[1].String(),
		flight.Vec3{X: copied[1], Y: copied[2], Z: copied[3]}, flight.Vec3{X: copied[4], Y: copied[5], Z: copied[6]},
		copied[7], int(copied[8]), uint64(copied[0]), battle.Fuze{Retard: copied[9] == 1})
	if ok {
		falling = append(falling, b)
	}
	return ok
}

// bomb_predict is the fall a bomb released now from the ownship's station
// would fly onto the level the aiming takes the ground for (store, station,
// mechanical fuzing, electronic fuzing, drag, the level's altitude, output), as the
// release flies it (battle.Predict): [where it meets the level (3 words),
// its time of fall, 1 if its fuze is armed there, how far the recovering jet
// clears its fragments as it bursts (m), 1 if the recovery meets the level
// first (battle.Escape)]. True when the station holds that store and its fall
// meets the level; the output is written either way.
func bomb_predict(this js.Value, arguments []js.Value) any {
	var out [7]float64
	done := false
	if model != nil {
		if point, store, ok := model.Airframe.Resolve(arguments[0].String() + strconv.Itoa(arguments[1].Int())); ok {
			level := battle.Level(arguments[5].Float())
			if b, ok := battle.Predict(model, point, store, fuzing(arguments, 2), level); ok {
				clear, low := battle.Escape(model, b, level)
				out = [7]float64{b.Impact.X, b.Impact.Y, b.Impact.Z, b.Struck, flag(b.Armed()), clear, flag(low)}
				done = true
			}
		}
	}
	send(out[:], arguments[6])
	return done
}

// flag is a truth as a word.
func flag(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

// bomb_fall flies every bomb on by dt seconds and writes how each stands into
// the output, as many as it holds: [count, then bomb_record words a bomb]. A
// bomb done (burst, or a dud) is told once and gone: one the output has no
// room for is kept and told first by the next call with room. One that burst
// leaves its cloud for bomb_harm (a copy's safe fuze never bursts it). A
// falling bomb the output has no room for flies on untold. With dt 0 nothing
// flies, and the call tells what is owed and where the falling bombs are. It
// returns how many bombs the output had no room for, so the page can call
// again with dt 0 and a larger output. The count is written whatever happens,
// so a stale buffer is never read as this frame's.
func bomb_fall(this js.Value, arguments []js.Value) any {
	dt, view := arguments[0].Float(), arguments[1]
	room := max(0, (view.Length()/8-1)/bomb_record)
	report = append(report[:0], 0)
	waiting := owed
	owed = nil
	for at := 0; at+bomb_record <= len(waiting); at += bomb_record {
		owed = bomb_tell(waiting[at:at+bomb_record], room, owed)
	}
	untold := 0
	if model != nil && dt >= 0 {
		kept := falling[:0]
		for k := range falling {
			b := &falling[k]
			fate := battle.Fall(b, dt, model.Environment, &model.World)
			record := [bomb_record]float64{float64(b.Number), b.Position.X, b.Position.Y, b.Position.Z, b.Velocity.X, b.Velocity.Y, b.Velocity.Z, float64(fate), flag(b.Aloft), 0, 0, b.Open()}
			if fate == battle.Burst && b.Fuze.Live {
				// single player's own bomb, on the ground: its crater in the
				// world the jet rolls on (a match's copy is safe, the server's)
				radius, depth := battle.Excavated(b)
				if _, dug := model.World.Dig(b.Impact, b.Released+b.Struck, model.Environment.Placement(), radius, depth); dug {
					record[9], record[10] = radius, depth
				}
			}
			switch {
			case fate != battle.Falling:
				owed = bomb_tell(record[:], room, owed)
			case int(report[0]) < room:
				kept = append(kept, *b)
				bomb_tell(record[:], room, nil)
			default:
				kept = append(kept, *b)
				untold++
			}
			if fate == battle.Burst {
				clouds = append(clouds, battle.Explode(b, model.Environment))
			}
		}
		falling = kept
	}
	send(report, view)
	return len(owed)/bomb_record + untold
}

// bomb_tell writes a bomb's record into bomb_fall's report when it has room,
// and otherwise adds it to owed, which it returns.
func bomb_tell(record []float64, room int, owed []float64) []float64 {
	if int(report[0]) >= room {
		return append(owed, record...)
	}
	report = append(report, record...)
	report[0]++
	return owed
}

// harmed is bomb_harm's output length: two blocks of four words, the impact
// count and its points, and the bursts still spreading at clouded. It is
// written in full on every path, so a stale buffer is never read as this
// frame's.
const (
	clouded = 9 + 3*battle.ImpactPoints
	harmed  = clouded + 1
)

// bomb_harm judges single player's bombs against the pilot's jet and the
// bandit as the world server judges a match's: every falling bomb's next step
// (battle.Smash), the jet that let it go only once the bomb is battle.Away
// from it, and every burst's cloud (battle.Reach), which then ages. Input: [0
// dt, 1 invulnerable (bombs and bursts pass the ownship by), 2 bandit present,
// 3-5 its position, 6-9 its attitude, 10-12 its velocity]. Output: [0 the
// ownship killed, 1 strikes on it, 2 its event mask, 3 the identity that last
// harmed it this step (0 the pilot, 1 the bandit, -1 none), 4-7 the same for
// the bandit, 8 the impact count, then x|y|z per impact in the bandit's body
// frame, then at clouded the bursts still spreading]. The ownship's damage
// flows through the model and progress() as the gun's does. A match's client
// never calls it: its copies' fuzes are safe, and the server judges.
func bomb_harm(this js.Value, arguments []js.Value) any {
	receive(arguments[0], arsenal[:13])
	out := make([]float64, harmed)
	out[3], out[7] = -1, -1
	dt := arsenal[0]
	if model == nil || dt <= 0 {
		out[clouded] = float64(len(clouds))
		send(out, arguments[1])
		return 0
	}
	invulnerable := arsenal[1] > 0.5
	present := arsenal[2] > 0.5 && fleet[0].used
	position := flight.Vec3{X: arsenal[3], Y: arsenal[4], Z: arsenal[5]}
	attitude := flight.Quat{W: arsenal[6], X: arsenal[7], Y: arsenal[8], Z: arsenal[9]}
	velocity := flight.Vec3{X: arsenal[10], Y: arsenal[11], Z: arsenal[12]}
	seed := model.Environment.Seed
	var impacts []flight.Vec3
	// judged writes one jet's harm into its block (0 the ownship, 4 the
	// bandit) and credits it to the shooter.
	judged := func(block int, c *battle.Condition, shooter int, kill bool, raised []battle.Event) bool {
		if !kill && len(raised) == 0 {
			return false
		}
		if kill {
			out[block] = 1
		}
		for _, e := range raised {
			if e.Kind == "hit" {
				out[block+1] += float64(e.Count)
			}
		}
		out[block+2] = float64(int(out[block+2]) | int(events(raised)))
		out[block+3] = float64(shooter)
		c.Damager, c.Damaged = shooter, 0
		return true
	}
	key := func(shooter, target int) uint64 { return uint64(shooter)<<16 | uint64(target+1) }
	for k := range falling {
		b := &falling[k]
		if b.Met || !b.Fuze.Live {
			continue // a match's copy: the server judges it
		}
		if !invulnerable && !(b.Shooter == 0 && b.Age < battle.Away) {
			if hit, raised, _ := battle.Smash(b, model.State.Position, model.State.Attitude, model.State.Velocity, own(), dt, seed, key(b.Shooter, 0)); hit {
				judged(0, &condition, b.Shooter, false, raised)
				continue
			}
		}
		if present && !(b.Shooter == 1 && b.Age < battle.Away) {
			if hit, raised, impact := battle.Smash(b, position, attitude, velocity, &fleet[0].body, dt, seed, key(b.Shooter, 1)); hit {
				judged(4, &fleet[0].condition, b.Shooter, false, raised)
				impacts = append(impacts, impact)
			}
		}
	}
	kept := clouds[:0]
	for k := range clouds {
		c := &clouds[k]
		if !invulnerable {
			kill, raised, _ := battle.Reach(c, model.State.Position, model.State.Attitude, model.State.Velocity, own(), dt, seed, key(c.Shooter, 0))
			judged(0, &condition, c.Shooter, kill, raised)
		}
		if present {
			kill, raised, hits := battle.Reach(c, position, attitude, velocity, &fleet[0].body, dt, seed, key(c.Shooter, 1))
			if judged(4, &fleet[0].condition, c.Shooter, kill, raised) {
				impacts = append(impacts, hits...)
			}
		}
		if battle.Spread(c, dt) {
			kept = append(kept, *c)
		}
	}
	clouds = kept
	if len(impacts) > battle.ImpactPoints {
		impacts = impacts[:battle.ImpactPoints]
	}
	out[8] = float64(len(impacts))
	for n, p := range impacts {
		out[9+3*n], out[10+3*n], out[11+3*n] = p.X, p.Y, p.Z
	}
	out[clouded] = float64(len(clouds))
	send(out, arguments[1])
	return int(out[0] + out[4])
}
