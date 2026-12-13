// Mochi world: aircraft meeting in the air
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package air

import (
	"math"
	"sort"
	"strings"
	"testing"

	"world/game"
	"world/games/air/battle"
	"world/games/air/flight"
	"world/games/air/round"
)

// posed puts a craft level at a heading (about the vertical) and a speed.
func posed(c *craft, position flight.Vec3, heading float64, speed float64) {
	s := &c.model.State
	s.Attitude = flight.Quat{W: math.Cos(heading / 2), Y: math.Sin(heading / 2)}
	s.Position = position
	s.Velocity = s.Attitude.Rotate(flight.Vec3{X: speed})
}

// span is how far the wing elements reach from the centreline.
func span(c *craft) float64 {
	reach := 0.0
	for _, p := range c.body.Parts {
		if p.Kind == battle.Structure && c.body.Airframe.Surfaces[p.Surface].Kind == flight.Wing {
			reach = math.Max(reach, math.Max(math.Abs(p.A.Z), math.Abs(p.B.Z)))
		}
	}
	return reach
}

// length is how far the body reaches ahead of the origin and behind it.
func length(c *craft) (ahead, behind float64) {
	for _, p := range c.body.Parts {
		if p.Kind == battle.Structure || p.Kind == battle.Ordnance || p.Kind == battle.Gear {
			continue
		}
		ahead = math.Max(ahead, math.Max(p.A.X, p.B.X)+p.Radius)
		behind = math.Max(behind, -math.Min(p.A.X, p.B.X)+p.Radius)
	}
	return
}

// wrecks counts the wings a craft has shed: surfaces whose outboard elements
// are all gone.
func wrecks(c *craft) int {
	torn, base := 0, 0
	for _, s := range c.body.Airframe.Surfaces {
		if s.Kind == flight.Wing && c.body.Damage.Element != nil {
			gone := true
			for ei := len(s.Elements) / 2; ei < len(s.Elements); ei++ {
				if c.body.Damage.Element[base+ei] < 1 {
					gone = false
				}
			}
			if gone {
				torn++
			}
		}
		base += len(s.Elements)
	}
	return torn
}

// events counts the wire events of a kind for a slot (-1: any slot).
func events(i *instance, kind string, slot int) (found []map[string]any) {
	for _, e := range i.events {
		if e["kind"] == kind && (slot < 0 || e["slot"] == slot) {
			found = append(found, e)
		}
	}
	return
}

// pair is a two-player match with both jets level at 3,000 m, the events
// cleared so a test reads only what its own tick raised.
func pair(t *testing.T, mode string) (*instance, *craft, *craft) {
	t.Helper()
	i := build(t, mode, nil, 2)
	a, b := i.aircraft[0], i.aircraft[1]
	if a == nil || b == nil || a.model == nil || b.model == nil {
		t.Fatalf("two jets expected in the air")
	}
	i.events = nil
	return i, a, b
}

// TestMidairHeadOn: two fuselages through each other is a break-up for both,
// credited to nobody - each jet's death counts, no kill does - and the kill
// events name the cause and the other jet.
func TestMidairHeadOn(t *testing.T) {
	i, a, b := pair(t, "furball")
	posed(a, flight.Vec3{Y: 3000}, 0, 200)
	posed(b, flight.Vec3{X: 10, Y: 3000}, math.Pi, 200)
	i.Step(1, nil)
	if a.alive || b.alive {
		t.Fatalf("head-on: alive %v %v", a.alive, b.alive)
	}
	if a.deaths != 1 || b.deaths != 1 || a.kills != 0 || b.kills != 0 {
		t.Errorf("a midair is nobody's kill: kills %d %d, deaths %d %d", a.kills, b.kills, a.deaths, b.deaths)
	}
	killed := events(i, "kill", -1)
	if len(killed) != 2 {
		t.Fatalf("kill events: %d, want 2", len(killed))
	}
	for _, e := range killed {
		other := 1 - e["slot"].(int)
		if e["cause"] != "midair" || e["by"] != -1 || e["other"] != other {
			t.Errorf("kill event %v: want cause midair, by -1, other %d", e, other)
		}
	}
}

// TestMidairClip: wingtips overlapping by half a metre tear the outboard wing
// off each jet, and both fly on. The next tick, the stumps overlapping still,
// nothing new tears: a stump is a stump.
func TestMidairClip(t *testing.T) {
	i, a, b := pair(t, "furball")
	posed(a, flight.Vec3{Y: 3000}, 0, 200)
	posed(b, flight.Vec3{Y: 3000, Z: 2*span(a) - 0.5}, 0, 200)
	i.Step(1, nil)
	if !a.alive || !b.alive {
		t.Fatalf("a clip is flown home from: alive %v %v", a.alive, b.alive)
	}
	for slot, c := range []*craft{a, b} {
		if wrecks(c) != 1 || c.body.Damage.Loss < 300 {
			t.Errorf("jet %d: %d wings shed, %.0f kg lost; want one wing", slot, wrecks(c), c.body.Damage.Loss)
		}
		if len(events(i, "shed", slot)) != 1 {
			t.Errorf("jet %d: %d shed events, want 1", slot, len(events(i, "shed", slot)))
		}
	}
	if len(events(i, "kill", -1)) != 0 {
		t.Errorf("a clip kills nobody: %v", events(i, "kill", -1))
	}
	i.events = nil
	i.Step(2, nil)
	if !a.alive || !b.alive || len(events(i, "shed", -1)) != 0 || a.body.Damage.Loss != 300 || b.body.Damage.Loss != 300 {
		t.Errorf("the stumps met again: alive %v %v, shed %d, lost %.0f %.0f", a.alive, b.alive, len(events(i, "shed", -1)), a.body.Damage.Loss, b.body.Damage.Loss)
	}
}

