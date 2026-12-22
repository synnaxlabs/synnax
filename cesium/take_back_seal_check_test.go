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
	"context"
	"path"
	"strings"
	"syscall"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// limitLogFS refuses to create a log file other than log 1, as a full disk does, so the
// log makes no next file and fills log 1 to its commit limit. A file that the log made
// and then removed would come and go in the background, under a copy of the files.
type limitLogFS struct{ xfs.FS }

func (f limitLogFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return limitLogFS{FS: sub}, nil
}

func (f limitLogFS) Open(name string, flag int) (xfs.File, error) {
	if strings.HasSuffix(name, ".log") && path.Base(name) != log.Name(1) {
		return nil, syscall.ENOSPC
	}
	return f.FS.Open(name, flag)
}

// isLogFull matches the error of an entry that the log file has no room for.
var isLogFull = MatchError(ContainSubstring("log file is full"))

// commitSeconds writes the stamps of seconds to the clock of keys, and the seconds as
// values to each other key of keys, then commits and syncs, so the commit goes to the
// log as its own entry.
func commitSeconds(
	ctx context.Context,
	w *cesium.Writer,
	keys []cesium.ChannelKey,
	seconds ...telem.TimeStamp,
) error {
	values := make([]int64, len(seconds))
	for i, s := range seconds {
		values[i] = int64(s)
	}
	series := make([]telem.Series, len(keys))
	series[0] = telem.NewSeriesSecondsTSV(seconds...)
	for i := 1; i < len(keys); i++ {
		series[i] = telem.NewSeries(values)
	}
	if _, _, err := w.Write(ctx, telem.MultiFrame(keys, series), nil); err != nil {
		return err
	}
	if _, _, err := w.Commit(ctx, nil); err != nil {
		return err
	}
	return w.Sync(ctx)
}

// fillToCommitLimit fills the log of db to its commit limit with the commits of a
// writer of new channels of their own, until the log refuses one, and returns a data
// key of them.
func fillToCommitLimit(ctx context.Context, db *cesium.DB) cesium.ChannelKey {
	GinkgoHelper()
	keys := make([]cesium.ChannelKey, 8)
	channels := make([]testutil.Channel, len(keys))
	for i := range keys {
		keys[i] = GenerateChannelKey()
		channels[i] = testutil.Channel{
			Key:      keys[i],
			Index:    keys[0],
			DataType: telem.Int64T,
		}
	}
	channels[0] = testutil.Channel{
		Key:      keys[0],
		IsIndex:  true,
		DataType: telem.TimestampT,
	}
	types := testutil.Types(channels...)
	filler := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: keys,
		Clock:    keys[0],
		Start:    1_000 * telem.SecondTS,
		Types:    types,
	}))
	var err error
	for s := telem.TimeStamp(1_000); err == nil; s++ {
		err = commitSeconds(ctx, filler, keys, s)
	}
	Expect(err).To(isLogFull)
	Expect(filler.Close(ctx)).To(isLogFull)
	return keys[1]
}

// segmentSizes returns the size of each segment file of key in fs.
func segmentSizes(fs xfs.FS, key cesium.ChannelKey) []int64 {
	GinkgoHelper()
	var sizes []int64
	for _, info := range MustSucceed(fs.List(channelKeyToPath(key))) {
		if strings.HasSuffix(info.Name(), ".seg") {
			sizes = append(sizes, info.Size())
		}
	}
	return sizes
}

