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
	"slices"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

// partDelChannels are the channels that the writers of a partWorkload write.
var partDelChannels = []testutil.Channel{
	{Key: partDelIndex, IsIndex: true, DataType: telem.TimestampT},
	{Key: partDelData, Index: partDelIndex, DataType: telem.Float64T},
	{Key: partDelNudge, IsIndex: true, DataType: telem.TimestampT},
}

// partIterSwitches is the number of switches after the delete. The parts that the
// delete cuts leave the last two heads within them.
const partIterSwitches = 3

// partIterFiles returns the paths of the files in fs, less the log files, which a
// switch prepares in the background.
func partIterFiles(fs xfs.FS) ([]string, error) {
	var out []string
	var walk func(dir string) error
	walk = func(dir string) error {
		entries, err := fs.List(dir)
		if err != nil {
			return err
		}
		for _, e := range entries {
			name := e.Name()
			if dir != "" {
				name = dir + "/" + name
			}
			if e.IsDir() {
				if err = walk(name); err != nil {
					return err
				}
			} else if !strings.HasSuffix(name, ".log") {
				out = append(out, name)
			}
		}
		return nil
	}
	err := walk("")
	slices.Sort(out)
	return out, err
}

func partIterParts(files []string) []string {
	return slices.DeleteFunc(slices.Clone(files), func(f string) bool {
		return !strings.HasSuffix(f, ".part")
	})
}

type partIterResult struct {
	// read holds the values that the iterator read.
	read []float64
	// steps holds, for each Next after the first, whether it read data.
	steps []bool
	// final holds the files of the disk once the DB closes.
	final []string
}

// partWorkload is the workload of check 2 on its own disk, with parts at each switch.
type partWorkload struct {
	disk    *fault.FS
	clock   *timetestutil.Clock
	sizeCap telem.Size
	// watch makes each open of the database log to taken.
	watch  cesium.Option
	taken  *heads
	db     *cesium.DB
	stop   func()
	nudges int
}

// openPartWorkload writes the workload of check 2 to a new disk, and moves two switches
// past it, so that parts hold its segments.
func openPartWorkload(ctx context.Context, sizeCap telem.Size) *partWorkload {
	GinkgoHelper()
	wl := &partWorkload{
		disk:    MustSucceed(fault.New(fault.Config{})),
		clock:   timetestutil.NewClock(time.Unix(1_000_000, 0)),
		sizeCap: sizeCap,
	}
	wl.watch, wl.taken = watchHeads()
	wl.open(ctx)
	keys := []cesium.ChannelKey{partDelIndex, partDelData}
	w := MustSucceed(wl.db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: keys,
		Clock:    partDelIndex,
		Start:    100 * telem.SecondTS,
		Types:    testutil.Types(partDelChannels...),
	}))
	for i := range partDelCommits {
		stamps := make([]telem.TimeStamp, 10)
		values := make([]float64, 10)
		for j := range stamps {
			s := (i+1)*100 + j
			stamps[j] = telem.TimeStamp(s) * telem.SecondTS
			values[j] = float64(s)
		}
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeries(stamps),
			telem.NewSeries(values),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
	}
	Expect(w.Close(ctx)).To(Succeed())
	wl.switchHead(ctx)
	wl.switchHead(ctx)
	_, parts := partedNewest(wl.disk)
	Expect(parts).To(BeNumerically(">", 0), "parts after two switches")
	Expect(partDelRead(ctx, wl.db)).To(Equal(partDelValues(telem.TimeRange{})))
	return wl
}

func (wl *partWorkload) open(ctx context.Context) {
	GinkgoHelper()
	wl.db = MustSucceed(partDelOpen(ctx, wl.disk, wl.clock, wl.sizeCap, wl.watch))
	wl.stop = StartRun(wl.db.Run)
}

func (wl *partWorkload) close(ctx context.Context) {
	GinkgoHelper()
	wl.stop()
	Expect(wl.db.Close(ctx)).To(Succeed())
}

func (wl *partWorkload) reopen(ctx context.Context) {
	GinkgoHelper()
	wl.close(ctx)
	wl.open(ctx)
}

