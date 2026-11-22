// Mochi world: where the server keeps its state and configuration on Windows.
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
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// state_base is ProgramData\Mochi, which the installer makes and shares with
// mochi-server's.
func state_base() string {
	base := os.Getenv("ProgramData")
	if base == "" {
		base = `C:\ProgramData`
	}
	return filepath.Join(base, "Mochi")
}

// state_directory is the default for [world] data and [acme] cache: the
// directory the installer makes for them, under ProgramData. The Unix path
// would resolve against the service's current drive to C:\var\lib\mochi-world,
// a folder that inherits the drive root's access list, which lets any local
// account change it, and with it the certificate private keys.
func state_directory() string {
	return filepath.Join(state_base(), "world")
}

// ini_default is the configuration read when -f is not given: world.conf in
// ProgramData\Mochi, the file the installed service is started with. The Unix
// path would resolve to C:\etc\mochi\world.conf, which any local account may
// create.
func ini_default() string {
	return filepath.Join(state_base(), "world.conf")
}

// ini_installer is the configuration the installer ships a default for, as
// world.conf.default beside it: the one ini_default names.
func ini_installer() string {
	return ini_default()
}

// ini_check refuses path, world.conf at the installer's path or the default
// beside it, which any local account may create while it is missing, when
// state_examine or ini_refusal does: it is read as itself through one handle
// and judged by the accounts the state directories grant. A missing file is
// fs.ErrNotExist rather than nothing to refuse, so nothing is read from a path
// another account may fill between this check and the read.
func ini_check(path string) error {
	user, err := state_user()
	if err != nil {
		return err
	}
	accounts := state_accounts([]string{user, state_service()})
	handle, err := state_handle(path, windows.READ_CONTROL)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	attributes, links, err := state_examine(handle, path, "", accounts)
	if err != nil {
		return err
	}
	return ini_refusal(path, attributes, links)
}

// state_previous is where [world] data and [acme] cache resolved before their
// default moved to ProgramData: the Unix path, on the current drive. Any local
// account may make that path, so only an id core takes is read from it, and
// only through state_open.
func state_previous() string {
	previous, err := filepath.Abs(`\var\lib\mochi-world`)
	if err != nil {
		return ""
	}
	return previous
}

// state_prepare readies the state directories in every mode the server runs
// in, as the service, interactively or under another supervisor: each
// directory that holds the server's keys is checked, locked down to SYSTEM,
// Administrators, the account the server runs as and the account the
// installed service is configured to run as, checked again, and only then
// given the listing id an earlier release kept. ProgramData grants
// BUILTIN\Users read and create to everything beneath it, which would let any
// local account read the ACME account key and the certificates' private keys,
// and plant its own. Both accounts are named so that an administrator's run
// keeps the service's access, and the service's keeps the administrator's. The
// check before the lock keeps it from landing on anything a link leads to; the
// one after it refuses anything planted in between. A directory that is a
// link, holds one, has an owner other than those, or cannot be locked, is an
// error, and the server does not start; one on a volume that keeps no access
// lists has nothing to lock, and is warned of.
func state_prepare() error {
	user, err := state_user()
	if err != nil {
		return fmt.Errorf("state: %w", err)
	}
	accounts := state_accounts([]string{user, state_service()})
	current := state_directory()
	data := ini_string("world", "data", current)
	directories := []string{data}
	keys := map[string]string{data: "[world] data"}
	if ini_string("acme", "hosts", "") != "" {
		if cache := ini_string("acme", "cache", current); cache == data {
			keys[data] = "[world] data and [acme] cache"
		} else {
			directories = append(directories, cache)
			keys[cache] = "[acme] cache"
		}
	}
	for _, directory := range directories {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			return fmt.Errorf("state: cannot create %s: %w", directory, err)
		}
		lockable, err := state_volume(directory)
		if err != nil {
			return fmt.Errorf("state: cannot secure %s: %w", directory, err)
		}
		if !lockable {
			warn("state: %s is on a volume that keeps no access lists, so it is not locked", directory)
			continue
		}
		if err := state_check(directory, keys[directory], accounts); err != nil {
			return fmt.Errorf("state: %w", err)
		}
		if err := state_secure(directory, keys[directory], accounts); err != nil {
			return fmt.Errorf("state: cannot secure %s: %w", directory, err)
		}
		if err := state_check(directory, keys[directory], accounts); err != nil {
			return fmt.Errorf("state: %w", err)
		}
	}
	previous := state_previous()
	open := func(path string) (*os.File, error) { return state_open(path, accounts) }
	if copied, err := state_migrate(previous, current, ini_string("world", "data", ""), open); err != nil {
		warn("state: cannot copy the listing id from %s into %s: %v", previous, current, err)
	} else if copied {
		info("state: copied the listing id from %s into %s", previous, current)
	}
	return nil
}

