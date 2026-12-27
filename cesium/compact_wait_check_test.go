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
	"cmp"
	"context"
	"maps"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/rewrite"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

const (
	waitIndex cesium.ChannelKey = 1
	waitData  cesium.ChannelKey = 2
	waitNudge cesium.ChannelKey = 3
	// waitSamples makes the live bytes of a cut segment take longer than two switches
	// to read at one byte a second, so a rewrite waits across both.
	waitSamples = 40_000
)

var (
	waitCut1 = telem.TimeRange{Start: 210 * telem.SecondTS, End: 220 * telem.SecondTS}
	waitCut2 = telem.TimeRange{Start: 224 * telem.SecondTS, End: 230 * telem.SecondTS}
)

// waitStamp is the stamp of sample j of commit i: commit i starts at (i+1)*100 s, and
// its samples are 1 ms apart.
func waitStamp(i, j int) telem.TimeStamp {
	return telem.TimeStamp(
		i+1,
	)*100*telem.SecondTS + telem.TimeStamp(
		j,
	)*telem.MillisecondTS
}

func waitValue(i, j int) float64 { return float64(i*waitSamples + j) }

// waitValues returns the values of commits in order, except those that cuts delete.
func waitValues(commits []int, cuts ...telem.TimeRange) []float64 {
	var out []float64
	for _, i := range commits {
	samples:
		for j := range waitSamples {
			for _, cut := range cuts {
				if cut.ContainsStamp(waitStamp(i, j)) {
					continue samples
				}
			}
			out = append(out, waitValue(i, j))
		}
	}
	return out
}

// waitDB is a DB on the pointer log layout that rewrites each segment with a tenth of
// its bytes dead, at rate bytes a second on a clock that moves only when the spec moves
// it. Each commit seals its own segment. The DB opens on fs, which writes to disk.
type waitDB struct {
	disk *fault.FS
	fs   xfs.FS
	rate telem.Size
	// samples is the number of samples of each commit, or waitSamples when 0.
	samples int
	clock   *timetestutil.Clock
	db      *cesium.DB
	// taken sees the heads of the last open.
	taken  *heads
	stop   func()
	nudges int
	mu     sync.Mutex
	errs   []error
}

func (w *waitDB) open(ctx context.Context) {
	GinkgoHelper()
	watch, taken := watchHeads()
	w.taken = taken
	w.db = MustSucceed(cesium.Open(
		ctx,
		"",
		watch,
		cesium.WithFS(w.fs),
		heldIdentity(w.fs),
		cesium.WithLogDeleteReserve(log.MinDeleteReserve),
		cesium.WithLogFileSize(8*log.MinDeleteReserve),
		cesium.WithFileSizeCap(1),
		cesium.WithClock(w.clock),
		cesium.WithGCConfig(rewrite.GCConfig{Threshold: 0.1, Rate: w.rate}),
		cesium.WithErrorHandler(func(err error) {
			w.mu.Lock()
			w.errs = append(w.errs, err)
			w.mu.Unlock()
		}),
	))
	w.stop = StartRun(w.db.Run)
	awaitSwitchArmed(w.clock)
}

func (w *waitDB) close(ctx context.Context) {
	GinkgoHelper()
	w.stop()
	Expect(w.db.Close(ctx)).To(Succeed())
}

func (w *waitDB) errors() []error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]error(nil), w.errs...)
}

// waitChannels are the channels that the writers of a waitDB write.
var waitChannels = []testutil.Channel{
	{Key: waitIndex, IsIndex: true, DataType: telem.TimestampT},
	{Key: waitData, Index: waitIndex, DataType: telem.Float64T},
	{Key: waitNudge, IsIndex: true, DataType: telem.TimestampT},
}

// write writes commits to the index and the data channel with one writer.
func (w *waitDB) write(ctx context.Context, commits ...int) {
	GinkgoHelper()
	keys := []cesium.ChannelKey{waitIndex, waitData}
	wr := MustSucceed(w.db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: keys,
		Clock:    waitIndex,
		Start:    waitStamp(commits[0], 0),
		Types:    testutil.Types(waitChannels...),
	}))
	samples := cmp.Or(w.samples, waitSamples)
	for _, i := range commits {
		stamps := make([]telem.TimeStamp, samples)
		values := make([]float64, samples)
		for j := range samples {
			stamps[j], values[j] = waitStamp(i, j), waitValue(i, j)
		}
		MustSucceed2(wr.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeries(stamps),
			telem.NewSeries(values),
		}), nil))
		MustSucceed2(wr.Commit(ctx, nil))
	}
	Expect(wr.Close(ctx)).To(Succeed())
}

