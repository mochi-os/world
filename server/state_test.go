// Mochi world: moving the server's state tests
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TestStateMoves: the Windows default for [world] data and [acme] cache moved
// from the Unix path, which resolved to C:\var\lib\mochi-world, into
// ProgramData, so an install upgraded across it left its listing id and its
// certificates behind: listed as a new server, and asking for certificates it
// held. They move once, into a directory the server has not yet run in, and
// only for the keys still at their default.
func TestStateMoves(t *testing.T) {
	lay := func(t *testing.T, directory string, names ...string) {
		t.Helper()
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, name := range names {
			if err := os.WriteFile(filepath.Join(directory, name), []byte(directory+"/"+name), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	// holds reports whether directory holds name, laid in origin.
	holds := func(directory string, name string, origin string) bool {
		content, err := os.ReadFile(filepath.Join(directory, name))
		return err == nil && string(content) == origin+"/"+name
	}
	places := func(t *testing.T) (string, string) {
		root := t.TempDir()
		return filepath.Join(root, "var", "lib", "mochi-world"), filepath.Join(root, "ProgramData", "Mochi", "world")
	}
	everything := []string{"world.id", "acme_account+key", "example.org"}

	t.Run("both keys at their defaults", func(t *testing.T) {
		previous, current := places(t)
		lay(t, previous, everything...)
		moved, err := state_migrate(previous, current, "", "")
		if err != nil || moved != 3 {
			t.Fatalf("moved %d, %v; want all three", moved, err)
		}
		for _, name := range everything {
			if !holds(current, name, previous) {
				t.Errorf("%s did not arrive", name)
			}
		}
		if _, err := os.Stat(previous); !os.IsNotExist(err) {
			t.Errorf("the emptied directory is still there: %v", err)
		}
		if moved, err := state_migrate(previous, current, "", ""); err != nil || moved != 0 {
			t.Errorf("the next start moved %d, %v; want nothing", moved, err)
		}
	})
	t.Run("a server that has run in the new directory", func(t *testing.T) {
		previous, current := places(t)
		lay(t, previous, everything...)
		lay(t, current, "world.id")
		if moved, err := state_migrate(previous, current, "", ""); err != nil || moved != 0 {
			t.Errorf("moved %d, %v; want nothing", moved, err)
		}
		if !holds(current, "world.id", current) {
			t.Error("the listing id the server made was replaced")
		}
		for _, name := range everything {
			if !holds(previous, name, previous) {
				t.Errorf("%s left the old directory", name)
			}
		}
	})
	t.Run("an entry the server has made since", func(t *testing.T) {
		previous, current := places(t)
		lay(t, previous, everything...)
		lay(t, current, "acme_account+key")
		if moved, err := state_migrate(previous, current, "", ""); err != nil || moved != 2 {
			t.Errorf("moved %d, %v; want the two the new directory lacks", moved, err)
		}
		if !holds(current, "acme_account+key", current) {
			t.Error("the account key the server made was replaced")
		}
		if !holds(previous, "acme_account+key", previous) {
			t.Error("the old account key went, and with it the directory that held it")
		}
	})
	for _, c := range []struct {
		name        string
		data, cache string
		arrive      []string
		stay        []string
	}{
		{"[world] data set", "/srv/world", "", []string{"acme_account+key", "example.org"}, []string{"world.id"}},
		{"[acme] cache set", "", "/srv/certificates", []string{"world.id"}, []string{"acme_account+key", "example.org"}},
		{"both set", "/srv/world", "/srv/certificates", nil, everything},
	} {
		t.Run(c.name, func(t *testing.T) {
			previous, current := places(t)
			lay(t, previous, everything...)
			if moved, err := state_migrate(previous, current, c.data, c.cache); err != nil || moved != len(c.arrive) {
				t.Errorf("moved %d, %v; want %d", moved, err, len(c.arrive))
			}
			for _, name := range c.arrive {
				if !holds(current, name, previous) {
					t.Errorf("%s did not arrive", name)
				}
			}
			for _, name := range c.stay {
				if !holds(previous, name, previous) {
					t.Errorf("%s moved, though its key names where it lives", name)
				}
			}
		})
	}
	t.Run("nothing there before", func(t *testing.T) {
		previous, current := places(t)
		if moved, err := state_migrate(previous, current, "", ""); err != nil || moved != 0 {
			t.Errorf("moved %d, %v; want nothing", moved, err)
		}
	})
}
