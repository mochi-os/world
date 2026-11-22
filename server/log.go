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
	"sync"
	"time"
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
// what was kept is dropped and nothing more is kept.
func log_release(file *os.File) {
	log_lock.Lock()
	defer log_lock.Unlock()
	if file != nil {
		if log_held != nil {
			_, _ = file.Write(log_held.Bytes())
		}
		os.Stdout = file
		os.Stderr = file
	}
	log_held = nil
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