// state_user is the SID of the account the server runs as.
func state_user() (string, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", fmt.Errorf("read this server's account: %w", err)
	}
	return user.User.Sid.String(), nil
}

// state_service is the SID of the account the installed world service is
// configured to run as, or "" when no such service is installed or its account
// cannot be read, which is warned of: the directories then grant the running
// account alone. It is read once a start, though the configuration's check and
// the state directories' both ask, so a failure is warned of once.
func state_service() string {
	state_service_once.Do(func() {
		identity, err := state_configured()
		if err != nil {
			warn("state: cannot read the account the %s service runs as, so only this server's account is granted: %v", service_name, err)
		}
		state_service_identity = identity
	})
	return state_service_identity
}

// state_service_once and state_service_identity hold what state_service read.
var (
	state_service_once     sync.Once
	state_service_identity string
)

// state_configured reads the installed service's account from the service
// manager, with no more access than any local account has: connecting, and
// reading the service's configuration.
func state_configured() (string, error) {
	manager, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return "", fmt.Errorf("connect to the service manager: %w", err)
	}
	defer windows.CloseServiceHandle(manager)
	name, err := windows.UTF16PtrFromString(service_name)
	if err != nil {
		return "", err
	}
	service, err := windows.OpenService(manager, name, windows.SERVICE_QUERY_CONFIG)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return "", nil
	} else if err != nil {
		return "", fmt.Errorf("open the service: %w", err)
	}
	defer windows.CloseServiceHandle(service)
	var config *windows.QUERY_SERVICE_CONFIG
	for size := uint32(1024); ; {
		buffer := make([]byte, size)
		config = (*windows.QUERY_SERVICE_CONFIG)(unsafe.Pointer(&buffer[0]))
		err := windows.QueryServiceConfig(service, config, size, &size)
		if err == nil {
			break
		}
		if !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) || size <= uint32(len(buffer)) {
			return "", fmt.Errorf("read the service's configuration: %w", err)
		}
	}
	computer, _ := windows.ComputerName()
	identity, account := state_principal(windows.UTF16PtrToString(config.ServiceStartName), computer)
	if identity != "" {
		return identity, nil
	}
	sid, _, _, err := windows.LookupSID("", account)
	if err != nil {
		return "", fmt.Errorf("look up %s: %w", account, err)
	}
	return sid.String(), nil
}

// state_volume reports whether directory is on a volume that keeps access
// lists, read from the volume the directory itself is on rather than the one
// a link at it leads to.
func state_volume(directory string) (bool, error) {
	handle, err := state_handle(directory, windows.READ_CONTROL)
	if err != nil {
		return false, err
	}
	defer windows.CloseHandle(handle)
	var flags uint32
	if err := windows.GetVolumeInformationByHandle(handle, nil, 0, nil, nil, &flags, nil, 0); err != nil {
		return false, fmt.Errorf("read the volume of %s: %w", directory, err)
	}
	return state_lockable(flags), nil
}

// state_check refuses directory, a state directory, when it or an entry at
// its top level is one state_examine refuses; key is the world.conf setting
// the directory comes from, for the refusal. The lock replaces only inherited
// entries, so a file another local account planted before it keeps whatever
// entries that account gave it, and once it is locked no other account can add
// one anywhere beneath.
func state_check(directory string, key string, accounts []string) error {
	if err := state_inspect(directory, key, accounts); err != nil {
		return err
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return fmt.Errorf("list %s: %w", directory, err)
	}
	for _, entry := range entries {
		err := state_inspect(filepath.Join(directory, entry.Name()), "", accounts)
		if errors.Is(err, fs.ErrNotExist) {
			continue // removed since it was listed
		} else if err != nil {
			return err
		}
	}
	return nil
}

// state_handle opens path, a directory or a file, as itself: a link at path is
// opened rather than followed, and the opens of others are not held off. A
// named pipe that something on the way sends the open to sees this server's
// account only to identify it, never to act as it.
func state_handle(path string, access uint32) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, fmt.Errorf("open %s: %w", path, err)
	}
	handle, err := windows.CreateFile(name, access,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)
	if err != nil {
		return 0, fmt.Errorf("open %s: %w", path, err)
	}
	return handle, nil
}

// state_inspect applies state_examine to path through a handle of its own.
func state_inspect(path string, key string, accounts []string) error {
	handle, err := state_handle(path, windows.READ_CONTROL)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	_, _, err = state_examine(handle, path, key, accounts)
	return err
}

