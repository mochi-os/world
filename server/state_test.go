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
	// The opener's refusal, a link or a foreign owner on Windows, is reported
	// and nothing is carried.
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
// command that makes Administrators its owner.
func state_owned(path string, account string) string {
	return "refused: " + path + " is owned by " + account + ", not " + state_trustees + "; remove it, or make Administrators its owner with: icacls \"" + path + "\" /setowner *S-1-5-32-544"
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
	accounts := []string{"S-1-5-21-1004336348-1177238915-682003330-1001"}
	trusted := state_judging(accounts, nil).trusted
	other := "S-1-5-21-1004336348-1177238915-682003330-1002"
	directory := `C:\ProgramData\Mochi\world`
	entry := directory + `\world.id`
	if err := state_refusal(directory, "[world] data", false, "S-1-5-18", "", trusted); err != nil {
		t.Errorf("SYSTEM's directory is refused: %v", err)
	}
	if err := state_refusal(entry, "", false, accounts[0], "", trusted); err != nil {
		t.Errorf("the server's own file is refused: %v", err)
	}
	if err := state_refusal(directory, "[world] data", true, "S-1-5-18", "", trusted); err == nil || !strings.Contains(err.Error(), directory+" is a link or a junction") || !strings.Contains(err.Error(), "set [world] data in world.conf") {
		t.Errorf("a junction at the directory, owned by SYSTEM: %v, want it refused, naming [world] data", err)
	}
	if err := state_refusal(directory, "[world] data and [acme] cache", true, "", "", trusted); err == nil || !strings.Contains(err.Error(), "set [world] data and [acme] cache in world.conf") {
		t.Errorf("a junction at the shared directory: %v, want it refused, naming both settings", err)
	}
	if err := state_refusal(entry, "", true, "S-1-5-18", "", trusted); err == nil || !strings.Contains(err.Error(), entry+" is a link or a junction") || strings.Contains(err.Error(), "world.conf") {
		t.Errorf("a junction in the directory: %v, want it refused", err)
	}
	want := "refused: " + directory + ` is owned by HOST\mallory (` + other + "), not SYSTEM, TrustedInstaller, Administrators, this server's account or the account the mochi-world service runs as; remove it, or make Administrators its owner with: icacls \"" + directory + "\" /setowner *S-1-5-32-544"
	if err := state_refusal(directory, "[world] data", false, other, `HOST\mallory`, trusted); err == nil || err.Error() != want {
		t.Errorf("a directory another account owns: %v, want %q", err, want)
	}
	if err := state_refusal(entry, "", false, other, "", trusted); err == nil || !strings.Contains(err.Error(), "owned by "+other+",") {
		t.Errorf("an unresolved owner: %v, want it refused, naming the SID", err)
	}
	if err := state_refusal(entry, "", false, "", "", trusted); err == nil || !strings.Contains(err.Error(), "owned by no account") {
		t.Errorf("no owner: %v, want it refused", err)
	}
	// A member of Administrators is refused with the remedy, the Windows judge
	// being state_trusted alone.
	administrator := "S-1-5-21-1004336348-1177238915-682003330-500"
	if err := state_examined(entry, "", state_object{attributes: 0x20, persistent: true, owner: administrator}, state_judging(accounts, map[string]string{administrator: `HOST\Administrator`})); err == nil || err.Error() != state_owned(entry, `HOST\Administrator (`+administrator+")") {
		t.Errorf("a file a member of Administrators owns: %v, want it refused with the remedy", err)
	}
}

// TestStateOwns: the owner the running token gives what it creates, its
// account or, elevated, Administrators unless a policy names another, is
// trusted as an owner, so what the server makes is never refused by its own
// checks; it is not trusted in an entry, and no owner is no one's.
func TestStateOwns(t *testing.T) {
	owner := "S-1-5-21-1004336348-1177238915-682003330-1001"
	judge := state_judging(nil, state_names_of)
	judge.owner = owner
	path := `C:\ProgramData\Mochi\world\.keep`
	if err := state_examined(path, "", state_object{attributes: 0x20, persistent: true, owner: owner}, judge); err != nil {
		t.Errorf("what the server made is refused: %v", err)
	}
	if err := state_explicit(path, state_object{attributes: 0x20, persistent: true, owner: owner}, judge); err != nil {
		t.Errorf("what the server made is refused below the directory: %v", err)
	}
	if err := state_step(path, "", state_object{attributes: 0x20, persistent: true, owner: owner}, `C:\ProgramData\Mochi\world`, &state_object{attributes: ini_directory, persistent: true, owner: "S-1-5-18"}, true, judge); err != nil {
		t.Errorf("a configuration the server made is refused: %v", err)
	}
	if err := state_explicit(path, state_object{attributes: 0x20, persistent: true, owner: "S-1-5-18", entries: []state_entry{{identity: owner, mask: state_reading}}}, judge); err == nil || !strings.Contains(err.Error(), " gives "+owner+" rights of its own") {
		t.Errorf("an entry for the owner: %v, want it refused as another account's", err)
	}
	if judge.owns("") || state_judging(nil, nil).owns("") {
		t.Error("no owner is trusted")
	}
	if !judge.owns("S-1-5-32-544") || judge.owns(state_mallory) {
		t.Error("the owner's trust changed whom else the judge trusts")
	}
}

