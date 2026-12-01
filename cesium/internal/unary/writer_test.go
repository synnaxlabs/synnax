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
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/domain"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/internal/unary"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

func filterDataFiles(l []os.FileInfo) []os.FileInfo {
	return lo.Filter(l, func(item os.FileInfo, _ int) bool {
		return item.Name() != "counter.domain" && item.Name() != "index.domain" &&
			item.Name() != "tombstone.domain" &&
			item.Name() != "meta.json"
	})
}

var _ = Describe("Writer Behavior", Ordered, func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			Describe("Index", func() {
				var (
					db *unary.DB
					fs fs.FS
				)
				BeforeEach(func(ctx SpecContext) {
					fs = openFS()
					db = MustOpen(unary.Open(ctx, unary.Config{
						FS:        fs,
						MetaCodec: json.Codec,
						Channel: channel.Channel{
							Name:     "Conrad",
							Key:      2,
							DataType: telem.TimestampT,
							IsIndex:  true,
						},
						Instrumentation: PanicLogger(),
					}))
				})
				Specify("Happy Path", func(ctx SpecContext) {
					w, t := MustSucceed2(db.OpenWriter(ctx, unary.WriterConfig{
						Start:   10 * telem.SecondTS,
						Subject: control.Subject{Key: "foo", Name: "foo"},
					}))
					Expect(t.Occurred()).To(BeTrue())
					v := MustSucceed(
						w.Write(telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15)),
					)
					Expect(v).To(Equal(telem.NewAlignment(telem.LeadingDomain+1, 0)))
					Expect(
						MustSucceed(
							w.Write(telem.NewSeriesSecondsTSV(16, 17, 18, 19, 20, 21)),
						),
					).To(Equal(telem.NewAlignment(telem.LeadingDomain+1, 6)))
					Expect(MustSucceed(w.Commit(ctx))).To(Equal(21*telem.SecondTS + 1))
					t = MustSucceed(w.Close())
					Expect(t.Occurred()).To(BeTrue())
					Expect(db.LeadingControlState()).To(BeNil())
				})
				Specify("WriteCursor", func(ctx SpecContext) {
					By(
						"Reserving a fresh leading domain when nothing controls the channel",
					)
					Expect(
						db.WriteCursor(0),
					).To(Equal(telem.NewAlignment(telem.LeadingDomain+1, 0)))
					Expect(
						db.WriteCursor(0),
					).To(Equal(telem.NewAlignment(telem.LeadingDomain+2, 0)))
					w, t := MustSucceed2(db.OpenWriter(ctx, unary.WriterConfig{
						Start:   10 * telem.SecondTS,
						Subject: control.Subject{Key: "leading", Name: "leading"},
					}))
					Expect(t.Occurred()).To(BeTrue())

					By("Tracking the controlling writer's next write position")
					Expect(MustSucceed(w.Write(telem.NewSeriesSecondsTSV(10)))).
						To(Equal(telem.NewAlignment(telem.LeadingDomain+3, 0)))
					Expect(
						db.WriteCursor(10 * telem.SecondTS),
					).To(Equal(telem.NewAlignment(telem.LeadingDomain+3, 1)))
					Expect(MustSucceed(w.Write(telem.NewSeriesSecondsTSV(11, 12)))).
						To(Equal(telem.NewAlignment(telem.LeadingDomain+3, 1)))
					Expect(
						db.WriteCursor(10 * telem.SecondTS),
					).To(Equal(telem.NewAlignment(telem.LeadingDomain+3, 3)))

					t = MustSucceed(w.Close())
					Expect(t.Occurred()).To(BeTrue())
				})
				Specify(
					"WriteCursor only tracks the region covering the timestamp",
					func(ctx SpecContext) {
						w, t := MustSucceed2(db.OpenWriter(ctx, unary.WriterConfig{
							Start:   10 * telem.SecondTS,
							End:     15 * telem.SecondTS,
							Subject: control.Subject{Key: "bounded", Name: "bounded"},
						}))
						Expect(t.Occurred()).To(BeTrue())
						MustSucceed(w.Write(telem.NewSeriesSecondsTSV(10, 11, 12)))

						By("Tracking the bounded region for a timestamp inside it")
						Expect(
							db.WriteCursor(11 * telem.SecondTS),
						).To(Equal(telem.NewAlignment(telem.LeadingDomain+1, 3)))

						By(
							"Reserving a fresh domain for a timestamp the region does not cover",
						)
						Expect(
							db.WriteCursor(20 * telem.SecondTS),
						).To(Equal(telem.NewAlignment(telem.LeadingDomain+2, 0)))
						t = MustSucceed(w.Close())
						Expect(t.Occurred()).To(BeTrue())
					},
				)
				Describe("Order", func() {
					open := func(
						ctx SpecContext,
						cfg unary.WriterConfig,
					) *unary.Writer {
						GinkgoHelper()
						w, _ := MustSucceed2(db.OpenWriter(ctx, cfg))
						return w
					}
					config := func(
						start telem.TimeStamp,
						key string,
						authority control.Authority,
					) unary.WriterConfig {
						return unary.WriterConfig{
							Start:     start,
							Subject:   control.Subject{Key: key, Name: "test_writer"},
							Authority: authority,
						}
					}
					outOfOrder := SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring("index out of order")),
					)
					expectStored := func(ctx SpecContext, s telem.Series) {
						GinkgoHelper()
						f := MustSucceed(ReadUnary(ctx, db, telem.TimeRangeMax))
						Expect(f.SeriesAt(0)).To(MatchSeriesData(s))
					}
					DescribeTable(
						"Should reject an index series that goes back",
						func(ctx SpecContext, prior, rejected telem.Series) {
							w := open(ctx, config(10*telem.SecondTS, "foo", 1))
							if prior.Len() > 0 {
								MustSucceed(w.Write(prior))
								MustSucceed(w.Commit(ctx))
							}
							Expect(w.Write(rejected)).Error().To(outOfOrder)
							MustSucceed(w.Write(telem.NewSeriesSecondsTSV(20)))
							Expect(MustSucceed(w.Commit(ctx))).
								To(Equal(20*telem.SecondTS + 1))
							MustSucceed(w.Close())
							expectStored(ctx, telem.NewSeriesV(append(
								prior.Unmarshal[telem.TimeStamp](),
								20*telem.SecondTS,
							)...))
						},
						Entry(
							"inside one series",
							telem.Series{DataType: telem.TimestampT},
							telem.NewSeriesSecondsTSV(10, 12, 11),
						),
						Entry(
							"behind the last sample written",
							telem.NewSeriesSecondsTSV(10, 11),
							telem.NewSeriesSecondsTSV(5, 12),
						),
					)
					It("Should allow equal timestamps", func(ctx SpecContext) {
						w := open(ctx, config(10*telem.SecondTS, "foo", 1))
						MustSucceed(w.Write(telem.NewSeriesSecondsTSV(10, 10)))
						MustSucceed(w.Write(telem.NewSeriesSecondsTSV(10, 11)))
						Expect(MustSucceed(w.Commit(ctx))).
							To(Equal(11*telem.SecondTS + 1))
						MustSucceed(w.Close())
						expectStored(ctx, telem.NewSeriesSecondsTSV(10, 10, 10, 11))
					})
					It(
						"Should not check the order of stream only writes",
						func(ctx SpecContext) {
							live := open(ctx, config(10*telem.SecondTS, "live", 1))
							MustSucceed(live.Write(telem.NewSeriesSecondsTSV(10)))
							MustSucceed(live.Commit(ctx))
							cfg := config(10*telem.SecondTS, "stream", 2)
							cfg.Persist = new(false)
							stream := open(ctx, cfg)
							MustSucceed(stream.Write(telem.NewSeriesSecondsTSV(100)))
							MustSucceed(stream.Write(telem.NewSeriesSecondsTSV(99)))
							MustSucceed(stream.Close())
							MustSucceed(live.Write(telem.NewSeriesSecondsTSV(11)))
							Expect(MustSucceed(live.Commit(ctx))).
								To(Equal(11*telem.SecondTS + 1))
							MustSucceed(live.Close())
							expectStored(ctx, telem.NewSeriesSecondsTSV(10, 11))
						},
					)
					It(
						"Should reject a writer that writes behind the data of another",
						func(ctx SpecContext) {
							live := open(ctx, config(100*telem.SecondTS, "live", 1))
							MustSucceed(live.Write(telem.NewSeriesSecondsTSV(100, 101)))
							MustSucceed(live.Commit(ctx))
							high := open(ctx, config(10*telem.SecondTS, "high", 2))
							Expect(high.Write(telem.NewSeriesSecondsTSV(10, 11))).
								Error().To(outOfOrder)
							MustSucceed(high.Close())
							MustSucceed(live.Write(telem.NewSeriesSecondsTSV(102, 103)))
							Expect(MustSucceed(live.Commit(ctx))).
								To(Equal(103*telem.SecondTS + 1))
							MustSucceed(live.Close())
							expectStored(
								ctx,
								telem.NewSeriesSecondsTSV(100, 101, 102, 103),
							)
						},
					)
					It(
						"Should commit to the last sample of any writer after a handoff",
						func(ctx SpecContext) {
							live := open(ctx, config(10*telem.SecondTS, "live", 1))
							MustSucceed(live.Write(telem.NewSeriesSecondsTSV(10, 11)))
							high := open(ctx, config(10*telem.SecondTS, "high", 2))
							Expect(MustSucceed(high.Commit(ctx))).
								To(Equal(11*telem.SecondTS + 1))
							MustSucceed(high.Close())
							MustSucceed(live.Close())
							expectStored(ctx, telem.NewSeriesSecondsTSV(10, 11))
						},
					)
				})
				Describe("EndDomain", func() {
					open := func(
						ctx SpecContext,
						key string,
						authority control.Authority,
					) *unary.Writer {
						GinkgoHelper()
						w, _ := MustSucceed2(db.OpenWriter(ctx, unary.WriterConfig{
							Start:     10 * telem.SecondTS,
							Subject:   control.Subject{Key: key, Name: "test_writer"},
							Authority: authority,
						}))
						return w
					}
					boundedConfig := func(start telem.TimeStamp) unary.WriterConfig {
						return unary.WriterConfig{
							Start: start,
							Subject: control.Subject{
								Key:  "backfill",
								Name: "backfill",
							},
							Authority: 1,
							Bounded:   new(true),
						}
					}
					It(
						"Should start a new domain in a new alignment domain",
						func(ctx SpecContext) {
							w := open(ctx, "live", 2)
							first := MustSucceed(
								w.Write(telem.NewSeriesSecondsTSV(10, 11)),
							)
							MustSucceed(w.Commit(ctx))
							Expect(w.EndDomain(ctx)).To(Succeed())
							w.SetDomainStart(20 * telem.SecondTS)
							second := MustSucceed(
								w.Write(telem.NewSeriesSecondsTSV(20, 21)),
							)
							Expect(
								second.DomainIndex(),
							).To(BeNumerically(">", first.DomainIndex()))
							Expect(second.SampleIndex()).To(BeZero())
							Expect(db.WriteCursor(20 * telem.SecondTS)).
								To(Equal(second.AddSamples(2)))
							Expect(MustSucceed(w.Commit(ctx))).
								To(Equal(21*telem.SecondTS + 1))
							MustSucceed(w.Close())
							Expect(MustSucceed(hasDataFor(
								ctx,
								db,
								(12 * telem.SecondTS).Range(20*telem.SecondTS),
							))).To(BeFalse())
						},
					)
					It(
						"Should hold the time between the domains until the next write",
						func(ctx SpecContext) {
							w := open(ctx, "live", 2)
							MustSucceed(w.Write(telem.NewSeriesSecondsTSV(10, 11)))
							MustSucceed(w.Commit(ctx))
							Expect(w.EndDomain(ctx)).To(Succeed())
							Expect(db.OpenWriter(
								ctx,
								boundedConfig(15*telem.SecondTS),
							)).Error().To(And(
								MatchError(control.ErrUnauthorized),
								MatchError(ContainSubstring(
									"cannot access time range",
								)),
							))
							w.SetDomainStart(20 * telem.SecondTS)
							MustSucceed(w.Write(telem.NewSeriesSecondsTSV(20)))
							MustSucceed(w.Commit(ctx))
							backfill, _ := MustSucceed2(
								db.OpenWriter(ctx, boundedConfig(15*telem.SecondTS)),
							)
							MustSucceed(
								backfill.Write(telem.NewSeriesSecondsTSV(15, 16)),
							)
							MustSucceed(backfill.Commit(ctx))
							MustSucceed(backfill.Write(telem.NewSeriesSecondsTSV(21)))
							Expect(backfill.Commit(ctx)).Error().To(And(
								MatchError(validate.ErrValidation),
								MatchError(
									ContainSubstring("cannot write to time range"),
								),
							))
							MustSucceed(backfill.Close())
							MustSucceed(w.Close())
						},
					)
					It(
						"Should do nothing when the domain holds no data",
						func(ctx SpecContext) {
							w := open(ctx, "live", 2)
							Expect(w.EndDomain(ctx)).To(Succeed())
							Expect(db.WriteCursor(10 * telem.SecondTS)).
								To(Equal(telem.NewAlignment(telem.LeadingDomain+1, 0)))
							MustSucceed(w.Write(telem.NewSeriesSecondsTSV(10, 11)))
							MustSucceed(w.Commit(ctx))
							MustSucceed(w.Close())
						},
					)
					It(
						"Should fail while another writer holds control",
						func(ctx SpecContext) {
							low := open(ctx, "lo", 1)
							high := open(ctx, "hi", 2)
							MustSucceed(high.Write(telem.NewSeriesSecondsTSV(10, 11)))
							MustSucceed(high.Commit(ctx))
							Expect(low.EndDomain(ctx)).To(And(
								MatchError(control.ErrUnauthorized),
								MatchError(
									ContainSubstring("has no control authority"),
								),
							))
							MustSucceed(high.Write(telem.NewSeriesSecondsTSV(12)))
							Expect(MustSucceed(high.Commit(ctx))).
								To(Equal(12*telem.SecondTS + 1))
							MustSucceed(high.Close())
							MustSucceed(low.Close())
						},
					)
					It("Should fail on a closed writer", func(ctx SpecContext) {
						w := open(ctx, "live", 2)
						MustSucceed(w.Close())
						Expect(w.EndDomain(ctx)).To(MatchError(unary.ErrWriterClosed))
					})
				})

				Describe("Control region start", func() {
					It(
						"Should move forward to the first sample",
						func(ctx SpecContext) {
							w, _ := MustSucceed2(db.OpenWriter(ctx, unary.WriterConfig{
								Start:     10 * telem.SecondTS,
								Subject:   control.Subject{Key: "live", Name: "live"},
								Authority: 2,
							}))
							w.SetDomainStart(20 * telem.SecondTS)
							MustSucceed(w.Write(telem.NewSeriesSecondsTSV(20)))
							Expect(deleteRange(
								ctx,
								db,
								(12 * telem.SecondTS).Range(15*telem.SecondTS),
							)).To(Succeed())
							Expect(deleteRange(
								ctx,
								db,
								(20 * telem.SecondTS).Range(21*telem.SecondTS),
							)).To(MatchError(control.ErrUnauthorized))
							MustSucceed(w.Close())
						},
					)
					It(
						"Should stay at the start of a domain the writer did not open",
						func(ctx SpecContext) {
							low, _ := MustSucceed2(
								db.OpenWriter(ctx, unary.WriterConfig{
									Start:     10 * telem.SecondTS,
									Subject:   control.Subject{Key: "lo", Name: "lo"},
									Authority: 2,
								}),
							)
							MustSucceed(low.Write(telem.NewSeriesSecondsTSV(10, 11)))
							high, _ := MustSucceed2(
								db.OpenWriter(ctx, unary.WriterConfig{
									Start:     10 * telem.SecondTS,
									Subject:   control.Subject{Key: "hi", Name: "hi"},
									Authority: 3,
								}),
							)
							high.SetDomainStart(20 * telem.SecondTS)
							MustSucceed(high.Write(telem.NewSeriesSecondsTSV(20)))
							Expect(deleteRange(
								ctx,
								db,
								(10 * telem.SecondTS).Range(11*telem.SecondTS),
							)).To(MatchError(control.ErrUnauthorized))
							MustSucceed(high.Close())
							MustSucceed(low.Close())
						},
					)
				})

				Describe("Bounded", func() {
					openLive := func(
						ctx SpecContext,
						start telem.TimeStamp,
						authority control.Authority,
					) *unary.Writer {
						GinkgoHelper()
						w, _ := MustSucceed2(db.OpenWriter(ctx, unary.WriterConfig{
							Start:     start,
							Subject:   control.Subject{Key: "live", Name: "live"},
							Authority: authority,
						}))
						return w
					}
					boundedConfig := func(start telem.TimeStamp) unary.WriterConfig {
						return unary.WriterConfig{
							Start: start,
							Subject: control.Subject{
								Key:  "backfill",
								Name: "backfill",
							},
							Authority: 1,
							Bounded:   new(true),
						}
					}
					openBounded := func(
						ctx SpecContext,
						start telem.TimeStamp,
					) *unary.Writer {
						GinkgoHelper()
						w, _ := MustSucceed2(db.OpenWriter(ctx, boundedConfig(start)))
						return w
					}
					It("Should write behind a live writer", func(ctx SpecContext) {
						live := openLive(ctx, 10*telem.SecondTS, 2)
						MustSucceed(live.Write(telem.NewSeriesSecondsTSV(10, 11)))
						Expect(MustSucceed(live.Commit(ctx))).
							To(Equal(11*telem.SecondTS + 1))
						w := openBounded(ctx, 1*telem.SecondTS)
						MustSucceed(w.Write(telem.NewSeriesSecondsTSV(1, 2, 3)))
						Expect(MustSucceed(w.Commit(ctx))).
							To(Equal(3*telem.SecondTS + 1))
						MustSucceed(live.Write(telem.NewSeriesSecondsTSV(12)))
						Expect(MustSucceed(live.Commit(ctx))).
							To(Equal(12*telem.SecondTS + 1))
						MustSucceed(w.Close())
						MustSucceed(live.Close())
						Expect(MustSucceed(hasDataFor(
							ctx,
							db,
							(1 * telem.SecondTS).Range(3*telem.SecondTS),
						))).To(BeTrue())
					})
					It("Should let a live writer open after it", func(ctx SpecContext) {
						w := openBounded(ctx, 1*telem.SecondTS)
						live := openLive(ctx, 10*telem.SecondTS, 1)
						MustSucceed(live.Write(telem.NewSeriesSecondsTSV(10)))
						MustSucceed(live.Commit(ctx))
						MustSucceed(w.Write(telem.NewSeriesSecondsTSV(1, 2)))
						MustSucceed(w.Commit(ctx))
						MustSucceed(w.Close())
						MustSucceed(live.Close())
					})
					It(
						"Should run next to another bounded writer",
						func(ctx SpecContext) {
							w1 := openBounded(ctx, 1*telem.SecondTS)
							cfg := boundedConfig(5 * telem.SecondTS)
							cfg.Subject.Key = "other"
							w2, _ := MustSucceed2(db.OpenWriter(ctx, cfg))
							MustSucceed(w2.Write(telem.NewSeriesSecondsTSV(5, 6)))
							MustSucceed(w2.Commit(ctx))
							MustSucceed(w1.Write(telem.NewSeriesSecondsTSV(1, 2)))
							MustSucceed(w1.Commit(ctx))
							MustSucceed(w1.Close())
							MustSucceed(w2.Close())
						},
					)
					DescribeTable(
						"Should fail to open where a live writer holds the start",
						func(ctx SpecContext, authority control.Authority) {
							live := openLive(ctx, 10*telem.SecondTS, 2)
							cfg := boundedConfig(15 * telem.SecondTS)
							cfg.Authority = authority
							Expect(db.OpenWriter(ctx, cfg)).Error().To(And(
								MatchError(control.ErrUnauthorized),
								MatchError(ContainSubstring(
									"cannot access time range",
								)),
							))
							MustSucceed(live.Write(telem.NewSeriesSecondsTSV(10)))
							MustSucceed(live.Commit(ctx))
							MustSucceed(live.Close())
						},
						Entry("with less authority", control.Authority(1)),
						Entry("with equal authority", control.Authority(2)),
						Entry("with more authority", control.AuthorityAbsolute),
					)
					It(
						"Should fail to open with no start next to a live writer",
						func(ctx SpecContext) {
							live := openLive(ctx, 10*telem.SecondTS, 2)
							Expect(db.OpenWriter(ctx, boundedConfig(0))).Error().To(And(
								MatchError(control.ErrUnauthorized),
								MatchError(ContainSubstring(
									"cannot access time range",
								)),
							))
							MustSucceed(live.Close())
						},
					)
					It(
						"Should fail a commit that reaches a live writer",
						func(ctx SpecContext) {
							live := openLive(ctx, 10*telem.SecondTS, 2)
							w := openBounded(ctx, 1*telem.SecondTS)
							MustSucceed(w.Write(telem.NewSeriesSecondsTSV(1, 2, 10)))
							Expect(w.Commit(ctx)).Error().To(And(
								MatchError(validate.ErrValidation),
								MatchError(
									ContainSubstring("cannot write to time range"),
								),
							))
							MustSucceed(w.Close())
							MustSucceed(live.Write(telem.NewSeriesSecondsTSV(10, 11)))
							Expect(MustSucceed(live.Commit(ctx))).
								To(Equal(11*telem.SecondTS + 1))
							MustSucceed(live.Close())
						},
					)
					It(
						"Should commit up to the start of a live writer",
						func(ctx SpecContext) {
							live := openLive(ctx, 10*telem.SecondTS, 2)
							w := openBounded(ctx, 1*telem.SecondTS)
							MustSucceed(w.Write(telem.NewSeriesSecondsTSV(1)))
							Expect(
								w.CommitWithEnd(ctx, 10*telem.SecondTS, nil),
							).To(Succeed())
							MustSucceed(w.Close())
							MustSucceed(live.Close())
						},
					)
					It(
						"Should hide a commit in a group until the group publishes",
						func(ctx SpecContext) {
							var g domain.Group
							w := openBounded(ctx, 1*telem.SecondTS)
							MustSucceed(w.Write(telem.NewSeriesSecondsTSV(1)))
							Expect(
								w.CommitWithEnd(ctx, 2*telem.SecondTS, &g),
							).To(Succeed())
							it := DeferClose(MustSucceed(db.OpenIterator(
								unary.IterRange(telem.TimeRangeMax),
							)))
							Expect(it.SeekFirst(ctx)).To(BeFalse())
							g.Publish()
							Expect(it.SeekFirst(ctx)).To(BeTrue())
							MustSucceed(w.Close())
						},
					)
					It(
						"Should fail a commit that reaches a stored domain",
						func(ctx SpecContext) {
							Expect(unary.Write(
								ctx,
								db,
								10*telem.SecondTS,
								telem.NewSeriesSecondsTSV(10, 11),
							)).To(Succeed())
							w := openBounded(ctx, 1*telem.SecondTS)
							MustSucceed(w.Write(telem.NewSeriesSecondsTSV(1, 2, 12)))
							Expect(w.Commit(ctx)).Error().To(And(
								MatchError(domain.ErrWriteConflict),
								MatchError(
									ContainSubstring("overlaps with existing data"),
								),
							))
							MustSucceed(w.Close())
						},
					)
					It(
						"Should give way to a live writer that moves back over uncommitted time",
						func(ctx SpecContext) {
							live := openLive(ctx, 10*telem.SecondTS, 2)
							w := openBounded(ctx, 1*telem.SecondTS)
							MustSucceed(w.Write(telem.NewSeriesSecondsTSV(1, 2, 8)))
							live.SetDomainStart(5 * telem.SecondTS)
							MustSucceed(live.Write(telem.NewSeriesSecondsTSV(5, 6)))
							Expect(MustSucceed(live.Commit(ctx))).
								To(Equal(6*telem.SecondTS + 1))
							Expect(w.Commit(ctx)).Error().To(And(
								MatchError(validate.ErrValidation),
								MatchError(
									ContainSubstring("cannot write to time range"),
								),
							))
							MustSucceed(w.Close())
							MustSucceed(live.Close())
						},
					)
					It(
						"Should move back to a first sample before its start",
						func(ctx SpecContext) {
							w, _ := MustSucceed2(db.OpenWriter(ctx, boundedConfig(0)))
							w.SetDomainStart(1 * telem.SecondTS)
							MustSucceed(w.Write(telem.NewSeriesSecondsTSV(1, 2)))
							MustSucceed(w.Commit(ctx))
							live := openLive(ctx, 10*telem.SecondTS, 2)
							MustSucceed(w.Close())
							MustSucceed(live.Close())
						},
					)
					It(
						"Should protect the time it has committed",
						func(ctx SpecContext) {
							w := openBounded(ctx, 1*telem.SecondTS)
							MustSucceed(w.Write(telem.NewSeriesSecondsTSV(1, 2, 3)))
							MustSucceed(w.Commit(ctx))
							Expect(deleteRange(
								ctx,
								db,
								(2 * telem.SecondTS).Range(3*telem.SecondTS),
							)).To(MatchError(control.ErrUnauthorized))
							MustSucceed(w.Close())
							Expect(deleteRange(
								ctx,
								db,
								(2 * telem.SecondTS).Range(3*telem.SecondTS),
							)).To(Succeed())
						},
					)
					It("Should report no control transfers", func(ctx SpecContext) {
						w, t := MustSucceed2(db.OpenWriter(
							ctx,
							boundedConfig(1*telem.SecondTS),
						))
						Expect(t.Occurred()).To(BeFalse())
						Expect(w.SetAuthority(control.AuthorityAbsolute).Occurred()).
							To(BeFalse())
						Expect(MustSucceed(w.Close()).Occurred()).To(BeFalse())
					})
					It(
						"Should be absent from the control state",
						func(ctx SpecContext) {
							w := openBounded(ctx, 1*telem.SecondTS)
							Expect(db.LeadingControlState()).To(BeNil())
							live := openLive(ctx, 10*telem.SecondTS, 2)
							Expect(
								db.LeadingControlState().Subject.Key,
							).To(Equal("live"))
							MustSucceed(w.Close())
							MustSucceed(live.Close())
						},
					)
				})
				Describe("Domain start", func() {
					It(
						"Should claim from the open time when Start is zero",
						func(ctx SpecContext) {
							Expect(unary.Write(
								ctx,
								db,
								1*telem.SecondTS,
								telem.NewSeriesSecondsTSV(1, 2, 3),
							)).To(Succeed())
							w, _ := MustSucceed2(db.OpenWriter(ctx, unary.WriterConfig{
								Subject: control.Subject{Key: "foo", Name: "foo"},
							}))
							Expect(deleteRange(
								ctx,
								db,
								(1 * telem.SecondTS).Range(4*telem.SecondTS),
							)).To(Succeed())
							MustSucceed(w.Close())
						},
					)
					It(
						"Should not check stored data at open when Start is zero",
						func(ctx SpecContext) {
							now := telem.Now()
							Expect(unary.Write(
								ctx,
								db,
								now.Add(-telem.Hour),
								telem.NewSeriesV(
									now.Add(-telem.Hour),
									now.Add(telem.Hour),
								),
							)).To(Succeed())
							w, _ := MustSucceed2(db.OpenWriter(ctx, unary.WriterConfig{
								Subject: control.Subject{Key: "foo", Name: "foo"},
							}))
							first := now.Add(2 * telem.Hour)
							w.SetDomainStart(first)
							MustSucceed(w.Write(telem.NewSeriesV(first)))
							Expect(MustSucceed(w.Commit(ctx))).To(Equal(first + 1))
							MustSucceed(w.Close())
						},
					)
					It(
						"Should fail when the domain start reaches another region",
						func(ctx SpecContext) {
							w1, _ := MustSucceed2(db.OpenWriter(ctx, unary.WriterConfig{
								Start:   1 * telem.SecondTS,
								End:     3 * telem.SecondTS,
								Subject: control.Subject{Key: "foo", Name: "foo"},
							}))
							w2, _ := MustSucceed2(db.OpenWriter(ctx, unary.WriterConfig{
								Start:   10 * telem.SecondTS,
								Subject: control.Subject{Key: "bar", Name: "bar"},
							}))
							w2.SetDomainStart(2 * telem.SecondTS)
							Expect(
								w2.Write(telem.NewSeriesSecondsTSV(2, 3)),
							).Error().To(And(
								MatchError(validate.ErrValidation),
								MatchError(
									ContainSubstring("cannot write to time range"),
								),
							))
							MustSucceed(w2.Close())
							MustSucceed(w1.Close())
						},
					)
					It(
						"Should not delete a domain that starts before the claim",
						func(ctx SpecContext) {
							w, _ := MustSucceed2(db.OpenWriter(ctx, unary.WriterConfig{
								Start:   10 * telem.SecondTS,
								Subject: control.Subject{Key: "foo", Name: "foo"},
							}))
							w.SetDomainStart(5 * telem.SecondTS)
							MustSucceed(w.Write(telem.NewSeriesSecondsTSV(5, 6, 7)))
							MustSucceed(w.Commit(ctx))
							Expect(deleteRange(
								ctx,
								db,
								(5 * telem.SecondTS).Range(7*telem.SecondTS),
							)).To(MatchError(control.ErrUnauthorized))
							Expect(deleteRange(
								ctx,
								db,
								(1 * telem.SecondTS).Range(5*telem.SecondTS),
							)).To(Succeed())
							MustSucceed(w.Close())
							Expect(deleteRange(
								ctx,
								db,
								(5 * telem.SecondTS).Range(7*telem.SecondTS),
							)).To(Succeed())
						},
					)
					It(
						"Should start the domain where SetDomainStart sets it",
						func(ctx SpecContext) {
							w, _ := MustSucceed2(db.OpenWriter(ctx, unary.WriterConfig{
								Start:   10 * telem.SecondTS,
								Subject: control.Subject{Key: "foo", Name: "foo"},
							}))
							w.SetDomainStart(5 * telem.SecondTS)
							MustSucceed(w.Write(telem.NewSeriesSecondsTSV(5, 6, 7)))
							Expect(
								MustSucceed(w.Commit(ctx)),
							).To(Equal(7*telem.SecondTS + 1))
							MustSucceed(w.Close())
							Expect(MustSucceed(hasDataFor(
								ctx,
								db,
								(5 * telem.SecondTS).Range(6*telem.SecondTS),
							))).To(BeTrue())
						},
					)
					It(
						"Should fail the first write when stored data holds the domain start",
						func(ctx SpecContext) {
							Expect(unary.Write(
								ctx,
								db,
								10*telem.SecondTS,
								telem.NewSeriesSecondsTSV(10, 11, 12, 13),
							)).To(Succeed())
							w, _ := MustSucceed2(db.OpenWriter(ctx, unary.WriterConfig{
								Start:   20 * telem.SecondTS,
								Subject: control.Subject{Key: "foo", Name: "foo"},
							}))
							w.SetDomainStart(12 * telem.SecondTS)
							Expect(
								w.Write(telem.NewSeriesSecondsTSV(12, 20)),
							).Error().To(And(
								MatchError(domain.ErrWriteConflict),
								MatchError(ContainSubstring("cannot start writer")),
							))
							MustSucceed(w.Close())
						},
					)
				})
				Describe("Open", func() {
					It(
						"Should not allow opening a writer if the specified end timestamp is before the start",
						func(ctx SpecContext) {
							Expect(db.OpenWriter(
								ctx,
								unary.WriterConfig{
									Start:   10,
									End:     3,
									Subject: control.Subject{Key: "foo", Name: "foo"},
								},
							)).Error().To(MatchError(ContainSubstring("end timestamp must be after")))
						},
					)

					It(
						"Should not allow opening a writer without a subject key",
						func(ctx SpecContext) {
							Expect(db.OpenWriter(
								ctx,
								unary.WriterConfig{Start: 3, End: 10},
							)).Error().To(MatchError(ContainSubstring("subject.key: required")))
						},
					)
				})
			})
			Describe("Channel Indexed", func() {
				var (
					dataDB  *unary.DB
					dataFS  fs.FS
					indexDB *unary.DB
					indexFS fs.FS
					index   = GenerateChannelKey()
					data    = GenerateChannelKey()
				)
				BeforeEach(func(ctx SpecContext) {
					fs := openFS()
					indexFS = MustSucceed(fs.Sub("index"))
					indexDB = MustOpen(unary.Open(ctx, unary.Config{
						FS:        indexFS,
						MetaCodec: json.Codec,
						Channel: channel.Channel{
							Key:      index,
							Name:     "Cayley",
							DataType: telem.TimestampT,
							IsIndex:  true,
						},
						FileSize: telem.Size(
							10*telem.TimestampT.Density(),
						) * telem.Byte,
						Instrumentation: PanicLogger(),
					}))
					dataFS = MustSucceed(fs.Sub("data"))
					dataDB = MustOpen(unary.Open(ctx, unary.Config{
						FS:        dataFS,
						MetaCodec: json.Codec,
						Channel: channel.Channel{
							Key:      data,
							Name:     "Maxwell",
							DataType: telem.Int64T,
							Index:    index,
						},
						FileSize: telem.Size(
							5*telem.Int64T.Density(),
						) * telem.Byte,
						Instrumentation: PanicLogger(),
					}))
					dataDB.SetIndex(indexDB.Index())
				})
				Specify("Happy Path", func(ctx SpecContext) {
					Expect(
						unary.Write(
							ctx,
							indexDB,
							10*telem.SecondTS,
							telem.NewSeriesSecondsTSV(
								10,
								11,
								12,
								13,
								14,
								15,
								16,
								17,
								18,
								19,
								20,
							),
						),
					).To(Succeed())
					w, t := MustSucceed2(dataDB.OpenWriter(ctx, unary.WriterConfig{
						Start:   10 * telem.SecondTS,
						Subject: control.Subject{Key: "foo", Name: "foo"},
					}))
					By("Taking control of the DB")
					Expect(
						dataDB.LeadingControlState().Subject,
					).To(Equal(control.Subject{Key: "foo", Name: "foo"}))
					Expect(t.Occurred()).To(BeTrue())
					Expect(
						MustSucceed(
							w.Write(
								telem.NewSeries(
									[]int64{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10},
								),
							),
						),
					).To(Equal(telem.NewAlignment(telem.LeadingDomain+1, 0)))
					Expect(MustSucceed(w.Commit(ctx))).To(Equal(20*telem.SecondTS + 1))
					t = MustSucceed(w.Close())
					Expect(t.Occurred()).To(BeTrue())
					By("Releasing control of the DB")
					Expect(dataDB.LeadingControlState()).To(BeNil())
				})
				Specify(
					"Commit end after a control handoff",
					func(ctx SpecContext) {
						Expect(unary.Write(
							ctx,
							indexDB,
							10*telem.SecondTS,
							telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15),
						)).To(Succeed())
						w1, _ := MustSucceed2(dataDB.OpenWriter(ctx, unary.WriterConfig{
							Start:     10 * telem.SecondTS,
							Authority: control.AuthorityAbsolute - 1,
							Subject:   control.Subject{Key: "foo", Name: "foo"},
						}))
						MustSucceed(w1.Write(telem.NewSeries([]int64{0, 1})))
						Expect(
							MustSucceed(w1.Commit(ctx)),
						).To(Equal(11*telem.SecondTS + 1))
						w2, _ := MustSucceed2(dataDB.OpenWriter(ctx, unary.WriterConfig{
							Start:     12 * telem.SecondTS,
							Authority: control.AuthorityAbsolute,
							Subject:   control.Subject{Key: "bar", Name: "bar"},
						}))
						MustSucceed(w2.Write(telem.NewSeries([]int64{2, 3})))
						Expect(
							MustSucceed(w2.Commit(ctx)),
						).To(Equal(13*telem.SecondTS + 1))
						MustSucceed(w2.Close())
						MustSucceed(w1.Close())
					},
				)
				Specify("Open Writer domain overlap", func(ctx SpecContext) {
					Expect(
						unary.Write(
							ctx,
							indexDB,
							10*telem.SecondTS,
							telem.NewSeriesSecondsTSV(
								10,
								11,
								12,
								13,
								14,
								15,
								16,
								17,
								18,
								19,
								20,
							),
						),
					).To(Succeed())
					w, _ := MustSucceed2(dataDB.OpenWriter(ctx, unary.WriterConfig{
						Start:   10 * telem.SecondTS,
						Subject: control.Subject{Key: "foo", Name: "foo"},
					}))
					Expect(
						MustSucceed(w.Write(telem.NewSeries([]int64{0, 1, 2, 3, 4}))),
					).To(Equal(telem.NewAlignment(telem.LeadingDomain+1, 0)))
					Expect(MustSucceed(w.Commit(ctx))).To(Equal(14*telem.SecondTS + 1))
					MustSucceed(w.Close())

					Expect(dataDB.OpenWriter(ctx, unary.WriterConfig{
						Start:   12 * telem.SecondTS,
						Subject: control.Subject{Key: "foo", Name: "foo"},
					})).Error().To(And(
						MatchError(ContainSubstring("channel [Maxwell]<%d>", data)),
						MatchError(ContainSubstring("overlaps")),
					))
				})
				Describe("Auto file switch", func() {
					Specify(
						"File cutoff on commit with no preset end",
						func(ctx SpecContext) {
							w1, _ := MustSucceed2(
								indexDB.OpenWriter(
									ctx,
									unary.WriterConfig{
										Start: 10 * telem.SecondTS,
										Subject: control.Subject{
											Key:  "foo",
											Name: "foo",
										},
									},
								),
							)
							w2, _ := MustSucceed2(
								dataDB.OpenWriter(
									ctx,
									unary.WriterConfig{
										Start: 10 * telem.SecondTS,
										Subject: control.Subject{
											Key:  "moo",
											Name: "moo",
										},
									},
								),
							)

							By("Writing telemetry")
							MustSucceed(
								w1.Write(
									telem.NewSeriesSecondsTSV(
										10,
										11,
										13,
										14,
										15,
										16,
										17,
									),
								),
							)
							MustSucceed(
								w2.Write(
									telem.NewSeriesV[int64](
										100,
										101,
										103,
										104,
										105,
										106,
										107,
									),
								),
							)

							By(
								"Asserting that both writers have still written to one file",
							)
							l := filterDataFiles(MustSucceed(indexFS.List("")))
							Expect(l).To(HaveLen(1))
							Expect(
								l[0].Size(),
							).To(Equal(int64(7 * telem.Int64T.Density())))

							l = filterDataFiles(MustSucceed(indexFS.List("")))
							Expect(l).To(HaveLen(1))
							Expect(
								l[0].Size(),
							).To(Equal(int64(7 * telem.Int64T.Density())))

							By("Committing the data")
							Expect(w1.Commit(ctx)).To(Equal(17*telem.SecondTS + 1))
							Expect(w2.Commit(ctx)).To(Equal(17*telem.SecondTS + 1))

							By("Writing more telemetry")
							MustSucceed(
								w1.Write(
									telem.NewSeriesSecondsTSV(23, 29, 31, 37, 41, 43),
								),
							)
							MustSucceed(
								w2.Write(
									telem.NewSeriesV[int64](
										203,
										209,
										301,
										307,
										401,
										403,
									),
								),
							)

							By(
								"Asserting that the second writer is now writing to a different file",
							)
							l = filterDataFiles(MustSucceed(indexFS.List("")))
							Expect(l).To(HaveLen(1))
							Expect(
								l[0].Size(),
							).To(Equal(int64(13 * telem.Int64T.Density())))

							l = filterDataFiles(MustSucceed(dataFS.List("")))
							Expect(l).To(HaveLen(2))
							Expect(
								[]int64{l[0].Size(), l[1].Size()},
							).To(ConsistOf(int64(7*telem.Int64T.Density()), int64(6*telem.Int64T.Density())))

							By("Committing the data")
							Expect(w1.Commit(ctx)).To(Equal(43*telem.SecondTS + 1))
							Expect(w2.Commit(ctx)).To(Equal(43*telem.SecondTS + 1))

							By("Writing more telemetry")
							MustSucceed(w1.Write(telem.NewSeriesSecondsTSV(47, 53)))

							By(
								"Asserting that the first writer is now writing to a different file",
							)
							l = filterDataFiles(MustSucceed(indexFS.List("")))
							Expect(l).To(HaveLen(2))
							Expect(
								[]int64{l[0].Size(), l[1].Size()},
							).To(ConsistOf(int64(13*telem.Int64T.Density()), int64(2*telem.Int64T.Density())))

							Expect(w1.Commit(ctx)).To(Equal(53*telem.SecondTS + 1))

							MustSucceed(w1.Close())
							MustSucceed(w2.Close())

							By("Asserting that the data is correct", func() {
								i := MustSucceed(dataDB.OpenIterator(
									unary.IteratorConfig{Bounds: telem.TimeRangeMax},
								))
								Expect(i.SeekFirst(ctx)).To(BeTrue())
								Expect(i.Next(ctx, telem.TimeSpanMax)).To(BeTrue())
								f := i.Value()
								Expect(
									f.SeriesAt(0),
								).To(MatchSeriesDataV[int64](100, 101, 103, 104, 105, 106, 107))
								Expect(
									f.SeriesAt(0).TimeRange,
								).To(Equal((10 * telem.SecondTS).Range(17*telem.SecondTS + 1)))
								Expect(
									f.SeriesAt(1),
								).To(MatchSeriesDataV[int64](203, 209, 301, 307, 401, 403))
								Expect(
									f.SeriesAt(1).TimeRange,
								).To(Equal((17*telem.SecondTS + 1).Range(43*telem.SecondTS + 1)))
								Expect(i.Close()).To(Succeed())
							})
						},
					)
					Specify(
						"Special case where the file exceeds limit by 1",
						func(ctx SpecContext) {
							w1, _ := MustSucceed2(
								indexDB.OpenWriter(
									ctx,
									unary.WriterConfig{
										Start: 10 * telem.SecondTS,
										Subject: control.Subject{
											Key:  "foo",
											Name: "foo",
										},
									},
								),
							)
							w2, _ := MustSucceed2(
								dataDB.OpenWriter(
									ctx,
									unary.WriterConfig{
										Start: 10 * telem.SecondTS,
										Subject: control.Subject{
											Key:  "moo",
											Name: "moo",
										},
									},
								),
							)

							By("Writing telemetry")
							MustSucceed(
								w1.Write(
									telem.NewSeriesSecondsTSV(
										10,
										11,
										13,
										14,
										15,
										16,
										17,
									),
								),
							)
							MustSucceed(
								w2.Write(
									telem.NewSeriesV[int64](
										100,
										101,
										103,
										104,
										105,
										106,
										107,
									),
								),
							)

							By(
								"Asserting that both writers have still written to one file",
							)
							l := filterDataFiles(MustSucceed(indexFS.List("")))
							Expect(l).To(HaveLen(1))
							Expect(
								l[0].Size(),
							).To(Equal(int64(7 * telem.Int64T.Density())))

							l = filterDataFiles(MustSucceed(indexFS.List("")))
							Expect(l).To(HaveLen(1))
							Expect(
								l[0].Size(),
							).To(Equal(int64(7 * telem.Int64T.Density())))

							By("Committing the data")
							Expect(w1.Commit(ctx)).To(Equal(17*telem.SecondTS + 1))
							Expect(w2.Commit(ctx)).To(Equal(17*telem.SecondTS + 1))

							By("Writing more telemetry")
							MustSucceed(
								w1.Write(
									telem.NewSeriesSecondsTSV(23, 29, 31, 37, 41, 43),
								),
							)
							MustSucceed(
								w2.Write(
									telem.NewSeriesV[int64](
										203,
										209,
										301,
										307,
										401,
										403,
									),
								),
							)

							By(
								"Asserting that the second writer is now writing to a different file",
							)
							l = filterDataFiles(MustSucceed(indexFS.List("")))
							Expect(l).To(HaveLen(1))
							Expect(
								l[0].Size(),
							).To(Equal(int64(13 * telem.Int64T.Density())))

							l = filterDataFiles(MustSucceed(dataFS.List("")))
							Expect(l).To(HaveLen(2))
							Expect(
								[]int64{l[0].Size(), l[1].Size()},
							).To(ConsistOf(int64(7*telem.Int64T.Density()), int64(6*telem.Int64T.Density())))

							By("Committing the data")
							Expect(w1.Commit(ctx)).To(Equal(43*telem.SecondTS + 1))
							Expect(w2.Commit(ctx)).To(Equal(43*telem.SecondTS + 1))

							By("Writing more telemetry")
							MustSucceed(w1.Write(telem.NewSeriesSecondsTSV(47, 53)))

							By(
								"Asserting that the first writer is now writing to a different file",
							)
							l = filterDataFiles(MustSucceed(indexFS.List("")))
							Expect(l).To(HaveLen(2))
							Expect(
								[]int64{l[0].Size(), l[1].Size()},
							).To(ConsistOf(int64(13*telem.Int64T.Density()), int64(2*telem.Int64T.Density())))

							Expect(w1.Commit(ctx)).To(Equal(53*telem.SecondTS + 1))

							MustSucceed(w1.Close())
							MustSucceed(w2.Close())

							By("Asserting that the data is correct", func() {
								i := MustSucceed(dataDB.OpenIterator(
									unary.IterRange(telem.TimeRangeMax),
								))
								Expect(i.SeekFirst(ctx)).To(BeTrue())
								Expect(i.Next(ctx, telem.TimeSpanMax)).To(BeTrue())
								f := i.Value()
								Expect(f.SeriesAt(0).Len()).To(Equal(int64(7)))
								Expect(
									f.SeriesAt(0).TimeRange,
								).To(Equal((10 * telem.SecondTS).Range(17*telem.SecondTS + 1)))
								Expect(f.SeriesAt(1).Len()).To(Equal(int64(6)))
								Expect(
									f.SeriesAt(1).TimeRange,
								).To(Equal((17*telem.SecondTS + 1).Range(43*telem.SecondTS + 1)))
								Expect(
									f.Get(data).Data(),
								).To(Equal(telem.NewSeriesV[int64](100, 101, 103, 104, 105, 106, 107, 203, 209, 301, 307, 401, 403).Data))
								Expect(i.Close()).To(Succeed())
							})
						},
					)
					Specify(
						"File cutoff on commit with preset end",
						func(ctx SpecContext) {
							w1, _ := MustSucceed2(
								indexDB.OpenWriter(
									ctx,
									unary.WriterConfig{
										Start: 10 * telem.SecondTS,
										End:   100 * telem.SecondTS,
										Subject: control.Subject{
											Key:  "foo",
											Name: "foo",
										},
									},
								),
							)
							w2, _ := MustSucceed2(
								dataDB.OpenWriter(
									ctx,
									unary.WriterConfig{
										Start: 10 * telem.SecondTS,
										End:   100 * telem.SecondTS,
										Subject: control.Subject{
											Key:  "moo",
											Name: "moo",
										},
									},
								),
							)

							By("Writing telemetry")
							MustSucceed(
								w1.Write(
									telem.NewSeriesSecondsTSV(
										10,
										11,
										13,
										14,
										15,
										16,
										17,
										18,
										20,
										23,
										25,
									),
								),
							)
							MustSucceed(
								w2.Write(
									telem.NewSeriesV[int64](
										100,
										101,
										103,
										104,
										105,
										106,
										107,
										108,
										200,
										203,
										205,
									),
								),
							)

							By("Committing the data")
							Expect(w1.Commit(ctx)).To(Equal(25*telem.SecondTS + 1))
							Expect(w2.Commit(ctx)).To(Equal(25*telem.SecondTS + 1))

							By("Writing more telemetry")
							MustSucceed(
								w1.Write(telem.NewSeriesSecondsTSV(29, 31, 37, 41, 43)),
							)
							MustSucceed(
								w2.Write(
									telem.NewSeriesV[int64](209, 301, 307, 401, 403),
								),
							)

							By("Committing the data")
							Expect(w1.Commit(ctx)).To(Equal(43*telem.SecondTS + 1))
							Expect(w2.Commit(ctx)).To(Equal(43*telem.SecondTS + 1))

							By(
								"Asserting that both writers are now writing to a different file",
							)
							l := filterDataFiles(MustSucceed(indexFS.List("")))
							Expect(l).To(HaveLen(2))
							Expect(
								[]int64{l[0].Size(), l[1].Size()},
							).To(ConsistOf(int64(11*telem.Int64T.Density()), int64(5*telem.Int64T.Density())))

							l = filterDataFiles(MustSucceed(dataFS.List("")))
							Expect(l).To(HaveLen(3))
							Expect(
								[]int64{l[0].Size(), l[1].Size(), l[2].Size()},
							).To(ConsistOf(int64(11*telem.Int64T.Density()), int64(5*telem.Int64T.Density()), int64(0)))

							MustSucceed(w1.Close())
							MustSucceed(w2.Close())

							By("Asserting that the data is correct", func() {
								i := MustSucceed(dataDB.OpenIterator(
									unary.IterRange(telem.TimeRangeMax),
								))
								Expect(i.SeekFirst(ctx)).To(BeTrue())
								Expect(i.Next(ctx, telem.TimeSpanMax)).To(BeTrue())
								f := i.Value()
								Expect(f.SeriesAt(0).Len()).To(Equal(int64(11)))
								Expect(f.SeriesAt(1).Len()).To(Equal(int64(5)))
								Expect(
									f.Get(data).Data(),
								).To(Equal(telem.NewSeriesV[int64](100, 101, 103, 104, 105, 106, 107, 108, 200, 203, 205, 209, 301, 307, 401, 403).Data))
								Expect(
									f.SeriesAt(0).TimeRange,
								).To(Equal((10 * telem.SecondTS).Range(25*telem.SecondTS + 1)))
								Expect(
									f.SeriesAt(1).TimeRange,
								).To(Equal((25*telem.SecondTS + 1).Range(43*telem.SecondTS + 1)))
								Expect(i.Close()).To(Succeed())
							})
						},
					)

					Specify("Just enough data to switch files", func(ctx SpecContext) {
						w1, _ := MustSucceed2(
							indexDB.OpenWriter(
								ctx,
								unary.WriterConfig{
									Start:   10 * telem.SecondTS,
									End:     100 * telem.SecondTS,
									Subject: control.Subject{Key: "foo", Name: "foo"},
								},
							),
						)
						w2, _ := MustSucceed2(
							dataDB.OpenWriter(
								ctx,
								unary.WriterConfig{
									Start:   10 * telem.SecondTS,
									End:     100 * telem.SecondTS,
									Subject: control.Subject{Key: "moo", Name: "moo"},
								},
							),
						)

						By("Writing telemetry")
						MustSucceed(w1.Write(telem.NewSeriesSecondsTSV(10)))
						MustSucceed(w2.Write(telem.NewSeriesV[int64](100)))

						By("Committing the data")
						Expect(w1.Commit(ctx)).To(Equal(10*telem.SecondTS + 1))
						Expect(w2.Commit(ctx)).To(Equal(10*telem.SecondTS + 1))

						By("Writing more telemetry")
						MustSucceed(
							w1.Write(
								telem.NewSeriesSecondsTSV(
									11,
									12,
									13,
									14,
									15,
									16,
									17,
									18,
									19,
								),
							),
						)
						MustSucceed(
							w2.Write(
								telem.NewSeriesV[int64](
									101,
									102,
									103,
									104,
									105,
									106,
									107,
									108,
									109,
								),
							),
						)

						By("Committing the data")
						Expect(w1.Commit(ctx)).To(Equal(19*telem.SecondTS + 1))
						Expect(w2.Commit(ctx)).To(Equal(19*telem.SecondTS + 1))

						By("Asserting that both writers have only written to one file")
						l := filterDataFiles(MustSucceed(indexFS.List("")))
						Expect(l).To(HaveLen(2))
						Expect(
							[]int64{l[0].Size(), l[1].Size()},
						).To(ConsistOf(int64(10*telem.Int64T.Density()), int64(0)))

						l = filterDataFiles(MustSucceed(dataFS.List("")))
						Expect(l).To(HaveLen(2))
						Expect(
							[]int64{l[0].Size(), l[1].Size()},
						).To(ConsistOf(int64(10*telem.Int64T.Density()), int64(0)))

						MustSucceed(w1.Close())
						MustSucceed(w2.Close())

						By("Asserting that the data is correct", func() {
							i := MustSucceed(dataDB.OpenIterator(
								unary.IteratorConfig{Bounds: telem.TimeRangeMax},
							))
							Expect(i.SeekFirst(ctx)).To(BeTrue())
							Expect(i.Next(ctx, telem.TimeSpanMax)).To(BeTrue())
							f := i.Value()
							Expect(f.SeriesAt(0).Len()).To(Equal(int64(10)))
							Expect(
								f.SeriesAt(0).Data,
							).To(Equal(telem.NewSeriesV[int64](100, 101, 102, 103, 104, 105, 106, 107, 108, 109).Data))
							Expect(
								f.SeriesAt(0).TimeRange,
							).To(Equal((10 * telem.SecondTS).Range(19*telem.SecondTS + 1)))
							Expect(i.Close()).To(Succeed())
						})
					})
				})
			})

			Describe("Control", func() {
				var (
					db *unary.DB
					fs fs.FS
				)
				BeforeEach(func(ctx SpecContext) {
					fs = openFS()
					db = MustOpen(unary.Open(ctx, unary.Config{
						FS:        fs,
						MetaCodec: json.Codec,
						Channel: channel.Channel{
							Name:     "Frederick",
							Key:      2,
							DataType: telem.TimestampT,
							IsIndex:  true,
						},
						Instrumentation: PanicLogger(),
					}))
				})
				Describe("Index", func() {
					Specify("Control Handoff", func(ctx SpecContext) {
						w1, t := MustSucceed2(db.OpenWriter(ctx, unary.WriterConfig{
							Start:     10 * telem.SecondTS,
							Authority: control.AuthorityAbsolute - 1,
							Subject:   control.Subject{Key: "foo", Name: "foo"},
						}))
						Expect(t.Occurred()).To(BeTrue())
						Expect(
							MustSucceed(
								w1.Write(telem.NewSeriesSecondsTSV(0, 1, 2, 3, 4, 5)),
							),
						).To(Equal(telem.NewAlignment(telem.LeadingDomain+1, 0)))
						w2, t := MustSucceed2(db.OpenWriter(ctx, unary.WriterConfig{
							Start:     10 * telem.SecondTS,
							Authority: control.AuthorityAbsolute,
							Subject:   control.Subject{Key: "bar", Name: "bar"},
						}))
						Expect(t.Occurred()).To(BeTrue())
						Expect(
							MustSucceed(
								w2.Write(telem.NewSeriesSecondsTSV(6, 7, 8, 9, 10, 11)),
							),
						).To(Equal(telem.NewAlignment(telem.LeadingDomain+1, 6)))
						a, err := w1.Write(
							telem.NewSeriesSecondsTSV(12, 13, 14, 15, 16, 17),
						)
						Expect(err).To(MatchError(control.ErrUnauthorized))
						Expect(a).To(Equal(telem.Alignment(0)))
						Expect(
							w1.Commit(ctx),
						).Error().
							To(MatchError(control.ErrUnauthorized))
						t = MustSucceed(w2.Close())
						Expect(t.Occurred()).To(BeTrue())
						Expect(
							MustSucceed(
								w1.Write(
									telem.NewSeriesSecondsTSV(12, 13, 14, 15, 16, 17),
								),
							),
						).To(Equal(telem.NewAlignment(telem.LeadingDomain+1, 12)))
						Expect(
							MustSucceed(w1.Commit(ctx)),
						).To(Equal(17*telem.SecondTS + 1))
						t = MustSucceed(w1.Close())
						Expect(t.Occurred()).To(BeTrue())
					})

					Specify(
						"Concurrent writes and commits across a control handoff",
						func(ctx SpecContext) {
							w1, _ := MustSucceed2(db.OpenWriter(ctx, unary.WriterConfig{
								Start:     10 * telem.SecondTS,
								Authority: control.AuthorityAbsolute - 1,
								Subject:   control.Subject{Key: "foo", Name: "foo"},
							}))
							started := make(chan struct{})
							stopped := make(chan struct{})
							go func() {
								defer GinkgoRecover()
								defer close(stopped)
								for i := range telem.TimeStamp(1_000_000) {
									if i == 10 {
										close(started)
									}
									ts := 10*telem.SecondTS + i
									a, err := w1.Write(telem.NewSeriesV(ts))
									if err != nil {
										Expect(
											err,
										).To(MatchError(control.ErrUnauthorized))
										Expect(a).To(Equal(telem.Alignment(0)))
										return
									}
									end, err := w1.Commit(ctx)
									if err != nil {
										Expect(
											err,
										).To(MatchError(control.ErrUnauthorized))
										Expect(end).To(Equal(telem.TimeStamp(0)))
										return
									}
								}
							}()
							Eventually(started).Should(BeClosed())
							w2, t := MustSucceed2(db.OpenWriter(ctx, unary.WriterConfig{
								Start:     20 * telem.SecondTS,
								Authority: control.AuthorityAbsolute,
								Subject:   control.Subject{Key: "bar", Name: "bar"},
							}))
							Expect(t.From).ToNot(BeNil())
							Expect(t.To).ToNot(BeNil())
							for i := range telem.TimeStamp(10) {
								MustSucceed(
									w2.Write(telem.NewSeriesV(20*telem.SecondTS + i)),
								)
								MustSucceed(w2.Commit(ctx))
							}
							Eventually(stopped).Should(BeClosed())
							MustSucceed(w2.Close())
							MustSucceed(w1.Close())
						},
					)

					Specify(
						"Domain start of a region another writer has written",
						func(ctx SpecContext) {
							w1, _ := MustSucceed2(db.OpenWriter(ctx, unary.WriterConfig{
								Start:     10 * telem.SecondTS,
								Authority: control.AuthorityAbsolute - 1,
								Subject:   control.Subject{Key: "foo", Name: "foo"},
							}))
							MustSucceed(w1.Write(telem.NewSeriesSecondsTSV(10, 11)))
							w2, _ := MustSucceed2(db.OpenWriter(ctx, unary.WriterConfig{
								Start:     20 * telem.SecondTS,
								Authority: control.AuthorityAbsolute,
								Subject:   control.Subject{Key: "bar", Name: "bar"},
							}))
							w2.SetDomainStart(20 * telem.SecondTS)
							MustSucceed(w2.Write(telem.NewSeriesSecondsTSV(12, 13)))
							Expect(
								MustSucceed(w2.Commit(ctx)),
							).To(Equal(13*telem.SecondTS + 1))
							MustSucceed(w2.Close())
							MustSucceed(w1.Close())
							Expect(MustSucceed(hasDataFor(
								ctx,
								db,
								(10 * telem.SecondTS).Range(11*telem.SecondTS),
							))).To(BeTrue())
						},
					)
				})
				Describe("Waiting for a file descriptor", func() {
					var (
						writers []*unary.Writer
						opened  chan *unary.Writer
					)
					open := func(ctx context.Context, i int) *unary.Writer {
						GinkgoHelper()
						start := telem.TimeStamp(i+1) * telem.SecondTS
						w, _ := MustSucceed2(db.OpenWriter(ctx, unary.WriterConfig{
							Start: start,
							End:   start + telem.SecondTS,
							Subject: control.Subject{
								Key:  strconv.Itoa(i),
								Name: "test_writer",
							},
						}))
						return w
					}
					acquiringWriter := func() bool {
						buf := make([]byte, 1<<20)
						buf = buf[:runtime.Stack(buf, true)]
						return strings.Contains(string(buf), ").acquireWriter(")
					}
					closeWriters := func() {
						GinkgoHelper()
						var waiting *unary.Writer
						Eventually(opened).Should(Receive(&waiting))
						MustSucceed(waiting.Close())
						for _, w := range writers[1:] {
							MustSucceed(w.Close())
						}
					}
					BeforeEach(func(ctx SpecContext) {
						writers = make([]*unary.Writer, 100)
						for i := range writers {
							writers[i] = open(ctx, i)
						}
						opened = make(chan *unary.Writer, 1)
						go func() {
							defer GinkgoRecover()
							opened <- open(context.Background(), len(writers))
						}()
						Eventually(acquiringWriter).Should(BeTrue())
					})
					It("Should close a writer", func() {
						closed := make(chan struct{})
						go func() {
							defer GinkgoRecover()
							defer close(closed)
							MustSucceed(writers[0].Close())
						}()
						Eventually(closed).Should(BeClosed())
						closeWriters()
					})
					It("Should make WriteCursor wait for the opening writer", func() {
						cursor := make(chan telem.Alignment, 1)
						go func() {
							defer GinkgoRecover()
							cursor <- MustSucceed(db.WriteCursor(101 * telem.SecondTS))
						}()
						Consistently(cursor, 50*time.Millisecond).ShouldNot(Receive())
						MustSucceed(writers[0].Close())
						Eventually(
							cursor,
						).Should(Receive(Equal(telem.NewAlignment(telem.LeadingDomain+101, 0))))
						closeWriters()
					})
				})
				Describe("ErrOnUnauthorizedOpen", func() {
					It(
						"Should return an error if the write does not acquire control",
						func(ctx SpecContext) {
							w1, t := MustSucceed2(db.OpenWriter(ctx, unary.WriterConfig{
								Start:     10 * telem.SecondTS,
								Authority: control.AuthorityAbsolute,
								Subject: control.Subject{
									Key:  "foo",
									Name: "foo",
								},
								ErrOnUnauthorizedOpen: new(true),
							}))
							Expect(t.Occurred()).To(BeTrue())
							w2, t, err := db.OpenWriter(ctx, unary.WriterConfig{
								Start:     10 * telem.SecondTS,
								Authority: control.AuthorityAbsolute - 1,
								Subject: control.Subject{
									Key:  "bar",
									Name: "bar",
								},
								ErrOnUnauthorizedOpen: new(true),
							})
							Expect(t.Occurred()).To(BeFalse())
							Expect(err).To(MatchError(control.ErrUnauthorized))
							Expect(w2).To(BeNil())
							t = MustSucceed(w1.Close())
							Expect(t.Occurred()).To(BeTrue())
							Expect(t.IsRelease()).To(BeTrue())
						},
					)
				})
				Describe("Control Subjects", func() {
					It(
						"Should return an error when attempting to open a writer with a duplicate control subject key",
						func(ctx SpecContext) {
							w1, t := MustSucceed2(db.OpenWriter(ctx, unary.WriterConfig{
								Start:   10 * telem.SecondTS,
								Subject: control.Subject{Key: "foo", Name: "foo"},
							}))
							Expect(t.Occurred()).To(BeTrue())
							w2, t, err := db.OpenWriter(ctx, unary.WriterConfig{
								Start:   10 * telem.SecondTS,
								Subject: control.Subject{Key: "foo", Name: "foo"},
							})
							Expect(t.Occurred()).To(BeFalse())
							Expect(
								err,
							).To(MatchError(ContainSubstring("already registered in the region")))
							Expect(w2).To(BeNil())
							MustSucceed(w1.Close())
						},
					)
				})
			})

			Describe("Close", Ordered, func() {
				var (
					db  *unary.DB
					fs  fs.FS
					key = GenerateChannelKey()
				)
				BeforeEach(func(ctx SpecContext) {
					fs = openFS()
					db = MustOpen(unary.Open(ctx, unary.Config{
						FS:        fs,
						MetaCodec: json.Codec,
						Channel: channel.Channel{
							Key:      key,
							Name:     "gauss",
							DataType: telem.TimestampT,
							IsIndex:  true,
						},
						Instrumentation: PanicLogger(),
					}))
				})
				It(
					"Should not allow operations on a closed writer",
					func(ctx SpecContext) {
						w, t := MustSucceed2(db.OpenWriter(ctx, unary.WriterConfig{
							Start:   10 * telem.SecondTS,
							Subject: control.Subject{Key: "foo", Name: "foo"},
						},
						))
						Expect(t.Occurred()).To(BeTrue())
						MustSucceed(w.Close())
						Expect(w.Commit(ctx)).Error().To(SatisfyAll(
							MatchError(unary.ErrWriterClosed),
							MatchError(ContainSubstring("channel [gauss]<%d>", key)),
						),
						)
						Expect(w.Write(telem.Series{Data: []byte{1, 2, 3}})).
							Error().To(MatchError(unary.ErrWriterClosed))
						Expect(w.Persist()).To(MatchError(unary.ErrWriterClosed))
						MustSucceed(w.Close())
					},
				)
				It(
					"Should not open a writer on a closed database",
					func(ctx SpecContext) {
						Expect(db.Close()).To(Succeed())
						_, _, err := db.OpenWriter(ctx, unary.WriterConfig{
							Start:   10 * telem.SecondTS,
							Subject: control.Subject{Key: "foo", Name: "foo"},
						},
						)
						Expect(err).To(MatchError(unary.ErrDBClosed))
						Expect(
							err,
						).To(MatchError(ContainSubstring("channel [gauss]<%d>", key)))
					},
				)
				It("Should not write on a closed database", func(ctx SpecContext) {
					Expect(db.Close()).To(Succeed())
					Expect(
						unary.Write(ctx, db, 0, telem.NewSeriesV[int64](0, 1, 2)),
					).To(MatchError(unary.ErrDBClosed))
				})
			})
		})
	}
})

