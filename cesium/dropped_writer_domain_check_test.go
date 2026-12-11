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
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/index"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the commit of a writer of data after a domain ended", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			const idx, data cesium.ChannelKey = 1, 2
			var (
				db      *cesium.DB
				writers []*cesium.Writer
				mu      sync.Mutex
				handled []error
			)
			reports := func() []error {
				mu.Lock()
				defer mu.Unlock()
				return slices.Clone(handled)
			}
			// held returns the reports of samples that no commit stored before their
			// domain ended.
			held := func(rs []error) []error {
				var out []error
				for _, err := range rs {
					if strings.Contains(err.Error(), "before their domain ended") {
						out = append(out, err)
					}
				}
				return out
			}
			create := func(ctx SpecContext, o ...cesium.Option) {
				GinkgoHelper()
				writers = nil
				mu.Lock()
				handled = nil
				mu.Unlock()
				o = append([]cesium.Option{cesium.WithErrorHandler(func(err error) {
					mu.Lock()
					defer mu.Unlock()
					handled = append(handled, err)
				})}, o...)
				opened := openDBOnFS(ctx, openFS(), o...)
				DeferCleanup(func() { Expect(opened.Close()).To(Succeed()) })
				db = opened
				Expect(db.CreateChannel(
					ctx,
					cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
					cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
				)).To(Succeed())
			}
			// stamp writes the stamps of the index, in seconds, with a writer of the
			// index alone, and closes it.
			stamp := func(ctx SpecContext, seconds ...int) {
				GinkgoHelper()
				ts := make([]telem.TimeStamp, len(seconds))
				for i, s := range seconds {
					ts[i] = telem.TimeStamp(s) * telem.SecondTS
				}
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{idx},
					Clock:    idx,
					Start:    ts[0],
				}))
				MustSucceed2(
					w.Write(ctx, telem.UnaryFrame(idx, telem.NewSeries(ts)), nil),
				)
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close()).To(Succeed())
			}
			open := func(
				ctx SpecContext,
				s int,
				keys ...cesium.ChannelKey,
			) *cesium.Writer {
				GinkgoHelper()
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys,
					Clock:    idx,
					Start:    telem.TimeStamp(s) * telem.SecondTS,
				}))
				writers = append(writers, w)
				return w
			}
			write := func(ctx SpecContext, w *cesium.Writer, values ...int64) {
				GinkgoHelper()
				MustSucceed2(w.Write(
					ctx,
					telem.UnaryFrame(data, telem.NewSeriesV(values...)),
					nil,
				))
			}
			endDomain := func(ctx SpecContext, w *cesium.Writer) {
				GinkgoHelper()
				MustSucceed(w.EndDomain(ctx, nil))
			}
			// closeAll closes each open writer, and returns their errors.
			closeAll := func() []error {
				errs := make([]error, 0, len(writers))
				for _, w := range writers {
					errs = append(errs, w.Close())
				}
				writers = nil
				return errs
			}
			// samplesOf returns the samples of the channel in the second that starts at
			// second s.
			samplesOf := func(ctx SpecContext, key cesium.ChannelKey, s int) []int64 {
				GinkgoHelper()
				series := MustSucceed(
					db.Read(ctx, telem.NewRangeSeconds(s, s+1), key),
				).Get(key)
				out := make([]int64, 0, series.Len())
				for _, s := range series.Series {
					out = append(out, s.Unmarshal[int64]()...)
				}
				return out
			}
			// at returns the samples of the data channel in the second that starts at
			// second s.
			at := func(ctx SpecContext, s int) []int64 {
				GinkgoHelper()
				return samplesOf(ctx, data, s)
			}
			type result struct {
				end     telem.TimeStamp
				skipped bool
				err     error
			}
			commit := func(ctx SpecContext, w *cesium.Writer) result {
				end, skipped, err := w.Commit(ctx, nil)
				return result{end: end, skipped: skipped, err: err}
			}
			// heldAt13 returns a writer of the index and the data channels that
			// committed 10 s to 12 s, after a closed writer of the data channel alone
			// committed 130 at 13 s, which the index does not stamp.
			heldAt13 := func(
				ctx SpecContext,
				keys ...cesium.ChannelKey,
			) *cesium.Writer {
				GinkgoHelper()
				all := append([]cesium.ChannelKey{idx}, keys...)
				series := make([]telem.Series, 0, 1+len(keys))
				series = append(series, telem.NewSeriesSecondsTSV(10, 11, 12))
				for i := range keys {
					v := int64(100 * (i + 1))
					series = append(series, telem.NewSeriesV(v, v+10, v+20))
				}
				a := open(ctx, 10, all...)
				MustSucceed2(a.Write(ctx, telem.MultiFrame(all, series), nil))
				Expect(commit(ctx, a)).To(Equal(result{end: 12*telem.SecondTS + 1}))
				d := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{data},
					Clock:    idx,
					Start:    13 * telem.SecondTS,
				}))
				write(ctx, d, 130)
				MustSucceed2(d.Commit(ctx, nil))
				Expect(d.Close()).To(Succeed())
				return a
			}

			DescribeTable(
				"Should return the end of the domain at the drop, when the writer "+
					"whose write dropped commits after a later domain starts",
				func(ctx SpecContext, o ...cesium.Option) {
					create(ctx, o...)
					stamp(ctx, 10, 11, 12, 13)
					stamp(ctx, 30, 31)
					dropped := open(ctx, 10, data)
					write(ctx, dropped, 100)
					MustSucceed2(dropped.Commit(ctx, nil))
					ender := open(ctx, 20, idx, data)
					endDomain(ctx, ender)
					other := open(ctx, 12, data)
					write(ctx, other, 120, 130, 140)
					By("Dropping the write of the writer whose domain ended")
					write(ctx, dropped, 998, 999)
					endDomain(ctx, ender)
					later := open(ctx, 30, data)
					write(ctx, later, 300)
					got := commit(ctx, dropped)
					Expect(closeAll()).To(HaveEach(Succeed()))
					Expect(got).To(Equal(result{end: 13*telem.SecondTS + 1}))
				},
				Entry("in one file"),
				Entry("with a file size cap", cesium.WithFileSizeCap(8*telem.Byte)),
			)

			DescribeTable(
				"Should store at most one sample at each stamp, each at its own stamp, "+
					"when the writer whose write dropped commits",
				func(ctx SpecContext, storedFirst bool, o ...cesium.Option) {
					create(ctx, o...)
					stamp(ctx, 10, 11, 12, 13)
					start := 11
					if storedFirst {
						start = 10
					}
					dropped := open(ctx, start, data)
					if storedFirst {
						write(ctx, dropped, 100)
						MustSucceed2(dropped.Commit(ctx, nil))
						endDomain(ctx, open(ctx, 20, idx, data))
					}
					other := open(ctx, 12, data)
					write(ctx, other, 120)
					By("Dropping the write of the writer")
					write(ctx, dropped, 998, 999)
					write(ctx, other, 130)
					got := commit(ctx, dropped)
					at12, at13 := at(ctx, 12), at(ctx, 13)
					closeErrs := closeAll()
					closed12, closed13 := at(ctx, 12), at(ctx, 13)
					Expect(closeErrs).To(HaveEach(Succeed()))
					Expect(got).To(Equal(result{end: 12*telem.SecondTS + 1}))
					Expect(
						at12,
					).To(Or(BeEmpty(), Equal([]int64{120})), "12 s after commit")
					Expect(
						at13,
					).To(Or(BeEmpty(), Equal([]int64{130})), "13 s after commit")
					Expect(
						closed12,
					).To(Or(BeEmpty(), Equal([]int64{120})), "12 s after close")
					Expect(
						closed13,
					).To(Or(BeEmpty(), Equal([]int64{130})), "13 s after close")
				},
				Entry(
					"after the writer stored in a domain that ended, in one file",
					true,
				),
				Entry(
					"after the writer stored in a domain that ended, with a file size cap",
					true,
					cesium.WithFileSizeCap(8*telem.Byte),
				),
				Entry("when the first write of the writer drops, in one file", false),
			)

			DescribeTable(
				"Should return the end of the last commit, and keep its samples, when "+
					"another writer's domain end dropped the writer's held samples and "+
					"a later domain starts",
				func(ctx SpecContext, later int, o ...cesium.Option) {
					create(ctx, o...)
					stamp(ctx, 10, 11)
					stamp(ctx, 20, 21, 22, 23)
					held := open(ctx, 10, data)
					write(ctx, held, 100, 110, 120)
					Expect(commit(ctx, held)).
						To(Equal(result{end: 11*telem.SecondTS + 1}))
					endDomain(ctx, open(ctx, 15, idx, data))
					write(ctx, open(ctx, later, data), 220)
					got := commit(ctx, held)
					at10, at11 := at(ctx, 10), at(ctx, 11)
					Expect(closeAll()).To(HaveEach(Succeed()))
					Expect(got).To(Equal(result{end: 11*telem.SecondTS + 1}))
					Expect(at10).To(Equal([]int64{100}))
					Expect(at11).To(Equal([]int64{110}))
				},
				Entry("when the later domain starts at 22 s, in one file", 22),
				Entry(
					"when the later domain starts at 22 s, with a file size cap",
					22,
					cesium.WithFileSizeCap(8*telem.Byte),
				),
				Entry("when the later domain starts at 20 s, in one file", 20),
			)

			It("Should report the samples of the writer that no commit stored before "+
				"their domain ended once, and the drop of the writer's write once, at "+
				"the first write of the writer in a new domain, when that write drops",
				func(ctx SpecContext) {
					create(ctx)
					stamp(ctx, 10, 11)
					stamp(ctx, 20, 21, 22, 23)
					d := open(ctx, 10, data)
					write(ctx, d, 100, 110, 120)
					Expect(commit(ctx, d)).To(Equal(result{end: 11*telem.SecondTS + 1}))
					endDomain(ctx, open(ctx, 15, idx, data))
					beforeWrite := reports()
					write(ctx, open(ctx, 22, data), 220)
					By("Writing in the new domain of another writer")
					write(ctx, d, 130)
					afterWrite := reports()
					By("Writing again in the same new domain")
					write(ctx, d, 140)
					afterSecond := reports()
					closeErrs := closeAll()
					afterClose := reports()
					Expect(closeErrs).To(HaveEach(Succeed()))
					Expect(beforeWrite).To(BeEmpty())
					Expect(afterWrite).To(ConsistOf(
						SatisfyAll(
							MatchError(index.ErrDiscontinuous),
							MatchError(ContainSubstring("samples 2 to 2")),
							MatchError(ContainSubstring("before their domain ended")),
						),
						SatisfyAll(
							MatchError(index.ErrDiscontinuous),
							Not(
								MatchError(
									ContainSubstring("before their domain ended"),
								),
							),
						),
					))
					Expect(
						afterSecond,
					).To(HaveLen(len(afterWrite)), "reports at the second write")
					Expect(afterClose).To(HaveLen(len(afterWrite)), "reports at Close")
				})

			DescribeTable(
				"Should report the unstamped samples of the writer that another "+
					"writer's domain end dropped once, at the next write of the writer "+
					"in a new domain, or else at Close",
				func(ctx SpecContext, writesAgain bool) {
					create(ctx)
					stamp(ctx, 10, 11)
					stamp(ctx, 20, 21, 22, 23)
					d := open(ctx, 10, data)
					write(ctx, d, 100, 110, 120)
					endDomain(ctx, open(ctx, 15, idx, data))
					at10, at11 := at(ctx, 10), at(ctx, 11)
					beforeWrite := reports()
					if writesAgain {
						write(ctx, open(ctx, 20, data), 200)
						By("Writing in the new domain of another writer")
						write(ctx, d, 130)
					}
					afterWrite := reports()
					closeErrs := closeAll()
					afterClose := reports()
					Expect(closeErrs).To(HaveEach(Succeed()))
					Expect(at10).To(Equal([]int64{100}))
					Expect(at11).To(Equal([]int64{110}))
					Expect(beforeWrite).To(BeEmpty())
					droppedReport := SatisfyAll(
						MatchError(index.ErrDiscontinuous),
						MatchError(ContainSubstring("samples 2 to 2")),
					)
					if writesAgain {
						Expect(held(afterWrite)).To(ConsistOf(droppedReport))
						Expect(
							afterClose,
						).To(HaveLen(len(afterWrite)), "reports at Close")
						return
					}
					Expect(afterWrite).To(BeEmpty())
					Expect(afterClose).To(ConsistOf(droppedReport))
					Expect(held(afterClose)).To(HaveLen(1))
				},
				Entry("when the writer writes in a new domain", true),
				Entry("when the writer closes without another write", false),
			)

			It("Should not report, and store nothing, when the writer closes its own "+
				"domain with samples that no commit asked for", func(ctx SpecContext) {
				create(ctx)
				stamp(ctx, 10, 11, 12)
				write(ctx, open(ctx, 10, data), 100, 110)
				closeErrs := closeAll()
				Expect(closeErrs).To(HaveEach(Succeed()))
				Expect(reports()).To(BeEmpty())
				Expect(at(ctx, 10)).To(BeEmpty())
				Expect(at(ctx, 11)).To(BeEmpty())
			})

			// What the writer of both channels does after the first close, in the
			// checks of the samples that a commit of a writer of the data channel alone
			// asked for and the index did not stamp.
			const (
				stampsAndCommits = iota
				closes
				endsDomain
				closesFirst
			)

			DescribeTable(
				"Should report the samples that the commit of a closed writer asked "+
					"for and the index did not stamp only where they can no longer "+
					"store",
				func(ctx SpecContext, then int, atEnd, atClose string) {
					create(ctx)
					a := open(ctx, 10, idx, data)
					MustSucceed2(a.Write(ctx, telem.MultiFrame(
						[]cesium.ChannelKey{idx, data},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(10, 11, 12),
							telem.NewSeriesV[int64](100, 110, 120),
						},
					), nil))
					MustSucceed2(a.Commit(ctx, nil))
					d := open(ctx, 13, data)
					write(ctx, d, 130)
					MustSucceed2(d.Commit(ctx, nil))
					first, last := d, a
					if then == closesFirst {
						first, last = a, d
					}
					Expect(first.Close()).To(Succeed())
					afterFirst := reports()
					switch then {
					case stampsAndCommits:
						c := open(ctx, 13, idx)
						MustSucceed2(c.Write(
							ctx,
							telem.UnaryFrame(idx, telem.NewSeriesSecondsTSV(13)),
							nil,
						))
						MustSucceed2(c.Commit(ctx, nil))
						MustSucceed2(a.Commit(ctx, nil))
					case endsDomain:
						endDomain(ctx, a)
					}
					beforeLast := reports()
					Expect(last.Close()).To(Succeed())
					afterLast := reports()
					at13 := at(ctx, 13)
					Expect(closeAll()).To(HaveEach(Succeed()))
					afterClose := reports()
					expectReport := func(got []error, when string) {
						GinkgoHelper()
						if when == "" {
							Expect(got).To(BeEmpty())
							return
						}
						Expect(got).To(ConsistOf(SatisfyAll(
							MatchError(index.ErrDiscontinuous),
							MatchError(ContainSubstring("samples 3 to 3")),
							MatchError(ContainSubstring(when)),
						)))
					}
					Expect(afterFirst).To(BeEmpty(), "reports at the first close")
					expectReport(beforeLast, atEnd)
					expectReport(afterLast[len(beforeLast):], atClose)
					Expect(afterClose).To(HaveLen(len(afterLast)), "reports at Close")
					if atEnd == "" && atClose == "" {
						Expect(at13).To(Equal([]int64{130}))
					} else {
						Expect(at13).To(BeEmpty())
					}
				},
				Entry(
					"never, when the index stamps them and the other writer commits",
					stampsAndCommits,
					"",
					"",
				),
				Entry(
					"once at the release, when the other writer closes with no commit",
					closes,
					"",
					"before the domain closed",
				),
				Entry(
					"once at the end, when the other writer ends the domain first",
					endsDomain,
					"before their domain ended",
					"",
				),
				Entry(
					"once at the close of the writer, when it is the last holder",
					closesFirst,
					"",
					"before the domain closed",
				),
			)

			DescribeTable(
				"Should report the samples that the commits of several closed writers "+
					"asked for and the index did not stamp in one report over their "+
					"range, when they can no longer store",
				func(ctx SpecContext, ends bool, when string) {
					create(ctx)
					a := open(ctx, 10, idx, data)
					MustSucceed2(a.Write(ctx, telem.MultiFrame(
						[]cesium.ChannelKey{idx, data},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(10, 11, 12),
							telem.NewSeriesV[int64](100, 110, 120),
						},
					), nil))
					MustSucceed2(a.Commit(ctx, nil))
					d := open(ctx, 13, data)
					write(ctx, d, 130)
					MustSucceed2(d.Commit(ctx, nil))
					e := open(ctx, 14, data)
					write(ctx, e, 140)
					MustSucceed2(e.Commit(ctx, nil))
					Expect(d.Close()).To(Succeed())
					Expect(e.Close()).To(Succeed())
					afterClose := reports()
					if ends {
						endDomain(ctx, a)
					}
					Expect(a.Close()).To(Succeed())
					afterLast := reports()
					at13, at14 := at(ctx, 13), at(ctx, 14)
					Expect(afterClose).To(BeEmpty(), "reports at the closes of d and e")
					Expect(afterLast).To(ConsistOf(SatisfyAll(
						MatchError(index.ErrDiscontinuous),
						MatchError(ContainSubstring("samples 3 to 4")),
						MatchError(ContainSubstring(when)),
					)))
					Expect(at13).To(BeEmpty())
					Expect(at14).To(BeEmpty())
				},
				Entry(
					"at the close of the last holder",
					false,
					"before the domain closed",
				),
				Entry(
					"at the end, when the last holder ends the domain",
					true,
					"before their domain ended",
				),
			)

			DescribeTable(
				"Should return the end of the last commit with no skip, and store "+
					"nothing, when a writer with no new samples commits with a skip "+
					"while samples of a closed writer wait for their stamps",
				func(ctx SpecContext, skipped cesium.ChannelKey) {
					create(ctx)
					a := heldAt13(ctx, data)
					end, didSkip, err := a.Commit(ctx, func(k cesium.ChannelKey) bool {
						return k == skipped
					})
					got := result{end: end, skipped: didSkip, err: err}
					at13, afterCommit := at(ctx, 13), reports()
					Expect(closeAll()).To(HaveEach(Succeed()))
					Expect(got).To(Equal(result{end: 12*telem.SecondTS + 1}))
					Expect(at13).To(BeEmpty())
					Expect(afterCommit).To(BeEmpty())
				},
				Entry("when the skip holds the data channel", data),
				Entry("when the skip holds the index", idx),
			)

			It("Should not store the stamp that another open writer of the index did "+
				"not commit, when a writer with no new samples commits", func(
				ctx SpecContext,
			) {
				create(ctx)
				a := heldAt13(ctx, data)
				c := open(ctx, 13, idx)
				MustSucceed2(c.Write(
					ctx,
					telem.UnaryFrame(idx, telem.NewSeriesSecondsTSV(13)),
					nil,
				))
				got := commit(ctx, a)
				stamps, at13 := samplesOf(ctx, idx, 13), at(ctx, 13)
				Expect(closeAll()).To(HaveEach(Succeed()))
				Expect(got).To(Equal(result{end: 12*telem.SecondTS + 1}))
				Expect(stamps).To(BeEmpty())
				Expect(at13).To(BeEmpty())
			})

			It("Should not store the samples that another open writer of a data "+
				"channel did not commit, when a writer with no new samples commits "+
				"after the stamp", func(ctx SpecContext) {
				create(ctx)
				const other cesium.ChannelKey = 3
				Expect(db.CreateChannel(ctx, cesium.Channel{
					Key:      other,
					Index:    idx,
					DataType: telem.Int64T,
				})).To(Succeed())
				a := heldAt13(ctx, data, other)
				e := open(ctx, 13, other)
				MustSucceed2(e.Write(
					ctx,
					telem.UnaryFrame(other, telem.NewSeriesV[int64](230)),
					nil,
				))
				stamp(ctx, 13)
				got := commit(ctx, a)
				at13, otherAt13 := at(ctx, 13), samplesOf(ctx, other, 13)
				Expect(closeAll()).To(HaveEach(Succeed()))
				Expect(got).To(Equal(result{end: 12*telem.SecondTS + 1}))
				Expect(at13).To(Equal([]int64{130}))
				Expect(otherAt13).To(BeEmpty())
			})

			It("Should store the samples of a closed writer with no report when the "+
				"index stamps them and a writer of the data channel that wrote "+
				"nothing commits", func(ctx SpecContext) {
				create(ctx)
				heldAt13(ctx, data)
				stamp(ctx, 13)
				got := commit(ctx, open(ctx, 13, data))
				at13 := at(ctx, 13)
				Expect(closeAll()).To(HaveEach(Succeed()))
				Expect(got.err).ToNot(HaveOccurred())
				Expect(got.skipped).To(BeFalse())
				Expect(at13).To(Equal([]int64{130}))
				Expect(reports()).To(BeEmpty())
			})

			It("Should store the samples of a closed writer in a later domain with no "+
				"report when the index stamps them and a writer whose last write is "+
				"in the ended domain commits", func(ctx SpecContext) {
				create(ctx)
				a := open(ctx, 10, idx, data)
				MustSucceed2(a.Write(ctx, telem.MultiFrame(
					[]cesium.ChannelKey{idx, data},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(10, 11, 12),
						telem.NewSeriesV[int64](100, 110, 120),
					},
				), nil))
				Expect(commit(ctx, a)).To(Equal(result{end: 12*telem.SecondTS + 1}))
				endDomain(ctx, open(ctx, 15, idx, data))
				stamp(ctx, 20, 21)
				d := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{data},
					Clock:    idx,
					Start:    20 * telem.SecondTS,
				}))
				write(ctx, d, 200, 210, 220)
				MustSucceed2(d.Commit(ctx, nil))
				Expect(d.Close()).To(Succeed())
				stamp(ctx, 22)
				got := commit(ctx, a)
				stored := [][]int64{at(ctx, 20), at(ctx, 21), at(ctx, 22)}
				Expect(closeAll()).To(HaveEach(Succeed()))
				Expect(got).To(Equal(result{end: 12*telem.SecondTS + 1}))
				Expect(stored).To(Equal([][]int64{{200}, {210}, {220}}))
				Expect(reports()).To(BeEmpty())
			})

			// pair returns a frame with the stamps in seconds on the index and values
			// on the data channel.
			pair := func(seconds []telem.TimeStamp, values ...int64) cesium.Frame {
				return telem.MultiFrame(
					[]cesium.ChannelKey{idx, data},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(seconds...),
						telem.NewSeriesV(values...),
					},
				)
			}

			It("Should store the samples of an open writer of the data channel that "+
				"lie before the last sample of the committing writer, and leave them "+
				"at the commit of the open writer", func(ctx SpecContext) {
				create(ctx)
				a := open(ctx, 10, idx, data)
				MustSucceed2(
					a.Write(
						ctx,
						pair([]telem.TimeStamp{10, 11, 12}, 100, 110, 120),
						nil,
					),
				)
				Expect(commit(ctx, a)).To(Equal(result{end: 12*telem.SecondTS + 1}))
				o := open(ctx, 13, data)
				write(ctx, o, 130)
				_, skipped := MustSucceed2(a.Write(
					ctx,
					pair([]telem.TimeStamp{13}, 131),
					func(k cesium.ChannelKey) bool { return k == data },
				))
				Expect(skipped).To(BeTrue())
				MustSucceed2(a.Write(ctx, pair([]telem.TimeStamp{14}, 140), nil))
				Expect(commit(ctx, a)).To(Equal(result{end: 14*telem.SecondTS + 1}))
				afterA := [][]int64{at(ctx, 13), at(ctx, 14)}
				Expect(commit(ctx, o)).To(Equal(result{end: 13*telem.SecondTS + 1}))
				afterO := [][]int64{at(ctx, 13), at(ctx, 14)}
				Expect(closeAll()).To(HaveEach(Succeed()))
				Expect(afterA).To(Equal([][]int64{{130}, {140}}))
				Expect(afterO).To(Equal(afterA))
				Expect(reports()).To(BeEmpty())
			})

			It("Should store the samples that an open writer of the data channel "+
				"wrote before the data of the committing writer dropped, at the "+
				"first commit after the drop", func(ctx SpecContext) {
				create(ctx)
				a := open(ctx, 10, idx, data)
				MustSucceed2(
					a.Write(
						ctx,
						pair([]telem.TimeStamp{10, 11, 12}, 100, 110, 120),
						nil,
					),
				)
				Expect(commit(ctx, a)).To(Equal(result{end: 12*telem.SecondTS + 1}))
				o := open(ctx, 13, data)
				write(ctx, o, 130)
				// The data of each write lands after the sample of o, where the index
				// stamps nothing, so only the stamps land.
				MustSucceed2(a.Write(ctx, pair([]telem.TimeStamp{13}, 131), nil))
				Expect(commit(ctx, a)).To(Equal(result{end: 13*telem.SecondTS + 1}))
				afterFirst := [][]int64{at(ctx, 13), at(ctx, 14)}
				MustSucceed2(a.Write(ctx, pair([]telem.TimeStamp{14}, 141), nil))
				Expect(commit(ctx, a)).To(Equal(result{end: 14*telem.SecondTS + 1}))
				afterSecond := [][]int64{at(ctx, 13), at(ctx, 14)}
				Expect(commit(ctx, o)).To(Equal(result{end: 13*telem.SecondTS + 1}))
				Expect(closeAll()).To(HaveEach(Succeed()))
				Expect(afterFirst).To(Equal([][]int64{{130}, {}}))
				Expect(afterSecond).To(Equal(afterFirst))
				Expect(at(ctx, 13)).To(Equal([]int64{130}))
			})

			DescribeTable(
				"Should store the samples of a closed writer at the commit that "+
					"stamps them, so a read right after that commit returns them",
				func(ctx SpecContext, auto bool) {
					create(ctx)
					a := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Channels:         []cesium.ChannelKey{idx, data},
						Clock:            idx,
						Start:            10 * telem.SecondTS,
						EnableAutoCommit: new(auto),
					}))
					writers = append(writers, a)
					MustSucceed2(
						a.Write(
							ctx,
							pair([]telem.TimeStamp{10, 11, 12}, 100, 110, 120),
							nil,
						),
					)
					if !auto {
						Expect(commit(ctx, a)).
							To(Equal(result{end: 12*telem.SecondTS + 1}))
					}
					d := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Channels: []cesium.ChannelKey{data},
						Clock:    idx,
						Start:    13 * telem.SecondTS,
					}))
					write(ctx, d, 130)
					MustSucceed2(d.Commit(ctx, nil))
					Expect(d.Close()).To(Succeed())
					// The data of the write lands after the sample of d, where the
					// index stamps nothing, so only its stamp lands.
					MustSucceed2(a.Write(ctx, pair([]telem.TimeStamp{13}, 131), nil))
					if !auto {
						Expect(commit(ctx, a)).
							To(Equal(result{end: 13*telem.SecondTS + 1}))
					}
					stamps, at13 := samplesOf(ctx, idx, 13), at(ctx, 13)
					Expect(closeAll()).To(HaveEach(Succeed()))
					Expect(stamps).To(HaveLen(1))
					Expect(at13).To(Equal([]int64{130}))
					Expect(reports()).To(ConsistOf(SatisfyAll(
						MatchError(index.ErrDiscontinuous),
						MatchError(ContainSubstring(
							"dropped the samples of the writer from sample 4 of the "+
								"domain",
						)),
					)))
				},
				Entry("when the writer commits", false),
				Entry("when the writer commits at each write", true),
			)

			DescribeTable(
				"Should store only the samples of the committing writer, and none "+
					"that another open writer of the index wrote after them",
				func(ctx SpecContext, laterCommit bool) {
					create(ctx)
					openAt := func(s telem.TimeStamp) *cesium.Writer {
						GinkgoHelper()
						return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{idx, data},
							Clock:    idx,
							Start:    s * telem.SecondTS,
						}))
					}
					// stored returns the samples of the data channel and the number
					// of stamps in each second from 1 s to 3 s.
					stored := func() [][]int64 {
						GinkgoHelper()
						out := make([][]int64, 0, 6)
						for s := 1; s <= 3; s++ {
							out = append(
								out,
								[]int64{int64(len(samplesOf(ctx, idx, s)))},
								at(ctx, s),
							)
						}
						return out
					}
					a, b := openAt(1), openAt(2)
					MustSucceed2(a.Write(ctx, pair([]telem.TimeStamp{1}, 1), nil))
					MustSucceed2(b.Write(ctx, pair([]telem.TimeStamp{2, 3}, 2, 3), nil))
					Expect(commit(ctx, a)).To(Equal(result{end: 1*telem.SecondTS + 1}))
					afterA := stored()
					want := [][]int64{{1}, {1}, {0}, {}, {0}, {}}
					if laterCommit {
						Expect(commit(ctx, b)).
							To(Equal(result{end: 3*telem.SecondTS + 1}))
						want = [][]int64{{1}, {1}, {1}, {2}, {1}, {3}}
					}
					Expect(b.Close()).To(Succeed())
					Expect(a.Close()).To(Succeed())
					Expect(afterA).To(Equal([][]int64{{1}, {1}, {0}, {}, {0}, {}}))
					Expect(stored()).To(Equal(want))
				},
				Entry("when the other writer commits later", true),
				Entry("when the other writer closes with no commit", false),
			)
		})
	}
})
