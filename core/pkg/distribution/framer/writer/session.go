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
	"sync/atomic"
	"time"

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
)

// session writes a writer's stored channels through one handle per clock, behind the
// writer's request and response streams. It also gates and relays the writer's leased
// virtual channels, so that each command makes one control update. A refusal for no
// control is not an error. A refused write makes the next commit unauthorized, and a
// refused commit or end of domain is unauthorized.
type session struct {
	branch
	ws []*clockWriter
	// w is the shared writer of the session, through which it writes every clock, or
	// nil when each handle holds an own writer.
	w *cesium.Writer
	// kept is true when the last commit of w refused channels that the session lacks,
	// so w still holds their samples and a sync does not make them durable. A
	// background sync reads it.
	kept atomic.Bool
	// route maps each key of a handle, and the clock of each handle, to the handle.
	route map[cesium.ChannelKey]*clockWriter
	// skipLacked reports from lackedAtRead, bound once so a write does not allocate it.
	skipLacked func(cesium.ChannelKey) bool
	// clocks splits each written frame by handle. It is nil with one handle.
	clocks *clocks
	ts     *cesium.DB
	// gates gate the writes of the session on its control of each channel.
	gates    *gates
	controls *controls
	// leased holds the leased virtual channels of the writer.
	leased set.Set[channel.Key]
	// aligner aligns the series of the leased virtual channels.
	aligner *aligner
	// release releases the hold of the writer on its leased virtual channels. It is nil
	// when the writer has none.
	release func()
	// releaseStored releases the hold of the session on its stored channels against a
	// delete.
	releaseStored func()
	// onDropped gets the samples that the session drops at a close after its client is
	// gone.
	onDropped func(error)
	// lacks reports whether the session lacks control of a channel. Cesium calls it
	// under the channel's claim lock.
	lacks func(cesium.ChannelKey) bool
	// autoIndex is nil when the writer neither stamps its indexes nor declares time.
	autoIndex *indexStamper
	// timeOf is the time_of source of the writer, or zero.
	timeOf channel.Key
	// autoCommit is true when the session commits after each write.
	autoCommit bool
	// persistInterval is the least time between two syncs of auto commits. The session
	// syncs every commit when it does not auto commit, and every auto commit when
	// persistInterval is not positive.
	persistInterval telem.TimeSpan
	clock           xtime.Clock
	// lastSync is the time of the last wake of the background syncs, or of the start.
	lastSync time.Time
	// syncTimer wakes the background syncs once persistInterval passes after lastSync,
	// so an auto commit that no later call follows still syncs. It is nil when no wake
	// is due.
	syncTimer xtime.Timer
	// wakes holds one channel for each background sync of a session that syncs its
	// auto commits once each persistInterval.
	wakes []chan struct{}
	// syncErr holds the first error of a background sync that the session did not
	// return yet.
	syncErr atomic.Pointer[error]
	// writes is where the session sends each written frame when mode streams.
	writes confluence.Inlet[relay.Response]
	// relayStopped closes when the relay stops. Writes then skip the relay.
	relayStopped <-chan struct{}
	mode         Mode
	group        uint32
	// subject is the key of the control subject of the session.
	subject string
	// commands holds the times of the last commands on each indexed data channel of the
	// session. It is nil when the session does not stream.
	commands map[cesium.ChannelKey]*commandTimes
	// pieces holds what the running write stored, one per Cesium call. It is empty when
	// the session does not stream.
	pieces []piece
	// skipsLate is Config.SkipsLate.
	skipsLate bool
	// writeRefused is true when a write was refused for no control since the last
	// commit.
	writeRefused bool
	// relayed closes once the running write relays. It is nil until the write stores
	// samples through a clock member, and marked holds those members.
	relayed *chan struct{}
	marked  []*clockMember
}

