// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"fmt"
	"slices"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/invariants"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// The channels of a skipDB: a clock, and data channels on it. As an argument of a step
// they are the channels that the call skips. In samples they are the channels to read.
const (
	skipClock cesium.ChannelKey = iota + 1
	skipSource
	skipA
	skipB
	// skipLast is the last key that the writers of a skipDB know.
	skipLast cesium.ChannelKey = 10
)

// skipDB is a DB with one writer of data channels. The sample of each channel at a
// stamp is the second of the stamp, so a sample at the wrong stamp shows.
type skipDB struct {
	*cesium.DB
	stop func()
	fs   xfs.FS
	w    *cesium.Writer
	// data holds the data channels that w writes.
	data []cesium.ChannelKey
	// ordered is true when w takes the stamps of the clock in order, so its frames hold
	// no stamps.
	ordered bool
	// stamped is true when another writer stored the clock, so w does not write it.
	stamped bool
}

// openSkipDB opens a DB on fs that closes after the spec.
func openSkipDB(ctx SpecContext, fs xfs.FS) *skipDB {
	GinkgoHelper()
	d := &skipDB{fs: fs}
	d.start(ctx)
	DeferCleanup(func(ctx SpecContext) {
		if d.w != nil {
			Expect(d.w.Close(ctx)).To(Succeed())
		}
		d.stop()
		Expect(d.Close(ctx)).To(Succeed())
	})
	return d
}

func (d *skipDB) start(ctx SpecContext) {
	GinkgoHelper()
	d.DB = openDBOnFS(ctx, d.fs)
	d.stop = StartRun(d.Run)
}

// reopen closes the writer and the DB, and opens the DB again.
func (d *skipDB) reopen(ctx SpecContext) {
	GinkgoHelper()
	Expect(d.w.Close(ctx)).To(Succeed())
	d.stop()
	Expect(d.Close(ctx)).To(Succeed())
	d.start(ctx)
}

// open opens a writer from the second start. It gives cfg the types of all channels.
func (d *skipDB) open(
	ctx SpecContext,
	start telem.TimeStamp,
	cfg cesium.WriterConfig,
) *cesium.Writer {
	GinkgoHelper()
	chs := []testutil.Channel{
		{Key: skipClock, IsIndex: true, DataType: telem.TimestampT},
	}
	for key := skipSource; key <= skipLast; key++ {
		chs = append(
			chs,
			testutil.Channel{Key: key, Index: skipClock, DataType: telem.Int64T},
		)
	}
	cfg.Types = testutil.Types(chs...)
	cfg.Start = start * telem.SecondTS
	return MustSucceed(d.OpenWriter(ctx, cfg))
}

// clocked opens the writer of d, from 10 s, on the clock and data.
func (d *skipDB) clocked(ctx SpecContext, data ...cesium.ChannelKey) {
	GinkgoHelper()
	d.data = data
	d.w = d.open(ctx, 10, cesium.WriterConfig{
		Channels: append([]cesium.ChannelKey{skipClock}, data...),
		Clock:    skipClock,
	})
}

// timed opens the writer of d, from 10 s, on data that a source times. Another writer
// has stored the source and the clock at seconds.
func (d *skipDB) timed(
	ctx SpecContext,
	seconds []telem.TimeStamp,
	data ...cesium.ChannelKey,
) {
	GinkgoHelper()
	d.stamp(ctx, d.openStamps(ctx), seconds)
	d.data = data
	d.w = d.open(ctx, 10, cesium.WriterConfig{
		Groups: []cesium.Group{{TimeOf: skipSource, Keys: data}},
	})
}

// inOrder opens the writer of d, from 10 s, on data whose samples take the stamps of
// the clock in order. Another writer stores the clock at seconds once both are open.
func (d *skipDB) inOrder(
	ctx SpecContext,
	seconds []telem.TimeStamp,
	data ...cesium.ChannelKey,
) {
	GinkgoHelper()
	stamps := d.openStamps(ctx)
	d.data, d.ordered = data, true
	d.w = d.open(ctx, 10, cesium.WriterConfig{Channels: data, Clock: skipClock})
	d.stamp(ctx, stamps, seconds)
}

