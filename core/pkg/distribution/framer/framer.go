// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package framer reads, writes, and streams telemetry frames in the distribution layer.
// The service layer and the API use it to move channel data in and out of storage.
package framer

import (
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/units"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
)

type (
	Frame = frame.Frame

	MixedUnitsError = units.MixedError
	UnitReader      = units.Reader
	UnitSelection   = units.Selection

	Iterator                = iterator.Iterator
	StreamIterator          = iterator.StreamIterator
	IteratorConfig          = iterator.Config
	IteratorPipeline        = iterator.Pipeline
	IteratorRequest         = iterator.Request
	IteratorResponse        = iterator.Response
	IteratorResponseVariant = iterator.ResponseVariant

	Streamer          = relay.Streamer
	StreamerConfig    = relay.StreamerConfig
	StreamerRequest   = relay.Request
	StreamerResponse  = relay.Response
	StreamerKeyUpdate = relay.KeyUpdate

	Writer         = writer.Writer
	StreamWriter   = writer.StreamWriter
	WriterConfig   = writer.Config
	WriterRequest  = writer.Request
	WriterResponse = writer.Response
	WriterCommand  = writer.Command
	WriterMode     = writer.Mode
)

// ErrIteratorClosed is returned by Iterator.Error once the iterator is closed.
var ErrIteratorClosed = iterator.ErrClosed

const (
	IteratorAutoSpan = iterator.AutoSpan

	IteratorCommandNext      = iterator.CommandNext
	IteratorCommandPrev      = iterator.CommandPrev
	IteratorCommandSeekFirst = iterator.CommandSeekFirst
	IteratorCommandSeekLast  = iterator.CommandSeekLast
	IteratorCommandSeekLE    = iterator.CommandSeekLE
	IteratorCommandSeekGE    = iterator.CommandSeekGE
	IteratorCommandValid     = iterator.CommandValid
	IteratorCommandError     = iterator.CommandError
	IteratorCommandSetBounds = iterator.CommandSetBounds

	IteratorResponseVariantAck  = iterator.ResponseVariantAck
	IteratorResponseVariantData = iterator.ResponseVariantData

	WriterCommandOpen         = writer.CommandOpen
	WriterCommandWrite        = writer.CommandWrite
	WriterCommandCommit       = writer.CommandCommit
	WriterCommandSetAuthority = writer.CommandSetAuthority
)
