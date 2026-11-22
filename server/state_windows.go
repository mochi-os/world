// Mochi world: where the server keeps its state on Windows.
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

//go:build windows

package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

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
// default moved to ProgramData: the Unix path, on the current drive. Any local
// account may make that path, so state_move trusts nothing in it unchecked.
func state_previous() string {
	previous, err := filepath.Abs(`\var\lib\mochi-world`)
	if err != nil {
		return ""
	}
	return previous
}

// state_prepare readies the state directories at start: an earlier release's
// state is moved in, and each directory that holds the server's keys is locked
// down to SYSTEM, Administrators and the account the server runs as.
// ProgramData grants BUILTIN\Users read and create to everything beneath it,
// which would let any local account read the ACME account key and the
// certificates' private keys, and plant its own. The lock comes after the move,
// so what moved in takes it too.
func state_prepare() {
	current := state_directory()
	data := ini_string("world", "data", "")
	cache := ini_string("acme", "cache", "")
	previous := state_previous()
	if moved, err := state_migrate(previous, current, data, cache, certificate_hosts()); err != nil {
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

// state_reparse reports whether status is of a reparse point: a junction, a
// symbolic link, or anything else that sends a path elsewhere. Go reports a
// junction as irregular rather than as a link, and a deduplicated file as
// regular, so the attribute itself is read; a status that does not carry it is
// taken as one.
func state_reparse(status fs.FileInfo) bool {
	attributes, found := status.Sys().(*syscall.Win32FileAttributeData)
	return !found || attributes.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

// state_owner refuses path unless it is owned by SYSTEM, the Administrators
// group or the account the server runs as: what an earlier release made is
// owned by one of them, and what another local account made is that account's,
// planted for the server to adopt.
func state_owner(path string) error {
	descriptor, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("read the owner of %s: %w", path, err)
	}
	owner, _, err := descriptor.Owner()
	if err != nil {
		return fmt.Errorf("read the owner of %s: %w", path, err)
	}
	if owner == nil {
		return fmt.Errorf("refused: %s has no owner", path)
	}
	if owner.IsWellKnown(windows.WinLocalSystemSid) || owner.IsWellKnown(windows.WinBuiltinAdministratorsSid) {
		return nil
	}
	if user, err := state_user(); err == nil && owner.Equals(user) {
		return nil
	}
	return fmt.Errorf("refused: %s is owned by %s, not SYSTEM, Administrators or this server's account", path, owner)
}

// state_user is the SID of the account the server runs as.
func state_user() (*windows.SID, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("read this server's account: %w", err)
	}
	return user.User.Sid, nil
}

// state_secure applies state_descriptor, for the account the server runs as,
// to a directory, and through inheritance to what it holds. The MSI cannot: it
// is built with wixl, which rejects both <Permission> and <PermissionEx>, and
// doing it at each start also repairs an installation made before.
func state_secure(directory string) error {
	user, err := state_user()
	if err != nil {
		return err
	}
	descriptor, err := windows.SecurityDescriptorFromString(state_descriptor(user.String()))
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
