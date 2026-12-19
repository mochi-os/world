// Mochi world: Configuration (INI + MOCHI_<SECTION>_<KEY> environment overrides)
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package main

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	goini "gopkg.in/ini.v1"
)

var ini_file *goini.File

// ini_load reads the configuration file. A missing file is not an error — an
// open world server runs usefully on defaults alone — but one that is there
// and cannot be read or parsed is: running on defaults then drops every
// setting the operator made at once, a bind restricted to one interface back
// to all of them and a certificate back to the ephemeral one, behind a
// process that looks healthy. When path is installer, the configuration the
// installer's service is started with, any local account may create it while
// it is missing, so check, ini_check, refuses it first; a file check finds
// missing is not read even if one has appeared since.
func ini_load(path string, installer string, check func(string) error) error {
	if ini_installed(path, installer) {
		if err := check(path); errors.Is(err, fs.ErrNotExist) {
			info("configuration %s not found, using defaults", path)
			return nil
		} else if err != nil {
			return err
		}
	}
	// No inline comments, as core reads mochi.conf: a ';' or '#' within a
	// value, a path such as D:\Mochi #2\world, is part of it, not the start of
	// a comment that would silently cut it short.
	file, err := goini.LoadSources(goini.LoadOptions{IgnoreInlineComment: true}, path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			info("configuration %s not found, using defaults", path)
			return nil
		}
		return fmt.Errorf("configuration %s: %w", path, err)
	}
	ini_file = file
	return nil
}

// ini_seed creates the configuration at path from the default the installer
// ships beside it, path + ".default", when path is installer and nothing is
// at path; it reports whether it did. The installer replaces the default as
// it likes and never installs world.conf, so the operator's file, edited,
// copied in or restored, is never replaced whatever its dates say. A path the
// operator chose is left alone. Nothing is opened by name before check,
// ini_check, has walked to it: the configuration is checked first, and one
// that is there is left for ini_load. One check refuses stops the start with
// that refusal: check may have moved it out (ini_examine), and the next
// check would find nothing there and start on the defaults, never saying
// what was moved or where. Then the default, which any local account may
// create before the installer writes it, is checked and only then read. Its
// bytes are written whole to ini_temporary, synced, and put at path only if
// nothing is there yet (ini_place), so a crash leaves a stray copy rather
// than a configuration half written, and a configuration that appears
// meanwhile is kept. Stray copies earlier starts left are removed first, as
// far as they will go (ini_strays).
func ini_seed(path string, installer string, check func(string) error) (bool, error) {
	if !ini_installed(path, installer) {
		return false, nil
	}
	if err := check(path); err == nil {
		return false, nil // the operator's, which ini_load reads
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	seeded, err := ini_made(path, check)
	if err != nil {
		return false, fmt.Errorf("cannot create %s from %s.default: %w", path, path, err)
	}
	return seeded, nil
}

// ini_made is ini_seed's copy of the default at path + ".default" to path,
// checked first by check; it reports whether it made one.
func ini_made(path string, check func(string) error) (bool, error) {
	err := check(path + ".default")
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil // no default to make it from, or no directory to hold one
	} else if err != nil {
		return false, err
	}
	temporary := ini_temporary(path)
	ini_strays(path)
	content, err := os.ReadFile(path + ".default")
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil // removed since it was checked
	} else if err != nil {
		return false, err
	}
	if err := ini_write(temporary, content); err != nil {
		return false, err
	}
	err = ini_place(temporary, path)
	if err != nil {
		_ = os.Remove(temporary)
	}
	if errors.Is(err, fs.ErrExist) {
		return false, nil // made meanwhile, and kept
	} else if err != nil {
		return false, err
	}
	return true, nil
}

// ini_temporary is where ini_seed writes the configuration at path before it
// puts it in place: a name beside it that is not path, fresh at every start
// (state_unique). A fixed name is one any local account may take first in
// the installer's directory, with a directory holding a file that no remove
// takes away, and every start failed until an administrator found it.
func ini_temporary(path string) string {
	return path + ".new-" + state_unique()
}

