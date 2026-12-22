// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer/controller"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

type (
	// ControlState is the state of control over one channel.
	ControlState = controller.State
	// ControlUpdate is a batch of control transfers.
	ControlUpdate = control.Update[channel.Key]
	transfer      = controller.Transfer
	gate          = controller.Gate
)

// controls holds the controller of each channel that a session writes, and notifies
// handlers of every control transfer.
type controls struct {
	ins     alamos.Instrumentation
	updates observe.Observer[ControlUpdate]
	byKey   map[channel.Key]*controlled
	// unindexed holds, for each data channel with no index, its group in each session
	// that writes it.
	unindexed map[cesium.ChannelKey][]*unindexedGroup
	commands  commands
	// left counts the closes and the failed opens of shared writers. Each count comes
	// after the claims of the writer are free, and before the session gives up the
	// entries.
	left atomic.Uint64
	mu   sync.Mutex
}

// controlled is the controller of one channel, with the number of gates on it.
type controlled struct {
	c *controller.Controller
	// index is the index of the channel, or zero.
	index channel.Key
	gates int
	// clock is the entry of an index, or nil.
	clock *clockEntry
}

// clockEntry returns the entry of the clock ch, or of the group with no index whose
// first channel is ch, creating it with the controller of ch. It holds the controller
// as a gate does, until releaseClocks.
func (cs *controls) clockEntry(ch channel.Channel) (*clockEntry, error) {
	ctl, err := cs.acquire(ch)
	if err != nil {
		return nil, err
	}
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if ctl.clock == nil {
		ctl.clock = &clockEntry{
			clock:     cesium.ChannelKey(ch.Key()),
			unindexed: !ch.IsIndex,
			ctl:       ctl,
			members:   make(map[string]*clockMember),
			own:       make(map[*clockMember]*cesium.Writer),
			syncing:   make(set.Set[*cesium.Writer]),
			ins:       cs.ins,
		}
	}
	return ctl.clock, nil
}

// releaseClocks drops the hold of each handle of ws on the controller of its clock,
// which clockEntry takes.
func (cs *controls) releaseClocks(ws []*clockWriter) {
	for _, c := range ws {
		if c.unindexed != nil {
			cs.leaveUnindexed(c.unindexed, c.member.keys)
		}
		cs.release(channel.Key(c.entry.clock))
	}
}

func newControls(ins alamos.Instrumentation) *controls {
	return &controls{
		ins:       ins,
		updates:   observe.New[ControlUpdate](),
		byKey:     make(map[channel.Key]*controlled),
		unindexed: make(map[cesium.ChannelKey][]*unindexedGroup),
		commands:  commands{byKey: make(map[channel.Key]*commandTimes)},
	}
}

// unindexedGroup is the write of one session on a group of data channels with no index.
type unindexedGroup struct {
	entry *clockEntry
	// source is the channel whose stamps time the group, or nil for a group that writes
	// the stamps of the clock that storage picked for it.
	source *channel.Channel
	// w is the writer that stores the group, and clock the clock that names the group
	// in w. w is nil until the open ends, and for a session that only streams. The mu
	// of controls guards both.
	w     *cesium.Writer
	clock cesium.ChannelKey
}

// joinUnindexed records that a session writes the channels of keys, the group g, until
// leaveUnindexed.
func (cs *controls) joinUnindexed(g *unindexedGroup, keys []cesium.ChannelKey) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	for _, key := range keys {
		cs.unindexed[key] = append(cs.unindexed[key], g)
	}
}

// storeUnindexed records the writer that stores each group with no index of ws: the
// shared writer of the session, or else the own writer of the handle.
func (cs *controls) storeUnindexed(ws []*clockWriter, shared *cesium.Writer) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	for _, c := range ws {
		if c.unindexed != nil {
			c.unindexed.w, c.unindexed.clock = cmp.Or(shared, c.own), c.clock
		}
	}
}