var _ = Describe("Writer Persist", func() {
	It("Should write the index, so that a DB opened on the files sees each commit "+
		"before it", func(ctx SpecContext) {
		mem := MustSucceed(fs.NewMem().Sub("persist"))
		ch := channel.Channel{
			Key:      GenerateChannelKey(),
			Name:     "Mawson",
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		open := func() *unary.DB {
			GinkgoHelper()
			return MustSucceed(unary.Open(ctx, unary.Config{
				FS:              mem,
				MetaCodec:       json.Codec,
				Channel:         ch,
				Instrumentation: PanicLogger(),
			}))
		}
		stored := func() telem.Series {
			GinkgoHelper()
			db := open()
			defer func() { Expect(db.Close()).To(Succeed()) }()
			return MustSucceed(ReadUnary(ctx, db, telem.TimeRangeMax)).
				Get(ch.Key).Series[0]
		}
		db := open()
		w, _ := MustSucceed2(db.OpenWriter(ctx, unary.WriterConfig{
			Start:                    10 * telem.SecondTS,
			Subject:                  control.Subject{Key: "persist", Name: "persist"},
			EnableAutoCommit:         new(true),
			AutoIndexPersistInterval: telem.Hour,
		}))
		MustSucceed(w.Write(telem.NewSeriesSecondsTSV(10, 11, 12)))
		MustSucceed(w.Commit(ctx))
		Expect(w.Persist()).To(Succeed())
		Expect(stored().Unmarshal[telem.TimeStamp]()).To(Equal(
			[]telem.TimeStamp{
				10 * telem.SecondTS,
				11 * telem.SecondTS,
				12 * telem.SecondTS,
			},
		))
		MustSucceed(w.Close())
		Expect(db.Close()).To(Succeed())
	})
})

var _ = Describe("DB Persist", func() {
	It(
		"Should write the commits of a writer that it does not hold, so that a DB opened "+
			"on the files sees them",
		func(ctx SpecContext) {
			mem := MustSucceed(fs.NewMem().Sub("persist"))
			ch := channel.Channel{
				Key:      GenerateChannelKey(),
				Name:     "Scott",
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			open := func() *unary.DB {
				GinkgoHelper()
				return MustSucceed(unary.Open(ctx, unary.Config{
					FS:              mem,
					MetaCodec:       json.Codec,
					Channel:         ch,
					Instrumentation: PanicLogger(),
				}))
			}
			stored := func() int64 {
				GinkgoHelper()
				db := open()
				defer func() { Expect(db.Close()).To(Succeed()) }()
				return MustSucceed(
					ReadUnary(ctx, db, telem.TimeRangeMax),
				).Get(ch.Key).
					Len()
			}
			db := open()
			w, _ := MustSucceed2(db.OpenWriter(ctx, unary.WriterConfig{
				Start: 10 * telem.SecondTS,
				Subject: control.Subject{
					Key:  "persist",
					Name: "persist",
				},
				EnableAutoCommit:         new(true),
				AutoIndexPersistInterval: telem.Hour,
			}))
			MustSucceed(w.Write(telem.NewSeriesSecondsTSV(10, 11, 12)))
			MustSucceed(w.Commit(ctx))
			Expect(stored()).To(BeZero())
			Expect(db.Persist()).To(Succeed())
			Expect(stored()).To(Equal(int64(3)))
			MustSucceed(w.Close())
			Expect(db.Close()).To(Succeed())
		},
	)
})
