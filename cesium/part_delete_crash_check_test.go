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
	"fmt"
	"os"
	"slices"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

const (
	partDelIndex cesium.ChannelKey = 1
	partDelData  cesium.ChannelKey = 2
	// partDelNudge is a key apart from the workload. A switch waits for an entry in the
	// live log, so a commit to partDelNudge goes before each switch.
	partDelNudge cesium.ChannelKey = 3
	// partDelCommits is the number of commits of the workload, of ten samples each.
	partDelCommits = 6
)

// partDelTypes holds the data type of each channel of the workload and of partDelNudge.
var partDelTypes = testutil.Types(
	testutil.Channel{Key: partDelIndex, IsIndex: true, DataType: telem.TimestampT},
	testutil.Channel{Key: partDelData, Index: partDelIndex, DataType: telem.Float64T},
	testutil.Channel{Key: partDelNudge, IsIndex: true, DataType: telem.TimestampT},
)

// partDelValues returns the values of the workload, less the ones in deleted. Commit i
// holds the stamps from (i+1)*100 s to (i+1)*100+9 s, and each value is its stamp in
// seconds.
func partDelValues(deleted telem.TimeRange) []float64 {
	var out []float64
	for i := range partDelCommits {
		for j := range 10 {
			s := (i+1)*100 + j
			if !deleted.ContainsStamp(telem.TimeStamp(s) * telem.SecondTS) {
				out = append(out, float64(s))
			}
		}
	}
	return out
}

// partDelWrite writes the commits of the workload to db, with the data types of types.
func partDelWrite(
	ctx context.Context,
	db *cesium.DB,
	types map[cesium.ChannelKey]telem.DataType,
) {
	GinkgoHelper()
	keys := []cesium.ChannelKey{partDelIndex, partDelData}
	w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: keys,
		Clock:    partDelIndex,
		Start:    100 * telem.SecondTS,
		Types:    types,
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
}

// partDelOpen opens a DB on fs with a part at each switch and the smallest log files.
// An open of a crash image writes a log file into the image, and the spec holds the
// image until its check ends.
func partDelOpen(
	ctx context.Context,
	fs xfs.FS,
	clock *timetestutil.Clock,
	sizeCap telem.Size,
	opts ...cesium.Option,
) (*cesium.DB, error) {
	return cesium.Open(ctx, "", append([]cesium.Option{
		cesium.WithFS(fs), heldIdentity(fs),
		cesium.WithLogDeleteReserve(log.MinDeleteReserve),
		cesium.WithLogFileSize(8 * log.MinDeleteReserve),
		cesium.WithPartSize(1),
		cesium.WithFileSizeCap(sizeCap),
		cesium.WithClock(clock),
	}, opts...)...)
}

func partDelRead(ctx context.Context, db *cesium.DB) ([]float64, error) {
	fr, err := db.Read(ctx, telem.TimeRangeMax, partDelData)
	if err != nil {
		return nil, err
	}
	var out []float64
	for _, s := range fr.Get(partDelData).Series {
		out = append(out, s.Unmarshal[float64]()...)
	}
	return out, nil
}

// partDelRecover opens a DB on fs and returns the values that it reads once the part
// tags of its open apply. A writer open queues behind those tags in the state.
func partDelRecover(
	ctx context.Context,
	fs xfs.FS,
	sizeCap telem.Size,
) (values []float64, err error) {
	clock := timetestutil.NewClock(time.Unix(2_000_000, 0))
	db, err := partDelOpen(ctx, fs, clock, sizeCap)
	if err != nil {
		return nil, errors.Wrap(err, "open")
	}
	stop := GoRun(ctx, db.Run)
	defer func() { err = errors.Join(err, stop(), db.Close(ctx)) }()
	w, err := db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: []cesium.ChannelKey{partDelIndex, partDelData},
		Clock:    partDelIndex,
		Start:    10_000 * telem.SecondTS,
		Types:    partDelTypes,
	})
	if err != nil {
		return nil, errors.Wrap(err, "open writer")
	}
	if err = w.Close(ctx); err != nil {
		return nil, errors.Wrap(err, "close writer")
	}
	return partDelRead(ctx, db)
}

// partDelSwitch calls nudge, moves clock past the switch interval, and waits until the
// state takes the parts of the next head of the DB that logs to h.
func partDelSwitch(h *heads, clock *timetestutil.Clock, nudge func()) {
	GinkgoHelper()
	// A switch that a clock move asked for while the log held no entry goes on at the
	// nudge, so the head that it writes counts as new.
	before := h.count()
	nudge()
	Eventually(clock.Pending).Should(BeNumerically(">", 0))
	clock.Advance(25 * time.Hour)
	Eventually(h.count).Should(BeNumerically(">", before))
}

type partDelImage struct {
	strict, lossy *fault.FS
	// acked is true for an image taken after the delete returned.
	acked bool
}

// partDelImages takes a strict and a lossy crash image of disk after each call that
// changes it, while armed.
type partDelImages struct {
	mu    sync.Mutex
	disk  *fault.FS
	armed bool
	acked bool
	list  []partDelImage
	err   error
}

func (im *partDelImages) set(armed, acked bool) {
	im.mu.Lock()
	defer im.mu.Unlock()
	im.armed, im.acked = armed, acked
}