// ini_strays removes, as it can, the copies earlier starts left beside path
// when they stopped before putting one in place: files named as
// ini_temporary names them, or by the fixed name earlier releases used.
// Anything else at such a name, a directory or a link, is passed over, and so
// is a file that will not go: the copy is written under a fresh name, so
// nothing left there stops a start.
func ini_strays(path string) {
	directory, name := filepath.Split(path)
	entries, err := os.ReadDir(directory)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.Type().IsRegular() && ini_stray(entry.Name(), name) {
			_ = os.Remove(filepath.Join(directory, entry.Name()))
		}
	}
}

// ini_stray reports whether called is a name ini_temporary gives a copy of
// name, or name.new, the one earlier releases gave it, compared without case
// as Windows compares names.
func ini_stray(called string, name string) bool {
	if len(called) < len(name)+len(".new") || !strings.EqualFold(called[:len(name)+len(".new")], name+".new") {
		return false
	}
	suffix := called[len(name)+len(".new"):]
	if suffix == "" {
		return true
	}
	random, found := strings.CutPrefix(suffix, "-")
	data, err := hex.DecodeString(random)
	return found && err == nil && len(data) == 8
}

// ini_write writes content to path, a file it creates, so one already there
// stops it, and syncs it to disk; on any failure the file is removed.
func ini_write(path string, content []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = file.Write(content)
	if err == nil {
		err = file.Sync()
	}
	if closed := file.Close(); err == nil {
		err = closed
	}
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}

// ini_installed reports whether path is installer, the configuration the
// installer's service is started with, "" off Windows: the same absolute path
// without regard to case, as Windows names files, or another spelling of it
// (ini_same), such as an 8.3 name.
func ini_installed(path string, installer string) bool {
	if installer == "" {
		return false
	}
	return strings.EqualFold(ini_absolute(path), ini_absolute(installer)) || ini_same(path, installer)
}

// ini_spelled reports whether path, an absolute Windows path named with -f, is
// installer, absolute too, under another spelling, given final, which opens a
// path as reading it would and gives the \\?\ name Windows gives what it
// opened. It is decided by path's directory, whose name with path's last name
// after it is compared without case as Windows compares names, whether or not
// the file is there, so the installer's configuration is recognised while it
// is still to be made from its default, and a link another account puts at
// its last name, which leads elsewhere, or a file that cannot be opened, is
// still judged as it (ini_check). A directory that cannot be opened for any
// reason but its absence is judged too. What path itself leads to is only a
// further reason to judge it: a link of the operator's elsewhere that leads
// to the installer's file.
func ini_spelled(path string, installer string, final func(string) (string, error)) bool {
	if name, err := final(path); err == nil && state_same(name, installer) {
		return true
	}
	directory, leaf, err := state_parent(path)
	if err != nil {
		return false
	}
	name, err := final(directory)
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist)
	}
	return state_same(state_join(name, leaf), installer)
}

