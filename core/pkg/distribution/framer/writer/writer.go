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
	"io"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
)

// StreamWriter is a channel-based writer for telemetry frames.
type StreamWriter = confluence.Segment[Request, Response]

// ErrClosed is returned when a method is called on a Writer after it has been closed,
// or when its pipeline exits before it answers.
var ErrClosed = errors.New("writer closed")

// Writer is a buffered, synchronous wrapper around a StreamWriter that exposes a
// method-based interface for writing frames. Writer is not safe for concurrent use.
type Writer struct {
	requests  confluence.Inlet[Request]
	responses confluence.Outlet[Response]
	shutdown  io.Closer
	closeErr  error
	cfg       Config
	picked    PickedClocks
	unsaved   bool
}

// New starts stream and returns a Writer that drives it, which the caller must Close.
// cfg is the configuration that opened stream, and picked holds the clocks that storage
// picked for it. Once ctx is canceled, Write and Commit return ErrClosed.
func New(
	ctx context.Context,
	stream StreamWriter,
	cfg Config,
	picked PickedClocks,
	ins alamos.Instrumentation,
) *Writer {
	sCtx, cancel := signal.WithCancel(ctx, signal.WithInstrumentation(ins))
	req := confluence.NewStream[Request]()
	res := confluence.NewStream[Response]()
	stream.InFrom(req)
	stream.OutTo(res)
	stream.Flow(
		sCtx,
		confluence.CloseOutputInletsOnExit(),
		confluence.CancelOnFail(),
		confluence.RecoverWithErrOnPanic(),
	)
	return &Writer{
		cfg:       cfg,
		picked:    picked,
		requests:  req,
		responses: res,
		shutdown:  signal.NewHardShutdown(sCtx, cancel),
	}
}

// Clocks returns the clock that storage picked at the open for each stored channel of
// the writer. A frame holds the time of a channel's group under its clock.
func (w *Writer) Clocks() PickedClocks { return w.picked }

// Write writes the given frame, returning whether the write was authorized. When Sync
// is false, Write returns true and Commit reports a refused write. The writer sets the
// alignment of each series in frame and can set its time range, possibly after Write
// returns, so the caller must not use frame again. Pass a copy to keep using it.
func (w *Writer) Write(frame frame.Frame) (authorized bool, err error) {
	res, err := w.exec(Request{Frame: frame, Command: CommandWrite}, *w.cfg.Sync)
	w.unsaved = res.Unsaved
	if err != nil {
		return false, err
	}
	authorized = !*w.cfg.Sync || res.Authorized
	return authorized, err
}

// Unsaved returns whether the last Write streamed its samples and stored none of them,
// since the disk was full. It is always false when Sync is false.
func (w *Writer) Unsaved() bool { return w.unsaved }

// Commit commits all writes since the last commit and returns the end of the commit. It
// returns once every commit of the writer is durable, auto commits included.
// authorized is false if the writer lacks control of a channel with samples to commit,
// and the end is then zero. authorized is also false if a write since the last commit
// was refused for no control. When the refused write landed in no channel of a group,
// the commit commits nothing in that group, unless a later write landed in it.
// The next commit then commits the writes before the refused write, unless another
// writer already stored them. The other groups commit as usual. The end is the latest
// across the groups, and a group that commits nothing counts the end of its last
// commit. The writer stays open so that it can regain control.
func (w *Writer) Commit() (end telem.TimeStamp, authorized bool, err error) {
	res, err := w.exec(Request{Command: CommandCommit}, true)
	if err != nil {
		return 0, false, err
	}
	return res.End, res.Authorized, nil
}

// SetAuthority updates the control authorities the writer holds over its channels.
func (w *Writer) SetAuthority(cfg Config) error {
	_, err := w.exec(Request{Command: CommandSetAuthority, Config: cfg}, true)
	return err
}

// EndDomain commits the writer, then ends the domains of the groups that clocks, taken
// from Clocks, time. The next write to such a group starts a new domain at its first
// timestamp, which frees the time before that timestamp for a writer in persist mode.
// It returns false when another writer controls a channel of one of the groups, and
// that group then keeps its domains. A key that is no clock of the writer ends
// nothing here. A writer of the service layer refuses such a key, and an empty clocks,
// with a validation error.
func (w *Writer) EndDomain(clocks channel.Keys) (authorized bool, err error) {
	res, err := w.exec(
		Request{Command: CommandEndDomain, Config: Config{Keys: clocks}},
		true,
	)
	if err != nil {
		return false, err
	}
	return res.Authorized, nil
}

func (w *Writer) exec(req Request, sync bool) (Response, error) {
	var res Response
	if w.closeErr != nil {
		return res, w.closeErr
	}
	var ok bool
	select {
	case res, ok = <-w.responses.Outlet():
		if res.Err != nil {
			return Response{}, w.close(res.Err)
		}
		if ok {
			// The response names late samples of an earlier write.
			return w.exec(req, sync)
		}
	case w.requests.Inlet() <- req:
		if !sync {
			return res, nil
		}
		for res = range w.responses.Outlet() {
			if res.Err != nil {
				return Response{}, w.close(res.Err)
			}
			if res.Command == req.Command {
				return res, nil
			}
		}
	}
	if err := w.close(nil); err != nil {
		return Response{}, err
	}
	return Response{}, errors.Wrap(ErrClosed, "writer exited without a response")
}

// Close closes the writer, releasing its control over the written region. Close returns
// any accumulated write error.
func (w *Writer) Close() error { return w.close(nil) }

func (w *Writer) close(err error) error {
	if w.closeErr != nil {
		return errors.Skip(w.closeErr, ErrClosed)
	}
	w.closeErr = err
	w.requests.Close()
	confluence.Drain(w.responses)
	w.closeErr = errors.Combine(w.closeErr, w.shutdown.Close())
	if w.closeErr != nil {
		return w.closeErr
	}
	w.closeErr = ErrClosed
	return nil
}
