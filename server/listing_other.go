// Mochi world: Unix listing transport — dials the co-located Mochi server's
// world socket. The socket's group permission (mochi-world) is the entire
// credential; there is no TLS and no token on a same-machine channel the OS
// already gates.
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

//go:build !windows

package main

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"os"
	"runtime"
)

// listing_socket_current is where the Mochi server keeps its world socket: in
// the directory it shares with this server, outside its data directory, which
// is closed to other accounts. /run/mochi on Linux, /var/lib/mochi-run on
// macOS.
var listing_socket_current = listing_socket_native()

// listing_socket_former is where released Mochi servers keep it, in their data
// directory. Dialled while the shared directory holds no socket and this does,
// for one release; then removed.
var listing_socket_former = "/var/lib/mochi/run/world.sock"

// listing_socket_native is listing_socket_current's default for this system.
func listing_socket_native() string {
	if runtime.GOOS == "darwin" {
		return "/var/lib/mochi-run/world.sock"
	}
	return "/run/mochi/world.sock"
}

// listing_socket returns the Mochi server's world socket path: [mochi] socket
// where it is set (a relocated directory, a second instance), else the shared
// directory's, else the former one where only that is there. Judged at every
// dial, so a Mochi server upgraded meanwhile is dialled where it now is.
func listing_socket() string {
	if socket := ini_string("mochi", "socket", ""); socket != "" {
		return socket
	}
	if _, err := os.Stat(listing_socket_current); errors.Is(err, fs.ErrNotExist) {
		if _, err := os.Stat(listing_socket_former); err == nil {
			return listing_socket_former
		}
	}
	return listing_socket_current
}

// listing_transport dials the world UDS whatever host the URL names.
func listing_transport() *http.Transport {
	return &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", listing_socket())
		},
	}
}
