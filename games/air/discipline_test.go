package air

import (
	"fmt"
	"testing"

	"world/game"
	"world/games/air/flight"
)

// spam builds an input batch of count samples, each with the given flags set.
func spam(count int, missile bool, flare bool, alternate bool) []game.Input {
	list := make([]game.Input, count)
	for k := range list {
		on := true
		if alternate {
			on = k%2 == 0
		}
		list[k] = game.Input{Data: map[string]any{
			"missile": missile && on,
			"flare":   flare && on,
		}}
	}
	return list
}

// hostile session: one human slot against a drone, missiles enabled.
func hostileSession(t *testing.T) (*instance, int) {
	t.Helper()
	g := New()
	made, err := g.Create(game.Session{Identifier: "abuse", Game: "air", Mode: "furball", Capacity: 16, Seed: 7,
		Parameters: map[string]any{"missiles": true, "weapons": "fox2", "bots": map[string]any{"drone": 1.0}}})
	if err != nil {
		t.Fatal(err)
	}
	i := made.(*instance)
	slot := 1
	i.Join(game.Player{Name: "abuser", Slot: slot})
	// Park the drone dead ahead so the seeker always has an acquisition.
	s := &i.aircraft[slot].model.State
	ahead := s.Attitude.Rotate(flight.Vec3{X: 1})
	drone := &i.aircraft[99].model.State
	drone.Position = s.Position.Add(ahead.Scale(1500))
	drone.Velocity = s.Velocity
	return i, slot
}

// TestMissileDiscipline: a client streaming missile:true (the level attack)
// or alternating it per sample (the edge attack) gets the magazine and the
// launch spacing, not a missile per input sample.
func TestMissileDiscipline(t *testing.T) {
	for _, alternate := range []bool{false, true} {
		i, slot := hostileSession(t)
		launched := 0
		for tick := uint64(0); tick < 60*30; tick++ {
			i.Step(tick, map[int][]game.Input{slot: spam(64, true, false, alternate)})
			for _, e := range i.events {
				if e["kind"] == "missile" && e["slot"] == slot {
					launched++
				}
			}
			i.events = i.events[:0]
		}
		if launched > 4 { // one life's magazine (4 since the LAU-127 loadout, 2026-07-30) — the property is that spam gets the magazine and nothing more
			t.Fatalf("alternate=%v: %d missiles from one life's magazine of 4", alternate, launched)
		}
		if len(i.flying) > 256 {
			t.Fatalf("flying set unbounded: %d", len(i.flying))
		}
	}
}

// TestFlareDiscipline: the flare event is edge-triggered with a server-side
// cooldown — a spamming client cannot storm the reliable broadcast.
func TestFlareDiscipline(t *testing.T) {
	for _, alternate := range []bool{false, true} {
		i, slot := hostileSession(t)
		dropped := 0
		const seconds = 10
		for tick := uint64(0); tick < 60*seconds; tick++ {
			i.Step(tick, map[int][]game.Input{slot: spam(64, false, true, alternate)})
			for _, e := range i.events {
				if e["kind"] == "flare" && e["slot"] == slot {
					dropped++
				}
			}
			i.events = i.events[:0]
		}
		if dropped > seconds*2+1 {
			t.Fatalf("alternate=%v: %d flare events in %d s against the 0.5 s cooldown", alternate, dropped, seconds)
		}
	}
}

