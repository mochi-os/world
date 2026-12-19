// Mochi world: Browser bandit boundary
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

//go:build js && wasm

// The SP joust opponent across the wasm boundary: the same air.Bandit harness
// the server flies for multiplayer bots. The client mirrors the player's state
// in, steps the bandit, and reads its encoded state back - one crossing per
// frame.

package main

import (
	"encoding/json"
	"syscall/js"

	"world/games/air"
	"world/games/air/flight"
)

var (
	bandit *air.Bandit
	mirror [flight.Size + 1]float64     // player state + a flags word (1 firing, 2 alive, 4 the jammer radiating)
	back   [flight.Size + extra]float64 // bandit state out, plus the instrument tail at the ownship's own indices: alpha, beta, nz, mach, cas, and the centre of mass (the three between and the rest after unused)
	shots  [8 * air.Stride]float64      // up to eight rounds in the air, air.Stride words each: position, velocity, shooter, phase, number, age
	handed [6]float64                   // what the bandit's AMRAAM launched this frame was handed of the player: position, velocity
)

func bandits() map[string]any {
	return map[string]any{
		"bandit_init":    guard(bandit_initialize),
		"bandit_place":   guard(bandit_place),
		"bandit_mirror":  guard(bandit_mirror),
		"bandit_menace":  guard(bandit_menace),
		"bandit_step":    guard(bandit_step),
		"bandit_aim":     guard(bandit_aim),
		"bandit_coast":   guard(bandit_coast),
		"bandit_mode":    guard(bandit_mode),
		"bandit_journal": guard(bandit_journal),
	}
}

// bandit_initialize builds the harness from a JSON payload: level, seed,
// sky (cloud preset), night, missiles, weapons, hold, air. Returns an error string, or "" on success.
func bandit_initialize(this js.Value, arguments []js.Value) any {
	payload := struct {
		Level    string
		Seed     uint64
		Sky      string
		Night    bool
		Missiles bool
		Weapons  string
		Hold     bool                // the joust's weapons hold: the brain fires nothing until the merge (false: the BVR start, free from spawn)
		Air      *flight.Environment // the player's own environment, so the bandit flies the same wind (absent: still air)
	}{}
	if err := json.Unmarshal([]byte(arguments[0].String()), &payload); err != nil {
		return err.Error()
	}
	bandit = air.NewBandit(payload.Level, payload.Seed, payload.Sky, payload.Night, payload.Missiles, payload.Weapons, 0, payload.Hold) // 0: the load a bot of its class carries, not the player's
	bandit.Reframe(theatre)                                                                                                             // the client's frame, which the positions it hands the bandit are in
	if payload.Air != nil {
		bandit.Air(*payload.Air)
	}
	bandit.Pace(pace)
	return ""
}

// bandit_place spawns the bandit from a JSON payload: position and velocity
// triples — attitude, engines, and the brain's fresh life derive in Go.
func bandit_place(this js.Value, arguments []js.Value) any {
	if bandit == nil {
		return "uninitialised"
	}
	payload := struct{ Position, Velocity [3]float64 }{}
	if err := json.Unmarshal([]byte(arguments[0].String()), &payload); err != nil {
		return err.Error()
	}
	bandit.Spawn(
		flight.Vec3{X: payload.Position[0], Y: payload.Position[1], Z: payload.Position[2]},
		flight.Vec3{X: payload.Velocity[0], Y: payload.Velocity[1], Z: payload.Velocity[2]})
	return ""
}

// bandit_mirror updates the player's reflection: flight.Size encoded state
// words plus one flags word (bit 1 firing, bit 2 alive, bit 3 the jammer
// radiating, bit 4 his radar's STT on the bandit, bit 5 his radar radiating).
func bandit_mirror(this js.Value, arguments []js.Value) any {
	if bandit == nil {
		return "uninitialised"
	}
	receive(arguments[0], mirror[:])
	flags := int(mirror[flight.Size])
	bandit.Mirror(mirror[:flight.Size], flags&1 != 0, flags&2 != 0, flags&8 != 0)
	bandit.Radiate(flags&4 != 0)
	bandit.Search(flags&16 != 0)
	return ""
}

// bandit_menace declares the missiles in the air: count missiles of
// air.Stride words each (position, velocity, shooter, phase, number, age).
func bandit_menace(this js.Value, arguments []js.Value) any {
	if bandit == nil {
		return "uninitialised"
	}
	count := arguments[1].Int()
	if count > 8 {
		count = 8
	}
	receive(arguments[0], shots[:count*air.Stride])
	bandit.Menace(shots[:count*air.Stride])
	return ""
}

