// Mochi world: Logging
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package main

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type log_writer struct{}

// log_lock orders writes against log_hold and log_release. log_held is what
// is logged while the Windows service has no log file yet, nil otherwise.
var (
	log_lock sync.Mutex
	log_held *bytes.Buffer
)

func (w *log_writer) Write(message []byte) (int, error) {
	line := time.Now().Format("2006-01-02 15:04:05.000000") + " " + string(message)
	log_lock.Lock()
	defer log_lock.Unlock()
	if log_held != nil {
		return log_held.WriteString(line)
	}
	return fmt.Print(line)
}

// log_start installs the timestamping writer. Called first thing from main,
// not from an init(): log_hold and everything logged must come after it.
func log_start() {
	log.SetFlags(0)
	log.SetOutput(new(log_writer))
}

// log_hold keeps what is logged from now on, for log_release: the Windows
// service has no console, and its log file is opened only once the state
// directory that holds it has been checked and locked.
func log_hold() {
	log_lock.Lock()
	defer log_lock.Unlock()
	log_held = new(bytes.Buffer)
}

// log_release sends what is logged from now on to file, writing what
// log_hold kept to it first, so the log is whole and in order. Assigning
// os.Stdout is enough: log_writer writes through fmt.Print. With file nil,
// the log file could not be opened: what was kept goes to the Windows event
// log, where the service's operator can read it, and to standard error, where
// one run otherwise can, and nothing more is kept.
func log_release(file *os.File) {
	log_send(file, func(part string, _ bool) { windows_service_event(part) })
}

// log_notice is log_release(nil) for a start that ends as it should, a stop
// asked for before the log file opened: what was kept goes to the Windows
// event log as information, not as an error, its warnings as warnings, and
// to standard error.
func log_notice() {
	log_send(nil, func(part string, warning bool) {
		if warning {
			windows_service_warning(part)
		} else {
			windows_service_notice(part)
		}
	})
}

// log_send is log_release, writing to the event log through event, given
// each part of what was kept, in order, and whether it holds warnings
// (log_runs).
func log_send(file *os.File, event func(part string, warning bool)) {
	log_lock.Lock()
	defer log_lock.Unlock()
	if file != nil {
		if log_held != nil {
			_, _ = file.Write(log_held.Bytes())
		}
		os.Stdout = file
		os.Stderr = file
	} else if log_held != nil && log_held.Len() > 0 {
		for _, run := range log_runs(log_held.String()) {
			for _, part := range log_parts(run.text, log_event_most) {
				event(part, run.warning)
			}
		}
		_, _ = os.Stderr.Write(log_held.Bytes())
	}
	log_held = nil
}

// log_run is lines of the log, text, that are all warnings, or none of them.
type log_run struct {
	text    string
	warning bool
}

// log_stamp is the start of a line log_writer wrote: the time it was logged.
var log_stamp = regexp.MustCompile(`^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}\.\d{6} `)

// log_runs is text, lines log_writer wrote, cut into runs of warnings, which
// warn writes after the time, and of the rest, in order. A line that does not
// start with a time goes on the message before it.
func log_runs(text string) []log_run {
	runs := []log_run{}
	warning := false
	for _, line := range strings.SplitAfter(text, "\n") {
		if line == "" {
			continue
		}
		if stamp := log_stamp.FindString(line); stamp != "" {
			warning = strings.HasPrefix(line[len(stamp):], "WARN ")
		}
		if last := len(runs) - 1; last >= 0 && runs[last].warning == warning {
			runs[last].text += line
		} else {
			runs = append(runs, log_run{text: line, warning: warning})
		}
	}
	return runs
}

// log_event_most is the most of the log one event log entry is given: an
// entry's text holds at most 31,839 characters.
const log_event_most = 30000

// log_parts is text cut into parts of at most most bytes, each ending at the
// end of a line where one ends within it, and otherwise after the last "; "
// or ", " within it, so a line too long for one part is cut between the
// clauses of a refusal rather than inside a path or a command. No part ends
// inside a character: a cut that falls within one moves back to its start.
func log_parts(text string, most int) []string {
	parts := []string{}
	for text != "" {
		part := text
		if len(part) > most {
			cut := most
			if end := strings.LastIndexByte(text[:most], '\n'); end >= 0 {
				cut = end + 1
			} else if end := max(strings.LastIndex(text[:most], "; "), strings.LastIndex(text[:most], ", ")); end >= 0 {
				cut = end + 2
			}
			for cut > 0 && !utf8.RuneStart(text[cut]) {
				cut--
			}
			if cut == 0 {
				cut = most // not UTF-8: cut where the bytes run out
			}
			part = text[:cut]
		}
		parts = append(parts, part)
		text = text[len(part):]
	}
	return parts
}

var log_debug = false

func debug(message string, values ...any) {
	if !log_debug {
		return
	}
	out := fmt.Sprintf(message, values...)
	if len(out) > 1000 {
		out = out[:1000] + "..."
	}
	log.Print(out + "\n")
}

func info(message string, values ...any) {
	log.Printf(message+"\n", values...)
}

func warn(message string, values ...any) {
	log.Printf("WARN "+message+"\n", values...)
}
