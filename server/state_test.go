// Mochi world: carrying the listing id over tests
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math/bits"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf16"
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

	// opened is an opener that counts its opens of path.
	opened := func(count *int) func(string) (*os.File, error) {
		return func(path string) (*os.File, error) {
			*count++
			return os.Open(path)
		}
	}

	t.Run("a valid id", func(t *testing.T) {
		previous, current := places(t, id+"\r\n")
		before := snapshot(t, previous)
		copied, err := state_migrate(previous, current, "", os.Open)
		if err != nil || !copied {
			t.Fatalf("copied %v, %v; want the id copied", copied, err)
		}
		content, err := os.ReadFile(filepath.Join(current, "world.id"))
		if err != nil || string(content) != id+"\n" {
			t.Errorf("the new world.id holds %q, %v; want %q", content, err, id+"\n")
		}
		// Windows keeps no mode: the directory's lock decides who may read it.
		if status, err := os.Stat(filepath.Join(current, "world.id")); err != nil || status.Mode().Perm() != 0o600 && runtime.GOOS != "windows" {
			t.Errorf("the new world.id is %v, %v; want 0600", status.Mode(), err)
		}
		if names := holds(t, current); len(names) != 1 || names[0] != "world.id" {
			t.Errorf("the new directory holds %v; want world.id alone, the certificates and the ACME account left behind", names)
		}
		if after := snapshot(t, previous); !maps.Equal(before, after) {
			t.Errorf("the old directory changed: %v, then %v", before, after)
		}
	})
	// The old path is one any local account may make, so it is not opened at
	// all once the server has an id of its own, as it was at every start.
	t.Run("an id the new directory already holds", func(t *testing.T) {
		previous, current := places(t, id)
		if err := os.WriteFile(filepath.Join(current, "world.id"), []byte(other+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		before := snapshot(t, previous)
		count := 0
		if copied, err := state_migrate(previous, current, "", opened(&count)); err != nil || copied {
			t.Errorf("copied %v, %v; want nothing", copied, err)
		}
		if count != 0 {
			t.Errorf("the old world.id was opened %d times; want it left unopened", count)
		}
		if content, err := os.ReadFile(filepath.Join(current, "world.id")); err != nil || string(content) != other+"\n" {
			t.Errorf("the id the server made was replaced by %q, %v", content, err)
		}
		if after := snapshot(t, previous); !maps.Equal(before, after) {
			t.Errorf("the old directory changed: %v, then %v", before, after)
		}
	})
	// The opener's refusal of world.id itself, a link or a foreign owner on
	// Windows, is reported and nothing is carried.
	t.Run("a refused file", func(t *testing.T) {
		previous, current := places(t, id)
		refusal := errors.New("refused: a junction")
		refuse := func(string) (*os.File, error) { return nil, refusal }
		if copied, err := state_migrate(previous, current, "", refuse); !errors.Is(err, refusal) || copied {
			t.Errorf("copied %v, %v; want the refusal reported", copied, err)
		}
		if names := holds(t, current); len(names) != 0 {
			t.Errorf("the new directory holds %v; want nothing", names)
		}
	})
	// A refusal of a directory on the way, a link or one another account
	// made, as any local account may make C:\var, or one the server may not
	// open, is no id to carry, and nothing is said (#547): its remedy, to
	// rename aside and make again a directory that may be another program's,
	// came at every start.
	t.Run("a directory on the way refused", func(t *testing.T) {
		previous, current := places(t, id)
		way := filepath.Dir(filepath.Dir(previous))
		for _, refusal := range []error{
			state_refusal(way, "", false, state_mallory, `HOST\mallory`, func(string) bool { return false }, state_along),
			state_refusal(way, "", true, "", "", nil, state_along),
			&state_entitlement{path: way, reason: "refused: " + way + " lets HOST\\mallory delete it"},
			&fs.PathError{Op: "open", Path: way, Err: fs.ErrPermission},
		} {
			refuse := func(string) (*os.File, error) { return nil, state_unreached(way, refusal) }
			if copied, err := state_migrate(previous, current, "", refuse); err != nil || copied {
				t.Errorf("%v: copied %v, %v; want nothing carried and nothing said", refusal, copied, err)
			}
		}
		other := errors.New("the device is not ready")
		if err := state_unreached(way, other); err != other {
			t.Errorf("another failure on the way: %v, want it as it is", err)
		}
		if names := holds(t, current); len(names) != 0 {
			t.Errorf("the new directory holds %v; want nothing", names)
		}
	})
	for _, c := range []struct {
		name     string
		identity string
		lay      func(t *testing.T, previous string)
		refused  bool
	}{
		{"an id core refuses", strings.Repeat("A", 32), nil, false},
		{"an id too short", id[:31], nil, false},
		{"an oversized file", id + strings.Repeat(" ", state_identity_most), nil, false},
		{"a directory", "", func(t *testing.T, previous string) {
			if err := os.Mkdir(filepath.Join(previous, "world.id"), 0o700); err != nil {
				t.Fatal(err)
			}
		}, true},
		// A device reads as anything at all: an endless run of zeros here.
		{"a device", "", func(t *testing.T, previous string) {
			if runtime.GOOS == "windows" {
				t.Skip("no /dev/zero")
			}
			if err := os.Symlink("/dev/zero", filepath.Join(previous, "world.id")); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"no id", "", nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			previous, current := places(t, c.identity)
			if c.lay != nil {
				c.lay(t, previous)
			}
			before := snapshot(t, previous)
			if copied, err := state_migrate(previous, current, "", os.Open); (err != nil) != c.refused || copied {
				t.Errorf("copied %v, %v; want it ignored, refused %v", copied, err, c.refused)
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
		if copied, err := state_migrate(previous, current, "/srv/world", os.Open); err != nil || copied {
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

// state_judging is a judge trusting what state_trusted accepts for accounts,
// and naming each SID as names does, "" for one it leaves out.
func state_judging(accounts []string, names map[string]string) state_judge {
	return state_judge{
		trusted: func(identity string) bool { return state_trusted(identity, accounts) },
		name:    func(identity string) string { return names[identity] },
	}
}

// state_owned is the refusal of path for being owned by account, naming the
// remedy that replaces it, never one changing its owner, by where it is,
// place: a directory on the way renamed aside and made again, with what the
// operator recognises in it written anew, never copied from it, and a drive's
// root left for another drive. A file is moved out by the server, and names
// its reason alone until then (state_relocated), as a state directory is
// (state_out).
func state_owned(path string, account string, place int) string {
	reason := "refused: " + path + " is owned by " + account + ", not " + state_trustees
	parent, name, err := state_parent(path)
	switch {
	case err != nil || name == "":
		return reason + "; a drive's root cannot be replaced: use one on another drive, then start Mochi World"
	case place == state_along:
		return reason + `; rename it aside and make it again from an elevated command prompt with: ren "` + path + `" "` + name + `-replaced-0", then: mkdir "` + path + `"; then move back into it, as it is, any state directory of Mochi World's it held, which keeps its permissions, and write into it anew only the files you recognise, with what they should hold, never copying a file or a directory from the one renamed aside, which the account that owns it can still change; then start Mochi World`
	}
	// A file is moved out by the server once judged: the reason alone until
	// then (state_relocated).
	return reason + parent[:0]
}

// state_relocated is the refusal of path, a file the operator named that
// account owns, which the server moved into the first directory made for
// one in the holding directory beside it, with the command that copies back
// the copy the server made of it there, which no other account can change
// (#544), every name in it the operator's or the server's.
func state_relocated(path string, account string) string {
	_, name, _ := state_parent(path)
	place := state_shelter_test + `\0`
	frozen := place + `\` + name + "-checked"
	return "refused: " + path + " is owned by " + account + ", not " + state_trustees + "; Mochi World moved it into " + place + ", which only SYSTEM, Administrators and the server's accounts can change: " + state_delete_test(place) + "; or if you put it there yourself, check \"" + frozen + "\", the copy Mochi World made of what it held, then copy that back from an elevated command prompt, which makes Administrators its owner, with: copy \"" + frozen + "\" \"" + path + "\"; then start Mochi World"
}

// state_kept_test is ini_kept's remedy for path, world.conf or its default
// the server's accounts own, refused for its permissions or other names, in
// the tests: the server moved it into the first directory made in the
// holding directory beside it, which no other account can change, and the
// operator checks it there and copies it back, deleting and renaming
// nothing at its path.
func state_kept_test(path string) string {
	_, name, _ := state_parent(path)
	place := state_shelter_test + `\0`
	frozen := place + `\` + name + `-checked`
	return `Mochi World moved it into ` + place + `, which only SYSTEM, Administrators and the server's accounts can change, and copied what it held there: check "` + frozen + `", then from an elevated cmd prompt: copy "` + frozen + `" "` + path + `"; then start Mochi World`
}

// state_delete_test is how a refusal says to delete place, a directory the
// server made for what it moved, and all it holds: never by the name of
// what it moved, which another account chose, and through cmd's rmdir,
// which removes a link it meets as itself.
func state_delete_test(place string) string {
	return `delete it with: cmd /c rmdir /s /q "` + place + `"`
}

// state_restarted is want, the refusal of something in the old directory a
// first lock replaces, with the restart its remedy is followed after: a
// handle another account opened before the lock could still put a link
// where it is.
// A move out of the state directory renames whatever is there as itself, and
// is left as it is.
func state_restarted(want string) string {
	before, remedy, found := strings.Cut(want, "; ")
	if !found || strings.HasPrefix(remedy, "Mochi World moved") {
		return want
	}
	return before + "; restart the computer first, then " + remedy
}

// state_unnamed is the refusal of path, owned by account, in directory, a
// state directory holding what the server does not write, judged before
// anything changes: one that names no command.
func state_unnamed(directory string, path string, account string) string {
	return "refused: " + path + " is not the server's: it is owned by " + account + "; " + directory + " holds what the server does not write, so no command is named for what it holds: set [world] data in world.conf to a directory of its own, then start Mochi World"
}

// state_unmoved is state_removal's refusal of path, not the server's for why,
// before the server moves it: the reason alone.
func state_unmoved(path string, why string) string {
	return "refused: " + path + " is not the server's: " + why
}

// state_shelter_test is the directory state_shelter makes for the tests'
// state directories in C:\ProgramData\Mochi.
const state_shelter_test = `C:\ProgramData\Mochi\mochi-world-removed-` + state_unique_test

// state_outside is the refusal of a start that moved path, not the server's
// for why, into the first directory made for one in state_shelter_test.
func state_outside(path string, why string) string {
	return state_out("refused: "+path+" is not the server's: "+why, path)
}

// state_out is reason, the refusal of path, which the server moved into the
// first directory made for one in state_shelter_test (state_announced).
func state_out(reason string, _ string) string {
	return state_into(reason, state_shelter_test+`\0`)
}

// state_into is reason, with the server's move into place, and what the
// operator does with it, naming no command.
func state_into(reason string, place string) string {
	return reason + "; Mochi World moved it into " + place + ", which only SYSTEM, Administrators and the server's accounts can change: " + state_delete_test(place) + "; or if you put it there yourself, write it anew from an elevated command prompt, which makes Administrators its owner, with what it should hold, " + state_unchanged + "; then start Mochi World"
}

// state_uprooted is reason, the refusal of a state directory the server
// moved into place: never copied back itself, which would bring back
// whatever its maker put in it, only the files the operator recognises, into
// the new directory the next start makes.
func state_uprooted(reason string, place string) string {
	return reason + "; Mochi World moved it into " + place + ", which only SYSTEM, Administrators and the server's accounts can change: " + state_delete_test(place) + "; or if it is yours, start Mochi World, which makes a new directory, stop it, and write into the new directory anew from an elevated command prompt only the files you recognise (such as world.id), with what they should hold, " + state_unchanged + "; then start Mochi World"
}

// state_housed is reason, the refusal of a directory below a state directory
// the server moved into place, a junction among them: made again, and only
// the files the operator recognises written anew in it.
func state_housed(reason string, place string) string {
	return reason + "; Mochi World moved it into " + place + ", which only SYSTEM, Administrators and the server's accounts can change: " + state_delete_test(place) + "; or if it is yours, make it again from an elevated command prompt and write into it anew only the files you recognise, with what they should hold, " + state_unchanged + "; then start Mochi World"
}

// TestStateTrusted: what a Windows state directory holds, and every directory
// on the way to it or to the configuration, may be owned by, and grant rights
// to, SYSTEM, the Administrators group, TrustedInstaller, which owns much of
// Windows and the root of the system drive, the server's own account or the
// account the installed service runs as. OWNER RIGHTS and CREATOR OWNER stand
// in an entry for the owner and the creator, and no account holds them.
// CREATOR GROUP becomes the creator's primary group, which may be any group,
// so it is not trusted. Any other account was planted, a member of
// Administrators included, and an owner no SID names is no one's.
func TestStateTrusted(t *testing.T) {
	account := "S-1-5-21-1004336348-1177238915-682003330-1001"
	service := "S-1-5-80-1661659987-495270483-775816929-3625283894-1544851028" // NT SERVICE\mochi-world
	accounts := []string{account, service}
	for _, c := range []struct {
		owner    string
		accounts []string
		want     bool
	}{
		{"S-1-5-18", accounts, true},     // SYSTEM
		{"S-1-5-32-544", accounts, true}, // Administrators
		{"S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464", nil, true}, // TrustedInstaller
		{"S-1-3-4", nil, true},       // OWNER RIGHTS
		{"S-1-3-0", nil, true},       // CREATOR OWNER
		{"S-1-3-1", accounts, false}, // CREATOR GROUP
		{account, accounts, true},
		{service, accounts, true},
		{service, []string{account}, false},
		{"S-1-5-21-1004336348-1177238915-682003330-1002", accounts, false},
		{"S-1-5-32-545", accounts, false}, // Users
		{"S-1-5-11", accounts, false},     // Authenticated Users
		{"S-1-1-0", accounts, false},      // Everyone
		{"S-1-3-2", accounts, false},      // CREATOR OWNER SERVER
		{"S-1-5-32-547", accounts, false}, // Power Users
		{"", accounts, false},
		{"", []string{""}, false},
	} {
		if got := state_trusted(c.owner, c.accounts); got != c.want {
			t.Errorf("state_trusted(%q, %q) = %v, want %v", c.owner, c.accounts, got, c.want)
		}
	}
}

// TestStateDescriptor: the Windows state directories were locked to SYSTEM and
// Administrators alone, so a server run as another account locked itself out
// of its own listing id and certificates, and then to the running account
// alone, so an administrator's run locked out the service. The running
// account and the service's are both named, once each, beside them; LocalSystem
// is SY already. OWNER RIGHTS is granted only the right to read the
// descriptor, so a local account that made the directory or planted a file in
// it holds nothing over it as its owner.
func TestStateDescriptor(t *testing.T) {
	base := "D:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;RC;;;OW)"
	administrator := "S-1-5-21-1004336348-1177238915-682003330-1001"
	service := "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"
	for _, c := range []struct {
		name     string
		accounts []string
		want     string
	}{
		{"the service as LocalSystem", []string{"S-1-5-18", "S-1-5-18"}, base},
		{"no account read", []string{"", ""}, base},
		{"the service as its own account", []string{service, service}, base + "(A;OICI;FA;;;" + service + ")"},
		{"an administrator, the service as LocalSystem", []string{administrator, "S-1-5-18"}, base + "(A;OICI;FA;;;" + administrator + ")"},
		{"an administrator, the service as its own account", []string{administrator, service}, base + "(A;OICI;FA;;;" + administrator + ")(A;OICI;FA;;;" + service + ")"},
		{"an administrator, the service not installed", []string{administrator, ""}, base + "(A;OICI;FA;;;" + administrator + ")"},
	} {
		if got := state_descriptor(c.accounts); got != c.want {
			t.Errorf("%s: the descriptor is %q, want %q", c.name, got, c.want)
		}
	}
}

// TestStateRefusal: a state directory, or an entry at its top level, that is
// a link or a junction is refused, the directory itself as well as what it
// holds: a released installer made the directory with ProgramData's entry
// letting any local account write to it, which is enough to make an empty one
// a junction, and the lock and the keys then went where it led. Refusing the
// directory names the setting to use instead. An owner the judge does not
// trust is refused, named, with the accounts it would trust, the service's
// among them, and the command that makes Administrators its owner. A member
// of Administrators is refused like any other account.
func TestStateRefusal(t *testing.T) {
	state_known(t)
	accounts := []string{"S-1-5-21-1004336348-1177238915-682003330-1001"}
	trusted := state_judging(accounts, nil).trusted
	other := "S-1-5-21-1004336348-1177238915-682003330-1002"
	directory := `C:\ProgramData\Mochi\world`
	entry := directory + `\world.id`
	if err := state_refusal(directory, "[world] data", false, "S-1-5-18", "", trusted, state_atop); err != nil {
		t.Errorf("SYSTEM's directory is refused: %v", err)
	}
	if err := state_refusal(entry, "", false, accounts[0], "", trusted, state_below); err != nil {
		t.Errorf("the server's own file is refused: %v", err)
	}
	if err := state_refusal(directory, "[world] data", true, "S-1-5-18", "", trusted, state_atop); err == nil || !strings.Contains(err.Error(), directory+" is a link or a junction") || !strings.Contains(err.Error(), "set [world] data in world.conf") {
		t.Errorf("a junction at the directory, owned by SYSTEM: %v, want it refused, naming [world] data", err)
	}
	if err := state_refusal(directory, "[world] data and [acme] cache", true, "", "", trusted, state_atop); err == nil || !strings.Contains(err.Error(), "set [world] data and [acme] cache in world.conf") {
		t.Errorf("a junction at the shared directory: %v, want it refused, naming both settings", err)
	}
	if err := state_refusal(entry, "", true, "S-1-5-18", "", trusted, state_below); err == nil || !strings.Contains(err.Error(), entry+" is a link or a junction") || strings.Contains(err.Error(), "world.conf") {
		t.Errorf("a junction in the directory: %v, want it refused", err)
	}
	// What another account made is replaced, never given another owner: a
	// state directory moved out, which the next start makes again; a
	// directory on the way renamed aside and made again; a file moved out,
	// naming its reason alone until the server has moved it.
	mallory := `HOST\mallory (` + other + ")"
	err := state_refusal(directory, "[world] data", false, other, `HOST\mallory`, trusted, state_atop)
	var refused *state_refused
	if want := "refused: " + directory + " is owned by " + mallory + ", not " + state_trustees + ""; err == nil || err.Error() != want || !errors.As(err, &refused) || !refused.removed {
		t.Errorf("a state directory another account owns: %v, want %q, to be moved out", err, want)
	}
	if err, want := state_refusal(`C:\ProgramData\Mochi`, "[world] data", false, other, `HOST\mallory`, trusted, state_along), state_owned(`C:\ProgramData\Mochi`, mallory, state_along); err == nil || err.Error() != want {
		t.Errorf("a directory on the way another account owns: %v, want %q", err, want)
	}
	// The directory renamed aside stays its owner's, who can change a file in
	// it after the operator has checked it, and the server has moved nothing,
	// so there is no copy of its own to name: the files the operator
	// recognises are written anew, and no remedy copies anything from it.
	told := fmt.Sprint(state_refusal(`C:\ProgramData\Mochi`, "[world] data", false, other, `HOST\mallory`, trusted, state_along))
	if !strings.Contains(told, "write into it anew only the files you recognise") || !strings.Contains(told, "never copying a file or a directory from the one renamed aside") {
		t.Errorf("a directory on the way another account owns: %s, want its files written anew, never copied from the one renamed aside", told)
	}
	if rest := strings.ReplaceAll(told, "never copying", ""); strings.Contains(rest, "copy") || strings.Contains(rest, "copie") {
		t.Errorf("THE POINT: a directory on the way another account owns: %s, which tells the operator to copy from a directory that account can still change", told)
	}
	if err, want := state_refusal(entry, "", false, other, `HOST\mallory`, trusted, state_below), state_owned(entry, mallory, state_below); err == nil || err.Error() != want {
		t.Errorf("a file another account owns: %v, want %q", err, want)
	}
	for _, place := range []int{state_atop, state_along, state_below} {
		if err := state_refusal(entry, "", false, other, "", trusted, place); err == nil || strings.Contains(err.Error(), "setowner") || strings.Contains(err.Error(), "takeown") {
			t.Errorf("place %d: %v, want it refused, never given another owner", place, err)
		}
	}
	// No remedy anywhere changes an owner but state_unopened's, on the
	// server's own state directory, which its maker locked for the service.
	for _, name := range []string{"state.go", "state_windows.go", "ini.go", "certificate.go", "main.go"} {
		source, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		owning := strings.Count(string(source), "/setowner")
		if name == "state.go" {
			owning -= strings.Count(source_function(t, "state.go", "func state_unopened("), "/setowner")
		}
		if owning != 0 || strings.Contains(string(source), "takeown") {
			t.Errorf("%s names a command changing an owner outside state_unopened", name)
		}
	}
	if err := state_refusal(entry, "", false, other, "", trusted, state_below); err == nil || !strings.Contains(err.Error(), "owned by "+other+",") {
		t.Errorf("an unresolved owner: %v, want it refused, naming the SID", err)
	}
	if err := state_refusal(entry, "", false, "", "", trusted, state_below); err == nil || !strings.Contains(err.Error(), "owned by no account") {
		t.Errorf("no owner: %v, want it refused", err)
	}
	// A member of Administrators is refused with the remedy, the Windows judge
	// being state_trusted alone.
	administrator := "S-1-5-21-1004336348-1177238915-682003330-500"
	if err := state_examined(entry, "", state_object{attributes: 0x20, persistent: true, owner: administrator}, state_below, state_judging(accounts, map[string]string{administrator: `HOST\Administrator`})); err == nil || err.Error() != state_owned(entry, `HOST\Administrator (`+administrator+")", state_below) {
		t.Errorf("a file a member of Administrators owns: %v, want it refused with the remedy", err)
	}
}

// TestStateAppointed: the owner the running token gave what it created was
// trusted as an owner, so under the "object creator" policy an elevated
// administrator's own account was trusted to own the directories on the way,
// and that account's processes that run without elevation could change
// them. That owner is no longer trusted; instead, at start-up, a token whose
// owner the rules do not trust and that holds Administrators enabled, not for
// denying only, and as a group it may make an owner, gives what it creates
// to Administrators. Any other token is left as it is.
func TestStateAppointed(t *testing.T) {
	state_known(t)
	account := "S-1-5-21-1004336348-1177238915-682003330-1001"
	elevated := state_group{identity: "S-1-5-32-544", attributes: state_enabled | state_owner_group | 0x03}
	for _, c := range []struct {
		name   string
		owner  string
		groups []state_group
		want   bool
	}{
		{"the object creator policy, elevated", account, []state_group{{identity: state_users, attributes: state_enabled}, elevated}, true},
		{"elevated, Administrators already the owner", "S-1-5-32-544", []state_group{elevated}, false},
		{"SYSTEM", "S-1-5-18", []state_group{elevated}, false},
		{"without elevation", account, []state_group{{identity: "S-1-5-32-544", attributes: state_denying}}, false},
		{"Administrators enabled for denying only", account, []state_group{{identity: "S-1-5-32-544", attributes: state_enabled | state_denying | state_owner_group}}, false},
		{"Administrators enabled, not one it may make an owner", account, []state_group{{identity: "S-1-5-32-544", attributes: state_enabled}}, false},
		{"no Administrators", account, []state_group{{identity: state_users, attributes: state_enabled | state_owner_group}}, false},
	} {
		if got := state_appointed(c.owner, c.groups); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	// The owner is trusted only as any account is, and what an account the
	// rules do not trust made is refused.
	judge := state_judging(nil, state_names_of)
	path := `C:\ProgramData\Mochi\world\.keep`
	if err := state_examined(path, "", state_object{attributes: 0x20, persistent: true, owner: account}, state_below, judge); err == nil || err.Error() != state_owned(path, account, state_below) {
		t.Errorf("what an account the rules do not trust made: %v, want it refused", err)
	}
	if _, found := reflect.TypeFor[state_judge]().FieldByName("owner"); found {
		t.Error("the judge still holds an owner it trusts")
	}
}

// TestStateReparse: a reparse point is refused for what it is and where it is.
// On the way, a junction or a link names the directory it leads to, which the
// setting can name instead. No path the walk takes reaches a volume mounted
// only in a folder, as the walk starts at a drive's or a share's root and
// refuses \\?\Volume{} paths, so the refusal says to give it a letter. A
// state directory that is a junction, a link or a mount point could have
// been made one through a handle another account opened to the empty
// directory, so the directory it leads to is never named as the remedy: it
// is removed, which leaves that directory as it is. A reparse point that
// names nothing, a cloud file's, deduplication's or compression's, leads
// nowhere: on the way, where removing it could lose what a filter keeps for
// what is below, the path is to avoid it; on a state directory, or a
// directory in one, it is removed, and the computer restarted where a handle
// opened before could set it again; and on a file, where deleting it could
// lose the data a filter keeps, the file is replaced with a copy.
func TestStateReparse(t *testing.T) {
	path := `C:\ProgramData\Mochi\world`
	kept := "refused: " + path + " is a reparse point the server does not follow; replace it with a copy, which holds the same data without one: copy it out of the directory, delete it and copy it back"
	fsutil := "refused: " + path + ` is a reparse point the server does not follow; remove the reparse point with: fsutil reparsepoint delete "` + path + `"`
	removed := "refused: " + path + ` is a link, a junction or a folder another volume is mounted in, which the server does not follow; remove it with: rmdir "` + path + `", which leaves what it leads to as it is, then start Mochi World`
	// Below the top, a link is moved out by the server, which names it in
	// no command: the reason alone until it is moved.
	unlinked := func(string) string {
		return "refused: " + path + ` is a link or another reparse point the server does not follow`
	}
	for _, c := range []struct {
		name   string
		key    string
		place  int
		object state_object
		want   string
	}{
		{"a junction on the way", "[world] data", state_along, state_object{tag: state_junction}, "refused: " + path + " is a link or a junction; set [world] data in world.conf to the directory it leads to rather than linking to it"},
		{"a link on the way", "[acme] cache", state_along, state_object{tag: 0xA000000C}, "refused: " + path + " is a link or a junction; set [acme] cache in world.conf to the directory it leads to rather than linking to it"},
		{"a junction below", "", state_below, state_object{tag: state_junction, attributes: ini_directory}, unlinked("rmdir")},
		{"a folder a volume is mounted in below", "", state_below, state_object{tag: state_junction, mounted: true, attributes: ini_directory}, unlinked("rmdir")},
		{"a link to a file below", "", state_below, state_object{tag: 0xA000000C}, "refused: " + path + " is a link or another reparse point the server does not follow"},
		{"a mounted volume on the way", "[world] data", state_along, state_object{tag: state_junction, mounted: true}, "refused: " + path + " is a folder another volume is mounted in, which the server does not follow; give that volume a drive letter and set [world] data in world.conf to a directory on it"},
		{"a mounted volume on the way to a file", "", state_along, state_object{tag: state_junction, mounted: true}, "refused: " + path + " is a folder another volume is mounted in, which the server does not follow; give that volume a drive letter and name the path through it"},
		{"a state directory that is a junction", "[world] data", state_atop, state_object{tag: state_junction}, removed},
		{"a state directory that is a link", "[acme] cache", state_atop, state_object{tag: 0xA000000C}, removed},
		{"a state directory a volume is mounted in", "[world] data", state_atop, state_object{tag: state_junction, mounted: true}, removed},
		{"a cloud file's folder on the way", "[world] data", state_along, state_object{tag: 0x9000601A}, "refused: " + path + " is a reparse point the server does not follow; set [world] data in world.conf to a path that does not pass through it"},
		{"a cloud file's folder on the way to a file", "", state_along, state_object{tag: 0x9000601A}, "refused: " + path + " is a reparse point the server does not follow; name a path that does not pass through it"},
		{"a cloud file's folder, never locked", "[world] data", state_atop, state_object{tag: 0x9000601A}, fsutil + ", then start Mochi World"},
		{"a cloud file's folder, locked in place", "[world] data", state_atop, state_object{tag: 0x9000601A, protected: true}, fsutil + ", then restart the computer and start Mochi World"},
		{"a cloud file's folder below", "", state_below, state_object{tag: 0x9000601A, attributes: ini_directory}, fsutil + ", then restart the computer and start Mochi World"},
		{"deduplication's", "", state_below, state_object{tag: 0x80000013}, kept},
		{"compression's", "", state_below, state_object{tag: 0x80000017}, kept},
		{"no tag read", "", state_below, state_object{}, kept},
	} {
		c.object.attributes |= ini_reparse
		if err := state_reparse(path, c.key, c.object, c.place); err == nil || err.Error() != c.want {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
		if err := state_examined(path, c.key, c.object, c.place, state_judging(nil, nil)); err == nil || err.Error() != c.want {
			t.Errorf("%s, examined: %v, want %q", c.name, err, c.want)
		}
	}
	for _, split := range []string{`\\?\Volume{0e7a1c5b-3f6d-4e12-9a8b-1c2d3e4f5a6b}\world`, `\\.\Volume{0e7a1c5b-3f6d-4e12-9a8b-1c2d3e4f5a6b}\world`} {
		if _, _, err := state_split(split); err == nil {
			t.Errorf("%s is walked", split)
		}
	}
}

// state_reparsing is a REPARSE_DATA_BUFFER for a mount point leading to
// substitute, for TestStateMounted.
func state_reparsing(tag uint32, substitute string) []byte {
	units := utf16.Encode([]rune(substitute))
	names := []byte{}
	for _, unit := range append(append(units, 0), 0) {
		names = binary.LittleEndian.AppendUint16(names, unit)
	}
	data := binary.LittleEndian.AppendUint32(nil, tag)
	data = binary.LittleEndian.AppendUint16(data, uint16(8+len(names)))
	data = binary.LittleEndian.AppendUint16(data, 0)
	data = binary.LittleEndian.AppendUint16(data, 0)                      // where the substitute name starts
	data = binary.LittleEndian.AppendUint16(data, uint16(2*len(units)))   // its length
	data = binary.LittleEndian.AppendUint16(data, uint16(2*len(units)+2)) // where the name shown starts
	data = binary.LittleEndian.AppendUint16(data, 0)                      // its length
	return append(data, names...)
}

// TestStateMounted: a junction whose substitute name is a volume's,
// \??\Volume{...}\, mounts that volume in a folder; one naming a directory,
// a drive's root included, does not, and neither does anything else.
func TestStateMounted(t *testing.T) {
	volume := `\??\Volume{0e7a1c5b-3f6d-4e12-9a8b-1c2d3e4f5a6b}\`
	for _, c := range []struct {
		name string
		data []byte
		want bool
	}{
		{"a volume", state_reparsing(state_junction, volume), true},
		{"a volume, in capitals", state_reparsing(state_junction, strings.ToUpper(volume)), true},
		{"a directory", state_reparsing(state_junction, `\??\C:\ProgramData\Mochi\world`), false},
		{"a drive's root", state_reparsing(state_junction, `\??\D:\`), false},
		{"a link's tag", state_reparsing(0xA000000C, volume), false},
		{"nothing", nil, false},
		{"a header cut short", state_reparsing(state_junction, volume)[:12], false},
		{"a name cut short", state_reparsing(state_junction, volume)[:20], false},
	} {
		if got := state_mounted(c.data); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	odd := state_reparsing(state_junction, volume)
	binary.LittleEndian.PutUint16(odd[10:], 3)
	if state_mounted(odd) {
		t.Error("a name of an odd length is read")
	}
}

// TestStateLinked: a file at a state directory's top level with other names,
// hard links, shares its access list with them, so the lock would change the
// access of a file elsewhere and what the server writes would land in it; it
// is refused, named. A directory has one name.
func TestStateLinked(t *testing.T) {
	path := `C:\ProgramData\Mochi\world\world.id`
	for _, c := range []struct {
		name       string
		attributes uint32
		links      uint32
		refused    bool
	}{
		{"a file", 0x00000020, 1, false},
		{"a normal file", 0x00000080, 1, false},
		{"a hard link", 0x00000020, 2, true},
		{"one of many names", 0x00000080, 9, true},
		{"a directory", ini_directory, 1, false},
		{"a directory its subdirectories name", ini_directory, 3, false},
	} {
		err := state_linked(path, c.attributes, c.links)
		if !c.refused && err != nil {
			t.Errorf("%s: refused: %v", c.name, err)
		} else if c.refused && (err == nil || err.Error() != state_linked_test(path)) {
			t.Errorf("%s: %v, want it refused, named", c.name, err)
		}
	}
}

// state_linked_test is the refusal of path, a file with other names, with
// the remedy that deletes it only when it is not a file the server made,
// and otherwise keeps it, a copy made in its directory.
func state_linked_test(path string) string {
	return "refused: " + path + " has other names (hard links); delete it in Explorer or at a cmd prompt, never in PowerShell, which runs what a name holds inside double quotes, unless it is a file Mochi World made, such as world.id or an ACME key, which you replace with a copy made in the same directory, which has one name and the directory's permissions: from an elevated cmd prompt, copy it to a new name there, delete it, and rename the copy to its name; then start Mochi World"
}

// TestStateLinkedKept: a file with other names was refused with "remove
// it", so an account that gave world.id or an ACME key a name of its own,
// where the system lets one link a file it can only read, made every start
// refuse until the operator deleted the server's identity or key. A hard
// link has the owner of the file it names, so one the server's accounts own
// may be another account's link to a file it may write to, planted under a
// name the server reads: it is never carried, nor moved, at a first lock or
// any start, but refused where it is, with a remedy that keeps a file the
// server made. One another account owns is moved out as planted, either way.
func TestStateLinkedKept(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	f := state_faked(t)
	nodes := state_world(f)
	nodes["world.id"].links = 2
	want := "cannot secure " + world + ": " + state_restarted(state_linked_test(world+`\world.id`))
	if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err == nil || err.Error() != want {
		t.Errorf("a first lock: %v, want %q", err, want)
	}
	if f.at(world+`\world.id`) != nodes["world.id"] || f.at(state_new+`\world.id`) != nil {
		t.Error("a first lock carried it, or did not leave it as it was")
	}
	f, nodes = state_relocked(t, state_descriptor(nil))
	nodes["world.id"].links = 2
	want = "cannot secure " + world + ": " + state_linked_test(world+`\world.id`)
	if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err == nil || err.Error() != want {
		t.Errorf("a start in a locked directory: %v, want %q", err, want)
	}
	if f.at(world+`\world.id`) != nodes["world.id"] || nodes["world.id"].content != "id" {
		t.Error("a start in a locked directory did not leave it as it was")
	}
	for _, relock := range []bool{false, true} {
		f := state_faked(t)
		nodes := state_world(f)
		if relock {
			f, nodes = state_relocked(t, state_descriptor(nil))
		}
		nodes["world.id"].links, nodes["world.id"].object.owner = 2, state_mallory
		want := "cannot secure " + world + ": " + state_outside(world+`\world.id`, `it is owned by HOST\mallory (`+state_mallory+")")
		if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err == nil || err.Error() != want {
			t.Errorf("another account's, locked already %v: %v, want %q", relock, err, want)
		}
		if f.at(state_shelter_test+`\0\world.id`) != nodes["world.id"] {
			t.Errorf("another account's, locked already %v: not moved out", relock)
		}
	}
}

// TestStatePermission: a directory on the way to a state directory or the
// configuration, or the configuration itself, is refused when its access list
// lets an account the judge does not trust take it away from the server:
// delete it, change its permissions or take ownership of it, and for the
// configuration write or append to it; and a directory is refused when it lets
// such an account delete or rename what it holds. Only an entry that grants
// and applies to the object counts: a denying entry never grants, and an
// inherit-only one applies only to what is made beneath. Generic rights count
// as the file rights they stand for, so GENERIC_ALL holds every right and
// GENERIC_WRITE none of DELETE, WRITE_DAC and WRITE_OWNER. An object with no
// access list grants every account everything.
func TestStatePermission(t *testing.T) {
	account := "S-1-5-21-1004336348-1177238915-682003330-1001"
	other := "S-1-5-21-1004336348-1177238915-682003330-1002"
	unresolved := "S-1-5-21-1004336348-1177238915-682003330-1003"
	judge := state_judging([]string{account}, map[string]string{other: `HOST\mallory`, "S-1-5-32-545": `BUILTIN\Users`})
	path := `C:\ProgramData\Mochi`
	directory := uint32(state_delete | state_permissions | state_ownership)
	file := directory | state_write | state_append
	allow := func(identity string, mask uint32, flags uint8) state_entry {
		return state_entry{identity: identity, mask: mask, flags: flags}
	}
	listed := func(entries ...state_entry) state_object {
		return state_object{attributes: ini_directory, persistent: true, entries: entries}
	}
	mallory := `HOST\mallory (` + other + ")"
	for _, c := range []struct {
		name   string
		object state_object
		rights uint32
		holder string // "" when accepted
		words  string
	}{
		{"no entries", listed(), file | state_children, "", ""},
		{"the trusted accounts' full control", listed(
			allow("S-1-5-18", 0x001F01FF, 0x03), allow("S-1-5-32-544", 0x001F01FF, 0x13), allow(state_installer, 0x10000000, 0),
			allow(account, 0x001F01FF, 0), allow("S-1-3-4", 0x001F01FF, 0), allow("S-1-3-0", 0x10000000, 0),
		), file | state_children, "", ""},
		{"CREATOR GROUP", listed(allow("S-1-3-1", 0x10000000, 0)), directory, "S-1-3-1", "delete it, change its permissions and take ownership of it"},
		{"ProgramData's entries for Users: read, and create files and folders", listed(
			allow("S-1-5-32-545", 0x001200A9, 0x13), allow("S-1-5-32-545", 0x00000116, 0x12),
		), directory | state_children, "", ""},
		{"another account deleting", listed(allow(other, state_delete, 0)), directory, mallory, "delete it"},
		{"changing its permissions", listed(allow(other, state_permissions, 0)), directory, mallory, "change its permissions"},
		{"taking ownership", listed(allow(other, state_ownership, 0)), directory, mallory, "take ownership of it"},
		{"full control, inherited", listed(allow(other, 0x001F01FF, state_inherited|0x03)), directory, mallory, "delete it, change its permissions and take ownership of it"},
		{"GENERIC_ALL", listed(allow(other, 0x10000000, 0)), directory, mallory, "delete it, change its permissions and take ownership of it"},
		{"GENERIC_ALL beside a specific right", listed(allow(other, 0x10000001, 0)), state_children, mallory, "delete or rename what it holds"},
		{"GENERIC_WRITE on a directory", listed(allow(other, 0x40000000, 0)), directory | state_children, "", ""},
		{"GENERIC_WRITE on the configuration", listed(allow(other, 0x40000000, 0)), file, mallory, "write to it and append to it"},
		{"GENERIC_READ and GENERIC_EXECUTE", listed(allow(other, 0xA0000000, 0)), file | state_children, "", ""},
		{"writing the configuration", listed(allow(other, state_write, 0)), file, mallory, "write to it"},
		{"appending to the configuration", listed(allow(other, state_append, 0)), file, mallory, "append to it"},
		{"writing a directory", listed(allow(other, state_write|state_append, 0)), directory, "", ""},
		{"deleting what a directory holds", listed(allow(other, state_children, 0)), state_children, mallory, "delete or rename what it holds"},
		{"Modify, as a drive's root passes down to Authenticated Users", listed(allow("S-1-5-11", 0x001301BF, state_inherited|0x03)), directory, "S-1-5-11", "delete it"},
		{"inherit-only", listed(allow(other, 0x001F01FF, state_beneath|0x03)), file | state_children, "", ""},
		{"inherit-only GENERIC_ALL for CREATOR OWNER, and for another", listed(allow("S-1-3-0", 0x10000000, state_beneath|0x03), allow(other, 0x10000000, state_beneath|0x03)), file | state_children, "", ""},
		{"denied", listed(state_entry{identity: other, mask: 0x001F01FF, kind: 0x01}), file | state_children, "", ""},
		{"denied, as an object", listed(state_entry{identity: other, mask: 0x001F01FF, kind: 0x06}), file | state_children, "", ""},
		{"an audit entry", listed(state_entry{identity: other, mask: 0x001F01FF, kind: 0x02}), file | state_children, "", ""},
		{"allowed, as an object", listed(state_entry{identity: other, mask: state_delete, kind: 0x05}), directory, mallory, "delete it"},
		{"allowed, with a condition", listed(state_entry{identity: other, mask: state_delete, kind: 0x09}), directory, mallory, "delete it"},
		{"allowed, as an object with a condition", listed(state_entry{identity: other, mask: state_delete, kind: 0x0B}), directory, mallory, "delete it"},
		{"allowed, compound, its SID unread", listed(state_entry{mask: state_delete, kind: 0x04}), directory, "an account the server cannot read", "delete it"},
		{"an account that does not resolve", listed(allow(unresolved, state_ownership, 0)), directory, unresolved, "take ownership of it"},
		{"the first such entry", listed(allow("S-1-5-18", 0x001F01FF, 0), allow("S-1-5-32-545", state_delete, 0), allow(other, state_ownership, 0)), directory, `BUILTIN\Users (S-1-5-32-545)`, "delete it"},
	} {
		err := state_permission(path, c.object, c.rights, judge)
		if c.holder == "" {
			if err != nil {
				t.Errorf("%s: refused: %v", c.name, err)
			}
			continue
		}
		want := "refused: " + path + " lets " + c.holder + " " + c.words + "; remove that entry from its permissions, or take that right away"
		if err == nil || err.Error() != want {
			t.Errorf("%s: %v, want %q", c.name, err, want)
		}
	}
	want := "refused: " + path + " has no access list, which lets every account do anything to it; give it one that grants only SYSTEM, Administrators and the accounts the server runs as"
	if err := state_permission(path, state_object{persistent: true, null: true}, state_children, judge); err == nil || err.Error() != want {
		t.Errorf("no access list: %v, want %q", err, want)
	}
	// Only an entry holding a right asked about is put to the judge, which
	// may ask a domain controller.
	asked := []string{}
	counting := state_judge{
		trusted: func(identity string) bool { asked = append(asked, identity); return identity == "S-1-5-18" },
		name:    judge.name,
	}
	if err := state_permission(path, listed(allow(other, 0x001200A9, 0), allow("S-1-5-18", 0x001F01FF, 0)), directory, counting); err != nil || !slices.Equal(asked, []string{"S-1-5-18"}) {
		t.Errorf("%v; asked about %q, want SYSTEM alone", err, asked)
	}
}

// TestStateStep: the walk to a state directory or the configuration's
// directory judges each object from the volume's root down. A link or a
// junction anywhere on the way carries every open past it, and only a
// directory can be on the way. On a volume that keeps access lists, an owner
// the judge does not trust is refused; so is a directory, or the
// configuration, that another account may take away from the server, and one
// whose parent lets another account delete or rename what it holds, which is
// enough to put a junction in its place. The root's own entries are passed
// over, since a root cannot be deleted or renamed, but it is judged as the
// first directory's parent.
func TestStateStep(t *testing.T) {
	state_known(t)
	account := "S-1-5-21-1004336348-1177238915-682003330-1001"
	other := "S-1-5-21-1004336348-1177238915-682003330-1002"
	judge := state_judging([]string{account}, map[string]string{other: `HOST\mallory`})
	mallory := `HOST\mallory (` + other + ")"
	full := func(identity string) state_entry {
		return state_entry{identity: identity, mask: 0x001F01FF, flags: 0x03}
	}
	sound := []state_entry{full("S-1-5-18"), full("S-1-5-32-544"), {identity: "S-1-5-32-545", mask: 0x001200A9, flags: 0x03}}
	folder := func(owner string, entries ...state_entry) state_object {
		return state_object{attributes: ini_directory, persistent: true, owner: owner, entries: append(slices.Clone(sound), entries...)}
	}
	parent, path := `C:\ProgramData`, `C:\ProgramData\Mochi`
	configuration := path + `\world.conf`
	root := folder("S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464",
		state_entry{identity: "S-1-5-11", mask: 0x001301BF, flags: state_beneath | 0x03}, state_entry{identity: "S-1-5-11", mask: state_append})
	sane := folder("S-1-5-18")
	for _, c := range []struct {
		name   string
		path   string
		object state_object
		parent string
		above  *state_object
		file   bool
		want   string // what the refusal says; "" when accepted
	}{
		{"a sound directory", path, sane, parent, &sane, false, ""},
		{"the system drive's root", `C:\`, root, "", nil, false, ""},
		{"a root its owner's account alone may change", `D:\`, folder(account, full(account)), "", nil, false, ""},
		{"a root another account owns", `D:\`, folder(other), "", nil, false, state_owned(`D:\`, mallory, state_along)},
		{"a root letting another account delete itself", `D:\`, folder("S-1-5-32-544", state_entry{identity: "S-1-5-11", mask: 0x001301BF, flags: 0x03}), "", nil, false, ""},
		{"a directory below the system drive's root", `C:\ProgramData`, sane, `C:\`, &root, false, ""},
		{"a junction", path, state_object{attributes: ini_directory | ini_reparse, tag: state_junction, persistent: true}, parent, &sane, false, "refused: " + path + " is a link or a junction; set [world] data in world.conf to the directory it leads to rather than linking to it"},
		{"a junction where nothing keeps access lists", path, state_object{attributes: ini_directory | ini_reparse, tag: state_junction}, parent, &sane, false, "refused: " + path + " is a link or a junction; set [world] data in world.conf to the directory it leads to rather than linking to it"},
		{"a link to a directory", path, state_object{attributes: ini_directory | ini_reparse, tag: 0xA000000C, persistent: true}, parent, &sane, false, "refused: " + path + " is a link or a junction; set [world] data in world.conf to the directory it leads to rather than linking to it"},
		// A cloud file's folder, or one a filter keeps, leads nowhere to set the
		// key to.
		{"a reparse point that names nothing", path, state_object{attributes: ini_directory | ini_reparse, tag: 0x9000601A, persistent: true}, parent, &sane, false, "refused: " + path + " is a reparse point the server does not follow; set [world] data in world.conf to a path that does not pass through it"},
		// No path the walk takes reaches a volume mounted only in a folder.
		{"a folder a volume is mounted in", path, state_object{attributes: ini_directory | ini_reparse, tag: state_junction, mounted: true, persistent: true}, parent, &sane, false, "refused: " + path + " is a folder another volume is mounted in, which the server does not follow; give that volume a drive letter and set [world] data in world.conf to a directory on it"},
		{"a file on the way", path, state_object{attributes: 0x00000020, persistent: true, owner: "S-1-5-18", entries: sound}, parent, &sane, false, "refused: " + path + " is not a directory"},
		{"a directory where nothing keeps access lists", path, state_object{attributes: ini_directory}, parent, &state_object{attributes: ini_directory}, false, ""},
		{"another account's directory", path, folder(other), parent, &sane, false, state_owned(path, mallory, state_along)},
		{"a directory another account may delete", path, folder("S-1-5-18", state_entry{identity: other, mask: state_delete, flags: state_inherited}), parent, &sane, false, "refused: " + path + " lets " + mallory + " delete it; remove that entry from its permissions, or take that right away"},
		{"a directory the drive's root passes Modify down to", `C:\var`, folder("S-1-5-18", state_entry{identity: "S-1-5-11", mask: 0x001301BF, flags: state_inherited | 0x03}), `C:\`, &root, false, `refused: C:\var lets S-1-5-11 delete it; remove that entry from its permissions, or take that right away`},
		{"a parent letting another account delete what it holds", path, sane, parent, &state_object{attributes: ini_directory, persistent: true, owner: "S-1-5-18", entries: []state_entry{{identity: other, mask: state_children}}}, false, "refused: " + parent + " lets " + mallory + " delete or rename what it holds; remove that entry from its permissions, or take that right away"},
		{"a root letting another account delete what it holds", `C:\ProgramData`, sane, `C:\`, &state_object{attributes: ini_directory, persistent: true, owner: "S-1-5-18", entries: []state_entry{{identity: "S-1-1-0", mask: 0x10000000}}}, false, `refused: C:\ lets S-1-1-0 delete or rename what it holds; remove that entry from its permissions, or take that right away`},
		{"a root with no access list", `C:\ProgramData`, sane, `C:\`, &state_object{attributes: ini_directory, persistent: true, owner: "S-1-5-18", null: true}, false, `refused: C:\ has no access list, which lets every account do anything to it; give it one that grants only SYSTEM, Administrators and the accounts the server runs as`},
		{"the configuration", configuration, state_object{attributes: 0x00000020, persistent: true, owner: "S-1-5-18", entries: sound}, path, &sane, true, ""},
		{"the configuration another account may write to", configuration, state_object{attributes: 0x00000020, persistent: true, owner: "S-1-5-18", entries: append(slices.Clone(sound), state_entry{identity: "S-1-1-0", mask: 0x001F01FF, flags: state_inherited})}, path, &sane, true, "refused: " + configuration + " lets S-1-1-0 delete it, change its permissions, take ownership of it, write to it and append to it; remove that entry from its permissions, or take that right away"},
		{"the configuration another account may append to", configuration, state_object{attributes: 0x00000020, persistent: true, owner: "S-1-5-18", entries: []state_entry{{identity: other, mask: state_append}}}, path, &sane, true, "refused: " + configuration + " lets " + mallory + " append to it; remove that entry from its permissions, or take that right away"},
		{"the configuration in a directory letting another account delete what it holds", configuration, state_object{attributes: 0x00000020, persistent: true, owner: "S-1-5-18", entries: sound}, path, &state_object{attributes: ini_directory, persistent: true, owner: "S-1-5-18", entries: []state_entry{{identity: other, mask: 0x001F01FF}}}, true, "refused: " + path + " lets " + mallory + " delete or rename what it holds; remove that entry from its permissions, or take that right away"},
		{"another account's configuration", configuration, state_object{attributes: 0x00000020, persistent: true, owner: other, entries: sound}, path, &sane, true, state_owned(configuration, mallory, state_below)},
		{"a configuration that is a link", configuration, state_object{attributes: 0x00000020 | ini_reparse, tag: 0xA000000C, persistent: true, owner: "S-1-5-18"}, path, &sane, true, "refused: " + configuration + " is a link or a junction; remove the link with: del \"" + configuration + "\", which leaves what it leads to as it is, and put the file itself there, or point the setting that named it at the file it leads to; then start Mochi World"},
		{"a configuration that is a junction", configuration, state_object{attributes: ini_directory | ini_reparse, tag: state_junction, persistent: true, owner: "S-1-5-18"}, path, &sane, true, "refused: " + configuration + " is a link or a junction; remove the link with: rmdir \"" + configuration + "\", which leaves what it leads to as it is, and put the file itself there, or point the setting that named it at the file it leads to; then start Mochi World"},
		{"another account's link at the configuration", configuration, state_object{attributes: ini_directory | ini_reparse, tag: state_junction, persistent: true, owner: other}, path, &sane, true, "refused: " + configuration + " is a link or a junction owned by " + mallory},
		{"a configuration compressed by a filter", configuration, state_object{attributes: 0x00000020 | ini_reparse, tag: 0x80000017, persistent: true}, path, &sane, true, "refused: " + configuration + " is a reparse point the server does not follow; replace it with a copy, which holds the same data without one: copy it out of the directory, delete it and copy it back"},
	} {
		key := "[world] data"
		if c.file {
			key = ""
		}
		err := state_step(c.path, key, c.object, c.parent, c.above, c.file, judge)
		if c.want == "" {
			if err != nil {
				t.Errorf("%s: refused: %v", c.name, err)
			}
		} else if err == nil || err.Error() != c.want {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
}

// TestStateExplicit: the lock replaces what a state directory and everything
// below it inherit, and nothing else, so when it changes the directory's list
// anything below that would outlast it is refused, named: a reparse point, an
// owner the judge does not trust, no access list, and an entry the object did
// not inherit granting such an account anything, inherit-only or not. A file
// is refused too when any entry, inherited ones among them, lets such an
// account write to it, append to it, delete it, or change its permissions or
// owner: one moved in from another tree keeps what it inherited there until
// its list is made again. ProgramData's own entries pass down to a file only
// Users' read, so what the server made there passes. A directory keeps the
// rules it had, since it is made again.
func TestStateExplicit(t *testing.T) {
	account := "S-1-5-21-1004336348-1177238915-682003330-1001"
	other := "S-1-5-21-1004336348-1177238915-682003330-1002"
	judge := state_judging([]string{account}, map[string]string{other: `HOST\mallory`, "S-1-5-32-545": `BUILTIN\Users`})
	path := `C:\ProgramData\Mochi\world\acme\example.org`
	object := func(owner string, entries ...state_entry) state_object {
		return state_object{attributes: 0x00000020, persistent: true, owner: owner, entries: entries}
	}
	directory := func(entries ...state_entry) state_object {
		return state_object{attributes: ini_directory, persistent: true, owner: "S-1-5-18", entries: entries}
	}
	reset := "; copy it within its directory, which gives the copy the directory's permissions, check what the copy holds, since that account may have written to it, then delete the original and give the copy its name"
	own := func(holders string, identities ...string) string {
		commands := []string{}
		for _, identity := range identities {
			commands = append(commands, "icacls \""+path+"\" /remove:g *"+identity+" /l")
		}
		return "refused: " + path + " gives " + holders + " rights of its own, which the lock leaves in place; remove what it grants them from an elevated command prompt with: " + strings.Join(commands, ", then: ") + ", then start Mochi World"
	}
	mallory := `HOST\mallory (` + other + ")"
	users := `BUILTIN\Users (S-1-5-32-545)`
	for _, c := range []struct {
		name   string
		object state_object
		want   string // what the refusal says; "" when accepted
	}{
		{"what ProgramData passed down", object("S-1-5-18",
			state_entry{identity: "S-1-5-18", mask: 0x001F01FF, flags: state_inherited},
			state_entry{identity: "S-1-5-32-544", mask: 0x001F01FF, flags: state_inherited},
			state_entry{identity: "S-1-5-32-545", mask: 0x001200A9, flags: state_inherited},
		), ""},
		{"full control for another account, inherited", object("S-1-5-18",
			state_entry{identity: "S-1-5-18", mask: 0x001F01FF, flags: state_inherited},
			state_entry{identity: other, mask: 0x001F01FF, flags: state_inherited},
		), "refused: " + path + ` lets HOST\mallory (` + other + `) delete it, change its permissions, take ownership of it, write to it and append to it` + reset},
		{"Modify for Authenticated Users, from the tree it was moved from", object("S-1-5-18", state_entry{identity: "S-1-5-11", mask: 0x001301BF, flags: state_inherited}), "refused: " + path + " lets S-1-5-11 delete it, write to it and append to it" + reset},
		{"GENERIC_WRITE, inherited", object("S-1-5-18", state_entry{identity: "S-1-5-11", mask: 0x40000000, flags: state_inherited}), "refused: " + path + " lets S-1-5-11 write to it and append to it" + reset},
		{"taking ownership alone, inherited", object("S-1-5-18", state_entry{identity: "S-1-5-11", mask: state_ownership, flags: state_inherited}), "refused: " + path + " lets S-1-5-11 take ownership of it" + reset},
		{"reading, inherited", object("S-1-5-18", state_entry{identity: "S-1-5-11", mask: 0x001200A9, flags: state_inherited}), ""},
		{"full control, inherited, denied", object("S-1-5-18", state_entry{identity: "S-1-5-11", mask: 0x001F01FF, flags: state_inherited, kind: 0x01}), ""},
		{"a directory given Modify, inherited", directory(state_entry{identity: "S-1-5-11", mask: 0x001301BF, flags: state_inherited | 0x03}), ""},
		{"a directory given full control of its own", directory(state_entry{identity: other, mask: 0x001F01FF}), own(mallory, other)},
		{"two accounts given rights of their own, one twice", directory(state_entry{identity: other, mask: 0x001F01FF}, state_entry{identity: "S-1-5-32-545", mask: 0x001200A9}, state_entry{identity: other, mask: state_reading, flags: 0x03}), own(mallory+" and "+users+" and "+mallory, other, "S-1-5-32-545")},
		{"an entry whose SID does not read", directory(state_entry{mask: 0x001F01FF}), "refused: " + path + " gives an account the server cannot read rights of its own, which the lock leaves in place; remove each entry whose SID cannot be read in its Security properties, then start Mochi World"},
		{"the trusted accounts' own entries", object(account,
			state_entry{identity: "S-1-5-18", mask: 0x001F01FF}, state_entry{identity: "S-1-5-32-544", mask: 0x001F01FF},
			state_entry{identity: "S-1-3-4", mask: 0x00020000}, state_entry{identity: account, mask: 0x001F01FF, flags: 0x03},
		), ""},
		{"an entry of its own for Users", object("S-1-5-18", state_entry{identity: "S-1-5-32-545", mask: 0x001200A9}), own(users, "S-1-5-32-545")},
		{"an inherit-only entry of its own", object("S-1-5-18", state_entry{identity: other, mask: 0x10000000, flags: state_beneath | 0x03}), own(mallory, other)},
		{"an entry marked inherited on a list protected from inheriting", func() state_object {
			protected := object("S-1-5-18", state_entry{identity: other, mask: 0x001F01FF, flags: state_inherited})
			protected.protected = true
			return protected
		}(), own(mallory, other)},
		{"an entry of its own denying", object("S-1-5-18", state_entry{identity: other, mask: 0x001F01FF, kind: 0x01}), ""},
		{"an entry of its own granting nothing", object("S-1-5-18", state_entry{identity: other}), ""},
		{"another account's", object(other), state_unmoved(path, `it is owned by HOST\mallory (`+other+")")},
		// A file link is moved out, never deleted: a handle opened before
		// could make it a junction, which del would empty.
		{"a link", state_object{attributes: 0x00000020 | ini_reparse, tag: 0xA000000C, persistent: true, owner: "S-1-5-18"}, "refused: " + path + ` is a link or another reparse point the server does not follow`},
		// One another account made is moved out whatever it is, never named
		// in a remedy.
		{"a link another account made", state_object{attributes: 0x00000020 | ini_reparse, tag: 0xA000000C, persistent: true, owner: other}, state_unmoved(path, `it is owned by HOST\mallory (`+other+")")},
		{"a deduplicated file another account made", state_object{attributes: 0x00000020 | ini_reparse, tag: 0x80000013, persistent: true, owner: other}, state_unmoved(path, `it is owned by HOST\mallory (`+other+")")},
		{"a deduplicated file", state_object{attributes: 0x00000020 | ini_reparse, tag: 0x80000013, persistent: true, owner: "S-1-5-18"}, "refused: " + path + " is a reparse point the server does not follow; replace it with a copy, which holds the same data without one: copy it out of the directory, delete it and copy it back"},
		{"no access list", state_object{attributes: 0x00000020, persistent: true, owner: "S-1-5-18", null: true}, "refused: " + path + " has no access list, which lets every account do anything to it; give it one that grants only SYSTEM, Administrators and the accounts the server runs as"},
	} {
		err := state_explicit(path, c.object, judge)
		if c.want == "" {
			if err != nil {
				t.Errorf("%s: refused: %v", c.name, err)
			}
		} else if err == nil || err.Error() != c.want {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
}

// TestStateRemediesQuoted: a remedy for an entry below a state directory named
// it in a command whatever its name, so an account that could rename a file a
// trusted account owns, or link it, into a state directory chose what the
// command held, which PowerShell runs inside double quotes ($( )). A path is
// named in a command only when it holds nothing but letters, digits, spaces
// and characters neither PowerShell nor the command prompt reads there, and
// otherwise in words; and a file with other names is refused as one before
// its list is judged, with the remedy that names no command.
func TestStateRemediesQuoted(t *testing.T) {
	for _, c := range []struct {
		path string
		want bool
	}{
		{`C:\ProgramData\Mochi\world\acme\example.org`, true},
		{`C:\ProgramData\Mochi\world\acme\acme_account+key`, true},
		{`C:\ProgramData\Mochi\world\acme\café 日本 (2), #1 @x=y ~z`, true},
		{`C:\ProgramData\Mochi\world\acme\a$(saps x)`, false},
		{"C:\\ProgramData\\Mochi\\world\\a`b", false},
		{`C:\ProgramData\Mochi\world\%COMSPEC%`, false},
		{`C:\ProgramData\Mochi\world\a!b!`, false},
		{`C:\ProgramData\Mochi\world\o'brien`, false},
		{`C:\ProgramData\Mochi\world\[a]`, false},
		{"C:\\ProgramData\\Mochi\\world\\\u201ca\u201d", false},
		{`C:\ProgramData\Mochi\world\a&b`, false},
		{"", false},
	} {
		if got := state_quotable(c.path); got != c.want {
			t.Errorf("%q quotable: %v, want %v", c.path, got, c.want)
		}
	}
	judge := state_judging(nil, map[string]string{state_users: `BUILTIN\Users`})
	path := `C:\ProgramData\Mochi\world\acme\example.org`
	hostile := `C:\ProgramData\Mochi\world\acme\a$(saps (Join-Path $env:PUBLIC x.cmd))`
	file := func(links uint32, entries ...state_entry) state_object {
		return state_object{attributes: 0x00000020, links: links, persistent: true, owner: "S-1-5-18", entries: entries}
	}
	own := state_entry{identity: state_users, mask: 0x001200A9}
	modify := state_entry{identity: "S-1-5-11", mask: 0x001301BF, flags: state_inherited}
	words := "; remove the entries for them in its Security properties, opened elevated"
	shell := "from an elevated cmd prompt, never from PowerShell, which runs what a name holds inside double quotes, with "
	for _, c := range []struct {
		name   string
		path   string
		object state_object
		want   string
	}{
		{"an entry of its own, a name another account chose", hostile, file(1, own), "refused: " + hostile + ` gives BUILTIN\Users (S-1-5-32-545) rights of its own, which the lock leaves in place` + words + ", then start Mochi World"},
		{"an entry of its own and one whose SID does not read, a name another account chose", hostile, file(1, own, state_entry{mask: 0x001F01FF}), "refused: " + hostile + ` gives BUILTIN\Users (S-1-5-32-545) and an account the server cannot read rights of its own, which the lock leaves in place` + words + ", and remove each entry whose SID cannot be read in its Security properties, then start Mochi World"},
		{"another account may change it, a name another account chose", hostile, file(1, modify), "refused: " + hostile + " lets S-1-5-11 delete it, write to it and append to it; copy it within its directory, which gives the copy the directory's permissions, check what the copy holds, since that account may have written to it, then delete the original and give the copy its name"},
		{"other names and an entry of its own", path, file(2, own), state_linked_test(path)},
		{"other names another account may change, a name another account chose", hostile, file(2, modify), state_linked_test(hostile)},
		{"a directory whose reparse point names nothing, a name another account chose", hostile, state_object{attributes: ini_directory | ini_reparse, tag: 0x9000001A, persistent: true, owner: "S-1-5-18"}, "refused: " + hostile + " is a reparse point the server does not follow; remove the reparse point " + shell + "fsutil reparsepoint delete, then restart the computer and start Mochi World"},
	} {
		if err := state_explicit(c.path, c.object, judge); err == nil || err.Error() != c.want {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
	link := `C:\ProgramData\Mochi\world'$(saps x)'`
	if err, want := state_reparse(link, "[world] data", state_object{attributes: ini_reparse | ini_directory, tag: state_junction}, state_atop), "refused: "+link+" is a link, a junction or a folder another volume is mounted in, which the server does not follow; remove it "+shell+"rmdir, which leaves what it leads to as it is, then start Mochi World"; err == nil || err.Error() != want {
		t.Errorf("a state directory that is a junction: %v, want %q", err, want)
	}
	if err, want := state_reparse(link, "[world] data", state_object{attributes: ini_reparse | ini_directory, tag: 0x9000601A}, state_atop), "refused: "+link+" is a reparse point the server does not follow; remove the reparse point "+shell+"fsutil reparsepoint delete, then start Mochi World"; err == nil || err.Error() != want {
		t.Errorf("a cloud file's folder, never locked: %v, want %q", err, want)
	}
}

// TestStateLocked: the lock is put on only when the directory's access list
// is not the lock's already: protected, with the same entries in the same
// order.
func TestStateLocked(t *testing.T) {
	entries := []state_entry{
		{identity: "S-1-5-18", mask: 0x001F01FF, flags: 0x03},
		{identity: "S-1-5-32-544", mask: 0x001F01FF, flags: 0x03},
		{identity: "S-1-3-4", mask: 0x00020000, flags: 0x03},
	}
	target := state_object{protected: true, entries: entries}
	locked := state_object{attributes: ini_directory, persistent: true, owner: "S-1-5-18", protected: true, entries: slices.Clone(entries)}
	if !state_locked(locked, target) {
		t.Error("the lock's own access list reads as another")
	}
	inheriting := locked
	inheriting.protected = false
	more := locked
	more.entries = append(slices.Clone(entries), state_entry{identity: "S-1-5-32-545", mask: 0x001200A9, flags: state_inherited | 0x03})
	fewer := locked
	fewer.entries = entries[:2]
	reordered := locked
	reordered.entries = []state_entry{entries[1], entries[0], entries[2]}
	inherited := locked
	inherited.entries = slices.Clone(entries)
	inherited.entries[0].flags |= state_inherited
	widened := locked
	widened.entries = slices.Clone(entries)
	widened.entries[2].mask = 0x001F01FF
	null := locked
	null.entries, null.null = nil, true
	for name, current := range map[string]state_object{
		"not protected": inheriting, "an entry more": more, "an entry fewer": fewer, "reordered": reordered,
		"an entry inherited": inherited, "an entry granting more": widened, "no access list": null,
	} {
		if state_locked(current, target) {
			t.Errorf("%s: read as locked", name)
		}
	}
}

// state_encoded is identity, a SID's string form, laid out as Windows lays a
// SID out, for TestStateDecode.
func state_encoded(t *testing.T, identity string) []byte {
	t.Helper()
	parts := strings.Split(identity, "-")
	authority, err := strconv.ParseUint(parts[2], 10, 48)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte{1, byte(len(parts) - 3), 0, 0, 0, 0, 0, 0}
	for index := 0; index < 6; index++ {
		data[2+index] = byte(authority >> (8 * (5 - index)))
	}
	for _, part := range parts[3:] {
		value, err := strconv.ParseUint(part, 10, 32)
		if err != nil {
			t.Fatal(err)
		}
		data = binary.LittleEndian.AppendUint32(data, uint32(value))
	}
	return data
}

// TestStateDecode: each entry of an access list is read from the bytes
// Windows lays it out in: its kind, flags and access mask, and the SID it
// names, which an object entry keeps after the GUIDs its flags say are there.
// A compound entry's SIDs are not read, so it names no account, and an entry
// too short for its header and mask is not read at all.
func TestStateDecode(t *testing.T) {
	system := []byte{1, 1, 0, 0, 0, 0, 0, 5, 18, 0, 0, 0}
	if identity, valid := state_identifier(system); !valid || identity != "S-1-5-18" {
		t.Errorf("SYSTEM's SID reads as %q, %v", identity, valid)
	}
	domain := "S-1-5-21-1004336348-1177238915-682003330-1001"
	if identity, valid := state_identifier(state_encoded(t, domain)); !valid || identity != domain {
		t.Errorf("a domain account's SID reads as %q, %v", identity, valid)
	}
	if identity, valid := state_identifier([]byte{1, 1, 0, 1, 0, 0, 0, 0, 7, 0, 0, 0}); !valid || identity != "S-1-0x000100000000-7" {
		t.Errorf("an authority past 32 bits reads as %q, %v, want it in hexadecimal", identity, valid)
	}
	if identity, valid := state_identifier([]byte{1, 0, 0, 0, 0, 0, 0, 1}); !valid || identity != "S-1-1" {
		t.Errorf("a SID with no subauthority reads as %q, %v", identity, valid)
	}
	for name, data := range map[string][]byte{
		"empty":                  nil,
		"a revision of 2":        {2, 1, 0, 0, 0, 0, 0, 5, 18, 0, 0, 0},
		"cut short":              {1, 2, 0, 0, 0, 0, 0, 5, 18, 0, 0, 0},
		"sixteen subauthorities": append([]byte{1, 16, 0, 0, 0, 0, 0, 5}, make([]byte, 64)...),
	} {
		if identity, valid := state_identifier(data); valid {
			t.Errorf("%s: read as %q", name, identity)
		}
	}
	header := func(kind uint8, flags uint8, mask uint32) []byte {
		return binary.LittleEndian.AppendUint32([]byte{kind, flags, 0, 0}, mask)
	}
	guid := make([]byte, 16)
	for index := range guid {
		guid[index] = 0xEE
	}
	object := func(present uint32, guids int) []byte {
		data := binary.LittleEndian.AppendUint32(header(0x05, 0x02, 0x00000100), present)
		for range guids {
			data = append(data, guid...)
		}
		return append(data, state_encoded(t, domain)...)
	}
	for _, c := range []struct {
		name string
		data []byte
		want state_entry
	}{
		{"allowed", append(header(0x00, 0x13, 0x001F01FF), system...), state_entry{identity: "S-1-5-18", mask: 0x001F01FF, flags: 0x13, kind: 0x00}},
		{"denied", append(header(0x01, 0x00, 0x00010000), state_encoded(t, domain)...), state_entry{identity: domain, mask: 0x00010000, kind: 0x01}},
		{"allowed with a condition", append(append(header(0x09, 0x00, 0x00010000), system...), 'a', 'r', 't', 'x'), state_entry{identity: "S-1-5-18", mask: 0x00010000, kind: 0x09}},
		{"an object entry naming no GUID", object(0, 0), state_entry{identity: domain, mask: 0x00000100, flags: 0x02, kind: 0x05}},
		{"an object entry naming its type", object(1, 1), state_entry{identity: domain, mask: 0x00000100, flags: 0x02, kind: 0x05}},
		{"an object entry naming the type it passes to", object(2, 1), state_entry{identity: domain, mask: 0x00000100, flags: 0x02, kind: 0x05}},
		{"an object entry naming both", object(3, 2), state_entry{identity: domain, mask: 0x00000100, flags: 0x02, kind: 0x05}},
		{"compound", append(header(0x04, 0x00, 0x00010000), make([]byte, 28)...), state_entry{mask: 0x00010000, kind: 0x04}},
		{"no SID", header(0x00, 0x00, 0x00010000), state_entry{mask: 0x00010000}},
		{"a SID cut short", append(header(0x00, 0x00, 0x00010000), system[:10]...), state_entry{mask: 0x00010000}},
	} {
		got, valid := state_decode(c.data)
		if !valid || got != c.want {
			t.Errorf("%s: read as %+v, %v; want %+v", c.name, got, valid, c.want)
		}
	}
	if got, valid := state_decode([]byte{0, 0, 8, 0, 0, 0, 1}); valid {
		t.Errorf("an entry with no room for its mask read as %+v", got)
	}
}

// state_entries lays each of names, with its attributes, out as a
// FILE_FULL_DIR_INFO entry, each starting on an eight-byte boundary as
// Windows lays them, for TestStateListing.
func state_entries(names []string, attributes []uint32) []byte {
	data := []byte{}
	for index, name := range names {
		units := utf16.Encode([]rune(name))
		entry := make([]byte, 68+2*len(units))
		binary.LittleEndian.PutUint32(entry[56:], attributes[index])
		binary.LittleEndian.PutUint32(entry[60:], uint32(2*len(units)))
		for position, unit := range units {
			binary.LittleEndian.PutUint16(entry[68+2*position:], unit)
		}
		if index < len(names)-1 {
			for len(entry)%8 != 0 {
				entry = append(entry, 0)
			}
			binary.LittleEndian.PutUint32(entry[0:], uint32(len(entry)))
		}
		data = append(data, entry...)
	}
	return data
}

// TestStateListing: a state directory's entries are listed through the
// handle it was examined through, from the entries Windows writes, each read
// to its name and attributes; . and .. are left out, and a listing whose
// entries run past what was written is not read.
func TestStateListing(t *testing.T) {
	data := state_entries([]string{".", "..", "world.id", "acme", "Größe ü.txt", "x"}, []uint32{0x10, 0x10, 0x20, 0x10 | 0x400, 0x80, 0x20})
	listed, valid := state_listing(append(data, make([]byte, 100)...))
	want := []state_listed{{"world.id", 0x20}, {"acme", 0x410}, {"Größe ü.txt", 0x80}, {"x", 0x20}}
	if !valid || !slices.Equal(listed, want) {
		t.Errorf("listed %+v, %v; want %+v", listed, valid, want)
	}
	if listed, valid := state_listing(state_entries([]string{"."}, []uint32{0x10})); !valid || len(listed) != 0 {
		t.Errorf("a listing of . alone gives %+v, %v", listed, valid)
	}
	cut := state_entries([]string{"world.id", "acme"}, []uint32{0x20, 0x10})
	// An entry whose next entry starts inside its own name, where a
	// well-formed entry is laid.
	inner := state_entries([]string{"x"}, []uint32{0x20})
	short := make([]byte, 68+len(inner))
	binary.LittleEndian.PutUint32(short[0:], 68)
	binary.LittleEndian.PutUint32(short[60:], uint32(len(inner)))
	copy(short[68:], inner)
	odd := slices.Clone(cut)
	binary.LittleEndian.PutUint32(odd[60:], 15)
	long := slices.Clone(cut)
	binary.LittleEndian.PutUint32(long[60:], 4096)
	for name, data := range map[string][]byte{
		"nothing":                              nil,
		"a header cut short":                   cut[:60],
		"a name cut short":                     cut[:len(cut)-1],
		"a next entry inside the name":         short,
		"a name of an odd length":              odd,
		"a name running past what was written": long,
		"a next entry past what was written":   cut[:96],
	} {
		if listed, valid := state_listing(data); valid {
			t.Errorf("%s: listed %+v", name, listed)
		}
	}
}

// TestStateSplit: the walk starts at the path's volume's root, a drive's or a
// share's, however the path is written, and goes through each name below it;
// a device path, a relative one and one naming . or .. through \\?\, which
// Windows reads literally, are refused.
func TestStateSplit(t *testing.T) {
	for _, c := range []struct {
		path  string
		root  string
		names []string
	}{
		{`C:\ProgramData\Mochi\world`, `C:\`, []string{"ProgramData", "Mochi", "world"}},
		{`c:\`, `c:\`, []string{}},
		{`D:\world\\data\`, `D:\`, []string{"world", "data"}},
		{`\\?\C:\ProgramData\Mochi`, `C:\`, []string{"ProgramData", "Mochi"}},
		{`\\server\share\world`, `\\server\share\`, []string{"world"}},
		{`\\server\share`, `\\server\share\`, []string{}},
		{`\\?\UNC\server\share\a\b`, `\\server\share\`, []string{"a", "b"}},
		{`\\?\unc\server\share\a`, `\\server\share\`, []string{"a"}},
	} {
		root, names, err := state_split(c.path)
		if err != nil || root != c.root || !slices.Equal(names, c.names) {
			t.Errorf("state_split(%q) = %q, %q, %v; want %q, %q", c.path, root, names, err, c.root, c.names)
		}
	}
	for _, path := range []string{`\\.\C:\world`, `\\.\pipe\world`, `C:world`, `\world`, `world`, `\\server`, `\\server\`, `\\?\C:\a\..\b`, `\\?\C:\a\.\b`, `\\?\Volume{0}\world`, `\\?\UNC\server`, `1:\world`} {
		if root, names, err := state_split(path); err == nil {
			t.Errorf("state_split(%q) = %q, %q; want it refused", path, root, names)
		}
	}
}

// TestStateLong: every open the checks make goes through the \\?\ form of
// the path, so Win32 does not respell it on the way; a refusal shows the path
// as it is usually written.
func TestStateLong(t *testing.T) {
	for _, c := range []struct{ path, long, shown string }{
		{`C:\ProgramData\Mochi\world`, `\\?\C:\ProgramData\Mochi\world`, `C:\ProgramData\Mochi\world`},
		{`C:\`, `\\?\C:\`, `C:\`},
		{`\\server\share\world`, `\\?\UNC\server\share\world`, `\\server\share\world`},
		{`\\?\C:\world.`, `\\?\C:\world.`, `C:\world.`},
		{`\\?\UNC\server\share\world`, `\\?\UNC\server\share\world`, `\\server\share\world`},
	} {
		if long, err := state_long(c.path); err != nil || long != c.long {
			t.Errorf("state_long(%q) = %q, %v; want %q", c.path, long, err, c.long)
		}
		if shown := state_shown(c.long); shown != c.shown {
			t.Errorf("state_shown(%q) = %q, want %q", c.long, shown, c.shown)
		}
	}
	if shown := state_shown(`C:\world`); shown != `C:\world` {
		t.Errorf("a path without the prefix shows as %q", shown)
	}
	for _, path := range []string{`\\.\pipe\world`, `C:world`, `\world`, `world`, ``} {
		if long, err := state_long(path); err == nil {
			t.Errorf("state_long(%q) = %q; want it refused", path, long)
		}
	}
}

// TestStateSpelling: Win32 drops a dot or a space that ends a name as it
// opens a path, so a name spelled that way checked through \\?\ is not what
// the server's other opens of it reach; it is refused. Dots elsewhere, and .
// and .. in a path Win32 reads, are kept.
func TestStateSpelling(t *testing.T) {
	for _, path := range []string{
		`C:\ProgramData\Mochi\world`,
		`C:\ProgramData\Mochi\world.conf.default`,
		`C:\ProgramData\.hidden\world`,
		`C:\ProgramData\Mochi\..\Mochi\.\world`,
		`C:/ProgramData/Mochi/world`,
		`\\server\share\world`,
		`\\?\C:\ProgramData\Mochi\world`,
	} {
		if err := state_spelling(path); err != nil {
			t.Errorf("%s: refused: %v", path, err)
		}
	}
	for _, path := range []string{
		`C:\ProgramData\Mochi\world.`,
		`C:\ProgramData\Mochi.\world`,
		`C:\ProgramData\Mochi \world`,
		`C:\ProgramData\Mochi\world `,
		`C:\ProgramData\Mochi\world..`,
		`C:/ProgramData/Mochi./world`,
		`\\server\share.\world`,
		`\\?\C:\ProgramData\Mochi\world.`,
		`\\?\C:\ProgramData\..\world`,
		`\\?\C:\ProgramData\.\world`,
	} {
		if err := state_spelling(path); err == nil {
			t.Errorf("%s: not refused", path)
		}
	}
	want := `refused: C:\ProgramData\Mochi\world. has a name ending in a dot or a space, which Windows drops as it opens the path; rename it`
	if err := state_spelling(`C:\ProgramData\Mochi\world.`); err == nil || err.Error() != want {
		t.Errorf("%v, want %q", err, want)
	}
}

// TestStateComponents: a link at any directory on the way to the old world.id
// sends the open elsewhere, so each is examined, below the drive's root.
func TestStateComponents(t *testing.T) {
	got := state_components(`C:\var\lib\mochi-world\world.id`)
	want := []string{`C:\var`, `C:\var\lib`, `C:\var\lib\mochi-world`, `C:\var\lib\mochi-world\world.id`}
	if !slices.Equal(got, want) {
		t.Errorf("the components are %q, want %q", got, want)
	}
	if got := state_components(`C:\var\\lib\`); !slices.Equal(got, []string{`C:\var`, `C:\var\\lib`}) {
		t.Errorf("a doubled and a trailing separator give %q", got)
	}
}

// TestStateSame: the old world.id is read only when the open reached the file
// it was opened by; a junction made on the way after the directories were
// examined sends it elsewhere.
func TestStateSame(t *testing.T) {
	path := `C:\var\lib\mochi-world\world.id`
	for _, c := range []struct {
		final string
		want  bool
	}{
		{`\\?\C:\var\lib\mochi-world\world.id`, true},
		{`\\?\C:\Var\Lib\Mochi-World\World.id`, true},
		{`\\?\C:\Users\mallory\world.id`, false},
		{`\\?\D:\var\lib\mochi-world\world.id`, false},
		{`\\?\UNC\host\share\world.id`, false},
		{`\\?\C:\var\lib\mochi-world\world.id\x`, false},
	} {
		if got := state_same(c.final, path); got != c.want {
			t.Errorf("state_same(%q) = %v, want %v", c.final, got, c.want)
		}
	}
	// What the whole tree's walk opens is named in the \\?\ form already, and
	// a share's open is named in its UNC form.
	if !state_same(`\\?\C:\ProgramData\Mochi\world\acme`, `\\?\C:\ProgramData\Mochi\world\ACME`) {
		t.Error("a \\\\?\\ path is not itself")
	}
	if !state_same(`\\?\UNC\host\share\world.id`, `\\host\share\world.id`) {
		t.Error("a share's path is not itself")
	}
	if state_same(`\\?\C:\world.id`, `world.id`) {
		t.Error("a relative path matched")
	}
}

// TestStateLockable: a directory on a volume that keeps no access lists, FAT
// or exFAT, has nothing to lock and is left as it is; every other failure to
// lock stops the server.
func TestStateLockable(t *testing.T) {
	ntfs := uint32(0x00000001 | 0x00000002 | 0x00000004 | state_persistent | 0x00000010)
	fat := uint32(0x00000001 | 0x00000002)
	if !state_lockable(ntfs) {
		t.Error("NTFS's flags read as a volume with no access lists")
	}
	if state_lockable(fat) {
		t.Error("FAT's flags read as a volume with access lists")
	}
}

// TestStatePrincipal: the account the installed service runs as is granted
// beside the running one, read from its start name. The service manager
// stores LocalSystem, LocalService and NetworkService under names
// LookupAccountName may not take, and .\ for a local account, which it knows
// by the machine's name; anything else is looked up as it stands.
func TestStatePrincipal(t *testing.T) {
	for _, c := range []struct {
		name     string
		identity string
		account  string
	}{
		{"", "S-1-5-18", ""},
		{"LocalSystem", "S-1-5-18", ""},
		{"localsystem", "S-1-5-18", ""},
		{`NT AUTHORITY\SYSTEM`, "S-1-5-18", ""},
		{`NT AUTHORITY\LocalService`, "S-1-5-19", ""},
		{`NT AUTHORITY\LOCAL SERVICE`, "S-1-5-19", ""},
		{`NT AUTHORITY\NetworkService`, "S-1-5-20", ""},
		{`NT AUTHORITY\Network Service`, "S-1-5-20", ""},
		{`NT SERVICE\mochi-world`, "", `NT SERVICE\mochi-world`},
		{`.\world`, "", `HOST\world`},
		{`EXAMPLE\world`, "", `EXAMPLE\world`},
		{`EXAMPLE\world$`, "", `EXAMPLE\world$`},
		{`world@example.org`, "", `world@example.org`},
	} {
		identity, account := state_principal(c.name, "HOST")
		if identity != c.identity || account != c.account {
			t.Errorf("state_principal(%q) = %q, %q; want %q, %q", c.name, identity, account, c.identity, c.account)
		}
	}
	if _, account := state_principal(`.\world`, ""); account != `.\world` {
		t.Errorf("with no machine name, .\\world is looked up as %q", account)
	}
}

// TestServiceNameIsTheInstallers: the account granted is that of the service
// the installer registers, which svc.Run is handed too.
func TestServiceNameIsTheInstallers(t *testing.T) {
	installer, err := os.ReadFile("../build/msi/world.wxs")
	if err != nil {
		t.Fatal(err)
	}
	for _, element := range []string{"<ServiceInstall ", "<ServiceControl "} {
		start := strings.Index(string(installer), element)
		if start < 0 {
			t.Fatalf("world.wxs has no %s", element)
		}
		tag := string(installer)[start:]
		tag = tag[:strings.Index(tag, ">")]
		if !strings.Contains(tag, `Name="`+service_name+`"`) {
			t.Errorf("world.wxs's %s does not name %s:\n%s", element, service_name, tag)
		}
	}
	service, err := os.ReadFile("service_windows.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(service), "svc.Run(service_name, ") {
		t.Error("service_windows.go does not hand svc.Run service_name")
	}
}

// source_function is the text of the function in file whose declaration
// begins with declaration, up to its closing brace.
func source_function(t *testing.T, file string, declaration string) string {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	start := strings.Index(text, "\n"+declaration)
	if start < 0 {
		t.Fatalf("%s has no %s", file, declaration)
	}
	body := text[start+1:]
	end := strings.Index(body, "\n}\n")
	if end < 0 {
		t.Fatalf("%s: %s has no end", file, declaration)
	}
	return body[:end+2]
}

// source_order fails t unless each of pieces is in body, each after the one
// before it.
func source_order(t *testing.T, name string, body string, pieces ...string) {
	t.Helper()
	position := 0
	for index, piece := range pieces {
		found := strings.Index(body[position:], piece)
		if found < 0 {
			after := "the start"
			if index > 0 {
				after = pieces[index-1]
			}
			t.Errorf("%s: %q is missing, or comes before %q", name, piece, after)
			return
		}
		position += found + len(piece)
	}
}

// TestStatePrepareLocksInEveryMode is pinned at source level: the Windows
// calls cannot run here. The lock ran only when svc.IsWindowsService said the
// parent was the service manager, and an error from it counted as interactive,
// so a server under another supervisor was never locked. It now runs in every
// mode, granting the running account and the service's; each directory's
// spelling is judged before Win32 makes it absolute, and then state_ready,
// which the tests below run, walks to it, checks, locks and checks it again
// through the Windows handles (state_system); a volume with no access lists is
// passed over, and every other failure stops the server.
func TestStatePrepareLocksInEveryMode(t *testing.T) {
	body := source_function(t, "state_windows.go", "func state_prepare(")
	if strings.Contains(body, "IsWindowsService") {
		t.Errorf("state_prepare still asks whether it is the service:\n%s", body)
	}
	if strings.Contains(body, "MkdirAll") || strings.Contains(body, "os.Mkdir") {
		t.Errorf("state_prepare makes the directories by name:\n%s", body)
	}
	source_order(t, "state_prepare", body,
		"user, err := state_user()",
		"groups, err := state_groups(windows.GetCurrentProcessToken())",
		"service := state_service()",
		"accounts, judge := state_trust(user, groups, service)",
		"hosts := certificate_hosts()",
		"bounds := state_bounds{reserved: state_reserve(judge), ours: func(name string) bool { return state_written(name, hosts) }, privileged: state_privileged(user, groups)}",
		"for _, directory := range directories {",
		"absolute, err := state_resolve(directory)",
		"persistent, err := state_ready(state_system{}, absolute, keys[directory], accounts, bounds, judge)",
		"if err != nil {\n\t\t\treturn fmt.Errorf(",
		"if !persistent {\n\t\t\twarn(",
		"if !ini_bool(\"world\", \"public\", false) {\n\t\tprevious = \"\"", // a server not listed carries no listing id (#547)
		"state_migrate(previous, current, ini_string(\"world\", \"data\", \"\"), open)",
	)
	if !strings.Contains(body, "return state_open(path, judge)") {
		t.Error("state_prepare does not open the old world.id through state_open")
	}
	// A refusal on the way to the old world.id is no id to carry (#547).
	body = source_function(t, "state_windows.go", "func state_open(")
	if !strings.Contains(body, "if err := state_inspect(component, judge); err != nil {\n\t\t\treturn nil, state_unreached(component, err)") {
		t.Errorf("state_open reports a refusal of a directory on the way to the old world.id:\n%s", body)
	}
	body = source_function(t, "state_windows.go", "func state_resolve(")
	source_order(t, "state_resolve", body, "state_spelling(path)", "filepath.Abs(path)")
	// The owner the token gives what it creates, TOKEN_OWNER's one SID.
	body = source_function(t, "state_windows.go", "func state_owner(")
	source_order(t, "state_owner", body,
		"windows.GetTokenInformation(token, windows.TokenOwner, &data[0], uint32(len(data)), &size)",
		"(*state_owning)(unsafe.Pointer(&buffer[0])).owner.String()",
		"errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER)",
	)
	// The token's groups, each with its attributes, for state_granted.
	body = source_function(t, "state_windows.go", "func state_groups(")
	source_order(t, "state_groups", body,
		"token.GetTokenGroups()",
		"for _, group := range held.AllGroups() {",
		"state_group{identity: group.Sid.String(), attributes: group.Attributes}",
	)
	// Administrators made the owner of what the process creates, first thing
	// in main, where the token gives an account the rules do not trust.
	body = source_function(t, "state_windows.go", "func state_appoint(")
	source_order(t, "state_appoint", body,
		"windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY|windows.TOKEN_ADJUST_DEFAULT, &token)",
		"owner, err := state_owner(token)",
		"groups, err := state_groups(token)",
		"!state_appointed(owner, groups)",
		"windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)",
		"return windows.SetTokenInformation(token, windows.TokenOwner, (*byte)(unsafe.Pointer(&owning)), uint32(unsafe.Sizeof(owning)))",
	)
	body = source_function(t, "main.go", "func main(")
	source_order(t, "main", body, "state_guard()", "state_appoint()", "log_start()", "windows_service_run()")
	// A reparse point on the way to a reserved directory is followed only
	// once state_tied ties it to a trusted maker, through the walk's own
	// handles: opened relative to the one above as itself, read through its
	// own handle, what it leads to read through that same handle, and the
	// walk started over from there, so that a reparse point on the way it
	// leads is judged too; never an open that follows one, and never a second
	// open by name.
	body = source_function(t, "state_windows.go", "func state_tracing(")
	source_order(t, "state_tracing", body,
		"state_handle(root, windows.READ_CONTROL)",
		"state_relative(handle, name, windows.READ_CONTROL, false, windows.FILE_OPEN, 0, nil)",
		"state_read(windows.Handle(node), name, true)",
		"if failure == nil && object.attributes&ini_reparse != 0 && object.tag&state_surrogate != 0 {",
		"destination, below, readable := state_pointed(windows.Handle(node))",
		"if !readable || followings >= state_followings || !state_tied(object, above, judge) {",
		"if below, readable = state_resolved(names[:index], below); !readable {",
		"return state_tracing(destination, append(below, names[index+1:]...), path, judge, followings+1)",
		"state_location(handle, path)",
	)
	if strings.Contains(body, "ini_final") || strings.Contains(body, "state_handle(path") || strings.Contains(body, "NtCreateFile") {
		t.Errorf("state_tracing opens the path again by name, or follows a reparse point it did not judge:\n%s", body)
	}
	body = source_function(t, "state_windows.go", "func state_pointed(")
	source_order(t, "state_pointed", body, "windows.DeviceIoControl(handle, windows.FSCTL_GET_REPARSE_POINT,", "state_destination(data[:returned])")
	// Two starts claim the directory holding a state directory before either
	// opens it, through a mutex in a private namespace bounded by
	// Administrators, which no other account can make or open whatever name
	// it computes; a start that holds the group and cannot make the claim is
	// refused, never let go on without one.
	body = source_function(t, "state_windows.go", "func (system state_system) claim(")
	source_order(t, "claim", body,
		"system.reference(node, path)",
		"windows.SecurityDescriptorFromString(descriptor)",
		"`%s\\state-%016x-%x`, state_alias,",
		"runtime.LockOSThread()",
		"namespace, err := state_namespace()",
		"if !state_administering() {\n\t\t\treturn func() {}, nil\n\t\t}\n\t\treturn nil, state_squatted(path, err)",
		"state_namespaces.close.Call(namespace, 0)",
		"runtime.UnlockOSThread()",
		"windows.CreateMutex(&attributes, false, name)",
		"return nil, state_squatted(path, err)",
		"windows.WaitForSingleObject(mutex, 0)",
		"case event == uint32(windows.WAIT_TIMEOUT):",
		"return nil, state_claimed",
		"windows.ReleaseMutex(mutex)",
		"leave()",
	)
	if strings.Contains(body, `Global\`) {
		t.Errorf("claim names its mutex in the global namespace, where any account can make one first:\n%s", body)
	}
	body = source_function(t, "state_windows.go", "func state_namespace(")
	source_order(t, "state_namespace", body,
		"state_namespaces.boundary.Call(",
		"windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)",
		"state_namespaces.add.Call(uintptr(unsafe.Pointer(&boundary)), uintptr(unsafe.Pointer(administrators)))",
		`windows.SecurityDescriptorFromString("D:P(A;;GA;;;SY)(A;;GA;;;BA)")`,
		"state_namespaces.create.Call(",
		"errors.Is(err, windows.ERROR_ALREADY_EXISTS)",
		"state_namespaces.open.Call(",
		"if err := state_namespaced(windows.Handle(namespace)); err != nil {",
	)
	// One another process made is trusted only when SYSTEM or
	// Administrators own it: a token holding Administrators for denying
	// alone may pass the boundary's check, and would own what it made.
	body = source_function(t, "state_windows.go", "func state_namespaced(")
	source_order(t, "state_namespaced", body,
		"windows.GetSecurityInfo(namespace, windows.SE_KERNEL_OBJECT, windows.OWNER_SECURITY_INFORMATION)",
		"security.Owner()",
		`if made := owner.String(); made != "S-1-5-18" && made != "S-1-5-32-544" {`+"\n\t\treturn fmt.Errorf(",
		"return nil",
	)
	body = source_function(t, "state_windows.go", "func state_reserve(")
	source_order(t, "state_reserve", body,
		"final, followed := state_traced(absolute, judge)",
		"if !followed {\n\t\t\tif final, err = state_long(absolute); err != nil {",
		"windows.GetSystemWindowsDirectory()",
		`add(system, "the Windows directory", state_inside)`,
		`add(folder(windows.FOLDERID_ProgramData), "ProgramData", state_itself)`,
		`add(state_base(), "ProgramData\\Mochi", state_itself)`,
		`add(folder(windows.FOLDERID_ProgramFiles), "Program Files", state_inside)`,
		`add(folder(windows.FOLDERID_ProgramFilesX86), "Program Files (x86)", state_inside)`,
		"os.Executable()",
		`add(filepath.Dir(program), "the directory holding this server's program", state_holding)`,
		`add(folder(windows.FOLDERID_UserProfiles), "the folder holding each account's", state_profiles)`,
		`add(folder(windows.FOLDERID_Public), "Public", state_itself)`,
		`add(filepath.Join(state_base(), "data"), "mochi-server's data directory", state_overlap)`,
		`add(filepath.Join(state_base(), "cache"), "mochi-server's cache directory", state_overlap)`,
		"registry.OpenKey(registry.LOCAL_MACHINE, `Software\\Mochi`, registry.QUERY_VALUE)",
	)
	body = source_function(t, "state_windows.go", "func state_configured(")
	source_order(t, "state_configured", body,
		"windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)",
		"windows.OpenService(manager, name, windows.SERVICE_QUERY_CONFIG)",
		"if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {\n\t\treturn \"\", nil",
		"windows.QueryServiceConfig(service, config, size, &size)",
		"state_principal(windows.UTF16PtrToString(config.ServiceStartName), computer)",
		"windows.LookupSID(\"\", account)",
	)
	// Read, and a failure warned of, once a start: ini_check asks for the
	// configuration and the default, and state_prepare for the directories.
	body = source_function(t, "state_windows.go", "func state_service(")
	source_order(t, "state_service", body,
		"state_service_once.Do(func() {",
		"identity, err := state_configured()",
		"warn(",
		"state_service_identity = identity",
		"})\n\treturn state_service_identity",
	)
	source, err := os.ReadFile("state_windows.go")
	if err != nil {
		t.Fatal(err)
	}
	if count := strings.Count(string(source), "= state_configured()"); count != 1 {
		t.Errorf("state_configured is called %d times, want once, inside state_service's once", count)
	}
	body = source_function(t, "state_windows.go", "func state_volume(")
	source_order(t, "state_volume", body,
		"windows.GetVolumeInformationByHandle(handle, nil, 0, nil, nil, &flags, nil, 0)",
		"return state_lockable(flags), nil",
	)
}

// TestStateOpensThroughHandles is pinned at source level: the Windows calls
// cannot run here. The walks opened each directory by its \\?\ name built
// from the root, so a directory renamed and replaced by a junction between
// one level's check and the next open sent the next open elsewhere. Only a
// volume's root is now opened by name; every name below it is opened, made
// and created relative to its directory's handle with NtCreateFile, one
// component at a time, as itself, a named pipe allowed only to identify the
// server, an entry being deleted said as such; renamed by
// NtSetInformationFile's FileRenameInformation naming the directory's handle,
// never SetFileInformationByHandle's FileRenameInfo, which may take the name
// relative to the current directory; deleted through its own handle with
// POSIX semantics, the read-only attribute cleared through a handle reopened
// from it where Windows cannot ignore it, then the plain disposition where
// POSIX semantics are not supported; copied through the two handles with the
// times and attributes carried and the copy flushed; and locked through the
// handle the walk judged.
func TestStateOpensThroughHandles(t *testing.T) {
	body := source_function(t, "state_windows.go", "func state_relative(")
	source_order(t, "state_relative", body,
		"return state_native(parent, name, access|windows.SYNCHRONIZE|windows.FILE_READ_ATTRIBUTES, held, disposition, options|windows.FILE_SYNCHRONOUS_IO_NONALERT, security)",
	)
	body = source_function(t, "state_windows.go", "func state_native(")
	source_order(t, "state_native", body,
		"state_name(name)",
		"windows.NewNTUnicodeString(name)",
		"windows.SECURITY_QUALITY_OF_SERVICE{ImpersonationLevel: windows.SecurityIdentification, ContextTrackingMode: windows.SECURITY_STATIC_TRACKING}",
		"quality.Length = uint32(unsafe.Sizeof(quality))",
		"windows.OBJECT_ATTRIBUTES{RootDirectory: parent, ObjectName: object, Attributes: windows.OBJ_CASE_INSENSITIVE, SecurityDescriptor: security, SecurityQoS: &quality}",
		"attributes.Length = uint32(unsafe.Sizeof(attributes))",
		"share := uint32(windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE)",
		"if held {\n\t\tshare = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE\n\t}",
		"windows.NtCreateFile(&handle, access, &attributes, &status, nil,",
		"windows.FILE_ATTRIBUTE_NORMAL, share,",
		"disposition, options|windows.FILE_OPEN_REPARSE_POINT|windows.FILE_OPEN_FOR_BACKUP_INTENT, 0, 0)",
		"errors.As(err, &code) && code == windows.STATUS_DELETE_PENDING",
		"return 0, windows.ERROR_DELETE_PENDING",
		"code.Errno()",
	)
	for _, c := range []struct{ method, call string }{
		{"root(", "state_handle(path, windows.READ_CONTROL)\n\treturn uintptr(handle), err"},
		{"reopen(", "state_reopen.Call(node, uintptr(access|windows.SYNCHRONIZE|windows.FILE_READ_ATTRIBUTES),\n\t\twindows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,\n\t\twindows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT)"},
		{"open(", "state_relative(windows.Handle(parent), name, access, false, windows.FILE_OPEN, 0, nil)"},
		{"hold(", "state_relative(windows.Handle(parent), name, access, true, windows.FILE_OPEN, 0, nil)"},
		{"make(", "windows.SecurityDescriptorFromString(descriptor)"},
		{"make(", "state_relative(windows.Handle(parent), name, access, true, windows.FILE_CREATE, windows.FILE_DIRECTORY_FILE, security)"},
		{"create(", "state_relative(windows.Handle(parent), name, windows.GENERIC_WRITE, false, windows.FILE_CREATE, windows.FILE_NON_DIRECTORY_FILE, nil)"},
		{"seal(", "windows.SetKernelObjectSecurity(windows.Handle(node), windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, parsed)"},
		{"denied(", "errors.Is(err, windows.ERROR_ACCESS_DENIED)"},
		{"read(", "state_read(windows.Handle(node), path, persistent)"},
		{"list(", "state_names(windows.Handle(node), path)"},
		{"final(", "state_location(windows.Handle(node), path)"},
		{"volume(", "state_volume(windows.Handle(node), path)"},
	} {
		if body := source_function(t, "state_windows.go", "func (state_system) "+c.method); !strings.Contains(body, c.call) {
			t.Errorf("state_system's %s does not call %s:\n%s", c.method, c.call, body)
		}
	}
	body = source_function(t, "state_windows.go", "func (state_system) rename(")
	source_order(t, "rename", body,
		"state_name(name)",
		"information := state_renaming(parent, name)",
		"buffer := make([]uint64, (len(information)+7)/8)",
		"copy(aligned, information)",
		"windows.NtSetInformationFile(windows.Handle(node), &block, &aligned[0], uint32(len(information)), windows.FileRenameInformation)",
		"code.Errno()",
	)
	// A move out opens what it moves as itself, asking only to delete it and
	// read its attributes, which the directory holding it grants whatever its
	// own list says: never to wait on it, which a planted list could deny,
	// refusing the move. It renames it through that handle: a link is moved,
	// never followed.
	relocate := source_function(t, "state_windows.go", "func (system state_system) relocate(")
	source_order(t, "relocate", relocate,
		"state_native(windows.Handle(parent), name, windows.DELETE|windows.FILE_READ_ATTRIBUTES, false, windows.FILE_OPEN, 0, nil)",
		"windows.NtQueryInformationFile(windows.Handle(node), &status, (*byte)(unsafe.Pointer(&basic[0])), uint32(unsafe.Sizeof(basic)), windows.FileBasicInformation)",
		"return uint32(basic[4]), system.rename(node, place, name)",
	)
	if strings.Contains(relocate, "state_relative(") || strings.Contains(relocate, "SYNCHRONIZE") {
		t.Errorf("relocate asks for the right to wait on what it moves:\n%s", relocate)
	}
	if strings.Contains(body, "SetFileInformationByHandle") || strings.Contains(body, "FileRenameInfo,") {
		t.Errorf("rename asks Win32, which may take the name relative to the current directory:\n%s", body)
	}
	body = source_function(t, "state_windows.go", "func (state_system) remove(")
	source_order(t, "remove", body,
		"state_disposition(handle, windows.FileDispositionInformationEx, windows.FILE_DISPOSITION_DELETE|windows.FILE_DISPOSITION_POSIX_SEMANTICS|windows.FILE_DISPOSITION_IGNORE_READONLY_ATTRIBUTE, 4)",
		"if err == nil || !state_unsupported(err) {\n\t\treturn err",
		"state_writable(handle)",
		"state_disposition(handle, windows.FileDispositionInformationEx, windows.FILE_DISPOSITION_DELETE|windows.FILE_DISPOSITION_POSIX_SEMANTICS, 4)",
		"if err == nil || !state_unsupported(err) {\n\t\treturn err",
		"state_disposition(handle, windows.FileDispositionInformation, 1, 1)",
	)
	// A running program's file, which Win32 refuses to delete as denied
	// access, is told apart by its NTSTATUS, and said as held.
	body = source_function(t, "state_windows.go", "func state_disposition(")
	source_order(t, "state_disposition", body,
		"windows.NtSetInformationFile(handle, &block, (*byte)(unsafe.Pointer(&value)), size, class)",
		"code == windows.STATUS_CANNOT_DELETE:\n\t\treturn windows.ERROR_USER_MAPPED_FILE",
		"code.Errno()",
	)
	body = source_function(t, "state_windows.go", "func state_writable(")
	source_order(t, "state_writable", body,
		"windows.GetFileInformationByHandleEx(handle, windows.FileBasicInfo,",
		"basic.attributes&windows.FILE_ATTRIBUTE_READONLY == 0",
		"state_reopen.Call(uintptr(handle), windows.FILE_WRITE_ATTRIBUTES,",
		"windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT)",
		"basic.attributes &^ windows.FILE_ATTRIBUTE_READONLY",
		"windows.SetFileInformationByHandle(windows.Handle(writer), windows.FileBasicInfo,",
	)
	body = source_function(t, "state_windows.go", "func (state_system) copy(")
	source_order(t, "copy", body,
		"windows.ReadFile(source, buffer, &count, nil)",
		"copied.Write(buffer[:count])",
		"windows.WriteFile(destination, buffer[written:count], &done, nil)",
		"windows.Seek(source, 0, 0)",
		"again.Write(buffer[:count])",
		"if !bytes.Equal(copied.Sum(nil), again.Sum(nil)) {",
		"windows.ERROR_SHARING_VIOLATION",
		"windows.GetFileInformationByHandleEx(source, windows.FileBasicInfo,",
		"basic.attributes &= state_settable",
		"windows.SetFileInformationByHandle(destination, windows.FileBasicInfo,",
		"return windows.FlushFileBuffers(destination)",
	)
	body = source_function(t, "state_windows.go", "func (state_system) lock(")
	source_order(t, "lock", body,
		"windows.SecurityDescriptorFromString(descriptor)",
		"parsed.DACL()",
		"windows.SetSecurityInfo(\n\t\twindows.Handle(node),",
		"windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION",
	)
	body = source_function(t, "state_windows.go", "func (state_system) held(")
	for _, code := range []string{"ERROR_SHARING_VIOLATION", "ERROR_LOCK_VIOLATION", "ERROR_USER_MAPPED_FILE", "ERROR_DELETE_PENDING", "ERROR_DIR_NOT_EMPTY"} {
		if !strings.Contains(body, "windows."+code) {
			t.Errorf("held does not read %s as held:\n%s", code, body)
		}
	}
	// Refused access is judged by what it was refused (state_failure).
	if strings.Contains(body, "ERROR_ACCESS_DENIED") {
		t.Errorf("held reads refused access as held:\n%s", body)
	}
	body = source_function(t, "state_windows.go", "func state_absolute(")
	source_order(t, "state_absolute", body, "state_spelling(path)", "state_resolve(path)", "return state_long(absolute)")
	body = source_function(t, "state_windows.go", "func state_handle(")
	source_order(t, "state_handle", body, "state_absolute(path)", "windows.UTF16PtrFromString(long)", "windows.CreateFile(name, access,")
	body = source_function(t, "state_windows.go", "func state_read(")
	source_order(t, "state_read", body,
		"windows.GetFileType(handle)",
		"kind != windows.FILE_TYPE_DISK",
		"windows.GetFileInformationByHandle(handle, &information)",
		"if object.attributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {",
		"windows.GetFileInformationByHandleEx(handle, windows.FileAttributeTagInfo, (*byte)(unsafe.Pointer(&tagged)), uint32(unsafe.Sizeof(tagged)))",
		"object.tag = tagged.tag",
		"if object.tag == state_junction {\n\t\t\tobject.mounted = state_volumed(handle)",
		"if !security {\n\t\treturn object, nil",
		"windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)",
		"descriptor.Owner()",
		"state_list(descriptor, path, &object)",
	)
	body = source_function(t, "state_windows.go", "func state_list(")
	source_order(t, "state_list", body,
		"descriptor.Control()",
		"control&windows.SE_DACL_PROTECTED != 0",
		"descriptor.DACL()",
		"errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) || (err == nil && list == nil)",
		"object.null = true",
		"windows.GetAce(list, index, &raw)",
		"state_decode(unsafe.Slice((*byte)(unsafe.Pointer(raw)), raw.Header.AceSize))",
	)
}

// TestStateTrustsNoMembers is pinned at source level: a member of
// Administrators was trusted as an owner, through NetUserGetLocalGroups, but
// an administrator's processes that run without elevation carry the same SID,
// and the lookup can need a domain controller. The Windows judge is now
// state_trusted alone, and asks no group's members; an account's name is
// still looked up, for a refusal only.
func TestStateTrustsNoMembers(t *testing.T) {
	body := source_function(t, "state_windows.go", "func state_judgement(")
	source_order(t, "state_judgement", body,
		"trusted: func(identity string) bool { return state_trusted(identity, accounts) },",
		"name:    state_named,",
	)
	source, err := os.ReadFile("state_windows.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"netapi32", "NetUserGetLocalGroups", "NetApiBufferFree", "state_member"} {
		if strings.Contains(string(source), name) {
			t.Errorf("state_windows.go still asks for a group's members through %s", name)
		}
	}
}

// TestStateListsThroughTheHandle is pinned at source level: a directory is
// listed through its own handle, never by name.
func TestStateListsThroughTheHandle(t *testing.T) {
	if source, err := os.ReadFile("state_windows.go"); err != nil {
		t.Fatal(err)
	} else if strings.Contains(string(source), "repairs") {
		t.Error("state_windows.go still says the lock repairs an earlier installation")
	}
	body := source_function(t, "state_windows.go", "func state_names(")
	source_order(t, "state_names", body,
		"class := uint32(windows.FileFullDirectoryRestartInfo)",
		"windows.GetFileInformationByHandleEx(handle, class, &data[0], uint32(len(data)))",
		"errors.Is(err, windows.ERROR_NO_MORE_FILES)",
		"state_listing(data)",
		"class = windows.FileFullDirectoryInfo",
	)
}

// TestStateReadsEachObjectThroughOneHandle is pinned at source level. The
// check read a path's attributes with Lstat and its owner by name, listed a
// directory by name, and the lock was set by name, which follows a junction;
// each is now read, the listing taken and the lock set through one handle
// opened as the object itself, which the directory's is examined through just
// before the lock.
func TestStateReadsEachObjectThroughOneHandle(t *testing.T) {
	source, err := os.ReadFile("state_windows.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"SetNamedSecurityInfo", "GetNamedSecurityInfo", "os.Lstat", "os.Stat", "os.ReadDir", "MkdirAll"} {
		if strings.Contains(string(source), name) {
			t.Errorf("state_windows.go reads, lists, makes or locks a path by name with %s", name)
		}
	}
	body := source_function(t, "state_windows.go", "func state_handle(")
	if !strings.Contains(body, "windows.CreateFile(name, access,\n\t\twindows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,\n\t\tnil, windows.OPEN_EXISTING,\n\t\twindows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)") {
		t.Errorf("state_handle does not open the object itself, sharing everything:\n%s", body)
	}
	body = source_function(t, "state_windows.go", "func state_inspect(")
	source_order(t, "state_inspect", body,
		"state_handle(path, windows.READ_CONTROL)",
		"state_examine(handle, path, state_along, judge)",
		"return state_linked(path, object.attributes, object.links)",
	)
	body = source_function(t, "state_windows.go", "func state_examine(")
	source_order(t, "state_examine", body,
		"state_read(handle, path, true)",
		"state_examined(path, \"\", object, place, judge)",
	)
	// The walks, the checks, the lock and the replacement are state.go's,
	// through state_files: none opens anything by name.
	for _, name := range []string{"func state_walk(", "func state_check(", "func state_secure(", "func state_tree(", "func state_branch("} {
		if strings.Contains(string(source), name) {
			t.Errorf("state_windows.go has its own %s", name)
		}
	}
	portable, err := os.ReadFile("state.go")
	if err != nil {
		t.Fatal(err)
	}
	start := strings.Index(string(portable), "type state_files interface")
	if start < 0 {
		t.Fatal("state.go has no state_files")
	}
	for _, name := range []string{"os.", "filepath.", "state_handle(", "state_absolute("} {
		if strings.Contains(string(portable)[start:], name) {
			t.Errorf("state.go's walks open, or name a path, through %s", name)
		}
	}
}

// TestStateGuardsRedirection is pinned at source level: Windows 11 can refuse,
// for a whole process, to follow a junction an account other than an
// administrator made. The server asks for that first thing in main, before
// anything is opened: ProcessRedirectionTrustPolicy, 16 in
// PROCESS_MITIGATION_POLICY, with EnforceRedirectionTrust, bit 0, through
// kernel32, a failure where Windows lacks it ignored.
func TestStateGuardsRedirection(t *testing.T) {
	body := source_function(t, "main.go", "func main(")
	source_order(t, "main", body, "state_guard()", "log_start()", "windows_service_run()")
	if strings.Index(body, "state_guard()") > strings.Index(body, "log_start()") {
		t.Errorf("main opens something before state_guard:\n%s", body)
	}
	source, err := os.ReadFile("state_windows.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, piece := range []string{
		"state_redirection = 16",
		"state_enforce     = 0x00000001",
		"var state_mitigation = windows.NewLazySystemDLL(\"kernel32.dll\").NewProc(\"SetProcessMitigationPolicy\")",
	} {
		if !strings.Contains(string(source), piece) {
			t.Errorf("state_windows.go has no %q", piece)
		}
	}
	body = source_function(t, "state_windows.go", "func state_guard(")
	source_order(t, "state_guard", body,
		"state_mitigation.Find() != nil",
		"flags := uint32(state_enforce)",
		"state_mitigation.Call(state_redirection, uintptr(unsafe.Pointer(&flags)), unsafe.Sizeof(flags))",
	)
}

// TestStateOpensTheOldIdentityAsItself is pinned at source level. The old
// world.id was opened with os.Open, at every start, as SYSTEM, through any
// link: a junction to \RPC Control and an object manager link to a named pipe
// handed the pipe's owner SYSTEM to act as. Each directory on the way is
// examined first, the file is opened as itself by its \\?\ name with only
// identification allowed, and nothing is read before it is shown to be a
// regular file on disk at the path it was opened by.
func TestStateOpensTheOldIdentityAsItself(t *testing.T) {
	body := source_function(t, "state_windows.go", "func state_open(")
	source_order(t, "state_open", body,
		"state_components(path)",
		"for _, component := range components[:len(components)-1] {",
		"state_inspect(component, judge)",
		"long, err := state_absolute(path)",
		"windows.UTF16PtrFromString(long)",
		"windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING,\n\t\twindows.FILE_FLAG_OPEN_REPARSE_POINT|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)",
		"state_examine(handle, path, state_below, judge)",
		"object.attributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0",
		"state_final(handle, path)",
		"file.Close()",
		"return file, nil",
	)
	body = source_function(t, "state_windows.go", "func state_final(")
	source_order(t, "state_final", body, "state_location(handle, path)", "!state_same(final, path)")
	body = source_function(t, "state_windows.go", "func state_location(")
	source_order(t, "state_location", body, "windows.GetFinalPathNameByHandle(handle, &buffer[0], uint32(len(buffer)), 0)")
	// The current world.id is looked for before the old one is opened at all.
	body = source_function(t, "state.go", "func state_migrate(")
	source_order(t, "state_migrate", body, "os.Lstat(destination)", "return false, nil", "state_identity(open,")
}

// TestStateRefusalReachesTheLog is pinned at source level: the Windows calls
// cannot run here. The service's log was opened by name in ProgramData\Mochi,
// where any local account may create a file, so one could make it first, own
// it and read the log. It is now opened in the [world] data directory once
// state_prepare has checked and locked it, with what was logged before written
// to it first; a refusal before then stops the server and goes to the Windows
// event log as well, where the service's operator can read it.
func TestStateRefusalReachesTheLog(t *testing.T) {
	body := source_function(t, "main.go", "func main(")
	source_order(t, "main", body, "log_start()", "windows_service_run()", "main_serve()")
	if strings.Contains(body, "windows_service_redirect_logs") {
		t.Errorf("main opens the service's log before the state directory is locked:\n%s", body)
	}
	body = source_function(t, "main.go", "func main_serve(")
	source_order(t, "main_serve", body,
		"if seeded, err := ini_seed(*path, ini_installer(), ini_check); err != nil {\n\t\tmain_failure(\"startup: %v\", err)\n\t\treturn 1\n\t}",
		"if err := ini_load(*path, ini_installer(), ini_check); err != nil {\n\t\tmain_failure(\"startup: %v\", err)\n\t\treturn 1\n\t}",
		"if err := state_prepare(); errors.Is(err, state_stopped) || err == nil && state_halted() {",
		"if errors.As(err, &report) {\n\t\t\twarn(\"startup: %v\", report.moves)\n\t\t}", // what was moved before a stop (#543)
		"log_notice()\n\t\treturn 0",
		"} else if err != nil {\n\t\tmain_failure(\"startup: %v\", err)\n\t\treturn 1\n\t}",
		"windows_service_redirect_logs(ini_string(\"world\", \"data\", state_directory()))",
		"games_register(",
		"if main_stopped() {\n\t\treturn 0\n\t}\n\tif err := certificate_start(); err != nil {",
		"lobby_start(fatal)",
		"transport_start(fatal)",
		"if main_stopped() {\n\t\treturn 0\n\t}\n\tlisting_start()",
	)
	if count := strings.Count(body, "windows_service_redirect_logs("); count != 1 {
		t.Errorf("main_serve opens the service's log %d times, want once", count)
	}
	body = source_function(t, "main.go", "func main_stopped(")
	source_order(t, "main_stopped", body, "if !state_halted() {", "info(")
	body = source_function(t, "main.go", "func main_failure(")
	source_order(t, "main_failure", body, "warn(format, values...)", "log_release(nil)")
	// Running, accepting a stop and a shutdown, is reported before main_serve
	// starts the lock, and a stop asks the lock to end at its next step.
	body = source_function(t, "service_windows.go", "func (s *service) Execute(")
	source_order(t, "Execute", body,
		"const accept = svc.AcceptStop | svc.AcceptShutdown",
		"status <- svc.Status{State: svc.Running, Accepts: accept}",
		"done <- main_serve()",
		"case svc.Stop, svc.Shutdown:\n\t\t\t\tstate_halting.Store(true)",
		"stopping <- struct{}{}",
	)
	if strings.Contains(body, "svc.StartPending") {
		t.Errorf("Execute reports the service as starting, which Windows will not stop:\n%s", body)
	}
	body = source_function(t, "service_windows.go", "func windows_service_run(")
	source_order(t, "windows_service_run", body, "svc.IsWindowsService()", "log_hold()", "svc.Run(service_name, ", "windows_service_event(")
	body = source_function(t, "service_windows.go", "func windows_service_redirect_logs(")
	source_order(t, "windows_service_redirect_logs", body,
		"svc.IsWindowsService()",
		"path := filepath.Join(directory, \"mochi-world.log\")",
		"os.OpenFile(path, ",
		"log_release(nil)",
		"log_release(file)",
	)
	if strings.Contains(body, "ProgramData") || strings.Contains(body, "MkdirAll") {
		t.Errorf("the service's log is opened outside the state directory:\n%s", body)
	}
	body = source_function(t, "service_windows.go", "func windows_service_event(")
	source_order(t, "windows_service_event", body, "windows_service_write(message, windows.EVENTLOG_ERROR_TYPE)")
	body = source_function(t, "service_windows.go", "func windows_service_notice(")
	source_order(t, "windows_service_notice", body, "windows_service_write(message, windows.EVENTLOG_INFORMATION_TYPE)")
	body = source_function(t, "service_windows.go", "func windows_service_write(")
	source_order(t, "windows_service_write", body, "svc.IsWindowsService()", "eventlog.Open(service_name)", "events.Info(1, message)", "events.Error(1, message)")
}

// TestConfigurationReadAsItself is pinned at source level: the Windows calls
// cannot run here. world.conf at the installer's path, and the default beside
// it, are judged by ini_examine, which TestIniExamine runs, through the
// Windows handles, by the accounts the directories trust, once the spelling
// is judged and the path made absolute; a [tls] key as a secret as well. A
// missing file is not passed, since the path could be filled between the
// check and the read. Off Windows nothing is the installer's.
func TestConfigurationReadAsItself(t *testing.T) {
	if body := source_function(t, "state_windows.go", "func ini_check("); !strings.Contains(body, "return ini_judged(path, ini_examination{})") {
		t.Errorf("ini_check does not judge path as a configuration, restored to its path:\n%s", body)
	}
	// A [tls] file the server moves out is restored into the [world] data
	// directory as this start locked it, by the path it locked, never to its
	// own path, which any account may read and put a link at before the
	// copy, nor into a directory left open on a volume that keeps no access
	// lists; and a reload moves nothing.
	if body := source_function(t, "state_windows.go", "func ini_served("); !strings.Contains(body, `return ini_judged(path, ini_examination{served: true, restore: state_secured, running: running})`) {
		t.Errorf("ini_served does not restore into the [world] data directory locked:\n%s", body)
	}
	if body := source_function(t, "state_windows.go", "func ini_secret("); !strings.Contains(body, `return ini_judged(path, ini_examination{served: true, secret: true, restore: state_secured, running: running})`) {
		t.Errorf("ini_secret does not judge path as a secret restored into the [world] data directory locked:\n%s", body)
	}
	body := source_function(t, "state_windows.go", "func state_prepare(")
	source_order(t, "state_prepare", body,
		"absolute, err := state_resolve(directory)",
		"persistent, err := state_ready(state_system{}, absolute, keys[directory], accounts, bounds, judge)",
		"if !persistent {",
		"} else if directory == data {\n\t\t\tstate_secured = absolute\n\t\t}",
	)
	body = source_function(t, "certificate.go", "func certificate_operator(")
	source_order(t, "certificate_operator", body, "current, kept := certificate_kept(state)", "pair, err := certificate_load(current != nil)")
	if body := source_function(t, "certificate.go", "var (\n\tcertificate_check"); !strings.Contains(body, "certificate_check  = ini_served") {
		t.Errorf("the [tls] certificate is not judged by ini_served:\n%s", body)
	}
	body = source_function(t, "state_windows.go", "func ini_judged(")
	source_order(t, "ini_judged", body,
		"user, err := state_user()",
		"accounts, judge := state_trust(user, groups, service)",
		"absolute, err := state_resolve(path)",
		"use.accounts, use.privileged = accounts, state_privileged(user, groups)",
		"return ini_examine(state_system{}, absolute, use, judge)",
	)
	// The judge trusts exactly the accounts the lock names (#546): an
	// elevated administrator's own account, which the lock leaves out, is
	// not trusted either.
	body = source_function(t, "state_windows.go", "func state_trust(")
	source_order(t, "state_trust", body, "accounts := state_granted(user, groups, service)", "return accounts, state_judgement(accounts)")
	if strings.Contains(body, "ErrNotExist") {
		t.Errorf("ini_judged passes a missing file:\n%s", body)
	}
	// The number of names comes from the handle the attributes do.
	body = source_function(t, "state_windows.go", "func state_read(")
	source_order(t, "state_read", body,
		"windows.GetFileInformationByHandle(handle, &information)",
		"object := state_object{attributes: information.FileAttributes, links: information.NumberOfLinks, persistent: security}",
	)
	body = source_function(t, "state_other.go", "func ini_installer(")
	if !strings.Contains(body, "return \"\"") {
		t.Errorf("off Windows a configuration is the installer's:\n%s", body)
	}
	// Another spelling of the installer's path is recognised from the name
	// Windows gives what the operator's path opens, or while it is missing its
	// directory (ini_spelled, which TestIniSpelled runs), following links with
	// only identification allowed; the installer's path is not opened before
	// ini_check walks to it.
	body = source_function(t, "state_windows.go", "func ini_same(")
	source_order(t, "ini_same", body,
		"filepath.Abs(path)",
		"filepath.Abs(installer)",
		"return ini_spelled(absolute, target, ini_final)",
	)
	body = source_function(t, "state_windows.go", "func ini_final(")
	source_order(t, "ini_final", body,
		"windows.UTF16PtrFromString(path)",
		"windows.CreateFile(name, 0,",
		"windows.FILE_FLAG_BACKUP_SEMANTICS|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)",
		"state_location(handle, path)",
	)
	if strings.Contains(body, "os.Stat") || strings.Contains(body, "FILE_FLAG_OPEN_REPARSE_POINT") {
		t.Errorf("ini_final does not follow links as reading does:\n%s", body)
	}
	// The configuration is put in place by a rename that never replaces.
	body = source_function(t, "state_windows.go", "func ini_place(")
	source_order(t, "ini_place", body, "windows.MoveFileEx(from, to, windows.MOVEFILE_WRITE_THROUGH)")
	if strings.Contains(body, "REPLACE_EXISTING") {
		t.Errorf("ini_place may replace a configuration:\n%s", body)
	}
}

// TestInstallerTlsInTheStateDirectory: the template's [tls] lines named
// ProgramData\Mochi itself, where every local account may read a file and
// create one while it is missing. They name the state directory, which only
// the server and Administrators may change.
func TestInstallerTlsInTheStateDirectory(t *testing.T) {
	template, err := os.ReadFile("../build/msi/world.conf")
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, line := range strings.Split(string(template), "\n") {
		for _, key := range []string{"#certificate = ", "#key = "} {
			if value, cut := strings.CutPrefix(line, key); cut {
				found++
				if !strings.HasPrefix(value, `C:\ProgramData\Mochi\world\`) {
					t.Errorf("world.conf's %s names %s, outside the state directory", strings.TrimSuffix(key, " = "), value)
				}
			}
		}
	}
	if found != 2 {
		t.Errorf("world.conf has %d [tls] file lines, want the certificate and the key", found)
	}
}

// The accounts the trees state_fake holds name.
const (
	state_mallory = "S-1-5-21-1004336348-1177238915-682003330-1002"
	state_users   = "S-1-5-32-545"
)

// state_names_of is how the trees' judges name the accounts they do not trust.
var state_names_of = map[string]string{state_mallory: `HOST\mallory`, state_users: `BUILTIN\Users`}

// state_violation is the error state_fake gives for a sharing violation, and
// state_denial for refused access.
var (
	state_violation = errors.New("the process cannot access the file because it is being used by another process")
	state_denial    = errors.New("access is denied")
)

// state_node is a file or a directory state_fake holds, number its file id.
// A reparse point's tag is a junction's unless tag says otherwise, and
// mounted says the junction mounts a volume.
type state_node struct {
	number    uint64
	name      string
	parent    *state_node
	directory bool
	reparse   bool
	encrypted bool
	tag       uint32
	mounted   bool
	links     uint32
	object    state_object // its owner, entries, null and protected
	children  map[string]*state_node
	content   string
	gone      bool
}

// state_fake is a Windows file system held in memory, as state_files: each
// volume's root by its name, each drive SUBST or a mapped letter makes by the
// directory it leads to, and the handles open to its nodes. Each call is
// recorded in calls, as its name and the path it acts on, each lock, which
// passes its list down, in locks, each list put on one node alone in seals,
// as its path and the list, and hook, when set, is asked before each call
// acts; an error it returns is the call's. What the server makes is owned by
// account.
type state_fake struct {
	t          *testing.T
	volumes    map[string]*state_node
	persistent map[*state_node]bool
	letters    map[string]*state_node
	handles    map[uintptr]*state_node
	modes      map[uintptr]int
	accesses   map[string]uint32 // the access each open, hold and reopen asked for, by call and path
	next       uintptr
	numbered   uint64
	account    string
	hook       func(call string, path string) error
	calls      []string
	locks      []string
	seals      []string
	claims     map[*state_node]bool // the directories claimed, by claim
}

// state_unique_test is what state_unique gives in the tests through
// state_faked, so the names a first lock gives beside the directory are
// known: world~new-0 and world~old-0.
const state_unique_test = "0"

// state_known has state_unique give state_unique_test until t ends, so the
// names a refusal or a first lock gives are known.
func state_known(t *testing.T) {
	unique := state_unique
	state_unique = func() string { return state_unique_test }
	t.Cleanup(func() { state_unique = unique })
}

// state_faked is a fake with C:\, its root's entries as Windows gives them,
// and ProgramData\Mochi under ProgramData's protected entries, which let
// Users read everything and create files and directories; it fails t if a
// handle is left open.
func state_faked(t *testing.T) *state_fake {
	state_known(t)
	f := &state_fake{t: t, volumes: map[string]*state_node{}, persistent: map[*state_node]bool{}, letters: map[string]*state_node{}, handles: map[uintptr]*state_node{}, modes: map[uintptr]int{}, accesses: map[string]uint32{}, account: "S-1-5-18", claims: map[*state_node]bool{}}
	full := func(identity string, flags uint8) state_entry {
		return state_entry{identity: identity, mask: 0x001F01FF, flags: flags}
	}
	root := f.mount(`C:\`, "C:", state_installer, []state_entry{
		full("S-1-5-18", 0x03), full("S-1-5-32-544", 0x03), {identity: state_users, mask: 0x001200A9, flags: 0x03},
		{identity: "S-1-5-11", mask: 0x001301BF, flags: state_beneath | 0x03}, {identity: "S-1-5-11", mask: state_append},
	})
	data := f.attach(root, "ProgramData", true)
	data.object.protected = true
	data.object.entries = []state_entry{
		full("S-1-5-18", 0x03), full("S-1-5-32-544", 0x03), full("S-1-3-0", state_beneath|0x03),
		{identity: state_users, mask: 0x001200A9, flags: 0x03}, {identity: state_users, mask: 0x00000116, flags: 0x02},
	}
	f.attach(data, "Mochi", true)
	t.Cleanup(func() {
		if len(f.handles) > 0 {
			t.Errorf("%d handles left open", len(f.handles))
		}
	})
	return f
}

// mount adds a volume whose root is key, named name in a \\?\ path.
func (f *state_fake) mount(key string, name string, owner string, entries []state_entry) *state_node {
	f.numbered++
	node := &state_node{number: f.numbered, name: name, directory: true, links: 1, children: map[string]*state_node{}, object: state_object{owner: owner, entries: entries}}
	f.volumes[strings.ToUpper(key)] = node
	f.persistent[node] = true
	return node
}

// attach makes name in parent, owned by the fake's account, with the entries
// parent passes down.
func (f *state_fake) attach(parent *state_node, name string, directory bool) *state_node {
	f.numbered++
	node := &state_node{number: f.numbered, name: name, parent: parent, directory: directory, links: 1, children: map[string]*state_node{}}
	node.object = state_object{owner: f.account, entries: state_passed(parent, directory)}
	parent.children[strings.ToLower(name)] = node
	return node
}

// state_passed is what parent's entries pass down to a directory, or a file,
// made in it.
func state_passed(parent *state_node, directory bool) []state_entry {
	passed := []state_entry{}
	for _, entry := range parent.object.entries {
		bit := uint8(0x01) // OBJECT_INHERIT_ACE
		if directory {
			bit = 0x02 // CONTAINER_INHERIT_ACE
		}
		if entry.flags&bit == 0 {
			continue
		}
		flags := uint8(state_inherited)
		if directory {
			flags |= entry.flags & 0x03
		}
		passed = append(passed, state_entry{identity: entry.identity, mask: entry.mask, flags: flags, kind: entry.kind})
	}
	return passed
}

// state_propagate replaces what each node below node inherits with what
// node passes down, as SetSecurityInfo does, keeping each one's own entries.
func state_propagate(node *state_node) {
	for _, child := range node.children {
		if child.reparse {
			continue
		}
		if !child.object.protected {
			own := []state_entry{}
			for _, entry := range child.object.entries {
				if entry.flags&state_inherited == 0 {
					own = append(own, entry)
				}
			}
			child.object.entries = append(own, state_passed(node, child.directory)...)
		}
		if child.directory {
			state_propagate(child)
		}
	}
}

// state_parsed is what the SDDL the server writes reads as, as Windows parses
// it (TestStateSystemMarker): each entry granting, or with D denying.
func state_parsed(descriptor string) state_object {
	object := state_object{protected: strings.HasPrefix(descriptor, "D:P"), entries: []state_entry{}}
	identities := map[string]string{"SY": "S-1-5-18", "BA": "S-1-5-32-544", "OW": "S-1-3-4"}
	masks := map[string]uint32{"FA": 0x001F01FF, "SD": 0x00010000, "FW": 0x00120116, "FX": 0x001200A0, "FR": 0x00120089, "RC": 0x00020000, "WO": 0x00080000, "WD": 0x00040000}
	flags := map[string]uint8{"": 0, "OI": 0x01, "CI": 0x02, "OICI": 0x03}
	kinds := map[string]uint8{"A": 0x00, "D": 0x01}
	for _, part := range strings.Split(descriptor, "(")[1:] {
		fields := strings.Split(strings.TrimSuffix(part, ")"), ";")
		identity := fields[5]
		if known, found := identities[identity]; found {
			identity = known
		}
		mask, found := masks[fields[2]]
		if !found {
			parsed, err := strconv.ParseUint(strings.TrimPrefix(fields[2], "0x"), 16, 32)
			if err != nil {
				panic("state_parsed reads no " + fields[2])
			}
			mask = uint32(parsed)
		}
		object.entries = append(object.entries, state_entry{identity: identity, mask: mask, flags: flags[fields[1]], kind: kinds[fields[0]]})
	}
	return object
}

// at is the node at path, nil when there is none.
func (f *state_fake) at(path string) *state_node {
	root, names, err := state_split(path)
	if err != nil {
		f.t.Fatal(err)
	}
	node := f.volumes[strings.ToUpper(root)]
	for _, name := range names {
		if node == nil {
			return nil
		}
		node = node.children[strings.ToLower(name)]
	}
	return node
}

// lay makes path, a directory or a file, in the directory there already.
func (f *state_fake) lay(path string, directory bool) *state_node {
	parent, name, err := state_parent(path)
	if err != nil {
		f.t.Fatal(err)
	}
	above := f.at(parent)
	if above == nil {
		f.t.Fatalf("no %s to lay %s in", parent, path)
	}
	return f.attach(above, name, directory)
}

// file lays path, a file holding content.
func (f *state_fake) file(path string, content string) *state_node {
	node := f.lay(path, false)
	node.content = content
	return node
}

// named is node's \\?\ name.
func (f *state_fake) named(node *state_node) string {
	parts := []string{}
	for ; node.parent != nil; node = node.parent {
		parts = append([]string{node.name}, parts...)
	}
	return `\\?\` + node.name + `\` + strings.Join(parts, `\`)
}

// shown is node's path as a refusal shows it.
func (f *state_fake) shown(node *state_node) string {
	return state_shown(f.named(node))
}

func (f *state_fake) ask(call string, path string) error {
	f.calls = append(f.calls, call+" "+path)
	if f.hook != nil {
		return f.hook(call, path)
	}
	return nil
}

func (f *state_fake) handle(node *state_node) uintptr {
	f.next++
	f.handles[f.next] = node
	return f.next
}

func (f *state_fake) node(handle uintptr) *state_node {
	node := f.handles[handle]
	if node == nil {
		f.t.Fatalf("handle %d is not open", handle)
	}
	return node
}

// state_attributes is what Windows says node is.
func state_attributes(node *state_node) uint32 {
	attributes := uint32(0x20)
	if node.directory {
		attributes = ini_directory
	}
	if node.reparse {
		attributes |= ini_reparse
	}
	if node.encrypted {
		attributes |= state_encrypted
	}
	return attributes
}

func (f *state_fake) root(path string) (uintptr, error) {
	if err := f.ask("root", path); err != nil {
		return 0, err
	}
	node := f.letters[strings.ToUpper(path)]
	if node == nil {
		node = f.volumes[strings.ToUpper(path)]
	}
	if node == nil {
		return 0, fmt.Errorf("open %s: %w", path, fs.ErrNotExist)
	}
	return f.handle(node), nil
}

func (f *state_fake) final(handle uintptr, _ string) (string, error) {
	node := f.node(handle)
	if err := f.ask("final", f.shown(node)); err != nil {
		return "", err
	}
	return f.named(node), nil
}

func (f *state_fake) volume(handle uintptr, _ string) (bool, error) {
	node := f.node(handle)
	if err := f.ask("volume", f.shown(node)); err != nil {
		return false, err
	}
	for node.parent != nil {
		node = node.parent
	}
	return f.persistent[node], nil
}

func (f *state_fake) open(parent uintptr, name string, access uint32) (uintptr, error) {
	return f.opening("open", parent, name, access, false)
}

// reopen opens the node handle has open again, sharing everything, recorded
// as a call by the node's path.
func (f *state_fake) reopen(handle uintptr, _ string, access uint32) (uintptr, error) {
	node := f.node(handle)
	if err := f.ask("reopen", f.shown(node)); err != nil {
		return 0, err
	}
	for other, opened := range f.handles {
		if opened == node && access&state_delete != 0 && f.modes[other]&state_fake_holding != 0 {
			return 0, state_violation
		}
	}
	again := f.handle(node)
	if access&state_delete != 0 {
		f.modes[again] = state_fake_deleting
	}
	f.accesses["reopen "+f.shown(node)] |= access
	return again, nil
}

// freeze opens the node handle has open again, sharing only reading,
// recorded as a call by the node's path; a hook answering state_violation is
// another process holding it open for writing.
func (f *state_fake) freeze(handle uintptr, _ string, access uint32) (uintptr, error) {
	node := f.node(handle)
	if err := f.ask("freeze", f.shown(node)); err != nil {
		return 0, err
	}
	f.accesses["freeze "+f.shown(node)] |= access
	return f.handle(node), nil
}

// hold is open, sharing no right to delete or rename: as Windows does, it is
// refused while another handle to the node may delete it, and while it is
// open every open that asks to is refused.
func (f *state_fake) hold(parent uintptr, name string, access uint32) (uintptr, error) {
	return f.opening("hold", parent, name, access, true)
}

// The modes a handle state_fake gives was opened with.
const (
	state_fake_deleting = 1 << iota // with the right to delete or rename
	state_fake_holding              // sharing no right to delete or rename
)

// opening opens name relative to parent, as call, with access, holding it
// when holding is true, refusing as Windows would a mode another handle to
// the node conflicts with.
func (f *state_fake) opening(call string, parent uintptr, name string, access uint32, holding bool) (uintptr, error) {
	directory := f.node(parent)
	if err := state_name(name); err != nil {
		return 0, err
	}
	if err := f.ask(call, state_join(f.shown(directory), name)); err != nil {
		return 0, err
	}
	node := directory.children[strings.ToLower(name)]
	if node == nil {
		return 0, &fs.PathError{Op: call, Path: name, Err: fs.ErrNotExist}
	}
	mode := 0
	if access&state_delete != 0 {
		mode |= state_fake_deleting
	}
	if holding {
		mode |= state_fake_holding
	}
	for handle, other := range f.handles {
		if other == node && (mode&state_fake_deleting != 0 && f.modes[handle]&state_fake_holding != 0 || holding && f.modes[handle]&state_fake_deleting != 0) {
			return 0, state_violation
		}
	}
	handle := f.handle(node)
	f.modes[handle] = mode
	f.accesses[call+" "+state_join(f.shown(directory), name)] |= access
	return handle, nil
}

// make gives the directory it makes descriptor's list as its own, protected,
// as NtCreateFile does given a security descriptor, or what parent passes
// down when descriptor is "".
func (f *state_fake) make(parent uintptr, name string, _ uint32, descriptor string) (uintptr, error) {
	directory := f.node(parent)
	if err := state_name(name); err != nil {
		return 0, err
	}
	if err := f.ask("make", state_join(f.shown(directory), name)); err != nil {
		return 0, err
	}
	if directory.children[strings.ToLower(name)] != nil {
		return 0, &fs.PathError{Op: "make", Path: name, Err: fs.ErrExist}
	}
	node := f.attach(directory, name, true)
	if descriptor != "" {
		parsed := state_parsed(descriptor)
		node.object.entries, node.object.protected = parsed.entries, parsed.protected
	}
	handle := f.handle(node)
	f.modes[handle] = state_fake_deleting | state_fake_holding
	return handle, nil
}

func (f *state_fake) create(parent uintptr, name string) (uintptr, error) {
	directory := f.node(parent)
	if err := state_name(name); err != nil {
		return 0, err
	}
	if err := f.ask("create", state_join(f.shown(directory), name)); err != nil {
		return 0, err
	}
	if directory.children[strings.ToLower(name)] != nil {
		return 0, &fs.PathError{Op: "create", Path: name, Err: fs.ErrExist}
	}
	return f.handle(f.attach(directory, name, false)), nil
}

// read is recorded as attributes when it reads them alone, which a handle
// opened only to read attributes can, and as read when it reads the owner and
// the list too.
func (f *state_fake) read(handle uintptr, _ string, persistent bool) (state_object, error) {
	node := f.node(handle)
	call := "read"
	if !persistent {
		call = "attributes"
	}
	if err := f.ask(call, f.shown(node)); err != nil {
		return state_object{}, err
	}
	object := state_object{attributes: state_attributes(node), links: node.links, persistent: persistent}
	if node.reparse {
		object.tag, object.mounted = node.tag, node.mounted
		if object.tag == 0 {
			object.tag = state_junction
		}
	}
	if !persistent {
		return object, nil
	}
	object.owner, object.null, object.protected = node.object.owner, node.object.null, node.object.protected
	object.entries = slices.Clone(node.object.entries)
	return object, nil
}

// reference is node's number, on the volume its root's number names.
func (f *state_fake) reference(handle uintptr, _ string) (state_reference, error) {
	node := f.node(handle)
	if err := f.ask("reference", f.shown(node)); err != nil {
		return state_reference{}, err
	}
	root := node
	for root.parent != nil {
		root = root.parent
	}
	reference := state_reference{serial: root.number}
	binary.LittleEndian.PutUint64(reference.number[:], node.number)
	return reference, nil
}

func (f *state_fake) list(handle uintptr, _ string) ([]state_listed, error) {
	node := f.node(handle)
	if err := f.ask("list", f.shown(node)); err != nil {
		return nil, err
	}
	listed := []state_listed{}
	for _, key := range slices.Sorted(maps.Keys(node.children)) {
		child := node.children[key]
		listed = append(listed, state_listed{name: child.name, attributes: state_attributes(child)})
	}
	return listed, nil
}

// rename moves node into the directory parent's handle has open, as
// state_system's does through NtSetInformationFile's RootDirectory: the name
// is taken relative to that handle, never to the process's current directory,
// which SetFileInformationByHandle's FileRenameInfo may take it against, and
// which TestStateSystemPrimitives moves elsewhere to show the difference.
func (f *state_fake) rename(handle uintptr, parent uintptr, name string) error {
	node, directory := f.node(handle), f.node(parent)
	if err := state_name(name); err != nil {
		return err
	}
	if err := f.ask("rename", f.shown(node)); err != nil {
		return err
	}
	if directory.children[strings.ToLower(name)] != nil {
		return &fs.PathError{Op: "rename", Path: name, Err: fs.ErrExist}
	}
	delete(node.parent.children, strings.ToLower(node.name))
	node.name, node.parent = name, directory
	directory.children[strings.ToLower(name)] = node
	return nil
}

func (f *state_fake) remove(handle uintptr) error {
	node := f.node(handle)
	if err := f.ask("remove", f.shown(node)); err != nil {
		return err
	}
	if len(node.children) > 0 {
		return errors.New("the directory is not empty")
	}
	delete(node.parent.children, strings.ToLower(node.name))
	node.gone = true
	return nil
}

func (f *state_fake) copy(from uintptr, to uintptr) error {
	source, destination := f.node(from), f.node(to)
	if err := f.ask("copy", f.shown(source)); err != nil {
		return err
	}
	destination.content = source.content
	return nil
}

func (f *state_fake) target(descriptor string) (state_object, error) {
	return state_parsed(descriptor), nil
}

// lock fails, as a sharing violation, while any handle to node has the right
// to delete it: Windows passes the list down through opens of its own, which
// need not share deleting.
func (f *state_fake) lock(handle uintptr, descriptor string) error {
	node := f.node(handle)
	if err := f.ask("lock", f.shown(node)); err != nil {
		return err
	}
	for other, opened := range f.handles {
		if opened == node && f.modes[other]&state_fake_deleting != 0 {
			return state_violation
		}
	}
	parsed := state_parsed(descriptor)
	node.object.entries, node.object.protected, node.object.null = parsed.entries, true, false
	f.locks = append(f.locks, descriptor)
	state_propagate(node)
	return nil
}

// seal puts descriptor's list on node alone, passing nothing down, and records
// it in seals by node's path.
func (f *state_fake) seal(handle uintptr, descriptor string) error {
	node := f.node(handle)
	if err := f.ask("seal", f.shown(node)); err != nil {
		return err
	}
	parsed := state_parsed(descriptor)
	node.object.entries, node.object.protected, node.object.null = parsed.entries, true, false
	f.seals = append(f.seals, f.shown(node)+" "+descriptor)
	return nil
}

func (f *state_fake) held(err error) bool {
	return errors.Is(err, state_violation)
}

func (f *state_fake) denied(err error) bool {
	return errors.Is(err, state_denial)
}

func (f *state_fake) close(handle uintptr) {
	if _, found := f.handles[handle]; !found {
		f.t.Errorf("handle %d closed twice", handle)
	}
	delete(f.handles, handle)
	delete(f.modes, handle)
}

// relocate moves name in the directory parent has open into place, as
// Windows does for a handle asking only to delete it: whatever name's own
// list says, a denial of open or read never touching it, recorded as a call
// by its path. A handle another process holds to it, or to anything in a
// directory moved, that does not share deleting, as hold's, refuses it. It
// answers the attributes of what it moved.
func (f *state_fake) relocate(parent uintptr, name string, place uintptr) (uint32, error) {
	directory, into := f.node(parent), f.node(place)
	node := directory.children[strings.ToLower(name)]
	if node == nil {
		return 0, &fs.PathError{Op: "relocate", Path: name, Err: fs.ErrNotExist}
	}
	if err := f.ask("relocate", f.shown(node)); err != nil {
		return 0, err
	}
	for handle, opened := range f.handles {
		for inside := opened; inside != nil; inside = inside.parent {
			if inside == node && f.modes[handle]&state_fake_holding != 0 {
				return 0, state_violation
			}
		}
	}
	if into.children[strings.ToLower(node.name)] != nil {
		return 0, &fs.PathError{Op: "relocate", Path: name, Err: fs.ErrExist}
	}
	delete(directory.children, strings.ToLower(node.name))
	node.parent = into
	into.children[strings.ToLower(node.name)] = node
	return state_attributes(node), nil
}

// claim claims the directory handle has open, as a named mutex does: once
// at a time, whatever handles to it are open, recorded as a call by its path.
func (f *state_fake) claim(handle uintptr, _ string, _ string) (func(), error) {
	node := f.node(handle)
	if err := f.ask("claim", f.shown(node)); err != nil {
		return nil, err
	}
	if f.claims[node] {
		return nil, state_claimed
	}
	f.claims[node] = true
	return func() { delete(f.claims, node) }, nil
}

// state_called fails t unless f made each of calls, each after the one
// before it.
func state_called(t *testing.T, f *state_fake, calls ...string) {
	t.Helper()
	position := 0
	for index, call := range calls {
		found := slices.Index(f.calls[position:], call)
		if found < 0 {
			after := "the start"
			if index > 0 {
				after = calls[index-1]
			}
			t.Errorf("no %q after %q in %q", call, after, f.calls)
			return
		}
		position += found + 1
	}
}

// state_world lays C:\ProgramData\Mochi\world as an earlier release left it,
// under ProgramData's entries: the listing id, the service's log, and an ACME
// cache holding a directory, and returns each node by its path below it.
func state_world(f *state_fake) map[string]*state_node {
	directory := `C:\ProgramData\Mochi\world`
	f.lay(directory, true)
	nodes := map[string]*state_node{}
	for _, name := range []string{"acme", `acme\deep`} {
		nodes[name] = f.lay(state_join(directory, name), true)
	}
	for name, content := range map[string]string{"world.id": "id", "mochi-world.log": "log", `acme\acme_account+key`: "key", `acme\example.org`: "certificate", `acme\deep\x`: "x"} {
		nodes[name] = f.file(state_join(directory, name), content)
	}
	return nodes
}

// state_snapshot is every node below directory by its path below it.
func state_snapshot(f *state_fake, directory string) map[string]*state_node {
	found := map[string]*state_node{}
	var walk func(node *state_node, prefix string)
	walk = func(node *state_node, prefix string) {
		for _, child := range node.children {
			path := child.name
			if prefix != "" {
				path = prefix + `\` + child.name
			}
			found[path] = child
			walk(child, path)
		}
	}
	walk(f.at(directory), "")
	return found
}

// state_replaced fails t unless directory holds what nodes did, by the same
// paths, each now another object, the old gone, with the marker beside them
// and nothing else, and carries the lock's own list for accounts.
func state_replaced(t *testing.T, f *state_fake, directory string, nodes map[string]*state_node, accounts []string) {
	t.Helper()
	now := state_snapshot(f, directory)
	want := slices.Sorted(maps.Keys(nodes))
	want = append(want, state_marker)
	slices.Sort(want)
	if got := slices.Sorted(maps.Keys(now)); !slices.Equal(got, want) {
		t.Errorf("%s holds %q, want %q", directory, got, want)
	}
	for path, old := range nodes {
		node := now[path]
		switch {
		case node == nil:
		case node == old:
			t.Errorf("%s is the object it was", path)
		case !old.gone:
			t.Errorf("the old %s is still there", path)
		case node.directory != old.directory || node.content != old.content || node.reparse:
			t.Errorf("%s is %v, %q, want %v, %q", path, node.directory, node.content, old.directory, old.content)
		}
	}
	top := f.at(directory).object
	if target := state_parsed(state_descriptor(accounts)); !top.protected || !slices.Equal(top.entries, target.entries) {
		t.Errorf("%s carries %+v, want the lock's %+v", directory, top.entries, target.entries)
	}
}

// TestStateName: a handle-relative open takes one name: not empty, not . or
// .., and holding no separator, no colon, which would name a stream, and no
// NUL.
func TestStateName(t *testing.T) {
	for _, name := range []string{"world.id", "acme", ".keep", "acme~replaced", "Größe ü.txt", "example.org+rsa"} {
		if err := state_name(name); err != nil {
			t.Errorf("%q: refused: %v", name, err)
		}
	}
	for _, name := range []string{"", ".", "..", `a\b`, "a/b", "world.id:stream", "a\x00b"} {
		if err := state_name(name); err == nil {
			t.Errorf("%q: not refused", name)
		}
	}
}

// TestStateRenaming: the rename by handle names its directory's handle and one
// name, laid out as FILE_RENAME_INFO is on amd64: flags at 0, never replacing,
// RootDirectory at 8, FileNameLength in bytes at 16, the name at 20 with a NUL
// after it.
func TestStateRenaming(t *testing.T) {
	if bits.UintSize != 64 {
		t.Skip("the layout pinned is amd64's")
	}
	for _, name := range []string{"acme~replaced", "Größe ü.txt"} {
		data := state_renaming(0x1234, name)
		units := utf16.Encode([]rune(name))
		if len(data) != 20+2*len(units)+2 {
			t.Errorf("%s: %d bytes, want %d", name, len(data), 20+2*len(units)+2)
			continue
		}
		if flags := binary.LittleEndian.Uint32(data[0:]); flags != 0 {
			t.Errorf("%s: flags %#x, want none", name, flags)
		}
		if root := binary.LittleEndian.Uint64(data[8:]); root != 0x1234 {
			t.Errorf("%s: RootDirectory %#x", name, root)
		}
		if length := binary.LittleEndian.Uint32(data[16:]); length != uint32(2*len(units)) {
			t.Errorf("%s: FileNameLength %d, want %d", name, length, 2*len(units))
		}
		read := make([]uint16, len(units))
		for index := range read {
			read[index] = binary.LittleEndian.Uint16(data[20+2*index:])
		}
		if got := string(utf16.Decode(read)); got != name || binary.LittleEndian.Uint16(data[len(data)-2:]) != 0 {
			t.Errorf("FileName reads %q, want %q and a NUL", got, name)
		}
	}
}

// TestStateWalks: the walk opened each directory by its \\?\ name built from
// the root, so a directory renamed away and replaced by a junction between
// one level's check and the next level's open sent the next open elsewhere.
// Only the volume's root is opened by name now; each level is opened relative
// to the handle of the one above, which has passed, and a missing level made
// there, the one above then read through its handle and judged again.
func TestStateWalks(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	mochi := `C:\ProgramData\Mochi`
	access := uint32(state_control | state_reading | state_permissions)
	mallory := `HOST\mallory (` + state_mallory + ")"
	t.Run("each level relative to the one above, a missing one made there", func(t *testing.T) {
		f := state_faked(t)
		handle, object, err := state_walk(f, world+`\deep`, "[world] data", true, access, judge)
		if err != nil {
			t.Fatal(err)
		}
		f.close(handle)
		if object.attributes&ini_directory == 0 || f.at(world+`\deep`) == nil {
			t.Errorf("the walk gave %+v; want the directory it made", object)
		}
		state_called(t, f, `root C:\`, `read C:\`, `open C:\ProgramData`, `read C:\ProgramData`, "open "+mochi, "read "+mochi,
			"open "+world, "make "+world, "read "+mochi, "read "+world,
			"open "+world+`\deep`, "make "+world+`\deep`, "read "+world, "read "+world+`\deep`)
		for _, call := range f.calls {
			if strings.HasPrefix(call, "root ") && call != `root C:\` {
				t.Errorf("opened by name: %s", call)
			}
		}
	})
	for _, c := range []struct {
		name   string
		lay    func(f *state_fake)
		create bool
		want   string
		beyond string // a call the walk must not have made
	}{
		{"a junction on the way", func(f *state_fake) { f.at(mochi).reparse = true }, true,
			"refused: " + mochi + " is a link or a junction; set [world] data in world.conf to the directory it leads to rather than linking to it", "open " + world},
		{"another account's directory on the way", func(f *state_fake) { f.at(mochi).object.owner = state_mallory }, true,
			state_owned(mochi, mallory, state_along), "open " + world},
		{"a file on the way", func(f *state_fake) { f.at(mochi).directory = false }, true,
			"refused: " + mochi + " is not a directory", "open " + world},
		// What made the new directory is judged again once it holds it: an
		// entry of its own, which the new one does not inherit, is seen.
		{"the one above changed once the new one was made", func(f *state_fake) {
			f.hook = func(call string, path string) error {
				if call == "make" && path == world {
					above := f.at(mochi)
					above.object.entries = append(above.object.entries, state_entry{identity: state_mallory, mask: state_delete})
				}
				return nil
			}
		}, true, "refused: " + mochi + " lets " + mallory + " delete it; remove that entry from its permissions, or take that right away", "open " + world + `\deep`},
		// One made between the open and the make is judged as found.
		{"one made meanwhile", func(f *state_fake) {
			f.hook = func(call string, path string) error {
				if call == "make" && path == world {
					f.lay(world, true).object.owner = state_mallory
				}
				return nil
			}
		}, true, state_owned(world, mallory, state_along), "open " + world + `\deep`},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := state_faked(t)
			c.lay(f)
			if _, _, err := state_walk(f, world+`\deep`, "[world] data", c.create, access, judge); err == nil || err.Error() != c.want {
				t.Errorf("%v, want %q", err, c.want)
			}
			if slices.Contains(f.calls, c.beyond) {
				t.Errorf("the walk went on past the refusal: %q", f.calls)
			}
		})
	}
	t.Run("missing, and not to be made", func(t *testing.T) {
		f := state_faked(t)
		if _, _, err := state_walk(f, world, "", false, state_control, judge); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%v, want fs.ErrNotExist", err)
		}
		if f.at(world) != nil || slices.Contains(f.calls, "make "+world) {
			t.Error("a directory was made")
		}
	})
	t.Run("a volume's root", func(t *testing.T) {
		f := state_faked(t)
		want := `refused: C:\ is a volume's root; set [world] data in world.conf to a directory below it`
		if _, _, err := state_walk(f, `C:\`, "[world] data", true, access, judge); err == nil || err.Error() != want {
			t.Errorf("%v, want %q", err, want)
		}
	})
}

// TestStateWalksFromTheRealRoot: a drive SUBST made, or a letter mapped to a
// folder on a share, opens as a root, so the directories above what it leads
// to were passed over as a root's are. The walk starts again from the
// volume's own root, judging each of them, and only a real volume's or
// share's root is passed over.
func TestStateWalksFromTheRealRoot(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	access := uint32(state_control | state_reading | state_permissions)
	t.Run("a drive SUBST made", func(t *testing.T) {
		f := state_faked(t)
		f.letters[`X:\`] = f.at(`C:\ProgramData`)
		f.at(`C:\ProgramData`).object.owner = state_mallory
		want := state_owned(`C:\ProgramData`, `HOST\mallory (`+state_mallory+")", state_along)
		if _, _, err := state_walk(f, `X:\Mochi\world`, "[world] data", true, access, judge); err == nil || err.Error() != want {
			t.Errorf("%v, want %q", err, want)
		}
		state_called(t, f, `root X:\`, `final C:\ProgramData`, `root C:\`, `open C:\ProgramData`)
	})
	// The rules a root's own entries are passed over by apply to what the
	// drive leads to.
	t.Run("a drive SUBST made, leading to a directory another account may delete", func(t *testing.T) {
		f := state_faked(t)
		data := f.at(`C:\ProgramData`)
		f.letters[`X:\`] = data
		data.object.entries = append(data.object.entries, state_entry{identity: state_mallory, mask: state_delete})
		want := `refused: C:\ProgramData lets HOST\mallory (` + state_mallory + `) delete it; remove that entry from its permissions, or take that right away`
		if _, _, err := state_walk(f, `X:\Mochi\world`, "[world] data", true, access, judge); err == nil || err.Error() != want {
			t.Errorf("%v, want %q", err, want)
		}
	})
	t.Run("a drive SUBST made, the way there sound", func(t *testing.T) {
		f := state_faked(t)
		f.letters[`X:\`] = f.at(`C:\ProgramData`)
		handle, _, err := state_walk(f, `X:\Mochi\world`, "[world] data", true, access, judge)
		if err != nil {
			t.Fatal(err)
		}
		f.close(handle)
		if f.at(`C:\ProgramData\Mochi\world`) == nil {
			t.Error("the directory was not made")
		}
	})
	share := func(f *state_fake) *state_node {
		return f.mount(`\\server\share\`, `UNC\server\share`, "S-1-5-32-544", []state_entry{
			{identity: "S-1-5-18", mask: 0x001F01FF, flags: 0x03}, {identity: state_mallory, mask: state_delete},
		})
	}
	// A share's own root is a root, whose own entries are passed over.
	t.Run("a letter mapped to a share", func(t *testing.T) {
		f := state_faked(t)
		f.letters[`Z:\`] = share(f)
		handle, _, err := state_walk(f, `Z:\world`, "[world] data", true, access, judge)
		if err != nil {
			t.Fatal(err)
		}
		f.close(handle)
		if f.at(`\\server\share\world`) == nil || slices.Contains(f.calls, `root \\server\share\`) {
			t.Errorf("the walk did not go on from the share's root: %q", f.calls)
		}
	})
	t.Run("a letter mapped to a folder on a share", func(t *testing.T) {
		f := state_faked(t)
		root := share(f)
		folder := f.attach(root, "folder", true)
		folder.object.owner = state_mallory
		f.letters[`Z:\`] = folder
		want := state_owned(`\\server\share\folder`, `HOST\mallory (`+state_mallory+")", state_along)
		if _, _, err := state_walk(f, `Z:\world`, "[world] data", true, access, judge); err == nil || err.Error() != want {
			t.Errorf("%v, want %q", err, want)
		}
	})
}

// TestStateFirst: a lock is a first lock, after which what the directory
// holds is made new, when the directory's list still inherits from the one
// above, as one never locked does, so any account that one lets in could hold
// a handle below it; when it has no list at all; or when an earlier lock left
// its marker. Any other list, protected from inheriting, was put on by a lock
// or an administrator, which only an administrator or SYSTEM can change, so
// whatever it grants, the lock replacing it is a re-lock, which replaces
// nothing: an entry Explorer added for an administrator's own account is that
// administrator's doing, and the re-lock removes it.
func TestStateFirst(t *testing.T) {
	account := "S-1-5-21-1004336348-1177238915-682003330-1001"
	listed := func(protected bool, entries ...state_entry) state_object {
		return state_object{attributes: ini_directory, persistent: true, owner: "S-1-5-18", protected: protected, entries: entries}
	}
	for _, c := range []struct {
		name   string
		object state_object
		want   bool
	}{
		{"the lock's list", state_parsed(state_descriptor([]string{account})), false},
		{"the lock's list for fewer of the server's accounts", state_parsed(state_descriptor(nil)), false},
		{"an account the server no longer runs as", state_parsed(state_descriptor([]string{"S-1-5-21-1004336348-1177238915-682003330-1003"})), false},
		{"protected, letting another account read", state_parsed(state_descriptor(nil) + "(A;OICI;RC;;;" + state_users + ")"), false},
		{"protected, with Explorer's entry for an administrator", listed(true, state_entry{identity: "S-1-5-18", mask: 0x001F01FF, flags: 0x03}, state_entry{identity: "S-1-5-21-1004336348-1177238915-682003330-500", mask: 0x001F01FF, flags: 0x03}), false},
		{"protected, granting nothing", listed(true), false},
		{"the lock's list, a first lock unfinished", state_parsed(state_unfinished([]string{account}, state_beginning)), true},
		{"the lock's list for other accounts, a first lock unfinished", state_parsed(state_unfinished([]string{"S-1-5-21-1004336348-1177238915-682003330-1003", account}, state_beginning)), true},
		{"the old directory a first lock replaces", state_parsed(state_unfinished([]string{account}, state_discarding)), true},
		{"the lock's list, a re-lock unfinished", state_parsed(state_unfinished([]string{account}, state_redoing)), false},
		{"a mark of no lock's", listed(true, state_entry{identity: state_null, mask: state_reading, kind: 0x01}, state_entry{identity: "S-1-5-18", mask: 0x001F01FF, flags: 0x03}), false},
		{"a mark that grants", listed(true, state_entry{identity: state_null, mask: 0x001F01FF}, state_entry{identity: "S-1-5-18", mask: 0x001F01FF, flags: 0x03}), false},
		{"what ProgramData passes down", listed(false, state_entry{identity: "S-1-5-18", mask: 0x001F01FF, flags: state_inherited | 0x03}, state_entry{identity: state_users, mask: 0x001200A9, flags: state_inherited | 0x03}), true},
		{"inheriting only what the lock grants", listed(false, state_parsed(state_descriptor(nil)).entries...), true},
		{"inheriting nothing", listed(false), true},
		{"no access list", state_object{attributes: ini_directory, persistent: true, null: true}, true},
		{"no access list, protected", state_object{attributes: ini_directory, persistent: true, null: true, protected: true}, true},
	} {
		if got := state_first(c.object); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// TestStateMarked: a lock that changes the directory's list goes on first
// with a marking entry, denying everything to the NULL SID, which no token
// holds, before the lock's own entries, and is found by its presence,
// whichever accounts the rest names. An entry for that SID the directory
// inherited is not the mark.
func TestStateMarked(t *testing.T) {
	account := "S-1-5-21-1004336348-1177238915-682003330-1001"
	for mark, access := range map[string]string{state_beginning: "FA", state_redoing: "SD", state_discarding: "FW"} {
		if got, want := state_unfinished([]string{account}, mark), "D:PAI(D;;"+access+";;;S-1-0-0)(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;RC;;;OW)(A;OICI;FA;;;"+account+")"; got != want {
			t.Errorf("the unfinished list is %q, want %q", got, want)
		}
	}
	for _, accounts := range [][]string{nil, {account}} {
		for mark, mask := range map[string]uint32{state_beginning: state_begun, state_redoing: 0x00010000, state_discarding: state_discarded} {
			if got := state_mark(state_parsed(state_unfinished(accounts, mark))); got != mask {
				t.Errorf("%v: the list marked %s reads as %#x, want %#x", accounts, mark, got, mask)
			}
		}
		if state_marked(state_parsed(state_descriptor(accounts))) {
			t.Errorf("%v: the lock's list is marked", accounts)
		}
	}
	inherited := state_object{entries: []state_entry{{identity: state_null, mask: 0x001F01FF, kind: 0x01, flags: state_inherited}}}
	if state_marked(inherited) {
		t.Error("an inherited entry for the NULL SID is taken for the mark")
	}
	alone := state_object{protected: true, entries: []state_entry{{identity: state_null, kind: 0x01}, {identity: "S-1-5-18", mask: 0x001F01FF, flags: 0x03}}}
	if !state_marked(alone) {
		t.Error("the mark beside an administrator's own list is not found")
	}
}

// The names a first lock gives, in the tests, beside C:\ProgramData\Mochi\world.
const (
	state_new = `C:\ProgramData\Mochi\world~new-` + state_unique_test
	state_old = `C:\ProgramData\Mochi\world~old-` + state_unique_test
)

// state_ours is what the tests take the server to write at a state
// directory's top level: everything, so a first lock judges nothing before
// it starts, as for the server's own directory.
var state_ours = state_bounds{}

// TestStateFirstLockReplaces: a handle another account opened to the state
// directory before the lock, or to anything in it, kept what it was given:
// one to the empty directory could make it a junction once the check after
// the lock had passed, and one to a file in it kept reading what the server
// wrote there. A first lock now makes a new directory beside it, locked as it
// is made, and gives it the marker; the old one is given its own list,
// passing nothing down, closed level by level and judged, and what it holds
// carried into the new one as new objects, files copied and directories made
// again; the old one is renamed aside, the new one put in its place, and the
// old one deleted; the tree is judged, and the mark taken off the new one's
// list alone. Nothing passes the lock down, and what was there is all new,
// the directory itself among it. A start that finds the lock on locks nothing
// and replaces nothing again.
func TestStateFirstLockReplaces(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	f := state_faked(t)
	nodes := state_world(f)
	nodes[`~replaced`] = f.file(state_join(world, `~replaced`), "named as an old suffix")
	old := f.at(world)
	if persistent, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err != nil || !persistent {
		t.Fatalf("%v, %v", persistent, err)
	}
	state_replaced(t, f, world, nodes, nil)
	if f.at(world) == old || !old.gone {
		t.Error("the directory itself is the object it was")
	}
	if len(f.locks) != 0 {
		t.Errorf("passed a list down with %q", f.locks)
	}
	want := []string{
		world + " " + state_unfinished(nil, state_discarding),
		world + `\acme ` + state_descriptor(nil),
		world + `\acme\deep ` + state_descriptor(nil),
		world + " " + state_unfinished(nil, state_draining),
		world + " " + state_descriptor(nil),
	}
	if !slices.Equal(f.seals, want) {
		t.Errorf("sealed %q, want %q", f.seals, want)
	}
	state_called(t, f, "make "+state_new, "create "+state_new+`\`+state_marker, "seal "+world, "read "+world+`\acme\deep\x`,
		"create "+state_new+`\acme\deep\x`, "rename "+world, "rename "+state_new, "remove "+state_old, "seal "+world)
	for _, call := range f.calls[:slices.Index(f.calls, "make "+state_new)] {
		if strings.HasPrefix(call, "list "+world) {
			t.Errorf("%s came before the new directory was made", call)
		}
	}
	before := state_snapshot(f, world)
	f.calls, f.seals = nil, nil
	if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err != nil {
		t.Fatal(err)
	}
	if len(f.locks) != 0 || len(f.seals) != 0 {
		t.Errorf("locked again with %q, %q", f.locks, f.seals)
	}
	if after := state_snapshot(f, world); !maps.Equal(before, after) {
		t.Errorf("a start that found the lock on replaced %v with %v", before, after)
	}
	for index, call := range f.calls {
		// Beside it, only the list an earlier start's moves are looked
		// for in (state_recall), the first it reads.
		if call == `list C:\ProgramData\Mochi` && index != slices.Index(f.calls, call) || state_changing(call) {
			t.Errorf("a start that found the lock on changed something, or looked beside it: %s", call)
		}
	}
	// It judges the whole tree, though: an administrator may have given
	// another account an entry of its own below the top since.
	state_called(t, f, "read "+world+`\acme\deep\x`)
}

// state_changing reports whether call, as state_fake records it, changes the
// tree.
func state_changing(call string) bool {
	for _, name := range []string{"make ", "create ", "copy ", "remove ", "rename ", "seal ", "lock "} {
		if strings.HasPrefix(call, name) {
			return true
		}
	}
	return false
}

// TestStateFirstLockMakesTheDirectoryLocked: a missing state directory was
// made by the walk with what ProgramData passes down, and locked only after
// it, so an account could open the empty directory in between and make it a
// junction later. It is made with the lock's list, marked, as NtCreateFile
// takes it, given the marker straight away, and its mark taken off once it
// is judged; nothing passes a list down.
func TestStateFirstLockMakesTheDirectoryLocked(t *testing.T) {
	world := `C:\ProgramData\Mochi\world`
	f := state_faked(t)
	var made state_object
	f.hook = func(call string, path string) error {
		if call == "create" && path == world+`\`+state_marker {
			made = f.at(world).object
		}
		return nil
	}
	if _, err := state_ready(f, world, "[world] data", nil, state_ours, state_judging(nil, state_names_of)); err != nil {
		t.Fatal(err)
	}
	if want := state_parsed(state_unfinished(nil, state_beginning)); !made.protected || !slices.Equal(made.entries, want.entries) {
		t.Errorf("the directory was made carrying %+v, want the marked lock %+v", made, want)
	}
	state_called(t, f, "make "+world, "create "+world+`\`+state_marker, "seal "+world)
	if len(f.locks) != 0 || !slices.Equal(f.seals, []string{world + " " + state_descriptor(nil)}) {
		t.Errorf("locked with %q and %q, want the mark taken off alone", f.locks, f.seals)
	}
	state_replaced(t, f, world, map[string]*state_node{}, nil)
}

// TestStateReplacementInterrupted: a start interrupted at any point of a first
// lock, before the new directory is made, while what the old one held is
// carried into it, between the two renames or after them, leaves what the
// next start makes whole: every file new and holding what it did, the
// directory new, nothing left beside it, and the lock's list on. The next
// start finds the new directory and the old one by the marks their lists
// carry, and goes on from where the last stopped.
func TestStateReplacementInterrupted(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	f := state_faked(t)
	state_world(f)
	if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err != nil {
		t.Fatal(err)
	}
	// What looks beside it for an earlier start's moves passes over a
	// directory it cannot list (state_recall): the first reopen and list
	// of the directory holding it.
	recall := []int{slices.Index(f.calls, `reopen C:\ProgramData\Mochi`) + 1, slices.Index(f.calls, `list C:\ProgramData\Mochi`) + 1}
	for stop := 1; stop <= len(f.calls); stop++ {
		t.Run(fmt.Sprintf("at %s, call %d", f.calls[stop-1], stop), func(t *testing.T) {
			f := state_faked(t)
			nodes := state_world(f)
			count := 0
			f.hook = func(string, string) error {
				if count++; count == stop {
					return errors.New("interrupted")
				}
				return nil
			}
			if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); slices.Contains(recall, stop) && err != nil {
				t.Fatalf("passing over what it cannot list: %v", err)
			} else if !slices.Contains(recall, stop) && (err == nil || !strings.Contains(err.Error(), "interrupted")) {
				t.Fatalf("%v, want the interruption", err)
			}
			f.hook = nil
			if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err != nil {
				t.Fatalf("the next start: %v", err)
			}
			state_replaced(t, f, world, nodes, nil)
			if beside := f.at(`C:\ProgramData\Mochi`).children; len(beside) != 1 {
				t.Errorf("left beside the directory: %v", slices.Sorted(maps.Keys(beside)))
			}
		})
	}
}

// state_resealed is what f sealed but the places in the holding directory,
// whose state_telling mark the refusal naming them takes off
// (state_proclaimed).
func state_resealed(f *state_fake) []string {
	return slices.DeleteFunc(slices.Clone(f.seals), func(seal string) bool { return strings.HasPrefix(seal, state_shelter_test+`\`) })
}

// state_relocked is a fake holding state_world's tree under a list the lock,
// an earlier one or an administrator's, put on with descriptor, its nodes,
// and nothing recorded yet.
func state_relocked(t *testing.T, descriptor string) (*state_fake, map[string]*state_node) {
	f := state_faked(t)
	nodes := state_world(f)
	handle := f.handle(f.at(`C:\ProgramData\Mochi\world`))
	if err := f.lock(handle, descriptor); err != nil {
		t.Fatal(err)
	}
	f.close(handle)
	f.calls, f.locks = nil, nil
	return f, nodes
}

// TestStateRelockRestarted: a lock put on in place over another protected
// list, one that may have let another account add to the directory, does not
// close a handle such an account opened before it, through which a link could
// still take the place of what is refused, for the remedy to act through. The
// refusal, whatever finds it, says to restart the computer first; a directory
// that carries the lock already does not.
func TestStateRelockRestarted(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	for _, c := range []struct {
		name string
		lay  func(f *state_fake)
		want string
	}{
		{"an entry at the top with other names", func(f *state_fake) { f.at(world + `\world.id`).links = 2 }, state_linked_test(world + `\world.id`)},
	} {
		for _, locked := range []bool{false, true} {
			descriptor := state_descriptor(nil) + "(A;OICI;RC;;;" + state_users + ")"
			want := "cannot secure " + world + ": " + state_restarted(c.want)
			if locked {
				descriptor, want = state_descriptor(nil), "cannot secure "+world+": "+c.want
			}
			f, _ := state_relocked(t, descriptor)
			c.lay(f)
			if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err == nil || err.Error() != want {
				t.Errorf("%s, locked %v: %v, want %q", c.name, locked, err, want)
			}
		}
	}
	// What is not the server's is moved out beside the state directory, a
	// rename that takes whatever is at its name as itself, so it never waits
	// for a restart.
	owned := `it is owned by HOST\mallory (` + state_mallory + ")"
	keep := state_housed("refused: "+world+`\.keep is a directory, where the server keeps an empty file of that name`, state_shelter_test+`\0`)
	for _, c := range []struct {
		name string
		lay  func(f *state_fake)
		want string
	}{
		{"the marker a directory", func(f *state_fake) { f.lay(world+`\.keep`, true) }, keep},
		{"a marker directory another account owns", func(f *state_fake) { f.lay(world+`\.keep`, true).object.owner = state_mallory }, keep},
		{"an entry at the top another account owns", func(f *state_fake) { f.at(world + `\world.id`).object.owner = state_mallory }, state_outside(world+`\world.id`, owned)},
	} {
		moved := "cannot secure " + world + ": " + c.want
		for _, locked := range []bool{false, true} {
			descriptor := state_descriptor(nil) + "(A;OICI;RC;;;" + state_users + ")"
			if locked {
				descriptor = state_descriptor(nil)
			}
			f, _ := state_relocked(t, descriptor)
			c.lay(f)
			if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err == nil || err.Error() != moved {
				t.Errorf("%s, locked %v: %v, want %q", c.name, locked, err, moved)
			}
		}
	}
}

// TestStateLateNameMovedIntoShelter: what a refusal moved out of a state
// directory went to <directory>-removed-<name>, beside it in
// ProgramData\Mochi, where any account may make a directory: one made there
// first as a junction to System32 turned the operator's elevated move into a
// write there, the planted file kept as its maker's. A name another account
// adds once the new directory of a first lock appears, before the old one is
// closed, is now moved into a directory the server makes beside the state
// directory for it, with a random name and the lock's list, which no other
// account can add anything to.
func TestStateLateNameMovedIntoShelter(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	bounds := state_bounds{ours: func(name string) bool { return state_written(name, nil) }}
	f := state_faked(t)
	f.lay(world, true)
	f.file(world+`\world.id`, "id")
	planted := false
	f.hook = func(call string, path string) error {
		if call == "make" && path == state_new && !planted {
			planted = true
			f.file(world+`\WptsExtensions.dll`, "MZ").object.owner = state_mallory
			f.lay(world+`-removed-WptsExtensions.dll`, true).reparse = true
		}
		return nil
	}
	want := "cannot secure " + world + ": " + state_outside(world+`\WptsExtensions.dll`, `it is owned by HOST\mallory (`+state_mallory+")")
	if _, err := state_ready(f, world, "[world] data", nil, bounds, judge); err == nil || err.Error() != want {
		t.Errorf("%v, want %q", err, want)
	}
	shelter := f.at(state_shelter_test)
	if shelter == nil || shelter.reparse || !shelter.directory || !shelter.object.protected || !judge.trusted(shelter.object.owner) ||
		!slices.Equal(shelter.object.entries, state_parsed(state_unfinished(nil, state_removing)).entries) {
		t.Errorf("the directory to move it into is %+v, want one made with the lock's list and its mark", shelter)
	}
}

// TestStateShelterFoundByItsList: a refusal at every start made a directory
// to move into, so they piled up. One made before is found by its own list
// and its name, as a first lock's directories are: one another account owns,
// called as the server names them and with the same list, is not taken. Nor
// is one of another name with the list (#545), nor mochi-server's emptied
// data directory beside it, which it marks FR and purges at its next start
// with whatever was moved into it, nor one so marked with the server's name.
func TestStateShelterFoundByItsList(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	mochi := `C:\ProgramData\Mochi`
	owned := `it is owned by HOST\mallory (` + state_mallory + ")"
	parsed := state_parsed(state_unfinished(nil, state_removing))
	f, _ := state_relocked(t, state_descriptor(nil))
	f.at(world + `\world.id`).object.owner = state_mallory
	want := "cannot secure " + world + ": " + state_outside(world+`\world.id`, owned)
	if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err == nil || err.Error() != want {
		t.Errorf("%v, want %q", err, want)
	}
	// A directory made in it for a move that did not happen is never used
	// again (TestStateShelterNeverReused): the next is made beside it.
	f.lay(state_shelter_test+`\0-1`, true)
	f.file(world+`\world.id`, "id").object.owner = state_mallory
	want = "cannot secure " + world + ": " + state_into("refused: "+world+`\world.id is not the server's: `+owned, state_shelter_test+`\0-2`)
	if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err == nil || err.Error() != want {
		t.Errorf("the next: %v, want %q", err, want)
	}
	if shelter := f.at(state_shelter_test); shelter == nil || len(shelter.children) != 3 {
		t.Errorf("the holding directory holds %+v, want the three made", shelter)
	}
	f, _ = state_relocked(t, state_descriptor(nil))
	f.at(world + `\world.id`).object.owner = state_mallory
	planted := f.lay(mochi+`\mochi-world-removed-1`, true)
	planted.object.entries, planted.object.protected, planted.object.owner = parsed.entries, true, state_mallory
	for _, name := range []string{"aa", "data", "mochi-world-removed-fr"} {
		other := f.lay(mochi+`\`+name, true)
		other.object.entries, other.object.protected = parsed.entries, true
		if name != "aa" {
			other.object.entries = state_parsed("D:PAI(D;;FR;;;" + state_null + ")" + strings.TrimPrefix(state_descriptor(nil), "D:PAI")).entries // mochi-server's emptied data directory's
		}
	}
	kept := f.lay(mochi+`\mochi-world-removed-zz`, true)
	kept.object.entries, kept.object.protected = parsed.entries, true
	want = "cannot secure " + world + ": " + strings.ReplaceAll(state_outside(world+`\world.id`, owned), state_shelter_test, mochi+`\mochi-world-removed-zz`)
	if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err == nil || err.Error() != want {
		t.Errorf("one made before: %v, want %q", err, want)
	}
	if f.at(state_shelter_test) != nil {
		t.Error("made another beside the one made before")
	}
}

// TestStateShelterUnmade: a refusal whose directory to move into could not
// be made, here because another process holds the directory beside the
// state directory open, fell back to "move it out" in words, leaving the
// operator to choose where, the exposure a directory the server makes for it
// closed. It says why, and to restart the computer, naming no move.
func TestStateShelterUnmade(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	f, _ := state_relocked(t, state_descriptor(nil))
	f.at(world + `\world.id`).object.owner = state_mallory
	f.hook = func(call string, path string) error {
		if call == "reopen" && path == `C:\ProgramData\Mochi` {
			return state_violation
		}
		return nil
	}
	want := "cannot secure " + world + ": refused: " + world + `\world.id is not the server's: it is owned by HOST\mallory (` + state_mallory + `); Mochi World could not make a directory in C:\ProgramData\Mochi to move it into, which another process holds open; restart the computer, then start Mochi World`
	_, err := state_ready(f, world, "[world] data", nil, state_ours, judge)
	if err == nil || err.Error() != want {
		t.Errorf("%v, want %q", err, want)
	}
	if err != nil && (strings.Contains(err.Error(), "move it out") || strings.Contains(err.Error(), "move \"")) {
		t.Errorf("a move named with nowhere made for it: %v", err)
	}
	// What it moves held open by another process, or anything in a
	// directory it moves, keeps the move from happening: restart, and no
	// command named.
	f, _ = state_relocked(t, state_descriptor(nil))
	f.at(world + `\world.id`).object.owner = state_mallory
	planted := f.handle(f.at(world + `\world.id`))
	f.modes[planted] = state_fake_holding
	want = "cannot secure " + world + ": refused: " + world + `\world.id is not the server's: it is owned by HOST\mallory (` + state_mallory + "); Mochi World could not move it into " + state_shelter_test + `\0, as another process has it, or something in it, open; restart the computer, then start Mochi World`
	if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err == nil || err.Error() != want {
		t.Errorf("held open: %v, want %q", err, want)
	}
	f.close(planted)
}

// TestStateShelterOneEach: the directory a refusal moves into was reused
// whole, so a second refusal of a name already moved into it named a
// destination taken: cmd's move would overwrite the file moved before, or
// fail for a directory. The server moves each into a directory of its own,
// and the next start goes on without it.
func TestStateShelterOneEach(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	owned := `it is owned by HOST\mallory (` + state_mallory + ")"
	f, _ := state_relocked(t, state_descriptor(nil))
	planted := f.at(world + `\world.id`)
	planted.object.owner = state_mallory
	if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err == nil || err.Error() != "cannot secure "+world+": "+state_outside(world+`\world.id`, owned) {
		t.Fatalf("the first start: %v", err)
	}
	if f.at(state_shelter_test+`\0\world.id`) != planted || f.at(world+`\world.id`) != nil {
		t.Error("the server did not move what was not its own")
	}
	if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err != nil {
		t.Errorf("the next start: %v", err)
	}
	// Another made again is moved into a directory of its own.
	again := f.file(world+`\world.id`, "id")
	again.object.owner = state_mallory
	want := "cannot secure " + world + ": " + state_into("refused: "+world+`\world.id is not the server's: `+owned, state_shelter_test+`\0-1`)
	if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err == nil || err.Error() != want {
		t.Errorf("a third start: %v, want %q", err, want)
	}
	if f.at(state_shelter_test+`\0-1\world.id`) != again || f.at(state_shelter_test+`\0\world.id`) != planted {
		t.Error("the second move met the first")
	}
}

// state_moved_test is the line a refusal of more than one move gives a move
// with reason, into the directory made in state_shelter_test named place.
func state_moved_test(reason string, place string) string {
	return "\n" + reason + "; moved into " + state_shelter_test + `\` + place + `; delete it with: cmd /c rmdir /s /q "` + state_shelter_test + `\` + place + `"`
}

// state_moves_test is how a refusal of more than one move begins: what to do
// with each, extra (for a directory among them), and then a line for each.
func state_moves_test(extra string) string {
	return "refused: Mochi World moved out what is not the server's, in this order, each into a directory of its own, which only SYSTEM, Administrators and the server's accounts can change" +
		"; delete each with the command on its line below, or if you put one there yourself, write it anew from an elevated command prompt, which makes Administrators its owner, with what it should hold, " + state_unchanged + extra + "; then start Mochi World:"
}

// TestStateMovesNamedTogether: one refusal named one entry to move out, so
// a directory open to every account before its first lock could be given any
// number of them, each found at a start of its own. The server moves every
// one out, each into a directory of its own, and one refusal names them all,
// each on a line of its own with where it went and the command that deletes
// it, so the event log's parts (log_parts) end between moves.
func TestStateMovesNamedTogether(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	deep := world + `\acme\deep`
	owned := `it is owned by HOST\mallory (` + state_mallory + ")"
	for _, relock := range []bool{false, true} {
		var f *state_fake
		if relock {
			f, _ = state_relocked(t, state_descriptor(nil))
		} else {
			f = state_faked(t)
			state_world(f)
		}
		f.at(world + `\world.id`).object.owner = state_mallory
		f.at(deep + `\x`).object.owner = state_mallory
		// A first lock judges the tree in the order it is listed; a re-lock,
		// its top level first.
		first, second := deep+`\x`, world+`\world.id`
		if relock {
			first, second = second, first
		}
		want := "cannot secure " + world + ": " + state_moves_test("") +
			state_moved_test(first+` is not the server's: `+owned, "0") +
			state_moved_test(second+` is not the server's: `+owned, "0-1")
		if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err == nil || err.Error() != want {
			t.Errorf("re-lock %v: %v, want %q", relock, err, want)
		}
		if f.at(state_shelter_test+`\0\`+first[strings.LastIndex(first, `\`)+1:]) == nil || f.at(first) != nil {
			t.Errorf("re-lock %v: %s not moved", relock, first)
		}
		// The next start goes on without them.
		if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err != nil {
			t.Errorf("re-lock %v: the next start: %v", relock, err)
		}
	}
	// A directory among them is never copied back itself.
	f, _ := state_relocked(t, state_descriptor(nil))
	f.at(world + `\world.id`).object.owner = state_mallory
	f.lay(deep+`\d`, true).object.owner = state_mallory
	want := "cannot secure " + world + ": " + state_moves_test(", or for a directory that is yours, make it again from an elevated command prompt and write into it anew only the files you recognise") +
		state_moved_test(world+`\world.id is not the server's: `+owned, "0") +
		state_moved_test(deep+`\d is not the server's: `+owned, "0-1")
	if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err == nil || err.Error() != want {
		t.Errorf("with a directory: %v, want %q", err, want)
	}
}

// TestStateMovesNamedWhateverEnds (#543): what a start moved out was named
// only when the start ended with its moves alone. A later refusal of what it
// leaves where it is, or a stop the service was asked for, ended it naming
// that alone, and the next start, finding nothing there, went on, so a file
// of the operator's own, moved, was never named. Both are named, and a stop
// is still one.
func TestStateMovesNamedWhateverEnds(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	deep := world + `\acme\deep`
	moved := "; and before that, refused: " + deep + `\x is not the server's: it is owned by HOST\mallory (` + state_mallory + "); Mochi World moved it into " + state_shelter_test + `\0, `
	// A first lock judges deep\x before world.id, which has other names
	// and is refused where it is.
	f := state_faked(t)
	state_world(f)
	f.at(deep + `\x`).object.owner = state_mallory
	f.at(world + `\world.id`).links = 2
	_, err := state_ready(f, world, "[world] data", nil, state_ours, judge)
	if err == nil || !strings.Contains(err.Error(), "refused: "+world+`\world.id has other names (hard links)`) || !strings.Contains(err.Error(), moved) {
		t.Errorf("a refusal after a move: %v, want both named", err)
	}
	if f.at(state_shelter_test+`\0\x`) == nil || f.at(deep+`\x`) != nil {
		t.Error("a refusal after a move: not moved")
	}
	// A stop asked for once it is moved.
	halted := state_halted
	t.Cleanup(func() { state_halted = halted })
	stopping := false
	state_halted = func() bool { return stopping }
	f = state_faked(t)
	state_world(f)
	f.at(deep + `\x`).object.owner = state_mallory
	f.hook = func(call string, _ string) error {
		stopping = stopping || call == "relocate"
		return nil
	}
	_, err = state_ready(f, world, "[world] data", nil, state_ours, judge)
	var report *state_report
	if !errors.Is(err, state_stopped) || !strings.Contains(err.Error(), moved) || !errors.As(err, &report) || !strings.Contains(report.moves.Error(), deep+`\x`) {
		t.Errorf("a stop after a move: %v, want the stop and the move", err)
	}
	// Nothing moved: the refusal alone.
	f = state_faked(t)
	state_world(f)
	f.at(world + `\world.id`).links = 2
	if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err == nil || errors.As(err, &report) || strings.Contains(err.Error(), "before that") {
		t.Errorf("a refusal with nothing moved: %v, want it alone", err)
	}
}

// TestStateMovesRecalled: a start that ended between moving what was not the
// server's out and the refusal naming it, killed or its machine stopped, left
// it moved with no line saying so, and the next start, finding nothing there,
// went on. Each place a move goes into carries a mark until the refusal
// naming it is made, and the next start names a place still marked, which
// the one after does not. An empty one is deleted; one another start holds,
// unmarked, or not the server's, is passed over.
func TestStateMovesRecalled(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	conf := `C:\ProgramData\Mochi\world.conf`
	place := state_shelter_test + `\0`
	// killed runs start, which ends at the first call after the move, as a
	// killed process does: every handle closed, nothing named.
	killed := func(f *state_fake, start func()) {
		moved, ended := false, false
		f.hook = func(call string, _ string) error {
			if moved && !ended {
				ended = true
				panic("killed")
			}
			moved = moved || call == "relocate"
			return nil
		}
		func() {
			defer func() {
				if recover() == nil {
					t.Error("not killed after the move")
				}
			}()
			start()
		}()
		f.hook = nil
		for handle := range f.handles {
			delete(f.handles, handle)
			delete(f.modes, handle)
		}
		clear(f.claims)
	}
	recalled := func(name string) string {
		return "refused: an earlier start of Mochi World moved out " + name + `, made by HOST\mallory (` + state_mallory + "), and ended before it said so; Mochi World moved it into " + place +
			", which only SYSTEM, Administrators and the server's accounts can change: " + state_delete_test(place) +
			"; or if you put it there yourself, write it anew where it was from an elevated command prompt, which makes Administrators its owner, with what it should hold, " + state_unchanged + "; then start Mochi World"
	}
	unmarked := state_parsed(state_descriptor(nil)).entries
	f, _ := state_relocked(t, state_descriptor(nil))
	f.at(world + `\world.id`).object.owner = state_mallory
	killed(f, func() { _, _ = state_ready(f, world, "[world] data", nil, state_ours, judge) })
	if f.at(place+`\world.id`) == nil || f.at(world+`\world.id`) != nil {
		t.Fatal("not moved")
	}
	if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err == nil || err.Error() != recalled("world.id") {
		t.Errorf("the next start: %v, want %q", err, recalled("world.id"))
	}
	if named := f.at(place); named == nil || !slices.Equal(named.object.entries, unmarked) || named.children["world.id"] == nil {
		t.Errorf("the place named is %+v, want it holding what was moved, its mark taken off", named)
	}
	if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err != nil {
		t.Errorf("the start after: %v", err)
	}
	// One the refusal named in time is not named again.
	f, _ = state_relocked(t, state_descriptor(nil))
	f.at(world + `\world.id`).object.owner = state_mallory
	if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err == nil {
		t.Error("nothing named")
	}
	if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err != nil {
		t.Errorf("the start after one named: %v", err)
	}
	// world.conf, moved out beside it.
	f = state_faked(t)
	f.file(conf, "planted").object.owner = state_mallory
	killed(f, func() { _ = ini_examine(f, conf, ini_examination{}, judge) })
	if err := ini_examine(f, conf, ini_examination{}, judge); err == nil || err.Error() != recalled("world.conf") {
		t.Errorf("world.conf, the next start: %v, want %q", err, recalled("world.conf"))
	}
	// A reload names nothing.
	f = state_faked(t)
	f.file(conf, "planted").object.owner = state_mallory
	killed(f, func() { _ = ini_examine(f, conf, ini_examination{}, judge) })
	if err := ini_examine(f, conf, ini_examination{running: true}, judge); err == nil || strings.Contains(err.Error(), "earlier start") {
		t.Errorf("a reload: %v, want world.conf missing alone", err)
	}
	// Places laid as an earlier start may leave them.
	shelter := state_parsed(state_unfinished(nil, state_removing))
	marked := state_parsed(state_unfinished(nil, state_telling))
	var holder uintptr
	for _, c := range []struct {
		name  string
		lay   func(f *state_fake, laid *state_node)
		named bool
		kept  bool
	}{
		{"marked, holding what was moved", func(*state_fake, *state_node) {}, true, true},
		{"marked and empty", func(f *state_fake, laid *state_node) { delete(laid.children, "x") }, false, false},
		{"held by the start that made it", func(f *state_fake, laid *state_node) {
			parent := f.handle(f.at(state_shelter_test))
			held, err := f.hold(parent, "0", state_control)
			if err != nil {
				t.Fatal(err)
			}
			f.close(parent)
			holder = held
		}, false, true},
		{"named before", func(f *state_fake, laid *state_node) { laid.object.entries = unmarked }, false, true},
		{"another account's", func(f *state_fake, laid *state_node) { laid.object.owner = state_mallory }, false, true},
	} {
		f, _ := state_relocked(t, state_descriptor(nil))
		holding := f.lay(state_shelter_test, true)
		holding.object.entries, holding.object.protected = shelter.entries, true
		laid := f.lay(place, true)
		laid.object.entries, laid.object.protected = marked.entries, true
		f.file(place+`\x`, "moved").object.owner = state_mallory
		c.lay(f, laid)
		_, err := state_ready(f, world, "[world] data", nil, state_ours, judge)
		if named := err != nil && err.Error() == recalled("x"); named != c.named || !c.named && err != nil {
			t.Errorf("%s: %v, named %v", c.name, err, c.named)
		}
		if kept := f.at(place) != nil; kept != c.kept {
			t.Errorf("%s: kept %v, want %v", c.name, kept, c.kept)
		}
		if holder != 0 {
			f.close(holder)
			holder = 0
		}
	}
}

// TestStateMoveRefused: a move the server cannot make, for an account that
// may not delete there, or what it moves held open, names no command on what
// it would have moved: the start is refused, saying to start as one that
// may, or to restart the computer. A start that is SYSTEM or an elevated
// administrator already was told to start as one.
func TestStateMoveRefused(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	reason := "cannot secure " + world + ": refused: " + world + `\world.id is not the server's: it is owned by HOST\mallory (` + state_mallory + "); Mochi World could not move it into " + state_shelter_test + `\0 (`
	privileged := state_ours
	privileged.privileged = true
	for _, c := range []struct {
		fail   error
		bounds state_bounds
		remedy string
	}{
		{state_denial, state_ours, "start Mochi World as its service, or elevated, which can move it out"},
		{state_denial, privileged, "restart the computer, then start Mochi World"},
		{errors.New("the disk is full"), state_ours, "restart the computer, then start Mochi World"},
	} {
		f, _ := state_relocked(t, state_descriptor(nil))
		f.at(world + `\world.id`).object.owner = state_mallory
		f.hook = func(call string, path string) error {
			if call == "relocate" {
				return c.fail
			}
			return nil
		}
		want := reason + c.fail.Error() + "); " + c.remedy
		if _, err := state_ready(f, world, "[world] data", nil, c.bounds, judge); err == nil || err.Error() != want {
			t.Errorf("privileged %v: %v, want %q", c.bounds.privileged, err, want)
		}
	}
	// The same for world.conf or a [tls] file.
	path := `C:\ProgramData\Mochi\world.conf`
	for _, use := range []ini_examination{{}, {privileged: true}} {
		f := state_faked(t)
		f.file(path, "").object.owner = state_mallory
		f.hook = func(call string, _ string) error {
			if call == "relocate" {
				return state_denial
			}
			return nil
		}
		err := ini_examine(f, path, use, judge)
		if told := err != nil && strings.Contains(err.Error(), "as its service, or elevated"); err == nil || told == use.privileged {
			t.Errorf("privileged %v: %v", use.privileged, err)
		}
	}
}

// TestStateNamesNoCommand: a remedy quoted, in double quotes, a name
// another account gave what it planted, which PowerShell, Windows Terminal's
// shell as administrator, runs as code for $( ), and matches as a wildcard
// for [ ]: pasting the remedy ran the planter's code as administrator. The
// server moves what it planted out itself, and no remedy names it, a link's
// either; the name is said in the reason alone.
func TestStateNamesNoCommand(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	names := []string{`$(iex(gc -raw ('C'+[char]58+'x')))`, `[d]b`, `it's`, `a+b`}
	lay := map[string]func(f *state_fake, name string){
		"another account's file": func(f *state_fake, name string) {
			f.file(world+`\acme\`+name, "planted").object.owner = state_mallory
		},
		"another account's directory below": func(f *state_fake, name string) {
			f.lay(world+`\acme\deep\`+name, true).object.owner = state_mallory
		},
		"a junction the server cannot read": func(f *state_fake, name string) {
			junction := f.lay(world+`\acme\`+name, true)
			junction.reparse = true
			f.hook = func(call string, path string) error {
				if path == world+`\acme\`+name && (call == "open" || call == "read") {
					return state_denial
				}
				return nil
			}
		},
		"a link to a file": func(f *state_fake, name string) {
			link := f.file(world+`\acme\`+name, "")
			link.reparse, link.tag = true, 0xA000000C
		},
	}
	for kind, put := range lay {
		for _, name := range names {
			for _, relock := range []bool{false, true} {
				var f *state_fake
				if relock {
					f, _ = state_relocked(t, state_descriptor(nil))
				} else {
					f = state_faked(t)
					state_world(f)
				}
				put(f, name)
				_, err := state_ready(f, world, "[world] data", nil, state_ours, judge)
				var refused *state_refused
				if !errors.As(err, &refused) || !strings.HasPrefix(refused.remedy, "Mochi World moved it into "+state_shelter_test) {
					t.Errorf("%s %q, re-lock %v: %v, want it moved by the server", kind, name, relock, err)
					continue
				}
				// The only path quoted is the place the server made.
				if strings.Contains(refused.remedy, name) || strings.Contains(strings.ReplaceAll(refused.remedy, `"`+state_shelter_test+`\0"`, ""), `"`) {
					t.Errorf("%s %q, re-lock %v: the remedy names it: %s", kind, name, relock, refused.remedy)
				}
				// A directory, a junction among them, is made again, with
				// what it held written anew; a file is written anew. Nothing
				// moved is copied back (#544).
				if directory := kind != "another account's file" && kind != "a link to a file"; directory != strings.Contains(refused.remedy, "make it again") || !strings.Contains(refused.remedy, state_unchanged) {
					t.Errorf("%s %q, re-lock %v: the remedy for a directory %v is %s", kind, name, relock, directory, refused.remedy)
				}
			}
		}
	}
}

// TestStateAdoptedTopReplaced: a state directory another account made first,
// with the lock's own list, was refused with "make Administrators its
// owner"; once the operator did, the next start took the same object as
// locked already and kept it, so any handle its maker opened while it owned
// it reached what the server then wrote there. It is moved out, and the
// next start makes a new one, locked.
func TestStateAdoptedTopReplaced(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	cache := `C:\ProgramData\Mochi\acme`
	f := state_faked(t)
	top := f.lay(cache, true)
	parsed := state_parsed(state_descriptor(nil))
	top.object.owner, top.object.entries, top.object.protected = state_mallory, parsed.entries, true
	want := state_uprooted("refused: "+cache+` is owned by HOST\mallory (`+state_mallory+"), not "+state_trustees, state_shelter_test+`\0`)
	if _, err := state_ready(f, cache, "[acme] cache", nil, state_ours, judge); err == nil || err.Error() != want {
		t.Errorf("%v, want %q", err, want)
	}
	if f.at(state_shelter_test+`\0\acme`) != top || f.at(cache) != nil {
		t.Error("the server did not move it out")
	}
	f.calls = nil
	if _, err := state_ready(f, cache, "[acme] cache", nil, state_ours, judge); err != nil {
		t.Errorf("the next start: %v", err)
	}
	if made := f.at(cache); made == nil || made == top || !made.object.protected {
		t.Errorf("the next start kept %+v, want a new directory, locked", made)
	}
	state_called(t, f, "make "+cache)
}

// TestStateRelockForeignNamesNoCommand: a re-lock in place of a list letting
// Users add to the directory was judged before the lock, which changed
// nothing, and a link another account made there was given del, which it
// could turn, by making a junction at the name before the operator ran it,
// into a delete of what the junction leads to. Every refusal judged before
// the lock names no command.
func TestStateRelockForeignNamesNoCommand(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	bounds := state_bounds{ours: func(name string) bool { return state_written(name, nil) }}
	f, _ := state_relocked(t, state_descriptor(nil)+"(A;OICI;FW;;;"+state_users+")")
	link := f.file(world+`\notes`, "")
	link.reparse = true
	link.object.owner = state_mallory
	link.object.protected = true
	link.object.entries = []state_entry{{identity: state_mallory, mask: 0x001F01FF}}
	unnamed := "; " + world + " holds what the server does not write, so no command is named for what it holds: set [world] data in world.conf to a directory of its own, then start Mochi World"
	_, err := state_ready(f, world, "[world] data", nil, bounds, judge)
	if err == nil || !strings.HasSuffix(err.Error(), unnamed) || strings.Contains(err.Error(), `del "`) || strings.Contains(err.Error(), `rmdir "`) {
		t.Errorf("%v, want a refusal ending %q", err, unnamed)
	}
	if len(f.locks) != 0 || len(f.seals) != 0 {
		t.Errorf("changed %q, %q before the refusal", f.locks, f.seals)
	}
}

// TestStateRelockKeepMoved: a re-lock in place found .keep a directory
// before the tree was judged, and named icacls /setowner and /reset with /t
// over everything in it, never read, which a subdirectory another account
// owns, its list kept through the lock, could turn by a junction made at any
// time. The server keeps no directory there: it is moved out whole, and no
// command acts on what it holds.
func TestStateRelockKeepMoved(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	bounds := state_bounds{ours: func(name string) bool { return state_written(name, nil) }}
	f := state_faked(t)
	f.lay(world, true)
	f.file(world+`\world.id`, "id")
	f.lay(world+`\.keep`, true)
	sub := f.lay(world+`\.keep\sub`, true)
	sub.object.owner = state_mallory
	sub.object.protected = true
	sub.object.entries = []state_entry{{identity: state_mallory, mask: 0x001F01FF, flags: 0x03}}
	f.lay(world+`\.keep\sub\junction`, true).reparse = true
	handle := f.handle(f.at(world))
	if err := f.lock(handle, state_descriptor(nil)+"(A;OICI;FW;;;"+state_users+")"); err != nil {
		t.Fatal(err)
	}
	f.close(handle)
	f.calls, f.locks = nil, nil
	want := "cannot secure " + world + ": " + state_housed("refused: "+world+`\.keep is a directory, where the server keeps an empty file of that name`, state_shelter_test+`\0`)
	_, err := state_ready(f, world, "[world] data", nil, bounds, judge)
	if err == nil || err.Error() != want {
		t.Errorf("%v, want %q", err, want)
	}
	if err != nil && (strings.Contains(err.Error(), "/t") || strings.Contains(err.Error(), "icacls")) {
		t.Errorf("the remedy acts on what it holds: %v", err)
	}
}

// TestStateSecondStartInTheGap: a start opening a directory again without the
// right to delete it left a gap between its two holds, in which a second
// start's first hold could open and close, after which both held it at once,
// and locked and judged it together. Each start claims the directory holding
// it first, apart from any handle to the state directory: a second start
// meanwhile is refused.
func TestStateSecondStartInTheGap(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	f, _ := state_relocked(t, state_descriptor(nil)+"(A;OICI;RC;;;"+state_users+")")
	holds, inside, ran := 0, false, false
	var second error
	f.hook = func(call string, path string) error {
		if inside || call != "hold" || path != world {
			return nil
		}
		holds++
		if holds == 2 {
			inside, ran = true, true
			_, second = state_ready(f, world, "[world] data", nil, state_ours, judge)
			inside = false
		}
		return nil
	}
	if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err != nil {
		t.Errorf("the first start: %v", err)
	}
	if !ran {
		t.Fatal("no second start in the gap")
	}
	if want := state_contended(world).Error(); second == nil || second.Error() != want {
		t.Errorf("the second start: %v, want %q", second, want)
	}
	// One no longer protected once held again, changed in the gap, needs a
	// first lock it is no longer held for: refused, not re-locked.
	f, _ = state_relocked(t, state_descriptor(nil)+"(A;OICI;RC;;;"+state_users+")")
	holds = 0
	f.hook = func(call string, path string) error {
		if call == "hold" && path == world {
			if holds++; holds == 2 {
				f.at(world).object.protected = false
			}
		}
		return nil
	}
	want := "refused: " + world + " changed while it was examined; start Mochi World again"
	if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err == nil || err.Error() != want {
		t.Errorf("made unprotected in the gap: %v, want %q", err, want)
	}
	if len(f.locks) != 0 || len(f.seals) != 0 {
		t.Errorf("made unprotected in the gap: changed %q, %q", f.locks, f.seals)
	}
}

// TestStateInstalledJudgedOnceClosed: the installer's own directory, holding
// a name another account put there before an upgrade from a release that did
// not lock, was refused before the lock with no command named and the
// operator told to use another directory, though it is the server's: any
// local user could keep it from ever being locked. It is judged once closed
// to every other account, as one holding only what the server writes is:
// what is not the server's is moved out, and what is, carried.
func TestStateInstalledJudgedOnceClosed(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	bounds := state_bounds{ours: func(name string) bool { return state_written(name, nil) }, installed: world}
	f := state_faked(t)
	f.lay(world, true)
	f.file(world+`\world.id`, "id")
	f.file(world+`\stray.txt`, "").object.owner = state_mallory
	want := "cannot secure " + world + ": " + state_outside(world+`\stray.txt`, `it is owned by HOST\mallory (`+state_mallory+")")
	if _, err := state_ready(f, world, "[world] data", nil, bounds, judge); err == nil || err.Error() != want {
		t.Errorf("%v, want %q", err, want)
	}
	if top := f.at(world).object; !top.protected || state_mark(top) != state_discarded {
		t.Errorf("refused before it was closed to every other account: %+v", top)
	}
	f = state_faked(t)
	f.lay(world, true)
	f.file(world+`\world.id`, "id")
	f.file(world+`\notes.txt`, "kept")
	if _, err := state_ready(f, world, "[world] data", nil, bounds, judge); err != nil {
		t.Errorf("a name the server's accounts own: %v", err)
	}
	if notes := f.at(world + `\notes.txt`); notes == nil || notes.content != "kept" {
		t.Errorf("a name the server's accounts own was not carried: %+v", notes)
	}
}

// TestStateDestination: a reparse point on the way to a reserved directory
// was followed by an open that followed every other one on the way it leads,
// none judged. What it leads to is read from its own data, and the walk
// starts over from there: a junction's and a symbolic link's absolute
// names, a drive's or a volume's by its GUID, a mounted volume's among them,
// and a link's relative to where it is, resolved against the directories
// walked to it (state_resolved); round 6 compared the last two as spelled,
// though trusted, so a reserve reached through one never matched. A share's
// is not walked to: a start would go over the network as the computer.
func TestStateDestination(t *testing.T) {
	buffer := func(tag uint32, flags uint32, name string) []byte {
		units := utf16.Encode([]rune(name))
		start := 16
		if tag == 0xA000000C {
			start = 20
		}
		data := make([]byte, start+2*len(units))
		binary.LittleEndian.PutUint32(data[0:4], tag)
		binary.LittleEndian.PutUint16(data[4:6], uint16(len(data)-8))
		binary.LittleEndian.PutUint16(data[8:10], 0)
		binary.LittleEndian.PutUint16(data[10:12], uint16(2*len(units)))
		if tag == 0xA000000C {
			binary.LittleEndian.PutUint32(data[16:20], flags)
		}
		for index, unit := range units {
			binary.LittleEndian.PutUint16(data[start+2*index:], unit)
		}
		return data
	}
	volume := `Volume{0b5c4a8a-0000-0000-0000-100000000000}`
	for _, c := range []struct {
		name string
		data []byte
		want string // the root, then | and the names below it; "" when not valid
	}{
		{"a junction", buffer(0xA0000003, 0, `\??\C:\Windows\System32`), `C:\|Windows\System32`},
		{"an absolute symbolic link", buffer(0xA000000C, 0, `\??\D:\data`), `D:\|data`},
		{"a relative symbolic link", buffer(0xA000000C, 1, `..\other`), `|..\other`},
		{"a volume mounted in a folder, by its GUID", buffer(0xA0000003, 0, `\??\`+volume+`\`), `\\?\` + volume + `\|`},
		{"a path on a volume named by its GUID", buffer(0xA000000C, 0, `\??\`+volume+`\x\y`), `\\?\` + volume + `\|x\y`},
		{"a link to a share", buffer(0xA000000C, 0, `\??\UNC\server\share\x`), ""},
		{"a relative symbolic link spelled as an absolute one", buffer(0xA000000C, 1, `\??\C:\other`), ""},
		{"a name without the prefix of an absolute one", buffer(0xA000000C, 0, `..\other`), ""},
		{"an absolute name going up", buffer(0xA0000003, 0, `\??\C:\x\..\Windows`), ""},
		{"another kind", buffer(0x80000013, 0, `\??\C:\x`), ""},
		{"too short", buffer(0xA0000003, 0, `\??\C:\x`)[:20], ""},
		{"no header", []byte{3, 0, 0, 0xA0}, ""},
	} {
		root, names, valid := state_destination(c.data)
		got := root + "|" + strings.Join(names, `\`)
		if !valid {
			got = ""
		}
		if got != c.want || valid != (c.want != "") {
			t.Errorf("%s: %q, %v, want %q", c.name, got, valid, c.want)
		}
	}
	for _, c := range []struct {
		names, relative []string
		want            string // the names resolved; "-" when not valid
	}{
		{[]string{"ProgramData", "Mochi"}, []string{"..", "other"}, `ProgramData\other`},
		{[]string{"ProgramData"}, []string{".", "Mochi", "", "world"}, `ProgramData\Mochi\world`},
		{[]string{"ProgramData"}, []string{"..", ".."}, "-"},
		{[]string{"ProgramData"}, []string{"a:b"}, "-"},
	} {
		resolved, valid := state_resolved(c.names, c.relative)
		got := strings.Join(resolved, `\`)
		if !valid {
			got = "-"
		}
		if got != c.want {
			t.Errorf("%q then %q: %q, want %q", c.names, c.relative, got, c.want)
		}
	}
}

// TestStateRelock: a lock that changes a protected list, one a lock or an
// administrator put on, goes on marked as a re-lock, passed down once,
// judges the tree after it, and replaces nothing: only an administrator or
// SYSTEM can change a protected list, and an entry granting another account
// less than the right to delete the directory, change its permissions or
// take ownership of it is taken away. The mark is then taken off the
// directory's own list alone, which passes nothing down again. A list that
// still inherits is a first lock.
func TestStateRelock(t *testing.T) {
	world := `C:\ProgramData\Mochi\world`
	administrator := "S-1-5-21-1004336348-1177238915-682003330-500"
	service := "S-1-5-80-1661659987-495270483-775816929-3625283894-1544851028"
	for _, c := range []struct {
		name       string
		descriptor string
		accounts   []string
	}{
		{"another of the server's accounts named", state_descriptor([]string{administrator}), []string{administrator, service}},
		{"another account allowed to read", state_descriptor(nil) + "(A;OICI;RC;;;" + state_users + ")", nil},
		{"another account allowed to write and read", state_descriptor(nil) + "(A;OICI;0x1200AB;;;" + state_mallory + ")", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, _ := state_relocked(t, c.descriptor)
			before := state_snapshot(f, world)
			if _, err := state_ready(f, world, "[world] data", c.accounts, state_ours, state_judging(c.accounts, state_names_of)); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(f.locks, []string{state_unfinished(c.accounts, state_redoing)}) {
				t.Errorf("passed down %q, want the re-lock's marked list once", f.locks)
			}
			if !slices.Equal(f.seals, []string{world + " " + state_descriptor(c.accounts)}) {
				t.Errorf("sealed %q, want the lock's own list on the directory alone", f.seals)
			}
			after := state_snapshot(f, world)
			delete(after, state_marker)
			if !maps.Equal(before, after) {
				t.Errorf("replaced %v with %v", before, after)
			}
			for _, call := range f.calls {
				if strings.HasPrefix(call, "rename ") || strings.HasPrefix(call, "make ") {
					t.Errorf("a re-lock replaced: %s", call)
				}
			}
			state_called(t, f, "lock "+world, "create "+world+`\`+state_marker, "read "+world+`\acme\deep\x`, "seal "+world)
			if entries := f.at(world).object.entries; !slices.Equal(entries, state_parsed(state_descriptor(c.accounts)).entries) {
				t.Errorf("the directory carries %+v, want the lock's list", entries)
			}
		})
	}
	t.Run("a list still inheriting", func(t *testing.T) {
		f := state_faked(t)
		nodes := state_world(f)
		f.calls = nil
		if _, err := state_ready(f, world, "[world] data", nil, state_ours, state_judging(nil, state_names_of)); err != nil {
			t.Fatal(err)
		}
		state_replaced(t, f, world, nodes, nil)
	})
}

// TestStateRelockedTop: a state directory whose list is protected and not
// null, as a lock or an administrator left it, is locked in place, so an
// entry letting another account delete it, change its permissions or take
// ownership of it would outlast the lock through a handle that account
// opened before: it is refused, naming the command that removes it, and
// nothing is locked. A list that still inherits, or none at all, grants what
// it may, since the directory is replaced; another account's ownership, a
// directory above that lets another account delete what it holds, and any
// directory above with such entries, are refused as ever.
func TestStateRelockedTop(t *testing.T) {
	world := `C:\ProgramData\Mochi\world`
	mochi := `C:\ProgramData\Mochi`
	judge := state_judging(nil, state_names_of)
	mallory := `HOST\mallory (` + state_mallory + ")"
	administrator := "S-1-5-21-1004336348-1177238915-682003330-500"
	full := state_entry{identity: state_mallory, mask: 0x001F01FF}
	removal := func(identity string, holder string, rights string) string {
		return "refused: " + world + " lets " + holder + " " + rights + ", which a program that opened it while it did keeps after the lock; remove what it grants them from an elevated command prompt with: icacls \"" + world + "\" /remove:g *" + identity + " /l, then start Mochi World"
	}
	for _, c := range []struct {
		name string
		lay  func(f *state_fake)
		want string
	}{
		{"full control for another account", func(f *state_fake) {
			top := f.at(world)
			top.object.protected = true
			top.object.entries = append(top.object.entries, full)
		}, removal(state_mallory, mallory, "delete it, change its permissions and take ownership of it")},
		{"Explorer's entry for an administrator's own account", func(f *state_fake) {
			top := f.at(world)
			top.object.protected = true
			top.object.entries = append(top.object.entries, state_entry{identity: administrator, mask: 0x001F01FF, flags: 0x03})
		}, removal(administrator, administrator, "delete it, change its permissions and take ownership of it")},
		{"the right to change its permissions, generic", func(f *state_fake) {
			top := f.at(world)
			top.object.protected = true
			top.object.entries = append(top.object.entries, state_entry{identity: state_users, mask: 0x10000000})
		}, removal(state_users, `BUILTIN\Users (`+state_users+")", "delete it, change its permissions and take ownership of it")},
		{"the right to take ownership alone", func(f *state_fake) {
			top := f.at(world)
			top.object.protected = true
			top.object.entries = append(top.object.entries, state_entry{identity: state_mallory, mask: state_ownership})
		}, removal(state_mallory, mallory, "take ownership of it")},
		{"two accounts, each named with its command", func(f *state_fake) {
			top := f.at(world)
			top.object.protected = true
			top.object.entries = append(top.object.entries, state_entry{identity: state_mallory, mask: state_delete}, state_entry{identity: state_users, mask: state_permissions}, state_entry{identity: state_mallory, mask: state_ownership})
		}, "refused: " + world + " lets " + mallory + " delete it, and lets BUILTIN\\Users (" + state_users + ") change its permissions, and lets " + mallory + " take ownership of it, which a program that opened it while it did keeps after the lock; remove what it grants them from an elevated command prompt with: icacls \"" + world + "\" /remove:g *" + state_mallory + " /l, then: icacls \"" + world + "\" /remove:g *" + state_users + " /l, then start Mochi World"},
		{"a protected list, owned by another account", func(f *state_fake) {
			top := f.at(world)
			top.object.protected, top.object.owner = true, state_mallory
		}, state_uprooted("refused: "+world+" is owned by "+mallory+", not "+state_trustees, state_shelter_test+`\0`)},
		{"a protected list, in a directory letting another account delete what it holds", func(f *state_fake) {
			f.at(world).object.protected = true
			above := f.at(mochi)
			above.object.entries = append(above.object.entries, state_entry{identity: state_mallory, mask: state_children})
		}, "refused: " + mochi + " lets " + mallory + " delete or rename what it holds; remove that entry from its permissions, or take that right away"},
		{"a protected directory above, with full control for another account", func(f *state_fake) {
			f.at(world).object.protected = true
			above := f.at(mochi)
			above.object.protected = true
			above.object.entries = append(above.object.entries, full)
		}, "refused: " + mochi + " lets " + mallory + " delete it, change its permissions and take ownership of it; remove that entry from its permissions, or take that right away"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := state_faked(t)
			state_world(f)
			c.lay(f)
			if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err == nil || err.Error() != c.want {
				t.Errorf("%v, want %q", err, c.want)
			}
			if len(f.locks) != 0 || len(state_resealed(f)) != 0 {
				t.Errorf("locked with %q, %q", f.locks, f.seals)
			}
		})
	}
	// Never locked, whatever it grants, it is replaced.
	for _, lay := range []func(top *state_node){
		func(top *state_node) { top.object.entries = append(top.object.entries, full) },
		func(top *state_node) { top.object = state_object{owner: "S-1-5-18", null: true} },
		func(top *state_node) { top.object = state_object{owner: "S-1-5-18", null: true, protected: true} },
	} {
		f := state_faked(t)
		nodes := state_world(f)
		lay(f.at(world))
		if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err != nil {
			t.Errorf("a directory never locked: %v", err)
			continue
		}
		state_replaced(t, f, world, nodes, nil)
	}
	// The walk to a directory not about to be locked, a configuration's,
	// passes over nothing.
	f := state_faked(t)
	state_world(f)
	top := f.at(world)
	top.object.entries = append(top.object.entries, full)
	want := "refused: " + world + " lets " + mallory + " delete it, change its permissions and take ownership of it; remove that entry from its permissions, or take that right away"
	if _, _, err := state_walk(f, world, "", false, state_control, judge); err == nil || err.Error() != want {
		t.Errorf("a walk to a directory not to be locked: %v, want %q", err, want)
	}
}

// TestStateConfirmed: once the lock is on, the server walks to the directory
// again from the volume's root and refuses to start unless that reaches the
// very directory it locked, whatever moved it or put another at its name
// while the lock went on; nothing there is refused the same way. A start
// where nothing moved passes.
func TestStateConfirmed(t *testing.T) {
	world := `C:\ProgramData\Mochi\world`
	judge := state_judging(nil, state_names_of)
	moved := "refused: " + world + " no longer leads to the directory the server locked, which was moved while the lock went on; put it back where it was, then start Mochi World"
	for _, c := range []struct {
		name    string
		replace bool
	}{
		{"another directory put in its place", true},
		{"nothing put in its place", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, _ := state_relocked(t, state_descriptor(nil)+"(A;OICI;RC;;;"+state_users+")")
			swapped := false
			f.hook = func(call string, _ string) error {
				if call != "seal" || swapped {
					return nil
				}
				swapped = true
				above := f.at(`C:\ProgramData\Mochi`)
				locked := above.children["world"]
				delete(above.children, "world")
				locked.name = "moved"
				above.children["moved"] = locked
				if c.replace {
					f.attach(above, "world", true)
				}
				return nil
			}
			if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err == nil || err.Error() != moved {
				t.Errorf("%v, want %q", err, moved)
			}
			if !slices.Equal(f.locks, []string{state_unfinished(nil, state_redoing)}) {
				t.Errorf("locked with %q, want the re-lock", f.locks)
			}
		})
	}
	// A directory not to be replaced is opened again without the right to
	// delete it (state_summit): one moved, or put in its place, in between is
	// refused, and nothing is changed.
	changed := "refused: " + world + " changed while it was examined; start Mochi World again"
	for _, replace := range []bool{true, false} {
		f, _ := state_relocked(t, state_descriptor(nil)+"(A;OICI;RC;;;"+state_users+")")
		swapped := false
		f.hook = func(call string, _ string) error {
			if call != "reference" || swapped {
				return nil
			}
			swapped = true
			above := f.at(`C:\ProgramData\Mochi`)
			locked := above.children["world"]
			delete(above.children, "world")
			locked.name = "moved"
			above.children["moved"] = locked
			if replace {
				f.attach(above, "world", true)
			}
			return nil
		}
		if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err == nil || err.Error() != changed {
			t.Errorf("replaced %v while examined: %v, want %q", replace, err, changed)
		}
		if len(f.locks) != 0 || len(f.seals) != 0 {
			t.Errorf("replaced %v while examined: locked with %q, %q", replace, f.locks, f.seals)
		}
	}
	f := state_faked(t)
	state_world(f)
	if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err != nil {
		t.Fatal(err)
	}
	f.calls = nil
	if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err != nil {
		t.Errorf("a start where nothing moved: %v", err)
	}
	state_called(t, f, `root C:\`, "read "+world, "reference "+world, `root C:\`, "open "+world, "read "+world, "reference "+world)
}

// TestStateUnfinishedRedone: a start that stops part way through a lock that
// changes the list, whether it is interrupted as the list is passed down or
// refused once it is on, leaves the mark, and the next start does it all
// again. A re-lock's mark is a re-lock's: the next start passes the list down
// again and judges the tree, but never takes it for a first lock and
// replaces what an upgraded directory holds. A first lock's refusal leaves
// the new directory and the old one, each carrying its mark, and the next
// start goes on with the same two.
func TestStateUnfinishedRedone(t *testing.T) {
	world := `C:\ProgramData\Mochi\world`
	judge := state_judging(nil, state_names_of)
	service := []string{"S-1-5-80-1661659987-495270483-775816929-3625283894-1544851028"}
	t.Run("a re-lock interrupted as the list is passed down", func(t *testing.T) {
		f, _ := state_relocked(t, state_descriptor(nil))
		f.hook = func(call string, _ string) error {
			if call == "lock" {
				return errors.New("interrupted")
			}
			return nil
		}
		if _, err := state_ready(f, world, "[world] data", service, state_ours, state_judging(service, state_names_of)); err == nil || !strings.Contains(err.Error(), "interrupted") {
			t.Fatalf("%v, want the interruption", err)
		}
		f.hook = nil
		// The mark and the lock's entries reached the directory, but passing
		// them down stopped before it reached what is below it.
		f.at(world).object.entries = state_parsed(state_unfinished(service, state_redoing)).entries
		before := state_snapshot(f, world)
		f.calls, f.locks = nil, nil
		if _, err := state_ready(f, world, "[world] data", service, state_ours, state_judging(service, state_names_of)); err != nil {
			t.Fatalf("the next start: %v", err)
		}
		if !slices.Equal(f.locks, []string{state_unfinished(service, state_redoing)}) {
			t.Errorf("locked with %q, want the re-lock's list passed down again", f.locks)
		}
		state_called(t, f, "lock "+world, "read "+world+`\acme\deep\x`, "seal "+world)
		after := state_snapshot(f, world)
		delete(after, state_marker)
		if !maps.Equal(before, after) || slices.ContainsFunc(f.calls, func(call string) bool { return strings.HasPrefix(call, "make ") }) {
			t.Errorf("a re-lock's mark was taken for a first lock's: %v became %v", before, after)
		}
	})
	t.Run("a re-lock refused once the list is on", func(t *testing.T) {
		f, _ := state_relocked(t, state_descriptor(nil)+"(A;OICI;RC;;;"+state_users+")")
		planted := f.file(world+`\acme\planted`, "a key of its own")
		planted.object.owner = state_mallory
		want := "cannot secure " + world + ": " + state_outside(world+`\acme\planted`, `it is owned by HOST\mallory (`+state_mallory+")")
		if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err == nil || err.Error() != want {
			t.Fatalf("%v, want %q", err, want)
		}
		if state_mark(f.at(world).object) != 0x00010000 {
			t.Errorf("the refusal left %+v, want the re-lock's mark", f.at(world).object)
		}
		// The server moved it out: the next start goes on.
		before := state_snapshot(f, world)
		if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err != nil {
			t.Fatalf("the start once it is moved out: %v", err)
		}
		if after := state_snapshot(f, world); !maps.Equal(before, after) {
			t.Errorf("the re-lock replaced %v with %v", before, after)
		}
	})
	t.Run("a first lock refused", func(t *testing.T) {
		f := state_faked(t)
		nodes := state_world(f)
		planted := f.file(world+`\acme\planted`, "a key of its own")
		planted.object.owner = state_mallory
		want := "cannot secure " + world + ": " + state_outside(world+`\acme\planted`, `it is owned by HOST\mallory (`+state_mallory+")")
		if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err == nil || err.Error() != want {
			t.Fatalf("%v, want %q", err, want)
		}
		if state_mark(f.at(world).object) != state_discarded || state_mark(f.at(state_new).object) != state_begun {
			t.Errorf("the refusal left %+v and %+v, want the old directory's mark and the new one's", f.at(world).object, f.at(state_new))
		}
		// The server moved it out: the next start goes on with the lock.
		if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err != nil {
			t.Fatalf("the start once it is moved out: %v", err)
		}
		state_replaced(t, f, world, nodes, nil)
	})
}

// TestStateSurvey: what a first lock left beside the directory is known as the
// server's only by the mark on its own list, which no other account can give
// a directory it owns: another account's directory named as a new one is
// not gone on with, nor one named as an old one deleted, and neither stops
// the start; one of the server's own named as an old one is deleted, with
// whatever it holds, as itself.
func TestStateSurvey(t *testing.T) {
	world := `C:\ProgramData\Mochi\world`
	mochi := `C:\ProgramData\Mochi`
	judge := state_judging(nil, state_names_of)
	f := state_faked(t)
	nodes := state_world(f)
	planted := map[string]*state_node{}
	for _, name := range []string{"world~new-planted", "world~old-planted"} {
		node := f.lay(state_join(mochi, name), true)
		parsed := state_parsed(state_unfinished(nil, state_beginning))
		if strings.Contains(name, "~old-") {
			parsed = state_parsed(state_unfinished(nil, state_discarding))
		}
		node.object = state_object{owner: state_mallory, protected: true, entries: parsed.entries}
		f.file(state_join(state_join(mochi, name), "inside"), "mallory's")
		planted[name] = node
	}
	ours := f.lay(state_join(mochi, "world~old-earlier"), true)
	ours.object = state_parsed(state_unfinished(nil, state_draining))
	ours.object.owner = "S-1-5-18"
	junction := f.lay(state_join(mochi, `world~old-earlier\junction`), true)
	junction.reparse = true
	f.file(state_join(mochi, `world~old-earlier\left`), "")
	// An old directory that still holds what the server keeps, carrying the
	// mark it has until all of it is carried out, renamed by someone else.
	renamed := f.lay(state_join(mochi, "world~old-renamed"), true)
	renamed.object = state_parsed(state_unfinished(nil, state_discarding))
	renamed.object.owner = "S-1-5-18"
	kept := f.file(state_join(mochi, `world~old-renamed\world.id`), "another id")
	if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err != nil {
		t.Fatal(err)
	}
	state_replaced(t, f, world, nodes, nil)
	for name, node := range planted {
		if f.at(state_join(mochi, name)) != node || len(node.children) != 1 {
			t.Errorf("another account's %s was gone on with or deleted", name)
		}
	}
	if !ours.gone || !junction.gone {
		t.Error("the server's own old directory is left")
	}
	if renamed.gone || kept.gone {
		t.Error("an old directory that still held what the server keeps was deleted")
	}
}

// TestStateKeep: the marker was opened or made with one call, whatever was
// there, its name compared without case, so a .KEEP another account put
// there, or a directory, was taken for it, or failed every start with a bare
// error. What is there is judged before it is kept: a file the server cannot
// keep, a reparse point, one with other names or another account's, is
// deleted as itself and made again, since the marker holds nothing; a
// directory, which may hold anything, is refused, naming the commands that
// remove it, a reparse point among them removed as itself; one that is
// missing is made.
func TestStateKeep(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	path := world + `\.KEEP`
	for _, c := range []struct {
		name    string
		lay     func(f *state_fake) *state_node
		want    string // "" when kept
		replace bool   // what was there is deleted and made again
	}{
		{"missing", func(*state_fake) *state_node { return nil }, "", false},
		{"the server's", func(f *state_fake) *state_node { return f.file(path, "") }, "", false},
		{"another account's", func(f *state_fake) *state_node {
			node := f.file(path, "")
			node.object.owner = state_mallory
			return node
		}, "", true},
		{"a link to a file", func(f *state_fake) *state_node {
			node := f.file(path, "")
			node.reparse, node.tag = true, 0xA000000C
			return node
		}, "", true},
		{"a hard link", func(f *state_fake) *state_node {
			node := f.file(path, "")
			node.links = 2
			return node
		}, "", true},
		// The command naming where it goes is given once the state directory
		// is known (TestStateRelockRestarted); none acts on what it holds.
		{"a directory", func(f *state_fake) *state_node { return f.lay(path, true) },
			"refused: " + world + `\.keep is a directory, where the server keeps an empty file of that name`, false},
		{"a junction", func(f *state_fake) *state_node {
			node := f.lay(path, true)
			node.reparse = true
			return node
		}, "refused: " + world + `\.keep is a link or another reparse point the server does not follow`, false},
		{"a directory another account owns", func(f *state_fake) *state_node {
			node := f.lay(path, true)
			node.object.owner = state_mallory
			return node
		}, "refused: " + world + `\.keep is a directory, where the server keeps an empty file of that name`, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := state_faked(t)
			f.lay(world, true)
			was := c.lay(f)
			top := f.handle(f.at(world))
			err := state_keep(f, top, world, judge)
			f.close(top)
			if c.want == "" && err != nil {
				t.Errorf("refused: %v", err)
			} else if c.want != "" && (err == nil || err.Error() != c.want) {
				t.Errorf("%v, want %q", err, c.want)
			}
			now := f.at(world + `\` + state_marker)
			switch {
			case c.want != "" && (now != was || was.gone):
				t.Error("what was refused was changed")
			case c.want == "" && (now == nil || now.directory || now.reparse || now.links != 1 || now.object.owner != "S-1-5-18"):
				t.Errorf("the marker is %+v, want a plain file the server made", now)
			case c.replace && (now == was || !was.gone):
				t.Error("what was there was kept")
			case !c.replace && was != nil && c.want == "" && now != was:
				t.Error("the server's marker was made again")
			}
		})
	}
	// A re-lock judges the marker there before anything else is judged.
	f, _ := state_relocked(t, state_descriptor(nil)+"(A;OICI;RC;;;"+state_users+")")
	f.lay(path, true)
	if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err == nil || !strings.Contains(err.Error(), `\.keep is a directory, where the server keeps an empty file`) {
		t.Errorf("a re-lock with a directory for its marker: %v", err)
	}
	// What it holds goes with it, and is not judged again: one refusal,
	// naming the directory alone, with the restore hint.
	f, _ = state_relocked(t, state_descriptor(nil))
	f.lay(path, true)
	f.file(path+`\planted`, "").object.owner = state_mallory
	want := "cannot secure " + world + ": " + state_housed("refused: "+path+` is a directory, where the server keeps an empty file of that name`, state_shelter_test+`\0`)
	if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err == nil || err.Error() != want {
		t.Errorf("a marker directory holding another account's file: %v, want %q", err, want)
	}
	if f.at(state_shelter_test+`\0\.KEEP\planted`) == nil {
		t.Error("what the marker directory held did not go with it")
	}
	// In the old directory a first lock replaces, a directory there is
	// refused, and not deleted with what it holds; a file there is left to
	// go with the old directory.
	f = state_faked(t)
	state_world(f)
	f.lay(`C:\ProgramData\Mochi\world\.KEEP`, true)
	notes := f.file(`C:\ProgramData\Mochi\world\.KEEP\notes.txt`, "an administrator's notes")
	if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err == nil || !strings.Contains(err.Error(), `\.KEEP is a directory, where the server keeps an empty file`) {
		t.Errorf("a directory named as the marker in the old directory: %v", err)
	}
	if notes.gone {
		t.Error("what a directory named as the marker held was deleted")
	}
}

// TestStateReserves: the lock passed down through whatever the setting named,
// so [world] data set to C:\ProgramData, the Windows directory or one in it,
// or mochi-server's directories, took them from Windows and every other
// program. Each is refused before anything changes, by the name Windows gives
// it, as far as it reaches: the directory itself, or what is in it too, the
// accounts' folders in the profiles directory, and for mochi-server's
// directories what holds them as well.
func TestStateReserves(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	reserved := []state_reserved{
		{path: `\\?\C:\Windows`, name: "the Windows directory", reach: state_inside},
		{path: `\\?\C:\ProgramData`, name: "ProgramData", reach: state_itself},
		{path: `\\?\C:\ProgramData\Mochi`, name: `ProgramData\Mochi`, reach: state_itself},
		{path: `\\?\C:\Users`, name: "the folder holding each account's", reach: state_profiles},
		{path: `\\?\C:\ProgramData\Mochi\data`, name: "mochi-server's data directory", reach: state_overlap},
		{path: `\\?\D:\Mochi\cache`, name: "mochi-server's cache directory", reach: state_overlap},
		{path: `\\?\C:\Program Files`, name: "Program Files", reach: state_inside},
		{path: `\\?\D:\Tools\World`, name: "the directory holding this server's program", reach: state_holding},
	}
	refusal := func(path string, relation string, name string) string {
		return "refused: " + path + " " + relation + " " + name + ", which the server does not lock; set [world] data in world.conf to a directory of its own"
	}
	for _, c := range []struct {
		path string
		want string // "" when accepted
	}{
		{`C:\ProgramData`, refusal(`C:\ProgramData`, "is", "ProgramData")},
		{`C:\ProgramData\Mochi`, refusal(`C:\ProgramData\Mochi`, "is", `ProgramData\Mochi`)},
		{`C:\Windows`, refusal(`C:\Windows`, "is", "the Windows directory")},
		{`C:\Windows\Temp`, refusal(`C:\Windows\Temp`, "is in", "the Windows directory")},
		{`C:\Windows\Temp\world`, refusal(`C:\Windows\Temp\world`, "is in", "the Windows directory")},
		{`C:\Users\Public`, refusal(`C:\Users\Public`, "is an account's folder in", "the folder holding each account's")},
		{`C:\ProgramData\Mochi\data`, refusal(`C:\ProgramData\Mochi\data`, "is", "mochi-server's data directory")},
		{`C:\ProgramData\Mochi\data\world`, refusal(`C:\ProgramData\Mochi\data\world`, "is in", "mochi-server's data directory")},
		{`D:\Mochi`, refusal(`D:\Mochi`, "holds", "mochi-server's cache directory")},
		{`C:\Program Files\Mochi\bin`, refusal(`C:\Program Files\Mochi\bin`, "is in", "Program Files")},
		{`D:\Tools`, refusal(`D:\Tools`, "holds", "the directory holding this server's program")},
		{`D:\Tools\World`, refusal(`D:\Tools\World`, "is", "the directory holding this server's program")},
		{`D:\Tools\World\data`, ""},
		{`C:\ProgramData\Mochi\world`, ""},
		{`C:\Users\Public\world`, ""},
		{`C:\ProgramData\Mochi\database`, ""},
		{`D:\Mochi\cached`, ""},
	} {
		f := state_faked(t)
		f.mount(`D:\`, "D:", "S-1-5-32-544", []state_entry{{identity: "S-1-5-18", mask: 0x001F01FF, flags: 0x03}, {identity: "S-1-5-32-544", mask: 0x001F01FF, flags: 0x03}})
		for _, path := range []string{`C:\Windows`, `C:\Windows\Temp`, `C:\Users`, `C:\Users\Public`, `D:\Mochi`, `C:\Program Files`, `C:\Program Files\Mochi`, `C:\Program Files\Mochi\bin`, `D:\Tools`, `D:\Tools\World`} {
			node := f.lay(path, true)
			node.object.protected = true
			node.object.entries = []state_entry{{identity: "S-1-5-18", mask: 0x001F01FF, flags: 0x03}, {identity: "S-1-5-32-544", mask: 0x001F01FF, flags: 0x03}}
		}
		bounds := state_bounds{reserved: reserved}
		_, err := state_ready(f, c.path, "[world] data", nil, bounds, judge)
		if c.want == "" && err != nil {
			t.Errorf("%s: refused: %v", c.path, err)
		} else if c.want != "" && (err == nil || err.Error() != c.want) {
			t.Errorf("%s: %v, want %q", c.path, err, c.want)
		}
		if c.want != "" && (len(f.locks) != 0 || len(f.seals) != 0 || f.at(c.path+`~new-`+state_unique_test) != nil) {
			t.Errorf("%s: changed %q, %q before the refusal", c.path, f.locks, f.seals)
		}
	}
	// By the name Windows gives it, another spelling among them.
	f := state_faked(t)
	f.letters[`X:\`] = f.at(`C:\ProgramData`)
	if _, err := state_ready(f, `X:\Mochi`, "[world] data", nil, state_bounds{reserved: reserved}, judge); err == nil || err.Error() != refusal(`C:\ProgramData\Mochi`, "is", `ProgramData\Mochi`) {
		t.Errorf("through a drive SUBST made: %v", err)
	}
}

// TestStateLockedAlready: a directory that carries the lock's list is not
// locked again, but is given its marker when that is missing, and is judged at
// its top level; nothing beside it is looked at but the list an earlier
// start's moves are looked for in.
func TestStateLockedAlready(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	f, nodes := state_relocked(t, state_descriptor(nil))
	if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err != nil {
		t.Fatal(err)
	}
	if len(f.locks) != 0 || len(f.seals) != 0 {
		t.Errorf("locked again with %q, %q", f.locks, f.seals)
	}
	for path, node := range nodes {
		if f.at(state_join(world, path)) != node {
			t.Errorf("%s was replaced", path)
		}
	}
	if f.at(world+`\`+state_marker) == nil {
		t.Error("no marker")
	}
	// Beside it, only the list an earlier start's moves are looked for in
	// (state_recall).
	if lists := slices.DeleteFunc(slices.Clone(f.calls), func(call string) bool { return call != `list C:\ProgramData\Mochi` }); len(lists) > 1 {
		t.Error("looked beside the directory")
	}
}

// TestStateTreeRefuses: anything below the directory that would outlast the
// lock is refused, at the top level or below it, a file with other names at
// any depth among it; so is a file another account may write to or take
// away, through an entry it brought with it from a tree that let other
// accounts change it. A first lock passes nothing down, so that entry is
// judged as it was before the lock, at this start and every start after it
// until it is put right; the old directory and each directory in it are
// closed to every other account as they are judged, and the new one made
// beside it, so a refusal leaves no other account a way to plant anything
// more while it is put right, and nothing else is changed. A re-lock's
// refusal leaves the directory with the re-lock's list passed down.
func TestStateTreeRefuses(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	deep := world + `\acme\deep`
	moved := func(f *state_fake) {
		node := f.file(world+`\acme\newhost.example`, "another account's certificate and key")
		node.object.owner = "S-1-5-32-544"
		node.object.entries = []state_entry{
			{identity: "S-1-5-18", mask: 0x001F01FF, flags: state_inherited},
			{identity: "S-1-5-32-544", mask: 0x001F01FF, flags: state_inherited},
			{identity: "S-1-5-11", mask: 0x001301BF, flags: state_inherited},
		}
	}
	for _, c := range []struct {
		name string
		lay  func(f *state_fake)
		want string
	}{
		{"a file with other names", func(f *state_fake) { f.at(deep + `\x`).links = 2 }, state_linked_test(deep + `\x`)},
		// A link is moved out by the server, a rename that never follows it,
		// and named in no command: another account may have named it, and a
		// handle opened before the lock could make a file link a junction by
		// the time the operator acts, which del would empty.
		{"a link to a file", func(f *state_fake) {
			link := f.file(deep+`\link`, "")
			link.reparse, link.tag = true, 0xA000000C
		}, state_out("refused: "+deep+`\link is a link or another reparse point the server does not follow`, deep+`\link`)},
		{"a junction", func(f *state_fake) { f.lay(deep+`\junction`, true).reparse = true }, state_housed("refused: "+deep+`\junction is a link or another reparse point the server does not follow`, state_shelter_test+`\0`)},
		{"a file whose reparse point names nothing", func(f *state_fake) { f.at(deep+`\x`).reparse, f.at(deep+`\x`).tag = true, 0x80000013 },
			"refused: " + deep + `\x is a reparse point the server does not follow; replace it with a copy, which holds the same data without one: copy it out of the directory, delete it and copy it back`},
		{"a directory whose reparse point names nothing", func(f *state_fake) { f.at(deep).reparse, f.at(deep).tag = true, 0x9000001A },
			"refused: " + deep + ` is a reparse point the server does not follow; remove the reparse point with: fsutil reparsepoint delete "` + deep + `", then restart the computer and start Mochi World`},
		{"another account's file", func(f *state_fake) { f.at(deep + `\x`).object.owner = state_mallory }, state_outside(deep+`\x`, `it is owned by HOST\mallory (`+state_mallory+")")},
		{"another account's file at the top level", func(f *state_fake) { f.at(world + `\world.id`).object.owner = state_mallory }, state_outside(world+`\world.id`, `it is owned by HOST\mallory (`+state_mallory+")")},
		{"a junction at the top level", func(f *state_fake) { f.lay(world+`\junction`, true).reparse = true }, state_housed("refused: "+world+`\junction is a link or another reparse point the server does not follow`, state_shelter_test+`\0`)},
		{"an entry of its own for Users", func(f *state_fake) {
			node := f.at(deep + `\x`)
			node.object.entries = append(node.object.entries, state_entry{identity: state_users, mask: 0x001200A9})
		}, "refused: " + deep + `\x gives BUILTIN\Users (S-1-5-32-545) rights of its own, which the lock leaves in place; remove what it grants them from an elevated command prompt with: icacls "` + deep + `\x" /remove:g *S-1-5-32-545 /l, then start Mochi World`},
		// Another account may have named it: neither is named in a command.
		{"a file with other names and an entry of its own", func(f *state_fake) {
			node := f.at(deep + `\x`)
			node.links = 2
			node.object.entries = append(node.object.entries, state_entry{identity: state_users, mask: 0x001200A9})
		}, state_linked_test(deep + `\x`)},
		{"an entry of its own on a name a shell would run", func(f *state_fake) {
			node := f.file(deep+`\a$(saps x)`, "x")
			node.object.entries = append(node.object.entries, state_entry{identity: state_users, mask: 0x001200A9})
		}, "refused: " + deep + `\a$(saps x) gives BUILTIN\Users (S-1-5-32-545) rights of its own, which the lock leaves in place; remove the entries for them in its Security properties, opened elevated, then start Mochi World`},
		// Moved in before the start from a tree granting Authenticated Users
		// Modify, owned by Administrators.
		{"a file another account may change, its entry inherited", moved,
			"refused: " + world + `\acme\newhost.example lets S-1-5-11 delete it, write to it and append to it; copy it within its directory, which gives the copy the directory's permissions, check what the copy holds, since that account may have written to it, then delete the original and give the copy its name`},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := state_faked(t)
			state_world(f)
			c.lay(f)
			before := state_snapshot(f, world)
			want := "cannot secure " + world + ": " + state_restarted(c.want)
			for start := range 2 {
				if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err == nil || err.Error() != want {
					t.Errorf("start %d: %v, want %q", start, err, want)
				}
				// What the server moved out is gone: the next start goes on.
				if strings.Contains(want, "; Mochi World moved it into ") {
					if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err != nil {
						t.Errorf("the start after the move: %v", err)
					}
					return
				}
			}
			if len(f.locks) != 0 {
				t.Errorf("passed a list down with %q", f.locks)
			}
			if top := f.at(world).object; !top.protected || state_mark(top) != state_discarded {
				t.Errorf("the directory carries %+v, want the old directory's mark", top)
			}
			if fresh := f.at(state_new); fresh == nil || state_mark(fresh.object) != state_begun || fresh.children[state_marker] == nil {
				t.Errorf("the new directory is %+v, want it marked and holding the marker", fresh)
			}
			if acme := f.at(world + `\acme`).object; !acme.protected || !slices.Equal(acme.entries, state_parsed(state_descriptor(nil)).entries) {
				t.Errorf("a directory in it carries %+v, want it closed to every other account", acme)
			}
			if after := state_snapshot(f, world); !maps.Equal(before, after) {
				t.Errorf("changed %v to %v", before, after)
			}
		})
	}
	t.Run("a re-lock", func(t *testing.T) {
		f, _ := state_relocked(t, state_descriptor(nil)+"(A;OICI;RC;;;"+state_users+")")
		f.at(deep + `\x`).object.owner = state_mallory
		want := "cannot secure " + world + ": " + state_outside(deep+`\x`, `it is owned by HOST\mallory (`+state_mallory+")")
		if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err == nil || err.Error() != want {
			t.Errorf("%v, want %q", err, want)
		}
		if !slices.Equal(f.locks, []string{state_unfinished(nil, state_redoing)}) || len(state_resealed(f)) != 0 {
			t.Errorf("locked with %q and %q, want the re-lock's list passed down alone", f.locks, f.seals)
		}
	})
}

// TestStateForeignJudgedFirst: the lock passed down through whatever the
// setting named before anything in it was judged, so naming a directory that
// held another program's files, or an account's, changed every one of them
// before the refusal. A directory holding a name the server does not write
// is judged as it is, its tree too, before anything changes; one holding only
// what the server writes is locked first, as before.
func TestStateForeignJudgedFirst(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	bounds := state_bounds{ours: func(name string) bool { return state_written(name, []string{"example.org"}) }}
	for _, relock := range []bool{false, true} {
		f := state_faked(t)
		f.lay(world, true)
		if relock {
			handle := f.handle(f.at(world))
			if err := f.lock(handle, state_descriptor(nil)+"(A;OICI;RC;;;"+state_users+")"); err != nil {
				t.Fatal(err)
			}
			f.close(handle)
			f.locks = nil
		}
		f.file(world+`\report.docx`, "an account's").object.owner = state_mallory
		// Judged before anything changes, a re-lock's directory as well as a
		// first lock's: no command is named for what it holds.
		want := state_unnamed(world, world+`\report.docx`, `HOST\mallory (`+state_mallory+")")
		if _, err := state_ready(f, world, "[world] data", nil, bounds, judge); err == nil || !strings.HasSuffix(err.Error(), want) {
			t.Errorf("re-lock %v: %v, want %q", relock, err, want)
		}
		if len(f.locks) != 0 || len(f.seals) != 0 || f.at(state_new) != nil {
			t.Errorf("re-lock %v: changed %q, %q before the refusal", relock, f.locks, f.seals)
		}
	}
	f := state_faked(t)
	f.lay(world, true)
	for _, name := range []string{"world.id", "mochi-world.log", "acme_account+key", "Example.org", "example.org+rsa", "token+http-01"} {
		f.file(state_join(world, name), "")
	}
	f.at(world + `\world.id`).object.owner = state_mallory
	if _, err := state_ready(f, world, "[world] data", nil, bounds, judge); err == nil {
		t.Error("another account's world.id is accepted")
	}
	if f.at(state_new) == nil {
		t.Error("a directory holding only what the server writes was judged before the lock")
	}
}

// TestStateReplacementJudgesWhatAppeared: what appears below the directory
// between the tree's judgement and the replacement, through a handle opened
// before the lock, is judged again as it is carried, so nothing another
// account planted is given a new object the server trusts. A handle to an
// empty directory can make it a junction or a link, which is deleted as
// itself, never followed, and an empty directory made in its place. Any other
// reparse point, on a file, on a directory holding anything, or with a tag
// that names nothing, holds data that deleting it could lose: it is refused,
// with the remedy that keeps the data.
func TestStateReplacementJudgesWhatAppeared(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	acme := world + `\acme`
	aside := acme
	// planting lays what lay makes as the replacement makes acme again in the
	// new directory, once the old one's tree has been judged.
	planting := func(f *state_fake, lay func()) {
		planted := false
		f.hook = func(call string, path string) error {
			if call == "make" && path == state_new+`\acme` && !planted {
				planted = true
				lay()
			}
			return nil
		}
	}
	kept := "is a reparse point the server does not follow; replace it with a copy, which holds the same data without one: copy it out of the directory, delete it and copy it back"
	for _, c := range []struct {
		name string
		lay  func(f *state_fake)
		want string
	}{
		{"another account's file", func(f *state_fake) {
			f.file(acme+`\planted`, "a key of its own").object.owner = state_mallory
		}, state_outside(aside+`\planted`, `it is owned by HOST\mallory (`+state_mallory+")")},
		{"a file with other names", func(f *state_fake) { f.file(acme+`\planted`, "elsewhere").links = 2 }, state_linked_test(aside + `\planted`)},
		{"a link to a file", func(f *state_fake) { f.file(acme+`\planted`, "").reparse = true }, state_out("refused: "+aside+`\planted is a link or another reparse point the server does not follow`, aside+`\planted`)},
		{"a junction holding something", func(f *state_fake) {
			junction := f.lay(acme+`\planted`, true)
			junction.reparse = true
			f.attach(junction, "inside", false)
		}, state_housed("refused: "+aside+`\planted is a link or another reparse point the server does not follow`, state_shelter_test+`\0`)},
		{"a deduplicated file", func(f *state_fake) {
			node := f.file(acme+`\planted`, "")
			node.reparse, node.tag = true, 0x80000013
		}, "refused: " + aside + `\planted ` + kept},
		{"an empty directory whose tag names nothing", func(f *state_fake) {
			node := f.lay(acme+`\planted`, true)
			node.reparse, node.tag = true, 0x9000001A
		}, "refused: " + aside + `\planted is a reparse point the server does not follow; remove the reparse point with: fsutil reparsepoint delete "` + aside + `\planted", then restart the computer and start Mochi World`},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := state_faked(t)
			state_world(f)
			planting(f, func() { c.lay(f) })
			want := "cannot secure " + world + ": " + state_restarted(c.want)
			if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err == nil || err.Error() != want {
				t.Errorf("%v, want %q", err, want)
			}
			if f.at(state_new+`\acme\planted`) != nil {
				t.Error("what was planted was carried")
			}
			// Kept as it was, or moved out by the server, never deleted.
			if f.at(aside+`\planted`) == nil && f.at(state_shelter_test+`\0\planted`) == nil {
				t.Error("what was planted was deleted")
			}
			if state_mark(f.at(world).object) != state_discarded {
				t.Error("the refusal took the old directory's mark off")
			}
		})
	}
	t.Run("a junction and a link to a directory, empty", func(t *testing.T) {
		f := state_faked(t)
		nodes := state_world(f)
		planting(f, func() {
			f.lay(acme+`\junction`, true).reparse = true
			link := f.lay(acme+`\link`, true)
			link.reparse, link.tag = true, 0xA000000C
		})
		if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"junction", "link"} {
			if made := f.at(acme + `\` + name); made == nil || made.reparse || !made.directory || len(made.children) != 0 {
				t.Errorf("the %s became %+v, want an empty directory", name, made)
			}
			nodes[`acme\`+name] = &state_node{directory: true, gone: true}
		}
		state_replaced(t, f, world, nodes, nil)
	})
}

// TestStateReplacementHeld: what another process keeps from the server, open,
// locked, mapped or being deleted, cannot be replaced, and passing over it
// would leave its old object: the start stops, naming it and saying to
// restart the computer, whether that is met opening, renaming, creating,
// copying or deleting, or opening an entry to judge it; the directory itself
// held open so that it cannot be renamed aside among them. Refused access is
// not taken for that: what was refused is read, and permissions that keep
// the server out, or nothing it can read, are given the move out of the
// state directory, never a command acting on what they hold; refused access
// to what the server may open, a running program's file, is another
// process's. Any other failure is said as it is.
func TestStateReplacementHeld(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	held := func(path string) string {
		return "cannot secure " + world + ": refused: " + path + " is held open by another process; restart the computer, then start Mochi World"
	}
	excluded := func(path string) string {
		return "cannot secure " + world + ": " + state_out("refused: "+path+" keeps the server out, so it is not the server's", path)
	}
	removed := func(path string, why string) string {
		return "cannot secure " + world + ": " + state_outside(path, why)
	}
	for _, c := range []struct {
		name string
		lay  func(f *state_fake)
		call string
		path string
		fail error
		want string
	}{
		{"a file below the top level", nil, "open", world + `\acme\example.org`, state_violation, held(world + `\acme\example.org`)},
		{"the directory, renamed aside", nil, "rename", world, state_violation, held(world)},
		{"the new directory, put in its place", nil, "rename", state_new, state_violation, held(state_new)},
		{"a file being deleted", nil, "remove", world + `\acme\deep\x`, state_violation, held(world + `\acme\deep\x`)},
		{"a file whose copy is refused", nil, "copy", world + `\acme\example.org`, state_violation, held(world + `\acme\example.org`)},
		{"a copy whose name is still being deleted", nil, "create", state_new + `\acme\example.org`, state_violation, held(state_new + `\acme\example.org`)},
		{"a directory whose name is still being deleted", nil, "make", state_new + `\acme\deep`, state_violation, held(state_new + `\acme\deep`)},
		{"an entry at the top level judged", nil, "open", world + `\mochi-world.log`, state_violation, held(world + `\mochi-world.log`)},
		{"an entry below judged", nil, "open", world + `\acme\deep\x`, state_violation, held(world + `\acme\deep\x`)},
		{"another failure", nil, "remove", world + `\world.id`, errors.New("the disk is full"), "cannot secure " + world + `: delete ` + world + `\world.id: the disk is full`},
		{"another failure to copy", nil, "copy", world + `\world.id`, errors.New("the disk is full"), "cannot secure " + world + `: copy ` + world + `\world.id: the disk is full`},
		{"a file only another account may open", nil, "open", world + `\acme\example.org`, state_denial, removed(world+`\acme\example.org`, "it cannot read it")},
		{"a directory only another account may open", nil, "open", world + `\acme\deep`, state_denial, "cannot secure " + world + ": " + state_housed("refused: "+world+`\acme\deep is not the server's: it cannot read it`, state_shelter_test+`\0`)},
		{"a file whose permissions deny SYSTEM", func(f *state_fake) {
			node := f.at(world + `\world.id`)
			node.object.entries = []state_entry{{identity: "S-1-5-18", mask: state_delete, kind: 0x01}, {identity: "S-1-5-32-544", mask: 0x001F01FF}}
		}, "remove", world + `\world.id`, state_denial, excluded(world + `\world.id`)},
		{"a file the server's accounts own, refused for a reason its list does not show", nil, "remove", world + `\world.id`, state_denial, excluded(world + `\world.id`)},
		{"a running program's file", nil, "remove", world + `\world.id`, state_violation, held(world + `\world.id`)},
		{"an encrypted file", func(f *state_fake) { f.at(world + `\world.id`).encrypted = true }, "remove", world + `\world.id`, state_denial, removed(world+`\world.id`, "it is encrypted for another account")},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := state_faked(t)
			state_world(f)
			if c.lay != nil {
				c.lay(f)
			}
			f.hook = func(call string, path string) error {
				if call == c.call && path == c.path {
					return c.fail
				}
				return nil
			}
			if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err == nil || err.Error() != c.want {
				t.Errorf("%v, want %q", err, c.want)
			}
		})
	}
}

// TestStateUnreadableRemoved: another account planted a file in a state
// directory never locked, with permissions denying the server, and the
// refusal said to make Administrators its owner and reset its permissions;
// once the operator did, the next start carried it in as the server's own, a
// certificate autocert served or an account key that could revoke the
// server's. The server can always read what it made, so what it cannot read
// is never its own: the refusal names one command, a move out of the state
// directory beside it, which renames whatever is at its name as itself and
// needs no restart first, and it is never carried. A reparse point the
// listing shows is removed as itself, never through a command that acts on
// what it leads to.
func TestStateUnreadableRemoved(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	for _, c := range []struct {
		name string
		lay  func(f *state_fake)
		want string
	}{
		{"a file", func(f *state_fake) {
			f.file(world+`\example.org`, "another account's pair").object.owner = state_mallory
		}, state_outside(world+`\example.org`, "it cannot read it")},
		{"a junction", func(f *state_fake) {
			junction := f.lay(world+`\example.org`, true)
			junction.reparse, junction.object.owner = true, state_mallory
		}, state_housed("refused: "+world+`\example.org is a link or another reparse point the server does not follow`, state_shelter_test+`\0`)},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := state_faked(t)
			f.lay(world, true)
			f.file(world+`\world.id`, "id")
			c.lay(f)
			f.hook = func(call string, path string) error {
				if path == world+`\example.org` && (call == "open" || call == "read") {
					return state_denial
				}
				return nil
			}
			bounds := state_bounds{ours: func(name string) bool { return state_written(name, []string{"example.org"}) }}
			if _, err := state_ready(f, world, "[world] data", nil, bounds, judge); err == nil || !strings.HasSuffix(err.Error(), c.want) {
				t.Errorf("%v, want %q", err, c.want)
			}
			if f.at(state_new+`\example.org`) != nil || f.at(state_shelter_test+`\0\example.org`) == nil {
				t.Error("what the server cannot read was carried, or not moved out")
			}
			if top := f.at(world).object; !top.protected || state_mark(top) != state_discarded {
				t.Error("the refusal left the directory open to other accounts")
			}
			// Moved out, it no longer stops the start.
			if _, err := state_ready(f, world, "[world] data", nil, bounds, judge); err != nil {
				t.Errorf("the next start: %v", err)
			}
		})
	}
	// Judged before anything changes, in a directory never locked that holds
	// what the server does not write, the entry another account planted is
	// one it can still replace, a link among what it may put there, so no
	// command is named for it at all.
	f := state_faked(t)
	state_world(f)
	f.file(world+`\example.org`, "pair").object.owner = state_mallory
	f.hook = func(call string, path string) error {
		if path == world+`\example.org` && (call == "open" || call == "read") {
			return state_denial
		}
		return nil
	}
	bounds := state_bounds{ours: func(name string) bool { return state_written(name, []string{"example.org"}) }}
	want := "cannot secure " + world + ": refused: " + world + `\example.org is not the server's: it cannot read it; ` + world + ` holds what the server does not write, so no command is named for what it holds: set [world] data in world.conf to a directory of its own, then start Mochi World`
	if _, err := state_ready(f, world, "[world] data", nil, bounds, judge); err == nil || err.Error() != want {
		t.Errorf("%v, want %q", err, want)
	}
	if len(f.seals) != 0 || len(f.locks) != 0 {
		t.Errorf("changed %q, %q before the refusal", f.seals, f.locks)
	}
}

// TestStateOpensToReadListsAlone: the directory holding a state directory was
// opened to list it at every start, and an open that asks to read data must
// share reading with whoever holds the directory, so another account holding
// ProgramData\Mochi without sharing it stopped every start. It is opened only
// to read its list, all a handle names are opened relative to needs, and
// opened again to list it when a first lock looks for what an interrupted one
// left, and for an earlier start's moves (state_recall), which passes over a
// directory it cannot list. The re-lock passes its list down while no handle
// of the server's to the directory may delete it, which Windows's own opens
// need not share.
func TestStateOpensToReadListsAlone(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	mochi := `C:\ProgramData\Mochi`
	f, _ := state_relocked(t, state_descriptor(nil))
	f.hook = func(call string, path string) error {
		if call == "reopen" && path == mochi {
			return state_violation
		}
		return nil
	}
	if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err != nil {
		t.Fatalf("an ordinary start, another process holding %s without sharing reading: %v", mochi, err)
	}
	if access := f.accesses["open "+mochi]; access != state_control {
		t.Errorf("an ordinary start opened %s asking %#x, want %#x", mochi, access, uint32(state_control))
	}
	f = state_faked(t)
	state_world(f)
	if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err != nil {
		t.Fatal(err)
	}
	if access := f.accesses["open "+mochi]; access != state_control || f.accesses["reopen "+mochi]&state_reading == 0 {
		t.Errorf("a first lock opened %s asking %#x and again %#x, want only the second to list it", mochi, access, f.accesses["reopen "+mochi])
	}
	// The re-lock: no handle with the right to delete is open as the list is
	// passed down (state_fake's lock refuses one).
	f, _ = state_relocked(t, state_descriptor(nil)+"(A;OICI;RC;;;"+state_users+")")
	if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err != nil {
		t.Errorf("a re-lock: %v", err)
	}
	if !slices.Equal(f.locks, []string{state_unfinished(nil, state_redoing)}) {
		t.Errorf("locked with %q", f.locks)
	}
}

// TestStateOpeningReadsWhatItIs: an entry the server was refused, and that no
// listing named, was judged with nothing known of what it is, so a junction
// got the commands for a file or a directory, which act through it. What it
// is is read through an open asking only for its attributes first.
func TestStateOpeningReadsWhatItIs(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	f := state_faked(t)
	f.lay(world, true)
	junction := f.lay(world+`\.keep`, true)
	junction.reparse, junction.object.owner = true, state_mallory
	f.hook = func(call string, path string) error {
		if call == "read" && path == world+`\.keep` {
			return state_denial
		}
		return nil
	}
	top := f.handle(f.at(world))
	err := state_opening(f, top, ".keep", world+`\.keep`, 0, state_denial, judge)
	f.close(top)
	want := "refused: " + world + `\.keep is a link or another reparse point the server does not follow`
	var refused *state_refused
	if err == nil || err.Error() != want || !errors.As(err, &refused) || !refused.removed {
		t.Errorf("%v, want %q, to be moved out", err, want)
	}
}

// TestStateTopUnopened: a state directory the server cannot open was refused
// as not the server's, and its removal named, which would delete world.id
// and the ACME keys when it was the server's own, locked by its service while
// another account now runs it; and one that was a junction another account
// made got commands that act through it on what it leads to. A junction is
// told from the listing of the directory holding it, through an open asking
// only for its attributes, and removed as itself; any other is said to be
// one the running account may not be granted, with the remedy to run as one
// that is, its own owner and permissions reset only through icacls's /l.
func TestStateTopUnopened(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	cache := `C:\ProgramData\Mochi\acme`
	world := `C:\ProgramData\Mochi\world`
	want := "refused: " + cache + ` is a link or another reparse point the server does not follow; remove it, as itself, with: rmdir "` + cache + `", which leaves what it leads to as it is, then start Mochi World`
	// Read through an open asking only for its attributes, or, where even
	// that is refused, from the listing of the directory holding it.
	for _, denied := range [][]string{{"hold", "read"}, {"hold", "open", "read", "attributes"}} {
		f := state_faked(t)
		junction := f.lay(cache, true)
		junction.reparse, junction.object.owner = true, state_mallory
		f.hook = func(call string, path string) error {
			if path == cache && slices.Contains(denied, call) {
				return state_denial
			}
			return nil
		}
		if _, err := state_ready(f, cache, "[acme] cache", nil, state_ours, judge); err == nil || err.Error() != want {
			t.Errorf("a junction denying the server %q: %v, want %q", denied, err, want)
		}
	}
	// A start that is neither SYSTEM nor an elevated administrator may be one
	// the lock does not grant: it is told to run as one that is, and given
	// no command acting on the directory.
	f, _ := state_relocked(t, state_descriptor(nil))
	f.hook = func(call string, path string) error {
		if path == world && (call == "hold" || call == "open") {
			return state_denial
		}
		return nil
	}
	if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err == nil || err.Error() != state_unprivileged(world) {
		t.Errorf("a start without privilege: %v, want %q", err, state_unprivileged(world))
	}
}

// state_unprivileged is state_unopened's refusal of world for a start that is
// neither SYSTEM nor an elevated administrator.
func state_unprivileged(world string) string {
	return "refused: " + world + " cannot be opened by the account Mochi World runs as, which the lock may not grant; run Mochi World as its service, or elevated, then start it again"
}

// TestStateUnopenedReplaced: a state directory another account made first,
// with a list keeping SYSTEM and Administrators out, so its owner is never
// read, was refused with the commands that made Administrators its owner and
// gave it the lock's list; the next start then took the same object as
// locked, and any handle its maker opened while it could reached what the
// server wrote there. A start that is SYSTEM or an elevated administrator can
// open anything a lock made, so it moves one it cannot open out itself,
// naming no command on it, and the next start makes a new one, locked; but
// only at the server's own default path, since what it holds cannot be
// read: elsewhere it may be another account's own directory, named by
// mistake, and is left as it is, refused with no command.
func TestStateUnopenedReplaced(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	privileged := state_ours
	privileged.privileged, privileged.installed = true, world
	reason := " cannot be opened by SYSTEM or Administrators, as every lock lets them, so another account made it, or its owner changed it"
	closed := func(f *state_fake, path string) *state_node {
		top := f.lay(path, true)
		top.object.owner, top.object.protected = state_mallory, true
		top.object.entries = []state_entry{{identity: state_mallory, mask: 0x001F01FF, flags: 0x03}}
		f.hook = func(call string, at string) error {
			if at == path && (call == "hold" || call == "read" || call == "open" || call == "attributes") {
				return state_denial
			}
			return nil
		}
		return top
	}
	f := state_faked(t)
	top := closed(f, world)
	want := state_uprooted("refused: "+world+reason, state_shelter_test+`\0`)
	_, err := state_ready(f, world, "[world] data", nil, privileged, judge)
	if err == nil || err.Error() != want {
		t.Errorf("%v, want %q", err, want)
	}
	if err != nil && (strings.Contains(err.Error(), "icacls") || strings.Contains(err.Error(), "setowner")) {
		t.Errorf("the remedy acts on another account's directory: %v", err)
	}
	if f.at(state_shelter_test+`\0\world`) != top || f.at(world) != nil {
		t.Error("the server did not move it out")
	}
	f.hook = nil
	f.calls = nil
	if _, err := state_ready(f, world, "[world] data", nil, privileged, judge); err != nil {
		t.Errorf("the next start: %v", err)
	}
	if made := f.at(world); made == nil || made == top || !made.object.protected {
		t.Errorf("the next start kept %+v, want a new directory, locked", made)
	}
	state_called(t, f, "make "+world)
	// Anywhere else it is left as it is.
	cache := `C:\ProgramData\Mochi\acme`
	f = state_faked(t)
	top = closed(f, cache)
	want = state_spared_test("refused: "+cache+reason, "[acme] cache")
	if _, err := state_ready(f, cache, "[acme] cache", nil, privileged, judge); err == nil || err.Error() != want {
		t.Errorf("elsewhere: %v, want %q", err, want)
	}
	if f.at(cache) != top || f.at(state_shelter_test) != nil {
		t.Error("elsewhere, the server moved it out")
	}
}

// state_spared_test is reason, the refusal of a state directory another
// account owns that may be its own, named by mistake: left as it is, with no
// command.
func state_spared_test(reason string, key string) string {
	return reason + "; Mochi World moves no directory that may be another account's own: set " + key + " in world.conf to a directory of its own, or remove that one, then start Mochi World"
}

// TestStateForeignTopKept: a state directory another account owns, holding
// that account's own files under names the server does not write, as a
// setting naming the wrong directory would find, was moved whole into the
// holding directory before anything judged what it holds. It is refused,
// naming its owner, with no command, and left as it is; one holding nothing,
// or only names the server writes, is moved out as before.
func TestStateForeignTopKept(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	cache := `C:\ProgramData\Mochi\acme`
	bounds := state_bounds{ours: func(name string) bool { return state_written(name, nil) }}
	owned := "refused: " + cache + ` is owned by HOST\mallory (` + state_mallory + "), not " + state_trustees
	for _, c := range []struct {
		name  string
		holds map[string]string
		moved bool
	}{
		{"another account's documents", map[string]string{"report.docx": "an account's"}, false},
		{"its documents beside what the server writes", map[string]string{"world.id": "id", "report.docx": "an account's"}, false},
		{"nothing", nil, true},
		{"only what the server writes", map[string]string{"world.id": "id", ".keep": ""}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := state_faked(t)
			top := f.lay(cache, true)
			top.object.owner = state_mallory
			for name, content := range c.holds {
				f.file(cache+`\`+name, content).object.owner = state_mallory
			}
			want := state_spared_test(owned, "[acme] cache")
			if c.moved {
				want = state_uprooted(owned, state_shelter_test+`\0`)
			}
			if _, err := state_ready(f, cache, "[acme] cache", nil, bounds, judge); err == nil || err.Error() != want {
				t.Errorf("%v, want %q", err, want)
			}
			if moved := f.at(cache) == nil && f.at(state_shelter_test+`\0\acme`) == top; moved != c.moved {
				t.Errorf("moved %v, want %v", moved, c.moved)
			}
			if !c.moved && f.at(state_shelter_test) != nil {
				t.Error("a holding directory was made for nothing moved")
			}
		})
	}
}

// TestStateReservedTopKept: a directory state_reserves refuses as reserved,
// owned by another account, was moved whole into the holding directory
// before state_reserves judged it, whether it held anything or not. It is
// refused as reserved, with no command, and left as it is.
func TestStateReservedTopKept(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	data := `C:\ProgramData\Mochi\data`
	bounds := state_bounds{reserved: []state_reserved{{path: `\\?\C:\ProgramData\Mochi\data`, name: "mochi-server's data directory", reach: state_overlap}}}
	for _, holds := range []bool{true, false} {
		f := state_faked(t)
		top := f.lay(data, true)
		top.object.owner = state_mallory
		if holds {
			f.file(data+`\mochi.db`, "a server's").object.owner = state_mallory
		}
		_, err := state_ready(f, data, "[world] data", nil, bounds, judge)
		if err == nil || !strings.Contains(err.Error(), " is mochi-server's data directory, which the server does not lock; set [world] data in world.conf to a directory of its own") {
			t.Errorf("holding something %v: %v, want it refused as reserved", holds, err)
		}
		if f.at(data) != top || f.at(state_shelter_test) != nil {
			t.Errorf("holding something %v: the server moved it out", holds)
		}
	}
}

// TestStateContended: the service and an interactive run starting at once
// both found the directory never locked, each made its own new directory, and
// both carried out of the same old one, so world.id or an ACME key could end
// up in the one that lost and was then removed. The state directory, and the
// new directory a first lock makes, are held from the moment they are opened
// or made so that no other handle may delete or rename them; a second start
// meanwhile is refused at once and changes nothing, and the first finishes.
func TestStateContended(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	for _, at := range []string{"seal " + world, "create " + state_new + `\world.id`, "rename " + world, "seal " + world + " again", "lock " + world} {
		t.Run(at, func(t *testing.T) {
			f := state_faked(t)
			nodes := state_world(f)
			relock := at == "lock "+world
			if relock {
				f, nodes = state_relocked(t, state_descriptor(nil)+"(A;OICI;RC;;;"+state_users+")")
			}
			second, seen, inside := error(nil), 0, false
			f.hook = func(call string, path string) error {
				if inside || call+" "+path != strings.TrimSuffix(at, " again") {
					return nil
				}
				if seen++; strings.HasSuffix(at, " again") && seen < 3 {
					return nil
				}
				inside = true
				defer func() { inside = false }()
				calls := len(f.calls)
				_, second = state_ready(f, world, "[world] data", nil, state_ours, judge)
				for _, call := range f.calls[calls:] {
					if state_changing(call) {
						t.Errorf("the second start changed something: %s", call)
					}
				}
				f.hook = nil
				return nil
			}
			if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err != nil {
				t.Fatalf("the first start: %v", err)
			}
			if second == nil || !strings.Contains(second.Error(), "such as another start of Mochi World") {
				t.Errorf("the second start: %v, want it refused", second)
			}
			if relock {
				if f.at(world+`\world.id`) != nodes["world.id"] {
					t.Error("a re-lock replaced what it holds")
				}
				return
			}
			state_replaced(t, f, world, nodes, nil)
		})
	}
	// A look-alike another account holds open, so that the server cannot
	// open it to delete or rename it, does not stop the start.
	f := state_faked(t)
	nodes := state_world(f)
	planted := f.lay(`C:\ProgramData\Mochi\world~new-planted`, true)
	planted.object.owner = state_mallory
	parent := f.handle(f.at(`C:\ProgramData\Mochi`))
	held, err := f.hold(parent, "world~new-planted", state_control|state_delete)
	f.close(parent)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err != nil {
		t.Errorf("a look-alike held open: %v", err)
	}
	f.close(held)
	state_replaced(t, f, world, nodes, nil)
}

// TestStateTopRefused: a state directory another process holds open, or that
// the server cannot open, was refused with the bare error the open gave. The
// one held is said to be held, by another start or by a program whose current
// directory is in it; one the server cannot open is its own, locked for
// another account, more likely than another account's, and never named for
// removal.
func TestStateTopRefused(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	for _, c := range []struct {
		fail error
		want string
	}{
		{state_violation, "refused: " + world + " is held open by another process, such as another start of Mochi World, or a command prompt or other program whose current directory it is; stop or close that, or restart the computer, then start Mochi World"},
		{state_denial, state_unprivileged(world)},
	} {
		f := state_faked(t)
		state_world(f)
		f.hook = func(call string, path string) error {
			if path == world && (call == "hold" || call == "open") {
				return c.fail
			}
			return nil
		}
		if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err == nil || err.Error() != c.want {
			t.Errorf("%v, want %q", err, c.want)
		}
	}
}

// TestStateStoppedBetweenSteps: Windows refuses to stop a service still
// starting, and a long first lock kept it starting, so a repair, an upgrade
// or sc stop failed. The service now runs, accepting a stop, before the lock;
// a stop asked for at any point of a lock ends it at the next step, the start
// reporting it stopped, and the next start finishes the lock from there. A
// stop asked for before the lock changes nothing.
func TestStateStoppedBetweenSteps(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	halted := state_halted
	t.Cleanup(func() { state_halted = halted })
	stopping := false
	state_halted = func() bool { return stopping }
	f := state_faked(t)
	state_world(f)
	if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err != nil {
		t.Fatal(err)
	}
	stopped := 0
	for stop := 1; stop <= len(f.calls); stop++ {
		t.Run(fmt.Sprintf("at %s, call %d", f.calls[stop-1], stop), func(t *testing.T) {
			f := state_faked(t)
			nodes := state_world(f)
			stopping = false
			count := 0
			f.hook = func(string, string) error {
				if count++; count == stop {
					stopping = true
				}
				return nil
			}
			_, err := state_ready(f, world, "[world] data", nil, state_ours, judge)
			if err != nil && !errors.Is(err, state_stopped) {
				t.Fatalf("%v, want the lock stopped or done", err)
			}
			if err != nil {
				stopped++
			}
			f.hook, stopping = nil, false
			if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err != nil {
				t.Fatalf("the next start: %v", err)
			}
			state_replaced(t, f, world, nodes, nil)
		})
	}
	if stopped == 0 {
		t.Error("no stop ended the lock")
	}
	// Asked before the lock begins: nothing changes.
	f = state_faked(t)
	state_world(f)
	stopping = true
	if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); !errors.Is(err, state_stopped) {
		t.Errorf("a stop before the lock: %v, want it stopped", err)
	}
	for _, call := range f.calls {
		if state_changing(call) {
			t.Errorf("a stop before the lock changed something: %s", call)
		}
	}
}

// TestStateResumedJudgedFirst: a first lock interrupted once its new
// directory was made went on, at the next start, without judging what the
// old directory held now before it gave the old one its list; it is judged
// as a first lock judges it, a name the server does not write in it refused
// before anything changes.
func TestStateResumedJudgedFirst(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	f := state_faked(t)
	f.lay(world, true)
	f.file(world+`\world.id`, "id")
	f.hook = func(call string, path string) error {
		if call == "seal" && path == world {
			return errors.New("interrupted")
		}
		return nil
	}
	bounds := state_bounds{ours: func(name string) bool { return state_written(name, nil) }}
	if _, err := state_ready(f, world, "[world] data", nil, bounds, judge); err == nil || !strings.Contains(err.Error(), "interrupted") {
		t.Fatalf("%v, want the interruption", err)
	}
	f.hook = nil
	if f.at(state_new) == nil {
		t.Fatal("no new directory was made")
	}
	f.file(world+`\report.docx`, "an account's").object.owner = state_mallory
	f.calls = nil
	want := state_unnamed(world, world+`\report.docx`, `HOST\mallory (`+state_mallory+")")
	if _, err := state_ready(f, world, "[world] data", nil, bounds, judge); err == nil || !strings.HasSuffix(err.Error(), want) {
		t.Errorf("%v, want %q", err, want)
	}
	for _, call := range f.calls {
		if state_changing(call) {
			t.Errorf("changed before the refusal: %s", call)
		}
	}
}

// TestStateGrantedBelowRefused: an ordinary start checked only the top level,
// so an entry an administrator gave another account below it, as Explorer's
// "Continue to permanently get access" does on world\acme, was never seen. The
// whole tree is judged at every start, and such an entry refused with the
// command that removes it.
func TestStateGrantedBelowRefused(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	administrator := "S-1-5-21-1004336348-1177238915-682003330-500"
	f, _ := state_relocked(t, state_descriptor(nil))
	acme := f.at(world + `\acme`)
	acme.object.entries = append(acme.object.entries, state_entry{identity: administrator, mask: 0x001F01FF, flags: 0x03})
	want := "cannot secure " + world + ": refused: " + world + `\acme gives ` + administrator + ` rights of its own, which the lock leaves in place; remove what it grants them from an elevated command prompt with: icacls "` + world + `\acme" /remove:g *` + administrator + " /l, then start Mochi World"
	if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err == nil || err.Error() != want {
		t.Errorf("%v, want %q", err, want)
	}
	if len(f.locks) != 0 || len(f.seals) != 0 {
		t.Errorf("locked with %q, %q", f.locks, f.seals)
	}
}

// TestStateTied: the reserved directories were resolved through whatever
// junction was on the way, and any account may make ProgramData\Mochi\data a
// junction where mochi-server is not installed, or where its installer made
// the directory, owned by Administrators, but mochi-server has not locked it
// yet, since ProgramData's entries let Users write to it, which is all
// setting a junction takes. A reparse point on the way is followed only when
// an account the rules trust owns it, and neither it nor the directory
// holding it lets any other account write to it, change it or replace it.
func TestStateTied(t *testing.T) {
	judge := state_judging([]string{"S-1-5-80-1661659987-495270483-775816929-3625283894-1544851028"}, state_names_of)
	junction := func(owner string, entries ...state_entry) state_object {
		return state_object{attributes: ini_directory | ini_reparse, persistent: true, owner: owner, protected: true, entries: append([]state_entry{{identity: "S-1-5-18", mask: 0x001F01FF, flags: 0x03}}, entries...)}
	}
	parent := state_object{attributes: ini_directory, persistent: true, owner: "S-1-5-18", entries: []state_entry{{identity: "S-1-5-18", mask: 0x001F01FF, flags: 0x03}}}
	open := parent
	open.entries = append(slices.Clone(open.entries), state_entry{identity: state_users, mask: state_children})
	owned := parent
	owned.owner = state_mallory
	for _, c := range []struct {
		name   string
		object state_object
		above  state_object
		want   bool
	}{
		{"Administrators', closed to every other account", junction("S-1-5-32-544"), parent, true},
		{"the service's own, closed", junction("S-1-5-80-1661659987-495270483-775816929-3625283894-1544851028"), parent, true},
		{"another account's", junction(state_mallory), parent, false},
		{"Administrators', which Users may write to, as what ProgramData passes down lets them", junction("S-1-5-32-544", state_entry{identity: state_users, mask: 0x00000116, flags: state_inherited | 0x02}), parent, false},
		{"Administrators', whose attributes Users may set", junction("S-1-5-32-544", state_entry{identity: state_users, mask: state_write_attributes}), parent, false},
		{"Administrators', which Users may delete", junction("S-1-5-32-544", state_entry{identity: state_users, mask: state_delete}), parent, false},
		{"Administrators', in a directory letting Users delete what it holds", junction("S-1-5-32-544"), open, false},
		{"Administrators', in a directory another account owns, which it may give itself the right to delete what it holds", junction("S-1-5-32-544"), owned, false},
		{"on a volume that keeps no owners", state_object{attributes: ini_directory | ini_reparse}, parent, false},
		{"with no access list", state_object{attributes: ini_directory | ini_reparse, persistent: true, owner: "S-1-5-32-544", null: true}, parent, false},
	} {
		if got := state_tied(c.object, c.above, judge); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// TestIniExamine: world.conf at the installer's path, the default beside it,
// and a [tls] file, are reached by a walk of their directory from its
// volume's root and opened relative to its handle, and refused when another
// account may write to one, replace it or planted it, as well as when it is
// a directory, a link or has other names. A missing file or directory is
// fs.ErrNotExist, and nothing is made.
func TestIniExamine(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	path := `C:\ProgramData\Mochi\world.conf`
	mallory := `HOST\mallory (` + state_mallory + ")"
	// One the server's accounts own refused where it is gets a new object
	// as its remedy, never the same one with its permissions put right,
	// which keeps a handle another account opened to write to it, or its
	// other names: moved by the server where no other account can change
	// it, and copied back, nothing at its path deleted or renamed, since
	// the account may put a junction there.
	renewed := "; " + state_kept_test(path)
	for _, c := range []struct {
		name string
		lay  func(f *state_fake)
		want string // "" when accepted
	}{
		{"the installer's", func(f *state_fake) { f.file(path, "") }, ""},
		{"another account may write to it", func(f *state_fake) {
			node := f.file(path, "")
			node.object.entries = append(node.object.entries, state_entry{identity: "S-1-1-0", mask: 0x001F01FF, flags: state_inherited})
		}, "refused: " + path + " lets S-1-1-0 delete it, change its permissions, take ownership of it, write to it and append to it" + renewed},
		{"no access list", func(f *state_fake) { f.file(path, "").object.null = true }, "refused: " + path + " has no access list, which lets every account do anything to it" + renewed},
		// Moved by the server into a directory of its own beside it, where its
		// maker can no longer change it before it is checked and copied back.
		{"another account's", func(f *state_fake) { f.file(path, "").object.owner = state_mallory }, state_relocated(path, mallory)},
		// A hard link has the owner of the file it names: one another account
		// gave world.conf is the operator's file, refused where it is, never
		// moved out.
		{"a file with other names", func(f *state_fake) { f.file(path, "").links = 2 }, "refused: " + path + " has other names (hard links)" + renewed},
		{"another account's with other names", func(f *state_fake) {
			node := f.file(path, "")
			node.links, node.object.owner = 2, state_mallory
		}, state_relocated(path, mallory)},
		{"a link", func(f *state_fake) { f.file(path, "").reparse = true }, "refused: " + path + ` is a link or a junction; remove the link with: del "` + path + `", which leaves what it leads to as it is, and put the file itself there, or point the setting that named it at the file it leads to; then start Mochi World`},
		{"a directory", func(f *state_fake) { f.lay(path, true).object.entries = nil }, "refused: " + path + " is a directory"},
		{"a junction on the way", func(f *state_fake) { f.file(path, ""); f.at(`C:\ProgramData\Mochi`).reparse = true }, `refused: C:\ProgramData\Mochi is a link or a junction`},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := state_faked(t)
			c.lay(f)
			err := ini_examine(f, path, ini_examination{}, judge)
			if c.want == "" && err != nil {
				t.Errorf("refused: %v", err)
			} else if c.want != "" && (err == nil || err.Error() != c.want) {
				t.Errorf("%v, want %q", err, c.want)
			}
			state_called(t, f, `root C:\`, `open C:\ProgramData`, `open C:\ProgramData\Mochi`)
			if strings.Contains(c.want, "Mochi World moved it") {
				if f.at(path) != nil || f.at(state_shelter_test+`\0\world.conf`) == nil {
					t.Error("the server did not move it out")
				}
				if err := ini_examine(f, path, ini_examination{}, judge); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("the next start: %v, want it gone", err)
				}
			} else if c.want != "" && (f.at(path) == nil || f.at(state_shelter_test) != nil) {
				t.Error("moved out what is refused where it is")
			}
		})
	}
	// A [tls] file refused where it is is copied into the [world] data
	// directory locked at this start, the setting pointed at the copy; its
	// default too is copied by the server where no other account can change
	// it.
	data := `C:\ProgramData\Mochi\world`
	for _, c := range []struct {
		path   string
		use    ini_examination
		remedy string
	}{
		{`C:\ProgramData\Mochi\yourdomain.pem`, ini_examination{served: true, restore: data},
			`copy it into the [world] data directory from an elevated command prompt with: copy "C:\ProgramData\Mochi\yourdomain.pem" "` + data + `\yourdomain.pem", check what the copy holds, and point the [tls] setting that named it at the copy, then start Mochi World`},
		{`C:\ProgramData\Mochi\yourdomain.pem`, ini_examination{served: true},
			"copy it from an elevated command prompt into a directory only SYSTEM, Administrators and the server's accounts can read, check what the copy holds, and point the [tls] setting that named it at the copy, then start Mochi World"},
		{path + ".default", ini_examination{}, state_kept_test(path + ".default")},
	} {
		for _, links := range []bool{false, true} {
			f := state_faked(t)
			f.lay(data, true)
			node := f.file(c.path, "")
			reason := "refused: " + c.path + " lets S-1-1-0 delete it, change its permissions, take ownership of it, write to it and append to it"
			if links {
				node.links, reason = 2, "refused: "+c.path+" has other names (hard links)"
			} else {
				node.object.entries = append(node.object.entries, state_entry{identity: "S-1-1-0", mask: 0x001F01FF, flags: state_inherited})
			}
			want := reason + "; " + c.remedy
			if err := ini_examine(f, c.path, c.use, judge); err == nil || err.Error() != want {
				t.Errorf("%s, other names %v: %v, want %q", c.path, links, err, want)
			}
		}
	}
	for _, missing := range []string{path, `C:\ProgramData\Other\world.conf`} {
		f := state_faked(t)
		if err := ini_examine(f, missing, ini_examination{}, judge); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: %v, want fs.ErrNotExist", missing, err)
		}
		for _, call := range f.calls {
			if strings.HasPrefix(call, "make ") || strings.HasPrefix(call, "create ") {
				t.Errorf("%s: %s", missing, call)
			}
		}
	}
}

// TestIniFrozenHeldOpenForWriting: what a configured file moved held is
// copied beside it through a handle sharing only reading (freeze), so no
// process writes to it during the copy. One another process still holds open
// for writing refuses that open, and a copy that saw it change all the same,
// through a view mapped before, fails as held: no copy is left either way,
// and the refusal says why and has the file written anew, never copied.
func TestIniFrozenHeldOpenForWriting(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	path := `C:\ProgramData\Mochi\world.conf`
	place := state_shelter_test + `\0`
	moved := place + `\world.conf`
	mallory := `HOST\mallory (` + state_mallory + ")"
	uncopied := "another process held it open for writing, so no copy of it could be made: "
	for _, c := range []struct {
		name string
		lay  func(f *state_fake)
		want string
	}{
		{"another account's", func(f *state_fake) { f.file(path, "[world]\n").object.owner = state_mallory },
			"refused: " + path + " is owned by " + mallory + ", not " + state_trustees + "; Mochi World moved it into " + place + ", which only SYSTEM, Administrators and the server's accounts can change: " + state_delete_test(place) + "; or if you put it there yourself, " + uncopied + "write " + path + " anew from an elevated command prompt, which makes Administrators its owner, with what it should hold, " + state_unchanged + "; then start Mochi World"},
		{"the server's, open to another account", func(f *state_fake) {
			node := f.file(path, "[world]\n")
			node.object.entries = append(node.object.entries, state_entry{identity: "S-1-1-0", mask: 0x001F01FF, flags: state_inherited})
		}, "refused: " + path + " lets S-1-1-0 delete it, change its permissions, take ownership of it, write to it and append to it; Mochi World moved what was there into " + place + ", which only SYSTEM, Administrators and the server's accounts can change, but " + uncopied + "write " + path + " anew from an elevated cmd prompt with what it should hold; then start Mochi World"},
	} {
		for _, held := range []string{"freeze", "copy"} {
			t.Run(c.name+" "+held, func(t *testing.T) {
				f := state_faked(t)
				c.lay(f)
				f.hook = func(call string, at string) error {
					if call == held && at == moved {
						return state_violation
					}
					return nil
				}
				if err := ini_examine(f, path, ini_examination{}, judge); err == nil || err.Error() != c.want {
					t.Errorf("THE POINT: %v, want %q", err, c.want)
				}
				if f.at(moved) == nil {
					t.Error("the server did not move it out")
				}
				if f.at(moved+"-checked") != nil {
					t.Error("THE POINT: a copy of a file held open for writing was left")
				}
			})
		}
	}
	// CONTROL: let go, it is copied, through the handle sharing only reading.
	f := state_faked(t)
	f.file(path, "[world]\n").object.owner = state_mallory
	if err := ini_examine(f, path, ini_examination{}, judge); err == nil || err.Error() != state_relocated(path, mallory) {
		t.Errorf("CONTROL: %v, want %q", err, state_relocated(path, mallory))
	}
	if copied := f.at(moved + "-checked"); copied == nil || copied.content != "[world]\n" || !slices.Contains(f.calls, "freeze "+moved) {
		t.Errorf("CONTROL: the copy is %+v, calls %q; want what it held, read through freeze", copied, f.calls)
	}
}

// TestIniExamineExposedConfigurationMoved: world.conf the server's accounts
// own, whose own list lets Users delete it and write to it, was refused with
// a rename, then a copy back from the renamed name, in ProgramData\Mochi,
// where Users can make anything, so the copy's source could be made a
// junction to the locked state directory; and then kept where it was, with
// a del of its path, which that account could make a junction first, for
// the operator's elevated del to empty what it leads to. The server moves it
// itself, as itself, into a directory of its own in the holding directory,
// and the remedy only copies it back from there, deleting and renaming
// nothing at its path.
func TestIniExamineExposedConfigurationMoved(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	path := `C:\ProgramData\Mochi\world.conf`
	f := state_faked(t)
	conf := f.file(path, "[world]\n")
	conf.object.owner = "S-1-5-32-544"
	conf.object.entries = append(conf.object.entries, state_entry{identity: state_users, mask: state_delete | state_write})
	want := "refused: " + path + ` lets BUILTIN\Users (` + state_users + ") delete it and write to it; " + state_kept_test(path)
	err := ini_examine(f, path, ini_examination{}, judge)
	if err == nil || err.Error() != want {
		t.Errorf("%v, want %q", err, want)
	}
	if err != nil && (strings.Contains(err.Error(), "del ") || strings.Contains(err.Error(), "ren ") || strings.Contains(err.Error(), "rmdir ")) {
		t.Errorf("the remedy deletes or renames something: %v", err)
	}
	if f.at(path) != nil {
		t.Error("it was left where it is")
	}
	if f.at(state_shelter_test+`\0\world.conf`) != conf {
		t.Errorf("the place holds %+v, want the file itself", f.at(state_shelter_test+`\0\world.conf`))
	}
	// The original keeps its own list and every handle open to it, through
	// which that account could change it after the operator checked it:
	// what is checked and copied back is a copy the server made beside it,
	// with the place's list alone.
	frozen := f.at(state_shelter_test + `\0\world.conf-checked`)
	if frozen == nil || frozen == conf || frozen.content != "[world]\n" {
		t.Errorf("the copy to check is %+v, want a new file holding what it held", frozen)
	} else if !slices.Equal(frozen.object.entries, state_passed(f.at(state_shelter_test+`\0`), false)) || slices.ContainsFunc(frozen.object.entries, func(entry state_entry) bool { return entry.identity == state_users }) {
		t.Errorf("the copy to check carries %+v, want the place's list alone", frozen.object.entries)
	}
}

// TestIniExamineSwappedBeforeMove: world.conf, the server's accounts' own,
// whose list lets Users delete it, swapped by such an account for a
// junction between the judgement and the server's move, was moved as
// itself, and the refusal still named a copy from it back to the
// installer's path, which with a directory as its source copies what that
// leads to. Only a regular file moved is copied, and only its copy named;
// otherwise the refusal says what was moved and where, naming no copy.
func TestIniExamineSwappedBeforeMove(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	path := `C:\ProgramData\Mochi\world.conf`
	f := state_faked(t)
	conf := f.file(path, "[world]\n")
	conf.object.owner = "S-1-5-32-544"
	conf.object.entries = append(conf.object.entries, state_entry{identity: state_users, mask: state_delete | state_write})
	var junction *state_node
	f.hook = func(call string, at string) error {
		if call == "make" && strings.Contains(at, state_sheltered) && junction == nil {
			delete(f.at(`C:\ProgramData\Mochi`).children, "world.conf")
			junction = f.lay(path, true)
			junction.reparse, junction.object.owner = true, state_mallory
		}
		return nil
	}
	place := state_shelter_test + `\0`
	want := "refused: " + path + ` lets BUILTIN\Users (` + state_users + ") delete it and write to it; Mochi World moved what was there into " + place +
		", which only SYSTEM, Administrators and the server's accounts can change, but it was not a regular file, or could not be copied, so no copy is named: write " + path + " anew from an elevated cmd prompt with what it should hold; then start Mochi World"
	err := ini_examine(f, path, ini_examination{}, judge)
	if err == nil || err.Error() != want {
		t.Errorf("%v, want %q", err, want)
	}
	if err != nil && strings.Contains(err.Error(), "copy \"") {
		t.Errorf("a copy is named: %v", err)
	}
	if f.at(place+`\world.conf`) != junction || f.at(place+`\world.conf-checked`) != nil {
		t.Error("the junction was not moved as itself, or was copied")
	}
}

// TestIniExamineRestoresIntoData: a [tls] key or certificate another
// account planted, moved out, was to be copied back to its configured path,
// where any account may read the key, and where a junction put there before
// the copy takes it. It is copied into the [world] data directory, which no
// other account can read or change, and the [tls] setting pointed at the
// copy; world.conf still goes back to its own path (TestIniExamine).
func TestIniExamineRestoresIntoData(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	path := `C:\ProgramData\Mochi\yourdomain.key`
	data := `C:\ProgramData\Mochi\world`
	place := state_shelter_test + `\0`
	want := "refused: " + path + ` is owned by HOST\mallory (` + state_mallory + "), not " + state_trustees + "; Mochi World moved it into " + place +
		", which only SYSTEM, Administrators and the server's accounts can change: " + state_delete_test(place) +
		"; or if you put it there yourself, check \"" + place + `\yourdomain.key-checked", the copy Mochi World made of what it held, then copy that into the [world] data directory from an elevated command prompt with: copy "` + place + `\yourdomain.key-checked" "` + data + `\yourdomain.key", and point the [tls] setting that named it at that copy; then start Mochi World`
	for _, secret := range []bool{true, false} {
		f := state_faked(t)
		planted := f.file(path, "planted")
		planted.object.owner = state_mallory
		f.lay(data, true)
		err := ini_examine(f, path, ini_examination{served: true, secret: secret, restore: data}, judge)
		if err == nil || err.Error() != want {
			t.Errorf("secret %v: %v, want %q", secret, err, want)
		}
		// What is copied is a copy the server made, which takes the place's
		// list alone, never what was moved, which keeps its owner, its list
		// and every handle open to it (#544).
		if frozen := f.at(place + `\yourdomain.key-checked`); frozen == nil || frozen == planted || frozen.content != "planted" || !judge.trusted(frozen.object.owner) {
			t.Errorf("secret %v: the copy to check is %+v, want a new file of the server's holding what it held", secret, frozen)
		}
		if err != nil && strings.Contains(err.Error(), `"`+path+`"`) {
			t.Errorf("secret %v: the remedy copies it back to its path: %v", secret, err)
		}
	}
	// A name taken there, as by the ACME cache's entry for a host when it
	// shares the directory, is never offered for overwrite: the copy is
	// named one free.
	f := state_faked(t)
	f.file(path, "").object.owner = state_mallory
	f.lay(data, true)
	f.file(data+`\yourdomain.key`, "the cache's")
	f.file(data+`\yourdomain-1.key`, "another")
	taken := strings.Replace(want, data+`\yourdomain.key`, data+`\yourdomain-2.key`, 1)
	if err := ini_examine(f, path, ini_examination{served: true, secret: true, restore: data}, judge); err == nil || err.Error() != taken {
		t.Errorf("with the name taken: %v, want %q", err, taken)
	}
	// With no [world] data directory locked at this start, as on a volume
	// that keeps no access lists, no copy into it is named.
	f = state_faked(t)
	f.file(path, "").object.owner = state_mallory
	unlocked := "refused: " + path + ` is owned by HOST\mallory (` + state_mallory + "), not " + state_trustees + "; Mochi World moved it into " + place +
		", which only SYSTEM, Administrators and the server's accounts can change: " + state_delete_test(place) +
		"; or if you put it there yourself, check \"" + place + `\yourdomain.key-checked", the copy Mochi World made of what it held, then copy that from an elevated command prompt into a directory only SYSTEM, Administrators and the server's accounts can read, and point the [tls] setting that named it at that copy; then start Mochi World`
	if err := ini_examine(f, path, ini_examination{served: true, secret: true}, judge); err == nil || err.Error() != unlocked {
		t.Errorf("with no directory locked: %v, want %q", err, unlocked)
	}
	// With no copy made, nothing is copied: the operator copies a file of
	// their own, as world.conf is written anew.
	for _, configured := range []string{path, `C:\ProgramData\Mochi\world.conf`} {
		f = state_faked(t)
		f.file(configured, "").object.owner = state_mallory
		f.lay(data, true)
		f.hook = func(call string, _ string) error {
			if call == "create" {
				return state_denial
			}
			return nil
		}
		use := ini_examination{restore: data}
		remedy := "write " + configured + " anew from an elevated command prompt, which makes Administrators its owner, with what it should hold, " + state_unchanged
		if configured == path {
			use.served, use.secret = true, true
			remedy = "copy the file it should be from an elevated command prompt into a directory only SYSTEM, Administrators and the server's accounts can read, such as the [world] data directory, and point the [tls] setting that named it at that copy, " + state_unchanged
		}
		uncopied := "refused: " + configured + ` is owned by HOST\mallory (` + state_mallory + "), not " + state_trustees + "; Mochi World moved it into " + place +
			", which only SYSTEM, Administrators and the server's accounts can change: " + state_delete_test(place) + "; or if you put it there yourself, " + remedy + "; then start Mochi World"
		if err := ini_examine(f, configured, use, judge); err == nil || err.Error() != uncopied {
			t.Errorf("%s with no copy made: %v, want %q", configured, err, uncopied)
		}
	}
}

// TestIniExamineOwnFileKept: a [tls] key a setting names by mistake, another
// account's own file in a directory where no other account can make
// anything, so it cannot have been planted, was moved by the server all the
// same, and world.conf or its default likewise. Such a file is refused,
// naming its owner, with no command, and left as it is; one in a directory
// another account can make files in is moved, as before. The remedy said to
// replace it with a copy of the operator's own, which copied over it keeps
// the other account's object, its owner, list and open handles, empties
// that account's file and lets it read the operator's key: it names only a
// file of the operator's own elsewhere, never over this one.
func TestIniExamineOwnFileKept(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	parsed := state_parsed(state_descriptor(nil))
	data := `C:\ProgramData\Mochi\world`
	for _, c := range []struct {
		name   string
		use    ini_examination
		remedy string
	}{
		{"service.pem", ini_examination{served: true, secret: true, restore: data},
			"copy a file of your own from an elevated command prompt into the [world] data directory, " + data + ", never over this one, and point the [tls] setting that named it at that copy"},
		{"service.pem", ini_examination{served: true, secret: true},
			"copy a file of your own from an elevated command prompt into a directory only SYSTEM, Administrators and the server's accounts can read, never over this one, and point the [tls] setting that named it at that copy"},
		// world.conf is judged only at the installer's path, which every
		// upgrade names to the service again: renamed aside and written
		// anew there, never named elsewhere with -f, where nothing judges it.
		{"world.conf", ini_examination{},
			`rename it aside and write a new one from an elevated command prompt, which makes Administrators its owner, never over this one, with: ren "C:\Keys\world.conf" "world.conf-replaced-0", then: copy "C:\Keys\world.conf-replaced-0" "C:\Keys\world.conf", and check what the copy holds`},
		{"world.conf.Default", ini_examination{},
			`write C:\Keys\world.conf yourself from an elevated command prompt, which makes Administrators its owner, and Mochi World reads it and leaves this one as it is`},
	} {
		f := state_faked(t)
		keys := f.lay(`C:\Keys`, true)
		keys.object.owner, keys.object.entries, keys.object.protected = "S-1-5-32-544", parsed.entries, true
		path := `C:\Keys\` + c.name
		key := f.file(path, "-----BEGIN PRIVATE KEY-----")
		key.object.owner = state_mallory
		key.object.entries = []state_entry{{identity: state_mallory, mask: 0x001F01FF}}
		want := "refused: " + path + ` is owned by HOST\mallory (` + state_mallory + "), not " + state_trustees +
			"; Mochi World moves no file another account may keep as its own: " + c.remedy + ", then start Mochi World"
		err := ini_examine(f, path, c.use, judge)
		if err == nil || err.Error() != want {
			t.Errorf("%s, served %v: %v, want %q", c.name, c.use.served, err, want)
		}
		if err != nil && (strings.Contains(err.Error(), "replace it") || strings.Contains(err.Error(), `"`+path+`"`) && !strings.Contains(err.Error(), "ren \""+path+"\"")) {
			t.Errorf("%s: the remedy writes over the file another account owns: %v", c.name, err)
		}
		if err != nil && (strings.Contains(err.Error(), "-f ") || strings.Contains(err.Error(), "sc.exe")) {
			t.Errorf("%s: the remedy names a configuration elsewhere, which nothing judges: %v", c.name, err)
		}
		if f.at(path) != key || f.at(`C:\Keys\`+state_sheltered+state_unique_test) != nil {
			t.Errorf("%s, served %v: the server moved it out", c.name, c.use.served)
		}
		// Where another account can make a file, it could have been planted.
		keys.object.entries = append(keys.object.entries, state_entry{identity: state_users, mask: state_write})
		if err := ini_examine(f, path, c.use, judge); err == nil || !strings.Contains(err.Error(), "; Mochi World moved it into ") {
			t.Errorf("%s, served %v, in a directory others can add to: %v, want it moved", c.name, c.use.served, err)
		}
	}
}

// TestStatePlantableReadsDenials: a folder whose own entry denies Users
// adding files, ahead of the inherited entry that grants it, lets no such
// account plant a file there, as the access check reads the entries in
// order; state_plantable read the grant alone and said it could. A denial
// counts for the same account, Everyone or Authenticated Users, for the
// right it names, and only before the grant.
func TestStatePlantableReadsDenials(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	grant := state_entry{identity: state_users, mask: 0x00000116, flags: state_inherited}
	system := state_entry{identity: "S-1-5-18", mask: 0x001F01FF, flags: state_inherited}
	for _, c := range []struct {
		name      string
		entries   []state_entry
		plantable bool
	}{
		{"Users denied adding files first", []state_entry{{identity: state_users, mask: state_write, kind: 0x01}, system, grant}, false},
		{"Everyone denied it first", []state_entry{{identity: "S-1-1-0", mask: state_write, kind: 0x01}, system, grant}, false},
		{"Authenticated Users denied it first", []state_entry{{identity: "S-1-5-11", mask: state_write, kind: 0x01}, system, grant}, false},
		{"denied with a generic right", []state_entry{{identity: state_users, mask: 0x40000000, kind: 0x01}, system, grant}, false},
		{"no denial", []state_entry{system, grant}, true},
		{"denied after the grant", []state_entry{system, grant, {identity: state_users, mask: state_write, kind: 0x01}}, true},
		{"denied another right", []state_entry{{identity: state_users, mask: state_append, kind: 0x01}, system, grant}, true},
		{"denied to another account", []state_entry{{identity: state_mallory, mask: state_write, kind: 0x01}, system, grant}, true},
		{"denied only to what is made inside", []state_entry{{identity: state_users, mask: state_write, kind: 0x01, flags: state_beneath | 0x03}, system, grant}, true},
		{"an entry before it that denies nothing", []state_entry{{identity: state_users, mask: state_write, kind: 0x02}, system, grant}, true},
		{"denied adding files, not changing the list", []state_entry{{identity: state_users, mask: state_write, kind: 0x01}, system, {identity: state_users, mask: state_write | state_permissions, flags: state_inherited}}, true},
	} {
		above := state_object{persistent: true, owner: "S-1-5-32-544", entries: c.entries}
		if got := state_plantable(above, judge); got != c.plantable {
			t.Errorf("%s: plantable %v, want %v", c.name, got, c.plantable)
		}
	}
}

// TestIniExamineReloadMovesNothing: a [tls] reload while the server ran
// moved a file another account now owns, reported only as a warning, so the
// next renewal was moved away again. A reload refuses, naming the owner, and
// moves nothing; the pair loaded before is kept (TestCertificateChecked).
func TestIniExamineReloadMovesNothing(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	path := `C:\ProgramData\Mochi\yourdomain.key`
	f := state_faked(t)
	key := f.file(path, "")
	key.object.owner = state_mallory
	want := "refused: " + path + ` is owned by HOST\mallory (` + state_mallory + "), not " + state_trustees
	if err := ini_examine(f, path, ini_examination{served: true, secret: true, restore: `C:\ProgramData\Mochi\world`, running: true}, judge); err == nil || err.Error() != want {
		t.Errorf("%v, want %q", err, want)
	}
	if f.at(path) != key || f.at(state_shelter_test) != nil {
		t.Error("a reload moved it out")
	}
}

// TestStateShelterNeverReused: a move that failed left the directory made
// for it empty, and the next move went into it, so a refusal saying it
// moved one thing there could later find another there; one empty
// directory was left for every failed move. The directory is deleted when
// its move fails, and every move gets a new one (TestStateShelterFoundByItsList).
func TestStateShelterNeverReused(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	f, _ := state_relocked(t, state_descriptor(nil))
	f.at(world + `\world.id`).object.owner = state_mallory
	failing := true
	f.hook = func(call string, _ string) error {
		if call == "relocate" && failing {
			return errors.New("the disk is full")
		}
		return nil
	}
	if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err == nil || !strings.Contains(err.Error(), "could not move it into "+state_shelter_test+`\0 (`) {
		t.Fatalf("the failed move: %v", err)
	}
	if shelter := f.at(state_shelter_test); shelter == nil || len(shelter.children) != 0 {
		t.Errorf("the failed move left %+v, want the holding directory empty", shelter)
	}
	failing = false
	want := "cannot secure " + world + ": " + state_outside(world+`\world.id`, `it is owned by HOST\mallory (`+state_mallory+")")
	if _, err := state_ready(f, world, "[world] data", nil, state_ours, judge); err == nil || err.Error() != want {
		t.Errorf("the next move: %v, want %q", err, want)
	}
	if shelter := f.at(state_shelter_test); f.at(state_shelter_test+`\0\world.id`) == nil || shelter == nil || len(shelter.children) != 1 {
		t.Error("the next move did not go into a directory of its own, alone")
	}
}

// TestConfigurationMovedReported: ini_seed checked the installer's
// world.conf first, which moved one another account owned out, and dropped
// the refusal saying so for ini_load, whose check then found no file: the
// server started on the defaults, never saying what was moved or where. The
// refusal stops the start, and the defaults are never read.
func TestConfigurationMovedReported(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	path := `C:\ProgramData\Mochi\world.conf`
	f := state_faked(t)
	f.file(path, "[world]\ndata = D:\\elsewhere\n").object.owner = state_mallory
	check := func(p string) error { return ini_examine(f, p, ini_examination{}, judge) }
	want := state_relocated(path, `HOST\mallory (`+state_mallory+")")
	if seeded, err := ini_seed(path, path, check); seeded || err == nil || err.Error() != want {
		t.Errorf("seeded %v, %v; want %q", seeded, err, want)
	}
	if f.at(path) != nil || f.at(state_shelter_test+`\0\world.conf`) == nil {
		t.Error("world.conf was not moved out")
	}
}

// state_unread is the end of ini_examine's refusal of a [tls] key other
// accounts may read, with no [world] data directory locked, naming the
// remedy: a copy, a new file, since one moved, or whose permissions are
// reset, keeps every handle opened to it while it could be.
const state_unread = "; copy it from an elevated command prompt into a directory only SYSTEM, Administrators and the server's accounts can read, check what the copy holds, and point the [tls] setting that named it at the copy, then start Mochi World"

// TestStateSecret: a [tls] private key that an account the rules do not trust
// may read was served as it was, the template's ProgramData\Mochi among the
// places, which lets every local account read what it holds. Any entry
// applying to the key that grants such an account the right to read its
// data, inherited or not, generic or not, is refused, naming the account and
// the remedy, and so is a key on a volume with no access lists, or with no
// access list, which every account may read.
func TestStateSecret(t *testing.T) {
	account := "S-1-5-21-1004336348-1177238915-682003330-1001"
	judge := state_judging([]string{account}, state_names_of)
	path := `C:\ProgramData\Mochi\yourdomain.pem`
	key := func(entries ...state_entry) state_object {
		return state_object{attributes: 0x20, persistent: true, owner: "S-1-5-18", entries: entries}
	}
	mallory := `HOST\mallory (` + state_mallory + ")"
	for _, c := range []struct {
		name   string
		object state_object
		holder string // "" when accepted; "every" when every account may read it
	}{
		{"the lock's entries", key(state_parsed(state_descriptor([]string{account})).entries...), ""},
		{"what ProgramData passes down", key(state_entry{identity: "S-1-5-18", mask: 0x001F01FF, flags: state_inherited}, state_entry{identity: state_users, mask: 0x001200A9, flags: state_inherited}), `BUILTIN\Users (` + state_users + ")"},
		{"GENERIC_READ", key(state_entry{identity: state_mallory, mask: 0x80000000}), mallory},
		{"GENERIC_ALL", key(state_entry{identity: "S-1-1-0", mask: 0x10000000}), "S-1-1-0"},
		{"reading the data alone", key(state_entry{identity: state_mallory, mask: state_reading}), mallory},
		{"reading the permissions alone", key(state_entry{identity: state_mallory, mask: state_control}), ""},
		{"writing alone, which state_step refuses", key(state_entry{identity: state_mallory, mask: state_write}), ""},
		{"inherit-only", key(state_entry{identity: state_mallory, mask: 0x001F01FF, flags: state_beneath | 0x03}), ""},
		{"denied", key(state_entry{identity: state_mallory, mask: 0x001F01FF, kind: 0x01}), ""},
		{"no access list", state_object{attributes: 0x20, persistent: true, owner: "S-1-5-18", null: true}, "every"},
		{"a volume with no access lists", state_object{attributes: 0x20}, "every"},
	} {
		err := state_secret(path, c.object, judge)
		switch c.holder {
		case "":
			if err != nil {
				t.Errorf("%s: refused: %v", c.name, err)
			}
		case "every":
			if want := "refused: " + path + " holds the private key and every account may read it"; err == nil || err.Error() != want {
				t.Errorf("%s: %v, want %q", c.name, err, want)
			}
		default:
			if want := "refused: " + path + " holds the private key and lets " + c.holder + " read it"; err == nil || err.Error() != want {
				t.Errorf("%s: %v, want %q", c.name, err, want)
			}
		}
	}
}

// TestIniExamineLinkPlanted (#542): a junction or a link at world.conf's
// name, which any local account can make in ProgramData\Mochi while
// world.conf is missing, was refused as the operator's own with no remedy,
// at every start. One an account the judge does not trust owns is moved out
// as itself and announced with no copy of what it leads to; one the server's
// accounts own is refused in place, the remedy removing the link itself; so
// is another account's where no other account can make files, which it may
// have made there as its own.
func TestIniExamineLinkPlanted(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	path := `C:\ProgramData\Mochi\world.conf`
	place := state_shelter_test + `\0`
	unlinking := func(path string, command string) string {
		return "remove the link with: " + command + ` "` + path + `", which leaves what it leads to as it is, and put the file itself there, or point the setting that named it at the file it leads to`
	}
	for _, c := range []struct {
		name      string
		directory bool
		tag       uint32
		command   string
		yours     string
	}{
		{"a junction", true, state_junction, "rmdir", "if it is yours"},
		{"a link to a file", false, 0xA000000C, "del", "if you put it there yourself"},
	} {
		f := state_faked(t)
		link := f.lay(path, c.directory)
		link.reparse, link.tag, link.object.owner = true, c.tag, state_users
		want := "refused: " + path + ` is a link or a junction owned by BUILTIN\Users (` + state_users + "); Mochi World moved it into " + place +
			", which only SYSTEM, Administrators and the server's accounts can change: " + state_delete_test(place) + "; or " + c.yours +
			", write " + path + " anew from an elevated command prompt with what it should hold, never copying what was moved, which reads what it leads to; then start Mochi World"
		if err := ini_examine(f, path, ini_examination{}, judge); err == nil || err.Error() != want {
			t.Errorf("%s another account made: %v, want %q", c.name, err, want)
		}
		if f.at(path) != nil || f.at(place+`\world.conf`) != link {
			t.Errorf("%s another account made: not moved out as itself", c.name)
		}
		if err := ini_examine(f, path, ini_examination{}, judge); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s another account made, the next start: %v, want it gone", c.name, err)
		}

		f = state_faked(t)
		link = f.lay(path, c.directory)
		link.reparse, link.tag = true, c.tag
		want = "refused: " + path + " is a link or a junction; " + unlinking(path, c.command) + "; then start Mochi World"
		if err := ini_examine(f, path, ini_examination{}, judge); err == nil || err.Error() != want {
			t.Errorf("%s the server's accounts own: %v, want %q", c.name, err, want)
		}
		if f.at(path) != link || f.at(state_shelter_test) != nil {
			t.Errorf("%s the server's accounts own: moved out", c.name)
		}
	}
	// A [tls] file is copied by the operator into the [world] data
	// directory, never copied from what was moved.
	data := `C:\ProgramData\Mochi\world`
	served := `C:\ProgramData\Mochi\yourdomain.pem`
	f := state_faked(t)
	f.lay(data, true)
	link := f.file(served, "")
	link.reparse, link.tag, link.object.owner = true, 0xA000000C, state_mallory
	want := "refused: " + served + ` is a link or a junction owned by HOST\mallory (` + state_mallory + "); Mochi World moved it into " + place +
		", which only SYSTEM, Administrators and the server's accounts can change: " + state_delete_test(place) + "; or if you put it there yourself" +
		", copy the file it should be from an elevated command prompt into a directory only SYSTEM, Administrators and the server's accounts can read, such as the [world] data directory, and point the [tls] setting that named it at that copy, never copying what was moved, which reads what it leads to; then start Mochi World"
	if err := ini_examine(f, served, ini_examination{served: true, secret: true, restore: data}, judge); err == nil || err.Error() != want {
		t.Errorf("a [tls] file: %v, want %q", err, want)
	}
	// Where no other account can make a file, it is left where it is.
	f = state_faked(t)
	keys := f.lay(`C:\Keys`, true)
	keys.object.owner, keys.object.entries, keys.object.protected = "S-1-5-32-544", state_parsed(state_descriptor(nil)).entries, true
	kept := `C:\Keys\service.pem`
	link = f.file(kept, "")
	link.reparse, link.tag, link.object.owner = true, 0xA000000C, state_mallory
	want = "refused: " + kept + ` is a link or a junction owned by HOST\mallory (` + state_mallory + "); " + unlinking(kept, "del") + ", then start Mochi World"
	if err := ini_examine(f, kept, ini_examination{served: true, secret: true}, judge); err == nil || err.Error() != want {
		t.Errorf("where no other account can make a file: %v, want %q", err, want)
	}
	if f.at(kept) != link {
		t.Error("where no other account can make a file: moved out")
	}
}

// TestIniExamineServedAlong (#539): a [tls] file the operator keeps in a
// folder of their own, under a directory the walk refuses, was refused with
// the walk's remedy, which renames that directory aside and makes it again,
// or takes entries off it, a user's profile among them. It is refused naming
// the directory, with a copy of the file kept in the [world] data directory
// as the remedy and no command acting on the directory; world.conf keeps the
// walk's remedy.
func TestIniExamineServedAlong(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	data := `C:\ProgramData\Mochi\world`
	certs := `C:\ProgramData\Mochi\certs`
	path := certs + `\server.key`
	remedy := "; copy it into the [world] data directory from an elevated command prompt with: copy \"" + path + `" "` + data + `\server.key", check what the copy holds, and point the [tls] setting that named it at the copy, then start Mochi World`
	for _, c := range []struct {
		name   string
		rights uint32 // the entry's, 0 for another owner
	}{
		{"owned by another account", 0},
		{"its list lets another account delete it", state_delete},
		{"its list lets another account delete what it holds", state_children},
	} {
		f := state_faked(t)
		f.lay(data, true)
		directory := f.lay(certs, true)
		f.file(path, "")
		f.file(certs+`\world.conf`, "")
		reason := "refused: " + certs + ` is owned by HOST\mallory (` + state_mallory + "), not " + state_trustees
		if c.rights == 0 {
			directory.object.owner = state_mallory
		} else {
			directory.object.entries = append(directory.object.entries, state_entry{identity: state_mallory, mask: c.rights})
			reason = state_exposure(certs, directory.object, c.rights, judge)
		}
		for _, secret := range []bool{true, false} {
			err := ini_examine(f, path, ini_examination{served: true, secret: secret, restore: data}, judge)
			if err == nil || err.Error() != reason+remedy {
				t.Errorf("%s, secret %v: %v, want %q", c.name, secret, err, reason+remedy)
			}
		}
		if err := ini_examine(f, certs+`\world.conf`, ini_examination{}, judge); err == nil || strings.Contains(err.Error(), "[world] data directory") {
			t.Errorf("%s: world.conf there: %v, want the walk's own remedy", c.name, err)
		}
	}
}

// TestIniExamineSecret: a [tls] key left where ProgramData's entries let
// Users read it is refused, though the same file as a certificate, which is
// public, is not; one in the locked [world] data directory is read.
func TestIniExamineSecret(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	path := `C:\ProgramData\Mochi\yourdomain.pem`
	f := state_faked(t)
	f.file(path, "")
	want := "refused: " + path + ` holds the private key and lets BUILTIN\Users (` + state_users + ") read it" + state_unread
	if err := ini_examine(f, path, ini_examination{served: true, secret: true}, judge); err == nil || err.Error() != want {
		t.Errorf("a key Users may read: %v, want %q", err, want)
	}
	if err := ini_examine(f, path, ini_examination{}, judge); err != nil {
		t.Errorf("the same file as a certificate: refused: %v", err)
	}
	world := `C:\ProgramData\Mochi\world`
	handle := f.handle(f.lay(world, true))
	if err := f.lock(handle, state_descriptor(nil)); err != nil {
		t.Fatal(err)
	}
	f.close(handle)
	f.file(world+`\yourdomain.pem`, "")
	if err := ini_examine(f, world+`\yourdomain.pem`, ini_examination{secret: true}, judge); err != nil {
		t.Errorf("a key in the locked directory: refused: %v", err)
	}
}

// TestStateGranted: the lock named the account the server ran as, so a run
// by an elevated administrator left an entry for that administrator's own
// account, which the next start, as the service, judged as another account's
// and refused. The running account is named only when SYSTEM's or
// Administrators' entry does not already cover it: a token that is SYSTEM,
// or holds Administrators enabled and not for denying only. The service's
// configured account is named whatever runs, so a service account that is
// not an administrator keeps its access.
func TestStateGranted(t *testing.T) {
	administrator := "S-1-5-21-1004336348-1177238915-682003330-500"
	service := "S-1-5-80-1661659987-495270483-775816929-3625283894-1544851028" // NT SERVICE\mochi-world
	other := "S-1-5-21-1004336348-1177238915-682003330-1001"
	elevated := []state_group{{"S-1-1-0", 0x07}, {"S-1-5-32-544", 0x0F}, {state_users, 0x07}}
	filtered := []state_group{{"S-1-1-0", 0x07}, {"S-1-5-32-544", state_denying}, {state_users, 0x07}}
	for _, c := range []struct {
		name    string
		user    string
		groups  []state_group
		service string
		want    []string
	}{
		{"an elevated administrator, the service as LocalSystem", administrator, elevated, "", []string{}},
		{"an elevated administrator, the service as its own account", administrator, elevated, service, []string{service}},
		{"an administrator without elevation", administrator, filtered, "", []string{administrator}},
		{"Administrators enabled but for denying only", administrator, []state_group{{"S-1-5-32-544", state_enabled | state_denying}}, "", []string{administrator}},
		{"Administrators held, not enabled", administrator, []state_group{{"S-1-5-32-544", 0}}, "", []string{administrator}},
		{"another group enabled", other, []state_group{{state_users, state_enabled}}, service, []string{other, service}},
		{"SYSTEM", "S-1-5-18", nil, "", []string{}},
		{"the service, as an account of its own", service, []state_group{{state_users, state_enabled}}, service, []string{service}},
	} {
		if got := state_granted(c.user, c.groups, c.service); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// TestStateAdministratorThenService: an elevated administrator runs the
// server once, then the service starts as LocalSystem. The administrator's
// run locks the directory without naming its own account, so the service's
// start, which trusts no other account, accepts the directory.
func TestStateAdministratorThenService(t *testing.T) {
	administrator := "S-1-5-21-1004336348-1177238915-682003330-500"
	world := `C:\ProgramData\Mochi\world`
	f := state_faked(t)
	f.lay(world, true)
	// An elevated administrator's token makes Administrators the owner of what it makes.
	f.account = "S-1-5-32-544"
	elevated := []state_group{{"S-1-5-32-544", 0x0F}}
	accounts := state_granted(administrator, elevated, "")
	judge := state_judging(accounts, state_names_of) // state_trust's
	if _, err := state_ready(f, world, "[world] data", accounts, state_ours, judge); err != nil {
		t.Fatalf("the administrator's run: %v", err)
	}
	// What the administrator's programs that run without elevation made
	// carries the administrator's own account: the elevated run refuses it
	// as another account's, as the service's start would (#546).
	conf := `C:\ProgramData\Mochi\world.conf`
	f.file(conf, "[world]\n").object.owner = administrator
	if err := ini_examine(f, conf, ini_examination{accounts: accounts, privileged: true}, judge); err == nil || !strings.Contains(err.Error(), "refused: "+conf+" is owned by "+administrator) {
		t.Errorf("world.conf the administrator's own account made: %v, want it refused", err)
	}
	for _, entry := range f.at(world).object.entries {
		if entry.identity == administrator {
			t.Errorf("the lock names the administrator's own account: %+v", f.at(world).object.entries)
		}
	}
	f.file(world+`\world.id`, "id")
	f.account = "S-1-5-18"
	if _, err := state_ready(f, world, "[world] data", state_granted("S-1-5-18", nil, ""), state_ours, state_judging(nil, state_names_of)); err != nil {
		t.Errorf("the service's start after it: %v", err)
	}
}
