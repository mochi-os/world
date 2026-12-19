// Mochi world: where the server keeps its state and configuration on Windows.
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

//go:build windows

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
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
// beside it, which another account may have planted or may change
// (ini_examine), by the accounts the state directories trust.
func ini_check(path string) error {
	return ini_judged(path, ini_examination{})
}

// state_secured is the [world] data directory, absolute, as state_ready
// locked it at this start (state_prepare), the only directory a moved [tls]
// file is named as copied into; "" until then, and when it was not locked,
// as on a volume that keeps no access lists.
var state_secured string

// ini_served refuses path, a configured [tls] certificate, as ini_check
// does; one the server moves out is restored into the [world] data
// directory locked at this start (state_secured), never back to where any
// account could read it. A reload while the server runs, running, moves
// nothing.
func ini_served(path string, running bool) error {
	return ini_judged(path, ini_examination{served: true, restore: state_secured, running: running})
}

// ini_secret refuses path, a configured [tls] key, as ini_served does, and
// also when another account may read it.
func ini_secret(path string, running bool) error {
	return ini_judged(path, ini_examination{served: true, secret: true, restore: state_secured, running: running})
}

// ini_judged is ini_examine for path through the Windows handles, as use
// says, for the accounts this start runs as.
func ini_judged(path string, use ini_examination) error {
	user, err := state_user()
	if err != nil {
		return err
	}
	groups, err := state_groups(windows.GetCurrentProcessToken())
	if err != nil {
		return err
	}
	service := state_service()
	accounts, judge := state_trust(user, groups, service)
	absolute, err := state_resolve(path)
	if err != nil {
		return err
	}
	use.accounts, use.privileged = accounts, state_privileged(user, groups)
	return ini_examine(state_system{}, absolute, use, judge)
}

// state_trust is the accounts the lock names beside SYSTEM and Administrators
// for a start whose token's user is user and groups are groups, as
// state_granted chooses them, and the judge that trusts exactly those, made
// together so the two never differ: an elevated administrator's own account,
// which the lock leaves out since that administrator's programs that run
// without elevation carry it too, is trusted neither as an owner nor in an
// entry, and what those programs made is refused as another account's.
func state_trust(user string, groups []state_group, service string) ([]string, state_judge) {
	accounts := state_granted(user, groups, service)
	return accounts, state_judgement(accounts)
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
// for one file, which ini_examine would refuse.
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
// as another account's. The judge trusts the accounts the lock names
// (state_trust). A directory that is a
// link, holds one, has an owner other than those, lets another account
// replace it, is or holds one of the directories state_reserve names, or
// cannot be locked, is an error, and the server does not start; one on a
// volume that keeps no access lists has nothing to lock, and is warned of.
func state_prepare() error {
	user, err := state_user()
	if err != nil {
		return fmt.Errorf("state: %w", err)
	}
	groups, err := state_groups(windows.GetCurrentProcessToken())
	if err != nil {
		return fmt.Errorf("state: %w", err)
	}
	service := state_service()
	accounts, judge := state_trust(user, groups, service)
	hosts := certificate_hosts()
	bounds := state_bounds{reserved: state_reserve(judge), ours: func(name string) bool { return state_written(name, hosts) }, privileged: state_privileged(user, groups)}
	current := state_directory()
	if installed, err := state_resolve(current); err == nil {
		bounds.installed = installed
	}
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
		persistent, err := state_ready(state_system{}, absolute, keys[directory], accounts, bounds, judge)
		if err != nil {
			return fmt.Errorf("state: %w", err)
		}
		if !persistent {
			warn("state: %s is on a volume that keeps no access lists, so it is not locked", directory)
		} else if directory == data {
			state_secured = absolute
		}
	}
	previous := state_previous()
	if !ini_bool("world", "public", false) {
		previous = "" // not listed, so no listing id to carry: state_migrate looks at nothing, a start at a time
	}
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

// state_appoint makes Administrators the owner this process's token gives
// what it creates, when state_appointed says it should: under the "object
// creator" policy an elevated administrator's token gives it the
// administrator's own account, which the rules do not trust, since that
// account's processes that run without elevation carry it too. It is called
// first thing in main, before anything is made. A token it cannot read or
// change is left as it is, and main passes over the error: the directories
// the server makes are then refused by its own checks, naming their owner.
func state_appoint() error {
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY|windows.TOKEN_ADJUST_DEFAULT, &token); err != nil {
		return err
	}
	defer token.Close()
	owner, err := state_owner(token)
	if err != nil {
		return err
	}
	groups, err := state_groups(token)
	if err != nil || !state_appointed(owner, groups) {
		return err
	}
	administrators, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return err
	}
	owning := state_owning{owner: administrators}
	return windows.SetTokenInformation(token, windows.TokenOwner, (*byte)(unsafe.Pointer(&owning)), uint32(unsafe.Sizeof(owning)))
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

