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

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// session writes a writer's stored channels through one Cesium writer, with one group
// for each handle, behind the writer's request and response streams. It also gates and
// relays the writer's leased virtual channels, so that each command makes one control
// update. A refusal for no control is not an error. A refused write makes the next
// commit unauthorized, and a refused commit or end of domain is unauthorized.
type session struct {
	branch
	svc *Service
	cfg Config
	ws  []*clockWriter
	// w stores the groups of the session. In a session that only streams, it stores
	// nothing.
	w *cesium.Writer
	// live takes the writes of the session in place of w, and stores nothing, while the
	// disk is full. It is nil while the disk has room.
	live *cesium.Writer
	// route maps each key of a handle, and the clock of each handle, to the handle.
	route map[cesium.ChannelKey]*clockWriter
	// skipLacked reports from lackedAtRead, bound once so a write does not allocate it.
	skipLacked func(cesium.ChannelKey) bool
	// clocks splits each written frame by handle. It is nil with one handle.
	clocks *clocks
	// gates gate the writes of the session on its control of each channel.
	gates  *gates
	leased leasedChannels
	// releaseStored releases the hold of the session on its stored channels against a
	// delete.
	releaseStored func()
	// stamper is nil when the writer holds no stored channel.
	stamper *timeStamper
	syncer  syncer
	// commands holds the times of the last commands on each stored channel of the
	// session. It is nil when the session does not stream.
	commands map[cesium.ChannelKey]*commandTimes
	// pieces holds what the running write stored, one per Cesium call. It is empty when
	// the session does not stream.
	pieces []piece
	// writeRefused is true when a write was refused for no control since the last
	// commit.
	writeRefused bool
	// relayed closes once the running write relays. It is nil until the write stores
	// samples through a group member, and marked holds those members.
	relayed *chan struct{}
	marked  []*groupMember
}

func (s *Service) newSession(
	ws []*clockWriter,
	w *cesium.Writer,
	cfg Config,
	stamper *timeStamper,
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
		svc:           s,
		cfg:           cfg,
		ws:            ws,
		w:             w,
		route:         route,
		clocks:        newClocks(ws),
		gates:         g,
		leased:        leased,
		releaseStored: releaseStored,
		stamper:       stamper,
		syncer:        syncer{clock: s.cfg.Clock, last: s.cfg.Clock.Now()},
		sync:          *cfg.Sync,
	}
	if cfg.Mode.stream() {
		ses.commands = s.controls.openCommands(ws)
	}
	ses.skipLacked = ses.lackedAtRead
	return ses
}

// Flow implements confluence.Flow.
func (s *session) Flow(sCtx signal.Context, opts ...confluence.Option) {
	o := confluence.NewOptions(opts)
	o.AttachClosables(s.Out)
	sCtx.Go(s.serve, o.Signal...)
}

// Run implements confluence.Runner.
func (s *session) Run(ctx context.Context) error {
	defer s.Out.Close()
	return s.serve(ctx)
}

func (s *session) serve(ctx context.Context) (err error) {
	stop := s.serveSyncs(ctx)
	// A panic in run that the caller recovers still closes the writer.
	defer func() {
		stop()
		err = s.close(ctx, errors.Combine(err, s.syncer.takeErr()))
	}()
	return s.run(ctx, s.exec)
}

// close closes the Cesium writer of the session, which leaves its groups, and releases
// the control of the session, then releases its hold on the leased virtual channels, on
// the groups, and on the stored channels. The writer closes under the locks of the
// groups, so the other sessions on them wait on the persist of the close. It returns
// the first error of the session or of its Cesium writers, and otherwise cause.
func (s *session) close(flowCtx context.Context, cause error) error {
	ctx := context.WithoutCancel(flowCtx)
	controls := s.svc.controls
	unlock := lockEntries(s.ws)
	err := controls.closeWriter(ctx, s.ws, s.w)
	transfers := s.gates.release()
	unlock()
	controls.notify(transfers)
	if s.leased.release != nil {
		s.leased.release()
	}
	if s.live != nil {
		err = errors.Join(err, s.live.Close(ctx))
	}
	err = errors.Combine(s.err, timeOfError(s.cfg.TimeOf, err))
	// The holds outlast the close, so a time_of writer that syncs the stamps of a
	// source meanwhile finds this writer and waits for its close.
	controls.releaseGroups(s.ws)
	s.releaseStored()
	if err != nil {
		return err
	}
	return cause
}

