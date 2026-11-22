// Mochi world: the Windows state directories' access list and the accounts it
// names, and carrying the listing id over from where the state used to live,
// decided here on every platform so their tests run where the suite does.
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// service_name is the Windows service the installer registers this server as
// (ServiceInstall in build/msi/world.wxs), which svc.Run is handed and whose
// configured account the state directories grant.
const service_name = "mochi-world"

// state_identity_most is the most of an old world.id that is read: an id, its
// line ending and room for space around it.
const state_identity_most = 64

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

// state_trusted reports whether owner, a SID, may own a Windows state
// directory or what it holds: SYSTEM, the Administrators group, or one of
// accounts, the account the server runs as and the one the installed service
// is configured to run as. An object no SID owns is no one's.
func state_trusted(owner string, accounts []string) bool {
	return owner == "S-1-5-18" || owner == "S-1-5-32-544" || (owner != "" && slices.Contains(accounts, owner))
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

// state_refusal is why the server refuses path, a state directory or an entry
// directly in it, or nil when it may use it. key is the world.conf setting a
// directory comes from, and "" for anything else. A reparse point, a junction
// or link, would carry the server's keys wherever it points, and an owner
// state_trusted does not accept keeps rights over what it owns that the lock
// does not take away. owner is the SID and name its account, "" when the SID
// does not resolve.
func state_refusal(path string, key string, reparse bool, owner string, name string, accounts []string) error {
	if reparse && key != "" {
		return fmt.Errorf("refused: %s is a link or a junction; set %s in world.conf to the directory it leads to rather than linking to it", path, key)
	}
	if reparse {
		return fmt.Errorf("refused: %s is a link or a junction", path)
	}
	if state_trusted(owner, accounts) {
		return nil
	}
	account := "no account"
	if owner != "" {
		account = owner
	}
	if name != "" {
		account = name + " (" + owner + ")"
	}
	return fmt.Errorf("refused: %s is owned by %s, not SYSTEM, Administrators or this server's account", path, account)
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

// state_same reports whether final, the path Windows names an open file by,
// is path, the one it was opened by: different when something on the way
// sent the open elsewhere. Windows compares names without case.
func state_same(final string, path string) bool {
	return strings.EqualFold(strings.TrimPrefix(final, `\\?\`), path)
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
