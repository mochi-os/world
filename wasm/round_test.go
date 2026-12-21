// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

//go:build js && wasm

package main

import (
	"encoding/binary"
	"math"
	"syscall/js"
	"testing"

	"world/games/air/aircraft"
	"world/games/air/flight"
	"world/games/air/round"
)

// words is a Uint8Array holding the floats as the client's Float64Array does.
func words(floats []float64) js.Value {
	buffer := make([]byte, len(floats)*8)
	for i, f := range floats {
		binary.LittleEndian.PutUint64(buffer[i*8:], math.Float64bits(f))
	}
	view := js.Global().Get("Uint8Array").New(len(buffer))
	js.CopyBytesToJS(view, buffer)
	return view
}

// floats reads count floats back out of a Uint8Array an export wrote.
func floats(view js.Value, count int) []float64 {
	buffer := make([]byte, count*8)
	js.CopyBytesToGo(buffer, view)
	out := make([]float64, count)
	for i := range out {
		out[i] = math.Float64frombits(binary.LittleEndian.Uint64(buffer[i*8:]))
	}
	return out
}

// TestRoundPredict (#309): round_predict reads its words as the client lays
// them and answers the core's forecast for a round flown that long, the wind's
// clock carried back to its launch.
func TestRoundPredict(t *testing.T) {
	rounds()
	model = flight.New(aircraft.Get("fa18c"), flight.Environment{Frame: theatre, Seed: 7, Turbulence: 15, Wind: flight.Vec3{X: 25}}, flight.World{Sea: 3})
	model.State.Time = 300
	t.Cleanup(func() { model = nil })
	r := make([]float64, 13)
	r[1], r[3], r[6] = 8000, 900, 3
	r[7], r[8], r[10] = 30000, 8000, -250
	out := js.Global().Get("Uint8Array").New(2 * 8)
	if failed := round_predict(js.Undefined(), []js.Value{words(r), out}); failed != nil {
		t.Fatalf("round_predict: %v", failed)
	}
	got := floats(out, 2)
	environment, clock := weather()
	want := round.Predict(flight.Vec3{Y: 8000}, flight.Vec3{X: 900}, 3, round.Target{Position: flight.Vec3{X: 30000, Y: 8000}, Velocity: flight.Vec3{X: -250}}, environment, clock-3)
	if want.Active <= 0 || want.Impact <= want.Active {
		t.Fatalf("the core forecasts %+v for a round 30 km out, want a time to active and a later time to go", want)
	}
	if now := round.Predict(flight.Vec3{Y: 8000}, flight.Vec3{X: 900}, 3, round.Target{Position: flight.Vec3{X: 30000, Y: 8000}, Velocity: flight.Vec3{X: -250}}, environment, clock); now == want {
		t.Fatalf("the forecast reads %+v dated at launch or now: the gusts do not tell the moments apart", want)
	}
	if got[0] != want.Active || got[1] != want.Impact {
		t.Errorf("round_predict answers %v, the core %+v", got, want)
	}
}

// TestRoundPredictClampedMoment: a time before launch is flown from the
// launch, so its launch is dated from then too. Dated from the time asked, a
// round in gusts is forecast in another moment's air. (A time past the
// battery's life forecasts nothing, whenever it is dated.)
func TestRoundPredictClampedMoment(t *testing.T) {
	rounds()
	model = flight.New(aircraft.Get("fa18c"), flight.Environment{Frame: theatre, Seed: 7, Turbulence: 15, Wind: flight.Vec3{X: 25}}, flight.World{Sea: 3})
	model.State.Time = 300
	t.Cleanup(func() { model = nil })
	environment, clock := weather()
	track := round.Target{Position: flight.Vec3{X: 30000, Y: 8000}, Velocity: flight.Vec3{X: -250}}
	for _, c := range []struct {
		asked, flown float64
	}{{-40, 0}, {-90, 0}} {
		r := make([]float64, 13)
		r[1], r[3], r[6] = 8000, 900, c.asked
		r[7], r[8], r[10] = 30000, 8000, -250
		out := js.Global().Get("Uint8Array").New(2 * 8)
		if failed := round_predict(js.Undefined(), []js.Value{words(r), out}); failed != nil {
			t.Fatalf("round_predict: %v", failed)
		}
		got := floats(out, 2)
		want := round.Predict(flight.Vec3{Y: 8000}, flight.Vec3{X: 900}, c.flown, track, environment, clock-c.flown)
		stale := round.Predict(flight.Vec3{Y: 8000}, flight.Vec3{X: 900}, c.flown, track, environment, clock-c.asked)
		if want == stale {
			t.Fatalf("a time of %v forecasts %+v dated either way: the gusts do not tell the moments apart", c.asked, want)
		}
		if got[0] != want.Active || got[1] != want.Impact {
			t.Errorf("round_predict for a time of %v answers %v, want %+v, flown from %v and dated from it (dated from the time asked: %+v)", c.asked, got, want, c.flown, stale)
		}
	}
}