func (s *Service) newSession(
	ws []*clockWriter,
	shared *cesium.Writer,
	cfg Config,
	autoIndex *indexStamper,
	g *gates,
	leased leasedChannels,
	releaseStored func(),
) *session {
	route := make(map[cesium.ChannelKey]*clockWriter, len(ws))
	for _, c := range ws {
		route[c.clock] = c
		for _, key := range c.member.keys {
			route[key] = c
		}
	}
	ses := &session{
		ws:              ws,
		w:               shared,
		route:           route,
		clocks:          newClocks(ws),
		ts:              s.cfg.TS,
		gates:           g,
		controls:        s.controls,
		leased:          set.New(leased.keys...),
		aligner:         leased.aligner,
		release:         leased.release,
		releaseStored:   releaseStored,
		onDropped:       s.cfg.ErrorHandler,
		lacks:           g.lacks,
		autoIndex:       autoIndex,
		timeOf:          cfg.TimeOf,
		writes:          s.cfg.Writes,
		relayStopped:    s.cfg.RelayStopped,
		autoCommit:      *cfg.EnableAutoCommit,
		persistInterval: cfg.AutoIndexPersistInterval,
		clock:           s.cfg.Clock,
		lastSync:        s.cfg.Clock.Now(),
		mode:            cfg.Mode,
		group:           cfg.ControlSubject.Group,
		subject:         cfg.ControlSubject.Key,
		skipsLate:       *cfg.SkipsLate,
		sync:            *cfg.Sync,
	}
	if cfg.Mode.stream() {
		ses.commands = s.controls.openCommands(ws)
	}
	if ses.skipsLate && shared != nil {
		for _, c := range ws {
			c.moves = onlyCommands(c, cfg.Commands) && false
			if c.moves {
				shared.SetNewestOnly(c.clock, true)
			}
		}
	}
	ses.skipLacked = ses.lackedAtRead
	return ses
}

// Flow implements confluence.Flow.
func (s *session) Flow(sCtx signal.Context, opts ...confluence.Option) {
	o := confluence.NewOptions(opts)
	o.AttachClosables(s.Out)
	sCtx.Go(func(ctx context.Context) (err error) {
		stop := s.serveSyncs(ctx)
		// A panic in run that the caller recovers still closes the writer.
		defer func() {
			stop()
			err = s.close(ctx, errors.Combine(err, s.takeSyncErr()))
		}()
		return s.run(ctx, s.exec)
	}, o.Signal...)
}

// close releases the control of the session and closes its shared writer, which leaves
// its clocks, then releases its hold on the leased virtual channels, closes its own
// Cesium writers, and releases its holds on the clocks and on the stored channels. The
// shared writer closes under the locks of the clocks, so the other sessions on them
// wait on the persist of the close. Of the other sessions of a session with own
// writers, only one that locks the entry of a clock that an own writer writes waits on
// it. It returns the first error of the session or of its Cesium writers, and
// otherwise cause. When flowCtx ended, the client is gone and gets no error, so close
// also passes the samples that the Cesium writers dropped to onDropped.
func (s *session) close(flowCtx context.Context, cause error) error {
	ctx := context.WithoutCancel(flowCtx)
	unlock := lockEntries(s.ws)
	var err error
	if s.w != nil {
		err = s.controls.closeShared(ctx, s.ws, s.w, s.lacks)
	}
	transfers := s.gates.release()
	unlock()
	s.controls.notify(transfers)
	if s.release != nil {
		s.release()
	}
	err = errors.Join(err, closeOwn(ctx, s.ws))
	if flowCtx.Err() != nil {
		s.reportDropped(err)
	}
	err = errors.Combine(s.err, timeOfError(s.timeOf, err))
	// The clock holds outlast closeOwn, so a session that opens on a clock meanwhile
	// joins its entry, and its sync of the clock waits for these writers to close.
	s.controls.releaseClocks(s.ws)
	s.releaseStored()
	if err != nil {
		return err
	}
	return cause
}

// reportDropped passes each cesium.ErrSamplesDropped member of err to onDropped, in
// one join.
func (s *session) reportDropped(err error) {
	members := errors.UnwrapMulti(err)
	if members == nil {
		members = []error{err}
	}
	var dropped []error
	for _, member := range members {
		if errors.Is(member, cesium.ErrSamplesDropped) {
			dropped = append(dropped, member)
		}
	}
	if len(dropped) > 0 {
		s.onDropped(errors.Join(dropped...))
	}
}

