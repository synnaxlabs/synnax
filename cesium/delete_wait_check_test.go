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
	"math/rand/v2"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// segReadHold holds the first read of a segment file after arm, until unhold.
type segReadHold struct {
	held    chan struct{}
	release chan struct{}
	once    sync.Once
	mu      sync.Mutex
	armed   bool
}

func newSegReadHold() *segReadHold {
	return &segReadHold{held: make(chan struct{}), release: make(chan struct{})}
}

func (h *segReadHold) arm() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.armed = true
}

func (h *segReadHold) wait() {
	h.mu.Lock()
	armed := h.armed
	h.armed = false
	h.mu.Unlock()
	if armed {
		close(h.held)
		<-h.release
	}
}

func (h *segReadHold) unhold() { h.once.Do(func() { close(h.release) }) }

type segReadHoldFS struct {
	xfs.FS
	h *segReadHold
}

func (f segReadHoldFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return segReadHoldFS{FS: sub, h: f.h}, nil
}

func (f segReadHoldFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	if !strings.HasSuffix(name, ".seg") {
		return file, nil
	}
	return segReadHoldFile{File: file, h: f.h}, nil
}

type segReadHoldFile struct {
	xfs.File
	h *segReadHold
}

func (f segReadHoldFile) ReadAt(p []byte, off int64) (int, error) {
	f.h.wait()
	return f.File.ReadAt(p, off)
}

// waitCheckOpen opens and runs a database on fs. It returns the database and a
// function that stops and closes it once, which a DeferCleanup also calls.
func waitCheckOpen(ctx context.Context, fs xfs.FS) (*cesium.DB, func()) {
	GinkgoHelper()
	db := MustSucceed(cesium.Open(
		ctx,
		"",
		cesium.WithFS(fs), heldIdentity(fs),
		cesium.WithPointerLog(),
		cesium.WithLogFileSize(minLogFileSize),
		cesium.WithRandom(rand.NewPCG(1, 2)),
	))
	stop := StartRun(db.Run)
	closeDB := sync.OnceFunc(func() {
		stop()
		Expect(db.Close(ctx)).To(Succeed())
	})
	DeferCleanup(closeDB)
	return db, closeDB
}

// waitCheckWrite commits values to key and seconds to its index.
func waitCheckWrite(
	ctx context.Context,
	db *cesium.DB,
	index, key cesium.ChannelKey,
	values telem.Series,
	seconds ...telem.TimeStamp,
) {
	GinkgoHelper()
	keys := []cesium.ChannelKey{index, key}
	w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: keys,
		Clock:    index,
		Start:    seconds[0] * telem.SecondTS,
		Types: map[cesium.ChannelKey]telem.DataType{
			index: telem.TimestampT,
			key:   values.DataType,
		},
	}))
	MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
		telem.NewSeriesSecondsTSV(seconds...),
		values,
	}), nil))
	MustSucceed2(w.Commit(ctx, nil))
	Expect(w.Close(ctx)).To(Succeed())
}

// waitCheckDelete deletes the seconds from start to end from keys on a goroutine of its
// own, and sends its error.
func waitCheckDelete(
	ctx context.Context,
	db *cesium.DB,
	keys []cesium.ChannelKey,
	start, end telem.TimeStamp,
) <-chan error {
	done := make(chan error, 1)
	tr := telem.TimeRange{Start: start * telem.SecondTS, End: end * telem.SecondTS}
	go func() { done <- db.DeleteTimeRange(ctx, keys, nil, tr) }()
	return done
}

// waitCheckValues returns the int32 or int64 samples of key.
func waitCheckValues(
	ctx context.Context,
	db *cesium.DB,
	key cesium.ChannelKey,
) []int64 {
	GinkgoHelper()
	var out []int64
	for _, s := range MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key).Series {
		if s.DataType == telem.Int32T {
			for _, v := range s.Unmarshal[int32]() {
				out = append(out, int64(v))
			}
		} else {
			out = append(out, s.Unmarshal[int64]()...)
		}
	}
	return out
}