// TestChaffSingles: the dispense switch forward (NATOPS 2.1.1.7.3) drops chaff
// alone - one bundle an edge from its own magazine, no flare - and holds the
// reliable broadcast to the bloom's 0.5 s cooldown under a spamming client.
func TestChaffSingles(t *testing.T) {
	batch := func(count int, on func(int) bool) []game.Input {
		list := make([]game.Input, count)
		for k := range list {
			list[k] = game.Input{Data: map[string]any{"chaff": on(k)}}
		}
		return list
	}
	i, slot := hostileSession(t)
	a := i.aircraft[slot]
	a.flares, a.chaff = load("open", false) // both magazines aboard: the heaters-only session loads no chaff
	flares, chaff := a.flares, a.chaff
	i.Step(0, map[int][]game.Input{slot: batch(1, func(int) bool { return true })})
	kinds := []any{}
	for _, e := range i.events {
		if e["slot"] == slot && (e["kind"] == "chaff" || e["kind"] == "flare") {
			kinds = append(kinds, e["kind"])
		}
	}
	if len(kinds) != 1 || kinds[0] != "chaff" || a.chaff != chaff-1 || a.flares != flares {
		t.Fatalf("one chaff edge: events %v, chaff %d of %d, flares %d of %d; want one bloom, one bundle spent and no flare", kinds, a.chaff, chaff, a.flares, flares)
	}
	for _, alternate := range []bool{false, true} {
		i, slot := hostileSession(t)
		i.aircraft[slot].flares, i.aircraft[slot].chaff = load("open", false)
		dropped := 0
		const seconds = 4 // short enough that the cooldown, not the magazine of 24, is what holds the count
		for tick := uint64(0); tick < 60*seconds; tick++ {
			i.Step(tick, map[int][]game.Input{slot: batch(64, func(k int) bool { return !alternate || k%2 == 0 })})
			for _, e := range i.events {
				if e["kind"] == "chaff" && e["slot"] == slot {
					dropped++
				}
				if e["kind"] == "flare" && e["slot"] == slot {
					t.Fatalf("alternate=%v: the chaff edge dropped a flare", alternate)
				}
			}
			i.events = i.events[:0]
		}
		if dropped == 0 || dropped > seconds*2+1 {
			t.Fatalf("alternate=%v: %d chaff events in %d s against the 0.5 s cooldown", alternate, dropped, seconds)
		}
		if !alternate && dropped != 1 {
			t.Fatalf("the switch held forward dropped %d bundles, want the one its edge asks for", dropped)
		}
	}
}

// TestPairDiscipline holds the BOT's shoot-shoot-look rule: a pair may go
// inside a second, and the third round then waits three seconds for the look.
func TestPairDiscipline(t *testing.T) {
	heavy(t)
	worst, fights := 0, 0
	var quick int // third-or-later rounds that followed inside the look
	for _, level := range []string{"intermediate", "expert", "superhuman"} {
		for seed := uint64(1); seed <= 6; seed++ {
			made, err := (&Air{}).Create(game.Session{Identifier: fmt.Sprintf("pair%s%d", level, seed),
				Game: "air", Mode: "furball", Capacity: 8, Seed: seed,
				Parameters: map[string]any{"missiles": true, "weapons": "fox2",
					"bots": map[string]any{level: 1.0, "intermediate": 1.0}}})
			if err != nil {
				t.Fatal(err)
			}
			i := made.(*instance)
			fights++
			shots := map[int][]uint64{} // launch ticks per shooter
			for tick := uint64(0); tick < 60*180; tick++ {
				// A round burning on its rail is fired off before it cooks the jet
				// off (douse), and a burning round cannot wait the look: those
				// launches are left out, and every deliberate shot is still
				// held to the pair (ruled 2026-11-25). The expert's seed 6
				// paired at 22.8 and 23.8 s, then fired 9m8a off at 24.8 s when
				// it caught fire on the rail.
				burning := map[int]bool{}
				for _, slot := range i.slots() {
					if a := i.aircraft[slot]; a != nil && a.brain != nil && a.model != nil && a.alight() != "" {
						burning[slot] = true
					}
				}
				i.events = i.events[:0]
				i.Step(tick, nil)
				for _, e := range i.events {
					if e["kind"] != "missile" {
						continue
					}
					slot, _ := e["slot"].(int)
					if burning[slot] {
						continue
					}
					shots[slot] = append(shots[slot], tick)
				}
			}
			for _, ticks := range shots {
				for n := range ticks {
					// How many rounds fell inside the second before this one?
					window := 1
					for k := n - 1; k >= 0 && ticks[n]-ticks[k] < 60; k-- {
						window++
					}
					if window > worst {
						worst = window
					}
					// A third round must wait the look out, not ride the pair.
					if n >= 2 && ticks[n]-ticks[n-2] < 180 {
						quick++
					}
				}
			}
			i.Close()
		}
	}
	fmt.Printf("pair discipline: %d fights | most rounds inside one second %d | third-or-later rounds inside the look %d\n",
		fights, worst, quick)
	if worst > 2 {
		t.Errorf("%d rounds left the rails inside one second: the pair is not counted, and a stream this dense saturates any flare defence", worst)
	}
	if quick > 0 {
		t.Errorf("%d rounds followed their pair without waiting the three-second look", quick)
	}
}
