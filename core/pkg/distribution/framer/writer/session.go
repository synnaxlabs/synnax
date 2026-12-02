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

// session runs the Cesium writer of a writer's stored channels behind the writer's
// request and response streams. It also gates and relays the writer's leased virtual
// channels, so that each command makes one control update. The first error ends the
// work of the session: every later request gets it as authorized. A refusal for no
// control is not an error. A refused write makes the next commit unauthorized, and a
// refused commit or end of domain is unauthorized.
type session struct {
	confluence.UnarySink[Request]
	confluence.AbstractUnarySource[Response]
	w *cesium.Writer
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
	// lacks reports whether the session lacks control of a channel. Cesium calls it
	// under the channel's claim lock.
	lacks func(cesium.ChannelKey) bool
	// autoIndex is nil when the writer does not stamp its indexes.
	autoIndex *indexStamper
	// autoCommit is true when the session commits after each write.
	autoCommit bool
	// persistInterval is the least time between two syncs of auto commits. The session
	// syncs every commit when it does not auto commit, and every auto commit when
	// persistInterval is not positive.
	persistInterval telem.TimeSpan
	clock           xtime.Clock
	lastSync        time.Time
	// writes is where the session sends each written frame when mode streams.
	writes confluence.Inlet[relay.Response]
	// relayStopped closes when the relay stops. Writes then skip the relay.
	relayStopped <-chan struct{}
	mode         Mode
	group        uint32
	// err is the first error of a command.
	err     error
	errSent bool
	// writeRefused is true when a write was refused for no control since the last
	// commit.
	writeRefused bool
	// synchronous is true when every write gets a response.
	synchronous bool
}

func (s *Service) newSession(
	w *cesium.Writer,
	cfg Config,
	autoIndex *indexStamper,
	g *gates,
	leased leasedChannels,
	releaseStored func(),
) *session {
	return &session{
		w:               w,
		gates:           g,
		controls:        s.controls,
		leased:          set.New(leased.keys...),
		aligner:         leased.aligner,
		release:         leased.release,
		releaseStored:   releaseStored,
		lacks:           g.lacks,
		autoIndex:       autoIndex,
		writes:          s.cfg.Writes,
		relayStopped:    s.cfg.RelayStopped,
		autoCommit:      *cfg.EnableAutoCommit,
		persistInterval: cfg.AutoIndexPersistInterval,
		clock:           s.cfg.Clock,
		lastSync:        s.cfg.Clock.Now(),
		mode:            cfg.Mode,
		group:           cfg.ControlSubject.Group,
		synchronous:     *cfg.Sync,
	}
}

// Flow implements confluence.Flow.
func (s *session) Flow(sCtx signal.Context, opts ...confluence.Option) {
	o := confluence.NewOptions(opts)
	o.AttachClosables(s.Out)
	sCtx.Go(func(ctx context.Context) (err error) {
		// A panic in run that the caller recovers still closes the writer.
		defer func() { err = s.close(err) }()
		return s.run(ctx)
	}, o.Signal...)
}

// run serves requests until the inlet closes or ctx ends.
func (s *session) run(ctx context.Context) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case req, ok := <-s.In.Outlet():
			if !ok {
				return nil
			}
			end, authorized, err := s.exec(ctx, req)
			if s.err == nil {
				s.err = err
			}
			if err = s.respond(ctx, req, end, authorized, err); err != nil {
				return err
			}
		}
	}
}

