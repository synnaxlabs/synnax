// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium

import (
	"github.com/synnaxlabs/cesium/internal/write"
)

// Writer writes frames to a DB. See write.Writer.
type Writer = write.Writer

// WriterConfig configures a Writer.
type WriterConfig = write.WriterConfig

// Group is one group of a Writer.
type Group = write.Group

// ErrWriterClosed is the error of a call on a closed Writer.
var ErrWriterClosed = write.ErrWriterClosed

// ErrNoSampleAtStart is the error of an open with a Group.TimeOf that holds no stored
// sample at the start.
var ErrNoSampleAtStart = write.ErrNoSampleAtStart
