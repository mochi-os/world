// Mochi world: configuration parsing
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestBooleanFallsBackOnRubbish — ini_int warns on a value it cannot read and
// keeps its default; ini_bool's default branch silently answered false, so
// `public = ture` quietly unpublished the server with nothing said anywhere.
func TestBooleanFallsBackOnRubbish(t *testing.T) {
	os.Setenv("MOCHI_WORLD_PUBLIC", "ture")
	t.Cleanup(func() { os.Unsetenv("MOCHI_WORLD_PUBLIC") })

	if !ini_bool("world", "public", true) {
		t.Error("a typo overrode a true default with false")
	}
	if ini_bool("world", "public", false) {
		t.Error("a typo overrode a false default with true")
	}
}

// TestBooleanReadsBothSpellings is the control: the fallback must not have
// swallowed the values that genuinely mean false.
func TestBooleanReadsBothSpellings(t *testing.T) {
	t.Cleanup(func() { os.Unsetenv("MOCHI_WORLD_PUBLIC") })
	for _, word := range []string{"false", "no", "off", "0", "FALSE", "Off"} {
		os.Setenv("MOCHI_WORLD_PUBLIC", word)
		if ini_bool("world", "public", true) {
			t.Errorf("%q did not read as false", word)
		}
	}
	for _, word := range []string{"true", "yes", "on", "1", "TRUE", "On"} {
		os.Setenv("MOCHI_WORLD_PUBLIC", word)
		if !ini_bool("world", "public", false) {
			t.Errorf("%q did not read as true", word)
		}
	}
	os.Unsetenv("MOCHI_WORLD_PUBLIC")
	if !ini_bool("world", "public", true) || ini_bool("world", "public", false) {
		t.Error("an unset key did not fall through to its default")
	}
}

// TestBrokenConfigurationIsAnError: a file that is there but cannot be read or
// parsed was one warning, and the server started on defaults - every bind,
// certificate and limit the operator set dropped at once behind a process that
// looked healthy. A missing file is still the defaults, as it always was.
func TestBrokenConfigurationIsAnError(t *testing.T) {
	previous := ini_file
	t.Cleanup(func() { ini_file = previous })
	directory := t.TempDir()
	if err := ini_load(filepath.Join(directory, "absent.conf"), "", nil); err != nil {
		t.Errorf("a missing configuration is an error: %v", err)
	}
	malformed := filepath.Join(directory, "malformed.conf")
	os.WriteFile(malformed, []byte("[world\nname = x\n"), 0644)
	if err := ini_load(malformed, "", nil); err == nil {
		t.Error("a malformed configuration loaded without an error")
	}
	// Windows reads no mode as unreadable: it only makes the file read-only.
	unreadable := filepath.Join(directory, "unreadable.conf")
	os.WriteFile(unreadable, []byte("[world]\nname = x\n"), 0)
	if err := ini_load(unreadable, "", nil); err == nil && os.Geteuid() != 0 && runtime.GOOS != "windows" {
		t.Error("an unreadable configuration loaded without an error")
	}
}

// ini_trusting is ini_check for a file it accepts: a missing file is
// fs.ErrNotExist, and any other is not refused.
func ini_trusting(path string) error {
	_, err := os.Lstat(path)
	return err
}

// ini_counting is a check that records each path it is given and answers
// answer.
func ini_counting(checked *[]string, answer error) func(string) error {
	return func(path string) error {
		*checked = append(*checked, path)
		return answer
	}
}

