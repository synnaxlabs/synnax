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
	"github.com/samber/lo"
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
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	xfstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Writer", func() {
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
			Entry("with spaces", "name valid with spaces"),
			Entry("with a dash", "name-valid-01"),
			Entry("with a leading digit", "1_name_valid"),
			Entry("with digits only", "82650317"),
			Entry("with a letter outside ASCII", "name_valid_\u03B1"),
			Entry("with other visible characters", "name_valid!@#$%'\"{}"),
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
			Entry("name with the path separator", "stand.pt", nameRule),
			Entry("name with invalid UTF-8", "sensor\xff", nameRule),
			Entry("name of spaces only", "  ", nameRule),
			Entry("name with a line break", "sensor\n1", nameRule),
			Entry("name with a zero-width space", "sensor\u200B", nameRule),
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
							Name:     UniqueChannelName(),
							DataType: telem.Float32T,
						}
						if i%2 == 0 {
							channels[i].RawKey, channels[i].Virtual = channel.FreeKey, true
						}
					}
					names := lo.Map(channels, func(ch channel.Channel, _ int) string {
						return ch.Name
					})
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).CreateMany(ctx, &channels)
					})).To(Succeed())
					for i, ch := range channels {
						Expect(ch.Name).To(Equal(names[i]))
						Expect(ch.Key().Free()).To(Equal(i%2 == 0))
						var held channel.Channel
						Expect(svc.NewRetrieve().
							Where(channel.MatchKeys(ch.Key())).
							Entry(&held).
							Exec(ctx, db)).To(Succeed())
						Expect(held.Name).To(Equal(names[i]))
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
						{Name: UniqueChannelName(), DataType: telem.Float32T},
						{
							Name:     UniqueChannelName(),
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
						Name:     UniqueChannelName(),
						DataType: telem.Float64T,
					},
					{
						Name:     UniqueChannelName(),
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
							Name:     UniqueChannelName(),
							DataType: telem.Float64T,
							Virtual:  true,
						},
						{Name: name, DataType: telem.Float64T, Virtual: true},
					}
					err := db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).CreateMany(ctx, &chs)
					})
					pathErr := MustBeOK(errors.AsType[validate.PathError](err))
					Expect(pathErr.Path).To(Equal(path))
				},
				Entry("a name that is not valid", "bad\x00name", []string{"1", "name"}),
				Entry("no name", "", []string{"1", "name"}),
			)
		})
		It(
			"Should free the name of a create whose commit fails",
			func(ctx SpecContext) {
				ch := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Float64T,
				}
				again := ch
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					if err := svc.NewWriter(tx).Create(ctx, &ch); err != nil {
						return err
					}
					return laterHookFails(tx)
				})).To(MatchError(errRollback))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &again)
				})).To(Succeed())
			},
		)
		DescribeTable("Should create once, and then retrieve by its name,",
			func(ctx SpecContext, free bool) {
				ch := channel.Channel{
					Name:     UniqueChannelName(),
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
							Create(ctx, c, channel.RetrieveIfNameExists())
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
						Name:     name,
						DataType: telem.Float64T,
						RawKey:   channel.FreeKey,
						Virtual:  true,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).Create(ctx, &calcCh)
					})).To(Succeed())
					Expect(calcCh.Key().Free()).To(BeTrue())
					Expect(svc.NewRetrieve().
						Where(channel.MatchNames(name+"_time")).
						Exists(ctx, db)).To(BeFalse())
				},
			)

			DescribeTable("Should create a video channel", func(
				ctx SpecContext,
				virtual bool,
			) {
				ch := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.VideoT,
					Virtual:  virtual,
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
					Name:     UniqueChannelName(),
					DataType: telem.Float64T,
					Virtual:  true,
					RawKey:   channel.FreeKey,
				}
				ch2 = channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Float64T,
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
					first, second := UniqueChannelName(), UniqueChannelName()
					nonVirtualCh := channel.Channel{
						Name:     first,
						DataType: telem.Float64T,
						Virtual:  false,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).Create(ctx, &nonVirtualCh)
					})).To(Succeed())
					originalKey := nonVirtualCh.Key()

					nonVirtualCh.Name = second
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

					Expect(resChannels[0].Name).To(Equal(first))
					Expect(resChannels[1].Name).To(Equal(second))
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
			var ch, other channel.Channel
			JustBeforeEach(func(ctx SpecContext) {
				for _, c := range []*channel.Channel{&ch, &other} {
					*c = channel.Channel{
						Name:     UniqueChannelName(),
						DataType: telem.Float64T,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).Create(ctx, c)
					})).To(Succeed())
				}
			})
			It("Should delete the channel without error", func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).DeleteManyByNames(
						ctx,
						[]string{ch.Name, other.Name},
						true,
					)
				})).To(Succeed())
				Expect(svc.NewRetrieve().
					Where(channel.MatchNames(ch.Name, other.Name)).
					Exists(ctx, db)).To(BeFalse())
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
					writeSamples(ctx, dist.Storage.TS, ch.Key())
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
						MustSucceed(cesium.Open(
							ctx,
							"",
							cesium.WithFS(fsys),
							cesium.WithClockKeys(clockKeys(specClock)),
						)),
					)
					StartRun(tsDB.Run)
					slow := testutil.NewNode(ctx, distribution.LayerConfig{
						Storage: &storage.Layer{
							KV:   base.KV,
							TS:   tsDB,
							Gorp: base.Gorp,
						},
					})
					slowSvc := openService(ctx, slow)
					ch := channel.Channel{
						Name:     UniqueChannelName(),
						DataType: telem.Float64T,
					}
					Expect(slow.DB.WithTx(ctx, func(tx gorp.Tx) error {
						return slowSvc.NewWriter(tx).Create(ctx, &ch)
					})).To(Succeed())
					writeSamples(ctx, tsDB, ch.Key())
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
						MustSucceed(cesium.Open(
							ctx,
							"",
							cesium.WithFS(fsys),
							cesium.WithClockKeys(clockKeys(specClock)),
						)),
					)
					StartRun(tsDB.Run)
					faulty := testutil.NewNode(ctx, distribution.LayerConfig{
						Storage: &storage.Layer{
							KV:   base.KV,
							TS:   tsDB,
							Gorp: base.Gorp,
						},
					})
					cfg, _ := serviceConfig(ctx, faulty, faulty.DB)
					faultySvc := MustOpen(channel.OpenService(ctx, cfg))
					StartRun(faultySvc.Run)
					ch := channel.Channel{
						Name:     UniqueChannelName(),
						DataType: telem.Float64T,
					}
					Expect(faulty.DB.WithTx(ctx, func(tx gorp.Tx) error {
						return faultySvc.NewWriter(tx).Create(ctx, &ch)
					})).To(Succeed())
					writeSamples(ctx, tsDB, ch.Key())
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
						Name:     UniqueChannelName(),
						DataType: telem.Float64T,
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
							Name:     UniqueChannelName(),
							DataType: telem.Float64T,
						},
						{
							Name:     UniqueChannelName(),
							DataType: telem.Float64T,
						},
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).CreateMany(ctx, &chs)
					})).To(Succeed())
					kept, open := chs[0].Key(), chs[1].Key()
					writeSamples(ctx, dist.Storage.TS, kept)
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
					).To(MatchSeriesDataV(1.0, 2.0, 3.0))
				},
			)
			It(
				"Should fail an open iterator with the key of a channel at its next call "+
					"after the delete of the channel lands, and keep the data it read",
				func(ctx SpecContext) {
					ch := channel.Channel{
						Name:     UniqueChannelName(),
						DataType: telem.Float64T,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).Create(ctx, &ch)
					})).To(Succeed())
					key := uint32(ch.Key())
					writeSamples(ctx, dist.Storage.TS, ch.Key())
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
					Expect(read.Series[0]).To(MatchSeriesDataV(1.0, 2.0, 3.0))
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
					Name:     UniqueChannelName(),
					DataType: telem.Float64T,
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
						Name:     UniqueChannelName(),
						DataType: telem.Float64T,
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

	Describe("Rename", func() {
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
						Name:     UniqueChannelName(),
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
					DataType: telem.Float64T,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &ch)
				})).To(Succeed())
				return ch
			}
			createFree = func(ctx SpecContext) channel.Channel {
				GinkgoHelper()
				ch := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Float32T,
					RawKey:   channel.FreeKey,
					Virtual:  true,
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
				writeSamples(ctx, dist.Storage.TS, ch.Key())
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
				writeSamples(ctx, dist.Storage.TS, ch.Key())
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
		It("Should create a stored data channel", func(ctx SpecContext) {
			ch := channel.Channel{Name: UniqueChannelName(), DataType: telem.Float32T}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			var got channel.Channel
			Expect(svc.NewRetrieve().
				Where(channel.MatchKeys(ch.Key())).
				Entry(&got).
				Exec(ctx, db)).To(Succeed())
			Expect(got.Virtual).To(BeFalse())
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
				writeSamples(ctx, dist.Storage.TS, ch.Key())
				builtin := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Float64T,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Declare(ctx, &builtin)
				})).To(Succeed())
				other := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Float64T,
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
				Name:    UniqueChannelName(),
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
			ch.Name = UniqueChannelName()
			Expect(x.create(ctx, &ch)).To(refused)
			Expect(x.svc.NewRetrieve().
				Where(channel.MatchNames(ch.Name)).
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
				Name: UniqueChannelName(), DataType: telem.Int64T, Virtual: virtual,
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
			Expect(x.apply(ctx, storeUntyped(ctx, 9002), channel.NewRenameAction(
				channel.RenamePayload{Name: UniqueChannelName()},
			))).To(refused)
		})

		It("Should move a stored channel with none off its name with Rename", func(
			ctx SpecContext,
		) {
			k, name := storeUntyped(ctx, 9003), UniqueChannelName()
			Expect(x.rename(ctx, k, name)).To(Succeed())
			renamed := x.stored(ctx, k)
			Expect(renamed.Name).To(Equal(name))
			Expect(renamed.DataType).To(BeEmpty())
		})
	})
})
