// Mochi world: carrying the listing id over tests
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package main

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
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

// TestStateTrusted: what a Windows state directory holds may be owned by
// SYSTEM, the Administrators group, the server's own account or the account
// the installed service runs as; an entry any other account owns was planted,
// and an owner no SID names is no one's.
func TestStateTrusted(t *testing.T) {
	account := "S-1-5-21-1004336348-1177238915-682003330-1001"
	service := "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"
	accounts := []string{account, service}
	for _, c := range []struct {
		owner    string
		accounts []string
		want     bool
	}{
		{"S-1-5-18", accounts, true},     // SYSTEM
		{"S-1-5-32-544", accounts, true}, // Administrators
		{account, accounts, true},
		{service, accounts, true},
		{service, []string{account}, false},
		{"S-1-5-21-1004336348-1177238915-682003330-1002", accounts, false},
		{"S-1-5-32-545", accounts, false}, // Users
		{"S-1-5-11", accounts, false},     // Authenticated Users
		{"S-1-1-0", accounts, false},      // Everyone
		{"S-1-3-4", accounts, false},      // OWNER RIGHTS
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
// directory names the setting to use instead. An owner state_trusted does not
// accept is refused, named.
func TestStateRefusal(t *testing.T) {
	accounts := []string{"S-1-5-21-1004336348-1177238915-682003330-1001"}
	other := "S-1-5-21-1004336348-1177238915-682003330-1002"
	directory := `C:\ProgramData\Mochi\world`
	entry := directory + `\world.id`
	if err := state_refusal(directory, "[world] data", false, "S-1-5-18", "", accounts); err != nil {
		t.Errorf("SYSTEM's directory is refused: %v", err)
	}
	if err := state_refusal(entry, "", false, accounts[0], "", accounts); err != nil {
		t.Errorf("the server's own file is refused: %v", err)
	}
	if err := state_refusal(directory, "[world] data", true, "S-1-5-18", "", accounts); err == nil || !strings.Contains(err.Error(), directory+" is a link or a junction") || !strings.Contains(err.Error(), "set [world] data in world.conf") {
		t.Errorf("a junction at the directory, owned by SYSTEM: %v, want it refused, naming [world] data", err)
	}
	if err := state_refusal(directory, "[world] data and [acme] cache", true, "", "", accounts); err == nil || !strings.Contains(err.Error(), "set [world] data and [acme] cache in world.conf") {
		t.Errorf("a junction at the shared directory: %v, want it refused, naming both settings", err)
	}
	if err := state_refusal(entry, "", true, "S-1-5-18", "", accounts); err == nil || !strings.Contains(err.Error(), entry+" is a link or a junction") || strings.Contains(err.Error(), "world.conf") {
		t.Errorf("a junction in the directory: %v, want it refused", err)
	}
	if err := state_refusal(directory, "[world] data", false, other, `HOST\mallory`, accounts); err == nil || !strings.Contains(err.Error(), directory+` is owned by HOST\mallory (`+other+`)`) {
		t.Errorf("a directory another account owns: %v, want it refused, naming the owner", err)
	}
	if err := state_refusal(entry, "", false, other, "", accounts); err == nil || !strings.Contains(err.Error(), "owned by "+other+",") {
		t.Errorf("an unresolved owner: %v, want it refused, naming the SID", err)
	}
	if err := state_refusal(entry, "", false, "", "", accounts); err == nil || !strings.Contains(err.Error(), "owned by no account") {
		t.Errorf("no owner: %v, want it refused", err)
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
	} {
		if got := state_same(c.final, path); got != c.want {
			t.Errorf("state_same(%q) = %v, want %v", c.final, got, c.want)
		}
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
// checked before the lock, so the lock never follows a planted link, and after
// it, so nothing planted in between survives; a volume with no access lists is
// passed over, and every other failure stops the server.
func TestStatePrepareLocksInEveryMode(t *testing.T) {
	body := source_function(t, "state_windows.go", "func state_prepare(")
	if strings.Contains(body, "IsWindowsService") {
		t.Errorf("state_prepare still asks whether it is the service:\n%s", body)
	}
	source_order(t, "state_prepare", body,
		"user, err := state_user()",
		"accounts := state_accounts([]string{user, state_service()})",
		"for _, directory := range directories {",
		"os.MkdirAll(directory, 0o700)",
		"lockable, err := state_volume(directory)",
		"if err != nil {\n\t\t\treturn fmt.Errorf(",
		"if !lockable {\n\t\t\twarn(",
		"continue",
		"if err := state_check(directory, keys[directory], accounts); err != nil {\n\t\t\treturn",
		"if err := state_secure(directory, keys[directory], accounts); err != nil {\n\t\t\treturn",
		"if err := state_check(directory, keys[directory], accounts); err != nil {\n\t\t\treturn",
		"state_migrate(previous, current, ini_string(\"world\", \"data\", \"\"), open)",
	)
	if !strings.Contains(body, "return state_open(path, accounts)") {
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
		"state_handle(directory, windows.READ_CONTROL)",
		"windows.GetVolumeInformationByHandle(handle, nil, 0, nil, nil, &flags, nil, 0)",
		"return state_lockable(flags), nil",
	)
}

// TestStateReadsEachObjectThroughOneHandle is pinned at source level. The
// check read a path's attributes with Lstat and its owner by name, and the
// lock was set by name, which follows a junction; each is now read, and the
// lock set, through one handle opened as the object itself, which the
// directory's is examined through just before the lock.
func TestStateReadsEachObjectThroughOneHandle(t *testing.T) {
	source, err := os.ReadFile("state_windows.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"SetNamedSecurityInfo", "GetNamedSecurityInfo", "os.Lstat", "os.Stat"} {
		if strings.Contains(string(source), name) {
			t.Errorf("state_windows.go reads or locks a path by name with %s", name)
		}
	}
	body := source_function(t, "state_windows.go", "func state_handle(")
	if !strings.Contains(body, "windows.CreateFile(name, access,\n\t\twindows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,\n\t\tnil, windows.OPEN_EXISTING,\n\t\twindows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)") {
		t.Errorf("state_handle does not open the object itself, sharing everything:\n%s", body)
	}
	body = source_function(t, "state_windows.go", "func state_inspect(")
	source_order(t, "state_inspect", body, "state_handle(path, windows.READ_CONTROL)", "state_examine(handle, path, key, accounts)")
	body = source_function(t, "state_windows.go", "func state_examine(")
	source_order(t, "state_examine", body,
		"windows.GetFileType(handle)",
		"kind != windows.FILE_TYPE_DISK",
		"windows.GetFileInformationByHandle(handle, &information)",
		"windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)",
		"state_refusal(path, key, reparse, owner, name, accounts)",
	)
	body = source_function(t, "state_windows.go", "func state_check(")
	source_order(t, "state_check", body,
		"state_inspect(directory, key, accounts)",
		"os.ReadDir(directory)",
		"state_inspect(filepath.Join(directory, entry.Name()), \"\", accounts)",
	)
	body = source_function(t, "state_windows.go", "func state_secure(")
	source_order(t, "state_secure", body,
		"state_handle(directory, windows.READ_CONTROL|windows.WRITE_DAC)",
		"state_examine(handle, directory, key, accounts)",
		"state_descriptor(accounts)",
		"windows.SetSecurityInfo(\n\t\thandle,",
	)
}

// TestStateOpensTheOldIdentityAsItself is pinned at source level. The old
// world.id was opened with os.Open, at every start, as SYSTEM, through any
// link: a junction to \RPC Control and an object manager link to a named pipe
// handed the pipe's owner SYSTEM to act as. Each directory on the way is
// examined first, the file is opened as itself with only identification
// allowed, and nothing is read before it is shown to be a regular file on
// disk at the path it was opened by.
func TestStateOpensTheOldIdentityAsItself(t *testing.T) {
	body := source_function(t, "state_windows.go", "func state_open(")
	source_order(t, "state_open", body,
		"state_components(path)",
		"for _, component := range components[:len(components)-1] {",
		"state_inspect(component, \"\", accounts)",
		"windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING,\n\t\twindows.FILE_FLAG_OPEN_REPARSE_POINT|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)",
		"state_examine(handle, path, \"\", accounts)",
		"attributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0",
		"state_final(handle, path)",
		"file.Close()",
		"return file, nil",
	)
	body = source_function(t, "state_windows.go", "func state_final(")
	source_order(t, "state_final", body, "windows.GetFinalPathNameByHandle(handle,", "!state_same(final, path)")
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
// it, are examined as the state directories' entries are, through one handle
// opened as the file itself and by the accounts the directories grant, and a
// missing file is not passed, since the path could be filled between the
// check and the read. Off Windows nothing is the installer's.
func TestConfigurationReadAsItself(t *testing.T) {
	body := source_function(t, "state_windows.go", "func ini_check(")
	source_order(t, "ini_check", body,
		"user, err := state_user()",
		"accounts := state_accounts([]string{user, state_service()})",
		"handle, err := state_handle(path, windows.READ_CONTROL)\n\tif err != nil {\n\t\treturn err\n\t}",
		"defer windows.CloseHandle(handle)",
		"attributes, links, err := state_examine(handle, path, \"\", accounts)\n\tif err != nil {\n\t\treturn err\n\t}",
		"return ini_refusal(path, attributes, links)",
	)
	if strings.Contains(body, "ErrNotExist") {
		t.Errorf("ini_check passes a missing file:\n%s", body)
	}
	// The number of names comes from the handle the attributes do.
	body = source_function(t, "state_windows.go", "func state_examine(")
	source_order(t, "state_examine", body,
		"windows.GetFileInformationByHandle(handle, &information)",
		"return information.FileAttributes, information.NumberOfLinks, state_refusal(",
	)
	body = source_function(t, "state_other.go", "func ini_installer(")
	if !strings.Contains(body, "return \"\"") {
		t.Errorf("off Windows a configuration is the installer's:\n%s", body)
	}
}
