// Mochi world: Bot radar and AMRAAM employment tests (hunt.go).
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package air

import (
	"fmt"
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"world/game"
	"world/games/air/aircraft"
	"world/games/air/flight"
	"world/games/air/round"
)

// TestHuntSilence is the WVR sentinel: in a fox2-pinned furball no bot carries
// an AMRAAM, radiates, locks, or launches one. Every dogfight battery's numbers
// rest on that configuration.
func TestHuntSilence(t *testing.T) {
	made, err := (&Air{}).Create(game.Session{Identifier: "huntsilence", Game: "air", Mode: "furball",
		Capacity: 8, Seed: 3,
		Parameters: map[string]any{"missiles": true, "weapons": "fox2",
			"bots": map[string]any{"expert": 1.0, "intermediate": 1.0}}})
	if err != nil {
		t.Fatal(err)
	}
	i := made.(*instance)
	defer i.Close()
	for _, s := range i.slots() {
		if a := i.aircraft[s]; a != nil && a.bot && a.amraams != 0 {
			t.Fatalf("fox2 bot spawned with %d AMRAAMs — the pinned heater fit changed", a.amraams)
		}
	}
	if testing.Short() {
		t.Skip("the fit is checked; thirty seconds of simulated flight: the full suite (make test) runs it")
	}
	for tick := uint64(0); tick < 60*30; tick++ {
		i.events = i.events[:0]
		i.Step(tick, nil)
		for _, e := range i.events {
			if e["kind"] == "fox3" {
				t.Fatalf("fox3 launched in a fox2 furball at tick %d", tick)
			}
		}
		if tick%60 != 0 {
			continue
		}
		for _, s := range i.slots() {
			if a := i.aircraft[s]; a != nil && a.bot && a.emitter != 0 {
				t.Fatalf("bot in slot %d radiating (emitter %d) in a fox2 furball at tick %d", s, a.emitter, tick)
			}
		}
	}
}

// TestNoviceFiresPairs: the novice fires its AMRAAMs a pair at a time and
// looks before the next - two rounds, then nothing until both have gone
// pitbull or died - so the opening exchange leaves it rounds for the rest of
// the fight, and it spends them: once the look clears it fires its next pair
// at whatever range the fight has closed to. It does not support a pair: once
// both are away its lock goes, and the rounds fly on to their last estimate.
// Both jets in the joust are novices and each is held to every rule.
func TestNoviceFiresPairs(t *testing.T) {
	if testing.Short() {
		t.Skip("minutes of simulated flight: the full suite (make test) runs it")
	}
	made, err := (&Air{}).Create(game.Session{Identifier: "novicepairs", Game: "air", Mode: "joust",
		Seed: 5,
		Parameters: map[string]any{"missiles": true, "start": "bvr",
			"bots": map[string]any{"novice": 2.0}}}) // two novices: each lives long enough to want a second pair
	if err != nil {
		t.Fatal(err)
	}
	i := made.(*instance)
	defer i.Close()
	type record struct {
		first     int    // rounds in the opening volley
		opened    bool   // whether one of them has gone pitbull or died
		paired    uint64 // tick the opening pair's second round left
		supported int    // ticks after the pair, with a round of it in midcourse, that the novice held its lock
		midcourse int    // ... all of them
		volley    int    // rounds away since the novice last had none short of pitbull
		volleys   int    // volleys begun
	}
	novices := map[int]*record{}
	for _, s := range i.slots() {
		if a := i.aircraft[s]; a != nil && a.bot && a.brain.skill.library <= 1 {
			novices[s] = &record{}
		}
	}
	if len(novices) != 2 {
		t.Fatalf("%d novices in the joust, want 2", len(novices))
	}
	pending := func(slot int) int {
		n := 0
		for _, m := range i.flying {
			if m.radar != nil && m.shooter == slot && m.radar.Phase < round.Pitbull {
				n++
			}
		}
		return n
	}
	for tick := uint64(0); tick < 60*240; tick++ {
		living := 0
		for slot, r := range novices {
			if i.aircraft[slot].alive {
				living++
			}
			if pending(slot) == 0 {
				r.volley = 0
			}
		}
		if living < 2 {
			break
		}
		i.events = i.events[:0]
		i.Step(tick, nil)
		for _, e := range i.events {
			slot, _ := e["slot"].(int)
			r := novices[slot]
			if e["kind"] != "fox3" || r == nil {
				continue
			}
			if r.volley++; r.volley == 1 {
				r.volleys++
			}
			if r.volley > 2 {
				t.Fatalf("slot %d: a launch at %.1f s was round %d of a volley, with %d of its rounds short of pitbull: the novice fires a pair and looks", slot, float64(tick)/60, r.volley, pending(slot))
			}
			if !r.opened {
				r.first++
				if r.first == 2 {
					r.paired = tick
				}
			}
		}
		for slot, r := range novices {
			novice := i.aircraft[slot]
			if r.paired > 0 && tick > r.paired+30 && !r.opened {
				for _, m := range i.flying {
					if m.radar != nil && m.shooter == slot && m.radar.Phase < round.Active {
						r.midcourse++
						if novice.emitter == 2 && novice.lock == m.target {
							r.supported++
						}
						break
					}
				}
			}
			if r.first > 0 && !r.opened && pending(slot) < r.first {
				r.opened = true
				if r.first != 2 {
					t.Errorf("slot %d: the opening volley was %d rounds, want a pair", slot, r.first)
				}
				if novice.amraams < 4 {
					t.Errorf("slot %d holds %d AMRAAMs as its pair goes active, want the four the pair left", slot, novice.amraams)
				}
			}
		}
	}
	volleys := 0
	for slot, r := range novices {
		if !r.opened {
			t.Fatalf("slot %d: the novice's opening volley (%d rounds) never went active", slot, r.first)
		}
		if r.midcourse == 0 {
			t.Fatalf("slot %d: the novice's pair was never seen in midcourse after its launch", slot)
		}
		if r.supported > 0 {
			t.Errorf("slot %d held its lock %d of %d ticks with its pair in midcourse: the novice does not support its shots", slot, r.supported, r.midcourse)
		}
		volleys += r.volleys
	}
	if volleys <= len(novices) {
		t.Errorf("the novices fired %d volleys between them in %.0f s: once a pair has gone pitbull or died the novice fires its next", volleys, float64(i.stepped)/60)
	}
}

// TestHuntBvrJoust flies the BVR joust bot-versus-bot and asserts the chain:
// acquisition beyond canopy range, emission discipline per tier, a DLZ-judged
// shot through fox3(), and the round flying with datalink attached.
func TestHuntBvrJoust(t *testing.T) {
	made, err := (&Air{}).Create(game.Session{Identifier: "huntjoust", Game: "air", Mode: "joust",
		Seed: 5,
		Parameters: map[string]any{"missiles": true, "start": "bvr",
			"bots": map[string]any{"novice": 1.0, "superhuman": 1.0}}})
	if err != nil {
		t.Fatal(err)
	}
	i := made.(*instance)
	defer i.Close()
	var novice, machine *craft
	for _, s := range i.slots() {
		a := i.aircraft[s]
		if a == nil || !a.bot {
			continue
		}
		if a.brain.skill.machine {
			machine = a
		} else {
			novice = a
		}
	}
	if novice == nil || machine == nil {
		t.Fatal("joust roster wrong: the pair should be two bots")
	}
	if novice.amraams == 0 || machine.amraams == 0 {
		t.Fatalf("BVR joust bots spawned without AMRAAMs (%d/%d): the open class should arm them", novice.amraams, machine.amraams)
	}
	if _, err := i.Join(game.Player{Name: "third", Slot: 0}); err == nil {
		t.Fatal("a human joined a full bot pair: the joust must stay exactly two combatants")
	}

	launched, datalinked := false, false
	sttNovice := uint64(0)
	for tick := uint64(0); tick < 60*150; tick++ {
		i.events = i.events[:0]
		i.Step(tick, nil)
		for _, e := range i.events {
			if e["kind"] == "fox3" {
				launched = true
			}
		}
		for _, m := range i.flying {
			if m.radar != nil {
				datalinked = true
			}
		}
		if novice.emitter == 2 && sttNovice == 0 {
			sttNovice = tick
		}
		if tick == 600 {
			// Ten seconds in, over a hundred kilometres apart: the novice
			// radiates (its whole syllabus is radiate-and-press), and the
			// disciplined machine holds search — paint on the RWR, but the
			// hard-lock warning withheld until the commit range.
			if novice.alive && novice.emitter < 1 {
				t.Fatalf("novice not radiating ten seconds into a BVR joust (emitter %d)", novice.emitter)
			}
			if machine.model != nil && novice.model != nil {
				if span := i.span(machine.model, novice.model); span > 100000 && machine.emitter == 2 {
					t.Fatalf("the machine holds an STT %.0f km out: the discipline is not withholding the lock", span/1000)
				}
			}
		}
		if launched && datalinked && sttNovice > 0 {
			break
		}
	}
	if sttNovice == 0 {
		t.Fatal("the novice never built an STT in 150 seconds: the radar is not acquiring beyond visual range")
	}
	if !launched {
		t.Fatal("no AMRAAM left a rail in 150 seconds of a BVR joust")
	}
	if !datalinked {
		t.Fatal("a round flew with no radar guidance attached")
	}
	fmt.Printf("bvr joust: novice STT at %.1f s, first launch inside 150 s\n", float64(sttNovice)/60)
}

// TestHuntDefence flies a fixed superhuman attacker against a defender of each
// level over six seeds and measures gradient, not survival: it tracks time
// alive, each inbound round's closest approach, and rounds defeated. Jammer
// trade too.
func TestHuntDefence(t *testing.T) {
	// A doctrine sweep, and gated like the other ten (#222): 4 tiers x 6 seeds
	// x a 300 s limit is 24 full BVR fights, measured at 693 s - more than the
	// 10 minutes Go allows the WHOLE package, so leaving it ungated made
	// `make test` unpassable and presented as a timeout panic mid-fight rather
	// than a named failure.
	//
	// What it uniquely holds is statistical - the tier ladder's two ends, over
	// 24 fights - which is exactly what a sweep is for. The behavioural rule it
	// also happens to check, that no tier arms a jammer against home-on-jam rounds, is
	// covered in full and in milliseconds by TestBotJams below, so nothing fast
	// is lost by moving this behind the gate.
	heavy(t)
	type outcome struct {
		alive    float64 // s the defender lasted (full fight = the limit)
		faced    int     // inbound radar rounds launched at the defender
		settled  int     // rounds that reached a verdict before the fight ended
		defeated int     // rounds that died with the defender still alive
		least    float64 // summed closest approach of settled rounds (m)
	}
	const limit = 300.0
	score := map[string]*outcome{}
	survived := map[string]int{}
	for _, level := range []string{"novice", "intermediate", "expert", "superhuman"} {
		score[level] = &outcome{}
		for seed := uint64(1); seed <= 6; seed++ {
			made, err := (&Air{}).Create(game.Session{Identifier: fmt.Sprintf("defence%s%d", level, seed),
				Game: "air", Mode: "joust", Seed: seed,
				Parameters: map[string]any{"missiles": true, "start": "bvr",
					"bots": func() map[string]any {
						if level == "superhuman" {
							return map[string]any{"superhuman": 2.0}
						}
						return map[string]any{level: 1.0, "superhuman": 1.0}
					}()}})
			if err != nil {
				t.Fatal(err)
			}
			i := made.(*instance)
			var defender, attacker *craft
			for _, s := range i.slots() {
				a := i.aircraft[s]
				if a == nil || !a.bot {
					continue
				}
				// In the equal superhuman pairing the roles are symmetric;
				// take the higher slot as the defender consistently.
				if defender == nil {
					defender = a
				} else {
					attacker = a
				}
			}
			if level != "superhuman" {
				if defender.brain.skill.machine {
					defender, attacker = attacker, defender
				}
			}
			if defender == nil || attacker == nil {
				t.Fatal("defence roster wrong")
			}
			slot := -1
			for _, s := range i.slots() {
				if i.aircraft[s] == defender {
					slot = s
				}
			}
			closest := map[*missile]float64{} // every inbound round's nearest point so far
			resolved := map[*missile]bool{}
			o := score[level]
			for tick := uint64(0); tick < uint64(60*limit); tick++ {
				i.Step(tick, nil)
				if defender.latest.Jammer {
					t.Fatalf("%s armed the jammer against rounds that home on it", level)
				}
				current := map[*missile]bool{}
				if defender.alive && defender.model != nil {
					for _, m := range i.flying {
						if m.radar == nil || m.target != slot {
							continue
						}
						current[m] = true
						_, d := i.bearing(m.position, defender.model.State.Position)
						if prev, ok := closest[m]; !ok || d < prev {
							closest[m] = d
						}
					}
				}
				for m, d := range closest {
					if current[m] || resolved[m] {
						continue
					}
					// The round is gone; the defender's state at retirement
					// is the verdict. The killing round retires unresolved
					// with the defender dead and rightly counts undefeated.
					resolved[m] = true
					o.settled++
					o.least += d
					if defender.alive {
						o.defeated++
					}
				}
				if !defender.alive || defender.model == nil {
					o.alive += float64(tick) / 60
					break
				}
				if attacker.model == nil || !attacker.alive {
					break // the defender won outright: full time credit below
				}
			}
			if defender.alive && defender.model != nil {
				o.alive += limit
				survived[level]++
			}
			o.faced += len(closest)
			i.Close()
		}
	}
	for _, level := range []string{"novice", "intermediate", "expert", "superhuman"} {
		o := score[level]
		mean := 0.0
		if o.settled > 0 {
			mean = o.least / float64(o.settled)
		}
		fmt.Printf("bvr defence vs a superhuman attacker: %-10s alive %5.1f s mean, survived %d/6, rounds faced %2d, defeated %2d/%2d, closest approach %6.0f m mean\n",
			level, o.alive/6, survived[level], o.faced, o.defeated, o.settled, mean)
	}
	// The gates hold the instrument's ends only: the novice must not outlast the
	// machine, and the machine must defeat a larger share of inbound rounds. The
	// middle tiers are reported.
	if score["novice"].alive > score["superhuman"].alive+limit {
		t.Fatalf("defence ladder inverted end to end: novice alive %.0f s total, superhuman %.0f s", score["novice"].alive, score["superhuman"].alive)
	}
	ratio := func(o *outcome) float64 {
		if o.settled == 0 {
			return 0
		}
		return float64(o.defeated) / float64(o.settled)
	}
	if ratio(score["superhuman"]) < ratio(score["novice"])-0.34 {
		t.Fatalf("the machine defeats a smaller share of inbound rounds than the novice: %.2f vs %.2f", ratio(score["superhuman"]), ratio(score["novice"]))
	}
}

// TestHuntSeam: a BVR fight collapsing to WVR hands the flight path to the
// dogfight arbiter cleanly - neither the crank nor the approach may fire
// inside the seam, and the majority of seeds must merge or resolve.
// Never-closing is a real 1-in-6 outcome of symmetric competent BVR, so one
// seed cannot gate it. Seed 24 is the one that cranked five kilometres inside
// the seam on a stale picture.
func TestHuntSeam(t *testing.T) {
	if testing.Short() {
		t.Skip("minutes of simulated flight: the full suite (make test) runs it")
	}
	seeds := []uint64{11, 12, 13, 14, 24}
	closing := 0
	for _, seed := range seeds {
		made, err := (&Air{}).Create(game.Session{Identifier: fmt.Sprintf("seam%d", seed), Game: "air", Mode: "joust", Seed: seed,
			Parameters: map[string]any{"missiles": true, "start": "bvr",
				"bots": map[string]any{"expert": 2.0}}})
		if err != nil {
			t.Fatal(err)
		}
		i := made.(*instance)
		bots := []*craft{}
		for _, s := range i.slots() {
			if a := i.aircraft[s]; a != nil && a.bot {
				bots = append(bots, a)
			}
		}
		if len(bots) != 2 {
			t.Fatal("seam roster wrong")
		}
		closest, resolved := math.MaxFloat64, false
		for tick := uint64(0); tick < 60*480; tick++ {
			// The span the bots DECIDED on: the crank gate reads the range at
			// the top of the tick, and a head-on pair closes some eight metres
			// before the step is over — judged after the step, a crank at
			// 10,005 m read as one at 9,997.
			before := i.span(bots[0].model, bots[1].model)
			i.Step(tick, nil)
			if bots[0].model == nil || bots[1].model == nil || !bots[0].alive || !bots[1].alive {
				resolved = true
				break
			}
			span := i.span(bots[0].model, bots[1].model)
			if span < closest {
				closest = span
			}
			for _, a := range bots {
				if before < radar_seam && (a.brain.cranked == tick || a.brain.approach == tick) {
					t.Fatalf("seed %d: a BVR leg (the crank or the approach) fired %.0f m inside the merge seam at tick %d", seed, before, tick)
				}
			}
		}
		if resolved || closest <= 2000 {
			closing++
		}
		fmt.Printf("seam seed %d: closest approach %.0f m, resolved %v\n", seed, closest, resolved)
		i.Close()
	}
	if closing < 3 {
		t.Fatalf("only %d of %d seeds merged or resolved in eight minutes: degenerate never-closing play", closing, len(seeds))
	}
}

// TestBotJams (#246, #256, #337): against rounds that home on a jammer no tier
// sets its jammer to XMIT, whatever paints it or flies at it, in a match with
// radar rounds or without. Driven through single player's bandit, the real
// path from the mirror's lock and the menace words to the knob and the
// emission.
func TestBotJams(t *testing.T) {
	type outcome struct {
		armed, radiated bool // on any tick
	}
	fly := func(level, weapons string, locked bool, rounds func(tick int) []float64) outcome {
		b := NewBandit(level, 1, "", false, true, weapons, 0, false)
		b.Spawn(flight.Vec3{X: 20000, Y: 8000}, flight.Vec3{X: -240})
		b.craft.amraams = 0 // the knob alone: no shot of its own to change the picture
		player := flight.New(b.craft.model.Airframe, b.arena.environment, flight.World{Sea: sea})
		player.State = flight.Level(player, flight.Vec3{Y: 8000}, flight.Vec3{X: 1}, 260, fuel)
		words := make([]float64, flight.Size)
		player.State.Encode(words)
		var got outcome
		for tick := 0; tick < 120; tick++ {
			b.Mirror(words, false, true, locked)
			b.Menace(rounds(tick))
			b.Step()
			got.armed = got.armed || b.craft.latest.Jammer
			got.radiated = got.radiated || b.Loud()
		}
		return got
	}
	none := func(int) []float64 { return nil }
	// A round 12 km off the bandit's nose flying at it at 900 m/s.
	at := func(phase int) func(int) []float64 {
		return func(int) []float64 {
			return menace(flight.Vec3{X: 8000, Y: 8000}, flight.Vec3{X: 900}, 0, float64(phase))
		}
	}
	threats := map[string]func(int) []float64{"nothing in the air": none, "a seeker on it": at(round.Pitbull), "a guided round": at(round.Midcourse)}
	for _, level := range []string{"novice", "intermediate", "expert", "superhuman"} {
		for _, weapons := range []string{"open", "fox2"} {
			for name, rounds := range threats {
				for _, locked := range []bool{true, false} {
					if got := fly(level, weapons, locked, rounds); got.armed || got.radiated {
						t.Errorf("the %s in a %s match, %s, locked %v: armed %v, radiated %v; it never jams at rounds that home on it", level, weapons, name, locked, got.armed, got.radiated)
					}
				}
			}
		}
	}
}

// TestRadiatePaints (#221): a jet's jammer at XMIT answers a hostile STT and a
// seeker that is looking for it or holding it, and nothing else. A Loose
// round has nothing in its seeker: counted, a round that had missed kept a
// bot's jammer radiating, and the beacon turned the round back onto it. A
// teammate's radar is no threat. And a fresh life radiates nothing until a
// threat paints it.
// TestIncomingPaints (#221): a round is incoming only while its seeker paints
// the jet, Active or Pitbull, and closing; a Loose round is ballistic, and the
// bot that beamed and chaffed it while jam() called no launch for it held two
// pictures of one round.
func TestIncomingPaints(t *testing.T) {
	i := build(t, "furball", map[string]any{"missiles": true}, 3)
	position, velocity := flight.Vec3{Y: 3000}, flight.Vec3{X: 250}
	for _, c := range []struct {
		phase int
		want  bool
	}{{round.Midcourse, false}, {round.Active, true}, {round.Pitbull, true}, {round.Loose, false}} {
		m := &missile{position: flight.Vec3{X: 9000, Y: 3000}, velocity: flight.Vec3{X: -900}, radar: &round.Model{Phase: c.phase}}
		if got := i.incoming(m, position, velocity); got != c.want {
			t.Errorf("a closing round at phase %d: incoming %v, want %v", c.phase, got, c.want)
		}
	}
	gone := &missile{position: flight.Vec3{X: -2000, Y: 3000}, velocity: flight.Vec3{X: -900}, radar: &round.Model{Phase: round.Active}}
	if i.incoming(gone, position, velocity) {
		t.Error("a round gone by is incoming")
	}
}

func TestRadiatePaints(t *testing.T) {
	loud := func(team string, phase int, locked bool) bool {
		i := build(t, "furball", map[string]any{"missiles": true}, 3)
		a, b := i.aircraft[1], i.aircraft[2]
		a.team, b.team = "blue", team
		a.latest.Jammer = true
		if locked {
			b.emitter, b.lock = 2, 1
		}
		if phase >= 0 {
			i.flying = append(i.flying, &missile{shooter: 2, target: 1, radar: &round.Model{Phase: phase}})
		}
		i.radiate(1, a, 100)
		return a.loud
	}
	if !loud("red", -1, true) {
		t.Error("a hostile STT did not make the jammer at XMIT radiate")
	}
	if loud("blue", -1, true) {
		t.Error("a teammate's STT made the jammer radiate")
	}
	for _, c := range []struct {
		phase int
		want  bool
	}{{round.Midcourse, false}, {round.Active, true}, {round.Pitbull, true}, {round.Loose, false}} {
		if got := loud("red", c.phase, false); got != c.want {
			t.Errorf("a round at phase %d: radiating %v, want %v", c.phase, got, c.want)
		}
	}
	i := build(t, "furball", map[string]any{"missiles": true}, 3)
	a := i.aircraft[1]
	a.loud, a.painted = true, 50
	a.arm(i.dispenser())
	if a.loud || a.painted != 0 {
		t.Errorf("a fresh life starts radiating %v, painted at %d: want silent and never painted", a.loud, a.painted)
	}
}

