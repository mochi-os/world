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
	source_order(t, "log_release", body, "log_send(file, func(part string, _ bool) { windows_service_event(part) })")
	// A stop asked for before the log opened is information, not an error,
	// and its warnings warnings.
	body = source_function(t, "log.go", "func log_notice(")
	source_order(t, "log_notice", body, "if warning {\n\t\t\twindows_service_warning(part)\n\t\t} else {\n\t\t\twindows_service_notice(part)")
	body = source_function(t, "log.go", "func log_send(")
	source_order(t, "log_send", body,
		"} else if log_held != nil && log_held.Len() > 0 {",
		"for _, run := range log_runs(log_held.String()) {\n\t\t\tfor _, part := range log_parts(run.text, log_event_most) {\n\t\t\t\tevent(part, run.warning)",
		"os.Stderr.Write(log_held.Bytes())",
		"log_held = nil",
	)
}

// TestLogNoticeWarns: a stop asked for before the log file opened sent every
// line it held to the event log as information, the warnings among them, so
// the operator filtering Event Viewer for warnings saw none. The lines go in
// runs, in order, warnings marked as such; a line without the time goes on
// the message before it.
func TestLogNoticeWarns(t *testing.T) {
	log_restore(t)
	log_start()
	os.Stdout, os.Stderr = log_file(t), log_file(t)
	log_hold()
	info("configuration world.conf created")
	warn("state: D:\\world is on a volume that keeps no access lists\nso it is not locked")
	warn("acme: no hosts")
	info("startup: stopped before serving")
	type sent struct {
		text    string
		warning bool
	}
	var got []sent
	log_send(nil, func(part string, warning bool) { got = append(got, sent{part, warning}) })
	if len(got) != 3 || got[0].warning || !strings.HasSuffix(got[0].text, " configuration world.conf created\n") ||
		!got[1].warning || !strings.Contains(got[1].text, " WARN state: D:\\world is on a volume that keeps no access lists\nso it is not locked\n") || !strings.HasSuffix(got[1].text, " WARN acme: no hosts\n") ||
		got[2].warning || !strings.HasSuffix(got[2].text, " startup: stopped before serving\n") {
		t.Errorf("sent %+v", got)
	}
	body := source_function(t, "service_windows.go", "func windows_service_warning(")
	source_order(t, "windows_service_warning", body, "windows_service_write(message, windows.EVENTLOG_WARNING_TYPE)")
	body = source_function(t, "service_windows.go", "func windows_service_write(")
	source_order(t, "windows_service_write", body, "case windows.EVENTLOG_INFORMATION_TYPE:\n\t\tevents.Info(1, message)", "case windows.EVENTLOG_WARNING_TYPE:\n\t\tevents.Warning(1, message)", "default:\n\t\tevents.Error(1, message)")
}

// TestLogStoppedBeforeServing: a stop the service was asked for after the
// lock was done was seen only by the select after the listeners bound and the
// listing went out, so a stopping server bound its ports and announced itself;
// and the clean stop went to the event log as an error. It is asked again just
// before each, and said as information.
func TestLogStoppedBeforeServing(t *testing.T) {
	log_restore(t)
	log_start()
	console := log_file(t)
	os.Stdout, os.Stderr = console, log_file(t)
	halted := state_halted
	t.Cleanup(func() { state_halted = halted })
	stop := false
	state_halted = func() bool { return stop }
	if main_stopped() {
		t.Error("stopped with no stop asked for")
	}
	stop = true
	if !main_stopped() {
		t.Error("went on after a stop was asked for")
	}
	if got := log_lines(t, console); len(got) != 1 || !strings.HasSuffix(got[0], " startup: stopped before serving") || strings.Contains(got[0], "WARN") {
		t.Errorf("logged %q, want the stop once, as information", got)
	}
	// What was held when the lock was stopped goes to the event log through
	// the function it is given, as information for a stop.
	log_hold()
	info("stopped")
	var sent []string
	log_send(nil, func(part string, _ bool) { sent = append(sent, part) })
	if len(sent) != 1 || !strings.HasSuffix(sent[0], " stopped\n") {
		t.Errorf("sent %q to the event log", sent)
	}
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
		// A line too long for a part is cut after its last clause within it.
		{"one, two; three", 9, []string{"one, ", "two; ", "three"}},
		// Never inside a character: é is two bytes, the second past the part.
		{"abcé", 4, []string{"abc", "é"}},
		// A refusal of about a hundred moves, held before the log file opens:
		// a character straddling the event log's bound, and a clause ending
		// before it.
		{strings.Repeat("x", log_event_most-1) + "é" + strings.Repeat("z", 10000), log_event_most, []string{strings.Repeat("x", log_event_most-1), "é" + strings.Repeat("z", 10000)}},
		{strings.Repeat("x", 20000) + ", " + strings.Repeat("y", 9997) + "é" + strings.Repeat("z", 10000), log_event_most, []string{strings.Repeat("x", 20000) + ", ", strings.Repeat("y", 9997) + "é" + strings.Repeat("z", 10000)}},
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
