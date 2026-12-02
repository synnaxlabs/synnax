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
	"math"
	"syscall"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Channel", Ordered, func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, Ordered, func() {
			var (
				db *cesium.DB
				fs fs.FS
			)
			BeforeAll(func(ctx SpecContext) {
				ShouldNotLeakGoroutines()
				fs = openFS()
				db = mustOpenDBOnFS(ctx, fs)
			})

			Describe("Create", func() {
				DescribeTable(
					"Validation",
					func(ctx SpecContext, substring string, channels ...cesium.Channel) {
						Expect(
							db.CreateChannel(ctx, channels...),
						).To(MatchError(ContainSubstring(substring)))
					},
					Entry("ChannelKey has no datatype",
						"data_type: required",
						cesium.Channel{Name: "cat", Key: 9990, IsIndex: true},
						cesium.Channel{Name: "dog", Key: 9991, Index: 9990},
					),
					Entry(
						"ChannelKey key already exists",
						"channel <9992>: cannot create the channel because it already exists",
						cesium.Channel{
							Name:     "Bob",
							Key:      9992,
							DataType: telem.TimestampT,
							IsIndex:  true,
						},
						cesium.Channel{
							Key:      9992,
							Name:     "Isaac",
							DataType: telem.TimestampT,
							IsIndex:  true,
						},
					),
					Entry(
						"ChannelKey IsIndex - Non Int64 Series Variant",
						"data_type: index channel must be of type timestamp",
						cesium.Channel{
							Name:     "Richard",
							Key:      9993,
							IsIndex:  true,
							DataType: telem.Float32T,
						},
					),
					Entry(
						"ChannelKey IsIndex - LocalIndex non-zero",
						"index: index channel cannot be indexed by another channel",
						cesium.Channel{
							Name:     "Feynman",
							Key:      9995,
							IsIndex:  true,
							DataType: telem.TimestampT,
						},
						cesium.Channel{
							Name:     "Cavendish",
							Key:      9996,
							IsIndex:  true,
							Index:    9995,
							DataType: telem.TimestampT,
						},
					),
					Entry(
						"ChannelKey has index - LocalIndex does not exist",
						"index: channel <9994>: does not exist",
						cesium.Channel{
							Name:     "Laplatz",
							Key:      9997,
							Index:    9994,
							DataType: telem.Float64T,
						},
					),
					Entry(
						"ChannelKey has no index",
						"index: non-indexed channel must have an index",
						cesium.Channel{
							Name:     "Steinbeck",
							Key:      9998,
							DataType: telem.Float32T,
						},
					),
					Entry(
						"ChannelKey has index - provided index key is not an indexed channel",
						"index: channel <9981>: not an index",
						cesium.Channel{
							Name:     "Hemingway",
							Key:      9980,
							DataType: telem.TimestampT,
							IsIndex:  true,
						},
						cesium.Channel{
							Name:     "Sarah",
							Key:      9981,
							DataType: telem.Float64T,
							Index:    9980,
						},
						cesium.Channel{
							Name:     "Kathy",
							Key:      9982,
							Index:    9981,
							DataType: telem.Float32T,
						},
					),
				)
				Describe("DB Closed", func() {
					It("Should not allow creating a channel", func(ctx SpecContext) {
						sub := MustSucceed(fs.Sub("closed-fs"))
						key := cesium.ChannelKey(1)
						subDB := openDBOnFS(ctx, sub)
						Expect(subDB.Close()).To(Succeed())
						Expect(subDB.CreateChannel(
							ctx,
							cesium.Channel{
								Key:      key,
								DataType: telem.TimestampT,
								IsIndex:  true,
							},
						)).To(MatchError(cesium.ErrDBClosed))

						Expect(fs.Remove("closed-fs")).To(Succeed())
					})
					It("Should not allow retrieving channels", func(ctx SpecContext) {
						sub := MustSucceed(fs.Sub("closed-fs"))
						key := cesium.ChannelKey(1)
						subDB := openDBOnFS(ctx, sub)
						Expect(subDB.CreateChannel(ctx, cesium.Channel{
							Key:      key,
							Name:     "Lebron",
							IsIndex:  true,
							DataType: telem.TimestampT,
						})).To(Succeed())
						Expect(subDB.Close()).To(Succeed())

						Expect(subDB.RetrieveChannel(ctx, key)).Error().
							To(MatchError(cesium.ErrDBClosed))
						Expect(subDB.RetrieveChannels(ctx, key)).
							Error().To(MatchError(cesium.ErrDBClosed))
						Expect(fs.Remove("closed-fs")).To(Succeed())
					})
				})
			})

			Describe("Retrieve", func() {
				var k1, k2, k3 cesium.ChannelKey
				BeforeEach(func(ctx SpecContext) {
					k1, k2, k3 = GenerateChannelKey(), GenerateChannelKey(), GenerateChannelKey()
					Expect(db.CreateChannel(ctx, []cesium.Channel{
						{
							Name:     "Christian",
							Key:      k1,
							DataType: telem.TimestampT,
							IsIndex:  true,
						},
						{Name: "Ben", Key: k2, DataType: telem.Uint32T, Index: k1},
						{Name: "Bohmer", Key: k3, DataType: telem.Int8T, Index: k1},
					}...)).To(Succeed())
				})
				It("Should retrieve multiple channels", func(ctx SpecContext) {
					chs := MustSucceed(db.RetrieveChannels(ctx, k1, k2, k3))
					Expect(chs).To(HaveLen(3))
					Expect(chs[0].Key).To(Equal(k1))
					Expect(chs[1].Key).To(Equal(k2))
					Expect(chs[2].Key).To(Equal(k3))
				})
				It("Should fail if one retrieval fails", func(ctx SpecContext) {
					chs, err := db.RetrieveChannels(ctx, k1, k2, math.MaxUint32)
					Expect(chs).To(BeEmpty())
					Expect(err).To(MatchError(cesium.ErrChannelNotFound))
				})
			})

			Describe("Variable Channel Lifecycle", func() {
				It(
					"Should create and retrieve a variable channel",
					func(ctx SpecContext) {
						var (
							idx  = GenerateChannelKey()
							data = GenerateChannelKey()
						)
						Expect(db.CreateChannel(
							ctx,
							cesium.Channel{
								Key:      idx,
								Name:     "var-lc-idx",
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
							cesium.Channel{
								Key:      data,
								Name:     "var-lc-str",
								Index:    idx,
								DataType: telem.StringT,
							},
						)).To(Succeed())
						ch := MustSucceed(db.RetrieveChannel(ctx, data))
						Expect(ch.DataType).To(Equal(telem.StringT))
						Expect(ch.Name).To(Equal("var-lc-str"))
					},
				)
				It("Should delete a variable channel", func(ctx SpecContext) {
					var (
						idx  = GenerateChannelKey()
						data = GenerateChannelKey()
					)
					Expect(db.CreateChannel(
						ctx,
						cesium.Channel{
							Key:      idx,
							Name:     "var-del-idx",
							IsIndex:  true,
							DataType: telem.TimestampT,
						},
						cesium.Channel{
							Key:      data,
							Name:     "var-del-str",
							Index:    idx,
							DataType: telem.StringT,
						},
					)).To(Succeed())
					Expect(db.DeleteChannel(data)).To(Succeed())
					Expect(
						db.RetrieveChannel(ctx, data),
					).Error().
						To(MatchError(cesium.ErrChannelNotFound))
				})
			})
		})
	}
})