// TestBanditStarvesOnTheJammer: single player's bandit holds its STT on the
// player as a server bot does, and loses it the same way. The client says when
// the player's jammer radiates (Radiate, from the mirror's flags), and outside
// burnthrough the lock starves to memory and drops; quiet, it holds.
func TestBanditStarvesOnTheJammer(t *testing.T) {
	held := func(loud bool) float64 { // seconds the lock held once the jammer began, up to eight
		b := NewBandit("novice", 1, "", false, true, "open", 0, false)
		b.Spawn(flight.Vec3{X: 30000, Y: 8000}, flight.Vec3{X: -250})
		b.craft.amraams = 0 // the radar alone: with rounds the novice fires its pair once locked and lets the lock go by its own doctrine
		player := flight.New(b.craft.model.Airframe, b.arena.environment, flight.World{Sea: sea})
		player.State = flight.Level(player, flight.Vec3{Y: 8000}, flight.Vec3{X: 1}, 250, fuel)
		words := make([]float64, flight.Size)
		began := -1
		for tick := 0; tick < 60*30; tick++ {
			player.State.Position = player.State.Position.Add(player.State.Velocity.Scale(1.0 / 60))
			player.State.Encode(words)
			b.Mirror(words, false, true, false)
			locked := b.craft.emitter == 2 && b.craft.lock == 0
			if began < 0 && locked {
				began = tick
			}
			b.Radiate(loud && began >= 0)
			b.Step()
			if began >= 0 {
				if b.craft.emitter != 2 || b.craft.lock != 0 {
					return float64(tick-began) / 60
				}
				if tick-began >= 60*8 {
					return 8
				}
			}
		}
		t.Fatal("the bandit never locked the player head-on from 30 km")
		return 0
	}
	memory := float64(radar_memory) / 60
	if s := held(true); s < memory || s > memory+0.5 {
		t.Errorf("the player's jammer radiating from outside burnthrough: the bandit's lock held %.2f s, want its %.0f s memory", s, memory)
	}
	if s := held(false); s < 8 {
		t.Errorf("the player quiet: the bandit's lock dropped after %.2f s", s)
	}
}

// radar_pair parks a BVR joust's two bots for the radar tests: the novice,
// which never withholds its lock, at the origin with its nose east at 250 m/s
// and 3,000 m, searching; the machine where each test puts it.
func radar_pair(t *testing.T) (*instance, *craft, *craft, int) {
	t.Helper()
	made, err := (&Air{}).Create(game.Session{Identifier: "huntradar", Game: "air", Mode: "joust", Seed: 5,
		Parameters: map[string]any{"missiles": true, "start": "bvr",
			"bots": map[string]any{"novice": 1.0, "superhuman": 1.0}}})
	if err != nil {
		t.Fatal(err)
	}
	i := made.(*instance)
	t.Cleanup(i.Close)
	var a, c *craft
	slot := -1
	for _, s := range i.slots() {
		if k := i.aircraft[s]; k != nil && k.bot {
			if k.brain.skill.machine {
				c, slot = k, s
			} else {
				a = k
			}
		}
	}
	if a == nil || c == nil {
		t.Fatal("joust roster wrong: the pair should be two bots")
	}
	a.model.State.Position = flight.Vec3{Y: 3000}
	a.model.State.Velocity = flight.Vec3{X: 250}
	a.model.State.Attitude = flight.Quat{W: 1}
	a.emitter, a.lock = 1, -1
	return i, a, c, slot
}

func park(c *craft, position flight.Vec3, velocity flight.Vec3) {
	c.model.State.Position, c.model.State.Velocity = position, velocity
}

// curved is the point x metres east of Midway along the sea, y above it: a
// jet that far off at that height on the curved earth.
func curved(x, y float64) flight.Vec3 {
	point, level := scene.Sea(x, 0)
	return point.Add(level.Rotate(flight.Vec3{Y: y}))
}

// TestRadarDetection holds the bot's radar to the pilot's: the cases are
// radar.test.ts's, on the same numbers, with every jet at its height above
// the curved sea.
func TestRadarDetection(t *testing.T) {
	i, a, c, _ := radar_pair(t)
	const nm = 1852.0
	at := func(y, x float64) float64 {
		park(c, curved(x, y), flight.Vec3{Z: 250}) // on the beam
		return i.detection(a, c)
	}
	// The published range is where half the looks paint: 44 nm nose-on, 55 nm
	// beam-on, with the sky behind.
	park(c, curved(38*nm, 3000), flight.Vec3{X: -272})
	if p := probability(44*nm, i.detection(a, c)); math.Abs(p-0.5) > 1e-4 {
		t.Errorf("paint odds nose-on at 44 nm: %.3f, want even", p)
	}
	if p := probability(55*nm, at(3000, 15*nm)); math.Abs(p-0.5) > 1e-4 {
		t.Errorf("paint odds beam-on at 55 nm: %.3f, want even", p)
	}
	clear := at(3000, 15*nm)
	// On the curved earth a jet due east is not quite on the beam of a
	// southbound one, so the aspect moves the range by centimetres; the sea
	// behind a target takes a third of it.
	if d := at(2999, 15*nm); math.Abs(d-clear) > 1 {
		t.Errorf("a metre below at 15 nm paid %.3f of its range: the sky is behind it", 1-d/clear)
	}
	if d, level := at(2900, 40*nm), at(3000, 40*nm); math.Abs(d-level) > 1 {
		t.Errorf("a hundred metres below at 40 nm paid %.3f of its range: the sky is still behind it", 1-d/level)
	}
	if d := at(500, 15*nm); math.Abs(d-clear*0.65) > 1 {
		t.Errorf("far below against the sea: %.1f nm, want %.1f", d/nm, clear*0.65/nm)
	}
	if d := at(3000, 60*nm); math.Abs(d-clear) > 1 {
		t.Errorf("level at 60 nm paid %.3f of its range: the earth's curve is still above the horizon's dip", 1-d/clear)
	}
	low := flight.Vec3{Y: 300} // at 1,000 ft the horizon is 62 km off
	if k := round.Clutter(i.environment, low, curved(130000, 300)); k <= 0.5 {
		t.Errorf("a jet level with us at 130 km from 300 m: clutter %.2f, want the sea behind it", k)
	}
	if k := round.Clutter(i.environment, low, curved(20000, 300)); k != 0 {
		t.Errorf("a jet level with us at 20 km from 300 m: clutter %.2f, want the sky", k)
	}
	last := clear
	for y := 3000.0; y >= 0; y -= 10 {
		now := at(y, 15*nm)
		if now > last+1e-6 || last-now > 0.05*clear {
			t.Fatalf("descending through the horizon at %.0f m the range stepped from %.1f to %.1f nm", y, last/nm, now/nm)
		}
		last = now
	}
	if p := probability(10*nm, 40*nm); math.Abs(p-0.97) > 1e-9 {
		t.Errorf("paint odds well inside: %.2f, want 0.97", p)
	}
	if p := probability(39*nm, 40*nm); p >= 0.25 {
		t.Errorf("paint odds at the edge: %.2f, want under a quarter", p)
	}
	if p := probability(41*nm, 40*nm); p != 0 {
		t.Errorf("paint odds beyond the detection range: %.2f, want none", p)
	}
}

// TestRadarNotch: the notch is the target's own speed along the line of sight
// with the sea behind it, as the pilot's radar and the seeker have it - not the
// two jets' closure, and not a beam with the sky behind it.
func TestRadarNotch(t *testing.T) {
	i, a, c, _ := radar_pair(t)
	look := func() bool { // any look in ten frames
		for tick := uint64(0); tick < 10*radar_frame; tick += radar_frame {
			if i.painted(a, c, tick) {
				return true
			}
		}
		return false
	}
	park(c, flight.Vec3{X: 30000, Y: 300}, flight.Vec3{Z: 250}) // beaming low, the sea behind it, a radar that flies straight at it
	if look() {
		t.Error("a beaming target against the sea painted: its own speed along the line of sight is nil, the notch")
	}
	park(c, flight.Vec3{X: 30000, Y: 3000}, flight.Vec3{Z: 250}) // the same beam level with the radar: the sky behind it
	if !look() {
		t.Error("a beaming target with the sky behind it never painted: nothing shares its doppler")
	}
	park(c, flight.Vec3{X: 30000, Y: 3000}, flight.Vec3{X: 250}) // running away at the radar's own speed
	if !look() {
		t.Error("a dragging target at 30 km never painted: the jets' closure is nil, but its own speed along the line of sight is not")
	}
	park(c, flight.Vec3{X: 30000, Y: 3000}, flight.Vec3{X: -250})
	if !look() {
		t.Error("a hot target at 30 km never painted")
	}
	park(c, flight.Vec3{X: 90 * 1852, Y: 3000}, flight.Vec3{X: -250})
	if look() {
		t.Error("a hot target at 90 nm painted, twice past its 44 nm detection range")
	}
}

// TestRadarMemory: a lock starved by the notch coasts four seconds on memory,
// then drops, as the pilot's STT does; a lock that tracks holds.
func TestRadarMemory(t *testing.T) {
	i, a, c, slot := radar_pair(t)
	b := a.brain
	b.target = slot
	park(c, flight.Vec3{X: 30000, Y: 3000}, flight.Vec3{X: -250})
	b.known[slot] = &track{when: 0, position: c.model.State.Position, velocity: c.model.State.Velocity}
	i.hunt(0, a, 1)
	if a.emitter != 2 || a.lock != slot {
		t.Fatalf("no STT on a hot target at 30 km (emitter %d, lock %d)", a.emitter, a.lock)
	}
	park(c, flight.Vec3{X: 30000, Y: 300}, flight.Vec3{Z: 250}) // into the notch, beaming low against the sea
	for tick := uint64(2); tick <= 2+radar_memory; tick++ {
		i.hunt(0, a, tick)
		if a.emitter != 2 || a.lock != slot {
			t.Fatalf("the starved lock dropped %.2f s in, inside the %d s memory", float64(tick-2)/60, radar_memory/60)
		}
	}
	i.hunt(0, a, 3+radar_memory)
	if a.emitter == 2 {
		t.Fatalf("the starved lock outlasted its %d s memory", radar_memory/60)
	}
}

// TestRadarJammer: a target radiating its jammer from outside burnthrough
// starves the lock as the notch does, four seconds on memory and then gone, as
// the pilot's STT has it; inside burnthrough the echo wins and the lock holds,
// and a quiet target at the same range is tracked throughout.
func TestRadarJammer(t *testing.T) {
	hold := func(span float64, loud bool) float64 { // seconds the lock held, up to the memory and a second past it
		i, a, c, slot := radar_pair(t)
		b := a.brain
		b.target = slot
		park(c, flight.Vec3{X: span, Y: 3000}, flight.Vec3{X: -250})
		b.known[slot] = &track{when: 0, position: c.model.State.Position, velocity: c.model.State.Velocity}
		i.hunt(0, a, 1)
		if a.emitter != 2 || a.lock != slot {
			t.Fatalf("no STT on a hot target at %.0f m (emitter %d, lock %d)", span, a.emitter, a.lock)
		}
		c.loud = loud
		for tick := uint64(2); tick <= 2+radar_memory+60; tick++ {
			park(c, flight.Vec3{X: span, Y: 3000}, flight.Vec3{X: -250}) // held at the range under test
			i.hunt(0, a, tick)
			if a.emitter != 2 || a.lock != slot {
				return float64(tick-2) / 60
			}
		}
		return float64(radar_memory+60) / 60
	}
	memory := float64(radar_memory) / 60
	if s := hold(30000, true); s <= memory || s > memory+0.1 {
		t.Errorf("a jammer at 30 km held the lock %.2f s, want its %.0f s memory and no longer", s, memory)
	}
	if s := hold(30000, false); s <= memory+0.5 {
		t.Errorf("a quiet target at 30 km lost the lock after %.2f s", s)
	}
	if s := hold(round.Burnthrough-1000, true); s <= memory+0.5 {
		t.Errorf("a jammer inside burnthrough broke the lock after %.2f s: the echo wins there", s)
	}
}

// TestJammerHolds: a jammer at XMIT radiates while a lock holds its jet and for
// jam_hold after, then falls quiet; unarmed it never radiates, and a fresh
// life forgets the last one's paint.
func TestJammerHolds(t *testing.T) {
	i, a, c, slot := radar_pair(t)
	c.latest.Jammer = true
	a.emitter, a.lock = 2, slot
	i.radiating(100)
	if !c.loud {
		t.Fatal("an armed jammer under a lock is quiet")
	}
	a.emitter, a.lock = 1, -1
	for tick := uint64(101); tick <= 100+jam_hold; tick++ {
		if i.radiating(tick); !c.loud {
			t.Fatalf("the jammer fell quiet %.2f s after the lock dropped, inside its %d s hold", float64(tick-100)/60, jam_hold/60)
		}
	}
	if i.radiating(101 + jam_hold); c.loud {
		t.Fatalf("the jammer radiated past its %d s hold", jam_hold/60)
	}
	c.latest.Jammer = false
	a.emitter, a.lock = 2, slot
	if i.radiating(200); c.loud {
		t.Fatal("a jammer at REC radiated")
	}
	c.arm(i.dispenser())
	c.latest.Jammer = true
	a.emitter, a.lock = 1, -1
	if i.radiating(201); c.loud {
		t.Fatal("a fresh life radiated on the last life's paint")
	}
}

// TestJammerHearsWhileListening: a set at OFF or STBY hears nothing, so a paint
// then is not remembered, and the set switched to XMIT inside the hold stays
// quiet until it is painted again; a paint heard at REC is remembered, and the
// same switch radiates at once. An older client never reports its set deaf, and
// it hears every paint as it always did. The client's countermeasures.ts
// radiating() keeps the same memory.
func TestJammerHearsWhileListening(t *testing.T) {
	i, a, c, slot := radar_pair(t)
	set := func(flags uint64) status {
		next, ok := reported(map[string]any{"status": []any{flags}})
		if !ok {
			t.Fatalf("a status of flags %d was not read", flags)
		}
		return next
	}
	remembered := func(heard status, tick uint64) bool {
		c.arm(i.dispenser())
		c.status, c.latest = heard, flight.Inputs{}
		a.emitter, a.lock = 2, slot
		i.radiating(tick)
		a.emitter, a.lock = 1, -1
		c.status, c.latest = set(7), flight.Inputs{Jammer: true}
		i.radiating(tick + 3*60)
		return c.loud
	}
	if remembered(set(7|32), 1000) {
		t.Error("a paint at STBY was remembered: the set at XMIT three seconds on radiated")
	}
	if !remembered(set(7), 2000) {
		t.Error("a paint heard at REC was forgotten: the set at XMIT three seconds on was quiet")
	}
	if !remembered(status{}, 3000) {
		t.Error("a paint an older client's set heard was forgotten")
	}
}

// TestJammerKeepsTheLockDown: a radar starved by a jammer outside burnthrough
// cannot take its lock straight back once the memory drops it. The jammer
// holds on past the drop, so the lock comes back only once it falls quiet,
// and is starved again within the memory: the bot holds it for about a third
// of the time, where it once dropped it for a single tick in every four
// seconds.
func TestJammerKeepsTheLockDown(t *testing.T) {
	i, a, c, slot := radar_pair(t)
	b := a.brain
	b.target = slot
	c.latest.Jammer = true
	span := 30000.0
	park(c, flight.Vec3{X: span, Y: 3000}, flight.Vec3{X: -250})
	b.known[slot] = &track{when: 0, position: c.model.State.Position, velocity: c.model.State.Velocity}
	held, drops, total := 0, 0, 0
	for tick := uint64(1); tick <= 36*60; tick++ {
		park(c, flight.Vec3{X: span, Y: 3000}, flight.Vec3{X: -250}) // held at the range under test
		was := a.emitter == 2 && a.lock == slot
		i.radiating(tick)
		i.hunt(0, a, tick)
		now := a.emitter == 2 && a.lock == slot
		if now {
			held++
		}
		if was && !now {
			drops++
		}
		total++
	}
	share := float64(held) / float64(total)
	cycle := float64(radar_memory) / float64(radar_memory+jam_hold)
	if share > cycle+0.05 {
		t.Errorf("the jammed bot held its lock %.0f%% of 36 s, want about %.0f%%: the jammer is not keeping it down", 100*share, 100*cycle)
	}
	if drops < 2 {
		t.Errorf("the lock dropped %d times in 36 s: want the cycle of memory and hold, at least twice", drops)
	}
}

// TestJammedShot: a bot whose STT a jammer outside burnthrough denies shoots
// from its search track, as the pilot shoots a jamming bot from his TWS
// (#266): no lock lit for his RWR, and its round handed the track, not where
// he is. Only on a jammer, outside burnthrough and inside its scan cone, on
// its own radar's track: one a look has refreshed inside radar_track, and its
// radar, not only its eyes, has painted inside it.
func TestJammedShot(t *testing.T) {
	setup := func(span float64) (*instance, *craft, *craft, int) {
		i, a, c, slot := radar_pair(t)
		i.merged = true
		a.brain.target = slot
		a.release = 100
		c.latest.Jammer, c.loud = true, true
		park(c, flight.Vec3{X: span, Y: 3000}, flight.Vec3{X: -250})
		return i, a, c, slot
	}
	// searched: what the bot may shoot from
	i, a, c, slot := setup(15000)
	a.brain.known[slot] = &track{when: 100, position: c.model.State.Position, velocity: c.model.State.Velocity, painted: 101}
	if track, ok := i.searched(a, slot, 100+60); !ok || track.Position.X != 15000-250 {
		t.Errorf("a jammer 15 km off on a track a second old: searched %v at x %.0f, want the track carried on to x 14750", ok, track.Position.X)
	}
	if _, ok := i.searched(a, slot, 100+radar_track+1); ok {
		t.Error("shot from a track no look has refreshed inside radar_track")
	}
	c.loud = false
	if _, ok := i.searched(a, slot, 160); ok {
		t.Error("shot from the search track at a jet not jamming: its STT is there to be had")
	}
	c.loud = true
	a.brain.known[slot].heard = true
	if _, ok := i.searched(a, slot, 160); ok {
		t.Error("shot from a track heard on the radio: its own radar has not seen him")
	}
	a.brain.known[slot].heard = false
	a.emitter = 0
	if _, ok := i.searched(a, slot, 160); ok {
		t.Error("shot from a silent radar's picture")
	}
	a.emitter = 1
	park(c, flight.Vec3{X: 8000, Y: 3000}, flight.Vec3{X: -250})
	if _, ok := i.searched(a, slot, 160); ok {
		t.Error("shot from the search track inside burnthrough, where his echo beats the jamming and the STT holds")
	}
	park(c, flight.Vec3{X: -15000, Y: 3000}, flight.Vec3{X: 250})
	a.brain.known[slot] = &track{when: 100, position: c.model.State.Position, velocity: c.model.State.Velocity, painted: 101}
	if _, ok := i.searched(a, slot, 160); ok {
		t.Error("shot from the search track at a jammer 15 km behind, outside the cone its search scans")
	}

	// Its radar's own look: a jammer 10.5 km ahead, inside the canopy's reach
	// and outside burnthrough, seen by eye with the radar silent for the look,
	// is no track to shoot from; once its radar has painted him, he is.
	i, a, c, slot = setup(10500)
	a.emitter = 0
	i.decide(0, a, 200)
	a.emitter = 1
	if seen, found := a.brain.known[slot]; !found || seen.when != 200 {
		t.Fatal("the bot did not see a jet 10.5 km ahead")
	}
	if _, ok := i.searched(a, slot, 200); ok {
		t.Error("shot from a track only its eyes made: its radar never painted him")
	}
	a.brain.target = slot // the jet it shoots at: perception keeps the radar's look at him alone
	i.decide(0, a, 400)
	if _, ok := i.searched(a, slot, 400); !ok {
		t.Error("no shot from the search track on a jammer its radar painted 10.5 km ahead")
	}

	// the shot: a track 400 m off where he is, refreshed each look
	i, a, c, slot = setup(15000)
	before := a.amraams
	var shot *missile
	for tick := uint64(1); tick <= 10*60 && shot == nil; tick++ {
		park(c, flight.Vec3{X: 15000, Y: 3000}, flight.Vec3{X: -250})
		c.loud = true
		a.brain.known[slot] = &track{when: tick, position: c.model.State.Position.Add(flight.Vec3{Z: 400}), velocity: c.model.State.Velocity, painted: tick + 1}
		i.hunt(0, a, tick)
		if a.emitter == 2 {
			t.Fatalf("tick %d: an STT on a jammer 15 km off, which never forms", tick)
		}
		for _, m := range i.flying {
			if m.shooter == 0 && m.radar != nil {
				shot = m
			}
		}
	}
	if shot == nil {
		t.Fatal("no shot in 10 s from the search track at a jammer 15 km off, inside the zone: the bot has no answer to his jamming")
	}
	if a.amraams != before-1 || shot.target != slot {
		t.Errorf("the shot spent %d rounds at slot %d, want one at %d", before-a.amraams, shot.target, slot)
	}
	if shot.radar.Phase != 0 || math.Abs(shot.radar.Estimate.Z-400) > 1 {
		t.Errorf("the round left in phase %d with its estimate %.0f m off his line, want a datalinked round handed the track 400 m off where he is", shot.radar.Phase, shot.radar.Estimate.Z)
	}
}

// TestHuntFliesTheEcho: a bot whose lock the jammer starves fights from its
// radar's last fed echo carried on, not from where the target is.
func TestHuntFliesTheEcho(t *testing.T) {
	i, a, c, slot := radar_pair(t)
	b := a.brain
	b.target = slot
	c.latest.Jammer = true
	park(c, flight.Vec3{X: 30000, Y: 3000, Z: 2000}, flight.Vec3{X: -250}) // turned 2 km off the line since the echo
	b.known[slot] = &track{when: 0, position: c.model.State.Position, velocity: c.model.State.Velocity}
	a.emitter, a.lock = 2, slot
	a.fix = echo{prey: c, position: flight.Vec3{X: 31000, Y: 3000}, velocity: flight.Vec3{X: -250}, time: c.model.State.Time - 2}
	i.radiating(1)
	i.hunt(0, a, 1)
	if b.notching == 0 || a.lock != slot {
		t.Fatalf("the jammer did not leave the lock on memory: notching %d, lock %d", b.notching, a.lock)
	}
	if want := a.fix.at(c.model.State.Time).Position; b.contact.Subtract(want).Length() > 1e-6 {
		t.Fatalf("the starved bot fought from %+v, want its echo carried on, %+v", b.contact, want)
	}
}

// TestRadarHold: a lock acquires inside the detection range and, once held,
// holds out to radar_hold of it; the cone and the notch gate both.
func TestRadarHold(t *testing.T) {
	i, a, c, _ := radar_pair(t)
	park(c, flight.Vec3{X: 58 * 1852, Y: 3000}, flight.Vec3{X: -250}) // past the 54.5 nm nose-on detection edge, inside 1.15 of it
	if i.trackable(a, c, false, 1) {
		t.Error("a lock acquired at 58 nm, past the 54.5 nm detection edge")
	}
	if !i.trackable(a, c, true, 1) {
		t.Error("a held lock dropped at 58 nm, inside 1.15 of the detection edge")
	}
	park(c, flight.Vec3{X: 64 * 1852, Y: 3000}, flight.Vec3{X: -250})
	if i.trackable(a, c, true, 1) {
		t.Error("a held lock survived at 64 nm, past 1.15 of the detection edge")
	}
	park(c, flight.Vec3{X: -20000, Y: 3000}, flight.Vec3{X: 250}) // behind the radar
	if i.trackable(a, c, false, 1) {
		t.Error("a lock acquired on a target behind the gimbal")
	}
	park(c, flight.Vec3{X: 20000, Y: 300}, flight.Vec3{Z: 250})
	if i.trackable(a, c, false, 1) {
		t.Error("a fresh lock acquired on a target in the notch")
	}
	park(c, flight.Vec3{X: 20000, Y: 3000}, flight.Vec3{Z: 250})
	if !i.trackable(a, c, false, 1) {
		t.Error("no lock on a beaming target with the sky behind it")
	}
}

