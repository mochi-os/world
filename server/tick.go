// Mochi world: Session tick loop
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package main

import (
	"errors"
	"time"

	"world/game"
)

// liveness is how long a joined player may go without sending an input before
// the sweep removes them, which is what a link going quiet while its device
// roams between networks has to fit inside.
const liveness = 15 * time.Second

// session_run is the session's tick goroutine: it owns the instance and the
// player set, drains orders from connections, steps the simulation at the
// game's fixed rate, and fans out snapshots and events.
func session_run(s *session, g game.Game) {
	tickrate, snaprate := g.Rate()
	if tickrate < 1 {
		tickrate = 60
	}
	every := tickrate / max(snaprate, 1)
	if every < 1 {
		every = 1
	}
	idle := time.Duration(ini_int("limits", "idle", 300)) * time.Second
	interval := time.Second / time.Duration(tickrate)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	previous := time.Now()
	behind := time.Duration(0)

	for {
		select {
		case <-shutdown:
			session_close(s, "shutdown")
			return
		case <-ticker.C:
			// Wall-clock accumulator: a ticker drops fires under load, which
			// silently dilates simulation time. Run however many ticks the
			// wall says are owed, capped so a long stall (suspend, debugger)
			// jumps rather than fast-forwarding for minutes.
			now := time.Now()
			behind += now.Sub(previous)
			previous = now
			if behind > 250*time.Millisecond {
				behind = 250 * time.Millisecond
			}
			connected := 0
			for slot, p := range s.players {
				// Application-level liveness: QUIC never idles out a ghost (a hidden tab
				// still ACKs), but a live client streams inputs every frame. Remove
				// outright rather than nil-ing the link - a timed-out join has no reader
				// (#176) - and a later duplicate leave is a no-op.
				if !p.seen.IsZero() && time.Since(p.seen) > liveness {
					session_remove(s, slot)
					continue
				}
				connected++
			}
			for ; behind >= interval; behind -= interval {
				session_orders(s)
				gathered := map[int][]game.Input{}
				for slot, p := range s.players {
					if taken := player_drain(p); len(taken) > 0 {
						gathered[slot] = taken
					}
				}
				s.tick++
				s.instance.Step(s.tick, gathered)
				for _, e := range s.instance.Events() {
					session_broadcast(s, map[string]any{"kind": "event", "tick": s.tick, "event": e}, true)
				}
				if s.tick%uint64(every) == 0 {
					session_snapshot(s)
				}
				if done, results := s.instance.Finished(); done {
					session_broadcast(s, map[string]any{"kind": "end", "reason": "finished", "results": results}, true)
					session_close(s, "finished")
					return
				}
			}
			// Withdrawn offers close here: only this goroutine may end a session, so the
			// stale sweeper and the lobby handler FLAG and the tick loop ACTS.
			sessions_lock.RLock()
			gone := s.withdrawn
			sessions_lock.RUnlock()
			if gone {
				session_close(s, "withdrawn")
				return
			}
			if connected > 0 {
				s.empty = time.Time{}
			} else if s.empty.IsZero() {
				s.empty = time.Now()
			} else if time.Since(s.empty) > idle && !s.permanent {
				session_close(s, "idle")
				return
			}
		}
	}
}

// session_owner returns the player an order came from, or nil once the slot has
// changed hands since the order was queued. A reader stamps its slot at connect
// and never revisits it, so its leave - queued from the defer as the connection
// drops - can drain after the freed slot was refilled, and would then evict or
// steer whoever holds it now. The liveness sweep makes that routine rather than
// freak: every timed-out player queues a stale leave on the way out.
//
// The link identifies the occupancy: session_remove nils it and drops the row,
// and every join allocates a fresh player, so it is never reused. An order
// carrying no link is honoured on the slot alone - nothing in connection.go
// sends one, and the join tests build orders that way.
func session_owner(s *session, o order) *player {
	p := s.players[o.slot]
	if p == nil || (o.link != nil && p.link != o.link) {
		return nil
	}
	return p
}

