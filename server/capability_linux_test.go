// Mochi world: the bind capability on Linux, tested.
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package main

import (
	"bufio"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

// capability_test_machine points every sign of a Mochi server at paths in a
// directory of the test's own, none of them there, and returns the directory.
// The settings judged are read from the configuration alone: TestMain sets the
// transport's port in the environment, which a setting there overrides.
func capability_test_machine(t *testing.T) string {
	t.Helper()
	for _, name := range []string{"MOCHI_TLS_CERTIFICATE", "MOCHI_ACME_HOSTS", "MOCHI_LOBBY_PORT", "MOCHI_TRANSPORT_PORT", "MOCHI_MOCHI_SOCKET"} {
		t.Setenv(name, "") // restored after the test
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	directory := t.TempDir()
	paths, current, former := capability_paths, listing_socket_current, listing_socket_former
	capability_paths = []string{filepath.Join(directory, "mochi-server"), filepath.Join(directory, "data"), filepath.Join(directory, "run")}
	listing_socket_current = filepath.Join(directory, "shared", "world.sock")
	listing_socket_former = filepath.Join(directory, "former", "world.sock")
	t.Cleanup(func() { capability_paths, listing_socket_current, listing_socket_former = paths, current, former })
	return directory
}

// A Mochi server installed from its package shows itself by its program, its
// data directory and the directory it shares with this server: the paths the
// packages look for before granting the capability, and the manual names.
func TestCapabilityPaths(t *testing.T) {
	want := []string{"/usr/sbin/mochi-server", "/var/lib/mochi", "/run/mochi"}
	if strings.Join(capability_paths, " ") != strings.Join(want, " ") {
		t.Errorf("a Mochi server is looked for at %q, want %q", capability_paths, want)
	}
}

// The server keeps the bind capability only to bind a port below 1024 itself,
// [acme]'s port 80 or a lobby or transport port set that low, and never beside
// a Mochi server, which any of its program, its data directory, the directory
// it shares with this server, or a world socket shows.
func TestCapabilityJudge(t *testing.T) {
	acme := "[acme]\nhosts = world.example.org\n"
	for _, test := range []struct {
		name          string
		configuration string
		laid          string // made in the test's directory before judging; one ending in / is a directory
		closed        bool   // the laid path's directory is closed to the test's account
		keep          bool
		reason        string
	}{
		{name: "nothing below 1024", reason: "nothing this server binds is below port 1024"},
		{name: "[acme]", configuration: acme, keep: true, reason: "[acme] answers on port 80, and no Mochi server shares this machine"},
		{name: "[acme] under a [tls] certificate", configuration: "[tls]\ncertificate = /etc/mochi/world.pem\nkey = /etc/mochi/world.pem\n" + acme,
			reason: "nothing this server binds is below port 1024"},
		{name: "a lobby port below 1024", configuration: "[lobby]\nport = 443\n", keep: true, reason: "[lobby] port is 443, and no Mochi server shares this machine"},
		{name: "a transport port below 1024", configuration: "[transport]\nport = 443\n", keep: true, reason: "[transport] port is 443, and no Mochi server shares this machine"},
		{name: "every port below 1024", configuration: acme + "[lobby]\nport = 443\n[transport]\nport = 443\n", keep: true,
			reason: "[acme] answers on port 80 and [lobby] port is 443 and [transport] port is 443, and no Mochi server shares this machine"},
		{name: "ports from 1024", configuration: "[lobby]\nport = 1024\n[transport]\nport = 4433\n", reason: "nothing this server binds is below port 1024"},
		{name: "port 0", configuration: "[lobby]\nport = 0\n", reason: "nothing this server binds is below port 1024"},
		{name: "a port that is not a number", configuration: "[lobby]\nport = https\n", reason: "nothing this server binds is below port 1024"},
		{name: "[acme] beside mochi-server's program", configuration: acme, laid: "mochi-server",
			reason: "a Mochi server shares this machine (DIRECTORY/mochi-server), though [acme] answers on port 80"},
		{name: "[acme] beside its data directory", configuration: acme, laid: "data/",
			reason: "a Mochi server shares this machine (DIRECTORY/data), though [acme] answers on port 80"},
		{name: "[acme] beside the directory it shares", configuration: acme, laid: "run/",
			reason: "a Mochi server shares this machine (DIRECTORY/run), though [acme] answers on port 80"},
		{name: "[acme] beside its world socket", configuration: acme, laid: "shared/world.sock",
			reason: "a Mochi server shares this machine (DIRECTORY/shared/world.sock), though [acme] answers on port 80"},
		{name: "[acme] beside a world socket in a directory closed to this account", configuration: acme, laid: "shared/world.sock", closed: true,
			reason: "a Mochi server shares this machine (DIRECTORY/shared/world.sock), though [acme] answers on port 80"},
		{name: "[acme] beside a released Mochi server's socket", configuration: acme, laid: "former/world.sock",
			reason: "a Mochi server shares this machine (DIRECTORY/former/world.sock), though [acme] answers on port 80"},
		{name: "[acme] beside the socket [mochi] names", configuration: acme + "[mochi]\nsocket = DIRECTORY/elsewhere.sock\n", laid: "elsewhere.sock",
			reason: "a Mochi server shares this machine (DIRECTORY/elsewhere.sock), though [acme] answers on port 80"},
		{name: "[acme], the socket [mochi] names not there", configuration: acme + "[mochi]\nsocket = DIRECTORY/elsewhere.sock\n", keep: true,
			reason: "[acme] answers on port 80, and no Mochi server shares this machine"},
		{name: "a lobby port below 1024 beside a Mochi server", configuration: "[lobby]\nport = 443\n", laid: "data/",
			reason: "a Mochi server shares this machine (DIRECTORY/data), though [lobby] port is 443"},
		{name: "nothing below 1024 beside a Mochi server", laid: "data/", reason: "nothing this server binds is below port 1024"},
	} {
		t.Run(test.name, func(t *testing.T) {
			directory := capability_test_machine(t)
			listing_test_conf(t, strings.ReplaceAll(test.configuration, "DIRECTORY", directory))
			if test.laid != "" {
				path := filepath.Join(directory, test.laid)
				if strings.HasSuffix(test.laid, "/") {
					if err := os.MkdirAll(path, 0700); err != nil {
						t.Fatal(err)
					}
				} else {
					listing_test_lay(t, path)
				}
				if test.closed {
					if err := os.Chmod(filepath.Dir(path), 0); err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { _ = os.Chmod(filepath.Dir(path), 0700) })
				}
			}
			keep, reason := capability_judge()
			want := strings.ReplaceAll(test.reason, "DIRECTORY", directory)
			if keep != test.keep || reason != want {
				t.Errorf("capability_judge() = %v, %q; want %v, %q", keep, reason, test.keep, want)
			}
		})
	}
}

// TestCapabilityRestrictFailsClosed: a drop that failed beside a Mochi server
// was only warned of, and the server ran on able to bind that server's ports.
// It now stops the start while the capability is held, starts where nothing
// was held to drop, and starts once the drop succeeds; a capability kept is
// never dropped.
func TestCapabilityRestrictFailsClosed(t *testing.T) {
	directory := capability_test_machine(t)
	listing_test_conf(t, "[acme]\nhosts = world.example.org\n")
	if err := os.MkdirAll(filepath.Join(directory, "data"), 0700); err != nil {
		t.Fatal(err)
	}
	dropper, holds := capability_dropper, capability_holds
	t.Cleanup(func() { capability_dropper, capability_holds = dropper, holds })
	dropped := 0
	capability_dropper = func() error { dropped++; return errors.New("refused") }
	capability_holds = func() bool { return true }
	if err := capability_restrict(); err == nil || !strings.Contains(err.Error(), "the bind capability could not be dropped (a Mochi server shares this machine") {
		t.Errorf("THE POINT: a failed drop of a capability held lets the start go on: %v", err)
	}
	capability_holds = func() bool { return false }
	if err := capability_restrict(); err != nil {
		t.Errorf("a failed drop with nothing held stops the start: %v", err)
	}
	capability_dropper = func() error { dropped++; return nil }
	capability_holds = func() bool { return true }
	if err := capability_restrict(); err != nil {
		t.Errorf("a drop that succeeded stops the start: %v", err)
	}
	if err := os.Remove(filepath.Join(directory, "data")); err != nil {
		t.Fatal(err)
	}
	before := dropped
	if err := capability_restrict(); err != nil || dropped != before {
		t.Errorf("a capability kept was dropped (%d drops) or stopped the start: %v", dropped-before, err)
	}
}

// A kernel before Linux 4.3, or a sandbox without the ambient set, answers
// EINVAL to PR_CAP_AMBIENT: that is no set to hold or clear, never a held
// capability, or every start would stop. Any other failure still counts as
// held, and still fails the drop.
func TestCapabilityWithoutAmbientSet(t *testing.T) {
	bits := capability_test_bits(t, "/proc/self/status")
	bind := uint64(1) << unix.CAP_NET_BIND_SERVICE
	if (bits["CapInh"]|bits["CapPrm"]|bits["CapEff"]|bits["CapAmb"])&bind != 0 {
		t.Skip("the tests' own process holds the bind capability")
	}
	prctl, threads := capability_prctl, capability_threads
	t.Cleanup(func() { capability_prctl, capability_threads = prctl, threads })
	answer := func(err syscall.Errno) {
		capability_prctl = func(option int, arg2, arg3, arg4, arg5 uintptr) (int, error) {
			if option == unix.PR_CAP_AMBIENT {
				return 0, err
			}
			return prctl(option, arg2, arg3, arg4, arg5)
		}
		capability_threads = func(trap, a1, a2, a3, a4, a5, a6 uintptr) (uintptr, uintptr, syscall.Errno) {
			if trap == unix.SYS_PRCTL && a1 == unix.PR_CAP_AMBIENT {
				return 0, 0, err
			}
			return threads(trap, a1, a2, a3, a4, a5, a6)
		}
	}
	answer(unix.EINVAL)
	if capability_held() {
		t.Errorf("THE POINT: a kernel without an ambient set reads as holding the bind capability")
	}
	if err := capability_drop(); errors.Is(err, syscall.ENOTSUP) {
		t.Log("the drop itself is not judged: the runtime refuses AllThreadsSyscall where cgo is linked")
	} else if err != nil {
		t.Errorf("THE POINT: a kernel without an ambient set fails the drop: %v", err)
	}
	answer(unix.EPERM)
	if !capability_held() {
		t.Errorf("an ambient set that cannot be read reads as not holding the capability")
	}
	if err := capability_drop(); err == nil || !strings.Contains(err.Error(), "clearing the ambient set") {
		t.Errorf("an ambient set that cannot be cleared lets the drop succeed: %v", err)
	}
}

// capability_test_bits reads a /proc status file's capability sets, by the
// name it gives each.
func capability_test_bits(t *testing.T, path string) map[string]uint64 {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	sets := map[string]uint64{}
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		name, value, found := strings.Cut(scanner.Text(), ":")
		if !found || !strings.HasPrefix(name, "Cap") {
			continue
		}
		bits, err := strconv.ParseUint(strings.TrimSpace(value), 16, 64)
		if err != nil {
			t.Fatalf("%s: %s: %v", path, name, err)
		}
		sets[name] = bits
	}
	// CapAmb is missing on a kernel before 4.3, where no set is ambient: a
	// missing set reads as empty.
	for _, name := range []string{"CapInh", "CapPrm", "CapEff", "CapBnd"} {
		if _, found := sets[name]; !found {
			t.Fatalf("%s gives the capability sets %v, without %s", path, sets, name)
		}
	}
	return sets
}

