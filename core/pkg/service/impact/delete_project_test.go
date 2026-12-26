// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package impact_test

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/directory"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Delete of a project", Ordered, func() {
	var (
		layer *service.Layer
		db    *gorp.DB
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		layer = MustOpenContext(svclayer.Open(ctx, node))
	})

	createProject := func(ctx SpecContext, name string) *project.Key {
		GinkgoHelper()
		p := project.Project{Name: name}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Project.NewWriter(tx).Create(ctx, &p)
		})).To(Succeed())
		return &p.Key
	}
	createProgram := func(ctx SpecContext, p *project.Key, name string) arc.Key {
		GinkgoHelper()
		a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
			Name:    name,
			Project: p,
			Source:  arc.Source{Variant: arc.TextSource{}},
		}}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Arc.NewWriter(tx).Create(ctx, &a)
		})).To(Succeed())
		return a.Base().Key
	}
	deploy := func(ctx SpecContext, key arc.Key) task.Key {
		GinkgoHelper()
		var tsk *task.Task
		Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			tsk, err = layer.Arc.NewWriter(tx).UpdateTask(
				ctx, key, arc.TaskUpdate{Rack: new(layer.Rack.EmbeddedKey)},
			)
			return err
		})).To(Succeed())
		return tsk.Key
	}
	rootDirectory := func(ctx SpecContext) directory.Key {
		GinkgoHelper()
		var root directory.Directory
		Expect(layer.Arc.NewDirectoryRetrieve().
			Where(directory.MatchNested(false)).
			Entry(&root).
			Exec(ctx, db)).To(Succeed())
		return root.Key
	}
	createDirectory := func(
		ctx SpecContext,
		parent directory.Key,
		p *project.Key,
		name string,
	) directory.Key {
		GinkgoHelper()
		d := directory.Directory{Name: name, Project: p}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Arc.NewWriter(tx).CreateDirectory(ctx, &d, parent)
		})).To(Succeed())
		return d.Key
	}
	createLog := func(ctx SpecContext, p *project.Key) log.Key {
		GinkgoHelper()
		l := defaults.Fill(log.Log{Name: "events", Project: p})
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Log.NewWriter(tx).Create(ctx, &l)
		})).To(Succeed())
		return l.Key
	}
	programExists := func(ctx SpecContext, key arc.Key) bool {
		GinkgoHelper()
		return MustSucceed(layer.Arc.NewRetrieve().
			Where(arc.MatchKeys(key)).
			Exists(ctx, db))
	}
	taskExists := func(ctx SpecContext, key task.Key) bool {
		GinkgoHelper()
		return MustSucceed(layer.Task.NewRetrieve().
			Where(task.MatchKeys(key)).
			Exists(ctx, db))
	}
	directoryExists := func(ctx SpecContext, key directory.Key) bool {
		GinkgoHelper()
		return MustSucceed(layer.Arc.NewDirectoryRetrieve().
			Where(directory.MatchKeys(key)).
			Exists(ctx, db))
	}
	projectExists := func(ctx SpecContext, key project.Key) bool {
		GinkgoHelper()
		return MustSucceed(layer.Project.NewRetrieve().
			Where(project.MatchKeys(key)).
			Exists(ctx, db))
	}
	apply := func(
		ctx SpecContext,
		record resource.ID,
		opts impact.ApplyOptions,
	) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := layer.Impact.Apply(ctx, tx, []resource.ID{record}, opts)
			return err
		})
	}
	effects := func(p impact.Plan) map[resource.ID]impact.Effect {
		out := make(map[resource.ID]impact.Effect, len(p.Entries))
		for _, e := range p.Entries {
			out[e.Record] = e.Effect
		}
		return out
	}

	It("Should list every record that the project takes with it", func(
		ctx SpecContext,
	) {
		stand3, stand4 := createProject(ctx, "stand_3"), createProject(ctx, "stand_4")
		program := createProgram(ctx, stand3, "pressure_interlock")
		tsk := deploy(ctx, program)
		dir := createDirectory(ctx, rootDirectory(ctx), stand3, "interlocks")
		events := createLog(ctx, stand3)
		createProgram(ctx, stand4, "pressure_interlock")
		plan := MustSucceed(layer.Impact.Plan(
			ctx,
			db,
			[]resource.ID{project.ResourceID(*stand3)},
			impact.PlanOptions{},
		))
		Expect(effects(plan)).To(SatisfyAll(
			HaveKeyWithValue(arc.ResourceID(program), impact.EffectCascade),
			HaveKeyWithValue(task.ResourceID(tsk), impact.EffectCascade),
			HaveKeyWithValue(directory.ResourceID(dir), impact.EffectCascade),
			HaveKeyWithValue(log.ResourceID(events), impact.EffectCascade),
			Not(HaveKey(project.ResourceID(*stand4))),
		))
		for _, e := range plan.Entries {
			Expect(e.Choices).To(BeEmpty())
		}
	})

	It("Should take the commit of the project with it", func(ctx SpecContext) {
		stand3, stand4 := createProject(ctx, "stand_3"), createProject(ctx, "stand_4")
		applied := commit.Commit{
			Project: stand3,
			Hash:    strings.Repeat("a", 40),
			Path:    "stands/stand_3",
		}
		other := commit.Commit{Project: stand4, Hash: strings.Repeat("b", 40)}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := layer.Commit.NewWriter(tx)
			return errors.Join(w.Set(ctx, &applied), w.Set(ctx, &other))
		})).To(Succeed())
		id := project.ResourceID(*stand3)
		plan := MustSucceed(layer.Impact.Plan(
			ctx, db, []resource.ID{id}, impact.PlanOptions{},
		))
		Expect(effects(plan)).To(SatisfyAll(
			HaveKeyWithValue(commit.ResourceID(applied.Key), impact.EffectCascade),
			Not(HaveKey(commit.ResourceID(other.Key))),
		))
		Expect(apply(ctx, id, impact.ApplyOptions{Token: plan.Token})).To(Succeed())
		var left []commit.Commit
		Expect(layer.Commit.NewRetrieve().Entries(&left).Exec(ctx, db)).To(Succeed())
		Expect(left).To(ConsistOf(other))
	})

	It("Should delete the programs and tasks of the project and no other", func(
		ctx SpecContext,
	) {
		stand3, stand4 := createProject(ctx, "stand_3"), createProject(ctx, "stand_4")
		program := createProgram(ctx, stand3, "pressure_interlock")
		tsk := deploy(ctx, program)
		other := createProgram(ctx, stand4, "pressure_interlock")
		otherTask := deploy(ctx, other)
		Expect(apply(ctx, project.ResourceID(*stand3), impact.ApplyOptions{})).
			To(Succeed())
		Expect(projectExists(ctx, *stand3)).To(BeFalse())
		Expect(programExists(ctx, program)).To(BeFalse())
		Expect(taskExists(ctx, tsk)).To(BeFalse())
		Expect(projectExists(ctx, *stand4)).To(BeTrue())
		Expect(programExists(ctx, other)).To(BeTrue())
		Expect(taskExists(ctx, otherTask)).To(BeTrue())
	})

	It("Should delete the directories of the project with what they hold", func(
		ctx SpecContext,
	) {
		stand3 := createProject(ctx, "stand_3")
		root := rootDirectory(ctx)
		outer := createDirectory(ctx, root, stand3, "interlocks")
		inner := createDirectory(ctx, outer, stand3, "valves")
		program := createProgram(ctx, stand3, "pressure_interlock")
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Arc.NewWriter(tx).Move(
				ctx, root, inner, arc.ResourceID(program),
			)
		})).To(Succeed())
		tsk := deploy(ctx, program)
		id := project.ResourceID(*stand3)
		plan := MustSucceed(layer.Impact.Plan(
			ctx, db, []resource.ID{id}, impact.PlanOptions{},
		))
		Expect(effects(plan)).To(SatisfyAll(
			HaveKeyWithValue(directory.ResourceID(outer), impact.EffectCascade),
			HaveKeyWithValue(directory.ResourceID(inner), impact.EffectCascade),
			HaveKeyWithValue(arc.ResourceID(program), impact.EffectCascade),
			HaveKeyWithValue(task.ResourceID(tsk), impact.EffectCascade),
			Not(ContainElement(impact.EffectRestrict)),
		))
		Expect(apply(ctx, id, impact.ApplyOptions{Token: plan.Token})).To(Succeed())
		Expect(projectExists(ctx, *stand3)).To(BeFalse())
		Expect(programExists(ctx, program)).To(BeFalse())
		Expect(taskExists(ctx, tsk)).To(BeFalse())
		Expect(directoryExists(ctx, outer)).To(BeFalse())
		Expect(directoryExists(ctx, inner)).To(BeFalse())
	})

	It("Should report the text of each program it deletes as changed", func(
		ctx SpecContext,
	) {
		stand3 := createProject(ctx, "stand_3")
		program := createProgram(ctx, stand3, "pressure_interlock")
		_, before := MustSucceed2(layer.Arc.TextWritten(ctx, db, 0))
		Expect(apply(ctx, project.ResourceID(*stand3), impact.ApplyOptions{})).
			To(Succeed())
		written, _ := MustSucceed2(layer.Arc.TextWritten(ctx, db, before))
		Expect(written).To(ContainElement(program))
	})

	It("Should apply the plan that its token names", func(ctx SpecContext) {
		stand3 := createProject(ctx, "stand_3")
		tsk := deploy(ctx, createProgram(ctx, stand3, "pressure_interlock"))
		id := project.ResourceID(*stand3)
		plan := MustSucceed(layer.Impact.Plan(
			ctx, db, []resource.ID{id}, impact.PlanOptions{},
		))
		Expect(apply(ctx, id, impact.ApplyOptions{Token: plan.Token})).To(Succeed())
		Expect(taskExists(ctx, tsk)).To(BeFalse())
	})

	It("Should refuse a token from before a program joined the project", func(
		ctx SpecContext,
	) {
		stand3 := createProject(ctx, "stand_3")
		id := project.ResourceID(*stand3)
		plan := MustSucceed(layer.Impact.Plan(
			ctx, db, []resource.ID{id}, impact.PlanOptions{},
		))
		program := createProgram(ctx, stand3, "pressure_interlock")
		Expect(apply(ctx, id, impact.ApplyOptions{Token: plan.Token})).
			To(BeAssignableToTypeOf(impact.PlanChangedError{}))
		Expect(programExists(ctx, program)).To(BeTrue())
	})

	It("Should list the tasks of the project among the records to stop", func(
		ctx SpecContext,
	) {
		stand3 := createProject(ctx, "stand_3")
		tsk := deploy(ctx, createProgram(ctx, stand3, "pressure_interlock"))
		Expect(layer.Impact.Stopping(
			ctx,
			db,
			[]resource.ID{project.ResourceID(*stand3)},
			impact.ApplyOptions{},
		)).To(Equal([]resource.ID{task.ResourceID(tsk)}))
	})

	It("Should plan nothing more for a project that holds nothing", func(
		ctx SpecContext,
	) {
		id := project.ResourceID(*createProject(ctx, "stand_3"))
		plan := MustSucceed(layer.Impact.Plan(
			ctx, db, []resource.ID{id}, impact.PlanOptions{},
		))
		Expect(plan.Entries).To(BeEmpty())
		Expect(apply(ctx, id, impact.ApplyOptions{})).To(Succeed())
	})

	Describe("A program", func() {
		It("Should refuse the delete while a task runs the program", func(
			ctx SpecContext,
		) {
			program := createProgram(ctx, nil, "purge")
			tsk := deploy(ctx, program)
			plan := MustSucceed(layer.Impact.Plan(
				ctx,
				db,
				[]resource.ID{arc.ResourceID(program)},
				impact.PlanOptions{},
			))
			Expect(effects(plan)).To(HaveKeyWithValue(
				task.ResourceID(tsk), impact.EffectRestrict,
			))
			Expect(apply(ctx, arc.ResourceID(program), impact.ApplyOptions{})).
				To(MatchError(ContainSubstring(tsk.String())))
			Expect(programExists(ctx, program)).To(BeTrue())
			Expect(taskExists(ctx, tsk)).To(BeTrue())
		})

		It("Should delete the program and the task that a pick deletes", func(
			ctx SpecContext,
		) {
			program := createProgram(ctx, nil, "vent")
			tsk := deploy(ctx, program)
			Expect(apply(ctx, arc.ResourceID(program), impact.ApplyOptions{
				Picks: picksOf(map[string]impact.Effect{
					task.ResourceID(tsk).String(): impact.EffectDelete,
				}),
			})).To(Succeed())
			Expect(programExists(ctx, program)).To(BeFalse())
			Expect(taskExists(ctx, tsk)).To(BeFalse())
		})
	})
})
