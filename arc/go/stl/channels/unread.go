// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channels

import (
	"slices"

	"github.com/synnaxlabs/x/telem"
)

// The limits on the series that wait for slow functions. The newest series of a channel
// always stays.
const (
	// maxUnread is the most series of one channel that wait.
	maxUnread = 1024
	// maxUnreadBytes is the most bytes of the series of a program that wait.
	maxUnreadBytes = 16 << 20
)

// unread holds the newest series of a channel, from the first one that a reader has not
// taken.
type unread struct {
	series []telem.Series
	// end is the ingest number after the last one of series.
	end   uint64
	bytes int
	// readers holds the position of each function node that read the channel.
	readers map[string]*reader
	// overflowed is true once skipUnread recorded a Skip of the channel.
	overflowed bool
}

// first returns the ingest number of the first one of series.
func (u *unread) first() uint64 { return u.end - uint64(len(u.series)) }

// reader is the position of a function node in a channel.
type reader struct {
	// next is the ingest number after the last series that the node took.
	next uint64
	// run is the last run that read the channel, and given what it got. given is empty
	// after the cycle of the run.
	run   uint64
	given telem.Series
}

// runs tells the runs of function nodes apart.
type runs struct {
	// node is the key of the node that runs.
	node string
	// count counts the runs, and is the number of the current one.
	count uint64
	// readers holds each reader that got samples since the last ClearReads.
	readers []*reader
	// bytes is the sum of the bytes of each unread.
	bytes int
	// channels holds the key of each channel with an unread.
	channels []uint32
}

// release drops the samples that the readers got.
func (r *runs) release() {
	if len(r.readers) == 0 {
		return
	}
	for _, reader := range r.readers {
		reader.given = telem.Series{}
	}
	clear(r.readers)
	r.readers = r.readers[:0]
}

// SetNode sets the function node whose runs follow. Call it before StartRun.
func (ps *ProgramState) SetNode(key string) { ps.runs.node = key }

// StartRun starts a run of the function node that SetNode named. Each readNew of one
// run gives the same samples.
func (ps *ProgramState) StartRun() { ps.runs.count++ }

// ClearNode forgets what the function node with key read, and keeps no more samples for
// it. Its next run that reads a channel counts as its first one.
func (ps *ProgramState) ClearNode(key string) {
	ps.runs.channels = slices.DeleteFunc(ps.runs.channels, func(channel uint32) bool {
		b := ps.reads[channel]
		delete(b.unread.readers, key)
		if len(b.unread.readers) > 0 {
			ps.dropTaken(b.unread)
			return false
		}
		ps.runs.bytes -= b.unread.bytes
		b.unread = nil
		return true
	})
}

// readNew returns the samples of a channel that came since the last run of the current
// function node that read the channel, in order and as samples of dt. The first run
// gets those that came since the last ClearReads. The series is empty when there are
// none. The caller must not change its data. readNew fails when a sample does not
// convert to dt.
func (ps *ProgramState) readNew(key uint32, dt telem.DataType) (telem.Series, error) {
	b := ps.reads[key]
	if b == nil {
		b = &buffer{}
		ps.reads[key] = b
	}
	if b.unread == nil {
		b.unread = &unread{end: b.ingested, readers: make(map[string]*reader)}
		ps.runs.channels = append(ps.runs.channels, key)
	}
	r := b.unread.readers[ps.runs.node]
	var series []telem.Series
	switch {
	case r == nil:
		r = &reader{}
		b.unread.readers[ps.runs.node] = r
		series = b.Series[len(b.Series)-min(int(b.added), len(b.Series)):]
	case r.run == ps.runs.count:
		return telem.Convert(r.given, dt)
	default:
		first := b.unread.first()
		series = b.unread.series[max(r.next, first)-first:]
	}
	given, err := joined(series, dt)
	r.run, r.next, r.given = ps.runs.count, b.ingested, given
	ps.runs.readers = append(ps.runs.readers, r)
	ps.dropTaken(b.unread)
	return given, err
}

// keepUnread adds ser, the newest series of the channel with key, to those that wait
// for the readers of b. Past a limit it skips the oldest ones. The bytes of a program
// count for the channel that holds the most, so a slow reader of one channel costs no
// other channel its samples.
func (ps *ProgramState) keepUnread(key uint32, b *buffer, ser telem.Series) {
	u := b.unread
	u.series, u.end = append(u.series, ser), b.ingested
	u.bytes += len(ser.Data)
	ps.runs.bytes += len(ser.Data)
	if len(u.series) > maxUnread {
		ps.skipUnread(key, u, len(u.series)-maxUnread)
	}
	for ps.runs.bytes > maxUnreadBytes {
		most, u := ps.mostUnread()
		if u == nil {
			return
		}
		n, bytes := 0, ps.runs.bytes
		for ; n < len(u.series)-1 && bytes > maxUnreadBytes; n++ {
			bytes -= len(u.series[n].Data)
		}
		ps.skipUnread(most, u, n)
	}
}

// mostUnread returns the channel whose waiting series hold the most bytes, of those
// with more than one, or nil when there is none.
func (ps *ProgramState) mostUnread() (uint32, *unread) {
	var (
		key  uint32
		most *unread
	)
	for _, k := range ps.runs.channels {
		u := ps.reads[k].unread
		if len(u.series) > 1 && (most == nil || u.bytes > most.bytes) {
			key, most = k, u
		}
	}
	return key, most
}

// skipUnread drops the first n series of u, which wait for the channel with key, and
// records a Skip the first time.
func (ps *ProgramState) skipUnread(key uint32, u *unread, n int) {
	ps.dropUnread(u, n)
	if u.overflowed {
		return
	}
	u.overflowed = true
	ps.skips = append(
		ps.skips, Skip{Key: key, Name: ps.digests[key].Name, Unread: true},
	)
}

// dropTaken drops the series that every reader of u took.
func (ps *ProgramState) dropTaken(u *unread) {
	next := u.end
	for _, r := range u.readers {
		next = min(next, r.next)
	}
	if first := u.first(); next > first {
		ps.dropUnread(u, int(next-first))
	}
}

// dropUnread drops the first n series of u.
func (ps *ProgramState) dropUnread(u *unread, n int) {
	for _, ser := range u.series[:n] {
		u.bytes -= len(ser.Data)
		ps.runs.bytes -= len(ser.Data)
	}
	u.series = slices.Delete(u.series, 0, n)
}

// joined returns the samples of series as one series of dt. It shares the data of a
// lone series of dt.
func joined(series []telem.Series, dt telem.DataType) (telem.Series, error) {
	if len(series) == 1 && series[0].DataType == dt {
		return telem.Series{DataType: dt, Data: series[0].Data}, nil
	}
	size := 0
	for _, ser := range series {
		size += len(ser.Data)
	}
	out := telem.Series{DataType: dt, Data: make([]byte, 0, size)}
	for _, ser := range series {
		converted, err := telem.Convert(ser, dt)
		if err != nil {
			return telem.Series{}, err
		}
		out.Data = append(out.Data, converted.Data...)
	}
	return out, nil
}
