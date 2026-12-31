// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer

import "github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"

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
	// Late describes samples of one clock that a write did not stream for their time.
	// Re-exported from [writer.Late].
	Late = writer.Late
	// StreamWriter is a channel-based writer for telemetry frames. Re-exported from
	// [writer.StreamWriter].
	StreamWriter = writer.StreamWriter
	// Writer is a buffered, synchronous wrapper around a StreamWriter. Re-exported from
	// [writer.Writer].
	Writer = writer.Writer
	// PickedClocks maps each stored channel of a writer to the clock that storage
	// picked for its group. Re-exported from [writer.PickedClocks].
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
	// LateOutcomeOld is for samples that are not streamed, since they are older than a
	// command of another subject. Re-exported from [writer.LateOutcomeOld].
	LateOutcomeOld = writer.LateOutcomeOld
	// ModeStreamOnly streams written frames and does not persist them. Re-exported
	// from [writer.ModeStreamOnly].
	ModeStreamOnly = writer.ModeStreamOnly
	// AlwaysIndexPersistOnAutoCommit syncs every auto commit. Re-exported from
	// [writer.AlwaysIndexPersistOnAutoCommit].
	AlwaysIndexPersistOnAutoCommit = writer.AlwaysIndexPersistOnAutoCommit
	// CommandEndDomain represents a call to Writer.EndDomain. A writer of this service
	// refuses a key that is no clock of the writer, and no keys at all, with a
	// validation error. Re-exported from [writer.CommandEndDomain].
	CommandEndDomain = writer.CommandEndDomain
)

// ErrClosed is returned when a method is called on a Writer after it has been closed,
// or when its pipeline exits before it answers. Re-exported from [writer.ErrClosed].
var ErrClosed = writer.ErrClosed
