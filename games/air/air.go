// Mochi world: Air game module
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

// Air multiplayer: air combat over the atoll with the real blade-element
// flight model (package flight) and server-authoritative weapons. Two modes:
// "furball" — long-running, anyone joins or leaves at any time, endless
// respawns (the standing match uses this); "joust" — 1v1, ends the moment one
// player is destroyed. Creators set weather and rules through the session
// parameters: "tod", "clouds" (relayed to clients in the welcome) and
// "missiles" (enforced here). Matches are air-start; deck operations stay
// single-player for now, so ANY surface contact in multiplayer is a kill.
package air

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"runtime"
	"slices"
	"sort"
	"sync"
	"sync/atomic"

	"world/game"
	"world/games/air/aircraft"
	"world/games/air/battle"
	"world/games/air/flight"
	"world/games/air/round"
	"world/games/air/ship"
)

const (
	altitude = 4572 // 15,000 ft — the merge altitude
	ring     = 2778 // spawn radius (1.5 NM)
	// clearance is how far a jet entering an open match is placed from the
	// nearest jet already fighting: past the gun's reach, so nobody arrives
	// inside somebody's pipper, and no further, so the fight is a turn away
	// rather than a transit. A gun solution lives inside 900 m; 2 km is four
	// seconds of closure at merge speed, which is the look and the roll.
	clearance = 2000.0
	// The bots' world is SEA LEVEL ONLY, deliberately (2026-07-29). flight.World
	// carries Fields (island height, coast outline, paved strips) and a Carrier,
	// and none of it is populated here: every bot flies against a flat sea.
	//
	// That is accurate on the maps we ship. Midway's island tops out at 3.5 m, the
	// runway at ~5 m and the tallest mast at ~12 m, while the brain's own recovery
	// floor works in 400-900 m margins - so modelling the relief would move nothing
	// it can measure. What the flat model costs is avoidance of VERTICAL clutter
	// (masts, the carrier superstructure), and that is covered on the consequence
	// side instead: the client tests the bandit against the same terrain, buildings,
	// masts and deck the player is tested against, so a bot that hits one dies.
	//
	// Revisit when a map with real relief lands. The tell is a bot holding a level
	// break straight into rising ground - the floor will read its height above the
	// SEA and be perfectly happy.
	sea      = 3      // m above sea level at which flight ends
	speed    = 220    // spawn airspeed
	fuel     = 4900.0 // default spawn fuel load, kg: full internal (~10,800 lb), the same load the client's presets and the multiplayer creator default to since 2026-08-18 — the session may choose otherwise. Was 2,722 kg (6,000 lb) until then; every doctrine baseline recorded before that date was measured on the lighter jet
	pause    = 5.0    // seconds from death to respawn (air mode)
	rounds   = 578    // M61 magazine per life
	rate     = 100.0  // rounds per second (6,000 rpm)
	derelict = 30.0   // s a pilot-dead/ejected wreck keeps flying
)

// The BVR spawn block (#32): separation is DERIVED from the round's own
// ladder, never hand-picked — head-on Rmax at the spawn state plus the
// commit buffer, two nautical miles: a few seconds of closing before either
// can shoot, from a start near the radar's reach: about a third of the
// openings start inside both radars' detection.
// Geometry provides the pre-fight seconds, so there is no countdown and no
// weapons hold, and a flight-model retune moves the match geometry
// automatically (TestSeparation pins the relationship). Spaced open
// respawns use half the joust separation; anchored team walls use all of it.
const (
	bvraltitude = 6096.0 // m (20,000 ft)
	bvrspeed    = 272.0  // m/s (~M0.85 at the block): organised, fighting speed
	commit      = 3704.0 // m (2 nmi): the closing beyond head-on Rmax, about 7 s head-on at the block
)

// trades is a match's wind, single player's: 25 kt (12.9 m/s) from 070, the way
// the air moves (x east, z south), the trade wind the carrier steams into.
var trades = flight.Vec3{X: -12.9 * math.Sin(70*math.Pi/180), Z: 12.9 * math.Cos(70*math.Pi/180)}

// The spawn's separations are judged in still air: they size the start, and a
// shot flies the same whichever way the wind blows, so the air's motion has no
// part in them.
var separation = sync.OnceValue(func() float64 {
	ladder := round.Ladder(
		round.Target{Position: flight.Vec3{Y: bvraltitude}, Velocity: rail(flight.Vec3{X: 1}, bvrspeed)},
		round.Target{Position: flight.Vec3{X: 60000, Y: bvraltitude}, Velocity: flight.Vec3{X: -bvrspeed}},
		stage, 0,
	)
	return ladder.Max + commit
})

// setting is the frames a new session is laid in: the one it keeps its state
// in, Earth's own (the zero Frame) on the server, and the one its map is
// charted in, Midway's (the zero Frame). The package's tests lay their
// sessions in a scene instead, which they can put anywhere on the earth
// (scene_test.go).
var setting struct{ Frame, Chart flight.Frame }

// stage is where a match's opening is judged: the tangent frame its geometry
// is laid in (Opening.state, the spawns' ring), the chart's, where matches
// open.
var stage = flight.Environment{Frame: flight.Midway}

// Opening is a BVR joust's start (#46), drawn from a seed so the world server
// and the browser's core draw the same one: each jet's block between 15,000
// and 35,000 ft, its speed, the line between them laid at any bearing through
// the arena's middle (#295: on one east-west line the bandit always began on
// the same bearing), and its flank off that line, drawn evenly from nose on to
// 45 degrees either way. Each jet draws its own speed and flank (#319): with a
// third of the starts nose to nose and the rest 20-45 degrees, both jets
// turned the same way by the same angle at one speed, the pilot knew where the
// bandit would be before he looked. One start may hand one jet the first look
// or the faster run-in; over many starts the draws favour neither end. The
// flank stays inside 45 degrees, well within the radar's scan (round.Gimbal):
// with no AWACS to give a bot the picture, a jet starting outside its scan is
// never found. Apart keeps each outside the other's Rmax by the commit buffer.
// A dogfight joust keeps its fixed east-west line, where the sun's place has
// to be fair.
type Opening struct {
	Altitude [2]float64 // m, by slot
	Speed    [2]float64 // m/s, by slot
	Flank    [2]float64 // rad, by slot: its heading turned off the line to the other jet, positive turning from +X toward +Z at either end
	Bearing  float64    // rad the line turns from east (+X) toward +Z, slot 0's end along it; 0 the classic east-west line
	Apart    float64    // m
}

// headon is the classic start the tests and probes pin: both at the block,
// nose to nose across the head-on separation.
func headon() Opening {
	return Opening{Altitude: [2]float64{bvraltitude, bvraltitude}, Speed: [2]float64{bvrspeed, bvrspeed}, Apart: separation()}
}

// Draw is the opening a seed gives in an arena of this wrap (0 unwrapped).
func Draw(seed uint64) Opening {
	roll := func(salt uint64) float64 { return battle.Roll(seed, 0x6f70656e, salt) }
	o := Opening{
		Altitude: [2]float64{4572 + roll(1)*6096, 4572 + roll(2)*6096},
		Speed:    [2]float64{230 + roll(3)*60, 230 + roll(4)*60},
		Flank:    [2]float64{(2*roll(5) - 1) * math.Pi / 4, (2*roll(6) - 1) * math.Pi / 4},
		Bearing:  roll(7) * 2 * math.Pi,
	}
	// Rmax moves a little with the range it is judged at once the blocks
	// differ, so judge it at the separation it gives until that settles.
	o.Apart = 60000
	for pass := 0; pass < 4; pass++ {
		reach := 0.0
		for slot := 0; slot < 2; slot++ {
			reach = math.Max(reach, round.Ladder(o.shooter(slot, o.Apart), o.state(1-slot, o.Apart), stage, 0).Max)
		}
		o.Apart = reach + commit
	}

	return o
}

// state is slot's spawn this far apart: at its end of the line laid at the
// bearing - slot 0 along it, east on the classic line, as bvr() has always put
// it - on its block, at its speed, heading its flank off the line to the
// other jet.
func (o Opening) state(slot int, apart float64) round.Target {
	side := 1.0 - 2*float64(slot%2)
	turn := o.Bearing + o.Flank[slot%2]
	heading := flight.Vec3{X: -side * math.Cos(turn), Z: -side * math.Sin(turn)}
	end := flight.Vec3{X: side * apart / 2 * math.Cos(o.Bearing), Y: o.Altitude[slot%2], Z: side * apart / 2 * math.Sin(o.Bearing)}
	return round.Target{Position: end, Velocity: heading.Scale(o.Speed[slot%2])}
}

// shooter is a slot's state at the opening as the ladder takes a shooter: its
// round fired along its heading (rail), level at the spawn, nose on its path.
func (o Opening) shooter(slot int, apart float64) round.Target {
	s := o.state(slot, apart)
	s.Velocity = rail(s.Velocity, o.Speed[slot%2])
	return s
}

// Missile constants: pursuit guidance with an aspect-aware seeker, graded
// flare decoys, and a real proximity fuse feeding the battle warhead.
// The AIM-9M (#126): a boost-coast point mass flying PROPORTIONAL NAVIGATION
// off its seeker's line-of-sight rate — a collision intercept, not a chase.
// The seeker has a gimbal cone and a track-rate ceiling; the airframe has a
// g limit that fades with airspeed and pays every turn in induced drag; the
// fuse arms after launch separation. Kills come from energy and geometry,
// and so do the escapes: beam it while it is slow and it cannot follow.
const (
	missile_boost  = 3.0    // s, Mk 36 burn
	missile_thrust = 260.0  // m/s² net boost acceleration (ΔV ≈ +780)
	missile_dragk  = 5.0e-5 // base drag: dv/dt = -k·v² (about -45 m/s² at Mach 2.7)
	missile_life   = 20.0   // s battery/coolant; energy death usually wins first
	missile_coast  = 4.0    // s a spent 9M coasts before its timed fuze blows it up (#302): the AIM-9B/J's power was out at 22-24 s and it self-destructed at 27-28 s
	missile_fuse   = 12.0   // m, proximity fuse envelope (battle grades the warhead inside)
	missile_arm    = 0.6    // s of flight before the FUSE arms; the seeker and the fins work from separation (#207)
	missile_range  = 5000.0 // rear-aspect acquisition range (m); weak head-on
	missile_cone   = 0.866  // cos of the acquisition half-angle (~30°) for a craft that reports no seeker line: the server's bots and older clients
	missile_gimbal = 0.766  // cos of the ±40° seeker gimbal — beyond it the lock breaks
	missile_field  = 0.9990 // cos of the seeker's 2.5° field about the line the client reports it slaved to (#103, #143)
	missile_visual = 0.9914 // cos of the AIM-120's 7.5° field-of-view circle about the nose, where a VISUAL shot's seeker finds its target (#155, the DCS guide); round.Field is the same circle about the round's own boresight (#307)
	missile_track  = 0.35   // rad/s seeker track ceiling (~20°/s) — beam it to saturate
	missile_g      = 35.0   // structural lateral limit, g
	missile_n      = 3.5    // the proportional-navigation constant
	threat_confirm = 0.25   // s a missile threat must PERSIST before the defensive programme runs, EVERY TIER ALIKE (#216). react is the human's perception-to-action latency, but it was doing a second job nobody had named: b.alert resets the moment the threat test flickers off, so react was also the only DEBOUNCE on that test. Setting it to zero for the machine removed the debounce along with the latency, and the machine committed the whole aircraft - burner cut, press cancelled, the fight decision preempted - to rounds that were in the window for a tick. Measured superhuman v expert over 16 heater seeds: evading 7.82% of the fight against the expert's 0.13%, arriving 41 kt slower, surviving 2 of 16 against 10. Every human tier already exceeds this floor (expert 0.4, intermediate 1.0, novice 2.0), so it moves the machine alone while leaving its reflex intact - a SHARED floor rather than a machine branch, because a machine-only doctrine number is what cost #106 its BVR depth 18-29. Swept rather than picked: on the wide missile ladder 0/0.20/0.25/0.35 read 20-28 (failing), 26-21, 28-19, 26-22, and on the duel ladder 6-10 at 18.8 s, 7-9 at 17.7, 9-6 at 34.1, 8-8 at 17.0 - 0.25 is the optimum on both
	flare_window   = 0.8    // s after a flare drop in which it can decoy
	flare_reject   = 0.55   // the 9M's counter-countermeasures: flares work this fraction as often
	flare_blind    = 1.5    // s a seduced seeker spends on the lure before it gives up — a round with less flight than this left when it bites is simply lost (#213)
	cartridges     = 60     // the legacy Hornet's two ALE-47 buckets hold 60 between them, flares and chaff in the mix the match loads (load)
)

type Air struct{}

func New() *Air { return &Air{} }

func (f *Air) Name() string     { return "air" }
func (f *Air) Rate() (int, int) { return 60, 20 }

func (f *Air) Create(session game.Session) (game.Instance, error) {
	mode := session.Mode
	if mode != "joust" && mode != "teams" {
		mode = "furball"
	}
	weapons, _ := session.Parameters["weapons"].(string)
	if weapons != "guns" && weapons != "fox2" && weapons != "open" {
		// Old clients send only the boolean; derive the class it always meant.
		if allowed, _ := session.Parameters["missiles"].(bool); allowed {
			weapons = "open"
		} else {
			weapons = "guns"
		}
	}
	// The map: its collision geometry is what every model in the match flies
	// against, and what the lobby serves the clients for their prediction.
	name, _ := session.Parameters["map"].(string)
	if name == "" {
		name = "midway"
	}
	chart, found := chart_load(name)
	if !found {
		return nil, fmt.Errorf("map %q: not carried", name)
	}
	ground, _ := session.Parameters["ground"].(bool)
	i := &instance{
		mode:        mode,
		weapons:     weapons,
		missiles:    weapons != "guns",
		ground:      ground,
		environment: flight.Environment{Frame: setting.Frame, Chart: setting.Chart, Seed: session.Seed, Wind: trades},
		aircraft:    map[int]*craft{},
		chart:       chart,
	}
	if chart.world.Carrier != nil {
		chart.world.Carrier.Chart = i.environment.Chart // her track is charted where the map is
	}
	if mode == "teams" {
		i.score = map[string]int{"red": 0, "blue": 0}
	}
	i.underway()
	// Practice bots (#81 verification / solo flying): server-flown aircraft on
	// scripted gentle manoeuvres, filling slots from the TOP so the framework's
	// low-slot assignment for real players cannot collide in practice. Open
	// mode only — a joust is strictly the human pair.
	if clouds, _ := session.Parameters["clouds"].(string); clouds != "" {
		i.sky = clouds
	}
	if tod, _ := session.Parameters["tod"].(string); tod == "night" {
		i.night = true
	}
	if start, _ := session.Parameters["start"].(string); start == "bvr" && mode == "joust" {
		i.beyond = true
		// The BVR joust (#32): the pair opens the full derived distance apart,
		// from a start drawn from the match seed (#46) - or the classic head-on
		// one, which "opening": "head" pins for tests.
		i.opening = Draw(i.environment.Seed)
		if pin, _ := session.Parameters["opening"].(string); pin == "head" {
			i.opening = headon()
		}
		i.apart = i.opening.Apart
	}
	if spaced, _ := session.Parameters["spaced"].(bool); spaced && mode == "teams" {
		i.apart = separation() // anchored sides (#32): each team's wall at its own anchor, the full width apart
	}
	if cheats, found := session.Parameters["cheats"].(map[string]any); found {
		i.cheat.invulnerable, _ = cheats["invulnerable"].(bool)
		i.cheat.ammunition, _ = cheats["ammunition"].(bool)
		i.cheat.fuel, _ = cheats["fuel"].(bool)
		i.environment.Cheat.Fuel = i.cheat.fuel // the flight core itself freezes the tank — every model made from this environment (bots here, humans at Join) inherits it, and the client's wasm core mirrors it from the welcome
	}
	// The match's fuel is now only a DEFAULT, for a client that sends none.
	// Every human takes the load they asked for at Join, and every bot the
	// load its fit fights best on (bots_fuel). It is read through the same
	// bound as theirs, so there is one rule about what the tank holds rather
	// than two.
	i.tank = stores_fuel(session.Parameters, fuel, fuel)
	// Practice bots: the parameter is a per-level count map {"drone": n,
	// "novice": n, ...} — the match creator chooses how many of each. A bare
	// number still means drones (test-harness convenience). Bots fill slots
	// from 99 downward, grouped by level, named for the kill feed. A joust
	// stays strictly the pair — but the pair may include bots (settled
	// 2026-08-13): exactly two combatants, not two humans. Join's own
	// len(aircraft) >= 2 check counts the bots, so a full bot pair refuses
	// human joiners and a single bot leaves one seat. Head-on placement
	// falls out of the slot-parity angle in bvr(): 99 is odd, so the first
	// bot faces slot 0, and a second bot at 98 takes the opposite end.
	{
		type order struct {
			level string
			count int
			team  string
		}
		wanted := []order{}
		gather := func(levels map[string]any, team string) {
			for _, level := range []string{"drone", "novice", "intermediate", "expert", "superhuman"} {
				if n := int(number(levels, level)); n > 0 {
					wanted = append(wanted, order{level, n, team})
				}
			}
		}
		if flat := number(session.Parameters, "bots"); flat > 0 {
			wanted = append(wanted, order{"drone", int(flat), ""})
		} else if levels, found := session.Parameters["bots"].(map[string]any); found {
			// Teams mode places bots per side ({red:{level:n}, blue:{...}});
			// a flat per-level map still works anywhere and alternates sides.
			sided := false
			for _, team := range []string{"red", "blue"} {
				if per, found := levels[team].(map[string]any); found {
					gather(per, team)
					sided = true
				}
			}
			if !sided {
				gather(levels, "")
			}
		}
		// Bots live ABOVE the players' range (#257). They fill the slot space
		// downward while joining players are assigned upward from zero out of
		// the server's own player map, which cannot see them — so a roster
		// large enough, or a session roomy enough, put the two populations on
		// the same slot, and Join overwrote unconditionally: every joiner past
		// the first silently deleted one of the creator's bots. Starting the
		// bots above the capacity makes the collision impossible by
		// construction rather than by hoping the numbers stay small. The
		// classic 99-downward numbering is kept wherever it still fits, which
		// is every ordinary session.
		want := 0
		for _, w := range wanted {
			want += w.count
		}
		if want > 99 {
			want = 99
		}
		if mode == "joust" && want > 2 {
			want = 2 // the pair, whoever fills it
		}
		startable := mode == "joust" && want == 2 // a full bot pair: nobody will ever Join, so the match starts at creation (below, once both exist)
		// Against the SERVER's budget, not just this session's. Ninety-nine
		// was a per-session clamp, and sessions are created by an
		// unauthenticated POST: a hundred of them is ~9900 server-flown
		// aircraft, every one costing CPU on this machine with nobody
		// connected. bots_reserve grants what is left and no more, so a flood
		// gets emptier and emptier matches instead of the whole machine.
		// Every aircraft's slot has to stay inside the seven bits the missile
		// record gives the shooter, and the bots sit ABOVE the players, so the
		// ceiling has to come off the bot count - lowering `top` instead would
		// push them back down into the players' range and reinstate the
		// overwrite the block above exists to prevent. Capacity is bounded to
		// the same wire ceiling server-side, so this can only reduce.
		if room := slot_most + 1 - session.Capacity; want > room {
			want = room
			if want < 0 {
				want = 0
			}
		}
		want = bots_reserve(want)
		i.bots = want
		top := 99
		if session.Capacity+want > 100 {
			top = session.Capacity + want - 1
		}
		slot, total := top, 0
		single := map[string]int{} // per side: the fighting bot still waiting for a pair partner
		for _, w := range wanted {
			// Bounded by what was actually granted, not the fixed 99: the
			// reservation above is only a reservation if the loop honours it.
			for n := 1; n <= w.count && total < want; n++ {
				team := w.team
				if mode != "teams" {
					team = "" // sides exist only in the teams mode
				} else if team == "" {
					team = []string{"red", "blue"}[total%2] // sideless counts in a team match: alternate
				}
				m := flight.New(aircraft.Get("fa18c"), i.environment, i.chart.world)
				title := fmt.Sprintf("%s%s %d", string(w.level[0]-32), w.level[1:], n)
				if team != "" {
					title = fmt.Sprintf("%s%s %s", string(team[0]-32), team[1:], title)
				}
				b := &craft{player: game.Player{Name: title, Slot: slot}, kind: "fa18c", model: m, alive: true, flared: 1e9, clouded: 1e9, bot: true, brain: mind(w.level), team: team, loadout: bots_loadout(i.weapons), tank: bots_fuel(i.weapons), lock: -1}
				b.arm(i.dispenser())
				b.rearm()
				i.spawn(slot, m, team, b.tank) // trimmed as it flies: armed first
				i.aircraft[slot] = b
				// Wingman pairs (#140): consecutive fighting bots on a side fly
				// as a section, for the instance's life. Levels are created in
				// ladder order, so the later (lower-slot) member is the senior —
				// he leads. An odd bot stays single and attaches to a human lead.
				if b.brain != nil && team != "" {
					if p, found := single[team]; found {
						b.brain.mate = p
						i.aircraft[p].brain.mate = slot
						delete(single, team)
					} else {
						single[team] = slot
					}
				}
				slot--
				total++
			}
		}
		if startable && len(i.aircraft) == 2 {
			// A full bot pair fills the joust at creation: nobody will ever
			// Join, so the start Join performs happens here. The pair was
			// spawned at its positions this instant — no respawn needed,
			// nobody sat frozen in the waiting room.
			i.started = true
			if i.apart > 0 {
				i.merged = true
				i.events = append(i.events, map[string]any{"kind": "fighton"})
			}
		}
	}
	return i, nil
}