// TestConfigurationCheckedBeforeItIsRead: any local account may create
// world.conf at the installer's path while it is missing, and the service,
// running as LocalSystem, took whatever it said. There the configuration is
// checked before it is read, whether the server made it or it was there
// already, and a refusal stops the server; a file the check found missing is
// not read even if one has appeared since. A path the operator chose is not
// checked.
func TestConfigurationCheckedBeforeItIsRead(t *testing.T) {
	previous := ini_file
	t.Cleanup(func() { ini_file = previous })
	lay := func(t *testing.T) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "world.conf")
		if err := os.WriteFile(path, []byte("[world]\nname = Planted\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		ini_file = nil
		return path
	}
	t.Run("refused", func(t *testing.T) {
		path := lay(t)
		refusal := errors.New("refused: " + path + " is owned by HOST\\mallory")
		checked := []string{}
		if err := ini_load(path, path, ini_counting(&checked, refusal)); err != refusal {
			t.Errorf("err = %v, want the refusal as it stands", err)
		}
		if len(checked) != 1 || checked[0] != path {
			t.Errorf("checked %q, want the configuration once", checked)
		}
		if got := ini_value("world", "name"); got != "" {
			t.Errorf("a refused configuration was read: name is %q", got)
		}
	})
	t.Run("found missing", func(t *testing.T) {
		path := lay(t)
		missing := fmt.Errorf("open %s: %w", path, fs.ErrNotExist)
		if err := ini_load(path, path, func(string) error { return missing }); err != nil {
			t.Errorf("err = %v, want the defaults", err)
		}
		if got := ini_value("world", "name"); got != "" {
			t.Errorf("a configuration the check found missing was read: name is %q", got)
		}
	})
	t.Run("accepted", func(t *testing.T) {
		path := lay(t)
		if err := ini_load(path, path, ini_trusting); err != nil {
			t.Fatal(err)
		}
		if got := ini_value("world", "name"); got != "Planted" {
			t.Errorf("name is %q, want the configuration's", got)
		}
	})
	for _, c := range []struct {
		name      string
		installer string
	}{
		{"a path the operator chose", filepath.Join(t.TempDir(), "world.conf")},
		{"off Windows", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := lay(t)
			checked := []string{}
			if err := ini_load(path, c.installer, ini_counting(&checked, errors.New("refused"))); err != nil {
				t.Fatal(err)
			}
			if len(checked) > 0 {
				t.Errorf("checked %q", checked)
			}
			if got := ini_value("world", "name"); got != "Planted" {
				t.Errorf("name is %q, want the configuration's", got)
			}
		})
	}
}