// state_owner is the SID token makes the owner of what it creates,
// TokenOwner: its account, or under UAC elevation Administrators, unless a
// policy names the account instead.
func state_owner(token windows.Token) (string, error) {
	for size := uint32(64); ; {
		buffer := make([]uint64, (size+7)/8)
		data := unsafe.Slice((*byte)(unsafe.Pointer(&buffer[0])), len(buffer)*8)
		err := windows.GetTokenInformation(token, windows.TokenOwner, &data[0], uint32(len(data)), &size)
		if err == nil {
			return (*state_owning)(unsafe.Pointer(&buffer[0])).owner.String(), nil
		}
		if !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) || size <= uint32(len(data)) {
			return "", fmt.Errorf("read the owner this server gives what it creates: %w", err)
		}
	}
}

// state_groups is the groups token holds, each with its attributes, for
// state_granted and state_appointed.
func state_groups(token windows.Token) ([]state_group, error) {
	held, err := token.GetTokenGroups()
	if err != nil {
		return nil, fmt.Errorf("read this server's groups: %w", err)
	}
	groups := []state_group{}
	for _, group := range held.AllGroups() {
		groups = append(groups, state_group{identity: group.Sid.String(), attributes: group.Attributes})
	}
	return groups, nil
}

// state_traced is the name Windows gives the directory path leads to, walked
// to from its volume's root through handles (state_tracing).
func state_traced(path string, judge state_judge) (string, bool) {
	root, names, err := state_split(path)
	if err != nil {
		return "", false
	}
	return state_tracing(root, names, path, judge, 0)
}

// state_followings is the most reparse points a walk to a reserved directory
// follows, so that links leading to one another end it.
const state_followings = 8

// state_tracing walks from root down names, the path path names, through
// handles, as state_traced: each directory opened relative to the handle of
// the one above, as itself, and read through its own handle. A reparse point
// that names no other place, one a filter keeps data behind, is walked
// through as the directory it is. One that does is followed only when
// state_tied says no account the judge does not trust can have made it: what
// it leads to is read through the handle the walk judged it by
// (state_pointed), never by opening its name again, a symbolic link relative
// to where it is resolved against the directories walked to it
// (state_resolved), and the walk starts over from that path's root with the
// rest of names after it, so every reparse point on the way there is judged
// the same way, followed counting those followed so far. A reparse point not
// so tied, one leading to a share or to a path state_destination does not
// give, more than state_followings of them, or anything missing or that will
// not open, stops the walk, and followed is false.
func state_tracing(root string, names []string, path string, judge state_judge, followings int) (string, bool) {
	handle, err := state_handle(root, windows.READ_CONTROL)
	if err != nil {
		return "", false
	}
	above, err := state_read(handle, root, true)
	for index, name := range names {
		if err != nil {
			break
		}
		var node uintptr
		if node, err = state_relative(handle, name, windows.READ_CONTROL, false, windows.FILE_OPEN, 0, nil); err != nil {
			break
		}
		object, failure := state_read(windows.Handle(node), name, true)
		if failure == nil && object.attributes&ini_reparse != 0 && object.tag&state_surrogate != 0 {
			destination, below, readable := state_pointed(windows.Handle(node))
			windows.CloseHandle(windows.Handle(node))
			windows.CloseHandle(handle)
			if !readable || followings >= state_followings || !state_tied(object, above, judge) {
				return "", false
			}
			if destination == "" {
				if below, readable = state_resolved(names[:index], below); !readable {
					return "", false
				}
				destination = root
			}
			return state_tracing(destination, append(below, names[index+1:]...), path, judge, followings+1)
		}
		windows.CloseHandle(handle)
		handle, above, err = windows.Handle(node), object, failure
	}
	if err != nil {
		windows.CloseHandle(handle)
		return "", false
	}
	defer windows.CloseHandle(handle)
	final, err := state_location(handle, path)
	return final, err == nil
}

