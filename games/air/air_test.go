// Mochi world: Air game module tests
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package air

import (
	"encoding/binary"
	"encoding/hex"
	"math"
	"os"
	"slices"
	"strconv"
	"testing"

	"github.com/fxamacker/cbor/v2"

	"world/game"
	"world/games/air/aircraft"
	"world/games/air/battle"
	"world/games/air/flight"
	"world/games/air/round"
)

// doctrine gates the multi-minute bot-behaviour sweeps: opt-in via AIR_DOCTRINE
// (`make test-doctrine`), since they dominate the package's ~18 min runtime.
// TestBattery and TestLethality have their own AIR_BATTERY / AIR_LETHALITY
// knobs.
func heavy(t *testing.T) {
	t.Helper()
	if os.Getenv("AIR_DOCTRINE") == "" {
		t.Skip("bot doctrine sweep: set AIR_DOCTRINE=1 (or run `make test-doctrine`)")
	}
	// Doctrine tests discard their instances without Close, and the server-wide
	// bot budget is returned only by Close - without this reset later sessions get
	// no bots at all, surfacing as a wrong roster or a nil-craft panic.
	t.Cleanup(func() { bots_live.Store(0) })
}

// ending reads a ladder fight after a step, from the stronger jet's side:
// "won" or "lost" once it is decided, "traded" when both went down, "" until
// then. A ladder fight is a joust's (reckon): the first kill decides it once
// nothing the fallen jet left behind can still down the other, and the other
// falling first is the trade - nobody's win - unless what downed him was the
// fallen jet's own wreck. A joust keeps that rule itself; a furball ladder
// borrows it here, holding the fallen jet out of its respawn.
func ending(i *instance, top, low *craft) string {
	seat := func(c *craft) int {
		for slot, a := range i.aircraft {
			if a == c {
				return slot
			}
		}
		return -1
	}
	if i.mode != "joust" && !i.finished {
		switch d := i.decided; {
		case d == nil && felled(top) && felled(low):
			i.finish(-1, -1)
		case d == nil && (felled(top) || felled(low)):
			fallen, other := top, low
			if felled(low) {
				fallen, other = low, top
			}
			fallen.wait = math.Inf(1)
			i.decided = &verdict{winner: seat(other), loser: seat(fallen), tick: i.stepped, launched: i.launched}
		case d != nil && felled(i.aircraft[d.winner]) && i.aircraft[d.winner].doomed():
			i.finish(d.winner, d.loser)
		case d != nil && felled(i.aircraft[d.winner]):
			i.finish(-1, -1)
		}
		i.settle(i.stepped)
	}
	if !i.finished {
		return ""
	}
	switch i.results["winner"] {
	case seat(top):
		return "won"
	case seat(low):
		return "lost"
	}
	return "traded"
}

// felled is a jet down: dead, or its model torn down in the death tick.
func felled(c *craft) bool { return c.model == nil || !c.alive }

// ends puts each jet of a BVR ladder joust at each end of the line equally
// often across the seeds: on an odd seed the pair trade places before the
// first step. Slots fix the ends - the bots fill theirs in tier order, so the
// stronger always took the same end, and a joined pilot always takes slot 0's -
// and the ends are not equal. The clutter notch is the sea's, so a jet
// notching a round holds a beam over the ground, and the match's wind carries
// that beam away from the round through the air at one end and toward it at
// the other, by how far the wind lies along the line. When every line ran
// east-west (before the drawn bearing) two experts held to their ends split
// 16-32 to the west over 48 seeds (23-25 in still air), and 22-26 on
// 2026-12-07. The swap keeps a ladder from depending on it.
func ends(a, b *craft, seed uint64) {
	if seed%2 == 0 {
		return
	}
	p, q := &a.model.State, &b.model.State
	p.Position, q.Position = q.Position, p.Position
	p.Velocity, q.Velocity = q.Velocity, p.Velocity
	p.Attitude, q.Attitude = q.Attitude, p.Attitude
	p.Omega, q.Omega = q.Omega, p.Omega
}

// TestEnding: a ladder reads a joust's own decision, from either side, and a
// furball ladder borrows the joust's rule. The furball's first death decides
// nothing while the fallen jet's wreckage can strike, and holds that jet out
// of its respawn; the other falling in that window is the trade, a jet whose
// model was torn down in its death tick among the fallen.
func TestEnding(t *testing.T) {
	i, top, low := pair(t, "furball")
	if got := ending(i, top, low); got != "" {
		t.Fatalf("both flying: %q", got)
	}
	i.kill(1, 0)
	if got := ending(i, top, low); got != "" {
		t.Fatalf("decided at the kill, with the wreckage still falling: %q", got)
	}
	if !math.IsInf(low.wait, 1) {
		t.Errorf("the fallen jet respawns in %.1f s", low.wait)
	}
	tick := uint64(1)
	for ; tick < 60*10 && ending(i, top, low) == ""; tick++ {
		i.Step(tick, nil)
	}
	if got := ending(i, top, low); got != "won" || float64(tick)/60 < 5 {
		t.Errorf("the furball kill read %q at %.2f s; want won once the five-second cloud is spent", got, float64(tick)/60)
	}
	for _, torn := range []bool{false, true} {
		i, top, low := pair(t, "furball")
		i.kill(0, 1)
		ending(i, top, low)
		if torn {
			low.model = nil
		} else {
			i.kill(1, 0)
		}
		if got := ending(i, top, low); got != "traded" {
			t.Errorf("the other jet down in the window (model torn down %v): %q, want traded", torn, got)
		}
	}
	// Down in the window on the fallen jet's own wreck, the other keeps the win.
	{
		i, top, low := pair(t, "furball")
		posed(top, flight.Vec3{Y: 3000}, 0, 200)
		posed(low, flight.Vec3{X: 10, Y: 3000}, math.Pi, 200)
		i.down(1, low, "pilot")
		linger(i)
		ending(i, top, low)
		i.Step(1, nil)
		if got := ending(i, top, low); top.alive || got != "won" {
			t.Errorf("the winner rammed the fallen jet's wreck: alive %v, %q; want him down and the fight won", top.alive, got)
		}
	}
	// And of the pieces it broke into, but not of a fire from before them.
	for number, want := range map[uint8]string{7: "won", 0: "traded"} {
		i, top, low := pair(t, "furball")
		i.down(1, low, "pilot")
		linger(i)
		ending(i, top, low)
		posed(top, flight.Vec3{X: -3000, Y: 3000}, 0, 200)
		top.splinter = number
		top.condition.Burning, top.condition.Fuse = true, 0.01
		i.Step(1, nil)
		if got := ending(i, top, low); top.alive || got != want {
			t.Errorf("the winner burned, the claim wreck %d's: alive %v, %q; want him down and the fight %s", number, top.alive, got, want)
		}
	}
	for _, c := range []struct {
		winner, loser int
		want          string
	}{{0, 1, "won"}, {1, 0, "lost"}, {-1, -1, "traded"}} {
		i, top, low := pair(t, "joust")
		if got := ending(i, top, low); got != "" {
			t.Fatalf("an undecided joust: %q", got)
		}
		i.finish(c.winner, c.loser)
		if got := ending(i, top, low); got != c.want {
			t.Errorf("joust won by %d: %q, want %q", c.winner, got, c.want)
		}
	}
}

func build(t *testing.T, mode string, parameters map[string]any, players int) *instance {
	t.Helper()
	// The bot budget is server-wide and released only by Close, which a test never
	// calls - reset it so each instance starts with the full budget.
	bots_live.Store(0)
	g := New()
	made, err := g.Create(game.Session{Identifier: "test", Game: "air", Mode: mode, Capacity: 16, Seed: 2, Parameters: parameters})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	i := made.(*instance)
	for slot := 0; slot < players; slot++ {
		if _, err := i.Join(game.Player{Identity: "", Name: "p", Slot: slot}); err != nil {
			t.Fatalf("join %d: %v", slot, err)
		}
	}
	return i
}

// place puts b dead ahead of a, in guns range.
func place(i *instance, a int, b int, distance float64) {
	shooter := &i.aircraft[a].model.State
	target := &i.aircraft[b].model.State
	target.Position = shooter.Position
	forward := shooter.Attitude.Rotate(flight.Vec3{X: 1, Y: 0, Z: 0})
	target.Position.X += forward.X * distance
	target.Position.Y += forward.Y * distance
	target.Position.Z += forward.Z * distance
	target.Velocity = shooter.Velocity
	target.Attitude = shooter.Attitude
}

// chase puts b dead ahead of a along a's FLIGHT PATH, in weapons range - where
// a missile flies. place() puts the target on the BORE, where gun rounds go;
// with honest trim the bore sits alpha above the flight path.
func chase(i *instance, a int, b int, distance float64) {
	shooter := &i.aircraft[a].model.State
	target := &i.aircraft[b].model.State
	direction := shooter.Velocity.Normalize()
	target.Position = shooter.Position.Add(direction.Scale(distance))
	target.Velocity = shooter.Velocity
	target.Attitude = shooter.Attitude
}

func fire(i *instance, slot int, sample map[string]any) {
	i.Step(0, map[int][]game.Input{slot: {{Sequence: 1, Data: sample}}})
}

// TestJoust: systems damage has no health pool — a tracking burst wrecks
// the target's systems, the wreck falls, and the splash is CREDITED to the
// shooter, finishing the joust. Fought low so the fall is quick.
func TestJoust(t *testing.T) {
	i := build(t, "joust", nil, 2)
	steady := map[string]any{"throttle": 0.85, "fire": true}
	for tick := 0; tick < 60*5; tick++ { // 5 s of held trigger at 250 m astern
		i.aircraft[0].model.State.Position.Y = 400 // fight on the deck: a crippled jet splashes fast — pinned BEFORE place, so the target stays ON the bore (pinning both after dragged the target sin(alpha)·range under it; the old porpoising spawns swept the bore through the error and hid it)
		place(i, 0, 1, 250)
		fire(i, 0, steady)
		if done, _ := i.Finished(); done {
			break
		}
	}
	damage := &i.aircraft[1].model.State.Damage
	wounded := damage.Engine[0]+damage.Engine[1] > 0.3 || damage.Leak > 0.2 || total(damage.Element) > 0.5 || i.aircraft[1].condition.Killed
	if done, _ := i.Finished(); !done && !wounded {
		t.Fatalf("5 s of tracking fire left the target untouched: engines %.2f/%.2f leak %.2f elements %.2f",
			damage.Engine[0], damage.Engine[1], damage.Leak, total(damage.Element))
	}
	for tick := 0; tick < 60*90; tick++ { // let the wreck fall
		if done, _ := i.Finished(); done {
			break
		}
		i.Step(uint64(tick), nil)
	}
	done, results := i.Finished()
	if !done {
		t.Fatal("joust did not finish after the target was wrecked")
	}
	if results["winner"] != 0 || results["loser"] != 1 {
		t.Fatalf("wrong outcome: %v", results)
	}
	if i.aircraft[1].alive {
		t.Fatal("loser respawned in a joust")
	}
	if _, err := i.Join(game.Player{Name: "late", Slot: 2}); err == nil {
		t.Fatal("joined a finished joust")
	}
}

func total(element []float64) float64 {
	sum := 0.0
	for _, v := range element {
		sum += v
	}
	return sum
}

// TestGroundRule: air-to-ground is open only in a match created with it, and a
// value that is not true opens nothing.
func TestGroundRule(t *testing.T) {
	for _, c := range []struct {
		parameters map[string]any
		open       bool
	}{
		{map[string]any{"ground": true}, true},
		{map[string]any{}, false},
		{map[string]any{"ground": false}, false},
		{map[string]any{"ground": "true"}, false},
		{map[string]any{"ground": 1.0}, false},
	} {
		if i := build(t, "furball", c.parameters, 1); i.ground != c.open {
			t.Errorf("%v: ground %v, want %v", c.parameters, i.ground, c.open)
		}
	}
}

// TestCheats: with the match cheats on, a tracked burst passes through a
// HUMAN untouched while a bot under the same fire still bleeds; the shooter's
// ammunition and fuel never deplete.
func TestCheats(t *testing.T) {
	i := build(t, "furball", map[string]any{
		"cheats": map[string]any{"invulnerable": true, "ammunition": true, "fuel": true},
		"bots":   map[string]any{"drone": 1.0},
	}, 2)
	steady := map[string]any{"throttle": 1.0, "reheat": 1.0, "fire": true}
	for tick := 0; tick < 60*5; tick++ { // 5 s of held trigger at 250 m astern of the human
		i.aircraft[0].model.State.Position.Y = 400
		place(i, 0, 1, 250)
		i.Step(uint64(tick), map[int][]game.Input{0: {{Sequence: 1, Data: steady}}}) // real ticks: a pinned tick freezes the dispersion roll
	}
	human := &i.aircraft[1].model.State.Damage
	if human.Engine[0]+human.Engine[1] > 0 || human.Leak > 0 || total(human.Element) > 0 || i.aircraft[1].condition.Killed {
		t.Fatalf("invulnerable human took damage: engines %.2f/%.2f leak %.2f elements %.2f killed %v",
			human.Engine[0], human.Engine[1], human.Leak, total(human.Element), i.aircraft[1].condition.Killed)
	}
	// Infinite AMMUNITION, not a frozen counter (#258): the magazine is full
	// because it refills, and the rounds that left are still counted — a
	// cheats match must not report "never fired" to the recorder.
	if i.aircraft[0].ammunition != rounds {
		t.Fatalf("infinite ammunition depleted: %d of %d rounds left", i.aircraft[0].ammunition, rounds)
	}
	if i.aircraft[0].spent == 0 {
		t.Fatal("five seconds of held trigger under the ammunition cheat recorded no expenditure")
	}
	if fuel := i.aircraft[0].model.State.Fuel; fuel != i.tank {
		t.Fatalf("infinite fuel depleted: %.1f of %.1f kg left after 5 s in reheat", fuel, i.tank)
	}
	for tick := 0; tick < 60*5; tick++ { // the same burst against the BOT drone must still wound it
		if !i.aircraft[99].alive {
			break
		}
		i.aircraft[0].model.State.Position.Y = 400
		place(i, 0, 99, 250)
		i.Step(uint64(tick), map[int][]game.Input{0: {{Sequence: 1, Data: steady}}})
	}
	// A detonation (the 3 percent tank-vapour roll) removes the model
	// outright, so "dead" may mean "no wreck to inspect" — either way the
	// cheat did not protect it, which is the assertion.
	if b := i.aircraft[99]; b.alive && b.model != nil {
		drone := &b.model.State.Damage
		if drone.Engine[0]+drone.Engine[1] == 0 && drone.Leak == 0 && total(drone.Element) == 0 {
			t.Fatal("invulnerability protected a bot: 5 s of tracking fire left the drone untouched")
		}
	}
}

// TestCheatMissile: the invulnerability cheat gates the missile warhead
// (battle.Blast) as it gates guns. The bot case is the control - it proves the
// missile reached the fuse, so the human being unhurt is the guard, not a miss.
func TestCheatMissile(t *testing.T) {
	hurt := func(bot bool) bool {
		g := New()
		made, err := g.Create(game.Session{Identifier: "cheatmissile", Game: "air", Mode: "furball", Capacity: 16, Seed: 3,
			Parameters: map[string]any{"missiles": true, "cheats": map[string]any{"invulnerable": true}}})
		if err != nil {
			t.Fatal(err)
		}
		i := made.(*instance)
		for slot := 0; slot < 2; slot++ {
			if _, err := i.Join(game.Player{Name: "p", Slot: slot}); err != nil {
				t.Fatal(err)
			}
		}
		target := i.aircraft[1]
		target.bot = bot // the ONLY difference between the two runs
		target.model.State.Position = flight.Vec3{X: 1500, Y: 3000}
		target.model.State.Velocity = flight.Vec3{X: 250}
		target.model.State.Attitude = flight.Look(flight.Vec3{X: 1})
		shooter := i.aircraft[0]
		shooter.model.State.Position = flight.Vec3{Y: 3000}
		shooter.model.State.Velocity = flight.Vec3{X: 250}
		shooter.model.State.Attitude = flight.Look(flight.Vec3{X: 1})
		i.launched++
		sight, _ := i.bearing(shooter.model.State.Position, target.model.State.Position)
		i.flying = append(i.flying, &missile{shooter: 0, target: 1, position: shooter.model.State.Position,
			life: missile_life, velocity: flight.Vec3{X: 280}, burn: missile_boost, sight: sight, number: i.launched})
		fly(i, target, 12)
		d := &target.model.State.Damage
		return d.Engine[0]+d.Engine[1] > 0 || d.Leak > 0 || total(d.Element) > 0 || target.condition.Killed || !target.alive
	}
	if hurt(false) {
		t.Fatal("a missile damaged the invulnerable human")
	}
	if !hurt(true) {
		t.Fatal("the same missile left a bot unharmed — the fuse never fired, so the test proves nothing")
	}
}

// TestJoustLeave: abandoning a live joust hands the win to the stayer.
func TestJoustLeave(t *testing.T) {
	i := build(t, "joust", nil, 2)
	i.Leave(game.Player{Slot: 1})
	done, results := i.Finished()
	if !done || results["winner"] != 0 {
		t.Fatalf("expected slot 0 to win by forfeit: %v %v", done, results)
	}
}

// TestJoustPosthumous: a joust's first kill decides it only once nothing the
// fallen jet left behind can still down the winner (reckon): its rounds in
// flight, its wreckage, a fire burning in the winner. The winner falling
// before then is a trade. Each clause is measured alone: the wreckage, which
// holds every kill open for five seconds by itself, is cleared from the
// others.
func TestJoustPosthumous(t *testing.T) {
	// fallen is a joust whose slot 1 has just been downed by slot 0, both
	// jets level at 3,000 m, slot 0 the gap ahead of slot 1 and flying on.
	fallen := func(t *testing.T, gap float64, before func(i *instance, winner, loser *craft)) (*instance, *craft) {
		i := build(t, "joust", map[string]any{"missiles": true}, 2)
		winner, loser := i.aircraft[0], i.aircraft[1]
		posed(winner, flight.Vec3{X: gap, Y: 3000}, 0, 250)
		posed(loser, flight.Vec3{Y: 3000}, 0, 250)
		if before != nil {
			before(i, winner, loser)
		}
		i.kill(1, 0)
		return i, winner
	}
	// run steps the joust on from its kill until it finishes, or for a
	// minute, and says how long that took.
	run := func(i *instance) float64 {
		tick := uint64(1)
		for ; tick < 60*60 && !i.finished; tick++ {
			i.Step(tick, nil)
		}
		return float64(tick-1) / 60
	}
	outcome := func(t *testing.T, i *instance, winner, loser int) {
		t.Helper()
		if done, results := i.Finished(); !done || results["winner"] != winner || results["loser"] != loser {
			t.Errorf("finished %v, %v; want winner %d and loser %d", done, results, winner, loser)
		}
	}
	// aloft steps the joust on from its kill until it finishes, and says the
	// last tick that ended with something of the fallen jet's still in the air
	// (count) and the tick it finished on.
	aloft := func(i *instance, count func() int) (flew, end int) {
		for tick := 1; tick < 60*60 && !i.finished; tick++ {
			i.Step(uint64(tick), nil)
			if count() > 0 {
				flew = tick
			}
			end = tick
		}
		return flew, end
	}
	// heater is the fallen jet's AIM-9 at the winner, fired as it fell.
	heater := func(i *instance, winner, loser *craft) {
		i.launched++
		sight, _ := i.bearing(loser.model.State.Position, winner.model.State.Position)
		i.flying = append(i.flying, &missile{shooter: 1, target: 0, position: loser.model.State.Position, life: missile_life,
			velocity: flight.Vec3{X: 280}, burn: missile_boost, sight: sight, number: i.launched})
	}
	t.Run("the wreckage", func(t *testing.T) {
		i, _ := fallen(t, 20000, nil)
		if at := run(i); at < 5 || at > 5.1 {
			t.Errorf("finished %.2f s after the kill; the cloud strikes for five", at)
		}
		outcome(t, i, 0, 1)
	})
	t.Run("a heater that reaches the winner", func(t *testing.T) {
		i, winner := fallen(t, 1200, heater)
		run(i)
		if winner.alive {
			t.Fatal("the heater missed: this case needs it to land")
		}
		outcome(t, i, -1, -1)
	})
	t.Run("a heater that never finds the winner", func(t *testing.T) {
		i, winner := fallen(t, -3000, heater) // fired ahead, the winner astern: it flies out its twenty seconds
		i.debris = nil
		// The joust waits for the heater's guidance, not its coast: a spent
		// round flies on to its self-destruct but can hurt no one.
		live := func() (n int) {
			for _, m := range i.flying {
				if !m.spent() {
					n++
				}
			}
			return n
		}
		if flew, end := aloft(i, live); flew == 0 || !winner.alive {
			t.Fatalf("the heater flew %d ticks, the winner alive %v: this case needs it to fly and not reach him", flew, winner.alive)
		} else if end != flew+1 {
			t.Errorf("finished at tick %d, the heater last guided at %d", end, flew)
		} else if len(i.flying) == 0 {
			t.Error("the heater was dropped at the end of its guidance; it should coast on")
		}
		outcome(t, i, 0, 1)
	})
	t.Run("gun rounds in the air", func(t *testing.T) {
		i, _ := fallen(t, 20000, func(i *instance, winner, loser *craft) {
			i.merged = true // a joust holds fire until the merge
			i.Step(0, map[int][]game.Input{1: {{Sequence: 1, Data: map[string]any{"throttle": 0.85, "fire": true}}}})
		})
		i.debris = nil
		if flew, end := aloft(i, func() int { return len(i.rounds) }); flew == 0 {
			t.Fatal("no round of the burst outlived the first tick")
		} else if end != flew+1 {
			t.Errorf("finished at tick %d, the rounds last in the air at %d", end, flew)
		}
		outcome(t, i, 0, 1)
	})
	t.Run("a fuel fire in the winner", func(t *testing.T) {
		i, _ := fallen(t, 20000, func(i *instance, winner, loser *craft) {
			winner.condition.Burning, winner.condition.Fuse = true, 8
			winner.condition.Damager, winner.condition.Damaged = 1, 0
		})
		i.debris = nil
		if at := run(i); at < 7.9 {
			t.Errorf("finished %.2f s after the kill, with an eight-second fuse burning", at)
		}
		outcome(t, i, -1, -1)
	})
	t.Run("an engine fire starved out", func(t *testing.T) {
		i, winner := fallen(t, 20000, func(i *instance, winner, loser *craft) {
			winner.condition.Fire[0] = 0.6 // at idle, out in seven and a half seconds
		})
		i.debris = nil
		if at := run(i); at < 7 || !winner.alive {
			t.Errorf("finished %.2f s after the kill, the winner alive %v: the fire burned for seven", at, winner.alive)
		}
		outcome(t, i, 0, 1)
	})
	t.Run("a store cooking off", func(t *testing.T) {
		i, _ := fallen(t, 20000, func(i *instance, winner, loser *craft) {
			if winner.model.Attached()&1 == 0 {
				t.Fatal("no store on the first station")
			}
			winner.condition.Cook[0] = 3
		})
		i.debris = nil
		if at := run(i); at < 2.9 {
			t.Errorf("finished %.2f s after the kill, a round three seconds from cooking off", at)
		}
		outcome(t, i, -1, -1)
	})
	t.Run("both in one tick", func(t *testing.T) {
		i, _ := fallen(t, 20000, nil)
		i.kill(0, 1)
		outcome(t, i, -1, -1)
	})
	t.Run("the winner walks out", func(t *testing.T) {
		i, _ := fallen(t, 20000, nil)
		i.Leave(game.Player{Slot: 0})
		outcome(t, i, -1, 1) // nobody wins, and the fallen jet still lost: no mutual kill
	})
	t.Run("the fallen walks out", func(t *testing.T) {
		i, _ := fallen(t, 20000, nil)
		i.Leave(game.Player{Slot: 1})
		if i.finished {
			t.Fatal("the fallen player's leaving finished the match with its wreckage still falling")
		}
		run(i)
		outcome(t, i, 0, 1)
	})
}

// TestJoustPilotKilled: the winner's pilot killed by the last of the loser's
// rounds dies at the next tick's judge, and a match decided with nothing else
// left to happen waits for that: it is the trade.
func TestJoustPilotKilled(t *testing.T) {
	i, a, b := pair(t, "joust")
	posed(a, flight.Vec3{X: -3000, Y: 3000}, 0, 200)
	posed(b, flight.Vec3{X: 3000, Y: 3000}, 0, 200)
	i.down(1, b, "pilot")
	a.condition.Killed = true
	if i.settle(1); i.finished {
		t.Fatalf("the match settled with the winner's pilot dead and not yet judged: %v", i.results)
	}
	i.Step(1, nil)
	if done, results := i.Finished(); a.alive || !done || results["winner"] != -1 || results["loser"] != -1 {
		t.Errorf("the judge found the winner's pilot dead: alive %v, done %v, results %v; want the trade", a.alive, done, results)
	}
}

// TestJoustEdges: a jet held in a joust's waiting room takes no edge, and an
// ejection there changes nothing: no wreck, no decision, no lost jet. A pilot
// who tries it, leaves and is replaced leaves the next pair to a clean start,
// and joining after one does not fault.
func TestJoustEdges(t *testing.T) {
	edges := map[string]any{"eject": true, "flare": true, "chaff": true, "missile": true, "radar": true, "extinguish": true}
	t.Run("an edge in the waiting room", func(t *testing.T) {
		i := build(t, "joust", map[string]any{"missiles": true}, 1)
		a := i.aircraft[0]
		flares, chaff, missiles := a.flares, a.chaff, a.missiles
		i.events = nil
		for tick := uint64(1); tick <= 5; tick++ {
			i.Step(tick, map[int][]game.Input{0: {{Sequence: 1, Data: edges}}})
		}
		if !a.alive || a.model == nil || a.ejected || a.flares != flares || a.chaff != chaff || a.missiles != missiles || a.discharged {
			t.Errorf("an edge was taken in the waiting room: %+v", a)
		}
		if i.decided != nil || len(i.wrecks) != 0 || i.finished {
			t.Errorf("an edge in the waiting room left decided %v, %d wrecks, finished %v", i.decided, len(i.wrecks), i.finished)
		}
		for _, e := range i.events {
			if e["kind"] != "status" {
				t.Errorf("the waiting room told %v", e)
			}
		}
	})
	t.Run("ejecting, leaving and replaced", func(t *testing.T) {
		i := build(t, "joust", map[string]any{"missiles": true}, 1)
		i.Step(1, map[int][]game.Input{0: {{Sequence: 1, Data: edges}}})
		i.Leave(game.Player{Slot: 0})
		for slot := range []int{0, 1} {
			if _, err := i.Join(game.Player{Name: "p", Slot: slot}); err != nil {
				t.Fatalf("join %d: %v", slot, err)
			}
		}
		if !i.started || i.decided != nil || len(i.wrecks) != 0 || len(i.debris) != 0 {
			t.Fatalf("the next pair started %v, decided %v, %d wrecks, %d clouds", i.started, i.decided, len(i.wrecks), len(i.debris))
		}
		for tick := uint64(2); tick <= 4; tick++ {
			i.Step(tick, nil)
		}
		i.kill(1, 0)
		for tick := uint64(5); tick <= 400 && !i.finished; tick++ {
			i.Step(tick, nil)
		}
		if done, results := i.Finished(); !done || results["winner"] != 0 || results["loser"] != 1 {
			t.Errorf("the next pair's fight finished %v, %v; want slot 0 winning", done, results)
		}
	})
	t.Run("joining after it", func(t *testing.T) {
		i := build(t, "joust", nil, 1)
		i.Step(1, map[int][]game.Input{0: {{Sequence: 1, Data: edges}}})
		if _, err := i.Join(game.Player{Name: "p", Slot: 1}); err != nil {
			t.Fatal(err)
		}
		if !i.started || i.aircraft[0].model == nil || !i.aircraft[0].alive {
			t.Errorf("the first pilot joined the match: started %v, model %v, alive %v", i.started, i.aircraft[0].model != nil, i.aircraft[0].alive)
		}
	})
	t.Run("what a stranger left", func(t *testing.T) {
		i := build(t, "joust", nil, 1)
		i.decided = &verdict{winner: -1, loser: 0}
		i.wrecks = []*wreck{{model: i.aircraft[0].model}}
		i.strew(&i.aircraft[0].model.State, 0)
		if _, err := i.Join(game.Player{Name: "p", Slot: 1}); err != nil {
			t.Fatal(err)
		}
		if i.decided != nil || len(i.wrecks) != 0 || len(i.debris) != 0 {
			t.Errorf("the match started with decided %v, %d wrecks, %d clouds", i.decided, len(i.wrecks), len(i.debris))
		}
	})
}

