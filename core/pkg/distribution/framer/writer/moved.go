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
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

// MovedSamples counts the samples of a channel that the Core stored later than their
// stamps. A writer that takes a channel over from another writer, and whose clock is
// behind the last sample of that writer, gets each sample stored at the next free
// nanosecond after it, until its stamps pass that sample. A sample that arrives long
// after its stamp does not move.
type MovedSamples struct {
	// Key is the key of the channel.
	Key channel.Key
	// Count is the number of moved samples.
	Count uint64
	// Largest is the largest move of one of them.
	Largest telem.TimeSpan
}

// maxBehind is the longest time from the stamp of a sample to its arrival at which the
// sample still counts as one of a clock that is behind. A clock with a wrong daylight
// saving setting is one hour off. An older sample is history, such as that of a script
// that waited for the channel, and keeps its stamp.
const maxBehind = 90 * telem.Minute

// movable reports whether samples from first on, which arrive now, may move past the
// last sample of the writer that had the channels before.
func (s *Service) movable(first telem.TimeStamp) bool {
	return first.AfterEq(telem.NewTimeStamp(s.cfg.Clock.Now()).Add(-maxBehind))
}

// addMoved adds each count of more to the count of its channel in moved.
func addMoved(moved, more []MovedSamples) []MovedSamples {
	at := make(map[channel.Key]int, len(moved)+len(more))
	for i, m := range moved {
		at[m.Key] = i
	}
	for _, m := range more {
		i, ok := at[m.Key]
		if !ok {
			at[m.Key], moved = len(moved), append(moved, m)
			continue
		}
		moved[i].Count += m.Count
		moved[i].Largest = max(moved[i].Largest, m.Largest)
	}
	return moved
}

// moveLog logs the start and the end of each stretch in which Cesium moves the samples
// of a session.
type moveLog struct {
	ins alamos.Instrumentation
	// subject is the name of the control subject of the session.
	subject string
	// total holds the samples that moved since the last start.
	total []MovedSamples
}

func (l *moveLog) add(moved []MovedSamples) {
	if len(moved) == 0 {
		return
	}
	if len(l.total) == 0 {
		l.log(
			"a writer behind the clock of the last writer stores samples later",
			moved,
		)
	}
	l.total = addMoved(l.total, moved)
}

func (l *moveLog) end() {
	if len(l.total) == 0 {
		return
	}
	l.log("a writer stopped storing samples later than their stamps", l.total)
	l.total = nil
}

func (l *moveLog) log(msg string, moved []MovedSamples) {
	for _, m := range moved {
		l.ins.L.Warn(
			msg,
			zap.String("subject", l.subject),
			zap.Uint32("channel", uint32(m.Key)),
			zap.Uint64("samples", m.Count),
			zap.Stringer("largest_move", m.Largest),
		)
	}
}

// readMoved takes the samples that the commits of the Cesium writers moved, for the
// next reply to a commit and for the log.
func (s *session) readMoved() {
	moving := false
	read := func(w *cesium.Writer) {
		taken, more := w.TakeMoved()
		moving = moving || more
		if len(taken) == 0 {
			return
		}
		moved := make([]MovedSamples, len(taken))
		for i, m := range taken {
			moved[i] = MovedSamples{
				Key:     channel.Key(m.Key),
				Count:   m.Count,
				Largest: m.Largest,
			}
		}
		s.moved = addMoved(s.moved, moved)
		s.moves.add(moved)
	}
	if s.w != nil {
		read(s.w)
	}
	for _, c := range s.ws {
		if c.own != nil {
			read(c.own)
		}
	}
	if !moving {
		s.moves.end()
	}
}
