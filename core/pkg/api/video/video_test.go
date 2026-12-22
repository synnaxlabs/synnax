// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package video_test

import (
	"context"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/idempotency"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	apivideo "github.com/synnaxlabs/synnax/pkg/api/video"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/synnax/pkg/service/video"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// createChannel creates a virtual channel for a video view to show.
func createChannel(ctx SpecContext) channel.Channel {
	GinkgoHelper()
	ch := channel.Channel{
		Name:     "camera_" + strings.ReplaceAll(uuid.New().String(), "-", "_"),
		DataType: telem.Float64T,
		Virtual:  true,
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Channel.NewWriter(tx).Create(ctx, &ch)
	})).To(Succeed())
	return ch
}

var _ = Describe("Retrieve", func() {
	It("Should leave out the video views that the subject cannot retrieve", func(
		ctx SpecContext,
	) {
		u := newUser(ctx)
		granted := createVideo(ctx, "leave-out-granted")
		createVideo(ctx, "leave-out-denied")
		grant(ctx, access.ActionRetrieve, u.ResourceID(), granted.ResourceID())
		res := MustSucceed(retrieve(AuthedCtx(ctx, u), apivideo.RetrieveRequest{}))
		Expect(res.Videos).To(HaveExactElements(HaveField("Key", granted.Key)))
	})

	It("Should reject the request when retrieve is not granted on a match", func(
		ctx SpecContext,
	) {
		r := video.Video{Project: &proj.Key, Name: "unretrievable"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Video.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
		Expect(retrieve(AuthedCtx(ctx, author), apivideo.RetrieveRequest{
			Where: &video.Where{Key: &filter.Set[video.Key]{Eq: &r.Key}},
		})).Error().To(MatchError(access.ErrDenied))
	})
})

var _ = Describe("Create", func() {
	Describe("With an idempotency key", func() {
		var (
			u   user.User
			key string
		)
		BeforeEach(func(ctx SpecContext) {
			u = newCreator(ctx)
			grant(ctx, access.ActionRetrieve, u.ResourceID(), resource.ID{
				Type: resource.TypeVideo,
			})
			key = uuid.New().String()
		})
		send := func(ctx context.Context, name string) (apivideo.CreateResponse, error) {
			return create(KeyedCtx(AuthedCtx(ctx, u), key), apivideo.CreateRequest{
				Videos: []video.Video{{Name: name, Project: &proj.Key}},
			})
		}

		It("Should return the same video view for a retry", func(ctx SpecContext) {
			first := MustSucceed(send(ctx, key))
			second := MustSucceed(send(ctx, key))
			Expect(second.Videos).To(HaveLen(1))
			Expect(second.Videos[0].Key).To(Equal(first.Videos[0].Key))
			Expect(second.Videos[0].Name).To(Equal(key))
		})

		It("Should return a not found error for a deleted video view", func(
			ctx SpecContext,
		) {
			first := MustSucceed(send(ctx, key))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Video.NewWriter(tx).Delete(ctx, first.Videos[0].Key)
			})).To(Succeed())
			Expect(send(ctx, key)).Error().To(MatchError(query.ErrNotFound))
		})

		It("Should return a mismatch for another request", func(ctx SpecContext) {
			MustSucceed(send(ctx, key))
			Expect(send(ctx, "other")).Error().To(MatchError(idempotency.ErrMismatch))
		})
	})

	It("Should stamp the dispatch key onto the create broadcast", func(
		ctx SpecContext,
	) {
		u := newCreator(ctx)
		rec := &Recorder[video.Key, video.Action]{}
		DeferCleanup(svc.Video.Actions().OnChange(rec.Record))
		res := MustSucceed(create(AuthedCtx(ctx, u), apivideo.CreateRequest{
			Videos:      []video.Video{{Name: "broadcast", Project: &proj.Key}},
			DispatchKey: "dk-create",
		}))
		frames := rec.Snapshot()
		Expect(frames).To(HaveLen(1))
		Expect(frames[0].Key).To(Equal(res.Videos[0].Key))
		Expect(frames[0].DispatchKey).To(Equal("dk-create"))
	})
	It(
		"Should refuse the create without create on the video view",
		func(ctx SpecContext) {
			u := newUser(ctx)
			grant(
				ctx,
				access.ActionUpdate,
				u.ResourceID(),
				project.ResourceID(proj.Key),
			)
			v := video.Video{Key: uuid.New(), Name: "Denied", Project: &proj.Key}
			Expect(create(AuthedCtx(ctx, u), apivideo.CreateRequest{
				Videos: []video.Video{v},
			})).Error().To(Denied(u, access.ActionCreate, v.ResourceID()))
			Expect(svc.Video.NewRetrieve().
				Where(video.MatchKeys(v.Key)).
				Entry(&video.Video{}).
				Exec(ctx, db)).To(MatchError(query.ErrNotFound))
		},
	)
	It("Should refuse a video view whose key exists", func(ctx SpecContext) {
		u := newCreator(ctx)
		stored := createVideo(ctx, "Stored")
		Expect(create(AuthedCtx(ctx, u), apivideo.CreateRequest{
			Videos: []video.Video{
				{Key: stored.Key, Name: "Overwritten", Project: &proj.Key},
			},
		})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("video %s already exists", stored.Key)),
		))
		Expect(retrieveVideo(ctx, stored.Key).Name).To(Equal("Stored"))
	})
	It("Should require retrieve on the channel that the view shows", func(
		ctx SpecContext,
	) {
		u := newCreator(ctx)
		ch := createChannel(ctx)
		req := apivideo.CreateRequest{
			Videos: []video.Video{{
				Name:    "Displayed",
				Project: &proj.Key,
				Channel: new(ch.Key()),
			}},
		}
		Expect(create(AuthedCtx(ctx, u), req)).Error().
			To(Denied(u, access.ActionRetrieve, channel.ResourceID(ch.Key())))
		grant(ctx, access.ActionRetrieve, u.ResourceID(), channel.ResourceID(ch.Key()))
		MustSucceed(create(AuthedCtx(ctx, u), req))
	})
})