// leaveUnindexed drops the record of joinUnindexed.
func (cs *controls) leaveUnindexed(g *unindexedGroup, keys []cesium.ChannelKey) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	for _, key := range keys {
		groups := cs.unindexed[key]
		if i := slices.Index(groups, g); i >= 0 {
			groups = slices.Delete(groups, i, i+1)
		}
		if len(groups) == 0 {
			delete(cs.unindexed, key)
			continue
		}
		cs.unindexed[key] = groups
	}
}

// syncStamps is the SyncClock of a group that takes the stamps of source. It syncs the
// clock in each open writer that can hold those stamps, and returns the errors of those
// syncs. It finds the writers at the call, since source can change its clock after the
// open. A writer that closed with no error is synced.
func (cs *controls) syncStamps(ctx context.Context, source channel.Channel) error {
	entries, groups := cs.stampsOf(source)
	var err error
	for _, e := range entries {
		err = errors.Join(err, e.syncClock(ctx))
	}
	for _, g := range groups {
		err = errors.Join(
			err,
			errors.Skip(g.w.SyncClock(ctx, g.clock), cesium.ErrWriterClosed),
		)
	}
	return err
}

// stampsOf returns the entry of each index, and each group with no index, whose open
// writers can hold the stamps of source. A source that itself takes the stamps of
// another channel leads to that channel.
func (cs *controls) stampsOf(
	source channel.Channel,
) (entries []*clockEntry, groups []unindexedGroup) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	sources, seen := []channel.Channel{source}, set.New(source.Key())
	for len(sources) > 0 {
		ch := sources[0]
		sources = sources[1:]
		if index := ch.Index(); index != 0 {
			if ctl, ok := cs.byKey[index]; ok && ctl.clock != nil &&
				!slices.Contains(entries, ctl.clock) {
				entries = append(entries, ctl.clock)
			}
			continue
		}
		for _, g := range cs.unindexed[cesium.ChannelKey(ch.Key())] {
			switch {
			case g.source == nil && g.w != nil:
				groups = append(groups, *g)
			case g.source != nil && !seen.Contains(g.source.Key()):
				seen.Add(g.source.Key())
				sources = append(sources, *g.source)
			}
		}
	}
	return entries, groups
}

// unindexedEntries returns each distinct entry of a group with no index that holds one
// of keys, in rising order of their keys.
func (cs *controls) unindexedEntries(keys []cesium.ChannelKey) []*clockEntry {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	var entries []*clockEntry
	for _, key := range keys {
		for _, g := range cs.unindexed[key] {
			if !slices.Contains(entries, g.entry) {
				entries = append(entries, g.entry)
			}
		}
	}
	slices.SortFunc(entries, func(a, b *clockEntry) int {
		return cmp.Compare(a.clock, b.clock)
	})
	return entries
}

// acquire returns the controller of ch, creating it with the concurrency of ch.
func (cs *controls) acquire(ch channel.Channel) (*controlled, error) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	key := ch.Key()
	if c, ok := cs.byKey[key]; ok {
		c.gates++
		return c, nil
	}
	concurrency := ch.Concurrency
	if ch.Virtual {
		concurrency = control.ConcurrencyShared
	}
	c, err := controller.New(controller.Config{Key: key, Concurrency: concurrency})
	if err != nil {
		return nil, err
	}
	ctl := &controlled{c: c, index: ch.Index(), gates: 1}
	cs.byKey[key] = ctl
	return ctl, nil
}

// release drops one gate from the controller of key, and the controller with its last
// gate.
func (cs *controls) release(key channel.Key) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if c, ok := cs.byKey[key]; ok {
		if c.gates--; c.gates == 0 {
			delete(cs.byKey, key)
		}
	}
}

// states returns the state of control over each channel that a gate controls.
func (cs *controls) states() []ControlState {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	states := make([]ControlState, 0, len(cs.byKey))
	for _, c := range cs.byKey {
		if s := c.c.LeadingState(); s != nil {
			states = append(states, *s)
		}
	}
	return states
}

// heldIndexed reports whether a gate controls a channel indexed by index that written
// does not hold.
func (cs *controls) heldIndexed(index channel.Key, written set.Set[channel.Key]) bool {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	for key, c := range cs.byKey {
		if c.index != index || key == index || written.Contains(key) {
			continue
		}
		if c.c.LeadingState() != nil {
			return true
		}
	}
	return false
}

