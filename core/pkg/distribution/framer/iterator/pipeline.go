// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package iterator

import (
	"context"

	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/signal"
)

// Pipeline runs one request at a time on a flowing StreamIterator. It is not safe for
// concurrent use.
type Pipeline struct {
	// Requests is the input stream of the StreamIterator.
	Requests confluence.Inlet[Request]
	// Responses is the output stream of the StreamIterator, which must close it on
	// exit.
	Responses confluence.Outlet[Response]
	// Shutdown cancels the context that the StreamIterator flows under.
	Shutdown context.CancelFunc
	// WaitGroup tracks the routines of the StreamIterator.
	WaitGroup signal.WaitGroup
	stopErr   error
	stopped   bool
	closed    bool
}

// Exec sends req, appends its data responses to value, and returns its ack. If the
// StreamIterator exits first, Exec and every later call return a false ack with the
// error that stopped it. An exit without an error gives an error that wraps ErrClosed.
// After Close, the ack holds ErrClosed.
func (p *Pipeline) Exec(req Request, value *[]Response) Response {
	return p.ExecFunc(req, func(res Response) error {
		*value = append(*value, res)
		return nil
	})
}

// ExecFunc runs as Exec does, but gives each data response of req to emit as it
// arrives. An error or a panic of emit stops the StreamIterator. After an error,
// ExecFunc and every later call return a false ack with it, and Close returns it.
func (p *Pipeline) ExecFunc(req Request, emit func(Response) error) Response {
	if p.closed {
		return failedAck(ErrClosed)
	}
	if p.stopped {
		return failedAck(p.stopErr)
	}
	var (
		acked   bool
		emitErr error
	)
	defer func() {
		if acked || p.stopped {
			return
		}
		// The StreamIterator can still wait to send a response, so only a cancel ends
		// it. That cancel is not an error of the read.
		p.Shutdown()
		err := p.stop()
		if errors.Is(err, context.Canceled) {
			err = nil
		}
		p.stopErr = errors.Combine(emitErr, err)
	}()
	requests := p.Requests.Inlet()
	for {
		select {
		case requests <- req:
			requests = nil
		case res, ok := <-p.Responses.Outlet():
			if !ok {
				if p.stop() == nil {
					p.stopErr = errors.Wrap(
						ErrClosed,
						"iterator exited without a response",
					)
				}
				return failedAck(p.stopErr)
			}
			if res.Variant == ResponseVariantAck {
				acked = true
				return res
			}
			if emitErr = emit(res); emitErr != nil {
				return failedAck(emitErr)
			}
		}
	}
}

func failedAck(
	err error,
) Response {
	return Response{Variant: ResponseVariantAck, Error: err}
}

// Close stops the StreamIterator and returns the error that stopped it. Closing a
// closed Pipeline returns nil.
func (p *Pipeline) Close() error {
	if p.closed {
		return nil
	}
	p.closed = true
	defer p.Shutdown()
	return p.stop()
}

func (p *Pipeline) stop() error {
	if !p.stopped {
		p.stopped = true
		p.Requests.Close()
		p.stopErr = p.WaitGroup.Wait()
	}
	return p.stopErr
}
