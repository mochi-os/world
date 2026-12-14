// Mochi world: Session registry and lifecycle
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package main

import (
	"encoding/hex"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"world/game"
)

// games holds the registered game modules by name.
var games = map[string]game.Game{}

func games_register(g game.Game) { games[g.Name()] = g }

// player is one participant in a session. All fields after link are owned by
// the session's tick goroutine.
type player struct {
	game.Player
	link     link         // nil once disconnected
	sequence uint32       // highest input sequence APPLIED (acknowledged in snapshots)
	received uint32       // highest input sequence RECEIVED, for the duplicate test (#176): the two used to be one field, so a sample was acknowledged the instant it arrived and the client reconciled against a state the server had not yet stepped it into
	began    bool         // a sample has been received, so received is a mark to judge resends against
	queue    []game.Input // inputs since the last step
	credit   int          // fixed sub-steps already bought by samples applied (#176), carried between ticks: a sample worth two of the four in a tick cannot be rounded away
	seen     time.Time    // last input received — the application-level liveness signal
	talked   []time.Time  // recent chat sends (#84): the flood limiter's window
}

// order is a control message from a connection to a session's tick goroutine.
type order struct {
	kind       string // join, leave, input, chat
	player     game.Player
	link       link
	inputs     []game.Input
	slot       int
	text       string           // chat only
	scope      string           // chat only: "team" or "all"
	departures []game.Departure // jettison only (#18)
	mode       int              // radar only (#30): 0 silent, 1 search, 2 STT
	target     int              // radar only (#30): the locked slot, -1 none
	sequence   uint64           // radar only: the report's sequence, which an unlock names
	reply      chan answer      // join only
	cancel     chan struct{}    // join only: closed when the caller stops waiting, so a stalled tick's late join rolls back instead of committing a ghost
}

// answer is the tick goroutine's response to a join order (the welcome
// itself is sent by the tick goroutine, keeping per-link message order).
type answer struct {
	slot int
	err  error
}

// spoken is one delivered chat line: the event as sent, plus the team it was
// scoped to ("" = everyone) so the replay-on-join respects the same audience.
type spoken struct {
	event map[string]any
	team  string
}

// sided is the optional game-instance interface the chat scoping asks: which
// side a slot flies for ("" outside team modes). Called only from the
// session's tick goroutine, which owns the instance.
type sided interface {
	Team(slot int) string
}

// jettisoner is the optional game-instance interface for stores departures
// (#18). Called only from the session's tick goroutine, which owns the
// instance; the instance validates and re-publishes the granted loadout.
type jettisoner interface {
	Jettison(slot int, departures []game.Departure)
}

// radiator is the optional game-instance interface for radar emitter reports
// (#30). Called only from the session's tick goroutine; the instance validates
// and stamps the state into everyone's pose records.
type radiator interface {
	Radar(slot int, mode int, target int, sequence uint64)
}

type session struct {
	identifier string
	spec       game.Session
	rules      map[string]any // the curated Parameters subset the lobby lists — copied ONCE at creation, because spec.Parameters is the same map object the game instance holds (see sessions_rules)
	instance   game.Instance
	created    time.Time
	inbox      chan order
	done       chan struct{} // closed when the session ends

	// tick-goroutine-owned after start:
	tick    uint64
	players map[int]*player
	empty   time.Time // since when no player has been connected
	chats   []spoken  // the recent-chat ring (#84): replayed to joiners so a late arrival sees the conversation

	permanent bool // a standing match: exempt from the idle sweep, and made again by sessions_standing_manager whenever it ends

	// Offer ownership (#77): a player holds ONE live offer, kept alive by its
	// owner's match-list poll. owner is the pilot token (stable across
	// reconnects); offered is its last heartbeat; withdrawn is set by the lobby
	// goroutine for the tick loop to act on, since only the tick goroutine may
	// close a session; joined latches once anyone connects and the heartbeat
	// stops applying. The per-address cap (sessions_offered) counts on whether
	// anyone is connected now, not on whether anyone ever was.
	owner     string
	offered   time.Time
	joined    bool
	withdrawn bool
	creator   string // the creating address's origin(): the per-address offer cap counts these
	site      string // the creating address's site(), "" for IPv4: the offer cap counts these too, SITE_HOUSEHOLDS times over

	// registry-owned counters mirrored for the lobby (updated under sessions_lock):
	connected int
	names     []map[string]any
	state     string // open, playing, finished
}

var (
	sessions      = map[string]*session{}
	sessions_lock sync.RWMutex
)

