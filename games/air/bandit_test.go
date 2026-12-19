// Mochi world: Client bandit tests
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package air

import (
	"math"
	"testing"
	"world/games/air/aircraft"

	"world/games/air/flight"
	"world/games/air/round"
)

func TestBanditSpawnTrimmed(t *testing.T) {
	b := NewBandit("expert", 1, "", false, false, "", 0, false)
	b.Spawn(flight.Vec3{Y: 2000}, flight.Vec3{X: 200})
	s := &b.craft.model.State
	v := s.Attitude.Unrotate(s.Velocity)
	if alpha := math.Atan2(-v.Y, v.X); alpha < 0.01 {
		t.Fatalf("bandit spawned at %.2f° alpha — off trim", alpha*180/math.Pi)
	}
	if s.Gear.Catapult != -1 || s.Gear.Stroke != -1 || s.Gear.Wire != -1 || s.Gear.Contact != -1 {
		t.Fatalf("live-looking gear sentinels at spawn: %+v", s.Gear)
	}
	if s.Engine[0].Spool < 0.85 {
		t.Fatalf("merge-entry power lost: spool %.2f", s.Engine[0].Spool)
	}
}

// TestBanditFliesThePlayersAir: given the player's environment, the bandit
// flies the same wind, and the joust's two jets, spawned at the same speed
// nose to nose, read the same airspeed. The bandit flew in still air while the
// player's core had the trade wind, so each joust began with the pilot about
// 53 kt faster or slower by the coin flip that picked his end.
func TestBanditFliesThePlayersAir(t *testing.T) {
	air := flight.Environment{Frame: scene, Chart: scene, Seed: 1, Wind: flight.Vec3{X: -12.1, Z: 4.4}}
	for _, east := range []float64{1, -1} {
		b := NewBandit("expert", 7, "", false, true, "fox2", 0, true)
		b.Air(air)
		b.Spawn(flight.Vec3{X: -2778 * east, Y: 4572}, flight.Vec3{X: 220 * east})
		player := flight.New(aircraft.Get("fa18c"), air, flight.World{Sea: sea})
		player.State = flight.Level(player, flight.Vec3{X: 2778 * east, Y: 4572}, flight.Vec3{X: -east}, 220, fuel)
		player.Step(flight.Inputs{Throttle: player.State.Engine[0].Spool})
		b.craft.model.Step(flight.Inputs{Throttle: b.craft.model.State.Engine[0].Spool})
		if b.craft.model.Environment.Wind != air.Wind {
			t.Fatalf("the bandit's jet flies wind %+v, not the player's %+v", b.craft.model.Environment.Wind, air.Wind)
		}
		mine, his := b.craft.model.Cas()*1.944, player.Cas()*1.944
		if math.Abs(mine-his) > 2 {
			t.Errorf("bandit heading %+.0f: %.0f kt against the player's %.0f kt at the joust's start", east, mine, his)
		}
	}
}

// TestBanditSearch: the player's radar radiating with no lock on the bandit
// reaches its reflection as a search, which the expert and the superhuman take
// for a track-while-scan shot on its way (#338); his STT on it stays a lock,
// and a silent radar stays silent.
func TestBanditSearch(t *testing.T) {
	b := NewBandit("expert", 3, "", false, true, "open", 0, false)
	b.Spawn(flight.Vec3{X: 25000, Y: 6096}, flight.Vec3{X: -272})
	words := make([]float64, flight.Size)
	player := flight.New(aircraft.Get("fa18c"), flight.Environment{Frame: scene, Chart: scene, Seed: 3}, flight.World{Sea: sea})
	player.State = flight.Level(player, flight.Vec3{Y: 6096}, flight.Vec3{X: 1}, 272, fuel)
	player.State.Encode(words)
	reflection := b.arena.aircraft[0]
	for _, c := range []struct {
		locked, searching bool
		emitter, lock     int
	}{
		{false, true, 1, -1},
		{true, true, 2, 1},
		{false, false, 0, -1},
		{true, false, 2, 1},
	} {
		b.Mirror(words, false, true, c.locked)
		b.Search(c.searching)
		if reflection.emitter != c.emitter || reflection.lock != c.lock {
			t.Errorf("locked %v, searching %v: the bandit sees the player's radar in mode %d on %d, want %d on %d", c.locked, c.searching, reflection.emitter, reflection.lock, c.emitter, c.lock)
		}
	}
}

