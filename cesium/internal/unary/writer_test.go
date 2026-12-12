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
	"slices"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/claim"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/index"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/internal/unary"
	"github.com/synnaxlabs/x/errors"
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
			item.Name() != "tombstone.domain"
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
						FS: fs,
						Channel: channel.Channel{
							Key:      2,
							DataType: telem.TimestampT,
							IsIndex:  true,
						},
						Instrumentation: PanicLogger(),
					}))
				})
				Describe("Skip", func() {
					skip := func(channel.Key) bool { return true }
					It(
						"Should skip a write when skip returns true",
						func(ctx SpecContext) {
							w := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
								Start: 10 * telem.SecondTS,
							}))
							a, skipped := MustSucceed2(
								w.WriteUnless(telem.NewSeriesSecondsTSV(10, 11), skip),
							)
							Expect(skipped).To(BeTrue())
							Expect(a).To(BeZero())
							Expect(w.WriteUnless(telem.NewSeriesSecondsTSV(12), nil)).
								To(Equal(telem.NewAlignment(telem.LeadingDomain+1, 0)))
							Expect(w.Close()).To(Succeed())
						},
					)
					It(
						"Should skip a commit when skip returns true",
						func(ctx SpecContext) {
							w := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
								Start: 10 * telem.SecondTS,
							}))
							MustSucceed2(
								w.WriteUnless(telem.NewSeriesSecondsTSV(10, 11), nil),
							)
							left, skipped := MustSucceed2(w.CommitHeldUnless(
								ctx,
								11*telem.SecondTS+1,
								nil,
								skip,
							))
							Expect(left).To(BeFalse())
							Expect(skipped).To(BeTrue())
							Expect(w.Close()).To(Succeed())
							Expect(
								MustSucceed(hasDataFor(ctx, db, telem.TimeRangeMax)),
							).
								To(BeFalse())
						},
					)
				})
				Specify("Happy Path", func(ctx SpecContext) {
					w := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
						Start: 10 * telem.SecondTS,
					}))
					v, _ := MustSucceed2(
						w.WriteUnless(
							telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15),
							nil,
						),
					)
					Expect(v).To(Equal(telem.NewAlignment(telem.LeadingDomain+1, 0)))
					Expect(
						MustSucceed2(
							w.WriteUnless(
								telem.NewSeriesSecondsTSV(16, 17, 18, 19, 20, 21),
								nil,
							),
						),
					).To(Equal(telem.NewAlignment(telem.LeadingDomain+1, 6)))
					Expect(MustSucceed(w.Commit(ctx))).To(Equal(21*telem.SecondTS + 1))
					Expect(w.Close()).To(Succeed())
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
					w := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
						Start: 10 * telem.SecondTS,
					}))

					By("Tracking the controlling writer's next write position")
					Expect(
						MustSucceed2(w.WriteUnless(telem.NewSeriesSecondsTSV(10), nil)),
					).
						To(Equal(telem.NewAlignment(telem.LeadingDomain+3, 0)))
					Expect(
						db.WriteCursor(10 * telem.SecondTS),
					).To(Equal(telem.NewAlignment(telem.LeadingDomain+3, 1)))
					Expect(
						MustSucceed2(
							w.WriteUnless(telem.NewSeriesSecondsTSV(11, 12), nil),
						),
					).
						To(Equal(telem.NewAlignment(telem.LeadingDomain+3, 1)))
					Expect(
						db.WriteCursor(10 * telem.SecondTS),
					).To(Equal(telem.NewAlignment(telem.LeadingDomain+3, 3)))

					Expect(w.Close()).To(Succeed())
				})
				It(
					"Should give out alignment domains that no writer of the channel takes",
					func(ctx SpecContext) {
						w := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
							Start: 10 * telem.SecondTS,
						}))
						Expect(
							MustSucceed2(
								w.WriteUnless(telem.NewSeriesSecondsTSV(10), nil),
							),
						).To(Equal(telem.NewAlignment(telem.LeadingDomain+1, 0)))
						Expect(db.NewAlignment()).
							To(Equal(telem.NewAlignment(telem.LeadingDomain+2, 0)))
						Expect(
							MustSucceed2(
								w.WriteUnless(telem.NewSeriesSecondsTSV(11), nil),
							),
						).To(Equal(telem.NewAlignment(telem.LeadingDomain+1, 1)))
						Expect(MustSucceed(w.Commit(ctx))).
							To(Equal(11*telem.SecondTS + 1))
						Expect(w.Close()).To(Succeed())
						next := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
							Start: 20 * telem.SecondTS,
						}))
						Expect(
							MustSucceed2(
								next.WriteUnless(telem.NewSeriesSecondsTSV(20), nil),
							),
						).To(Equal(telem.NewAlignment(telem.LeadingDomain+3, 0)))
						Expect(next.Close()).To(Succeed())
					},
				)
				Describe("Unstored", func() {
					var cfg unary.WriterConfig
					BeforeEach(func() {
						cfg = unary.WriterConfig{
							Start:    10 * telem.SecondTS,
							Unstored: new(true),
						}
					})
					It(
						"Should refuse a write that derives its alignment",
						func(ctx SpecContext) {
							w := MustSucceed(db.OpenWriter(ctx, cfg))
							Expect(
								w.WriteUnless(telem.NewSeriesSecondsTSV(10), nil),
							).Error().To(MatchError(ContainSubstring(
								"an unstored writer writes only at an alignment " +
									"that its caller gives",
							)))
							Expect(w.Close()).To(Succeed())
						},
					)
					It(
						"Should write at the given alignment and leave the next "+
							"position of the shared domain to the writers that store",
						func(ctx SpecContext) {
							live := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
								Start: 10 * telem.SecondTS,
							}))
							Expect(
								MustSucceed2(
									live.WriteUnless(
										telem.NewSeriesSecondsTSV(10, 11),
										nil,
									),
								),
							).To(Equal(telem.NewAlignment(telem.LeadingDomain+1, 0)))
							unstored := MustSucceed(db.OpenWriter(ctx, cfg))
							own := MustSucceed(db.NewAlignment())
							Expect(
								MustSucceed2(
									unstored.WriteAtUnless(
										telem.NewSeriesSecondsTSV(12, 13),
										own,
										0,
										nil,
									),
								),
							).To(Equal(own))
							Expect(db.WriteCursor(10 * telem.SecondTS)).
								To(Equal(telem.NewAlignment(telem.LeadingDomain+1, 2)))
							Expect(unstored.Close()).To(Succeed())
							Expect(
								MustSucceed2(
									live.WriteUnless(
										telem.NewSeriesSecondsTSV(14),
										nil,
									),
								),
							).To(Equal(telem.NewAlignment(telem.LeadingDomain+1, 2)))
							Expect(MustSucceed(live.Commit(ctx))).
								To(Equal(14*telem.SecondTS + 1))
							Expect(live.Close()).To(Succeed())
						},
					)
					DescribeTable(
						"Should end a held commit with a zero end at its own last "+
							"sample after a later commit of an unstored writer",
						func(ctx SpecContext, committed bool) {
							live := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
								Start: 10 * telem.SecondTS,
							}))
							MustSucceed2(
								live.WriteUnless(telem.NewSeriesSecondsTSV(10), nil),
							)
							if committed {
								Expect(MustSucceed(live.Commit(ctx))).
									To(Equal(10*telem.SecondTS + 1))
							}
							unstored := MustSucceed(db.OpenWriter(ctx, cfg))
							MustSucceed2(unstored.WriteAtUnless(
								telem.NewSeriesSecondsTSV(11),
								MustSucceed(db.NewAlignment()),
								0,
								nil,
							))
							MustSucceed2(unstored.CommitHeldUnless(
								ctx,
								11*telem.SecondTS+1,
								nil,
								nil,
							))
							Expect(unstored.Close()).To(Succeed())
							called := false
							left, skipped := MustSucceed2(live.CommitIndexHeldUnless(
								ctx,
								0,
								nil,
								nil,
								func() error {
									called = true
									return nil
								},
							))
							Expect(left).To(BeFalse())
							Expect(skipped).To(BeFalse())
							Expect(called).To(BeTrue())
							Expect(live.Close()).To(Succeed())
							f := MustSucceed(ReadUnary(ctx, db, telem.TimeRangeMax))
							Expect(SeriesAt(f, 0)).
								To(MatchSeriesData(telem.NewSeriesSecondsTSV(10)))
							Expect(slices.Collect(f.Series())).To(HaveExactElements(
								HaveField(
									"TimeRange",
									Equal((10 * telem.SecondTS).SpanRange(1)),
								),
							))
						},
						Entry("with no commit of its own", false),
						Entry("after a commit of its own", true),
					)
					It(
						"Should leave the end of a domain that a commit ended past its "+
							"last sample at a commit of an unstored writer that holds "+
							"no new sample",
						func(ctx SpecContext) {
							live := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
								Start: 10 * telem.SecondTS,
							}))
							MustSucceed2(
								live.WriteUnless(telem.NewSeriesSecondsTSV(10), nil),
							)
							MustSucceed2(
								live.CommitHeldUnless(ctx, 15*telem.SecondTS, nil, nil),
							)
							unstored := MustSucceed(db.OpenWriter(ctx, cfg))
							MustSucceed2(unstored.WriteAtUnless(
								telem.NewSeriesSecondsTSV(16),
								MustSucceed(db.NewAlignment()),
								0,
								nil,
							))
							left, skipped := MustSucceed2(unstored.CommitHeldUnless(
								ctx,
								16*telem.SecondTS+1,
								nil,
								nil,
							))
							Expect(left).To(BeFalse())
							Expect(skipped).To(BeFalse())
							Expect(unstored.Close()).To(Succeed())
							Expect(live.Close()).To(Succeed())
							f := MustSucceed(ReadUnary(ctx, db, telem.TimeRangeMax))
							series := slices.Collect(f.Series())
							Expect(series).To(HaveLen(1))
							Expect(series[0]).
								To(MatchSeriesData(telem.NewSeriesSecondsTSV(10)))
							Expect(series[0].TimeRange).
								To(Equal((10 * telem.SecondTS).Range(15 * telem.SecondTS)))
						},
					)
				})
				Specify(
					"WriteCursor only tracks the region covering the timestamp",
					func(ctx SpecContext) {
						w := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
							Start: 10 * telem.SecondTS,
							End:   15 * telem.SecondTS,
						}))
						MustSucceed2(
							w.WriteUnless(telem.NewSeriesSecondsTSV(10, 11, 12), nil),
						)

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
						Expect(w.Close()).To(Succeed())
					},
				)
				Describe("Order", func() {
					open := func(
						ctx SpecContext,
						cfg unary.WriterConfig,
					) *unary.Writer {
						GinkgoHelper()
						w := MustSucceed(db.OpenWriter(ctx, cfg))
						return w
					}
					config := func(start telem.TimeStamp) unary.WriterConfig {
						return unary.WriterConfig{
							Start: start,
						}
					}
					outOfOrder := SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring("index out of order")),
					)
					expectStored := func(ctx SpecContext, s telem.Series) {
						GinkgoHelper()
						f := MustSucceed(ReadUnary(ctx, db, telem.TimeRangeMax))
						Expect(SeriesAt(f, 0)).To(MatchSeriesData(s))
					}
					DescribeTable(
						"Should reject an index series that goes back",
						func(ctx SpecContext, prior, rejected telem.Series) {
							w := open(ctx, config(10*telem.SecondTS))
							if prior.Len() > 0 {
								MustSucceed2(w.WriteUnless(prior, nil))
								MustSucceed(w.Commit(ctx))
							}
							Expect(w.WriteUnless(rejected, nil)).Error().To(outOfOrder)
							MustSucceed2(
								w.WriteUnless(telem.NewSeriesSecondsTSV(20), nil),
							)
							Expect(MustSucceed(w.Commit(ctx))).
								To(Equal(20*telem.SecondTS + 1))
							Expect(w.Close()).To(Succeed())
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
						w := open(ctx, config(10*telem.SecondTS))
						MustSucceed2(
							w.WriteUnless(telem.NewSeriesSecondsTSV(10, 10), nil),
						)
						MustSucceed2(
							w.WriteUnless(telem.NewSeriesSecondsTSV(10, 11), nil),
						)
						Expect(MustSucceed(w.Commit(ctx))).
							To(Equal(11*telem.SecondTS + 1))
						Expect(w.Close()).To(Succeed())
						expectStored(ctx, telem.NewSeriesSecondsTSV(10, 10, 10, 11))
					})
					It(
						"Should not check the order of unstored writes",
						func(ctx SpecContext) {
							live := open(ctx, config(10*telem.SecondTS))
							MustSucceed2(
								live.WriteUnless(telem.NewSeriesSecondsTSV(10), nil),
							)
							MustSucceed(live.Commit(ctx))
							cfg := config(10 * telem.SecondTS)
							cfg.Unstored = new(true)
							unstored := open(ctx, cfg)
							own := MustSucceed(db.NewAlignment())
							MustSucceed2(
								unstored.WriteAtUnless(
									telem.NewSeriesSecondsTSV(100),
									own,
									0,
									nil,
								),
							)
							MustSucceed2(
								unstored.WriteAtUnless(
									telem.NewSeriesSecondsTSV(99),
									own.AddSamples(1),
									0,
									nil,
								),
							)
							Expect(unstored.Close()).To(Succeed())
							MustSucceed2(
								live.WriteUnless(telem.NewSeriesSecondsTSV(11), nil),
							)
							Expect(MustSucceed(live.Commit(ctx))).
								To(Equal(11*telem.SecondTS + 1))
							Expect(live.Close()).To(Succeed())
							expectStored(ctx, telem.NewSeriesSecondsTSV(10, 11))
						},
					)
					It(
						"Should reject a writer that writes behind the data of another",
						func(ctx SpecContext) {
							live := open(ctx, config(100*telem.SecondTS))
							MustSucceed2(
								live.WriteUnless(
									telem.NewSeriesSecondsTSV(100, 101),
									nil,
								),
							)
							MustSucceed(live.Commit(ctx))
							high := open(ctx, config(10*telem.SecondTS))
							Expect(
								high.WriteUnless(
									telem.NewSeriesSecondsTSV(10, 11),
									nil,
								),
							).
								Error().
								To(outOfOrder)
							Expect(high.Close()).To(Succeed())
							MustSucceed2(
								live.WriteUnless(
									telem.NewSeriesSecondsTSV(102, 103),
									nil,
								),
							)
							Expect(MustSucceed(live.Commit(ctx))).
								To(Equal(103*telem.SecondTS + 1))
							Expect(live.Close()).To(Succeed())
							expectStored(
								ctx,
								telem.NewSeriesSecondsTSV(100, 101, 102, 103),
							)
						},
					)
					It(
						"Should commit to the last sample of any writer after a handoff",
						func(ctx SpecContext) {
							live := open(ctx, config(10*telem.SecondTS))
							MustSucceed2(
								live.WriteUnless(
									telem.NewSeriesSecondsTSV(10, 11),
									nil,
								),
							)
							high := open(ctx, config(10*telem.SecondTS))
							Expect(MustSucceed(high.Commit(ctx))).
								To(Equal(11*telem.SecondTS + 1))
							Expect(high.Close()).To(Succeed())
							Expect(live.Close()).To(Succeed())
							expectStored(ctx, telem.NewSeriesSecondsTSV(10, 11))
						},
					)
				})
				Describe("EndDomain", func() {
					open := func(ctx SpecContext) *unary.Writer {
						GinkgoHelper()
						w := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
							Start: 10 * telem.SecondTS,
						}))
						return w
					}
					boundedConfig := func(start telem.TimeStamp) unary.WriterConfig {
						return unary.WriterConfig{
							Start:   start,
							Bounded: new(true),
						}
					}
					It(
						"Should start a new domain in a new alignment domain",
						func(ctx SpecContext) {
							w := open(ctx)
							first, _ := MustSucceed2(
								w.WriteUnless(telem.NewSeriesSecondsTSV(10, 11), nil),
							)
							MustSucceed(w.Commit(ctx))
							Expect(w.EndDomainUnless(ctx, nil, nil)).To(BeFalse())
							w.SetDomainStart(20 * telem.SecondTS)
							second, _ := MustSucceed2(
								w.WriteUnless(telem.NewSeriesSecondsTSV(20, 21), nil),
							)
							Expect(
								second.DomainIndex(),
							).To(BeNumerically(">", first.DomainIndex()))
							Expect(second.SampleIndex()).To(BeZero())
							Expect(db.WriteCursor(20 * telem.SecondTS)).
								To(Equal(second.AddSamples(2)))
							Expect(MustSucceed(w.Commit(ctx))).
								To(Equal(21*telem.SecondTS + 1))
							Expect(w.Close()).To(Succeed())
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
							w := open(ctx)
							MustSucceed2(
								w.WriteUnless(telem.NewSeriesSecondsTSV(10, 11), nil),
							)
							MustSucceed(w.Commit(ctx))
							Expect(w.EndDomainUnless(ctx, nil, nil)).To(BeFalse())
							Expect(db.OpenWriter(
								ctx,
								boundedConfig(15*telem.SecondTS),
							)).Error().To(And(
								MatchError(claim.ErrHeld),
								MatchError(ContainSubstring(
									": held by another writer",
								)),
							))
							w.SetDomainStart(20 * telem.SecondTS)
							MustSucceed2(
								w.WriteUnless(telem.NewSeriesSecondsTSV(20), nil),
							)
							MustSucceed(w.Commit(ctx))
							backfill := MustSucceed(
								db.OpenWriter(ctx, boundedConfig(15*telem.SecondTS)),
							)
							MustSucceed2(
								backfill.WriteUnless(
									telem.NewSeriesSecondsTSV(15, 16),
									nil,
								),
							)
							MustSucceed(backfill.Commit(ctx))
							MustSucceed2(
								backfill.WriteUnless(
									telem.NewSeriesSecondsTSV(21),
									nil,
								),
							)
							Expect(backfill.Commit(ctx)).Error().To(And(
								MatchError(validate.ErrValidation),
								MatchError(
									ContainSubstring(
										": held by another writer: validation error",
									),
								),
							))
							Expect(backfill.Close()).To(Succeed())
							Expect(w.Close()).To(Succeed())
						},
					)
					It(
						"Should do nothing when the domain holds no data",
						func(ctx SpecContext) {
							w := open(ctx)
							Expect(w.EndDomainUnless(ctx, nil, nil)).To(BeFalse())
							Expect(db.WriteCursor(10 * telem.SecondTS)).
								To(Equal(telem.NewAlignment(telem.LeadingDomain+1, 0)))
							MustSucceed2(
								w.WriteUnless(telem.NewSeriesSecondsTSV(10, 11), nil),
							)
							MustSucceed(w.Commit(ctx))
							Expect(w.Close()).To(Succeed())
						},
					)
					It(
						"Should keep the domain when skip holds the channel",
						func(ctx SpecContext) {
							w := open(ctx)
							MustSucceed2(
								w.WriteUnless(telem.NewSeriesSecondsTSV(10, 11), nil),
							)
							MustSucceed(w.Commit(ctx))
							skip := func(channel.Key) bool { return true }
							Expect(w.EndDomainUnless(ctx, nil, skip)).To(BeTrue())
							MustSucceed2(
								w.WriteUnless(telem.NewSeriesSecondsTSV(12), nil),
							)
							MustSucceed(w.Commit(ctx))
							Expect(w.Close()).To(Succeed())
							f := MustSucceed(ReadUnary(ctx, db, telem.TimeRangeMax))
							Expect(f.Count()).To(Equal(1))
							Expect(SeriesAt(f, 0)).To(
								MatchSeriesData(telem.NewSeriesSecondsTSV(10, 11, 12)),
							)
						},
					)
					It(
						"Should show the end of an index in a group once it returns, "+
							"before the group publishes",
						func(ctx SpecContext) {
							var g domain.Group
							w := open(ctx)
							MustSucceed2(
								w.WriteUnless(telem.NewSeriesSecondsTSV(10, 11), nil),
							)
							Expect(w.EndDomainUnless(ctx, &g, nil)).To(BeFalse())
							f := MustSucceed(ReadUnary(ctx, db, telem.TimeRangeMax))
							Expect(f.Count()).To(Equal(1))
							Expect(SeriesAt(f, 0)).To(
								MatchSeriesData(telem.NewSeriesSecondsTSV(10, 11)),
							)
							g.Publish()
							Expect(w.Close()).To(Succeed())
						},
					)
					It("Should fail on a closed writer", func(ctx SpecContext) {
						w := open(ctx)
						Expect(w.Close()).To(Succeed())
						Expect(w.EndDomainUnless(ctx, nil, nil)).Error().
							To(MatchError(unary.ErrWriterClosed))
					})
				})

				Describe("Control region start", func() {
					It(
						"Should move forward to the first sample",
						func(ctx SpecContext) {
							w := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
								Start: 10 * telem.SecondTS,
							}))
							w.SetDomainStart(20 * telem.SecondTS)
							MustSucceed2(
								w.WriteUnless(telem.NewSeriesSecondsTSV(20), nil),
							)
							Expect(deleteRange(
								ctx,
								db,
								(12 * telem.SecondTS).Range(15*telem.SecondTS),
							)).To(Succeed())
							Expect(deleteRange(
								ctx,
								db,
								(20 * telem.SecondTS).Range(21*telem.SecondTS),
							)).To(MatchError(claim.ErrHeld))
							Expect(w.Close()).To(Succeed())
						},
					)
					It(
						"Should stay at the start of a domain the writer did not open",
						func(ctx SpecContext) {
							low := MustSucceed(
								db.OpenWriter(ctx, unary.WriterConfig{
									Start: 10 * telem.SecondTS,
								}),
							)
							MustSucceed2(
								low.WriteUnless(telem.NewSeriesSecondsTSV(10, 11), nil),
							)
							high := MustSucceed(
								db.OpenWriter(ctx, unary.WriterConfig{
									Start: 10 * telem.SecondTS,
								}),
							)
							high.SetDomainStart(20 * telem.SecondTS)
							MustSucceed2(
								high.WriteUnless(telem.NewSeriesSecondsTSV(20), nil),
							)
							Expect(deleteRange(
								ctx,
								db,
								(10 * telem.SecondTS).Range(11*telem.SecondTS),
							)).To(MatchError(claim.ErrHeld))
							Expect(high.Close()).To(Succeed())
							Expect(low.Close()).To(Succeed())
						},
					)
				})

				Describe("Bounded", func() {
					openLive := func(
						ctx SpecContext,
						start telem.TimeStamp,
					) *unary.Writer {
						GinkgoHelper()
						w := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
							Start: start,
						}))
						return w
					}
					boundedConfig := func(start telem.TimeStamp) unary.WriterConfig {
						return unary.WriterConfig{
							Start:   start,
							Bounded: new(true),
						}
					}
					openBounded := func(
						ctx SpecContext,
						start telem.TimeStamp,
					) *unary.Writer {
						GinkgoHelper()
						w := MustSucceed(db.OpenWriter(ctx, boundedConfig(start)))
						return w
					}
					It("Should write behind a live writer", func(ctx SpecContext) {
						live := openLive(ctx, 10*telem.SecondTS)
						MustSucceed2(
							live.WriteUnless(telem.NewSeriesSecondsTSV(10, 11), nil),
						)
						Expect(MustSucceed(live.Commit(ctx))).
							To(Equal(11*telem.SecondTS + 1))
						w := openBounded(ctx, 1*telem.SecondTS)
						MustSucceed2(
							w.WriteUnless(telem.NewSeriesSecondsTSV(1, 2, 3), nil),
						)
						Expect(MustSucceed(w.Commit(ctx))).
							To(Equal(3*telem.SecondTS + 1))
						MustSucceed2(
							live.WriteUnless(telem.NewSeriesSecondsTSV(12), nil),
						)
						Expect(MustSucceed(live.Commit(ctx))).
							To(Equal(12*telem.SecondTS + 1))
						Expect(w.Close()).To(Succeed())
						Expect(live.Close()).To(Succeed())
						Expect(MustSucceed(hasDataFor(
							ctx,
							db,
							(1 * telem.SecondTS).Range(3*telem.SecondTS),
						))).To(BeTrue())
					})
					It("Should let a live writer open after it", func(ctx SpecContext) {
						w := openBounded(ctx, 1*telem.SecondTS)
						live := openLive(ctx, 10*telem.SecondTS)
						MustSucceed2(
							live.WriteUnless(telem.NewSeriesSecondsTSV(10), nil),
						)
						MustSucceed(live.Commit(ctx))
						MustSucceed2(
							w.WriteUnless(telem.NewSeriesSecondsTSV(1, 2), nil),
						)
						MustSucceed(w.Commit(ctx))
						Expect(w.Close()).To(Succeed())
						Expect(live.Close()).To(Succeed())
					})
					It(
						"Should run next to another bounded writer",
						func(ctx SpecContext) {
							w1 := openBounded(ctx, 1*telem.SecondTS)
							cfg := boundedConfig(5 * telem.SecondTS)
							w2 := MustSucceed(db.OpenWriter(ctx, cfg))
							MustSucceed2(
								w2.WriteUnless(telem.NewSeriesSecondsTSV(5, 6), nil),
							)
							MustSucceed(w2.Commit(ctx))
							MustSucceed2(
								w1.WriteUnless(telem.NewSeriesSecondsTSV(1, 2), nil),
							)
							MustSucceed(w1.Commit(ctx))
							Expect(w1.Close()).To(Succeed())
							Expect(w2.Close()).To(Succeed())
						},
					)
					It(
						"Should fail to open where a live writer holds the start",
						func(ctx SpecContext) {
							live := openLive(ctx, 10*telem.SecondTS)
							cfg := boundedConfig(15 * telem.SecondTS)
							Expect(db.OpenWriter(ctx, cfg)).Error().To(And(
								MatchError(claim.ErrHeld),
								MatchError(ContainSubstring(
									": held by another writer",
								)),
							))
							MustSucceed2(
								live.WriteUnless(telem.NewSeriesSecondsTSV(10), nil),
							)
							MustSucceed(live.Commit(ctx))
							Expect(live.Close()).To(Succeed())
						},
					)
					It(
						"Should fail to open with no start next to a live writer",
						func(ctx SpecContext) {
							live := openLive(ctx, 10*telem.SecondTS)
							Expect(db.OpenWriter(ctx, boundedConfig(0))).Error().To(And(
								MatchError(claim.ErrHeld),
								MatchError(ContainSubstring(
									": held by another writer",
								)),
							))
							Expect(live.Close()).To(Succeed())
						},
					)
					It(
						"Should fail a commit that reaches a live writer",
						func(ctx SpecContext) {
							live := openLive(ctx, 10*telem.SecondTS)
							w := openBounded(ctx, 1*telem.SecondTS)
							MustSucceed2(
								w.WriteUnless(telem.NewSeriesSecondsTSV(1, 2, 10), nil),
							)
							Expect(w.Commit(ctx)).Error().To(And(
								MatchError(validate.ErrValidation),
								MatchError(
									ContainSubstring(
										": held by another writer: validation error",
									),
								),
							))
							Expect(w.Close()).To(Succeed())
							MustSucceed2(
								live.WriteUnless(
									telem.NewSeriesSecondsTSV(10, 11),
									nil,
								),
							)
							Expect(MustSucceed(live.Commit(ctx))).
								To(Equal(11*telem.SecondTS + 1))
							Expect(live.Close()).To(Succeed())
						},
					)
					It(
						"Should commit up to the start of a live writer",
						func(ctx SpecContext) {
							live := openLive(ctx, 10*telem.SecondTS)
							w := openBounded(ctx, 1*telem.SecondTS)
							MustSucceed2(
								w.WriteUnless(telem.NewSeriesSecondsTSV(1), nil),
							)
							left, skipped := MustSucceed2(
								w.CommitHeldUnless(ctx, 10*telem.SecondTS, nil, nil),
							)
							Expect(left).To(BeFalse())
							Expect(skipped).To(BeFalse())
							Expect(w.Close()).To(Succeed())
							Expect(live.Close()).To(Succeed())
						},
					)
					It(
						"Should show a commit of an index in a group once it returns, "+
							"before the group publishes",
						func(ctx SpecContext) {
							var g domain.Group
							w := openBounded(ctx, 1*telem.SecondTS)
							MustSucceed2(
								w.WriteUnless(telem.NewSeriesSecondsTSV(1), nil),
							)
							left, skipped := MustSucceed2(
								w.CommitHeldUnless(ctx, 2*telem.SecondTS, &g, nil),
							)
							Expect(left).To(BeFalse())
							Expect(skipped).To(BeFalse())
							it := DeferClose(MustSucceed(db.OpenIterator(
								unary.IterRange(telem.TimeRangeMax),
							)))
							Expect(it.SeekFirst(ctx)).To(BeTrue())
							g.Publish()
							Expect(w.Close()).To(Succeed())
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
							MustSucceed2(
								w.WriteUnless(telem.NewSeriesSecondsTSV(1, 2, 12), nil),
							)
							Expect(w.Commit(ctx)).Error().To(And(
								MatchError(domain.ErrWriteConflict),
								MatchError(
									ContainSubstring("overlaps with existing data"),
								),
							))
							Expect(w.Close()).To(Succeed())
						},
					)
					It(
						"Should give way to a live writer that moves back over uncommitted time",
						func(ctx SpecContext) {
							live := openLive(ctx, 10*telem.SecondTS)
							w := openBounded(ctx, 1*telem.SecondTS)
							MustSucceed2(
								w.WriteUnless(telem.NewSeriesSecondsTSV(1, 2, 8), nil),
							)
							live.SetDomainStart(5 * telem.SecondTS)
							MustSucceed2(
								live.WriteUnless(telem.NewSeriesSecondsTSV(5, 6), nil),
							)
							Expect(MustSucceed(live.Commit(ctx))).
								To(Equal(6*telem.SecondTS + 1))
							Expect(w.Commit(ctx)).Error().To(And(
								MatchError(validate.ErrValidation),
								MatchError(
									ContainSubstring(
										": held by another writer: validation error",
									),
								),
							))
							Expect(w.Close()).To(Succeed())
							Expect(live.Close()).To(Succeed())
						},
					)
					It(
						"Should move back to a first sample before its start",
						func(ctx SpecContext) {
							w := MustSucceed(db.OpenWriter(ctx, boundedConfig(0)))
							w.SetDomainStart(1 * telem.SecondTS)
							MustSucceed2(
								w.WriteUnless(telem.NewSeriesSecondsTSV(1, 2), nil),
							)
							MustSucceed(w.Commit(ctx))
							live := openLive(ctx, 10*telem.SecondTS)
							Expect(w.Close()).To(Succeed())
							Expect(live.Close()).To(Succeed())
						},
					)
					It(
						"Should protect the time it has committed",
						func(ctx SpecContext) {
							w := openBounded(ctx, 1*telem.SecondTS)
							MustSucceed2(
								w.WriteUnless(telem.NewSeriesSecondsTSV(1, 2, 3), nil),
							)
							MustSucceed(w.Commit(ctx))
							Expect(deleteRange(
								ctx,
								db,
								(2 * telem.SecondTS).Range(3*telem.SecondTS),
							)).To(MatchError(claim.ErrHeld))
							Expect(w.Close()).To(Succeed())
							Expect(deleteRange(
								ctx,
								db,
								(2 * telem.SecondTS).Range(3*telem.SecondTS),
							)).To(Succeed())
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
							w := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{}))
							Expect(deleteRange(
								ctx,
								db,
								(1 * telem.SecondTS).Range(4*telem.SecondTS),
							)).To(Succeed())
							Expect(w.Close()).To(Succeed())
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
							w := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{}))
							first := now.Add(2 * telem.Hour)
							w.SetDomainStart(first)
							MustSucceed2(w.WriteUnless(telem.NewSeriesV(first), nil))
							Expect(MustSucceed(w.Commit(ctx))).To(Equal(first + 1))
							Expect(w.Close()).To(Succeed())
						},
					)
					It(
						"Should fail when the domain start reaches another region",
						func(ctx SpecContext) {
							w1 := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
								Start: 1 * telem.SecondTS,
								End:   3 * telem.SecondTS,
							}))
							w2 := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
								Start: 10 * telem.SecondTS,
							}))
							w2.SetDomainStart(2 * telem.SecondTS)
							Expect(
								w2.WriteUnless(telem.NewSeriesSecondsTSV(2, 3), nil),
							).Error().To(And(
								MatchError(validate.ErrValidation),
								MatchError(
									ContainSubstring(
										": held by another writer: validation error",
									),
								),
							))
							Expect(w2.Close()).To(Succeed())
							Expect(w1.Close()).To(Succeed())
						},
					)
					It(
						"Should not delete a domain that starts before the claim",
						func(ctx SpecContext) {
							w := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
								Start: 10 * telem.SecondTS,
							}))
							w.SetDomainStart(5 * telem.SecondTS)
							MustSucceed2(
								w.WriteUnless(telem.NewSeriesSecondsTSV(5, 6, 7), nil),
							)
							MustSucceed(w.Commit(ctx))
							Expect(deleteRange(
								ctx,
								db,
								(5 * telem.SecondTS).Range(7*telem.SecondTS),
							)).To(MatchError(claim.ErrHeld))
							Expect(deleteRange(
								ctx,
								db,
								(1 * telem.SecondTS).Range(5*telem.SecondTS),
							)).To(Succeed())
							Expect(w.Close()).To(Succeed())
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
							w := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
								Start: 10 * telem.SecondTS,
							}))
							w.SetDomainStart(5 * telem.SecondTS)
							MustSucceed2(
								w.WriteUnless(telem.NewSeriesSecondsTSV(5, 6, 7), nil),
							)
							Expect(
								MustSucceed(w.Commit(ctx)),
							).To(Equal(7*telem.SecondTS + 1))
							Expect(w.Close()).To(Succeed())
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
							w := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
								Start: 20 * telem.SecondTS,
							}))
							w.SetDomainStart(12 * telem.SecondTS)
							Expect(
								w.WriteUnless(telem.NewSeriesSecondsTSV(12, 20), nil),
							).Error().To(And(
								MatchError(domain.ErrWriteConflict),
								MatchError(ContainSubstring("cannot start writer")),
							))
							Expect(w.Close()).To(Succeed())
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
									Start: 10,
									End:   3,
								},
							)).Error().To(MatchError(ContainSubstring("end timestamp must be after")))
						},
					)
				})
			})
			Describe("Channel Indexed", func() {
				var (
					dataDB   *unary.DB
					dataFS   fs.FS
					indexDB  *unary.DB
					indexFS  fs.FS
					indexKey = GenerateChannelKey()
					data     = GenerateChannelKey()
				)
				BeforeEach(func(ctx SpecContext) {
					fs := openFS()
					indexFS = MustSucceed(fs.Sub("index"))
					indexDB = MustOpen(unary.Open(ctx, unary.Config{
						FS: indexFS,
						Channel: channel.Channel{
							Key:      indexKey,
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
						FS: dataFS,
						Channel: channel.Channel{
							Key:      data,
							DataType: telem.Int64T,
							Index:    indexKey,
						},
						FileSize: telem.Size(
							5*telem.Int64T.Density(),
						) * telem.Byte,
						Instrumentation: PanicLogger(),
					}))
					dataDB.SetIndex(indexDB.Index())
				})
				values := func(ctx SpecContext, tr telem.TimeRange) []int64 {
					GinkgoHelper()
					f := MustSucceed(ReadUnary(ctx, dataDB, tr))
					var out []int64
					for s := range f.Series() {
						out = append(out, s.Unmarshal[int64]()...)
					}
					return out
				}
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
					w := MustSucceed(dataDB.OpenWriter(ctx, unary.WriterConfig{
						Start: 10 * telem.SecondTS,
					}))
					Expect(
						MustSucceed2(
							w.WriteUnless(
								telem.NewSeries(
									[]int64{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10},
								),
								nil,
							),
						),
					).To(Equal(telem.NewAlignment(telem.LeadingDomain+1, 0)))
					Expect(MustSucceed(w.Commit(ctx))).To(Equal(20*telem.SecondTS + 1))
					Expect(w.Close()).To(Succeed())
					By("Releasing control of the DB")
				})
				// committed returns the samples that dataDB stores, and the end of the
				// last domain that holds them.
				committed := func(ctx SpecContext) ([]int64, telem.TimeStamp) {
					GinkgoHelper()
					values, end := []int64{}, telem.TimeStamp(0)
					for s := range MustSucceed(ReadUnary(
						ctx,
						dataDB,
						telem.TimeRangeMax,
					)).Series() {
						values = append(values, s.Unmarshal[int64]()...)
						end = s.TimeRange.End
					}
					return values, end
				}
				DescribeTable(
					"Held commit of a data series with a zero end, through the stamp "+
						"of the last sample that the index stamps",
					func(
						ctx SpecContext,
						stamps []telem.TimeStamp,
						values []int64,
						end telem.TimeStamp,
					) {
						if len(stamps) > 0 {
							Expect(unary.Write(
								ctx,
								indexDB,
								10*telem.SecondTS,
								telem.NewSeriesSecondsTSV(stamps...),
							)).To(Succeed())
						}
						w := MustSucceed(dataDB.OpenWriter(ctx, unary.WriterConfig{
							Start: 10 * telem.SecondTS,
						}))
						MustSucceed2(
							w.WriteUnless(telem.NewSeries([]int64{0, 1, 2}), nil),
						)
						asked := 0
						left, skipped := MustSucceed2(w.CommitHeldUnless(
							ctx,
							0,
							nil,
							func(channel.Key) bool {
								asked++
								return false
							},
						))
						Expect(left).To(BeFalse())
						Expect(skipped).To(BeFalse())
						Expect(asked).To(Equal(1))
						stored, storedEnd := committed(ctx)
						Expect(stored).To(Equal(values))
						Expect(storedEnd).To(Equal(end))
						Expect(w.Close()).To(Succeed())
					},
					Entry(
						"when the index stamps every sample",
						[]telem.TimeStamp{10, 11, 12},
						[]int64{0, 1, 2},
						12*telem.SecondTS+1,
					),
					Entry(
						"when the index stamps the first samples",
						[]telem.TimeStamp{10, 11},
						[]int64{0, 1},
						11*telem.SecondTS+1,
					),
					Entry(
						"when the index stamps no sample",
						[]telem.TimeStamp{},
						[]int64{},
						telem.TimeStamp(0),
					),
				)
				Specify(
					"Held commit of a data series with a zero end that leaves a series "+
						"that another writer of the claim stored through the stamp of "+
						"the last sample that the index stamps",
					func(ctx SpecContext) {
						Expect(unary.Write(
							ctx,
							indexDB,
							10*telem.SecondTS,
							telem.NewSeriesSecondsTSV(10, 11, 12),
						)).To(Succeed())
						w1 := MustSucceed(dataDB.OpenWriter(ctx, unary.WriterConfig{
							Start: 10 * telem.SecondTS,
						}))
						w2 := MustSucceed(dataDB.OpenWriter(ctx, unary.WriterConfig{
							Start: 10 * telem.SecondTS,
						}))
						MustSucceed2(
							w1.WriteUnless(telem.NewSeries([]int64{0, 1}), nil),
						)
						MustSucceed2(w2.WriteUnless(telem.NewSeries([]int64{2}), nil))
						left, skipped := MustSucceed2(w2.CommitHeldUnless(
							ctx,
							12*telem.SecondTS+1,
							nil,
							nil,
						))
						Expect(left).To(BeFalse())
						Expect(skipped).To(BeFalse())
						asked := false
						left, skipped = MustSucceed2(w1.CommitHeldUnless(
							ctx,
							0,
							nil,
							func(channel.Key) bool {
								asked = true
								return true
							},
						))
						Expect(left).To(BeTrue())
						Expect(skipped).To(BeFalse())
						Expect(asked).To(BeFalse())
						stored, end := committed(ctx)
						Expect(stored).To(Equal([]int64{0, 1, 2}))
						Expect(end).To(Equal(12*telem.SecondTS + 1))
						Expect(w2.Close()).To(Succeed())
						Expect(w1.Close()).To(Succeed())
					},
				)
				Specify(
					"Held commit of a data series with a zero end that leaves the "+
						"samples of the writer that a commit stored, while another "+
						"writer of the claim holds later uncommitted samples",
					func(ctx SpecContext) {
						Expect(unary.Write(
							ctx,
							indexDB,
							10*telem.SecondTS,
							telem.NewSeriesSecondsTSV(10, 11, 12),
						)).To(Succeed())
						w1 := MustSucceed(dataDB.OpenWriter(ctx, unary.WriterConfig{
							Start: 10 * telem.SecondTS,
						}))
						w2 := MustSucceed(dataDB.OpenWriter(ctx, unary.WriterConfig{
							Start: 10 * telem.SecondTS,
						}))
						MustSucceed2(w1.WriteUnless(telem.NewSeries([]int64{0}), nil))
						MustSucceed2(w2.WriteUnless(telem.NewSeries([]int64{1}), nil))
						MustSucceed2(w2.CommitHeldUnless(
							ctx,
							11*telem.SecondTS+1,
							nil,
							nil,
						))
						MustSucceed2(w2.WriteUnless(telem.NewSeries([]int64{2}), nil))
						asked := false
						left, skipped := MustSucceed2(w1.CommitHeldUnless(
							ctx,
							0,
							nil,
							func(channel.Key) bool {
								asked = true
								return true
							},
						))
						Expect(asked).To(BeTrue())
						Expect(left).To(BeTrue())
						Expect(skipped).To(BeFalse())
						stored, end := committed(ctx)
						Expect(stored).To(Equal([]int64{0, 1}))
						Expect(end).To(Equal(11*telem.SecondTS + 1))
						Expect(w2.Close()).To(Succeed())
						Expect(w1.Close()).To(Succeed())
					},
				)
				Specify(
					"Held commit of a data series with a zero end that leaves a series "+
						"that the end of its domain by another writer stored, while the "+
						"index stamps no sample of the later domain",
					func(ctx SpecContext) {
						Expect(unary.Write(
							ctx,
							indexDB,
							10*telem.SecondTS,
							telem.NewSeriesSecondsTSV(10),
						)).To(Succeed())
						w1 := MustSucceed(dataDB.OpenWriter(ctx, unary.WriterConfig{
							Start: 10 * telem.SecondTS,
						}))
						w2 := MustSucceed(dataDB.OpenWriter(ctx, unary.WriterConfig{
							Start: 10 * telem.SecondTS,
						}))
						MustSucceed2(w1.WriteUnless(telem.NewSeries([]int64{0}), nil))
						Expect(w2.EndDomainUnless(ctx, nil, nil)).To(BeFalse())
						stored, end := committed(ctx)
						Expect(stored).To(Equal([]int64{0}))
						Expect(end).To(Equal(10*telem.SecondTS + 1))
						asked := false
						left, skipped := MustSucceed2(w1.CommitHeldUnless(
							ctx,
							0,
							nil,
							func(channel.Key) bool {
								asked = true
								return true
							},
						))
						Expect(left).To(BeTrue())
						Expect(skipped).To(BeFalse())
						Expect(asked).To(BeFalse())
						Expect(w2.Close()).To(Succeed())
						Expect(w1.Close()).To(Succeed())
					},
				)
				Specify(
					"Held commit that another writer of the claim stored with an "+
						"earlier end, before the index stamped its sample",
					func(ctx SpecContext) {
						iw := MustSucceed(indexDB.OpenWriter(ctx, unary.WriterConfig{
							Start: 10 * telem.SecondTS,
						}))
						MustSucceed2(iw.WriteUnless(telem.NewSeriesSecondsTSV(10), nil))
						MustSucceed(iw.Commit(ctx))
						w1 := MustSucceed(dataDB.OpenWriter(ctx, unary.WriterConfig{
							Start: 10 * telem.SecondTS,
						}))
						MustSucceed2(w1.WriteUnless(telem.NewSeries([]int64{0}), nil))
						w2 := MustSucceed(dataDB.OpenWriter(ctx, unary.WriterConfig{
							Start: 11 * telem.SecondTS,
						}))
						MustSucceed2(w2.WriteUnless(telem.NewSeries([]int64{1}), nil))
						left, skipped := MustSucceed2(w1.CommitHeldUnless(
							ctx,
							10*telem.SecondTS+1,
							nil,
							nil,
						))
						Expect(left).To(BeFalse())
						Expect(skipped).To(BeFalse())
						MustSucceed2(iw.WriteUnless(telem.NewSeriesSecondsTSV(11), nil))
						MustSucceed(iw.Commit(ctx))
						Expect(iw.Close()).To(Succeed())
						left, skipped = MustSucceed2(w2.CommitHeldUnless(
							ctx,
							11*telem.SecondTS+1,
							nil,
							nil,
						))
						Expect(left).To(BeFalse())
						Expect(skipped).To(BeFalse())
						Expect(w2.Close()).To(Succeed())
						Expect(w1.Close()).To(Succeed())
						Expect(MustSucceed(hasDataFor(
							ctx,
							dataDB,
							(11 * telem.SecondTS).Range(11*telem.SecondTS+1),
						))).To(BeTrue())
					},
				)
				DescribeTable(
					"Held commit of a data series written beside the last stamp of "+
						"another writer's index series",
					func(
						ctx SpecContext,
						stamps []telem.TimeStamp,
						last telem.TimeStamp,
						stored bool,
					) {
						iw := MustSucceed(indexDB.OpenWriter(ctx, unary.WriterConfig{
							Start: 10 * telem.SecondTS,
						}))
						align, _ := MustSucceed2(iw.WriteUnless(
							telem.NewSeriesSecondsTSV(stamps...),
							nil,
						))
						MustSucceed(iw.Commit(ctx))
						Expect(iw.Close()).To(Succeed())
						w1 := MustSucceed(dataDB.OpenWriter(ctx, unary.WriterConfig{
							Start: 10 * telem.SecondTS,
						}))
						MustSucceed2(w1.WriteAtUnless(
							telem.NewSeries([]int64{0}),
							align,
							10*telem.SecondTS,
							nil,
						))
						w2 := MustSucceed(dataDB.OpenWriter(ctx, unary.WriterConfig{
							Start: 11 * telem.SecondTS,
						}))
						MustSucceed2(w2.WriteAtUnless(
							telem.NewSeries([]int64{1, 2}),
							align.AddSamples(1),
							last,
							nil,
						))
						left, skipped := MustSucceed2(w1.CommitHeldUnless(
							ctx,
							10*telem.SecondTS+1,
							nil,
							nil,
						))
						Expect(left).To(BeFalse())
						Expect(skipped).To(BeFalse())
						Expect(w2.Close()).To(Succeed())
						Expect(w1.Close()).To(Succeed())
						Expect(MustSucceed(hasDataFor(
							ctx,
							dataDB,
							(11 * telem.SecondTS).Range(12*telem.SecondTS+1),
						))).To(Equal(stored))
					},
					Entry(
						"when the stamp is past the end",
						[]telem.TimeStamp{10, 11, 12},
						12*telem.SecondTS,
						true,
					),
					Entry(
						"when the writer gave no stamp and the index stamps its samples",
						[]telem.TimeStamp{10, 11, 12},
						telem.TimeStamp(0),
						true,
					),
					Entry(
						"when the writer gave no stamp and the index does not stamp its "+
							"last sample yet",
						[]telem.TimeStamp{10, 11},
						telem.TimeStamp(0),
						false,
					),
				)
				Specify(
					"Held commit of the samples of two writers that write the data "+
						"channel alone in turns",
					func(ctx SpecContext) {
						Expect(unary.Write(
							ctx,
							indexDB,
							10*telem.SecondTS,
							telem.NewSeriesSecondsTSV(10, 11, 12, 13),
						)).To(Succeed())
						w1 := MustSucceed(dataDB.OpenWriter(ctx, unary.WriterConfig{
							Start: 10 * telem.SecondTS,
						}))
						w2 := MustSucceed(dataDB.OpenWriter(ctx, unary.WriterConfig{
							Start: 11 * telem.SecondTS,
						}))
						MustSucceed2(w1.WriteUnless(telem.NewSeries([]int64{0}), nil))
						MustSucceed2(w2.WriteUnless(telem.NewSeries([]int64{1}), nil))
						MustSucceed2(w1.WriteUnless(telem.NewSeries([]int64{2}), nil))
						MustSucceed2(w2.WriteUnless(telem.NewSeries([]int64{3}), nil))
						left, skipped := MustSucceed2(w1.CommitHeldUnless(
							ctx,
							12*telem.SecondTS+1,
							nil,
							nil,
						))
						Expect(left).To(BeFalse())
						Expect(skipped).To(BeFalse())
						Expect(w2.Close()).To(Succeed())
						Expect(w1.Close()).To(Succeed())
						Expect(MustSucceed(hasDataFor(
							ctx,
							dataDB,
							(13 * telem.SecondTS).Range(13*telem.SecondTS+1),
						))).To(BeTrue())
					},
				)
				Specify(
					"Held commit of the samples of two writers that write the data "+
						"channel alone after an earlier domain ended",
					func(ctx SpecContext) {
						iw := MustSucceed(indexDB.OpenWriter(ctx, unary.WriterConfig{
							Start: 10 * telem.SecondTS,
						}))
						align, _ := MustSucceed2(iw.WriteUnless(
							telem.NewSeriesSecondsTSV(10, 11, 12, 20, 21),
							nil,
						))
						MustSucceed(iw.Commit(ctx))
						Expect(iw.Close()).To(Succeed())
						w1 := MustSucceed(dataDB.OpenWriter(ctx, unary.WriterConfig{
							Start: 10 * telem.SecondTS,
						}))
						w2 := MustSucceed(dataDB.OpenWriter(ctx, unary.WriterConfig{
							Start: 20 * telem.SecondTS,
						}))
						MustSucceed2(w1.WriteAtUnless(
							telem.NewSeries([]int64{0, 1, 2}),
							align,
							12*telem.SecondTS,
							nil,
						))
						left, skipped := MustSucceed2(w1.CommitHeldUnless(
							ctx,
							12*telem.SecondTS+1,
							nil,
							nil,
						))
						Expect(left).To(BeFalse())
						Expect(skipped).To(BeFalse())
						Expect(
							MustSucceed(w1.EndDomainUnless(ctx, nil, nil)),
						).To(BeFalse())
						w1.SetDomainStart(20 * telem.SecondTS)
						MustSucceed2(w1.WriteAtUnless(
							telem.NewSeries([]int64{3}),
							align.AddSamples(3),
							0,
							nil,
						))
						MustSucceed2(w2.WriteAtUnless(
							telem.NewSeries([]int64{4}),
							align.AddSamples(4),
							0,
							nil,
						))
						left, skipped = MustSucceed2(w1.CommitHeldUnless(
							ctx,
							20*telem.SecondTS+1,
							nil,
							nil,
						))
						Expect(left).To(BeFalse())
						Expect(skipped).To(BeFalse())
						Expect(w2.Close()).To(Succeed())
						Expect(w1.Close()).To(Succeed())
						Expect(MustSucceed(hasDataFor(
							ctx,
							dataDB,
							(21 * telem.SecondTS).Range(21*telem.SecondTS+1),
						))).To(BeTrue())
					},
				)
				Specify(
					"Held commit of a sample at a stamp that no index domain holds, "+
						"in a domain that another writer shares",
					func(ctx SpecContext) {
						Expect(unary.Write(
							ctx,
							indexDB,
							10*telem.SecondTS,
							telem.NewSeriesSecondsTSV(10, 11, 12, 13),
						)).To(Succeed())
						w1 := DeferClose(MustSucceed(dataDB.OpenWriter(
							ctx,
							unary.WriterConfig{Start: 20 * telem.SecondTS},
						)))
						w2 := DeferClose(MustSucceed(dataDB.OpenWriter(
							ctx,
							unary.WriterConfig{Start: 20 * telem.SecondTS},
						)))
						a := telem.NewAlignment(5, 0)
						MustSucceed2(
							w1.WriteAtUnless(telem.NewSeries([]int64{0}), a, 0, nil),
						)
						MustSucceed2(w2.WriteAtUnless(
							telem.NewSeries([]int64{}),
							a.AddSamples(1),
							0,
							nil,
						))
						left, skipped := MustSucceed2(w1.CommitHeldUnless(
							ctx,
							20*telem.SecondTS+1,
							nil,
							nil,
						))
						Expect(left).To(BeFalse())
						Expect(skipped).To(BeFalse())
						Expect(MustSucceed(hasDataFor(
							ctx,
							dataDB,
							(20 * telem.SecondTS).Range(20*telem.SecondTS+1),
						))).To(BeTrue())
					},
				)
				Specify(
					"Restart over the samples of another holder in an earlier file of "+
						"the domain",
					func(ctx SpecContext) {
						Expect(unary.Write(
							ctx,
							indexDB,
							10*telem.SecondTS,
							telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15, 16),
						)).To(Succeed())
						w1 := DeferClose(MustSucceed(dataDB.OpenWriter(
							ctx,
							unary.WriterConfig{Start: 10 * telem.SecondTS},
						)))
						w2 := DeferClose(MustSucceed(dataDB.OpenWriter(
							ctx,
							unary.WriterConfig{Start: 10 * telem.SecondTS},
						)))
						a := telem.NewAlignment(5, 0)
						MustSucceed2(w1.WriteAtUnless(
							telem.NewSeries([]int64{0, 1, 2, 3, 4, 5}),
							a,
							0,
							nil,
						))
						Expect(
							MustSucceed(w1.Commit(ctx)),
						).To(Equal(15*telem.SecondTS + 1))
						MustSucceed2(w1.WriteAtUnless(
							telem.NewSeries([]int64{6}),
							a.AddSamples(6),
							0,
							nil,
						))
						Expect(w2.RestartAtUnless(
							ctx,
							12*telem.SecondTS,
							telem.NewSeries([]int64{100}),
							telem.NewAlignment(6, 0),
							0,
							nil,
							nil,
						)).Error().To(MatchError(domain.ErrWriteConflict))
						Expect(
							MustSucceed(w1.Commit(ctx)),
						).To(Equal(16*telem.SecondTS + 1))
						f := MustSucceed(ReadUnary(ctx, dataDB, telem.TimeRangeMax))
						var values []int64
						for s := range f.Series() {
							values = append(values, s.Unmarshal[int64]()...)
						}
						Expect(values).To(Equal([]int64{0, 1, 2, 3, 4, 5, 6}))
					},
				)
				Specify(
					"End of a shared domain after another writer wrote samples that it "+
						"did not commit",
					func(ctx SpecContext) {
						Expect(unary.Write(
							ctx,
							indexDB,
							10*telem.SecondTS,
							telem.NewSeriesSecondsTSV(10, 11, 12),
						)).To(Succeed())
						w1 := DeferClose(MustSucceed(dataDB.OpenWriter(
							ctx,
							unary.WriterConfig{Start: 10 * telem.SecondTS},
						)))
						w2 := DeferClose(MustSucceed(dataDB.OpenWriter(
							ctx,
							unary.WriterConfig{Start: 10 * telem.SecondTS},
						)))
						a := telem.NewAlignment(5, 0)
						MustSucceed2(w2.WriteAtUnless(
							telem.NewSeries([]int64{0}),
							a,
							10*telem.SecondTS,
							nil,
						))
						Expect(
							MustSucceed(w2.Commit(ctx)),
						).To(Equal(10*telem.SecondTS + 1))
						MustSucceed2(w1.WriteAtUnless(
							telem.NewSeries([]int64{1}),
							a.AddSamples(1),
							11*telem.SecondTS,
							nil,
						))
						Expect(
							MustSucceed(w2.EndDomainUnless(ctx, nil, nil)),
						).To(BeFalse())
						left, skipped := MustSucceed2(w1.CommitHeldUnless(
							ctx,
							11*telem.SecondTS+1,
							nil,
							nil,
						))
						Expect(left).To(BeTrue())
						Expect(skipped).To(BeFalse())
						f := MustSucceed(ReadUnary(ctx, dataDB, telem.TimeRangeMax))
						var values []int64
						for s := range f.Series() {
							values = append(values, s.Unmarshal[int64]()...)
						}
						Expect(values).To(Equal([]int64{0, 1}))
					},
				)
				Specify(
					"Writes behind the next position of a domain whose first write "+
						"starts inside an alignment domain",
					func(ctx SpecContext) {
						Expect(unary.Write(
							ctx,
							indexDB,
							10*telem.SecondTS,
							telem.NewSeriesSecondsTSV(10, 11, 12),
						)).To(Succeed())
						w1 := DeferClose(MustSucceed(dataDB.OpenWriter(
							ctx,
							unary.WriterConfig{Start: 10 * telem.SecondTS},
						)))
						w2 := DeferClose(MustSucceed(dataDB.OpenWriter(
							ctx,
							unary.WriterConfig{Start: 10 * telem.SecondTS},
						)))
						a := telem.NewAlignment(5, 3)
						Expect(MustSucceed2(w1.WriteAtUnless(
							telem.NewSeries([]int64{100}),
							a,
							0,
							nil,
						))).To(Equal(a))
						Expect(MustSucceed2(w2.WriteAtUnless(
							telem.NewSeries([]int64{110}),
							a,
							0,
							nil,
						))).To(Equal(a.AddSamples(1)))
						Expect(MustSucceed2(w1.WriteAtUnless(
							telem.NewSeries([]int64{120}),
							a.AddSamples(1),
							0,
							nil,
						))).To(Equal(a.AddSamples(2)))
						Expect(
							MustSucceed(w1.Commit(ctx)),
						).To(Equal(12*telem.SecondTS + 1))
						f := MustSucceed(ReadUnary(ctx, dataDB, telem.TimeRangeMax))
						var values []int64
						for s := range f.Series() {
							values = append(values, s.Unmarshal[int64]()...)
						}
						Expect(values).To(Equal([]int64{100, 110, 120}))
					},
				)
				Specify(
					"End of a shared domain after another writer wrote samples that the "+
						"index does not stamp",
					func(ctx SpecContext) {
						Expect(unary.Write(
							ctx,
							indexDB,
							10*telem.SecondTS,
							telem.NewSeriesSecondsTSV(10, 11),
						)).To(Succeed())
						w1 := DeferClose(MustSucceed(dataDB.OpenWriter(
							ctx,
							unary.WriterConfig{Start: 10 * telem.SecondTS},
						)))
						w2 := DeferClose(MustSucceed(dataDB.OpenWriter(
							ctx,
							unary.WriterConfig{Start: 10 * telem.SecondTS},
						)))
						a := telem.NewAlignment(5, 0)
						MustSucceed2(w2.WriteAtUnless(
							telem.NewSeries([]int64{0}),
							a,
							10*telem.SecondTS,
							nil,
						))
						Expect(
							MustSucceed(w2.Commit(ctx)),
						).To(Equal(10*telem.SecondTS + 1))
						MustSucceed2(w1.WriteAtUnless(
							telem.NewSeries([]int64{1, 2}),
							a.AddSamples(1),
							0,
							nil,
						))
						Expect(
							MustSucceed(w2.EndDomainUnless(ctx, nil, nil)),
						).To(BeFalse())
						left, skipped := MustSucceed2(w1.CommitHeldUnless(
							ctx,
							12*telem.SecondTS+1,
							nil,
							nil,
						))
						Expect(left).To(BeFalse())
						Expect(skipped).To(BeFalse())
						f := MustSucceed(ReadUnary(ctx, dataDB, telem.TimeRangeMax))
						var values []int64
						for s := range f.Series() {
							values = append(values, s.Unmarshal[int64]()...)
						}
						Expect(values).To(Equal([]int64{0, 1}))
					},
				)
				Specify(
					"End of a domain whose last write holds samples that the index "+
						"does not stamp",
					func(ctx SpecContext) {
						Expect(unary.Write(
							ctx,
							indexDB,
							10*telem.SecondTS,
							telem.NewSeriesSecondsTSV(10, 11),
						)).To(Succeed())
						w := DeferClose(MustSucceed(dataDB.OpenWriter(
							ctx,
							unary.WriterConfig{Start: 10 * telem.SecondTS},
						)))
						a := telem.NewAlignment(5, 0)
						MustSucceed2(w.AppendAtUnless(
							telem.NewSeries([]int64{0, 1, 2}),
							a,
							0,
							nil,
						))
						Expect(w.EndDomainUnless(ctx, nil, nil)).Error().
							To(MatchError(index.ErrDiscontinuous))
						Expect(dataDB.WriteCursor(10 * telem.SecondTS)).
							To(Equal(a.AddSamples(3)))
						Expect(MustSucceed(
							ReadUnary(ctx, dataDB, telem.TimeRangeMax),
						).Count()).To(Equal(0))
					},
				)
				Specify(
					"Restart over the samples of another holder after a write of the "+
						"writer, at the next position of the domain",
					func(ctx SpecContext) {
						Expect(unary.Write(
							ctx,
							indexDB,
							10*telem.SecondTS,
							telem.NewSeriesSecondsTSV(10, 11, 12),
						)).To(Succeed())
						w1 := DeferClose(MustSucceed(dataDB.OpenWriter(
							ctx,
							unary.WriterConfig{Start: 10 * telem.SecondTS},
						)))
						w2 := DeferClose(MustSucceed(dataDB.OpenWriter(
							ctx,
							unary.WriterConfig{Start: 10 * telem.SecondTS},
						)))
						a := telem.NewAlignment(5, 0)
						MustSucceed2(w2.WriteAtUnless(
							telem.NewSeries([]int64{100}),
							a,
							0,
							nil,
						))
						MustSucceed2(w1.WriteAtUnless(
							telem.NewSeries([]int64{110}),
							a.AddSamples(1),
							0,
							nil,
						))
						Expect(MustSucceed2(w2.RestartAtUnless(
							ctx,
							11*telem.SecondTS,
							telem.NewSeries([]int64{120}),
							telem.NewAlignment(6, 1),
							0,
							nil,
							nil,
						))).To(Equal(a.AddSamples(2)))
						Expect(
							MustSucceed(w1.Commit(ctx)),
						).To(Equal(12*telem.SecondTS + 1))
						f := MustSucceed(ReadUnary(ctx, dataDB, telem.TimeRangeMax))
						var values []int64
						for s := range f.Series() {
							values = append(values, s.Unmarshal[int64]()...)
						}
						Expect(values).To(Equal([]int64{100, 110, 120}))
					},
				)
				Specify(
					"Restart past a gap after one sample at a stamp that no index "+
						"domain holds",
					func(ctx SpecContext) {
						Expect(unary.Write(
							ctx,
							indexDB,
							10*telem.SecondTS,
							telem.NewSeriesSecondsTSV(10, 11, 12, 13),
						)).To(Succeed())
						w1 := DeferClose(MustSucceed(dataDB.OpenWriter(
							ctx,
							unary.WriterConfig{Start: 20 * telem.SecondTS},
						)))
						w2 := DeferClose(MustSucceed(dataDB.OpenWriter(
							ctx,
							unary.WriterConfig{Start: 10 * telem.SecondTS},
						)))
						a, b := telem.NewAlignment(5, 0), telem.NewAlignment(4, 0)
						MustSucceed2(
							w1.WriteAtUnless(telem.NewSeries([]int64{0}), a, 0, nil),
						)
						Expect(w2.RestartAtUnless(
							ctx,
							10*telem.SecondTS,
							telem.NewSeries([]int64{1}),
							b,
							0,
							nil,
							nil,
						)).Error().To(MatchError(domain.ErrRangeNotFound))
						Expect(w2.WriteAtUnless(
							telem.NewSeries([]int64{1}),
							b,
							0,
							nil,
						)).Error().To(MatchError(unary.ErrMisaligned))
						Expect(MustSucceed(
							ReadUnary(ctx, dataDB, telem.TimeRangeMax),
						).Count()).To(Equal(0))
					},
				)
				DescribeTable(
					"Write at an alignment into an empty domain after a skipped write",
					func(ctx SpecContext, firstHeld int) {
						Expect(unary.Write(
							ctx,
							indexDB,
							10*telem.SecondTS,
							telem.NewSeriesSecondsTSV(10, 11, 12),
						)).To(Succeed())
						w := DeferClose(MustSucceed(dataDB.OpenWriter(
							ctx,
							unary.WriterConfig{Start: 10 * telem.SecondTS},
						)))
						a := telem.NewAlignment(5, 0)
						asked := 0
						_, skipped := MustSucceed2(w.WriteAtUnless(
							telem.NewSeries([]int64{1}),
							a,
							0,
							func(channel.Key) bool {
								asked++
								return asked >= firstHeld
							},
						))
						Expect(skipped).To(BeTrue())
						Expect(w.WriteAtUnless(
							telem.NewSeries([]int64{2}),
							a.AddSamples(1),
							0,
							nil,
						)).Error().To(MatchError(unary.ErrMisaligned))
						w.SetDomainStart(11 * telem.SecondTS)
						Expect(MustSucceed2(w.WriteAtUnless(
							telem.NewSeries([]int64{2}),
							a.AddSamples(1),
							0,
							nil,
						))).To(Equal(a.AddSamples(1)))
						Expect(
							MustSucceed(w.Commit(ctx)),
						).To(Equal(11*telem.SecondTS + 1))
						Expect(MustSucceed(ReadUnary(
							ctx,
							dataDB,
							(10 * telem.SecondTS).Range(11*telem.SecondTS),
						)).Count()).To(Equal(0))
						f := MustSucceed(ReadUnary(
							ctx,
							dataDB,
							(11 * telem.SecondTS).Range(12*telem.SecondTS),
						))
						var values []int64
						for s := range f.Series() {
							values = append(values, s.Unmarshal[int64]()...)
						}
						Expect(values).To(Equal([]int64{2}))
					},
					Entry("before the claim's lock", 1),
					Entry("under the claim's lock", 2),
				)
				Specify(
					"Commit end after a control handoff",
					func(ctx SpecContext) {
						Expect(unary.Write(
							ctx,
							indexDB,
							10*telem.SecondTS,
							telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15),
						)).To(Succeed())
						w1 := MustSucceed(dataDB.OpenWriter(ctx, unary.WriterConfig{
							Start: 10 * telem.SecondTS,
						}))
						MustSucceed2(
							w1.WriteUnless(telem.NewSeries([]int64{0, 1}), nil),
						)
						Expect(
							MustSucceed(w1.Commit(ctx)),
						).To(Equal(11*telem.SecondTS + 1))
						w2 := MustSucceed(dataDB.OpenWriter(ctx, unary.WriterConfig{
							Start: 12 * telem.SecondTS,
						}))
						MustSucceed2(
							w2.WriteUnless(telem.NewSeries([]int64{2, 3}), nil),
						)
						Expect(
							MustSucceed(w2.Commit(ctx)),
						).To(Equal(13*telem.SecondTS + 1))
						Expect(w2.Close()).To(Succeed())
						Expect(w1.Close()).To(Succeed())
					},
				)
				Specify(
					"Restart with samples that the index does not stamp yet, before "+
						"the samples of another holder in a later index domain",
					func(ctx SpecContext) {
						Expect(unary.Write(
							ctx,
							indexDB,
							10*telem.SecondTS,
							telem.NewSeriesSecondsTSV(10, 11, 12, 13),
						)).To(Succeed())
						Expect(unary.Write(
							ctx,
							indexDB,
							20*telem.SecondTS,
							telem.NewSeriesSecondsTSV(20, 21),
						)).To(Succeed())
						w1 := DeferClose(MustSucceed(dataDB.OpenWriter(
							ctx,
							unary.WriterConfig{Start: 20 * telem.SecondTS},
						)))
						w2 := DeferClose(MustSucceed(dataDB.OpenWriter(
							ctx,
							unary.WriterConfig{Start: 12 * telem.SecondTS},
						)))
						a, b := telem.NewAlignment(5, 0), telem.NewAlignment(4, 2)
						MustSucceed2(
							w1.WriteAtUnless(telem.NewSeries([]int64{20}), a, 0, nil),
						)
						Expect(MustSucceed2(w2.RestartAtUnless(
							ctx,
							12*telem.SecondTS,
							telem.NewSeries([]int64{12, 13, 14}),
							b,
							0,
							nil,
							nil,
						))).To(Equal(b))
						f := MustSucceed(ReadUnary(ctx, dataDB, telem.TimeRangeMax))
						Expect(SeriesAt(f, 0)).To(MatchSeriesDataV[int64](20))
						Expect(SeriesAt(f, 0).TimeRange).To(Equal(
							(20 * telem.SecondTS).Range(20*telem.SecondTS + 1),
						))
					},
				)
				Describe("Writes at an alignment on a shared claim", func() {
					var w1, w2 *unary.Writer
					a := telem.NewAlignment(5, 0)
					BeforeEach(func(ctx SpecContext) {
						Expect(unary.Write(
							ctx,
							indexDB,
							10*telem.SecondTS,
							telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15),
						)).To(Succeed())
						w1 = DeferClose(MustSucceed(dataDB.OpenWriter(
							ctx,
							unary.WriterConfig{Start: 13 * telem.SecondTS},
						)))
						w2 = DeferClose(MustSucceed(dataDB.OpenWriter(
							ctx,
							unary.WriterConfig{Start: 10 * telem.SecondTS},
						)))
						MustSucceed2(
							w1.WriteAtUnless(telem.NewSeries([]int64{3, 4}), a, 0, nil),
						)
					})
					Specify("Write at the next position of the domain",
						func(ctx SpecContext) {
							Expect(MustSucceed2(w2.WriteAtUnless(
								telem.NewSeries([]int64{5}),
								a.AddSamples(2),
								0,
								nil,
							))).To(Equal(a.AddSamples(2)))
							Expect(
								MustSucceed(w1.Commit(ctx)),
							).To(Equal(15*telem.SecondTS + 1))
						},
					)
					DescribeTable(
						"Write that does not start at the next position of the domain",
						func(ctx SpecContext, at telem.Alignment) {
							Expect(w2.WriteAtUnless(
								telem.NewSeries([]int64{0}),
								at,
								0,
								nil,
							)).Error().To(MatchError(unary.ErrMisaligned))
							Expect(
								MustSucceed(w1.Commit(ctx)),
							).To(Equal(14*telem.SecondTS + 1))
						},
						Entry("after it", a.AddSamples(3)),
						Entry("in another alignment domain", telem.NewAlignment(6, 0)),
					)
					Specify(
						"Write before the next position of the domain, at that position",
						func(ctx SpecContext) {
							Expect(MustSucceed2(w2.WriteAtUnless(
								telem.NewSeries([]int64{5}),
								a,
								0,
								nil,
							))).To(Equal(a.AddSamples(2)))
							Expect(
								MustSucceed(w1.Commit(ctx)),
							).To(Equal(15*telem.SecondTS + 1))
						},
					)
					Specify(
						"Append at an alignment that is not the next position of the "+
							"domain",
						func(ctx SpecContext) {
							other := telem.NewAlignment(6, 0)
							Expect(MustSucceed2(w2.AppendAtUnless(
								telem.NewSeries([]int64{5}),
								other,
								0,
								nil,
							))).To(Equal(other))
							Expect(w1.WriteAtUnless(
								telem.NewSeries([]int64{6}),
								a.AddSamples(2),
								0,
								nil,
							)).Error().To(MatchError(unary.ErrMisaligned))
							Expect(
								MustSucceed(w1.Commit(ctx)),
							).To(Equal(15*telem.SecondTS + 1))
							i := MustSucceed(dataDB.OpenIterator(
								unary.IteratorConfig{Bounds: telem.TimeRangeMax},
							))
							Expect(i.SeekFirst(ctx)).To(BeTrue())
							Expect(i.Next(ctx, telem.TimeSpanMax)).To(BeTrue())
							Expect(
								SeriesAt(i.Value(), 0),
							).To(MatchSeriesDataV[int64](3, 4, 5))
							Expect(i.Close()).To(Succeed())
						},
					)
					Describe("Restart at an alignment", func() {
						b := telem.NewAlignment(4, 0)
						// values returns the committed data values in tr.
						DescribeTable(
							"Past a gap",
							func(ctx SpecContext, start, preset telem.TimeStamp) {
								w2.SetDomainStart(preset)
								Expect(MustSucceed2(w2.RestartAtUnless(
									ctx,
									start,
									telem.NewSeries([]int64{0}),
									b,
									0,
									nil,
									nil,
								))).To(Equal(b))
								Expect(
									MustSucceed(w2.Commit(ctx)),
								).To(Equal(11*telem.SecondTS + 1))
								Expect(values(ctx, telem.NewRangeSeconds(11, 12))).
									To(Equal([]int64{0}))
								Expect(values(ctx, telem.NewRangeSeconds(13, 16))).
									To(Equal([]int64{3, 4}))
							},
							Entry(
								"at the start it is given",
								11*telem.SecondTS,
								10*telem.SecondTS,
							),
							Entry(
								"at the start of SetDomainStart for a zero start",
								telem.TimeStamp(0),
								11*telem.SecondTS,
							),
						)
						DescribeTable(
							"Over the samples of another holder",
							func(
								ctx SpecContext,
								start telem.TimeStamp,
								series telem.Series,
								last telem.TimeStamp,
							) {
								Expect(w2.RestartAtUnless(
									ctx,
									start,
									series,
									b,
									last,
									nil,
									nil,
								)).Error().To(MatchError(domain.ErrWriteConflict))
								Expect(values(ctx, telem.TimeRangeMax)).To(BeEmpty())
								Expect(
									MustSucceed(w1.Commit(ctx)),
								).To(Equal(14*telem.SecondTS + 1))
								Expect(values(ctx, telem.TimeRangeMax)).
									To(Equal([]int64{3, 4}))
							},
							Entry(
								"with a start inside the domain",
								14*telem.SecondTS,
								telem.NewSeries([]int64{0}),
								telem.TimeStamp(0),
							),
							Entry(
								"with a start before the domain that runs into it",
								12*telem.SecondTS,
								telem.NewSeries([]int64{0, 1}),
								telem.TimeStamp(0),
							),
							Entry(
								"with the stamp of its last sample in the domain",
								12*telem.SecondTS,
								telem.NewSeries([]int64{0, 1}),
								13*telem.SecondTS,
							),
							Entry(
								"with samples past the last stamp of the index",
								12*telem.SecondTS,
								telem.NewSeries([]int64{0, 1, 2, 3, 4}),
								telem.TimeStamp(0),
							),
							Entry(
								"with a start between two stamps",
								12*telem.SecondTS+500*telem.MillisecondTS,
								telem.NewSeries([]int64{0}),
								telem.TimeStamp(0),
							),
						)
						Specify(
							"Past a gap in a group, hidden until the group publishes",
							func(ctx SpecContext) {
								var g domain.Group
								Expect(MustSucceed2(w2.RestartAtUnless(
									ctx,
									11*telem.SecondTS,
									telem.NewSeries([]int64{0}),
									b,
									0,
									&g,
									nil,
								))).To(Equal(b))
								Expect(values(ctx, telem.TimeRangeMax)).To(BeEmpty())
								g.Publish()
								Expect(values(ctx, telem.TimeRangeMax)).
									To(Equal([]int64{3, 4}))
							},
						)
						Specify("Past a gap at a start that no index domain holds",
							func(ctx SpecContext) {
								Expect(MustSucceed2(w2.RestartAtUnless(
									ctx,
									20*telem.SecondTS,
									telem.NewSeries([]int64{0}),
									b,
									0,
									nil,
									nil,
								))).To(Equal(b))
								Expect(values(ctx, telem.TimeRangeMax)).
									To(Equal([]int64{3, 4}))
							},
						)
						Specify("At the next position of the domain",
							func(ctx SpecContext) {
								Expect(MustSucceed2(w2.RestartAtUnless(
									ctx,
									10*telem.SecondTS,
									telem.NewSeries([]int64{5}),
									a.AddSamples(2),
									0,
									nil,
									nil,
								))).To(Equal(a.AddSamples(2)))
								Expect(
									MustSucceed(w1.Commit(ctx)),
								).To(Equal(15*telem.SecondTS + 1))
								Expect(values(ctx, telem.NewRangeSeconds(10, 16))).
									To(Equal([]int64{3, 4, 5}))
							},
						)
						Specify(
							"Past a gap after samples that the index does not stamp",
							func(ctx SpecContext) {
								MustSucceed2(w1.WriteAtUnless(
									telem.NewSeries([]int64{5, 6}),
									a.AddSamples(2),
									0,
									nil,
								))
								Expect(w2.RestartAtUnless(
									ctx,
									10*telem.SecondTS,
									telem.NewSeries([]int64{0}),
									b,
									0,
									nil,
									nil,
								)).Error().To(MatchError(index.ErrDiscontinuous))
								Expect(w2.WriteAtUnless(
									telem.NewSeries([]int64{0}),
									b,
									0,
									nil,
								)).Error().To(MatchError(unary.ErrMisaligned))
								Expect(values(ctx, telem.TimeRangeMax)).To(BeEmpty())
							},
						)
						DescribeTable(
							"Skipped",
							func(ctx SpecContext, firstHeld int) {
								asked := 0
								skip := func(channel.Key) bool {
									asked++
									return asked >= firstHeld
								}
								at, skipped := MustSucceed2(w2.RestartAtUnless(
									ctx,
									10*telem.SecondTS,
									telem.NewSeries([]int64{0}),
									b,
									0,
									nil,
									skip,
								))
								Expect(at).To(BeZero())
								Expect(skipped).To(BeTrue())
								Expect(
									MustSucceed(w1.Commit(ctx)),
								).To(Equal(14*telem.SecondTS + 1))
								Expect(values(ctx, telem.TimeRangeMax)).
									To(Equal([]int64{3, 4}))
							},
							Entry("before the claim's lock", 1),
							Entry("under the claim's lock", 2),
						)
					})
					Specify("Index held commit after the writer's own commit",
						func(ctx SpecContext) {
							MustSucceed2(w1.CommitHeldUnless(ctx, 0, nil, nil))
							called := false
							left, skipped := MustSucceed2(w1.CommitIndexHeldUnless(
								ctx,
								14*telem.SecondTS+1,
								nil,
								func(channel.Key) bool { return true },
								func() error {
									called = true
									return nil
								},
							))
							Expect(left).To(BeTrue())
							Expect(skipped).To(BeFalse())
							Expect(called).To(BeTrue())
						},
					)
					Specify("Commit with a zero end after another writer's commit",
						func(ctx SpecContext) {
							Expect(
								MustSucceed(w1.Commit(ctx)),
							).To(Equal(14*telem.SecondTS + 1))
							MustSucceed2(w2.WriteAtUnless(
								telem.NewSeries([]int64{5}),
								a.AddSamples(2),
								0,
								nil,
							))
							left, skipped := MustSucceed2(
								w1.CommitHeldUnless(ctx, 0, nil, nil),
							)
							Expect(left).To(BeFalse())
							Expect(skipped).To(BeFalse())
							left, skipped = MustSucceed2(w2.CommitHeldUnless(
								ctx,
								15*telem.SecondTS+1,
								nil,
								nil,
							))
							Expect(left).To(BeTrue())
							Expect(skipped).To(BeFalse())
						},
					)
					Specify("Left commit of a series in a domain that ended",
						func(ctx SpecContext) {
							b := telem.NewAlignment(4, 0)
							Expect(w2.WriteAtUnless(
								telem.NewSeries([]int64{0}),
								b,
								0,
								nil,
							)).Error().To(MatchError(unary.ErrMisaligned))
							left, skipped := MustSucceed2(
								w2.CommitHeldUnless(ctx, 0, nil, nil),
							)
							Expect(left).To(BeFalse())
							Expect(skipped).To(BeFalse())
							Expect(
								MustSucceed(w2.EndDomainUnless(ctx, nil, nil)),
							).To(BeFalse())
							MustSucceed2(w2.WriteAtUnless(
								telem.NewSeries([]int64{0}),
								b,
								0,
								nil,
							))
							Expect(
								MustSucceed(w2.Commit(ctx)),
							).To(Equal(10*telem.SecondTS + 1))
							left, skipped = MustSucceed2(w1.CommitHeldUnless(
								ctx,
								14*telem.SecondTS+1,
								nil,
								nil,
							))
							Expect(left).To(BeTrue())
							Expect(skipped).To(BeFalse())
						},
					)
				})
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
					w := MustSucceed(dataDB.OpenWriter(ctx, unary.WriterConfig{
						Start: 10 * telem.SecondTS,
					}))
					Expect(
						MustSucceed2(
							w.WriteUnless(telem.NewSeries([]int64{0, 1, 2, 3, 4}), nil),
						),
					).To(Equal(telem.NewAlignment(telem.LeadingDomain+1, 0)))
					Expect(MustSucceed(w.Commit(ctx))).To(Equal(14*telem.SecondTS + 1))
					Expect(w.Close()).To(Succeed())

					Expect(dataDB.OpenWriter(ctx, unary.WriterConfig{
						Start: 12 * telem.SecondTS,
					})).Error().To(And(
						MatchError(ContainSubstring("channel <%d>", data)),
						MatchError(ContainSubstring("overlaps")),
					))
				})
				Describe("Index commits in the groups of two holders", func() {
					// open opens index writers A and B and a data writer, which share
					// their domains at 10 s. A commits its stamps in gA, which does not
					// publish, as a Cesium writer does between the release of the
					// index claim and its Publish. With more, B then writes one more
					// stamp, and the data writer one more sample.
					open := func(
						ctx SpecContext,
						gA *domain.Group,
						more bool,
					) (iA, iB, dW *unary.Writer) {
						GinkgoHelper()
						iA = MustSucceed(indexDB.OpenWriter(ctx, unary.WriterConfig{
							Start: 10 * telem.SecondTS,
						}))
						MustSucceed2(
							iA.WriteUnless(telem.NewSeriesSecondsTSV(10, 11), nil),
						)
						iB = MustSucceed(indexDB.OpenWriter(ctx, unary.WriterConfig{
							Start: 20 * telem.SecondTS,
						}))
						MustSucceed2(
							iB.WriteUnless(telem.NewSeriesSecondsTSV(12, 13), nil),
						)
						dW = MustSucceed(dataDB.OpenWriter(ctx, unary.WriterConfig{
							Start: 10 * telem.SecondTS,
						}))
						MustSucceed2(
							dW.WriteUnless(telem.NewSeries([]int64{0, 1, 2, 3}), nil),
						)
						left, skipped := MustSucceed2(
							iA.CommitHeldUnless(ctx, 0, gA, nil),
						)
						Expect(left).To(BeFalse())
						Expect(skipped).To(BeFalse())
						if more {
							MustSucceed2(
								iB.WriteUnless(telem.NewSeriesSecondsTSV(14), nil),
							)
							MustSucceed2(
								dW.WriteUnless(telem.NewSeries([]int64{4}), nil),
							)
						}
						return iA, iB, dW
					}
					closeAll := func(ws ...*unary.Writer) {
						GinkgoHelper()
						for _, w := range ws {
							Expect(w.Close()).To(Succeed())
						}
					}
					DescribeTable(
						"Should end the data domain through the stamps of the index "+
							"before the group of another holder publishes",
						func(ctx SpecContext, more bool, expected []int64) {
							var gA, gB domain.Group
							iA, iB, dW := open(ctx, &gA, more)
							var kept bool
							MustSucceed2(iB.CommitIndexHeldUnless(ctx, 0, &gB, nil,
								func() (err error) {
									gB.Reveal()
									kept, err = dW.EndDomainUnless(ctx, &gB, nil)
									return err
								},
							))
							Expect(kept).To(BeFalse())
							gB.Publish()
							gA.Publish()
							closeAll(dW, iB, iA)
							Expect(values(ctx, telem.TimeRangeMax)).To(Equal(expected))
						},
						Entry(
							"with a stamp of the other holder",
							true,
							[]int64{0, 1, 2, 3, 4},
						),
						Entry(
							"with no stamp of the other holder",
							false,
							[]int64{0, 1, 2, 3},
						),
					)
					It(
						"Should commit held data through the stamps of the index "+
							"before the group of another holder publishes",
						func(ctx SpecContext) {
							var gA, gB domain.Group
							iA, iB, dW := open(ctx, &gA, true)
							var left, skipped bool
							MustSucceed2(iB.CommitIndexHeldUnless(ctx, 0, &gB, nil,
								func() (err error) {
									gB.Reveal()
									left, skipped, err = dW.CommitHeldUnless(
										ctx,
										0,
										&gB,
										nil,
									)
									return err
								},
							))
							Expect(left).To(BeFalse())
							Expect(skipped).To(BeFalse())
							gB.Publish()
							gA.Publish()
							closeAll(dW, iB, iA)
							Expect(values(ctx, telem.TimeRangeMax)).
								To(Equal([]int64{0, 1, 2, 3, 4}))
						},
					)
				})
				Describe("Auto file switch", func() {
					writeAcrossFileSwitch := func(ctx SpecContext) {
						GinkgoHelper()
						w1 := MustSucceed(
							indexDB.OpenWriter(
								ctx,
								unary.WriterConfig{
									Start: 10 * telem.SecondTS,
								},
							),
						)
						w2 := MustSucceed(
							dataDB.OpenWriter(
								ctx,
								unary.WriterConfig{
									Start: 10 * telem.SecondTS,
								},
							),
						)

						By("Writing telemetry")
						MustSucceed2(
							w1.WriteUnless(
								telem.NewSeriesSecondsTSV(
									10,
									11,
									13,
									14,
									15,
									16,
									17,
								),
								nil,
							),
						)
						MustSucceed2(
							w2.WriteUnless(
								telem.NewSeriesV[int64](
									100,
									101,
									103,
									104,
									105,
									106,
									107,
								),
								nil,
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
						MustSucceed2(
							w1.WriteUnless(
								telem.NewSeriesSecondsTSV(23, 29, 31, 37, 41, 43),
								nil,
							),
						)
						MustSucceed2(
							w2.WriteUnless(
								telem.NewSeriesV[int64](
									203,
									209,
									301,
									307,
									401,
									403,
								),
								nil,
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
						MustSucceed2(
							w1.WriteUnless(telem.NewSeriesSecondsTSV(47, 53), nil),
						)

						By(
							"Asserting that the first writer is now writing to a different file",
						)
						l = filterDataFiles(MustSucceed(indexFS.List("")))
						Expect(l).To(HaveLen(2))
						Expect(
							[]int64{l[0].Size(), l[1].Size()},
						).To(ConsistOf(int64(13*telem.Int64T.Density()), int64(2*telem.Int64T.Density())))

						Expect(w1.Commit(ctx)).To(Equal(53*telem.SecondTS + 1))

						Expect(w1.Close()).To(Succeed())
						Expect(w2.Close()).To(Succeed())
					}
					Specify(
						"File cutoff on commit with no preset end",
						func(ctx SpecContext) {
							writeAcrossFileSwitch(ctx)

							By("Asserting that the data is correct", func() {
								i := MustSucceed(dataDB.OpenIterator(
									unary.IteratorConfig{Bounds: telem.TimeRangeMax},
								))
								Expect(i.SeekFirst(ctx)).To(BeTrue())
								Expect(i.Next(ctx, telem.TimeSpanMax)).To(BeTrue())
								f := i.Value()
								Expect(
									SeriesAt(f, 0),
								).To(MatchSeriesDataV[int64](100, 101, 103, 104, 105, 106, 107))
								Expect(
									SeriesAt(f, 0).TimeRange,
								).To(Equal((10 * telem.SecondTS).Range(17*telem.SecondTS + 1)))
								Expect(
									SeriesAt(f, 1),
								).To(MatchSeriesDataV[int64](203, 209, 301, 307, 401, 403))
								Expect(
									SeriesAt(f, 1).TimeRange,
								).To(Equal((17*telem.SecondTS + 1).Range(43*telem.SecondTS + 1)))
								Expect(i.Close()).To(Succeed())
							})
						},
					)
					Specify(
						"Special case where the file exceeds limit by 1",
						func(ctx SpecContext) {
							writeAcrossFileSwitch(ctx)

							By("Asserting that the data is correct", func() {
								i := MustSucceed(dataDB.OpenIterator(
									unary.IterRange(telem.TimeRangeMax),
								))
								Expect(i.SeekFirst(ctx)).To(BeTrue())
								Expect(i.Next(ctx, telem.TimeSpanMax)).To(BeTrue())
								f := i.Value()
								Expect(SeriesAt(f, 0).Len()).To(Equal(int64(7)))
								Expect(
									SeriesAt(f, 0).TimeRange,
								).To(Equal((10 * telem.SecondTS).Range(17*telem.SecondTS + 1)))
								Expect(SeriesAt(f, 1).Len()).To(Equal(int64(6)))
								Expect(
									SeriesAt(f, 1).TimeRange,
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
							w1 := MustSucceed(
								indexDB.OpenWriter(
									ctx,
									unary.WriterConfig{
										Start: 10 * telem.SecondTS,
										End:   100 * telem.SecondTS,
									},
								),
							)
							w2 := MustSucceed(
								dataDB.OpenWriter(
									ctx,
									unary.WriterConfig{
										Start: 10 * telem.SecondTS,
										End:   100 * telem.SecondTS,
									},
								),
							)

							By("Writing telemetry")
							MustSucceed2(
								w1.WriteUnless(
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
									nil,
								),
							)
							MustSucceed2(
								w2.WriteUnless(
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
									nil,
								),
							)

							By("Committing the data")
							Expect(w1.Commit(ctx)).To(Equal(25*telem.SecondTS + 1))
							Expect(w2.Commit(ctx)).To(Equal(25*telem.SecondTS + 1))

							By("Writing more telemetry")
							MustSucceed2(
								w1.WriteUnless(
									telem.NewSeriesSecondsTSV(29, 31, 37, 41, 43),
									nil,
								),
							)
							MustSucceed2(
								w2.WriteUnless(
									telem.NewSeriesV[int64](209, 301, 307, 401, 403),
									nil,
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

							Expect(w1.Close()).To(Succeed())
							Expect(w2.Close()).To(Succeed())

							By("Asserting that the data is correct", func() {
								i := MustSucceed(dataDB.OpenIterator(
									unary.IterRange(telem.TimeRangeMax),
								))
								Expect(i.SeekFirst(ctx)).To(BeTrue())
								Expect(i.Next(ctx, telem.TimeSpanMax)).To(BeTrue())
								f := i.Value()
								Expect(SeriesAt(f, 0).Len()).To(Equal(int64(11)))
								Expect(SeriesAt(f, 1).Len()).To(Equal(int64(5)))
								Expect(
									f.Get(data).Data(),
								).To(Equal(telem.NewSeriesV[int64](100, 101, 103, 104, 105, 106, 107, 108, 200, 203, 205, 209, 301, 307, 401, 403).Data))
								Expect(
									SeriesAt(f, 0).TimeRange,
								).To(Equal((10 * telem.SecondTS).Range(25*telem.SecondTS + 1)))
								Expect(
									SeriesAt(f, 1).TimeRange,
								).To(Equal((25*telem.SecondTS + 1).Range(43*telem.SecondTS + 1)))
								Expect(i.Close()).To(Succeed())
							})
						},
					)

					Specify("Just enough data to switch files", func(ctx SpecContext) {
						w1 := MustSucceed(
							indexDB.OpenWriter(
								ctx,
								unary.WriterConfig{
									Start: 10 * telem.SecondTS,
									End:   100 * telem.SecondTS,
								},
							),
						)
						w2 := MustSucceed(
							dataDB.OpenWriter(
								ctx,
								unary.WriterConfig{
									Start: 10 * telem.SecondTS,
									End:   100 * telem.SecondTS,
								},
							),
						)

						By("Writing telemetry")
						MustSucceed2(w1.WriteUnless(telem.NewSeriesSecondsTSV(10), nil))
						MustSucceed2(w2.WriteUnless(telem.NewSeriesV[int64](100), nil))

						By("Committing the data")
						Expect(w1.Commit(ctx)).To(Equal(10*telem.SecondTS + 1))
						Expect(w2.Commit(ctx)).To(Equal(10*telem.SecondTS + 1))

						By("Writing more telemetry")
						MustSucceed2(
							w1.WriteUnless(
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
								nil,
							),
						)
						MustSucceed2(
							w2.WriteUnless(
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
								nil,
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

						Expect(w1.Close()).To(Succeed())
						Expect(w2.Close()).To(Succeed())

						By("Asserting that the data is correct", func() {
							i := MustSucceed(dataDB.OpenIterator(
								unary.IteratorConfig{Bounds: telem.TimeRangeMax},
							))
							Expect(i.SeekFirst(ctx)).To(BeTrue())
							Expect(i.Next(ctx, telem.TimeSpanMax)).To(BeTrue())
							f := i.Value()
							Expect(SeriesAt(f, 0).Len()).To(Equal(int64(10)))
							Expect(
								SeriesAt(f, 0).Data,
							).To(Equal(telem.NewSeriesV[int64](100, 101, 102, 103, 104, 105, 106, 107, 108, 109).Data))
							Expect(
								SeriesAt(f, 0).TimeRange,
							).To(Equal((10 * telem.SecondTS).Range(19*telem.SecondTS + 1)))
							Expect(i.Close()).To(Succeed())
						})
					})
				})
				DescribeTable(
					"Should report whether a commit after the last write of the "+
						"writer stored its series through an end",
					func(
						ctx SpecContext,
						after func(SpecContext, *unary.Writer),
						end telem.TimeStamp,
						stored bool,
					) {
						iw := MustSucceed(indexDB.OpenWriter(ctx, unary.WriterConfig{
							Start: 10 * telem.SecondTS,
						}))
						MustSucceed2(
							iw.WriteUnless(telem.NewSeriesSecondsTSV(10, 11), nil),
						)
						MustSucceed(iw.Commit(ctx))
						Expect(iw.Close()).To(Succeed())
						w := MustSucceed(dataDB.OpenWriter(ctx, unary.WriterConfig{
							Start: 10 * telem.SecondTS,
						}))
						MustSucceed2(w.WriteUnless(telem.NewSeries([]int64{0}), nil))
						after(ctx, w)
						Expect(MustSucceed(w.Stored(end))).To(Equal(stored))
						Expect(w.Close()).To(Succeed())
					},
					Entry(
						"before a commit",
						func(SpecContext, *unary.Writer) {},
						10*telem.SecondTS+1,
						false,
					),
					Entry(
						"after its own commit",
						func(ctx SpecContext, w *unary.Writer) {
							Expect(MustSucceed(w.Commit(ctx))).
								To(Equal(10*telem.SecondTS + 1))
						},
						10*telem.SecondTS+1,
						true,
					),
					Entry(
						"for an end past its own commit",
						func(ctx SpecContext, w *unary.Writer) {
							Expect(MustSucceed(w.Commit(ctx))).
								To(Equal(10*telem.SecondTS + 1))
						},
						11*telem.SecondTS+1,
						false,
					),
					Entry(
						"after a commit of another holder of its claim",
						func(ctx SpecContext, _ *unary.Writer) {
							other := MustSucceed(dataDB.OpenWriter(
								ctx,
								unary.WriterConfig{Start: 11 * telem.SecondTS},
							))
							MustSucceed2(
								other.WriteUnless(telem.NewSeries([]int64{1}), nil),
							)
							Expect(MustSucceed(other.Commit(ctx))).
								To(Equal(11*telem.SecondTS + 1))
							Expect(other.Close()).To(Succeed())
						},
						10*telem.SecondTS+1,
						true,
					),
					Entry(
						"after a write since its commit",
						func(ctx SpecContext, w *unary.Writer) {
							Expect(MustSucceed(w.Commit(ctx))).
								To(Equal(10*telem.SecondTS + 1))
							MustSucceed2(
								w.WriteUnless(telem.NewSeries([]int64{1}), nil),
							)
						},
						10*telem.SecondTS+1,
						false,
					),
				)
			})

			Describe("Open writers", func() {
				var (
					db *unary.DB
					fs fs.FS
				)
				BeforeEach(func(ctx SpecContext) {
					fs = openFS()
					db = MustOpen(unary.Open(ctx, unary.Config{
						FS: fs,
						Channel: channel.Channel{
							Key:      2,
							DataType: telem.TimestampT,
							IsIndex:  true,
						},
						Instrumentation: PanicLogger(),
					}))
				})
				Describe("Shared claims", func() {
					Specify(
						"Commit with an end that another writer of the claim wrote past",
						func(ctx SpecContext) {
							w1 := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
								Start: 10 * telem.SecondTS,
							}))
							MustSucceed2(
								w1.WriteUnless(telem.NewSeriesSecondsTSV(10), nil),
							)
							w2 := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
								Start: 20 * telem.SecondTS,
							}))
							MustSucceed2(
								w2.WriteUnless(telem.NewSeriesSecondsTSV(11, 12), nil),
							)
							left, skipped := MustSucceed2(w1.CommitHeldUnless(
								ctx,
								10*telem.SecondTS+1,
								nil,
								nil,
							))
							Expect(left).To(BeFalse())
							Expect(skipped).To(BeFalse())
							Expect(w2.Close()).To(Succeed())
							Expect(w1.Close()).To(Succeed())
							Expect(MustSucceed(hasDataFor(
								ctx,
								db,
								(12 * telem.SecondTS).Range(13*telem.SecondTS),
							))).To(BeTrue())
						},
					)
					Specify(
						"Left commit of a series that a later domain of the claim "+
							"does not hold",
						func(ctx SpecContext) {
							w1 := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
								Start: 10 * telem.SecondTS,
							}))
							MustSucceed2(
								w1.WriteUnless(telem.NewSeriesSecondsTSV(10), nil),
							)
							w2 := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
								Start: 20 * telem.SecondTS,
							}))
							MustSucceed2(
								w2.WriteUnless(telem.NewSeriesSecondsTSV(11), nil),
							)
							Expect(
								MustSucceed(w2.Commit(ctx)),
							).To(Equal(11*telem.SecondTS + 1))
							Expect(
								MustSucceed(w2.EndDomainUnless(ctx, nil, nil)),
							).To(BeFalse())
							w2.SetDomainStart(15 * telem.SecondTS)
							MustSucceed2(
								w2.WriteUnless(telem.NewSeriesSecondsTSV(15), nil),
							)
							Expect(
								MustSucceed(w2.Commit(ctx)),
							).To(Equal(15*telem.SecondTS + 1))
							calls := 0
							left, skipped := MustSucceed2(
								w1.CommitIndexHeldUnless(
									ctx,
									10*telem.SecondTS+1,
									nil,
									nil,
									func() error {
										calls++
										return nil
									},
								),
							)
							Expect(left).To(BeTrue())
							Expect(skipped).To(BeFalse())
							Expect(calls).To(Equal(1))
							Expect(w2.Close()).To(Succeed())
							Expect(w1.Close()).To(Succeed())
						},
					)
					Specify(
						"Domain start of a claim another writer has written",
						func(ctx SpecContext) {
							w1 := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
								Start: 10 * telem.SecondTS,
							}))
							MustSucceed2(
								w1.WriteUnless(telem.NewSeriesSecondsTSV(10, 11), nil),
							)
							w2 := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
								Start: 20 * telem.SecondTS,
							}))
							w2.SetDomainStart(20 * telem.SecondTS)
							MustSucceed2(
								w2.WriteUnless(telem.NewSeriesSecondsTSV(12, 13), nil),
							)
							Expect(
								MustSucceed(w2.Commit(ctx)),
							).To(Equal(13*telem.SecondTS + 1))
							Expect(w2.Close()).To(Succeed())
							Expect(w1.Close()).To(Succeed())
							Expect(MustSucceed(hasDataFor(
								ctx,
								db,
								(10 * telem.SecondTS).Range(11*telem.SecondTS),
							))).To(BeTrue())
						},
					)
					Specify(
						"Held commit that another writer of the claim already stored",
						func(ctx SpecContext) {
							w1 := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
								Start: 10 * telem.SecondTS,
							}))
							MustSucceed2(
								w1.WriteUnless(telem.NewSeriesSecondsTSV(10, 11), nil),
							)
							w2 := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
								Start: 20 * telem.SecondTS,
							}))
							Expect(
								MustSucceed(w2.Commit(ctx)),
							).To(Equal(11*telem.SecondTS + 1))
							left, skipped := MustSucceed2(w1.CommitHeldUnless(
								ctx,
								10*telem.SecondTS+1,
								nil,
								nil,
							))
							Expect(left).To(BeTrue())
							Expect(skipped).To(BeFalse())
							Expect(w2.Close()).To(Succeed())
							Expect(w1.Close()).To(Succeed())
						},
					)
					Specify(
						"Held commit after another writer rolled the file over",
						func(ctx SpecContext) {
							rolled := MustOpen(unary.Open(ctx, unary.Config{
								FS: openFS(),
								Channel: channel.Channel{
									Key:      3,
									DataType: telem.TimestampT,
									IsIndex:  true,
								},
								FileSize:        telem.Size(telem.TimestampT.Density()),
								Instrumentation: PanicLogger(),
							}))
							w1 := MustSucceed(rolled.OpenWriter(ctx, unary.WriterConfig{
								Start: 10 * telem.SecondTS,
							}))
							MustSucceed2(
								w1.WriteUnless(telem.NewSeriesSecondsTSV(10, 11), nil),
							)
							w2 := MustSucceed(rolled.OpenWriter(ctx, unary.WriterConfig{
								Start: 20 * telem.SecondTS,
							}))
							Expect(
								MustSucceed(w2.Commit(ctx)),
							).To(Equal(11*telem.SecondTS + 1))
							left, skipped := MustSucceed2(w1.CommitHeldUnless(
								ctx,
								11*telem.SecondTS+1,
								nil,
								nil,
							))
							Expect(left).To(BeTrue())
							Expect(skipped).To(BeFalse())
							Expect(w2.Close()).To(Succeed())
							Expect(w1.Close()).To(Succeed())
						},
					)
					DescribeTable(
						"Index held commit after another writer of the claim commits",
						func(
							ctx SpecContext,
							end telem.TimeStamp,
							held bool,
							left bool,
							skipped bool,
							calls int,
						) {
							w1 := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
								Start: 10 * telem.SecondTS,
							}))
							MustSucceed2(
								w1.WriteUnless(telem.NewSeriesSecondsTSV(10, 11), nil),
							)
							w2 := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
								Start: 20 * telem.SecondTS,
							}))
							Expect(
								MustSucceed(w2.Commit(ctx)),
							).To(Equal(11*telem.SecondTS + 1))
							skipCalls := 0
							called := false
							gotLeft, gotSkipped := MustSucceed2(
								w1.CommitIndexHeldUnless(
									ctx,
									end,
									nil,
									func(channel.Key) bool {
										skipCalls++
										return held
									},
									func() error {
										called = true
										return nil
									},
								),
							)
							Expect(gotLeft).To(Equal(left))
							Expect(gotSkipped).To(Equal(skipped))
							Expect(skipCalls).To(Equal(calls))
							Expect(called).To(Equal(!skipped))
							Expect(w2.Close()).To(Succeed())
							Expect(w1.Close()).To(Succeed())
						},
						Entry(
							"when the commit reaches the end",
							11*telem.SecondTS+1,
							false,
							true,
							false,
							0,
						),
						Entry(
							"when the commit reaches the end and skip holds the channel",
							11*telem.SecondTS+1,
							true,
							true,
							false,
							0,
						),
						Entry(
							"when the commit reaches past the end",
							10*telem.SecondTS+1,
							false,
							true,
							false,
							0,
						),
						Entry(
							"when the commit ends before the end",
							12*telem.SecondTS,
							false,
							false,
							false,
							1,
						),
						Entry(
							"when the commit ends before the end and skip holds the "+
								"channel",
							12*telem.SecondTS,
							true,
							false,
							true,
							1,
						),
					)
					DescribeTable(
						"Index held commit that no other writer stored",
						func(ctx SpecContext, held bool) {
							w := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
								Start: 10 * telem.SecondTS,
							}))
							MustSucceed2(
								w.WriteUnless(telem.NewSeriesSecondsTSV(10, 11), nil),
							)
							called := false
							left, skipped := MustSucceed2(
								w.CommitIndexHeldUnless(
									ctx,
									11*telem.SecondTS+1,
									nil,
									func(channel.Key) bool { return held },
									func() error {
										called = true
										return nil
									},
								),
							)
							Expect(left).To(BeFalse())
							Expect(skipped).To(Equal(held))
							Expect(called).To(Equal(!held))
							Expect(w.Close()).To(Succeed())
							Expect(MustSucceed(hasDataFor(
								ctx,
								db,
								(10 * telem.SecondTS).Range(11*telem.SecondTS+1),
							))).To(Equal(!held))
						},
						Entry("when skip does not hold the channel", false),
						Entry("when skip holds the channel", true),
					)
					Specify(
						"Index held commit that holds the claim until then returns",
						func(ctx SpecContext) {
							w1 := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
								Start: 10 * telem.SecondTS,
							}))
							MustSucceed2(
								w1.WriteUnless(telem.NewSeriesSecondsTSV(10), nil),
							)
							w2 := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
								Start: 20 * telem.SecondTS,
							}))
							wrote := make(chan struct{})
							left, skipped := MustSucceed2(w1.CommitIndexHeldUnless(
								ctx,
								10*telem.SecondTS+1,
								nil,
								nil,
								func() error {
									go func() {
										defer GinkgoRecover()
										MustSucceed2(w2.WriteUnless(
											telem.NewSeriesSecondsTSV(11),
											nil,
										))
										close(wrote)
									}()
									Consistently(wrote, 50*time.Millisecond).
										ShouldNot(BeClosed())
									return nil
								},
							))
							Eventually(wrote).Should(BeClosed())
							Expect(left).To(BeFalse())
							Expect(skipped).To(BeFalse())
							Expect(w2.Close()).To(Succeed())
							Expect(w1.Close()).To(Succeed())
						},
					)
					Specify(
						"Index held commit whose then fails",
						func(ctx SpecContext) {
							w := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
								Start: 10 * telem.SecondTS,
							}))
							MustSucceed2(
								w.WriteUnless(telem.NewSeriesSecondsTSV(10), nil),
							)
							thenErr := errors.New("then failed")
							Expect(w.CommitIndexHeldUnless(
								ctx,
								10*telem.SecondTS+1,
								nil,
								nil,
								func() error { return thenErr },
							)).Error().To(MatchError(thenErr.Error()))
							Expect(w.Close()).To(Succeed())
							Expect(MustSucceed(hasDataFor(
								ctx,
								db,
								(10 * telem.SecondTS).Range(11*telem.SecondTS),
							))).To(BeTrue())
						},
					)
					DescribeTable(
						"Commit of the samples before the last write",
						func(ctx SpecContext, held bool, stored []telem.TimeStamp) {
							w := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
								Start: 10 * telem.SecondTS,
							}))
							MustSucceed2(
								w.WriteUnless(telem.NewSeriesSecondsTSV(10, 11), nil),
							)
							MustSucceed2(
								w.WriteUnless(telem.NewSeriesSecondsTSV(12), nil),
							)
							called := false
							Expect(w.CommitBeforeLastWriteUnless(
								ctx,
								nil,
								func(channel.Key) bool { return held },
								func() error {
									called = true
									return nil
								},
							)).To(Equal(held))
							Expect(called).To(Equal(!held))
							f := MustSucceed(ReadUnary(ctx, db, telem.TimeRangeMax))
							var stamps []telem.TimeStamp
							for s := range f.Series() {
								stamps = append(
									stamps,
									s.Unmarshal[telem.TimeStamp]()...,
								)
							}
							Expect(stamps).To(Equal(stored))
							Expect(
								MustSucceed(w.Commit(ctx)),
							).To(Equal(12*telem.SecondTS + 1))
							Expect(w.Close()).To(Succeed())
						},
						Entry(
							"when skip does not hold the channel",
							false,
							[]telem.TimeStamp{10 * telem.SecondTS, 11 * telem.SecondTS},
						),
						Entry(
							"when skip holds the channel",
							true,
							[]telem.TimeStamp(nil),
						),
					)
					Specify(
						"Commit of the samples of an index before the last write in a "+
							"group, shown once then returns, before the group "+
							"publishes",
						func(ctx SpecContext) {
							var g domain.Group
							w := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
								Start: 10 * telem.SecondTS,
							}))
							MustSucceed2(
								w.WriteUnless(telem.NewSeriesSecondsTSV(10, 11), nil),
							)
							MustSucceed2(
								w.WriteUnless(telem.NewSeriesSecondsTSV(12), nil),
							)
							it := DeferClose(MustSucceed(db.OpenIterator(
								unary.IterRange(telem.TimeRangeMax),
							)))
							shownInThen := true
							Expect(w.CommitBeforeLastWriteUnless(
								ctx,
								&g,
								nil,
								func() error {
									shownInThen = it.SeekFirst(ctx)
									return nil
								},
							)).To(BeFalse())
							Expect(shownInThen).To(BeFalse())
							Expect(it.SeekFirst(ctx)).To(BeTrue())
							g.Publish()
							Expect(w.Close()).To(Succeed())
						},
					)
					Specify(
						"Held commit of a series written after a commit at the "+
							"same end",
						func(ctx SpecContext) {
							w := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
								Start: 10 * telem.SecondTS,
							}))
							MustSucceed2(
								w.WriteUnless(telem.NewSeriesSecondsTSV(10), nil),
							)
							Expect(
								MustSucceed(w.Commit(ctx)),
							).To(Equal(10*telem.SecondTS + 1))
							MustSucceed2(
								w.WriteUnless(telem.NewSeriesSecondsTSV(10), nil),
							)
							left, skipped := MustSucceed2(w.CommitHeldUnless(
								ctx,
								10*telem.SecondTS+1,
								nil,
								nil,
							))
							Expect(left).To(BeFalse())
							Expect(skipped).To(BeFalse())
							Expect(w.Close()).To(Succeed())
							it := DeferClose(MustSucceed(db.OpenIterator(
								unary.IterRange(telem.TimeRangeMax),
							)))
							Expect(it.SeekFirst(ctx)).To(BeTrue())
							Expect(it.Next(ctx, telem.TimeSpanMax)).To(BeTrue())
							Expect(it.Value().Len()).To(Equal(int64(2)))
						},
					)
					Specify(
						"Held commit of a series that repeats the last stamp after a "+
							"commit of the samples before it",
						func(ctx SpecContext) {
							w := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
								Start: 10 * telem.SecondTS,
							}))
							MustSucceed2(
								w.WriteUnless(telem.NewSeriesSecondsTSV(10, 11), nil),
							)
							MustSucceed2(
								w.WriteUnless(telem.NewSeriesSecondsTSV(11), nil),
							)
							Expect(w.CommitBeforeLastWriteUnless(
								ctx,
								nil,
								nil,
								func() error { return nil },
							)).To(BeFalse())
							left, skipped := MustSucceed2(w.CommitHeldUnless(
								ctx,
								11*telem.SecondTS+1,
								nil,
								nil,
							))
							Expect(left).To(BeFalse())
							Expect(skipped).To(BeFalse())
							Expect(w.Close()).To(Succeed())
							it := DeferClose(MustSucceed(db.OpenIterator(
								unary.IterRange(telem.TimeRangeMax),
							)))
							Expect(it.SeekFirst(ctx)).To(BeTrue())
							Expect(it.Next(ctx, telem.TimeSpanMax)).To(BeTrue())
							Expect(it.Value().Len()).To(Equal(int64(3)))
						},
					)
					Specify("Held commit that no other writer stored", func(
						ctx SpecContext,
					) {
						w := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
							Start: 10 * telem.SecondTS,
						}))
						MustSucceed2(
							w.WriteUnless(telem.NewSeriesSecondsTSV(10, 11), nil),
						)
						left, skipped := MustSucceed2(w.CommitHeldUnless(
							ctx,
							11*telem.SecondTS+1,
							nil,
							nil,
						))
						Expect(left).To(BeFalse())
						Expect(skipped).To(BeFalse())
						Expect(w.Close()).To(Succeed())
						Expect(MustSucceed(hasDataFor(
							ctx,
							db,
							(10 * telem.SecondTS).Range(11*telem.SecondTS+1),
						))).To(BeTrue())
					})
					Specify("Held commit of a channel that skip holds", func(
						ctx SpecContext,
					) {
						w := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
							Start: 10 * telem.SecondTS,
						}))
						MustSucceed2(
							w.WriteUnless(telem.NewSeriesSecondsTSV(10, 11), nil),
						)
						left, skipped := MustSucceed2(w.CommitHeldUnless(
							ctx,
							11*telem.SecondTS+1,
							nil,
							func(channel.Key) bool { return true },
						))
						Expect(left).To(BeFalse())
						Expect(skipped).To(BeTrue())
						Expect(w.Close()).To(Succeed())
						Expect(MustSucceed(hasDataFor(
							ctx,
							db,
							(10 * telem.SecondTS).Range(11*telem.SecondTS+1),
						))).To(BeFalse())
					})
					Specify("Held commit of a stored series that skip holds", func(
						ctx SpecContext,
					) {
						w := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
							Start: 10 * telem.SecondTS,
						}))
						MustSucceed2(
							w.WriteUnless(telem.NewSeriesSecondsTSV(10, 11), nil),
						)
						Expect(
							MustSucceed(w.Commit(ctx)),
						).To(Equal(11*telem.SecondTS + 1))
						asked := 0
						left, skipped := MustSucceed2(w.CommitHeldUnless(
							ctx,
							11*telem.SecondTS+1,
							nil,
							func(channel.Key) bool {
								asked++
								return true
							},
						))
						Expect(left).To(BeTrue())
						Expect(skipped).To(BeFalse())
						Expect(asked).To(BeZero())
						Expect(w.Close()).To(Succeed())
					})
				})
				Describe("Waiting for a file descriptor", func() {
					var (
						writers []*unary.Writer
						opened  chan *unary.Writer
					)
					open := func(ctx context.Context, i int) *unary.Writer {
						GinkgoHelper()
						start := telem.TimeStamp(i+1) * telem.SecondTS
						w := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
							Start: start,
							End:   start + telem.SecondTS,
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
						Expect(waiting.Close()).To(Succeed())
						for _, w := range writers[1:] {
							Expect(w.Close()).To(Succeed())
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
							Expect(writers[0].Close()).To(Succeed())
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
						Expect(writers[0].Close()).To(Succeed())
						Eventually(
							cursor,
						).Should(Receive(Equal(telem.NewAlignment(telem.LeadingDomain+101, 0))))
						closeWriters()
					})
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
						FS: fs,
						Channel: channel.Channel{
							Key:      key,
							DataType: telem.TimestampT,
							IsIndex:  true,
						},
						Instrumentation: PanicLogger(),
					}))
				})
				It(
					"Should not allow operations on a closed writer",
					func(ctx SpecContext) {
						w := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
							Start: 10 * telem.SecondTS,
						},
						))
						Expect(w.Close()).To(Succeed())
						Expect(w.Commit(ctx)).Error().To(SatisfyAll(
							MatchError(unary.ErrWriterClosed),
							MatchError(ContainSubstring("channel <%d>", key)),
						),
						)
						Expect(w.WriteUnless(telem.Series{Data: []byte{1, 2, 3}}, nil)).
							Error().To(MatchError(unary.ErrWriterClosed))
						Expect(w.Persist()).To(MatchError(unary.ErrWriterClosed))
						Expect(w.Stored(10 * telem.SecondTS)).
							Error().To(MatchError(unary.ErrWriterClosed))
						Expect(
							w.CommitIndexHeldUnless(
								ctx,
								10*telem.SecondTS,
								nil,
								nil,
								nil,
							),
						).Error().To(MatchError(unary.ErrWriterClosed))
						Expect(w.Close()).To(Succeed())
					},
				)
				It(
					"Should not open a writer on a closed database",
					func(ctx SpecContext) {
						Expect(db.Close()).To(Succeed())
						_, err := db.OpenWriter(ctx, unary.WriterConfig{
							Start: 10 * telem.SecondTS,
						},
						)
						Expect(err).To(MatchError(unary.ErrDBClosed))
						Expect(
							err,
						).To(MatchError(ContainSubstring("channel <%d>", key)))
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
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		open := func() *unary.DB {
			GinkgoHelper()
			return MustSucceed(unary.Open(ctx, unary.Config{
				FS:              mem,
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
		w := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
			Start:                    10 * telem.SecondTS,
			EnableAutoCommit:         new(true),
			AutoIndexPersistInterval: telem.Hour,
		}))
		MustSucceed2(w.WriteUnless(telem.NewSeriesSecondsTSV(10, 11, 12), nil))
		MustSucceed(w.Commit(ctx))
		Expect(w.Persist()).To(Succeed())
		Expect(stored().Unmarshal[telem.TimeStamp]()).To(Equal(
			[]telem.TimeStamp{
				10 * telem.SecondTS,
				11 * telem.SecondTS,
				12 * telem.SecondTS,
			},
		))
		Expect(w.Close()).To(Succeed())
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
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			open := func() *unary.DB {
				GinkgoHelper()
				return MustSucceed(unary.Open(ctx, unary.Config{
					FS:              mem,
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
			w := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
				Start:                    10 * telem.SecondTS,
				EnableAutoCommit:         new(true),
				AutoIndexPersistInterval: telem.Hour,
			}))
			MustSucceed2(w.WriteUnless(telem.NewSeriesSecondsTSV(10, 11, 12), nil))
			MustSucceed(w.Commit(ctx))
			Expect(stored()).To(BeZero())
			Expect(db.Persist()).To(Succeed())
			Expect(stored()).To(Equal(int64(3)))
			Expect(w.Close()).To(Succeed())
			Expect(db.Close()).To(Succeed())
		},
	)
})

