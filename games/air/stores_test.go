// Mochi world: air loadout grant tests (#17)
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package air

import (
	"testing"

	"math"
	"slices"
	"strconv"
	"strings"

	"world/game"
	"world/games/air/aircraft"
	"world/games/air/battle"
	"world/games/air/flight"
	"world/games/air/round"
)

func fox2() map[string]any {
	rail := func() map[string]any { return map[string]any{"fixture": "rail", "stores": []any{"9m"}} }
	return map[string]any{"1": rail(), "2": rail(), "8": rail(), "9": rail()}
}

// TestGrant: a legal request passes through; missiles strip under a guns-only
// rule while fixtures and tanks survive; junk is dropped.
func TestGrant(t *testing.T) {
	lo := stores_grant(fox2(), "open")
	if got := len(stores_rounds(lo)); got != 4 {
		t.Fatalf("fox2 granted %d rounds, want 4", got)
	}
	guns := stores_grant(fox2(), "guns")
	if got := len(stores_rounds(guns)); got != 0 {
		t.Fatalf("guns-only grant kept %d rounds", got)
	}
	if guns["2"].Fixture != "rail" {
		t.Fatalf("guns-only grant stripped the rail fixture")
	}
	junk := stores_grant(map[string]any{
		"2": map[string]any{"fixture": "catapult", "stores": []any{"brick"}},
		"3": map[string]any{"fixture": "pylon", "stores": []any{"tank", "tank"}},
		"4": map[string]any{"fixture": "pylon", "stores": []any{"tank"}},
	}, "open")
	if junk["2"].Fixture != "" {
		t.Fatalf("unknown fixture survived: %q", junk["2"].Fixture)
	}
	if len(junk["3"].Stores) != 1 || junk["3"].Stores[0] != "tank" {
		t.Fatalf("pylon point list wrong: %v", junk["3"].Stores)
	}
	if junk["4"].Fixture != "" {
		t.Fatalf("cheek station accepted a fixture")
	}
}

// TestRounds: the SMS priority order — tips alternating from starboard, then
// outboards, twins outer round first.
func TestRounds(t *testing.T) {
	lo := stores_grant(map[string]any{
		"1": map[string]any{"fixture": "rail", "stores": []any{"9m"}},
		"2": map[string]any{"fixture": "twin", "stores": []any{"9m", "9m"}},
		"8": map[string]any{"fixture": "twin", "stores": []any{"9m", "9m"}},
		"9": map[string]any{"fixture": "rail", "stores": []any{"9m"}},
	}, "open")
	want := []string{"9m9", "9m1", "9m8a", "9m2a", "9m8b", "9m2b"}
	got := stores_rounds(lo)
	if len(got) != len(want) {
		t.Fatalf("rounds %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("rounds %v, want %v", got, want)
		}
	}
}

// shots is the brain's magazine, mirrored from bot.go (mind()/reborn() set
// b.missiles = 6).
const shots = 6

// armed is the attach mask over the bots' armed standard with `count` of its
// `shots` rounds still carried, fired in the SMS order.
func armed(count int) uint64 {
	return stores_mask(bots_loadout("fox2"), max(0, shots-count), 0)
}

// TestMask: the grant's mask matches the catalog bits, clears rounds in
// firing order, and the bots' armed standard equals the legacy tips mask so
// the calibrated doctrine flies exactly what it always flew.
func TestMask(t *testing.T) {
	bit := func(name string) uint64 { return 1 << uint(catalog(t, name)) }
	lo := stores_grant(fox2(), "open")
	full := stores_mask(lo, 0, 0)
	for _, name := range []string{"9m1", "9m9", "rail2", "9m2a", "rail8", "9m8a"} {
		if full&bit(name) == 0 {
			t.Fatalf("full fox2 mask missing %s", name)
		}
	}
	one := stores_mask(lo, 1, 0)
	if one&bit("9m9") != 0 {
		t.Fatalf("first round fired but 9m9 still attached")
	}
	spent := stores_mask(lo, 4, 0)
	if spent&(bit("9m1")|bit("9m9")|bit("9m2a")|bit("9m8a")) != 0 {
		t.Fatalf("empty magazine still carries rounds")
	}
	if spent&(bit("rail2")|bit("rail8")) == 0 {
		t.Fatalf("empty rails departed with their rounds")
	}
	if full&bit("shoulder2b") == 0 || full&bit("shoulder8b") == 0 || spent&bit("shoulder2b") == 0 || spent&bit("shoulder8b") == 0 {
		t.Fatalf("a single heater's empty inboard LAU-7 missing: full %b spent %b", full, spent)
	}
	// The armed bot standard is the six-round Fox 2 fighter: tips plus outboard
	// twins, fired whole in SMS order - tips first, then the twin-rack rounds,
	// with the empty launchers still carried.
	if got := len(stores_rounds(bots_loadout("fox2"))); got != 6 {
		t.Fatalf("armed bot standard carries %d rounds, want 6", got)
	}
	if got := stores_mask(bots_loadout("fox2"), 0, 0); got != armed(shots) {
		t.Fatalf("full bot mask %b differs from armed(%d) %b", got, shots, armed(shots))
	}
	half := armed(shots - 2) // two away: the tips go first in SMS order
	if half&(bit("9m9")|bit("9m1")) != 0 {
		t.Fatalf("two rounds fired but a tip remains: %b", half)
	}
	for _, name := range []string{"9m2a", "9m2b", "9m8a", "9m8b"} {
		if half&bit(name) == 0 {
			t.Fatalf("two rounds fired but the twin round %s left early", name)
		}
	}
	dry := armed(0) // the magazine spent: every round gone, every launcher carried
	for _, name := range []string{"9m1", "9m9", "9m2a", "9m2b", "9m8a", "9m8b"} {
		if dry&bit(name) != 0 {
			t.Fatalf("magazine-dry bot still carries the round %s: %b", name, dry)
		}
	}
	for _, name := range []string{"twin2", "twin8"} { // the twin racks ARE this loadout's launchers; the single rails belong to other fitments
		if dry&bit(name) == 0 {
			t.Fatalf("magazine-dry bot lost its launcher %s — carriage does not depart with the rounds", name)
		}
	}
	if got := stores_mask(bots_loadout("guns"), 0, 0); got != 0 {
		t.Fatalf("clean bot standard mask %b, want 0", got)
	}
}

// TestAttach: the craft mask follows the remaining count, and rearm cycles
// through zero so tanks refill.
func TestAttach(t *testing.T) {
	a := &craft{loadout: stores_grant(fox2(), "open")}
	a.missiles = 4
	full := a.attach()
	a.missiles = 0
	empty := a.attach()
	if full == empty {
		t.Fatalf("attach ignores the magazine")
	}
	legacy := &craft{missiles: 2}
	if legacy.attach() != armed(2) {
		t.Fatalf("loadout-less craft lost the legacy mapping")
	}
}

// TestAmraamStores (#27): the cheek stations accept only the AIM-120C, the
// guns-only clamp strips it like any missile, and the fa18c catalog carries
// its entries appended after every legacy mask bit.
func TestAmraamStores(t *testing.T) {
	lo := stores_grant(map[string]any{
		"4": map[string]any{"fixture": "rail", "stores": []any{"120c"}},
		"6": map[string]any{"fixture": "rail", "stores": []any{"120c"}},
		"2": map[string]any{"fixture": "rail", "stores": []any{"120c"}},
		"8": map[string]any{"fixture": "twin", "stores": []any{"120c", "120c"}},
	}, "open")
	if got := lo["4"].Stores[0]; got != "120c" {
		t.Fatalf("cheek AMRAAM dropped: %q", got)
	}
	if got := lo["2"].Stores[0]; got != "120c" {
		t.Fatalf("wing-rail AMRAAM dropped: %q", got)
	}
	if got := lo["8"].Stores; len(got) != 2 || got[0] != "120c" || got[1] != "120c" {
		t.Fatalf("twin AMRAAM pair dropped: %v", got)
	}
	if got := stores_entries(8, lo["8"]); len(got) != 3 || got[0] != "twin8" || got[1] != "120c8a" || got[2] != "120c8b" {
		t.Fatalf("twin pair entries %v", got)
	}
	if got := stores_entries(6, lo["6"]); len(got) != 2 || got[0] != "ejector6" || got[1] != "120c6" {
		t.Fatalf("cheek entries %v", got)
	}
	guns := stores_grant(map[string]any{"4": map[string]any{"fixture": "rail", "stores": []any{"120c"}}}, "guns")
	if got := guns["4"].Stores[0]; got != "" {
		t.Fatalf("guns-only grant kept the AMRAAM: %q", got)
	}
	inboard := stores_grant(map[string]any{
		"3": map[string]any{"fixture": "pylon", "stores": []any{"120c"}},
		"5": map[string]any{"fixture": "pylon", "stores": []any{"120c"}},
	}, "open")
	if got := inboard["3"].Stores[0]; got != "120c" {
		t.Fatalf("inboard-pylon AMRAAM dropped: %q", got)
	}
	if got := inboard["5"].Stores[0]; got != "" {
		t.Fatalf("a centreline AMRAAM survived: %q", got)
	}
	if got := stores_entries(3, inboard["3"]); len(got) != 2 || got[1] != "120c3" {
		t.Fatalf("inboard entries %v", got)
	}
	// The ten-round fit (#27): twins on all four wing pylons plus the cheeks.
	// A mixed twin pair is real LAU-115 carriage and survives the grant, and
	// the full fit's mask must carry every round of it.
	spam := stores_grant(map[string]any{
		"2": map[string]any{"fixture": "twin", "stores": []any{"120c", "120c"}},
		"3": map[string]any{"fixture": "twin", "stores": []any{"120c", "9m"}},
		"4": map[string]any{"fixture": "rail", "stores": []any{"120c"}},
		"6": map[string]any{"fixture": "rail", "stores": []any{"120c"}},
		"7": map[string]any{"fixture": "twin", "stores": []any{"120c", "120c"}},
		"8": map[string]any{"fixture": "twin", "stores": []any{"120c", "120c"}},
	}, "open")
	if got := spam["3"].Stores; got[0] != "120c" || got[1] != "9m" {
		t.Fatalf("inboard mixed twin pair dropped: %v", got)
	}
	if got := stores_entries(3, spam["3"]); len(got) != 3 || got[1] != "120c3a" || got[2] != "9m3b" {
		t.Fatalf("mixed pair entries %v", got)
	}
	if got := stores_entries(7, spam["7"]); len(got) != 3 || got[1] != "120c7a" || got[2] != "120c7b" {
		t.Fatalf("inboard twin pair entries %v", got)
	}
	frame := aircraft.Get("fa18c")
	for _, want := range []string{"ejector4", "120c4", "ejector6", "120c6", "120c2", "120c8", "120c3", "120c7", "twin3", "twin7", "120c2a", "120c2b", "120c8a", "120c8b", "120c3a", "120c3b", "120c7a", "120c7b"} {
		if _, _, ok := frame.Resolve(want); !ok {
			t.Fatalf("catalogue missing %q", want)
		}
	}
	if tip, _, _ := frame.Resolve("9m1"); tip != 0 {
		t.Fatalf("the left wingtip moved off bit 0 to %d", tip)
	}
	if tip, _, _ := frame.Resolve("9m9"); tip != 1 {
		t.Fatalf("the right wingtip moved off bit 1 to %d", tip)
	}
	full := stores_mask(spam, 0, 0)
	for station := 1; station <= 9; station++ {
		for _, name := range stores_entries(station, spam[strconv.Itoa(station)]) {
			point, _, _ := frame.Resolve(name)
			if full&(1<<uint(point)) == 0 {
				t.Fatalf("ten-round mask missing %q at bit %d", name, point)
			}
		}
	}
	fitting := stores_fitting(spam)
	for _, name := range []string{"120c3a", "9m3b", "120c7b", "ejector4", "120c4"} {
		point, store, _ := frame.Resolve(name)
		if fitting.Of(point) != store {
			t.Fatalf("the ten-round fitting carries store %d on %q's point, want %d", fitting.Of(point), name, store)
		}
	}
}

