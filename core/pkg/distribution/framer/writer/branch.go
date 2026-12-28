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

	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
)

// branch serves the requests of one branch of a writer: its session or its free writer.
// The first error of a request sticks: every later request gets it as authorized
// without running, and run returns it when the requests end. A write gets a response
// only when the writer is sync, when it has late samples, or with the first error.
type branch struct {
	confluence.AbstractUnarySink[Request]
	confluence.AbstractUnarySource[Response]
	// err is the first error of a request.
	err     error
	errSent bool
	// sync is true when every write gets a response.
	sync bool
	// late holds the late samples of the running write. Its response takes them.
	late []Late
	// unsaved is true when a write since the last commit found the disk full. The
	// response to the commit takes it.
	unsaved bool
	// writeUnsaved is true when the running write found the disk full. The response to
	// the write takes it.
	writeUnsaved bool
}

// run serves requests until the inlet closes or ctx ends. exec runs a request and
// returns the end of a commit, whether the request was authorized, and its error.
func (b *branch) run(
	ctx context.Context,
	exec func(context.Context, Request) (telem.TimeStamp, bool, error),
) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case req, ok := <-b.In.Outlet():
			if !ok {
				return b.err
			}
			end, authorized, err := telem.TimeStamp(0), true, b.err
			if err == nil {
				end, authorized, err = exec(ctx, req)
				b.err = err
			}
			if err = b.respond(ctx, req, end, authorized, err); err != nil {
				return err
			}
		}
	}
}

func (b *branch) respond(
	ctx context.Context,
	req Request,
	end telem.TimeStamp,
	authorized bool,
	err error,
) error {
	late := b.late
	b.late = nil
	unsaved := b.writeUnsaved
	b.writeUnsaved = false
	if req.Command == CommandWrite && !b.sync && len(late) == 0 &&
		(err == nil || b.errSent) {
		return nil
	}
	if err != nil {
		b.errSent = true
	}
	if req.Command == CommandCommit {
		unsaved = b.unsaved
		b.unsaved = false
	}
	return signal.SendUnderContext(ctx, b.Out.Inlet(), Response{
		Command:    req.Command,
		SeqNum:     req.SeqNum,
		End:        end,
		Authorized: authorized,
		Err:        err,
		Late:       late,
		Unsaved:    unsaved,
	})
}
