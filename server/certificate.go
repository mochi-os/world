// Mochi world: TLS certificates
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

// QUIC mandates TLS even on localhost. Three modes, in order of precedence:
//
//  1. [tls] certificate/key - operator files, reloaded when the certificate's
// modification time changes, so an external renewal needs no restart.
//  2. [acme] hosts - built-in Let's Encrypt, cached under [acme] cache;
// HTTP-01 validation, so port 80 must be reachable.
//  3. Neither - an ephemeral self-signed certificate, 12 days validity (the
// WebTransport server_certificate_hashes cap is 14), rotated at day 10, its
// SHA-256 advertised through the lobby for clients to pin.
//
// Mode 3 is encrypted but unauthenticated: the pin rides the plaintext lobby,
// so an on-path attacker can substitute both. It is for LAN / no-DNS / dev;
// public deployments use [tls] or [acme].

package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/acme/autocert"
)

var (
	certificate_file string // [tls] certificate — set when operator-provided
	key_file         string // [tls] key

	acme_manager *autocert.Manager // non-nil in [acme] mode

	operator         *tls.Certificate   // file mode: the loaded pair
	operator_time    time.Time          // certificate file's mtime at load
	operator_refused *certificate_state // the files as they were when a reload was last refused, nil when none was
	operator_judged  time.Time          // when they were last judged and refused
	operator_reason  string             // why they were refused then
	operator_expiry  int                // how far the pair kept after a refusal has been warned of: 0 not, 1 due for renewal, 2 expired
	operator_lock    sync.RWMutex
	operator_reload  sync.Mutex // one reload at a time, so each change is judged and warned of once

	ephemeral         *tls.Certificate
	ephemeral_hash    string
	ephemeral_expires time.Time
	ephemeral_lock    sync.RWMutex
)

func certificate_start() error {
	certificate_file = ini_string("tls", "certificate", "")
	key_file = ini_string("tls", "key", "")
	if certificate_file != "" {
		// Validate the operator pair NOW, not on the first handshake (#179):
		// a missing or unreadable key was selected into TLS mode purely on the
		// certificate path being set, so the process came up and then failed
		// every handshake. This eager load also warms the reload cache.
		if _, err := certificate_operator(); err != nil {
			return fmt.Errorf("operator certificate: %w", err)
		}
		return nil // reloaded on change per handshake in certificate_get
	}
	if names := certificate_hosts(); names != nil {
		acme_manager = &autocert.Manager{
			Prompt:     autocert.AcceptTOS,
			HostPolicy: autocert.HostWhitelist(names...),
			Cache:      autocert.DirCache(ini_string("acme", "cache", state_directory())),
		}
		// The HTTP-01 responder: ACME validates on port 80 only. A taken port,
		// or one refused for want of the bind capability, which the server
		// holds on Linux only from a drop-in and only with no Mochi server
		// beside it (capability_linux.go), is a warning, not fatal — cached
		// certificates keep serving, though renewals will fail until it is
		// put right.
		go func() {
			// Bound here rather than through ListenAndServe so the accepted
			// connections can be capped. This one answers strangers on port 80
			// with no rate limiter in front of it, so it is the listener that
			// least tolerates an unbounded connection count.
			listener, err := net.Listen("tcp", ":80")
			if err != nil {
				warn("acme responder: %v", err)
				return
			}
			warn("acme responder: %v", certificate_responder(acme_manager.HTTPHandler(nil)).
				Serve(certificate_listener(listener)))
		}()
		info("certificate: acme, hosts %s", strings.Join(names, " "))
		return nil
	}
	if err := certificate_generate(); err != nil {
		return err
	}
	go certificate_manager()
	return nil
}

// certificate_hosts is [acme] hosts as a list, each name trimmed, or nil when
// it is unset.
func certificate_hosts() []string {
	hosts := ini_string("acme", "hosts", "")
	if hosts == "" {
		return nil
	}
	names := strings.Split(hosts, ",")
	for i := range names {
		names[i] = strings.TrimSpace(names[i])
	}
	return names
}