var _ = Describe("Check: a delete in flight on a key", func() {
	const (
		idx   = cesium.ChannelKey(1)
		data  = cesium.ChannelKey(2)
		other = cesium.ChannelKey(3)
		idx2  = cesium.ChannelKey(4)
	)
	var (
		fs      xfs.FS
		hold    *segReadHold
		db      *cesium.DB
		closeDB func()
	)
	// Ginkgo keeps these vars until the suite ends, with the files of the last DB.
	BeforeEach(
		func() { DeferCleanup(func() { fs, hold, db, closeDB = nil, nil, nil, nil }) },
	)
	BeforeEach(func(ctx SpecContext) {
		fs, hold = xfs.NewMem(), newSegReadHold()
		db, closeDB = waitCheckOpen(ctx, segReadHoldFS{FS: fs, h: hold})
		DeferCleanup(hold.unhold)
	})

	DescribeTable("Should cut a key that a channel Delete and a create replaced while "+
		"the delete waited as the new channel, or fail with channel not found",
		func(ctx SpecContext, again testutil.Channel, values telem.Series) {
			waitCheckWrite(ctx, db, idx, other, telem.NewSeries([]int64{10, 11, 12}),
				10, 11, 12)
			// The first delete holds its claim of other at its first segment read.
			hold.arm()
			first := waitCheckDelete(ctx, db, []cesium.ChannelKey{other}, 11, 12)
			Eventually(hold.held).Should(BeClosed())
			// The second delete reads data, which has no samples, then waits for the
			// first on other.
			second := waitCheckDelete(ctx, db, []cesium.ChannelKey{data, other}, 14, 15)
			Consistently(second).
				WithTimeout(200 * time.Millisecond).
				ShouldNot(Receive())
			Expect(db.Delete([]cesium.ChannelKey{data})).To(Succeed())
			Eventually(func() error {
				w, err := db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{again.Index, data},
					Clock:    again.Index,
					Start:    13 * telem.SecondTS,
					Types: testutil.Types(testutil.Channel{
						Key:      again.Index,
						IsIndex:  true,
						DataType: telem.TimestampT,
					}, again),
				})
				if err != nil {
					return err
				}
				return w.Close(ctx)
			}).Should(Succeed())
			waitCheckWrite(ctx, db, again.Index, data, values, 13, 14, 15, 16, 17)
			Expect(second).ToNot(Receive())
			hold.unhold()
			Eventually(first).Should(Receive(BeNil()))
			var err error
			Eventually(second).Should(Receive(&err))
			want := []int64{13, 15, 16, 17}
			if err != nil {
				Expect(err).To(MatchError(cesium.ErrChannelNotFound))
				want = []int64{13, 14, 15, 16, 17}
			}
			Expect(waitCheckValues(ctx, db, data)).To(Equal(want))
			closeDB()
			reopened, _ := waitCheckOpen(ctx, fs)
			Expect(waitCheckValues(ctx, reopened, data)).To(Equal(want))
		},
		Entry(
			"of another data type",
			testutil.Channel{Key: data, Index: idx, DataType: telem.Int32T},
			telem.NewSeries([]int32{13, 14, 15, 16, 17}),
		),
		Entry(
			"on another index",
			testutil.Channel{Key: data, Index: idx2, DataType: telem.Int64T},
			telem.NewSeries([]int64{13, 14, 15, 16, 17}),
		),
	)

	It("Should commit a writer past the range of the delete", func(ctx SpecContext) {
		waitCheckWrite(ctx, db, idx, data, telem.NewSeries([]int64{10, 11, 12, 13}),
			10, 11, 12, 13)
		hold.arm()
		deleted := waitCheckDelete(ctx, db, []cesium.ChannelKey{data}, 11, 12)
		Eventually(hold.held).Should(BeClosed())
		waitCheckWrite(ctx, db, idx, data, telem.NewSeries([]int64{20, 21}), 20, 21)
		hold.unhold()
		Eventually(deleted).Should(Receive(BeNil()))
		Expect(waitCheckValues(ctx, db, data)).To(Equal([]int64{10, 12, 13, 20, 21}))
	})
})