type craft struct {
	player     game.Player
	kind       string       // aircraft catalogue name
	bot        bool         // server-flown practice aircraft: scripted inputs, no link
	brain      *brain       // fighting bots think; drones (and humans) carry nil
	close      map[int]bool // this recipient's sticky near set (interest hysteresis)
	model      *flight.Model
	body       battle.Body
	condition  battle.Condition
	latest     flight.Inputs
	alive      bool
	ammunition int         // gun rounds left this life
	spent      int         // rounds fired this life, cumulative (#258): under the ammunition cheat the magazine refills, so the counter alone can no longer answer "how much did he shoot" — this can
	charge     float64     // fractional rounds accumulated at the fire rate
	missiles   int         // heat-seekers left this life (the human magazine; fighting bots run their own b.missiles discipline)
	amraams    int         // AIM-120s left this life (#27): its own magazine, in the amraams() firing order
	order      *firing     // the launch order this life, seeded from the loadout by sequence(): a round burning on the rail goes first
	loadout    loadout     // the granted per-station loadout (#17): humans from the clamped join request, bots their standard
	tank       float64     // this craft's own spawn fuel, kg: the player's own request at Join, the match default for bots. Remembered because a respawn runs through enter(), not Join, and would otherwise revert to the match's load
	release    float64     // sim seconds since this craft's last missile left the rail (large when none)
	ejected    bool        // eject edge consumed this life
	wait       float64     // seconds until respawn (air mode)
	flared     float64     // sim seconds since the last flare drop (large when none)
	flares     int         // flares left this life (#43): the dispenser is a magazine now, for bots as it always was for the client
	cloud      flight.Vec3 // where the last chaff bloomed (#29): the mixed program drops chaff with every flare
	clouded    float64     // sim seconds since that bloom (large when none)
	chaff      int         // chaff cartridges left this life (#43): its own magazine, so a flare programme no longer rations the radar defence and vice versa
	loud       bool        // the jammer is RADIATING this tick (#31): armed (latest.Jammer) and painted by a threat, or within jam_hold of the last paint
	painted    uint64      // the tick after a threat last painted this craft while its jammer set listened (REC or XMIT) - a lock on it, or an active radar round hunting it; 0 never
	splinter   uint8       // the wreck that struck this craft with its pilot alive and nothing aboard alight, its pieces (scatter) or its airframe in a clip or a ram (collide), and nothing else having hurt it since; 0 none
	shorn      bool        // that strike, or an earlier one of the same wreck, tore a wing off or broke the airframe up: whatever then ends the jet is the wreck's doing (doomed)
	team       string      // "red"/"blue" in the teams mode, "" otherwise
	kills      int
	deaths     int
	emitter    int          // radar emitter state (#30): 0 silent, 1 search, 2 STT — client-reported, relayed in every pose record
	lock       int          // the STT'd slot when emitter is 2, -1 otherwise
	guiding    bool         // that STT is guiding a radar round of its own in flight at the jet it holds (#241), set each snapshot by guidance: the pose flags' high bit, which the victim's RWR flashes for
	starved    uint64       // a human's STT: the tick the notch or a jammer began starving it, 0 while it is fed (locks)
	confirmed  int          // a human's STT: the slot+1 locks() held on its last pass, 0 for none; only that lock is one already held, given radar_hold's reach and the memory
	fix        echo         // the radar's last fed look at a jet (tracked): what a lock on memory hands a round
	looks      map[int]echo // a human's search: its last look at each jet his client reports as a track, where the server says it paints him (sweep), which a TWS shot on a coasting trackfile is taken on
	discharged bool         // the fire extinguisher bottle is spent this life (NATOPS 2.14.2): there is one
	status     status       // what this craft's side needs of its IFF and Link 16, as it last reported
	reporting  bool         // it has reported one: an older client never does
	told       status       // the status the session last sent out for it: none yet has no antenna, which no status has
	relayed    uint64       // the tick after a change of its status last went out, 0 never (statuses)
	due        int          // the slot after the target whose broken lock is yet to be told, 0 none (locks)
	unlocked   uint64       // the tick after its last "unlock" went out, 0 never
	reported   uint64       // the sequence of the last radar report applied (Radar)
	broken     uint64       // the sequence of the report whose lock the unlock due was broken under
	sight      flight.Vec3  // the 9M seeker's line, world frame, as the client last reported it (#103, #143)
	slaved     bool         // it reported one: acquire searches along sight, not the nose cone
	watched    int          // one past the low 16 bits of the AIM-120 his weapon view rides, as the client last reported it; 0 for none (#285)
}

// hostile reports whether two craft may engage each other: everyone in the
// modes without sides, the other team when sides exist.
func hostile(a, b *craft) bool {
	return a.team == "" || b.team == "" || a.team != b.team
}

// audible reports whether anyone human flies on this craft's side — the
// flavour radio (#146: TALLY, rejoin) speaks only when someone can hear it;
// the urgent calls carry their own human-victim gates.
func (i *instance) audible(a *craft) bool {
	if a.team == "" {
		return false
	}
	for _, slot := range i.slots() {
		if c := i.aircraft[slot]; c != nil && !c.bot && c.team == a.team {
			return true
		}
	}
	return false
}

// Team reports the side a slot flies for, "" outside the teams mode — the
// session's chat scoping asks (#84). Tick-goroutine only, like every other
// instance call.
func (i *instance) Team(slot int) string {
	if a := i.aircraft[slot]; a != nil {
		return a.team
	}
	return ""
}

// nearest_mate finds the closest living teammate, or nil (always nil outside
// the teams mode). Friendly positions are radio truth — no perception model.
func (i *instance) nearest_mate(slot int, a *craft) *craft {
	if a.team == "" {
		return nil
	}
	var best *craft
	gap := math.MaxFloat64
	for _, other := range i.slots() {
		mate := i.aircraft[other]
		if other == slot || mate == nil || !mate.alive || mate.model == nil || mate.team != a.team {
			continue
		}
		if _, span := i.bearing(a.model.State.Position, mate.model.State.Position); span < gap {
			best, gap = mate, span
		}
	}
	return best
}

// leader resolves the aircraft a bot holds formation on between engagements
// (#140): the assigned pair lead for a wingman, or — for the odd bot a roster
// leaves unpaired — the senior human teammate, so the bot flies the player's
// wing. Leads themselves get nil (their wing formates on them), as do
// solo-flagged control bots and anyone whose partner is dead or gone.
func (i *instance) leader(slot int, a *craft) *craft {
	b := a.brain
	if a.team == "" || b == nil || b.solo {
		return nil
	}
	if b.mate >= 0 {
		if slot < b.mate {
			return nil // I lead the pair
		}
		if mate := i.aircraft[b.mate]; mate != nil && mate.alive && mate.model != nil {
			return mate
		}
		return nil
	}
	for _, other := range i.slots() {
		c := i.aircraft[other]
		if other != slot && c != nil && !c.bot && c.alive && c.model != nil && c.team == a.team {
			return c
		}
	}
	return nil
}

// arm rebinds the craft's battle body to its current model's damage state and
// fills its dispenser.
func (a *craft) arm(flares, chaff int) {
	a.condition = battle.Condition{Damager: -1}
	a.order = nil // a fresh life fires its loadout in the SMS order again
	a.body = battle.Body{
		Airframe:  a.model.Airframe,
		Parts:     battle.Parts(a.model.Airframe, stores_fitting(a.lineup())),
		Damage:    &a.model.State.Damage,
		Condition: &a.condition,
	}
	a.ammunition = rounds
	a.spent = 0                  // a fresh life, a fresh expenditure record
	a.painted, a.loud = 0, false // a fresh life has heard no threat and radiates nothing until one paints it
	a.fix = echo{}               // nor has its radar seen anything (#252)
	clear(a.looks)
	a.splinter, a.shorn, a.due = 0, false, 0
	a.confirmed = 0 // nor holds a lock the server has held (locks)
	a.charge = 0
	// The magazine is the granted loadout's round count in the SMS firing
	// order (#17). A fighting bot's brain counts its own heaters, b.missiles,
	// from the rounds its rails carry: the Fox 3 fit's two, not the Fox 2
	// fit's six, so its rack and its launch order agree.
	if a.loadout != nil {
		a.missiles = len(stores_rounds(a.loadout))
		a.amraams = len(stores_amraams(a.loadout))
	} else {
		a.missiles = 4
		a.amraams = 0
	}
	if a.brain != nil {
		a.brain.missiles = len(stores_rounds(a.lineup()))
	}
	a.release = 1e9
	a.ejected = false
	a.discharged = false
	a.flares, a.chaff = flares, chaff
}

// load is the flares and chaff each of a match's jets carries, the split the
// client's countermeasures.ts loads for the match's default dispense programme.
// Open weapons inside visual range load the mixed programme's ratio of three
// flares to two chaff, 36 and 24, so the two run dry on the same press. Beyond
// visual range the jet loads 15 flares and 45 chaff, more chaff than the radar
// programme's ratio of two to three would give: the radar round is the long
// fight's threat. Where nothing radar-guided can be fired, all 60 are flares,
// since chaff decoys only a radar round.
func load(weapons string, beyond bool) (flares, chaff int) {
	switch {
	case weapons != "open":
		return cartridges, 0
	case beyond:
		return cartridges / 4, cartridges * 3 / 4
	}
	return cartridges * 3 / 5, cartridges * 2 / 5
}

// dispenser is what each of the match's jets is armed with.
func (i *instance) dispenser() (flares, chaff int) { return load(i.weapons, i.beyond) }

// fill is what a jet's dispenser is loaded with (#233): the split its player
// chose for the flight, carried as "chaff" in the join's stores map beside the
// fuel - that many whole chaff bundles of the sixty cartridges, the rest flares
// - or, where the join names none (every bot's, and an older client's) or
// names something that is not a number, the match's own load. A match where
// nothing radar-guided can be fired loads every jet with flares alone, whatever
// its player chose, as it clamps his stores to the class (#221).
func (i *instance) fill(raw map[string]any) (flares, chaff int) {
	if i.weapons != "open" || !numeral(raw["chaff"]) {
		return i.dispenser()
	}
	chaff = int(math.Round(math.Max(0, math.Min(number(raw, "chaff"), cartridges))))
	return cartridges - chaff, chaff
}

// numeral reports whether a wire value is a number that is not NaN or an
// infinity, where number() reads anything else as zero.
func numeral(value any) bool {
	switch n := value.(type) {
	case float64:
		return !math.IsNaN(n) && !math.IsInf(n, 0)
	case float32:
		return !math.IsNaN(float64(n)) && !math.IsInf(float64(n), 0)
	case uint64, int64:
		return true
	}
	return false
}

type missile struct {
	sight    flight.Vec3 // last line-of-sight unit vector (the PN rate measurement)
	burn     float64     // boost seconds remaining
	flew     float64     // seconds since launch (fuse arming)
	lure     flight.Vec3 // a swallowed flare's fall point; guided at while blind
	blind    float64     // seconds left chasing the lure (then ballistic)
	loose    bool        // lock broken (gimbal/track/energy): ballistic, fuse still live
	shooter  int
	launcher *craft // the craft that fired it, and the life it fired in: a slot a newcomer has since taken, and a life since lost, support nothing of it (fly_radar)
	deaths   int
	target   int
	position flight.Vec3
	velocity flight.Vec3
	life     float64
	number   uint64       // per-instance launch counter, for deterministic decoys
	window   bool         // a flare window has been judged (one decoy roll per flare)
	rejected int          // flares this round has already seen through: a seeker holding a target it has resolved four times is not a fresh coin flip
	called   bool         // a teammate has called this launch to its victim (#146): one call per round, ever
	radar    *round.Model // AIM-120 (#27 phase 2c): the shared core flies it; nil for the 9M, which keeps the model above
}

// burning reports whether a round's motor still burns: the AIM-120's
// propellant, the 9M's boost.
// spent reports whether a round's time has run out (#302): its seeker, its fins
// and its fuse are gone, and it only falls, an AIM-120 to the sea and a 9M to
// its self-destruct. It can hurt no one, and nothing answers it as a threat.
// An AIM-120's life is its battery's (fly_radar).
func (m *missile) spent() bool { return m.life <= 0 }

func (m *missile) burning() bool {
	if m.radar != nil {
		return m.radar.Fuel > 0
	}
	return m.burn > 0
}

// wreck is a pilot-dead or ejected airframe that keeps flying until it hits
// something or burns out. It scores nothing, but a jet that rams it meets it
// as it would a living one (collide).
type wreck struct {
	model    *flight.Model
	burn     [2]float64
	life     float64
	throttle float64 // the levers as the pilot left them: friction-held, and nobody moves them now
	reheat   float64
	lean     float64     // a small standing roll: no airframe is rigged perfectly, and a stick-free jet spirals rather than gliding flat
	slot     int         // whose pilot was lost: good only with a number not seen before, since the slot flies again
	number   uint8       // the wreck's own name on the wire, 1-255 and never 0, so a client keeps one mesh per wreck while the list is pruned
	flown    uint64      // the tick after its model last flew as the jet (judge): drift leaves it that tick, as it has flown it already; 0 for a wreck that has not
	body     battle.Body // what collide strikes: the airframe's shared parts and the model's damage, built once; its rails are read from the model each tick, as a living jet's are (battle.Advance)
}

type instance struct {
	rehearsals  int     // arbiter re-plans spent this tick (#256): the allowance that bounds the rollout cost by construction
	mode        string  // furball (open, endless) or joust (1v1, decided by the first kill and what the fallen jet left flying)
	started     bool    // joust: false until BOTH players are present — the first joiner is held frozen at the ring, and the pair merges fresh together
	merged      bool    // joust: weapons hold until the MERGE — either aircraft crossing the other's 3/9 line (x < -margin in the other's body frame); one-shot, announced with a "fighton" event
	missiles    bool    // rule: any missiles allowed (weapons != "guns" — kept for the gates that only care about that much)
	weapons     string  // the loadout class rule (#32): "guns" | "fox2" | "open"
	ground      bool    // air-to-ground open (claude/plans/air-ground.md): a developer's match, whose create form alone offers it; it opens A/G stores and the damage rules that come with them (a jet hit by its own weapons, bursts reaching every jet near them). Without it every rule stays as before, whoever joins
	apart       float64 // BVR spawn separation, m (0 = the merge ring): the joust's BVR start, and the spaced/anchored spawn distance
	opening     Opening // the BVR joust's drawn start (#46)
	beyond      bool    // the fight opens beyond visual range: a BVR joust, whose jets load for the radar round first
	tank        float64 // spawn fuel load, kg (the session's "fuel" parameter, in pounds on the wire)
	environment flight.Environment
	wakes       flight.Wakes // every jet's trailing vortices, laid from its track: each jet flies through the others' and, once it is old enough, its own
	debris      []cloud      // the wreckage of every airframe that broke up, while it can still strike (battle/debris.go): laid where it broke, met each tick
	sky         string       // session cloud preset (bot visibility occlusion)
	night       bool         // session time of day (bot visual range and glare)
	cheat       struct {
		invulnerable bool // humans take no weapon damage; bots still do (crashes still kill)
		ammunition   bool // guns and missiles never deplete — humans and bots alike
		fuel         bool // the tank never depletes — humans and bots alike
	}
	aircraft map[int]*craft
	chart    *chart    // the map: the world every model flies against, and its name and hash for the welcome
	ship     ship.Ship // the carrier's steering: it writes the chart's carrier's track (underway.go)
	flying   []*missile
	rounds   []battle.Round // gun rounds in flight: spawned by guns(), flown and resolved by fly() (#real-TOF)
	bombs    []battle.Bomb  // bombs in their fall: released by release(), flown and burst by plunge() (#36)
	craters  [][5]float64   // the bombs' craters, for the welcome: each where it burst in the match's frame, its radius and depth
	clouds   []battle.Cloud // bombs' bursts spreading out: left by plunge(), resolved against every jet by spread() (#33)
	wrecks   []*wreck
	downed   uint8 // the last wreck's number (down): 1-255, wrapping back to 1
	launched uint64
	drops    uint64 // the bombs released in the match: each one's number (#36)
	events   []map[string]any
	finished bool
	decided  *verdict // a joust's first kill, until it is known whether the fallen jet's rounds down the winner too
	results  map[string]any
	score    map[string]int // teams mode: running team score (enemy kill +1, teammate kill -1)
	warned   map[int]uint64 // last BREAK call per menaced human slot (#139): one warning per victim per few seconds, whoever calls it

	stepped    uint64         // the tick Step is on, so handlers off the Step path (Jettison) share its clock
	jettisoned map[int]uint64 // last jettison tick per slot: the cooldown's clock, same shape as warned

	bots int // practice bots reserved from the server-wide budget, released by Close
}

// BOTS_MAXIMUM is how many practice bots this SERVER will fly at once, across
// every session. Each is a full aircraft stepped at 60 Hz, and a session is
// created by an unauthenticated POST, so without a server-wide ceiling the
// per-session clamp of 99 multiplied by the 100-session cap: thousands of
// simulated jets on one machine with nobody connected.
//
// Sized for the practice cases the feature exists for — a solo pilot against a
// handful of bots, or a full furball — several times over, while staying a
// small fraction of what the machine could be asked for before.
const BOTS_MAXIMUM = 200

// ROUNDS_MAXIMUM bounds how many gun rounds one arena holds in flight. Every
// other per-round collection is capped — missiles at 256, wrecks at 4 — and
// this one was not, while fly() tests each round against each living aircraft.
// Measured 2026-09-08: the densest roster the clamps permit (99 bots) peaks at
// 1,729 rounds over three minutes and spends 113 us a tick flying them, so this
// ceiling is four times clear of real play and never trims an honest furball.
// It is here for the case the arithmetic in the entry assumed: rounds arrive at
// 100/s per firing aircraft and live 4 s, so a roster that all held the trigger
// — a human can, and the ammunition cheat refills the magazine to let him keep
// holding it — reaches tens of thousands, where the same pass costs 30 ms
// against a 16.7 ms tick. Oldest rounds are dropped, which is the right end:
// they are the closest to expiring anyway.
const ROUNDS_MAXIMUM = 8000

var bots_live atomic.Int64

// bots_reserve grants up to want bots from the server-wide budget, returning
// how many were actually granted (zero when the budget is spent). Reserve then
// trim rather than check then reserve: two concurrent Creates must not both
// pass the last slot.
func bots_reserve(want int) int {
	if want <= 0 {
		return 0
	}
	live := bots_live.Add(int64(want))
	if over := live - BOTS_MAXIMUM; over > 0 {
		if over >= int64(want) {
			bots_live.Add(-int64(want))
			return 0
		}
		bots_live.Add(-over)
		return want - int(over)
	}
	return want
}

// bots_release returns a reservation to the budget.
func bots_release(count int) {
	if count > 0 {
		bots_live.Add(-int64(count))
	}
}

// Close releases this match's share of the bot budget. The server calls it
// once, when the session ends (game.Closer).
func (i *instance) Close() {
	bots_release(i.bots)
	i.bots = 0
}

// slots iterates the aircraft in slot order: map order is random per
// process, and battle rolls are keyed on tick — determinism requires a
// stable iteration order.
func (i *instance) slots() []int {
	order := make([]int, 0, len(i.aircraft))
	for slot := range i.aircraft {
		order = append(order, slot)
	}
	sort.Ints(order)
	return order
}

// spawn resets a model to the merge ring, facing the centre: slots 0/1 meet
// head-on (the joust pair); later slots spread by the golden angle. Sides
// spawn in opposing 120° arcs — red centred on one bearing, blue opposite —
// so a team match opens as a line-abreast wall meeting a wall.
func (i *instance) spawn(slot int, m *flight.Model, team string, tank float64) {
	m.State.Time = i.clock() // the session's clock, which places the carrier: Level keeps it
	if i.apart > 0 && i.bvr(slot, m, team, tank) {
		return
	}
	angle := float64(slot) * math.Pi
	if slot > 1 {
		angle = float64(slot) * 2.399963
	}
	if team != "" {
		base := 0.0
		if team == "blue" {
			base = math.Pi
		}
		angle = base + (math.Mod(float64(slot)*2.399963, 2)-1)*math.Pi/3
	}
	r := i.opened()
	position := r.Point(flight.Vec3{X: math.Cos(angle) * ring, Y: altitude, Z: math.Sin(angle) * ring})
	inward := r.Vector(flight.Vec3{X: -math.Cos(angle), Y: 0, Z: -math.Sin(angle)})
	m.State = flight.Level(m, position, inward, speed, tank)
}

// opened is the motion from the frame a match opens in - the chart's, round
// the anchor its map is laid about - to the session's: the spawns' ring, the
// team walls and the joust's line are drawn there, level, y up.
func (i *instance) opened() flight.Rigid {
	return flight.Between(i.environment.Charted(), i.environment.Theatre())
}

// fight is the level frame under the living jets' centre of mass, but slot's,
// as motions to it from the session's frame and back, and the centre in it:
// where a re-entry is laid, level, y up, however far the fight has drifted.
// None found when no other jet is alive.
func (i *instance) fight(slot int) (into, back flight.Rigid, centre flight.Vec3, found bool) {
	// slots(), not a bare range: floating-point addition is not associative,
	// so a randomised map order would move the spawn - and the whole fight
	// after it - between runs (#133).
	count := 0
	for _, other := range i.slots() {
		b := i.aircraft[other]
		if other == slot || b == nil || !b.alive || b.model == nil {
			continue
		}
		centre = centre.Add(b.model.State.Position)
		count++
	}
	if count == 0 {
		return flight.Identity, flight.Identity, flight.Vec3{}, false
	}
	centre = centre.Scale(1 / float64(count))
	theatre := i.environment.Theatre()
	level := theatre.Level(centre)
	into = flight.Between(theatre, level)
	return into, into.Inverse(), into.Point(centre), true
}

// enter places a jet ARRIVING at a fight already under way - a player joining
// mid-match, or a life after a death - as against spawn(), which lays out the
// start of a match. In an open match an arrival is placed clear of everyone's
// guns and pointed at the fight: spawn's ring is drawn round the world's
// centre, so as a furball drifts it drops a re-entry inside somebody's pipper
// or a minute's transit away, whichever the wandering happens to give. The
// separated shapes and the team walls keep their own geometry, which is the
// match's shape rather than a re-entry.
func (i *instance) enter(slot int, m *flight.Model, team string, tank float64) {
	m.State.Time = i.clock()
	if team == "" && i.mode != "joust" {
		if position, facing, found := i.clearing(slot); found {
			m.State = flight.Level(m, position, facing, speed, tank)
			return
		}
	}
	i.spawn(slot, m, team, tank)
}

