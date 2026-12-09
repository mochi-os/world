// Mochi world: the rollout flies the hand the jet flies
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
)

// rollout rehearses `press` for one tier from a fixed state - 6,000 m, 260 m/s
// east, the prey 1.5 km off the right shoulder - with tracing on, and answers
// the rehearsed position at the 2 s lookahead. `press` orders m.pull, which is
// 7.5 g for every tier, so the law's RAW order is identical across tiers and
// the only thing that can separate the paths is the tier's own hand.
func rollout(t *testing.T, tier string, tick uint64) flight.Vec3 {
	t.Helper()
	return traced(t, tier, tick, 6000, flight.Vec3{X: 1500, Z: 1500}, flight.Vec3{X: -260}, false, nil)
}

// traced rehearses `press` for one tier from `altitude`, 260 m/s east, with
// the prey at `offset` from the jet at the same height flying `velocity`, and
// answers the rehearsed position at the 2 s lookahead. missiles puts the
// heaters in play; adjust, when given, changes the brain, and the track of him
// it holds, before it rehearses.
func traced(t *testing.T, tier string, tick uint64, altitude float64, offset, velocity flight.Vec3, missiles bool, adjust func(*brain)) flight.Vec3 {
	t.Helper()
	i := &instance{aircraft: map[int]*craft{}, environment: flight.Environment{Frame: scene, Chart: scene, Seed: 1}, started: true, missiles: missiles}
	model := flight.New(aircraft.Get("fa18c"), i.environment, flight.World{Sea: 0})
	model.State = flight.Level(model, flight.Vec3{Y: altitude}, flight.Vec3{X: 1}, 260, 4000)
	b := mind(tier)
	if b == nil {
		t.Fatalf("no tier %q", tier)
	}
	b.journal = &journal{tracing: true}
	b.g, b.aim, b.throttle = 1, flight.Vec3{X: 1}, 1
	a := &craft{model: model, alive: true, lock: -1, flared: 1e9, bot: true, brain: b, loadout: bots_loadout("guns")}
	i.aircraft[1] = a
	prey := &track{when: tick, position: offset.Add(flight.Vec3{Y: altitude}), velocity: velocity}
	b.prey, b.target = prey, 0
	if adjust != nil {
		adjust(b)
	}
	var press play
	for _, p := range plays {
		if p.name == "press" {
			press = p
		}
	}
	if press.name == "" {
		t.Fatal("no press play")
	}
	sim := flight.New(a.model.Airframe, a.model.Environment, a.model.World)
	i.rehearse(1, a, b, sim, press, prey, tick, 120)
	if len(b.journal.path) == 0 {
		t.Fatal("the traced rehearsal captured no path")
	}
	return b.journal.path[0] // spans[0] is the 2 s lookahead
}

// A rollout that flies the play law's RAW order plans a turn no tier makes:
// the hand between the law and the stick - corner discipline above library 3,
// the low tiers' wobble below it, then the aero cap - is what the jet will
// actually fly, and polish lays it on every live command. Two tiers handed the
// same `press` order from the same state must therefore rehearse MEASURABLY
// different paths. Before the rollout took the hand they landed 7 m apart over
// two seconds, from a 520 m arc; they now land 56 m apart, because the novice's
// hand averages 0.775 of its order while the superhuman's 0.85 cap bites a
// different amount. The separation is the whole point: a rollout that cannot
// tell a novice's turn from a machine's is scoring every candidate against an
// aeroplane that does not exist.
func TestRehearsalFliesTheTiersOwnHand(t *testing.T) {
	// Four ticks a wobble period apart, so the novice is judged on its hand's
	// average rather than on one draw of it.
	lateral := map[string]float64{}
	apart := 0.0
	for _, tick := range []uint64{0, 90, 180, 270} {
		novice, superhuman := rollout(t, "novice", tick), rollout(t, "superhuman", tick)
		apart += novice.Subtract(superhuman).Length() / 4
		lateral["novice"] += math.Abs(novice.Z) / 4
		lateral["superhuman"] += math.Abs(superhuman.Z) / 4
	}
	if apart < 15 {
		t.Errorf("a novice and a superhuman rehearsed `press` to within a mean %.1f m of each other over two seconds: the rollout is flying the law's raw order, not the hand each tier puts on it", apart)
	}
	// And the hand can only take g away, so the tier with the weaker hand must
	// rehearse the LOOSER turn. Raw-order rollouts are identical, which this
	// cannot be read as.
	if lateral["novice"] >= lateral["superhuman"]-5 {
		t.Errorf("the novice rehearsed %.1f m of lateral displacement against the superhuman's %.1f m: a hand that averages 0.775 of its order cannot turn as tightly as one held only by the aero cap", lateral["novice"], lateral["superhuman"])
	}
	t.Logf("mean %.1f m apart; lateral novice %.1f m, superhuman %.1f m", apart, lateral["novice"], lateral["superhuman"])
}