// close releases the control of the session and its hold on the leased virtual
// channels, then the Cesium writer, so that no other session waits on the persist of
// the close for control, and then its hold on the stored channels. It returns the first
// error of the session or of the Cesium writer, and otherwise cause.
func (s *session) close(cause error) error {
	s.controls.notify(s.gates.release())
	if s.release != nil {
		s.release()
	}
	err := errors.Combine(s.err, s.w.Close())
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
	if s.err != nil {
		return 0, true, s.err
	}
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
		if transfers, err = s.gates.setAuthority(req.Config); err != nil {
			return 0, false, err
		}
		s.controls.notify(transfers)
		return 0, true, nil
	case CommandEndDomain:
		if authorized, err = s.endDomain(ctx, req.Config.Keys); err != nil {
			return 0, false, err
		}
		if err = s.maybeSync(); err != nil {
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
// A refusal for no control is not an error: write returns authorized false.
func (s *session) write(
	ctx context.Context,
	fr frame.Frame,
) (authorized bool, err error) {
	fr, leased := s.split(fr)
	leased, leasedRefused := s.gates.exclude(leased)
	st := fr.ToStorage()
	if s.autoIndex != nil {
		st = s.autoIndex.stamp(st)
	}
	// The Cesium writer of an auto commit session commits each index group after
	// its write.
	written, refused, err := s.w.Write(ctx, st, s.lacks)
	if err != nil {
		return false, s.fail(err)
	}
	if s.autoCommit {
		if err = s.maybeSync(); err != nil {
			return false, err
		}
	}
	refused = refused || leasedRefused
	s.writeRefused = s.writeRefused || refused
	return !refused, s.relay(ctx, written, leased)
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

// commit commits the channels the session controls, then syncs the Cesium writer when
// the persist rule asks, also after a commit refused for no control. It returns true
// when the session lacked control of a channel with samples to commit.
func (s *session) commit(ctx context.Context) (telem.TimeStamp, bool, error) {
	end, refused, err := s.w.Commit(ctx, s.lacks)
	if err != nil {
		return 0, false, s.fail(err)
	}
	if syncErr := s.maybeSync(); syncErr != nil {
		return 0, false, syncErr
	}
	return end, refused, nil
}

// endDomain commits and ends the domains of the indexes the session may end, and
// commits the channels it controls in the groups of the others. It returns false when
// it refuses an index, or when an index keeps its domain because the session lacks
// control of a channel of its group.
func (s *session) endDomain(ctx context.Context, indexes channel.Keys) (bool, error) {
	ended, refused := s.gates.endDomain(indexes)
	if len(refused) > 0 {
		if _, _, err := s.w.Commit(ctx, s.lacks, refused...); err != nil {
			return false, s.fail(err)
		}
	}
	kept, err := s.w.EndDomain(ctx, s.lacks, ended...)
	if err != nil {
		return false, s.fail(err)
	}
	return len(refused) == 0 && !kept, nil
}

// fail names the holder in a refusal of err for a time range that another writer holds.
func (s *session) fail(err error) error {
	return s.controls.nameHolder(err)
}

// maybeSync syncs the Cesium writer on every commit when the session does not auto
// commit, and otherwise once persistInterval has passed since the last sync.
func (s *session) maybeSync() error {
	if s.autoCommit && s.persistInterval > 0 {
		now := s.clock.Now()
		if now.Sub(s.lastSync) < s.persistInterval.Duration() {
			return nil
		}
		s.lastSync = now
	}
	return s.w.Sync()
}

// relay sends written and leased to the relay as one frame when the writer streams.
func (s *session) relay(
	ctx context.Context,
	written cesium.Frame,
	leased frame.Frame,
) error {
	if !s.mode.Stream() {
		return nil
	}
	fr := frame.NewFromStorage(written)
	if len(s.leased) > 0 {
		for key, series := range s.aligner.align(leased).Entries() {
			fr = fr.Append(key, series)
		}
	}
	return sendWrite(ctx, s.writes, s.relayStopped, relay.Response{
		Frame: fr,
		Group: s.group,
	})
}

// respond sends the response to req. A write gets a response only when the writer is
// sync, or with its first error.
func (s *session) respond(
	ctx context.Context,
	req Request,
	end telem.TimeStamp,
	authorized bool,
	err error,
) error {
	if req.Command == CommandWrite && !s.synchronous && (err == nil || s.errSent) {
		return nil
	}
	if err != nil {
		s.errSent = true
	}
	return signal.SendUnderContext(ctx, s.Out.Inlet(), Response{
		Command:    req.Command,
		SeqNum:     req.SeqNum,
		End:        end,
		Authorized: authorized,
		Err:        err,
	})
}
