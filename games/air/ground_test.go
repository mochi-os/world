// Mochi world: Air's air-to-ground damage rules: tests
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package air

import (
	"math"
	"testing"

	"world/game"
	"world/games/air/battle"
	"world/games/air/flight"
)

// harmed reports whether anything has hurt the craft: its systems, its pilot,
// or the airframe gone altogether.
func harmed(a *craft) bool {
	if !a.alive || a.model == nil {
		return true
	}
	d := &a.model.State.Damage
	return d.Engine[0]+d.Engine[1] > 0 || d.Leak > 0 || total(d.Element) > 0 || a.condition.Killed
}

// struck reports whether any gun round has landed on the slot: a round can
// strike skin over no system, which leaves no damage to read but is a hit.
func struck(i *instance, slot int) bool {
	for _, event := range i.events {
		if event["kind"] == "hit" && event["slot"] == slot {
			return true
		}
	}
	return false
}

// course sets a craft flying a straight line at velocity from position, nose on
// its flight path.
func course(a *craft, position flight.Vec3, velocity flight.Vec3) {
	s := &a.model.State
	s.Position, s.Velocity, s.Attitude = position, velocity, flight.Look(velocity.Normalize())
}

// shoot fires the craft's gun for the given ticks through the server's own
// guns, the craft held on its line, and returns the tick it stopped on.
func shoot(i *instance, a *craft, ticks uint64) uint64 {
	dt := 1.0 / 60
	a.latest.Fire = true
	for tick := uint64(0); tick < ticks; tick++ {
		i.guns(dt, tick)
		i.fly(dt, tick)
		s := &a.model.State
		s.Position = s.Position.Add(s.Velocity.Scale(dt))
	}
	a.latest.Fire = false
	return ticks
}

// TestOwnRoundsStrikeTheirShooter: in a match open to air-to-ground a round
// clear of the gun strikes the jet that fired it; one still at the muzzle, or
// any round in a standard match, never does.
func TestOwnRoundsStrikeTheirShooter(t *testing.T) {
	for _, c := range []struct {
		name   string
		ground bool
		age    float64
		want   bool
	}{
		{"an air-to-ground match", true, 2, true},
		{"a round still at the muzzle", true, 0.5, false},
		{"a standard match", false, 2, false},
	} {
		i := build(t, "furball", map[string]any{"ground": c.ground}, 1)
		a := i.aircraft[0]
		course(a, flight.Vec3{Y: 3000}, flight.Vec3{X: 250})
		i.rounds = []battle.Round{{Position: flight.Vec3{X: 30, Y: 3000}, Velocity: flight.Vec3{X: -50}, Shooter: 0, Age: c.age, Span: battle.Long}}
		dt := 1.0 / 60
		for tick := uint64(0); tick < 20; tick++ {
			i.fly(dt, tick)
			a.model.State.Position = a.model.State.Position.Add(a.model.State.Velocity.Scale(dt))
		}
		if got := struck(i, 0); got != c.want {
			t.Errorf("%s: harmed %v, want %v", c.name, got, c.want)
		}
		if c.want && credit(a) != 0 {
			t.Errorf("%s: the damage was credited to %d, not the jet that fired", c.name, credit(a))
		}
	}

	// A bot hit by its own round has not wounded anyone: its brain's sign that
	// its gun is connecting stays unset.
	i := build(t, "furball", map[string]any{"ground": true}, 1)
	a := i.aircraft[0]
	a.brain = &brain{}
	course(a, flight.Vec3{Y: 3000}, flight.Vec3{X: 250})
	i.rounds = []battle.Round{{Position: flight.Vec3{X: 30, Y: 3000}, Velocity: flight.Vec3{X: -50}, Shooter: 0, Age: 2, Span: battle.Long}}
	for tick := uint64(1); tick < 20; tick++ {
		i.fly(1.0/60, tick)
		a.model.State.Position = a.model.State.Position.Add(a.model.State.Velocity.Scale(1.0 / 60))
	}
	if !struck(i, 0) {
		t.Fatal("the bot's own round never reached it")
	}
	if a.brain.struck != 0 {
		t.Errorf("a bot struck by its own round read it as wounding its target (tick %d)", a.brain.struck)
	}
}

