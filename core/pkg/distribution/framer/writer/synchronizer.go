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

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/x/confluence"
)

// synchronizer merges the responses of the writer's storage and free branches into one
// response per request. It assumes that each request carries a sequence number
// incremented with every request. When the writer is not sync, a write response comes
// from one branch only, so it passes through alone. A branch can answer later requests
// before another branch answers an earlier one, so the synchronizer keeps a cycle per
// request until each branch answers it.
type synchronizer struct {
	confluence.LinearTransform[Response, Response]
	alamos.Instrumentation
	cycles      map[int]cycle
	branchCount int
	sync        bool
}

type cycle struct {
	res     Response
	counter int
}

func newSynchronizer(
	branchCount int,
	sync bool,
	ins alamos.Instrumentation,
) confluence.Segment[Response, Response] {
	s := &synchronizer{
		branchCount: branchCount,
		sync:        sync,
		cycles:      make(map[int]cycle),
	}
	s.Instrumentation = ins
	s.Transform = s.merge
	return s
}

func (s *synchronizer) merge(_ context.Context, res Response) (Response, bool, error) {
	if res.SeqNum == 0 {
		s.L.DPanic("received response with zero sequence number")
		return res, false, nil
	}
	if !s.sync && res.Command == CommandWrite {
		return res, true, nil
	}
	c, ok := s.cycles[res.SeqNum]
	if !ok {
		c.res = res
	} else {
		c.res.Late = append(c.res.Late, res.Late...)
	}
	c.counter++
	if !res.Authorized {
		c.res.Authorized = false
	}
	if res.Command == CommandCommit && res.End > c.res.End {
		c.res.End = res.End
	}
	if c.res.Err == nil {
		c.res.Err = res.Err
	}
	// Only the branch that stores samples moves any.
	if res.Moved != nil {
		c.res.Moved = res.Moved
	}
	// A commit that fails on one branch has no end, even if the other applied it.
	if c.res.Err != nil {
		c.res.End = 0
	}
	if c.counter < s.branchCount {
		s.cycles[res.SeqNum] = c
		return Response{}, false, nil
	}
	delete(s.cycles, res.SeqNum)
	return c.res, true, nil
}