// TestMidairInboard: a wingtip driven into the other jet's wing root - the
// spar and the wing tank - is a break-up for the wing's owner, while the tip
// that did it is a clip: its owner sheds it and flies on. Two straight wings
// abreast overlap each other's roots alike, so the asymmetric case is a
// knife-edge jet dropping its low wingtip through the wing of the one beneath
// it, its own body a wingspan above.
func TestMidairInboard(t *testing.T) {
	i, a, b := pair(t, "furball")
	posed(b, flight.Vec3{Y: 3000}, 0, 200)
	posed(a, flight.Vec3{Y: 3000 + span(a) - 0.2, Z: -0.375 * span(a)}, 0, 200)
	a.model.State.Attitude = flight.Quat{W: math.Cos(math.Pi / 4), X: math.Sin(math.Pi / 4)} // right wing down
	i.Step(1, nil)
	if b.alive {
		t.Errorf("a tip through the wing root: the wing's owner flies on")
	}
	if !a.alive || wrecks(a) != 1 {
		t.Errorf("the tip's owner: alive %v, wings shed %d; want flying on one wing", a.alive, wrecks(a))
	}
}

// TestMidairTrail: a jet run into from behind loses its tail or worse; the
// jet that ran into it loses its nose.
func TestMidairTrail(t *testing.T) {
	i, a, b := pair(t, "furball")
	ahead, behind := length(a)
	posed(a, flight.Vec3{Y: 3000}, 0, 200)
	posed(b, flight.Vec3{X: -(ahead + behind - 2), Y: 3000}, 0, 200)
	i.Step(1, nil)
	if b.alive {
		t.Errorf("the nose that hit is a break-up: alive")
	}
	if a.alive && a.body.Damage.Loss == 0 {
		t.Errorf("the tail that was hit is whole")
	}
}

// TestMidairNearMiss: eight metres between the wingtips is a miss - no
// damage and no collision events. The status relay announces both jets on
// their first tick, which is no part of the collision, so it is not counted.
func TestMidairNearMiss(t *testing.T) {
	i, a, b := pair(t, "furball")
	posed(a, flight.Vec3{Y: 3000}, 0, 200)
	posed(b, flight.Vec3{Y: 3000, Z: 2*span(a) + 8}, math.Pi, 200)
	i.Step(1, nil)
	collision := []map[string]any{}
	for _, e := range i.events {
		if e["kind"] != "status" {
			collision = append(collision, e)
		}
	}
	if !a.alive || !b.alive || a.body.Damage.Loss != 0 || b.body.Damage.Loss != 0 || len(collision) != 0 {
		t.Errorf("near miss: alive %v %v, lost %.0f %.0f, events %v", a.alive, b.alive, a.body.Damage.Loss, b.body.Damage.Loss, collision)
	}
}

// TestMidairSwept: wingtips crossing head-on at 600 kt of closure have passed
// each other by the end of the tick - only the sweep back along the motion
// sees the clip.
func TestMidairSwept(t *testing.T) {
	i, a, b := pair(t, "furball")
	posed(a, flight.Vec3{Y: 3000}, 0, 300)
	posed(b, flight.Vec3{X: 5, Y: 3000, Z: 2*span(a) - 0.5}, math.Pi, 300)
	i.Step(1, nil)
	if a.model.State.Position.X <= b.model.State.Position.X+3 {
		t.Fatalf("the jets have not passed: x %.1f %.1f", a.model.State.Position.X, b.model.State.Position.X)
	}
	if !a.alive || !b.alive || wrecks(a) != 1 || wrecks(b) != 1 {
		t.Errorf("crossing clip: alive %v %v, wings shed %d %d; want both flying on one wing each", a.alive, b.alive, wrecks(a), wrecks(b))
	}
}

// TestMidairJoust: a joust that ends in a midair has no winner.
func TestMidairJoust(t *testing.T) {
	i, a, b := pair(t, "joust")
	posed(a, flight.Vec3{Y: 3000}, 0, 200)
	posed(b, flight.Vec3{X: 10, Y: 3000}, math.Pi, 200)
	i.Step(1, nil)
	done, results := i.Finished()
	if !done || results["winner"] != -1 || results["loser"] != -1 {
		t.Errorf("joust midair: done %v, results %v; want no winner", done, results)
	}
}

// hulk downs the jet in a slot where it flies and hands back its wreck, the
// kill's debris and events cleared so a test meets the wreck alone.
func hulk(t *testing.T, i *instance, slot int) *wreck {
	t.Helper()
	i.down(slot, i.aircraft[slot], "pilot")
	if len(i.wrecks) == 0 {
		t.Fatal("down() left no wreck")
	}
	i.debris, i.events = nil, nil
	return i.wrecks[len(i.wrecks)-1]
}

// linger lays a cloud of wreckage 5 km above the fight: it strikes nobody, but
// it holds a decided match open (undecided).
func linger(i *instance) {
	i.strew(&flight.State{Position: flight.Vec3{Y: 8000}}, 0)
}

// TestWreckHeadOn: a jet flown nose to nose into a pilotless wreck breaks up
// as it would on a living jet, credited to nobody, and its kill names the
// wreck by its number and no other jet. The wreck breaks up too: it leaves the
// list that tick, says so with its number and where it broke, and strews its
// debris as a kill does.
func TestWreckHeadOn(t *testing.T) {
	i, a, b := pair(t, "furball")
	posed(a, flight.Vec3{Y: 3000}, 0, 200)
	posed(b, flight.Vec3{X: 10, Y: 3000}, math.Pi, 200)
	w := hulk(t, i, 1)
	i.Step(1, nil)
	if a.alive {
		t.Fatal("a jet flew on through a wreck's fuselage")
	}
	if a.deaths != 1 || a.kills != 0 || b.kills != 0 {
		t.Errorf("a wreck is nobody's kill: kills %d %d, deaths %d", a.kills, b.kills, a.deaths)
	}
	killed := events(i, "kill", 0)
	if len(killed) != 1 || killed[0]["cause"] != "wreck" || killed[0]["by"] != -1 || killed[0]["other"] != -1 || killed[0]["wreck"] != int(w.number) {
		t.Errorf("kill events %v: want one, cause wreck, by -1, other -1, wreck %d", killed, w.number)
	}
	shattered := events(i, "shatter", -1)
	if len(shattered) != 1 || shattered[0]["wreck"] != int(w.number) {
		t.Fatalf("shatter events %v: want one naming wreck %d", shattered, w.number)
	}
	s := &w.model.State
	if at := shattered[0]["position"].([]float64); at[0] != s.Position.X || at[1] != s.Position.Y || at[2] != s.Position.Z {
		t.Errorf("the wreck broke up at %v, but it stood at %+v", at, s.Position)
	}
	if len(i.wrecks) != 0 {
		t.Errorf("a shattered wreck is still in the list: %d wrecks", len(i.wrecks))
	}
	strewn := false
	for _, d := range i.debris {
		if d.Origin == s.Position {
			strewn = d.wreck == w.number
		} else if d.wreck != 0 {
			t.Errorf("the jet's own cloud carries wreck %d: its pieces are nobody's", d.wreck)
		}
	}
	if len(i.debris) != 2 || !strewn {
		t.Errorf("%d clouds, the wreck's among them under its number %v: want the jet's and the wreck's", len(i.debris), strewn)
	}
}

