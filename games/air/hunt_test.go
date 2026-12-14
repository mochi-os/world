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
	// also happens to check, that no tier but the intermediate arms a jammer, is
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
				if defender.latest.Jammer && level != "intermediate" {
					t.Fatalf("%s armed the jammer: only the intermediate carries it", level)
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
// dogfight arbiter cleanly - the crank must never fire inside the seam, and the
// majority of seeds must merge or resolve. Never-closing is a real 1-in-6
// outcome of symmetric competent BVR, so one seed cannot gate it. Seed 24 is
// the one that cranked five kilometres inside the seam on a stale picture.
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
				if before < radar_seam && a.brain.cranked == tick {
					t.Fatalf("seed %d: the crank overlay fired %.0f m inside the merge seam at tick %d", seed, before, tick)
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

// TestBotJams (#246, #256): only the intermediate sets its jammer to XMIT, in
// a match with radar rounds, so a hostile STT makes it radiate; it forgets the
// set is armed and radiates through every launch at it. The novice, the
// expert and the superhuman leave the set in standby whatever paints them or
// flies at them. Driven through single player's bandit, the real path from the
// mirror's lock and the menace words to the knob and the emission.
func TestBotJams(t *testing.T) {
	type outcome struct {
		armed, loud bool // on the first tick
		rec         int  // the tick the knob went to REC, -1 never
		radiated    bool // on any tick
	}
	fly := func(level, weapons string, locked bool, rounds func(tick int) []float64) outcome {
		b := NewBandit(level, 1, "", false, true, weapons, 0, false)
		b.Spawn(flight.Vec3{X: 20000, Y: 8000}, flight.Vec3{X: -240})
		b.craft.amraams = 0 // the knob alone: no shot of its own to change the picture
		player := flight.New(b.craft.model.Airframe, b.arena.environment, flight.World{Sea: sea})
		player.State = flight.Level(player, flight.Vec3{Y: 8000}, flight.Vec3{X: 1}, 260, fuel)
		words := make([]float64, flight.Size)
		player.State.Encode(words)
		got := outcome{rec: -1}
		for tick := 0; tick < 120; tick++ {
			b.Mirror(words, false, true, locked)
			b.Menace(rounds(tick))
			b.Step()
			if tick == 0 {
				got.armed, got.loud = b.craft.latest.Jammer, b.Loud()
			}
			if !b.craft.latest.Jammer && got.rec < 0 {
				got.rec = tick
			}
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
	for _, level := range []string{"novice", "expert", "superhuman"} {
		for name, rounds := range threats {
			if got := fly(level, "open", true, rounds); got.armed || got.radiated {
				t.Errorf("the %s under a hostile STT, %s: armed %v, radiated %v; it never jams", level, name, got.armed, got.radiated)
			}
		}
	}
	if got := fly("intermediate", "open", true, none); !got.armed || !got.loud || got.rec >= 0 {
		t.Errorf("the intermediate under a hostile STT, nothing in the air: armed %v, radiating %v, REC at tick %d; want XMIT, radiating, never REC", got.armed, got.loud, got.rec)
	}
	if got := fly("intermediate", "open", false, none); !got.armed || got.loud {
		t.Errorf("the intermediate with nothing painting it: armed %v, radiating %v; want XMIT and silent", got.armed, got.loud)
	}
	if got := fly("intermediate", "fox2", true, none); got.armed {
		t.Error("the intermediate armed its jammer in a heater match: no radar round to deny a lock to")
	}
	for name, rounds := range map[string]func(int) []float64{"a seeker on it": at(round.Pitbull), "a guided round": at(round.Midcourse)} {
		if got := fly("intermediate", "open", name == "a guided round", rounds); got.rec >= 0 || !got.radiated {
			t.Errorf("the intermediate under %s: REC at tick %d, radiated %v; it forgets the set is armed and radiates through the launch", name, got.rec, got.radiated)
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

// TestRadarCounterfire: the counter-shot a withholding tier takes under an
// inbound round needs a lock the same radar can hold - none on a target in the
// notch, which a beam puts it in, and one on a target running straight away.
func TestRadarCounterfire(t *testing.T) {
	shot := func(velocity flight.Vec3, x float64, height float64) bool {
		i, c, a, self := radar_pair(t) // the machine withholds: it is the one that counterfires, at the novice
		slot := -1
		for _, s := range i.slots() {
			if i.aircraft[s] == c {
				slot = s
			}
		}
		i.merged = true
		a.model.State.Position, a.model.State.Velocity, a.model.State.Attitude = flight.Vec3{Y: 3000}, flight.Vec3{X: 250}, flight.Quat{W: 1}
		park(c, flight.Vec3{X: x, Y: height}, velocity)
		a.brain.target, a.brain.alerted = slot, 1
		inbound := round.New(flight.Vec3{X: -4000, Y: 3000}, flight.Vec3{X: 900}, nil, flight.Environment{Frame: scene, Chart: scene}, 0) // an active round closing from behind
		i.flying = append(i.flying, &missile{radar: inbound, shooter: slot, target: self, position: inbound.Position, velocity: inbound.Velocity, life: 60})
		before := a.amraams
		i.counterfire(self, a, 100)
		return a.brain.countered == 100 && (a.amraams < before || i.cheat.ammunition)
	}
	if shot(flight.Vec3{Z: 250}, 10000, 300) {
		t.Error("counterfired on a beaming target against the sea: it sits in the notch")
	}
	if !shot(flight.Vec3{X: 250}, 6000, 3000) {
		t.Error("no counter-shot at a target running straight away at 6 km: out of the notch, inside the zone")
	}
	// A jammer outside burnthrough denies the lock the counter-shot would ride
	// on: it goes from the search track (#266), and lights no STT.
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
	park(c, flight.Vec3{X: 12000, Y: 3000}, flight.Vec3{X: 250})
	c.latest.Jammer, c.loud = true, true
	a.brain.target, a.brain.alerted = slot, 1
	a.brain.known[slot] = &track{when: 100, position: c.model.State.Position, velocity: c.model.State.Velocity, painted: 101}
	inbound := round.New(flight.Vec3{X: -4000, Y: 3000}, flight.Vec3{X: 900}, nil, flight.Environment{Frame: scene, Chart: scene}, 0)
	i.flying = append(i.flying, &missile{radar: inbound, shooter: slot, target: self, position: inbound.Position, velocity: inbound.Velocity, life: 60})
	before := a.amraams
	i.counterfire(self, a, 100)
	if a.brain.countered != 100 || a.amraams >= before {
		t.Error("no counter-shot at a jammer 12 km off running away: its search track was there to shoot from")
	}
	if a.emitter == 2 {
		t.Error("the counter-shot on the jammer lit an STT, which his jamming denies")
	}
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

	// The machine, on an engagement its seeded lapse reverts to the drag.
	number := uint64(1)
	for chance(i.environment.Seed, other, number, 1) >= poising(machine.brain.skill.library).lapse {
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
		i.flying = append(i.flying, &missile{radar: own, shooter: self, target: slot, position: own.Position, velocity: own.Velocity, life: 60})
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
	if !held(flight.Vec3{X: 20000, Y: 300}, flight.Vec3{Z: 250}, radar_memory) {
		t.Error("a lock in the notch dropped inside the radar's memory")
	}
	if held(flight.Vec3{X: 20000, Y: 300}, flight.Vec3{Z: 250}, radar_memory+2) {
		t.Error("a lock in the notch outlasted the radar's memory")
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
	if !i.followed(a, slot) {
		t.Error("his trackfile on a jet his search paints does not support his round")
	}
	a.team, c.team = "blue", "blue"
	if i.followed(a, slot) {
		t.Error("his trackfile supports a round onto a teammate, whom a VISUAL round can take")
	}
	a.team, c.team = "", ""
	a.status.tracks = nil
	if i.followed(a, slot) {
		t.Error("a round supported from a trackfile his client no longer reports")
	}
	a.status.tracks = []int{slot}
	a.bot = true
	if i.followed(a, slot) {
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
