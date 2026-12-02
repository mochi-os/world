// Mochi world: Air midair collisions
// Copyright © 2026 Mochisoft OÜ
// SPDX-License-Identifier: AGPL-3.0-only
// This file is part of Mochi, licensed under the GNU AGPL v3 with the
// Mochi Application Interface Exception - see license.txt and license-exception.md.

package air

import (
	"math"

	"world/games/air/battle"
)

// mover poses a craft's hit geometry for the midair sweep.
func mover(a *craft) battle.Mover {
	s := &a.model.State
	return battle.Mover{Parts: a.body.Parts, Position: s.Position, Attitude: s.Attitude, Velocity: s.Velocity, Stores: a.body.Stores}
}

// within is the sweep's gate: whether two bodies can have met over the tick,
// no further apart than their two extents and the relative step. A value that
// is not a number fails it, so a state that has run away meets nothing and
// costs no sweep.
func within(a battle.Mover, b battle.Mover, dt float64) bool {
	gate := battle.Extent(a.Parts) + battle.Extent(b.Parts) + a.Velocity.Subtract(b.Velocity).Length()*dt
	turned := a.Attitude.W + a.Attitude.X + a.Attitude.Y + a.Attitude.Z + b.Attitude.W + b.Attitude.X + b.Attitude.Y + b.Attitude.Z
	return b.Position.Subtract(a.Position).Length() <= gate && !math.IsNaN(turned)
}

// midair is the pair test, run once every aircraft has stepped: each living
// pair inside the bounding-sphere gate is swept capsule against capsule over
// the tick, and what met is struck through the midair table - a clip sheds a
// wing, a break-up is a kill. Nobody is credited: a ram costs the rammer the
// same death, and the invulnerable cheat covers weapons, not the sky. A joust
// goes to the survivor if there is one, and to nobody if there is not: the
// second death of the pair is the trade reckon scores.
func (i *instance) midair(dt float64) {
	order := i.slots()
	for x := 0; x < len(order); x++ {
		a := i.aircraft[order[x]]
		for y := x + 1; y < len(order); y++ {
			if a == nil || !a.alive || a.model == nil {
				break
			}
			b := i.aircraft[order[y]]
			if b == nil || !b.alive || b.model == nil {
				continue
			}
			ma, mb := mover(a), mover(b)
			if !within(ma, mb, dt) {
				continue
			}
			metA, metB := battle.Contact(ma, mb, dt)
			if len(metA) == 0 {
				continue
			}
			fatalA, tornA := battle.Ram(&a.body, metA)
			fatalB, tornB := battle.Ram(&b.body, metB)
			for _, event := range tornA {
				i.raise(order[x], event)
			}
			for _, event := range tornB {
				i.raise(order[y], event)
			}
			if fatalA {
				i.fell(order[x], -1, "midair", order[y])
			}
			if fatalB {
				i.fell(order[y], -1, "midair", order[x])
			}
		}
	}
}

// collide is the same sweep between the living and the wrecks, run after
// drift so both stand where the tick ends. A wreck's body is its airframe's
// shared parts, its model's damage and the rounds still on its rails, met
// capsule against capsule and struck through the same table. A whole jet, its
// pilot alive and nothing aboard alight, that breaks up on a wreck dies of it
// with nobody credited, as in a ram; one already dying of the fight dies of
// the fight, whoever damaged it keeping the kill, and the ram only tells how.
// Either kill names the wreck by its number, never by the slot it came from,
// which may be flying again. A clip a whole jet flies on from is the wreck's
// doing too: a joust's winner whose wing it tore off dies of the wreck
// (claimed), whatever then ends the flight - the sea, an ejection, a break-up
// - unless anything has damaged the jet since; a tail tip flown home from
// claims nothing. A wreck that breaks up strews its debris under its number,
// as a joust's winner killed by its pieces dies of it too, and leaves the list
// the same tick. What tears off a wreck shows only in how it falls: there is
// no pilot to tell.
func (i *instance) collide(dt float64) {
	if len(i.wrecks) == 0 {
		return
	}
	order := i.slots()
	keep := i.wrecks[:0]
	for _, w := range i.wrecks {
		s := &w.model.State
		w.body.Stores = w.model.Attached()
		hulk := battle.Mover{Parts: w.body.Parts, Position: s.Position, Attitude: s.Attitude, Velocity: s.Velocity, Stores: w.body.Stores}
		shattered := false
		for _, slot := range order {
			a := i.aircraft[slot]
			if a == nil || !a.alive || a.model == nil {
				continue
			}
			jet := mover(a)
			if !within(jet, hulk, dt) {
				continue
			}
			metA, metW := battle.Contact(jet, hulk, dt)
			if len(metA) == 0 {
				continue
			}
			whole := !a.condition.Killed && !alight(&a.condition)
			fatalA, torn := battle.Ram(&a.body, metA)
			fatalW, _ := battle.Ram(&w.body, metW)
			if whole {
				a.struck(w.number, torn, fatalA) // a ram, and what a clip tore, are the wreck's doing, as its pieces' are (scatter)
			}
			for _, event := range torn {
				i.raise(slot, event)
			}
			if fatalA {
				by := -1 // a whole jet's ram is nobody's kill
				if !whole {
					by = credit(a) // one already dying of the fight dies of the fight: whoever damaged it keeps the kill
				}
				if event := i.fell(slot, by, "wreck", -1); event != nil {
					event["wreck"] = int(w.number)
				}
			}
			if fatalW {
				i.shatter(s, w.number)
				shattered = true
				break
			}
		}
		if !shattered {
			keep = append(keep, w)
		}
	}
	i.wrecks = keep
}
