// Mochi world: the Windows state directories' access list and the accounts it
// names, the rules the configuration and the state directories are walked and
// judged by, the walks, the lock and the replacement of what a first lock
// finds, through handles a small interface gives (state_files), and carrying
// the listing id over from where the state used to live, decided here on every
// platform so their tests run where the suite does.
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/bits"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
)

// service_name is the Windows service the installer registers this server as
// (ServiceInstall in build/msi/world.wxs), which svc.Run is handed and whose
// configured account the state directories grant.
const service_name = "mochi-world"

// state_identity_most is the most of an old world.id that is read: an id, its
// line ending and room for space around it.
const state_identity_most = 64

// state_installer is the SID of NT SERVICE\TrustedInstaller, which owns much
// of Windows itself.
const state_installer = "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"

// state_trustees names the accounts state_trusted accepts, for a refusal.
const state_trustees = "SYSTEM, TrustedInstaller, Administrators, this server's account or the account the " + service_name + " service runs as"

// state_migrate copies world.id, the listing id, from previous into current
// when data, [world] data, is at its default and current holds none, and
// reports whether it did. A current world.id is looked for first, so the old
// one is opened only while this server has no id of its own: previous is a
// path any local account may make, and open, which refuses a link or a
// foreign owner on the way there, is the only thing that reads it. Only
// world.id is carried: what an earlier release kept in previous inherits the
// drive root's entry letting any local account change it, so its
// certificates and ACME account key are left behind for autocert to replace.
// The id is copied only in the form core takes, and core keys a listing by the
// server's peer and its id, so an id planted there can only rename this
// server's own listing. previous is not changed; current is the caller's, made
// and locked before this runs, and an id that appears in it meanwhile is kept.
func state_migrate(previous string, current string, data string, open func(string) (*os.File, error)) (bool, error) {
	if data != "" || previous == "" {
		return false, nil
	}
	destination := filepath.Join(current, "world.id")
	if _, err := os.Lstat(destination); err == nil {
		return false, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	id, found, err := state_identity(open, filepath.Join(previous, "world.id"))
	if err != nil || !found {
		return false, err
	}
	file, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	_, err = file.WriteString(id + "\n")
	if closed := file.Close(); err == nil {
		err = closed
	}
	if err != nil {
		_ = os.Remove(destination) // made above, so the next start tries again
		return false, err
	}
	return true, nil
}

// state_identity is the listing id held by the file open gives for path: a
// regular file of at most state_identity_most bytes holding an id
// listing_parse accepts. found is false when there is no such id; err is why
// a file that is there was refused.
func state_identity(open func(string) (*os.File, error), path string) (string, bool, error) {
	file, err := open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	} else if err != nil {
		return "", false, err
	}
	defer file.Close()
	status, err := file.Stat()
	if err != nil {
		return "", false, err
	}
	if !status.Mode().IsRegular() {
		return "", false, fmt.Errorf("refused: %s is not a regular file", path)
	}
	content, err := io.ReadAll(io.LimitReader(file, state_identity_most+1))
	if err != nil {
		return "", false, err
	}
	if len(content) > state_identity_most {
		return "", false, nil
	}
	id, valid := listing_parse(content)
	return id, valid, nil
}

// state_accounts is accounts, SIDs, each once in order, without an empty one
// or LocalSystem, which the descriptor names as SY.
func state_accounts(accounts []string) []string {
	kept := []string{}
	for _, account := range accounts {
		if account != "" && account != "S-1-5-18" && !slices.Contains(kept, account) {
			kept = append(kept, account)
		}
	}
	return kept
}

// state_group is a group a token holds, by its SID, with its attributes.
type state_group struct {
	identity   string
	attributes uint32
}

// The group attributes state_privileged reads, by their winnt.h names.
const (
	state_enabled = 0x00000004 // SE_GROUP_ENABLED
	state_denying = 0x00000010 // SE_GROUP_USE_FOR_DENY_ONLY
)

// state_privileged reports whether a token whose user is user and whose
// groups are groups acts as SYSTEM, or with the Administrators group enabled
// for granting access, as an elevated administrator's does: the lock's own
// entries for SYSTEM and Administrators then cover it. An administrator's
// process that runs without elevation holds the group for denying only.
func state_privileged(user string, groups []state_group) bool {
	if user == "S-1-5-18" {
		return true
	}
	for _, group := range groups {
		if group.identity == "S-1-5-32-544" && group.attributes&state_enabled != 0 && group.attributes&state_denying == 0 {
			return true
		}
	}
	return false
}

// state_granted is the accounts the lock names beside SYSTEM and
// Administrators (state_descriptor): service, the account the installed
// service is configured to run as, which an administrator's run must not lock
// out, and user, the account the server runs as, only when its token, holding
// groups, is not privileged (state_privileged). An elevated administrator's
// run then leaves no entry naming its own account, which a later start as the
// service would judge as another account's and refuse.
func state_granted(user string, groups []state_group, service string) []string {
	if state_privileged(user, groups) {
		user = ""
	}
	return state_accounts([]string{user, service})
}

// state_trusted reports whether identity, a SID, may own, or hold rights
// over, the configuration, a state directory, what it holds or a directory on
// the way to one: SYSTEM, the Administrators group, TrustedInstaller, or one
// of accounts, the account the server runs as and the one the installed
// service is configured to run as. OWNER RIGHTS and CREATOR OWNER stand in an
// entry for the object's owner and its creator, and no account holds them:
// OWNER RIGHTS only narrows what the owner, judged on its own, may do, and
// CREATOR OWNER grants nothing on the object that carries it. CREATOR GROUP
// becomes the creator's primary group on what is made beneath, which may be
// any group, so it is not trusted. Nothing is owned by no SID. A member of
// Administrators is not trusted as itself: an administrator's processes that
// run without elevation carry the same SID, and asking whether an account is
// a member can need a domain controller.
func state_trusted(identity string, accounts []string) bool {
	switch identity {
	case "":
		return false
	case "S-1-5-18", "S-1-5-32-544", state_installer, "S-1-3-4", "S-1-3-0":
		return true
	}
	return slices.Contains(accounts, identity)
}

// state_judge is who the rules trust, trusted; owner, the SID this server's
// token makes the owner of what it creates (TokenOwner), "" when unknown; and
// how a refusal names an account, name, which gives "" for a SID that does not
// resolve.
type state_judge struct {
	trusted func(string) bool
	owner   string
	name    func(string) string
}

// owns reports whether identity may own an object the rules judge: an account
// they trust, or the owner this server's token gives what it creates, so that
// the directories, the marker and the configuration the server makes are never
// refused by its own checks. That owner is trusted as an owner alone, never in
// an entry, and is not named on the lock's list: it is the running account,
// or under UAC elevation Administrators, unless a policy names another of the
// token's groups.
func (judge state_judge) owns(identity string) bool {
	return judge.trusted(identity) || identity != "" && identity == judge.owner
}

// state_descriptor is the protected DACL the Windows state directories carry:
// full control, inherited by every file and directory beneath, for SYSTEM, the
// Administrators group and accounts. PAI stops ProgramData's permissive entry
// (BUILTIN\Users: read and create) from flowing back in. OWNER RIGHTS is
// granted only the right to read the descriptor, which replaces the right to
// change it that an owner otherwise holds whatever the DACL says, so a local
// account that made the directory or a file in it keeps nothing over it.
// accounts are state_granted's: the one the installed service is configured to
// run as, and the account the server runs as unless SYSTEM's or
// Administrators' entry covers it. An owner then holds only what an entry
// grants, so a server run as an account the DACL left out would lock itself
// out of world.id and its certificates, and an administrator's run would lock
// out the service.
func state_descriptor(accounts []string) string {
	descriptor := "D:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;RC;;;OW)"
	for _, account := range state_accounts(accounts) {
		descriptor += "(A;OICI;FA;;;" + account + ")"
	}
	return descriptor
}