// state_pointed is where the reparse point handle has open, as itself, leads
// (state_destination), read through that handle.
func state_pointed(handle windows.Handle) (string, []string, bool) {
	data := make([]byte, windows.MAXIMUM_REPARSE_DATA_BUFFER_SIZE)
	var returned uint32
	if err := windows.DeviceIoControl(handle, windows.FSCTL_GET_REPARSE_POINT, nil, 0, &data[0], uint32(len(data)), &returned, nil); err != nil {
		return "", nil, false
	}
	return state_destination(data[:returned])
}

// relocate opens name relative to parent as itself, asking only to delete it
// and to read its attributes, which the directory's FILE_DELETE_CHILD and
// FILE_LIST_DIRECTORY for the server's accounts grant whatever its own list
// says, with no right to wait on it, which its list could deny (state_native),
// and renames it into place under its name, answering its attributes, read
// through the same handle. Both calls wait for what they ask whatever the
// handle is opened for.
func (system state_system) relocate(parent uintptr, name string, place uintptr) (uint32, error) {
	node, err := state_native(windows.Handle(parent), name, windows.DELETE|windows.FILE_READ_ATTRIBUTES, false, windows.FILE_OPEN, 0, nil)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(windows.Handle(node))
	// FILE_BASIC_INFORMATION: four times, then the attributes, aligned as
	// its times are.
	var basic [5]uint64
	var status windows.IO_STATUS_BLOCK
	if err := windows.NtQueryInformationFile(windows.Handle(node), &status, (*byte)(unsafe.Pointer(&basic[0])), uint32(unsafe.Sizeof(basic)), windows.FileBasicInformation); err != nil {
		return 0, fmt.Errorf("read the attributes of %s: %w", name, err)
	}
	return uint32(basic[4]), system.rename(node, place, name)
}

// claim claims node, path, through a mutex the system names after the
// volume and file id of what node has open (reference), made with
// descriptor in a private namespace bounded by Administrators
// (state_namespace): only a start whose token holds that group, SYSTEM's or
// an elevated administrator's, can open the namespace or make anything in
// it, whatever name another account computes from what it can read. The
// mutex is this start's until release, or until it ends, which Windows takes
// as letting go. A start whose token does not hold the group can neither
// lock nor open a directory the server's accounts locked, and claims
// nothing; for one that does, a namespace or mutex it cannot make or open
// was made by another program, and it is refused (state_squatted). A mutex
// belongs to the thread that took it, so the goroutine stays on its thread
// until release.
func (system state_system) claim(node uintptr, path string, descriptor string) (func(), error) {
	reference, err := system.reference(node, path)
	if err != nil {
		return nil, err
	}
	security, err := windows.SecurityDescriptorFromString(descriptor)
	if err != nil {
		return nil, err
	}
	name, err := windows.UTF16PtrFromString(fmt.Sprintf(`%s\state-%016x-%x`, state_alias, reference.serial, reference.number))
	if err != nil {
		return nil, err
	}
	attributes := windows.SecurityAttributes{SecurityDescriptor: security}
	attributes.Length = uint32(unsafe.Sizeof(attributes))
	runtime.LockOSThread()
	namespace, err := state_namespace()
	if err != nil {
		runtime.UnlockOSThread()
		if !state_administering() {
			return func() {}, nil
		}
		return nil, state_squatted(path, err)
	}
	leave := func() {
		if namespace != 0 {
			state_namespaces.close.Call(namespace, 0)
		}
		runtime.UnlockOSThread()
	}
	mutex, err := windows.CreateMutex(&attributes, false, name)
	if mutex == 0 {
		leave()
		return nil, state_squatted(path, err)
	}
	event, err := windows.WaitForSingleObject(mutex, 0)
	switch {
	case event == windows.WAIT_OBJECT_0, event == windows.WAIT_ABANDONED:
	case event == uint32(windows.WAIT_TIMEOUT):
		windows.CloseHandle(mutex)
		leave()
		return nil, state_claimed
	default:
		windows.CloseHandle(mutex)
		leave()
		return nil, fmt.Errorf("claim %s: %w", path, err)
	}
	return func() {
		windows.ReleaseMutex(mutex)
		windows.CloseHandle(mutex)
		leave()
	}, nil
}