// TestDiveIntoOwnRounds: the F11F Tiger's accident (1956), reproduced. A jet
// fires a burst in a 20 degree dive, then dives on at a speed a Hornet holds
// at full power and flies into its own slowing rounds. The jet is flown on a
// straight line to where its rounds will be, at the speed that takes it there
// as they arrive; four seconds of life, today's in a standard match, had
// ended every round long before.
func TestDiveIntoOwnRounds(t *testing.T) {
	const meet = 30.0 // s after the trigger
	i := build(t, "furball", map[string]any{"ground": true}, 1)
	a := i.aircraft[0]
	dive := flight.Vec3{X: math.Cos(20 * math.Pi / 180), Y: -math.Sin(20 * math.Pi / 180)}
	start := flight.Vec3{Y: 5000}
	course(a, start, dive.Scale(300))
	dt := 1.0 / 60
	fired := shoot(i, a, 6)
	if len(i.rounds) == 0 {
		t.Fatal("the gun fired nothing")
	}
	if i.rounds[0].Span != battle.Long {
		t.Fatalf("a round in an air-to-ground match lives %.0f s, want %.0f", i.rounds[0].Span, battle.Long)
	}
	// Where the first round will be when the jet meets it, flown as fly flies it.
	ahead := i.rounds[0]
	for tick := fired; float64(tick) < meet*60; tick++ {
		ahead.Feel(i.environment, float64(tick)/60)
		if battle.Fly(&ahead, dt) {
			t.Fatalf("the round ended %.1f s after the trigger, before the jet could meet it", float64(tick)/60)
		}
	}
	from := a.model.State.Position
	speed := ahead.Position.Subtract(from).Length() / (meet - float64(fired)/60)
	if speed > 340 {
		t.Fatalf("the dive needs %.0f m/s, faster than a Hornet holds", speed)
	}
	course(a, from, ahead.Position.Subtract(from).Normalize().Scale(speed))
	met := -1.0
	for tick := fired; float64(tick) < (meet+2)*60 && met < 0; tick++ {
		i.fly(dt, tick)
		if struck(i, 0) {
			met = float64(tick) / 60
		}
		a.model.State.Position = a.model.State.Position.Add(a.model.State.Velocity.Scale(dt))
	}
	if met < 0 {
		t.Fatalf("the jet dived through where its rounds were at %.0f m/s and nothing struck it", speed)
	}
	if credit(a) != 0 {
		t.Errorf("the damage was credited to %d, not the jet that fired", credit(a))
	}
	t.Logf("struck by its own rounds %.1f s after the trigger, diving at %.0f m/s", met, speed)
}

// TestOwnRoundsMissLevelFlightAndTurns: a jet that fires and then flies on
// level, or turns, never meets its own rounds, however long they live; and a
// round leaving the gun does not strike the jet it leaves.
func TestOwnRoundsMissLevelFlightAndTurns(t *testing.T) {
	for _, g := range []float64{0, 4} { // the turn's load: 0 flies straight on
		i := build(t, "furball", map[string]any{"ground": true}, 1)
		a := i.aircraft[0]
		course(a, flight.Vec3{Y: 3000}, flight.Vec3{X: 250})
		dt := 1.0 / 60
		fired := shoot(i, a, 30)
		if struck(i, 0) || harmed(a) {
			t.Fatalf("load %.0f g: the jet's own rounds struck it as they left the gun", g)
		}
		for tick := fired; tick < 60*45; tick++ {
			s := &a.model.State
			if g > 0 { // a level turn: the velocity swings about the vertical at the rate the load gives
				rate := 9.8 * g / s.Velocity.Length() * dt
				s.Velocity = flight.Vec3{
					X: s.Velocity.X*math.Cos(rate) - s.Velocity.Z*math.Sin(rate),
					Y: s.Velocity.Y,
					Z: s.Velocity.X*math.Sin(rate) + s.Velocity.Z*math.Cos(rate),
				}
				s.Attitude = flight.Look(s.Velocity.Normalize())
			}
			i.fly(dt, tick)
			s.Position = s.Position.Add(s.Velocity.Scale(dt))
		}
		if struck(i, 0) || harmed(a) {
			t.Errorf("load %.0f g: the jet met its own rounds", g)
		}
	}
}

