// Mochi world: carrying the listing id over from where the state used to live.
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package main

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// state_identity_most is the most of an old world.id that is read: an id, its
// line ending and room for space around it.
const state_identity_most = 64

// state_migrate copies world.id, the listing id, from previous into current
// when data, [world] data, is at its default and current holds none, and
// reports whether it did. Only world.id is carried: what an earlier release
// kept in previous inherits the drive root's entry letting any local account
// change it, so its certificates and ACME account key are left behind for
// autocert to replace. The id is copied only in the form core takes, and core
// keys a listing by the server's peer and its id, so an id planted there can
// only rename this server's own listing. previous is not changed; current is
// the caller's, made and locked before this runs, and an id it holds, or that
// appears in it meanwhile, is kept.
func state_migrate(previous string, current string, data string) (bool, error) {
	if data != "" || previous == "" {
		return false, nil
	}
	id, found := state_identity(filepath.Join(previous, "world.id"))
	if !found {
		return false, nil
	}
	destination := filepath.Join(current, "world.id")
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

// state_identity is the listing id held by the file at path: a regular file of
// at most state_identity_most bytes holding an id listing_parse accepts.
func state_identity(path string) (string, bool) {
	file, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer file.Close()
	status, err := file.Stat()
	if err != nil || !status.Mode().IsRegular() {
		return "", false
	}
	content, err := io.ReadAll(io.LimitReader(file, state_identity_most+1))
	if err != nil || len(content) > state_identity_most {
		return "", false
	}
	return listing_parse(content)
}

// state_trusted reports whether owner, a SID, may own what a Windows state
// directory holds: SYSTEM, the Administrators group, or account, the SID of
// the account the server runs as.
func state_trusted(owner string, account string) bool {
	return owner == "S-1-5-18" || owner == "S-1-5-32-544" || (owner != "" && owner == account)
}

// state_descriptor is the protected DACL the Windows state directories carry:
// full control, inherited by every file and directory beneath, for SYSTEM, the
// Administrators group and user, the SID of the account the server runs as.
// PAI stops ProgramData's permissive entry (BUILTIN\Users: read and create)
// from flowing back in. OWNER RIGHTS is granted only the right to read the
// descriptor, which replaces the right to change it that an owner otherwise
// holds whatever the DACL says, so a local account that made the directory or
// a file in it keeps nothing over it. The account is named because an owner,
// the server's account among them, then holds only what an entry grants: a
// server run as another account would otherwise lock itself out of world.id
// and its certificates.
func state_descriptor(user string) string {
	descriptor := "D:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;RC;;;OW)"
	if user == "" || user == "S-1-5-18" { // LocalSystem is SY
		return descriptor
	}
	return descriptor + "(A;OICI;FA;;;" + user + ")"
}
