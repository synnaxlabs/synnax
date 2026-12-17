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
	"context"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// clockEntry orders the calls of the sessions on one live clock against the transfers
// of its control. A transfer takes mu to write. A call through the entry's writer, and
// an end of domain, hold mu to read across the call. A write or commit through an own
// writer holds it only to read control of its channels, so no transfer waits for its
// Cesium call. Each call thus reads control of its channels on the clock at one state,
// and a session that is refused does not wait for the holder. On the pointer log, the
// entry also holds the Cesium writer of the clock, which the session that holds the
// clock's control writes through. A transfer of control moves no samples. At the first
// write of the new holder, the uncommitted samples of the old holder commit first, and
// then the writer moves to the new holder, as one event under mu.
//
// Lock order: mu, then a Cesium claim, then a gate region. The skip predicate of a
// session never takes mu, and no path takes mu while it holds a claim or a region lock.
// An open and an end of domain also take controls.mu, and then a controller, under mu.
// A write waits for the writes that lost control to it only while it holds none of
// these locks, and then takes mu to move the writer.
type clockEntry struct {
	mu    sync.RWMutex
	clock cesium.ChannelKey
	ctl   *controlled
	// members holds the sessions that write the clock, by the key of their control
	// subject.
	members map[string]*clockMember
	holder  *clockMember
	// owner is the session that w was opened or handed to. It is the holder, or the
	// last holder while no session leads the clock.
	owner *clockMember
	w     *cesium.Writer
	// end is the end of the last commit of a writer of the entry, as of the last
	// transfer, which folds it in from the old holder.
	end telem.TimeStamp
	// syncs counts the syncs of w. The holder syncs w under mu held to read.
	syncs atomic.Uint64
	// own holds the writers of the clock that sessions that only persist own, on the
	// pointer log. Writers of data against the clock's stamps sync them with w. Their
	// sessions use them under mu held to read.
	own map[*clockMember]*cesium.Writer
	ins alamos.Instrumentation
}

// clockMember is one session that writes the clock of an entry.
type clockMember struct {
	// subject is the control subject of the session, which names it as the holder of
	// the writer it opens.
	subject control.Subject
	// keys are the keys of the session on the clock. Only add changes them.
	keys []cesium.ChannelKey
	// positions maps each key of keys to its first position once keys holds more than
	// linearKeyLimit keys, and is nil until then.
	positions map[cesium.ChannelKey]int
	// end is the end of the last commit of the session, or the session's start, which a
	// commit without the clock returns, as a writer with nothing to commit does. last
	// is the end of its last commit through the entry's writer, or zero.
	end, last telem.TimeStamp
	// pending is true when the session wrote samples since its last commit.
	pending bool
	// syncMark is one above the syncs of the entry's writer when a transfer moved the
	// writer from the session while a commit of the session was unsynced. Until the
	// writer syncs again, the session's own sync syncs the writer.
	syncMark uint64
	// commitMark is one above the syncs of the entry's writer at the last commit of the
	// session through it. A sync since covers that commit.
	commitMark uint64
	// err is the error of the writer that the entry opened or closed for the member,
	// which its next call returns.
	err error
	// lost holds the error of a transfer, or of a sync or close of the writer, that
	// lost samples that the session wrote. Its next commit, sync, or close returns it
	// once.
	lost atomic.Pointer[error]
	// closed is true once the own writer of the session in the entry's own closed. Its
	// close sets it under the entry's lock to read.
	closed bool
}

// linearKeyLimit is the most keys of a member that position scans instead of looking a
// key up in a map. A scan of a few keys costs less than a map lookup.
const linearKeyLimit = 8

func newClockMember(
	subject control.Subject,
	keys []cesium.ChannelKey,
	end telem.TimeStamp,
) *clockMember {
	m := &clockMember{subject: subject, keys: keys, end: end}
	m.index(0)
	return m
}

// add appends key to the keys of m.
func (m *clockMember) add(key cesium.ChannelKey) {
	m.keys = append(m.keys, key)
	m.index(len(m.keys) - 1)
}

