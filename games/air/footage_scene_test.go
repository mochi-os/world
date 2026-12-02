// Mochi world: moments a human pilot created, put back in front of the brain
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

// Outcome gates on recorded human flying (footage_test.go explains the reader,
// the open-loop limit, and where a scene's recording lives). Each is a moment
// the brain got wrong when it was flown. A scene that judges where the fight
// ends up flies the scripted doctrine single player gives the bandit; one that
// pins the arbiter's own choices flies the arbiter, which a teamless bot still
// flies in a furball.

package air

import "testing"

// TestSceneFirstTurnTone replays the first turn the user won against the
// scripted expert (recording 01a10e335a, t=12.5-20.7): both jets came out of
// the merge at 460 kt and the pilot, at 33 degrees of alpha, fired a heater on
// tone at 20.7 s that killed it. The expert had its nose 2.5-27 degrees off him
// at 1.0-1.3 km for the last 2.7 s and fired nothing, because its zone flew a
// round off its flight path, 30 degrees below the nose, and came out empty
// (launcher). With the zone drawn along the nose it must have its own heater
// away before his. Selection noise and personality vary by seed, so it passes
// on six seeds of eight, never on one lucky pilot.
func TestSceneFirstTurnTone(t *testing.T) {
	reel := view(t, "01a10e335a2173cd8285943513b220b0")
	passed := 0
	for seed := uint64(1); seed <= 8; seed++ {
		first, rack := -1.0, -1
		replay(t, reel, "expert", seed, 12.5, 8.2, true, func(g glimpse) {
			if rack < 0 {
				rack = g.missiles
			}
			if first < 0 && g.missiles < rack {
				first = 12.5 + g.second
			}
		})
		if first > 0 {
			passed++
		}
		t.Logf("seed %d: first heater at %5.1f s (the pilot's at 20.7)  %v", seed, first, first > 0)
	}
	if passed < 6 {
		t.Fatalf("the expert must fire its heater before the pilot's tone shot in the first turn: %d of 8 seeds", passed)
	}
}