// TestOwnWeaponKill: a jet killed by its own weapon is nobody's kill, with a
// cause of its own, in every mode; a teammate killed by it stays friendly
// fire; and the last to damage the jet decides who is credited.
func TestOwnWeaponKill(t *testing.T) {
	i := build(t, "furball", map[string]any{"ground": true}, 2)
	event := i.die(0, 0, "", -1)
	if event["cause"] != "self" || event["by"] != -1 {
		t.Errorf("free-for-all: the kill event reads cause %v by %v, want self by -1", event["cause"], event["by"])
	}
	if i.aircraft[0].kills != 0 {
		t.Errorf("free-for-all: a jet killed by its own weapon scored %d kills", i.aircraft[0].kills)
	}

	i = build(t, "teams", map[string]any{"ground": true}, 3)
	i.aircraft[0].team, i.aircraft[1].team, i.aircraft[2].team = "red", "red", "blue"
	i.die(0, 0, "", -1)
	if i.score["red"] != 0 || i.aircraft[0].kills != 0 {
		t.Errorf("teams: a jet killed by its own weapon scored the side %d and itself %d", i.score["red"], i.aircraft[0].kills)
	}
	event = i.die(1, 0, "", -1)
	if i.score["red"] != -1 || i.aircraft[0].kills != -1 || event["cause"] != nil {
		t.Errorf("teams: a teammate killed by your weapon scored the side %d and you %d, cause %v; want friendly fire, -1", i.score["red"], i.aircraft[0].kills, event["cause"])
	}

	// The last to damage the jet is credited: its own weapon then an enemy's
	// is the enemy's kill, an enemy's then its own is its own weapon's.
	i = build(t, "furball", map[string]any{"ground": true}, 2)
	a := i.aircraft[0]
	a.wounded(0)
	a.wounded(1)
	if event := i.die(0, credit(a), "", -1); event["by"] != 1 || event["cause"] != nil {
		t.Errorf("an enemy finishing a self-damaged jet: by %v cause %v, want the enemy's kill", event["by"], event["cause"])
	}
	i = build(t, "furball", map[string]any{"ground": true}, 2)
	a = i.aircraft[0]
	a.wounded(1)
	a.wounded(0)
	if event := i.die(0, credit(a), "", -1); event["by"] != -1 || event["cause"] != "self" {
		t.Errorf("a jet finishing itself after an enemy's hit: by %v cause %v, want its own weapon", event["by"], event["cause"])
	}

	// A joust decided by a jet's own weapon is the other player's.
	i = build(t, "joust", map[string]any{"ground": true}, 2)
	i.die(0, 0, "", -1)
	if i.decided == nil || i.decided.winner != 1 {
		t.Errorf("a joust lost to a jet's own weapon was decided %+v, want the other player the winner", i.decided)
	}
}

// burst flies a heater at the target from astern, the wingman holding station
// beside it, and reports what the burst did to the wingman and the target.
func burst(t *testing.T, ground bool, beside float64) (wing *craft, target *craft) {
	t.Helper()
	i := build(t, "furball", map[string]any{"ground": ground, "missiles": true}, 3)
	shooter, target, wing := i.aircraft[0], i.aircraft[1], i.aircraft[2]
	course(target, flight.Vec3{X: 1500, Y: 3000}, flight.Vec3{X: 250})
	course(wing, flight.Vec3{X: 1500, Y: 3000, Z: beside}, flight.Vec3{X: 250})
	course(shooter, flight.Vec3{Y: 3000}, flight.Vec3{X: 250})
	i.launched++
	sight, _ := i.bearing(shooter.model.State.Position, target.model.State.Position)
	i.flying = append(i.flying, &missile{shooter: 0, target: 1, position: shooter.model.State.Position,
		life: missile_life, velocity: flight.Vec3{X: 280}, burn: missile_boost, sight: sight, number: i.launched})
	dt := 1.0 / 60
	for tick := 0; tick < 60*12 && len(i.flying) > 0; tick++ {
		for _, c := range []*craft{target, wing} {
			if c.alive && c.model != nil {
				c.model.State.Position = c.model.State.Position.Add(c.model.State.Velocity.Scale(dt))
			}
		}
		i.pursue(dt, uint64(tick))
	}
	if len(i.flying) > 0 {
		t.Fatal("the heater never fused")
	}
	return wing, target
}

