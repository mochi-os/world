// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

//go:build js && wasm

package main

import (
	"math"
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

// told is the bombs the page's bomb_fall output holds (apps/air flight.ts).
const told = 64

// fall flies the bombs on by dt and reads bomb_fall's output.
func fall(t *testing.T, dt float64) []float64 {
	t.Helper()
	out, _ := tell(t, dt, told)
	return out
}

// tell flies the bombs on by dt into an output of room records, and reads it
// and the bombs bomb_fall had no room for.
func tell(t *testing.T, dt float64, room int) ([]float64, int) {
	t.Helper()
	out := js.Global().Get("Uint8Array").New((1 + room*bomb_record) * 8)
	left, ok := bomb_fall(js.Undefined(), []js.Value{js.ValueOf(dt), out}).(int)
	if !ok {
		t.Fatal("bomb_fall answered no count")
	}
	return floats(out, 1+room*bomb_record), left
}

// TestBombFallTellsEveryBomb (#561): bomb_fall told 64 bombs a call, a claim
// about how many a match could have in the air, and dropped a finished bomb it
// had no room for, so a client never heard of that one's end. A finished bomb
// is told once, by the next call with room; a falling one by any call with
// room; and each call says how many it had no room for, so the page can ask
// again with a larger output.
func TestBombFallTellsEveryBomb(t *testing.T) {
	armed(t)
	point, store, _ := model.Airframe.Resolve("blu1112")
	real, _ := battle.Release(model, point, store, 5, 1, battle.Fuzing("off", "instant"))
	const many = told + 6
	for n := range many {
		b := real
		b.Number = uint64(n + 1)
		falling = append(falling, b)
	}
	if out, left := tell(t, battle.Step, told); out[0] != told || left != many-told || len(falling) != many {
		t.Fatalf("%d falling into room for %d: told %v, %d left untold, %d still falling", many, told, out[0], left, len(falling))
	}
	if out, left := tell(t, 0, many); out[0] != many || left != 0 || out[1+(many-1)*bomb_record] != many {
		t.Errorf("asked again with room for all, nothing flown: told %v, %d left untold", out[0], left)
	}
	for k := range falling {
		falling[k].Met, falling[k].Fuze = true, battle.Fuze{} // each meets the sea unarmed on the next step: a dud
	}
	ended := map[float64]bool{}
	end := func(out []float64) {
		for k := 0; k < int(out[0]); k++ {
			at := 1 + k*bomb_record
			if battle.Fate(out[at+7]) != battle.Dud || ended[out[at]] {
				t.Errorf("bomb %v told fate %v, told before %v", out[at], out[at+7], ended[out[at]])
			}
			ended[out[at]] = true
		}
	}
	out, left := tell(t, battle.Step, told)
	end(out)
	if out[0] != told || left != many-told || len(falling) != 0 {
		t.Errorf("%d ending at once into room for %d: told %v, owed %d, %d still falling", many, told, out[0], left, len(falling))
	}
	out, left = tell(t, battle.Step, told)
	end(out)
	if out[0] != many-told || left != 0 {
		t.Errorf("the next call told %v of the %d owed, %d left", out[0], many-told, left)
	}
	if out, left := tell(t, battle.Step, told); out[0] != 0 || left != 0 {
		t.Errorf("a call after every end was told: told %v, %d left", out[0], left)
	}
	if len(ended) != many {
		t.Errorf("%d of %d bombs had their end told", len(ended), many)
	}
}

// TestBombDrop: single player releases its bomb from where the model
// carries it, as the server releases one, and its fuze bursts it where it
// meets the sea; a station not carrying the store releases nothing.
func TestBombDrop(t *testing.T) {
	armed(t)
	drop := func(station int) any {
		return bomb_drop(js.Undefined(), []js.Value{js.ValueOf("blu111"), js.ValueOf(station), js.ValueOf(4), js.ValueOf("off"), js.ValueOf("instant"), js.ValueOf("free")})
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
			if fate != battle.Burst || theatre.Altitude(flight.Vec3{X: out[2], Y: out[3], Z: out[4]}) > 0.05 || out[9] != 0 {
				t.Errorf("fate %d at %v, aloft %v", fate, out[2:5], out[9])
			}
			if len(clouds) != 1 || clouds[0].Point != (flight.Vec3{X: out[2], Y: out[3], Z: out[4]}) || clouds[0].Shooter != 0 || clouds[0].Number != 4 {
				t.Errorf("the burst left clouds %+v", clouds) // for bomb_harm
			}
			if out := fall(t, battle.Step); out[0] != 0 || len(falling) != 0 {
				t.Errorf("a burst bomb told again: %v", out[:9])
			}
			return
		}
	}
	t.Fatal("the bomb never met the sea")
}

