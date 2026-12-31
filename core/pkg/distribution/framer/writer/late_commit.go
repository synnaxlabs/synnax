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

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/telem"
)

// lateCommitAge is how old the first sample of a commit must be for the commit to be
// late. A reader does not trust that it read a younger sample.
const lateCommitAge = telem.Second

// LateCommit names the samples of a channel that a writer without EnableAutoCommit
// committed more than lateCommitAge after the first of them. Reads missed them until
// then.
type LateCommit struct {
	// Key is the channel, or the clock, of the samples.
	Key channel.Key
	// TimeRange holds every sample of the commit.
	TimeRange telem.TimeRange
}

// OnLateCommit calls handler with each LateCommit, once reads see its samples. The
// commit waits for handler, so handler must not block.
func (s *Service) OnLateCommit(
	handler func(context.Context, LateCommit),
) observe.Disconnect {
	return s.lateCommits.OnChange(handler)
}

// union returns the range that holds a and b, either of which can be zero for no range.
func union(a, b telem.TimeRange) telem.TimeRange {
	switch {
	case a.IsZero():
		return b
	case b.IsZero():
		return a
	default:
		return a.Union(b)
	}
}

// addUncommitted extends the uncommitted range of c by fr, which a Cesium call of c
// stored without a commit.
func (c *clockWriter) addUncommitted(fr cesium.Frame) {
	for _, series := range fr.Entries() {
		if series.TimeRange.IsZero() {
			continue
		}
		c.uncommitted = union(c.uncommitted, series.TimeRange)
		// The channels of a group share the times of a write.
		return
	}
}

// reportCommit reports each late commit among the keys of c, after a commit made them
// visible except those that skip reports. A skipped key keeps its range for the commit
// that makes it visible. The caller holds no lock of the entry of c.
func (s *session) reportCommit(
	ctx context.Context,
	c *clockWriter,
	skip func(cesium.ChannelKey) bool,
) {
	if c.uncommitted.IsZero() && len(c.withheld) == 0 {
		return
	}
	trusted := telem.NewTimeStamp(s.svc.cfg.Clock.Now()).Add(-lateCommitAge)
	report := func(key cesium.ChannelKey) {
		tr := c.uncommitted
		if held, ok := c.withheld[key]; ok {
			tr = union(held, tr)
		}
		if tr.IsZero() {
			return
		}
		if skip(key) {
			if c.withheld == nil {
				c.withheld = make(map[cesium.ChannelKey]telem.TimeRange)
			}
			c.withheld[key] = tr
			return
		}
		delete(c.withheld, key)
		if tr.Start.Before(trusted) {
			s.svc.lateCommits.Notify(ctx, LateCommit{
				Key:       channel.Key(key),
				TimeRange: tr,
			})
		}
	}
	for _, key := range c.member.keys {
		report(key)
	}
	report(c.clock)
	c.uncommitted = telem.TimeRange{}
}
