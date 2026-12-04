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
	i := &instance{aircraft: map[int]*craft{}, environment: flight.Environment{Frame: scene, Chart: scene, Seed: 1}, started: true}
	model := flight.New(aircraft.Get("fa18c"), i.environment, flight.World{Sea: 0})
	model.State = flight.Level(model, flight.Vec3{Y: 6000}, flight.Vec3{X: 1}, 260, 4000)
	b := mind(tier)
	if b == nil {
		t.Fatalf("no tier %q", tier)
	}
	b.journal = &journal{tracing: true}
	b.g, b.aim, b.throttle = 1, flight.Vec3{X: 1}, 1
	a := &craft{model: model, alive: true, lock: -1, flared: 1e9, bot: true, brain: b, loadout: bots_loadout("guns")}
	i.aircraft[1] = a
	prey := &track{when: tick, position: flight.Vec3{X: 1500, Y: 6000, Z: 1500}, velocity: flight.Vec3{X: -260}}
	b.prey, b.target = prey, 0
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
