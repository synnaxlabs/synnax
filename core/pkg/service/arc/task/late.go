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

// lateOutcomes are the outcomes in the order of the warning. Commands that did not act
// come first.
var lateOutcomes = [...]framer.WriterLateOutcome{
	framer.WriterLateOutcomeOld,
	framer.WriterLateOutcomeLeftOut,
	framer.WriterLateOutcomeDataOnClock,
	framer.WriterLateOutcomeFutureStored,
	framer.WriterLateOutcomeNotCommand,
}

// lateSamples counts the samples that the writer of a task did not both store and
// stream for their time.
type lateSamples struct {
	// counts holds the samples with each outcome, at the index of its value.
	counts [len(lateOutcomes)]*lateCounts
	// changed holds a signal while a change of the counts waits for the reader.
	changed chan struct{}
}

func newLateSamples(names map[channel.Key]string) *lateSamples {
	l := &lateSamples{changed: make(chan struct{}, 1)}
	for i := range l.counts {
		l.counts[i] = newLateCounts(names)
	}
	return l
}

// add counts the samples of writes.
func (l *lateSamples) add(writes []framer.WriterLate) {
	if len(writes) == 0 {
		return
	}
	for _, w := range writes {
		l.counts[w.Outcome].add(w)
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

// warning returns the warning for the samples since the start. One status holds every
// outcome, so that none hides another.
func (l *lateSamples) warning() (message, description string) {
	var parts []string
	for _, outcome := range lateOutcomes {
		c := l.counts[outcome]
		counts, newest := c.read()
		if counts == "" {
			continue
		}
		title, part := c.describe(outcome, counts, newest)
		message = cmp.Or(message, title)
		parts = append(parts, part)
	}
	return message, strings.Join(append(parts, "The automation still runs."), " ")
}

// describe returns the message and the description of the warning for counts samples
// with outcome, of which newest is the last write.
func (l *lateCounts) describe(
	outcome framer.WriterLateOutcome,
	counts string,
	newest framer.WriterLate,
) (message, description string) {
	var cause string
	switch outcome {
	case framer.WriterLateOutcomeOld:
		return "Old commands stored, not sent on", fmt.Sprintf(
			"The Core stored old commands to these channels since the start, but did not "+
				"send them on: %s. Each one was more than 1 s older than a command from "+
				"another source. The last one has the time %s on the clock `%s`, %s "+
				"before the other command (%s). If it was not old, that clock is behind: "+
				"check the clocks of the Driver and its devices. Hardware on the same "+
				"Driver as the automation can have acted on them already.",
			counts,
			newest.Stamp,
			l.names[newest.Clock],
			telem.TimeSpan(newest.Last-newest.Stamp),
			newest.Last,
		)
	case framer.WriterLateOutcomeDataOnClock:
		cause = "Their index also times data, and Synnax never changes the time of data. " +
			"Give each command channel an index of its own."
	case framer.WriterLateOutcomeFutureStored:
		cause = fmt.Sprintf(
			"A sample from the future (%s) is stored on the channel already. Check the "+
				"clocks of the Driver and its devices.",
			newest.Last,
		)
	case framer.WriterLateOutcomeNotCommand:
		cause = "The Core does not know this channel as a command, so it did not change " +
			"the time. To store late samples, command it from a schematic or a hardware " +
			"write task, then restart the automation."
	case framer.WriterLateOutcomeLeftOut:
		return "Core left out samples", fmt.Sprintf(
			"The Core left out samples of these channels since the start: %s. A sample "+
				"must have a later time than the one stored before it. The last one left "+
				"out has the time %s, and the stored one %s.",
			counts,
			newest.Stamp,
			newest.Last,
		)
	}
	return "Samples not in the history", fmt.Sprintf(
		"The Core sent these samples live, but they are not in the history: %s. %s",
		counts,
		cause,
	)
}
