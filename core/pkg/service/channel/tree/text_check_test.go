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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	. "github.com/synnaxlabs/synnax/pkg/service/arc/testutil"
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
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: text pass", Ordered, func() {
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
		proj = project.Project{Name: "Check text pass"}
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
	createIn := func(ctx SpecContext, g *group.Group) channel.Channel {
		GinkgoHelper()
		idx := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		data := channel.Channel{Name: UniqueChannelName(), DataType: telem.Float32T}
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
	setExpression := func(
		ctx SpecContext,
		tx gorp.Tx,
		k calculation.Key,
		expression string,
	) error {
		_, err := layer.Calculation.NewWriter(tx).Apply(
			ctx,
			k,
			calculation.NewSetExpressionAction(calculation.SetExpressionPayload{
				Expression: expression,
			}),
		)
		return err
	}
	// deleteShownNamed creates a channel named name in folder g, shows it in a
	// schematic, and deletes it, which leaves a tombstone of its path.
	deleteShownNamed := func(ctx SpecContext, g group.Group, name string) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     name,
			DataType: telem.Float32T,
			Virtual:  true,
			Group:    &g.Key,
		}
		var value schematic.ReadoutNodeConfig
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
	deleteShown := func(ctx SpecContext, g group.Group) channel.Channel {
		GinkgoHelper()
		return deleteShownNamed(ctx, g, UniqueChannelName())
	}
	textSource := func(raw string) arc.Source {
		return arc.Source{Variant: arc.TextSource{Text: text.Text{Raw: raw}}}
	}
	textArc := func(raw string) arc.Arc {
		return arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
			Name:   UniqueChannelName(),
			Source: textSource(raw),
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
	retrieveChannel := func(ctx SpecContext, k channel.Key) channel.Channel {
		GinkgoHelper()
		var ch channel.Channel
		Expect(layer.Channel.NewRetrieve().
			Where(channel.MatchKeys(k)).
			Entry(&ch).
			Exec(ctx, db)).To(Succeed())
		return ch
	}
	fn := func(body string) string { return "func a() f64 {\n    return " + body + "\n}" }
	renameAct := func(name string) group.Action {
		return group.NewSetAction(group.SetPayload{Path: []string{"name"}, Value: name})
	}

	Describe("A transaction that writes text and then changes a path", func() {
		It("Should edit an Arc that the transaction created before a folder "+
			"dispatch renames its folder", func(ctx SpecContext) {
			f := createFolder(ctx, UniqueChannelName(), nil)
			ch := createIn(ctx, &f)
			a := textArc(fn(f.Name + "." + ch.Name))
			name := UniqueChannelName()
			Expect(svc.Refresh(ctx)).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := layer.Arc.NewWriter(tx).Create(ctx, &a); err != nil {
					return err
				}
				return svc.DispatchGroup(ctx, tx, "dk", f.Key, nil, renameAct(name))
			})).To(Succeed())
			Expect(arcText(ctx, a.ResourceID())).To(Equal(fn(name + "." + ch.Name)))
		})

		It("Should edit the text that the transaction wrote into an Arc before a "+
			"folder dispatch renames its folder", func(ctx SpecContext) {
			f := createFolder(ctx, UniqueChannelName(), nil)
			ch := createIn(ctx, &f)
			a := createArc(ctx, fn("1.0"))
			name := UniqueChannelName()
			start := len([]rune("func a() f64 {\n    return "))
			Expect(svc.Refresh(ctx)).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := layer.Arc.NewWriter(tx).EditText(ctx, arcKey(a), []text.Edit{{
					Start: start,
					End:   start + len("1.0"),
					Text:  f.Name + "." + ch.Name,
				}}); err != nil {
					return err
				}
				return svc.DispatchGroup(ctx, tx, "dk", f.Key, nil, renameAct(name))
			})).To(Succeed())
			Expect(arcText(ctx, a)).To(Equal(fn(name + "." + ch.Name)))
		})

		It("Should edit a calculation that the transaction created before a folder "+
			"dispatch renames its folder", func(ctx SpecContext) {
			f := createFolder(ctx, UniqueChannelName(), nil)
			ch := createIn(ctx, &f)
			calc := calculation.Calculation{
				Expression: "return " + f.Name + "." + ch.Name,
			}
			name := UniqueChannelName()
			Expect(svc.Refresh(ctx)).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if _, err := layer.Calculation.NewWriter(tx).CreateOutput(
					ctx,
					&calc,
					channel.Channel{Name: UniqueChannelName()},
				); err != nil {
					return err
				}
				return svc.DispatchGroup(ctx, tx, "dk", f.Key, nil, renameAct(name))
			})).To(Succeed())
			Expect(
				expression(ctx, calc.Key),
			).To(Equal("return " + name + "." + ch.Name))
		})

		It("Should edit the expression that the transaction set on a calculation "+
			"before a folder dispatch renames its folder", func(ctx SpecContext) {
			f := createFolder(ctx, UniqueChannelName(), nil)
			ch := createIn(ctx, &f)
			other := createIn(ctx, nil)
			calc := createCalculation(ctx, "return "+other.Name)
			next := "return " + f.Name + "." + ch.Name
			name := UniqueChannelName()
			Expect(svc.Refresh(ctx)).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := setExpression(ctx, tx, calc.Key, next); err != nil {
					return err
				}
				return svc.DispatchGroup(ctx, tx, "dk", f.Key, nil, renameAct(name))
			})).To(Succeed())
			Expect(
				expression(ctx, calc.Key),
			).To(Equal("return " + name + "." + ch.Name))
		})

		It("Should edit an Arc through two folder dispatches in one transaction", func(
			ctx SpecContext,
		) {
			f := createFolder(ctx, UniqueChannelName(), nil)
			ch := createIn(ctx, &f)
			a := createArc(ctx, fn(f.Name+"."+ch.Name))
			first, second := UniqueChannelName(), UniqueChannelName()
			Expect(svc.Refresh(ctx)).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := svc.DispatchGroup(
					ctx, tx, "dk", f.Key, nil, renameAct(first),
				); err != nil {
					return err
				}
				return svc.DispatchGroup(ctx, tx, "dk", f.Key, nil, renameAct(second))
			})).To(Succeed())
			Expect(arcText(ctx, a)).To(Equal(fn(second + "." + ch.Name)))
		})

		It("Should edit an Arc that the transaction created before a folder "+
			"dispatch moves its folder", func(ctx SpecContext) {
			p := createFolder(ctx, UniqueChannelName(), nil)
			f := createFolder(ctx, UniqueChannelName(), nil)
			ch := createIn(ctx, &f)
			a := textArc(fn(f.Name + "." + ch.Name))
			Expect(svc.Refresh(ctx)).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := layer.Arc.NewWriter(tx).Create(ctx, &a); err != nil {
					return err
				}
				return svc.DispatchGroup(
					ctx,
					tx,
					"dk",
					f.Key,
					nil,
					group.NewSetParentAction(group.SetParentPayload{
						Parent: new(p.ResourceID()),
					}),
				)
			})).To(Succeed())
			Expect(
				arcText(ctx, a.ResourceID()),
			).To(Equal(fn(p.Name + "." + f.Name + "." + ch.Name)))
		})
	})

	// awaitReads waits until the resync after a write stores keys as the read list of
	// the Arc id.
	awaitReads := func(ctx SpecContext, id resource.ID, keys ...channel.Key) {
		GinkgoHelper()
		AwaitLists(ctx, layer.Arc, db, arcKey(id), HaveField("Reads", Equal(keys)))
	}
	// sum returns the text of an Arc function that returns body, a sum of f32 channels.
	sum := func(body string) string {
		return "func a() f32 {\n    return " + body + "\n}"
	}
	// rebound is the entry of a holder whose bare name a delete lets read another
	// channel.
	rebound := func(id resource.ID) impact.Entry {
		return impact.Entry{
			Record: id,
			Effect: impact.EffectKeep,
			Notes:  []impact.Note{impact.NoteBareRebind},
		}
	}
	// quoted creates a channel at the top and an Arc that names it bare twice, and
	// moves the channel into a folder whose name holds a space. Each name takes the
	// path in quotes.
	quoted := func(ctx SpecContext) (channel.Channel, resource.ID) {
		GinkgoHelper()
		u := createFolder(ctx, "rig "+UniqueChannelName(), nil)
		ch := createIn(ctx, nil)
		a := createArc(ctx, sum(ch.Name+" + "+ch.Name))
		awaitReads(ctx, a, ch.Key())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := svc.ApplyMove(
				ctx,
				tx,
				[]channel.Key{ch.Key()},
				&u.Key,
				nil,
				impact.ApplyOptions{},
			)
			return err
		})).To(Succeed())
		path := "'" + u.Name + "." + ch.Name + "'"
		Expect(arcText(ctx, a)).To(Equal(sum(path + " + " + path)))
		return ch, a
	}

	Describe("A rename and a move of one channel in one transaction", func() {
		It("Should edit each bare name by the rename and then to the path of the "+
			"move, rename first", func(ctx SpecContext) {
			g := createFolder(ctx, UniqueChannelName(), nil)
			ch := createIn(ctx, nil)
			a := createArc(ctx, sum(ch.Name+" + "+ch.Name))
			awaitReads(ctx, a, ch.Key())
			name := UniqueChannelName()
			Expect(svc.Refresh(ctx)).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if _, err := svc.ApplyRename(
					ctx, tx, ch.Key(), name, nil, impact.ApplyOptions{},
				); err != nil {
					return err
				}
				_, err := svc.ApplyMove(
					ctx,
					tx,
					[]channel.Key{ch.Key()},
					&g.Key,
					nil,
					impact.ApplyOptions{},
				)
				return err
			})).To(Succeed())
			path := g.Name + "." + name
			Expect(arcText(ctx, a)).To(Equal(sum(path + " + " + path)))
		})

		It("Should edit each quoted path by the move and then by the rename, and keep "+
			"its quotes, move first", func(ctx SpecContext) {
			g := createFolder(ctx, UniqueChannelName(), nil)
			ch, a := quoted(ctx)
			name := UniqueChannelName()
			Expect(svc.Refresh(ctx)).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if _, err := svc.ApplyMove(
					ctx,
					tx,
					[]channel.Key{ch.Key()},
					&g.Key,
					nil,
					impact.ApplyOptions{},
				); err != nil {
					return err
				}
				_, err := svc.ApplyRename(
					ctx, tx, ch.Key(), name, nil, impact.ApplyOptions{},
				)
				return err
			})).To(Succeed())
			path := "'" + g.Name + "." + name + "'"
			Expect(arcText(ctx, a)).To(Equal(sum(path + " + " + path)))
		})
	})

	Describe("A write between the prepare and the write lock", func() {
		It("Should apply with no token when a planned holder is deleted after the "+
			"plan", func(ctx SpecContext) {
			f := createFolder(ctx, UniqueChannelName(), nil)
			ch := createIn(ctx, &f)
			gone := createArc(ctx, fn(f.Name+"."+ch.Name))
			kept := createArc(ctx, fn(f.Name+"."+ch.Name))
			name := UniqueChannelName()
			pass := MustSucceed(svc.PrepareRenameGroup(ctx, f.Key, name))
			Expect(MustSucceed(
				svc.PlanRenameGroup(ctx, db, f.Key, name, pass, impact.PlanOptions{}),
			).Entries).To(HaveLen(2))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Arc.NewWriter(tx).Delete(ctx, arcKey(gone))
			})).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.ApplyRenameGroup(
					ctx, tx, f.Key, name, pass, impact.ApplyOptions{},
				)
				return err
			})).To(Succeed())
			Expect(arcText(ctx, kept)).To(Equal(fn(name + "." + ch.Name)))
		})

		It("Should apply with no token when a planned calculation is deleted after "+
			"the plan", func(ctx SpecContext) {
			f := createFolder(ctx, UniqueChannelName(), nil)
			ch := createIn(ctx, &f)
			gone := createCalculation(ctx, "return "+f.Name+"."+ch.Name)
			kept := createCalculation(ctx, "return "+f.Name+"."+ch.Name)
			name := UniqueChannelName()
			pass := MustSucceed(svc.PrepareRenameGroup(ctx, f.Key, name))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Calculation.NewWriter(tx).Delete(ctx, gone.Key)
			})).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.ApplyRenameGroup(
					ctx, tx, f.Key, name, pass, impact.ApplyOptions{},
				)
				return err
			})).To(Succeed())
			Expect(
				expression(ctx, kept.Key),
			).To(Equal("return " + name + "." + ch.Name))
		})

		It("Should edit an expression set after the prepare", func(ctx SpecContext) {
			f := createFolder(ctx, UniqueChannelName(), nil)
			ch := createIn(ctx, &f)
			other := createIn(ctx, nil)
			calc := createCalculation(ctx, "return "+other.Name)
			name := UniqueChannelName()
			pass := MustSucceed(svc.PrepareRenameGroup(ctx, f.Key, name))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return setExpression(ctx, tx, calc.Key, "return "+f.Name+"."+ch.Name)
			})).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.ApplyRenameGroup(
					ctx, tx, f.Key, name, pass, impact.ApplyOptions{},
				)
				return err
			})).To(Succeed())
			Expect(
				expression(ctx, calc.Key),
			).To(Equal("return " + name + "." + ch.Name))
		})

		It("Should edit a holder written after the prepare when the change differs "+
			"at the lock", func(ctx SpecContext) {
			f := createFolder(ctx, UniqueChannelName(), nil)
			ch := createIn(ctx, &f)
			a := createArc(ctx, fn(f.Name+"."+ch.Name))
			name := UniqueChannelName()
			pass := MustSucceed(svc.PrepareRenameGroup(ctx, f.Key, name))
			dead := deleteShown(ctx, f)
			later := createArc(ctx, fn(f.Name+"."+ch.Name+" + "+f.Name+"."+dead.Name))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.ApplyRenameGroup(
					ctx, tx, f.Key, name, pass, impact.ApplyOptions{},
				)
				return err
			})).To(Succeed())
			Expect(arcText(ctx, a)).To(Equal(fn(name + "." + ch.Name)))
			Expect(
				arcText(ctx, later),
			).To(Equal(fn(name + "." + ch.Name + " + " + name + "." + dead.Name)))
		})

		It("Should edit the moved paths when the move commits after the prepare", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx, UniqueChannelName(), nil)
			ch, a := quoted(ctx)
			name := UniqueChannelName()
			pass := MustSucceed(svc.PrepareRename(ctx, ch.Key(), name))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.ApplyMove(
					ctx,
					tx,
					[]channel.Key{ch.Key()},
					&g.Key,
					nil,
					impact.ApplyOptions{},
				)
				return err
			})).To(Succeed())
			moved := "'" + g.Name + "." + ch.Name + "'"
			Expect(arcText(ctx, a)).To(Equal(sum(moved + " + " + moved)))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.ApplyRename(
					ctx, tx, ch.Key(), name, pass, impact.ApplyOptions{},
				)
				return err
			})).To(Succeed())
			path := "'" + g.Name + "." + name + "'"
			Expect(arcText(ctx, a)).To(Equal(sum(path + " + " + path)))
		})

		It("Should note a bare name that a move outside the text pass left, in the "+
			"plan of a delete", func(ctx SpecContext) {
			f := createFolder(ctx, "rig "+UniqueChannelName(), nil)
			ch := createIn(ctx, nil)
			Expect(svc.Refresh(ctx)).To(Succeed())
			a := createArc(ctx, sum(ch.Name))
			awaitReads(ctx, a, ch.Key())
			// The move skips the text pass, so the Arc keeps the bare name.
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).SetGroup(ctx, &f.Key, ch.Key())
			})).To(Succeed())
			planned := MustSucceed(layer.Impact.Plan(
				ctx,
				db,
				[]resource.ID{channel.ResourceID(ch.Key())},
				impact.PlanOptions{},
			))
			Expect(planned.Entries).To(ContainElement(rebound(a)))
		})

		It(
			"Should list an Arc that keeps a bare name in the plan of a delete that lets "+
				"the name read another channel",
			func(ctx SpecContext) {
				f := createFolder(ctx, `rig "`+UniqueChannelName()+`"`, nil)
				ch := createIn(ctx, nil)
				raw := `func a() str { return rf"{` + ch.Name + `}" }`
				a := createArc(ctx, raw)
				awaitReads(ctx, a, ch.Key())
				Expect(svc.Refresh(ctx)).To(Succeed())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := svc.ApplyMove(
						ctx,
						tx,
						[]channel.Key{ch.Key()},
						&f.Key,
						nil,
						impact.ApplyOptions{},
					)
					return err
				})).To(Succeed())
				// A raw format string cannot hold the quote in the path, so the name
				// stays.
				Expect(arcText(ctx, a)).To(Equal(raw))
				top := channel.Channel{
					Name:     ch.Name,
					DataType: telem.Float32T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return layer.Channel.NewWriter(tx).Create(ctx, &top)
				})).To(Succeed())
				Expect(layer.Arc.CompileProgram(ctx, arcKey(a))).Error().
					To(MatchError(ContainSubstring("but it read")))
				planned := MustSucceed(layer.Impact.Plan(
					ctx,
					db,
					[]resource.ID{channel.ResourceID(ch.Key())},
					impact.PlanOptions{},
				))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return layer.Channel.NewWriter(tx).Delete(ctx, ch.Key(), false)
				})).To(Succeed())
				// The delete ends the refusal, and the Arc reads the other channel.
				compiled := MustSucceed(layer.Arc.CompileProgram(ctx, arcKey(a)))
				Expect(compiled.Program.Functions).To(ContainElement(
					HaveField("Channels.Read", HaveKey(uint32(top.Key()))),
				))
				Expect(planned.Entries).To(ContainElement(rebound(a)))
			},
		)

		DescribeTable(
			"Should not let an Arc whose bare name is refused read the other "+
				"channel of that name once that channel takes another path",
			func(
				ctx SpecContext,
				change func(
					ctx SpecContext,
					top channel.Key,
				) func(gorp.Tx) (impact.Plan, error),
			) {
				f := createFolder(ctx, `rig "`+UniqueChannelName()+`"`, nil)
				ch := createIn(ctx, nil)
				raw := `func a() str { return rf"{` + ch.Name + `}" }`
				a := createArc(ctx, raw)
				awaitReads(ctx, a, ch.Key())
				Expect(svc.Refresh(ctx)).To(Succeed())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := svc.ApplyMove(
						ctx,
						tx,
						[]channel.Key{ch.Key()},
						&f.Key,
						nil,
						impact.ApplyOptions{},
					)
					return err
				})).To(Succeed())
				top := channel.Channel{
					Name:     ch.Name,
					DataType: telem.Float32T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return layer.Channel.NewWriter(tx).Create(ctx, &top)
				})).To(Succeed())
				// The Arc read ch, which is now in the folder, so its compile refuses
				// the bare name.
				Expect(layer.Arc.CompileProgram(ctx, arcKey(a))).Error().
					To(MatchError(ContainSubstring("but it read")))
				apply := change(ctx, top.Key())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := apply(tx)
					return err
				})).To(Succeed())
				compiled, err := layer.Arc.CompileProgram(ctx, arcKey(a))
				if err != nil {
					return
				}
				Expect(compiled.Program.Functions).ToNot(ContainElement(
					HaveField("Channels.Read", HaveKey(uint32(top.Key()))),
				), "the text is now %s", arcText(ctx, a))
			},
			Entry("by a rename", func(
				ctx SpecContext,
				top channel.Key,
			) func(gorp.Tx) (impact.Plan, error) {
				name := UniqueChannelName()
				return func(tx gorp.Tx) (impact.Plan, error) {
					return svc.ApplyRename(
						ctx,
						tx,
						top,
						name,
						nil,
						impact.ApplyOptions{},
					)
				}
			}),
			Entry("by a move into a folder", func(
				ctx SpecContext,
				top channel.Key,
			) func(gorp.Tx) (impact.Plan, error) {
				g := createFolder(ctx, UniqueChannelName(), nil)
				return func(tx gorp.Tx) (impact.Plan, error) {
					return svc.ApplyMove(
						ctx,
						tx,
						[]channel.Key{top},
						&g.Key,
						nil,
						impact.ApplyOptions{},
					)
				}
			}),
		)

		It("Should edit a path in an older holder that a tombstone made after the "+
			"prepare takes", func(ctx SpecContext) {
			f := createFolder(ctx, UniqueChannelName(), nil)
			ch := createIn(ctx, &f)
			dead := UniqueChannelName()
			body := func(dir string) string {
				return dir + "." + ch.Name + " + " + dir + "." + dead
			}
			a := createArc(ctx, fn(body(f.Name)))
			name := UniqueChannelName()
			pass := MustSucceed(svc.PrepareRenameGroup(ctx, f.Key, name))
			deleteShownNamed(ctx, f, dead)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.ApplyRenameGroup(
					ctx, tx, f.Key, name, pass, impact.ApplyOptions{},
				)
				return err
			})).To(Succeed())
			Expect(arcText(ctx, a)).To(Equal(fn(body(name))))
		})

		It("Should edit a holder written after the prepare of an ungroup", func(
			ctx SpecContext,
		) {
			f := createFolder(ctx, UniqueChannelName(), nil)
			ch := createIn(ctx, &f)
			keys := []group.Key{f.Key}
			pass := MustSucceed(svc.PrepareUngroup(ctx, keys))
			later := createArc(ctx, fn(f.Name+"."+ch.Name))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.ApplyUngroup(ctx, tx, keys, pass, nil, "")
				return err
			})).To(Succeed())
			Expect(arcText(ctx, later)).To(Equal(fn(ch.Name)))
		})
	})

	It("Should edit a calculation and an Arc that name one channel when the move "+
		"takes the calculation along", func(ctx SpecContext) {
		f := createFolder(ctx, UniqueChannelName(), nil)
		g := createFolder(ctx, UniqueChannelName(), nil)
		ch := createIn(ctx, &f)
		calc := createCalculation(ctx, "return "+f.Name+"."+ch.Name)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).SetGroup(ctx, &f.Key, calc.Output)
		})).To(Succeed())
		out := retrieveChannel(ctx, calc.Output).Name
		a := createArc(ctx, fn(f.Name+"."+ch.Name+" + "+f.Name+"."+out))
		keys := []channel.Key{ch.Key(), calc.Output}
		pass := MustSucceed(svc.PrepareMove(ctx, keys, &g.Key))
		planned := MustSucceed(
			svc.PlanMove(ctx, db, keys, &g.Key, pass, impact.PlanOptions{}),
		)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := svc.ApplyMove(ctx, tx, keys, &g.Key, pass, impact.ApplyOptions{
				Token: planned.Token,
			})
			return err
		})).To(Succeed())
		Expect(
			expression(ctx, calc.Key),
		).To(Equal("return " + g.Name + "." + ch.Name))
		Expect(retrieveChannel(ctx, calc.Output).Group).To(Equal(&g.Key))
		Expect(
			arcText(ctx, a),
		).To(Equal(fn(g.Name + "." + ch.Name + " + " + g.Name + "." + out)))
	})

	It("Should edit the paths below a folder and its child when one move takes "+
		"both", func(ctx SpecContext) {
		p := createFolder(ctx, UniqueChannelName(), nil)
		outer := createFolder(ctx, UniqueChannelName(), nil)
		inner := createFolder(ctx, UniqueChannelName(), &outer)
		x := createIn(ctx, &outer)
		y := createIn(ctx, &inner)
		a := createArc(ctx, fn(
			outer.Name+"."+x.Name+" + "+outer.Name+"."+inner.Name+"."+y.Name,
		))
		keys := []group.Key{outer.Key, inner.Key}
		pass := MustSucceed(svc.PrepareMoveGroups(ctx, keys, &p.Key))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := svc.ApplyMoveGroups(
				ctx,
				tx,
				keys,
				&p.Key,
				pass,
				impact.ApplyOptions{},
			)
			return err
		})).To(Succeed())
		Expect(arcText(ctx, a)).To(Equal(fn(
			p.Name + "." + outer.Name + "." + x.Name + " + " +
				p.Name + "." + inner.Name + "." + y.Name,
		)))
	})

	It("Should drop both segments of a folder and its child that one ungroup "+
		"takes", func(ctx SpecContext) {
		outer := createFolder(ctx, UniqueChannelName(), nil)
		inner := createFolder(ctx, UniqueChannelName(), &outer)
		x := createIn(ctx, &outer)
		y := createIn(ctx, &inner)
		a := createArc(ctx, fn(
			outer.Name+"."+x.Name+" + "+outer.Name+"."+inner.Name+"."+y.Name,
		))
		keys := []group.Key{outer.Key, inner.Key}
		pass := MustSucceed(svc.PrepareUngroup(ctx, keys))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := svc.ApplyUngroup(ctx, tx, keys, pass, nil, "")
			return err
		})).To(Succeed())
		Expect(arcText(ctx, a)).To(Equal(fn(x.Name + " + " + y.Name)))
	})

	It("Should edit a module Arc below a renamed folder", func(ctx SpecContext) {
		f := createFolder(ctx, UniqueChannelName(), nil)
		ch := createIn(ctx, &f)
		m := arc.Arc{Variant: arc.ModuleArc{Base: arc.Base{
			Name:   UniqueChannelName(),
			Source: textSource(fn(f.Name + "." + ch.Name)),
		}}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Arc.NewWriter(tx).Create(ctx, &m)
		})).To(Succeed())
		name := UniqueChannelName()
		pass := MustSucceed(svc.PrepareRenameGroup(ctx, f.Key, name))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := svc.ApplyRenameGroup(
				ctx,
				tx,
				f.Key,
				name,
				pass,
				impact.ApplyOptions{},
			)
			return err
		})).To(Succeed())
		Expect(arcText(ctx, m.ResourceID())).To(Equal(fn(name + "." + ch.Name)))
	})

	It("Should edit both lines of a two-line expression", func(ctx SpecContext) {
		f := createFolder(ctx, UniqueChannelName(), nil)
		ch := createIn(ctx, &f)
		path := func(dir string) string { return dir + "." + ch.Name }
		body := func(dir string) string {
			return "x := " + path(dir) + "\nreturn x * " + path(dir)
		}
		calc := createCalculation(ctx, body(f.Name))
		name := UniqueChannelName()
		pass := MustSucceed(svc.PrepareRenameGroup(ctx, f.Key, name))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := svc.ApplyRenameGroup(
				ctx,
				tx,
				f.Key,
				name,
				pass,
				impact.ApplyOptions{},
			)
			return err
		})).To(Succeed())
		Expect(expression(ctx, calc.Key)).To(Equal(body(name)))
	})
})

