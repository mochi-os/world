// Mochi world: what the tests need of the platform off Windows.
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

//go:build !windows

package main

// state_test_wine reports whether the tests run under wine: never off Windows.
func state_test_wine() bool { return false }
