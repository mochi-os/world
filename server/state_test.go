// Mochi world: carrying the listing id over tests
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package main

import (
	"encoding/binary"
	"errors"
	"io/fs"
	"maps"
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

// TestStateTrusted: what a Windows state directory holds, and every directory
// on the way to it or to the configuration, may be owned by, and grant rights
// to, SYSTEM, the Administrators group, TrustedInstaller, which owns much of
// Windows and the root of the system drive, the server's own account or the
// account the installed service runs as. OWNER RIGHTS, CREATOR OWNER and
// CREATOR GROUP stand in an entry for the owner, the creator and the
// creator's group, and no account holds them. Any other account was planted,
// and an owner no SID names is no one's.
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
		{"S-1-3-4", nil, true}, // OWNER RIGHTS
		{"S-1-3-0", nil, true}, // CREATOR OWNER
		{"S-1-3-1", nil, true}, // CREATOR GROUP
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
// among them, and what to do.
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
	want := "refused: " + directory + ` is owned by HOST\mallory (` + other + "), not SYSTEM, TrustedInstaller, Administrators or one of its members, this server's account or the account the mochi-world service runs as; remove it or make Administrators its owner"
	if err := state_refusal(directory, "[world] data", false, other, `HOST\mallory`, trusted); err == nil || err.Error() != want {
		t.Errorf("a directory another account owns: %v, want %q", err, want)
	}
	if err := state_refusal(entry, "", false, other, "", trusted); err == nil || !strings.Contains(err.Error(), "owned by "+other+",") {
		t.Errorf("an unresolved owner: %v, want it refused, naming the SID", err)
	}
	if err := state_refusal(entry, "", false, "", "", trusted); err == nil || !strings.Contains(err.Error(), "owned by no account") {
		t.Errorf("no owner: %v, want it refused", err)
	}
	// A member of Administrators is trusted where the judge says so: the
	// Windows judge asks NetUserGetLocalGroups.
	member := func(owner string) bool { return owner == other || trusted(owner) }
	if err := state_refusal(entry, "", false, other, `HOST\administrator`, member); err != nil {
		t.Errorf("a file an administrator owns is refused: %v", err)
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
			allow(account, 0x001F01FF, 0), allow("S-1-3-4", 0x001F01FF, 0), allow("S-1-3-0", 0x10000000, 0), allow("S-1-3-1", 0x10000000, 0),
		), file | state_children, "", ""},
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
		{"a root another account owns", `D:\`, folder(other), "", nil, false, "refused: D:\\ is owned by " + mallory + ", not " + state_trustees + "; remove it or make Administrators its owner"},
		{"a root letting another account delete itself", `D:\`, folder("S-1-5-32-544", state_entry{identity: "S-1-5-11", mask: 0x001301BF, flags: 0x03}), "", nil, false, ""},
		{"a directory below the system drive's root", `C:\ProgramData`, sane, `C:\`, &root, false, ""},
		{"a junction", path, state_object{attributes: ini_directory | ini_reparse, persistent: true}, parent, &sane, false, "refused: " + path + " is a link or a junction; set [world] data in world.conf to the directory it leads to rather than linking to it"},
		{"a junction where nothing keeps access lists", path, state_object{attributes: ini_directory | ini_reparse}, parent, &sane, false, "refused: " + path + " is a link or a junction; set [world] data in world.conf to the directory it leads to rather than linking to it"},
		{"a file on the way", path, state_object{attributes: 0x00000020, persistent: true, owner: "S-1-5-18", entries: sound}, parent, &sane, false, "refused: " + path + " is not a directory"},
		{"a directory where nothing keeps access lists", path, state_object{attributes: ini_directory}, parent, &state_object{attributes: ini_directory}, false, ""},
		{"another account's directory", path, folder(other), parent, &sane, false, "refused: " + path + " is owned by " + mallory + ", not " + state_trustees + "; remove it or make Administrators its owner"},
		{"a directory another account may delete", path, folder("S-1-5-18", state_entry{identity: other, mask: state_delete, flags: state_inherited}), parent, &sane, false, "refused: " + path + " lets " + mallory + " delete it; remove that entry from its permissions, or take that right away"},
		{"a directory the drive's root passes Modify down to", `C:\var`, folder("S-1-5-18", state_entry{identity: "S-1-5-11", mask: 0x001301BF, flags: state_inherited | 0x03}), `C:\`, &root, false, `refused: C:\var lets S-1-5-11 delete it; remove that entry from its permissions, or take that right away`},
		{"a parent letting another account delete what it holds", path, sane, parent, &state_object{attributes: ini_directory, persistent: true, owner: "S-1-5-18", entries: []state_entry{{identity: other, mask: state_children}}}, false, "refused: " + parent + " lets " + mallory + " delete or rename what it holds; remove that entry from its permissions, or take that right away"},
		{"a root letting another account delete what it holds", `C:\ProgramData`, sane, `C:\`, &state_object{attributes: ini_directory, persistent: true, owner: "S-1-5-18", entries: []state_entry{{identity: "S-1-1-0", mask: 0x10000000}}}, false, `refused: C:\ lets S-1-1-0 delete or rename what it holds; remove that entry from its permissions, or take that right away`},
		{"a root with no access list", `C:\ProgramData`, sane, `C:\`, &state_object{attributes: ini_directory, persistent: true, owner: "S-1-5-18", null: true}, false, `refused: C:\ has no access list, which lets every account do anything to it; give it one that grants only SYSTEM, Administrators and the accounts the server runs as`},
		{"the configuration", configuration, state_object{attributes: 0x00000020, persistent: true, owner: "S-1-5-18", entries: sound}, path, &sane, true, ""},
		{"the configuration another account may write to", configuration, state_object{attributes: 0x00000020, persistent: true, owner: "S-1-5-18", entries: append(slices.Clone(sound), state_entry{identity: "S-1-1-0", mask: 0x001F01FF, flags: state_inherited})}, path, &sane, true, "refused: " + configuration + " lets S-1-1-0 delete it, change its permissions, take ownership of it, write to it and append to it; remove that entry from its permissions, or take that right away"},
		{"the configuration another account may append to", configuration, state_object{attributes: 0x00000020, persistent: true, owner: "S-1-5-18", entries: []state_entry{{identity: other, mask: state_append}}}, path, &sane, true, "refused: " + configuration + " lets " + mallory + " append to it; remove that entry from its permissions, or take that right away"},
		{"the configuration in a directory letting another account delete what it holds", configuration, state_object{attributes: 0x00000020, persistent: true, owner: "S-1-5-18", entries: sound}, path, &state_object{attributes: ini_directory, persistent: true, owner: "S-1-5-18", entries: []state_entry{{identity: other, mask: 0x001F01FF}}}, true, "refused: " + path + " lets " + mallory + " delete or rename what it holds; remove that entry from its permissions, or take that right away"},
		{"another account's configuration", configuration, state_object{attributes: 0x00000020, persistent: true, owner: other, entries: sound}, path, &sane, true, "refused: " + configuration + " is owned by " + mallory + ", not " + state_trustees + "; remove it or make Administrators its owner"},
		{"a configuration that is a link", configuration, state_object{attributes: 0x00000020 | ini_reparse, persistent: true}, path, &sane, true, "refused: " + configuration + " is a link or a junction"},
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
// below it inherit, and nothing else, so when it is first applied anything
// below the directory that would outlast it is refused, named: a link or a
// junction, an owner the judge does not trust, no access list, and an entry
// the object did not inherit granting such an account anything, inherit-only
// or not.
func TestStateExplicit(t *testing.T) {
	account := "S-1-5-21-1004336348-1177238915-682003330-1001"
	other := "S-1-5-21-1004336348-1177238915-682003330-1002"
	judge := state_judging([]string{account}, map[string]string{other: `HOST\mallory`, "S-1-5-32-545": `BUILTIN\Users`})
	path := `C:\ProgramData\Mochi\world\acme\example.org`
	object := func(owner string, entries ...state_entry) state_object {
		return state_object{attributes: 0x00000020, persistent: true, owner: owner, entries: entries}
	}
	for _, c := range []struct {
		name   string
		object state_object
		want   string // what the refusal says; "" when accepted
	}{
		{"what ProgramData passed down", object("S-1-5-18",
			state_entry{identity: "S-1-5-18", mask: 0x001F01FF, flags: state_inherited},
			state_entry{identity: "S-1-5-32-545", mask: 0x001200A9, flags: state_inherited},
			state_entry{identity: other, mask: 0x001F01FF, flags: state_inherited},
		), ""},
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
		{"another account's", object(other), "refused: " + path + ` is owned by HOST\mallory (` + other + "), not " + state_trustees + "; remove it or make Administrators its owner"},
		{"a link", state_object{attributes: 0x00000020 | ini_reparse, persistent: true}, "refused: " + path + " is a link or a junction"},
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
// mode, granting the running account and the service's; each directory is
// walked to from its volume's root, made one level at a time where missing
// rather than by os.MkdirAll, which followed whatever links were on the way;
// checked before the lock, so the lock never follows a planted link, and after
// it, so nothing planted in between survives; a volume with no access lists is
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
		"accounts := state_accounts([]string{user, state_service()})",
		"judge := state_judgement(accounts)",
		"for _, directory := range directories {",
		"object, err := state_walk(directory, keys[directory], true, judge)",
		"if err != nil {\n\t\t\treturn fmt.Errorf(",
		"if !object.persistent {\n\t\t\twarn(",
		"continue",
		"if err := state_check(directory, keys[directory], judge); err != nil {\n\t\t\treturn",
		"if err := state_secure(directory, keys[directory], accounts, judge); err != nil {\n\t\t\treturn",
		"if err := state_check(directory, keys[directory], judge); err != nil {\n\t\t\treturn",
		"state_migrate(previous, current, ini_string(\"world\", \"data\", \"\"), open)",
	)
	if !strings.Contains(body, "return state_open(path, judge)") {
		t.Error("state_prepare does not open the old world.id through state_open")
	}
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

// TestStateWalksFromTheRoot is pinned at source level: the Windows calls
// cannot run here. The checks looked at a state directory and the
// configuration themselves, so a junction or another account's directory on
// the way, or os.MkdirAll making the way, sent every open elsewhere. The way
// is now walked from the volume's root, each directory opened as itself by
// its \\?\ name and judged by state_step through that one handle, a missing
// one made by its \\?\ name only beneath one that passed and judged in turn.
func TestStateWalksFromTheRoot(t *testing.T) {
	body := source_function(t, "state_windows.go", "func state_walk(")
	source_order(t, "state_walk", body,
		"state_spelling(path)",
		"filepath.Abs(path)",
		"state_split(absolute)",
		"state_handle(root, windows.READ_CONTROL)",
		"state_volume(handle, root)",
		"state_read(handle, root, persistent)",
		"state_step(root, key, above, \"\", nil, false, judge)",
		"for _, name := range names {",
		"state_component(current, create, persistent)",
		"state_step(current, key, object, parent, &above, false, judge)",
		"above, parent = object, current",
	)
	body = source_function(t, "state_windows.go", "func state_component(")
	source_order(t, "state_component", body,
		"state_handle(path, windows.READ_CONTROL)",
		"errors.Is(err, fs.ErrNotExist) && create",
		"state_make(path)",
		"state_handle(path, windows.READ_CONTROL)",
		"state_read(handle, path, persistent)",
	)
	body = source_function(t, "state_windows.go", "func state_make(")
	source_order(t, "state_make", body, "state_absolute(path)", "windows.CreateDirectory(name, nil)", "!errors.Is(err, windows.ERROR_ALREADY_EXISTS)")
	body = source_function(t, "state_windows.go", "func state_absolute(")
	source_order(t, "state_absolute", body, "state_spelling(path)", "filepath.Abs(path)", "return state_long(path)")
	body = source_function(t, "state_windows.go", "func state_handle(")
	source_order(t, "state_handle", body, "state_absolute(path)", "windows.UTF16PtrFromString(long)", "windows.CreateFile(name, access,")
	body = source_function(t, "state_windows.go", "func state_read(")
	source_order(t, "state_read", body,
		"windows.GetFileType(handle)",
		"kind != windows.FILE_TYPE_DISK",
		"windows.GetFileInformationByHandle(handle, &information)",
		"if !security || object.attributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {\n\t\treturn object, nil",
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

// TestStateTrustsAdministratorsMembers is pinned at source level: an owner, or
// an account an entry grants, that is a member of Administrators, directly or
// through another group, is trusted. Only a SID the fixed list does not
// accept is asked about, each once, and only a user's: any failure is not
// trusted.
func TestStateTrustsAdministratorsMembers(t *testing.T) {
	body := source_function(t, "state_windows.go", "func state_judgement(")
	source_order(t, "state_judgement", body,
		"if state_trusted(identity, accounts) {\n\t\t\t\treturn true",
		"member, asked := members[identity]",
		"member = state_member(identity)",
		"members[identity] = member",
		"name: state_named",
	)
	body = source_function(t, "state_windows.go", "func state_member(")
	source_order(t, "state_member", body,
		"windows.StringToSid(identity)",
		"sid.LookupAccount(\"\")",
		"if err != nil || kind != windows.SidTypeUser {\n\t\treturn false",
		"domain + `\\` + account",
		"state_groups.Find() != nil",
		"state_groups.Call(0, uintptr(unsafe.Pointer(user)), 0, 1,\n\t\tuintptr(unsafe.Pointer(&buffer)), 0xFFFFFFFF,",
		"defer windows.NetApiBufferFree(buffer)",
		"if status != 0 || buffer == nil {\n\t\treturn false",
		"windows.LookupSID(\"\", windows.UTF16PtrToString(group))",
		"found.String() == \"S-1-5-32-544\"",
	)
	source, err := os.ReadFile("state_windows.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(source), "var state_groups = windows.NewLazySystemDLL(\"netapi32.dll\").NewProc(\"NetUserGetLocalGroups\")") {
		t.Error("NetUserGetLocalGroups is not loaded lazily from netapi32")
	}
}

// TestStateWalksTheTreeOnTheFirstLock is pinned at source level. The lock
// replaces what is inherited and nothing else, so what another account planted
// below the top level before it, and the entries it gave what it planted,
// outlasted it. When the directory does not carry the lock's access list
// already, everything below it is walked first, through handles, each entry
// opened as itself by its \\?\ name and its name checked, and refused as
// state_explicit says; once it does, only the top level is checked.
func TestStateWalksTheTreeOnTheFirstLock(t *testing.T) {
	body := source_function(t, "state_windows.go", "func state_secure(")
	source_order(t, "state_secure", body,
		"state_handle(directory, windows.READ_CONTROL|windows.WRITE_DAC|windows.FILE_LIST_DIRECTORY)",
		"current, err := state_examine(handle, directory, key, judge)",
		"windows.SecurityDescriptorFromString(state_descriptor(accounts))",
		"state_list(descriptor, ",
		"changed := !state_locked(current, target)\n\tif changed {\n\t\tif err := state_tree(handle, directory, judge); err != nil {\n\t\t\treturn err",
		"windows.SetSecurityInfo(\n\t\thandle,",
		// and again after it, for anything put there between the two
		"if changed {\n\t\treturn state_tree(handle, directory, judge)\n\t}",
	)
	if source, err := os.ReadFile("state_windows.go"); err != nil {
		t.Fatal(err)
	} else if strings.Contains(string(source), "repairs") {
		t.Error("state_windows.go still says the lock repairs an earlier installation")
	}
	body = source_function(t, "state_windows.go", "func state_tree(")
	source_order(t, "state_tree", body,
		"state_location(handle, directory)",
		"state_names(handle, directory)",
		"state_branch(base+`\\`+entry.name, entry.attributes, judge)",
	)
	body = source_function(t, "state_windows.go", "func state_branch(")
	source_order(t, "state_branch", body,
		"access |= windows.FILE_LIST_DIRECTORY",
		"state_handle(path, access)",
		"state_read(handle, shown, true)",
		"state_explicit(shown, object, judge)",
		"state_final(handle, path)",
		"state_names(handle, shown)",
		"state_branch(path+`\\`+entry.name, entry.attributes, judge)",
	)
	body = source_function(t, "state_windows.go", "func state_names(")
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
		"state_refusal(path, key, reparse, object.owner, name, judge.trusted)",
	)
	body = source_function(t, "state_windows.go", "func state_check(")
	source_order(t, "state_check", body,
		"state_handle(directory, windows.READ_CONTROL|windows.FILE_LIST_DIRECTORY)",
		"state_examine(handle, directory, key, judge)",
		"state_names(handle, directory)",
		"state_inspect(filepath.Join(directory, entry.name), judge)",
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
	source_order(t, "main_failure", body, "warn(format, values...)", "windows_service_event(fmt.Sprintf(format, values...))")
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
// it, are reached by a walk of their directory from its volume's root and then
// examined through one handle opened as the file itself, by the accounts the
// directories grant: refused when another account may write to it or replace
// it, as well as for what ini_refusal refuses. A missing file is not passed,
// since the path could be filled between the check and the read. Off Windows
// nothing is the installer's.
func TestConfigurationReadAsItself(t *testing.T) {
	body := source_function(t, "state_windows.go", "func ini_check(")
	source_order(t, "ini_check", body,
		"user, err := state_user()",
		"judge := state_judgement(state_accounts([]string{user, state_service()}))",
		"state_spelling(path)",
		"filepath.Abs(path)",
		"directory := filepath.Dir(absolute)",
		"above, err := state_walk(directory, \"\", false, judge)\n\tif err != nil {\n\t\treturn err\n\t}",
		"handle, err := state_handle(absolute, windows.READ_CONTROL)\n\tif err != nil {\n\t\treturn err\n\t}",
		"defer windows.CloseHandle(handle)",
		"object, err := state_read(handle, absolute, above.persistent)\n\tif err != nil {\n\t\treturn err\n\t}",
		"if err := state_step(absolute, \"\", object, directory, &above, true, judge); err != nil {\n\t\treturn err\n\t}",
		"return ini_refusal(absolute, object.attributes, object.links)",
	)
	if strings.Contains(body, "ErrNotExist") {
		t.Errorf("ini_check passes a missing file:\n%s", body)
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
	// Windows gives what the operator's path opens, following links with only
	// identification allowed; the installer's path is not opened before
	// ini_check walks to it.
	body = source_function(t, "state_windows.go", "func ini_same(")
	source_order(t, "ini_same", body,
		"filepath.Abs(installer)",
		"windows.UTF16PtrFromString(path)",
		"windows.CreateFile(name, 0,",
		"windows.FILE_FLAG_BACKUP_SEMANTICS|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)",
		"state_location(handle, path)",
		"state_same(final, absolute)",
	)
	if strings.Contains(body, "os.Stat") || strings.Contains(body, "UTF16PtrFromString(installer)") || strings.Contains(body, "FILE_FLAG_OPEN_REPARSE_POINT") {
		t.Errorf("ini_same opens the installer's path, or does not follow links as reading does:\n%s", body)
	}
	// The configuration is put in place by a rename that never replaces.
	body = source_function(t, "state_windows.go", "func ini_place(")
	source_order(t, "ini_place", body, "windows.MoveFileEx(from, to, windows.MOVEFILE_WRITE_THROUGH)")
	if strings.Contains(body, "REPLACE_EXISTING") {
		t.Errorf("ini_place may replace a configuration:\n%s", body)
	}
}
