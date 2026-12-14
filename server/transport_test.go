// Mochi world: Transport and session tests
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
	"github.com/quic-go/quic-go/quicvarint"
	"github.com/quic-go/webtransport-go"

	"strings"
	"unicode/utf8"
	"world/game"
	"world/games/air"
)

const test_port = 19700

// test_unstarted is why TestMain could not start the certificate or the
// transport, nil when both run. Only wine is let off (state_test_wine), whose
// sockets lack an option QUIC sets: the Windows tests of the state directories
// and the configuration run there all the same, and each test that reaches
// the transport skips (test_transport). Anywhere else the failure stops the
// run.
var test_unstarted error

// test_transport skips t when the transport did not start.
func test_transport(t *testing.T) {
	t.Helper()
	if test_unstarted != nil {
		t.Skipf("the transport did not start: %v", test_unstarted)
	}
}

func TestMain(m *testing.M) {
	os.Setenv("MOCHI_TRANSPORT_LISTEN", "127.0.0.1")
	os.Setenv("MOCHI_TRANSPORT_PORT", fmt.Sprint(test_port))
	os.Setenv("MOCHI_LIMITS_IDLE", "1")
	// Short, so TestIdleConnectionIsClosed need not wait out the real one - and
	// every session test below then also shows that a live session's open
	// CONNECT stream holds the timer off.
	transport_idle = time.Second
	// Past transport_idle, so a connection with no request at all still meets
	// the idle timer first, and far past a local upgrade.
	upgrade_deadline = 2 * time.Second
	games_register(echo_new())
	games_register(air.New())
	fatal := make(chan error, 1)
	if err := certificate_start(); err != nil {
		test_unstarted = fmt.Errorf("certificate: %w", err)
	} else if err := transport_start(fatal); err != nil {
		test_unstarted = err
	}
	if test_unstarted != nil && !state_test_wine() {
		panic(test_unstarted)
	} else if test_unstarted != nil {
		fmt.Fprintf(os.Stderr, "transport: %v; under wine the tests that reach it skip\n", test_unstarted)
	}
	time.Sleep(200 * time.Millisecond)
	os.Exit(m.Run())
}

// probe is a minimal test client over one WebTransport connection.
type probe struct {
	session *webtransport.Session
	stream  *webtransport.Stream
}

func dial(t *testing.T) *probe {
	t.Helper()
	test_transport(t)
	dialer := webtransport.Dialer{TLSClientConfig: &tls.Config{InsecureSkipVerify: true, NextProtos: []string{"h3"}}}
	background, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, session, err := dialer.Dial(background, fmt.Sprintf("https://127.0.0.1:%d/play", test_port), nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	stream, err := session.OpenStreamSync(background)
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	return &probe{session: session, stream: stream}
}

func (p *probe) send(t *testing.T, message map[string]any) {
	t.Helper()
	payload, err := encode(message)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	header := make([]byte, 4)
	binary.BigEndian.PutUint32(header, uint32(len(payload)))
	if _, err := p.stream.Write(append(header, payload...)); err != nil {
		t.Fatalf("write: %v", err)
	}
}

func (p *probe) receive(t *testing.T) map[string]any {
	t.Helper()
	header := make([]byte, 4)
	if _, err := io.ReadFull(p.stream, header); err != nil {
		t.Fatalf("read header: %v", err)
	}
	payload := make([]byte, binary.BigEndian.Uint32(header))
	if _, err := io.ReadFull(p.stream, payload); err != nil {
		t.Fatalf("read payload: %v", err)
	}
	message, err := decode(payload)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	return message
}

func TestEcho(t *testing.T) {
	s, err := sessions_create("echo", "test", "echo test", 4, nil)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	p := dial(t)
	defer p.session.CloseWithError(0, "done")
	p.send(t, map[string]any{"kind": "join", "session": s.identifier, "name": "probe", "protocol": protocol})
	welcome := p.receive(t)
	if text(welcome, "kind") != "welcome" {
		t.Fatalf("expected welcome, got %v", welcome)
	}
	slot := int(number(welcome, "slot"))

	// Send an input datagram and expect it echoed in a snapshot datagram.
	input, _ := encode(map[string]any{"kind": "input", "inputs": []map[string]any{{"sequence": 1, "value": 42}}})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		p.session.SendDatagram(input)
		background, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		payload, err := p.session.ReceiveDatagram(background)
		cancel()
		if err != nil {
			continue
		}
		message, err := decode(payload)
		if err != nil || text(message, "kind") != "snapshot" {
			continue
		}
		if number(message, "acknowledged") != 1 {
			continue
		}
		players, _ := message["players"].([]any)
		for _, item := range players {
			entry, _ := item.(map[string]any)
			if entry == nil || int(number(entry, "slot")) != slot {
				continue
			}
			data, _ := entry["echo"].(map[string]any)
			if data != nil && number(data, "value") == 42 {
				return // echoed back — the whole pipeline works
			}
		}
	}
	t.Fatal("input was never echoed in a snapshot")
}

func TestRefuse(t *testing.T) {
	p := dial(t)
	defer p.session.CloseWithError(0, "done")
	p.send(t, map[string]any{"kind": "join", "session": "missing", "name": "probe", "protocol": protocol})
	refuse := p.receive(t)
	if text(refuse, "kind") != "refuse" || text(refuse, "reason") != "unknown" {
		t.Fatalf("expected refuse/unknown, got %v", refuse)
	}
}

func TestSweep(t *testing.T) {
	s, err := sessions_create("echo", "test", "sweep test", 4, nil)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if sessions_get(s.identifier) == nil {
			return // idle sweep ended it (MOCHI_LIMITS_IDLE=1s)
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("idle session was not swept")
}

// air_position reads the recipient's own position from a snapshot's core
// payload — the first three of the 57 full-precision float64 wire words
// (flight.State.Encode order: position, velocity, attitude, ...).
func air_position(message map[string]any) ([]float64, bool) {
	core, _ := message["core"].([]byte)
	if len(core) < 24 {
		return nil, false
	}
	position := make([]float64, 3)
	for i := range position {
		position[i] = math.Float64frombits(binary.LittleEndian.Uint64(core[i*8:]))
	}
	return position, true
}

// TestAir joins an air session and expects consecutive snapshots to show the
// jet advancing; furball flies a lone jet immediately where a joust would not.
// Receiving no snapshots also means the datagram outgrew the MTU.
func TestAir(t *testing.T) {
	s, err := sessions_create("air", "furball", "test flight", 4, nil)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	p := dial(t)
	defer p.session.CloseWithError(0, "done")
	p.send(t, map[string]any{"kind": "join", "session": s.identifier, "name": "probe", "protocol": protocol})
	welcome := p.receive(t)
	if text(welcome, "kind") != "welcome" {
		t.Fatalf("expected welcome, got %v", welcome)
	}
	spawn, _ := welcome["spawn"].(map[string]any)
	state, _ := spawn["state"].(map[string]any)
	if state == nil {
		t.Fatalf("welcome carries no spawn state: %v", welcome)
	}
	positions := [][]float64{}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && len(positions) < 2 {
		background, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		payload, err := p.session.ReceiveDatagram(background)
		cancel()
		if err != nil {
			continue
		}
		message, err := decode(payload)
		if err != nil || text(message, "kind") != "snapshot" {
			continue
		}
		if position, found := air_position(message); found {
			positions = append(positions, position)
		}
	}
	if len(positions) < 2 {
		t.Fatal("no snapshots with our aircraft")
	}
	// The core's positions are earth-centred: level flight runs across the
	// line from the earth's centre, so measure the move with its part along
	// that line taken out, whichever axes the theatre's point leans on
	moved := make([]float64, 3)
	radius, along := 0.0, 0.0
	for i := range moved {
		moved[i] = positions[1][i] - positions[0][i]
		radius += positions[0][i] * positions[0][i]
	}
	radius = math.Sqrt(radius)
	for i := range moved {
		along += moved[i] * positions[0][i] / radius
	}
	level := 0.0
	for i := range moved {
		across := moved[i] - along*positions[0][i]/radius
		level += across * across
	}
	if level < 1 {
		t.Fatalf("aircraft not moving: %v -> %v", positions[0], positions[1])
	}
}

// TestPair joins two players and expects each in the other's poses - also the
// guard against snapshot datagrams outgrowing the QUIC MTU, which SendDatagram
// drops silently. Poses ride their own datagram: fixed-stride records, slot in
// byte 0. The stride belongs to the game module (air's pose_record, 37 since
// the gun expenditure joined it in #163), and the server only carries the
// blob - so derive it from the frame rather than pinning a number here that
// silently mis-walks the records when the game changes it.
func TestPair(t *testing.T) {
	s, err := sessions_create("air", "joust", "pair test", 4, nil)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	a, b := dial(t), dial(t)
	defer a.session.CloseWithError(0, "done")
	defer b.session.CloseWithError(0, "done")
	a.send(t, map[string]any{"kind": "join", "session": s.identifier, "name": "alpha", "protocol": protocol})
	first := a.receive(t)
	if text(first, "kind") != "welcome" {
		t.Fatal("alpha not welcomed")
	}
	b.send(t, map[string]any{"kind": "join", "session": s.identifier, "name": "bravo", "protocol": protocol})
	second := b.receive(t)
	if text(second, "kind") != "welcome" {
		t.Fatal("bravo not welcomed")
	}
	mine, theirs := int(number(first, "slot")), int(number(second, "slot"))
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		background, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		payload, err := a.session.ReceiveDatagram(background)
		cancel()
		if err != nil {
			continue
		}
		message, err := decode(payload)
		if err != nil || text(message, "kind") != "poses" {
			continue
		}
		blob, _ := message["blob"].([]byte)
		stride := len(blob) / 2 // this match holds exactly the two joined players
		if stride == 0 || len(blob)%2 != 0 {
			continue // a frame carrying one aircraft, or a partial: not the pair we are waiting for
		}
		slots := map[int]bool{}
		for at := 0; at+stride <= len(blob); at += stride {
			slots[int(blob[at])] = true
		}
		if slots[mine] && slots[theirs] {
			return // both aircraft in one poses frame
		}
	}
	t.Fatal("the two players never shared a snapshot")
}

