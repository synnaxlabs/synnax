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
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/telem"
)

// lateSamples counts the samples that the writer of a task did not stream for their
// time.
type lateSamples struct {
	// leftOut counts those that are not stored, and old those that are.
	leftOut, old *lateCounts
	// changed holds a signal while a change of the counts waits for the reader.
	changed chan struct{}
}

func newLateSamples(names map[channel.Key]string) *lateSamples {
	return &lateSamples{
		leftOut: newLateCounts(names),
		old:     newLateCounts(names),
		changed: make(chan struct{}, 1),
	}
}

// add counts the samples of writes.
func (l *lateSamples) add(writes []framer.WriterLate) {
	if len(writes) == 0 {
		return
	}
	for _, w := range writes {
		if w.Outcome == framer.WriterLateOutcomeOld {
			l.old.add(w)
		} else {
			l.leftOut.add(w)
		}
	}
	select {
	case l.changed <- struct{}{}:
	default:
	}
}

// lateCounts counts the late samples of each channel with one outcome. Safe for
// concurrent use.
type lateCounts struct {
	// names holds the name of each channel of the task.
	names map[channel.Key]string
	mu    sync.Mutex
	// samples holds the number of late samples of each channel since the start.
	samples map[channel.Key]int64
	// newest is the last write that had late samples.
	newest framer.WriterLate
}

func newLateCounts(names map[channel.Key]string) *lateCounts {
	return &lateCounts{names: names, samples: make(map[channel.Key]int64)}
}

func (l *lateCounts) add(w framer.WriterLate) {
	l.mu.Lock()
	keys := w.Keys
	if len(keys) == 0 {
		keys = channel.Keys{w.Clock}
	}
	for _, key := range keys {
		l.samples[key] += w.Samples
	}
	l.newest = w
	l.mu.Unlock()
}

// read returns the names of the channels with late samples since the start, each with
// its count, and the last write that had some. counts is empty when no write had any.
func (l *lateCounts) read() (counts string, newest framer.WriterLate) {
	l.mu.Lock()
	defer l.mu.Unlock()
	late := make([]string, 0, len(l.samples))
	for _, key := range slices.Sorted(maps.Keys(l.samples)) {
		late = append(late, fmt.Sprintf("%s (%d)", l.names[key], l.samples[key]))
	}
	return strings.Join(late, ", "), l.newest
}

// warning returns the warning for the samples since the start. One status holds both
// outcomes, so that neither hides the other. The old commands come first, since
// hardware can have acted on them.
func (l *lateSamples) warning() (message, description string) {
	var parts []string
	if old := l.describeOld(); old != "" {
		message = "Old commands stored, not sent on"
		parts = append(parts, old)
	}
	if leftOut := l.describeLeftOut(); leftOut != "" {
		message = cmp.Or(message, "Core left out samples")
		parts = append(parts, leftOut)
	}
	return message, strings.Join(append(parts, "The automation still runs."), " ")
}

// describeLeftOut describes the samples that the Core did not store. It returns an
// empty string when there are none.
func (l *lateSamples) describeLeftOut() string {
	counts, newest := l.leftOut.read()
	if counts == "" {
		return ""
	}
	return fmt.Sprintf(
		"The Core left out samples of these channels since the start: %s. A sample must "+
			"have a later time than the one stored before it. The last one left out has "+
			"the time %s, and the stored one %s.",
		counts,
		newest.Stamp,
		newest.Last,
	)
}

// describeOld describes the commands that the Core stored and did not send. It returns
// an empty string when there are none.
func (l *lateSamples) describeOld() string {
	counts, newest := l.old.read()
	if counts == "" {
		return ""
	}
	return fmt.Sprintf(
		"The Core stored old commands to these channels since the start, but did not "+
			"send them on: %s. Each one was more than 1 s older than a command from "+
			"another source. The last one has the time %s on the clock `%s`, %s before "+
			"the other command (%s). If it was not old, that clock is behind: check the "+
			"clocks of the Driver and its devices. Hardware on the same Driver as the "+
			"automation can have acted on them already.",
		counts,
		newest.Stamp,
		l.old.names[newest.Clock],
		telem.TimeSpan(newest.Last-newest.Stamp),
		newest.Last,
	)
}