// index maps the keys of m from position from on, once m holds more than
// linearKeyLimit keys.
func (m *clockMember) index(from int) {
	if len(m.keys) <= linearKeyLimit {
		return
	}
	if m.positions == nil {
		from = 0
		m.positions = make(map[cesium.ChannelKey]int, len(m.keys))
	}
	for i, key := range m.keys[from:] {
		if _, ok := m.positions[key]; !ok {
			m.positions[key] = from + i
		}
	}
}

// position returns the first position of key in the keys of m, and false when m does
// not hold key.
func (m *clockMember) position(key cesium.ChannelKey) (int, bool) {
	if m.positions == nil {
		i := slices.Index(m.keys, key)
		return i, i >= 0
	}
	i, ok := m.positions[key]
	return i, ok
}

// heldBy reports whether fr holds a series of one of the keys of m.
func (m *clockMember) heldBy(fr cesium.Frame) bool {
	for i, key := range fr.RawKeys() {
		if fr.ShouldExcludeRaw(i) {
			continue
		}
		if _, ok := m.position(key); ok {
			return true
		}
	}
	return false
}

// lose records err as the loss of the samples that m wrote before the writer moved
// from it. A sync of another member calls it under the entry's lock to read, so it
// changes only the atomic mark.
func (m *clockMember) lose(err error) { m.lost.Store(&err) }

// takeLost returns the loss of m and clears it, or nil when m lost no samples.
func (m *clockMember) takeLost() error {
	if err := m.lost.Swap(nil); err != nil {
		return *err
	}
	return nil
}

// follow makes the session that leads the clock's control the holder of e. The writer
// of e moves to it at its first write, or opens for it when e has none. While no
// session leads, the writer keeps the samples of its owner. The caller holds e.mu.
func (e *clockEntry) follow(ctx context.Context, ts *cesium.DB) {
	var leader *clockMember
	if st := e.ctl.c.LeadingState(); st != nil {
		leader = e.members[st.Subject.Key]
	}
	if leader != nil && leader == e.holder {
		return
	}
	if e.holder != nil {
		e.end = max(e.end, e.holder.last)
		e.holder = nil
	}
	if leader == nil {
		if e.w != nil && !e.member(e.owner) {
			e.warn(
				e.w.Close(ctx),
				"failed to close the writer of a clock with no leader",
			)
			e.w, e.owner = nil, nil
		}
		return
	}
	e.holder = leader
	if leader.err != nil || e.w != nil {
		return
	}
	e.w, leader.err = ts.OpenWriter(ctx, e.config(leader))
	e.owner = leader
}

// config returns the config of the writer of e for leader. The writer starts after the
// session's own last commit and after the commits of the entry's writers. On a fresh
// entry, e.end is zero, so the open starts at the session's own start and refuses
// stored data there.
func (e *clockEntry) config(leader *clockMember) cesium.WriterConfig {
	return cesium.WriterConfig{
		Channels: leader.keys,
		Clock:    e.clock,
		Start:    max(e.end, leader.end),
		Holder:   leader.subject,
	}
}

// handOver hands the writer of e to its holder, at the holder's first write since it
// took the clock. The uncommitted samples of the owner commit first while it is a
// member, with no skip, since the owner no longer holds the clock. The commit does not
// sync: the next sync of the writer, or else the owner's own sync or close, does. The
// owner's sync does so only for a commit of the owner, at the transfer or before it,
// that no sync covers. A commit that fails breaks the writer, so it logs a warning and
// records the loss on the owner, and the handoff then closes the writer and opens one
// for the holder. The caller holds e.mu.
func (e *clockEntry) handOver(ctx context.Context, ts *cesium.DB) {
	e.settle(ctx)
	e.handTo(ctx, ts, e.holder, e.config(e.holder))
}

// settle commits the uncommitted samples of the owner of the writer of e while it is a
// member, with no skip, as the first step of a move of the writer. A commit that fails
// logs a warning and records the loss on the owner. The caller holds e.mu.
func (e *clockEntry) settle(ctx context.Context) {
	owner := e.owner
	if e.member(owner) && owner.pending {
		if err := e.commitTransfer(ctx, owner); err != nil {
			owner.lose(err)
			e.warn(err, "failed to commit the samples of the last holder of a clock")
		}
	}
	if e.member(owner) && owner.commitMark > e.syncs.Load() {
		owner.syncMark = owner.commitMark
	}
	e.end = max(e.end, owner.last)
}