// TestPilotTold: a pilot's loss is told once, by the judge that finds it, with
// the kill after it. A strike that kills him tells nothing itself: a jet that
// breaks up before the judge comes is a break-up and never told otherwise.
func TestPilotTold(t *testing.T) {
	i, a, _ := pair(t, "furball")
	i.events = nil
	a.condition.Killed = true
	i.raise(0, battle.Event{Kind: "pilot", Engine: -1, Surface: -1})
	if len(i.events) != 0 {
		t.Errorf("the strike told %v; want nothing until the judge", i.events)
	}
	i.Step(1, nil)
	told := []any{}
	for _, e := range i.events {
		if e["kind"] == "pilot" || e["kind"] == "kill" {
			told = append(told, e["kind"])
		}
	}
	if len(told) != 2 || told[0] != "pilot" || told[1] != "kill" {
		t.Errorf("a lost pilot told %v; want the pilot and then the kill", told)
	}
	i, a, _ = pair(t, "furball")
	i.events = nil
	a.condition.Killed = true
	i.raise(0, battle.Event{Kind: "pilot", Engine: -1, Surface: -1})
	i.raise(0, battle.Event{Kind: "explode", Engine: -1, Surface: -1})
	i.Step(1, nil)
	if stale := events(i, "pilot", -1); len(stale) != 0 || len(events(i, "kill", 0)) != 1 {
		t.Errorf("a jet that broke up before the judge told %v; want a kill and no pilot", i.events)
	}
}

// TestWreckBirth: a jet whose pilot is found dead by the judge has flown its
// tick already, and drift leaves the wreck it became that tick: one step, not
// two. An ejected jet's wreck has not flown yet that tick, and is stepped once.
func TestWreckBirth(t *testing.T) {
	flown := func(killed bool) (*instance, *craft) {
		i, a, b := pair(t, "furball")
		posed(a, flight.Vec3{Y: 3000}, 0, 200)
		posed(b, flight.Vec3{X: 20000, Y: 3000}, 0, 200)
		a.condition.Killed = killed
		i.Step(1, nil)
		return i, a
	}
	i, _ := flown(true)
	_, living := flown(false)
	if len(i.wrecks) != 1 {
		t.Fatalf("a pilot killed in the judge left %d wrecks", len(i.wrecks))
	}
	w := i.wrecks[0]
	if w.model.State.Position != living.model.State.Position || w.model.State.Velocity != living.model.State.Velocity {
		t.Errorf("the wreck stands at %+v, a jet that flew the same tick at %+v: it was stepped again", w.model.State.Position, living.model.State.Position)
	}
	at := w.model.State.Position.X
	i.Step(2, nil)
	if moved := w.model.State.Position.X - at; moved < 2 {
		t.Errorf("the next tick the wreck moved %.2f m", moved)
	}
	i, a, b := pair(t, "furball")
	posed(a, flight.Vec3{Y: 3000}, 0, 200)
	posed(b, flight.Vec3{X: 20000, Y: 3000}, 0, 200)
	from := a.model.State.Position
	i.Step(1, map[int][]game.Input{0: {{Sequence: 1, Data: map[string]any{"eject": true}}}})
	if len(i.wrecks) != 1 {
		t.Fatalf("an ejection left %d wrecks", len(i.wrecks))
	}
	if moved := i.wrecks[0].model.State.Position.X - from.X; moved < 2 || moved > 4.5 {
		t.Errorf("the ejected jet's wreck moved %.2f m in its birth tick: want one tick's flight, about 3.3", moved)
	}
}

// TestJoustSeated: a started joust seats nobody new. The fallen pilot leaving
// in the decision window frees his slot, and a newcomer in it would fly a fresh
// armed jet into a decision that is not his; and what that slot fires after the
// kill is not the fallen jet's, so it holds nothing open.
func TestJoustSeated(t *testing.T) {
	t.Run("a join after the start", func(t *testing.T) {
		for _, slot := range []int{1, 2} { // the fallen pilot's, which the server seats a joiner in first, and a fresh one
			i := build(t, "joust", nil, 2)
			i.kill(1, 0)
			i.Leave(game.Player{Slot: 1})
			if i.finished {
				t.Fatal("the fallen pilot's leaving finished the match: this case needs the decision window open")
			}
			if _, err := i.Join(game.Player{Name: "late", Slot: slot}); err == nil {
				t.Errorf("a newcomer took slot %d of a started joust in its decision window", slot)
			}
		}
	})
	t.Run("what the slot fires after the kill", func(t *testing.T) {
		i := build(t, "joust", map[string]any{"missiles": true}, 2)
		i.stepped, i.launched = 120, 3 // two seconds in, three rounds off the rails
		i.kill(1, 0)
		i.debris = nil // the kill's cloud holds any joust open by itself
		d := i.decided
		if d == nil {
			t.Fatal("the kill decided nothing")
		}
		later := d.tick + 1
		for _, c := range []struct {
			name   string
			rounds []battle.Round
			flying []*missile
			want   bool
		}{
			{"a round fired at the kill", []battle.Round{{Shooter: 1, Born: d.tick}}, nil, true},
			{"a missile launched by the kill", nil, []*missile{{shooter: 1, target: 0, number: d.launched, life: missile_life}}, true},
			{"a round fired after the kill", []battle.Round{{Shooter: 1, Born: later}}, nil, false},
			{"a missile launched after the kill", nil, []*missile{{shooter: 1, target: 0, number: d.launched + 1, life: missile_life}}, false},
			{"a missile launched by the kill, spent and coasting (#302)", nil, []*missile{{shooter: 1, target: 0, number: d.launched, life: -1}}, false},
		} {
			i.rounds, i.flying = c.rounds, c.flying
			if got := i.undecided(d, later); got != c.want {
				t.Errorf("%s: undecided %v, want %v", c.name, got, c.want)
			}
		}
	})
}

// TestJoustWaiting: the first joiner is held frozen until the pair completes,
// then both merge fresh via match-start respawn events.
func TestJoustWaiting(t *testing.T) {
	i := build(t, "joust", nil, 1)
	before := i.aircraft[0].model.State.Position
	for tick := 0; tick < 120; tick++ {
		i.Step(0, nil)
	}
	if moved := i.aircraft[0].model.State.Position.Subtract(before).Length(); moved > 0.01 {
		t.Fatalf("lone joust player should be held frozen, moved %.2f m", moved)
	}
	welcome, err := i.Join(game.Player{Slot: 1})
	if err != nil {
		t.Fatal(err)
	}
	if waiting, _ := welcome["waiting"].(bool); waiting {
		t.Fatal("second joiner must not be waiting")
	}
	if !i.started {
		t.Fatal("pair complete: the match must have started")
	}
	respawns := 0
	for _, e := range i.events {
		if e["kind"] == "respawn" {
			respawns++
		}
	}
	if respawns != 2 {
		t.Fatalf("expected a match-start respawn per slot, got %d", respawns)
	}
	after := i.aircraft[0].model.State.Position
	for tick := 0; tick < 60; tick++ {
		i.Step(0, nil)
	}
	if moved := i.aircraft[0].model.State.Position.Subtract(after).Length(); moved < 1 {
		t.Fatal("match started: physics should be running")
	}
}

// TestJoustMerge: weapons hold until either aircraft crosses the other's
// 3/9 line; the crossing raises fighton and frees the guns.
func TestJoustMerge(t *testing.T) {
	i := build(t, "joust", nil, 2)
	i.Step(0, nil)
	if i.merged || i.free() {
		t.Fatal("head-on at the ring: weapons must be held before the merge")
	}
	// Park slot 1 directly BEHIND slot 0 (crossed the 3/9 line by any margin).
	a, b := i.aircraft[0], i.aircraft[1]
	forward := a.model.State.Attitude.Rotate(flight.Vec3{X: 1})
	b.model.State.Position = a.model.State.Position.Subtract(forward.Scale(100))
	i.Step(1, nil)
	if !i.merged || !i.free() {
		t.Fatal("crossing the 3/9 line must merge the fight and free the weapons")
	}
	fighton := false
	for _, e := range i.events {
		if e["kind"] == "fighton" {
			fighton = true
		}
	}
	if !fighton {
		t.Fatal("the merge must announce fighton")
	}
}

// BenchmarkStep100: one 60 Hz tick of a full 100-player match (each tick runs
// 4 flight substeps per aircraft plus the battle cascade and gun processing) —
// the server CPU budget check for #81. Run: go test ./games/air -bench Step100 -run xx
func BenchmarkStep100(b *testing.B) {
	g := New()
	made, err := g.Create(game.Session{Identifier: "bench", Game: "air", Mode: "furball", Capacity: 16, Seed: 2, Parameters: map[string]any{"bots": 99.0}})
	if err != nil {
		b.Fatal(err)
	}
	i := made.(*instance)
	if _, err := i.Join(game.Player{Name: "human", Slot: 0}); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		i.Step(uint64(n), nil)
		i.Snapshot(uint64(n))
	}
}

// TestBotsEndure: the bot autopilot must actually keep bots flying — the
// first open-loop version spiralled every bot into the sea. Twenty bots,
// two simulated minutes: nobody dies, nobody sinks low.
func TestBotsEndure(t *testing.T) {
	heavy(t)
	g := New()
	made, err := g.Create(game.Session{Identifier: "endure", Game: "air", Mode: "furball", Capacity: 16, Seed: 2, Parameters: map[string]any{"bots": 20.0}})
	if err != nil {
		t.Fatal(err)
	}
	i := made.(*instance)
	for tick := uint64(0); tick < 60*120; tick++ {
		i.Step(tick, nil)
	}
	for slot, a := range i.aircraft {
		if a.deaths > 0 {
			t.Fatalf("bot %d died %d times", slot, a.deaths)
		}
		if y := a.model.State.Position.Y; y < 1500 {
			t.Fatalf("bot %d sagging at %.0f m", slot, y)
		}
	}
}

// duel runs one seeded expert-vs-novice fight to first kill (or the deadline)
// and reports the winner slot, the loser's sea-death count, and the kill tick.
func duel(t *testing.T, seed uint64, ticks uint64) (winner int, splashes int, when uint64) {
	t.Helper()
	g := New()
	made, err := g.Create(game.Session{Identifier: "duel", Game: "air", Mode: "furball", Capacity: 16, Seed: seed,
		Parameters: map[string]any{"missiles": true, "weapons": "fox2", "bots": map[string]any{"expert": 1.0, "novice": 1.0}}})
	if err != nil {
		t.Fatal(err)
	}
	i := made.(*instance)
	// The two bot slots are DISCOVERED, never assumed (#257): they sit above the
	// session's capacity, so which numbers they are depends on the session.
	pair := i.slots()
	if len(pair) != 2 {
		t.Fatalf("duel wants two bots, got %d", len(pair))
	}
	other := map[int]int{pair[0]: pair[1], pair[1]: pair[0]}
	hits := map[int]int{}
	for tick := uint64(0); tick < ticks; tick++ {
		i.Step(tick, nil)
		for _, e := range i.events {
			if e["kind"] == "hit" {
				slot, _ := e["slot"].(int)
				count, _ := e["count"].(int)
				hits[slot] += count
			}
		}
		i.events = i.events[:0]
		for slot, a := range i.aircraft {
			if a.kills > 0 {
				if i.aircraft[other[slot]].condition.Damager < 0 {
					splashes++
				}
				return slot, splashes, tick
			}
		}
	}
	t.Logf("  rounds: %d(%s) %d, %d(%s) %d; hits taken: %d %d, %d %d",
		pair[0], i.aircraft[pair[0]].player.Name, rounds-i.aircraft[pair[0]].ammunition,
		pair[1], i.aircraft[pair[1]].player.Name, rounds-i.aircraft[pair[1]].ammunition,
		pair[0], hits[pair[0]], pair[1], hits[pair[1]])
	return -1, splashes, ticks
}

// TestBotDuel: identical airframes stalemate guns-only 1v1s legitimately, so
// the claims are that decided duels go to the EXPERT (slot 98; levels fill from 99
// down in map order) and that a reasonable share decide at all.
func TestBotDuel(t *testing.T) {
	heavy(t)
	experts, novices := 0, 0
	for seed := uint64(1); seed <= 12; seed++ {
		winner, _, when := duel(t, seed, 60*240)
		t.Logf("seed %d: winner %d at t=%ds", seed, winner, when/60)
		if winner == 98 { // the fixed level order fills novice at 99, expert at 98
			experts++
		}
		if winner == 99 {
			novices++
		}
	}
	// Outcome tallies are informational: 1v1 kills ride on missile-decoy
	// dice, so hard thresholds here were a seed lottery (the skill gate is
	// TestBotGunnery). The one stable claim: the novice must not DOMINATE.
	t.Logf("expert %d, novice %d, stalemates %d", experts, novices, 12-experts-novices)
	if novices > experts+2 {
		t.Fatalf("the novice won %d duels to the expert's %d", novices, experts)
	}
}

// TestBotLadder: the product-truth skill measure — in a mixed brawl with
// respawns, experts out-kill novices decisively over many engagements.
func TestBotLadder(t *testing.T) {
	heavy(t)
	g := New()
	made, err := g.Create(game.Session{Identifier: "ladder", Game: "air", Mode: "furball", Capacity: 16, Seed: 11,
		Parameters: map[string]any{"missiles": true, "weapons": "fox2", "bots": map[string]any{"expert": 3.0, "novice": 3.0}}})
	if err != nil {
		t.Fatal(err)
	}
	i := made.(*instance)
	for tick := uint64(0); tick < 60*480; tick++ {
		i.Step(tick, nil)
	}
	experts, novices, total := 0, 0, 0
	for _, a := range i.aircraft {
		total += a.kills
		// By the brain, not the name: bots are named for their level ("Expert 1"),
		// and an 'A' this once looked for credited every kill to the novices.
		if a.brain != nil && a.brain.skill == skills["expert"] {
			experts += a.kills
		} else {
			novices += a.kills
		}
	}
	// Informational, same reasoning as TestBotDuel; the hard skill gate is
	// TestBotGunnery, and the invariants (sea, determinism, blind) gate here.
	t.Logf("expert kills %d, novice kills %d, total %d", experts, novices, total)
	if novices > experts+2 {
		t.Fatalf("novices out-killed experts %d to %d", novices, experts)
	}
}

// TestBotDeterminism: the same seed twice must produce the identical fight.
func TestBotDeterminism(t *testing.T) {
	if testing.Short() {
		t.Skip("two fights to the kill: the full suite (make test) runs it; under -short TestEngagement repeats a match and TestJournalIsInert a bot")
	}
	w1, _, t1 := duel(t, 3, 60*120)
	w2, _, t2 := duel(t, 3, 60*120)
	if w1 != w2 || t1 != t2 {
		t.Fatalf("seed 3 diverged: (%d,%d) vs (%d,%d)", w1, t1, w2, t2)
	}
}

// TestBotsFight: a six-expert air produces kills and nobody flies into the sea.
func TestBotsFight(t *testing.T) {
	heavy(t)
	g := New()
	made, err := g.Create(game.Session{Identifier: "brawl", Game: "air", Mode: "furball", Capacity: 16, Seed: 5,
		Parameters: map[string]any{"missiles": true, "weapons": "fox2", "bots": map[string]any{"expert": 6.0}}})
	if err != nil {
		t.Fatal(err)
	}
	i := made.(*instance)
	living := map[int]bool{}
	for slot, a := range i.aircraft {
		living[slot] = a.alive
	}
	splashes := 0
	for tick := uint64(0); tick < 60*180; tick++ {
		seen := len(i.events)
		i.Step(tick, nil)
		for slot, a := range i.aircraft {
			if living[slot] && !a.alive {
				mode := "-"
				if a.brain != nil {
					mode = a.brain.mode
				}
				height := -1.0 // a sea impact can tear the model down in the same step the death lands
				if a.model != nil {
					height = a.model.State.Position.Y
				}
				t.Logf("t=%ds slot %d died: mode=%s y=%.0f damager=%d cause=%v", tick/60, slot, mode, height, a.condition.Damager, cause(i.events[seen:], slot))
				if sunk(i.events[seen:], slot, a) {
					splashes++ // judged AT the death: the end-of-run condition belongs to the respawned jet, not the corpse
				}
			}
			living[slot] = a.alive
		}
	}
	kills := 0
	for _, a := range i.aircraft {
		kills += a.kills
	}
	// Kill count among EQUALS is dice (see TestBotDuel's reasoning; the skill
	// gate is TestBotGunnery). The stable invariant here is terrain discipline.
	t.Logf("six experts, three minutes: %d kills", kills)
	if splashes > 1 {
		t.Fatalf("%d bots flew into the sea", splashes)
	}
}

// cause is what the kill among events names as a slot's death, nil for none.
func cause(events []map[string]any, slot int) any {
	for _, e := range events {
		if e["kind"] == "kill" && e["slot"] == slot {
			return e["cause"]
		}
	}
	return nil
}

// sunk reports whether a slot's death among events went into the sea: a kill
// that names no cause - a midair, a wreck or a break-up names its own - of a
// jet nobody had damaged.
func sunk(events []map[string]any, slot int, a *craft) bool {
	for _, e := range events {
		if e["kind"] == "kill" && e["slot"] == slot {
			return e["cause"] == nil && a.condition.Damager < 0
		}
	}
	return false
}

// TestSunk: TestBotsFight's reading of a death. Into the sea is a kill naming
// no cause of a jet nobody had damaged; a collision is no sea death however
// undamaged the jet was, and a damaged jet's is the damager's kill.
func TestSunk(t *testing.T) {
	for _, c := range []struct {
		name    string
		death   func(i *instance)
		damager int
		want    bool
	}{
		{"the sea", func(i *instance) { i.kill(0, -1) }, -1, true},
		{"a midair", func(i *instance) { i.fell(0, -1, "midair", 1) }, -1, false},
		{"a wreck", func(i *instance) { i.fell(0, -1, "wreck", -1) }, -1, false},
		{"a break-up", func(i *instance) { i.fell(0, -1, "breakup", -1) }, -1, false},
		{"a damaged jet", func(i *instance) { i.kill(0, 1) }, 1, false},
	} {
		i, a, _ := pair(t, "furball")
		a.condition.Damager = c.damager
		c.death(i)
		if got := sunk(i.events, 0, a); got != c.want {
			t.Errorf("%s: sunk %v, want %v", c.name, got, c.want)
		}
	}
}

// TestBotBlind: an attacker parked dead six-low is INVISIBLE — the expert must
// not react until the attacker fires or enters view.
func TestBotBlind(t *testing.T) {
	g := New()
	made, err := g.Create(game.Session{Identifier: "blind", Game: "air", Mode: "furball", Capacity: 16, Seed: 7,
		Parameters: map[string]any{"bots": map[string]any{"expert": 1.0}}})
	if err != nil {
		t.Fatal(err)
	}
	i := made.(*instance)
	expert := i.aircraft[99]
	// A human-slot craft glued to the expert's blind cone: behind and below.
	m := flight.New(aircraft.Get("fa18c"), i.environment, flight.World{Sea: sea})
	i.spawn(0, m, "", i.tank)
	shadow := &craft{player: game.Player{Name: "shadow", Slot: 0}, kind: "fa18c", model: m, alive: true, flared: 1e9}
	shadow.arm(i.dispenser())
	i.aircraft[0] = shadow
	for tick := uint64(0); tick < 60*10; tick++ {
		s := &expert.model.State
		behind := s.Attitude.Rotate(flight.Vec3{X: -1})
		shadow.model.State.Position = s.Position.Add(behind.Scale(500)).Add(flight.Vec3{Y: -220})
		shadow.model.State.Velocity = s.Velocity
		i.Step(tick, nil)
		if _, tracked := expert.brain.known[0]; tracked {
			t.Fatalf("tick %d: the expert tracked a contact parked in its blind cone", tick)
		}
	}
}

// gunnery puts one bot of the given level behind a drone (the weave: a
// predictable, honest gunnery target) and counts gun hits landed over 90 s.
func gunnery(t *testing.T, level string, seed uint64) (int, int) {
	t.Helper()
	g := New()
	made, err := g.Create(game.Session{Identifier: "guns", Game: "air", Mode: "furball", Capacity: 16, Seed: seed,
		Parameters: map[string]any{"bots": map[string]any{"drone": 1.0, level: 1.0}}})
	if err != nil {
		t.Fatal(err)
	}
	i := made.(*instance)
	hits := 0
	hunter := i.aircraft[98] // drone fills 99, the fighter 98
	// Start IN the saddle, 400 m astern co-altitude: this gate measures
	// tracking gunnery — the skill differential — not chase energetics.
	drone := &i.aircraft[99].model.State
	behind := drone.Attitude.Rotate(flight.Vec3{X: -1})
	hunter.model.State.Position = drone.Position.Add(behind.Scale(400))
	hunter.model.State.Velocity = drone.Velocity
	hunter.model.State.Attitude = drone.Attitude
	for tick := uint64(0); tick < 60*90; tick++ {
		i.Step(tick, nil)
		for _, e := range i.events {
			if e["kind"] == "hit" {
				count, _ := e["count"].(int)
				hits += count
			}
		}
		i.events = i.events[:0]
	}
	return hits, rounds - hunter.ammunition
}

// TestBotGunnery: the STABLE skill gate — behind the same predictable target,
// the expert lands real gunfire and decisively out-shoots the novice. This is
// the measured input to lethality, free of missile-decoy dice.
func TestBotGunnery(t *testing.T) {
	heavy(t)
	expertHits, expertRounds, noviceHits, noviceRounds := 0, 0, 0, 0
	for seed := uint64(1); seed <= 8; seed++ {
		h, r := gunnery(t, "expert", seed)
		expertHits, expertRounds = expertHits+h, expertRounds+r
		h, r = gunnery(t, "novice", seed)
		noviceHits, noviceRounds = noviceHits+h, noviceRounds+r
	}
	t.Logf("expert %d/%d hits per round, novice %d/%d", expertHits, expertRounds, noviceHits, noviceRounds)
	if expertHits < 10 {
		t.Fatalf("the expert landed only %d hits from the saddle across the seeds", expertHits)
	}
	// The skill claim is EFFICIENCY: the expert fires only real solutions, the
	// novice sprays — hits per round must separate by at least 3×.
	if expertHits*noviceRounds < 3*noviceHits*expertRounds {
		t.Fatalf("expert %d/%d vs novice %d/%d: precision does not express", expertHits, expertRounds, noviceHits, noviceRounds)
	}
}

// TestBotCircles: the merge game plan — with an energy advantage the expert
// commits to the two-circle rate fight; slower and poorer, the one-circle
// radius fight. Doctrine, pinned directly at the decision.
func TestBotCircles(t *testing.T) {
	stage := func(speed float64, height float64) string {
		// Teams: the merge game plan is ladder (section) doctrine — the duel
		// arbiter picks circles by rehearsal, not by a pinned plan string.
		g := New()
		made, _ := g.Create(game.Session{Identifier: "circle", Game: "air", Mode: "teams", Capacity: 16, Seed: 4,
			Parameters: map[string]any{"bots": map[string]any{"red": map[string]any{"expert": 1.0}, "blue": map[string]any{"drone": 1.0}}}})
		i := made.(*instance)
		var expert, mark *craft
		for _, slot := range i.slots() {
			if c := i.aircraft[slot]; c != nil && c.brain != nil {
				expert = c
			} else if c != nil {
				mark = c
			}
		}
		// Head-on INSIDE the lead-turn gate: the probe pins the decision at the
		// first think — a longer sim lets both jets maneuver the geometry away.
		// Both speeds are through the match's air.
		mark.model.State.Position = flight.Vec3{X: 0, Y: 4500, Z: 0}
		mark.model.State.Velocity = flight.Vec3{X: 220}.Add(flight.Wind(mark.model.State.Position, 0, i.environment))
		mark.model.State.Attitude = flight.Look(flight.Vec3{X: 1})
		expert.model.State.Position = flight.Vec3{X: 500, Y: height, Z: 30}
		expert.model.State.Velocity = flight.Vec3{X: -speed}.Add(flight.Wind(expert.model.State.Position, 0, i.environment))
		expert.model.State.Attitude = flight.Look(flight.Vec3{X: -1})
		i.Step(0, nil)
		return expert.brain.plan
	}
	if plan := stage(310, 4550); plan != "two" {
		t.Fatalf("fast at the merge: expected the two-circle, got %q", plan)
	}
	if plan := stage(150, 4450); plan != "one" {
		t.Fatalf("slow at the merge: expected the one-circle, got %q", plan)
	}
}

// TestBotReversal: an attacker crossing the defender's flight path flips the
// lateral side — the tier-3 defender reverses into him instead of dragging
// the stale break.
func TestBotReversal(t *testing.T) {
	// Teams: the flight-path-flip reversal cue is ladder (section) doctrine —
	// the duel arbiter answers overshoots by rehearsal (TestConvert).
	g := New()
	made, _ := g.Create(game.Session{Identifier: "reverse", Game: "air", Mode: "teams", Capacity: 16, Seed: 4,
		Parameters: map[string]any{"bots": map[string]any{"red": map[string]any{"expert": 1.0}, "blue": map[string]any{"drone": 1.0}}}})
	i := made.(*instance)
	var expert, foe *craft
	for _, slot := range i.slots() {
		if c := i.aircraft[slot]; c != nil && c.brain != nil {
			expert = c
		} else if c != nil {
			foe = c
		}
	}
	// The foe glued 500 m behind, nose on, first on the left — then teleported
	// across to the right: a flight-path overshoot by construction.
	place := func(side float64) {
		s := &expert.model.State
		behind := s.Attitude.Rotate(flight.Vec3{X: -1})
		flank := s.Attitude.Rotate(flight.Vec3{Z: 1})
		lift := s.Attitude.Rotate(flight.Vec3{Y: 1})
		// Behind but HIGH: out of the blind cone, or the expert never sees him at all.
		foe.model.State.Position = s.Position.Add(behind.Scale(450)).Add(flank.Scale(side * 180)).Add(lift.Scale(260))
		foe.model.State.Velocity = s.Velocity.Add(s.Attitude.Rotate(flight.Vec3{X: 60}))
		foe.model.State.Attitude = s.Attitude
	}
	reversed := false
	for tick := uint64(0); tick < 60*8; tick++ {
		side := 1.0
		if tick > 60*4 {
			side = -1.0
		}
		place(side)
		i.Step(tick, nil)
		if expert.brain.mode == "reverse" {
			reversed = true
		}
	}
	if !reversed {
		t.Fatal("the attacker crossed the flight path and the expert never reversed")
	}
}

// section runs one A/B arm sweep: the given roster once with section tactics
// and once with brain.solo on red (the control: same skill, same airframe,
// same opposition), returning the summed nets and deaths. The sweep is the
// claim — per-seed outcomes ride missile-decoy dice.
func section(t *testing.T, sweep uint64, red, blue map[string]any) (sectionNet, sectionDeaths, soloNet, soloDeaths int, resolved uint64) {
	t.Helper()
	arm := func(seed uint64, solo bool) (kills, deaths int) {
		g := New()
		made, _ := g.Create(game.Session{Identifier: "section", Game: "air", Mode: "teams", Capacity: 16, Seed: seed,
			Parameters: map[string]any{"missiles": true, "weapons": "fox2", "bots": map[string]any{"red": red, "blue": blue}}})
		i := made.(*instance)
		for _, slot := range i.slots() {
			if a := i.aircraft[slot]; a.team == "red" && a.brain != nil {
				a.brain.solo = solo
			}
		}
		for tick := uint64(0); tick < 60*300; tick++ {
			i.Step(tick, nil)
		}
		for _, slot := range i.slots() {
			if a := i.aircraft[slot]; a.team == "red" {
				deaths += a.deaths
			}
		}
		i.Close() // return this arm's share of the server-wide bot budget: without it the leak starved every seed past ~17 of bots entirely, and both section gates measured budget contention, not doctrine (#50)
		return i.score["red"], deaths
	}
	if n, err := strconv.Atoi(os.Getenv("AIR_SWEEP")); err == nil && n > 0 {
		sweep = uint64(n) // a quicker local run, or more resolution
	}
	for seed := uint64(1); seed <= sweep; seed++ {
		sk, sd := arm(seed, false)
		lk, ld := arm(seed, true)
		t.Logf("seed %d: section %d kills %d deaths | solo %d kills %d deaths", seed, sk, sd, lk, ld)
		sectionNet += sk - sd
		soloNet += lk - ld
		sectionDeaths += sd
		soloDeaths += ld
	}
	t.Logf("sweep: section net %d deaths %d | solo net %d deaths %d", sectionNet, sectionDeaths, soloNet, soloDeaths)
	resolved = sweep
	return
}

// TestBotSection (#138): two intermediates versus four novices. Asserts the DEFENSIVE
// claim only - mutual support keeps the pair alive. Net is not asserted here: a
// lone wolf farms weak opposition faster, which is the doctrine's trade.
func TestBotSection(t *testing.T) {
	heavy(t)
	t.Parallel()
	// 40 seeds: the survival margin is 2-5 deaths, and at 14 seeds the run-to-run
	// spread is the size of the effect.
	_, sectionDeaths, _, soloDeaths, _ := section(t, 40,
		map[string]any{"intermediate": 2.0}, map[string]any{"novice": 4.0})
	// The band accepts one-eighth of the solo arm's deaths (#50): a pair fighting
	// together draws converging enemies that scattered solos do not. The failure
	// class - pairs dying 8-30 km apart - still trips it.
	if sectionDeaths > soloDeaths+soloDeaths/8 {
		t.Fatalf("mutual support saved nothing: section deaths %d, solo deaths %d", sectionDeaths, soloDeaths)
	}
}