func (w *waitDB) read(ctx context.Context) []float64 {
	GinkgoHelper()
	return readValues[float64](ctx, w.db, waitData)
}

// nudge commits one sample to the nudge channel, so the live log holds an entry and a
// switch can happen.
func (w *waitDB) nudge(ctx context.Context) {
	GinkgoHelper()
	w.nudges++
	stamp := telem.TimeStamp(10_000+w.nudges) * telem.SecondTS
	Expect(commitOn(
		ctx, w.db, waitNudge, stamp, testutil.Types(waitChannels...),
		telem.MultiFrame(
			[]cesium.ChannelKey{waitNudge},
			[]telem.Series{telem.NewSeries([]telem.TimeStamp{stamp})},
		),
	)).To(Succeed())
}

// switchHead moves the clock past the switch interval after a nudge, and waits until
// the state takes the parts of a new head. A rewrite that waits on its rate across it
// does not go on.
func (w *waitDB) switchHead(ctx context.Context) {
	GinkgoHelper()
	// A switch that a clock move asked for while the log held no entry goes on at the
	// nudge, so the head that it writes counts as new.
	before := w.taken.count()
	w.nudge(ctx)
	w.clock.Advance(25 * time.Hour)
	Eventually(w.taken.count).Should(BeNumerically(">", before))
}

// drain moves the clock until every rewrite ends and the files of the dead segments
// go.
func (w *waitDB) drain(ctx context.Context) {
	GinkgoHelper()
	settle := func() {
		GinkgoHelper()
		last := w.files()
		Eventually(func(g Gomega) {
			w.clock.Advance(48 * time.Hour)
			now := w.files()
			same := maps.Equal(now, last)
			last = now
			g.Expect(same).To(BeTrue())
		}).WithTimeout(time.Minute).WithPolling(20 * time.Millisecond).
			MustPassRepeatedly(10).Should(Succeed())
	}
	settle()
	w.switchHead(ctx)
	settle()
}

// files returns the size of each file in a channel directory. A directory that the DB
// removes between the two lists counts as empty.
func (w *waitDB) files() map[string]int64 {
	GinkgoHelper()
	out := map[string]int64{}
	for _, dir := range MustSucceed(w.disk.List("")) {
		if _, err := strconv.ParseUint(dir.Name(), 10, 32); err != nil || !dir.IsDir() {
			continue
		}
		entries, err := w.disk.List(dir.Name())
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		Expect(err).ToNot(HaveOccurred())
		for _, f := range entries {
			out[dir.Name()+"/"+f.Name()] = f.Size()
		}
	}
	return out
}

// waitKept returns files without those of the nudge channel, whose segments only let
// switches happen.
func waitKept(files map[string]int64) map[string]int64 {
	prefix := strconv.Itoa(int(waitNudge)) + "/"
	maps.DeleteFunc(files, func(name string, _ int64) bool {
		return strings.HasPrefix(name, prefix)
	})
	return files
}

// waitSegments counts the segment files of the data channel in files.
func waitSegments(files map[string]int64) int {
	n := 0
	prefix := strconv.Itoa(int(waitData)) + "/"
	for name := range files {
		if strings.HasPrefix(name, prefix) && strings.HasSuffix(name, ".seg") {
			n++
		}
	}
	return n
}

// waitNewest returns the generation of the newest head that reads whole.
func waitNewest(fs xfs.FS) uint64 {
	newest, _ := readNewest(fs)
	return newest
}

// readNewest returns the generation and the state of the newest head that reads whole,
// or a nil state when none does. The DB can remove a head once it writes a newer one,
// so the state comes from the same read that found the head.
func readNewest(fs xfs.FS) (uint64, *state.Snapshot) {
	entries, err := fs.List("")
	if err != nil {
		return 0, nil
	}
	var (
		newest uint64
		snap   *state.Snapshot
	)
	for _, e := range entries {
		hex, ok := strings.CutSuffix(e.Name(), ".head")
		if !ok {
			continue
		}
		g, err := strconv.ParseUint(hex, 16, 64)
		if err != nil || g <= newest {
			continue
		}
		if _, s, err := checkpoint.Read(fs, g); err == nil {
			newest, snap = g, s
		}
	}
	return newest, snap
}