// nudge commits one sample to partDelNudge, so that the live log holds an entry.
func (wl *partWorkload) nudge(ctx context.Context) {
	GinkgoHelper()
	wl.nudges++
	stamp := telem.TimeStamp(10_000+wl.nudges) * telem.SecondTS
	w := MustSucceed(wl.db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: []cesium.ChannelKey{partDelNudge},
		Clock:    partDelNudge,
		Start:    stamp,
		Types:    testutil.Types(partDelChannels...),
	}))
	MustSucceed2(w.Write(ctx, telem.MultiFrame(
		[]cesium.ChannelKey{partDelNudge},
		[]telem.Series{telem.NewSeries([]telem.TimeStamp{stamp})},
	), nil))
	MustSucceed2(w.Commit(ctx, nil))
	Expect(w.Close(ctx)).To(Succeed())
}

// switchHead moves the workload to its next head.
func (wl *partWorkload) switchHead(ctx context.Context) {
	GinkgoHelper()
	partDelSwitch(wl.taken, wl.clock, func() { wl.nudge(ctx) })
}

// barrier returns once the state applies the part tags of the last switch, since a
// writer open queues behind them.
func (wl *partWorkload) barrier(ctx context.Context) {
	GinkgoHelper()
	w := MustSucceed(wl.db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: []cesium.ChannelKey{partDelNudge},
		Clock:    partDelNudge,
		Start:    20_000 * telem.SecondTS,
		Types:    testutil.Types(partDelChannels...),
	}))
	Expect(w.Close(ctx)).To(Succeed())
}

// partIterRun opens the workload, deletes cut from it, and moves partIterSwitches
// switches past the delete. When twin holds the final files of a run with no iterator,
// an iterator reads the first commit before the delete. While it is idle after the
// switches, it waits until the disk holds no part that twin lacks, then reads a step
// for each later commit and closes before the DB.
func partIterRun(
	ctx context.Context,
	sizeCap telem.Size,
	cut telem.TimeRange,
	twin []string,
) partIterResult {
	GinkgoHelper()
	var res partIterResult
	wl := openPartWorkload(ctx, sizeCap)
	keys := []cesium.ChannelKey{partDelIndex, partDelData}
	held := twin != nil
	var iter *cesium.Iterator
	readNext := func() bool {
		GinkgoHelper()
		if !iter.Next(ctx, 100*telem.Second) {
			return false
		}
		for _, s := range iter.Value().Get(partDelData).Series {
			res.read = append(res.read, s.Unmarshal[float64]()...)
		}
		return true
	}
	if held {
		iter = MustSucceed(wl.db.OpenIterator(cesium.IteratorConfig{
			Channels: keys,
			Bounds:   telem.TimeRangeMax,
		}))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		Expect(readNext()).To(BeTrue())
	}
	Expect(wl.db.DeleteTimeRange(ctx, keys, nil, cut)).To(Succeed())
	for range partIterSwitches {
		wl.switchHead(ctx)
	}
	wl.barrier(ctx)
	Expect(partDelRead(ctx, wl.db)).To(Equal(partDelValues(cut)))
	if held {
		Eventually(func() ([]string, error) {
			files, err := partIterFiles(wl.disk)
			return slices.DeleteFunc(partIterParts(files), func(p string) bool {
				return slices.Contains(twin, p)
			}), err
		}).Should(BeEmpty(), "parts that only the idle iterator keeps")
		for range partDelCommits - 1 {
			res.steps = append(res.steps, readNext())
		}
		Expect(iter.Error()).To(Succeed())
		Expect(iter.Close()).To(Succeed())
	}
	wl.close(ctx)
	res.final = MustSucceed(partIterFiles(wl.disk))
	return res
}

var _ = Describe("Check: an iterator over parted segments across a delete", func() {
	DescribeTable(
		"Should read the state of the delete at each step after it, keep no part "+
			"while idle, and leave the files of a DB that no iterator read once it closes",
		func(ctx SpecContext, sizeCap telem.Size) {
			// The delete trims the tail of commit 1 and the head of commit 4, and takes
			// out commits 2 and 3.
			cut := telem.NewRangeSeconds(205, 505)
			twin := partIterRun(ctx, sizeCap, cut, nil)
			res := partIterRun(ctx, sizeCap, cut, twin.final)
			Expect(res.read).To(Equal(partDelValues(cut)))
			Expect(res.steps).To(
				Equal([]bool{true, false, false, true, true}),
				"a step for each commit after the first, with data where the delete "+
					"left some",
			)
			Expect(res.final).To(Equal(twin.final))
		},
		Entry("segments of three commits", 200*telem.Byte),
		Entry("a segment for each commit", 1*telem.Byte),
	)
})
