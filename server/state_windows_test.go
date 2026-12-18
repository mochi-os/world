// Mochi world: the Windows state directories' handle-relative primitives, the
// lock's lists, the walk past a junction, and a first lock's replacement and
// recovery, run against a temporary tree through Windows' own calls
// (state_system). Wine runs these with Windows' calls but keeps no access
// lists, so what needs real ones is left to the in-memory tree's tests.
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
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// state_test_wine reports whether the tests run under wine, which keeps no
// access lists of its own: every file is its user's, with entries for SYSTEM,
// that user and Everyone, and a list set is not kept.
func state_test_wine() bool {
	return windows.NewLazySystemDLL("ntdll.dll").NewProc("wine_get_version").Find() == nil
}

// state_test_judge is what the tests through state_system trust, which test
// how the replacement opens, makes, copies and deletes, not the rules: what
// the server trusts, this process's account and the owner its token gives
// what it creates, and under wine Everyone, which wine gives every file an
// entry of its own for, as no Windows volume does.
func state_test_judge(t *testing.T) state_judge {
	t.Helper()
	user, err := state_user()
	if err != nil {
		t.Fatal(err)
	}
	owner, err := state_owner(windows.GetCurrentProcessToken())
	if err != nil {
		t.Fatal(err)
	}
	accounts := []string{user, owner}
	if state_test_wine() {
		accounts = append(accounts, "S-1-1-0")
	}
	return state_judgement(state_accounts(accounts))
}

// state_test_open opens path, a directory, as itself, to list, and to open,
// make and rename in relative to it, closed when the test ends. Wine keeps a
// directory's listing with its handle and gives it again when the listing is
// restarted, where Windows lists the directory afresh, so a test lists
// through a handle of its own each time.
func state_test_open(t *testing.T, path string) uintptr {
	t.Helper()
	handle, err := state_handle(path, windows.READ_CONTROL|windows.FILE_LIST_DIRECTORY)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { windows.CloseHandle(handle) })
	return uintptr(handle)
}

// state_test_identity is the volume's identifier of the file or directory at
// path: another for another object, whatever its name.
func state_test_identity(t *testing.T, path string) uint64 {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer windows.CloseHandle(handle)
	var information windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &information); err != nil {
		t.Fatal(err)
	}
	return uint64(information.FileIndexHigh)<<32 | uint64(information.FileIndexLow)
}

// state_test_names is what directory holds, by name, sorted.
func state_test_names(t *testing.T, directory string) []string {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	slices.Sort(names)
	return names
}

// state_test_holds fails t unless path holds content.
func state_test_holds(t *testing.T, path string, content string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != content {
		t.Errorf("%s holds %q (%v), want %q", path, got, err, content)
	}
}

