// Mochi world: Windows Service Control Manager integration.
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the Mochi
// Application Interface Exception - see license.txt and license-exception.md.
//
// Under the SCM, svc.Run calls Execute, which starts main_serve and translates
// Stop/Shutdown into a push on the stopping channel - the path an OS signal
// takes on Unix. Interactive mode falls through to main_serve directly.

//go:build windows

package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/eventlog"
)

type service struct{}

// Execute is the SCM control loop. Returns when the service is fully stopped.
// The service reports itself running, accepting a stop and a shutdown, before
// main_serve does anything: the state directories' lock can take long, and
// Windows refuses to stop a service that is still starting, so a repair, an
// upgrade or sc stop during it would fail with error 1921. Nothing serves
// until the lock is done; a stop asked for meanwhile ends the lock between
// two of its steps (state_halt), every one of which the next start goes on
// from, and the process exits cleanly.
func (s *service) Execute(args []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (specific bool, code uint32) {
	const accept = svc.AcceptStop | svc.AcceptShutdown

	status <- svc.Status{State: svc.Running, Accepts: accept}

	done := make(chan int, 1)
	go func() {
		done <- main_serve()
	}()

	for {
		select {
		case request := <-requests:
			switch request.Cmd {
			case svc.Interrogate:
				// Repeating the status twice is the standard pattern — some SCM
				// versions miss the first send right after Interrogate.
				status <- request.CurrentStatus
				time.Sleep(100 * time.Millisecond)
				status <- request.CurrentStatus
			case svc.Stop, svc.Shutdown:
				state_halting.Store(true)
				status <- svc.Status{State: svc.StopPending}
				select {
				case stopping <- struct{}{}:
				default:
					// already requested
				}
				exit := <-done
				status <- svc.Status{State: svc.Stopped}
				return false, uint32(exit)
			}
		case exit := <-done:
			// main_serve exited on its own (e.g. startup failure).
			status <- svc.Status{State: svc.Stopped}
			return false, uint32(exit)
		}
	}
}

// windows_service_run hands off to the SCM if we were launched as a service.
// Returns true after svc.Run returns (whether successfully or with an error)
// so main() knows not to fall through to the interactive path.
func windows_service_run() bool {
	launched, err := svc.IsWindowsService()
	if err != nil || !launched {
		return false
	}
	// No console: what is logged before the log file opens is kept for it.
	log_hold()
	if err := svc.Run(service_name, &service{}); err != nil {
		// The log file may never have opened, so the event log too.
		log.Printf("Windows service handler exited with error: %v", err)
		windows_service_event(fmt.Sprintf("Windows service handler exited with error: %v", err))
	}
	return true
}

// windows_service_redirect_logs gives the service its log file,
// mochi-world.log in directory, the [world] data directory, once state_prepare
// has checked and locked it, and writes what was logged before to it first
// (log_hold). ProgramData\Mochi, where the file used to be, lets any local
// account create a file, so one could make the log before the service did, own
// it and read it. A log that cannot be opened is said in the event log, and
// what was kept goes there too (log_release). No-op when running
// interactively, where the console shows everything.
func windows_service_redirect_logs(directory string) {
	launched, err := svc.IsWindowsService()
	if err != nil || !launched {
		return
	}
	path := filepath.Join(directory, "mochi-world.log")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		windows_service_event(fmt.Sprintf("cannot open the log file %s: %v", path, err))
		log_release(nil)
		return
	}
	// Not log.SetOutput(file): that would replace log_writer, which stamps
	// each line with the time.
	log_release(file)
}

// windows_service_event writes message, which the service's operator may have
// no log file to read in, to the Windows Application event log. No-op when
// running interactively, where the console shows it. The mochi-world source is
// not registered, so Event Viewer puts a note that it has no description ahead
// of the message.
func windows_service_event(message string) {
	windows_service_write(message, windows.EVENTLOG_ERROR_TYPE)
}

// windows_service_notice is windows_service_event for what is information,
// not an error: lines kept when the service stops, as it was asked to, before
// its log file opens.
func windows_service_notice(message string) {
	windows_service_write(message, windows.EVENTLOG_INFORMATION_TYPE)
}

// windows_service_warning is windows_service_notice for the warnings among
// those lines.
func windows_service_warning(message string) {
	windows_service_write(message, windows.EVENTLOG_WARNING_TYPE)
}

// windows_service_write writes message to the Application event log as kind,
// one of the EVENTLOG_*_TYPE values: information, a warning or an error.
func windows_service_write(message string, kind uint16) {
	launched, err := svc.IsWindowsService()
	if err != nil || !launched {
		return
	}
	events, err := eventlog.Open(service_name)
	if err != nil {
		return
	}
	defer events.Close()
	switch kind {
	case windows.EVENTLOG_INFORMATION_TYPE:
		events.Info(1, message)
	case windows.EVENTLOG_WARNING_TYPE:
		events.Warning(1, message)
	default:
		events.Error(1, message)
	}
}