// A kernel before 4.3 has no CapAmb line in a status file: the tests read
// its ambient set as empty rather than stopping.
func TestCapabilityStatusWithoutAmbientLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "status")
	status := "Name:\tmochi-world\nCapInh:\t0000000000000000\nCapPrm:\t0000000000000400\nCapEff:\t0000000000000400\nCapBnd:\t000001ffffffffff\n"
	if err := os.WriteFile(path, []byte(status), 0o600); err != nil {
		t.Fatal(err)
	}
	sets := capability_test_bits(t, path)
	if sets["CapAmb"] != 0 || sets["CapPrm"] != 0x400 || sets["CapBnd"] != 0x1ffffffffff {
		t.Errorf("THE POINT: read %v from a status without CapAmb", sets)
	}
}

// capability_drop takes the bind capability out of every set of every thread,
// the bounding set where the process holds CAP_SETPCAP, and leaves the rest.
// It runs in the tests' own process, which no test needs to bind a port below
// 1024 in: TestMain binds the transport's fixed port, so a second process
// cannot start. An account without capabilities holds nothing to lose, and the
// drop must then succeed all the same.
func TestCapabilityDrop(t *testing.T) {
	// Threads locked to goroutines, so the drop has more than one to reach.
	release := make(chan struct{})
	defer close(release)
	for range 4 {
		go func() {
			runtime.LockOSThread()
			<-release
		}()
	}
	before := capability_test_bits(t, "/proc/self/status")
	if err := capability_drop(); errors.Is(err, syscall.ENOTSUP) {
		t.Skip("the runtime refuses AllThreadsSyscall where cgo is linked, as in make check and -race; the release binaries are built without it")
	} else if err != nil {
		t.Fatal(err)
	}
	tasks, err := filepath.Glob("/proc/self/task/*/status")
	if err != nil || len(tasks) < 2 {
		t.Fatalf("threads %v (%v)", tasks, err)
	}
	bind := uint64(1) << unix.CAP_NET_BIND_SERVICE
	for _, task := range tasks {
		after := capability_test_bits(t, task)
		for _, name := range []string{"CapInh", "CapPrm", "CapEff", "CapAmb"} {
			if after[name]&bind != 0 {
				t.Errorf("%s: %s still holds the bind capability: %x", task, name, after[name])
			}
			if after[name] != before[name]&^bind && name != "CapAmb" {
				t.Errorf("%s: %s is %x, was %x: more than the bind capability changed", task, name, after[name], before[name])
			}
		}
		if before["CapEff"]&(1<<unix.CAP_SETPCAP) != 0 && after["CapBnd"]&bind != 0 {
			t.Errorf("%s: the bounding set still holds the bind capability: %x", task, after["CapBnd"])
		}
		if after["CapBnd"] != before["CapBnd"] && after["CapBnd"] != before["CapBnd"]&^bind {
			t.Errorf("%s: the bounding set is %x, was %x: more than the bind capability changed", task, after["CapBnd"], before["CapBnd"])
		}
	}
}
