// Mochi world: moving the server's state to where it now lives.
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// state_migrate moves an earlier release's state from previous into current
// for whichever of [world] data and [acme] cache is left at its default: the
// listing id, world.id, is the first's, and everything else, the ACME account
// and certificates, is the second's. A key the operator set named where its
// state lived then and lives now, so nothing of its moves.
func state_migrate(previous string, current string, data string, cache string) (int, error) {
	if data != "" && cache != "" {
		return 0, nil
	}
	return state_move(previous, current, func(name string) bool {
		if name == "world.id" {
			return data == ""
		}
		return cache == ""
	})
}

// state_move moves the entries take accepts from previous into current, and
// reports how many moved. Nothing moves once current holds a world.id: the
// server has already run there, and its listing is that one. An entry current
// already holds stays where it was, since the server made its own since, and
// previous is removed once nothing is left in it.
func state_move(previous string, current string, take func(name string) bool) (int, error) {
	if previous == "" || filepath.Clean(previous) == filepath.Clean(current) {
		return 0, nil
	}
	if _, err := os.Stat(filepath.Join(current, "world.id")); !errors.Is(err, fs.ErrNotExist) {
		return 0, err
	}
	entries, err := os.ReadDir(previous)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(current, 0o700); err != nil {
		return 0, err
	}
	moved := 0
	for _, entry := range entries {
		name := entry.Name()
		if !take(name) {
			continue
		}
		destination := filepath.Join(current, name)
		if _, err := os.Lstat(destination); err == nil {
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			return moved, err
		}
		if err := os.Rename(filepath.Join(previous, name), destination); err != nil {
			return moved, err
		}
		moved++
	}
	_ = os.Remove(previous) // removes only an empty directory: anything left keeps it
	return moved, nil
}