// openStamps opens a writer of the clock and the source.
func (d *skipDB) openStamps(ctx SpecContext) *cesium.Writer {
	GinkgoHelper()
	d.stamped = true
	return d.open(ctx, 10, cesium.WriterConfig{
		Channels: []cesium.ChannelKey{skipClock, skipSource},
		Clock:    skipClock,
	})
}

// stamp stores the clock and the source at seconds with w, and closes w.
func (d *skipDB) stamp(ctx SpecContext, w *cesium.Writer, seconds []telem.TimeStamp) {
	GinkgoHelper()
	mustWrite(ctx, w, atSeconds(seconds, skipClock, skipSource))
	mustCommit(ctx, w)
	Expect(w.Close(ctx)).To(Succeed())
}

// atSeconds returns a frame of keys with one sample at each of seconds.
func atSeconds(seconds []telem.TimeStamp, keys ...cesium.ChannelKey) cesium.Frame {
	var (
		stamps = make([]telem.TimeStamp, len(seconds))
		values = make([]int64, len(seconds))
		series = make([]telem.Series, len(keys))
	)
	for i, s := range seconds {
		stamps[i], values[i] = s*telem.SecondTS, int64(s)
	}
	for i, key := range keys {
		if key == skipClock {
			series[i] = telem.NewSeries(stamps)
		} else {
			series[i] = telem.NewSeries(values)
		}
	}
	return telem.MultiFrame(keys, series)
}

// frame returns a frame of each data channel of the writer and, unless the writer
// takes the stamps in order, of the clock.
func (d *skipDB) frame(seconds ...telem.TimeStamp) cesium.Frame {
	if d.ordered {
		return atSeconds(seconds, d.data...)
	}
	return atSeconds(seconds, append([]cesium.ChannelKey{skipClock}, d.data...)...)
}

// stored returns the seconds of the samples of key, by series. Each series must start
// at its first sample and end right after its last one, and a read of one second must
// find its sample alone, or nothing.
func (d *skipDB) stored(ctx SpecContext, key cesium.ChannelKey) [][]int64 {
	GinkgoHelper()
	read := func(tr telem.TimeRange) []telem.Series {
		GinkgoHelper()
		return MustSucceed(d.Read(ctx, tr, key)).Get(key).Series
	}
	secondsOf := func(s telem.Series) []int64 {
		if key != skipClock {
			return s.Unmarshal[int64]()
		}
		var seconds []int64
		for _, stamp := range s.Unmarshal[telem.TimeStamp]() {
			seconds = append(seconds, int64(stamp/telem.SecondTS))
		}
		return seconds
	}
	var all [][]int64
	for _, s := range read(telem.TimeRangeMax) {
		seconds := secondsOf(s)
		first, last := seconds[0], seconds[len(seconds)-1]
		Expect(s.TimeRange).To(Equal(telem.TimeRange{
			Start: telem.TimeStamp(first) * telem.SecondTS,
			End:   telem.TimeStamp(last)*telem.SecondTS + 1,
		}), "the time range of the samples %v of channel %d", seconds, key)
		all = append(all, seconds)
	}
	samples := slices.Concat(all...)
	// Each spec stores its samples from 10 s to 22 s.
	for second := 10; second <= 22; second++ {
		var got, want []int64
		for _, s := range read(telem.NewRangeSeconds(second, second+1)) {
			got = append(got, secondsOf(s)...)
		}
		if slices.Contains(samples, int64(second)) {
			want = []int64{int64(second)}
		}
		Expect(got).To(Equal(want), "second %d of channel %d", second, key)
	}
	return all
}