// TestBanditShootsTheJammer: a player jamming from the start denies the
// single-player bandit its lock, and it shoots from its search track (#266),
// reporting what its round was handed for the client to launch it with: close
// to where he is, and no lock lit.
func TestBanditShootsTheJammer(t *testing.T) {
	b := NewBandit("expert", 3, "", false, true, "open", 0, false)
	b.Spawn(flight.Vec3{X: 25000, Y: 6096}, flight.Vec3{X: -272})
	environment := flight.Environment{Frame: scene, Chart: scene, Seed: 3}
	player := flight.New(aircraft.Get("fa18c"), environment, flight.World{Sea: sea})
	player.State = flight.Level(player, flight.Vec3{X: 0, Y: 6096}, flight.Vec3{X: 1}, 272, fuel)
	words := make([]float64, flight.Size)
	if _, ok := b.Aim(); ok {
		t.Fatal("an aim before any launch")
	}
	for tick := 1; tick <= 60*120; tick++ {
		player.State.Position = player.State.Position.Add(player.State.Velocity.Scale(1.0 / 60))
		player.State.Encode(words)
		b.Mirror(words, false, true, false)
		b.Menace(nil)
		b.Radiate(true) // his jammer at XMIT and painted throughout, outside burnthrough until well inside the zone
		_, _, launch, _, _ := b.Step()
		span := b.craft.model.State.Position.Subtract(player.State.Position).Length()
		if b.Locked() && span > round.Burnthrough {
			t.Fatalf("t=%.1f s: the bandit locked a jammer %.0f m off, outside burnthrough", float64(tick)/60, span)
		}
		if !launch {
			if _, ok := b.Aim(); ok {
				t.Fatalf("t=%.1f s: an aim on a step that launched nothing", float64(tick)/60)
			}
			continue
		}
		if span <= round.Burnthrough {
			t.Fatalf("the bandit's first shot came %.0f m off, inside burnthrough where the jammer no longer denies its lock: none from its search track before", span)
		}
		aim, ok := b.Aim()
		if !ok {
			t.Fatal("the round left with nothing: its search track was the estimate to hand it")
		}
		if miss := aim.Position.Subtract(player.State.Position).Length(); miss > 2000 {
			t.Errorf("the round was handed a point %.0f m from the player: not the search track's", miss)
		}
		// A think that fires an AMRAAM and then a heater (douse fires a
		// burning one off after hunt) counts the launches on past the AMRAAM: its aim is still the
		// one reported.
		handed := round.Target{Position: player.State.Position.Add(flight.Vec3{Z: 300}), Velocity: player.State.Velocity}
		b.arena.release3(1, b.craft, 0, &handed)
		b.arena.launched++
		b.arena.flying = append(b.arena.flying, &missile{shooter: 1, target: 0, number: b.arena.launched, position: b.craft.model.State.Position, life: 10})
		b.arena.events = append(b.arena.events, map[string]any{"kind": "missile", "slot": 1})
		if _, _, launch, heater, _ := b.Step(); !launch || !heater {
			t.Fatalf("the step reported launch %v and heater %v: want both", launch, heater)
		}
		if aim, ok := b.Aim(); !ok || aim.Position.Subtract(handed.Position).Length() > 1 {
			t.Errorf("the AMRAAM fired with a heater after it reported aim %v %+v, want the %+v it was handed", ok, aim.Position, handed.Position)
		}
		return
	}
	t.Fatal("the bandit never shot a player jamming from the start: two minutes, closing from 25 km, and no answer to his jamming")
}

