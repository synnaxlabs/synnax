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
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Writer", func() {
	Describe("Handle validation", func() {
		DescribeTable(
			"Should accept a valid handle",
			func(ctx SpecContext, handle string) {
				ch := channel.Channel{
					Handle:   handle,
					DataType: telem.Float64T,
					Virtual:  true,
				}
				Create(ctx, db, svc, &ch)
				Expect(retrieveChannel(ctx, svc, db, ch.Key()).Handle).To(Equal(handle))
			},
			Entry("only letters", "handle_valid_temperature"),
			Entry("mixed case", "handle_valid_Pressure"),
			Entry("with digits", "handle_valid_sensor1"),
			Entry("with a first underscore", "_handle_valid"),
			Entry("with 128 characters", strings.Repeat("h", 128)),
		)
		DescribeTable(
			"Should refuse a handle that is not valid",
			func(ctx SpecContext, handle, msg string) {
				ch := channel.Channel{
					Handle:   handle,
					DataType: telem.Float64T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &ch)
				})).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("handle: "+msg)),
				))
			},
			Entry("no handle and no name", "", "required"),
			Entry("a dash", "tank-pt", "Handle must hold only"),
			Entry("the path separator", "stand.pt", "Handle must hold only"),
			Entry("invalid UTF-8", "sensor\xff", "Handle must hold only"),
			Entry("a space", "tank pressure", "Handle must hold only"),
			Entry("a line break", "sensor\n1", "Handle must hold only"),
			Entry("a first digit", "1_sensor", "Handle must hold only"),
			Entry("a letter outside ASCII", "sensor_\u03B1", "Handle must hold only"),
			Entry("129 characters", strings.Repeat("h", 129), "must be"),
		)
	})

	Describe("Create", func() {
		Context("Multiple channels", func() {
			It(
				"Should give free keys to only the free channels of a batch",
				func(ctx SpecContext) {
					channels := make([]channel.Channel, 4)
					for i := range channels {
						channels[i] = channel.Channel{
							Handle:   UniqueChannelName(),
							DataType: telem.Float32T,
						}
						if i%2 == 0 {
							channels[i].RawKey, channels[i].Virtual = channel.FreeKey, true
						}
					}
					names := lo.Map(channels, func(ch channel.Channel, _ int) string {
						return ch.Handle
					})
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).CreateMany(ctx, &channels)
					})).To(Succeed())
					for i, ch := range channels {
						Expect(ch.Handle).To(Equal(names[i]))
						Expect(ch.Key().Free()).To(Equal(i%2 == 0))
						held := retrieveChannel(ctx, svc, db, ch.Key())
						Expect(held.Handle).To(Equal(names[i]))
					}
					Expect(channels[2].Key()).To(Equal(channels[0].Key() + 1))
					Expect(channels[3].Key()).To(Equal(channels[1].Key() + 1))
				},
			)
			It("Should give no channel of a batch a key when the free keys are used up",
				func(ctx SpecContext) {
					dist := testutil.NewNode(ctx)
					svc := openService(ctx, dist)
					last := MustSucceed(dist.Channel.Allocate(ctx, 1, true))[0]
					left := 1<<20 - 1 - int(last.LocalKey())
					Expect(dist.Channel.Allocate(ctx, left, true)).To(HaveLen(left))
					channels := []channel.Channel{
						{Handle: UniqueChannelName(), DataType: telem.Float32T},
						{
							Handle:   UniqueChannelName(),
							DataType: telem.Float32T,
							RawKey:   channel.FreeKey,
							Virtual:  true,
						},
					}
					Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).CreateMany(ctx, &channels)
					})).To(MatchError(ContainSubstring("maximum number of channels")))
					Expect(channels[0].Key()).To(BeZero())
					Expect(channels[1].Key()).To(Equal(channel.FreeKey))
				},
			)
			It("Should create multiple channels without error", func(ctx SpecContext) {
				chs := []channel.Channel{
					{
						Handle:   UniqueChannelName(),
						DataType: telem.Float64T,
					},
					{
						Handle:   UniqueChannelName(),
						DataType: telem.Float64T,
					},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).CreateMany(ctx, &chs)
				})).To(Succeed())
				for _, ch := range chs {
					Expect(ch.Key().Assigned()).To(BeTrue())
					Expect(ch.Key().Free()).To(BeFalse())
				}
				Expect(chs[0].Key()).ToNot(Equal(chs[1].Key()))
			})
			DescribeTable(
				"Should fail at the position of the channel at fault",
				func(ctx SpecContext, name string, path []string) {
					chs := []channel.Channel{
						{
							Handle:   UniqueChannelName(),
							DataType: telem.Float64T,
							Virtual:  true,
						},
						{Handle: name, DataType: telem.Float64T, Virtual: true},
					}
					err := db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).CreateMany(ctx, &chs)
					})
					pathErr := MustBeOK(errors.AsType[validate.PathError](err))
					Expect(pathErr.Path).To(Equal(path))
				},
				Entry(
					"a handle that is not valid",
					"bad\x00name",
					[]string{"1", "handle"},
				),
				Entry("no handle and no name", "", []string{"1", "handle"}),
			)
		})
		It(
			"Should free the name of a create whose commit fails",
			func(ctx SpecContext) {
				ch := channel.Channel{
					Handle:   UniqueChannelName(),
					DataType: telem.Float64T,
				}
				again := ch
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					if err := svc.NewWriter(tx).Create(ctx, &ch); err != nil {
						return err
					}
					return laterHookFails(tx)
				})).To(MatchError(errRollback))
				Create(ctx, db, svc, &again)
			},
		)
		DescribeTable("Should create once, and then retrieve by its name,",
			func(ctx SpecContext, free bool) {
				ch := channel.Channel{
					Handle:   UniqueChannelName(),
					DataType: telem.Float64T,
					Virtual:  free,
				}
				if free {
					ch.RawKey = channel.FreeKey
				}
				again := ch
				again.RawKey = 0
				for _, c := range []*channel.Channel{&ch, &again} {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).
							Create(ctx, c, channel.RetrieveIfExists())
					})).To(Succeed())
					Expect(c.Key().Assigned()).To(BeTrue())
					Expect(c.Key().Free()).To(Equal(free))
				}
				Expect(again.Key()).To(Equal(ch.Key()))
			},
			Entry("a free channel", true),
			Entry("a stored channel", false),
		)
		Context("Free virtual channel", func() {
			It(
				"Should create a free virtual channel with no index of its own",
				func(ctx SpecContext) {
					name := UniqueChannelName()
					calcCh := channel.Channel{
						Handle:   name,
						DataType: telem.Float64T,
						RawKey:   channel.FreeKey,
						Virtual:  true,
					}
					Create(ctx, db, svc, &calcCh)
					Expect(calcCh.Key().Free()).To(BeTrue())
					Expect(svc.NewRetrieve().
						Where(channel.MatchHandles(name+"_time")).
						Exists(ctx, db)).To(BeFalse())
				},
			)

			DescribeTable("Should create a video channel", func(
				ctx SpecContext,
				virtual bool,
			) {
				ch := channel.Channel{
					Handle:   UniqueChannelName(),
					DataType: telem.VideoT,
					Virtual:  virtual,
				}
				Create(ctx, db, svc, &ch)
				stored := retrieveChannel(ctx, svc, db, ch.Key())
				Expect(stored.DataType).To(Equal(telem.VideoT))
				Expect(stored.Virtual).To(Equal(virtual))
			},
				Entry("that stores its samples", false),
				Entry("that is virtual", true),
			)
		})
		Context("Updating a channel", func() {
			var ch channel.Channel
			var ch2 channel.Channel
			BeforeEach(func(ctx SpecContext) {
				ch = channel.Channel{
					Handle:   UniqueChannelName(),
					DataType: telem.Float64T,
					Virtual:  true,
					RawKey:   channel.FreeKey,
				}
				ch2 = channel.Channel{
					Handle:   UniqueChannelName(),
					DataType: telem.Float64T,
				}
				Create(ctx, db, svc, &ch)
				Create(ctx, db, svc, &ch2)
			})
			It("Should update the channel name without error", func(ctx SpecContext) {
				newName := UniqueChannelName()
				ch.Handle = newName
				Create(ctx, db, svc, &ch)
				Expect(ch.Handle).To(Equal(newName))

				var resChannels []channel.Channel
				Expect(
					svc.NewRetrieve().
						Where(channel.MatchKeys(ch.Key())).
						Entries(&resChannels).
						Exec(ctx, db),
				).To(Succeed())
				Expect(resChannels).To(HaveLen(1))
				Expect(resChannels[0].Handle).To(Equal(newName))
			})
			It(
				"Should not update the channel if it already exists by name",
				func(ctx SpecContext) {
					existingName := ch2.Handle
					ch.Handle = existingName
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).
							Create(ctx, &ch, channel.RetrieveIfExists())
					})).To(Succeed())
					Expect(ch.Handle).To(Equal(existingName))

					var resChannels []channel.Channel
					Expect(
						svc.NewRetrieve().
							Where(channel.MatchKeys(ch.Key())).
							Entries(&resChannels).
							Exec(ctx, db),
					).To(Succeed())
					Expect(resChannels).To(HaveLen(1))
					Expect(resChannels[0].Handle).To(Equal(existingName))
				},
			)
			It(
				"Should assign a new key when attempting to update a non-virtual channel",
				func(ctx SpecContext) {
					first, second := UniqueChannelName(), UniqueChannelName()
					nonVirtualCh := channel.Channel{
						Handle:   first,
						DataType: telem.Float64T,
						Virtual:  false,
					}
					Create(ctx, db, svc, &nonVirtualCh)
					originalKey := nonVirtualCh.Key()

					nonVirtualCh.Handle = second
					Create(ctx, db, svc, &nonVirtualCh)

					Expect(nonVirtualCh.Key()).ToNot(Equal(originalKey))

					var resChannels []channel.Channel
					Expect(
						svc.NewRetrieve().
							Where(channel.MatchKeys(originalKey, nonVirtualCh.Key())).
							Entries(&resChannels).
							Exec(ctx, db),
					).To(Succeed())
					Expect(resChannels).To(HaveLen(2))

					Expect(resChannels[0].Handle).To(Equal(first))
					Expect(resChannels[1].Handle).To(Equal(second))
				},
			)
		})
	})

	Describe("Rename", func() {
		Context("Multiple channels", func() {
			It("Should rename the channels without error", func(ctx SpecContext) {
				channels := []channel.Channel{
					{
						Handle:   UniqueChannelName(),
						Virtual:  true,
						DataType: telem.Int64T,
					},
					{
						Handle:   UniqueChannelName(),
						Virtual:  true,
						DataType: telem.Float32T,
					},
					{
						Handle:   UniqueChannelName(),
						DataType: telem.StringT,
						RawKey:   channel.FreeKey,
						Virtual:  true,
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
					w := svc.NewWriter(tx)
					for i, k := range keys {
						if err := w.ChangeHandle(ctx, k, names[i], false); err != nil {
							return err
						}
					}
					return nil
				})).To(Succeed())
				var resChannels []channel.Channel
				Expect(
					svc.NewRetrieve().
						Where(channel.MatchKeys(keys...)).
						Entries(&resChannels).
						Exec(ctx, db),
				).To(Succeed())
				Expect(channel.KeysFromChannels(resChannels)).To(Equal(keys))
				Expect(resChannels[0].Handle).To(Equal(names[0]))
				Expect(resChannels[1].Handle).To(Equal(names[1]))
				Expect(resChannels[2].Handle).To(Equal(names[2]))
			})
			It(
				"Should rename a channel created after an earlier rename",
				func(ctx SpecContext) {
					keys := MustSucceed(CreateVirtual(ctx, db, svc, 1))
					created := channel.Channel{
						Handle:   UniqueChannelName(),
						Virtual:  true,
						DataType: telem.Int64T,
					}
					first, second := UniqueChannelName(), UniqueChannelName()
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						w := svc.NewWriter(tx)
						if err := w.ChangeHandle(
							ctx,
							keys[0],
							first,
							false,
						); err != nil {
							return err
						}
						if err := w.Create(ctx, &created); err != nil {
							return err
						}
						return w.ChangeHandle(ctx, created.Key(), second, false)
					})).To(Succeed())
					var res []channel.Channel
					Expect(svc.NewRetrieve().
						Where(channel.MatchKeys(keys[0], created.Key())).
						Entries(&res).
						Exec(ctx, db)).To(Succeed())
					Expect(res).To(ConsistOf(
						HaveField("Handle", first),
						HaveField("Handle", second),
					))
				},
			)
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
				Handle:   UniqueChannelName(),
				DataType: telem.Int64T,
				Virtual:  true,
			}
			Create(ctx, db, svc, &ch)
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
					channel.SetPayload{Path: []string{"name"}, Value: "d"},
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
			res := retrieveChannel(ctx, svc, db, ch.Key())
			Expect(res.DataType).To(Equal(telem.Int64T))
		})
	})

	Describe("Data type", Ordered, func() {
		var x fixture
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			x = openFixture(ctx)
		})
		refused := SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("data_type")),
		)
		change := func(ctx SpecContext, k channel.Key, next telem.DataType) error {
			return x.write(ctx, func(w channel.Writer) error {
				return w.ChangeDataType(ctx, k, next)
			})
		}
		// storeUntyped stores a channel with no data type past the writer, as an older
		// Core could store it.
		storeUntyped := func(ctx SpecContext, localKey distchannel.LocalKey) channel.Key {
			GinkgoHelper()
			ch := channel.Channel{
				Handle:  UniqueChannelName(),
				RawKey:  distchannel.NewKey(node.KeyFree, localKey),
				Virtual: true,
			}
			Expect(gorp.NewCreate[channel.Key, *channel.Channel]().
				Entry(&ch).
				Exec(ctx, x.db)).To(Succeed())
			return ch.Key()
		}

		DescribeTable("Should refuse a create with none", func(
			ctx SpecContext,
			ch channel.Channel,
		) {
			ch.Handle = UniqueChannelName()
			Expect(x.create(ctx, &ch)).To(refused)
			Expect(x.svc.NewRetrieve().
				Where(channel.MatchHandles(ch.Handle)).
				Exists(ctx, x.db)).To(BeFalse())
		},
			Entry("of a stored channel", channel.Channel{}),
			Entry("of a virtual channel", channel.Channel{Virtual: true}),
			Entry(
				"of a free channel",
				channel.Channel{RawKey: channel.FreeKey, Virtual: true},
			),
		)

		DescribeTable("Should change", func(ctx SpecContext, virtual bool) {
			ch := channel.Channel{
				Handle: UniqueChannelName(), DataType: telem.Int64T, Virtual: virtual,
			}
			Expect(x.create(ctx, &ch)).To(Succeed())
			Expect(change(ctx, ch.Key(), telem.Float32T)).To(Succeed())
			Expect(x.stored(ctx, ch.Key()).DataType).To(Equal(telem.Float32T))
		},
			Entry("on a virtual channel", true),
			Entry("on a channel that stores its samples", false),
		)

		DescribeTable(
			"Should refuse a change",
			func(
				ctx SpecContext,
				next telem.DataType,
				message string,
			) {
				ch := x.createIn(ctx, UniqueChannelName(), nil)
				Expect(change(ctx, ch.Key(), next)).To(SatisfyAll(
					refused,
					MatchError(ContainSubstring(message)),
				))
			},
			Entry(
				"to an unknown type",
				telem.DataType("f64"),
				`unknown data type "f64"`,
			),
			Entry("to none", telem.DataType(""), `unknown data type ""`),
		)

		It("Should refuse a rename through Apply of a stored channel with none", func(
			ctx SpecContext,
		) {
			Expect(
				x.apply(
					ctx,
					storeUntyped(ctx, 9002),
					channel.NewSetAction(
						channel.SetPayload{
							Path:  []string{"handle"},
							Value: UniqueChannelName(),
						},
					),
				),
			).To(refused)
		})

		It("Should move a stored channel with none off its name with Rename", func(
			ctx SpecContext,
		) {
			k, name := storeUntyped(ctx, 9003), UniqueChannelName()
			Expect(x.rename(ctx, k, name)).To(Succeed())
			renamed := x.stored(ctx, k)
			Expect(renamed.Handle).To(Equal(name))
			Expect(renamed.DataType).To(BeEmpty())
		})
	})
})
