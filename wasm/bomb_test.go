// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

//go:build js && wasm

package main

import (
	"syscall/js"
	"testing"

	"world/games/air/aircraft"
	"world/games/air/battle"
	"world/games/air/flight"
)

// armed mounts a model carrying a BLU-111 on station 2's pylon, level at 3,000
// m and 250 m/s, with no bombs falling.
func armed(t *testing.T) {
	t.Helper()
	airframe := aircraft.Get("fa18c")
	model = flight.New(airframe, flight.Environment{Frame: theatre, Seed: 7}, flight.World{Sea: 3})
	fitting, mask, refused := airframe.Loading("pylon2", "blu1112")
	if refused != "" {
		t.Fatalf("the loading refused %s", refused)
	}
	model.Fit(fitting)
	model.Stores(mask)
	model.State = flight.Level(model, flight.Vec3{Y: 3000}, flight.Vec3{X: 1}, 250, airframe.Mass.Fuel*0.7)
	bomb_reset()
}

// fall flies the bombs on by dt and reads bomb_fall's output.
func fall(t *testing.T, dt float64) []float64 {
	t.Helper()
	out := js.Global().Get("Uint8Array").New((1 + bombs_told*bomb_record) * 8)
	if told := bomb_fall(js.Undefined(), []js.Value{js.ValueOf(dt), out}); told == nil {
		t.Fatal("bomb_fall answered nothing")
	}
	return floats(out, 1+bombs_told*bomb_record)
}

// TestBombDrop (#36): single player releases its bomb from where the model
// carries it, as the server releases one, and its fuze bursts it where it
// meets the sea; a station not carrying the store releases nothing.
func TestBombDrop(t *testing.T) {
	armed(t)
	drop := func(station int) any {
		return bomb_drop(js.Undefined(), []js.Value{js.ValueOf("blu111"), js.ValueOf(station), js.ValueOf(4), js.ValueOf("off"), js.ValueOf("instant")})
	}
	if drop(3) != false || len(falling) != 0 {
		t.Fatalf("station 3, carrying nothing, released a bomb")
	}
	point, store, _ := model.Airframe.Resolve("blu1112")
	want, _ := battle.Release(model, point, store, 0, 4, battle.Fuzing("off", "instant"))
	if drop(2) != true || len(falling) != 1 || falling[0] != want {
		t.Fatalf("station 2 released %v, want %+v", falling, want)
	}
	for tick := 0; tick < 60*40; tick++ {
		out := fall(t, battle.Step)
		if out[0] != 1 || out[1] != 4 {
			t.Fatalf("told %v bombs, the first numbered %v", out[0], out[1])
		}
		if fate := battle.Fate(out[8]); fate != battle.Falling {
			if fate != battle.Burst || theatre.Altitude(flight.Vec3{X: out[2], Y: out[3], Z: out[4]}) > 0.05 {
				t.Errorf("fate %d at %v", fate, out[2:5])
			}
			if out := fall(t, battle.Step); out[0] != 0 || len(falling) != 0 {
				t.Errorf("a burst bomb told again: %v", out[:9])
			}
			return
		}
	}
	t.Fatal("the bomb never met the sea")
}