// state_examine applies state_refusal to what handle has open, path, and
// returns its attributes and its number of names, hard links included.
// Whether it is on disk, whether it is a reparse point and who owns it are all
// read through the one handle, so the path cannot be pointed elsewhere between
// one read and the next. Go reports a junction as irregular rather than as a
// link, and a deduplicated file as regular, so the attribute itself is read.
func state_examine(handle windows.Handle, path string, key string, accounts []string) (uint32, uint32, error) {
	kind, err := windows.GetFileType(handle)
	if err != nil {
		return 0, 0, fmt.Errorf("read the type of %s: %w", path, err)
	}
	if kind != windows.FILE_TYPE_DISK {
		return 0, 0, fmt.Errorf("refused: %s is not a file or a directory on disk", path)
	}
	var information windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &information); err != nil {
		return 0, 0, fmt.Errorf("read the attributes of %s: %w", path, err)
	}
	reparse := information.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
	owner, name := "", ""
	if !reparse {
		descriptor, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
		if err != nil {
			return 0, 0, fmt.Errorf("read the owner of %s: %w", path, err)
		}
		identity, _, err := descriptor.Owner()
		if err != nil {
			return 0, 0, fmt.Errorf("read the owner of %s: %w", path, err)
		}
		if identity != nil {
			owner = identity.String()
			if !state_trusted(owner, accounts) {
				name = state_name(identity)
			}
		}
	}
	return information.FileAttributes, information.NumberOfLinks, state_refusal(path, key, reparse, owner, name, accounts)
}

// state_name is the account identity names, for a refusal, or "" when it does
// not resolve. Only an untrusted owner is looked up: resolving a domain
// account can ask a domain controller.
func state_name(identity *windows.SID) string {
	account, domain, _, err := identity.LookupAccount("")
	if err != nil {
		return ""
	}
	if domain != "" {
		return domain + `\` + account
	}
	return account
}

// state_secure applies state_descriptor, for accounts, to directory, and
// through inheritance to what it holds. It works through a handle opened as
// the directory itself and examined just before, so the lock lands on the
// object checked and never on what a junction made since leads to. The MSI
// cannot do this: it is built with wixl, which rejects both <Permission> and
// <PermissionEx>, and doing it at each start also repairs an installation made
// before.
func state_secure(directory string, key string, accounts []string) error {
	handle, err := state_handle(directory, windows.READ_CONTROL|windows.WRITE_DAC)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	if _, _, err := state_examine(handle, directory, key, accounts); err != nil {
		return err
	}
	descriptor, err := windows.SecurityDescriptorFromString(state_descriptor(accounts))
	if err != nil {
		return fmt.Errorf("parse security descriptor: %w", err)
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		return fmt.Errorf("read DACL: %w", err)
	}
	err = windows.SetSecurityInfo(
		handle,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, dacl, nil,
	)
	if err != nil {
		return fmt.Errorf("set DACL: %w", err)
	}
	return nil
}

// state_open opens path, the world.id an earlier release kept under
// state_previous, for state_migrate to read. Any authenticated account may
// make that path, so: each directory on the way is examined as itself and
// refused when it is a link or owned by an account state_trusted does not
// accept; the file is opened as itself, a link at it never followed, sharing
// only reading; the open lets a named pipe that something on the way was
// swapped for identify this server's account, never act as it; only a file on
// disk that is neither a directory nor a reparse point, with an owner
// state_trusted accepts, is read; and the name Windows gives the open file
// must be path, so a junction made on the way since the directories were
// examined is refused as well.
func state_open(path string, accounts []string) (*os.File, error) {
	components := state_components(path)
	if len(components) == 0 {
		return nil, fmt.Errorf("refused: %s names no file", path)
	}
	for _, component := range components[:len(components)-1] {
		if err := state_inspect(component, "", accounts); err != nil {
			return nil, err
		}
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	file := os.NewFile(uintptr(handle), path)
	attributes, _, err := state_examine(handle, path, "", accounts)
	if err == nil && attributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		err = fmt.Errorf("refused: %s is a directory", path)
	}
	if err == nil {
		err = state_final(handle, path)
	}
	if err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

// state_final refuses handle, opened by path, when Windows names what it has
// open other than path.
func state_final(handle windows.Handle, path string) error {
	buffer := make([]uint16, windows.MAX_LONG_PATH)
	// Flags 0: the normalised name, on the volume's drive letter.
	length, err := windows.GetFinalPathNameByHandle(handle, &buffer[0], uint32(len(buffer)), 0)
	if err != nil {
		return fmt.Errorf("read the name of %s: %w", path, err)
	}
	if int(length) >= len(buffer) {
		return fmt.Errorf("read the name of %s: the name is too long", path)
	}
	if final := windows.UTF16ToString(buffer[:length]); !state_same(final, path) {
		return fmt.Errorf("refused: %s leads to %s", path, final)
	}
	return nil
}