// TestInboardHeaters (#27 follow-up): the Sparrow-capable inboards carry
// TestSingleHeater: a single AIM-9 on a wing pylon rides the LAU-115C/A's
// outboard LAU-7 with the inboard one fitted and empty (NAVEDTRA 14313 fig
// 15-20 lists the side launchers only in pairs), as the model draws it: the
// round at the twin's outboard point, the empty rail's 90 lb at the inboard
// side, and no empty rail beside a single AIM-120 or on a twin.
// TestArmHangsTheLineup: a jet's hit geometry carries a capsule on every
// point its lineup hangs a round on, and on no other, so a round on a wing or
// cheek is there to be hit and cook off.
func TestArmHangsTheLineup(t *testing.T) {
	_, a := burning(map[string]any{
		"1": map[string]any{"fixture": "rail", "stores": []any{"9m"}},
		"9": map[string]any{"fixture": "rail", "stores": []any{"9m"}},
		"2": map[string]any{"fixture": "rail", "stores": []any{"9m"}},
		"4": map[string]any{"fixture": "rail", "stores": []any{"120c"}},
	})
	got := []int{}
	for _, p := range a.body.Parts {
		if p.Kind == battle.Ordnance {
			got = append(got, p.Index)
		}
	}
	slices.Sort(got)
	want := []int{catalog(t, "9m1"), catalog(t, "9m9"), catalog(t, "9m2a"), catalog(t, "120c4")}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("the armed jet presents rounds on points %v, want %v", got, want)
	}
}

// TestNeverGranted: a craft no grant reached carries the lineup it fights
// with, so the rack its heaters count down from hangs on it.
func TestNeverGranted(t *testing.T) {
	m := flight.New(aircraft.Get("fa18c"), flight.Environment{Frame: scene, Chart: scene, Seed: 1}, flight.World{Sea: 0})
	a := &craft{model: m, alive: true, lock: -1}
	a.arm(0, 0)
	a.rearm()
	rack := a.rack(a.heaters())
	if rack&^(1<<uint(catalog(t, "9m1"))|1<<uint(catalog(t, "9m9"))) == 0 {
		t.Fatalf("the rack %b holds only the wingtips: the test needs a wing round", rack)
	}
	a.model.Stores(rack)
	if got := a.model.Attached(); got != rack {
		t.Fatalf("the never-granted craft attaches %b of its rack %b", got, rack)
	}
}

// TestEntriesResolve: the cheeks' rail is the LAU-116 ejector and the
// centreline's pylon the SUU-62, and every entry a slot names is a store on a
// point the airframe has, on that slot's station.
func TestEntriesResolve(t *testing.T) {
	frame := aircraft.Get("fa18c")
	for _, c := range []struct {
		station int
		slot    slot
		want    []string
	}{
		{4, slot{Fixture: "rail", Stores: []string{"120c"}}, []string{"ejector4", "120c4"}},
		{6, slot{Fixture: "rail", Stores: []string{""}}, []string{"ejector6"}},
		{5, slot{Fixture: "pylon", Stores: []string{"tank"}}, []string{"centreline5", "tank5"}},
		{3, slot{Fixture: "pylon", Stores: []string{"tank"}}, []string{"pylon3", "tank3"}},
		{1, slot{Fixture: "rail", Stores: []string{"9m"}}, []string{"9m1"}},
		{8, slot{Fixture: "twin", Stores: []string{"120c", "9m"}}, []string{"twin8", "120c8a", "9m8b"}},
	} {
		got := stores_entries(c.station, c.slot)
		if !slices.Equal(got, c.want) {
			t.Fatalf("station %d %+v names %v, want %v", c.station, c.slot, got, c.want)
		}
		for _, name := range got {
			point, _, ok := frame.Resolve(name)
			if !ok || frame.Points[point].Station != c.station {
				t.Fatalf("%q is no store on a point of station %d", name, c.station)
			}
		}
	}
}

func TestSingleHeater(t *testing.T) {
	frame := aircraft.Get("fa18c")
	carriage := func(name string) flight.Carriage {
		point, store, ok := frame.Resolve(name)
		if !ok {
			t.Fatalf("no store %q in the catalogue", name)
		}
		return frame.Carriage(point, store)
	}
	for _, key := range []string{"2", "3", "7", "8"} {
		inner, rail := carriage("9m"+key+"b"), carriage("shoulder"+key+"b")
		if rail.Mass != 41 || rail.Fuel != 0 || rail.Warhead != 0 || rail.Position.Z != inner.Position.Z || rail.Position.Y <= inner.Position.Y {
			t.Fatalf("station %s: empty rail %+v against the inboard round %+v", key, rail, inner.Position)
		}
	}
	fixture := map[string]string{"2": "rail", "3": "pylon", "7": "pylon", "8": "rail"}
	for key, f := range fixture {
		station, _ := strconv.Atoi(key)
		got := stores_entries(station, slot{Fixture: f, Stores: []string{"9m"}})
		if len(got) != 3 || got[1] != "9m"+key+"a" || got[2] != "shoulder"+key+"b" {
			t.Fatalf("station %s single heater entries %v, want the round on the outboard LAU-7 and the inboard one empty", key, got)
		}
		if got := stores_entries(station, slot{Fixture: f, Stores: []string{"120c"}}); len(got) != 2 {
			t.Fatalf("station %s single AMRAAM entries %v", key, got)
		}
		if got := stores_entries(station, slot{Fixture: "twin", Stores: []string{"9m", ""}}); len(got) != 2 {
			t.Fatalf("station %s twin entries %v", key, got)
		}
	}
	// the empty rail rides the heater's firing order as hardware, never as a round
	lo := stores_grant(fox2(), "open")
	for _, name := range stores_rounds(lo) {
		if strings.HasPrefix(name, "shoulder") {
			t.Fatalf("an empty rail in the firing order: %v", stores_rounds(lo))
		}
	}
}

// heaters too — singles on the LAU-115C, pairs on its twin rails — and the
// 9M order steps inboard after the outboard ring, starboard seeding.
func TestInboardHeaters(t *testing.T) {
	lo := stores_grant(map[string]any{
		"1": map[string]any{"fixture": "rail", "stores": []any{"9m"}},
		"2": map[string]any{"fixture": "twin", "stores": []any{"9m", "9m"}},
		"3": map[string]any{"fixture": "twin", "stores": []any{"9m", "9m"}},
		"5": map[string]any{"fixture": "pylon", "stores": []any{"9m"}},
		"7": map[string]any{"fixture": "pylon", "stores": []any{"9m"}},
		"8": map[string]any{"fixture": "twin", "stores": []any{"9m", "9m"}},
		"9": map[string]any{"fixture": "rail", "stores": []any{"9m"}},
	}, "open")
	if got := lo["3"].Stores; got[0] != "9m" || got[1] != "9m" {
		t.Fatalf("inboard twin heaters dropped: %v", got)
	}
	if got := lo["7"].Stores[0]; got != "9m" {
		t.Fatalf("inboard single heater dropped: %q", got)
	}
	if got := lo["5"].Stores[0]; got != "" {
		t.Fatalf("a centreline heater survived: %q", got)
	}
	if got := stores_entries(7, lo["7"]); len(got) != 3 || got[0] != "pylon7" || got[1] != "9m7a" || got[2] != "shoulder7b" {
		t.Fatalf("inboard single entries %v", got)
	}
	want := []string{"9m9", "9m1", "9m8a", "9m2a", "9m8b", "9m2b", "9m7a", "9m3a", "9m3b"}
	got := stores_rounds(lo)
	if len(got) != len(want) {
		t.Fatalf("rounds %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("rounds %v, want %v", got, want)
		}
	}
	for _, name := range []string{"9m3a", "9m3b", "9m7a", "9m7b"} {
		if _, _, ok := aircraft.Get("fa18c").Resolve(name); !ok {
			t.Fatalf("catalogue missing %q", name)
		}
	}
}

// TestFox3Server (#27 phase 2c): the server's AIM-120 needs the shooter's
// own STT — which is exactly what every RWR hears — and its datalink lives
// or dies with that lock. Turning cold does not kill the round; it drops it
// onto its last prediction until its own seeker wakes. That is the crank.
// fox3_pair is two Hornets at 8,000 m with a cheek pair of AMRAAMs each, the
// target 25 km ahead of the shooter and coming at it.
func fox3_pair() (*instance, *craft, *craft) {
	i := &instance{aircraft: map[int]*craft{}, environment: flight.Environment{Frame: scene, Chart: scene, Seed: 1}, missiles: true}
	for _, slot := range []int{0, 1} {
		m := flight.New(aircraft.Get("fa18c"), i.environment, flight.World{Sea: 0})
		m.State = flight.Level(m, flight.Vec3{Y: 8000}, flight.Vec3{X: 1}, 260, 2500)
		a := &craft{model: m, alive: true, lock: -1, loadout: stores_grant(map[string]any{
			"4": map[string]any{"fixture": "rail", "stores": []any{"120c"}},
			"6": map[string]any{"fixture": "rail", "stores": []any{"120c"}},
		}, "open")}
		a.arm(load("open", true))
		i.aircraft[slot] = a
	}
	shooter, target := i.aircraft[0], i.aircraft[1]
	target.model.State.Position = flight.Vec3{X: 25000, Y: 8000}
	target.model.State.Velocity = flight.Vec3{X: -260}
	return i, shooter, target
}

func TestFox3Server(t *testing.T) {
	build := fox3_pair

	// A silent radar has no shot at all.
	i, shooter, _ := build()
	if shooter.amraams != 2 {
		t.Fatalf("cheek pair granted %d AMRAAMs, want 2", shooter.amraams)
	}
	if i.fox3(0, shooter, false) {
		t.Fatalf("launched with no lock — the shot must cost an STT the RWR can hear")
	}
	shooter.emitter, shooter.lock = 2, 1
	if !i.fox3(0, shooter, false) || len(i.flying) != 1 {
		t.Fatalf("a locked shooter could not launch")
	}
	if i.flying[0].radar == nil {
		t.Fatalf("the launched round is not an AIM-120")
	}

	// Supported: the estimate tracks the target while the lock holds.
	for step := 0; step < 240; step++ {
		i.pursue(1.0/60, uint64(step))
	}
	if len(i.flying) != 1 {
		t.Fatalf("the supported round died in flight")
	}
	supported := i.flying[0].radar.Stale
	if supported > 0.2 {
		t.Fatalf("a held lock left the datalink stale by %.1f s", supported)
	}

	// Cold: break the lock and the round coasts — still alive, no longer fed.
	shooter.emitter, shooter.lock = 1, -1
	for step := 0; step < 120; step++ {
		i.pursue(1.0/60, uint64(240+step))
	}
	if len(i.flying) != 1 {
		t.Fatalf("breaking the lock killed the round outright — it should coast")
	}
	if cold := i.flying[0].radar.Stale; cold < 1.5 {
		t.Fatalf("the round is still being fed %.1f s after the lock broke", cold)
	}
}

// TestFox3OnMemory: a lock the notch or a jammer starves paints nothing. A
// round fired on it is handed the radar's last fed echo carried on, not the
// target, and a round in flight is supported only while the lock is fed.
func TestFox3OnMemory(t *testing.T) {
	i, shooter, target := fox3_pair()
	shooter.emitter, shooter.lock = 2, 1
	if !i.tracked(shooter, target, true, 1, &shooter.starved) || shooter.fix.prey != target || shooter.fix.position != target.model.State.Position {
		t.Fatalf("a fed look kept no echo of the target: %+v", shooter.fix)
	}

	// Fed three seconds ago flying west along the shooter's line; he has since
	// turned and stands 1,500 m to the side.
	shooter.fix = echo{prey: target, position: flight.Vec3{X: 26000, Y: 8000}, velocity: flight.Vec3{X: -260}, time: target.model.State.Time - 3}
	target.model.State.Position = flight.Vec3{X: 25000, Y: 8000, Z: 1500}
	shooter.starved = 1
	if !i.fox3(0, shooter, false) || len(i.flying) != 1 {
		t.Fatalf("a lock on memory could not launch")
	}
	if got, want := i.flying[0].radar.Estimate, (flight.Vec3{X: 26000 - 780, Y: 8000}); got.Subtract(want).Length() > 1e-6 {
		t.Fatalf("the round fired on memory was handed %+v, want the echo carried on, %+v", got, want)
	}

	for step := 0; step < 120; step++ {
		i.pursue(1.0/60, uint64(step))
	}
	if stale := i.flying[0].radar.Stale; stale < 1.5 {
		t.Fatalf("a lock on memory fed the round: stale %.2f s after 2 s", stale)
	}
	shooter.starved = 0
	for step := 0; step < 30; step++ {
		i.pursue(1.0/60, uint64(120+step))
	}
	if stale := i.flying[0].radar.Stale; stale > 0.2 {
		t.Fatalf("the lock fed again but the datalink is %.2f s stale", stale)
	}
}

