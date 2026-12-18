// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package tree_test

import (
	"context"
	"time"
	"unicode/utf8"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel/tree"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Text pass", Ordered, func() {
	var (
		layer *service.Layer
		db    *gorp.DB
		svc   *tree.Service
		proj  project.Project
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		layer = MustOpenContext(svclayer.Open(ctx, node))
		StartRun(layer.Arc.Run)
		svc = layer.Tree
		proj = project.Project{Name: "Text pass"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Project.NewWriter(tx).Create(ctx, &proj)
		})).To(Succeed())
	})

	createFolder := func(ctx SpecContext, name string, parent *group.Group) group.Group {
		GinkgoHelper()
		g := group.Group{Name: name, Scope: resource.TypeChannel}
		if parent != nil {
			g.Parent = new(parent.ResourceID())
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Group.NewWriter(tx).Create(ctx, &g)
		})).To(Succeed())
		return g
	}
	// spaced returns a folder name with a space, which Arc cannot read in a path.
	spaced := func() string { return "rig " + UniqueChannelName() }
	// createData creates an indexed data channel named name in the folder g, or at the
	// top for nil.
	createData := func(ctx SpecContext, name string, g *group.Group) channel.Channel {
		GinkgoHelper()
		idx := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		data := channel.Channel{Name: name, DataType: telem.Float32T}
		if g != nil {
			idx.Group, data.Group = &g.Key, &g.Key
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := layer.Channel.NewWriter(tx)
			if err := w.Create(ctx, &idx); err != nil {
				return err
			}
			data.LocalIndex = idx.LocalKey
			return w.Create(ctx, &data)
		})).To(Succeed())
		return data
	}
	createIn := func(ctx SpecContext, g *group.Group) channel.Channel {
		GinkgoHelper()
		return createData(ctx, UniqueChannelName(), g)
	}
	// createCalculation creates a calculation of expression whose output is at the top.
	createCalculation := func(
		ctx SpecContext,
		expression string,
	) calculation.Calculation {
		GinkgoHelper()
		calc := calculation.Calculation{Expression: expression}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := layer.Calculation.NewWriter(tx).CreateOutput(
				ctx,
				&calc,
				channel.Channel{Name: UniqueChannelName()},
			)
			return err
		})).To(Succeed())
		return calc
	}
	// deleteShown creates a channel in folder g, shows it in a schematic, and deletes
	// it, which leaves a tombstone of its path.
	deleteShown := func(ctx SpecContext, g group.Group) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
			Group:    &g.Key,
		}
		var value schematic.ValueNodeConfig
		value.SetDefaults()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.Channel.NewWriter(tx).Create(ctx, &ch); err != nil {
				return err
			}
			value.Channel = ch.Key()
			return layer.Schematic.NewWriter(tx).Create(ctx, &schematic.Schematic{
				Name:    "pid",
				Project: &proj.Key,
				Nodes: []schematic.Node{{
					Key:    "value",
					Config: schematic.NodeConfig{Variant: value},
				}},
			})
		})).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Delete(ctx, ch.Key(), false)
		})).To(Succeed())
		return ch
	}
	textArc := func(raw string) arc.Arc {
		return arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
			Name:   UniqueChannelName(),
			Source: arc.Source{Variant: arc.TextSource{Text: text.Text{Raw: raw}}},
		}}}
	}
	createArc := func(ctx SpecContext, raw string) resource.ID {
		GinkgoHelper()
		a := textArc(raw)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Arc.NewWriter(tx).Create(ctx, &a)
		})).To(Succeed())
		return a.ResourceID()
	}
	arcKey := func(id resource.ID) arc.Key {
		GinkgoHelper()
		return MustSucceed(arc.KeysFromResourceIDs([]resource.ID{id}))[0]
	}
	arcText := func(ctx SpecContext, id resource.ID) string {
		GinkgoHelper()
		src, ok := MustSucceed2(layer.Arc.ReadText(ctx, db, arcKey(id)))
		Expect(ok).To(BeTrue())
		return src
	}
	expression := func(ctx SpecContext, k calculation.Key) string {
		GinkgoHelper()
		src, ok := MustSucceed2(layer.Calculation.ReadText(ctx, db, k))
		Expect(ok).To(BeTrue())
		return src
	}
	// fn returns the text of an Arc function that returns body.
	fn := func(body string) string { return "func a() f64 {\n    return " + body + "\n}" }
	// fn32 returns the text of an Arc function that returns body as an f32, which
	// compiles for a channel of createIn.
	fn32 := func(body string) string {
		return "func a() f32 {\n    return " + body + "\n}"
	}
	updateText := func(id resource.ID, notes ...impact.Note) impact.Entry {
		return impact.Entry{Record: id, Effect: impact.EffectUpdateText, Notes: notes}
	}
	noted := func(id resource.ID, notes ...impact.Note) impact.Entry {
		return impact.Entry{Record: id, Effect: impact.EffectKeep, Notes: notes}
	}
	inTx := func(ctx SpecContext, f func(tx gorp.Tx) (impact.Plan, error)) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := f(tx)
			return err
		})
	}

	planDelete := func(ctx SpecContext, ch channel.Channel) impact.Plan {
		GinkgoHelper()
		return MustSucceed(layer.Impact.Plan(
			ctx,
			db,
			[]resource.ID{channel.ResourceID(ch.Key())},
			impact.PlanOptions{},
		))
	}
	move := func(ctx SpecContext, keys []channel.Key, to *group.Group) impact.Plan {
		GinkgoHelper()
		pass := MustSucceed(svc.PrepareMove(ctx, keys, &to.Key))
		planned := MustSucceed(
			svc.PlanMove(ctx, db, keys, &to.Key, pass, impact.PlanOptions{}),
		)
		Expect(inTx(ctx, func(tx gorp.Tx) (impact.Plan, error) {
			return svc.ApplyMove(ctx, tx, keys, &to.Key, pass, impact.ApplyOptions{
				Token: planned.Token,
			})
		})).To(Succeed())
		return planned
	}
	// readsOf returns the stored read list of the Arc id, which the resync after each
	// write sets.
	readsOf := func(ctx SpecContext, id resource.ID) func(Gomega) []channel.Key {
		return func(g Gomega) []channel.Key {
			var a arc.Arc
			g.Expect(layer.Arc.NewRetrieve().
				Where(arc.MatchKeys(arcKey(id))).
				Entry(&a).
				Exec(ctx, db)).To(Succeed())
			return a.Base().Reads
		}
	}
	// keep creates a channel at the top and an Arc that reads it bare, then moves the
	// channel into f. When Arc cannot read the path of f, the move keeps the bare name,
	// and the Arc's lists keep the channel for it.
	keep := func(ctx SpecContext, f group.Group) (channel.Channel, resource.ID) {
		GinkgoHelper()
		ch := createIn(ctx, nil)
		a := createArc(ctx, fn32(ch.Name))
		Eventually(readsOf(ctx, a)).Should(Equal([]channel.Key{ch.Key()}))
		move(ctx, []channel.Key{ch.Key()}, &f)
		return ch, a
	}
	// setText replaces the text of the Arc id with raw in tx.
	setText := func(ctx SpecContext, tx gorp.Tx, id resource.ID, raw string) error {
		return layer.Arc.NewWriter(tx).EditText(ctx, arcKey(id), []text.Edit{{
			End:  utf8.RuneCountInString(arcText(ctx, id)),
			Text: raw,
		}})
	}
	// scoped returns Arc text that holds name as a local variable in one function and
	// as a parameter in another, and with read, a bare read of the channel in a third.
	scoped := func(name string, read bool) string {
		src := "func a() f64 {\n    " + name + " := 1.0\n    return " + name + "\n}\n" +
			"func b(" + name + " f64) f64 {\n    return " + name + "\n}\n"
		if read {
			src += "func c() f32 {\n    return " + name + "\n}\n"
		}
		return src
	}

	Describe("Channel rename", func() {
		rename := func(ctx SpecContext, k channel.Key, name string) impact.Plan {
			GinkgoHelper()
			pass := MustSucceed(svc.PrepareRename(ctx, k, name))
			planned := MustSucceed(
				svc.PlanRename(ctx, db, k, name, pass, impact.PlanOptions{}),
			)
			Expect(inTx(ctx, func(tx gorp.Tx) (impact.Plan, error) {
				return svc.ApplyRename(ctx, tx, k, name, pass, impact.ApplyOptions{
					Token: planned.Token,
				})
			})).To(Succeed())
			return planned
		}

		DescribeTable("Should edit a bare or a dotted reference in an Arc and a "+
			"calculation", func(ctx SpecContext, dotted, prepared bool) {
			var f *group.Group
			ref := func(name string) string { return name }
			if dotted {
				g := createFolder(ctx, UniqueChannelName(), nil)
				f = &g
				ref = func(name string) string { return g.Name + "." + name }
			}
			ch := createIn(ctx, f)
			a := createArc(ctx, fn(ref(ch.Name)))
			calc := createCalculation(ctx, "return "+ref(ch.Name))
			name := UniqueChannelName()
			var pass *tree.TextPass
			if prepared {
				pass = MustSucceed(svc.PrepareRename(ctx, ch.Key(), name))
			}
			planned := MustSucceed(svc.PlanRename(
				ctx,
				db,
				ch.Key(),
				name,
				pass,
				impact.PlanOptions{},
			))
			Expect(planned.Entries).To(ConsistOf(
				updateText(a),
				updateText(calculation.ResourceID(calc.Key)),
			))
			Expect(inTx(ctx, func(tx gorp.Tx) (impact.Plan, error) {
				return svc.ApplyRename(
					ctx,
					tx,
					ch.Key(),
					name,
					pass,
					impact.ApplyOptions{
						Token: planned.Token,
					},
				)
			})).To(Succeed())
			Expect(arcText(ctx, a)).To(Equal(fn(ref(name))))
			Expect(expression(ctx, calc.Key)).To(Equal("return " + ref(name)))
		},
			Entry("a bare name of a top channel, prepared outside the write lock",
				false, true),
			Entry("a bare name of a top channel, planned under the write lock",
				false, false),
			Entry("a path, prepared outside the write lock", true, true),
			Entry("a path, planned under the write lock", true, false),
		)

		It("Should refuse a pick on a holder whose text it edits", func(
			ctx SpecContext,
		) {
			ch := createIn(ctx, nil)
			a := createArc(ctx, fn(ch.Name))
			name := UniqueChannelName()
			pass := MustSucceed(svc.PrepareRename(ctx, ch.Key(), name))
			planned := MustSucceed(svc.PlanRename(
				ctx,
				db,
				ch.Key(),
				name,
				pass,
				impact.PlanOptions{},
			))
			Expect(planned.Entries).To(ConsistOf(updateText(a)))
			picks := map[resource.ID]impact.Effect{a: impact.EffectKeep}
			refused := SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("entry "+a.String()+" cannot take keep")),
			)
			Expect(svc.PlanRename(ctx, db, ch.Key(), name, pass, impact.PlanOptions{
				Picks: picks,
			})).Error().To(refused)
			Expect(inTx(ctx, func(tx gorp.Tx) (impact.Plan, error) {
				return svc.ApplyRename(
					ctx,
					tx,
					ch.Key(),
					name,
					pass,
					impact.ApplyOptions{
						Token: planned.Token,
						Picks: picks,
					},
				)
			})).To(refused)
			Expect(arcText(ctx, a)).To(Equal(fn(ch.Name)))
		})

		It("Should edit text that does not parse by its tokens, with a note", func(
			ctx SpecContext,
		) {
			f := createFolder(ctx, UniqueChannelName(), nil)
			ch := createIn(ctx, &f)
			broken := "func a() f64 {\n    return " + f.Name + "." + ch.Name + " +\n"
			a := createArc(ctx, broken)
			name := UniqueChannelName()
			planned := rename(ctx, ch.Key(), name)
			Expect(planned.Entries).To(ConsistOf(updateText(a, impact.NoteUnparsed)))
			Expect(arcText(ctx, a)).
				To(Equal("func a() f64 {\n    return " + f.Name + "." + name + " +\n"))
		})

		It("Should note, and keep, a bare name that a rename in a folder whose path "+
			"Arc cannot read takes from the guard, with a top channel of the name",
			func(ctx SpecContext) {
				ch, a := keep(ctx, createFolder(ctx, spaced(), nil))
				createData(ctx, ch.Name, nil)
				planned := rename(ctx, ch.Key(), UniqueChannelName())
				Expect(planned.Entries).To(ConsistOf(
					noted(a, impact.NoteBareRebind, impact.NoteUnreadablePath),
				))
				Expect(arcText(ctx, a)).To(Equal(fn32(ch.Name)))
			})
	})

	Describe("Channel move", func() {
		It("Should edit a dotted reference and keep a bare one", func(ctx SpecContext) {
			f := createFolder(ctx, UniqueChannelName(), nil)
			g := createFolder(ctx, UniqueChannelName(), nil)
			ch := createIn(ctx, &f)
			a := createArc(ctx, fn(ch.Name+" + "+f.Name+"."+ch.Name))
			planned := move(ctx, []channel.Key{ch.Key()}, &g)
			Expect(planned.Entries).To(ConsistOf(updateText(a)))
			Expect(
				arcText(ctx, a),
			).To(Equal(fn(ch.Name + " + " + g.Name + "." + ch.Name)))
		})

		It("Should edit a bare name in an Arc to the path of a channel that leaves "+
			"the top", func(ctx SpecContext) {
			g := createFolder(ctx, UniqueChannelName(), nil)
			ch := createIn(ctx, nil)
			a := createArc(ctx, fn(ch.Name))
			planned := move(ctx, []channel.Key{ch.Key()}, &g)
			Expect(planned.Entries).To(ConsistOf(updateText(a)))
			Expect(arcText(ctx, a)).To(Equal(fn(g.Name + "." + ch.Name)))
		})

		It("Should edit a bare name in a calculation to the path of a channel that "+
			"leaves the top", func(ctx SpecContext) {
			g := createFolder(ctx, UniqueChannelName(), nil)
			ch := createIn(ctx, nil)
			calc := createCalculation(ctx, "return "+ch.Name)
			planned := move(ctx, []channel.Key{ch.Key()}, &g)
			Expect(planned.Entries).To(ConsistOf(
				updateText(calculation.ResourceID(calc.Key)),
			))
			Expect(
				expression(ctx, calc.Key),
			).To(Equal("return " + g.Name + "." + ch.Name))
		})

		It("Should edit a reference to the index that a calculation takes along", func(
			ctx SpecContext,
		) {
			f := createFolder(ctx, UniqueChannelName(), nil)
			g := createFolder(ctx, UniqueChannelName(), nil)
			calc := createCalculation(ctx, "return "+createIn(ctx, nil).Name)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).SetGroup(ctx, &f.Key, calc.Output)
			})).To(Succeed())
			var output, idx channel.Channel
			Expect(layer.Channel.NewRetrieve().
				Where(channel.MatchKeys(calc.Output)).
				Entry(&output).
				Exec(ctx, db)).To(Succeed())
			Expect(layer.Channel.NewRetrieve().
				Where(channel.MatchKeys(output.Index())).
				Entry(&idx).
				Exec(ctx, db)).To(Succeed())
			Expect(idx.Group).To(Equal(&f.Key))
			a := createArc(ctx, fn(f.Name+"."+idx.Name))
			planned := move(ctx, []channel.Key{calc.Output}, &g)
			Expect(planned.Entries).To(ConsistOf(updateText(a)))
			Expect(arcText(ctx, a)).To(Equal(fn(g.Name + "." + idx.Name)))
		})

		It("Should note, and keep, a bare name that a move into a folder whose path "+
			"Arc cannot read would edit, and refuse its next compile", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx, spaced(), nil)
			ch := createIn(ctx, nil)
			a := createArc(ctx, fn32(ch.Name))
			Eventually(readsOf(ctx, a)).Should(Equal([]channel.Key{ch.Key()}))
			planned := move(ctx, []channel.Key{ch.Key()}, &g)
			Expect(planned.Entries).To(ConsistOf(noted(a, impact.NoteUnreadablePath)))
			Expect(arcText(ctx, a)).To(Equal(fn32(ch.Name)))
			Expect(layer.Arc.CompileProgram(ctx, arcKey(a))).Error().To(MatchError(
				ContainSubstring(`"` + ch.Name + `" read a channel in a folder that ` +
					`Arc cannot read by its path`),
			))
		})

		It("Should edit a bare name that a folder Arc cannot read kept to the path "+
			"that a move gives it, and never bind a top channel of the name", func(
			ctx SpecContext,
		) {
			unreadable := createFolder(ctx, spaced(), nil)
			g := createFolder(ctx, UniqueChannelName(), nil)
			ch := createIn(ctx, nil)
			a := createArc(ctx, fn32(ch.Name))
			Eventually(readsOf(ctx, a)).Should(Equal([]channel.Key{ch.Key()}))
			move(ctx, []channel.Key{ch.Key()}, &unreadable)
			namesake := createData(ctx, ch.Name, nil)
			planned := move(ctx, []channel.Key{ch.Key()}, &g)
			Expect(planned.Entries).To(ConsistOf(updateText(a)))
			Expect(arcText(ctx, a)).To(Equal(fn32(g.Name + "." + ch.Name)))
			compiled := MustSucceed(layer.Arc.CompileProgram(ctx, arcKey(a)))
			Expect(compiled.Program.Functions).To(SatisfyAll(
				ContainElement(HaveField("Channels.Read", HaveKey(uint32(ch.Key())))),
				Not(ContainElement(
					HaveField("Channels.Read", HaveKey(uint32(namesake.Key()))),
				)),
			))
		})

		It("Should refuse a pick on a holder whose text it only notes", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx, spaced(), nil)
			ch := createIn(ctx, nil)
			a := createArc(ctx, fn(ch.Name))
			Expect(svc.PlanMove(
				ctx,
				db,
				[]channel.Key{ch.Key()},
				&g.Key,
				nil,
				impact.PlanOptions{
					Picks: map[resource.ID]impact.Effect{a: impact.EffectKeep},
				},
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("entry "+a.String()+" cannot take keep")),
			))
		})

		DescribeTable("Should note a bare name on a move only where Arc binds it to "+
			"the moved channel", func(
			ctx SpecContext,
			src func(string) string,
			notes bool,
		) {
			g := createFolder(ctx, spaced(), nil)
			ch := createIn(ctx, nil)
			a := createArc(ctx, src(ch.Name))
			planned := move(ctx, []channel.Key{ch.Key()}, &g)
			if notes {
				Expect(planned.Entries).To(ContainElement(SatisfyAll(
					HaveField("Record", a),
					HaveField("Notes", ContainElement(impact.NoteUnreadablePath)),
				)))
			} else {
				Expect(planned.Entries).ToNot(ContainElement(HaveField("Record", a)))
			}
		},
			Entry("a local, a parameter, and a bare read",
				func(name string) string { return scoped(name, true) }, true),
			Entry("only a local and a parameter",
				func(name string) string { return scoped(name, false) }, false),
			Entry("text that does not parse",
				func(name string) string { return "x := := " + name + " +" }, true),
		)
	})

	Describe("Channel dispatch", func() {
		rename := func(name string) channel.Action {
			return channel.NewRenameAction(channel.RenamePayload{Name: name})
		}
		setGroup := func(g group.Group) channel.Action {
			return channel.NewSetAction(channel.SetPayload{
				Path:  []string{"group"},
				Value: &g.Key,
			})
		}
		dispatch := func(
			ctx SpecContext,
			k channel.Key,
			prepared bool,
			acts ...channel.Action,
		) {
			GinkgoHelper()
			var pass *tree.TextPass
			if prepared {
				pass = MustSucceed(svc.PrepareDispatch(ctx, k, acts...))
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.Dispatch(ctx, tx, "", k, pass, acts...)
				return err
			})).To(Succeed())
		}

		DescribeTable("Should edit the text in an Arc and a calculation that names a "+
			"channel that it renames, moves, or both",
			func(ctx SpecContext, dotted, renamed, moved, prepared bool) {
				to := createFolder(ctx, UniqueChannelName(), nil)
				var from *group.Group
				path := ""
				if dotted {
					f := createFolder(ctx, UniqueChannelName(), nil)
					from, path = &f, f.Name+"."
				}
				ch := createIn(ctx, from)
				a := createArc(ctx, fn(path+ch.Name))
				calc := createCalculation(ctx, "return "+path+ch.Name)
				name := ch.Name
				var acts []channel.Action
				if renamed {
					name = UniqueChannelName()
					acts = append(acts, rename(name))
				}
				if moved {
					path = to.Name + "."
					acts = append(acts, setGroup(to))
				}
				dispatch(ctx, ch.Key(), prepared, acts...)
				Expect(arcText(ctx, a)).To(Equal(fn(path + name)))
				Expect(expression(ctx, calc.Key)).To(Equal("return " + path + name))
			},
			Entry("a rename, prepared outside the write lock",
				false, true, false, true),
			Entry("a rename, planned under the write lock",
				false, true, false, false),
			Entry("a move, prepared outside the write lock",
				false, false, true, true),
			Entry("a move, planned under the write lock",
				false, false, true, false),
			Entry("both, prepared outside the write lock",
				false, true, true, true),
			Entry("both, planned under the write lock",
				false, true, true, false),
			Entry("both, by a path, prepared outside the write lock",
				true, true, true, true),
			Entry("both, by a path, planned under the write lock",
				true, true, true, false),
		)

		It("Should prepare no pass for a channel that does not exist", func(
			ctx SpecContext,
		) {
			Expect(svc.PrepareDispatch(
				ctx,
				channel.Key(1<<30),
				rename(UniqueChannelName()),
			)).To(BeNil())
		})
	})

	Describe("Folder rename and move", func() {
		renameFolder := func(ctx SpecContext, g group.Group, name string) impact.Plan {
			GinkgoHelper()
			pass := MustSucceed(svc.PrepareRenameGroup(ctx, g.Key, name))
			planned := MustSucceed(
				svc.PlanRenameGroup(ctx, db, g.Key, name, pass, impact.PlanOptions{}),
			)
			Expect(inTx(ctx, func(tx gorp.Tx) (impact.Plan, error) {
				return svc.ApplyRenameGroup(
					ctx,
					tx,
					g.Key,
					name,
					pass,
					impact.ApplyOptions{
						Token: planned.Token,
					},
				)
			})).To(Succeed())
			return planned
		}

		It("Should edit a dotted reference below the folder and the path of a "+
			"tombstone in it, and no other reference", func(ctx SpecContext) {
			f := createFolder(ctx, UniqueChannelName(), nil)
			other := createFolder(ctx, UniqueChannelName(), nil)
			ch := createIn(ctx, &f)
			dead := deleteShown(ctx, f)
			outside := createIn(ctx, &other)
			body := func(dir string) string {
				return dir + "." + ch.Name + " + " + dir + "." + dead.Name + " + " +
					other.Name + "." + outside.Name
			}
			a := createArc(ctx, fn(body(f.Name)))
			name := UniqueChannelName()
			planned := renameFolder(ctx, f, name)
			Expect(planned.Entries).To(ContainElement(updateText(a)))
			Expect(arcText(ctx, a)).To(Equal(fn(body(name))))
		})

		It(
			"Should edit a dotted reference below a moved folder",
			func(ctx SpecContext) {
				f := createFolder(ctx, UniqueChannelName(), nil)
				to := createFolder(ctx, UniqueChannelName(), nil)
				ch := createIn(ctx, &f)
				a := createArc(ctx, fn(f.Name+"."+ch.Name))
				keys := []group.Key{f.Key}
				pass := MustSucceed(svc.PrepareMoveGroups(ctx, keys, &to.Key))
				planned := MustSucceed(
					svc.PlanMoveGroups(
						ctx,
						db,
						keys,
						&to.Key,
						pass,
						impact.PlanOptions{},
					),
				)
				Expect(planned.Entries).To(ConsistOf(updateText(a)))
				Expect(inTx(ctx, func(tx gorp.Tx) (impact.Plan, error) {
					return svc.ApplyMoveGroups(ctx, tx, keys, &to.Key, pass,
						impact.ApplyOptions{Token: planned.Token},
					)
				})).To(Succeed())
				Expect(arcText(ctx, a)).
					To(Equal(fn(to.Name + "." + f.Name + "." + ch.Name)))
			},
		)

		It("Should note, and keep, a path that Arc cannot read after the rename",
			func(ctx SpecContext) {
				f := createFolder(ctx, UniqueChannelName(), nil)
				ch := createIn(ctx, &f)
				body := f.Name + "." + ch.Name
				a := createArc(ctx, fn(body))
				planned := renameFolder(ctx, f, spaced())
				Expect(planned.Entries).To(ConsistOf(
					noted(a, impact.NoteUnreadablePath),
				))
				Expect(arcText(ctx, a)).To(Equal(fn(body)))
			},
		)

		It("Should edit a bare name that a folder Arc cannot read kept to the path "+
			"that a rename of the folder gives it, and never bind a top channel of "+
			"the name", func(ctx SpecContext) {
			u := createFolder(ctx, spaced(), nil)
			ch, a := keep(ctx, u)
			namesake := createData(ctx, ch.Name, nil)
			name := UniqueChannelName()
			planned := renameFolder(ctx, u, name)
			Expect(planned.Entries).To(ConsistOf(updateText(a)))
			Expect(arcText(ctx, a)).To(Equal(fn32(name + "." + ch.Name)))
			compiled := MustSucceed(layer.Arc.CompileProgram(ctx, arcKey(a)))
			Expect(compiled.Program.Functions).To(SatisfyAll(
				ContainElement(HaveField("Channels.Read", HaveKey(uint32(ch.Key())))),
				Not(ContainElement(
					HaveField("Channels.Read", HaveKey(uint32(namesake.Key()))),
				)),
			))
		})

		It("Should note, and keep, a bare name that a rename of its folder to "+
			"another name Arc cannot read would edit", func(ctx SpecContext) {
			u := createFolder(ctx, spaced(), nil)
			ch, a := keep(ctx, u)
			planned := renameFolder(ctx, u, spaced())
			Expect(planned.Entries).To(ConsistOf(noted(a, impact.NoteUnreadablePath)))
			Expect(arcText(ctx, a)).To(Equal(fn32(ch.Name)))
		})

		It("Should note, and keep, a bare name that a folder Arc cannot read kept "+
			"below a folder that a rename gives another path", func(ctx SpecContext) {
			f := createFolder(ctx, UniqueChannelName(), nil)
			ch, a := keep(ctx, createFolder(ctx, spaced(), &f))
			planned := renameFolder(ctx, f, UniqueChannelName())
			Expect(planned.Entries).To(ConsistOf(noted(a, impact.NoteUnreadablePath)))
			Expect(arcText(ctx, a)).To(Equal(fn32(ch.Name)))
		})

		It("Should edit a bare name that a folder Arc cannot read kept to the path "+
			"that a move of a folder below it gives it, and never bind a top "+
			"channel of the name", func(ctx SpecContext) {
			u := createFolder(ctx, spaced(), nil)
			f := createFolder(ctx, UniqueChannelName(), &u)
			to := createFolder(ctx, UniqueChannelName(), nil)
			ch, a := keep(ctx, f)
			namesake := createData(ctx, ch.Name, nil)
			keys := []group.Key{f.Key}
			pass := MustSucceed(svc.PrepareMoveGroups(ctx, keys, &to.Key))
			planned := MustSucceed(svc.PlanMoveGroups(
				ctx,
				db,
				keys,
				&to.Key,
				pass,
				impact.PlanOptions{},
			))
			Expect(planned.Entries).To(ConsistOf(updateText(a)))
			Expect(inTx(ctx, func(tx gorp.Tx) (impact.Plan, error) {
				return svc.ApplyMoveGroups(ctx, tx, keys, &to.Key, pass,
					impact.ApplyOptions{Token: planned.Token},
				)
			})).To(Succeed())
			Expect(arcText(ctx, a)).
				To(Equal(fn32(to.Name + "." + f.Name + "." + ch.Name)))
			compiled := MustSucceed(layer.Arc.CompileProgram(ctx, arcKey(a)))
			Expect(compiled.Program.Functions).To(SatisfyAll(
				ContainElement(HaveField("Channels.Read", HaveKey(uint32(ch.Key())))),
				Not(ContainElement(
					HaveField("Channels.Read", HaveKey(uint32(namesake.Key()))),
				)),
			))
		})

		It("Should leave a bare name that a folder Arc cannot read kept, with no "+
			"entry, when an ungroup puts its channel at the top", func(
			ctx SpecContext,
		) {
			u := createFolder(ctx, spaced(), nil)
			ch, a := keep(ctx, u)
			groups := []group.Key{u.Key}
			planned := MustSucceed(svc.PlanUngroup(ctx, db, groups, nil, nil))
			Expect(planned.Entries).ToNot(ContainElement(HaveField("Record", a)))
			Expect(inTx(ctx, func(tx gorp.Tx) (impact.Plan, error) {
				return svc.ApplyUngroup(ctx, tx, groups, nil, nil, planned.Token)
			})).To(Succeed())
			Expect(arcText(ctx, a)).To(Equal(fn32(ch.Name)))
			compiled := MustSucceed(layer.Arc.CompileProgram(ctx, arcKey(a)))
			Expect(compiled.Program.Functions).To(ContainElement(
				HaveField("Channels.Read", HaveKey(uint32(ch.Key()))),
			))
		})

		It("Should edit the text below a folder that a dispatch renames", func(
			ctx SpecContext,
		) {
			f := createFolder(ctx, UniqueChannelName(), nil)
			ch := createIn(ctx, &f)
			a := createArc(ctx, fn(f.Name+"."+ch.Name))
			name := UniqueChannelName()
			act := group.NewSetAction(group.SetPayload{
				Path:  []string{"name"},
				Value: name,
			})
			pass := MustSucceed(svc.PrepareDispatchGroup(ctx, f.Key, act))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.DispatchGroup(ctx, tx, "dk", f.Key, pass, act)
			})).To(Succeed())
			Expect(arcText(ctx, a)).To(Equal(fn(name + "." + ch.Name)))
		})

		// The Kelvin sign is not ASCII, so Arc cannot read it, but its NFC is "K".
		It("Should edit the text below a renamed folder to the name it stores in NFC",
			func(ctx SpecContext) {
				f := createFolder(ctx, UniqueChannelName(), nil)
				ch := createIn(ctx, &f)
				a := createArc(ctx, fn(f.Name+"."+ch.Name))
				name := "\u212A" + UniqueChannelName()
				planned := renameFolder(ctx, f, name)
				Expect(planned.Entries).To(ConsistOf(updateText(a)))
				Expect(arcText(ctx, a)).
					To(Equal(fn("K" + name[len("\u212A"):] + "." + ch.Name)))
			},
		)

		It("Should edit the text below a folder that a dispatch renames to the name "+
			"it stores in NFC", func(ctx SpecContext) {
			f := createFolder(ctx, UniqueChannelName(), nil)
			ch := createIn(ctx, &f)
			a := createArc(ctx, fn(f.Name+"."+ch.Name))
			name := "\u212A" + UniqueChannelName()
			act := group.NewSetAction(group.SetPayload{
				Path:  []string{"name"},
				Value: name,
			})
			pass := MustSucceed(svc.PrepareDispatchGroup(ctx, f.Key, act))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.DispatchGroup(ctx, tx, "dk", f.Key, pass, act)
			})).To(Succeed())
			Expect(arcText(ctx, a)).
				To(Equal(fn("K" + name[len("\u212A"):] + "." + ch.Name)))
		})
	})

	It("Should list no text entry for a folder delete, even when text names a "+
		"tombstone in the folder", func(ctx SpecContext) {
		f := createFolder(ctx, UniqueChannelName(), nil)
		dead := deleteShown(ctx, f)
		a := createArc(ctx, fn(f.Name+"."+dead.Name))
		planned := MustSucceed(svc.PlanDelete(ctx, db, []group.Key{f.Key}))
		Expect(planned.Entries).ToNot(BeEmpty())
		Expect(planned.Entries).ToNot(ContainElement(HaveField("Record", a)))
	})

	It("Should drop an ungrouped folder's segment with no choice, and leave the path "+
		"of a tombstone that drops", func(ctx SpecContext) {
		f := createFolder(ctx, UniqueChannelName(), nil)
		ch := createIn(ctx, &f)
		dead := deleteShown(ctx, f)
		createData(ctx, dead.Name, nil)
		a := createArc(ctx, fn(f.Name+"."+ch.Name+" + "+f.Name+"."+dead.Name))
		keys := []group.Key{f.Key}
		pass := MustSucceed(svc.PrepareUngroup(ctx, keys))
		planned := MustSucceed(svc.PlanUngroup(ctx, db, keys, pass, nil))
		Expect(planned.Entries).To(ContainElement(impact.Entry{
			Record: a,
			Effect: impact.EffectUpdateText,
		}))
		Expect(inTx(ctx, func(tx gorp.Tx) (impact.Plan, error) {
			return svc.ApplyUngroup(ctx, tx, keys, pass, nil, planned.Token)
		})).To(Succeed())
		Expect(
			arcText(ctx, a),
		).To(Equal(fn(ch.Name + " + " + f.Name + "." + dead.Name)))
	})

	DescribeTable("Should note a bare name of a deleted channel only when Arc cannot "+
		"read its path", func(ctx SpecContext, unreadable bool) {
		name := UniqueChannelName()
		if unreadable {
			name = spaced()
		}
		ch, a := keep(ctx, createFolder(ctx, name, nil))
		planned := MustSucceed(layer.Impact.Plan(
			ctx,
			db,
			[]resource.ID{channel.ResourceID(ch.Key())},
			impact.PlanOptions{},
		))
		if unreadable {
			Expect(planned.Entries).
				To(ContainElement(noted(a, impact.NoteBareRebind)))
		} else {
			Expect(planned.Entries).ToNot(ContainElement(HaveField("Record", a)))
		}
	},
		Entry("in a folder that Arc reads", false),
		Entry("in a folder whose name holds a space", true),
	)

	DescribeTable("Should note a bare name of a deleted channel only where Arc binds "+
		"it to the channel", func(
		ctx SpecContext,
		src func(string) string,
		notes bool,
	) {
		ch, a := keep(ctx, createFolder(ctx, spaced(), nil))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return setText(ctx, tx, a, src(ch.Name))
		})).To(Succeed())
		entries := planDelete(ctx, ch).Entries
		if notes {
			Expect(entries).To(ContainElement(noted(a, impact.NoteBareRebind)))
		} else {
			Expect(entries).ToNot(ContainElement(HaveField("Record", a)))
		}
	},
		Entry("a local, a parameter, and a bare read",
			func(name string) string { return scoped(name, true) }, true),
		Entry("only a local and a parameter",
			func(name string) string { return scoped(name, false) }, false),
		Entry("text that does not parse",
			func(name string) string { return "x := := " + name + " +" }, true),
	)

	It("Should note a calculation whose expression holds a bare name of a deleted "+
		"channel", func(ctx SpecContext) {
		f := createFolder(ctx, spaced(), nil)
		ch := createIn(ctx, nil)
		calc := createCalculation(ctx, "return "+ch.Name+" * 2")
		Expect(calc.Reads).To(Equal([]channel.Key{ch.Key()}))
		Expect(move(ctx, []channel.Key{ch.Key()}, &f).Entries).To(ContainElement(
			noted(calculation.ResourceID(calc.Key), impact.NoteUnreadablePath),
		))
		Expect(expression(ctx, calc.Key)).To(Equal("return " + ch.Name + " * 2"))
		Expect(planDelete(ctx, ch).Entries).To(ContainElement(
			noted(calculation.ResourceID(calc.Key), impact.NoteBareRebind),
		))
	})

	It("Should not note a calculation that the delete of its output removes", func(
		ctx SpecContext,
	) {
		f := createFolder(ctx, spaced(), nil)
		ch := createIn(ctx, nil)
		calc := createCalculation(ctx, "return "+ch.Name+" * 2")
		Expect(calc.Reads).To(Equal([]channel.Key{ch.Key()}))
		Expect(move(ctx, []channel.Key{ch.Key()}, &f).Entries).To(ContainElement(
			noted(calculation.ResourceID(calc.Key), impact.NoteUnreadablePath),
		))
		Expect(expression(ctx, calc.Key)).To(Equal("return " + ch.Name + " * 2"))
		planned := MustSucceed(layer.Impact.Plan(
			ctx,
			db,
			[]resource.ID{
				channel.ResourceID(ch.Key()),
				channel.ResourceID(calc.Output),
			},
			impact.PlanOptions{},
		))
		Expect(planned.Entries).ToNot(ContainElement(
			HaveField("Notes", ContainElement(impact.NoteBareRebind)),
		))
	})

	It("Should note a bare name of two deleted channels that share it", func(
		ctx SpecContext,
	) {
		lower, a := keep(ctx, createFolder(ctx, spaced(), nil))
		g := createFolder(ctx, spaced(), nil)
		higher := createIn(ctx, &g)
		// A v0.62 Core can store one name twice.
		higher.Name = lower.Name
		Expect(gorp.WrapWriter[channel.Key, *channel.Channel](db).Set(ctx, &higher)).
			To(Succeed())
		Expect(MustSucceed(layer.Impact.Plan(
			ctx,
			db,
			[]resource.ID{
				channel.ResourceID(lower.Key()),
				channel.ResourceID(higher.Key()),
			},
			impact.PlanOptions{},
		)).Entries).To(ContainElement(noted(a, impact.NoteBareRebind)))
	})

	It("Should note a bare name that the delete's own transaction wrote", func(
		ctx SpecContext,
	) {
		ch, a := keep(ctx, createFolder(ctx, spaced(), nil))
		// Text that does not parse keeps the lists and no longer names the channel.
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return setText(ctx, tx, a, "x := :=")
		})).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := setText(ctx, tx, a, fn32(ch.Name)); err != nil {
				return err
			}
			planned := MustSucceed(layer.Impact.Plan(
				ctx,
				tx,
				[]resource.ID{channel.ResourceID(ch.Key())},
				impact.PlanOptions{},
			))
			Expect(planned.Entries).
				To(ContainElement(noted(a, impact.NoteBareRebind)))
			return nil
		})).To(Succeed())
	})

	Describe("Check at apply", func() {
		It("Should fail the apply when a holder that names the channel is written "+
			"after the plan", func(ctx SpecContext) {
			f := createFolder(ctx, UniqueChannelName(), nil)
			ch := createIn(ctx, &f)
			a := createArc(ctx, fn(f.Name+"."+ch.Name))
			name := UniqueChannelName()
			pass := MustSucceed(svc.PrepareRename(ctx, ch.Key(), name))
			planned := MustSucceed(
				svc.PlanRename(ctx, db, ch.Key(), name, pass, impact.PlanOptions{}),
			)
			later := createArc(ctx, fn(f.Name+"."+ch.Name))
			err := inTx(ctx, func(tx gorp.Tx) (impact.Plan, error) {
				return svc.ApplyRename(
					ctx,
					tx,
					ch.Key(),
					name,
					pass,
					impact.ApplyOptions{
						Token: planned.Token,
					},
				)
			})
			changed := MustBeOK(errors.AsType[impact.PlanChangedError](err))
			Expect(changed.Plan.Entries).To(ConsistOf(updateText(a), updateText(later)))
			Expect(arcText(ctx, a)).To(Equal(fn(f.Name + "." + ch.Name)))
		})

		It("Should edit the new text of a holder written after the plan", func(
			ctx SpecContext,
		) {
			ch := createIn(ctx, nil)
			a := createArc(ctx, fn(ch.Name))
			name := UniqueChannelName()
			pass := MustSucceed(svc.PrepareRename(ctx, ch.Key(), name))
			planned := MustSucceed(
				svc.PlanRename(ctx, db, ch.Key(), name, pass, impact.PlanOptions{}),
			)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Arc.NewWriter(tx).EditText(ctx, arcKey(a), []text.Edit{
					{Start: 0, End: 0, Text: "// note\n"},
				})
			})).To(Succeed())
			Expect(inTx(ctx, func(tx gorp.Tx) (impact.Plan, error) {
				return svc.ApplyRename(
					ctx,
					tx,
					ch.Key(),
					name,
					pass,
					impact.ApplyOptions{
						Token: planned.Token,
					},
				)
			})).To(Succeed())
			Expect(arcText(ctx, a)).To(Equal("// note\n" + fn(name)))
		})

		It("Should plan again a holder whose channel lookups changed after the "+
			"prepare", func(ctx SpecContext) {
			f := createFolder(ctx, UniqueChannelName(), nil)
			later := UniqueChannelName()
			a := createArc(ctx, fn(f.Name+"."+later))
			name := UniqueChannelName()
			pass := MustSucceed(svc.PrepareRenameGroup(ctx, f.Key, name))
			createData(ctx, later, &f)
			planned := MustSucceed(
				svc.PlanRenameGroup(ctx, db, f.Key, name, pass, impact.PlanOptions{}),
			)
			Expect(planned.Entries).To(ConsistOf(updateText(a)))
		})
	})

	It("Should lex the committed text when a refresh starts during the commit", func(
		ctx SpecContext,
	) {
		ch := createIn(ctx, nil)
		a := textArc(fn(ch.Name))
		done := make(chan error, 1)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.Arc.NewWriter(tx).Create(ctx, &a); err != nil {
				return err
			}
			gorp.BeforeCommit(tx, func(context.Context) error {
				go func() { done <- svc.Refresh(ctx) }()
				Consistently(done).WithTimeout(50 * time.Millisecond).
					ShouldNot(Receive())
				return nil
			})
			return nil
		})).To(Succeed())
		Eventually(done).Should(Receive(BeNil()))
		name := UniqueChannelName()
		pass := MustSucceed(svc.PrepareRename(ctx, ch.Key(), name))
		Expect(MustSucceed(
			svc.PlanRename(ctx, db, ch.Key(), name, pass, impact.PlanOptions{}),
		).Entries).To(ConsistOf(updateText(a.ResourceID())))
	})
})
