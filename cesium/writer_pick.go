// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium

import (
	"context"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium/internal/names"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// errNoClockKeys is the error of an open that needs a new clock on a DB with no
// WithClockKeys.
var errNoClockKeys = errors.New(
	"no clock keys for a group that continues no clock",
)

// errNoRecordedClocks is the error of an open that must pick a clock before the first
// SetRecordedClocks.
var errNoRecordedClocks = errors.New(
	"a group needs a clock, and SetRecordedClocks was not called",
)

// logGroup is a group of an open on the pointer log layout.
type logGroup struct {
	w *logWriter
	// cfg configures the state writer of w. Its Clock is zero until the open picks one.
	cfg state.WriterConfig
}

// setClock makes key the clock that w writes, which the state picked when continuing is
// true, and which is new otherwise.
func (g *logGroup) setClock(key ChannelKey, continuing bool) {
	lk := &logKey{
		ch:     clockChannel(key),
		code:   telem.CodeOf(telem.TimestampT),
		newDir: !continuing,
	}
	g.w.clock, g.w.byKey[key] = key, lk
	g.w.keys = slices.Insert(g.w.keys, 0, lk)
	g.cfg.Clock, g.cfg.Continuing = key, continuing
	g.cfg.Keys = slices.Insert(
		g.cfg.Keys,
		0,
		state.WriterKey{Key: key, DataType: uint8(lk.code)},
	)
}

// dropClock takes back setClock.
func (g *logGroup) dropClock() {
	delete(g.w.byKey, g.w.clock)
	g.w.clock, g.w.keys = 0, g.w.keys[1:]
	g.cfg.Clock, g.cfg.Continuing, g.cfg.Offers, g.cfg.Keys = 0, false, nil, g.cfg.Keys[1:]
}

// checkGroups returns the error that the open of one of groups would return now. It
// takes no claim.
func (db *DB) checkGroups(ctx context.Context, groups []logGroup) error {
	for _, g := range groups {
		if err := db.engine.state.CheckOpen(ctx, g.cfg); err != nil {
			return err
		}
	}
	return nil
}

// openGroup opens the state writer of groups[i]. When another writer takes the clock
// that the group continues before it opens, it gives the group another clock and tries
// again.
func (db *DB) openGroup(ctx context.Context, groups []logGroup, i int) error {
	for {
		err := groups[i].w.openState(ctx, groups[i].cfg)
		if !errors.Is(err, state.ErrClockTaken) {
			return err
		}
		groups[i].dropClock()
		if err = db.pickClocks(ctx, groups); err != nil {
			return err
		}
	}
}

// pickClocks gives each of groups with no clock the clock that it continues, or else a
// new clock key. An unstored group continues no clock, since it takes no claim that
// keeps other writers off the clock.
func (db *DB) pickClocks(ctx context.Context, groups []logGroup) error {
	var pick []*logGroup
	for i := range groups {
		if groups[i].cfg.Clock == 0 {
			pick = append(pick, &groups[i])
		}
	}
	if len(pick) == 0 {
		return nil
	}
	db.engine.keys.RLock()
	recorded := db.engine.keys.recorded != nil
	db.engine.keys.RUnlock()
	if !recorded {
		return errNoRecordedClocks
	}
	clocks := make([]ChannelKey, len(pick))
	var offers []state.Offer
	if !pick[0].w.unstored {
		var err error
		if clocks, offers, err = db.continuedClocks(ctx, groups, pick); err != nil {
			return err
		}
	}
	var fresh []ChannelKey
	if n := lo.Count(clocks, 0); n > 0 {
		if db.clockKeys == nil {
			return errNoClockKeys
		}
		var err error
		if fresh, err = db.clockKeys(ctx, n); err != nil {
			return err
		}
	}
	for i, g := range pick {
		if clocks[i] != 0 {
			g.setClock(clocks[i], true)
			g.cfg.Offers = offers
			continue
		}
		g.setClock(fresh[0], false)
		fresh = fresh[1:]
	}
	return nil
}

// continuedClocks returns the clock that each of pick continues, or zero for a group
// that continues none. No group continues a clock that has a channel, that Open
// skipped, or that another of groups writes.
func (db *DB) continuedClocks(
	ctx context.Context,
	groups []logGroup,
	pick []*logGroup,
) ([]ChannelKey, []state.Offer, error) {
	keys := make([][]ChannelKey, len(pick))
	for i, g := range pick {
		keys[i] = lo.Map(
			g.w.keys,
			func(lk *logKey, _ int) ChannelKey { return lk.ch.Key },
		)
	}
	for {
		offers := db.engine.offers(keys)
		clocks, err := db.engine.state.PickClocks(
			ctx,
			keys,
			db.takenClocks(groups, keys, offers),
			offers,
			pick[0].cfg.Start,
			pick[0].cfg.Idle,
		)
		if errors.Is(err, state.ErrClockTaken) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		// A key can gain a segment on an index channel after takenClocks read its
		// clocks.
		if !db.anyRecorded(clocks...) {
			return clocks, offers, nil
		}
	}
}

// offers returns the offer of each key of groups that has parts, in rising order of
// key. A key offers a clock when its parts hold a record that ends after its segments
// in the state. A part that it cannot read goes to the error handler, and its key then
// offers no clock.
func (e *engine) offers(groups [][]ChannelKey) []state.Offer {
	var offers []state.Offer
	keys := slices.Sorted(slices.Values(slices.Concat(groups...)))
	for _, key := range slices.Compact(keys) {
		if o, ok := e.offer(key); ok {
			offers = append(offers, o)
		}
	}
	return offers
}

// offer returns the offer of key when key has parts. The offer holds a clock when the
// parts hold a record that ends after the segments of key in the state.
func (e *engine) offer(key ChannelKey) (state.Offer, bool) {
	ch := e.state.Channel(key)
	if ch == nil || ch.Oldest == 0 {
		return state.Offer{}, false
	}
	if ch.PartedLast < ch.Last() {
		return state.Offer{Key: key, Parts: ch.Parts, Kills: ch.Kills}, true
	}
	count := e.register()
	defer e.unregister(count)
	if ch = e.loadChannel(key); ch == nil || ch.Oldest == 0 {
		return state.Offer{}, false
	}
	o := state.Offer{Key: key, Parts: ch.Parts, Kills: ch.Kills}
	r, found, err := e.ckpt.Cache().Newest(ch)
	if err != nil {
		e.errorHandler(err)
		return o, true
	}
	if found {
		o.Clock, o.Last = r.Segment.Clock, r.Pointer.Last
	}
	return o, true
}

// SetRecordedClocks replaces the set of keys that can hold stamps and that the caller
// records as channels, one that times no other key included. A writer open never picks
// one of them as the clock of a group, and no delete of other keys takes their stamps.
// An open that must pick a clock fails until the first call. Make each call with the
// whole set, and make no two calls at once.
func (db *DB) SetRecordedClocks(keys []ChannelKey) {
	db.guard.check()
	db.engine.keys.Lock()
	defer db.engine.keys.Unlock()
	db.engine.keys.recorded = set.New(keys...)
}

// takenClocks returns the clocks that no group with the channels of keys may continue
// in an open of groups.
func (db *DB) takenClocks(
	groups []logGroup,
	keys [][]ChannelKey,
	offers []state.Offer,
) []ChannelKey {
	taken := set.New[ChannelKey]()
	for _, g := range groups {
		if g.cfg.Clock != 0 {
			taken.Add(g.cfg.Clock)
		}
	}
	db.engine.keys.RLock()
	defer db.engine.keys.RUnlock()
	take := func(clock ChannelKey) {
		if db.engine.keys.recorded.Contains(clock) ||
			db.engine.keys.skipped.Contains(clock) {
			taken.Add(clock)
		}
	}
	for _, group := range keys {
		for _, key := range group {
			if ch := db.engine.state.Channel(key); ch != nil {
				for _, clock := range ch.Clocks() {
					take(clock)
				}
			}
		}
	}
	for _, o := range offers {
		if o.Clock != 0 {
			take(o.Clock)
		}
	}
	return lo.Keys(taken)
}

// anyRecorded reports whether SetRecordedClocks named one of keys.
func (db *DB) anyRecorded(keys ...ChannelKey) bool {
	db.engine.keys.RLock()
	defer db.engine.keys.RUnlock()
	return slices.ContainsFunc(keys, db.engine.keys.recorded.Contains)
}

// mayHideClock reports whether key is a hidden clock when isClock also reports it. A
// hidden clock is a clock that SetRecordedClocks did not name: a key that an open
// picked for a group, which holds the stamps of other keys. Before the first call of
// SetRecordedClocks, no key is a hidden clock. The caller holds the lock of the keys,
// and asks isClock, which can read a part, after the lock of the keys is free.
func (db *DB) mayHideClock(key ChannelKey) bool {
	return db.engine.keys.recorded != nil && !db.engine.keys.recorded.Contains(key) &&
		!db.engine.keys.deleting.Contains(key) && !db.engine.keys.skipped.Contains(key)
}

// makeKeyDir makes the directory of key, which has no segment and no part, and syncs
// the root, so that the directory is durable before the log names a segment in it.
func (e *engine) makeKeyDir(key ChannelKey) error {
	if _, err := e.fs.Sub(names.Dir(key)); err != nil {
		return err
	}
	return e.fs.SyncDir("")
}

// storesOwnStamps reports whether key is a clock by its newest segment, which then
// holds the stamps of key itself, in the state or else in parts. When no segment of key
// holds a live sample, it reports whether a segment or a part names key as its clock.
// It returns the error of a part that it cannot read.
func (e *engine) storesOwnStamps(key ChannelKey) (bool, error) {
	_, own, err := e.stamps(key)
	return own, err
}

// stamps reports, from one view of the state, whether the state holds a segment or a
// live part record of key, and whether key stores its own stamps as storesOwnStamps
// reports. Run can take the segments of key between two views, so no answer joins
// facts of two views. It returns the error of a part that it cannot read.
func (e *engine) stamps(key ChannelKey) (known, own bool, err error) {
	if known, own, ok := stampsOf(e.state.Channel(key), key); ok {
		return known, own, nil
	}
	count := e.register()
	defer e.unregister(count)
	loaded := e.loadChannel(key)
	if known, own, ok := stampsOf(loaded, key); ok {
		return known, own, nil
	}
	r, found, err := e.ckpt.Cache().Newest(loaded)
	if err != nil {
		return true, false, err
	}
	if found {
		return true, r.Segment.Clock == key, nil
	}
	clocks, err := e.ckpt.Cache().Clocks(loaded)
	if err != nil {
		return true, false, err
	}
	return true, slices.Contains(clocks, key), nil
}

// stampsOf reports what stamps reports from the segments of ch, the state of key, and
// ok false when only the parts of ch can tell whether key stores its own stamps.
func stampsOf(ch *state.Channel, key ChannelKey) (known, own, ok bool) {
	if clock, found := ch.NewestClock(); found {
		return true, clock == key, true
	}
	if ch == nil {
		return false, false, true
	}
	if slices.Contains(ch.Clocks(), key) {
		return true, true, true
	}
	if ch.Oldest == 0 {
		return ch.Len() > 0, false, true
	}
	return true, false, false
}

// isClock reports whether key stores its own stamps. A part that it cannot read goes
// to the error handler, and key then counts as a clock, so that it keeps its
// directory.
func (e *engine) isClock(key ChannelKey) bool {
	clock, err := e.storesOwnStamps(key)
	if err != nil {
		e.errorHandler(err)
		return true
	}
	return clock
}

// clocksAmong returns the keys of keys for which isClock reports true. The caller does
// not hold the lock of the keys.
func (e *engine) clocksAmong(keys []ChannelKey) set.Set[ChannelKey] {
	clocks := set.New[ChannelKey]()
	for _, key := range keys {
		if e.isClock(key) {
			clocks.Add(key)
		}
	}
	return clocks
}