// TestFox3StarvedFromTheStart (#252): a human's lock on a jet in the notch or
// behind a jammer starts starved, and was handed the jet's exact position for
// lack of any echo; an echo older than the memory, or of an earlier life, was
// carried on whatever its age. Each now leaves the round with nothing to fly
// to, its own seeker live.
func TestFox3StarvedFromTheStart(t *testing.T) {
	maddog := func(fix func(target *craft) echo, deaths int) bool {
		i, shooter, target := fox3_pair()
		shooter.emitter, shooter.lock, shooter.starved = 2, 1, 1
		shooter.fix = fix(target)
		target.deaths = deaths
		if !i.fox3(0, shooter, false) || len(i.flying) != 1 {
			t.Fatalf("a starved lock could not launch")
		}
		m := i.flying[0].radar
		if m.Phase == round.Active && m.Estimate != target.model.State.Position {
			return true
		}
		if m.Estimate == target.model.State.Position {
			t.Errorf("the round was handed the target's exact position")
		}
		return false
	}
	if !maddog(func(*craft) echo { return echo{} }, 0) {
		t.Error("a lock starved since it formed handed its round an estimate")
	}
	old := func(target *craft) echo {
		return echo{prey: target, position: flight.Vec3{X: 26000, Y: 8000}, velocity: flight.Vec3{X: -260}, time: target.model.State.Time - float64(radar_memory)/60 - 1}
	}
	if !maddog(old, 0) {
		t.Error("an echo older than the memory was handed to the round")
	}
	earlier := func(target *craft) echo {
		return echo{prey: target, deaths: 0, position: flight.Vec3{X: 26000, Y: 8000}, velocity: flight.Vec3{X: -260}, time: target.model.State.Time - 1}
	}
	if !maddog(earlier, 1) {
		t.Error("an echo of the target's earlier life was handed to the round")
	}
	if maddog(earlier, 0) {
		t.Error("a recent echo of this life was not handed to the round")
	}
	_, shooter, target := fox3_pair()
	shooter.fix = echo{prey: target, time: 1}
	shooter.arm(load("open", true))
	if shooter.fix.prey != nil {
		t.Error("a fresh life kept its radar's echo of an earlier one")
	}
}

// TestFox3Kill: a supported AIM-120 kills a target that does nothing to defend
// itself, from ahead, the beam and astern. Before the fuse waited for the
// closest approach, sixty such shots fused fifty-six times and killed nothing.
func TestFox3Kill(t *testing.T) {
	for _, aspect := range []float64{0, 90, 180} { // degrees: coming at the shooter, crossing, going away
		i := &instance{aircraft: map[int]*craft{}, environment: flight.Environment{Frame: scene, Chart: scene, Seed: 1}, missiles: true}
		for _, slot := range []int{0, 1} {
			m := flight.New(aircraft.Get("fa18c"), i.environment, flight.World{Sea: 0})
			m.State = flight.Level(m, flight.Vec3{Y: 7000}, flight.Vec3{X: 1}, 260, 2500)
			a := &craft{model: m, alive: true, lock: -1, flared: 1e9, clouded: 1e9, loadout: stores_grant(map[string]any{ // never dispensed: no fresh flare or cloud to offer (air.go spawns every craft so)
				"4": map[string]any{"fixture": "rail", "stores": []any{"120c"}},
			}, "open")}
			a.arm(load("open", true))
			i.aircraft[slot] = a
		}
		shooter, target := i.aircraft[0], i.aircraft[1]
		heading := aspect * math.Pi / 180
		target.model.State = flight.Level(target.model, flight.Vec3{X: 12000, Y: 7000}, flight.Vec3{X: -math.Cos(heading), Z: math.Sin(heading)}, 260, 2500)
		shooter.emitter, shooter.lock = 2, 1
		if !i.fox3(0, shooter, false) {
			t.Fatalf("a locked shooter could not launch")
		}
		for step := 0; step < 60*60 && len(i.flying) > 0 && target.alive; step++ {
			i.pursue(1.0/60, uint64(step))
			target.model.State.Position = target.model.State.Position.Add(target.model.State.Velocity.Scale(1.0 / 60))
		}
		if target.alive {
			t.Errorf("aspect %.0f: an undefended target survived the shot", aspect)
		}
	}
}

// TestFox3Notch: the datalink is only as good as the shooter's radar, so a
// target beaming it with the sea behind starves the round of updates, and the
// same beam with the sky behind it does not.
func TestFox3Notch(t *testing.T) {
	stale := func(height float64) float64 {
		i := &instance{aircraft: map[int]*craft{}, environment: flight.Environment{Frame: scene, Chart: scene, Seed: 1}, missiles: true}
		for _, slot := range []int{0, 1} {
			m := flight.New(aircraft.Get("fa18c"), i.environment, flight.World{Sea: 0})
			m.State = flight.Level(m, flight.Vec3{Y: 8000}, flight.Vec3{X: 1}, 260, 2500)
			a := &craft{model: m, alive: true, lock: -1, flared: 1e9, clouded: 1e9, loadout: stores_grant(map[string]any{ // never dispensed: no fresh flare or cloud to offer (air.go spawns every craft so)
				"4": map[string]any{"fixture": "rail", "stores": []any{"120c"}},
			}, "open")}
			a.arm(load("open", true))
			i.aircraft[slot] = a
		}
		shooter, target := i.aircraft[0], i.aircraft[1]
		target.model.State.Position = flight.Vec3{X: 25000, Y: height}
		target.model.State.Velocity = flight.Vec3{X: -260}
		shooter.emitter, shooter.lock = 2, 1
		if !i.fox3(0, shooter, false) {
			t.Fatalf("a locked shooter could not launch")
		}
		target.model.State.Velocity = flight.Vec3{Z: 260} // beaming the shooter
		for step := 0; step < 120; step++ {
			i.pursue(1.0/60, uint64(step))
		}
		if len(i.flying) != 1 {
			t.Fatalf("the round died in flight")
		}
		return i.flying[0].radar.Stale
	}
	if s := stale(8000); s > 0.2 {
		t.Errorf("a beam level with the shooter, the sky behind it, left the datalink %.1f s stale", s)
	}
	if s := stale(1000); s < 1.5 {
		t.Errorf("a beam below the shooter, the sea behind it, still fed the datalink (%.1f s stale)", s)
	}
}

// TestFox3Trigger (#27 phase 2c): the AIM-120's trigger is its own EDGE on
// the wire — a separate flag and a separate magazine from the heater's, so
// one press is one round and a held button is not a stream. This is the
// path from a client's key to a round in the air.
func TestFox3Trigger(t *testing.T) {
	i := &instance{aircraft: map[int]*craft{}, environment: flight.Environment{Frame: scene, Chart: scene, Seed: 1}, missiles: true, started: true}
	for _, slot := range []int{0, 1} {
		m := flight.New(aircraft.Get("fa18c"), i.environment, flight.World{Sea: 0})
		m.State = flight.Level(m, flight.Vec3{Y: 8000}, flight.Vec3{X: 1}, 260, 2500)
		a := &craft{model: m, alive: true, lock: -1, loadout: stores_grant(map[string]any{
			"4": map[string]any{"fixture": "rail", "stores": []any{"120c"}},
			"6": map[string]any{"fixture": "rail", "stores": []any{"120c"}},
		}, "open")}
		a.arm(load("open", true))
		a.release = 1e9
		i.aircraft[slot] = a
	}
	shooter := i.aircraft[0]
	i.aircraft[1].model.State.Position = flight.Vec3{X: 20000, Y: 8000}
	shooter.emitter, shooter.lock = 2, 1

	press := map[int][]game.Input{0: {{Sequence: 1, Data: map[string]any{"radar": true}}}}
	i.Step(1, press)
	if len(i.flying) != 1 {
		t.Fatalf("the radar trigger launched %d rounds, want 1", len(i.flying))
	}
	if shooter.amraams != 1 {
		t.Fatalf("the shot left %d AMRAAMs, want 1 — the magazine must be its own", shooter.amraams)
	}
	// A HELD trigger is one press: the edge, not the level.
	for tick := 2; tick < 6; tick++ {
		i.Step(uint64(tick), map[int][]game.Input{0: {{Sequence: uint32(tick), Data: map[string]any{"radar": true}}}})
	}
	if shooter.amraams != 1 {
		t.Fatalf("a held trigger emptied the magazine to %d — the edge is not being taken", shooter.amraams)
	}
	// Releasing and pressing again is a second round (the cooldown allows it).
	shooter.release = 1e9
	i.Step(6, map[int][]game.Input{0: {{Sequence: 6, Data: map[string]any{"radar": false}}}})
	i.Step(7, map[int][]game.Input{0: {{Sequence: 7, Data: map[string]any{"radar": true}}}})
	if shooter.amraams != 0 {
		t.Fatalf("the second press left %d AMRAAMs, want 0", shooter.amraams)
	}
}

// TestFox3Visual (#155): a VISUAL shot needs no lock. On the trigger edge
// with the visual flag the round leaves with its seeker live and no estimate,
// after the jet nearest the nose inside the 7.5° field-of-view circle, any
// side, or after nothing - and either way the magazine pays, as the client's
// does. Without the flag and without a lock there is still no shot.
func TestFox3Visual(t *testing.T) {
	build := func(count int) (*instance, *craft) {
		i := &instance{aircraft: map[int]*craft{}, environment: flight.Environment{Frame: scene, Chart: scene, Seed: 1}, missiles: true, started: true}
		for slot := 0; slot < count; slot++ {
			m := flight.New(aircraft.Get("fa18c"), i.environment, flight.World{Sea: 0})
			m.State = flight.Level(m, flight.Vec3{Y: 8000}, flight.Vec3{X: 1}, 260, 2500)
			a := &craft{model: m, alive: true, lock: -1, loadout: stores_grant(map[string]any{
				"4": map[string]any{"fixture": "rail", "stores": []any{"120c"}},
				"6": map[string]any{"fixture": "rail", "stores": []any{"120c"}},
			}, "open")}
			a.arm(load("open", true))
			a.release = 1e9
			i.aircraft[slot] = a
		}
		return i, i.aircraft[0]
	}
	at := func(i *instance, slot int, degrees, distance float64) {
		r := degrees * math.Pi / 180
		i.aircraft[slot].model.State.Position = flight.Vec3{X: distance * math.Cos(r), Y: 8000, Z: distance * math.Sin(r)}
	}
	press := func(i *instance, data map[string]any) {
		i.Step(1, map[int][]game.Input{0: {{Sequence: 1, Data: data}}})
	}

	i, shooter := build(2)
	at(i, 1, 0, 20000)
	press(i, map[string]any{"radar": true})
	if len(i.flying) != 0 || shooter.amraams != 2 {
		t.Fatalf("no lock and no visual flag: %d rounds, %d AMRAAMs left, want 0 and 2", len(i.flying), shooter.amraams)
	}
	i, shooter = build(2)
	at(i, 1, 5, 20000)
	press(i, map[string]any{"radar": true, "visual": true})
	if len(i.flying) != 1 || shooter.amraams != 1 {
		t.Fatalf("a VISUAL shot: %d rounds, %d AMRAAMs left, want 1 and 1", len(i.flying), shooter.amraams)
	}
	if m := i.flying[0]; m.target != 1 || m.radar.Phase != round.Active || m.radar.Loft {
		t.Fatalf("the VISUAL round took %d, phase %d, loft %v; want the jet 5° off the nose, its seeker live, no loft", m.target, m.radar.Phase, m.radar.Loft)
	}

	i, shooter = build(3)
	at(i, 1, 6, 9000)
	at(i, 2, 2, 25000)
	if got := i.visual(0, shooter); got != 2 {
		t.Errorf("two jets in the circle: took %d, want 2, the nearer the nose, not the nearer the jet", got)
	}
	i.mode, shooter.team, i.aircraft[2].team = "teams", "blue", "blue"
	if got := i.visual(0, shooter); got != 2 {
		t.Errorf("a team mate in the circle: took %d, want 2 - the seeker is team-blind, as the circle warns", got)
	}

	i, shooter = build(2)
	at(i, 1, 10, 20000)
	press(i, map[string]any{"radar": true, "visual": true})
	if len(i.flying) != 1 || i.flying[0].target != -1 || shooter.amraams != 1 {
		t.Fatalf("nothing in the circle: %d rounds, target %v, %d AMRAAMs left; want one round after nothing, the magazine paid", len(i.flying), i.flying, shooter.amraams)
	}
	for step := 0; step < 120; step++ {
		i.pursue(1.0/60, uint64(step))
	}
	if len(i.flying) != 1 {
		t.Fatalf("the round after nothing was dropped at once: it should fly on, seeing nothing")
	}
}