// TestBotSectionEqual (#144): the same A/B against EQUAL opposition, two intermediates
// versus four. Survival is asserted strictly; the offensive claim is a BAND,
// since the doctrine trades kill rate for section integrity.
func TestBotSectionEqual(t *testing.T) {
	heavy(t)
	t.Parallel()
	sectionNet, sectionDeaths, soloNet, soloDeaths, sweep := section(t, 40,
		map[string]any{"intermediate": 2.0}, map[string]any{"intermediate": 4.0})
	if sectionDeaths > soloDeaths+soloDeaths/8 {
		// A tie passes: the equal-opposition survival edge is 1-3 deaths per sweep,
		// so a strict inequality is a coin flip. The failure class - pairs dying 8-30
		// km apart - reads far larger and still trips.
		t.Fatalf("mutual support saved nothing: section deaths %d, solo deaths %d", sectionDeaths, soloDeaths)
	}
	// The net band carries the same one-eighth death allowance as the survival
	// claim (#50), since net is kills minus deaths. The ceiling is a sweep/5
	// genuine kill deficit: the score cratering while the pair dies apart.
	if tolerance := int(sweep/5) + soloDeaths/8; sectionNet < soloNet-tolerance {
		t.Fatalf("the section pair netted %d to the solo pair's %d over %d seeds — the tactics are giving away the score for their survival edge", sectionNet, soloNet, sweep)
	}
}

// TestTeamsJoin: pick-on-join honours a valid choice and balances the rest;
// the welcome carries the side and the running score.
func TestTeamsJoin(t *testing.T) {
	g := New()
	made, _ := g.Create(game.Session{Identifier: "teams", Game: "air", Mode: "teams", Capacity: 16, Seed: 2})
	i := made.(*instance)
	welcome, err := i.Join(game.Player{Name: "a", Slot: 0, Team: "red"})
	if err != nil || welcome["team"] != "red" {
		t.Fatalf("chosen side not honoured: %v %v", welcome["team"], err)
	}
	welcome, _ = i.Join(game.Player{Name: "b", Slot: 1}) // no choice: the smaller side
	if welcome["team"] != "blue" {
		t.Fatalf("balance assigned %v, want blue", welcome["team"])
	}
	if welcome["score"] == nil {
		t.Fatal("welcome carries no team score")
	}
	welcome, _ = i.Join(game.Player{Name: "c", Slot: 2, Team: "purple"}) // invalid: balanced (tie -> red)
	if welcome["team"] != "red" {
		t.Fatalf("invalid side assigned %v, want red", welcome["team"])
	}
}

// TestTeamsSpawnSides: the sides spawn in opposing arcs of the merge ring.
func TestTeamsSpawnSides(t *testing.T) {
	g := New()
	made, _ := g.Create(game.Session{Identifier: "sides", Game: "air", Mode: "teams", Capacity: 16, Seed: 2,
		Parameters: map[string]any{"bots": map[string]any{
			"red":  map[string]any{"novice": 3.0},
			"blue": map[string]any{"novice": 3.0},
		}}})
	i := made.(*instance)
	for _, slot := range i.slots() {
		a := i.aircraft[slot]
		if a.team == "red" && a.model.State.Position.X <= 0 {
			t.Fatalf("red slot %d spawned on the blue side (x %.0f)", slot, a.model.State.Position.X)
		}
		if a.team == "blue" && a.model.State.Position.X >= 0 {
			t.Fatalf("blue slot %d spawned on the red side (x %.0f)", slot, a.model.State.Position.X)
		}
	}
}

// TestTeamsFriendlyFire: a teammate kill scores minus one for the shooter
// and the side; an enemy kill scores plus one.
func TestTeamsFriendlyFire(t *testing.T) {
	g := New()
	made, _ := g.Create(game.Session{Identifier: "ff", Game: "air", Mode: "teams", Capacity: 16, Seed: 2})
	i := made.(*instance)
	i.Join(game.Player{Name: "a", Slot: 0, Team: "red"})
	i.Join(game.Player{Name: "b", Slot: 1, Team: "red"})
	i.Join(game.Player{Name: "c", Slot: 2, Team: "blue"})
	i.kill(1, 0) // red guns red
	if i.aircraft[0].kills != -1 || i.score["red"] != -1 {
		t.Fatalf("friendly kill scored %d (team %d), want -1/-1", i.aircraft[0].kills, i.score["red"])
	}
	i.kill(2, 0) // red guns blue
	if i.aircraft[0].kills != 0 || i.score["red"] != 0 {
		t.Fatalf("enemy kill scored %d (team %d), want 0/0 after the earlier minus", i.aircraft[0].kills, i.score["red"])
	}
}

// teams builds a red expert with a red drone teammate and two blue novices for
// the section-tactics tests, all teleported by the caller.
func teams(t *testing.T) (*instance, *craft, *craft, *craft, *craft) {
	t.Helper()
	g := New()
	made, _ := g.Create(game.Session{Identifier: "section", Game: "air", Mode: "teams", Capacity: 16, Seed: 2,
		Parameters: map[string]any{"bots": map[string]any{
			"red":  map[string]any{"expert": 1.0, "drone": 1.0},
			"blue": map[string]any{"novice": 2.0},
		}}})
	i := made.(*instance)
	var expert, mate, blue1, blue2 *craft
	for _, slot := range i.slots() {
		a := i.aircraft[slot]
		switch {
		case a.team == "red" && a.brain != nil:
			expert = a
		case a.team == "red":
			mate = a
		case blue1 == nil:
			blue1 = a
		default:
			blue2 = a
		}
	}
	return i, expert, mate, blue1, blue2
}

// aloft parks a craft at a position with a velocity through the air, well
// above the floor.
func aloft(c *craft, position, velocity flight.Vec3) {
	c.model.State.Position = position
	c.model.State.Velocity = velocity.Add(flight.Wind(position, c.model.State.Time, c.model.Environment)) // through the match's air
	c.model.State.Attitude = flight.Look(velocity.Normalize())
}

// TestTeamsSandwich: the enemy running an attack on a teammate outranks a
// nearer, harmless one.
func TestTeamsSandwich(t *testing.T) {
	i, expert, mate, blue1, blue2 := teams(t)
	base := flight.Vec3{X: 0, Y: 4000, Z: 0}
	for tick := uint64(0); tick < 90; tick++ {
		aloft(expert, base, flight.Vec3{X: 220})
		aloft(mate, base.Add(flight.Vec3{X: 3800, Z: 600}), flight.Vec3{X: 220})
		aloft(blue1, base.Add(flight.Vec3{X: 1800, Z: -400}), flight.Vec3{X: 220})                // nearer, minding its own business
		aloft(blue2, base.Add(flight.Vec3{X: 2400, Z: 600, Y: 200}), flight.Vec3{X: 240, Y: -10}) // running in on the mate from its six
		i.Step(tick, nil)
	}
	if expert.brain.target != blue2.player.Slot {
		t.Fatalf("expert targets slot %d, want the teammate's attacker %d", expert.brain.target, blue2.player.Slot)
	}
}

// TestTeamsSupport: a closer teammate already engaged with the target puts
// the section mate on the energy perch, not into the pile.
func TestTeamsSupport(t *testing.T) {
	i, expert, mate, blue1, blue2 := teams(t)
	base := flight.Vec3{X: 0, Y: 4000, Z: 0}
	supported := false
	for tick := uint64(0); tick < 240; tick++ {
		aloft(expert, base, flight.Vec3{X: 220})
		aloft(mate, base.Add(flight.Vec3{X: 3300, Z: 150}), flight.Vec3{X: 220})
		aloft(blue1, base.Add(flight.Vec3{X: 3600, Z: 300}), flight.Vec3{Z: 230}) // engaged with the mate, beam-on to the expert
		aloft(blue2, base.Add(flight.Vec3{X: 3600, Z: -9000}), flight.Vec3{Z: -230})
		i.Step(tick, nil)
		if expert.brain.mode == "support" {
			supported = true
			break
		}
	}
	if !supported {
		t.Fatal("teammate engaged, but the expert piled in instead of flying support")
	}
}

// TestTeamsHoldFire: a friendly inside the stream's corridor, nearer than
// the target, holds the trigger; clearing the line releases it.
func TestTeamsHoldFire(t *testing.T) {
	i, expert, mate, blue1, _ := teams(t)
	base := flight.Vec3{X: 0, Y: 4000, Z: 0}
	forward := flight.Vec3{X: 220}
	rig := func(lateral float64) bool {
		aloft(expert, base, forward)
		aloft(mate, base.Add(flight.Vec3{X: 300, Z: lateral}), forward)
		aloft(blue1, base.Add(flight.Vec3{X: 500}), forward)
		b := expert.brain
		i.recall(b)
		slot := expert.player.Slot
		b.decided = 1000 // skip decide: the rigged fire state must survive
		b.prey = &track{when: 1000, position: blue1.model.State.Position, velocity: blue1.model.State.Velocity}
		b.distance = 500
		b.shoot = true
		b.mode = "offense"
		b.aim, _ = i.bearing(base, blue1.model.State.Position)
		i.think(slot, expert, 1000)
		return expert.latest.Fire
	}
	if rig(0) {
		t.Fatal("fired straight through the teammate")
	}
	if !rig(250) {
		t.Fatal("teammate well clear of the line, but the trigger stayed held")
	}
}

// TestTeamsFormation: with nothing to fight, a paired wingman leaves the solo
// weave and holds combat spread — line abreast, near 1.5 km — off his lead,
// and the pair cruises on a common heading.
func TestTeamsFormation(t *testing.T) {
	if testing.Short() {
		t.Skip("two minutes of simulated flight: the full suite (make test) runs it; TestTeamsHumanLead holds the form mode under -short")
	}
	g := New()
	made, _ := g.Create(game.Session{Identifier: "form", Game: "air", Mode: "teams", Capacity: 16, Seed: 3,
		Parameters: map[string]any{"bots": map[string]any{
			"red": map[string]any{"intermediate": 2.0},
		}}})
	i := made.(*instance)
	lead, wing := i.aircraft[98], i.aircraft[99] // created 99 first: the later, lower slot leads
	if lead.brain.mate != 99 || wing.brain.mate != 98 {
		t.Fatalf("pairing wrong: lead mate %d, wing mate %d", lead.brain.mate, wing.brain.mate)
	}
	for tick := uint64(0); tick < 60*120; tick++ {
		i.Step(tick, nil)
	}
	if lead.brain.mode != "cruise" || wing.brain.mode != "form" {
		t.Fatalf("lead %q wing %q, want cruise/form", lead.brain.mode, wing.brain.mode)
	}
	_, span := i.bearing(lead.model.State.Position, wing.model.State.Position)
	if span < 700 || span > 2600 {
		t.Fatalf("wing %.0f m off the lead, want combat spread near 1500", span)
	}
	if lead.model.State.Velocity.Normalize().Dot(wing.model.State.Velocity.Normalize()) < 0.7 {
		t.Fatal("the pair cruises on different headings")
	}
}

// TestTeamsHumanLead: the odd bot a roster leaves unpaired attaches to a human
// teammate and flies the player's wing.
func TestTeamsHumanLead(t *testing.T) {
	g := New()
	made, _ := g.Create(game.Session{Identifier: "wing", Game: "air", Mode: "teams", Capacity: 16, Seed: 3,
		Parameters: map[string]any{"bots": map[string]any{
			"red": map[string]any{"intermediate": 1.0},
		}}})
	i := made.(*instance)
	i.Join(game.Player{Name: "human", Slot: 0, Team: "red"})
	human, bot := i.aircraft[0], i.aircraft[99]
	if bot.brain.mate != -1 {
		t.Fatalf("odd bot paired with %d, want unpaired", bot.brain.mate)
	}
	for tick := uint64(0); tick < 60*30; tick++ {
		aloft(human, flight.Vec3{X: 0, Y: 4000, Z: 0}, flight.Vec3{X: 220})
		i.Step(tick, nil)
	}
	if bot.brain.mode != "form" {
		t.Fatalf("bot mode %q, want form on the human lead", bot.brain.mode)
	}
}

// TestTeamsRadio: an engaged lead's target call reaches the wing — a night
// contact beyond the wing's own eyes lands in his track table and he commits.
func TestTeamsRadio(t *testing.T) {
	g := New()
	made, _ := g.Create(game.Session{Identifier: "radio", Game: "air", Mode: "teams", Capacity: 16, Seed: 4,
		Parameters: map[string]any{"tod": "night", "bots": map[string]any{
			"red":  map[string]any{"intermediate": 2.0},
			"blue": map[string]any{"drone": 1.0},
		}}})
	i := made.(*instance)
	lead, wing, enemy := i.aircraft[98], i.aircraft[99], i.aircraft[97]
	base := flight.Vec3{X: 0, Y: 4000, Z: 0}
	for tick := uint64(0); tick < 90; tick++ {
		aloft(wing, base, flight.Vec3{X: 220})
		aloft(lead, base.Add(flight.Vec3{Z: 1500}), flight.Vec3{X: 220})
		aloft(enemy, base.Add(flight.Vec3{Z: 7000}), flight.Vec3{X: 220}) // 5.5 km from the lead (night eyes reach 6), 7 km from the wing (they don't)
		i.Step(tick, nil)
	}
	if lead.brain.target != enemy.player.Slot {
		t.Fatalf("lead targets %d, want the drone %d", lead.brain.target, enemy.player.Slot)
	}
	if wing.brain.target != enemy.player.Slot {
		t.Fatalf("wing targets %d, want the lead's called drone %d", wing.brain.target, enemy.player.Slot)
	}
}

// TestBotRejoin: a paired bot with a distant target and a distant partner
// flies to the pair first — never a lonely transit into a stale fight — and
// fights normally once the section is together or the fight is close.
func TestBotRejoin(t *testing.T) {
	g := New()
	made, _ := g.Create(game.Session{Identifier: "rejoin", Game: "air", Mode: "teams", Capacity: 16, Seed: 8,
		Parameters: map[string]any{"bots": map[string]any{
			"red":  map[string]any{"expert": 2.0},
			"blue": map[string]any{"drone": 1.0},
		}}})
	i := made.(*instance)
	lead, wing, enemy := i.aircraft[98], i.aircraft[99], i.aircraft[97]
	base := flight.Vec3{X: 0, Y: 4000, Z: 0}
	run := func(apart, fight float64) string {
		for tick := uint64(0); tick < 90; tick++ {
			aloft(wing, base, flight.Vec3{X: 220})
			aloft(lead, base.Add(flight.Vec3{Z: apart}), flight.Vec3{X: 220})
			aloft(enemy, base.Add(flight.Vec3{X: fight}), flight.Vec3{X: 220})
			i.Step(tick, nil)
		}
		return wing.brain.mode
	}
	if mode := run(8000, 11000); mode != "rejoin" { // fight beyond rejoin.fight (10 km, measured: 6 km cost too many kills against weak opposition), pair split
		t.Fatalf("pair split, fight far: wing mode %q, want rejoin", mode)
	}
	if mode := run(1500, 11000); mode == "rejoin" {
		t.Fatalf("pair together: wing still rejoining (%q) instead of fighting", mode)
	}
	if mode := run(8000, 3000); mode == "rejoin" {
		t.Fatalf("fight close: wing rejoining (%q) instead of fighting", mode)
	}
}

// TestBotPadlock: under heavy load the scan collapses to the target and the
// forward view — an off-nose contact goes unseen until the g comes off (#144:
// bots that never lose sight never blunder, and no guns fight ever resolved).
func TestBotPadlock(t *testing.T) {
	g := New()
	made, _ := g.Create(game.Session{Identifier: "padlock", Game: "air", Mode: "teams", Capacity: 16, Seed: 8,
		Parameters: map[string]any{"bots": map[string]any{
			"red":  map[string]any{"expert": 1.0},
			"blue": map[string]any{"drone": 2.0},
		}}})
	i := made.(*instance)
	var expert *craft
	drones := []*craft{}
	for _, slot := range i.slots() {
		if a := i.aircraft[slot]; a.brain != nil {
			expert = a
		} else if a.team == "blue" {
			drones = append(drones, a)
		}
	}
	base := flight.Vec3{X: 0, Y: 4000, Z: 0}
	run := func(load float64) int {
		expert.brain.reborn()
		for tick := uint64(0); tick < 90; tick++ {
			aloft(expert, base, flight.Vec3{X: 220})
			aloft(drones[0], base.Add(flight.Vec3{X: 1200}), flight.Vec3{X: 220})          // dead ahead: the padlocked target
			aloft(drones[1], base.Add(flight.Vec3{X: -600, Z: 2000}), flight.Vec3{X: 240}) // aft of the beam, outside the canopy blind wedge: visible relaxed, unseen under g
			expert.model.State.Fcs.Normal = load
			i.Step(tick, nil)
		}
		return len(expert.brain.known)
	}
	if known := run(1); known != 2 {
		t.Fatalf("relaxed scan tracks %d contacts, want both", known)
	}
	if known := run(7.5); known != 1 {
		t.Fatalf("padlocked at 7.5 g tracks %d contacts, want only the target", known)
	}
}

// TestTeamsMissileCall: a wingman who sights a launch at his mate calls it —
// the call IS the victim's sighting (a bot victim's noticed map is seeded, a
// human victim gets the radio event) — once per round, ever.
func TestTeamsMissileCall(t *testing.T) {
	g := New()
	made, _ := g.Create(game.Session{Identifier: "plume", Game: "air", Mode: "teams", Capacity: 16, Seed: 9,
		Parameters: map[string]any{"missiles": true, "weapons": "fox2", "bots": map[string]any{
			"red":  map[string]any{"expert": 2.0},
			"blue": map[string]any{"drone": 1.0},
		}}})
	i := made.(*instance)
	i.Join(game.Player{Name: "human", Slot: 0, Team: "red"})
	lead, wing, human := i.aircraft[98], i.aircraft[99], i.aircraft[0]
	base := flight.Vec3{X: 0, Y: 4000, Z: 0}
	shot := func(number uint64, target int) *missile {
		m := &missile{shooter: 97, target: target, number: number, life: 10,
			position: base.Add(flight.Vec3{X: 2500, Z: 600}), velocity: flight.Vec3{X: -400}}
		i.flying = append(i.flying, m)
		return m
	}
	fired := shot(1, wing.player.Slot) // at the bot wingman, ahead of the lead's nose
	for tick := uint64(0); tick < 30; tick++ {
		aloft(lead, base, flight.Vec3{X: 220})
		aloft(wing, base.Add(flight.Vec3{Z: 1500}), flight.Vec3{X: 220})
		aloft(human, base.Add(flight.Vec3{Z: 3000}), flight.Vec3{X: 220})
		i.Step(tick, nil)
	}
	if !fired.called {
		t.Fatal("the lead sighted nothing: launch at the wing never called")
	}
	if !wing.brain.noticed[1] {
		t.Fatal("call made but the wing's sighting was not seeded")
	}
	at := shot(2, 0) // at the human
	calls := 0
	for tick := uint64(30); tick < 90; tick++ {
		aloft(lead, base, flight.Vec3{X: 220})
		aloft(wing, base.Add(flight.Vec3{Z: 1500}), flight.Vec3{X: 220})
		aloft(human, base.Add(flight.Vec3{Z: 3000}), flight.Vec3{X: 220})
		i.Step(tick, nil)
		for _, e := range i.events {
			if e["kind"] == "call" && e["call"] == "missile" {
				if e["target"] != 0 {
					t.Fatalf("missile call addressed to %v, want the human 0", e["target"])
				}
				calls++
			}
		}
		i.events = nil
	}
	if !at.called || calls != 1 {
		t.Fatalf("launch at the human: called %v with %d radio calls, want one", at.called, calls)
	}
}

// TestSpentRoundsThreatenNoOne (#302): a round whose time is out guides at no
// one, so no bot breaks for it, no wingman calls it at his mate, and a
// teammate's spent AIM-120 commits no one to its target.
func TestSpentRoundsThreatenNoOne(t *testing.T) {
	setup := func() (*instance, *craft, *craft, *craft) {
		g := New()
		made, _ := g.Create(game.Session{Identifier: "plume", Game: "air", Mode: "teams", Capacity: 16, Seed: 9,
			Parameters: map[string]any{"missiles": true, "weapons": "fox2", "bots": map[string]any{
				"red":  map[string]any{"expert": 2.0},
				"blue": map[string]any{"drone": 1.0},
			}}})
		i := made.(*instance)
		i.Join(game.Player{Name: "human", Slot: 0, Team: "red"})
		return i, i.aircraft[98], i.aircraft[99], i.aircraft[0]
	}
	base := flight.Vec3{X: 0, Y: 4000, Z: 0}
	fly := func(i *instance, lead, wing, human *craft, ticks uint64, each func()) {
		for tick := uint64(1); tick <= ticks; tick++ {
			aloft(lead, base, flight.Vec3{X: 220})
			aloft(wing, base.Add(flight.Vec3{Z: 1500}), flight.Vec3{X: 220})
			aloft(human, base.Add(flight.Vec3{Z: 3000}), flight.Vec3{X: 220})
			i.Step(tick, nil)
			each()
		}
	}
	radar := func(i *instance, at, velocity flight.Vec3, life float64) *round.Model {
		r := round.New(at, velocity, nil, i.environment, 0)
		r.Life = life
		return r
	}

	// Called at his mate: the live round of TestTeamsMissileCall, spent.
	i, lead, wing, human := setup()
	at := base.Add(flight.Vec3{X: 2500, Z: 600})
	called := &missile{shooter: 97, target: wing.player.Slot, number: 1, life: -1, position: at, velocity: flight.Vec3{X: -400}}
	i.flying = []*missile{called}
	fly(i, lead, wing, human, 30, func() {})
	if called.called || wing.brain.noticed[1] {
		t.Errorf("a spent round at the wing was called (called %v, noticed %v)", called.called, wing.brain.noticed[1])
	}

	// Coming at the wing 1 km out and closing: a live AIM-120 there is a threat
	// to any tier; a spent one is not.
	for _, life := range []float64{60, -1} {
		i, lead, wing, human = setup()
		at = base.Add(flight.Vec3{X: 1000, Z: 1500})
		velocity := flight.Vec3{X: -600}
		i.flying = []*missile{{shooter: 97, target: wing.player.Slot, number: 2, life: life, position: at, velocity: velocity, radar: radar(i, at, velocity, life)}}
		alerted := false
		fly(i, lead, wing, human, 30, func() { alerted = alerted || wing.brain.alert != 0 })
		if alerted != (life > 0) {
			t.Errorf("an AIM-120 with %.0f s of battery 1 km out and closing: the wing alerted %v", life, alerted)
		}
	}

	// A teammate's AIM-120 at the target commits the section while it can
	// guide, and not once it is spent.
	i, lead, wing, _ = setup()
	for _, life := range []float64{60, -1} {
		i.flying = []*missile{{shooter: wing.player.Slot, target: 97, number: 3, life: life, position: base, velocity: flight.Vec3{X: 600}, radar: &round.Model{Phase: round.Active}}}
		if got := i.committed(lead.player.Slot, lead, 97); got != (life > 0) {
			t.Errorf("the wing's AIM-120 with %.0f s of battery at the target: committed %v", life, got)
		}
	}
}

// TestBotRope: an attacker at range without an established saddle, against a
// defender with the energy bank — the defender climbs at a rate the attacker
// cannot sustain instead of burning the edge in a level break.
func TestBotRope(t *testing.T) {
	i, expert, _, blue1, _ := teams(t)
	base := flight.Vec3{X: 0, Y: 4000, Z: 0}
	roped := false
	for tick := uint64(0); tick < 120; tick++ {
		aloft(expert, base, flight.Vec3{X: 320})                                            // the bank: fast
		aloft(blue1, base.Add(flight.Vec3{X: -500, Z: 1500}), flight.Vec3{X: 200, Z: -100}) // rear quarter outside the blind wedge, slow, nose loosely on
		i.Step(tick, nil)
		if expert.brain.mode == "rope" {
			roped = true
			break
		}
	}
	if !roped {
		t.Fatal("energy edge over a loose attacker, but the expert never roped him")
	}
	if expert.brain.aim.Y < 0.6 {
		t.Fatalf("rope aim Y %.2f, want the climb he cannot follow", expert.brain.aim.Y)
	}
}

// TestBotBracket: two pairs running the same distant contact split the
// approach — the junior pair's aim leaves the direct line by the bracket
// angle while the senior pair flies straight in.
func TestBotBracket(t *testing.T) {
	g := New()
	made, _ := g.Create(game.Session{Identifier: "bracket", Game: "air", Mode: "teams", Capacity: 16, Seed: 9,
		Parameters: map[string]any{"bots": map[string]any{
			"red":  map[string]any{"expert": 4.0},
			"blue": map[string]any{"drone": 1.0},
		}}})
	i := made.(*instance)
	senior, junior, target := i.aircraft[98], i.aircraft[96], i.aircraft[95] // pairs (99,98) and (97,96); blue drone fills 95
	if target.team != "blue" {
		t.Fatalf("slot map surprise: 95 is %q", target.team)
	}
	base := flight.Vec3{X: 0, Y: 4000, Z: 0}
	for tick := uint64(0); tick < 90; tick++ {
		aloft(i.aircraft[99], base, flight.Vec3{X: 220})
		aloft(i.aircraft[98], base.Add(flight.Vec3{Z: 400}), flight.Vec3{X: 220})
		aloft(i.aircraft[97], base.Add(flight.Vec3{Z: 1400}), flight.Vec3{X: 220})
		aloft(i.aircraft[96], base.Add(flight.Vec3{Z: 1800}), flight.Vec3{X: 220})
		aloft(target, base.Add(flight.Vec3{X: 6000, Z: 900}), flight.Vec3{X: 220})
		i.Step(tick, nil)
	}
	direct, _ := i.bearing(i.aircraft[96].model.State.Position, target.model.State.Position)
	if off := math.Acos(clamp(junior.brain.aim.Dot(direct), -1, 1)); off < 0.35 {
		t.Fatalf("junior pair only %.2f rad off the direct line, want the bracket", off)
	}
	direct, _ = i.bearing(senior.model.State.Position, target.model.State.Position)
	if off := math.Acos(clamp(senior.brain.aim.Dot(direct), -1, 1)); off > 0.35 {
		t.Fatalf("senior pair %.2f rad off the direct line, want straight in", off)
	}
}

// TestBotPress: held offensive advantage becomes the press — the counter
// accumulates only in range behind his 3/9, the saddle converts to an
// overtake once patience matures, losing the advantage resets it, and the
// guns solution accepts the wider deflection only while pressing (#144).
func TestBotPress(t *testing.T) {
	g := New()
	made, _ := g.Create(game.Session{Identifier: "press", Game: "air", Mode: "teams", Capacity: 16, Seed: 7,
		Parameters: map[string]any{"bots": map[string]any{
			"red":  map[string]any{"expert": 1.0},
			"blue": map[string]any{"drone": 1.0},
		}}})
	i := made.(*instance)
	expert, prey := i.aircraft[99], i.aircraft[98]
	expert.ammunition = 0 // the gun opens out to the control zone's rim now (#49), and a drone parked dead ahead at 700 m is dead in a second; this is a test of the advantage clock, not the kill
	base := flight.Vec3{X: 0, Y: 4000, Z: 0}
	forward := flight.Vec3{X: 220}
	for tick := uint64(0); tick < 450; tick++ {
		aloft(expert, base, forward)
		aloft(prey, base.Add(flight.Vec3{X: 700}), forward) // parked in the control zone, dead ahead
		i.Step(tick, nil)
	}
	if !expert.brain.pressing(449) || expert.brain.mode != "press" {
		t.Fatalf("advantage held 7.5 s: press %d mode %q, want pressing in press mode", expert.brain.press, expert.brain.mode)
	}
	for tick := uint64(450); tick < 560; tick++ { // long enough for the press-mode maneuver hold to expire and a real decision to see the new picture
		aloft(expert, base, forward)
		aloft(prey, base.Add(flight.Vec3{X: 3000}), forward) // he opened past the press span: the advantage is gone
		i.Step(tick, nil)
	}
	if expert.brain.press != 0 {
		t.Fatalf("advantage lost but press still %d", expert.brain.press)
	}

	// The trigger is a wager on the stream crossing him (#235): a known 35 m
	// offset at 400 m is a certain miss whatever the posture, but a bore sweeping
	// fast through the solution is a legitimate snapshot.
	expert.ammunition = rounds // the trigger wager below needs a loaded gun
	rig := func(walked float64, at uint64) bool {
		aloft(expert, base, forward)
		aloft(prey, base.Add(flight.Vec3{X: 400, Z: 35}), forward)
		b := expert.brain
		i.recall(b)
		b.decided = 1000 // skip decide: the rigged state must survive
		b.shoot = true
		b.prey = &track{when: 1000, position: prey.model.State.Position, velocity: prey.model.State.Velocity}
		b.distance = 400
		b.aim = flight.Vec3{X: 1}
		b.walked, b.walkedAt, b.pictured = walked, at, b.prey // the last judgement read walked against this same picture
		i.think(expert.player.Slot, expert, 1000)
		return expert.latest.Fire
	}
	if rig(0, 0) {
		t.Fatal("took a static 35 m deflection shot — that is a spray, not a snapshot")
	}
	if !rig(80, 999) {
		t.Fatal("the bore is sweeping through the solution at forty-five metres a tick and the trigger still held")
	}
}