// TestBurstReachesJetsNearIt: in a match open to air-to-ground a heater's
// burst hurts a wingman close beside its target, credited to the shooter, and
// none beyond the fragments' reach; in a standard match it hurts the target
// alone, and the target takes exactly the same burst either way.
func TestBurstReachesJetsNearIt(t *testing.T) {
	wing, struck := burst(t, true, 9)
	if !harmed(wing) {
		t.Error("a wingman 9 m beside the target took nothing from the burst")
	} else if credit(wing) != 0 {
		t.Errorf("the wingman's wounds were credited to %d, not the shooter", credit(wing))
	}
	far, _ := burst(t, true, 60)
	if harmed(far) || credit(far) != -1 {
		t.Errorf("a jet 60 m from the burst was harmed (%v) or credited (%d)", harmed(far), credit(far))
	}
	standard, alone := burst(t, false, 9)
	if harmed(standard) {
		t.Error("in a standard match the burst hurt a jet that was not its target")
	}
	if struck.alive != alone.alive || struck.model != nil && alone.model != nil && struck.model.State.Damage.Leak != alone.model.State.Damage.Leak {
		t.Error("the target took a different burst in an air-to-ground match")
	}
}

// TestRadarBurstReachesJetsNearIt: the AIM-120's burst reaches a wingman
// beside its target too, through the radar round's own fuse.
func TestRadarBurstReachesJetsNearIt(t *testing.T) {
	for _, ground := range []bool{true, false} {
		i := build(t, "furball", map[string]any{"ground": ground, "missiles": true}, 3)
		for slot := 0; slot < 3; slot++ {
			a := i.aircraft[slot]
			a.loadout = stores_grant(map[string]any{"4": map[string]any{"fixture": "rail", "stores": []any{"120c"}}}, "open")
			a.arm(load("open", true))
			a.flared, a.clouded = 1e9, 1e9
		}
		shooter, target, wing := i.aircraft[0], i.aircraft[1], i.aircraft[2]
		shooter.model.State = flight.Level(shooter.model, flight.Vec3{Y: 7000}, flight.Vec3{X: 1}, 260, 2500)
		target.model.State = flight.Level(target.model, flight.Vec3{X: 12000, Y: 7000}, flight.Vec3{X: -1}, 260, 2500)
		wing.model.State = flight.Level(wing.model, flight.Vec3{X: 12000, Y: 7000, Z: 9}, flight.Vec3{X: -1}, 260, 2500)
		shooter.emitter, shooter.lock = 2, 1
		if !i.fox3(0, shooter, false) {
			t.Fatal("a locked shooter could not launch")
		}
		for step := 0; step < 60*60 && len(i.flying) > 0; step++ {
			i.pursue(1.0/60, uint64(step))
			for _, c := range []*craft{target, wing} {
				if c.alive && c.model != nil {
					c.model.State.Position = c.model.State.Position.Add(c.model.State.Velocity.Scale(1.0 / 60))
				}
			}
		}
		if target.alive {
			t.Fatalf("ground %v: the AIM-120 never reached its target", ground)
		}
		if harmed(wing) != ground {
			t.Errorf("ground %v: the wingman beside the target harmed %v", ground, harmed(wing))
		}
	}
}

// TestBurstStrikesItsShooter: a jet close to its own missile's burst takes it,
// and dies by its own weapon.
func TestBurstStrikesItsShooter(t *testing.T) {
	i := build(t, "furball", map[string]any{"ground": true}, 2)
	a := i.aircraft[0]
	course(a, flight.Vec3{Y: 3000}, flight.Vec3{X: 250})
	i.splash(battle.Heater, flight.Vec3{X: 2, Y: 3000}, flight.Vec3{X: 600}, 0, 1, 1)
	if !harmed(a) {
		t.Fatal("a burst 2 m from the jet that fired it left it untouched")
	}
	if a.alive {
		t.Fatal("a burst inside the warhead's certain radius left its shooter alive")
	}
	for _, event := range i.events {
		if event["kind"] == "kill" && event["slot"] == 0 {
			if event["cause"] != "self" || event["by"] != -1 {
				t.Errorf("the shooter's death reads cause %v by %v, want its own weapon", event["cause"], event["by"])
			}
			return
		}
	}
	t.Error("no kill event for the shooter")
}