// clearing places an open-match arrival outside everyone's gun reach and
// reports whether it found one: candidate bearings on the golden angle round
// the fight's centre of mass, the merge ring first and further out if the
// inner one is crowded, taking the first that stands `clearance` from every
// living jet and the roomiest tried if none does. The nose points at the
// fight, so a life begins with a look and a turn in, never in a pipper. An
// empty room has nothing to clear and the caller's merge ring stands.
func (i *instance) clearing(slot int) (flight.Vec3, flight.Vec3, bool) {
	_, back, centre, found := i.fight(slot)
	if !found {
		return flight.Vec3{}, flight.Vec3{}, false
	}
	nearest := func(local flight.Vec3) float64 {
		at := back.Point(local)
		least := math.MaxFloat64
		for _, other := range i.slots() {
			b := i.aircraft[other]
			if other == slot || b == nil || !b.alive || b.model == nil {
				continue
			}
			if span := b.model.State.Position.Subtract(at).Length(); span < least {
				least = span
			}
		}
		return least
	}
	best, room := flight.Vec3{}, -1.0
	for step := 0; step < 24; step++ {
		// The golden angle spreads the candidates, and the slot's own offset
		// spreads two players re-entering on the same tick.
		angle := float64(slot+step) * 2.399963
		at := flight.Vec3{X: centre.X, Y: altitude, Z: centre.Z}
		radius := ring + float64(step/8)*clearance
		at.X += math.Cos(angle) * radius
		at.Z += math.Sin(angle) * radius
		if space := nearest(at); space > room {
			best, room = at, space
		}
		if room >= clearance {
			break
		}
	}
	facing := centre.Subtract(best)
	facing.Y = 0
	if facing.Length() < 1 {
		facing = flight.Vec3{X: 1}
	}
	return back.Point(best), back.Vector(facing.Normalize()), true
}

// bvr places a spawn for the separated match shapes (#32) and reports
// whether it did: the joust pair head-on across the full derived separation;
// anchored team walls, each side line abreast at its own anchor facing the
// other's; and spaced open respawns re-entering half the separation from the
// fight's centre of mass, approaching it — every life begins with a commit
// under the RWR rather than a merge. An empty open room falls back to the
// merge ring (nothing to space from).
func (i *instance) bvr(slot int, m *flight.Model, team string, tank float64) bool {
	radius := i.apart / 2
	if team != "" {
		base := 0.0
		if team == "blue" {
			base = math.Pi
		}
		inward := flight.Vec3{X: -math.Cos(base), Y: 0, Z: -math.Sin(base)}
		across := flight.Vec3{X: -inward.Z, Z: inward.X}
		position := flight.Vec3{X: math.Cos(base) * radius, Y: bvraltitude, Z: math.Sin(base) * radius}
		position = position.Add(across.Scale(float64((slot%9)-4) * 500)) // line abreast, not a queue
		r := i.opened()
		m.State = flight.Level(m, r.Point(position), r.Vector(inward), bvrspeed, tank)
		return true
	}
	if i.mode == "joust" {
		spawn := i.opening.state(slot, i.apart)
		r := i.opened()
		m.State = flight.Level(m, r.Point(spawn.Position), r.Vector(spawn.Velocity.Normalize()), i.opening.Speed[slot%2], tank)
		return true
	}
	// The spaced respawn point is derived from the fight's centre of mass,
	// summed in slot order (fight): measured before that, eight respawns into
	// one developed 20-bot fight produced eight different positions (#133).
	_, back, centre, found := i.fight(slot)
	if !found {
		return false // an empty room: the merge ring is fine
	}
	angle := float64(slot) * 2.399963 // golden-angle bearings: re-entries spread, never queue up a lane
	away := flight.Vec3{X: math.Cos(angle), Z: math.Sin(angle)}
	position := flight.Vec3{X: centre.X + away.X*radius, Y: bvraltitude, Z: centre.Z + away.Z*radius}
	m.State = flight.Level(m, back.Point(position), back.Vector(away.Scale(-1)), bvrspeed, tank)
	return true
}

// state_payload is one aircraft's snapshot entry: the legacy derived fields
// every client renders from, the world velocity, and the full encoded core
// state whose own entry feeds the sender's prediction replay.
// wire_tail is the ranges of the wire core's quantized tail words, by word:
// the unit interval the wire carries maps onto [least, most]. The Air client
// expands the tail with the same table (net.ts WIRE_TAIL); every word not in it
// is a loss, a jam or a latch on [0, 1]. A signed word left off it was clamped
// to zero, so a nose-down PA trim, a left roll trim, a flap raised by a roll
// command and toe-out all reached the client as nothing, and its prediction was
// restarted from a state the server did not have.
var wire_tail = func() map[int][2]float64 {
	tail := 57 + flight.Elements + flight.Channels // Loss, the first word past the losses and the jams
	flaps := [2]float64{-0.14, 0.79}               // the trailing edge, rad: 8 degrees up, 45 down
	return map[int][2]float64{
		tail:      {0, 8000},     // Loss, kg
		tail + 4:  {-1.5, 1.5},   // Pitchwash, rad/s
		tail + 5:  {-0.07, 0.07}, // the PA trim datum, rad: 4 degrees either way
		tail + 7:  {-0.06, 0.06}, // the roll-trim datum, stick fraction
		tail + 8:  {0, 8000},     // external fuel in the wing tanks, kg
		tail + 9:  {0, 8000},     // and the centreline's
		tail + 16: flaps,         // the trailing-edge flaps, left
		tail + 17: flaps,         // and right
		tail + 18: {-0.27, 0.53}, // the rudders' toe, rad: 15 degrees out, 30 in
	}
}()

// wire_range is a tail word's range on the wire.
func wire_range(word int) (float64, float64) {
	if r, found := wire_tail[word]; found {
		return r[0], r[1]
	}
	return 0, 1
}

func state_payload(m *flight.Model) map[string]any {
	s := &m.State
	direction := s.Velocity.Normalize()
	if s.Velocity.Length() < 1 {
		direction = s.Attitude.Rotate(flight.Vec3{X: 1})
	}
	words := make([]float64, flight.Size)
	s.Encode(words)
	// The wire core: 57 base words at full precision, then the tail QUANTIZED
	// to uint16 - at float64 it pushed the snapshot past the QUIC datagram MTU
	// (SendDatagram drops oversized frames silently; TestPair catches it). The
	// client re-expands it to the flight core's flight.Size words before the
	// core feeds prediction; each word's step is its range over 65535, far
	// below anything the aero can feel.
	core := make([]byte, 57*8+(flight.Size-57)*2)
	for i := 0; i < 57; i++ {
		binary.LittleEndian.PutUint64(core[i*8:], math.Float64bits(words[i]))
	}
	for i := 57; i < flight.Size; i++ {
		least, most := wire_range(i)
		binary.LittleEndian.PutUint16(core[57*8+(i-57)*2:], uint16(clamp((words[i]-least)/(most-least), 0, 1)*65535+0.5))
	}
	at := datum(m) // where a spawn is placed and drawn from; the core words carry the centre of mass
	return map[string]any{
		"position":  []float64{at.X, at.Y, at.Z},
		"direction": []float64{direction.X, direction.Y, direction.Z},
		"attitude":  []float64{s.Attitude.W, s.Attitude.X, s.Attitude.Y, s.Attitude.Z},
		"speed":     s.Velocity.Length(),
		"velocity":  []float64{s.Velocity.X, s.Velocity.Y, s.Velocity.Z},
		"core":      core,
	}
}

// Occupied reports a slot already flying (game.Occupancy, #257). Bots take
// the slot space from the top down and the server assigns joining players
// from the bottom up out of its own player map, which cannot see them — so
// without this every joiner past the first landed on a bot, Join overwrote
// it unconditionally, and the creator's roster quietly evaporated as people
// arrived. Nothing panicked, which is what made it hard to see from outside.
func (i *instance) Occupied(slot int) bool { return i.aircraft[slot] != nil }

func (i *instance) Join(player game.Player) (map[string]any, error) {
	if i.finished {
		return nil, errors.New("over")
	}
	if i.aircraft[player.Slot] != nil {
		// Belt and braces with Occupied above: never overwrite a live
		// aircraft, whoever chose the slot. A refused join is recoverable;
		// a silently deleted bot is not.
		return nil, errors.New("slot taken")
	}
	// A joust seats its pair once and only once: after the start, a seat left
	// empty is the fallen pilot's, or the deserter's, and a newcomer in it would
	// fly a fresh armed jet into a decision that is not his.
	if i.mode == "joust" && (i.started || len(i.aircraft) >= 2) {
		return nil, errors.New("full")
	}
	// The airframe, granted like the loadout below: a valid request is
	// honoured, anything else flies the default. The requested type would
	// arrive on the join payload (the empty request is today's only case);
	// route whatever it carries through Grant, never Get — an unknown name
	// through Get hands flight.New a nil to dereference, and that panic
	// takes the whole session down.
	kind, airframe := aircraft.Grant("")
	team := ""
	if i.mode == "teams" {
		// Pick-on-join: honour a valid choice, assign anything else to the
		// smaller side (red on a tie — deterministic, and the client suggests
		// the smaller side anyway so the server assignment is the fallback).
		team = player.Team
		if team != "red" && team != "blue" {
			red, blue := 0, 0
			for _, b := range i.aircraft {
				switch b.team {
				case "red":
					red++
				case "blue":
					blue++
				}
			}
			team = "red"
			if blue < red {
				team = "blue"
			}
		}
	}
	m := flight.New(airframe, i.environment, i.chart.world)
	// The player's own fuel (2026-09-15), bounded by the airframe's tank and
	// nothing else: their weight-versus-endurance trade to make and to pay
	// for. It must be settled BEFORE enter() lays the jet down, and remembered
	// on the craft, because a respawn re-enters without a join request.
	tank := stores_fuel(player.Stores, airframe.Mass.Fuel, i.tank)
	// The requested loadout, validated and clamped against the match's
	// missiles rule (#17): the granted result spawns and is what everyone is
	// told about; the client's persisted choice is never echoed back. It is
	// mounted before enter() lays the jet down, so the trim is of the jet as
	// it flies and not the bare airframe.
	a := &craft{player: player, kind: kind, model: m, alive: true, flared: 1e9, clouded: 1e9, team: team, loadout: i.grant(player.Stores), tank: tank}
	a.arm(i.fill(player.Stores))
	a.rearm()
	i.enter(player.Slot, m, team, tank)
	i.aircraft[player.Slot] = a
	// The full roster, to the joiner alone in its welcome: names, sides, AND
	// loadouts for bots and humans alike (the transport's own player list
	// carries no team, so a late joiner would otherwise never learn the sides
	// already in the fight; the loadout is how remotes render each other's
	// stores). Everyone else is told of the newcomer alone: broadcasting the
	// whole roster on every join put a match's every aircraft in each player's
	// reliable queue once per join, and a few dozen joins in one tick filled
	// every queue, which closes its player as slow.
	roster := []map[string]any{}
	for _, slot := range i.slots() {
		b := i.aircraft[slot]
		roster = append(roster, map[string]any{"slot": slot, "name": b.player.Name, "team": b.team, "stores": b.loadout})
	}
	i.events = append(i.events, map[string]any{"kind": "roster", "slot": player.Slot, "name": a.player.Name, "team": a.team, "stores": a.loadout})
	if i.mode == "joust" && len(i.aircraft) == 2 && !i.started {
		// The pair is complete THIS instant: the match starts, and both merge
		// fresh and simultaneously however long the first arrival sat frozen.
		// Nothing of a pilot who came and went before is left in it.
		i.started = true
		i.decided, i.wrecks, i.debris = nil, nil, nil
		if i.apart > 0 {
			// BVR start (#32): no merge hold — the derived separation is the
			// organisation phase, and the fighton releases both clients now.
			i.merged = true
			i.events = append(i.events, map[string]any{"kind": "fighton"})
		}
		for _, slot := range i.slots() {
			b := i.aircraft[slot]
			i.spawn(slot, b.model, b.team, b.tank)
			b.model.State.Damage = flight.DamageState{}
			// The full grant, as a respawn gives: stores jettisoned in the
			// waiting room are not carried into the match.
			i.regrant(slot, b)
			b.arm(i.fill(b.player.Stores))
			b.rearm()
			b.alive = true
			i.events = append(i.events, map[string]any{"kind": "respawn", "slot": slot, "state": state_payload(b.model)})
		}
	}
	waiting := i.mode == "joust" && !i.started
	welcome := map[string]any{"state": state_payload(a.model), "model": flight.Version, "aircraft": kind, "waiting": waiting, "mode": i.mode, "roster": roster,
		"map": map[string]any{"name": i.chart.name, "hash": i.chart.hash}, "ship": i.voyage(), "wind": []float64{i.environment.Wind.X, i.environment.Wind.Y, i.environment.Wind.Z},
		"craters": i.craters}
	if i.mode == "teams" {
		welcome["team"] = team
		welcome["score"] = map[string]any{"red": i.score["red"], "blue": i.score["blue"]}
	}
	return welcome, nil
}

func (i *instance) Leave(player game.Player) {
	delete(i.aircraft, player.Slot)
	i.wakes.Forget(player.Slot)
	if i.mode != "joust" || !i.started {
		i.retire(player.Slot)
	}
	if i.mode != "joust" || !i.started || i.finished {
		return
	}
	// A kill waiting on the fallen jet's rounds: the winner walking out before
	// it is known keeps nothing - nobody wins, and the fallen jet is still the
	// one shot down, so it is no mutual kill - and the fallen player leaving
	// changes nothing, since what he fired flies on without him.
	if d := i.decided; d != nil {
		if player.Slot == d.winner {
			i.finish(-1, d.loser)
		}
		return
	}
	// A joust abandoned mid-fight ends in favour of whoever stayed — but only
	// once it actually started: bailing out of the waiting room is not a win.
	if len(i.aircraft) == 1 {
		for slot := range i.aircraft {
			i.finish(slot, player.Slot)
		}
	}
}

// retire ends a departed slot's claim on what it left behind. The next joiner
// is seated in the lowest free slot, normally the one just vacated, so a
// missile, a gun round, a bomb or its burst, or a jet's last damage still
// naming the slot credited him with the leaver's kills, or charged him with
// friendly fire, and let the leaver's rounds pass through him as his own. Each
// flies on credited to nobody (-1), which every reader of a slot takes as no
// one; a missile keeps its launcher, so the wire still calls it a stray. A
// joust that has started seats no one in a seat left empty, and reads the
// fallen jet's slot on what it left flying (undecided), so it is not retired.
func (i *instance) retire(slot int) {
	for _, m := range i.flying {
		if m.shooter == slot {
			m.shooter = -1
		}
	}
	for r := range i.rounds {
		if i.rounds[r].Shooter == slot {
			i.rounds[r].Shooter = -1
		}
	}
	for b := range i.bombs {
		if i.bombs[b].Shooter == slot {
			i.bombs[b].Shooter = -1
		}
	}
	for c := range i.clouds {
		if i.clouds[c].Shooter == slot {
			i.clouds[c].Shooter = -1
		}
	}
	for _, a := range i.aircraft {
		if a.condition.Damager == slot {
			a.condition.Damager = -1
		}
	}
}

// free reports whether weapons are enabled: jousts hold fire until the merge.
func (i *instance) free() bool { return i.mode != "joust" || i.merged }

// merge watches the joust pair for the 3/9-line crossing — the BFM merge: the
// fight is on when either aircraft passes behind the other's wing line (a few
// metres of margin so mutual-beam jitter cannot flicker it). One-shot.
func (i *instance) merge() {
	if i.mode != "joust" || i.merged || !i.started {
		return
	}
	slots := i.slots()
	if len(slots) < 2 {
		return
	}
	a, b := i.aircraft[slots[0]], i.aircraft[slots[1]]
	if a.model == nil || b.model == nil {
		return
	}
	behind := func(from, of *flight.Model) bool {
		rel := flight.Vec3{
			X: (from.State.Position.X - of.State.Position.X),
			Y: from.State.Position.Y - of.State.Position.Y,
			Z: (from.State.Position.Z - of.State.Position.Z),
		} // Shortest returns b-a: arguments ordered (of, from) so rel = from - of""}
		return rel.Dot(of.State.Attitude.Rotate(flight.Vec3{X: 1})) < -5
	}
	if behind(a.model, b.model) || behind(b.model, a.model) {
		i.merged = true
		i.events = append(i.events, map[string]any{"kind": "fighton"})
	}
}

// finite reports whether every value of a flight state is a number: one that
// is not has no place.
func finite(s *flight.State) bool {
	sum := s.Position.Length() + s.Velocity.Length() + s.Omega.Length() + s.Attitude.W + s.Attitude.X + s.Attitude.Y + s.Attitude.Z
	return !math.IsNaN(sum) && !math.IsInf(sum, 0)
}

// intact reports whether a flight state is one an airframe can be in: every
// value a number, under 1,500 m/s (Mach 4.4 at sea level) and turning under
// 15 rad/s, where a wingtip six metres out already pulls 138 g. Healthy fights
// stay under 7 rad/s; a damaged jet's tumble has been seen at 20 and then gone
// to not-a-number in one step.
func intact(s *flight.State) bool {
	return s.Velocity.Length() < 1500 && s.Omega.Length() < 15 && !math.IsNaN(s.Position.Length()) && !math.IsInf(s.Position.Length(), 0)
}

// trigger is the craft's inputs as the flight core should see them: the fire
// flag only while rounds actually leave - a loaded drum, and the weapons free
// (a joust holds them until the merge) - so the core's recoil follows the gun
// rather than the button. The server steps every jet through this; the
// single-player bandit's brain reads its belt itself and never presses dry.
func (a *craft) trigger(free bool) flight.Inputs {
	in := a.latest
	in.Fire = in.Fire && a.ammunition > 0 && free
	return in
}

// input converts a wire sample into flight inputs.
// The packed controls (#294): batch.ts writes a sample's controls as this
// record, not as a map of named fields, whose names were three quarters of
// every input datagram. Little-endian: nine float64s, axes' order, exactly as
// the client's prediction flew them; then the external tank switches, the
// nosewheel steering, the flaps and a TWS shot's slot (-1 none) a byte each;
// then the on/off controls a bit each, switches' order. batch.ts's CONTROLS,
// AXES and SWITCHES must match, in the same release.
const record = 81

var axes = [...]string{"pitch", "roll", "yaw", "throttle", "speedbrake", "reheat", "trim", "lean", "held"}

var switches = [...]string{"brake", "bypass", "retract", "emergency", "mechanical", "spin", "uncooled", "reset", "onspeed", "reverted", "unlocked", "gear", "hook", "probe", "eject", "override", "dump", "port", "starboard", "fire", "flare", "chaff", "missile", "radar", "visual", "jammer", "solo", "extinguish"}

// carried names every control the record holds: a sample with the record
// takes them from it alone.
var carried = func() map[string]bool {
	named := map[string]bool{"controls": true, "wing": true, "centre": true, "steering": true, "flap": true, "track": true}
	for _, name := range axes {
		named[name] = true
	}
	for _, name := range switches {
		named[name] = true
	}
	return named
}()

// unpack reads a sample's packed controls into the named fields input() and
// the rest of Step read, beside the keys the sample carries itself: its
// sequence and steps, and on the newest its status, the seeker's line and the
// round the weapon view rides. A sample without the record is read as it
// stands (a test's); with the record, a control named beside it is not read,
// and a record not the size the client writes holds nothing, no axis and no
// switch.
func unpack(data map[string]any) map[string]any {
	raw, present := data["controls"]
	if !present {
		return data
	}
	out := make(map[string]any, len(data)+len(axes)+8)
	for k, v := range data {
		if !carried[k] {
			out[k] = v
		}
	}
	packed, _ := raw.([]byte)
	if len(packed) != record {
		return out
	}
	for k, name := range axes {
		out[name] = math.Float64frombits(binary.LittleEndian.Uint64(packed[k*8:])) // number() refuses a NaN or an infinity
	}
	at := 8 * len(axes)
	out["wing"], out["centre"], out["steering"] = float64(int8(packed[at])), float64(int8(packed[at+1])), float64(int8(packed[at+2]))
	out["flap"] = float64(packed[at+3])
	if track := int8(packed[at+4]); track >= 0 {
		out["track"] = float64(track)
	}
	bits := binary.LittleEndian.Uint32(packed[at+5:])
	for k, name := range switches {
		if bits&(1<<k) != 0 {
			out[name] = true
		}
	}
	return out
}

// input decodes one sample of a client's controls. Reverted and Mechanical are
// never taken from it: each is a failure the client judged - mission computer
// 1 lost, all electrical power gone - and the server models neither, so a
// client holding "reverted" flew the placard g at any weight and rolled a
// tanked jet a third faster, for nothing. A match flies with both computers
// and both generators, and the client's prediction does too.
func input(data map[string]any) flight.Inputs {
	flag := func(key string) bool { v, _ := data[key].(bool); return v }
	position := func(key string) int { return int(clamp(math.Round(number(data, key)), -1, 1)) } // a three-position switch
	return flight.Inputs{
		Pitch:      clamp(number(data, "pitch"), -1, 1),
		Roll:       clamp(number(data, "roll"), -1, 1),
		Yaw:        clamp(number(data, "yaw"), -1, 1),
		Throttle:   clamp(number(data, "throttle"), 0, 1),
		Speedbrake: clamp(number(data, "speedbrake"), 0, 1),
		Reheat:     clamp(number(data, "reheat"), 0, 1),
		Trim:       clamp(number(data, "trim"), -1, 1),
		Lean:       clamp(number(data, "lean"), -1, 1),
		Reset:      flag("reset"),
		Onspeed:    flag("onspeed"),                   // the pitch trim alone back to on-speed; an older client never sends it
		Held:       math.Max(0, number(data, "held")), // wing fuel held at INHIBIT, kg: it only takes from what the engines may burn
		Flap:       clamp(number(data, "flap"), 0, 2),
		Unlocked:   flag("unlocked"), // the wing fold handle out of LOCK: the ailerons faired, which only takes roll away; an older client never sends it and keeps them
		Brake:      flag("brake"),
		Bypass:     flag("bypass"),       // the ANTI SKID switch OFF; an older client never sends it and keeps protected brakes
		Steering:   position("steering"), // nosewheel steering: -1 off, 0 LOW, +1 HI; absent reads LOW
		Gear:       flag("gear"),
		Emergency:  flag("emergency"),                            // the gear handle turned and pulled: the emergency extension
		Spin:       flag("spin"),                                 // the spin recovery switch at RCVY; an older client never sends it and keeps NORM
		Transfer:   [2]int{position("wing"), position("centre")}, // the EXT TANKS switches: -1 STOP, 0 NORM, +1 ORIDE; absent reads NORM
		Probe:      flag("probe"),
		Hook:       flag("hook"),
		Launch:     flag("launch"),
		Retract:    flag("retract"), // the LAUNCH BAR switch at RETRACT; an older client never sends it and keeps the crew's hook-up
		Override:   flag("override"),
		Dump:       flag("dump"),
		Secure:     [2]bool{flag("port"), flag("starboard")}, // per-engine fuel OFF: engine 0 is the port core
		Eject:      flag("eject"),
		Fire:       flag("fire"),
		Flare:      flag("flare"),
		Chaff:      flag("chaff"),
		Solo:       flag("solo"),       // the flare alone - the dispenser at BYPASS, or a programme step without chaff; an older client never sends it and keeps the mixed programme
		Extinguish: flag("extinguish"), // the FIRE EXTGH pushbutton, an edge
		Missile:    flag("missile"),
		Radar:      flag("radar"),
		Visual:     flag("visual"),   // an older client never sends it, and its VISUAL shot stays refused
		Track:      designated(data), // an older client never sends it, and needs an STT for a supported shot
		Uncooled:   flag("uncooled"), // the IR COOL switch at OFF: an older client never sends it, and its seeker stays cooled
		Jammer:     flag("jammer"),
		Sequence:   uint32(number(data, "sequence")),
	}
}

