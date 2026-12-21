// Mochi world: stores catalog and external fuel tests (#17)
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package flight

import (
	"math"
	"testing"
)

// mask returns the bits of named stores, failing the test on a typo.
func mask(t *testing.T, names ...string) uint64 {
	t.Helper()
	_, bits, refused := Fighter.Loading(names...)
	if refused != "" {
		t.Fatalf("no store named %q", refused)
	}
	return bits
}

// bare is the bare jet's attach mask: its default, the wingtip rounds.
func bare(t *testing.T) uint64 {
	t.Helper()
	return mask(t, Fighter.Default...)
}

// fitted fits a model with the bare jet's wingtip rounds and the named
// stores, and returns the mask that attaches them all.
func fitted(t *testing.T, m *Model, names ...string) uint64 {
	t.Helper()
	fitting, bits, refused := m.Airframe.Loading(append(append([]string(nil), m.Airframe.Default...), names...)...)
	if refused != "" {
		t.Fatalf("cannot fit %q", refused)
	}
	m.Fit(fitting)
	return bits
}

// TestCatalog: the wingtip rails stay points 0 and 1 (the count-to-mask
// mappings and the calibrated bot rely on those bits), the bare jet flies
// exactly their rounds, every point is named and stationed, every store
// weighs something, and each name resolves back to its point and store.
func TestCatalog(t *testing.T) {
	if p := Fighter.Points; p[0].Station != 1 || p[1].Station != 9 || p[0].Fixture || p[1].Fixture {
		t.Fatalf("wingtips moved off bits 0/1: stations %d and %d", p[0].Station, p[1].Station)
	}
	if got := bare(t); got != 0b11 {
		t.Fatalf("default mask %b — the bare jet must fly wingtips only", got)
	}
	for i := range Fighter.Points {
		if p := &Fighter.Points[i]; p.Name == "" || p.Station < 1 || p.Station > 9 {
			t.Fatalf("point %d (%q station %d) is unnamed or unstationed", i, p.Name, p.Station)
		}
	}
	for k := range Fighter.Stores {
		if s := &Fighter.Stores[k]; s.Name == "" || s.Mass <= 0 {
			t.Fatalf("store %d (%q) is unnamed or weighs nothing", k, s.Name)
		}
		for p := range Fighter.Points {
			if Fighter.Points[p].Fixture != Fighter.Stores[k].Fixture {
				continue
			}
			name := Fighter.Named(p, k)
			if point, store, ok := Fighter.Resolve(name); !ok || point != p || store != k {
				t.Fatalf("%q resolves to point %d store %d (%v), want %d and %d", name, point, store, ok, p, k)
			}
		}
	}
}