// openWaiting opens a DB with three commits, where the rewrite of the data segment of
// commit 1, which waitCut1 cut, is done copying and waits on its rate. The rewrites
// that encode the clock segments end before the cut, since the compactor rewrites one
// segment at a time, the oldest first. It returns the files from before the cut.
func openWaiting(ctx context.Context) (*waitDB, map[string]int64) {
	GinkgoHelper()
	disk := MustSucceed(fault.New(fault.Config{}))
	w := &waitDB{
		disk:  disk,
		fs:    disk,
		rate:  unpaced,
		clock: timetestutil.NewClock(time.Unix(1_000_000, 0)),
	}
	w.open(ctx)
	w.write(ctx, 0, 1, 2)
	w.drain(ctx)
	w.close(ctx)
	w.rate = 1
	w.open(ctx)
	w.switchHead(ctx)
	before := w.files()
	Expect(waitSegments(before)).To(Equal(3))
	pending := w.clock.Pending()
	Expect(w.db.DeleteTimeRange(
		ctx,
		[]cesium.ChannelKey{waitData},
		nil,
		waitCut1,
	)).To(Succeed())
	Eventually(w.clock.Pending).Should(Equal(pending + 1))
	Eventually(func() int { return waitSegments(w.files()) }).Should(Equal(4))
	Expect(w.read(ctx)).To(Equal(waitValues([]int{0, 1, 2}, waitCut1)))
	return w, before
}

var _ = Describe("Check: a delete, a Drop, and a close while a rewrite waits on its "+
	"rate", func() {
	var (
		w      *waitDB
		before map[string]int64
		all    = []int{0, 1, 2}
	)
	BeforeEach(func() {
		DeferCleanup(func() { w, before = nil, nil })
	})
	BeforeEach(func(ctx SpecContext) { w, before = openWaiting(ctx) })

	It("Should drop a copy that a delete made stale, rewrite the segment again, and "+
		"leave no file that a reopen removes", func(ctx SpecContext) {
		Expect(w.db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{waitData},
			nil,
			waitCut2,
		)).To(Succeed())
		want := waitValues(all, waitCut1, waitCut2)
		Expect(w.read(ctx)).To(Equal(want))
		w.drain(ctx)
		Expect(w.read(ctx)).To(Equal(want))
		files := w.files()
		Expect(waitSegments(files)).To(Equal(3))
		Expect(files).ToNot(Equal(before))
		w.close(ctx)
		w.open(ctx)
		Expect(w.read(ctx)).To(Equal(want))
		w.drain(ctx)
		Expect(waitKept(w.files())).To(Equal(waitKept(files)))
		Expect(w.errors()).To(BeEmpty())
		w.close(ctx)
	})

	It("Should keep the directory of a dropped channel while a rewrite of its segment "+
		"waits, then remove it, and take a new channel of the key", func(ctx SpecContext) {
		Expect(w.db.Delete([]cesium.ChannelKey{waitData})).To(Succeed())
		Eventually(func() bool {
			_, ok := w.files()["2/channel"]
			return ok
		}).Should(BeFalse())
		w.switchHead(ctx)
		w.switchHead(ctx)
		Consistently(func() int { return waitSegments(w.files()) }).
			WithTimeout(200 * time.Millisecond).Should(Equal(4))
		w.drain(ctx)
		Expect(w.disk.Exists("2")).To(BeFalse())
		Expect(w.errors()).To(BeEmpty())
		w.write(ctx, 3)
		Expect(w.read(ctx)).To(Equal(waitValues([]int{3})))
		Expect(w.errors()).To(BeEmpty())
		w.close(ctx)
	})

	It("Should remove the copy of a rewrite that a close stops, and rewrite the "+
		"segment after the reopen", func(ctx SpecContext) {
		w.close(ctx)
		Expect(w.files()).To(Equal(before))
		w.open(ctx)
		want := waitValues(all, waitCut1)
		Expect(w.read(ctx)).To(Equal(want))
		w.drain(ctx)
		Expect(w.read(ctx)).To(Equal(want))
		files := w.files()
		Expect(waitSegments(files)).To(Equal(3))
		Expect(files).ToNot(Equal(before))
		Expect(w.errors()).To(BeEmpty())
		w.close(ctx)
	})
})