// TestRadarCounterfire: a bot forced onto the defensive answers each round it
// knows was fired at it with one of its own before it turns away (#313). The
// machine, which shoots from TWS, fires off its search track and lights no
// STT, and holds its fire on a stale track; the intermediate fires off its STT,
// which a target in the notch denies it, or off its search track against a
// jammer (#266). One answer a round, its own still guided at him or not, a
// second from its last launch, none from the novice, and none at a track
// carried on behind the jet past his turn. Off
// the nose the reach shrinks, to three quarters of the zone at the cone's edge.
func TestRadarCounterfire(t *testing.T) {
	var carried *flight.Vec3 // where its search track has him, when not where he is
	answer := func(library int, position, velocity flight.Vec3, painted uint64, jamming bool) (*instance, *craft, bool) {
		i, c, a, self := radar_pair(t) // the machine answers the novice
		slot := -1
		for _, s := range i.slots() {
			if i.aircraft[s] == c {
				slot = s
			}
		}
		i.merged = true
		a.brain.skill.library = library
		a.model.State.Position, a.model.State.Velocity, a.model.State.Attitude = flight.Vec3{Y: 3000}, flight.Vec3{X: 250}, flight.Quat{W: 1}
		a.emitter, a.lock = 1, -1
		park(c, position, velocity)
		c.latest.Jammer, c.loud = jamming, jamming
		a.brain.target, a.brain.alerted = slot, 1
		a.brain.known[slot] = &track{when: 100, position: c.model.State.Position, velocity: c.model.State.Velocity, painted: painted}
		if carried != nil {
			a.brain.known[slot].position = *carried
		}
		inbound := round.New(flight.Vec3{X: -4000, Y: 3000}, flight.Vec3{X: 900}, nil, flight.Environment{Frame: scene, Chart: scene}, 0) // an active round closing from behind
		i.flying = append(i.flying, &missile{radar: inbound, shooter: slot, target: self, position: inbound.Position, velocity: inbound.Velocity, life: 60, number: 1})
		before := a.amraams
		i.assail(self, a, 100)
		i.counterfire(self, a, 100)
		return i, a, a.amraams < before
	}
	off := flight.Vec3{X: math.Cos(55 * math.Pi / 180), Z: math.Sin(55 * math.Pi / 180)} // 55 degrees off the nose, inside the cone it scans
	closing := off.Scale(-250)                                                           // coming at it down the line
	reach := func(span float64) float64 {
		_, a, _ := answer(4, off.Scale(span).Add(flight.Vec3{Y: 3000}), closing, 0, false)
		return round.Ladder(fired(a), round.Target{Position: off.Scale(span).Add(flight.Vec3{Y: 3000}), Velocity: closing}, a.model.Environment, a.model.State.Time).Max
	}
	away, beam := flight.Vec3{X: 250}, flight.Vec3{Z: 250}
	i, a, fired := answer(4, flight.Vec3{X: 12000, Y: 3000}, away, 101, false)
	if !fired {
		t.Fatal("the machine did not answer a round at it with the target 12 km off on its search track")
	}
	if a.emitter == 2 {
		t.Error("the machine's answer lit an STT: it shoots from TWS")
	}
	before := a.amraams
	self, other := -1, -1
	for _, s := range i.slots() {
		if i.aircraft[s] == a {
			self = s
		} else if i.aircraft[s] != nil {
			other = s
		}
	}
	a.release = 2 // its second since the answer gone: only the count holds it
	i.assail(self, a, 200)
	i.counterfire(self, a, 200)
	if a.amraams != before || a.brain.launches != 1 {
		t.Errorf("the machine answered one round twice: %d rounds left of %d, %d fired", a.amraams, before, a.brain.launches)
	}
	// A second round at it is owed a second of its own, the first still
	// guided at him: a round for each round (owed).
	var ours *missile
	for _, m := range i.flying {
		if m.shooter == self && m.radar != nil {
			ours = m
		}
	}
	if ours == nil || ours.target != other {
		t.Fatalf("the machine's answer is not in the air at him: %+v", ours)
	}
	second := round.New(flight.Vec3{X: -4000, Y: 3000}, flight.Vec3{X: 900}, nil, flight.Environment{Frame: scene, Chart: scene}, 0)
	i.flying = append(i.flying, &missile{radar: second, shooter: other, target: self, position: second.Position, velocity: second.Velocity, life: 60, number: 2})
	a.release = 0.5
	i.assail(self, a, 210)
	i.counterfire(self, a, 210)
	if a.amraams != before {
		t.Error("the machine answered a second round half a second after its last launch")
	}
	a.release = 2
	i.counterfire(self, a, 220)
	if a.amraams != before-1 || a.brain.launches != 2 {
		t.Errorf("its first answer still guided at him, a second from its last launch the machine left the second round unanswered: %d rounds left of %d, %d fired", a.amraams, before, a.brain.launches)
	}
	a.release = 2
	i.counterfire(self, a, 230)
	if a.amraams != before-1 {
		t.Error("the machine answered the second round twice")
	}
	if _, _, fired := answer(4, flight.Vec3{X: 12000, Y: 3000}, away, 0, false); fired {
		t.Error("the machine answered off a track its radar never painted")
	}
	far := 0.9 * reach(0.9*reach(20000))
	if far < 20000 {
		t.Fatalf("the zone 55 degrees off the nose reaches %.0f m: too short to tell its shrink", far/0.9)
	}
	if _, _, fired := answer(4, off.Scale(far).Add(flight.Vec3{Y: 3000}), closing, 101, false); fired {
		t.Errorf("the machine answered a target 55 degrees off its nose at 0.9 of the zone's maximum, %.0f m: the reach shrinks off the nose", far)
	}
	if _, _, fired := answer(4, off.Scale(0.6*far/0.9).Add(flight.Vec3{Y: 3000}), closing, 101, false); !fired {
		t.Error("the machine did not answer a target 55 degrees off its nose at 0.6 of the zone's maximum")
	}
	carried = &flight.Vec3{X: -1000, Y: 3000, Z: 5000}
	if _, _, fired := answer(4, flight.Vec3{X: 12000, Y: 3000}, away, 101, false); fired {
		t.Error("the machine answered at its search track carried on behind its wing, with him ahead")
	}
	carried = nil
	if _, _, fired := answer(1, flight.Vec3{X: 6000, Y: 3000}, away, 101, false); fired {
		t.Error("the novice answered a round at it: it never counterfires")
	}
	if _, _, fired := answer(2, flight.Vec3{X: 10000, Y: 300}, beam, 101, false); fired {
		t.Error("the intermediate answered a beaming target against the sea: it sits in the notch, where no STT holds")
	}
	_, a, fired = answer(2, flight.Vec3{X: 6000, Y: 3000}, away, 101, false)
	if !fired || a.emitter != 2 {
		t.Errorf("the intermediate's answer at a target running away at 6 km: fired %v, emitter %d, want a round off its STT", fired, a.emitter)
	}
	_, a, fired = answer(2, flight.Vec3{X: 12000, Y: 3000}, away, 101, true)
	if !fired || a.emitter == 2 {
		t.Errorf("the intermediate's answer at a jammer 12 km off: fired %v, emitter %d, want a round off its search track and no STT, which his jamming denies", fired, a.emitter)
	}
}

// machine_pair is radar_pair from the machine's side: the superhuman, which
// shoots from TWS, at 3,000 m flying east, its slot, and the novice and its
// slot.
func machine_pair(t *testing.T) (*instance, *craft, int, *craft, int) {
	t.Helper()
	i, c, a, self := radar_pair(t)
	slot := -1
	for _, s := range i.slots() {
		if i.aircraft[s] == c {
			slot = s
		}
	}
	i.merged = true
	a.model.State.Position, a.model.State.Velocity, a.model.State.Attitude = flight.Vec3{Y: 3000}, flight.Vec3{X: 250}, flight.Quat{W: 1}
	a.emitter, a.lock = 1, -1
	a.brain.target = slot
	return i, a, self, c, slot
}

// TestAssailHearsTheLaunch: a bot knows a round was fired at it as its
// warning receiver would (#313): one that left the rail under the shooter's
// lock on it, or one whose seeker has woken, and the wake it times from the
// seeker's. One fired off a TWS trackfile, leaving the rail or in midcourse,
// it does not know, and a teammate's round that took it is no attack.
func TestAssailHearsTheLaunch(t *testing.T) {
	i, a, self, c, slot := machine_pair(t)
	park(c, flight.Vec3{X: 40000, Y: 3000}, flight.Vec3{X: -250})
	env := flight.Environment{Frame: scene, Chart: scene}
	toward := &round.Target{Position: a.model.State.Position, Velocity: a.model.State.Velocity}
	locked := round.New(flight.Vec3{X: 40000, Y: 3000}, flight.Vec3{X: -500}, toward, env, 0)
	silent := round.New(flight.Vec3{X: 40000, Y: 3100}, flight.Vec3{X: -500}, toward, env, 0)
	awake := round.New(flight.Vec3{X: 15000, Y: 3000}, flight.Vec3{X: -900}, nil, env, 0)
	i.flying = append(i.flying,
		&missile{radar: locked, shooter: slot, target: self, number: 7},
		&missile{radar: silent, shooter: slot, target: self, number: 8},
		&missile{radar: awake, shooter: slot, target: self, number: 9})
	c.emitter, c.lock = 2, self // his lock on it as the first round leaves the rail
	i.flying[1].radar.Time = 1  // the second left a second before he locked: off his TWS trackfile
	i.assail(self, a, 300)
	b := a.brain
	if _, ok := b.heard[7]; !ok {
		t.Error("the round that left the rail under his lock went unheard")
	}
	if _, ok := b.heard[8]; ok {
		t.Error("a round fired off his TWS trackfile, still in midcourse, was heard")
	}
	if at, ok := b.heard[9]; !ok || at != 300 {
		t.Errorf("the round whose seeker woke on it: heard %v at tick %d, want at 300", ok, at)
	}
	if _, ok := b.woken[7]; ok {
		t.Error("the round in midcourse was timed from a wake it has not had")
	}
	if at := b.woken[9]; at != 300 {
		t.Errorf("the awake round's wake was timed at tick %d, want 300", at)
	}
	c.emitter, c.lock = 1, -1
	tws := round.New(flight.Vec3{X: 40000, Y: 3200}, flight.Vec3{X: -500}, toward, env, 0)
	i.flying = append(i.flying, &missile{radar: tws, shooter: slot, target: self, number: 10})
	i.assail(self, a, 400)
	if b.woken[9] != 300 || b.heard[9] != 300 {
		t.Errorf("a second look moved the wake to tick %d and the hearing to %d: want the first, 300", b.woken[9], b.heard[9])
	}
	if _, ok := b.heard[10]; ok {
		t.Error("a round leaving the rail off his TWS trackfile, no lock on it, was heard")
	}
	a.team, c.team = "blue", "blue"
	stray := round.New(flight.Vec3{X: 15000, Y: 3000}, flight.Vec3{X: -900}, nil, env, 0)
	i.flying = append(i.flying, &missile{radar: stray, shooter: slot, target: self, number: 11})
	i.assail(self, a, 500)
	if _, ok := b.heard[11]; ok {
		t.Error("a teammate's round whose seeker woke on it was taken for a round fired at it")
	}
}

// TestAloftForecast: a round of the bot's own counts as reaching him (aloft),
// which holds its suppression shot, only while its fire control forecasts it
// reaching him (#313): flown on against the bot's track of him, once a second.
// One he has run away from no longer counts, and with no track of him the
// round is counted.
func TestAloftForecast(t *testing.T) {
	i, a, self, c, slot := machine_pair(t)
	b := a.brain
	park(c, flight.Vec3{X: 30000, Y: 3000}, flight.Vec3{X: -250})
	env := flight.Environment{Frame: scene, Chart: scene}
	toward := &round.Target{Position: c.model.State.Position, Velocity: c.model.State.Velocity}
	ours := round.New(flight.Vec3{X: 1000, Y: 3000}, flight.Vec3{X: 900}, toward, env, 0)
	ours.Time = 2
	i.flying = append(i.flying, &missile{radar: ours, shooter: self, launcher: a, target: slot, position: ours.Position, velocity: ours.Velocity, life: 60, number: 1})
	look := func(tick uint64, position, velocity flight.Vec3) {
		b.known[slot] = &track{when: tick, position: position, velocity: velocity, painted: tick + 1}
	}
	hot, fled := flight.Vec3{X: -250}, flight.Vec3{X: 300}
	look(100, c.model.State.Position, hot)
	if !i.aloft(a, self, slot, 100) {
		t.Fatal("a round fired at him 30 km off, closing at 900 m/s on a jet flying at it, reads as not reaching him")
	}
	far := flight.Vec3{X: 90000, Y: 3000}
	look(130, far, fled)
	i.flying[0] = &missile{radar: ours, shooter: self, launcher: a, target: slot, position: ours.Position, velocity: ours.Velocity, life: 60, number: 1} // the browser's bandit is handed its rounds anew each frame (Menace)
	if !i.aloft(a, self, slot, 130) {
		t.Error("half a second after the last forecast the fire control forecast again: it forecasts once a second, whatever holds the round")
	}
	look(160, far, fled)
	if i.aloft(a, self, slot, 160) {
		t.Error("a round 89 km behind a jet running from it at 300 m/s reads as reaching him")
	}
	delete(b.known, slot)
	if !i.aloft(a, self, slot, 220) {
		t.Error("with no track of him, the round reads as not reaching him: the cockpit has nothing to forecast against")
	}
	a.deaths++
	if i.aloft(a, self, slot, 290) {
		t.Error("a round fired in a life it has lost reads as reaching him")
	}
}

// TestHuntAnswers: the machine, fired upon, shoots from the zone's maximum
// where it held to its depth before, and answers each round it knows of with
// one of its own over the look, a second apart, its own still guided at him or
// not; every round it fires counts, its own shots as well as its answers
// (owed). It keeps one round reaching him over the rack's lessons once the
// suppression's spacing has passed (#313). It shoots off its search track
// beyond the seam, lighting no STT, and locks inside it.
func TestHuntAnswers(t *testing.T) {
	i, a, self, c, slot := machine_pair(t)
	b := a.brain
	d := pressing(b.skill.library)
	zone := round.Ladder(fired(a), round.Target{Position: flight.Vec3{X: 60000, Y: 3000}, Velocity: flight.Vec3{X: -250}}, a.model.Environment, a.model.State.Time)
	span := zone.Escape + 0.6*(zone.Max-zone.Escape) // past the depth it holds to, inside the maximum
	if span <= zone.Escape+d.depth*(zone.Max-zone.Escape) {
		t.Fatalf("the test range %.0f m is inside the machine's depth: the zone is %+v", span, zone)
	}
	park(c, flight.Vec3{X: span, Y: 3000}, flight.Vec3{X: -250})
	look := func(tick uint64) {
		b.known[slot] = &track{when: tick, position: c.model.State.Position, velocity: c.model.State.Velocity, painted: tick + 1}
		b.assessed = 0
	}
	c.emitter, c.lock = 0, -1 // silent: nothing says he is shooting
	a.release = 100
	look(100)
	before := a.amraams
	i.hunt(self, a, 100)
	if a.amraams != before {
		t.Fatalf("the machine shot at %.0f km before it was fired upon: it holds to its depth until then", span/1000)
	}
	env := flight.Environment{Frame: scene, Chart: scene}
	away := func(number uint64) *missile { // a round awake at it, gone by: heard, and no threat to defend
		r := round.New(flight.Vec3{X: -3000, Y: 3000}, flight.Vec3{X: -900}, nil, env, 0)
		return &missile{radar: r, shooter: slot, target: self, number: number, position: r.Position, velocity: r.Velocity}
	}
	i.flying = append(i.flying, away(1))
	look(200)
	i.hunt(self, a, 200)
	if a.amraams != before-1 || b.launches != 1 {
		t.Fatalf("fired upon, the machine at %.0f km: %d rounds left of %d, %d fired, want one round away from the zone's maximum", span/1000, a.amraams, before, b.launches)
	}
	if a.emitter == 2 {
		t.Error("the machine lit an STT for its shot beyond the seam: it shoots from TWS")
	}
	ours := i.flying[len(i.flying)-1]
	if ours.shooter != self || ours.radar == nil || ours.radar.Phase != round.Midcourse {
		t.Fatalf("the machine's answer is not in the air in midcourse: %+v", ours)
	}
	// Its own round in midcourse holds the look: no second round of its own
	// accord inside the suppression's spacing.
	a.release = 5
	look(400)
	i.hunt(self, a, 400)
	if a.amraams != before-1 {
		t.Error("a second round left 5 s after the first, in midcourse, with nothing new fired at it: the look is gone")
	}
	// A second round at it is owed a second of its own, the first still
	// guided at him, a second from its last launch.
	i.flying = append(i.flying, away(2))
	a.release = 0.5
	look(500)
	i.hunt(self, a, 500)
	if a.amraams != before-1 {
		t.Error("a second round at it was answered half a second after its last launch: the answers leave a second apart")
	}
	a.release = 2
	look(550)
	i.hunt(self, a, 550)
	if a.amraams != before-2 || b.launches != 2 {
		t.Errorf("a second round at it, its first answer still guided at him: %d rounds left of %d, %d fired, want a second answer", a.amraams, before, b.launches)
	}
	a.release = 5
	look(600)
	i.hunt(self, a, 600)
	if a.amraams != before-2 {
		t.Error("one round at it was answered twice")
	}
	// Owed nothing, with its own still guided at him, it holds its fire past
	// the suppression's spacing: one reaching him at a time.
	a.release = suppression + 1
	look(650)
	i.hunt(self, a, 650)
	if a.amraams != before-2 {
		t.Errorf("fired upon, %.0f s after its last round with that one still guided at him, the machine fired another: one reaching him at a time", suppression+1)
	}
	// Two rounds dead against his defence hold the rest of the rack for the
	// merge, but fired upon, with none of its own guided at him, it keeps a
	// round coming at him once the suppression's spacing has passed.
	for _, m := range i.flying {
		if m.shooter == self && m.radar != nil {
			m.radar.Phase = round.Loose
		}
	}
	b.futiled, b.futile = slot, 2
	a.release = 5
	look(760)
	i.hunt(self, a, 760)
	if a.amraams != before-2 {
		t.Error("two rounds dead against his defence, 5 s after its last, the machine fired: the rack's lessons hold it inside the suppression's spacing")
	}
	a.release = suppression + 1
	look(780)
	i.hunt(self, a, 780)
	if a.amraams != before-3 {
		t.Errorf("fired upon, %.0f s after its last round with none of its own guided at him, the machine held its fire", suppression+1)
	}
	// Inside the seam the lock is the shot's.
	park(c, flight.Vec3{X: 8000, Y: 3000}, flight.Vec3{X: -250})
	look(800)
	i.hunt(self, a, 800)
	if a.emitter != 2 || a.lock != slot {
		t.Errorf("inside the seam the machine's radar reads emitter %d lock %d, want its STT on him", a.emitter, a.lock)
	}
	// Every round it fires counts, its own shots as well as its answers: a
	// round heard after a shot of its own is owed nothing (owed).
	i, a, self, c, slot = machine_pair(t)
	b = a.brain
	span = zone.Escape + 0.5*d.depth*(zone.Max-zone.Escape) // inside the depth it holds to
	if span <= radar_seam {
		t.Fatalf("the test range %.0f m is inside the seam: the zone is %+v", span, zone)
	}
	park(c, flight.Vec3{X: span, Y: 3000}, flight.Vec3{X: -250})
	c.emitter, c.lock = 0, -1
	a.release = 100
	look(100)
	before = a.amraams
	i.hunt(self, a, 100)
	if a.amraams != before-1 {
		t.Fatalf("silent, at %.0f km inside its depth, the machine: %d rounds left of %d, want its own shot away", span/1000, a.amraams, before)
	}
	i.flying = append(i.flying, away(1))
	a.release = 2
	look(200)
	i.hunt(self, a, 200)
	if a.amraams != before-1 {
		t.Error("a round heard after a shot of its own was answered: its own shot counts")
	}
}

// TestHuntPressed: the machine takes a hot opponent radiating with no lock on
// it, coming at it, for already shooting (#313): his track-while-scan round
// leaves the rail with no warning. It shoots from the zone's maximum, where it
// holds to its depth against one silent, flying away, or locking it, whose
// launch its warning receiver would hear, and a second from its last heater.
// Fired upon and answered, the machine shoots from the maximum and the
// intermediate holds to its depth.
func TestHuntPressed(t *testing.T) {
	heater := false // a heater of its own away half a second ago
	shot := func(library int, velocity flight.Vec3, emitter int, locks, assailed bool) bool {
		t.Helper()
		i, a, self, c, slot := machine_pair(t)
		b := a.brain
		b.skill.library = library
		d := pressing(b.skill.library)
		zone := round.Ladder(fired(a), round.Target{Position: flight.Vec3{X: 60000, Y: 3000}, Velocity: velocity}, a.model.Environment, a.model.State.Time) // his own zone: one flying away is a shorter shot
		span := zone.Escape + 0.85*(zone.Max-zone.Escape)
		if span <= zone.Escape+d.depth*(zone.Max-zone.Escape) {
			t.Fatalf("the test range %.0f m is inside library %d's depth: the zone is %+v", span, library, zone)
		}
		park(c, flight.Vec3{X: span, Y: 3000}, velocity)
		c.emitter, c.lock = emitter, -1
		if locks {
			c.lock = self
		}
		if assailed {
			b.heard, b.launches = map[uint64]uint64{1: 50}, 1 // a round at it, already answered
		}
		b.known[slot] = &track{when: 100, position: c.model.State.Position, velocity: c.model.State.Velocity, painted: 101}
		a.release, b.assessed = 100, 0
		if heater {
			b.launched = 70
		}
		before := a.amraams
		i.hunt(self, a, 100)
		return a.amraams < before
	}
	at := flight.Vec3{X: -250}
	if !shot(4, at, 1, false, false) {
		t.Error("a hot opponent coming at it, radiating with no lock: the machine held to its depth")
	}
	if shot(4, at, 0, false, false) {
		t.Error("a silent opponent coming at it: the machine shot from the zone's maximum")
	}
	if shot(4, flight.Vec3{X: -120, Z: 220}, 1, false, false) {
		t.Error("a radiating opponent crossing its nose, his own nose off it: the machine shot from the zone's maximum")
	}
	heater = true
	if shot(4, at, 1, false, false) {
		t.Error("a hot opponent coming at it, radiating, half a second after its own heater left: the machine shot an AMRAAM on its heels")
	}
	heater = false
	if shot(4, at, 2, true, false) {
		t.Error("an opponent coming at it with his STT on it: the machine shot from the zone's maximum before his launch was heard")
	}
	if !shot(4, at, 0, false, true) {
		t.Error("fired upon, its answer away: the machine held to its depth")
	}
	if shot(2, at, 0, false, true) {
		t.Error("fired upon, its answer away: the intermediate shot from the zone's maximum, past its depth")
	}
}