// TestTriggerAcrossALook: a new look at him moves the solution, not the bore,
// so the jump between two pictures is never priced as a crossing sweep, nor
// read as a burst walking onto him. The bore holds steady 30 degrees off the
// new picture, 260 m wide of him at 500 m, after a look that moved the
// solution 200 m nearer it; a novice fired 53 rounds that way.
func TestTriggerAcrossALook(t *testing.T) {
	for _, level := range []string{"novice", "intermediate", "expert", "superhuman"} {
		for _, bursting := range []uint64{0, 3} {
			g := New()
			made, _ := g.Create(game.Session{Identifier: "look", Game: "air", Mode: "teams", Capacity: 16, Seed: 7,
				Parameters: map[string]any{"bots": map[string]any{
					"red":  map[string]any{level: 1.0},
					"blue": map[string]any{"drone": 1.0},
				}}})
			shooter := made.(*instance).aircraft[99]
			b := shooter.brain
			if b.skill != skills[level] {
				t.Fatalf("%s: slot 99 is not the %s", level, level)
			}
			base, forward := flight.Vec3{Y: 4000}, flight.Vec3{X: 220}
			old := &track{when: 999, position: base.Add(flight.Vec3{X: 430, Z: 430}), velocity: forward}
			fresh := &track{when: 1000, position: base.Add(flight.Vec3{X: 430 + 220.0/60, Z: 250}), velocity: forward}
			b.magazine, b.distance, b.bursting = rounds, 500, bursting

			aloft(shooter, base, forward)
			b.prey = old
			b.solution(shooter.model, 999)
			was := b.walked
			aloft(shooter, base.Add(forward.Scale(1.0/60)), forward)
			b.prey = fresh
			_, miss, _, _ := b.solve(shooter.model, 1000, fresh)
			if was-miss < 150 || miss < 200 {
				t.Fatalf("%s: the look moved the solution from %.0f to %.0f m, want a jump of 150 m or more to a certain miss", level, was, miss)
			}
			b.bursting = bursting
			if b.solution(shooter.model, 1000) {
				t.Errorf("%s, burst %d ticks old: fired with the bore steady %.0f m wide of him, because a new look moved the solution %.0f m", level, bursting, miss, was-miss)
			}
		}
	}
}

// TestGunLine: the rounds leave the muzzle, half a metre over the centre of
// mass, along the nose, so the solution aims the muzzle's line: with the nose
// held on the solved bore, wings level or rolled either way, the line the
// burst flies passes through the solved aim point.
func TestGunLine(t *testing.T) {
	g := New()
	made, _ := g.Create(game.Session{Identifier: "line", Game: "air", Mode: "teams", Capacity: 16, Seed: 7,
		Parameters: map[string]any{"bots": map[string]any{
			"red":  map[string]any{"expert": 1.0},
			"blue": map[string]any{"drone": 1.0},
		}}})
	i := made.(*instance)
	shooter := i.aircraft[99]
	b := shooter.brain
	if b == nil || b.skill != skills["expert"] || !shooter.alive {
		t.Fatal("slot 99 is not a live expert")
	}
	if gun := shooter.model.Airframe.Gun.Position; math.Hypot(gun.Y, gun.Z) < 0.3 {
		t.Fatalf("the muzzle %+v stands on the centre's line: nothing to test", gun)
	}
	base := flight.Vec3{Y: 4000}
	prey := &track{when: 1000, position: base.Add(flight.Vec3{X: 450, Y: 40, Z: 120}), velocity: flight.Vec3{X: 200, Z: -40}}
	for _, roll := range []float64{0, 60, -120} {
		aloft(shooter, base, flight.Vec3{X: 220})
		// The nose onto the bore, rolled about it: each look solves from the
		// attitude the last one gave, as the steering converges on it
		var direction flight.Vec3
		for k := 0; k < 4; k++ {
			direction, _, _, _ = b.solve(shooter.model, 1000, prey)
			pitch := flight.Axis(flight.Vec3{Z: 1}, math.Asin(direction.Y))
			shooter.model.State.Attitude = flight.Axis(direction, roll*math.Pi/180).Multiply(flight.Look(direction)).Multiply(pitch)
		}
		forward := shooter.model.State.Attitude.Rotate(flight.Vec3{X: 1})
		if forward.Dot(direction) < 1-1e-9 {
			t.Fatalf("rolled %+.0f°: the nose %+v is not on the bore %+v", roll, forward, direction)
		}
		spot, _, _ := b.lead(shooter.model, 1000, prey)
		shooter.latest.Fire, shooter.ammunition, shooter.charge = true, rounds, 0
		i.rounds = i.rounds[:0]
		i.guns(1.0/60, 1000)
		if len(i.rounds) == 0 {
			t.Fatal("the gun fired nothing")
		}
		off := spot.Subtract(i.rounds[0].Position)
		if gap := off.Subtract(forward.Scale(off.Dot(forward))).Length(); gap > 0.005 {
			t.Errorf("rolled %+.0f°: the burst's line passes %.3f m from the solved aim point", roll, gap)
		}
	}
}

// TestTeamsMissileHold: a teammate the seeker would acquire declines the
// launch — the AIM-9 has no IFF — and the shot comes back once the line
// clears, locked on the enemy.
func TestTeamsMissileHold(t *testing.T) {
	g := New()
	made, _ := g.Create(game.Session{Identifier: "hold", Game: "air", Mode: "teams", Capacity: 16, Seed: 6,
		Parameters: map[string]any{"missiles": true, "weapons": "fox2", "bots": map[string]any{
			"red":  map[string]any{"expert": 1.0, "drone": 1.0},
			"blue": map[string]any{"drone": 1.0},
		}}})
	i := made.(*instance)
	var expert, mate, enemy *craft
	for _, slot := range i.slots() { // levels are created drone-first: find by brain and side, not slot
		a := i.aircraft[slot]
		switch {
		case a.team == "red" && a.brain != nil:
			expert = a
		case a.team == "red":
			mate = a
		default:
			enemy = a
		}
	}
	base := flight.Vec3{X: 0, Y: 4000, Z: 0}
	forward := flight.Vec3{X: 220}
	rig := func(lateral float64) int {
		aloft(expert, base, forward)
		aloft(mate, base.Add(flight.Vec3{X: 800, Z: lateral}), forward)
		aloft(enemy, base.Add(flight.Vec3{X: 1500}), forward) // tailpipe square at the shooter
		b := expert.brain
		b.decided = 1000 // skip decide: the rigged request must survive
		b.loose = true
		before := len(i.flying)
		i.think(expert.player.Slot, expert, 1000)
		if len(i.flying) > before {
			return i.flying[len(i.flying)-1].target
		}
		return -1
	}
	if target := rig(0); target >= 0 {
		t.Fatalf("launched at slot %d through the teammate on the seeker line", target)
	}
	if expert.brain.missiles != 6 { // the full magazine (#253): the assertion is that DECLINING costs nothing
		t.Fatalf("declined launch spent a missile (%d left)", expert.brain.missiles)
	}
	if target := rig(2000); target != enemy.player.Slot {
		t.Fatalf("line clear: locked slot %d, want the enemy %d", target, enemy.player.Slot)
	}
}

// TestTeamsMissileShare: a teammate's missile already chasing the target
// declines a second warshot — one bandit, one missile, while another bandit
// roams — but a bot's own follow-up stays legal and a ballistic missile no
// longer blocks.
func TestTeamsMissileShare(t *testing.T) {
	g := New()
	made, _ := g.Create(game.Session{Identifier: "share", Game: "air", Mode: "teams", Capacity: 16, Seed: 10,
		Parameters: map[string]any{"missiles": true, "weapons": "fox2", "bots": map[string]any{
			"red":  map[string]any{"expert": 2.0},
			"blue": map[string]any{"drone": 1.0},
		}}})
	i := made.(*instance)
	lead, wing, enemy := i.aircraft[98], i.aircraft[99], i.aircraft[97]
	base := flight.Vec3{X: 0, Y: 4000, Z: 0}
	forward := flight.Vec3{X: 220}
	rig := func(chasing *missile) int {
		if chasing != nil {
			i.flying = []*missile{chasing}
		} else {
			i.flying = nil
		}
		aloft(wing, base, forward)
		aloft(lead, base.Add(flight.Vec3{Z: 800}), forward)
		aloft(enemy, base.Add(flight.Vec3{X: 1500}), forward)
		b := wing.brain
		b.decided = 2000 // skip decide: the rigged request must survive
		b.loose = true
		b.missiles = 2
		before := len(i.flying)
		i.think(wing.player.Slot, wing, 2000)
		if len(i.flying) > before {
			return i.flying[len(i.flying)-1].target
		}
		return -1
	}
	mates := &missile{shooter: lead.player.Slot, target: enemy.player.Slot, number: 5, life: 10,
		position: base.Add(flight.Vec3{X: 800, Z: 700}), velocity: flight.Vec3{X: 500}}
	if target := rig(mates); target >= 0 {
		t.Fatalf("launched at %d with the lead's missile already chasing it", target)
	}
	mates.loose = true
	if target := rig(mates); target != enemy.player.Slot {
		t.Fatalf("the lead's missile went ballistic but the wing still held (locked %d)", target)
	}
	own := &missile{shooter: wing.player.Slot, target: enemy.player.Slot, number: 6, life: 10,
		position: base.Add(flight.Vec3{X: 800}), velocity: flight.Vec3{X: 500}}
	if target := rig(own); target != enemy.player.Slot {
		t.Fatalf("own follow-up shot held (locked %d) — shoot-shoot-look is doctrine", target)
	}
}

// TestBotWounded: a visibly hurt contact — fire, fuel, missing structure —
// pulls target priority over a nearer, healthy one.
func TestBotWounded(t *testing.T) {
	i, expert, mate, blue1, blue2 := teams(t)
	base := flight.Vec3{X: 0, Y: 4000, Z: 0}
	for tick := uint64(0); tick < 90; tick++ {
		aloft(expert, base, flight.Vec3{X: 220})
		aloft(mate, base.Add(flight.Vec3{Z: -9000}), flight.Vec3{X: 220})         // far out of the sandwich geometry
		aloft(blue1, base.Add(flight.Vec3{X: 2000}), flight.Vec3{X: 220})         // nearer, healthy
		aloft(blue2, base.Add(flight.Vec3{X: 2600, Z: 400}), flight.Vec3{X: 220}) // farther, burning
		blue2.condition.Burning = true                                            // Advance runs the fuse: keep the fire lit for the rig
		blue2.condition.Fuse = 30
		i.Step(tick, nil)
	}
	if expert.brain.target != blue2.player.Slot {
		t.Fatalf("expert targets %d, want the burning bird %d", expert.brain.target, blue2.player.Slot)
	}
}

// TestTeamsCalls: a bot teammate warns a human with BREAK toward the attack
// side, announces ENGAGED when committing onto the human's attacker, rate-
// limits the radio, and says nothing when the victim is another bot.
func TestTeamsCalls(t *testing.T) {
	g := New()
	made, _ := g.Create(game.Session{Identifier: "calls", Game: "air", Mode: "teams", Capacity: 16, Seed: 5,
		Parameters: map[string]any{"bots": map[string]any{
			"red":  map[string]any{"expert": 1.0},
			"blue": map[string]any{"drone": 1.0},
		}}})
	i := made.(*instance)
	i.Join(game.Player{Name: "human", Slot: 0, Team: "red"})
	human, expert, drone := i.aircraft[0], i.aircraft[99], i.aircraft[98]
	base := flight.Vec3{X: 0, Y: 4000, Z: 0}
	for tick := uint64(0); tick < 600; tick++ {
		aloft(human, base, flight.Vec3{X: 220})
		aloft(expert, base.Add(flight.Vec3{X: -3000, Z: 1500}), flight.Vec3{X: 220}) // trailing the fight: the attacker sits ahead of his nose, not in the blind wedge
		aloft(drone, base.Add(flight.Vec3{X: -1200, Z: 300}), flight.Vec3{X: 240})   // saddled behind the human's right rear quarter, nose on
		i.Step(tick, nil)
	}
	breaks, engaged := 0, 0
	for _, e := range i.events {
		if e["kind"] != "call" {
			continue
		}
		if e["call"] == "break" {
			breaks++
			if e["target"] != 0 || e["direction"] != "right" {
				t.Fatalf("break call %v, want target 0 direction right", e)
			}
		}
		if e["call"] == "engaged" {
			engaged++
		}
	}
	if breaks == 0 || engaged == 0 {
		t.Fatalf("%d break and %d engaged calls, want both", breaks, engaged)
	}
	if breaks > 3 {
		t.Fatalf("%d break calls in ten seconds: the radio is a chat storm", breaks)
	}

	// A bot victim earns no radio: the calls exist for the human's cockpit.
	quiet, aceq, mateq, blue1, _ := teams(t)
	for tick := uint64(0); tick < 300; tick++ {
		aloft(aceq, base, flight.Vec3{X: 220})
		aloft(mateq, base.Add(flight.Vec3{X: 3800, Z: 600}), flight.Vec3{X: 220})
		aloft(blue1, base.Add(flight.Vec3{X: 2600, Z: 500}), flight.Vec3{X: 240}) // running in on the bot mate from behind
		quiet.Step(tick, nil)
	}
	for _, e := range quiet.events {
		if e["kind"] == "call" {
			t.Fatalf("call %v for a bot victim", e)
		}
	}
}

// TestTeamsFlavour (#146): the log-tier radio. TALLY when the wing's own
// eyes replace the lead's radio picture (once per bandit per life), and a
// rejoin call when the wing returns to the spread after the fight — both
// only when a human teammate exists to hear them.
func TestTeamsFlavour(t *testing.T) {
	g := New()
	made, _ := g.Create(game.Session{Identifier: "flavour", Game: "air", Mode: "teams", Capacity: 16, Seed: 11,
		Parameters: map[string]any{"tod": "night", "bots": map[string]any{
			"red":  map[string]any{"intermediate": 2.0},
			"blue": map[string]any{"drone": 1.0},
		}}})
	i := made.(*instance)
	i.Join(game.Player{Name: "human", Slot: 0, Team: "red"})
	lead, wing, enemy := i.aircraft[98], i.aircraft[99], i.aircraft[97]
	base := flight.Vec3{X: 0, Y: 4000, Z: 0}
	calls := map[string]int{}
	drain := func() {
		for _, e := range i.events {
			if e["kind"] == "call" {
				calls[e["call"].(string)]++
			}
		}
		i.events = nil
	}
	pin := func(span float64) {
		aloft(wing, base, flight.Vec3{X: 220})
		aloft(lead, base.Add(flight.Vec3{Z: 1500}), flight.Vec3{X: 220})
		aloft(enemy, base.Add(flight.Vec3{Z: span}), flight.Vec3{X: 220})
	}
	for tick := uint64(0); tick < 90; tick++ { // the lead sees at 5.5 km (night eyes reach 6), the wing at 7 cannot: the radio call
		pin(7000)
		if seen, found := lead.brain.known[enemy.player.Slot]; found && seen.painted == 0 {
			seen.painted = tick + 1 // as if the lead's radar had painted him: his look, not the wing's
		}
		i.Step(tick, nil)
	}
	drain()
	if wing.brain.target != enemy.player.Slot || !wing.brain.known[enemy.player.Slot].heard {
		t.Fatal("the wing is not fighting off the radio picture")
	}
	if lead.brain.known[enemy.player.Slot].painted == 0 || wing.brain.known[enemy.player.Slot].painted != 0 {
		t.Error("the radio call carried the lead's radar look into the wing's picture: a search-track shot needs the wing's own radar")
	}
	if calls["tally"] != 0 {
		t.Fatal("TALLY before the wing's own eyes had the contact")
	}
	for tick := uint64(90); tick < 480; tick++ { // the bandit crosses into the wing's own view: TALLY, once
		pin(3000)
		i.Step(tick, nil)
	}
	drain()
	if calls["tally"] != 1 {
		t.Fatalf("%d TALLY calls, want exactly one", calls["tally"])
	}
	delete(i.aircraft, enemy.player.Slot) // fight over (a merely-dead bot respawns in five seconds): the wing re-forms on the lead and says so
	for tick := uint64(480); tick < 600; tick++ {
		aloft(wing, base, flight.Vec3{X: 220})
		aloft(lead, base.Add(flight.Vec3{Z: 1500}), flight.Vec3{X: 220})
		i.Step(tick, nil)
	}
	drain()
	if calls["rejoin"] != 1 || wing.brain.mode != "form" {
		t.Fatalf("rejoin %d in mode %q, want one call from the spread", calls["rejoin"], wing.brain.mode)
	}
}

// wounded builds the expert-vs-drone pair used by the wounded-flying tests.
func wounded(t *testing.T, seed uint64) (*instance, *craft, *craft) {
	t.Helper()
	// A TEAMS session: the mode ladder these probes pin is the section doctrine;
	// teamless fights belong to the duel arbiter (duel.go).
	g := New()
	made, _ := g.Create(game.Session{Identifier: "wounded", Game: "air", Mode: "teams", Capacity: 16, Seed: seed,
		Parameters: map[string]any{"bots": map[string]any{"red": map[string]any{"expert": 1.0}, "blue": map[string]any{"drone": 1.0}}}})
	i := made.(*instance)
	var expert, foe *craft
	for _, slot := range i.slots() {
		if c := i.aircraft[slot]; c != nil && c.brain != nil {
			expert = c
		} else if c != nil {
			foe = c
		}
	}
	if expert == nil || foe == nil {
		t.Fatal("the teams roster is missing a side")
	}
	return i, expert, foe
}

// TestBotFireDrill: an engine fire pulls the lever to idle (battle.Advance
// starves fires below 0.1 throttle), and once it burns out the power returns.
func TestBotFireDrill(t *testing.T) {
	i, expert, _ := wounded(t, 5)
	expert.condition.Fire[0] = 0.5
	drilled, recovered := false, false
	for tick := uint64(0); tick < 60*20; tick++ {
		i.Step(tick, nil)
		if expert.condition.Fire[0] > 0 && expert.latest.Throttle == 0 && expert.latest.Reheat == 0 {
			drilled = true
		}
		if drilled && expert.condition.Fire[0] <= 0 && expert.latest.Throttle > 0 {
			recovered = true
			break
		}
	}
	if !drilled {
		t.Fatal("the burning expert never chopped the throttle")
	}
	if !recovered {
		t.Fatal("the fire never starved out (or the power never came back)")
	}
}

// TestBotLimp: with the thrust gone the fight is over — the bot goes to
// "limp" and opens the range instead of continuing the engagement.
func TestBotLimp(t *testing.T) {
	i, expert, foe := wounded(t, 6)
	// The foe crossing 1.5 km ahead, well inside visual range.
	s := &expert.model.State
	ahead := s.Attitude.Rotate(flight.Vec3{X: 1})
	foe.model.State.Position = s.Position.Add(ahead.Scale(1500))
	foe.model.State.Velocity = s.Attitude.Rotate(flight.Vec3{X: 30, Z: 200})
	expert.model.State.Damage.Engine[0] = 1
	expert.model.State.Damage.Engine[1] = 1
	limped := false
	for tick := uint64(0); tick < 60*6; tick++ {
		i.Step(tick, nil)
		if expert.brain.mode == "limp" {
			limped = true
		}
	}
	if !limped {
		t.Fatal("thrust gone and the expert never went to limp")
	}
}

// TestBotWingCap: shed structure caps the commanded g at 4.5 — the wounded
// wing no longer carries the limiter's margin.
func TestBotWingCap(t *testing.T) {
	i, expert, foe := wounded(t, 7)
	s := &expert.model.State
	ahead := s.Attitude.Rotate(flight.Vec3{X: 1})
	foe.model.State.Position = s.Position.Add(ahead.Scale(1200))
	expert.model.State.Damage.Loss = 200
	for tick := uint64(0); tick < 60; tick++ {
		i.Step(tick, nil)
	}
	if expert.brain.g > 4.5 {
		t.Fatalf("shed structure but the brain still commands %.1f g", expert.brain.g)
	}
}

// TestBotDrag: defensive at mush speed, the tiered brain unloads AWAY (drag)
// instead of offering a hopeless slow break.
func TestBotDrag(t *testing.T) {
	i, expert, foe := wounded(t, 8)
	place := func() {
		s := &expert.model.State
		behind := s.Attitude.Rotate(flight.Vec3{X: -1})
		lift := s.Attitude.Rotate(flight.Vec3{Y: 1})
		foe.model.State.Position = s.Position.Add(behind.Scale(1100)).Add(lift.Scale(420)) // high enough to clear the blind wedge at this range
		to, _ := i.bearing(foe.model.State.Position, s.Position)
		foe.model.State.Velocity = to.Scale(250) // nose on, closing
		foe.model.State.Attitude = flight.Look(to)
	}
	dragged := false
	for tick := uint64(0); tick < 60*8; tick++ {
		place()
		s := &expert.model.State
		if speed := equivalent(expert.model); speed > 0.66*corner(expert.model) {
			wind := flight.Wind(s.Position, s.Time, expert.model.Environment)
			s.Velocity = s.Velocity.Subtract(wind).Scale(0.6 * corner(expert.model) / speed).Add(wind) // hold him spent, through the air: the burner would rebuild through the gate mid-test
		}
		i.Step(tick, nil)
		if expert.brain.mode == "drag" {
			dragged = true
			break
		}
	}
	if !dragged {
		t.Fatal("spent and saddled, but the expert never dragged")
	}
}

// TestBotSpiral: saddled from behind but not yet shot at, with altitude in
// the bank — the brain flies the defensive spiral.
func TestBotSpiral(t *testing.T) {
	i, expert, foe := wounded(t, 9)
	place := func() {
		s := &expert.model.State
		if s.Position.Y < 3000 {
			s.Position.Y = 3500
		}
		behind := s.Attitude.Rotate(flight.Vec3{X: -1})
		lift := s.Attitude.Rotate(flight.Vec3{Y: 1})
		side := s.Attitude.Rotate(flight.Vec3{Z: 1})
		foe.model.State.Position = s.Position.Add(behind.Scale(900)).Add(lift.Scale(280))
		to, _ := i.bearing(foe.model.State.Position, s.Position)
		off := to.Add(side.Scale(0.22)).Normalize() // ~12 degrees off my tail: established, NOT pointed
		foe.model.State.Velocity = off.Scale(240)
		foe.model.State.Attitude = flight.Look(off)
	}
	spiralled := false
	for tick := uint64(0); tick < 60*8; tick++ {
		place()
		i.Step(tick, nil)
		if expert.brain.mode == "spiral" {
			spiralled = true
			break
		}
	}
	if !spiralled {
		t.Fatal("saddled with altitude in the bank, but the expert never spiralled")
	}
}

// TestBandit: the SP joust harness — the bandit chases a mirrored straight
// flier, closes, and eventually pulls the trigger; nothing crashes into the sea.
// Four minutes of flight; -short flies the first merge, which the closing
// needs, and leaves the mushing count to the full suite (make test).
func TestBandit(t *testing.T) {
	ticks := 60 * 240
	if testing.Short() {
		ticks = 60 * 30
	}
	b := NewBandit("expert", 9, "", false, false, "", 0, false) // guns-only, like the client joust
	spawn := flight.New(aircraft.Get("fa18c"), flight.Environment{Frame: scene, Chart: scene, Seed: 9}, flight.World{Sea: sea})
	spawn.State.Position = flight.Vec3{X: 2778, Y: altitude}
	spawn.State.Velocity = flight.Vec3{X: -220}
	spawn.State.Attitude = flight.Look(flight.Vec3{X: -1})
	words := make([]float64, flight.Size)
	spawn.State.Encode(words)
	b.place(words)

	// The player: straight and level away from the bandit — a towed target.
	player := flight.New(aircraft.Get("fa18c"), flight.Environment{Frame: scene, Chart: scene, Seed: 9}, flight.World{Sea: sea})
	player.State.Position = flight.Vec3{X: -2778, Y: altitude}
	player.State.Velocity = flight.Vec3{X: 170}
	player.State.Attitude = flight.Look(flight.Vec3{X: 1})
	// Wiring invariants, not a lethality lottery: the bandit pursues (gets
	// close), survives (sea, mush-lock), and the mirror/step plumbing holds.
	closest, slowest := math.MaxFloat64, 0.0
	for tick := 0; tick < ticks; tick++ {
		tow(player, flight.Inputs{Throttle: 0.45})
		player.State.Encode(words)
		b.Mirror(words, false, true, false)
		b.Step()
		if b.State().Position.Y < 100 {
			t.Fatalf("tick %d: the bandit is in the sea", tick)
		}
		if d := b.State().Position.Subtract(player.State.Position).Length(); d < closest {
			closest = d
		}
		if tick > 60*30 { // past the first merge: count time spent mushing
			if v := b.State().Velocity.Length(); v < 100 {
				slowest++
			}
		}
	}
	if closest > 1200 {
		t.Fatalf("the bandit never pursued: closest approach %.0f m", closest)
	}
	if slowest > 60*100 {
		t.Fatalf("the bandit spent %.0f s mushing below 100 m/s", slowest/60)
	}
}

// missileRange builds a two-craft arena for direct missile physics tests:
// the shooter at slot 0, the target at slot 1, one missile in flight.
func missileRange(t *testing.T, position, velocity flight.Vec3) (*instance, *craft, *missile) {
	t.Helper()
	g := New()
	made, err := g.Create(game.Session{Identifier: "range", Game: "air", Mode: "furball", Capacity: 16, Seed: 3,
		Parameters: map[string]any{"missiles": true}})
	if err != nil {
		t.Fatal(err)
	}
	i := made.(*instance)
	for slot := 0; slot < 2; slot++ {
		if _, err := i.Join(game.Player{Name: "p", Slot: slot}); err != nil {
			t.Fatal(err)
		}
	}
	target := i.aircraft[1]
	target.model.State.Position = position
	target.model.State.Velocity = velocity
	target.model.State.Attitude = flight.Look(velocity.Normalize())
	shooter := i.aircraft[0]
	shooter.model.State.Position = flight.Vec3{Y: 3000}
	shooter.model.State.Velocity = flight.Vec3{X: 250}
	shooter.model.State.Attitude = flight.Look(flight.Vec3{X: 1})
	i.launched++
	sight, _ := i.bearing(shooter.model.State.Position, position)
	m := &missile{shooter: 0, target: 1, position: shooter.model.State.Position, life: missile_life,
		velocity: flight.Vec3{X: 280}, burn: missile_boost, sight: sight, number: i.launched}
	i.flying = append(i.flying, m)
	return i, target, m
}

// fly advances only the missile world; the target flies a straight line.
func fly(i *instance, target *craft, seconds float64) int {
	dt := 1.0 / 60
	ticks := int(seconds * 60)
	for tick := 0; tick < ticks; tick++ {
		target.model.State.Position = target.model.State.Position.Add(target.model.State.Velocity.Scale(dt))
		i.pursue(dt, uint64(tick))
		if len(i.flying) == 0 {
			return tick
		}
	}
	return ticks
}

// TestMissileBoost: the motor accelerates hard for three seconds, then the
// coast bleeds against drag — no more constant-speed darts.
func TestMissileBoost(t *testing.T) {
	i, target, m := missileRange(t, flight.Vec3{X: 12000, Y: 3000}, flight.Vec3{X: 250})
	fly(i, target, 2.9)
	peak := m.velocity.Length()
	if peak < 900 {
		t.Fatalf("end of boost at %.0f m/s: the motor is weak", peak)
	}
	fly(i, target, 8)
	if len(i.flying) > 0 && m.velocity.Length() > peak-150 {
		t.Fatalf("eight seconds of coast barely bled (%.0f -> %.0f)", peak, m.velocity.Length())
	}
}

// TestMissilePn: proportional navigation intercepts a CROSSING target — the
// geometry pure pursuit chronically loses.
func TestMissilePn(t *testing.T) {
	i, target, _ := missileRange(t, flight.Vec3{X: 2500, Y: 3000, Z: -1200}, flight.Vec3{Z: 240})
	before := target.deaths
	fly(i, target, 12)
	if target.deaths == before && target.condition.Damager != 0 {
		t.Fatal("the crossing target was never engaged")
	}
	if target.condition.Damager != 0 {
		t.Fatal("PN never brought the warhead to the crossing target")
	}
}

// aim places a target span metres away, off radians off the shooter's nose,
// flying aspect radians away from straight-away — aspect 0 is a pure tail
// chase, pi/2 a square beam. The shooter is at the origin on +X in
// missileRange, so the polar form is the readable one for a launch geometry.
func aim(span, off, aspect, speed float64) (flight.Vec3, flight.Vec3) {
	place := flight.Vec3{X: span * math.Cos(off), Y: 3000, Z: span * math.Sin(off)}
	return place, flight.Vec3{X: speed * math.Cos(off+aspect), Z: speed * math.Sin(off+aspect)}
}

