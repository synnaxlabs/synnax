// Copyright 2027 Synnax Labs, Inc.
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
	"crypto/rand"
	"encoding/json/v2"
	"fmt"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	"github.com/synnaxlabs/synnax/pkg/api/idempotency"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

func createChannel(ctx SpecContext, dt telem.DataType) channel.Channel {
	GinkgoHelper()
	return createNamedChannel(ctx, UniqueChannelName(), dt)
}

func createNamedChannel(
	ctx SpecContext,
	name string,
	dt telem.DataType,
) channel.Channel {
	GinkgoHelper()
	ch := channel.Channel{Handle: name, DataType: dt, Virtual: true}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return channelSvc.NewWriter(tx).Create(ctx, &ch)
	})).To(Succeed())
	return ch
}

// createStored creates a channel that stores its samples.
func createStored(ctx SpecContext, dt telem.DataType) channel.Channel {
	GinkgoHelper()
	ch := channel.Channel{Handle: UniqueChannelName(), DataType: dt}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return channelSvc.NewWriter(tx).Create(ctx, &ch)
	})).To(Succeed())
	return ch
}

// putIn moves the channels into the group, and sets the Group of each.
func putIn(ctx SpecContext, g group.Group, chs ...*channel.Channel) {
	GinkgoHelper()
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		for _, ch := range chs {
			ch.Group = &g.Key
			if err := channelSvc.NewWriter(tx).
				SetGroup(ctx, &g.Key, ch.Key()); err != nil {
				return err
			}
		}
		return nil
	})).To(Succeed())
}

func createChannelGroup(ctx SpecContext, name string) group.Group {
	GinkgoHelper()
	g := group.Group{Name: name, Scope: resource.TypeChannel}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return groupSvc.NewWriter(tx).Create(ctx, &g)
	})).To(Succeed())
	return g
}

func retrieveChannel(ctx SpecContext, key channel.Key) channel.Channel {
	GinkgoHelper()
	var ch channel.Channel
	Expect(channelSvc.NewRetrieve().
		Where(channel.MatchKeys(key)).
		Entry(&ch).
		Exec(ctx, db)).To(Succeed())
	return ch
}