// TestCarriage: a store hangs where its point and its own offset put it, with
// its mass, fuel and warhead, the drag its point leaves showing (the cheeks
// half sunk in the fuselage), and the roll limit of a wing tank only - the
// values the catalogue carried row by row before it was split.
func TestCarriage(t *testing.T) {
	near := func(x, y float64) bool { return math.Abs(x-y) < 1e-9 }
	for _, c := range []struct {
		name    string
		station int
		at      Vec3
		mass    float64
		area    float64
		fuel    float64
		warhead float64
		roll    bool
	}{
		{"tank3", 3, Vec3{X: -0.2, Y: -1.25, Z: -2.24}, 158, 0.07, 1010, 0, true},
		{"tank7", 7, Vec3{X: -0.2, Y: -1.25, Z: 2.24}, 158, 0.07, 1010, 0, true},
		{"tank5", 5, Vec3{X: -0.6, Y: -1.45, Z: 0}, 158, 0.07, 1010, 0, false},
		{"120c4", 4, Vec3{X: 1.0, Y: -0.80, Z: -0.55}, 156, 0.04, 0, 22, false},
		{"9m3a", 3, Vec3{X: 0.0, Y: -1.05, Z: -2.39}, 86, 0.05, 0, 9.4, false},
		{"shoulder3b", 3, Vec3{X: 0.0, Y: -0.92, Z: -2.09}, 41, 0.01, 0, 0, false},
		// The BLU-111A/B: a wing pylon store that engages R-LIM, inert to a
		// hit until a carried bomb has its own damage.
		{"blu1112", 2, Vec3{X: 0.0, Y: -1.12, Z: -3.35}, 241, 0.03, 0, 0, true},
		{"blu1118", 8, Vec3{X: 0.0, Y: -1.12, Z: 3.35}, 241, 0.03, 0, 0, true},
		{"blu1113", 3, Vec3{X: 0.0, Y: -1.17, Z: -2.24}, 241, 0.03, 0, 0, true},
		// The BLU-110A/B: the larger round's axis 0.114 m under a round's.
		{"blu1102", 2, Vec3{X: 0.0, Y: -1.164, Z: -3.35}, 447, 0.05, 0, 0, true},
		{"blu1103", 3, Vec3{X: 0.0, Y: -1.214, Z: -2.24}, 447, 0.05, 0, 0, true},
		// The BLU-111A/B on its BSU-86A/B retarding fin: the BLU-111's place,
		// heavier by the fin.
		{"bsu862", 2, Vec3{X: 0.0, Y: -1.12, Z: -3.35}, 259, 0.035, 0, 0, true},
		// The GBU-38/B: the BLU-111's place, heavier by the JDAM kit.
		{"gbu383", 3, Vec3{X: 0.0, Y: -1.17, Z: -2.24}, 268, 0.035, 0, 0, true},
		// The GBU-12: the BLU-111's place, heavier by the Paveway II kit.
		{"gbu123", 3, Vec3{X: 0.0, Y: -1.17, Z: -2.24}, 275, 0.04, 0, 0, true},
		// The GBU-16 and GBU-10: the BLU-110's and BLU-117's places, heavier by
		// the Paveway II kit.
		{"gbu162", 2, Vec3{X: 0.0, Y: -1.164, Z: -3.35}, 495, 0.06, 0, 0, true},
		{"gbu107", 7, Vec3{X: 0.0, Y: -1.269, Z: 2.24}, 957, 0.1, 0, 0, true},
		// The GBU-32(V)2/B: the BLU-110's place, heavier by the JDAM kit.
		{"gbu322", 2, Vec3{X: 0.0, Y: -1.164, Z: -3.35}, 459, 0.055, 0, 0, true},
		// The BLU-117A/B: its axis 0.169 m under a round's.
		{"blu1172", 2, Vec3{X: 0.0, Y: -1.219, Z: -3.35}, 894, 0.09, 0, 0, true},
		// The GBU-31(V)2/B: the BLU-117's place, heavier by the JDAM kit.
		{"gbu317", 7, Vec3{X: 0.0, Y: -1.269, Z: 2.24}, 924, 0.095, 0, 0, true},
		{"blu1177", 7, Vec3{X: 0.0, Y: -1.269, Z: 2.24}, 894, 0.09, 0, 0, true},
	} {
		point, store, ok := Fighter.Resolve(c.name)
		if !ok {
			t.Fatalf("no %s in the catalogue", c.name)
		}
		got := Fighter.Carriage(point, store)
		at := got.Position.Subtract(c.at)
		if got.Station != c.station || at.Length() > 1e-9 || got.Mass != c.mass || !near(got.Area, c.area) || got.Fuel != c.fuel || got.Warhead != c.warhead || got.Roll != c.roll {
			t.Errorf("%s hangs as %+v, want station %d at %+v, %v kg, %v m², %v kg of fuel, %v kg of explosive, roll limit %v", c.name, got, c.station, c.at, c.mass, c.area, c.fuel, c.warhead, c.roll)
		}
	}
}

