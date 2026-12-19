// Mochi world: single-player menace wire — the beaten-round sentinel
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

// menace builds one round's words for the wire (Stride): position, velocity,
// shooter, phase, and the round numbered 1, declared at its launch.
func menace(position, velocity flight.Vec3, shooter int, phase float64) []float64 {
	return []float64{position.X, position.Y, position.Z, velocity.X, velocity.Y, velocity.Z, float64(shooter), phase, 1, 0}
}

// TestMenaceBeaten pins the sentinel the single-player wire carries for a
// heater that has already lost: the client is the only source of
// `loose`/`blind` there, and `beaten` (bot.go) reads exactly those two.
func TestMenaceBeaten(t *testing.T) {
	bandit := NewBandit("expert", 1, "", false, true, "fox2", 0, false)
	position, velocity := flight.Vec3{X: 1000}, flight.Vec3{X: -300}

	for _, c := range []struct {
		name   string
		phase  float64
		loose  bool
		radar  bool
		beaten bool
	}{
		{name: "a live heater", phase: -1, loose: false, radar: false, beaten: false},
		{name: "a beaten heater", phase: -2, loose: true, radar: false, beaten: true},
		{name: "a radar round mid-flight", phase: float64(round.Active), loose: false, radar: true, beaten: false},
	} {
		bandit.Menace(menace(position, velocity, 0, c.phase))
		if len(bandit.arena.flying) != 1 {
			t.Fatalf("%s: declared %d rounds, want 1", c.name, len(bandit.arena.flying))
		}
		m := bandit.arena.flying[0]
		if m.loose != c.loose {
			t.Errorf("%s: loose = %v, want %v", c.name, m.loose, c.loose)
		}
		if (m.radar != nil) != c.radar {
			t.Errorf("%s: radar round = %v, want %v", c.name, m.radar != nil, c.radar)
		}
		if m.target != 1 || m.shooter != 0 {
			t.Errorf("%s: round is %d -> %d, want the player (0) at the bandit (1)", c.name, m.shooter, m.target)
		}
		// The point of the sentinel: what the brain concludes from it.
		if got := beaten(bandit.craft.brain, m); got != c.beaten {
			t.Errorf("%s: beaten = %v, want %v", c.name, got, c.beaten)
		}
	}

	// Rebuilt every frame, so nothing accumulates: a round that has left the
	// air simply stops being declared.
	bandit.Menace(nil)
	if len(bandit.arena.flying) != 0 {
		t.Errorf("an empty declaration left %d rounds in the air", len(bandit.arena.flying))
	}
}

// TestMenaceBeatenDefence is the behavioural half: the bandit must go
// defensive for a live round and must NOT for one it can see has already been
// beaten. This is the whole point of the wire change — a bandit that breaks
// for spent missiles hands the fight to anyone willing to waste rounds.
func TestMenaceBeatenDefence(t *testing.T) {
	// The machine tier: no sighting roll and no reaction delay, so the response
	// is deterministic and the test measures doctrine rather than dice.
	evading := func(phase float64) bool {
		bandit := NewBandit("superhuman", 1, "", false, true, "fox2", 0, false)
		bandit.Spawn(flight.Vec3{Y: 5000}, flight.Vec3{X: 220})
		bandit.craft.brain.routine.passed = true // the fight: a joust's hold keeps every round on the rail through the run-in

		environment := flight.Environment{Frame: scene, Chart: scene, Seed: 1}
		player := flight.New(aircraft.Get("fa18c"), environment, flight.World{Sea: sea})
		player.State = flight.Level(player, flight.Vec3{X: 2000, Y: 5000}, flight.Vec3{X: -1}, 220, fuel)
		words := make([]float64, flight.Size)

		for tick := 0; tick < 60; tick++ {
			player.State.Encode(words)
			bandit.Mirror(words, false, true, false) // not firing: the tracer cue must not be what trips this
			// One of the player's rounds, a kilometre from the bandit and
			// closing — well inside the 4,500 m the evade logic watches.
			bandit.Menace(menace(flight.Vec3{X: 1000, Y: 5000}, flight.Vec3{X: -300}, 0, phase))
			bandit.Step()
			if bandit.Mode() == "break" { // the scripted doctrine's defence: across the inbound round
				return true
			}
		}
		return false
	}

	if !evading(-1) {
		t.Error("a live heater inside 4.5 km did not make the bandit break: the defence is not reachable in single player at all")
	}
	if evading(-2) {
		t.Error("the bandit went defensive for a round it could see was already beaten: the -2 sentinel is not reaching `beaten`")
	}
}

