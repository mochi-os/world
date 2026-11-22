// Mochi world: moving the server's state tests
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestStateMoves: the Windows default for [world] data and [acme] cache moved
// from the Unix path, which resolved to C:\var\lib\mochi-world, into
// ProgramData, so an install upgraded across it left its listing id and its
// certificates behind: listed as a new server, and asking for certificates it
// held. They move once, and only for the keys still at their default. Any local
// account may make the old path, so the move refuses a linked path, moves only
// regular files it names, and is marked done in the new directory rather than
// judged by world.id, which a server that is not listed never writes.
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
	finished := func(current string) bool {
		_, err := os.Lstat(filepath.Join(current, state_marker))
		return err == nil
	}
	// The temporary directory resolved, so the path's own components are
	// plain directories wherever the test runs.
	places := func(t *testing.T) (string, string, string) {
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		return root, filepath.Join(root, "var", "lib", "mochi-world"), filepath.Join(root, "ProgramData", "Mochi", "world")
	}
	hosts := []string{"example.org"}
	everything := []string{"world.id", "acme_account+key", "example.org"}

	t.Run("both keys at their defaults", func(t *testing.T) {
		_, previous, current := places(t)
		lay(t, previous, everything...)
		moved, err := state_migrate(previous, current, "", "", hosts)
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
		if !finished(current) {
			t.Error("the finished move was not marked")
		}
		if moved, err := state_migrate(previous, current, "", "", hosts); err != nil || moved != 0 {
			t.Errorf("the next start moved %d, %v; want nothing", moved, err)
		}
	})
	t.Run("a server that has run in the new directory", func(t *testing.T) {
		_, previous, current := places(t)
		lay(t, previous, everything...)
		lay(t, current, "world.id")
		if moved, err := state_migrate(previous, current, "", "", hosts); err != nil || moved != 2 {
			t.Errorf("moved %d, %v; want the two the new directory lacks", moved, err)
		}
		if !holds(current, "world.id", current) {
			t.Error("the listing id the server made was replaced")
		}
		if !holds(previous, "world.id", previous) {
			t.Error("the old listing id left the old directory")
		}
		for _, name := range []string{"acme_account+key", "example.org"} {
			if !holds(current, name, previous) {
				t.Errorf("%s did not arrive", name)
			}
		}
	})
	t.Run("an entry the server has made since", func(t *testing.T) {
		_, previous, current := places(t)
		lay(t, previous, everything...)
		lay(t, current, "acme_account+key")
		if moved, err := state_migrate(previous, current, "", "", hosts); err != nil || moved != 2 {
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
			_, previous, current := places(t)
			lay(t, previous, everything...)
			if moved, err := state_migrate(previous, current, c.data, c.cache, hosts); err != nil || moved != len(c.arrive) {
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
	t.Run("nothing there before, then a directory planted", func(t *testing.T) {
		_, previous, current := places(t)
		if moved, err := state_migrate(previous, current, "", "", hosts); err != nil || moved != 0 {
			t.Errorf("moved %d, %v; want nothing", moved, err)
		}
		if !finished(current) {
			t.Fatal("a start that found nothing to move left the move open")
		}
		lay(t, previous, everything...)
		if moved, err := state_migrate(previous, current, "", "", hosts); err != nil || moved != 0 {
			t.Errorf("moved %d, %v from a directory made after the move was done; want nothing", moved, err)
		}
		for _, name := range everything {
			if !holds(previous, name, previous) {
				t.Errorf("%s left the directory made after the move was done", name)
			}
		}
	})
	// A local account plants a link at the old path or above it, pointing at
	// a directory of the server's choosing to empty into the new one.
	for _, c := range []struct {
		name string
		link func(t *testing.T, root string) string // lays the link and returns the directory it reaches
	}{
		{"a linked old directory", func(t *testing.T, root string) string {
			if err := os.MkdirAll(filepath.Join(root, "var", "lib"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(root, "elsewhere"), filepath.Join(root, "var", "lib", "mochi-world")); err != nil {
				t.Fatal(err)
			}
			return filepath.Join(root, "elsewhere")
		}},
		{"a linked parent", func(t *testing.T, root string) string {
			if err := os.Symlink(filepath.Join(root, "elsewhere"), filepath.Join(root, "var")); err != nil {
				t.Fatal(err)
			}
			return filepath.Join(root, "elsewhere", "lib", "mochi-world")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, previous, current := places(t)
			reached := c.link(t, root)
			lay(t, reached, everything...)
			moved, err := state_migrate(previous, current, "", "", hosts)
			if err == nil || !strings.Contains(err.Error(), "refused") || moved != 0 {
				t.Errorf("moved %d, %v; want the path refused", moved, err)
			}
			for _, name := range everything {
				if !holds(reached, name, reached) {
					t.Errorf("%s left the directory the link reached", name)
				}
			}
			if finished(current) {
				t.Error("a refused move was marked done")
			}
		})
	}
	t.Run("a link inside", func(t *testing.T) {
		root, previous, current := places(t)
		lay(t, root, "secret")
		lay(t, previous, "world.id", "example.org")
		if err := os.Symlink(filepath.Join(root, "secret"), filepath.Join(previous, "acme_account+key")); err != nil {
			t.Fatal(err)
		}
		if moved, err := state_migrate(previous, current, "", "", hosts); err != nil || moved != 2 {
			t.Errorf("moved %d, %v; want the two regular files", moved, err)
		}
		if _, err := os.Lstat(filepath.Join(current, "acme_account+key")); !os.IsNotExist(err) {
			t.Errorf("the link moved in: %v", err)
		}
		if !holds(root, "secret", root) {
			t.Error("the file the link named was moved")
		}
	})
	t.Run("only the files it names", func(t *testing.T) {
		_, previous, current := places(t)
		lay(t, previous, append([]string{"planted", "acme_account.key"}, everything...)...)
		if err := os.MkdirAll(filepath.Join(previous, "example.org+rsa"), 0o700); err != nil {
			t.Fatal(err)
		}
		if moved, err := state_migrate(previous, current, "", "", []string{"EXAMPLE.org"}); err != nil || moved != 4 {
			t.Errorf("moved %d, %v; want both account keys, the certificate and the listing id", moved, err)
		}
		for _, name := range append([]string{"acme_account.key"}, everything...) {
			if !holds(current, name, previous) {
				t.Errorf("%s did not arrive", name)
			}
		}
		if !holds(previous, "planted", previous) {
			t.Error("a file of no name the server keeps moved")
		}
		if status, err := os.Lstat(filepath.Join(previous, "example.org+rsa")); err != nil || !status.IsDir() {
			t.Errorf("a directory under a name the server keeps moved: %v", err)
		}
	})
	t.Run("a move cut short", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root renames out of a directory it cannot write")
		}
		_, previous, current := places(t)
		lay(t, previous, everything...)
		if err := os.Chmod(previous, 0o500); err != nil {
			t.Fatal(err)
		}
		if _, err := state_migrate(previous, current, "", "", hosts); err == nil {
			t.Error("a move that could not rename reported no error")
		}
		if finished(current) {
			t.Error("a move cut short was marked done")
		}
		if err := os.Chmod(previous, 0o700); err != nil {
			t.Fatal(err)
		}
		// As a start that stopped after its first rename leaves it.
		if err := os.Rename(filepath.Join(previous, "acme_account+key"), filepath.Join(current, "acme_account+key")); err != nil {
			t.Fatal(err)
		}
		if moved, err := state_migrate(previous, current, "", "", hosts); err != nil || moved != 2 {
			t.Errorf("the next start moved %d, %v; want the two left", moved, err)
		}
		for _, name := range everything {
			if !holds(current, name, previous) {
				t.Errorf("%s did not arrive", name)
			}
		}
		if !finished(current) {
			t.Error("the resumed move was not marked done")
		}
	})
}

// TestStateNames: the move names what autocert caches under for each [acme]
// host - lower case, as it looks a handshake's name up - and world.id last, so
// the new directory holds no listing id until the rest is in.
func TestStateNames(t *testing.T) {
	names := state_names("", "", []string{"Example.ORG", "b.example.", "", "../escape"})
	for _, name := range []string{"acme_account+key", "acme_account.key", "example.org", "example.org+rsa", "b.example", "b.example+rsa"} {
		if !slices.Contains(names, name) {
			t.Errorf("%v lacks %s", names, name)
		}
	}
	for _, name := range names {
		if filepath.Base(name) != name || name == "" {
			t.Errorf("%v holds %q, not one file name", names, name)
		}
	}
	if names[len(names)-1] != "world.id" {
		t.Errorf("%v does not end in world.id", names)
	}
}

// TestStateDescriptor: the Windows state directories were locked to SYSTEM and
// Administrators alone, so a server run as another account locked itself out
// of its own listing id and certificates; that account is named beside them.
func TestStateDescriptor(t *testing.T) {
	base := "D:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
	if got := state_descriptor("S-1-5-18"); got != base {
		t.Errorf("as LocalSystem the descriptor is %q, want %q", got, base)
	}
	account := "S-1-5-21-1004336348-1177238915-682003330-1001"
	if got := state_descriptor(account); got != base+"(A;OICI;FA;;;"+account+")" {
		t.Errorf("as %s the descriptor is %q, which does not give it full control", account, got)
	}
}
