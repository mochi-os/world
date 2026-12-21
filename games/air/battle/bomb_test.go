// Mochi world: Battle bomb tests
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package battle

import (
	"math"
	"testing"

	"world/games/air/aircraft/fa18c"
	"world/games/air/flight"
)

// TestBombDrag: the BLU-111's drag coefficient is DSTO's clean Mk 82 table's
// at its rows, a straight line between them and flat beyond its ends, and a
// quarter more for the lugs it hangs by.
func TestBombDrag(t *testing.T) {
	ballistics := Bombs["blu111"]
	for _, c := range []struct{ mach, clean float64 }{
		{0.2, 0.1499}, {0.40, 0.1499}, {0.90, 0.1529}, {0.925, (0.1529 + 0.1607) / 2}, {1.05, 0.3173}, {1.20, 0.3638}, {1.6, 0.3638},
	} {
		if got := ballistics.coefficient(c.mach); math.Abs(got-1.25*c.clean) > 1e-12 {
			t.Errorf("Mach %.3f: coefficient %.5f, want %.5f", c.mach, got, 1.25*c.clean)
		}
	}
}

// The BLU-110 and BLU-117 fly on the Mk 83's table, its ballistic K_D turned
// into coefficients by 8/π, held flat beyond its ends, their lugs already in it.
func TestHeavyBombDrag(t *testing.T) {
	for _, kind := range []string{"blu110", "blu117"} {
		for _, c := range []struct{ mach, kd float64 }{
			{0.5, 0.0428}, {0.80, 0.0428}, {0.89, (0.0479 + 0.0527) / 2}, {1.00, 0.0958}, {1.44, 0.1395}, {2.0, 0.1340},
		} {
			if got, want := Bombs[kind].coefficient(c.mach), c.kd*8/math.Pi; math.Abs(got-want) > 1e-12 {
				t.Errorf("%s at Mach %.2f: coefficient %.5f, want %.5f", kind, c.mach, got, want)
			}
		}
	}
}

// A retarded release's tail opens over its Opening, its drag rising in
// proportion from the shut table's to the open one's, and the bomb flies on
// it; a low-drag release, or a kind whose tail cannot open, keeps the shut
// table's whatever is asked.
func TestRetardedDrag(t *testing.T) {
	Bombs["opening"] = Ballistics{Drag: [][2]float64{{0.5, 0.2}}, Lugs: 1.5, Retarded: [][2]float64{{0.5, 1.1}}, Opening: 0.4}
	defer delete(Bombs, "opening")
	ballistics := Bombs["opening"]
	for _, c := range []struct {
		store       string
		retard      bool
		age, open   float64
		coefficient float64
	}{
		{"opening", true, 0, 0, 0.3},
		{"opening", true, 0.1, 0.25, 0.3 + 0.25*(1.1-0.3)},
		{"opening", true, 0.4, 1, 1.1},
		{"opening", true, 3, 1, 1.1},
		{"opening", false, 3, 0, 0.3},
		{"blu111", true, 3, 0, Bombs["blu111"].coefficient(0.5)},
	} {
		b := Bomb{Store: c.store, Age: c.age, Fuze: Fuze{Retard: c.retard}}
		if got := b.Open(); math.Abs(got-c.open) > 1e-12 {
			t.Errorf("%s retarded %v at %.1f s: open %.3f, want %.3f", c.store, c.retard, c.age, got, c.open)
		}
		if got := b.drag(Bombs[c.store], 0.5); math.Abs(got-c.coefficient) > 1e-12 {
			t.Errorf("%s retarded %v at %.1f s: coefficient %.4f, want %.4f", c.store, c.retard, c.age, got, c.coefficient)
		}
	}
	if b := (Bomb{Store: "opening", Fuze: Fuze{Retard: true}}); !b.Retarded() || math.Abs(ballistics.coefficient(0.5)-0.3) > 1e-12 {
		t.Error("a retarded release of a tail that opens is not retarded, or the shut table lost its lugs")
	}
	m := bomber(t, 3000, 250, flight.World{Sea: 0})
	free := dropped(t, m, Fuzing("off", "off"))
	free.Store = "opening"
	retarded := free
	retarded.Fuze.Retard = true
	for _, b := range []*Bomb{&free, &retarded} {
		for b.Age < 2 {
			if fate := Fall(b, Step, m.Environment, &m.World); fate != Falling {
				t.Fatalf("fate %d two seconds into a fall from 3,000 m", fate)
			}
		}
	}
	if slower := free.Velocity.Length() - retarded.Velocity.Length(); slower < 3 {
		t.Errorf("two seconds after release the retarded bomb flies %.1f m/s slower than the free one, want its open tail's drag to slow it", slower)
	}
}