// TestFit: a model carries what it is fitted with - a store on a point of
// the other class leaves the point empty, a bit for an empty point does not
// attach, a point whose store changes while attached departs (a full tank
// leaving with its fuel), and refitting the same stores leaves the mask.
func TestFit(t *testing.T) {
	m := New(Fighter, Environment{Frame: scene, Chart: scene, Seed: 1}, World{Sea: 0})
	if got := m.Attached(); got != 0b11 {
		t.Fatalf("a new model attached %b, want its default's wingtips", got)
	}
	tank, _, _ := Fighter.Resolve("tank3")
	_, pylon, _ := Fighter.Resolve("pylon3")
	fitting := m.Fitted()
	fitting[tank] = pylon // a fixture on a store point
	m.Fit(fitting)
	if m.Fitted()[tank] != -1 {
		t.Fatalf("a pylon fitted to a store point: %v", m.Fitted())
	}
	m.Stores(0b11 | 1<<uint(tank))
	if m.Attached() != 0b11 {
		t.Fatalf("the empty point's bit attached: %b", m.Attached())
	}
	all := fitted(t, m, "pylon3", "tank3")
	m.Stores(all)
	if m.State.External.Wing != 1010 {
		t.Fatalf("the fitted tank filled %v, want 1010", m.State.External)
	}
	m.Fit(m.Fitted())
	if m.Attached() != all || m.State.External.Wing != 1010 {
		t.Fatalf("refitting the same stores changed the mask to %b and the fuel to %v", m.Attached(), m.State.External)
	}
	fitting = m.Fitted()
	_, round, _ := Fighter.Resolve("120c3")
	fitting[tank] = round
	m.Fit(fitting)
	if m.Attached() != all&^(1<<uint(tank)) || m.State.External.Total() != 0 {
		t.Fatalf("refitting the tank's point left the mask %b and the fuel %v: the tank must depart with its fuel", m.Attached(), m.State.External)
	}
	if _, _, refused := Fighter.Loading("pylon3", "twin3"); refused != "twin3" {
		t.Fatalf("a twin on the point a pylon holds: refused %q, want twin3", refused)
	}
	if _, _, refused := Fighter.Loading("pylon3", "bomb3"); refused != "bomb3" {
		t.Fatalf("a store the airframe has not got: refused %q, want bomb3", refused)
	}
}

// TestTankFill: attaching a tank fills it (External rises by its capacity),
// detaching clamps to the remaining capacity, and re-asserting an unchanged
// mask changes nothing.
func TestTankFill(t *testing.T) {
	m := New(Fighter, Environment{Frame: scene, Chart: scene, Seed: 1}, World{Sea: 0})
	if m.State.External.Total() != 0 {
		t.Fatalf("bare jet spawned with %f kg external", m.State.External.Total())
	}
	all := fitted(t, m, "pylon3", "tank3", "pylon7", "tank7", "centreline5", "tank5")
	both := all &^ mask(t, "centreline5", "tank5")
	m.Stores(both)
	if m.State.External != (Tanks{Wing: 2020}) {
		t.Fatalf("two wing tanks filled to %+v, want 2020 kg in the wing group", m.State.External)
	}
	m.Stores(both) // idempotent re-assert
	if m.State.External != (Tanks{Wing: 2020}) {
		t.Fatalf("re-assert changed external to %+v", m.State.External)
	}
	m.Stores(all) // the centreline tank is the CTR group's
	if m.State.External != (Tanks{Wing: 2020, Centre: 1010}) {
		t.Fatalf("centreline tank filled to %+v, want 1010 kg in the centre group", m.State.External)
	}
	m.Stores(bare(t) | mask(t, "pylon3", "tank3")) // starboard and centreline tanks depart
	if m.State.External != (Tanks{Wing: 1010}) {
		t.Fatalf("one tank remaining holds %+v, want the 1010 wing clamp", m.State.External)
	}
	m.Stores(bare(t))
	if m.State.External.Total() != 0 {
		t.Fatalf("no tanks but %f kg external", m.State.External.Total())
	}
}

