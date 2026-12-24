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
	// groups holds, for each stored channel, its group in each session that writes it.
	groups   map[cesium.ChannelKey][]*group
	commands commands
	// left counts the closes and the failed opens of shared writers. Each count comes
	// after the claims of the writer are free, and before the session gives up the
	// entries.
	left atomic.Uint64
	mu   sync.Mutex
}

// controlled is the controller of one channel, with the number of holds on it: its
// gates, the groups that start with it, and its followers.
type controlled struct {
	c     *controller.Controller
	gates int
	// followers counts the groups that take the stamps of the channel.
	followers atomic.Int64
	// turns counts the turns of sessions on the channel while it has followers: each
	// move of the channel to another writer, and each lose.
	turns atomic.Uint64
	// lost counts the turns whose samples streamed and are not stored.
	lost atomic.Uint64
	// source is the channel whose stamps the last session that stored the channel took,
	// or nil when it wrote the stamps itself.
	source atomic.Pointer[controlled]
	// left holds, for each clock that a session wrote the channel on and closed, the
	// turns that the session had seen. The next session on the clock can go on in its
	// domain, so it starts from them. The mu of controls guards it.
	left map[cesium.ChannelKey]uint64
	// entry is the entry of the group whose first channel this is, or nil.
	entry *groupEntry
}

// lose counts a turn that streamed samples of the channel and did not store them, while
// the channel has followers. A follower counts the samples of the channel, so it cannot
// find the time of a later value. The values that already wait do so on the clock of
// the channel, which the session of its source writes, so that is a turn there too.
func (c *controlled) lose() {
	if c.followers.Load() == 0 {
		return
	}
	c.lost.Add(1)
	// Two channels can take their times from each other.
	seen := make(set.Set[*controlled], 1)
	for ctl := c; ctl != nil && !seen.Contains(ctl); ctl = ctl.source.Load() {
		seen.Add(ctl)
		ctl.turns.Add(1)
	}
}

// groupEntry returns the entry of the group whose first channel is ch, creating it with
// the controller of ch. It holds the controller as a gate does, until releaseGroups.
func (cs *controls) groupEntry(ch channel.Channel) (*groupEntry, error) {
	ctl, err := cs.acquire(ch)
	if err != nil {
		return nil, err
	}
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if ctl.entry == nil {
		ctl.entry = &groupEntry{
			first:   cesium.ChannelKey(ch.Key()),
			members: make(map[string]*groupMember),
			ins:     cs.ins,
		}
	}
	return ctl.entry, nil
}

// follow counts a group that takes the stamps of source, and holds the controller of
// source as a gate does, until releaseGroups.
func (cs *controls) follow(source channel.Channel) (*controlled, error) {
	ctl, err := cs.acquire(source)
	if err != nil {
		return nil, err
	}
	ctl.followers.Add(1)
	return ctl, nil
}

// releaseGroups drops the group of each handle of ws, and its holds on the controllers
// that groupEntry and follow take.
func (cs *controls) releaseGroups(ws []*clockWriter) {
	for _, c := range ws {
		cs.leaveGroup(c.group, c.member.keys)
		cs.release(channel.Key(c.entry.first))
		if c.group.followed != nil {
			c.group.followed.followers.Add(-1)
			cs.release(c.group.source.Key())
		}
	}
}

func newControls(ins alamos.Instrumentation) *controls {
	return &controls{
		ins:      ins,
		updates:  observe.New[ControlUpdate](),
		byKey:    make(map[channel.Key]*controlled),
		groups:   make(map[cesium.ChannelKey][]*group),
		commands: commands{byKey: make(map[channel.Key]*commandTimes)},
	}
}

// group is the write of one session on a group of stored channels.
type group struct {
	entry *groupEntry
	// source is the channel whose stamps time the group, or nil for a group that writes
	// the stamps of the clock that storage picked for it.
	source *channel.Channel
	// followed is the controller of source, or nil with no source. lost is its count of
	// lost turns at the open.
	followed *controlled
	lost     uint64
	// w is the writer that stores the group, and clock the clock that names the group
	// in w. w is nil until the open ends, and for a session that only streams. The mu
	// of controls guards both.
	w     *cesium.Writer
	clock cesium.ChannelKey
}

// joinGroup records that a session writes the channels of keys, the group g, until
// leaveGroup.
func (cs *controls) joinGroup(g *group, keys []cesium.ChannelKey) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	for _, key := range keys {
		cs.groups[key] = append(cs.groups[key], g)
	}
}

// storeGroups records the writer that stores each group of ws: the shared writer of the
// session, or else the own writer of the handle.
func (cs *controls) storeGroups(ws []*clockWriter, shared *cesium.Writer) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	for _, c := range ws {
		c.group.w, c.group.clock = cmp.Or(shared, c.own), c.clock
	}
}

// leaveGroup drops the record of joinGroup.
func (cs *controls) leaveGroup(g *group, keys []cesium.ChannelKey) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	for _, key := range keys {
		groups := cs.groups[key]
		if i := slices.Index(groups, g); i >= 0 {
			groups = slices.Delete(groups, i, i+1)
		}
		if len(groups) == 0 {
			delete(cs.groups, key)
			continue
		}
		cs.groups[key] = groups
	}
}