// TestStanding expects the permanent match to exist, be listed first, and
// survive the idle sweep that ends ordinary empty sessions.
func TestStanding(t *testing.T) {
	sessions_standing() // default: one standing session per game except echo
	list := sessions_list("air", "")
	var standing string
	for _, entry := range list {
		if entry["permanent"] == true {
			standing = entry["session"].(string)
			if entry["label"] != "Furball" {
				t.Fatalf("standing session label %v, want Furball (the free-for-all mode's name, not the game's)", entry["label"])
			}
		}
	}
	if standing == "" {
		t.Fatal("no standing air session")
	}
	if list[0]["permanent"] != true {
		t.Fatal("standing session not listed first")
	}
	time.Sleep(2500 * time.Millisecond) // MOCHI_LIMITS_IDLE=1s ends ordinary empty sessions
	if sessions_get(standing) == nil {
		t.Fatal("standing session was swept")
	}
}

// overheard drains a probe's reliable stream until the deadline, collecting the
// text of every chat event and discarding everything else.
func overheard(p *probe, wait time.Duration) []string {
	deadline := time.Now().Add(wait)
	texts := []string{}
	for {
		p.stream.SetReadDeadline(deadline)
		header := make([]byte, 4)
		if _, err := io.ReadFull(p.stream, header); err != nil {
			break
		}
		payload := make([]byte, binary.BigEndian.Uint32(header))
		if _, err := io.ReadFull(p.stream, payload); err != nil {
			break
		}
		message, err := decode(payload)
		if err != nil {
			continue
		}
		event, _ := message["event"].(map[string]any)
		if text(message, "kind") == "event" && text(event, "kind") == "chat" {
			texts = append(texts, text(event, "text"))
		}
	}
	p.stream.SetReadDeadline(time.Time{})
	return texts
}

// TestChat (#84): match chat relays with SERVER-side team scoping, control
// characters are stripped, the sender receives their own echo, floods are
// dropped, and a late joiner gets the replayed conversation - but only the
// lines addressed to their side.
func TestChat(t *testing.T) {
	s, err := sessions_create("air", "teams", "chat test", 8, nil)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	a, b, c := dial(t), dial(t), dial(t)
	defer a.session.CloseWithError(0, "done")
	defer b.session.CloseWithError(0, "done")
	defer c.session.CloseWithError(0, "done")
	for _, join := range []struct {
		p    *probe
		name string
		team string
	}{{a, "alpha", "red"}, {b, "bravo", "red"}, {c, "charlie", "blue"}} {
		join.p.send(t, map[string]any{"kind": "join", "session": s.identifier, "name": join.name, "team": join.team, "protocol": protocol})
		if text(join.p.receive(t), "kind") != "welcome" {
			t.Fatalf("%s not welcomed", join.name)
		}
	}
	a.send(t, map[string]any{"kind": "chat", "text": " tally\x01 two ", "scope": "all"})
	a.send(t, map[string]any{"kind": "chat", "text": "push east", "scope": "team"})
	for n := 1; n <= 5; n++ {
		a.send(t, map[string]any{"kind": "chat", "text": fmt.Sprintf("flood %d", n), "scope": "team"})
	}
	heard := overheard(b, 1200*time.Millisecond)
	if len(heard) != 3 || heard[0] != "tally two" || heard[1] != "push east" || heard[2] != "flood 1" {
		t.Fatalf("bravo heard %v, want the sanitized all-call, the team call, and ONE flood line", heard)
	}
	if echo := overheard(a, 800*time.Millisecond); len(echo) != 3 {
		t.Fatalf("alpha's echo carried %d lines, want 3", len(echo))
	}
	if heard := overheard(c, 800*time.Millisecond); len(heard) != 1 || heard[0] != "tally two" {
		t.Fatalf("charlie (blue) heard %v, want only the all-call", heard)
	}
	d := dial(t)
	defer d.session.CloseWithError(0, "done")
	d.send(t, map[string]any{"kind": "join", "session": s.identifier, "name": "delta", "team": "red", "protocol": protocol})
	if text(d.receive(t), "kind") != "welcome" {
		t.Fatal("delta not welcomed")
	}
	if replay := overheard(d, 1200*time.Millisecond); len(replay) != 3 {
		t.Fatalf("delta's replay carried %v, want the full red-visible conversation", replay)
	}
}