// release frees the clock of e for a session that takes it with a writer of its own:
// the samples of the owner commit first, as at a handoff, and the writer of e closes,
// which syncs it. Each own writer of the clock then syncs, so the stamps that a writer
// of data against the clock wrote against are durable. A failed close records the loss
// on each member whose commit no sync covered. The caller holds e.mu.
func (e *clockEntry) release(ctx context.Context) error {
	if e.w != nil {
		e.settle(ctx)
		err := e.w.Close(ctx)
		if err != nil {
			e.loseMarked(nil, err)
		}
		e.syncs.Add(1)
		e.w, e.owner = nil, nil
		if err != nil {
			return err
		}
	}
	return e.syncOwn(ctx)
}

// syncOwn syncs each own writer of the clock of e. It skips one that closed with no
// error, which is synced and stays in e.own until its session removes it. One whose
// close failed returns the error of that close. The caller holds e.mu.
func (e *clockEntry) syncOwn(ctx context.Context) error {
	var err error
	for _, w := range e.own {
		err = errors.Join(err, errors.Skip(w.Sync(ctx), cesium.ErrWriterClosed))
	}
	return err
}

// syncLeft syncs each writer of own that left e.own since, as syncOwn does. The
// caller holds e.mu.
func (e *clockEntry) syncLeft(
	ctx context.Context,
	own map[*clockMember]*cesium.Writer,
) error {
	var err error
	for m, w := range own {
		if _, ok := e.own[m]; !ok {
			err = errors.Join(err, errors.Skip(w.Sync(ctx), cesium.ErrWriterClosed))
		}
	}
	return err
}

// closedOwn returns the own writers of the clock of e that closed and did not leave
// e.own yet, or nil when there are none. The caller holds e.mu.
func (e *clockEntry) closedOwn() map[*clockMember]*cesium.Writer {
	var closed map[*clockMember]*cesium.Writer
	for m, w := range e.own {
		if m.closed {
			if closed == nil {
				closed = make(map[*clockMember]*cesium.Writer)
			}
			closed[m] = w
		}
	}
	return closed
}

// handTo opens an inheriting writer of cfg for leader, and a handoff gives it every key
// of the writer of e, with its open segments and the records that the old writer did
// not log. The old writer then closes with nothing to sync, so the marks of the members
// stay until the next sync of the new writer. On a failure, each writer closes, and the
// close of the old writer counts as a sync: a close that fails records its error as the
// loss of each marked member. The samples of an owner that left with uncommitted
// samples drop. After a refusal, leader opens a writer of its own, and after any other
// failure, leader keeps the errors of the handoff and the close. The caller holds e.mu.
func (e *clockEntry) handTo(
	ctx context.Context,
	ts *cesium.DB,
	leader *clockMember,
	cfg cesium.WriterConfig,
) {
	owner, old := e.owner, e.w
	inheriting := cfg
	inheriting.Inheriting = true
	w, err := ts.OpenWriter(ctx, inheriting)
	if err == nil {
		if err = ts.Handoff(ctx, old, w); err != nil {
			err = errors.Join(err, w.Close(ctx))
			w = nil
		}
	}
	closeErr := old.Close(ctx)
	e.w, e.owner = w, leader
	if err == nil {
		e.warn(closeErr, "failed to close the writer of a clock after its handoff")
		return
	}
	if closeErr != nil {
		e.loseMarked(nil, closeErr)
		err = errors.Join(err, closeErr)
	}
	e.syncs.Add(1)
	refused, dropped := errors.Is(err, cesium.ErrHandoffRefused), owner.pending
	owner.pending = false
	switch {
	case dropped:
		e.ins.L.Warn(
			"dropped the uncommitted samples of a session that left a clock",
			zap.Uint32("clock", e.clock),
			zap.Error(err),
		)
	case refused:
		e.ins.L.Debug(
			"refused to hand the writer of a clock to its next holder",
			zap.Uint32("clock", e.clock),
			zap.Error(err),
		)
	default:
		e.ins.L.Warn(
			"failed to hand the writer of a clock to its next holder",
			zap.Uint32("clock", e.clock),
			zap.Error(err),
		)
	}
	if !refused {
		leader.err = err
		return
	}
	e.w, leader.err = ts.OpenWriter(ctx, cfg)
}

