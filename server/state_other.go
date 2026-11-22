// Mochi world: where the server keeps its state and configuration off Windows.
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

//go:build !windows

package main

// state_directory is the default for [world] data and [acme] cache: the
// stable listing id, the ACME account key and the certificates.
func state_directory() string {
	return "/var/lib/mochi-world"
}

// ini_default is the configuration read when -f is not given.
func ini_default() string {
	return "/etc/mochi/world.conf"
}

// ini_installer is the configuration an installer ships a default for: none
// off Windows, where the packages install world.conf itself as a
// configuration file their package manager keeps.
func ini_installer() string {
	return ""
}

// ini_check refuses nothing off Windows, where no configuration is the
// installer's.
func ini_check(_ string) error { return nil }

// state_prepare does nothing off Windows: the packages make the directory and
// give it to the account the server runs as, and it has never moved.
func state_prepare() error { return nil }
