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
	"slices"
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
// keep every line it logs in memory from then on. What was held was dropped;
// it now goes where the operator can still read it: the Windows event log,
// pinned at source level since it cannot be read here, and standard error.
func TestLogReleasedWithNoFileHoldsNothingMore(t *testing.T) {
	log_restore(t)
	log_start()
	console := log_file(t)
	standard := log_file(t)
	os.Stdout, os.Stderr = console, standard
	log_hold()
	info("held")
	warn("held too")
	log_release(nil)
	info("after")
	if log_held != nil {
		t.Error("still holding after a release with no file")
	}
	if got := log_lines(t, console); len(got) != 1 || !strings.HasSuffix(got[0], " after") {
		t.Errorf("the console holds %q, want only what was logged after the release", got)
	}
	if got := log_lines(t, standard); len(got) != 2 || !strings.HasSuffix(got[0], " held") || !strings.HasSuffix(got[1], " WARN held too") {
		t.Errorf("standard error holds %q, want what was held", got)
	}
	body := source_function(t, "log.go", "func log_release(")
	source_order(t, "log_release", body,
		"} else if log_held != nil && log_held.Len() > 0 {",
		"for _, part := range log_parts(log_held.String(), log_event_most) {\n\t\t\twindows_service_event(part)",
		"os.Stderr.Write(log_held.Bytes())",
		"log_held = nil",
	)
}

// TestLogReleasedOnAnEarlyFailure: when the configuration or the state
// directories stop the service before its log file opens, what it held was
// never released, and the lines that said why were lost. A failure then
// releases them, itself last, to the Windows event log and standard error,
// and nothing more is held.
func TestLogReleasedOnAnEarlyFailure(t *testing.T) {
	log_restore(t)
	log_start()
	console := log_file(t)
	standard := log_file(t)
	os.Stdout, os.Stderr = console, standard
	log_hold()
	info("configuration %s created from %s.default", "world.conf", "world.conf")
	main_failure("startup: %v", "refused: world.conf is a link or a junction")
	if log_held != nil {
		t.Error("still holding after the failure")
	}
	got := log_lines(t, standard)
	if len(got) != 2 || !strings.HasSuffix(got[0], " configuration world.conf created from world.conf.default") || !strings.HasSuffix(got[1], " WARN startup: refused: world.conf is a link or a junction") {
		t.Errorf("standard error holds %q, want what was held, then the failure", got)
	}
	if held := log_lines(t, console); len(held) != 1 || held[0] != "" {
		t.Errorf("the console holds %q", held)
	}
	// Run as anything but the service, nothing is held, and the failure is
	// logged as it is.
	main_failure("startup: %v", "again")
	if got := log_lines(t, console); len(got) != 1 || !strings.HasSuffix(got[0], " WARN startup: again") {
		t.Errorf("the console holds %q, want the failure", got)
	}
}

// TestLogParts: an event log entry holds a bounded text, so what was held is
// written in parts, each ending at the end of a line where one does.
func TestLogParts(t *testing.T) {
	for _, c := range []struct {
		text string
		most int
		want []string
	}{
		{"", 10, []string{}},
		{"one\n", 10, []string{"one\n"}},
		{"one\ntwo\nthree\n", 10, []string{"one\ntwo\n", "three\n"}},
		{"one\ntwo\nthree\n", 8, []string{"one\ntwo\n", "three\n"}},
		{"a line far too long\nshort\n", 8, []string{"a line f", "ar too l", "ong\n", "short\n"}},
		{"no ending", 4, []string{"no e", "ndin", "g"}},
	} {
		got := log_parts(c.text, c.most)
		if !slices.Equal(got, c.want) || strings.Join(got, "") != c.text {
			t.Errorf("log_parts(%q, %d) = %q, want %q", c.text, c.most, got, c.want)
		}
	}
	if log_event_most >= 31839 {
		t.Errorf("an event log part may be %d bytes, past the 31,839 characters an entry holds", log_event_most)
	}
}
