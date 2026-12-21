// Mochi world: Browser round boundary (WebAssembly)
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

//go:build js && wasm

// Single-player AIM-120s fly the SAME round package the multiplayer server
// runs natively (#27 phase 2): the client owns the world against the AI and
// steps each launched round here; the launch-zone ladder runs the identical
// integrator, so the cockpit's ranges can never disagree with the flight.
//
// round_launch input words: 0 slot, 1-3 position, 4-6 velocity, 7 visual
// (1 = no estimate, seeker hot off the rail), 8-10 estimate position,
// 11-13 estimate velocity, 14 loft (0 disables), 15 boresight (1 = a VISUAL
// shot after nothing, hunting the circle about its boresight, #307). No output.
//
// round_step input words: 0 slot, 1 dt, 2 support (1 = fresh datalink),
// 3-5 support position, 6-8 support velocity, 9 truth (1 = a target
// exists), 10-12 truth position, 13-15 truth velocity, 16 beacon (1 = the
// target's jammer is radiating: home-on-jam). Output words:
// 0 alive, 1 phase, 2-4 position, 5-7 velocity, 8 estimate range,
// 9 stale seconds, 10 time, 11 life, 12 fused (against the truth),
// 13 Mach, 14 closest approach so far, 15-17 where the target stood as the
// warhead fired (the burst is read against him there; zero unless fused),
// 18 burning (1 = the motor still burns: the flame a client draws),
// 19 searching (1 = still hunting, its seeker yet to take anything: #307),
// 20 why it went loose (#345: round.Reasons numbered from 1, 0 while it
// guides).
//
// round_ladder input words: 0-2 shooter position, 3-5 shooter velocity,
// 6-8 target position, 9-11 target velocity, 12 still (1 judges the
// shot in still air, as the BVR start's separation is; else the pilot's air).
// Output words: 0 aero, 1 max, 2 escape, 3 minimum, 4 seconds-to-active
// preview.
//
// round_predict (#309) is the fire control's forecast for one of its rounds
// in flight: input words 0-2 its position, 3-5 its velocity, 6 seconds since
// launch, 7-9 the track's position, 10-12 the track's velocity. Output words:
// 0 seconds to active, 1 seconds to go (-1 for either it never comes to).
//
// heater_ladder (#47) is the AIM-9M's zone in the same shape: input words
// 0-11 as above, 12-14 the target's present acceleration, 15 the target's
// afterburner (0..1). Output words as round_ladder's.
//
// round_distract input words: 0 slot, 1-3 bloom position, 4-6 truth
// position, 7-9 truth velocity. Returns whether the seduction took — the
// core's doppler gate decides (#29).
//
// round_drop input words: 0 slot. No output.
package main

import (
	"math"
	"syscall/js"

	"world/games/air"
	"world/games/air/flight"
	"world/games/air/round"
)

var flying [32]*round.Model
var quiver []float64 // round buffer scratch

func rounds() map[string]any {
	quiver = make([]float64, 21)
	return map[string]any{
		"round_launch":   guard(round_launch),
		"round_step":     guard(round_step),
		"round_ladder":   guard(round_ladder),
		"round_predict":  guard(round_predict),
		"heater_ladder":  guard(heater_ladder),
		"round_distract": guard(round_distract),
		"round_drop":     guard(round_drop),
		"joust_opening":  guard(joust_opening),
	}
}

// joust_opening input words: 0 seed. Output words: 0-1 each slot's
// block, 2 slot 0's speed, 3 slot 0's flank, 4 separation, 5 the line's
// bearing (#295), 6 slot 1's speed, 7 slot 1's flank (#319) - the start the
// world server draws a BVR joust with (#46), so single player draws it the
// same way.
func joust_opening(this js.Value, arguments []js.Value) any {
	receive(arguments[0], quiver[:1])
	o := air.Draw(uint64(quiver[0]))
	out := quiver[:8]
	out[0], out[1], out[2], out[3], out[4], out[5], out[6], out[7] = o.Altitude[0], o.Altitude[1], o.Speed[0], o.Flank[0], o.Apart, o.Bearing, o.Speed[1], o.Flank[1]
	send(out, arguments[1])
	return nil
}

func round_distract(this js.Value, arguments []js.Value) any {
	receive(arguments[0], quiver[:10])
	slot := int(quiver[0])
	if slot < 0 || slot >= len(flying) || flying[slot] == nil {
		return false
	}
	return flying[slot].Distract(vec(quiver, 1), round.Target{Position: vec(quiver, 4), Velocity: vec(quiver, 7)})
}

func vec(words []float64, at int) flight.Vec3 {
	return flight.Vec3{X: words[at], Y: words[at+1], Z: words[at+2]}
}

func round_launch(this js.Value, arguments []js.Value) any {
	receive(arguments[0], quiver[:16])
	slot := int(quiver[0])
	if slot < 0 || slot >= len(flying) {
		return "slot"
	}
	var estimate *round.Target
	if quiver[7] < 0.5 {
		estimate = &round.Target{Position: vec(quiver, 8), Velocity: vec(quiver, 11)}
	}
	environment, clock := weather()
	m := round.New(vec(quiver, 1), vec(quiver, 4), estimate, environment, clock)
	if quiver[14] < 0.5 {
		m.Loft = false
	}
	m.Boresight = quiver[15] > 0.5 && estimate == nil
	flying[slot] = m
	return nil
}

