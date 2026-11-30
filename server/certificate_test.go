// Mochi world: Certificate tests
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"log"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// certificate_write creates a self-signed pair with the given serial.
func certificate_write(t *testing.T, certificate string, key string, serial int64) {
	t.Helper()
	certificate_lifetime(t, certificate, key, serial, time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
}

// certificate_lifetime creates a self-signed pair with the given serial, valid
// from before until after.
func certificate_lifetime(t *testing.T, certificate string, key string, serial int64, before time.Time, after time.Time) {
	t.Helper()
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("key: %v", err)
	}
	template := x509.Certificate{
		SerialNumber: big.NewInt(serial),
		Subject:      pkix.Name{CommonName: "test"},
		NotBefore:    before,
		NotAfter:     after,
	}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &private.PublicKey, private)
	if err != nil {
		t.Fatalf("certificate: %v", err)
	}
	marshalled, err := x509.MarshalECPrivateKey(private)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(certificate, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := os.WriteFile(key, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: marshalled}), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
}

// certificate_serial reads the served leaf's serial number.
func certificate_serial(t *testing.T, pair *tls.Certificate) int64 {
	t.Helper()
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return leaf.SerialNumber.Int64()
}

// certificate_kept_state puts back, when t ends, the [tls] settings, the
// pair loaded and what its reloads were told, and the checks.
func certificate_kept_state(t *testing.T) {
	t.Helper()
	held_file, held_key, held_check, held_secret := certificate_file, key_file, certificate_check, certificate_secret
	held_pair, held_time, held_refused, held_expiry := operator, operator_time, operator_refused, operator_expiry
	held_judged, held_clock := operator_judged, certificate_clock
	t.Cleanup(func() {
		certificate_file, key_file, certificate_check, certificate_secret = held_file, held_key, held_check, held_secret
		operator, operator_time, operator_refused, operator_expiry = held_pair, held_time, held_refused, held_expiry
		operator_judged, certificate_clock = held_judged, held_clock
	})
	operator, operator_time, operator_refused, operator_expiry = nil, time.Time{}, nil, 0
	operator_judged = time.Time{}
}