// TestRehearsalDrawsTheHandAtDecisions (#221): the live jet draws its hand and
// its aim wander at its decisions and holds them to the next, so the rollout
// draws them there too. Two novice rollouts begun nine ticks apart inside the
// same 90-tick wobble draw, with everything else the same, fly the same path;
// drawn every rollout tick, the later one took the next draw at once, where
// the jet waits for its next decision.
func TestRehearsalDrawsTheHandAtDecisions(t *testing.T) {
	early, late := rollout(t, "novice", 80), rollout(t, "novice", 89)
	if apart := early.Subtract(late).Length(); apart > 1e-6 {
		t.Errorf("novice rollouts begun at ticks 80 and 89 land %.3f m apart: the rehearsal draws its hand off the jet's decisions", apart)
	}
}

// The rest of what polish lays on the live command reaches the rollout too.
// Each case is `press` from 2 km behind a jet flying away at the same speed:
// beyond 1,500 m the law orders full burner and aims straight at him, so
// whatever moves the rehearsed path is polish and nothing else.
func TestRehearsalFliesPolish(t *testing.T) {
	ahead, above, away := flight.Vec3{X: 2000}, flight.Vec3{X: 2000, Y: 200}, flight.Vec3{X: 260}

	// Burner discipline: with heaters in play an instructor tier inside the
	// missile span (2,600 m) flies cold. He is 200 m above, where the cold
	// closure leaves the line alone, so the burner is the only difference.
	cold := traced(t, "expert", 0, 6000, above, away, true, nil)
	lit := traced(t, "expert", 0, 6000, above, away, false, nil)
	if gained := lit.X - cold.X; gained < 2 {
		t.Errorf("the lit rollout flew %.2f m further than the cold one in two seconds: with heaters in play inside the span the jet flies cold, and the rollout must too", gained)
	}

	// The cold closure: level with him, a cold pursuit that is not gaining
	// shallows its line below his plane and spends height as closure.
	sinking := traced(t, "expert", 0, 6000, ahead, away, true, nil)
	holding := traced(t, "expert", 0, 6000, ahead, away, false, nil)
	if sank := holding.Y - sinking.Y; sank < 15 {
		t.Errorf("the cold pursuit ended %.1f m below the lit one: a cold press that is not gaining drops its aim below his plane, and the rollout must fly that line", sank)
	}

	// ...and the closure trend it reads moves on the way, at the decisions
	// the jet would make: a pursuit that was gaining 30 m/s when it planned
	// and is no longer gaining starts that drop inside the two seconds, where
	// one still gaining holds its height.
	gaining := func(b *brain) { b.gauged, b.spanned, b.nearing = 600, 2000, 30 }
	stalled := traced(t, "expert", 600, 6000, ahead, away, true, gaining)
	closing := traced(t, "expert", 600, 6000, ahead, flight.Vec3{X: 230}, true, gaining)
	if sank := closing.Y - stalled.Y; sank < 5 {
		t.Errorf("the stalled pursuit ended %.1f m below the one still closing: the rollout's closure trend must follow the closure it flies", sank)
	}

	// The deck floor: below 1,500 m guard() lifts any aim under 0.12, so a
	// rollout ordered level toward him climbs, where at 6,000 m it holds level.
	low := traced(t, "expert", 0, 1000, ahead, away, false, nil)
	if rise := low.Y - 1000; rise < 15 || rise < (holding.Y-6000)+15 {
		t.Errorf("the rollout from 1,000 m rose %.1f m in two seconds (from 6,000 m %.1f m): the deck floor lifts the live aim to 0.12 and the rollout must climb with it", rise, holding.Y-6000)
	}

	// The aim wander: the surrogate takes its aim straight from the command
	// and never passes through steer(), so the wander must be laid on there.
	steady := traced(t, "expert", 0, 6000, ahead, away, false, func(b *brain) { b.skill.wander = 0 })
	sloppy := traced(t, "expert", 0, 6000, ahead, away, false, func(b *brain) { b.skill.wander = 0.1 })
	if apart := steady.Subtract(sloppy).Length(); apart < 5 {
		t.Errorf("a pilot with no wander and one whose nose wanders 0.1 rad rehearsed paths %.2f m apart over two seconds: the surrogate is flying the aim without the wander the jet flies", apart)
	}
	t.Logf("burner %.1f m; cold closure %.1f m; stalled %.1f m; rise from 1,000 m %.1f m; wander %.1f m", lit.X-cold.X, holding.Y-sinking.Y, closing.Y-stalled.Y, low.Y-1000, steady.Subtract(sloppy).Length())
}

