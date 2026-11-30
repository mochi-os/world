// Mochi world: where the server keeps its state and configuration off Windows.
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

//go:build !windows

package main

import "os"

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

// ini_served refuses nothing off Windows, where the packages own the
// directories a [tls] certificate is kept in.
func ini_served(_ string, _ bool) error { return nil }

// ini_secret refuses nothing off Windows, where the packages own the
// directories a [tls] key is kept in.
func ini_secret(_ string, _ bool) error { return nil }

// state_guard does nothing off Windows, which has no junctions to refuse.
func state_guard() {}

// state_appoint does nothing off Windows, where what a process makes is its
// account's.
func state_appoint() error { return nil }

// ini_same reports whether path and installer, both there, are one file, as
// os.SameFile reads it.
func ini_same(path string, installer string) bool {
	first, err := os.Stat(path)
	if err != nil {
		return false
	}
	second, err := os.Stat(installer)
	return err == nil && os.SameFile(first, second)
}

// ini_place puts temporary, a configuration written whole, at path as a
// second name, which fails with fs.ErrExist when anything is at path already,
// and then removes temporary's own name.
func ini_place(temporary string, path string) error {
	if err := os.Link(temporary, path); err != nil {
		return err
	}
	return os.Remove(temporary)
}

// state_prepare does nothing off Windows: the packages make the directory and
// give it to the account the server runs as, and it has never moved.
func state_prepare() error { return nil }