// TestBurnOrder: the external fuel transfers into the internal tanks ahead of
// them, so internal holds level; internal only falls once the externals are
// dry.
func TestBurnOrder(t *testing.T) {
	m := New(Fighter, Environment{Frame: scene, Chart: scene, Seed: 1}, World{Sea: 0})
	m.Stores(fitted(t, m, "centreline5", "tank5"))
	m.State = Level(m, Vec3{Y: 2000}, Vec3{X: 1}, 200, Fighter.Mass.Fuel) // internal full: the transfer only keeps it there
	m.State.External = Tanks{Centre: 5}                                   // nearly dry, so the crossover happens inside the test
	internal := m.State.Fuel
	in := Inputs{Throttle: 1}
	for tick := 0; tick < 240*10 && m.State.External.Total() > 0; tick++ {
		m.Step(in)
		if m.State.External.Total() > 0 && m.State.Fuel < internal-1e-9 {
			t.Fatalf("internal fell %.6f kg while external fuel remained", internal-m.State.Fuel)
		}
	}
	for tick := 0; tick < 240; tick++ {
		m.Step(in)
	}
	if m.State.Fuel >= internal {
		t.Fatalf("internal did not burn after the externals ran dry")
	}
}

// TestHeldFuel: INTR WING at INHIBIT holds the wing tanks' fuel out of the feed
// (NATOPS 2.2.3.3). The engines burn down to what is held and flame out with it
// aboard, still weighed; reheat does not light on it; and the feed tank the
// FUEL LO caution reads is short by it, so a STOPped external tank transfers.
func TestHeldFuel(t *testing.T) {
	const held = 500.0
	fly := func(hold float64) *Model {
		m := New(Fighter, Environment{Frame: scene, Chart: scene, Seed: 1}, World{Sea: 0})
		m.State = Level(m, Vec3{Y: 6000}, Vec3{X: 1}, 220, held+4)
		in := Inputs{Throttle: 1, Held: hold}
		for tick := 0; tick < 240*20; tick++ {
			m.Step(in)
			if m.State.Fuel < hold-1e-9 {
				t.Fatalf("the engines burned into the held fuel: %.3f kg of %.0f", m.State.Fuel, hold)
			}
		}
		return m
	}
	free, kept := fly(0), fly(held)
	if free.State.Fuel > held-10 {
		t.Fatalf("nothing held, twenty seconds at full power left %.1f kg of %.0f: the control burns nothing", free.State.Fuel, held+4)
	}
	if free.State.Engine[0].Spool < 0.9 {
		t.Fatalf("nothing held, the engine fell to %.2f with %.0f kg aboard", free.State.Engine[0].Spool, free.State.Fuel)
	}
	if math.Abs(kept.State.Fuel-held) > 1e-6 {
		t.Fatalf("holding %.0f kg left %.3f aboard: the engines must burn down to it and stop", held, kept.State.Fuel)
	}
	if kept.State.Engine[0].Spool > 0.2 || kept.State.Engine[1].Spool > 0.2 {
		t.Fatalf("with only the held fuel aboard the engines still turn at %.2f and %.2f: they must flame out", kept.State.Engine[0].Spool, kept.State.Engine[1].Spool)
	}
	kept.weigh()
	if want := Fighter.Mass.Empty + held; kept.mass < want {
		t.Fatalf("the held fuel is not weighed: %.0f kg gross, under the empty jet plus it (%.0f)", kept.mass, want)
	}

	// More held than is aboard is all of it, and the tank never reads negative.
	over := New(Fighter, Environment{Frame: scene, Chart: scene, Seed: 1}, World{Sea: 0})
	over.State = Level(over, Vec3{Y: 6000}, Vec3{X: 1}, 220, 300)
	for tick := 0; tick < 240; tick++ {
		over.Step(Inputs{Throttle: 1, Held: 900})
	}
	if over.State.Fuel != 300 {
		t.Fatalf("900 kg held of 300 aboard left %.3f kg", over.State.Fuel)
	}

	// Reheat lights on fuel the engines can reach, not on what the wings hold.
	lit := func(hold float64) float64 {
		m := New(Fighter, Environment{Frame: scene, Chart: scene, Seed: 1}, World{Sea: 0})
		m.State = Level(m, Vec3{Y: 6000}, Vec3{X: 1}, 220, held)
		m.State.Engine[0].Spool, m.State.Engine[1].Spool = 1, 1
		for tick := 0; tick < 60; tick++ {
			m.Step(Inputs{Throttle: 1, Reheat: 1, Held: hold})
		}
		return m.State.Engine[0].Reheat
	}
	if on, off := lit(0), lit(held); on < 0.2 || off != 0 {
		t.Fatalf("reheat after a quarter second: %.2f with nothing held (want it lighting), %.2f with all of it held (want none)", on, off)
	}

	// The feed tank at FUEL LO opens a STOPped tank's transfer: with the wings
	// holding fuel it is low that much sooner.
	moved := func(hold float64) float64 {
		m := New(Fighter, Environment{Frame: scene, Chart: scene, Seed: 1}, World{Sea: 0})
		m.Stores(fitted(t, m, "centreline5", "tank5"))
		m.State = Level(m, Vec3{Y: 2000}, Vec3{X: 1}, 200, caution+200)
		m.State.External = Tanks{Centre: 400}
		for tick := 0; tick < 240; tick++ {
			m.Step(Inputs{Throttle: 0.6, Held: hold, Transfer: [2]int{-1, -1}})
		}
		return 400 - m.State.External.Centre
	}
	if clear, low := moved(0), moved(300); clear != 0 || low <= 0 {
		t.Fatalf("the STOPped centre tank gave %.2f kg with the feed above FUEL LO (want none) and %.2f with 300 kg of it held in the wings (want some)", clear, low)
	}
}