var _ = Describe("Delete", func() {
	var (
		u user.User
		v video.Video
	)
	BeforeEach(func(ctx SpecContext) {
		u = newUser(ctx)
		v = createVideo(ctx, "Deleted")
	})
	deleteAs := func(ctx SpecContext) (struct{}, error) {
		return del(AuthedCtx(ctx, u), apivideo.DeleteRequest{Keys: []video.Key{v.Key}})
	}
	videoID := func() resource.ID { return v.ResourceID() }
	projectID := func() resource.ID { return project.ResourceID(proj.Key) }
	DescribeTable(
		"Should refuse the delete and keep the video view",
		func(
			ctx SpecContext,
			granted access.Action,
			grantedOn func() resource.ID,
			refused access.Action,
			refusedOn func() resource.ID,
		) {
			grant(ctx, granted, u.ResourceID(), grantedOn())
			Expect(deleteAs(ctx)).Error().To(Denied(u, refused, refusedOn()))
			Expect(retrieveVideo(ctx, v.Key).Key).To(Equal(v.Key))
		},
		Entry(
			"without delete on the video view",
			access.ActionUpdate,
			projectID,
			access.ActionDelete,
			videoID,
		),
		Entry(
			"without update on its project",
			access.ActionDelete,
			videoID,
			access.ActionUpdate,
			projectID,
		),
	)
	It(
		"Should delete the video view with delete on it and update on its project",
		func(ctx SpecContext) {
			grant(ctx, access.ActionDelete, u.ResourceID(), videoID())
			grant(ctx, access.ActionUpdate, u.ResourceID(), projectID())
			MustSucceed(deleteAs(ctx))
			Expect(svc.Video.NewRetrieve().
				Where(video.MatchKeys(v.Key)).
				Entry(&video.Video{}).
				Exec(ctx, db)).To(MatchError(query.ErrNotFound))
		},
	)
})