// TestRoundBoresight (#307): round_launch's word 15 marks a VISUAL shot after
// nothing, which hunts the circle about its boresight, and only a shot with no
// estimate; round_step's word 19 says whether it still hunts.
func TestRoundBoresight(t *testing.T) {
	rounds()
	launch := func(visual float64, boresight float64) {
		r := make([]float64, 17) // the client's round_input
		r[2], r[4], r[7], r[14], r[15] = 5000, 290, visual, 1, boresight
		r[8], r[9] = 30000, 5000
		if failed := round_launch(js.Undefined(), []js.Value{words(r)}); failed != nil {
			t.Fatalf("round_launch: %v", failed)
		}
	}
	for _, c := range []struct {
		name              string
		visual, boresight float64
		want              bool
	}{
		{"a VISUAL shot after nothing", 1, 1, true},
		{"a VISUAL shot after a jet in the circle", 1, 0, false},
		{"a shot on a trackfile, marked as after nothing", 0, 1, false},
	} {
		launch(c.visual, c.boresight)
		if flying[0].Boresight != c.want {
			t.Errorf("%s hunts its boresight: %v, want %v", c.name, flying[0].Boresight, c.want)
		}
	}

	// searching steps the hunting round once against a jet at the given
	// bearing right of its nose, 12 km off and flying at it, and reads word 19.
	launch(1, 1)
	searching := func(degrees float64) float64 {
		angle := degrees * math.Pi / 180
		r := make([]float64, 17)
		r[1], r[9] = 1.0/60, 1
		r[10], r[11], r[12] = flying[0].Position.X+12000*math.Cos(angle), 5000, flying[0].Position.Z+12000*math.Sin(angle)
		r[13], r[15] = -200*math.Cos(angle), -200*math.Sin(angle)
		out := js.Global().Get("Uint8Array").New(21 * 8)
		if failed := round_step(js.Undefined(), []js.Value{words(r), out}); failed != nil {
			t.Fatalf("round_step: %v", failed)
		}
		return floats(out, 21)[19]
	}
	if got := searching(20); got != 1 {
		t.Errorf("a hunting round with a jet 20° off its nose reads searching %v, want 1", got)
	}
	if got := searching(2); got != 0 {
		t.Errorf("a hunting round that took a jet 2° off its nose reads searching %v, want 0", got)
	}
}

// TestRoundCause (#345): round_step's word 20 says why the round went loose,
// round.Reasons numbered from 1, and 0 while it guides.
func TestRoundCause(t *testing.T) {
	rounds()
	r := make([]float64, 17) // the client's round_input
	r[2], r[4], r[8], r[9], r[14] = 5000, 290, 30000, 5000, 1
	if failed := round_launch(js.Undefined(), []js.Value{words(r)}); failed != nil {
		t.Fatalf("round_launch: %v", failed)
	}
	cause := func() float64 {
		step := make([]float64, 17)
		step[1] = 1.0 / 60
		out := js.Global().Get("Uint8Array").New(21 * 8)
		if failed := round_step(js.Undefined(), []js.Value{words(step), out}); failed != nil {
			t.Fatalf("round_step: %v", failed)
		}
		return floats(out, 21)[20]
	}
	if got := cause(); got != 0 {
		t.Errorf("a guiding round reads cause %v, want 0", got)
	}
	flying[0].Phase, flying[0].Reason = round.Loose, "gimbal"
	if got := cause(); got != 4 {
		t.Errorf("a round loose on the gimbal reads cause %v, want 4", got)
	}
}