// member reports whether m is a member of e.
func (e *clockEntry) member(m *clockMember) bool {
	return m != nil && e.members[m.subject.Key] == m
}

// warn logs err with msg when err is not nil.
func (e *clockEntry) warn(err error, msg string) {
	if err != nil {
		e.ins.L.Warn(msg, zap.Uint32("clock", e.clock), zap.Error(err))
	}
}

// leave removes m from e. When m owns the writer of e after it lost the clock, its
// uncommitted samples commit first, as at the handoff that its leave comes before. A
// holder that leaves with uncommitted samples has them dropped at the handoff. When m
// owns the writer, or holds samples that a transfer committed and no sync made durable,
// leave syncs the writer and keeps it for the first write of the next holder. The
// caller holds e.mu.
func (e *clockEntry) leave(ctx context.Context, m *clockMember) error {
	delete(e.members, m.subject.Key)
	held := e.holder == m
	if held {
		e.end = max(e.end, m.last)
		e.holder = nil
	}
	lost := m.takeLost()
	if e.w == nil || (e.owner != m && !e.unsynced(m)) {
		return lost
	}
	if e.owner == m && !held && m.pending {
		lost = errors.Join(lost, e.commitTransfer(ctx, m))
		e.end = max(e.end, m.last)
	}
	return errors.Join(lost, e.sync(ctx, m))
}

// commitTransfer commits the uncommitted samples of m, which owns the writer of e and
// lost the clock, with no skip. A commit that fails breaks the writer, and
// commitTransfer returns its error. The caller holds e.mu.
func (e *clockEntry) commitTransfer(ctx context.Context, m *clockMember) error {
	m.pending = false
	end, _, err := e.w.Commit(ctx, nil)
	if err != nil {
		m.commitMark = 0
		return errors.Wrapf(
			err,
			"failed to commit the samples of clock %d at its transfer",
			e.clock,
		)
	}
	m.end, m.last, m.commitMark = end, end, e.syncs.Load()+1
	return nil
}

// sync syncs the writer of e for caller, a member, which gets the error of a failed
// sync. It clears the marks of every member, and a failed sync, which takes back the
// samples that it did not make durable, records the loss on each other member whose
// mark it covered. The caller holds e.mu.
func (e *clockEntry) sync(ctx context.Context, caller *clockMember) error {
	err := e.w.Sync(ctx)
	if err != nil {
		e.loseMarked(caller, err)
	}
	e.syncs.Add(1)
	return err
}

// loseMarked records err as a loss on each member of e, other than except, whose mark
// a sync or close of the writer covered when it failed. The caller holds e.mu.
func (e *clockEntry) loseMarked(except *clockMember, err error) {
	for _, m := range e.members {
		if m != except && e.unsynced(m) {
			m.lose(errors.Wrapf(
				err,
				"failed to make the samples of clock %d durable after its transfer",
				e.clock,
			))
		}
	}
}

// unsynced reports whether a transfer committed samples of m that no sync of the writer
// of e made durable since. The caller holds e.mu.
func (e *clockEntry) unsynced(m *clockMember) bool {
	return m.syncMark > e.syncs.Load()
}

// clockWriter is the handle of a session on the Cesium writer of one clock: its own, or
// the writer of the clock's entry, which only the holder of the clock writes through. A
// session that holds gates follows the entry even with its own writer: it reads control
// under the entry's lock, and on the pointer log its transfers move the shared writer.
type clockWriter struct {
	clock  cesium.ChannelKey
	ts     *cesium.DB
	own    *cesium.Writer
	entry  *clockEntry
	member *clockMember
	// shares is true when the session writes through the entry's writer.
	shares bool
	// synced is true when own writes the clock and is in the entry's own.
	synced bool
	// lacked holds, at the position of each key of member, whether the session lacked
	// control of the key when the running call read control.
	lacked []bool
	// skipLacked reports from lacked. It is nil unless the handle follows an entry.
	skipLacked func(cesium.ChannelKey) bool
	// deferred is the index of the clock while the session writes data against the
	// clock's stamps on the pointer log, and nil once the session writes the clock too.
	deferred *cesium.Channel
	// took is true once the session took the clock at its first frame that held it.
	took bool
	// joined holds the own writers of the clock that had closed and were still in the
	// entry when a session with gates joined it, until the session takes the clock.
	joined map[*clockMember]*cesium.Writer
}