// TestFollowedBot: the search track of a tier that shoots from TWS supports
// its round, as a pilot's trackfile does, while its radar painted him lately,
// he is inside the cone it scans and out of the notch (#313). Another tier's
// search supports nothing, even on the jammer it shoots at from it.
func TestFollowedBot(t *testing.T) {
	i, a, _, c, slot := machine_pair(t)
	park(c, flight.Vec3{X: 40000, Y: 3000}, flight.Vec3{X: -250})
	a.brain.known[slot] = &track{when: 100, position: c.model.State.Position, velocity: c.model.State.Velocity, painted: 101}
	if !i.followed(a, slot, 100) {
		t.Fatal("the machine's fresh search track on him, inside its cone, supports nothing")
	}
	if i.followed(a, slot, 100+radar_track+1) {
		t.Error("a search track no look has refreshed inside radar_track supports the round")
	}
	a.model.State.Attitude = flight.Quat{W: math.Cos(math.Pi / 4), Y: math.Sin(math.Pi / 4)} // turned 90 degrees away, as a beam leaves him
	if i.followed(a, slot, 100) {
		t.Error("the machine's search supports a round with him outside the cone it scans")
	}
	a.model.State.Attitude = flight.Quat{W: 1}
	park(c, flight.Vec3{X: 40000, Y: 300}, flight.Vec3{Z: 250}) // beaming low, the sea behind him
	if i.followed(a, slot, 100) {
		t.Error("the machine's search supports a round on a jet in the notch")
	}
	park(c, flight.Vec3{X: 40000, Y: 3000}, flight.Vec3{X: -250})
	c.latest.Jammer, c.loud = true, true // the one jet its search shoots at, from outside burnthrough
	a.brain.skill.library = 2
	if i.followed(a, slot, 100) {
		t.Error("the intermediate's search on a jammer supports a round: it supports from its STT, and its round homes on the jamming")
	}
}

// TestDefendGuidesItsRound: under fire with a round of its own in midcourse,
// supported, a bot holds its defence off while that round wakes before the
// bot must turn onto the beam of the round at it to be there as that round
// comes inside its seeker's terminal range (#313, #338), and defends once it
// would not, or once its support is gone, or once its defence of that round
// has begun: the novice always.
func TestDefendGuidesItsRound(t *testing.T) {
	const now = 1000
	woke := uint64(now) // the tick the round at it woke: 11.25 s from terminal range at the speed it closes
	mirrored := false   // its own round as the browser's bandit holds it (Menace): no estimate of him
	lost := false       // its own round fired in a life it has since lost
	across, at := flight.Vec3{Z: 250}, flight.Vec3{X: 250}
	defends := func(gap float64, support bool, library int, course flight.Vec3, begun bool) bool {
		i, a, self, c, slot := machine_pair(t)
		a.model.State.Velocity = course
		park(c, flight.Vec3{X: 60000, Y: 3000}, flight.Vec3{X: -250})
		if support {
			a.brain.known[slot] = &track{when: now, position: c.model.State.Position, velocity: c.model.State.Velocity, painted: now + 1}
		}
		env := flight.Environment{Frame: scene, Chart: scene}
		ours := round.New(flight.Vec3{X: 60000 - round.Activation - gap, Y: 3000}, flight.Vec3{X: 1000}, &round.Target{Position: c.model.State.Position, Velocity: c.model.State.Velocity}, env, 0)
		if mirrored {
			ours.Estimate, ours.Drift = flight.Vec3{}, flight.Vec3{}
		}
		threat := round.New(flight.Vec3{X: 17000, Y: 3000}, flight.Vec3{X: -800}, nil, env, 0) // woken on it, 17 km out
		threat.Time = 20                                                                       // twenty seconds off the rail: never seen fired, so not pictured
		i.flying = append(i.flying,
			&missile{radar: ours, shooter: self, launcher: a, target: slot, number: 1, position: ours.Position, velocity: ours.Velocity},
			&missile{radar: threat, shooter: slot, target: self, number: 2, position: threat.Position, velocity: threat.Velocity})
		a.brain.alerted = 1
		if a.brain.skill.library = library; library <= 2 && support {
			a.emitter, a.lock = 2, slot // the intermediate supports from its STT, as the novice could
		}
		i.assail(self, a, now)
		a.brain.woken[2] = woke
		if lost {
			a.deaths++
		}
		if begun {
			a.brain.guarding = 2
		}
		return i.defend(self, a, now)
	}
	if defends(4000, true, 4, across, false) {
		t.Error("the machine on the beam beamed with its own round 3 s from waking and 10 s to turn onto it: it should guide its round first")
	}
	if !defends(4000, true, 4, at, false) {
		t.Error("the machine flying at the round held its defence for a round of its own 3 s from waking: it needs 9 s to turn onto the beam, and has 11 s before the round's seeker can take it off it")
	}
	mirrored = true
	if defends(4000, true, 4, across, false) {
		t.Error("the browser's machine on the beam beamed with its own round 3 s from waking: its round carries no estimate, and its track of him is the picture")
	}
	if !defends(20000, true, 4, across, false) {
		t.Error("the browser's machine held its defence for a round of its own 16 s from waking: its round carries no estimate, and its track of him is the picture")
	}
	mirrored, lost = false, true
	if !defends(4000, true, 4, across, false) {
		t.Error("the machine on the beam held its defence for a round it fired in a life it has lost")
	}
	lost = false
	if !defends(20000, true, 4, across, false) {
		t.Error("the machine held its defence for a round of its own 16 s from waking, past the round at it's terminal range")
	}
	if !defends(4000, false, 4, across, false) {
		t.Error("the machine held its defence for a round of its own it is not supporting")
	}
	if !defends(4000, true, 4, across, true) {
		t.Error("the machine broke off a defence it had begun to guide its round")
	}
	if defends(4000, true, 2, across, false) {
		t.Error("the intermediate on the beam beamed with its own round 3 s from waking off its STT and 10 s to turn onto it")
	}
	if !defends(4000, true, 1, across, false) {
		t.Error("the novice held its defence to guide its own round: it defends at once")
	}
	woke = now - 640 // woken 10.7 s ago: half a second from terminal range
	if !defends(-2000, true, 4, across, false) {
		t.Error("the machine held its defence with the round at it half a second from terminal range for a round of its own already inside its seeker's reach")
	}
	woke = now
}

// TestDefendChaff: a bot beaming an inbound radar round blooms its chaff where
// the round's seeker will take it: crossing the line of sight, with the sea or
// the sky behind it (#258). Flying at the round it keeps the chaff, which the
// velocity gate would reject, and in a wind down the line it beams the cloud,
// which rides the air, not the sea.
func TestDefendChaff(t *testing.T) {
	bloom := func(height float64, velocity flight.Vec3, wind flight.Vec3, carried bool) (bool, string) {
		i, c, a, self := radar_pair(t) // the machine defends; the novice is far off
		slot := -1
		for _, s := range i.slots() {
			if i.aircraft[s] == c {
				slot = s
			}
		}
		park(c, flight.Vec3{X: 60000, Y: 3000}, flight.Vec3{X: 250})
		a.model.Environment.Wind = wind
		a.model.State.Position, a.model.State.Velocity, a.model.State.Attitude = flight.Vec3{Y: height}, velocity, flight.Quat{W: 1}
		if carried {
			a.model.State.Velocity = velocity.Add(round.Cloud(a.model.State.Position, a.model.State.Time, a.model.Environment))
		}
		a.clouded, a.chaff = 10, 20
		a.brain.alerted = 1
		inbound := round.New(flight.Vec3{X: -8000, Y: 3000}, flight.Vec3{X: 900}, nil, flight.Environment{Frame: scene, Chart: scene}, 0) // an active round closing on the beam
		i.flying = append(i.flying, &missile{radar: inbound, shooter: slot, target: self, position: inbound.Position, velocity: inbound.Velocity, life: 60, number: 1})
		a.brain.bloom = false
		i.defend(self, a, 600)
		return a.brain.bloom, a.brain.mode
	}
	beam, still, storm := flight.Vec3{Z: 250}, flight.Vec3{}, flight.Vec3{X: 40}
	if dispensed, mode := bloom(300, beam, still, false); !dispensed || mode != "notch" {
		t.Errorf("beaming below the round, the sea behind it: bloom %v in %q, want a bloom on the beam", dispensed, mode)
	}
	if dispensed, mode := bloom(3000, beam, still, false); !dispensed || mode != "notch" {
		t.Errorf("beaming level with the round, the sky behind it: bloom %v in %q, want a bloom on the beam", dispensed, mode)
	}
	if dispensed, mode := bloom(3000, flight.Vec3{X: -250}, still, false); dispensed || mode != "notch" {
		t.Errorf("flying at the round, about to turn onto the beam: bloom %v in %q, want the beam flown and the chaff kept", dispensed, mode)
	}
	if dispensed, _ := bloom(3000, beam, storm, false); dispensed {
		t.Error("square to the line over the ground, the wind blowing the cloud down it: bloomed chaff the seeker would reject")
	}
	if dispensed, _ := bloom(3000, beam, storm, true); !dispensed {
		t.Error("square to the line through the air, carried with the cloud: kept the chaff the seeker would take")
	}
}

// TestDefendPassed: the bot defends against a radar round coming at it, and not
// against one that has gone by and flies on away from it.
func TestDefendPassed(t *testing.T) {
	defends := func(position, velocity flight.Vec3) bool {
		i, c, a, self := radar_pair(t) // the machine defends; the novice is far off
		slot := -1
		for _, s := range i.slots() {
			if i.aircraft[s] == c {
				slot = s
			}
		}
		park(c, flight.Vec3{X: 60000, Y: 3000}, flight.Vec3{X: 250})
		a.model.State.Position, a.model.State.Velocity, a.model.State.Attitude = flight.Vec3{Y: 3000}, flight.Vec3{Z: 250}, flight.Quat{W: 1}
		a.brain.alerted = 1
		inbound := round.New(position, velocity, nil, flight.Environment{Frame: scene, Chart: scene}, 0)
		inbound.Phase = round.Active
		i.flying = append(i.flying, &missile{radar: inbound, shooter: slot, target: self, position: position, velocity: velocity, life: 60, number: 1})
		return i.defend(self, a, 600)
	}
	if !defends(flight.Vec3{X: -8000, Y: 3000}, flight.Vec3{X: 900}) {
		t.Error("no defence against an active round 8 km out and coming at it")
	}
	if defends(flight.Vec3{X: 3000, Y: 3000}, flight.Vec3{X: 900}) {
		t.Error("defending against an active round that has gone by and is flying away")
	}
}

// TestDefendFlinch: the novice turns tail from a radar round only for its
// panic, then gives the flight path back for the rest of that round's flight;
// a fresh round starts a fresh panic. A higher tier whose engagement lapses
// into the drag holds it while the round closes.
func TestDefendFlinch(t *testing.T) {
	i, novice, machine, _ := radar_pair(t)
	seat := func(c *craft) int {
		for _, s := range i.slots() {
			if i.aircraft[s] == c {
				return s
			}
		}
		t.Fatal("no slot")
		return -1
	}
	self, other := seat(novice), seat(machine)
	inbound := func(number uint64, target int) {
		r := round.New(flight.Vec3{X: -12000, Y: 3000}, flight.Vec3{X: 900}, nil, flight.Environment{Frame: scene, Chart: scene}, 0)
		r.Phase = round.Active
		i.flying = []*missile{{radar: r, shooter: other, target: target, position: r.Position, velocity: r.Velocity, life: 60, number: number}}
	}
	novice.model.State.Position, novice.model.State.Velocity, novice.model.State.Attitude = flight.Vec3{Y: 3000}, flight.Vec3{X: 250}, flight.Quat{W: 1}
	park(machine, flight.Vec3{X: -60000, Y: 3000}, flight.Vec3{X: 250})
	novice.brain.alerted = 1
	inbound(1, self)
	if !i.defend(self, novice, 600) || novice.brain.mode != "drag" {
		t.Fatalf("the novice did not turn tail on the warning (mode %q)", novice.brain.mode)
	}
	if !i.defend(self, novice, 600+flinch-1) {
		t.Fatalf("the novice gave up the drag inside its %d s panic", flinch/60)
	}
	if i.defend(self, novice, 600+flinch) {
		t.Fatalf("the novice still ran from the round after its %d s panic", flinch/60)
	}
	if i.defend(self, novice, 600+3*flinch) {
		t.Fatal("the same round took the flight path back after the panic")
	}
	inbound(2, self)
	if !i.defend(self, novice, 600+3*flinch+1) {
		t.Fatal("a fresh round raised no fresh panic")
	}

	// The expert, on an engagement its seeded lapse reverts to the drag: the
	// machine never lapses (#338).
	machine.brain.skill = skills["expert"]
	number := uint64(1)
	for chance(i.environment.Seed, other, number, 1) >= poising(machine.brain.skill).lapse {
		number++
	}
	machine.model.State.Position, machine.model.State.Velocity, machine.model.State.Attitude = flight.Vec3{Y: 3000}, flight.Vec3{X: 250}, flight.Quat{W: 1}
	park(novice, flight.Vec3{X: -60000, Y: 3000}, flight.Vec3{X: 250})
	machine.brain.alerted = 1
	inbound(number, other)
	if !i.defend(other, machine, 600) || machine.brain.mode != "drag" {
		t.Fatalf("the lapsed engagement flew %q, want the drag", machine.brain.mode)
	}
	if !i.defend(other, machine, 600+2*flinch) {
		t.Error("a lapsed drag above the novice gave up while the round still closed: only the novice flinches")
	}
}

// beaming is a round number whose engagement the bot in the slot beams,
// rather than lapsing into the drag: its seeded lapse is rolled per round.
func beaming(i *instance, slot int, a *craft) uint64 {
	number := uint64(1)
	for chance(i.environment.Seed, slot, number, 1) < poising(a.brain.skill).lapse {
		number++
	}
	return number
}

// TestDefendReach: the expert and the superhuman stop defending a radar round
// their sighting of its launch says cannot reach them, while the novice and
// the intermediate defend every round that closes (#313). A round launched
// while the bot held no picture of the shooter is defended as long as it
// closes, and so is one its picture says arrives: flown on unfused past the
// bot, the picture would read a pass as a miss while the round itself is
// still coming.
func TestDefendReach(t *testing.T) {
	// defends flies a bot beaming at 250 m/s 25,000 ft up, a round launched
	// at it from a shooter the given distance off, and answers whether it
	// defends at each whole second of the round's flight. The round itself
	// closes slowly along the line, so it stays a threat throughout: what
	// the bot judges is its picture of the round, never the round. At the
	// second shift the whole session moves into another frame, as a bot's
	// frame moves under it, and the same places are flown there; from the
	// second fast it flies at 400 m/s. seen is how
	// the bot held the launch: "launch" a fresh track on the shooter, "none"
	// no track, "stale" a track 10 s old, "flight" a round first seen 5 s
	// after it left the rail.
	defends := func(tier string, distance float64, seen string, seconds, shift, fast int) []bool {
		i, novice, machine, self := radar_pair(t)
		other := -1
		for _, s := range i.slots() {
			if i.aircraft[s] == novice {
				other = s
			}
		}
		machine.brain.skill = skills[tier]
		const height = 7600
		shooter := flight.Vec3{X: -distance, Y: height}
		park(novice, shooter, flight.Vec3{X: 250})
		machine.model.State.Position, machine.model.State.Velocity, machine.model.State.Attitude = flight.Vec3{Y: height}, flight.Vec3{Z: 250}, flight.Quat{W: 1}
		delete(machine.brain.known, other)
		switch seen {
		case "launch", "flight":
			machine.brain.known[other] = &track{when: 600, position: shooter, velocity: flight.Vec3{X: 250}}
		case "stale":
			machine.brain.known[other] = &track{when: 0, position: shooter.Subtract(flight.Vec3{X: 2500}), velocity: flight.Vec3{X: 250}}
		}
		machine.brain.alerted = 1
		fired := round.New(shooter, flight.Vec3{X: 280}, &round.Target{Position: machine.model.State.Position, Velocity: machine.model.State.Velocity}, flight.Environment{Frame: scene, Chart: scene}, 0)
		fired.Phase = round.Active
		if seen == "flight" {
			fired.Time = 5
		}
		m := &missile{radar: fired, shooter: other, target: self, position: fired.Position, velocity: fired.Velocity, life: 100, number: beaming(i, self, machine)}
		i.flying = []*missile{m}
		point, vector := func(p flight.Vec3) flight.Vec3 { return p }, func(v flight.Vec3) flight.Vec3 { return v }
		var out []bool
		flown := 0.0
		for second := 0; second <= seconds; second++ {
			if second == shift {
				moved := flight.Tangent(0.4, -3.1)
				r := flight.Between(i.environment.Theatre(), moved)
				i.reframe(moved)
				point, vector = r.Point, r.Vector
			}
			speed := 250.0
			if fast >= 0 && second >= fast {
				speed = 400
			}
			here := flight.Vec3{Y: height, Z: flown}
			flown += speed
			along := shooter.Add(here.Subtract(shooter).Scale(float64(second) / float64(2*seconds+2)))
			machine.model.State.Position, machine.model.State.Velocity = point(here), vector(flight.Vec3{Z: speed})
			m.position, m.velocity = point(along), vector(here.Subtract(along).Normalize().Scale(600))
			fired.Position, fired.Velocity = m.position, m.velocity
			out = append(out, i.defend(self, machine, uint64(600+60*second)))
		}
		i.flying = nil
		i.defend(self, machine, uint64(660+60*seconds))
		if machine.brain.sightings != nil {
			t.Errorf("the %s kept %d launch sightings with nothing left in the air at it", tier, len(machine.brain.sightings))
		}
		return out
	}
	for _, tier := range []string{"expert", "superhuman"} {
		if defends(tier, 110000, "launch", 0, -1, -1)[0] {
			t.Errorf("the %s defended a round fired from 110 km, which cannot reach it even flown at", tier)
		}
	}
	if !defends("intermediate", 110000, "launch", 0, -1, -1)[0] {
		t.Error("the intermediate left a closing round undefended: only the expert and the superhuman judge its reach")
	}
	for seen, why := range map[string]string{"none": "it held no track on", "stale": "its track on had gone 10 s stale for", "flight": "it first saw 5 s after the launch, with nothing on"} {
		if !defends("expert", 110000, seen, 0, -1, -1)[0] {
			t.Errorf("the expert judged the reach of a round %s the shooter", why)
		}
	}
	// judged is the second a 65 km shot at the beam is judged beaten, which
	// it is once it falls short of a jet that turned at it, while it is
	// defended at the launch, when it reaches one.
	judged := func(shift int) int {
		long := defends("expert", 65000, "launch", 100, shift, -1)
		if !long[0] {
			t.Error("the expert left undefended a 65 km shot that reaches a jet turning at it")
		}
		beaten := -1
		for second, defended := range long {
			if beaten < 0 && !defended {
				beaten = second
			} else if beaten >= 0 && defended {
				t.Errorf("the expert defended the 65 km shot again at %d s, after judging it beaten at %d s", second, beaten)
				break
			}
		}
		if beaten < 0 {
			t.Error("the expert defended a 65 km shot at its beam for the round's whole battery")
		}
		return beaten
	}
	still, moved := judged(-1), judged(10)
	if math.Abs(float64(moved-still)) > 1 {
		t.Errorf("the 65 km shot was judged beaten at %d s with the frame moved 10 s in, at %d s without: the picture of the round was not carried with the frame", moved, still)
	}
	// Judged afresh each second, at the speed the jet has: the shot that fell
	// short of it at 250 m/s reaches it again once it speeds up to 400.
	// Judged afresh each second, at the speed the jet has: a 98 km shot falls
	// short of it at 250 m/s, and reaches it once it speeds up to 400.
	slow, fast := defends("expert", 98000, "launch", 3, -1, -1), defends("expert", 98000, "launch", 3, -1, 1)
	if slow[0] || slow[1] || slow[2] || slow[3] || !fast[2] || !fast[3] {
		t.Errorf("a 98 km shot read defended %v at 250 m/s and %v with the jet at 400 m/s from 1 s: want never, then defended from 2 s", slow, fast)
	}
	for second, defended := range defends("expert", 15000, "launch", 40, -1, -1) {
		if !defended {
			t.Errorf("at %d s the expert gave up defending a 15 km shot its picture says arrived", second)
			break
		}
	}
}

// TestReachHearsTheLock: the expert knows of a radar round's launch only as
// its warning receiver does, and flies its picture of the round supported
// only while it hears the shooter's lock (#313). A round fired off a lock it
// hears is pictured; one fired silent, off a TWS trackfile, is not, and is
// defended once its seeker wakes. The picture's datalink follows the lock
// second by second while the round's seeker still sleeps: supported all the
// way, the picture of a novice's round that coasted while the superhuman
// cranked ran 8 km behind the round, which killed the superhuman 30 s after
// it judged the round beaten.
func TestReachHearsTheLock(t *testing.T) {
	// fly launches a round at a bot flying across the line from a shooter
	// 60 km off, the shooter's lock on the bot each second as locks says,
	// from the launch at second 0, and returns the bot's sighting of it.
	fly := func(locks []bool) *sighting {
		i, novice, machine, self := radar_pair(t)
		other := -1
		for _, s := range i.slots() {
			if i.aircraft[s] == novice {
				other = s
			}
		}
		machine.brain.skill = skills["expert"]
		const height = 7600
		shooter := flight.Vec3{X: -60000, Y: height}
		park(novice, shooter, flight.Vec3{X: 250})
		machine.model.State.Position, machine.model.State.Velocity, machine.model.State.Attitude = flight.Vec3{Y: height}, flight.Vec3{Z: 250}, flight.Quat{W: 1}
		machine.brain.known[other] = &track{when: 600, position: shooter, velocity: flight.Vec3{X: 250}}
		machine.brain.alerted = 1
		fired := round.New(shooter, flight.Vec3{X: 280}, &round.Target{Position: machine.model.State.Position, Velocity: machine.model.State.Velocity}, flight.Environment{Frame: scene, Chart: scene}, 0)
		m := &missile{radar: fired, shooter: other, target: self, position: fired.Position, velocity: fired.Velocity, life: 100, number: beaming(i, self, machine)}
		i.flying = []*missile{m}
		for second, lock := range locks {
			novice.emitter, novice.lock = 1, -1
			if lock {
				novice.emitter, novice.lock = 2, self
			}
			machine.model.State.Position = flight.Vec3{Y: height, Z: 250 * float64(second)}
			i.defend(self, machine, uint64(600+60*second))
		}
		if fired.Phase != round.Midcourse {
			t.Fatalf("the round woke its seeker %.0f m out: the picture is meant to be flown while it sleeps", fired.Position.Subtract(machine.model.State.Position).Length())
		}
		return machine.brain.sightings[m.number]
	}
	if s := fly([]bool{false, false}); s == nil || s.pictured != nil {
		t.Error("the expert pictured a round fired silent, with no lock on it it could hear")
	}
	if s := fly([]bool{true, true}); s == nil || s.pictured == nil {
		t.Fatal("the expert held no picture of a round fired off a lock it heard")
	}
	held, dropped := fly([]bool{true, true, true, true, true, true, true}), fly([]bool{true, false, false, false, false, false, false})
	for _, s := range []*sighting{held, dropped} {
		if s.flown != 600+60*6 {
			t.Fatalf("the picture stood at tick %d, not flown on to the 6th second while the round's seeker slept", s.flown)
		}
	}
	if held.pictured.Stale > 0.5 {
		t.Errorf("the picture of a round whose shooter held his lock on the bot coasted %.1f s", held.pictured.Stale)
	}
	if dropped.pictured.Stale < 5.5 {
		t.Errorf("the picture of a round whose shooter dropped his lock at 1 s coasted only %.1f s of 6: supported, it chases every turn the bot flies", dropped.pictured.Stale)
	}
}

