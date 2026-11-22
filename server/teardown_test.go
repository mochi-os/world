// Mochi world: slow-connection teardown and sequence rollover (Codex follow-up)
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package main

import (
	"context"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"world/game"

	"github.com/quic-go/webtransport-go"
)

// stall_stream is a wire_stream whose Write blocks (a peer that has stopped
// reading its stream, flow-controlled) until CancelWrite aborts it.
type stall_stream struct {
	unblock   chan struct{}
	mu        sync.Mutex
	cancelled bool
	writes    int
}

func (s *stall_stream) Read([]byte) (int, error) { <-s.unblock; return 0, errors.New("closed") }
func (s *stall_stream) Write(p []byte) (int, error) {
	s.mu.Lock()
	s.writes++
	s.mu.Unlock()
	<-s.unblock // block like flow control until CancelWrite/Close releases us
	return 0, errors.New("write aborted")
}
func (s *stall_stream) SetReadDeadline(time.Time) error  { return nil } // this fake's Read blocks on unblock, not on time
func (s *stall_stream) SetWriteDeadline(time.Time) error { return nil } // deadline irrelevant: CancelWrite is the unblock under test
func (s *stall_stream) CancelWrite(webtransport.StreamErrorCode) {
	s.mu.Lock()
	if !s.cancelled {
		s.cancelled = true
		close(s.unblock)
	}
	s.mu.Unlock()
}
func (s *stall_stream) Close() error { s.CancelWrite(0); return nil }

type record_session struct {
	closed chan struct{}
	once   sync.Once
}

func (r *record_session) SendDatagram([]byte) error { return nil }
func (r *record_session) ReceiveDatagram(context.Context) ([]byte, error) {
	<-r.closed
	return nil, errors.New("closed")
}
func (r *record_session) CloseWithError(webtransport.SessionErrorCode, string) error {
	r.once.Do(func() { close(r.closed) })
	return nil
}

// TestSlowWriterTeardown: a writer blocked in send() on an unreadable stream
// must tear the session down promptly when the connection is classified slow —
// not strand the goroutine and QUIC session while keepalives hold it open.
func TestSlowWriterTeardown(t *testing.T) {
	stream := &stall_stream{unblock: make(chan struct{})}
	session := &record_session{closed: make(chan struct{})}
	l := &wire{session: session, stream: stream, outbound: make(chan []byte, 256), closed: make(chan struct{})}

	done := make(chan struct{})
	go func() { l.writer(); close(done) }()

	l.outbound <- []byte("x")         // one payload: the writer picks it up and blocks in Write
	time.Sleep(50 * time.Millisecond) // let it reach the (blocked) send
	l.close("slow")                   // classify the connection slow — must abort, not drain

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("writer did not tear down within 2s of close(slow) — stranded on flow control")
	}
	select {
	case <-session.closed:
	default:
		t.Fatal("session was not closed on teardown")
	}
}

// jam_session is a wire_session whose SendDatagram blocks, as quic-go's does
// once 32 datagrams wait for a peer that has stopped acknowledging.
type jam_session struct {
	record_session
	release chan struct{}
	sent    atomic.Int32
}

func (j *jam_session) SendDatagram([]byte) error {
	j.sent.Add(1)
	<-j.release
	return nil
}

// TestBlockedDatagramSparesTheTick: snapshots went out with SendDatagram on the
// session's tick goroutine, so one peer that stopped acknowledging parked the
// tick - the whole match, for everyone - until its connection died. The tick
// must go on, and the jammed link must be closed as slow.
func TestBlockedDatagramSparesTheTick(t *testing.T) {
	saved := datagram_patience
	datagram_patience = 100 * time.Millisecond
	t.Cleanup(func() { datagram_patience = saved })
	session := &jam_session{record_session: record_session{closed: make(chan struct{})}, release: make(chan struct{})}
	t.Cleanup(func() { close(session.release) })
	l := &wire{session: session, stream: &stall_stream{unblock: make(chan struct{})}, datagram: make(chan []byte, datagram_depth), closed: make(chan struct{})}
	go l.sender()
	s := bare_session(&fake_instance{}, 4)
	s.players[0] = &player{Player: game.Player{Slot: 0}, link: l}

	ticked := make(chan struct{})
	go func() {
		for end := time.Now().Add(300 * time.Millisecond); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			session_snapshot(s)
		}
		close(ticked)
	}()
	select {
	case <-ticked:
	case <-time.After(2 * time.Second):
		t.Fatal("the tick parked on a datagram the peer will never take")
	}
	if session.sent.Load() != 1 {
		t.Errorf("%d datagrams reached the session, want the one the sender is stuck in", session.sent.Load())
	}
	if l.reason != "slow" {
		t.Errorf("a link jammed for the whole run closed as %q, want slow", l.reason)
	}
}

