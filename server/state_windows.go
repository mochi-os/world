// Mochi world: where the server keeps its state and configuration on Windows.
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

//go:build windows

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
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

// ini_check refuses path, world.conf at the installer's path, the default
// beside it, or a configured [tls] certificate, which another account may
// have planted or may change (ini_examine), by the accounts the state
// directories trust.
func ini_check(path string) error {
	return ini_judged(path, false)
}

// ini_secret refuses path, a configured [tls] key, as ini_check does, and
// also when another account may read it.
func ini_secret(path string) error {
	return ini_judged(path, true)
}

// ini_judged is ini_examine for path through the Windows handles, secret
// saying whether it holds a private key.
func ini_judged(path string, secret bool) error {
	user, err := state_user()
	if err != nil {
		return err
	}
	owner, err := state_owner()
	if err != nil {
		return err
	}
	judge := state_judgement(state_accounts([]string{user, state_service()}), owner)
	absolute, err := state_resolve(path)
	if err != nil {
		return err
	}
	return ini_examine(state_system{}, absolute, secret, judge)
}

// ini_same reports whether path, a configuration named with -f, is installer
// under another spelling: an 8.3 name, a link on the way or a drive SUBST
// makes, by the names Windows gives what ini_final opens (ini_spelled).
// installer is not opened by name: ini_check walks to it first.
func ini_same(path string, installer string) bool {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	target, err := filepath.Abs(installer)
	if err != nil {
		return false
	}
	return ini_spelled(absolute, target, ini_final)
}