// below is a point on the sea under slot 0's jet, its local up, and a level east
// there.
func below(i *instance) (flight.Vec3, flight.Vec3, flight.Vec3) {
	frame := i.environment.Theatre()
	place := frame.Place(i.aircraft[0].model.State.Position)
	place.Altitude = 0
	point := frame.Position(place)
	_, level := frame.Survey(point)
	return point, frame.Up(point), flight.Between(level, frame).Vector(flight.Vec3{X: 1})
}

// plant holds a craft still at a point.
func plant(a *craft, at flight.Vec3) {
	a.model.State.Position, a.model.State.Velocity, a.model.State.Omega = at, flight.Vec3{}, flight.Vec3{}
}

// exhaust spreads the match's bursts until they are spent.
func exhaust(t *testing.T, i *instance) {
	t.Helper()
	for tick := 0; tick < 60*12 && len(i.clouds) > 0; tick++ {
		i.spread(1.0 / 60)
	}
	if len(i.clouds) > 0 {
		t.Fatal("a burst never spent itself")
	}
}

// killed is the kill event of a slot, or nil.
func killed(i *instance, slot int) map[string]any {
	for _, event := range i.events {
		if event["kind"] == "kill" && event["slot"] == slot {
			return event
		}
	}
	return nil
}

// TestBombBurstReachesJets: a bomb's burst on the sea kills a jet inside
// its blast and wounds one in its side spray, each credited to the jet that let
// it go, and leaves alone one far beyond its fragments and the jet itself, high
// above.
func TestBombBurstReachesJets(t *testing.T) {
	i := build(t, "furball", map[string]any{"ground": true}, 4)
	point, up, east := below(i)
	nose := east.Scale(0.5).Subtract(up.Scale(math.Sqrt(0.75))) // a 60 degree dive eastward
	plant(i.aircraft[0], point.Add(up.Scale(3000)))
	plant(i.aircraft[1], point.Add(up.Scale(13)))
	plant(i.aircraft[2], point.Add(east.Scale(35)).Add(up.Scale(12)))
	plant(i.aircraft[3], point.Add(east.Scale(2000)).Add(up.Scale(30)))
	i.clouds = append(i.clouds, battle.Cloud{Point: point, Axis: nose, Up: up, Surface: true, Density: 1.225, Store: "blu111", Shooter: 0, Number: 1})
	exhaust(t, i)
	if kill := killed(i, 1); i.aircraft[1].alive || kill == nil || kill["by"] != 0 {
		t.Errorf("a jet 13 m over the burst: alive %v, kill %v", i.aircraft[1].alive, kill)
	}
	if wing := i.aircraft[2]; !harmed(wing) || credit(wing) != 0 || !struck(i, 2) {
		t.Errorf("a jet 37 m off in the side spray: harmed %v, credited to %d, struck %v", harmed(wing), credit(wing), struck(i, 2))
	}
	if far := i.aircraft[3]; harmed(far) || credit(far) != -1 {
		t.Errorf("a jet 2 km away: harmed %v, credited to %d", harmed(far), credit(far))
	}
	if harmed(i.aircraft[0]) {
		t.Error("the bomber 3 km above its burst was harmed")
	}
}