// TestLaserKit: the laser kits' wings unfold and their seekers fill their
// nose wells. A GBU-12's folded wings open over the first 0.3 s after any
// release, free or retarded, leaving its drag the shut table's; and with a
// seeker in its nose well and no DSU-33, EFUZ VT has nothing to fire it over
// the surface, so its tail fuze bursts it on impact.
func TestLaserKit(t *testing.T) {
	for _, store := range []string{"gbu12", "gbu16", "gbu10"} {
		if b := Bombs[store]; b.Unfolding <= 0 || !b.Seeker || len(b.Retarded) > 0 {
			t.Errorf("the %s unfolds in %v s, seeker %v, retarded table %v", store, b.Unfolding, b.Seeker, b.Retarded)
		}
	}
	ballistics := Bombs["gbu12"]
	for _, c := range []struct {
		retard    bool
		age, open float64
	}{{false, 0, 0}, {false, ballistics.Unfolding / 2, 0.5}, {true, ballistics.Unfolding / 2, 0.5}, {false, ballistics.Unfolding, 1}, {false, 20, 1}} {
		b := Bomb{Store: "gbu12", Age: c.age, Fuze: Fuze{Retard: c.retard}}
		if got := b.Open(); math.Abs(got-c.open) > 1e-12 {
			t.Errorf("released retarded %v, at %.2f s: open %.3f, want %.3f", c.retard, c.age, got, c.open)
		}
		if got, shut := b.drag(ballistics, 0.8), ballistics.coefficient(0.8); math.Abs(got-shut) > 1e-12 {
			t.Errorf("released retarded %v, at %.2f s: coefficient %.4f, want the shut table's %.4f", c.retard, c.age, got, shut)
		}
	}
	m := flight.New(fa18c.Airframe, flight.Environment{Frame: scene, Chart: scene, Seed: 7}, flight.World{Sea: 0})
	fitting, mask, refused := fa18c.Airframe.Loading("pylon3", "gbu123")
	if refused != "" {
		t.Fatalf("the loading refused %s", refused)
	}
	m.Fit(fitting)
	m.Stores(mask)
	m.State = flight.Level(m, flight.Vec3{Y: 3000}, flight.Vec3{X: 1}, 250, fa18c.Airframe.Mass.Fuel*0.7)
	point, store, ok := m.Airframe.Resolve("gbu123")
	if !ok {
		t.Fatal("no gbu123 in the catalogue")
	}
	b, released := Release(m, point, store, 3, 9, Fuzing("off", "proximity"))
	if !released || !b.Fuze.Live || b.Fuze.Height != 0 {
		t.Fatalf("released %v, live %v, fuzed for %.3f m over the surface, want 0: no sensor", released, b.Fuze.Live, b.Fuze.Height)
	}
	if fate := fallen(&b, Step, m.Environment, &m.World); fate != Burst || b.Aloft || math.Abs(scene.Altitude(b.Impact)) > 0.02 {
		t.Errorf("fate %d, aloft %v, burst %.3f m up; want a burst on the sea", fate, b.Aloft, scene.Altitude(b.Impact))
	}
}

// TestFuzing: the delivery program's fuzing sets the fuze. The electronic
// fuze's delay is the burst's, the tail's mechanical arming alone bursts on
// impact, EFUZ VT has the nose's sensor fire it 20 ft up whatever the
// mechanical fuzing, and with both off, with the nose alone (a sensor, no
// fuze), or with choices the program never offers, the bomb is safe.
func TestFuzing(t *testing.T) {
	armed := func(delay float64) Fuze { return Fuze{Live: true, Arm: Arming, Delay: delay} }
	sensed := Fuze{Live: true, Arm: Arming, Height: 6.096}
	for _, c := range []struct {
		mechanical, electronic string
		want                   Fuze
	}{
		{"off", "off", Fuze{}},
		{"nose", "off", Fuze{}},
		{"tail", "off", armed(0)},
		{"both", "off", armed(0)},
		{"off", "instant", armed(0)},
		{"off", "delay1", armed(0.025)},
		{"nose", "delay2", armed(0.060)},
		{"off", "proximity", sensed},
		{"nose", "proximity", sensed},
		{"both", "proximity", sensed},
		{"proximity", "vt", Fuze{}},
	} {
		if got := Fuzing(c.mechanical, c.electronic); got != c.want {
			t.Errorf("MFUZ %s, EFUZ %s: %+v, want %+v", c.mechanical, c.electronic, got, c.want)
		}
	}
}

