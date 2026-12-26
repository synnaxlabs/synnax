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
	"context"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/directory"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	modbustestutil "github.com/synnaxlabs/synnax/pkg/service/modbus/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// tombstoneKeys returns the key of each deleted channel that db keeps a tombstone of.
func tombstoneKeys(ctx context.Context, db *gorp.DB) []channel.Key {
	GinkgoHelper()
	var dead []channel.Tombstone
	Expect(gorp.BindValues(
		gorp.NewRetrieve[channel.Key, *channel.Tombstone](), &dead,
	).Exec(ctx, db)).To(Succeed())
	return lo.Map(dead, func(t channel.Tombstone, _ int) channel.Key { return t.Key })
}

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

	createProject := func(ctx SpecContext) *project.Key {
		GinkgoHelper()
		p := project.Project{Name: uuid.New().String()}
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
		stand3, stand4 := createProject(ctx), createProject(ctx)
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
			HaveKeyWithValue(applied.ResourceID(), impact.EffectCascade),
			Not(HaveKey(other.ResourceID())),
		))
		Expect(apply(ctx, id, impact.ApplyOptions{Token: plan.Token})).To(Succeed())
		var left []commit.Commit
		Expect(layer.Commit.NewRetrieve().Entries(&left).Exec(ctx, db)).To(Succeed())
		Expect(left).To(ConsistOf(other))
	})

	It("Should delete the programs and tasks of the project and no other", func(
		ctx SpecContext,
	) {
		stand3, stand4 := createProject(ctx), createProject(ctx)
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
		stand3 := createProject(ctx)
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
		stand3 := createProject(ctx)
		program := createProgram(ctx, stand3, "pressure_interlock")
		_, before := MustSucceed2(layer.Arc.TextWritten(ctx, db, 0))
		Expect(apply(ctx, project.ResourceID(*stand3), impact.ApplyOptions{})).
			To(Succeed())
		written, _ := MustSucceed2(layer.Arc.TextWritten(ctx, db, before))
		Expect(written).To(ContainElement(program))
	})

	It("Should apply the plan that its token names", func(ctx SpecContext) {
		stand3 := createProject(ctx)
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
		stand3 := createProject(ctx)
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
		stand3 := createProject(ctx)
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
		id := project.ResourceID(*createProject(ctx))
		plan := MustSucceed(layer.Impact.Plan(
			ctx, db, []resource.ID{id}, impact.PlanOptions{},
		))
		Expect(plan.Entries).To(BeEmpty())
		Expect(apply(ctx, id, impact.ApplyOptions{})).To(Succeed())
	})

	Describe("Channels", func() {
		createFolder := func(ctx SpecContext, name string, parent resource.ID) group.Group {
			GinkgoHelper()
			g := group.Group{Name: name, Scope: resource.TypeChannel, Parent: &parent}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Group.NewWriter(tx).Create(ctx, &g)
			})).To(Succeed())
			return g
		}
		create := func(ctx SpecContext, ch channel.Channel) channel.Channel {
			GinkgoHelper()
			ch.DataType = telem.Float32T
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			return ch
		}
		// show creates a log in the project p that shows ch.
		show := func(ctx SpecContext, p *project.Key, ch channel.Channel) log.Key {
			GinkgoHelper()
			l := defaults.Fill(log.Log{
				Name:     channeltestutil.UniqueChannelName(),
				Project:  p,
				Channels: []log.ChannelEntry{{Channel: ch.Key()}},
			})
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Log.NewWriter(tx).Create(ctx, &l)
			})).To(Succeed())
			return l.Key
		}
		// deleteShown creates ch, shows it in a log of the project p, and deletes it,
		// which leaves a tombstone of its path.
		deleteShown := func(
			ctx SpecContext,
			p *project.Key,
			ch channel.Channel,
		) channel.Channel {
			GinkgoHelper()
			ch = create(ctx, ch)
			show(ctx, p, ch)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Delete(ctx, ch.Key(), false)
			})).To(Succeed())
			Expect(tombstoneKeys(ctx, db)).To(ContainElement(ch.Key()))
			return ch
		}
		channelExists := func(ctx SpecContext, k channel.Key) bool {
			GinkgoHelper()
			return MustSucceed(layer.Channel.NewRetrieve().
				Where(channel.MatchKeys(k)).
				Exists(ctx, db))
		}

		It("Should delete a task of the project before the channel that it holds", func(
			ctx SpecContext,
		) {
			stand3 := createProject(ctx)
			held := create(ctx, channel.Channel{Name: "pt_01", Project: stand3})
			dev := modbustestutil.NewServer(layer.Rack.EmbeddedKey)
			tsk := modbustestutil.NewReadTask(dev.Key, held.Key())
			tsk.Project = stand3
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := layer.Modbus.Servers.NewWriter(tx).
					Create(ctx, &dev); err != nil {
					return err
				}
				return layer.Task.NewWriter(tx).Create(ctx, &tsk)
			})).To(Succeed())
			Expect(apply(ctx, project.ResourceID(*stand3), impact.ApplyOptions{})).
				To(Succeed())
			Expect(taskExists(ctx, tsk.Key)).To(BeFalse())
			Expect(channelExists(ctx, held.Key())).To(BeFalse())
		})

		DescribeTable(
			"Should delete the channels, folders, and tombstones of the project",
			func(ctx SpecContext, planned bool) {
				stand3 := createProject(ctx)
				stand4 := createProject(ctx)
				id := project.ResourceID(*stand3)
				outer := createFolder(ctx, "pressure", id)
				inner := createFolder(ctx, "tank", outer.ResourceID())
				held := create(ctx, channel.Channel{Name: "pt_01", Group: &inner.Key})
				shown := show(ctx, stand4, held)
				top := create(ctx, channel.Channel{Name: "pt_02", Project: stand3})
				deadIn := deleteShown(
					ctx, stand4, channel.Channel{Name: "pt_03", Group: &inner.Key},
				)
				deadTop := deleteShown(
					ctx, stand4, channel.Channel{Name: "pt_04", Project: stand3},
				)
				other := create(ctx, channel.Channel{Name: "pt_02", Project: stand4})
				var opts impact.ApplyOptions
				if planned {
					plan := MustSucceed(layer.Impact.Plan(
						ctx, db, []resource.ID{id}, impact.PlanOptions{},
					))
					Expect(effects(plan)).To(SatisfyAll(
						HaveKeyWithValue(held.ResourceID(), impact.EffectCascade),
						HaveKeyWithValue(top.ResourceID(), impact.EffectCascade),
						HaveKeyWithValue(outer.ResourceID(), impact.EffectCascade),
						HaveKeyWithValue(inner.ResourceID(), impact.EffectCascade),
						Not(ContainElement(impact.EffectRestrict)),
						Not(HaveKey(other.ResourceID())),
					))
					Expect(plan.Entries).To(ContainElements(
						impact.Entry{
							Record: deadIn.ResourceID(),
							Effect: impact.EffectDelete,
							Path:   new("pressure.tank.pt_03"),
						},
						impact.Entry{
							Record: deadTop.ResourceID(),
							Effect: impact.EffectDelete,
							Path:   new("pt_04"),
						},
					))
					opts.Token = plan.Token
				}
				Expect(apply(ctx, id, opts)).To(Succeed())
				Expect(projectExists(ctx, *stand3)).To(BeFalse())
				Expect(channelExists(ctx, held.Key())).To(BeFalse())
				Expect(channelExists(ctx, top.Key())).To(BeFalse())
				Expect(channelExists(ctx, other.Key())).To(BeTrue())
				Expect(MustSucceed(layer.Group.NewRetrieve().
					Where(group.MatchKeys(outer.Key, inner.Key)).
					Count(ctx, db))).To(BeZero())
				Expect(tombstoneKeys(ctx, db)).ToNot(ContainElement(
					BeElementOf(held.Key(), deadIn.Key(), deadTop.Key()),
				))
				// The log of the other project keeps its link and shows a deleted
				// channel.
				var l log.Log
				Expect(layer.Log.NewRetrieve().
					Where(log.MatchKeys(shown)).
					Entry(&l).
					Exec(ctx, db)).To(Succeed())
				Expect(l.Channels).
					To(ConsistOf(HaveField("Channel", Equal(held.Key()))))
			},
			Entry("with the token of a plan", true),
			Entry("with no plan", false),
		)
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