// TestLobbyChat (#84): the server-wide lobby ring — post, cursor reads,
// sanitization, the structured made event, and the chat budget being
// separate from the match-creation budget.
func TestLobbyChat(t *testing.T) {
	post := func(name string, words string) int {
		body, _ := json.Marshal(map[string]any{"name": name, "text": words})
		r := httptest.NewRequest("POST", "/chat", bytes.NewReader(body))
		r.RemoteAddr = "192.0.2.9:1"
		w := httptest.NewRecorder()
		lobby_chat(w, r)
		return w.Code
	}
	read := func(since uint64) ([]any, uint64) {
		r := httptest.NewRequest("GET", fmt.Sprintf("/chat?since=%d", since), nil)
		w := httptest.NewRecorder()
		lobby_chat(w, r)
		var reply map[string]any
		if err := json.NewDecoder(w.Body).Decode(&reply); err != nil {
			t.Fatalf("read: %v", err)
		}
		lines, _ := reply["lines"].([]any)
		return lines, uint64(number(reply, "sequence"))
	}
	_, cursor := read(0)
	if code := post(" alpha ", " hello there "); code != 200 {
		t.Fatalf("post refused: %d", code)
	}
	chat_made("bravo", "bravo's match")
	lines, latest := read(cursor)
	if len(lines) != 2 {
		t.Fatalf("read %d lines after the cursor, want 2", len(lines))
	}
	first, _ := lines[0].(map[string]any)
	if text(first, "name") != "alpha" || text(first, "text") != "hello there" {
		t.Fatalf("line 1 = %v, want sanitized alpha/hello there", first)
	}
	second, _ := lines[1].(map[string]any)
	if text(second, "event") != "made" || text(second, "name") != "bravo" || text(second, "label") != "bravo's match" {
		t.Fatalf("line 2 = %v, want the made event", second)
	}
	if again, _ := read(latest); len(again) != 0 {
		t.Fatalf("cursor at head still returned %d lines", len(again))
	}
	// The voice budget: 20 per minute per host — and spending it must leave
	// the CREATE budget untouched.
	refused := 0
	for n := 0; n < 25; n++ {
		if post("alpha", fmt.Sprintf("line %d", n)) == 429 {
			refused++
		}
	}
	if refused == 0 {
		t.Fatal("no flood refusals: the voice limiter is not engaged")
	}
	made, _ := json.Marshal(map[string]any{"game": "air", "mode": "furball", "label": "after the flood", "name": "alpha"})
	r := httptest.NewRequest("POST", "/sessions", bytes.NewReader(made))
	r.RemoteAddr = "192.0.2.9:1"
	w := httptest.NewRecorder()
	lobby_sessions(w, r)
	if w.Code != 200 {
		t.Fatalf("match creation refused (%d) after chat flood: the budgets are shared", w.Code)
	}
}

// TestStaleOffer drives one sweep synchronously and checks every category: only
// an unjoined, impermanent, past-grace offer is flagged.
func TestStaleOffer(t *testing.T) {
	past := time.Now().Add(-2 * OFFER_GRACE)
	stale := time.Now().Add(-2 * ORPHAN_GRACE)
	cases := []*session{
		{identifier: "stale-flags", owner: "a", offered: past, created: time.Now()},
		{identifier: "stale-fresh", owner: "b", offered: time.Now(), created: time.Now()},
		{identifier: "stale-joined", owner: "c", offered: past, joined: true, created: stale},
		{identifier: "stale-permanent", owner: "d", offered: past, permanent: true, created: stale},
		// An ownerless session is not the OWNER rule's business however old it is;
		// the orphan rule reaps it on age since creation, so omitting "pilot" cannot
		// buy a longer life than supplying it.
		{identifier: "stale-ownerless", offered: past, created: time.Now()},
	}
	orphan := &session{identifier: "stale-orphan", offered: past, created: stale}
	cases = append(cases, orphan)
	sessions_lock.Lock()
	for _, s := range cases {
		sessions[s.identifier] = s
	}
	sessions_lock.Unlock()
	defer func() {
		sessions_lock.Lock()
		for _, s := range cases {
			delete(sessions, s.identifier)
		}
		sessions_lock.Unlock()
	}()

	sessions_stale()

	sessions_lock.RLock()
	defer sessions_lock.RUnlock()
	if !cases[0].withdrawn {
		t.Error("a past-grace offer was not flagged")
	}
	if !orphan.withdrawn {
		t.Error("an ownerless session past the orphan grace was not flagged: omitting the pilot must not outlive supplying it")
	}
	for _, s := range cases[1 : len(cases)-1] {
		if s.withdrawn {
			t.Errorf("%s was flagged and should not be", s.identifier)
		}
	}
}

// TestWithdrawEmptyMatch: the owner's withdraw retires their unjoined offer and
// their flown match once it stands empty, and spares the match somebody is
// flying, a permanent match, and every other pilot's.
func TestWithdrawEmptyMatch(t *testing.T) {
	cases := []*session{
		{identifier: "withdraw-offer", owner: "a", created: time.Now()},
		{identifier: "withdraw-empty", owner: "a", joined: true, created: time.Now()},
		{identifier: "withdraw-flying", owner: "a", joined: true, connected: 1, created: time.Now()},
		{identifier: "withdraw-permanent", owner: "a", joined: true, permanent: true, created: time.Now()},
		{identifier: "withdraw-other", owner: "b", joined: true, created: time.Now()},
	}
	sessions_lock.Lock()
	for _, s := range cases {
		sessions[s.identifier] = s
	}
	sessions_lock.Unlock()
	defer func() {
		sessions_lock.Lock()
		for _, s := range cases {
			delete(sessions, s.identifier)
		}
		sessions_lock.Unlock()
	}()

	if count := sessions_withdraw("a"); count != 2 {
		t.Errorf("withdraw flagged %d sessions, want the offer and the empty match", count)
	}

	sessions_lock.RLock()
	defer sessions_lock.RUnlock()
	if !cases[0].withdrawn {
		t.Error("the unjoined offer was not flagged")
	}
	if !cases[1].withdrawn {
		t.Error("the empty flown match was not flagged: its creator cannot remove it")
	}
	for _, s := range cases[2:] {
		if s.withdrawn {
			t.Errorf("%s was flagged and should not be", s.identifier)
		}
	}
}

// TestListingRulesCopied (#21): spec.Parameters is the same map object the game
// instance holds, so the listing must carry a creation-time snapshot. Mutating
// parameters after Create must not change or race what the lobby advertises.
func TestListingRulesCopied(t *testing.T) {
	parameters := map[string]any{
		"missiles": true,
		"cheats":   map[string]any{"fuel": true},
		"bots":     map[string]any{"expert": 1.0}, // creator-internal: must never be listed
	}
	s, err := sessions_create("echo", "test", "rules copy", 2, parameters)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		sessions_lock.Lock()
		delete(sessions, s.identifier)
		sessions_lock.Unlock()
	}()

	// The hostile future: a writer mutating the original map after Create.
	parameters["missiles"] = false
	parameters["cheats"].(map[string]any)["fuel"] = false
	parameters["tod"] = "night"

	listed := func() map[string]any {
		for _, row := range sessions_list("echo", "") {
			if row["session"] == s.identifier {
				return row["parameters"].(map[string]any)
			}
		}
		t.Fatal("session not listed")
		return nil
	}
	rules := listed()
	if rules["missiles"] != true {
		t.Error("listing followed a post-create write to missiles")
	}
	if rules["cheats"].(map[string]any)["fuel"] != true {
		t.Error("listing followed a post-create write inside the nested cheats map — the copy is not deep")
	}
	if _, found := rules["tod"]; found {
		t.Error("listing picked up a key added after creation")
	}
	if _, found := rules["bots"]; found {
		t.Error("creator-internal parameters leaked into the listing")
	}

	// The race the copy exists to prevent: hammer writes into the shared map while
	// the lobby lists. Meaningful only under -race.
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 1000; i++ {
			parameters["missiles"] = i%2 == 0
		}
	}()
	for i := 0; i < 100; i++ {
		listed()
	}
	<-done
}