// TestMissileTrack: a close crossing target saturates the seeker's 20°/s
// track ceiling — the lock breaks, the round goes ballistic, and the fuse
// stays live for the pass.
//
// This was called TestMissileGimbal and fired at 1,401 m. It never tested the
// gimbal: measured at its own break the cone read 0.9766 against its 0.766
// limit, so the gate that actually fired was the track ceiling, and the test
// would have stayed green through any change to the cone it was named for.
// The gate is asserted explicitly below so it cannot drift again. The gimbal's
// real work is the post-seduction re-acquisition check in pursue(), which is
// where a lock genuinely falls out of the cone.
func TestMissileTrack(t *testing.T) {
	frames, m, closest := seek(t, 552, 12*math.Pi/180, 45*math.Pi/180, 200, 0)
	at, gate := broke(frames)
	if !m.loose {
		t.Fatal("a 45° crosser at 552 m should saturate the 20°/s track ceiling")
	}
	// The gate is named, not assumed. Asserting only "the lock broke" is what
	// let the old test drift: it read as a gimbal test for months while the
	// track ceiling did all the work.
	if gate != "track" {
		t.Fatalf("the lock broke on the %s gate, not the track ceiling: cone %.4f (limit %.4f), rate %.4f (limit %.2f)",
			gate, at.cone, missile_gimbal, at.rate, missile_track)
	}
	if closest < missile_fuse {
		t.Fatalf("a round loose at %.0f m should not have arrived, closest %.1f m", at.span, closest)
	}
}

// TestMissileSight: the round's boresight reference is taken from where the
// ROUND is, not where the jet is. launch() places the missile 3 m ahead of the
// aircraft but used to seed m.sight from the aircraft's own position, and now
// that the track rate is judged from the first frame (#207) that 3 m reads as
// a slew the seeker never made.
func TestMissileSight(t *testing.T) {
	// OFF the nose on purpose: 3 m along a boresight that already points at the
	// target is 3 m of pure range and no angle at all, so a dead-ahead target
	// cannot tell the two reference points apart.
	place, velocity := aim(600, 25*math.Pi/180, 0, 200)
	i, _, _ := missileRange(t, place, velocity)
	i.flying = i.flying[:0] // drop missileRange's hand-built round; this tests launch()
	shooter := i.aircraft[0]
	if !i.launch(0, shooter, false) {
		t.Fatal("the shooter could not acquire a target dead ahead at 900 m")
	}
	m := i.flying[len(i.flying)-1]
	want, _ := i.bearing(m.position, i.aircraft[m.target].model.State.Position)
	if off := math.Acos(clamp(m.sight.Dot(want), -1, 1)) * 180 / math.Pi; off > 0.01 {
		t.Errorf("the launch sight is %.3f° off the round's own bearing — it was referenced from the jet, not the round", off)
	}
}

// TestMissileUncooled: a pilot's heater fired with the IR COOL switch at OFF
// (#141) leaves unguided, though the cooled seeker has the same target dead
// ahead; the round is still spent and flies.
func TestMissileUncooled(t *testing.T) {
	place, velocity := aim(600, 0, 0, 200)
	i, _, _ := missileRange(t, place, velocity)
	i.flying = i.flying[:0]
	shooter := i.aircraft[0]
	if !i.launch(0, shooter, false) || i.flying[len(i.flying)-1].target < 0 {
		t.Fatal("the cooled seeker should have the target dead ahead at 900 m")
	}
	if !i.launch(0, shooter, true) {
		t.Fatal("an uncooled seeker should still let the round go")
	}
	if m := i.flying[len(i.flying)-1]; m.target != -1 {
		t.Errorf("an uncooled round went after slot %d: it should leave unguided", m.target)
	}
}

// TestMissileUncooledInput: the pilot's IR COOL switch reaches the launch through
// the sample (#141) - the same shot fired at OFF leaves unguided, at NORM it
// goes after the jet chased.
func TestMissileUncooledInput(t *testing.T) {
	for _, uncooled := range []bool{false, true} {
		i := build(t, "furball", map[string]any{"missiles": true}, 2)
		chase(i, 0, 1, 700)
		i.Step(0, map[int][]game.Input{0: {{Sequence: 1, Data: map[string]any{"throttle": 0.85, "missile": true, "uncooled": uncooled}}}})
		if len(i.flying) == 0 {
			t.Fatalf("uncooled %v: the missile never launched", uncooled)
		}
		if got := i.flying[len(i.flying)-1].target; (got == -1) != uncooled {
			t.Errorf("uncooled %v: the round went after slot %d", uncooled, got)
		}
	}
}

// TestMissileCoast is #207's gate. The seeker and the fins work from
// separation; only the FUSE waits for missile_arm. Gating the whole guidance
// block on missile_arm left the round flying straight for 0.6 s while the
// line-of-sight rate went un-nulled — and because that rate goes as crossing
// speed over range, closing AMPLIFIED it (measured 1.7x-4.5x, worst at the
// shortest ranges). The first frame the seeker was allowed to look it was
// judged on the amplified value and broke the lock. Every one of nine rounds
// in a twelve-minute joust broke at exactly 0.6 s, none fused, and the
// accepted envelope at 552 m had collapsed to 12.5° of aspect.
//
// The battery could not see it: every other shot here is fired at 1,401 m or
// beyond, where the launch rate is a third of the ceiling and 0.6 s of coast
// cannot amplify it past.
func TestMissileCoast(t *testing.T) {
	place, velocity := aim(700, 10*math.Pi/180, 45*math.Pi/180, 200)
	i, target, m := missileRange(t, place, velocity)
	fly(i, target, 10)
	if m.loose {
		t.Fatalf("the lock broke at %.2f s on a 45° crosser at 700 m — guidance is not running from separation", m.flew)
	}
	if target.condition.Damager != 0 {
		t.Fatal("the round held its lock all the way and still did not arrive")
	}
}

// TestMissileArm: inside the arming time there is no fuse — a point-blank
// launch flies through.
func TestMissileArm(t *testing.T) {
	i, target, _ := missileRange(t, flight.Vec3{X: 180, Y: 3000}, flight.Vec3{X: 250})
	dt := 1.0 / 60
	for tick := 0; tick < 30; tick++ { // half a second: inside missile_arm
		target.model.State.Position = target.model.State.Position.Add(target.model.State.Velocity.Scale(dt))
		i.pursue(dt, uint64(tick))
	}
	if target.condition.Damager == 0 && target.deaths > 0 {
		t.Fatal("the fuse fired inside the arming time")
	}
	if target.condition.Damaged == 0 && target.deaths > 0 {
		t.Fatal("armed too early")
	}
}

// TestMissileEnergy: a stern shot at the edge on a fleeing afterburning
// target dies of energy, not of luck.
func TestMissileEnergy(t *testing.T) {
	i, target, _ := missileRange(t, flight.Vec3{X: 4800, Y: 3000}, flight.Vec3{X: 320})
	survived := fly(i, target, float64(missile_life))
	if target.condition.Damager == 0 && target.deaths > 0 {
		t.Fatal("the runner should outlast this shot")
	}
	if survived == int(missile_life)*60 && len(i.flying) > 0 {
		t.Fatal("the missile never expired")
	}
}

// TestFuelBurn: the F404-402 calibration — both engines at full military
// burn ~2.2 kg/s, in full reheat ~7.8 kg/s (sea level, mid subsonic). A
// 3,000 kg load is minutes of burner, not a free button.
func TestFuelBurn(t *testing.T) {
	rate := func(reheat float64) float64 {
		m := flight.New(aircraft.Get("fa18c"), flight.Environment{Frame: scene, Chart: scene, Seed: 1}, flight.World{Sea: sea})
		m.State.Position = flight.Vec3{Y: 300}
		m.State.Velocity = flight.Vec3{X: 180}
		m.State.Attitude = flight.Look(flight.Vec3{X: 1})
		m.State.Engine[0] = flight.EngineState{Spool: 1, Reheat: reheat}
		m.State.Engine[1] = flight.EngineState{Spool: 1, Reheat: reheat}
		start := m.State.Fuel
		for tick := 0; tick < 240*10; tick++ {
			m.Step(flight.Inputs{Throttle: 1, Reheat: reheat})
		}
		return (start - m.State.Fuel) / 10
	}
	if mil := rate(0); mil < 1.7 || mil > 2.9 {
		t.Fatalf("military burn %.2f kg/s: expected ~2.2", mil)
	}
	if wet := rate(1); wet < 6.0 || wet > 9.5 {
		t.Fatalf("full reheat burn %.2f kg/s: expected ~7.8", wet)
	}
}

// TestAirRespawn: open mode respawns after the pause.
func TestAirRespawn(t *testing.T) {
	i := build(t, "furball", nil, 2)
	i.kill(1, 0)
	if done, _ := i.Finished(); done {
		t.Fatal("open match finished on a kill")
	}
	for tick := 0; tick < 60*6; tick++ {
		i.Step(0, nil)
	}
	if !i.aircraft[1].alive {
		t.Fatal("no respawn in open mode")
	}
}

// TestMissiles: the rule gates launches; an allowed missile tracks and kills.
func TestMissiles(t *testing.T) {
	denied := build(t, "furball", nil, 2)
	place(denied, 0, 1, 2000)
	fire(denied, 0, map[string]any{"missile": true})
	if len(denied.flying) != 0 {
		t.Fatal("missile launched despite the guns-only rule")
	}

	allowed := build(t, "furball", map[string]any{"missiles": true}, 2)
	chase(allowed, 0, 1, 2000)
	fire(allowed, 0, map[string]any{"missile": true})
	if len(allowed.flying) != 1 {
		t.Fatal("missile did not launch")
	}
	if m := allowed.flying[0]; m.launcher != allowed.aircraft[0] || m.deaths != allowed.aircraft[0].deaths {
		t.Error("the heater does not name the jet and the life that fired it, as an AIM-120 does: its dart would read as a stray")
	}
	for tick := 0; tick < 60*12; tick++ {
		allowed.Step(uint64(tick), nil)
		// (no per-tick re-pin: teleporting the target reads as impossible LOS
		// motion and the seeker's track-rate ceiling correctly breaks lock)
		if !allowed.aircraft[1].alive {
			return // killed outright by the warhead
		}
		damage := &allowed.aircraft[1].model.State.Damage
		if damage.Engine[0]+damage.Engine[1] > 0.3 || total(damage.Element) > 0.5 || damage.Leak > 0.2 {
			return // fringe burst: fragment damage counts as a score
		}
	}
	t.Fatal("missile neither killed nor damaged the target")
}

// TestDecoy: flares decoy with aspect-graded probability, judged once per
// flare window per missile. A salvo against a flaring target must lose
// SOME missiles to decoys and (with these seeds) keep some — the graded
// model, not a coin fixed for the whole salvo.
func TestDecoy(t *testing.T) {
	i := build(t, "furball", map[string]any{"missiles": true}, 2)
	// Stage the salvo DIRECTLY (the bots' launch path): the input path now
	// enforces the human magazine and launch spacing, and this test's subject
	// is the decoy model, not input discipline.
	for n := 0; n < 6; n++ {
		place(i, 0, 1, 3000)
		if !i.launch(0, i.aircraft[0], false) {
			t.Fatal("launch declined")
		}
	}
	if len(i.flying) != 6 {
		t.Fatalf("expected 6 missiles, got %d", len(i.flying))
	}
	place(i, 0, 1, 3000)
	// A decoyed missile is no longer removed — it is SEDUCED: it chases the
	// falling flare. Count seductions across a few flare windows.
	seduced := map[uint64]bool{}
	tick := uint64(1)
	for round := 0; round < 5; round++ {
		fire(i, 1, map[string]any{"flare": true})
		for step := 0; step < 60; step++ {
			i.Step(tick, nil)
			tick++
			for _, m := range i.flying {
				if m.blind > 0 {
					seduced[m.number] = true
				}
			}
		}
	}
	if len(seduced) == 0 {
		t.Fatal("five flares and no missile was ever seduced")
	}
	if len(seduced) >= 6 {
		t.Fatal("every missile seduced: rear-aspect flares against the 9M should not be certain")
	}
}

// decoyed stages a 9M on its last moment on a burnt-out flare at lure, the
// target placed and flying as given, on a tick on which its second look comes
// up good. The jets have not yet stepped.
func decoyed(t *testing.T, place, velocity, lure flight.Vec3) (*instance, *craft, *missile, uint64) {
	t.Helper()
	i, target, m := missileRange(t, place, velocity)
	target.flared = 1e9
	target.condition.Damager = -1
	m.blind, m.lure, m.window = 0.5/60, lure, false
	m.sight, _ = i.bearing(m.position, lure)
	tick := uint64(600)
	for battle.Roll(i.environment.Seed, m.number, tick, 53) >= flare_reject {
		tick++
	}
	return i, target, m, tick
}

// TestDecoySecondLookHolds: a seeker coming off a burnt-out flare that finds
// the jet again inside its gimbal holds him from that tick and flies on to the
// fuse. The swap from the flare to him is not a turn of the sight line.
func TestDecoySecondLookHolds(t *testing.T) {
	i, target, m, tick := decoyed(t, flight.Vec3{X: 1500, Y: 3000, Z: 150}, flight.Vec3{X: 200}, flight.Vec3{X: 1100, Y: 2850, Z: -100})
	dt := 1.0 / 60
	for step := uint64(0); step < 15*60 && len(i.flying) > 0; step++ {
		target.model.State.Position = target.model.State.Position.Add(target.model.State.Velocity.Scale(dt))
		i.pursue(dt, tick+step)
		if step == 0 && m.rejected == 0 {
			t.Fatal("the second look did not take him back")
		}
		if len(i.flying) > 0 && m.loose {
			t.Fatalf("the seeker took him back and lost him %.2f s later", float64(step)*dt)
		}
	}
	if target.condition.Damager != 0 {
		t.Fatal("the round held him and never arrived")
	}
}

// TestDecoySecondLookGivesUp: a coasting round that takes back a jet it can
// no longer catch gives up on that tick, as one that had tracked him all along
// does. Giving up ends its guidance, not its flight: it coasts on to its
// self-destruct (#302).
func TestDecoySecondLookGivesUp(t *testing.T) {
	dt := 1.0 / 60
	for _, decoy := range []bool{false, true} {
		i, target, m, tick := decoyed(t, flight.Vec3{X: 800, Y: 3000}, flight.Vec3{X: 200}, flight.Vec3{X: 600, Y: 2900, Z: -80})
		clock := float64(tick) / 60
		target.model.State.Velocity = flight.Vec3{X: 200}.Add(flight.Wind(target.model.State.Position, clock, i.environment))
		m.velocity = flight.Vec3{X: 225}.Add(flight.Wind(m.position, clock, i.environment))
		m.burn, m.flew = 0, 2
		if !decoy {
			m.blind = 0
			m.sight, _ = i.bearing(m.position, target.model.State.Position)
		}
		target.model.State.Position = target.model.State.Position.Add(target.model.State.Velocity.Scale(dt))
		i.pursue(dt, tick)
		if decoy && m.rejected == 0 {
			t.Fatal("the second look did not take him back")
		}
		if m.life > 0 {
			t.Errorf("a coasting round only 25 m/s faster than the jet it has (decoyed first %v) guided on", decoy)
		}
		if len(i.flying) != 1 {
			t.Errorf("the round that gave up (decoyed first %v) vanished in the air", decoy)
		}
		i.Close()
	}
}

// TestSnapshotFullNearSet: the sticky near set admits ranks 0..near-1 and
// retains members out to depart, so with 21..24 other aircraft it can hold
// EVERY one of them and leave no far tail to rotate through. The rotation
// window must survive that. Without the guard 22 aircraft panic by the fourth
// tick, so -short flies half a second of the four seconds.
func TestSnapshotFullNearSet(t *testing.T) {
	ticks := uint64(240)
	if testing.Short() {
		ticks = 30
	}
	for count := near + 2; count <= depart+1; count++ { // 22..25 aircraft: the window where the tail can empty
		i := build(t, "furball", nil, count)
		for tick := uint64(1); tick <= ticks; tick++ {
			i.Step(tick, nil)
			i.Snapshot(tick)
		}
	}
}

// TestSnapshotSize: the per-recipient snapshot datagram must stay under the
// QUIC datagram MTU — the 106-word core once burst it and snapshots vanished
// silently (SendDatagram discards oversized frames). Guard it forever.
func TestSnapshotSize(t *testing.T) {
	// A FULL 100-player match (#81): every recipient's snapshot datagram —
	// shared body + own core + own interest-managed pose blob — must stay
	// under the QUIC datagram MTU with margin. SendDatagram discards
	// oversized frames silently, so this is the one guard that matters.
	i := build(t, "furball", map[string]any{"missiles": true}, 100)
	for tick := uint64(1); tick <= 8; tick++ { // several ticks so the far-tail rotation is exercised
		snapshot := i.Snapshot(tick)
		cores, _ := snapshot["cores"].(map[int]any)
		poses, _ := snapshot["poses"].(map[int]any)
		delete(snapshot, "cores")
		delete(snapshot, "poses")
		for slot := 0; slot < 100; slot++ {
			envelope := map[string]any{"kind": "snapshot", "tick": tick, "acknowledged": uint32(1000)}
			for k, v := range snapshot {
				envelope[k] = v
			}
			envelope["core"] = cores[slot]
			packed, err := cbor.Marshal(envelope)
			if err != nil {
				t.Fatal(err)
			}
			if len(packed) > 1250 {
				t.Fatalf("slot %d snapshot datagram %d bytes (budget 1250)", slot, len(packed))
			}
			flock, _ := poses[slot].(map[string]any)
			second := map[string]any{"kind": "poses", "tick": tick}
			for k, v := range flock {
				second[k] = v
			}
			packed, err = cbor.Marshal(second)
			if err != nil {
				t.Fatal(err)
			}
			if len(packed) > 1250 {
				t.Fatalf("slot %d poses datagram %d bytes (budget 1250)", slot, len(packed))
			}
		}
	}
}

// TestUnpack (#294): a sample's packed controls read into the fields input()
// takes, byte for byte as batch.ts writes them (batch.test.ts packs the same
// sample to the same record); a record of another size holds nothing, and a
// map that carries no record is read as it stands.
func TestUnpack(t *testing.T) {
	golden, err := hex.DecodeString("000000000000d0bf000000000000e03f000000000000c03f000000000000e83f000000000000f03f000000000000e03f000000000000f03f000000000000f0bf0000000000787040ff0101020701008809")
	if err != nil || len(golden) != record {
		t.Fatalf("the golden record is %d bytes, want %d (%v)", len(golden), record, err)
	}
	data := unpack(map[string]any{"sequence": uint64(9), "steps": uint64(4), "controls": golden, "watched": uint64(3)})
	in := input(data)
	want := flight.Inputs{Pitch: -0.25, Roll: 0.5, Yaw: 0.125, Throttle: 0.75, Speedbrake: 1, Reheat: 0.5, Trim: 1, Lean: -1, Held: 263.5,
		Transfer: [2]int{-1, 1}, Steering: 1, Flap: 2, Track: 8, Brake: true, Fire: true, Radar: true, Visual: true, Extinguish: true, Sequence: 9}
	if in != want {
		t.Fatalf("the golden record reads\n%+v\nwant\n%+v", in, want)
	}
	if watching(data, 0) != 4 || data["steps"] != uint64(4) {
		t.Fatalf("the sample's own keys did not survive the unpack: %+v", data)
	}
	for k, name := range switches { // each switch its own bit
		bits := make([]byte, record)
		binary.LittleEndian.PutUint32(bits[8*len(axes)+5:], 1<<k)
		bits[8*len(axes)+4] = 0xff // no TWS shot
		got := unpack(map[string]any{"controls": bits})
		for _, other := range switches {
			if on, _ := got[other].(bool); on != (other == name) {
				t.Fatalf("bit %d set %q to %v", k, other, on)
			}
		}
	}
	nan := append([]byte(nil), golden...)
	binary.LittleEndian.PutUint64(nan, math.Float64bits(math.NaN()))
	if in := input(unpack(map[string]any{"controls": nan})); in.Pitch != 0 || in.Throttle != 0.75 {
		t.Fatalf("a NaN axis reads %v, not zero beside the others: %+v", in.Pitch, in)
	}
	if in := input(unpack(map[string]any{"sequence": uint64(5), "controls": golden[:record-1]})); in != (flight.Inputs{Sequence: 5}) {
		t.Fatalf("a short record held controls: %+v", in)
	}
	if in := input(unpack(map[string]any{"throttle": 0.5})); in.Throttle != 0.5 {
		t.Fatalf("a map with no record lost its throttle: %+v", in)
	}
	// Beside a record, a named control reads nothing: the record's off and
	// none stand, and a record of the wrong size or kind holds nothing at all.
	off := make([]byte, record)
	off[8*len(axes)+4] = 0xff // no TWS shot
	named := map[string]any{"fire": true, "missile": true, "track": 50.0, "pitch": 0.9, "throttle": 1.0}
	for _, controls := range []any{off, off[:10], "text"} {
		sample := map[string]any{"sequence": uint64(6), "controls": controls}
		for k, v := range named {
			sample[k] = v
		}
		if in := input(unpack(sample)); in != (flight.Inputs{Sequence: 6}) {
			t.Errorf("controls %T with named keys beside it read %+v", controls, in)
		}
	}
	// Step reads the record: the jet takes the packed throttle as its latest.
	i, slot := hostileSession(t)
	i.Step(1, map[int][]game.Input{slot: sample(map[string]any{"sequence": uint64(1), "controls": golden})})
	if latest := i.aircraft[slot].latest; latest.Throttle != 0.75 || !latest.Brake || latest.Track != 8 {
		t.Fatalf("Step flew %+v from the packed sample, not its controls", latest)
	}
}

// TestPosesBudget (#296): the poses datagram's worst case - the whole sticky
// set (depart), the far window, six missiles and a tick at its widest - holds
// to budget, which sits under the ~1,239 bytes a QUIC datagram carries before
// path MTU discovery. Measured at a full sticky set with six missiles it ran
// to about 1,480, and SendDatagram refuses a datagram past the limit, which
// then goes late on the control stream. A recipient with nothing in flight and
// a sticky set of near keeps the whole far window (TestPosesReachEveryone: no
// aircraft is left out).
func TestPosesBudget(t *testing.T) {
	i := build(t, "furball", map[string]any{"missiles": true}, 100)
	marshal := func(tick uint64, flock any) []byte {
		second := map[string]any{"kind": "poses", "tick": tick}
		for k, v := range flock.(map[string]any) {
			second[k] = v
		}
		packed, err := cbor.Marshal(second)
		if err != nil {
			t.Fatal(err)
		}
		return packed
	}
	full := func() {
		for _, slot := range i.slots() { // every other jet sticky: the cut keeps the ranks under depart
			a := i.aircraft[slot]
			a.close = map[int]bool{}
			for _, other := range i.slots() {
				if other != slot {
					a.close[other] = true
				}
			}
		}
	}
	tick := uint64(1) << 40 // a tick CBOR writes in nine bytes
	for _, slot := range i.slots() {
		i.aircraft[slot].close = nil
	}
	quiet := i.Snapshot(tick)["poses"].(map[int]any) // a fresh sticky set of near and nothing in flight
	for _, n := range []int{0, 8} {
		i.flying = nil
		for k := 0; k < n; k++ {
			i.flying = append(i.flying, &missile{shooter: k % 2, target: 1 - k%2, number: uint64(k), position: i.aircraft[0].model.State.Position.Add(flight.Vec3{X: float64(k) * 100}), life: missile_life})
		}
		full()
		flocks := i.Snapshot(tick)["poses"].(map[int]any)
		for _, slot := range i.slots() {
			flock := flocks[slot].(map[string]any)
			packed := marshal(tick, flock)
			if len(packed) > budget {
				t.Fatalf("%d missiles: slot %d poses datagram %d bytes, over the %d budget", n, slot, len(packed), budget)
			}
			posed := len(flock["blob"].([]byte)) / pose_record
			darts := len(flock["missiles"].([]byte)) / dart_record
			if want := min(1+depart+roving, (budget-envelope-darts*dart_record)/pose_record); posed != want {
				t.Fatalf("%d missiles: slot %d carries %d poses beside %d darts, want %d", n, slot, posed, darts, want)
			}
			if n > 0 && darts != 6 {
				t.Fatalf("slot %d carries %d darts, want six", slot, darts)
			}
		}
	}
	// A sticky set of near with nothing in flight fits whole, the far window
	// beside it: the cut bites only past it.
	if posed := len(quiet[i.slots()[0]].(map[string]any)["blob"].([]byte)) / pose_record; posed != 1+near+roving {
		t.Fatalf("a quiet sky carries %d poses, want %d", posed, 1+near+roving)
	}
}

// TestPosesReachEveryone: however full the sky, every other aircraft reaches a
// recipient inside a second, the sticky set's farthest members joining the far
// window when missiles leave too little room for it beside them. A client
// drops a jet it has not heard of for two seconds, and a cut that took the
// window's tail left the same far aircraft, and a full set's farthest members,
// unsent for as long as missiles flew.
func TestPosesReachEveryone(t *testing.T) {
	i := build(t, "furball", map[string]any{"missiles": true}, 100)
	me := i.aircraft[0]
	at := me.model.State.Position
	for _, slot := range i.slots() { // a still line away from him, nearest first by slot
		if slot != 0 {
			i.aircraft[slot].model.State.Position = at.Add(flight.Vec3{X: float64(slot) * 300})
		}
	}
	for _, rounds := range []int{0, 3, 6} {
		i.flying = nil
		for k := 0; k < rounds; k++ {
			i.flying = append(i.flying, &missile{shooter: 1, target: 2, number: uint64(k), position: at.Add(flight.Vec3{Z: float64(k+1) * 1000}), life: missile_life})
		}
		me.close = map[int]bool{}
		for slot := 1; slot <= depart; slot++ { // a full sticky set
			me.close[slot] = true
		}
		last, worst, snapshots := map[int]int{}, 0, 300
		for n := 0; n < snapshots; n++ {
			blob := i.Snapshot(uint64(n * 3))["poses"].(map[int]any)[0].(map[string]any)["blob"].([]byte)
			for k := 0; k+pose_record <= len(blob); k += pose_record {
				slot := int(blob[k])
				worst = max(worst, n-last[slot])
				last[slot] = n + 1
			}
		}
		for _, slot := range i.slots() {
			if slot != 0 {
				worst = max(worst, snapshots-last[slot])
			}
		}
		if worst > 20 { // 20 snapshots a second
			t.Errorf("%d missiles: an aircraft went %d snapshots unsent, over a second", rounds, worst)
		}
	}
}

// TestEngagement: a scripted fight — sustained fire degrades systems and the
// event stream tells the story; the identical script with the identical seed
// produces the identical outcome (the determinism the SP/MP split relies on).
func TestEngagement(t *testing.T) {
	run := func() (map[string]int, float64, float64) {
		i := build(t, "furball", nil, 2)
		kinds := map[string]int{}
		for tick := 0; tick < 60*8; tick++ {
			if i.aircraft[1].model == nil {
				break // wrecked mid-script: the #131 polar made this tracking fire lethal enough to kill inside the window
			}
			i.aircraft[0].model.State.Position.Y = 3000
			place(i, 0, 1, 220)
			i.Step(uint64(tick), map[int][]game.Input{0: {{Sequence: uint32(tick + 1), Data: map[string]any{"throttle": 0.85, "fire": true}}}})
			for _, event := range i.Events() {
				kinds[event["kind"].(string)]++
			}
		}
		a := i.aircraft[1]
		if a.model == nil {
			return kinds, 99, 99 // wrecked: pilot killed mid-script
		}
		return kinds, a.model.State.Damage.Engine[0] + a.model.State.Damage.Engine[1], total(a.model.State.Damage.Element)
	}
	first, engines, elements := run()
	if first["hit"] == 0 {
		t.Fatal("8 s of tracking fire produced no hit events")
	}
	if engines < 0.1 && elements < 0.5 && first["pilot"] == 0 && first["fire"] == 0 {
		t.Fatalf("sustained fire degraded nothing: engines %.2f elements %.2f events %v", engines, elements, first)
	}
	second, engines2, elements2 := run()
	if engines != engines2 || elements != elements2 || first["hit"] != second["hit"] || first["fire"] != second["fire"] || first["pilot"] != second["pilot"] {
		t.Fatalf("the same scripted fight diverged: %v/%v vs %v/%v, events %v vs %v", engines, elements, engines2, elements2, first, second)
	}
}

// TestBurstWounds: the non-binary promise at match level — a SHORT tracking
// burst wounds the target without destroying it. TestJoust proves five
// seconds wrecks; half a second must merely hurt.
func TestBurstWounds(t *testing.T) {
	i := build(t, "furball", nil, 2)
	steady := map[string]any{"throttle": 0.85, "fire": true}
	// Stop at the FIRST wound: judging after a full burst makes the test hostage
	// to the 3-percent-per-tank-hit detonation roll, which any ballistics change
	// re-rolls.
	for tick := 0; tick < 36; tick++ {
		place(i, 0, 1, 250)
		i.Step(uint64(tick), map[int][]game.Input{0: {{Sequence: 1, Data: steady}}})
		target := i.aircraft[1]
		if target.model == nil || !target.alive || target.condition.Killed {
			t.Fatalf("destroyed at tick %d before any survivable wound was observed — damage is not graduated", tick)
		}
		damage := &target.model.State.Damage
		if damage.Engine[0]+damage.Engine[1] > 0 || damage.Leak > 0 || total(damage.Element) > 0 || damage.Jam != nil {
			return // wounded and flying: the graduated model holds
		}
	}
	t.Fatal("0.6 s of tracking fire left no wound at all")
}