var _ = Describe("Channel after a crash", func() {
	index := cesium.Channel{
		Key:      1,
		Name:     "time",
		IsIndex:  true,
		DataType: telem.TimestampT,
	}
	DescribeTable(
		"Should keep each channel that CreateChannel created",
		func(ctx SpecContext, crash fault.CrashConfig) {
			disk := MustSucceed(fault.New(fault.Config{}))
			db := mustOpenDBOnFS(ctx, disk)
			Expect(db.CreateChannel(
				ctx,
				index,
				cesium.Channel{
					Key:      2,
					Name:     "data",
					Index:    1,
					DataType: telem.Float32T,
				},
				virtualChannel(3, "virtual"),
			)).To(Succeed())
			created := MustSucceed(db.RetrieveChannels(ctx, 1, 2, 3))
			recovered := mustOpenDBOnFS(ctx, MustSucceed(disk.Crash(crash)))
			Expect(recovered.RetrieveChannels(ctx, 1, 2, 3)).To(Equal(created))
		},
		Entry(
			"when the crash keeps no change that is not durable",
			fault.CrashConfig{},
		),
		Entry(
			"when the crash keeps each directory entry but no data that is not durable",
			fault.CrashConfig{EntrySurvivalRate: 1},
		),
	)
	It("Should keep the channels created before one that fails", func(ctx SpecContext) {
		disk := MustSucceed(fault.New(fault.Config{}))
		db := mustOpenDBOnFS(ctx, disk)
		Expect(db.CreateChannel(ctx, index, index)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("already exists")),
		))
		created := MustSucceed(db.RetrieveChannel(ctx, 1))
		recovered := mustOpenDBOnFS(ctx, MustSucceed(disk.Crash(fault.CrashConfig{})))
		Expect(recovered.RetrieveChannel(ctx, 1)).To(Equal(created))
	})
	// virtualChannels returns n virtual channels with the keys 1 to n.
	virtualChannels := func(n int) []cesium.Channel {
		channels := make([]cesium.Channel, n)
		for i := range channels {
			channels[i] = virtualChannel(cesium.ChannelKey(i+1), "virtual")
		}
		return channels
	}
	It("Should keep each channel of a create of many channels", func(ctx SpecContext) {
		disk := MustSucceed(fault.New(fault.Config{}))
		db := mustOpenDBOnFS(ctx, disk)
		channels := virtualChannels(300)
		Expect(db.CreateChannel(ctx, channels...)).To(Succeed())
		keys := lo.Map(channels, func(c cesium.Channel, _ int) cesium.ChannelKey {
			return c.Key
		})
		created := MustSucceed(db.RetrieveChannels(ctx, keys...))
		recovered := mustOpenDBOnFS(ctx, MustSucceed(disk.Crash(fault.CrashConfig{})))
		Expect(recovered.RetrieveChannels(ctx, keys...)).To(Equal(created))
	})
	It(
		"Should keep only the channels before the first whose write fails",
		func(ctx SpecContext) {
			disk := MustSucceed(fault.New(fault.Config{SyncErrorAt: 21}))
			db := mustOpenDBOnFS(ctx, disk)
			channels := virtualChannels(20)
			Expect(db.CreateChannel(ctx, channels...)).To(MatchError(syscall.EIO))
			var created []cesium.Channel
			for _, c := range channels {
				if ch, err := db.RetrieveChannel(ctx, c.Key); err == nil {
					created = append(created, ch)
				}
			}
			Expect(len(created)).To(BeNumerically("<", len(channels)))
			recovered := mustOpenDBOnFS(
				ctx,
				MustSucceed(disk.Crash(fault.CrashConfig{})),
			)
			for i, c := range channels {
				if i < len(created) {
					Expect(created[i].Key).To(Equal(c.Key))
					Expect(recovered.RetrieveChannel(ctx, c.Key)).To(Equal(created[i]))
					continue
				}
				Expect(recovered.RetrieveChannel(ctx, c.Key)).Error().
					To(MatchError(cesium.ErrChannelNotFound))
			}
		},
	)
})