// TestTankWeigh: a mounted tank carries dry mass plus its fuel share, and a
// single wing tank pulls the CG laterally toward its station.
func TestTankWeigh(t *testing.T) {
	m := New(Fighter, Environment{Frame: scene, Chart: scene, Seed: 1}, World{Sea: 0})
	m.State.Fuel = 2000
	m.weigh()
	bare := m.mass
	m.Stores(fitted(t, m, "pylon7", "tank7"))
	m.weigh()
	added := m.mass - bare
	want := 136.0 + 158 + 1010 // wet pylon + dry tank + full fuel
	if math.Abs(added-want) > 0.5 {
		t.Fatalf("one full wing tank added %.1f kg, want %.1f", added, want)
	}
	if m.center.Z < 0.1 {
		t.Fatalf("starboard tank left the CG at Z %.3f — no lateral shift", m.center.Z)
	}
	m.State.External = Tanks{} // burned dry: only the hardware remains
	m.weigh()
	if math.Abs((m.mass-bare)-(136.0+158)) > 0.5 {
		t.Fatalf("dry tank still carries fuel mass: %.1f kg added", m.mass-bare)
	}
}

// TestTwinWeigh: the Fox 2 fighter loadout (tips + outboard singles) adds its
// summed hardware, and inertia about the roll axis grows with the outboard
// rounds — the loaded jet must feel heavier in roll.
func TestTwinWeigh(t *testing.T) {
	m := New(Fighter, Environment{Frame: scene, Chart: scene, Seed: 1}, World{Sea: 0})
	m.State.Fuel = 2000
	m.weigh()
	clean := m.inertia[0][0]
	m.Stores(fitted(t, m, "rail2", "9m2a", "rail8", "9m8a"))
	m.weigh()
	if m.inertia[0][0] <= clean {
		t.Fatalf("outboard rounds did not grow roll inertia: %.0f vs %.0f", m.inertia[0][0], clean)
	}
	if math.Abs(m.center.Z) > 0.001 {
		t.Fatalf("symmetric loadout shifted the CG laterally to Z %.4f", m.center.Z)
	}
}

