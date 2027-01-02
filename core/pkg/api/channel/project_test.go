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
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Projects", func() {
	var (
		stand3, stand4       project.Project
		in3, in4, atFacility channel.Channel
		// path is held in both projects, and wide in the Core-wide part.
		path, wide string
		folders    []resource.ID
		subject    user.User
	)
	createProject := func(ctx SpecContext) project.Project {
		GinkgoHelper()
		p := project.Project{Key: uuid.New(), Name: UniqueChannelName()}
		Expect(gorp.WrapWriter[project.Key, *project.Project](db).Set(ctx, &p)).
			To(Succeed())
		return p
	}
	// createIn creates a channel in a new folder.
	createIn := func(
		ctx SpecContext,
		folder, name string,
		parent *resource.ID,
	) channel.Channel {
		GinkgoHelper()
		g := group.Group{Name: folder, Scope: resource.TypeChannel, Parent: parent}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return groupSvc.NewWriter(tx).Create(ctx, &g)
		})).To(Succeed())
		folders = append(folders, g.ResourceID())
		ch := channel.Channel{
			Handle: name, DataType: telem.Float32T, Virtual: true, Group: &g.Key,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	createSubject := func(ctx SpecContext) user.User {
		GinkgoHelper()
		return MustSucceed(rbactestutil.CreateUser(
			ctx, db, rbacSvc, userSvc, user.User{Name: uuid.New().String()},
		))
	}
	allow := func(ctx SpecContext, u user.User, a access.Action, ids ...resource.ID) {
		GinkgoHelper()
		grantOn(ctx, u.ResourceID(), []access.Action{a}, ids...)
	}
	BeforeEach(func(ctx SpecContext) {
		folders = nil
		stand3, stand4 = createProject(ctx), createProject(ctx)
		pressure, facility := UniqueChannelName(), UniqueChannelName()
		pt := UniqueChannelName()
		in3 = createIn(ctx, pressure, pt, new(stand3.ResourceID()))
		in4 = createIn(ctx, pressure, pt, new(stand4.ResourceID()))
		atFacility = createIn(ctx, facility, pt, nil)
		path, wide = pressure+"."+pt, facility+"."+pt
		subject = createSubject(ctx)
		allow(
			ctx,
			subject,
			access.ActionRetrieve,
			slices.Concat(folders, []resource.ID{
				stand3.ResourceID(),
				stand4.ResourceID(),
				{Type: resource.TypeChannel},
			})...,
		)
	})
	retrieve := func(
		ctx SpecContext,
		u user.User,
		in *project.Key,
		strict bool,
		paths ...string,
	) (apichannel.RetrieveResponse, error) {
		return retrieveChannels(AuthedCtx(ctx, u), apichannel.RetrieveRequest{
			Where:   &channel.Where{Path: &filter.Set[string]{In: paths}},
			Strict:  strict,
			Project: in,
		})
	}

	Describe("Retrieve", func() {
		DescribeTable("Should read each path in the project", func(
			ctx SpecContext,
			strict bool,
		) {
			Expect(keysOf(MustSucceed(
				retrieve(ctx, subject, &stand3.Key, strict, path, wide),
			))).To(ConsistOf(in3.Key(), atFacility.Key()))
			Expect(keysOf(MustSucceed(
				retrieve(ctx, subject, &stand4.Key, strict, path, wide),
			))).To(ConsistOf(in4.Key(), atFacility.Key()))
		},
			Entry("when the retrieve is strict", true),
			Entry("when the retrieve is not strict", false),
		)

		It("Should find a channel by its key whatever the project", func(
			ctx SpecContext,
		) {
			res := MustSucceed(retrieveChannels(
				AuthedCtx(ctx, subject),
				apichannel.RetrieveRequest{
					Where: &channel.Where{
						Key: &filter.Set[channel.Key]{Eq: new(in4.Key())},
					},
					Strict:  true,
					Project: &stand3.Key,
				},
			))
			Expect(keysOf(res)).To(Equal(channel.Keys{in4.Key()}))
		})

		It("Should refuse a strict path that two projects hold", func(ctx SpecContext) {
			Expect(retrieve(ctx, subject, nil, true, path)).Error().
				To(MatchError(query.ErrMultipleFound))
		})

		It("Should return each holder of a path when the retrieve is not strict", func(
			ctx SpecContext,
		) {
			Expect(keysOf(MustSucceed(retrieve(ctx, subject, nil, false, path)))).
				To(ConsistOf(in3.Key(), in4.Key()))
		})

		DescribeTable("Should refuse a project that does not exist", func(
			ctx SpecContext,
			strict bool,
		) {
			missing := uuid.New()
			Expect(retrieve(ctx, subject, &missing, strict, wide)).Error().To(And(
				MatchError(query.ErrNotFound),
				MatchError("project "+missing.String()+" not found"),
			))
		},
			Entry("when the retrieve is strict", true),
			Entry("when the retrieve is not strict", false),
		)

		It("Should refuse a project that the subject cannot retrieve as one that does "+
			"not exist", func(ctx SpecContext) {
			u := createSubject(ctx)
			allow(ctx, u, access.ActionRetrieve, folders...)
			allow(ctx, u, access.ActionRetrieve, channel.ResourceID(in3.Key()))
			Expect(retrieve(ctx, u, &stand3.Key, true, path)).Error().To(And(
				MatchError(query.ErrNotFound),
				MatchError("project "+stand3.Key.String()+" not found"),
			))
		})

		Describe("A path that two projects hold", func() {
			var u user.User
			BeforeEach(func(ctx SpecContext) {
				u = createSubject(ctx)
				allow(ctx, u, access.ActionRetrieve, folders...)
			})

			It("Should find the only channel that the subject can retrieve", func(
				ctx SpecContext,
			) {
				allow(ctx, u, access.ActionRetrieve, channel.ResourceID(in3.Key()))
				Expect(keysOf(MustSucceed(retrieve(ctx, u, nil, true, path)))).
					To(Equal(channel.Keys{in3.Key()}))
			})

			It("Should not deny a request for the channel that the subject cannot "+
				"retrieve when another path misses", func(ctx SpecContext) {
				allow(ctx, u, access.ActionRetrieve, channel.ResourceID(in3.Key()))
				missing := UniqueChannelName()
				Expect(retrieve(ctx, u, nil, true, path, missing)).Error().To(And(
					MatchError(query.ErrNotFound),
					MatchError("channel "+missing+" does not exist"),
				))
			})

			DescribeTable(
				"Should deny a subject that can retrieve neither channel",
				func(
					ctx SpecContext,
					strict bool,
				) {
					Expect(retrieve(ctx, u, nil, strict, path)).Error().
						To(MatchError(access.ErrDenied))
				},
				Entry("when the retrieve is strict", true),
				Entry("when the retrieve is not strict", false),
			)

			Describe("When the retrieve is not strict", func() {
				BeforeEach(func(ctx SpecContext) {
					allow(ctx, u, access.ActionRetrieve, channel.ResourceID(in3.Key()))
				})

				It(
					"Should leave out the channel that the subject cannot retrieve",
					func(
						ctx SpecContext,
					) {
						Expect(keysOf(MustSucceed(retrieve(ctx, u, nil, false, path)))).
							To(Equal(channel.Keys{in3.Key()}))
					},
				)

				It(
					"Should deny another path of the same list that finds no channel the "+
						"subject can retrieve",
					func(ctx SpecContext) {
						Expect(retrieve(ctx, u, nil, false, path, wide)).Error().To(And(
							MatchError(access.ErrDenied),
							MatchError(ContainSubstring(atFacility.Key().String())),
						))
					},
				)

				It("Should deny the hidden channel when a key names it", func(
					ctx SpecContext,
				) {
					Expect(retrieveChannels(
						AuthedCtx(ctx, u),
						apichannel.RetrieveRequest{Where: &channel.Where{
							Or: []channel.Where{
								{Path: &filter.Set[string]{Eq: &path}},
								{Key: &filter.Set[channel.Key]{Eq: new(in4.Key())}},
							},
						}},
					)).Error().To(And(
						MatchError(access.ErrDenied),
						MatchError(ContainSubstring(in4.Key().String())),
					))
				})
			})
		})

		It("Should return the project of each channel", func(ctx SpecContext) {
			res := MustSucceed(retrieve(ctx, subject, &stand3.Key, true, path, wide))
			Expect(res.Channels[0].Project).To(HaveValue(Equal(stand3.Key)))
			Expect(res.Channels[1].Project).To(BeNil())
		})

		It("Should match the channels of the given projects", func(ctx SpecContext) {
			Expect(keysOf(MustSucceed(retrieveChannels(
				AuthedCtx(ctx, subject),
				apichannel.RetrieveRequest{Where: &channel.Where{
					Projects: []project.Key{stand4.Key},
				}},
			)))).To(Equal(channel.Keys{in4.Key()}))
		})
	})

	Describe("Create", func() {
		create := func(
			ctx SpecContext,
			ch apichannel.Channel,
		) (apichannel.CreateResponse, error) {
			return createChannels(
				AuthedCtx(ctx, subject),
				apichannel.CreateRequest{Channels: []apichannel.Channel{ch}},
			)
		}
		BeforeEach(func(ctx SpecContext) {
			allow(
				ctx,
				subject,
				access.ActionCreate,
				resource.ID{Type: resource.TypeChannel},
			)
			allow(ctx, subject, access.ActionUpdate, stand3.ResourceID())
		})

		It("Should create a channel at the top of a project", func(ctx SpecContext) {
			name := UniqueChannelName()
			res := MustSucceed(create(ctx, apichannel.Channel{
				Handle:   name,
				DataType: telem.Float32T,
				Virtual:  true,
				Project:  &stand3.Key,
			}))
			Expect(res.Channels[0].Project).To(HaveValue(Equal(stand3.Key)))
			Expect(keysOf(MustSucceed(retrieve(
				ctx, subject, &stand3.Key, true, name,
			)))).To(Equal(channel.Keys{res.Channels[0].Key}))
			Expect(retrieve(ctx, subject, &stand4.Key, true, name)).Error().
				To(MatchError(query.ErrNotFound))
		})

		It("Should deny a create in a project that the subject cannot update", func(
			ctx SpecContext,
		) {
			name := UniqueChannelName()
			Expect(create(ctx, apichannel.Channel{
				Handle:   name,
				DataType: telem.Float32T,
				Virtual:  true,
				Project:  &stand4.Key,
			})).Error().To(And(
				MatchError(access.ErrDenied),
				MatchError(ContainSubstring(stand4.Key.String())),
			))
			Expect(channelSvc.NewRetrieve().
				Where(channel.MatchHandles(name)).
				Exists(ctx, db)).To(BeFalse())
		})
	})

	Describe("Dispatch", func() {
		It("Should deny a move into a project that the subject cannot update", func(
			ctx SpecContext,
		) {
			allow(ctx, subject, access.ActionUpdate, folders...)
			allow(ctx, subject, access.ActionUpdate,
				channel.ResourceID(in3.Key()), stand3.ResourceID())
			move := func() (apichannel.DispatchResponse, error) {
				return dispatch(AuthedCtx(ctx, subject), apichannel.DispatchRequest{
					Key: in3.Key(),
					Actions: []channel.Action{channel.NewSetAction(channel.SetPayload{
						Path: []string{"project"}, Value: stand4.Key,
					})},
				})
			}
			stored := func() channel.Channel {
				GinkgoHelper()
				var ch channel.Channel
				Expect(channelSvc.NewRetrieve().
					Where(channel.MatchKeys(in3.Key())).
					Entry(&ch).
					Exec(ctx, db)).To(Succeed())
				return ch
			}
			Expect(move()).Error().To(And(
				MatchError(access.ErrDenied),
				MatchError(ContainSubstring(stand4.Key.String())),
			))
			Expect(stored().Project).To(HaveValue(Equal(stand3.Key)))
			allow(ctx, subject, access.ActionUpdate, stand4.ResourceID())
			MustSucceed(move())
			Expect(stored().Project).To(HaveValue(Equal(stand4.Key)))
			Expect(stored().Group).To(BeNil())
		})
	})

	Describe("Delete", func() {
		exists := func(ctx SpecContext, ch channel.Channel) bool {
			GinkgoHelper()
			return MustSucceed(channelSvc.NewRetrieve().
				Where(channel.MatchKeys(ch.Key())).
				Exists(ctx, db))
		}
		BeforeEach(func(ctx SpecContext) {
			allow(ctx, subject, access.ActionUpdate, folders...)
			allow(ctx, subject, access.ActionUpdate, stand3.ResourceID())
			allow(ctx, subject, access.ActionDelete, channel.ResourceIDsFromChannels(
				[]channel.Channel{in3, in4, atFacility},
			)...)
		})
		del := func(
			ctx SpecContext,
			in *project.Key,
			names ...string,
		) (apichannel.DeleteResponse, error) {
			return deleteChannels(
				AuthedCtx(ctx, subject),
				apichannel.DeleteRequest{Names: names, Project: in},
			)
		}

		It("Should delete the channel at the path in the project and no other", func(
			ctx SpecContext,
		) {
			MustSucceed(del(ctx, &stand3.Key, path))
			Expect(exists(ctx, in3)).To(BeFalse())
			Expect(exists(ctx, in4)).To(BeTrue())
			Expect(exists(ctx, atFacility)).To(BeTrue())
		})

		It("Should deny a delete in a project that the subject cannot update", func(
			ctx SpecContext,
		) {
			Expect(del(ctx, &stand4.Key, path)).Error().To(And(
				MatchError(access.ErrDenied),
				MatchError(ContainSubstring(stand4.Key.String())),
			))
			Expect(exists(ctx, in4)).To(BeTrue())
		})

		It("Should refuse a path that two projects hold and delete nothing", func(
			ctx SpecContext,
		) {
			Expect(del(ctx, nil, path, wide)).Error().
				To(MatchError(query.ErrMultipleFound))
			Expect(exists(ctx, in3)).To(BeTrue())
			Expect(exists(ctx, in4)).To(BeTrue())
			Expect(exists(ctx, atFacility)).To(BeTrue())
		})

		It("Should refuse a project that does not exist and delete nothing", func(
			ctx SpecContext,
		) {
			missing := uuid.New()
			Expect(del(ctx, &missing, wide)).Error().To(And(
				MatchError(query.ErrNotFound),
				MatchError("project "+missing.String()+" not found"),
			))
			Expect(exists(ctx, atFacility)).To(BeTrue())
		})
	})
})