var _ = Describe("Check: text index after a restart", func() {
	It("Should edit text written before the restart, and text written after it", func(
		ctx SpecContext,
	) {
		node := testutil.NewNode(ctx)
		fn := func(body string) string {
			return "func a() f64 {\n    return " + body + "\n}"
		}
		createArc := func(l *service.Layer, raw string) arc.Arc {
			GinkgoHelper()
			a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
				Name: UniqueChannelName(),
				Source: arc.Source{Variant: arc.TextSource{
					Text: text.Text{Raw: raw},
				}},
			}}}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return l.Arc.NewWriter(tx).Create(ctx, &a)
			})).To(Succeed())
			return a
		}
		first := MustSucceed(svclayer.Open(ctx, node))
		f := group.Group{Name: UniqueChannelName(), Scope: resource.TypeChannel}
		ch := channel.Channel{Name: UniqueChannelName(), DataType: telem.Float32T}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if err := first.Group.NewWriter(tx).Create(ctx, &f); err != nil {
				return err
			}
			idx := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.TimestampT,
				IsIndex:  true,
				Group:    &f.Key,
			}
			w := first.Channel.NewWriter(tx)
			if err := w.Create(ctx, &idx); err != nil {
				return err
			}
			ch.LocalIndex, ch.Group = idx.LocalKey, &f.Key
			return w.Create(ctx, &ch)
		})).To(Succeed())
		before := createArc(first, fn(f.Name+"."+ch.Name))
		Expect(first.Close(ctx)).To(Succeed())
		second := MustOpenContext(svclayer.Open(ctx, node))
		after := createArc(second, fn(f.Name+"."+ch.Name))
		name := UniqueChannelName()
		pass := MustSucceed(second.Tree.PrepareRenameGroup(ctx, f.Key, name))
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := second.Tree.ApplyRenameGroup(
				ctx, tx, f.Key, name, pass, impact.ApplyOptions{},
			)
			return err
		})).To(Succeed())
		for _, a := range []arc.Arc{before, after} {
			src, ok := MustSucceed2(second.Arc.ReadText(ctx, node.DB, a.Base().Key))
			Expect(ok).To(BeTrue())
			Expect(src).To(Equal(fn(name + "." + ch.Name)))
		}
	})
})