// TestChaffServer (#29): a defender below the shooter who beams and dispenses
// defeats a server round that fuses without the dispense; the same defence
// flown level with the round, the sky behind him, does not. The bloom is
// offered through the same fields the flare edge sets, so this pins that
// wiring too.
func TestChaffServer(t *testing.T) {
	fly := func(dispensing bool, height float64) float64 {
		i := &instance{aircraft: map[int]*craft{}, environment: flight.Environment{Frame: scene, Chart: scene, Seed: 1}, missiles: true, started: true}
		for _, slot := range []int{0, 1} {
			m := flight.New(aircraft.Get("fa18c"), i.environment, flight.World{Sea: 0})
			m.State = flight.Level(m, flight.Vec3{Y: 8000}, flight.Vec3{X: 1}, 280, 2500)
			a := &craft{model: m, alive: true, lock: -1, flared: 1e9, clouded: 1e9, loadout: stores_grant(map[string]any{
				"4": map[string]any{"fixture": "rail", "stores": []any{"120c"}},
			}, "open")}
			a.arm(load("open", true))
			i.aircraft[slot] = a
		}
		shooter, target := i.aircraft[0], i.aircraft[1]
		target.model.State.Position = flight.Vec3{X: 15000, Y: height}
		target.model.State.Velocity = flight.Vec3{X: -280}
		shooter.emitter, shooter.lock = 2, 1
		if !i.fox3(0, shooter, false) {
			t.Fatalf("launch refused")
		}
		m := i.flying[0]
		defending := false
		for step := 0; step < 240*90 && len(i.flying) > 0; step++ {
			dt := 1.0 / 240
			// The defender flies the doctrine once the seeker goes terminal,
			// and KEEPS flying it — the beam is held against the round's
			// bearing for the rest of the defence, not set once and
			// abandoned the moment the seduction drops the phase.
			if m.radar.Phase >= 2 {
				defending = true
			}
			if defending {
				sight := target.model.State.Position.Subtract(m.radar.Position).Normalize()
				beam := flight.Vec3{X: -sight.Z, Z: sight.X}
				if beam.Dot(target.model.State.Velocity) < 0 {
					beam = beam.Scale(-1)
				}
				target.model.State.Velocity = beam.Scale(280)
				if dispensing && target.clouded > 1e8 {
					target.flared = 0
					target.cloud = target.model.State.Position
					target.clouded = 0
				}
			}
			target.model.State.Position = target.model.State.Position.Add(target.model.State.Velocity.Scale(dt))
			target.clouded += dt
			i.pursue(dt, uint64(step))
			if !target.alive {
				break
			}
		}
		// The round's own closest approach is the honest verdict — whether
		// the warhead's fragment luck killed is battle's stochastic business.
		return m.radar.Least
	}
	// The miss the seduction buys depends on the geometry, not on the defence:
	// measured 64 m with the defender 6 km below the shooter, 81 m 4 km below
	// and 105 m level, under the old rule and the new alike. The warhead's
	// fragments reach about 24 m, so 50 m is a clean defeat.
	if closest := fly(false, 4000); closest > 20 {
		t.Fatalf("the control shot (beam, no chaff) passed at %.0f m — an established track must hold through the notch", closest)
	}
	if closest := fly(true, 4000); closest < 50 {
		t.Fatalf("the beamed-and-chaffed defender below the round was still passed at %.0f m", closest)
	}
	if closest := fly(true, 8000); closest > 20 {
		t.Fatalf("the beamed-and-chaffed defender level with the round, the sky behind him, defeated it at %.0f m", closest)
	}
}

// TestJammerServer (#31): the armed jammer radiates only when painted, its
// radiation starves the shooter's datalink outside burnthrough (and not
// inside), and an inbound round homes on the beacon — through the full
// beam-and-chaff defence that saves a quiet defender.
func TestJammerServer(t *testing.T) {
	build := func() (*instance, *craft, *craft) {
		i := &instance{aircraft: map[int]*craft{}, environment: flight.Environment{Frame: scene, Chart: scene, Seed: 1}, missiles: true, started: true}
		for _, slot := range []int{0, 1} {
			m := flight.New(aircraft.Get("fa18c"), i.environment, flight.World{Sea: 0})
			m.State = flight.Level(m, flight.Vec3{Y: 8000}, flight.Vec3{X: 1}, 280, 2500)
			a := &craft{model: m, alive: true, lock: -1, flared: 1e9, clouded: 1e9, loadout: stores_grant(map[string]any{
				"4": map[string]any{"fixture": "rail", "stores": []any{"120c"}},
			}, "open")}
			a.arm(load("open", true))
			i.aircraft[slot] = a
		}
		shooter, target := i.aircraft[0], i.aircraft[1]
		target.model.State.Position = flight.Vec3{X: 16000, Y: 4000} // below the shooter: the sea behind him, where beam and chaff work
		target.model.State.Velocity = flight.Vec3{X: -280}
		shooter.emitter, shooter.lock = 2, 1
		return i, shooter, target
	}

	// Radiation truth: armed alone is quiet; armed + a hostile lock radiates;
	// disarming silences immediately.
	i, shooter, target := build()
	target.latest.Jammer = true
	shooter.emitter, shooter.lock = 1, -1
	i.Step(1, nil)
	if target.loud {
		t.Fatalf("an unpainted jammer radiated — armed must not mean loud")
	}
	shooter.emitter, shooter.lock = 2, 1
	i.Step(2, nil)
	if !target.loud {
		t.Fatalf("a locked, armed jammer stayed quiet")
	}
	target.latest.Jammer = false
	i.Step(3, nil)
	if target.loud {
		t.Fatalf("a disarmed jammer kept radiating")
	}

	// The toggle is a live decision: a defender who goes quiet at the terminal
	// call, then beams and dispenses, survives; one that keeps radiating dies to
	// HOJ. Jamming trades the denied datalink for the granted beacon.
	i, shooter, target = build()
	target.latest.Jammer = true
	if !i.fox3(0, shooter, false) {
		t.Fatalf("launch refused")
	}
	m := i.flying[0]
	defending := false
	for step := 0; step < 240*90 && len(i.flying) > 0; step++ {
		dt := 1.0 / 240
		// The radiation truth is set directly (case 1 above tests the real
		// computation): a full i.Step here would pursue the round a second
		// time each iteration and fly it against a teleporting target.
		target.loud = target.latest.Jammer && shooter.emitter == 2
		if m.radar.Phase >= 2 || m.radar.Beacon {
			defending = true
		}
		if defending {
			target.latest.Jammer = false // the terminal call: go quiet, beam, dispense
			sight := target.model.State.Position.Subtract(m.radar.Position).Normalize()
			if m.radar.Phase == 3 {
				// The round went stupid: EXTEND. Circling the impact zone
				// is how a ballistic round kills you by accident.
				target.model.State.Velocity = sight.Scale(280)
			} else {
				beam := flight.Vec3{X: -sight.Z, Z: sight.X}
				if beam.Dot(target.model.State.Velocity) < 0 {
					beam = beam.Scale(-1)
				}
				target.model.State.Velocity = beam.Scale(280)
				if target.clouded > 1.5 {
					target.flared = 0
					target.cloud = target.model.State.Position
					target.clouded = 0
				}
			}
		}
		target.model.State.Position = target.model.State.Position.Add(target.model.State.Velocity.Scale(dt))
		target.clouded += dt
		i.pursue(dt, uint64(10+step))
		if !target.alive {
			break
		}
	}
	if m.radar.Least <= round.Fuse {
		t.Fatalf("the defender who went quiet and defended still died (closest %.0f m) — disarming must hand the round back to rules the defence beats", m.radar.Least)
	}

	// The full defence, radiating: HOJ eats the beam and the chaff. The
	// quiet control of this same defence is TestChaffServer's.
	i, shooter, target = build()
	target.latest.Jammer = true
	if !i.fox3(0, shooter, false) {
		t.Fatalf("launch refused")
	}
	m = i.flying[0]
	defending = false
	for step := 0; step < 240*90 && len(i.flying) > 0; step++ {
		dt := 1.0 / 240
		target.loud = target.latest.Jammer && shooter.emitter == 2
		if m.radar.Phase >= 2 || m.radar.Beacon {
			defending = true
		}
		if defending {
			sight := target.model.State.Position.Subtract(m.radar.Position).Normalize()
			beam := flight.Vec3{X: -sight.Z, Z: sight.X}
			if beam.Dot(target.model.State.Velocity) < 0 {
				beam = beam.Scale(-1)
			}
			target.model.State.Velocity = beam.Scale(280)
			if target.clouded > 1e8 {
				target.flared = 0
				target.cloud = target.model.State.Position
				target.clouded = 0
			}
		}
		target.model.State.Position = target.model.State.Position.Add(target.model.State.Velocity.Scale(dt))
		target.clouded += dt
		i.pursue(dt, uint64(100+step))
		if !target.alive {
			break
		}
	}
	if m.radar.Least > round.Fuse {
		t.Fatalf("the radiating defender's beam-and-chaff defence still worked: closest %.0f m — HOJ must override it", m.radar.Least)
	}
}

// TestAmraamAlongTheNose: an AIM-120 leaves along the NOSE, as the client fires
// it - off a wing rail at the jet's speed and the launcher's 30 m/s, off a cheek
// ejector at the speed and 15 m/s punched 8 m/s down - and the DLZ is drawn for
// the next round as it will leave (fired). Drawn for a round leaving along the
// flight path at the jet's own speed, the no-escape range came out 14 km short
// of the round single player flies, and fox3 fired a third round, the flight
// path plus 30 m/s along the nose, that matched neither.
func TestAmraamAlongTheNose(t *testing.T) {
	i := &instance{aircraft: map[int]*craft{}, environment: flight.Environment{Frame: scene, Chart: scene, Seed: 1}, missiles: true}
	for _, slot := range []int{0, 1} {
		m := flight.New(aircraft.Get("fa18c"), i.environment, flight.World{Sea: 0})
		m.State = flight.Level(m, flight.Vec3{Y: 7000}, flight.Vec3{X: 1}, 250, 2500)
		a := &craft{model: m, alive: true, lock: -1, loadout: stores_grant(map[string]any{
			"2": map[string]any{"fixture": "rail", "stores": []any{"120c"}},
			"4": map[string]any{"fixture": "rail", "stores": []any{"120c"}},
		}, "open")}
		a.arm(load("open", true))
		i.aircraft[slot] = a
	}
	shooter, target := i.aircraft[0], i.aircraft[1]
	pitch := 10 * math.Pi / 180
	nose := flight.Vec3{X: math.Cos(pitch), Y: math.Sin(pitch)}
	shooter.model.State.Velocity = flight.Vec3{X: 250}
	shooter.model.State.Attitude = flight.Basis(nose, flight.Vec3{X: -math.Sin(pitch), Y: math.Cos(pitch)})
	target.model.State.Position, target.model.State.Velocity = flight.Vec3{X: 30000, Y: 7000}, flight.Vec3{X: -250}
	shooter.emitter, shooter.lock = 2, 1
	him := round.Target{Position: target.model.State.Position, Velocity: target.model.State.Velocity}
	honest := round.Ladder(fired(shooter), him, flight.Environment{Frame: scene, Chart: scene}, 0)
	for k, want := range []struct {
		station string
		launch  flight.Vec3
	}{
		{"cheek ejector", nose.Scale(265).Add(flight.Vec3{Y: -8})},
		{"wing rail", nose.Scale(280)},
	} {
		drawn := fired(shooter).Velocity
		if !i.fox3(0, shooter, false) || len(i.flying) != k+1 {
			t.Fatalf("%s: a locked shooter could not launch", want.station)
		}
		shooter.amraams--
		launched := i.flying[k].velocity
		if launched.Subtract(want.launch).Length() > 0.5 {
			t.Errorf("%s: the round left at %+v, want %+v", want.station, launched, want.launch)
		}
		if drawn.Subtract(launched).Length() > 1e-6 {
			t.Errorf("%s: the DLZ was drawn for a round leaving at %+v, and fox3 fired one at %+v", want.station, drawn, launched)
		}
	}
	path := round.Ladder(round.Target{Position: shooter.model.State.Position, Velocity: shooter.model.State.Velocity}, him, flight.Environment{Frame: scene, Chart: scene}, 0)
	if honest.Escape < path.Escape+5000 {
		t.Errorf("the no-escape range barely moved off the flight path (%.0f m against %.0f m): the control is not a control", honest.Escape, path.Escape)
	}
}

