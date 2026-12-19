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
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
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
	"sync/atomic"
	"unicode"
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

// state_unreached is err, met examining directory on the way to the world.id
// an earlier release kept, as state_migrate's open answers it: a refusal of
// it, a link or a directory another account made there, which any local
// account may, or one the server may not open, is no id to carry, answered
// as fs.ErrNotExist so nothing is said, at this start or the next: no
// remedy, since nothing needs doing, and the directory may be another
// program's own, such as a Unix-port toolchain's C:\var. A refusal of
// world.id itself, below it, is still said. Anything else, as it is.
func state_unreached(directory string, err error) error {
	var refused *state_refused
	var entitlement *state_entitlement
	if errors.As(err, &refused) || errors.As(err, &entitlement) || errors.Is(err, fs.ErrPermission) {
		return &fs.PathError{Op: "open", Path: directory, Err: fs.ErrNotExist}
	}
	return err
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

// state_judge is who the rules trust, as an owner and in an entry, trusted;
// and how a refusal names an account, name, which gives "" for a SID that does
// not resolve. What the server makes is owned by the owner its token gives
// what it creates, which state_appointed makes Administrators wherever the
// token could otherwise give it an account the rules do not trust.
type state_judge struct {
	trusted func(string) bool
	name    func(string) string
	moves   *state_movements // where what is not the server's is moved out to, and what was (state_evicted); nil moves nothing
}

// state_movements is where the server moves what is not its own out of a
// directory: holding directories made in way.handle (state_shelter), with
// accounts' list, through files, shelter being the one in use, opened as path
// once one is needed, judged by trusted; and refused, what it has moved.
// privileged says the start runs as SYSTEM or an elevated administrator
// (state_privileged), which no other start could move more than. places are
// the directories moves went into, or an earlier start's (state_recall), held
// open with their state_telling mark until the refusal naming them is made
// (state_proclaimed).
type state_movements struct {
	files      state_files
	way        state_way
	accounts   []string
	trusted    func(string) bool
	privileged bool
	shelter    uintptr
	path       string
	refused    []*state_refused
	places     []state_place
}

// state_place is a directory in a holding directory a move went into, open
// as handle, at path.
type state_place struct {
	handle uintptr
	path   string
}

// state_moves is what a step answers when the server has moved out of a
// state directory what is not its own (state_evicted): the step stops, and
// state_ready refuses the start, naming them all (state_announced).
var state_moves = errors.New("what is not the server's was moved out")

// state_evicted is err, met judging path, name in the directory parent has
// open, as what the caller answers: nil when err refuses path itself as what
// is to be moved out (state_expel), which the server then moves out itself,
// as itself, through parent's handle (state_relocate), so judging goes on
// past it; nil too for state_moves, from a step below that moved some; and
// any other err, the move's failure among them, as it is. A step that went
// on past one stops once its own judging is done (state_pending). The server
// moves what another account made only where no other account can change
// the directory it is in any more, a state directory locked or sealed, so
// it moves the very entry it judged.
func state_evicted(judge state_judge, err error, parent uintptr, name string, path string) error {
	if judge.moves == nil || err == nil {
		return err
	}
	if errors.Is(err, state_moves) {
		return nil
	}
	var refused *state_refused
	if !errors.As(err, &refused) || !refused.removed || !strings.EqualFold(refused.path, path) {
		return err
	}
	if failure := state_relocate(judge.moves, parent, name, refused); failure != nil {
		return failure
	}
	judge.moves.refused = append(judge.moves.refused, refused)
	return nil
}

// state_gathering is how many entries judge has moved out.
func state_gathering(judge state_judge) int {
	if judge.moves == nil {
		return 0
	}
	return len(judge.moves.refused)
}

// state_pending is state_moves when judge has moved out more than before
// entries, and nil otherwise.
func state_pending(judge state_judge, before int) error {
	if state_gathering(judge) > before {
		return state_moves
	}
	return nil
}

// state_relocate moves name, in the directory parent has open, refused as
// refused, into a directory of its own the server makes for it in the
// holding directory (state_shelter, state_made), a new one for every move,
// never one an earlier move left empty, so what an earlier refusal said
// went there is all that ever does; the lock's list for accounts, and a
// random name, leave no other account able to make anything in it, or to
// choose its name, which the refusal names. It keeps its name: renamed
// as itself, through a handle that asks only to delete it, which the
// directory holding it grants the server's accounts whatever its own list
// says, so a link is moved and never followed, and a directory moves with
// all it holds. It records where in refused.place, and whether what it moved
// was a directory, which is restored otherwise. A move fails while
// another process has what it moves open, or, for a directory, anything in
// it: the refusal then says to restart the computer, or, for a start whose
// account may not delete there, to start as one that may. The directory
// carries the state_telling mark, and is kept open, sharing no deletion, in
// moves.places until the refusal naming the move is made (state_proclaimed),
// so a start that ends between the two leaves one the next start names
// (state_recall), and another start looking for such places meanwhile cannot
// open it to name or delete it as an earlier start's.
func state_relocate(moves *state_movements, parent uintptr, name string, refused *state_refused) error {
	files := moves.files
	if moves.shelter == 0 {
		shelter, path, err := state_shelter(files, moves.way, moves.accounts, moves.trusted)
		if err != nil {
			return state_stuck(moves, refused, moves.way.path, false, err)
		}
		moves.shelter, moves.path = shelter, path
	}
	place, path, err := state_made(files, moves.shelter, moves.path, "", state_unfinished(moves.accounts, state_telling))
	if err != nil {
		return state_stuck(moves, refused, moves.path, false, err)
	}
	attributes, err := files.relocate(parent, name, place)
	if err != nil {
		files.close(place)
		state_unmade(files, moves.shelter, path)
		return state_stuck(moves, refused, path, true, err)
	}
	moves.places = append(moves.places, state_place{handle: place, path: path})
	refused.place, refused.directory = path, attributes&ini_directory != 0
	return nil
}

// state_unmade deletes place, the directory made in shelter, the holding
// directory open as itself, for a move that failed, so no empty directory is
// left behind for every refusal: opened again by its name, which only the
// server's accounts can make anything at, once the handle that made it,
// which shares no deleting, is closed. One that holds anything is not
// deleted: the system refuses to delete a directory that is not empty.
func state_unmade(files state_files, shelter uintptr, place string) {
	_, name, err := state_parent(place)
	if err != nil {
		return
	}
	node, err := files.open(shelter, name, state_control|state_delete)
	if err != nil {
		return
	}
	defer files.close(node)
	_ = files.remove(node)
}

// state_stuck is the refusal of what refused names when the server could
// not make a directory in where to move it into, or, moving true, could not
// move it into where, for err: never a command naming it, so none is
// improvised. A process holding it open, or holding where's directory open,
// lets go when the computer restarts; a start whose account may not do it is
// told to start as one that may, unless it is one already
// (moves.privileged), which is told only what failed.
func state_stuck(moves *state_movements, refused *state_refused, where string, moving bool, err error) error {
	files := moves.files
	remedy := "restart the computer, then start Mochi World"
	if files.denied(err) && !moves.privileged {
		remedy = "start Mochi World as its service, or elevated, which can move it out"
	}
	cause := fmt.Sprintf("Mochi World could not make a directory in %s to move it into (%v)", where, err)
	switch {
	case moving && files.held(err):
		cause = fmt.Sprintf("Mochi World could not move it into %s, as another process has it, or something in it, open", where)
	case moving:
		cause = fmt.Sprintf("Mochi World could not move it into %s (%v)", where, err)
	case files.held(err):
		cause = fmt.Sprintf("Mochi World could not make a directory in %s to move it into, which another process holds open", where)
	}
	return state_refuse(refused.path, refused.reason+"; "+cause, remedy)
}

// state_closed closes the holding directory moves has open, once judging is
// done, and the places in it still open: one a refusal has not named keeps
// its mark, for the next start to name (state_recall).
func state_closed(moves *state_movements) {
	if moves != nil && moves.shelter != 0 {
		moves.files.close(moves.shelter)
		moves.shelter = 0
	}
	if moves != nil {
		for _, place := range moves.places {
			moves.files.close(place.handle)
		}
		moves.places = nil
	}
}

// state_proclaimed is the refusal naming what moves moved out
// (state_announced), once each place a move went into has the list it was
// made with, its state_telling mark taken off, so the next start does not
// name it again (state_recall); a place it cannot be taken off is named again
// then.
func state_proclaimed(moves *state_movements) error {
	for _, place := range moves.places {
		if node, err := moves.files.reopen(place.handle, place.path, state_permissions); err == nil {
			_ = moves.files.seal(node, state_descriptor(moves.accounts))
			moves.files.close(node)
		}
		moves.files.close(place.handle)
	}
	moves.places = nil
	return state_announced(moves.refused)
}

// state_recall looks through the directory moves.way has open for the
// holding directories state_shelter makes there, and in each for a place an
// earlier start made, and moved what was not the server's into, but ended
// before the refusal naming it was made: one the server's accounts own,
// protected, still carrying the state_telling mark. Each is opened asking to
// delete it and sharing no deletion, so one the start that made it still
// holds, which names it itself, is passed over. One holding what was moved
// is named with this start's moves, kept open in moves.places until it is
// (state_proclaimed); one holding nothing, made by a start that ended before it
// moved anything into it, is deleted. What it cannot read is passed over, for
// a later start. It reports whether it found any to name.
func state_recall(moves *state_movements, judge state_judge) bool {
	files, way := moves.files, moves.way
	target, err := files.target(state_unfinished(moves.accounts, state_removing))
	if err != nil {
		return false
	}
	lister, err := files.reopen(way.handle, way.path, state_control|state_reading)
	if err != nil {
		return false
	}
	listed, err := files.list(lister, way.path)
	files.close(lister)
	if err != nil {
		return false
	}
	before := len(moves.refused)
	for _, entry := range listed {
		if entry.attributes&ini_directory == 0 || entry.attributes&ini_reparse != 0 || !strings.HasPrefix(strings.ToLower(entry.name), state_sheltered) {
			continue
		}
		holding := state_join(way.path, entry.name)
		shelter, err := files.open(way.handle, entry.name, state_control|state_reading)
		if err != nil {
			continue
		}
		object, err := files.read(shelter, holding, true)
		if err == nil && state_sheltering(object, target, moves.trusted) {
			if places, err := files.list(shelter, holding); err == nil {
				for _, place := range places {
					state_recalled(moves, shelter, holding, place, judge)
				}
			}
		}
		files.close(shelter)
	}
	return len(moves.refused) > before
}

// state_recalled names, or deletes when it holds nothing, listed, a place in
// shelter, the holding directory open at holding, when it still carries the
// state_telling mark and is the server's (state_recall). What was moved into
// it is named by its name alone, all the place says of where it was, and by
// the account that made it; a copy the server made of it beside it
// (ini_frozen) is not what was moved.
func state_recalled(moves *state_movements, shelter uintptr, holding string, listed state_listed, judge state_judge) {
	files := moves.files
	if listed.attributes&ini_directory == 0 || listed.attributes&ini_reparse != 0 {
		return
	}
	path := state_join(holding, listed.name)
	node, err := files.hold(shelter, listed.name, state_control|state_reading|state_delete)
	if err != nil {
		return // held by the start that made it, which names it itself
	}
	object, err := files.read(node, path, true)
	if err != nil || object.attributes&ini_directory == 0 || object.attributes&ini_reparse != 0 || !moves.trusted(object.owner) || !object.protected || state_mark(object) != state_told {
		files.close(node)
		return
	}
	held, err := files.list(node, path)
	if err != nil || len(held) == 0 {
		if err == nil {
			_ = files.remove(node)
		}
		files.close(node)
		return
	}
	moved := held[0]
	for _, entry := range held {
		if !strings.HasSuffix(strings.ToLower(entry.name), "-checked") {
			moved = entry
			break
		}
	}
	made := "an account the server cannot read"
	if inside, err := files.open(node, moved.name, state_control); err == nil {
		if object, err := files.read(inside, state_join(path, moved.name), true); err == nil {
			made = state_account(object.owner, judge.name(object.owner))
		}
		files.close(inside)
	}
	moves.places = append(moves.places, state_place{handle: node, path: path})
	moves.refused = append(moves.refused, &state_refused{path: moved.name, reason: fmt.Sprintf("refused: an earlier start of Mochi World moved out %s, made by %s, and ended before it said so", moved.name, made), removed: true, place: path, directory: moved.attributes&ini_directory != 0, earlier: true})
}

// state_owner_group is SE_GROUP_OWNER, the group attribute saying a token may
// make that group the owner of what it creates.
const state_owner_group = 0x00000008

// state_appointed reports whether a token whose default owner, TokenOwner, is
// owner and whose groups are groups should give what it creates to the
// Administrators group instead: when it holds that group enabled, not for
// denying only, and as one it may make an owner, as an elevated
// administrator's token does, and its owner now is not one the rules trust,
// as under the "object creator" policy, which makes it the administrator's
// own account. The administrator's processes that run without elevation carry
// that account too, and an owner may change what it owns, so the directories
// on the way and those the server makes would otherwise be theirs to change.
func state_appointed(owner string, groups []state_group) bool {
	if state_trusted(owner, nil) {
		return false
	}
	for _, group := range groups {
		if group.identity == "S-1-5-32-544" && group.attributes&state_enabled != 0 && group.attributes&state_denying == 0 && group.attributes&state_owner_group != 0 {
			return true
		}
	}
	return false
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
// account, "" when the SID does not resolve. What another account made is
// never given another owner, which would keep the object, and any handle its
// maker opened while it could, and not just its name: it is replaced, by
// where it is, place (state_renewal).
func state_refusal(path string, key string, reparse bool, owner string, name string, trusted func(string) bool, place int) error {
	if reparse && key != "" {
		return state_refuse(path, fmt.Sprintf("refused: %s is a link or a junction", path), fmt.Sprintf("set %s in world.conf to the directory it leads to rather than linking to it", key))
	}
	if reparse {
		return state_refuse(path, fmt.Sprintf("refused: %s is a link or a junction", path), "")
	}
	if trusted(owner) {
		return nil
	}
	return state_renewal(path, fmt.Sprintf("refused: %s is owned by %s, not %s", path, state_account(owner, name), state_trustees), place)
}

// state_renewal is the refusal of path, made by another account, for
// reason, with the remedy that replaces it by a new object where place says
// it is. A state directory, state_atop, and a file the operator named, the
// configuration or a [tls] file, state_below, are moved out by the server
// into a directory of its own only SYSTEM, Administrators and the server's
// accounts can change (state_expel), so the next start makes a new state
// directory, locked, and a file is copied back from there, once checked,
// where no other account can change it any more. A directory on the way,
// state_along, a drive's root aside, which cannot be renamed, is renamed
// aside where it is and made again from an elevated command prompt, whose
// directories Administrators own: what the server keeps there, a state
// directory with its own permissions, is moved back, which keeps them, and
// only files the operator recognises are written anew, never copied from the
// directory renamed aside: it stays its owner's, who can still change a file
// in it after the operator has checked it, and the server moves nothing
// here, so it has made no copy to name. Nor is a directory copied from it,
// which a copy would give the permissions of what it is copied into, and
// which another account could fill with links meanwhile. ren never replaces
// what is at its new name nor follows a link there; the new name is random,
// made once per refusal. Every name the commands give is the operator's, or
// the server's.
func state_renewal(path string, reason string, place int) error {
	_, name, err := state_parent(path)
	switch {
	case place == state_atop:
		return state_expel(path, reason)
	case place == state_below:
		refused := state_expel(path, reason).(*state_refused)
		refused.configured = true
		return refused
	case err != nil || name == "":
		return state_refuse(path, reason, "a drive's root cannot be replaced: use one on another drive, then start Mochi World")
	}
	aside := name + "-replaced-" + state_unique()
	return state_refuse(path, reason, fmt.Sprintf("rename it aside and make it again from an elevated command prompt with: ren \"%s\" \"%s\", then: mkdir \"%s\"; then move back into it, as it is, any state directory of Mochi World's it held, which keeps its permissions, and write into it anew only the files you recognise, with what they should hold, never copying a file or a directory from the one renamed aside, which the account that owns it can still change; then start Mochi World", path, aside, path))
}

// state_refused is the refusal of path: reason, what is wrong with it, and
// remedy, what to do about it, "" when there is nothing to name; it reads as
// the two together. Every remedy acts on path itself, never through it should
// it be, or become, a link: icacls is given /l, which acts on a link rather
// than on what it leads to; and what another account made, or named, below
// a state directory is moved out by the server itself, as itself
// (state_expel), so no remedy names it. A caller that cannot know path will
// still be what was judged when its remedy is followed names the reason
// alone (state_foreign).
type state_refused struct {
	path       string
	reason     string
	remedy     string
	removed    bool   // path is not the server's, to be moved out (state_expel)
	configured bool   // path is a file the operator named, world.conf or a [tls] file
	place      string // where the server moved it (state_relocate)
	directory  bool   // what the server moved was a directory (state_relocate)
	top        bool   // path is the state directory itself (state_moving)
	restore    string // the path a [tls] file moved is copied back to, in the [world] data directory; "" when there is none to name
	served     bool   // path is a [tls] file, never copied back to its own path
	operator   bool   // path is world.conf or its default, the server's accounts' own, moved for its permissions or other names
	frozen     string // the copy of what an operator's file moved held, made beside it in its place (ini_frozen); "" when none was
	held       bool   // no copy was made because another process held what was moved open for writing (ini_frozen)
	link       bool   // path is a link or a junction at a configured file's name, which a copy of would read what it leads to (state_step)
	earlier    bool   // an earlier start moved it into place and ended before naming it (state_recall); path is then only the name it had
}

func (refused *state_refused) Error() string {
	if refused.remedy == "" {
		return refused.reason
	}
	return refused.reason + "; " + refused.remedy
}

// state_refuse is the refusal of path for reason, with remedy.
func state_refuse(path string, reason string, remedy string) error {
	return &state_refused{path: path, reason: reason, remedy: remedy}
}

// state_quotable reports whether path may stand double-quoted in a command a
// remedy names: it holds only letters, digits, spaces and characters neither
// PowerShell nor the command prompt gives a meaning inside double quotes, so
// no name in it, whoever chose it, can make the command do more than it says.
// PowerShell runs $( ) and takes a backtick as an escape there, and the
// command prompt expands % and !; a quote of any kind, [ ] and ' are left out
// too. A remedy for a path that is not names what to do in words.
func state_quotable(path string) bool {
	for _, character := range path {
		if !unicode.IsLetter(character) && !unicode.IsDigit(character) && !unicode.IsMark(character) && !strings.ContainsRune(` \:._-~()+,=#@`, character) {
			return false
		}
	}
	return path != ""
}

// state_command is how a remedy has command, a program and its switches, act
// on path: named with path double-quoted when path may stand in one
// (state_quotable), and otherwise in words, from a cmd prompt, never from
// PowerShell.
func state_command(path string, command string) string {
	if state_quotable(path) {
		return fmt.Sprintf("with: %s \"%s\"", command, path)
	}
	return "from an elevated cmd prompt, never from PowerShell, which runs what a name holds inside double quotes, with " + command
}

// state_examined is state_refusal for path, given object, what was read of
// it through a handle, and state_reparse, with place, for a reparse point.
func state_examined(path string, key string, object state_object, place int, judge state_judge) error {
	if object.attributes&ini_reparse != 0 {
		return state_reparse(path, key, object, place)
	}
	name := ""
	if !judge.trusted(object.owner) {
		name = judge.name(object.owner)
	}
	return state_refusal(path, key, false, object.owner, name, judge.trusted, place)
}

// state_planted refuses path, an entry in a state directory read as object,
// when an owner judge does not trust owns it, as not the server's: it is
// moved out (state_removal), since made Administrators' instead, it would be
// taken as the server's own at the next start. A reparse point another
// account made is moved out as well, never left to a remedy naming it.
func state_planted(path string, object state_object, judge state_judge) error {
	if !object.persistent || judge.trusted(object.owner) {
		return nil
	}
	return state_removal(path, "it is owned by "+state_account(object.owner, judge.name(object.owner)))
}

// The reparse tags the rules read, by their winnt.h names.
const (
	state_junction  = 0xA0000003 // IO_REPARSE_TAG_MOUNT_POINT: a junction, or a folder a volume is mounted in
	state_surrogate = 0x20000000 // the bit IsReparseTagNameSurrogate reads: the point names another file or directory
)

// Where a reparse point state_reparse refuses is: a directory on the way to a
// state directory or to a configuration, a state directory itself, or
// anything below one.
const (
	state_along = iota
	state_atop
	state_below
)

// state_reparse is the refusal for path, a reparse point, given object, what
// was read of it, and place, where it is (state_along, state_atop or
// state_below); key is the world.conf setting the walk's path comes from, and
// "" for anything else. A state directory that is a junction, a link or a
// folder a volume is mounted in, a name surrogate, is removed, which leaves
// what it leads to as it is: an account that held a handle to the empty
// directory the installer made could have made it one, and the directory it
// leads to is that account's choice, so it is never named as the remedy. On
// the way, a junction or a link names the directory it leads to, which key
// can name instead, and a folder a volume is mounted in leads to that
// volume's root, which no path the walk takes can name, since it starts from a
// drive's or a share's root: the volume needs a drive letter. Below a state
// directory, any of the three is removed as itself (state_unlinked). Any other
// reparse point, such as deduplication's, compression's or a cloud file's,
// leads nowhere. Removing one from a directory on the way could lose what a
// filter keeps for the directories below it, so the path is to avoid it; from
// a state directory, or a directory in one, the reparse point is removed, and
// the computer restarted where a handle opened before the lock could set it
// again: on a directory below, or a state directory whose list is protected,
// which the lock changes in place. A file in one is replaced with a copy,
// which holds the data a filter reads through it: deleting a file's reparse
// point can leave it without its data. A command names path only where it
// may stand in one (state_command).
func state_reparse(path string, key string, object state_object, place int) error {
	removal := "remove the reparse point " + state_command(path, "fsutil reparsepoint delete") + ", then restart the computer and start Mochi World"
	followed := fmt.Sprintf("refused: %s is a reparse point the server does not follow", path)
	mounted := fmt.Sprintf("refused: %s is a folder another volume is mounted in, which the server does not follow", path)
	switch {
	case place == state_atop && object.tag&state_surrogate != 0:
		return state_refuse(path, fmt.Sprintf("refused: %s is a link, a junction or a folder another volume is mounted in, which the server does not follow", path), "remove it "+state_command(path, "rmdir")+", which leaves what it leads to as it is, then start Mochi World")
	case place == state_atop && !object.protected:
		return state_refuse(path, followed, "remove the reparse point "+state_command(path, "fsutil reparsepoint delete")+", then start Mochi World")
	case place == state_atop:
		return state_refuse(path, followed, removal)
	case place == state_below && object.tag&state_surrogate != 0:
		return state_unlinked(path)
	case object.mounted && key != "":
		return state_refuse(path, mounted, fmt.Sprintf("give that volume a drive letter and set %s in world.conf to a directory on it", key))
	case object.mounted:
		return state_refuse(path, mounted, "give that volume a drive letter and name the path through it")
	case object.tag&state_surrogate != 0:
		return state_refusal(path, key, true, "", "", nil, place)
	case place == state_along && key != "":
		return state_refuse(path, followed, fmt.Sprintf("set %s in world.conf to a path that does not pass through it", key))
	case place == state_along:
		return state_refuse(path, followed, "name a path that does not pass through it")
	case object.attributes&ini_directory != 0:
		return state_refuse(path, followed, removal)
	}
	return state_refuse(path, followed, "replace it with a copy, which holds the same data without one: copy it out of the directory, delete it and copy it back")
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
// server writes there would land in it. A hard link has the owner of the file
// it names, so no owner tells a name the server's file was given from a link
// another account made, to a file the server's accounts own that it may write
// to, under a name the server reads; it is never carried, nor taken as the
// server's. Another account that may read a file may also give it a name of
// its own where the system lets it, so the file may be world.id or an ACME
// key, which deleting would lose: the remedy deletes it only when it is not a
// file the server made, and otherwise keeps it, as a copy made in the same
// directory, a new file with one name and the directory's permissions.
func state_linked(path string, attributes uint32, links uint32) error {
	if attributes&ini_directory == 0 && links > 1 {
		return state_refuse(path, fmt.Sprintf("refused: %s has other names (hard links)", path), "delete it in Explorer or at a cmd prompt, never in PowerShell, which runs what a name holds inside double quotes, unless it is a file Mochi World made, such as world.id or an ACME key, which you replace with a copy made in the same directory, which has one name and the directory's permissions: from an elevated cmd prompt, copy it to a new name there, delete it, and rename the copy to its name; then start Mochi World")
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
	return state_refuse(path, state_exposure(path, state_object{null: true}, 0, state_judge{}), "give it one that grants only SYSTEM, Administrators and the accounts the server runs as")
}

// state_permission is the refusal for path, given object, what was read of
// it, when its access list lets an account judge does not trust hold any of
// rights over it, naming the account and what it may do; nil when none does.
// Only an entry that grants and applies to path itself counts: a denying entry
// never grants, and an inherit-only one applies only to what is made beneath.
// Generic rights count as the file rights they stand for.
func state_permission(path string, object state_object, rights uint32, judge state_judge) error {
	switch reason := state_exposure(path, object, rights, judge); {
	case reason == "":
		return nil
	case object.null:
		return state_unlisted(path)
	default:
		return &state_entitlement{path: path, reason: reason}
	}
}

// state_entitlement is state_permission's refusal of path for reason, an
// entry of its list another account may use, with the remedy that takes the
// entry away: a type of its own rather than a state_refused, so the callers
// that rewrite a refusal's remedy leave it as it reads, and ini_examine can
// give a [tls] file's directory a remedy of its own (ini_along).
type state_entitlement struct {
	path   string
	reason string
}

func (entitlement *state_entitlement) Error() string {
	return entitlement.reason + "; remove that entry from its permissions, or take that right away"
}

// state_exposure is the reason state_permission refuses path, given object,
// what was read of it, for rights: it has no access list, or one letting an
// account judge does not trust hold any of them; "" when neither.
func state_exposure(path string, object state_object, rights uint32, judge state_judge) string {
	if object.null {
		return fmt.Sprintf("refused: %s has no access list, which lets every account do anything to it", path)
	}
	if entry, held, found := state_offending(object, rights, judge); found {
		return fmt.Sprintf("refused: %s lets %s %s", path, state_holder(entry.identity, judge), state_described(held))
	}
	return ""
}

// state_offending is the first entry of object's list that grants an account
// judge does not trust any of rights over the object itself, and which of
// them; found is false when none does.
func state_offending(object state_object, rights uint32, judge state_judge) (state_entry, uint32, bool) {
	for _, entry := range object.entries {
		if !state_allows(entry.kind) || entry.flags&state_beneath != 0 {
			continue
		}
		held := state_mapped(entry.mask) & rights
		if held == 0 || judge.trusted(entry.identity) {
			continue
		}
		return entry, held, true
	}
	return state_entry{}, 0, false
}

// state_reopened is the refusal for path, a state directory whose list is
// protected from inheriting, as a lock or an administrator left it, given
// object, what was read of it, when entries let accounts judge does not trust
// delete it, change its permissions or take ownership of it, naming each
// account, what it may do, and the command that removes what the list grants
// it; nil when none does. Such an account could keep those rights through a
// handle it opened before the lock, which the lock does not take away, so the
// server does not lock it in place: the entries are removed first, and the
// server started again.
func state_reopened(path string, object state_object, judge state_judge) error {
	holders, remedy := state_granting(path, object, state_delete|state_permissions|state_ownership, false, judge)
	if len(holders) == 0 {
		return nil
	}
	return state_refuse(path, fmt.Sprintf("refused: %s lets %s, which a program that opened it while it did keeps after the lock", path, strings.Join(holders, ", and lets ")), remedy+", then start Mochi World")
}

// state_granting is, for each entry of object's list that grants an account
// judge does not trust any of rights over path itself, or, when own is true,
// any right through an entry of its own, the account and what it may do, and
// the remedy: for each account, once, the icacls command that removes what
// the list grants it, or, when path may not stand in one (state_quotable),
// removing their entries in the object's Security properties, and for an
// entry whose SID cannot be read, removing it there.
func state_granting(path string, object state_object, rights uint32, own bool, judge state_judge) ([]string, string) {
	var holders, commands, seen []string
	unread := false
	for _, entry := range object.entries {
		if !state_allows(entry.kind) || judge.trusted(entry.identity) {
			continue
		}
		var held uint32
		if own {
			if entry.flags&state_inherited != 0 && !object.protected || entry.mask == 0 {
				continue
			}
			held = state_mapped(entry.mask)
		} else if entry.flags&state_beneath == 0 {
			held = state_mapped(entry.mask) & rights
		}
		if held == 0 {
			continue
		}
		if own {
			holders = append(holders, state_holder(entry.identity, judge))
		} else {
			holders = append(holders, state_holder(entry.identity, judge)+" "+state_described(held))
		}
		if entry.identity == "" {
			unread = true
		} else if !slices.Contains(seen, entry.identity) {
			seen = append(seen, entry.identity)
			commands = append(commands, fmt.Sprintf("icacls \"%s\" /remove:g *%s /l", path, entry.identity))
		}
	}
	remedies := []string{}
	switch {
	case len(commands) > 0 && state_quotable(path):
		remedies = append(remedies, "remove what it grants them from an elevated command prompt with: "+strings.Join(commands, ", then: "))
	case len(commands) > 0:
		remedies = append(remedies, "remove the entries for them in its Security properties, opened elevated")
	}
	if unread {
		remedies = append(remedies, "remove each entry whose SID cannot be read in its Security properties")
	}
	return holders, strings.Join(remedies, ", and ")
}

// state_secret is the refusal for path, a [tls] private key, given object,
// what was read of it, when an account judge does not trust may read it, an
// inherited entry, such as ProgramData's for Users, among them, or when its
// volume keeps no access lists and so lets every account read it; nil when
// none may. A denying entry never grants, and an inherit-only one applies only
// to what is made beneath; generic rights count as the file rights they
// stand for. It names the reason alone: the remedy, a copy into a directory
// no other account can read, is the caller's (ini_replacing), since a file
// moved, or whose permissions are reset, is the same object, and a handle
// another account opened to it while it could stays open.
func state_secret(path string, object state_object, judge state_judge) error {
	if !object.persistent || object.null {
		return state_refuse(path, fmt.Sprintf("refused: %s holds the private key and every account may read it", path), "")
	}
	for _, entry := range object.entries {
		if !state_allows(entry.kind) || entry.flags&state_beneath != 0 || state_mapped(entry.mask)&state_reading == 0 || judge.trusted(entry.identity) {
			continue
		}
		return state_refuse(path, fmt.Sprintf("refused: %s holds the private key and lets %s read it", path, state_holder(entry.identity, judge)), "")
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
// the first directory below it. A link or a junction at a configuration's
// name that an owner judge does not trust made, as any account can at
// world.conf's while it is missing, is moved out as itself (state_expel),
// where ini_examine finds it could have been planted; one the server's
// accounts own is the operator's, refused in place, the remedy removing the
// link itself (state_unlinking).
func state_step(path string, key string, object state_object, parent string, above *state_object, file bool, judge state_judge) error {
	place := state_along
	if file && object.attributes&ini_reparse != 0 && object.tag&state_surrogate != 0 {
		if object.persistent && !judge.trusted(object.owner) {
			refused := state_expel(path, fmt.Sprintf("refused: %s is a link or a junction owned by %s", path, state_account(object.owner, judge.name(object.owner)))).(*state_refused)
			refused.configured, refused.link = true, true
			return refused
		}
		return state_refuse(path, fmt.Sprintf("refused: %s is a link or a junction", path), state_unlinking(path, object)+"; then start Mochi World")
	} else if file {
		place = state_below
	}
	if err := state_kind(path, key, object, file, place, judge); err != nil || !object.persistent || above == nil {
		return err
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

// state_unlinking is the remedy for path, a configured file's name holding
// object, a link or a junction: remove the link itself, which rmdir does for
// one to a directory and del for one to a file, leaving what it leads to as it
// is, and put the file there, or name the file it leads to.
func state_unlinking(path string, object state_object) string {
	command := "del"
	if object.attributes&ini_directory != 0 {
		command = "rmdir"
	}
	return "remove the link " + state_command(path, command) + ", which leaves what it leads to as it is, and put the file itself there, or point the setting that named it at the file it leads to"
}

// state_kind is the refusal for path, given object, what was read of it, when
// it is a reparse point (state_reparse, with place), when it is not a
// directory and file is false, or when it has an owner judge does not trust.
func state_kind(path string, key string, object state_object, file bool, place int, judge state_judge) error {
	if object.attributes&ini_reparse != 0 {
		return state_reparse(path, key, object, place)
	}
	if !file && object.attributes&ini_directory == 0 {
		return state_refuse(path, fmt.Sprintf("refused: %s is not a directory", path), "")
	}
	if !object.persistent {
		return nil
	}
	name := ""
	if !judge.trusted(object.owner) {
		name = judge.name(object.owner)
	}
	return state_refusal(path, key, false, object.owner, name, judge.trusted, place)
}

// state_topmost is state_step for path, a state directory, given object, what
// was read of it, and above, what was read of parent, the directory holding
// it. A reparse point there is refused as state_atop's, and an owner judge
// does not trust, and an entry of parent letting such an account delete or
// rename what it holds, as on the way. The directory's own entries are judged
// only when its list is protected from inheriting and not null, as a lock or
// an administrator left it (state_reopened), since the lock changes it in
// place: one never locked (state_unlocked) is replaced by a new directory,
// whatever it grants, and only what is on the way to it judged as ever.
func state_topmost(path string, key string, object state_object, parent string, above state_object, judge state_judge) error {
	if err := state_kind(path, key, object, false, state_atop, judge); err != nil || !object.persistent {
		return err
	}
	if !state_unlocked(object) {
		if err := state_reopened(path, object, judge); err != nil {
			return err
		}
	}
	return state_permission(parent, above, state_children, judge)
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
// down did not reach it has not done. A copy made in the directory gives it
// what the lock passes down instead, once the copy is checked, since such an
// account may have written to the original; icacls's /reset would keep the
// same file, and any handle that account opened on it. A file with
// other names (state_linked) is refused before its list is judged: another
// account may have named it, so its remedy names no command. Any other
// remedy names path in a command only where it may stand in one
// (state_quotable): an account that may rename a file a trusted account owns
// chooses its name as well.
// state_recopy is the remedy for a file of the server's that another account
// may write to: a copy takes the directory's list, and is checked before it
// takes the file's place, since what it copies may be that account's.
const state_recopy = "copy it within its directory, which gives the copy the directory's permissions, check what the copy holds, since that account may have written to it, then delete the original and give the copy its name"

func state_explicit(path string, object state_object, judge state_judge) error {
	if err := state_planted(path, object, judge); err != nil {
		return err
	}
	if err := state_kind(path, "", object, true, state_below, judge); err != nil {
		return err
	}
	if err := state_linked(path, object.attributes, object.links); err != nil {
		return err
	}
	if object.null {
		return state_unlisted(path)
	}
	if holders, remedy := state_granting(path, object, 0, true, judge); len(holders) > 0 {
		return state_refuse(path, fmt.Sprintf("refused: %s gives %s rights of its own, which the lock leaves in place", path, strings.Join(holders, " and ")), remedy+", then start Mochi World")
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
		return state_refuse(path, fmt.Sprintf("refused: %s lets %s %s", path, state_holder(entry.identity, judge), state_described(held)), state_recopy)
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

// The names a first lock gives, in the directory holding a state directory
// named name, the new directory it makes to replace it, name~new-<random>,
// and the old one once it is out of the way, name~old-<random> (state_swap):
// random, since any account may make names in that directory, so none can
// take them first; and found again after an interruption by what marks them
// as the server's (state_survey), never by their names alone.
const (
	state_successor = "~new-"
	state_aside     = "~old-"
)

// state_stopped is what a lock ends with when the server is asked to stop
// part way through it (state_halt).
var state_stopped = errors.New("stopped before the lock was done; the next start finishes it")

// state_halting is set when the Windows service is asked to stop, which it
// accepts as soon as it starts, before the state directories are locked: a
// long first lock must not keep a repair, an upgrade or sc stop waiting.
var state_halting atomic.Bool

// state_halted reports whether the server has been asked to stop; a
// variable, so a test can stop a lock between two of its steps.
var state_halted = func() bool { return state_halting.Load() }

// state_halt is state_stopped once the server has been asked to stop, and nil
// until then. The lock asks it between its steps, each of which a later start
// goes on from: between the lock's own steps, and before each entry it judges,
// closes, carries or clears.
func state_halt() error {
	if state_halted() {
		return state_stopped
	}
	return nil
}

// state_unique is a name no account can guess, for state_successor and
// state_aside; a variable, so a test can name them.
var state_unique = func() string {
	data := make([]byte, 8)
	_, _ = rand.Read(data)
	return hex.EncodeToString(data)
}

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
	// reopen opens what node, path, has open again, with access, sharing
	// everything, and never by name: a directory opened only to read its
	// list, as the walks open each one, is opened again to list it.
	reopen(node uintptr, path string, access uint32) (uintptr, error)
	// freeze opens what node, path, a file, has open again, with access, as
	// reopen does, but sharing only reading: while the new handle is open no
	// other may write to it, delete it or rename it, and the open fails, as
	// held says, while another handle that may is open.
	freeze(node uintptr, path string, access uint32) (uintptr, error)
	// hold opens name relative to parent with access as open does, but lets
	// no other open of it ask to delete or rename it while the handle is
	// open, and fails, as held says, while another handle that may is open:
	// two starts of the server, a service's and an interactive one, cannot
	// lock or replace the same directory at once.
	hold(parent uintptr, name string, access uint32) (uintptr, error)
	// make makes name, a directory, relative to parent, and opens it with
	// access, holding it as hold does; fs.ErrExist when anything is there. It
	// is made with descriptor, an access list in SDDL, as its own, or
	// inheriting what parent passes down when descriptor is "".
	make(parent uintptr, name string, access uint32, descriptor string) (uintptr, error)
	// create creates name, an empty file, relative to parent, open for
	// writing; fs.ErrExist when anything is there.
	create(parent uintptr, name string) (uintptr, error)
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
	// attributes, and flushes it; it fails, as held says, when from changed
	// while it was copied.
	copy(from uintptr, to uintptr) error
	// target is what the access list descriptor, in SDDL, reads as.
	target(descriptor string) (state_object, error)
	// lock puts descriptor's access list on node, which passes it down to
	// everything node holds.
	lock(node uintptr, descriptor string) error
	// seal puts descriptor's access list on node alone, protected from
	// inheriting, and passes nothing down to what node holds.
	seal(node uintptr, descriptor string) error
	// held reports whether err says another process keeps what was opened,
	// made, renamed, copied or deleted from it: holds it open, locks part of
	// it, has it mapped, or is deleting it.
	held(err error) bool
	// denied reports whether err says access was refused.
	denied(err error) bool
	// close closes node.
	close(node uintptr)
	// relocate renames name, relative to parent, as itself, never following a
	// link, into the directory place has open, keeping its name, through a
	// handle that asks only to delete it, which parent's list grants
	// whatever name's own says; never over anything there. It answers the
	// attributes of what it moved, read through that handle.
	relocate(parent uintptr, name string, place uintptr) (uint32, error)
	// claim claims node, path, a directory, for this start of the server
	// until release is called, through an object of its own made with
	// descriptor, apart from any handle to what node holds; state_claimed
	// while another start has claimed it.
	claim(node uintptr, path string, descriptor string) (release func(), err error)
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
// account. key is the world.conf setting path comes from, for a refusal. It
// returns the handle of path itself, opened with access, which the caller
// closes, and what was read of it, persistent false when its volume keeps no
// access lists and only links were judged.
func state_walk(files state_files, path string, key string, create bool, access uint32, judge state_judge) (uintptr, state_object, error) {
	way, err := state_reach(files, path, key, create, true, access, judge)
	return way.handle, way.object, err
}

// state_way is where state_reach stopped: handle, the directory open there,
// path, its path from its volume's root, object, what was read of it, above,
// the path of the directory holding it, and upper, what was read of that one,
// "" and nil at a volume's root; and name, the last name of the path walked
// to when the walk stopped at the directory holding it, "" when it did not.
type state_way struct {
	handle uintptr
	path   string
	object state_object
	above  string
	upper  *state_object
	name   string
}

// state_reach is state_walk, stopping at the directory holding path when
// whole is false, with path's last name in what it returns: a state directory
// is opened, made and judged by state_ready, which keeps that directory's
// handle open while it puts a new one in its place.
func state_reach(files state_files, path string, key string, create bool, whole bool, access uint32, judge state_judge) (state_way, error) {
	if err := state_spelling(path); err != nil {
		return state_way{}, err
	}
	root, names, err := state_split(path)
	if err != nil {
		return state_way{}, err
	}
	handle, root, names, err := state_rooted(files, root, names)
	if err != nil {
		return state_way{}, err
	}
	if (create || !whole) && len(names) == 0 {
		files.close(handle)
		return state_way{}, fmt.Errorf("refused: %s is a volume's root; set %s in world.conf to a directory below it", root, key)
	}
	last := ""
	if !whole {
		last, names = names[len(names)-1], names[:len(names)-1]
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
		return state_way{}, err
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
			return state_way{}, fmt.Errorf("open %s: %w", current, err)
		}
		if made {
			again, err := files.read(handle, parent, persistent)
			if err == nil {
				err = state_step(parent, key, again, upper, grand, false, judge)
			}
			if err != nil {
				files.close(node)
				files.close(handle)
				return state_way{}, err
			}
			above = again
		}
		object, err := files.read(node, current, persistent)
		if err == nil {
			err = state_step(current, key, object, parent, &above, false, judge)
		}
		files.close(handle)
		if err != nil {
			files.close(node)
			return state_way{}, err
		}
		kept := above
		grand, upper = &kept, parent
		handle, parent, above = node, current, object
	}
	return state_way{handle: handle, path: parent, object: above, above: upper, upper: grand, name: last}, nil
}

// state_rejudged reads the directory way stopped at again, through its
// handle, and judges it as the walk did, once something has been made in it.
func state_rejudged(files state_files, way state_way, key string, judge state_judge) error {
	again, err := files.read(way.handle, way.path, way.object.persistent)
	if err != nil {
		return err
	}
	return state_step(way.path, key, again, way.above, way.upper, false, judge)
}

// state_level opens name relative to parent with access, first making it, a
// directory, when create is true and it is missing; made reports whether it
// did. One made meanwhile is opened as found.
func state_level(files state_files, parent uintptr, name string, access uint32, create bool) (uintptr, bool, error) {
	node, err := files.open(parent, name, access)
	if !create || !errors.Is(err, fs.ErrNotExist) {
		return node, false, err
	}
	node, err = files.make(parent, name, access, "")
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
// gave it, below the top level too: state_tree looks there at every start.
func state_check(files state_files, top uintptr, directory string, key string, judge state_judge) error {
	object, err := files.read(top, directory, true)
	if err != nil {
		return err
	}
	if err := state_examined(directory, key, object, state_atop, judge); err != nil {
		return err
	}
	listed, err := files.list(top, directory)
	if err != nil {
		return err
	}
	before := state_gathering(judge)
	for _, entry := range listed {
		path := state_join(directory, entry.name)
		node, err := files.open(top, entry.name, state_control)
		if errors.Is(err, fs.ErrNotExist) {
			continue // removed since it was listed
		} else if err != nil {
			if err = state_evicted(judge, state_opening(files, top, entry.name, path, entry.attributes, err, judge), top, entry.name, path); err != nil {
				return err
			}
			continue
		}
		object, err := files.read(node, path, true)
		files.close(node)
		if err == nil && strings.EqualFold(entry.name, state_marker) {
			err = state_kept(path, object)
		}
		if err == nil {
			err = state_planted(path, object, judge)
		}
		if err == nil {
			err = state_examined(path, "", object, state_below, judge)
		}
		if err == nil {
			err = state_linked(path, object.attributes, object.links)
		}
		if err = state_evicted(judge, err, top, entry.name, path); err != nil {
			return err
		}
	}
	return state_pending(judge, before)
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
	before := state_gathering(judge)
	for _, entry := range listed {
		if err := state_halt(); err != nil {
			return err
		}
		if err := state_evicted(judge, state_branch(files, node, path, entry, judge), node, entry.name, state_join(path, entry.name)); err != nil {
			return err
		}
	}
	return state_pending(judge, before)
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
		return state_opening(files, parent, entry.name, path, entry.attributes, err, judge)
	}
	defer files.close(node)
	object, err := files.read(node, path, true)
	if err != nil {
		return err
	}
	if err := state_explicit(path, object, judge); err != nil {
		return err
	}
	if object.attributes&ini_directory == 0 {
		return nil
	}
	if !listing {
		return state_refuse(path, fmt.Sprintf("refused: %s changed while it was examined", path), "")
	}
	return state_tree(files, node, path, judge)
}

// state_null is the NULL SID, a group no token holds, which state_unfinished's
// marking entry names.
const state_null = "S-1-0-0"

// The marks state_unfinished's entry carries, as the access it denies the NULL
// SID, in SDDL and as the mask Windows reads back: a first lock's new
// directory, a re-lock's, the old directory a first lock replaces while it
// still holds what the server keeps, that old directory once all it held is
// carried out, about to be put aside and deleted, and the directory a refusal
// names for what is moved out of a state directory (state_shelter), which
// keeps its mark. That one is a mark no other Mochi program lays: mochi-server
// shares ProgramData\Mochi and marks its own directories with FA, SD, FW, FR,
// RC and WD, and gives the old data directory it purges FR, which a holding
// directory carrying FR as well would be taken for, and purged with what it
// holds. Last, a place in a holding directory a move goes into, until the
// refusal naming the move is made (state_recall): no other program looks in
// a holding directory.
const (
	state_beginning  = "FA" // FILE_ALL_ACCESS
	state_redoing    = "SD" // DELETE, as mochi-server marks its own
	state_discarding = "FW" // FILE_GENERIC_WRITE
	state_draining   = "FX" // FILE_GENERIC_EXECUTE
	state_removing   = "WO" // WRITE_OWNER
	state_telling    = "WD" // WRITE_DAC
)

// The masks of state_beginning, state_discarding, state_draining,
// state_removing and state_telling.
const (
	state_begun     = 0x001F01FF
	state_discarded = 0x00120116
	state_drained   = 0x001200A0
	state_removed   = 0x00080000
	state_told      = 0x00040000
)

// state_unfinished is the access list a lock that changes a state directory's
// list puts on until its work is done: state_descriptor's, with an entry
// before the rest denying the NULL SID mark, one of state_beginning,
// state_redoing and state_discarding. No token holds that SID, so it denies
// nothing, and no lock names it, so nothing can merge it into another entry;
// it applies to the directory alone, so nothing below inherits it. A start
// that finds it (state_mark) was interrupted, or refused, part way through:
// a re-lock's, passing the list down or judging the tree, which it does
// again; a first lock's, carrying what the old directory held into the new
// one, or judging it; and the old one, which goes once all it held is
// carried. The lock's own list goes on last.
func state_unfinished(accounts []string, mark string) string {
	return "D:PAI(D;;" + mark + ";;;" + state_null + ")" + strings.TrimPrefix(state_descriptor(accounts), "D:PAI")
}

// state_mark is the mask of state_unfinished's marking entry object, what was
// read of a state directory, carries: one of its own naming the NULL SID,
// whichever accounts the rest of its list names; 0 when it carries none.
func state_mark(object state_object) uint32 {
	for _, entry := range object.entries {
		if entry.identity == state_null && entry.flags&state_inherited == 0 {
			mask := state_mapped(entry.mask)
			if entry.kind != 0x01 || mask == 0 {
				return mask | 0x80000000 // not a mark the server sets: a re-lock's
			}
			return mask
		}
	}
	return 0
}

// state_marked reports whether object carries a mark of state_unfinished's.
func state_marked(object state_object) bool {
	return state_mark(object) != 0
}

// state_unlocked reports whether object, what was read of a state directory,
// was never locked, so that it is replaced by a new directory (state_swap):
// its list still inherits from the directory above, so any account that one
// lets in, ProgramData's Users among them, could hold a handle to it or to
// anything below it; it has no list at all, which lets every account in; or
// it is the old directory an interrupted first lock was replacing. Any other
// list was put on by a lock or by an administrator, and only an administrator
// or SYSTEM can change a list the lock has protected, so changing it to the
// lock's is a re-lock, which replaces nothing; and the new directory a first
// lock makes carries its own mark.
func state_unlocked(object state_object) bool {
	mark := state_mark(object)
	return !object.protected || object.null || mark == state_discarded || mark == state_drained
}

// state_first reports whether locking object, what was read of a state
// directory just before the lock, is a first lock: it was never locked
// (state_unlocked), or it is the new directory a first lock made, which
// carries that lock's mark. Only that mark says so: a re-lock's, or any other
// mark, never makes one.
func state_first(object state_object) bool {
	return state_unlocked(object) || state_mark(object) == state_begun
}

// state_secure locks directory, a state directory open as top whose list is
// protected from inheriting, as a lock or an administrator left it, to
// state_descriptor for accounts, and through inheritance what it holds,
// through top, the handle the walk judged, so the lock lands on the object
// checked and never on what a junction made since leads to: a re-lock, which
// replaces nothing, since only an administrator or SYSTEM could have changed
// what is below a protected list. A directory that carries the lock's list
// already is not locked again: its top level is checked (state_check), its
// marker made (state_keep), and its tree judged (state_tree), since an
// administrator may since have given another account an entry of its own on
// something below, as Explorer's "Continue" does for its own account, which
// the lock would never take away. Any other list is replaced, the lock going on
// first and the judging after it, so that a refusal leaves the directory
// locked and no other account can plant anything more while the operator
// puts right what was refused; a directory holding anything the server does
// not write is judged before anything changes as well (state_foreign).
// state_unfinished's list goes on, passed down to everything below, the
// marker is made, so the directory is never empty, the top level checked and
// the tree judged (state_tree), which loses nothing by coming after the lock,
// since the lock changes neither owners nor an object's own entries, and the
// lock's own list put on the directory alone (state_sealed). Any failure, a
// refusal among them, leaves state_unfinished's list on, so the next start
// does it all again. The MSI cannot lock: it is built with wixl, which
// rejects both <Permission> and <PermissionEx>.
func state_secure(files state_files, top uintptr, directory string, key string, accounts []string, bounds state_bounds, judge state_judge) error {
	current, err := files.read(top, directory, true)
	if err != nil {
		return err
	}
	target, err := files.target(state_descriptor(accounts))
	if err != nil {
		return err
	}
	// The lock's list never carries the marker, so a list that is it is not
	// unfinished.
	if state_locked(current, target) {
		return state_judged(judge,
			func() error { return state_check(files, top, directory, key, judge) },
			func() error { return state_keep(files, top, directory, judge) },
			func() error { return state_tree(files, top, directory, judge) })
	}
	if !state_marked(current) {
		if err := state_foreign(files, top, directory, key, bounds, judge); err != nil {
			return err
		}
	}
	if err := state_halt(); err != nil {
		return err
	}
	// The unfinished list goes on before the tree is judged, and so before a
	// file with other names is refused (state_linked): its passing down
	// reaches a hard link planted below, and replaces what the file elsewhere
	// inherits with the lock's entries, which grant only SYSTEM,
	// Administrators and the server's accounts. Planting the link needs the
	// right to change that file's attributes, and the change gives no other
	// account anything; judging first would leave the directory open while
	// a refusal is put right, for a local account to plant more.
	if err := files.lock(top, state_unfinished(accounts, state_redoing)); err != nil {
		return fmt.Errorf("set the permissions of %s: %w", directory, err)
	}
	// Another list may have let another account add to the directory, and a
	// handle it opened then outlives the lock: a refusal's remedy waits for a
	// restart.
	if err := state_judged(judge,
		func() error { return state_keep(files, top, directory, judge) },
		func() error { return state_check(files, top, directory, key, judge) },
		func() error { return state_tree(files, top, directory, judge) }); err != nil {
		return state_restarting(err)
	}
	if err := state_halt(); err != nil {
		return err
	}
	return state_sealed(files, top, directory, accounts)
}

// state_judged runs steps, each judging what a state directory holds, in
// order: once one moved out what is not the server's (state_moves) the next
// step runs, so that every such entry is moved, and named in one refusal;
// any other refusal ends them. It answers state_moves once they are all done
// when any step moved one.
func state_judged(judge state_judge, steps ...func() error) error {
	before := state_gathering(judge)
	for _, step := range steps {
		if err := step(); err != nil && !errors.Is(err, state_moves) {
			return err
		}
	}
	return state_pending(judge, before)
}

// state_restarting is err, a refusal of something in a directory just closed
// to every other account, a first lock's old directory or one locked in place
// over another list, with its remedy to be followed only once the computer
// is restarted: no other account can make anything there by name any more,
// but a handle one opened before could still put a link where an entry was,
// for the remedy to act through, until it is closed. A move out of the
// directory (state_removal) renames whatever is there as itself, so it does
// not wait: state_moving replaces its remedy whole.
func state_restarting(err error) error {
	var refused *state_refused
	if errors.As(err, &refused) && refused.remedy != "" && !strings.HasPrefix(refused.remedy, "restart the computer") {
		refused.remedy = "restart the computer first, then " + refused.remedy
	}
	return err
}

// state_sealed takes the mark off directory, open as top, once its lock's
// work is done, putting the lock's own list on it alone: the list
// state_unfinished put on differs from it only in the marking entry, which
// nothing below inherits, so what is below already carries what the lock
// passes down, and passing it down again would walk the whole tree for
// nothing. Until this, a start that is interrupted finds the mark.
func state_sealed(files state_files, top uintptr, directory string, accounts []string) error {
	if err := files.seal(top, state_descriptor(accounts)); err != nil {
		return fmt.Errorf("set the permissions of %s: %w", directory, err)
	}
	return nil
}

// state_keep makes the marker in directory, open as top, unless it is there:
// the directories the installer makes, and one made since, are empty. One
// there, whatever case its name is spelled in, is judged first. A file that
// is not one the server can keep, a reparse point, one with other names or an
// owner judge does not trust, as another account could have put there through
// a handle it opened before the lock, is deleted as itself and made again: the
// marker holds nothing, so nothing is lost. A directory there may hold
// anything, so it is refused, naming the commands that remove it
// (state_kept).
func state_keep(files state_files, top uintptr, directory string, judge state_judge) error {
	path := state_join(directory, state_marker)
	before := state_gathering(judge)
	for range 3 {
		node, err := files.open(top, state_marker, state_control|state_delete)
		if errors.Is(err, fs.ErrNotExist) {
			node, err = files.create(top, state_marker)
			if errors.Is(err, fs.ErrExist) {
				continue // made meanwhile: judged as found
			}
		}
		if err != nil {
			if err = state_evicted(judge, state_opening(files, top, state_marker, path, 0, err, judge), top, state_marker, path); err != nil {
				return err
			}
			continue // moved out: made again
		}
		object, err := files.read(node, path, true)
		if err == nil {
			err = state_kept(path, object)
		}
		if err == nil && object.links <= 1 && object.attributes&ini_reparse == 0 && (!object.persistent || judge.trusted(object.owner)) {
			files.close(node)
			return state_pending(judge, before)
		}
		if err == nil {
			if err = files.remove(node); err != nil {
				err = state_acting(files, node, path, "delete", err, judge)
			}
		}
		files.close(node)
		if err = state_evicted(judge, err, top, state_marker, path); err != nil {
			return err
		}
	}
	return fmt.Errorf("refused: %s keeps changing; restart the computer, then start Mochi World", path)
}

// state_kept is the refusal of path, the marker, given object, what was read
// of it, when it is a directory, which the server does not delete, since it
// may hold anything: a reparse point removed as itself (state_unlinked), and
// any other directory moved out of the state directory whole (state_expel),
// whoever owns it, since the server keeps no directory there and nothing in
// it has been judged; no command acts on what it holds.
func state_kept(path string, object state_object) error {
	switch {
	case object.attributes&ini_directory == 0:
		return nil
	case object.attributes&ini_reparse != 0:
		return state_unlinked(path)
	}
	return state_expel(path, fmt.Sprintf("refused: %s is a directory, where the server keeps an empty file of that name", path))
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
// process keeps from the server stops the start (state_failure), and nothing
// is passed over.
func state_carry(files state_files, node uintptr, path string, fresh uintptr, within string, name string, judge state_judge) error {
	object, err := files.read(node, path, true)
	if err != nil {
		return err
	}
	destination := state_join(within, name)
	if object.attributes&ini_reparse != 0 {
		if object.attributes&ini_directory == 0 || object.tag&state_surrogate == 0 {
			return state_reparse(path, "", object, state_below)
		}
		listed, err := files.list(node, path)
		if err != nil {
			return err
		}
		if len(listed) > 0 {
			return state_reparse(path, "", object, state_below)
		}
		if err := files.remove(node); err != nil {
			return state_acting(files, node, path, "delete", err, judge)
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
		before := state_gathering(judge)
		for _, entry := range listed {
			if err := state_halt(); err != nil {
				return err
			}
			inner := state_join(path, entry.name)
			child, err := files.open(node, entry.name, state_control|state_reading|state_delete)
			if errors.Is(err, fs.ErrNotExist) {
				continue // removed since it was listed
			} else if err != nil {
				if err = state_evicted(judge, state_opening(files, node, entry.name, inner, entry.attributes, err, judge), node, entry.name, inner); err != nil {
					return err
				}
				continue
			}
			err = state_carry(files, child, inner, made, destination, entry.name, judge)
			files.close(child)
			if err = state_evicted(judge, err, node, entry.name, inner); err != nil {
				return err
			}
		}
		if err := state_pending(judge, before); err != nil {
			return err // the start ends once the rest is judged and carried
		}
		if err := files.remove(node); err != nil {
			return state_acting(files, node, path, "delete", err, judge)
		}
		return nil
	}
	earlier, err := files.open(fresh, name, state_control|state_delete)
	if err == nil {
		err = files.remove(earlier)
		if err != nil {
			err = state_acting(files, earlier, destination, "delete", err, judge)
		}
		files.close(earlier)
		if err != nil {
			return err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return state_opening(files, fresh, name, destination, 0, err, judge)
	}
	copied, err := files.create(fresh, name)
	if err != nil {
		return state_failure(files, nil, destination, 0, "create", err, judge)
	}
	err = files.copy(node, copied)
	files.close(copied)
	if err != nil {
		return state_acting(files, node, path, "copy", err, judge)
	}
	if err := files.remove(node); err != nil {
		return state_acting(files, node, path, "delete", err, judge)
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
				failure = state_acting(files, node, path, "delete", failure, judge)
			}
		}
		files.close(node)
		if failure != nil {
			return 0, failure
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return 0, state_opening(files, fresh, name, path, 0, err, judge)
	}
	node, err = files.make(fresh, name, state_control|state_reading, "")
	if err != nil {
		return 0, state_failure(files, nil, path, ini_directory, "create", err, judge)
	}
	return node, nil
}

// state_held is the refusal of path when another process keeps it from the
// server, which restarting the computer ends.
func state_held(path string) error {
	return state_refuse(path, fmt.Sprintf("refused: %s is held open by another process", path), "restart the computer, then start Mochi World")
}

// state_encrypted is FILE_ATTRIBUTE_ENCRYPTED: a file or directory encrypted
// for the account that encrypted it, which the server never does.
const state_encrypted = 0x00004000

// state_failure is err, met doing, opening, renaming, creating, copying or
// deleting, path below a state directory or beside it, listed with
// attributes, 0 when it was not listed, as the refusal that says how to put it
// right. Another process that keeps path from the server, holding it open, or
// part of it locked, having it mapped into memory, a running program's file
// among it, or deleting it, a name that goes only once the last handle to it
// closes (held), lets go of it when the computer restarts. Refused access is
// judged by what the listing says and what look reads of path, nil when
// nothing can be read. A reparse point is removed as itself, never through
// what it leads to (state_unlinked). Anything the server cannot read, an
// owner judge does not trust, or an encrypted entry, is not the server's own,
// since it can always read what it made, so it is moved out of the state
// directory (state_removal). Anything else, an entry the server's own
// accounts own whose permissions keep the server out, is moved out too, whole
// (state_expel): nothing in it can be judged, so no command acts on what it
// holds, and none takes its ownership or resets its permissions.
func state_failure(files state_files, look func() (state_object, error), path string, attributes uint32, doing string, err error, judge state_judge) error {
	switch {
	case files.held(err):
		return state_held(path)
	case !files.denied(err):
		return fmt.Errorf("%s %s: %w", doing, path, err)
	case attributes&ini_reparse != 0:
		return state_unlinked(path)
	}
	object, failure := state_object{}, error(nil)
	if look != nil {
		object, failure = look()
	}
	switch {
	case look == nil, failure != nil && files.denied(failure):
		return state_removal(path, "it cannot read it")
	case failure != nil:
		return fmt.Errorf("%s %s: %w", doing, path, err)
	case object.attributes&ini_reparse != 0:
		return state_unlinked(path)
	case (attributes|object.attributes)&state_encrypted != 0:
		return state_removal(path, "it is encrypted for another account")
	case object.persistent && !judge.trusted(object.owner):
		return state_removal(path, "it is owned by "+state_account(object.owner, judge.name(object.owner)))
	}
	return state_expel(path, fmt.Sprintf("refused: %s keeps the server out, so it is not the server's", path))
}

// state_unlinked is the refusal of path, a reparse point below a state
// directory that the server was refused: moved out by the server, as
// itself, never followed (state_expel), whoever made it, a file's or a
// directory's; never named in a command, since another account may have
// named it, nor removed by one that would act through it on what it leads
// to, as del would empty a junction a handle opened before could make of a
// file link.
func state_unlinked(path string) error {
	return state_expel(path, fmt.Sprintf("refused: %s is a link or another reparse point the server does not follow", path))
}

// state_removal is the refusal of path, which is not the server's, why saying
// how it knows: the server moves it out of the state directory (state_expel).
func state_removal(path string, why string) error {
	return state_expel(path, fmt.Sprintf("refused: %s is not the server's: %s", path, why))
}

// state_expel is the refusal of path for reason, to be moved out of the
// state directory by the server itself (state_evicted), into a directory of
// its own only SYSTEM, Administrators and the server's accounts can change:
// a printed command would hold the name another account gave it, which a
// shell can run as code, such as PowerShell's $( ) inside double quotes, or
// match as a wildcard, its [ ]. Until it is moved it names no remedy.
func state_expel(path string, reason string) error {
	return &state_refused{path: path, reason: reason, removed: true}
}

// state_moving is err, from readying directory, a state directory whose last
// name is way.name in way.handle, as the refusal of a start that moved out
// what was not the server's: what it moved while judging (state_moves), or
// the state directory itself, refused before it was locked and moved out now
// through way.handle (state_evicted), so the next start makes a new one,
// locked, when it cannot be someone's own directory a setting names by
// mistake (state_movable); one that may be is refused with no command, as
// before the lock, leaving it as it is. Any other err is answered as it is.
func state_moving(way state_way, directory string, key string, bounds state_bounds, judge state_judge, err error) error {
	var refused *state_refused
	switch {
	case errors.Is(err, state_moves):
		return state_proclaimed(judge.moves)
	case errors.As(err, &refused) && refused.removed && strings.EqualFold(refused.path, directory):
		if failure := state_spared(judge.moves.files, way, key, bounds.reserved); failure != nil {
			return state_reported(judge, failure)
		}
		if !state_movable(judge.moves.files, way, directory, bounds) {
			return state_reported(judge, state_refuse(directory, refused.reason, fmt.Sprintf("Mochi World moves no directory that may be another account's own: set %s in world.conf to a directory of its own, or remove that one, then start Mochi World", key)))
		}
		refused.top = true
		if err := state_evicted(judge, err, way.handle, way.name, directory); err != nil {
			return state_reported(judge, err)
		}
		return state_proclaimed(judge.moves)
	case errors.As(err, &refused) && refused.removed:
		return state_reported(judge, state_refuse(refused.path, refused.reason, "restart the computer, then start Mochi World"))
	}
	return state_reported(judge, err)
}

// state_reported is err, which ended a start, with what the start moved out
// before it (judge.moves), which would otherwise go unnamed, at this start or
// any later one, since the next finds nothing there to refuse: a later
// refusal, an open that failed, or a stop the service was asked for
// (state_stopped). err alone when nothing was moved.
func state_reported(judge state_judge, err error) error {
	if judge.moves == nil || len(judge.moves.refused) == 0 {
		return err
	}
	return &state_report{err: err, moves: state_proclaimed(judge.moves)}
}

// state_report is state_reported's: err, what ended the start, which
// errors.Is and errors.As find first, so a stop is still one, and moves, the
// refusal naming what was moved out before it (state_announced).
type state_report struct {
	err   error
	moves error
}

func (report *state_report) Error() string {
	return report.err.Error() + "; and before that, " + report.moves.Error()
}

func (report *state_report) Unwrap() []error {
	return []error{report.err, report.moves}
}

// state_plantable reports whether above, read from the directory a
// configured file is in, lets an account judge does not trust make a file
// there, or change its list or owner to let itself, by an entry of its own,
// or by having no access list, or none kept, so that another account could
// have put the file there: only then is one it owns moved out
// (ini_examine). One where no such account can may be that account's own
// file, a setting naming it by mistake. The access check reads a list in
// order, so a right an entry grants is taken away by an entry before it
// denying that right to the same account, to Everyone or to Authenticated
// Users; a denial for a group the account may be in is not counted, so a
// grant it may not take away still counts.
func state_plantable(above state_object, judge state_judge) bool {
	if !above.persistent || above.null {
		return true
	}
	for index, entry := range above.entries {
		if !state_allows(entry.kind) || entry.flags&state_beneath != 0 || judge.trusted(entry.identity) {
			continue
		}
		held := state_mapped(entry.mask) & (state_write | state_permissions | state_ownership)
		for _, earlier := range above.entries[:index] {
			if earlier.kind == 0x01 && earlier.flags&state_beneath == 0 && (earlier.identity == entry.identity || earlier.identity == "S-1-1-0" || earlier.identity == "S-1-5-11") {
				held &^= state_mapped(earlier.mask)
			}
		}
		if held != 0 {
			return true
		}
	}
	return false
}

// state_spared is state_reserves for the state directory way.name in
// way.handle, refused as not the server's, before it is moved out, which
// would take a reserved directory from Windows or another program: judged
// by the name Windows gives what an open asking only for its attributes
// reaches, or, when even that is refused, by the name of the directory
// holding it with way.name.
func state_spared(files state_files, way state_way, key string, reserved []state_reserved) error {
	node, err := files.open(way.handle, way.name, 0)
	if err != nil {
		return state_reserves(files, way, 0, false, key, reserved)
	}
	defer files.close(node)
	return state_reserves(files, way, node, true, key, reserved)
}

// state_movable reports whether directory, way.name in way.handle, a state
// directory refused as not the server's, may be moved out: one a setting
// names by mistake may be another account's own, holding its documents, so
// only one at the server's own default path, bounds.installed, the only
// directory the server's setting names unasked, or one that holds nothing
// but names the server writes (bounds.ours), listed through a handle of its
// own, is. One that cannot be listed, as one another account made with a
// list keeping the server out, cannot be known to be either, and is not.
// state_reserves has refused the reserved directories already.
func state_movable(files state_files, way state_way, directory string, bounds state_bounds) bool {
	if bounds.installed != "" && strings.EqualFold(directory, bounds.installed) {
		return true
	}
	node, err := files.open(way.handle, way.name, state_control|state_reading)
	if err != nil {
		return false
	}
	defer files.close(node)
	listed, err := files.list(node, directory)
	if err != nil {
		return false
	}
	for _, entry := range listed {
		if bounds.ours != nil && !bounds.ours(entry.name) {
			return false
		}
	}
	return true
}

// state_announced is the refusal of a start that moved out of a state
// directory, or the configuration's, what is not the server's, moved: what
// each was, who made it, and where it went, its own directory in the
// holding directory, which only SYSTEM, Administrators and the server's
// accounts can change. What was moved is to be deleted, with the directory
// made for it, named by the command that deletes that directory and all it
// holds, never by its own name, which another account chose; or, when the
// operator put it there, restored from an elevated command prompt, which
// makes Administrators the owner of what it makes; the next start goes on
// without it. What was moved keeps its owner, its own list and every handle
// open to it, so its maker could change it after the operator checked it,
// and it is never what is copied back: a file is written anew, and a
// directory made again with only the files the operator recognises written
// anew in it, for the state directory itself into the new one the next start
// makes. The only copy named is of the copy the server made of a configured
// file (ini_frozen), a name the operator chose: world.conf to its path, and
// a [tls] file to move.restore, a name free in the [world] data directory
// locked at this start, which no other account can read or change, never
// back to a path any account could read it at, or put a link at before it is
// copied; with no such directory, the operator is told to choose one only
// the server's accounts can read, and with no copy, to write the file anew.
// A refusal of more than one move names each on a line of its own, with
// where it went and the command that deletes it.
// No command names anything another account named. The delete is cmd's rmdir /s, run through cmd /c so it reads the
// same in PowerShell, which removes a link it meets as itself; PowerShell's
// Remove-Item has followed a junction into what it leads to.
func state_announced(moves []*state_refused) error {
	reasons, places, deletes, directories := []string{}, []string{}, []string{}, false
	for _, move := range moves {
		reasons = append(reasons, strings.TrimPrefix(move.reason, "refused: "))
		places = append(places, move.place)
		deletes = append(deletes, state_deleting(move.place))
		directories = directories || move.directory
	}
	if len(moves) > 1 {
		// Each move on a line of its own, with where it went and the
		// command that deletes it, so a refusal cut into parts for the
		// event log (log_parts) is cut between moves, never inside a path
		// or a command.
		back := "delete each with the command on its line below, or if you put one there yourself, write it anew from an elevated command prompt, which makes Administrators its owner, with what it should hold, " + state_unchanged
		if directories {
			back += ", or for a directory that is yours, make it again from an elevated command prompt and write into it anew only the files you recognise"
		}
		lines := []string{}
		for i := range moves {
			lines = append(lines, reasons[i]+"; moved into "+places[i]+"; delete it with: "+deletes[i])
		}
		return state_refuse(moves[0].path, "refused: Mochi World moved out what is not the server's, in this order, each into a directory of its own, which only SYSTEM, Administrators and the server's accounts can change", back+"; then start Mochi World:\n"+strings.Join(lines, "\n"))
	}
	reason := "refused: " + reasons[0]
	move := moves[0]
	if move.operator {
		// The operator's own: what it held, copied by the server beside
		// it, where no other account can change the copy, checked there,
		// and copied back, nothing at its path deleted or renamed, since
		// the account the refusal names may have put a junction there. The
		// original keeps its own list and every handle open to it, so it
		// is never what the operator copies; and with no copy, as when what
		// was moved was not a regular file, no copy is named.
		if move.frozen == "" && move.held {
			return state_refuse(move.path, reason, fmt.Sprintf("Mochi World moved what was there into %s, which only SYSTEM, Administrators and the server's accounts can change, but %swrite %s anew from an elevated cmd prompt with what it should hold; then start Mochi World", places[0], state_uncopied(move), move.path))
		}
		if move.frozen == "" {
			return state_refuse(move.path, reason, fmt.Sprintf("Mochi World moved what was there into %s, which only SYSTEM, Administrators and the server's accounts can change, but it was not a regular file, or could not be copied, so no copy is named: write %s anew from an elevated cmd prompt with what it should hold; then start Mochi World", places[0], move.path))
		}
		return state_refuse(move.path, reason, fmt.Sprintf("Mochi World moved it into %s, which only SYSTEM, Administrators and the server's accounts can change, and copied what it held there: check \"%s\", then from an elevated cmd prompt: copy \"%s\" \"%s\"; then start Mochi World", places[0], move.frozen, move.frozen, move.path))
	}
	// What was moved keeps its owner, its own list and every handle open to
	// it, so the account that made it could change it after the operator
	// checked it: no command copies it. A configured file's copy the server
	// made beside it (ini_frozen) is what is checked and copied; anything
	// else is written anew.
	restore := "write it anew from an elevated command prompt, which makes Administrators its owner, with what it should hold, " + state_unchanged
	switch {
	case move.link && move.served:
		restore = "copy the file it should be from an elevated command prompt into a directory only SYSTEM, Administrators and the server's accounts can read, such as the [world] data directory, and point the [tls] setting that named it at that copy, never copying what was moved, which reads what it leads to"
	case move.link:
		restore = fmt.Sprintf("write %s anew from an elevated command prompt with what it should hold, never copying what was moved, which reads what it leads to", move.path)
	case move.earlier && move.directory:
		restore = "make it again where it was from an elevated command prompt and write into it anew only the files you recognise, with what they should hold, " + state_unchanged
	case move.earlier:
		restore = "write it anew where it was from an elevated command prompt, which makes Administrators its owner, with what it should hold, " + state_unchanged
	case move.directory && move.top:
		restore = "start Mochi World, which makes a new directory, stop it, and write into the new directory anew from an elevated command prompt only the files you recognise (such as world.id), with what they should hold, never copying what was moved, which the account that made it can still change"
	case move.directory:
		restore = "make it again from an elevated command prompt and write into it anew only the files you recognise, with what they should hold, never copying what was moved, which the account that made it can still change"
	case move.served && move.frozen != "" && move.restore != "":
		restore = fmt.Sprintf("check \"%s\", the copy Mochi World made of what it held, then copy that into the [world] data directory from an elevated command prompt with: copy \"%s\" \"%s\", and point the [tls] setting that named it at that copy", move.frozen, move.frozen, move.restore)
	case move.served && move.frozen != "":
		restore = fmt.Sprintf("check \"%s\", the copy Mochi World made of what it held, then copy that from an elevated command prompt into a directory only SYSTEM, Administrators and the server's accounts can read, and point the [tls] setting that named it at that copy", move.frozen)
	case move.served:
		restore = state_uncopied(move) + "copy the file it should be from an elevated command prompt into a directory only SYSTEM, Administrators and the server's accounts can read, such as the [world] data directory, and point the [tls] setting that named it at that copy, " + state_unchanged
	case move.configured && move.frozen != "":
		restore = fmt.Sprintf("check \"%s\", the copy Mochi World made of what it held, then copy that back from an elevated command prompt, which makes Administrators its owner, with: copy \"%s\" \"%s\"", move.frozen, move.frozen, move.path)
	case move.configured:
		restore = fmt.Sprintf("%swrite %s anew from an elevated command prompt, which makes Administrators its owner, with what it should hold, %s", state_uncopied(move), move.path, state_unchanged)
	}
	yours := "if you put it there yourself"
	if move.directory {
		yours = "if it is yours"
	}
	return state_refuse(move.path, reason, fmt.Sprintf("Mochi World moved it into %s, which only SYSTEM, Administrators and the server's accounts can change: delete it with: %s; or %s, %s; then start Mochi World", places[0], deletes[0], yours, restore))
}

// state_unchanged is why a remedy never copies what the server moved out:
// moved, it keeps its owner, its own list and every handle open to it.
const state_unchanged = "never copying what was moved, which the account that made it can still change"

// state_uncopied says why move has no copy the server made of it in its
// place, where it says: another process held it open for writing, so it
// could not be read whole (ini_frozen); else nothing.
func state_uncopied(move *state_refused) string {
	if move.held {
		return "another process held it open for writing, so no copy of it could be made: "
	}
	return ""
}

// state_deleting is the command that deletes place, a directory the server
// made for what it moved, and all it holds: cmd's rmdir, which removes a
// link it meets as itself, through cmd /c, so a PowerShell prompt runs it
// as cmd does.
func state_deleting(place string) string {
	return fmt.Sprintf("cmd /c rmdir /s /q \"%s\"", place)
}

// state_sheltered is the start of the name of the directory state_shelter
// makes; the rest is random.
const state_sheltered = "mochi-world-removed-"

// state_shelter is the path of a directory, in way.handle beside the state
// directory, that what a refusal moves out of it goes into: one made before,
// found by its name, state_sheltered and the rest, and its own list, as
// state_survey finds what a first lock left: a directory, not a reparse
// point, owned by an account judge trusts, protected from inheriting and
// carrying exactly the list state_shelter gives it, state_unfinished's with
// the state_removing mark, which no other account can give it, nor any other
// Mochi program lays down beside it. Otherwise a new one, made with
// that list through way.handle, and a random name, so another account cannot
// make it first. The list lets in SYSTEM, Administrators and the server's
// accounts alone, so no other account can make anything in it, nor change
// what is moved into it. It answers the holding directory open, and its
// path. The operator deletes it once done with what it holds.
func state_shelter(files state_files, way state_way, accounts []string, trusted func(string) bool) (uintptr, string, error) {
	descriptor := state_unfinished(accounts, state_removing)
	target, err := files.target(descriptor)
	if err != nil {
		return 0, "", err
	}
	lister, err := files.reopen(way.handle, way.path, state_control|state_reading)
	if err != nil {
		return 0, "", err
	}
	listed, err := files.list(lister, way.path)
	files.close(lister)
	if err != nil {
		return 0, "", err
	}
	for _, entry := range listed {
		if entry.attributes&ini_directory == 0 || entry.attributes&ini_reparse != 0 || !strings.HasPrefix(strings.ToLower(entry.name), state_sheltered) {
			continue
		}
		node, err := files.open(way.handle, entry.name, state_control)
		if err != nil {
			continue // removed since it was listed, or not the server's, which opens
		}
		object, err := files.read(node, state_join(way.path, entry.name), true)
		if err == nil && state_sheltering(object, target, trusted) {
			return node, state_join(way.path, entry.name), nil
		}
		files.close(node)
	}
	return state_made(files, way.handle, way.path, state_sheltered, descriptor)
}

// state_sheltering reports whether object, read of an entry called as
// state_shelter names them, is a holding directory it made: a directory, not
// a reparse point, owned by an account trusted trusts, carrying target, the
// list it gives one.
func state_sheltering(object state_object, target state_object, trusted func(string) bool) bool {
	return object.attributes&ini_directory != 0 && object.attributes&ini_reparse == 0 && trusted(object.owner) && state_locked(object, target)
}

// state_made makes a directory in parent, open as path, named stem and a
// random name (state_unique), with descriptor, and answers its handle and
// path. A name taken, by another account or by one made before, is passed
// over for another.
func state_made(files state_files, parent uintptr, path string, stem string, descriptor string) (uintptr, string, error) {
	random := state_unique()
	for attempt := range 8 {
		name := stem + random
		if attempt > 0 {
			name += "-" + strconv.Itoa(attempt)
		}
		node, err := files.make(parent, name, state_control, descriptor)
		if errors.Is(err, fs.ErrExist) {
			continue
		} else if err != nil {
			return 0, "", fmt.Errorf("make %s: %w", state_join(path, name), err)
		}
		return node, state_join(path, name), nil
	}
	return 0, "", fmt.Errorf("make a directory in %s: every name tried was taken", path)
}

// state_opening is state_failure for err, met opening name, path, relative to
// parent, listed with attributes, 0 when it was not listed. What it is is read
// first, when the listing did not say, through an open asking only for its
// attributes, which a directory's list right grants whatever its own
// permissions say, so that a reparse point is known as one; then its owner
// and list through a handle opened again to read them alone.
func state_opening(files state_files, parent uintptr, name string, path string, attributes uint32, err error, judge state_judge) error {
	if attributes == 0 {
		if node, failure := files.open(parent, name, 0); failure == nil {
			if object, failure := files.read(node, path, false); failure == nil {
				attributes = object.attributes
			}
			files.close(node)
		}
	}
	return state_failure(files, func() (state_object, error) {
		node, err := files.open(parent, name, state_control)
		if err != nil {
			return state_object{}, err
		}
		defer files.close(node)
		return files.read(node, path, true)
	}, path, attributes, "open", err, judge)
}

// state_acting is state_failure for err, met doing what doing says to node,
// path, read through node.
func state_acting(files state_files, node uintptr, path string, doing string, err error, judge state_judge) error {
	return state_failure(files, func() (state_object, error) { return files.read(node, path, true) }, path, 0, doing, err, judge)
}

// state_clear deletes everything below node, a directory open as path, each
// entry as itself, never following a link: a directory, whatever reparse
// point it carries, is emptied and then deleted. What it clears is the old
// directory a first lock replaced, once all the server keeps was carried out
// of it: only what was named as the marker, which the new directory has of
// its own, and anything another account put there meanwhile, are left.
func state_clear(files state_files, node uintptr, path string, judge state_judge) error {
	listed, err := files.list(node, path)
	if err != nil {
		return err
	}
	before := state_gathering(judge)
	for _, entry := range listed {
		if err := state_halt(); err != nil {
			return err
		}
		inner := state_join(path, entry.name)
		access := uint32(state_control | state_delete)
		if entry.attributes&ini_directory != 0 {
			access |= state_reading
		}
		child, err := files.open(node, entry.name, access)
		if errors.Is(err, fs.ErrNotExist) {
			continue // removed since it was listed
		} else if err != nil {
			if err = state_evicted(judge, state_opening(files, node, entry.name, inner, entry.attributes, err, judge), node, entry.name, inner); err != nil {
				return err
			}
			continue
		}
		if entry.attributes&ini_directory != 0 {
			err = state_clear(files, child, inner, judge)
		}
		if err == nil {
			if err = files.remove(child); err != nil {
				err = state_acting(files, child, inner, "delete", err, judge)
			}
		}
		files.close(child)
		if err = state_evicted(judge, err, node, entry.name, inner); err != nil {
			return err
		}
	}
	return state_pending(judge, before)
}

// state_close readies the old directory a first lock replaces, node, open as
// path, for its contents to be carried out (state_swap): everything below it
// is judged by state_explicit and state_linked, and each directory, once it
// is judged, given state_descriptor's list for accounts alone, protected from
// inheriting, so no other account can make anything more in it by name, nor
// open it. Nothing is passed down: each file keeps the entries it had before
// the lock, inherited ones too, so one moved in from a tree that let other
// accounts change it is refused here and at every start until it is put
// right, however often the start is interrupted, rather than passing once the
// lock had made its entries the lock's. A handle another account opened
// before keeps what it was given until it is closed, which restarting the
// computer does.
func state_close(files state_files, node uintptr, path string, accounts []string, judge state_judge) error {
	listed, err := files.list(node, path)
	if err != nil {
		return err
	}
	before := state_gathering(judge)
	for _, entry := range listed {
		if err := state_halt(); err != nil {
			return err
		}
		inner := state_join(path, entry.name)
		directory := entry.attributes&ini_directory != 0 && entry.attributes&ini_reparse == 0
		access := uint32(state_control)
		if directory {
			access |= state_reading | state_permissions
		}
		child, err := files.open(node, entry.name, access)
		if errors.Is(err, fs.ErrNotExist) {
			continue // removed since it was listed
		} else if err != nil {
			if err = state_evicted(judge, state_opening(files, node, entry.name, inner, entry.attributes, err, judge), node, entry.name, inner); err != nil {
				return err
			}
			continue
		}
		err = state_closing(files, child, inner, directory, accounts, judge)
		files.close(child)
		if err = state_evicted(judge, err, node, entry.name, inner); err != nil {
			return err
		}
	}
	return state_pending(judge, before)
}

// state_closing is state_close's judgement of node, an entry open as path,
// listed as a directory when directory is true, and, for a directory, its
// list and what it holds.
func state_closing(files state_files, node uintptr, path string, directory bool, accounts []string, judge state_judge) error {
	object, err := files.read(node, path, true)
	if err != nil {
		return err
	}
	if err := state_explicit(path, object, judge); err != nil {
		return err
	}
	if object.attributes&ini_directory == 0 {
		return nil
	}
	if !directory {
		return state_refuse(path, fmt.Sprintf("refused: %s changed while it was examined", path), "")
	}
	if err := files.seal(node, state_descriptor(accounts)); err != nil {
		return fmt.Errorf("set the permissions of %s: %w", path, err)
	}
	return state_close(files, node, path, accounts, judge)
}

// state_ready readies directory, an absolute Windows path to a state
// directory, through files: the directory holding it is walked to from its
// volume's root, made where missing (state_reach), and kept open; directory is
// opened relative to it and judged (state_summit), refused when it is, is in
// or holds one of bounds' reserved directories (state_reserves), and then
// locked, made locked where missing, or replaced by a new directory made
// locked, and checked (state_settle), all through the handles the walk
// opened, and walked to again (state_confirm). key is the world.conf setting
// it comes from, for a refusal. persistent is false when its volume keeps no
// access lists, and it has nothing to lock. Before the directory is opened,
// the start claims the directory holding it (claim), which another start
// claiming it as well is refused, so two starts never lock or judge the same
// directory at once, whatever the gaps between their holds. The installer's
// own directory, bounds.installed, is never another program's, so what it
// holds is not judged before the lock (state_foreign): a name another
// account put there is judged once it is closed to every other account, with
// a remedy that can then be followed safely.
func state_ready(files state_files, directory string, key string, accounts []string, bounds state_bounds, judge state_judge) (bool, error) {
	way, err := state_reach(files, directory, key, true, false, state_control, judge)
	if err != nil {
		return false, err
	}
	defer files.close(way.handle)
	if !way.object.persistent {
		top, _, err := state_level(files, way.handle, way.name, state_control, true)
		if err != nil {
			return false, fmt.Errorf("open %s: %w", state_join(way.path, way.name), err)
		}
		defer files.close(top)
		object, err := files.read(top, directory, false)
		if err == nil {
			err = state_topmost(directory, key, object, way.path, way.object, judge)
		}
		return false, err
	}
	release, err := files.claim(way.handle, way.path, state_claiming(accounts))
	if errors.Is(err, state_claimed) {
		return true, state_contended(directory)
	} else if err != nil {
		return true, err
	}
	defer release()
	if bounds.installed != "" && strings.EqualFold(directory, bounds.installed) {
		bounds.ours = nil
	}
	judge.moves = &state_movements{files: files, way: way, accounts: accounts, trusted: judge.trusted, privileged: bounds.privileged}
	defer state_closed(judge.moves)
	// What an earlier start moved out beside it but ended before naming
	// refuses this one, named; the next goes on (state_recall).
	if state_recall(judge.moves, judge) {
		return true, state_proclaimed(judge.moves)
	}
	top, object, found, err := state_summit(files, way, directory, key, bounds.privileged, judge)
	if err != nil {
		return true, state_moving(way, directory, key, bounds, judge, err)
	}
	if err := state_reserves(files, way, top, found, key, bounds.reserved); err != nil {
		if found {
			files.close(top)
		}
		return true, err
	}
	top, err = state_settle(files, way, top, object, found, directory, key, accounts, bounds, judge)
	if err != nil {
		return true, fmt.Errorf("cannot secure %s: %w", directory, state_moving(way, directory, key, bounds, judge, err))
	}
	defer files.close(top)
	return true, state_confirm(files, top, directory, key, judge)
}

// state_locking is the access a state directory is opened with to be locked:
// to read its list, list it, change its list and rename it.
const state_locking = state_control | state_reading | state_permissions | state_delete

// state_summit opens directory, the state directory whose last name way.name
// is, relative to way.handle, the directory holding it, as itself, holding it
// so no other start can lock or replace it meanwhile (hold), and judges it
// (state_topmost); found is false, and nothing opened, when it is missing.
// Only a directory never locked, which a first lock renames and deletes, is
// held with the right to delete it: any other is opened again, held without
// that right, as the same object, so that passing a re-lock's list down,
// which Windows does through opens of its own, meets no handle of the
// server's it must share deleting with. One no longer protected once held
// again, changed in between, is refused: going on would take it for a re-lock
// though it needs a first lock, for which it is not held.
func state_summit(files state_files, way state_way, directory string, key string, privileged bool, judge state_judge) (uintptr, state_object, bool, error) {
	top, err := files.hold(way.handle, way.name, state_locking)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, state_object{}, false, nil
	} else if err != nil {
		return 0, state_object{}, false, state_unopened(files, way, directory, privileged, err)
	}
	object, err := files.read(top, directory, true)
	if err == nil {
		err = state_topmost(directory, key, object, way.path, way.object, judge)
	}
	if err == nil && !state_unlocked(object) {
		changed := state_refuse(directory, fmt.Sprintf("refused: %s changed while it was examined", directory), "start Mochi World again")
		var reference state_reference
		if reference, err = files.reference(top, directory); err == nil {
			files.close(top)
			if top, err = files.hold(way.handle, way.name, state_locking&^state_delete); errors.Is(err, fs.ErrNotExist) {
				return 0, state_object{}, false, changed
			} else if err != nil {
				return 0, state_object{}, false, state_unopened(files, way, directory, privileged, err)
			}
			again, failure := files.reference(top, directory)
			if err = failure; err == nil && again != reference {
				err = changed
			}
		}
		if err == nil {
			if object, err = files.read(top, directory, true); err == nil {
				err = state_topmost(directory, key, object, way.path, way.object, judge)
			}
		}
		if err == nil && state_unlocked(object) {
			err = changed
		}
	}
	if err != nil {
		files.close(top)
		return 0, state_object{}, false, err
	}
	return top, object, true, nil
}

// state_unopened is the refusal of directory, a state directory the walk
// found in way.handle as way.name but could not open, for err. Another
// process holding it is said so (state_contended). What one refused is is
// read through an open asking only for its attributes, which the directory
// holding it grants, or failing that from that directory's listing
// (state_attributed): a reparse point is removed as itself, with rmdir, the
// operator having named it. Any other: a start whose account is neither
// SYSTEM nor an elevated administrator, privileged false, may be one the
// lock does not grant, so the remedy is to run it as the service, or
// elevated, and never to remove it, which would lose world.id and the ACME
// keys. A start that is either can open anything a lock made, so the
// directory was changed since by its owner, or made by another account
// first, with a list keeping the server out so its owner is never read:
// it is moved out by the server (state_expel), never given another owner or
// list, which would keep the object and any handle its maker opened, and
// the next start makes a new one, locked.
func state_unopened(files state_files, way state_way, directory string, privileged bool, err error) error {
	switch {
	case files.held(err):
		return state_contended(directory)
	case !files.denied(err):
		return fmt.Errorf("open %s: %w", directory, err)
	}
	if attributes := state_attributed(files, way, directory); attributes&ini_reparse != 0 {
		return state_refuse(directory, fmt.Sprintf("refused: %s is a link or another reparse point the server does not follow", directory), fmt.Sprintf("remove it, as itself, with: rmdir \"%s\", which leaves what it leads to as it is, then start Mochi World", directory))
	}
	if !privileged {
		return state_refuse(directory, fmt.Sprintf("refused: %s cannot be opened by the account Mochi World runs as, which the lock may not grant", directory), "run Mochi World as its service, or elevated, then start it again")
	}
	return state_expel(directory, fmt.Sprintf("refused: %s cannot be opened by SYSTEM or Administrators, as every lock lets them, so another account made it, or its owner changed it", directory))
}

// state_attributed is the attributes of directory, way.name in way.handle,
// read through an open asking for nothing else, or when that is refused from
// a listing of way.handle, opened again to list it; 0 when neither can be
// read.
func state_attributed(files state_files, way state_way, directory string) uint32 {
	if node, err := files.open(way.handle, way.name, 0); err == nil {
		object, err := files.read(node, directory, false)
		files.close(node)
		if err == nil {
			return object.attributes
		}
	}
	lister, err := files.reopen(way.handle, way.path, state_control|state_reading)
	if err != nil {
		return 0
	}
	listed, err := files.list(lister, way.path)
	files.close(lister)
	if err != nil {
		return 0
	}
	for _, entry := range listed {
		if strings.EqualFold(entry.name, way.name) {
			return entry.attributes
		}
	}
	return 0
}

// state_settle locks directory, the state directory top has open, or, when
// found is false, the one to be made there, with way.name in way.handle, and
// returns the handle of the directory then there, which the caller closes;
// top is closed or returned. A directory never locked (state_unlocked) is
// replaced by a new one, made locked (state_swap), so that no handle another
// account opened to it, or to anything below it, before the lock reaches
// anything the server keeps; a missing one is made locked; and the new
// directory a first lock made, which carries its mark, has its lock finished
// (state_begin). Before any of these the directory holding it is looked
// through for what an interrupted first lock left (state_survey): a new
// directory found while the old one is still there, or in place of a missing
// one, is the one the lock goes on with. Any other directory is re-locked in
// place (state_secure).
func state_settle(files state_files, way state_way, top uintptr, object state_object, found bool, directory string, key string, accounts []string, bounds state_bounds, judge state_judge) (uintptr, error) {
	fail := func(err error) (uintptr, error) {
		if found {
			files.close(top)
		}
		return 0, err
	}
	if err := state_halt(); err != nil {
		return fail(err)
	}
	// What the old directory holds now is judged as it is before anything
	// changes, as much when an interrupted first lock is gone on with as when
	// one starts.
	if found && state_unlocked(object) {
		if err := state_foreign(files, top, directory, key, bounds, judge); err != nil {
			return fail(err)
		}
	}
	successor, called := uintptr(0), ""
	if !found || state_first(object) {
		var err error
		if successor, called, err = state_survey(files, way, judge); err != nil {
			return fail(err)
		}
	}
	switch {
	case successor != 0 && !found:
		if err := files.rename(successor, way.handle, way.name); err != nil {
			err = state_moved(files, successor, state_join(way.path, called), directory, err, judge)
			files.close(successor)
			return 0, err
		}
		return state_begin(files, successor, directory, key, accounts, judge)
	case successor != 0 && state_unlocked(object):
		return state_swap(files, way, top, successor, called, directory, key, accounts, judge)
	case successor != 0:
		files.close(successor) // the lock it was made for went on with another
	}
	if !found {
		made, err := files.make(way.handle, way.name, state_locking, state_unfinished(accounts, state_beginning))
		if errors.Is(err, fs.ErrExist) {
			return 0, state_contended(directory)
		} else if err != nil {
			return 0, fmt.Errorf("create %s: %w", directory, err)
		}
		if err := state_keep(files, made, directory, judge); err != nil {
			files.close(made)
			return 0, err
		}
		if err := state_rejudged(files, way, key, judge); err != nil {
			files.close(made)
			return 0, err
		}
		return state_begin(files, made, directory, key, accounts, judge)
	}
	if state_unlocked(object) {
		called = way.name + state_successor + state_unique()
		made, err := files.make(way.handle, called, state_locking, state_unfinished(accounts, state_beginning))
		if err != nil {
			return fail(fmt.Errorf("create %s: %w", state_join(way.path, called), err))
		}
		if err := state_keep(files, made, state_join(way.path, called), judge); err != nil {
			files.close(made)
			return fail(err)
		}
		if err := state_rejudged(files, way, key, judge); err != nil {
			files.close(made)
			return fail(err)
		}
		return state_swap(files, way, top, made, called, directory, key, accounts, judge)
	}
	if state_mark(object) == state_begun {
		return state_begin(files, top, directory, key, accounts, judge)
	}
	if err := state_secure(files, top, directory, key, accounts, bounds, judge); err != nil {
		return fail(err)
	}
	return top, nil
}

// state_begin finishes the lock of directory, a new directory a first lock
// made, open as top, which carries that lock's mark: the marker made, its top
// level checked and the tree judged, though only the server has put anything
// in it, and the lock's own list put on it alone (state_sealed). It returns
// top, or closes it on a failure.
func state_begin(files state_files, top uintptr, directory string, key string, accounts []string, judge state_judge) (uintptr, error) {
	err := state_halt()
	if err == nil {
		err = state_judged(judge,
			func() error { return state_keep(files, top, directory, judge) },
			func() error { return state_check(files, top, directory, key, judge) },
			func() error { return state_tree(files, top, directory, judge) })
	}
	if err == nil {
		err = state_halt()
	}
	if err == nil {
		err = state_sealed(files, top, directory, accounts)
	}
	if err != nil {
		files.close(top)
		return 0, err
	}
	return top, nil
}

// state_survey looks in way.handle, the directory holding a state directory
// named way.name, listed through a handle opened again from it, since the
// walk opens it only to read its list, for what a first lock interrupted
// there left: a new
// directory, named way.name and state_successor, which it returns open, with
// its name, and old directories, named way.name and state_aside, which it
// clears and deletes (state_clear). Each is known as the server's only by
// its own list, which no other account can give it: a directory, owned by an
// account judge trusts, protected from inheriting, and carrying a first
// lock's mark for a new one, or for an old one the mark a first lock gives
// it once everything it held is carried out (state_draining); an old
// directory still carrying the mark it has while it holds the server's
// files, renamed by someone else, is left as it is. Each is read first
// through a handle that asks only to read its list, which no other open
// keeps out, and anything else so named, made by another account, or that
// cannot be opened or read, is left as it is. One that is the server's is
// opened again and held (hold), so two starts cannot go on with it at once.
// It returns 0 when there is no new directory.
func state_survey(files state_files, way state_way, judge state_judge) (uintptr, string, error) {
	lister, err := files.reopen(way.handle, way.path, state_control|state_reading)
	if err != nil && files.held(err) {
		return 0, "", state_contended(way.path)
	} else if err != nil {
		return 0, "", fmt.Errorf("open %s: %w", way.path, err)
	}
	listed, err := files.list(lister, way.path)
	files.close(lister)
	if err != nil {
		return 0, "", err
	}
	successor, called := uintptr(0), ""
	fail := func(err error) (uintptr, string, error) {
		if successor != 0 {
			files.close(successor)
		}
		return 0, "", err
	}
	for _, entry := range listed {
		lowered, stem := strings.ToLower(entry.name), strings.ToLower(way.name)
		fresh, old := strings.HasPrefix(lowered, stem+state_successor), strings.HasPrefix(lowered, stem+state_aside)
		if !fresh && !old || entry.attributes&ini_directory == 0 {
			continue
		}
		path := state_join(way.path, entry.name)
		node, err := files.open(way.handle, entry.name, state_control)
		if err != nil {
			continue // removed since it was listed, or not the server's, which opens
		}
		object, err := files.read(node, path, true)
		files.close(node)
		ours := err == nil && object.attributes&ini_directory != 0 && object.attributes&ini_reparse == 0 && judge.trusted(object.owner) && object.protected && !object.null
		mark := state_mark(object)
		if !ours || !(fresh && successor == 0 && mark == state_begun || old && mark == state_drained) {
			continue
		}
		node, err = files.hold(way.handle, entry.name, state_locking)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil && files.held(err) {
			return fail(state_contended(path))
		} else if err != nil {
			return fail(fmt.Errorf("open %s: %w", path, err))
		}
		if fresh {
			successor, called = node, entry.name
			continue
		}
		err = state_clear(files, node, path, judge)
		if err == nil {
			if err = files.remove(node); err != nil {
				err = state_acting(files, node, path, "delete", err, judge)
			}
		}
		files.close(node)
		if err != nil {
			return fail(err)
		}
	}
	return successor, called, nil
}

// state_contended is the refusal of path, which another process keeps the
// server from locking or replacing: holding it open, or making it as the
// server made it, as another start of the server would, or a program whose
// current directory it is.
func state_contended(path string) error {
	return state_refuse(path, fmt.Sprintf("refused: %s is held open by another process, such as another start of Mochi World, or a command prompt or other program whose current directory it is", path), "stop or close that, or restart the computer, then start Mochi World")
}

// state_claimed is what claim answers while another start of the server has
// claimed the same directory.
var state_claimed = errors.New("claimed by another start of Mochi World")

// state_claiming is the access list of what claim makes to claim a directory:
// SYSTEM, Administrators and the server's accounts may use it, and no other
// account can open it, to hold it from a start.
func state_claiming(accounts []string) string {
	descriptor := "D:P(A;;GA;;;SY)(A;;GA;;;BA)"
	for _, account := range state_accounts(accounts) {
		descriptor += "(A;;GA;;;" + account + ")"
	}
	return descriptor
}

// state_swap replaces old, a state directory never locked, open as
// directory, whose last name is way.name in way.handle, with successor, the
// new directory a first lock made beside it, named called, locked as it was
// made, holding the marker: so that no handle another account opened before
// the lock, to the directory or to anything in it, reaches what the server
// keeps there from now on. old is given the mark of the directory being
// replaced, on its own list, protected from inheriting, so no other account
// can open it by name, and closed level by level and judged (state_close);
// what it holds is carried into successor as new objects (state_carry), all
// but what is named as the marker, which successor has of its own; old is
// given the mark of a directory emptied, renamed aside, to way.name and
// state_aside, and successor put at way.name; and old, with anything another
// account put there meanwhile through a handle opened before, cleared and
// deleted. Between the steps, and before each entry, a stop the server was
// asked for ends it (state_halt). successor's lock is then
// finished (state_begin), and it returned. A handle another process holds to
// old, or to anything in it, that does not let it be renamed or deleted
// stops the start: restarting the computer closes it. A start interrupted at
// any point is finished by the next (state_survey): old, carrying its mark,
// and successor, carrying its own, are found again, and each entry is in one
// of them, or, for a file, in both, the copy deleted and made again since it
// is not known to be whole. old and successor are closed or returned.
func state_swap(files state_files, way state_way, old uintptr, successor uintptr, called string, directory string, key string, accounts []string, judge state_judge) (uintptr, error) {
	fresh := state_join(way.path, called)
	err := files.seal(old, state_unfinished(accounts, state_discarding))
	if err != nil {
		err = fmt.Errorf("set the permissions of %s: %w", directory, err)
	}
	if err == nil {
		err = state_close(files, old, directory, accounts, judge)
	}
	if err == nil {
		err = state_emptied(files, old, directory, successor, fresh, judge)
	}
	err = state_restarting(err)
	if err == nil {
		err = state_halt()
	}
	if err == nil {
		if err = files.seal(old, state_unfinished(accounts, state_draining)); err != nil {
			err = fmt.Errorf("set the permissions of %s: %w", directory, err)
		}
	}
	aside := way.name + state_aside + state_unique()
	if err == nil {
		if err = files.rename(old, way.handle, aside); err != nil {
			err = state_acting(files, old, directory, "rename", err, judge)
		}
	}
	if err == nil {
		if err = files.rename(successor, way.handle, way.name); err != nil {
			err = state_moved(files, successor, fresh, directory, err, judge)
		}
	}
	if err == nil {
		gone := state_join(way.path, aside)
		if err = state_clear(files, old, gone, judge); err == nil {
			if err = files.remove(old); err != nil {
				err = state_acting(files, old, gone, "delete", err, judge)
			}
		}
	}
	files.close(old)
	if err != nil {
		files.close(successor)
		return 0, err
	}
	return state_begin(files, successor, directory, key, accounts, judge)
}

// state_emptied carries everything old, open as directory, holds into
// successor, open as fresh (state_carry). What is named as the marker,
// whatever case its name is spelled in, is not carried, since successor has
// its own: a file there, which holds nothing the server keeps, is deleted with
// old, and a directory there, which may hold anything, is refused as
// state_keep refuses one (state_kept), so nothing in it is lost.
func state_emptied(files state_files, old uintptr, directory string, successor uintptr, fresh string, judge state_judge) error {
	listed, err := files.list(old, directory)
	if err != nil {
		return err
	}
	before := state_gathering(judge)
	for _, entry := range listed {
		if err := state_halt(); err != nil {
			return err
		}
		path := state_join(directory, entry.name)
		node, err := files.open(old, entry.name, state_control|state_reading|state_delete)
		if errors.Is(err, fs.ErrNotExist) {
			continue // removed since it was listed
		} else if err != nil {
			if err = state_evicted(judge, state_opening(files, old, entry.name, path, entry.attributes, err, judge), old, entry.name, path); err != nil {
				return err
			}
			continue
		}
		if strings.EqualFold(entry.name, state_marker) {
			object, err := files.read(node, path, true)
			if err == nil {
				err = state_kept(path, object)
			}
			files.close(node)
			if err = state_evicted(judge, err, old, entry.name, path); err != nil {
				return err
			}
			continue
		}
		err = state_carry(files, node, path, successor, fresh, entry.name, judge)
		files.close(node)
		if err = state_evicted(judge, err, old, entry.name, path); err != nil {
			return err
		}
	}
	return state_pending(judge, before)
}

// state_moved is the refusal for err, met renaming node, open as path, to
// directory: another process made something there meanwhile, which the
// rename never replaces, or state_failure's.
func state_moved(files state_files, node uintptr, path string, directory string, err error, judge state_judge) error {
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("refused: %s was made by another process as the server put its locked directory, %s, in its place; remove it, then start Mochi World", directory, path)
	}
	return state_acting(files, node, path, "rename", err, judge)
}

// state_bounds is what a state directory is judged against before anything
// changes: reserved, the directories it must not be, be in or hold
// (state_reserves), ours, which reports whether a name at its top level is
// one the server writes there (state_written), nil when every name is, and
// installed, the installer's own directory, judged as if every name were.
type state_bounds struct {
	reserved   []state_reserved
	ours       func(string) bool
	installed  string // the directory the installer makes, as state_ready is given it
	privileged bool   // the account running is SYSTEM or an elevated administrator (state_privileged)
}

// state_reserved is a directory a state directory must keep clear of, path,
// its \\?\ name, as Windows names it, name, how a refusal names it, and
// reach, how far it reaches: state_itself, state_inside, state_profiles,
// state_overlap or state_holding.
type state_reserved struct {
	path  string
	name  string
	reach int
}

// How far a state_reserved reaches: the directory alone; it and everything
// below it; it and each directory directly in it, as the profiles directory
// holds each account's; it, everything below it, and every directory holding
// it; and it and every directory holding it.
const (
	state_itself = iota
	state_inside
	state_profiles
	state_overlap
	state_holding
)

// state_destination is where the reparse point whose REPARSE_DATA_BUFFER is
// data, as FSCTL_GET_REPARSE_POINT reads it, leads: for a junction, a folder
// a volume is mounted in, or a symbolic link naming an absolute path, the
// root of that path, a drive's (C:\) or a volume's by its GUID
// (\\?\Volume{...}\), and the names below it; for a symbolic link relative to
// where it is, root "" and the names of the path it gives, . and .. among
// them (state_resolved). valid is false for anything else: another kind, a
// share's path, which a start does not walk to over the network, a name
// holding a separator of the wrong kind, or data too short for what it says
// it holds.
func state_destination(data []byte) (string, []string, bool) {
	if len(data) < 16 {
		return "", nil, false
	}
	tag := binary.LittleEndian.Uint32(data[0:4])
	offset, length := int(binary.LittleEndian.Uint16(data[8:10])), int(binary.LittleEndian.Uint16(data[10:12]))
	start, relative := 16, false
	switch tag {
	case state_junction:
	case 0xA000000C: // IO_REPARSE_TAG_SYMLINK
		if len(data) < 20 {
			return "", nil, false
		}
		relative = binary.LittleEndian.Uint32(data[16:20])&0x00000001 != 0 // SYMLINK_FLAG_RELATIVE
		start = 20
	default:
		return "", nil, false
	}
	if length%2 != 0 || start+offset+length > len(data) {
		return "", nil, false
	}
	units := make([]uint16, length/2)
	for index := range units {
		units[index] = binary.LittleEndian.Uint16(data[start+offset+2*index:])
	}
	name := string(utf16.Decode(units))
	if relative {
		if strings.ContainsAny(name, "/:\x00") {
			return "", nil, false
		}
		return "", strings.Split(name, `\`), true
	}
	rest, found := strings.CutPrefix(name, `\??\`)
	root := ""
	switch {
	case !found:
		return "", nil, false
	case len(rest) >= 3 && state_letter(rest[0]) && rest[1] == ':' && rest[2] == '\\':
		root, rest = rest[:3], rest[3:]
	case len(rest) > 7 && strings.EqualFold(rest[:7], "Volume{"):
		end := strings.Index(rest, `}\`)
		if end < 0 {
			return "", nil, false
		}
		root, rest = `\\?\`+rest[:end+2], rest[end+2:]
	default:
		return "", nil, false
	}
	names := []string{}
	for _, part := range strings.Split(rest, `\`) {
		switch part {
		case "":
			continue
		case ".", "..":
			return "", nil, false
		}
		if strings.ContainsAny(part, "/:\x00") {
			return "", nil, false
		}
		names = append(names, part)
	}
	return root, names, true
}

// state_resolved is names, the directories from a root down to the one
// holding a symbolic link, followed by relative, the names of the path the
// link gives relative to where it is: . stays, .. goes up one. valid is false
// for a path that goes above the root, or a name that is not one.
func state_resolved(names []string, relative []string) ([]string, bool) {
	resolved := slices.Clone(names)
	for _, part := range relative {
		switch part {
		case "", ".":
		case "..":
			if len(resolved) == 0 {
				return nil, false
			}
			resolved = resolved[:len(resolved)-1]
		default:
			if state_name(part) != nil {
				return nil, false
			}
			resolved = append(resolved, part)
		}
	}
	return resolved, true
}

// state_write_attributes is FILE_WRITE_ATTRIBUTES, which, as FILE_WRITE_DATA
// does, lets an account set a reparse point on what it has open.
const state_write_attributes = 0x00000100

// state_tied reports whether object, a reparse point on the way to a
// directory a state directory must keep clear of, read as itself, in the
// directory read as above, can only have been made by an account judge
// trusts, so that the walk to that directory may follow it: one judge trusts
// owns it, and neither its own list lets any other account write to it, which
// is all setting a reparse point on a directory takes, set its attributes,
// change its permissions or owner or delete it, nor the directory holding it,
// owned by an account judge trusts too, since an owner may always change a
// list, OWNER RIGHTS's entries among it, let any other account delete or
// rename what it holds. Otherwise another account could have made it, to
// make the reserved directory seem to be wherever it chose, and the path is
// judged as it is spelled.
func state_tied(object state_object, above state_object, judge state_judge) bool {
	if !object.persistent || object.null || !above.persistent || above.null || !judge.trusted(object.owner) || !judge.trusted(above.owner) {
		return false
	}
	_, _, open := state_offending(object, state_write|state_append|state_write_attributes|state_delete|state_permissions|state_ownership, judge)
	_, _, replaced := state_offending(above, state_children, judge)
	return !open && !replaced
}

// state_reserves refuses the state directory way.name in way.handle, open as
// top when found is true, when it is, is in, or holds a directory of
// reserved as that one's reach says, before anything changes: the lock
// passes down through everything below, and a first lock makes it all new,
// so a setting naming the Windows directory, ProgramData, or Mochi's own
// data, would take it from Windows and every other program. It is judged by
// the name Windows gives it, so another spelling of one of them, an 8.3 name
// among them, is refused too: what top has open, or the name of the
// directory holding it, with way.name, when it is to be made.
func state_reserves(files state_files, way state_way, top uintptr, found bool, key string, reserved []state_reserved) error {
	if len(reserved) == 0 {
		return nil
	}
	var final string
	var err error
	if found {
		final, err = files.final(top, way.path)
	} else if final, err = files.final(way.handle, way.path); err == nil {
		final = state_join(final, way.name)
	}
	if err != nil {
		return err
	}
	lowered := strings.ToLower(strings.TrimSuffix(final, `\`))
	for _, place := range reserved {
		other := strings.ToLower(strings.TrimSuffix(place.path, `\`))
		parent := lowered[:max(strings.LastIndex(lowered, `\`), 0)]
		var relation string
		switch {
		case lowered == other:
			relation = "is"
		case place.reach == state_profiles && parent == other:
			relation = "is an account's folder in"
		case (place.reach == state_inside || place.reach == state_overlap) && strings.HasPrefix(lowered, other+`\`):
			relation = "is in"
		case (place.reach == state_overlap || place.reach == state_holding) && strings.HasPrefix(other, lowered+`\`):
			relation = "holds"
		default:
			continue
		}
		return fmt.Errorf("refused: %s %s %s, which the server does not lock; set %s in world.conf to a directory of its own", state_shown(final), relation, place.name, key)
	}
	return nil
}

// state_written reports whether name, at the top level of a state directory,
// is one the server writes there, whatever case it is spelled in: the
// marker, world.id, the service's log, and the ACME cache's account key, a
// certificate for each of hosts, [acme] hosts, with its RSA one and its
// order, and a challenge's token.
func state_written(name string, hosts []string) bool {
	name = strings.ToLower(name)
	switch name {
	case state_marker, "world.id", "mochi-world.log", "acme_account+key", "acme_account.key":
		return true
	}
	if strings.HasSuffix(name, "+http-01") {
		return true
	}
	for _, host := range hosts {
		host = strings.ToLower(host)
		if host != "" && (name == host || name == host+"+rsa" || name == host+"+token") {
			return true
		}
	}
	return false
}

// state_foreign judges directory, a state directory open as top, before its
// lock changes anything, when its top level holds a name bounds.ours says the
// server does not write: its top level (state_check) and its whole tree
// (state_tree), so that a setting naming a directory that holds another
// program's files, or an account's, is refused as it was found, rather than
// once the lock had passed down through it and made what it holds new. Its
// list is still as it was found, whatever it lets other accounts do, so what
// is refused could be a link by the time the operator acts, and no command
// acts safely on what another account may still change: the refusal names
// none, only why, and that the setting should name a directory of its own.
func state_foreign(files state_files, top uintptr, directory string, key string, bounds state_bounds, judge state_judge) error {
	if bounds.ours == nil {
		return nil
	}
	listed, err := files.list(top, directory)
	if err != nil {
		return err
	}
	for _, entry := range listed {
		if bounds.ours(entry.name) {
			continue
		}
		// Nothing is gathered to be moved out: the first refusal is named,
		// with no command.
		alone := judge
		alone.moves = nil
		err := state_check(files, top, directory, key, alone)
		if err == nil {
			err = state_tree(files, top, directory, alone)
		}
		var refused *state_refused
		if errors.As(err, &refused) {
			return state_refuse(refused.path, refused.reason, fmt.Sprintf("%s holds what the server does not write, so no command is named for what it holds: set %s in world.conf to a directory of its own, then start Mochi World", directory, key))
		}
		return err
	}
	return nil
}

// state_confirm refuses directory, a state directory locked through top,
// unless a walk from its volume's root, judging every level as a walk always
// does, now opens the very object top has open: the same volume and file id
// (state_reference). The walk before the lock refuses a directory another
// account may move, and the directories above it are judged the same way, so
// this only confirms that nothing put another directory at its name while
// the lock went on. Once the lock is on, no other account can move it, so a
// walk that reaches it shows the name keeps leading there.
func state_confirm(files state_files, top uintptr, directory string, key string, judge state_judge) error {
	locked, err := files.reference(top, directory)
	if err != nil {
		return err
	}
	moved := fmt.Errorf("refused: %s no longer leads to the directory the server locked, which was moved while the lock went on; put it back where it was, then start Mochi World", directory)
	node, _, err := state_walk(files, directory, key, false, state_control, judge)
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