// syncStamps is the SyncClock of a group that takes the stamps of source. It syncs the
// clock in each open writer that can hold those stamps, and returns the errors of those
// syncs. It finds the writers at the call, since source can change its clock after the
// open. A writer that closed with no error is synced.
func (cs *controls) syncStamps(ctx context.Context, source channel.Channel) error {
	var err error
	for _, g := range cs.stampsOf(source) {
		err = errors.Join(
			err,
			errors.Skip(g.w.SyncClock(ctx, g.clock), cesium.ErrWriterClosed),
		)
	}
	return err
}

// stampsOf returns each group whose open writer can hold the stamps of source. A source
// that itself takes the stamps of another channel leads to that channel.
func (cs *controls) stampsOf(source channel.Channel) []group {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	var groups []group
	sources, seen := []channel.Channel{source}, set.New(source.Key())
	for len(sources) > 0 {
		ch := sources[0]
		sources = sources[1:]
		for _, g := range cs.groups[cesium.ChannelKey(ch.Key())] {
			switch {
			case g.source == nil && g.w != nil:
				groups = append(groups, *g)
			case g.source != nil && !seen.Contains(g.source.Key()):
				seen.Add(g.source.Key())
				sources = append(sources, *g.source)
			}
		}
	}
	return groups
}

// entriesOf returns each distinct entry of a group that holds one of keys, in rising
// order of their first channels.
func (cs *controls) entriesOf(keys []cesium.ChannelKey) []*groupEntry {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	var entries []*groupEntry
	for _, key := range keys {
		for _, g := range cs.groups[key] {
			if !slices.Contains(entries, g.entry) {
				entries = append(entries, g.entry)
			}
		}
	}
	slices.SortFunc(entries, func(a, b *groupEntry) int {
		return cmp.Compare(a.first, b.first)
	})
	return entries
}

// acquire returns the controller of ch, creating it with shared concurrency for a
// virtual channel and exclusive concurrency for a stored one.
func (cs *controls) acquire(ch channel.Channel) (*controlled, error) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	key := ch.Key()
	if c, ok := cs.byKey[key]; ok {
		c.gates++
		return c, nil
	}
	concurrency := control.ConcurrencyExclusive
	if ch.Virtual {
		concurrency = control.ConcurrencyShared
	}
	c, err := controller.New(controller.Config{Key: key, Concurrency: concurrency})
	if err != nil {
		return nil, err
	}
	ctl := &controlled{c: c, gates: 1}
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
	byKey    map[channel.Key]*gate
	// controlled holds the controller of each channel with a gate.
	controlled map[channel.Key]*controlled
	// flight is the running write, which marks each gate whose control it reads.
	flight *controller.Flight
	// dropped holds the leased channels of the running write that lost control while it
	// waited, and that it no longer sends.
	dropped channel.Keys
	// sent holds the keys of each group whose call the running write has begun.
	sent [][]cesium.ChannelKey
}

// openGates opens a gate on each channel of cfg that the session writes, the virtual
// channels first, and returns the transfers of the opens. On an error it releases the
// gates it opened.
func (cs *controls) openGates(
	cfg Config,
	channels []channel.Channel,
) (g *gates, transfers []transfer, err error) {
	if cfg.Start.IsZero() {
		cfg.Start = telem.Now()
	}
	g = &gates{
		controls:   cs,
		byKey:      make(map[channel.Key]*gate, len(channels)),
		controlled: make(map[channel.Key]*controlled, len(channels)),
		flight:     controller.NewFlight(),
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
		if !ch.Virtual || persistOnly {
			continue
		}
		if transfers, err = g.open(cfg, cfg.Authorities[i], ch, transfers); err != nil {
			return g, transfers, err
		}
	}
	for i, key := range cfg.Keys {
		ch := byKey[key]
		if ch.Virtual {
			continue
		}
		if transfers, err = g.open(cfg, cfg.Authorities[i], ch, transfers); err != nil {
			return g, transfers, err
		}
	}
	return g, transfers, nil
}

// open opens the gate of the session of cfg on ch at auth, and appends its transfer to
// transfers. A persist only session opens no gate.
func (g *gates) open(
	cfg Config,
	auth control.Authority,
	ch channel.Channel,
	transfers []transfer,
) ([]transfer, error) {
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
		ErrOnUnauthorizedOpen: cfg.ErrOnUnauthorized,
		Flight:                g.flight,
	})
	if err != nil {
		g.controls.release(key)
		return transfers, channel.Error{Key: key, Err: err}
	}
	g.byKey[key], g.controlled[key] = gt, ctl
	return append(transfers, t), nil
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
// and the caller reads control of unwritten, the keys of the group that the write calls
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
// unwritten, the group that the write calls Cesium for next, count as not sent. drop
// returns true when it dropped one of them, and the caller then reads control of that
// group again. It adds each other dropped channel, which is leased, to dropped. A write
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

// isSent reports whether the running write has begun the call of the group of key.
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

// setAuthority sets the authority of the session over the channels of cfg, or over all
// of its channels when cfg names none. It returns an error when the authority count is
// neither 1 nor the channel count.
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
	transfers := make([]transfer, 0, len(g.byKey))
	if len(cfg.Keys) == 0 {
		for _, gt := range g.byKey {
			transfers = append(transfers, gt.SetAuthority(cfg.Authorities[0]))
		}
		return transfers, nil
	}
	auths := make(map[channel.Key]control.Authority, len(cfg.Keys))
	for i, key := range cfg.Keys {
		auths[key] = cfg.Authorities[min(i, len(cfg.Authorities)-1)]
	}
	for key, auth := range auths {
		if gt, ok := g.byKey[key]; ok {
			transfers = append(transfers, gt.SetAuthority(auth))
		}
	}
	return transfers, nil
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