func (cs *controls) notify(transfers []transfer) {
	transfers = slices.DeleteFunc(
		transfers,
		func(t transfer) bool { return !t.Occurred() },
	)
	if len(transfers) > 0 {
		cs.updates.Notify(context.Background(), ControlUpdate{Transfers: transfers})
	}
}

// gates is the hold of one session on the control of its channels. A persist only
// session holds no gates: it commands nothing.
type gates struct {
	controls *controls
	// cfg is the config of the session, which a later open of a gate reads.
	cfg    Config
	byKey  map[channel.Key]*gate
	groups map[channel.Key]*group
	// written holds the channels that the session writes.
	written set.Set[channel.Key]
	// flight is the running write, which marks each gate whose control it reads.
	flight *controller.Flight
	// dropped holds the leased channels of the running write that lost control while it
	// waited, and that it no longer sends.
	dropped channel.Keys
	// sent holds the keys of each clock whose call the running write has begun.
	sent [][]cesium.ChannelKey
}

// group is the index of the session and the data channels it indexes.
type group struct {
	// dataAuth is the last authority of each data channel. The index takes the highest
	// unless a SetAuthority names it.
	dataAuth map[channel.Key]control.Authority
	// written is true when the session writes the index.
	written bool
}

// openGates opens a gate on each channel of cfg that the session writes, indexes and
// virtual channels first, and returns the transfers of the opens. On an error it
// releases the gates it opened.
func (cs *controls) openGates(
	cfg Config,
	channels []channel.Channel,
) (g *gates, transfers []transfer, err error) {
	if cfg.Start.IsZero() {
		cfg.Start = telem.Now()
	}
	g = &gates{
		controls: cs,
		cfg:      cfg,
		byKey:    make(map[channel.Key]*gate, len(channels)),
		groups:   make(map[channel.Key]*group),
		written:  set.New[channel.Key](),
		flight:   controller.NewFlight(),
	}
	defer func() {
		if err != nil {
			g.release()
			g, transfers = nil, nil
		}
	}()
	byKey := make(map[channel.Key]channel.Channel, len(channels))
	for _, ch := range channels {
		byKey[ch.Key()] = ch
	}
	persistOnly := cfg.Mode == ModePersistOnly
	for i, key := range cfg.Keys {
		ch, ok := byKey[key]
		if !ok {
			return g, transfers, errors.Newf("no channel for key %v of the writer", key)
		}
		if (!ch.Virtual && !ch.IsIndex) || (ch.Virtual && persistOnly) {
			continue
		}
		if transfers, err = g.open(
			cfg.Authorities[i],
			cfg.ErrOnUnauthorized,
			ch,
			transfers,
		); err != nil {
			return g, transfers, err
		}
		if ch.IsIndex {
			g.group(key).written = true
		}
	}
	g.shareSets(cfg.TimeGroups, byKey)
	for i, key := range cfg.Keys {
		ch := byKey[key]
		if ch.Virtual || ch.IsIndex {
			continue
		}
		if transfers, err = g.open(
			cfg.Authorities[i],
			cfg.ErrOnUnauthorized,
			ch,
			transfers,
		); err != nil {
			return g, transfers, err
		}
		// A channel with no index channel keeps its gate by its own key, since storage
		// can move it to another clock.
		if ch.Index() != 0 {
			g.group(ch.Index()).dataAuth[key] = cfg.Authorities[i]
		}
	}
	return g, transfers, nil
}