// designated reads the slot a TWS shot names (#270), the "track" a radar
// trigger edge carries, as one past it: 0 for none, or for anything that is
// not a slot.
func designated(data map[string]any) int {
	slot, ok := whole(data["track"])
	if !ok || slot < 0 || slot > slot_most {
		return 0
	}
	return slot + 1
}

// watching reads the dart number the pilot's weapon view rides (#285), one
// past it: 0 for none (-1), or for anything that is not a dart's number. A
// sample without the field keeps the one before: only the newest sample of a
// datagram carries it, and after a lost datagram the next one's older samples
// are flown first, so reading their silence as none dropped the ridden round
// from the six darts for a tick, which ends the client's watch.
func watching(data map[string]any, previous int) int {
	value, present := data["watched"]
	if !present {
		return previous
	}
	number, ok := whole(value)
	if !ok || number < 0 || number > 65535 {
		return 0
	}
	return number + 1
}

func clamp(v float64, low float64, high float64) float64 {
	return math.Max(low, math.Min(high, v))
}

func number(data map[string]any, key string) float64 {
	var v float64
	switch n := data[key].(type) {
	case float64:
		v = n
	case float32:
		v = float64(n)
	case uint64:
		v = float64(n)
	case int64:
		v = float64(n)
	default:
		return 0
	}
	// Reject non-finite wire numbers centrally (#174): a hostile client can
	// CBOR-encode NaN or ±Inf, and clamp() (math.Min/Max) passes NaN straight
	// through into the AUTHORITATIVE flight state — attitude, velocity,
	// snapshots, sort comparisons — corrupting the whole session from one
	// datagram. Inf survives a clamped field but not the ungated ones
	// (sequence, the fuel/bots session parameters), so bar both. Zero is the
	// safe neutral for every consumer: a clamped control centres, a >0-gated
	// parameter falls through to its default.
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

func (i *instance) Step(tick uint64, inputs map[int][]game.Input) {
	dt := 1.0 / 60
	i.stepped = tick // Jettison runs on this goroutine but off this call: it reads the clock here
	i.rehearsals = 0 // the tick's arbiter allowance (#256)
	i.locks(tick)    // before any input reads a lock: the AMRAAM's trigger is among them
	// In slot order, never the map's: a launch numbers its round as it is
	// taken, and the number keys the round's decoy and re-acquisition rolls,
	// so two players firing on one tick must be taken the same way every run.
	order := make([]int, 0, len(inputs))
	for slot := range inputs {
		order = append(order, slot)
	}
	sort.Ints(order)
	// A joust's waiting room flies nothing and loses nothing: no physics runs
	// until the pair is complete, and no edge is taken from a jet held at the
	// ring. An ejection there would leave the pilot's jet a wreck and the
	// match decided before it began.
	waiting := i.mode == "joust" && !i.started
	for _, slot := range order {
		list := inputs[slot]
		a := i.aircraft[slot]
		if a == nil || len(list) == 0 {
			continue
		}
		for k := range list {
			list[k].Data = unpack(list[k].Data) // the packed controls read into the fields below (#294)
		}
		previous := a.latest                                // edges span the batch boundary: a held button is one press, not one per sample
		a.sight, a.slaved = sighted(list[len(list)-1].Data) // the newest sample carries it, as it does the status
		a.watched = watching(list[len(list)-1].Data, a.watched)
		for _, sample := range list {
			if waiting {
				break
			}
			in := input(sample.Data)
			// Flare and missile are EDGES with server-side cooldowns, never
			// levels: as levels, every input sample fired (up to 64/tick), so
			// a hostile client had unlimited missiles and an amplified
			// reliable-broadcast flare storm. Bots bypass this path entirely
			// (their own discipline in bot.go), so their behaviour is untouched.
			if in.Flare && !previous.Flare && a.alive && a.flared > 0.5 {
				// The mixed program (#29): every dispense is a flare AND a
				// chaff bloom — one key, both effects, and the round package's
				// doppler gate decides whether the chaff matters. Each comes
				// from its own magazine (#43), counted here rather than
				// trusted to the client: a magazine that runs out stops that
				// half of the programme and the other half keeps working.
				if a.flares > 0 || i.cheat.ammunition {
					a.flared = 0
					if !i.cheat.ammunition {
						a.flares--
					}
					i.events = append(i.events, map[string]any{"kind": "flare", "slot": slot})
				}
				if !in.Solo && (a.chaff > 0 || i.cheat.ammunition) {
					a.cloud = a.model.State.Position
					a.clouded = 0
					if !i.cheat.ammunition {
						a.chaff--
					}
					i.events = append(i.events, map[string]any{"kind": "chaff", "slot": slot})
				}
			}
			// The dispense switch forward (NATOPS 2.1.1.7.3): chaff singles,
			// a bloom alone from its own magazine and no flare, an edge on
			// the bloom's own cooldown.
			if in.Chaff && !previous.Chaff && a.alive && a.clouded > 0.5 && (a.chaff > 0 || i.cheat.ammunition) {
				a.cloud = a.model.State.Position
				a.clouded = 0
				if !i.cheat.ammunition {
					a.chaff--
				}
				i.events = append(i.events, map[string]any{"kind": "chaff", "slot": slot})
			}
			if in.Missile && !previous.Missile && a.alive && i.missiles && i.free() && a.missiles > 0 && a.release > 1.0 {
				if i.launch(slot, a, in.Uncooled) {
					if !i.cheat.ammunition {
						a.missiles--
						a.model.Stores(a.attach()) // the departed round's bit clears in the SMS firing order (#17)
					}
					a.release = 0
				}
			}
			// The AIM-120 (#27 phase 2c) is its own trigger on the wire: a
			// separate magazine, a separate edge, and a shot that needs the
			// shooter's own radar rather than the 9M's rear-aspect cone.
			if in.Radar && !previous.Radar && a.alive && i.missiles && i.free() && a.amraams > 0 && a.release > 1.0 {
				visual := in.Visual || a.cooking(next(a.sequence().amraams, a.amraams)) // a burning round goes off as a visual shot, lock or none
				fired := false
				if !visual && !(a.emitter == 2 && a.lock >= 0) && in.Track > 0 {
					// A TWS shot (#270): no STT, the L&S named. The server
					// takes it only where its own physics says his search
					// paints the jet, or painted him inside radar_track, and
					// hands the round its own look, carried on.
					if look, ok := i.scanned(a, in.Track-1); ok {
						fired = i.fox3_track(slot, a, in.Track-1, look)
					} else if look, ok := i.remembered(a, in.Track-1); ok {
						fired = i.fox3_track(slot, a, in.Track-1, look)
					}
				} else {
					fired = i.fox3(slot, a, visual)
				}
				if fired {
					if !i.cheat.ammunition {
						a.amraams--
						a.model.Stores(a.attach())
					}
					a.release = 0
				}
			}
			// A bomb release (#36) names its stations on its own sample, which the
			// server takes once, by its sequence, so it needs no edge.
			if drop, ok := dropping(sample.Data); ok && a.alive && i.ground && i.free() {
				i.release(slot, a, drop)
			}
			if in.Eject && a.alive && !a.ejected {
				a.ejected = true
				i.eject(slot, a)
			}
			// The fire extinguisher (NATOPS 2.14.2): one bottle a life, into
			// the bay whose engine the pilot has secured.
			if in.Extinguish && !previous.Extinguish && a.alive && !a.discharged {
				a.discharged = true
				battle.Extinguish(&a.body, in.Secure)
			}
			previous = in
		}
		a.latest = input(list[len(list)-1].Data)
		if next, ok := reported(list[len(list)-1].Data); ok {
			a.status, a.reporting = next, true
		}
	}
	i.statuses(tick)
	if i.mode == "joust" && !i.started {
		return // waiting room: no physics until the opponent arrives (the lone jet hangs frozen at the ring; Join starts the match and merges both fresh)
	}
	i.minds(tick)
	i.radiating(tick)
	// Every flying jet lays its wake on the session's clock before any of them
	// steps, so each meets the others' as they stood at the start of the tick.
	clock := float64(tick) / 60
	i.steer(tick, clock)
	for _, slot := range i.slots() {
		if a := i.aircraft[slot]; a.alive && a.model != nil {
			a.model.State.Time = clock // one clock for the match: each jet meets the carrier where the others do
			i.wakes.Record(slot, clock, a.model)
		}
	}
	// Each live jet is stepped in a batch with the others (step), then judged
	// here in slot order, as the serial loop judged it.
	judge := func(s stepping) {
		slot, a := s.slot, s.craft
		if !intact(&a.model.State) {
			// The model has flown the jet somewhere no airframe goes. A state that
			// is not a number never meets the sea or a round, so it lived on as a
			// ghost the match could never decide; one merely past the airframe is
			// a jet that would have come apart. Either way it has broken up: back
			// to where it was whole, so the kill has a place, and dead.
			a.model.State = s.whole
			i.fell(slot, credit(a), "breakup", -1)
			return
		}
		// The damage cascade: fires feed or starve on the throttle, fuel
		// fires run their fuse, weakened wings shed under g. A break-up under
		// g (an explosion with the fuse still burning) is the pilot's own,
		// not a wreck's whose strike had not yet doomed the jet: one whose
		// pieces lit the fuel or tore a wing off keeps its claim.
		doomed := a.doomed()
		for _, event := range battle.Advance(&a.body, a.model, a.latest.Throttle, a.latest.Secure, 60, i.environment.Seed, uint64(slot), tick) {
			if event.Kind == "explode" && a.condition.Fuse > 0 && !doomed {
				a.splinter = 0
			}
			i.raise(slot, event)
		}
		if a.alive && a.condition.Killed {
			i.down(slot, a, "pilot")
			i.wrecks[len(i.wrecks)-1].flown = tick + 1
			return
		}
		if !a.alive {
			return // the cascade exploded this aircraft
		}
		// Air-start rule: any surface contact — water, a crash probe, even a
		// gentle touch — is a kill until multiplayer deck operations land.
		state := &a.model.State
		if a.model.Altitude() <= sea || state.Gear.Touch.Occurred || state.Gear.Contact >= 0 {
			i.kill(slot, credit(a)) // whoever wrecked the jet gets the splash
		}
	}
	// A tick with fewer jets than step_parallel steps and judges each as it
	// comes, one after another; a larger one batches them to step in parallel.
	live := 0
	for _, slot := range i.slots() {
		if a := i.aircraft[slot]; a.alive && a.model != nil {
			live++
		}
	}
	batched := live >= step_parallel
	batch := make([]stepping, 0, len(i.aircraft))
	flush := func() {
		step(batch)
		for _, s := range batch {
			judge(s)
		}
		batch = batch[:0]
	}
	for _, slot := range i.slots() {
		a := i.aircraft[slot]
		a.flared += dt
		a.clouded += dt
		a.release += dt
		if !a.alive {
			if i.mode == "joust" {
				continue // no respawns — the match is over
			}
			a.wait -= dt
			if a.wait <= 0 {
				// A respawn reads the other jets' positions, so every jet
				// before it has stepped and been judged first, as in slot order.
				flush()
				if a.model == nil { // the previous airframe left as a wreck
					_, respawned := aircraft.Grant(a.kind) // kind is data, so Grant: Get's nil would panic in flight.New
					a.model = flight.New(respawned, i.environment, i.chart.world)
				}
				a.model.State.Damage = flight.DamageState{} // a fresh jet
				// The stores a jettison shed come back with the new life.
				i.regrant(slot, a)
				a.arm(i.fill(a.player.Stores))
				a.rearm() // full grant again, tanks refilled — every spawn is a fresh request/clamp cycle (#17)
				// Trimmed as it flies: whole and armed first, not the last life's
				// wreck and spent rails.
				i.enter(slot, a.model, a.team, a.tank)
				if a.brain != nil {
					a.brain.reborn()
				}
				a.alive = true
				i.events = append(i.events, map[string]any{"kind": "respawn", "slot": slot, "state": state_payload(a.model)})
			}
			continue
		}
		fed := a.trigger(i.free())
		// The wake is fetched here, on the tick goroutine: Near fills a cache
		// shared by every jet's lookup.
		a.model.Meet(i.wakes.Encounter(slot, clock, a.model))
		// The tick's start, where a jet that breaks up during it is laid to rest.
		batch = append(batch, stepping{slot: slot, craft: a, fed: fed, whole: a.model.State})
		if !batched {
			flush()
		}
	}
	flush()
	i.midair(dt)
	i.merge()
	i.guns(dt, tick)
	i.fly(dt, tick)
	i.plunge(dt)
	i.spread(dt)
	i.pursue(dt, tick)
	i.scatter(dt, tick)
	i.drift(dt)
	i.collide(dt)
	i.settle(tick)
}

// stepping is one live jet's flight for a tick: its inputs, and where it was
// whole at the tick's start.
type stepping struct {
	slot  int
	craft *craft
	fed   flight.Inputs
	whole flight.State
}

// step_parallel is the fewest jets stepped in parallel: below it the handoff
// costs more than it saves. A variable so a test can fly the same match both
// ways.
var step_parallel = 8

// steppers bounds the helpers stepping jets across every session on the
// server, so a flood of large matches shares the cores rather than each
// spawning its own. The tick goroutine always steps too, so no session waits
// on another's.
var steppers = make(chan struct{}, runtime.NumCPU())

// step flies each jet in batch for one tick: four substeps of 1/240 s. A
// large batch is stepped in parallel - within a tick a jet's steps read only
// its own model, its wake (fetched before) and the shared world, airframe and
// environment, which nothing changes while it flies; every check that reads
// or changes another jet runs after, in judge. A 99-bot match stepped one jet
// after another overran the 60 Hz tick. A panic in a helper is raised again
// here, on the tick goroutine, where the session's guard meets it as it
// would a serial step's.
func step(batch []stepping) {
	fly := func(s *stepping) {
		for substep := 0; substep < 4; substep++ {
			s.craft.model.Step(s.fed)
		}
	}
	if len(batch) < step_parallel {
		for k := range batch {
			fly(&batch[k])
		}
		return
	}
	var next atomic.Int64
	work := func() {
		for {
			k := int(next.Add(1)) - 1
			if k >= len(batch) {
				return
			}
			fly(&batch[k])
		}
	}
	var group sync.WaitGroup
	var mutex sync.Mutex
	var failure any
	// A panic anywhere is kept until every jet has stopped stepping: re-raised
	// sooner, the session would tick again while helpers still fly its jets.
	guarded := func() {
		defer func() {
			if r := recover(); r != nil {
				mutex.Lock()
				if failure == nil {
					failure = r
				}
				mutex.Unlock()
			}
		}()
		work()
	}
helpers:
	for n := 1; n < len(batch); n++ {
		select {
		case steppers <- struct{}{}:
		default:
			break helpers // every helper is busy: the tick goroutine steps the rest
		}
		group.Add(1)
		go func() {
			defer group.Done()
			defer func() { <-steppers }()
			guarded()
		}()
	}
	guarded()
	group.Wait()
	if failure != nil {
		panic(failure)
	}
}

// scatter meets every kill's wreckage against the jets flying through it
// (battle/debris.go). A piece wounds as a round does but is nobody's shot: it
// leaves the credit with whoever last damaged the jet, and raises a hit for
// the struck pilot to feel. Each cloud rolls on its own seed, so two kills in
// one tick do not strike alike.
func (i *instance) scatter(dt float64, tick uint64) {
	clock := float64(tick) / 60
	live := i.debris[:0]
	for _, d := range i.debris {
		if _, _, _, alive := d.Cloud(clock); alive {
			live = append(live, d)
		}
	}
	i.debris = live
	if len(i.debris) == 0 {
		return
	}
	order := i.slots()
	for k, d := range i.debris {
		seed := i.environment.Seed + uint64(k+1)*0x9e3779b97f4a7c15
		for _, slot := range order {
			a := i.aircraft[slot]
			if a == nil || !a.alive || a.model == nil {
				continue
			}
			if i.cheat.invulnerable && !a.bot {
				continue // pieces pass through a human under the cheat, as rounds do
			}
			state := &a.model.State
			whole := !a.condition.Killed && !alight(&a.condition)
			hit, events, _ := d.Meet(clock, dt, state.Position, state.Velocity, state.Attitude, &a.body, seed, uint64(slot), tick)
			if !hit {
				continue
			}
			if d.wreck == 0 || whole {
				a.struck(d.wreck, events, false) // a fire already burning is not these pieces'
			}
			i.events = append(i.events, map[string]any{"kind": "hit", "slot": slot, "by": -1, "count": 1})
			for _, event := range events {
				i.raise(slot, event)
			}
		}
	}
}

// cloud is one airframe's wreckage (battle.Debris) and, when a ram broke up a
// wreck (collide), that wreck's number, 0 for any other: a joust's winner its
// pieces kill dies of the wreck, as in the ram (claimed).
type cloud struct {
	battle.Debris
	wreck uint8
}

// alight reports whether anything aboard burns: the fuel, an engine or a store.
func alight(c *battle.Condition) bool {
	if c.Burning || c.Fire[0] > 0 || c.Fire[1] > 0 {
		return true
	}
	for _, fuse := range c.Cook {
		if fuse > 0 {
			return true
		}
	}
	return false
}

// wounded records a player's damage to the craft: the kill's credit (credit),
// and no longer a wreck's alone.
func (a *craft) wounded(by int) {
	a.condition.Damager, a.condition.Damaged = by, 0
	a.splinter, a.shorn = 0, false
}

// blasted records a warhead's burst beside the craft. The kill's credit is
// the shooter's whatever the burst did, as a fused round's always has been,
// but only a burst that harmed the jet - an outright kill, or a fragment that
// struck - ends a wreck's claim on it (wounded): the AIM-120 fuses out to
// round.Fuse, beyond its warhead's fringe, and a burst there does nothing.
func (a *craft) blasted(by int, kill bool, events []battle.Event, hits []flight.Vec3) {
	if kill || len(events) > 0 || len(hits) > 0 {
		a.wounded(by)
		return
	}
	a.condition.Damager, a.condition.Damaged = by, 0
}

// splash is a warhead's burst reaching the jets beside the one it fused on: in
// a match open to air-to-ground (claude/plans/air-ground.md), every other
// living jet takes the same burst, read against where it is now with its own
// closing speed, its shooter and teammates included, and each one it harms is
// the shooter's to credit as any hit is (die). The fused-on jet's own reading
// stays its caller's, exactly as tuned. A jet outside the fragment envelope is
// untouched and its credit stands: the warhead reads it as a miss.
func (i *instance) splash(class float64, burst flight.Vec3, velocity flight.Vec3, shooter int, target int, tick uint64) {
	if !i.ground {
		return
	}
	for _, slot := range i.slots() {
		a := i.aircraft[slot]
		if slot == target || a == nil || !a.alive || a.model == nil {
			continue
		}
		if i.cheat.invulnerable && !a.bot {
			continue // the warhead cannot hurt a human under the cheat
		}
		state := &a.model.State
		// The rolls are keyed apart from the fused-on jet's, whose key stays the
		// shooter's alone, so two jets in one burst draw their fragments apart.
		roll := uint64(shooter)<<16 | uint64(slot+1)
		kill, events, hits := battle.Warhead(class, burst, velocity.Subtract(state.Velocity).Length(), state.Position, state.Attitude, &a.body, i.environment.Seed, roll, tick)
		if !kill && len(events) == 0 && len(hits) == 0 {
			continue
		}
		a.wounded(shooter)
		for _, event := range events {
			if event.Kind != "explode" {
				i.raise(slot, event)
			}
		}
		if kill {
			i.kill(slot, shooter)
		}
	}
}

// struck records a strike by wreck number, or with 0 by any other wreckage,
// on a craft whose pilot lived and which had nothing aboard alight, with what
// the strike did to the airframe (events) and whether it broke it up (broken,
// a ram): the wreck's claim on it (doomed), or the end of an earlier one. A
// wing torn off, or the airframe blown up, shears it; a tail tip the jet flies
// on from does not. A later strike by the same wreck - the next tick of the
// same clip, or its pieces - leaves a shearing standing.
func (a *craft) struck(number uint8, events []battle.Event, broken bool) {
	kept := number != 0 && number == a.splinter && a.shorn
	a.splinter, a.shorn = number, number != 0 && (broken || kept)
	for _, event := range events {
		if number != 0 && (event.Kind == "explode" || event.Kind == "shed" && a.winged(event.Surface)) {
			a.shorn = true
		}
	}
}

// winged reports whether surface is one of the craft's wings.
func (a *craft) winged(surface int) bool {
	if a.body.Airframe == nil {
		return false
	}
	surfaces := a.body.Airframe.Surfaces
	return surface >= 0 && surface < len(surfaces) && surfaces[surface].Kind == flight.Wing
}

// doomed reports whether a wreck has killed the craft: its pilot, the
// airframe by the fuel fire it lit, which nothing puts out, or the airframe
// it broke up or tore a wing off, after which the sea, an ejection or a
// break-up under g is its doing too.
func (a *craft) doomed() bool {
	return a.splinter != 0 && (a.condition.Killed || a.condition.Burning || a.shorn)
}

// claimed reports whether a death in a joust is a wreck's (doomed): it is
// nobody's kill, its kill event names the wreck by its number, and the winner
// keeps the win (reckon). The other modes leave it with whoever last damaged
// the jet.
func (i *instance) claimed(a *craft) bool { return i.mode == "joust" && a.doomed() }

// credit names the killer: the last player to damage this aircraft within
// the last minute, else the environment.
func credit(a *craft) int {
	if a.condition.Damager >= 0 && a.condition.Damaged < 60 {
		return a.condition.Damager
	}
	return -1
}

// raise converts a battle event into wire events and verdicts.
func (i *instance) raise(slot int, event battle.Event) {
	a := i.aircraft[slot]
	switch event.Kind {
	case "explode":
		i.events = append(i.events, map[string]any{"kind": "explode", "slot": slot})
		if a != nil {
			i.kill(slot, credit(a))
		}
	case "hit":
		// Raised with shooter context in guns(); ignored here.
	case "store":
		// A round's motor caught fire on the rail: it goes first in the
		// launch order, and every client is told which so it draws the fire
		// and moves the round up its own copy of the order.
		if a != nil {
			if name := a.ignited(event.Store); name != "" {
				i.events = append(i.events, map[string]any{"kind": "store", "slot": slot, "name": name})
			}
		}
	case "pilot":
		// Told by down at the judge, if the jet lives that long: one that
		// breaks up first was never left to fly on without him.
	default:
		i.events = append(i.events, map[string]any{"kind": event.Kind, "slot": slot, "engine": event.Engine, "surface": event.Surface})
	}
}

// down retires a flying airframe whose pilot is gone — killed or ejected.
// The jet flies on whole as a wreck, so it strews no wreckage (fell); the slot
// dies for scoring and respawn.
func (i *instance) down(slot int, a *craft, reason string) {
	by := credit(a)
	if i.claimed(a) {
		by = -1
	}
	i.events = append(i.events, map[string]any{"kind": reason, "slot": slot, "by": by})
	i.die(slot, by, "", -1) // while the model still exists: the kill event carries its position
	// The stick is spring-centred, so it returns to neutral and the FCS holds
	// attitude; the THROTTLE is friction-held and stays exactly where he left
	// it. Zeroing both spooled every wreck to idle, which is the one thing
	// that does not happen — an unattended jet flies on at cruise power.
	i.downed++
	if i.downed == 0 {
		i.downed = 1 // 0 names no wreck
	}
	i.wrecks = append(i.wrecks, &wreck{model: a.model, burn: a.condition.Fire, life: derelict,
		throttle: a.latest.Throttle, reheat: a.latest.Reheat,
		lean: 0.10 * (2*battle.Roll(i.environment.Seed, uint64(slot), 71) - 1),
		slot: slot, number: i.downed,
		body: battle.Body{Airframe: a.model.Airframe, Parts: battle.Parts(a.model.Airframe, a.model.Fitted()), Damage: &a.model.State.Damage}})
	a.model = nil
}

// eject: the pilot's out — a kill credit for whoever wrecked the jet, and
// the airframe flies on pilotless.
func (i *instance) eject(slot int, a *craft) {
	i.down(slot, a, "eject")
}

// drift flies the wrecks: stick free, the throttle as the pilot left it, and a
// small standing roll, burning until they hit the sea or burn out. One the
// model has flown past what an airframe can be in (intact) breaks up where it
// stood before the step: its debris is strewn under its number and its
// "shatter" says so, as a ram's does. A state that is not a number has no
// place to break up and meets nothing, and is dropped quietly.
func (i *instance) drift(dt float64) {
	keep := i.wrecks[:0]
	for _, w := range i.wrecks {
		if w.flown == i.stepped+1 {
			keep = append(keep, w) // lost in judge: its model has flown this tick as the jet
			continue
		}
		w.life -= dt
		whole := w.model.State
		for substep := 0; substep < 4; substep++ {
			w.model.Step(flight.Inputs{Throttle: w.throttle, Reheat: w.reheat, Lean: w.lean})
		}
		state := &w.model.State
		if !intact(state) {
			if finite(state) {
				i.shatter(&whole, w.number)
			}
			continue
		}
		if w.life <= 0 || w.model.Altitude() <= sea || state.Gear.Contact >= 0 {
			i.events = append(i.events, map[string]any{
				"kind":     "splash",
				"position": []float64{state.Position.X, state.Position.Y, state.Position.Z},
			})
			continue
		}
		keep = append(keep, w)
	}
	i.wrecks = keep
	if len(i.wrecks) > 4 { // MTU guard: oldest wrecks vanish quietly
		i.wrecks = i.wrecks[len(i.wrecks)-4:]
	}
}

// guns fires real rounds: the M61's rate accumulates fractional rounds per
// tick, each round is a dispersed ray traced against every hostile's part
// geometry, and each hit strikes a specific system.
func (i *instance) guns(dt float64, tick uint64) {
	for _, slot := range i.slots() {
		a := i.aircraft[slot]
		if !a.alive || !a.latest.Fire || a.ammunition <= 0 || !i.free() {
			a.charge = 0
			continue
		}
		a.charge += rate * dt
		burst := int(a.charge)
		if burst <= 0 {
			continue
		}
		a.charge -= float64(burst)
		if burst > a.ammunition {
			burst = a.ammunition
		}
		a.ammunition -= burst
		a.spent += burst // every life, not only cheated ones: the field's name is a claim about the whole match
		if i.cheat.ammunition {
			// Infinite AMMUNITION, not a gun that stops counting (#258). The
			// burst is deducted and the magazine topped straight back up, so
			// the limiter stays live and expenditure stays observable — the
			// recorder and the debrief now treat rounds as ground truth
			// (#238), and a frozen counter feeds them a flat line that reads
			// as "never fired" rather than "cannot say".
			a.ammunition = rounds
		}
		state := &a.model.State
		shooter := battle.Pose{
			Position: state.Position.Add(state.Attitude.Rotate(a.model.Airframe.Gun.Position)), // the M61's port, the airframe's (the points file's gun muzzle), where the client's tracers start
			Forward:  state.Attitude.Rotate(flight.Vec3{X: 1}),
			Up:       state.Attitude.Rotate(flight.Vec3{Y: 1}),
			Right:    state.Attitude.Rotate(flight.Vec3{Z: 1}),
			Velocity: state.Velocity,
		}
		shooter.Wind = flight.Wind(shooter.Position, state.Time, i.environment)
		place, level := i.environment.Theatre().Survey(shooter.Position)
		shooter.Level, shooter.Altitude = flight.Between(level, i.environment.Theatre()).Vector(flight.Vec3{Y: 1}), place.Altitude // the volley falls down the level up at the muzzle
		// Rounds fly REAL time of flight now: the volley enters the world and
		// fly() resolves each round against wherever its victims actually are
		// when it reaches them — so a break after the trigger is a defence,
		// which the instant model could never offer.
		volley := battle.Volley(shooter, burst, i.environment.Seed, uint64(slot), tick)
		if i.ground {
			for r := range volley {
				volley[r].Span = battle.Long // long enough for a jet to fly into its own rounds (battle.Long)
			}
		}
		i.rounds = append(i.rounds, volley...)
	}
	if over := len(i.rounds) - ROUNDS_MAXIMUM; over > 0 {
		i.rounds = i.rounds[over:]
	}
}

// plunge flies the bombs in the air on a tick (#36), each still falling then
// tested against the jets over its step (smash), and tells everyone of each one done, where it
// met something, whether that was in the air (a jet it struck) and whether its
// fuze functioned there. A burst leaves its cloud to spread (#33).
func (i *instance) plunge(dt float64) {
	kept := i.bombs[:0]
	for k := range i.bombs {
		b := &i.bombs[k]
		fate := battle.Fall(b, dt, i.environment, &i.chart.world)
		if fate == battle.Falling {
			i.smash(b, dt)
			kept = append(kept, *b)
			continue
		}
		event := map[string]any{"kind": "burst", "slot": b.Shooter, "number": b.Number, "store": b.Store,
			"position": []float64{b.Position.X, b.Position.Y, b.Position.Z}, "dud": fate == battle.Dud, "aloft": b.Aloft}
		if fate == battle.Burst {
			i.clouds = append(i.clouds, battle.Explode(b, i.environment))
			if crater := i.dig(b); crater != nil {
				event["crater"] = crater
			}
		}
		i.events = append(i.events, event)
	}
	i.bombs = kept
}

// dig leaves the crater a bomb's burst on the ground digs, in the
// match's world and every jet's copy of it, kept for the whole match and
// named in each joiner's welcome: its radius and depth, m, or nil where it
// left none (in the air, at sea, on the deck or a roof).
func (i *instance) dig(b *battle.Bomb) []float64 {
	radius, depth := battle.Excavated(b)
	if _, dug := i.chart.world.Dig(b.Impact, b.Released+b.Struck, i.environment.Placement(), radius, depth); !dug {
		return nil
	}
	for _, a := range i.aircraft {
		if a != nil && a.model != nil {
			a.model.World.Craters = i.chart.world.Craters
		}
	}
	i.craters = append(i.craters, [5]float64{b.Impact.X, b.Impact.Y, b.Impact.Z, radius, depth})
	return []float64{radius, depth}
}

// smash tests the step a falling bomb has just flown against every living jet
// where it now is (battle.Smash), the one that let it go only once the bomb is
// battle.Away from it: the first it strikes takes the blow, the shooter's to
// credit as any hit is (harm).
func (i *instance) smash(b *battle.Bomb, dt float64) {
	if b.Met {
		return
	}
	for _, slot := range i.slots() {
		a := i.aircraft[slot]
		if a == nil || !a.alive || a.model == nil || slot == b.Shooter && b.Age < battle.Away {
			continue
		}
		if i.cheat.invulnerable && !a.bot {
			continue // a bomb passes through a human under the cheat, as rounds do
		}
		state := &a.model.State
		a.body.Belt = float64(a.ammunition) / rounds // what is left in the drum, for the cook-off check
		hit, events, _ := battle.Smash(b, state.Position, state.Attitude, state.Velocity, &a.body, dt, i.environment.Seed, uint64(b.Shooter)<<16|uint64(slot+1))
		if hit {
			i.harm(slot, b.Shooter, false, events)
			return
		}
	}
}

// spread resolves every bomb's burst against every living jet over the tick
// (battle.Reach) - the jet that let it go and its teammates included, in the
// air, taxiing or parked - and ages it; a spent one goes. Each jet it harms is
// the shooter's to credit (harm).
func (i *instance) spread(dt float64) {
	if len(i.clouds) == 0 {
		return
	}
	order := i.slots()
	kept := i.clouds[:0]
	for k := range i.clouds {
		c := &i.clouds[k]
		for _, slot := range order {
			a := i.aircraft[slot]
			if a == nil || !a.alive || a.model == nil {
				continue
			}
			if i.cheat.invulnerable && !a.bot {
				continue // the burst cannot hurt a human under the cheat
			}
			state := &a.model.State
			a.body.Belt = float64(a.ammunition) / rounds
			kill, events, hits := battle.Reach(c, state.Position, state.Attitude, state.Velocity, &a.body, dt, i.environment.Seed, uint64(c.Shooter)<<16|uint64(slot+1))
			if kill || len(events) > 0 || len(hits) > 0 {
				i.harm(slot, c.Shooter, kill, events)
			}
		}
		if battle.Spread(c, dt) {
			kept = append(kept, *c)
		}
	}
	i.clouds = kept
}

// harm hands a bomb's blow or burst on a jet to the scoring: the shooter's
// wound, its hits told as a gun's are, the rest raised, and the blast's kill.
// A jet harmed by its own bomb dies by its own weapon, and a teammate's kill
// costs the shooter, as die scores them.
func (i *instance) harm(slot int, shooter int, kill bool, events []battle.Event) {
	i.aircraft[slot].wounded(shooter)
	for _, event := range events {
		switch event.Kind {
		case "hit":
			i.events = append(i.events, map[string]any{"kind": "hit", "slot": slot, "by": shooter, "count": event.Count})
		case "explode": // the blast's certain kill, below
		default:
			i.raise(slot, event)
		}
	}
	if kill {
		i.kill(slot, shooter)
	}
}

// fly advances every gun round one tick and resolves arrivals: each round is
// tested against each living aircraft's CURRENT pose over this tick's step,
// so the target's manoeuvring since the trigger genuinely moves it out of (or
// into) the stream. A landed round is spent; a spent round vanishes. The
// per-craft test is broad-phase gated — a round's step is ~20 m and an
// airframe ~20 m, so 80 m of slack collects every possible contact.
func (i *instance) fly(dt float64, tick uint64) {
	if len(i.rounds) == 0 {
		return
	}
	// The roster is read ONCE (#258): slots() allocates and sorts, and it sat
	// inside the loop over every round in flight — with ~40k rounds airborne
	// that is 40k allocations and sorts per tick for a list that cannot
	// change while the rounds are being flown.
	order := i.slots()
	alive := i.rounds[:0]
	for r := range i.rounds {
		round := &i.rounds[r]
		landed := false
		for _, slot := range order {
			a := i.aircraft[slot]
			if a == nil || !a.alive || a.model == nil || slot == round.Shooter && !round.Free(i.ground) {
				continue
			}
			if i.cheat.invulnerable && !a.bot {
				continue // rounds pass through a human under the cheat; bots still bleed
			}
			state := &a.model.State
			if math.Abs(round.Position.Y-state.Position.Y) > 80 ||
				math.Abs((round.Position.X-state.Position.X)) > 80 ||
				math.Abs((round.Position.Z-state.Position.Z)) > 80 {
				continue
			}
			a.body.Belt = float64(a.ammunition) / rounds // what is left in the drum, for the cook-off check
			hit, events, _ := battle.Strike(round, state.Position, state.Attitude, state.Velocity, &a.body, dt, i.environment.Seed)
			if !hit {
				continue
			}
			a.wounded(round.Shooter)
			for _, event := range events {
				if event.Kind == "hit" {
					i.events = append(i.events, map[string]any{"kind": "hit", "slot": slot, "by": round.Shooter, "count": event.Count})
					if shooter := i.aircraft[round.Shooter]; shooter != nil && shooter.brain != nil && slot != round.Shooter {
						shooter.brain.struck = tick // the wounding signal the finish posture's claim rests on
					}
					continue
				}
				i.raise(slot, event)
			}
			landed = true
			break // the round is spent in whoever it met first
		}
		if landed {
			continue
		}
		round.Feel(i.environment, float64(tick)/60)
		if !battle.Fly(round, dt) {
			alive = append(alive, *round)
		}
	}
	i.rounds = alive
}

// seduction is the chance a flare drop takes the seeker on this pass, for a
// FRESH round: aspect-graded (a flare competes with the tailpipe, so it works
// best from the front and worst from dead astern) and tempered by the 9M's
// counter-countermeasures, with a lit burner halving it because the plume
// outshines the decoy.
//
// tail is how square the line of sight is to the target's own axis, 1 dead
// astern and 0 head-on; lit is its achieved reheat.
//
// This is shared ON PURPOSE. pursue() rolls against it when a flare actually
// goes off, and the launch zone prices it into the floor (#213) — the whole
// point is that the shot the doctrine endorses and the shot the weapon flies
// are judged by ONE formula. Restating it in the caller is how the heater
// probe's envelope model drifted into measuring a rule nobody followed
// (#212); it is not a mistake worth making twice.
func seduction(tail, lit float64) float64 {
	decoy := (0.35 + 0.40*(1-clamp(tail, 0, 1))) * flare_reject
	if lit > 0.05 {
		decoy *= 0.5
	}
	return decoy
}

// bearing returns the unit minimum-image direction and distance from a to b.
func (i *instance) bearing(a flight.Vec3, b flight.Vec3) (flight.Vec3, float64) {
	dx := (b.X - a.X)
	dy := b.Y - a.Y
	dz := (b.Z - a.Z)
	distance := math.Sqrt(dx*dx + dy*dy + dz*dz)
	if distance < 1e-9 {
		return flight.Vec3{X: 1}, 0
	}
	return flight.Vec3{X: dx / distance, Y: dy / distance, Z: dz / distance}, distance
}

// plume is the heat a seeker sees from this jet's tailpipes: the ACHIEVED
// reheat, not the commanded lever. The two agree on the server, but a
// single-player bandit knows the human only through the mirrored flight
// state, whose inputs carry nothing — reading the lever there made the
// pilot's burner invisible to the seeker that hunts him.
func plume(c *craft) float64 {
	if c == nil || c.model == nil {
		return 0
	}
	lit := 0.0
	for _, engine := range c.model.State.Engine {
		lit = math.Max(lit, engine.Reheat)
	}
	return clamp(lit, 0, 1)
}

// glow is the launch doctrine's read of the target's plume (0..1): the
// brightness the seeker and the flare model both key on.
func (i *instance) glow(b *brain) float64 {
	if b.target < 0 {
		return 0
	}
	return plume(i.aircraft[b.target])
}

// zoned is the heater ladder's verdict on the shot the brain wants (#48):
// Heat() flies the round from the rail, along the nose as launch() fires it,
// against the track's present turn and burner, with the seeker's gimbal and
// track-rate ceiling, and says whether it arrives from here. The crude gate
// before it (rear aspect, inside 2,600 m, nose within 30°) passed beam shots
// at 700 m whose line-of-sight rate saturated the seeker on its first armed
// frame. The disciplined tiers fire only inside the no-escape rung; the rest
// take any shot the seeker can fly.
func (i *instance) zoned(a *craft, b *brain, distance float64, tick uint64) bool {
	if b.prey == nil || b.target < 0 || a.model == nil {
		return false
	}
	lit := i.glow(b)
	// The ZONE is cached; the RANGE test against it is not. Heat bisects the
	// envelope by flying the missile integrator forward, and once #107 moved
	// the launch gate off the skill cadence onto trigger()'s every tick, a CPU
	// profile of a 99-bot furball put 46% of ALL server samples in this one
	// call — the tick ran 21.3 ms against a 16.7 ms budget. Its AMRAAM twin
	// (hunt.go) has been refreshed at most once a second all along; this is
	// the same treatment. What must NOT come back is #107's defect, where the
	// shot DECISION sat on a slow clock: the envelope is geometry and moves
	// slowly, so caching it is honest, while the distance comparisons below
	// still run every tick.
	//
	// Two things invalidate it immediately rather than waiting out the second.
	// A new target, obviously. And ANY change in the target's burner: lit sets
	// the seeker floor (heater.go), so a stale plume holds the wrong envelope
	// across exactly the light-up the #60/#61 doctrine fires on.
	//
	// The equality is exact, and that is a measured choice rather than a
	// cautious one. A tolerance band was tried first, on the reasoning that
	// spool ripple would churn the cache for nothing: at 0.25 it moved the
	// tier probe off its baseline (expert 13->12 kills, superhuman 14->13, mean
	// fight 15->30 s), while exact equality reproduces the pre-cache numbers
	// byte for byte. The band bought 1.1 ms a tick and cost fight outcomes;
	// this is a CPU fix and has no business changing what the bots do. The
	// life below is likewise 60 rather than anything shorter because 20, 30
	// and 60 measured identical — the plume is what drives the refresh here,
	// not the clock.
	if b.heated == 0 || tick-b.heated >= 60 || b.warmed != b.target || b.glowed != lit {
		me := &a.model.State
		b.heat = Heat(launcher(me, a.model.Environment),
			round.Target{Position: b.prey.position, Velocity: b.prey.velocity},
			b.prey.swing, lit, a.model.Environment, me.Time) // the air the jet flies, which the round will
		b.heated, b.warmed, b.glowed = tick, b.target, lit
	}
	zone := b.heat
	if distance <= zone.Minimum {
		return false
	}
	if b.skill.discipline >= 0.7 {
		return distance <= zone.Escape
	}
	// Declined for the novice (2026-10-14), the zone skipped so it fires on the
	// seeker's tone alone: the same 74 and 60 launches and the same 30/2 and
	// 26/6 against unwarned slicing at 35 degrees (32 fights, still air and
	// wind). The novice's own reach, shrunk by its discipline in trigger(),
	// lies inside the zone, so the zone never held one of its shots.
	return distance <= zone.Max
}

// acquire returns the slot the seeker head would lock right now — team-blind,
// exactly like the hardware (an AIM-9 sees tailpipes, not sides), inside the
// aspect-weighted range. Its own line: the jet nearest the line the client
// reports its seeker slaved to - the radar's target, the helmet's line of sight
// or the boresight (#103, #143, NATOPS 2.21.15 and 2.21.17) - inside the
// seeker's 2.5° field and the 40° gimbal; for a craft that reports none, the
// nearest jet in the 30° cone about the nose.
func (i *instance) acquire(slot int, a *craft) int {
	forward := a.model.State.Attitude.Rotate(flight.Vec3{X: 1, Y: 0, Z: 0})
	best, nearest, closest := -1, missile_range+1, -1.0
	for _, other := range i.slots() {
		b := i.aircraft[other]
		if other == slot || !b.alive {
			continue
		}
		direction, distance := i.bearing(a.model.State.Position, b.model.State.Position)
		if distance < 1 {
			continue
		}
		tail := direction.Dot(b.model.State.Attitude.Rotate(flight.Vec3{X: 1})) // 1 = square at the tailpipe
		// The head-on floor is the PLUME's, not the airframe's (#255): a
		// burner-lit nose is lockable out to half the envelope, a cold one
		// only close aboard — the 9M-era truth that policed the all-aspect
		// merge. This is what starves the six-round volley meta at its
		// source (no lock, no launch), and it makes the afterburner a
		// beacon both sides can choose to hide: the run-in at MIL is
		// concealment, for bots and the human alike.
		floor := 0.15 + 0.35*plume(b)
		if distance > missile_range*(floor+(1-floor)*math.Max(0, tail)) {
			continue
		}
		if a.slaved {
			if along := direction.Dot(a.sight); along >= missile_field && along > closest && direction.Dot(forward) >= missile_gimbal {
				best, closest = other, along
			}
			continue
		}
		if forward.X*direction.X+forward.Y*direction.Y+forward.Z*direction.Z < missile_cone {
			continue
		}
		if distance < nearest {
			best, nearest = other, distance
		}
	}
	return best
}

// sighted reads the 9M seeker's line from a sample, which a client sends with
// the 9M selected (#103, #143): its world azimuth from +x toward +z and its
// elevation, in hundredths of a degree (the client's helmet.ts pack). Absent -
// another weapon, the landing configuration, or an older client - or not two
// whole numbers in range, there is none.
func sighted(data map[string]any) (flight.Vec3, bool) {
	list, _ := data["seeker"].([]any)
	if len(list) != 2 {
		return flight.Vec3{}, false
	}
	azimuth, one := whole(list[0])
	elevation, two := whole(list[1])
	if !one || !two || azimuth < -18000 || azimuth > 18000 || elevation < -9000 || elevation > 9000 {
		return flight.Vec3{}, false
	}
	a, e := float64(azimuth)/100*math.Pi/180, float64(elevation)/100*math.Pi/180
	return flight.Vec3{X: math.Cos(e) * math.Cos(a), Y: math.Sin(e), Z: math.Cos(e) * math.Sin(a)}, true
}

// rail is the velocity a missile leaves its rail with: the jet's speed and the
// launcher's 30 m/s, along the NOSE, as the client has always fired both the
// heater and the AMRAAM (engine.ts launch_missile, launch_amraam) and launch()
// and fox3() fire them here. The round's body leaves pointing where the jet
// points, and at any alpha that is where its seeker looks from.
func rail(nose flight.Vec3, speed float64) flight.Vec3 {
	return nose.Normalize().Scale(speed + 30)
}

// departure is the velocity the next AIM-120 leaves with, by the station it
// leaves from (stores_amraams order): off a LAU-127 rail as rail gives, off an
// ejector (the cheek LAU-116, the inboard pylon's LAU-115C) along the nose at
// the jet's speed and 15 m/s, punched 8 m/s down. The mirror of the client's
// amraam_departure.
//
// The speed is the jet's through the air and the round leaves in the same air:
// the wind carries it off the rail as it carries the jet.
func departure(a *craft) flight.Vec3 {
	s := &a.model.State
	nose := s.Attitude.Rotate(flight.Vec3{X: 1}).Normalize()
	wind := flight.Wind(s.Position, s.Time, a.model.Environment)
	speed := s.Velocity.Subtract(wind).Length()
	order := stores_amraams(a.loadout)
	if next := len(order) - a.amraams; next >= 0 && next < len(order) && stores_eject(a.loadout, order[next]) {
		return nose.Scale(speed + 15).Add(a.model.Up().Scale(-8)).Add(wind) // the rack throws it down, the level down where the jet is
	}
	return rail(nose, speed).Add(wind)
}

// fired is a shooter as round.Ladder takes him: the next round's own launch,
// from where the jet is at the velocity departure gives. The ladder flies the velocity it
// is handed, and handed the jet's own it drew the AMRAAM's zone for a round
// leaving along the flight path without the launcher's speed: at 23,000 ft and
// 486 kt against a head-on target its no-escape range read 24.9 km, where
// the round the client fires at 3 degrees of alpha reaches 39.2 km and the one
// fox3 fired along the flight path 28.1 km.
func fired(a *craft) round.Target {
	return round.Target{Position: a.model.State.Position, Velocity: departure(a)}
}

// launch fires a missile at the best target in the seeker cone. The seeker
// is aspect-aware: it sees a tailpipe from the rear hemisphere much farther
// than a cold nose head-on. A pilot's press with nothing in the seeker sends
// the round unguided, as the client's trigger does and spends it; so does one
// with the seeker uncooled, its IR COOL switch at OFF.
func (i *instance) launch(slot int, a *craft, uncooled bool) bool {
	if len(i.flying) >= 256 {
		return false // belt and braces above the per-life magazines: no session needs more missiles airborne than a full teams match volleying everything at once
	}
	forward := a.model.State.Attitude.Rotate(flight.Vec3{X: 1, Y: 0, Z: 0})
	best := i.acquire(slot, a)
	if uncooled {
		best = -1 // the IR COOL switch at OFF (#141): an uncooled seeker has nothing in it, and the round leaves unguided
	}
	if best < 0 && a.bot && !a.cooking(next(a.sequence().heaters, a.heaters())) {
		return false // nothing in a bot's seeker: no shot, unless the round is burning on the rail and is fired off unguided
	}
	i.launched++
	// Along the NOSE, at the jet's speed and the launcher's 30 m/s: the round
	// leaves the rail pointing where the jet points, and its seeker looks from
	// there, so a target in the lock cone is inside the gimbal at any alpha.
	// Single player has always launched this way (engine.ts launch_missile).
	// Here the round left along the flight path, which at 30 degrees of alpha
	// runs about 24 degrees below the nose, so a pilot pulling his nose onto a
	// target heard tone and fired a round that broke lock leaving the rail.
	wind := flight.Wind(a.model.State.Position, a.model.State.Time, i.environment)
	separation := rail(forward, a.model.State.Velocity.Subtract(wind).Length()).Add(wind) // the jet's speed through the air, and the air's own motion
	// The boresight reference is taken from where the ROUND is, not where the
	// jet is: the two are 3 m apart, and now that the track rate is judged
	// from the first frame (#207) a sight referenced 3 m astern reads as a
	// one-frame slew the seeker never made.
	place := a.model.State.Position.Add(forward.Scale(3))
	sight := forward
	if best >= 0 {
		sight, _ = i.bearing(place, i.aircraft[best].model.State.Position)
	}
	i.flying = append(i.flying, &missile{
		shooter:  slot,
		launcher: a,
		deaths:   a.deaths,
		target:   best,
		position: place,
		velocity: separation,
		life:     missile_life,
		burn:     missile_boost,
		sight:    sight,
		number:   i.launched,
	})
	i.events = append(i.events, map[string]any{"kind": "missile", "slot": slot, "target": best})
	return true
}

// fox3 launches an AIM-120 (#27 phase 2c). Unlike the heater's rear-aspect
// cone, this shot is the RADAR's: the shooter must be holding an STT lock,
// which is exactly the emitter state every client already reports and every
// RWR already hears — so employing the weapon means being seen doing it. A
// silent radar has no supported shot. The round then flies the shared round
// package, datalinked while that lock lives. A VISUAL shot (#155) needs no
// lock: the round leaves with its own seeker live and no estimate, after the
// jet nearest the nose inside the field-of-view circle (visual), or after
// nothing - team-blind like the heater, as the pilot was warned by the circle.
func (i *instance) fox3(slot int, a *craft, visual bool) bool {
	if len(i.flying) >= 256 {
		return false
	}
	var estimate *round.Target
	target := -1
	if visual {
		target = i.visual(slot, a)
	} else {
		if a.emitter != 2 || a.lock < 0 {
			return false // no lock, no supported launch
		}
		b := i.aircraft[a.lock]
		if b == nil || !b.alive || a.lock == slot {
			return false
		}
		if i.mode == "teams" && b.team != "" && b.team == a.team {
			return false // no fratricide in teams. This is the FOX-3 rule only: the
			// radar shot needs a designated lock the avionics can refuse, so it can
			// check sides. The heater does not - acquire is team-blind by design,
			// exactly like an IR seeker, so an AIM-9 can still hit a team mate.
		}
		target = a.lock
		estimate = &round.Target{Position: b.model.State.Position, Velocity: b.model.State.Velocity}
		if !a.fed() {
			// A lock on memory hands the round its last echo, carried on, not
			// where he is; one starved since it formed has no echo of him, and
			// the round leaves with its own seeker live and nothing to fly to,
			// as a maddog (#252).
			estimate = nil
			if held, ok := a.fix.recent(b, b.model.State.Time); ok {
				estimate = &held
			}
		}
	}
	return i.release3(slot, a, target, estimate)
}

// fox3_track launches an AIM-120 on a bot's search track: its answer to a
// jammer that starves its STT (#266), as a TWS shot is the pilot's. There is
// no lock, so nothing his RWR hears as one, and the round is handed the
// track's picture, which it flies on until the shooter's lock or its own
// seeker finds him, or his jamming draws it home.
func (i *instance) fox3_track(slot int, a *craft, target int, track round.Target) bool {
	if len(i.flying) >= 256 {
		return false
	}
	b := i.aircraft[target]
	if b == nil || !b.alive || target == slot || (i.mode == "teams" && b.team != "" && b.team == a.team) {
		return false
	}
	return i.release3(slot, a, target, &track)
}

// scanned reports whether a human's search radar can paint target now, the
// TWS shot's check (#270) as locks() is the STT's: his radar searching, the jet
// inside its gimbal in azimuth, inside what its scan can reach in elevation,
// inside its detection range and out of the notch. A jammer starves a lock,
// not a search. It returns the server's look at the jet, which the round is
// handed.
func (i *instance) scanned(a *craft, target int) (round.Target, bool) {
	prey := i.aircraft[target]
	if a.bot || a.emitter != 1 || prey == nil || !prey.alive || prey.model == nil || !i.gimballed(a, prey) {
		return round.Target{}, false
	}
	line, span := i.bearing(a.model.State.Position, prey.model.State.Position)
	if math.Abs(math.Asin(clamp(line.Dot(a.model.Up()), -1, 1))) > radar_reach {
		return round.Target{}, false // above or below anything the antenna's tilt and six bars reach
	}
	if span > i.detection(a, prey) || round.Notched(i.environment, a.model.State.Position, prey.model.State.Position, prey.model.State.Velocity) {
		return round.Target{}, false
	}
	return round.Target{Position: prey.model.State.Position, Velocity: prey.model.State.Velocity}, true
}

// followed reports whether a TWS trackfile on target still supports a round
// fired at it: a human's (#270), his client still reporting the track and his
// search able to paint the jet, as the single player's trackfile supports his
// round there; and a bot's of a tier that shoots from TWS (#313), its search
// track fresh and the jet out of the notch. Never a teammate's: a VISUAL
// round takes whatever jet is in its field, and a datalink would steer it
// onto him.
func (i *instance) followed(a *craft, target int, tick uint64) bool {
	b := i.aircraft[target]
	if b == nil || !hostile(a, b) {
		return false
	}
	if a.bot {
		if a.brain == nil || !pressing(a.brain.skill.library).tws || b.model == nil {
			return false
		}
		_, ok := i.searched(a, target, tick)
		return ok && !round.Notched(i.environment, a.model.State.Position, b.model.State.Position, b.model.State.Velocity)
	}
	if !slices.Contains(a.status.tracks, target) {
		return false
	}
	_, ok := i.scanned(a, target) // a bot's search is not a human's TWS: scanned refuses it
	return ok
}

// remembered is a human's search's last look at target carried on to now
// (#270): his client coasts its trackfile radar_track past the last paint,
// through a notch or beyond the detection edge, and single player and the bots
// (searched) shoot from theirs so. Of this jet in his present life, the radar
// still searching, and the jet still inside the gimbal: no round goes at a jet
// behind the wing.
func (i *instance) remembered(a *craft, target int) (round.Target, bool) {
	prey := i.aircraft[target]
	if a.bot || a.emitter != 1 || prey == nil || !prey.alive || prey.model == nil || !i.gimballed(a, prey) {
		return round.Target{}, false
	}
	now := prey.model.State.Time
	look, ok := a.looks[target].within(prey, now, radar_track)
	if held, fed := a.fix.within(prey, now, radar_track); fed && (!ok || a.fix.time > a.looks[target].time) {
		return held, true // his STT's last fed look, the newer: he stepped down from a lock on him, and his trackfile coasts on from it
	}
	return look, ok
}

// release3 puts an AIM-120 in the air from a's rail after target, handed
// estimate (nil: a VISUAL shot, its seeker live from the rail).
func (i *instance) release3(slot int, a *craft, target int, estimate *round.Target) bool {
	forward := a.model.State.Attitude.Rotate(flight.Vec3{X: 1, Y: 0, Z: 0})
	i.launched++
	m := &missile{
		shooter:  slot,
		launcher: a,
		deaths:   a.deaths,
		target:   target,
		number:   i.launched,
		life:     round.Battery,
	}
	m.radar = round.New(
		a.model.State.Position.Add(forward.Scale(3)),
		departure(a),
		estimate,
		i.environment,
		a.model.State.Time,
	)
	m.radar.Boresight = target < 0 && estimate == nil // a VISUAL shot after nothing hunts the circle about its boresight (#307)
	m.position, m.velocity = m.radar.Position, m.radar.Velocity
	i.flying = append(i.flying, m)
	i.events = append(i.events, map[string]any{"kind": "fox3", "slot": slot, "target": target, "number": m.number}) // its number names the round: a heater launched later in the same think counts on past it (Bandit.Step)
	return true
}

// visual returns the slot a VISUAL shot's seeker takes as the round leaves the
// rail: the living jet nearest the shooter's nose inside the AIM-120's
// field-of-view circle, any side, or -1 with none (#155).
func (i *instance) visual(slot int, a *craft) int {
	forward := a.model.State.Attitude.Rotate(flight.Vec3{X: 1, Y: 0, Z: 0})
	best, closest := -1, missile_visual
	for _, other := range i.slots() {
		b := i.aircraft[other]
		if other == slot || !b.alive {
			continue
		}
		direction, distance := i.bearing(a.model.State.Position, b.model.State.Position)
		if distance < 1 {
			continue
		}
		if along := direction.Dot(forward); along >= closest {
			best, closest = other, along
		}
	}
	return best
}

// sought returns the slot a VISUAL round launched after nothing takes as it
// hunts its boresight (#307): of the living jets its seeker sees, read at the
// round's epoch as fly_radar hands them, the one nearest that boresight, any
// side as at the rail, never the jet that launched it; or -1 with none.
func (i *instance) sought(m *missile, dt float64) int {
	forward := m.radar.Velocity.Subtract(m.radar.Wind()).Normalize()
	best, closest := -1, -2.0
	for _, other := range i.slots() {
		b := i.aircraft[other]
		if b == m.launcher || !b.alive {
			continue
		}
		truth := round.Target{Position: b.model.State.Position.Subtract(b.model.State.Velocity.Scale(dt)), Velocity: b.model.State.Velocity}
		if !m.radar.Sees(truth) {
			continue
		}
		direction, _ := i.bearing(m.radar.Position, truth.Position)
		if along := direction.Dot(forward); along > closest {
			best, closest = other, along
		}
	}
	return best
}

// fly_radar steps one AIM-120 through the shared core and judges its
// warhead. Datalink support is the shooter's radar: while the lock on this
// round's target lives, the round gets fresh estimates and steers a
// lead-collision midcourse; go silent, break the lock, or point away and it
// coasts on the last prediction until its own seeker wakes. That is the
// crank, and it is why the emission gameplay matters.
func (i *instance) fly_radar(m *missile, dt float64, tick uint64) bool {
	target := i.aircraft[m.target]
	if target == nil {
		if m.target >= 0 {
			return false // its target has left the session
		}
		// A VISUAL shot after nothing hunts its boresight (#307): its seeker
		// takes the jet it sees nearest that boresight, by the rule its step
		// takes him by, and the round is his from then, as one launched after
		// him is; with none in its circle it flies on, seeing nothing.
		if m.target = i.sought(m, dt); m.target < 0 {
			alive, _, _ := m.radar.Advance(dt, nil, nil)
			m.position, m.velocity = m.radar.Position, m.radar.Velocity
			m.life = m.radar.Life
			return alive && i.environment.Theatre().Altitude(m.position) > 0
		}
		target = i.aircraft[m.target]
	}
	var support, truth *round.Target
	if target.alive {
		// The target at the round's epoch: the round was fired before the
		// jets stepped and flies after they have (pursue reads the same way).
		truth = &round.Target{Position: target.model.State.Position.Subtract(target.model.State.Velocity.Scale(dt)), Velocity: target.model.State.Velocity}
	}
	if shooter := i.aircraft[m.shooter]; shooter == m.launcher && shooter.alive && shooter.deaths == m.deaths && truth != nil && hostile(shooter, target) && ((shooter.emitter == 2 && shooter.lock == m.target && shooter.fed()) || i.followed(shooter, m.target, tick)) { // a lock on memory paints nothing: the round flies on its last estimate; a TWS trackfile on him supports it as his STT would (#270, #313); and a shooter respawned supports nothing he fired before he died
		// The datalink is only as good as the shooter's radar, and that
		// radar has the same clutter notch the seeker does (#29): a beamed
		// target seen against the sea has its return in the rejection gate
		// with the sea's, so a defender squared to the SHOOTER starves the
		// round of updates too. This is what makes beam-and-chaff below the
		// shooter the complete defence rather than a two-second
		// inconvenience — and the shooter's own display catching up with
		// that truth (track memory, broken lock) is the EW task's, not this
		// line's.
		if !round.Notched(i.environment, shooter.model.State.Position, target.model.State.Position, target.model.State.Velocity) {
			support = truth
		}
	}
	// A fresh chaff bloom from the target is offered to the seeker (#29):
	// the round package's doppler gate decides — a jet beaming the cloud
	// seduces it, with the sea or the sky behind him (#258), and any other
	// the velocity gate rejects.
	if truth != nil && target.clouded < round.Window {
		bloom := target.cloud.Add(flight.Wind(target.cloud, target.model.State.Time, i.environment).Scale(math.Max(target.clouded-dt, 0))) // the cloud hangs in the air, so the wind has carried it since it bloomed, up to the round's epoch
		if m.radar.Distract(bloom, *truth) {
			i.events = append(i.events, map[string]any{"kind": "seduce", "slot": m.target}) // the seeker took the cloud (#43): the chaff programme's own measure
		}
	}
	m.radar.Beacon = target.loud && target.alive // home-on-jam (#31): the radiating defender is a beacon, and the round takes the angle it is given
	alive, fired, burst := m.radar.Advance(dt, support, truth)
	m.position, m.velocity = m.radar.Position, m.radar.Velocity
	m.life = m.radar.Life
	if fired && target.alive {
		// The burst is where the round was at its closest approach, inside the
		// frame; the warhead reads it against the jet where it is now, so it
		// keeps its place from the jet as the jet was at that instant.
		burst = burst.Subtract(m.radar.Struck).Add(target.model.State.Position)
		if !i.cheat.invulnerable || target.bot { // the fuse fires but the warhead cannot hurt a human under the cheat
			kill, events, hits := battle.Warhead(battle.Radar, burst, m.velocity.Subtract(target.model.State.Velocity).Length(), target.model.State.Position, target.model.State.Attitude,
				&target.body, i.environment.Seed, uint64(m.shooter), tick)
			target.blasted(m.shooter, kill, events, hits)
			for _, event := range events {
				if event.Kind != "explode" {
					i.raise(m.target, event)
				}
			}
			if kill {
				i.kill(m.target, m.shooter)
			}
		}
		i.splash(battle.Radar, burst, m.velocity, m.shooter, m.target, tick)
		return false
	}
	return alive && i.environment.Theatre().Altitude(m.position) > 0
}

// pursue advances every missile: pure pursuit toward the target, graded
// flare decoys judged once per flare drop, and a proximity fuse feeding the
// battle warhead — a direct hit kills outright, a fringe burst fragments.
func (i *instance) pursue(dt float64, tick uint64) {
	clock := float64(tick) / 60
	alive := i.flying[:0]
	for _, m := range i.flying {
		if m.radar != nil { // the AIM-120 flies the shared core (#27 phase 2c)
			m.flew += dt
			if i.fly_radar(m, dt, tick) {
				alive = append(alive, m)
			} else if shooter := i.aircraft[m.shooter]; shooter != nil && shooter.brain != nil {
				// The look half of shoot-look-shoot (hunt.go): a bot's round
				// that dies with its target still flying is a lesson about
				// that target's defence, not a reason to feed it another.
				if target := i.aircraft[m.target]; target != nil && target.alive && shooter.brain.futiled == m.target {
					shooter.brain.futile++
				}
			}
			continue
		}
		m.life -= dt
		m.flew += dt
		// The round flies through the air, and the air moves: its speed, the
		// axis it points along and its drag are the air's, and the wind
		// carries it as it carries the target.
		wind := flight.Wind(m.position, clock, i.environment)
		speed := m.velocity.Subtract(wind).Length()
		target := i.aircraft[m.target]
		tracking := !m.loose && m.blind <= 0 && target != nil && target.alive
		// The target where it was when the round was where it is. A round is
		// launched before the jets step and flown after they have, so the
		// world is a tick ahead of it: read against the jet's own position,
		// its first look saw the target's whole step over the ground as line
		// of sight rate, a tick of the target's motion over the ground stood in
		// its fuse geometry, and both changed with the wind.
		var seen flight.Vec3
		if target != nil && target.model != nil {
			seen = target.model.State.Position.Subtract(target.model.State.Velocity.Scale(dt))
		}
		if m.target >= 0 && target == nil {
			m.life = math.Min(m.life, 0) // its target has left the session: its guidance gives up and it coasts to its self-destruct (#302), never onto whoever takes the slot next
		}
		if m.spent() {
			// Spent (#302): the gas generator is out, so the seeker and the
			// fins are dead and the fuse safe. The round coasts on, falling,
			// until its timed fuze blows it up, as the Sidewinder's does.
			// Before, it vanished where its time ran out.
			m.loose = true // nothing reads the lure's clock once it is loose
			through := m.velocity.Subtract(wind)
			speed = through.Length()
			m.velocity = wind.Add(through.Scale(math.Max(speed-missile_dragk*speed*speed*dt, 60) / math.Max(speed, 1e-6)))
			m.velocity = m.velocity.Add(i.environment.Theatre().Up(m.position).Scale(-9.80665 * dt))
			m.position = m.position.Add(m.velocity.Scale(dt))
			if m.life <= -missile_coast {
				slot := m.shooter // its shooter's client flies its own 9Ms as local visuals, which burst on their own
				if m.launcher != nil && i.aircraft[m.shooter] != m.launcher {
					slot = -1 // a stray (#290): the slot's present pilot did not fire it and flies no visual of it, so he draws its burst with everyone else
				}
				i.events = append(i.events, map[string]any{
					"kind":     "destruct",
					"slot":     slot,
					"position": []float64{m.position.X, m.position.Y, m.position.Z},
				})
				continue
			}
			if i.environment.Theatre().Altitude(m.position) <= 0 {
				continue // splashed
			}
			alive = append(alive, m)
			continue
		}
		// Flare seduction: inside the window, an aspect-graded roll — tempered
		// by the 9M's counter-countermeasures — hands the seeker the flare.
		// The missile then chases the falling flare point until it gives up.
		if tracking && target.flared < flare_window {
			if !m.window {
				m.window = true
				direction, _ := i.bearing(m.position, seen)
				tail := direction.Dot(target.model.State.Attitude.Rotate(flight.Vec3{X: 1}))
				decoy := seduction(tail, target.latest.Reheat)
				// Diminishing returns, not independent coin flips. Every flare
				// used to get its own full roll, so a jet dispensing
				// continuously stacked ten of them in front of one round and
				// drove the chance of arriving to nothing: measured 2026-08-17,
				// twelve 9Ms fired by a pilot in two fights, seven seduced,
				// none arriving. A seeker that has already resolved this target
				// through four flares has demonstrated discrimination, which is
				// the whole point of the M's counter-countermeasures.
				decoy *= math.Pow(0.5, float64(m.rejected))
				if battle.Roll(i.environment.Seed, m.number, tick) < decoy {
					m.lure = seen.Add(i.environment.Theatre().Up(seen).Scale(-30))
					m.blind = flare_blind
					tracking = false
					m.sight, _ = i.bearing(m.position, m.lure) // the seeker is ON the flare now: re-reference the track, or the aim-point swap reads as an LOS-rate spike and breaks the lock at the seduction instant
					i.events = append(i.events, map[string]any{"kind": "decoy", "slot": m.target})
				} else {
					m.rejected++
				}
			}
		} else {
			m.window = false
		}

		// Proximity fuse (armed): independent of the seeker — a broken lock
		// leaves the warhead live, as the loose comment always promised but
		// the old tracking-gated check never delivered (the terminal LOS
		// rate breaks the lock against any evading target, which disarmed
		// every such pass). Detonates at the CLOSEST APPROACH inside this
		// step: fusing at the first per-tick range sample under the
		// envelope burst at 8-12 m — outside the 5 m lethal radius — so no
		// pass ever scored the direct kill.
		if m.flew > missile_arm && target != nil && target.alive {
			relative := flight.Vec3{
				X: (seen.X - m.position.X),
				Y: seen.Y - m.position.Y,
				Z: (seen.Z - m.position.Z),
			}
			closure := target.model.State.Velocity.Subtract(m.velocity)
			step := 0.0
			if squared := closure.Dot(closure); squared > 1e-9 {
				step = clamp(-relative.Dot(closure)/squared, 0, dt)
			}
			closest := relative.Add(closure.Scale(step))
			if closest.Length() < missile_fuse {
				burst := target.model.State.Position.Subtract(closest) // the missile at its nearest point, anchored to the target
				if !i.cheat.invulnerable || target.bot {               // the fuse fires but the warhead cannot hurt a human under the cheat
					kill, events, hits := battle.Blast(burst, closure.Length(), target.model.State.Position, target.model.State.Attitude, &target.body, i.environment.Seed, uint64(m.shooter), tick)
					target.blasted(m.shooter, kill, events, hits)
					for _, event := range events {
						if event.Kind != "explode" {
							i.raise(m.target, event)
						}
					}
					if kill {
						i.kill(m.target, m.shooter)
					}
				}
				i.splash(battle.Heater, burst, m.velocity, m.shooter, m.target, tick)
				continue
			}
		}

		// The guidance point: the target, or a swallowed flare falling away.
		var aim, lured flight.Vec3
		var mark *flight.Vec3
		if tracking {
			aim = seen
			mark = &aim
		} else if m.blind > 0 {
			m.blind -= dt
			lured = flight.Wind(m.lure, clock, i.environment)                                       // the flare hangs in the air
			m.lure = m.lure.Add(lured.Add(i.environment.Theatre().Up(m.lure).Scale(-45)).Scale(dt)) // flares fall, and drift with the wind
			aim = m.lure
			mark = &aim
			if m.blind <= 0 {
				// The flare has burnt out. A seduced seeker gets ONE chance to
				// find the aircraft again, and only if it is still inside the
				// gimbal cone: improved counter-countermeasures are the M's
				// defining feature over the L, and treating one flare as
				// permanently terminal under-modelled the weapon. Failing that,
				// ballistic from here with the fuse still live.
				m.loose = true
				if target != nil && target.alive {
					sight, _ := i.bearing(m.position, seen)
					if sight.Dot(m.velocity.Subtract(wind).Normalize()) > missile_gimbal &&
						battle.Roll(i.environment.Seed, m.number, tick, 53) < flare_reject {
						m.loose, m.blind, m.window = false, 0, false
						m.sight = sight
						m.rejected++
						// The rest of this tick looks at him, not the burnt-out
						// flare: the seeker below would read the swap from the
						// flare to him as a sight line rate far over its
						// ceiling and break the lock it has just taken.
						tracking, aim = true, seen
					}
				}
			}
		}

		// The seeker looks and the fins fly from the instant of separation,
		// NOT from missile_arm — that gate belongs to the fuse alone (#207).
		// Suppressing guidance for the first 0.6 s left the line-of-sight rate
		// un-nulled while the range closed, so it GREW (measured 1.7x-4.5x,
		// worst at the shortest ranges), and the first frame the seeker was
		// allowed to look it was judged on the amplified value and broke.
		// Every lock in a twelve-minute joust broke on the track ceiling at
		// exactly 0.6 s; the accepted envelope at 552 m was 12.5° of aspect.
		// A real 9M is locked and growling before launch: what unlocks after
		// separation is the fins, and the seeker head was never blind.
		if mark != nil {
			direction, _ := i.bearing(m.position, *mark)
			// The seeker: gimbal cone off the round's axis, which points along its
			// way through the air, and a track-rate ceiling. Beyond either the
			// lock breaks — ballistic, fuse live.
			axis := m.velocity.Subtract(wind).Normalize()
			if direction.Dot(axis) < missile_gimbal {
				m.loose = true
			}
			rate := direction.Subtract(m.sight).Scale(1 / math.Max(dt, 1e-6))
			rate = rate.Subtract(direction.Scale(rate.Dot(direction))) // the rotation component only
			if rate.Length() > missile_track {
				m.loose = true
			}
			m.sight = direction
			if !m.loose {
				// PROPORTIONAL NAVIGATION: a = N·Vc·λ̇, perpendicular to the
				// line of sight — zero LOS rate means collision course.
				closing := 0.0
				if tracking {
					closing = target.model.State.Velocity.Subtract(m.velocity).Dot(direction)
				} else {
					closing = -m.velocity.Subtract(lured).Dot(direction)
				}
				closing = math.Abs(closing)
				accel := rate.Scale(missile_n * closing)
				// The airframe: the structural limit fades as dynamic pressure
				// dies — a slow missile cannot pull.
				limit := missile_g * 9.81 * clamp(speed/600, 0.15, 1)
				if pull := accel.Length(); pull > limit {
					accel = accel.Scale(limit / pull)
				}
				m.velocity = m.velocity.Add(accel.Scale(dt))
				// Induced drag: every commanded g is paid for in airspeed.
				through := m.velocity.Subtract(wind)
				speed = through.Length()
				bleed := missile_dragk * speed * speed * (1 + 3*(accel.Length()/(missile_g*9.81))*(accel.Length()/(missile_g*9.81)))
				m.velocity = wind.Add(through.Scale(math.Max(speed-bleed*dt, 60) / math.Max(speed, 1e-6)))
				// Energy death: coasting below convergence speed, opening — done.
				// Both speeds are through the air.
				if m.burn <= 0 && tracking && speed < target.model.State.Velocity.Subtract(flight.Wind(target.model.State.Position, clock, i.environment)).Length()+60 && closing < 40 {
					m.life = 0 // its guidance gives up, and it coasts to its self-destruct as a round out of time does (#302): it vanished here before
				}
			}
		}

		// Propulsion: boost hard, then coast against the base drag.
		if m.burn > 0 {
			m.burn -= dt
			axis := m.velocity.Subtract(wind).Normalize()
			m.velocity = m.velocity.Add(axis.Scale(missile_thrust * dt))
		} else if m.loose || mark == nil {
			through := m.velocity.Subtract(wind)
			speed = through.Length()
			m.velocity = wind.Add(through.Scale(math.Max(speed-missile_dragk*speed*speed*dt, 60) / math.Max(speed, 1e-6)))
		}
		m.position = m.position.Add(m.velocity.Scale(dt))
		if i.environment.Theatre().Altitude(m.position) <= 0 {
			continue // splashed
		}
		alive = append(alive, m)
	}
	i.flying = alive
}

// mask packs per-surface damage into a bitfield: bit set when a surface's
// mean element loss exceeds 0.4 — the client's visual-damage summary.
func mask(a *flight.Airframe, element []float64) int {
	if element == nil {
		return 0
	}
	bits, base := 0, 0
	for si := range a.Surfaces {
		n := len(a.Surfaces[si].Elements)
		if n > 0 && si < 16 {
			sum := 0.0
			for ei := 0; ei < n && base+ei < len(element); ei++ {
				sum += element[base+ei]
			}
			if sum/float64(n) > 0.4 {
				bits |= 1 << si
			}
		}
		base += n
	}
	return bits
}

// kill downs a victim; by is the killer's slot or -1 for the environment.
// In joust mode the first kill decides the match (reckon).
func (i *instance) kill(victim int, by int) { i.fell(victim, by, "", -1) }

// fell is the death of an airframe that breaks up: it strews its wreckage
// where it falls (strew), then dies (die). A pilot who is lost while the
// airframe flies on whole dies without it (down).
func (i *instance) fell(victim int, by int, cause string, other int) map[string]any {
	if a := i.aircraft[victim]; a != nil && a.alive && a.model != nil {
		i.strew(&a.model.State, 0)
	}
	return i.die(victim, by, cause, other)
}

// die is the death itself: the scoring, the respawn wait, the kill event -
// carrying the cause and the other party when there is one to name, as a
// midair has - and the joust's decision. A death a wreck claims (claimed) is
// the wreck's: it is nobody's kill, and it names the wreck by its number,
// never by the slot that flew it, beside the cause that tells how he died. It
// returns the kill event, nil when the victim was already down, so a caller
// can name more of what killed him.
func (i *instance) die(victim int, by int, cause string, other int) map[string]any {
	a := i.aircraft[victim]
	if a == nil || !a.alive {
		return nil
	}
	a.alive = false
	a.wait = pause
	a.deaths++
	wreck := uint8(0)
	if i.claimed(a) {
		by, wreck = -1, a.splinter
	}
	if by >= 0 && by == victim {
		// Its own weapon (a match open to air-to-ground, claude/plans/air-ground.md):
		// the last to damage the jet was the jet itself. Nobody's kill, scored as a
		// crash is, with a cause of its own; credited as it stood, a free-for-all
		// counted it a kill and the teams mode friendly fire.
		by, cause, other = -1, "self", -1
	}
	if killer := i.aircraft[by]; by >= 0 && killer != nil {
		// Friendly fire is live in the teams mode, and it costs: a teammate
		// kill scores MINUS one for the shooter and the side.
		if killer.team != "" && killer.team == a.team {
			killer.kills--
			i.score[killer.team]--
		} else {
			killer.kills++
			if killer.team != "" {
				i.score[killer.team]++
			}
		}
	}
	event := map[string]any{
		"kind": "kill", "slot": victim, "by": by,
		"position": []float64{a.model.State.Position.X, a.model.State.Position.Y, a.model.State.Position.Z},
	}
	if cause != "" {
		event["cause"], event["other"] = cause, other
	}
	if wreck != 0 {
		event["wreck"] = int(wreck)
	}
	if i.score != nil {
		event["score"] = map[string]any{"red": i.score["red"], "blue": i.score["blue"]}
	}
	i.events = append(i.events, event)
	if i.mode == "joust" && !i.finished {
		i.reckon(victim, by, wreck != 0)
	}
	return event
}

// shatter is a wreck breaking up: its debris strewn under its number where it
// stood, and the event that says so.
func (i *instance) shatter(s *flight.State, number uint8) {
	i.strew(s, number)
	i.events = append(i.events, map[string]any{"kind": "shatter", "wreck": int(number),
		"position": []float64{s.Position.X, s.Position.Y, s.Position.Z}})
}

// strew lays the wreckage of an airframe breaking up where it stands: a jet's
// where it falls (fell), and a wreck's, under its number, when a ram breaks it
// up (collide).
func (i *instance) strew(s *flight.State, wreck uint8) {
	clock := float64(i.stepped) / 60
	i.debris = append(i.debris, cloud{Debris: battle.Debris{Origin: s.Position, Velocity: s.Velocity, Time: clock,
		Wind: flight.Wind(s.Position, clock, i.environment), Up: i.environment.Theatre().Up(s.Position)}, wreck: wreck})
}

// verdict is a joust's first kill, waiting to know whether it was a trade. tick
// and launched mark the kill: only a round fired by that tick, or a missile
// numbered by that launch, is something the fallen jet left behind.
type verdict struct {
	winner, loser int
	tick          uint64
	launched      uint64
}

// reckon is a joust's first kill and what follows it. The other jet wins it,
// unless what the fallen one left behind downs him too: its missiles and gun
// rounds in flight, its wreckage, a fire it lit. The match runs on until
// nothing of that can (settle), and the survivor dying first is the trade, a
// mutual kill: both down, nobody wins, and no loser either. Any death counts,
// a midair and the sea included: inside that window it is the fight that
// killed him. The one exception is the fallen jet's own wreck: the winner
// whole when it struck him - his pilot alive, nothing aboard alight - who dies
// ramming it, of what a clip of it tore, or of the pieces his ram broke it into
// (claimed), keeps the win.
func (i *instance) reckon(victim int, by int, claimed bool) {
	if d := i.decided; d != nil {
		if victim == d.winner && claimed {
			i.finish(d.winner, d.loser)
		} else if victim == d.winner {
			i.finish(-1, -1)
		}
		return
	}
	winner := by
	if winner < 0 { // flew into the sea, or a midair: the other player wins
		for slot := range i.aircraft {
			if slot != victim {
				winner = slot
			}
		}
	}
	i.decided = &verdict{winner: winner, loser: victim, tick: i.stepped, launched: i.launched}
}

// settle finishes a decided joust once nothing the fallen jet left behind can
// still down the winner. It runs at the end of the tick, after every death in
// it, so two jets falling in one tick - a midair, or each to the other's round
// - are a trade whichever of them fell first.
func (i *instance) settle(tick uint64) {
	if d := i.decided; d != nil && !i.finished && !i.undecided(d, tick) {
		i.finish(d.winner, d.loser)
	}
}

// undecided reports whether anything can still down the winner of a decided
// joust: the missiles and gun rounds the fallen jet fired by its kill and still
// in flight (whatever its slot fires later is not the fallen jet's), the cloud
// it strewed if it broke up (a pilot lost strews none), the winner's pilot
// killed and yet to be judged, or a fire burning in the winner. Its wreck holds
// nothing, flying on whole or broken up by a ram: a death of it keeps the win
// (reckon). A fuel fire runs to the explosion or the pilot's ejection, a
// store's to its cook-off unless the round leaves the rail, an engine's until
// it is starved out or reaches the fuel: each of them ends.
func (i *instance) undecided(d *verdict, tick uint64) bool {
	for _, m := range i.flying {
		if m.shooter == d.loser && m.number <= d.launched && !m.spent() { // a spent round can hurt no one (#302)
			return true
		}
	}
	for _, r := range i.rounds {
		if r.Shooter == d.loser && r.Born <= d.tick {
			return true
		}
	}
	clock := float64(tick) / 60
	for _, c := range i.debris {
		if _, _, _, alive := c.Cloud(clock); alive && c.wreck == 0 {
			return true
		}
	}
	a := i.aircraft[d.winner]
	if a == nil || !a.alive {
		return false
	}
	return a.condition.Killed || alight(&a.condition) // a pilot killed by the fight's last round dies at the next tick's judge
}

// finish records the joust outcome.
func (i *instance) finish(winner int, loser int) {
	i.finished = true
	name := func(slot int) string {
		if a := i.aircraft[slot]; a != nil {
			return a.player.Name
		}
		return ""
	}
	i.results = map[string]any{"winner": winner, "loser": loser, "name": name(winner)}
}

// Snapshot wire (#81, 100 players): every remote aircraft is a fixed
// pose_record-byte binary pose record — CBOR maps with string keys cost ~300 B per player and
// burst the QUIC datagram at three. Each recipient gets the NEAREST `near`
// remotes every snapshot plus `roving` of the far tail round-robin (full far
// coverage in a fraction of a second at snapshot rate); missiles are the
// recipient's nearest few. Names, aircraft types, and scores never ride the
// hot path: names arrive in the welcome and the session mirror, and clients
// count kills from the kill events.
const (
	near = 20 // rank at which a remote ENTERS the recipient's sticky near set
	// wreck_record is the packed derelict: position, attitude, velocity, burn,
	// then the slot whose pilot was lost and the wreck's number (derelicts).
	wreck_record = 36
	// dart_record is the packed missile: position from the recipient, velocity,
	// the shooter with the round's kind in its high bit, the flags (the motor's
	// burn, and a stray the slot's present jet did not fire), and the round's
	// own number (its launch count, low 16 bits), which is what
	// lets a client keep one RWR symbol per round (#253). Flag bit 5 says
	// its time has run out (#302), on every round. On the recipient's
	// own AIM-120s alone it also carries what his weapon view shows (#298):
	// the seeker's phase in flag bits 2-3, a chaff hold in bit 4, and at byte
	// 28 the slot the round goes for, 0xff for none and on every other round.
	// Once the seeker is loose it holds no cloud, and bits 6-7 with bit 4 as
	// the third say why it went loose (#345): round.Cause, 0 for none. The
	// target byte's high bit says its datalink has been lost unsupported
	// seconds (#346), the HUD's LOST.
	// The client's darts.ts DART_STRIDE must match, in the same release.
	dart_record = 29
	// unsupported is how long, s, his own AIM-120 goes without a datalink
	// update before his HUD calls it LOST (#346), as single player's does.
	unsupported = 2.0
	// pose_record is the packed aircraft. The uint16 at 35 is the gun
	// expenditure, which is what lets a recipient's recording say how much
	// anyone else shot: a client can see a neighbour's trigger flag at 20 Hz
	// but not count a 100 rounds/s belt from it (#163). Byte 30 and bytes
	// 37-38 are his sideslip, alpha and g (#164) — debrief channels that
	// CANNOT be recovered from the pose stream, since #44 measured a derived
	// nose disagreeing with recorded AOA by up to 80 degrees. Sideslip took
	// the byte the two engine fires gave up by sharing byte 29 rather than
	// widening the record: 27 poses at 39 bytes plus six missiles is ~1.2 kB,
	// and the near/roving sizes below are what pay for anything wider. Byte 39
	// is the wire his hook holds: no free bit would carry three wires, and a
	// recipient that worked it out from where the jet stopped would name the
	// wrong one for a jet the roving set sees late.
	pose_record = 40
	// slot_most is the highest slot the missile record can name: the shooter
	// occupies seven bits because the eighth carries the round's kind (#27).
	slot_most = 127

	depart = 24 // rank past which it leaves (hysteresis: weaving aircraft at the boundary flapped between full- and slow-rate updates — the jerk was visible)
	roving = 6  // far-tail remotes rotated through per snapshot, while the poses datagram has room for them (budget)

	// budget is the bytes a poses datagram is held to (#296): QUIC starts at
	// 1,280-byte packets, about 1,239 bytes of datagram before path MTU
	// discovery raises it, and a larger one is refused and goes on the control
	// stream instead (transmit), late and behind anything queued there. Self,
	// the whole sticky set, the far window and six missiles came to about
	// 1,480. The poses it carries are those that fit beside its missiles: the
	// far window narrows to what fits, and where that would visit the far
	// aircraft too slowly the sticky set's farthest members join it.
	budget = 1200
	// envelope is the poses datagram's CBOR around its two byte strings at
	// most: the map, its five keys, "poses", a tick at its widest, the byte
	// strings' heads and the origin's three float64s.
	envelope = 80
)

// datum is where an aircraft's airframe is drawn from: its state's Position is
// its centre of mass, which its fuel and stores move about the datum.
func datum(m *flight.Model) flight.Vec3 {
	return m.State.Position.Subtract(m.State.Attitude.Rotate(m.Center()))
}

// pose packs one aircraft into the pose_record-byte wire record. Its position
// is its datum (datum), from origin, the recipient's own: a 32-bit float holds
// the earth's whole size to a metre and a half, and a neighbour's offset to a
// centimetre.
func pose(slot int, a *craft, origin flight.Vec3) []byte {
	s := &a.model.State
	b := make([]byte, pose_record)
	b[0] = byte(slot)
	offset := datum(a.model).Subtract(origin)
	binary.LittleEndian.PutUint32(b[1:], math.Float32bits(float32(offset.X)))
	binary.LittleEndian.PutUint32(b[5:], math.Float32bits(float32(offset.Y)))
	binary.LittleEndian.PutUint32(b[9:], math.Float32bits(float32(offset.Z)))
	quat := func(offset int, v float64) {
		binary.LittleEndian.PutUint16(b[offset:], uint16(int16(clamp(v, -1, 1)*32767)))
	}
	quat(13, s.Attitude.W)
	quat(15, s.Attitude.X)
	quat(17, s.Attitude.Y)
	quat(19, s.Attitude.Z)
	direction := s.Velocity.Normalize()
	if s.Velocity.Length() < 1 {
		direction = s.Attitude.Rotate(flight.Vec3{X: 1})
	}
	b[21] = byte(int8(clamp(direction.X, -1, 1) * 127))
	b[22] = byte(int8(clamp(direction.Y, -1, 1) * 127))
	b[23] = byte(int8(clamp(direction.Z, -1, 1) * 127))
	binary.LittleEndian.PutUint16(b[24:], uint16(clamp(s.Velocity.Length(), 0, 6553)*10))
	flags := byte(0)
	if a.alive {
		flags |= 1
	}
	if s.Gear.Extension > 0.5 {
		flags |= 2
	}
	if a.latest.Hook {
		flags |= 4
	}
	if a.latest.Fire {
		flags |= 8
	}
	if !a.condition.Killed {
		flags |= 16
	}
	if a.condition.Burning {
		flags |= 32 // fuel fire: the one damage state with no continuous byte of its own, and the pilot's own cockpit needs it (#40)
	}
	if a.loud {
		flags |= 64 // the jammer is radiating (#31): victims draw the strobe and break their locks from this bit — additive, old clients ignore it
	}
	if a.guiding {
		flags |= 128 // its STT is guiding a round at the slot byte 34 names (#241): that jet's RWR flashes the threat and sounds the fast warble
	}
	b[26] = flags
	b[27] = byte(clamp(a.latest.Reheat, 0, 1) * 255)
	b[28] = byte(clamp(a.model.State.Fcs.Speedbrake, 0, 1) * 255)
	// The two engine fires share byte 29, the left in the high four bits and
	// the right in the low, each in fifteenths ROUNDED UP: the recipient draws
	// the smoke from it and the pilot's own cockpit lights FIRE on anything
	// above zero, so a small fire must never read as none.
	fire := func(v float64) byte { return byte(math.Ceil(clamp(v, 0, 1) * 15)) }
	b[29] = fire(a.condition.Fire[0])<<4 | fire(a.condition.Fire[1])
	// Byte 30 is his sideslip in whole degrees, positive with the flow from
	// the right; it never passes 90, so the byte holds all of it. It is the
	// air's angle, wind, shear and gusts removed, which a recipient cannot recover
	// from the ground track the direction bytes carry: a crab into a crosswind
	// would read as a slip.
	b[30] = byte(int8(math.Round(clamp(a.model.Beta()*180/math.Pi, -127, 127))))
	b[31] = byte(clamp(a.model.State.Damage.Leak*10, 0, 255))
	binary.LittleEndian.PutUint16(b[32:], uint16(mask(a.model.Airframe, a.model.State.Damage.Element)))
	// Byte 34 is the radar. With the high bit set it is STT locked on the
	// slot in the low seven, which slot_most keeps every slot inside; clear, it
	// is the mode alone: 0 silent, 1 search, 2 STT holding nothing. Two bits
	// of mode and six of slot capped the lock at 62, below every server bot.
	b[34] = byte(a.emitter)
	if a.emitter == 2 && a.lock >= 0 && a.lock <= slot_most {
		b[34] = 0x80 | byte(a.lock)
	}
	// Cumulative rounds fired this life (#163). Cumulative rather than the
	// belt remaining because the steps ARE the bursts and they survive
	// sampling losslessly, and because the ammunition cheat refills the
	// magazine — a belt reading would then run backwards. Saturates rather
	// than wrapping: a wrapped counter reads as a burst that never happened.
	binary.LittleEndian.PutUint16(b[35:], uint16(min(a.spent, 65535)))
	// Alpha in whole degrees and the g meter at a tenth (#164). int8 each, and
	// both SATURATE rather than wrap: a wrapped departure would read as a
	// gentle pull that never happened, which is the failure the gun counter
	// above is also written to avoid. The 7.5 g limiter and the paddle
	// override both sit well inside 12.7, and 1 degree of alpha is the
	// resolution a debrief reads a turn at. Both are rounded to the nearest
	// step: a bare conversion truncates toward zero, and read 7.99 as 7.
	b[37] = byte(int8(math.Round(clamp(a.model.Alpha()*180/math.Pi, -127, 127))))
	b[38] = byte(int8(math.Round(clamp(a.model.Nz()*10, -127, 127))))
	// Byte 39 is the arresting wire his hook holds, counted from 1, or 0 off
	// every wire: the recipient drags that wire into a V under his hook and
	// swings the hook to its pull, as the pilot's own client does from the
	// core it flies.
	if w := s.Gear.Wire; w >= 0 && w < 255 {
		b[39] = byte(w + 1)
	}
	return b
}

// Radar records a client's emitter report (#30): 0 silent, 1 search, 2 STT
// with the locked slot, and the report's sequence, which an "unlock" names so
// the client can tell one that answers its latest report from one its newer
// report has already overtaken. The wire promises nothing — the mode is gated
// at the door, the target must name a present aircraft, and only STT carries
// one.
func (i *instance) Radar(slot int, mode int, target int, sequence uint64) {
	a := i.aircraft[slot]
	if a == nil || a.bot || mode < 0 || mode > 2 {
		return
	}
	a.reported = sequence
	if mode != 2 {
		target = -1
	}
	if target >= 0 && i.aircraft[target] == nil {
		target = -1 // an absent aircraft is no lock; every present one sits inside the pose record's seven bits
	}
	if target != a.lock {
		a.starved, a.confirmed = 0, 0 // a lock reported anew is a fresh one, whatever it held before
	}
	a.emitter = mode
	a.lock = target
}

// status is what a craft's own side needs of its avionics: whether its
// transponder answers a mode 4 challenge, whether its interrogator is making
// them, which antenna the transponder answers on, whether its MIDS terminal is
// sending on Link 16, and the slots its radar holds as tracks, which the
// terminal gives to the net. Client-reported, as the emitter is, and relayed
// for the clients to judge: the server decides nothing by it. deaf rides the
// same flags, but is the server's alone (radiating) and never relayed: the
// jammer set is not listening, at OFF, STBY or BIT or without ac power.
type status struct {
	reply     bool
	challenge bool
	link      bool
	antenna   string // "upper", "both" or "lower" (NATOPS 23.6.2.8)
	tracks    []int
	deaf      bool
}

// standing is the status of a craft that has reported none: everything on, as
// the pre-flight leaves it, and no tracks. An older client never reports and
// keeps it.
func standing() status {
	return status{reply: true, challenge: true, link: true, antenna: "both"}
}

func (s status) same(o status) bool {
	if s.reply != o.reply || s.challenge != o.challenge || s.link != o.link || s.antenna != o.antenna || len(s.tracks) != len(o.tracks) {
		return false
	}
	for k := range s.tracks {
		if s.tracks[k] != o.tracks[k] {
			return false
		}
	}
	return true
}

// tracked is the most slots one radar's report may name.
const tracked = 16

// whole reads a wire value as a whole number, which the wire may carry as any
// of three types.
func whole(entry any) (int, bool) {
	var v float64
	switch n := entry.(type) {
	case float64:
		v = n
	case int64:
		v = float64(n)
	case uint64:
		v = float64(n)
	default:
		return 0, false
	}
	return int(v), float64(int(v)) == v
}

// reported reads the status an input sample carries, if it carries one: an
// array, packed small because the datagram has no room for named fields - its
// first number the flags (reply 1, challenge 2, link 4, the upper antenna 8,
// the lower 16, the jammer set deaf 32, which an older client never sets and so
// hears every paint) and the rest the tracks. The wire promises nothing: the tracks
// are whole slot numbers no higher than slot_most, each once, and no more of
// them than tracked.
func reported(data map[string]any) (status, bool) {
	list, _ := data["status"].([]any)
	if len(list) == 0 {
		return status{}, false
	}
	flags, ok := whole(list[0])
	if !ok || flags < 0 {
		return status{}, false
	}
	next := status{reply: flags&1 != 0, challenge: flags&2 != 0, link: flags&4 != 0, antenna: "both", deaf: flags&32 != 0}
	if flags&8 != 0 {
		next.antenna = "upper"
	} else if flags&16 != 0 {
		next.antenna = "lower"
	}
	seen := map[int]bool{}
	for _, entry := range list[1:] {
		slot, ok := whole(entry)
		if !ok || slot < 0 || slot > slot_most || seen[slot] {
			continue
		}
		if len(next.tracks) == tracked {
			break
		}
		seen[slot] = true
		next.tracks = append(next.tracks, slot)
	}
	return next, true
}

// jam_hold is how long a jammer at XMIT keeps radiating after the last threat
// painted its jet, ticks: as long as the RWR keeps a contact it has stopped
// hearing (rwr.ts AGE), and the browser's countermeasures.ts HOLD. Without it
// the jammer fell quiet the tick the lock it starved dropped, and the radar
// that had held it locked again on the next.
const jam_hold = 8 * 60

// radiating settles each jet's jammer for this tick (#31): armed, and painted
// by a threat within jam_hold - a hostile STT holding it, or an active radar
// round hunting it - that the set heard. A set at OFF or STBY is not listening
// (deaf) and remembers no paint, so switching it to XMIT radiates only on the
// next; at REC or XMIT it remembers, as the client's countermeasures.ts
// radiating() does. The armed state is the pilot's standing decision; whether
// it radiates right now follows the threat picture, so forgetting it armed is
// a carried risk rather than a constant beacon. Bots pass through the same
// truth (settled 2026-08-13: same equipment, same trade-offs): their brains
// set latest.Jammer (hunt.go jam), and their radiation costs them exactly what
// a human's costs.
func (i *instance) radiating(tick uint64) {
	for slot, a := range i.aircraft {
		i.radiate(slot, a, tick)
	}
}

// radiate settles one jet's jammer, as radiating does each one's: the
// single-player bandit settles its own, beside a mirrored pilot whose jammer
// the client judges.
func (i *instance) radiate(slot int, a *craft, tick uint64) {
	if !a.alive {
		a.loud = false
		return
	}
	painted := false
	for other, b := range i.aircraft {
		if other != slot && b.alive && b.emitter == 2 && b.lock == slot && hostile(a, b) { // a teammate's radar is no threat the set answers (#221)
			painted = true
			break
		}
	}
	for _, m := range i.flying {
		// A seeker looking for him or holding him paints him; a Loose round's
		// has nothing and paints nothing. Counted, a round that had missed kept
		// a jammer at XMIT radiating, and the beacon turned the round back onto
		// it (#221).
		if !painted && m.radar != nil && m.target == slot && (m.radar.Phase == round.Active || m.radar.Phase == round.Pitbull) {
			painted = true
		}
	}
	if painted && !a.status.deaf {
		a.painted = tick + 1 // the tick after, so zero stays "never"
	}
	a.loud = a.latest.Jammer && a.painted > 0 && tick+1-a.painted <= jam_hold
}

// relay_cooldown is the fewest ticks between one slot's changes of status, and
// between its "unlock" events: each goes to everyone's reliable queue, and a
// client that flips its radar or its avionics every tick would fill them. A
// change inside it is held and goes as soon as it may, so nothing is lost.
const relay_cooldown = 60

// cooling reports whether a slot's last relay - the tick after it went out, 0
// for none - is still inside the cooldown.
func cooling(last uint64, tick uint64) bool { return last != 0 && tick+1-last < relay_cooldown }

// statuses sends each craft's status to the session when it changes, and all
// of them every two seconds for a client that joined since. A bot's is its own
// radar's: everything on, and the aircraft it has locked.
func (i *instance) statuses(tick uint64) {
	for _, slot := range i.slots() {
		a := i.aircraft[slot]
		now := standing()
		if a.bot {
			if a.emitter == 2 && a.lock >= 0 {
				now.tracks = []int{a.lock}
			}
		} else if a.reporting {
			now = a.status
		}
		if tick%120 != 0 {
			if now.same(a.told) || (!a.bot && cooling(a.relayed, tick)) {
				continue // a change held is due again next tick
			}
			if a.told.antenna != "" { // the first is the session's own, and starts no cooldown for what he reports
				a.relayed = tick + 1
			}
		}
		a.told = now
		tracks := append([]int{}, now.tracks...)
		i.events = append(i.events, map[string]any{"kind": "status", "slot": slot, "reply": now.reply, "challenge": now.challenge, "link": now.link, "antenna": now.antenna, "tracks": tracks})
	}
}

// span is the wrap-aware distance between two aircraft.
func (i *instance) span(a, b *flight.Model) float64 {
	return flight.Vec3{
		X: (b.State.Position.X - a.State.Position.X),
		Y: b.State.Position.Y - a.State.Position.Y,
		Z: (b.State.Position.Z - a.State.Position.Z),
	}.Length()
}

// guidance marks each craft whose STT is guiding a radar round of its own in
// flight at the jet it holds (#241), for the pose flags' high bit. A round is
// guided while the datalink can still correct it, in midcourse and while its
// seeker hunts (round.Active); once the seeker holds the target (Pitbull) the
// shooter is free, and a Loose round flies on with no one guiding it.
func (i *instance) guidance() {
	for _, a := range i.aircraft {
		a.guiding = false
	}
	for _, m := range i.flying {
		if m.radar == nil || m.radar.Phase > round.Active {
			continue
		}
		if a := i.aircraft[m.shooter]; a != nil && a == m.launcher && a.alive && a.deaths == m.deaths && a.emitter == 2 && a.lock >= 0 && a.lock == m.target && i.aircraft[m.target] != nil && hostile(a, i.aircraft[m.target]) { // a round of his previous life is none of this one's to guide, nor one a teammate's VISUAL seeker took (fly_radar)
			a.guiding = true
		}
	}
}

func (i *instance) Snapshot(tick uint64) map[string]any {
	i.guidance()
	cores := map[int]any{}
	poses := map[int]any{}
	order := i.slots()
	for _, self := range order {
		me := i.aircraft[self]
		if me.model == nil {
			continue
		}
		if me.bot {
			// A bot has no link, so everything below — its interest set, its
			// sorted neighbours, its missile list, its whole per-recipient
			// blob — is built and then discarded (#258). With ninety-nine of
			// them that is about ninety-nine percent of the snapshot's work
			// thrown away. Its core is not built at all: tick.go sends each
			// player only cores[their own slot], and a bot has no link and no
			// players entry, so nothing ever looked its up. Humans see bots
			// through the pose blob below, not through a core.
			continue
		}
		entry := state_payload(me.model)
		cores[self] = entry["core"]
		// Interest management: everyone else sorted by wrap distance; the
		// nearest `near` every snapshot, the far tail rotated `roving` at a
		// time so distant contacts still refresh several times a second.
		// Distance is measured ONCE per candidate, not once per comparison
		// (#258): span() is wrap-aware, and a comparator that recomputes it
		// pays for it O(n log n) times instead of n.
		type neighbour struct {
			slot int
			away float64
		}
		near_by := make([]neighbour, 0, len(order)-1)
		for _, slot := range order {
			if slot != self && i.aircraft[slot].model != nil {
				near_by = append(near_by, neighbour{slot, i.span(me.model, i.aircraft[slot].model)})
			}
		}
		sort.Slice(near_by, func(x, y int) bool { return near_by[x].away < near_by[y].away })
		others := make([]int, len(near_by))
		for n, entry := range near_by {
			others[n] = entry.slot
		}
		origin := me.model.State.Position // every position below is sent from here, which goes in full
		// The recipient's missiles, dart_record bytes each, capped at 6 as the
		// client's darts.ts DART_MOST is: the AIM-120 of his own his weapon
		// view rides (#285), then the rounds after him, then his other
		// AIM-120s, which his client draws, then the rest, each nearest first.
		// By range alone his own round in flight dropped out mid-flight once
		// six others were nearer, and with seven of his own aloft the oldest,
		// the farthest, went first. The datagram has no room for more.
		type shot struct {
			m    *missile
			d    float64
			rank int
			mine bool
		}
		shots := make([]shot, 0, len(i.flying))
		for _, m := range i.flying {
			d := flight.Vec3{
				X: (m.position.X - me.model.State.Position.X),
				Y: m.position.Y - me.model.State.Position.Y,
				Z: (m.position.Z - me.model.State.Position.Z),
			}.Length()
			rank := 2
			mine := m.radar != nil && m.shooter == self && (m.launcher == nil || m.launcher == me) // his own: fired from his slot by his jet, not by a pilot who held the slot before him
			if mine && me.watched > 0 && int(uint16(m.number)) == me.watched-1 {
				rank = -1 // his own round only: a number naming another's would hand a modified client a far round's track
			} else if m.spent() {
				rank = 3 // falling, guiding at no one (#302): every live round goes before it, those at him above all
			} else if m.target == self {
				rank = 0
			} else if mine {
				rank = 1
			}
			shots = append(shots, shot{m, d, rank, mine})
		}
		sort.Slice(shots, func(x, y int) bool {
			if shots[x].rank != shots[y].rank {
				return shots[x].rank < shots[y].rank
			}
			return shots[x].d < shots[y].d
		})
		if len(shots) > 6 {
			shots = shots[:6]
		}
		darts := make([]byte, 0, len(shots)*dart_record)
		for _, sh := range shots {
			var d [dart_record]byte
			offset := sh.m.position.Subtract(origin)
			binary.LittleEndian.PutUint32(d[0:], math.Float32bits(float32(offset.X)))
			binary.LittleEndian.PutUint32(d[4:], math.Float32bits(float32(offset.Y)))
			binary.LittleEndian.PutUint32(d[8:], math.Float32bits(float32(offset.Z)))
			binary.LittleEndian.PutUint32(d[12:], math.Float32bits(float32(sh.m.velocity.X)))
			binary.LittleEndian.PutUint32(d[16:], math.Float32bits(float32(sh.m.velocity.Y)))
			binary.LittleEndian.PutUint32(d[20:], math.Float32bits(float32(sh.m.velocity.Z)))
			d[24] = byte(max(sh.m.shooter, 0)) // the client hides its own heaters' darts (it flies a launch visual for those) and draws its own AIM-120s and everyone else's; a retired round (-1) is a stray, whose flag below the client reads first, and must not spill into the kind bit
			if sh.m.radar != nil {
				d[24] |= 0x80 // the round's KIND rides the shooter byte's high bit (#27): slot_most keeps every slot inside seven bits, so the bit is free
			}
			if sh.m.burning() {
				d[25] |= 1 // the motor still burns: the flame a client draws at its nozzle
			}
			if sh.m.launcher != nil && i.aircraft[sh.m.shooter] != sh.m.launcher {
				d[25] |= 2 // a stray: the slot's jet did not fire it (its pilot left, and the slot is empty or another's), so no client takes it for his own
			}
			if sh.m.spent() {
				d[25] |= 32 // its time has run out (#302): it falls guiding at no one, and no warning receiver answers it
			}
			binary.LittleEndian.PutUint16(d[26:], uint16(sh.m.number)) // the round's own name, so a symbol follows it rather than its range (#253)
			d[28] = 0xff
			if sh.mine {
				d[25] |= byte(sh.m.radar.Phase&3) << 2 // midcourse, active, pitbull or loose: the state his weapon view names
				if sh.m.radar.Phase == round.Loose {
					cause := sh.m.radar.Cause()
					d[25] |= byte(cause&3)<<6 | byte(cause>>2&1)<<4 // why it went loose (#345), which his recording names
				} else if sh.m.radar.Held() {
					d[25] |= 16 // on a chaff cloud
				}
				if sh.m.target >= 0 && sh.m.target <= slot_most {
					d[28] = byte(sh.m.target) // the jet it goes for, which his weapon view marks and looks at
					if sh.m.radar.Stale > unsupported {
						d[28] |= 0x80 // its datalink lost (#346): the HUD's LOST, as single player's core says it; slot_most keeps the bit free
					}
				}
			}
			darts = append(darts, d[:]...)
		}
		picked := others
		if len(others) > near {
			// Sticky near set with hysteresis: enter at rank <= near, leave past
			// rank depart — a jet weaving across the plain rank-20 boundary used
			// to flap between full-rate and round-robin updates.
			if me.close == nil {
				me.close = map[int]bool{}
			}
			rank := map[int]int{}
			for r, slot := range others {
				rank[slot] = r
			}
			for slot := range me.close {
				if r, ok := rank[slot]; !ok || r >= depart {
					delete(me.close, slot)
				}
			}
			for _, slot := range others[:near] {
				me.close[slot] = true
			}
			for len(me.close) > depart { // bound the set: evict the worst-ranked
				worst, at := -1, -1
				for slot := range me.close {
					if rank[slot] > at {
						worst, at = slot, rank[slot]
					}
				}
				delete(me.close, worst)
			}
			set := make([]int, 0, len(me.close))
			far := make([]int, 0, len(others)-len(me.close))
			for _, slot := range others { // keep distance order within each group
				if me.close[slot] {
					set = append(set, slot)
				} else {
					far = append(far, slot)
				}
			}
			// What fits beside the missiles (budget): the sticky set at the full
			// rate and a window of the rest rotated through it. A window too
			// narrow to visit every other aircraft inside a second takes its
			// room from the sticky set's farthest members, which join the
			// rotation: slower updates, never none. A client drops a jet it has
			// not heard of for two seconds, and a cut that fell on the window's
			// tail left the same far aircraft, and a full set's farthest members,
			// unsent for as long as missiles flew.
			room := (budget-envelope-len(darts))/pose_record - 1
			floor := min(roving, (len(others)+19)/20) // snapshots run at 20 Hz
			window := min(roving, room-len(set))
			if window < floor {
				keep := max(room-floor, 0)
				if keep < len(set) {
					far = append(append(make([]int, 0, len(set)-keep+len(far)), set[keep:]...), far...)
					set = set[:keep]
				}
				window = min(floor, room-len(set))
			}
			picked = set
			if window > 0 && len(far) > 0 { // the sticky set can hold every other aircraft, leaving nothing to rotate
				cycle := (len(far) + window - 1) / window
				at := int(tick/3%uint64(cycle)) * window // snapshots fire every 3 ticks (60/20): advance one window per snapshot, no skipped stretches
				picked = append(set, far[at:min(at+window, len(far))]...)
			}
		}
		// The poses that fit beside the missiles (budget), self among them: the
		// window above is sized to fit, so this guards a sky of no more than
		// near others, sent whole.
		if room := (budget-envelope-len(darts))/pose_record - 1; len(picked) > room {
			picked = picked[:max(room, 0)]
		}
		blob := make([]byte, 0, (len(picked)+1)*pose_record)
		blob = append(blob, pose(self, me, origin)...) // self first: the client's no-prediction fallback reads its own pose from the wire
		for _, slot := range picked {
			blob = append(blob, pose(slot, i.aircraft[slot], origin)...)
		}
		poses[self] = map[string]any{"blob": blob, "missiles": darts, "origin": []float64{origin.X, origin.Y, origin.Z}}
	}
	// Wrecks: global, capped, wreck_record-byte records (position from the
	// anchor, attitude, velocity, burn, slot, number). The anchor is the first
	// wreck's position, sent in full; the others lie within a fight's reach of it.
	limit := len(i.wrecks)
	if limit > 4 {
		limit = 4
	}
	var anchor flight.Vec3
	if limit > 0 {
		anchor = datum(i.wrecks[0].model)
	}
	return map[string]any{"wrecks": i.derelicts(limit, anchor), "anchor": []float64{anchor.X, anchor.Y, anchor.Z}, "cores": cores, "poses": poses}
}

// derelicts packs the first limit wrecks into wreck_record-byte records, each
// at its datum (datum). Byte 34 is the slot whose pilot was lost, byte 35 the
// wreck's number: a client keeps one mesh per number, and reads the slot only
// when a number first appears, on the tick of the kill, since the slot flies
// again.
func (i *instance) derelicts(limit int, origin flight.Vec3) []byte {
	derelicts := make([]byte, 0, limit*wreck_record)
	for _, w := range i.wrecks[:limit] {
		s := &w.model.State
		var d [wreck_record]byte
		offset := datum(w.model).Subtract(origin)
		binary.LittleEndian.PutUint32(d[0:], math.Float32bits(float32(offset.X)))
		binary.LittleEndian.PutUint32(d[4:], math.Float32bits(float32(offset.Y)))
		binary.LittleEndian.PutUint32(d[8:], math.Float32bits(float32(offset.Z)))
		quat := func(offset int, v float64) {
			binary.LittleEndian.PutUint16(d[offset:], uint16(int16(clamp(v, -1, 1)*32767)))
		}
		quat(12, s.Attitude.W)
		quat(14, s.Attitude.X)
		quat(16, s.Attitude.Y)
		quat(18, s.Attitude.Z)
		binary.LittleEndian.PutUint32(d[20:], math.Float32bits(float32(s.Velocity.X)))
		binary.LittleEndian.PutUint32(d[24:], math.Float32bits(float32(s.Velocity.Y)))
		binary.LittleEndian.PutUint32(d[28:], math.Float32bits(float32(s.Velocity.Z)))
		d[32] = byte(clamp(w.burn[0], 0, 1) * 255)
		d[33] = byte(clamp(w.burn[1], 0, 1) * 255)
		d[34] = byte(w.slot)
		d[35] = w.number
		derelicts = append(derelicts, d[:]...)
	}
	return derelicts
}

func (i *instance) Events() []map[string]any {
	events := i.events
	i.events = nil
	return events
}

func (i *instance) Finished() (bool, map[string]any) { return i.finished, i.results }