// RESPONDER_CONNECTIONS_MAXIMUM caps the ACME responder's accepted connections.
// Far below the game's budget on purpose: HTTP-01 validation is a handful of
// short requests, which the CA makes from several vantage points at once, and
// everything else reaching port 80 is a stranger this listener has no rate
// limiter in front of. Excess waits in the accept queue rather than being
// refused, and every slot is bounded by the responder's deadlines, so a full
// cap delays a validation rather than failing it.
const RESPONDER_CONNECTIONS_MAXIMUM = 64

// RESPONDER_HOST_CONNECTIONS_MAXIMUM is the responder's share for one address:
// the CA's vantage points each make a request or two from addresses of their
// own, so a stranger holding more than this is holding them for nothing, and
// would otherwise hold all 64 and stall the renewal.
const RESPONDER_HOST_CONNECTIONS_MAXIMUM = 8

// certificate_listener caps what the responder accepts. Split out from
// certificate_start, like the deadlines below, so a test can assert the budget
// without binding port 80.
func certificate_listener(listener net.Listener) net.Listener {
	return listener_limit(listener, RESPONDER_CONNECTIONS_MAXIMUM, RESPONDER_HOST_CONNECTIONS_MAXIMUM)
}

// certificate_responder builds the HTTP-01 validation listener. It carries the
// lobby's deadlines: it answers strangers on port 80 with no rate limiter in
// front of it. Split out from certificate_start so a test can assert them.
func certificate_responder(handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              ":80",
		Handler:           handler,
		ReadHeaderTimeout: TIMEOUT_HEADER,
		ReadTimeout:       TIMEOUT_READ,
		WriteTimeout:      TIMEOUT_WRITE,
		IdleTimeout:       TIMEOUT_IDLE,
	}
}

// certificate_tls returns the TLS configuration for the QUIC and lobby
// listeners. Every mode resolves the certificate per handshake through
// certificate_get, so renewals and rotations never need a restart.
func certificate_tls() (*tls.Config, error) {
	return &tls.Config{GetCertificate: certificate_get}, nil
}

// certificate_get resolves the certificate for one handshake.
func certificate_get(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	if certificate_file != "" {
		return certificate_operator()
	}
	if acme_manager != nil {
		return acme_manager.GetCertificate(hello)
	}
	ephemeral_lock.RLock()
	defer ephemeral_lock.RUnlock()
	return ephemeral, nil
}

// certificate_stamp is what stat reads of a [tls] file that a change to it
// changes: whether it is there, its size and its modification time.
type certificate_stamp struct {
	found    bool
	size     int64
	modified time.Time
}

// certificate_stamped is path's stamp.
func certificate_stamped(path string) certificate_stamp {
	status, err := os.Stat(path)
	if err != nil {
		return certificate_stamp{}
	}
	return certificate_stamp{found: true, size: status.Size(), modified: status.ModTime()}
}

// certificate_state is the stamps of the [tls] certificate and key.
type certificate_state struct {
	certificate certificate_stamp
	key         certificate_stamp
}

// certificate_status is the [tls] files' state now.
func certificate_status() certificate_state {
	return certificate_state{certificate: certificate_stamped(certificate_file), key: certificate_stamped(key_file)}
}

// equal reports whether state and other are the files unchanged.
func (state certificate_state) equal(other certificate_state) bool {
	same := func(first certificate_stamp, second certificate_stamp) bool {
		return first.found == second.found && first.size == second.size && first.modified.Equal(second.modified)
	}
	return same(state.certificate, other.certificate) && same(state.key, other.key)
}

// certificate_rejudge is how long a refused [tls] pair whose files have not
// changed is served before they are judged again: the remedies a refusal
// names, a new owner or permissions put right, change neither their size nor
// their modification time.
const certificate_rejudge = time.Minute

// certificate_clock is the time now, a variable so a test can move it on.
var certificate_clock = time.Now