// TestSpent: the kinematic half of the round judgement (#101) — a coasting
// round that can no longer close is defeated, and only the instructor tiers
// read it. The closure thresholds are what keep perfect perception from
// becoming permanent defence.
func TestSpent(t *testing.T) {
	expert := &brain{skill: skills["expert"]}
	intermediate := &brain{skill: skills["intermediate"]}
	coasting := &missile{burn: 0}
	boosting := &missile{burn: 1.5}
	for _, c := range []struct {
		name    string
		b       *brain
		m       *missile
		closing float64
		spent   bool
	}{
		{name: "a coasting round barely closing, read by the expert", b: expert, m: coasting, closing: 80, spent: true},
		{name: "a coasting round still closing hard", b: expert, m: coasting, closing: 400, spent: false},
		{name: "a boosting round barely closing", b: expert, m: boosting, closing: 80, spent: false},
		{name: "the intermediate cannot read a spent round", b: intermediate, m: coasting, closing: 80, spent: false},
	} {
		if got := spent(c.b, c.m, c.closing); got != c.spent {
			t.Errorf("%s: spent = %v, want %v", c.name, got, c.spent)
		}
	}
}

// TestMenaceCarriesABattery (#135) — a mirrored round must be judgeable.
// round.Model.Step returns false on Life <= 0 and round.Lethal's only loop
// exit is that return, so a flat battery made Lethal answer false for every
// geometry: counterfire's credibility gate could never be satisfied in single
// player, and the withholding tiers' one licensed defensive AMRAAM never
// happened against a human. Measured before the fix: 0 credible ticks across
// 2, 8 and 18 km launches, with the superhuman firing nothing in 40 s.
func TestMenaceCarriesABattery(t *testing.T) {
	bandit := NewBandit("expert", 1, "", false, true, "open", 0, false)
	bandit.Spawn(flight.Vec3{X: 12000, Y: 8000}, flight.Vec3{X: -240})
	bandit.Menace(menace(flight.Vec3{Y: 8000}, flight.Vec3{X: 900}, 0, float64(round.Pitbull)))

	if len(bandit.arena.flying) != 1 || bandit.arena.flying[0].radar == nil {
		t.Fatal("the radar round was not declared")
	}
	m := bandit.arena.flying[0].radar
	if m.Life <= 0 {
		t.Errorf("the mirrored round arrived with a flat battery (Life %.0f): Lethal cannot judge it", m.Life)
	}
	// The behavioural half: the credibility gate can now answer at all. A
	// round closing head-on from 12 km IS credible, and that is the judgement
	// counterfire rests its one licensed shot on.
	target := round.Target{Position: bandit.craft.model.State.Position, Velocity: bandit.craft.model.State.Velocity}
	if !round.Lethal(*m, target, 0.2) {
		t.Error("a head-on round at 12 km was judged not credible: the gate is still inert")
	}
}