// held returns the writer that the session may use, or nil when another session holds
// the clock or owns its writer. The caller holds the entry's lock for a shared writer.
func (c *clockWriter) held() (*cesium.Writer, error) {
	if c.own != nil {
		return c.own, nil
	}
	if c.member.err != nil {
		return nil, c.member.err
	}
	if c.entry.holder != c.member || c.entry.owner != c.member {
		return nil, nil
	}
	return c.entry.w, nil
}

// due reports whether the session holds the clock while another session owns the writer
// of the entry. The caller holds the entry's lock.
func (c *clockWriter) due() bool {
	e := c.entry
	return e.holder == c.member && c.member.err == nil && e.w != nil &&
		e.owner != c.member
}

// handOver hands the writer of the entry to the session when it is still due. The
// caller holds no lock of the entry.
func (c *clockWriter) handOver(ctx context.Context) {
	c.entry.mu.Lock()
	defer c.entry.mu.Unlock()
	if c.due() {
		c.entry.handOver(ctx, c.ts)
	}
}

// lock locks the entry of a shared writer to read. A session changes only its own
// member under it, except the atomic loss mark of another member that a failed sync
// records, and only the holder writes through the entry's writer.
func (c *clockWriter) lock() {
	if c.shares || c.synced {
		c.entry.mu.RLock()
	}
}

func (c *clockWriter) unlock() {
	if c.shares || c.synced {
		c.entry.mu.RUnlock()
	}
}

// readControl returns the skip of a Cesium call. For a handle that follows an entry, it
// reads skip for each key of the session on the clock under the entry's read lock, and
// returns skipLacked, which reports what it read. Otherwise it returns skip.
func (c *clockWriter) readControl(
	skip func(cesium.ChannelKey) bool,
) func(cesium.ChannelKey) bool {
	if c.skipLacked == nil {
		return skip
	}
	c.entry.mu.RLock()
	defer c.entry.mu.RUnlock()
	c.lacked = c.lacked[:0]
	for _, key := range c.member.keys {
		c.lacked = append(c.lacked, skip(key))
	}
	return c.skipLacked
}

// lackedAtRead reports whether the session lacked control of key when the running call
// read control.
func (c *clockWriter) lackedAtRead(key cesium.ChannelKey) bool {
	i, ok := c.member.position(key)
	return ok && i < len(c.lacked) && c.lacked[i]
}

// readWrite reads control for a write of the clock, as readControl does. A handle that
// follows an entry then waits with drain, with no lock held, and reads the whole clock
// again when drain dropped one of its channels.
func (c *clockWriter) readWrite(
	ctx context.Context,
	skip func(cesium.ChannelKey) bool,
	drain func(context.Context, []cesium.ChannelKey) (bool, error),
) (func(cesium.ChannelKey) bool, error) {
	for {
		read := c.readControl(skip)
		if c.skipLacked == nil {
			return read, nil
		}
		again, err := drain(ctx, c.member.keys)
		if err != nil || !again {
			return read, err
		}
	}
}

// Write writes fr through the writer of the clock, and leaves out the keys of the clock
// when the session does not hold it. It reads control and waits as readWrite does. The
// first write of a session that took the clock moves the writer of the clock to it.
func (c *clockWriter) Write(
	ctx context.Context,
	fr cesium.Frame,
	skip func(cesium.ChannelKey) bool,
	drain func(context.Context, []cesium.ChannelKey) (bool, error),
) (cesium.Frame, bool, error) {
	skip, err := c.readWrite(ctx, skip, drain)
	if err != nil {
		return fr, false, err
	}
	c.lock()
	if c.shares && c.due() {
		c.unlock()
		c.handOver(ctx)
		c.lock()
	}
	defer c.unlock()
	w, err := c.held()
	if err != nil {
		return fr, false, err
	}
	if w == nil {
		return refuse(fr, c.member)
	}
	written, skipped, err := w.Write(ctx, fr, skip)
	if err == nil && c.own == nil && c.member.heldBy(written) {
		c.member.pending = true
	}
	if c.took && errors.Is(err, validate.ErrValidation) &&
		!holdsAll(fr, c.member.keys) {
		// The session never opened the clock, so a refusal of a frame that leaves out
		// the clock or a data channel says why the frame needs it. The cause names the
		// index as a channel error, which the API names by record.
		err = errors.Wrap(
			err,
			"the writer writes the index since its first frame that held it, so each "+
				"frame must hold the index and each of its data channels in the writer",
		)
	}
	return written, skipped, err
}