// state_test_lay makes each of files, by its path below directory, holding
// its content, and the directories on the way.
func state_test_lay(t *testing.T, directory string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(directory, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// state_test_readonly reports whether the file at path is read-only.
func state_test_readonly(t *testing.T, path string) bool {
	t.Helper()
	status, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return status.Mode().Perm()&0o200 == 0
}

// state_test_route makes link a junction to target, an absolute directory: a
// mount point, which any account may make.
func state_test_route(target string, link string) error {
	if err := os.Mkdir(link, 0o755); err != nil {
		return err
	}
	units := func(text string) []uint16 {
		encoded, _ := windows.UTF16FromString(text)
		return encoded[:len(encoded)-1]
	}
	substitute, shown := units(`\??\`+target), units(target)
	names := []byte{}
	for _, unit := range append(append(append(substitute, 0), shown...), 0) {
		names = binary.LittleEndian.AppendUint16(names, unit)
	}
	buffer := binary.LittleEndian.AppendUint32(nil, windows.IO_REPARSE_TAG_MOUNT_POINT)
	buffer = binary.LittleEndian.AppendUint16(buffer, uint16(8+len(names)))
	buffer = binary.LittleEndian.AppendUint16(buffer, 0)
	buffer = binary.LittleEndian.AppendUint16(buffer, 0)                           // where the substitute name starts
	buffer = binary.LittleEndian.AppendUint16(buffer, uint16(2*len(substitute)))   // its length
	buffer = binary.LittleEndian.AppendUint16(buffer, uint16(2*len(substitute)+2)) // where the name shown starts
	buffer = binary.LittleEndian.AppendUint16(buffer, uint16(2*len(shown)))        // its length
	buffer = append(buffer, names...)
	name, err := windows.UTF16PtrFromString(link)
	if err != nil {
		return err
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		os.Remove(link)
		return err
	}
	var returned uint32
	err = windows.DeviceIoControl(handle, windows.FSCTL_SET_REPARSE_POINT, &buffer[0], uint32(len(buffer)), nil, 0, &returned, nil)
	windows.CloseHandle(handle)
	if err != nil {
		os.Remove(link)
		return err
	}
	return nil
}

// TestStateSystemPrimitives: everything below a directory is opened, made,
// created, listed, renamed, copied and deleted through the handle of the
// directory it is in, one entry by its own name, never a path: a missing one
// is fs.ErrNotExist, one made twice fs.ErrExist, and a rename never replaces
// what is there. A rename lands in the directory whose handle it names,
// wherever the process's current directory is: FileRenameInfo through
// SetFileInformationByHandle took the name relative to the current directory,
// which would have put world.id and the ACME keys there, and wine refused it
// the directory's handle. A copy keeps the contents and times, and not the
// read-only attribute; a read-only file is deleted by its handle.
func TestStateSystemPrimitives(t *testing.T) {
	files := state_system{}
	dir := t.TempDir()
	top := state_test_open(t, dir)
	made, err := files.make(top, "sub", state_control|state_reading|state_delete, "")
	if err != nil {
		t.Fatalf("make sub: %v", err)
	}
	// Made, or opened with hold, it is held: no other open may ask to delete
	// or rename it, and it cannot be held while another handle may.
	if other, err := files.open(top, "sub", state_control|state_delete); !files.held(err) {
		if err == nil {
			files.close(other)
		}
		t.Errorf("opening what make holds to delete it: %v, want a sharing violation", err)
	}
	files.close(made)
	held, err := files.hold(top, "sub", state_control|state_delete)
	if err != nil {
		t.Fatalf("hold sub: %v", err)
	}
	if other, err := files.hold(top, "sub", state_control|state_delete); !files.held(err) {
		if err == nil {
			files.close(other)
		}
		t.Errorf("holding sub twice: %v, want a sharing violation", err)
	}
	if other, err := files.open(top, "sub", state_control); err != nil {
		t.Errorf("opening what is held to read it: %v", err)
	} else {
		files.close(other)
	}
	files.close(held)
	sub, err := files.open(top, "sub", state_control|state_reading)
	if err != nil {
		t.Fatal(err)
	}
	defer files.close(sub)
	if again, err := files.make(top, "sub", state_control, ""); !errors.Is(err, fs.ErrExist) {
		if err == nil {
			files.close(again)
		}
		t.Errorf("make sub again: %v, want fs.ErrExist", err)
	}
	for _, name := range []string{"", ".", "..", `sub\file`, "sub/file", "file:stream"} {
		if node, err := files.open(top, name, state_control); err == nil {
			files.close(node)
			t.Errorf("%q is opened relative to its directory", name)
		}
	}
	if _, err := files.open(top, "missing", state_control); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a missing entry: %v, want fs.ErrNotExist", err)
	}
	file, err := files.create(top, "file")
	if err != nil {
		t.Fatalf("create file: %v", err)
	}
	var written uint32
	err = windows.WriteFile(windows.Handle(file), []byte("content"), &written, nil)
	files.close(file)
	if err != nil {
		t.Fatal(err)
	}
	if node, err := files.create(top, "file"); !errors.Is(err, fs.ErrExist) {
		if err == nil {
			files.close(node)
		}
		t.Errorf("creating file again: %v, want fs.ErrExist", err)
	}
	state_test_holds(t, filepath.Join(dir, "file"), "content")
	listed, err := files.list(top, dir)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]uint32{}
	for _, entry := range listed {
		found[entry.name] = entry.attributes
	}
	if len(found) != 2 || found["sub"]&ini_directory == 0 || found["file"]&ini_directory != 0 {
		t.Errorf("the listing is %+v, want sub, a directory, and file", listed)
	}
	if node, err := files.open(top, "file", state_control); err != nil {
		t.Error(err)
	} else {
		object, err := files.read(node, filepath.Join(dir, "file"), true)
		files.close(node)
		if err != nil || object.attributes&(ini_directory|ini_reparse) != 0 || object.links != 1 || !object.persistent {
			t.Errorf("the file reads as %+v (%v)", object, err)
		}
	}

	// The current directory holds a sub of its own, where a name taken
	// relative to it would land. Wine names the directory a handle has open by
	// the path it was opened by, so there sub keeps its name.
	elsewhere := t.TempDir()
	if err := os.Mkdir(filepath.Join(elsewhere, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(elsewhere)
	called := "sub"
	if !state_test_wine() {
		called = "renamed"
		if err := os.Rename(filepath.Join(dir, "sub"), filepath.Join(dir, called)); err != nil {
			t.Fatal(err)
		}
	}
	node, err := files.open(top, "file", state_control|state_delete)
	if err != nil {
		t.Fatal(err)
	}
	err = files.rename(node, sub, "moved")
	files.close(node)
	if err != nil {
		t.Fatalf("rename into the directory's handle: %v", err)
	}
	moved := filepath.Join(dir, called, "moved")
	state_test_holds(t, moved, "content")
	for _, stray := range []string{filepath.Join(elsewhere, "moved"), filepath.Join(elsewhere, "sub", "moved"), filepath.Join(dir, "moved"), filepath.Join(dir, "file")} {
		if _, err := os.Lstat(stray); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("after the rename %s is there: %v", stray, err)
		}
	}
	blocker, err := files.create(top, "blocker")
	if err != nil {
		t.Fatal(err)
	}
	files.close(blocker)
	if blocker, err = files.open(top, "blocker", state_control|state_delete); err != nil {
		t.Fatal(err)
	}
	if err := files.rename(blocker, sub, "moved"); !errors.Is(err, fs.ErrExist) {
		t.Errorf("a rename onto an entry there: %v, want fs.ErrExist", err)
	}
	if err := files.rename(blocker, top, `..\escaped`); err == nil {
		t.Error("a rename to a path is taken")
	}
	files.close(blocker)
	state_test_holds(t, moved, "content")

	// Copied through the two handles, from a read-only file.
	old := time.Date(2021, 3, 4, 5, 6, 7, 0, time.UTC)
	if err := os.Chtimes(moved, old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(moved, 0o444); err != nil {
		t.Fatal(err)
	}
	from, err := files.open(sub, "moved", state_control|state_reading|state_delete)
	if err != nil {
		t.Fatal(err)
	}
	to, err := files.create(top, "copy")
	if err != nil {
		t.Fatal(err)
	}
	err = files.copy(from, to)
	files.close(to)
	if err != nil {
		t.Fatalf("copy: %v", err)
	}
	copied := filepath.Join(dir, "copy")
	state_test_holds(t, copied, "content")
	if status, err := os.Stat(copied); err != nil || !status.ModTime().Equal(old) {
		t.Errorf("the copy's time is %v (%v), want %v", status.ModTime(), err, old)
	}
	if state_test_readonly(t, copied) {
		t.Error("the copy of a read-only file is read-only")
	}
	// Deleted by its handle, read-only. Wine keeps the name until the handle
	// closes.
	err = files.remove(from)
	files.close(from)
	if err != nil {
		t.Errorf("delete a read-only file by its handle: %v", err)
	}
	if _, err := os.Lstat(moved); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the deleted file is still there: %v", err)
	}
	empty, err := files.make(top, "empty", state_control|state_delete, "")
	if err != nil {
		t.Fatal(err)
	}
	err = files.remove(empty)
	files.close(empty)
	if err != nil {
		t.Errorf("delete an empty directory by its handle: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "empty")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the deleted directory is still there: %v", err)
	}
	// A directory made with the lock's list, marked, and that list put on
	// alone, passing nothing down.
	locked, err := files.make(top, "locked", state_locking, state_unfinished(nil, state_beginning))
	if err != nil {
		t.Fatalf("make a directory with the lock's list: %v", err)
	}
	defer files.close(locked)
	if err := files.seal(locked, state_descriptor(nil)); err != nil {
		t.Errorf("seal: %v", err)
	}
	if !state_test_wine() {
		object, err := files.read(locked, filepath.Join(dir, "locked"), true)
		if err != nil || !state_locked(object, state_parsed(state_descriptor(nil))) {
			t.Errorf("the sealed directory carries %+v (%v), want the lock's list", object, err)
		}
	}
	// The marker is made, and one there kept, whatever case its name is in.
	judge := state_test_judge(t)
	if err := state_keep(files, top, dir, judge); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, state_marker), []byte("kept"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := state_keep(files, top, dir, judge); err != nil {
		t.Errorf("the marker made again: %v", err)
	}
	state_test_holds(t, filepath.Join(dir, state_marker), "kept")
	planted := t.TempDir()
	if err := os.Mkdir(filepath.Join(planted, ".KEEP"), 0o755); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(planted, state_marker)
	want := "refused: " + keep + " is a directory, where the server keeps an empty file of that name"
	if err := state_keep(files, state_test_open(t, planted), planted, judge); err == nil || err.Error() != want {
		t.Errorf("a directory named .KEEP: %v, want %q", err, want)
	}
}

// TestStateSystemClaimSquatted: the claim's mutex was named in the global
// namespace after what any account can read of the directory, its volume
// serial and file id, and any account can make a mutex there: one made
// first and held kept every start refused as another start's, and one with a
// list denying SYSTEM let a start go on with no claim. The claim is made in
// a private namespace bounded by Administrators, which no such mutex
// reaches; a second claim of the same directory is still refused. Wine does
// not make private namespaces, so there the second half is skipped.
func TestStateSystemClaimSquatted(t *testing.T) {
	dir := t.TempDir()
	handle, err := state_handle(dir, windows.READ_CONTROL)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(handle)
	reference, err := state_system{}.reference(uintptr(handle), dir)
	if err != nil {
		t.Fatal(err)
	}
	held, done, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(finished)
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		security, _ := windows.SecurityDescriptorFromString("D:(A;;GA;;;WD)")
		attributes := windows.SecurityAttributes{SecurityDescriptor: security}
		attributes.Length = uint32(unsafe.Sizeof(attributes))
		name, _ := windows.UTF16PtrFromString(fmt.Sprintf(`Global\mochi-world-%016x-%x`, reference.serial, reference.number))
		mutex, err := windows.CreateMutex(&attributes, true, name)
		if mutex == 0 {
			t.Errorf("the squatter's mutex: %v", err)
			close(held)
			return
		}
		close(held)
		<-done
		windows.ReleaseMutex(mutex)
		windows.CloseHandle(mutex)
	}()
	<-held
	release, err := state_system{}.claim(uintptr(handle), dir, state_claiming(nil))
	namespace, unsupported := state_namespace()
	if unsupported == nil {
		state_namespaces.close.Call(namespace, 0)
	}
	switch {
	case errors.Is(err, state_claimed):
		t.Errorf("a claim while another program holds a mutex of the name a claim once had: %v", err)
	case unsupported != nil:
		if release != nil {
			release()
		}
		close(done)
		<-finished
		t.Skipf("no private namespace here: %v", unsupported)
	case err != nil:
		t.Errorf("a claim: %v", err)
	default:
		// A second claim of the same directory, as another start's, is
		// refused while the first holds it.
		second := make(chan error)
		go func() {
			again, err := state_system{}.claim(uintptr(handle), dir, state_claiming(nil))
			if again != nil {
				again()
			}
			second <- err
		}()
		if err := <-second; !errors.Is(err, state_claimed) {
			t.Errorf("a second claim: %v, want it refused as claimed", err)
		}
		release()
	}
	close(done)
	<-finished
}

// TestStateSystemReopened: a directory opened only to read its list, as the
// walks open each one, is opened again from its handle to list it, never by
// name; and a path to a reserved directory is walked to through handles, its
// name read from the handle the walk ends on.
func TestStateSystemReopened(t *testing.T) {
	files := state_system{}
	dir := t.TempDir()
	state_test_lay(t, dir, map[string]string{"listed": ""})
	handle, err := state_handle(dir, windows.READ_CONTROL)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(handle)
	lister, err := files.reopen(uintptr(handle), dir, state_control|state_reading)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	listed, err := files.list(lister, dir)
	files.close(lister)
	if err != nil || len(listed) != 1 || listed[0].name != "listed" {
		t.Errorf("listed %+v (%v) through the handle opened again", listed, err)
	}
	final, followed := state_traced(dir, state_test_judge(t))
	want, err := state_location(handle, dir)
	if err != nil {
		t.Fatal(err)
	}
	if !followed || !strings.EqualFold(final, want) {
		t.Errorf("the walk to %s gave %q (%v), want %q", dir, final, followed, want)
	}
	if _, followed := state_traced(filepath.Join(dir, "missing"), state_test_judge(t)); followed {
		t.Error("a walk to a missing directory was followed")
	}
}

// TestIniFrozenRefusesAFileHeldOpenForWriting: what a configured file moved
// held is copied through a handle sharing only reading (freeze), so a file
// another process holds open for writing, which it could change during the
// copy, is not copied, and is told as held, for the refusal to say so; let
// go, it is copied.
func TestIniFrozenRefusesAFileHeldOpenForWriting(t *testing.T) {
	files := state_system{}
	dir := t.TempDir()
	place := filepath.Join(dir, "0")
	state_test_lay(t, place, map[string]string{"world.conf": "[world]\n"})
	moves := &state_movements{files: files, shelter: state_test_open(t, dir)}
	writer, err := os.OpenFile(filepath.Join(place, "world.conf"), os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if frozen, held := ini_frozen(files, moves, place, "world.conf"); frozen != "" || !held {
		t.Errorf("THE POINT: a file held open for writing was copied to %q (held %v), want no copy, told as held", frozen, held)
	}
	if _, err := os.Lstat(filepath.Join(place, "world.conf-checked")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a copy of a file held open for writing was made: %v", err)
	}
	writer.Close()
	if frozen, held := ini_frozen(files, moves, place, "world.conf"); frozen != filepath.Join(place, "world.conf-checked") || held {
		t.Errorf("CONTROL: once let go, the file was copied to %q (held %v)", frozen, held)
	}
	state_test_holds(t, filepath.Join(place, "world.conf-checked"), "[world]\n")
}

// TestStateSystemWritable: where Windows cannot ignore the read-only
// attribute as it deletes, the attribute is cleared first, through a handle
// reopened from the one the delete holds, never by name; the times are kept.
func TestStateSystemWritable(t *testing.T) {
	if state_test_wine() {
		t.Skip("wine refuses to open a read-only file to write its attributes, which Windows allows")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "readonly")
	state_test_lay(t, dir, map[string]string{"readonly": "readonly"})
	old := time.Date(2021, 3, 4, 5, 6, 7, 0, time.UTC)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}
	node, err := state_system{}.open(state_test_open(t, dir), "readonly", state_control|state_delete)
	if err != nil {
		t.Fatal(err)
	}
	defer state_system{}.close(node)
	if err := state_writable(windows.Handle(node)); err != nil {
		t.Fatalf("clear the read-only attribute: %v", err)
	}
	if state_test_readonly(t, path) {
		t.Error("the file is still read-only")
	}
	if status, err := os.Stat(path); err != nil || !status.ModTime().Equal(old) {
		t.Errorf("the file's time is %v (%v), want %v", status.ModTime(), err, old)
	}
	if err := state_writable(windows.Handle(node)); err != nil {
		t.Errorf("a file not read-only: %v", err)
	}
}

// state_test_swap replaces dir\world, as a first lock does, with a new
// directory made beside it as world~new-<unique>, through handles alone
// (state_swap), or goes on with that one when it is there already.
func state_test_swap(t *testing.T, dir string, unique string) error {
	t.Helper()
	files := state_system{}
	user, err := state_user()
	if err != nil {
		t.Fatal(err)
	}
	// The lock names this process's account, so a test run without
	// elevation keeps its own access.
	accounts := []string{user}
	parent := state_test_open(t, dir)
	old, err := files.open(parent, "world", state_locking)
	if err != nil {
		t.Fatal(err)
	}
	called := "world" + state_successor + unique
	successor, err := files.open(parent, called, state_locking)
	if errors.Is(err, fs.ErrNotExist) {
		if successor, err = files.make(parent, called, state_locking, state_unfinished(accounts, state_beginning)); err == nil {
			err = state_keep(files, successor, filepath.Join(dir, called), state_test_judge(t))
		}
	}
	if err != nil {
		files.close(old)
		t.Fatal(err)
	}
	way := state_way{handle: parent, path: dir, name: "world"}
	top, err := state_swap(files, way, old, successor, called, filepath.Join(dir, "world"), "[world] data", accounts, state_test_judge(t))
	if err == nil {
		files.close(top)
	}
	return err
}

// TestStateSystemReplaces: a first lock makes a new directory beside the
// state directory, carries everything the old one holds into it as new
// objects, puts it in the old one's place and deletes the old one, through
// handles alone, so what a handle opened before reads and writes is the old
// objects', never what the server reads or writes later: the directory's
// own as much as its files'. Contents and times are kept, the marker is the
// new directory's own, nothing is left beside it, and the tree it leaves is
// one the tree's judgement passes.
func TestStateSystemReplaces(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "world")
	contents := map[string]string{
		"world.id":                  "id",
		"mochi-world.log":           "log",
		`acme\acme_account+key`:     "key",
		`acme\deep\x`:               "x",
		"~replaced":                 "unrelated",
		"readonly":                  "readonly",
		`acme\deep\Größe ü.txt`:     "named",
		`acme\example.org+rsa.pem`:  "certificate",
		`acme\deep\deeper\deepest`:  "deepest",
		`acme\deep\deeper\another`:  "another",
		`acme\deep\deeper\yet more`: "more",
	}
	state_test_lay(t, dir, contents)
	if err := os.Mkdir(filepath.Join(dir, "acme", "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	identity := filepath.Join(dir, "world.id")
	old := time.Date(2021, 3, 4, 5, 6, 7, 0, time.UTC)
	if err := os.Chtimes(identity, old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, "readonly"), 0o444); err != nil {
		t.Fatal(err)
	}
	// Opened before the lock, sharing everything, as another account's
	// handle from before it would be.
	name, err := windows.UTF16PtrFromString(identity)
	if err != nil {
		t.Fatal(err)
	}
	held, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(held)
	identities := map[string]uint64{}
	for path := range contents {
		identities[path] = state_test_identity(t, filepath.Join(dir, path))
	}
	for _, path := range []string{"", "acme", `acme\deep`, `acme\empty`} {
		identities[path] = state_test_identity(t, filepath.Join(dir, path))
	}
	// The old directory's own marker, spelled otherwise, is not carried.
	if err := os.WriteFile(filepath.Join(dir, ".KEEP"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := state_test_swap(t, root, "replaces"); err != nil {
		t.Fatalf("replace: %v", err)
	}
	if names := state_test_names(t, root); !slices.Equal(names, []string{"world"}) {
		t.Errorf("after the replacement %s holds %q", root, names)
	}
	if names := state_test_names(t, dir); !slices.Equal(names, []string{state_marker, "acme", "mochi-world.log", "readonly", "world.id", "~replaced"}) {
		t.Errorf("after the replacement %s holds %q", dir, names)
	}
	if names := state_test_names(t, filepath.Join(dir, "acme")); !slices.Equal(names, []string{"acme_account+key", "deep", "empty", "example.org+rsa.pem"}) {
		t.Errorf("after the replacement acme holds %q", names)
	}
	for path, content := range contents {
		state_test_holds(t, filepath.Join(dir, path), content)
	}
	state_test_holds(t, filepath.Join(dir, state_marker), "")
	for path, before := range identities {
		if now := state_test_identity(t, filepath.Join(dir, path)); now == before {
			t.Errorf("%q is the object it was before the lock", path)
		}
	}
	if status, err := os.Stat(identity); err != nil || !status.ModTime().Equal(old) {
		t.Errorf("the copy's time is %v (%v), want %v", status.ModTime(), err, old)
	}
	if state_test_readonly(t, filepath.Join(dir, "readonly")) {
		t.Error("the copy of a read-only file is read-only")
	}
	// What the handle from before writes reaches only the old object.
	var count uint32
	if err := windows.WriteFile(held, []byte("planted"), &count, nil); err != nil {
		t.Fatal(err)
	}
	state_test_holds(t, identity, "id")
	if err := state_tree(state_system{}, state_test_open(t, dir), dir, state_test_judge(t)); err != nil {
		t.Errorf("the replaced tree is refused: %v", err)
	}
}

// TestStateSystemRecovers: a start interrupted part way through a first lock
// leaves some entries in the old directory and some in the new one, a file
// perhaps in both; the next carries the rest, copying again a file whose copy
// was not known to be whole and keeping what was carried already, then puts
// the new directory in place and deletes the old one. A start interrupted
// between the two renames leaves the old one aside, which is cleared and
// deleted, whatever it holds, as itself.
func TestStateSystemRecovers(t *testing.T) {
	root := t.TempDir()
	called := "world" + state_successor + "recovers"
	state_test_lay(t, root, map[string]string{
		`world\db\a.txt`:              "a",
		`world\db\b.txt`:              "b, whole",
		called + `\db\b.txt`:          "b, p",
		called + `\db\c.txt`:          "c",
		`world\top.txt`:               "top, whole",
		called + `\top.txt`:           "to",
		`world\logs\x.log`:            "log",
		`world\deep\a\b\c.d`:          "deep",
		called + `\` + state_marker:   "",
		called + `\carried\whole.txt`: "whole",
	})
	if err := state_test_swap(t, root, "recovers"); err != nil {
		t.Fatalf("recover: %v", err)
	}
	dir := filepath.Join(root, "world")
	for path, content := range map[string]string{
		`db\a.txt`:          "a",
		`db\b.txt`:          "b, whole",
		`db\c.txt`:          "c",
		"top.txt":           "top, whole",
		`logs\x.log`:        "log",
		`deep\a\b\c.d`:      "deep",
		`carried\whole.txt`: "whole",
	} {
		state_test_holds(t, filepath.Join(dir, path), content)
	}
	if names := state_test_names(t, dir); !slices.Equal(names, []string{state_marker, "carried", "db", "deep", "logs", "top.txt"}) {
		t.Errorf("after recovering %s holds %q", dir, names)
	}
	// Interrupted between the renames: the old one aside, holding what
	// another account put there, and the new one beside it.
	aside := filepath.Join(root, "world"+state_aside+"earlier")
	if err := os.Rename(dir, aside); err != nil {
		t.Fatal(err)
	}
	state_test_lay(t, aside, map[string]string{`planted\deep\file`: "planted", "file": "planted"})
	files := state_system{}
	parent := state_test_open(t, root)
	node, err := files.open(parent, filepath.Base(aside), state_locking)
	if err != nil {
		t.Fatal(err)
	}
	err = state_clear(files, node, aside, state_test_judge(t))
	if err == nil {
		err = files.remove(node)
	}
	files.close(node)
	if err != nil {
		t.Errorf("clear the old directory: %v", err)
	}
	if names := state_test_names(t, root); len(names) != 0 {
		t.Errorf("after clearing %s holds %q", root, names)
	}
}

// TestStateSystemMarker: the lock's lists read, through Windows' own parse,
// as the in-memory tree's state_parsed reads them, so the tests on that tree
// judge the entries Windows lays down. The unfinished list's marking entry, a
// denying entry of its own for the NULL SID, comes first, and is found
// whichever accounts the list names, its mask saying whose it is: a first
// lock's new directory, a re-lock's, never read as a first lock, or the old
// directory a first lock replaces; the lock's own list carries none.
func TestStateSystemMarker(t *testing.T) {
	account := "S-1-5-21-1004336348-1177238915-682003330-1001"
	for _, accounts := range [][]string{nil, {account}, {account, "S-1-5-80-1661659987-495270483-775816929-3625283894-1544851028"}} {
		for _, descriptor := range []string{state_descriptor(accounts), state_unfinished(accounts, state_beginning), state_unfinished(accounts, state_redoing), state_unfinished(accounts, state_discarding)} {
			got, err := state_system{}.target(descriptor)
			if err != nil {
				t.Fatalf("%s: %v", descriptor, err)
			}
			if want := state_parsed(descriptor); !got.protected || got.null || !slices.Equal(got.entries, want.entries) {
				t.Errorf("%s reads as %+v, protected %v, want %+v", descriptor, got.entries, got.protected, want.entries)
			}
		}
		for mark, c := range map[string]struct {
			mask  uint32
			first bool
		}{state_beginning: {0x001F01FF, true}, state_redoing: {0x00010000, false}, state_discarding: {0x00120116, true}} {
			unfinished, err := state_system{}.target(state_unfinished(accounts, mark))
			if err != nil {
				t.Fatal(err)
			}
			if len(unfinished.entries) == 0 || unfinished.entries[0] != (state_entry{identity: state_null, mask: c.mask, kind: 0x01}) || state_mark(unfinished) != c.mask || state_first(unfinished) != c.first {
				t.Errorf("%v: the list marked %s, %+v, is not marked first with %#x, or reads as a first lock %v", accounts, mark, unfinished.entries, c.mask, !c.first)
			}
		}
		locked, err := state_system{}.target(state_descriptor(accounts))
		if err != nil {
			t.Fatal(err)
		}
		if state_marked(locked) || state_first(locked) {
			t.Errorf("%v: the lock's own list %+v reads as marked, or as a first lock", accounts, locked.entries)
		}
	}
}

// TestStateSystemJunction: a junction is read as itself, through a handle
// opened relative to its directory, as a name surrogate that mounts no
// volume, and the walk refuses it, naming the setting that may lead past it,
// without following it.
func TestStateSystemJunction(t *testing.T) {
	dir := t.TempDir()
	target, link := filepath.Join(dir, "target"), filepath.Join(dir, "link")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := state_test_route(target, link); err != nil {
		t.Skipf("cannot make a junction here: %v", err)
	}
	node, err := state_system{}.open(state_test_open(t, dir), "link", state_control)
	if err != nil {
		t.Fatal(err)
	}
	object, err := state_system{}.read(node, link, true)
	state_system{}.close(node)
	if err != nil || object.attributes&ini_reparse == 0 || object.tag != state_junction || object.mounted {
		t.Errorf("the junction reads as %+v (%v), want a junction that mounts no volume", object, err)
	}
	_, _, err = state_walk(state_system{}, filepath.Join(link, "below"), "[world] data", true, state_control, state_test_judge(t))
	want := "refused: " + link + " is a link or a junction; set [world] data in world.conf to the directory it leads to rather than linking to it"
	if err == nil || err.Error() != want {
		if state_test_wine() || err == nil || !strings.Contains(err.Error(), " lets ") && !strings.Contains(err.Error(), " is owned by ") {
			t.Errorf("a walk past the junction: %v, want %q", err, want)
		} else {
			t.Skipf("this computer's access control lists refuse the way to its temporary directory: %v", err)
		}
	}
	if _, err := os.Lstat(filepath.Join(target, "below")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the walk followed the junction: %v", err)
	}
}

// TestStateSystemRelocates: what the server moves out of a state directory
// is renamed as itself into the place made for it, through the handle of the
// directory holding it, a junction never followed: what it leads to stays
// where it was, holding what it held.
func TestStateSystemRelocates(t *testing.T) {
	files := state_system{}
	dir := t.TempDir()
	target, link := filepath.Join(dir, "target"), filepath.Join(dir, "link")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "kept"), []byte("kept"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "file"), []byte("planted"), 0o644); err != nil {
		t.Fatal(err)
	}
	// One whose own list grants nothing, as a planted one may: the
	// directory's rights to delete what it holds and to list it are all a
	// move asks of it.
	closed := filepath.Join(dir, "closed")
	if err := os.WriteFile(closed, []byte("closed"), 0o644); err != nil {
		t.Fatal(err)
	}
	nothing, err := windows.SecurityDescriptorFromString("D:P")
	if err != nil {
		t.Fatal(err)
	}
	empty, _, err := nothing.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(closed, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, empty, nil); err != nil {
		t.Fatal(err)
	}
	moved := []string{"file", "closed", "target"}
	junction := state_test_route(target, link)
	if junction == nil {
		moved = []string{"file", "closed", "link"}
	} else {
		t.Logf("cannot make a junction here, so a directory is moved instead: %v", junction)
	}
	top := state_test_open(t, dir)
	place, err := files.make(top, "place", state_control|state_reading|state_delete, "")
	if err != nil {
		t.Fatal(err)
	}
	// Each answers what it moved: a file, or a directory, a junction too.
	for _, name := range moved {
		attributes, err := files.relocate(top, name, place)
		if err != nil {
			t.Errorf("relocate %s: %v", name, err)
		}
		if directory := attributes&ini_directory != 0; err == nil && directory != (name != "file" && name != "closed") {
			t.Errorf("relocate %s answered attributes %#x", name, attributes)
		}
	}
	files.close(place)
	if data, err := os.ReadFile(filepath.Join(dir, "place", "file")); err != nil || string(data) != "planted" {
		t.Errorf("the file moved holds %q (%v)", data, err)
	}
	for _, name := range moved {
		if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s is still where it was: %v", name, err)
		}
	}
	if names, err := os.ReadDir(filepath.Join(dir, "place")); err != nil || len(names) != 3 {
		t.Errorf("the place holds %v (%v), want the three moved and nothing from behind the junction", names, err)
	}
	if junction != nil {
		// A directory moves with all it holds.
		if data, err := os.ReadFile(filepath.Join(dir, "place", "target", "kept")); err != nil || string(data) != "kept" {
			t.Errorf("the directory moved holds %q (%v)", data, err)
		}
		return
	}
	if info, err := os.Lstat(filepath.Join(dir, "place", "link")); err != nil || info.Mode()&fs.ModeIrregular == 0 && info.Mode()&fs.ModeSymlink == 0 {
		t.Errorf("the junction moved became %v (%v), want the junction itself", info, err)
	}
	if data, err := os.ReadFile(filepath.Join(target, "kept")); err != nil || string(data) != "kept" {
		t.Errorf("what the junction leads to holds %q (%v), want it as it was", data, err)
	}
}

// TestStateSystemConfirms: an object's reference, its volume's serial number
// and file id, is the same through any handle to it and follows it when it
// is renamed; another object's differs. The walk after the lock reaches the
// directory locked, and once that is moved away, with another directory or
// nothing put at its name, it is refused.
func TestStateSystemConfirms(t *testing.T) {
	files := state_system{}
	dir := t.TempDir()
	world, other := filepath.Join(dir, "world"), filepath.Join(dir, "other")
	for _, path := range []string{world, other} {
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	top := state_test_open(t, dir)
	reference := func(name string) state_reference {
		t.Helper()
		node, err := files.open(top, name, state_control)
		if err != nil {
			t.Fatal(err)
		}
		defer files.close(node)
		found, err := files.reference(node, filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return found
	}
	first, again, another := reference("world"), reference("world"), reference("other")
	if first != again || first == another || first == (state_reference{}) {
		t.Errorf("the references are %v, %v and another directory's %v; want the first two the same and the third another", first, again, another)
	}
	judge := state_test_judge(t)
	locked, _, err := state_walk(files, world, "[world] data", false, state_control|state_reading, judge)
	if err != nil {
		if state_test_wine() || !strings.Contains(err.Error(), " lets ") && !strings.Contains(err.Error(), " is owned by ") {
			t.Fatalf("walk to %s: %v", world, err)
		}
		t.Skipf("this computer's access control lists refuse the way to its temporary directory: %v", err)
	}
	defer files.close(locked)
	if err := state_confirm(files, locked, world, "[world] data", judge); err != nil {
		t.Errorf("a directory where it was locked: %v", err)
	}
	if err := os.Rename(world, filepath.Join(dir, "moved")); err != nil {
		t.Fatal(err)
	}
	if moved := reference("moved"); moved != first {
		t.Errorf("the reference after a rename is %v, want %v", moved, first)
	}
	want := "refused: " + world + " no longer leads to the directory the server locked, which was moved while the lock went on; put it back where it was, then start Mochi World"
	if err := state_confirm(files, locked, world, "[world] data", judge); err == nil || err.Error() != want {
		t.Errorf("nothing at its name: %v, want %q", err, want)
	}
	if err := os.Mkdir(world, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := state_confirm(files, locked, world, "[world] data", judge); err == nil || err.Error() != want {
		t.Errorf("another directory at its name: %v, want %q", err, want)
	}
}

// TestStateSystemOwner: the owner the running token gives what it creates is
// read from the token as a SID, and is what owns a file this process makes.
// Once state_appoint has run, a token that state_appointed would give
// Administrators gives it them: its owner is one the rules trust.
func TestStateSystemOwner(t *testing.T) {
	token := windows.GetCurrentProcessToken()
	before, err := state_owner(token)
	if err != nil {
		t.Fatal(err)
	}
	groups, err := state_groups(token)
	if err != nil {
		t.Fatal(err)
	}
	if err := state_appoint(); err != nil && state_test_wine() {
		t.Skipf("wine does not change a token's owner: %v", err)
	} else if err != nil {
		t.Errorf("appoint: %v", err)
	}
	owner, err := state_owner(token)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := windows.StringToSid(owner); err != nil {
		t.Fatalf("the owner %q is not a SID: %v", owner, err)
	}
	if state_appointed(before, groups) && owner != "S-1-5-32-544" {
		t.Errorf("the token gave what it creates to %s, and still does: %s", before, owner)
	} else if !state_appointed(before, groups) && owner != before {
		t.Errorf("a token that gives what it creates to %s now gives it to %s", before, owner)
	}
	t.Logf("the token's owner was %s, and is %s", before, owner)
	if state_test_wine() {
		return // wine gives every file its user as owner, whatever the token says
	}
	dir := t.TempDir()
	state_test_lay(t, dir, map[string]string{"made": ""})
	node, err := state_system{}.open(state_test_open(t, dir), "made", state_control)
	if err != nil {
		t.Fatal(err)
	}
	defer state_system{}.close(node)
	object, err := state_system{}.read(node, filepath.Join(dir, "made"), true)
	if err != nil || object.owner != owner {
		t.Errorf("a file this process made is owned by %q (%v), want the token's owner %q", object.owner, err, owner)
	}
}

// TestStateSystemLayouts: FILE_BASIC_INFO, FILE_ATTRIBUTE_TAG_INFO,
// TOKEN_OWNER and FILE_ID_INFO are laid out as Windows writes them;
// TestStateRenaming pins FILE_RENAME_INFORMATION's layout.
func TestStateSystemLayouts(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("the layout pinned is amd64's")
	}
	if size := unsafe.Sizeof(state_basic{}); size != 40 {
		t.Errorf("FILE_BASIC_INFO is %d bytes, want 40", size)
	}
	if size := unsafe.Sizeof(state_tagged{}); size != 8 {
		t.Errorf("FILE_ATTRIBUTE_TAG_INFO is %d bytes, want 8", size)
	}
	if size := unsafe.Sizeof(state_owning{}); size != 8 {
		t.Errorf("TOKEN_OWNER is %d bytes, want 8", size)
	}
	if size := unsafe.Sizeof(state_numbered{}); size != 24 || unsafe.Offsetof(state_numbered{}.reference) != 8 {
		t.Errorf("FILE_ID_INFO is %d bytes with its file id at %d, want 24 and 8", size, unsafe.Offsetof(state_numbered{}.reference))
	}
}