// bomber is a jet carrying a BLU-111 on station 2's pylon, level at a height
// and a speed heading +X, over the world given.
func bomber(t *testing.T, height, speed float64, world flight.World) *flight.Model {
	t.Helper()
	m := flight.New(fa18c.Airframe, flight.Environment{Frame: scene, Chart: scene, Seed: 7}, world)
	fitting, mask, refused := fa18c.Airframe.Loading("pylon2", "blu1112")
	if refused != "" {
		t.Fatalf("the loading refused %s", refused)
	}
	m.Fit(fitting)
	m.Stores(mask)
	m.State = flight.Level(m, flight.Vec3{Y: height}, flight.Vec3{X: 1}, speed, fa18c.Airframe.Mass.Fuel*0.7)
	return m
}

// dropped releases the bomber's BLU-111 with a fuze.
func dropped(t *testing.T, m *flight.Model, fuze Fuze) Bomb {
	t.Helper()
	point, store, ok := m.Airframe.Resolve("blu1112")
	if !ok {
		t.Fatal("no blu1112 in the catalogue")
	}
	b, released := Release(m, point, store, 3, 9, fuze)
	if !released {
		t.Fatal("the BLU-111 was not released")
	}
	return b
}

// TestBombRelease: a released bomb leaves from where its store hangs, at the
// jet's velocity there with the ejector's push down from the airframe, its
// mass and cross-section the catalogue's, and a point that carries no bomb
// this package flies releases nothing.
func TestBombRelease(t *testing.T) {
	m := bomber(t, 3000, 250, flight.World{Sea: 0})
	m.State.Omega = flight.Vec3{X: 0.4, Y: -0.1, Z: 0.2} // a rolling, pulling jet: the store's own velocity is the jet's at its point
	b := dropped(t, m, Fuzing("off", "instant"))
	point, store, _ := m.Airframe.Resolve("blu1112")
	arm := m.Airframe.Carriage(point, store).Position.Subtract(m.Center())
	s := &m.State
	if want := s.Position.Add(s.Attitude.Rotate(arm)); b.Position.Subtract(want).Length() > 1e-9 {
		t.Errorf("left from %v, want %v", b.Position, want)
	}
	if want := s.Velocity.Add(s.Attitude.Rotate(s.Omega.Cross(arm).Add(flight.Vec3{Y: -Ejection}))); b.Velocity.Subtract(want).Length() > 1e-9 {
		t.Errorf("left at %v, want %v", b.Velocity, want)
	}
	if b.Store != "blu111" || b.Mass != 241 || math.Abs(b.Area-math.Pi*0.137*0.137) > 1e-12 || b.Shooter != 3 || b.Number != 9 || b.Released != s.Time {
		t.Errorf("released as %+v", b)
	}
	if up := scene.Up(b.Position); b.Up.Dot(up) < 1-1e-9 {
		t.Errorf("falls along %v, not the level up %v", b.Up, up)
	}
	for _, name := range []string{"pylon2", "9m1", "blu1113"} {
		point, store, _ := m.Airframe.Resolve(name)
		if _, released := Release(m, point, store, 3, 9, Fuze{}); released {
			t.Errorf("%s, not a bomb the jet carries, released", name)
		}
	}
	m.Stores(m.Attached() &^ (1 << uint(point)))
	if _, released := Release(m, point, store, 3, 9, Fuze{}); released {
		t.Errorf("a BLU-111 released from the point it had left")
	}
	// Another host's copy, from the state the bomb left at, is the same bomb.
	if copied, ok := Released(m.Airframe, scene, "blu111", b.Position, b.Velocity, b.Released, 3, 9, b.Fuze); !ok || copied != b {
		t.Errorf("a copy from the state it left at: %+v, want %+v", copied, b)
	}
	for _, store := range []string{"9m", "pylon", "blu999"} {
		if _, ok := Released(m.Airframe, scene, store, b.Position, b.Velocity, b.Released, 3, 9, b.Fuze); ok {
			t.Errorf("a %s copied as a bomb", store)
		}
	}
}