// TestSeparation (#32): the BVR spawn distance is DERIVED from the round's
// own ladder — head-on Rmax at the spawn state plus the commit buffer — so a
// flight-model retune moves the match geometry automatically. This pins the
// relationship and the sanity band, not a number: just outside Rmax, a few
// seconds of closing before either can shoot.
func TestSeparation(t *testing.T) {
	ladder := round.Ladder(
		round.Target{Position: flight.Vec3{Y: bvraltitude}, Velocity: rail(flight.Vec3{X: 1}, bvrspeed)},
		round.Target{Position: flight.Vec3{X: 60000, Y: bvraltitude}, Velocity: flight.Vec3{X: -bvrspeed}},
		flight.Environment{Frame: scene, Chart: scene}, 0,
	)
	apart := separation()
	if apart != ladder.Max+commit {
		t.Fatalf("separation %.0f is not head-on Rmax (%.0f) plus the commit buffer (%.0f)", apart, ladder.Max, commit)
	}
	if apart < 45000 || apart > 120000 {
		t.Fatalf("separation %.0f m outside the sanity band — the ladder or the spawn state moved a long way", apart)
	}
	// Neither can shoot at spawn, and the start is not far beyond: the pair
	// closes for some seconds, not a minute, before either is inside Rmax.
	if organise := commit / (2 * bvrspeed); organise < 5 || organise > 10 {
		t.Fatalf("the commit buffer gives %.1f s of closing before Rmax, want 5-10", organise)
	}
}

// TestOpening (#46): a BVR joust's start is drawn from a seed - each block
// inside 15,000-35,000 ft, and each jet's own speed and its own flank, drawn
// evenly from nose on to 45 degrees either way, inside the radar's scan
// (#319) - and opens far enough apart that neither jet starts inside the
// other's Rmax, and near enough that a fair share start inside both radars'
// reach.
func TestOpening(t *testing.T) {
	if testing.Short() {
		t.Skip("seconds of simulated flight: the full suite (make test) runs it")
	}
	if Draw(7) != Draw(7) {
		t.Fatal("one seed drew two openings: a match and its client would disagree")
	}
	split, blind, weaker := 0, 0, 0.0       // starts with one jet beyond the other's radar, and the weaker radar's odds on the mean
	nose, aside, apart, paced := 0, 0, 0, 0 // flanks inside 5 degrees, flanks 5-20 degrees, pairs whose flanks differ by more than 5 degrees, pairs whose speeds differ by more than 10 m/s
	var right [2]int                        // flanks turned toward +Z, by slot
	var quarters [4]int                     // the line's bearing by quadrant (#295)
	for seed := uint64(1); seed <= 300; seed++ {
		o := Draw(seed)
		if o.Bearing < 0 || o.Bearing >= 2*math.Pi {
			t.Fatalf("seed %d: bearing %.3f rad outside a turn", seed, o.Bearing)
		}
		quarters[int(o.Bearing/(math.Pi/2))]++
		for _, h := range o.Altitude {
			if h < 4572 || h > 10668 {
				t.Fatalf("seed %d: block %.0f m outside 15,000-35,000 ft", seed, h)
			}
		}
		for slot := 0; slot < 2; slot++ {
			if o.Speed[slot] < 230 || o.Speed[slot] > 290 {
				t.Fatalf("seed %d: slot %d's speed %.0f m/s outside 230-290", seed, slot, o.Speed[slot])
			}
			f := math.Abs(o.Flank[slot])
			if f > math.Pi/4+1e-9 {
				t.Fatalf("seed %d: slot %d's flank %.1f deg, past 45", seed, slot, f*180/math.Pi)
			}
			switch {
			case f < math.Pi/36:
				nose++
			case f < math.Pi/9:
				aside++
			}
			if o.Flank[slot] > 0 {
				right[slot]++
			}
		}
		if math.Abs(o.Flank[0]-o.Flank[1]) > math.Pi/36 {
			apart++
		}
		if math.Abs(o.Speed[0]-o.Speed[1]) > 10 {
			paced++
		}
		zero, one := o.state(0, o.Apart), o.state(1, o.Apart)
		// The line runs through the arena's middle along the bearing, slot 0's
		// end on it and slot 1's opposite, the separation apart.
		along := flight.Vec3{X: math.Cos(o.Bearing), Z: math.Sin(o.Bearing)}
		middle := zero.Position.Add(one.Position).Scale(0.5)
		if level := (flight.Vec3{X: zero.Position.X, Z: zero.Position.Z}); math.Hypot(middle.X, middle.Z) > 1e-6 || level.Normalize().Dot(along) < 1-1e-9 || math.Abs(2*level.Length()-o.Apart) > 1e-6 {
			t.Fatalf("seed %d: the ends %+v and %+v do not lie %.0f m apart along bearing %.3f", seed, zero.Position, one.Position, o.Apart, o.Bearing)
		}
		for slot, end := range [][2]round.Target{{zero, one}, {one, zero}} {
			sight := end[1].Position.Subtract(end[0].Position)
			sight.Y = 0
			flank := math.Abs(o.Flank[slot])
			if off := math.Acos(math.Min(1, sight.Normalize().Dot(end[0].Velocity.Normalize()))); math.Abs(off-flank) > 1e-6 {
				t.Fatalf("seed %d: slot %d sees the other %.1f deg off its nose, not its %.1f flank", seed, slot, off*180/math.Pi, flank*180/math.Pi)
			}
			if math.Cos(flank) < round.Gimbal {
				t.Fatalf("seed %d: slot %d starts with the other jet %.0f deg off its nose, outside the radar's scan", seed, slot, flank*180/math.Pi)
			}
			if through := end[0].Velocity.Length(); math.Abs(through-o.Speed[slot]) > 1e-9 {
				t.Fatalf("seed %d: slot %d starts at %.1f m/s, not its drawn %.1f", seed, slot, through, o.Speed[slot])
			}
		}
		low := 1.0 // the weaker of the two radars' odds of painting the other from the first look (hunt.go detection)
		for slot := 0; slot < 2; slot++ {
			me, him := o.state(slot, o.Apart), o.state(1-slot, o.Apart)
			line := him.Position.Subtract(me.Position).Normalize()
			low = math.Min(low, probability(o.Apart, extent(line, him.Velocity, round.Clutter(flight.Environment{Frame: scene}, me.Position, him.Position)))) // the opening is charted in the scene
		}
		weaker += low / 300
		if low == 0 {
			blind++
		}
		if math.Abs(o.Altitude[0]-o.Altitude[1]) > 1500 {
			split++
		}
		for slot := 0; slot < 2; slot++ {
			if reach := round.Ladder(o.shooter(slot, o.Apart), o.state(1-slot, o.Apart), flight.Environment{Frame: scene, Chart: scene}, 0).Max; o.Apart < reach+commit-1 {
				t.Fatalf("seed %d: slot %d's Rmax %.0f m plus the commit buffer reaches past the %.0f m apart", seed, slot, reach, o.Apart)
			}
		}
	}
	// Drawn evenly over 0-45 degrees, a ninth of the 600 flanks lie inside 5
	// degrees of the line and a third between 5 and 20: the old draw put a
	// third exactly on it and none between.
	if nose > 110 {
		t.Errorf("%d of 600 flanks inside 5 degrees of the line, want about 67: the nose-on start is predictable", nose)
	}
	if aside < 140 {
		t.Errorf("only %d of 600 flanks between 5 and 20 degrees, want about 200", aside)
	}
	for slot, n := range right {
		if n < 110 || n > 190 {
			t.Errorf("slot %d turned toward +Z in %d of 300 starts, want about half", slot, n)
		}
	}
	// Each jet draws its own: the two flanks and the two speeds differ.
	if apart < 220 {
		t.Errorf("the two flanks differ by more than 5 degrees in only %d of 300 starts, want about 268", apart)
	}
	if paced < 160 {
		t.Errorf("the two speeds differ by more than 10 m/s in only %d of 300 starts, want about 208", paced)
	}
	for quarter, n := range quarters {
		if n < 50 {
			t.Errorf("only %d of 300 lines laid in the %d-%d degree quarter: the bandit's bearing is predictable", n, quarter*90, quarter*90+90)
		}
	}
	if split < 150 {
		t.Errorf("only %d of 300 starts split the blocks by more than 1,500 m", split)
	}
	// Just outside Rmax the radars paint about a third of their first looks:
	// the published range is where half do. Judged by the weaker radar of each
	// pair, as each jet's own flank and speed (#319) set its own odds: 0.31 on
	// the mean, and 32 of 300 starts with one jet beyond the other's reach until
	// the range closes (0.36 and 50 when both shared one flank and speed).
	if weaker < 0.28 {
		t.Errorf("the weaker radar paints %.2f of its first looks on the mean, want about 0.31: the starts have drifted beyond the radars' reach", weaker)
	}
	if blind > 60 {
		t.Errorf("%d of 300 starts put one jet beyond the other's radar, want about 32", blind)
	}
	if h := headon(); h.Altitude != [2]float64{bvraltitude, bvraltitude} || h.Speed != [2]float64{bvrspeed, bvrspeed} || h.Flank != [2]float64{} || h.Bearing != 0 || h.Apart != separation() {
		t.Errorf("the pinned head-on start moved: %+v", h)
	}
}

// TestOpeningSpawn: a BVR joust spawns its pair on the drawn opening, or on
// the classic head-on block when "opening": "head" pins it.
func TestOpeningSpawn(t *testing.T) {
	seed := uint64(11)
	for o := Draw(seed); math.Abs(o.Flank[0]-o.Flank[1]) < 0.1 || math.Abs(o.Speed[0]-o.Speed[1]) < 10; o = Draw(seed) { // each jet on its own flank and speed, so a spawn that swapped or shared them is seen
		if seed++; seed > 100 {
			t.Fatal("no seed from 11 to 100 draws the two jets their own flanks and speeds")
		}
	}
	joust := func(extra map[string]any) (*instance, [2]*flight.State) {
		parameters := map[string]any{"missiles": true, "start": "bvr", "bots": map[string]any{"novice": 1.0, "expert": 1.0}}
		for k, v := range extra {
			parameters[k] = v
		}
		made, err := (&Air{}).Create(game.Session{Identifier: "opening", Game: "air", Mode: "joust", Seed: seed, Parameters: parameters})
		if err != nil {
			t.Fatal(err)
		}
		i := made.(*instance)
		t.Cleanup(i.Close)
		var pair [2]*flight.State // by slot parity, as bvr() places them
		for _, s := range i.slots() {
			if a := i.aircraft[s]; a != nil && a.model != nil {
				pair[s%2] = &a.model.State
			}
		}
		if pair[0] == nil || pair[1] == nil {
			t.Fatal("the joust pair does not hold an even and an odd slot")
		}
		return i, pair
	}
	i, pair := joust(nil)
	o := Draw(i.environment.Seed)
	if i.opening != o || i.apart != o.Apart {
		t.Fatalf("the joust opened on %+v, apart %.0f; the seed draws %+v", i.opening, i.apart, o)
	}
	// The drawn heading and speed are the jets' through the air: the match's wind
	// carries them on it.
	through := func(i *instance, st *flight.State) flight.Vec3 {
		return st.Velocity.Subtract(flight.Wind(st.Position, st.Time, i.environment))
	}
	for slot, st := range pair {
		want := o.state(slot, o.Apart)
		if st.Position.Subtract(want.Position).Length() > 1 {
			t.Errorf("slot %d spawned at %+v, want %+v", slot, st.Position, want.Position)
		}
		if heading := through(i, st).Normalize(); heading.Dot(want.Velocity.Normalize()) < 0.999 {
			t.Errorf("slot %d spawned heading %+v through the air, want %+v", slot, heading, want.Velocity.Normalize())
		}
		if speed := through(i, st).Length(); math.Abs(speed-o.Speed[slot]) > 0.5 {
			t.Errorf("slot %d spawned at %.1f m/s through the air, want its drawn %.1f", slot, speed, o.Speed[slot])
		}
	}
	i, pair = joust(map[string]any{"opening": "head"})
	if i.opening != headon() || pair[0].Position.Y != bvraltitude || pair[1].Position.Y != bvraltitude || math.Abs(through(i, pair[0]).Length()-bvrspeed) > 0.5 {
		t.Errorf(`"opening": "head" did not pin the classic start: %+v, blocks %.0f/%.0f`, i.opening, pair[0].Position.Y, pair[1].Position.Y)
	}
}