// pelt holds a jet in a fresh cloud - a wreck's, or with 0 any other's - until
// a piece strikes it, and leaves it whole and clear of the cloud with whatever
// was aboard before: the strike's own rolls decide nothing but whose it was.
func pelt(t *testing.T, i *instance, a *craft, wreck uint8) {
	t.Helper()
	condition := a.condition
	i.strew(&a.model.State, wreck)
	pieces, start := i.debris[len(i.debris)-1], i.stepped
	for struck := len(events(i, "hit", 0)); len(events(i, "hit", 0)) == struck; {
		i.stepped++
		if i.stepped > start+60 {
			t.Fatal("held in the pieces for a second and never struck")
		}
		centre, _, moving, _ := pieces.Cloud(float64(i.stepped) / 60)
		a.model.State.Position, a.model.State.Velocity = centre, moving.Add(flight.Vec3{X: 200})
		i.scatter(1.0/60, i.stepped)
	}
	a.condition, a.model.State.Damage, i.debris = condition, flight.DamageState{}, nil
	a.shorn = false // nothing torn off: the claim is the strike's alone
	posed(a, flight.Vec3{X: -3000, Y: 3000}, 0, 200)
}

// overstress breaks a up under g as the judge does (battle.Advance): the spar
// of a wing it still has whole severed, then pulled hard, fast and low, until
// the wing goes and takes the airframe with it, or something else ends him
// first.
func overstress(t *testing.T, i *instance, a *craft) {
	t.Helper()
	posed(a, flight.Vec3{X: -3000, Y: 500}, 0, 240)
	if a.body.Damage.Element == nil {
		a.body.Damage.Element = make([]float64, flight.Elements)
	}
	base, severed := 0, false
	for _, s := range a.body.Airframe.Surfaces {
		if s.Kind == flight.Wing && !severed && a.body.Damage.Element[base+len(s.Elements)-1] < 1 {
			for e := 0; e < 3 && e < len(s.Elements); e++ {
				a.body.Damage.Element[base+e] = 1
			}
			severed = true
		}
		base += len(s.Elements)
	}
	if !severed {
		t.Fatal("no whole wing left to fail")
	}
	pull := map[string]any{"pitch": 1.0, "roll": 0.0, "throttle": 1.0}
	for n := 1; a.alive; n++ {
		if n > 120 {
			t.Fatal("pulled for two seconds and the wing held")
		}
		i.Step(i.stepped+1, map[int][]game.Input{0: {{Sequence: uint32(n), Data: pull}}})
	}
}

// TestWreckPiecesKeepTheWin: the cloud a ram breaks the loser's wreck into
// counts as that wreck. The joust's winner its pieces kill - his pilot, or the
// airframe by a fuel fire they lit - dies of the wreck, nobody's kill, its
// kill event naming the wreck beside how he died, and keeps the win. Any other
// death is the trade it always was: of a fire he already carried, of what hurt
// him since, of the airframe failing under g, of the sea, of any other cloud,
// when the pieces tore nothing off. The loser had wounded him before, so whose
// kill it is can be told.
func TestWreckPiecesKeepTheWin(t *testing.T) {
	burn := func(i *instance, a *craft) { // a fuel fire at its end
		a.condition.Burning, a.condition.Fuse = true, 0.01
		i.Step(i.stepped+1, nil)
	}
	for _, c := range []struct {
		name   string
		before func(a *craft)
		other  bool // the pieces are another cloud's
		after  func(i *instance, a *craft)
		kept   bool
	}{
		{"their fuel fire", nil, false, burn, true},
		{"the pilot they killed", nil, false, func(i *instance, a *craft) { a.condition.Killed = true; i.Step(i.stepped+1, nil) }, true},
		{"ejecting from their fuel fire", nil, false, func(i *instance, a *craft) { a.condition.Burning, a.condition.Fuse = true, 8; i.eject(0, a) }, true},
		{"into the sea with their fuel fire", nil, false, func(i *instance, a *craft) {
			a.condition.Burning, a.condition.Fuse = true, 8
			a.model.State.Position.Y = -10
			i.Step(i.stepped+1, nil)
		}, true},
		{"a fuel fire he carried", func(a *craft) { a.condition.Burning, a.condition.Fuse = true, 8 }, false, burn, false},
		{"an engine fire he carried", func(a *craft) { a.condition.Fire[0] = 0.5 }, false, burn, false},
		{"a store he carried alight", func(a *craft) { a.condition.Cook[0] = 5 }, false, burn, false},
		{"a pilot a round had killed", func(a *craft) { a.condition.Killed = true }, false, func(i *instance, a *craft) { i.Step(i.stepped+1, nil) }, false},
		{"a round since", nil, false, func(i *instance, a *craft) { a.wounded(1); burn(i, a) }, false},
		{"another cloud's piece since", nil, false, func(i *instance, a *craft) { pelt(t, i, a, 0); burn(i, a) }, false},
		{"failing under g", nil, false, func(i *instance, a *craft) {
			linger(i) // holds the match open while the wing goes, as the fire does below
			overstress(t, i, a)
		}, false},
		{"failing under g with their fuel fire", nil, false, func(i *instance, a *craft) {
			a.condition.Burning, a.condition.Fuse = true, 8
			overstress(t, i, a)
		}, true},
		{"the sea", nil, false, func(i *instance, a *craft) { a.model.State.Position.Y = -10; i.Step(i.stepped+1, nil) }, false},
		{"ejecting unhurt", nil, false, func(i *instance, a *craft) { i.eject(0, a) }, false},
		{"another cloud's fire", nil, true, burn, false},
	} {
		i, a, b := pair(t, "joust")
		posed(a, flight.Vec3{X: -3000, Y: 3000}, 0, 200)
		posed(b, flight.Vec3{X: 3000, Y: 3000}, 0, 200)
		i.down(1, b, "pilot")
		number := i.wrecks[0].number
		a.condition.Damager, a.condition.Damaged = 1, 0
		if c.before != nil {
			c.before(a)
		}
		if c.other {
			pelt(t, i, a, 0)
		} else {
			pelt(t, i, a, number)
		}
		i.events = nil
		c.after(i, a)
		by, winner, loser, kills := 1, -1, -1, 1
		if c.kept {
			by, winner, loser, kills = -1, 0, 1, 0
		}
		if done, results := i.Finished(); a.alive || !done || results["winner"] != winner || results["loser"] != loser || b.kills != kills {
			t.Errorf("%s: alive %v, done %v, results %v, the loser's kills %d; want winner %d, loser %d, kills %d", c.name, a.alive, done, results, b.kills, winner, loser, kills)
		}
		killed := events(i, "kill", 0)
		if len(killed) != 1 || killed[0]["by"] != by {
			t.Errorf("%s: kill events %v; want one by %d", c.name, killed, by)
			continue
		}
		if c.kept && (killed[0]["cause"] != nil || killed[0]["wreck"] != int(number)) {
			t.Errorf("%s: kill event %v; want no cause, wreck %d", c.name, killed[0], number)
		}
		if !c.kept && (killed[0]["cause"] != nil || killed[0]["wreck"] != nil) {
			t.Errorf("%s: kill event %v; want no cause", c.name, killed[0])
		}
		for _, kind := range []string{"pilot", "eject"} {
			for _, e := range events(i, kind, 0) {
				if e["by"] != by {
					t.Errorf("%s: %s event by %v; want %d", c.name, kind, e["by"], by)
				}
			}
		}
	}

	// Outside a joust the kill stays with whoever last damaged him.
	i, a, b := pair(t, "furball")
	posed(a, flight.Vec3{X: -3000, Y: 3000}, 0, 200)
	posed(b, flight.Vec3{X: 3000, Y: 3000}, 0, 200)
	a.condition.Damager, a.condition.Damaged = 1, 0
	pelt(t, i, a, 7)
	i.events = nil
	burn(i, a)
	if killed := events(i, "kill", 0); len(killed) != 1 || killed[0]["by"] != 1 || killed[0]["cause"] != nil || b.kills != 1 {
		t.Errorf("a furball death of a wreck's pieces: %v, kills %d; want it credited as any debris", killed, b.kills)
	}

	// A wreck's cloud holds nothing open: whatever it does to him, the win is his.
	i, a, b = pair(t, "joust")
	posed(b, flight.Vec3{X: 500, Y: 3000}, 0, 200)
	i.down(1, b, "pilot")
	i.strew(&a.model.State, i.wrecks[0].number)
	if i.settle(1); !i.finished || i.results["winner"] != 0 {
		t.Errorf("a wreck's cloud held the match open: finished %v, %v", i.finished, i.results)
	}
}