var _ = Describe("Dispatch", func() {
	var (
		u user.User
		v video.Video
	)
	BeforeEach(func(ctx SpecContext) {
		u = newUser(ctx)
		v = createVideo(ctx, "Dispatched")
	})
	dispatchAs := func(ctx SpecContext, acts ...video.Action) (apivideo.DispatchResponse, error) {
		return dispatch(AuthedCtx(ctx, u), apivideo.DispatchRequest{
			Key:     v.Key,
			Actions: acts,
		})
	}
	rename := video.NewSetAction(
		video.SetPayload{Path: []string{"name"}, Value: "Renamed"},
	)
	It(
		"Should refuse a dispatch without update on the video view and write nothing",
		func(ctx SpecContext) {
			Expect(dispatchAs(ctx, rename)).Error().
				To(Denied(u, access.ActionUpdate, v.ResourceID()))
			Expect(retrieveVideo(ctx, v.Key).Name).To(Equal("Dispatched"))
		},
	)
	It("Should apply the actions with update on the video view", func(ctx SpecContext) {
		grant(ctx, access.ActionUpdate, u.ResourceID(), v.ResourceID())
		MustSucceed(dispatchAs(ctx, rename))
		Expect(retrieveVideo(ctx, v.Key).Name).To(Equal("Renamed"))
	})
	It("Should require retrieve on a channel that an action sets", func(
		ctx SpecContext,
	) {
		ch := createChannel(ctx)
		grant(ctx, access.ActionUpdate, u.ResourceID(), v.ResourceID())
		set := video.NewSetAction(video.SetPayload{
			Path: []string{"channel"}, Value: ch.Key(),
		})
		Expect(dispatchAs(ctx, set)).Error().
			To(Denied(u, access.ActionRetrieve, channel.ResourceID(ch.Key())))
		Expect(retrieveVideo(ctx, v.Key).Channel).To(BeNil())
		grant(ctx, access.ActionRetrieve, u.ResourceID(), channel.ResourceID(ch.Key()))
		MustSucceed(dispatchAs(ctx, set))
		Expect(retrieveVideo(ctx, v.Key).Channel).To(HaveValue(Equal(ch.Key())))
	})
})

// createGroup creates a group in the suite project.
func createGroup(ctx SpecContext, name string) group.Group {
	GinkgoHelper()
	g := group.Group{Name: name, Parent: new(project.ResourceID(proj.Key))}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Group.NewWriter(tx).Create(ctx, &g)
	})).To(Succeed())
	return g
}

func createVideo(ctx SpecContext, name string) video.Video {
	GinkgoHelper()
	v := video.Video{Project: &proj.Key, Name: name}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Video.NewWriter(tx).Create(ctx, &v)
	})).To(Succeed())
	return v
}

func retrieveVideo(ctx SpecContext, key video.Key) video.Video {
	GinkgoHelper()
	var v video.Video
	Expect(svc.Video.NewRetrieve().
		Where(video.MatchKeys(key)).
		Entry(&v).
		Exec(ctx, db)).To(Succeed())
	return v
}

var _ = Describe("Create in a group", func() {
	It(
		"Should refuse the create without update on the group",
		func(ctx SpecContext) {
			u := newCreator(ctx)
			g := createGroup(ctx, "Create denied")
			Expect(create(AuthedCtx(ctx, u), apivideo.CreateRequest{
				Videos: []video.Video{
					{Project: &proj.Key, Name: "Denied", Group: &g.Key},
				},
			})).Error().To(MatchError(access.ErrDenied))
		},
	)
	It("Should create the video view with update on the group", func(ctx SpecContext) {
		u := newCreator(ctx)
		g := createGroup(ctx, "Create granted")
		grant(ctx, access.ActionUpdate, u.ResourceID(), g.ResourceID())
		res := MustSucceed(create(AuthedCtx(ctx, u), apivideo.CreateRequest{
			Videos: []video.Video{{Project: &proj.Key, Name: "Granted", Group: &g.Key}},
		}))
		Expect(retrieveVideo(ctx, res.Videos[0].Key).Group).To(Equal(&g.Key))
	})
	Context("Under another project", func() {
		var (
			u    user.User
			dest project.Project
			g    group.Group
		)
		BeforeEach(func(ctx SpecContext) {
			u = newCreator(ctx)
			dest = project.Project{Name: "Create destination"}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Project.NewWriter(tx).Create(ctx, &dest)
			})).To(Succeed())
			g = group.Group{Name: "Create destination", Parent: new(dest.ResourceID())}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Group.NewWriter(tx).Create(ctx, &g)
			})).To(Succeed())
		})
		createIn := func(
			ctx SpecContext,
			carried *project.Key,
		) (apivideo.CreateResponse, error) {
			return create(AuthedCtx(ctx, u), apivideo.CreateRequest{
				Videos: []video.Video{
					{Project: carried, Name: "Elsewhere", Group: &g.Key},
				},
			})
		}
		DescribeTable(
			"Should refuse a create in a group without update on the group's project",
			func(ctx SpecContext, carried func() *project.Key) {
				grant(ctx, access.ActionUpdate, u.ResourceID(), g.ResourceID())
				Expect(
					createIn(ctx, carried()),
				).Error().
					To(MatchError(access.ErrDenied))
			},
			Entry(
				"with the project it carries",
				func() *project.Key { return &proj.Key },
			),
			Entry("with no project", func() *project.Key { return nil }),
		)
		It(
			"Should create the video view with update on the group's project",
			func(ctx SpecContext) {
				grant(
					ctx,
					access.ActionUpdate,
					u.ResourceID(),
					g.ResourceID(),
					dest.ResourceID(),
				)
				res := MustSucceed(createIn(ctx, nil))
				Expect(
					retrieveVideo(ctx, res.Videos[0].Key).Project,
				).To(Equal(&dest.Key))
			},
		)
	})
})