// TestCertificateRefusedRejudged: a refused reload was judged again only when
// either file's size or modification time changed, which none of the
// remedies a refusal names does, so a pair whose owner or permissions were
// put right was never loaded until the server restarted. The files are
// judged again once certificate_rejudge has passed, as well as on a change,
// and a refusal judged again unchanged is not warned of again.
func TestCertificateRefusedRejudged(t *testing.T) {
	directory := t.TempDir()
	certificate := filepath.Join(directory, "certificate.pem")
	key := filepath.Join(directory, "key.pem")
	certificate_kept_state(t)
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	now := time.Now()
	certificate_clock = func() time.Time { return now }
	checked, refusing := 0, false
	judging := func(string, bool) error {
		checked++
		if refusing {
			return errors.New("refused: owned by another account")
		}
		return nil
	}
	certificate_check, certificate_secret = judging, judging
	certificate_file, key_file = certificate, key
	served := func(serial int64) {
		t.Helper()
		pair, err := certificate_get(nil)
		if err != nil || certificate_serial(t, pair) != serial {
			t.Fatalf("serves %v (%v), want serial %d", pair, err, serial)
		}
	}
	certificate_write(t, certificate, key, 1)
	served(1)
	certificate_write(t, certificate, key, 2)
	stamp := time.Now().Add(time.Hour)
	if err := os.Chtimes(certificate, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	refusing, checked = true, 0
	logged.Reset()
	served(1)
	now = now.Add(certificate_rejudge - time.Second)
	served(1)
	if checked != 1 {
		t.Errorf("judged %d times before the interval passed, want once", checked)
	}
	now = now.Add(2 * time.Second)
	checked = 0
	served(1)
	served(1)
	if checked != 1 || strings.Count(logged.String(), "WARN certificate: reload ") != 1 {
		t.Errorf("once the interval passed, judged %d times and logged %q; want judged once more and warned of once in all", checked, logged.String())
	}
	// Judged again with the files unchanged but refused for another reason,
	// which the operator has not seen.
	reason := "refused: another account may read it"
	certificate_check = func(string, bool) error {
		checked++
		return errors.New(reason)
	}
	logged.Reset()
	now = now.Add(certificate_rejudge)
	served(1)
	if strings.Count(logged.String(), "WARN certificate: reload ") != 1 || !strings.Contains(logged.String(), reason) {
		t.Errorf("refused for another reason, logged %q; want it warned of once", logged.String())
	}
	// The owner is put right, which changes neither file's stamp.
	certificate_check = judging
	refusing = false
	now = now.Add(certificate_rejudge)
	served(2)
}

// TestCertificateReload: file mode serves the [tls] pair and picks up an
// in-place rotation (new mtime) without a restart — the mechanism that lets
// an external ACME renewal apply live.
func TestCertificateReload(t *testing.T) {
	directory := t.TempDir()
	certificate := filepath.Join(directory, "certificate.pem")
	key := filepath.Join(directory, "key.pem")
	certificate_write(t, certificate, key, 1)

	// The reload, not the checks, which TestCertificateChecked runs: wine
	// lets every account read a temporary file.
	certificate_kept_state(t)
	certificate_check = func(string, bool) error { return nil }
	certificate_secret = certificate_check
	certificate_file, key_file = certificate, key

	pair, err := certificate_get(nil)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if serial := certificate_serial(t, pair); serial != 1 {
		t.Fatalf("serial %d, want 1", serial)
	}

	certificate_write(t, certificate, key, 2)
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(certificate, future, future); err != nil {
		t.Fatalf("chtimes: %v", err)
	}
	pair, err = certificate_get(nil)
	if err != nil {
		t.Fatalf("get after rotation: %v", err)
	}
	if serial := certificate_serial(t, pair); serial != 2 {
		t.Fatalf("serial %d after rotation, want 2", serial)
	}
}

// TestCertificateChecked: the [tls] certificate and key were read wherever
// they were, and the Windows installer's template named ProgramData\Mochi,
// where any local account may create a file while it is missing. Each is now
// put to the check world.conf at the installer's path gets before it is
// read, and the key to the stricter one that also refuses a key another
// account may read, at the first load and at each reload: a refused one stops
// the start, and a reload refused keeps the pair being served, the files
// judged again once either changes. One file holding both holds the key, and
// is judged as the key, once.
func TestCertificateChecked(t *testing.T) {
	directory := t.TempDir()
	certificate := filepath.Join(directory, "certificate.pem")
	key := filepath.Join(directory, "key.pem")
	certificate_write(t, certificate, key, 1)
	certificate_kept_state(t)
	t.Cleanup(func() {
		os.Unsetenv("MOCHI_TLS_CERTIFICATE")
		os.Unsetenv("MOCHI_TLS_KEY")
	})
	os.Setenv("MOCHI_TLS_CERTIFICATE", certificate)
	os.Setenv("MOCHI_TLS_KEY", key)
	checked := []string{}
	refused := map[string]bool{}
	refusal := errors.New("refused: planted")
	// A reload while the server runs moves nothing another account planted,
	// only refuses it; the start may move it out.
	reloads := map[bool]int{}
	judging := func(kind string) func(string, bool) error {
		return func(path string, running bool) error {
			checked = append(checked, kind+" "+path)
			reloads[running]++
			if refused[path] {
				return refusal
			}
			return nil
		}
	}
	certificate_check, certificate_secret = judging("check"), judging("secret")

	refused[key] = true
	operator, operator_time = nil, time.Time{}
	if err := certificate_start(); !errors.Is(err, refusal) {
		t.Errorf("a refused key: %v, want the refusal", err)
	}
	if len(checked) != 2 || checked[0] != "check "+certificate || checked[1] != "secret "+key {
		t.Errorf("checked %q, want the certificate, then the key as a secret", checked)
	}
	if reloads[true] != 0 {
		t.Errorf("the first load was judged as a reload %d times", reloads[true])
	}

	refused[key], checked = false, nil
	operator, operator_time = nil, time.Time{}
	if err := certificate_start(); err != nil {
		t.Fatalf("an accepted pair: %v", err)
	}
	certificate_write(t, certificate, key, 2)
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(certificate, future, future); err != nil {
		t.Fatal(err)
	}
	refused[certificate], checked = true, nil
	clear(reloads)
	pair, err := certificate_get(nil)
	if err != nil {
		t.Fatal(err)
	}
	if serial := certificate_serial(t, pair); serial != 1 || len(checked) == 0 {
		t.Errorf("a reload the check refused serves serial %d, checked %q; want serial 1 kept", serial, checked)
	}
	if reloads[false] != 0 || reloads[true] == 0 {
		t.Errorf("a reload was judged as a start: %v", reloads)
	}
	checked = nil
	if pair, err = certificate_get(nil); err != nil || certificate_serial(t, pair) != 1 || len(checked) != 0 {
		t.Errorf("a handshake with the files as they were refused: %v, checked %q; want serial 1 kept, nothing judged again", err, checked)
	}
	refused[certificate], refused[key], checked = false, true, nil
	later := future.Add(time.Hour)
	if err := os.Chtimes(key, later, later); err != nil {
		t.Fatal(err)
	}
	pair, err = certificate_get(nil)
	if err != nil {
		t.Fatal(err)
	}
	if serial := certificate_serial(t, pair); serial != 1 || !slices.Contains(checked, "secret "+key) {
		t.Errorf("a reload whose key was refused serves serial %d, checked %q; want serial 1 kept", serial, checked)
	}
	refused[key] = false

	combined := filepath.Join(directory, "combined.pem")
	certificate_write(t, combined+".certificate", combined+".key", 3)
	parts := []byte{}
	for _, part := range []string{combined + ".certificate", combined + ".key"} {
		content, err := os.ReadFile(part)
		if err != nil {
			t.Fatal(err)
		}
		parts = append(parts, content...)
	}
	if err := os.WriteFile(combined, parts, 0o600); err != nil {
		t.Fatal(err)
	}
	os.Setenv("MOCHI_TLS_CERTIFICATE", combined)
	os.Setenv("MOCHI_TLS_KEY", combined)
	checked = nil
	operator, operator_time = nil, time.Time{}
	if err := certificate_start(); err != nil {
		t.Fatalf("a combined file: %v", err)
	}
	if len(checked) != 1 || checked[0] != "secret "+combined {
		t.Errorf("checked %q, want the one file once, as a secret", checked)
	}
}

// TestCertificateRefusedReload: a reload the check refused was judged again at
// every handshake, the walk of each file's path from its volume's root among
// it, before any rate limiter. It is judged again only once either file
// changes, and warned of once for each change; the pair kept is warned of
// again when it falls due for renewal, in the last third of its validity, and
// when it expires, once each; and a change the check accepts is loaded.
func TestCertificateRefusedReload(t *testing.T) {
	directory := t.TempDir()
	certificate := filepath.Join(directory, "certificate.pem")
	key := filepath.Join(directory, "key.pem")
	certificate_kept_state(t)
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	checked, refusing := 0, false
	judging := func(string, bool) error {
		checked++
		if refusing {
			return errors.New("refused: planted")
		}
		return nil
	}
	certificate_check, certificate_secret = judging, judging
	certificate_file, key_file = certificate, key
	stamp := time.Now()
	touch := func(path string) {
		t.Helper()
		stamp = stamp.Add(time.Hour)
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	served := func(serial int64) {
		t.Helper()
		pair, err := certificate_get(nil)
		if err != nil || certificate_serial(t, pair) != serial {
			t.Fatalf("serves %v (%v), want serial %d", pair, err, serial)
		}
	}
	now := time.Now()
	for _, c := range []struct {
		name    string
		before  time.Duration
		after   time.Duration
		warning string // what the pair kept is warned of; "" for nothing
	}{
		{"a pair well within its validity", -time.Hour, 2 * time.Hour, ""},
		{"a pair due for renewal", -2 * time.Hour, 30 * time.Minute, " expires on "},
		{"an expired pair", -2 * time.Hour, -time.Minute, " expired on "},
	} {
		t.Run(c.name, func(t *testing.T) {
			operator, operator_time, operator_refused, operator_expiry = nil, time.Time{}, nil, 0
			refusing = false
			certificate_lifetime(t, certificate, key, 1, now.Add(c.before), now.Add(c.after))
			served(1)
			certificate_write(t, certificate, key, 2)
			touch(certificate)
			refusing, checked = true, 0
			logged.Reset()
			for range 5 {
				served(1)
			}
			if checked != 1 || strings.Count(logged.String(), "WARN certificate: reload ") != 1 {
				t.Errorf("five handshakes after one refused change judged %d times and logged %q; want once each", checked, logged.String())
			}
			for _, warning := range []string{" expires on ", " expired on "} {
				want := 0
				if warning == c.warning {
					want = 1
				}
				if strings.Count(logged.String(), warning) != want {
					t.Errorf("logged %q; want %q %d times", logged.String(), warning, want)
				}
			}
			touch(key)
			checked = 0
			logged.Reset()
			for range 3 {
				served(1)
			}
			if checked != 1 || strings.Count(logged.String(), "WARN ") != 1 || !strings.Contains(logged.String(), "WARN certificate: reload ") {
				t.Errorf("after the key changed, judged %d times and logged %q; want the reload judged and warned of once, and nothing more", checked, logged.String())
			}
			refusing = false
			touch(key)
			served(2)
			if operator_refused != nil || operator_expiry != 0 {
				t.Errorf("a pair accepted kept the refusal: %+v, %d", operator_refused, operator_expiry)
			}
		})
	}
}

// TestResponderDeadlines pins the request deadlines on the ACME responder, a
// public listener with no rate limiter. It asserts configuration, not
// behaviour: what it catches is a listener losing one of the four.
func TestResponderDeadlines(t *testing.T) {
	responder := certificate_responder(nil)

	deadlines := []struct {
		name string
		got  time.Duration
		want time.Duration
	}{
		{"ReadHeaderTimeout", responder.ReadHeaderTimeout, TIMEOUT_HEADER},
		{"ReadTimeout", responder.ReadTimeout, TIMEOUT_READ},
		{"WriteTimeout", responder.WriteTimeout, TIMEOUT_WRITE},
		{"IdleTimeout", responder.IdleTimeout, TIMEOUT_IDLE},
	}
	for _, deadline := range deadlines {
		if deadline.got == 0 {
			t.Errorf("%s is unset: the responder is a public listener and every deadline it drops is one a slow client can hold open", deadline.name)
			continue
		}
		if deadline.got != deadline.want {
			t.Errorf("%s = %v, want %v (the lobby's value; both listeners share these constants)", deadline.name, deadline.got, deadline.want)
		}
	}

	if responder.Addr != ":80" {
		t.Errorf("Addr = %q, want :80 — ACME HTTP-01 validates on port 80 only", responder.Addr)
	}
}

// The deadlines bound how long ONE connection holds a goroutine, not how many
// exist; listener_limit is what closes socket exhaustion. This asserts
// behaviour: a wrapper returning its argument unchanged would satisfy a
// structural check.
func TestListenerLimit(t *testing.T) {
	raw, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	limited := listener_limit(raw, 1, 16)
	defer limited.Close()

	accepted := make(chan net.Conn, 2)
	go func() {
		for {
			connection, err := limited.Accept()
			if err != nil {
				return
			}
			accepted <- connection
		}
	}()

	// Dialling always succeeds — the kernel completes the handshake into the
	// accept queue regardless of the cap. What the cap governs is whether
	// Accept hands the connection to the server, so that is what is measured.
	first, err := net.Dial("tcp", raw.Addr().String())
	if err != nil {
		t.Fatalf("dial first: %v", err)
	}
	defer first.Close()

	var held net.Conn
	select {
	case held = <-accepted:
	case <-time.After(5 * time.Second):
		t.Fatal("the first connection was never accepted, so the cap is not the thing being measured")
	}

	second, err := net.Dial("tcp", raw.Addr().String())
	if err != nil {
		t.Fatalf("dial second: %v", err)
	}
	defer second.Close()

	select {
	case <-accepted:
		t.Fatal("a second connection was accepted while the cap of 1 was already held: the listener is not limited")
	case <-time.After(250 * time.Millisecond):
	}

	// Releasing the held slot must free the waiting connection, otherwise the
	// cap is a permanent ceiling rather than a concurrency limit.
	held.Close()
	select {
	case <-accepted:
	case <-time.After(5 * time.Second):
		t.Fatal("the second connection was not accepted after the first closed: the cap never releases")
	}
}

// broken is an entropy source that always fails, standing in for a machine
// whose getrandom(2) is unavailable.
type broken struct{}

func (broken) Read([]byte) (int, error) { return 0, errors.New("no entropy") }

// TestEphemeralGenerationFailureIsFatal — certificate_generate warned and
// returned, leaving `ephemeral` nil; certificate_get then answered (nil, nil)
// and BOTH listeners failed every handshake while the process stayed up and
// looked healthy. That is the failure mode #175 and #179 removed from the bind
// and operator paths, left in place on the third.
func TestEphemeralGenerationFailureIsFatal(t *testing.T) {
	certificate_file, key_file, operator = "", "", nil
	previous := entropy
	entropy = broken{}
	t.Cleanup(func() {
		entropy = previous
		certificate_file, key_file, operator = "", "", nil
	})

	if err := certificate_generate(); err == nil {
		t.Error("certificate_generate reported success with no entropy")
	}
	if err := certificate_start(); err == nil {
		t.Error("certificate_start came up deaf instead of failing")
	}

	// The control: with entropy restored the same call succeeds and publishes
	// a pair, so the test above is not merely asserting that startup is broken.
	entropy = previous
	if err := certificate_generate(); err != nil {
		t.Fatalf("certificate_generate failed with working entropy: %v", err)
	}
	ephemeral_lock.RLock()
	pair := ephemeral
	ephemeral_lock.RUnlock()
	if pair == nil {
		t.Error("no ephemeral pair published after a successful generation")
	}
}

// TestResponderBudget: the ACME responder gets its OWN, much smaller budget.
// Every admission point used to read one constant named as if it were a
// whole-server ceiling, so the listener that answers strangers on port 80 with
// no rate limiter in front of it was handed the same allowance as the game.
// This asserts the wiring behaviourally, at the real number: a listener wrapped
// with the game's constant would accept far past this.
func TestResponderBudget(t *testing.T) {
	if RESPONDER_CONNECTIONS_MAXIMUM >= TRANSPORT_CONNECTIONS_MAXIMUM {
		t.Fatalf("the responder's budget is %d against the game's %d: HTTP-01 validation is a handful of short requests, and this listener has no rate limiter in front of it",
			RESPONDER_CONNECTIONS_MAXIMUM, TRANSPORT_CONNECTIONS_MAXIMUM)
	}
	if RESPONDER_CONNECTIONS_MAXIMUM < 8 {
		t.Fatalf("the responder's budget is %d: the CA validates from several vantage points at once, and a renewal must not queue behind background port-80 noise",
			RESPONDER_CONNECTIONS_MAXIMUM)
	}

	raw, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	limited := certificate_listener(raw)
	defer limited.Close()

	accepted := make(chan net.Conn, RESPONDER_CONNECTIONS_MAXIMUM+2)
	go func() {
		for {
			connection, err := limited.Accept()
			if err != nil {
				return
			}
			accepted <- connection
		}
	}()

	// Fill the budget. Dialling always succeeds - the kernel completes the
	// handshake into the accept queue regardless of the cap - so what is
	// measured is whether Accept hands the connection to the server.
	// Each from an address of its own, as the CA's vantage points are: one
	// address holds only its share of the budget.
	held := make([]net.Conn, 0, RESPONDER_CONNECTIONS_MAXIMUM)
	for i := 0; i < RESPONDER_CONNECTIONS_MAXIMUM; i++ {
		dialled, err := dial_from(i, raw.Addr().String())
		if err != nil {
			t.Fatalf("dial %d: %v", i+1, err)
		}
		defer dialled.Close()
		select {
		case connection := <-accepted:
			held = append(held, connection)
		case <-time.After(5 * time.Second):
			t.Fatalf("connection %d was never accepted, under the budget of %d", i+1, RESPONDER_CONNECTIONS_MAXIMUM)
		}
	}

	past, err := dial_from(RESPONDER_CONNECTIONS_MAXIMUM, raw.Addr().String())
	if err != nil {
		t.Fatalf("dial past the budget: %v", err)
	}
	defer past.Close()
	select {
	case <-accepted:
		t.Fatalf("a connection was accepted while all %d slots were held: the responder is not capped at its own budget", RESPONDER_CONNECTIONS_MAXIMUM)
	case <-time.After(250 * time.Millisecond):
	}

	// And the cap is a concurrency limit, not a permanent ceiling.
	held[0].Close()
	select {
	case <-accepted:
	case <-time.After(5 * time.Second):
		t.Fatal("the waiting connection was not accepted after a slot freed: the cap never releases")
	}
	for _, connection := range held[1:] {
		connection.Close()
	}
}

// dial_from connects from loopback address number n, so a test can stand for
// as many client addresses as it needs.
func dial_from(n int, address string) (net.Conn, error) {
	dialer := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 1+byte(n/250), 1+byte(n%250))}}
	return dialer.Dial("tcp", address)
}