// TestWreckClip: a wingtip through a wreck's wingtip tears the outboard wing
// off each, and both fly on: the jet, and the wreck, which keeps its place in
// the list. The next tick, the stumps overlapping still, nothing new tears.
func TestWreckClip(t *testing.T) {
	i, a, b := pair(t, "furball")
	posed(a, flight.Vec3{Y: 3000}, 0, 200)
	posed(b, flight.Vec3{Y: 3000, Z: 2*span(a) - 0.5}, 0, 200)
	w := hulk(t, i, 1)
	i.Step(1, nil)
	if !a.alive || len(i.wrecks) != 1 {
		t.Fatalf("a clip is flown on from: alive %v, %d wrecks", a.alive, len(i.wrecks))
	}
	if wrecks(a) != 1 || a.body.Damage.Loss != 300 || w.model.State.Damage.Loss != 300 {
		t.Errorf("jet %d wings shed, %.0f kg lost; wreck %.0f kg lost: want one wing each", wrecks(a), a.body.Damage.Loss, w.model.State.Damage.Loss)
	}
	if len(events(i, "shed", 0)) != 1 || len(events(i, "kill", -1)) != 0 || len(events(i, "shatter", -1)) != 0 {
		t.Errorf("a clip sheds the jet's wing and kills nothing: %v", i.events)
	}
	i.events = nil
	i.Step(2, nil)
	if !a.alive || len(i.wrecks) != 1 || len(events(i, "shed", -1)) != 0 || a.body.Damage.Loss != 300 || w.model.State.Damage.Loss != 300 {
		t.Errorf("the stumps met again: alive %v, %d wrecks, shed %d, lost %.0f %.0f", a.alive, len(i.wrecks), len(events(i, "shed", -1)), a.body.Damage.Loss, w.model.State.Damage.Loss)
	}
	if a.splinter != w.number || !a.doomed() {
		t.Errorf("the clip's second tick left wreck %d's claim %d, doomed %v; want the wing it tore still its claim", w.number, a.splinter, a.doomed())
	}
}