// TestBlastCredits: the missile path end to end — launch, pursuit, proximity
// fuse, a real wound, and the DAMAGER credited to the shooter so any later
// death (cascade or splash) scores correctly. TestJoust proves the guns
// half of the credit chain; this proves the Blast half.
func TestBlastCredits(t *testing.T) {
	i := build(t, "furball", map[string]any{"missiles": true}, 2)
	chase(i, 0, 1, 700)
	i.Step(0, map[int][]game.Input{0: {{Sequence: 1, Data: map[string]any{"throttle": 0.85, "missile": true}}}})
	if len(i.flying) == 0 {
		t.Fatal("the missile never launched")
	}
	for tick := uint64(1); tick < 60*15 && len(i.flying) > 0; tick++ {
		i.Step(tick, nil)
		i.events = i.events[:0]
	}
	if len(i.flying) > 0 {
		t.Fatal("the missile never fused or timed out within 15 s")
	}
	// A burst INSIDE the lethal radius is not an itemised wound: battle.Blast
	// returns kill=true with a single "explode" event, and pursue() raises
	// every event except that one, so a DESTROYED jet carries no surface
	// damage, no leak and no engine loss at all. Counting only wounds
	// therefore reads the warhead's best outcome as a dud — which is what
	// happened when #207 let the round guide from separation and this shot
	// moved from a fringe wound to an outright kill.
	damage := &i.aircraft[1].model.State.Damage
	wounded := damage.Engine[0]+damage.Engine[1] > 0 || damage.Leak > 0 || total(damage.Element) > 0
	destroyed := !i.aircraft[1].alive || i.aircraft[1].condition.Killed
	if !wounded && !destroyed {
		t.Fatal("the warhead fused without wounding or destroying the target")
	}
	if i.aircraft[1].condition.Damager != 0 {
		t.Fatalf("the blast wound is credited to %d, want shooter 0", i.aircraft[1].condition.Damager)
	}
}

// TestRespawnPristine: damage must not leak across lives — the respawned jet
// carries a zeroed damage state, full ammunition, and a full tank.
func TestRespawnPristine(t *testing.T) {
	i := build(t, "furball", nil, 2)
	steady := map[string]any{"throttle": 0.85, "fire": true}
	for tick := 0; tick < 60*5 && i.aircraft[1].alive; tick++ { // wreck it: 5 s of pinned tracking fire (or until it dies outright — the strike rolls may cascade to an explosion under sustained guns)
		if i.aircraft[1].model != nil {
			i.aircraft[0].model.State.Position.Y = 400 // fight on the deck so the wreck splashes fast
			place(i, 0, 1, 250)
		}
		i.Step(uint64(tick), map[int][]game.Input{0: {{Sequence: 1, Data: steady}}})
	}
	for tick := 0; tick < 60*60 && i.aircraft[1].alive; tick++ {
		i.Step(uint64(tick), nil) // ...then stop pinning the pose and let the wreck fall
		i.events = i.events[:0]
	}
	if i.aircraft[1].alive {
		t.Fatal("the wrecked target never went down")
	}
	reborn := false
	for tick := uint64(0); tick < 60*10 && !reborn; tick++ {
		i.Step(tick, nil)
		for _, e := range i.events {
			if e["kind"] == "respawn" && e["slot"] == 1 {
				reborn = true
			}
		}
		i.events = i.events[:0]
	}
	if !reborn {
		t.Fatal("the victim never respawned")
	}
	a := i.aircraft[1]
	damage := &a.model.State.Damage
	if total(damage.Element) > 0 || damage.Jam != nil || damage.Engine[0] > 0 || damage.Engine[1] > 0 || damage.Leak > 0 || damage.Loss > 0 || damage.Stress > 0 {
		t.Fatal("damage leaked across the respawn")
	}
	if a.ammunition != rounds {
		t.Fatalf("the respawn shortchanged the guns: %d of %d rounds", a.ammunition, rounds)
	}
	if a.model.State.Fuel != i.tank {
		t.Fatalf("the respawn shortchanged the tank: %.0f of %.0f kg", a.model.State.Fuel, i.tank)
	}
	if a.condition.Killed {
		t.Fatal("the pilot stayed dead through the respawn")
	}
}

// trimmed is the spawn a craft should have been given: its granted loadout
// on, its tanks full and no damage, trimmed level where and as the spawn laid
// it. A match flies still air, so the spawn's speed is its velocity's.
func trimmed(i *instance, a *craft) flight.State {
	m := flight.New(a.model.Airframe, i.environment, i.chart.world)
	m.Fit(a.model.Fitted())
	m.Stores(a.model.Attached())
	s := &a.model.State
	m.State.Time = s.Time
	forward := s.Attitude.Rotate(flight.Vec3{X: 1})
	up := i.environment.Theatre().Up(s.Position)
	airspeed := s.Velocity.Subtract(flight.Wind(s.Position, s.Time, i.environment)).Length()          // Level trims for a speed through the air, and the match's wind carries the jet
	return flight.Level(m, s.Position, forward.Subtract(up.Scale(forward.Dot(up))), airspeed, s.Fuel) // its heading, laid level where it is
}

// spawned reports where a craft's state is not the trim of the jet it flies.
func spawned(t *testing.T, name string, i *instance, a *craft) {
	t.Helper()
	got, want := a.model.State, trimmed(i, a)
	near := func(x, y float64) bool { return math.Abs(x-y) < 1e-9 }
	if !near(got.Attitude.W, want.Attitude.W) || !near(got.Attitude.X, want.Attitude.X) || !near(got.Attitude.Y, want.Attitude.Y) || !near(got.Attitude.Z, want.Attitude.Z) {
		t.Errorf("%s: spawned at attitude %+v, the loaded jet trims at %+v", name, got.Attitude, want.Attitude)
	}
	if !near(got.Engine[0].Spool, want.Engine[0].Spool) {
		t.Errorf("%s: spawned at spool %.4f, the loaded jet trims at %.4f", name, got.Engine[0].Spool, want.Engine[0].Spool)
	}
	if got.External != want.External {
		t.Errorf("%s: spawned with %+v kg in its tanks, want them full: %+v", name, got.External, want.External)
	}
}

// TestSpawnTrimmedLoaded: every way a jet enters a match - a player joining,
// a bot joining, the joust's start and a respawn - trims the jet as it flies:
// its granted loadout on and its tanks full, and on a respawn whole, not the
// last life's wreck. The server trimmed first and armed after, so a join was
// trimmed bare and a respawn as the wreck with its rails spent. The joust's
// start lays down jets its joins have just armed.
func TestSpawnTrimmedLoaded(t *testing.T) {
	heavy := map[string]any{
		"1": map[string]any{"fixture": "rail", "stores": []any{"9m"}},
		"9": map[string]any{"fixture": "rail", "stores": []any{"9m"}},
		"3": map[string]any{"fixture": "pylon", "stores": []any{"tank"}},
		"5": map[string]any{"fixture": "pylon", "stores": []any{"tank"}},
		"7": map[string]any{"fixture": "pylon", "stores": []any{"tank"}},
	}
	i := build(t, "furball", map[string]any{"weapons": "open"}, 0)
	a := join(t, i, 0, heavy)
	if a.model.State.External.Wing == 0 || a.model.State.External.Centre == 0 {
		t.Fatalf("the heavy loadout mounted no tanks: %+v", a.model.State.External)
	}
	spawned(t, "a player joining", i, a)
	join(t, i, 1, nil) // someone to share the sky: an empty room takes a different spawn path

	// A life that ends damaged, with a round fired and the tanks half burned.
	a.model.State.Damage.Loss = 1500
	fired := false
	for k := range a.model.Airframe.Points {
		store := a.model.Carrying(k)
		if bit := uint64(1) << uint(k); !fired && store >= 0 && a.model.Airframe.Stores[store].Warhead > 0 && a.model.Attached()&bit != 0 {
			a.model.Stores(a.model.Attached() &^ bit)
			fired = true
		}
	}
	if !fired {
		t.Fatalf("the heavy loadout carries no round to fire")
	}
	a.model.State.External.Wing /= 2
	i.fell(0, -1, "fire", -1)
	a.wait = 0
	i.Step(1, nil)
	if !a.alive {
		t.Fatalf("slot 0 did not respawn")
	}
	spawned(t, "a respawn", i, a)

	bots := build(t, "furball", map[string]any{"weapons": "fox2", "bots": map[string]any{"expert": 1.0}}, 0)
	for _, slot := range bots.slots() {
		if b := bots.aircraft[slot]; b.bot {
			spawned(t, "a bot joining", bots, b)
		}
	}

	joust := build(t, "joust", map[string]any{"weapons": "open"}, 0)
	join(t, joust, 0, heavy)
	join(t, joust, 1, heavy) // the pair complete: the match starts, both laid down afresh
	for _, slot := range joust.slots() {
		spawned(t, "the joust's start", joust, joust.aircraft[slot])
	}
}

// TestLethalityBand: a seeded balance gate - from a perfect 300 m tracking
// position guns kill within a plausible window: never inside half a second,
// always within thirty.
func TestLethalityBand(t *testing.T) {
	heavy(t)
	for _, seed := range []uint64{2, 5, 9, 11, 17} {
		g := New()
		made, err := g.Create(game.Session{Identifier: "band", Game: "air", Mode: "furball", Capacity: 16, Seed: seed})
		if err != nil {
			t.Fatal(err)
		}
		i := made.(*instance)
		for slot := 0; slot < 2; slot++ {
			if _, err := i.Join(game.Player{Name: "p", Slot: slot}); err != nil {
				t.Fatal(err)
			}
		}
		steady := map[string]any{"throttle": 0.85, "fire": true}
		killed := -1
		for tick := 0; tick < 60*5 && killed < 0; tick++ { // 5 s of pinned tracking fire
			i.aircraft[0].model.State.Position.Y = 400
			place(i, 0, 1, 300)
			i.Step(uint64(tick), map[int][]game.Input{0: {{Sequence: 1, Data: steady}}})
			for _, e := range i.events {
				if e["kind"] == "kill" && e["slot"] == 1 {
					killed = tick
				}
			}
			i.events = i.events[:0]
		}
		if killed >= 0 && killed < 30 {
			t.Fatalf("seed %d: killed in %.2f s — one-burst deletions are out of band", seed, float64(killed)/60)
		}
		for tick := 60 * 5; tick < 60*35 && killed < 0; tick++ { // release the pose: the wreck must fall and score
			i.Step(uint64(tick), nil)
			for _, e := range i.events {
				if e["kind"] == "kill" && e["slot"] == 1 {
					killed = tick
				}
			}
			i.events = i.events[:0]
		}
		if killed < 0 {
			t.Fatalf("seed %d: 5 s of perfect tracking fire plus the fall never killed", seed)
		}
	}
}

// TestMissileEvadingFuse: a hard-turning target saturates the seeker's track
// rate and the lock breaks - the proximity fuse must stay live regardless and
// grade the pass at closest approach.
func TestMissileEvadingFuse(t *testing.T) {
	g := New()
	made, err := g.Create(game.Session{Identifier: "evadefuse", Game: "air", Mode: "furball", Capacity: 16, Seed: 3,
		Parameters: map[string]any{"missiles": true}})
	if err != nil {
		t.Fatal(err)
	}
	i := made.(*instance)
	for slot := 0; slot < 2; slot++ {
		if _, err := i.Join(game.Player{Name: "p", Slot: slot}); err != nil {
			t.Fatal(err)
		}
	}
	target := i.aircraft[1]
	target.bot = true
	target.model.State.Position = flight.Vec3{X: 1500, Y: 3000}
	target.model.State.Velocity = flight.Vec3{Z: 250} // crossing the shot line: PN lags a turning crosser by metres, so the terminal LOS-rate spike breaks the lock with a small (lethal) miss pending
	target.model.State.Attitude = flight.Look(flight.Vec3{Z: 1})
	shooter := i.aircraft[0]
	shooter.model.State.Position = flight.Vec3{Y: 3000}
	shooter.model.State.Velocity = flight.Vec3{X: 250}
	shooter.model.State.Attitude = flight.Look(flight.Vec3{X: 1})
	i.launched++
	sight, _ := i.bearing(shooter.model.State.Position, target.model.State.Position)
	i.flying = append(i.flying, &missile{shooter: 0, target: 1, position: shooter.model.State.Position,
		life: missile_life, velocity: flight.Vec3{X: 280}, burn: missile_boost, sight: sight, number: i.launched})
	dt := 1.0 / 60
	round := i.flying[0]
	minimum := 1e9
	for tick := 0; tick < 20*60 && len(i.flying) > 0; tick++ {
		if !round.loose && round.position.Subtract(target.model.State.Position).Length() < 150 {
			round.loose = true // the terminal lock break every near-miss course suffers (LOS rate diverges as range closes): the warhead must stay live regardless
		}
		if d := round.position.Subtract(target.model.State.Position).Length(); d < minimum {
			minimum = d
		}
		// The evasion: a level 7 g turn, velocity rotating in the horizontal plane.
		velocity := &target.model.State.Velocity
		speed := velocity.Length()
		turn := 7 * 9.81 / speed * dt
		x := velocity.X*math.Cos(turn) + velocity.Z*math.Sin(turn)
		z := -velocity.X*math.Sin(turn) + velocity.Z*math.Cos(turn)
		velocity.X, velocity.Z = x, z
		target.model.State.Attitude = flight.Look(velocity.Scale(1 / speed))
		target.model.State.Position = target.model.State.Position.Add(velocity.Scale(dt))
		i.pursue(dt, uint64(tick))
	}
	t.Logf("closest approach %.2f m, loose %v, flew %.2f s", minimum, round.loose, round.flew)
	d := &target.model.State.Damage
	if !(d.Engine[0]+d.Engine[1] > 0 || d.Leak > 0 || total(d.Element) > 0 || target.condition.Killed || !target.alive) {
		t.Fatal("the evading target absorbed the missile untouched — the fuse died with the lock again")
	}
}

// TestSelfPoseDamage: a player's OWN pose - first in every poses blob - must
// carry the damage the cockpit annunciates: per-engine fire, fuel fire, and the
// fuel leak (#40).
func TestSelfPoseDamage(t *testing.T) {
	i := build(t, "furball", map[string]any{"missiles": true}, 2)
	me := i.aircraft[0]
	me.condition.Fire[0] = 0.6
	me.condition.Burning = true
	me.model.State.Damage.Leak = 1.5

	snapshot := i.Snapshot(1)
	poses, _ := snapshot["poses"].(map[int]any)
	mine, _ := poses[0].(map[string]any)
	blob, _ := mine["blob"].([]byte)
	if len(blob) < pose_record {
		t.Fatalf("own pose blob %d bytes, want at least one %d-byte pose", len(blob), pose_record)
	}
	self := blob[:pose_record] // self first, by construction

	if got := self[29] >> 4; got != 9 {
		t.Errorf("left engine fire %d fifteenths, want 9 (0.6)", got)
	}
	if got := self[29] & 15; got != 0 {
		t.Errorf("right engine fire %d fifteenths, want 0 (only the left is alight)", got)
	}
	if self[26]&32 == 0 {
		t.Error("fuel-fire flag not set in the self pose: the cockpit cannot raise FUEL FIRE")
	}
	if got := float64(self[31]) / 10; got < 1.4 || got > 1.6 {
		t.Errorf("leak byte %.2f, want ~1.5", got)
	}

	// An undamaged jet must not annunciate: the flag is not sticky and the
	// bytes are not noise.
	clean := i.aircraft[1]
	if clean.condition.Burning {
		t.Fatal("slot 1 unexpectedly burning")
	}
	other, _ := poses[1].(map[string]any)
	theirs, _ := other["blob"].([]byte)
	if len(theirs) < pose_record {
		t.Fatalf("slot 1 blob %d bytes", len(theirs))
	}
	if theirs[26]&32 != 0 || theirs[29] != 0 || theirs[31] != 0 {
		t.Errorf("undamaged jet's own pose reports damage: flags %08b fire %08b leak %d",
			theirs[26], theirs[29], theirs[31])
	}
}

// TestDartsCarryTheMotor: each missile record says whether its motor still
// burns, the flame a client draws at its nozzle - the 9M's boost, the
// AIM-120's propellant - so another player's round is lit as long as it
// burns and dark after.
func TestDartsCarryTheMotor(t *testing.T) {
	i := build(t, "furball", map[string]any{"missiles": true}, 2)
	me := i.aircraft[0].model.State.Position
	heater := &missile{shooter: 1, target: 0, position: me.Add(flight.Vec3{X: 900}), velocity: flight.Vec3{X: -600}, life: 10, burn: 1.5}
	radar := &missile{shooter: 1, target: 0, position: me.Add(flight.Vec3{X: 1200}), velocity: flight.Vec3{X: -700}, life: 10, radar: &round.Model{Fuel: 20}}
	i.flying = []*missile{heater, radar}
	read := func() [][]byte {
		snapshot := i.Snapshot(1)
		poses, _ := snapshot["poses"].(map[int]any)
		mine, _ := poses[0].(map[string]any)
		darts, _ := mine["missiles"].([]byte)
		if len(darts) != 2*dart_record {
			t.Fatalf("missile block %d bytes, want two %d-byte records", len(darts), dart_record)
		}
		return [][]byte{darts[:dart_record], darts[dart_record:]} // nearest first: the heater
	}
	for k, d := range read() {
		if d[25]&1 == 0 {
			t.Errorf("record %d: a burning motor reads dark", k)
		}
	}
	if d := read(); d[0][24]&0x80 != 0 || d[1][24]&0x80 == 0 {
		t.Errorf("kind bits %08b %08b, want the heater clear and the AIM-120 set", d[0][24], d[1][24])
	}
	heater.burn, radar.radar.Fuel = 0, 0
	for k, d := range read() {
		if d[25]&1 != 0 {
			t.Errorf("record %d: a burnt-out motor still reads lit", k)
		}
	}
	// Each carries its round's own number (#253), whatever its range: the
	// client keys a seeker's RWR symbol by it, and one keyed by range drew a
	// trail of symbols down one round's approach.
	heater.number, radar.number = 70007, 9
	d := read()
	if got := [2]uint16{binary.LittleEndian.Uint16(d[0][26:]), binary.LittleEndian.Uint16(d[1][26:])}; got != [2]uint16{70007 - 65536, 9} {
		t.Errorf("numbers %v, want the rounds' own, low 16 bits", got)
	}
	radar.position = radar.position.Add(flight.Vec3{X: -1100}) // now the nearer of the two
	for _, d := range read() {
		if d[24]&0x80 != 0 && binary.LittleEndian.Uint16(d[26:]) != 9 {
			t.Errorf("the AIM-120 closing 1,100 m reads number %d, want 9 still", binary.LittleEndian.Uint16(d[26:]))
		}
	}
	// Six go, as the client draws six: the rounds after him first, then his
	// own AIM-120, which his client draws and rides, and only then the
	// nearest of the rest. By range alone six nearer rounds dropped his own.
	threat := &missile{shooter: 1, target: 0, number: 2, position: me.Add(flight.Vec3{X: 9000}), life: 10}
	mine := &missile{shooter: 0, target: 1, number: 1, position: me.Add(flight.Vec3{X: 20000}), life: 10, radar: &round.Model{}}
	i.flying = []*missile{mine, threat}
	for k := range 6 {
		i.flying = append(i.flying, &missile{shooter: 1, target: -1, number: uint64(11 + k), position: me.Add(flight.Vec3{Z: float64(1000 * (k + 1))}), life: 10})
	}
	snapshot := i.Snapshot(1)
	poses, _ := snapshot["poses"].(map[int]any)
	own, _ := poses[0].(map[string]any)
	darts, _ := own["missiles"].([]byte)
	var numbers []uint16
	for at := 0; at+dart_record <= len(darts); at += dart_record {
		numbers = append(numbers, binary.LittleEndian.Uint16(darts[at+26:]))
	}
	if !slices.Equal(numbers, []uint16{2, 1, 11, 12, 13, 14}) {
		t.Errorf("darts numbered %v, want the round after him, his own AIM-120, then the four nearest others: [2 1 11 12 13 14]", numbers)
	}
	// The AIM-120 his weapon view rides goes first whatever else is aloft
	// (#285): with six of his own nearer, the farthest - the oldest - stays
	// while the view rides it. A number naming another's round buys nothing.
	sent := func() []uint16 {
		poses, _ := i.Snapshot(1)["poses"].(map[int]any)
		own, _ := poses[0].(map[string]any)
		darts, _ := own["missiles"].([]byte)
		var numbers []uint16
		for at := 0; at+dart_record <= len(darts); at += dart_record {
			numbers = append(numbers, binary.LittleEndian.Uint16(darts[at+26:]))
		}
		return numbers
	}
	i.flying = []*missile{mine}
	for k := range 6 {
		i.flying = append(i.flying, &missile{shooter: 0, target: 1, number: uint64(21 + k), position: me.Add(flight.Vec3{Z: float64(1000 * (k + 1))}), life: 10, radar: &round.Model{}})
	}
	if got := sent(); slices.Contains(got, 1) {
		t.Fatalf("darts %v carry the farthest of seven own rounds unwatched: the test needs it dropped", got)
	}
	i.aircraft[0].watched = 1 + 1
	if got := sent(); len(got) != 6 || got[0] != 1 {
		t.Errorf("darts %v, want the watched round 1 first and six in all", got)
	}
	i.aircraft[0].watched = 11 + 1 // another's round: no rank of its own
	i.flying = append(i.flying, &missile{shooter: 1, target: -1, number: 11, position: me.Add(flight.Vec3{X: 90000}), life: 10, radar: &round.Model{}})
	if got := sent(); slices.Contains(got, 11) {
		t.Errorf("darts %v carry another's far round because the client named it", got)
	}
}

// TestStrayDarts: a round the slot's present jet did not fire - its pilot
// left, and a newcomer holds the slot - is flagged a stray in its dart, so no
// client takes it for his own, and it gets no own round's rank, whatever the
// newcomer's weapon view names (#290). A round his own jet fired is his.
func TestStrayDarts(t *testing.T) {
	i := build(t, "furball", map[string]any{"missiles": true}, 2)
	me := i.aircraft[0]
	at := me.model.State.Position
	gone := &craft{} // the jet of a pilot who held this slot before him
	stray := &missile{shooter: 0, launcher: gone, target: 1, number: 31, position: at.Add(flight.Vec3{X: 50000}), life: 10, radar: &round.Model{}}
	own := &missile{shooter: 0, launcher: me, target: 1, number: 32, position: at.Add(flight.Vec3{X: 60000}), life: 10, radar: &round.Model{}}
	i.flying = []*missile{stray, own}
	for k := range 5 {
		i.flying = append(i.flying, &missile{shooter: 1, target: -1, number: uint64(41 + k), position: at.Add(flight.Vec3{Z: float64(1000 * (k + 1))}), life: 10})
	}
	sent := func() map[uint16]byte {
		poses, _ := i.Snapshot(1)["poses"].(map[int]any)
		mine, _ := poses[0].(map[string]any)
		darts, _ := mine["missiles"].([]byte)
		flags := map[uint16]byte{}
		for k := 0; k+dart_record <= len(darts); k += dart_record {
			flags[binary.LittleEndian.Uint16(darts[k+26:])] = darts[k+25]
		}
		return flags
	}
	got := sent()
	if f, ok := got[32]; !ok || f&2 != 0 {
		t.Errorf("his own round: sent %v, flags %08b; want it sent and not a stray", ok, f)
	}
	if _, ok := got[31]; ok {
		t.Errorf("darts %v carry the stray ahead of nearer rounds: it was ranked as his own", got)
	}
	me.watched = 31 + 1
	if _, ok := sent()[31]; ok {
		t.Error("the newcomer's weapon view named the stray up the list")
	}
	me.watched = 0
	i.flying = []*missile{stray}
	if f := sent()[31]; f&2 == 0 {
		t.Errorf("the stray's flags %08b, want the stray bit set", f)
	}
}

// TestDartsCarryTheWeaponView: on the recipient's own AIM-120s, and on no
// other round, the record carries what his weapon view shows (#298): the
// slot the round goes for at byte 28, the seeker's phase in flag bits 2-3
// and a chaff hold in bit 4. Without them a match's weapon view could neither
// look at nor mark what the round flies at, and could not name its state.
func TestDartsCarryTheWeaponView(t *testing.T) {
	i := build(t, "furball", map[string]any{"missiles": true}, 3)
	me := i.aircraft[0]
	at := me.model.State.Position
	own := &missile{shooter: 0, launcher: me, target: 2, number: 4, position: at.Add(flight.Vec3{X: 3000}), velocity: flight.Vec3{X: 900}, life: 10, radar: &round.Model{Phase: round.Pitbull}}
	theirs := &missile{shooter: 1, launcher: i.aircraft[1], target: 2, number: 5, position: at.Add(flight.Vec3{X: 4000}), velocity: flight.Vec3{X: 900}, life: 10, radar: &round.Model{Phase: round.Pitbull}}
	stray := &missile{shooter: 0, launcher: &craft{}, target: 1, number: 6, position: at.Add(flight.Vec3{X: 5000}), velocity: flight.Vec3{X: 900}, life: 10, radar: &round.Model{Phase: round.Loose, Reason: "battery"}}
	heater := &missile{shooter: 0, launcher: me, target: 1, number: 7, position: at.Add(flight.Vec3{X: 6000}), velocity: flight.Vec3{X: 600}, life: 10, burn: 1}
	i.flying = []*missile{own, theirs, stray, heater}
	sent := func() map[uint16][]byte {
		poses, _ := i.Snapshot(1)["poses"].(map[int]any)
		mine, _ := poses[0].(map[string]any)
		darts, _ := mine["missiles"].([]byte)
		records := map[uint16][]byte{}
		for k := 0; k+dart_record <= len(darts); k += dart_record {
			records[binary.LittleEndian.Uint16(darts[k+26:])] = darts[k : k+dart_record]
		}
		return records
	}
	got := sent()
	if len(got) != 4 {
		t.Fatalf("%d records, want 4", len(got))
	}
	if d := got[4]; d[28] != 2 || int(d[25]>>2&3) != round.Pitbull || d[25]&16 != 0 {
		t.Errorf("his own AIM-120: target byte %d, flags %08b; want slot 2, pitbull and no chaff", d[28], d[25])
	}
	for _, number := range []uint16{5, 6, 7} {
		if d := got[number]; d[28] != 0xff || d[25]&0xdc != 0 {
			t.Errorf("round %d, not his own AIM-120: target byte %d, flags %08b; want 0xff and none of the weapon view's bits", number, d[28], d[25])
		}
	}
	// Its datalink lost past unsupported seconds, the target byte's high bit
	// says so (#346): the HUD's LOST, which a match could not show.
	own.radar.Stale = unsupported + 0.1
	if d := sent()[4]; d[28] != 0x80|2 {
		t.Errorf("his AIM-120 unsupported %.1f s sends target byte %#x, want slot 2 with the high bit", own.radar.Stale, d[28])
	}
	own.radar.Stale = unsupported
	if d := sent()[4]; d[28] != 2 {
		t.Errorf("his AIM-120 unsupported %.1f s sends target byte %#x, want slot 2 alone", own.radar.Stale, d[28])
	}
	theirs.radar.Stale = unsupported + 0.1
	if d := sent()[5]; d[28] != 0xff {
		t.Errorf("another's unsupported AIM-120 sends target byte %#x, want 0xff", d[28])
	}
	own.target, own.radar.Stale = -1, unsupported+0.1 // a maddog that found nobody
	if d := sent()[4]; d[28] != 0xff {
		t.Errorf("a round with no target sends target byte %d, want 0xff", d[28])
	}
	own.radar.Stale = 0
	// On a chaff cloud: the seeker took a bloom the target beamed.
	target := i.aircraft[2].model.State
	estimate := round.Target{Position: target.Position, Velocity: target.Velocity}
	model := round.New(target.Position.Add(flight.Vec3{X: -6000}), flight.Vec3{X: 900}, &estimate, i.environment, target.Time)
	model.Phase = round.Pitbull
	beam := round.Target{Position: target.Position, Velocity: flight.Vec3{Z: 280}}
	if !model.Distract(target.Position, beam) {
		t.Fatal("the beaming target's chaff did not seduce the round")
	}
	own.radar, own.target = model, 2
	if d := sent()[4]; d[25]&16 == 0 || int(d[25]>>2&3) != round.Active || d[25]&0xc0 != 0 {
		t.Errorf("a round on a chaff cloud sends flags %08b, want the chaff bit, the active phase and no cause", d[25])
	}
	// Gone loose, its seeker holds no cloud: bits 6-7 with bit 4 as the third
	// say why (#345), round.Reasons numbered from 1.
	for k, reason := range round.Reasons {
		own.radar = &round.Model{Phase: round.Loose, Reason: reason}
		d := sent()[4]
		if cause := int(d[25]>>6&3 | d[25]>>4&1<<2); int(d[25]>>2&3) != round.Loose || cause != k+1 {
			t.Errorf("his AIM-120 loose for %q sends flags %08b, cause %d; want the loose phase and cause %d", reason, d[25], cause, k+1)
		}
	}
}