// session_orders drains pending joins, leaves, and inputs.
func session_orders(s *session) {
	for {
		select {
		case o := <-s.inbox:
			switch o.kind {
			case "join":
				o.reply <- session_join(s, o)
			case "leave":
				if session_owner(s, o) != nil {
					session_remove(s, o.slot)
				}
			case "input":
				if p := session_owner(s, o); p != nil {
					p.seen = time.Now()
					for _, in := range o.inputs {
						// The duplicate test reads the RECEIVED high-water mark;
						// p.sequence now means APPLIED and is advanced by the
						// drain below (#176). The batch re-sends the last few
						// samples for loss tolerance, so this is what keeps a
						// resend from being flown twice - even when the queue
						// has run dry, which is every time the server has
						// caught up. Only a connection's first sample has no
						// mark to be judged against.
						if p.began && !after(in.Sequence, p.received) {
							continue
						}
						p.queue = append(p.queue, in)
						p.received, p.began = in.Sequence, true
					}
					if len(p.queue) > 64 {
						p.queue = p.queue[len(p.queue)-64:]
					}
				}
			case "chat":
				session_chat(s, o)
			case "jettison":
				if j, ok := s.instance.(jettisoner); ok && session_owner(s, o) != nil {
					j.Jettison(o.slot, o.departures)
				}
			case "radar":
				if r, ok := s.instance.(radiator); ok && session_owner(s, o) != nil {
					r.Radar(o.slot, o.mode, o.target, o.sequence)
				}
			}
		default:
			return
		}
	}
}

// session_chat sanitizes, scopes, and relays one chat line (#84). Team scope
// is enforced HERE, not client-side — a client filter would put the other
// team's tactics on the wire for anyone to read. The sender receives their
// own line back: the echo is the delivery confirmation.
func session_chat(s *session, o order) {
	p := session_owner(s, o)
	if p == nil || p.link == nil {
		return
	}
	now := time.Now()
	window := p.talked[:0]
	for _, when := range p.talked {
		if now.Sub(when) < 5*time.Second {
			window = append(window, when)
		}
	}
	p.talked = window
	if len(p.talked) >= 3 {
		return // flooding: dropped without ceremony
	}
	words := clean(o.text, 200)
	if words == "" {
		return
	}
	p.talked = append(p.talked, now)
	scope, team := "all", ""
	if o.scope == "team" {
		if game, valid := s.instance.(sided); valid {
			if side := game.Team(o.slot); side != "" {
				scope, team = "team", side
			}
		}
	}
	event := map[string]any{"kind": "chat", "slot": o.slot, "name": p.Name, "text": words, "scope": scope}
	s.chats = append(s.chats, spoken{event: event, team: team})
	if len(s.chats) > 20 {
		s.chats = s.chats[len(s.chats)-20:]
	}
	bytes, err := encode(map[string]any{"kind": "event", "tick": s.tick, "event": event})
	if err != nil {
		return
	}
	audience, _ := s.instance.(sided)
	for _, r := range s.players {
		if r.link == nil {
			continue
		}
		if team != "" && (audience == nil || audience.Team(r.Slot) != team) {
			continue
		}
		r.link.write(bytes, true)
	}
}

// after reports whether input sequence a is newer than b under uint32
// wraparound (serial-number arithmetic, RFC 1982): a plain a > b stops
// advancing acknowledgements across the 2^32 rollover.
func after(a, b uint32) bool { return int32(a-b) > 0 }