// TestBombBurstStrikesItsBomber: a jet over its own bomb's burst takes it on
// the match's next tick and dies by its own weapon, unless it is a human under
// the invulnerability cheat.
func TestBombBurstStrikesItsBomber(t *testing.T) {
	for _, invulnerable := range []bool{false, true} {
		i, a := bomber(t, map[string]any{"ground": true, "weapons": "open"}, 10, 150)
		i.cheat.invulnerable = invulnerable
		point, up, _ := below(i)
		i.clouds = append(i.clouds, battle.Cloud{Point: point, Axis: up.Scale(-1), Up: up, Surface: true, Density: 1.225, Store: "blu111", Shooter: 0, Number: 1})
		i.Step(2, map[int][]game.Input{0: {{Sequence: 2, Data: map[string]any{"throttle": 0.8}}}})
		if a.alive != invulnerable {
			t.Errorf("invulnerable %v: alive %v after the tick its blast went out", invulnerable, a.alive)
		}
		exhaust(t, i)
		if invulnerable {
			if harmed(a) {
				t.Error("the burst harmed a human under the invulnerability cheat")
			}
			continue
		}
		if kill := killed(i, 0); a.alive || kill == nil || kill["cause"] != "self" || kill["by"] != -1 {
			t.Errorf("a jet 10 m over its own bomb's burst: alive %v, kill %v", a.alive, kill)
		}
	}
}

// TestBombProximity: a release fuzed EFUZ VT, "proximity" on the wire, falls
// with its own DSU-33's height on its fuze, the match's seed and its number's,
// and bursts in the air that far over the sea, and everyone is told of a burst
// aloft, which leaves no surface burst.
func TestBombProximity(t *testing.T) {
	i, a := bomber(t, map[string]any{"ground": true, "weapons": "open"}, 3000, 250)
	released(i, 1, map[string]any{"stations": []any{3.0}, "mechanical": "nose", "electronic": "proximity"})
	i.Events()
	height := battle.Sensed(a.model.Environment.Seed, 1)
	if len(i.bombs) != 1 || i.bombs[0].Fuze != (battle.Fuze{Live: true, Arm: battle.Arming, Height: height}) {
		t.Fatalf("released %d bombs, fuzed %+v, want its sensor's %.3f m", len(i.bombs), i.bombs, height)
	}
	var bursts []map[string]any
	for tick := 0; tick < 60*60 && len(bursts) == 0; tick++ {
		i.plunge(1.0 / 60)
		bursts = kinds(i, "burst")
	}
	if len(bursts) != 1 || bursts[0]["dud"] != false || bursts[0]["aloft"] != true || len(i.clouds) != 1 || i.clouds[0].Surface {
		t.Fatalf("bursts %v, clouds %+v", bursts, i.clouds)
	}
	p := bursts[0]["position"].([]float64)
	if altitude := i.environment.Theatre().Altitude(flight.Vec3{X: p[0], Y: p[1], Z: p[2]}); math.Abs(altitude-height) > 0.05 {
		t.Errorf("burst %.3f m over the sea, want %.3f m", altitude, height)
	}
}