// takeClock writes fr, which holds samples of the deferred clock of c, through the own
// writer of c, which takes the clock. A session with gates that does not lead the
// clock, or that lacked control of it when the write read control, is refused as skip
// refuses a take in Cesium, and nothing frees the clock. Otherwise, a session of mode
// that persists and streams frees the clock first, as release does, and one that only
// persists syncs the writers of the clock instead. Once the clock is taken, a session
// that persists and streams shares the writer of the clock from then on, and one that
// only persists adds it to the own writers of the clock. A write that returns no error
// and no series of the clock breaks the take, and takeClock returns an error. The
// caller holds the entry's lock to write.
func (c *clockWriter) takeClock(
	ctx context.Context,
	mode Mode,
	fr cesium.Frame,
	skip func(cesium.ChannelKey) bool,
) (cesium.Frame, bool, error) {
	e := c.entry
	if c.lackedAtRead(c.clock) || (mode != ModePersistOnly && !e.leads(c.member)) {
		return refuse(fr, c.member)
	}
	// The stamps of the clock turn durable before c.own writes: its Write can sync
	// under e.mu, and a sync that waits for stamps calls SyncClock, which takes e.mu.
	// For the stamps of a session that failed to close, the sync fails with no call.
	var err error
	switch mode {
	case ModePersistStream:
		if err = e.syncLeft(ctx, c.joined); err == nil {
			err = e.release(ctx)
		}
	case ModePersistOnly:
		err = e.syncAll(ctx)
	case ModeStreamOnly:
		// An unstored writer claims nothing, so the stored clock stays with its writer.
	default:
		panic(errors.Newf("unknown writer mode %d", mode))
	}
	if err != nil {
		return fr, false, err
	}
	written, skipped, err := c.own.Write(ctx, fr, skip)
	if err != nil {
		// A failed write can keep the claim of the clock, which the next leader needs
		// at the close of the session.
		err = errors.Join(err, c.own.Close(ctx))
		c.own = nil
		return written, skipped, err
	}
	// Skip reads the control that the refusal above read, so Cesium does not refuse.
	if !holdsKey(written, c.clock) {
		return fr, false, errors.Newf(
			"the writer of clock %d neither took the clock nor refused it",
			c.clock,
		)
	}
	c.deferred, c.joined, c.took = nil, nil, true
	switch mode {
	case ModePersistStream:
		e.members[c.member.subject.Key] = c.member
		e.w, e.owner, e.holder = c.own, c.member, c.member
		c.own, c.shares = nil, true
		c.member.pending = c.member.heldBy(written)
	case ModePersistOnly:
		e.own[c.member] = c.own
		c.synced = true
	case ModeStreamOnly:
		// The unstored writer stays the own writer of the session.
	default:
		panic(errors.Newf("unknown writer mode %d", mode))
	}
	return written, skipped, nil
}

// leads reports whether the session of m leads the control of the clock of e. The
// caller holds e.mu.
func (e *clockEntry) leads(m *clockMember) bool {
	st := e.ctl.c.LeadingState()
	return st != nil && st.Subject.Key == m.subject.Key
}

// ledByOther reports whether a session other than the session of m leads the control of
// the clock of e. The caller holds e.mu.
func (e *clockEntry) ledByOther(m *clockMember) bool {
	st := e.ctl.c.LeadingState()
	return st != nil && st.Subject.Key != m.subject.Key
}

// holdsKey reports whether fr holds a series of key.
func holdsKey(fr cesium.Frame, key cesium.ChannelKey) bool {
	for i, k := range fr.RawKeys() {
		if k == key && !fr.ShouldExcludeRaw(i) {
			return true
		}
	}
	return false
}

