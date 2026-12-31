// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel

import (
	"context"
	"fmt"
	"math/bits"
	"slices"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/node"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// builtinSet holds the keys of the built-in channels, shaped so that a key needs one
// bit test or two compares: a bit for each local key of a free built-in channel, and
// the few leased built-in channels in ascending order.
type builtinSet struct {
	free   []uint64
	leased []Key
}

func (b *builtinSet) contains(k Key) bool {
	if k.Free() {
		local := uint32(k.LocalKey())
		word := int(local / 64)
		return word < len(b.free) && b.free[word]&(1<<(local%64)) != 0
	}
	n := len(b.leased)
	if n == 0 || k < b.leased[0] || k > b.leased[n-1] {
		return false
	}
	_, found := slices.BinarySearch(b.leased, k)
	return found
}

// with returns a copy of b that holds k.
func (b *builtinSet) with(k Key) *builtinSet {
	next := &builtinSet{free: b.free, leased: b.leased}
	if !k.Free() {
		if i, found := slices.BinarySearch(b.leased, k); !found {
			next.leased = slices.Insert(slices.Clone(b.leased), i, k)
		}
		return next
	}
	local := uint32(k.LocalKey())
	word := int(local / 64)
	next.free = slices.Clone(b.free)
	if word >= len(next.free) {
		next.free = append(next.free, make([]uint64, word+1-len(next.free))...)
	}
	next.free[word] |= 1 << (local % 64)
	return next
}

// without returns a copy of b that does not hold k.
func (b *builtinSet) without(k Key) *builtinSet {
	next := &builtinSet{free: b.free, leased: b.leased}
	if !k.Free() {
		if i, found := slices.BinarySearch(b.leased, k); found {
			next.leased = slices.Delete(slices.Clone(b.leased), i, i+1)
		}
		return next
	}
	local := uint32(k.LocalKey())
	if word := int(local / 64); word < len(b.free) {
		next.free = slices.Clone(b.free)
		next.free[word] &^= 1 << (local % 64)
	}
	return next
}

func (b *builtinSet) keys() []Key {
	keys := slices.Clone(b.leased)
	for word, mask := range b.free {
		for ; mask != 0; mask &= mask - 1 {
			local := LocalKey(word*64 + bits.TrailingZeros64(mask))
			keys = append(keys, channel.NewKey(node.KeyFree, local))
		}
	}
	return keys
}

// IsBuiltin reports whether a Core service declared the channel with key k for its own
// work through Writer.Declare.
func (s *Service) IsBuiltin(k Key) bool { return s.builtins.Load().contains(k) }

// Declare finds the channel with the handle of ch at the top level or creates ch there,
// and makes its key a built-in channel when the transaction commits. A channel of that
// handle at the top level, with the data type and virtual flag of ch, becomes the
// built-in,
// unless the holder of one of its uses computes it. Otherwise Declare gives that
// channel the first free suffix (_2, _3) and writes a warning status for it. Before it
// creates ch, it takes the handle from each other holder, as Vacate does.
// Declare fills ch with the stored channel. It returns an error when another built-in
// holds the handle.
func (w Writer) Declare(ctx context.Context, ch *Channel) error {
	var holders []Channel
	if err := w.svc.NewRetrieve().
		Where(MatchSiblings(group.Sibling{Name: ch.Handle})).
		Entries(&holders).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	match := slices.IndexFunc(holders, func(h Channel) bool {
		return h.DataType == ch.DataType && h.Virtual == ch.Virtual
	})
	if match >= 0 {
		computed, err := w.computed(ctx, holders[match].Key())
		if err != nil {
			return err
		}
		if computed {
			match = -1
		}
	}
	for i, h := range holders {
		if i == match {
			continue
		}
		if w.svc.IsBuiltin(h.Key()) {
			return errors.Newf(
				"built-in channel %q has another data type or virtual flag",
				h.Handle,
			)
		}
		if err := w.moveHolder(ctx, h, builtinNeed); err != nil {
			return err
		}
	}
	if match >= 0 {
		*ch = holders[match]
	} else {
		if err := w.Vacate(ctx, ch.Handle, builtinNeed); err != nil {
			return err
		}
		if err := w.Create(ctx, ch, func(o *createOptions) {
			o.builtin = true
		}); err != nil {
			return err
		}
	}
	w.addBuiltin(ch.Key())
	return nil
}

// addBuiltin adds key to the built-in channels as the transaction of w commits, and
// takes it out again when the commit fails.
func (w Writer) addBuiltin(key Key) {
	var added bool
	gorp.BeforeCommit(w.tx, func(context.Context) error {
		w.svc.mu.Lock()
		defer w.svc.mu.Unlock()
		set := w.svc.builtins.Load()
		if added = !set.contains(key); added {
			w.svc.builtins.Store(set.with(key))
		}
		return nil
	})
	gorp.AfterEnd(w.tx, func(committed bool) {
		w.svc.mu.Lock()
		defer w.svc.mu.Unlock()
		if committed {
			w.svc.mu.externalNonVirtualSet.Remove(key)
		} else if added {
			w.svc.builtins.Store(w.svc.builtins.Load().without(key))
		}
	})
}

// ChangeBuiltinHandle gives the virtual channel with the handle from at the top level
// the handle next, so a built-in channel that changes its handle keeps its key. First
// it
// takes next from each other holder, as Vacate does. It does nothing when no virtual
// channel at the top level has the handle from. Call it before Declare declares next.
func (w Writer) ChangeBuiltinHandle(ctx context.Context, from, next Handle) error {
	var holders []Channel
	if err := w.svc.NewRetrieve().
		Where(MatchSiblings(group.Sibling{Name: from})).
		Entries(&holders).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	old := slices.IndexFunc(holders, func(h Channel) bool { return h.Virtual })
	if old < 0 {
		return nil
	}
	if err := w.Vacate(ctx, next, builtinNeed); err != nil {
		return err
	}
	return w.ChangeHandle(ctx, holders[old].Key(), next, true)
}

// computed reports whether the holder of a use of the channel with key computes it.
func (w Writer) computed(ctx context.Context, key Key) (bool, error) {
	if w.svc.cfg.Computes == nil {
		return false, nil
	}
	uses, err := w.svc.Uses(ctx, w.tx, []Key{key})
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(uses[0], w.svc.cfg.Computes), nil
}

// builtinNeed says in a warning status that a built-in channel needs a handle.
const builtinNeed = "a built-in channel"

// Vacate gives another handle to each channel and each channel folder that refuses h to
// a new record of the top of Global: one at that top, or at the top of a project. Each
// stays in its place and gets the first free suffix (_2, _3). Vacate writes a warning
// status for each, which says what the Core needs the handle for: need, such as "its
// metrics folder". It returns an error when a built-in channel holds h.
func (w Writer) Vacate(ctx context.Context, h Handle, need string) error {
	clashes, err := w.svc.indexes.sibling.Clashes(
		ctx, w.tx, group.Sibling{Name: h},
	)
	if err != nil {
		return err
	}
	for _, clash := range clashes {
		place, ok := clash.Held.(group.Sibling)
		if !ok {
			continue
		}
		switch clash.Holder.Table {
		case string(resource.TypeGroup):
			err = w.moveFolder(ctx, clash.Holder.Key, place, need)
		case tableName:
			err = w.moveHolderAt(ctx, clash.Holder.Key, need)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// moveHolderAt changes the handle of the channel with key, in its text form, as
// moveHolder does, and returns an error for a built-in channel.
func (w Writer) moveHolderAt(ctx context.Context, key, need string) error {
	k, err := ParseKey(key)
	if err != nil {
		return err
	}
	var h Channel
	if err = w.svc.NewRetrieve().
		Where(MatchKeys(k)).
		Entry(&h).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	if w.svc.IsBuiltin(k) {
		return errors.Newf("built-in channel %q holds the handle", h.Handle)
	}
	return w.moveHolder(ctx, h, need)
}

// moveHolder gives h, a channel that has a handle that the Core needs for need, the
// first free suffix, and writes a warning status that says so.
func (w Writer) moveHolder(ctx context.Context, h Channel, need string) error {
	next, err := w.svc.freeHandle(ctx, w.tx, placeOf(h), handle.NumberedCased, nil)
	if err != nil {
		return err
	}
	if err := w.ChangeHandle(ctx, h.Key(), next, false); err != nil {
		return err
	}
	return w.warnMoved(ctx, "channel", h.Handle, next, need, fmt.Sprintf(
		"Update each calculation, Arc program, and script that names %s.",
		h.Handle,
	))
}

// moveFolder gives the channel folder with key, in its text form, which holds place,
// the first free suffix, and writes a warning status that says so.
func (w Writer) moveFolder(
	ctx context.Context,
	key string,
	place group.Sibling,
	need string,
) error {
	k, err := group.KeyFromResourceID(resource.ID{Type: resource.TypeGroup, Key: key})
	if err != nil {
		return err
	}
	next, err := w.svc.freeHandle(ctx, w.tx, place, handle.Numbered, nil)
	if err != nil {
		return err
	}
	if err = w.svc.cfg.Group.NewWriter(w.tx).ChangeHandle(ctx, k, next); err != nil {
		return err
	}
	return w.warnMoved(
		ctx,
		"folder",
		place.Name,
		next,
		need,
		"Update each calculation, Arc program, and script that names a channel in the "+
			"folder by its path.",
	)
}

// warnMoved writes the warning status that says the Core changed the handle of the
// channel or folder from to next, because the Core needs from for need, and then todo.
func (w Writer) warnMoved(
	ctx context.Context,
	noun, from, next, need, todo string,
) error {
	return w.svc.cfg.Status.NewWriter(w.tx).Set(ctx, &status.Status[any]{
		Name:    next,
		Variant: status.VariantWarning,
		Message: "Changed handle of " + noun,
		Description: fmt.Sprintf(
			"The Core needs the handle %s for %s, so the handle of the %s is now %s. %s",
			from,
			need,
			noun,
			next,
			todo,
		),
		Time: telem.Now(),
	})
}

// freeHandle returns the handle of place with the first number, from 2, that promised
// does not hold, and that no channel, folder, or tombstone keeps from place. numbered
// puts a number after a handle.
func (s *Service) freeHandle(
	ctx context.Context,
	snap gorp.Snapshot,
	place group.Sibling,
	numbered func(base Handle, n int) Handle,
	promised set.Set[Handle],
) (Handle, error) {
	base := place.Name
	for i := 2; ; i++ {
		place.Name = numbered(base, i)
		if promised.Contains(place.Name) {
			continue
		}
		if held, err := s.placeHeld(ctx, snap, place); err != nil || !held {
			return place.Name, err
		}
	}
}

// placeHeld reports whether a channel or a folder refuses a new channel at place, or a
// tombstone holds place.
func (s *Service) placeHeld(
	ctx context.Context,
	snap gorp.Snapshot,
	place group.Sibling,
) (bool, error) {
	clashes, err := s.indexes.sibling.Clashes(ctx, snap, place)
	if err != nil || len(clashes) > 0 {
		return len(clashes) > 0, err
	}
	return s.hasTombstone(ctx, snap, place)
}
