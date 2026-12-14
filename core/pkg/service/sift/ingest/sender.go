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
	"time"

	ingestv1 "github.com/sift-stack/sift/go/gen/sift/ingest/v1"
	"github.com/synnaxlabs/x/errors"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// sender sends requests on an ingest stream that it opens on the first send after
// each confirm. A sender is not safe for concurrent use.
type sender struct {
	client ingestv1.IngestServiceClient
	// stopTimeout bounds the stream after runCtx ends.
	stopTimeout time.Duration
	stream      ingestv1.IngestService_IngestWithConfigDataStreamClient
	// cancel ends the ctx of stream. It is nil when no stream is open.
	cancel context.CancelCauseFunc
	// release stops the stream from ending when runCtx ends.
	release func() bool
}

// send sends req, and first opens a stream on ctx when none is open. The stream lives
// until ctx ends, stopTimeout after runCtx ends, or until the next confirm. A Sift that
// stops reading then cannot block a stop.
func (s *sender) send(
	ctx, runCtx context.Context,
	req *ingestv1.IngestWithConfigDataStreamRequest,
) error {
	if s.stream == nil {
		streamCtx, cancel := context.WithCancelCause(ctx)
		stream, err := s.client.IngestWithConfigDataStream(streamCtx)
		if err != nil {
			cancel(err)
			return err
		}
		s.release = context.AfterFunc(runCtx, func() {
			time.AfterFunc(s.stopTimeout, func() { cancel(errNotConfirmed) })
		})
		s.stream, s.cancel = stream, cancel
	}
	if err := s.stream.Send(req); err != nil {
		if errors.Is(err, io.EOF) {
			// Sift ended the stream; its status is the real error.
			_, err = s.stream.CloseAndRecv()
		}
		s.abort(err)
		return err
	}
	return nil
}

// confirm half-closes the stream and waits for Sift to confirm every request sent on
// it. When ctx ends first, confirm ends the stream and returns the cause of ctx.
func (s *sender) confirm(ctx context.Context) error {
	if s.stream == nil {
		return nil
	}
	cancel := s.cancel
	stop := context.AfterFunc(ctx, func() { cancel(context.Cause(ctx)) })
	_, err := s.stream.CloseAndRecv()
	stop()
	if err != nil && ctx.Err() != nil {
		err = context.Cause(ctx)
	}
	s.abort(err)
	return err
}

// abort ends the stream with cause, without waiting for Sift.
func (s *sender) abort(cause error) {
	if s.cancel != nil {
		s.release()
		s.cancel(cause)
	}
	s.stream, s.cancel, s.release = nil, nil, nil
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