// Inside gun range steer() takes the aim off the play and puts it on the gun's
// led solution whenever that lies near it, and the rollout must fly the same
// line. Below 1,500 m the deck floor lifts `press`'s aim at a level jet ahead
// to 0.12, so a rollout that never tracks climbs away from him, where the jet
// holds its nose on the solution and stays level with him.
func TestRehearsalTracksTheGun(t *testing.T) {
	ahead, away := flight.Vec3{X: 500}, flight.Vec3{X: 260}
	loaded := func(b *brain) { b.magazine = 500 }
	empty := traced(t, "expert", 0, 1000, ahead, away, false, nil)
	armed := traced(t, "expert", 0, 1000, ahead, away, false, loaded)
	if above := empty.Y - armed.Y; above < 10 {
		t.Errorf("the rollout with rounds in the gun ended %.1f m below the one with none: inside gun range the jet flies the led solution on a level target, and the rollout must hold it there rather than climb on the deck floor's lifted aim", above)
	}

	// He is in a level 5 g turn. The intermediate leads him on a straight
	// line, so its solution is only as good as its last look at him: the jet
	// looks again at every decision, and the rollout must look again at the
	// phantom it rehearses against, or the line it planned on drifts off him
	// and the track drops out.
	turning := func(b *brain) { b.prey.swing = flight.Vec3{Z: 5 * 9.81} }
	slack := traced(t, "intermediate", 0, 1000, flight.Vec3{X: 600}, flight.Vec3{X: 220}, false, turning)
	held := traced(t, "intermediate", 0, 1000, flight.Vec3{X: 600}, flight.Vec3{X: 220}, false, func(b *brain) { turning(b); loaded(b) })
	if off := held.Y - 1000; math.Abs(off) > 8 {
		t.Errorf("against a level 5 g turner the intermediate's loaded rollout ended %+.1f m off his height (the empty gun %+.1f m): the jet re-anchors its straight-line lead at each look and holds within about 5 m of him, and the rollout must re-anchor it too", off, slack.Y-1000)
	}
	t.Logf("empty gun rose %.1f m in two seconds, loaded gun %.1f m; against the turner %.1f m and %.1f m", empty.Y-1000, armed.Y-1000, slack.Y-1000, held.Y-1000)
}

