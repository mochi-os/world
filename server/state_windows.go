// Mochi world: where the server keeps its state on Windows.
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

//go:build windows

package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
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
// account may make that path, so only an id core takes is read from it.
func state_previous() string {
	previous, err := filepath.Abs(`\var\lib\mochi-world`)
	if err != nil {
		return ""
	}
	return previous
}

// state_prepare readies the state directories when the process is the
// service: each directory that holds the server's keys is locked down to
// SYSTEM, Administrators and the account the server runs as, checked for
// entries anyone else made, and only then given the listing id an earlier
// release kept. ProgramData grants BUILTIN\Users read and create to everything
// beneath it, which would let any local account read the ACME account key and
// the certificates' private keys, and plant its own. A directory that cannot
// be locked, or holds such an entry, is an error, and the server does not
// start. An interactive run leaves the directories as they are: the lock names
// the running account, so an elevated run as another account would drop the
// service's. An error telling which this is counts as interactive, as it does
// for windows_service_run, which then never hands the process to the SCM.
func state_prepare() error {
	if service, err := svc.IsWindowsService(); err != nil || !service {
		return nil
	}
	current := state_directory()
	directories := []string{ini_string("world", "data", current)}
	if certificates := ini_string("acme", "cache", current); certificates != directories[0] && ini_string("acme", "hosts", "") != "" {
		directories = append(directories, certificates)
	}
	for _, directory := range directories {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			return fmt.Errorf("state: cannot create %s: %w", directory, err)
		}
		if err := state_secure(directory); err != nil {
			return fmt.Errorf("state: cannot secure %s: %w", directory, err)
		}
		if err := state_check(directory); err != nil {
			return fmt.Errorf("state: %w", err)
		}
	}
	previous := state_previous()
	if copied, err := state_migrate(previous, current, ini_string("world", "data", "")); err != nil {
		warn("state: cannot copy the listing id from %s into %s: %v", previous, current, err)
	} else if copied {
		info("state: copied the listing id from %s into %s", previous, current)
	}
	return nil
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

// state_check refuses a locked directory holding, at its top level, a reparse
// point or an entry state_trusted does not accept the owner of. The lock
// replaces only inherited entries, so a file another local account planted
// before it keeps whatever entries that account gave it.
func state_check(directory string) error {
	user, err := state_user()
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return fmt.Errorf("list %s: %w", directory, err)
	}
	for _, entry := range entries {
		path := filepath.Join(directory, entry.Name())
		status, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		if state_reparse(status) {
			return fmt.Errorf("refused: %s is a link or a junction", path)
		}
		owner, err := state_owner(path)
		if err != nil {
			return err
		}
		if !state_trusted(owner.String(), user.String()) {
			name := owner.String()
			if account, domain, _, err := owner.LookupAccount(""); err == nil {
				name = domain + `\` + account + " (" + name + ")"
			}
			return fmt.Errorf("refused: %s is owned by %s, not SYSTEM, Administrators or this server's account", path, name)
		}
	}
	return nil
}

// state_owner is the SID that owns path.
func state_owner(path string) (*windows.SID, error) {
	descriptor, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return nil, fmt.Errorf("read the owner of %s: %w", path, err)
	}
	owner, _, err := descriptor.Owner()
	if err != nil {
		return nil, fmt.Errorf("read the owner of %s: %w", path, err)
	}
	if owner == nil {
		return nil, fmt.Errorf("refused: %s has no owner", path)
	}
	return owner, nil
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
