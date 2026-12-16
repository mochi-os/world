// Mochi world: Main
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

// mochi-world is a standalone realtime game server: many simultaneous sessions
// over WebTransport, crash-only (sessions live in memory, nothing is stored)
// and open (no Mochi authentication). Durable concerns belong to Mochi apps.

package main

import (
	"crypto/rand"
	"errors"
	"flag"
	"io"
	"os"
	"os/signal"
	stack "runtime/debug" // aliased: this package already has a debug() logger
	"syscall"
	"time"

	"world/games/air"
)

var (
	build_version = "dev"
	started       = time.Now()
	shutdown      = make(chan struct{})    // closed once at exit; session loops watch it
	stopping      = make(chan struct{}, 1) // pushed by the Windows SCM handler to request shutdown
)

// entropy is the server's randomness source. A package var rather than
// crypto/rand.Reader at each site so a test can substitute a failing or
// deterministic reader: assigning to rand.Reader itself races the QUIC stack,
// which reads it from its own goroutines for every connection id.
var entropy io.Reader = rand.Reader

// guard runs f and turns a panic into a logged fault instead of a dead process.
// recover() sees only panics on its OWN goroutine, so every `go` reachable from
// client input needs its own guard. after runs during recovery, itself guarded.
func guard(name string, after func(), f func()) {
	defer func() {
		fault := recover()
		if fault == nil {
			return
		}
		warn("panic in %s: %v\n%s", name, fault, stack.Stack())
		if after != nil {
			defer func() { _ = recover() }()
			after()
		}
	}()
	f()
}

func main() {
	// Before anything is opened or made.
	state_guard()
	_ = state_appoint() // what it could not change is refused later, naming the owner
	log_start()
	if windows_service_run() {
		return
	}
	os.Exit(main_serve())
}

// main_failure logs a failure that stops the server before
// windows_service_redirect_logs has given the Windows service its log file,
// and releases what the service held for that file, the failure last, to the
// Windows event log and standard error (log_release), the only places the
// service's operator can then read it.
func main_failure(format string, values ...any) {
	warn(format, values...)
	log_release(nil)
}

// main_stopped reports whether the Windows service has been asked to stop
// before the server serves, saying so as information.
func main_stopped() bool {
	if !state_halted() {
		return false
	}
	info("startup: stopped before serving")
	return true
}

// main_serve runs the server until an OS signal or a service stop request
// arrives; the return value is the process exit code. The Windows service
// reports itself running before this starts (Execute).
func main_serve() int {
	path := flag.String("f", ini_default(), "configuration file")
	flag.Parse()
	// At the installer's path the default is checked before it is copied, and
	// the configuration before it is read, made just now or there already.
	if seeded, err := ini_seed(*path, ini_installer(), ini_check); err != nil {
		main_failure("startup: %v", err)
		return 1
	} else if seeded {
		info("configuration %s created from %s.default", *path, *path)
	}
	if err := ini_load(*path, ini_installer(), ini_check); err != nil {
		main_failure("startup: %v", err)
		return 1
	}
	log_debug = ini_bool("log", "debug", false)
	info("mochi-world %s starting", build_version)
	// Before the certificate and the listing read what it holds. A stop the
	// service was asked for during the lock ends it between two of its steps,
	// and the next start finishes it; nothing has served yet, nor does.
	if err := state_prepare(); errors.Is(err, state_stopped) || err == nil && state_halted() {
		// What the lock moved out before the stop is named all the same:
		// the next start finds nothing there to refuse.
		var report *state_report
		if errors.As(err, &report) {
			warn("startup: %v", report.moves)
		}
		info("startup: stopped before serving; what the state directories' lock left unfinished, the next start finishes")
		log_notice()
		return 0
	} else if err != nil {
		main_failure("startup: %v", err)
		return 1
	}
	// The service's log file is in the state directory, so not before
	// state_prepare has checked and locked it.
	windows_service_redirect_logs(ini_string("world", "data", state_directory()))

	games_register(air.New())

	sessions_standing()
	go sessions_standing_manager()
	go sessions_stale_manager()
	go lobby_prune_manager()
	go presence_manager()
	// A stop asked for once the lock was done is kept for the select below,
	// which only comes after the listeners bind and the listing goes out:
	// asked again just before each, so a stopping server never serves.
	if main_stopped() {
		return 0
	}
	if err := certificate_start(); err != nil {
		warn("startup: %v", err)
		return 1
	}
	// Both listeners bind synchronously; a bind failure is a non-zero exit so
	// systemd restarts rather than leaving a live-but-deaf process (#175). The
	// channel is buffered so a serve goroutine dying during shutdown never blocks.
	fatal := make(chan error, 2)
	if err := lobby_start(fatal); err != nil {
		warn("startup: %v", err)
		return 1
	}
	if err := transport_start(fatal); err != nil {
		warn("startup: %v", err)
		return 1
	}
	if main_stopped() {
		return 0
	}
	listing_start()

	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	code := 0
	select {
	case <-signals:
	case <-stopping:
	case err := <-fatal:
		warn("listener exited: %v", err) // a required listener died under us
		code = 1
	}
	info("shutting down")
	close(shutdown)
	time.Sleep(500 * time.Millisecond) // one beat for session loops to notify players
	return code
}