// reference flies a bomb to the sea independently, by fourth-order
// Runge-Kutta in millisecond steps through the same air.
func reference(b Bomb, environment flight.Environment) (flight.Vec3, float64) {
	frame := environment.Theatre()
	ballistics := Bombs[b.Store]
	type motion struct{ position, velocity flight.Vec3 }
	derivative := func(m motion) motion {
		air := flight.Atmosphere(frame.Altitude(m.position), environment)
		speed := m.velocity.Length()
		drag := 0.5 * air.Density * speed * ballistics.coefficient(speed/air.Sound) * b.Area / b.Mass
		return motion{m.velocity, m.velocity.Scale(-drag).Subtract(b.Up.Scale(9.80665))}
	}
	add := func(m motion, d motion, h float64) motion {
		return motion{m.position.Add(d.position.Scale(h)), m.velocity.Add(d.velocity.Scale(h))}
	}
	h, now := 0.001, 0.0
	m := motion{b.Position, b.Velocity}
	for frame.Altitude(m.position) > 0 {
		k1 := derivative(m)
		k2 := derivative(add(m, k1, h/2))
		k3 := derivative(add(m, k2, h/2))
		k4 := derivative(add(m, k3, h))
		m.position = m.position.Add(k1.position.Add(k2.position.Scale(2)).Add(k3.position.Scale(2)).Add(k4.position).Scale(h / 6))
		m.velocity = m.velocity.Add(k1.velocity.Add(k2.velocity.Scale(2)).Add(k3.velocity.Scale(2)).Add(k4.velocity).Scale(h / 6))
		now += h
	}
	return m.position, now
}

// fallen flies a bomb until it is done, in steps of dt, and says how it ended.
func fallen(b *Bomb, dt float64, environment flight.Environment, world Ground) Fate {
	for range 100000 {
		if fate := Fall(b, dt, environment, world); fate != Falling {
			return fate
		}
	}
	return Falling
}

// TestBombFall: a BLU-111 dropped level from 3,000 m at 250 m/s falls as a
// fine integration of its drag and gravity says, to within a few decimetres
// over its 25 seconds and six kilometres, and its drag tells: in a vacuum it
// would carry 300 m further.
func TestBombFall(t *testing.T) {
	m := bomber(t, 3000, 250, flight.World{Sea: 0})
	environment := m.Environment
	b := dropped(t, m, Fuzing("off", "instant"))
	start := b
	want, time := reference(start, environment)
	if fate := fallen(&b, Step, environment, &m.World); fate != Burst {
		t.Fatalf("fate %d, want a burst", fate)
	}
	if miss := b.Impact.Subtract(want).Length(); miss > 0.3 {
		t.Errorf("met the sea at %v, %.2f m from the fine integration's %v", b.Impact, miss, want)
	}
	if math.Abs(b.Struck-time) > 0.005 {
		t.Errorf("met the sea after %.4f s, the fine integration %.4f s", b.Struck, time)
	}
	carried := b.Impact.Subtract(start.Position)
	carried = carried.Subtract(start.Up.Scale(carried.Dot(start.Up)))
	vacuum := start.Velocity.Length() * math.Sqrt(2*scene.Altitude(start.Position)/9.80665)
	t.Logf("fell %.2f s and carried %.0f m, %.0f m short of a vacuum's", b.Struck, carried.Length(), vacuum-carried.Length())
	if short := vacuum - carried.Length(); short < 100 || short > 400 {
		t.Errorf("carried %.0f m, %.0f m short of a vacuum's %.0f m", carried.Length(), short, vacuum)
	}
	if altitude := scene.Altitude(b.Impact); math.Abs(altitude) > 0.02 {
		t.Errorf("met the sea %.3f m above it", altitude)
	}
}

// TestBombSteps: a bomb falls the same whatever steps its host hands it, so
// a client flying another jet's bomb at its own frame rate flies the server's
// fall.
func TestBombSteps(t *testing.T) {
	m := bomber(t, 2000, 230, flight.World{Sea: 0})
	ticked := dropped(t, m, Fuzing("tail", "off"))
	framed := ticked
	fallen(&ticked, Step, m.Environment, &m.World)
	frames := []float64{0.007, 0.013, 0.031, 0.002, 0.0166, 0.05}
	elapsed := 0.0
	for k := 0; ; k++ {
		elapsed += frames[k%len(frames)]
		if Fall(&framed, frames[k%len(frames)], m.Environment, &m.World) != Falling {
			break
		}
	}
	if framed.Impact != ticked.Impact || framed.Struck != ticked.Struck {
		t.Errorf("framed met at %v after %v s, ticked at %v after %v s", framed.Impact, framed.Struck, ticked.Impact, ticked.Struck)
	}
	if math.Abs(elapsed-framed.Struck) > 0.05+Step { // within the frame it burst in
		t.Errorf("burst %.3f s into frames that ran %.3f s", framed.Struck, elapsed)
	}
}