// The surrogate flies the order's g as compose() does, as a ceiling: the turn
// is sized by the pointing error, and reaches the ceiling only once the error
// needs it. Both turn geometries (tactics.gravity) answer the same way.
func TestSurrogateSizesItsPull(t *testing.T) {
	environment := flight.Environment{Frame: scene, Chart: scene, Seed: 1}
	fly := func(aim flight.Vec3, g float64, gravity bool) *flight.State {
		model := flight.New(aircraft.Get("fa18c"), environment, flight.World{Sea: 0})
		model.State = flight.Level(model, flight.Vec3{Y: 6000}, flight.Vec3{X: 1}, 260, 4000)
		o := order{aim: aim, g: g, throttle: 1, reheat: 1, gravity: gravity}
		for k := 0; k < 120; k++ {
			glide(model, o, 1.0/60, flight.Vec3{})
		}
		return &model.State
	}
	for _, gravity := range []bool{false, true} {
		// Straight ahead, a 7.5 g ceiling costs what a 1 g one does: no turn
		// is needed, so none is flown and none is paid for in drag.
		hard, gentle := fly(flight.Vec3{X: 1}, 7.5, gravity), fly(flight.Vec3{X: 1}, 1, gravity)
		if lost := gentle.Velocity.Length() - hard.Velocity.Length(); math.Abs(lost) > 0.5 {
			t.Errorf("gravity %v: flying straight for two seconds on a 7.5 g ceiling ended %.1f m/s slower than on 1 g: the surrogate is paying for a pull no turn asked for", gravity, lost)
		}
		// Two milliradians off, the path settles onto the aim in proportion:
		// about a metre aside over the two seconds, as the jet flies it.
		near := fly(flight.Vec3{X: 1, Z: 0.002}.Normalize(), 7.5, gravity)
		if aside := math.Hypot(near.Position.Y-6000, near.Position.Z); aside > 3 {
			t.Errorf("gravity %v: an aim two milliradians off moved the path %.1f m off its line in two seconds: the surrogate is banking its whole ceiling toward a tiny error", gravity, aside)
		}
		// Ninety degrees off, the error needs everything: the ceiling is flown.
		far := fly(flight.Vec3{Z: 1}, 7.5, gravity)
		if far.Fcs.Normal < 7 {
			t.Errorf("gravity %v: an aim ninety degrees off flew %.2f g against a 7.5 g ceiling: a turn that needs the whole ceiling must get it", gravity, far.Fcs.Normal)
		}
		t.Logf("gravity %v: straight 7.5 g %.1f m/s, 1 g %.1f m/s; 2 mrad off %.2f m aside; 90 degrees off %.2f g", gravity, hard.Velocity.Length(), gentle.Velocity.Length(), math.Hypot(near.Position.Y-6000, near.Position.Z), far.Fcs.Normal)
	}
}

// The order reads the air the rollout flies through. The surrogate glides in
// the wind the rehearsal sampled once at the jet; the field shears and veers
// with height, so a surrogate rollout 3,000 m below the sample that read the
// field would price its airspeed, its stall and its burner in one air and fly
// in another. The full model flies the field, and reads it.
func TestRehearsalReadsItsOwnAir(t *testing.T) {
	environment := flight.Environment{Frame: scene, Chart: scene, Seed: 1, Wind: flight.Vec3{X: 15}}
	sampled := flight.Wind(flight.Vec3{Y: 6000}, 0, environment)
	sim := flight.New(aircraft.Get("fa18c"), environment, flight.World{Sea: 0})
	sim.State = flight.Level(sim, flight.Vec3{Y: 3000}, flight.Vec3{X: 1}, 260, 4000)
	glided, field := sim.State.Velocity.Subtract(sampled), airflow(&sim.State, environment)
	if apart := field.Subtract(glided).Length(); apart < 1 {
		t.Fatalf("the fixture is wrong: the field at 3,000 m is %.2f m/s from the wind sampled at 6,000 m", apart)
	}
	for _, f := range []fidelity{surrogate, both} {
		if got := f.through(sim, sampled); got.Subtract(glided).Length() > 1e-9 {
			t.Errorf("fidelity %d: the order reads %.2f m/s of air off the surrogate's own, the air it glides in", f, got.Subtract(glided).Length())
		}
	}
	for _, f := range []fidelity{full, coarse} {
		if got := f.through(sim, sampled); got.Subtract(field).Length() > 1e-9 {
			t.Errorf("fidelity %d: the order reads %.2f m/s of air off the field the model flies in", f, got.Subtract(field).Length())
		}
	}
}