// TestExternalEncode: the external groups, the spin recovery latch and the
// inflight IDLE stop's latch survive the encode round trip at the words they
// were appended at, each engine's rundown below idle at the four after them,
// and the trailing-edge flaps and the rudder toe-in at the three after those,
// the state's last.
func TestExternalEncode(t *testing.T) {
	s := State{Fuel: 1234, External: Tanks{Wing: 987.5, Centre: 321.25}, Retracted: true}
	s.Fcs.Recovery = true
	s.Engine[0].Rundown, s.Engine[1].Rundown = 0.25, 1
	s.Fcs.Trailing, s.Fcs.Toe = Pair{0.5, 0.75}, 0.125
	out := make([]float64, Size)
	s.Encode(out)
	back := Decode(out)
	if back.External != s.External || back.Fuel != 1234 || !back.Fcs.Recovery || !back.Retracted || back.Engine[0].Rundown != 0.25 || back.Engine[1].Rundown != 1 ||
		back.Fcs.Trailing != s.Fcs.Trailing || back.Fcs.Toe != 0.125 {
		t.Fatalf("round trip lost state: fuel %f external %+v recovery %v retracted %v rundown %v %v flaps %+v toe %v", back.Fuel, back.External, back.Fcs.Recovery, back.Retracted,
			back.Engine[0].Rundown, back.Engine[1].Rundown, back.Fcs.Trailing, back.Fcs.Toe)
	}
	tail := 57 + Elements + Channels + 8
	if out[tail] != 987.5 || out[tail+1] != 321.25 || out[tail+2] != 1 || out[tail+3] != 1 {
		t.Fatalf("tail words %v, want the wing and centre fuel, the spin latch, then the idle stop's", out[tail:tail+4])
	}
	if out[tail+4] != 0.25 || out[tail+5] != 1 || out[tail+6] != 0 || out[tail+7] != 0 {
		t.Fatalf("rundown words %v, want each engine's rundown", out[tail+4:tail+8])
	}
	if out[Size-3] != 0.5 || out[Size-2] != 0.75 || out[Size-1] != 0.125 {
		t.Fatalf("last words %v, want the flaps' and the toe-in", out[Size-3:])
	}
	s.Retracted = false
	s.Encode(out)
	if out[tail+3] != 0 || Decode(out).Retracted {
		t.Fatalf("the idle stop's latch read %v when clear", out[tail+3])
	}
}

// TestTankJettisonShare: a PART-FULL tank departs with its proportional share
// of the external fuel (#42) - exact, because attached tanks drain in step.
func TestTankJettisonShare(t *testing.T) {
	m := New(Fighter, Environment{Frame: scene, Chart: scene, Seed: 1}, World{Sea: 0})
	all := fitted(t, m, "pylon3", "tank3", "centreline5", "tank5", "pylon7", "tank7")
	m.Stores(all)
	if m.State.External != (Tanks{Wing: 2020, Centre: 1010}) {
		t.Fatalf("three tanks filled to %+v, want 2020 wing and 1010 centre", m.State.External)
	}
	m.State.External = Tanks{Wing: 1000, Centre: 500} // burned down: every tank at the same 49.5% fill
	m.Stores(bare(t) | mask(t, "pylon3", "tank3", "pylon7", "tank7"))
	if math.Abs(m.State.External.Total()-1000) > 0.001 || m.State.External.Centre != 0 {
		t.Fatalf("dropping the part-full centreline tank left %+v, want 1000 kg of wing fuel (its share leaves with it)", m.State.External)
	}
	m.Stores(bare(t) | mask(t, "pylon3", "tank3"))
	if math.Abs(m.State.External.Wing-500) > 0.001 {
		t.Fatalf("dropping one of two part-full wing tanks left %f kg, want 500", m.State.External.Wing)
	}
	// Dropping the rest takes the rest.
	m.Stores(bare(t))
	if m.State.External.Total() != 0 {
		t.Fatalf("no tanks but %f kg external", m.State.External.Total())
	}
	// The full-tank drop and the rearm refill keep their exact semantics.
	m.Stores(all)
	if m.State.External != (Tanks{Wing: 2020, Centre: 1010}) {
		t.Fatalf("re-arm filled to %+v, want 2020 and 1010", m.State.External)
	}
}