// TestWreckClipKeepsTheWin: a joust's winner who clips the loser's wreck and
// flies on, a wing gone, dies of the wreck whatever then ends him - the sea,
// an ejection, the airframe failing under g - nobody's kill, his kill event
// naming the wreck beside how he died, and keeps the win, as one its pieces
// kill does. One already alight when he clipped it, or whose pilot a round had
// killed, or hurt by a round since, dies as the trade it always was. A cloud
// far above holds the match open throughout, so it waits for the death.
func TestWreckClipKeepsTheWin(t *testing.T) {
	deaths := []struct {
		name string
		end  func(i *instance, a *craft)
	}{
		{"into the sea", func(i *instance, a *craft) { a.model.State.Position.Y = -10; i.Step(i.stepped+1, nil) }},
		{"ejecting", func(i *instance, a *craft) { i.eject(0, a) }},
		{"failing under g", func(i *instance, a *craft) { overstress(t, i, a) }},
	}
	for _, c := range []struct {
		name   string
		before func(a *craft)
		since  func(a *craft)
		kept   bool
	}{
		{"what the clip tore", nil, nil, true},
		{"a fuel fire he carried", func(a *craft) { a.condition.Burning, a.condition.Fuse = true, 8 }, nil, false},
		{"a pilot a round had killed", func(a *craft) { a.condition.Killed = true }, nil, false},
		{"a round since", nil, func(a *craft) { a.wounded(1) }, false},
	} {
		for _, d := range deaths {
			name := c.name + ", " + d.name
			if c.before != nil && d.name == "into the sea" {
				continue // a killed pilot is downed by the judge before the sea is reached
			}
			i, a, b := pair(t, "joust")
			posed(a, flight.Vec3{Y: 3000}, 0, 200)
			posed(b, flight.Vec3{Y: 3000, Z: 2*span(a) - 0.5}, 0, 200)
			w := hulk(t, i, 1)
			linger(i)
			a.condition.Damager, a.condition.Damaged = 1, 0
			if c.before != nil {
				c.before(a)
			}
			i.collide(1.0 / 60)
			if !a.alive || wrecks(a) != 1 {
				t.Fatalf("%s: no clip to fly on from: alive %v, %d wings shed", name, a.alive, wrecks(a))
			}
			if c.since != nil {
				c.since(a)
			}
			i.events = nil
			d.end(i, a)
			if i.decided != nil && !i.finished && a.alive {
				t.Fatalf("%s: he flew on", name)
			}
			by, winner, loser, kills := 1, -1, -1, 1
			if c.kept {
				by, winner, loser, kills = -1, 0, 1, 0
			}
			if done, results := i.Finished(); a.alive || !done || results["winner"] != winner || results["loser"] != loser || b.kills != kills {
				t.Errorf("%s: alive %v, done %v, results %v, the loser's kills %d; want winner %d, loser %d, kills %d", name, a.alive, done, results, b.kills, winner, loser, kills)
			}
			killed := events(i, "kill", 0)
			if len(killed) != 1 || killed[0]["by"] != by {
				t.Errorf("%s: kill events %v; want one by %d", name, killed, by)
				continue
			}
			if c.kept && (killed[0]["cause"] != nil || killed[0]["wreck"] != int(w.number)) {
				t.Errorf("%s: kill event %v; want no cause, wreck %d", name, killed[0], w.number)
			}
			if !c.kept && killed[0]["wreck"] != nil {
				t.Errorf("%s: kill event %v; want no wreck named", name, killed[0])
			}
		}
	}
}

// TestWreckRamKeepsTheWin: a joust's winner who rams the loser's wreck dies
// of it, his kill event saying so and naming it. Whole when he rammed it, he
// keeps the win, nobody's kill; already alight, or his pilot killed by the
// loser's last round, he was dying of the fight: the kill is the loser's, and
// it is the trade. Outside a joust a jet the fight was killing that rams a
// wreck is its damager's kill, as any other end of it would be.
func TestWreckRamKeepsTheWin(t *testing.T) {
	for _, c := range []struct {
		name   string
		before func(a *craft)
		kept   bool
	}{
		{"whole", nil, true},
		{"a fuel fire he carried", func(a *craft) { a.condition.Burning, a.condition.Fuse = true, 8 }, false},
		{"an engine fire he carried", func(a *craft) { a.condition.Fire[0] = 0.5 }, false},
		{"a pilot a round had killed", func(a *craft) { a.condition.Killed = true }, false},
	} {
		i, a, b := pair(t, "joust")
		posed(a, flight.Vec3{Y: 3000}, 0, 200)
		posed(b, flight.Vec3{X: 10, Y: 3000}, math.Pi, 200)
		w := hulk(t, i, 1)
		a.condition.Damager, a.condition.Damaged = 1, 0
		if c.before != nil {
			c.before(a)
		}
		i.collide(1.0 / 60)
		i.settle(i.stepped)
		winner, loser := -1, -1
		if c.kept {
			winner, loser = 0, 1
		}
		if done, results := i.Finished(); a.alive || !done || results["winner"] != winner || results["loser"] != loser {
			t.Errorf("%s: alive %v, done %v, results %v; want winner %d, loser %d", c.name, a.alive, done, results, winner, loser)
		}
		by := 1
		if c.kept {
			by = -1
		}
		killed := events(i, "kill", 0)
		if len(killed) != 1 || killed[0]["by"] != by || killed[0]["cause"] != "wreck" || killed[0]["wreck"] != int(w.number) {
			t.Errorf("%s: kill events %v; want one by %d, cause wreck, wreck %d", c.name, killed, by, w.number)
		}
	}

	for _, c := range []struct {
		name   string
		before func(a *craft)
		by     int
	}{
		{"whole", nil, -1},
		{"alight", func(a *craft) { a.condition.Burning, a.condition.Fuse = true, 8 }, 1},
	} {
		i, a, b := pair(t, "furball")
		posed(a, flight.Vec3{Y: 3000}, 0, 200)
		posed(b, flight.Vec3{X: 10, Y: 3000}, math.Pi, 200)
		hulk(t, i, 1)
		a.condition.Damager, a.condition.Damaged = 1, 0
		if c.before != nil {
			c.before(a)
		}
		kills := b.kills
		i.collide(1.0 / 60)
		killed := events(i, "kill", 0)
		if a.alive || len(killed) != 1 || killed[0]["by"] != c.by || b.kills-kills != map[bool]int{true: 1}[c.by == 1] {
			t.Errorf("furball, %s: alive %v, kill events %v, the damager's kills +%d; want one by %d", c.name, a.alive, killed, b.kills-kills, c.by)
		}
	}
}