func (s *session) exec(
	ctx context.Context,
	req Request,
) (end telem.TimeStamp, authorized bool, err error) {
	defer func() { err = timeOfError(s.timeOf, err) }()
	switch req.Command {
	case CommandWrite:
		authorized, err = s.write(ctx, req.Frame)
		return 0, authorized && err == nil, err
	case CommandCommit:
		var refused bool
		end, refused, err = s.commit(ctx)
		writeRefused := s.writeRefused
		s.writeRefused = false
		if err != nil || refused {
			return 0, false, err
		}
		return end, !writeRefused, nil
	case CommandSetAuthority:
		var transfers []transfer
		unlock := lockEntries(s.ws)
		transfers, err = s.gates.setAuthority(req.Config)
		unlock()
		if err != nil {
			return 0, false, err
		}
		s.controls.notify(transfers)
		return 0, true, nil
	case CommandEndDomain:
		indexes := req.Config.Keys
		if s.autoIndex != nil {
			indexes = s.autoIndex.sets(indexes)
		}
		if authorized, err = s.endDomain(ctx, indexes); err != nil {
			return 0, false, err
		}
		if err = s.maybeSync(ctx); err != nil {
			return 0, false, err
		}
		return 0, authorized, nil
	case CommandOpen:
		fallthrough
	default:
		return 0, false, errors.Wrapf(
			validate.ErrValidation,
			"invalid writer command %v",
			req.Command,
		)
	}
}

// write writes fr except the channels the session does not control, and relays the
// frame that the Cesium writers return with the series of the leased virtual channels.
// A session that auto commits commits before the relay, so each relayed sample is
// stored, and a commit that fails relays nothing. The stamps of a write stay marked
// until its relay, and another session that would relay them again waits for that
// relay: a handoff that would commit them, and a write that gets them back from Cesium.
// A refusal for no control is not an error: write returns authorized false.
func (s *session) write(
	ctx context.Context,
	fr frame.Frame,
) (authorized bool, err error) {
	defer s.gates.end()
	defer s.endRelay()
	fr, leased := s.split(fr)
	leased, leasedRefused := s.gates.exclude(leased)
	st := fr.ToStorage()
	if s.autoIndex != nil {
		if st, err = s.autoIndex.stamp(st); err != nil {
			return false, err
		}
	}
	in := st.RawKeys()
	st, refused, err := s.writeClocks(ctx, st)
	if err != nil {
		return false, s.fail(err)
	}
	// The writes that lost control to this one send first. The leased virtual channels
	// wait here, and each clock waited before its call.
	if _, err = s.gates.drain(ctx, nil); err != nil {
		return false, err
	}
	refused = refused || leasedRefused || len(s.gates.dropped) > 0
	if s.autoCommit {
		commitRefused, err := s.commitWrite(ctx)
		if err != nil {
			return false, s.fail(err)
		}
		refused = refused || commitRefused
	}
	if err = s.relay(ctx, in, st, leased); err != nil {
		return false, err
	}
	// Readers need the commit, not the sync, so the sync stays off the relay path.
	if s.autoCommit {
		if err = s.maybeSync(ctx); err != nil {
			return false, err
		}
	}
	s.writeRefused = s.writeRefused || refused
	return !refused, nil
}

// writeClocks writes st through each handle of the session in turn, and returns st
// without the series that a handle skipped and the samples that it left out for their
// time. Each handle gets only the series of its clock, in its own call of the session's
// writer.
func (s *session) writeClocks(
	ctx context.Context,
	st cesium.Frame,
) (cesium.Frame, bool, error) {
	write := s.writeClock
	if s.w != nil {
		write = s.writeShared
	}
	clear(s.pieces)
	s.pieces = s.pieces[:0]
	var refused bool
	if s.clocks == nil {
		for _, w := range s.ws {
			out, clockRefused, err := s.writeFitting(ctx, w, st, write)
			if st = out; err != nil {
				return st, false, err
			}
			refused = refused || clockRefused
		}
		return st, refused, nil
	}
	s.clocks.split(st)
	for i, w := range s.ws {
		out, clockRefused, err := s.writeFitting(ctx, w, s.clocks.frame(i), write)
		if err != nil {
			return st, false, err
		}
		s.clocks.merge(st, i, out)
		refused = refused || clockRefused
	}
	return s.clocks.join(st), refused, nil
}

// waitStamps waits when out, which the call of c returned for in, holds stamps of the
// clock of c that in does not: the stamps of data written without its clock. Cesium
// returns the stamps that the clock committed before the call, and the session that
// stored them marks them until its relay, so waitStamps waits for the relay of each
// other session that marks them. It holds no lock while it waits. The handles wait in
// rising order of clock, and only at a clock whose stamps the session does not write,
// so no two sessions wait for each other.
func (s *session) waitStamps(
	ctx context.Context,
	c *clockWriter,
	in, out cesium.Frame,
) error {
	if !s.mode.stream() || c.entry == nil || holdsSamples(in, c.clock) ||
		!holdsSamples(out, c.clock) {
		return nil
	}
	for _, relayed := range c.entry.othersStamping(c.member) {
		// The write sent every clock up to c, and wait drops no key that it sent, so no
		// clock needs a new read of control.
		if _, err := s.gates.wait(ctx, relayed, nil); err != nil {
			return err
		}
	}
	return nil
}

