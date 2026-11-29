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
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
)

// session runs the Cesium writer of a writer's stored channels behind the writer's
// request and response streams. The first error ends the work of the session: every
// later request gets it. A refusal for no control is not an error. A refused write
// makes the next commit unauthorized, and a refused commit or end of domain is
// unauthorized.
type session struct {
	confluence.UnarySink[Request]
	confluence.AbstractUnarySource[Response]
	w       *cesium.Writer
	stamper *unindexedStamper[cesium.ChannelKey]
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
	// err is the first error that the session raised itself. The Cesium writer keeps
	// its own first error and returns it from every later call.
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
	virtual []cesium.ChannelKey,
	autoIndex *indexStamper,
) *session {
	return &session{
		w:               w,
		stamper:         newUnindexedStamper(virtual),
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
			if err = s.respond(ctx, req, end, authorized, err); err != nil {
				return err
			}
		}
	}
}

// close releases the Cesium writer. It returns the first error of the session or of
// the Cesium writer, joined with any error of the release, and otherwise cause.
func (s *session) close(cause error) error {
	if err := errors.Combine(s.err, s.w.Close()); err != nil {
		return err
	}
	return cause
}

func (s *session) exec(
	ctx context.Context,
	req Request,
) (end telem.TimeStamp, authorized bool, err error) {
	if s.err != nil {
		return 0, false, s.err
	}
	switch req.Command {
	case CommandWrite:
		authorized, err = s.write(ctx, req.Frame)
		return 0, authorized && err == nil, err
	case CommandCommit:
		end, err = s.commit(ctx)
		refused := s.writeRefused
		s.writeRefused = false
		if err == nil {
			return end, !refused, nil
		}
	case CommandSetAuthority:
		err = s.w.SetAuthority(req.Config.toStorage())
	case CommandEndDomain:
		err = s.w.EndDomain(ctx, req.Config.Keys.Uint32()...)
		if err == nil || errors.Is(err, control.ErrUnauthorized) {
			if syncErr := s.maybeSync(); syncErr != nil {
				err = syncErr
			}
		}
	case CommandOpen:
		fallthrough
	default:
		s.err = errors.Wrapf(
			validate.ErrValidation,
			"invalid writer command %v",
			req.Command,
		)
		return 0, false, s.err
	}
	if errors.Is(err, control.ErrUnauthorized) {
		return 0, false, nil
	}
	return 0, err == nil, err
}

// write writes fr, commits it when the session auto commits, and relays the frame that
// the Cesium writer returns. A refusal for no control is not an error: write returns
// authorized false.
func (s *session) write(
	ctx context.Context,
	fr frame.Frame,
) (authorized bool, err error) {
	st := fr.ToStorage()
	s.stamper.stamp(st)
	if s.autoIndex != nil {
		st = s.autoIndex.stamp(st)
	}
	// The Cesium writer of an auto commit session commits each index group after
	// its write.
	written, err := s.w.Write(ctx, st)
	refused := errors.Is(err, control.ErrUnauthorized)
	if err != nil && !refused {
		return false, err
	}
	if s.autoCommit {
		if err = s.maybeSync(); err != nil {
			return false, err
		}
	}
	s.writeRefused = s.writeRefused || refused
	return !refused, s.relay(ctx, written)
}

// commit commits the Cesium writer, then syncs it when the persist rule asks, also
// after a commit refused for no control.
func (s *session) commit(ctx context.Context) (telem.TimeStamp, error) {
	end, err := s.w.Commit(ctx)
	// A commit refused for no control still applies the indexes the writer controls.
	if err != nil && !errors.Is(err, control.ErrUnauthorized) {
		return 0, err
	}
	if syncErr := s.maybeSync(); syncErr != nil {
		return 0, syncErr
	}
	return end, err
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

// relay sends fr to the relay when the writer streams.
func (s *session) relay(ctx context.Context, fr cesium.Frame) error {
	if !s.mode.Stream() {
		return nil
	}
	return sendWrite(ctx, s.writes, s.relayStopped, relay.Response{
		Frame: frame.NewFromStorage(fr),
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