// TestReachEndgame: a round the expert judged beaten is defended again in
// its last 12 seconds (#313). round.Lethal counts a round arriving below
// Mach 1 beaten, and a novice's AMRAAM the superhuman dismissed so arrived
// at 270 m/s and killed it cruising at 2 g. A spent picture stays beaten,
// and so does one whose battery runs out before it could arrive.
func TestReachEndgame(t *testing.T) {
	// defended pictures a beaten round the given distance off the bot,
	// closing on it at 280 m/s with the given seconds of battery left, and
	// answers whether the expert defends it.
	defended := func(distance, life float64) bool {
		i, novice, machine, self := radar_pair(t)
		other := -1
		for _, s := range i.slots() {
			if i.aircraft[s] == novice {
				other = s
			}
		}
		machine.brain.skill = skills["expert"]
		const height = 7600
		park(novice, flight.Vec3{X: -60000, Y: height}, flight.Vec3{X: 250})
		machine.model.State.Position, machine.model.State.Velocity, machine.model.State.Attitude = flight.Vec3{Y: height}, flight.Vec3{Z: 250}, flight.Quat{W: 1}
		at := flight.Vec3{X: -distance, Y: height}
		fired := round.New(at, flight.Vec3{X: 280}, &round.Target{Position: machine.model.State.Position, Velocity: machine.model.State.Velocity}, machine.model.Environment, 0)
		fired.Phase = round.Active
		m := &missile{radar: fired, shooter: other, target: self, position: fired.Position, velocity: fired.Velocity, life: 100, number: beaming(i, self, machine)}
		i.flying = []*missile{m}
		pictured := *fired
		pictured.Life = life
		machine.brain.sightings = map[uint64]*sighting{m.number: {pictured: &pictured, own: machine.model.State.Position, flown: 600, judged: true, verdict: 600, beaten: true}}
		return !i.beaten(machine, m, 600)
	}
	// 280 m/s and the bot's 250 close 530 m a second: 12 s is 6,360 m.
	if defended(9000, 60) {
		t.Error("the expert defended a beaten round 17 s out")
	}
	if !defended(5000, 60) {
		t.Error("the expert left undefended a beaten round 9.4 s out: a slow round still kills a jet that does not beam it")
	}
	if defended(5000, 0) {
		t.Error("the expert defended a beaten round whose picture is spent")
	}
	if defended(5000, 5) {
		t.Error("the expert defended a beaten round 9.4 s out with 5 s of battery left")
	}
}

// TestReachPicturesARoundAimedAtIt: the expert pictures a round it hears
// fired as leaving the shooter straight at it (#313), whatever heading its
// track of him last read. Launched along that heading, a track a few seconds
// old put the picture up to 36 degrees off the real round, and it called a
// round that went on to kill the bot beaten.
func TestReachPicturesARoundAimedAtIt(t *testing.T) {
	i, novice, machine, self := radar_pair(t)
	other := -1
	for _, s := range i.slots() {
		if i.aircraft[s] == novice {
			other = s
		}
	}
	machine.brain.skill = skills["expert"]
	const height = 7600
	shooter := flight.Vec3{X: -60000, Y: height}
	park(novice, shooter, flight.Vec3{X: 250})
	novice.emitter, novice.lock = 2, self
	machine.model.State.Position, machine.model.State.Velocity, machine.model.State.Attitude = flight.Vec3{Y: height}, flight.Vec3{Z: 250}, flight.Quat{W: 1}
	machine.brain.known[other] = &track{when: 600, position: shooter, velocity: flight.Vec3{Z: -250}} // last seen flying across the line, away to the side
	fired := round.New(shooter, flight.Vec3{X: 280}, &round.Target{Position: machine.model.State.Position, Velocity: machine.model.State.Velocity}, flight.Environment{Frame: scene, Chart: scene}, 0)
	m := &missile{radar: fired, shooter: other, target: self, position: fired.Position, velocity: fired.Velocity, life: 100, number: beaming(i, self, machine)}
	i.flying = []*missile{m}
	i.sight(machine, m, 600)
	s := machine.brain.sightings[m.number]
	if s == nil || s.pictured == nil {
		t.Fatal("the expert held no picture of a round fired off a lock it heard")
	}
	line := machine.model.State.Position.Subtract(shooter)
	off := math.Acos(math.Min(1, s.pictured.Velocity.Normalize().Dot(line.Normalize()))) * 180 / math.Pi
	if off > 1 {
		t.Errorf("the picture left %.1f degrees off the line to the bot: launched along the track's heading, not at the bot", off)
	}
	if speed := s.pictured.Velocity.Length(); math.Abs(speed-280) > 1 {
		t.Errorf("the picture left at %.0f m/s, not the shooter's 250 and the rail's 30", speed)
	}
	if due := i.due(machine, m, 600, 0); due < 100 || due > 125 {
		t.Errorf("the pictured round 60 km off is due in %.0f s: want its own flight at the speeds pictured, 60 km at 530 m/s, about 113 s", due)
	}
}

// TestNotchStokes: the notch keeps the jet's energy (#313). Below 0.8 of
// corner it lights the burner, eases the pull to 2 g and puts the nose a
// little below the horizon, and holds that until the jet is back to corner;
// from corner it flies the beam in military power at 4.5 g. An expert notched
// at 93-110 kt and 33-36 degrees of alpha before it did.
func TestNotchStokes(t *testing.T) {
	i, novice, machine, self := radar_pair(t)
	other := -1
	for _, s := range i.slots() {
		if i.aircraft[s] == novice {
			other = s
		}
	}
	park(novice, flight.Vec3{X: 60000, Y: 3000}, flight.Vec3{X: 250})
	r := round.New(flight.Vec3{X: -8000, Y: 3000}, flight.Vec3{X: 900}, nil, flight.Environment{Frame: scene, Chart: scene}, 0)
	r.Phase = round.Active
	i.flying = []*missile{{radar: r, shooter: other, target: self, position: r.Position, velocity: r.Velocity, life: 60, number: beaming(i, self, machine)}}
	b := machine.brain
	b.alerted = 1
	fly := func(fraction float64, tick uint64) {
		t.Helper()
		pace(machine, flight.Vec3{Y: 3000}, flight.Vec3{Z: 1}, fraction)
		if !i.defend(self, machine, tick) || b.mode != "notch" {
			t.Fatalf("at %.2f of corner the defence flew %q, want the notch", fraction, b.mode)
		}
	}
	fly(0.7, 600)
	if b.reheat != 1 || b.g > 2 || b.aim.Y >= 0 {
		t.Errorf("at 0.7 of corner the notch flew reheat %v at %.1f g, aim %.2f up: want the burner, 2 g and the nose below the horizon", b.reheat, b.g, b.aim.Y)
	}
	fly(0.9, 660)
	if b.reheat != 1 || b.g > 2 {
		t.Errorf("climbing back through 0.9 of corner the notch flew reheat %v at %.1f g: the floor holds until corner", b.reheat, b.g)
	}
	fly(1.05, 720)
	if b.reheat != 0 || b.g != 4.5 {
		t.Errorf("past corner the notch flew reheat %v at %.1f g, want military power at 4.5 g", b.reheat, b.g)
	}
	fly(0.9, 780)
	if b.reheat != 0 || b.g != 4.5 {
		t.Errorf("slowing through 0.9 of corner the notch flew reheat %v at %.1f g: the floor lights only below 0.8", b.reheat, b.g)
	}
	fly(0.7, 840)
	b.heard, b.woken, b.launches = map[uint64]uint64{1: 600}, map[uint64]uint64{1: 600}, 1
	b.reborn()
	if b.stoked || b.sightings != nil {
		t.Errorf("a new life kept the last one's energy floor (%v) and %d launch sightings", b.stoked, len(b.sightings))
	}
	if b.heard != nil || b.woken != nil || b.launches != 0 {
		t.Errorf("a new life kept the last one's %d rounds heard, %d woken and %d fired", len(b.heard), len(b.woken), b.launches)
	}
}

// TestNotchPinsTheBeam: the expert and the superhuman re-square the beam every
// tick (#313), since the active seeker they defend takes the jet on the first
// tick it leaves the notch and the band is a few degrees wide at the speed the
// energy floor keeps. The intermediate's beam drifts to its cadence.
func TestNotchPinsTheBeam(t *testing.T) {
	i, novice, machine, self := radar_pair(t)
	other := -1
	for _, s := range i.slots() {
		if i.aircraft[s] == novice {
			other = s
		}
	}
	park(novice, flight.Vec3{X: 60000, Y: 3000}, flight.Vec3{X: 250})
	b := machine.brain
	b.alerted = 1
	r := round.New(flight.Vec3{X: -8000, Y: 3000}, flight.Vec3{X: 900}, nil, flight.Environment{Frame: scene, Chart: scene}, 0)
	m := &missile{radar: r, shooter: other, target: self, life: 60, number: beaming(i, self, machine)}
	i.flying = []*missile{m}
	// lay puts the round 8 km off at the bearing given, flying at the jet.
	lay := func(bearing float64) {
		from := flight.Vec3{X: -8000 * math.Cos(bearing), Y: 3000, Z: -8000 * math.Sin(bearing)}
		r.Position, r.Velocity = from, flight.Vec3{Y: 3000}.Subtract(from).Normalize().Scale(900)
		m.position, m.velocity = r.Position, r.Velocity
	}
	fly := func(tick uint64) {
		t.Helper()
		pace(machine, flight.Vec3{Y: 3000}, flight.Vec3{Z: 1}, 1.05)
		if !i.defend(self, machine, tick) || b.mode != "notch" {
			t.Fatalf("at %d the defence flew %q, want the notch", tick, b.mode)
		}
	}
	off := func() float64 { // the beam's error from square to the round's line
		line, _ := i.bearing(machine.model.State.Position, r.Position)
		return math.Abs(math.Asin(clamp(b.beam.Dot(level(line)), -1, 1)))
	}
	tolerance := poising(b.skill).tolerance

	r.Phase = round.Active
	lay(0)
	fly(600)
	lay(math.Pi / 6)
	fly(610)
	if b.squared != 610 || off() > tolerance+0.01 {
		t.Errorf("an active round's line 30 degrees round left the beam squared at %d and %.1f degrees off it; want re-squared at 610, inside the %.1f degree askew", b.squared, off()*180/math.Pi, tolerance*180/math.Pi)
	}

	b.skill.library = 2
	b.squared = 0
	lay(0)
	fly(800)
	lay(math.Pi / 6)
	fly(810)
	if b.squared != 800 {
		t.Errorf("the intermediate re-squared its beam on an active round at %d, want it held from 800 to its cadence", b.squared)
	}
}

// notching sets the machine to defend one active round at it from the novice:
// the round lies at the place given and flies at the jet, which flies the way
// given at the fraction of corner, with a full load of chaff. defend runs
// once, at tick 600.
func notching(t *testing.T, library int, jet, way flight.Vec3, fraction float64, from flight.Vec3) (*instance, *craft) {
	t.Helper()
	i, novice, machine, self := radar_pair(t)
	other := -1
	for _, s := range i.slots() {
		if i.aircraft[s] == novice {
			other = s
		}
	}
	park(novice, flight.Vec3{X: 60000, Y: 3000}, flight.Vec3{X: 250})
	machine.brain.skill.library = library
	pace(machine, jet, way, fraction)
	r := round.New(from, jet.Subtract(from).Normalize().Scale(900), nil, flight.Environment{Frame: scene, Chart: scene}, 0)
	r.Phase = round.Active
	i.flying = []*missile{{radar: r, shooter: other, target: self, position: r.Position, velocity: r.Velocity, life: 60, number: 1}}
	machine.brain.alerted = 1
	machine.clouded, machine.chaff = 10, 20 // the last bloom long gone, a full load
	if !i.defend(self, machine, 600) {
		t.Fatalf("no defence against an active round at %v", from)
	}
	return i, machine
}

// TestNotchDives: the expert's and the superhuman's notch goes down while the
// sky is behind the jet as the round sees it (#313), to the floor, and flies
// level with the sea behind it. The intermediate's flies level.
func TestNotchDives(t *testing.T) {
	high, low := flight.Vec3{Y: 3000}, flight.Vec3{Y: notch_floor - 500}
	_, a := notching(t, 4, high, flight.Vec3{Z: 1}, 1.05, flight.Vec3{X: -8000, Y: 3000})
	if a.brain.mode != "notch" || a.brain.aim.Y > -0.2 {
		t.Errorf("a round level with it, the sky behind the jet: %q with the aim %.2f up, want the beam going down", a.brain.mode, a.brain.aim.Y)
	}
	_, a = notching(t, 4, high, flight.Vec3{Z: 1}, 1.05, flight.Vec3{X: -8000, Y: 8000})
	if math.Abs(a.brain.aim.Y) > 0.01 {
		t.Errorf("a round above it, the sea behind the jet: the aim %.2f up, want the beam level", a.brain.aim.Y)
	}
	_, a = notching(t, 4, low, flight.Vec3{Z: 1}, 1.05, flight.Vec3{X: -8000, Y: low.Y})
	if math.Abs(a.brain.aim.Y) > 0.01 {
		t.Errorf("below the floor at %.0f m: the aim %.2f up, want the beam level", low.Y, a.brain.aim.Y)
	}
	_, a = notching(t, 2, high, flight.Vec3{Z: 1}, 1.05, flight.Vec3{X: -8000, Y: 3000})
	if a.brain.mode != "notch" || math.Abs(a.brain.aim.Y) > 0.01 {
		t.Errorf("the intermediate, a round level with it: %q with the aim %.2f up, want its beam level", a.brain.mode, a.brain.aim.Y)
	}
}

// TestNotchTurnsOntoTheBeam: a slow expert or superhuman off the beam pulls
// onto it at the notch's 4.5 g in burner (#313), where the energy floor's 2 g
// gave a round that woke at 18 km the time to take it; on the beam the floor
// rebuilds. The intermediate keeps the floor's 2 g.
func TestNotchTurnsOntoTheBeam(t *testing.T) {
	jet, from := flight.Vec3{Y: 3000}, flight.Vec3{X: -8000, Y: 3000}
	_, a := notching(t, 4, jet, flight.Vec3{X: -1}, 0.7, from)
	if b := a.brain; b.g != 4.5 || b.reheat != 1 {
		t.Errorf("slow, flying at the round: %.1f g in reheat %v, want 4.5 g in burner onto the beam", b.g, b.reheat)
	}
	_, a = notching(t, 4, jet, flight.Vec3{Z: 1}, 0.7, from)
	if b := a.brain; b.g > 2 || b.reheat != 1 {
		t.Errorf("slow, on the beam: %.1f g in reheat %v, want the floor's 2 g in burner", b.g, b.reheat)
	}
	_, a = notching(t, 2, jet, flight.Vec3{X: -1}, 0.7, from)
	if b := a.brain; b.mode != "notch" || b.g > 2 || b.reheat != 1 {
		t.Errorf("the intermediate slow, flying at the round: %q at %.1f g in reheat %v, want the floor's 2 g in burner", b.mode, b.g, b.reheat)
	}
}

// TestDefendChaffTerminal: the expert and the superhuman bloom chaff only
// inside the seeker's terminal range (#313), where its lock is taken and
// chaff can break it; the intermediate spends it from the first warning.
func TestDefendChaffTerminal(t *testing.T) {
	bloom := func(library int, span float64) bool {
		t.Helper()
		_, a := notching(t, library, flight.Vec3{Y: 3000}, flight.Vec3{Z: 1}, 1.05, flight.Vec3{X: -span, Y: 3000})
		if a.brain.mode != "notch" {
			t.Fatalf("library %d at %.0f km flew %q, want the notch", library, span/1000, a.brain.mode)
		}
		return a.brain.bloom
	}
	if !bloom(4, round.Terminal-1000) {
		t.Error("the machine kept its chaff inside terminal range")
	}
	if bloom(4, round.Terminal+3000) {
		t.Errorf("the machine bloomed chaff at %.0f km, outside terminal range", (round.Terminal+3000)/1000)
	}
	if !bloom(2, round.Terminal+3000) {
		t.Errorf("the intermediate kept its chaff at %.0f km", (round.Terminal+3000)/1000)
	}
}

// TestDefendSoonest: the expert and the superhuman defend the round due
// soonest (#313), not the nearest: a slow round close by held the beam while
// a fast one behind it came in off the beam and locked. A round inside the
// chaff's floor comes after one still outside it, whose lock the beam and the
// chaff can still break. The intermediate defends the nearest.
func TestDefendSoonest(t *testing.T) {
	guarded := func(library int, first, second float64) uint64 {
		t.Helper()
		i, novice, machine, self := radar_pair(t)
		other := -1
		for _, s := range i.slots() {
			if i.aircraft[s] == novice {
				other = s
			}
		}
		park(novice, flight.Vec3{X: 60000, Y: 3000}, flight.Vec3{X: 250})
		machine.brain.skill.library = library
		pace(machine, flight.Vec3{Y: 3000}, flight.Vec3{Z: 1}, 1.05)
		env := flight.Environment{Frame: scene, Chart: scene}
		lay := func(from flight.Vec3, speed float64, number uint64) *missile {
			r := round.New(from, flight.Vec3{Y: 3000}.Subtract(from).Normalize().Scale(speed), nil, env, 0)
			r.Phase = round.Active
			return &missile{radar: r, shooter: other, target: self, position: r.Position, velocity: r.Velocity, life: 60, number: number}
		}
		near := lay(flight.Vec3{X: -first, Y: 3000}, 450, 1)
		fast := lay(flight.Vec3{X: second, Y: 3000}, 1300, 2)
		i.flying = []*missile{near, fast}
		machine.brain.alerted = 1
		if !i.defend(self, machine, 600) {
			t.Fatal("no defence against two active rounds")
		}
		if library >= 3 && (i.beaten(machine, near, 600) || i.beaten(machine, fast, 600)) {
			t.Fatal("a round was judged beaten: the choice is not between two threats")
		}
		return machine.brain.guarding
	}
	if got := guarded(4, 3000, 7000); got != 2 { // 6.7 s and 5.4 s out
		t.Errorf("the machine defended round %d, want 2, the one due soonest", got)
	}
	if got := guarded(2, 3000, 7000); got != 1 {
		t.Errorf("the intermediate defended round %d, want 1, the nearest", got)
	}
	if got := guarded(4, round.Resolve-500, 9000); got != 2 { // 4.4 s and 6.9 s out
		t.Errorf("the machine defended round %d inside the chaff's floor, want 2, the one still outside it", got)
	}
	if got := guarded(4, round.Resolve+500, 9000); got != 1 { // 6.7 s and 6.9 s out
		t.Errorf("the machine defended round %d, want 1, due soonest with both outside the chaff's floor", got)
	}
}

// TestNotchLeansUnderARoundAbove: an expert or superhuman sinking on the
// beam under a round that looks down on it leans toward the round in the
// level, so its sink opens nothing from the round (#338); the intermediate
// flies the level beam.
func TestNotchLeansUnderARoundAbove(t *testing.T) {
	// radial flies the jet slow and sinking on the beam of a round 8 km off
	// in the level and the elevation given above it, and answers the radial
	// speed it would hold flying the aim's level course through the air at
	// its level airspeed with the sink it has.
	radial := func(library int, elevation float64) float64 {
		t.Helper()
		i, novice, machine, self := radar_pair(t)
		other := -1
		for _, s := range i.slots() {
			if i.aircraft[s] == novice {
				other = s
			}
		}
		park(novice, flight.Vec3{X: 60000, Y: 3000}, flight.Vec3{X: 250})
		b := machine.brain
		b.skill.library = library
		pace(machine, flight.Vec3{Y: 7600}, flight.Vec3{Z: 1}, 0.6) // under the floor: the burner, 2 g and the nose below the horizon
		s := &machine.model.State
		s.Velocity = s.Velocity.Add(flight.Vec3{Y: -s.Velocity.Length() * math.Tan(10*math.Pi/180)})
		from := flight.Vec3{X: -8000, Y: 7600 + 8000*math.Tan(elevation), Z: 0}
		r := round.New(from, s.Position.Subtract(from).Normalize().Scale(900), nil, flight.Environment{Frame: scene, Chart: scene}, 0)
		r.Phase = round.Active
		i.flying = []*missile{{radar: r, shooter: other, target: self, position: r.Position, velocity: r.Velocity, life: 60, number: 1}}
		b.alerted, b.guarding, b.lapse, b.askew = 1, 1, false, 0
		if !i.defend(self, machine, 600) || b.mode != "notch" {
			t.Fatalf("the defence flew %q, want the notch", b.mode)
		}
		line, _ := i.bearing(s.Position, r.Position)
		wind := flight.Wind(s.Position, s.Time, machine.model.Environment)
		air := s.Velocity.Subtract(wind)
		course := flight.Vec3{X: b.aim.X, Z: b.aim.Z}.Normalize().Scale(math.Hypot(air.X, air.Z)).Add(flight.Vec3{X: wind.X, Z: wind.Z}) // the aim is flown through the air
		return course.Add(flight.Vec3{Y: s.Velocity.Y}).Dot(line)
	}
	for _, elevation := range []float64{20, 40} {
		if got := radial(4, elevation*math.Pi/180); math.Abs(got) > 1 {
			t.Errorf("the machine sinking 10 degrees under a round %.0f degrees up flew a course %.1f m/s off its notch: its lean should cancel the sink", elevation, got)
		}
	}
	if got := radial(2, 40*math.Pi/180); got > -5 {
		t.Errorf("the intermediate sinking under a round 40 degrees up held %.1f m/s: it flies the level beam, opening by its sink", got)
	}
}