// TestBanditHuntsItsBoresight (#558): an AMRAAM the bandit fires as a VISUAL
// shot after nothing - douse firing a round burning on its rail off with the
// player outside the circle about its nose - hunts that circle on the server
// (#307), but the round that flies is the client's, which was told only that
// it left with no estimate and searched its whole gimbal. The step reports it
// hunting, and a VISUAL shot that took the player in the circle does not.
func TestBanditHuntsItsBoresight(t *testing.T) {
	environment := flight.Environment{Frame: scene, Chart: scene, Seed: 3}
	for _, c := range []struct {
		name    string
		at      flight.Vec3
		hunting bool
	}{
		{"the player behind it", flight.Vec3{X: 30000, Y: 6096}, true},
		{"the player on its nose", flight.Vec3{X: 15000, Y: 6096}, false},
	} {
		b := NewBandit("expert", 3, "", false, true, "open", 0, false)
		b.Spawn(flight.Vec3{X: 25000, Y: 6096}, flight.Vec3{X: -272})
		player := flight.New(aircraft.Get("fa18c"), environment, flight.World{Sea: sea})
		player.State = flight.Level(player, c.at, flight.Vec3{X: 1}, 272, fuel)
		words := make([]float64, flight.Size)
		player.State.Encode(words)
		b.Mirror(words, false, true, false)
		if !b.arena.fox3(1, b.craft, true) {
			t.Fatalf("%s: the VISUAL shot douse fires did not leave", c.name)
		}
		_, _, launch, _, _ := b.Step()
		if _, aimed := b.Aim(); !launch || c.hunting && aimed || b.Hunting() != c.hunting { // on its nose the brain may fire a supported round of its own in the same think
			t.Errorf("%s: launch %v, aim %v, hunting %v; want a launch, hunting %v", c.name, launch, aimed, b.Hunting(), c.hunting)
		}
		if _, _, launch, _, _ := b.Step(); !launch && b.Hunting() {
			t.Errorf("%s: a step that launched nothing reports hunting", c.name)
		}
	}
}

