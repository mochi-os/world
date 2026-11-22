// Mochi world: moving the server's state to where it now lives.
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
	"strings"

	"golang.org/x/net/idna"
)

// state_marker is the file a finished move leaves in the new directory. Once
// it is there nothing moves again, so the old path - one any local account may
// make - is never read after the first start that found it, or found nothing.
// The leading dot keeps it apart from every name autocert caches under.
const state_marker = ".moved"

// state_migrate moves an earlier release's state from previous into current
// for whichever of [world] data and [acme] cache is left at its default: the
// listing id, world.id, is the first's, and the ACME account and the
// certificates of hosts are the second's. A key the operator set named where
// its state lived then and lives now, so nothing of its moves.
func state_migrate(previous string, current string, data string, cache string, hosts []string) (int, error) {
	if data != "" && cache != "" {
		return 0, nil
	}
	return state_move(previous, current, state_names(data, cache, hosts))
}

// state_names is what an earlier release kept that the defaults still name: the
// ACME account key, under both names autocert has used for it, and each host's
// certificate, ECDSA and RSA, under the name autocert caches it by; then
// world.id, last, so the new directory holds no listing id until the rest is
// in. Challenge tokens are left behind: each lasts one validation.
func state_names(data string, cache string, hosts []string) []string {
	names := []string{}
	if cache == "" {
		names = append(names, "acme_account+key", "acme_account.key")
		for _, host := range hosts {
			name, err := idna.Lookup.ToASCII(host)
			name = strings.TrimSuffix(name, ".")
			if err != nil || name == "" || name == "." || filepath.Base(name) != name {
				continue
			}
			names = append(names, name, name+"+rsa")
		}
	}
	if data == "" {
		names = append(names, "world.id")
	}
	return names
}

// state_move moves the regular files of names from previous into current, and
// reports how many moved. It refuses previous unless state_trusted accepts it,
// moves no link, no directory and nothing it does not name, and leaves an
// entry current already holds where it was, since the server made its own
// since. previous is removed once nothing is left in it, and state_marker ends
// the move for good: a move refused or cut short is tried again next start.
func state_move(previous string, current string, names []string) (int, error) {
	if previous == "" || filepath.Clean(previous) == filepath.Clean(current) {
		return 0, nil
	}
	marker := filepath.Join(current, state_marker)
	if _, err := os.Lstat(marker); err == nil {
		return 0, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return 0, err
	}
	found, err := state_trusted(previous)
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(current, 0o700); err != nil {
		return 0, err
	}
	moved := 0
	if found {
		for _, name := range names {
			source := filepath.Join(previous, name)
			status, err := os.Lstat(source)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			} else if err != nil {
				return moved, err
			}
			if !status.Mode().IsRegular() || state_reparse(status) {
				warn("state: %s is not a regular file, so it stays", source)
				continue
			}
			if err := state_owner(source); err != nil {
				warn("state: %v, so it stays", err)
				continue
			}
			destination := filepath.Join(current, name)
			if _, err := os.Lstat(destination); err == nil {
				continue
			} else if !errors.Is(err, fs.ErrNotExist) {
				return moved, err
			}
			if err := os.Rename(source, destination); err != nil {
				return moved, err
			}
			moved++
		}
		_ = os.Remove(previous) // removes only an empty directory: anything left keeps it
	}
	return moved, os.WriteFile(marker, nil, 0o600)
}

// state_trusted reports whether previous is there to move from. It is refused
// unless it and every directory above it is a plain directory, so a link or a
// junction a local account planted cannot point the move at another
// directory's files, and unless state_owner accepts it, so a directory such an
// account made itself is not read at all.
func state_trusted(previous string) (bool, error) {
	previous = filepath.Clean(previous)
	if _, err := os.Lstat(previous); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	for path := previous; ; path = filepath.Dir(path) {
		status, err := os.Lstat(path)
		if err != nil {
			return false, err
		}
		if !status.IsDir() || state_reparse(status) {
			return false, fmt.Errorf("refused: %s is a link or not a directory", path)
		}
		if filepath.Dir(path) == path {
			break
		}
	}
	if err := state_owner(previous); err != nil {
		return false, err
	}
	return true, nil
}

// state_descriptor is the protected DACL the Windows state directories carry:
// full control, inherited by every file and directory beneath, for SYSTEM, the
// Administrators group and user, the SID of the account the server runs as. PAI
// stops ProgramData's permissive entry (BUILTIN\Users: read and create) from
// flowing back in. The account is named because owning a directory grants only
// the right to change its DACL, not to read through it: a server run as
// another account locked itself out of world.id and its certificates.
func state_descriptor(user string) string {
	descriptor := "D:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
	if user == "" || user == "S-1-5-18" { // LocalSystem is SY
		return descriptor
	}
	return descriptor + "(A;OICI;FA;;;" + user + ")"
}