var _ = Describe("Service", func() {
	// hidden matches a denial that names no record to subject.
	hidden := func(subject resource.ID) types.GomegaMatcher {
		return SatisfyAll(
			MatchError(access.ErrDenied),
			MatchError(fmt.Sprintf(
				"subject %s cannot retrieve a record that it cannot retrieve: %s",
				subject,
				access.ErrDenied,
			)),
		)
	}
	Describe("Create", func() {
		Describe("With an idempotency key", func() {
			var (
				u   user.User
				key string
			)
			BeforeEach(func(ctx SpecContext) {
				u = CreateUser(ctx, db, layer)
				grantOn(
					ctx,
					u.ResourceID(),
					[]access.Action{access.ActionCreate, access.ActionRetrieve},
					resource.ID{Type: resource.TypeChannel},
				)
				key = uuid.New().String()
			})
			send := func(
				ctx context.Context,
				name string,
			) (apichannel.CreateResponse, error) {
				return createChannels(
					KeyedCtx(AuthedCtx(ctx, u), key),
					apichannel.CreateRequest{Channels: []apichannel.Channel{{
						Handle:   name,
						DataType: telem.Float32T,
						Virtual:  true,
					}}},
				)
			}

			It("Should return the same channel for a retry", func(ctx SpecContext) {
				name := UniqueChannelName()
				first := MustSucceed(send(ctx, name))
				second := MustSucceed(send(ctx, name))
				Expect(second.Channels).To(Equal(first.Channels))
			})

			It(
				"Should need only retrieve to replay a create that found a channel",
				func(
					ctx SpecContext,
				) {
					stored := createChannel(ctx, telem.Float32T)
					reader := CreateUser(ctx, db, layer)
					GrantRetrieve(
						ctx,
						db,
						layer,
						reader,
						channel.ResourceID(stored.Key()),
					)
					req := func() apichannel.CreateRequest {
						return apichannel.CreateRequest{
							Channels: []apichannel.Channel{{
								Handle:   stored.Handle,
								DataType: telem.Float32T,
								Virtual:  true,
							}},
							RetrieveIfExists: true,
						}
					}
					keyed := KeyedCtx(AuthedCtx(ctx, reader), key)
					first := MustSucceed(createChannels(keyed, req()))
					Expect(first.Channels[0].Key).To(Equal(stored.Key()))
					Expect(createChannels(keyed, req())).To(Equal(first))
				},
			)

			It("Should fail a replay of a channel that no longer exists", func(
				ctx SpecContext,
			) {
				ch := createChannel(ctx, telem.Float32T)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Delete(ctx, ch.Key(), false)
				})).To(Succeed())
				tx := DeferClose(db.OpenTx())
				Expect(apiSvc.Replay().Retrieve(
					AuthedCtx(ctx, u),
					tx,
					gorp.IdempotencyRecord[channel.Key]{Keys: []channel.Key{ch.Key()}},
				)).Error().To(MatchError(query.ErrNotFound))
			})

			It("Should return a mismatch for another request", func(ctx SpecContext) {
				MustSucceed(send(ctx, UniqueChannelName()))
				Expect(send(ctx, UniqueChannelName())).Error().
					To(MatchError(idempotency.ErrMismatch))
			})
		})

		var u user.User
		create := func(
			ctx SpecContext,
			channels ...apichannel.Channel,
		) (apichannel.CreateResponse, error) {
			return createChannels(
				AuthedCtx(ctx, u),
				apichannel.CreateRequest{Channels: channels},
			)
		}
		BeforeEach(func(ctx SpecContext) {
			u = CreateUser(ctx, db, layer)
			grantOn(
				ctx,
				u.ResourceID(),
				[]access.Action{access.ActionCreate},
				resource.ID{Type: resource.TypeChannel},
			)
		})
		It("Should keep the concurrency of a created channel", func(ctx SpecContext) {
			res := MustSucceed(create(ctx, apichannel.Channel{
				Handle:      UniqueChannelName(),
				DataType:    telem.Float32T,
				Virtual:     true,
				Concurrency: control.ConcurrencyShared,
			}))
			Expect(res.Channels[0].Concurrency).To(Equal(control.ConcurrencyShared))
			Expect(retrieveChannel(ctx, res.Channels[0].Key).Concurrency()).
				To(Equal(control.ConcurrencyShared))
		})
	})

	Describe("Group", func() {
		It(
			"Should create a channel in a group and return the group on retrieve",
			func(ctx SpecContext) {
				grantOn(
					ctx,
					author.ResourceID(),
					[]access.Action{access.ActionCreate, access.ActionRetrieve},
					resource.ID{Type: resource.TypeChannel},
				)
				g := group.Group{Name: "API Channels", Scope: resource.TypeChannel}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return groupSvc.NewWriter(tx).Create(ctx, &g)
				})).To(Succeed())
				grantOn(
					ctx,
					author.ResourceID(),
					[]access.Action{access.ActionUpdate},
					group.ResourceID(g.Key),
				)
				created := MustSucceed(createChannels(
					AuthedCtx(ctx, author),
					apichannel.CreateRequest{Channels: []apichannel.Channel{{
						Handle:   UniqueChannelName(),
						DataType: telem.Float32T,
						Group:    &g.Key,
					}}},
				)).Channels
				Expect(created[0].Group).To(Equal(&g.Key))
				retrieved := MustSucceed(retrieveChannels(
					AuthedCtx(ctx, author),
					apichannel.RetrieveRequest{
						Where: &channel.Where{
							Key: &filter.Set[channel.Key]{Eq: &created[0].Key},
						},
					},
				)).Channels
				Expect(retrieved[0].Group).To(Equal(&g.Key))
			},
		)
		It(
			"Should refuse a created channel without update on its group",
			func(ctx SpecContext) {
				grantOn(
					ctx,
					author.ResourceID(),
					[]access.Action{access.ActionCreate},
					resource.ID{Type: resource.TypeChannel},
				)
				g := createChannelGroup(ctx, "Create denied")
				Expect(createChannels(
					AuthedCtx(ctx, author),
					apichannel.CreateRequest{Channels: []apichannel.Channel{{
						Handle:   UniqueChannelName(),
						DataType: telem.Float32T,
						Group:    &g.Key,
					}}},
				)).Error().To(MatchError(access.ErrDenied))
			},
		)
	})
	Describe("RetrieveIfExists", func() {
		var (
			existing channel.Channel
			u        user.User
			create   = func(ctx SpecContext) (apichannel.CreateResponse, error) {
				return createChannels(AuthedCtx(ctx, u), apichannel.CreateRequest{
					Channels: []apichannel.Channel{{
						Handle:   existing.Handle,
						DataType: existing.DataType,
						Virtual:  true,
					}},
					RetrieveIfExists: true,
				})
			}
		)
		BeforeEach(func(ctx SpecContext) {
			existing = createChannel(ctx, telem.Float32T)
			u = CreateUser(ctx, db, layer)
		})

		It(
			"Should deny an existing channel that the subject cannot retrieve",
			func(ctx SpecContext) {
				Expect(create(ctx)).Error().To(SatisfyAll(
					MatchError(access.ErrDenied),
					MatchError(ContainSubstring(
						"%s cannot %s %s",
						u.ResourceID(),
						access.ActionRetrieve,
						existing.ResourceID(),
					)),
				))
			},
		)
		It(
			"Should return an existing channel that the subject can retrieve",
			func(ctx SpecContext) {
				GrantRetrieve(ctx, db, layer, u, existing.ResourceID())
				res := MustSucceed(create(ctx))
				Expect(res.Channels).To(HaveLen(1))
				Expect(res.Channels[0].Key).To(Equal(existing.Key()))
			},
		)
	})

	Describe("Delete", func() {
		It(
			"Should let a binder with the channel mirror tables commit the pending drop "+
				"of a stored channel delete, which a binder without them refuses",
			func(
				ctx SpecContext,
			) {
				deleted := createStored(ctx, telem.TimestampT)
				kept := createStored(ctx, telem.TimestampT)
				grantOn(
					ctx,
					author.ResourceID(),
					[]access.Action{access.ActionDelete},
					channel.ResourceID(deleted.Key()),
					channel.ResourceID(kept.Key()),
				)
				Expect(deleteChannels(
					AuthedCtx(ctx, author),
					apichannel.DeleteRequest{Keys: channel.Keys{deleted.Key()}},
				)).Error().ToNot(HaveOccurred())
				withoutMirrors := bind.Write(
					MustSucceed(bind.NewService(bind.ServiceConfig{
						IdempotencySecret: []byte("secret"),
						Holders:           layer.TaskHolders,
						DB:                db,
						RBAC:              rbacSvc,
						Held:              apiauth.HeldTables(),
					})),
					apiSvc.Delete,
				)
				Expect(withoutMirrors(
					AuthedCtx(ctx, author),
					apichannel.DeleteRequest{Keys: channel.Keys{kept.Key()}},
				)).Error().To(MatchError(ContainSubstring("has no resource type")))
				Expect(channelSvc.NewRetrieve().
					Where(channel.MatchKeys(deleted.Key(), kept.Key())).
					Count(ctx, db)).To(Equal(1))
			},
		)

		It(
			"Should return the key of each channel that it deletes, by key and by name",
			func(ctx SpecContext) {
				creator := calctestutil.Creator{
					DB:          db,
					Channel:     channelSvc,
					Calculation: layer.Calculation,
				}
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     UniqueChannelName(),
					Expression: "return 1 + 1",
				}))
				named := createChannel(ctx, telem.Float32T)
				deleter := CreateUser(ctx, db, layer)
				grantOn(
					ctx,
					deleter.ResourceID(),
					[]access.Action{access.ActionRetrieve, access.ActionDelete},
					resource.ID{Type: resource.TypeChannel},
					resource.ID{Type: resource.TypeCalculation},
				)
				res := MustSucceed(deleteChannels(
					AuthedCtx(ctx, deleter),
					apichannel.DeleteRequest{
						Keys:  channel.Keys{calc.Key()},
						Names: []string{named.Handle},
					},
				))
				Expect(res.Keys).To(ConsistOf(calc.Key(), named.Key()))
			},
		)

		DescribeTable("Should delete what is held and skip a key that holds no channel",
			func(ctx SpecContext, missing bool) {
				ch := createChannel(ctx, telem.Float32T)
				deleter := CreateUser(ctx, db, layer)
				grantOn(
					ctx,
					deleter.ResourceID(),
					[]access.Action{access.ActionRetrieve, access.ActionDelete},
					resource.ID{Type: resource.TypeChannel},
				)
				req := apichannel.DeleteRequest{Keys: channel.Keys{ch.Key()}}
				if missing {
					req.Keys = append(req.Keys, channel.Key(1<<30))
				} else {
					req.Names = []string{ch.Handle}
				}
				MustSucceed(deleteChannels(AuthedCtx(ctx, deleter), req))
				Expect(channelSvc.NewRetrieve().
					Where(channel.MatchKeys(ch.Key())).
					Count(ctx, db)).To(BeZero())
			},
			Entry("a key that holds no channel", true),
			Entry("a channel named by key and by path", false),
		)
	})

	Describe("Storage", func() {
		var (
			ch       channel.Channel
			outsider user.User
			start    = 10 * telem.SecondTS
		)
		BeforeEach(func(ctx SpecContext) {
			ch = createStored(ctx, telem.TimestampT)
			w := MustSucceed(dist.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{uint32(ch.Key())},
				Types: map[cesium.ChannelKey]telem.DataType{
					uint32(ch.Key()): telem.TimestampT,
				},
				Clock: uint32(ch.Key()),
				Start: start,
			}))
			MustSucceed2(w.Write(ctx, telem.UnaryFrame(
				uint32(ch.Key()),
				telem.NewSeriesSecondsTSV(10, 11, 12),
			), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			outsider = CreateUser(ctx, db, layer)
		})
		It(
			"Should keep the channel and its data when the subject cannot delete it",
			func(ctx SpecContext) {
				Expect(deleteChannels(
					AuthedCtx(ctx, outsider),
					apichannel.DeleteRequest{Keys: channel.Keys{ch.Key()}},
				)).Error().To(MatchError(access.ErrDenied))
				Expect(retrieveChannel(ctx, ch.Key()).Handle).To(Equal(ch.Handle))
				frame := MustSucceed(dist.Storage.TS.Read(
					ctx,
					telem.TimeRangeMax,
					uint32(ch.Key()),
				))
				Expect(frame.Len()).To(Equal(int64(3)))
			},
		)
		It(
			"Should delete the channel and its storage when the subject can delete it",
			func(ctx SpecContext) {
				grantOn(
					ctx,
					outsider.ResourceID(),
					[]access.Action{access.ActionDelete},
					channel.ResourceID(ch.Key()),
				)
				MustSucceed(deleteChannels(
					AuthedCtx(ctx, outsider),
					apichannel.DeleteRequest{Names: []string{ch.Handle}},
				))
				Expect(channelSvc.NewRetrieve().
					Where(channel.MatchKeys(ch.Key())).
					Exists(ctx, db)).To(BeFalse())
				Eventually(dist.Storage.TS.Keys).ShouldNot(ContainElement(SatisfyAll(
					HaveField("Key", uint32(ch.Key())),
					HaveField("Deleted", BeFalse()),
				)))
			},
		)
		Describe("Dispatch", func() {
			renameTo := func(name string) apichannel.DispatchRequest {
				return apichannel.DispatchRequest{
					Key: ch.Key(),
					Actions: []channel.Action{
						channel.NewSetAction(
							channel.SetPayload{Path: []string{"handle"}, Value: name},
						),
					},
				}
			}
			It("Should refuse the actions without update on the channel", func(
				ctx SpecContext,
			) {
				Expect(
					dispatch(AuthedCtx(ctx, outsider), renameTo(UniqueChannelName())),
				).
					Error().
					To(MatchError(access.ErrDenied))
				Expect(retrieveChannel(ctx, ch.Key()).Handle).To(Equal(ch.Handle))
			})
			It("Should rename the channel record with update on it", func(
				ctx SpecContext,
			) {
				grantOn(
					ctx,
					outsider.ResourceID(),
					[]access.Action{access.ActionUpdate},
					channel.ResourceID(ch.Key()),
				)
				name := UniqueChannelName()
				Expect(dispatch(AuthedCtx(ctx, outsider), renameTo(name))).
					To(Equal(apichannel.DispatchResponse{}))
				Expect(retrieveChannel(ctx, ch.Key()).Handle).To(Equal(name))
			})
		})
	})
	Describe("Delete by path", func() {
		var (
			folder   group.Group
			inFolder channel.Channel
			kept     channel.Channel
			subject  user.User
			path     string
		)
		BeforeEach(func(ctx SpecContext) {
			folder = createChannelGroup(ctx, UniqueChannelName())
			inFolder = createChannel(ctx, telem.Float32T)
			putIn(ctx, folder, &inFolder)
			kept = createChannel(ctx, telem.Float32T)
			// A v0.62 store can hold one name in two folders.
			kept.Handle = inFolder.Handle
			Expect(gorp.WrapWriter[channel.Key, *channel.Channel](db).Set(ctx, &kept)).
				To(Succeed())
			subject = CreateUser(ctx, db, layer)
			path = folder.Name + "." + inFolder.Handle
			// Deleting a channel in a folder updates the folder.
			grantOn(
				ctx,
				subject.ResourceID(),
				[]access.Action{access.ActionUpdate},
				folder.ResourceID(),
			)
		})
		exists := func(ctx SpecContext, ch channel.Channel) bool {
			GinkgoHelper()
			return MustSucceed(channelSvc.NewRetrieve().
				Where(channel.MatchKeys(ch.Key())).
				Exists(ctx, db))
		}

		It("Should refuse a name that holds no channel and delete nothing", func(
			ctx SpecContext,
		) {
			missing := UniqueChannelName()
			Expect(deleteChannels(
				AuthedCtx(ctx, subject),
				apichannel.DeleteRequest{Names: []string{missing}},
			)).Error().To(And(
				MatchError(query.ErrNotFound),
				MatchError("channel "+missing+" does not exist"),
			))
			Expect(exists(ctx, inFolder)).To(BeTrue())
			Expect(exists(ctx, kept)).To(BeTrue())
		})

		It("Should delete only the channel at the path, not another of its name", func(
			ctx SpecContext,
		) {
			grantOn(
				ctx,
				subject.ResourceID(),
				[]access.Action{access.ActionDelete},
				channel.ResourceID(inFolder.Key()),
				channel.ResourceID(kept.Key()),
				folder.ResourceID(),
			)
			MustSucceed(deleteChannels(
				AuthedCtx(ctx, subject),
				apichannel.DeleteRequest{Names: []string{path}},
			))
			Expect(exists(ctx, inFolder)).To(BeFalse())
			Expect(exists(ctx, kept)).To(BeTrue())
		})

		It("Should delete through a folder the subject can delete but not retrieve",
			func(ctx SpecContext) {
				grantOn(
					ctx,
					subject.ResourceID(),
					[]access.Action{access.ActionDelete},
					channel.ResourceID(inFolder.Key()),
					folder.ResourceID(),
				)
				MustSucceed(deleteChannels(
					AuthedCtx(ctx, subject),
					apichannel.DeleteRequest{Names: []string{path}},
				))
				Expect(exists(ctx, inFolder)).To(BeFalse())
			})

		It("Should not find a channel behind a folder that the subject cannot act on",
			func(ctx SpecContext) {
				grantOn(
					ctx,
					subject.ResourceID(),
					[]access.Action{access.ActionDelete},
					channel.ResourceID(inFolder.Key()),
				)
				Expect(deleteChannels(
					AuthedCtx(ctx, subject),
					apichannel.DeleteRequest{Names: []string{path}},
				)).Error().To(MatchError(query.ErrNotFound))
				Expect(exists(ctx, inFolder)).To(BeTrue())
			})
	})

	Describe("LookUpToAct", func() {
		var (
			folder  group.Group
			ch      channel.Channel
			subject user.User
			path    string
		)
		BeforeEach(func(ctx SpecContext) {
			folder = createChannelGroup(ctx, UniqueChannelName())
			ch = createChannel(ctx, telem.Float32T)
			putIn(ctx, folder, &ch)
			subject = CreateUser(ctx, db, layer)
			path = folder.Name + "." + ch.Handle
		})
		// lookUp returns the keys of the channels at paths whose data the subject can
		// delete.
		lookUp := func(ctx SpecContext, paths ...string) (channel.Keys, error) {
			var keys channel.Keys
			err := db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				keys, err = apichannel.LookUpToAct(
					AuthedCtx(ctx, subject),
					tx,
					rbacSvc,
					channelSvc,
					access.ActionDelete,
					resource.TypeFramer,
					nil,
					paths,
				)
				return err
			})
			return keys, err
		}
		// grant grants onChannel on the resource of type typ that has the key of the
		// channel, and onFolder on the folder.
		grant := func(
			ctx SpecContext,
			onChannel access.Action,
			typ resource.Type,
			onFolder []access.Action,
		) {
			GinkgoHelper()
			grantOn(
				ctx,
				subject.ResourceID(),
				[]access.Action{onChannel},
				resource.ID{Type: typ, Key: ch.Key().String()},
			)
			if len(onFolder) > 0 {
				grantOn(ctx, subject.ResourceID(), onFolder, folder.ResourceID())
			}
		}

		It("Should return no keys for no paths", func(ctx SpecContext) {
			Expect(lookUp(ctx)).To(BeEmpty())
		})

		DescribeTable("Should find a channel that the subject can retrieve or act on",
			func(
				ctx SpecContext,
				onChannel access.Action,
				typ resource.Type,
				onFolder []access.Action,
			) {
				grant(ctx, onChannel, typ, onFolder)
				Expect(lookUp(ctx, path)).To(Equal(channel.Keys{ch.Key()}))
			},
			Entry(
				"retrieve on the channel and the folder",
				access.ActionRetrieve,
				resource.TypeChannel,
				[]access.Action{access.ActionRetrieve},
			),
			Entry(
				"the action on the object of the channel and on the folder",
				access.ActionDelete,
				resource.TypeFramer,
				[]access.Action{access.ActionDelete},
			),
		)

		DescribeTable("Should not find a channel that the subject cannot reach",
			func(
				ctx SpecContext,
				onChannel access.Action,
				typ resource.Type,
				onFolder []access.Action,
			) {
				grant(ctx, onChannel, typ, onFolder)
				Expect(lookUp(ctx, path)).Error().To(And(
					MatchError(query.ErrNotFound),
					MatchError("channel "+path+" does not exist"),
				))
			},
			Entry(
				"the action on the channel and not on its object",
				access.ActionDelete,
				resource.TypeChannel,
				[]access.Action{access.ActionRetrieve},
			),
			Entry(
				"no access to the folder",
				access.ActionRetrieve,
				resource.TypeChannel,
				nil,
			),
		)
	})

	Describe("EnforceData", func() {
		var (
			ch      channel.Channel
			subject user.User
		)
		BeforeEach(func(ctx SpecContext) {
			ch = createChannel(ctx, telem.Float32T)
			subject = CreateUser(ctx, db, layer)
		})
		enforce := func(ctx SpecContext, keys ...channel.Key) error {
			return apichannel.EnforceData(ctx, db, rbacSvc, subject.ResourceID(), keys)
		}
		data := func() resource.ID {
			return framer.ResourceIDs(channel.Keys{ch.Key()})[0]
		}
		retrieve := []access.Action{access.ActionRetrieve}

		It("Should pass no keys", func(ctx SpecContext) {
			Expect(enforce(ctx)).To(Succeed())
		})

		It("Should pass a subject that can retrieve the data", func(ctx SpecContext) {
			grantOn(ctx, subject.ResourceID(), retrieve, data())
			Expect(enforce(ctx, ch.Key())).To(Succeed())
		})

		It("Should name the data when the subject can retrieve only the channel", func(
			ctx SpecContext,
		) {
			grantOn(ctx, subject.ResourceID(), retrieve, channel.ResourceID(ch.Key()))
			Expect(enforce(ctx, ch.Key())).To(MatchError(
				access.Denied(subject.ResourceID(), access.ActionRetrieve, data()),
			))
		})

		It("Should name no record when the subject cannot retrieve the channel", func(
			ctx SpecContext,
		) {
			Expect(enforce(ctx, ch.Key())).To(hidden(subject.ResourceID()))
		})
	})

	Describe("Dispatch group move", func() {
		move := func(
			ctx SpecContext,
			g group.Group,
			ch channel.Channel,
		) (apichannel.DispatchResponse, error) {
			return dispatch(AuthedCtx(ctx, author), apichannel.DispatchRequest{
				Key: ch.Key(),
				Actions: []channel.Action{channel.NewSetAction(channel.SetPayload{
					Path:  []string{"group"},
					Value: g.Key.String(),
				})},
			})
		}
		It(
			"Should refuse a move without update on the destination group",
			func(ctx SpecContext) {
				ch := createChannel(ctx, telem.Float32T)
				g := createChannelGroup(ctx, "Set group denied")
				grantOn(
					ctx,
					author.ResourceID(),
					[]access.Action{access.ActionUpdate},
					channel.ResourceID(ch.Key()),
				)
				Expect(move(ctx, g, ch)).
					Error().
					To(deniedOn(author.ResourceID(), access.ActionUpdate, g.ResourceID()))
				Expect(retrieveChannel(ctx, ch.Key()).Group).To(BeNil())
			},
		)
		It(
			"Should refuse a move without update on the source group",
			func(ctx SpecContext) {
				ch := createChannel(ctx, telem.Float32T)
				from := createChannelGroup(ctx, "Set group source denied")
				putIn(ctx, from, &ch)
				to := createChannelGroup(ctx, "Set group destination granted")
				grantOn(
					ctx,
					author.ResourceID(),
					[]access.Action{access.ActionUpdate},
					channel.ResourceID(ch.Key()),
					to.ResourceID(),
				)
				Expect(move(ctx, to, ch)).Error().To(deniedOn(
					author.ResourceID(),
					access.ActionUpdate,
					from.ResourceID(),
				))
				Expect(retrieveChannel(ctx, ch.Key()).Group).To(Equal(&from.Key))
			},
		)
		It(
			"Should refuse a move without update on the channel",
			func(ctx SpecContext) {
				ch := createChannel(ctx, telem.Float32T)
				g := createChannelGroup(ctx, "Set group channel denied")
				grantOn(
					ctx,
					author.ResourceID(),
					[]access.Action{access.ActionUpdate},
					g.ResourceID(),
				)
				Expect(move(ctx, g, ch)).Error().To(deniedOn(
					author.ResourceID(),
					access.ActionUpdate,
					channel.ResourceID(ch.Key()),
				))
				Expect(retrieveChannel(ctx, ch.Key()).Group).To(BeNil())
			},
		)
		It(
			"Should move a channel with update on the channel and both groups",
			func(ctx SpecContext) {
				ch := createChannel(ctx, telem.Float32T)
				from := createChannelGroup(ctx, "Set group source granted")
				putIn(ctx, from, &ch)
				to := createChannelGroup(ctx, "Set group granted")
				grantOn(
					ctx,
					author.ResourceID(),
					[]access.Action{access.ActionUpdate},
					channel.ResourceID(ch.Key()),
					from.ResourceID(),
					to.ResourceID(),
				)
				MustSucceed(move(ctx, to, ch))
				Expect(retrieveChannel(ctx, ch.Key()).Group).To(Equal(&to.Key))
			},
		)
	})
	Describe("CountLimited", func() {
		var u user.User
		BeforeEach(func(ctx SpecContext) {
			u = CreateUser(ctx, db, layer)
		})
		It("Should refuse a subject that cannot retrieve every channel", func(
			ctx SpecContext,
		) {
			ch := createChannel(ctx, telem.Float32T)
			GrantRetrieve(ctx, db, layer, u, channel.ResourceID(ch.Key()))
			Expect(countLimited(AuthedCtx(ctx, u), apichannel.CountLimitedRequest{})).
				Error().To(MatchError(access.ErrDenied))
		})
		It("Should count a stored channel and leave out a virtual one", func(
			ctx SpecContext,
		) {
			GrantRetrieve(ctx, db, layer, u, resource.ID{Type: resource.TypeChannel})
			before := MustSucceed(
				countLimited(AuthedCtx(ctx, u), apichannel.CountLimitedRequest{}),
			)
			Expect(before.Count).To(Equal(channelSvc.CountLimited()))
			createChannel(ctx, telem.Float32T)
			createStored(ctx, telem.TimestampT)
			Expect(countLimited(AuthedCtx(ctx, u), apichannel.CountLimitedRequest{})).
				To(Equal(apichannel.CountLimitedResponse{Count: before.Count + 1}))
		})
	})
	Describe("CountWithin", func() {
		It("Should count what the subject can retrieve in each group", func(
			ctx SpecContext,
		) {
			open := createChannelGroup(ctx, "count_open")
			closed := createChannelGroup(ctx, "count_closed")
			groups := []group.Group{open, open, closed}
			chs := make([]channel.Channel, 0, len(groups))
			for i, g := range groups {
				chs = append(chs, channel.Channel{
					Name:     fmt.Sprintf("count_within_%d", i),
					DataType: telem.Float32T,
					Virtual:  true,
					Group:    &g.Key,
				})
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &chs)
			})).To(Succeed())
			req := apichannel.CountWithinRequest{
				Within: []group.Key{closed.Key, open.Key},
			}
			all := CreateUser(ctx, db, layer)
			GrantRetrieve(
				ctx,
				db,
				layer,
				all,
				resource.ID{Type: resource.TypeGroup},
				resource.ID{Type: resource.TypeChannel},
			)
			Expect(countWithin(AuthedCtx(ctx, all), req)).
				To(Equal(apichannel.CountWithinResponse{Counts: []uint32{1, 2}}))
			u := CreateUser(ctx, db, layer)
			GrantRetrieve(
				ctx,
				db,
				layer,
				u,
				group.ResourceID(open.Key),
				channel.ResourceID(chs[0].Key()),
				channel.ResourceID(chs[2].Key()),
			)
			Expect(countWithin(AuthedCtx(ctx, u), req)).
				To(Equal(apichannel.CountWithinResponse{Counts: []uint32{0, 1}}))
		})
	})
	Describe("RetrieveDataTypes", func() {
		It(
			"Should resolve the data types of the channels in key order",
			func(ctx SpecContext) {
				ch1 := createChannel(ctx, telem.Float32T)
				ch2 := createChannel(ctx, telem.Int64T)
				ch3 := createChannel(ctx, telem.Uint8T)
				Expect(apiSvc.RetrieveDataTypes(
					ctx, channel.Keys{ch1.Key(), ch2.Key(), ch3.Key()},
				)).To(Equal([]telem.DataType{telem.Float32T, telem.Int64T, telem.Uint8T}))
			},
		)

		It(
			"Should resolve a data type for each occurrence of a repeated key",
			func(ctx SpecContext) {
				ch1 := createChannel(ctx, telem.Float32T)
				ch2 := createChannel(ctx, telem.Int64T)
				Expect(apiSvc.RetrieveDataTypes(
					ctx, channel.Keys{ch1.Key(), ch2.Key(), ch1.Key()},
				)).To(Equal([]telem.DataType{
					telem.Float32T, telem.Int64T, telem.Float32T,
				}))
			},
		)

		It("Should resolve the data type of a single channel", func(ctx SpecContext) {
			ch := createChannel(ctx, telem.Float64T)
			Expect(apiSvc.RetrieveDataTypes(ctx, channel.Keys{ch.Key()})).
				To(Equal([]telem.DataType{telem.Float64T}))
		})

		It(
			"Should return an empty slice when no keys are provided",
			func(ctx SpecContext) {
				Expect(apiSvc.RetrieveDataTypes(ctx, channel.Keys{})).To(BeEmpty())
			},
		)

		It(
			"Should return a not found error when a key does not resolve to a channel",
			func(ctx SpecContext) {
				ch := createChannel(ctx, telem.Int32T)
				Expect(apiSvc.RetrieveDataTypes(
					ctx, channel.Keys{ch.Key(), channel.Key(999999)},
				)).Error().To(MatchError(query.ErrNotFound))
			},
		)
	})

	Describe("RetrieveName", func() {
		It("Should resolve the name of an existing channel", func(ctx SpecContext) {
			ch := createChannel(ctx, telem.Float32T)
			Expect(apiSvc.RetrieveName(ctx, ch.Key())).To(Equal(ch.Handle))
		})

		It(
			"Should return an empty string when no channel has the key",
			func(ctx SpecContext) {
				Expect(apiSvc.RetrieveName(ctx, channel.Key(999999))).To(BeEmpty())
			},
		)
	})

	Describe("Retrieve", func() {
		It("Should treat a missing key as a non-match", func(ctx SpecContext) {
			GrantRetrieve(
				ctx,
				db,
				layer,
				author,
				resource.ID{Type: resource.TypeChannel},
			)
			ch := createChannel(ctx, telem.Float32T)
			res := MustSucceed(retrieveChannels(
				AuthedCtx(ctx, author),
				apichannel.RetrieveRequest{
					Where: &channel.Where{
						Key: &filter.Set[channel.Key]{
							In: []channel.Key{ch.Key(), 999999},
						},
					},
				},
			))
			Expect(res.Channels).To(HaveLen(1))
			Expect(res.Channels[0].Key).To(Equal(ch.Key()))
		})

		It("Should return the channels of a name list in the order of the list", func(
			ctx SpecContext,
		) {
			GrantRetrieve(
				ctx,
				db,
				layer,
				author,
				resource.ID{Type: resource.TypeChannel},
			)
			prefix := "order" + rand.Text()
			a := createNamedChannel(ctx, prefix+"_a", telem.Float32T)
			b := createNamedChannel(ctx, prefix+"_b", telem.Float32T)
			c := createNamedChannel(ctx, prefix+"_c", telem.Float32T)
			names := []string{b.Handle, a.Handle, c.Handle}
			for range 30 {
				res := MustSucceed(retrieveChannels(
					AuthedCtx(ctx, author),
					apichannel.RetrieveRequest{
						Where: &channel.Where{Handle: &filter.String{In: names}},
					},
				))
				got := make([]string, len(res.Channels))
				for i, ch := range res.Channels {
					got[i] = ch.Handle
				}
				Expect(got).To(Equal(names))
			}
		})

		Describe("Access", func() {
			var (
				prefix           string
				reader           user.User
				allowed, blocked channel.Channel
			)
			BeforeEach(func(ctx SpecContext) {
				prefix = "access" + rand.Text()
				allowed = createNamedChannel(ctx, prefix+"_allowed", telem.Float32T)
				blocked = createNamedChannel(ctx, prefix+"_blocked", telem.Float32T)
				reader = CreateUser(ctx, db, layer)
				GrantRetrieve(ctx, db, layer, reader, allowed.ResourceID())
			})

			// denied matches the refusal of ch to the reader.
			denied := func(ch channel.Channel) types.GomegaMatcher {
				return deniedOn(
					reader.ResourceID(),
					access.ActionRetrieve,
					ch.ResourceID(),
				)
			}

			It("Should leave out the matches the subject cannot retrieve", func(
				ctx SpecContext,
			) {
				res := MustSucceed(retrieveChannels(
					AuthedCtx(ctx, reader),
					apichannel.RetrieveRequest{Where: &channel.Where{
						Handle: &filter.String{StartsWith: new(prefix)},
					}},
				))
				Expect(res.Channels).To(ConsistOf(HaveField("Key", allowed.Key())))
			})

			It(
				"Should leave out a channel that the subject cannot retrieve when an and "+
					"names it",
				func(ctx SpecContext) {
					res := MustSucceed(retrieveChannels(
						AuthedCtx(ctx, reader),
						apichannel.RetrieveRequest{
							Where: &channel.Where{And: []channel.Where{
								{
									Handle: &filter.String{
										In: []string{allowed.Handle, blocked.Handle},
									},
								},
								{Grouped: new(false)},
							}},
						},
					))
					Expect(res.Channels).To(ConsistOf(HaveField("Key", allowed.Key())))
				},
			)

			DescribeTable(
				"Should deny a channel that the subject names and cannot retrieve",
				func(ctx SpecContext, where func() channel.Where) {
					Expect(retrieveChannels(
						AuthedCtx(ctx, reader),
						apichannel.RetrieveRequest{Where: new(where())},
					)).Error().To(denied(blocked))
				},
				Entry("in a list of keys", func() channel.Where {
					return channel.Where{Key: &filter.Set[channel.Key]{
						In: []channel.Key{allowed.Key(), blocked.Key()},
					}}
				}),
				Entry("in a list of names", func() channel.Where {
					return channel.Where{Handle: &filter.String{
						In: []string{allowed.Handle, blocked.Handle},
					}}
				}),
				Entry("by its name", func() channel.Where {
					return channel.Where{
						Handle: &filter.String{Eq: new(blocked.Handle)},
					}
				}),
				Entry("by its name and a match that it passes", func() channel.Where {
					return channel.Where{
						Handle:  &filter.String{Eq: new(blocked.Handle)},
						Virtual: new(true),
					}
				}),
				Entry("by its path in an or of lookups", func() channel.Where {
					return channel.Where{Or: []channel.Where{
						{Key: &filter.Set[channel.Key]{Eq: new(allowed.Key())}},
						{Path: &filter.Set[string]{In: []string{blocked.Handle}}},
					}}
				}),
				Entry("by its key in an or of lookups", func() channel.Where {
					return channel.Where{Or: []channel.Where{
						{
							Key: &filter.Set[channel.Key]{
								In: []channel.Key{blocked.Key()},
							},
						},
						{Path: &filter.Set[string]{Eq: new(allowed.Handle)}},
					}}
				}),
			)

			It(
				"Should deny a channel in a folder that the subject can retrieve, by "+
					"path and by name",
				func(ctx SpecContext) {
					dir := createChannelGroup(ctx, UniqueChannelName())
					putIn(ctx, dir, &allowed, &blocked)
					GrantRetrieve(ctx, db, layer, reader, dir.ResourceID())
					Expect(retrieveChannels(
						AuthedCtx(ctx, reader),
						apichannel.RetrieveRequest{Where: &channel.Where{
							Handle: &filter.String{
								In: []string{allowed.Handle, blocked.Handle},
							},
						}},
					)).Error().To(denied(blocked))
					Expect(retrieveChannels(
						AuthedCtx(ctx, reader),
						apichannel.RetrieveRequest{Where: &channel.Where{
							Path: &filter.Set[string]{In: []string{
								dir.Name + "." + allowed.Handle,
								dir.Name + "." + blocked.Handle,
							}},
						}},
					)).Error().To(denied(blocked))
				},
			)

			DescribeTable(
				"Should apply the other matches to a channel named by name that the "+
					"subject can retrieve",
				func(ctx SpecContext, where channel.Where, returned bool) {
					where.Handle = &filter.String{Eq: new(allowed.Handle)}
					res := MustSucceed(retrieveChannels(
						AuthedCtx(ctx, reader),
						apichannel.RetrieveRequest{Where: &where},
					))
					if !returned {
						Expect(res.Channels).To(BeEmpty())
						return
					}
					Expect(res.Channels).To(ConsistOf(HaveField("Key", allowed.Key())))
				},
				Entry("no other match", channel.Where{}, true),
				Entry(
					"a match that it passes",
					channel.Where{Virtual: new(true)},
					true,
				),
				Entry(
					"a match that leaves it out",
					channel.Where{DataType: &filter.Set[telem.DataType]{
						In: []telem.DataType{telem.Int64T},
					}},
					false,
				),
			)

			DescribeTable(
				"Should leave out the matches that the subject cannot retrieve of an or "+
					"with a branch that is not a lookup",
				func(ctx SpecContext, branch func() channel.Where) {
					where := channel.Where{Or: []channel.Where{
						{Key: &filter.Set[channel.Key]{Eq: new(allowed.Key())}},
						branch(),
					}}
					res := MustSucceed(retrieveChannels(
						AuthedCtx(ctx, reader),
						apichannel.RetrieveRequest{Where: &where},
					))
					Expect(res.Channels).To(SatisfyAll(
						ContainElement(HaveField("Key", allowed.Key())),
						Not(ContainElement(HaveField("Key", blocked.Key()))),
					))
				},
				Entry("a name prefix", func() channel.Where {
					return channel.Where{
						Handle: &filter.String{StartsWith: new(prefix)},
					}
				}),
				Entry("a branch that matches every channel", func() channel.Where {
					return channel.Where{}
				}),
			)

			float32Only := func() *filter.Set[telem.DataType] {
				return &filter.Set[telem.DataType]{In: []telem.DataType{telem.Float32T}}
			}

			DescribeTable(
				"Should deny a channel that a lookup names and other matches leave out",
				func(
					ctx SpecContext,
					where func(other channel.Channel) *channel.Where,
				) {
					other := createNamedChannel(ctx, prefix+"_int", telem.Int64T)
					Expect(retrieveChannels(
						AuthedCtx(ctx, reader),
						apichannel.RetrieveRequest{Where: where(other)},
					)).Error().To(denied(other))
				},
				Entry(
					"by a name and a data type",
					func(other channel.Channel) *channel.Where {
						return &channel.Where{
							Handle:   &filter.String{Eq: new(other.Handle)},
							DataType: float32Only(),
						}
					},
				),
				Entry(
					"by a name in another case and a data type",
					func(other channel.Channel) *channel.Where {
						return &channel.Where{
							Handle: &filter.String{
								Eq:              new(strings.ToUpper(other.Handle)),
								CaseInsensitive: true,
							},
							DataType: float32Only(),
						}
					},
				),
				Entry(
					"by a name with its prefix and a data type",
					func(other channel.Channel) *channel.Where {
						return &channel.Where{
							Handle: &filter.String{
								Eq:         new(other.Handle),
								StartsWith: new(prefix),
							},
							DataType: float32Only(),
						}
					},
				),
				Entry(
					"by a path and a data type",
					func(other channel.Channel) *channel.Where {
						return &channel.Where{
							Path:     &filter.Set[string]{Eq: new(other.Handle)},
							DataType: float32Only(),
						}
					},
				),
				Entry(
					"by a name and another path",
					func(other channel.Channel) *channel.Where {
						return &channel.Where{
							Handle: &filter.String{Eq: new(other.Handle)},
							Path:   &filter.Set[string]{Eq: new(prefix + "_none")},
						}
					},
				),
				Entry(
					"by an or of lookups and a data type",
					func(other channel.Channel) *channel.Where {
						return &channel.Where{
							Or: []channel.Where{
								{Handle: &filter.String{Eq: new(other.Handle)}},
							},
							DataType: float32Only(),
						}
					},
				),
				Entry(
					"by a name beside an or of lookups",
					func(other channel.Channel) *channel.Where {
						return &channel.Where{
							Handle: &filter.String{Eq: new(other.Handle)},
							Or: []channel.Where{
								{Handle: &filter.String{Eq: new(prefix + "_none")}},
							},
						}
					},
				),
				Entry(
					"by a name beside an or with a branch that is not a lookup",
					func(other channel.Channel) *channel.Where {
						return &channel.Where{
							Handle: &filter.String{Eq: new(other.Handle)},
							Or: []channel.Where{
								{Handle: &filter.String{StartsWith: new(prefix)}},
							},
						}
					},
				),
				Entry(
					"by a key in a branch of an or that also names another channel",
					func(other channel.Channel) *channel.Where {
						return &channel.Where{Or: []channel.Where{{
							Key:    &filter.Set[channel.Key]{Eq: new(other.Key())},
							Handle: &filter.String{Eq: new(prefix + "_none")},
						}}}
					},
				),
			)

			DescribeTable(
				"Should deny a channel named by name whatever the search term, "+
					"cursor, or limit",
				func(ctx SpecContext, narrow func(req *apichannel.RetrieveRequest)) {
					req := apichannel.RetrieveRequest{Where: &channel.Where{
						Handle: &filter.String{Eq: new(blocked.Handle)},
					}}
					narrow(&req)
					Expect(retrieveChannels(
						AuthedCtx(ctx, reader),
						req,
					)).Error().To(denied(blocked))
				},
				Entry("a search term", func(req *apichannel.RetrieveRequest) {
					req.SearchTerm = "nomatch"
				}),
				Entry("a cursor past it", func(req *apichannel.RetrieveRequest) {
					req.After = &apichannel.Cursor{Key: blocked.Key()}
				}),
				Entry("a limit of zero", func(req *apichannel.RetrieveRequest) {
					req.Limit = new(uint32(0))
				}),
			)
		})

		It("Should return a path error for an invalid regex", func(ctx SpecContext) {
			Expect(retrieveChannels(
				AuthedCtx(ctx, author),
				apichannel.RetrieveRequest{
					Where: &channel.Where{Handle: &filter.String{Regex: new("(a")}},
				},
			)).Error().To(SatisfyAll(
				BeAssignableToTypeOf(validate.PathError{}),
				MatchError(
					"where.handle.regex: error parsing regexp: missing closing ): `(a`: validation error",
				),
			))
		})
	})
})

var _ = Describe("RetrieveRequest", func() {
	It("Should reject a request member that it does not declare", func() {
		var req apichannel.RetrieveRequest
		Expect(json.Unmarshal([]byte(`{"keys":[1]}`), &req)).To(SatisfyAll(
			BeAssignableToTypeOf(&json.SemanticError{}),
			MatchError(ContainSubstring(`unknown object member name "keys"`)),
		))
	})
})
