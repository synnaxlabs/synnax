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
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// isLogFull matches the error of an entry that the log file has no room for.
var isLogFull = MatchError(ContainSubstring("log file is full"))

// secondsFrame holds the stamps of seconds on the clock of keys, and the seconds as
// int64 values on each other key of keys.
func secondsFrame(keys []cesium.ChannelKey, seconds ...telem.TimeStamp) cesium.Frame {
	values := make([]int64, len(seconds))
	for i, s := range seconds {
		values[i] = int64(s)
	}
	series := make([]telem.Series, len(keys))
	series[0] = telem.NewSeriesSecondsTSV(seconds...)
	for i := 1; i < len(keys); i++ {
		series[i] = telem.NewSeries(values)
	}
	return telem.MultiFrame(keys, series)
}

// commitSeconds writes the secondsFrame of keys, then commits and syncs, so the commit
// goes to the log as its own entry.
func commitSeconds(
	ctx context.Context,
	w *cesium.Writer,
	keys []cesium.ChannelKey,
	seconds ...telem.TimeStamp,
) error {
	if _, _, err := w.Write(ctx, secondsFrame(keys, seconds...), nil); err != nil {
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
	DescribeTable("Should keep the taken-back samples out, cut each segment file to "+
		"its committed length, and seal each open segment at the next start",
		func(ctx SpecContext, crash bool) {
			mem := xfs.NewMem()
			// The disk is full, so the log makes no next file and fills log 1 to its
			// commit limit. A file that it made and then removed would come and go in
			// the background, under a copy of the files.
			disk := fstestutil.Intercept(mem)
			failEach(disk, func(c *fstestutil.Call) bool {
				return c.Op == fstestutil.OpOpen && strings.HasSuffix(c.Path, ".log") &&
					path.Base(c.Path) != log.Name(1)
			}, syscall.ENOSPC)
			db := openDBOnFS(ctx, disk)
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
			re := mustOpenDBOnFS(ctx, image)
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