// ini_examine refuses path, an absolute Windows path to world.conf at the
// installer's path, the default beside it, or a [tls] certificate or key,
// which another account may have planted or may change: the directory it is in
// is walked to from its volume's root (state_walk), so nothing on the way can
// send the opens elsewhere, and the file is then opened relative to that
// directory's handle, as itself, and judged through its own handle as the walk
// judges what is on the way, as a file no other account may write to or
// replace (state_step), and refused if it is a directory; when use.secret is
// true, a [tls] key, also as one no other account may read (state_secret). A missing file,
// or directory, is fs.ErrNotExist rather than nothing to refuse, so nothing
// is read from a path another account may fill between this check and the
// read. One another account owns is moved by the server, as itself, through
// the directory's handle, into a directory of its own beside it, made with
// use.accounts' list (state_evicted). It keeps its owner, its own list and
// every handle open to it there, through which its maker could still change
// it, so the server copies what it holds into a new file beside it, which
// takes that directory's list (ini_frozen), and the operator, having checked
// the copy, copies that back, world.conf to its path and a [tls] file into
// use.restore under a name free there (ini_destination), and the start is
// refused (state_announced); a start
// whose account may not move it is told to start as one that may, unless
// use.privileged says it is one. It is moved only where it could have been
// planted, its directory letting an account judge does not trust make files
// there (state_plantable): elsewhere it may be that account's own, a
// setting naming it by mistake, and it is refused with no command, naming
// its owner, and left as it is. A reload while the server runs, use.running,
// moves nothing: the refusal names the owner alone, and the pair loaded
// before is kept.
func ini_examine(files state_files, path string, use ini_examination, judge state_judge) error {
	directory, name, err := state_parent(path)
	if err != nil {
		return err
	}
	handle, above, err := state_walk(files, directory, "", false, state_control, judge)
	if err != nil {
		return ini_along(files, path, err, use, judge)
	}
	defer files.close(handle)
	// What an earlier start moved out beside it but ended before naming
	// refuses this one, named; the next goes on (state_recall). A reload
	// moves nothing and names nothing.
	if !use.running {
		moves := &state_movements{files: files, way: state_way{handle: handle, path: directory}, accounts: use.accounts, trusted: judge.trusted, privileged: use.privileged}
		defer state_closed(moves)
		if state_recall(moves, judge) {
			return state_proclaimed(moves)
		}
	}
	node, err := files.open(handle, name, state_control)
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	defer files.close(node)
	object, err := files.read(node, path, above.persistent)
	if err != nil {
		return err
	}
	if err := state_step(path, "", object, directory, &above, true, judge); err != nil {
		var refused *state_refused
		switch {
		case !errors.As(err, &refused) || !refused.removed:
			// Its own permissions another account may use are refused
			// with a new object as the remedy (ini_replacing).
			if reason := ini_exposed(path, object, judge); reason != "" {
				return ini_kept(files, state_way{handle: handle, path: directory}, path, reason, use, judge)
			}
			return ini_along(files, path, err, use, judge)
		case use.running:
			return state_refuse(path, refused.reason, "")
		case !state_plantable(above, judge) && refused.link:
			return state_refuse(path, refused.reason, state_unlinking(path, object)+", then start Mochi World")
		case !state_plantable(above, judge):
			return state_refuse(path, refused.reason, "Mochi World moves no file another account may keep as its own: "+ini_elsewhere(path, use)+", then start Mochi World")
		}
		refused.served = use.served
		if use.served && use.restore != "" {
			refused.restore = ini_destination(files, use.restore, name, judge)
		}
		judge.moves = &state_movements{files: files, way: state_way{handle: handle, path: directory}, accounts: use.accounts, trusted: judge.trusted, privileged: use.privileged}
		defer state_closed(judge.moves)
		if err := state_evicted(judge, err, handle, name, path); err != nil {
			return err
		}
		refused.frozen, refused.held = ini_frozen(files, judge.moves, refused.place, name)
		return state_proclaimed(judge.moves)
	}
	// Other names are judged once the owner is: a hard link has the owner
	// of the file it names, so another account's linked to world.conf is
	// the operator's, refused where it is, never moved out.
	if object.links > 1 && object.attributes&(ini_directory|ini_reparse) == 0 {
		return ini_kept(files, state_way{handle: handle, path: directory}, path, fmt.Sprintf("refused: %s has other names (hard links)", path), use, judge)
	}
	// state_step has refused a link or other reparse point, and a file with
	// other names has returned above; what is left to refuse is a directory.
	if object.attributes&ini_directory != 0 {
		return fmt.Errorf("refused: %s is a directory", path)
	}
	if use.secret {
		var refused *state_refused
		if err := state_secret(path, object, judge); errors.As(err, &refused) {
			return state_refuse(path, refused.reason, ini_replacing(files, path, use, judge)+", then start Mochi World")
		} else if err != nil {
			return err
		}
	}
	return nil
}