// state_namespaces is the kernel32 functions a private namespace is made
// and opened with, which x/sys/windows does not wrap.
var state_namespaces = struct {
	boundary, add, free, create, open, close *windows.LazyProc
}{
	boundary: windows.NewLazySystemDLL("kernel32.dll").NewProc("CreateBoundaryDescriptorW"),
	add:      windows.NewLazySystemDLL("kernel32.dll").NewProc("AddSIDToBoundaryDescriptor"),
	free:     windows.NewLazySystemDLL("kernel32.dll").NewProc("DeleteBoundaryDescriptor"),
	create:   windows.NewLazySystemDLL("kernel32.dll").NewProc("CreatePrivateNamespaceW"),
	open:     windows.NewLazySystemDLL("kernel32.dll").NewProc("OpenPrivateNamespaceW"),
	close:    windows.NewLazySystemDLL("kernel32.dll").NewProc("ClosePrivateNamespace"),
}

// state_alias is the prefix of the private namespace claims are made in.
const state_alias = "mochi-world"

// state_namespace is a handle to the private namespace claims are made in,
// made when missing: its boundary holds Administrators alone, so only a
// token holding that group can make or open it, and its list grants SYSTEM
// and Administrators alone.
func state_namespace() (uintptr, error) {
	alias, err := windows.UTF16PtrFromString(state_alias)
	if err != nil {
		return 0, err
	}
	if err := state_namespaces.boundary.Find(); err != nil {
		return 0, err
	}
	boundary, _, err := state_namespaces.boundary.Call(uintptr(unsafe.Pointer(alias)), 0)
	if boundary == 0 {
		return 0, fmt.Errorf("make the boundary of %s: %w", state_alias, err)
	}
	defer func() { state_namespaces.free.Call(boundary) }()
	administrators, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return 0, err
	}
	if added, _, err := state_namespaces.add.Call(uintptr(unsafe.Pointer(&boundary)), uintptr(unsafe.Pointer(administrators))); added == 0 {
		return 0, fmt.Errorf("bound %s by Administrators: %w", state_alias, err)
	}
	security, err := windows.SecurityDescriptorFromString("D:P(A;;GA;;;SY)(A;;GA;;;BA)")
	if err != nil {
		return 0, err
	}
	attributes := windows.SecurityAttributes{SecurityDescriptor: security}
	attributes.Length = uint32(unsafe.Sizeof(attributes))
	namespace, _, err := state_namespaces.create.Call(uintptr(unsafe.Pointer(&attributes)), boundary, uintptr(unsafe.Pointer(alias)))
	if namespace != 0 {
		return namespace, nil
	}
	if !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return 0, fmt.Errorf("make %s: %w", state_alias, err)
	}
	if namespace, _, err = state_namespaces.open.Call(boundary, uintptr(unsafe.Pointer(alias))); namespace == 0 {
		return 0, fmt.Errorf("open %s: %w", state_alias, err)
	}
	if err := state_namespaced(windows.Handle(namespace)); err != nil {
		state_namespaces.close.Call(namespace, 0)
		return 0, err
	}
	return namespace, nil
}

// state_namespaced refuses namespace, one another process made, unless
// SYSTEM or Administrators own it: a token holding Administrators only for
// denying, an administrator's not elevated, may be let make one by the
// boundary's check, and would own it, its list letting it squat on every
// claim.
func state_namespaced(namespace windows.Handle) error {
	security, err := windows.GetSecurityInfo(namespace, windows.SE_KERNEL_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("read who made %s: %w", state_alias, err)
	}
	owner, _, err := security.Owner()
	if err != nil {
		return fmt.Errorf("read who made %s: %w", state_alias, err)
	}
	if made := owner.String(); made != "S-1-5-18" && made != "S-1-5-32-544" {
		return fmt.Errorf("%s was made by %s, neither SYSTEM nor Administrators", state_alias, made)
	}
	return nil
}