// holdsSamples reports whether fr holds a series of key with samples. A Cesium writer
// takes its clock only at a write with samples, so an empty series of the clock
// switches nothing.
func holdsSamples(fr cesium.Frame, key cesium.ChannelKey) bool {
	for i, k := range fr.RawKeys() {
		if k == key && !fr.ShouldExcludeRaw(i) && fr.RawSeriesAt(i).Len() > 0 {
			return true
		}
	}
	return false
}

func holdsAll(fr cesium.Frame, keys []cesium.ChannelKey) bool {
	for _, k := range keys {
		if !holdsKey(fr, k) {
			return false
		}
	}
	return true
}

// refuse returns fr without the keys of m, and true when fr held a series of one of
// them.
func refuse(fr cesium.Frame, m *clockMember) (cesium.Frame, bool, error) {
	if !m.heldBy(fr) {
		return fr, false, nil
	}
	return fr.ExcludeKeys(m.keys), true, nil
}

// Commit commits the writer of the clock. A session that does not hold the clock
// commits nothing, and returns a refusal when it has samples that it did not commit, or
// else the end of its last commit.
func (c *clockWriter) Commit(
	ctx context.Context,
	skip func(cesium.ChannelKey) bool,
) (telem.TimeStamp, bool, error) {
	skip = c.readControl(skip)
	c.lock()
	defer c.unlock()
	return c.commitLocked(ctx, skip)
}

// commitLocked is Commit for a caller that holds the entry's lock for a shared writer.
func (c *clockWriter) commitLocked(
	ctx context.Context,
	skip func(cesium.ChannelKey) bool,
) (telem.TimeStamp, bool, error) {
	if c.shares {
		if err := c.member.takeLost(); err != nil {
			return 0, false, err
		}
	}
	w, err := c.held()
	switch {
	case err != nil:
		return 0, false, err
	case w == nil && c.member.pending:
		return 0, true, nil
	case w == nil:
		return c.member.end, false, nil
	}
	return c.commit(ctx, w, skip)
}

// commit commits w, which the session may use, and records the end of the commit on the
// member of a shared writer. A commit that skips a data channel still stores the
// samples of the clock, so the next writer of the entry starts after them.
func (c *clockWriter) commit(
	ctx context.Context,
	w *cesium.Writer,
	skip func(cesium.ChannelKey) bool,
) (telem.TimeStamp, bool, error) {
	end, skipped, err := w.Commit(ctx, skip)
	if err != nil || c.own != nil {
		return end, skipped, err
	}
	c.member.last, c.member.commitMark = end, c.entry.syncs.Load()+1
	if !skipped {
		c.member.end, c.member.pending = end, false
	}
	return end, skipped, err
}

// Sync syncs the writer of the clock when the session holds it, or when the session
// owns the entry's writer and committed through it since its last sync. It also syncs
// the entry's writer when a transfer committed samples of the session that no sync made
// durable, as the session's commit reported them committed. It returns the loss of
// those samples that a failed sync of another member recorded.
func (c *clockWriter) Sync(ctx context.Context) error {
	if !c.shares {
		c.lock()
		defer c.unlock()
		w, err := c.held()
		if err != nil || w == nil {
			return err
		}
		return w.Sync(ctx)
	}
	c.lock()
	// A failed sync records the loss before it counts the sync, so a member that reads
	// the new count then finds the loss.
	unsynced := c.entry.unsynced(c.member)
	if err := c.member.takeLost(); err != nil {
		c.unlock()
		return err
	}
	if unsynced {
		c.unlock()
		return c.syncEntry(ctx)
	}
	defer c.unlock()
	w, err := c.held()
	if err != nil {
		return err
	}
	// A session that lost the clock keeps the writer until the next holder writes, so
	// only it can sync the commits it made through the writer.
	e := c.entry
	if w == nil && (e.owner != c.member || c.member.commitMark <= e.syncs.Load()) {
		return nil
	}
	return e.sync(ctx, c.member)
}

// syncClock syncs the writers of the entry's clock for an own writer of data against
// the clock's stamps, which calls it when they are not durable. It returns the errors
// of those syncs to the writer of data. The session of each writer also sees its
// failed sync at its next call.
func (c *clockWriter) syncClock(ctx context.Context) error {
	e := c.entry
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.syncAll(ctx)
}