// slots is the highest number of aircraft one session can address: the missile
// record packs the shooter's slot into seven bits because the eighth carries
// the round's kind, so every slot in play has to stay below 128.
const slots = 128

// identifier returns a fresh random session identifier.
func identifier() (string, error) {
	bytes := make([]byte, 12)
	if _, err := entropy.Read(bytes); err != nil {
		return "", err // a zero identifier collides with every other zero identifier
	}
	return hex.EncodeToString(bytes), nil
}

// sessions_create makes a session for the named game, starts its tick loop,
// and registers it. Enforced limits: known game, total session cap.
func sessions_create(name string, mode string, label string, capacity int, parameters map[string]any) (*session, error) {
	return sessions_make(name, mode, label, capacity, parameters, false, offer{})
}

// offer is who asks for a session through the lobby: the address it came from,
// as its origin and its site, and the pilot token whose earlier offer it will
// replace.
type offer struct {
	creator string
	site    string
	pilot   string
}

// OFFERS_MAXIMUM is the default for [limits] offers: the matches one address
// may hold with nobody in them. The pilot token is the caller's own choice, so
// one offer per pilot bounds nothing for a caller who sends a fresh token each
// time, and two addresses heartbeating fifty offers each held every session the
// server has. Three is generous for a household.
const OFFERS_MAXIMUM = 3

// sessions_offered is how many matches count against this one's creator: those
// nobody is connected to, not already withdrawn, and not the pilot's own, which
// the create replaces. A match that was flown counts again once it stands
// empty: it lives until the idle sweep, and a create, a join and a leave would
// otherwise buy one more each time round. Called with sessions_lock held.
func sessions_offered(o offer) int {
	held := 0
	for _, s := range sessions {
		if s.creator == o.creator && s.connected == 0 && !s.withdrawn && (o.pilot == "" || s.owner != o.pilot) {
			held++
		}
	}
	return held
}

// sessions_sited is sessions_offered for the site o's address is in: the
// matches every address in it holds that count against their creators.
// Called with sessions_lock held.
func sessions_sited(o offer) int {
	held := 0
	for _, s := range sessions {
		if o.site != "" && s.site == o.site && s.connected == 0 && !s.withdrawn && (o.pilot == "" || s.owner != o.pilot) {
			held++
		}
	}
	return held
}

// sessions_crowded reports whether by's address may hold no more matches with
// nobody in them: offers against its origin, or SITE_HOUSEHOLDS times as many
// against its site. Called with sessions_lock held.
func sessions_crowded(by offer, offers int) bool {
	if by.creator == "" {
		return false
	}
	return sessions_offered(by) >= offers || by.site != "" && sessions_sited(by) >= offers*SITE_HOUSEHOLDS
}

// standing_games is the games that keep a standing match: those listed in
// [world] standing, or every registered game.
func standing_games() []string {
	names := ini_string("world", "standing", "")
	list := []string{}
	if names == "" {
		for name := range games {
			// Echo is the transport suite's fixture and is registered only by
			// the test binary (see echo_test.go), so this excludes nothing in
			// production - but the tests DO register it, and without this they
			// get a standing echo session that the listing assertions then
			// count. Keep it.
			if name != "echo" {
				list = append(list, name)
			}
		}
	} else {
		for _, name := range strings.Fields(strings.ReplaceAll(names, ",", " ")) {
			list = append(list, name)
		}
	}
	return list
}

// sessions_standing creates the permanent matches: one always-open session
// per game listed in [world] standing (default: every registered game).
// Anyone may join or leave at any time; the idle sweep never ends them.
func sessions_standing() {
	for _, name := range standing_games() {
		if games[name] == nil {
			warn("standing session: unknown game %q", name)
			continue
		}
		standing_make(name)
	}
}

// standing_make creates one game's standing match. It is the always-on
// free-for-all, so it carries the MODE's name ("Furball", the dogfight term) in
// the match list, not the game's.
func standing_make(name string) bool {
	mode := "furball"
	label := strings.ToUpper(mode[:1]) + mode[1:]
	if _, err := sessions_make(name, mode, label, 0, nil, true, offer{}); err != nil {
		warn("standing session %s: %v", name, err)
		return false
	}
	return true
}

// STANDING_WAIT is the first pause before a standing match that ended is made
// again; each further remaking inside STANDING_SETTLED doubles it, up to
// STANDING_WAIT_MOST, so a game that faults on every tick is a warning a few
// times a minute rather than a hot loop.
const (
	STANDING_WAIT      = 5 * time.Second
	STANDING_WAIT_MOST = 5 * time.Minute
	STANDING_SETTLED   = 10 * time.Minute
)