// TestBombWind: the bomb falls through the match's air, which carries it.
func TestBombWind(t *testing.T) {
	still := bomber(t, 3000, 250, flight.World{Sea: 0})
	calm := dropped(t, still, Fuzing("tail", "off"))
	fallen(&calm, Step, still.Environment, &still.World)
	windy := bomber(t, 3000, 250, flight.World{Sea: 0})
	windy.Environment.Wind = flight.Vec3{X: 15} // the way the air moves, in the chart's axes
	carried := dropped(t, windy, Fuzing("tail", "off"))
	blowing := flight.Wind(carried.Position, carried.Released, windy.Environment)
	blowing.Y = 0
	blowing = blowing.Normalize()
	fallen(&carried, Step, windy.Environment, &windy.World)
	drift := carried.Impact.Subtract(calm.Impact)
	along := drift.Dot(blowing)
	aside := drift.Subtract(blowing.Scale(along)).Length()
	if along < 20 || along > 2*15*calm.Struck || aside > along/4 {
		t.Errorf("the wind carried it %.1f m its way and %.1f m aside", along, aside)
	} else {
		t.Logf("a 15 m/s surface wind carried it %.1f m its way in %.1f s", along, carried.Struck)
	}
}

// TestBombFuze: an armed fuze bursts where the bomb meets the sea, after its
// delay; a bomb that meets it before its arming time, or released safe, is a
// dud; and one that meets a building does so on its roof.
func TestBombFuze(t *testing.T) {
	high := bomber(t, 3000, 250, flight.World{Sea: 0})
	b := dropped(t, high, Fuzing("off", "delay2"))
	var fate Fate
	for fate = Fall(&b, Step, high.Environment, &high.World); fate == Falling && !b.Met; fate = Fall(&b, Step, high.Environment, &high.World) {
	}
	if fate != Falling || !b.Met {
		t.Fatalf("with a 60 ms delay: fate %d on the step it met the sea, want it still waiting", fate)
	}
	met := b.Impact
	if fate = fallen(&b, Step, high.Environment, &high.World); fate != Burst {
		t.Fatalf("with a 60 ms delay: fate %d, want a burst", fate)
	}
	if late := b.Age - b.Struck; late < 0.060 || late >= 0.060+Step {
		t.Errorf("burst %.4f s after it met the sea, want 60 ms", late)
	}
	if b.Impact != met || b.Position != met {
		t.Errorf("burst at %v, having met the sea at %v", b.Position, met)
	}
	safe := dropped(t, high, Fuzing("off", "off"))
	if fate := fallen(&safe, Step, high.Environment, &high.World); fate != Dud || !safe.Met {
		t.Errorf("released safe: fate %d, met %v; want a dud on the sea", fate, safe.Met)
	}
	low := bomber(t, 60, 250, flight.World{Sea: 0})
	early := dropped(t, low, Fuzing("off", "instant"))
	if fate := fallen(&early, Step, low.Environment, &low.World); fate != Dud || early.Struck >= Arming {
		t.Errorf("from 60 m: fate %d after %.2f s, want a dud before the %.1f s arming", fate, early.Struck, Arming)
	}
	// The same drop over a hangar 30 m high where it would have met the sea.
	at := met
	built := flight.World{Sea: 0, Prisms: []flight.Prism{{Outline: []flight.Vec3{{X: at.X - 50, Z: at.Z - 50}, {X: at.X + 50, Z: at.Z - 50}, {X: at.X + 50, Z: at.Z + 50}, {X: at.X - 50, Z: at.Z + 50}}, Top: 30}}}
	roofed := bomber(t, 3000, 250, built)
	roof := dropped(t, roofed, Fuzing("off", "instant"))
	if fate := fallen(&roof, Step, roofed.Environment, &roofed.World); fate != Burst || math.Abs(roof.Impact.Y-30) > 0.05 {
		t.Errorf("over the hangar: fate %d at %v, want a burst on its 30 m roof", fate, roof.Impact)
	}
}