// ini_final is the \\?\ name Windows gives what path opens, opened as reading
// it would, following links, but letting a named pipe it reaches only
// identify this server's account, never act as it.
func ini_final(path string) (string, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	handle, err := windows.CreateFile(name, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(handle)
	return state_location(handle, path)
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
// in, as the service, interactively or under another supervisor, before
// anything opens what they hold: each directory that holds the server's keys
// and its log is walked to from its volume's root through handles, made one
// level at a time where missing, checked, locked down to SYSTEM,
// Administrators, the account the server runs as and the account the
// installed service is configured to run as, its contents made new on a first
// lock, and checked again (state_ready), and only then given the listing id an
// earlier release kept. ProgramData grants BUILTIN\Users read and create to
// everything beneath it, which would let any local account read the ACME
// account key and the certificates' private keys, and plant its own. The
// service's account is named so that an administrator's run keeps its
// access; the running account is named only when SYSTEM's or
// Administrators' entry does not cover it (state_granted), so an elevated
// administrator's run leaves no entry the service's next start would refuse
// as another account's. The judge trusts both accounts, and as an owner the
// one the running token gives what it creates. A directory that is a link,
// holds one, has an owner other than those, lets another account replace it,
// or cannot be locked, is an error, and the server does not start; one on a
// volume that keeps no access lists has nothing to lock, and is warned of.
func state_prepare() error {
	user, err := state_user()
	if err != nil {
		return fmt.Errorf("state: %w", err)
	}
	groups, err := state_groups()
	if err != nil {
		return fmt.Errorf("state: %w", err)
	}
	owner, err := state_owner()
	if err != nil {
		return fmt.Errorf("state: %w", err)
	}
	service := state_service()
	accounts := state_granted(user, groups, service)
	judge := state_judgement(state_accounts([]string{user, service}), owner)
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
		absolute, err := state_resolve(directory)
		if err != nil {
			return fmt.Errorf("state: %w", err)
		}
		persistent, err := state_ready(state_system{}, absolute, keys[directory], accounts, judge)
		if err != nil {
			return fmt.Errorf("state: %w", err)
		}
		if !persistent {
			warn("state: %s is on a volume that keeps no access lists, so it is not locked", directory)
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

// The mitigation state_guard asks for, as winnt.h names it:
// ProcessRedirectionTrustPolicy, 16 in PROCESS_MITIGATION_POLICY, and
// EnforceRedirectionTrust, bit 0 of the flags of
// PROCESS_MITIGATION_REDIRECTION_TRUST_POLICY. x/sys/windows defines neither.
const (
	state_redirection = 16
	state_enforce     = 0x00000001
)

// state_mitigation is kernel32's SetProcessMitigationPolicy, which x/sys/windows
// does not wrap, loaded only when state_guard asks it.
var state_mitigation = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetProcessMitigationPolicy")

// state_guard has Windows refuse, for this process, to follow a junction that
// an account other than an administrator made. It is called first thing in
// main, before anything is opened. Windows before 11 lacks the policy and the
// call fails, which is ignored: the walks refuse a junction on their own.
func state_guard() {
	if state_mitigation.Find() != nil {
		return
	}
	flags := uint32(state_enforce)
	_, _, _ = state_mitigation.Call(state_redirection, uintptr(unsafe.Pointer(&flags)), unsafe.Sizeof(flags))
}

// state_user is the SID of the account the server runs as.
func state_user() (string, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", fmt.Errorf("read this server's account: %w", err)
	}
	return user.User.Sid.String(), nil
}

// state_owning is TOKEN_OWNER, as winnt.h lays it out: the SID a token makes
// the owner of what it creates.
type state_owning struct {
	owner *windows.SID
}

// state_owner is the SID the token the server runs with makes the owner of
// what it creates, TokenOwner: its account, or under UAC elevation
// Administrators, unless a policy names another of its groups.
func state_owner() (string, error) {
	for size := uint32(64); ; {
		buffer := make([]uint64, (size+7)/8)
		data := unsafe.Slice((*byte)(unsafe.Pointer(&buffer[0])), len(buffer)*8)
		err := windows.GetTokenInformation(windows.GetCurrentProcessToken(), windows.TokenOwner, &data[0], uint32(len(data)), &size)
		if err == nil {
			return (*state_owning)(unsafe.Pointer(&buffer[0])).owner.String(), nil
		}
		if !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) || size <= uint32(len(data)) {
			return "", fmt.Errorf("read the owner this server gives what it creates: %w", err)
		}
	}
}

// state_groups is the groups the token the server runs with holds, each with
// its attributes, for state_granted.
func state_groups() ([]state_group, error) {
	token, err := windows.GetCurrentProcessToken().GetTokenGroups()
	if err != nil {
		return nil, fmt.Errorf("read this server's groups: %w", err)
	}
	groups := []state_group{}
	for _, group := range token.AllGroups() {
		groups = append(groups, state_group{identity: group.Sid.String(), attributes: group.Attributes})
	}
	return groups, nil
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

// state_judgement is the judge for accounts and owner, the SID this server's
// token makes the owner of what it creates: state_trusted, owner trusted as
// an owner, and state_named for a refusal.
func state_judgement(accounts []string, owner string) state_judge {
	return state_judge{
		trusted: func(identity string) bool { return state_trusted(identity, accounts) },
		owner:   owner,
		name:    state_named,
	}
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

// state_system is state_files through Windows' own handles: a volume's root
// opened by its \\?\ name (state_handle), every name below it opened, made and
// created relative to its directory's handle (state_relative), renamed and
// deleted through its own handle, and every directory listed through its
// handle (state_names).
type state_system struct{}

func (state_system) root(path string) (uintptr, error) {
	handle, err := state_handle(path, windows.READ_CONTROL)
	return uintptr(handle), err
}

func (state_system) final(node uintptr, path string) (string, error) {
	return state_location(windows.Handle(node), path)
}

func (state_system) volume(node uintptr, path string) (bool, error) {
	return state_volume(windows.Handle(node), path)
}

func (state_system) open(parent uintptr, name string, access uint32) (uintptr, error) {
	return state_relative(windows.Handle(parent), name, access, windows.FILE_OPEN, 0)
}

func (state_system) make(parent uintptr, name string, access uint32) (uintptr, error) {
	return state_relative(windows.Handle(parent), name, access, windows.FILE_CREATE, windows.FILE_DIRECTORY_FILE)
}

// create opens the file there when reuse is true with no access beyond what
// state_relative adds, since the marker is only ever made, and otherwise
// creates one to write a copy to.
func (state_system) create(parent uintptr, name string, reuse bool) (uintptr, error) {
	if reuse {
		return state_relative(windows.Handle(parent), name, 0, windows.FILE_OPEN_IF, windows.FILE_NON_DIRECTORY_FILE)
	}
	return state_relative(windows.Handle(parent), name, windows.GENERIC_WRITE, windows.FILE_CREATE, windows.FILE_NON_DIRECTORY_FILE)
}

func (state_system) read(node uintptr, path string, persistent bool) (state_object, error) {
	return state_read(windows.Handle(node), path, persistent)
}

func (state_system) list(node uintptr, path string) ([]state_listed, error) {
	return state_names(windows.Handle(node), path)
}

// state_numbered is FILE_ID_INFO, as winbase.h lays it out: the volume's
// serial number and the 128-bit file id, which ReFS needs.
type state_numbered struct {
	serial    uint64
	reference [16]byte
}

// reference reads FILE_ID_INFO, and where the file system does not give it,
// the serial number and the 64-bit file index GetFileInformationByHandle
// gives, laid where FILE_ID_INFO puts an NTFS file's.
func (state_system) reference(node uintptr, path string) (state_reference, error) {
	handle := windows.Handle(node)
	var information state_numbered
	err := windows.GetFileInformationByHandleEx(handle, windows.FileIdInfo, (*byte)(unsafe.Pointer(&information)), uint32(unsafe.Sizeof(information)))
	if err == nil {
		return state_reference{serial: information.serial, number: information.reference}, nil
	}
	if !state_unsupported(err) {
		return state_reference{}, fmt.Errorf("read the file id of %s: %w", path, err)
	}
	var basic windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &basic); err != nil {
		return state_reference{}, fmt.Errorf("read the file id of %s: %w", path, err)
	}
	reference := state_reference{serial: uint64(basic.VolumeSerialNumber)}
	binary.LittleEndian.PutUint32(reference.number[0:], basic.FileIndexLow)
	binary.LittleEndian.PutUint32(reference.number[4:], basic.FileIndexHigh)
	return reference, nil
}

// rename renames by NtSetInformationFile's FileRenameInformation,
// RootDirectory naming parent's handle and the name one component, laid out by
// state_renaming in a buffer aligned as its handle needs. Win32's
// SetFileInformationByHandle may take the name relative to the process's
// current directory instead, and wine refuses it a RootDirectory.
func (state_system) rename(node uintptr, parent uintptr, name string) error {
	if err := state_name(name); err != nil {
		return err
	}
	information := state_renaming(parent, name)
	buffer := make([]uint64, (len(information)+7)/8)
	aligned := unsafe.Slice((*byte)(unsafe.Pointer(&buffer[0])), len(buffer)*8)
	copy(aligned, information)
	var block windows.IO_STATUS_BLOCK
	err := windows.NtSetInformationFile(windows.Handle(node), &block, &aligned[0], uint32(len(information)), windows.FileRenameInformation)
	var code windows.NTStatus
	if errors.As(err, &code) {
		return code.Errno()
	}
	return err
}

// remove deletes through FileDispositionInfoEx with POSIX semantics, so the
// name goes when this handle closes even while another process holds the
// file open, a read-only file included. Windows 10 before 1809, and some file
// systems, lack the flag that ignores the read-only attribute, and before 1709
// POSIX semantics too: there the attribute, which would refuse the delete as
// denied access, is cleared first (state_writable), and the delete asked with
// POSIX semantics, then where they are lacking with FileDispositionInfo.
func (state_system) remove(node uintptr) error {
	handle := windows.Handle(node)
	flags := uint32(windows.FILE_DISPOSITION_DELETE | windows.FILE_DISPOSITION_POSIX_SEMANTICS | windows.FILE_DISPOSITION_IGNORE_READONLY_ATTRIBUTE)
	err := windows.SetFileInformationByHandle(handle, windows.FileDispositionInfoEx, (*byte)(unsafe.Pointer(&flags)), uint32(unsafe.Sizeof(flags)))
	if err == nil || !state_unsupported(err) {
		return err
	}
	if err := state_writable(handle); err != nil {
		return err
	}
	flags = windows.FILE_DISPOSITION_DELETE | windows.FILE_DISPOSITION_POSIX_SEMANTICS
	err = windows.SetFileInformationByHandle(handle, windows.FileDispositionInfoEx, (*byte)(unsafe.Pointer(&flags)), uint32(unsafe.Sizeof(flags)))
	if err == nil || !state_unsupported(err) {
		return err
	}
	deleting := byte(1) // FILE_DISPOSITION_INFO's DeleteFile, a BOOLEAN
	return windows.SetFileInformationByHandle(handle, windows.FileDispositionInfo, &deleting, 1)
}

// state_reopen is kernel32's ReOpenFile, which x/sys/windows does not wrap.
var state_reopen = windows.NewLazySystemDLL("kernel32.dll").NewProc("ReOpenFile")

// state_writable clears the read-only attribute of what handle has open, when
// it is set, through a handle reopened from it with the right to write
// attributes alone, as itself: what it has open is not opened again by name.
// The times are left as they are.
func state_writable(handle windows.Handle) error {
	var basic state_basic
	if err := windows.GetFileInformationByHandleEx(handle, windows.FileBasicInfo, (*byte)(unsafe.Pointer(&basic)), uint32(unsafe.Sizeof(basic))); err != nil {
		return err
	}
	if basic.attributes&windows.FILE_ATTRIBUTE_READONLY == 0 {
		return nil
	}
	if err := state_reopen.Find(); err != nil {
		return err
	}
	writer, _, err := state_reopen.Call(uintptr(handle), windows.FILE_WRITE_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT)
	if windows.Handle(writer) == windows.InvalidHandle {
		return err
	}
	defer windows.CloseHandle(windows.Handle(writer))
	cleared := state_basic{attributes: basic.attributes &^ windows.FILE_ATTRIBUTE_READONLY}
	if cleared.attributes == 0 {
		cleared.attributes = windows.FILE_ATTRIBUTE_NORMAL
	}
	return windows.SetFileInformationByHandle(windows.Handle(writer), windows.FileBasicInfo, (*byte)(unsafe.Pointer(&cleared)), uint32(unsafe.Sizeof(cleared)))
}

// copy reads from and writes to through their handles, then sets from's times
// and attributes on to (state_basic) and flushes it.
func (state_system) copy(from uintptr, to uintptr) error {
	source, destination := windows.Handle(from), windows.Handle(to)
	buffer := make([]byte, 64*1024)
	for {
		var count uint32
		if err := windows.ReadFile(source, buffer, &count, nil); err != nil && !errors.Is(err, windows.ERROR_HANDLE_EOF) {
			return err
		}
		if count == 0 {
			break
		}
		for written := uint32(0); written < count; {
			var done uint32
			if err := windows.WriteFile(destination, buffer[written:count], &done, nil); err != nil {
				return err
			}
			if done == 0 {
				return io.ErrShortWrite
			}
			written += done
		}
	}
	var basic state_basic
	if err := windows.GetFileInformationByHandleEx(source, windows.FileBasicInfo, (*byte)(unsafe.Pointer(&basic)), uint32(unsafe.Sizeof(basic))); err != nil {
		return err
	}
	basic.change = 0 // left as Windows keeps it
	basic.attributes &= state_settable
	if err := windows.SetFileInformationByHandle(destination, windows.FileBasicInfo, (*byte)(unsafe.Pointer(&basic)), uint32(unsafe.Sizeof(basic))); err != nil {
		return err
	}
	return windows.FlushFileBuffers(destination)
}

func (state_system) target(descriptor string) (state_object, error) {
	parsed, err := windows.SecurityDescriptorFromString(descriptor)
	if err != nil {
		return state_object{}, fmt.Errorf("parse security descriptor: %w", err)
	}
	target := state_object{}
	if err := state_list(parsed, "the lock", &target); err != nil {
		return state_object{}, err
	}
	return target, nil
}

// lock sets the access list through the handle with SetSecurityInfo, which
// passes it down to everything below, protected from inheriting.
func (state_system) lock(node uintptr, descriptor string) error {
	parsed, err := windows.SecurityDescriptorFromString(descriptor)
	if err != nil {
		return fmt.Errorf("parse security descriptor: %w", err)
	}
	dacl, _, err := parsed.DACL()
	if err != nil {
		return fmt.Errorf("read DACL: %w", err)
	}
	return windows.SetSecurityInfo(
		windows.Handle(node),
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, dacl, nil,
	)
}

// held is a sharing violation, a locked range, a file mapped into memory, a
// file being deleted (state_relative), refused access, which a file being
// deleted or mapped as an image gives too, or a directory still holding a name
// another process keeps open.
func (state_system) held(err error) bool {
	for _, code := range []windows.Errno{windows.ERROR_SHARING_VIOLATION, windows.ERROR_LOCK_VIOLATION, windows.ERROR_USER_MAPPED_FILE, windows.ERROR_DELETE_PENDING, windows.ERROR_ACCESS_DENIED, windows.ERROR_DIR_NOT_EMPTY} {
		if errors.Is(err, code) {
			return true
		}
	}
	return false
}

func (state_system) close(node uintptr) {
	windows.CloseHandle(windows.Handle(node))
}

// state_basic is FILE_BASIC_INFO, as winbase.h lays it out: the creation,
// last access, last write and change times, and the attributes.
type state_basic struct {
	creation   int64
	access     int64
	write      int64
	change     int64
	attributes uint32
}

// state_settable is the attributes a copy is given from what it copies:
// hidden, system, archive and not content indexed. The others say what the
// file is, which its creation decides. Read-only is not carried: the server
// makes nothing read-only there, and a read-only certificate would keep the
// ACME cache, which renews by renaming a new file over the old, from
// replacing it.
const state_settable = windows.FILE_ATTRIBUTE_HIDDEN | windows.FILE_ATTRIBUTE_SYSTEM | windows.FILE_ATTRIBUTE_ARCHIVE | windows.FILE_ATTRIBUTE_NOT_CONTENT_INDEXED

// state_unsupported reports whether err says the system does not take an
// information class or one of its flags.
func state_unsupported(err error) bool {
	return errors.Is(err, windows.ERROR_INVALID_PARAMETER) || errors.Is(err, windows.ERROR_NOT_SUPPORTED) || errors.Is(err, windows.ERROR_INVALID_FUNCTION)
}

// state_relative opens name, one component (state_name), relative to parent,
// a directory's handle, with NtCreateFile: as itself, a link there opened
// rather than followed, with the backup intent, for synchronous reads and
// writes, sharing reading, writing and deleting, letting a named pipe it
// reaches only identify this server's account, and comparing the name without
// case, as Win32 does. disposition is FILE_OPEN, FILE_CREATE or FILE_OPEN_IF,
// and options FILE_DIRECTORY_FILE or FILE_NON_DIRECTORY_FILE where one is
// required. The right to read attributes and to wait on the handle are added
// to access, as CreateFile adds them. A failure is the Win32 error its
// NTSTATUS maps to, which errors.Is reads as fs.ErrNotExist, fs.ErrExist and
// the rest, except that an entry being deleted, whose NTSTATUS maps to denied
// access, is said as ERROR_DELETE_PENDING.
func state_relative(parent windows.Handle, name string, access uint32, disposition uint32, options uint32) (uintptr, error) {
	if err := state_name(name); err != nil {
		return 0, err
	}
	object, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return 0, err
	}
	quality := windows.SECURITY_QUALITY_OF_SERVICE{ImpersonationLevel: windows.SecurityIdentification, ContextTrackingMode: windows.SECURITY_STATIC_TRACKING}
	quality.Length = uint32(unsafe.Sizeof(quality))
	attributes := windows.OBJECT_ATTRIBUTES{RootDirectory: parent, ObjectName: object, Attributes: windows.OBJ_CASE_INSENSITIVE, SecurityQoS: &quality}
	attributes.Length = uint32(unsafe.Sizeof(attributes))
	var handle windows.Handle
	var status windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&handle, access|windows.SYNCHRONIZE|windows.FILE_READ_ATTRIBUTES, &attributes, &status, nil,
		windows.FILE_ATTRIBUTE_NORMAL, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		disposition, options|windows.FILE_OPEN_REPARSE_POINT|windows.FILE_OPEN_FOR_BACKUP_INTENT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	if err != nil {
		var code windows.NTStatus
		if errors.As(err, &code) && code == windows.STATUS_DELETE_PENDING {
			return 0, windows.ERROR_DELETE_PENDING
		} else if errors.As(err, &code) {
			return 0, code.Errno()
		}
		return 0, err
	}
	return uintptr(handle), nil
}

// state_resolve is path, refused when state_spelling refuses it, made
// absolute: Win32 drops a dot or a space that ends a name as it makes a path
// absolute, so the spelling is judged first.
func state_resolve(path string) (string, error) {
	if err := state_spelling(path); err != nil {
		return "", err
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("refused: %s: %w", path, err)
	}
	return absolute, nil
}

// state_absolute is path, refused when state_spelling refuses it, made
// absolute and in its \\?\ form (state_long).
func state_absolute(path string) (string, error) {
	if strings.HasPrefix(path, `\\?\`) {
		if err := state_spelling(path); err != nil {
			return "", err
		}
		return path, nil
	}
	absolute, err := state_resolve(path)
	if err != nil {
		return "", err
	}
	return state_long(absolute)
}

// state_handle opens path, a volume's root or what state_open examines, as
// itself, by its \\?\ name so that Win32 does not respell it on the way: a
// link at path is opened rather than followed, and the opens of others are
// not held off. A named pipe that something on the way sends the open to sees
// this server's account only to identify it, never to act as it.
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

// state_inspect applies state_examined and state_linked to path through a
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

// state_examine applies state_examined to what handle has open, path, and
// returns what state_read read of it.
func state_examine(handle windows.Handle, path string, key string, judge state_judge) (state_object, error) {
	object, err := state_read(handle, path, true)
	if err != nil {
		return state_object{}, err
	}
	return object, state_examined(path, key, object, judge)
}

// state_read reads what handle has open, path: refused unless it is a file or
// a directory on disk; its attributes and its number of names, hard links
// included; for a reparse point its tag, and for a junction whether it mounts
// a volume (state_mounted); and, when security is true and it is not a
// reparse point, its owner and its access list. Each is read through the one
// handle, so the path cannot be pointed elsewhere between one read and the
// next. Go reports a junction as irregular rather than as a link, and a
// deduplicated file as regular, so the attribute itself is read.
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
	if object.attributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		var tagged state_tagged
		if err := windows.GetFileInformationByHandleEx(handle, windows.FileAttributeTagInfo, (*byte)(unsafe.Pointer(&tagged)), uint32(unsafe.Sizeof(tagged))); err != nil {
			return state_object{}, fmt.Errorf("read the reparse point of %s: %w", path, err)
		}
		object.tag = tagged.tag
		if object.tag == state_junction {
			object.mounted = state_volumed(handle)
		}
		return object, nil
	}
	if !security {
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

// state_tagged is FILE_ATTRIBUTE_TAG_INFO, as winbase.h lays it out: the
// attributes and the reparse tag.
type state_tagged struct {
	attributes uint32
	tag        uint32
}

// state_volumed reports whether handle, a junction opened as itself, mounts a
// volume in a folder (state_mounted), from the reparse point
// FSCTL_GET_REPARSE_POINT reads through it. It only chooses the words of the
// refusal a junction gets, so a reparse point that does not read is taken for
// a junction's.
func state_volumed(handle windows.Handle) bool {
	buffer := make([]byte, windows.MAXIMUM_REPARSE_DATA_BUFFER_SIZE)
	var returned uint32
	if err := windows.DeviceIoControl(handle, windows.FSCTL_GET_REPARSE_POINT, nil, 0, &buffer[0], uint32(len(buffer)), &returned, nil); err != nil {
		return false
	}
	return state_mounted(buffer[:returned])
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