// TestListenerHoldsEachAddressToItsShare: the TCP listeners had a global cap and
// nothing per address, so one client opening keep-alive connections held all of
// them, and nobody else could read the status, list a match or fetch a map - or,
// on port 80, renew the certificate.
func TestListenerHoldsEachAddressToItsShare(t *testing.T) {
	raw, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	limited := listener_limit(raw, 100, 2)
	defer limited.Close()
	accepted := make(chan net.Conn, 8)
	go func() {
		for {
			connection, err := limited.Accept()
			if err != nil {
				return
			}
			accepted <- connection
		}
	}()
	take := func(from int) (net.Conn, net.Conn) {
		t.Helper()
		dialled, err := dial_from(from, raw.Addr().String())
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		t.Cleanup(func() { dialled.Close() })
		select {
		case connection := <-accepted:
			return dialled, connection
		case <-time.After(500 * time.Millisecond):
			return dialled, nil
		}
	}
	_, first := take(0)
	_, second := take(0)
	if first == nil || second == nil {
		t.Fatal("an address was refused inside its share of 2")
	}
	third, refused := take(0)
	if refused != nil {
		t.Fatal("an address was handed a third connection past its share of 2")
	}
	third.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := third.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("the connection past the share was left open (read: %v), holding a socket for nothing", err)
	}
	if _, other := take(1); other == nil {
		t.Error("a second address was refused because the first held its share")
	}
	first.Close()
	first.Close() // a second close must not return a second slot
	if _, again := take(0); again == nil {
		t.Error("the address was refused after one of its connections closed: its share never releases")
	}
	if _, over := take(0); over != nil {
		t.Error("a double close returned two slots")
	}
}