// ini_along is err, ini_examine's refusal of path, a [tls] file (use.served),
// when what err refuses is a directory on the way to it or the one holding
// it rather than the file: its reason alone, which names the directory and
// its owner or the entry another account may use, with the remedy of a copy
// of the file kept where only the server's accounts can change it
// (ini_replacing). Never the walk's own remedy, which renames aside and makes
// again, or takes entries off, a directory another account may own: an
// operator keeps a certificate in a folder of their own, a user's profile
// among them. Any other err is returned as it is; world.conf is judged only
// at the installer's path, which no other account's directory holds.
func ini_along(files state_files, path string, err error, use ini_examination, judge state_judge) error {
	if !use.served {
		return err
	}
	var refused *state_refused
	var entitlement *state_entitlement
	switch {
	case errors.As(err, &refused) && !strings.EqualFold(refused.path, path):
		return state_refuse(refused.path, refused.reason, ini_replacing(files, path, use, judge)+", then start Mochi World")
	case errors.As(err, &entitlement) && !strings.EqualFold(entitlement.path, path):
		return state_refuse(entitlement.path, entitlement.reason, ini_replacing(files, path, use, judge)+", then start Mochi World")
	}
	return err
}

// ini_exposed is the reason path, a configured file judge's accounts own,
// given object, what was read of it, is refused for its own permissions:
// none at all, or an entry letting another account write to it, append to
// it, delete it, or change its permissions or owner, as state_step judges
// it; "" when they are not why. A reparse point is refused as one.
func ini_exposed(path string, object state_object, judge state_judge) string {
	if object.attributes&ini_reparse != 0 || !object.persistent {
		return ""
	}
	return state_exposure(path, object, state_delete|state_permissions|state_ownership|state_write|state_append, judge)
}

// ini_kept is the refusal of path, a configured file the server's accounts
// own, in the directory way names, for reason, its permissions or other
// names, with a new file as the remedy, never the same one with its
// permissions reset, which keeps every handle another account opened to it
// while it could, one to write to it among them, and every other name. A
// [tls] file is copied into the [world] data directory (ini_replacing).
// world.conf and its default are moved by the server, as itself, through
// the directory's handle, into a directory of its own in the holding
// directory beside it, as what another account planted is (state_evicted):
// the account the refusal names may delete it already, and put a junction
// at its name, so the remedy never deletes or renames anything at that
// path, only copies the operator's file back to it from where no other
// account can change it (state_announced).
func ini_kept(files state_files, way state_way, path string, reason string, use ini_examination, judge state_judge) error {
	if use.served {
		return state_refuse(path, reason, ini_replacing(files, path, use, judge)+", then start Mochi World")
	}
	_, name, err := state_parent(path)
	if err != nil {
		return err
	}
	judge.moves = &state_movements{files: files, way: way, accounts: use.accounts, trusted: judge.trusted, privileged: use.privileged}
	defer state_closed(judge.moves)
	refused := &state_refused{path: path, reason: reason, removed: true, configured: true, operator: true}
	if err := state_evicted(judge, refused, way.handle, name, path); err != nil {
		return err
	}
	refused.frozen, refused.held = ini_frozen(files, judge.moves, refused.place, name)
	return state_proclaimed(judge.moves)
}