// state_refusal is why the server refuses path, an object on the way to or in
// a state directory, or the configuration, or nil when it may use it. key is
// the world.conf setting a directory comes from, and "" for anything else. A
// reparse point, a junction or link, would carry the server's opens wherever
// it points, and an owner trusted does not accept keeps rights over what it
// owns that the lock does not take away. owner is the SID and name its
// account, "" when the SID does not resolve. The refusal of an owner names
// the command that makes Administrators the owner instead.
func state_refusal(path string, key string, reparse bool, owner string, name string, trusted func(string) bool) error {
	if reparse && key != "" {
		return fmt.Errorf("refused: %s is a link or a junction; set %s in world.conf to the directory it leads to rather than linking to it", path, key)
	}
	if reparse {
		return fmt.Errorf("refused: %s is a link or a junction", path)
	}
	if trusted(owner) {
		return nil
	}
	return fmt.Errorf("refused: %s is owned by %s, not %s; remove it, or make Administrators its owner with: icacls \"%s\" /setowner *S-1-5-32-544", path, state_account(owner, name), state_trustees, path)
}

// state_examined is state_refusal for path, given object, what was read of
// it through a handle, and state_reparse for a reparse point.
func state_examined(path string, key string, object state_object, judge state_judge) error {
	if object.attributes&ini_reparse != 0 {
		return state_reparse(path, key, object)
	}
	name := ""
	if !judge.owns(object.owner) {
		name = judge.name(object.owner)
	}
	return state_refusal(path, key, false, object.owner, name, judge.owns)
}

// The reparse tags the rules read, by their winnt.h names.
const (
	state_junction  = 0xA0000003 // IO_REPARSE_TAG_MOUNT_POINT: a junction, or a folder a volume is mounted in
	state_surrogate = 0x20000000 // the bit IsReparseTagNameSurrogate reads: the point names another file or directory
)

// state_reparse is the refusal for path, a reparse point, given object, what
// was read of it; key is the world.conf setting the walk's path comes from,
// and "" for anything else. A junction or a link, a name surrogate, names the
// directory it leads to, which key can name instead. A folder a volume is
// mounted in leads to that volume's root, which no path the walk takes can
// name, since it starts from a drive's or a share's root: the volume needs a
// drive letter. Any other reparse point, such as deduplication's, compression's
// or a cloud file's, leads nowhere; on the way to a directory it is removed,
// and below one, or for a file, replaced with a copy, which holds the data a
// filter reads through it: deleting a file's reparse point can leave it
// without its data.
func state_reparse(path string, key string, object state_object) error {
	switch {
	case object.mounted && key != "":
		return fmt.Errorf("refused: %s is a folder another volume is mounted in, which the server does not follow; give that volume a drive letter and set %s in world.conf to a directory on it", path, key)
	case object.mounted:
		return fmt.Errorf("refused: %s is a folder another volume is mounted in, which the server does not follow; give that volume a drive letter and name the path through it", path)
	case object.tag&state_surrogate != 0:
		return state_refusal(path, key, true, "", "", nil)
	case key != "":
		return fmt.Errorf("refused: %s is a reparse point the server does not follow; remove the reparse point with: fsutil reparsepoint delete \"%s\"", path, path)
	}
	return fmt.Errorf("refused: %s is a reparse point the server does not follow; replace it with a copy, which holds the same data without one: copy it out of the directory, delete it and copy it back", path)
}

// state_mounted reports whether data, a reparse point's REPARSE_DATA_BUFFER
// as FSCTL_GET_REPARSE_POINT reads it, mounts a volume in a folder: a
// junction's whose substitute name is a volume's, \??\Volume{...}\, not a
// directory's. Its tag is at 0, and a junction's substitute name's offset and
// length, in bytes, at 8 and 10, the offset counted from 16, where the names
// start.
func state_mounted(data []byte) bool {
	if len(data) < 16 || binary.LittleEndian.Uint32(data[0:4]) != state_junction {
		return false
	}
	offset, length := int(binary.LittleEndian.Uint16(data[8:10])), int(binary.LittleEndian.Uint16(data[10:12]))
	if length%2 != 0 || 16+offset+length > len(data) {
		return false
	}
	units := make([]uint16, length/2)
	for index := range units {
		units[index] = binary.LittleEndian.Uint16(data[16+offset+2*index:])
	}
	return strings.HasPrefix(strings.ToLower(string(utf16.Decode(units))), `\??\volume{`)
}

// state_account is owner, a SID, and name, its account, as a refusal names
// them.
func state_account(owner string, name string) string {
	switch {
	case owner == "":
		return "no account"
	case name == "":
		return owner
	}
	return name + " (" + owner + ")"
}

// state_linked refuses path, an entry in a state directory at any depth, when
// it is a file with other names, hard links: every name shares the one access
// list, so the lock would change the access of a file elsewhere, and what the
// server writes there would land in it.
func state_linked(path string, attributes uint32, links uint32) error {
	if attributes&ini_directory == 0 && links > 1 {
		return fmt.Errorf("refused: %s has other names (hard links); remove it", path)
	}
	return nil
}

// state_entry is one entry of an access list, as state_decode reads it: the SID
// it names, "" when it is not read, its access mask, its flags and its kind.
type state_entry struct {
	identity string
	mask     uint32
	flags    uint8
	kind     uint8
}

// state_object is what is read of a file or directory through a handle to
// it: its attributes and its number of names. On a volume that keeps access
// lists, persistent, also its owner's SID, its access list's entries, whether
// it has no access list at all, null, and whether that list is protected from
// inheriting. Of a reparse point only its attributes are read, its tag, and
// for a junction whether it mounts a volume (state_mounted).
type state_object struct {
	attributes uint32
	links      uint32
	tag        uint32
	mounted    bool
	persistent bool
	owner      string
	entries    []state_entry
	null       bool
	protected  bool
}

// state_reference is what names an object on its volume, whatever it is
// called: the volume's serial number and the object's file id.
type state_reference struct {
	serial uint64
	number [16]byte
}

// The rights the rules test, by their winnt.h names.
const (
	state_write       = 0x00000002 // FILE_WRITE_DATA; FILE_ADD_FILE on a directory
	state_append      = 0x00000004 // FILE_APPEND_DATA; FILE_ADD_SUBDIRECTORY on a directory
	state_children    = 0x00000040 // FILE_DELETE_CHILD
	state_delete      = 0x00010000 // DELETE
	state_permissions = 0x00040000 // WRITE_DAC
	state_ownership   = 0x00080000 // WRITE_OWNER
)

// The entry flags the rules read.
const (
	state_beneath   = 0x08 // INHERIT_ONLY_ACE: applies only to what is made beneath, not to the object
	state_inherited = 0x10 // INHERITED_ACE
)

// state_generic is the file rights each generic right stands for, as Windows
// maps them for files: GENERIC_ALL to FILE_ALL_ACCESS, GENERIC_WRITE to
// FILE_GENERIC_WRITE, which holds none of DELETE, WRITE_DAC and WRITE_OWNER,
// GENERIC_READ to FILE_GENERIC_READ and GENERIC_EXECUTE to
// FILE_GENERIC_EXECUTE.
var state_generic = [][2]uint32{
	{0x10000000, 0x001F01FF},
	{0x40000000, 0x00120116},
	{0x80000000, 0x00120089},
	{0x20000000, 0x001200A0},
}