// TestMenaceNumbersEachRound: single player declares each round under the
// client's own number for it and its time since launch (#313), and the
// superhuman's reach judgement keys and dates them as a server bot's: a
// sighting of each launch it hears, and none of a round first declared long
// after it left the rail. Declared without, every round read as the first,
// and the reach judged for the first round fired was judged for every round
// after it.
func TestMenaceNumbersEachRound(t *testing.T) {
	b := NewBandit("superhuman", 1, "", false, true, "open", 0, false)
	const height = 7600
	b.Spawn(flight.Vec3{Y: height}, flight.Vec3{Z: 250})
	environment := flight.Environment{Frame: scene, Chart: scene, Seed: 1}
	player := flight.New(aircraft.Get("fa18c"), environment, flight.World{Sea: sea})
	shooter := flight.Vec3{X: -60000, Y: height}
	player.State = flight.Level(player, shooter, flight.Vec3{X: 1}, 250, fuel)
	words := make([]float64, flight.Size)
	player.State.Encode(words)
	b.Mirror(words, false, true, true) // his STT on the bandit: each launch is heard
	rail := flight.Vec3{X: 280}
	declare := func(tick uint64, rounds ...[]float64) {
		var all []float64
		for _, r := range rounds {
			all = append(all, r...)
		}
		b.Menace(all)
		b.craft.brain.known[0] = &track{when: tick, position: shooter, velocity: flight.Vec3{X: 250}}
		b.arena.defend(1, b.craft, tick)
	}
	at := func(number, age float64) []float64 {
		return []float64{shooter.X, shooter.Y, shooter.Z, rail.X, rail.Y, rail.Z, 0, float64(round.Midcourse), number, age}
	}
	declare(600, at(41, 0))
	declare(601, at(41, 1.0/60), at(73, 0))
	declare(602, at(41, 2.0/60), at(73, 1.0/60), at(105, 3))
	ages := map[uint64]float64{41: 2.0 / 60, 73: 1.0 / 60, 105: 3}
	for _, m := range b.arena.flying {
		if age := ages[m.number]; math.Abs(m.radar.Time-age) > 1e-9 || math.Abs(m.radar.Life-(round.Battery-age)) > 1e-9 {
			t.Errorf("round %d reads %.3f s since launch and %.3f s of battery, want %.3f and %.3f", m.number, m.radar.Time, m.radar.Life, age, round.Battery-age)
		}
		if now := m.radar.Clock + m.radar.Time; math.Abs(now-b.craft.model.State.Time) > 1e-9 {
			t.Errorf("round %d reads its wind at %.3f s, %.3f s from the session's %.3f: its clock is not the session's at launch", m.number, now, now-b.craft.model.State.Time, b.craft.model.State.Time)
		}
		if m.launcher != b.arena.aircraft[m.shooter] || m.deaths != m.launcher.deaths {
			t.Errorf("round %d is not of its shooter's life: a bot would take it for a round of a life it has lost", m.number)
		}
	}
	for number, pictured := range map[uint64]bool{41: true, 73: true, 105: false} {
		s := b.craft.brain.sightings[number]
		if s == nil {
			t.Errorf("round %d: no sighting held under its number", number)
			continue
		}
		if (s.pictured != nil) != pictured {
			t.Errorf("round %d: pictured %v, want %v", number, s.pictured != nil, pictured)
		}
	}
	if first, second := b.craft.brain.sightings[41], b.craft.brain.sightings[73]; first != nil && second != nil && first == second {
		t.Error("two rounds share one sighting")
	}
}

// TestBanditAimIsItsOwn: the round the brain fires this frame is found among
// its own launches, never among the rounds the client declared (#313): those
// carry the client's numbers, which may be the number the arena hands the
// launch. A VISUAL shot is handed nothing, and must not be handed a declared
// round's estimate.
func TestBanditAimIsItsOwn(t *testing.T) {
	b := NewBandit("novice", 3, "", false, true, "open", 0, false)
	b.Spawn(flight.Vec3{X: 25000, Y: 6096}, flight.Vec3{X: -272})
	next := float64(b.arena.launched + 1)
	b.Menace([]float64{12000, 6000, 0, -800, 0, 0, 1, float64(round.Midcourse), next, 4}) // its own first round, in midcourse
	b.arena.release3(1, b.craft, -1, nil)
	if _, _, launch, _, _ := b.Step(); !launch {
		t.Fatal("the step reported no launch")
	}
	if aim, ok := b.Aim(); ok {
		t.Errorf("a VISUAL shot was handed %+v: the estimate of a round the client declared under its number", aim.Position)
	}
}