// open opens the gate of the session on ch at auth, and appends its transfer to
// transfers. A persist only session opens no gate. An open below the authority of the
// holder fails when errOnUnauthorized is true.
func (g *gates) open(
	auth control.Authority,
	errOnUnauthorized *bool,
	ch channel.Channel,
	transfers []transfer,
) ([]transfer, error) {
	cfg := g.cfg
	g.written.Add(ch.Key())
	if cfg.Mode == ModePersistOnly {
		return transfers, nil
	}
	ctl, err := g.controls.acquire(ch)
	if err != nil {
		return transfers, err
	}
	key := ch.Key()
	gt, t, err := ctl.c.OpenGate(controller.GateConfig{
		TimeRange:             cfg.Start.Range(telem.TimeStampMax),
		Subject:               cfg.ControlSubject,
		Authority:             auth,
		ErrOnUnauthorizedOpen: errOnUnauthorized,
		Flight:                g.flight,
	})
	if err != nil {
		g.controls.release(key)
		return transfers, channel.Error{Key: key, Err: err}
	}
	g.byKey[key] = gt
	return append(transfers, t), nil
}

// shareSets gives the indexes of each set of groups one map of data authorities, so
// that each index of a set takes the highest authority of the data channels of the
// set, and a change of authority of one of them moves every index of the set.
func (g *gates) shareSets(
	groups []channel.Keys,
	byKey map[channel.Key]channel.Channel,
) {
	if len(groups) == 0 {
		return
	}
	indexOf := func(k channel.Key) channel.Key { return byKey[k].Index() }
	for _, ts := range newTimeSets(groups, indexOf) {
		if len(ts.indexes) < 2 {
			continue
		}
		auths := make(map[channel.Key]control.Authority)
		for _, index := range ts.indexes {
			g.group(index).dataAuth = auths
		}
	}
}

func (g *gates) group(index channel.Key) *group {
	grp, ok := g.groups[index]
	if !ok {
		grp = &group{dataAuth: make(map[channel.Key]control.Authority)}
		g.groups[index] = grp
	}
	return grp
}

// join opens the gate of the session on index at the highest authority of the data
// channels of index that the session writes, and makes the session a writer of index.
// It appends the transfer of the open to transfers. The open does not fail below the
// holder of index: the session then lacks control of it.
func (g *gates) join(index channel.Channel, transfers []transfer) ([]transfer, error) {
	grp := g.group(index.Key())
	var auth control.Authority
	for _, a := range grp.dataAuth {
		auth = max(auth, a)
	}
	transfers, err := g.open(auth, new(false), index, transfers)
	if err == nil {
		grp.written = true
	}
	return transfers, err
}

// leads reports whether the session leads the control of key, or holds no gate of key.
func (g *gates) leads(key cesium.ChannelKey) bool {
	gt, ok := g.byKey[channel.Key(key)]
	return !ok || gt.Leads()
}

// lacks reports whether the session lacks control of key. It takes only the read lock
// of the channel's region, which no caller holds while it calls Cesium, so Cesium can
// call it under a claim lock.
func (g *gates) lacks(key cesium.ChannelKey) bool {
	gt, ok := g.byKey[channel.Key(key)]
	return ok && !gt.Authorized()
}

// skipWrite reports whether a write skips key because the session lacks control of it.
// When the session has control, skipWrite marks the write of key in flight until end.
// Like lacks, it takes only the read lock of the channel's region.
func (g *gates) skipWrite(key cesium.ChannelKey) bool {
	gt, ok := g.byKey[channel.Key(key)]
	return ok && !gt.Enter()
}

// exclude returns fr without the channels that the write lacks control of, and true
// when it left one out. It marks the channels it keeps, as skipWrite does.
func (g *gates) exclude(fr frame.Frame) (frame.Frame, bool) {
	var refused channel.Keys
	for rawI, key := range fr.RawKeys() {
		if !fr.ShouldExcludeRaw(rawI) && g.skipWrite(uint32(key)) {
			refused = append(refused, key)
		}
	}
	return fr.ExcludeKeys(refused), len(refused) > 0
}