// TestBanditBvr: the SP bandit flies the same BVR brain the server does - the
// open class arms it, its radar acquires beyond visual range, a DLZ shot leaves
// the rail, and the guns class stays byte-inert. The intermediate shoots off
// its STT; the expert off its search track, lighting no STT the pilot's
// warning receiver would hear, and its search supports the round (#313).
func TestBanditBvr(t *testing.T) {
	environment := flight.Environment{Frame: scene, Chart: scene, Seed: 3}
	fly := func(level string) (*Bandit, *flight.Model, []float64, uint64, uint64) {
		b := NewBandit(level, 3, "", false, true, "open", 0, false)
		if b.craft.amraams == 0 {
			t.Fatal("open-class bandit spawned without AMRAAMs")
		}
		b.Spawn(flight.Vec3{X: 25000, Y: 6096}, flight.Vec3{X: -272})
		player := flight.New(aircraft.Get("fa18c"), environment, flight.World{Sea: sea})
		player.State = flight.Level(player, flight.Vec3{X: 0, Y: 6096}, flight.Vec3{X: 1}, 272, fuel)
		words := make([]float64, flight.Size)
		launched, stt := uint64(0), uint64(0)
		for tick := uint64(1); tick <= 60*120 && launched == 0; tick++ {
			player.State.Position = player.State.Position.Add(player.State.Velocity.Scale(1.0 / 60))
			player.State.Encode(words)
			b.Mirror(words, false, true, false)
			b.Menace(nil)
			_, _, launch, _, _ := b.Step()
			if b.craft.emitter == 2 && stt == 0 {
				stt = tick
			}
			if launch {
				launched = tick
			}
		}
		if launched == 0 {
			t.Fatalf("the %s bandit never launched in two minutes with the player inside its DLZ", level)
		}
		return b, player, words, launched, stt
	}

	b, _, _, _, stt := fly("intermediate")
	if stt == 0 {
		t.Fatal("the intermediate never built an STT on a hot player 25 km out")
	}
	if !b.Locked() {
		t.Fatal("Locked() false at the moment of the intermediate's datalinked launch")
	}
	if !b.Fed() {
		t.Fatal("Fed() false at a datalinked launch on a hot player: the round would fly unsupported")
	}
	b.craft.brain.notching = 1 // the notch or a jammer starving it: a lock on memory
	if !b.Locked() || b.Fed() {
		t.Fatalf("a starved lock reads Locked %v, Fed %v: want locked and not fed", b.Locked(), b.Fed())
	}
	b.craft.brain.notching = 0
	if b.Emitter() != 2 {
		t.Fatalf("Emitter() reads %d at the intermediate's launch; the RWR would miss the hard lock", b.Emitter())
	}

	b, player, words, launched, stt := fly("expert")
	if stt != 0 {
		t.Errorf("the expert lit an STT at %.1f s, beyond the seam: it shoots from TWS", float64(stt)/60)
	}
	if b.Locked() || b.Emitter() != 1 {
		t.Errorf("at the expert's launch Locked() reads %v and Emitter() %d: want a search, which the RWR hears as no lock", b.Locked(), b.Emitter())
	}
	if !b.Fed() {
		t.Fatalf("Fed() false at the expert's launch at %.1f s off its search track: the round would fly unsupported", float64(launched)/60)
	}

	// The look: while the client reports the bandit's own round in
	// midcourse, no second round may leave; once it reports pitbull, the
	// next shot frees. Eight words: position, velocity, shooter, phase.
	stub := func(phase float64) []float64 {
		return []float64{12000, 6000, 0, -800, 0, 0, 1, phase, 1, 0}
	}
	for tick := uint64(0); tick < 60*10; tick++ {
		player.State.Position = player.State.Position.Add(player.State.Velocity.Scale(1.0 / 60))
		player.State.Encode(words)
		b.Mirror(words, false, true, false)
		b.Menace(stub(0)) // Midcourse
		if _, _, launch, _, _ := b.Step(); launch {
			t.Fatal("a second round left the rail with the first still in midcourse: the look discipline is not reading the client's report")
		}
	}
	second := false
	for tick := uint64(0); tick < 60*20 && !second; tick++ {
		player.State.Position = player.State.Position.Add(player.State.Velocity.Scale(1.0 / 60))
		player.State.Encode(words)
		b.Mirror(words, false, true, false)
		b.Menace(stub(2)) // Pitbull: the supporter is free
		_, _, second, _, _ = b.Step()
	}
	if !second {
		t.Fatal("no follow-up shot after the client reported pitbull")
	}

	// The guns class: today's exact joust, nothing radiates.
	quiet := NewBandit("expert", 3, "", false, false, "guns", 0, false)
	quiet.Spawn(flight.Vec3{X: 8000, Y: 3000}, flight.Vec3{X: -272})
	for tick := 0; tick < 60*5; tick++ {
		player.State.Encode(words)
		quiet.Mirror(words, false, true, false)
		quiet.Menace(nil)
		quiet.Step()
		if quiet.craft.emitter != 0 {
			t.Fatalf("guns-class bandit radiating (emitter %d)", quiet.craft.emitter)
		}
	}
}