// TestWreckStruck: a wreck's strike claims a jet (doomed) once it has killed
// the pilot, lit the fuel, broken the airframe up or torn a wing off - not a
// tail tip he flies home from - and keeps a claim it made through its own later
// strikes, the next tick of a clip or its pieces; any other wreckage's strike
// ends an earlier claim.
func TestWreckStruck(t *testing.T) {
	_, a, _ := pair(t, "joust")
	wing, tail := -1, -1
	for si, s := range a.body.Airframe.Surfaces {
		switch {
		case s.Kind == flight.Wing && wing < 0:
			wing = si
		case (s.Kind == flight.Stabilator || s.Kind == flight.Fin) && tail < 0:
			tail = si
		}
	}
	if wing < 0 || tail < 0 {
		t.Fatalf("no wing (%d) or tail (%d) to tear", wing, tail)
	}
	shed := func(surface int) []battle.Event { return []battle.Event{{Kind: "shed", Surface: surface}} }
	for _, c := range []struct {
		name   string
		before func(a *craft)
		number uint8
		events []battle.Event
		broken bool
		doomed bool
	}{
		{"a nick", nil, 7, nil, false, false},
		{"a wing torn off", nil, 7, shed(wing), false, true},
		{"a tail tip torn off", nil, 7, shed(tail), false, false},
		{"the airframe blown apart", nil, 7, []battle.Event{{Kind: "explode"}}, false, true},
		{"a ram", nil, 7, nil, true, true},
		{"another cloud's piece tearing a wing", nil, 0, shed(wing), false, false},
		{"its wing clip, then the clip's next tick", func(a *craft) { a.struck(7, shed(wing), false) }, 7, nil, false, true},
		{"its tail clip, then the clip's next tick", func(a *craft) { a.struck(7, shed(tail), false) }, 7, nil, false, false},
		{"another wreck's wing clip, then its own nick", func(a *craft) { a.struck(9, shed(wing), false) }, 7, nil, false, false},
	} {
		a.splinter, a.shorn = 0, false
		if c.before != nil {
			c.before(a)
		}
		a.struck(c.number, c.events, c.broken)
		if a.splinter != c.number || a.doomed() != c.doomed {
			t.Errorf("%s: claim %d, doomed %v; want %d, %v", c.name, a.splinter, a.doomed(), c.number, c.doomed)
		}
	}
}

// TestWreckTailClipIsATrade: a joust's winner who clips the loser's wreck
// with a tail tip and then ejects while the fight still holds the match open
// has not died of the wreck: it is the trade, the kill the loser's. A wing it
// tore off would have kept him the win (TestWreckClipKeepsTheWin).
func TestWreckTailClipIsATrade(t *testing.T) {
	for _, c := range []struct {
		kind flight.Kind
		kept bool
	}{{flight.Wing, true}, {flight.Stabilator, false}, {flight.Fin, false}} {
		i, a, b := pair(t, "joust")
		posed(a, flight.Vec3{Y: 3000}, 0, 200)
		posed(b, flight.Vec3{X: 5000, Y: 3000}, 0, 200)
		w := hulk(t, i, 1)
		linger(i)
		a.condition.Damager, a.condition.Damaged = 1, 0
		surface := -1
		for si, s := range a.body.Airframe.Surfaces {
			if s.Kind == c.kind {
				surface = si
				break
			}
		}
		if surface < 0 {
			t.Fatalf("no surface of kind %d", c.kind)
		}
		a.struck(w.number, []battle.Event{{Kind: "shed", Surface: surface}}, false)
		i.events = nil
		i.eject(0, a)
		winner, loser, by := -1, -1, 1
		if c.kept {
			winner, loser, by = 0, 1, -1
		}
		if done, results := i.Finished(); a.alive || !done || results["winner"] != winner || results["loser"] != loser {
			t.Errorf("kind %d torn: alive %v, done %v, results %v; want winner %d, loser %d", c.kind, a.alive, done, results, winner, loser)
		}
		if killed := events(i, "kill", 0); len(killed) != 1 || killed[0]["by"] != by {
			t.Errorf("kind %d torn: kill events %v; want one by %d", c.kind, killed, by)
		}
	}
}

// TestWreckClipBurstBeyondTheFringe: a joust's winner whose wing the loser's
// wreck tore off is passed by the loser's AIM-120. Fused 18 m out - inside
// round.Fuse, beyond the warhead's 16.8 m fringe - it harms nothing, and he
// keeps the win when he then falls into the sea, the kill the wreck's; the
// burst is still the shooter's to credit (credit), as a fused round's always
// was. Fused 10 m out it wounds him, and that ends the wreck's claim: the
// trade, the kill the loser's.
func TestWreckClipBurstBeyondTheFringe(t *testing.T) {
	for _, c := range []struct {
		name string
		miss float64 // m above him the round passes
		kept bool
	}{
		{"beyond the fringe", 18, true},
		{"inside the fringe", 10, false},
	} {
		i, a, b := pair(t, "joust")
		posed(a, flight.Vec3{Y: 3000}, 0, 200)
		posed(b, flight.Vec3{Y: 3000, Z: 2*span(a) - 0.5}, 0, 200)
		w := hulk(t, i, 1)
		linger(i)
		i.collide(1.0 / 60)
		if !a.alive || wrecks(a) != 1 || !a.doomed() {
			t.Fatalf("%s: no wing clip: alive %v, %d wings shed, doomed %v", c.name, a.alive, wrecks(a), a.doomed())
		}
		elements := append([]float64(nil), a.body.Damage.Element...)
		condition := a.condition
		i.events = nil
		dt := 1.0 / 60
		s := &a.model.State
		along := s.Velocity.Normalize()
		start := s.Position.Subtract(s.Velocity.Scale(dt)).Add(flight.Vec3{Y: c.miss}).Subtract(along.Scale(5)) // the jet at the round's epoch, as fly_radar reads him
		velocity := s.Velocity.Add(along.Scale(600))
		r := round.New(start, velocity, nil, i.environment, float64(i.stepped)/60)
		r.Time = 2 // armed
		m := &missile{radar: r, shooter: 1, target: 0, position: start, velocity: velocity, life: 60, number: 1}
		if i.fly_radar(m, dt, i.stepped) {
			t.Fatalf("%s: the round passed %.1f m from him and flew on unfused", c.name, r.Least)
		}
		harmed := len(i.events) > 0 || a.condition.Burning != condition.Burning || a.condition.Killed != condition.Killed || a.condition.Fire != condition.Fire
		for k := range elements {
			harmed = harmed || a.body.Damage.Element[k] != elements[k]
		}
		if harmed == c.kept {
			t.Fatalf("%s: a burst %.1f m out harmed him %v; want %v", c.name, r.Least, harmed, !c.kept)
		}
		if a.condition.Damager != 1 || a.condition.Damaged != 0 {
			t.Errorf("%s: the burst left the credit with %d, %.2f s old; want the shooter's, fresh", c.name, a.condition.Damager, a.condition.Damaged)
		}
		if a.doomed() != c.kept {
			t.Errorf("%s: after the burst doomed %v, wreck %d's claim %d; want doomed %v", c.name, a.doomed(), w.number, a.splinter, c.kept)
		}
		i.events = nil
		a.model.State.Position.Y = -10
		i.Step(i.stepped+1, nil)
		by, winner, loser, kills := 1, -1, -1, 1
		if c.kept {
			by, winner, loser, kills = -1, 0, 1, 0
		}
		if done, results := i.Finished(); a.alive || !done || results["winner"] != winner || results["loser"] != loser || b.kills != kills {
			t.Errorf("%s: alive %v, done %v, results %v, the loser's kills %d; want winner %d, loser %d, kills %d", c.name, a.alive, done, results, b.kills, winner, loser, kills)
		}
		killed := events(i, "kill", 0)
		if len(killed) != 1 || killed[0]["by"] != by {
			t.Errorf("%s: kill events %v; want one by %d", c.name, killed, by)
			continue
		}
		if c.kept && killed[0]["wreck"] != int(w.number) {
			t.Errorf("%s: kill event %v; want wreck %d named", c.name, killed[0], w.number)
		}
		if !c.kept && killed[0]["wreck"] != nil {
			t.Errorf("%s: kill event %v; want no wreck named", c.name, killed[0])
		}
	}
}