// state_administering reports whether the token this start runs with holds
// Administrators enabled, or is SYSTEM's (state_privileged).
func state_administering() bool {
	user, err := state_user()
	if err != nil {
		return false
	}
	groups, err := state_groups(windows.GetCurrentProcessToken())
	return err == nil && state_privileged(user, groups)
}

// state_squatted is the refusal of path when a start that may make its claim
// cannot: another program made what the claim is made through first.
func state_squatted(path string, err error) error {
	return state_refuse(path, fmt.Sprintf("refused: %s cannot be claimed for this start of Mochi World, since another program holds what a claim is made through (%v)", path, err), "restart the computer, then start Mochi World")
}

// state_reserve is the directories a state directory must keep clear of
// (state_reserves), by the judge's trust: the Windows directory and
// everything in it; ProgramData and ProgramData\Mochi, which mochi-server's
// directories and world.conf share, themselves; both Program Files
// directories and everything in them, the server's own installation among
// it; the directory holding the server's program, wherever it is, and every
// directory holding that; the profiles directory and each account's folder
// in it, Public's among them, and Public wherever it is; and mochi-server's
// data and cache directories, at their defaults and where its installer put
// them, which are neither in nor around a state directory. Each is named as
// Windows names it, walked to through handles (state_traced), or as spelled
// where the walk stops: any account may make ProgramData\Mochi\data a
// junction where mochi-server is not installed, or where its installer made
// the directory but mochi-server has not locked it yet, which would
// otherwise make the reserved directory whatever that account chose.
func state_reserve(judge state_judge) []state_reserved {
	reserved := []state_reserved{}
	add := func(path string, name string, reach int) {
		if path == "" {
			return
		}
		absolute, err := filepath.Abs(path)
		if err != nil {
			return
		}
		final, followed := state_traced(absolute, judge)
		if !followed {
			if final, err = state_long(absolute); err != nil {
				return
			}
		}
		reserved = append(reserved, state_reserved{path: final, name: name, reach: reach})
	}
	folder := func(identifier *windows.KNOWNFOLDERID) string {
		path, err := windows.KnownFolderPath(identifier, 0)
		if err != nil {
			return ""
		}
		return path
	}
	system, _ := windows.GetSystemWindowsDirectory()
	add(system, "the Windows directory", state_inside)
	add(folder(windows.FOLDERID_ProgramData), "ProgramData", state_itself)
	add(state_base(), "ProgramData\\Mochi", state_itself)
	add(folder(windows.FOLDERID_ProgramFiles), "Program Files", state_inside)
	add(folder(windows.FOLDERID_ProgramFilesX86), "Program Files (x86)", state_inside)
	if program, err := os.Executable(); err == nil {
		add(filepath.Dir(program), "the directory holding this server's program", state_holding)
	}
	add(folder(windows.FOLDERID_UserProfiles), "the folder holding each account's", state_profiles)
	add(folder(windows.FOLDERID_Public), "Public", state_itself)
	add(filepath.Join(state_base(), "data"), "mochi-server's data directory", state_overlap)
	add(filepath.Join(state_base(), "cache"), "mochi-server's cache directory", state_overlap)
	if key, err := registry.OpenKey(registry.LOCAL_MACHINE, `Software\Mochi`, registry.QUERY_VALUE); err == nil {
		for value, name := range map[string]string{"DataFolder": "mochi-server's data directory", "CacheFolder": "mochi-server's cache directory"} {
			if path, _, err := key.GetStringValue(value); err == nil {
				add(path, name, state_overlap)
			}
		}
		key.Close()
	}
	return reserved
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

// state_judgement is the judge for accounts: state_trusted, and state_named
// for a refusal.
func state_judgement(accounts []string) state_judge {
	return state_judge{
		trusted: func(identity string) bool { return state_trusted(identity, accounts) },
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

// root opens the root to read its list alone: that is all a handle names
// relative to needs, and an open that asks to read data must share it with
// whoever else holds the root, so another account holding it unshared could
// otherwise stop every start.
func (state_system) root(path string) (uintptr, error) {
	handle, err := state_handle(path, windows.READ_CONTROL)
	return uintptr(handle), err
}

// reopen opens through ReOpenFile, as itself, sharing everything.
func (state_system) reopen(node uintptr, path string, access uint32) (uintptr, error) {
	if err := state_reopen.Find(); err != nil {
		return 0, err
	}
	handle, _, err := state_reopen.Call(node, uintptr(access|windows.SYNCHRONIZE|windows.FILE_READ_ATTRIBUTES),
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT)
	if windows.Handle(handle) == windows.InvalidHandle {
		return 0, fmt.Errorf("open %s again: %w", path, err)
	}
	return handle, nil
}

// freeze opens through ReOpenFile, as itself, sharing only reading: Windows
// refuses, as a sharing violation, any open that would write to it, delete
// it or rename it while the handle is open, and this open while one that may
// is open.
func (state_system) freeze(node uintptr, path string, access uint32) (uintptr, error) {
	if err := state_reopen.Find(); err != nil {
		return 0, err
	}
	handle, _, err := state_reopen.Call(node, uintptr(access|windows.SYNCHRONIZE|windows.FILE_READ_ATTRIBUTES),
		windows.FILE_SHARE_READ,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT)
	if windows.Handle(handle) == windows.InvalidHandle {
		return 0, fmt.Errorf("open %s again sharing only reading: %w", path, err)
	}
	return handle, nil
}

func (state_system) final(node uintptr, path string) (string, error) {
	return state_location(windows.Handle(node), path)
}

func (state_system) volume(node uintptr, path string) (bool, error) {
	return state_volume(windows.Handle(node), path)
}

func (state_system) open(parent uintptr, name string, access uint32) (uintptr, error) {
	return state_relative(windows.Handle(parent), name, access, false, windows.FILE_OPEN, 0, nil)
}

// hold opens without sharing deleting: Windows then refuses any other open
// that asks to delete or rename it, and refuses this one while such a handle
// is open, as a sharing violation.
func (state_system) hold(parent uintptr, name string, access uint32) (uintptr, error) {
	return state_relative(windows.Handle(parent), name, access, true, windows.FILE_OPEN, 0, nil)
}

// make gives NtCreateFile descriptor, parsed, as the new directory's own, so
// the directory never holds, for an instant, what its parent passes down.
func (state_system) make(parent uintptr, name string, access uint32, descriptor string) (uintptr, error) {
	var security *windows.SECURITY_DESCRIPTOR
	if descriptor != "" {
		parsed, err := windows.SecurityDescriptorFromString(descriptor)
		if err != nil {
			return 0, fmt.Errorf("parse security descriptor: %w", err)
		}
		security = parsed
	}
	return state_relative(windows.Handle(parent), name, access, true, windows.FILE_CREATE, windows.FILE_DIRECTORY_FILE, security)
}

// create creates a file to write a copy, or the marker, to.
func (state_system) create(parent uintptr, name string) (uintptr, error) {
	return state_relative(windows.Handle(parent), name, windows.GENERIC_WRITE, false, windows.FILE_CREATE, windows.FILE_NON_DIRECTORY_FILE, nil)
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

// remove deletes through FileDispositionInformationEx with POSIX semantics,
// so the name goes when this handle closes even while another process holds
// the file open, a read-only file included. Windows 10 before 1809, and some
// file systems, lack the flag that ignores the read-only attribute, and before
// 1709 POSIX semantics too: there the attribute, which would refuse the delete
// as denied access, is cleared first (state_writable), and the delete asked
// with POSIX semantics, then where they are lacking with
// FileDispositionInformation (state_disposition).
func (state_system) remove(node uintptr) error {
	handle := windows.Handle(node)
	err := state_disposition(handle, windows.FileDispositionInformationEx, windows.FILE_DISPOSITION_DELETE|windows.FILE_DISPOSITION_POSIX_SEMANTICS|windows.FILE_DISPOSITION_IGNORE_READONLY_ATTRIBUTE, 4)
	if err == nil || !state_unsupported(err) {
		return err
	}
	if err := state_writable(handle); err != nil {
		return err
	}
	err = state_disposition(handle, windows.FileDispositionInformationEx, windows.FILE_DISPOSITION_DELETE|windows.FILE_DISPOSITION_POSIX_SEMANTICS, 4)
	if err == nil || !state_unsupported(err) {
		return err
	}
	return state_disposition(handle, windows.FileDispositionInformation, 1, 1) // FILE_DISPOSITION_INFORMATION's DeleteFile, a BOOLEAN
}

// state_disposition sets what handle has open to be deleted, through
// NtSetInformationFile with class, FileDispositionInformationEx and its flags
// or FileDispositionInformation and its BOOLEAN, value, size bytes of it. The
// NTSTATUS is kept, so that STATUS_CANNOT_DELETE, which Win32 says as denied
// access, and which a running program's file, mapped as an image, gives, is
// said as ERROR_USER_MAPPED_FILE: another process has it mapped, which
// restarting the computer ends (held).
func state_disposition(handle windows.Handle, class uint32, value uint32, size uint32) error {
	var block windows.IO_STATUS_BLOCK
	err := windows.NtSetInformationFile(handle, &block, (*byte)(unsafe.Pointer(&value)), size, class)
	var code windows.NTStatus
	switch {
	case errors.As(err, &code) && code == windows.STATUS_CANNOT_DELETE:
		return windows.ERROR_USER_MAPPED_FILE
	case errors.As(err, &code):
		return code.Errno()
	}
	return err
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

// copy reads from and writes to through their handles, then reads from again
// and fails as a sharing violation, which held reports, when what it read the
// second time differs from what it copied: whatever the volume makes of the
// handle sharing only reading that freeze opens, a process that still writes
// to from, through a view it mapped before, leaves no torn copy. It then sets
// from's times and attributes on to (state_basic) and flushes it.
func (state_system) copy(from uintptr, to uintptr) error {
	source, destination := windows.Handle(from), windows.Handle(to)
	buffer := make([]byte, 64*1024)
	copied := sha256.New()
	for {
		var count uint32
		if err := windows.ReadFile(source, buffer, &count, nil); err != nil && !errors.Is(err, windows.ERROR_HANDLE_EOF) {
			return err
		}
		if count == 0 {
			break
		}
		copied.Write(buffer[:count])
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
	if _, err := windows.Seek(source, 0, 0); err != nil {
		return err
	}
	again := sha256.New()
	for {
		var count uint32
		if err := windows.ReadFile(source, buffer, &count, nil); err != nil && !errors.Is(err, windows.ERROR_HANDLE_EOF) {
			return err
		}
		if count == 0 {
			break
		}
		again.Write(buffer[:count])
	}
	if !bytes.Equal(copied.Sum(nil), again.Sum(nil)) {
		return fmt.Errorf("it changed while it was copied: %w", windows.ERROR_SHARING_VIOLATION)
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

// seal sets the access list through the handle with SetKernelObjectSecurity,
// which writes the object's own descriptor and, unlike SetSecurityInfo,
// passes nothing down to what is below it; the descriptor's control, P and
// AI, is the lock's, and the flag makes it protected.
func (state_system) seal(node uintptr, descriptor string) error {
	parsed, err := windows.SecurityDescriptorFromString(descriptor)
	if err != nil {
		return fmt.Errorf("parse security descriptor: %w", err)
	}
	return windows.SetKernelObjectSecurity(windows.Handle(node), windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, parsed)
}

// held is a sharing violation, a locked range, a file mapped into memory, a
// file being deleted (state_relative), or a directory still holding a name
// another process keeps open, or that a handle opened before the lock filled
// again.
func (state_system) held(err error) bool {
	for _, code := range []windows.Errno{windows.ERROR_SHARING_VIOLATION, windows.ERROR_LOCK_VIOLATION, windows.ERROR_USER_MAPPED_FILE, windows.ERROR_DELETE_PENDING, windows.ERROR_DIR_NOT_EMPTY} {
		if errors.Is(err, code) {
			return true
		}
	}
	return false
}

// denied is refused access, which permissions that keep the server out give,
// and also a running program's file, or one being deleted, as it is opened.
func (state_system) denied(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED)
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
// writes, sharing reading, writing and, unless held is true (state_files'
// hold), deleting, letting a named pipe it reaches only identify this
// server's account, and comparing the name without case, as Win32 does.
// disposition is FILE_OPEN, FILE_CREATE or FILE_OPEN_IF, and options
// FILE_DIRECTORY_FILE or FILE_NON_DIRECTORY_FILE where one is required;
// security, when not nil, is what something created is given in place of
// what parent passes down. The right to read attributes and to wait on the
// handle are added to access, as CreateFile adds them (state_native).
func state_relative(parent windows.Handle, name string, access uint32, held bool, disposition uint32, options uint32, security *windows.SECURITY_DESCRIPTOR) (uintptr, error) {
	return state_native(parent, name, access|windows.SYNCHRONIZE|windows.FILE_READ_ATTRIBUTES, held, disposition, options|windows.FILE_SYNCHRONOUS_IO_NONALERT, security)
}

// state_native is state_relative asking for access alone, and for
// synchronous reads and writes only when options says so: a handle that
// only renames what it opens needs neither the right to wait on it, which
// unlike DELETE and FILE_READ_ATTRIBUTES the directory holding it cannot
// grant whatever its own list says, nor synchronous I/O, which needs that
// right. A failure is the Win32 error its NTSTATUS maps to, which errors.Is
// reads as fs.ErrNotExist, fs.ErrExist and the rest, except that an entry
// being deleted, whose NTSTATUS maps to denied access, is said as
// ERROR_DELETE_PENDING.
func state_native(parent windows.Handle, name string, access uint32, held bool, disposition uint32, options uint32, security *windows.SECURITY_DESCRIPTOR) (uintptr, error) {
	if err := state_name(name); err != nil {
		return 0, err
	}
	object, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return 0, err
	}
	quality := windows.SECURITY_QUALITY_OF_SERVICE{ImpersonationLevel: windows.SecurityIdentification, ContextTrackingMode: windows.SECURITY_STATIC_TRACKING}
	quality.Length = uint32(unsafe.Sizeof(quality))
	attributes := windows.OBJECT_ATTRIBUTES{RootDirectory: parent, ObjectName: object, Attributes: windows.OBJ_CASE_INSENSITIVE, SecurityDescriptor: security, SecurityQoS: &quality}
	attributes.Length = uint32(unsafe.Sizeof(attributes))
	share := uint32(windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE)
	if held {
		share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE
	}
	var handle windows.Handle
	var status windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&handle, access, &attributes, &status, nil,
		windows.FILE_ATTRIBUTE_NORMAL, share,
		disposition, options|windows.FILE_OPEN_REPARSE_POINT|windows.FILE_OPEN_FOR_BACKUP_INTENT, 0, 0)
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
	object, err := state_examine(handle, path, state_along, judge)
	if err != nil {
		return err
	}
	return state_linked(path, object.attributes, object.links)
}

// state_examine applies state_examined, with place, to what handle has open,
// path, and returns what state_read read of it.
func state_examine(handle windows.Handle, path string, place int, judge state_judge) (state_object, error) {
	object, err := state_read(handle, path, true)
	if err != nil {
		return state_object{}, err
	}
	return object, state_examined(path, "", object, place, judge)
}

// state_read reads what handle has open, path: refused unless it is a file or
// a directory on disk; its attributes and its number of names, hard links
// included; for a reparse point its tag, and for a junction whether it mounts
// a volume (state_mounted); and, when security is true, its owner and its
// access list, a reparse point's own, which say whether a state directory
// that is one was ever locked. Each is read through the one handle, so the
// path cannot be pointed elsewhere between one read and the next. Go reports
// a junction as irregular rather than as a link, and a deduplicated file as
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
	if object.attributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		var tagged state_tagged
		if err := windows.GetFileInformationByHandleEx(handle, windows.FileAttributeTagInfo, (*byte)(unsafe.Pointer(&tagged)), uint32(unsafe.Sizeof(tagged))); err != nil {
			return state_object{}, fmt.Errorf("read the reparse point of %s: %w", path, err)
		}
		object.tag = tagged.tag
		if object.tag == state_junction {
			object.mounted = state_volumed(handle)
		}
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
// make that path, so: each directory on the way is examined as itself, and
// one that is a link or owned by an account the judge does not trust holds
// no id to carry (state_unreached), with nothing said about it;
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
			return nil, state_unreached(component, err)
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
	object, err := state_examine(handle, path, state_below, judge)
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
