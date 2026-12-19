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
	"slices"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/index"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: CommitHeld of a data writer beside another holder of its "+
	"region and a later clock", func() {
	for fsName, makeFS := range FileSystems {
		Context("FS: "+fsName, func() {
			var (
				db        *cesium.DB
				idx, data cesium.ChannelKey
				mu        sync.Mutex
				handled   []error
			)
			BeforeEach(func() {
				DeferCleanup(func() { db = nil })
			})
			BeforeEach(func(ctx SpecContext) {
				mu.Lock()
				handled = nil
				mu.Unlock()
				db = mustOpenDBOnFS(
					ctx,
					makeFS(),
					cesium.WithErrorHandler(func(err error) {
						mu.Lock()
						defer mu.Unlock()
						handled = append(handled, err)
					}),
				)
				idx, data = GenerateChannelKey(), GenerateChannelKey()
				createWithIndex(ctx, db, idx, data, telem.Int64T)
			})
			reports := func() []error {
				mu.Lock()
				defer mu.Unlock()
				return slices.Clone(handled)
			}
			expectReports := func(n int) {
				GinkgoHelper()
				Eventually(reports).Should(HaveLen(n))
				Consistently(reports, 250*time.Millisecond).Should(HaveLen(n))
				for _, err := range reports() {
					Expect(err).To(MatchError(index.ErrDiscontinuous))
				}
			}
			read := func(ctx SpecContext) []int64 {
				GinkgoHelper()
				fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
				values := make([]int64, 0, 6)
				for _, s := range fr.Get(data).Series {
					values = append(values, s.Unmarshal[int64]()...)
				}
				return values
			}
			open := func(
				ctx SpecContext,
				key cesium.ChannelKey,
				start int,
			) *cesium.Writer {
				GinkgoHelper()
				return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{key},
					Clock:    idx,
					Start:    telem.TimeStamp(start) * telem.SecondTS,
				}))
			}
			// stamp writes the stamps at each of seconds on the clock writer c, then
			// commits them.
			stamp := func(ctx SpecContext, c *cesium.Writer, seconds ...int) {
				GinkgoHelper()
				stamps := make([]telem.TimeStamp, len(seconds))
				for i, s := range seconds {
					stamps[i] = telem.TimeStamp(s) * telem.SecondTS
				}
				MustSucceed2(c.Write(ctx, telem.UnaryFrame(
					idx,
					telem.NewSeriesV(stamps...),
				), nil))
				MustSucceed2(c.Commit(ctx, nil))
			}
			write := func(ctx SpecContext, w *cesium.Writer, values ...int64) {
				GinkgoHelper()
				MustSucceed2(w.Write(ctx, telem.UnaryFrame(
					data,
					telem.NewSeriesV(values...),
				), nil))
			}
			held := func(ctx SpecContext, w *cesium.Writer) error {
				return w.CommitHeld(ctx, []cesium.ChannelKey{data})
			}

			Context("When another writer holds the region at Close", func() {
				It("Should store the rest that the clock stamps before the last "+
					"holder closes, with no report", func(ctx SpecContext) {
					c, w, v := open(ctx, idx, 10), open(ctx, data, 10),
						open(ctx, data, 10)
					write(ctx, w, 1, 2, 3, 4)
					stamp(ctx, c, 10, 11)
					Expect(held(ctx, w)).To(Succeed())
					Expect(read(ctx)).To(Equal([]int64{1, 2}))
					stamp(ctx, c, 12, 13)
					Expect(w.Close(ctx)).To(Succeed())
					Expect(v.Close(ctx)).To(Succeed())
					Expect(read(ctx)).To(Equal([]int64{1, 2, 3, 4}))
					expectReports(0)
					Expect(c.Close(ctx)).To(Succeed())
				})

				It("Should report the rest once when the clock never stamps it",
					func(ctx SpecContext) {
						c, w, v := open(ctx, idx, 10), open(ctx, data, 10),
							open(ctx, data, 10)
						write(ctx, w, 1, 2, 3, 4)
						stamp(ctx, c, 10, 11)
						Expect(held(ctx, w)).To(Succeed())
						Expect(w.Close(ctx)).To(Succeed())
						Expect(v.Close(ctx)).To(Succeed())
						Expect(read(ctx)).To(Equal([]int64{1, 2}))
						expectReports(1)
						Expect(c.Close(ctx)).To(Succeed())
					},
				)

				It("Should store the rest once when the other holder commits it "+
					"before Close", func(ctx SpecContext) {
					c, w, v := open(ctx, idx, 10), open(ctx, data, 10),
						open(ctx, data, 10)
					write(ctx, w, 1, 2, 3, 4)
					stamp(ctx, c, 10, 11)
					Expect(held(ctx, w)).To(Succeed())
					write(ctx, v, 5, 6)
					stamp(ctx, c, 12, 13, 14, 15)
					MustSucceed2(v.Commit(ctx, nil))
					Expect(read(ctx)).To(Equal([]int64{1, 2, 3, 4, 5, 6}))
					Expect(w.Close(ctx)).To(Succeed())
					Expect(v.Close(ctx)).To(Succeed())
					Expect(read(ctx)).To(Equal([]int64{1, 2, 3, 4, 5, 6}))
					expectReports(0)
					Expect(c.Close(ctx)).To(Succeed())
				})

				It("Should store the rest at a commit of the other holder after "+
					"the writer closes", func(ctx SpecContext) {
					c, w, v := open(ctx, idx, 10), open(ctx, data, 10),
						open(ctx, data, 10)
					write(ctx, w, 1, 2, 3, 4)
					stamp(ctx, c, 10, 11)
					Expect(held(ctx, w)).To(Succeed())
					Expect(w.Close(ctx)).To(Succeed())
					write(ctx, v, 5, 6)
					stamp(ctx, c, 12, 13, 14, 15)
					MustSucceed2(v.Commit(ctx, nil))
					Expect(v.Close(ctx)).To(Succeed())
					Expect(read(ctx)).To(Equal([]int64{1, 2, 3, 4, 5, 6}))
					expectReports(0)
					Expect(c.Close(ctx)).To(Succeed())
				})
			})

			Context("When the clock stamps after the held commit", func() {
				It("Should store the rest at a second CommitHeld",
					func(ctx SpecContext) {
						c, w := open(ctx, idx, 10), open(ctx, data, 10)
						write(ctx, w, 1, 2, 3, 4)
						stamp(ctx, c, 10, 11)
						Expect(held(ctx, w)).To(Succeed())
						stamp(ctx, c, 12, 13)
						Expect(held(ctx, w)).To(Succeed())
						Expect(read(ctx)).To(Equal([]int64{1, 2, 3, 4}))
						Expect(w.Close(ctx)).To(Succeed())
						expectReports(0)
						Expect(c.Close(ctx)).To(Succeed())
					},
				)

				It("Should store the rest at a later Commit", func(ctx SpecContext) {
					c, w := open(ctx, idx, 10), open(ctx, data, 10)
					write(ctx, w, 1, 2, 3, 4)
					stamp(ctx, c, 10, 11)
					Expect(held(ctx, w)).To(Succeed())
					stamp(ctx, c, 12, 13)
					MustSucceed2(w.Commit(ctx, nil))
					Expect(read(ctx)).To(Equal([]int64{1, 2, 3, 4}))
					Expect(w.Close(ctx)).To(Succeed())
					expectReports(0)
					Expect(c.Close(ctx)).To(Succeed())
				})

				It("Should report the rest once, and store no more, when another "+
					"clock writer stamps it in a later domain", func(ctx SpecContext) {
					c, w := open(ctx, idx, 10), open(ctx, data, 10)
					write(ctx, w, 1, 2, 3, 4)
					stamp(ctx, c, 10, 11)
					Expect(c.Close(ctx)).To(Succeed())
					Expect(held(ctx, w)).To(Succeed())
					Expect(read(ctx)).To(Equal([]int64{1, 2}))
					c2 := open(ctx, idx, 12)
					stamp(ctx, c2, 12, 13)
					Expect(w.Close(ctx)).To(Succeed())
					Expect(read(ctx)).To(Equal([]int64{1, 2}))
					expectReports(1)
					Expect(c2.Close(ctx)).To(Succeed())
				})
			})

			Context("When the samples are committed more than once", func() {
				It("Should leave the samples that another holder's commit stored "+
					"first", func(ctx SpecContext) {
					c, w, v := open(ctx, idx, 10), open(ctx, data, 10),
						open(ctx, data, 10)
					write(ctx, w, 1, 2, 3, 4)
					write(ctx, v, 5, 6)
					stamp(ctx, c, 10, 11, 12, 13)
					MustSucceed2(v.Commit(ctx, nil))
					Expect(held(ctx, w)).To(Succeed())
					Expect(read(ctx)).To(Equal([]int64{1, 2, 3, 4}))
					stamp(ctx, c, 14, 15)
					Expect(w.Close(ctx)).To(Succeed())
					Expect(v.Close(ctx)).To(Succeed())
					Expect(read(ctx)).To(Equal([]int64{1, 2, 3, 4, 5, 6}))
					expectReports(0)
					Expect(c.Close(ctx)).To(Succeed())
				})

				It("Should report the rest once after two held commits",
					func(ctx SpecContext) {
						c, w := open(ctx, idx, 10), open(ctx, data, 10)
						write(ctx, w, 1, 2, 3, 4)
						stamp(ctx, c, 10, 11)
						Expect(held(ctx, w)).To(Succeed())
						Expect(held(ctx, w)).To(Succeed())
						Expect(w.Close(ctx)).To(Succeed())
						Expect(read(ctx)).To(Equal([]int64{1, 2}))
						expectReports(1)
						Expect(c.Close(ctx)).To(Succeed())
					},
				)

				It("Should report the rest once after a Commit and a held commit",
					func(ctx SpecContext) {
						c, w := open(ctx, idx, 10), open(ctx, data, 10)
						write(ctx, w, 1, 2, 3, 4)
						stamp(ctx, c, 10, 11)
						MustSucceed2(w.Commit(ctx, nil))
						Expect(held(ctx, w)).To(Succeed())
						Expect(w.Close(ctx)).To(Succeed())
						Expect(read(ctx)).To(Equal([]int64{1, 2}))
						expectReports(1)
						Expect(c.Close(ctx)).To(Succeed())
					},
				)
			})

			Context("When no commit of the clock can stamp the start", func() {
				It("Should fail CommitHeld and store nothing", func(ctx SpecContext) {
					c := open(ctx, idx, 9)
					stamp(ctx, c, 9, 11)
					w := open(ctx, data, 10)
					write(ctx, w, 1, 2)
					Expect(held(ctx, w)).To(MatchError(index.ErrDiscontinuous))
					Expect(read(ctx)).To(BeEmpty())
					Expect(w.Close(ctx)).To(MatchError(index.ErrDiscontinuous))
					Expect(read(ctx)).To(BeEmpty())
					expectReports(0)
					Expect(c.Close(ctx)).To(Succeed())
				})
			})
		})
	}
})
