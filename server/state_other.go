// Mochi world: where the server keeps its state off Windows.
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

//go:build !windows

package main

import "io/fs"

// state_directory is the default for [world] data and [acme] cache: the
// stable listing id, the ACME account key and the certificates.
func state_directory() string {
	return "/var/lib/mochi-world"
}

// state_prepare does nothing off Windows: the packages make the directory and
// give it to the account the server runs as, and it has never moved.
func state_prepare() {}

// state_reparse is false off Windows, where a link is the only thing that
// sends a path elsewhere and its mode says so.
func state_reparse(fs.FileInfo) bool { return false }

// state_owner accepts every owner off Windows, where state_move runs only
// under test.
func state_owner(string) error { return nil }
