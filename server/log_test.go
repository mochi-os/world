// Mochi world: logging tests
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package main

import (
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// log_restore puts the log package, os.Stdout and os.Stderr back as they were
// when the test began, and stops holding.
func log_restore(t *testing.T) {
	t.Helper()
	stdout, stderr := os.Stdout, os.Stderr
	writer, flags := log.Writer(), log.Flags()
	t.Cleanup(func() {
		log_release(nil)
		os.Stdout, os.Stderr = stdout, stderr
		log.SetOutput(writer)
		log.SetFlags(flags)
	})
}

// log_file makes an empty file in a directory of its own.
func log_file(t *testing.T) *os.File {
	t.Helper()
	file, err := os.Create(filepath.Join(t.TempDir(), "mochi-world.log"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { file.Close() })
	return file
}

// log_lines is what file holds, one line each.
func log_lines(t *testing.T, file *os.File) []string {
	t.Helper()
	content, err := os.ReadFile(file.Name())
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(content), "\n"), "\n")
}

// TestLogHeldUntilTheServiceLogOpens: the Windows service has no console, and
// its log file is opened only once the state directory that holds it is
// locked, so what is logged before is kept and written to the file first, in
// order and stamped with the time it was logged; what follows goes to the
// file too.
func TestLogHeldUntilTheServiceLogOpens(t *testing.T) {
	log_restore(t)
	log_start()
	console := log_file(t)
	os.Stdout = console
	log_hold()
	info("configuration %s created", "world.conf")
	warn("state: %s is on a volume that keeps no access lists", "D:\\world")
	file := log_file(t)
	log_release(file)
	info("listening")
	if os.Stdout != file || os.Stderr != file {
		t.Error("the output does not go to the log file once it is open")
	}
	stamp := `^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}\.\d{6} `
	want := []string{"configuration world.conf created", `WARN state: D:\world is on a volume that keeps no access lists`, "listening"}
	got := log_lines(t, file)
	if len(got) != len(want) {
		t.Fatalf("the log holds %q, want %q", got, want)
	}
	for index, line := range got {
		if !regexp.MustCompile(stamp + regexp.QuoteMeta(want[index]) + "$").MatchString(line) {
			t.Errorf("line %d is %q, want %q after the time", index, line, want[index])
		}
	}
	if held := log_lines(t, console); len(held) != 1 || held[0] != "" {
		t.Errorf("what was held reached the console too: %q", held)
	}
}

// A log file that cannot be opened stops the holding, so the service does not
// keep every line it logs in memory from then on.
func TestLogReleasedWithNoFileHoldsNothingMore(t *testing.T) {
	log_restore(t)
	log_start()
	console := log_file(t)
	os.Stdout = console
	log_hold()
	info("held")
	log_release(nil)
	info("after")
	if log_held != nil {
		t.Error("still holding after a release with no file")
	}
	if got := log_lines(t, console); len(got) != 1 || !strings.HasSuffix(got[0], " after") {
		t.Errorf("the console holds %q, want only what was logged after the release", got)
	}
}
