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
	unreadable := filepath.Join(directory, "unreadable.conf")
	os.WriteFile(unreadable, []byte("[world]\nname = x\n"), 0)
	if err := ini_load(unreadable, "", nil); err == nil && os.Geteuid() != 0 {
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
	if err := state_refusal(path, "", false, other, `HOST\mallory`, nil); err == nil || err.Error() != "refused: "+path+` is owned by HOST\mallory (`+other+"), not SYSTEM, Administrators or this server's account" {
		t.Errorf("another account's configuration: %v", err)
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

	t.Run("none yet", func(t *testing.T) {
		path := lay(t, "world.conf", "")
		checked := []string{}
		if seeded, err := ini_seed(path, path, ini_counting(&checked, nil)); err != nil || !seeded {
			t.Fatalf("seeded %v, %v; want world.conf made", seeded, err)
		}
		if got := holds(t, path); got != shipped {
			t.Errorf("world.conf holds %q, want the default", got)
		}
		if got := holds(t, path+".default"); got != shipped {
			t.Errorf("the default became %q", got)
		}
		if len(checked) != 1 || checked[0] != path+".default" {
			t.Errorf("checked %q, want the default once", checked)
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
		if seeded, err := ini_seed(path, path, ini_counting(&checked, errors.New("refused"))); err != nil || seeded {
			t.Errorf("seeded %v, %v; want the operator's world.conf kept", seeded, err)
		}
		if got := holds(t, path); got != operator {
			t.Errorf("world.conf holds %q, want the operator's", got)
		}
		if len(checked) > 0 {
			t.Errorf("checked %q, which is not copied", checked)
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
		if seeded, err := ini_seed(path, path, ini_counting(&[]string{}, refusal)); !errors.Is(err, refusal) || seeded {
			t.Errorf("seeded %v, %v; want the refusal", seeded, err)
		}
		if got := holds(t, path); got != "" {
			t.Errorf("a refused default left world.conf holding %q", got)
		}
	})
	// What is copied is what was there once the check had passed.
	t.Run("checked before it is read", func(t *testing.T) {
		path := lay(t, "world.conf", "")
		check := func(name string) error {
			return os.WriteFile(name, []byte("checked"), 0o644)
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
		if seeded, err := ini_seed(path, path, func(string) error { return missing }); err != nil || seeded {
			t.Errorf("seeded %v, %v; want nothing made", seeded, err)
		}
		if got := holds(t, path); got != "" {
			t.Errorf("a default the check found missing was copied: world.conf holds %q", got)
		}
	})
}
