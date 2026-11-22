// Mochi world: carrying the listing id over tests
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package main

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestStateMigrates: the Windows default for [world] data and [acme] cache
// moved from the Unix path, which resolved to C:\var\lib\mochi-world, into
// ProgramData. What an earlier release kept there inherits the drive root's
// entry letting any local account change it, so only the listing id is
// carried, copied and only in the form core takes; the certificates and the
// ACME account are left for autocert to replace, and the old directory is not
// changed.
func TestStateMigrates(t *testing.T) {
	id := "0123456789abcdefghijklmnopqrstuv"
	other := "vutsrqponmlkjihgfedcba9876543210"
	// places makes the new directory, as state_prepare does before the copy,
	// and lays the old one with an earlier release's files and world.id
	// holding identity.
	places := func(t *testing.T, identity string) (string, string) {
		t.Helper()
		root := t.TempDir()
		previous := filepath.Join(root, "var", "lib", "mochi-world")
		current := filepath.Join(root, "ProgramData", "Mochi", "world")
		for _, directory := range []string{previous, current} {
			if err := os.MkdirAll(directory, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		for _, name := range []string{"acme_account+key", "acme_account.key", "example.org", "example.org+rsa"} {
			if err := os.WriteFile(filepath.Join(previous, name), []byte(name), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if identity != "" {
			if err := os.WriteFile(filepath.Join(previous, "world.id"), []byte(identity), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return previous, current
	}
	// snapshot is every entry under directory with its mode and content.
	snapshot := func(t *testing.T, directory string) map[string]string {
		t.Helper()
		found := map[string]string{}
		err := filepath.WalkDir(directory, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			status, err := entry.Info()
			if err != nil {
				return err
			}
			content := ""
			if status.Mode().IsRegular() {
				data, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				content = string(data)
			}
			found[path] = status.Mode().String() + " " + content
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return found
	}
	// holds is the names current holds.
	holds := func(t *testing.T, current string) []string {
		t.Helper()
		entries, err := os.ReadDir(current)
		if err != nil {
			t.Fatal(err)
		}
		names := []string{}
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		return names
	}

	t.Run("a valid id", func(t *testing.T) {
		previous, current := places(t, id+"\r\n")
		before := snapshot(t, previous)
		copied, err := state_migrate(previous, current, "")
		if err != nil || !copied {
			t.Fatalf("copied %v, %v; want the id copied", copied, err)
		}
		content, err := os.ReadFile(filepath.Join(current, "world.id"))
		if err != nil || string(content) != id+"\n" {
			t.Errorf("the new world.id holds %q, %v; want %q", content, err, id+"\n")
		}
		if status, err := os.Stat(filepath.Join(current, "world.id")); err != nil || status.Mode().Perm() != 0o600 {
			t.Errorf("the new world.id is %v, %v; want 0600", status.Mode(), err)
		}
		if names := holds(t, current); len(names) != 1 || names[0] != "world.id" {
			t.Errorf("the new directory holds %v; want world.id alone, the certificates and the ACME account left behind", names)
		}
		if after := snapshot(t, previous); !maps.Equal(before, after) {
			t.Errorf("the old directory changed: %v, then %v", before, after)
		}
	})
	t.Run("an id the new directory already holds", func(t *testing.T) {
		previous, current := places(t, id)
		if err := os.WriteFile(filepath.Join(current, "world.id"), []byte(other+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		before := snapshot(t, previous)
		if copied, err := state_migrate(previous, current, ""); err != nil || copied {
			t.Errorf("copied %v, %v; want nothing", copied, err)
		}
		if content, err := os.ReadFile(filepath.Join(current, "world.id")); err != nil || string(content) != other+"\n" {
			t.Errorf("the id the server made was replaced by %q, %v", content, err)
		}
		if after := snapshot(t, previous); !maps.Equal(before, after) {
			t.Errorf("the old directory changed: %v, then %v", before, after)
		}
	})
	for _, c := range []struct {
		name     string
		identity string
		lay      func(t *testing.T, previous string)
	}{
		{"an id core refuses", strings.Repeat("A", 32), nil},
		{"an id too short", id[:31], nil},
		{"an oversized file", id + strings.Repeat(" ", state_identity_most), nil},
		{"a directory", "", func(t *testing.T, previous string) {
			if err := os.Mkdir(filepath.Join(previous, "world.id"), 0o700); err != nil {
				t.Fatal(err)
			}
		}},
		{"no id", "", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			previous, current := places(t, c.identity)
			if c.lay != nil {
				c.lay(t, previous)
			}
			before := snapshot(t, previous)
			if copied, err := state_migrate(previous, current, ""); err != nil || copied {
				t.Errorf("copied %v, %v; want it ignored", copied, err)
			}
			if names := holds(t, current); len(names) != 0 {
				t.Errorf("the new directory holds %v; want nothing", names)
			}
			if after := snapshot(t, previous); !maps.Equal(before, after) {
				t.Errorf("the old directory changed: %v, then %v", before, after)
			}
		})
	}
	t.Run("[world] data set", func(t *testing.T) {
		previous, current := places(t, id)
		before := snapshot(t, previous)
		if copied, err := state_migrate(previous, current, "/srv/world"); err != nil || copied {
			t.Errorf("copied %v, %v; want nothing, the key naming where the id lives", copied, err)
		}
		if names := holds(t, current); len(names) != 0 {
			t.Errorf("the new directory holds %v; want nothing", names)
		}
		if after := snapshot(t, previous); !maps.Equal(before, after) {
			t.Errorf("the old directory changed: %v, then %v", before, after)
		}
	})
}

// TestStateTrusted: what a Windows state directory holds may be owned by
// SYSTEM, the Administrators group or the server's own account; an entry any
// other account owns was planted, and an owner no SID names is no one's.
func TestStateTrusted(t *testing.T) {
	account := "S-1-5-21-1004336348-1177238915-682003330-1001"
	for _, c := range []struct {
		owner   string
		account string
		want    bool
	}{
		{"S-1-5-18", account, true},     // SYSTEM
		{"S-1-5-32-544", account, true}, // Administrators
		{account, account, true},
		{"S-1-5-21-1004336348-1177238915-682003330-1002", account, false},
		{"S-1-5-32-545", account, false}, // Users
		{"S-1-5-11", account, false},     // Authenticated Users
		{"S-1-1-0", account, false},      // Everyone
		{"S-1-3-4", account, false},      // OWNER RIGHTS
		{"", "", false},
	} {
		if got := state_trusted(c.owner, c.account); got != c.want {
			t.Errorf("state_trusted(%q, %q) = %v, want %v", c.owner, c.account, got, c.want)
		}
	}
}

// TestStateDescriptor: the Windows state directories were locked to SYSTEM and
// Administrators alone, so a server run as another account locked itself out
// of its own listing id and certificates; that account is named beside them.
// OWNER RIGHTS is granted only the right to read the descriptor, so a local
// account that made the directory or planted a file in it holds nothing over
// it as its owner.
func TestStateDescriptor(t *testing.T) {
	base := "D:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;RC;;;OW)"
	if got := state_descriptor("S-1-5-18"); got != base {
		t.Errorf("as LocalSystem the descriptor is %q, want %q", got, base)
	}
	account := "S-1-5-21-1004336348-1177238915-682003330-1001"
	if got := state_descriptor(account); got != base+"(A;OICI;FA;;;"+account+")" {
		t.Errorf("as %s the descriptor is %q, want it given full control and an owner only the right to read it", account, got)
	}
}