func (s *session) exec(
	ctx context.Context,
	req Request,
) (end telem.TimeStamp, authorized bool, err error) {
	defer func() { err = timeOfError(s.cfg.TimeOf, err) }()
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
		s.svc.controls.notify(transfers)
		return 0, true, nil
	case CommandEndDomain:
		if authorized, err = s.endDomain(ctx, req.Config.Keys); err != nil {
			return 0, false, err
		}
		for _, c := range s.ws {
			if slices.Contains(req.Config.Keys, channel.Key(c.clock)) {
				s.reportCommit(ctx, c, s.gates.lacks)
			}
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
// frame that the Cesium writer returns with the series of the leased virtual channels.
// A session that auto commits commits before the relay, so each relayed sample is
// stored, and a commit that fails relays nothing. The samples of a write stay marked
// until its relay, and a write of another session that takes their channel waits for
// that relay. A refusal for no control is not an error: write returns authorized false.
func (s *session) write(
	ctx context.Context,
	fr frame.Frame,
) (authorized bool, err error) {
	defer s.gates.end()
	defer s.endRelay()
	fr, leased := s.split(fr)
	leased, leasedRefused := s.gates.exclude(leased)
	st := fr.ToStorage()
	if s.stamper != nil {
		if st, err = s.stamper.stamp(st); err != nil {
			return false, err
		}
	}
	st, refused, err := s.writeClocks(ctx, st)
	if err != nil {
		return false, s.fail(err)
	}
	s.writeUnsaved = s.live != nil && !st.Empty()
	s.unsaved = s.unsaved || s.writeUnsaved
	// The writes that lost control to this one send first. The leased virtual channels
	// wait here, and each group waited before its call.
	if _, err = s.gates.drain(ctx, nil); err != nil {
		return false, err
	}
	refused = refused || leasedRefused || len(s.gates.dropped) > 0
	if *s.cfg.EnableAutoCommit {
		commitRefused, err := s.commitWrite(ctx)
		if err != nil {
			return false, s.fail(err)
		}
		refused = refused || commitRefused
	}
	if err = s.relay(ctx, st, leased); err != nil {
		return false, err
	}
	// Readers need the commit, not the sync, so the sync stays off the relay path.
	if *s.cfg.EnableAutoCommit {
		if err = s.maybeSync(ctx); err != nil {
			return false, err
		}
	}
	s.writeRefused = s.writeRefused || refused
	return !refused, nil
}

// writeClocks writes st in one call of the session's Cesium writer for each handle in
// turn, and returns st without the series that a handle skipped and the samples that it
// left out for their time. Each call gets only the series of the group of its handle.
func (s *session) writeClocks(
	ctx context.Context,
	st cesium.Frame,
) (cesium.Frame, bool, error) {
	if err := s.checkDisk(ctx); err != nil {
		return st, false, err
	}
	clear(s.pieces)
	s.pieces = s.pieces[:0]
	var refused bool
	if s.clocks == nil {
		for _, w := range s.ws {
			out, clockRefused, err := s.writeFitting(ctx, w, st)
			if st = out; err != nil {
				return st, false, err
			}
			refused = refused || clockRefused
		}
		return st, refused, nil
	}
	s.clocks.split(st)
	for i, w := range s.ws {
		out, clockRefused, err := s.writeFitting(ctx, w, s.clocks.frame(i))
		if err != nil {
			return st, false, err
		}
		s.clocks.merge(st, i, out)
		refused = refused || clockRefused
	}
	return s.clocks.join(st), refused, nil
}

// checkDisk opens live for the running write when the disk is full, and closes it when
// the disk has room. It returns storage.ErrDiskFull when the disk is full and the
// session cannot go on without storage. The first write that finds the disk full ends
// the domains of the session, so a later writer can fill the time that was not saved.
func (s *session) checkDisk(ctx context.Context) error {
	if s.cfg.Mode == ModeStreamOnly {
		return nil
	}
	full := s.svc.cfg.DiskFull()
	switch {
	case full && (!s.cfg.Mode.stream() || s.cfg.TimeOf != 0):
		return storage.ErrDiskFull
	case full == (s.live != nil):
		return nil
	case !full:
		live := s.live
		s.live = nil
		return live.Close(ctx)
	}
	cfg := s.cfg
	cfg.Mode = ModeStreamOnly
	live, err := s.svc.openCesium(ctx, cfg, s.ws)
	if err != nil {
		return err
	}
	s.live = live
	// The session controlled each uncommitted sample when it wrote it, so none is held.
	if _, err = s.w.EndDomain(ctx, nil); err != nil {
		return err
	}
	for _, c := range s.ws {
		s.reportCommit(ctx, c, func(cesium.ChannelKey) bool { return false })
	}
	return nil
}

// writer returns the Cesium writer that takes the running write.
func (s *session) writer() *cesium.Writer { return cmp.Or(s.live, s.w) }

// writeFitting writes in, the series of the group of w. When a sample of in is late, it
// writes each half of in apart, so the write leaves out only the late samples.
func (s *session) writeFitting(
	ctx context.Context,
	w *clockWriter,
	in cesium.Frame,
) (cesium.Frame, bool, error) {
	out, refused, err := s.writeGroup(ctx, w, in)
	if err == nil {
		if s.cfg.Mode.stream() {
			s.addPieces(w, out)
		}
		if !*s.cfg.EnableAutoCommit && s.cfg.Mode != ModeStreamOnly && s.live == nil {
			w.addUncommitted(out)
		}
		return out, refused, nil
	}
	late, ok := errors.AsType[cesium.LateError](err)
	if !ok {
		return out, false, err
	}
	n := in.Get(late.Clock).Len()
	if n <= 1 {
		return cesium.Frame{}, s.leaveOut(w, in, late), nil
	}
	var older, newer cesium.Frame
	for key, series := range in.Entries() {
		head, tail := series.SplitAt(n / 2)
		older, newer = older.Append(key, head), newer.Append(key, tail)
	}
	out, refused, err = s.writeFitting(ctx, w, older)
	if err != nil {
		return out, false, err
	}
	// The newer half reads control again, so the older half commits with the control
	// that let it write.
	if *s.cfg.EnableAutoCommit && !out.Empty() {
		commitRefused, err := s.commitWrite(ctx)
		if err != nil {
			return out, false, err
		}
		refused = refused || commitRefused
	}
	rest, restRefused, err := s.writeFitting(ctx, w, newer)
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

// split returns the series of fr that Cesium stores and those of the leased virtual
// channels.
func (s *session) split(fr frame.Frame) (stored, leased frame.Frame) {
	if len(s.leased.keys) == 0 {
		return fr, leased
	}
	for key, series := range fr.Entries() {
		if s.leased.keys.Contains(key) {
			leased = leased.Append(key, series)
		} else {
			stored = stored.Append(key, series)
		}
	}
	return stored, leased
}

// commit commits the channels the session controls, then syncs the Cesium writer when
// the persist rule asks, also after a commit refused for no control. It returns the
// latest end of the clocks, and true with a zero end when the session lacked control of
// a channel with samples to commit.
func (s *session) commit(ctx context.Context) (telem.TimeStamp, bool, error) {
	for _, c := range s.ws {
		c.readControl(s.gates.lacks)
	}
	end, refused, err := s.commitRead(ctx)
	if err != nil {
		return 0, false, err
	}
	for _, c := range s.ws {
		s.reportCommit(ctx, c, s.skipLacked)
	}
	if err = s.maybeSync(ctx); err != nil {
		return 0, false, err
	}
	if refused {
		return 0, true, nil
	}
	return end, false, nil
}

// commitRead commits the channels that the session controlled at the last read of its
// control.
func (s *session) commitRead(ctx context.Context) (telem.TimeStamp, bool, error) {
	s.readLockEntries()
	defer s.readUnlockEntries()
	if s.live != nil {
		// live holds the samples that the session streamed on a full disk.
		if _, _, err := s.live.Commit(ctx, s.skipLacked); err != nil {
			return 0, false, s.fail(err)
		}
	}
	end, refused, err := s.w.Commit(ctx, s.skipLacked)
	return end, refused, s.fail(err)
}

// commitWrite commits what the last write stored, with the control that the write read,
// so a transfer after the write does not refuse samples that the write was let to
// store. It returns true when the commit skipped a channel. It does not sync.
func (s *session) commitWrite(ctx context.Context) (bool, error) {
	s.readLockEntries()
	defer s.readUnlockEntries()
	_, refused, err := s.writer().Commit(ctx, s.skipLacked)
	return refused && err == nil, err
}

// endDomain ends the domains of those of clocks whose channels the session controls,
// and commits the channels it controls on the clocks it refuses. It returns false when
// it refuses a clock, or when a clock keeps its domain because the session lacks
// control of one of its channels. The reads of control and the calls share one hold of
// the entries' read locks, so no transfer lands between them.
func (s *session) endDomain(ctx context.Context, clocks channel.Keys) (bool, error) {
	s.readLockEntries()
	defer s.readUnlockEntries()
	var ends, refuses []cesium.ChannelKey
	for _, c := range s.ws {
		switch {
		case !slices.Contains(clocks, channel.Key(c.clock)):
		case slices.ContainsFunc(c.member.keys, s.gates.lacks):
			refuses = append(refuses, c.clock)
		default:
			ends = append(ends, c.clock)
		}
	}
	if len(refuses) > 0 {
		if _, _, err := s.w.Commit(ctx, s.skipOutside(refuses)); err != nil {
			return false, s.fail(err)
		}
	}
	if len(ends) == 0 {
		return len(refuses) == 0, nil
	}
	kept, err := s.w.EndDomain(ctx, s.gates.lacks, ends...)
	if err != nil {
		return false, s.fail(err)
	}
	return len(refuses) == 0 && !kept, nil
}

// skipOutside returns a skip of each key that the session lacks control of, or whose
// clock is not one of clocks.
func (s *session) skipOutside(clocks []cesium.ChannelKey) func(cesium.ChannelKey) bool {
	return func(key cesium.ChannelKey) bool {
		c, ok := s.route[key]
		return !ok || s.gates.lacks(key) || !slices.Contains(clocks, c.clock)
	}
}

// readLockEntries locks the entry of each group of the session to read, in rising order
// of their first channels.
func (s *session) readLockEntries() {
	for _, c := range s.ws {
		c.entry.mu.RLock()
	}
}

// readUnlockEntries unlocks what readLockEntries locked.
func (s *session) readUnlockEntries() {
	for _, c := range s.ws {
		c.entry.mu.RUnlock()
	}
}

// fail names the holder in a refusal of err for a time range that another writer holds.
func (s *session) fail(err error) error {
	return s.svc.controls.nameHolder(err)
}

// relay sends written, the frame that the Cesium writer returned for a write, and
// leased to the relay as one frame when the writer streams. A session that skips late
// samples leaves the old commands of written out.
func (s *session) relay(
	ctx context.Context,
	written cesium.Frame,
	leased frame.Frame,
) error {
	if !s.cfg.Mode.stream() {
		return nil
	}
	written = s.sendCommands(written)
	fr := frame.NewFromStorage(written)
	if len(s.leased.keys) > 0 {
		for key, series := range s.leased.aligner.align(leased).Entries() {
			fr = fr.Append(key, series)
		}
	}
	fr = s.gates.discard(fr)
	return s.svc.sendWrite(ctx, relay.Response{
		Frame:   fr,
		Group:   s.cfg.ControlSubject.Group,
		Repeats: s.repeats(written),
	})
}

// markStored records that the running write stored written through m, the member of a
// group, and has not relayed it, so that a move of the keys of m to another session
// waits for the relay. The caller holds the read lock of m's entry.
func (s *session) markStored(m *groupMember, written cesium.Frame) {
	if !s.cfg.Mode.takes() || !holds(written, m.keys) {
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
}

// endRelay clears the marks of markStored at the end of the running write, after its
// relay or its failure, and lets the moves that wait for the relay go on.
func (s *session) endRelay() {
	if s.relayed == nil {
		return
	}
	for _, m := range s.marked {
		m.relaying.Store(nil)
	}
	close(*s.relayed)
	clear(s.marked)
	s.relayed, s.marked = nil, s.marked[:0]
}

// repeats returns the clocks that written, the frame that the Cesium writer returned
// for a write, holds stamps of, when the session has a time_of source: the writer of
// the source streams those stamps in a frame of its own.
func (s *session) repeats(written cesium.Frame) channel.Keys {
	if s.cfg.TimeOf == 0 {
		return nil
	}
	var keys channel.Keys
	for key, series := range written.Entries() {
		if clock := channel.Key(key); series.Clock == key && series.Len() > 0 &&
			!keys.Contains(clock) {
			keys = append(keys, clock)
		}
	}
	return keys
}
