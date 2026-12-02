// Mochi world: the bind capability on Linux.
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

// The packages' unit grants no capability; a drop-in the deb and rpm packages
// install for [acme] on a machine without a Mochi server grants the bind
// capability, CAP_NET_BIND_SERVICE. A world server that may bind a port below
// 1024 beside a Mochi server could take that server's ports while it restarts,
// obtain a certificate for its domain and collect its users' sign-in cookies.
// So at start the server drops the capability unless it binds such a port
// itself and no Mochi server shares the machine: a Mochi server installed after
// the drop-in, or an operator's own drop-in, then gives it nothing.

package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// capability_paths are what shows a Mochi server on this machine besides its
// world socket: its program, its data directory, and the directory it shares
// with this server, which outlasts the socket while that server restarts.
var capability_paths = []string{"/usr/sbin/mochi-server", "/var/lib/mochi", "/run/mochi"}

// capability_restrict drops the bind capability unless capability_judge keeps
// it, and logs which. A drop that fails while the server still holds the
// capability stops the start: the server would run beside a Mochi server able
// to take its ports. One that fails with nothing held to drop is only noted.
func capability_restrict() error {
	keep, reason := capability_judge()
	if keep {
		info("capabilities: the bind capability is kept: %s", reason)
		return nil
	}
	if err := capability_dropper(); err != nil {
		if capability_holds() {
			return fmt.Errorf("the bind capability could not be dropped (%s): %v", reason, err)
		}
		info("capabilities: the bind capability is not held, though dropping it failed (%s): %v", reason, err)
		return nil
	}
	info("capabilities: the bind capability is dropped: %s", reason)
	return nil
}

// capability_dropper and capability_holds are capability_drop and
// capability_held, variables so a test can make the drop fail;
// capability_prctl and capability_threads are the calls they make on the
// ambient set, so a test can answer as a kernel without one.
var (
	capability_dropper = capability_drop
	capability_holds   = capability_held
	capability_prctl   = unix.PrctlRetInt
	capability_threads = syscall.AllThreadsSyscall6
)

// capability_held reports whether this thread holds the bind capability in any
// of its sets, the ambient one included. Sets that cannot be read count as
// holding it, but for an ambient set the kernel does not have: before Linux
// 4.3, and in a sandbox that does not implement it, PR_CAP_AMBIENT answers
// EINVAL, and there is no such set to hold anything.
func capability_held() bool {
	header := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	var data [2]unix.CapUserData
	if err := unix.Capget(&header, &data[0]); err != nil {
		return true
	}
	held := data[unix.CAP_NET_BIND_SERVICE/32]
	bit := uint32(1) << (unix.CAP_NET_BIND_SERVICE % 32)
	if (held.Effective|held.Permitted|held.Inheritable)&bit != 0 {
		return true
	}
	ambient, err := capability_prctl(unix.PR_CAP_AMBIENT, unix.PR_CAP_AMBIENT_IS_SET, unix.CAP_NET_BIND_SERVICE, 0, 0)
	if errors.Is(err, unix.EINVAL) {
		return false
	}
	return err != nil || ambient != 0
}

// capability_judge reports whether the server keeps the bind capability, and
// why: only to bind a port below 1024 itself, and never beside a Mochi server.
func capability_judge() (bool, string) {
	ports := capability_ports()
	if len(ports) == 0 {
		return false, "nothing this server binds is below port 1024"
	}
	if path := capability_neighbour(); path != "" {
		return false, fmt.Sprintf("a Mochi server shares this machine (%s), though %s", path, strings.Join(ports, " and "))
	}
	return true, strings.Join(ports, " and ") + ", and no Mochi server shares this machine"
}

// capability_ports names what the server is set to bind below port 1024: the
// [acme] responder's port 80 where [acme] is used, which a [tls] certificate
// overrides, and a lobby or transport port set that low. A port that is not a
// number is warned of where it is bound.
func capability_ports() []string {
	var ports []string
	if ini_string("tls", "certificate", "") == "" && certificate_hosts() != nil {
		ports = append(ports, "[acme] answers on port 80")
	}
	for _, section := range []string{"lobby", "transport"} {
		if port, err := strconv.Atoi(ini_value(section, "port")); err == nil && port > 0 && port < 1024 {
			ports = append(ports, fmt.Sprintf("[%s] port is %d", section, port))
		}
	}
	return ports
}

// capability_neighbour is the first path showing a Mochi server on this
// machine, or "" when none does. A path the server's account may not look
// into counts as there: only a missing one does not.
func capability_neighbour() string {
	for _, path := range append([]string{listing_socket()}, capability_paths...) {
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			return path
		}
	}
	return ""
}

// capability_drop takes the bind capability out of every set of every thread
// of the runtime, where capabilities are kept, so that no goroutine holds it
// whichever thread it runs on; threads made later copy these. The effective,
// permitted and inheritable sets are lowered, the ambient set cleared where
// the kernel has one, and the
// bounding set lowered where the process may change it, which needs
// CAP_SETPCAP: an account without it cannot gain the capability through
// execve either, which the unit's NoNewPrivileges forbids besides.
func capability_drop() error {
	header := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	var data [2]unix.CapUserData
	if err := unix.Capget(&header, &data[0]); err != nil {
		return fmt.Errorf("reading the capabilities: %w", err)
	}
	// EINVAL is a kernel without an ambient set, so nothing to clear.
	if _, _, err := capability_threads(unix.SYS_PRCTL, unix.PR_CAP_AMBIENT, unix.PR_CAP_AMBIENT_CLEAR_ALL, 0, 0, 0, 0); err != 0 && err != unix.EINVAL {
		return fmt.Errorf("clearing the ambient set: %w", err)
	}
	bounded, err := unix.PrctlRetInt(unix.PR_CAPBSET_READ, unix.CAP_NET_BIND_SERVICE, 0, 0, 0)
	if err != nil {
		return fmt.Errorf("reading the bounding set: %w", err)
	}
	if bounded == 1 && data[unix.CAP_SETPCAP/32].Effective&(1<<(unix.CAP_SETPCAP%32)) != 0 {
		if _, _, err := syscall.AllThreadsSyscall(unix.SYS_PRCTL, unix.PR_CAPBSET_DROP, unix.CAP_NET_BIND_SERVICE, 0); err != 0 {
			return fmt.Errorf("lowering the bounding set: %w", err)
		}
	}
	held := &data[unix.CAP_NET_BIND_SERVICE/32]
	bit := uint32(1) << (unix.CAP_NET_BIND_SERVICE % 32)
	held.Effective &^= bit
	held.Permitted &^= bit
	held.Inheritable &^= bit
	if _, _, err := syscall.AllThreadsSyscall(unix.SYS_CAPSET, uintptr(unsafe.Pointer(&header)), uintptr(unsafe.Pointer(&data[0])), 0); err != 0 {
		return fmt.Errorf("lowering the capabilities: %w", err)
	}
	return nil
}