var _ = Describe("Writer Wrote", func() {
	open := func(ctx SpecContext, unstored bool) (*unary.DB, *unary.Writer) {
		GinkgoHelper()
		db := DeferClose(MustSucceed(unary.Open(ctx, unary.Config{
			FS: fs.NewMem(),
			Channel: channel.Channel{
				Key:      GenerateChannelKey(),
				DataType: telem.TimestampT,
				IsIndex:  true,
			},
			Instrumentation: PanicLogger(),
		})))
		return db, DeferClose(MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{
			Start:    10 * telem.SecondTS,
			Unstored: new(unstored),
		})))
	}
	DescribeTable(
		"Should report a write once the writer wrote a series",
		func(ctx SpecContext, unstored bool) {
			db, w := open(ctx, unstored)
			Expect(w.Wrote()).To(BeFalse())
			MustSucceed2(w.WriteAtUnless(
				telem.NewSeriesSecondsTSV(10),
				MustSucceed(db.NewAlignment()),
				0,
				nil,
			))
			Expect(w.Wrote()).To(BeTrue())
		},
		Entry("on a stored writer", false),
		Entry("on an unstored writer", true),
	)
	It("Should not report a write that skip refused", func(ctx SpecContext) {
		_, w := open(ctx, false)
		_, skipped := MustSucceed2(w.WriteUnless(
			telem.NewSeriesSecondsTSV(10),
			func(channel.Key) bool { return true },
		))
		Expect(skipped).To(BeTrue())
		Expect(w.Wrote()).To(BeFalse())
	})
})