// TestBombSmashesJets: a bomb that falls onto a jet smashes it, credited to the
// bomber, and an armed one bursts on it there in the air, its blast finishing
// it; one not yet armed falls dead, and a human under the invulnerability
// cheat lets it through. A bomb never strikes the jet that let it go before it
// is battle.Away from it.
func TestBombSmashesJets(t *testing.T) {
	for _, c := range []struct{ armed, invulnerable bool }{{false, false}, {true, false}, {true, true}} {
		armed := c.armed
		i, a := bomber(t, map[string]any{"ground": true, "weapons": "open"}, 3000, 250)
		if _, err := i.Join(game.Player{Name: "target", Slot: 1}); err != nil {
			t.Fatal(err)
		}
		i.cheat.invulnerable = c.invulnerable
		released(i, 1, map[string]any{"stations": []any{3.0}, "electronic": "instant"})
		i.Events()
		if len(i.bombs) != 1 {
			t.Fatalf("%d bombs released", len(i.bombs))
		}
		b := &i.bombs[0]
		if armed {
			b.Age = battle.Arming + 1
		}
		_, up, _ := below(i)
		plant(a, a.model.State.Position.Add(up.Scale(1000)))
		target := i.aircraft[1]
		plant(target, b.Position.Add(b.Velocity.Scale(0.5/60))) // half a tick along its fall
		i.plunge(1.0 / 60)
		if c.invulnerable {
			if harmed(target) || b.Met {
				t.Error("a bomb struck a human under the invulnerability cheat")
			}
			continue
		}
		if !harmed(target) || credit(target) != 0 || !struck(i, 1) || !b.Met || !b.Aloft {
			t.Fatalf("armed %v: a bomb falling onto a jet: harmed %v, credited %d, struck %v, met %v aloft %v", armed, harmed(target), credit(target), struck(i, 1), b.Met, b.Aloft)
		}
		i.Events()
		i.plunge(1.0 / 60)
		bursts := kinds(i, "burst")
		if len(bursts) != 1 || bursts[0]["dud"] == armed || bursts[0]["aloft"] != true || len(i.clouds) != map[bool]int{false: 0, true: 1}[armed] {
			t.Fatalf("armed %v: bursts %v, clouds %d", armed, bursts, len(i.clouds))
		}
		if armed {
			if i.clouds[0].Surface {
				t.Error("a bomb that burst on a jet in the air left a surface burst")
			}
			exhaust(t, i)
			if kill := killed(i, 1); target.alive || kill == nil || kill["by"] != 0 {
				t.Errorf("the jet the bomb burst on: alive %v, kill %v", target.alive, kill)
			}
		}
	}

	// The bomber held still across its bomb's next step, which runs through
	// its fuselage: that counts only once the bomb is battle.Away from it.
	for _, away := range []bool{false, true} {
		i, a := bomber(t, map[string]any{"ground": true, "weapons": "open"}, 3000, 250)
		released(i, 1, map[string]any{"stations": []any{3.0}, "electronic": "instant"})
		i.Events()
		b := &i.bombs[0]
		if away {
			b.Age = battle.Away
		}
		plant(a, b.Position.Add(b.Velocity.Scale(0.5/60)))
		i.plunge(1.0 / 60)
		if struck(i, 0) != away || b.Met != away {
			t.Errorf("away %v: the bomb struck the jet that let it go %v", away, struck(i, 0))
		}
	}
}

// TestReframeCarriesBombs: a bomb falling and a burst spreading move with the
// session into another frame.
func TestReframeCarriesBombs(t *testing.T) {
	i, _ := bomber(t, map[string]any{"ground": true, "weapons": "open"}, 3000, 250)
	released(i, 1, map[string]any{"stations": []any{3.0}, "electronic": "instant"})
	point, up, east := below(i)
	i.clouds = append(i.clouds, battle.Cloud{Point: point, Axis: east, Up: up, Store: "blu111"})
	old := i.environment.Theatre()
	position, velocity := i.bombs[0].Position, i.bombs[0].Velocity
	moved := flight.Tangent(0.4, -3.1)
	i.reframe(moved)
	r := flight.Between(old, moved)
	for _, c := range []struct {
		name      string
		got, want flight.Vec3
	}{
		{"the bomb's position", i.bombs[0].Position, r.Point(position)},
		{"the bomb's velocity", i.bombs[0].Velocity, r.Vector(velocity)},
		{"the burst's point", i.clouds[0].Point, r.Point(point)},
		{"the burst's axis", i.clouds[0].Axis, r.Vector(east)},
		{"the burst's up", i.clouds[0].Up, r.Vector(up)},
	} {
		if c.got.Subtract(c.want).Length() > 1e-6 {
			t.Errorf("%s %v, want %v", c.name, c.got, c.want)
		}
	}
}

// TestBombFragsItsBomber: a jet that releases a low-drag bomb level and
// low flies on over its burst inside its fragments' reach and is now and then
// struck by them; released high enough, it is clear of them.
func TestBombFragsItsBomber(t *testing.T) {
	release := map[string]any{"stations": []any{3.0}, "electronic": "instant"}
	if low, high := fragged(t, strike(), 160, release), fragged(t, strike(), 400, release); low == 0 || high != 0 {
		t.Errorf("strikes on the bomber from its own bomb in twenty level releases at 250 m/s: from 160 m %d, from 400 m %d", low, high)
	}
}

