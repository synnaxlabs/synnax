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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/resource"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/internal/unary"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("DB Metadata Operations", func() {
	for fsName, openFS := range FileSystems {
		var (
			fs         xfs.FS
			indexDBfs  xfs.FS
			indexDBKey channel.Key
			indexDB    *unary.DB
			dataDBfs   xfs.FS
			dataDBKey  channel.Key
			dataDB     *unary.DB
		)
		Context("FS: "+fsName, func() {
			BeforeEach(func(ctx SpecContext) {
				fs = openFS()
				indexDBKey = GenerateChannelKey()
				indexDBfs = MustSucceed(fs.Sub("index"))
				indexDB = MustOpen(unary.Open(ctx, unary.Config{
					FS: indexDBfs,
					Channel: channel.Channel{
						Key:      indexDBKey,
						DataType: telem.TimestampT,
						IsIndex:  true,
					},
				}))
				dataDBKey = GenerateChannelKey()
				dataDBfs = MustSucceed(fs.Sub("data"))
				dataDB = MustOpen(unary.Open(ctx, unary.Config{
					FS: dataDBfs,
					Channel: channel.Channel{
						Key:      dataDBKey,
						DataType: telem.Int64T,
						IsIndex:  false,
						Index:    indexDBKey,
					},
				}))
			})

			Describe("Size", func() {
				It("Should return zero for an empty database", func() {
					Expect(indexDB.Size()).To(Equal(telem.Size(0)))
					Expect(dataDB.Size()).To(Equal(telem.Size(0)))
				})

				It(
					"Should return the correct size after writing data",
					func(ctx SpecContext) {
						w := MustSucceed(indexDB.OpenWriter(ctx, unary.WriterConfig{
							Start: 10 * telem.SecondTS,
						}))
						MustSucceed2(
							w.WriteUnless(
								ctx,
								telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14),
								nil,
							),
						)
						MustSucceed(w.Commit(ctx))
						Expect(w.Close(ctx)).To(Succeed())

						expectedSize := telem.Size(5 * telem.TimestampT.Density())
						Expect(indexDB.Size()).To(Equal(expectedSize))
					},
				)

				It(
					"Should accumulate size across multiple writes",
					func(ctx SpecContext) {
						w := MustSucceed(indexDB.OpenWriter(ctx, unary.WriterConfig{
							Start: 10 * telem.SecondTS,
						}))
						MustSucceed2(
							w.WriteUnless(
								ctx,
								telem.NewSeriesSecondsTSV(10, 11, 12),
								nil,
							),
						)
						MustSucceed(w.Commit(ctx))
						MustSucceed2(
							w.WriteUnless(ctx, telem.NewSeriesSecondsTSV(13, 14), nil),
						)
						MustSucceed(w.Commit(ctx))
						Expect(w.Close(ctx)).To(Succeed())

						expectedSize := telem.Size(5 * telem.TimestampT.Density())
						Expect(indexDB.Size()).To(Equal(expectedSize))
					},
				)
			})
		})
	}

	Describe("Open", func() {
		It("Should refuse to open a virtual channel", func(ctx SpecContext) {
			key := GenerateChannelKey()
			Expect(unary.Open(ctx, unary.Config{
				FS: xfs.NewMem(),
				Channel: channel.Channel{
					Key:      key,
					DataType: telem.Int64T,
					Virtual:  true,
				},
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("channel: must not be virtual")),
			))
		})
		It("Should report a data file that does not exist once, and write", func(
			ctx SpecContext,
		) {
			fs := xfs.NewMem()
			ch := channel.Channel{
				Key:      GenerateChannelKey(),
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			var errs []error
			// Each write fills a data file of its own.
			open := func() *unary.DB {
				GinkgoHelper()
				return MustSucceed(unary.Open(ctx, unary.Config{
					FS:           fs,
					Channel:      ch,
					FileSize:     telem.Byte,
					ErrorHandler: func(err error) { errs = append(errs, err) },
				}))
			}
			write := func(db *unary.DB, s telem.TimeStamp) {
				GinkgoHelper()
				Expect(unary.Write(
					ctx,
					db,
					s*telem.SecondTS,
					telem.NewSeriesSecondsTSV(s),
				)).To(Succeed())
			}
			db := open()
			for _, s := range []telem.TimeStamp{10, 20, 30} {
				write(db, s)
			}
			Expect(db.Close()).To(Succeed())
			Expect(fs.Remove("2.domain")).To(Succeed())

			db = DeferClose(open())
			write(db, 15)
			write(db, 25)
			Expect(errs).To(ConsistOf(SatisfyAll(
				Satisfy(func(err error) bool {
					return errors.Is(err, domain.ErrFileMissing)
				}),
				MatchError(ContainSubstring("data file 2.domain does not exist")),
			)))
		})
	})

	Describe("Close", func() {
		var (
			cfg unary.Config
			db  *unary.DB
		)
		BeforeEach(func(ctx SpecContext) {
			cfg = unary.Config{
				FS: MustSucceed(xfs.NewMem().Sub("db")),
				Channel: channel.Channel{
					Key:      GenerateChannelKey(),
					DataType: telem.TimestampT,
					IsIndex:  true,
				},
			}
			db = MustSucceed(unary.Open(ctx, cfg))
		})

		It(
			"Should return an error when methods are called on a closed DB",
			func(ctx SpecContext) {
				Expect(db.Close()).To(Succeed())
				Expect(
					deleteRange(ctx, db, telem.TimeRange{}),
				).To(MatchError(unary.ErrDBClosed))
				Expect(db.GarbageCollect(ctx)).To(MatchError(unary.ErrDBClosed))
				Expect(
					hasDataFor(ctx,
						db, telem.TimeRangeMax),
				).Error().
					To(MatchError(unary.ErrDBClosed))
				Expect(
					db.OpenWriter(ctx, unary.WriterConfig{}),
				).Error().
					To(MatchError(unary.ErrDBClosed))
				Expect(
					db.OpenIterator(unary.IteratorConfig{}),
				).Error().
					To(MatchError(unary.ErrDBClosed))
			},
		)

		It(
			"Should return an error and stay open when a writer is open",
			func(ctx SpecContext) {
				w := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{}))
				Expect(db.Close()).To(MatchError(resource.ErrOpen))
				i := MustSucceed(db.OpenIterator(unary.IteratorConfig{}))
				Expect(i.Close()).To(Succeed())
				Expect(w.Close(ctx)).To(Succeed())
				Expect(db.Close()).To(Succeed())
			},
		)

		It("Should return nil when the DB is already closed", func() {
			Expect(db.Close()).To(Succeed())
			Expect(db.Close()).To(Succeed())
		})

		It("Should persist the data of the DB", func(ctx SpecContext) {
			Expect(
				unary.Write(ctx, db, 10*telem.SecondTS, telem.NewSeriesSecondsTSV(10)),
			).To(Succeed())
			Expect(db.Close()).To(Succeed())
			db = MustOpen(unary.Open(ctx, cfg))
			Expect(hasDataFor(ctx, db, telem.TimeRangeMax)).To(BeTrue())
		})
	})

	Describe("Retain", func() {
		var db *unary.DB
		BeforeEach(func(ctx SpecContext) {
			db = MustSucceed(unary.Open(ctx, unary.Config{
				FS: xfs.NewMem(),
				Channel: channel.Channel{
					Key:      GenerateChannelKey(),
					DataType: telem.TimestampT,
					IsIndex:  true,
				},
			}))
		})

		It("Should keep the DB open until the release", func() {
			release := MustSucceed(db.Retain())
			Expect(db.Close()).To(MatchError(resource.ErrOpen))
			release()
			Expect(db.Close()).To(Succeed())
		})

		It("Should return ErrDBClosed if the DB is closed", func() {
			Expect(db.Close()).To(Succeed())
			Expect(db.Retain()).Error().To(MatchError(unary.ErrDBClosed))
		})
	})

	Describe("Holds and Drop", func() {
		var db *unary.DB
		BeforeEach(func(ctx SpecContext) {
			db = MustSucceed(unary.Open(ctx, unary.Config{
				FS: xfs.NewMem(),
				Channel: channel.Channel{
					Key:      GenerateChannelKey(),
					DataType: telem.TimestampT,
					IsIndex:  true,
				},
			}))
		})

		It("Should count writers and iterators, not retains", func(ctx SpecContext) {
			release := MustSucceed(db.Retain())
			Expect(db.Holds()).To(BeZero())
			w := MustSucceed(db.OpenWriter(ctx, unary.WriterConfig{}))
			i := MustSucceed(db.OpenIterator(unary.IteratorConfig{}))
			Expect(db.Holds()).To(BeEquivalentTo(2))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(i.Close()).To(Succeed())
			release()
			Expect(db.Holds()).To(BeZero())
			Expect(db.Close()).To(Succeed())
		})

		It(
			"Should refuse new writers and iterators after Drop, and free at the last "+
				"close",
			func(ctx SpecContext) {
				i := MustSucceed(db.OpenIterator(unary.IteratorConfig{}))
				freed := false
				db.Drop(func() { freed = true })
				Expect(db.OpenWriter(ctx, unary.WriterConfig{})).Error().
					To(MatchError(unary.ErrDBClosed))
				Expect(db.OpenIterator(unary.IteratorConfig{})).Error().
					To(MatchError(unary.ErrDBClosed))
				Expect(freed).To(BeFalse())
				Expect(i.Close()).To(Succeed())
				Expect(freed).To(BeTrue())
			},
		)
	})
})
