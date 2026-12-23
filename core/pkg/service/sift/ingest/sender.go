// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ingest

import (
	"context"
	"io"
	"maps"
	"slices"
	"time"

	ingestv1 "github.com/sift-stack/sift/go/gen/sift/ingest/v1"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// errNotConfirmed is the cause of a confirm that Sift did not answer in time.
var errNotConfirmed = status.Error(
	codes.DeadlineExceeded,
	"Sift did not confirm the data sent",
)

// sender sends the batches of one attempt, and saves in progress what Sift confirms. It
// opens an ingest stream on the first request after each confirm. A sender is not safe
// for concurrent use.
type sender struct {
	*progress
	engine *Engine
	stream ingestv1.IngestService_IngestWithConfigDataStreamClient
	// cancel ends the ctx of stream. It is nil when no stream is open.
	cancel context.CancelCauseFunc
	// cause returns why the ctx of stream ended, or nil while it has not.
	cause func() error
	// sent holds the position of each index and of each channel with no index after the
	// last batch sent.
	sent Positions
	// values holds, for each data channel, the time after the last value sent.
	values map[channel.Key]telem.TimeStamp
	// pending counts the values sent since the last checkpoint.
	pending uint64
	// live is set once the reader sends live samples.
	live bool
	// idle is the idle of the last checkpoint.
	idle telem.TimeStamp
}

// newSender returns a sender that starts from p.
func newSender(e *Engine, p *progress) *sender {
	return &sender{
		progress: p,
		engine:   e,
		sent:     maps.Clone(p.confirmed),
		values:   maps.Clone(p.confirmedValues),
	}
}

// send sends each batch from in until in closes, then waits for Sift to confirm them.
// When ctx ends first, it ends the stream and returns the cause of ctx.
func (s *sender) send(ctx context.Context, in <-chan batch) (err error) {
	defer func() { s.abort(err) }()
	for {
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case b, ok := <-in:
			if !ok {
				return s.confirm(ctx, checkpoint{idle: s.idle})
			}
			if err := s.sendBatch(ctx, b); err != nil {
				return err
			}
		}
	}
}

func (s *sender) sendBatch(ctx context.Context, b batch) error {
	// Marking first keeps the marks of a batch that fails to send.
	s.merge(b.marked)
	for _, req := range b.requests {
		if err := s.sendRequest(ctx, req); err != nil {
			return err
		}
	}
	b.move(s.sent)
	b.advance(s.values)
	s.pending += b.samples
	s.live = b.live
	if err := s.engine.report(ctx, s.progress); err != nil {
		return err
	}
	if b.checkpoint == nil {
		return nil
	}
	return s.confirm(ctx, *b.checkpoint)
}

// sendRequest sends req, and first opens a stream on ctx when none is open.
func (s *sender) sendRequest(
	ctx context.Context,
	req *ingestv1.IngestWithConfigDataStreamRequest,
) error {
	if s.stream == nil {
		streamCtx, cancel := context.WithCancelCause(ctx)
		s.cancel = cancel
		s.cause = func() error { return context.Cause(streamCtx) }
		stream, err := s.engine.ingest.IngestWithConfigDataStream(streamCtx)
		if err != nil {
			err = s.streamError(err)
			s.abort(err)
			return err
		}
		s.stream = stream
	}
	err := s.stream.Send(req)
	if errors.Is(err, io.EOF) {
		// Sift ended the stream; its status is the real error.
		_, err = s.stream.CloseAndRecv()
	}
	return s.streamError(err)
}

// streamError returns why the ctx of stream ended when it did, and err otherwise. gRPC
// reports only that the ctx ended. It returns nil when err is nil.
func (s *sender) streamError(err error) error {
	if err == nil {
		return nil
	}
	if cause := s.cause(); cause != nil {
		return cause
	}
	return err
}

// confirm waits up to ConfirmTimeout for Sift to confirm every batch sent, then reports
// the new positions. Unless cp.always is set, it reports nothing when nothing changed.
func (s *sender) confirm(ctx context.Context, cp checkpoint) error {
	if err := s.closeStream(); err != nil {
		return err
	}
	s.idle = cp.idle
	maps.Copy(s.confirmedValues, s.values)
	for index, keys := range cp.cleared {
		for key := range keys {
			s.unindexed[index].Remove(key)
		}
	}
	s.engine.cfg.Fills.confirm(cp.filled)
	through := s.through()
	if !cp.always && len(cp.filled) == 0 && s.pending == 0 &&
		maps.Equal(s.sent, s.confirmed) && through == s.reported {
		return s.engine.report(ctx, s.progress)
	}
	maps.Copy(s.confirmed, s.sent)
	s.confirms++
	samples := s.pending
	s.pending = 0
	s.reported = through
	if err := s.engine.cfg.OnCheckpoint(ctx, Checkpoint{
		Positions: maps.Clone(s.confirmed),
		Through:   through,
		Samples:   samples,
		Behind:    s.behind(),
	}); err != nil {
		return err
	}
	s.unreported = false
	return nil
}

func (s *sender) through() telem.TimeStamp {
	positions := slices.Collect(maps.Values(s.sent))
	if s.live {
		return max(slices.Max(positions), s.idle)
	}
	return slices.Min(positions)
}

// closeStream half-closes the stream, if one is open, and waits for Sift to confirm
// every request sent on it.
func (s *sender) closeStream() error {
	if s.stream == nil {
		return nil
	}
	endStream := s.cancel
	timeout := time.AfterFunc(
		s.engine.cfg.ConfirmTimeout.Duration(),
		func() { endStream(errNotConfirmed) },
	)
	_, err := s.stream.CloseAndRecv()
	timeout.Stop()
	err = s.streamError(err)
	s.abort(err)
	return err
}

// abort ends the stream with cause, without waiting for Sift.
func (s *sender) abort(cause error) {
	if s.cancel != nil {
		s.cancel(cause)
	}
	s.stream, s.cancel, s.cause = nil, nil, nil
}

// permanentCodes are the gRPC codes that retrying cannot fix.
var permanentCodes = map[codes.Code]string{
	codes.Unauthenticated:    "Sift rejected the API key",
	codes.PermissionDenied:   "the API key has no permission for this",
	codes.InvalidArgument:    "Sift rejected the request",
	codes.NotFound:           "Sift could not find what the request names",
	codes.FailedPrecondition: "Sift rejected the request",
	codes.Unimplemented:      "the Sift server does not support this API",
}

// classify reports whether retrying cannot fix err, and wraps such an error with a
// message for the user.
func classify(err error) (bool, error) {
	st, ok := status.FromError(err)
	if !ok {
		return false, err
	}
	msg, permanent := permanentCodes[st.Code()]
	if !permanent {
		return false, err
	}
	return true, errors.Wrap(err, msg)
}
