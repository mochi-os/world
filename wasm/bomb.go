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
	copied  [9]float64 // bomb_copy's words
)

// bombs_told is how many bombs one bomb_fall reports, and bomb_record the words
// each takes there: its number, position, velocity and fate (0 falling, 1
// burst, 2 dud). Sixteen jets carry four each at most.
const (
	bombs_told  = 64
	bomb_record = 8
)

func bomb_exports() map[string]any {
	return map[string]any{
		"bomb_drop":    guard(bomb_drop),
		"bomb_copy":    guard(bomb_copy),
		"bomb_fall":    guard(bomb_fall),
		"bomb_predict": guard(bomb_predict),
	}
}

func bomb_reset() {
	falling = falling[:0]
}

// bomb_drop releases the ownship's bomb from a station (store, station,
// number, mechanical fuzing, electronic fuzing; apps/air delivery.ts names the
// fuzings): true when the model's point there held that store and it left.
func bomb_drop(this js.Value, arguments []js.Value) any {
	if model == nil {
		return false
	}
	point, store, ok := model.Airframe.Resolve(arguments[0].String() + strconv.Itoa(arguments[1].Int()))
	if !ok {
		return false
	}
	b, ok := battle.Release(model, point, store, 0, uint64(arguments[2].Float()), battle.Fuzing(arguments[3].String(), arguments[4].String()))
	if ok {
		falling = append(falling, b)
	}
	return ok
}

// bomb_copy copies a bomb another host released, in the client's frame
// (words: 0 number, 1-3 position, 4-6 velocity, 7 the match's clock when it
// left, 8 the shooter's slot; then the store's kind): true when the
// catalogue knows the kind.
func bomb_copy(this js.Value, arguments []js.Value) any {
	if model == nil {
		return false
	}
	receive(arguments[0], copied[:])
	b, ok := battle.Released(model.Airframe, model.Environment.Theatre(), arguments[1].String(),
		flight.Vec3{X: copied[1], Y: copied[2], Z: copied[3]}, flight.Vec3{X: copied[4], Y: copied[5], Z: copied[6]},
		copied[7], int(copied[8]), uint64(copied[0]), battle.Fuze{})
	if ok {
		falling = append(falling, b)
	}
	return ok
}

// bomb_predict is the fall a bomb released now from the ownship's station
// would fly onto the level the aiming takes the ground for (store, station,
// mechanical fuzing, electronic fuzing, the level's altitude, output), as the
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
			level := battle.Level(arguments[4].Float())
			if b, ok := battle.Predict(model, point, store, battle.Fuzing(arguments[2].String(), arguments[3].String()), level); ok {
				clear, low := battle.Escape(model, b, level)
				out = [7]float64{b.Impact.X, b.Impact.Y, b.Impact.Z, b.Struck, flag(b.Armed()), clear, flag(low)}
				done = true
			}
		}
	}
	send(out[:], arguments[5])
	return done
}

// flag is a truth as a word.
func flag(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

// bomb_fall flies every bomb on by dt seconds and writes how each stands:
// [count, then bomb_record words a bomb]. A bomb done (burst, or a dud) is
// told once and gone. The output is written whatever happens, so a stale
// buffer is never read as this frame's.
func bomb_fall(this js.Value, arguments []js.Value) any {
	var out [1 + bombs_told*bomb_record]float64
	dt := arguments[0].Float()
	if model != nil && dt > 0 {
		kept := falling[:0]
		for k := range falling {
			b := &falling[k]
			fate := battle.Fall(b, dt, model.Environment, &model.World)
			if n := int(out[0]); n < bombs_told {
				at := 1 + n*bomb_record
				out[at], out[at+1], out[at+2], out[at+3] = float64(b.Number), b.Position.X, b.Position.Y, b.Position.Z
				out[at+4], out[at+5], out[at+6], out[at+7] = b.Velocity.X, b.Velocity.Y, b.Velocity.Z, float64(fate)
				out[0]++
			}
			if fate == battle.Falling {
				kept = append(kept, *b)
			}
		}
		falling = kept
	}
	send(out[:], arguments[1])
	return int(out[0])
}