// syncAll syncs the writer of e and each own writer of its clock. The caller holds
// e.mu.
func (e *clockEntry) syncAll(ctx context.Context) error {
	var err error
	if e.w != nil {
		err = e.sync(ctx, nil)
	}
	return errors.Join(err, e.syncOwn(ctx))
}

// syncEntry syncs the entry's writer for the samples of the session that a transfer
// committed. It holds the entry's lock to write, so no holder writes through the writer
// during the sync.
func (c *clockWriter) syncEntry(ctx context.Context) error {
	e := c.entry
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := c.member.takeLost(); err != nil {
		return err
	}
	if e.w == nil || !e.unsynced(c.member) {
		return nil
	}
	return e.sync(ctx, c.member)
}

// EndDomain ends the domain of the clock as cesium.Writer.EndDomain does, when decide
// reports that the session writes the clock's index and does not refuse the end. It
// commits the clock when decide refuses the end. The decision and the call run under
// one hold of the entry's read lock, so no transfer on the clock lands between them. A
// session whose mode persists data against the stamps of the clock holds the lock to
// write instead, and syncs the writers of the clock before the call, as a take does,
// since a sync in the call would otherwise wait on SyncClock, which takes the lock.
// EndDomain returns false when decide refuses the end, when the session lacks control
// of one of its channels on the clock, or when the clock keeps its domain: for skip, or
// when the session does not hold the clock. A refusal for a lacked channel commits as a
// refusal by decide does. A session that holds the clock before its first write returns
// true, since the handoff at that write ends the domain. A session that does not write
// the clock ends nothing, and returns false while it lacks control of one of its
// channels on the clock or while another session leads the control of the clock. With
// no entry, in persist only mode off the pointer log, it returns true. A session that
// joined the clock but did not take it yet also ends nothing, and returns false, while
// another session leads.
func (c *clockWriter) EndDomain(
	ctx context.Context,
	mode Mode,
	skip func(cesium.ChannelKey) bool,
	decide func(cesium.ChannelKey) (writes, refused bool),
) (bool, error) {
	syncs := mode != ModeStreamOnly && c.entry != nil && c.deferred != nil &&
		c.own != nil
	switch {
	case syncs:
		c.entry.mu.Lock()
		defer c.entry.mu.Unlock()
	case c.entry != nil:
		c.entry.mu.RLock()
		defer c.entry.mu.RUnlock()
	}
	writes, refused := decide(c.clock)
	lacks := slices.ContainsFunc(c.member.keys, skip)
	if !writes {
		return !lacks && (c.entry == nil || c.entry.ctl.c.LeadingState() == nil), nil
	}
	// The own writer writes the clock only once it takes it, so a skip of the clock
	// cannot keep the domain before then.
	if c.deferred != nil && c.entry.ledByOther(c.member) {
		return false, nil
	}
	if syncs {
		if err := c.entry.syncAll(ctx); err != nil {
			return false, err
		}
	}
	if refused || lacks {
		_, _, err := c.commitLocked(ctx, skip)
		return false, err
	}
	w, err := c.held()
	switch {
	case err != nil:
		return false, err
	case w == nil:
		return c.due(), nil
	case c.own == nil:
		if _, skipped, err := c.commit(ctx, w, skip); err != nil || skipped {
			return false, err
		}
	}
	kept, err := w.EndDomain(ctx, skip)
	if err != nil {
		return false, err
	}
	return !kept, nil
}

// lockEntries locks the entries of ws, which clockWriters returns in rising order of
// clock, and returns the function that unlocks them.
func lockEntries(ws []*clockWriter) func() {
	entries := make([]*clockEntry, 0, len(ws))
	for _, c := range ws {
		if c.entry != nil {
			entries = append(entries, c.entry)
		}
	}
	for _, e := range entries {
		e.mu.Lock()
	}
	return func() {
		for _, e := range entries {
			e.mu.Unlock()
		}
	}
}

// followAll moves the writer of each shared clock of ws to its leader. The caller holds
// the entries' locks.
func followAll(ctx context.Context, ts *cesium.DB, ws []*clockWriter) {
	for _, c := range ws {
		if c.entry != nil {
			c.entry.follow(ctx, ts)
		}
	}
}