// session_remove drops a player: closes any link, tells the game, deletes the
// slot, and announces the departure. Shared by the leave order and the idle
// sweep, and idempotent (a nil slot is a no-op), so the sweep and a reader's
// deferred leave can both target the same player without double-counting.
func session_remove(s *session, slot int) {
	p := s.players[slot]
	if p == nil {
		return
	}
	if p.link != nil {
		p.link.close("gone")
		p.link = nil
	}
	s.instance.Leave(p.Player)
	delete(s.players, slot)
	session_broadcast(s, map[string]any{"kind": "event", "tick": s.tick, "event": map[string]any{"kind": "leave", "slot": slot, "name": p.Name}}, true)
	state := ""
	if len(s.players) == 0 {
		state = "open" // everyone left: joinable again, not stuck "playing"
	}
	session_mirror(s, state)
}

// session_join admits a player on the lowest free slot and sends their
// welcome from here — the tick goroutine — so it is queued on their link
// before any event broadcast that mentions them.
func session_join(s *session, o order) answer {
	if len(s.players) >= s.spec.Capacity {
		return answer{err: errors.New("full")}
	}
	// The lowest slot free of BOTH a player and anything the game placed itself
	// (game.Occupancy - air's practice bots). Bounded by capacity plus what the
	// game holds, so a full house of bots cannot make this spin.
	held, _ := s.instance.(game.Occupancy)
	slot := 0
	for s.players[slot] != nil || (held != nil && held.Occupied(slot)) {
		slot++
	}
	// The caller waits only 5 s; a stalled tick can process this join long
	// after it gave up and closed its link. Committing then leaves a ghost
	// (#176), so bail before Instance.Join if the caller has already cancelled.
	if o.cancel != nil {
		select {
		case <-o.cancel:
			return answer{err: errors.New("cancelled")}
		default:
		}
	}
	o.player.Slot = slot
	spawn, err := s.instance.Join(o.player)
	if err != nil {
		return answer{err: err}
	}
	// Re-check after admitting: the caller may have timed out while we were
	// in Instance.Join. Roll the game-side join back so no ghost persists.
	if o.cancel != nil {
		select {
		case <-o.cancel:
			s.instance.Leave(o.player)
			return answer{err: errors.New("cancelled")}
		default:
		}
	}
	s.players[slot] = &player{Player: o.player, link: o.link, seen: time.Now()}
	others := []map[string]any{}
	for _, p := range s.players {
		others = append(others, map[string]any{"slot": p.Slot, "name": p.Name, "identity": p.Identity})
	}
	tickrate, snaprate := games[s.spec.Game].Rate()
	welcome, err := encode(map[string]any{
		"kind": "welcome", "protocol": protocol, "session": s.identifier,
		"slot": slot, "name": o.player.Name, "tick": s.tick,
		"rate":       map[string]any{"tick": tickrate, "snapshot": snaprate},
		"parameters": s.spec.Parameters, "seed": s.spec.Seed,
		"spawn": spawn, "players": others,
	})
	if err == nil {
		o.link.write(welcome, true)
	}
	session_broadcast(s, map[string]any{"kind": "event", "tick": s.tick, "event": map[string]any{"kind": "join", "slot": slot, "name": o.player.Name}}, true)
	// Replay the recent chat (#84) so a late joiner sees the conversation —
	// respecting each line's original audience.
	audience, _ := s.instance.(sided)
	for _, line := range s.chats {
		if line.team != "" && (audience == nil || audience.Team(slot) != line.team) {
			continue
		}
		if bytes, err := encode(map[string]any{"kind": "event", "tick": s.tick, "event": line.event}); err == nil {
			o.link.write(bytes, true)
		}
	}
	session_mirror(s, "playing")
	return answer{slot: slot}
}