// TestSensed: each bomb's sensor fires at its own preset, somewhere in the
// DSU-33D/B's 14 to 26 ft about the nominal 20 ft, the whole span in use, the
// same for a seed and a number however often asked, and another for another
// seed or another bomb.
func TestSensed(t *testing.T) {
	const feet = 0.3048
	low, high, sum := math.Inf(1), math.Inf(-1), 0.0
	for number := uint64(1); number <= 2000; number++ {
		h := Sensed(7, number)
		if h != Sensed(7, number) {
			t.Fatalf("bomb %d: two answers", number)
		}
		low, high, sum = math.Min(low, h), math.Max(high, h), sum+h
	}
	if low < 14*feet || high > 26*feet || low > 14.2*feet || high < 25.8*feet {
		t.Errorf("heights from %.2f to %.2f ft, want the span of 14 to 26", low/feet, high/feet)
	}
	if mean := sum / 2000; math.Abs(mean-Proximity) > 0.1 {
		t.Errorf("mean height %.3f m, want about the nominal %.3f", mean, Proximity)
	}
	if Sensed(7, 1) == Sensed(7, 2) || Sensed(7, 1) == Sensed(8, 1) {
		t.Errorf("one height for two bombs or two matches: %v, %v, %v", Sensed(7, 1), Sensed(7, 2), Sensed(8, 1))
	}
}

// TestBombProximity: a bomb fuzed for proximity bursts in the air at its own
// sensor's height over what lies under it, the sea, higher ground or a roof,
// where an impact fuze would have carried on to meet it; released too low to
// arm it falls on, a dud on the sea; armed only once inside that height it
// bursts where it is then; and the aiming's prediction ends at a burst at the
// nominal height, not that bomb's own.
func TestBombProximity(t *testing.T) {
	high := bomber(t, 3000, 250, flight.World{Sea: 0})
	fuze := Fuzing("off", "proximity")
	sensed := Sensed(7, 9) // the bomber's seed and the number dropped gives its bombs
	if math.Abs(sensed-Proximity) < 0.3 {
		t.Fatalf("this bomb's own height, %.3f m, is too near the nominal to tell them apart: number it otherwise", sensed)
	}
	struck := dropped(t, high, Fuzing("off", "instant"))
	fallen(&struck, Step, high.Environment, &high.World)
	b := dropped(t, high, fuze)
	if fate := fallen(&b, Step, high.Environment, &high.World); fate != Burst {
		t.Fatalf("over the sea: fate %d, want a burst", fate)
	}
	if altitude := scene.Altitude(b.Impact); math.Abs(altitude-sensed) > 0.02 || b.Fuze.Height != sensed {
		t.Errorf("over the sea: burst %.3f m up fuzed for %.3f m, want its own sensor's %.3f m", altitude, b.Fuze.Height, sensed)
	}
	if !b.Aloft || !b.Armed() || b.Position != b.Impact || b.Struck >= struck.Struck || struck.Aloft {
		t.Errorf("over the sea: aloft %v, armed %v, at %v having burst at %v after %.4f s (an impact fuze met the sea after %.4f s, aloft %v)",
			b.Aloft, b.Armed(), b.Position, b.Impact, b.Struck, struck.Struck, struck.Aloft)
	}
	if cloud := Explode(&b, high.Environment); cloud.Surface || cloud.Point != b.Impact {
		t.Errorf("its cloud: on the surface %v, at %v", cloud.Surface, cloud.Point)
	}
	raised := dropped(t, high, fuze)
	if fate := fallen(&raised, Step, high.Environment, Level(400)); fate != Burst || math.Abs(scene.Altitude(raised.Impact)-400-sensed) > 0.02 {
		t.Errorf("over ground 400 m up: fate %d, burst %.3f m up", fate, scene.Altitude(raised.Impact))
	}
	at := struck.Impact
	built := flight.World{Sea: 0, Prisms: []flight.Prism{{Outline: []flight.Vec3{{X: at.X - 50, Z: at.Z - 50}, {X: at.X + 50, Z: at.Z - 50}, {X: at.X + 50, Z: at.Z + 50}, {X: at.X - 50, Z: at.Z + 50}}, Top: 30}}}
	roofed := bomber(t, 3000, 250, built)
	roof := dropped(t, roofed, fuze)
	if fate := fallen(&roof, Step, roofed.Environment, &roofed.World); fate != Burst || math.Abs(roof.Impact.Y-30-sensed) > 0.05 {
		t.Errorf("over the hangar: fate %d at %v, want a burst %.1f m over its 30 m roof", fate, roof.Impact, sensed)
	}
	low := bomber(t, 60, 250, flight.World{Sea: 0})
	early := dropped(t, low, fuze)
	if fate := fallen(&early, Step, low.Environment, &low.World); fate != Dud || early.Aloft || math.Abs(scene.Altitude(early.Impact)) > 0.02 {
		t.Errorf("from 60 m: fate %d, aloft %v, %.3f m up; want a dud on the sea", fate, early.Aloft, scene.Altitude(early.Impact))
	}
	// Armed on its second step, 3 m over the sea and well inside the height.
	late := dropped(t, high, Fuze{Live: true, Arm: 2 * Step, Height: Proximity})
	late.Position, late.Velocity = flight.Vec3{Y: 3}, flight.Vec3{}
	if fate := Fall(&late, Step, high.Environment, &high.World); fate != Falling || late.Met {
		t.Fatalf("a step before it arms: fate %d, met %v", fate, late.Met)
	}
	if fate := Fall(&late, Step, high.Environment, &high.World); fate != Burst || !late.Armed() || !late.Aloft || late.Struck != 2*Step || late.Impact != late.Position || late.Impact.Y < 2.9 {
		t.Errorf("on the step it arms: fate %d, armed %v, aloft %v, after %v s at %v", fate, late.Armed(), late.Aloft, late.Struck, late.Impact)
	}
	point, store, _ := high.Airframe.Resolve("blu1112")
	predicted, ok := Predict(high, point, store, fuze, Level(400))
	flown := dropped(t, high, fuze)
	fallen(&flown, Step, high.Environment, Level(400))
	if !ok || !predicted.Armed() || predicted.Fuze.Height != Proximity || math.Abs(scene.Altitude(predicted.Impact)-400-Proximity) > 0.02 {
		t.Errorf("predicted onto a level at 400 m: %v, armed %v, fuzed for %.3f m, %.3f m up after %v s",
			ok, predicted.Armed(), predicted.Fuze.Height, scene.Altitude(predicted.Impact), predicted.Struck)
	}
	if gap := predicted.Impact.Subtract(flown.Impact).Length(); math.Abs(scene.Altitude(flown.Impact)-400-sensed) > 0.02 || gap > 25 {
		t.Errorf("the release burst %.3f m over the level, %.1f m from the prediction; want its own %.3f m and a burst near it", scene.Altitude(flown.Impact)-400, gap, sensed)
	}
}