// TestBombCopy: a match's client copies a bomb from the state the server
// says it left at, and the copy falls to where the server's bomb meets the
// sea; its fuze is safe, since the server's burst says where it went off.
func TestBombCopy(t *testing.T) {
	armed(t)
	point, store, _ := model.Airframe.Resolve("blu1112")
	real, _ := battle.Release(model, point, store, 5, 11, battle.Fuzing("off", "instant"))
	words := words([]float64{11, real.Position.X, real.Position.Y, real.Position.Z, real.Velocity.X, real.Velocity.Y, real.Velocity.Z, real.Released, 5, 0})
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

// TestBombCopyRetarded: a copy the server says was released retarded opens
// its tail as the server's bomb does, and each record says how far; one
// released free keeps it shut.
func TestBombCopyRetarded(t *testing.T) {
	shut := battle.Bombs["blu111"]
	tail := shut
	tail.Retarded, tail.Opening = [][2]float64{{0.5, 1.1}}, 0.4
	battle.Bombs["blu111"] = tail
	defer func() { battle.Bombs["blu111"] = shut }()
	for _, retarded := range []float64{0, 1} {
		armed(t)
		point, store, _ := model.Airframe.Resolve("blu1112")
		real, _ := battle.Release(model, point, store, 5, 11, battle.Fuzing("off", "off"))
		words := words([]float64{11, real.Position.X, real.Position.Y, real.Position.Z, real.Velocity.X, real.Velocity.Y, real.Velocity.Z, real.Released, 5, retarded})
		if bomb_copy(js.Undefined(), []js.Value{words, js.ValueOf("blu111")}) != true {
			t.Fatal("the BLU-111 was not copied")
		}
		var out []float64
		for tick := 0; tick < 12; tick++ {
			out = fall(t, battle.Step)
		}
		if open := out[1+11]; math.Abs(open-0.5*retarded) > 1e-9 || falling[0].Retarded() != (retarded == 1) {
			t.Errorf("copied with word 9 %v, its tail stands %.3f open 0.2 s on, want %.1f", retarded, open, 0.5*retarded)
		}
	}
}

// TestBombCopyBounded: the client flies no more copies than a bomb_fall tells,
// so a world server's flood of bomb events is refused past bomb_copies.
func TestBombCopyBounded(t *testing.T) {
	armed(t)
	point, store, _ := model.Airframe.Resolve("blu1112")
	real, _ := battle.Release(model, point, store, 5, 11, battle.Fuzing("off", "instant"))
	for number := range bomb_copies + 10 {
		words := words([]float64{float64(number), real.Position.X, real.Position.Y, real.Position.Z, real.Velocity.X, real.Velocity.Y, real.Velocity.Z, real.Released, 5, 0})
		copied := bomb_copy(js.Undefined(), []js.Value{words, js.ValueOf("blu111")}) == true
		if copied != (number < bomb_copies) {
			t.Fatalf("copy %d of a flood copied %v", number, copied)
		}
	}
	if len(falling) != bomb_copies {
		t.Errorf("THE POINT: %d copies falling, want %d", len(falling), bomb_copies)
	}
}

// TestBombReframe: a bomb falling is carried into the frame the client
// moves to, as the jet is.
func TestBombReframe(t *testing.T) {
	armed(t)
	bomb_drop(js.Undefined(), []js.Value{js.ValueOf("blu111"), js.ValueOf(2), js.ValueOf(1), js.ValueOf("nose"), js.ValueOf("off"), js.ValueOf("free")})
	clouds = append(clouds, battle.Cloud{Point: falling[0].Position, Axis: flight.Vec3{X: 1}, Up: flight.Vec3{Y: 1}, Store: "blu111"})
	before, burst, was := falling[0], clouds[0], theatre
	defer func() { theatre = was }()
	place := was.Place(before.Position)
	reframe(js.Undefined(), []js.Value{js.ValueOf(place.Latitude + 0.5), js.ValueOf(place.Longitude - 0.5)})
	want, spreading := before, burst
	want.Carry(flight.Between(was, theatre))
	spreading.Carry(flight.Between(was, theatre))
	if len(falling) != 1 || falling[0] != want {
		t.Errorf("carried as %+v, want %+v", falling, want)
	}
	if len(clouds) != 1 || clouds[0] != spreading {
		t.Errorf("the burst carried as %+v, want %+v", clouds, spreading)
	}
}

// TestBombReset: a new mission, or a mission's reset, clears the bombs
// still falling and the bursts still spreading.
func TestBombReset(t *testing.T) {
	armed(t)
	bomb_drop(js.Undefined(), []js.Value{js.ValueOf("blu111"), js.ValueOf(2), js.ValueOf(1), js.ValueOf("nose"), js.ValueOf("off"), js.ValueOf("free")})
	clouds = append(clouds, battle.Cloud{Store: "blu111"})
	if len(falling) != 1 {
		t.Fatal("nothing released")
	}
	battles() // the battle scratch progress reads
	progress(js.Undefined(), []js.Value{words([]float64{0, 0, 1, 0}), js.Global().Get("Uint8Array").New(progress_words * 8)})
	if len(falling) != 0 || len(clouds) != 0 {
		t.Errorf("a mission's reset left %d bombs falling and %d bursts", len(falling), len(clouds))
	}
}

// TestProgressBanditDamage: the progress words tell how long since the bandit
// last damaged the ownship, so the pilot's fall into the sea inside the minute
// is the bandit's kill; damage of his own since, or none, reads -1.
func TestProgressBanditDamage(t *testing.T) {
	armed(t)
	battles()
	read := func() []float64 {
		out := js.Global().Get("Uint8Array").New(progress_words * 8)
		progress(js.Undefined(), []js.Value{words([]float64{0, 0, 0, 0}), out})
		return floats(out, progress_words)
	}
	condition = battle.Condition{Damager: 1, Damaged: 5}
	if out := read(); out[65] < 5 || out[65] > 6 || out[61] != -1 {
		t.Errorf("THE POINT: the bandit's damage 5 s ago reads %v, the ownship's own %v", out[65], out[61])
	}
	condition = battle.Condition{Damager: 0, Damaged: 5}
	if out := read(); out[65] != -1 || out[61] < 5 {
		t.Errorf("the ownship's own damage reads as the bandit's: %v, own %v", out[65], out[61])
	}
	condition = battle.Condition{Damager: -1}
	if out := read(); out[65] != -1 {
		t.Errorf("an undamaged ownship reads the bandit's damage %v", out[65])
	}
}

// TestBombPredict: the prediction is battle.Predict's and battle.Escape's for
// the ownship's station onto the level given, and a station holding nothing
// predicts nothing, its output cleared.
func TestBombPredict(t *testing.T) {
	armed(t)
	words := js.Global().Get("Uint8Array").New(7 * 8)
	predict := func(station int, drag string) (any, [7]float64) {
		done := bomb_predict(js.Undefined(), []js.Value{js.ValueOf("blu111"), js.ValueOf(station), js.ValueOf("nose"), js.ValueOf("instant"), js.ValueOf(drag), js.ValueOf(40), words})
		var out [7]float64
		receive(words, out[:])
		return done, out
	}
	point, store, _ := model.Airframe.Resolve("blu1112")
	want, _ := battle.Predict(model, point, store, battle.Fuzing("nose", "instant"), battle.Level(40))
	clear, low := battle.Escape(model, want, battle.Level(40))
	done, out := predict(2, "free")
	if done != true || out != [7]float64{want.Impact.X, want.Impact.Y, want.Impact.Z, want.Struck, 1, clear, flag(low)} {
		t.Errorf("station 2 predicted %v (%v), want %v after %v, clear by %v", out, done, want.Impact, want.Struck, clear)
	}
	if done, out := predict(3, "free"); done != false || out != [7]float64{} {
		t.Errorf("station 3, carrying nothing, predicted %v (%v)", out, done)
	}
	// A retarded release predicts the fall its opening tail flies.
	shut := battle.Bombs["blu111"]
	tail := shut
	tail.Retarded, tail.Opening = [][2]float64{{0.5, 1.1}}, 0.4
	battle.Bombs["blu111"] = tail
	defer func() { battle.Bombs["blu111"] = shut }()
	fuze := battle.Fuzing("nose", "instant")
	fuze.Retard = true
	slowed, _ := battle.Predict(model, point, store, fuze, battle.Level(40))
	if done, out := predict(2, "retarded"); done != true || out[3] != slowed.Struck || out[3] <= want.Struck {
		t.Errorf("a retarded release predicted a fall of %v s (%v), want its tail's %v s, longer than the free %v s", out[3], done, slowed.Struck, want.Struck)
	}
}

// harm runs bomb_harm for a step of dt, the bandit present at a pose or absent
// (nil), and reads its output.
func harm(t *testing.T, dt float64, invulnerable bool, bandit *flight.State) []float64 {
	t.Helper()
	in := make([]float64, 13)
	in[0] = dt
	if invulnerable {
		in[1] = 1
	}
	if bandit != nil {
		in[2] = 1
		p, q, v := bandit.Position, bandit.Attitude, bandit.Velocity
		copy(in[3:], []float64{p.X, p.Y, p.Z, q.W, q.X, q.Y, q.Z, v.X, v.Y, v.Z})
	}
	out := js.Global().Get("Uint8Array").New(harmed * 8)
	bomb_harm(js.Undefined(), []js.Value{words(in), out})
	return floats(out, harmed)
}

// posed rigs hulk 0 as a Hornet and poses it level at a point, still.
func posed(t *testing.T, at flight.Vec3) *flight.State {
	t.Helper()
	if rig(js.Undefined(), []js.Value{js.ValueOf(0), js.ValueOf("fa18c")}) != true {
		t.Fatal("the hulk would not rig")
	}
	return &flight.State{Position: at, Attitude: model.State.Attitude}
}

// TestBombHarm: single player judges its bursts against the pilot's jet
// and the bandit as the server judges a match's: the blast kills the jet inside
// it, credited to the bomb's shooter, and spares one far off or under the
// invulnerability cheat; the cloud spreads until it is spent.
func TestBombHarm(t *testing.T) {
	up := theatre.Up(flight.Vec3{})
	for _, c := range []struct {
		name         string
		near         bool // the burst under the ownship rather than the bandit
		invulnerable bool
		want         [2]float64 // the ownship's and the bandit's kill words
	}{
		{"under the ownship", true, false, [2]float64{1, 0}},
		{"under the ownship, invulnerable", true, true, [2]float64{0, 0}},
		{"under the bandit", false, false, [2]float64{0, 1}},
	} {
		armed(t)
		up = theatre.Up(model.State.Position)
		target := posed(t, model.State.Position.Add(up.Scale(-2000)))
		condition, fleet[0].condition = battle.Condition{Damager: -1}, battle.Condition{Damager: -1}
		point := target.Position
		if c.near {
			point = model.State.Position
		}
		clouds = append(clouds, battle.Cloud{Point: point.Add(up.Scale(-10)), Axis: up.Scale(-1), Up: up, Density: 1, Store: "blu111"})
		out := harm(t, 1.0/60, c.invulnerable, target)
		if out[0] != c.want[0] || out[4] != c.want[1] {
			t.Errorf("%s: killed the ownship %v, the bandit %v", c.name, out[0], out[4])
		}
		if c.want[0] == 1 && (out[3] != 0 || condition.Damager != 0) || c.want[1] == 1 && (out[7] != 0 || fleet[0].condition.Damager != 0 || out[8] < 1) {
			t.Errorf("%s: harmed by %v and %v, damagers %d and %d, %v impacts", c.name, out[3], out[7], condition.Damager, fleet[0].condition.Damager, out[8])
		}
		if c.want[0] == 0 && (out[3] != -1 || condition.Damager != -1) || c.want[1] == 0 && (out[7] != -1 || fleet[0].condition.Damager != -1) {
			t.Errorf("%s: a jet left alone reads harmed by %v and %v", c.name, out[3], out[7])
		}
		if out[clouded] != 1 {
			t.Errorf("%s: %v bursts spreading after one step", c.name, out[clouded])
		}
		for step := 0; step < 60*12 && out[clouded] > 0; step++ {
			out = harm(t, 1.0/60, c.invulnerable, target)
		}
		if out[clouded] != 0 || len(clouds) != 0 {
			t.Errorf("%s: the burst never spent itself", c.name)
		}
	}
}

// TestBombHarmSmash: a falling bomb that flies into the bandit smashes it and
// meets it in the air, while a match's copy, whose fuze is safe, passes through
// for the server to judge. A bomb strikes the pilot's own jet only once it is
// battle.Away from it.
func TestBombHarmSmash(t *testing.T) {
	for _, copied := range []bool{false, true} {
		armed(t)
		point, store, _ := model.Airframe.Resolve("blu1112")
		b, _ := battle.Release(model, point, store, 0, 1, battle.Fuzing("nose", "instant"))
		b.Age = battle.Arming + 1
		if copied {
			b.Fuze = battle.Fuze{}
		}
		falling = append(falling, b)
		target := posed(t, b.Position.Add(b.Velocity.Scale(-0.5/60))) // half a step back along the path the bomb has just flown
		model.State.Position = model.State.Position.Add(theatre.Up(model.State.Position).Scale(1000))
		out := harm(t, 1.0/60, false, target)
		if struck := out[5] == 1 && out[7] == 0 && out[8] == 1 && falling[0].Met && falling[0].Aloft; struck == copied {
			t.Errorf("copied %v: the bomb flying into the bandit struck %v, harm %v, met %v", copied, struck, out[4:9], falling[0].Met)
		}
		if !copied {
			if out := fall(t, battle.Step); out[0] != 1 || battle.Fate(out[8]) != battle.Burst || out[9] != 1 {
				t.Errorf("the bomb that struck the bandit was told %v, not as a burst in the air", out[:10])
			}
		}
	}
	for _, away := range []bool{false, true} {
		armed(t)
		point, store, _ := model.Airframe.Resolve("blu1112")
		b, _ := battle.Release(model, point, store, 0, 1, battle.Fuzing("nose", "instant"))
		if away {
			b.Age = battle.Away
		}
		falling = append(falling, b)
		model.State.Position, model.State.Velocity = b.Position.Subtract(b.Velocity.Scale(0.5/60)), flight.Vec3{} // the jet held still across the step the bomb has just flown, which ran through its fuselage
		if out := harm(t, 1.0/60, false, nil); (out[1] > 0) != away {
			t.Errorf("away %v: the pilot's own bomb struck his jet %v times", away, out[1])
		}
	}
}