// TestRoamOutlastsThePatience: a device moving between networks stops
// acknowledging for a few seconds, and its datagrams jam for as long. A three
// second patience dropped it while the liveness sweep would still have kept
// it; a link jammed past the liveness window is still closed as slow.
func TestRoamOutlastsThePatience(t *testing.T) {
	jammed := func(since time.Duration) *wire {
		l := &wire{session: &record_session{closed: make(chan struct{})}, stream: &stall_stream{unblock: make(chan struct{})}, datagram: make(chan []byte, datagram_depth), closed: make(chan struct{})}
		for range datagram_depth {
			l.datagram <- []byte("waiting")
		}
		l.jammed.Store(time.Now().Add(-since).UnixNano())
		l.write([]byte("newest"), false)
		return l
	}
	select {
	case <-jammed(4 * time.Second).closed:
		t.Error("a link jammed through a four-second roam was closed")
	default:
	}
	l := jammed(liveness + time.Second)
	select {
	case <-l.closed:
		if l.reason != "slow" {
			t.Errorf("a link jammed past the liveness window closed as %q, want slow", l.reason)
		}
	default:
		t.Error("a link jammed past the liveness window was left open")
	}
}

// roam_stream is a wire_stream whose peer is away for roam: a write is taken
// once the peer is back, or fails at its deadline if that comes first.
type roam_stream struct {
	stall_stream
	roam     time.Duration
	deadline time.Time
}

func (r *roam_stream) SetWriteDeadline(deadline time.Time) error {
	r.deadline = deadline
	return nil
}

func (r *roam_stream) Write(p []byte) (int, error) {
	if r.deadline.IsZero() || time.Until(r.deadline) >= r.roam {
		return len(p), nil
	}
	return 0, os.ErrDeadlineExceeded
}

// TestRoamOutlastsTheSendDeadline: a busy match queues reliable events through
// a roam as well as datagrams, and a five-second write deadline cut the link
// the liveness window was forgiving. A write the peer takes inside the window
// goes through; one it takes only past the window fails.
func TestRoamOutlastsTheSendDeadline(t *testing.T) {
	roamed := func(roam time.Duration) error {
		l := &wire{stream: &roam_stream{stall_stream: stall_stream{unblock: make(chan struct{})}, roam: roam}}
		return l.send([]byte("event"))
	}
	if err := roamed(liveness - time.Second); err != nil {
		t.Errorf("a write through a roam inside the liveness window failed: %v", err)
	}
	if err := roamed(liveness + time.Second); err == nil {
		t.Error("a write the peer takes only past the liveness window went through")
	}
}

// roam_reader holds a frame whose first byte arrives at once and whose rest
// arrives after a roam, and only to a reader whose deadline outlasts it.
type roam_reader struct {
	stall_stream
	roam     time.Duration
	deadline time.Time
	data     []byte
	read     int
}

func (r *roam_reader) SetReadDeadline(deadline time.Time) error {
	r.deadline = deadline
	return nil
}

func (r *roam_reader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		<-r.unblock
		return 0, errors.New("closed")
	}
	if r.read > 0 && !r.deadline.IsZero() && time.Until(r.deadline) < r.roam {
		return 0, os.ErrDeadlineExceeded
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	r.read += n
	return n, nil
}

// TestRoamOutlastsTheFrameDeadline: a roam that lands inside a frame the client
// is sending holds the frame's remaining packets until the device is back, and
// a ten-second read deadline cut the link the liveness window was forgiving.
func TestRoamOutlastsTheFrameDeadline(t *testing.T) {
	roamed := func(roam time.Duration) (bool, string) {
		stream := &roam_reader{stall_stream: stall_stream{unblock: make(chan struct{})}, roam: roam,
			data: append([]byte{0, 0, 0, 5}, "event"...)}
		defer stream.Close()
		l := &wire{stream: stream, inbound: make(chan []byte, 1), closed: make(chan struct{})}
		go l.streams()
		select {
		case <-l.inbound:
			return true, ""
		case <-l.closed:
			return false, l.reason
		case <-time.After(5 * time.Second):
			t.Fatal("the reader neither took the frame nor closed")
			return false, ""
		}
	}
	if taken, reason := roamed(liveness - time.Second); !taken {
		t.Errorf("a frame finished through a roam inside the liveness window was refused: %s", reason)
	}
	if taken, _ := roamed(liveness + time.Second); taken {
		t.Error("a frame finished only past the liveness window was taken")
	}
}

// TestSequenceWrap: the input-sequence comparison stays correct across the
// uint32 rollover a multi-year session reaches (serial-number arithmetic).
func TestSequenceWrap(t *testing.T) {
	cases := []struct {
		a, b uint32
		want bool
	}{
		{100, 50, true},
		{50, 100, false},
		{5, 5, false},
		{1, 0xFFFFFFFF, true},  // just past wrap is newer than just before it
		{0xFFFFFFFF, 1, false}, // and not the other way round
		{0, 0xFFFFFFF0, true},
	}
	for _, c := range cases {
		if got := after(c.a, c.b); got != c.want {
			t.Fatalf("after(%d, %d) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}