// clockWrite writes the series of one clock, as writeClock and writeShared do.
type clockWrite func(
	context.Context,
	*clockWriter,
	cesium.Frame,
) (cesium.Frame, bool, error)

// writeFitting writes in, the series of one clock, with write. When a sample of in is
// late, it writes each half of in apart, so the write leaves out or moves only the late
// samples.
func (s *session) writeFitting(
	ctx context.Context,
	w *clockWriter,
	in cesium.Frame,
	write clockWrite,
) (cesium.Frame, bool, error) {
	out, refused, err := write(ctx, w, in)
	if err == nil {
		if s.mode.stream() {
			s.pieces = append(s.pieces, piece{c: w, fr: out})
		}
		return out, refused, s.waitStamps(ctx, w, in, out)
	}
	late, ok := errors.AsType[cesium.LateError](err)
	if !ok {
		return out, false, err
	}
	n := in.Get(late.Clock).Len()
	if w.moves && n > 0 {
		old, fresh := s.byAge(w, in)
		if len(fresh) == 0 {
			return s.keepTime(ctx, w, in, nil, write)
		}
		if n <= 1 {
			return s.placeCommand(ctx, w, in, old, fresh, late, write)
		}
	} else if n <= 1 {
		return cesium.Frame{}, s.leaveOut(w, in, late), nil
	}
	var older, newer cesium.Frame
	for key, series := range in.Entries() {
		head, tail := series.SplitAt(n / 2)
		older, newer = older.Append(key, head), newer.Append(key, tail)
	}
	out, refused, err = s.writeFitting(ctx, w, older, write)
	if err != nil {
		return out, false, err
	}
	rest, restRefused, err := s.writeFitting(ctx, w, newer, write)
	return out.Extend(rest), refused || restRefused, err
}

// leaveOut adds in, one sample of the clock of w that err refused, to the late samples
// that the response names. It returns true when the session lacks control of a channel
// of in. The response does not name such a channel, since a write with a time that fits
// skips it too.
func (s *session) leaveOut(
	w *clockWriter,
	in cesium.Frame,
	err cesium.LateError,
) bool {
	var (
		keys   channel.Keys
		lacked bool
	)
	for key := range in.Entries() {
		if slices.Contains(w.left, key) {
			continue
		}
		if w.lackedAtRead(key) {
			lacked = true
		} else if key != err.Clock {
			keys = append(keys, channel.Key(key))
		}
	}
	if lacked && len(keys) == 0 {
		return true
	}
	clock := channel.Key(err.Clock)
	i := slices.IndexFunc(s.late, func(l Late) bool { return l.Clock == clock })
	if i < 0 {
		i = len(s.late)
		s.late = append(s.late, Late{Clock: clock})
	}
	late := &s.late[i]
	for _, key := range keys {
		if !slices.Contains(late.Keys, key) {
			late.Keys = append(late.Keys, key)
		}
	}
	late.Samples++
	late.Stamp, late.Last = err.Stamp, err.Last
	return lacked
}

// writeClock writes fr through w, and returns fr without the series that w skipped.
func (s *session) writeClock(
	ctx context.Context,
	w *clockWriter,
	fr cesium.Frame,
) (cesium.Frame, bool, error) {
	if w.deferred != nil && holdsSamples(fr, w.clock) {
		return s.switchClock(ctx, w, fr)
	}
	return w.Write(ctx, fr, s.gates.skipWrite, s.gates.drain)
}