// TestTransferSwitches: the EXT TANKS switches (NATOPS 2.2.4, 2.2.4.1). NORM
// feeds both groups in step by capacity, the transfer covering the burn and
// refilling beyond it; STOP holds a group until FUEL LO; ORIDE pressurizes and
// feeds on the deck; without pressure - weight on the wheels, the probe out, or
// the hook and gear handles both down - nothing transfers; and a group running
// dry hands the rest to the other.
func TestTransferSwitches(t *testing.T) {
	type result struct{ internal, wing, centre float64 }
	run := func(in Inputs, wow bool, fuel float64, external Tanks) result {
		m := New(Fighter, Environment{Frame: scene, Chart: scene, Seed: 1}, World{Sea: 0})
		m.Stores(fitted(t, m, "pylon3", "tank3", "centreline5", "tank5", "pylon7", "tank7"))
		m.State.Fuel, m.State.External, m.State.Gear.Wow = fuel, external, wow
		for i := 0; i < 240; i++ { // one second at 2 kg/s of burn
			m.transfer(in, 2)
		}
		return result{m.State.Fuel - fuel, external.Wing - m.State.External.Wing, external.Centre - m.State.External.Centre}
	}
	full := Tanks{Wing: 2020, Centre: 1010}
	near := func(got result, want result) bool {
		return math.Abs(got.internal-want.internal) < 1e-6 && math.Abs(got.wing-want.wing) < 1e-6 && math.Abs(got.centre-want.centre) < 1e-6
	}
	moved := (2 + refill) // kg in the second
	cases := []struct {
		name string
		in   Inputs
		wow  bool
		fuel float64
		from Tanks
		want result
	}{
		{"NORM both, by capacity", Inputs{}, false, 3000, full, result{moved, moved * 2 / 3, moved / 3}},
		{"WING at STOP", Inputs{Transfer: [2]int{-1, 0}}, false, 3000, full, result{moved, 0, moved}},
		{"CTR at STOP", Inputs{Transfer: [2]int{0, -1}}, false, 3000, full, result{moved, moved, 0}},
		{"both at STOP", Inputs{Transfer: [2]int{-1, -1}}, false, 3000, full, result{}},
		{"both at STOP at FUEL LO", Inputs{Transfer: [2]int{-1, -1}}, false, 800, full, result{moved, moved * 2 / 3, moved / 3}},
		{"FUEL LO with the probe out, WING at ORIDE, CTR at STOP", Inputs{Transfer: [2]int{1, -1}, Probe: true}, false, 800, full, result{moved, moved, 0}},
		{"on the deck", Inputs{}, true, 3000, full, result{}},
		{"on the deck, WING at ORIDE", Inputs{Transfer: [2]int{1, 0}}, true, 3000, full, result{moved, moved * 2 / 3, moved / 3}},
		{"on the deck, WING at ORIDE, CTR at STOP", Inputs{Transfer: [2]int{1, -1}}, true, 3000, full, result{moved, moved, 0}},
		{"probe out", Inputs{Probe: true}, false, 3000, full, result{}},
		{"hook and gear down", Inputs{Hook: true, Gear: true}, false, 3000, full, result{}},
		{"hook down, gear up", Inputs{Hook: true}, false, 3000, full, result{moved, moved * 2 / 3, moved / 3}},
		{"wing tanks running dry", Inputs{}, false, 3000, Tanks{Wing: 0.5, Centre: 1010}, result{moved, 0.5, moved - 0.5}},
		{"internal full", Inputs{}, false, Fighter.Mass.Fuel, full, result{}},
		{"internal over-full", Inputs{}, false, Fighter.Mass.Fuel + 10, full, result{}},
	}
	for _, c := range cases {
		if got := run(c.in, c.wow, c.fuel, c.from); !near(got, c.want) {
			t.Errorf("%s: moved %+v, want %+v", c.name, got, c.want)
		}
	}
	// At STOP the FUEL LO transfer ends as the internal fuel climbs back past it.
	if got := run(Inputs{Transfer: [2]int{-1, -1}}, false, 900, full); got.internal < caution-900 || got.internal > caution-900+moved/240 {
		t.Errorf("both at STOP from 900 kg: the internal fuel rose %.3f kg, want it to stop just past FUEL LO (%.1f kg)", got.internal, caution)
	}
}