// TestSearchStokes: the search's two legs keep the jet's energy as the notch
// does (#313): the investigation of a lost contact, which an expert climbed
// toward at 100-130 kt, its nose a little below the horizon, or on it below
// 1,500 m; and the lane, which sets no power of its own, so the burner the
// floor lit goes out once the jet is back to corner.
func TestSearchStokes(t *testing.T) {
	i, _, machine, self := radar_pair(t)
	b := machine.brain
	b.target = -1
	b.contact, b.contacted = flight.Vec3{X: 20000, Y: 6000}, 600
	pace(machine, flight.Vec3{Y: 3000}, flight.Vec3{X: 1}, 0.7)
	i.hunt(self, machine, 700)
	if b.reheat != 1 || b.g > 2 || b.aim.Y >= 0 {
		t.Errorf("investigating a contact 3 km above at 0.7 of corner the jet flew reheat %v at %.1f g, aim %.2f up: want the burner at 2 g and the nose below the horizon", b.reheat, b.g, b.aim.Y)
	}
	b.stoked = false
	pace(machine, flight.Vec3{Y: 1000}, flight.Vec3{X: 1}, 0.7)
	i.hunt(self, machine, 710)
	if b.reheat != 1 || math.Abs(b.aim.Y) > 1e-9 {
		t.Errorf("investigating a contact above at 0.7 of corner from 1,000 m the jet flew reheat %v, aim %.2f up: want the burner and the nose on the horizon, with no height to dive into", b.reheat, b.aim.Y)
	}
	pace(machine, flight.Vec3{Y: 3000}, flight.Vec3{X: 1}, 0.7)
	b.contacted, b.mode, b.lane = 0, "cruise", flight.Vec3{}
	b.stoked, b.reheat = false, 0
	i.hunt(self, machine, 800)
	if b.reheat != 1 {
		t.Errorf("on the lane at 0.7 of corner the jet flew reheat %v, want the burner", b.reheat)
	}
	pace(machine, flight.Vec3{Y: 3000}, flight.Vec3{X: 1}, 1.05)
	i.hunt(self, machine, 900)
	if b.reheat != 0 || b.g != 1.4 {
		t.Errorf("on the lane past corner the jet flew reheat %v at %.1f g, want the lane's own military power at 1.4 g", b.reheat, b.g)
	}
}

// TestSearchForgetsTheLastLife: a respawned bot searches from its new spawn
// (#341). The contact it was investigating belonged to the life it lost, and
// its new jet flew to it for up to three minutes, the antenna pointed at it.
func TestSearchForgetsTheLastLife(t *testing.T) {
	i, _, machine, self := radar_pair(t)
	b := machine.brain
	b.target = -1
	b.contact, b.contacted = flight.Vec3{X: -20000, Y: 3000 + 4572}, 600
	b.reborn()
	pace(machine, flight.Vec3{Y: 3000}, flight.Vec3{X: 1}, 1.05)
	i.hunt(self, machine, 700)
	if b.g != 1.4 || b.lane == (flight.Vec3{}) || b.aim.X < 0.9 {
		t.Errorf("a new life searched at %.1f g, aim %+v: want the lane it flies at 1.4 g, not the last life's contact behind it", b.g, b.aim)
	}
	if e := i.antenna(machine, 700); e != 0 {
		t.Errorf("a new life pointed its antenna %.1f degrees up at the last life's contact: want level", e*180/math.Pi)
	}
}

// pace puts a jet level at a place, flying the given way at the fraction of
// corner speed, both equivalent airspeeds.
func pace(c *craft, position, direction flight.Vec3, fraction float64) {
	s := &c.model.State
	s.Position, s.Attitude, s.Velocity = position, flight.Quat{W: 1}, direction.Normalize().Scale(100)
	for k := 0; k < 4; k++ { // a wind makes the airspeed no simple multiple of the ground speed
		s.Velocity = s.Velocity.Scale(fraction * corner(c.model) / equivalent(c.model))
	}
}

// TestJournalSkipsAnOverriddenBypass: a rebuild decide() chose that the
// defence then overrides is never flown, so the journal leaves it out (#313):
// it once recorded the bypass every decision while the jet notched.
func TestJournalSkipsAnOverriddenBypass(t *testing.T) {
	bypasses := func(inbound bool) (int, string) {
		i, novice, machine, self := radar_pair(t)
		other := -1
		for _, s := range i.slots() {
			if i.aircraft[s] == novice {
				other = s
			}
		}
		park(novice, flight.Vec3{X: 60000, Y: 3000}, flight.Vec3{X: 250})
		machine.model.State.Position, machine.model.State.Velocity, machine.model.State.Attitude = flight.Vec3{Y: 3000}, flight.Vec3{Z: 250}, flight.Quat{W: 1}
		b := machine.brain
		b.journal = &journal{}
		b.decided, b.mode = 600, "rebuild" // decide() chose the rebuild this tick, and ponder leaves it be until the cadence comes round
		b.alerted = 1
		if inbound {
			r := round.New(flight.Vec3{X: -8000, Y: 3000}, flight.Vec3{X: 900}, nil, flight.Environment{Frame: scene, Chart: scene}, 0)
			r.Phase = round.Active
			i.flying = []*missile{{radar: r, shooter: other, target: self, position: r.Position, velocity: r.Velocity, life: 60, number: beaming(i, self, machine)}}
		}
		i.think(self, machine, 600)
		return len(b.journal.bypasses), b.mode
	}
	if n, mode := bypasses(false); n != 1 || mode != "rebuild" {
		t.Fatalf("with nothing inbound the rebuild journalled %d bypasses flying %q, want one flying the rebuild", n, mode)
	}
	if n, mode := bypasses(true); n != 0 || mode != "notch" {
		t.Errorf("a rebuild the notch overrode journalled %d bypasses flying %q, want none flying the notch", n, mode)
	}
}

// TestRadarPicture: the bot fights from what it senses. While its STT holds it
// has the jet as it is; once the lock is lost it has only its last look,
// carried on by that look's velocity - a notch costs it the picture too.
func TestRadarPicture(t *testing.T) {
	i, a, c, slot := radar_pair(t)
	b := a.brain
	b.target = slot
	park(c, flight.Vec3{X: 30000, Y: 3000}, flight.Vec3{X: -250})
	b.known[slot] = &track{when: 0, position: c.model.State.Position, velocity: c.model.State.Velocity}
	i.hunt(0, a, 1) // acquires the lock
	i.hunt(0, a, 2)
	if b.contact != c.model.State.Position {
		t.Fatalf("locked, the picture is %+v, not the jet at %+v", b.contact, c.model.State.Position)
	}
	a.emitter, a.lock = 1, -1                                             // the lock lost
	park(c, flight.Vec3{X: 30000, Y: 3000, Z: 4000}, flight.Vec3{Z: 250}) // and he has beamed away since the last look
	i.hunt(0, a, 120)
	want := flight.Vec3{X: 30000 - 250*2, Y: 3000}
	if b.contact.Subtract(want).Length() > 1e-6 {
		t.Fatalf("unlocked, the picture is %+v: want the last look carried on two seconds, %+v", b.contact, want)
	}
}

// TestCrankSeam: the crank is flown from the picture but yields to the WVR
// arbiter on the range. With its own round in midcourse and the target in the
// notch, so the picture is the last look carried on, the machine cranks with
// the jet beyond the seam, and not with it inside the seam however far off the
// stale picture puts it - nor with the picture inside, whatever the range.
func TestCrankSeam(t *testing.T) {
	cranked := func(truth, picture float64) bool {
		i, c, a, self := radar_pair(t) // the machine hunts the novice
		slot := -1
		for _, s := range i.slots() {
			if i.aircraft[s] == c {
				slot = s
			}
		}
		b := a.brain
		a.model.State.Position, a.model.State.Velocity, a.model.State.Attitude = flight.Vec3{Y: 3000}, flight.Vec3{X: 250}, flight.Quat{W: 1}
		a.emitter, a.lock = 1, -1
		park(c, flight.Vec3{X: truth, Y: 300}, flight.Vec3{Z: 250}) // on the beam against the sea: in the notch, no fresh lock
		b.target = slot
		b.known[slot] = &track{when: 0, position: flight.Vec3{X: picture, Y: 3000}, velocity: flight.Vec3{}}
		own := round.New(flight.Vec3{X: 500, Y: 3000}, flight.Vec3{X: 900}, &round.Target{Position: flight.Vec3{X: picture, Y: 3000}}, flight.Environment{Frame: scene, Chart: scene}, 0) // a radar shot: midcourse on the datalinked estimate
		if own.Phase >= round.Active {
			t.Fatalf("a fresh round is already %v: no midcourse to crank for", own.Phase)
		}
		i.flying = append(i.flying, &missile{radar: own, shooter: self, launcher: a, target: slot, position: own.Position, velocity: own.Velocity, life: 60})
		i.hunt(self, a, 120)
		if a.lock == slot {
			t.Fatalf("the radar locked the target in the notch: the picture is not the last look")
		}
		return b.cranked == 120
	}
	if !cranked(15000, 15000) {
		t.Error("no crank with its round in midcourse and the jet 15 km off: the overlay never fires")
	}
	if cranked(5000, 15000) {
		t.Error("cranked with the jet 5 km off, inside the seam, on a stale picture at 15 km")
	}
	if cranked(15000, 8000) {
		t.Error("cranked on a picture inside the seam: the bot believes the merge has come")
	}
}

// TestApproachSeam (#342): beyond the merge seam with nothing to crank for, a
// bot of any tier holds a line on its target at its block, rather than handing
// the flight path to the WVR arbiter, whose plays tie against a jet that far
// off and flip at every re-plan. It holds the line at 2 g, gets onto it from
// far off it at 4, and pulls out of a dive at the tier's pull (#350). Inside
// the seam the arbiter keeps it.
func TestApproachSeam(t *testing.T) {
	sentinel := flight.Vec3{Y: -1}
	type flown struct {
		approached, cranked bool
		aim, line           flight.Vec3
		g                   float64
	}
	fly := func(machine bool, height float64, velocity flight.Vec3, x, z float64) flown {
		i, novice, superhuman, _ := radar_pair(t)
		hunter, prey := novice, superhuman
		if machine {
			hunter, prey = superhuman, novice
		}
		self, slot := -1, -1
		for _, s := range i.slots() {
			switch i.aircraft[s] {
			case hunter:
				self = s
			case prey:
				slot = s
			}
		}
		b := hunter.brain
		hunter.model.State.Position, hunter.model.State.Velocity, hunter.model.State.Attitude = flight.Vec3{Y: height}, velocity, flight.Quat{W: 1}
		hunter.emitter, hunter.lock, hunter.release = 1, -1, 0 // no shot this tick: a round in midcourse would be the crank's
		prey.emitter, prey.lock = 0, -1                        // silent: neither pressed nor spiking it
		park(prey, flight.Vec3{X: x, Y: height, Z: z}, flight.Vec3{X: -250})
		b.target = slot
		b.known[slot] = &track{when: 120, position: prey.model.State.Position, velocity: prey.model.State.Velocity}
		b.aim, b.g = sentinel, 6
		i.hunt(self, hunter, 120)
		return flown{b.approach == 120, b.cranked == 120, b.aim, flight.Vec3{X: x, Z: z}.Normalize(), b.g}
	}
	level, dive := flight.Vec3{X: 250}, flight.Vec3{X: 250 * math.Cos(55*math.Pi/180), Y: -250 * math.Sin(55*math.Pi/180)}
	for _, machine := range []bool{false, true} {
		tier := "the novice"
		if machine {
			tier = "the superhuman"
		}
		for _, c := range []struct {
			name     string
			height   float64
			velocity flight.Vec3
			x, z, g  float64
		}{
			{"at its block, 10 degrees off the line", bvraltitude, level, 39400, 6900, 2},
			{"at its block, 45 degrees off the line", bvraltitude, level, 28000, 28000, 4},
			{"at its block in a 55 degree dive", bvraltitude, dive, 40000, 0, 7.5}, // the tier's pull (#350)
			{"10,000 ft under its block, 45 degrees off the line", 3000, level, 28000, 28000, 4},
		} {
			f := fly(machine, c.height, c.velocity, c.x, c.z) // 40 km off
			if !f.approached || f.cranked {
				t.Errorf("%s %s: approached %v, cranked %v; want the approach, not the arbiter or the crank", tier, c.name, f.approached, f.cranked)
				continue
			}
			if heading := (flight.Vec3{X: f.aim.X, Z: f.aim.Z}).Normalize(); heading.Dot(f.line) < math.Cos(1*math.Pi/180) {
				t.Errorf("%s %s aims %+v: want the line to its target, %+v", tier, c.name, heading, f.line)
			}
			if below := c.height < bvraltitude; below != (f.aim.Y > 0.01) || !below && math.Abs(f.aim.Y) > 0.01 {
				t.Errorf("%s %s aims %.2f up: want a climb to its block from below it and level at it", tier, c.name, f.aim.Y)
			}
			if f.g != c.g {
				t.Errorf("%s %s pulls to %.1f g: want %.1f", tier, c.name, f.g, c.g)
			}
		}
		if f := fly(machine, bvraltitude, level, 3500, 3500); f.approached || f.cranked || f.aim != sentinel { // 5 km off: the merge
			t.Errorf("%s inside the seam flew the approach (aim %+v): the arbiter's flight path was overridden", tier, f.aim)
		}
	}
}

// TestApproachRecovers: the approach pulls out of a drag's dive at the tier's
// pull (#350). The novice in 01a298c1 came out of its drag at 17,500 ft in a 48
// degree dive at 607 kt, 75 degrees off the line to the pilot and banked past
// the vertical, and the approach's firm 4 g took 13 s to swing it back onto
// him, bottoming 6,350 ft lower at 11,165 ft. From that state each tier flies
// the approach for 20 s against a silent jet 44 km off.
func TestApproachRecovers(t *testing.T) {
	type flown struct {
		lost, off float64 // the most height lost, m; the flight path's angle off the line to its target at the end, degrees
		other     int     // ticks flown in another mode
	}
	fly := func(machine bool) flown {
		t.Helper()
		i, novice, superhuman, _ := radar_pair(t)
		hunter, prey := novice, superhuman
		if machine {
			hunter, prey = superhuman, novice
		}
		slot := -1
		for _, s := range i.slots() {
			if i.aircraft[s] == prey {
				slot = s
			}
		}
		const start = 5340.0
		dive, away, bank := 48*math.Pi/180, 75*math.Pi/180, 110*math.Pi/180
		heading := flight.Vec3{X: math.Cos(away), Z: math.Sin(away)}
		forward := heading.Scale(math.Cos(dive)).Add(flight.Vec3{Y: -math.Sin(dive)})
		above := (flight.Vec3{Y: 1}).Subtract(forward.Scale(forward.Y)).Normalize() // wings level
		outward := forward.Cross(above).Normalize()
		if outward.X > 0 {
			outward = outward.Scale(-1) // the side away from him: the slice carried on
		}
		hunter.model.State.Position, hunter.model.State.Velocity = flight.Vec3{Y: start}, forward.Scale(312)
		hunter.model.State.Attitude = flight.Basis(forward, above.Scale(math.Cos(bank)).Add(outward.Scale(math.Sin(bank))))
		hunter.emitter, hunter.lock, hunter.release = 1, -1, 0
		hunter.amraams, hunter.missiles = 0, 0 // nothing to shoot, so nothing to crank for
		b := hunter.brain
		b.target, b.missiles = slot, 0
		var f flown
		for tick := uint64(600); tick < 600+60*20; tick++ {
			park(prey, flight.Vec3{X: 44000, Y: 7100}, flight.Vec3{X: -250})
			prey.emitter, prey.lock, prey.amraams, prey.missiles = 0, -1, 0, 0 // silent and unarmed: neither pressing nor threatening it
			b.known[slot] = &track{when: tick, position: prey.model.State.Position, velocity: prey.model.State.Velocity}
			i.Step(tick, nil)
			if !hunter.alive || hunter.model == nil {
				t.Fatalf("the jet under test died at tick %d", tick)
			}
			if b.mode != "approach" {
				f.other++
			}
			f.lost = math.Max(f.lost, start-hunter.model.State.Position.Y)
		}
		line := prey.model.State.Position.Subtract(hunter.model.State.Position).Normalize()
		f.off = math.Acos(clamp(hunter.model.State.Velocity.Normalize().Dot(line), -1, 1)) * 180 / math.Pi
		return f
	}
	for _, machine := range []bool{false, true} {
		tier := "the novice"
		if machine {
			tier = "the superhuman"
		}
		f := fly(machine)
		fmt.Printf("  %-14s out of the dive: lost %.0f ft, %.0f degrees off the line after 20 s, %d ticks in another mode\n", tier, f.lost*3.281, f.off, f.other)
		if f.other > 0 {
			t.Errorf("%s flew %d of 1,200 ticks outside the approach", tier, f.other)
		}
		if f.lost > 1500 {
			t.Errorf("%s gave up %.0f ft pulling out of the dive: want under 4,900 (#350)", tier, f.lost*3.281)
		}
		if f.off > 20 {
			t.Errorf("%s still flew %.0f degrees off the line to its target after 20 s", tier, f.off)
		}
	}
}

// TestApproachYields: beyond the seam a reflex decide() handed the controls to
// keeps them (#344), the approach's and the crank's alike, and a leg that does
// fly names itself and fills the demand with its own command, so the recorded
// doctrine and the journal say what flew.
func TestApproachYields(t *testing.T) {
	sentinel := flight.Vec3{Y: -1}
	type flown struct {
		approached, cranked bool
		aim                 flight.Vec3
		g                   float64
		mode                string
		demand              Demand
	}
	fly := func(mode string, own bool) flown {
		t.Helper()
		i, novice, machine, _ := radar_pair(t)
		self, slot := -1, -1
		for _, s := range i.slots() {
			switch i.aircraft[s] {
			case machine:
				self = s
			case novice:
				slot = s
			}
		}
		b := machine.brain
		machine.model.State.Position, machine.model.State.Velocity, machine.model.State.Attitude = flight.Vec3{Y: bvraltitude}, flight.Vec3{X: 250}, flight.Quat{W: 1}
		machine.emitter, machine.lock, machine.release = 1, -1, 0 // no shot this tick
		novice.emitter, novice.lock = 0, -1                       // silent: neither pressed nor spiking it
		park(novice, flight.Vec3{X: 28000, Y: bvraltitude, Z: 28000}, flight.Vec3{X: -250})
		b.target = slot
		b.known[slot] = &track{when: 120, position: novice.model.State.Position, velocity: novice.model.State.Velocity}
		if own {
			r := round.New(flight.Vec3{X: 500, Y: bvraltitude}, flight.Vec3{X: 900}, &round.Target{Position: novice.model.State.Position}, flight.Environment{Frame: scene, Chart: scene}, 0)
			i.flying = append(i.flying, &missile{radar: r, shooter: self, launcher: machine, target: slot, position: r.Position, velocity: r.Velocity, life: 60})
		}
		b.mode, b.aim, b.g, b.demand = mode, sentinel, 6, Demand{Law: 6, Corner: 6, Capped: 6}
		i.hunt(self, machine, 120)
		return flown{b.approach == 120, b.cranked == 120, b.aim, b.g, b.mode, b.demand}
	}
	for _, own := range []bool{false, true} {
		leg := "approach"
		if own {
			leg = "crank"
		}
		f := fly("press", own) // 40 km off, the arbiter's play
		if f.approached != !own || f.cranked != own {
			t.Errorf("with the arbiter's play, approached %v and cranked %v: want the %s", f.approached, f.cranked, leg)
			continue
		}
		if f.mode != leg {
			t.Errorf("the %s records its doctrine as %q", leg, f.mode)
		}
		if want := (Demand{Law: f.g, Corner: f.g, Capped: f.g}); f.demand != want {
			t.Errorf("the %s commands %.1f g but the demand reads %+v", leg, f.g, f.demand)
		}
		for reflex := range reflexes {
			f := fly(reflex, own)
			if f.approached || f.cranked || f.aim != sentinel || f.g != 6 || f.mode != reflex {
				t.Errorf("with a round %v aloft, the %s reflex lost the controls: approached %v, cranked %v, aim %+v, %.1f g, mode %q", own, reflex, f.approached, f.cranked, f.aim, f.g, f.mode)
			}
		}
	}
}

// TestEvadeBreaks: the evade breaks across the round at the tier's pull (#349).
// It aimed along the jet's own wing, read again at every decision, so the aim
// moved as the jet rolled: the novice in 01a298c1 asked 7.5 g and flew 0.6-3.3 g
// at 123-175 degrees of bank for 6.5 s, its velocity turning from 28 to 51
// degrees off the round's line, and the round fused 1.0 m off. Each tier here
// meets a heater held 3 km off, 30 degrees right of its nose and 35 above, and
// once rolled onto the break must pull hard and put the round on its beam.
func TestEvadeBreaks(t *testing.T) {
	type flown struct {
		pull, beam float64 // mean load factor from the second to the sixth second, g; the most the velocity got off the round's line, degrees
		other      int     // ticks of the six seconds flown in another mode
		started    bool
	}
	fly := func(machine bool) flown {
		t.Helper()
		i, novice, superhuman, _ := radar_pair(t)
		target, other := novice, superhuman
		if machine {
			target, other = superhuman, novice
		}
		self, slot := -1, -1
		for _, s := range i.slots() {
			switch i.aircraft[s] {
			case other:
				self = s
			case target:
				slot = s
			}
		}
		target.model.State.Position, target.model.State.Velocity, target.model.State.Attitude = flight.Vec3{Y: 6000}, flight.Vec3{X: 300}, flight.Quat{W: 1}
		park(other, flight.Vec3{X: -150000, Y: 6000}, flight.Vec3{X: -250}) // far astern, flying away: nothing but the round
		other.emitter, other.lock = 0, -1
		up, right := 35*math.Pi/180, 30*math.Pi/180
		line := flight.Vec3{X: math.Cos(up) * math.Cos(right), Y: math.Sin(up), Z: math.Cos(up) * math.Sin(right)}
		m := &missile{shooter: self, launcher: other, target: slot, life: 60, burn: 2, number: 77}
		i.flying = append(i.flying, m)
		b := target.brain
		b.noticed, b.judged = map[uint64]bool{77: true}, map[uint64]bool{77: true}
		b.alert = 1 // seen long ago: the reaction delay has run
		var f flown
		var load float64
		samples, from := 0, uint64(0)
		for tick := uint64(600); tick < 600+60*10; tick++ {
			me := target.model.State
			// Held 3 km off on its line, closing, and still guiding: the top
			// tiers leave a beaten round alone.
			m.position, m.velocity, m.burn, m.life = me.Position.Add(line.Scale(3000)), line.Scale(-800), 2, 60
			m.loose, m.blind = false, 0
			i.Step(tick, nil)
			if !target.alive || target.model == nil {
				t.Fatalf("the jet under test died at tick %d", tick)
			}
			if !f.started {
				if b.mode != "evade" {
					continue
				}
				f.started, from = true, tick
			}
			if tick-from >= 360 {
				break
			}
			if b.mode != "evade" {
				f.other++
			}
			if tick-from >= 120 {
				load += target.model.Nz()
				samples++
			}
			velocity := target.model.State.Velocity
			if off := math.Acos(math.Max(-1, math.Min(1, velocity.Normalize().Dot(line)))) * 180 / math.Pi; off > f.beam {
				f.beam = off
			}
		}
		f.pull = load / math.Max(1, float64(samples))
		return f
	}
	for _, machine := range []bool{false, true} {
		tier := "the novice"
		if machine {
			tier = "the superhuman"
		}
		f := fly(machine)
		fmt.Printf("  %-14s evade: mean %.2f g from 2 s to 6 s, velocity up to %.0f degrees off the round's line, %d ticks in another mode\n", tier, f.pull, f.beam, f.other)
		if !f.started || f.other > 0 {
			t.Errorf("%s evaded a heater 3 km off: started %v, %d of 360 ticks in another mode", tier, f.started, f.other)
			continue
		}
		if f.pull < 5 {
			t.Errorf("%s evaded at a mean %.2f g against its 7.5 g pull: the break rolls and does not pull (#349)", tier, f.pull)
		}
		if f.beam < 80 {
			t.Errorf("%s turned its velocity only %.0f degrees off the round's line in six seconds: the round never reached its beam (#349)", tier, f.beam)
		}
	}
}