// state_mapped is mask with each generic right replaced by the file rights it
// stands for.
func state_mapped(mask uint32) uint32 {
	mapped := mask
	for _, pair := range state_generic {
		if mask&pair[0] != 0 {
			mapped = mapped&^pair[0] | pair[1]
		}
	}
	return mapped
}

// state_allows reports whether kind, an entry's type, grants: ACCESS_ALLOWED
// and its compound, object, callback and callback object forms. A denying
// entry never grants, and the access check passes over every other kind.
func state_allows(kind uint8) bool {
	switch kind {
	case 0x00, 0x04, 0x05, 0x09, 0x0B:
		return true
	}
	return false
}

// state_words names each right a refusal names, in the order it lists them.
var state_words = []struct {
	right uint32
	words string
}{
	{state_delete, "delete it"},
	{state_permissions, "change its permissions"},
	{state_ownership, "take ownership of it"},
	{state_write, "write to it"},
	{state_append, "append to it"},
	{state_children, "delete or rename what it holds"},
}

// state_described is rights in words, for a refusal.
func state_described(rights uint32) string {
	words := []string{}
	for _, word := range state_words {
		if rights&word.right != 0 {
			words = append(words, word.words)
		}
	}
	if len(words) < 2 {
		return strings.Join(words, "")
	}
	return strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
}

// state_holder is the account an entry naming identity grants to, for a
// refusal.
func state_holder(identity string, judge state_judge) string {
	if identity == "" {
		return "an account the server cannot read"
	}
	return state_account(identity, judge.name(identity))
}

// state_unlisted is the refusal for path when it has no access list at all,
// which Windows reads as granting every account everything.
func state_unlisted(path string) error {
	return fmt.Errorf("refused: %s has no access list, which lets every account do anything to it; give it one that grants only SYSTEM, Administrators and the accounts the server runs as", path)
}

// state_permission is the refusal for path, given object, what was read of
// it, when its access list lets an account judge does not trust hold any of
// rights over it, naming the account and what it may do; nil when none does.
// Only an entry that grants and applies to path itself counts: a denying entry
// never grants, and an inherit-only one applies only to what is made beneath.
// Generic rights count as the file rights they stand for.
func state_permission(path string, object state_object, rights uint32, judge state_judge) error {
	if object.null {
		return state_unlisted(path)
	}
	for _, entry := range object.entries {
		if !state_allows(entry.kind) || entry.flags&state_beneath != 0 {
			continue
		}
		held := state_mapped(entry.mask) & rights
		if held == 0 || judge.trusted(entry.identity) {
			continue
		}
		return fmt.Errorf("refused: %s lets %s %s; remove that entry from its permissions, or take that right away", path, state_holder(entry.identity, judge), state_described(held))
	}
	return nil
}

// state_secret is the refusal for path, a [tls] private key, given object,
// what was read of it, when an account judge does not trust may read it, an
// inherited entry, such as ProgramData's for Users, among them, or when its
// volume keeps no access lists and so lets every account read it; nil when
// none may. A denying entry never grants, and an inherit-only one applies only
// to what is made beneath; generic rights count as the file rights they
// stand for. The remedy is a copy: a file moved keeps the entries it has,
// inherited ones too, until its permissions are reset.
func state_secret(path string, object state_object, judge state_judge) error {
	remedy := "; copy it into the [world] data directory and delete the original, or move it there and then reset its permissions with: icacls \"<its new path>\" /reset"
	if !object.persistent || object.null {
		return fmt.Errorf("refused: %s holds the private key and every account may read it%s", path, remedy)
	}
	for _, entry := range object.entries {
		if !state_allows(entry.kind) || entry.flags&state_beneath != 0 || state_mapped(entry.mask)&state_reading == 0 || judge.trusted(entry.identity) {
			continue
		}
		return fmt.Errorf("refused: %s holds the private key and lets %s read it%s", path, state_holder(entry.identity, judge), remedy)
	}
	return nil
}

// state_step is the refusal for path, one object on the walk from a volume's
// root down to a state directory or the directory a configuration is in, or
// the configuration itself when file is true, given object, what was read of
// it, and above, what was read of parent, the directory holding it, nil for
// the root; nil when the walk may go on. key is the world.conf setting the
// walk's path comes from, for a refusal. A link or a junction anywhere on the
// way carries every open past it wherever it points, and only a directory can
// be on the way (state_reparse). On a volume that keeps access lists: an owner
// judge does not trust may give itself any right; an entry letting such an
// account delete path, change its permissions or take ownership of it, and for
// a configuration write to it, lets that account replace it or what it says;
// and one letting such an account delete or rename what parent holds lets it
// put a junction where path was. The root's own entries are passed over, since
// a volume's root cannot be deleted or renamed; it is judged as the parent of
// the first directory below it.
func state_step(path string, key string, object state_object, parent string, above *state_object, file bool, judge state_judge) error {
	rights := uint32(state_delete | state_permissions | state_ownership)
	if file {
		rights |= state_write | state_append
	}
	return state_judged(path, key, object, parent, above, file, rights, judge)
}

// state_judged is state_step, judging path's own entries for rights alone;
// state_walk asks none of a state directory locked before, whose own entries
// the lock replaces.
func state_judged(path string, key string, object state_object, parent string, above *state_object, file bool, rights uint32, judge state_judge) error {
	if object.attributes&ini_reparse != 0 {
		return state_reparse(path, key, object)
	}
	if !file && object.attributes&ini_directory == 0 {
		return fmt.Errorf("refused: %s is not a directory", path)
	}
	if !object.persistent {
		return nil
	}
	name := ""
	if !judge.owns(object.owner) {
		name = judge.name(object.owner)
	}
	if err := state_refusal(path, key, false, object.owner, name, judge.owns); err != nil {
		return err
	}
	if above == nil {
		return nil
	}
	if err := state_permission(path, object, rights, judge); err != nil {
		return err
	}
	return state_permission(parent, *above, state_children, judge)
}

// state_exposed is the rights over a file below a state directory that no
// account the rules do not trust may hold, through any entry: to write to it,
// append to it, delete it, or change its permissions or owner.
const state_exposed = state_write | state_append | state_delete | state_permissions | state_ownership

// state_explicit is the refusal for path, an object below a state directory
// whose access list the lock changes, given object, what was read of it: a
// reparse point (state_reparse), an owner judge does not trust, no access list
// at all, or an entry the object did not inherit granting such an account
// anything, inherit-only or not. The lock replaces only what is inherited, so
// such an entry would outlast it; so would every entry of an object whose list
// is protected from inheriting, which the lock passes by, even one marked as
// inherited. A file is refused too when any entry that applies to it,
// inherited or not, lets such an account write to it or take it away
// (state_exposed): a file moved in from elsewhere keeps the entries it
// inherited there until its list is made again, which a lock whose passing
// down did not reach it has not done. A copy made in the directory, or
// icacls's /reset, gives it what the lock passes down instead.
func state_explicit(path string, object state_object, judge state_judge) error {
	if object.attributes&ini_reparse != 0 {
		return state_reparse(path, "", object)
	}
	name := ""
	if !judge.owns(object.owner) {
		name = judge.name(object.owner)
	}
	if err := state_refusal(path, "", false, object.owner, name, judge.owns); err != nil {
		return err
	}
	if object.null {
		return state_unlisted(path)
	}
	for _, entry := range object.entries {
		if !state_allows(entry.kind) || entry.flags&state_inherited != 0 && !object.protected || entry.mask == 0 || judge.trusted(entry.identity) {
			continue
		}
		return fmt.Errorf("refused: %s gives %s rights of its own, which the lock would leave in place; remove that entry from its permissions", path, state_holder(entry.identity, judge))
	}
	if object.attributes&ini_directory != 0 {
		return nil
	}
	for _, entry := range object.entries {
		if !state_allows(entry.kind) || entry.flags&state_beneath != 0 {
			continue
		}
		held := state_mapped(entry.mask) & state_exposed
		if held == 0 || judge.trusted(entry.identity) {
			continue
		}
		return fmt.Errorf("refused: %s lets %s %s; replace it with a copy of itself made in the directory, or reset its permissions with: icacls \"%s\" /reset", path, state_holder(entry.identity, judge), state_described(held), path)
	}
	return nil
}