// TestStateReparse: a reparse point is refused for what it is. A junction or
// a link names the directory it leads to, which the setting can name
// instead. No path the walk takes reaches a volume mounted only in a folder,
// as the walk starts at a drive's or a share's root and refuses \\?\Volume{}
// paths, so the refusal says to give it a letter. A reparse point that names
// nothing, a cloud file's, deduplication's or compression's, leads nowhere: on
// the way to a directory its reparse point is removed, and below one, where
// deleting it could lose the data a filter keeps, it is replaced with a copy.
func TestStateReparse(t *testing.T) {
	path := `C:\ProgramData\Mochi\world`
	kept := "refused: " + path + " is a reparse point the server does not follow; replace it with a copy, which holds the same data without one: copy it out of the directory, delete it and copy it back"
	for _, c := range []struct {
		name   string
		key    string
		object state_object
		want   string
	}{
		{"a junction", "[world] data", state_object{tag: state_junction}, "refused: " + path + " is a link or a junction; set [world] data in world.conf to the directory it leads to rather than linking to it"},
		{"a link", "[acme] cache", state_object{tag: 0xA000000C}, "refused: " + path + " is a link or a junction; set [acme] cache in world.conf to the directory it leads to rather than linking to it"},
		{"a junction below", "", state_object{tag: state_junction}, "refused: " + path + " is a link or a junction"},
		{"a mounted volume", "[world] data", state_object{tag: state_junction, mounted: true}, "refused: " + path + " is a folder another volume is mounted in, which the server does not follow; give that volume a drive letter and set [world] data in world.conf to a directory on it"},
		{"a mounted volume on the way to a file", "", state_object{tag: state_junction, mounted: true}, "refused: " + path + " is a folder another volume is mounted in, which the server does not follow; give that volume a drive letter and name the path through it"},
		{"a cloud file's folder", "[world] data", state_object{tag: 0x9000601A}, "refused: " + path + ` is a reparse point the server does not follow; remove the reparse point with: fsutil reparsepoint delete "` + path + `"`},
		{"deduplication's", "", state_object{tag: 0x80000013}, kept},
		{"compression's", "", state_object{tag: 0x80000017}, kept},
		{"no tag read", "", state_object{}, kept},
	} {
		c.object.attributes |= ini_reparse
		if err := state_reparse(path, c.key, c.object); err == nil || err.Error() != c.want {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
		if err := state_examined(path, c.key, c.object, state_judging(nil, nil)); err == nil || err.Error() != c.want {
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
		} else if c.refused && (err == nil || err.Error() != "refused: "+path+" has other names (hard links); remove it") {
			t.Errorf("%s: %v, want it refused, named", c.name, err)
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
		{"a root another account owns", `D:\`, folder(other), "", nil, false, state_owned(`D:\`, mallory)},
		{"a root letting another account delete itself", `D:\`, folder("S-1-5-32-544", state_entry{identity: "S-1-5-11", mask: 0x001301BF, flags: 0x03}), "", nil, false, ""},
		{"a directory below the system drive's root", `C:\ProgramData`, sane, `C:\`, &root, false, ""},
		{"a junction", path, state_object{attributes: ini_directory | ini_reparse, tag: state_junction, persistent: true}, parent, &sane, false, "refused: " + path + " is a link or a junction; set [world] data in world.conf to the directory it leads to rather than linking to it"},
		{"a junction where nothing keeps access lists", path, state_object{attributes: ini_directory | ini_reparse, tag: state_junction}, parent, &sane, false, "refused: " + path + " is a link or a junction; set [world] data in world.conf to the directory it leads to rather than linking to it"},
		{"a link to a directory", path, state_object{attributes: ini_directory | ini_reparse, tag: 0xA000000C, persistent: true}, parent, &sane, false, "refused: " + path + " is a link or a junction; set [world] data in world.conf to the directory it leads to rather than linking to it"},
		// A cloud file's folder, or one a filter keeps, leads nowhere to set the
		// key to.
		{"a reparse point that names nothing", path, state_object{attributes: ini_directory | ini_reparse, tag: 0x9000601A, persistent: true}, parent, &sane, false, "refused: " + path + ` is a reparse point the server does not follow; remove the reparse point with: fsutil reparsepoint delete "` + path + `"`},
		// No path the walk takes reaches a volume mounted only in a folder.
		{"a folder a volume is mounted in", path, state_object{attributes: ini_directory | ini_reparse, tag: state_junction, mounted: true, persistent: true}, parent, &sane, false, "refused: " + path + " is a folder another volume is mounted in, which the server does not follow; give that volume a drive letter and set [world] data in world.conf to a directory on it"},
		{"a file on the way", path, state_object{attributes: 0x00000020, persistent: true, owner: "S-1-5-18", entries: sound}, parent, &sane, false, "refused: " + path + " is not a directory"},
		{"a directory where nothing keeps access lists", path, state_object{attributes: ini_directory}, parent, &state_object{attributes: ini_directory}, false, ""},
		{"another account's directory", path, folder(other), parent, &sane, false, state_owned(path, mallory)},
		{"a directory another account may delete", path, folder("S-1-5-18", state_entry{identity: other, mask: state_delete, flags: state_inherited}), parent, &sane, false, "refused: " + path + " lets " + mallory + " delete it; remove that entry from its permissions, or take that right away"},
		{"a directory the drive's root passes Modify down to", `C:\var`, folder("S-1-5-18", state_entry{identity: "S-1-5-11", mask: 0x001301BF, flags: state_inherited | 0x03}), `C:\`, &root, false, `refused: C:\var lets S-1-5-11 delete it; remove that entry from its permissions, or take that right away`},
		{"a parent letting another account delete what it holds", path, sane, parent, &state_object{attributes: ini_directory, persistent: true, owner: "S-1-5-18", entries: []state_entry{{identity: other, mask: state_children}}}, false, "refused: " + parent + " lets " + mallory + " delete or rename what it holds; remove that entry from its permissions, or take that right away"},
		{"a root letting another account delete what it holds", `C:\ProgramData`, sane, `C:\`, &state_object{attributes: ini_directory, persistent: true, owner: "S-1-5-18", entries: []state_entry{{identity: "S-1-1-0", mask: 0x10000000}}}, false, `refused: C:\ lets S-1-1-0 delete or rename what it holds; remove that entry from its permissions, or take that right away`},
		{"a root with no access list", `C:\ProgramData`, sane, `C:\`, &state_object{attributes: ini_directory, persistent: true, owner: "S-1-5-18", null: true}, false, `refused: C:\ has no access list, which lets every account do anything to it; give it one that grants only SYSTEM, Administrators and the accounts the server runs as`},
		{"the configuration", configuration, state_object{attributes: 0x00000020, persistent: true, owner: "S-1-5-18", entries: sound}, path, &sane, true, ""},
		{"the configuration another account may write to", configuration, state_object{attributes: 0x00000020, persistent: true, owner: "S-1-5-18", entries: append(slices.Clone(sound), state_entry{identity: "S-1-1-0", mask: 0x001F01FF, flags: state_inherited})}, path, &sane, true, "refused: " + configuration + " lets S-1-1-0 delete it, change its permissions, take ownership of it, write to it and append to it; remove that entry from its permissions, or take that right away"},
		{"the configuration another account may append to", configuration, state_object{attributes: 0x00000020, persistent: true, owner: "S-1-5-18", entries: []state_entry{{identity: other, mask: state_append}}}, path, &sane, true, "refused: " + configuration + " lets " + mallory + " append to it; remove that entry from its permissions, or take that right away"},
		{"the configuration in a directory letting another account delete what it holds", configuration, state_object{attributes: 0x00000020, persistent: true, owner: "S-1-5-18", entries: sound}, path, &state_object{attributes: ini_directory, persistent: true, owner: "S-1-5-18", entries: []state_entry{{identity: other, mask: 0x001F01FF}}}, true, "refused: " + path + " lets " + mallory + " delete or rename what it holds; remove that entry from its permissions, or take that right away"},
		{"another account's configuration", configuration, state_object{attributes: 0x00000020, persistent: true, owner: other, entries: sound}, path, &sane, true, state_owned(configuration, mallory)},
		{"a configuration that is a link", configuration, state_object{attributes: 0x00000020 | ini_reparse, tag: 0xA000000C, persistent: true}, path, &sane, true, "refused: " + configuration + " is a link or a junction"},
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
	reset := "; replace it with a copy of itself made in the directory, or reset its permissions with: icacls \"" + path + "\" /reset"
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
		{"a directory given full control of its own", directory(state_entry{identity: other, mask: 0x001F01FF}), "refused: " + path + ` gives HOST\mallory (` + other + `) rights of its own, which the lock would leave in place; remove that entry from its permissions`},
		{"the trusted accounts' own entries", object(account,
			state_entry{identity: "S-1-5-18", mask: 0x001F01FF}, state_entry{identity: "S-1-5-32-544", mask: 0x001F01FF},
			state_entry{identity: "S-1-3-4", mask: 0x00020000}, state_entry{identity: account, mask: 0x001F01FF, flags: 0x03},
		), ""},
		{"an entry of its own for Users", object("S-1-5-18", state_entry{identity: "S-1-5-32-545", mask: 0x001200A9}), "refused: " + path + ` gives BUILTIN\Users (S-1-5-32-545) rights of its own, which the lock would leave in place; remove that entry from its permissions`},
		{"an inherit-only entry of its own", object("S-1-5-18", state_entry{identity: other, mask: 0x10000000, flags: state_beneath | 0x03}), "refused: " + path + ` gives HOST\mallory (` + other + `) rights of its own, which the lock would leave in place; remove that entry from its permissions`},
		{"an entry marked inherited on a list protected from inheriting", func() state_object {
			protected := object("S-1-5-18", state_entry{identity: other, mask: 0x001F01FF, flags: state_inherited})
			protected.protected = true
			return protected
		}(), "refused: " + path + ` gives HOST\mallory (` + other + `) rights of its own, which the lock would leave in place; remove that entry from its permissions`},
		{"an entry of its own denying", object("S-1-5-18", state_entry{identity: other, mask: 0x001F01FF, kind: 0x01}), ""},
		{"an entry of its own granting nothing", object("S-1-5-18", state_entry{identity: other}), ""},
		{"another account's", object(other), state_owned(path, `HOST\mallory (`+other+")")},
		{"a link", state_object{attributes: 0x00000020 | ini_reparse, tag: 0xA000000C, persistent: true}, "refused: " + path + " is a link or a junction"},
		{"a deduplicated file", state_object{attributes: 0x00000020 | ini_reparse, tag: 0x80000013, persistent: true}, "refused: " + path + " is a reparse point the server does not follow; replace it with a copy, which holds the same data without one: copy it out of the directory, delete it and copy it back"},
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

// TestStateLocked: the whole tree is walked only when the lock changes the
// directory's access list; once it carries the lock's, protected and the same
// entries in the same order, the top level alone is checked at each start.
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
		"groups, err := state_groups()",
		"owner, err := state_owner()",
		"service := state_service()",
		"accounts := state_granted(user, groups, service)",
		"judge := state_judgement(state_accounts([]string{user, service}), owner)",
		"for _, directory := range directories {",
		"absolute, err := state_resolve(directory)",
		"persistent, err := state_ready(state_system{}, absolute, keys[directory], accounts, judge)",
		"if err != nil {\n\t\t\treturn fmt.Errorf(",
		"if !persistent {\n\t\t\twarn(",
		"state_migrate(previous, current, ini_string(\"world\", \"data\", \"\"), open)",
	)
	if !strings.Contains(body, "return state_open(path, judge)") {
		t.Error("state_prepare does not open the old world.id through state_open")
	}
	body = source_function(t, "state_windows.go", "func state_resolve(")
	source_order(t, "state_resolve", body, "state_spelling(path)", "filepath.Abs(path)")
	// The owner the token gives what it creates, TOKEN_OWNER's one SID.
	body = source_function(t, "state_windows.go", "func state_owner(")
	source_order(t, "state_owner", body,
		"windows.GetTokenInformation(windows.GetCurrentProcessToken(), windows.TokenOwner, &data[0], uint32(len(data)), &size)",
		"(*state_owning)(unsafe.Pointer(&buffer[0])).owner.String()",
		"errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER)",
	)
	// The running token's groups, each with its attributes, for state_granted.
	body = source_function(t, "state_windows.go", "func state_groups(")
	source_order(t, "state_groups", body,
		"windows.GetCurrentProcessToken().GetTokenGroups()",
		"for _, group := range token.AllGroups() {",
		"state_group{identity: group.Sid.String(), attributes: group.Attributes}",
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
		"state_name(name)",
		"windows.NewNTUnicodeString(name)",
		"windows.SECURITY_QUALITY_OF_SERVICE{ImpersonationLevel: windows.SecurityIdentification, ContextTrackingMode: windows.SECURITY_STATIC_TRACKING}",
		"quality.Length = uint32(unsafe.Sizeof(quality))",
		"windows.OBJECT_ATTRIBUTES{RootDirectory: parent, ObjectName: object, Attributes: windows.OBJ_CASE_INSENSITIVE, SecurityQoS: &quality}",
		"attributes.Length = uint32(unsafe.Sizeof(attributes))",
		"windows.NtCreateFile(&handle, access|windows.SYNCHRONIZE|windows.FILE_READ_ATTRIBUTES, &attributes, &status, nil,",
		"windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE",
		"disposition, options|windows.FILE_OPEN_REPARSE_POINT|windows.FILE_OPEN_FOR_BACKUP_INTENT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)",
		"errors.As(err, &code) && code == windows.STATUS_DELETE_PENDING",
		"return 0, windows.ERROR_DELETE_PENDING",
		"code.Errno()",
	)
	for _, c := range []struct{ method, call string }{
		{"root(", "state_handle(path, windows.READ_CONTROL)"},
		{"open(", "state_relative(windows.Handle(parent), name, access, windows.FILE_OPEN, 0)"},
		{"make(", "state_relative(windows.Handle(parent), name, access, windows.FILE_CREATE, windows.FILE_DIRECTORY_FILE)"},
		{"create(", "state_relative(windows.Handle(parent), name, 0, windows.FILE_OPEN_IF, windows.FILE_NON_DIRECTORY_FILE)"},
		{"create(", "state_relative(windows.Handle(parent), name, windows.GENERIC_WRITE, windows.FILE_CREATE, windows.FILE_NON_DIRECTORY_FILE)"},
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
	if strings.Contains(body, "SetFileInformationByHandle") || strings.Contains(body, "FileRenameInfo,") {
		t.Errorf("rename asks Win32, which may take the name relative to the current directory:\n%s", body)
	}
	body = source_function(t, "state_windows.go", "func (state_system) remove(")
	source_order(t, "remove", body,
		"windows.FILE_DISPOSITION_DELETE | windows.FILE_DISPOSITION_POSIX_SEMANTICS | windows.FILE_DISPOSITION_IGNORE_READONLY_ATTRIBUTE",
		"windows.SetFileInformationByHandle(handle, windows.FileDispositionInfoEx, (*byte)(unsafe.Pointer(&flags)), uint32(unsafe.Sizeof(flags)))",
		"if err == nil || !state_unsupported(err) {\n\t\treturn err",
		"state_writable(handle)",
		"flags = windows.FILE_DISPOSITION_DELETE | windows.FILE_DISPOSITION_POSIX_SEMANTICS\n",
		"windows.SetFileInformationByHandle(handle, windows.FileDispositionInfoEx, (*byte)(unsafe.Pointer(&flags)), uint32(unsafe.Sizeof(flags)))",
		"if err == nil || !state_unsupported(err) {\n\t\treturn err",
		"windows.SetFileInformationByHandle(handle, windows.FileDispositionInfo, &deleting, 1)",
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
		"windows.WriteFile(destination, buffer[written:count], &done, nil)",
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
	for _, code := range []string{"ERROR_SHARING_VIOLATION", "ERROR_LOCK_VIOLATION", "ERROR_USER_MAPPED_FILE", "ERROR_DELETE_PENDING", "ERROR_ACCESS_DENIED", "ERROR_DIR_NOT_EMPTY"} {
		if !strings.Contains(body, "windows."+code) {
			t.Errorf("held does not read %s as held:\n%s", code, body)
		}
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
		"return object, nil",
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
		"state_examine(handle, path, \"\", judge)",
		"return state_linked(path, object.attributes, object.links)",
	)
	body = source_function(t, "state_windows.go", "func state_examine(")
	source_order(t, "state_examine", body,
		"state_read(handle, path, true)",
		"state_examined(path, key, object, judge)",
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
		"state_examine(handle, path, \"\", judge)",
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
	source_order(t, "main", body, "log_start()", "windows_service_run()", "main_serve(nil)")
	if strings.Contains(body, "windows_service_redirect_logs") {
		t.Errorf("main opens the service's log before the state directory is locked:\n%s", body)
	}
	body = source_function(t, "main.go", "func main_serve(")
	source_order(t, "main_serve", body,
		"if seeded, err := ini_seed(*path, ini_installer(), ini_check); err != nil {\n\t\tmain_failure(\"startup: cannot create %s from %s.default: %v\", *path, *path, err)\n\t\treturn 1\n\t}",
		"if err := ini_load(*path, ini_installer(), ini_check); err != nil {\n\t\tmain_failure(\"startup: %v\", err)\n\t\treturn 1\n\t}",
		"if err := state_prepare(); err != nil {\n\t\tmain_failure(\"startup: %v\", err)\n\t\treturn 1\n\t}",
		"windows_service_redirect_logs(ini_string(\"world\", \"data\", state_directory()))",
		"games_register(",
		"certificate_start()",
	)
	if count := strings.Count(body, "windows_service_redirect_logs("); count != 1 {
		t.Errorf("main_serve opens the service's log %d times, want once", count)
	}
	body = source_function(t, "main.go", "func main_failure(")
	source_order(t, "main_failure", body, "warn(format, values...)", "log_release(nil)")
	body = source_function(t, "service_windows.go", "func (s *service) Execute(")
	source_order(t, "Execute", body, "main_serve(ready)")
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
	source_order(t, "windows_service_event", body, "svc.IsWindowsService()", "eventlog.Open(service_name)", "events.Error(")
}

// TestConfigurationReadAsItself is pinned at source level: the Windows calls
// cannot run here. world.conf at the installer's path, and the default beside
// it, are judged by ini_examine, which TestIniExamine runs, through the
// Windows handles, by the accounts the directories trust, once the spelling
// is judged and the path made absolute; a [tls] key as a secret as well. A
// missing file is not passed, since the path could be filled between the
// check and the read. Off Windows nothing is the installer's.
func TestConfigurationReadAsItself(t *testing.T) {
	if body := source_function(t, "state_windows.go", "func ini_check("); !strings.Contains(body, "return ini_judged(path, false)") {
		t.Errorf("ini_check does not judge path as a file that is not a secret:\n%s", body)
	}
	if body := source_function(t, "state_windows.go", "func ini_secret("); !strings.Contains(body, "return ini_judged(path, true)") {
		t.Errorf("ini_secret does not judge path as a secret:\n%s", body)
	}
	body := source_function(t, "state_windows.go", "func ini_judged(")
	source_order(t, "ini_judged", body,
		"user, err := state_user()",
		"owner, err := state_owner()",
		"judge := state_judgement(state_accounts([]string{user, state_service()}), owner)",
		"absolute, err := state_resolve(path)",
		"return ini_examine(state_system{}, absolute, secret, judge)",
	)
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

// state_violation is the error state_fake gives for a sharing violation.
var state_violation = errors.New("the process cannot access the file because it is being used by another process")

// state_node is a file or a directory state_fake holds, number its file id.
// A reparse point's tag is a junction's unless tag says otherwise, and
// mounted says the junction mounts a volume.
type state_node struct {
	number    uint64
	name      string
	parent    *state_node
	directory bool
	reparse   bool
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
// recorded in calls, as its name and the path it acts on, each lock in locks,
// and hook, when set, is asked before each call acts; an error it returns is
// the call's. What the server makes is owned by account.
type state_fake struct {
	t          *testing.T
	volumes    map[string]*state_node
	persistent map[*state_node]bool
	letters    map[string]*state_node
	handles    map[uintptr]*state_node
	next       uintptr
	numbered   uint64
	account    string
	hook       func(call string, path string) error
	calls      []string
	locks      []string
}

// state_faked is a fake with C:\, its root's entries as Windows gives them,
// and ProgramData\Mochi under ProgramData's protected entries, which let
// Users read everything and create files and directories; it fails t if a
// handle is left open.
func state_faked(t *testing.T) *state_fake {
	f := &state_fake{t: t, volumes: map[string]*state_node{}, persistent: map[*state_node]bool{}, letters: map[string]*state_node{}, handles: map[uintptr]*state_node{}, account: "S-1-5-18"}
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
	masks := map[string]uint32{"FA": 0x001F01FF, "RC": 0x00020000}
	flags := map[string]uint8{"": 0, "OI": 0x01, "CI": 0x02, "OICI": 0x03}
	kinds := map[string]uint8{"A": 0x00, "D": 0x01}
	for _, part := range strings.Split(descriptor, "(")[1:] {
		fields := strings.Split(strings.TrimSuffix(part, ")"), ";")
		identity := fields[5]
		if known, found := identities[identity]; found {
			identity = known
		}
		object.entries = append(object.entries, state_entry{identity: identity, mask: masks[fields[2]], flags: flags[fields[1]], kind: kinds[fields[0]]})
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

func (f *state_fake) open(parent uintptr, name string, _ uint32) (uintptr, error) {
	directory := f.node(parent)
	if err := state_name(name); err != nil {
		return 0, err
	}
	if err := f.ask("open", state_join(f.shown(directory), name)); err != nil {
		return 0, err
	}
	node := directory.children[strings.ToLower(name)]
	if node == nil {
		return 0, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return f.handle(node), nil
}

func (f *state_fake) make(parent uintptr, name string, _ uint32) (uintptr, error) {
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
	return f.handle(f.attach(directory, name, true)), nil
}

func (f *state_fake) create(parent uintptr, name string, reuse bool) (uintptr, error) {
	directory := f.node(parent)
	if err := state_name(name); err != nil {
		return 0, err
	}
	if err := f.ask("create", state_join(f.shown(directory), name)); err != nil {
		return 0, err
	}
	if node := directory.children[strings.ToLower(name)]; node != nil {
		if !reuse || node.directory {
			return 0, &fs.PathError{Op: "create", Path: name, Err: fs.ErrExist}
		}
		return f.handle(node), nil
	}
	return f.handle(f.attach(directory, name, false)), nil
}

func (f *state_fake) read(handle uintptr, _ string, persistent bool) (state_object, error) {
	node := f.node(handle)
	if err := f.ask("read", f.shown(node)); err != nil {
		return state_object{}, err
	}
	object := state_object{attributes: state_attributes(node), links: node.links, persistent: persistent}
	if node.reparse {
		object.tag, object.mounted = node.tag, node.mounted
		if object.tag == 0 {
			object.tag = state_junction
		}
		return object, nil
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

func (f *state_fake) lock(handle uintptr, descriptor string) error {
	node := f.node(handle)
	if err := f.ask("lock", f.shown(node)); err != nil {
		return err
	}
	parsed := state_parsed(descriptor)
	node.object.entries, node.object.protected, node.object.null = parsed.entries, true, false
	f.locks = append(f.locks, descriptor)
	state_propagate(node)
	return nil
}

func (f *state_fake) held(err error) bool {
	return errors.Is(err, state_violation)
}

func (f *state_fake) close(handle uintptr) {
	if _, found := f.handles[handle]; !found {
		f.t.Errorf("handle %d closed twice", handle)
	}
	delete(f.handles, handle)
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
		handle, object, err := state_walk(f, world+`\deep`, "[world] data", true, true, access, judge)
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
			state_owned(mochi, mallory), "open " + world},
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
		}, true, state_owned(world, mallory), "open " + world + `\deep`},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := state_faked(t)
			c.lay(f)
			if _, _, err := state_walk(f, world+`\deep`, "[world] data", c.create, true, access, judge); err == nil || err.Error() != c.want {
				t.Errorf("%v, want %q", err, c.want)
			}
			if slices.Contains(f.calls, c.beyond) {
				t.Errorf("the walk went on past the refusal: %q", f.calls)
			}
		})
	}
	t.Run("missing, and not to be made", func(t *testing.T) {
		f := state_faked(t)
		if _, _, err := state_walk(f, world, "", false, false, state_control, judge); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%v, want fs.ErrNotExist", err)
		}
		if f.at(world) != nil || slices.Contains(f.calls, "make "+world) {
			t.Error("a directory was made")
		}
	})
	t.Run("a volume's root", func(t *testing.T) {
		f := state_faked(t)
		want := `refused: C:\ is a volume's root; set [world] data in world.conf to a directory below it`
		if _, _, err := state_walk(f, `C:\`, "[world] data", true, true, access, judge); err == nil || err.Error() != want {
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
		want := state_owned(`C:\ProgramData`, `HOST\mallory (`+state_mallory+")")
		if _, _, err := state_walk(f, `X:\Mochi\world`, "[world] data", true, true, access, judge); err == nil || err.Error() != want {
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
		if _, _, err := state_walk(f, `X:\Mochi\world`, "[world] data", true, true, access, judge); err == nil || err.Error() != want {
			t.Errorf("%v, want %q", err, want)
		}
	})
	t.Run("a drive SUBST made, the way there sound", func(t *testing.T) {
		f := state_faked(t)
		f.letters[`X:\`] = f.at(`C:\ProgramData`)
		handle, _, err := state_walk(f, `X:\Mochi\world`, "[world] data", true, true, access, judge)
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
		handle, _, err := state_walk(f, `Z:\world`, "[world] data", true, true, access, judge)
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
		want := state_owned(`\\server\share\folder`, `HOST\mallory (`+state_mallory+")")
		if _, _, err := state_walk(f, `Z:\world`, "[world] data", true, true, access, judge); err == nil || err.Error() != want {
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
		{"the lock's list, unfinished", state_parsed(state_unfinished([]string{account})), true},
		{"the lock's list for other accounts, unfinished", state_parsed(state_unfinished([]string{"S-1-5-21-1004336348-1177238915-682003330-1003", account})), true},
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
	if got, want := state_unfinished([]string{account}), "D:PAI(D;;FA;;;S-1-0-0)(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;RC;;;OW)(A;OICI;FA;;;"+account+")"; got != want {
		t.Errorf("the unfinished list is %q, want %q", got, want)
	}
	for _, accounts := range [][]string{nil, {account}} {
		if !state_marked(state_parsed(state_unfinished(accounts))) {
			t.Errorf("%v: the unfinished list is not marked", accounts)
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

// TestStateFirstLockReplaces: a handle another account opened to the empty
// state directory before the lock could make it a junction once the check
// after the lock had passed, and one it opened to a file in it kept reading
// what the server wrote there. On a first lock the unfinished list goes on
// first, then the marker, so the directory is never empty; the top is read
// again and the tree judged, everything below the top made new, files copied
// to new objects and the old deleted, directories made again, an entry named
// only the replacement's suffix among them; the tree is judged again, and the
// lock's own list goes on once that is done. A start that finds the lock on
// locks nothing and replaces nothing again.
func TestStateFirstLockReplaces(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	f := state_faked(t)
	nodes := state_world(f)
	nodes[state_suffix] = f.file(state_join(world, state_suffix), "named as the suffix alone")
	if persistent, err := state_ready(f, world, "[world] data", nil, judge); err != nil || !persistent {
		t.Fatalf("%v, %v", persistent, err)
	}
	state_replaced(t, f, world, nodes, nil)
	if !slices.Equal(f.locks, []string{state_unfinished(nil), state_descriptor(nil)}) {
		t.Errorf("locked with %q, want the unfinished list, then the lock's", f.locks)
	}
	state_called(t, f, "lock "+world, "create "+world+`\`+state_marker, "read "+world, "read "+world+`\acme\deep\x`,
		"rename "+world+`\acme`, "read "+world+`\acme\deep\x`, "lock "+world)
	for _, call := range f.calls[:slices.Index(f.calls, "lock "+world)] {
		if strings.HasPrefix(call, "read "+world+`\`) || strings.HasPrefix(call, "list ") {
			t.Errorf("%s came before the lock", call)
		}
	}
	if slices.Contains(f.calls, "rename "+world+`\`+state_marker) {
		t.Error("the marker was replaced")
	}
	before := state_snapshot(f, world)
	f.calls, f.locks = nil, nil
	if _, err := state_ready(f, world, "[world] data", nil, judge); err != nil {
		t.Fatal(err)
	}
	if len(f.locks) != 0 {
		t.Errorf("locked again with %q", f.locks)
	}
	if after := state_snapshot(f, world); !maps.Equal(before, after) {
		t.Errorf("a start that found the lock on replaced %v with %v", before, after)
	}
	for _, call := range f.calls {
		if strings.Contains(call, `\acme\`) {
			t.Errorf("a start that found the lock on looked below the top level: %s", call)
		}
	}
}

// TestStateReplacementInterrupted: a start interrupted at any point of a first
// lock, before the lock, during the replacement or after it, leaves what the
// next start makes whole: every file new and holding what it did, nothing
// under the replacement's suffix, and the lock's list on. A start interrupted
// part way through the replacement left some entries as they were, so the
// unfinished list makes the next start replace everything again.
func TestStateReplacementInterrupted(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	f := state_faked(t)
	state_world(f)
	if _, err := state_ready(f, world, "[world] data", nil, judge); err != nil {
		t.Fatal(err)
	}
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
			if _, err := state_ready(f, world, "[world] data", nil, judge); err == nil || !strings.Contains(err.Error(), "interrupted") {
				t.Fatalf("%v, want the interruption", err)
			}
			f.hook = nil
			if _, err := state_ready(f, world, "[world] data", nil, judge); err != nil {
				t.Fatalf("the next start: %v", err)
			}
			state_replaced(t, f, world, nodes, nil)
		})
	}
}

// TestStateRelock: a lock that changes a protected list, one a lock or an
// administrator put on, goes on with the marker, judges the tree after it,
// and replaces nothing, whatever the list granted: only an administrator or
// SYSTEM can change a protected list, and what they granted is theirs to
// answer for. The re-lock takes their entries away, full control for another
// account among them, which the walk does not refuse on the directory about
// to be locked. A list that still inherits is a first lock.
func TestStateRelock(t *testing.T) {
	world := `C:\ProgramData\Mochi\world`
	administrator := "S-1-5-21-1004336348-1177238915-682003330-500"
	service := "S-1-5-80-1661659987-495270483-775816929-3625283894-1544851028"
	locked := func(t *testing.T, descriptor string) (*state_fake, map[string]*state_node) {
		f := state_faked(t)
		nodes := state_world(f)
		handle := f.handle(f.at(world))
		if err := f.lock(handle, descriptor); err != nil {
			t.Fatal(err)
		}
		f.close(handle)
		f.calls, f.locks = nil, nil
		return f, nodes
	}
	for _, c := range []struct {
		name       string
		descriptor string
		accounts   []string
	}{
		{"another of the server's accounts named", state_descriptor([]string{administrator}), []string{administrator, service}},
		{"another account allowed to read", state_descriptor(nil) + "(A;OICI;RC;;;" + state_users + ")", nil},
		{"Explorer's entry for an administrator's own account", state_descriptor(nil) + "(A;OICI;FA;;;" + administrator + ")", nil},
		{"full control for another account", state_descriptor(nil) + "(A;OICI;FA;;;" + state_mallory + ")", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, _ := locked(t, c.descriptor)
			before := state_snapshot(f, world)
			if _, err := state_ready(f, world, "[world] data", c.accounts, state_judging(c.accounts, state_names_of)); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(f.locks, []string{state_unfinished(c.accounts), state_descriptor(c.accounts)}) {
				t.Errorf("locked with %q, want the unfinished list, then the lock's", f.locks)
			}
			after := state_snapshot(f, world)
			delete(after, state_marker)
			if !maps.Equal(before, after) {
				t.Errorf("replaced %v with %v", before, after)
			}
			for _, call := range f.calls {
				if strings.HasPrefix(call, "rename ") {
					t.Errorf("a re-lock renamed: %s", call)
				}
			}
			state_called(t, f, "lock "+world, "read "+world+`\acme\deep\x`, "lock "+world)
			if entries := f.at(world).object.entries; !slices.Equal(entries, state_parsed(state_descriptor(c.accounts)).entries) {
				t.Errorf("the directory carries %+v, want the lock's list", entries)
			}
		})
	}
	t.Run("a list still inheriting", func(t *testing.T) {
		f := state_faked(t)
		nodes := state_world(f)
		f.calls = nil
		if _, err := state_ready(f, world, "[world] data", nil, state_judging(nil, state_names_of)); err != nil {
			t.Fatal(err)
		}
		state_replaced(t, f, world, nodes, nil)
	})
}

// TestStateRelockedTop: the walk passes over the state directory's own entries
// letting another account delete it, change its permissions or take
// ownership of it only when the directory is about to be locked and its list
// is protected and not null, as a lock or an administrator left it; the lock
// replaces them. A list that still inherits, one protected but null, another
// account's ownership, a directory above that lets another account delete
// what it holds, and any directory above with such entries, are refused as
// ever, and nothing is locked.
func TestStateRelockedTop(t *testing.T) {
	world := `C:\ProgramData\Mochi\world`
	mochi := `C:\ProgramData\Mochi`
	judge := state_judging(nil, state_names_of)
	mallory := `HOST\mallory (` + state_mallory + ")"
	full := state_entry{identity: state_mallory, mask: 0x001F01FF}
	for _, c := range []struct {
		name string
		lay  func(f *state_fake)
		want string
	}{
		{"a list still inheriting, with full control for another account", func(f *state_fake) {
			top := f.at(world)
			top.object.entries = append(top.object.entries, full)
		}, "refused: " + world + " lets " + mallory + " delete it, change its permissions and take ownership of it; remove that entry from its permissions, or take that right away"},
		{"a protected list that is null", func(f *state_fake) {
			f.at(world).object = state_object{owner: "S-1-5-18", null: true, protected: true}
		}, "refused: " + world + " has no access list, which lets every account do anything to it; give it one that grants only SYSTEM, Administrators and the accounts the server runs as"},
		{"a protected list, owned by another account", func(f *state_fake) {
			top := f.at(world)
			top.object.protected, top.object.owner = true, state_mallory
		}, state_owned(world, mallory)},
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
			if _, err := state_ready(f, world, "[world] data", nil, judge); err == nil || err.Error() != c.want {
				t.Errorf("%v, want %q", err, c.want)
			}
			if len(f.locks) != 0 {
				t.Errorf("locked with %q", f.locks)
			}
		})
	}
	// The walk to a directory not about to be locked, a configuration's,
	// passes over nothing.
	f := state_faked(t)
	state_world(f)
	top := f.at(world)
	top.object.protected = true
	top.object.entries = append(top.object.entries, full)
	want := "refused: " + world + " lets " + mallory + " delete it, change its permissions and take ownership of it; remove that entry from its permissions, or take that right away"
	if _, _, err := state_walk(f, world, "", false, false, state_control, judge); err == nil || err.Error() != want {
		t.Errorf("a walk to a directory not to be locked: %v, want %q", err, want)
	}
}

// TestStateConfirmed: the walk before a re-lock passes over entries letting
// another account delete the directory, so that account could move it away
// before the lock took the right from it, and put another in its place. Once
// the lock is on, the server walks to the directory again from the volume's
// root and refuses to start unless that reaches the very directory it
// locked; nothing there is refused the same way. A start where nothing moved
// passes.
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
			f := state_faked(t)
			state_world(f)
			handle := f.handle(f.at(world))
			if err := f.lock(handle, state_descriptor(nil)+"(A;OICI;FA;;;"+state_mallory+")"); err != nil {
				t.Fatal(err)
			}
			f.close(handle)
			f.locks = nil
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
				if c.replace {
					f.attach(above, "world", true)
				}
				return nil
			}
			if _, err := state_ready(f, world, "[world] data", nil, judge); err == nil || err.Error() != moved {
				t.Errorf("%v, want %q", err, moved)
			}
			if !slices.Equal(f.locks, []string{state_unfinished(nil), state_descriptor(nil)}) {
				t.Errorf("locked with %q, want the re-lock", f.locks)
			}
		})
	}
	f := state_faked(t)
	state_world(f)
	if _, err := state_ready(f, world, "[world] data", nil, judge); err != nil {
		t.Fatal(err)
	}
	f.calls = nil
	if _, err := state_ready(f, world, "[world] data", nil, judge); err != nil {
		t.Errorf("a start where nothing moved: %v", err)
	}
	state_called(t, f, `root C:\`, "read "+world, "reference "+world, `root C:\`, "open "+world, "read "+world, "reference "+world)
}

// TestStateUnfinishedRedone: a start that stops part way through a lock that
// changes the list, a re-lock as much as a first lock, whether it is
// interrupted as the list is passed down or refused once it is on, leaves the
// marker, and the next start does everything again as a first lock: it
// passes the list down again, judges the tree, makes what the directory holds
// new, and only then puts on the lock's own list.
func TestStateUnfinishedRedone(t *testing.T) {
	world := `C:\ProgramData\Mochi\world`
	judge := state_judging(nil, state_names_of)
	t.Run("a re-lock interrupted as the list is passed down", func(t *testing.T) {
		service := []string{"S-1-5-80-1661659987-495270483-775816929-3625283894-1544851028"}
		f := state_faked(t)
		nodes := state_world(f)
		handle := f.handle(f.at(world))
		if err := f.lock(handle, state_descriptor(nil)); err != nil {
			t.Fatal(err)
		}
		f.close(handle)
		f.hook = func(call string, _ string) error {
			if call == "lock" {
				return errors.New("interrupted")
			}
			return nil
		}
		if _, err := state_ready(f, world, "[world] data", service, state_judging(service, state_names_of)); err == nil || !strings.Contains(err.Error(), "interrupted") {
			t.Fatalf("%v, want the interruption", err)
		}
		f.hook = nil
		// The marker and the lock's entries reached the directory, but passing
		// them down stopped before it reached what is below it.
		f.at(world).object.entries = state_parsed(state_unfinished(service)).entries
		f.calls, f.locks = nil, nil
		if _, err := state_ready(f, world, "[world] data", service, state_judging(service, state_names_of)); err != nil {
			t.Fatalf("the next start: %v", err)
		}
		if !slices.Equal(f.locks, []string{state_unfinished(service), state_descriptor(service)}) {
			t.Errorf("locked with %q, want the unfinished list passed down again, then the lock's", f.locks)
		}
		state_called(t, f, "lock "+world, "read "+world+`\acme\deep\x`, "rename "+world+`\acme`, "lock "+world)
		state_replaced(t, f, world, nodes, service)
	})
	t.Run("refused once the list is on", func(t *testing.T) {
		f := state_faked(t)
		nodes := state_world(f)
		planted := f.file(world+`\acme\planted`, "a key of its own")
		planted.object.owner = state_mallory
		want := "cannot secure " + world + ": " + state_owned(world+`\acme\planted`, `HOST\mallory (`+state_mallory+")")
		if _, err := state_ready(f, world, "[world] data", nil, judge); err == nil || err.Error() != want {
			t.Fatalf("%v, want %q", err, want)
		}
		if !state_marked(f.at(world).object) || !f.at(world).object.protected {
			t.Errorf("the refusal left %+v, want the unfinished list on", f.at(world).object)
		}
		// Only an administrator can put the planted file right now.
		if _, err := state_ready(f, world, "[world] data", nil, judge); err == nil || err.Error() != want {
			t.Fatalf("the next start: %v, want the refusal again", err)
		}
		delete(f.at(world+`\acme`).children, "planted")
		f.locks = nil
		if _, err := state_ready(f, world, "[world] data", nil, judge); err != nil {
			t.Fatalf("the start once it is put right: %v", err)
		}
		if !slices.Equal(f.locks, []string{state_unfinished(nil), state_descriptor(nil)}) {
			t.Errorf("locked with %q, want the unfinished list, then the lock's", f.locks)
		}
		state_replaced(t, f, world, nodes, nil)
	})
}

// TestStateLockedAlready: a directory that carries the lock's list is not
// locked again, but is given its marker when that is missing, and what an
// interrupted replacement left under the suffix is finished: carried back
// under its own name, a copy found there deleted and made again, since it is
// not known to be whole.
func TestStateLockedAlready(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	f := state_faked(t)
	state_world(f)
	handle := f.handle(f.at(world))
	if err := f.lock(handle, state_descriptor(nil)); err != nil {
		t.Fatal(err)
	}
	f.close(handle)
	identity := f.at(world + `\world.id`)
	identity.name = "world.id" + state_suffix
	delete(f.at(world).children, "world.id")
	f.at(world).children[strings.ToLower(identity.name)] = identity
	f.lay(world+`\acme`+state_suffix, true)
	f.file(world+`\acme`+state_suffix+`\example.org`, "certificate")
	f.at(world + `\acme\example.org`).content = "cert"
	f.calls, f.locks = nil, nil
	if _, err := state_ready(f, world, "[world] data", nil, judge); err != nil {
		t.Fatal(err)
	}
	if len(f.locks) != 0 {
		t.Errorf("locked again with %q", f.locks)
	}
	for path, content := range map[string]string{"world.id": "id", `acme\example.org`: "certificate"} {
		if node := f.at(state_join(world, path)); node == nil || node.content != content {
			t.Errorf("%s is %+v, want it holding %q", path, node, content)
		}
	}
	if !identity.gone {
		t.Error("the world.id left under the suffix is still there")
	}
	for path := range state_snapshot(f, world) {
		if strings.Contains(path, state_suffix) {
			t.Errorf("%s is left", path)
		}
	}
	if f.at(world+`\`+state_marker) == nil {
		t.Error("no marker")
	}
}

// TestStateTreeRefuses: anything below the directory that would outlast the
// lock is refused, at the top level or below it, a file with other names at
// any depth among it; so is a file another account may write to or take
// away, through an entry the lock's passing down did not reach. The lock goes
// on first, unfinished, so the refusal leaves the directory closed to every
// other account while it is put right, and nothing else is changed.
func TestStateTreeRefuses(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	deep := world + `\acme\deep`
	for _, c := range []struct {
		name string
		lay  func(f *state_fake)
		want string
	}{
		{"a file with other names", func(f *state_fake) { f.at(deep + `\x`).links = 2 }, "refused: " + deep + `\x has other names (hard links); remove it`},
		{"a junction", func(f *state_fake) { f.lay(deep+`\junction`, true).reparse = true }, "refused: " + deep + `\junction is a link or a junction`},
		{"a reparse point that names nothing", func(f *state_fake) { f.at(deep+`\x`).reparse, f.at(deep+`\x`).tag = true, 0x80000013 },
			"refused: " + deep + `\x is a reparse point the server does not follow; replace it with a copy, which holds the same data without one: copy it out of the directory, delete it and copy it back`},
		{"another account's file", func(f *state_fake) { f.at(deep + `\x`).object.owner = state_mallory }, state_owned(deep+`\x`, `HOST\mallory (`+state_mallory+")")},
		{"another account's file at the top level", func(f *state_fake) { f.at(world + `\world.id`).object.owner = state_mallory }, state_owned(world+`\world.id`, `HOST\mallory (`+state_mallory+")")},
		{"a junction at the top level", func(f *state_fake) { f.lay(world+`\junction`, true).reparse = true }, "refused: " + world + `\junction is a link or a junction`},
		{"an entry of its own for Users", func(f *state_fake) {
			node := f.at(deep + `\x`)
			node.object.entries = append(node.object.entries, state_entry{identity: state_users, mask: 0x001200A9})
		}, "refused: " + deep + `\x gives BUILTIN\Users (S-1-5-32-545) rights of its own, which the lock would leave in place; remove that entry from its permissions`},
		// A file moved in from a tree granting Authenticated Users Modify, which
		// the lock's passing down did not reach.
		{"a file another account may change, its entry inherited", func(f *state_fake) {
			f.hook = func(call string, path string) error {
				if call == "list" && path == deep {
					node := f.at(deep + `\x`)
					node.object.entries = append(node.object.entries, state_entry{identity: "S-1-5-11", mask: 0x001301BF, flags: state_inherited})
				}
				return nil
			}
		}, "refused: " + deep + `\x lets S-1-5-11 delete it, write to it and append to it; replace it with a copy of itself made in the directory, or reset its permissions with: icacls "` + deep + `\x" /reset`},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := state_faked(t)
			state_world(f)
			c.lay(f)
			before := state_snapshot(f, world)
			want := "cannot secure " + world + ": " + c.want
			if _, err := state_ready(f, world, "[world] data", nil, judge); err == nil || err.Error() != want {
				t.Errorf("%v, want %q", err, want)
			}
			if !slices.Equal(f.locks, []string{state_unfinished(nil)}) {
				t.Errorf("locked with %q, want the unfinished list alone", f.locks)
			}
			if top := f.at(world).object; !top.protected || !state_marked(top) {
				t.Errorf("the directory carries %+v, want the unfinished list", top)
			}
			after := state_snapshot(f, world)
			if after[state_marker] == nil {
				t.Error("no marker")
			}
			delete(after, state_marker)
			if !maps.Equal(before, after) {
				t.Errorf("changed %v to %v", before, after)
			}
		})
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
	aside := acme + state_suffix
	// planting lays what lay makes as the replacement renames acme aside,
	// once the tree has been judged.
	planting := func(f *state_fake, lay func()) {
		planted := false
		f.hook = func(call string, path string) error {
			if call == "rename" && path == acme && !planted {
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
		}, state_owned(aside+`\planted`, `HOST\mallory (`+state_mallory+")")},
		{"a file with other names", func(f *state_fake) { f.file(acme+`\planted`, "elsewhere").links = 2 }, "refused: " + aside + `\planted has other names (hard links); remove it`},
		{"a link to a file", func(f *state_fake) { f.file(acme+`\planted`, "").reparse = true }, "refused: " + aside + `\planted is a link or a junction`},
		{"a junction holding something", func(f *state_fake) {
			junction := f.lay(acme+`\planted`, true)
			junction.reparse = true
			f.attach(junction, "inside", false)
		}, "refused: " + aside + `\planted is a link or a junction`},
		{"a deduplicated file", func(f *state_fake) {
			node := f.file(acme+`\planted`, "")
			node.reparse, node.tag = true, 0x80000013
		}, "refused: " + aside + `\planted ` + kept},
		{"an empty directory whose tag names nothing", func(f *state_fake) {
			node := f.lay(acme+`\planted`, true)
			node.reparse, node.tag = true, 0x9000001A
		}, "refused: " + aside + `\planted ` + kept},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := state_faked(t)
			state_world(f)
			planting(f, func() { c.lay(f) })
			want := "cannot secure " + world + ": " + c.want
			if _, err := state_ready(f, world, "[world] data", nil, judge); err == nil || err.Error() != want {
				t.Errorf("%v, want %q", err, want)
			}
			if f.at(acme+`\planted`) != nil {
				t.Error("what was planted was carried")
			}
			if f.at(aside+`\planted`) == nil {
				t.Error("what was planted was deleted")
			}
			if !state_marked(f.at(world).object) {
				t.Error("the refusal took the unfinished list off")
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
		if _, err := state_ready(f, world, "[world] data", nil, judge); err != nil {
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
// copying or deleting, or opening an entry to judge it. Any other failure is
// said as it is.
func TestStateReplacementHeld(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	world := `C:\ProgramData\Mochi\world`
	aside := world + `\acme` + state_suffix
	held := func(path string) string {
		return "cannot secure " + world + ": refused: " + path + " is held open by another process; restart the computer, then start Mochi World"
	}
	for _, c := range []struct {
		name string
		call string
		path string
		fail error
		want string
	}{
		{"a file below the top level", "open", aside + `\example.org`, state_violation, held(aside + `\example.org`)},
		{"an entry at the top level", "rename", world + `\world.id`, state_violation, held(world + `\world.id`)},
		{"a file being deleted", "remove", aside + `\deep\x`, state_violation, held(aside + `\deep\x`)},
		{"a file whose copy is refused", "copy", aside + `\example.org`, state_violation, held(aside + `\example.org`)},
		{"a copy whose name is still being deleted", "create", world + `\acme\example.org`, state_violation, held(world + `\acme\example.org`)},
		{"a directory whose name is still being deleted", "make", world + `\acme\deep`, state_violation, held(world + `\acme\deep`)},
		{"an entry at the top level judged", "open", world + `\mochi-world.log`, state_violation, held(world + `\mochi-world.log`)},
		{"an entry below judged", "open", world + `\acme\deep\x`, state_violation, held(world + `\acme\deep\x`)},
		{"another failure", "remove", world + `\world.id` + state_suffix, errors.New("the disk is full"), "cannot secure " + world + `: delete ` + world + `\world.id` + state_suffix + ": the disk is full"},
		{"another failure to copy", "copy", world + `\world.id` + state_suffix, errors.New("the disk is full"), "cannot secure " + world + `: copy ` + world + `\world.id` + state_suffix + ": the disk is full"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := state_faked(t)
			state_world(f)
			f.hook = func(call string, path string) error {
				if call == c.call && path == c.path {
					return c.fail
				}
				return nil
			}
			if _, err := state_ready(f, world, "[world] data", nil, judge); err == nil || err.Error() != c.want {
				t.Errorf("%v, want %q", err, c.want)
			}
		})
	}
}

// TestIniExamine: world.conf at the installer's path, the default beside it,
// and a [tls] file, are reached by a walk of their directory from its
// volume's root and opened relative to its handle, and refused when another
// account may write to one, replace it or planted it, as well as for what
// ini_refusal refuses. A missing file or directory is fs.ErrNotExist, and
// nothing is made.
func TestIniExamine(t *testing.T) {
	judge := state_judging(nil, state_names_of)
	path := `C:\ProgramData\Mochi\world.conf`
	mallory := `HOST\mallory (` + state_mallory + ")"
	for _, c := range []struct {
		name string
		lay  func(f *state_fake)
		want string // "" when accepted
	}{
		{"the installer's", func(f *state_fake) { f.file(path, "") }, ""},
		{"another account may write to it", func(f *state_fake) {
			node := f.file(path, "")
			node.object.entries = append(node.object.entries, state_entry{identity: "S-1-1-0", mask: 0x001F01FF, flags: state_inherited})
		}, "refused: " + path + " lets S-1-1-0 delete it, change its permissions, take ownership of it, write to it and append to it; remove that entry from its permissions, or take that right away"},
		{"another account's", func(f *state_fake) { f.file(path, "").object.owner = state_mallory }, state_owned(path, mallory)},
		{"a file with other names", func(f *state_fake) { f.file(path, "").links = 2 }, "refused: " + path + " has other names (hard links); remove it and create it again"},
		{"a link", func(f *state_fake) { f.file(path, "").reparse = true }, "refused: " + path + " is a link or a junction"},
		{"a directory", func(f *state_fake) { f.lay(path, true).object.entries = nil }, "refused: " + path + " is a directory"},
		{"a junction on the way", func(f *state_fake) { f.file(path, ""); f.at(`C:\ProgramData\Mochi`).reparse = true }, `refused: C:\ProgramData\Mochi is a link or a junction`},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := state_faked(t)
			c.lay(f)
			err := ini_examine(f, path, false, judge)
			if c.want == "" && err != nil {
				t.Errorf("refused: %v", err)
			} else if c.want != "" && (err == nil || err.Error() != c.want) {
				t.Errorf("%v, want %q", err, c.want)
			}
			state_called(t, f, `root C:\`, `open C:\ProgramData`, `open C:\ProgramData\Mochi`)
		})
	}
	for _, missing := range []string{path, `C:\ProgramData\Other\world.conf`} {
		f := state_faked(t)
		if err := ini_examine(f, missing, false, judge); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: %v, want fs.ErrNotExist", missing, err)
		}
		for _, call := range f.calls {
			if strings.HasPrefix(call, "make ") || strings.HasPrefix(call, "create ") {
				t.Errorf("%s: %s", missing, call)
			}
		}
	}
}

// state_unread is the end of the refusal of a [tls] key other accounts may
// read, naming the remedy: a copy, since a file moved keeps the entries it
// has, inherited ones too, until its permissions are reset.
const state_unread = "; copy it into the [world] data directory and delete the original, or move it there and then reset its permissions with: icacls \"<its new path>\" /reset"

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
			if want := "refused: " + path + " holds the private key and every account may read it" + state_unread; err == nil || err.Error() != want {
				t.Errorf("%s: %v, want %q", c.name, err, want)
			}
		default:
			if want := "refused: " + path + " holds the private key and lets " + c.holder + " read it" + state_unread; err == nil || err.Error() != want {
				t.Errorf("%s: %v, want %q", c.name, err, want)
			}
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
	if err := ini_examine(f, path, true, judge); err == nil || err.Error() != want {
		t.Errorf("a key Users may read: %v, want %q", err, want)
	}
	if err := ini_examine(f, path, false, judge); err != nil {
		t.Errorf("the same file as a certificate: refused: %v", err)
	}
	world := `C:\ProgramData\Mochi\world`
	handle := f.handle(f.lay(world, true))
	if err := f.lock(handle, state_descriptor(nil)); err != nil {
		t.Fatal(err)
	}
	f.close(handle)
	f.file(world+`\yourdomain.pem`, "")
	if err := ini_examine(f, world+`\yourdomain.pem`, true, judge); err != nil {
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
	if _, err := state_ready(f, world, "[world] data", accounts, state_judging(state_accounts([]string{administrator, ""}), state_names_of)); err != nil {
		t.Fatalf("the administrator's run: %v", err)
	}
	for _, entry := range f.at(world).object.entries {
		if entry.identity == administrator {
			t.Errorf("the lock names the administrator's own account: %+v", f.at(world).object.entries)
		}
	}
	f.file(world+`\world.id`, "id")
	f.account = "S-1-5-18"
	if _, err := state_ready(f, world, "[world] data", state_granted("S-1-5-18", nil, ""), state_judging(nil, state_names_of)); err != nil {
		t.Errorf("the service's start after it: %v", err)
	}
}
