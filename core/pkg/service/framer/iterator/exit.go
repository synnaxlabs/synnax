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

	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer/calculation/calculator"
	"github.com/synnaxlabs/synnax/pkg/service/framer/internal/split"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/telem"
)

// paced is a response of a pacer. The series of a calculation on a clock of its own
// follow each other there, so that no step takes them one by one before the last.
type paced struct {
	Response
	// alignments holds the alignments of each raw series of the frame, or nil for a
	// series that has its own. It is nil when every series does.
	alignments []telem.Alignments
	// visits holds the visits of each raw series that has alignments.
	visits [][]calculator.Visit
	// hidden holds the clocks of the series that the read takes with no time. The last
	// segment that needs the times of samples leaves them out.
	hidden channel.Keys
}

// newExit returns the segment that gives each series of a pacer its alignments, or
// contiguous ones for a read that takes them.
func newExit(contiguous bool) confluence.Segment[paced, Response] {
	e := &confluence.LinearTransform[paced, Response]{}
	e.Transform = func(_ context.Context, in paced) (Response, bool, error) {
		if contiguous {
			in.alignments = split.Contiguous(in.Frame, in.alignments)
		}
		in.Frame = split.Apart(in.Frame, in.alignments).ExcludeKeys(in.hidden)
		return in.Response, true, nil
	}
	return e
}