// drain waits until the writes that lost control to the running write end. The caller
// holds no lock. Before each wait, drain drops the channels that the running write lost
// and has not sent, as drop does. When drop returns true, drain returns true at once,
// and the caller reads control of unwritten, the keys of the clock that the write calls
// Cesium for next, again. When drain returns false, the write begins the call of
// unwritten.
func (g *gates) drain(
	ctx context.Context,
	unwritten []cesium.ChannelKey,
) (bool, error) {
	for {
		pending := g.flight.Pending()
		if pending == nil {
			if unwritten != nil {
				g.sent = append(g.sent, unwritten)
			}
			return false, nil
		}
		if g.drop(unwritten) {
			return true, nil
		}
		select {
		case <-pending:
		case <-g.flight.Lost():
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
}

// wait waits until done closes. The caller holds no lock. The write that closes done
// can wait for the running write in turn, so as drain does, wait drops the channels
// that the running write lost before each wait. It returns true at once when drop does.
func (g *gates) wait(
	ctx context.Context,
	done <-chan struct{},
	unwritten []cesium.ChannelKey,
) (bool, error) {
	for {
		if g.drop(unwritten) {
			return true, nil
		}
		select {
		case <-done:
			return false, nil
		case <-g.flight.Lost():
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
}

// drop drops the channels that the running write lost and has not sent to Cesium, so
// that no write waits for them, and keeps the others until the write ends. The keys of
// unwritten, the clock that the write calls Cesium for next, count as not sent. drop
// returns true when it dropped one of them, and the caller then reads control of that
// clock again. It adds each other dropped channel, which is leased, to dropped. A write
// calls drop before each wait, so a write that waits for it does not wait in turn.
func (g *gates) drop(unwritten []cesium.ChannelKey) bool {
	start := len(g.dropped)
	g.dropped = g.flight.Drop(g.dropped, func(key channel.Key) bool {
		return !slices.Contains(unwritten, uint32(key)) && g.isSent(key)
	})
	others := slices.DeleteFunc(g.dropped[start:], func(key channel.Key) bool {
		return slices.Contains(unwritten, uint32(key))
	})
	reread := start+len(others) < len(g.dropped)
	g.dropped = g.dropped[:start+len(others)]
	return reread
}

// discard returns fr without the channels that the running write dropped.
func (g *gates) discard(fr frame.Frame) frame.Frame {
	if len(g.dropped) == 0 {
		return fr
	}
	return fr.ExcludeKeys(g.dropped)
}

// isSent reports whether the running write has begun the call of the clock of key.
func (g *gates) isSent(key channel.Key) bool {
	for _, keys := range g.sent {
		if slices.Contains(keys, uint32(key)) {
			return true
		}
	}
	return false
}

// end ends the running write, so that no other write waits for it.
func (g *gates) end() {
	g.flight.End()
	g.dropped = g.dropped[:0]
	g.sent = g.sent[:0]
}

// setAuthority sets the authority of the session over its channels. Naming a data
// channel also moves its written index to the highest authority across the index's data
// channels, unless cfg names the index too. It returns an error when the authority
// count is neither 1 nor the channel count.
func (g *gates) setAuthority(cfg Config) ([]transfer, error) {
	if len(cfg.Authorities) == 0 {
		return nil, nil
	}
	if len(cfg.Authorities) != 1 && len(cfg.Authorities) != len(cfg.Keys) {
		return nil, errors.Wrap(
			validate.ErrValidation,
			"authority count must be 1 or equal to channel count",
		)
	}
	auths := g.authorities(cfg)
	transfers := make([]transfer, 0, len(auths))
	for key, gt := range g.byKey {
		if auth, ok := auths[key]; ok {
			transfers = append(transfers, gt.SetAuthority(auth))
		}
	}
	return transfers, nil
}

// authorities returns the authority that cfg sets on each channel, and the authority it
// moves each written index to.
func (g *gates) authorities(cfg Config) map[channel.Key]control.Authority {
	auths := make(map[channel.Key]control.Authority, len(g.byKey))
	if len(cfg.Keys) == 0 {
		for key := range g.byKey {
			auths[key] = cfg.Authorities[0]
		}
		for _, grp := range g.groups {
			for k := range grp.dataAuth {
				grp.dataAuth[k] = cfg.Authorities[0]
			}
		}
		return auths
	}
	var (
		explicit = set.New[channel.Key]()
		moved    = set.New[channel.Key]()
	)
	for i, key := range cfg.Keys {
		auth := cfg.Authorities[0]
		if len(cfg.Authorities) > 1 {
			auth = cfg.Authorities[i]
		}
		auths[key] = auth
		if _, isIndex := g.groups[key]; isIndex {
			explicit.Add(key)
			continue
		}
		for index, grp := range g.groups {
			if _, ok := grp.dataAuth[key]; ok {
				grp.dataAuth[key] = auth
				moved.Add(index)
			}
		}
	}
	for index, grp := range g.groups {
		if !grp.written || explicit.Contains(index) || !moved.Contains(index) {
			continue
		}
		var highest control.Authority
		for _, a := range grp.dataAuth {
			highest = max(highest, a)
		}
		auths[index] = highest
	}
	return auths
}

// endsDomain reports whether the session writes the index clock, and whether it refuses
// to end the domain of clock because another session controls a channel that clock
// indexes. A caller with an entry on clock holds its read lock, so that no transfer on
// the clock lands before the end.
func (g *gates) endsDomain(clock cesium.ChannelKey) (writes, refused bool) {
	index := channel.Key(clock)
	grp, ok := g.groups[index]
	if !ok || !grp.written {
		return false, false
	}
	return true, g.controls.heldIndexed(index, g.written)
}

// release releases every gate of the session and returns the transfers.
func (g *gates) release() []transfer {
	transfers := make([]transfer, 0, len(g.byKey))
	for key, gt := range g.byKey {
		t := gt.Release()
		transfers = append(transfers, t)
		g.controls.release(key)
	}
	g.byKey = nil
	return transfers
}

// nameHolder names, in a cesium.HeldError refusal, the writer that holds the part of
// the refused time range that the call reached, and that part, or the held time range
// when the call reached none of it. A refused open reaches the nanosecond at its
// start. It names the holder that controls the channel, or else the only holder, and
// otherwise "a writer". The refusal matches control.ErrHeld and keeps the storage
// refusal as its cause. A refused write or commit stays a validation error, and a
// refused open or delete wraps control.ErrUnauthorized. It returns any other error
// unchanged.
func (cs *controls) nameHolder(err error) error {
	held, ok := errors.AsType[cesium.HeldError](err)
	if !ok {
		return err
	}
	reached := held.Reached
	if reached.IsZero() {
		reached = held.TimeRange
	}
	return cs.name(err, held, reached)
}

// name names the holder of held, the refusal in err, as the holder of tr.
func (cs *controls) name(err error, held cesium.HeldError, tr telem.TimeRange) error {
	var chErr cesium.ChannelError
	if !errors.As(err, &chErr) {
		return err
	}
	holder := "a writer"
	if subject, ok := cs.holder(channel.Key(chErr.Key), held.Holders); ok {
		holder = "writer " + subject.String()
	}
	// A refused write or commit stays a validation error, and a refused delete an
	// unauthorized one. Both carry control.ErrHeld, which the codec sends as their
	// type, and keep the storage refusal as a secondary cause.
	refusal := errors.Wrapf(
		control.ErrHeld,
		"cannot access time range %v because %s holds it",
		tr,
		holder,
	)
	if errors.Is(err, validate.ErrValidation) {
		refusal = errors.Mark(errors.Wrapf(
			validate.ErrValidation,
			"cannot write to time range %v because %s holds it",
			tr,
			holder,
		), control.ErrHeld)
	}
	return channel.Error{Key: channel.Key(chErr.Key), Err: errors.Combine(refusal, err)}
}

// holder returns the subject among holders that controls key, or else the only holder.
func (cs *controls) holder(key channel.Key, holders []any) (control.Subject, bool) {
	cs.mu.Lock()
	c, ok := cs.byKey[key]
	cs.mu.Unlock()
	if ok {
		if state := c.c.LeadingState(); state != nil {
			for _, h := range holders {
				if s, ok := h.(control.Subject); ok && s.Key == state.Subject.Key {
					return s, true
				}
			}
		}
	}
	if len(holders) != 1 {
		return control.Subject{}, false
	}
	s, ok := holders[0].(control.Subject)
	return s, ok
}
