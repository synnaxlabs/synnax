// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"runtime"
	"runtime/metrics"
	"strconv"
	"strings"
)

// goroutineInfo is one goroutine of a stack dump.
type goroutineInfo struct {
	id uint64
	// creator is the ID of the goroutine that started this one, or 0 when the dump does
	// not name one.
	creator uint64
	state   string
	top     string
}

const (
	minStackDumpSize       = 64 * 1024
	stackBytesPerGoroutine = 2 * 1024
)

// stackDumper dumps the stacks of all goroutines into a buffer that it keeps across
// dumps, so that a poll loop stops the world once per poll.
type stackDumper struct{ buf []byte }

// goroutines returns every goroutine of the process, from one dump that stops the
// world, so the states are consistent with each other.
func (d *stackDumper) goroutines() []goroutineInfo {
	return parseStacks(string(d.dump()))
}

// dump returns the stacks of every goroutine of the process, from one dump that stops
// the world. The result is valid until the next dump.
func (d *stackDumper) dump() []byte {
	if len(d.buf) == 0 {
		d.buf = make(
			[]byte,
			max(minStackDumpSize, runtime.NumGoroutine()*stackBytesPerGoroutine),
		)
	}
	for {
		if n := runtime.Stack(d.buf, true); n < len(d.buf) {
			return d.buf[:n]
		}
		d.buf = make([]byte, 2*len(d.buf))
	}
}

// currentGoroutineID returns the ID of the calling goroutine.
func currentGoroutineID() uint64 {
	var buf [64]byte
	gs := parseStacks(string(buf[:runtime.Stack(buf[:], false)]))
	return gs[0].id
}

// parseStacks parses a dump of runtime.Stack. A dump of one goroutine can be cut short,
// so parseStacks needs only the header line of each goroutine.
func parseStacks(dump string) []goroutineInfo {
	gs := make([]goroutineInfo, 0, strings.Count(dump, "\n\ngoroutine ")+1)
	for block := range strings.SplitSeq(dump, "\n\n") {
		header, body, _ := strings.Cut(block, "\n")
		g, ok := parseHeader(header)
		if !ok {
			continue
		}
		top, _, _ := strings.Cut(body, "\n")
		if i := strings.LastIndexByte(top, '('); i > 0 {
			top = top[:i]
		}
		g.top = top
		g.creator = creatorID(body)
		gs = append(gs, g)
	}
	return gs
}

// parseHeader parses a line such as "goroutine 7 [chan receive, 2 minutes]:".
func parseHeader(header string) (goroutineInfo, bool) {
	rest, ok := strings.CutPrefix(header, "goroutine ")
	if !ok {
		return goroutineInfo{}, false
	}
	idText, rest, _ := strings.Cut(rest, " ")
	id, err := strconv.ParseUint(idText, 10, 64)
	if err != nil {
		return goroutineInfo{}, false
	}
	_, state, _ := strings.Cut(rest, "[")
	state, _, _ = strings.Cut(state, "]")
	return goroutineInfo{id: id, state: state}, true
}

// creatorID returns the ID of the goroutine that started the goroutine with the given
// backtrace, from its "created by ... in goroutine N" line, or 0 when it has none.
func creatorID(backtrace string) uint64 {
	const createdBy, in = "created by ", " in goroutine "
	start := strings.LastIndex(backtrace, createdBy)
	if start < 0 {
		return 0
	}
	line, _, _ := strings.Cut(backtrace[start:], "\n")
	_, id, found := strings.Cut(line, in)
	if !found {
		return 0
	}
	n, err := strconv.ParseUint(strings.TrimSpace(id), 10, 64)
	if err != nil {
		return 0
	}
	return n
}

const goroutinesCreatedMetric = "/sched/goroutines-created:goroutines"

// goroutinesCreated returns how many goroutines the process has started. It does not
// stop the world.
func goroutinesCreated() uint64 {
	sample := []metrics.Sample{{Name: goroutinesCreatedMetric}}
	metrics.Read(sample)
	return sample[0].Value.Uint64()
}
