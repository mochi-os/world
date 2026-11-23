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
	"strings"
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
// beside it, which any local account may create while it is missing. The
// directory it is in is walked from its volume's root first (state_walk), so
// nothing on the way can send the opens elsewhere; the file is then read as
// itself through one handle and judged as the walk judges what is on the way,
// as a file no other account may write to or replace (state_step), and by
// ini_refusal. The accounts trusted are those the state directories grant. A
// missing file, or directory, is fs.ErrNotExist rather than nothing to
// refuse, so nothing is read from a path another account may fill between this
// check and the read.
func ini_check(path string) error {
	user, err := state_user()
	if err != nil {
		return err
	}
	judge := state_judgement(state_accounts([]string{user, state_service()}))
	if err := state_spelling(path); err != nil {
		return err
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("refused: %s: %w", path, err)
	}
	directory := filepath.Dir(absolute)
	above, err := state_walk(directory, "", false, judge)
	if err != nil {
		return err
	}
	handle, err := state_handle(absolute, windows.READ_CONTROL)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	object, err := state_read(handle, absolute, above.persistent)
	if err != nil {
		return err
	}
	if err := state_step(absolute, "", object, directory, &above, true, judge); err != nil {
		return err
	}
	return ini_refusal(absolute, object.attributes, object.links)
}