// standing_clock is one game's back-off: when its standing match may next be
// made again, and the pause after that.
type standing_clock struct {
	next time.Time
	wait time.Duration
	made time.Time
}

// sessions_standing_check makes again each standing match that has ended - a
// fault in its tick ends it as it ends any match, and nothing else would bring
// it back while the process runs - and reports how many it made.
func sessions_standing_check(now time.Time, clocks map[string]*standing_clock) int {
	made := 0
	for _, name := range standing_games() {
		if games[name] == nil {
			continue // warned about at startup
		}
		sessions_lock.RLock()
		present := false
		for _, s := range sessions {
			if s.permanent && s.spec.Game == name {
				present = true
				break
			}
		}
		sessions_lock.RUnlock()
		if present {
			continue
		}
		clock := clocks[name]
		if clock == nil {
			clock = &standing_clock{}
			clocks[name] = clock
		}
		if now.Before(clock.next) {
			continue
		}
		if clock.made.IsZero() || now.Sub(clock.made) > STANDING_SETTLED {
			clock.wait = STANDING_WAIT
		} else {
			clock.wait = min(clock.wait*2, STANDING_WAIT_MOST)
		}
		warn("standing session %s has ended; making it again (next no sooner than %v)", name, clock.wait)
		clock.made, clock.next = now, now.Add(clock.wait)
		if standing_make(name) {
			made++
		}
	}
	return made
}

// sessions_standing_manager keeps the standing matches standing, forever.
func sessions_standing_manager() {
	clocks := map[string]*standing_clock{}
	for range time.Tick(time.Second) {
		select {
		case <-shutdown:
			return // the matches are ending because the server is
		default:
		}
		sessions_standing_check(time.Now(), clocks)
	}
}

func sessions_make(name string, mode string, label string, capacity int, parameters map[string]any, permanent bool, by offer) (*session, error) {
	g, found := games[name]
	if !found {
		return nil, errors.New("unknown")
	}
	limit := ini_int("limits", "sessions", 100)
	most := ini_int("limits", "players", 100)
	if most > slots {
		// A misconfigured operator cannot be allowed past the wire format: the
		// snapshot names a slot in one byte and the missile record has only
		// seven bits for the shooter, so an aircraft above this decodes on the
		// client as a different weapon fired by somebody else.
		warn("configuration limits.players: %d exceeds the %d the protocol can address", most, slots)
		most = slots
	}
	if capacity <= 0 || capacity > most {
		capacity = most
	}
	// Cheap pre-check so an obviously full server refuses before paying for a
	// Create; the authoritative test is under the lock below.
	offers := ini_int("limits", "offers", OFFERS_MAXIMUM)
	sessions_lock.RLock()
	full := len(sessions) >= limit
	crowded := sessions_crowded(by, offers)
	sessions_lock.RUnlock()
	if full {
		return nil, errors.New("full")
	}
	if crowded {
		return nil, errors.New("offers")
	}
	token, err := identifier()
	if err != nil {
		return nil, err
	}
	random, err := seed()
	if err != nil {
		return nil, err
	}
	spec := game.Session{Identifier: token, Game: name, Mode: mode, Label: label, Capacity: capacity, Seed: random, Parameters: parameters}
	// Built OUTSIDE the registry lock: Create solves one trim per requested bot
	// and the bot count comes from the request body, so holding sessions_lock
	// across it stalled every join, every lobby poll and every other session's
	// tick goroutine for as long as it ran.
	instance, err := g.Create(spec)
	if err != nil {
		return nil, err
	}
	sessions_lock.Lock()
	defer sessions_lock.Unlock()
	if len(sessions) >= limit { // re-checked: another creator may have raced in
		// Close what Create built. A game holding a resource that outlives a
		// tick reserves it inside Create (air takes its share of the practice
		// bot budget), and only Close gives it back, so dropping the instance
		// here spent that reservation for the life of the process.
		if closer, ok := instance.(game.Closer); ok {
			closer.Close()
		}
		return nil, errors.New("full")
	}
	if sessions_crowded(by, offers) { // re-checked, as above: two creates at once must not both pass
		if closer, ok := instance.(game.Closer); ok {
			closer.Close()
		}
		return nil, errors.New("offers")
	}
	s := &session{
		creator:    by.creator,
		site:       by.site,
		permanent:  permanent,
		identifier: spec.Identifier,
		spec:       spec,
		rules:      sessions_rules(spec.Parameters),
		instance:   instance,
		created:    time.Now(),
		inbox:      make(chan order, 256),
		done:       make(chan struct{}),
		players:    map[int]*player{},
		empty:      time.Now(),
		names:      []map[string]any{},
		state:      "open",
	}
	sessions[s.identifier] = s
	// A panic leaves the instance mid-tick, so the session is ENDED rather than
	// resumed: continuing to tick a half-updated world would give everyone in
	// it silently wrong physics instead of a clean failure.
	go guard("session "+s.identifier, func() { session_close(s, "fault") }, func() { session_run(s, g) })
	info("session %s created: %s %s %q capacity %d", s.identifier, name, mode, label, capacity)
	return s, nil
}