// certificate_operator returns the [tls] pair, reloading it when the
// certificate file changes on disk — a stat per handshake is cheap, and an
// in-place renewal (mochi-server's copy of its certificate under
// /run/mochi/certificates, certbot, ...) then applies without a restart. A
// pair that is refused or fails to parse keeps the previous one, and the files
// are judged again only once either changes from how they were when it was
// refused, or certificate_rejudge after they were last judged: the judgement
// walks each file's path from its volume's root,
// too much for every handshake, which runs before any rate limiter. Each
// change is warned of once, and a refusal judged again with the files and the
// reason unchanged is not, so a
// peer that reconnects in a loop cannot turn one refusal into a log flood
// that journald's own throttling then hides the rest behind. The pair kept is
// warned of again when it falls due for renewal and when it expires
// (certificate_expiring).
func certificate_operator() (*tls.Certificate, error) {
	state := certificate_status()
	if current, kept := certificate_kept(state); kept {
		return current, nil
	}
	operator_reload.Lock()
	defer operator_reload.Unlock()
	current, kept := certificate_kept(state)
	if kept {
		return current, nil
	}
	pair, err := certificate_load(current != nil)
	if err != nil {
		if current == nil {
			return nil, err
		}
		operator_lock.Lock()
		again := operator_refused != nil && operator_refused.equal(state) && operator_reason == err.Error()
		operator_refused, operator_judged, operator_reason = &state, certificate_clock(), err.Error()
		operator_lock.Unlock()
		if !again {
			warn("certificate: reload %s: %v; the pair loaded before is served until the files change or are put right", certificate_file, err)
		}
		certificate_expiring(current)
		return current, nil
	}
	operator_lock.Lock()
	operator = &pair
	operator_time = state.certificate.modified
	operator_refused, operator_reason = nil, ""
	operator_expiry = 0
	operator_lock.Unlock()
	info("certificate: loaded %s", certificate_file)
	return &pair, nil
}

// certificate_kept is the pair loaded, and true when it is to be served
// without a reload, given state, the files' state now: the certificate is the
// one it was loaded from, or both files are as they were when a reload was
// refused less than certificate_rejudge ago, which is warned of again only
// as the pair nears its end.
func certificate_kept(state certificate_state) (*tls.Certificate, bool) {
	operator_lock.RLock()
	current, loaded, refused, judged := operator, operator_time, operator_refused, operator_judged
	operator_lock.RUnlock()
	if current == nil {
		return nil, false
	}
	if state.certificate.modified.Equal(loaded) {
		return current, true
	}
	if refused != nil && refused.equal(state) && certificate_clock().Sub(judged) < certificate_rejudge {
		certificate_expiring(current)
		return current, true
	}
	return current, false
}

// certificate_expiring warns, once each, when pair, the [tls] pair served
// after a reload was refused, falls due for renewal, in the last third of its
// validity, where ACME clients such as certbot renew, and when it expires:
// until the refused files are put right, clients will soon refuse it.
func certificate_expiring(pair *tls.Certificate) {
	leaf := pair.Leaf
	if leaf == nil {
		parsed, err := x509.ParseCertificate(pair.Certificate[0])
		if err != nil {
			return
		}
		leaf = parsed
	}
	now := time.Now()
	level := 0
	switch {
	case !now.Before(leaf.NotAfter):
		level = 2
	case now.After(leaf.NotAfter.Add(-leaf.NotAfter.Sub(leaf.NotBefore) / 3)):
		level = 1
	default:
		return
	}
	operator_lock.Lock()
	said := operator_expiry >= level
	if !said {
		operator_expiry = level
	}
	operator_lock.Unlock()
	switch {
	case said:
	case level == 2:
		warn("certificate: the pair served from %s expired on %s, and its replacement was refused", certificate_file, leaf.NotAfter.UTC().Format(time.RFC3339))
	default:
		warn("certificate: the pair served from %s expires on %s, and its replacement was refused", certificate_file, leaf.NotAfter.UTC().Format(time.RFC3339))
	}
}