// session_snapshot sends the shared state with a per-recipient input
// acknowledgement.
func session_snapshot(s *session) {
	shared := s.instance.Snapshot(s.tick)
	cores, _ := shared["cores"].(map[int]any)
	poses, _ := shared["poses"].(map[int]any)
	for _, p := range s.players {
		if p.link == nil {
			continue
		}
		envelope := map[string]any{"kind": "snapshot", "tick": s.tick, "acknowledged": p.sequence}
		for k, v := range shared {
			if k == "cores" || k == "poses" {
				continue // per-recipient below: everyone's cores (or full pose sets) would burst the datagram MTU
			}
			envelope[k] = v
		}
		if core, found := cores[p.Slot]; found {
			envelope["core"] = core
		}
		bytes, err := encode(envelope)
		if err == nil {
			p.link.write(bytes, false)
		}
		// The pose blob rides its OWN datagram: core + poses together burst
		// the MTU at scale, and datagrams are independent anyway — the client
		// stitches by tick.
		if mine, found := poses[p.Slot]; found {
			flock, ok := mine.(map[string]any)
			if !ok {
				continue
			}
			second := map[string]any{"kind": "poses", "tick": s.tick}
			for k, v := range flock {
				second[k] = v
			}
			if bytes, err := encode(second); err == nil {
				p.link.write(bytes, false)
			}
		}
	}
}

// session_broadcast sends one message to every connected player.
func session_broadcast(s *session, message map[string]any, reliable bool) {
	bytes, err := encode(message)
	if err != nil {
		return
	}
	for _, p := range s.players {
		if p.link != nil {
			p.link.write(bytes, reliable)
		}
	}
}

// session_close notifies players, then ends the session.
func session_close(s *session, reason string) {
	if reason != "finished" {
		session_broadcast(s, map[string]any{"kind": "end", "reason": reason}, true)
	}
	for _, p := range s.players {
		if p.link != nil {
			p.link.close(reason)
			p.link = nil
		}
	}
	// Release whatever server-wide resource the game reserved at Create (air's
	// practice-bot budget). Every close funnels through here, so this is the
	// one place that cannot be missed by a new end reason.
	if closer, ok := s.instance.(game.Closer); ok {
		closer.Close()
	}
	session_end(s, reason)
}

// substeps is how many fixed model steps make one server tick. The flight core
// integrates at 240 Hz and the games step it four times per 60 Hz tick, which
// is also what the client's own step counter counts - so a sample's Steps is
// in these units, not in ticks (#176).
const substeps = 4

// player_drain spends one tick of world time on the player's queued input, and
// returns the samples that become the game's this tick (#176).
//
// The client integrates each control sample for a whole number of fixed steps
// and records that count against its prediction ring. The server flies it for
// the same number, so the state a snapshot acknowledges is the state the
// prediction actually reached. Before this every queued sample landed in one
// tick and all but the last were flown for zero, and the client reconciled
// that travel away as if it were a prediction error - 23.8-38.8 m per frame at
// 583 kt on the live server.
//
// The budget is carried in SUB-steps, not ticks, because a sample worth two of
// them is worth half a tick and the remainder has to survive to the next one.
// p.sequence is what the snapshot acknowledges, so it advances here, on
// application, and never at receive time.
func player_drain(p *player) []game.Input {
	taken := []game.Input{}
	for p.credit < substeps && len(p.queue) > 0 {
		in := p.queue[0]
		p.queue = p.queue[1:]
		taken = append(taken, in)
		p.sequence = in.Sequence // APPLIED, and it is this the snapshot acknowledges
		p.credit += in.Steps
		// A sample worth no steps is acknowledged for its edges and costs
		// nothing: no time passed on the client, so none passes here.
	}
	if p.credit >= substeps {
		p.credit -= substeps
	} else {
		p.credit = 0 // nothing queued to cover this tick: do not bank a debt
	}
	// A backlog after a stall is caught up rather than metered out, which would
	// trail the player by the depth of the queue. The counts still decide the
	// order and the acknowledgement; only the catch-up is immediate.
	if len(p.queue) > 8 {
		taken = append(taken, p.queue...)
		p.sequence = p.queue[len(p.queue)-1].Sequence
		p.queue, p.credit = nil, 0
	}
	return taken
}
