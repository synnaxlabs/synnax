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
	"sync"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var errNoNextLog = errors.Wrap(syscall.ENOSPC, "no room for log 2")

var _ = Describe("Check: a Sync that the full log refuses", func() {
	const (
		idxA, dataA, idxB, dataB = 1, 2, 3, 4
		// filler is the key of the index whose commits fill the log.
		filler cesium.ChannelKey = 9
	)
	keysA := []cesium.ChannelKey{idxA, dataA}
	keysB := []cesium.ChannelKey{idxB, dataB}
	openDB := func(ctx context.Context, fs xfs.FS) (*cesium.DB, func() error) {
		GinkgoHelper()
		db := MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs), heldIdentity(fs),
			cesium.WithLogFileSize(minLogFileSize),
		))
		return db, GoRun(ctx, db.Run)
	}
	// write writes a sample of keys at each of seconds, with the value of its second,
	// and commits.
	write := func(
		ctx context.Context,
		w *cesium.Writer,
		keys []cesium.ChannelKey,
		seconds ...int64,
	) error {
		stamps := make([]telem.TimeStamp, len(seconds))
		for i, s := range seconds {
			stamps[i] = telem.TimeStamp(s) * telem.SecondTS
		}
		if _, _, err := w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeries(stamps),
			telem.NewSeries(seconds),
		}), nil); err != nil {
			return err
		}
		_, _, err := w.Commit(ctx, nil)
		return err
	}
	// stored returns the values of the data key of keys, after it checks that each has
	// the stamp of its second.
	stored := func(
		ctx context.Context,
		db *cesium.DB,
		keys []cesium.ChannelKey,
	) []int64 {
		GinkgoHelper()
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, keys...))
		stamps := make([]telem.TimeStamp, 0, fr.Get(keys[0]).Len())
		values := make([]int64, 0, fr.Get(keys[1]).Len())
		for _, s := range fr.Get(keys[0]).Series {
			stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
		}
		for _, s := range fr.Get(keys[1]).Series {
			values = append(values, s.Unmarshal[int64]()...)
		}
		Expect(stamps).To(HaveLen(len(values)))
		for i, v := range values {
			Expect(stamps[i]).To(Equal(telem.TimeStamp(v) * telem.SecondTS))
		}
		return values
	}

	It("Should take back the refused commits, and keep the visible commits of "+
		"another writer through the switch to make them durable in the next log",
		func(ctx SpecContext) {
			mem := xfs.NewMem()
			next := make(chan struct{})
			var once sync.Once
			prepare := func() { once.Do(func() { close(next) }) }
			disk := fstestutil.Intercept(mem)
			disk.Add(func(c *fstestutil.Call) bool {
				return c.Op == fstestutil.OpOpen && c.Path == log.Name(2)
			}, func(_ *fstestutil.Call, open func() error) error {
				select {
				case <-next:
					return open()
				default:
					return errNoNextLog
				}
			})
			end := syncedEnd(disk)
			db, stop := openDB(ctx, disk)
			// The open fills log 1 with zeros.
			end.Store(0)
			DeferCleanup(func(ctx SpecContext) {
				Expect(errors.Join(stop(), db.Close(ctx))).To(Succeed())
			})
			DeferCleanup(prepare)
			types := testutil.Types(
				testutil.Channel{
					Key:      idxA,
					IsIndex:  true,
					DataType: telem.TimestampT,
				},
				testutil.Channel{
					Key:      dataA,
					Index:    idxA,
					DataType: telem.Int64T,
				},
				testutil.Channel{
					Key:      idxB,
					IsIndex:  true,
					DataType: telem.TimestampT,
				},
				testutil.Channel{
					Key:      dataB,
					Index:    idxB,
					DataType: telem.Int64T,
				},
			)
			a := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keysA,
				Clock:    idxA,
				Start:    10 * telem.SecondTS,
				Types:    types,
			}))
			Expect(write(ctx, a, keysA, 10, 11)).To(Succeed())
			Expect(a.Sync(ctx)).To(Succeed())
			b := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keysB,
				Clock:    idxB,
				Start:    10 * telem.SecondTS,
				Types:    types,
			}))
			Expect(write(ctx, b, keysB, 10, 11, 12)).To(Succeed())
			Expect(write(ctx, a, keysA, 20, 21)).To(Succeed())
			// Each key of gone holds one sample, so its Delete goes in the log.
			gone := make([]cesium.ChannelKey, 1024)
			goneTypes := testutil.Types(
				testutil.Channel{Key: 99, IsIndex: true, DataType: telem.TimestampT},
			)
			goneSeries := make([]telem.Series, len(gone)+1)
			goneSeries[0] = telem.NewSeriesSecondsTSV(30)
			for i := range gone {
				gone[i] = cesium.ChannelKey(100 + i)
				goneTypes[gone[i]] = telem.Int64T
				goneSeries[i+1] = telem.NewSeriesV[int64](30)
			}
			goneKeys := append([]cesium.ChannelKey{99}, gone...)
			g := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: goneKeys,
				Clock:    99,
				Start:    30 * telem.SecondTS,
				Types:    goneTypes,
			}))
			MustSucceed2(g.Write(ctx, telem.MultiFrame(goneKeys, goneSeries), nil))
			MustSucceed2(g.Commit(ctx, nil))
			Expect(g.Close(ctx)).To(Succeed())
			// The disk has no room for log 2, so the log takes commits past three
			// quarters, up to the delete reserve, then deletes into the reserve, where
			// a Commit does not fit.
			const fence = minLogFileSize - log.DeleteReserve
			Expect(
				fillLog(ctx, db, filler, endsPast(end, fence-4*log.BlockSize)),
			).To(Succeed())
			for i := 0; end.Load() <= fence; i++ {
				Expect(i).To(BeNumerically("<", len(gone)), "keys left to delete")
				Expect(db.Delete(gone[i : i+1])).To(Succeed())
			}
			full := MatchError(
				ContainSubstring("does not fit in log 1: log file is full"),
			)
			Expect(a.Sync(ctx)).To(full)
			Expect(stored(ctx, db, keysA)).To(Equal([]int64{10, 11}))
			Expect(stored(ctx, db, keysB)).To(Equal([]int64{10, 11, 12}))
			Expect(a.Close(ctx)).To(full)
			prepare()
			// A writer of the stamps that A lost commits once the log switches to the
			// next log. Each writer before it fails and takes back its own samples.
			Eventually(func() error {
				c, err := db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keysA,
					Clock:    idxA,
					Start:    20 * telem.SecondTS,
					Types:    types,
				})
				if err != nil {
					return err
				}
				err = write(ctx, c, keysA, 20, 21)
				if err == nil {
					err = c.Sync(ctx)
				}
				return errors.Join(err, c.Close(ctx))
			}).WithTimeout(10 * time.Second).Should(Succeed())
			Expect(b.Sync(ctx)).To(Succeed())
			Expect(b.Close(ctx)).To(Succeed())
			Expect(stored(ctx, db, keysA)).To(Equal([]int64{10, 11, 20, 21}))
			Expect(stored(ctx, db, keysB)).To(Equal([]int64{10, 11, 12}))
			Expect(errors.Join(stop(), db.Close(ctx))).To(Succeed())
			db, stop = openDB(ctx, mem)
			Expect(stored(ctx, db, keysA)).To(Equal([]int64{10, 11, 20, 21}))
			Expect(stored(ctx, db, keysB)).To(Equal([]int64{10, 11, 12}))
		},
	)
})