// sessions_rules copies the curated parameters subset the lobby advertises
// (#17/#19) - never the whole map, but the cheat set IS advertised, and so is
// Air's `ground`, a developer match with air-to-ground open, which the client
// lists only to developers. Copied once
// at creation: spec.Parameters is the same map the game instance holds, and a
// live read would race a parameter write into a fatal concurrent map access.
// Deep for cheats.
func sessions_rules(parameters map[string]any) map[string]any {
	rules := map[string]any{}
	for _, key := range []string{"missiles", "weapons", "start", "spaced", "tod", "clouds", "cheats", "ground"} {
		value, found := parameters[key]
		if !found {
			continue
		}
		if key == "cheats" {
			// The cheat set is advertised, but only the keys the client knows:
			// the raw map is caller-supplied and a 64 KiB body would otherwise
			// be echoed to every GET /sessions caller.
			nested, ok := value.(map[string]any)
			if !ok {
				continue
			}
			inner := map[string]any{}
			for _, name := range []string{"invulnerable", "ammunition", "fuel"} {
				if flag, found := nested[name].(bool); found {
					inner[name] = flag
				}
			}
			rules[key] = inner
			continue
		}
		// Everything else is advertised only as a bounded scalar. A caller can
		// still choose the value; it cannot choose its size or its shape.
		switch typed := value.(type) {
		case string:
			rules[key] = clean(typed, 32)
		case bool:
			rules[key] = typed
		case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
			rules[key] = typed
		}
	}
	return rules
}

// OFFER_GRACE is how long an unjoined offer outlives its owner's last
// heartbeat. The server page polls the match list every few seconds, so this
// covers a closed tab, a lost connection, or simply walking away; leaving the
// page deliberately withdraws at once through sessions_withdraw.
const OFFER_GRACE = 25 * time.Second

// sessions_own records the creator and starts the offer clock.
func sessions_own(s *session, owner string) {
	if owner == "" {
		return
	}
	sessions_lock.Lock()
	s.owner = owner
	s.offered = time.Now()
	sessions_lock.Unlock()
}

// sessions_withdraw flags every live offer held by this pilot, and every match
// of theirs that stands empty: the creator flies their own match the moment it
// is made, which ends its life as an offer, and without this the match they
// then left would sit in every list until the idle sweep. A match somebody is
// flying is theirs now, not the creator's to close. Creating a new match calls
// it first — one offer at a time, and the new one replaces the old — as does
// leaving the server page or joining somebody else's match.
func sessions_withdraw(owner string) int {
	if owner == "" {
		return 0
	}
	count := 0
	sessions_lock.Lock()
	for _, s := range sessions {
		if s.owner == owner && (!s.joined || s.connected == 0) && !s.permanent && !s.withdrawn {
			s.withdrawn = true
			count++
		}
	}
	sessions_lock.Unlock()
	return count
}

// sessions_touch refreshes the offer clock for this pilot's own offers: the
// match-list poll IS the heartbeat. A token holding no offer costs only the
// read lock, so an unauthenticated poll cannot contend with the tick
// goroutines.
func sessions_touch(owner string) {
	if owner == "" {
		return
	}
	sessions_lock.RLock()
	held := false
	for _, s := range sessions {
		if s.owner == owner && !s.joined {
			held = true
			break
		}
	}
	sessions_lock.RUnlock()
	if !held {
		return
	}
	now := time.Now()
	sessions_lock.Lock()
	for _, s := range sessions {
		if s.owner == owner && !s.joined {
			s.offered = now
		}
	}
	sessions_lock.Unlock()
}