var _ = Describe("Check: take-back Seals past the commit limit", func() {
	It("Should leave the delete reserve free after writers past the commit limit "+
		"take their commits back, so a range delete still logs", func(ctx SpecContext) {
		db := mustOpenDBOnFS(
			ctx,
			limitLogFS{FS: xfs.NewMem()},
			cesium.WithPointerLog(),
		)
		// Each writer holds a segment of its own clock with a durable Create, so the
		// take back of its refused commit seals it. An entry by itself takes at least
		// one 4 KiB block of the log, and 320 of them pass the 1 MiB reserve.
		const count = 320
		clocks := make([]testutil.Channel, count)
		for i := range clocks {
			clocks[i] = testutil.Channel{
				Key: GenerateChannelKey(), IsIndex: true, DataType: telem.TimestampT,
			}
		}
		types := testutil.Types(clocks...)
		writers := make([]*cesium.Writer, count)
		for i, ch := range clocks {
			writers[i] = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{ch.Key},
				Clock:    ch.Key,
				Start:    telem.SecondTS,
				Types:    types,
			}))
			Expect(commitSeconds(ctx, writers[i], []cesium.ChannelKey{ch.Key}, 1)).
				To(Succeed())
		}
		data := fillToCommitLimit(ctx, db)
		for i, ch := range clocks {
			Expect(commitSeconds(ctx, writers[i], []cesium.ChannelKey{ch.Key}, 2)).
				To(isLogFull, "writer %d", i)
			Expect(writers[i].Close(ctx)).To(Or(Succeed(), isLogFull), "writer %d", i)
		}
		Expect(
			db.DeleteTimeRange(ctx, []cesium.ChannelKey{data}, nil, telem.TimeRangeMax),
		).
			To(Succeed())
		Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Len()).To(BeZero())
		for _, ch := range clocks[:4] {
			Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, ch.Key)).Len()).
				To(Equal(int64(1)), "the take back keeps the durable commit")
		}
	})

	DescribeTable("Should keep the taken-back samples out, cut each segment file to "+
		"its committed length, and seal each open segment at the next start",
		func(ctx SpecContext, crash bool) {
			mem := xfs.NewMem()
			db := openDBOnFS(ctx, limitLogFS{FS: mem}, cesium.WithPointerLog())
			stop := StartRun(db.Run)
			clock, data := GenerateChannelKey(), GenerateChannelKey()
			keys := []cesium.ChannelKey{clock, data}
			types := testutil.Types(
				testutil.Channel{Key: clock, IsIndex: true, DataType: telem.TimestampT},
				testutil.Channel{Key: data, Index: clock, DataType: telem.Int64T},
			)
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    clock,
				Start:    telem.SecondTS,
				Types:    types,
			}))
			Expect(commitSeconds(ctx, w, keys, 1, 2, 3)).To(Succeed())
			fillToCommitLimit(ctx, db)
			// The segment syncs pass, so the files hold the refused samples.
			Expect(commitSeconds(ctx, w, keys, 4, 5, 6, 7, 8)).To(isLogFull)
			Expect(w.Close(ctx)).To(Or(Succeed(), isLogFull))
			for _, key := range keys {
				Expect(segmentSizes(mem, key)).To(Equal([]int64{64}))
			}
			// A crash keeps every byte on disk; a close writes what it writes.
			image := mem
			if crash {
				image = xfs.NewMem()
				Expect(xfs.CopyDir(mem, image, "")).To(Succeed())
			}
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			re := mustOpenDBOnFS(ctx, image, cesium.WithPointerLog())
			stamps := func() []telem.TimeStamp {
				GinkgoHelper()
				out := make([]telem.TimeStamp, 0, 4)
				for _, s := range MustSucceed(re.Read(ctx, telem.TimeRangeMax, clock)).
					Get(clock).Series {
					out = append(out, s.Unmarshal[telem.TimeStamp]()...)
				}
				return out
			}
			values := func() []int64 {
				GinkgoHelper()
				out := make([]int64, 0, 4)
				for _, s := range MustSucceed(re.Read(ctx, telem.TimeRangeMax, data)).
					Get(data).Series {
					out = append(out, s.Unmarshal[int64]()...)
				}
				return out
			}
			Expect(stamps()).To(Equal([]telem.TimeStamp{
				telem.SecondTS, 2 * telem.SecondTS, 3 * telem.SecondTS,
			}))
			Expect(values()).To(Equal([]int64{1, 2, 3}))
			for _, key := range keys {
				Eventually(func() []int64 { return segmentSizes(image, key) }).
					Should(Equal([]int64{24}), "key %d", key)
			}
			// A segment that the start left open would take the next session.
			later := MustSucceed(re.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    clock,
				Start:    10 * telem.SecondTS,
				Types:    types,
			}))
			Expect(commitSeconds(ctx, later, keys, 10)).To(Succeed())
			Expect(later.Close(ctx)).To(Succeed())
			for _, key := range keys {
				Expect(segmentSizes(image, key)).To(HaveLen(2), "key %d", key)
			}
			Expect(stamps()).To(Equal([]telem.TimeStamp{
				telem.SecondTS, 2 * telem.SecondTS, 3 * telem.SecondTS,
				10 * telem.SecondTS,
			}))
			Expect(values()).To(Equal([]int64{1, 2, 3, 10}))
		},
		Entry("after a crash", true),
		Entry("after a close", false),
	)
})
