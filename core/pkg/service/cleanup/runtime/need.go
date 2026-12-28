// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package runtime

import (
	"fmt"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/telem"
)

// Need is stored data that a part of the Core has not read yet. A pass leaves it in
// place unless the disk is full.
type Need struct {
	// By names what needs the data, such as a task, for a person.
	By string
	// Channel is the channel of the data.
	Channel channel.Key
	// TimeRange holds the samples that By still reads.
	TimeRange telem.TimeRange
}

// batch is a set of channels that lose the same times.
type batch struct {
	channels channel.Keys
	deletes  []telem.TimeRange
	// waitsFor names what needs the time that deletes leaves out.
	waitsFor []string
}

// split groups keys by what they lose when each one loses deletes but not the time that
// needs still holds of it.
func split(keys channel.Keys, deletes []telem.TimeRange, needs []Need) []batch {
	of := make(map[channel.Key][]Need)
	for _, n := range needs {
		if slices.ContainsFunc(deletes, n.TimeRange.OverlapsWith) {
			of[n.Channel] = append(of[n.Channel], n)
		}
	}
	batches := []batch{{deletes: deletes}}
	byTimes := make(map[string]int)
	for _, k := range keys {
		held := of[k]
		if len(held) == 0 {
			batches[0].channels = append(batches[0].channels, k)
			continue
		}
		left := telem.SubtractTimeRanges(
			deletes,
			lo.Map(held, func(n Need, _ int) telem.TimeRange { return n.TimeRange }),
		)
		times := fmt.Sprintf("%d", left)
		i, ok := byTimes[times]
		if !ok {
			i = len(batches)
			byTimes[times] = i
			batches = append(batches, batch{deletes: left})
		}
		b := &batches[i]
		b.channels = append(b.channels, k)
		for _, n := range held {
			if !slices.Contains(b.waitsFor, n.By) {
				b.waitsFor = append(b.waitsFor, n.By)
			}
		}
	}
	return batches
}