// watching reads the weapon view's dart from a sample: one past its number,
// and 0 for none or for anything that is not a dart's number (#285).
func TestWatching(t *testing.T) {
	for _, c := range []struct {
		value any
		want  int
	}{{float64(7), 8}, {uint64(0), 1}, {int64(65535), 65536}, {float64(-1), 0}, {float64(65536), 0}, {"7", 0}, {nil, 0}} {
		if got := watching(map[string]any{"watched": c.value}, 5); got != c.want {
			t.Errorf("watching(%v) = %d, want %d", c.value, got, c.want)
		}
	}
	// Only a datagram's newest sample carries it: an older one, flown first
	// after a lost datagram, keeps the round being ridden.
	if got := watching(map[string]any{"status": 1.0}, 5); got != 5 {
		t.Errorf("a sample without the field read %d, want the 5 before it", got)
	}
	// Through the tick: the round named by one tick's newest sample outlives a
	// tick whose newest carries none, and an explicit -1 lets it go.
	i := build(t, "furball", map[string]any{"missiles": true}, 1)
	for tick, c := range []struct {
		data map[string]any
		want int
	}{{map[string]any{"watched": 4.0}, 5}, {map[string]any{}, 5}, {map[string]any{"watched": -1.0}, 0}} {
		i.Step(uint64(tick), map[int][]game.Input{0: {{Sequence: uint32(tick + 1), Data: c.data}}})
		if got := i.aircraft[0].watched; got != c.want {
			t.Errorf("tick %d with %v: watched %d, want %d", tick, c.data, got, c.want)
		}
	}
}

// The stride is the contract with apps/air/web/src/game/darts.ts DART_STRIDE.
func TestDartRecordStride(t *testing.T) {
	if dart_record != 29 {
		t.Errorf("dart_record = %d; darts.ts DART_STRIDE must be changed to match, in the same release", dart_record)
	}
}

// TestPoseExpenditure: the gun expenditure rides the pose (#163). Without it a
// recipient can see a neighbour's trigger flag at 20 Hz but cannot count a
// 100 rounds/s belt from it, so a multiplayer recording could not say whether
// the other human fired at all - in the first human-versus-human match he
// emptied all 578 rounds and the file showed nothing. Cumulative, so its steps
// are the bursts and it survives the recorder's sampling losslessly.
func TestPoseExpenditure(t *testing.T) {
	i := build(t, "furball", map[string]any{"missiles": true}, 2)
	read := func(slot int) int {
		snapshot := i.Snapshot(1)
		poses, _ := snapshot["poses"].(map[int]any)
		mine, _ := poses[slot].(map[string]any)
		blob, _ := mine["blob"].([]byte)
		if len(blob) < pose_record {
			t.Fatalf("slot %d pose blob %d bytes, want %d", slot, len(blob), pose_record)
		}
		return int(binary.LittleEndian.Uint16(blob[35:])) // self first, by construction
	}
	if got := read(0); got != 0 {
		t.Fatalf("a fresh life reports %d rounds fired, want 0", got)
	}
	i.aircraft[0].spent = 578 // the whole M61 magazine, the case the first human match produced
	if got := read(0); got != 578 {
		t.Errorf("pose reports %d rounds fired, want 578", got)
	}
	if got := read(1); got != 0 {
		t.Errorf("the other jet's expenditure reads %d, want 0 - the counter is per aircraft", got)
	}

	// Saturates rather than wrapping: a wrapped counter reads as a burst that
	// never happened, which is worse than a pinned one.
	i.aircraft[0].spent = 70000
	if got := read(0); got != 65535 {
		t.Errorf("expenditure past the wire's range reports %d, want it pinned at 65535", got)
	}
}

// TestJettisonStrike: a commanded drop outside the release envelope (NATOPS
// figure 4-4: 575 KCAS / Mach 0.95, +1 to +2 g) dents the airframe — drag and
// overstress per offending station — while an in-envelope drop stays clean
// (#43). The manual limits the drop, it does not inhibit it.
func TestJettisonStrike(t *testing.T) {
	drop := func(speed float64) (float64, float64) {
		i := build(t, "furball", map[string]any{"missiles": true}, 1)
		a := i.aircraft[0]
		a.loadout = stores_normalize(map[string]any{
			"3": map[string]any{"fixture": "pylon", "stores": []any{"tank"}},
			"5": map[string]any{"fixture": "pylon", "stores": []any{"tank"}},
			"7": map[string]any{"fixture": "pylon", "stores": []any{"tank"}},
		})
		a.model.State.Velocity = flight.Vec3{X: speed}
		a.model.State.Fcs.Normal = 1.3 // inside the g band: only speed decides
		i.Jettison(0, []game.Departure{{Station: 3, What: "stores"}, {Station: 5, What: "stores"}, {Station: 7, What: "stores"}})
		return a.model.State.Damage.Drag, a.model.State.Damage.Stress
	}
	drag, stress := drop(160) // ~310 KCAS: well inside 575
	if drag != 0 || stress != 0 {
		t.Fatalf("in-envelope drop struck the airframe: drag %f stress %f", drag, stress)
	}
	drag, stress = drop(350) // ~680 KCAS at sea level: far outside
	if drag <= 0 || stress <= 0 {
		t.Fatalf("out-of-envelope drop left no mark: drag %f stress %f", drag, stress)
	}
	if drag > 0.2 {
		t.Fatalf("the strike is a dent, not a shootdown: drag %f m2", drag)
	}
}

// The rollout's scratch model is a struct copy of the live jet's state, and
// DamageState carries slices - a copy sharing the backing arrays would let a
// rehearsal step corrupt the flying aircraft. The safety must be in the copy.
func TestRehearsalOwnsItsDamage(t *testing.T) {
	i := build(t, "furball", map[string]any{"missiles": false, "bots": map[string]any{"expert": 1.0}}, 1)
	bot := -1
	for _, slot := range i.slots() {
		if i.aircraft[slot].brain != nil {
			bot = slot
		}
	}
	if bot < 0 {
		t.Fatal("no bot spawned")
	}
	for tick := uint64(0); tick < 120; tick++ { // two seconds of real flight: tracks, rings, and a committed play all form naturally
		place(i, bot, 0, 600)
		i.Step(tick, nil)
	}
	a := i.aircraft[bot]
	a.model.State.Damage.Element = make([]float64, flight.Elements)
	a.model.State.Damage.Element[0] = 0.25
	a.model.State.Damage.Jam = make([]float64, flight.Channels)
	a.model.State.Damage.Jam[0] = 0.5
	sim := flight.New(a.model.Airframe, a.model.Environment, a.model.World)
	his := &i.aircraft[0].model.State
	prey := &track{when: 120, position: his.Position, velocity: his.Velocity}
	i.choose(bot, a, a.brain, sim, prey, 120, 600, nil)
	if len(sim.State.Damage.Element) == 0 || len(sim.State.Damage.Jam) == 0 {
		t.Fatal("the rehearsal dropped the damage state instead of copying it — a wounded jet must rehearse wounded")
	}
	if &sim.State.Damage.Element[0] == &a.model.State.Damage.Element[0] {
		t.Fatal("the rehearsal's Damage.Element shares its backing array with the live jet")
	}
	if &sim.State.Damage.Jam[0] == &a.model.State.Damage.Jam[0] {
		t.Fatal("the rehearsal's Damage.Jam shares its backing array with the live jet")
	}
	sim.State.Damage.Element[0], sim.State.Damage.Jam[0] = 0.9, 0.9
	if a.model.State.Damage.Element[0] != 0.25 || a.model.State.Damage.Jam[0] != 0.5 {
		t.Fatalf("writing the rehearsal's damage moved the live jet: element %.2f jam %.2f",
			a.model.State.Damage.Element[0], a.model.State.Damage.Jam[0])
	}
}

// TestBotSlotsStayInSevenBits — bots fill downward from Capacity+bots-1, so a
// roomy session put them past 127. The missile record packs the shooter into
// seven bits because the eighth carries the round's kind, so an AIM-9 from a
// high-slot bot decoded client-side as an AIM-120 fired by slot-128.
func TestBotSlotsStayInSevenBits(t *testing.T) {
	bots_live.Store(0)
	t.Cleanup(func() { bots_live.Store(0) })
	g := New()
	made, err := g.Create(game.Session{Identifier: "slots", Game: "air", Mode: "furball", Capacity: 120, Seed: 2,
		Parameters: map[string]any{"bots": 99.0}})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	i := made.(*instance)
	defer i.Close()

	if i.bots == 0 {
		t.Fatal("no bots created; the test would pass vacuously")
	}
	for _, slot := range i.slots() {
		if slot > slot_most {
			t.Errorf("bot at slot %d: the shooter byte's high bit is the round's kind", slot)
		}
		// The other half of the bound: bots must stay ABOVE the player range,
		// or Join overwrites one of them (the collision air.go:215 describes).
		if slot < 120 {
			t.Errorf("bot at slot %d is inside the 120-slot player range", slot)
		}
	}
}

// TestSnapshotSkipsBotCores: a bot's core payload is never built. tick.go sends
// each connected player only cores[their own slot], and a bot has no link and
// no players entry, so a core built for one was encoded and dropped - a 114-word
// encode plus a ~570-byte buffer per bot per snapshot, ninety-nine times over at
// 20 Hz. Humans see bots through the pose blob, not through a core.
func TestSnapshotSkipsBotCores(t *testing.T) {
	g := New()
	made, err := g.Create(game.Session{Identifier: "cores", Game: "air", Mode: "furball", Capacity: 4, Seed: 3,
		Parameters: map[string]any{"bots": map[string]any{"expert": 3.0}}})
	if err != nil {
		t.Fatal(err)
	}
	i := made.(*instance)
	defer i.Close() // the bot budget is process-wide (BOTS_MAXIMUM); leaking it starves later tests
	if _, err := i.Join(game.Player{Name: "human", Slot: 0}); err != nil {
		t.Fatal(err)
	}
	i.Step(1, nil)
	blob := i.Snapshot(1)
	cores, found := blob["cores"].(map[int]any)
	if !found {
		t.Fatal("the snapshot carried no cores map")
	}
	bots := 0
	for slot, a := range i.aircraft {
		if !a.bot {
			continue
		}
		bots++
		if _, built := cores[slot]; built {
			t.Errorf("slot %d is a bot and got a core nothing can read", slot)
		}
	}
	if bots == 0 {
		t.Fatal("no bots in the roster: the assertion above proved nothing")
	}
	if _, built := cores[0]; !built {
		t.Error("the human's own core is missing - the early-out went too far")
	}
}

// TestSpentCountsWithoutTheCheat: expenditure is recorded in every match, not
// only cheated ones. The counter was written INSIDE the ammunition cheat's
// branch, so in an ordinary fight it stayed zero while its own comment claimed
// it answered "how much did he shoot" - and the obvious repair (delete it and
// read rounds-ammunition) is impossible, because under the cheat the magazine
// refills and that difference is exactly zero. So the write moves out instead.
func TestSpentCountsWithoutTheCheat(t *testing.T) {
	i := build(t, "furball", map[string]any{"bots": 1.0}, 1)
	if i.cheat.ammunition {
		t.Fatal("this fixture must NOT enable the ammunition cheat")
	}
	a := i.aircraft[0]
	before := a.ammunition
	steady := map[string]any{"throttle": 0.85, "fire": true}
	for tick := 1; tick <= 60*2; tick++ {
		i.Step(uint64(tick), map[int][]game.Input{0: {{Sequence: uint32(tick), Data: steady}}})
	}
	if a.ammunition == before {
		t.Fatal("the trigger was held for two seconds and no rounds left the magazine")
	}
	if a.spent != before-a.ammunition {
		t.Errorf("spent = %d, want %d (rounds that left the magazine)", a.spent, before-a.ammunition)
	}
}

// TestBreakup: a jet the flight model has flown somewhere no airframe goes is
// ended as a break-up, where it was last whole. A state that is not a number
// used to live on as a ghost: never in the sea, never struck, and a joust with
// one never finished. Two bots, so the joust starts at creation.
func TestBreakup(t *testing.T) {
	joust := func() (*instance, int, int) {
		made, err := (&Air{}).Create(game.Session{Identifier: "breakup", Game: "air", Mode: "joust", Seed: 4,
			Parameters: map[string]any{"missiles": false, "bots": map[string]any{"expert": 2.0}}})
		if err != nil {
			t.Fatal(err)
		}
		i := made.(*instance)
		for tick := uint64(0); tick < 60; tick++ {
			i.Step(tick, nil)
		}
		slots := i.slots()
		i.events = i.events[:0]
		return i, slots[0], slots[1]
	}
	broken := func(i *instance, victim int) map[string]any {
		for _, event := range i.events {
			if event["kind"] == "kill" && event["slot"] == victim {
				return event
			}
		}
		return nil
	}
	for _, injury := range []struct {
		name  string
		apply func(s *flight.State)
	}{
		{"a spin no airframe survives", func(s *flight.State) { s.Omega = flight.Vec3{Y: 30} }},
		{"a speed that is not a number", func(s *flight.State) { s.Velocity.X = math.NaN() }},
	} {
		i, victim, other := joust()
		state := &i.aircraft[victim].model.State
		injury.apply(state)
		was := state.Position
		i.Step(60, nil)
		if i.aircraft[victim].alive {
			t.Fatalf("%s: the jet is still alive", injury.name)
		}
		event := broken(i, victim)
		if event == nil || event["cause"] != "breakup" {
			t.Fatalf("%s: no break-up kill in the events: %v", injury.name, i.events)
		}
		if at := event["position"].([]float64); (flight.Vec3{X: at[0], Y: at[1], Z: at[2]}).Subtract(was).Length() > 1e-6 { // the bots' frames carry the session there and back each tick, to the last bit or so
			t.Errorf("%s: the break-up is at %v, want where the jet was whole, %v", injury.name, at, was)
		}
		if p := i.aircraft[victim].model.State.Position; math.IsNaN(p.Length()) {
			t.Errorf("%s: the dead jet is left at %v", injury.name, p)
		}
		for tick := uint64(61); tick < 60*60 && !i.finished; tick++ {
			i.Step(tick, nil) // through the wreckage's fall: the joust is decided once it can strike no more
		}
		if done, results := i.Finished(); !done || results["winner"] != other {
			t.Errorf("%s: the joust finished %v, %v; want the other jet's win", injury.name, done, results)
		}
		if !i.aircraft[other].alive {
			t.Errorf("%s: the other jet died with it", injury.name)
		}
	}
	// And a healthy jet is left alone: a real roll is four radians a second.
	i, victim, _ := joust()
	i.aircraft[victim].model.State.Omega = flight.Vec3{X: 4}
	i.Step(60, nil)
	if !i.aircraft[victim].alive || broken(i, victim) != nil {
		t.Error("a jet rolling at 4 rad/s was ended as a break-up")
	}
}

// TestInputBypass: the wire's "bypass" is the ANTI SKID switch OFF, and a
// sample without it (an older client) keeps the brakes protected (#114).
func TestInputBypass(t *testing.T) {
	if in := input(map[string]any{"brake": true, "bypass": true}); !in.Brake || !in.Bypass {
		t.Errorf("brake and bypass sent: got brake %v bypass %v", in.Brake, in.Bypass)
	}
	if in := input(map[string]any{"brake": true}); in.Bypass {
		t.Error("a sample without bypass must leave anti-skid on")
	}
}

// TestInputRetract: the wire's "retract" is the LAUNCH BAR switch at RETRACT,
// and a sample without it (an older client) keeps the bar extended, so the crew
// still hook it up as they always have.
func TestInputRetract(t *testing.T) {
	if in := input(map[string]any{"retract": true}); !in.Retract {
		t.Error("retract sent: the bar must read retracted")
	}
	if in := input(map[string]any{"launch": true}); in.Retract {
		t.Error("a sample without retract must leave the bar extended")
	}
}

// TestInputUnlocked: the wire's "unlocked" is the wing fold handle out of
// LOCK, and a sample without it (an older client) keeps the wings spread and
// locked, the ailerons with them.
func TestInputUnlocked(t *testing.T) {
	if in := input(map[string]any{"unlocked": true}); !in.Unlocked {
		t.Error("THE POINT: unlocked sent: the wings must read unlocked")
	}
	if in := input(map[string]any{"flap": 2.0}); in.Unlocked {
		t.Error("a sample without unlocked must leave the wings locked")
	}
}

// TestInputSteering: the wire's "steering" is the nosewheel steering mode,
// -1 off, 0 LOW, +1 HI, rounded and clamped; a sample without it (an older
// client) keeps LOW.
func TestInputSteering(t *testing.T) {
	for _, c := range []struct {
		sent any
		want int
	}{{1.0, 1}, {-1.0, -1}, {0.0, 0}, {0.4, 0}, {0.6, 1}, {5.0, 1}, {-3.0, -1}} {
		if in := input(map[string]any{"steering": c.sent}); in.Steering != c.want {
			t.Errorf("steering %v read as %d, want %d", c.sent, in.Steering, c.want)
		}
	}
	if in := input(map[string]any{}); in.Steering != 0 {
		t.Errorf("absent steering read as %d, want LOW (0)", in.Steering)
	}
}

// TestInputSystems: the wire's "emergency" is the gear handle turned and
// pulled, and "wing" and "centre" the EXT TANKS switches (-1 STOP, 0 NORM, +1
// ORIDE, clamped); a sample without them (an older client) keeps the normal
// gear and the normal transfer. MECH ON is never taken from the wire
// (TestClientJudgesNoFailures).
func TestInputSystems(t *testing.T) {
	in := input(map[string]any{"emergency": true, "mechanical": true, "wing": -1.0, "centre": 5.0})
	if !in.Emergency || in.Mechanical || in.Transfer != [2]int{-1, 1} {
		t.Errorf("sent: emergency %v mechanical %v transfer %v, want true, false and [-1 1]", in.Emergency, in.Mechanical, in.Transfer)
	}
	if in := input(map[string]any{}); in.Emergency || in.Mechanical || in.Transfer != [2]int{} {
		t.Errorf("absent: emergency %v mechanical %v transfer %v, want the zero values", in.Emergency, in.Mechanical, in.Transfer)
	}
}

// TestInputSpinCool (#141): the wire's "spin" is the spin recovery switch at
// RCVY and "uncooled" the IR COOL switch at OFF; a sample without them (an
// older client) keeps NORM and a cooled seeker.
func TestInputSpinCool(t *testing.T) {
	if in := input(map[string]any{"spin": true, "uncooled": true}); !in.Spin || !in.Uncooled {
		t.Errorf("sent: spin %v uncooled %v, want both", in.Spin, in.Uncooled)
	}
	if in := input(map[string]any{}); in.Spin || in.Uncooled {
		t.Errorf("absent: spin %v uncooled %v, want neither", in.Spin, in.Uncooled)
	}
}

// TestInputReversions: the wire's "onspeed" is the pitch trim's reset to
// on-speed, "reverted" the loss of mission computer 1, and "held" the wing fuel
// INTR WING holds, kg and never negative; a sample without them (an older
// client) resets nothing, keeps the limiter's schedules and holds no fuel.
// TestSighted: the 9M seeker's line while the pilot's helmet slaves it (#103)
// comes as a world azimuth and elevation in hundredths of a degree, two whole
// numbers in range, or not at all.
func TestSighted(t *testing.T) {
	if v, ok := sighted(map[string]any{"seeker": []any{int64(9000), int64(0)}}); !ok || math.Abs(v.Z-1) > 1e-9 || math.Abs(v.X) > 1e-9 || math.Abs(v.Y) > 1e-9 {
		t.Errorf("[9000 0] reads %+v %v, want +z", v, ok)
	}
	if v, ok := sighted(map[string]any{"seeker": []any{uint64(0), int64(-4500)}}); !ok || math.Abs(v.X-math.Sqrt(0.5)) > 1e-9 || math.Abs(v.Y+math.Sqrt(0.5)) > 1e-9 {
		t.Errorf("[0 -4500] reads %+v %v, want 45° down along +x", v, ok)
	}
	for _, bad := range []any{nil, []any{}, []any{int64(1)}, []any{int64(18001), int64(0)}, []any{int64(0), int64(-9001)}, []any{0.5, int64(0)}, []any{"x", int64(0)}, []any{math.NaN(), int64(0)}, []any{int64(1), int64(2), int64(3)}} {
		if _, ok := sighted(map[string]any{"seeker": bad}); ok {
			t.Errorf("%v reads as a line", bad)
		}
	}
	if _, ok := sighted(map[string]any{}); ok {
		t.Error("a sample without one reads as a line")
	}
}

// TestAcquireSlaved: with the helmet slaving the seeker it has the jet nearest
// the line the pilot looks along inside its 2.5° field - off the nose cone if
// need be, but inside the 40° gimbal - and not a nearer jet the nose cone
// holds; without, the nose cone as before.
func TestAcquireSlaved(t *testing.T) {
	i := build(t, "furball", map[string]any{"missiles": true}, 3)
	shooter := &i.aircraft[0].model.State
	forward, right := shooter.Attitude.Rotate(flight.Vec3{X: 1}), shooter.Attitude.Rotate(flight.Vec3{Z: 1})
	off := func(degrees float64) flight.Vec3 {
		r := degrees * math.Pi / 180
		return forward.Scale(math.Cos(r)).Add(right.Scale(math.Sin(r)))
	}
	put := func(slot int, degrees, distance float64) {
		s := &i.aircraft[slot].model.State
		s.Position = shooter.Position.Add(off(degrees).Scale(distance))
		s.Attitude, s.Velocity = shooter.Attitude, shooter.Velocity // going away: the tailpipe toward the shooter
	}
	look := func(degrees float64) {
		v := off(degrees)
		a, e := math.Round(math.Atan2(v.Z, v.X)*180/math.Pi*100), math.Round(math.Asin(v.Y)*180/math.Pi*100)
		i.aircraft[0].sight, i.aircraft[0].slaved = sighted(map[string]any{"seeker": []any{a, e}})
	}
	put(1, 35, 1500)
	put(2, 60, 20000) // out of it
	if got := i.acquire(0, i.aircraft[0]); got != -1 {
		t.Errorf("unslaved, 35° off the nose: acquired %d, want none (the 30° cone)", got)
	}
	look(35)
	if got := i.acquire(0, i.aircraft[0]); got != 1 {
		t.Errorf("looking at the jet 35° off the nose: acquired %d, want 1", got)
	}
	look(39)
	if got := i.acquire(0, i.aircraft[0]); got != -1 {
		t.Errorf("looking 4° past it: acquired %d, want none (the 2.5° field)", got)
	}
	put(2, 5, 800) // nearer, in the nose cone
	look(35)
	if got := i.acquire(0, i.aircraft[0]); got != 1 {
		t.Errorf("looking at the far jet with a nearer one on the nose: acquired %d, want 1", got)
	}
	i.aircraft[0].slaved = false
	if got := i.acquire(0, i.aircraft[0]); got != 2 {
		t.Errorf("unslaved with a jet on the nose: acquired %d, want 2", got)
	}
	put(1, 35, 1500)
	put(2, 36.5, 1500) // two inside the field: the one nearest the line, whichever comes first
	look(35.2)
	if got := i.acquire(0, i.aircraft[0]); got != 1 {
		t.Errorf("two jets in the field: acquired %d, want 1, nearest the line", got)
	}
	look(36.3)
	if got := i.acquire(0, i.aircraft[0]); got != 2 {
		t.Errorf("two jets in the field: acquired %d, want 2, nearest the line", got)
	}
	put(2, 60, 20000)
	put(1, 45, 1500)
	look(45)
	if got := i.acquire(0, i.aircraft[0]); got != -1 {
		t.Errorf("looking at a jet 45° off the nose: acquired %d, want none (the 40° gimbal)", got)
	}
}

// TestAcquireEarthCentred: in a match laid as the server lays one,
// Earth-centred, the seeker's line is read as a direction of that frame - the
// client must send it so. The same line given in the jet's own tangent frame,
// the engine's, as the client once sent it, points the seeker nowhere near the
// target, and every round it fires leaves unguided. The scene frame the other
// tests fly in shares the tangent frame's axes near its anchor, which is why
// they never saw the difference.
func TestAcquireEarthCentred(t *testing.T) {
	was := setting
	setting.Frame, setting.Chart = flight.Frame{}, flight.Frame{}
	defer func() { setting = was }()
	i := build(t, "furball", map[string]any{"missiles": true}, 2)
	if !i.environment.Theatre().Same(flight.Earth) {
		t.Fatalf("the session is laid in %v, want the Earth-centred frame", i.environment.Theatre())
	}
	shooter := &i.aircraft[0].model.State
	forward, right := shooter.Attitude.Rotate(flight.Vec3{X: 1}), shooter.Attitude.Rotate(flight.Vec3{Z: 1})
	r := 20 * math.Pi / 180
	target := &i.aircraft[1].model.State
	target.Position = shooter.Position.Add(forward.Scale(math.Cos(r) * 1500)).Add(right.Scale(math.Sin(r) * 1500))
	target.Attitude, target.Velocity = shooter.Attitude, shooter.Velocity // going away: the tailpipe toward the shooter
	look := func(v flight.Vec3) {
		v = v.Normalize()
		a, e := math.Round(math.Atan2(v.Z, v.X)*180/math.Pi*100), math.Round(math.Asin(v.Y)*180/math.Pi*100)
		i.aircraft[0].sight, i.aircraft[0].slaved = sighted(map[string]any{"seeker": []any{a, e}})
	}
	look(target.Position.Subtract(shooter.Position))
	if got := i.acquire(0, i.aircraft[0]); got != 1 {
		t.Errorf("a line in the match's own frame, at the jet 20° off the nose: acquired %d, want 1", got)
	}
	level := i.environment.Theatre().Level(shooter.Position)
	look(level.Local(target.Position).Subtract(level.Local(shooter.Position)))
	if got := i.acquire(0, i.aircraft[0]); got != -1 {
		t.Errorf("the same line in the jet's tangent frame: acquired %d, want none - the frames do not differ here and the test proves nothing", got)
	}
}

// radar_earth is radar_pair laid as the server lays a match, Earth-centred,
// where y is up nowhere: at Midway its +Y points west and a jet's y is some
// -258 km. Its radar jet is a human's, and compass poses it at the scene's
// anchor, 3,000 m up with its nose on a heading (degrees from east toward
// north), and the other jet the given distance out along that heading and
// that high, flying a course read the same way.
func radar_earth(t *testing.T) (i *instance, a *craft, own int, slot int, compass func(heading, distance, altitude, course float64)) {
	t.Helper()
	was := setting
	setting.Frame, setting.Chart = flight.Frame{}, flight.Frame{}
	t.Cleanup(func() { setting = was })
	i, a, c, slot := radar_pair(t)
	if !i.environment.Theatre().Same(flight.Earth) {
		t.Fatalf("the session is laid in %v, want the Earth-centred frame", i.environment.Theatre())
	}
	a.bot = false // the reporting jet stands for a human
	for s, k := range i.aircraft {
		if k == a {
			own = s
		}
	}
	under := flight.Place{Latitude: scene.Latitude, Longitude: scene.Longitude, Altitude: 3000}
	compass = func(heading, distance, altitude, course float64) {
		angle := heading * math.Pi / 180
		point, level := scene.Sea(distance*math.Cos(angle), -distance*math.Sin(angle))
		laid(i, a, under, angle, 250)
		laid(i, c, scene.Place(point.Add(level.Rotate(flight.Vec3{Y: altitude}))), course*math.Pi/180, 250)
	}
	return i, a, own, slot, compass
}

// TestHumanLockEarthCentred (#551): locks() holds every human's STT at the top
// of the server's step, in the session's own frame, Earth-centred. Read off
// the frame's y, the sea stood behind every jet east of the radar at Midway
// and behind none west of it: a lock on a jet level with it to the east lost
// a third of its range and one crossing it was starved by the notch, while a
// jet crossing low over the sea to the west held. Each is read level under
// the radar, whichever way it looks.
func TestHumanLockEarthCentred(t *testing.T) {
	i, a, own, slot, compass := radar_earth(t)
	held := func(heading, distance, altitude, course float64, ticks uint64) bool {
		compass(heading, distance, altitude, course)
		i.Radar(own, 1, -1, 0) // each case a fresh lock
		i.Radar(own, 2, slot, 0)
		for tick := uint64(1); tick <= ticks; tick++ {
			i.locks(tick)
		}
		return a.emitter == 2 && a.lock == slot
	}
	for _, heading := range []float64{0, 90, 180, 270} {
		if !held(heading, 20000, 3000, heading+90, radar_memory+2) {
			t.Errorf("looking %.0f degrees from east: a lock on a jet level with the radar 20 km out, crossing it with the sky behind him, was starved", heading)
		}
		if held(heading, 20000, 300, heading+90, radar_memory+2) {
			t.Errorf("looking %.0f degrees from east: a lock on a jet crossing low over the sea 20 km out outlasted the radar's memory, the notch never starving it", heading)
		}
		if !held(heading, 90000, 3000, heading, 1) {
			t.Errorf("looking %.0f degrees from east: a lock on a jet level with the radar 90 km out, going away, was dropped: with the sky behind him a lock holds him to 116 km", heading)
		}
	}
}

