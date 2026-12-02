// Mochi world: the world socket's path off Windows.
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// listing_test_sockets points the shared directory's socket and the former
// one at paths in a directory of the test's own, neither of them there, and
// returns them.
func listing_test_sockets(t *testing.T) (string, string) {
	t.Helper()
	directory := t.TempDir()
	current, former := listing_socket_current, listing_socket_former
	listing_socket_current = filepath.Join(directory, "shared", "world.sock")
	listing_socket_former = filepath.Join(directory, "data", "run", "world.sock")
	t.Cleanup(func() { listing_socket_current, listing_socket_former = current, former })
	return listing_socket_current, listing_socket_former
}

// listing_test_lay makes path, and the directories on the way to it.
func listing_test_lay(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
}

// The Mochi server keeps its world socket in a directory it shares with this
// server, outside its data directory, which stays closed to other accounts:
// /run/mochi on Linux, /var/lib/mochi-run on macOS. Released Mochi servers
// keep it in their data directory.
func TestListingSocketDefaults(t *testing.T) {
	want := "/run/mochi/world.sock"
	if runtime.GOOS == "darwin" {
		want = "/var/lib/mochi-run/world.sock"
	}
	if listing_socket_native() != want || listing_socket_current != want {
		t.Errorf("the world socket's default is %q (native %q), want %q", listing_socket_current, listing_socket_native(), want)
	}
	if listing_socket_former != "/var/lib/mochi/run/world.sock" {
		t.Errorf("a released Mochi server's socket is looked for at %q", listing_socket_former)
	}
}

// With [mochi] socket unset the server dials the shared directory's socket,
// and a released Mochi server's only while the shared directory holds none
// and that one is there. [mochi] socket overrides both.
func TestListingSocketFallsBackToAReleasedMochiServer(t *testing.T) {
	current, former := listing_test_sockets(t)
	listing_test_conf(t, "")
	if socket := listing_socket(); socket != current {
		t.Errorf("with neither there the server dials %q, want the shared directory's %q", socket, current)
	}
	listing_test_lay(t, former)
	if socket := listing_socket(); socket != former {
		t.Errorf("with only a released Mochi server's there the server dials %q, want %q", socket, former)
	}
	listing_test_lay(t, current)
	if socket := listing_socket(); socket != current {
		t.Errorf("with both there the server dials %q, want the shared directory's %q", socket, current)
	}
	listing_test_conf(t, "[mochi]\nsocket = /srv/mochi/world.sock\n")
	if socket := listing_socket(); socket != "/srv/mochi/world.sock" {
		t.Errorf("with [mochi] socket set the server dials %q", socket)
	}
}

// A shared directory this account may not look into is the Mochi server's
// all the same: the server dials into it, and the refusal names it, rather
// than a released server's socket that is not the one in use.
func TestListingSocketKeepsASharedDirectoryItCannotSearch(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root searches any directory")
	}
	current, former := listing_test_sockets(t)
	listing_test_conf(t, "")
	listing_test_lay(t, former)
	if err := os.MkdirAll(filepath.Dir(current), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Dir(current), 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Dir(current), 0700) })
	if socket := listing_socket(); socket != current {
		t.Errorf("with the shared directory closed the server dials %q, want %q", socket, current)
	}
}
