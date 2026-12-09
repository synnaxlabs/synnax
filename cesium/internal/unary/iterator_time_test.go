// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package unary_test

import (
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/channel"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/internal/unary"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// readCountFS counts the ReadAt calls on the files that it opens.
type readCountFS struct {
	xfs.FS
	reads *atomic.Int64
}

func (f readCountFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	return readCountFile{File: file, reads: f.reads}, nil
}

func (f readCountFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return readCountFS{FS: sub, reads: f.reads}, nil
}

type readCountFile struct {
	xfs.File
	reads *atomic.Int64
}

func (f readCountFile) ReadAt(p []byte, off int64) (int, error) {
	f.reads.Add(1)
	return f.File.ReadAt(p, off)
}

var _ = Describe("Timed iteration", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			var (
				clockReads           atomic.Int64
				indexDB, data, other *unary.DB
				stamps               []telem.TimeStamp
			)
			BeforeEach(func(ctx SpecContext) {
				clockReads.Store(0)
				fs := openFS()
				indexKey := GenerateChannelKey()
				indexDB = MustOpen(unary.Open(ctx, unary.Config{
					FS: readCountFS{
						FS:    MustSucceed(fs.Sub("index")),
						reads: &clockReads,
					},
					Channel: channel.Channel{
						Key:      indexKey,
						DataType: telem.TimestampT,
						IsIndex:  true,
						Index:    indexKey,
					},
				}))
				openData := func(dir string) *unary.DB {
					GinkgoHelper()
					db := MustOpen(unary.Open(ctx, unary.Config{
						FS: MustSucceed(fs.Sub(dir)),
						Channel: channel.Channel{
							Key:      GenerateChannelKey(),
							DataType: telem.Int64T,
							Index:    indexKey,
						},
					}))
					db.SetIndex(indexDB.Index())
					return db
				}
				data, other = openData("data"), openData("other")
				stamps = make([]telem.TimeStamp, 12)
				values := make([]int64, len(stamps))
				for i := range stamps {
					stamps[i] = telem.TimeStamp(10+i) * telem.SecondTS
					values[i] = int64(i)
				}
				Expect(unary.Write(ctx, indexDB, stamps[0], telem.NewSeries(stamps))).
					To(Succeed())
				for _, db := range []*unary.DB{data, other} {
					Expect(unary.Write(ctx, db, stamps[0], telem.NewSeries(values))).
						To(Succeed())
				}
			})

			// readTimed reads db in one Next with cfg over every sample, and returns
			// the data and the stamps that the read gives.
			readTimed := func(
				ctx SpecContext,
				db *unary.DB,
				cfg unary.IteratorConfig,
			) (channel.Frame, channel.Frame) {
				GinkgoHelper()
				iter := MustOpen(db.OpenIterator(
					unary.IterRange(telem.TimeRangeMax),
					cfg,
				))
				Expect(iter.SeekFirst(ctx)).To(BeTrue())
				Expect(iter.Next(ctx, telem.TimeSpan(1e6)*telem.Second)).To(BeTrue())
				return iter.Value(), iter.Time()
			}

			It("Should give the stamps of each series of a timed read under the key "+
				"of its clock", func(ctx SpecContext) {
				fr, time := readTimed(ctx, data, unary.IteratorConfig{Timed: true})
				Expect(time.KeysSlice()).To(Equal([]channel.Key{indexDB.Channel().Key}))
				s := time.SeriesAt(0)
				Expect(s.Unmarshal[telem.TimeStamp]()).To(Equal(stamps))
				Expect(s.Clock).To(Equal(indexDB.Channel().Key))
				Expect(s.AlignmentBounds()).To(Equal(fr.SeriesAt(0).AlignmentBounds()))
				Expect(s.TimeRange).To(Equal(fr.SeriesAt(0).TimeRange))
			})

			It("Should give no stamps for a read that is not timed", func(
				ctx SpecContext,
			) {
				fr, time := readTimed(ctx, data, unary.IteratorConfig{})
				Expect(fr.Empty()).To(BeFalse())
				Expect(time.Empty()).To(BeTrue())
			})

			It("Should give the stamps of a stride at the alignments of its data", func(
				ctx SpecContext,
			) {
				fr, time := readTimed(ctx, data, unary.IteratorConfig{
					Timed: true,
					Reduction: telem.Reduction{
						Variant: telem.StrideReduction{Factor: 5},
					},
				})
				s := time.SeriesAt(0)
				Expect(s.Unmarshal[telem.TimeStamp]()).To(Equal([]telem.TimeStamp{
					stamps[0], stamps[5], stamps[10],
				}))
				Expect(s.Multiple()).To(Equal(uint32(5)))
				Expect(s.AlignmentBounds()).To(Equal(fr.SeriesAt(0).AlignmentBounds()))
			})

			It("Should give the stamps of a backward read", func(ctx SpecContext) {
				iter := MustOpen(data.OpenIterator(
					unary.IterRange(telem.TimeRangeMax),
					unary.IteratorConfig{Timed: true},
				))
				Expect(iter.SeekLast(ctx)).To(BeTrue())
				Expect(iter.Prev(ctx, 4*telem.Second)).To(BeTrue())
				Expect(iter.Time().SeriesAt(0).Unmarshal[telem.TimeStamp]()).
					To(Equal(stamps[8:]))
				Expect(iter.Time().SeriesAt(0).AlignmentBounds()).
					To(Equal(iter.Value().SeriesAt(0).AlignmentBounds()))
			})

			Describe("StampCache", func() {
				It("Should read the stamps of a segment of a shared clock once for "+
					"timed reads that share it", func(ctx SpecContext) {
					clockReads.Store(0)
					readTimed(ctx, other, unary.IteratorConfig{})
					untimed := clockReads.Swap(0)
					cache := unary.NewStampCache()
					cfg := unary.IteratorConfig{Timed: true, Stamps: cache}
					_, first := readTimed(ctx, data, cfg)
					Expect(clockReads.Swap(0)).To(BeNumerically(">", untimed))
					_, second := readTimed(ctx, other, cfg)
					Expect(clockReads.Swap(0)).To(Equal(untimed))
					Expect(second.SeriesAt(0).Data).To(Equal(first.SeriesAt(0).Data))
				})

				It("Should read the stamps again after a Reset", func(
					ctx SpecContext,
				) {
					clockReads.Store(0)
					readTimed(ctx, other, unary.IteratorConfig{})
					untimed := clockReads.Swap(0)
					cache := unary.NewStampCache()
					cfg := unary.IteratorConfig{Timed: true, Stamps: cache}
					readTimed(ctx, data, cfg)
					clockReads.Store(0)
					cache.Reset()
					_, time := readTimed(ctx, other, cfg)
					Expect(clockReads.Load()).To(BeNumerically(">", untimed))
					Expect(time.SeriesAt(0).Unmarshal[telem.TimeStamp]()).
						To(Equal(stamps))
				})

				It("Should do nothing on a Reset of a nil cache", func() {
					var cache *unary.StampCache
					Expect(cache.Reset).ToNot(Panic())
				})
			})
		})
	}
})
