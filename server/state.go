// Mochi world: the Windows state directories' access list and the accounts it
// names, the rules the configuration and the state directories are walked and
// judged by, and carrying the listing id over from where the state used to
// live, decided here on every platform so their tests run where the suite does.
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
const state_trustees = "SYSTEM, TrustedInstaller, Administrators or one of its members, this server's account or the account the " + service_name + " service runs as"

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

// state_trusted reports whether identity, a SID, may own, or hold rights
// over, the configuration, a state directory, what it holds or a directory on
// the way to one: SYSTEM, the Administrators group, TrustedInstaller, or one
// of accounts, the account the server runs as and the one the installed
// service is configured to run as. OWNER RIGHTS, CREATOR OWNER and CREATOR
// GROUP stand in an entry for the object's owner, its creator or the
// creator's group, and no account holds them: OWNER RIGHTS only narrows what
// the owner, judged on its own, may do, and the other two grant nothing on the
// object that carries them. Nothing is owned by no SID. The Windows side also
// trusts a member of Administrators (state_member).
func state_trusted(identity string, accounts []string) bool {
	switch identity {
	case "":
		return false
	case "S-1-5-18", "S-1-5-32-544", state_installer, "S-1-3-4", "S-1-3-0", "S-1-3-1":
		return true
	}
	return slices.Contains(accounts, identity)
}

// state_judge is who the rules trust, trusted, and how a refusal names an
// account, name, which gives "" for a SID that does not resolve.
type state_judge struct {
	trusted func(string) bool
	name    func(string) string
}

// state_descriptor is the protected DACL the Windows state directories carry:
// full control, inherited by every file and directory beneath, for SYSTEM, the
// Administrators group and accounts. PAI stops ProgramData's permissive entry
// (BUILTIN\Users: read and create) from flowing back in. OWNER RIGHTS is
// granted only the right to read the descriptor, which replaces the right to
// change it that an owner otherwise holds whatever the DACL says, so a local
// account that made the directory or a file in it keeps nothing over it.
// accounts are the account the server runs as and the one the installed
// service is configured to run as: an owner then holds only what an entry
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
// account, "" when the SID does not resolve.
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
	return fmt.Errorf("refused: %s is owned by %s, not %s; remove it or make Administrators its owner", path, state_account(owner, name), state_trustees)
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

// state_linked refuses path, an entry at a state directory's top level, when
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
// inheriting. Nothing of a reparse point is read beyond its attributes.
type state_object struct {
	attributes uint32
	links      uint32
	persistent bool
	owner      string
	entries    []state_entry
	null       bool
	protected  bool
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

// state_step is the refusal for path, one object on the walk from a volume's
// root down to a state directory or the directory a configuration is in, or
// the configuration itself when file is true, given object, what was read of
// it, and above, what was read of parent, the directory holding it, nil for
// the root; nil when the walk may go on. key is the world.conf setting the
// walk's path comes from, for a refusal. A link or a junction anywhere on the
// way carries every open past it wherever it points, and only a directory can
// be on the way. On a volume that keeps access lists: an owner judge does not
// trust may give itself any right; an entry letting such an account delete
// path, change its permissions or take ownership of it, and for a
// configuration write to it, lets that account replace it or what it says;
// and one letting such an account delete or rename what parent holds lets it
// put a junction where path was. The root's own entries are passed over, since
// a volume's root cannot be deleted or renamed; it is judged as the parent of
// the first directory below it.
func state_step(path string, key string, object state_object, parent string, above *state_object, file bool, judge state_judge) error {
	if object.attributes&ini_reparse != 0 {
		return state_refusal(path, key, true, "", "", judge.trusted)
	}
	if !file && object.attributes&ini_directory == 0 {
		return fmt.Errorf("refused: %s is not a directory", path)
	}
	if !object.persistent {
		return nil
	}
	name := ""
	if !judge.trusted(object.owner) {
		name = judge.name(object.owner)
	}
	if err := state_refusal(path, key, false, object.owner, name, judge.trusted); err != nil {
		return err
	}
	if above == nil {
		return nil
	}
	rights := uint32(state_delete | state_permissions | state_ownership)
	if file {
		rights |= state_write | state_append
	}
	if err := state_permission(path, object, rights, judge); err != nil {
		return err
	}
	return state_permission(parent, *above, state_children, judge)
}

// state_explicit is the refusal for path, an object below a state directory
// whose access list the lock is about to change, given object, what was read
// of it: a link or a junction, an owner judge does not trust, no access list
// at all, or an entry the object did not inherit granting such an account
// anything, inherit-only or not. The lock replaces only what is inherited, so
// such an entry would outlast it; so would every entry of an object whose list
// is protected from inheriting, which the lock passes by, even one marked as
// inherited.
func state_explicit(path string, object state_object, judge state_judge) error {
	if object.attributes&ini_reparse != 0 {
		return state_refusal(path, "", true, "", "", judge.trusted)
	}
	name := ""
	if !judge.trusted(object.owner) {
		name = judge.name(object.owner)
	}
	if err := state_refusal(path, "", false, object.owner, name, judge.trusted); err != nil {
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
