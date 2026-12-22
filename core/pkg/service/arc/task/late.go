// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package task

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
)

// lateSamples counts the samples that the writer of a task left out for their time.
// Safe for concurrent use.
type lateSamples struct {
	// names holds the name of each channel of the task.
	names map[channel.Key]string
	mu    sync.Mutex
	// samples holds the number of samples that each channel lost since the start.
	samples map[channel.Key]int64
	// newest is the last write that left samples out.
	newest framer.WriterLate
	// changed holds a signal while a change of samples waits for the reader.
	changed chan struct{}
}

func newLateSamples(names map[channel.Key]string) *lateSamples {
	return &lateSamples{
		names:   names,
		samples: make(map[channel.Key]int64),
		changed: make(chan struct{}, 1),
	}
}

// add counts the samples of writes.
func (l *lateSamples) add(writes []framer.WriterLate) {
	if len(writes) == 0 {
		return
	}
	l.mu.Lock()
	for _, w := range writes {
		keys := w.Keys
		if len(keys) == 0 {
			keys = channel.Keys{w.Clock}
		}
		for _, key := range keys {
			l.samples[key] += w.Samples
		}
		l.newest = w
	}
	l.mu.Unlock()
	select {
	case l.changed <- struct{}{}:
	default:
	}
}

// description names each channel that lost samples since the start and how many, and
// the
// times of the last loss.
func (l *lateSamples) description() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	lost := make([]string, 0, len(l.samples))
	for _, key := range slices.Sorted(maps.Keys(l.samples)) {
		lost = append(lost, fmt.Sprintf("%s (%d)", l.names[key], l.samples[key]))
	}
	return fmt.Sprintf(
		"The Core left out samples of these channels since the start: %s. A sample must "+
			"have a later time than the one stored before it. The last one left out has "+
			"the time %s, and the stored one %s. The automation still runs.",
		strings.Join(lost, ", "),
		l.newest.Stamp,
		l.newest.Last,
	)
}