// ini_same reports whether path, a configuration named with -f, is installer
// under another spelling: an 8.3 name, a link on the way or a drive SUBST
// makes. It opens path alone, as reading it would, following links but
// letting a named pipe it reaches only identify this server's account, and
// compares the name Windows gives what it opened with installer. installer is
// not opened by name: ini_check walks to it first.
func ini_same(path string, installer string) bool {
	absolute, err := filepath.Abs(installer)
	if err != nil {
		return false
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	handle, err := windows.CreateFile(name, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(handle)
	final, err := state_location(handle, path)
	return err == nil && state_same(final, absolute)
}

// ini_place puts temporary, a configuration written whole, at path by
// renaming it, and fails with fs.ErrExist when anything is at path already:
// without MOVEFILE_REPLACE_EXISTING the rename never replaces. A crash leaves
// one name or the other, never a configuration half written, nor two names
// for one file, which ini_refusal would refuse.
func ini_place(temporary string, path string) error {
	from, err := windows.UTF16PtrFromString(temporary)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	if err := windows.MoveFileEx(from, to, windows.MOVEFILE_WRITE_THROUGH); err != nil {
		return &os.LinkError{Op: "rename", Old: temporary, New: path, Err: err}
	}
	return nil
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
// directory that holds the server's keys is walked to from its volume's root,
// and made if it is missing (state_walk), checked, locked down to SYSTEM,
// Administrators, the account the server runs as and the account the
// installed service is configured to run as, checked again, and only then
// given the listing id an earlier release kept. ProgramData grants
// BUILTIN\Users read and create to everything beneath it, which would let any
// local account read the ACME account key and the certificates' private keys,
// and plant its own. Both accounts are named so that an administrator's run
// keeps the service's access, and the service's keeps the administrator's.
// The walk keeps the opens of the directory from going anywhere a link or
// another account sends them; the check before the lock keeps it from
// landing on anything a link leads to; the one after it refuses anything
// planted in between. A directory that is a link, holds one, has an owner
// other than those, lets another account replace it, or cannot be locked, is
// an error, and the server does not start; one on a volume that keeps no
// access lists has nothing to lock, and is warned of.
func state_prepare() error {
	user, err := state_user()
	if err != nil {
		return fmt.Errorf("state: %w", err)
	}
	accounts := state_accounts([]string{user, state_service()})
	judge := state_judgement(accounts)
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
		object, err := state_walk(directory, keys[directory], true, judge)
		if err != nil {
			return fmt.Errorf("state: %w", err)
		}
		if !object.persistent {
			warn("state: %s is on a volume that keeps no access lists, so it is not locked", directory)
			continue
		}
		if err := state_check(directory, keys[directory], judge); err != nil {
			return fmt.Errorf("state: %w", err)
		}
		if err := state_secure(directory, keys[directory], accounts, judge); err != nil {
			return fmt.Errorf("state: cannot secure %s: %w", directory, err)
		}
		if err := state_check(directory, keys[directory], judge); err != nil {
			return fmt.Errorf("state: %w", err)
		}
	}
	previous := state_previous()
	open := func(path string) (*os.File, error) { return state_open(path, judge) }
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

// state_judgement is the judge for accounts: state_trusted, then, for a SID it
// does not accept, state_member, each SID asked once; and state_named.
func state_judgement(accounts []string) state_judge {
	members := map[string]bool{}
	return state_judge{
		trusted: func(identity string) bool {
			if state_trusted(identity, accounts) {
				return true
			}
			member, asked := members[identity]
			if !asked {
				member = state_member(identity)
				members[identity] = member
			}
			return member
		},
		name: state_named,
	}
}

// state_groups is netapi32's NetUserGetLocalGroups, loaded only when
// state_member first asks it.
var state_groups = windows.NewLazySystemDLL("netapi32.dll").NewProc("NetUserGetLocalGroups")

// state_member reports whether identity, a SID, names a user account in the
// Administrators group, directly or through another group, as
// NetUserGetLocalGroups lists the local groups of the account LookupAccountSid
// names. A SID that is not a user's, and any failure, is not.
func state_member(identity string) bool {
	sid, err := windows.StringToSid(identity)
	if err != nil {
		return false
	}
	account, domain, kind, err := sid.LookupAccount("")
	if err != nil || kind != windows.SidTypeUser {
		return false
	}
	if domain != "" {
		account = domain + `\` + account
	}
	user, err := windows.UTF16PtrFromString(account)
	if err != nil || state_groups.Find() != nil {
		return false
	}
	var buffer *byte
	var count, total uint32
	// Level 0, LG_INCLUDE_INDIRECT, MAX_PREFERRED_LENGTH.
	status, _, _ := state_groups.Call(0, uintptr(unsafe.Pointer(user)), 0, 1,
		uintptr(unsafe.Pointer(&buffer)), 0xFFFFFFFF,
		uintptr(unsafe.Pointer(&count)), uintptr(unsafe.Pointer(&total)))
	if buffer != nil {
		defer windows.NetApiBufferFree(buffer)
	}
	if status != 0 || buffer == nil {
		return false
	}
	for _, group := range unsafe.Slice((**uint16)(unsafe.Pointer(buffer)), count) {
		found, _, _, err := windows.LookupSID("", windows.UTF16PtrToString(group))
		if err == nil && found.String() == "S-1-5-32-544" {
			return true
		}
	}
	return false
}

// state_named is the account identity, a SID, names, for a refusal, or ""
// when it does not resolve. Only a SID the rules do not trust is looked up:
// resolving a domain account can ask a domain controller.
func state_named(identity string) string {
	sid, err := windows.StringToSid(identity)
	if err != nil {
		return ""
	}
	account, domain, _, err := sid.LookupAccount("")
	if err != nil {
		return ""
	}
	if domain != "" {
		return domain + `\` + account
	}
	return account
}

// state_volume reports whether the volume handle is on, path's, keeps access
// lists.
func state_volume(handle windows.Handle, path string) (bool, error) {
	var flags uint32
	if err := windows.GetVolumeInformationByHandle(handle, nil, 0, nil, nil, &flags, nil, 0); err != nil {
		return false, fmt.Errorf("read the volume of %s: %w", path, err)
	}
	return state_lockable(flags), nil
}

// state_walk walks path, a state directory or the directory a configuration
// is in, from its volume's root down, before anything opens it by name: each
// directory is opened as itself by its \\?\ name, read through that one
// handle and judged by state_step, the root as the parent of the first. When
// create is true a missing directory is made, one level at a time and only in
// one that passed, and then judged like the rest: it inherits what its parent
// passes down, and is refused when that lets another account replace it. A
// missing directory is otherwise fs.ErrNotExist. key is the world.conf setting
// path comes from, for a refusal. It returns what was read of path, persistent
// false when its volume keeps no access lists and only links were judged.
func state_walk(path string, key string, create bool, judge state_judge) (state_object, error) {
	if err := state_spelling(path); err != nil {
		return state_object{}, err
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return state_object{}, fmt.Errorf("refused: %s: %w", path, err)
	}
	root, names, err := state_split(absolute)
	if err != nil {
		return state_object{}, err
	}
	handle, err := state_handle(root, windows.READ_CONTROL)
	if err != nil {
		return state_object{}, err
	}
	persistent, err := state_volume(handle, root)
	above := state_object{}
	if err == nil {
		above, err = state_read(handle, root, persistent)
	}
	windows.CloseHandle(handle)
	if err != nil {
		return state_object{}, err
	}
	if err := state_step(root, key, above, "", nil, false, judge); err != nil {
		return state_object{}, err
	}
	parent := root
	for _, name := range names {
		current := strings.TrimSuffix(parent, `\`) + `\` + name
		object, err := state_component(current, create, persistent)
		if err != nil {
			return state_object{}, err
		}
		if err := state_step(current, key, object, parent, &above, false, judge); err != nil {
			return state_object{}, err
		}
		above, parent = object, current
	}
	return above, nil
}

// state_component reads path, a directory on state_walk's way, through a
// handle opened as itself, first making it when create is true and it is
// missing.
func state_component(path string, create bool, persistent bool) (state_object, error) {
	handle, err := state_handle(path, windows.READ_CONTROL)
	if errors.Is(err, fs.ErrNotExist) && create {
		if err := state_make(path); err != nil {
			return state_object{}, err
		}
		handle, err = state_handle(path, windows.READ_CONTROL)
	}
	if err != nil {
		return state_object{}, err
	}
	defer windows.CloseHandle(handle)
	return state_read(handle, path, persistent)
}

// state_make makes path, a directory, by its \\?\ name, with the entries its
// parent passes down. One made meanwhile is left for the caller to judge.
func state_make(path string) error {
	long, err := state_absolute(path)
	if err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(long)
	if err != nil {
		return fmt.Errorf("create %s: %w", path, err)
	}
	if err := windows.CreateDirectory(name, nil); err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return fmt.Errorf("create %s: %w", path, err)
	}
	return nil
}

// state_check refuses directory, a state directory, when it or an entry at
// its top level is one state_examine refuses, or a file there with other
// names (state_linked); key is the world.conf setting the directory comes
// from, for the refusal. The entries are listed through the handle the
// directory is examined through. The lock replaces only inherited entries, so
// once it is on no account it leaves out can add anything to the directory,
// but what was planted before it keeps whatever entries its maker gave it,
// below the top level too: state_tree looks there when the lock is first
// applied.
func state_check(directory string, key string, judge state_judge) error {
	handle, err := state_handle(directory, windows.READ_CONTROL|windows.FILE_LIST_DIRECTORY)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	if _, err := state_examine(handle, directory, key, judge); err != nil {
		return err
	}
	listed, err := state_names(handle, directory)
	if err != nil {
		return err
	}
	for _, entry := range listed {
		err := state_inspect(filepath.Join(directory, entry.name), judge)
		if errors.Is(err, fs.ErrNotExist) {
			continue // removed since it was listed
		} else if err != nil {
			return err
		}
	}
	return nil
}

// state_absolute is path, refused when state_spelling refuses it, made
// absolute and in its \\?\ form (state_long).
func state_absolute(path string) (string, error) {
	if err := state_spelling(path); err != nil {
		return "", err
	}
	if !strings.HasPrefix(path, `\\?\`) {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return "", fmt.Errorf("refused: %s: %w", path, err)
		}
		path = absolute
	}
	return state_long(path)
}

// state_handle opens path, a directory or a file, as itself, by its \\?\ name
// so that Win32 does not respell it on the way: a link at path is opened
// rather than followed, and the opens of others are not held off. A named
// pipe that something on the way sends the open to sees this server's account
// only to identify it, never to act as it.
func state_handle(path string, access uint32) (windows.Handle, error) {
	long, err := state_absolute(path)
	if err != nil {
		return 0, err
	}
	name, err := windows.UTF16PtrFromString(long)
	if err != nil {
		return 0, fmt.Errorf("open %s: %w", state_shown(path), err)
	}
	handle, err := windows.CreateFile(name, access,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)
	if err != nil {
		return 0, fmt.Errorf("open %s: %w", state_shown(path), err)
	}
	return handle, nil
}

// state_inspect applies state_examine and state_linked to path through a
// handle of its own.
func state_inspect(path string, judge state_judge) error {
	handle, err := state_handle(path, windows.READ_CONTROL)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	object, err := state_examine(handle, path, "", judge)
	if err != nil {
		return err
	}
	return state_linked(path, object.attributes, object.links)
}

// state_examine applies state_refusal to what handle has open, path, and
// returns what state_read read of it.
func state_examine(handle windows.Handle, path string, key string, judge state_judge) (state_object, error) {
	object, err := state_read(handle, path, true)
	if err != nil {
		return state_object{}, err
	}
	reparse := object.attributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
	name := ""
	if !reparse && !judge.trusted(object.owner) {
		name = judge.name(object.owner)
	}
	return object, state_refusal(path, key, reparse, object.owner, name, judge.trusted)
}

// state_read reads what handle has open, path: refused unless it is a file or
// a directory on disk; its attributes and its number of names, hard links
// included; and, when security is true and it is not a reparse point, its
// owner and its access list. Each is read through the one handle, so the path
// cannot be pointed elsewhere between one read and the next. Go reports a
// junction as irregular rather than as a link, and a deduplicated file as
// regular, so the attribute itself is read.
func state_read(handle windows.Handle, path string, security bool) (state_object, error) {
	kind, err := windows.GetFileType(handle)
	if err != nil {
		return state_object{}, fmt.Errorf("read the type of %s: %w", path, err)
	}
	if kind != windows.FILE_TYPE_DISK {
		return state_object{}, fmt.Errorf("refused: %s is not a file or a directory on disk", path)
	}
	var information windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &information); err != nil {
		return state_object{}, fmt.Errorf("read the attributes of %s: %w", path, err)
	}
	object := state_object{attributes: information.FileAttributes, links: information.NumberOfLinks, persistent: security}
	if !security || object.attributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return object, nil
	}
	descriptor, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return state_object{}, fmt.Errorf("read the owner and permissions of %s: %w", path, err)
	}
	owner, _, err := descriptor.Owner()
	if err != nil {
		return state_object{}, fmt.Errorf("read the owner of %s: %w", path, err)
	}
	if owner != nil {
		object.owner = owner.String()
	}
	if err := state_list(descriptor, path, &object); err != nil {
		return state_object{}, err
	}
	return object, nil
}

// state_list reads descriptor's access list into object: whether it is
// protected from inheriting, and its entries, each read by state_decode, or null
// when there is none, which grants every account everything.
func state_list(descriptor *windows.SECURITY_DESCRIPTOR, path string, object *state_object) error {
	control, _, err := descriptor.Control()
	if err != nil {
		return fmt.Errorf("read the permissions of %s: %w", path, err)
	}
	object.protected = control&windows.SE_DACL_PROTECTED != 0
	list, _, err := descriptor.DACL()
	if errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) || (err == nil && list == nil) {
		object.null = true
		return nil
	} else if err != nil {
		return fmt.Errorf("read the permissions of %s: %w", path, err)
	}
	object.entries = []state_entry{}
	for index := uint32(0); index < uint32(list.AceCount); index++ {
		var raw *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(list, index, &raw); err != nil {
			return fmt.Errorf("read the permissions of %s: %w", path, err)
		}
		entry, valid := state_decode(unsafe.Slice((*byte)(unsafe.Pointer(raw)), raw.Header.AceSize))
		if !valid {
			return fmt.Errorf("read the permissions of %s: entry %d is malformed", path, index)
		}
		object.entries = append(object.entries, entry)
	}
	return nil
}

// state_names lists what handle, a directory open with FILE_LIST_DIRECTORY,
// path, holds, through the handle itself rather than by name.
func state_names(handle windows.Handle, path string) ([]state_listed, error) {
	buffer := make([]uint64, 8192) // 64 KiB, aligned as the entries need
	data := unsafe.Slice((*byte)(unsafe.Pointer(&buffer[0])), len(buffer)*8)
	listed := []state_listed{}
	class := uint32(windows.FileFullDirectoryRestartInfo)
	for {
		err := windows.GetFileInformationByHandleEx(handle, class, &data[0], uint32(len(data)))
		if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
			return listed, nil
		}
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) && class == windows.FileFullDirectoryRestartInfo {
			return listed, nil // an empty volume root, which lists not even . and ..
		}
		if err != nil {
			return nil, fmt.Errorf("list %s: %w", path, err)
		}
		entries, valid := state_listing(data)
		if !valid {
			return nil, fmt.Errorf("list %s: the listing is malformed", path)
		}
		listed = append(listed, entries...)
		class = windows.FileFullDirectoryInfo
	}
}

// state_secure applies state_descriptor, for accounts, to directory, and
// through inheritance to what it holds. It works through a handle opened as
// the directory itself and examined just before, so the lock lands on the
// object checked and never on what a junction made since leads to. When the
// directory does not carry that access list already, the lock is about to
// change it, the first time or with other accounts, and state_tree refuses
// what below it would outlast the lock, before the lock and again after it, for
// anything put there between the two. The MSI cannot do this: it is
// built with wixl, which rejects both <Permission> and <PermissionEx>.
func state_secure(directory string, key string, accounts []string, judge state_judge) error {
	handle, err := state_handle(directory, windows.READ_CONTROL|windows.WRITE_DAC|windows.FILE_LIST_DIRECTORY)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	current, err := state_examine(handle, directory, key, judge)
	if err != nil {
		return err
	}
	descriptor, err := windows.SecurityDescriptorFromString(state_descriptor(accounts))
	if err != nil {
		return fmt.Errorf("parse security descriptor: %w", err)
	}
	target := state_object{}
	if err := state_list(descriptor, "the lock", &target); err != nil {
		return err
	}
	changed := !state_locked(current, target)
	if changed {
		if err := state_tree(handle, directory, judge); err != nil {
			return err
		}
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
	if changed {
		return state_tree(handle, directory, judge)
	}
	return nil
}

// state_tree refuses anything below directory, open as handle, that
// state_explicit refuses: a state directory whose access list the lock is
// about to change, which replaces what is inherited, there and below, and
// nothing else, so what another account planted before it, and the entries it
// gave what it planted, would outlast it. Each entry is listed through its
// directory's handle, opened as itself by its \\?\ name beneath the name
// Windows gives directory, never through a link, and refused when Windows
// names what it opened otherwise (state_final), so a junction made on the way
// meanwhile is refused too.
func state_tree(handle windows.Handle, directory string, judge state_judge) error {
	base, err := state_location(handle, directory)
	if err != nil {
		return err
	}
	listed, err := state_names(handle, directory)
	if err != nil {
		return err
	}
	for _, entry := range listed {
		if err := state_branch(base+`\`+entry.name, entry.attributes, judge); err != nil {
			return err
		}
	}
	return nil
}

// state_branch applies state_tree's refusals to path, a \\?\ path its
// directory listed with attributes, and to everything below it.
func state_branch(path string, attributes uint32, judge state_judge) error {
	access := uint32(windows.READ_CONTROL)
	if attributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 && attributes&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 {
		access |= windows.FILE_LIST_DIRECTORY
	}
	shown := state_shown(path)
	handle, err := state_handle(path, access)
	if errors.Is(err, fs.ErrNotExist) {
		return nil // removed since it was listed
	} else if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	object, err := state_read(handle, shown, true)
	if err != nil {
		return err
	}
	if err := state_explicit(shown, object, judge); err != nil {
		return err
	}
	if err := state_final(handle, path); err != nil {
		return err
	}
	if object.attributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return nil
	}
	if access&windows.FILE_LIST_DIRECTORY == 0 {
		return fmt.Errorf("refused: %s changed while it was examined", shown)
	}
	listed, err := state_names(handle, shown)
	if err != nil {
		return err
	}
	for _, entry := range listed {
		if err := state_branch(path+`\`+entry.name, entry.attributes, judge); err != nil {
			return err
		}
	}
	return nil
}

// state_open opens path, the world.id an earlier release kept under
// state_previous, for state_migrate to read. Any authenticated account may
// make that path, so: each directory on the way is examined as itself and
// refused when it is a link or owned by an account the judge does not trust;
// the file is opened as itself by its \\?\ name, a link at it never followed,
// sharing only reading; the open lets a named pipe that something on the way
// was swapped for identify this server's account, never act as it; only a
// file on disk that is neither a directory nor a reparse point, with an owner
// the judge trusts, is read; and the name Windows gives the open file must be
// path, so a junction made on the way since the directories were examined is
// refused as well. The directories' access lists are not judged as
// state_walk judges them: every directory made below a drive's root inherits
// its entry letting any authenticated account change it, so that would refuse
// every old world.id, and the name the file is read by is checked instead.
func state_open(path string, judge state_judge) (*os.File, error) {
	components := state_components(path)
	if len(components) == 0 {
		return nil, fmt.Errorf("refused: %s names no file", path)
	}
	for _, component := range components[:len(components)-1] {
		if err := state_inspect(component, judge); err != nil {
			return nil, err
		}
	}
	long, err := state_absolute(path)
	if err != nil {
		return nil, err
	}
	name, err := windows.UTF16PtrFromString(long)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	file := os.NewFile(uintptr(handle), path)
	object, err := state_examine(handle, path, "", judge)
	if err == nil && object.attributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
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
	final, err := state_location(handle, path)
	if err != nil {
		return err
	}
	if !state_same(final, path) {
		return fmt.Errorf("refused: %s leads to %s", state_shown(path), state_shown(final))
	}
	return nil
}

// state_location is the name Windows gives what handle has open, path, in its
// \\?\ form, each name spelled as on disk.
func state_location(handle windows.Handle, path string) (string, error) {
	buffer := make([]uint16, windows.MAX_LONG_PATH)
	// Flags 0: the normalised name, on the volume's drive letter.
	length, err := windows.GetFinalPathNameByHandle(handle, &buffer[0], uint32(len(buffer)), 0)
	if err != nil {
		return "", fmt.Errorf("read the name of %s: %w", path, err)
	}
	if int(length) >= len(buffer) {
		return "", fmt.Errorf("read the name of %s: the name is too long", path)
	}
	return windows.UTF16ToString(buffer[:length]), nil
}