// ini_frozen copies what a configured file moved into place, in the
// holding directory moves has open, holds, read through a handle to what
// was moved, opened as itself in place, to a new file beside it, name with
// -checked added, which takes place's list, so no other account can change
// it, and answers its path: the original keeps its own list and every
// handle open to it, through which the account the refusal names could
// change it after the operator checked it. "" when what was moved is not a
// regular file, as a junction put at its name before the move, whose copy
// would read what it leads to, or when the copy cannot be made. What was
// moved is read through a handle sharing only reading (freeze), so no
// process writes to it while it is copied, and one still holding it open
// for writing refuses that open; a copy that saw it change all the same
// (copy) is deleted. No copy is made then, and held says so, for the
// refusal to tell the operator (state_uncopied).
func ini_frozen(files state_files, moves *state_movements, place string, name string) (frozen string, held bool) {
	_, called, err := state_parent(place)
	if err != nil {
		return "", false
	}
	within, err := files.open(moves.shelter, called, state_control|state_reading)
	if err != nil {
		return "", false
	}
	defer files.close(within)
	source, err := files.open(within, name, state_control|state_reading)
	if err != nil {
		return "", false
	}
	defer files.close(source)
	if object, err := files.read(source, state_join(place, name), false); err != nil || object.attributes&(ini_directory|ini_reparse) != 0 {
		return "", false
	}
	still, err := files.freeze(source, state_join(place, name), state_reading)
	if err != nil {
		return "", files.held(err)
	}
	defer files.close(still)
	copied := name + "-checked"
	made, err := files.create(within, copied)
	if err != nil {
		return "", false
	}
	err = files.copy(still, made)
	files.close(made)
	if err != nil {
		// Part of a copy is not what was moved, and nothing may name it.
		if partial, err := files.open(within, copied, state_control|state_delete); err == nil {
			_ = files.remove(partial)
			files.close(partial)
		}
		return "", files.held(err)
	}
	return state_join(place, copied), false
}

// ini_replacing is the remedy for path, a [tls] file the server's accounts
// own that ini_examine refuses where it is (ini_kept): copied into the
// [world] data directory locked at this start, use.restore, under a name
// free there (ini_destination), or a directory only the server's accounts
// can read, and the setting pointed at the copy.
func ini_replacing(files state_files, path string, use ini_examination, judge state_judge) string {
	_, name, _ := state_parent(path)
	if use.restore != "" {
		if destination := ini_destination(files, use.restore, name, judge); destination != "" {
			return fmt.Sprintf("copy it into the [world] data directory from an elevated command prompt with: copy \"%s\" \"%s\", check what the copy holds, and point the [tls] setting that named it at the copy", path, destination)
		}
	}
	return "copy it from an elevated command prompt into a directory only SYSTEM, Administrators and the server's accounts can read, check what the copy holds, and point the [tls] setting that named it at the copy"
}

// ini_renewal is how path, world.conf or its default, is replaced by a new
// file where it is: renamed aside, to a name the server chooses, and copied
// back from an elevated command prompt, which makes Administrators the
// copy's owner, and the copy checked, since what it held could be changed
// through a handle opened before until it was copied.
func ini_renewal(path string) string {
	directory, name, _ := state_parent(path)
	aside := name + "-replaced-" + state_unique()
	return fmt.Sprintf("rename it aside and write a new one from an elevated command prompt, which makes Administrators its owner, never over this one, with: ren \"%s\" \"%s\", then: copy \"%s\" \"%s\", and check what the copy holds", path, aside, state_join(directory, aside), path)
}

// ini_examination is what ini_examine judges a file as, and how what it
// moves out is restored: served for a [tls] file, and secret for its key,
// which no other account may read either; restore, the [world] data
// directory a moved [tls] file is copied into, as state_ready locked it at
// this start (state_secured), "" when it was not, as on a volume that keeps
// no access lists, when the operator is told to choose a directory only the
// server's accounts can read; world.conf goes back to its own path. The
// server's accounts, which the directory a move makes grants; privileged,
// for a start that is SYSTEM or an elevated administrator
// (state_privileged); and running, for a reload while the server runs,
// which moves nothing.
type ini_examination struct {
	served     bool
	secret     bool
	restore    string
	accounts   []string
	privileged bool
	running    bool
}