// certificate_check refuses path, a [tls] certificate, which another account
// may have planted or may change, and certificate_secret path, a [tls] key,
// for that or because another account may read it: on Windows each is judged
// as world.conf at the installer's path is (ini_served, ini_secret), so the
// server serves only a pair no other account could have put there or can
// replace, with a key no other account can read; elsewhere the packages own
// the directories they are kept in, and nothing is refused. running is true
// for a reload while the server runs, which moves nothing another account
// planted, only refuses it: the pair loaded before is kept. Variables, so a
// test can refuse.
var (
	certificate_check  = ini_served
	certificate_secret = ini_secret
)

// certificate_load reads the [tls] pair, each file once it is accepted, at
// every load, the first and each reload: the certificate by
// certificate_check, unless it is the key's file too, and the key by
// certificate_secret; running for a reload, once a pair is served.
func certificate_load(running bool) (tls.Certificate, error) {
	if certificate_file != "" && certificate_file != key_file {
		if err := certificate_check(certificate_file, running); err != nil {
			return tls.Certificate{}, err
		}
	}
	if key_file != "" {
		if err := certificate_secret(key_file, running); err != nil {
			return tls.Certificate{}, err
		}
	}
	return tls.LoadX509KeyPair(certificate_file, key_file)
}

// certificate_hash returns the base64 SHA-256 of the active ephemeral
// certificate for WebTransport pinning, or "" when an operator or ACME
// certificate is in use (normal chain validation applies).
func certificate_hash() (string, int64) {
	if certificate_file != "" || acme_manager != nil {
		return "", 0
	}
	ephemeral_lock.RLock()
	defer ephemeral_lock.RUnlock()
	return ephemeral_hash, ephemeral_expires.Unix()
}

// certificate_generate mints the self-signed ephemeral pair. It returns an
// error so the STARTUP call can be fatal: leaving ephemeral nil makes
// certificate_get answer (nil, nil), and every handshake on both listeners
// then fails while the process stays up and looks healthy - the failure mode
// #175/#179 removed from the bind and operator-certificate paths.
func certificate_generate() error {
	key, err := ecdsa.GenerateKey(elliptic.P256(), entropy)
	if err != nil {
		return fmt.Errorf("certificate: %w", err)
	}
	serial, _ := rand.Int(entropy, new(big.Int).Lsh(big.NewInt(1), 128))
	names := []string{"localhost"}
	addresses := []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")}
	if u, err := url.Parse(ini_string("transport", "address", "")); err == nil && u != nil && u.Hostname() != "" {
		if ip := net.ParseIP(u.Hostname()); ip != nil {
			addresses = append(addresses, ip)
		} else {
			names = append(names, u.Hostname())
		}
	}
	template := x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "mochi-world"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(12 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     names,
		IPAddresses:  addresses,
	}
	der, err := x509.CreateCertificate(entropy, &template, &template, &key.PublicKey, key)
	if err != nil {
		return fmt.Errorf("certificate: %w", err)
	}
	sum := sha256.Sum256(der)
	pair := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	ephemeral_lock.Lock()
	ephemeral = &pair
	ephemeral_hash = base64.StdEncoding.EncodeToString(sum[:])
	ephemeral_expires = template.NotAfter
	ephemeral_lock.Unlock()
	info("certificate: ephemeral, sha-256 %s, expires %s", ephemeral_hash, template.NotAfter.Format("2006-01-02"))
	return nil
}

// certificate_manager rotates the ephemeral certificate before expiry. New
// joins fetch the fresh hash from the lobby; established QUIC connections
// keep their completed handshake.
func certificate_manager() {
	for range time.Tick(time.Hour) {
		ephemeral_lock.RLock()
		remaining := time.Until(ephemeral_expires)
		ephemeral_lock.RUnlock()
		if remaining < 2*24*time.Hour {
			// Non-fatal: the existing pair is still valid, so a failed rotation
			// is retried on the next tick rather than taking the server down.
			if err := certificate_generate(); err != nil {
				warn("%v", err)
			}
		}
	}
}