// TestWeaponsGrant (#32): the three loadout classes clamp at the grant —
// guns strips everything, Fox 2 keeps the heaters and the tank, open keeps
// the lot.
func TestWeaponsGrant(t *testing.T) {
	request := map[string]any{
		"1": map[string]any{"fixture": "rail", "stores": []any{"9m"}},
		"2": map[string]any{"fixture": "twin", "stores": []any{"120c", "9m"}},
		"4": map[string]any{"fixture": "rail", "stores": []any{"120c"}},
		"5": map[string]any{"fixture": "pylon", "stores": []any{"tank"}},
		"9": map[string]any{"fixture": "rail", "stores": []any{"9m"}},
	}
	open := stores_grant(request, "open")
	if len(stores_amraams(open)) != 2 || len(stores_rounds(open)) != 3 {
		t.Fatalf("open kept %d AMRAAMs / %d heaters, want 2 / 3", len(stores_amraams(open)), len(stores_rounds(open)))
	}
	fox2 := stores_grant(request, "fox2")
	if len(stores_amraams(fox2)) != 0 {
		t.Fatalf("fox2 kept %d AMRAAMs", len(stores_amraams(fox2)))
	}
	if len(stores_rounds(fox2)) != 3 {
		t.Fatalf("fox2 kept %d heaters, want 3", len(stores_rounds(fox2)))
	}
	if fox2["5"].Stores[0] != "tank" || fox2["2"].Fixture != "twin" {
		t.Fatalf("fox2 stripped the tank or the fixture")
	}
	guns := stores_grant(request, "guns")
	if len(stores_amraams(guns)) != 0 || len(stores_rounds(guns)) != 0 {
		t.Fatalf("guns kept missiles")
	}
	if guns["5"].Stores[0] != "tank" {
		t.Fatalf("guns stripped the tank")
	}
}

// strike is a request for four BLU-111s on the wing pylons, with the tips.
func strike() map[string]any {
	bomb := func() map[string]any { return map[string]any{"fixture": "pylon", "stores": []any{"blu111"}} }
	rail := func() map[string]any { return map[string]any{"fixture": "rail", "stores": []any{"9m"}} }
	return map[string]any{"1": rail(), "2": bomb(), "3": bomb(), "7": bomb(), "8": bomb(), "9": rail()}
}

// TestGroundStores: the BLU-111 (on its conical fin or its retarding fin),
// BLU-110 and BLU-117 hang singly on a wing pylon's BRU-32,
// stations 2, 3, 7 and 8, and nowhere else; the outboard stations' pylon
// carries nothing but air-to-ground stores; each entry resolves to the store
// on its station's point; and a station of them jettisons like any other.
func TestGroundStores(t *testing.T) {
	if !slices.Contains(stores_fixtures(2), "pylon") || !slices.Contains(stores_fixtures(8), "pylon") {
		t.Fatalf("the outboard stations offer no pylon: %v", stores_fixtures(2))
	}
	for _, station := range []int{2, 3, 7, 8} {
		for _, bomb := range []string{"blu111", "bsu86", "gbu38", "gbu12", "blu110", "gbu32", "gbu16", "blu117", "gbu31", "gbu10"} {
			if !stores_option(station, "pylon", bomb) {
				t.Errorf("station %d's pylon refuses a %s", station, bomb)
			}
		}
	}
	for _, c := range []struct {
		station int
		fixture string
	}{{5, "pylon"}, {2, "rail"}, {2, "twin"}, {3, "twin"}, {4, "rail"}, {1, "rail"}} {
		for _, bomb := range []string{"blu111", "bsu86", "gbu38", "gbu12", "blu110", "gbu32", "gbu16", "blu117", "gbu31", "gbu10"} {
			if stores_option(c.station, c.fixture, bomb) {
				t.Errorf("station %d's %s takes a %s", c.station, c.fixture, bomb)
			}
		}
	}
	for _, store := range []string{"tank", "9m", "120c"} {
		if stores_option(2, "pylon", store) || stores_option(8, "pylon", store) {
			t.Errorf("an outboard pylon takes a %s", store)
		}
		if store == "tank" && !stores_option(3, "pylon", store) {
			t.Errorf("the inboard pylon lost its tank")
		}
	}
	lo := stores_grant(strike(), "open")
	frame := aircraft.Get("fa18c")
	for _, station := range []int{2, 3, 7, 8} {
		key := strconv.Itoa(station)
		names := stores_entries(station, lo[key])
		want := []string{"pylon" + key, "blu111" + key}
		if !slices.Equal(names, want) {
			t.Fatalf("station %d names %v, want %v", station, names, want)
		}
		point, store, ok := frame.Resolve(want[1])
		if !ok || frame.Points[point].Station != station || frame.Stores[store].Name != "blu111" {
			t.Fatalf("%q is no BLU-111 on station %d", want[1], station)
		}
		if stores_fitting(lo)[point] != store {
			t.Fatalf("the fitting hangs %d on %q's point, want the BLU-111's %d", stores_fitting(lo)[point], want[1], store)
		}
	}
	if !stores_occupied(lo, 2, "stores") {
		t.Fatal("a station carrying a bomb reads empty to the jettison")
	}
	dropped := stores_jettison(lo, 2, "stores")
	if dropped["2"].Fixture != "pylon" || dropped["2"].Stores[0] != "" {
		t.Fatalf("STORES left station 2 as %+v, want its pylon empty", dropped["2"])
	}
	if racked := stores_jettison(lo, 3, "rack"); racked["3"].Fixture != "" {
		t.Fatalf("RACK/LCHR left station 3 as %+v", racked["3"])
	}
}

// TestGroundGrant: only a match open to air-to-ground grants its stores,
// at the join and again at every respawn; one that is not takes them, and the
// outboard pylons that carried them, leaving the rest of the loadout; the
// weapons class, which rules the missiles, leaves the bombs alone.
func TestGroundGrant(t *testing.T) {
	bombs := func(lo loadout) int {
		n := 0
		for _, s := range lo {
			for _, id := range s.Stores {
				if id == "blu111" {
					n++
				}
			}
		}
		return n
	}
	for _, c := range []struct {
		name    string
		rules   map[string]any
		bombs   int
		pylons  bool
		heaters int
	}{
		{"an air-to-ground match", map[string]any{"ground": true, "weapons": "open"}, 4, true, 2},
		{"an air-to-air match", map[string]any{"weapons": "open"}, 0, false, 2},
		{"an air-to-ground guns match", map[string]any{"ground": true, "weapons": "guns"}, 4, true, 0},
	} {
		i := build(t, "furball", c.rules, 0)
		if _, err := i.Join(game.Player{Name: "human", Slot: 0, Stores: strike()}); err != nil {
			t.Fatal(err)
		}
		a := i.aircraft[0]
		check := func(when string) {
			if got := bombs(a.loadout); got != c.bombs {
				t.Errorf("%s %s: %d bombs, want %d", c.name, when, got, c.bombs)
			}
			if got := a.loadout["2"].Fixture == "pylon"; got != c.pylons {
				t.Errorf("%s %s: station 2's fixture %q", c.name, when, a.loadout["2"].Fixture)
			}
			if a.loadout["3"].Fixture != "pylon" {
				t.Errorf("%s %s: the inboard pylon went with its bomb", c.name, when)
			}
			if got := len(stores_rounds(a.loadout)); got != c.heaters {
				t.Errorf("%s %s: %d heaters, want %d", c.name, when, got, c.heaters)
			}
		}
		check("at the join")
		a.loadout = stores_grant(strike(), "open") // what a jettison could not have hung
		i.regrant(0, a)
		check("at a respawn")
	}
}

// TestBvrJoust (#32): the BVR start spawns the pair head-on across the
// derived separation, organised and WEAPONS FREE from the first tick — the
// distance is the hold. The merge joust keeps its 3/9 gate untouched.
func TestBvrJoust(t *testing.T) {
	make_joust := func(start string) *instance {
		parameters := map[string]any{"missiles": true}
		if start != "" {
			parameters["start"] = start
			parameters["opening"] = "head" // the classic start; TestOpeningSpawn covers the drawn one
		}
		made, err := (&Air{}).Create(game.Session{Mode: "joust", Seed: 7, Parameters: parameters})
		if err != nil {
			t.Fatalf("create: %v", err)
		}
		i := made.(*instance)
		if _, err := i.Join(game.Player{Name: "one", Slot: 0}); err != nil {
			t.Fatalf("join one: %v", err)
		}
		if _, err := i.Join(game.Player{Name: "two", Slot: 1}); err != nil {
			t.Fatalf("join two: %v", err)
		}
		return i
	}

	bvr := make_joust("bvr")
	a, b := bvr.aircraft[0], bvr.aircraft[1]
	apart := bvr.span(a.model, b.model)
	if math.Abs(apart-separation()) > 1000 {
		t.Fatalf("BVR pair spawned %.0f m apart, want the derived %.0f", apart, separation())
	}
	if !bvr.free() {
		t.Fatalf("the BVR joust held weapons — the separation is the hold")
	}
	if a.model.State.Position.Y < bvraltitude-200 || a.model.State.Position.Y > bvraltitude+200 {
		t.Fatalf("BVR spawn altitude %.0f, want the block at %.0f", a.model.State.Position.Y, bvraltitude)
	}
	// Head-on: each nose points at the other jet.
	sight, _ := bvr.bearing(a.model.State.Position, b.model.State.Position)
	if sight.Dot(a.model.State.Attitude.Rotate(flight.Vec3{X: 1})) < 0.98 {
		t.Fatalf("the BVR pair did not spawn pointed at each other")
	}

	merge := make_joust("")
	if merge.free() {
		t.Fatalf("the merge joust freed weapons before the 3/9 crossing")
	}
	if d := merge.span(merge.aircraft[0].model, merge.aircraft[1].model); d > 3*ring {
		t.Fatalf("the merge joust spawned %.0f m apart — the BVR change leaked into it", d)
	}
}

// TestSpaced (#32): spaced open respawns re-enter half the separation from
// the fight's centre of mass, approaching it; anchored team spawns hold each
// side at its own anchor, the full separation from the other's.
// TestSpaced: the anchored-sides rule, and what an open match does instead of
// it. The flag once spaced open re-entries at half the derived separation;
// arrivals there are now placed clear of the fight (spawn_test.go covers the
// placement itself, this covers the real Join path and the teams anchors).
func TestSpaced(t *testing.T) {
	made, err := (&Air{}).Create(game.Session{Mode: "furball", Seed: 7, Parameters: map[string]any{"missiles": true, "spaced": true}})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	i := made.(*instance)
	if _, err := i.Join(game.Player{Name: "one", Slot: 0}); err != nil {
		t.Fatalf("join: %v", err)
	}
	if _, err := i.Join(game.Player{Name: "two", Slot: 1}); err != nil {
		t.Fatalf("join: %v", err)
	}
	// "spaced" is a TEAMS rule now: it anchors the two walls, and an open
	// match ignores it, because every arrival there is placed clear of the
	// fight and pointed at it whether the flag is set or not. The second
	// joiner therefore enters at the gun clearance, not the half-separation
	// this once asserted - close enough that the fight is a turn away, far
	// enough that nobody arrives inside a pipper.
	a, b := i.aircraft[0], i.aircraft[1]
	d := i.span(a.model, b.model)
	if d < clearance || d > 4*clearance {
		t.Fatalf("the second joiner entered %.0f m from the first, want between %.0f and %.0f", d, clearance, 4*clearance)
	}
	sight, _ := i.bearing(b.model.State.Position, a.model.State.Position)
	if sight.Dot(b.model.State.Attitude.Rotate(flight.Vec3{X: 1})) < 0.9 {
		t.Fatalf("the entry does not approach the fight")
	}

	teams, err := (&Air{}).Create(game.Session{Mode: "teams", Seed: 7, Parameters: map[string]any{"missiles": true, "spaced": true}})
	if err != nil {
		t.Fatalf("create teams: %v", err)
	}
	ti := teams.(*instance)
	if _, err := ti.Join(game.Player{Name: "red", Slot: 0}); err != nil {
		t.Fatalf("join red: %v", err)
	}
	if _, err := ti.Join(game.Player{Name: "blue", Slot: 1}); err != nil {
		t.Fatalf("join blue: %v", err)
	}
	red, blue := ti.aircraft[0], ti.aircraft[1]
	if red.team == blue.team {
		t.Fatalf("the pair landed on one side (%s/%s)", red.team, blue.team)
	}
	if d := ti.span(red.model, blue.model); math.Abs(d-separation()) > 5000 {
		t.Fatalf("anchored walls %.0f m apart, want ~%.0f", d, separation())
	}
}

