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
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/x/telem"
)

//go:generate go tool stringer -type=Command

// Command is an operation that can be executed on a Writer.
type Command uint8

const (
	// CommandOpen represents opening the writer.
	CommandOpen Command = iota
	// CommandWrite represents a call to Writer.Write.
	CommandWrite
	// CommandCommit represents a call to Writer.Commit.
	CommandCommit
	// CommandSetAuthority represents a call to Writer.SetAuthority.
	CommandSetAuthority
	// CommandEndDomain represents a call to Writer.EndDomain.
	CommandEndDomain
)

// Mode sets whether a writer persists its frames, streams them, or both.
type Mode uint8

const (
	// ModePersistStream persists and streams written frames.
	ModePersistStream Mode = iota + 1
	// ModePersistOnly persists written frames and does not stream them. The writer
	// holds only the time it has committed, so it can write behind a live writer.
	ModePersistOnly
	// ModeStreamOnly streams written frames and does not persist them. The writer opens
	// an unstored Cesium writer, which checks and stamps its frames and stores no
	// sample.
	ModeStreamOnly
)

func (m Mode) stream() bool { return m != ModePersistOnly }

// takes reports whether a writer in the mode takes the keys that it controls from the
// writer that holds them. A writer that only persists never does, and one that only
// streams holds none.
func (m Mode) takes() bool { return m == ModePersistStream }

// AlwaysIndexPersistOnAutoCommit is the AutoIndexPersistInterval of a writer that syncs
// every auto commit.
const AlwaysIndexPersistOnAutoCommit telem.TimeSpan = -1

// Request represents a streaming call to a Writer.
type Request struct {
	// Config sets the configuration to use when opening the writer. CommandSetAuthority
	// reads its authorities from Config, and CommandEndDomain reads its clocks from
	// Config.Keys.
	Config Config
	// Frame is the telemetry frame. This field is only acknowledged during Write
	// commands.
	Frame frame.Frame
	// SeqNum matches the request with its response.
	SeqNum int
	// Command is the command to execute on the writer.
	Command Command
}

// Response represents a response to a streaming call to a Writer.
type Response struct {
	// Err contains an error that occurred when attempting to execute a request on a
	// writer.
	Err error
	// SeqNum is the current sequence number of the command. This value will correspond
	// to the Request.SeqNum that executed the command.
	SeqNum int
	// End is the end timestamp of the domain on commit. This value is only valid for
	// CommandCommit, and it is zero if the commit fails or lacks control.
	End telem.TimeStamp
	// Command is the command that was executed on the writer.
	Command Command
	// Authorized flags whether the operation was authorized. It is only valid during
	// calls to CommandWrite, CommandCommit, and CommandEndDomain. A commit is not
	// authorized if the writer lacks control of a channel with samples to commit, or if
	// a write since the last commit was refused for no control.
	Authorized bool
	// Unsaved is true in the response to a CommandWrite that streamed and stored
	// nothing, since the disk was full. It is true in the response to a CommandCommit
	// when a write since the last commit did so. The commit committed the other writes.
	Unsaved bool
	// Late names the samples that a CommandWrite did not stream for their time. A clock
	// can have an entry for each outcome, and more when its channels differ in the
	// samples. It leaves out channels that the writer lacks control of. Only a writer
	// with Config.SkipsLate sets it, and a write that sets it gets a response even when
	// the writer is not sync.
	Late []Late
}

// LateOutcome is what a write did with late samples.
type LateOutcome uint8

const (
	// LateOutcomeLeftOut is for samples that are neither stored nor streamed, since
	// their time does not fit.
	LateOutcomeLeftOut LateOutcome = iota
	// LateOutcomeOld is for samples that are not streamed, since each is more than 1 s
	// older than the last command of another subject on its channel. They are stored
	// when the writer persists.
	LateOutcomeOld
)

// Late describes samples of one clock that a write did not stream for their time.
type Late struct {
	// Clock is the clock of the samples.
	Clock channel.Key `json:"clock"`
	// Keys are the data channels of the samples.
	Keys channel.Keys `json:"keys"`
	// Samples is the number of samples of each channel.
	Samples int64 `json:"samples"`
	// Stamp is the last late stamp.
	Stamp telem.TimeStamp `json:"stamp"`
	// Last is the stamp that Stamp had to come after, or the time of the last command
	// of another subject when Outcome is LateOutcomeOld.
	Last telem.TimeStamp `json:"last"`
	// Outcome is what the write did with the samples.
	Outcome LateOutcome `json:"outcome"`
}