// TestWreckStores: a round on a wreck's rail is there to be hit, and an empty
// rail is empty air. The jet flies light and abreast of the wreck's left
// wing, the end of its right wingtip in the round on the wreck's wingtip rail,
// which hangs below and outboard of the wing that carries it. The match flies
// guns, so the jet is fitted with rounds before it goes down, and its wreck
// carries what it was fitted with.
func TestWreckStores(t *testing.T) {
	meet := func(loaded bool) (*craft, *wreck, *instance) {
		i, a, b := pair(t, "furball")
		a.model.Stores(0)
		a.body.Stores = 0
		posed(b, flight.Vec3{Y: 3000}, 0, 200)
		fitting, _, refused := b.model.Airframe.Loading("9m1", "9m9", "rail2", "9m2a", "shoulder2b")
		if refused != "" {
			t.Fatalf("cannot fit %s", refused)
		}
		b.model.Fit(fitting)
		w := hulk(t, i, 1)
		rounds := 0
		for _, p := range w.body.Parts {
			if p.Kind == battle.Ordnance {
				rounds++
			}
		}
		if rounds != 3 {
			t.Fatalf("the wreck presents %d rounds, want the three its jet was fitted with", rounds)
		}
		round, _ := tipmost(w.body.Parts, battle.Ordnance, -1)
		_, end := tipmost(a.body.Parts, battle.Structure, 1)
		if loaded {
			w.model.Stores(1 << uint(round.Index))
		} else {
			w.model.Stores(0)
		}
		posed(a, w.model.State.Position.Add(round.A.Add(round.B).Scale(0.5)).Subtract(end), 0, 200)
		i.collide(1.0 / 60)
		return a, w, i
	}
	a, w, i := meet(true)
	if !a.alive || wrecks(a) != 1 || w.model.State.Damage.Loss != 0 || len(i.wrecks) != 1 {
		t.Errorf("a wingtip through a loaded rail: jet alive %v, %d wings shed, wreck %.0f kg lost, %d wrecks; want the jet's wingtip alone", a.alive, wrecks(a), w.model.State.Damage.Loss, len(i.wrecks))
	}
	a, w, i = meet(false)
	if !a.alive || a.body.Damage.Loss != 0 || w.model.State.Damage.Loss != 0 || len(i.events) != 0 {
		t.Errorf("a wingtip through an empty rail met something: jet lost %.0f kg, wreck %.0f, events %v", a.body.Damage.Loss, w.model.State.Damage.Loss, i.events)
	}
}

// tipmost is the part of a kind reaching furthest out to one side (+1 right,
// -1 left), and its end out there.
func tipmost(parts []battle.Part, kind int, side float64) (battle.Part, flight.Vec3) {
	var out battle.Part
	var end flight.Vec3
	reach := math.Inf(-1)
	for _, p := range parts {
		for _, at := range []flight.Vec3{p.A, p.B} {
			if p.Kind == kind && side*at.Z > reach {
				out, end, reach = p, at, side*at.Z
			}
		}
	}
	return out, end
}

// TestWreckNearMiss: eight metres between a jet's wingtip and a wreck's is a
// miss - no damage and no collision events.
func TestWreckNearMiss(t *testing.T) {
	i, a, b := pair(t, "furball")
	posed(a, flight.Vec3{Y: 3000}, 0, 200)
	posed(b, flight.Vec3{Y: 3000, Z: 2*span(a) + 8}, math.Pi, 200)
	w := hulk(t, i, 1)
	i.Step(1, nil)
	collision := []map[string]any{}
	for _, e := range i.events {
		if e["kind"] != "status" {
			collision = append(collision, e)
		}
	}
	if !a.alive || a.body.Damage.Loss != 0 || w.model.State.Damage.Loss != 0 || len(i.wrecks) != 1 || len(collision) != 0 {
		t.Errorf("near miss: alive %v, lost %.0f %.0f, %d wrecks, events %v", a.alive, a.body.Damage.Loss, w.model.State.Damage.Loss, len(i.wrecks), collision)
	}
}

// TestWreckJoust: the winner of a joust who rams the loser's wreck dies of it
// and keeps the win, even while what else the loser left behind - here a
// cloud of wreckage well away - holds the match open. The wreck is the loser's
// own, and no trade.
func TestWreckJoust(t *testing.T) {
	i, a, b := pair(t, "joust")
	posed(a, flight.Vec3{Y: 3000}, 0, 200)
	posed(b, flight.Vec3{X: 10, Y: 3000}, math.Pi, 200)
	i.down(1, b, "pilot")
	if i.decided == nil || i.decided.winner != 0 {
		t.Fatalf("the loser's death decided %+v: want slot 0 winning", i.decided)
	}
	linger(i)
	i.Step(1, nil)
	done, results := i.Finished()
	if a.alive || !done || results["winner"] != 0 || results["loser"] != 1 {
		t.Errorf("the winner rammed the loser's wreck: alive %v, done %v, results %v; want him dead and still the winner", a.alive, done, results)
	}
}