// TestBombCarry: a bomb carried into another frame falls there as it would
// have where it was.
func TestBombCarry(t *testing.T) {
	m := bomber(t, 2500, 240, flight.World{Sea: 0})
	here := dropped(t, m, Fuzing("off", "instant"))
	other := flight.Tangent(28.5*math.Pi/180, -177.0*math.Pi/180) // half a degree from the scene at Midway
	motion := flight.Between(scene, other)
	there := here
	there.Carry(motion)
	fallen(&here, Step, m.Environment, &m.World)
	fallen(&there, Step, flight.Environment{Frame: other, Chart: scene, Seed: 7}, &m.World)
	if gap := motion.Point(here.Impact).Subtract(there.Impact).Length(); gap > 1e-4 || math.Abs(here.Struck-there.Struck) > 1e-9 {
		t.Errorf("carried, it met the sea %.6f m from where it did uncarried, after %v s against %v s", gap, there.Struck, here.Struck)
	}
}

// TestBombPredict: the fall predicted for a release now is the fall the
// release then flies, to the centimetre, and leaves the jet as it was; a fuze
// arms over a long fall, never over a short one, and a safe one never.
func TestBombPredict(t *testing.T) {
	m := bomber(t, 3000, 250, flight.World{Sea: 0})
	point, store, _ := m.Airframe.Resolve("blu1112")
	fuze := Fuzing("nose", "instant")
	was := m.State
	predicted, ok := Predict(m, point, store, fuze, &m.World)
	if !ok || !predicted.Met {
		t.Fatalf("no prediction: %v", ok)
	}
	if m.State.Position != was.Position || m.State.Velocity != was.Velocity || m.State.Time != was.Time {
		t.Errorf("the prediction moved the jet")
	}
	flown := dropped(t, m, fuze)
	fallen(&flown, Step, m.Environment, &m.World)
	if miss := predicted.Impact.Subtract(flown.Impact).Length(); miss > 0.01 || predicted.Struck != flown.Struck {
		t.Errorf("predicted %v after %v s, the release met %v after %v s", predicted.Impact, predicted.Struck, flown.Impact, flown.Struck)
	}
	if !predicted.Armed() {
		t.Errorf("a %0.1f s fall left its fuze unarmed", predicted.Struck)
	}
	low := bomber(t, 60, 250, flight.World{Sea: 0})
	if short, _ := Predict(low, point, store, fuze, &low.World); short.Armed() || short.Struck >= Arming {
		t.Errorf("a %.1f s fall from 60 m armed its fuze", short.Struck)
	}
	if safe, _ := Predict(m, point, store, Fuzing("off", "off"), &m.World); safe.Armed() {
		t.Errorf("a safe release armed")
	}
	if _, ok := Predict(m, point, store+1, fuze, &m.World); ok {
		t.Errorf("a store the point does not hold was predicted")
	}
	// Onto a level 400 m up, the fall the aiming takes when the radar ranges
	// ground there: it meets that level, sooner and shorter than the sea.
	high, ok := Predict(m, point, store, fuze, Level(400))
	if altitude := scene.Altitude(high.Impact); !ok || math.Abs(altitude-400) > 0.02 || high.Struck >= predicted.Struck {
		t.Errorf("onto a level at 400 m: met %.2f m up after %.2f s (the sea's %.2f s)", altitude, high.Struck, predicted.Struck)
	}
}