// TestEvadeHoldsItsSide: the evade picks its side of a round once (#349), away
// from it where the flight path leans, and holds it while that round's line
// wanders across the nose; a new round is judged afresh.
func TestEvadeHoldsItsSide(t *testing.T) {
	i, novice, machine, _ := radar_pair(t)
	self, slot := -1, -1
	for _, s := range i.slots() {
		switch i.aircraft[s] {
		case machine:
			self = s
		case novice:
			slot = s
		}
	}
	b := novice.brain
	novice.model.State.Position, novice.model.State.Velocity, novice.model.State.Attitude = flight.Vec3{Y: bvraltitude}, flight.Vec3{X: 250}, flight.Quat{W: 1}
	park(machine, flight.Vec3{X: 30000, Y: bvraltitude}, flight.Vec3{X: -250})
	off := 5 * math.Pi / 180
	place := func(m *missile, side float64) { // 3 km out, 5 degrees to that side of the nose, closing
		line := flight.Vec3{X: math.Cos(off), Z: side * math.Sin(off)}
		m.position, m.velocity = novice.model.State.Position.Add(line.Scale(3000)), line.Scale(-800)
	}
	first := &missile{shooter: self, launcher: machine, target: slot, life: 20, burn: 2, number: 77}
	i.flying = append(i.flying, first)
	b.noticed, b.judged = map[uint64]bool{77: true, 78: true}, map[uint64]bool{77: true, 78: true}
	b.alert = 1 // seen long ago: the reaction delay has run
	turn := func() float64 {
		t.Helper()
		i.decide(slot, novice, 6000)
		if b.mode != "evade" {
			t.Fatalf("mode %q against a heater 3 km off: want the evade", b.mode)
		}
		return math.Copysign(1, b.aim.Z)
	}
	place(first, 1)
	chosen := turn()
	if chosen != -1 {
		t.Errorf("against a round right of the nose the break turns %+.0f: want away from it, to the left", chosen)
	}
	place(first, -1)
	if side := turn(); side != chosen {
		t.Errorf("the round's line crossed the nose and the break reversed from %+.0f to %+.0f: want its side held (#349)", chosen, side)
	}
	first.life = 0 // gone: the next round is judged on its own
	second := &missile{shooter: self, launcher: machine, target: slot, life: 20, burn: 2, number: 78}
	place(second, -1)
	i.flying = append(i.flying, second)
	if side := turn(); side != -chosen {
		t.Errorf("a new round left of the nose: the break turns %+.0f, want away from it, to the right", side)
	}
}

// TestEvadeReheat: the evade cuts the burner against a heater, whose decoy the
// plume outshines, and keeps it against a radar round, which never sees the
// plume and which the break's speed defeats (#344).
func TestEvadeReheat(t *testing.T) {
	reheat := func(radar bool) (string, float64) {
		t.Helper()
		i, novice, machine, _ := radar_pair(t)
		self, slot := -1, -1
		for _, s := range i.slots() {
			switch i.aircraft[s] {
			case machine:
				self = s
			case novice:
				slot = s
			}
		}
		b := novice.brain
		novice.model.State.Position, novice.model.State.Velocity, novice.model.State.Attitude = flight.Vec3{Y: bvraltitude}, flight.Vec3{X: 250}, flight.Quat{W: 1}
		park(machine, flight.Vec3{X: 30000, Y: bvraltitude}, flight.Vec3{X: -250})
		from := flight.Vec3{X: 3000, Y: bvraltitude}
		m := &missile{shooter: self, launcher: machine, target: slot, position: from, velocity: flight.Vec3{X: -800}, life: 20, burn: 2, number: 77}
		if radar {
			m.radar = round.New(from, m.velocity, &round.Target{Position: novice.model.State.Position}, flight.Environment{Frame: scene, Chart: scene}, 0)
			m.position, m.velocity = m.radar.Position, m.radar.Velocity
		}
		i.flying = append(i.flying, m)
		b.noticed, b.judged = map[uint64]bool{77: true}, map[uint64]bool{77: true}
		b.alert = 1 // seen long ago: the reaction delay has run
		b.reheat = 0.5
		i.decide(slot, novice, 6000)
		return b.mode, b.reheat
	}
	if mode, r := reheat(false); mode != "evade" || r != 0 {
		t.Errorf("against a heater 3 km off: mode %q, burner %.1f; want the evade in military power", mode, r)
	}
	if mode, r := reheat(true); mode != "evade" || r != 1 {
		t.Errorf("against a radar round 3 km off: mode %q, burner %.1f; want the evade in burner", mode, r)
	}
}

// TestCrankPressed: pressed (#313), the expert and the superhuman fly the
// crank with no round of their own to support, in burner, and climb level with
// a jet above their block, no higher than the ceiling. The intermediate cranks
// only for a round of its own, at its block, in the power it had.
func TestCrankPressed(t *testing.T) {
	type flown struct {
		cranked bool
		up      float64
		reheat  float64
	}
	fly := func(library int, pressed, own bool, height, above float64) flown {
		t.Helper()
		i, c, a, self := radar_pair(t)
		slot := -1
		for _, s := range i.slots() {
			if i.aircraft[s] == c {
				slot = s
			}
		}
		b := a.brain
		b.skill.library = library
		a.model.State.Position, a.model.State.Velocity, a.model.State.Attitude = flight.Vec3{Y: height}, flight.Vec3{X: 250}, flight.Quat{W: 1}
		a.emitter, a.lock, a.release = 1, -1, 0 // just fired: nothing of its own leaves the rail
		park(c, flight.Vec3{X: 30000, Y: above}, flight.Vec3{Z: 250})
		c.emitter, c.lock = 0, -1
		b.target = slot
		b.known[slot] = &track{when: 0, position: flight.Vec3{X: 30000, Y: above}, velocity: flight.Vec3{Z: 250}}
		if pressed {
			b.heard = map[uint64]uint64{7: 1} // a round fired at it, heard and gone
		}
		if own {
			r := round.New(flight.Vec3{X: 500, Y: height}, flight.Vec3{X: 900}, &round.Target{Position: flight.Vec3{X: 30000, Y: above}}, flight.Environment{Frame: scene, Chart: scene}, 0)
			i.flying = append(i.flying, &missile{radar: r, shooter: self, launcher: a, target: slot, position: r.Position, velocity: r.Velocity, life: 60})
		}
		b.throttle, b.reheat = 1, 0
		i.hunt(self, a, 120)
		return flown{b.cranked == 120, b.aim.Y, b.reheat}
	}
	if f := fly(4, true, false, 7000, 9000); !f.cranked || f.up <= 0 || f.reheat != 1 {
		t.Errorf("the machine pressed, 2 km below him: cranked %v, aim %.2f up, reheat %v; want the crank climbing to him in burner", f.cranked, f.up, f.reheat)
	}
	if f := fly(4, false, false, 7000, 9000); f.cranked {
		t.Error("the machine cranked with nothing at it and no round of its own")
	}
	if f := fly(4, false, true, 7000, 9000); !f.cranked || f.up <= 0 || f.reheat != 0 {
		t.Errorf("the machine supporting its round, not pressed: cranked %v, aim %.2f up, reheat %v; want the crank climbing to him in military power", f.cranked, f.up, f.reheat)
	}
	if f := fly(4, true, false, ceiling+300, ceiling+2300); !f.cranked || f.up >= 0 {
		t.Errorf("the machine pressed above the ceiling, a jet higher still: aim %.2f up, want it down to the ceiling", f.up)
	}
	if f := fly(2, true, false, 7000, 9000); f.cranked {
		t.Error("the intermediate cranked pressed with no round of its own")
	}
	if f := fly(2, true, true, 7000, 9000); !f.cranked || f.up >= 0 || f.reheat != 0 {
		t.Errorf("the intermediate supporting its round 2 km below him: cranked %v, aim %.2f up, reheat %v; want the crank down to its block in military power", f.cranked, f.up, f.reheat)
	}
}