var _ = Describe("Writer calls that skip a channel", func() {
	type (
		// step is one call of the writer of a skipDB, with what it must return.
		step  func(SpecContext, *skipDB)
		steps = []step
		at    = []telem.TimeStamp
		// samples holds the seconds of the samples of each channel, by series.
		samples = map[cesium.ChannelKey][][]int64
	)
	all := []cesium.ChannelKey{skipClock, skipA, skipB}
	// write writes a sample of each channel at each of seconds, and skips skip.
	write := func(seconds at, skip ...cesium.ChannelKey) step {
		return func(ctx SpecContext, d *skipDB) {
			GinkgoHelper()
			_, skipped := MustSucceed2(
				d.w.Write(ctx, d.frame(seconds...), skipping(skip...)),
			)
			Expect(skipped).To(Equal(len(skip) > 0), "a write at %v", seconds)
		}
	}
	commitTo := func(end telem.TimeStamp, held bool, skip []cesium.ChannelKey) step {
		return func(ctx SpecContext, d *skipDB) {
			GinkgoHelper()
			got, refused := MustSucceed2(d.w.Commit(ctx, skipping(skip...)))
			Expect(got).To(Equal(end), "the end of a commit that skips %v", skip)
			Expect(refused).To(Equal(held), "a commit that skips %v", skip)
		}
	}
	// commit commits through the sample at the second last. Skip holds samples of each
	// channel of skip back.
	commit := func(last telem.TimeStamp, skip ...cesium.ChannelKey) step {
		return commitTo(last*telem.SecondTS+1, len(skip) > 0, skip)
	}
	// commitFree is commit for channels of skip that have no samples to hold back.
	commitFree := func(last telem.TimeStamp, skip ...cesium.ChannelKey) step {
		return commitTo(last*telem.SecondTS+1, false, skip)
	}
	// commitNothing commits before the writer stored a sample, and stores none.
	commitNothing := func(skip ...cesium.ChannelKey) step {
		return commitTo(10*telem.SecondTS, len(skip) > 0, skip)
	}
	// endDomain ends the domain, or keeps it when skip names a channel.
	endDomain := func(skip ...cesium.ChannelKey) step {
		return func(ctx SpecContext, d *skipDB) {
			GinkgoHelper()
			Expect(d.w.EndDomain(ctx, skipping(skip...))).To(Equal(len(skip) > 0))
		}
	}
	has := func(key cesium.ChannelKey, want ...[]int64) step {
		return func(ctx SpecContext, d *skipDB) {
			GinkgoHelper()
			Expect(d.stored(ctx, key)).To(Equal(want), "channel %d", key)
		}
	}
	// play plays the steps of a spec, and reads what they stored before and after a
	// reopen.
	play := func(ctx SpecContext, d *skipDB, calls steps, want samples) {
		GinkgoHelper()
		for i, call := range calls {
			By(fmt.Sprintf("Step %d", i+1))
			call(ctx, d)
		}
		check := func() {
			GinkgoHelper()
			for key, series := range want {
				// The clock of another writer can hold more stamps than w used.
				if key != skipClock || !d.stamped {
					has(key, series...)(ctx, d)
				}
			}
		}
		check()
		d.reopen(ctx)
		check()
	}

	anyWriter := []TableEntry{
		Entry(
			"when each of two commits held one channel",
			steps{
				write(at{10, 11}),
				commit(11, skipB),
				write(at{12, 13}),
				commit(13, skipA),
				commit(13),
			},
			samples{
				skipClock: {{10, 11, 12, 13}},
				skipA:     {{10, 11, 12, 13}},
				skipB:     {{10, 11, 12, 13}},
			},
		),
		Entry(
			"when three commits held one channel",
			steps{
				write(at{10, 11}),
				commit(11, skipA),
				commit(11, skipA),
				commit(11, skipA),
				has(skipA),
				commit(11),
			},
			samples{skipClock: {{10, 11}}, skipA: {{10, 11}}, skipB: {{10, 11}}},
		),
		Entry(
			"when a write skipped one channel",
			steps{write(at{10, 11}), write(at{12}, skipB), commit(12)},
			samples{
				skipClock: {{10, 11, 12}},
				skipA:     {{10, 11, 12}},
				skipB:     {{10, 11}},
			},
		),
		Entry(
			"when a write skipped one channel and commits held it",
			steps{
				write(at{10}),
				commit(10),
				write(at{11}),
				write(at{12}, skipA),
				commit(12, skipA),
				has(skipA, []int64{10}),
				commit(12),
			},
			samples{
				skipClock: {{10, 11, 12}},
				skipA:     {{10, 11}},
				skipB:     {{10, 11, 12}},
			},
		),
		Entry(
			"when a commit held the first channel and the next write skipped it",
			steps{
				write(at{10, 11}),
				commit(11, skipA),
				write(at{12, 13}, skipA),
				commit(13),
				commit(13),
			},
			samples{
				skipClock: {{10, 11, 12, 13}},
				skipA:     {{10, 11}},
				skipB:     {{10, 11, 12, 13}},
			},
		),
		Entry(
			"when a commit held the last channel and the next write skipped it",
			steps{
				write(at{10, 11}),
				commit(11, skipB),
				write(at{12, 13}, skipB),
				commit(13),
				commit(13),
			},
			samples{
				skipClock: {{10, 11, 12, 13}},
				skipA:     {{10, 11, 12, 13}},
				skipB:     {{10, 11}},
			},
		),
		Entry(
			"when a commit held one channel and a later write skipped the other",
			steps{
				write(at{10, 11}),
				commit(11, skipA),
				write(at{12, 13}),
				write(at{14, 15}, skipB),
				commit(15),
			},
			samples{
				skipClock: {{10, 11, 12, 13, 14, 15}},
				skipA:     {{10, 11, 12, 13, 14, 15}},
				skipB:     {{10, 11, 12, 13}},
			},
		),
		Entry(
			"when a commit held one channel and the next write skipped the other",
			steps{
				write(at{10, 11}),
				commit(11, skipA),
				write(at{12, 13}, skipB),
				commit(13),
				commitFree(13, skipClock),
				commitFree(13, skipB),
			},
			samples{
				skipClock: {{10, 11, 12, 13}},
				skipA:     {{10, 11, 12, 13}},
				skipB:     {{10, 11}},
			},
		),
		Entry(
			"when a commit held one channel and a later write skipped every channel",
			steps{
				write(at{10, 11}),
				commit(11, skipA),
				write(at{12}),
				write(at{13}, all...),
				commit(11),
				commit(12),
			},
			samples{
				skipClock: {{10, 11, 12}},
				skipA:     {{10, 11, 12}},
				skipB:     {{10, 11, 12}},
			},
		),
		Entry(
			"when a write skipped every channel",
			steps{
				write(at{10, 11}),
				write(at{12}, all...),
				commitNothing(),
				has(skipA),
				commit(11),
			},
			samples{skipClock: {{10, 11}}, skipA: {{10, 11}}, skipB: {{10, 11}}},
		),
		Entry(
			"when a write skipped every channel and no commit had control",
			steps{
				write(at{10, 11}),
				write(at{12}, all...),
				commitNothing(),
				commitNothing(all...),
			},
			samples{skipClock: nil, skipA: nil, skipB: nil},
		),
		Entry(
			"when a write landed after one that skipped a channel",
			steps{write(at{10, 11}), write(at{12}, skipB), write(at{13}), commit(13)},
			samples{
				skipClock: {{10, 11, 12, 13}},
				skipA:     {{10, 11, 12, 13}},
				skipB:     {{10, 11}, {13}},
			},
		),
		Entry(
			"when commits came before and after a write that skipped a channel",
			steps{
				write(at{10}),
				commit(10),
				write(at{11}),
				write(at{12}, skipB),
				commit(12),
				commit(12),
				write(at{13}),
				commit(13),
			},
			samples{
				skipClock: {{10, 11, 12, 13}},
				skipA:     {{10, 11, 12, 13}},
				skipB:     {{10, 11}, {13}},
			},
		),
		Entry(
			"when the first write skipped a channel",
			steps{write(at{10}, skipB), write(at{11}), commit(11)},
			samples{skipClock: {{10, 11}}, skipA: {{10, 11}}, skipB: {{11}}},
		),
		Entry(
			"when the first two writes skipped a channel",
			steps{
				write(at{10}, skipB),
				write(at{11}, skipB),
				write(at{12}),
				commit(12),
			},
			samples{skipClock: {{10, 11, 12}}, skipA: {{10, 11, 12}}, skipB: {{12}}},
		),
		Entry(
			"when no write landed in the skipped channel",
			steps{write(at{10}, skipB), commitFree(10, skipB), commitFree(10, skipB)},
			samples{skipClock: {{10}}, skipA: {{10}}, skipB: nil},
		),
		Entry(
			"when a commit stored the samples of the skipped channel",
			steps{
				write(at{10, 11}),
				commit(11),
				write(at{12}, skipB),
				commitFree(12, skipB),
				commitFree(12, skipB),
			},
			samples{
				skipClock: {{10, 11, 12}},
				skipA:     {{10, 11, 12}},
				skipB:     {{10, 11}},
			},
		),
	}

	clockWriter := []TableEntry{
		Entry(
			"when a write skipped one channel and a commit held the other",
			steps{
				write(at{10, 11, 12}),
				write(at{13}, skipB),
				commit(13, skipA),
				has(skipClock, []int64{10, 11, 12, 13}),
				commit(13),
			},
			samples{skipA: {{10, 11, 12, 13}}, skipB: {{10, 11, 12}}},
		),
		Entry(
			"when a commit held every data channel",
			steps{write(at{10, 11, 12}), commit(12, skipA, skipB), commit(12)},
			samples{skipA: {{10, 11, 12}}, skipB: {{10, 11, 12}}},
		),
		Entry(
			"when a write landed after one that skipped the clock",
			steps{
				write(at{10}),
				commit(10),
				write(at{11}, skipClock),
				write(at{12}),
				commit(12),
			},
			samples{skipA: {{10, 12}}, skipB: {{10, 12}}},
		),
		Entry(
			"when one channel lands between writes that skipped every channel",
			steps{
				write(at{10, 11}),
				write(at{12}, all...),
				write(at{13}, skipB),
				write(at{14}, all...),
				commitNothing(),
				commit(13),
			},
			samples{skipA: {{10, 11, 13}}, skipB: {{10, 11}}},
		),
		Entry(
			"after a write that skipped the clock",
			steps{
				write(at{10}),
				commit(10),
				write(at{11}),
				write(at{12}, skipClock),
				commit(10),
				has(skipA, []int64{10}),
				commit(11),
			},
			samples{skipClock: {{10, 11}}, skipA: {{10, 11}}},
		),
		Entry(
			"after a write that skipped a channel and one that skipped the clock",
			steps{
				write(at{10}),
				commit(10),
				write(at{11}, skipA),
				write(at{12}, skipClock),
				commit(10),
				commit(11),
			},
			samples{skipClock: {{10, 11}}, skipA: {{10}}},
		),
		Entry(
			"after a write that skipped a channel and a commit that held the clock",
			steps{
				write(at{10}),
				commit(10),
				write(at{11}, skipA),
				commit(10, skipClock),
				commit(11),
			},
			samples{skipClock: {{10, 11}}, skipA: {{10}}},
		),
		Entry(
			"after a commit that held the clock and samples of a skipped channel",
			steps{
				write(at{10}),
				commit(10),
				write(at{11}),
				write(at{12}, skipA),
				commit(10, skipClock),
				has(skipA, []int64{10}),
				commit(12),
			},
			samples{skipClock: {{10, 11, 12}}, skipA: {{10, 11}}},
		),
		Entry(
			"at the end of a domain after a write that skipped a channel",
			steps{write(at{10}), write(at{11}, skipA), endDomain()},
			samples{skipClock: {{10, 11}}, skipA: {{10}}, skipB: {{10, 11}}},
		),
		Entry(
			"at the end of a domain after a commit",
			steps{write(at{10}), write(at{11}, skipA), commit(11), endDomain()},
			samples{skipClock: {{10, 11}}, skipA: {{10}}, skipB: {{10, 11}}},
		),
		Entry(
			"at the end of a domain that skip refused before",
			steps{write(at{10}), write(at{11}, skipA), endDomain(skipA), endDomain()},
			samples{skipClock: {{10, 11}}, skipA: {{10}}, skipB: {{10, 11}}},
		),
		Entry(
			"at the end of a domain whose writes all skipped every data channel",
			steps{write(at{10}, skipA, skipB), endDomain()},
			samples{skipClock: {{10}}, skipA: nil, skipB: nil},
		),
		Entry(
			"in one domain when skip of a channel with no new samples kept it",
			steps{
				write(at{10}),
				commit(10),
				endDomain(skipA),
				write(at{11}),
				commit(11),
			},
			samples{skipClock: {{10, 11}}},
		),
		Entry(
			"in one domain when skip of a clock with no new stamps kept it",
			steps{
				write(at{10}),
				commit(10),
				endDomain(skipClock),
				write(at{11}),
				commit(11),
			},
			samples{skipClock: {{10, 11}}},
		),
	}

	// A commit of a writer without its clock ends at the last sample that it stored.
	// The stamp of a write that skipped every channel stays in the source.
	timedWriter := []TableEntry{
		Entry(
			"when a write skipped one channel and a commit held the other",
			steps{
				write(at{10, 11, 12}),
				write(at{13}, skipB),
				commit(12, skipA),
				commit(13),
			},
			samples{skipA: {{10, 11, 12, 13}}, skipB: {{10, 11, 12}}},
		),
		Entry(
			"when a commit held every data channel",
			steps{write(at{10, 11, 12}), commitNothing(skipA, skipB), commit(12)},
			samples{skipA: {{10, 11, 12}}, skipB: {{10, 11, 12}}},
		),
		Entry(
			"when a write landed after one that skipped every channel",
			steps{
				write(at{10}),
				commit(10),
				write(at{11}, all...),
				write(at{12}),
				commit(12),
			},
			samples{skipA: {{10}, {12}}, skipB: {{10}, {12}}},
		),
		Entry(
			"when one channel lands between writes that skipped every channel",
			steps{
				write(at{10, 11}),
				write(at{12}, all...),
				write(at{13}, skipB),
				write(at{14}, all...),
				commitNothing(),
				commit(13),
			},
			samples{skipA: {{10, 11}, {13}}, skipB: {{10, 11}}},
		),
	}

	DescribeTable(
		"Should store the samples of a clock writer through the last that landed in each "+
			"channel",
		func(ctx SpecContext, calls steps, want samples) {
			d := openSkipDB(ctx, xfs.NewMem())
			d.clocked(ctx, skipA, skipB)
			play(ctx, d, calls, want)
		},
		anyWriter,
		clockWriter,
	)
	DescribeTable(
		"Should store the samples of a timed writer through the last that landed in each "+
			"channel",
		func(ctx SpecContext, calls steps, want samples) {
			d := openSkipDB(ctx, xfs.NewMem())
			d.timed(ctx, at{10, 11, 12, 13, 14, 15}, skipA, skipB)
			play(ctx, d, calls, want)
		},
		anyWriter,
		timedWriter,
	)
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			DescribeTable(
				"Should store the samples of a writer that takes the stamps in order "+
					"through the last that landed in each channel",
				func(ctx SpecContext, calls steps, want samples) {
					d := openSkipDB(ctx, openFS())
					d.inOrder(ctx, at{10, 11, 12, 13, 14, 15}, skipA, skipB)
					play(ctx, d, calls, want)
				},
				anyWriter,
				timedWriter,
			)
		})
	}

	It(
		"Should store the last sample of a writer that takes the stamps in order at the "+
			"last stamp of the clock after a write that skipped a channel",
		func(ctx SpecContext) {
			d := openSkipDB(ctx, xfs.NewMem())
			d.inOrder(ctx, at{10, 11, 12, 13}, skipA, skipB)
			play(
				ctx,
				d,
				steps{
					write(at{10, 11}),
					write(at{12}, skipB),
					write(at{13}),
					commit(13),
				},
				samples{skipA: {{10, 11, 12, 13}}, skipB: {{10, 11}, {13}}},
			)
		},
	)

	DescribeTable(
		"Should store a frame over two stretches of the clock after a commit "+
			"that held a channel",
		func(ctx SpecContext, first int, skip ...cesium.ChannelKey) {
			d := openSkipDB(ctx, xfs.NewMem())
			clock := d.open(ctx, 10, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{skipClock},
				Clock:    skipClock,
			})
			mustWrite(ctx, clock, atSeconds(at{10, 11, 12}, skipClock))
			Expect(clock.EndDomain(ctx, nil)).To(BeFalse())
			mustWrite(ctx, clock, atSeconds(at{20, 21, 22}, skipClock))
			mustCommit(ctx, clock)
			d.data, d.ordered = []cesium.ChannelKey{skipA, skipB}, true
			d.w = d.open(ctx, 10, cesium.WriterConfig{
				Channels:  d.data,
				Clock:     skipClock,
				SyncClock: clock.Sync,
			})
			seconds := at{10, 11, 12, 20, 21, 22}
			write(seconds[:first])(ctx, d)
			commit(seconds[first-1], skip...)(ctx, d)
			write(seconds[first:])(ctx, d)
			commit(22)(ctx, d)
			Expect(d.w.Close(ctx)).To(Succeed())
			Expect(clock.Close(ctx)).To(Succeed())
			for _, key := range d.data {
				has(key, []int64{10, 11, 12}, []int64{20, 21, 22})(ctx, d)
			}
		},
		Entry("of none", 1),
		Entry("of the first one", 1, skipA),
		Entry("of the second one", 1, skipB),
		Entry("of the first one, with one stamp of the stretch left", 2, skipA),
		Entry("of the first one, at the end of the stretch", 3, skipA),
	)

	It("Should commit each of eight channels that skip does not name", func(
		ctx SpecContext,
	) {
		d := openSkipDB(ctx, xfs.NewMem())
		var data []cesium.ChannelKey
		for key := skipA; key <= skipLast; key++ {
			data = append(data, key)
		}
		d.clocked(ctx, data...)
		write(at{10, 11, 12, 13})(ctx, d)
		commit(13, skipA)(ctx, d)
		has(skipA)(ctx, d)
		for _, key := range data[1:] {
			has(key, []int64{10, 11, 12, 13})(ctx, d)
		}
	})

	It("Should ask skip at a commit with no new samples only for the channels whose "+
		"samples a skip held back", func(ctx SpecContext) {
		d := openSkipDB(ctx, xfs.NewMem())
		d.clocked(ctx, skipA, skipB)
		write(at{10, 11})(ctx, d)
		commit(11, skipA)(ctx, d)
		var asked []cesium.ChannelKey
		end, refused := MustSucceed2(d.w.Commit(ctx, func(k cesium.ChannelKey) bool {
			asked = append(asked, k)
			return k == skipB
		}))
		Expect(end).To(Equal(11*telem.SecondTS + 1))
		Expect(refused).To(BeFalse())
		Expect(asked).To(HaveEach(skipA))
		has(skipA, []int64{10, 11})(ctx, d)
		has(skipB, []int64{10, 11})(ctx, d)
	})

	It(
		"Should hold the stamps of a writer of a clock alone after a write that skipped "+
			"it",
		func(ctx SpecContext) {
			d := openSkipDB(ctx, xfs.NewMem())
			d.clocked(ctx)
			play(
				ctx,
				d,
				steps{
					write(at{10}),
					write(at{11}, skipClock),
					commitNothing(),
					commit(10),
				},
				samples{skipClock: {{10}}},
			)
		},
	)

	It(
		"Should refuse a commit of an unstored writer for a channel with samples that it "+
			"lacks control of",
		func(ctx SpecContext) {
			d := openSkipDB(ctx, xfs.NewMem())
			d.data = []cesium.ChannelKey{skipA}
			d.w = d.open(ctx, 10, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{skipClock, skipA},
				Clock:    skipClock,
				Unstored: true,
			})
			write(at{10})(ctx, d)
			write(at{11}, skipA)(ctx, d)
			commit(11, skipA)(ctx, d)
		},
	)

	It(
		"Should let another writer store the sample after the last of a skipped channel "+
			"when the writer ends its domain",
		func(ctx SpecContext) {
			d := openSkipDB(ctx, xfs.NewMem())
			d.clocked(ctx, skipA, skipB)
			write(at{10})(ctx, d)
			write(at{11}, skipA)(ctx, d)
			endDomain()(ctx, d)
			has(skipA, []int64{10})(ctx, d)
			Expect(d.w.Close(ctx)).To(Succeed())
			d.data, d.ordered = []cesium.ChannelKey{skipA}, true
			d.w = d.open(
				ctx,
				11,
				cesium.WriterConfig{Channels: d.data, Clock: skipClock},
			)
			write(at{11})(ctx, d)
			commit(11)(ctx, d)
			has(skipA, []int64{10, 11})(ctx, d)
		},
	)

	It("Should allocate nothing for a write that skips every channel", func(
		ctx SpecContext,
	) {
		d := openSkipDB(ctx, xfs.NewMem())
		d.clocked(ctx, skipA)
		var (
			fr      = d.frame(10, 11)
			skipped bool
			err     error
		)
		allocs := testing.AllocsPerRun(100, func() {
			_, skipped, err = d.w.Write(
				ctx,
				fr,
				func(cesium.ChannelKey) bool { return true },
			)
		})
		Expect(err).ToNot(HaveOccurred())
		Expect(skipped).To(BeTrue())
		// A test build reads the ID of the goroutine that runs skip from a stack trace
		// on the heap, once for each call.
		want := 0.0
		if invariants.Enabled {
			want = 1
		}
		Expect(allocs).To(Equal(want))
	})

	It(
		"Should write every channel of the frame after a write that skipped them all",
		func(
			ctx SpecContext,
		) {
			d := openSkipDB(ctx, xfs.NewMem())
			d.clocked(ctx, skipA)
			write(at{10, 11}, skipClock, skipA)(ctx, d)
			written, skipped := MustSucceed2(d.w.Write(ctx, d.frame(10, 11), nil))
			Expect(skipped).To(BeFalse())
			Expect(written.KeysSlice()).To(ConsistOf(skipClock, skipA))
		},
	)

	// Control of a channel comes back to the session after the first call of skip for
	// it.
	Describe("With a skip that is true only at its first call for a channel", func() {
		once := func(keys ...cesium.ChannelKey) func(cesium.ChannelKey) bool {
			asked := skipping(keys...)
			calls := map[cesium.ChannelKey]int{}
			return func(k cesium.ChannelKey) bool {
				calls[k]++
				return asked(k) && calls[k] == 1
			}
		}
		// waiting opens a writer of the clock and a channel that others hold.
		waiting := func(ctx SpecContext, d *skipDB) *cesium.Writer {
			GinkgoHelper()
			return d.open(ctx, 20, cesium.WriterConfig{
				Channels:   []cesium.ChannelKey{skipClock, skipA},
				Clock:      skipClock,
				Inheriting: true,
			})
		}

		It("Should write no channel that another writer holds", func(ctx SpecContext) {
			d := openSkipDB(ctx, xfs.NewMem())
			d.clocked(ctx, skipA)
			write(at{10, 11})(ctx, d)
			commit(11)(ctx, d)
			next := waiting(ctx, d)
			_, skipped, err := next.Write(
				ctx,
				d.frame(20, 21),
				once(skipClock, skipA),
			)
			Expect(err).To(Or(
				Succeed(),
				MatchError(ContainSubstring("reaches the claim of another writer")),
			))
			Expect(err != nil || skipped).To(BeTrue())
			_, _, commitErr := next.Commit(ctx, nil)
			Expect(commitErr).To(Or(Succeed(), MatchError(err)))
			Expect(next.Close(ctx)).To(Or(Succeed(), MatchError(err)))
			write(at{12})(ctx, d)
			commit(12)(ctx, d)
			has(skipClock, []int64{10, 11, 12})(ctx, d)
		})

		It("Should write a free clock and skip the channel that another writer holds",
			func(ctx SpecContext) {
				d := openSkipDB(ctx, xfs.NewMem())
				d.inOrder(ctx, at{10, 11, 12}, skipA)
				write(at{10, 11})(ctx, d)
				commit(11)(ctx, d)
				next := waiting(ctx, d)
				written, skipped := MustSucceed2(
					next.Write(
						ctx,
						atSeconds(at{20, 21}, skipClock, skipA),
						once(skipA),
					),
				)
				Expect(skipped).To(BeTrue())
				Expect(written.KeysSlice()).To(ConsistOf(skipClock))
				MustSucceed2(next.Commit(ctx, nil))
				Expect(next.Close(ctx)).To(Succeed())
				has(skipClock, []int64{10, 11, 12}, []int64{20, 21})(ctx, d)
				has(skipA, []int64{10, 11})(ctx, d)
			},
		)
	})
})