// TestBombEscape: a release high above the sea leaves the recovering jet far
// beyond its fragments, one at sea level leaves it within them, and from a
// steep dive too low the recovery meets the sea before the burst.
func TestBombEscape(t *testing.T) {
	point, store := 0, 0
	predict := func(m *flight.Model) Bomb {
		t.Helper()
		point, store, _ = m.Airframe.Resolve("blu1112")
		b, ok := Predict(m, point, store, Fuzing("nose", "instant"), &m.World)
		if !ok {
			t.Fatal("no prediction")
		}
		return b
	}
	high := bomber(t, 3000, 250, flight.World{Sea: 0})
	if clear, low := Escape(high, predict(high), &high.World); clear < 2000 || low {
		t.Errorf("from 3,000 m: clear by %.0f m, low %v", clear, low)
	}
	skim := bomber(t, 40, 250, flight.World{Sea: 0})
	if clear, low := Escape(skim, predict(skim), &skim.World); clear >= 0 || low {
		t.Errorf("from 40 m: clear by %.0f m, low %v, want within the fragments", clear, low)
	}
	level := bomber(t, 300, 250, flight.World{Sea: 0})
	shallow, _ := Escape(level, predict(level), &level.World)
	dive := bomber(t, 600, 250, flight.World{Sea: 0})
	dive.State.Velocity = flight.Vec3{X: 250 * math.Cos(math.Pi/3), Y: -250 * math.Sin(math.Pi/3)}
	if _, low := Escape(dive, predict(dive), &dive.World); !low {
		t.Errorf("a 60 degree dive at 600 m recovered above the sea")
	}
	gentle := bomber(t, 1000, 200, flight.World{Sea: 0})
	gentle.State.Velocity = flight.Vec3{X: 200 * math.Cos(math.Pi/6), Y: -200 * math.Sin(math.Pi/6)}
	if _, low := Escape(gentle, predict(gentle), &gentle.World); low {
		t.Errorf("a 30 degree dive at 1,000 m did not recover above the sea at %v g", Recovery) // about 170 m lost in the pull
	}
	t.Logf("level from 300 m: clear by %.0f m", shallow)
	if never, low := Escape(high, Bomb{}, &high.World); !math.IsInf(never, 1) || low {
		t.Errorf("a bomb that meets nothing: clear by %v, low %v", never, low)
	}
}

// TestExcavated: a BLU-111 bursting on the ground digs 4 m across and 1.3 m
// deep on contact, a delay fuze's twice as wide and deeper, and a bomb that
// burst in the air or fell dead digs nothing.
func TestExcavated(t *testing.T) {
	dig := func(fuze Fuze, aloft bool) (float64, float64) {
		return Excavated(&Bomb{Store: "blu111", Fuze: fuze, Aloft: aloft})
	}
	contact, deep := Fuze{Live: true}, Fuze{Live: true, Delay: 0.025}
	if r, d := dig(contact, false); math.Abs(2*r-4) > 0.1 || math.Abs(d-1.3) > 0.05 {
		t.Fatalf("a contact burst dug %.2f m across and %.2f m deep, want 4 and 1.3", 2*r, d)
	}
	if r, d := dig(deep, false); math.Abs(2*r-8) > 0.1 || math.Abs(d-3) > 0.05 {
		t.Fatalf("a delayed burst dug %.2f m across and %.2f m deep, want 8 and 3", 2*r, d)
	}
	if r, _ := dig(contact, true); r != 0 {
		t.Fatalf("a burst in the air dug %.2f m", r)
	}
	if r, _ := dig(Fuze{}, false); r != 0 {
		t.Fatalf("a dud dug %.2f m", r)
	}
}