// TestPromote: a round moves to the head of the rounds still carried, the
// rounds already fired keep their places, and a round already away or never
// carried leaves the order alone.
func TestPromote(t *testing.T) {
	order := []string{"9m9", "9m1", "9m8a", "9m2a"}
	cases := []struct {
		fired int
		name  string
		want  []string
	}{
		{0, "9m2a", []string{"9m2a", "9m9", "9m1", "9m8a"}},
		{1, "9m8a", []string{"9m9", "9m8a", "9m1", "9m2a"}},
		{1, "9m1", []string{"9m9", "9m1", "9m8a", "9m2a"}},
		{2, "9m9", []string{"9m9", "9m1", "9m8a", "9m2a"}}, // already fired
		{0, "120c4", []string{"9m9", "9m1", "9m8a", "9m2a"}},
	}
	for _, c := range cases {
		got := promote(order, c.fired, c.name)
		if len(got) != len(c.want) {
			t.Fatalf("promote(%d, %s) = %v, want %v", c.fired, c.name, got, c.want)
		}
		for k := range got {
			if got[k] != c.want[k] {
				t.Fatalf("promote(%d, %s) = %v, want %v", c.fired, c.name, got, c.want)
			}
		}
	}
	if order[0] != "9m9" || order[3] != "9m2a" {
		t.Fatalf("promote rewrote its argument: %v", order)
	}
}

// burning is a two-jet arena for the store-fire tests: slot 0 carries the
// given stations, slot 1 flies 20 km ahead of it, outside every seeker.
func burning(stations map[string]any) (*instance, *craft) {
	i := &instance{aircraft: map[int]*craft{}, environment: flight.Environment{Frame: scene, Chart: scene, Seed: 1}, missiles: true, started: true}
	for _, slot := range []int{0, 1} {
		m := flight.New(aircraft.Get("fa18c"), i.environment, flight.World{Sea: 0})
		m.State = flight.Level(m, flight.Vec3{Y: 8000}, flight.Vec3{X: 1}, 260, 2500)
		a := &craft{model: m, alive: true, lock: -1, loadout: stores_grant(stations, "open")}
		a.arm(load("open", true))
		a.rearm()
		a.release = 1e9
		i.aircraft[slot] = a
	}
	i.aircraft[1].model.State.Position = flight.Vec3{X: -20000, Y: 8000}
	return i, i.aircraft[0]
}

// catalog is the fa18c catalog index of a store.
func catalog(t *testing.T, name string) int {
	t.Helper()
	point, _, ok := aircraft.Get("fa18c").Resolve(name)
	if !ok {
		t.Fatalf("no store %q in the catalogue", name)
	}
	return point
}

// TestStoreIgnited: a round whose motor catches fire on the rail goes to the
// head of the launch order and every client is told which; the trigger then
// fires it off with nothing in the seeker, its bit clears in the attach mask
// so the fire goes out, and the rounds behind it stay on their rails. A round
// that is not burning still needs a target.
func TestStoreIgnited(t *testing.T) {
	press := func(i *instance, tick uint64) {
		i.Step(tick, map[int][]game.Input{0: {{Sequence: uint32(tick), Data: map[string]any{"missile": true}}}})
	}
	i, a := burning(fox2())
	store := catalog(t, "9m2a")
	i.raise(0, battle.Event{Kind: "store", Engine: -1, Surface: -1, Store: store})
	if got := a.sequence().heaters; got[0] != "9m2a" {
		t.Fatalf("the burning round did not go first: %v", got)
	}
	told := false
	for _, event := range i.Events() {
		if event["kind"] == "store" && event["slot"] == 0 && event["name"] == "9m2a" {
			told = true
		}
	}
	if !told {
		t.Fatalf("the clients were not told which round is burning")
	}
	a.condition.Cook[store] = 15
	press(i, 2)
	if len(i.flying) != 1 || i.flying[0].target != -1 || a.missiles != 3 {
		t.Fatalf("the burning round: %d away, %d left; want it fired off unguided", len(i.flying), a.missiles)
	}
	attached := a.model.Attached()
	if attached&(1<<uint(store)) != 0 {
		t.Fatalf("the burning round left but its bit is still attached")
	}
	if attached&(1<<uint(catalog(t, "9m9"))) == 0 {
		t.Fatalf("the round the burning one jumped left with it")
	}
	i.Step(3, nil)
	if a.condition.Cook[store] != 0 {
		t.Fatalf("the fire stayed lit on an empty rail: %.1f s", a.condition.Cook[store])
	}
}

// TestHeaterUnguided: a pilot's press with nothing in the seeker sends the
// round unguided, as the client's trigger does and spends it from the rail; a
// bot with nothing in its seeker and nothing burning holds it.
func TestHeaterUnguided(t *testing.T) {
	i, a := burning(fox2())
	i.Step(1, map[int][]game.Input{0: {{Sequence: 1, Data: map[string]any{"missile": true}}}})
	if len(i.flying) != 1 || i.flying[0].target != -1 || a.missiles != 3 {
		t.Fatalf("a press with nothing in the seeker: %d away, %d left; want one round away unguided", len(i.flying), a.missiles)
	}
	if a.model.Attached()&(1<<uint(catalog(t, "9m9"))) != 0 {
		t.Fatalf("the round left but its rail still carries it")
	}
	i, a = burning(fox2())
	a.bot, a.brain = true, mind("expert")
	a.arm(load("open", true))
	if i.launch(0, a, false) {
		t.Fatalf("a bot launched with nothing in its seeker and nothing burning")
	}
}

// TestStoreAmraam: a burning AIM-120 goes off as a visual shot, with no lock
// and no visual flag, and its own bit clears.
func TestStoreAmraam(t *testing.T) {
	i, a := burning(map[string]any{
		"4": map[string]any{"fixture": "rail", "stores": []any{"120c"}},
		"6": map[string]any{"fixture": "rail", "stores": []any{"120c"}},
	})
	last := a.sequence().amraams[1]
	store := catalog(t, last)
	i.raise(0, battle.Event{Kind: "store", Engine: -1, Surface: -1, Store: store})
	a.condition.Cook[store] = 15
	i.Step(1, map[int][]game.Input{0: {{Sequence: 1, Data: map[string]any{"radar": true}}}})
	if len(i.flying) != 1 || a.amraams != 1 {
		t.Fatalf("the burning AMRAAM: %d away, %d left; want it fired off", len(i.flying), a.amraams)
	}
	if a.model.Attached()&(1<<uint(store)) != 0 {
		t.Fatalf("the burning AMRAAM %s left but its bit is still attached", last)
	}
}

// TestStoreOrder: the attach mask follows the craft's own launch order once a
// round has jumped the queue, and a jettison keeps that order less the rounds
// that went with their stations.
func TestStoreOrder(t *testing.T) {
	i, a := burning(fox2())
	bit := func(name string) uint64 { return 1 << uint(catalog(t, name)) }
	a.missiles = 3 // 9m9 away
	a.lead("9m2a")
	if got := a.sequence().heaters; got[0] != "9m9" || got[1] != "9m2a" {
		t.Fatalf("the burning round took the place of one already fired: %v", got)
	}
	mask := a.attach()
	if mask&bit("9m9") != 0 || mask&bit("9m2a") == 0 || mask&bit("9m1") == 0 {
		t.Fatalf("the mask %b does not follow the launch order", mask)
	}
	a.missiles = 2
	if mask := a.attach(); mask&bit("9m2a") != 0 || mask&bit("9m1") == 0 {
		t.Fatalf("the second round away was not the burning one: %b", mask)
	}
	a.missiles = 3
	a.order = nil
	a.lead("9m8a")
	i.Jettison(0, []game.Departure{{Station: 2, What: "stores"}})
	got := a.sequence().heaters
	if a.missiles != 2 || len(got) != 3 || got[1] != "9m8a" || next(got, a.missiles) != "9m8a" {
		t.Fatalf("after the jettison: %d left, order %v; want 2 left with 9m8 next", a.missiles, got)
	}
}

// TestJettisonLastsOneLife: the stores a jettison sheds come back when the jet
// respawns, as every spawn is a fresh, full grant (#17), and the roster says so
// for the other clients to hang them again. A respawn with nothing shed tells
// the roster nothing.
func TestJettisonLastsOneLife(t *testing.T) {
	made, err := New().Create(game.Session{Identifier: "regrant", Game: "air", Mode: "furball", Capacity: 4, Seed: 7,
		Parameters: map[string]any{"weapons": "fox2"}})
	if err != nil {
		t.Fatal(err)
	}
	i := made.(*instance)
	defer i.Close()
	if _, err := i.Join(game.Player{Name: "human", Slot: 0, Stores: fox2()}); err != nil {
		t.Fatal(err)
	}
	a := i.aircraft[0]
	full := len(stores_rounds(a.loadout))
	respawn := func() (rostered map[string]any) {
		a.alive, a.wait = false, 0
		i.events = i.events[:0]
		i.Step(1, nil)
		if !a.alive {
			t.Fatal("the jet did not respawn")
		}
		for _, e := range i.events {
			if e["kind"] == "roster" && e["slot"] == 0 {
				rostered = e
			}
		}
		return rostered
	}
	if e := respawn(); e != nil {
		t.Errorf("a respawn with nothing jettisoned put the jet on the roster again: %v", e)
	}
	a.release = 1e9
	i.Jettison(0, []game.Departure{{Station: 2, What: "stores"}})
	if got := len(stores_rounds(a.loadout)); got != full-1 {
		t.Fatalf("the jettison left %d rounds of %d, want one gone", got, full)
	}
	e := respawn()
	if got := len(stores_rounds(a.loadout)); got != full || a.missiles != full {
		t.Errorf("the respawn carries %d rounds on its rails and %d in its magazine, want the full %d", got, a.missiles, full)
	}
	if e == nil {
		t.Fatal("the respawn did not tell the roster its stores came back")
	}
	if stores, _ := e["stores"].(loadout); len(stores_rounds(stores)) != full {
		t.Errorf("the roster names %d rounds, want the full %d", len(stores_rounds(stores)), full)
	}
}

// TestJoustStartRegrants: the joust's start lays both jets down fresh, but it
// armed each from its current loadout, so stores a pilot jettisoned while he
// waited for his opponent stayed gone for the whole match, which has no
// respawn to give them back.
func TestJoustStartRegrants(t *testing.T) {
	made, err := New().Create(game.Session{Identifier: "joustgrant", Game: "air", Mode: "joust", Seed: 7,
		Parameters: map[string]any{"weapons": "fox2"}})
	if err != nil {
		t.Fatal(err)
	}
	i := made.(*instance)
	defer i.Close()
	if _, err := i.Join(game.Player{Name: "first", Slot: 0, Stores: fox2()}); err != nil {
		t.Fatal(err)
	}
	a := i.aircraft[0]
	full := len(stores_rounds(a.loadout))
	i.Jettison(0, []game.Departure{{Station: 2, What: "stores"}})
	if got := len(stores_rounds(a.loadout)); got != full-1 {
		t.Fatalf("the jettison while waiting left %d rounds of %d, want one gone", got, full)
	}
	i.events = i.events[:0]
	if _, err := i.Join(game.Player{Name: "second", Slot: 1, Stores: fox2()}); err != nil {
		t.Fatal(err)
	}
	if !i.started {
		t.Fatal("the joust did not start with its pair")
	}
	if got := len(stores_rounds(a.loadout)); got != full || a.missiles != full {
		t.Errorf("the first jet starts with %d rounds on its rails and %d in its magazine, want the full %d", got, a.missiles, full)
	}
	rostered := false
	for _, e := range i.events {
		if stores, _ := e["stores"].(loadout); e["kind"] == "roster" && e["slot"] == 0 && len(stores_rounds(stores)) == full {
			rostered = true
		}
	}
	if !rostered {
		t.Error("the start did not tell the roster the first jet's stores came back")
	}
}

