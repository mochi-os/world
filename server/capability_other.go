// Mochi world: the bind capability off Linux.
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

//go:build !linux

package main

// capability_restrict does nothing off Linux: on macOS any account may bind a
// port below 1024, so there is nothing to drop, and Windows has no such
// capability.
func capability_restrict() error { return nil }