// TestBanditJoustHold: the single-player joust as the client starts it -
// head-on from 1.5 NM a side at 220 m/s, the player in burner - which is where
// recordings 01a0b090, 01a0c91b and 01a0c9e0 all show the expert's heaters leaving
// at about 8.4 s with neither jet past the other's 3/9 line. Unheld, the same
// geometry must still produce that shot, or the held run proves nothing. Held,
// nothing leaves the rails before the crossing, Free reports the crossing on
// the frame the geometry makes it, and the stores are all aboard at the merge.
// The gun half: the novice, who alone takes the head-on snapshot, pulls the
// trigger on the run-in, and held its core must not kick for it.
func TestBanditJoustHold(t *testing.T) {
	if testing.Short() {
		t.Skip("seconds of simulated flight: the full suite (make test) runs it")
	}
	type outcome struct {
		early   int    // missiles that left before either jet crossed the other's 3/9 line
		pressed int    // frames the brain pulled the trigger before the crossing
		crossed uint64 // the tick the geometry first shows the crossing
		freed   uint64 // the tick Free first reported the weapons free
		stores  int    // heaters aboard at the crossing
		aboard  int    // heaters aboard at spawn
		track   []flight.Vec3
	}
	joust := func(level string, seed uint64, weapons string, hold, recoil, scripted bool) outcome {
		b := NewBandit(level, seed, "", false, weapons != "guns", weapons, 0, hold)
		b.craft.brain.scripted = scripted
		if !recoil {
			quiet := *b.craft.model.Airframe
			quiet.Gun.Recoil = 0
			b.craft.model.Airframe = &quiet
		}
		b.Spawn(flight.Vec3{X: 2778, Y: 4572}, flight.Vec3{X: -220})
		player := flight.New(aircraft.Get("fa18c"), flight.Environment{Frame: scene, Chart: scene, Seed: seed}, flight.World{Sea: sea})
		player.State = flight.Level(player, flight.Vec3{X: -2778, Y: 4572}, flight.Vec3{X: 1}, 220, fuel)
		words := make([]float64, flight.Size)
		// behind is the rule in the test's own terms: from lies behind the line
		// through of's wings, with the rule's five metres of margin.
		behind := func(from, of *flight.State) bool {
			return from.Position.Subtract(of.Position).Dot(of.Attitude.Rotate(flight.Vec3{X: 1})) < -5
		}
		result := outcome{aboard: b.craft.missiles}
		for tick := uint64(1); tick <= 60*20; tick++ {
			tow(player, flight.Inputs{Throttle: 1, Reheat: 1})
			player.State.Encode(words)
			b.Mirror(words, false, true, false)
			b.Menace(nil)
			if result.crossed == 0 && (behind(&player.State, b.State()) || behind(b.State(), &player.State)) {
				result.crossed, result.stores = tick, b.craft.missiles
			}
			fire, _, launch, heater, _ := b.Step()
			if result.crossed == 0 {
				result.track = append(result.track, b.State().Position)
				if launch || heater {
					result.early++
				}
				if fire {
					result.pressed++
				}
			}
			if result.freed == 0 && b.Free() {
				result.freed = tick
			}
		}
		if result.crossed == 0 {
			t.Fatalf("%s seed %d never merged in twenty seconds", level, seed)
		}
		return result
	}

	free := joust("expert", 7, "fox2", false, true, true)
	if free.early == 0 {
		t.Fatalf("unheld, the expert fired nothing before the merge at tick %d: the geometry no longer reproduces the recorded shot, so the held run proves nothing", free.crossed)
	}
	if free.freed != 1 {
		t.Errorf("a bandit started without the hold reported its weapons free first at tick %d, want the first frame", free.freed)
	}
	held := joust("expert", 7, "fox2", true, true, true)
	if held.early != 0 {
		t.Errorf("held, %d missiles left the expert's rails before the merge at tick %d", held.early, held.crossed)
	}
	if held.freed != held.crossed {
		t.Errorf("Free first reported at tick %d, the crossing is at tick %d: the client's hold and the brain's would open on different frames", held.freed, held.crossed)
	}
	if held.stores != held.aboard {
		t.Errorf("%d heaters aboard at the merge, want all %d", held.stores, held.aboard)
	}

	// The gun half flies the arbiter: the scripted run-in holds the stick on its
	// line and never presses the gun before the merge, so only the arbiter's
	// novice still takes the head-on snapshot the hold has to swallow.
	kicked := joust("novice", 3, "guns", true, true, false)
	quiet := joust("novice", 3, "guns", true, false, false)
	if kicked.pressed == 0 {
		t.Fatal("the novice never pulled the trigger on the run-in: the gun half of the hold is untested")
	}
	if scripted := joust("novice", 3, "guns", true, true, true); scripted.pressed != 0 {
		t.Errorf("the scripted novice pressed the gun for %d frames on the run-in", scripted.pressed)
	}
	for tick := range kicked.track {
		if tick >= len(quiet.track) || kicked.track[tick].Subtract(quiet.track[tick]).Length() > 1e-9 {
			t.Errorf("held, the novice's run-in left the recoil-free one at tick %d with the trigger pulled for %d frames: the gun kicked before the merge", tick+1, kicked.pressed)
			break
		}
	}
	t.Logf("expert: %d missiles before the merge at tick %d unheld, %d held, freed at tick %d; novice: %d frames on the trigger held", free.early, free.crossed, held.early, held.freed, kicked.pressed)
}