var _ = Describe("Create with an owner", func() {
	It("Should refuse the create without update on the owner", func(ctx SpecContext) {
		u := newUser(ctx)
		grant(
			ctx,
			access.ActionCreate,
			u.ResourceID(),
			resource.ID{Type: resource.TypeVideo},
		)
		Expect(create(AuthedCtx(ctx, u), apivideo.CreateRequest{
			Videos: []video.Video{{Project: &proj.Key, Name: "Denied"}},
		})).Error().To(MatchError(access.ErrDenied))
	})
})

var _ = Describe("Dispatch of a move", func() {
	var (
		u      user.User
		target video.Video
		g      group.Group
		dest   project.Project
		destG  group.Group
		rec    *Recorder[video.Key, video.Action]
	)
	BeforeEach(func(ctx SpecContext) {
		u = newUser(ctx)
		target = createVideo(ctx, "Moved")
		g = createGroup(ctx, "Source")
		dest = project.Project{Name: "Destination"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Project.NewWriter(tx).Create(ctx, &dest)
		})).To(Succeed())
		destG = group.Group{Name: "Destination", Parent: new(dest.ResourceID())}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Group.NewWriter(tx).Create(ctx, &destG)
		})).To(Succeed())
		rec = &Recorder[video.Key, video.Action]{}
	})
	setGroup := func(k group.Key) video.Action {
		return video.NewSetAction(video.SetPayload{Path: []string{"group"}, Value: k})
	}
	setProject := func(k project.Key) video.Action {
		return video.NewSetAction(video.SetPayload{Path: []string{"project"}, Value: k})
	}
	removeGroup := video.NewRemoveAction(video.RemovePayload{Key: "group"})
	// inGroup moves the video view into g.
	inGroup := func(ctx SpecContext) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := svc.Video.NewWriter(tx).Apply(ctx, target.Key, setGroup(g.Key))
			return err
		})).To(Succeed())
	}
	// moveAs grants u update on the video view and on objects, records the broadcasts
	// that
	// follow, and dispatches acts as u.
	moveAs := func(
		ctx SpecContext,
		acts []video.Action,
		objects ...resource.ID,
	) (apivideo.DispatchResponse, error) {
		GinkgoHelper()
		grant(
			ctx,
			access.ActionUpdate,
			u.ResourceID(),
			append(objects, target.ResourceID())...,
		)
		DeferCleanup(svc.Video.Actions().OnChange(rec.Record))
		return dispatch(AuthedCtx(ctx, u), apivideo.DispatchRequest{
			Key:         target.Key,
			DispatchKey: "dk-move",
			Actions:     acts,
		})
	}
	It("Should move the video view into a group", func(ctx SpecContext) {
		Expect(moveAs(ctx, []video.Action{setGroup(g.Key)}, g.ResourceID())).
			To(HaveField("Actions", BeEmpty()))
		Expect(retrieveVideo(ctx, target.Key).Group).To(Equal(&g.Key))
		Expect(rec.Snapshot()).To(HaveExactElements(SatisfyAll(
			HaveField("DispatchKey", "dk-move"),
			HaveField("Actions", []video.Action{setGroup(g.Key)}),
		)))
	})
	It(
		"Should move the video view into the project of a group in another project",
		func(ctx SpecContext) {
			res := MustSucceed(moveAs(
				ctx,
				[]video.Action{setGroup(destG.Key)},
				destG.ResourceID(),
				project.ResourceID(proj.Key),
				dest.ResourceID(),
			))
			Expect(res.Actions).To(Equal([]video.Action{setProject(dest.Key)}))
			moved := retrieveVideo(ctx, target.Key)
			Expect(moved.Group).To(Equal(&destG.Key))
			Expect(moved.Project).To(Equal(&dest.Key))
			Expect(rec.Snapshot()).To(HaveExactElements(HaveField(
				"Actions",
				[]video.Action{setGroup(destG.Key), setProject(dest.Key)},
			)))
		},
	)
	It("Should move the video view out of its group", func(ctx SpecContext) {
		inGroup(ctx)
		Expect(moveAs(ctx, []video.Action{removeGroup}, g.ResourceID())).
			To(HaveField("Actions", BeEmpty()))
		Expect(retrieveVideo(ctx, target.Key).Group).To(BeNil())
	})
	It("Should move the video view into another project", func(ctx SpecContext) {
		Expect(moveAs(
			ctx,
			[]video.Action{setProject(dest.Key)},
			project.ResourceID(proj.Key),
			dest.ResourceID(),
		)).To(HaveField("Actions", BeEmpty()))
		Expect(retrieveVideo(ctx, target.Key).Project).To(Equal(&dest.Key))
	})
	It(
		"Should move the video view out of its group when it moves into another project",
		func(ctx SpecContext) {
			inGroup(ctx)
			res := MustSucceed(moveAs(
				ctx,
				[]video.Action{setProject(dest.Key)},
				g.ResourceID(),
				project.ResourceID(proj.Key),
				dest.ResourceID(),
			))
			Expect(res.Actions).To(Equal([]video.Action{removeGroup}))
			moved := retrieveVideo(ctx, target.Key)
			Expect(moved.Group).To(BeNil())
			Expect(moved.Project).To(Equal(&dest.Key))
		},
	)
	It("Should refuse a move into a group that does not exist", func(ctx SpecContext) {
		missing := uuid.New()
		Expect(moveAs(ctx, []video.Action{setGroup(missing)})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("group: group %s does not exist", missing)),
		))
		Expect(retrieveVideo(ctx, target.Key).Group).To(BeNil())
		Expect(rec.Snapshot()).To(BeEmpty())
	})
	DescribeTable(
		"Should refuse a move without update on a record it changes",
		func(
			ctx SpecContext,
			grouped bool,
			move func() ([]video.Action, []resource.ID, resource.ID),
		) {
			if grouped {
				inGroup(ctx)
			}
			before := retrieveVideo(ctx, target.Key)
			acts, granted, refused := move()
			Expect(moveAs(ctx, acts, granted...)).Error().
				To(Denied(u, access.ActionUpdate, refused))
			Expect(retrieveVideo(ctx, target.Key)).To(Equal(before))
			Expect(rec.Snapshot()).To(BeEmpty())
		},
		Entry(
			"into a group without the group",
			false,
			func() ([]video.Action, []resource.ID, resource.ID) {
				return []video.Action{setGroup(g.Key)}, nil, g.ResourceID()
			},
		),
		Entry(
			"into a group of another project without that project",
			false,
			func() ([]video.Action, []resource.ID, resource.ID) {
				return []video.Action{setGroup(destG.Key)},
					[]resource.ID{destG.ResourceID(), project.ResourceID(proj.Key)},
					dest.ResourceID()
			},
		),
		Entry(
			"into a group of another project without the source project",
			false,
			func() ([]video.Action, []resource.ID, resource.ID) {
				return []video.Action{setGroup(destG.Key)},
					[]resource.ID{destG.ResourceID(), dest.ResourceID()},
					project.ResourceID(proj.Key)
			},
		),
		Entry(
			"into another project without that project",
			false,
			func() ([]video.Action, []resource.ID, resource.ID) {
				return []video.Action{setProject(dest.Key)},
					[]resource.ID{project.ResourceID(proj.Key)},
					dest.ResourceID()
			},
		),
		Entry(
			"into another project without the source project",
			false,
			func() ([]video.Action, []resource.ID, resource.ID) {
				return []video.Action{setProject(dest.Key)},
					[]resource.ID{dest.ResourceID()},
					project.ResourceID(proj.Key)
			},
		),
		Entry(
			"out of a group without the group",
			true,
			func() ([]video.Action, []resource.ID, resource.ID) {
				return []video.Action{setProject(dest.Key)},
					[]resource.ID{project.ResourceID(proj.Key), dest.ResourceID()},
					g.ResourceID()
			},
		),
	)
})