// TestRetardedBombSparesItsBomber: the BSU-86's retarding tail is for releases
// low and level, where a low-drag bomb frags its bomber: released retarded
// from 160 m it falls so far behind that the jet is clear of its fragments
// when it bursts, where the same bomb released free strikes it.
func TestRetardedBombSparesItsBomber(t *testing.T) {
	retarding := func() map[string]any { return map[string]any{"fixture": "pylon", "stores": []any{"bsu86"}} }
	stores := map[string]any{"3": retarding(), "7": retarding()}
	free := fragged(t, stores, 160, map[string]any{"stations": []any{3.0}, "electronic": "instant", "drag": "free"})
	retarded := fragged(t, stores, 160, map[string]any{"stations": []any{3.0}, "electronic": "instant", "drag": "retarded"})
	if free == 0 || retarded != 0 {
		t.Errorf("strikes on the bomber from its own BSU-86 in twenty level releases from 160 m at 250 m/s: released free %d, retarded %d", free, retarded)
	}
}

// fragged is how many fragments strike the bomber, flying on level at 250 m/s
// from a height, in twenty matches each releasing the bomb a request names.
func fragged(t *testing.T, stores map[string]any, height float64, request map[string]any) int {
	t.Helper()
	total := 0
	for seed := uint64(1); seed <= 20; seed++ {
		i, a := carrying(t, map[string]any{"ground": true, "weapons": "open"}, height, 250, stores)
		i.environment.Seed = seed
		released(i, 1, request)
		i.Events()
		if len(i.bombs) != 1 {
			t.Fatalf("%d bombs falling after the release %v, want 1", len(i.bombs), request)
		}
		dt := 1.0 / 60
		for tick := 0; tick < 60*40 && (len(i.bombs) > 0 || len(i.clouds) > 0); tick++ {
			a.model.State.Position = a.model.State.Position.Add(a.model.State.Velocity.Scale(dt))
			i.plunge(dt)
			i.spread(dt)
		}
		for _, e := range kinds(i, "hit") {
			if e["slot"] == 0 && e["by"] == 0 {
				total += e["count"].(int)
			}
		}
	}
	return total
}

// TestBombDigsCrater: a bomb bursting on a runway digs its crater into
// the match's world and every jet's copy of it, names it in its burst, and
// keeps it for a joiner's welcome; one bursting over the sea digs none.
func TestBombDigsCrater(t *testing.T) {
	i := build(t, "furball", map[string]any{"ground": true}, 2)
	field := i.chart.world.Fields[0]
	strip := field.Strips[0]
	charted := flight.Vec3{X: (strip.A.X + strip.B.X) / 2, Y: field.Height + 1, Z: (strip.A.Z + strip.B.Z) / 2}
	back := flight.Between(i.environment.Charted(), i.environment.Theatre())
	drop := func(at flight.Vec3) []map[string]any {
		down := i.environment.Theatre().Up(at).Scale(-40)
		i.bombs = append(i.bombs, battle.Bomb{Position: at, Velocity: down, Store: "blu111", Mass: 230, Area: 0.06, Number: uint64(len(i.craters) + 9), Up: down.Scale(-1.0 / 40), Fuze: battle.Fuze{Live: true}})
		var bursts []map[string]any
		for tick := 0; tick < 60*5 && len(bursts) == 0; tick++ {
			i.plunge(1.0 / 60)
			bursts = kinds(i, "burst")
		}
		return bursts
	}
	bursts := drop(back.Point(charted))
	if len(bursts) != 1 || bursts[0]["crater"] == nil {
		t.Fatalf("a burst on the runway: %v", bursts)
	}
	if len(i.chart.world.Craters) != 1 || len(i.craters) != 1 {
		t.Fatalf("the match holds %d craters, the welcome %d, want 1", len(i.chart.world.Craters), len(i.craters))
	}
	for slot, a := range i.aircraft {
		if len(a.model.World.Craters) != 1 {
			t.Errorf("slot %d's world holds %d craters, want 1", slot, len(a.model.World.Craters))
		}
	}
	sea, _, _ := below(i)
	if bursts := drop(sea.Add(i.environment.Theatre().Up(sea).Scale(1))); len(bursts) != 1 || bursts[0]["crater"] != nil || len(i.craters) != 1 {
		t.Fatalf("a burst at sea: %v, craters %d", bursts, len(i.craters))
	}
}