// state_locked reports whether current, what was read of a state directory,
// already carries target, the access list the lock applies: protected, with
// the same entries in the same order.
func state_locked(current state_object, target state_object) bool {
	return current.protected && !current.null && slices.Equal(current.entries, target.entries)
}

// state_decode reads data, one entry of an access list as Windows lays it
// out: its kind, flags and access mask, and the SID it names, left "" for a
// compound entry and for one whose SID does not read. valid is false when data
// is too short to hold the header and the mask.
func state_decode(data []byte) (state_entry, bool) {
	if len(data) < 8 {
		return state_entry{}, false
	}
	entry := state_entry{kind: data[0], flags: data[1], mask: binary.LittleEndian.Uint32(data[4:8])}
	start := 8
	switch entry.kind {
	case 0x04: // compound: two SIDs, behind a type of their own
		return entry, true
	case 0x05, 0x06, 0x07, 0x08, 0x0B, 0x0C, 0x0F, 0x10: // object kinds: flags, then each GUID they say is there
		if len(data) < 12 {
			return entry, true
		}
		present := binary.LittleEndian.Uint32(data[8:12])
		start = 12
		if present&1 != 0 {
			start += 16
		}
		if present&2 != 0 {
			start += 16
		}
	}
	if start < len(data) {
		entry.identity, _ = state_identifier(data[start:])
	}
	return entry, true
}

// state_identifier is data, a SID as Windows lays it out, in the form
// ConvertSidToStringSid writes; false when data does not hold one.
func state_identifier(data []byte) (string, bool) {
	if len(data) < 8 || data[0] != 1 || data[1] > 15 {
		return "", false
	}
	count := int(data[1])
	if len(data) < 8+4*count {
		return "", false
	}
	var authority uint64
	for _, octet := range data[2:8] {
		authority = authority<<8 | uint64(octet)
	}
	text := "S-1-"
	if authority < 1<<32 {
		text += strconv.FormatUint(authority, 10)
	} else {
		text += fmt.Sprintf("0x%012X", authority)
	}
	for index := 0; index < count; index++ {
		text += "-" + strconv.FormatUint(uint64(binary.LittleEndian.Uint32(data[8+4*index:])), 10)
	}
	return text, true
}

// state_listed is an entry of a directory as its listing gives it: its name
// and its attributes.
type state_listed struct {
	name       string
	attributes uint32
}

// state_listing reads data, the FILE_FULL_DIR_INFO entries
// GetFileInformationByHandleEx wrote, into each one's name and attributes,
// leaving out "." and "..". valid is false when an entry runs past data.
func state_listing(data []byte) ([]state_listed, bool) {
	listed := []state_listed{}
	for offset := 0; ; {
		if offset+68 > len(data) {
			return nil, false
		}
		entry := data[offset:]
		next := int(binary.LittleEndian.Uint32(entry[0:4]))
		attributes := binary.LittleEndian.Uint32(entry[56:60])
		length := int(binary.LittleEndian.Uint32(entry[60:64]))
		if length%2 != 0 || 68+length > len(entry) || (next != 0 && next < 68+length) {
			return nil, false
		}
		units := make([]uint16, length/2)
		for index := range units {
			units[index] = binary.LittleEndian.Uint16(entry[68+2*index:])
		}
		if name := string(utf16.Decode(units)); name != "." && name != ".." {
			listed = append(listed, state_listed{name: name, attributes: attributes})
		}
		if next == 0 {
			return listed, true
		}
		offset += next
	}
}

