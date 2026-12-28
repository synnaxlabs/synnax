// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package iterator reads historical telemetry for clients, with calculated and
// downsampled channels.
package iterator

import (
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/x/confluence"
)

type (
	ResponseVariant = framer.IteratorResponseVariant
	StreamIterator  = framer.StreamIterator
	Request         = framer.IteratorRequest
	Response        = framer.IteratorResponse
)

const (
	AutoSpan            = framer.IteratorAutoSpan
	CommandSeekFirst    = framer.IteratorCommandSeekFirst
	CommandSeekLast     = framer.IteratorCommandSeekLast
	CommandSeekLE       = framer.IteratorCommandSeekLE
	CommandSeekGE       = framer.IteratorCommandSeekGE
	CommandNext         = framer.IteratorCommandNext
	CommandPrev         = framer.IteratorCommandPrev
	CommandSetBounds    = framer.IteratorCommandSetBounds
	ResponseVariantAck  = framer.IteratorResponseVariantAck
	ResponseVariantData = framer.IteratorResponseVariantData
	CommandError        = framer.IteratorCommandError
	CommandValid        = framer.IteratorCommandValid
)

type responseSegment = confluence.Segment[Response, Response]

// ErrClosed is returned by Error when the Iterator has been closed.
var ErrClosed = framer.ErrIteratorClosed

// Iterator reads stored and calculated channels.
type Iterator struct {
	*framer.Iterator
	// calcs runs the calculations of the read. It is nil when the read has none.
	calcs *pacer
}