// switchClock writes fr, which holds samples of the clock of c, through the own writer
// of the session, which writes data against the clock's stamps and then takes the clock
// too. At the first such write, the session enters the control of the clock at the
// highest authority of its data channels on it. While the session does not lead the
// clock, or lacked control of it when the write read control, the write is refused,
// and the session reads control again at its next write of the clock. The take runs
// under the lock of the clock's entry, so no other session writes or opens the clock
// during it. A switch that fails fails the session.
func (s *session) switchClock(
	ctx context.Context,
	c *clockWriter,
	fr cesium.Frame,
) (cesium.Frame, bool, error) {
	e := c.entry
	// A session with no gates reads control with no wait, so it takes the clock under
	// the lock of its join.
	if c.skipLacked == nil {
		e.mu.Lock()
		transfers, err := s.joinClock(c)
		var refused bool
		if err == nil {
			fr, refused, err = c.takeClock(ctx, s.mode, fr, s.gates.skipWrite)
		}
		e.mu.Unlock()
		s.controls.notify(transfers)
		return fr, refused, err
	}
	if err := s.lockedJoin(c); err != nil {
		return fr, false, err
	}
	skip, err := c.readWrite(ctx, s.gates.skipWrite, s.gates.drain)
	if err != nil {
		return fr, false, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return c.takeClock(ctx, s.mode, fr, skip)
}

// lockedJoin joins the clock of c under the lock of its entry, as joinClock does, and
// notifies the transfers of the join.
func (s *session) lockedJoin(c *clockWriter) error {
	if s.gates.group(channel.Key(c.clock)).written {
		return nil
	}
	c.entry.mu.Lock()
	transfers, err := s.joinClock(c)
	c.entry.mu.Unlock()
	s.controls.notify(transfers)
	return err
}

// joinClock makes the session a writer of the clock of c at its first write of the
// clock, and returns the transfers of the join. The caller holds the entry's lock.
func (s *session) joinClock(c *clockWriter) ([]transfer, error) {
	if s.gates.group(channel.Key(c.clock)).written {
		return nil, nil
	}
	transfers, err := s.gates.join(*c.deferred, nil)
	if err == nil {
		c.member.keys = append(c.member.keys, c.clock)
	}
	return transfers, err
}

// split returns the series of fr that Cesium stores and those of the leased virtual
// channels.
func (s *session) split(fr frame.Frame) (stored, leased frame.Frame) {
	if len(s.leased) == 0 {
		return fr, leased
	}
	for key, series := range fr.Entries() {
		if s.leased.Contains(key) {
			leased = leased.Append(key, series)
		} else {
			stored = stored.Append(key, series)
		}
	}
	return stored, leased
}

// commit commits the channels the session controls, then syncs the Cesium writers when
// the persist rule asks, also after a commit refused for no control. It returns the
// latest end of the clocks, and true with a zero end when the session lacked control of
// a channel with samples to commit.
func (s *session) commit(ctx context.Context) (telem.TimeStamp, bool, error) {
	if s.w != nil {
		return s.commitShared(ctx)
	}
	var (
		end     = telem.TimeStampMin
		refused bool
	)
	for _, w := range s.ws {
		clockEnd, clockRefused, err := w.Commit(ctx, s.lacks)
		if err != nil {
			return 0, false, s.fail(err)
		}
		refused = refused || clockRefused
		end = max(end, clockEnd)
	}
	if syncErr := s.maybeSync(ctx); syncErr != nil {
		return 0, false, syncErr
	}
	if refused {
		return 0, true, nil
	}
	return end, false, nil
}

// commitWrite commits what the last write stored, with the control that the write read,
// so a handoff after the write does not refuse samples that the write was let to store.
// It returns true when the commit skipped a channel. It does not sync.
func (s *session) commitWrite(ctx context.Context) (bool, error) {
	if s.w != nil {
		s.readLockEntries()
		_, kept, err := s.w.Commit(ctx, s.skipLacked)
		s.readUnlockEntries()
		if err != nil {
			return false, err
		}
		s.kept.Store(kept)
		return kept, nil
	}
	var refused bool
	for _, w := range s.ws {
		_, clockRefused, err := w.commitWrite(ctx, s.gates.skipWrite)
		if err != nil {
			return false, err
		}
		refused = refused || clockRefused
	}
	return refused, nil
}

// endDomain commits and ends the domains of the clocks the session may end, and commits
// the channels it controls on the clocks it refuses. It returns false when it refuses a
// clock, or when a clock keeps its domain because the session lacks control of one of
// its channels.
func (s *session) endDomain(ctx context.Context, indexes channel.Keys) (bool, error) {
	if s.w != nil {
		return s.endShared(ctx, indexes)
	}
	authorized := true
	for _, w := range s.ws {
		if !slices.Contains(indexes, channel.Key(w.clock)) {
			continue
		}
		ended, err := w.EndDomain(ctx, s.lacks, s.gates.endsDomain)
		if err != nil {
			return false, s.fail(err)
		}
		authorized = authorized && ended
	}
	return authorized, nil
}

// scheduleSync wakes the background syncs now when persistInterval has passed since
// lastSync, or else sets syncTimer to wake them when it passes.
func (s *session) scheduleSync() {
	now, interval := s.clock.Now(), s.persistInterval.Duration()
	next := s.lastSync.Add(interval)
	if s.syncTimer != nil {
		if now.Before(next) {
			return
		}
		// The timer woke the syncs at next, or is about to.
		s.syncTimer = nil
		s.lastSync, next = next, next.Add(interval)
	}
	if now.Before(next) {
		s.syncTimer = s.clock.RunAt(next, s.wakeSyncs)
		return
	}
	s.lastSync = now
	s.wakeSyncs()
}

// fail names the holder in a refusal of err for a time range that another writer holds.
func (s *session) fail(err error) error {
	return s.controls.nameHolder(err)
}

// maybeSync syncs the Cesium writers on every commit when the session does not auto
// commit or persistInterval is not positive. Otherwise it wakes the background syncs
// at most once each persistInterval, and does not wait for them: at once when
// persistInterval has passed since the last wake, else when it passes. It first
// returns the error of a failed background sync. A sync of a writer of data against
// stored stamps ends with the error of ctx when ctx ends first.
func (s *session) maybeSync(ctx context.Context) error {
	if err := s.takeSyncErr(); err != nil {
		return err
	}
	if s.autoCommit && s.persistInterval > 0 {
		s.scheduleSync()
		return nil
	}
	if s.w != nil {
		return s.syncShared(ctx)
	}
	for _, w := range s.ws {
		if err := w.Sync(ctx); err != nil {
			return err
		}
	}
	return nil
}

// relay sends written, the frame that the Cesium writers returned for a write of the
// keys in, and leased to the relay as one frame when the writer streams. A session that
// skips late samples leaves the old commands of written out.
func (s *session) relay(
	ctx context.Context,
	in []cesium.ChannelKey,
	written cesium.Frame,
	leased frame.Frame,
) error {
	if !s.mode.stream() {
		return nil
	}
	written = s.sendCommands(written)
	fr := frame.NewFromStorage(written)
	if len(s.leased) > 0 {
		for key, series := range s.aligner.align(leased).Entries() {
			fr = fr.Append(key, series)
		}
	}
	fr = s.gates.discard(fr)
	return sendWrite(ctx, s.writes, s.relayStopped, relay.Response{
		Frame:   fr,
		Group:   s.group,
		Repeats: s.repeats(in, written),
	})
}

// markStored records that the running write stored samples through m, the member of a
// clock, and has not relayed them, so that a handoff that would commit them waits for
// the relay. When stamps is true, the samples include stamps of the clock, and another
// session that would relay those again waits too. The caller holds the read lock of m's
// entry.
func (s *session) markStored(m *clockMember, stamps bool) {
	if !s.mode.stream() {
		return
	}
	if s.relayed == nil {
		relayed := make(chan struct{})
		s.relayed = &relayed
	}
	if !slices.Contains(s.marked, m) {
		m.relaying.Store(s.relayed)
		s.marked = append(s.marked, m)
	}
	if stamps {
		m.stamping.Store(s.relayed)
	}
}

// endRelay clears the marks of markStored at the end of the running write, after its
// relay or its failure, and lets the handoffs that wait for the relay go on.
func (s *session) endRelay() {
	if s.relayed == nil {
		return
	}
	for _, m := range s.marked {
		m.relaying.Store(nil)
		m.stamping.Store(nil)
	}
	close(*s.relayed)
	clear(s.marked)
	s.relayed, s.marked = nil, s.marked[:0]
}

// repeats returns the clocks of the session that written, the frame that the Cesium
// writers returned for a write of the keys in, holds samples of and in does not: the
// stamps of data that the session wrote without its clock.
func (s *session) repeats(in []cesium.ChannelKey, written cesium.Frame) channel.Keys {
	var keys channel.Keys
	for _, c := range s.ws {
		if !slices.Contains(in, c.clock) && holdsSamples(written, c.clock) {
			keys = append(keys, channel.Key(c.clock))
		}
	}
	return keys
}
