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
	"io"

	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// These aliases and constants re-export the distribution-layer writer types so
// service-layer callers can refer to them through this package without importing the
// distribution layer directly.
type (
	// Command is an operation that can be executed on a Writer. Re-exported from
	// [writer.Command].
	Command = writer.Command
	// Mode configures the persistence and streaming behavior of a writer. Re-exported
	// from [writer.Mode].
	Mode = writer.Mode
	// Request represents a streaming call to a Writer. Re-exported from
	// [writer.Request].
	Request = writer.Request
	// Response represents a response to a streaming call to a Writer. Re-exported from
	// [writer.Response].
	Response = writer.Response
	// Late describes samples of one clock that a write did not both store and stream
	// for
	// their time. Re-exported from [writer.Late].
	Late = writer.Late
	// LateOutcome is what a write did with late samples. Re-exported from
	// [writer.LateOutcome].
	LateOutcome = writer.LateOutcome
	// StreamWriter is a channel-based writer for telemetry frames. Re-exported from
	// [writer.StreamWriter].
	StreamWriter = writer.StreamWriter
	// PickedClocks maps each stored channel of a writer with no index channel to the
	// clock that storage picked for its group. Re-exported from [writer.PickedClocks].
	PickedClocks = writer.PickedClocks
)

const (
	// CommandOpen represents opening the writer. Re-exported from [writer.CommandOpen].
	CommandOpen = writer.CommandOpen
	// CommandWrite represents a call to Writer.Write. Re-exported from
	// [writer.CommandWrite].
	CommandWrite = writer.CommandWrite
	// CommandCommit represents a call to Writer.Commit. Re-exported from
	// [writer.CommandCommit].
	CommandCommit = writer.CommandCommit
	// CommandSetAuthority represents a call to Writer.SetAuthority. Re-exported from
	// [writer.CommandSetAuthority].
	CommandSetAuthority = writer.CommandSetAuthority
	// ModePersistStream persists and streams written frames. Re-exported from
	// [writer.ModePersistStream].
	ModePersistStream = writer.ModePersistStream
	// ModePersistOnly persists written frames and does not stream them. Re-exported
	// from [writer.ModePersistOnly].
	ModePersistOnly = writer.ModePersistOnly
	// LateOutcomeLeftOut is for samples that are neither stored nor streamed, since
	// their time does not fit and a newer command of another subject came before them.
	// Re-exported from [writer.LateOutcomeLeftOut].
	LateOutcomeLeftOut = writer.LateOutcomeLeftOut
	// LateOutcomeOld is for samples that are not streamed, since they are older than a
	// command of another subject. Re-exported from [writer.LateOutcomeOld].
	LateOutcomeOld = writer.LateOutcomeOld
	// LateOutcomeDataOnClock is for samples that are streamed and not stored, since the
	// writer also writes data on their clock. Re-exported from
	// [writer.LateOutcomeDataOnClock].
	LateOutcomeDataOnClock = writer.LateOutcomeDataOnClock
	// LateOutcomeFutureStored is for commands that are streamed and not stored, since a
	// stored sample is too far in the future. Re-exported from
	// [writer.LateOutcomeFutureStored].
	LateOutcomeFutureStored = writer.LateOutcomeFutureStored
	// LateOutcomeNotCommand is for samples that are streamed and not stored, since the
	// Core does not know their channel as a command. Re-exported from
	// [writer.LateOutcomeNotCommand].
	LateOutcomeNotCommand = writer.LateOutcomeNotCommand
	// ModeStreamOnly streams written frames and does not persist them. Re-exported
	// from [writer.ModeStreamOnly].
	ModeStreamOnly = writer.ModeStreamOnly
	// AlwaysIndexPersistOnAutoCommit syncs every auto commit. Re-exported from
	// [writer.AlwaysIndexPersistOnAutoCommit].
	AlwaysIndexPersistOnAutoCommit = writer.AlwaysIndexPersistOnAutoCommit
	// CommandEndDomain represents a call to Writer.EndDomain. Re-exported from
	// [writer.CommandEndDomain].
	CommandEndDomain = writer.CommandEndDomain
)

// ErrClosed is returned when a method is called on a Writer after it has been closed,
// or when its pipeline exits before it answers. Re-exported from [writer.ErrClosed].
var ErrClosed = writer.ErrClosed

// Writer is a buffered, synchronous wrapper around a StreamWriter that exposes a
// method-based interface for writing frames. Writer is not safe for concurrent use.
type Writer struct {
	requests  confluence.Inlet[Request]
	responses confluence.Outlet[Response]
	shutdown  io.Closer
	closeErr  error
	cfg       Config
	picked    PickedClocks
}

// Clocks returns the clock that storage picked at the open for each stored channel of
// the writer with no index channel. A frame holds the time of such a channel's group
// under its clock.
func (w *Writer) Clocks() PickedClocks { return w.picked }

// Write writes the given frame to the cluster, returning whether the write was
// authorized. When the writer was opened with Sync set to false, authorization failures
// are only surfaced on Commit or Close. The writer sets the alignment of each series in
// frame and can set its time range, possibly after Write returns, so the caller must
// not use frame again. Pass a ShallowCopy to keep using it.
func (w *Writer) Write(frame frame.Frame) (authorized bool, err error) {
	res, err := w.exec(Request{Frame: frame, Command: CommandWrite}, *w.cfg.Sync)
	if err != nil {
		return false, err
	}
	authorized = !*w.cfg.Sync || res.Authorized
	return authorized, err
}

// Commit commits all writes since the last commit and returns the end of the commit.
// authorized is false if the writer lacks control of a channel with samples to commit,
// and the end is then zero. authorized is also false if a write since the last commit
// was refused for no control. When the refused write landed in no channel of an index
// group, the commit commits nothing in that group, unless a later write landed in it.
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

// EndDomain commits the writer, then ends the domains of the given indexes and of the
// data channels they index. The next write to an index starts a new domain at its first
// timestamp, which frees the time before that timestamp for a writer in persist mode.
// It returns false if another writer controls an index or one of its data channels. The
// index and its data channels then keep their domains. It returns a validation error if
// indexes is empty, or if a key is neither an index the writer was opened with nor a
// clock that storage picked for the writer. A key may also be the index of a stored
// data channel of the writer when the Clocks of its config hold the index. When the
// writer does not write that index, EndDomain ends nothing on it or its data channels,
// and returns false, with no error, while another writer controls the index or one of
// the writer's channels on it. It returns an error that wraps access.ErrDenied for the
// index of such a channel outside Clocks.
func (w *Writer) EndDomain(indexes channel.Keys) (authorized bool, err error) {
	res, err := w.exec(
		Request{Command: CommandEndDomain, Config: Config{Keys: indexes}},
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