// TestStoreVigil: a fighting bot fires a burning round off its rail once it
// sees the fire. The machine sees it at once, the expert inside a couple of
// seconds, and the novice may not see it before the warhead cooks off.
func TestStoreVigil(t *testing.T) {
	if testing.Short() {
		t.Skip("seconds of simulated flight: the full suite (make test) runs it")
	}
	const fuse = 12.0
	for _, tier := range []string{"superhuman", "expert", "intermediate", "novice"} {
		missed, seen, total := 0, 0, 0.0
		for seed := uint64(1); seed <= 40; seed++ {
			bots_live.Store(0)
			made, err := New().Create(game.Session{Identifier: "vigil", Game: "air", Mode: "furball", Capacity: 4, Seed: seed,
				Parameters: map[string]any{"weapons": "fox2", "bots": map[string]any{tier: 1.0}}})
			if err != nil {
				t.Fatal(err)
			}
			i := made.(*instance)
			var slot int
			var a *craft
			for _, s := range i.slots() {
				slot, a = s, i.aircraft[s]
			}
			name := a.sequence().heaters[3]
			store := catalog(t, name)
			a.condition.Cook[store] = fuse
			fired := -1
			for tick := uint64(1); tick < uint64(fuse*60); tick++ {
				i.Step(tick, nil)
				if a.model.Attached()&(1<<uint(store)) == 0 {
					fired = int(tick)
					break
				}
			}
			if fired < 0 {
				missed++
				continue
			}
			if a.brain.missiles != 5 || len(i.flying) != 1 || i.flying[0].shooter != slot {
				t.Fatalf("%s seed %d: the round went off with %d left and %d in the air, want 5 and its own one", tier, seed, a.brain.missiles, len(i.flying))
			}
			seen++
			total += float64(fired) / 60
		}
		mean := total / math.Max(1, float64(seen))
		t.Logf("%s: %d missed of 40, fired off after %.2f s on average", tier, missed, mean)
		switch tier {
		case "superhuman":
			if missed > 0 || mean > 0.05 {
				t.Errorf("the machine missed %d and took %.2f s, want none and at once", missed, mean)
			}
		case "expert":
			if missed > 0 || mean > 1.5 {
				t.Errorf("the expert missed %d and took %.2f s, want none and inside 1.5 s", missed, mean)
			}
		case "intermediate":
			if missed > 0 || mean < 0.8 || mean > 3 {
				t.Errorf("the intermediate missed %d and took %.2f s, want none and 0.8-3 s", missed, mean)
			}
		case "novice":
			if missed < 2 || missed > 16 || mean < 3 {
				t.Errorf("the novice missed %d of 40 and took %.2f s, want some misses and a slow eye", missed, mean)
			}
		}
	}
}

// TestStoreFox3Bot: a bot on the Fox 3 fit counts the two heaters its rails
// carry, so a burning one is the next round away and goes off its rail.
func TestStoreFox3Bot(t *testing.T) {
	bots_live.Store(0)
	made, err := New().Create(game.Session{Identifier: "vigil", Game: "air", Mode: "furball", Capacity: 4, Seed: 3,
		Parameters: map[string]any{"weapons": "open", "bots": map[string]any{"superhuman": 1.0}}})
	if err != nil {
		t.Fatal(err)
	}
	i := made.(*instance)
	var a *craft
	for _, s := range i.slots() {
		a = i.aircraft[s]
	}
	if a.brain.missiles != 2 {
		t.Fatalf("the Fox 3 bot counts %d heaters, want the 2 its rails carry", a.brain.missiles)
	}
	store := catalog(t, "9m1")
	a.condition.Cook[store] = 12
	for tick := uint64(1); tick < 60; tick++ {
		i.Step(tick, nil)
	}
	if a.model.Attached()&(1<<uint(store)) != 0 || a.brain.missiles != 1 {
		t.Fatalf("the burning 9m1 is still on its rail: %d heaters left", a.brain.missiles)
	}
	if a.model.Attached()&(1<<uint(catalog(t, "9m9"))) == 0 {
		t.Fatalf("9m9 went with the burning 9m1")
	}
}

// levelled sets a craft flying level at a height and a speed, heading east
// over where it is.
func levelled(i *instance, a *craft, height, speed float64) {
	frame := i.environment.Theatre()
	place := frame.Place(a.model.State.Position)
	place.Altitude = height
	position := frame.Position(place)
	_, level := frame.Survey(position)
	course(a, position, flight.Between(level, frame).Vector(flight.Vec3{X: speed}))
	a.model.State.Omega = flight.Vec3{}
}

// bomber joins a jet carrying the strike loadout to a match with the rules
// given, level at a height and a speed.
func bomber(t *testing.T, rules map[string]any, height, speed float64) (*instance, *craft) {
	t.Helper()
	return carrying(t, rules, height, speed, strike())
}

// carrying is bomber with the loadout given.
func carrying(t *testing.T, rules map[string]any, height, speed float64, stores map[string]any) (*instance, *craft) {
	t.Helper()
	i := build(t, "furball", rules, 0)
	if _, err := i.Join(game.Player{Name: "human", Slot: 0, Stores: stores}); err != nil {
		t.Fatal(err)
	}
	a := i.aircraft[0]
	levelled(i, a, height, speed)
	i.Events() // the join's
	return i, a
}

// released steps the match once with a sample carrying a release.
func released(i *instance, sequence uint32, request map[string]any) {
	i.Step(uint64(sequence), map[int][]game.Input{0: {{Sequence: sequence, Data: map[string]any{"throttle": 0.8, "release": request}}}})
}

// kinds counts the events of a kind and drains them.
func kinds(i *instance, kind string) []map[string]any {
	var out []map[string]any
	for _, event := range i.Events() {
		if event["kind"] == kind {
			out = append(out, event)
		}
	}
	return out
}

// TestBombRelease: in a match open to air-to-ground a release names its
// stations on its sample, and each station whose pylon holds a bomb lets it go:
// it falls from where it hung, with the fuze the program set, everyone is told
// where and how fast it left, and it comes off the loadout and the jet, which
// go on the roster once.
func TestBombRelease(t *testing.T) {
	i, a := bomber(t, map[string]any{"ground": true, "weapons": "open"}, 3000, 250)
	before := *a.model
	before.State = a.model.State
	carried := a.loadout // as an event already queued carries it
	released(i, 1, map[string]any{"stations": []any{2.0, 8.0}, "mechanical": "off", "electronic": "delay1"})
	if carried["2"].Stores[0] != "blu111" || carried["8"].Stores[0] != "blu111" {
		t.Errorf("the release changed the loadout an earlier event carries: %+v", carried)
	}
	events := i.Events()
	if len(i.bombs) != 2 {
		t.Fatalf("%d bombs falling, want 2", len(i.bombs))
	}
	var bombs, rosters int
	for _, event := range events {
		switch event["kind"] {
		case "bomb":
			bombs++
			station := event["station"].(int)
			b := i.bombs[bombs-1] // flown on through the tick it left in
			point, store, _ := a.model.Airframe.Resolve("blu111" + strconv.Itoa(station))
			want, _ := battle.Release(&before, point, store, 0, uint64(bombs), battle.Fuzing("off", "delay1"))
			if b.Number != uint64(bombs) || b.Fuze != want.Fuze || b.Store != "blu111" || b.Released != want.Released || b.Age != battle.Step {
				t.Errorf("station %d's bomb %+v, want %+v a step on", station, b, want)
			}
			p, v := event["position"].([]float64), event["velocity"].([]float64)
			if (flight.Vec3{X: p[0], Y: p[1], Z: p[2]}) != want.Position || (flight.Vec3{X: v[0], Y: v[1], Z: v[2]}) != want.Velocity || event["clock"] != want.Released || event["store"] != "blu111" || event["number"] != b.Number || event["retarded"] != false {
				t.Errorf("station %d's event %v, want it to leave from %v at %v", station, event, want.Position, want.Velocity)
			}
		case "roster":
			rosters++
		}
	}
	if bombs != 2 || rosters != 1 {
		t.Errorf("%d bomb events and %d rosters, want 2 and 1", bombs, rosters)
	}
	for _, station := range []string{"2", "8"} {
		if s := a.loadout[station]; s.Fixture != "pylon" || len(s.Stores) != 1 || s.Stores[0] != "" {
			t.Errorf("station %s after its release: %+v", station, s)
		}
	}
	for _, station := range []string{"3", "7"} {
		if s := a.loadout[station]; len(s.Stores) != 1 || s.Stores[0] != "blu111" {
			t.Errorf("station %s, not named, released: %+v", station, s)
		}
	}
	for _, name := range []string{"blu1112", "blu1118"} {
		if point, _, _ := a.model.Airframe.Resolve(name); a.model.Attached()&(1<<uint(point)) != 0 {
			t.Errorf("%s still attached to the jet", name)
		}
	}
	if point, _, _ := a.model.Airframe.Resolve("blu1113"); a.model.Attached()&(1<<uint(point)) == 0 {
		t.Errorf("blu1113 left the jet unreleased")
	}
	released(i, 2, map[string]any{"stations": []any{2.0, 8.0}, "mechanical": "off", "electronic": "delay1"})
	if len(i.bombs) != 2 || len(kinds(i, "roster")) != 0 {
		t.Errorf("released empty stations: %d bombs falling", len(i.bombs))
	}
}

// TestBombReleaseRefused: a release takes each station holding a bomb
// once, and nothing at all from a request of more stations than a jet has, a
// joust before its merge, a dead jet, or a match not open to air-to-ground,
// even from a jet carrying bombs.
func TestBombReleaseRefused(t *testing.T) {
	i, a := bomber(t, map[string]any{"ground": true, "weapons": "open"}, 3000, 250)
	released(i, 1, map[string]any{"stations": []any{1.0, 9.0, 2.5, "3", 5.0, 7.0, 7.0}, "electronic": "instant"})
	if len(i.bombs) != 1 || i.bombs[0].Position == (flight.Vec3{}) || a.loadout["7"].Stores[0] != "" || a.loadout["3"].Stores[0] != "blu111" {
		t.Errorf("a garbled request released %d bombs, leaving %+v", len(i.bombs), a.loadout)
	}
	released(i, 2, map[string]any{"stations": []any{2.0, 3.0, 4.0, 5.0, 6.0, 7.0, 8.0, 2.0, 3.0, 8.0}})
	if len(i.bombs) != 1 {
		t.Errorf("a request of ten stations released %d bombs", len(i.bombs)-1)
	}
	i.mode, i.started, i.merged = "joust", true, false // under way, short of the merge
	released(i, 3, map[string]any{"stations": []any{2.0}})
	if len(i.bombs) != 1 {
		t.Errorf("a joust released a bomb before its merge")
	}
	i.mode = "furball"
	a.alive = false
	released(i, 4, map[string]any{"stations": []any{2.0}})
	if len(i.bombs) != 1 {
		t.Errorf("a dead jet released a bomb")
	}
	closed, armed := bomber(t, map[string]any{"ground": true, "weapons": "open"}, 3000, 250)
	closed.ground = false // the jet carries its bombs; the match is not open to them
	released(closed, 1, map[string]any{"stations": []any{3.0}, "electronic": "instant"})
	if len(closed.bombs) != 0 || armed.loadout["3"].Stores[0] != "blu111" {
		t.Errorf("a match not open to air-to-ground released %d bombs", len(closed.bombs))
	}
}

// TestBombBurst: a released bomb falls on through the match's ticks and
// its fuze bursts it where it meets the sea, which everyone is told; one that
// meets it before it arms is a dud.
func TestBombBurst(t *testing.T) {
	for _, c := range []struct {
		height float64
		dud    bool
	}{{3000, false}, {60, true}} {
		i, _ := bomber(t, map[string]any{"ground": true, "weapons": "open"}, c.height, 250)
		released(i, 1, map[string]any{"stations": []any{3.0}, "electronic": "instant"})
		i.Events()
		var bursts []map[string]any
		for tick := uint64(2); tick < 60*40 && len(bursts) == 0; tick++ {
			i.plunge(1.0 / 60)
			bursts = kinds(i, "burst")
		}
		if len(bursts) != 1 || len(i.bombs) != 0 {
			t.Fatalf("from %.0f m: %d bursts, %d bombs still falling", c.height, len(bursts), len(i.bombs))
		}
		burst := bursts[0]
		p := burst["position"].([]float64)
		if altitude := i.environment.Theatre().Altitude(flight.Vec3{X: p[0], Y: p[1], Z: p[2]}); math.Abs(altitude) > 0.05 || burst["dud"] != c.dud || burst["number"] != uint64(1) || burst["slot"] != 0 || burst["aloft"] != false {
			t.Errorf("from %.0f m: burst %v, %.2f m above the sea", c.height, burst, altitude)
		}
	}
}

// TestDroppingDrag: a release opens a retarding tail only when the delivery
// program says "retarded" (DRAG RET); "free", nothing or anything else drops
// it low-drag.
func TestDroppingDrag(t *testing.T) {
	for drag, retard := range map[any]bool{"retarded": true, "free": false, nil: false, "RET": false, 1.0: false} {
		raw := map[string]any{"stations": []any{2.0}, "mechanical": "off", "electronic": "instant"}
		if drag != nil {
			raw["drag"] = drag
		}
		d, ok := dropping(map[string]any{"release": raw})
		if !ok || d.fuze.Retard != retard || !d.fuze.Live {
			t.Errorf("drag %v: released %v, retard %v (want %v), live %v", drag, ok, d.fuze.Retard, retard, d.fuze.Live)
		}
	}
}