// sessions_stale flags offers whose owner has stopped heartbeating; the closing
// stays with each session's tick goroutine, the only one allowed to end a
// session. ORPHAN_GRACE bounds a session nobody ever joined and that has no
// owner to heartbeat for it: a creator who omits "pilot" satisfies none of the
// owner conditions and would otherwise hold its slot until the 300 s idle
// close.
const ORPHAN_GRACE = 30 * time.Second

func sessions_stale() {
	now := time.Now()
	sessions_lock.Lock()
	for _, s := range sessions {
		if s.joined || s.permanent || s.withdrawn {
			continue
		}
		// An owner who has stopped heartbeating.
		if s.owner != "" && !s.offered.IsZero() && now.Sub(s.offered) > OFFER_GRACE {
			s.withdrawn = true
			continue
		}
		// No owner at all: reap on age since creation instead, so omitting
		// the field cannot buy a longer life than supplying it.
		if s.owner == "" && s.connected == 0 && now.Sub(s.created) > ORPHAN_GRACE {
			s.withdrawn = true
		}
	}
	sessions_lock.Unlock()
}

// sessions_stale_manager runs the sweep on its own clock, forever.
func sessions_stale_manager() {
	for range time.Tick(time.Second) {
		sessions_stale()
	}
}

func seed() (uint64, error) {
	bytes := make([]byte, 8)
	if _, err := entropy.Read(bytes); err != nil {
		return 0, err // a zero seed makes every match predictable
	}
	var v uint64
	for _, b := range bytes {
		v = v<<8 | uint64(b)
	}
	return v, nil
}

func sessions_get(identifier string) *session {
	sessions_lock.RLock()
	defer sessions_lock.RUnlock()
	return sessions[identifier]
}

// sessions_list summarises sessions for the lobby, optionally filtered by game.
// pilot is the CALLER's own token, matched here and never published: it is the
// capability for /withdraw, so a listing carrying it would leak that.
func sessions_list(name string, pilot string) []map[string]any {
	sessions_lock.RLock()
	defer sessions_lock.RUnlock()
	list := []map[string]any{}
	for _, s := range sessions {
		if name != "" && s.spec.Game != name {
			continue
		}
		// The curated rules subset was copied at creation (sessions_rules);
		// the listing must never read spec.Parameters, which the game
		// instance owns from Create onward.
		rules := s.rules
		list = append(list, map[string]any{
			"mine":       pilot != "" && s.owner == pilot,
			"offer":      s.owner != "" && !s.joined,
			"session":    s.identifier,
			"game":       s.spec.Game,
			"mode":       s.spec.Mode,
			"label":      s.spec.Label,
			"capacity":   s.spec.Capacity,
			"players":    s.names,
			"created":    s.created.Unix(),
			"state":      s.state,
			"permanent":  s.permanent,
			"parameters": rules,
		})
	}
	sort.Slice(list, func(a int, b int) bool {
		if list[a]["permanent"] != list[b]["permanent"] {
			return list[a]["permanent"].(bool)
		}
		return list[a]["created"].(int64) < list[b]["created"].(int64)
	})
	return list
}

// sessions_counts returns total sessions and connected players for /status.
// sessions_players is the live connected-player count for one game — the
// number the public listing announces per service.
func sessions_players(game string) int64 {
	sessions_lock.RLock()
	defer sessions_lock.RUnlock()
	players := int64(0)
	for _, s := range sessions {
		if s.spec.Game == game {
			players += int64(s.connected)
		}
	}
	return players
}

func sessions_counts() (int, int) {
	sessions_lock.RLock()
	defer sessions_lock.RUnlock()
	players := 0
	for _, s := range sessions {
		players += s.connected
	}
	return len(sessions), players
}

// session_mirror refreshes the registry-owned lobby counters from the tick
// goroutine's player set.
func session_mirror(s *session, state string) {
	names := []map[string]any{}
	connected := 0
	for _, p := range s.players {
		names = append(names, map[string]any{"name": p.Name, "slot": p.Slot})
		if p.link != nil {
			connected++
		}
	}
	sessions_lock.Lock()
	s.names = names
	s.connected = connected
	if connected > 0 {
		s.joined = true // somebody flew it: this is a match now, not an offer
	}
	if state != "" {
		s.state = state
	}
	sessions_lock.Unlock()
}

// session_end removes the session from the registry and releases its loop.
func session_end(s *session, reason string) {
	sessions_lock.Lock()
	delete(sessions, s.identifier)
	sessions_lock.Unlock()
	close(s.done)
	info("session %s ended: %s", s.identifier, reason)
}