// TestIniRefusal: once state_examine has refused anything but a file or
// directory on disk, a link or a junction, and an owner state_trusted does
// not accept, a directory is refused as well, and so is a file with more than
// one name: a hard link has the owner of the file it names, which a trusted
// account may own and the account that made the link may write to. Any other
// file is read.
func TestIniRefusal(t *testing.T) {
	state_known(t)
	path := `C:\ProgramData\Mochi\world.conf`
	for _, c := range []struct {
		name       string
		attributes uint32
		links      uint32
		want       string // what the refusal says; "" when accepted
	}{
		{"a file", 0x00000020, 1, ""},
		{"a normal file", 0x00000080, 1, ""},
		{"a read-only, hidden file", 0x00000001 | 0x00000002 | 0x00000020 | 0x00002000, 1, ""},
		{"a directory", ini_directory, 1, "refused: " + path + " is a directory"},
		{"a link", 0x00000020 | ini_reparse, 1, "refused: " + path + " is a link or a junction"},
		{"a junction", ini_directory | ini_reparse, 1, "refused: " + path + " is a link or a junction"},
		{"a hard link", 0x00000020, 2, "refused: " + path + " has other names (hard links); remove it and create it again"},
		{"one of many names", 0x00000080, 7, "refused: " + path + " has other names (hard links); remove it and create it again"},
	} {
		err := ini_refusal(path, c.attributes, c.links)
		if c.want == "" {
			if err != nil {
				t.Errorf("%s: refused: %v", c.name, err)
			}
		} else if err == nil || err.Error() != c.want {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
	// The owner and the link are judged as for an entry in a state directory.
	other := "S-1-5-21-1004336348-1177238915-682003330-1002"
	trusted := state_judging(nil, nil).trusted
	// Another account's is replaced by a copy made from an elevated command
	// prompt, never given another owner: the file would stay the one its
	// maker may hold a handle to.
	if err := state_refusal(path, "", false, other, `HOST\mallory`, trusted, state_below); err == nil || err.Error() != state_owned(path, `HOST\mallory (`+other+")", state_below) {
		t.Errorf("another account's configuration: %v", err)
	}
}

// ini_recording is ini_trusting that records each path it is given, and
// answers a path refusals names with its refusal instead.
func ini_recording(checked *[]string, refusals map[string]error) func(string) error {
	return func(path string) error {
		*checked = append(*checked, path)
		if refusal, found := refusals[path]; found {
			return refusal
		}
		return ini_trusting(path)
	}
}

// TestConfigurationInstalledHoweverSpelled: the installer's configuration is
// checked however -f names it: in another case, as Windows names files
// without regard to it, relative, with . or .. in it, or under another
// spelling that names the same file, here a link on the way, through the twin
// of ini_same used off Windows (TestIniSpelled runs the Windows one). A
// configuration elsewhere, or one not there, is the operator's.
func TestConfigurationInstalledHoweverSpelled(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the twin of ini_same used off Windows; TestIniSpelled runs the Windows one")
	}
	directory := t.TempDir()
	installer := filepath.Join(directory, "world.conf")
	if err := os.WriteFile(installer, []byte("[world]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(directory, alias); err != nil {
		t.Skip(err)
	}
	working, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	relative, err := filepath.Rel(working, installer)
	if err != nil {
		t.Fatal(err)
	}
	elsewhere := filepath.Join(t.TempDir(), "world.conf")
	if err := os.WriteFile(elsewhere, []byte("[world]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		path string
		want bool
	}{
		{"as it is", installer, true},
		{"in another case", filepath.Join(directory, "WORLD.CONF"), true},
		{"relative", relative, true},
		{"with . and ..", strings.Join([]string{directory, ".", "Mochi", "..", "world.conf"}, string(filepath.Separator)), true},
		{"through a link to its directory", filepath.Join(alias, "world.conf"), true},
		{"another file", elsewhere, false},
		{"missing, through the link", filepath.Join(alias, "other.conf"), false},
	} {
		if got := ini_installed(c.path, installer); got != c.want {
			t.Errorf("%s: ini_installed(%q) = %v, want %v", c.name, c.path, got, c.want)
		}
	}
	// The path is compared made absolute, so a relative -f naming the
	// installer's configuration while it is missing is still the installer's,
	// and is made from the default.
	missing := filepath.Join(directory, "missing.conf")
	if relative, err := filepath.Rel(working, missing); err != nil {
		t.Fatal(err)
	} else if !ini_installed(relative, missing) {
		t.Errorf("relative, and missing: ini_installed(%q, %q) = false", relative, missing)
	}
	if ini_installed(installer, "") {
		t.Error("off Windows a configuration is the installer's")
	}
}

// TestIniSpelled: on Windows the installer's configuration is recognised from
// the name Windows gives -f's directory with -f's last name after it,
// compared without case, whether or not the file is there: an 8.3 name, a
// link on the way or a SUBST drive. What the file itself leads to cannot make
// it another (#538): a link another account put at world.conf, leading
// elsewhere, is judged as the installer's configuration, which refuses it, not
// read as a path the operator chose. TestConfigurationInstalledHoweverSpelled
// runs the twin used off Windows.
func TestIniSpelled(t *testing.T) {
	installer := `C:\ProgramData\Mochi\world.conf`
	finals := map[string]string{
		`C:\Link\world.conf`:      `\\?\C:\ProgramData\Mochi\world.conf`,
		`C:\Link`:                 `\\?\C:\ProgramData\Mochi`,
		`C:\PROGRA~3\Mochi`:       `\\?\C:\ProgramData\Mochi`,
		`X:\Mochi`:                `\\?\C:\ProgramData\Mochi`,
		`C:\Alias`:                `\\?\C:\ProgramData\Mochi`,
		`C:\Alias\world.conf`:     `\\?\C:\Users\mallory\planted.conf`,
		`C:\Elsewhere`:            `\\?\C:\Elsewhere`,
		`C:\Elsewhere\world.conf`: `\\?\C:\Elsewhere\world.conf`,
		`C:\Elsewhere\link.conf`:  `\\?\C:\ProgramData\Mochi\world.conf`,
		`C:\Denied`:               `\\?\C:\ProgramData\Mochi`,
		`C:\`:                     `\\?\C:\`,
	}
	final := func(path string) (string, error) {
		if name, found := finals[path]; found {
			return name, nil
		}
		if path == `C:\Denied\world.conf` || strings.HasPrefix(path, `C:\Locked`) {
			return "", fs.ErrPermission
		}
		return "", &fs.PathError{Op: "open", Path: path, Err: fs.ErrNotExist}
	}
	for _, c := range []struct {
		name string
		path string
		want bool
	}{
		{"there, through a link", `C:\Link\world.conf`, true},
		{"there, another file", `C:\Elsewhere\world.conf`, false},
		{"missing, its directory by an 8.3 name", `C:\PROGRA~3\Mochi\world.conf`, true},
		{"missing, its directory on a SUBST drive", `X:\Mochi\world.conf`, true},
		{"missing, its last name in another case", `C:\PROGRA~3\Mochi\WORLD.CONF`, true},
		{"missing, another name in its directory", `C:\PROGRA~3\Mochi\other.conf`, false},
		{"missing, in another directory", `C:\Elsewhere\other.conf`, false},
		{"missing, and its directory too", `C:\Nowhere\world.conf`, false},
		{"missing, in a volume's root", `C:\world.conf`, false},
		{"there, not opened for another reason", `C:\Denied\world.conf`, true},
		{"there, a link at its last name leading elsewhere", `C:\Alias\world.conf`, true},
		{"there, a link elsewhere leading to it", `C:\Elsewhere\link.conf`, true},
		{"its directory not opened for another reason", `C:\Locked\world.conf`, true},
	} {
		if got := ini_spelled(c.path, installer, final); got != c.want {
			t.Errorf("%s: ini_spelled(%q) = %v, want %v", c.name, c.path, got, c.want)
		}
	}
	if !ini_spelled(`C:\world.conf`, `C:\world.conf`, final) {
		t.Error("missing, in a volume's root, as the installer's: not recognised")
	}
}

// TestConfigurationPlacedWithoutReplacing: the configuration made from the
// default is written whole and synced beside it, then put in place only if
// nothing is there, so whatever is there already is kept.
func TestConfigurationPlacedWithoutReplacing(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "world.conf")
	temporary := ini_temporary(path)
	if temporary == path || filepath.Dir(temporary) != directory {
		t.Fatalf("the copy is written at %q, want a name beside %q that is not it", temporary, path)
	}
	if err := ini_write(temporary, []byte("made")); err != nil {
		t.Fatal(err)
	}
	if err := ini_write(temporary, []byte("again")); !errors.Is(err, fs.ErrExist) {
		t.Errorf("writing over a copy: %v, want fs.ErrExist", err)
	}
	if content, err := os.ReadFile(temporary); err != nil || string(content) != "made" {
		t.Errorf("the copy holds %q, %v", content, err)
	}
	if err := os.WriteFile(path, []byte("the operator's"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ini_place(temporary, path); !errors.Is(err, fs.ErrExist) {
		t.Errorf("placing over a configuration: %v, want fs.ErrExist", err)
	}
	if content, err := os.ReadFile(path); err != nil || string(content) != "the operator's" {
		t.Errorf("the configuration holds %q, %v, want the operator's", content, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := ini_place(temporary, path); err != nil {
		t.Fatal(err)
	}
	if content, err := os.ReadFile(path); err != nil || string(content) != "made" {
		t.Errorf("the configuration holds %q, %v", content, err)
	}
	if _, err := os.Lstat(temporary); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the copy is still there beside the configuration: %v", err)
	}
}

// TestConfigurationSeededFromTheDefault: the Windows installer owned
// world.conf, and Windows Installer keeps an unversioned file at an upgrade
// only when it was modified after it was created, so a world.conf copied in or
// restored from a backup read as unedited and was replaced by the default. The
// installer ships world.conf.default instead, and the server makes world.conf
// from it only when there is none, and only at the installer's path.
func TestConfigurationSeededFromTheDefault(t *testing.T) {
	shipped := "# the installer's default\n#[world]\n#name = My world server\n"
	operator := "[world]\nname = Restored\n"
	// lay makes a directory holding the installer's default and, when
	// existing is not empty, a world.conf holding it, and returns the
	// configuration's path.
	lay := func(t *testing.T, name string, existing string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(path+".default", []byte(shipped), 0o644); err != nil {
			t.Fatal(err)
		}
		if existing != "" {
			if err := os.WriteFile(path, []byte(existing), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return path
	}
	// holds is what path holds, "" when nothing is there.
	holds := func(t *testing.T, path string) string {
		t.Helper()
		content, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			return ""
		} else if err != nil {
			t.Fatal(err)
		}
		return string(content)
	}
	// copies is the names beside path a copy of it is written under.
	copies := func(t *testing.T, path string) []string {
		t.Helper()
		entries, err := os.ReadDir(filepath.Dir(path))
		if err != nil {
			t.Fatal(err)
		}
		found := []string{}
		for _, entry := range entries {
			if ini_stray(entry.Name(), filepath.Base(path)) {
				found = append(found, entry.Name())
			}
		}
		return found
	}

	// The configuration is looked for first, through the check, which walks
	// to it before anything opens it by name, then the default; what is made
	// is the default whole, and no copy is left beside it.
	t.Run("none yet", func(t *testing.T) {
		path := lay(t, "world.conf", "")
		checked := []string{}
		if seeded, err := ini_seed(path, path, ini_recording(&checked, nil)); err != nil || !seeded {
			t.Fatalf("seeded %v, %v; want world.conf made", seeded, err)
		}
		if got := holds(t, path); got != shipped {
			t.Errorf("world.conf holds %q, want the default", got)
		}
		if got := holds(t, path+".default"); got != shipped {
			t.Errorf("the default became %q", got)
		}
		if !slices.Equal(checked, []string{path, path + ".default"}) {
			t.Errorf("checked %q, want the configuration, then the default", checked)
		}
		if left := copies(t, path); len(left) > 0 {
			t.Errorf("the copy was left beside world.conf: %q", left)
		}
	})
	// A restored file's dates say it was never edited: it is kept all the
	// same. The default is not copied, so it is not checked: one planted beside
	// a configuration stops nothing.
	t.Run("the operator's own", func(t *testing.T) {
		path := lay(t, "world.conf", operator)
		old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
		checked := []string{}
		if seeded, err := ini_seed(path, path, ini_recording(&checked, map[string]error{path + ".default": errors.New("refused")})); err != nil || seeded {
			t.Errorf("seeded %v, %v; want the operator's world.conf kept", seeded, err)
		}
		if got := holds(t, path); got != operator {
			t.Errorf("world.conf holds %q, want the operator's", got)
		}
		if !slices.Equal(checked, []string{path}) {
			t.Errorf("checked %q, want the configuration alone: the default is not copied", checked)
		}
	})
	// A configuration the check refuses stops the start with that refusal,
	// which may say the check moved it out: left for ini_load, its check
	// found nothing there and the server ran on the defaults. Nothing is
	// made in its place.
	t.Run("a refused configuration", func(t *testing.T) {
		path := lay(t, "world.conf", operator)
		checked := []string{}
		refusal := errors.New("refused: " + path + " is owned by HOST\\mallory")
		if seeded, err := ini_seed(path, path, ini_recording(&checked, map[string]error{path: refusal})); err != refusal || seeded {
			t.Errorf("seeded %v, %v; want the refusal itself", seeded, err)
		}
		if got := holds(t, path); got != operator {
			t.Errorf("world.conf holds %q, want it untouched", got)
		}
		if !slices.Equal(checked, []string{path}) {
			t.Errorf("checked %q, want the configuration alone", checked)
		}
	})
	// Copies earlier starts left behind, interrupted before one was put in
	// place, are removed, the fixed name earlier releases used among them,
	// and the configuration made whole; another file named like one is not
	// a copy, and is kept. Each start writes under a name of its own.
	t.Run("a stray copy", func(t *testing.T) {
		path := lay(t, "world.conf", "")
		temporary := ini_temporary(path)
		if temporary == ini_temporary(path) || !ini_stray(filepath.Base(temporary), "world.conf") {
			t.Errorf("the copy is written at %q, the same name twice or one not swept", temporary)
		}
		for _, stray := range []string{temporary, path + ".new", filepath.Join(filepath.Dir(path), "WORLD.CONF.NEW")} {
			if err := os.WriteFile(stray, []byte("# half"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		kept := path + ".new-draft"
		if err := os.WriteFile(kept, []byte(operator), 0o644); err != nil {
			t.Fatal(err)
		}
		if seeded, err := ini_seed(path, path, ini_trusting); err != nil || !seeded {
			t.Fatalf("seeded %v, %v; want world.conf made", seeded, err)
		}
		if got := holds(t, path); got != shipped {
			t.Errorf("world.conf holds %q, want the default", got)
		}
		if left := copies(t, path); len(left) > 0 {
			t.Errorf("the stray copies are still there: %q", left)
		}
		if got := holds(t, kept); got != operator {
			t.Errorf("%s holds %q, want it kept", kept, got)
		}
	})
	// One that cannot be removed, which any local account can leave at the
	// name in ProgramData\Mochi (a directory holding a file), is passed over:
	// the copy is written under a fresh name, and the start goes on.
	t.Run("a stray copy that will not go", func(t *testing.T) {
		path := lay(t, "world.conf", "")
		for _, stray := range []string{ini_temporary(path), path + ".new"} {
			if err := os.MkdirAll(filepath.Join(stray, "held"), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if seeded, err := ini_seed(path, path, ini_trusting); err != nil || !seeded {
			t.Errorf("seeded %v, %v; want world.conf made", seeded, err)
		}
		if got := holds(t, path); got != shipped {
			t.Errorf("world.conf holds %q, want the default", got)
		}
	})
	// A configuration that appears after the check, before the copy is put in
	// place, is kept, and the copy removed.
	t.Run("one made meanwhile", func(t *testing.T) {
		path := lay(t, "world.conf", "")
		check := func(name string) error {
			if name == path+".default" {
				if err := os.WriteFile(path, []byte(operator), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			return ini_trusting(name)
		}
		if seeded, err := ini_seed(path, path, check); err != nil || seeded {
			t.Errorf("seeded %v, %v; want the one made meanwhile kept", seeded, err)
		}
		if got := holds(t, path); got != operator {
			t.Errorf("world.conf holds %q, want the one made meanwhile", got)
		}
		if left := copies(t, path); len(left) > 0 {
			t.Errorf("the copy was left beside world.conf: %q", left)
		}
	})
	t.Run("a path the operator chose", func(t *testing.T) {
		path := lay(t, "world.conf", "")
		installer := filepath.Join(t.TempDir(), "world.conf")
		if seeded, err := ini_seed(path, installer, ini_trusting); err != nil || seeded {
			t.Errorf("seeded %v, %v; want nothing made", seeded, err)
		}
		if got := holds(t, path); got != "" {
			t.Errorf("world.conf at a path the operator chose was made, holding %q", got)
		}
	})
	t.Run("off Windows", func(t *testing.T) {
		path := lay(t, "world.conf", "")
		if seeded, err := ini_seed(path, "", ini_trusting); err != nil || seeded {
			t.Errorf("seeded %v, %v; want nothing made", seeded, err)
		}
		if got := holds(t, path); got != "" {
			t.Errorf("world.conf was made off Windows, holding %q", got)
		}
	})
	// Windows names files without regard to case.
	t.Run("the installer's path in another case", func(t *testing.T) {
		path := lay(t, "World.conf", "")
		if seeded, err := ini_seed(path, filepath.Join(filepath.Dir(path), "world.conf"), ini_trusting); err != nil || !seeded {
			t.Errorf("seeded %v, %v; want world.conf made", seeded, err)
		}
	})
	t.Run("no default", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "world.conf")
		if seeded, err := ini_seed(path, path, ini_trusting); err != nil || seeded {
			t.Errorf("seeded %v, %v; want nothing made", seeded, err)
		}
		if got := holds(t, path); got != "" {
			t.Errorf("world.conf was made with no default, holding %q", got)
		}
	})
	t.Run("no directory", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "Mochi", "world.conf")
		if seeded, err := ini_seed(path, path, ini_trusting); err != nil || seeded {
			t.Errorf("seeded %v, %v; want nothing made", seeded, err)
		}
	})
	// Any local account may create world.conf.default before the installer
	// writes it, so it is checked before it is copied: a refused one stops the
	// server and leaves no world.conf behind.
	t.Run("a refused default", func(t *testing.T) {
		path := lay(t, "world.conf", "")
		refusal := errors.New("refused: " + path + ".default is owned by HOST\\mallory")
		if seeded, err := ini_seed(path, path, ini_recording(&[]string{}, map[string]error{path + ".default": refusal})); !errors.Is(err, refusal) || seeded {
			t.Errorf("seeded %v, %v; want the refusal", seeded, err)
		}
		if got := holds(t, path); got != "" {
			t.Errorf("a refused default left world.conf holding %q", got)
		}
		if left := copies(t, path); len(left) > 0 {
			t.Errorf("a refused default left a copy beside world.conf: %q", left)
		}
	})
	// What is copied is what was there once the check had passed.
	t.Run("checked before it is read", func(t *testing.T) {
		path := lay(t, "world.conf", "")
		check := func(name string) error {
			if name == path+".default" {
				if err := os.WriteFile(name, []byte("checked"), 0o644); err != nil {
					return err
				}
			}
			return ini_trusting(name)
		}
		if seeded, err := ini_seed(path, path, check); err != nil || !seeded {
			t.Fatalf("seeded %v, %v; want world.conf made", seeded, err)
		}
		if got := holds(t, path); got != "checked" {
			t.Errorf("world.conf holds %q, want the default as it was checked", got)
		}
	})
	// A default the check found missing is not read even if one has appeared
	// since.
	t.Run("a default found missing", func(t *testing.T) {
		path := lay(t, "world.conf", "")
		missing := fmt.Errorf("open %s.default: %w", path, fs.ErrNotExist)
		check := func(name string) error {
			if name == path+".default" {
				return missing
			}
			return ini_trusting(name)
		}
		if seeded, err := ini_seed(path, path, check); err != nil || seeded {
			t.Errorf("seeded %v, %v; want nothing made", seeded, err)
		}
		if got := holds(t, path); got != "" {
			t.Errorf("a default the check found missing was copied: world.conf holds %q", got)
		}
	})
}