// TestTwsShotEarthCentred (#553): a human's TWS shot is taken where scanned
// says his search paints the jet, judged in the session's own frame,
// Earth-centred. Read off the frame's y, at Midway the notch refused a shot
// at a jet crossing level with him to the east and the sea took a third of
// the search's range there, while a jet crossing low over the sea to the west
// painted. Each is read level under the radar, whichever way he looks.
func TestTwsShotEarthCentred(t *testing.T) {
	i, a, own, slot, compass := radar_earth(t)
	painted := func(heading, distance, altitude, course float64) bool {
		compass(heading, distance, altitude, course)
		i.Radar(own, 1, -1, 0)
		_, ok := i.scanned(a, slot)
		return ok
	}
	for _, heading := range []float64{0, 90, 180, 270} {
		if !painted(heading, 20000, 3000, heading+90) {
			t.Errorf("looking %.0f degrees from east: his search does not paint a jet level with him 20 km out, crossing with the sky behind him", heading)
		}
		if painted(heading, 20000, 300, heading+90) {
			t.Errorf("looking %.0f degrees from east: his search paints a jet crossing low over the sea 20 km out, in the notch", heading)
		}
		if !painted(heading, 80000, 3000, heading) {
			t.Errorf("looking %.0f degrees from east: his search does not paint a jet level with him 80 km out, going away: with the sky behind him it paints one to 101 km", heading)
		}
	}
}

// TestFox3HuntsEarthCentred (#560): a VISUAL round hunting its boresight on the
// server takes the jet its seeker sees, asked in the session's own frame,
// Earth-centred: a jet crossing ahead of it level is taken, whichever way it
// flies, and one crossing 5 degrees below its path, the sea behind him, is
// not.
func TestFox3HuntsEarthCentred(t *testing.T) {
	earth := flight.Between(scene, flight.Earth)
	up := earth.Vector(flight.Vec3{Y: 1})
	for _, heading := range []float64{0, 90, 180, 270} {
		for _, c := range []struct {
			name  string
			below float64 // degrees under the round's path
			taken bool
		}{{"level with it", 0, true}, {"against the sea", 5, false}} {
			i := &instance{aircraft: map[int]*craft{}, environment: flight.Environment{Seed: 1}, missiles: true, started: true}
			angle := heading * math.Pi / 180
			path := earth.Vector(flight.Vec3{X: math.Cos(angle), Z: -math.Sin(angle)})
			for slot := 0; slot < 2; slot++ {
				m := flight.New(aircraft.Get("fa18c"), i.environment, flight.World{Sea: 0})
				m.State = flight.Level(m, earth.Point(flight.Vec3{Y: 8000}), path, 260, 2500)
				i.aircraft[slot] = &craft{model: m, alive: true, lock: -1}
			}
			i.release3(0, i.aircraft[0], -1, nil)
			m := i.flying[len(i.flying)-1]
			m.radar.Velocity = path.Scale(m.radar.Velocity.Length()) // flying level in still air, its circle about the level: the jet's alpha would tip it toward the sky
			side := path.Cross(up).Normalize()
			e := c.below * math.Pi / 180
			line := path.Scale(math.Cos(e)).Subtract(up.Scale(math.Sin(e))).Normalize()
			jet := &i.aircraft[1].model.State
			jet.Position, jet.Velocity = m.radar.Position.Add(line.Scale(12000)), side.Scale(250)
			if got := i.sought(m, 0); (got == 1) != c.taken {
				t.Errorf("a round hunting %.0f degrees from east, a jet crossing 12 km ahead %s: took %d, want taken %v", heading, c.name, got, c.taken)
			}
		}
	}
}

// TestStepSighted: the session takes the seeker's line from each batch's newest
// sample, as it takes the status, and a batch whose newest sample has none
// leaves the seeker on the nose cone.
func TestStepSighted(t *testing.T) {
	i := build(t, "furball", map[string]any{"missiles": true}, 2)
	i.Step(1, map[int][]game.Input{0: {{Sequence: 1, Data: map[string]any{}}, {Sequence: 2, Data: map[string]any{"seeker": []any{int64(9000), int64(0)}}}}})
	if a := i.aircraft[0]; !a.slaved || math.Abs(a.sight.Z-1) > 1e-9 {
		t.Errorf("newest carries one: slaved %v sight %+v", a.slaved, a.sight)
	}
	i.Step(2, map[int][]game.Input{0: {{Sequence: 3, Data: map[string]any{"seeker": []any{int64(9000), int64(0)}}}, {Sequence: 4, Data: map[string]any{}}}})
	if i.aircraft[0].slaved {
		t.Error("newest carries none: still slaved")
	}
}

func TestInputReversions(t *testing.T) {
	in := input(map[string]any{"onspeed": true, "reverted": true, "held": 312.5})
	if !in.Onspeed || in.Reverted || in.Held != 312.5 {
		t.Errorf("sent: onspeed %v reverted %v held %v, want true, false (never taken from the wire) and 312.5", in.Onspeed, in.Reverted, in.Held)
	}
	if in := input(map[string]any{"held": -40.0}); in.Held != 0 {
		t.Errorf("a negative held reads %v, want 0", in.Held)
	}
	if in := input(map[string]any{}); in.Onspeed || in.Reverted || in.Held != 0 {
		t.Errorf("absent: onspeed %v reverted %v held %v, want the zero values", in.Onspeed, in.Reverted, in.Held)
	}
}

// TestDispenserLoad: a match loads the dispenser's cartridges in the ratio its
// default programme releases them, and arms every jet with that load - the bots
// it creates, a human who joins, and the single-player bandit at creation and
// at each spawn - so a BVR jet carries the radar round's chaff first and a
// heaters-only jet nothing but flares.
func TestDispenserLoad(t *testing.T) {
	for _, c := range []struct {
		weapons       string
		beyond        bool
		flares, chaff int
	}{{"open", true, 24, 36}, {"open", false, 36, 24}, {"fox2", true, 60, 0}, {"fox2", false, 60, 0}, {"guns", false, 60, 0}} {
		if flares, chaff := load(c.weapons, c.beyond); flares != c.flares || chaff != c.chaff {
			t.Errorf("%s, beyond %v: loads %d flares and %d chaff, want %d and %d", c.weapons, c.beyond, flares, chaff, c.flares, c.chaff)
		}
	}
	for _, c := range []struct {
		name          string
		mode          string
		parameters    map[string]any
		flares, chaff int
	}{
		{"a BVR joust", "joust", map[string]any{"weapons": "open", "start": "bvr", "bots": map[string]any{"expert": 1.0}}, 24, 36},
		{"a joust from the merge", "joust", map[string]any{"weapons": "open", "bots": map[string]any{"expert": 1.0}}, 36, 24},
		{"an open furball", "furball", map[string]any{"weapons": "open", "bots": map[string]any{"expert": 1.0}}, 36, 24},
		{"a heaters-only furball", "furball", map[string]any{"weapons": "fox2", "bots": map[string]any{"expert": 1.0}}, 60, 0},
	} {
		made, err := New().Create(game.Session{Identifier: "load", Game: "air", Mode: c.mode, Capacity: 16, Seed: 7, Parameters: c.parameters})
		if err != nil {
			t.Fatal(err)
		}
		i := made.(*instance)
		if _, err := i.Join(game.Player{Name: "human", Slot: 0}); err != nil {
			t.Fatal(err)
		}
		if len(i.aircraft) < 2 {
			t.Errorf("%s: %d jets armed, want a bot and the human", c.name, len(i.aircraft))
		}
		for slot, a := range i.aircraft {
			if a.flares != c.flares || a.chaff != c.chaff {
				t.Errorf("%s: slot %d carries %d flares and %d chaff, want %d and %d", c.name, slot, a.flares, a.chaff, c.flares, c.chaff)
			}
		}
		i.Close()
	}
	for _, c := range []struct {
		weapons       string
		hold          bool
		flares, chaff int
	}{{"open", false, 24, 36}, {"fox2", true, 60, 0}, {"guns", true, 60, 0}} {
		b := NewBandit("expert", 1, "", false, c.weapons != "guns", c.weapons, 0, c.hold)
		if b.craft.flares != c.flares || b.craft.chaff != c.chaff {
			t.Errorf("the %s bandit, hold %v, is created with %d flares and %d chaff, want %d and %d", c.weapons, c.hold, b.craft.flares, b.craft.chaff, c.flares, c.chaff)
		}
		b.craft.flares, b.craft.chaff = 0, 0
		b.Spawn(flight.Vec3{Y: 6000}, flight.Vec3{X: 250})
		if b.craft.flares != c.flares || b.craft.chaff != c.chaff {
			t.Errorf("the %s bandit, hold %v, spawns with %d flares and %d chaff, want %d and %d", c.weapons, c.hold, b.craft.flares, b.craft.chaff, c.flares, c.chaff)
		}
	}
}

// TestDispenserFill: a player's jet carries the flares and chaff the player
// chose in the loadout (#233), sent as "chaff" in the join's stores map -
// whole cartridges clamped to the sixty - at its join, at a joust's start and
// at every furball respawn, while the bots, and a join naming no split, keep
// the match's own load.
func TestDispenserFill(t *testing.T) {
	made, err := New().Create(game.Session{Identifier: "fill", Game: "air", Mode: "joust", Capacity: 2, Seed: 7,
		Parameters: map[string]any{"weapons": "open", "start": "bvr", "bots": map[string]any{"expert": 1.0}}})
	if err != nil {
		t.Fatal(err)
	}
	i := made.(*instance)
	for _, c := range []struct {
		raw           map[string]any
		flares, chaff int
	}{
		{nil, 24, 36},
		{map[string]any{"fuel": 9000.0}, 24, 36},
		{map[string]any{"chaff": 50.0}, 10, 50},
		{map[string]any{"chaff": 0.0}, 60, 0}, // all flares is a choice, not an absence
		{map[string]any{"chaff": 12.6}, 47, 13},
		{map[string]any{"chaff": -4.0}, 60, 0},
		{map[string]any{"chaff": 99.0}, 0, 60},
		{map[string]any{"chaff": uint64(30)}, 30, 30},
		{map[string]any{"chaff": math.NaN()}, 24, 36}, // not a number: the match's own, as the client's programme default (#221)
		{map[string]any{"chaff": math.Inf(1)}, 24, 36},
		{map[string]any{"chaff": "36"}, 24, 36},
	} {
		if flares, chaff := i.fill(c.raw); flares != c.flares || chaff != c.chaff {
			t.Errorf("fill(%v) loads %d flares and %d chaff, want %d and %d", c.raw, flares, chaff, c.flares, c.chaff)
		}
	}
	// The joust: the human's split at the join, and again at the start that
	// re-arms both jets the instant the pair is complete.
	if _, err := i.Join(game.Player{Name: "human", Slot: 0, Stores: map[string]any{"chaff": 50.0}}); err != nil {
		t.Fatal(err)
	}
	if !i.started {
		t.Fatal("the joust did not start with the pair complete")
	}
	for slot, a := range i.aircraft {
		want := [2]int{24, 36}
		if !a.bot {
			want = [2]int{10, 50}
		}
		if got := [2]int{a.flares, a.chaff}; got != want {
			t.Errorf("joust slot %d (bot %v) carries %v flares and chaff, want %v", slot, a.bot, got, want)
		}
	}
	i.Close()
	// A furball respawn re-arms the human with his split.
	made, err = New().Create(game.Session{Identifier: "fill", Game: "air", Mode: "furball", Capacity: 8, Seed: 7,
		Parameters: map[string]any{"weapons": "open"}})
	if err != nil {
		t.Fatal(err)
	}
	i = made.(*instance)
	defer i.Close()
	if _, err := i.Join(game.Player{Name: "human", Slot: 0, Stores: map[string]any{"chaff": 8.0}}); err != nil {
		t.Fatal(err)
	}
	a := i.aircraft[0]
	if a.flares != 52 || a.chaff != 8 {
		t.Fatalf("the furball join carries %d flares and %d chaff, want 52 and 8", a.flares, a.chaff)
	}
	a.flares, a.chaff, a.alive, a.wait = 0, 0, false, 0
	i.Step(1, nil)
	if !a.alive || a.flares != 52 || a.chaff != 8 {
		t.Errorf("the furball respawn (alive %v) carries %d flares and %d chaff, want 52 and 8", a.alive, a.flares, a.chaff)
	}
	// A match where nothing radar-guided can be fired loads every jet with
	// flares alone, whatever its player chose, as it clamps his stores to the
	// class (#221): chaff there decoys nothing.
	for _, weapons := range []string{"fox2", "guns"} {
		made, err := New().Create(game.Session{Identifier: "fill" + weapons, Game: "air", Mode: "furball", Capacity: 4, Seed: 7,
			Parameters: map[string]any{"weapons": weapons}})
		if err != nil {
			t.Fatal(err)
		}
		heaters := made.(*instance)
		if flares, chaff := heaters.fill(map[string]any{"chaff": 36.0}); flares != 60 || chaff != 0 {
			t.Errorf("a %s match loads a join asking for 36 chaff with %d flares and %d chaff, want 60 and 0", weapons, flares, chaff)
		}
		heaters.Close()
	}
}

// TestDoctrineFlareKeepsAThird: the flares a bot drops against a jet on its
// six it cannot see stop at a third of the load its match armed it with, the
// rest kept for rounds it actually sees: 12 of an open match's 36, 20 of a
// heaters-only match's 60.
func TestDoctrineFlareKeepsAThird(t *testing.T) {
	const tick = 600
	for _, c := range []struct {
		weapons string
		reserve int
	}{{"open", 12}, {"fox2", 20}} {
		for _, flares := range []int{c.reserve, c.reserve + 1} {
			made, err := New().Create(game.Session{Identifier: "reserve", Game: "air", Mode: "furball", Capacity: 8, Seed: 1,
				Parameters: map[string]any{"weapons": c.weapons, "bots": map[string]any{"superhuman": 1.0}}})
			if err != nil {
				t.Fatal(err)
			}
			i := made.(*instance)
			if _, err := i.Join(game.Player{Name: "human", Slot: 0}); err != nil {
				t.Fatal(err)
			}
			bot := -1
			for slot, a := range i.aircraft {
				if a != nil && a.brain != nil {
					bot = slot
				}
			}
			a, pilot := i.aircraft[bot], i.aircraft[0]
			east := flight.Vec3{X: 200}
			me, him := flight.Vec3{Y: 4000}, flight.Vec3{X: -1500, Y: 4000}
			a.model.State.Position, a.model.State.Velocity, a.model.State.Attitude, a.model.State.Time = me, east, flight.Look(east), float64(tick)/60
			pilot.model.State.Position, pilot.model.State.Velocity, pilot.model.State.Attitude = him, east, flight.Look(east)
			a.brain.known = map[int]*track{0: {when: tick - 30, position: him.Subtract(east.Scale(0.5)), velocity: east, nose: east.Normalize()}}
			a.brain.target = 0
			a.flares, a.flared = flares, 1e9
			i.decide(bot, a, tick)
			if want := flares > c.reserve; a.brain.drop != want {
				t.Errorf("%s: with %d flares left and him unseen 1,500 m on its six, the doctrine flare goes %v, want %v", c.weapons, flares, a.brain.drop, want)
			}
			i.Close()
		}
	}
}

// TestSpentHeaterCoasts (#302): a 9M whose time runs out coasts on, falling,
// its seeker dead, and blows itself up missile_coast seconds later, naming the
// shooter so his client, which flies its own 9Ms, does not burst it twice.
// Before, it vanished in the air the tick its time ran out.
func TestSpentHeaterCoasts(t *testing.T) {
	i, _, m := missileRange(t, flight.Vec3{X: -30000, Y: 3000}, flight.Vec3{X: -200}) // a jet far behind: nothing to guide on
	m.life, m.burn, m.flew = 0.5, 0, 2
	start := m.position
	dt := 1.0 / 60
	gone := -1.0
	for tick := 0; tick < 10*60; tick++ {
		i.pursue(dt, uint64(tick))
		if len(i.flying) == 0 {
			gone = float64(tick+1) * dt
			break
		}
		if float64(tick)*dt > 0.6 && !m.loose {
			t.Fatal("a spent 9M is still guiding")
		}
	}
	if gone < 0.5+missile_coast-0.05 || gone > 0.5+missile_coast+0.05 {
		t.Fatalf("the spent 9M ended %.2f s after launch, want its self-destruct at %.1f s", gone, 0.5+missile_coast)
	}
	if fell := i.environment.Theatre().Altitude(start) - i.environment.Theatre().Altitude(m.position); fell < 50 {
		t.Errorf("the spent 9M fell %.0f m in its four seconds of coasting", fell)
	}
	var burst map[string]any
	for _, event := range i.events {
		if event["kind"] == "destruct" {
			burst = event
		}
	}
	if burst == nil {
		t.Fatal("the spent 9M ended with no destruct event")
	}
	at, _ := burst["position"].([]float64)
	if burst["slot"] != 0 || len(at) != 3 || (flight.Vec3{X: at[0], Y: at[1], Z: at[2]}).Subtract(m.position).Length() > 1e-9 {
		t.Errorf("destruct event %v, want slot 0 and the round's last position %+v", burst, m.position)
	}
}

// TestStrayHeaterDestruct (#302, #290): a spent 9M whose pilot has left, his
// slot taken by a newcomer, bursts with no slot named. Named for its slot, the
// newcomer's client took the burst for one of its own visuals and drew none.
func TestStrayHeaterDestruct(t *testing.T) {
	for _, stray := range []bool{false, true} {
		i, _, m := missileRange(t, flight.Vec3{X: -30000, Y: 3000}, flight.Vec3{X: -200})
		m.launcher = i.aircraft[0]
		if stray {
			m.launcher = &craft{} // the jet that fired it, gone with the pilot who left
		}
		m.life, m.burn, m.flew = 0.1, 0, 2
		for tick := 0; tick < 10*60 && len(i.flying) > 0; tick++ {
			i.pursue(1.0/60, uint64(tick))
		}
		want := 0
		if stray {
			want = -1
		}
		found := false
		for _, event := range i.events {
			if event["kind"] == "destruct" {
				found = true
				if event["slot"] != want {
					t.Errorf("stray %v: destruct names slot %v, want %d", stray, event["slot"], want)
				}
			}
		}
		if !found {
			t.Fatalf("stray %v: the spent 9M ended with no destruct event", stray)
		}
	}
}

// TestLeaveRetiresTheSlot (#556, #557): what a pilot left behind named his
// slot, and the next joiner is seated in it, so the leaver's burst, rounds,
// bombs and last damage credited the newcomer with his kills, or in a teams
// match charged him and his side with friendly fire, and the leaver's fresh
// rounds passed through the newcomer as his own. All of it goes on credited to
// nobody, and his missile still reaches the wire as a stray of its own kind.
func TestLeaveRetiresTheSlot(t *testing.T) {
	for _, mode := range []string{"furball", "teams"} {
		i := build(t, mode, map[string]any{"ground": true}, 4)
		point, up, east := below(i)
		nose := east.Scale(0.5).Subtract(up.Scale(math.Sqrt(0.75)))
		plant(i.aircraft[0], point.Add(up.Scale(3000)))
		plant(i.aircraft[1], point.Add(up.Scale(13)))
		plant(i.aircraft[2], point.Add(east.Scale(2000)).Add(up.Scale(30)))
		plant(i.aircraft[3], point.Add(east.Scale(4000)).Add(up.Scale(30)))
		gone := i.aircraft[0]
		i.clouds = append(i.clouds, battle.Cloud{Point: point, Axis: nose, Up: up, Surface: true, Density: 1.225, Store: "blu111", Shooter: 0, Number: 1})
		i.bombs = append(i.bombs, battle.Bomb{Store: "blu111", Shooter: 0, Number: 2, Met: true, Position: point, Up: up})
		i.rounds = append(i.rounds, battle.Round{Shooter: 0})
		heater := &missile{shooter: 0, launcher: gone, target: 3, number: 7, position: i.aircraft[2].model.State.Position.Add(east.Scale(500)), life: 10, burn: 1}
		i.flying = append(i.flying, heater)
		i.aircraft[2].wounded(0)
		i.Leave(game.Player{Slot: 0})
		if _, err := i.Join(game.Player{Name: "newcomer", Slot: 0, Team: i.aircraft[1].team}); err != nil {
			t.Fatalf("%s: the newcomer's join: %v", mode, err)
		}
		newcomer := i.aircraft[0]
		plant(newcomer, point.Add(up.Scale(3000)))
		score := map[string]int{"red": i.score["red"], "blue": i.score["blue"]}
		if heater.shooter != -1 || i.rounds[0].Shooter != -1 || i.bombs[0].Shooter != -1 || i.clouds[0].Shooter != -1 {
			t.Errorf("%s: after the leave the missile names %d, the round %d, the bomb %d and the burst %d, want -1 for each", mode, heater.shooter, i.rounds[0].Shooter, i.bombs[0].Shooter, i.clouds[0].Shooter)
		}
		if by := credit(i.aircraft[2]); by != -1 {
			t.Errorf("%s: a jet the leaver wounded is credited to slot %d, want nobody", mode, by)
		}
		poses, _ := i.Snapshot(1)["poses"].(map[int]any)
		mine, _ := poses[2].(map[string]any)
		if darts, _ := mine["missiles"].([]byte); len(darts) != dart_record || darts[24]&0x80 != 0 || darts[25]&2 == 0 {
			t.Errorf("%s: the leaver's heater on the wire: %v; want one record, a heater's kind and the stray flag", mode, darts)
		}
		i.events = i.events[:0]
		i.plunge(1)
		burst := false
		for _, event := range i.events {
			if event["kind"] == "burst" {
				burst = true
				if event["slot"] != -1 {
					t.Errorf("%s: the leaver's bomb burst in the name of slot %v, want -1", mode, event["slot"])
				}
			}
		}
		if !burst {
			t.Errorf("%s: the leaver's bomb told no burst", mode)
		}
		exhaust(t, i)
		if kill := killed(i, 1); i.aircraft[1].alive || kill == nil || kill["by"] != -1 {
			t.Errorf("%s: a jet over the leaver's burst: alive %v, kill %v; want it dead by nobody", mode, i.aircraft[1].alive, kill)
		}
		if newcomer.kills != 0 || i.score["red"] != score["red"] || i.score["blue"] != score["blue"] {
			t.Errorf("%s: the newcomer scored %d and the sides %v from %v for the leaver's kill, want nothing", mode, newcomer.kills, i.score, score)
		}
	}
}

// TestSpentHeaterSplashes (#302): a spent 9M low over the water meets the sea
// before its timed fuze, and ends there with no burst.
func TestSpentHeaterSplashes(t *testing.T) {
	i, _, m := missileRange(t, flight.Vec3{X: -30000, Y: 3000}, flight.Vec3{X: -200})
	m.position = m.position.Add(i.environment.Theatre().Up(m.position).Scale(30 - i.environment.Theatre().Altitude(m.position)))
	m.velocity = flight.Vec3{X: 500, Y: -20}
	m.life, m.burn, m.flew = 0.1, 0, 2
	dt := 1.0 / 60
	gone := -1.0
	for tick := 0; tick < 10*60; tick++ {
		i.pursue(dt, uint64(tick))
		if len(i.flying) == 0 {
			gone = float64(tick+1) * dt
			break
		}
	}
	if gone < 0 || gone > 0.1+missile_coast-0.5 {
		t.Fatalf("a spent 9M 30 m over the sea ended at %.2f s, want it in the water well before its self-destruct", gone)
	}
	for _, event := range i.events {
		if event["kind"] == "destruct" {
			t.Errorf("a 9M that met the sea burst: %v", event)
		}
	}
}

// TestOrphanHeaterCoasts (#302): a 9M whose target leaves the session gives
// up its guidance and coasts to its self-destruct, as one out of time does;
// it vanished there before, and it guides on no one who takes the slot.
func TestOrphanHeaterCoasts(t *testing.T) {
	i, _, m := missileRange(t, flight.Vec3{X: 2000, Y: 3000}, flight.Vec3{X: 200})
	m.target = 40 // a slot nobody holds
	dt := 1.0 / 60
	gone := -1.0
	for tick := 0; tick < 10*60; tick++ {
		i.pursue(dt, uint64(tick))
		if len(i.flying) == 0 {
			gone = float64(tick+1) * dt
			break
		}
		if !m.spent() || !m.loose {
			t.Fatalf("a 9M whose target left is still guiding at %.2f s (life %.2f)", float64(tick+1)*dt, m.life)
		}
	}
	if gone < missile_coast-0.05 || gone > missile_coast+0.05 {
		t.Errorf("the 9M whose target left ended %.2f s on, want its self-destruct %.1f s on", gone, missile_coast)
	}
}

// TestSpentHeaterIsSafe (#302): once its time is out the fuse is safe, so a
// spent round passing through a jet does not burst on him.
func TestSpentHeaterIsSafe(t *testing.T) {
	i, target, m := missileRange(t, flight.Vec3{X: 300, Y: 3000}, flight.Vec3{X: 1}) // all but standing in its path, about a second out
	target.condition.Damager = -1
	m.life, m.burn, m.flew = 0.1, 0, 2
	fly(i, target, 3)
	if target.condition.Damager != -1 {
		t.Fatal("a spent 9M burst on the jet it passed through")
	}
	if len(i.flying) != 1 {
		t.Fatal("the spent 9M is gone before its self-destruct")
	}
	if !m.loose {
		t.Error("a 9M spent with the jet in its seeker still reads as tracking: a bot watching it home holds its next shot")
	}
}

// TestSpentAmraamFallsToTheSea (#302): an AIM-120 whose battery is out coasts
// on, Loose, falling, until it meets the sea; no self-destruct. Before, it
// vanished in the air when its battery died.
func TestSpentAmraamFallsToTheSea(t *testing.T) {
	i, _, _ := missileRange(t, flight.Vec3{X: -30000, Y: 3000}, flight.Vec3{X: -200})
	shooter := i.aircraft[0]
	at := flight.Vec3{Y: 400}
	m := &missile{shooter: 0, launcher: shooter, target: -1, position: at, velocity: flight.Vec3{X: 300}, life: round.Battery, number: 9,
		radar: round.New(at, flight.Vec3{X: 300}, nil, i.environment, 0)}
	m.radar.Life = 0.1
	i.flying = []*missile{m}
	dt := 1.0 / 60
	gone := -1.0
	for tick := 0; tick < 60*60; tick++ {
		i.pursue(dt, uint64(tick))
		if len(i.flying) == 0 {
			gone = float64(tick+1) * dt
			break
		}
	}
	if gone < 3 {
		t.Fatalf("the spent AIM-120 ended %.1f s after launch, from 400 m: it did not fall to the sea", gone)
	}
	if altitude := i.environment.Theatre().Altitude(m.position); altitude > 0 {
		t.Errorf("the spent AIM-120 ended %.0f m above the sea", altitude)
	}
	if m.radar.Phase != round.Loose {
		t.Errorf("the spent AIM-120 ended in phase %d, want Loose", m.radar.Phase)
	}
	for _, event := range i.events {
		if event["kind"] == "destruct" {
			t.Error("a spent AIM-120 blew itself up: it has no self-destruct")
		}
	}
}

// TestDartsMarkTheSpent (#302): every round's record says whether its time is
// out, in flag bit 5, so no client warns of a round that can no longer guide.
func TestDartsMarkTheSpent(t *testing.T) {
	i := build(t, "furball", map[string]any{"missiles": true}, 3)
	me := i.aircraft[0]
	at := me.model.State.Position
	live := &missile{shooter: 1, launcher: i.aircraft[1], target: 0, number: 4, position: at.Add(flight.Vec3{X: 3000}), velocity: flight.Vec3{X: -600}, life: 10, burn: 1}
	spent := &missile{shooter: 1, launcher: i.aircraft[1], target: 0, number: 5, position: at.Add(flight.Vec3{X: 4000}), velocity: flight.Vec3{X: -300}, life: -1}
	radar := &missile{shooter: 2, launcher: i.aircraft[2], target: 0, number: 6, position: at.Add(flight.Vec3{X: 5000}), velocity: flight.Vec3{X: -300}, life: -1, radar: &round.Model{Phase: round.Loose}}
	i.flying = []*missile{live, spent, radar}
	poses, _ := i.Snapshot(1)["poses"].(map[int]any)
	mine, _ := poses[0].(map[string]any)
	darts, _ := mine["missiles"].([]byte)
	flags := map[uint16]byte{}
	for k := 0; k+dart_record <= len(darts); k += dart_record {
		flags[binary.LittleEndian.Uint16(darts[k+26:])] = darts[k+25]
	}
	if len(flags) != 3 {
		t.Fatalf("%d records, want 3", len(flags))
	}
	for number, want := range map[uint16]bool{4: false, 5: true, 6: true} {
		if got := flags[number]&32 != 0; got != want {
			t.Errorf("round %d: spent bit %v, want %v (flags %08b)", number, got, want, flags[number])
		}
	}

	// Six spent rounds falling about him leave a live one at him, farther
	// off, its place among the six; his own watched round keeps its place too.
	i.flying = []*missile{live}
	for n := uint64(10); n < 16; n++ {
		i.flying = append(i.flying, &missile{shooter: 1, launcher: i.aircraft[1], target: 0, number: n, position: at.Add(flight.Vec3{X: float64(n) * 10}), velocity: flight.Vec3{X: -300}, life: -1})
	}
	poses, _ = i.Snapshot(2)["poses"].(map[int]any)
	mine, _ = poses[0].(map[string]any)
	darts, _ = mine["missiles"].([]byte)
	found := false
	for k := 0; k+dart_record <= len(darts); k += dart_record {
		found = found || binary.LittleEndian.Uint16(darts[k+26:]) == 4
	}
	if !found {
		t.Error("six spent rounds nearer him pushed the live round at him out of his six darts")
	}
}