// state_long is path, an absolute Windows path, in the form that opens it as
// spelled, without Win32's normalisation: \\?\C:\... on a drive and
// \\?\UNC\server\share\... on a share. A path in that form already is kept.
func state_long(path string) (string, error) {
	switch {
	case strings.HasPrefix(path, `\\?\`):
		return path, nil
	case strings.HasPrefix(path, `\\.\`):
		// a device, not a file
	case strings.HasPrefix(path, `\\`):
		return `\\?\UNC\` + path[2:], nil
	case len(path) >= 3 && state_letter(path[0]) && path[1] == ':' && path[2] == '\\':
		return `\\?\` + path, nil
	}
	return "", fmt.Errorf("refused: %s is not an absolute path on a drive or a network share", path)
}

// state_shown is path, in its \\?\ form or not, as a refusal shows it:
// without the prefix.
func state_shown(path string) string {
	if rest, found := strings.CutPrefix(path, `\\?\`); found {
		if len(rest) >= 4 && strings.EqualFold(rest[:4], `UNC\`) {
			return `\\` + rest[4:]
		}
		return rest
	}
	return path
}

// state_letter reports whether character is a drive letter.
func state_letter(character byte) bool {
	return (character >= 'A' && character <= 'Z') || (character >= 'a' && character <= 'z')
}

// state_split is path, an absolute Windows path, as its volume's root, C:\ on
// a drive and \\server\share\ on a share, and the name of each directory or
// file below it, in order.
func state_split(path string) (string, []string, error) {
	long, err := state_long(path)
	if err != nil {
		return "", nil, err
	}
	rest := strings.TrimPrefix(long, `\\?\`)
	root := ""
	if len(rest) >= 4 && strings.EqualFold(rest[:4], `UNC\`) {
		parts := strings.SplitN(rest[4:], `\`, 3)
		if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
			return "", nil, fmt.Errorf("refused: %s names no share", path)
		}
		root = `\\` + parts[0] + `\` + parts[1] + `\`
		rest = ""
		if len(parts) == 3 {
			rest = parts[2]
		}
	} else {
		volume, tail, _ := strings.Cut(rest, `\`)
		if len(volume) != 2 || !state_letter(volume[0]) || volume[1] != ':' {
			return "", nil, fmt.Errorf("refused: %s is not an absolute path on a drive or a network share", path)
		}
		root = volume + `\`
		rest = tail
	}
	names := []string{}
	for _, name := range strings.Split(rest, `\`) {
		switch name {
		case "":
			continue
		case ".", "..":
			return "", nil, fmt.Errorf("refused: %s names . or ..", path)
		}
		names = append(names, name)
	}
	return root, names, nil
}

// state_spelling refuses path when a name in it ends in a dot or a space:
// Win32 drops those as it opens a path, so what the server checks by the
// name's exact spelling would not be what other opens of the path reach. In
// a \\?\ path, which Win32 does not normalise, . and .. are refused too.
func state_spelling(path string) error {
	long := strings.HasPrefix(path, `\\?\`)
	separator := func(character rune) bool { return character == '\\' || (!long && character == '/') }
	for _, name := range strings.FieldsFunc(path, separator) {
		if name == "." || name == ".." {
			if long {
				return fmt.Errorf("refused: %s names . or ..", path)
			}
			continue
		}
		if strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
			return fmt.Errorf("refused: %s has a name ending in a dot or a space, which Windows drops as it opens the path; rename it", path)
		}
	}
	return nil
}

// state_components is each directory on the way to path, a Windows path, below
// its volume's root, and path itself: what a link anywhere on it could send
// elsewhere. It splits on backslashes itself, so it reads a Windows path the
// same on every platform.
func state_components(path string) []string {
	parts := strings.Split(strings.TrimRight(path, `\`), `\`)
	components := []string{}
	for index := 1; index < len(parts); index++ {
		if parts[index] != "" {
			components = append(components, strings.Join(parts[:index+1], `\`))
		}
	}
	return components
}

// state_same reports whether final, the \\?\ path Windows names an open file
// by, is path, the one it was opened by, in either form: different when
// something on the way sent the open elsewhere. Windows compares names
// without case.
func state_same(final string, path string) bool {
	long, err := state_long(path)
	return err == nil && strings.EqualFold(final, long)
}

// state_persistent is FILE_PERSISTENT_ACLS, the volume flag saying the file
// system keeps access lists: FAT and exFAT do not.
const state_persistent = 0x00000008

// state_lockable reports whether a volume whose flags are flags can hold the
// state directories' lock: one without persistent access lists has nothing to
// lock and no owners to check.
func state_lockable(flags uint32) bool {
	return flags&state_persistent != 0
}

// state_principal reads the account a Windows service is configured to run
// as, its start name: identity is the SID of a well-known account
// LookupAccountName may not take by the name the service manager stores, and
// otherwise account is the name to look up. No name, and LocalSystem, are
// SYSTEM; NT AUTHORITY's LocalService and NetworkService are stored without
// the space their account names carry. .\ names a local account, which
// LookupAccountName knows by computer, the machine's name. NT SERVICE\, the
// service's own virtual account, a domain account and a managed service
// account are looked up as they are.
func state_principal(name string, computer string) (identity string, account string) {
	switch strings.ToLower(name) {
	case "", "localsystem", `nt authority\system`:
		return "S-1-5-18", ""
	case `nt authority\localservice`, `nt authority\local service`:
		return "S-1-5-19", ""
	case `nt authority\networkservice`, `nt authority\network service`:
		return "S-1-5-20", ""
	}
	if rest, found := strings.CutPrefix(name, `.\`); found && computer != "" {
		return "", computer + `\` + rest
	}
	return "", name
}

// The access the walks, the lock and the replacement ask for what they open,
// by their winnt.h names. Windows adds the right to read attributes, and to
// wait on the handle, to each.
const (
	state_control = 0x00020000 // READ_CONTROL
	state_reading = 0x00000001 // FILE_READ_DATA; FILE_LIST_DIRECTORY on a directory
)

// state_marker is the empty file the server keeps at a state directory's top
// level, so the directory is never empty: an account that held a handle to an
// empty directory from before the lock could make it a mount point, and one
// that holds anything cannot be made one. The server never removes it, and
// nothing that reads the directory looks at it.
const state_marker = ".keep"

// state_suffix ends the name an entry at a state directory's top level is
// given while the replacement that follows a first lock makes it new
// (state_replace): a name the server never gives anything else.
const state_suffix = "~replaced"

// state_files is what the walks, the lock and the replacement do to the file
// system, each through a handle to what it acts on, never by a name built from
// a volume's root: on Windows the system's own handles (state_system), and in
// the tests a tree held in memory. node is a handle; name, one component
// (state_name), is opened, made or created relative to parent, the handle of a
// directory, as itself, a link there opened rather than followed. A call given
// path names it in its errors; the others' errors are named by the caller.
type state_files interface {
	// root opens path, a volume's root, as itself by its \\?\ name.
	root(path string) (uintptr, error)
	// final is the \\?\ name Windows gives what node, path, has open.
	final(node uintptr, path string) (string, error)
	// volume reports whether the volume of node, path, keeps access lists.
	volume(node uintptr, path string) (bool, error)
	// open opens name relative to parent with access.
	open(parent uintptr, name string, access uint32) (uintptr, error)
	// make makes name, a directory, relative to parent, and opens it with
	// access; fs.ErrExist when anything is there.
	make(parent uintptr, name string, access uint32) (uintptr, error)
	// create creates name, an empty file, relative to parent, open for
	// writing, or opens the one there when reuse is true; fs.ErrExist when
	// anything is there and reuse is false.
	create(parent uintptr, name string, reuse bool) (uintptr, error)
	// read reads what node, path, has open, as state_read does.
	read(node uintptr, path string, persistent bool) (state_object, error)
	// reference is what names what node, path, has open on its volume,
	// whatever it is called.
	reference(node uintptr, path string) (state_reference, error)
	// list lists what node, path, a directory, holds.
	list(node uintptr, path string) ([]state_listed, error)
	// rename renames node, open with DELETE, to name in the directory parent
	// has open, never over anything there: name is looked up through parent's
	// handle, whatever the process's current directory.
	rename(node uintptr, parent uintptr, name string) error
	// remove deletes node, open with DELETE, as itself: its name is gone once
	// node is closed.
	remove(node uintptr) error
	// copy writes from's contents to to, gives to from's times and
	// attributes, and flushes it.
	copy(from uintptr, to uintptr) error
	// target is what the access list descriptor, in SDDL, reads as.
	target(descriptor string) (state_object, error)
	// lock puts descriptor's access list on node, which passes it down to
	// everything node holds.
	lock(node uintptr, descriptor string) error
	// held reports whether err says another process keeps what was opened,
	// made, renamed, copied or deleted from it: holds it open, locks part of
	// it, has it mapped, or is deleting it, or that access to it was refused.
	held(err error) bool
	// close closes node.
	close(node uintptr)
}

// state_name refuses name unless it is a single name a handle-relative open
// can take: not empty, not . or .., and holding no separator, no colon, which
// would name a stream of a file, and no NUL.
func state_name(name string) error {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "\\/:\x00") {
		return fmt.Errorf("refused: %q is not a single name", name)
	}
	return nil
}

// state_join is name in directory, a Windows path, as a refusal names it.
func state_join(directory string, name string) string {
	return strings.TrimSuffix(directory, `\`) + `\` + name
}

// state_parent is path, an absolute Windows path, as the directory it is in
// and its last name.
func state_parent(path string) (string, string, error) {
	root, names, err := state_split(path)
	if err != nil {
		return "", "", err
	}
	if len(names) == 0 {
		return "", "", fmt.Errorf("refused: %s names no file", path)
	}
	return root + strings.Join(names[:len(names)-1], `\`), names[len(names)-1], nil
}

// state_rooted opens root, a volume's root, through files, and returns its
// handle, the root it is and names, the names below it on the way. When the
// name Windows gives what it opened is not a volume's root but a directory
// below one - a drive SUBST made, or a letter mapped to a folder on a share -
// it starts again from that directory's own volume, with the directories down
// to it put before names, so that each of them is judged as the walk judges
// every directory, and only a volume's or a share's own root is passed over as
// a root.
func state_rooted(files state_files, root string, names []string) (uintptr, string, []string, error) {
	for range 2 {
		handle, err := files.root(root)
		if err != nil {
			return 0, "", nil, err
		}
		final, err := files.final(handle, root)
		if err == nil {
			volume, below, failure := state_split(final)
			if failure == nil && len(below) == 0 {
				return handle, volume, names, nil
			}
			root, names, err = volume, append(below, names...), failure
		}
		files.close(handle)
		if err != nil {
			return 0, "", nil, err
		}
	}
	return 0, "", nil, fmt.Errorf("refused: %s does not lead to a volume's root", root)
}

// state_walk walks path, an absolute Windows path to a state directory or the
// directory a configuration is in, from its volume's root down through handles
// alone, before anything opens it by name: the root is opened by its \\?\ name
// (state_rooted), and each directory below it relative to the handle of the one
// above, as itself, read through its own handle and judged by state_step, the
// root as the parent of the first. When create is true a missing directory is
// made relative to the handle of the one above, which passed; that one is then
// read through its handle and judged again, and the new one judged like the
// rest: it inherits what its parent passes down, and is refused when that lets
// another account replace it. A directory's handle is closed only once the one
// below it has passed. A missing directory is otherwise fs.ErrNotExist. A state
// directory is never a volume's root, which the lock would close to every other
// account. key is the world.conf setting path comes from, for a refusal.
// locking is true when path is a state directory the caller is about to lock:
// when its list is protected from inheriting and not null, as one a lock or an
// administrator has set is, entries letting another account delete it,
// change its permissions or take ownership of it are not refused, since the
// lock replaces them, and state_confirm, once the lock is on, shows the path
// still leads to it. Its owner, what it is and the directory above are judged
// as ever, and a list that still inherits is refused as before. It returns the
// handle of path itself, opened with access, which the caller closes, and
// what was read of it, persistent false when its volume keeps no access lists
// and only links were judged.
func state_walk(files state_files, path string, key string, create bool, locking bool, access uint32, judge state_judge) (uintptr, state_object, error) {
	if err := state_spelling(path); err != nil {
		return 0, state_object{}, err
	}
	root, names, err := state_split(path)
	if err != nil {
		return 0, state_object{}, err
	}
	handle, root, names, err := state_rooted(files, root, names)
	if err != nil {
		return 0, state_object{}, err
	}
	if create && len(names) == 0 {
		files.close(handle)
		return 0, state_object{}, fmt.Errorf("refused: %s is a volume's root; set %s in world.conf to a directory below it", root, key)
	}
	persistent, err := files.volume(handle, root)
	above := state_object{}
	if err == nil {
		above, err = files.read(handle, root, persistent)
	}
	if err == nil {
		err = state_step(root, key, above, "", nil, false, judge)
	}
	if err != nil {
		files.close(handle)
		return 0, state_object{}, err
	}
	parent, upper, grand := root, "", (*state_object)(nil)
	for index, name := range names {
		current := state_join(parent, name)
		wanted := uint32(state_control)
		if index == len(names)-1 {
			wanted = access
		}
		node, made, err := state_level(files, handle, name, wanted, create)
		if err != nil {
			files.close(handle)
			return 0, state_object{}, fmt.Errorf("open %s: %w", current, err)
		}
		if made {
			again, err := files.read(handle, parent, persistent)
			if err == nil {
				err = state_step(parent, key, again, upper, grand, false, judge)
			}
			if err != nil {
				files.close(node)
				files.close(handle)
				return 0, state_object{}, err
			}
			above = again
		}
		object, err := files.read(node, current, persistent)
		relocked := locking && index == len(names)-1 && object.persistent && object.protected && !object.null
		if err == nil && relocked {
			err = state_judged(current, key, object, parent, &above, false, 0, judge)
		} else if err == nil {
			err = state_step(current, key, object, parent, &above, false, judge)
		}
		files.close(handle)
		if err != nil {
			files.close(node)
			return 0, state_object{}, err
		}
		kept := above
		grand, upper = &kept, parent
		handle, parent, above = node, current, object
	}
	return handle, above, nil
}

// state_level opens name relative to parent with access, first making it, a
// directory, when create is true and it is missing; made reports whether it
// did. One made meanwhile is opened as found.
func state_level(files state_files, parent uintptr, name string, access uint32, create bool) (uintptr, bool, error) {
	node, err := files.open(parent, name, access)
	if !create || !errors.Is(err, fs.ErrNotExist) {
		return node, false, err
	}
	node, err = files.make(parent, name, access)
	if errors.Is(err, fs.ErrExist) {
		node, err = files.open(parent, name, access)
		return node, false, err
	}
	return node, err == nil, err
}

// state_check refuses directory, a state directory open as top, when it or an
// entry at its top level is one state_examined refuses, or a file there with
// other names (state_linked); key is the world.conf setting the directory
// comes from, for the refusal. The entries are listed through top and each
// opened relative to it, as itself. The lock replaces only inherited entries,
// so once it is on no account it leaves out can add anything to the
// directory, but what was planted before it keeps whatever entries its maker
// gave it, below the top level too: state_tree looks there whenever the lock
// changes the directory's access list.
func state_check(files state_files, top uintptr, directory string, key string, judge state_judge) error {
	object, err := files.read(top, directory, true)
	if err != nil {
		return err
	}
	if err := state_examined(directory, key, object, judge); err != nil {
		return err
	}
	listed, err := files.list(top, directory)
	if err != nil {
		return err
	}
	for _, entry := range listed {
		path := state_join(directory, entry.name)
		node, err := files.open(top, entry.name, state_control)
		if errors.Is(err, fs.ErrNotExist) {
			continue // removed since it was listed
		} else if err != nil {
			return state_hold(files, path, "open", err)
		}
		object, err := files.read(node, path, true)
		files.close(node)
		if err == nil {
			err = state_examined(path, "", object, judge)
		}
		if err == nil {
			err = state_linked(path, object.attributes, object.links)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// state_tree refuses anything below path, a directory open as node, that
// state_explicit or state_linked refuses: the lock replaces what a state
// directory and everything below it inherit, and nothing else, so what another
// account planted before it, the entries it gave what it planted, and a file
// with other names, would outlast it. Each entry is listed through its
// directory's handle and opened relative to it, as itself, never through a
// link.
func state_tree(files state_files, node uintptr, path string, judge state_judge) error {
	listed, err := files.list(node, path)
	if err != nil {
		return err
	}
	for _, entry := range listed {
		if err := state_branch(files, node, path, entry, judge); err != nil {
			return err
		}
	}
	return nil
}

// state_branch applies state_tree's refusals to entry, as parent, directory,
// listed it, and to everything below it.
func state_branch(files state_files, parent uintptr, directory string, entry state_listed, judge state_judge) error {
	path := state_join(directory, entry.name)
	access := uint32(state_control)
	listing := entry.attributes&ini_directory != 0 && entry.attributes&ini_reparse == 0
	if listing {
		access |= state_reading
	}
	node, err := files.open(parent, entry.name, access)
	if errors.Is(err, fs.ErrNotExist) {
		return nil // removed since it was listed
	} else if err != nil {
		return state_hold(files, path, "open", err)
	}
	defer files.close(node)
	object, err := files.read(node, path, true)
	if err != nil {
		return err
	}
	if err := state_explicit(path, object, judge); err != nil {
		return err
	}
	if err := state_linked(path, object.attributes, object.links); err != nil {
		return err
	}
	if object.attributes&ini_directory == 0 {
		return nil
	}
	if !listing {
		return fmt.Errorf("refused: %s changed while it was examined", path)
	}
	return state_tree(files, node, path, judge)
}

// state_null is the NULL SID, a group no token holds, which state_unfinished's
// marking entry names.
const state_null = "S-1-0-0"

// state_unfinished is the access list a lock that changes a state directory's
// list puts on until its work is done: state_descriptor's, with an entry
// before the rest denying the NULL SID everything. No token holds that SID, so
// it denies nothing, and no lock names it, so nothing can merge it into
// another entry; it applies to the directory alone, so nothing below inherits
// it. A start that finds it (state_marked) was interrupted, or refused, part
// way through the lock: passing the list down, judging the tree, or making
// what it holds new; it does all of it again before the lock's own list goes
// on.
func state_unfinished(accounts []string) string {
	return "D:PAI(D;;FA;;;" + state_null + ")" + strings.TrimPrefix(state_descriptor(accounts), "D:PAI")
}

// state_marked reports whether object, what was read of a state directory,
// carries state_unfinished's marking entry: one of its own naming the NULL
// SID, whichever accounts the rest of its list names.
func state_marked(object state_object) bool {
	for _, entry := range object.entries {
		if entry.identity == state_null && entry.flags&state_inherited == 0 {
			return true
		}
	}
	return false
}

// state_first reports whether locking object, what was read of a state
// directory just before the lock, is a first lock, after which what the
// directory holds is made new (state_replace): its list still inherits from
// the directory above, as a directory never locked does, so any account that
// one lets in, ProgramData's Users among them, could hold a handle to anything
// below it; it has no list at all, which lets every account in; or an earlier
// lock left it unfinished (state_marked). Any other list was put on by a lock
// or by an administrator, and only an administrator or SYSTEM can change a
// list the lock has protected, so changing it to the lock's is a re-lock,
// which replaces nothing.
func state_first(object state_object) bool {
	return !object.protected || object.null || state_marked(object)
}

// state_secure locks directory, a state directory open as top, to
// state_descriptor for accounts, and through inheritance what it holds,
// through top, the handle the walk judged, so the lock lands on the object
// checked and never on what a junction made since leads to. A directory that
// carries the lock's list already is not locked again: its top level is
// checked (state_check), its marker made (state_keep), and what an interrupted
// replacement left finished (state_finish). Any other list is replaced, the
// lock going on first and the judging after it, so that a refusal leaves the
// directory locked and no other account can plant anything more while the
// operator puts right what was refused: state_unfinished's list goes on, the
// marker is made, so the directory is never empty, and the top read again; the
// tree is judged (state_tree), which loses nothing by coming after the lock,
// since the lock changes neither owners nor an object's own entries; what an
// interrupted replacement left is finished, and on a first lock
// (state_first), which leaves any handle another account opened below the
// directory before it, everything below the top made new (state_replace); the
// tree is judged again, and the lock's own list put on. Any failure, a
// refusal among them, leaves state_unfinished's list on, so the next start
// does it all again. The MSI cannot lock: it is built with wixl, which
// rejects both <Permission> and <PermissionEx>.
func state_secure(files state_files, top uintptr, directory string, key string, accounts []string, judge state_judge) error {
	current, err := files.read(top, directory, true)
	if err != nil {
		return err
	}
	if err := state_examined(directory, key, current, judge); err != nil {
		return err
	}
	locked := state_descriptor(accounts)
	target, err := files.target(locked)
	if err != nil {
		return err
	}
	// The lock's list never carries the marker, so a list that is it is not
	// unfinished.
	if state_locked(current, target) {
		if err := state_check(files, top, directory, key, judge); err != nil {
			return err
		}
		if err := state_keep(files, top, directory); err != nil {
			return err
		}
		return state_finish(files, top, directory, judge)
	}
	first := state_first(current)
	// The unfinished list goes on before the tree is judged, and so before a
	// file with other names is refused (state_linked): its passing down
	// reaches a hard link planted below, and replaces what the file elsewhere
	// inherits with the lock's entries, which grant only SYSTEM,
	// Administrators and the server's accounts. Planting the link needs the
	// right to change that file's attributes, and the change gives no other
	// account anything; judging first would leave the directory open while
	// a refusal is put right, for a local account to plant more.
	if err := files.lock(top, state_unfinished(accounts)); err != nil {
		return fmt.Errorf("set the permissions of %s: %w", directory, err)
	}
	if err := state_keep(files, top, directory); err != nil {
		return err
	}
	if err := state_check(files, top, directory, key, judge); err != nil {
		return err
	}
	if err := state_tree(files, top, directory, judge); err != nil {
		return err
	}
	if err := state_finish(files, top, directory, judge); err != nil {
		return err
	}
	if first {
		if err := state_replace(files, top, directory, judge); err != nil {
			return err
		}
	}
	if err := state_tree(files, top, directory, judge); err != nil {
		return err
	}
	if err := files.lock(top, locked); err != nil {
		return fmt.Errorf("set the permissions of %s: %w", directory, err)
	}
	return nil
}

// state_keep makes the marker in directory, open as top, unless it is there:
// the directories the installer makes, and one made since, are empty.
func state_keep(files state_files, top uintptr, directory string) error {
	node, err := files.create(top, state_marker, true)
	if err != nil {
		return fmt.Errorf("create %s: %w", state_join(directory, state_marker), err)
	}
	files.close(node)
	return nil
}

// state_original is the name the replacement renamed name from, found false
// when name is not one it gives: one that is state_suffix alone renames
// nothing, and is replaced as any other entry is.
func state_original(name string) (string, bool) {
	original, found := strings.CutSuffix(name, state_suffix)
	return original, found && original != ""
}

// state_finish finishes, at every start once the lock is on, the replacement
// of each entry at the top level of directory, open as top, that an
// interrupted start left under its name and state_suffix (state_leftover).
// Only the top level is renamed, so only it is looked at.
func state_finish(files state_files, top uintptr, directory string, judge state_judge) error {
	listed, err := files.list(top, directory)
	if err != nil {
		return err
	}
	for _, entry := range listed {
		if name, found := state_original(entry.name); found {
			if err := state_leftover(files, top, directory, name, judge); err != nil {
				return err
			}
		}
	}
	return nil
}

// state_replace makes new everything below directory, open as top, once a
// first lock is on: each entry of the top is renamed, through its own handle,
// to its name and state_suffix, and then carried back under its own name as
// new objects (state_leftover), so that a handle another account opened to it
// before the lock never reaches what the server writes there later. A start
// interrupted part way through leaves each entry under one name or the other.
// The marker is left as it is: the server never reads or writes it.
func state_replace(files state_files, top uintptr, directory string, judge state_judge) error {
	listed, err := files.list(top, directory)
	if err != nil {
		return err
	}
	for _, entry := range listed {
		if _, found := state_original(entry.name); found || entry.name == state_marker {
			continue // carried by state_finish just before, or the marker
		}
		path := state_join(directory, entry.name)
		node, err := files.open(top, entry.name, state_control|state_delete)
		if errors.Is(err, fs.ErrNotExist) {
			continue // removed since it was listed
		} else if err != nil {
			return state_hold(files, path, "open", err)
		}
		err = files.rename(node, top, entry.name+state_suffix)
		files.close(node)
		if err != nil {
			return state_hold(files, path, "rename", err)
		}
		if err := state_leftover(files, top, directory, entry.name, judge); err != nil {
			return err
		}
	}
	return nil
}

// state_leftover carries name and state_suffix, an entry at the top level of
// directory, open as top, back under name as new objects (state_carry), and
// deletes it.
func state_leftover(files state_files, top uintptr, directory string, name string, judge state_judge) error {
	path := state_join(directory, name+state_suffix)
	node, err := files.open(top, name+state_suffix, state_control|state_reading|state_delete)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return state_hold(files, path, "open", err)
	}
	defer files.close(node)
	return state_carry(files, node, path, top, directory, name, judge)
}

// state_carry carries node, open as path, into fresh, the directory open as
// within, as name, and then deletes node, never following a link. A file is
// copied into a file created there, after deleting a copy found there, which a
// start interrupted before it deleted node left not known to be whole; a
// directory is made there, or the one an interrupted start made kept, and what
// node holds carried into it in turn. What node is is judged by state_explicit
// and state_linked before anything is copied, so nothing planted since the
// tree was judged is given a new object the server trusts. A reparse point can
// only have been made since the tree was judged, through a handle opened
// before the lock: one to an empty directory can make it a junction or a link,
// which is deleted as itself, never followed, and an empty directory made in
// its place. Any other reparse point, on a file or a directory holding
// anything, or with a tag that names nothing (state_reparse), holds data a
// filter reads, which deleting it would lose: it is refused. Anything another
// process keeps from the server stops the start (state_hold), and nothing is
// passed over.
func state_carry(files state_files, node uintptr, path string, fresh uintptr, within string, name string, judge state_judge) error {
	object, err := files.read(node, path, true)
	if err != nil {
		return err
	}
	destination := state_join(within, name)
	if object.attributes&ini_reparse != 0 {
		if object.attributes&ini_directory == 0 || object.tag&state_surrogate == 0 {
			return state_reparse(path, "", object)
		}
		listed, err := files.list(node, path)
		if err != nil {
			return err
		}
		if len(listed) > 0 {
			return state_reparse(path, "", object)
		}
		if err := files.remove(node); err != nil {
			return state_hold(files, path, "delete", err)
		}
		made, err := state_fresh(files, fresh, within, name, judge)
		if err != nil {
			return err
		}
		files.close(made)
		return nil
	}
	if err := state_explicit(path, object, judge); err != nil {
		return err
	}
	if err := state_linked(path, object.attributes, object.links); err != nil {
		return err
	}
	if object.attributes&ini_directory != 0 {
		made, err := state_fresh(files, fresh, within, name, judge)
		if err != nil {
			return err
		}
		defer files.close(made)
		listed, err := files.list(node, path)
		if err != nil {
			return err
		}
		for _, entry := range listed {
			inner := state_join(path, entry.name)
			child, err := files.open(node, entry.name, state_control|state_reading|state_delete)
			if errors.Is(err, fs.ErrNotExist) {
				continue // removed since it was listed
			} else if err != nil {
				return state_hold(files, inner, "open", err)
			}
			err = state_carry(files, child, inner, made, destination, entry.name, judge)
			files.close(child)
			if err != nil {
				return err
			}
		}
		if err := files.remove(node); err != nil {
			return state_hold(files, path, "delete", err)
		}
		return nil
	}
	earlier, err := files.open(fresh, name, state_control|state_delete)
	if err == nil {
		err = files.remove(earlier)
		files.close(earlier)
		if err != nil {
			return state_hold(files, destination, "delete", err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return state_hold(files, destination, "open", err)
	}
	copied, err := files.create(fresh, name, false)
	if err != nil {
		return state_hold(files, destination, "create", err)
	}
	err = files.copy(node, copied)
	files.close(copied)
	if err != nil {
		return state_hold(files, path, "copy", err)
	}
	if err := files.remove(node); err != nil {
		return state_hold(files, path, "delete", err)
	}
	return nil
}

// state_fresh opens name, a directory in fresh, the directory open as within,
// as itself, and makes it when it is missing. One an interrupted start made is
// kept once state_explicit accepts it; anything else there, a link or a file,
// is deleted as itself and a directory made in its place.
func state_fresh(files state_files, fresh uintptr, within string, name string, judge state_judge) (uintptr, error) {
	path := state_join(within, name)
	node, err := files.open(fresh, name, state_control|state_reading|state_delete)
	if err == nil {
		object, failure := files.read(node, path, true)
		if failure == nil && object.attributes&ini_directory != 0 && object.attributes&ini_reparse == 0 {
			if failure = state_explicit(path, object, judge); failure == nil {
				return node, nil
			}
		}
		if failure == nil {
			if failure = files.remove(node); failure != nil {
				failure = state_hold(files, path, "delete", failure)
			}
		}
		files.close(node)
		if failure != nil {
			return 0, failure
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return 0, state_hold(files, path, "open", err)
	}
	node, err = files.make(fresh, name, state_control|state_reading)
	if err != nil {
		return 0, state_hold(files, path, "create", err)
	}
	return node, nil
}

// state_hold is err, met doing, opening, renaming, creating, copying or
// deleting, path below a state directory, as the refusal it is when another
// process keeps path from the server (held), which restarting the computer
// ends: it holds it open or part of it locked, has it mapped into memory, or
// is deleting it, a name that goes only once the last handle to it closes.
func state_hold(files state_files, path string, doing string, err error) error {
	if files.held(err) {
		return fmt.Errorf("refused: %s is held open by another process; restart the computer, then start Mochi World", path)
	}
	return fmt.Errorf("%s %s: %w", doing, path, err)
}

// state_ready readies directory, an absolute Windows path to a state
// directory, through files: it is walked to from its volume's root and made
// where missing (state_walk), then locked and checked (state_secure), all
// through the handle the walk opened, and walked to again (state_confirm).
// key is the world.conf setting it comes from, for a refusal. persistent is
// false when its volume keeps no access lists, and it has nothing to lock.
func state_ready(files state_files, directory string, key string, accounts []string, judge state_judge) (bool, error) {
	top, object, err := state_walk(files, directory, key, true, true, state_control|state_reading|state_permissions, judge)
	if err != nil {
		return false, err
	}
	defer files.close(top)
	if !object.persistent {
		return false, nil
	}
	if err := state_secure(files, top, directory, key, accounts, judge); err != nil {
		return true, fmt.Errorf("cannot secure %s: %w", directory, err)
	}
	return true, state_confirm(files, top, directory, key, judge)
}

// state_confirm refuses directory, a state directory locked through top,
// unless a walk from its volume's root, judging every level as a walk always
// does, now opens the very object top has open: the same volume and file id
// (state_reference). The walk before the lock passes over entries of a
// directory locked before that let another account delete it; until the lock
// took that right away, such an account could have moved the directory and
// put another in its place, and the lock would then have gone on the one
// moved while the server opened the other by name. Once the lock is on, no
// other account can move it, so a walk that reaches it shows the name keeps
// leading there.
func state_confirm(files state_files, top uintptr, directory string, key string, judge state_judge) error {
	locked, err := files.reference(top, directory)
	if err != nil {
		return err
	}
	moved := fmt.Errorf("refused: %s no longer leads to the directory the server locked, which was moved while the lock went on; put it back where it was, then start Mochi World", directory)
	node, _, err := state_walk(files, directory, key, false, false, state_control, judge)
	if errors.Is(err, fs.ErrNotExist) {
		return moved
	} else if err != nil {
		return err
	}
	defer files.close(node)
	found, err := files.reference(node, directory)
	if err != nil {
		return err
	}
	if found != locked {
		return moved
	}
	return nil
}

// state_renaming is FILE_RENAME_INFORMATION, as ntifs.h lays it out, naming
// name in the directory whose handle is root and never replacing what is
// there: its flags, ReplaceIfExists before Windows 10, at 0, RootDirectory at
// the next pointer's boundary, FileNameLength, in bytes, after it, and
// FileName, with a NUL after it; on amd64 at 0, 8, 16 and 20.
func state_renaming(root uintptr, name string) []byte {
	units := utf16.Encode([]rune(name))
	pointer := bits.UintSize / 8
	start := 2*pointer + 4
	data := make([]byte, start+2*len(units)+2)
	if pointer == 8 {
		binary.LittleEndian.PutUint64(data[pointer:], uint64(root))
	} else {
		binary.LittleEndian.PutUint32(data[pointer:], uint32(root))
	}
	binary.LittleEndian.PutUint32(data[2*pointer:], uint32(2*len(units)))
	for index, unit := range units {
		binary.LittleEndian.PutUint16(data[start+2*index:], unit)
	}
	return data
}
