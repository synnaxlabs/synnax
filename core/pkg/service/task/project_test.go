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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/labjack"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Projects", Ordered, func() {
	var (
		db       *gorp.DB
		svc      *task.Service
		projects *project.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		env := racktestutil.OpenServices(ctx)
		db = env.DB
		projects = MustOpen(project.OpenService(ctx, project.ServiceConfig{DB: db}))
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