// TestMirrorShortFrame: the exported entry the panic was found through. Mirror
// takes a []float64 with no documented length and hands it straight to
// flight.Decode, so a nil or truncated frame from the wasm bridge used to kill
// the Go program page-wide rather than being refused. The reflection has to
// stay flyable afterwards, not merely not crash.
func TestMirrorShortFrame(t *testing.T) {
	b := NewBandit("expert", 1, "", false, false, "guns", 0, false)
	b.Spawn(flight.Vec3{X: 2000, Y: 6096}, flight.Vec3{X: -250})
	reflection := b.arena.aircraft[0]

	words := make([]float64, flight.Size)
	reflection.model.State.Position = flight.Vec3{X: 40, Y: 6100}
	reflection.model.State.Encode(words)
	b.Mirror(words, false, true, false)
	flown := reflection.model.State.Position

	b.Mirror(nil, false, true, false)
	if reflection.model.State.Attitude != (flight.Quat{W: 1}) {
		t.Fatalf("a nil frame left attitude %v, want the identity quaternion", reflection.model.State.Attitude)
	}
	if reflection.model.State.Gear.Wire != -1 || reflection.model.State.Gear.Contact != -1 {
		t.Errorf("a nil frame left gear %+v, want the New sentinels", reflection.model.State.Gear)
	}
	// The bandit must keep flying against the refused reflection: Step reads it
	// every tick, and a half-built state is what would fault downstream.
	for tick := 0; tick < 60; tick++ {
		b.Step()
	}

	b.Mirror(words, false, true, false)
	if reflection.model.State.Position != flown {
		t.Fatalf("a full frame after a refused one decoded to %v, want %v", reflection.model.State.Position, flown)
	}
}

// TestBanditCarriesItsStores: single player's bandit weighs what a server bot
// with the same fit weighs, its missiles and rails included, from the spawn.
func TestBanditCarriesItsStores(t *testing.T) {
	for _, c := range []struct {
		weapons  string
		missiles bool
	}{{"guns", false}, {"fox2", true}, {"open", true}} {
		b := NewBandit("expert", 1, "", false, c.missiles, c.weapons, 2000, false)
		b.Spawn(flight.Vec3{Y: 4500}, flight.Vec3{X: 220})
		b.Step()
		m := b.craft.model
		want := m.Airframe.Mass.Empty + m.State.Fuel + m.State.External.Wing + m.State.External.Centre
		fitting := stores_fitting(b.craft.loadout)
		for point := range m.Airframe.Points {
			if store := fitting.Of(point); store >= 0 && stores_mask(b.craft.loadout, 0, 0)&(1<<uint(point)) != 0 {
				want += m.Airframe.Carriage(point, store).Mass
			}
		}
		if math.Abs(m.Mass()-want) > 1 {
			t.Errorf("%s: the bandit weighs %.0f kg where its fit and fuel come to %.0f", c.weapons, m.Mass(), want)
		}
	}
}