// TestBombCopy (#36): a match's client copies a bomb from the state the server
// says it left at, and the copy falls to where the server's bomb meets the
// sea; its fuze is safe, since the server's burst says where it went off.
func TestBombCopy(t *testing.T) {
	armed(t)
	point, store, _ := model.Airframe.Resolve("blu1112")
	real, _ := battle.Release(model, point, store, 5, 11, battle.Fuzing("off", "instant"))
	words := words([]float64{11, real.Position.X, real.Position.Y, real.Position.Z, real.Velocity.X, real.Velocity.Y, real.Velocity.Z, real.Released, 5})
	if bomb_copy(js.Undefined(), []js.Value{words, js.ValueOf("9m")}) != false || len(falling) != 0 {
		t.Fatal("a heater copied as a bomb")
	}
	if bomb_copy(js.Undefined(), []js.Value{words, js.ValueOf("blu111")}) != true || len(falling) != 1 {
		t.Fatal("the BLU-111 was not copied")
	}
	if copy := falling[0]; copy.Number != 11 || copy.Shooter != 5 || copy.Fuze.Live || copy.Position != real.Position || copy.Velocity != real.Velocity {
		t.Errorf("copied as %+v", copy)
	}
	for battle.Fall(&real, battle.Step, model.Environment, &model.World) == battle.Falling {
	}
	for tick := 0; tick < 60*40; tick++ {
		out := fall(t, battle.Step)
		if fate := battle.Fate(out[8]); fate != battle.Falling {
			if fate != battle.Dud || (flight.Vec3{X: out[2], Y: out[3], Z: out[4]}) != real.Impact {
				t.Errorf("the copy ended %d at %v; the server's bomb met the sea at %v", fate, out[2:5], real.Impact)
			}
			return
		}
	}
	t.Fatal("the copy never met the sea")
}

// TestBombReframe (#36): a bomb falling is carried into the frame the client
// moves to, as the jet is.
func TestBombReframe(t *testing.T) {
	armed(t)
	bomb_drop(js.Undefined(), []js.Value{js.ValueOf("blu111"), js.ValueOf(2), js.ValueOf(1), js.ValueOf("nose"), js.ValueOf("off")})
	before, was := falling[0], theatre
	defer func() { theatre = was }()
	place := was.Place(before.Position)
	reframe(js.Undefined(), []js.Value{js.ValueOf(place.Latitude + 0.5), js.ValueOf(place.Longitude - 0.5)})
	want := before
	want.Carry(flight.Between(was, theatre))
	if len(falling) != 1 || falling[0] != want {
		t.Errorf("carried as %+v, want %+v", falling, want)
	}
}

// TestBombReset (#36): a new mission, or a mission's reset, clears the bombs
// still falling.
func TestBombReset(t *testing.T) {
	armed(t)
	bomb_drop(js.Undefined(), []js.Value{js.ValueOf("blu111"), js.ValueOf(2), js.ValueOf(1), js.ValueOf("nose"), js.ValueOf("off")})
	if len(falling) != 1 {
		t.Fatal("nothing released")
	}
	battles() // the battle scratch progress reads
	progress(js.Undefined(), []js.Value{words([]float64{0, 0, 1, 0}), js.Global().Get("Uint8Array").New(progress_words * 8)})
	if len(falling) != 0 {
		t.Errorf("a mission's reset left %d bombs falling", len(falling))
	}
}

// TestBombPredict: the prediction is battle.Predict's and battle.Escape's for
// the ownship's station onto the level given, and a station holding nothing
// predicts nothing, its output cleared.
func TestBombPredict(t *testing.T) {
	armed(t)
	words := js.Global().Get("Uint8Array").New(7 * 8)
	predict := func(station int) (any, [7]float64) {
		done := bomb_predict(js.Undefined(), []js.Value{js.ValueOf("blu111"), js.ValueOf(station), js.ValueOf("nose"), js.ValueOf("instant"), js.ValueOf(40), words})
		var out [7]float64
		receive(words, out[:])
		return done, out
	}
	point, store, _ := model.Airframe.Resolve("blu1112")
	want, _ := battle.Predict(model, point, store, battle.Fuzing("nose", "instant"), battle.Level(40))
	clear, low := battle.Escape(model, want, battle.Level(40))
	done, out := predict(2)
	if done != true || out != [7]float64{want.Impact.X, want.Impact.Y, want.Impact.Z, want.Struck, 1, clear, flag(low)} {
		t.Errorf("station 2 predicted %v (%v), want %v after %v, clear by %v", out, done, want.Impact, want.Struck, clear)
	}
	if done, out := predict(3); done != false || out != [7]float64{} {
		t.Errorf("station 3, carrying nothing, predicted %v (%v)", out, done)
	}
}
