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
	"uuid"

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
	"github.com/synnaxlabs/synnax/pkg/service/retention"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Projects", Ordered, func() {
	var (
		layer          *service.Layer
		db             *gorp.DB
		svc            *tree.Service
		stand3, stand4 *project.Key
	)
	createProject := func(ctx SpecContext, name string) *project.Key {
		GinkgoHelper()
		p := project.Project{Name: name}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Project.NewWriter(tx).Create(ctx, &p)
		})).To(Succeed())
		return &p.Key
	}

	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		layer = MustOpenContext(svclayer.Open(ctx, node))
		StartRun(layer.Arc.Run)
		svc = layer.Tree
		stand3 = createProject(ctx, "stand_3")
		stand4 = createProject(ctx, "stand_4")
	})

	// folderAt creates a folder at the top of the project p, or of Global for nil.
	folderAt := func(ctx SpecContext, p *project.Key, name string) group.Group {
		GinkgoHelper()
		g := group.Group{Name: name, Scope: resource.TypeChannel}
		if p != nil {
			g.Parent = new(project.ResourceID(*p))
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Group.NewWriter(tx).Create(ctx, &g)
		})).To(Succeed())
		return g
	}
	folderIn := func(ctx SpecContext, parent group.Group, name string) group.Group {
		GinkgoHelper()
		g := group.Group{
			Name:   name,
			Scope:  resource.TypeChannel,
			Parent: new(parent.ResourceID()),
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Group.NewWriter(tx).Create(ctx, &g)
		})).To(Succeed())
		return g
	}
	store := func(ctx SpecContext, ch channel.Channel) channel.Channel {
		GinkgoHelper()
		ch.DataType, ch.Virtual = telem.Float32T, true
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	channelIn := func(ctx SpecContext, g group.Group, name string) channel.Channel {
		GinkgoHelper()
		return store(ctx, channel.Channel{Handle: name, Group: &g.Key})
	}
	channelAt := func(
		ctx SpecContext,
		p *project.Key,
		name string,
	) channel.Channel {
		GinkgoHelper()
		return store(ctx, channel.Channel{Handle: name, Project: p})
	}
	stored := func(ctx SpecContext, k channel.Key) channel.Channel {
		GinkgoHelper()
		var ch channel.Channel
		Expect(layer.Channel.NewRetrieve().
			Where(channel.MatchKeys(k)).
			Entry(&ch).
			Exec(ctx, db)).To(Succeed())
		return ch
	}
	// fn returns the text of an Arc function that returns body.
	fn := func(body string) string { return "func a() f64 {\n    return " + body + "\n}" }
	// arcOf creates an Arc in the project p, or a global one for nil, that reads the
	// channel at path.
	arcOf := func(ctx SpecContext, p *project.Key, path string) arc.Key {
		GinkgoHelper()
		a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
			Name:    UniqueChannelName(),
			Project: p,
			Source: arc.Source{Variant: arc.TextSource{
				Text: text.Text{Raw: fn(path)},
			}},
		}}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Arc.NewWriter(tx).Create(ctx, &a)
		})).To(Succeed())
		return a.Base().Key
	}
	arcText := func(ctx SpecContext, k arc.Key) string {
		GinkgoHelper()
		src, ok := MustSucceed2(layer.Arc.ReadText(ctx, db, k))
		Expect(ok).To(BeTrue())
		return src.Source
	}
	// calculationIn creates a calculation that reads the channel at path, with an
	// output in the folder g.
	calculationIn := func(
		ctx SpecContext,
		g group.Group,
		path string,
	) calculation.Calculation {
		GinkgoHelper()
		calc := calculation.Calculation{Expression: "return " + path}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := layer.Calculation.NewWriter(tx).CreateOutput(
				ctx,
				&calc,
				channel.Channel{Handle: UniqueChannelName(), Group: &g.Key},
			)
			return err
		})).To(Succeed())
		return calc
	}
	expression := func(ctx SpecContext, k calculation.Key) string {
		GinkgoHelper()
		src, ok := MustSucceed2(layer.Calculation.ReadText(ctx, db, k))
		Expect(ok).To(BeTrue())
		return src.Source
	}
	updateText := func(id resource.ID) impact.Entry {
		return impact.Entry{Record: id, Effect: impact.EffectUpdateText}
	}
	moveFolders := func(
		ctx SpecContext,
		parent *group.Key,
		folders ...group.Key,
	) impact.Plan {
		GinkgoHelper()
		move := svc.MoveGroups(folders, parent)
		pass := MustSucceed(svc.Prepare(ctx, move))
		planned := MustSucceed(svc.Plan(ctx, db, move, pass, impact.PlanOptions{}))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := svc.Apply(
				ctx, tx, move, pass, impact.ApplyOptions{Token: planned.Token},
			)
			return err
		})).To(Succeed())
		return planned
	}
	dispatch := func(ctx SpecContext, k channel.Key, acts ...channel.Action) {
		GinkgoHelper()
		pass := MustSucceed(svc.PrepareDispatch(ctx, k, acts...))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := svc.Dispatch(ctx, tx, "", k, pass, acts...)
			return err
		})).To(Succeed())
	}
	// setProject returns the action that puts a channel at the top of the project p, or
	// of Global for nil.
	setProject := func(p *project.Key) channel.Action {
		payload := channel.SetPayload{Path: []string{"project"}}
		if p != nil {
			payload.Value = *p
		}
		return channel.NewSetAction(payload)
	}

	// deleteShown creates a channel named name in the folder g, shows it in a schematic
	// of the project p, and deletes it, which leaves a tombstone of its path.
	deleteShown := func(ctx SpecContext, p *project.Key, g group.Group, name string) {
		GinkgoHelper()
		ch := channelIn(ctx, g, name)
		var value schematic.ReadoutNodeConfig
		value.SetDefaults()
		value.Channel = ch.Key()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Schematic.NewWriter(tx).Create(ctx, &schematic.Schematic{
				Name:    UniqueChannelName(),
				Project: p,
				Nodes: []schematic.Node{{
					Key:    "value",
					Config: schematic.NodeConfig{Variant: value},
				}},
			})
		})).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Delete(ctx, ch.Key(), false)
		})).To(Succeed())
	}

	It("Should edit the path of a tombstone below a renamed folder in only its project",
		func(ctx SpecContext) {
			top, below, name := UniqueChannelName(), UniqueChannelName(),
				UniqueChannelName()
			mine, theirs := folderAt(ctx, stand3, top), folderAt(ctx, stand4, top)
			deleteShown(ctx, stand3, folderIn(ctx, mine, below), name)
			deleteShown(ctx, stand4, folderIn(ctx, theirs, below), name)
			path := top + "." + below + "." + name
			a, b := arcOf(ctx, stand3, path), arcOf(ctx, stand4, path)
			next := UniqueChannelName()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.Apply(
					ctx,
					tx,
					svc.ChangeGroupHandle(mine.Key, next),
					nil,
					impact.ApplyOptions{},
				)
				return err
			})).To(Succeed())
			Expect(arcText(ctx, a)).To(Equal(fn(next + "." + below + "." + name)))
			Expect(arcText(ctx, b)).To(Equal(fn(path)))
		},
	)

	It("Should follow the folders that the same transaction moved into and out of a "+
		"renamed folder", func(ctx SpecContext) {
		top := folderAt(ctx, stand3, UniqueChannelName())
		in := folderAt(ctx, stand3, UniqueChannelName())
		out := folderIn(ctx, top, UniqueChannelName())
		name := UniqueChannelName()
		deleteShown(ctx, stand3, in, name)
		deleteShown(ctx, stand3, out, name)
		movedIn := arcOf(ctx, stand3, top.Name+"."+in.Name+"."+name)
		movedOut := arcOf(ctx, stand3, top.Name+"."+out.Name+"."+name)
		next := UniqueChannelName()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := layer.Group.NewWriter(tx)
			if err := w.SetParent(ctx, new(top.ResourceID()), in.Key); err != nil {
				return err
			}
			if err := w.SetParent(ctx, top.Parent, out.Key); err != nil {
				return err
			}
			_, err := svc.Apply(
				ctx,
				tx,
				svc.ChangeGroupHandle(top.Key, next),
				nil,
				impact.ApplyOptions{},
			)
			return err
		})).To(Succeed())
		Expect(arcText(ctx, movedIn)).To(Equal(fn(next + "." + in.Name + "." + name)))
		Expect(arcText(ctx, movedOut)).
			To(Equal(fn(top.Name + "." + out.Name + "." + name)))
	})

	DescribeTable(
		"Should edit the text of only the project of a renamed folder",
		func(ctx SpecContext, prepared bool) {
			folder, name := UniqueChannelName(), UniqueChannelName()
			mine, theirs := folderAt(ctx, stand3, folder), folderAt(ctx, stand4, folder)
			channelIn(ctx, mine, name)
			channelIn(ctx, theirs, name)
			path := folder + "." + name
			a, b := arcOf(ctx, stand3, path), arcOf(ctx, stand4, path)
			c := calculationIn(ctx, mine, path)
			d := calculationIn(ctx, theirs, path)
			next := UniqueChannelName()
			rename := svc.ChangeGroupHandle(mine.Key, next)
			var pass *tree.TextPass
			if prepared {
				pass = MustSucceed(svc.Prepare(ctx, rename))
			}
			planned := MustSucceed(svc.Plan(
				ctx, db, rename, pass, impact.PlanOptions{},
			))
			Expect(planned.Entries).To(ConsistOf(
				updateText(arc.ResourceID(a)),
				updateText(calculation.ResourceID(c.Key)),
			))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.Apply(
					ctx, tx, rename, pass, impact.ApplyOptions{Token: planned.Token},
				)
				return err
			})).To(Succeed())
			Expect(arcText(ctx, a)).To(Equal(fn(next + "." + name)))
			Expect(expression(ctx, c.Key)).To(Equal("return " + next + "." + name))
			Expect(arcText(ctx, b)).To(Equal(fn(path)))
			Expect(expression(ctx, d.Key)).To(Equal("return " + path))
		},
		Entry("prepared outside the write lock", true),
		Entry("planned under the write lock", false),
	)

	It("Should edit the text of every project for a global folder", func(
		ctx SpecContext,
	) {
		folder, name := folderAt(ctx, nil, UniqueChannelName()), UniqueChannelName()
		channelIn(ctx, folder, name)
		path := folder.Name + "." + name
		arcs := []arc.Key{
			arcOf(ctx, nil, path), arcOf(ctx, stand3, path), arcOf(ctx, stand4, path),
		}
		parent := folderAt(ctx, nil, UniqueChannelName())
		moveFolders(ctx, &parent.Key, folder.Key)
		for _, a := range arcs {
			Expect(arcText(ctx, a)).To(Equal(fn(parent.Name + "." + path)))
		}
	})

	It("Should follow a folder into a project where the text can name it", func(
		ctx SpecContext,
	) {
		folder, name := folderAt(ctx, nil, UniqueChannelName()), UniqueChannelName()
		channelIn(ctx, folder, name)
		path := folder.Name + "." + name
		wide := arcOf(ctx, nil, path)
		mine, theirs := arcOf(ctx, stand3, path), arcOf(ctx, stand4, path)
		// The calculation moves with the channel that it reads.
		calc := calculationIn(ctx, folderIn(ctx, folder, UniqueChannelName()), path)
		parent := folderAt(ctx, stand3, UniqueChannelName())
		planned := moveFolders(ctx, &parent.Key, folder.Key)
		Expect(planned.Entries).To(ConsistOf(
			updateText(arc.ResourceID(mine)),
			updateText(calculation.ResourceID(calc.Key)),
		))
		Expect(arcText(ctx, mine)).To(Equal(fn(parent.Name + "." + path)))
		Expect(expression(ctx, calc.Key)).
			To(Equal("return " + parent.Name + "." + path))
		Expect(arcText(ctx, wide)).To(Equal(fn(path)))
		Expect(arcText(ctx, theirs)).To(Equal(fn(path)))
	})

	It("Should follow a folder out of a project", func(ctx SpecContext) {
		folder, name := folderAt(ctx, stand3, UniqueChannelName()), UniqueChannelName()
		channelIn(ctx, folder, name)
		path := folder.Name + "." + name
		mine := arcOf(ctx, stand3, path)
		calc := calculationIn(ctx, folder, path)
		parent := folderAt(ctx, nil, UniqueChannelName())
		moveFolders(ctx, &parent.Key, folder.Key)
		Expect(arcText(ctx, mine)).To(Equal(fn(parent.Name + "." + path)))
		Expect(expression(ctx, calc.Key)).
			To(Equal("return " + parent.Name + "." + path))
	})

	It("Should follow a folder out of a project only in the text of that project", func(
		ctx SpecContext,
	) {
		folder, name := UniqueChannelName(), UniqueChannelName()
		mine, theirs := folderAt(ctx, stand3, folder), folderAt(ctx, stand4, folder)
		deleteShown(ctx, stand3, mine, name)
		deleteShown(ctx, stand4, theirs, name)
		path := folder + "." + name
		a, b := arcOf(ctx, stand3, path), arcOf(ctx, stand4, path)
		parent := folderAt(ctx, nil, UniqueChannelName())
		moveFolders(ctx, &parent.Key, mine.Key)
		Expect(arcText(ctx, a)).To(Equal(fn(parent.Name + "." + path)))
		Expect(arcText(ctx, b)).To(Equal(fn(path)))
	})

	It("Should follow a move between projects only in what moves with it", func(
		ctx SpecContext,
	) {
		folder, name := folderAt(ctx, stand3, UniqueChannelName()), UniqueChannelName()
		channelIn(ctx, folder, name)
		path := folder.Name + "." + name
		left := arcOf(ctx, stand3, path)
		calc := calculationIn(ctx, folder, path)
		parent := folderAt(ctx, stand4, UniqueChannelName())
		planned := moveFolders(ctx, &parent.Key, folder.Key)
		Expect(planned.Entries).
			To(ConsistOf(updateText(calculation.ResourceID(calc.Key))))
		Expect(expression(ctx, calc.Key)).
			To(Equal("return " + parent.Name + "." + path))
		Expect(arcText(ctx, left)).To(Equal(fn(path)))
	})

	It("Should follow a channel and an output that move into one folder", func(
		ctx SpecContext,
	) {
		folder := folderAt(ctx, stand3, UniqueChannelName())
		input := channelIn(ctx, folder, UniqueChannelName())
		calc := calculationIn(ctx, folder, folder.Name+"."+input.Handle)
		to := folderAt(ctx, stand4, UniqueChannelName())
		keys := []channel.Key{input.Key(), calc.Output}
		move := svc.Move(keys, &to.Key)
		pass := MustSucceed(svc.Prepare(ctx, move))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := svc.Apply(ctx, tx, move, pass, impact.ApplyOptions{})
			return err
		})).To(Succeed())
		Expect(expression(ctx, calc.Key)).
			To(Equal("return " + to.Name + "." + input.Handle))
	})

	It("Should keep a folder that moves to the top in its project", func(
		ctx SpecContext,
	) {
		outer := folderAt(ctx, stand3, UniqueChannelName())
		inner := folderIn(ctx, outer, UniqueChannelName())
		ch := channelIn(ctx, inner, UniqueChannelName())
		a := arcOf(ctx, stand3, outer.Name+"."+inner.Name+"."+ch.Handle)
		moveFolders(ctx, nil, inner.Key)
		Expect(MustSucceed(group.TopParent(ctx, db, inner.Key))).
			To(HaveValue(Equal(project.ResourceID(*stand3))))
		Expect(stored(ctx, ch.Key()).Project).To(Equal(stand3))
		Expect(arcText(ctx, a)).To(Equal(fn(inner.Name + "." + ch.Handle)))
	})

	It("Should move the members of an ungrouped folder to the top of its project", func(
		ctx SpecContext,
	) {
		g := folderAt(ctx, stand3, UniqueChannelName())
		ch := channelIn(ctx, g, UniqueChannelName())
		a := arcOf(ctx, stand3, g.Name+"."+ch.Handle)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := svc.ApplyUngroup(ctx, tx, []group.Key{g.Key}, nil, nil, "")
			return err
		})).To(Succeed())
		moved := stored(ctx, ch.Key())
		Expect(moved.Group).To(BeNil())
		Expect(moved.Project).To(Equal(stand3))
		Expect(arcText(ctx, a)).To(Equal(fn(ch.Handle)))
	})

	It("Should move the members of each folder of one ungroup to the parent of that "+
		"folder", func(ctx SpecContext) {
		var (
			first  = folderAt(ctx, stand3, UniqueChannelName())
			second = folderAt(ctx, stand3, UniqueChannelName())
			top    = folderAt(ctx, stand3, UniqueChannelName())
			keys   = make([]group.Key, 0, 3)
			in     = make([]channel.Key, 0, 3)
		)
		for _, g := range []group.Group{
			folderIn(ctx, first, UniqueChannelName()),
			folderIn(ctx, second, UniqueChannelName()),
			top,
		} {
			keys = append(keys, g.Key)
			in = append(in, channelIn(ctx, g, UniqueChannelName()).Key())
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := svc.ApplyUngroup(ctx, tx, keys, nil, nil, "")
			return err
		})).To(Succeed())
		Expect(stored(ctx, in[0]).Group).To(HaveValue(Equal(first.Key)))
		Expect(stored(ctx, in[1]).Group).To(HaveValue(Equal(second.Key)))
		Expect(stored(ctx, in[2]).Group).To(BeNil())
	})

	It("Should follow a dispatch that takes a channel out of its folder", func(
		ctx SpecContext,
	) {
		g := folderAt(ctx, nil, UniqueChannelName())
		ch := channelIn(ctx, g, UniqueChannelName())
		path := g.Name + "." + ch.Handle
		wide, mine := arcOf(ctx, nil, path), arcOf(ctx, stand3, path)
		dispatch(ctx, ch.Key(), setProject(stand3))
		moved := stored(ctx, ch.Key())
		Expect(moved.Group).To(BeNil())
		Expect(moved.Project).To(Equal(stand3))
		Expect(arcText(ctx, mine)).To(Equal(fn(ch.Handle)))
		Expect(arcText(ctx, wide)).To(Equal(fn(path)))
	})

	DescribeTable(
		"Should heal a tombstone at the top that a dispatch moves a channel to",
		func(ctx SpecContext, from, to func() *project.Key) {
			deleted := channelAt(ctx, to(), UniqueChannelName())
			var value schematic.ReadoutNodeConfig
			value.SetDefaults()
			value.Channel = deleted.Key()
			s := schematic.Schematic{
				Name:    UniqueChannelName(),
				Project: stand3,
				Nodes: []schematic.Node{{
					Key:    "value",
					Config: schematic.NodeConfig{Variant: value},
				}},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Schematic.NewWriter(tx).Create(ctx, &s)
			})).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Delete(ctx, deleted.Key(), false)
			})).To(Succeed())
			live := channelAt(ctx, from(), deleted.Handle)
			dispatch(ctx, live.Key(), setProject(to()))
			var healed schematic.Schematic
			Expect(layer.Schematic.NewRetrieve().
				Where(schematic.MatchKeys(s.Key)).
				Entry(&healed).
				Exec(ctx, db)).To(Succeed())
			Expect(healed.Nodes[0].Config.Variant).
				To(HaveField("Channel", Equal(live.Key())))
		},
		Entry("of another project",
			func() *project.Key { return stand4 },
			func() *project.Key { return stand3 },
		),
		Entry("of Global",
			func() *project.Key { return stand3 },
			func() *project.Key { return nil },
		),
	)

	Describe("MoveToTier", func() {
		// apply plans the move with no picks, applies its token, and returns the plan.
		apply := func(
			ctx SpecContext,
			move tree.Edit,
		) (planned impact.Plan, err error) {
			GinkgoHelper()
			pass := MustSucceed(svc.Prepare(ctx, move))
			if planned, err = svc.Plan(
				ctx, db, move, pass, impact.PlanOptions{},
			); err != nil {
				return impact.Plan{}, err
			}
			err = db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.Apply(
					ctx, tx, move, pass, impact.ApplyOptions{Token: planned.Token},
				)
				return err
			})
			return planned, err
		}
		parentOf := func(ctx SpecContext, g group.Group) *resource.ID {
			GinkgoHelper()
			var got group.Group
			Expect(layer.Group.NewRetrieve().
				Where(group.MatchKeys(g.Key)).
				Entry(&got).
				Exec(ctx, db)).To(Succeed())
			return got.Parent
		}
		// show creates a schematic in the project p that shows the channel k.
		show := func(
			ctx SpecContext,
			p *project.Key,
			k channel.Key,
		) schematic.Schematic {
			GinkgoHelper()
			var value schematic.ReadoutNodeConfig
			value.SetDefaults()
			value.Channel = k
			s := schematic.Schematic{
				Name:    UniqueChannelName(),
				Project: p,
				Nodes: []schematic.Node{{
					Key:    "value",
					Config: schematic.NodeConfig{Variant: value},
				}},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Schematic.NewWriter(tx).Create(ctx, &s)
			})).To(Succeed())
			return s
		}

		It("Should move a channel and a folder with a subfolder to Global and back",
			func(ctx SpecContext) {
				top := channelAt(ctx, stand3, UniqueChannelName())
				g := folderAt(ctx, stand3, UniqueChannelName())
				sub := folderIn(ctx, g, UniqueChannelName())
				inner := channelIn(ctx, g, UniqueChannelName())
				deep := channelIn(ctx, sub, UniqueChannelName())
				reader := arcOf(ctx, stand3, g.Name+"."+sub.Name+"."+deep.Handle)
				source := arcText(ctx, reader)
				for _, to := range []*project.Key{nil, stand3} {
					planned := MustSucceed(apply(ctx, svc.MoveToTier(
						[]channel.Key{top.Key()}, []group.Key{g.Key}, to,
					)))
					Expect(planned.Records).
						To(Equal([]resource.ID{top.ResourceID(), g.ResourceID()}))
					// The path from the top of a tier stays, so no text changes.
					Expect(planned.Entries).To(BeEmpty())
					Expect(arcText(ctx, reader)).To(Equal(source))
					if to == nil {
						Expect(parentOf(ctx, g)).To(BeNil())
					} else {
						Expect(parentOf(ctx, g)).
							To(HaveValue(Equal(project.ResourceID(*to))))
					}
					Expect(parentOf(ctx, sub)).To(HaveValue(Equal(g.ResourceID())))
					Expect(stored(ctx, top.Key()).Group).To(BeNil())
					Expect(stored(ctx, inner.Key()).Group).To(Equal(&g.Key))
					Expect(stored(ctx, deep.Key()).Group).To(Equal(&sub.Key))
					for _, ch := range []channel.Channel{top, inner, deep} {
						Expect(stored(ctx, ch.Key()).Project).To(Equal(to))
					}
				}
			},
		)

		It("Should edit the text that names a channel it takes out of a folder", func(
			ctx SpecContext,
		) {
			g := folderAt(ctx, stand3, UniqueChannelName())
			ch := channelIn(ctx, g, UniqueChannelName())
			a := arcOf(ctx, stand3, g.Name+"."+ch.Handle)
			planned := MustSucceed(apply(
				ctx, svc.MoveToTier([]channel.Key{ch.Key()}, nil, nil),
			))
			Expect(planned.Entries).To(Equal(
				[]impact.Entry{updateText(arc.ResourceID(a))},
			))
			Expect(arcText(ctx, a)).To(Equal(fn(ch.Handle)))
		})

		It("Should move a calculation with the channel that it reads", func(
			ctx SpecContext,
		) {
			input := channelAt(ctx, stand3, UniqueChannelName())
			g := folderAt(ctx, stand3, UniqueChannelName())
			calc := calculationIn(ctx, g, input.Handle)
			MustSucceed(apply(ctx, svc.MoveToTier(
				[]channel.Key{input.Key()}, []group.Key{g.Key}, nil,
			)))
			Expect(stored(ctx, calc.Output).Project).To(BeNil())
			Expect(stored(ctx, input.Key()).Project).To(BeNil())
		})

		It("Should keep the retention rules of a channel and a folder", func(
			ctx SpecContext,
		) {
			ch := channelAt(ctx, stand3, UniqueChannelName())
			g := folderAt(ctx, stand3, UniqueChannelName())
			rules := []retention.Rule{
				{Target: new(ch.ResourceID()), Keep: new(telem.Hour)},
				{Target: new(g.ResourceID()), Keep: new(2 * telem.Hour)},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Retention.NewWriter(tx).CreateMany(ctx, &rules)
			})).To(Succeed())
			planned := MustSucceed(apply(ctx, svc.MoveToTier(
				[]channel.Key{ch.Key()}, []group.Key{g.Key}, nil,
			)))
			Expect(planned.Entries).To(BeEmpty())
			Expect(stored(ctx, ch.Key()).Project).To(BeNil())
			Expect(parentOf(ctx, g)).To(BeNil())
			var kept []retention.Rule
			Expect(layer.Retention.NewRetrieve().
				Where(retention.MatchTargets(ch.ResourceID(), g.ResourceID())).
				Entries(&kept).
				Exec(ctx, db)).To(Succeed())
			Expect(kept).To(ConsistOf(rules[0], rules[1]))
		})

		// showIn makes the reader a schematic of the project p.
		showIn := func(p **project.Key) func(SpecContext, channel.Channel, string) {
			return func(ctx SpecContext, ch channel.Channel, _ string) {
				GinkgoHelper()
				show(ctx, *p, ch.Key())
			}
		}
		// calculate makes the reader a global calculation.
		calculate := func(ctx SpecContext, _ channel.Channel, path string) {
			GinkgoHelper()
			calculationIn(ctx, folderAt(ctx, nil, UniqueChannelName()), path)
		}

		// Each reader links, before the move, to a channel of from that the move takes
		// away from it.
		DescribeTable("Should refuse a move that breaks a link, and move nothing",
			func(
				ctx SpecContext,
				inFolder bool,
				from **project.Key,
				read func(SpecContext, channel.Channel, string),
				to **project.Key,
			) {
				var (
					ch     channel.Channel
					path   string
					keys   []channel.Key
					groups []group.Key
				)
				if inFolder {
					g := folderAt(ctx, *from, UniqueChannelName())
					ch = channelIn(ctx, g, UniqueChannelName())
					path = g.Name + "." + ch.Handle
					groups = []group.Key{g.Key}
				} else {
					ch = channelAt(ctx, *from, UniqueChannelName())
					path = ch.Handle
					keys = []channel.Key{ch.Key()}
				}
				read(ctx, ch, path)
				before := stored(ctx, ch.Key())
				_, err := apply(ctx, svc.MoveToTier(keys, groups, *to))
				crossed := MustBeOK(errors.AsType[gorp.OwnerError](err))
				Expect(crossed.Links).To(HaveLen(1))
				Expect(crossed.Links[0].Target).
					To(Equal(gorp.NewTarget("channel", ch.Key())))
				Expect(stored(ctx, ch.Key())).To(Equal(before))
			},
			Entry("of a channel to another project",
				false, &stand3, showIn(&stand3), &stand4),
			Entry("of a folder to another project",
				true, &stand3, showIn(&stand3), &stand4),
			Entry("of a channel that a global calculation reads",
				false, new(*project.Key), calculate, &stand3),
			Entry("of a folder that a global calculation reads",
				true, new(*project.Key), calculate, &stand3),
			Entry("of a channel that another project shows",
				false, new(*project.Key), showIn(&stand4), &stand3),
		)

		It("Should refuse a calculation that leaves the channel that it reads", func(
			ctx SpecContext,
		) {
			input := channelAt(ctx, stand3, UniqueChannelName())
			g := folderAt(ctx, stand3, UniqueChannelName())
			calc := calculationIn(ctx, g, input.Handle)
			_, err := apply(ctx, svc.MoveToTier(nil, []group.Key{g.Key}, nil))
			Expect(MustBeOK(errors.AsType[gorp.OwnerError](err)).Links).To(HaveLen(1))
			Expect(stored(ctx, calc.Output).Project).To(Equal(stand3))
		})

		It("Should heal a tombstone at the top of the tier", func(ctx SpecContext) {
			dead := channelAt(ctx, nil, UniqueChannelName())
			s := show(ctx, stand4, dead.Key())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Delete(ctx, dead.Key(), false)
			})).To(Succeed())
			live := channelAt(ctx, stand3, dead.Handle)
			planned := MustSucceed(apply(
				ctx, svc.MoveToTier([]channel.Key{live.Key()}, nil, nil),
			))
			Expect(planned.Entries).To(ContainElement(And(
				HaveField("Record", schematic.ResourceID(s.Key)),
				HaveField("Effect", impact.EffectRetarget),
			)))
			var healed schematic.Schematic
			Expect(layer.Schematic.NewRetrieve().
				Where(schematic.MatchKeys(s.Key)).
				Entry(&healed).
				Exec(ctx, db)).To(Succeed())
			Expect(healed.Nodes[0].Config.Variant).
				To(HaveField("Channel", Equal(live.Key())))
		})

		It("Should refuse the token of a move to another tier", func(ctx SpecContext) {
			keys := []channel.Key{channelAt(ctx, stand3, UniqueChannelName()).Key()}
			planned := MustSucceed(svc.Plan(
				ctx, db, svc.MoveToTier(keys, nil, nil), nil, impact.PlanOptions{},
			))
			err := db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.Apply(
					ctx,
					tx,
					svc.MoveToTier(keys, nil, stand4),
					nil,
					impact.ApplyOptions{Token: planned.Token},
				)
				return err
			})
			changed := MustBeOK(errors.AsType[impact.PlanChangedError](err))
			Expect(changed.Plan.Token).ToNot(Equal(planned.Token))
		})

		It("Should refuse a channel and a folder of one name", func(ctx SpecContext) {
			ch := channelAt(ctx, stand3, UniqueChannelName())
			g := folderAt(ctx, stand4, ch.Handle)
			// Neither name is taken in the project that both move to.
			to := createProject(ctx, "stand_"+ch.Handle)
			move := svc.MoveToTier([]channel.Key{ch.Key()}, []group.Key{g.Key}, to)
			refused := MatchError(
				"handle: a channel with the handle " + ch.Handle + " already exists",
			)
			Expect(svc.Plan(ctx, db, move, nil, impact.PlanOptions{})).
				Error().To(refused)
			Expect(stored(ctx, ch.Key()).Project).To(Equal(stand3))
		})

		It("Should fail for a project that does not exist", func(ctx SpecContext) {
			ch := channelAt(ctx, stand3, UniqueChannelName())
			missing := uuid.New()
			move := svc.MoveToTier([]channel.Key{ch.Key()}, nil, &missing)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.Apply(ctx, tx, move, nil, impact.ApplyOptions{})
				return err
			})).To(MatchError(ContainSubstring(missing.String())))
			Expect(stored(ctx, ch.Key()).Project).To(Equal(stand3))
		})
	})

	It("Should refuse the token of a plan from before a move between tiers", func(
		ctx SpecContext,
	) {
		ch := channelAt(ctx, stand3, UniqueChannelName())
		next := UniqueChannelName()
		rename := svc.ChangeHandle(ch.Key(), next)
		planned := MustSucceed(svc.Plan(ctx, db, rename, nil, impact.PlanOptions{}))
		dispatch(ctx, ch.Key(), setProject(stand4))
		err := db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := svc.Apply(
				ctx, tx, rename, nil, impact.ApplyOptions{Token: planned.Token},
			)
			return err
		})
		changed := MustBeOK(errors.AsType[impact.PlanChangedError](err))
		Expect(changed.Plan.Token).ToNot(Equal(planned.Token))
	})

	It("Should plan again the text of a record that left the project", func(
		ctx SpecContext,
	) {
		ch := channelAt(ctx, stand3, UniqueChannelName())
		a := arcOf(ctx, stand3, ch.Handle)
		next := UniqueChannelName()
		rename := svc.ChangeHandle(ch.Key(), next)
		pass := MustSucceed(svc.Prepare(ctx, rename))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Arc.NewWriter(tx).Apply(ctx, a, arc.NewSetAction(
				arc.SetPayload{Path: []string{"project"}, Value: *stand4},
			))
		})).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := svc.Apply(ctx, tx, rename, pass, impact.ApplyOptions{})
			return err
		})).To(Succeed())
		Expect(arcText(ctx, a)).To(Equal(fn(ch.Handle)))
	})
})