// ini_elsewhere is what the operator does instead of using path, a
// configured file another account owns that ini_examine leaves as it is, as
// use says what it is: put a file of the operator's own somewhere only the
// server's accounts can read or change, and name it, never copying over
// path, which keeps the other account's object, its owner, list and every
// handle open to it, and empties that account's file into it. A [tls] file
// goes into the [world] data directory locked at this start, use.restore,
// or one the operator restricts. world.conf is judged only at the
// installer's path, and the installer names that path to the service again
// at every upgrade or repair, so it stays there: renamed aside, to a name
// the server chooses, and written anew from what it held as a new file,
// whose content the operator checks, since its maker could still change
// what it held until it was copied. With world.conf.default refused,
// world.conf is written beside it, a new file.
func ini_elsewhere(path string, use ini_examination) string {
	switch {
	case use.served && use.restore != "":
		return fmt.Sprintf("copy a file of your own from an elevated command prompt into the [world] data directory, %s, never over this one, and point the [tls] setting that named it at that copy", use.restore)
	case use.served:
		return "copy a file of your own from an elevated command prompt into a directory only SYSTEM, Administrators and the server's accounts can read, never over this one, and point the [tls] setting that named it at that copy"
	case strings.HasSuffix(strings.ToLower(path), ".default"):
		return fmt.Sprintf("write %s yourself from an elevated command prompt, which makes Administrators its owner, and Mochi World reads it and leaves this one as it is", strings.TrimSuffix(path, path[len(path)-len(".default"):]))
	}
	return ini_renewal(path)
}

// ini_destination is the path in directory, the locked [world] data
// directory, a [tls] file called name is copied back to: name, or name with
// a number added before its extension, the first free there and not a name
// the server writes (state_written), so the copy never meets an entry the
// ACME cache keeps there, which copy would offer to overwrite; "" when the
// directory cannot be walked to, or no such name is free.
func ini_destination(files state_files, directory string, name string, judge state_judge) string {
	handle, _, err := state_walk(files, directory, "", false, state_control, judge)
	if err != nil {
		return ""
	}
	defer files.close(handle)
	extension := filepath.Ext(name)
	stem := strings.TrimSuffix(name, extension)
	for attempt := range 8 {
		candidate := name
		if attempt > 0 {
			candidate = stem + "-" + strconv.Itoa(attempt) + extension
		}
		if state_written(candidate, nil) {
			continue
		}
		node, err := files.open(handle, candidate, 0)
		if err == nil {
			files.close(node)
			continue
		}
		if errors.Is(err, fs.ErrNotExist) {
			return state_join(directory, candidate)
		}
		return ""
	}
	return ""
}

// ini_absolute is path absolute and clean, or only clean when it cannot be
// made absolute.
func ini_absolute(path string) string {
	if absolute, err := filepath.Abs(path); err == nil {
		return absolute
	}
	return filepath.Clean(path)
}

// The Windows file attributes the server reads.
const (
	ini_directory = 0x00000010 // FILE_ATTRIBUTE_DIRECTORY
	ini_reparse   = 0x00000400 // FILE_ATTRIBUTE_REPARSE_POINT
)

// ini_value returns the raw value for section/key, honouring the
// MOCHI_<SECTION>_<KEY> environment override, or "" when unset.
func ini_value(section string, key string) string {
	if v, found := os.LookupEnv("MOCHI_" + strings.ToUpper(section) + "_" + strings.ToUpper(key)); found {
		return v
	}
	if ini_file == nil {
		return ""
	}
	s := ini_file.Section(section)
	if s == nil || !s.HasKey(key) {
		return ""
	}
	return s.Key(key).String()
}

func ini_string(section string, key string, fallback string) string {
	v := ini_value(section, key)
	if v == "" {
		return fallback
	}
	return v
}

func ini_int(section string, key string, fallback int) int {
	v := ini_value(section, key)
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		warn("configuration %s.%s: not a number: %q", section, key, v)
		return fallback
	}
	return n
}

func ini_bool(section string, key string, fallback bool) bool {
	v := strings.ToLower(ini_value(section, key))
	switch v {
	case "":
		return fallback
	case "true", "yes", "on", "1":
		return true
	case "false", "no", "off", "0":
		return false
	default:
		// ini_int warns on a value it cannot read; silence here means a typo
		// like `public = ture` quietly unpublishes the server.
		warn("configuration %s.%s: not a boolean: %q", section, key, v)
		return fallback
	}
}