// TestRadarParity reads the pilot's radar (radar.ts) where the monorepo has it
// and holds the bot's constants to it.
func TestRadarParity(t *testing.T) {
	source, err := os.ReadFile("../../../apps/air/web/src/game/radar.ts")
	if err != nil {
		t.Skip("apps/air is not beside world: the parity check needs the monorepo")
	}
	read := func(pattern string) float64 {
		m := regexp.MustCompile(pattern).FindSubmatch(source)
		if m == nil {
			t.Fatalf("radar.ts: %s not found", pattern)
		}
		v, err := strconv.ParseFloat(string(m[1]), 64)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, c := range []struct {
		name      string
		ts, world float64
	}{
		{"BASE", read(`const BASE = ([0-9.]+) \* NM`) * 1852, radar_base},
		{"CLUTTER", read(`const CLUTTER = ([0-9.]+)`), radar_clutter},
		{"EDGE", read(`const EDGE = ([0-9.]+)`), round.Edge},
		{"EARTH", read(`const EARTH = ([0-9.]+)`), round.Earth},
		{"HOLD", read(`const HOLD = ([0-9.]+)`), radar_hold},
		{"MEMORY", read(`const MEMORY = ([0-9.]+)`), radar_memory / 60},
		{"NOTCH", read(`const NOTCH = ([0-9.]+)`), round.Notch},
		{"BURNTHROUGH", read(`const BURNTHROUGH = ([0-9.]+)`), round.Burnthrough},
		{"aspect", read(`return 1 - ([0-9.]+) \* along`), 1 - aspect(flight.Vec3{X: 1}, flight.Vec3{X: 100})},
		{"BEAM", read(`const BEAM = ([0-9.]+)`), radar_beam},
		{"TILT", read(`const TILT = ([0-9.]+)`), radar_tilt},
		{"sweep ticks", math.Round(2 * read(`export const WIDTHS = \[([0-9.]+),`) / read(`const SWEEP = ([0-9.]+)`) * 60), radar_sweep},
		{"stationary", read(`if \(speed < 20\) return ([0-9.]+)`), aspect(flight.Vec3{X: 1}, flight.Vec3{})},
	} {
		if math.Abs(c.ts-c.world) > 1e-9 {
			t.Errorf("%s: the pilot's radar has %g, the bot's %g", c.name, c.ts, c.world)
		}
	}
	// The bot searches the pilot's default bars: BARS[bars] in radar.ts.
	var bars []int
	for _, n := range strings.Split(string(regexp.MustCompile(`export const BARS = \[([0-9, ]+)\]`).FindSubmatch(source)[1]), ",") {
		v, _ := strconv.Atoi(strings.TrimSpace(n))
		bars = append(bars, v)
	}
	if index := int(read(`\n  bars = ([0-9]+) //`)); bars[index] != radar_bars {
		t.Errorf("bars: the pilot's radar searches %d by default, the bot %d", bars[index], radar_bars)
	}
}

// TestRadarBars: a bot's search covers its bars about where its antenna
// points - level with no target, on the target's last known position with
// one - as the pilot's four-bar scan does.
func TestRadarBars(t *testing.T) {
	i, a, c, slot := radar_pair(t)
	a.model.State.Position = flight.Vec3{Y: 8000} // high enough that a target seven degrees down is still over the sea
	up := func(degrees float64) {
		span := 15 * 1852.0
		park(c, flight.Vec3{X: span, Y: 8000 + span*math.Tan(degrees*math.Pi/180)}, flight.Vec3{X: -250})
	}
	look := func() bool { // any look in ten frames
		for tick := uint64(0); tick < 10*radar_frame; tick += radar_frame {
			if i.painted(a, c, tick) {
				return true
			}
		}
		return false
	}
	for _, k := range []struct {
		degrees float64
		want    bool
	}{{0, true}, {6.4, true}, {-6.4, true}, {7, false}, {-7, false}, {12, false}} {
		up(k.degrees)
		if look() != k.want {
			t.Errorf("a target %+.1f degrees off level, the antenna level: painted %v, want %v", k.degrees, !k.want, k.want)
		}
	}
	up(12)
	a.brain.target = slot
	a.brain.known[slot] = &track{when: 0, position: c.model.State.Position, velocity: c.model.State.Velocity}
	if !look() {
		t.Error("a target twelve degrees up never painted with the antenna on its last known position")
	}
	delete(a.brain.known, slot)
	if look() {
		t.Error("a target twelve degrees up painted with nothing to point the antenna at")
	}
}

// TestRadarAntenna: the antenna follows the target's track carried on from
// its last sighting, not the sighting itself.
func TestRadarAntenna(t *testing.T) {
	i, a, _, slot := radar_pair(t)
	a.brain.target = slot
	a.brain.known[slot] = &track{when: 0, position: flight.Vec3{X: 10000, Y: 3000}, velocity: flight.Vec3{Y: 100}}
	if e := i.antenna(a, 600); math.Abs(e-math.Atan2(1000, 10000)) > 1e-3 { // ten seconds on: 1,000 m above where he was seen
		t.Errorf("antenna %.2f degrees, want %.2f: on the track carried on", e*180/math.Pi, math.Atan2(1000, 10000)*180/math.Pi)
	}
	a.brain.known[slot] = &track{when: 0, position: flight.Vec3{X: 1000, Y: 30000}}
	if e := i.antenna(a, 0); e != radar_tilt { // nearly overhead: the antenna stops at its gimbal
		t.Errorf("antenna %.1f degrees at a target nearly overhead, want the %.1f degree gimbal", e*180/math.Pi, radar_tilt*180/math.Pi)
	}

	// Investigating a lost contact the antenna searches where it was (#313):
	// an expert searched level for a pilot 15,000 ft above it.
	a.brain.target = -1
	a.brain.contact, a.brain.contacted = flight.Vec3{X: 10000, Y: 3000 + 4572}, 600
	if e := i.antenna(a, 700); math.Abs(e-math.Atan2(4572, 10000)) > 1e-3 {
		t.Errorf("antenna %.2f degrees investigating a contact 15,000 ft above, want %.2f", e*180/math.Pi, math.Atan2(4572, 10000)*180/math.Pi)
	}
	if e := i.antenna(a, 600+10800); e != 0 {
		t.Errorf("antenna %.2f degrees three minutes after the contact, when the search no longer flies to it: want level", e*180/math.Pi)
	}
}

// TestRadarFrame: one look per frame, the frame every bar swept once - the
// roll holds through bars x sweep ticks and changes between frames.
func TestRadarFrame(t *testing.T) {
	i, a, c, _ := radar_pair(t)
	park(c, flight.Vec3{X: 41 * 1852, Y: 3000}, flight.Vec3{X: -100, Z: 230}) // flanking, 0.8 of its 50.6 nm detection: the odds are near even
	frame := uint64(radar_bars * radar_sweep)
	seen, missed := 0, 0
	for k := uint64(0); k < 60; k++ {
		first, last := i.painted(a, c, k*frame), i.painted(a, c, k*frame+frame-1)
		if first != last {
			t.Fatalf("frame %d: the look changed inside the frame", k)
		}
		if first {
			seen++
		} else {
			missed++
		}
	}
	if seen == 0 || missed == 0 {
		t.Errorf("sixty frames at even odds painted %d and missed %d: the rolls are not per frame", seen, missed)
	}
}

// TestHumanLockIsHeld: a human's STT was whatever the client reported - the
// server checked only that the slot existed - so a modified client locked a jet
// behind it, far outside its radar's reach or beaming in the notch, fired on
// it with the target's exact position and velocity for an estimate, and kept
// the datalink feeding truth for as long as it liked. Each tick the lock is
// held to the radar the client flies, and one that fails drops to search.
func TestHumanLockIsHeld(t *testing.T) {
	i, a, c, slot := radar_pair(t)
	a.bot = false // the reporting jet stands for a human; locks never judges a bot
	own := -1
	for s, k := range i.aircraft {
		if k == a {
			own = s
		}
	}
	held := func(position, velocity flight.Vec3, ticks uint64) bool {
		park(c, position, velocity)
		i.Radar(own, 1, -1, 0) // each case a fresh lock
		i.Radar(own, 2, slot, 0)
		for tick := uint64(1); tick <= ticks; tick++ {
			i.locks(tick)
		}
		return a.emitter == 2 && a.lock == slot
	}
	if !held(flight.Vec3{X: 20000, Y: 3000}, flight.Vec3{Z: 250}, 1) {
		t.Fatal("a lock on a beaming target 20 km ahead, the sky behind it, was dropped")
	}
	if !held(flight.Vec3{X: 20000, Z: -20000, Y: 3000}, flight.Vec3{Z: 250}, 1) {
		t.Error("a lock 45 degrees off the nose, inside the ±70 degree gimbal, was dropped")
	}
	if held(flight.Vec3{X: -20000, Y: 3000}, flight.Vec3{X: 250}, 1) {
		t.Error("a lock on a jet behind the radar was kept")
	}
	if held(flight.Vec3{X: 200000, Y: 3000}, flight.Vec3{Z: 250}, 1) {
		t.Error("a lock 200 km away, past any range the radar holds, was kept")
	}
	// The antenna's elevation gimbal, off the jet's own nose: a jet 75
	// degrees above a level one is past it, one 45 degrees above is not, and
	// one 75 degrees above holds while the nose is pitched up 70 degrees at
	// him, and not while it is pitched 70 degrees down, away from him.
	above := func(degrees float64) flight.Vec3 {
		return flight.Vec3{X: 5000, Y: 3000 + 5000*math.Tan(degrees*math.Pi/180)}
	}
	if held(above(75), flight.Vec3{X: -250}, 1) {
		t.Error("a lock 75 degrees above a level jet, past the antenna's 60 degree gimbal, was kept")
	}
	if !held(above(45), flight.Vec3{X: -250}, 1) {
		t.Error("a lock 45 degrees above a level jet, inside the antenna's gimbal, was dropped")
	}
	a.model.State.Attitude = flight.Axis(flight.Vec3{Z: 1}, 70*math.Pi/180)
	if up := a.model.State.Attitude.Rotate(flight.Vec3{X: 1}).Y; up < 0.9 {
		t.Fatalf("the pitched jet's nose points %.2f up, want 70 degrees up", up)
	}
	if !held(above(75), flight.Vec3{X: -250}, 1) {
		t.Error("a lock 75 degrees up with the nose pitched up 70 degrees at him was dropped")
	}
	a.model.State.Attitude = flight.Axis(flight.Vec3{Z: 1}, -70*math.Pi/180)
	if held(above(75), flight.Vec3{X: -250}, 1) {
		t.Error("a lock 75 degrees up with the nose pitched 70 degrees down, away from him, was kept")
	}
	a.model.State.Attitude = flight.Quat{W: 1}
	// The hold range and the memory are a lock's the server has already held
	// (#559): taken as such from the first report, a modified client formed a
	// lock out to radar_hold of the detection edge, and re-took a notched or
	// jammed jet for the memory at a time. A lock formed on a jet the radar
	// paints, starved by his turn into the notch, coasts the memory.
	kept := func(from, to flight.Vec3, ticks uint64) bool {
		held(from, flight.Vec3{Z: 250}, 1)
		park(c, to, flight.Vec3{Z: 250})
		for tick := uint64(2); tick <= ticks+1; tick++ {
			i.locks(tick)
		}
		return a.emitter == 2 && a.lock == slot
	}
	sky, notch := flight.Vec3{X: 20000, Y: 3000}, flight.Vec3{X: 20000, Y: 300}
	if !kept(sky, notch, radar_memory) {
		t.Error("a lock in the notch dropped inside the radar's memory")
	}
	if kept(sky, notch, radar_memory+2) {
		t.Error("a lock in the notch outlasted the radar's memory")
	}
	if held(notch, flight.Vec3{Z: 250}, 1) {
		t.Error("a fresh lock on a jet in the notch was taken")
	}
	if !kept(sky, notch, 1) {
		t.Fatal("a lock in the notch dropped on its first starved tick")
	}
	i.Radar(own, 1, -1, 0)
	i.Radar(own, 2, slot, 0)
	i.locks(3)
	if a.emitter == 2 {
		t.Error("a lock reported again on a jet in the notch was taken as the one held before, for the memory again")
	}
	park(c, flight.Vec3{X: 50000, Y: 3000}, flight.Vec3{Z: 250})
	edge := i.detection(a, c)
	beyond, inside := flight.Vec3{X: 1.1 * edge, Y: 3000}, flight.Vec3{X: 0.9 * edge, Y: 3000}
	park(c, beyond, flight.Vec3{Z: 250})
	if reach := i.detection(a, c); 1.1*edge <= reach || 1.1*edge >= radar_hold*reach {
		t.Fatalf("a jet %.0f m out sits outside the hold range %.0f or inside the detection range %.0f", 1.1*edge, radar_hold*reach, reach)
	}
	if held(beyond, flight.Vec3{Z: 250}, 1) {
		t.Error("a fresh lock past the detection range, inside the hold range, was taken")
	}
	if !kept(inside, beyond, 1) {
		t.Error("a lock taken inside the detection range dropped as he ran out to 1.1 of it, inside the hold range")
	}
	// And the session holds every tick to it, before any input reads a lock.
	park(c, flight.Vec3{X: -20000, Y: 3000}, flight.Vec3{X: 250})
	i.Radar(own, 1, -1, 0)
	i.Radar(own, 2, slot, 0)
	i.Step(1, nil)
	if a.emitter == 2 {
		t.Error("a tick of the session kept a lock on a jet behind the radar")
	}
}

// TestTwsShot: a human in a match fires a supported AMRAAM from TWS, as the
// pilot does in single player (#270). The trigger names his L&S, and the
// server takes the shot only where its own physics says his search paints the
// jet: radiating in search, inside the gimbal, inside what the scan reaches in
// elevation and inside the detection range, out of the notch. A jammer starves
// a lock, not a search. The round is handed the server's look, and his
// trackfile supports it while he reports it and still paints him, never onto a
// teammate and never a round of his previous life. A trackfile coasting
// radar_track past its last paint takes the shot on that look carried on.
func TestTwsShot(t *testing.T) {
	i, a, c, slot := radar_pair(t)
	a.bot = false
	own := -1
	for s, k := range i.aircraft {
		if k == a {
			own = s
		}
	}
	look := func(position, velocity flight.Vec3, mode int) bool {
		park(c, position, velocity)
		i.Radar(own, mode, -1, 0)
		_, ok := i.scanned(a, slot)
		return ok
	}
	if !look(flight.Vec3{X: 20000, Y: 3000}, flight.Vec3{Z: 250}, 1) {
		t.Fatal("his search does not paint a jet 20 km ahead, the sky behind it")
	}
	if look(flight.Vec3{X: -20000, Y: 3000}, flight.Vec3{X: 250}, 1) {
		t.Error("a TWS shot at a jet behind the radar")
	}
	if look(flight.Vec3{X: 200000, Y: 3000}, flight.Vec3{Z: 250}, 1) {
		t.Error("a TWS shot at a jet 200 km off, past the radar's detection range")
	}
	if look(flight.Vec3{X: 20000, Y: 300}, flight.Vec3{Z: 250}, 1) {
		t.Error("a TWS shot at a jet beaming in the notch, the sea behind it")
	}
	if look(flight.Vec3{X: 5000, Y: 3000 + 5000*math.Tan(75*math.Pi/180)}, flight.Vec3{X: -250}, 1) {
		t.Error("a TWS shot at a jet 75 degrees above the horizon, past the antenna's tilt and the six bars about it")
	}
	if !look(flight.Vec3{X: 5000, Y: 3000 + 5000*math.Tan(65*math.Pi/180)}, flight.Vec3{X: -250}, 1) {
		t.Error("no TWS shot at a jet 65 degrees above the horizon, inside the antenna's tilt and the six bars about it")
	}
	if look(flight.Vec3{X: 20000, Y: 3000}, flight.Vec3{Z: 250}, 0) {
		t.Error("a TWS shot from a silent radar")
	}
	c.loud = true
	if !look(flight.Vec3{X: 20000, Y: 3000}, flight.Vec3{Z: 250}, 1) {
		t.Error("his jammer outside burnthrough denied the search: it starves a lock, not a search")
	}
	c.loud = false

	// The trigger: an edge naming his L&S fires; one naming nothing does not.
	i.merged = true
	fire := func(data map[string]any) *missile {
		park(c, flight.Vec3{X: 20000, Y: 3000}, flight.Vec3{Z: 250})
		i.Radar(own, 1, -1, 0)
		a.release = 100
		before := len(i.flying)
		i.Step(1, map[int][]game.Input{own: {{Data: map[string]any{"radar": false}}}})
		i.Step(2, map[int][]game.Input{own: {{Data: data}}})
		for _, m := range i.flying[before:] {
			if m.shooter == own && m.radar != nil {
				return m
			}
		}
		return nil
	}
	if fire(map[string]any{"radar": true}) != nil {
		t.Error("a radar trigger with no STT and no L&S named fired a supported round")
	}
	shot := fire(map[string]any{"radar": true, "track": float64(slot)})
	if shot == nil {
		t.Fatal("no round from a TWS shot at a jet his search paints, 20 km ahead")
	}
	if shot.target != slot || shot.radar.Phase != round.Midcourse || shot.radar.Estimate.Subtract(c.model.State.Position).Length() > 100 {
		t.Errorf("the TWS round went at slot %d in phase %d, %.0f m off him: want a datalinked round at %d handed the server's look", shot.target, shot.radar.Phase, shot.radar.Estimate.Subtract(c.model.State.Position).Length(), slot)
	}

	// Support: his trackfile, while he reports it and his search paints him.
	a.status.tracks = []int{slot}
	park(c, flight.Vec3{X: 20000, Y: 3000}, flight.Vec3{Z: 250})
	i.Radar(own, 1, -1, 0)
	if !i.followed(a, slot, 0) {
		t.Error("his trackfile on a jet his search paints does not support his round")
	}
	a.team, c.team = "blue", "blue"
	if i.followed(a, slot, 0) {
		t.Error("his trackfile supports a round onto a teammate, whom a VISUAL round can take")
	}
	a.team, c.team = "", ""
	a.status.tracks = nil
	if i.followed(a, slot, 0) {
		t.Error("a round supported from a trackfile his client no longer reports")
	}
	a.status.tracks = []int{slot}
	a.bot = true
	if i.followed(a, slot, 0) {
		t.Error("a bot's round supported from a human's TWS rule")
	}
	a.bot = false
	// The round in flight takes the support: his trackfile tells it where he
	// went, and without the trackfile it flies on its last estimate, as it
	// does once he has died and flies again: his new life's radar supports
	// nothing he fired in the last.
	moved := func(tracks []int, died bool) float64 {
		m := fire(map[string]any{"radar": true, "track": float64(slot)})
		if m == nil {
			t.Fatal("no TWS round to support")
		}
		if died {
			a.deaths++
		}
		a.status.tracks = tracks
		park(c, flight.Vec3{X: 20000, Y: 3000, Z: 3000}, flight.Vec3{Z: 250}) // he has gone 3 km south
		i.Radar(own, 1, -1, 0)
		i.fly_radar(m, 1.0/60, 3)
		return m.radar.Estimate.Z
	}
	if z := moved([]int{slot}, false); z < 2900 {
		t.Errorf("the supported round's estimate sits at z %.0f: his trackfile did not tell it he went 3 km south", z)
	}
	if z := moved(nil, false); z > 100 {
		t.Errorf("the unsupported round's estimate moved to z %.0f: nothing told it where he went", z)
	}
	a.emitter, a.lock = 2, slot
	if i.guidance(); !a.guiding {
		t.Fatal("his STT on the jet is not shown guiding the rounds he fired at it in this life")
	}
	a.emitter, a.lock = 1, -1
	if z := moved([]int{slot}, true); z > 100 {
		t.Errorf("a round of his previous life took his trackfile's support: its estimate moved to z %.0f", z)
	}
	a.emitter, a.lock = 2, slot
	if i.guidance(); a.guiding {
		t.Error("his STT is shown guiding rounds he fired in his previous life")
	}
	a.emitter, a.lock = 1, -1
	// Nor onto a teammate (#281): a VISUAL round takes whatever jet is in its
	// field, and a deliberate STT on him would datalink it there.
	mate := fire(map[string]any{"radar": true, "track": float64(slot)})
	if mate == nil {
		t.Fatal("no round to steer at a teammate")
	}
	a.team, c.team = "blue", "blue"
	a.emitter, a.lock = 2, slot
	park(c, flight.Vec3{X: 20000, Y: 3000, Z: 3000}, flight.Vec3{Z: 250})
	i.fly_radar(mate, 1.0/60, 3)
	if mate.radar.Estimate.Z > 100 {
		t.Errorf("an STT on a teammate datalinked a round onto him: its estimate moved to z %.0f", mate.radar.Estimate.Z)
	}
	if i.guidance(); a.guiding {
		t.Error("his STT on a teammate is shown guiding a round at him")
	}
	a.team, c.team = "", ""
	a.emitter, a.lock = 1, -1

	// A coasting trackfile: his client keeps the L&S radar_track past its
	// last paint, through a notch or beyond the detection edge, and he fires
	// on it, the round handed the server's last look carried on, as single
	// player and the bots fire on theirs.
	a.status.tracks = []int{slot}
	park(c, flight.Vec3{X: 20000, Y: 3000}, flight.Vec3{Z: 250})
	i.Radar(own, 1, -1, 0)
	a.release = 100
	i.Step(1, map[int][]game.Input{own: {{Data: map[string]any{"radar": false}}}}) // his search paints him, and the look is kept
	park(c, flight.Vec3{X: 20000, Y: 300}, flight.Vec3{Z: 250})                    // then he dives into the notch
	before := len(i.flying)
	i.Step(2, map[int][]game.Input{own: {{Data: map[string]any{"radar": true, "track": float64(slot)}}}})
	var coasted *missile
	for _, m := range i.flying[before:] {
		if m.shooter == own && m.radar != nil {
			coasted = m
		}
	}
	if coasted == nil {
		t.Fatal("no round from a TWS shot on a trackfile a tick past its last paint, the jet now in the notch")
	}
	if coasted.radar.Estimate.Y < 2000 {
		t.Errorf("the coasting round was handed a point %.0f m up: want the last look at 3,000 m carried on, not the jet in the notch", coasted.radar.Estimate.Y)
	}
	// The look is good radar_track past it and no longer, of him in this
	// life, and only while he stays inside the gimbal.
	kept, now := a.looks[slot], c.model.State.Time
	kept.time = now - float64(radar_track)/60
	a.looks[slot] = kept
	if _, ok := i.remembered(a, slot); !ok {
		t.Error("a TWS shot refused on a look radar_track old, which the trackfile still coasts on")
	}
	kept.time = now - float64(radar_track+2)/60
	a.looks[slot] = kept
	if _, ok := i.remembered(a, slot); ok {
		t.Error("a TWS shot on a look older than radar_track, which the trackfile has dropped")
	}
	kept.time = now
	a.looks[slot] = kept
	c.deaths++
	if _, ok := i.remembered(a, slot); ok {
		t.Error("a TWS shot on a look at the jet in his previous life")
	}
	c.deaths--
	park(c, flight.Vec3{X: -20000, Y: 3000}, flight.Vec3{X: 250})
	if _, ok := i.remembered(a, slot); ok {
		t.Error("a TWS shot on a coasting trackfile at a jet now behind the wing")
	}
	park(c, flight.Vec3{X: 20000, Y: 300}, flight.Vec3{Z: 250}) // in the notch again: the look alone can take the shot
	for _, emitter := range []int{0, 2} {
		a.emitter = emitter
		if _, ok := i.remembered(a, slot); ok {
			t.Errorf("a TWS shot on a coasting trackfile from a radar in mode %d, not searching", emitter)
		}
	}
	a.emitter = 1
	// A new life keeps nothing his last radar saw: the five seconds to his
	// respawn are inside radar_track.
	a.arm(0, 0)
	if _, ok := i.remembered(a, slot); ok {
		t.Error("a TWS shot on a look his last life's search took")
	}
	// His search keeps a look only of a jet his client reports as a track.
	park(c, flight.Vec3{X: 20000, Y: 3000}, flight.Vec3{Z: 250})
	a.status.tracks = nil
	i.sweep(a)
	if _, ok := a.looks[slot]; ok {
		t.Error("his search kept a look at a jet his client does not report as a track")
	}
	a.status.tracks = []int{slot}
	// A lock he stepped down from: its last fed look, newer than any his
	// search took, is what his trackfile coasts on.
	a.fix = echo{prey: c, deaths: c.deaths, position: flight.Vec3{X: 20000, Y: 3000}, velocity: flight.Vec3{Z: 250}, time: c.model.State.Time}
	park(c, flight.Vec3{X: 20000, Y: 300}, flight.Vec3{Z: 250})
	if held, ok := i.remembered(a, slot); !ok || held.Position.Y < 2000 {
		t.Errorf("a TWS shot after stepping down from his STT took %v (taken %v): want the lock's last fed look, 3,000 m up", held.Position, ok)
	}
	a.fix = echo{}

	// A round's support is its own shooter's: a newcomer given a departed
	// pilot's slot supports none of his rounds, though his deaths match.
	a.status.tracks = []int{slot}
	park(c, flight.Vec3{X: 20000, Y: 3000}, flight.Vec3{Z: 250})
	m := fire(map[string]any{"radar": true, "track": float64(slot)})
	if m == nil {
		t.Fatal("no TWS round to support")
	}
	m.launcher = &craft{}
	park(c, flight.Vec3{X: 20000, Y: 3000, Z: 3000}, flight.Vec3{Z: 250})
	i.Radar(own, 1, -1, 0)
	i.fly_radar(m, 1.0/60, 3)
	if m.radar.Estimate.Z > 100 {
		t.Errorf("a round fired from the slot's earlier craft took its present one's support: its estimate moved to z %.0f", m.radar.Estimate.Z)
	}
}

// TestFox3Hunts (#307): a VISUAL AIM-120 fired with nothing in the shooter's
// circle hunts the circle about its own flight path. A jet that comes into it
// is taken, any side, as at the rail, and the round is his from then; a jet
// sitting outside it is not, however long, nor one it cannot see in it, nor
// the jet that fired it. Of the jets it sees it takes the one nearest its
// boresight. A VISUAL round after a jet in the circle, or a datalinked one,
// does not hunt.
func TestFox3Hunts(t *testing.T) {
	build := func(count int) (*instance, *craft) {
		i := &instance{aircraft: map[int]*craft{}, environment: flight.Environment{Frame: scene, Chart: scene, Seed: 1}, missiles: true, started: true}
		for slot := 0; slot < count; slot++ {
			m := flight.New(aircraft.Get("fa18c"), i.environment, flight.World{Sea: 0})
			m.State = flight.Level(m, flight.Vec3{Y: 8000}, flight.Vec3{X: 1}, 260, 2500)
			i.aircraft[slot] = &craft{model: m, alive: true, lock: -1}
		}
		return i, i.aircraft[0]
	}
	// hold puts the jet the given degrees right of and below the round's
	// flight path at the given range, flying at it, or beaming it.
	hold := func(m *missile, c *craft, right, below, reach float64, beaming bool) {
		air := m.radar.Velocity.Subtract(m.radar.Wind()).Normalize()
		side := flight.Vec3{X: -air.Z, Z: air.X}.Normalize()
		r, e := right*math.Pi/180, below*math.Pi/180
		line := air.Scale(math.Cos(e) * math.Cos(r)).Add(side.Scale(math.Cos(e) * math.Sin(r))).Add(flight.Vec3{Y: -math.Sin(e)})
		c.model.State.Position = m.radar.Position.Add(line.Scale(reach))
		c.model.State.Velocity = line.Scale(-200)
		if beaming {
			c.model.State.Velocity = flight.Vec3{X: -line.Z, Z: line.X}.Normalize().Scale(250)
		}
	}
	fly := func(i *instance, m *missile, seconds float64, place func()) {
		for end := m.radar.Time + seconds; m.radar.Time < end; {
			place()
			i.fly_radar(m, 1.0/60, 3)
		}
	}
	launch := func(i *instance, shooter *craft) *missile {
		i.release3(0, shooter, -1, nil)
		m := i.flying[len(i.flying)-1]
		if !m.radar.Boresight {
			t.Fatal("a VISUAL round after nothing does not hunt its boresight")
		}
		return m
	}

	i, shooter := build(2)
	jet := i.aircraft[1]
	m := launch(i, shooter)
	fly(i, m, 5, func() { hold(m, jet, 20, 0, 12000, false) })
	if m.target != -1 || !m.radar.Searching() {
		t.Errorf("a hunting round took a jet 20° off its nose: target %d, searching %v", m.target, m.radar.Searching())
	}
	fly(i, m, 1.0/60, func() { hold(m, jet, 5, 0, 12000, false) })
	if m.target != 1 || m.radar.Searching() {
		t.Errorf("a hunting round did not take a jet come into its circle: target %d, searching %v", m.target, m.radar.Searching())
	}

	i, shooter = build(2)
	i.mode, shooter.team, i.aircraft[1].team = "teams", "blue", "blue"
	m = launch(i, shooter)
	fly(i, m, 1.0/60, func() { hold(m, i.aircraft[1], 5, 0, 12000, false) })
	if m.target != 1 {
		t.Errorf("a hunting round passed a teammate in its circle: target %d; its seeker is team-blind, as the circle warns", m.target)
	}

	i, shooter = build(2)
	m = launch(i, shooter)
	i.aircraft[1].alive = false
	fly(i, m, 1, func() { hold(m, i.aircraft[1], 0, 0, 12000, false); hold(m, shooter, 2, 0, 12000, false) })
	if m.target != -1 || !m.radar.Searching() {
		t.Errorf("a hunting round took a wreck or its own launcher in its circle: target %d, searching %v", m.target, m.radar.Searching())
	}

	i, shooter = build(3)
	m = launch(i, shooter)
	fly(i, m, 1.0/60, func() { hold(m, i.aircraft[1], 6, 0, 12000, false); hold(m, i.aircraft[2], 2, 0, 12000, false) })
	if m.target != 2 {
		t.Errorf("of two jets in its circle a hunting round took %d, want 2, the nearer its boresight", m.target)
	}
	i, shooter = build(3)
	m = launch(i, shooter)
	fly(i, m, 1.0/60, func() { hold(m, i.aircraft[1], 6, 0, 12000, false); hold(m, i.aircraft[2], 0, 5, 12000, true) })
	if m.target != 1 {
		t.Errorf("a hunting round took %d, want 1: the jet nearer its boresight beams it against the sea, where its seeker cannot see him", m.target)
	}

	i, shooter = build(2)
	i.release3(0, shooter, 1, nil)
	i.release3(0, shooter, -1, &round.Target{Position: flight.Vec3{X: 30000, Y: 8000}})
	for _, m := range i.flying {
		if m.radar.Boresight {
			t.Errorf("a round launched after slot %d hunts its boresight: a VISUAL round after a jet in the circle, or a datalinked one, searches its whole cone", m.target)
		}
	}
}

// TestUnlockIsTold: a human whose lock the server breaks is told so, with an
// "unlock" event naming his slot, the target he held and the sequence of the
// report that locked it, or his radar would go on showing the lock; a target
// already switched off would otherwise cost him the next one's, and a report
// he has made since tells him this one is stale. A lock that holds raises
// nothing, and nor does a bot's: its lock is the server's own.
func TestUnlockIsTold(t *testing.T) {
	i, a, c, slot := radar_pair(t)
	a.bot = false
	own := -1
	for s, k := range i.aircraft {
		if k == a {
			own = s
		}
	}
	reports := uint64(0)
	told := func(position flight.Vec3, tick uint64) []map[string]any {
		park(c, position, flight.Vec3{Z: 250})
		i.Radar(own, 1, -1, reports+1)
		i.Radar(own, 2, slot, reports+2)
		reports += 2
		i.events = nil
		i.locks(tick)
		return events(i, "unlock", -1)
	}
	if unlocks := told(flight.Vec3{X: -20000, Y: 3000}, 1); len(unlocks) != 1 || unlocks[0]["slot"] != own || unlocks[0]["target"] != slot || unlocks[0]["sequence"] != uint64(2) || own == slot || len(unlocks[0]) != 4 {
		t.Errorf("a lock on a jet behind the radar was broken with %v: want one unlock naming slot %d, target %d and report 2", unlocks, own, slot)
	}
	c.alive = false
	if unlocks := told(flight.Vec3{X: 20000, Y: 3000}, 101); len(unlocks) != 1 || unlocks[0]["target"] != slot || unlocks[0]["sequence"] != uint64(4) {
		t.Errorf("a lock on a dead jet was broken with %v: want one unlock naming target %d and report 4", unlocks, slot)
	}
	c.alive = true
	if unlocks := told(flight.Vec3{X: 20000, Y: 3000}, 201); len(unlocks) != 0 || a.emitter != 2 {
		t.Errorf("a lock held 20 km ahead raised %v, emitter %d", unlocks, a.emitter)
	}
	a.bot = true
	a.emitter, a.lock = 2, slot
	park(c, flight.Vec3{X: -20000, Y: 3000}, flight.Vec3{Z: 250})
	i.events = nil
	i.locks(301)
	if unlocks := events(i, "unlock", -1); len(unlocks) != 0 {
		t.Errorf("a bot was told its lock broke: %v", unlocks)
	}
}

// TestUnlockCooldown: a client locking a jet behind its radar every tick is
// told of one broken lock a second, not sixty; the first goes at once, one
// broken inside the cooldown is held and goes when it ends, naming the latest,
// and a lock the server holds in the meantime takes back the one due for it.
func TestUnlockCooldown(t *testing.T) {
	i, a, c, slot := radar_pair(t)
	a.bot = false
	own := -1
	for s, k := range i.aircraft {
		if k == a {
			own = s
		}
	}
	third := *c
	i.aircraft[50] = &third
	behind, ahead := flight.Vec3{X: -20000, Y: 3000}, flight.Vec3{X: 20000, Y: 3000}
	lock := func(target int, position flight.Vec3, tick uint64) []map[string]any {
		park(c, position, flight.Vec3{Z: 250})
		park(&third, position, flight.Vec3{Z: 250})
		i.Radar(own, 2, target, 0)
		i.events = nil
		i.locks(tick)
		return events(i, "unlock", -1)
	}
	if unlocks := lock(slot, behind, 1); len(unlocks) != 1 || unlocks[0]["target"] != slot {
		t.Fatalf("a first broken lock was told %v; want it at once", unlocks)
	}
	flood := 0
	for tick := uint64(2); tick <= 60; tick++ {
		flood += len(lock(slot, behind, tick))
	}
	if flood != 0 {
		t.Errorf("59 locks broken in the second told %d unlocks; want none until it is over", flood)
	}
	if unlocks := lock(50, behind, 60); len(unlocks) != 0 {
		t.Errorf("a lock on another jet broken in the second told %v; want it held", unlocks)
	}
	if unlocks := lock(slot, behind, 61); len(unlocks) != 1 || unlocks[0]["target"] != slot {
		t.Errorf("at the end of the cooldown %v; want one unlock, naming the latest target, slot %d", unlocks, slot)
	}
	// Tick 61 started another cooldown. One broken in it, with nothing more said
	// of it, is still told when the cooldown ends, once.
	if unlocks := lock(slot, behind, 70); len(unlocks) != 0 {
		t.Fatalf("a lock broken inside the cooldown told %v", unlocks)
	}
	i.events = nil
	i.locks(120)
	if unlocks := events(i, "unlock", -1); len(unlocks) != 0 {
		t.Errorf("at the last tick of the cooldown %v; want the unlock still held", unlocks)
	}
	i.locks(121)
	if unlocks := events(i, "unlock", -1); len(unlocks) != 1 || unlocks[0]["target"] != slot {
		t.Errorf("a lock broken inside the cooldown was not told when it ended: %v; want one naming slot %d", unlocks, slot)
	}
	i.locks(122)
	if unlocks := events(i, "unlock", -1); len(unlocks) != 1 {
		t.Errorf("it was told again: %v", unlocks)
	}
	// One the server goes on to hold has nothing to tell.
	if unlocks := lock(slot, behind, 130); len(unlocks) != 0 {
		t.Fatalf("a lock broken inside the cooldown told %v", unlocks)
	}
	if unlocks := lock(slot, ahead, 131); len(unlocks) != 0 || a.emitter != 2 {
		t.Fatalf("a lock the server holds told %v, emitter %d", unlocks, a.emitter)
	}
	i.events = nil
	i.locks(190)
	if unlocks := events(i, "unlock", -1); len(unlocks) != 0 {
		t.Errorf("an unlock due for a lock the server has gone on to hold was told: %v", unlocks)
	}
}
