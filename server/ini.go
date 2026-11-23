// Mochi world: Configuration (INI + MOCHI_<SECTION>_<KEY> environment overrides)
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
	"strconv"
	"strings"

	goini "gopkg.in/ini.v1"
)

var ini_file *goini.File

// ini_load reads the configuration file. A missing file is not an error — an
// open world server runs usefully on defaults alone — but one that is there
// and cannot be read or parsed is: running on defaults then drops every
// setting the operator made at once, a bind restricted to one interface back
// to all of them and a certificate back to the ephemeral one, behind a
// process that looks healthy. When path is installer, the configuration the
// installer's service is started with, any local account may create it while
// it is missing, so check, ini_check, refuses it first; a file check finds
// missing is not read even if one has appeared since.
func ini_load(path string, installer string, check func(string) error) error {
	if ini_installed(path, installer) {
		if err := check(path); errors.Is(err, fs.ErrNotExist) {
			info("configuration %s not found, using defaults", path)
			return nil
		} else if err != nil {
			return err
		}
	}
	file, err := goini.Load(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			info("configuration %s not found, using defaults", path)
			return nil
		}
		return fmt.Errorf("configuration %s: %w", path, err)
	}
	ini_file = file
	return nil
}

// ini_seed creates the configuration at path from the default the installer
// ships beside it, path + ".default", when path is installer and nothing is
// at path; it reports whether it did. The installer replaces the default as
// it likes and never installs world.conf, so the operator's file, edited,
// copied in or restored, is never replaced whatever its dates say. A path the
// operator chose is left alone. Nothing is opened by name before check,
// ini_check, has walked to it: the configuration is checked first, and one
// that is there, or refused, is left for ini_load; then the default, which any
// local account may create before the installer writes it, is checked and
// only then read. Its bytes are written whole to ini_temporary, synced, and
// put at path only if nothing is there yet (ini_place), so a crash leaves a
// stray copy rather than a configuration half written, and a configuration
// that appears meanwhile is kept. A stray copy an earlier start left is
// removed first.
func ini_seed(path string, installer string, check func(string) error) (bool, error) {
	if !ini_installed(path, installer) {
		return false, nil
	}
	if err := check(path); !errors.Is(err, fs.ErrNotExist) {
		return false, nil // the operator's, or refused, which ini_load reports
	}
	err := check(path + ".default")
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil // no default to make it from, or no directory to hold one
	} else if err != nil {
		return false, err
	}
	temporary := ini_temporary(path)
	if err := os.Remove(temporary); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	content, err := os.ReadFile(path + ".default")
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil // removed since it was checked
	} else if err != nil {
		return false, err
	}
	if err := ini_write(temporary, content); err != nil {
		return false, err
	}
	err = ini_place(temporary, path)
	if err != nil {
		_ = os.Remove(temporary)
	}
	if errors.Is(err, fs.ErrExist) {
		return false, nil // made meanwhile, and kept
	} else if err != nil {
		return false, err
	}
	return true, nil
}

// ini_temporary is where ini_seed writes the configuration at path before it
// puts it in place: a name beside it that is not path.
func ini_temporary(path string) string {
	return path + ".new"
}

// ini_write writes content to path, a file it creates, so one already there
// stops it, and syncs it to disk; on any failure the file is removed.
func ini_write(path string, content []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = file.Write(content)
	if err == nil {
		err = file.Sync()
	}
	if closed := file.Close(); err == nil {
		err = closed
	}
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}

// ini_installed reports whether path is installer, the configuration the
// installer's service is started with, "" off Windows: the same absolute path
// without regard to case, as Windows names files, or another spelling of it
// (ini_same), such as an 8.3 name.
func ini_installed(path string, installer string) bool {
	if installer == "" {
		return false
	}
	return strings.EqualFold(ini_absolute(path), ini_absolute(installer)) || ini_same(path, installer)
}

// ini_absolute is path absolute and clean, or only clean when it cannot be
// made absolute.
func ini_absolute(path string) string {
	if absolute, err := filepath.Abs(path); err == nil {
		return absolute
	}
	return filepath.Clean(path)
}

// The Windows file attributes ini_refusal reads.
const (
	ini_directory = 0x00000010 // FILE_ATTRIBUTE_DIRECTORY
	ini_reparse   = 0x00000400 // FILE_ATTRIBUTE_REPARSE_POINT
)

// ini_refusal is why the server refuses path, world.conf at the installer's
// path or the default beside it, given attributes, its Windows file
// attributes, and links, its number of names, once state_step has accepted
// it as a file or directory on disk that is not a link, has an owner the
// rules trust and that no other account may change; nil when it may be read.
// A hard link has the owner of the file it names, which may be one a trusted
// account owns and the account that made the link may write to, so a file
// with more than one name is refused.
func ini_refusal(path string, attributes uint32, links uint32) error {
	if attributes&ini_reparse != 0 {
		return state_refusal(path, "", true, "", "", nil)
	}
	if attributes&ini_directory != 0 {
		return fmt.Errorf("refused: %s is a directory", path)
	}
	if links > 1 {
		return fmt.Errorf("refused: %s has other names (hard links); remove it and create it again", path)
	}
	return nil
}

// ini_value returns the raw value for section/key, honouring the
// MOCHI_<SECTION>_<KEY> environment override, or "" when unset.
func ini_value(section string, key string) string {
	if v, found := os.LookupEnv("MOCHI_" + strings.ToUpper(section) + "_" + strings.ToUpper(key)); found {
		return v
	}
	if ini_file == nil {
		return ""
	}
	s := ini_file.Section(section)
	if s == nil || !s.HasKey(key) {
		return ""
	}
	return s.Key(key).String()
}

func ini_string(section string, key string, fallback string) string {
	v := ini_value(section, key)
	if v == "" {
		return fallback
	}
	return v
}

func ini_int(section string, key string, fallback int) int {
	v := ini_value(section, key)
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		warn("configuration %s.%s: not a number: %q", section, key, v)
		return fallback
	}
	return n
}

func ini_bool(section string, key string, fallback bool) bool {
	v := strings.ToLower(ini_value(section, key))
	switch v {
	case "":
		return fallback
	case "true", "yes", "on", "1":
		return true
	case "false", "no", "off", "0":
		return false
	default:
		// ini_int warns on a value it cannot read; silence here means a typo
		// like `public = ture` quietly unpublishes the server.
		warn("configuration %s.%s: not a boolean: %q", section, key, v)
		return fallback
	}
}
