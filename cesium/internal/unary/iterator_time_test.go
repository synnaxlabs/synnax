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
	"context"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/index"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/internal/unary"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

// failSeekSource fails each seek of a cursor that opens in bounds, as a failed part
// read does.
type failSeekSource struct {
	*domain.DB
	bounds telem.TimeRange
}

func (s failSeekSource) OpenCursor(cfg domain.IteratorConfig) domain.Cursor {
	if cfg.Bounds != s.bounds {
		return s.DB.OpenCursor(cfg)
	}
	return domain.NewCursor(failSeekRanges{s.OpenIterator(cfg)}, cfg.Bounds)
}

type failSeekRanges struct{ *domain.Iterator }

func (failSeekRanges) SeekGE(context.Context, telem.TimeStamp) bool { return false }

func (failSeekRanges) Error() error { return ErrFault }

func (r failSeekRanges) Close() error {
	return errors.Combine(ErrFault, r.Iterator.Close())
}

var _ = Describe("Timed iteration", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			var (
				clock                *Recorder
				indexDB, data, other *unary.DB
				stamps               []telem.TimeStamp
				openData             func(dir string, dt telem.DataType) *unary.DB
			)
			BeforeEach(func(ctx SpecContext) {
				fs := openFS()
				clock = NewRecorder(MustSucceed(fs.Sub("index")))
				indexKey := GenerateChannelKey()
				indexDB = MustOpen(unary.Open(ctx, unary.Config{
					FS: clock,
					Channel: channel.Channel{
						Key:      indexKey,
						DataType: telem.TimestampT,
						IsIndex:  true,
						Index:    indexKey,
					},
				}))
				openData = func(dir string, dt telem.DataType) *unary.DB {
					GinkgoHelper()
					db := MustOpen(unary.Open(ctx, unary.Config{
						FS: MustSucceed(fs.Sub(dir)),
						Channel: channel.Channel{
							Key:      GenerateChannelKey(),
							DataType: dt,
							Index:    indexKey,
						},
					}))
					db.SetIndex(indexDB.Index())
					return db
				}
				data, other = openData(
					"data",
					telem.Int64T,
				), openData(
					"other",
					telem.Int64T,
				)
				stamps = make([]telem.TimeStamp, 12)
				values := make([]int64, len(stamps))
				for i := range stamps {
					stamps[i] = telem.TimeStamp(10+i) * telem.SecondTS
					values[i] = int64(i)
				}
				Expect(WriteUnary(ctx, indexDB, stamps[0], telem.NewSeries(stamps))).
					To(Succeed())
				for _, db := range []*unary.DB{data, other} {
					Expect(WriteUnary(ctx, db, stamps[0], telem.NewSeries(values))).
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
					unary.IteratorConfig{Bounds: telem.TimeRangeMax},
					cfg,
				))
				Expect(iter.SeekFirst(ctx)).To(BeTrue())
				Expect(iter.Next(ctx, telem.TimeSpan(1e6)*telem.Second)).To(BeTrue())
				return iter.Value(), iter.Time()
			}

			// readTimedBack reads db as readTimed does, from the last sample back.
			readTimedBack := func(
				ctx SpecContext,
				db *unary.DB,
				cfg unary.IteratorConfig,
			) (channel.Frame, channel.Frame) {
				GinkgoHelper()
				iter := MustOpen(db.OpenIterator(
					unary.IteratorConfig{Bounds: telem.TimeRangeMax},
					cfg,
				))
				Expect(iter.SeekLast(ctx)).To(BeTrue())
				Expect(iter.Prev(ctx, telem.TimeSpan(1e6)*telem.Second)).To(BeTrue())
				return iter.Value(), iter.Time()
			}

			// clockReads returns the reads of the clock since its last call.
			clockReads := func() int {
				n := clock.Count(MatchOp(OpReadAt))
				clock.Reset()
				return n
			}

			It("Should give the stamps of each series of a timed read under the key "+
				"of its clock", func(ctx SpecContext) {
				fr, time := readTimed(ctx, data, unary.IteratorConfig{Timed: true})
				Expect(time.KeysSlice()).To(Equal([]channel.Key{indexDB.Channel().Key}))
				s := SeriesAt(time, 0)
				Expect(s.Unmarshal[telem.TimeStamp]()).To(Equal(stamps))
				Expect(s.Clock).To(Equal(indexDB.Channel().Key))
				Expect(s.AlignmentBounds()).To(Equal(SeriesAt(fr, 0).AlignmentBounds()))
				Expect(s.TimeRange).To(Equal(SeriesAt(fr, 0).TimeRange))
			})

			It("Should return the error of a clock that fails after its segments load",
				func(ctx SpecContext) {
					idx := indexDB.Index()
					source, ok := idx.DB.(*domain.DB)
					Expect(ok).To(BeTrue())
					data.SetIndex(&index.Domain{
						DB: failSeekSource{
							DB:     source,
							bounds: stamps[0].Range(stamps[len(stamps)-1] + 1),
						},
						Channel: idx.Channel,
					})
					iter := MustSucceed(data.OpenIterator(
						unary.IterRange(telem.TimeRangeMax),
						unary.IteratorConfig{Timed: true},
					))
					Expect(iter.SeekFirst(ctx)).To(BeTrue())
					iter.Next(ctx, telem.TimeSpan(1e6)*telem.Second)
					Expect(iter.Error()).To(MatchError(ErrFault))
					Expect(iter.Close()).To(MatchError(ErrFault))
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
				s := SeriesAt(time, 0)
				Expect(s.Unmarshal[telem.TimeStamp]()).To(Equal([]telem.TimeStamp{
					stamps[0], stamps[5], stamps[10],
				}))
				Expect(s.Multiple()).To(Equal(uint32(5)))
				Expect(s.AlignmentBounds()).To(Equal(SeriesAt(fr, 0).AlignmentBounds()))
			})

			It("Should give the stamps of a backward read", func(ctx SpecContext) {
				iter := MustOpen(data.OpenIterator(
					unary.IteratorConfig{Bounds: telem.TimeRangeMax},
					unary.IteratorConfig{Timed: true},
				))
				Expect(iter.SeekLast(ctx)).To(BeTrue())
				Expect(iter.Prev(ctx, 4*telem.Second)).To(BeTrue())
				Expect(SeriesAt(iter.Time(), 0).Unmarshal[telem.TimeStamp]()).
					To(Equal(stamps[8:]))
				Expect(SeriesAt(iter.Time(), 0).AlignmentBounds()).
					To(Equal(SeriesAt(iter.Value(), 0).AlignmentBounds()))
			})

			DescribeTable(
				"Should give each reduced point the stamp of the clock's samples "+
					"in its group",
				func(
					ctx SpecContext,
					read func(
						SpecContext,
						*unary.DB,
						unary.IteratorConfig,
					) (channel.Frame, channel.Frame),
					spans ...[2]int,
				) {
					db := openData("spans", telem.Float64T)
					for _, span := range spans {
						values := make([]float64, 0, span[1]-span[0])
						for i := span[0]; i < span[1]; i++ {
							values = append(
								values,
								float64(stamps[i])/float64(telem.Second),
							)
						}
						Expect(WriteUnary(
							ctx,
							db,
							stamps[span[0]],
							telem.NewSeries(values),
						)).To(Succeed())
					}
					fr, time := read(ctx, db, unary.IteratorConfig{
						Timed: true,
						Reduction: telem.Reduction{Variant: telem.LimitReduction{
							PointLimit:  3,
							Aggregation: telem.AggregationAverage,
						}},
					})
					Expect(time.Count()).To(Equal(fr.Count()))
					for i, s := range fr.SeriesI() {
						held := SeriesAt(time, i)
						Expect(held.AlignmentBounds()).To(Equal(s.AlignmentBounds()))
						got := held.Unmarshal[telem.TimeStamp]()
						Expect(got).To(HaveLen(int(s.Len())))
						size := int(s.Multiple())
						for j, stamp := range got {
							first := int(s.Alignment.SampleIndex()) + j*size
							var sum float64
							for _, ts := range stamps[first : first+size] {
								sum += float64(ts)
							}
							Expect(float64(stamp)).
								To(BeNumerically("~", sum/float64(size), 1))
						}
					}
				},
				Entry(
					"for a group that two domains cut",
					readTimed,
					[2]int{0, 6},
					[2]int{6, 12},
				),
				Entry(
					"for a group that two domains cut, read backward",
					readTimedBack,
					[2]int{0, 6},
					[2]int{6, 12},
				),
				Entry(
					"for a key that starts late in a group",
					readTimed,
					[2]int{3, 12},
				),
				Entry(
					"for a skip inside a group",
					readTimed,
					[2]int{0, 5},
					[2]int{6, 12},
				),
			)

			Describe("StampCache", func() {
				It("Should read the stamps of a segment of a shared clock once for "+
					"timed reads that share it", func(ctx SpecContext) {
					clockReads()
					readTimed(ctx, other, unary.IteratorConfig{})
					untimed := clockReads()
					cache := unary.NewStampCache()
					cfg := unary.IteratorConfig{Timed: true, Stamps: cache}
					_, first := readTimed(ctx, data, cfg)
					Expect(clockReads()).To(BeNumerically(">", untimed))
					_, second := readTimed(ctx, other, cfg)
					Expect(clockReads()).To(Equal(untimed))
					Expect(SeriesAt(second, 0).Data).To(Equal(SeriesAt(first, 0).Data))
				})

				It("Should read the stamps again after a Reset", func(
					ctx SpecContext,
				) {
					clockReads()
					readTimed(ctx, other, unary.IteratorConfig{})
					untimed := clockReads()
					cache := unary.NewStampCache()
					cfg := unary.IteratorConfig{Timed: true, Stamps: cache}
					readTimed(ctx, data, cfg)
					clockReads()
					cache.Reset()
					_, time := readTimed(ctx, other, cfg)
					Expect(clockReads()).To(BeNumerically(">", untimed))
					Expect(SeriesAt(time, 0).Unmarshal[telem.TimeStamp]()).
						To(Equal(stamps))
				})

				It("Should give a timed read the stamps of the clock that its move "+
					"loaded, not those of a read before a rewrite of the clock", func(
					ctx SpecContext,
				) {
					cache := unary.NewStampCache()
					cfg := unary.IteratorConfig{Timed: true, Stamps: cache}
					readTimed(ctx, data, cfg)
					all := stamps[0].Range(stamps[len(stamps)-1] + 1)
					for _, db := range []*unary.DB{other, indexDB} {
						del, release := MustSucceed2(db.OpenDelete(ctx, all))
						MustSucceed(del(ctx))
						release()
					}
					rewritten := append([]telem.TimeStamp(nil), stamps...)
					rewritten[1] = stamps[0] + telem.SecondTS/2
					values := make([]int64, len(stamps))
					for i := range values {
						values[i] = int64(100 + i)
					}
					Expect(WriteUnary(
						ctx,
						indexDB,
						rewritten[0],
						telem.NewSeries(rewritten),
					)).To(Succeed())
					Expect(
						WriteUnary(ctx, other, rewritten[0], telem.NewSeries(values)),
					).
						To(Succeed())
					fr, time := readTimed(ctx, other, cfg)
					Expect(SeriesAt(fr, 0).Unmarshal[int64]()).To(Equal(values))
					Expect(SeriesAt(time, 0).Unmarshal[telem.TimeStamp]()).
						To(Equal(rewritten))
				})

				It("Should do nothing on a Reset of a nil cache", func() {
					var cache *unary.StampCache
					Expect(cache.Reset).ToNot(Panic())
				})

				DescribeTable("Should give a further channel of the clock its stamps "+
					"from the cache with no more allocations than its data", func(
					ctx SpecContext,
					domains int,
					backward, reused bool,
				) {
					if domains > 1 {
						later := make([]telem.TimeStamp, len(stamps))
						for i := range later {
							later[i] = stamps[i] + 20*telem.SecondTS
						}
						Expect(WriteUnary(
							ctx,
							indexDB,
							later[0],
							telem.NewSeries(later),
						)).To(Succeed())
						for _, db := range []*unary.DB{data, other} {
							Expect(WriteUnary(
								ctx,
								db,
								later[0],
								telem.NewSeries(make([]int64, len(later))),
							)).To(Succeed())
						}
					}
					read := func(iter *unary.Iterator) bool {
						span := telem.TimeSpan(1e6) * telem.Second
						if backward {
							return iter.SeekLast(ctx) && iter.Prev(ctx, span)
						}
						return iter.SeekFirst(ctx) && iter.Next(ctx, span)
					}
					cache := unary.NewStampCache()
					timed := unary.IteratorConfig{Timed: true, Stamps: cache}
					Expect(read(MustOpen(data.OpenIterator(
						unary.IteratorConfig{Bounds: telem.TimeRangeMax},
						timed,
					)))).To(BeTrue())
					allocs := func(cfg unary.IteratorConfig) float64 {
						GinkgoHelper()
						var (
							iter   *unary.Iterator
							err    error
							ok     bool
							series int
						)
						if reused {
							iter = MustOpen(other.OpenIterator(
								unary.IteratorConfig{Bounds: telem.TimeRangeMax},
								cfg,
							))
						}
						n := testing.AllocsPerRun(20, func() {
							if !reused {
								if iter, err = other.OpenIterator(
									unary.IteratorConfig{Bounds: telem.TimeRangeMax},
									cfg,
								); err != nil {
									return
								}
							}
							ok = read(iter)
							series = iter.Value().Count()
							if !reused {
								err = iter.Close()
							}
						})
						Expect(err).ToNot(HaveOccurred())
						Expect(ok).To(BeTrue())
						Expect(series).To(Equal(domains))
						return n
					}
					Expect(allocs(timed)).To(BeNumerically(
						"<=",
						allocs(unary.IteratorConfig{}),
					))
				},
					Entry("for a read of one domain", 1, false, false),
					Entry("for a backward read of one domain", 1, true, false),
					Entry("for reads of two domains by one iterator", 2, false, true),
					Entry(
						"for backward reads of two domains by one iterator",
						2,
						true,
						true,
					),
				)
			})
		})
	}
})
