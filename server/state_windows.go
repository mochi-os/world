// Mochi world: where the server keeps its state on Windows.
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// state_directory is the default for [world] data and [acme] cache: the
// directory the installer makes for them, under ProgramData. The Unix path
// would resolve against the service's current drive to C:\var\lib\mochi-world,
// a folder that inherits the drive root's access list, which lets any local
// account change it, and with it the certificate private keys.
func state_directory() string {
	base := os.Getenv("ProgramData")
	if base == "" {
		base = `C:\ProgramData`
	}
	return filepath.Join(base, "Mochi", "world")
}

// state_previous is where [world] data and [acme] cache resolved before their
// default moved to ProgramData: the Unix path, on the current drive.
func state_previous() string {
	previous, err := filepath.Abs(`\var\lib\mochi-world`)
	if err != nil {
		return ""
	}
	return previous
}

// state_prepare readies the state directories at start: an earlier release's
// state is moved in, and each directory that holds the server's keys is locked
// down to SYSTEM and Administrators. ProgramData grants BUILTIN\Users read and
// create to everything beneath it, which would let any local account read the
// ACME account key and the certificates' private keys, and plant its own.
func state_prepare() {
	current := state_directory()
	data := ini_string("world", "data", "")
	cache := ini_string("acme", "cache", "")
	previous := state_previous()
	if moved, err := state_migrate(previous, current, data, cache); err != nil {
		warn("state: cannot move %s into %s: %v", previous, current, err)
	} else if moved > 0 {
		info("state: moved %d entries from %s into %s", moved, previous, current)
	}
	directories := []string{ini_string("world", "data", current)}
	if certificates := ini_string("acme", "cache", current); certificates != directories[0] && ini_string("acme", "hosts", "") != "" {
		directories = append(directories, certificates)
	}
	for _, directory := range directories {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			warn("state: cannot create %s: %v", directory, err)
			continue
		}
		if err := state_secure(directory); err != nil {
			warn("state: cannot secure %s: %v", directory, err)
		}
	}
}

// state_descriptor is a protected DACL giving SYSTEM and the Administrators
// group full control, inherited by every file and directory beneath. PAI stops
// ProgramData's permissive entry (BUILTIN\Users: read and create) from flowing
// back in.
const state_descriptor = "D:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"

// state_secure applies state_descriptor to a directory, and through
// inheritance to what it holds. The MSI cannot: it is built with wixl, which
// rejects both <Permission> and <PermissionEx>, and doing it at each start also
// repairs an installation made before. Core applies the same descriptor to its
// own data directory (directories_secure).
func state_secure(directory string) error {
	descriptor, err := windows.SecurityDescriptorFromString(state_descriptor)
	if err != nil {
		return fmt.Errorf("parse security descriptor: %w", err)
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		return fmt.Errorf("read DACL: %w", err)
	}
	err = windows.SetNamedSecurityInfo(
		directory,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, dacl, nil,
	)
	if err != nil {
		return fmt.Errorf("set DACL: %w", err)
	}
	return nil
}