// TestWreckDiverged: a wreck the model has flown to not-a-number meets
// nothing. The sweep's gate fails closed on any value that is not a number,
// and drift drops such a wreck from the list without a splash, which would
// have no place to be.
func TestWreckDiverged(t *testing.T) {
	i, a, b := pair(t, "furball")
	posed(a, flight.Vec3{Y: 3000}, 0, 200)
	posed(b, flight.Vec3{X: 10, Y: 3000}, math.Pi, 200)
	w := hulk(t, i, 1)
	s := &w.model.State
	ahead := battle.Mover{Parts: a.body.Parts, Position: s.Position, Attitude: s.Attitude, Velocity: s.Velocity}
	if !within(mover(a), ahead, 1.0/60) {
		t.Fatal("a wreck 10 m ahead is outside the gate")
	}
	for _, c := range []struct {
		name  string
		spoil func(*battle.Mover)
	}{
		{"position", func(m *battle.Mover) { m.Position.X = math.NaN() }},
		{"velocity", func(m *battle.Mover) { m.Velocity.Y = math.NaN() }},
		{"attitude", func(m *battle.Mover) { m.Attitude.W = math.NaN() }},
	} {
		broken := ahead
		c.spoil(&broken)
		if within(mover(a), broken, 1.0/60) || within(broken, mover(a), 1.0/60) {
			t.Errorf("a wreck whose %s is not a number passed the gate", c.name)
		}
	}
	s.Velocity.X = math.NaN()
	i.collide(1.0 / 60)
	if !a.alive || a.body.Damage.Loss != 0 || len(i.events) != 0 {
		t.Errorf("a wreck that is not a number met the jet: alive %v, lost %.0f kg, events %v", a.alive, a.body.Damage.Loss, i.events)
	}
	i.Step(1, nil)
	if len(i.wrecks) != 0 || len(events(i, "splash", -1)) != 0 || !a.alive {
		t.Errorf("drift kept %d wrecks, splashed %v, the jet alive %v: want the wreck dropped quietly", len(i.wrecks), events(i, "splash", -1), a.alive)
	}
}

// TestWreckComesApart: a wreck the model has flown past what an airframe can
// be in breaks up where it stood before the step: its debris is strewn under
// its number, and its "shatter" names it and that place, with no splash. One
// flown somewhere with no number goes quietly.
func TestWreckComesApart(t *testing.T) {
	for _, c := range []struct {
		name  string
		spoil func(s *flight.State)
		apart bool
	}{
		{"flown past the airframe", func(s *flight.State) { s.Velocity.X = 3000 }, true},
		{"spinning past the airframe", func(s *flight.State) { s.Omega.X = 400 }, true},
		{"flown to an infinite place", func(s *flight.State) { s.Position.Y = math.Inf(1) }, false},
		{"flown to no place", func(s *flight.State) { s.Velocity.Y = math.NaN() }, false},
	} {
		i, _, b := pair(t, "furball")
		posed(b, flight.Vec3{X: 500, Y: 3000}, 0, 200)
		w := hulk(t, i, 1)
		c.spoil(&w.model.State)
		before := w.model.State.Position
		i.drift(1.0 / 60)
		shattered := events(i, "shatter", -1)
		if len(i.wrecks) != 0 || len(events(i, "splash", -1)) != 0 {
			t.Errorf("%s: %d wrecks, splashes %v; want it gone and unsplashed", c.name, len(i.wrecks), events(i, "splash", -1))
		}
		if !c.apart {
			if len(shattered) != 0 || len(i.debris) != 0 {
				t.Errorf("%s: shattered %v, %d clouds; want it dropped quietly", c.name, shattered, len(i.debris))
			}
			continue
		}
		if len(shattered) != 1 || shattered[0]["wreck"] != int(w.number) {
			t.Errorf("%s: shatter events %v; want one naming wreck %d", c.name, shattered, w.number)
			continue
		}
		if at := shattered[0]["position"].([]float64); at[0] != before.X || at[1] != before.Y || at[2] != before.Z {
			t.Errorf("%s: shattered at %v, but stood at %+v before the step", c.name, at, before)
		}
		if len(i.debris) != 1 || i.debris[0].Origin != before || i.debris[0].wreck != w.number {
			t.Errorf("%s: debris %+v; want one cloud under wreck %d where it stood", c.name, i.debris, w.number)
		}
	}
}

// TestWreckWire pins what a client reads of a wreck. Each record is 36 bytes:
// the slot whose pilot was lost at 34, the wreck's number at 35. Numbers run
// 1-255 and wrap back to 1, never 0, which names no wreck. A ram's kill and
// shatter events carry exactly their fields, and neither names the wreck's
// slot, which may be flying again.
func TestWreckWire(t *testing.T) {
	i, a, b := pair(t, "furball")
	posed(a, flight.Vec3{Y: 3000}, 0, 200)
	posed(b, flight.Vec3{X: 500, Y: 3000}, 0, 200)
	i.downed = 254
	first, second := hulk(t, i, 0), hulk(t, i, 1)
	if first.number != 255 || second.number != 1 {
		t.Errorf("wreck numbers %d then %d, want 255 then 1", first.number, second.number)
	}
	records := i.Snapshot(1)["wrecks"].([]byte)
	if wreck_record != 36 || len(records) != 2*wreck_record {
		t.Fatalf("%d bytes of %d-byte records, want two of 36", len(records), wreck_record)
	}
	if records[34] != 0 || records[35] != 255 || records[wreck_record+34] != 1 || records[wreck_record+35] != 1 {
		t.Errorf("slot and number %d %d, then %d %d: want 0 255, then 1 1", records[34], records[35], records[wreck_record+34], records[wreck_record+35])
	}

	i, a, b = pair(t, "furball")
	posed(a, flight.Vec3{Y: 3000}, 0, 200)
	posed(b, flight.Vec3{X: 10, Y: 3000}, math.Pi, 200)
	hulk(t, i, 1)
	i.Step(1, nil)
	fields := func(e map[string]any) []string {
		keys := []string{}
		for key := range e {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		return keys
	}
	for _, c := range []struct {
		kind string
		want string
	}{
		{"kill", "by cause kind other position slot wreck"},
		{"shatter", "kind position wreck"},
	} {
		found := events(i, c.kind, -1)
		if len(found) != 1 || strings.Join(fields(found[0]), " ") != c.want {
			t.Errorf("%s events %v: want one with the fields %s", c.kind, found, c.want)
		}
	}
	if kill := events(i, "kill", -1); len(kill) == 1 && kill[0]["slot"] != 0 {
		t.Errorf("the kill names slot %v, want the jet that rammed", kill[0]["slot"])
	}
}
