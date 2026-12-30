// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package task_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/labjack"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Projects", Ordered, func() {
	var (
		db       *gorp.DB
		svc      *task.Service
		projects *project.Service
		groups   *group.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		env := racktestutil.OpenServices(ctx)
		db = env.DB
		projects = MustOpen(project.OpenService(ctx, project.ServiceConfig{DB: db}))
		groups = env.Group
		lj := MustOpen(labjack.OpenService(ctx, labjack.ServiceConfig{
			DB:     db,
			Status: env.Status,
			Scale:  MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db})),
		}))
		svc = MustOpen(task.OpenService(ctx, task.ServiceConfig{
			DB:      db,
			Rack:    env.Rack,
			Status:  env.Status,
			ImEx:    imex.NewService(),
			Configs: MustSucceed(config.NewRegistry(lj.Stores()...)),
		}))
	})
	createProject := func(ctx SpecContext) *project.Key {
		GinkgoHelper()
		p := project.Project{Name: uuid.New().String()}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return projects.NewWriter(tx).Create(ctx, &p)
		})).To(Succeed())
		return &p.Key
	}
	// newDraft returns a task on no rack in the project p.
	newDraft := func(name string, p *project.Key) task.Task {
		return task.Task{Name: name, Type: "labjack_read", Project: p}
	}
	create := func(ctx SpecContext, t *task.Task) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, t)
		})
	}
	stored := func(ctx SpecContext, key task.Key) task.Task {
		GinkgoHelper()
		var t task.Task
		Expect(svc.NewRetrieve().
			Where(task.MatchKeys(key)).
			Entry(&t).
			Exec(ctx, db)).To(Succeed())
		return t
	}

	It("Should store the project of a task", func(ctx SpecContext) {
		stand3 := createProject(ctx)
		t := newDraft("read_pressures", stand3)
		Expect(create(ctx, &t)).To(Succeed())
		Expect(stored(ctx, t.Key).Project).To(Equal(stand3))
	})

	It("Should refuse a task in a project that does not exist", func(
		ctx SpecContext,
	) {
		t := newDraft("read_pressures", new(uuid.New()))
		Expect(create(ctx, &t)).To(MatchError(ContainSubstring("project")))
	})

	It("Should move a task into a project and back", func(ctx SpecContext) {
		stand3 := createProject(ctx)
		t := newDraft("read_flows", nil)
		Expect(create(ctx, &t)).To(Succeed())
		apply := func(a task.Action) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.NewWriter(tx).Apply(ctx, t.Key, a)
				return err
			})).To(Succeed())
		}
		apply(task.NewSetAction(
			task.SetPayload{Path: []string{"project"}, Value: *stand3},
		))
		Expect(stored(ctx, t.Key).Project).To(Equal(stand3))
		apply(task.NewRemoveAction(task.RemovePayload{Key: "project"}))
		Expect(stored(ctx, t.Key).Project).To(BeNil())
	})

	Describe("The channel folder", func() {
		// newFolder returns a folder of channels in the project p, or a Core-wide one.
		newFolder := func(ctx SpecContext, p *project.Key) *group.Key {
			GinkgoHelper()
			g := group.Group{Name: uuid.New().String(), Scope: resource.TypeChannel}
			if p != nil {
				g.Parent = new(project.ResourceID(*p))
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groups.NewWriter(tx).Create(ctx, &g)
			})).To(Succeed())
			return &g.Key
		}
		apply := func(
			ctx SpecContext,
			key task.Key,
			acts ...task.Action,
		) ([]task.Action, error) {
			var added []task.Action
			err := db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				added, err = svc.NewWriter(tx).Apply(ctx, key, acts...)
				return err
			})
			return added, err
		}
		setTo := func(field string, value any) task.Action {
			return task.NewSetAction(
				task.SetPayload{Path: []string{field}, Value: value},
			)
		}
		refused := SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("channel_group: the folder belongs")),
		)

		It("Should refuse a folder of another project", func(ctx SpecContext) {
			stand3, stand4 := createProject(ctx), createProject(ctx)
			foreign := newFolder(ctx, stand4)
			t := newDraft("read_tanks", stand3)
			t.ChannelGroup = foreign
			Expect(create(ctx, &t)).To(refused)
			t.ChannelGroup = newFolder(ctx, stand3)
			Expect(create(ctx, &t)).To(Succeed())
			Expect(apply(ctx, t.Key, setTo("channel_group", *foreign))).
				Error().To(refused)
			Expect(stored(ctx, t.Key).ChannelGroup).To(Equal(t.ChannelGroup))
		})

		It("Should refuse a folder of a project for a Core-wide task", func(
			ctx SpecContext,
		) {
			t := newDraft("read_lines", nil)
			t.ChannelGroup = newFolder(ctx, createProject(ctx))
			Expect(create(ctx, &t)).To(refused)
		})

		It("Should refuse a move and a folder of the old project in one apply", func(
			ctx SpecContext,
		) {
			stand3, stand4 := createProject(ctx), createProject(ctx)
			t := newDraft("read_pumps", stand3)
			Expect(create(ctx, &t)).To(Succeed())
			Expect(apply(
				ctx,
				t.Key,
				setTo("project", *stand4),
				setTo("channel_group", *newFolder(ctx, stand3)),
			)).Error().To(refused)
		})

		It("Should clear the folder of the old project when the task moves", func(
			ctx SpecContext,
		) {
			stand3, stand4 := createProject(ctx), createProject(ctx)
			t := newDraft("read_feeds", stand3)
			t.ChannelGroup = newFolder(ctx, stand3)
			Expect(create(ctx, &t)).To(Succeed())
			added := MustSucceed(apply(ctx, t.Key, setTo("project", *stand4)))
			Expect(added).To(Equal([]task.Action{
				task.NewRemoveAction(task.RemovePayload{Key: "channel_group"}),
			}))
			Expect(stored(ctx, t.Key).ChannelGroup).To(BeNil())
		})

		It("Should keep a Core-wide folder when the task moves", func(
			ctx SpecContext,
		) {
			t := newDraft("read_vents", createProject(ctx))
			t.ChannelGroup = newFolder(ctx, nil)
			Expect(create(ctx, &t)).To(Succeed())
			Expect(apply(ctx, t.Key, setTo("project", *createProject(ctx)))).
				To(BeEmpty())
			Expect(stored(ctx, t.Key).ChannelGroup).To(Equal(t.ChannelGroup))
		})

		It("Should leave each task with no folder when the folder is deleted, and "+
			"send that", func(ctx SpecContext) {
			first, second := newDraft("read_drains", nil), newDraft("read_seals", nil)
			first.ChannelGroup = newFolder(ctx, nil)
			second.ChannelGroup = first.ChannelGroup
			Expect(create(ctx, &first)).To(Succeed())
			Expect(create(ctx, &second)).To(Succeed())
			heard := make(map[task.Key][]task.Action)
			DeferCleanup(svc.OnAction(func(
				_ context.Context,
				f actions.Scoped[task.Key, task.Action],
			) {
				heard[f.Key] = append(heard[f.Key], f.Actions...)
			}))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groups.NewWriter(tx).Delete(ctx, *first.ChannelGroup)
			})).To(Succeed())
			Expect(stored(ctx, first.Key).ChannelGroup).To(BeNil())
			Expect(stored(ctx, second.Key).ChannelGroup).To(BeNil())
			cleared := ContainElement(
				task.NewRemoveAction(task.RemovePayload{Key: "channel_group"}),
			)
			Expect(heard).To(HaveLen(2))
			Expect(heard).To(HaveKeyWithValue(first.Key, cleared))
			Expect(heard).To(HaveKeyWithValue(second.Key, cleared))
		})
	})

	Describe("An edit of the project and the config in one apply", func() {
		// moveAndEdit moves the task key to the project p and edits its sample rate.
		moveAndEdit := func(ctx SpecContext, key task.Key, p project.Key) error {
			return db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.NewWriter(tx).Apply(
					ctx,
					key,
					task.NewSetAction(
						task.SetPayload{Path: []string{"project"}, Value: p},
					),
					task.NewSetAction(task.SetPayload{
						Path:  []string{"config", "sample_rate"},
						Value: 25,
					}),
				)
				return err
			})
		}

		It("Should store both", func(ctx SpecContext) {
			stand3 := createProject(ctx)
			t := newDraft("read_levels", nil)
			Expect(create(ctx, &t)).To(Succeed())
			Expect(moveAndEdit(ctx, t.Key, *stand3)).To(Succeed())
			moved := stored(ctx, t.Key)
			Expect(moved.Project).To(Equal(stand3))
			Expect(moved.Config).
				To(HaveKeyWithValue("sample_rate", BeNumerically("==", 25)))
		})

		It("Should change neither when a task of the project has the name", func(
			ctx SpecContext,
		) {
			from, to := createProject(ctx), createProject(ctx)
			t, taken := newDraft("read_valves", from), newDraft("read_valves", to)
			Expect(create(ctx, &t)).To(Succeed())
			Expect(create(ctx, &taken)).To(Succeed())
			before := stored(ctx, t.Key)
			Expect(moveAndEdit(ctx, t.Key, *to)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(t.Name)),
			))
			Expect(stored(ctx, t.Key)).To(Equal(before))
		})
	})

	Describe("MatchProjects", func() {
		It("Should return only the tasks in the given projects", func(
			ctx SpecContext,
		) {
			stand3 := createProject(ctx)
			stand4 := createProject(ctx)
			own, other := newDraft("own", stand3), newDraft("other", stand4)
			wide := newDraft("wide", nil)
			for _, t := range []*task.Task{&own, &other, &wide} {
				Expect(create(ctx, t)).To(Succeed())
			}
			keys := func(f task.Filter) []task.Key {
				GinkgoHelper()
				var tasks []task.Task
				Expect(svc.NewRetrieve().Where(f).Entries(&tasks).Exec(ctx, db)).
					To(Succeed())
				out := make([]task.Key, len(tasks))
				for i, t := range tasks {
					out[i] = t.Key
				}
				return out
			}
			Expect(keys(task.MatchProjects(*stand3))).To(Equal([]task.Key{own.Key}))
			Expect(keys(task.MatchProjects(*stand3, *stand4))).
				To(ConsistOf(own.Key, other.Key))
		})
	})
})