// bandit_step advances one 60 Hz frame and writes the bandit's encoded state
// into the given buffer. Returns flags: bit 1 firing, bit 2 flare dropped.
// bandit_coast flies the DEAD bandit one frame and returns its state: no
// thinking, the levers held, and the caller's standing roll.
func bandit_coast(this js.Value, arguments []js.Value) any {
	if bandit == nil {
		return -1
	}
	if fleet[0].used {
		bandit.Wound(fleet[0].damage, fleet[0].condition)
	}
	bandit.Coast(arguments[0].Float())
	bandit.State().Encode(back[:flight.Size])
	back[flight.Size], back[flight.Size+1], back[flight.Size+2], back[flight.Size+3], back[flight.Size+4] = bandit.Instruments()
	center := bandit.Model().Center()
	back[flight.Size+8], back[flight.Size+9], back[flight.Size+10] = center.X, center.Y, center.Z
	send(back[:], arguments[1])
	return 0
}

func bandit_step(this js.Value, arguments []js.Value) any {
	if bandit == nil {
		return -1
	}
	if fleet[0].used {
		bandit.Wound(fleet[0].damage, fleet[0].condition) // hulk 0 IS the bandit: its damage authority feeds the brain and the flight model
	}
	if len(arguments) > 1 {
		bandit.Load(arguments[1].Int()) // the client's belt: the recoil follows the rounds it actually has
	}
	meet(enemy, bandit.Model()) // the pilot's wake, and its own once old enough, on the pilot's clock
	fire, flare, launch, heater, chaff := bandit.Step()
	lay(enemy, bandit.Model())
	bandit.State().Encode(back[:flight.Size])
	back[flight.Size], back[flight.Size+1], back[flight.Size+2], back[flight.Size+3], back[flight.Size+4] = bandit.Instruments()
	center := bandit.Model().Center()
	back[flight.Size+8], back[flight.Size+9], back[flight.Size+10] = center.X, center.Y, center.Z
	send(back[:], arguments[0])
	flags := 0
	if fire {
		flags |= 1
	}
	if flare {
		flags |= 2
	}
	if launch {
		flags |= 4 // an AMRAAM left the rail this frame: the client owns the round from here
	}
	if heater {
		flags |= 64 // a 9M left the rail: the client flies it, exactly as it flies the AMRAAM
	}
	if chaff {
		flags |= 128 // a chaff bloom (#43): the client stamps the target's chaff window for the player's AMRAAM, without a flare
	}
	flags |= bandit.Emitter() << 3 // bits 3-4: the radar state the player's RWR reads
	if bandit.Locked() {
		flags |= 32 // the STT holds the player, fed or on memory: what the recording says
	}
	if bandit.Fed() {
		flags |= 512 // the STT was fed this frame: datalink support for the client-flown round
	}
	if bandit.Free() {
		flags |= 256 // the joust's weapons are free: the brain saw the merge, and the client's hold opens with it
	}
	if bandit.Loud() {
		flags |= 1024 // its jammer radiates (#246): the pilot's radar strobes, his lock starves outside burnthrough, his AMRAAM homes on it
	}
	if bandit.Armed() {
		flags |= 2048 // its ECM knob at XMIT, for the recording
	}
	return flags
}

// bandit_aim writes what the AMRAAM the bandit launched in its last step was
// handed of the player (#266) - position and velocity, six words - into the
// given buffer, and returns 1; 0 when no round left that step with an
// estimate, a round sent with its seeker live and nothing to fly to; 2 when
// that round is a VISUAL shot after nothing, which hunts the circle about its
// boresight (#307) and is launched with round_launch's boresight word set.
// The buffer is written only for 1.
func bandit_aim(this js.Value, arguments []js.Value) any {
	if bandit == nil {
		return -1
	}
	target, ok := bandit.Aim()
	if !ok {
		if bandit.Hunting() {
			return 2
		}
		return 0
	}
	handed[0], handed[1], handed[2] = target.Position.X, target.Position.Y, target.Position.Z
	handed[3], handed[4], handed[5] = target.Velocity.X, target.Velocity.Y, target.Velocity.Z
	send(handed[:], arguments[0])
	return 1
}

// bandit_mode reports the brain's current doctrine state — the flight
// recorder's developer-only channel (#212). Empty when no brain is flying.
func bandit_mode(this js.Value, arguments []js.Value) any {
	if bandit == nil {
		return ""
	}
	return bandit.Mode()
}

// bandit_journal drains the brain's decision journal as JSON - what the
// arbiter weighed at each re-plan, the forecast errors that have come due, the
// bypasses that pre-empted it, and the g demand stack. Developer recordings
// only; the client never calls it otherwise. Empty when there is nothing.
func bandit_journal(this js.Value, arguments []js.Value) any {
	if bandit == nil {
		return ""
	}
	drained := bandit.Journal()
	if drained == nil {
		return ""
	}
	payload, err := json.Marshal(drained)
	if err != nil {
		return ""
	}
	return string(payload)
}