func round_step(this js.Value, arguments []js.Value) any {
	receive(arguments[0], quiver[:17])
	slot := int(quiver[0])
	if slot < 0 || slot >= len(flying) || flying[slot] == nil {
		return "slot"
	}
	m := flying[slot]
	var support, truth *round.Target
	if quiver[2] > 0.5 {
		support = &round.Target{Position: vec(quiver, 3), Velocity: vec(quiver, 6)}
	}
	if quiver[9] > 0.5 {
		truth = &round.Target{Position: vec(quiver, 10), Velocity: vec(quiver, 13)}
	}
	m.Beacon = quiver[16] > 0.5 && truth != nil
	alive, fired, burst := m.Advance(quiver[1], support, truth)
	out := quiver[:21]
	out[0] = 0
	if alive {
		out[0] = 1
	}
	out[1] = float64(m.Phase)
	out[2], out[3], out[4] = m.Position.X, m.Position.Y, m.Position.Z
	out[5], out[6], out[7] = m.Velocity.X, m.Velocity.Y, m.Velocity.Z
	out[8] = m.Range()
	out[9] = m.Stale
	out[10] = m.Time
	out[11] = m.Life
	out[12] = 0
	if fired {
		out[12] = 1
		// The burst point: where the round actually passed the target within
		// the slice, which is the blast's origin — not the frame's sampled
		// position, which at Mach 2.5 is tens of metres away.
		out[2], out[3], out[4] = burst.X, burst.Y, burst.Z
		out[15], out[16], out[17] = m.Struck.X, m.Struck.Y, m.Struck.Z
	} else {
		out[15], out[16], out[17] = 0, 0, 0
	}
	out[13] = m.Mach()
	out[14] = m.Least
	out[18] = 0
	if m.Fuel > 0 {
		out[18] = 1
	}
	out[19] = 0
	if m.Searching() {
		out[19] = 1
	}
	out[20] = float64(m.Cause())
	send(out, arguments[1])
	return nil
}

func round_ladder(this js.Value, arguments []js.Value) any {
	receive(arguments[0], quiver[:13])
	environment, clock := weather()
	if quiver[12] > 0.5 {
		environment, clock = flight.Environment{Frame: theatre}, 0
	}
	zone := round.Ladder(
		round.Target{Position: vec(quiver, 0), Velocity: vec(quiver, 3)},
		round.Target{Position: vec(quiver, 6), Velocity: vec(quiver, 9)},
		environment, clock,
	)
	out := quiver[:5]
	out[0], out[1], out[2], out[3], out[4] = zone.Aero, zone.Max, zone.Escape, zone.Minimum, zone.Active
	send(out, arguments[1])
	return nil
}

func round_predict(this js.Value, arguments []js.Value) any {
	receive(arguments[0], quiver[:13])
	environment, clock := weather()
	// Predict flies a time outside the battery's life from its nearer end, so
	// the launch is dated from the time it flies: dated from the time asked,
	// the round would be forecast in another moment's gusts. A time that is
	// not a number, or is infinite, Predict forecasts nothing for.
	time := quiver[6]
	if !math.IsNaN(time) && !math.IsInf(time, 0) {
		time = math.Min(math.Max(time, 0), round.Battery)
	}
	forecast := round.Predict(vec(quiver, 0), vec(quiver, 3), time, round.Target{Position: vec(quiver, 7), Velocity: vec(quiver, 10)}, environment, clock-time)
	out := quiver[:2]
	out[0], out[1] = forecast.Active, forecast.Impact
	send(out, arguments[1])
	return nil
}

func heater_ladder(this js.Value, arguments []js.Value) any {
	receive(arguments[0], quiver[:16])
	environment, clock := weather()
	zone := air.Heat(
		round.Target{Position: vec(quiver, 0), Velocity: vec(quiver, 3)},
		round.Target{Position: vec(quiver, 6), Velocity: vec(quiver, 9)},
		vec(quiver, 12), quiver[15], environment, clock,
	)
	out := quiver[:5]
	out[0], out[1], out[2], out[3], out[4] = zone.Aero, zone.Max, zone.Escape, zone.Minimum, zone.Active
	send(out, arguments[1])
	return nil
}

func round_drop(this js.Value, arguments []js.Value) any {
	receive(arguments[0], quiver[:1])
	if slot := int(quiver[0]); slot >= 0 && slot < len(flying) {
		flying[slot] = nil
	}
	return nil
}

// weather is the air the weapons fly through, the pilot's own - the mission's
// wind, and in a match the server's - in the client's frame, with the clock
// it blows on; still air before a mission.
func weather() (flight.Environment, float64) {
	if model == nil {
		return flight.Environment{Frame: theatre}, 0
	}
	return model.Environment, model.State.Time
}