func (im *partDelImages) take() {
	im.mu.Lock()
	defer im.mu.Unlock()
	if !im.armed || im.err != nil {
		return
	}
	strict, lossy, err := crashPair(im.disk, uint64(len(im.list))+1)
	if err != nil {
		im.err = err
		return
	}
	im.list = append(
		im.list,
		partDelImage{strict: strict, lossy: lossy, acked: im.acked},
	)
}

type partDelFS struct {
	xfs.FS
	im *partDelImages
}

func (f *partDelFS) Open(name string, flag int) (xfs.File, error) {
	h, err := f.FS.Open(name, flag)
	if flag&os.O_CREATE != 0 {
		f.im.take()
	}
	if err != nil {
		return h, err
	}
	return &partDelFile{File: h, im: f.im}, nil
}

func (f *partDelFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return sub, err
	}
	f.im.take()
	return &partDelFS{FS: sub, im: f.im}, nil
}

func (f *partDelFS) Remove(name string) error {
	err := f.FS.Remove(name)
	f.im.take()
	return err
}

func (f *partDelFS) Rename(oldPath, newPath string) error {
	err := f.FS.Rename(oldPath, newPath)
	f.im.take()
	return err
}

func (f *partDelFS) SyncDir(name string) error {
	err := f.FS.SyncDir(name)
	f.im.take()
	return err
}

type partDelFile struct {
	xfs.File
	im *partDelImages
}

func (f *partDelFile) Write(p []byte) (int, error) {
	n, err := f.File.Write(p)
	f.im.take()
	return n, err
}

func (f *partDelFile) WriteAt(p []byte, off int64) (int, error) {
	n, err := f.File.WriteAt(p, off)
	f.im.take()
	return n, err
}

func (f *partDelFile) Truncate(size int64) error {
	err := f.File.Truncate(size)
	f.im.take()
	return err
}

func (f *partDelFile) Sync() error {
	err := f.File.Sync()
	f.im.take()
	return err
}

var _ = Describe("Check: a crash from a delete over parted segments to the next head",
	func() {
		DescribeTable(
			"Should never read a deleted sample again, and read each other sample",
			func(ctx SpecContext, sizeCap telem.Size) {
				disk := MustSucceed(fault.New(fault.Config{}))
				im := &partDelImages{disk: disk}
				clock := timetestutil.NewClock(time.Unix(1_000_000, 0))
				fs := &partDelFS{FS: disk, im: im}
				watch, taken := watchHeads()
				db := MustSucceed(partDelOpen(ctx, fs, clock, sizeCap, watch))
				stop := StartRun(db.Run)
				keys := []cesium.ChannelKey{partDelIndex, partDelData}
				nudges := 0
				nudge := func() {
					GinkgoHelper()
					nudges++
					stamp := telem.TimeStamp(10_000+nudges) * telem.SecondTS
					w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Channels: []cesium.ChannelKey{partDelNudge},
						Clock:    partDelNudge,
						Start:    stamp,
						Types:    partDelTypes,
					}))
					MustSucceed2(w.Write(ctx, telem.MultiFrame(
						[]cesium.ChannelKey{partDelNudge},
						[]telem.Series{telem.NewSeries([]telem.TimeStamp{stamp})},
					), nil))
					MustSucceed2(w.Commit(ctx, nil))
					Expect(w.Close(ctx)).To(Succeed())
				}
				partDelWrite(ctx, db, partDelTypes)
				partDelSwitch(taken, clock, nudge)
				partDelSwitch(taken, clock, nudge)
				_, parts := partedNewest(disk)
				Expect(parts).To(BeNumerically(">", 0), "parts after two switches")
				all := partDelValues(telem.TimeRange{})
				Expect(partDelRead(ctx, db)).To(Equal(all))

				// The delete trims the tail of commit 1 and the head of commit 4, and
				// takes out commits 2 and 3.
				cut := telem.NewRangeSeconds(205, 505)
				rest := partDelValues(cut)
				im.set(true, false)
				Expect(db.DeleteTimeRange(ctx, keys, nil, cut)).To(Succeed())
				im.set(true, true)
				Expect(partDelRead(ctx, db)).To(Equal(rest), "a read after the delete")
				partDelSwitch(taken, clock, nudge)
				Expect(
					partDelRead(ctx, db),
				).To(Equal(rest), "a read after the next head")
				im.set(false, true)
				stop()
				Expect(db.Close(ctx)).To(Succeed())
				Expect(partDelRecover(ctx, disk, sizeCap)).
					To(Equal(rest), "a read after a reopen")

				Expect(im.err).ToNot(HaveOccurred())
				Expect(len(im.list)).To(BeNumerically(">", 10), "crash images")
				var failures []string
				for i, img := range im.list {
					for _, kind := range []string{"strict", "lossy"} {
						image := img.strict
						if kind == "lossy" {
							image = img.lossy
						}
						got, err := partDelRecover(ctx, image, sizeCap)
						switch {
						case err != nil:
							failures = append(failures,
								fmt.Sprintf("%s image %d: %v", kind, i, err))
						case slices.Equal(got, rest):
						case !img.acked && slices.Equal(got, all):
						default:
							failures = append(failures, fmt.Sprintf(
								"%s image %d, delete returned %v: %v",
								kind,
								i,
								img.acked,
								got,
							))
						}
					}
					im.list[i] = partDelImage{}
				}
				Expect(failures).To(BeEmpty())
			},
			Entry("segments of three commits", 200*telem.Byte),
			Entry("a segment for each commit", 1*telem.Byte),
		)
	})