// TestCreateSanitizes pins the input hygiene of the open lobby: everything a
// creator sends that comes back out of the public listing goes through clean().
func TestCreateSanitizes(t *testing.T) {
	// Label: 63 ASCII bytes then a multi-byte rune, so a byte slice at 64
	// would cut the rune in half; plus control characters that must vanish.
	label := strings.Repeat("x", 63) + "\u00e9\x1b[31m\ntrailing"
	made, _ := json.Marshal(map[string]any{
		"game":  "echo",
		"mode":  "furball\r\nINJECTED\x1b[2J" + strings.Repeat("m", 500),
		"label": label,
		"pilot": "sanitize-test-pilot",
	})
	r := httptest.NewRequest("POST", "/sessions", bytes.NewReader(made))
	r.RemoteAddr = "192.0.2.77:1"
	w := httptest.NewRecorder()
	lobby_sessions(w, r)
	if w.Code != 200 {
		t.Fatalf("create refused: %d %s", w.Code, w.Body.String())
	}
	var response struct {
		Session string `json:"session"`
		Mode    string `json:"mode"`
		Label   string `json:"label"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	defer func() {
		sessions_lock.Lock()
		if s := sessions[response.Session]; s != nil {
			delete(sessions, response.Session)
		}
		sessions_lock.Unlock()
	}()

	for name, value := range map[string]string{"mode": response.Mode, "label": response.Label} {
		for _, r := range value {
			if r < 32 || r == 127 {
				t.Errorf("%s kept a control character: %q", name, value)
				break
			}
		}
		if !utf8.ValidString(value) {
			t.Errorf("%s is not valid UTF-8: %q", name, value)
		}
	}
	if runes := []rune(response.Mode); len(runes) > 32 {
		t.Errorf("mode not capped: %d runes", len(runes))
	}
	if runes := []rune(response.Label); len(runes) > 64 {
		t.Errorf("label not capped: %d runes", len(runes))
	}
	// The é survived intact: rune truncation keeps it, a byte slice halved it.
	if !strings.HasSuffix(response.Label, "é") {
		t.Errorf("label lost its 64th rune to truncation: %q", response.Label)
	}
}

// TestHeartbeat pins the offer clock the match-list poll drives: a pilot's own
// poll refreshes their offer and nobody else's. A token holding no offer takes
// the cheap read-only path, and must still leave every clock alone.
func TestHeartbeat(t *testing.T) {
	stale := time.Now().Add(-2 * OFFER_GRACE)
	s := &session{identifier: "heartbeat-test", owner: "alpha-heartbeat", offered: stale}
	sessions_lock.Lock()
	sessions[s.identifier] = s
	sessions_lock.Unlock()
	defer func() {
		sessions_lock.Lock()
		delete(sessions, s.identifier)
		sessions_lock.Unlock()
	}()

	offered := func() time.Time {
		sessions_lock.RLock()
		defer sessions_lock.RUnlock()
		return s.offered
	}

	sessions_touch("bravo-heartbeat")
	if !offered().Equal(stale) {
		t.Error("another pilot's poll refreshed this offer")
	}

	sessions_touch("alpha-heartbeat")
	if !offered().After(stale) {
		t.Error("the owner's own poll did not refresh their offer")
	}

	// A joined match is no longer an offer, so its clock stops moving.
	sessions_lock.Lock()
	s.joined = true
	s.offered = stale
	sessions_lock.Unlock()
	sessions_touch("alpha-heartbeat")
	if !offered().Equal(stale) {
		t.Error("a joined match still tracks the offer heartbeat")
	}
}

// TestWithdrawBudget pins the withdrawal allowance. Withdrawing is
// unauthenticated like every other lobby write, so it carries its own per
// address budget — and spending it must leave match creation untouched.
func TestWithdrawBudget(t *testing.T) {
	withdraw := func() int {
		body, _ := json.Marshal(map[string]any{"pilot": "budget-pilot"})
		r := httptest.NewRequest("POST", "/withdraw", bytes.NewReader(body))
		r.RemoteAddr = "192.0.2.11:1"
		w := httptest.NewRecorder()
		lobby_withdraw(w, r)
		return w.Code
	}
	if code := withdraw(); code != 200 {
		t.Fatalf("first withdrawal refused: %d", code)
	}
	refused := 0
	for n := 0; n < 40; n++ {
		if withdraw() == 429 {
			refused++
		}
	}
	if refused == 0 {
		t.Fatal("no refusals across 41 withdrawals: the limiter is not engaged")
	}

	made, _ := json.Marshal(map[string]any{"game": "air", "mode": "furball", "label": "after the withdrawals"})
	r := httptest.NewRequest("POST", "/sessions", bytes.NewReader(made))
	r.RemoteAddr = "192.0.2.11:1"
	w := httptest.NewRecorder()
	lobby_sessions(w, r)
	if w.Code != 200 {
		t.Fatalf("match creation refused (%d) after the withdrawal flood: the budgets are shared", w.Code)
	}
}

// TestOfferPrivacy pins that the pilot token stays private: it is the
// credential for /withdraw and the lobby answers every origin. The listing
// reports only whether an offer belongs to the CALLER.
func TestOfferPrivacy(t *testing.T) {
	const alpha, bravo = "alpha-pilot-token", "bravo-pilot-token"

	made, _ := json.Marshal(map[string]any{"game": "air", "mode": "furball", "label": "alpha's offer", "pilot": alpha})
	r := httptest.NewRequest("POST", "/sessions", bytes.NewReader(made))
	r.RemoteAddr = "192.0.2.10:1"
	w := httptest.NewRecorder()
	lobby_sessions(w, r)
	if w.Code != 200 {
		t.Fatalf("match creation refused: %d", w.Code)
	}
	var created map[string]any
	if err := json.NewDecoder(w.Body).Decode(&created); err != nil {
		t.Fatalf("create reply: %v", err)
	}
	identifier := text(created, "session")
	if identifier == "" {
		t.Fatal("create returned no session identifier")
	}

	list := func(pilot string) []map[string]any {
		r := httptest.NewRequest("GET", "/sessions?game=air&pilot="+pilot, nil)
		w := httptest.NewRecorder()
		lobby_sessions(w, r)
		var reply map[string]any
		if err := json.NewDecoder(w.Body).Decode(&reply); err != nil {
			t.Fatalf("list: %v", err)
		}
		entries, _ := reply["sessions"].([]any)
		found := []map[string]any{}
		for _, e := range entries {
			if entry, ok := e.(map[string]any); ok {
				found = append(found, entry)
			}
		}
		if len(found) == 0 {
			t.Fatal("the match list came back empty: every assertion below would pass vacuously")
		}
		return found
	}

	mine := func(pilot string) bool {
		for _, entry := range list(pilot) {
			if text(entry, "session") == identifier {
				flag, _ := entry["mine"].(bool)
				return flag
			}
		}
		t.Fatalf("session %s is missing from the match list", identifier)
		return false
	}

	// The creator sees their own offer flagged. This is the positive control:
	// it proves the assertions below reach a real, matching session.
	if !mine(alpha) {
		t.Error("the creator's own offer is not flagged mine")
	}
	if mine(bravo) {
		t.Error("another pilot's offer is flagged mine")
	}
	if mine("") {
		t.Error("an anonymous poll flags an offer as mine")
	}

	// The token itself never rides the listing, under any key.
	for _, entry := range list(alpha) {
		if _, present := entry["owner"]; present {
			t.Error("the match list still carries an owner field")
		}
		for key, value := range entry {
			if word, ok := value.(string); ok && word == alpha {
				t.Errorf("the pilot token is published as %q", key)
			}
		}
	}
}

// TestRulesAreBounded — the advertised parameter subset was copied by value,
// so a creator could put a megabyte under `tod` (or ten thousand keys under
// `cheats`) and have the lobby re-serialise it into every GET /sessions body,
// for every caller, for the life of the match.
func TestRulesAreBounded(t *testing.T) {
	rules := sessions_rules(map[string]any{
		"missiles": true,
		"tod":      strings.Repeat("x", 5000),
		"cheats": map[string]any{
			"fuel":    true,
			"padding": strings.Repeat("y", 5000),
		},
		"clouds": map[string]any{"nested": strings.Repeat("z", 5000)},
	})
	if rules["missiles"] != true {
		t.Errorf("a plain flag was dropped: %#v", rules["missiles"])
	}
	if words, _ := rules["tod"].(string); len([]rune(words)) != 32 {
		t.Errorf("tod kept %d runes of a 5000-rune value", len([]rune(words)))
	}
	cheats, ok := rules["cheats"].(map[string]any)
	if !ok {
		t.Fatalf("cheats is %#v", rules["cheats"])
	}
	if cheats["fuel"] != true {
		t.Error("a known cheat was dropped")
	}
	if _, found := cheats["padding"]; found {
		t.Error("an unknown cheat key was republished")
	}
	if _, found := rules["clouds"]; found {
		t.Errorf("a nested map was republished under clouds: %#v", rules["clouds"])
	}
}

// TestGroundRuleAdvertised: a match created with air-to-ground open says so in
// the lobby, so a client lists it only to developers and a joiner's setup knows
// before it joins; a match without it advertises nothing.
func TestGroundRuleAdvertised(t *testing.T) {
	if rules := sessions_rules(map[string]any{"ground": true}); rules["ground"] != true {
		t.Errorf("ground was not advertised: %#v", rules)
	}
	if rules := sessions_rules(map[string]any{"missiles": true}); rules["ground"] != nil {
		t.Errorf("a match without ground advertised %#v", rules["ground"])
	}
	if rules := sessions_rules(map[string]any{"ground": map[string]any{"padding": strings.Repeat("y", 5000)}}); rules["ground"] != nil {
		t.Errorf("a nested map was republished under ground: %#v", rules["ground"])
	}
}

// TestChatCursorRejectsRubbish — Sscanf's error was discarded, so `since=abc`
// silently read as 0 and replayed the whole backlog on every poll.
func TestChatCursorRejectsRubbish(t *testing.T) {
	browses = map[string][]time.Time{}
	request := httptest.NewRequest("GET", "/chat?since=abc", nil)
	request.RemoteAddr = "198.51.100.60:1"
	recorder := httptest.NewRecorder()
	lobby_chat(recorder, request)
	if recorder.Code != http.StatusBadRequest {
		t.Errorf("a malformed cursor answered %d, want 400", recorder.Code)
	}

	// The control: an absent cursor is not malformed, it means "from the start".
	request = httptest.NewRequest("GET", "/chat", nil)
	request.RemoteAddr = "198.51.100.60:1"
	recorder = httptest.NewRecorder()
	lobby_chat(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Errorf("an absent cursor answered %d, want 200", recorder.Code)
	}
}

// TestChatSurvivesAForeignSequence — the reader asserted line["sequence"] to
// uint64 with no comma-ok, on a handler any anonymous caller can reach, so a
// line written by anything but chat_append would panic the goroutine.
func TestChatSurvivesAForeignSequence(t *testing.T) {
	browses = map[string][]time.Time{}
	chat_lock.Lock()
	previous := chat_lines
	chat_lines = []map[string]any{{"sequence": 1, "text": "written by something else"}}
	chat_lock.Unlock()
	t.Cleanup(func() {
		chat_lock.Lock()
		chat_lines = previous
		chat_lock.Unlock()
	})

	request := httptest.NewRequest("GET", "/chat", nil)
	request.RemoteAddr = "198.51.100.61:1"
	recorder := httptest.NewRecorder()
	lobby_chat(recorder, request) // panics before the fix
	if recorder.Code != http.StatusOK {
		t.Errorf("answered %d, want 200", recorder.Code)
	}
}

// slow is a game whose Create blocks until it is released, standing in for
// air's - which solves one trim per requested bot, from a count the request
// body chooses.
type slow struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (s *slow) Name() string     { return "slow" }
func (s *slow) Rate() (int, int) { return 20, 10 }
func (s *slow) Create(game.Session) (game.Instance, error) {
	s.once.Do(func() { close(s.entered) })
	<-s.release
	return &fake_instance{}, nil
}

// TestCreateStaysOutOfTheRegistryLock — sessions_lock was held across
// game.Create, and Create is reached by an unauthenticated POST, so every join,
// every lobby poll and every other session's tick goroutine stalled for as
// long as one creation ran.
func TestCreateStaysOutOfTheRegistryLock(t *testing.T) {
	g := &slow{entered: make(chan struct{}), release: make(chan struct{})}
	games_register(g)
	t.Cleanup(func() { delete(games, g.Name()) })

	created := make(chan *session, 1)
	go func() {
		s, err := sessions_make(g.Name(), "test", "Slow", 2, nil, false, offer{})
		if err != nil {
			t.Error(err)
		}
		created <- s
	}()
	<-g.entered

	polled := make(chan struct{})
	go func() { sessions_counts(); close(polled) }()
	select {
	case <-polled:
	case <-time.After(3 * time.Second):
		close(g.release)
		t.Fatal("a lobby poll blocked behind an in-flight game.Create")
	}

	close(g.release)
	s := <-created
	if s == nil {
		t.Fatal("no session created")
	}
	sessions_lock.Lock()
	delete(sessions, s.identifier)
	sessions_lock.Unlock()
}

// TestCapacityStaysInsideTheWireFormat — `limits players` was clamped only
// per session, so an operator setting it to 500 got slots the snapshot cannot
// name: the missile record has seven bits for the shooter.
func TestCapacityStaysInsideTheWireFormat(t *testing.T) {
	os.Setenv("MOCHI_LIMITS_PLAYERS", "500")
	t.Cleanup(func() { os.Unsetenv("MOCHI_LIMITS_PLAYERS") })

	s, err := sessions_create("echo", "test", "wide", 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		sessions_lock.Lock()
		delete(sessions, s.identifier)
		sessions_lock.Unlock()
	})
	if s.spec.Capacity != slots {
		t.Errorf("capacity %d, want the %d ceiling the protocol can address", s.spec.Capacity, slots)
	}
}

// quiet dials the transport and completes the QUIC handshake without making
// any request on the connection.
func quiet(t *testing.T) *quic.Conn {
	t.Helper()
	test_transport(t)
	background, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	connection, err := quic.DialAddr(background, fmt.Sprintf("127.0.0.1:%d", test_port), &tls.Config{InsecureSkipVerify: true, NextProtos: []string{"h3"}}, &quic.Config{EnableDatagrams: true})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	return connection
}

// TestIdleConnectionIsClosed: a connection that completes the handshake and
// never asks for /play held its budget slots for ever - the server's own
// keep-alives are acknowledged, so QUIC never idled it out, and nothing else
// closes a connection with no session on it.
func TestIdleConnectionIsClosed(t *testing.T) {
	before := connections.Load()
	connection := quiet(t)
	defer connection.CloseWithError(0, "")
	select {
	case <-connection.Context().Done():
	case <-time.After(transport_idle + 5*time.Second):
		t.Fatalf("a connection with no request was still open %v after the idle timeout", 5*time.Second)
	}
	for end := time.Now().Add(2 * time.Second); connections.Load() > before && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	if got := connections.Load(); got > before {
		t.Errorf("%d connections held after the idle one closed, want at most the %d before it", got, before)
	}
}

// TestLiveSessionOutlastsTheIdleTimeout is the control: the timer runs only
// while a connection holds no request stream, and a session's CONNECT stream
// is one, so a match lasting longer than the timeout keeps its connection.
func TestLiveSessionOutlastsTheIdleTimeout(t *testing.T) {
	p := dial(t)
	defer p.session.CloseWithError(0, "")
	time.Sleep(transport_idle + 500*time.Millisecond)
	select {
	case <-p.session.Context().Done():
		t.Fatal("the idle timeout closed a connection whose session was still live")
	default:
	}
}

// TestSilentRequestIsClosed: HTTP/3 stops its idle timer when a request stream
// starts and reads that request's HEADERS with no deadline, so one byte on a
// fresh stream - a HEADERS frame's type - held the connection and its budget
// slots for ever. A connection not upgraded by upgrade_deadline is closed.
func TestSilentRequestIsClosed(t *testing.T) {
	before := connections.Load()
	connection := quiet(t)
	defer connection.CloseWithError(0, "")
	background, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stream, err := connection.OpenStreamSync(background)
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	if _, err := stream.Write([]byte{0x01}); err != nil {
		t.Fatalf("write: %v", err)
	}
	select {
	case <-connection.Context().Done():
	case <-time.After(upgrade_deadline + 5*time.Second):
		t.Fatalf("a connection holding a request's first byte was still open %v past the upgrade deadline", 5*time.Second)
	}
	var closed *quic.ApplicationError
	if cause := context.Cause(connection.Context()); !errors.As(cause, &closed) || closed.ErrorMessage != "upgrade" {
		t.Errorf("closed by %v, want the upgrade deadline", cause)
	}
	for end := time.Now().Add(2 * time.Second); connections.Load() > before && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	if got := connections.Load(); got > before {
		t.Errorf("%d connections held after the silent one closed, want at most the %d before it", got, before)
	}
}

// TestUpgradeOutlastsTheDeadline is the control: a connection that completed
// its /play upgrade keeps it past upgrade_deadline.
func TestUpgradeOutlastsTheDeadline(t *testing.T) {
	s, err := sessions_create("echo", "test", "upgrade test", 4, nil)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	p := dial(t)
	defer p.session.CloseWithError(0, "")
	p.send(t, map[string]any{"kind": "join", "session": s.identifier, "name": "probe", "protocol": protocol})
	if welcome := p.receive(t); text(welcome, "kind") != "welcome" {
		t.Fatalf("expected welcome, got %v", welcome)
	}
	time.Sleep(upgrade_deadline + 500*time.Millisecond)
	select {
	case <-p.session.Context().Done():
		t.Fatalf("the upgrade deadline closed a connection whose session was live: %v", context.Cause(p.session.Context()))
	default:
	}
}

// raw upgrades a connection to /play as a client that keeps the connection when
// its session ends, as a hostile one does - webtransport-go's Dialer closes its
// own - and returns the connection with the session's CONNECT stream.
func raw(t *testing.T) (*quic.Conn, *http3.RequestStream) {
	t.Helper()
	test_transport(t)
	background, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	connection, err := quic.DialAddr(background, fmt.Sprintf("127.0.0.1:%d", test_port), &tls.Config{InsecureSkipVerify: true, NextProtos: []string{http3.NextProtoH3}}, &quic.Config{EnableDatagrams: true, EnableStreamResetPartialDelivery: true})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { connection.CloseWithError(0, "") })
	client := (&http3.Transport{EnableDatagrams: true}).NewClientConn(connection)
	request, err := client.OpenRequestStream(background)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	address, _ := url.Parse(fmt.Sprintf("https://127.0.0.1:%d/play", test_port))
	if err := request.SendRequestHeader(&http.Request{Method: http.MethodConnect, Proto: "webtransport-h3", Host: address.Host, URL: address, Header: http.Header{}}); err != nil {
		t.Fatalf("connect: %v", err)
	}
	response, err := request.ReadResponse()
	if err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("upgrade: %v, %v", response, err)
	}
	return connection, request
}

// TestEndedSessionClosesItsConnection: once its /play upgrade is done neither
// the upgrade deadline nor the idle timer can end a connection, and one byte on
// a stray stream stops the idle timer, so a connection outlived its session and
// held its budget slots for good. It is closed when its session ends, and not
// while the session is live.
func TestEndedSessionClosesItsConnection(t *testing.T) {
	s, err := sessions_create("echo", "test", "ended test", 4, nil)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	before := connections.Load()
	connection, request := raw(t)
	background, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stray, err := connection.OpenStreamSync(background)
	if err != nil {
		t.Fatalf("stray stream: %v", err)
	}
	if _, err := stray.Write([]byte{0x01}); err != nil {
		t.Fatalf("stray write: %v", err)
	}
	// The control stream as webtransport-go opens one: its type, then the
	// session it belongs to, the CONNECT stream's id.
	stream, err := connection.OpenStreamSync(background)
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	send := func(message map[string]any) {
		t.Helper()
		payload, err := encode(message)
		if err != nil {
			t.Fatalf("encode: %v", err)
		}
		frame := binary.BigEndian.AppendUint32(nil, uint32(len(payload)))
		if _, err := stream.Write(append(frame, payload...)); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	if _, err := stream.Write(quicvarint.Append(quicvarint.Append(nil, 0x41), uint64(request.StreamID()))); err != nil {
		t.Fatalf("stream header: %v", err)
	}
	send(map[string]any{"kind": "join", "session": s.identifier, "name": "probe", "protocol": protocol})
	header := make([]byte, 4)
	if _, err := io.ReadFull(stream, header); err != nil {
		t.Fatalf("read header: %v", err)
	}
	payload := make([]byte, binary.BigEndian.Uint32(header))
	if _, err := io.ReadFull(stream, payload); err != nil {
		t.Fatalf("read payload: %v", err)
	}
	if welcome, err := decode(payload); err != nil || text(welcome, "kind") != "welcome" {
		t.Fatalf("expected welcome, got %v, %v", welcome, err)
	}
	time.Sleep(transport_idle + 500*time.Millisecond)
	select {
	case <-connection.Context().Done():
		t.Fatalf("a connection whose session was live was closed: %v", context.Cause(connection.Context()))
	default:
	}
	send(map[string]any{"kind": "leave"})
	select {
	case <-connection.Context().Done():
	case <-time.After(5 * time.Second):
		t.Fatal("a connection holding a stray stream was still open 5 s after its session ended")
	}
	var closed *quic.ApplicationError
	if cause := context.Cause(connection.Context()); !errors.As(cause, &closed) || closed.ErrorMessage != "ended" {
		t.Errorf("closed by %v, want the session's end", cause)
	}
	for end := time.Now().Add(2 * time.Second); connections.Load() > before && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	if got := connections.Load(); got > before {
		t.Errorf("%d connections held after the session ended, want at most the %d before it", got, before)
	}
}

// sessions_client is one raw QUIC connection to the transport, on which a test
// upgrades as many /play sessions as it likes, as a browser may.
type sessions_client struct {
	connection *quic.Conn
	client     *http3.ClientConn
	address    *url.URL
}

func sessions_dial(t *testing.T) *sessions_client {
	t.Helper()
	test_transport(t)
	background, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	connection, err := quic.DialAddr(background, fmt.Sprintf("127.0.0.1:%d", test_port), &tls.Config{InsecureSkipVerify: true, NextProtos: []string{http3.NextProtoH3}}, &quic.Config{EnableDatagrams: true, EnableStreamResetPartialDelivery: true})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { connection.CloseWithError(0, "") })
	address, _ := url.Parse(fmt.Sprintf("https://127.0.0.1:%d/play", test_port))
	return &sessions_client{connection: connection, client: (&http3.Transport{EnableDatagrams: true}).NewClientConn(connection), address: address}
}

// request sends method to /play on the connection and returns the stream and
// the response's status.
func (c *sessions_client) request(t *testing.T, method string) (*http3.RequestStream, int) {
	t.Helper()
	background, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	request, err := c.client.OpenRequestStream(background)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	proto := ""
	if method == http.MethodConnect {
		proto = "webtransport-h3"
	}
	if err := request.SendRequestHeader(&http.Request{Method: method, Proto: proto, Host: c.address.Host, URL: c.address, Header: http.Header{}}); err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	response, err := request.ReadResponse()
	if err != nil {
		t.Fatalf("%s response: %v", method, err)
	}
	return request, response.StatusCode
}

// join opens the control stream of the session upgraded on request and joins
// match on it, returning the stream once welcomed.
func (c *sessions_client) join(t *testing.T, request *http3.RequestStream, match *session) *quic.Stream {
	t.Helper()
	background, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stream, err := c.connection.OpenStreamSync(background)
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	if _, err := stream.Write(quicvarint.Append(quicvarint.Append(nil, 0x41), uint64(request.StreamID()))); err != nil {
		t.Fatalf("stream header: %v", err)
	}
	sessions_frame(t, stream, map[string]any{"kind": "join", "session": match.identifier, "name": "probe", "protocol": protocol})
	stream.SetReadDeadline(time.Now().Add(5 * time.Second))
	header := make([]byte, 4)
	if _, err := io.ReadFull(stream, header); err != nil {
		t.Fatalf("read header: %v", err)
	}
	payload := make([]byte, binary.BigEndian.Uint32(header))
	if _, err := io.ReadFull(stream, payload); err != nil {
		t.Fatalf("read payload: %v", err)
	}
	if welcome, err := decode(payload); err != nil || text(welcome, "kind") != "welcome" {
		t.Fatalf("expected welcome, got %v, %v", welcome, err)
	}
	stream.SetReadDeadline(time.Time{})
	return stream
}

// sessions_frame writes message to stream as one control frame.
func sessions_frame(t *testing.T, stream *quic.Stream, message map[string]any) {
	t.Helper()
	payload, err := encode(message)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if _, err := stream.Write(append(binary.BigEndian.AppendUint32(nil, uint32(len(payload))), payload...)); err != nil {
		t.Fatalf("write: %v", err)
	}
}

// closed waits up to within for the connection to close, returning the message
// it was closed with, or false while it is still open.
func (c *sessions_client) closed(within time.Duration) (string, bool) {
	select {
	case <-c.connection.Context().Done():
	case <-time.After(within):
		return "", false
	}
	var closed *quic.ApplicationError
	if cause := context.Cause(c.connection.Context()); !errors.As(cause, &closed) {
		return fmt.Sprint(cause), true
	}
	return closed.ErrorMessage, true
}

// TestSecondSessionOutlivesTheFirst: a connection is closed a beat after its
// last session ends, and a session upgraded on it during that beat was cut off
// with "ended" as the beat ran out. A session's arrival calls the pending
// close off, and the connection still closes once that session has ended too.
// TestUpgradeIsCountedBeforeItRuns pins that the arrival is counted before the
// upgrade.
func TestSecondSessionOutlivesTheFirst(t *testing.T) {
	t.Setenv("MOCHI_LIMITS_PLAYS", "1000")
	s, err := sessions_create("echo", "test", "second session", 4, nil)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	c := sessions_dial(t)
	first, status := c.request(t, http.MethodConnect)
	if status != http.StatusOK {
		t.Fatalf("the first upgrade answered %d", status)
	}
	control := c.join(t, first, s)
	sessions_frame(t, control, map[string]any{"kind": "leave"})
	// The first session's close reaches the client as its CONNECT stream
	// ending, at the moment the server starts the beat before it closes the
	// connection.
	first.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.Copy(io.Discard, first); errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal("the first session had not ended 5 s after it left")
	}
	second, status := c.request(t, http.MethodConnect)
	if status != http.StatusOK {
		t.Fatalf("the second upgrade answered %d", status)
	}
	control = c.join(t, second, s)
	if message, closed := c.closed(4 * teardown_grace); closed {
		t.Fatalf("the connection closed with %q while its second session was live", message)
	}
	sessions_frame(t, control, map[string]any{"kind": "leave"})
	if message, closed := c.closed(5 * time.Second); !closed || message != "ended" {
		t.Errorf("after the second session ended the connection closed %v with %q, want it closed with ended", closed, message)
	}
}

// TestFailedUpgradeIsUncounted: a /play request on a connection is counted from
// before its upgrade, so one whose upgrade fails is uncounted again, or the
// connection outlives its last session.
func TestFailedUpgradeIsUncounted(t *testing.T) {
	t.Setenv("MOCHI_LIMITS_PLAYS", "1000")
	s, err := sessions_create("echo", "test", "failed upgrade", 4, nil)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	c := sessions_dial(t)
	first, status := c.request(t, http.MethodConnect)
	if status != http.StatusOK {
		t.Fatalf("the upgrade answered %d", status)
	}
	control := c.join(t, first, s)
	if _, status := c.request(t, http.MethodGet); status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable {
		t.Fatalf("the request that cannot upgrade was refused before it tried, with %d", status)
	}
	sessions_frame(t, control, map[string]any{"kind": "leave"})
	// The idle timer would close the connection too, but not with "ended".
	if message, closed := c.closed(5 * time.Second); !closed || message != "ended" {
		t.Errorf("after its session ended the connection closed %v with %q, want it closed with ended", closed, message)
	}
}

// play_upgrader stands in for the WebTransport server behind the /play
// handler: it notes how many sessions the connection had counted when each
// upgrade began, and fails the upgrade.
type play_upgrader struct {
	state   *upgrade
	counted []int
}

func (p *play_upgrader) Upgrade(http.ResponseWriter, *http.Request) (*webtransport.Session, error) {
	p.state.lock.Lock()
	p.counted = append(p.counted, p.state.sessions)
	p.state.lock.Unlock()
	return nil, errors.New("stand-in")
}

// play_serve sends one /play request on a connection holding state through
// the handler, upgrading with server, and returns the response's status.
func play_serve(t *testing.T, server *play_upgrader) int {
	t.Helper()
	t.Setenv("MOCHI_LIMITS_PLAYS", "1000")
	request := httptest.NewRequest(http.MethodGet, "/play", nil)
	request = request.WithContext(context.WithValue(request.Context(), upgraded{}, server.state))
	response := httptest.NewRecorder()
	transport_play(server)(response, request)
	return response.Code
}

// TestClosingConnectionRefusesAnUpgrade: once a connection's close is decided
// no session is counted on it, as it would be cut off at once, and the
// request is answered 503 without an upgrade being tried.
func TestClosingConnectionRefusesAnUpgrade(t *testing.T) {
	server := &play_upgrader{state: &upgrade{closing: true}}
	if status := play_serve(t, server); status != http.StatusServiceUnavailable {
		t.Errorf("a /play request on a closing connection answered %d, want 503", status)
	}
	if len(server.counted) != 0 {
		t.Errorf("a closing connection tried %d upgrades, want none", len(server.counted))
	}
	if server.state.sessions != 0 || server.state.arrivals != 0 {
		t.Errorf("a closing connection counted %d sessions and %d arrivals, want none", server.state.sessions, server.state.arrivals)
	}
}

// TestUpgradeIsCountedBeforeItRuns: a session is counted before its upgrade
// begins, so a close pending from the connection's last session is called off
// even by an upgrade that outlasts teardown_grace; counted after it, the
// session was cut off with "ended" as the beat ran out. A local upgrade ends
// well inside the beat, which is why TestSecondSessionOutlivesTheFirst cannot
// see the order. The failed upgrade is then uncounted.
func TestUpgradeIsCountedBeforeItRuns(t *testing.T) {
	server := &play_upgrader{state: &upgrade{}}
	play_serve(t, server)
	if len(server.counted) != 1 || server.counted[0] != 1 {
		t.Fatalf("the upgrades began with %v sessions counted, want one upgrade with its own session counted", server.counted)
	}
	if server.state.sessions != 0 || server.state.arrivals != 1 {
		t.Errorf("after the failed upgrade the connection counts %d sessions and %d arrivals, want 0 and 1", server.state.sessions, server.state.arrivals)
	}
}

// TestHostsUnderOneWarnsOnce: [limits] hosts is read for every connection,
// lobby read and presence touch, and a value under one was warned of at each.
// It is warned of once, and read as the default every time.
func TestHostsUnderOneWarnsOnce(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	hosts_warning = sync.Once{} // TestLobbyBudgetsFollowHosts has spent it
	t.Setenv("MOCHI_LIMITS_HOSTS", "0")
	for range 2 {
		if hosts := transport_hosts(); hosts != HOST_CONNECTIONS_MAXIMUM {
			t.Errorf("[limits] hosts = 0 read as %d, want the default %d", hosts, HOST_CONNECTIONS_MAXIMUM)
		}
	}
	if count := strings.Count(logged.String(), "limits.hosts"); count != 1 {
		t.Errorf("two reads of [limits] hosts = 0 warned %d times, want once: %q", count, logged.String())
	}
}

// deaf is a client socket that sends but never hears an answer: a handshake
// from it never completes, as one from a forged source address never does. It
// reads and discards every packet, so deadlines and Close still end a read. It
// holds the socket as a bare net.PacketConn: a *net.UDPConn embedded here would
// promote ReadMsgUDP and SyscallConn, quic-go would read through those, and the
// handshake would complete without ReadFrom ever being called.
type deaf struct {
	net.PacketConn
}

func (d deaf) ReadFrom(b []byte) (int, net.Addr, error) {
	for {
		if _, _, err := d.PacketConn.ReadFrom(b); err != nil {
			return 0, nil, err
		}
	}
}

// TestUnprovenAddressTakesNoBudget: an early listener handed a connection over
// as soon as the client's first flight was read, so the budgets were charged to
// a source address nobody had proved - one forged datagram took a slot from
// the address it named, and held it until the handshake gave up.
func TestUnprovenAddressTakesNoBudget(t *testing.T) {
	test_transport(t)
	// An address of its own on the loopback network, so the slot read below can
	// only be this client's: every other test dials from 127.0.0.1, and one of
	// their connections arriving late would otherwise read as a hold.
	source := net.IPv4(127, 0, 9, 1)
	socket, err := net.ListenUDP("udp", &net.UDPAddr{IP: source})
	if err != nil {
		t.Fatal(err)
	}
	client := &quic.Transport{Conn: deaf{socket}}
	defer client.Close()
	held := func() int {
		hosts_lock.Lock()
		defer hosts_lock.Unlock()
		return hosts[origin(socket.LocalAddr().String())]
	}
	background, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
	defer cancel()
	go client.Dial(background, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: test_port}, &tls.Config{InsecureSkipVerify: true, NextProtos: []string{"h3"}}, &quic.Config{EnableDatagrams: true})
	most := 0
	for end := time.Now().Add(600 * time.Millisecond); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		most = max(most, held())
	}
	if most > 0 {
		t.Errorf("a handshake that never completed took a connection slot for %s (%d held)", source, most)
	}
}

// TestRetryPastTheUnprovenRate: past UNVALIDATED_SECOND attempts in a second,
// each new one is asked to prove its address with a Retry before anything is
// held for it.
func TestRetryPastTheUnprovenRate(t *testing.T) {
	unvalidated.Lock()
	unvalidated.window, unvalidated.count = time.Time{}, 0
	unvalidated.Unlock()
	asked := 0
	for range UNVALIDATED_SECOND + 10 {
		if transport_verify(nil) {
			asked++
		}
	}
	if asked != 10 {
		t.Errorf("%d of %d attempts in one second were asked for a Retry, want the 10 past %d", asked, UNVALIDATED_SECOND+10, UNVALIDATED_SECOND)
	}
}

// TestOffersPerAddress: one offer per pilot bounded nothing, since the pilot
// token is the caller's own choice - a fresh token with each create kept fifty
// offers alive from one address, and two addresses filled the session table.
func TestOffersPerAddress(t *testing.T) {
	creates = map[string][]time.Time{}
	pilots := []string{}
	t.Cleanup(func() {
		creates = map[string][]time.Time{}
		for _, pilot := range pilots {
			sessions_withdraw(pilot)
		}
	})
	create := func(address string, pilot string) (int, string) {
		pilots = append(pilots, pilot)
		body, _ := json.Marshal(map[string]any{"game": "echo", "mode": "test", "label": "offer cap", "pilot": pilot})
		r := httptest.NewRequest("POST", "/sessions", bytes.NewReader(body))
		r.RemoteAddr = address
		w := httptest.NewRecorder()
		lobby_sessions(w, r)
		var answer map[string]any
		json.Unmarshal(w.Body.Bytes(), &answer)
		refusal, _ := answer["error"].(string)
		return w.Code, refusal
	}
	for n := range OFFERS_MAXIMUM {
		if code, refusal := create("198.51.100.20:1", fmt.Sprintf("offer-cap-%d", n)); code != 200 {
			t.Fatalf("offer %d refused inside the cap of %d: %d %s", n+1, OFFERS_MAXIMUM, code, refusal)
		}
	}
	if code, refusal := create("198.51.100.20:2", "offer-cap-fresh"); code != 400 || refusal != "offers" {
		t.Errorf("an offer past the address's %d under a fresh token answered %d %q, want 400 offers", OFFERS_MAXIMUM, code, refusal)
	}
	if code, refusal := create("198.51.100.20:3", "offer-cap-0"); code != 200 {
		t.Errorf("a pilot replacing their own offer at the cap was refused: %d %s", code, refusal)
	}
	if code, refusal := create("198.51.100.21:1", "offer-cap-other"); code != 200 {
		t.Errorf("another address was refused because the first held its offers: %d %s", code, refusal)
	}
}

// TestOffersPerSite: the offer cap counted a /64, so 34 /64s of one /48 held
// every session the server has, each offer kept alive by a heartbeat. A /48
// holds SITE_HOUSEHOLDS times what one address may.
func TestOffersPerSite(t *testing.T) {
	creates = map[string][]time.Time{}
	pilots := []string{}
	t.Cleanup(func() {
		creates = map[string][]time.Time{}
		for _, pilot := range pilots {
			sessions_withdraw(pilot)
		}
	})
	create := func(address string, pilot string) (int, string) {
		pilots = append(pilots, pilot)
		body, _ := json.Marshal(map[string]any{"game": "echo", "mode": "test", "label": "site cap", "pilot": pilot})
		r := httptest.NewRequest("POST", "/sessions", bytes.NewReader(body))
		r.RemoteAddr = address
		w := httptest.NewRecorder()
		lobby_sessions(w, r)
		var answer map[string]any
		json.Unmarshal(w.Body.Bytes(), &answer)
		refusal, _ := answer["error"].(string)
		return w.Code, refusal
	}
	for n := range SITE_HOUSEHOLDS * OFFERS_MAXIMUM {
		if code, refusal := create(fmt.Sprintf("[2001:db8:10:%x::1]:1", n+1), fmt.Sprintf("site-cap-%d", n)); code != 200 {
			t.Fatalf("offer %d refused inside the /48's cap of %d: %d %s", n+1, SITE_HOUSEHOLDS*OFFERS_MAXIMUM, code, refusal)
		}
	}
	if code, refusal := create("[2001:db8:10:ffff::1]:1", "site-cap-fresh"); code != 400 || refusal != "offers" {
		t.Errorf("an offer from a fresh /64 past the /48's %d answered %d %q, want 400 offers", SITE_HOUSEHOLDS*OFFERS_MAXIMUM, code, refusal)
	}
	if code, refusal := create("[2001:db8:10:1::2]:1", "site-cap-0"); code != 200 {
		t.Errorf("a pilot replacing their own offer at the /48's cap was refused: %d %s", code, refusal)
	}
	if code, refusal := create("[2001:db8:11:1::1]:1", "site-cap-other"); code != 200 {
		t.Errorf("another /48 was refused because the first held its offers: %d %s", code, refusal)
	}
}

// TestEmptyMatchesCountAsOffers: joined latches on the first connection, the
// creator's own included, so a match created, flown and left stopped counting
// against its address and lived until the idle sweep - one more for each create,
// join and leave. The cap counts every match of the address with nobody in it.
func TestEmptyMatchesCountAsOffers(t *testing.T) {
	const address = "198.51.100.30"
	cases := []*session{
		{identifier: "empty-offer", creator: address, owner: "a", created: time.Now()},
		{identifier: "empty-left", creator: address, owner: "b", joined: true, created: time.Now()},
		{identifier: "empty-flying", creator: address, owner: "c", joined: true, connected: 1, created: time.Now()},
		{identifier: "empty-withdrawn", creator: address, owner: "d", joined: true, withdrawn: true, created: time.Now()},
		{identifier: "empty-own", creator: address, owner: "e", joined: true, created: time.Now()},
		{identifier: "empty-other", creator: "198.51.100.31", owner: "f", joined: true, created: time.Now()},
	}
	sessions_lock.Lock()
	for _, s := range cases {
		sessions[s.identifier] = s
	}
	sessions_lock.Unlock()
	t.Cleanup(func() {
		sessions_lock.Lock()
		for _, s := range cases {
			delete(sessions, s.identifier)
		}
		sessions_lock.Unlock()
	})
	sessions_lock.RLock()
	held := sessions_offered(offer{creator: address, pilot: "e"})
	sessions_lock.RUnlock()
	if held != 2 {
		t.Errorf("%d matches counted against the address, want the unjoined offer and the match its creator left", held)
	}
}
