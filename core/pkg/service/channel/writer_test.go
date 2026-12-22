// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	"context"
	"fmt"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	xfstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/validate"
)

func fixedLimit(limit int) channel.LimitChecker {
	return func(count types.Uint20) error {
		if count > types.Uint20(limit) {
			return errors.New("channel limit exceeded")
		}
		return nil
	}
}

var _ = Describe("Writer", func() {
	// The external non-virtual channel set is not observable, so these specs exercise
	// it through the channel limit: only external non-virtual channels count toward it.
	Describe("External Channel Limit", Ordered, func() {
		var (
			db       *gorp.DB
			limitSvc *channel.Service
		)
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			dist := testutil.NewNode(ctx)
			db = dist.DB
			limitSvc = openService(ctx, dist, channel.ServiceConfig{
				Limit: fixedLimit(2),
			})
		})
		It(
			"Should not count virtual or built-in channels toward the limit",
			func(ctx SpecContext) {
				for range 5 {
					virtual := channel.Channel{
						Name:        UniqueChannelName(),
						DataType:    telem.Float64T,
						Virtual:     true,
						Leaseholder: node.KeyFree,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return limitSvc.NewWriter(tx).Create(ctx, &virtual)
					})).To(Succeed())
					builtin := channel.Channel{
						Name:        UniqueChannelName(),
						DataType:    telem.TimestampT,
						IsIndex:     true,
						Leaseholder: 1,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return limitSvc.NewWriter(tx).Declare(ctx, &builtin)
					})).To(Succeed())
				}
			},
		)
		It(
			"Should reject external non-virtual channels past the limit",
			func(ctx SpecContext) {
				for range 2 {
					ch := channel.Channel{
						Name:        UniqueChannelName(),
						DataType:    telem.TimestampT,
						IsIndex:     true,
						Leaseholder: 1,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return limitSvc.NewWriter(tx).Create(ctx, &ch)
					})).To(Succeed())
				}
				third := channel.Channel{
					Name:        UniqueChannelName(),
					DataType:    telem.TimestampT,
					IsIndex:     true,
					Leaseholder: 1,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return limitSvc.NewWriter(tx).Create(ctx, &third)
				})).
					Error().To(MatchError(ContainSubstring("channel limit exceeded")))
			},
		)
		Describe("Rolled back transaction", func() {
			var (
				oneSvc   *channel.Service
				oneDB    *gorp.DB
				newIndex = func() channel.Channel {
					return channel.Channel{
						Name:     UniqueChannelName(),
						DataType: telem.TimestampT,
						IsIndex:  true,
					}
				}
				create = func(ctx SpecContext, ch *channel.Channel) error {
					return oneDB.WithTx(ctx, func(tx gorp.Tx) error {
						return oneSvc.NewWriter(tx).Create(ctx, ch)
					})
				}
				// rollBack runs work in a transaction that end then rolls back.
				rollBack = func(
					ctx SpecContext,
					end func(gorp.Tx) error,
					work func(channel.Writer) error,
				) {
					GinkgoHelper()
					Expect(oneDB.WithTx(ctx, func(tx gorp.Tx) error {
						if err := work(oneSvc.NewWriter(tx)); err != nil {
							return err
						}
						return end(tx)
					})).To(MatchError(errRollback))
				}
				deleteChannel = func(
					ctx SpecContext,
					w channel.Writer,
					ch channel.Channel,
				) error {
					return w.Delete(ctx, ch.Key(), false)
				}
				adopt = func(
					ctx SpecContext,
					w channel.Writer,
					ch channel.Channel,
				) error {
					GinkgoHelper()
					builtin := channel.Channel{
						Name:     ch.Name,
						DataType: ch.DataType,
						IsIndex:  true,
					}
					if err := w.Declare(ctx, &builtin); err != nil {
						return err
					}
					Expect(builtin.Key()).To(Equal(ch.Key()))
					return nil
				}
			)
			BeforeEach(func(ctx SpecContext) {
				one := testutil.NewNode(ctx)
				oneDB = one.DB
				oneSvc = openService(
					ctx,
					one,
					channel.ServiceConfig{Limit: fixedLimit(1)},
				)
			})
			DescribeTable(
				"Should not count a create that rolls back",
				func(ctx SpecContext, end func(gorp.Tx) error) {
					ch := newIndex()
					rollBack(ctx, end, func(w channel.Writer) error {
						return w.Create(ctx, &ch)
					})
					next := newIndex()
					Expect(create(ctx, &next)).To(Succeed())
				},
				Entry("when the transaction returns an error", bodyFails),
				Entry("when a later hook fails the commit", laterHookFails),
			)
			DescribeTable(
				"Should keep counting a channel when a write that removes it from the "+
					"count rolls back",
				func(
					ctx SpecContext,
					remove func(SpecContext, channel.Writer, channel.Channel) error,
					end func(gorp.Tx) error,
				) {
					ch := newIndex()
					Expect(create(ctx, &ch)).To(Succeed())
					rollBack(ctx, end, func(w channel.Writer) error {
						return remove(ctx, w, ch)
					})
					next := newIndex()
					Expect(create(ctx, &next)).
						To(MatchError(ContainSubstring("channel limit exceeded")))
				},
				Entry(
					"a delete whose transaction returns an error",
					deleteChannel,
					bodyFails,
				),
				Entry(
					"a delete whose commit a later hook fails",
					deleteChannel,
					laterHookFails,
				),
				Entry(
					"an adoption as a built-in whose transaction returns an error",
					adopt,
					bodyFails,
				),
				Entry(
					"an adoption as a built-in whose commit a later hook fails",
					adopt,
					laterHookFails,
				),
			)
			It(
				"Should count a create before a transaction that opens after its "+
					"commit checks the limit",
				func(ctx SpecContext) {
					var next error
					Expect(oneDB.WithTx(ctx, func(tx gorp.Tx) error {
						// The hook runs after the commit releases the write lock and
						// before the hooks that the create registers.
						gorp.AfterEnd(tx, func(bool) {
							after := oneDB.OpenTx()
							defer func() { Expect(after.Close()).To(Succeed()) }()
							ch := newIndex()
							next = oneSvc.NewWriter(after).Create(ctx, &ch)
						})
						ch := newIndex()
						return oneSvc.NewWriter(tx).Create(ctx, &ch)
					})).To(Succeed())
					Expect(next).
						To(MatchError(ContainSubstring("channel limit exceeded")))
				},
			)
		})
	})

	// Name validation is enforced internally on the create/rename path, so these specs
	// exercise it through svc.Create rather than calling the unexported validator
	// directly.
	Describe("Name Validation", func() {
		DescribeTable("Should accept valid names", func(ctx SpecContext, name string) {
			ch := channel.Channel{Name: name, DataType: telem.Float64T, Virtual: true}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
		},
			Entry("only letters", "name_valid_temperature"),
			Entry("mixed case", "name_valid_Pressure"),
			Entry("with digits", "name_valid_sensor1"),
			Entry("with underscores", "name_valid_sensor_temp"),
			Entry("letters, digits, and underscores", "name_valid_temp123_sensor"),
		)
		DescribeTable(
			"Should reject invalid names",
			func(ctx SpecContext, name, msg string) {
				ch := channel.Channel{
					Name:     name,
					DataType: telem.Float64T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &ch)
				})).
					To(MatchError(ContainSubstring(msg)))
			},
			Entry("empty name", "", "name: required"),
			Entry("name starting with a digit", "1sensor", "cannot start with a digit"),
			Entry("name with spaces", "my channel", "contains invalid characters"),
			Entry(
				"name with special characters",
				"sensor!",
				"contains invalid characters",
			),
		)
	})

	Describe("Create", Ordered, func() {
		var (
			dist testutil.Node
			db   *gorp.DB
			svc  *channel.Service
		)
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			dist = testutil.NewNode(ctx)
			db = dist.DB
			svc = openService(ctx, dist)
		})
		Context("Single channel", func() {
			var ch channel.Channel
			JustBeforeEach(func(ctx SpecContext) {
				ch.IsIndex = true
				ch.Name = UniqueChannelName()
				ch.DataType = telem.TimestampT
				ch.Leaseholder = 1
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &ch)
				})).To(Succeed())
			})
			Context("error cases", func() {
				It(
					"Should return an error if the name is invalid",
					func(ctx SpecContext) {
						ch.Name = "invalid name"
						Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
							return svc.NewWriter(tx).Create(ctx, &ch)
						})).
							To(MatchError(ContainSubstring("contains invalid characters")))
					},
				)
				It(
					"Should return an error if the name is a duplicate",
					func(ctx SpecContext) {
						ch2 := channel.Channel{
							Name:        ch.Name,
							DataType:    telem.Float64T,
							Leaseholder: 1,
						}
						Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
							return svc.NewWriter(tx).Create(ctx, &ch2)
						})).
							To(MatchError(ContainSubstring(fmt.Sprintf(
								"a channel named '%s' already exists at the top level",
								ch.Name,
							))))
					},
				)
			})
		})
		Context("Multiple channels", func() {
			It("Should create multiple channels without error", func(ctx SpecContext) {
				chs := []channel.Channel{
					{
						Name:        UniqueChannelName(),
						DataType:    telem.TimestampT,
						Leaseholder: 1,
						IsIndex:     true,
					},
					{
						Name:        UniqueChannelName(),
						DataType:    telem.TimestampT,
						Leaseholder: 1,
						IsIndex:     true,
					},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).CreateMany(ctx, &chs)
				})).To(Succeed())
				Expect(chs[0].Key().Lease()).To(Equal(node.Key(1)))
				Expect(chs[0].Key().LocalKey()).ToNot(BeZero())
				Expect(chs[1].Key().Lease()).To(Equal(node.Key(1)))
				Expect(chs[1].Key().LocalKey()).ToNot(BeZero())
				Expect(chs[0].Key()).ToNot(Equal(chs[1].Key()))
			})
			It(
				"Should return an error if the names are duplicates",
				func(ctx SpecContext) {
					ch1 := channel.Channel{
						Name:        UniqueChannelName(),
						DataType:    telem.Float64T,
						Leaseholder: 1,
						Virtual:     true,
					}
					ch2 := channel.Channel{
						Name:        ch1.Name,
						DataType:    telem.Float64T,
						Leaseholder: 1,
						Virtual:     true,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).
							CreateMany(ctx, &[]channel.Channel{ch1, ch2})
					})).
						To(MatchError(ContainSubstring(fmt.Sprintf("duplicate channel name '%s' in request", ch1.Name))))
				},
			)
			DescribeTable(
				"Should fail at the position of the channel at fault",
				func(ctx SpecContext, name string, path []string) {
					chs := []channel.Channel{
						{
							Name:     UniqueChannelName(),
							DataType: telem.Float64T,
							Virtual:  true,
						},
						{Name: name, DataType: telem.Float64T, Virtual: true},
					}
					err := db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).CreateMany(ctx, &chs)
					})
					pathErr := MustBeOk(errors.AsType[validate.PathError](err))
					Expect(pathErr.Path).To(Equal(path))
				},
				Entry("a name that is not valid", "bad name", []string{"1", "name"}),
				Entry("no name", "", []string{"1", "name"}),
			)
			It(
				"Should fail a create of one channel at position 0",
				func(ctx SpecContext) {
					ch := channel.Channel{
						Name:     "bad name",
						DataType: telem.Float64T,
						Virtual:  true,
					}
					err := db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).Create(ctx, &ch)
					})
					Expect(MustBeOk(errors.AsType[validate.PathError](err)).Path).
						To(Equal([]string{"0", "name"}))
				},
			)
		})
		Context("Creating if name doesn't exist", func() {
			var ch channel.Channel
			BeforeEach(func() {
				ch.IsIndex = true
				ch.Name = UniqueChannelName()
				ch.DataType = telem.TimestampT
				ch.Leaseholder = 1
			})
			It("Should create the channel without error", func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).
						Create(ctx, &ch, channel.RetrieveIfNameExists())
				})).To(Succeed())
				Expect(ch.Key().Lease()).To(Equal(node.Key(1)))
				Expect(ch.Key().LocalKey()).ToNot(BeZero())
			})
			It(
				"Should not create the channel if it already exists by name",
				func(ctx SpecContext) {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).Create(ctx, &ch)
					})).To(Succeed())
					k := ch.Key()
					ch.Leaseholder = 0
					ch.LocalKey = 0
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).
							Create(ctx, &ch, channel.RetrieveIfNameExists())
					})).To(Succeed())
					Expect(ch.Key()).To(Equal(k))
					Expect(ch.Key().Lease()).To(Equal(node.Key(1)))
				},
			)
			It(
				"Should not create a free channel if it already exists by name",
				func(ctx SpecContext) {
					ch.Name = "SG0002"
					ch.Virtual = true
					ch.Leaseholder = node.KeyFree
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).
							Create(ctx, &ch, channel.RetrieveIfNameExists())
					})).To(Succeed())
					Expect(ch.Key().Lease()).To(Equal(node.KeyFree))
					k := ch.Key()
					ch.LocalKey = 0
					ch.Leaseholder = 0
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).
							Create(ctx, &ch, channel.RetrieveIfNameExists())
					})).To(Succeed())
					Expect(ch.Key()).To(Equal(k))
					Expect(ch.Key().Lease()).To(Equal(node.KeyFree))
				},
			)
		})
		Context("Free channel with a free index", func() {
			It(
				"Should automatically create an index channel for free channels",
				func(ctx SpecContext) {
					calcCh := channel.Channel{
						Name:        "calculated_temp",
						DataType:    telem.Float64T,
						Leaseholder: node.KeyFree,
						Virtual:     true,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).
							Create(ctx, &calcCh, channel.FreeIndex())
					})).To(Succeed())

					Expect(calcCh.Leaseholder).To(Equal(node.KeyFree))
					Expect(calcCh.Virtual).To(BeTrue())
					Expect(calcCh.LocalIndex).ToNot(BeZero())

					indexName := "calculated_temp_time"
					var indexChannels []channel.Channel
					Expect(svc.NewRetrieve().
						Where(channel.MatchNames(indexName)).
						Entries(&indexChannels).
						Exec(ctx, db)).To(Succeed())
					Expect(indexChannels).To(HaveLen(1))

					indexCh := indexChannels[0]
					Expect(indexCh.IsIndex).To(BeTrue())
					Expect(indexCh.DataType).To(Equal(telem.TimestampT))
					Expect(indexCh.Virtual).To(BeTrue())
					Expect(indexCh.Leaseholder).To(Equal(node.KeyFree))
					Expect(indexCh.LocalKey).To(Equal(calcCh.LocalIndex))
				},
			)

			It(
				"Should reject shared concurrency on a persisted channel",
				func(ctx SpecContext) {
					ch := channel.Channel{
						Name:        "persisted_shared",
						DataType:    telem.Float64T,
						Concurrency: control.ConcurrencyShared,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).Create(ctx, &ch)
					})).To(MatchError(ContainSubstring(
						"only virtual channels can have shared concurrency",
					)))
				},
			)

			It("Should refuse a stored video channel", func(ctx SpecContext) {
				ch := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.VideoT,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &ch)
				})).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("0.data_type")),
					MatchError(ContainSubstring("a video channel must be virtual")),
				))
			})

			It("Should create a virtual video channel", func(ctx SpecContext) {
				ch := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.VideoT,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &ch)
				})).To(Succeed())
				var stored channel.Channel
				Expect(svc.NewRetrieve().
					Where(channel.MatchKeys(ch.Key())).
					Entry(&stored).
					Exec(ctx, db)).To(Succeed())
				Expect(stored.DataType).To(Equal(telem.VideoT))
			})

			It("Should refuse a leased virtual channel that has an index", func(
				ctx SpecContext,
			) {
				idx := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.TimestampT,
					IsIndex:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &idx)
				})).To(Succeed())
				ch := channel.Channel{
					Name:       UniqueChannelName(),
					DataType:   telem.Float64T,
					Virtual:    true,
					LocalIndex: idx.LocalKey,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &ch)
				})).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						"index: virtual channel cannot be indexed",
					)),
				))
			})

			It("Should refuse a leased virtual channel that is an index", func(
				ctx SpecContext,
			) {
				ch := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.TimestampT,
					Virtual:  true,
					IsIndex:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &ch)
				})).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						"is_index: virtual channel cannot be an index",
					)),
				))
			})

			It("Should reject an unknown concurrency", func(ctx SpecContext) {
				ch := channel.Channel{
					Name:        "unknown_concurrency",
					DataType:    telem.Float64T,
					Virtual:     true,
					Concurrency: control.Concurrency(2),
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &ch)
				})).To(MatchError(validate.ErrValidation))
			})

			It(
				"Should retrieve existing free channel with its index",
				func(ctx SpecContext) {
					calcCh := channel.Channel{
						Name:        "calculated_retrieve_test",
						DataType:    telem.Float64T,
						Leaseholder: node.KeyFree,
						Virtual:     true,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).
							Create(ctx, &calcCh, channel.FreeIndex())
					})).To(Succeed())
					originalKey := calcCh.Key()
					originalIndexKey := calcCh.LocalIndex

					// Try to create again with RetrieveIfNameExists
					calcCh2 := channel.Channel{
						Name:        "calculated_retrieve_test",
						DataType:    telem.Float64T,
						Leaseholder: node.KeyFree,
						Virtual:     true,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).Create(
							ctx,
							&calcCh2,
							channel.RetrieveIfNameExists(),
							channel.FreeIndex(),
						)
					})).To(Succeed())

					// Should return existing channel with same index
					Expect(calcCh2.Key()).To(Equal(originalKey))
					Expect(calcCh2.LocalIndex).To(Equal(originalIndexKey))
				},
			)

			It(
				"Should handle batch create with calculated and regular channels",
				func(ctx SpecContext) {
					// Create index channels for regular channels first
					indexCh1 := channel.Channel{
						Name:        "regular1_idx",
						DataType:    telem.TimestampT,
						IsIndex:     true,
						Leaseholder: 1,
					}
					indexCh2 := channel.Channel{
						Name:        "regular2_idx",
						DataType:    telem.TimestampT,
						IsIndex:     true,
						Leaseholder: 1,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).
							Create(ctx, &indexCh1, channel.FreeIndex())
					})).To(Succeed())
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).
							Create(ctx, &indexCh2, channel.FreeIndex())
					})).To(Succeed())

					// Now create channels with proper indexes
					channels := []channel.Channel{
						{
							Name:        "regular1",
							DataType:    telem.Float64T,
							Leaseholder: 1,
							LocalIndex:  indexCh1.LocalKey,
						},
						{
							Name:        "calculated1",
							DataType:    telem.Float64T,
							Leaseholder: node.KeyFree,
							Virtual:     true,
						},
						{
							Name:        "regular2",
							DataType:    telem.Int32T,
							Leaseholder: 1,
							LocalIndex:  indexCh2.LocalKey,
						},
						{
							Name:        "calculated2",
							DataType:    telem.Float32T,
							Leaseholder: node.KeyFree,
							Virtual:     true,
						},
					}
					for i := range channels {
						Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
							return svc.NewWriter(tx).
								Create(ctx, &channels[i], channel.FreeIndex())
						})).To(Succeed())
					}

					// Check free channels have auto-created indexes
					Expect(channels[1].LocalIndex).ToNot(BeZero())
					Expect(channels[3].LocalIndex).ToNot(BeZero())

					// Check regular channels have the indexes we specified
					Expect(channels[0].LocalIndex).To(Equal(indexCh1.LocalKey))
					Expect(channels[2].LocalIndex).To(Equal(indexCh2.LocalKey))

					// Verify auto-created index channels exist for free channels
					var indexChannels []channel.Channel
					Expect(svc.NewRetrieve().
						Where(channel.MatchNames("calculated1_time", "calculated2_time")).
						Entries(&indexChannels).
						Exec(ctx, db)).To(Succeed())
					Expect(indexChannels).To(HaveLen(2))
				},
			)

			It(
				"Should reject a free channel whose auto-created index name collides with an existing channel",
				func(ctx SpecContext) {
					name := UniqueChannelName()
					taken := channel.Channel{
						Name:     name + "_time",
						DataType: telem.Float64T,
						Virtual:  true,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).
							Create(ctx, &taken, channel.FreeIndex())
					})).To(Succeed())
					calcCh := channel.Channel{
						Name:        name,
						DataType:    telem.Float64T,
						Leaseholder: node.KeyFree,
						Virtual:     true,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).
							Create(ctx, &calcCh, channel.FreeIndex())
					})).To(SatisfyAll(
						MatchError(validate.ErrValidation),
						WithTransform(func(err error) bool {
							return errors.Is(err, channel.ErrIndexTaken)
						}, BeTrue()),
						MatchError(
							ContainSubstring(
								"cannot serve as the index for a calculated channel",
							),
						),
					))
				},
			)

			It(
				"Should adopt an orphaned index when creating a free channel",
				func(ctx SpecContext) {
					name := UniqueChannelName()
					// A Core older than 0.61 left the index of a deleted calculated
					// channel behind.
					orphan := channel.Channel{
						Name:        name + "_time",
						DataType:    telem.TimestampT,
						IsIndex:     true,
						Virtual:     true,
						Leaseholder: node.KeyFree,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).
							Create(ctx, &orphan, channel.FreeIndex())
					})).To(Succeed())
					originalIndex := orphan.LocalKey
					recreated := channel.Channel{
						Name:        name,
						DataType:    telem.Float64T,
						Leaseholder: node.KeyFree,
						Virtual:     true,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).
							Create(ctx, &recreated, channel.FreeIndex())
					})).To(Succeed())
					Expect(recreated.LocalIndex).To(Equal(originalIndex))

					var indexChannels []channel.Channel
					Expect(svc.NewRetrieve().
						Where(channel.MatchNames(name+"_time")).
						Entries(&indexChannels).
						Exec(ctx, db)).To(Succeed())
					Expect(indexChannels).To(HaveLen(1))
				},
			)

			It(
				"Should reject adopting a non-index channel as a free channel's index",
				func(ctx SpecContext) {
					name := UniqueChannelName()
					taken := channel.Channel{
						Name:     name + "_time",
						DataType: telem.Float64T,
						Virtual:  true,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).
							Create(ctx, &taken, channel.FreeIndex())
					})).To(Succeed())
					calcCh := channel.Channel{
						Name:        name,
						DataType:    telem.Float64T,
						Leaseholder: node.KeyFree,
						Virtual:     true,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).Create(
							ctx,
							&calcCh,
							channel.RetrieveIfNameExists(),
							channel.FreeIndex(),
						)
					})).To(SatisfyAll(
						MatchError(validate.ErrValidation),
						WithTransform(func(err error) bool {
							return errors.Is(err, channel.ErrIndexTaken)
						}, BeTrue()),
						MatchError(
							ContainSubstring(
								"cannot serve as the index for a calculated channel",
							),
						),
					))
				},
			)

			It(
				"Should reject a batch containing a non-index channel that collides with an auto-created index name",
				func(ctx SpecContext) {
					name := UniqueChannelName()
					chs := []channel.Channel{
						{
							Name:        name,
							DataType:    telem.Float64T,
							Leaseholder: node.KeyFree,
							Virtual:     true,
						},
						{Name: name + "_time", DataType: telem.Float64T, Virtual: true},
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).
							CreateMany(ctx, &chs, channel.FreeIndex())
					})).To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(
							ContainSubstring(
								"cannot serve as the index for calculated channel",
							),
						),
					))
				},
			)

			It(
				"Should reject a batch containing a persisted index channel that collides with an auto-created index name",
				func(ctx SpecContext) {
					name := UniqueChannelName()
					chs := []channel.Channel{
						{
							Name:        name,
							DataType:    telem.Float64T,
							Leaseholder: node.KeyFree,
							Virtual:     true,
						},
						{
							Name:     name + "_time",
							DataType: telem.TimestampT,
							IsIndex:  true,
						},
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).
							CreateMany(ctx, &chs, channel.FreeIndex())
					})).To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(
							ContainSubstring(
								"cannot serve as the index for calculated channel",
							),
						),
					))
				},
			)

			It(
				"Should adopt a virtual free index channel in the same batch as a free channel",
				func(ctx SpecContext) {
					name := UniqueChannelName()
					chs := []channel.Channel{
						{
							Name:        name,
							DataType:    telem.Float64T,
							Leaseholder: node.KeyFree,
							Virtual:     true,
						},
						{
							Name:        name + "_time",
							DataType:    telem.TimestampT,
							IsIndex:     true,
							Virtual:     true,
							Leaseholder: node.KeyFree,
						},
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).
							CreateMany(ctx, &chs, channel.FreeIndex())
					})).To(Succeed())
					Expect(chs[0].LocalIndex).To(Equal(chs[1].LocalKey))
					Expect(chs[0].Index()).To(Equal(chs[1].Key()))
				},
			)
		})
		Context("Updating a channel", func() {
			var ch channel.Channel
			var ch2 channel.Channel
			BeforeEach(func(ctx SpecContext) {
				ch = channel.Channel{
					Name:        UniqueChannelName(),
					DataType:    telem.Float64T,
					Virtual:     true,
					Leaseholder: node.KeyFree,
				}
				ch2 = channel.Channel{
					IsIndex:     true,
					Name:        UniqueChannelName(),
					DataType:    telem.TimestampT,
					Leaseholder: 1,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &ch)
				})).To(Succeed())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &ch2)
				})).To(Succeed())
			})
			It("Should update the channel name without error", func(ctx SpecContext) {
				newName := UniqueChannelName()
				ch.Name = newName
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &ch)
				})).To(Succeed())
				Expect(ch.Name).To(Equal(newName))

				var resChannels []channel.Channel
				Expect(
					svc.NewRetrieve().
						Where(channel.MatchKeys(ch.Key())).
						Entries(&resChannels).
						Exec(ctx, db),
				).To(Succeed())
				Expect(resChannels).To(HaveLen(1))
				Expect(resChannels[0].Name).To(Equal(newName))
			})
			It(
				"Should not update the channel if it already exists by name",
				func(ctx SpecContext) {
					existingName := ch2.Name
					ch.Name = existingName
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).
							Create(ctx, &ch, channel.RetrieveIfNameExists())
					})).To(Succeed())
					Expect(ch.Name).To(Equal(existingName))

					var resChannels []channel.Channel
					Expect(
						svc.NewRetrieve().
							Where(channel.MatchKeys(ch.Key())).
							Entries(&resChannels).
							Exec(ctx, db),
					).To(Succeed())
					Expect(resChannels).To(HaveLen(1))
					Expect(resChannels[0].Name).To(Equal(existingName))
				},
			)
			It(
				"Should assign a new key when attempting to update a non-virtual channel",
				func(ctx SpecContext) {
					// Create initial non-virtual channel
					nonVirtualCh := channel.Channel{
						IsIndex:     true,
						Name:        "NonVirtual",
						DataType:    telem.TimestampT,
						Leaseholder: 1,
						Virtual:     false,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).Create(ctx, &nonVirtualCh)
					})).To(Succeed())
					originalKey := nonVirtualCh.Key()

					nonVirtualCh.Name = "UpdatedName"
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).Create(ctx, &nonVirtualCh)
					})).To(Succeed())

					Expect(nonVirtualCh.Key()).ToNot(Equal(originalKey))

					var resChannels []channel.Channel
					Expect(
						svc.NewRetrieve().
							Where(channel.MatchKeys(originalKey, nonVirtualCh.Key())).
							Entries(&resChannels).
							Exec(ctx, db),
					).To(Succeed())
					Expect(resChannels).To(HaveLen(2))

					Expect(resChannels[0].Name).To(Equal("NonVirtual"))
					Expect(resChannels[1].Name).To(Equal("UpdatedName"))
				},
			)
		})
	})

	Context("Name Validation Disabled", func() {
		Describe("Channel Creation", Ordered, func() {
			var (
				db  *gorp.DB
				svc *channel.Service
			)
			BeforeAll(func(ctx SpecContext) {
				ShouldNotLeakGoroutines()
				dist := testutil.NewNode(ctx)
				db = dist.DB
				svc = openService(
					ctx,
					dist,
					channel.ServiceConfig{ValidateNames: new(false)},
				)
			})
			It(
				"Should create a channel with spaces in the name",
				func(ctx SpecContext) {
					ch := channel.Channel{
						Name:        "my channel with spaces",
						DataType:    telem.TimestampT,
						IsIndex:     true,
						Leaseholder: 1,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).Create(ctx, &ch)
					})).To(Succeed())
					Expect(ch.Key()).ToNot(BeZero())
					var retrieved channel.Channel
					Expect(svc.NewRetrieve().
						Where(channel.MatchKeys(ch.Key())).
						Entry(&retrieved).
						Exec(ctx, db)).To(Succeed())
					Expect(retrieved.Name).To(Equal("my channel with spaces"))
				},
			)
			It(
				"Should create a channel with special characters in the name",
				func(ctx SpecContext) {
					ch := channel.Channel{
						Name:        "sensor!@#$%",
						DataType:    telem.Float64T,
						Virtual:     true,
						Leaseholder: node.KeyFree,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).Create(ctx, &ch)
					})).To(Succeed())
					Expect(ch.Key()).ToNot(BeZero())
					var retrieved channel.Channel
					Expect(svc.NewRetrieve().
						Where(channel.MatchKeys(ch.Key())).
						Entry(&retrieved).
						Exec(ctx, db)).To(Succeed())
					Expect(retrieved.Name).To(Equal("sensor!@#$%"))
				},
			)
			It(
				"Should create a channel with a name starting with a digit",
				func(ctx SpecContext) {
					ch := channel.Channel{
						Name:        "1sensor",
						DataType:    telem.TimestampT,
						IsIndex:     true,
						Leaseholder: 1,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).Create(ctx, &ch)
					})).To(Succeed())
					Expect(ch.Key()).ToNot(BeZero())
					var retrieved channel.Channel
					Expect(svc.NewRetrieve().
						Where(channel.MatchKeys(ch.Key())).
						Entry(&retrieved).
						Exec(ctx, db)).To(Succeed())
					Expect(retrieved.Name).To(Equal("1sensor"))
				},
			)
			DescribeTable(
				"Should still reject a name that a path cannot hold",
				func(ctx SpecContext, name string) {
					ch := channel.Channel{
						Name:        name,
						DataType:    telem.Float64T,
						Virtual:     true,
						Leaseholder: node.KeyFree,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).Create(ctx, &ch)
					})).To(MatchError(ContainSubstring("cannot hold a '.' or invalid UTF-8")))
				},
				Entry("a separator", "stand.pt"),
				Entry("invalid UTF-8", "sensor\xff"),
			)
			It("Should still reject renaming to a name with a separator", func(
				ctx SpecContext,
			) {
				ch := channel.Channel{
					Name:        "dotless",
					DataType:    telem.Float64T,
					Virtual:     true,
					Leaseholder: node.KeyFree,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &ch)
				})).To(Succeed())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Rename(ctx, ch.Key(), "dot.ted", false)
				})).To(MatchError(ContainSubstring("cannot hold a '.' or invalid UTF-8")))
			})
			It("Should still reject empty names", func(ctx SpecContext) {
				ch := channel.Channel{
					Name:        "",
					DataType:    telem.Float64T,
					Virtual:     true,
					Leaseholder: node.KeyFree,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &ch)
				})).
					To(MatchError(ContainSubstring("name: required")))
			})
			It("Should reject renaming to an empty name", func(ctx SpecContext) {
				ch := channel.Channel{
					Name:        "named",
					DataType:    telem.Float64T,
					Virtual:     true,
					Leaseholder: node.KeyFree,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &ch)
				})).To(Succeed())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Rename(ctx, ch.Key(), "", false)
				})).To(MatchError(ContainSubstring("name: required")))
			})
			It(
				"Should allow renaming to a name with special characters",
				func(ctx SpecContext) {
					ch := channel.Channel{
						Name:        "original_name",
						DataType:    telem.TimestampT,
						IsIndex:     true,
						Leaseholder: 1,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).Create(ctx, &ch)
					})).To(Succeed())
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).Rename(
							ctx,
							ch.Key(),
							"new name with spaces!",
							false,
						)
					})).To(Succeed())
					var retrieved channel.Channel
					Expect(svc.NewRetrieve().
						Where(channel.MatchKeys(ch.Key())).
						Entry(&retrieved).
						Exec(ctx, db)).To(Succeed())
					Expect(retrieved.Name).To(Equal("new name with spaces!"))
				},
			)
		})
	})

	Describe("Delete", Ordered, func() {
		var (
			dist testutil.Node
			db   *gorp.DB
			svc  *channel.Service
		)
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			dist = testutil.NewNode(ctx)
			db = dist.DB
			svc = openService(ctx, dist)
		})
		Context("Single Channel", func() {
			var idxCh, ch channel.Channel
			JustBeforeEach(func(ctx SpecContext) {
				prefix := UniqueChannelName()
				idxCh.Name = prefix + "_time"
				idxCh.DataType = telem.TimestampT
				idxCh.IsIndex = true
				idxCh.Leaseholder = 1
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &idxCh)
				})).To(Succeed())
				ch.Name = prefix + "_data"
				ch.DataType = telem.Float64T
				ch.LocalIndex = idxCh.LocalKey
				ch.Leaseholder = 1
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &ch)
				})).To(Succeed())
			})
			It(
				"Should not allow deletion of index channel with dependent channels",
				func(ctx SpecContext) {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).Delete(ctx, idxCh.Key(), true)
					})).To(
						MatchError(gorp.RestrictError{
							Target:    gorp.NewTarget("channel", idxCh.Key()),
							Holder:    gorp.NewTarget("channel", ch.Key()),
							Reference: "index",
						}),
					)
				},
			)
			It("Should delete the channel without error", func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).DeleteManyByNames(
						ctx,
						[]string{idxCh.Name, ch.Name},
						true,
					)
				})).To(Succeed())
			})
			It(
				"Should not be able to retrieve the channel after deletion",
				func(ctx SpecContext) {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).Delete(ctx, ch.Key(), true)
					})).To(Succeed())
					exists := MustSucceed(
						svc.NewRetrieve().
							Where(channel.MatchKeys(ch.Key())).
							Exists(ctx, db),
					)
					Expect(exists).To(BeFalse())
				},
			)
			It(
				"Should not be able to retrieve the channel from the time-series DB",
				func(ctx SpecContext) {
					idx, data := uint32(idxCh.Key()), uint32(ch.Key())
					tw := MustSucceed(
						dist.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{idx, data},
							Types: map[cesium.ChannelKey]telem.DataType{
								idx:  telem.TimestampT,
								data: telem.Float64T,
							},
							Clock: idx,
							Start: telem.SecondTS,
						}),
					)
					MustSucceed2(tw.Write(ctx, telem.MultiFrame(
						[]cesium.ChannelKey{idx, data},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(1, 2),
							telem.NewSeriesV(1.0, 2.0),
						},
					), nil))
					MustSucceed2(tw.Commit(ctx, nil))
					Expect(tw.Close(ctx)).To(Succeed())
					Expect(dist.Storage.TS.Keys()).To(ContainElement(liveKey(ch.Key())))
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).Delete(ctx, ch.Key(), true)
					})).To(Succeed())
					Eventually(dist.Storage.TS.Keys).
						ShouldNot(ContainElement(liveKey(ch.Key())))
				},
			)
		})
		Context("Slow data removal", func() {
			It(
				"Should not block Gorp reads while removing data",
				func(ctx SpecContext) {
					base := DeferClose(storagetestutil.OpenLayer(ctx))
					fsys := xfstestutil.WrapFaultyFS(xfs.NewMem())
					tsDB := DeferCloseContext(
						MustSucceed(cesium.Open(ctx, "", cesium.WithFS(fsys))),
					)
					StartRun(tsDB.Run)
					slow := testutil.NewNode(ctx, distribution.LayerConfig{
						Storage: &storage.Layer{
							KV:                base.KV,
							TS:                tsDB,
							Gorp:              base.Gorp,
							PointerLogEnabled: true,
						},
					})
					slowSvc := openService(ctx, slow)
					ch := channel.Channel{
						Name:        UniqueChannelName(),
						DataType:    telem.TimestampT,
						IsIndex:     true,
						Leaseholder: 1,
					}
					Expect(slow.DB.WithTx(ctx, func(tx gorp.Tx) error {
						return slowSvc.NewWriter(tx).Create(ctx, &ch)
					})).To(Succeed())
					writeIndex(ctx, tsDB, ch.Key())
					removing := make(chan struct{})
					release := make(chan struct{})
					DeferCleanup(sync.OnceFunc(func() { close(release) }))
					fsys.SetOptions(xfstestutil.WithBeforeRemove(sync.OnceFunc(func() {
						close(removing)
						<-release
					})))
					deleted := make(chan error, 1)
					go func() {
						deleted <- slow.DB.WithTx(ctx, func(tx gorp.Tx) error {
							return slowSvc.NewWriter(tx).Delete(ctx, ch.Key(), true)
						})
					}()
					Eventually(removing).Should(BeClosed())
					// The removal runs in the background once the delete commits.
					Eventually(deleted).Should(Receive(BeNil()))
					read := make(chan bool, 1)
					go func() {
						defer GinkgoRecover()
						read <- MustSucceed(slowSvc.NewRetrieve().
							Where(channel.MatchKeys(ch.Key())).
							Exists(ctx, slow.DB))
					}()
					Eventually(read).Should(Receive(BeFalse()))
				},
			)
		})
		Context("Failed storage delete", func() {
			It(
				"Should set an error status when the storage of a deleted channel "+
					"fails to delete",
				func(ctx SpecContext) {
					base := DeferClose(storagetestutil.OpenLayer(ctx))
					fsys := xfstestutil.WrapFaultyFS(xfs.NewMem())
					tsDB := DeferCloseContext(
						MustSucceed(cesium.Open(ctx, "", cesium.WithFS(fsys))),
					)
					StartRun(tsDB.Run)
					faulty := testutil.NewNode(ctx, distribution.LayerConfig{
						Storage: &storage.Layer{
							KV:                base.KV,
							TS:                tsDB,
							Gorp:              base.Gorp,
							PointerLogEnabled: true,
						},
					})
					cfg, _ := serviceConfig(ctx, faulty, faulty.DB)
					faultySvc := MustOpen(channel.OpenService(ctx, cfg))
					StartRun(faultySvc.Run)
					ch := channel.Channel{
						Name:        UniqueChannelName(),
						DataType:    telem.TimestampT,
						IsIndex:     true,
						Leaseholder: 1,
					}
					Expect(faulty.DB.WithTx(ctx, func(tx gorp.Tx) error {
						return faultySvc.NewWriter(tx).Create(ctx, &ch)
					})).To(Succeed())
					writeIndex(ctx, tsDB, ch.Key())
					// The delete fails when its log append fails.
					fsys.SetOptions(xfstestutil.WithFailWriteAt())
					// A Core always has a reader of the commits.
					disconnect := faultySvc.Observe().OnChange(func(
						context.Context,
						gorp.TxReader[channel.Key, *channel.Channel],
					) {
					})
					DeferCleanup(disconnect)
					Expect(faulty.DB.WithTx(ctx, func(tx gorp.Tx) error {
						return faultySvc.NewWriter(tx).Delete(ctx, ch.Key(), false)
					})).To(Succeed())
					errorStatuses := func() []status.Status[any] {
						GinkgoHelper()
						var errs []status.Status[any]
						Expect(cfg.Status.NewRetrieve[any]().
							Where(status.MatchVariants[any](status.VariantError)).
							Entries(&errs).
							Exec(ctx, faulty.DB)).To(Succeed())
						return errs
					}
					Eventually(errorStatuses).Should(ContainElement(SatisfyAll(
						HaveField(
							"Message",
							"Failed to delete the data of deleted channels",
						),
						HaveField(
							"Description",
							ContainSubstring(xfstestutil.ErrFault.Error()),
						),
					)))
					fsys.SetOptions()
					later := channel.Channel{
						Name:        UniqueChannelName(),
						DataType:    telem.TimestampT,
						IsIndex:     true,
						Leaseholder: 1,
					}
					Expect(faulty.DB.WithTx(ctx, func(tx gorp.Tx) error {
						return faultySvc.NewWriter(tx).Create(ctx, &later)
					})).To(Succeed())
				},
			)
		})
		Context("Open channel", func() {
			It(
				"Should delete no channel when one is open for writing",
				func(ctx SpecContext) {
					chs := []channel.Channel{
						{
							Name:        UniqueChannelName(),
							DataType:    telem.TimestampT,
							IsIndex:     true,
							Leaseholder: 1,
						},
						{
							Name:        UniqueChannelName(),
							DataType:    telem.TimestampT,
							IsIndex:     true,
							Leaseholder: 1,
						},
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).CreateMany(ctx, &chs)
					})).To(Succeed())
					kept, open := chs[0].Key(), chs[1].Key()
					tw := MustSucceed(
						dist.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{uint32(kept)},
							Types: map[cesium.ChannelKey]telem.DataType{
								uint32(kept): telem.TimestampT,
							},
							Clock: uint32(kept),
							Start: 10 * telem.SecondTS,
						}),
					)
					MustSucceed2(tw.Write(ctx, telem.UnaryFrame(
						uint32(kept),
						telem.NewSeriesSecondsTSV(10, 11, 12),
					), nil))
					MustSucceed2(tw.Commit(ctx, nil))
					Expect(tw.Close(ctx)).To(Succeed())
					w := MustSucceed(dist.Framer.OpenWriter(ctx, framer.WriterConfig{
						Keys:           channel.Keys{open},
						Start:          20 * telem.SecondTS,
						ControlSubject: testSubject,
					}))
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).DeleteManyByNames(
							ctx,
							[]string{chs[0].Name, chs[1].Name},
							true,
						)
					})).To(MatchError(ContainSubstring("unclosed writers/iterators")))
					Expect(w.Close()).To(Succeed())
					Expect(svc.NewRetrieve().
						Where(channel.MatchKeys(kept)).
						Exists(ctx, db)).To(BeTrue())
					fr := MustSucceed(
						dist.Storage.TS.Read(
							ctx,
							telem.TimeRangeMax,
							uint32(kept),
						),
					)
					Expect(
						fr.Get(uint32(kept)).Series[0],
					).To(MatchSeriesDataV(
						10*telem.SecondTS,
						11*telem.SecondTS,
						12*telem.SecondTS,
					))
				},
			)
			It(
				"Should fail an open iterator with the key of a channel at its next call "+
					"after the delete of the channel lands, and keep the data it read",
				func(ctx SpecContext) {
					ch := channel.Channel{
						Name:        UniqueChannelName(),
						DataType:    telem.TimestampT,
						IsIndex:     true,
						Leaseholder: 1,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).Create(ctx, &ch)
					})).To(Succeed())
					key := uint32(ch.Key())
					tw := MustSucceed(
						dist.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{key},
							Types: map[cesium.ChannelKey]telem.DataType{
								key: telem.TimestampT,
							},
							Clock: key,
							Start: 10 * telem.SecondTS,
						}),
					)
					MustSucceed2(tw.Write(ctx, telem.UnaryFrame(
						key,
						telem.NewSeriesSecondsTSV(10, 11, 12),
					), nil))
					MustSucceed2(tw.Commit(ctx, nil))
					Expect(tw.Close(ctx)).To(Succeed())
					i := MustSucceed(dist.Storage.TS.OpenIterator(cesium.IteratorConfig{
						Bounds:   telem.TimeRangeMax,
						Channels: []cesium.ChannelKey{key},
					}))
					Expect(i.SeekFirst(ctx)).To(BeTrue())
					Expect(i.Next(ctx, cesium.AutoSpan)).To(BeTrue())
					read := i.Value().Get(key)
					Expect(read.Len()).To(BeEquivalentTo(3))
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).Delete(ctx, ch.Key(), false)
					})).To(Succeed())
					Expect(svc.NewRetrieve().
						Where(channel.MatchKeys(ch.Key())).
						Exists(ctx, db)).To(BeFalse())
					Eventually(func(g Gomega) {
						g.Expect(MustSucceed(dist.Storage.TS.Keys())).
							ToNot(ContainElement(
								SatisfyAll(
									HaveField("Key", key),
									HaveField("Deleted", BeFalse()),
								),
							))
					}).Should(Succeed())
					Expect(i.SeekFirst(ctx)).To(BeFalse())
					Expect(i.Close()).To(SatisfyAll(
						MatchError(cesium.ErrChannelNotFound),
						MatchError(ContainSubstring(fmt.Sprintf("channel <%d>", key))),
					))
					Expect(read.Series[0]).To(MatchSeriesDataV(
						10*telem.SecondTS,
						11*telem.SecondTS,
						12*telem.SecondTS,
					))
				},
			)
		})
		Context("Free channel index", func() {
			It(
				"Should clear on open the index of a channel whose index does not exist",
				func(ctx SpecContext) {
					fresh := testutil.NewNode(ctx)
					calc := channel.Channel{
						Name:        "dangling_calc",
						Leaseholder: node.KeyFree,
						LocalKey:    7,
						LocalIndex:  8,
						DataType:    telem.Float64T,
						Virtual:     true,
					}
					createStored(ctx, fresh.DB, calc)
					freshSvc := openService(ctx, fresh)
					var stored channel.Channel
					Expect(freshSvc.NewRetrieve().
						Where(channel.MatchKeys(calc.Key())).
						Entry(&stored).
						Exec(ctx, fresh.DB)).To(Succeed())
					Expect(stored.LocalIndex).To(BeZero())
				},
			)
		})
		Context("Nonexistent Channels", func() {
			It(
				"Should succeed when deleting a key that does not exist",
				func(ctx SpecContext) {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).
							Delete(ctx, distchannel.NewKey(1, 40000), false)
					})).To(Succeed())
				},
			)
			It(
				"Should succeed when deleting multiple keys that do not exist",
				func(ctx SpecContext) {
					keys := channel.Keys{
						distchannel.NewKey(1, 40001),
						distchannel.NewKey(1, 40002),
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return Delete(ctx, svc, tx, keys...)
					})).To(Succeed())
				},
			)
			It(
				"Should succeed when deleting by names that do not exist",
				func(ctx SpecContext) {
					names := []string{UniqueChannelName(), UniqueChannelName()}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).DeleteManyByNames(ctx, names, false)
					})).To(Succeed())
				},
			)
		})
		Context("Names", func() {
			It(
				"Should delete only exact names and not read a name as a pattern",
				func(ctx SpecContext) {
					prefix := UniqueChannelName()
					chs := []channel.Channel{
						{Name: prefix + "_a", DataType: telem.Float32T, Virtual: true},
						{Name: prefix + "_b", DataType: telem.Float32T, Virtual: true},
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).CreateMany(ctx, &chs)
					})).To(Succeed())
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).DeleteManyByNames(
							ctx,
							[]string{prefix + "_a", prefix + "_.*"},
							false,
						)
					})).To(Succeed())
					var remaining []channel.Channel
					Expect(svc.NewRetrieve().
						Where(channel.MatchNames(prefix+"_a", prefix+"_b")).
						Entries(&remaining).
						Exec(ctx, db)).To(Succeed())
					Expect(remaining).To(ConsistOf(HaveField("Name", prefix+"_b")))
				},
			)
		})
		Context("Built-in Channels", func() {
			var builtinCh channel.Channel
			JustBeforeEach(func(ctx SpecContext) {
				builtinCh = channel.Channel{
					Name:        UniqueChannelName(),
					DataType:    telem.TimestampT,
					IsIndex:     true,
					Leaseholder: 1,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Declare(ctx, &builtinCh)
				})).To(Succeed())
			})
			It(
				"Should return an error when deleting a built-in channel by key",
				func(ctx SpecContext) {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).Delete(ctx, builtinCh.Key(), false)
					})).
						To(MatchError(ContainSubstring("can't delete built-in channel")))
					Expect(svc.NewRetrieve().
						Where(channel.MatchKeys(builtinCh.Key())).
						Exists(ctx, db)).To(BeTrue())
				},
			)
			It(
				"Should return an error when deleting a built-in channel by name",
				func(ctx SpecContext) {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).DeleteManyByNames(
							ctx,
							[]string{builtinCh.Name},
							false,
						)
					})).
						To(MatchError(ContainSubstring("can't delete built-in channel")))
					Expect(svc.NewRetrieve().
						Where(channel.MatchNames(builtinCh.Name)).
						Exists(ctx, db)).To(BeTrue())
				},
			)
			It(
				"Should not delete any channels when the batch contains a built-in channel",
				func(ctx SpecContext) {
					externalCh := channel.Channel{
						Name:        UniqueChannelName(),
						DataType:    telem.TimestampT,
						IsIndex:     true,
						Leaseholder: 1,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).Create(ctx, &externalCh)
					})).To(Succeed())
					keys := channel.Keys{externalCh.Key(), builtinCh.Key()}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return Delete(ctx, svc, tx, keys...)
					})).
						To(MatchError(ContainSubstring("can't delete built-in channel")))
					var remaining []channel.Channel
					Expect(svc.NewRetrieve().
						Where(channel.MatchKeys(keys...)).
						Entries(&remaining).
						Exec(ctx, db)).To(Succeed())
					Expect(remaining).To(HaveLen(2))
				},
			)
			It(
				"Should delete a built-in channel when allowBuiltin is true",
				func(ctx SpecContext) {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).Delete(ctx, builtinCh.Key(), true)
					})).To(Succeed())
					Expect(svc.NewRetrieve().
						Where(channel.MatchKeys(builtinCh.Key())).
						Exists(ctx, db)).To(BeFalse())
				},
			)
		})
	})

	Describe("Rename", Ordered, func() {
		var (
			dist testutil.Node
			db   *gorp.DB
			svc  *channel.Service
		)
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			dist = testutil.NewNode(ctx)
			db = dist.DB
			svc = openService(ctx, dist)
		})
		Context("Single channel", func() {
			var ch channel.Channel
			JustBeforeEach(func(ctx SpecContext) {
				ch.Virtual = true
				ch.Name = UniqueChannelName()
				ch.DataType = telem.Float64T
				ch.Leaseholder = 1
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &ch)
				})).To(Succeed())
			})
			It("Should rename the channel without error", func(ctx SpecContext) {
				name := UniqueChannelName()
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Rename(ctx, ch.Key(), name, false)
				})).To(Succeed())
				var resCh channel.Channel
				Expect(svc.NewRetrieve().
					Where(channel.MatchKeys(ch.Key())).
					Entry(&resCh).
					Exec(ctx, db)).To(Succeed())
				Expect(resCh.Name).To(Equal(name))
			})
			Context("new name is invalid", func() {
				It("Should return an error", func(ctx SpecContext) {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).
							Rename(ctx, ch.Key(), "invalid name", false)
					})).To(MatchError(ContainSubstring("contains invalid characters")))
				})
			})
			Context("new name is empty", func() {
				It("Should return the same error as create", func(ctx SpecContext) {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).Rename(ctx, ch.Key(), "", false)
					})).To(MatchError(ContainSubstring("name: required")))
				})
			})
			Context("new name is a duplicate", func() {
				It("Should return an error", func(ctx SpecContext) {
					secondCh := channel.Channel{
						Name:     UniqueChannelName(),
						Virtual:  true,
						DataType: telem.Float64T,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).Create(ctx, &secondCh)
					})).To(Succeed())
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).
							Rename(ctx, ch.Key(), secondCh.Name, false)
					})).
						To(MatchError(ContainSubstring(
							"a channel named '%s' already exists at the top level",
							secondCh.Name,
						)))
				})
			})
		})
		Context("Multiple channels", func() {
			It("Should rename the channels without error", func(ctx SpecContext) {
				channels := []channel.Channel{
					{
						Name:     UniqueChannelName(),
						Virtual:  true,
						DataType: telem.Int64T,
					},
					{
						Name:     UniqueChannelName(),
						Virtual:  true,
						DataType: telem.Float32T,
					},
					{
						Name:        UniqueChannelName(),
						DataType:    telem.StringT,
						Leaseholder: node.KeyFree,
						Virtual:     true,
					},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).CreateMany(ctx, &channels)
				})).To(Succeed())
				keys := channel.KeysFromChannels(channels)
				names := []string{
					UniqueChannelName(),
					UniqueChannelName(),
					UniqueChannelName(),
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).RenameMany(
						ctx,
						keys,
						names,
						false,
					)
				})).To(Succeed())
				var resChannels []channel.Channel
				Expect(
					svc.NewRetrieve().
						Where(channel.MatchKeys(keys...)).
						Entries(&resChannels).
						Exec(ctx, db),
				).To(Succeed())
				Expect(channel.KeysFromChannels(resChannels)).To(Equal(keys))
				Expect(resChannels[0].Name).To(Equal(names[0]))
				Expect(resChannels[1].Name).To(Equal(names[1]))
				Expect(resChannels[2].Name).To(Equal(names[2]))
			})
			It(
				"Should rename a channel created after an earlier rename",
				func(ctx SpecContext) {
					keys := MustSucceed(CreateVirtual(ctx, db, svc, 1))
					created := channel.Channel{
						Name:     UniqueChannelName(),
						Virtual:  true,
						DataType: telem.Int64T,
					}
					first, second := UniqueChannelName(), UniqueChannelName()
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						w := svc.NewWriter(tx)
						if err := w.Rename(ctx, keys[0], first, false); err != nil {
							return err
						}
						if err := w.Create(ctx, &created); err != nil {
							return err
						}
						return w.Rename(ctx, created.Key(), second, false)
					})).To(Succeed())
					var res []channel.Channel
					Expect(svc.NewRetrieve().
						Where(channel.MatchKeys(keys[0], created.Key())).
						Entries(&res).
						Exec(ctx, db)).To(Succeed())
					Expect(res).To(ConsistOf(
						HaveField("Name", first),
						HaveField("Name", second),
					))
				},
			)
		})
	})

	Describe("Limit", Ordered, func() {
		var (
			limit    = 5
			dist     testutil.Node
			db       *gorp.DB
			limitSvc *channel.Service
		)
		BeforeEach(func(ctx SpecContext) {
			dist = testutil.NewNode(ctx)
			db = dist.DB
			limitSvc = openService(
				ctx,
				dist,
				channel.ServiceConfig{Limit: fixedLimit(limit)},
			)
		})
		It("Should not allow creating channels over the limit", func(ctx SpecContext) {
			// Create channels up to the limit
			for i := range limit {
				ch := channel.Channel{
					IsIndex:     true,
					DataType:    telem.TimestampT,
					Name:        fmt.Sprintf("LimitTest%d", i),
					Leaseholder: 1,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return limitSvc.NewWriter(tx).Create(ctx, &ch)
				})).To(Succeed())
			}

			// Try to create one more channel over the limit
			overLimitCh := channel.Channel{
				IsIndex:     true,
				DataType:    telem.TimestampT,
				Name:        "OverLimit",
				Leaseholder: 1,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return limitSvc.NewWriter(tx).Create(ctx, &overLimitCh)
			})).
				Error().To(MatchError(ContainSubstring("channel limit exceeded")))
		})

		It(
			"Should allow creating channels after deleting some to stay under the limit",
			func(ctx SpecContext) {
				// Create channels up to the limit
				channels := make([]channel.Channel, limit)
				for i := range limit {
					ch := channel.Channel{
						IsIndex:     true,
						DataType:    telem.TimestampT,
						Name:        fmt.Sprintf("LimitTest%d", i),
						Leaseholder: 1,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return limitSvc.NewWriter(tx).Create(ctx, &ch)
					})).To(Succeed())
					channels[i] = ch
				}

				// Try to create one more channel over the limit
				overLimitCh := channel.Channel{
					IsIndex:     true,
					DataType:    telem.TimestampT,
					Name:        "OverLimit",
					Leaseholder: 1,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return limitSvc.NewWriter(tx).Create(ctx, &overLimitCh)
				})).
					Error().To(MatchError(ContainSubstring("channel limit exceeded")))

				// Delete one channel
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return limitSvc.NewWriter(tx).Delete(ctx, channels[0].Key(), false)
				})).To(Succeed())

				// Now we should be able to create a new channel
				newCh := channel.Channel{
					IsIndex:     true,
					DataType:    telem.TimestampT,
					Name:        "NewAfterDelete",
					Leaseholder: 1,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return limitSvc.NewWriter(tx).Create(ctx, &newCh)
				})).To(Succeed())

				// Try to create one more channel (should fail again)
				anotherCh := channel.Channel{
					IsIndex:     true,
					DataType:    telem.TimestampT,
					Name:        "AnotherOverLimit",
					Leaseholder: 1,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return limitSvc.NewWriter(tx).Create(ctx, &anotherCh)
				})).
					Error().To(MatchError(ContainSubstring("channel limit exceeded")))
			},
		)

		It("Should allow retrieving channels even at the limit", func(ctx SpecContext) {
			// Create channels up to the limit
			createdChannels := make([]channel.Channel, limit)
			for i := range limit {
				ch := channel.Channel{
					IsIndex:     true,
					DataType:    telem.TimestampT,
					Name:        fmt.Sprintf("LimitTest%d", i),
					Leaseholder: 1,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return limitSvc.NewWriter(tx).Create(ctx, &ch)
				})).To(Succeed())
				createdChannels[i] = ch
			}

			// Try to create one more channel over the limit
			overLimitCh := channel.Channel{
				IsIndex:     true,
				DataType:    telem.TimestampT,
				Name:        "OverLimit",
				Leaseholder: 1,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return limitSvc.NewWriter(tx).Create(ctx, &overLimitCh)
			})).
				Error().To(MatchError(ContainSubstring("channel limit exceeded")))

			// Retrieve all channels - this should work fine even at the limit
			var retrievedChannels []channel.Channel
			retrieve := limitSvc.NewRetrieve()
			Expect(
				retrieve.Entries(&retrievedChannels).
					Where(channel.MatchLeaseholders(1)).
					Exec(ctx, db),
			).To(Succeed())
			Expect(retrievedChannels).To(HaveLen(limit))

			// Retrieve a specific channel by name
			var singleChannel channel.Channel
			Expect(
				retrieve.Where(channel.MatchKeys(createdChannels[0].Key())).
					Entry(&singleChannel).
					Exec(ctx, db),
			).To(Succeed())
			Expect(singleChannel.Name).To(Equal(createdChannels[0].Name))
		})
		It(
			"Should not allocate keys for a create rejected by the limit",
			func(ctx SpecContext) {
				channels := make([]channel.Channel, limit)
				for i := range limit {
					ch := channel.Channel{
						IsIndex:     true,
						DataType:    telem.TimestampT,
						Name:        fmt.Sprintf("LimitTest%d", i),
						Leaseholder: 1,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return limitSvc.NewWriter(tx).Create(ctx, &ch)
					})).To(Succeed())
					channels[i] = ch
				}
				overLimitCh := channel.Channel{
					IsIndex:     true,
					DataType:    telem.TimestampT,
					Name:        "OverLimit",
					Leaseholder: 1,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return limitSvc.NewWriter(tx).Create(ctx, &overLimitCh)
				})).
					To(MatchError(ContainSubstring("channel limit exceeded")))

				// The rejected create must not burn a local key: after freeing
				// capacity, the next create receives the next sequential key.
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return limitSvc.NewWriter(tx).Delete(ctx, channels[0].Key(), false)
				})).To(Succeed())
				newCh := channel.Channel{
					IsIndex:     true,
					DataType:    telem.TimestampT,
					Name:        "NewAfterReject",
					Leaseholder: 1,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return limitSvc.NewWriter(tx).Create(ctx, &newCh)
				})).To(Succeed())
				Expect(newCh.LocalKey).To(Equal(channels[limit-1].LocalKey + 1))
			},
		)
		It(
			"Should not edit the channel limit if a deletion fails in TS",
			func(ctx SpecContext) {
				createdChannels := make([]channel.Channel, limit)
				for i := range limit {
					ch := channel.Channel{
						IsIndex:     true,
						DataType:    telem.TimestampT,
						Name:        fmt.Sprintf("LimitTest%d", i),
						Leaseholder: 1,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return limitSvc.NewWriter(tx).Create(ctx, &ch)
					})).To(Succeed())
					createdChannels[i] = ch
				}
				MustOpen(dist.Framer.OpenWriter(ctx, framer.WriterConfig{
					Keys:           []channel.Key{createdChannels[0].Key()},
					ControlSubject: testSubject,
				}))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return limitSvc.NewWriter(tx).
						Delete(ctx, createdChannels[0].Key(), false)
				})).
					To(MatchError(ContainSubstring("1 unclosed writers/iterators")))
				newCh := channel.Channel{
					IsIndex:     true,
					DataType:    telem.TimestampT,
					Name:        "NewAfterDelete",
					Leaseholder: 1,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return limitSvc.NewWriter(tx).Create(ctx, &newCh)
				})).
					To(MatchError(ContainSubstring("channel limit exceeded")))
			},
		)
	})

	Describe("Storage", Ordered, func() {
		var (
			dist     testutil.Node
			db       *gorp.DB
			svc      *channel.Service
			rollback = errors.New("rollback")
			create   = func(ctx SpecContext) channel.Channel {
				GinkgoHelper()
				ch := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.TimestampT,
					IsIndex:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &ch)
				})).To(Succeed())
				return ch
			}
			createFree = func(ctx SpecContext) channel.Channel {
				GinkgoHelper()
				ch := channel.Channel{
					Name:        UniqueChannelName(),
					DataType:    telem.Float32T,
					Leaseholder: node.KeyFree,
					Virtual:     true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &ch)
				})).To(Succeed())
				return ch
			}
			stored = func(ch channel.Channel) OmegaMatcher {
				return ContainElement(liveKey(ch.Key()))
			}
		)
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			dist = testutil.NewNode(ctx)
			db = dist.DB
			svc = openService(ctx, dist)
		})
		It(
			"Should delete the storage channel when the transaction commits",
			func(ctx SpecContext) {
				ch := create(ctx)
				writeIndex(ctx, dist.Storage.TS, ch.Key())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					if err := svc.NewWriter(tx).
						Delete(ctx, ch.Key(), false); err != nil {
						return err
					}
					Expect(dist.Storage.TS.Keys()).To(stored(ch))
					return nil
				})).To(Succeed())
				Eventually(dist.Storage.TS.Keys).ShouldNot(stored(ch))
			},
		)
		It(
			"Should keep the storage channel when a delete rolls back",
			func(ctx SpecContext) {
				ch := create(ctx)
				writeIndex(ctx, dist.Storage.TS, ch.Key())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					if err := svc.NewWriter(tx).
						Delete(ctx, ch.Key(), false); err != nil {
						return err
					}
					return rollback
				})).To(MatchError(rollback))
				Consistently(dist.Storage.TS.Keys).Should(stored(ch))
			},
		)
		It("Should refuse a data channel with no index", func(ctx SpecContext) {
			ch := channel.Channel{Name: UniqueChannelName(), DataType: telem.Float32T}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &ch)
			})).To(MatchError(ContainSubstring("non-indexed channel must have an index")))
		})
		It(
			"Should delete a free channel with no storage delete",
			func(ctx SpecContext) {
				ch := createFree(ctx)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Delete(ctx, ch.Key(), false)
				})).To(Succeed())
			},
		)
		It(
			"Should keep the channel when its storage channel cannot be deleted",
			func(ctx SpecContext) {
				ch := create(ctx)
				MustOpen(dist.Framer.OpenWriter(ctx, framer.WriterConfig{
					Keys:           []channel.Key{ch.Key()},
					ControlSubject: testSubject,
				}))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Delete(ctx, ch.Key(), false)
				})).To(MatchError(ContainSubstring("1 unclosed writers/iterators")))
				Expect(svc.NewRetrieve().
					Where(channel.MatchKeys(ch.Key())).
					Exists(ctx, db)).To(BeTrue())
			},
		)
		It(
			"Should keep the storage of a refused delete in a transaction that commits",
			func(ctx SpecContext) {
				ch := create(ctx)
				writeIndex(ctx, dist.Storage.TS, ch.Key())
				builtin := channel.Channel{
					Name:        UniqueChannelName(),
					DataType:    telem.TimestampT,
					IsIndex:     true,
					Leaseholder: 1,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Declare(ctx, &builtin)
				})).To(Succeed())
				other := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.TimestampT,
					IsIndex:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					w := svc.NewWriter(tx)
					Expect(w.DeleteManyByNames(
						ctx,
						[]string{ch.Name, builtin.Name},
						false,
					)).To(MatchError(validate.ErrValidation))
					return w.Create(ctx, &other)
				})).To(Succeed())
				Consistently(dist.Storage.TS.Keys).Should(stored(ch))
				Expect(svc.NewRetrieve().
					Where(channel.MatchKeys(other.Key())).
					Exists(ctx, db)).To(BeTrue())
			},
		)
		Describe("Leased virtual channels", func() {
			var (
				createVirtual = func(ctx SpecContext) channel.Channel {
					GinkgoHelper()
					ch := channel.Channel{
						Name:     UniqueChannelName(),
						DataType: telem.Int64T,
						Virtual:  true,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).Create(ctx, &ch)
					})).To(Succeed())
					return ch
				}
				open = func(
					ctx context.Context,
					key channel.Key,
				) (*framer.Writer, error) {
					return dist.Framer.OpenWriter(ctx, framer.WriterConfig{
						ControlSubject: testSubject,
						Keys:           channel.Keys{key},
						Start:          telem.SecondTS,
					})
				}
				// openAsync opens and closes a writer on key in the background. The
				// returned channel receives the error of the open or the close.
				openAsync = func(ctx context.Context, key channel.Key) <-chan error {
					opened := make(chan error, 1)
					go func() {
						w, err := open(context.WithoutCancel(ctx), key)
						if err == nil {
							err = w.Close()
						}
						opened <- err
					}()
					return opened
				}
			)
			It(
				"Should refuse to delete a virtual channel that a writer holds",
				func(ctx SpecContext) {
					virtual := createVirtual(ctx)
					w := MustSucceed(open(ctx, virtual.Key()))
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).Delete(ctx, virtual.Key(), false)
					})).To(SatisfyAll(
						MatchError(cesium.ErrOpen),
						MatchError(fmt.Sprintf(
							"channel <%d>: there are 1 unclosed writers/iterators "+
								"accessing it: %v",
							virtual.Key(),
							cesium.ErrOpen,
						)),
					))
					Expect(w.Close()).To(Succeed())
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).Delete(ctx, virtual.Key(), false)
					})).To(Succeed())
				},
			)
			It("Should delete a free channel that a writer holds", func(
				ctx SpecContext,
			) {
				free := createFree(ctx)
				w := MustSucceed(open(ctx, free.Key()))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Delete(ctx, free.Key(), false)
				})).To(Succeed())
				Expect(w.Close()).To(Succeed())
			})
			It("Should open a writer that waits out a delete whose commit fails", func(
				ctx SpecContext,
			) {
				virtual := createVirtual(ctx)
				var opened <-chan error
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					Expect(svc.NewWriter(tx).Delete(ctx, virtual.Key(), false)).
						To(Succeed())
					gorp.BeforeCommit(tx, func(context.Context) error {
						opened = openAsync(ctx, virtual.Key())
						Consistently(opened).ShouldNot(Receive())
						return rollback
					})
					return nil
				})).To(MatchError(rollback))
				Eventually(opened).Should(Receive(BeNil()))
			})
			It(
				"Should fail as not found a writer that waits out a delete that "+
					"commits",
				func(ctx SpecContext) {
					virtual := createVirtual(ctx)
					var opened <-chan error
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						Expect(svc.NewWriter(tx).Delete(ctx, virtual.Key(), false)).
							To(Succeed())
						gorp.BeforeCommit(tx, func(context.Context) error {
							opened = openAsync(ctx, virtual.Key())
							Consistently(opened).ShouldNot(Receive())
							return nil
						})
						return nil
					})).To(Succeed())
					var err error
					Eventually(opened).Should(Receive(&err))
					Expect(err).To(SatisfyAll(
						MatchError(query.ErrNotFound),
						MatchError(ContainSubstring(fmt.Sprintf(
							"channel <%d>: channel not found",
							virtual.Key(),
						))),
					))
				},
			)
			It("Should leave writer opens free after a refused delete", func(
				ctx SpecContext,
			) {
				builtin := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Int64T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Declare(ctx, &builtin)
				})).To(Succeed())
				tx := DeferClose(db.OpenTx())
				Expect(svc.NewWriter(tx).Delete(ctx, builtin.Key(), false)).
					To(MatchError(ContainSubstring("can't delete built-in channel")))
				Eventually(openAsync(ctx, builtin.Key())).Should(Receive(BeNil()))
			})
			It(
				"Should refuse the delete of a held channel that a record restricts "+
					"with the restrict error",
				func(ctx SpecContext) {
					// The holder has no generated codec, so the store encodes with
					// msgpack.
					freshDB := DeferClose(
						gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)),
					)
					StartRun(freshDB.Run)
					freshNode := testutil.NewNode(ctx)
					cfg, _ := serviceConfig(ctx, freshNode, freshDB)
					freshSvc := MustOpen(channel.OpenService(ctx, cfg))
					holders := MustOpen(gorp.OpenTable(
						ctx,
						gorp.TableConfig[string, *taggedHolder]{
							DB:   freshDB,
							Name: "restricting_holder",
							References: []gorp.Reference[string, *taggedHolder]{
								gorp.NewKeyReference(gorp.KeyReferenceConfig[
									string,
									*taggedHolder,
									channel.Key,
								]{
									Name:     "channel",
									Table:    "channel",
									OnDelete: gorp.Restrict,
									Kind:     gorp.Use,
									Targets: func(h *taggedHolder) []channel.Key {
										return []channel.Key{h.Channel}
									},
								}),
							},
						},
					))
					virtual := channel.Channel{
						Name:     UniqueChannelName(),
						DataType: telem.Int64T,
						Virtual:  true,
					}
					Expect(freshDB.WithTx(ctx, func(tx gorp.Tx) error {
						return freshSvc.NewWriter(tx).Create(ctx, &virtual)
					})).To(Succeed())
					Expect(holders.NewCreate().
						Entry(&taggedHolder{Key: "h", Channel: virtual.Key()}).
						Exec(ctx, freshDB)).To(Succeed())
					w := MustSucceed(freshNode.Framer.OpenWriter(
						ctx,
						framer.WriterConfig{
							ControlSubject: testSubject,
							Keys:           channel.Keys{virtual.Key()},
							Start:          telem.SecondTS,
						},
					))
					Expect(freshDB.WithTx(ctx, func(tx gorp.Tx) error {
						return freshSvc.NewWriter(tx).Delete(ctx, virtual.Key(), false)
					})).To(MatchError(gorp.RestrictError{
						Target:    gorp.NewTarget("channel", virtual.Key()),
						Holder:    gorp.NewTarget("restricting_holder", "h"),
						Reference: "channel",
					}))
					Expect(w.Close()).To(Succeed())
				},
			)
			It("Should open a writer while a transaction holds the lock", func(
				ctx SpecContext,
			) {
				virtual := createVirtual(ctx)
				other := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Int64T,
					Virtual:  true,
				}
				tx := DeferClose(db.OpenTx())
				Expect(svc.NewWriter(tx).Create(ctx, &other)).To(Succeed())
				Eventually(openAsync(ctx, virtual.Key())).Should(Receive(BeNil()))
			})
		})
		It("Should rename the record", func(ctx SpecContext) {
			ch := create(ctx)
			name := UniqueChannelName()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Rename(ctx, ch.Key(), name, false)
			})).To(Succeed())
			var res channel.Channel
			Expect(svc.NewRetrieve().
				Where(channel.MatchKeys(ch.Key())).
				Entry(&res).
				Exec(ctx, db)).To(Succeed())
			Expect(res.Name).To(Equal(name))
		})
	})

	Describe("DataTypeChanged", Ordered, func() {
		var (
			db      *gorp.DB
			svc     *channel.Service
			seen    []telem.DataType
			hookErr error
		)
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			dist := testutil.NewNode(ctx)
			db = dist.DB
			svc = openService(ctx, dist, channel.ServiceConfig{
				DataTypeChanged: func(
					ctx context.Context,
					tx gorp.Tx,
					key channel.Key,
					dt telem.DataType,
				) error {
					var ch channel.Channel
					if err := svc.NewRetrieve().
						Where(channel.MatchKeys(key)).
						Entry(&ch).
						Exec(ctx, tx); err != nil {
						return err
					}
					seen = append(seen, dt, ch.DataType)
					return hookErr
				},
			})
		})
		BeforeEach(func() { seen, hookErr = nil, nil })
		createVirtual := func(ctx SpecContext) channel.Channel {
			GinkgoHelper()
			ch := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Int64T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			return ch
		}

		It("Should run in the transaction after the data type changes", func(
			ctx SpecContext,
		) {
			ch := createVirtual(ctx)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).ChangeDataType(ctx, ch.Key(), telem.Float32T)
			})).To(Succeed())
			Expect(seen).To(Equal([]telem.DataType{telem.Float32T, telem.Float32T}))
		})

		It("Should run after an edit changes the data type", func(ctx SpecContext) {
			ch := createVirtual(ctx)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.NewWriter(tx).Apply(ctx, ch.Key(), channel.NewSetAction(
					channel.SetPayload{Path: []string{"data_type"}, Value: "float32"},
				))
				return err
			})).To(Succeed())
			Expect(seen).To(Equal([]telem.DataType{telem.Float32T, telem.Float32T}))
		})

		It("Should not run after an edit that keeps the data type", func(
			ctx SpecContext,
		) {
			ch := createVirtual(ctx)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.NewWriter(tx).Apply(ctx, ch.Key(), channel.NewSetAction(
					channel.SetPayload{Path: []string{"description"}, Value: "d"},
				))
				return err
			})).To(Succeed())
			Expect(seen).To(BeEmpty())
		})

		It("Should fail the change when the hook fails", func(ctx SpecContext) {
			ch := createVirtual(ctx)
			hookErr = errors.New("hook failed")
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).ChangeDataType(ctx, ch.Key(), telem.Float32T)
			})).To(MatchError(hookErr))
			var res channel.Channel
			Expect(svc.NewRetrieve().
				Where(channel.MatchKeys(ch.Key())).
				Entry(&res).
				Exec(ctx, db)).To(Succeed())
			Expect(res.DataType).To(Equal(telem.Int64T))
		})
	})

	Describe("ChangeDataType", Ordered, func() {
		var (
			db  *gorp.DB
			svc *channel.Service
		)
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			dist := testutil.NewNode(ctx)
			db = dist.DB
			svc = openService(ctx, dist)
		})
		It(
			"Should change the data type of a virtual channel",
			func(ctx SpecContext) {
				base := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Int64T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &base)
				})).To(Succeed())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).
						ChangeDataType(ctx, base.Key(), telem.Float32T)
				})).To(Succeed())
				var retrieved channel.Channel
				Expect(
					svc.NewRetrieve().
						Where(channel.MatchKeys(base.Key())).
						Entry(&retrieved).
						Exec(ctx, db),
				).To(Succeed())
				Expect(retrieved.DataType).To(Equal(telem.Float32T))
			},
		)
		It("Should change the data type of a channel that stores its samples", func(
			ctx SpecContext,
		) {
			idx := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &idx)
			})).To(Succeed())
			ch := channel.Channel{
				Name:       UniqueChannelName(),
				DataType:   telem.Float32T,
				LocalIndex: idx.LocalKey,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).ChangeDataType(ctx, ch.Key(), telem.Float64T)
			})).To(Succeed())
			var retrieved channel.Channel
			Expect(svc.NewRetrieve().
				Where(channel.MatchKeys(ch.Key())).
				Entry(&retrieved).
				Exec(ctx, db)).To(Succeed())
			Expect(retrieved.DataType).To(Equal(telem.Float64T))
		})
		It(
			"Should return a validation error when changing the data type of an index channel",
			func(ctx SpecContext) {
				ch := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.TimestampT,
					IsIndex:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &ch)
				})).To(Succeed())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).
						ChangeDataType(ctx, ch.Key(), telem.Float32T)
				})).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						"cannot change the data type of index channel",
					)),
				))
				var retrieved channel.Channel
				Expect(
					svc.NewRetrieve().
						Where(channel.MatchKeys(ch.Key())).
						Entry(&retrieved).
						Exec(ctx, db),
				).To(Succeed())
				Expect(retrieved.DataType).To(Equal(telem.TimestampT))
			},
		)
		It("Should return a validation error when changing the data type to an "+
			"unknown type", func(ctx SpecContext) {
			base := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Int64T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &base)
			})).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).ChangeDataType(ctx, base.Key(), "f64")
			})).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("data_type")),
				MatchError(ContainSubstring(`unknown data type "f64"`)),
			))
		})
		It(
			"Should return a validation error when changing the data type to none",
			func(ctx SpecContext) {
				base := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Int64T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &base)
				})).To(Succeed())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).
						ChangeDataType(ctx, base.Key(), "")
				})).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("data_type")),
				))
			},
		)
	})

	Describe("Create without a data type", Ordered, func() {
		var (
			db  *gorp.DB
			svc *channel.Service
		)
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			dist := testutil.NewNode(ctx)
			db = dist.DB
			svc = openService(ctx, dist)
		})
		It("Should reject a channel with a free leaseholder and no data type", func(
			ctx SpecContext,
		) {
			ch := channel.Channel{
				Name:        UniqueChannelName(),
				Virtual:     true,
				Leaseholder: node.KeyFree,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &ch)
			})).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("data_type")),
			))
		})

		It("Should refuse a rename of a stored channel with no data type",
			func(ctx SpecContext) {
				untyped := channel.Channel{
					Name:        UniqueChannelName(),
					Leaseholder: node.KeyFree,
					LocalKey:    9002,
					Virtual:     true,
				}
				Expect(gorp.NewCreate[channel.Key, *channel.Channel]().
					Entry(&untyped).
					Exec(ctx, db)).To(Succeed())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := svc.NewWriter(tx).Apply(ctx, untyped.Key(),
						channel.NewRenameAction(channel.RenamePayload{
							Name: UniqueChannelName(),
						}),
					)
					return err
				})).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("data_type")),
				))
			},
		)
		It("Should move a stored channel with no data type off its name with Rename",
			func(ctx SpecContext) {
				untyped := channel.Channel{
					Name:        UniqueChannelName(),
					Leaseholder: node.KeyFree,
					LocalKey:    9003,
					Virtual:     true,
				}
				Expect(gorp.NewCreate[channel.Key, *channel.Channel]().
					Entry(&untyped).
					Exec(ctx, db)).To(Succeed())
				name := UniqueChannelName()
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Rename(ctx, untyped.Key(), name, false)
				})).To(Succeed())
				var renamed channel.Channel
				Expect(svc.NewRetrieve().
					Where(channel.MatchKeys(untyped.Key())).
					Entry(&renamed).
					Exec(ctx, db)).To(Succeed())
				Expect(renamed.Name).To(Equal(name))
				Expect(renamed.DataType).To(BeEmpty())
			},
		)
	})
})
