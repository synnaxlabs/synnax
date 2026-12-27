// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package write

import (
	"context"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/names"
	"github.com/synnaxlabs/cesium/internal/read"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/store"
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
func (g *logGroup) setClock(key channel.Key, continuing bool) {
	lk := &logKey{
		ch:     read.ClockChannel(key),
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
func checkGroups(ctx context.Context, e *store.Engine, groups []logGroup) error {
	for _, g := range groups {
		if err := e.State.CheckOpen(ctx, g.cfg); err != nil {
			return err
		}
	}
	return nil
}

// openGroup opens the state writer of groups[i]. When another writer takes the clock
// that the group continues before it opens, it gives the group another clock and tries
// again.
func (ws *Writers) openGroup(ctx context.Context, groups []logGroup, i int) error {
	for {
		err := groups[i].w.openState(ctx, groups[i].cfg)
		if !errors.Is(err, state.ErrClockTaken) {
			return err
		}
		groups[i].dropClock()
		if err = ws.pickClocks(ctx, groups); err != nil {
			return err
		}
	}
}

// pickClocks gives each of groups with no clock the clock that it continues, or else a
// new clock key. An unstored group continues no clock, since it takes no claim that
// keeps other writers off the clock.
func (ws *Writers) pickClocks(ctx context.Context, groups []logGroup) error {
	var pick []*logGroup
	for i := range groups {
		if groups[i].cfg.Clock == 0 {
			pick = append(pick, &groups[i])
		}
	}
	if len(pick) == 0 {
		return nil
	}
	ws.E.Keys.RLock()
	recorded := ws.E.Keys.Recorded != nil
	ws.E.Keys.RUnlock()
	if !recorded {
		return errNoRecordedClocks
	}
	clocks := make([]channel.Key, len(pick))
	var offers []state.Offer
	if !pick[0].w.unstored {
		var err error
		if clocks, offers, err = continuedClocks(ctx, ws.E, groups, pick); err != nil {
			return err
		}
	}
	var fresh []channel.Key
	if n := lo.Count(clocks, 0); n > 0 {
		if ws.ClockKeys == nil {
			return errNoClockKeys
		}
		var err error
		if fresh, err = ws.ClockKeys(ctx, n); err != nil {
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
func continuedClocks(
	ctx context.Context,
	e *store.Engine,
	groups []logGroup,
	pick []*logGroup,
) ([]channel.Key, []state.Offer, error) {
	keys := make([][]channel.Key, len(pick))
	for i, g := range pick {
		keys[i] = lo.Map(
			g.w.keys,
			func(lk *logKey, _ int) channel.Key { return lk.ch.Key },
		)
	}
	for {
		offers := offersOf(e, keys)
		clocks, err := e.State.PickClocks(
			ctx,
			keys,
			takenClocks(e, groups, keys, offers),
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
		if !e.Keys.AnyRecorded(clocks...) {
			return clocks, offers, nil
		}
	}
}

// offersOf returns the offer of each key of groups that has parts, in rising order of
// key. A key offers a clock when its parts hold a record that ends after its segments
// in the state. A part that it cannot read goes to the error handler, and its key then
// offers no clock.
func offersOf(e *store.Engine, groups [][]channel.Key) []state.Offer {
	var offers []state.Offer
	keys := slices.Sorted(slices.Values(slices.Concat(groups...)))
	for _, key := range slices.Compact(keys) {
		if o, ok := offerOf(e, key); ok {
			offers = append(offers, o)
		}
	}
	return offers
}

// offerOf returns the offer of key when key has parts. The offer holds a clock when the
// parts hold a record that ends after the segments of key in the state.
func offerOf(e *store.Engine, key channel.Key) (state.Offer, bool) {
	ch := e.State.Channel(key)
	if ch == nil || ch.Oldest == 0 {
		return state.Offer{}, false
	}
	if ch.PartedLast < ch.Last() {
		return state.Offer{Key: key, Parts: ch.Parts, Kills: ch.Kills}, true
	}
	count := e.Register()
	defer e.Unregister(count)
	if ch = e.LoadChannel(key); ch == nil || ch.Oldest == 0 {
		return state.Offer{}, false
	}
	o := state.Offer{Key: key, Parts: ch.Parts, Kills: ch.Kills}
	r, found, err := e.Ckpt.Cache().Newest(ch)
	if err != nil {
		e.ErrorHandler(err)
		return o, true
	}
	if found {
		o.Clock, o.Last = r.Segment.Clock, r.Pointer.Last
	}
	return o, true
}

// takenClocks returns the clocks that no group with the channels of keys may continue
// in an open of groups.
func takenClocks(
	e *store.Engine,
	groups []logGroup,
	keys [][]channel.Key,
	offers []state.Offer,
) []channel.Key {
	taken := set.New[channel.Key]()
	for _, g := range groups {
		if g.cfg.Clock != 0 {
			taken.Add(g.cfg.Clock)
		}
	}
	e.Keys.RLock()
	defer e.Keys.RUnlock()
	take := func(clock channel.Key) {
		if e.Keys.Recorded.Contains(clock) || e.Keys.Skipped.Contains(clock) {
			taken.Add(clock)
		}
	}
	for _, group := range keys {
		for _, key := range group {
			if ch := e.State.Channel(key); ch != nil {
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

// makeKeyDir makes the directory of key, which has no segment and no part, and syncs
// the root, so that the directory is durable before the state or the log names a
// segment in it.
func makeKeyDir(e *store.Engine, key channel.Key) error {
	if _, err := e.FS.Sub(names.Dir(key)); err != nil {
		return err
	}
	return e.FS.SyncDir("")
}

// storesOwnStamps reports whether key is a clock by its newest segment, which then
// holds the stamps of key itself, in the state or else in parts. When no segment of key
// holds a live sample, it reports whether a segment or a part names key as its clock.
// It returns the error of a part that it cannot read.
func storesOwnStamps(e *store.Engine, key channel.Key) (bool, error) {
	_, own, err := newestStamps(e, key)
	return own, err
}

// newestStamps reports, from one view of the state, whether the state holds a segment
// or a live part record of key, and whether key stores its own stamps as
// storesOwnStamps reports. Run can take the segments of key between two views, so no
// answer joins facts of two views. It returns the error of a part that it cannot read.
func newestStamps(e *store.Engine, key channel.Key) (known, own bool, err error) {
	if known, own, ok := stampsOf(e.State.Channel(key), key); ok {
		return known, own, nil
	}
	count := e.Register()
	defer e.Unregister(count)
	loaded := e.LoadChannel(key)
	if known, own, ok := stampsOf(loaded, key); ok {
		return known, own, nil
	}
	r, found, err := e.Ckpt.Cache().Newest(loaded)
	if err != nil {
		return true, false, err
	}
	if found {
		return true, r.Segment.Clock == key, nil
	}
	clocks, err := e.Ckpt.Cache().Clocks(loaded)
	if err != nil {
		return true, false, err
	}
	return true, slices.Contains(clocks, key), nil
}

// stampsOf reports what newestStamps reports from the segments of ch, the state of key,
// and ok false when only the parts of ch can tell whether key stores its own stamps.
func stampsOf(ch *state.Channel, key channel.Key) (known, own, ok bool) {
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

// IsClock reports whether key stores its own stamps. A part that it cannot read goes
// to the error handler, and key then counts as a clock, so that it keeps its
// directory.
func IsClock(e *store.Engine, key channel.Key) bool {
	clock, err := storesOwnStamps(e, key)
	if err != nil {
		e.ErrorHandler(err)
		return true
	}
	return clock
}

// ClocksAmong returns the keys of keys for which IsClock reports true. The caller does
// not hold the lock of the keys.
func ClocksAmong(e *store.Engine, keys []channel.Key) set.Set[channel.Key] {
	clocks := set.New[channel.Key]()
	for _, key := range keys {
		if IsClock(e, key) {
			clocks.Add(key)
		}
	}
	return clocks
}
