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
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// publishCounts holds the samples of the index and of each data channel that a read in
// a history handler found before the domain at 30 s.
type publishCounts struct{ stamps, data, data2 int64 }

// finishes runs f in a goroutine and reports whether it returns within two seconds. The
// returned channel closes when f returns.
func finishes(f func()) (<-chan struct{}, bool) {
	done := make(chan struct{})
	go func() {
		defer GinkgoRecover()
		defer close(done)
		f()
	}()
	select {
	case <-done:
		return done, true
	case <-time.After(2 * time.Second):
		return done, false
	}
}

var _ = Describe("Check: the publish of the index before the data commits of a "+
	"stream-only group", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			var (
				db                 *cesium.DB
				index, data, data2 cesium.ChannelKey
				// mu guards seen and blocked, which the history handler of setup
				// fills.
				mu      sync.Mutex
				seen    []publishCounts
				blocked int
			)
			BeforeEach(func() {
				DeferCleanup(func() { db = nil })
			})
			keys := func() []cesium.ChannelKey {
				return []cesium.ChannelKey{index, data, data2}
			}
			open := func(
				ctx SpecContext,
				unstored bool,
				start telem.TimeStamp,
			) *cesium.Writer {
				GinkgoHelper()
				return MustOpenContext(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys(),
					Clock:    index,
					Start:    start,
					Unstored: unstored,
				}))
			}
			// write writes the stamp at second s through w, with v in the data
			// channel and 10 * v in the second data channel.
			write := func(ctx SpecContext, w *cesium.Writer, s telem.TimeStamp, v int64) {
				GinkgoHelper()
				MustSucceed2(w.Write(ctx, telem.MultiFrame(keys(), []telem.Series{
					telem.NewSeriesSecondsTSV(s),
					telem.NewSeriesV(v),
					telem.NewSeriesV(10 * v),
				}), nil))
			}
			commit := func(ctx SpecContext, w *cesium.Writer) telem.TimeStamp {
				GinkgoHelper()
				end, skipped := MustSucceed2(w.Commit(ctx, nil))
				Expect(skipped).To(BeFalse())
				return end
			}
			// before reads each channel before the domain at 30 s.
			before := func(ctx context.Context) cesium.Frame {
				return MustSucceed(db.Read(
					ctx,
					telem.TimeRange{
						Start: 10 * telem.SecondTS,
						End:   30 * telem.SecondTS,
					},
					keys()...,
				))
			}
			// setup opens the database, stores one sample in a domain at 30 s, so that
			// each commit before it changes history, and reads each channel in every
			// history handler call after that.
			setup := func(ctx SpecContext, opts ...cesium.Option) {
				GinkgoHelper()
				db = mustOpenDBOnFS(ctx, openFS(), opts...)
				index = GenerateChannelKey()
				data, data2 = GenerateChannelKey(), GenerateChannelKey()
				Expect(db.CreateChannel(
					ctx,
					cesium.Channel{
						Key:      index,
						IsIndex:  true,
						DataType: telem.TimestampT,
					},
					cesium.Channel{Key: data, Index: index, DataType: telem.Int64T},
					cesium.Channel{Key: data2, Index: index, DataType: telem.Int64T},
				)).To(Succeed())
				later := open(ctx, false, 30*telem.SecondTS)
				write(ctx, later, 30, 9)
				commit(ctx, later)
				Expect(later.Close(ctx)).To(Succeed())
				mu.Lock()
				seen, blocked = nil, 0
				mu.Unlock()
				DeferCleanup(db.OnHistoryChange(
					func(ctx context.Context, _ cesium.HistoryChange) {
						var got publishCounts
						if _, ok := finishes(func() {
							fr := before(ctx)
							got = publishCounts{
								stamps: fr.Get(index).Len(),
								data:   fr.Get(data).Len(),
								data2:  fr.Get(data2).Len(),
							}
						}); !ok {
							mu.Lock()
							blocked++
							mu.Unlock()
							return
						}
						mu.Lock()
						seen = append(seen, got)
						mu.Unlock()
					},
				))
			}
			// expectPublishOrder expects that no read in a history handler waited for
			// the commit, and that none found a sample of a data channel with no stamp.
			expectPublishOrder := func() {
				GinkgoHelper()
				mu.Lock()
				defer mu.Unlock()
				Expect(blocked).To(BeZero(), "reads in a history handler that waited")
				Expect(seen).ToNot(BeEmpty())
				for _, c := range seen {
					Expect(c.data).To(BeNumerically("<=", c.stamps))
					Expect(c.data2).To(BeNumerically("<=", c.stamps))
				}
			}
			// expectStored expects the stamps at seconds and the values of the data
			// channels before 30 s, and expects each data channel to keep one series
			// for each series of stamps, with the same time range and length.
			expectStored := func(
				ctx SpecContext,
				seconds []telem.TimeStamp,
				values []int64,
			) {
				GinkgoHelper()
				fr := before(ctx)
				stamps := fr.Get(index)
				Expect(stamps.Series).ToNot(BeEmpty(), "the stamps")
				got := make([]telem.TimeStamp, 0, stamps.Len())
				for _, s := range stamps.Series {
					got = append(got, s.Unmarshal[telem.TimeStamp]()...)
				}
				want := make([]telem.TimeStamp, len(seconds))
				tens := make([]int64, len(values))
				for i, s := range seconds {
					want[i] = s * telem.SecondTS
				}
				for i, v := range values {
					tens[i] = 10 * v
				}
				Expect(got).To(Equal(want))
				for name, c := range map[string]struct {
					key  cesium.ChannelKey
					want []int64
				}{
					"the data channel":        {key: data, want: values},
					"the second data channel": {key: data2, want: tens},
				} {
					stored := fr.Get(c.key)
					Expect(stored.Series).To(HaveLen(len(stamps.Series)), name)
					var got []int64
					for i, s := range stored.Series {
						Expect(s.TimeRange).To(Equal(stamps.Series[i].TimeRange), name)
						Expect(s.Len()).To(Equal(stamps.Series[i].Len()), name)
						got = append(got, s.Unmarshal[int64]()...)
					}
					Expect(got).To(Equal(c.want), name)
				}
			}

			DescribeTable(
				"Should call a history handler after a stream-only commit releases its "+
					"locks, so that the handler can commit another writer of the index",
				func(ctx SpecContext, opts ...cesium.Option) {
					setup(ctx, opts...)
					s, u := open(
						ctx,
						false,
						10*telem.SecondTS,
					), open(
						ctx,
						true,
						10*telem.SecondTS,
					)
					write(ctx, s, 10, 1)
					write(ctx, u, 12, 2)
					var (
						// ran is true once the handler commits the storing writer. The
						// commit's own history changes return at once.
						ran  atomic.Bool
						fast bool
						done <-chan struct{}
						err  error
					)
					DeferCleanup(db.OnHistoryChange(
						func(context.Context, cesium.HistoryChange) {
							if !ran.CompareAndSwap(false, true) {
								return
							}
							done, fast = finishes(func() {
								_, _, err = s.Commit(ctx, nil)
							})
						},
					))
					Expect(commit(ctx, u)).To(Equal(12*telem.SecondTS + 1))
					Expect(ran.Load()).To(BeTrue())
					Eventually(done).Should(BeClosed())
					Expect(err).ToNot(HaveOccurred())
					Expect(fast).To(
						BeTrue(),
						"the commit of the storing writer waited for the history handler",
					)
					Expect(u.Close(ctx)).To(Succeed())
					Expect(s.Close(ctx)).To(Succeed())
					expectStored(ctx, []telem.TimeStamp{10}, []int64{1})
					expectPublishOrder()
				},
				Entry("on the old layout"),
			)

			DescribeTable(
				"Should store the samples of the storing writer behind its stamps when "+
					"two stream-only writers commit between its writes",
				func(ctx SpecContext, opts ...cesium.Option) {
					setup(ctx, opts...)
					s := open(ctx, false, 10*telem.SecondTS)
					u1, u2 := open(
						ctx,
						true,
						10*telem.SecondTS,
					), open(
						ctx,
						true,
						10*telem.SecondTS,
					)
					write(ctx, s, 10, 1)
					write(ctx, u1, 11, 2)
					write(ctx, u2, 12, 3)
					Expect(commit(ctx, u1)).To(Equal(11*telem.SecondTS + 1))
					Expect(commit(ctx, u2)).To(Equal(12*telem.SecondTS + 1))
					write(ctx, s, 13, 4)
					Expect(commit(ctx, s)).To(Equal(13*telem.SecondTS + 1))
					Expect(u1.Close(ctx)).To(Succeed())
					Expect(u2.Close(ctx)).To(Succeed())
					Expect(s.Close(ctx)).To(Succeed())
					expectStored(ctx, []telem.TimeStamp{10, 13}, []int64{1, 4})
					expectPublishOrder()
				},
				Entry("on the old layout"),
				Entry("on the pointer log", cesium.WithPointerLog()),
			)
		})
	}
})
