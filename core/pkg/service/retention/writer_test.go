// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package retention_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/retention"
	xcolor "github.com/synnaxlabs/x/color"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

func createFolder(ctx context.Context, tx gorp.Tx, name string) group.Group {
	GinkgoHelper()
	g := group.Group{Name: name, Scope: resource.TypeChannel}
	Expect(groups.NewWriter(tx).Create(ctx, &g)).To(Succeed())
	return g
}

func createLabel(ctx context.Context, tx gorp.Tx, name string) label.Label {
	GinkgoHelper()
	l := label.Label{
		Name: name,
		Color: color.Ref{Variant: color.FixedRef{
			Value: MustSucceed(xcolor.Parse("#ff0000")),
		}},
	}
	Expect(labels.NewWriter(tx).Create(ctx, &l)).To(Succeed())
	return l
}

func set(path string, value any) retention.Action {
	return retention.NewSetAction(
		retention.SetPayload{Path: []string{path}, Value: value},
	)
}

var _ = Describe("Writer", func() {
	const day = 24 * telem.Hour
	var (
		tx     gorp.Tx
		writer retention.Writer
		folder group.Group
		now    telem.TimeStamp
	)
	retrieve := func(ctx SpecContext, key retention.Key) retention.Rule {
		GinkgoHelper()
		var r retention.Rule
		Expect(
			svc.NewRetrieve().Where(retention.MatchKeys(key)).Entry(&r).Exec(ctx, tx),
		).
			To(Succeed())
		return r
	}
	starts := func(ctx SpecContext, key retention.Key) telem.TimeStamp {
		GinkgoHelper()
		return MustSucceed(svc.Coverage(ctx, tx, key)).Starts
	}
	BeforeEach(func(ctx SpecContext) {
		tx = DeferClose(db.OpenTx())
		writer = svc.NewWriter(tx)
		folder = createFolder(ctx, tx, "Vibration rig")
		now = telem.NewTimeStamp(clock.Now())
	})

	Describe("Create", func() {
		It("Should store the rule and start it 24 hours from now", func(
			ctx SpecContext,
		) {
			r := retention.Rule{
				Target: new(group.ResourceID(folder.Key)),
				Keep:   new(30 * day),
				KeepLonger: []retention.Protection{{Keep: new(365 * day)}, {
					Label: new(createLabel(ctx, tx, "Qualification").Key),
				}},
			}
			Expect(writer.Create(ctx, &r)).To(Succeed())
			Expect(r.Key).ToNot(Equal(uuid.Nil()))
			Expect(starts(ctx, r.Key)).To(Equal(now.Add(day)))
			Expect(retrieve(ctx, r.Key)).To(Equal(r))
		})

		It("Should accept a channel, a project, and the whole Core", func(
			ctx SpecContext,
		) {
			ch := channel.Channel{
				Handle:     channeltestutil.UniqueChannelName(),
				DataType: telem.Float64T,
				Virtual:  true,
			}
			Expect(channels.NewWriter(tx).Create(ctx, &ch)).To(Succeed())
			p := project.Project{Name: "Engine"}
			Expect(projects.NewWriter(tx).Create(ctx, &p)).To(Succeed())
			Expect(writer.CreateMany(ctx, &[]retention.Rule{
				{Target: new(channel.ResourceID(ch.Key()))},
				{Target: new(project.ResourceID(p.Key)), Keep: new(day)},
				{Keep: new(7 * day)},
			})).To(Succeed())
			Expect(svc.NewRetrieve().Count(ctx, tx)).To(Equal(3))
		})

		DescribeTable("Should refuse a second rule",
			func(ctx SpecContext, target func() *resource.ID, message string) {
				Expect(
					writer.Create(ctx, &retention.Rule{Target: target()}),
				).To(Succeed())
				Expect(writer.Create(ctx, &retention.Rule{Target: target()})).To(
					SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring("target: ")),
						MatchError(ContainSubstring(message)),
					),
				)
			},
			Entry("for a folder", func() *resource.ID {
				return new(group.ResourceID(folder.Key))
			}, "already references group"),
			Entry(
				"for the whole Core",
				func() *resource.ID { return nil },
				"the whole Core already has a retention rule",
			),
		)

		DescribeTable(
			"Should refuse a folder of another type than channels",
			func(ctx SpecContext, target func(SpecContext) resource.ID, message string) {
				Expect(
					writer.Create(ctx, &retention.Rule{Target: new(target(ctx))}),
				).To(
					SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring(message)),
					),
				)
			},
			Entry("a folder of labels", func(ctx SpecContext) resource.ID {
				g := group.Group{Name: "Colors", Scope: resource.TypeColor}
				Expect(groups.NewWriter(tx).Create(ctx, &g)).To(Succeed())
				return group.ResourceID(g.Key)
			}, "target: must be a folder of channels"),
			Entry("a folder that does not exist", func(SpecContext) resource.ID {
				return group.ResourceID(uuid.New())
			}, "target"),
			Entry("a folder with a malformed key", func(SpecContext) resource.ID {
				return resource.ID{Type: resource.TypeGroup, Key: "rig"}
			}, "target"),
			Entry("a label", func(ctx SpecContext) resource.ID {
				return label.ResourceID(createLabel(ctx, tx, "Qualification").Key)
			}, "target"),
		)

		It("Should refuse two entries with the same label", func(ctx SpecContext) {
			l := createLabel(ctx, tx, "Qualification")
			Expect(
				writer.Create(ctx, &retention.Rule{KeepLonger: []retention.Protection{
					{},
					{Label: new(l.Key), Keep: new(day)},
					{Label: new(l.Key)},
				}}),
			).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"keep_longer.2.label: another entry has the same label",
				)),
			))
		})

		DescribeTable(
			"Should refuse a time below one hour",
			func(ctx SpecContext, r retention.Rule, path string) {
				Expect(writer.Create(ctx, &r)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(path)),
				))
			},
			Entry(
				"as the base time",
				retention.Rule{Keep: new(59 * telem.Minute)},
				"keep: ",
			),
			Entry("in an entry", retention.Rule{KeepLonger: []retention.Protection{
				{Keep: new(telem.Minute)},
			}}, "keep_longer.0.keep: "),
		)
	})

	Describe("Apply", func() {
		var (
			qualification, acceptance label.Label
			rule                      retention.Rule
		)
		BeforeEach(func(ctx SpecContext) {
			qualification = createLabel(ctx, tx, "Qualification")
			acceptance = createLabel(ctx, tx, "Acceptance")
			rule = retention.Rule{
				Target: new(group.ResourceID(folder.Key)),
				Keep:   new(30 * day),
				KeepLonger: []retention.Protection{
					{Keep: new(365 * day)},
					{Label: new(qualification.Key), Keep: new(730 * day)},
				},
			}
			Expect(writer.Create(ctx, &rule)).To(Succeed())
			clock.Advance(telem.Hour.Duration())
		})
		entries := func(ps ...retention.Protection) retention.Action {
			return set("keep_longer", ps)
		}

		DescribeTable("Should start the rule again when it keeps data for less time",
			func(ctx SpecContext, edit func() retention.Action) {
				Expect(writer.Apply(ctx, rule.Key, edit())).To(Succeed())
				Expect(starts(ctx, rule.Key)).To(Equal(now.Add(day + telem.Hour)))
			},
			Entry("a shorter base time", func() retention.Action {
				return set("keep", 29*day)
			}),
			Entry("a shorter entry", func() retention.Action {
				return entries(
					retention.Protection{Keep: new(364 * day)},
					rule.KeepLonger[1],
				)
			}),
			Entry("a lost entry of a label", func() retention.Action {
				return entries(rule.KeepLonger[0])
			}),
			Entry("a lost entry for any range", func() retention.Action {
				return entries(rule.KeepLonger[1])
			}),
			Entry("an entry that moves to another label", func() retention.Action {
				return entries(rule.KeepLonger[0], retention.Protection{
					Label: new(acceptance.Key),
					Keep:  new(730 * day),
				})
			}),
		)

		DescribeTable(
			"Should not move the start when it keeps all data as long",
			func(ctx SpecContext, edit func() retention.Action) {
				Expect(writer.Apply(ctx, rule.Key, edit())).To(Succeed())
				Expect(starts(ctx, rule.Key)).To(Equal(now.Add(day)))
			},
			Entry("a longer base time", func() retention.Action {
				return set("keep", 31*day)
			}),
			Entry("no base time", func() retention.Action {
				return retention.NewRemoveAction(retention.RemovePayload{Key: "keep"})
			}),
			Entry("one more entry", func() retention.Action {
				return entries(
					rule.KeepLonger[0],
					rule.KeepLonger[1],
					retention.Protection{Label: new(acceptance.Key)},
				)
			}),
			Entry("the entries in another order", func() retention.Action {
				return entries(rule.KeepLonger[1], rule.KeepLonger[0])
			}),
			Entry(
				"one entry for any range that keeps all others",
				func() retention.Action {
					return entries(retention.Protection{})
				},
			),
		)

		It("Should start again when a rule that kept data forever gets a time", func(
			ctx SpecContext,
		) {
			forever := retention.Rule{}
			Expect(writer.Create(ctx, &forever)).To(Succeed())
			clock.Advance(telem.Hour.Duration())
			Expect(writer.Apply(ctx, forever.Key, set("keep", 3650*day))).To(Succeed())
			Expect(starts(ctx, forever.Key)).To(Equal(now.Add(day + 2*telem.Hour)))
		})

		It("Should refuse a create, which only the Core sends", func(ctx SpecContext) {
			Expect(writer.Apply(
				ctx,
				rule.Key,
				retention.NewCreateAction(retention.CreatePayload{}),
			)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"only the Core dispatches a retention rule create",
				)),
			))
			Expect(retrieve(ctx, rule.Key)).To(Equal(rule))
		})

		DescribeTable("Should refuse an edit of a field that no edit changes",
			func(ctx SpecContext, field string, value any) {
				Expect(
					writer.Apply(ctx, rule.Key, set(field, value)),
				).To(MatchError(validate.ErrValidation))
				Expect(retrieve(ctx, rule.Key)).To(Equal(rule))
			},
			Entry("the target", "target", nil),
			Entry("the key", "key", uuid.New()),
		)

		It("Should refuse an edit to two entries with the same label", func(
			ctx SpecContext,
		) {
			Expect(writer.Apply(
				ctx,
				rule.Key,
				entries(rule.KeepLonger[1], rule.KeepLonger[1]),
			)).To(MatchError(ContainSubstring(
				"keep_longer.1.label: another entry has the same label",
			)))
		})

		It("Should return not found for a rule that does not exist", func(
			ctx SpecContext,
		) {
			Expect(
				writer.Apply(ctx, uuid.New(), set("keep", day)),
			).To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Delete", func() {
		It("Should delete the rule, and do nothing the second time", func(
			ctx SpecContext,
		) {
			r := retention.Rule{}
			Expect(writer.Create(ctx, &r)).To(Succeed())
			Expect(writer.Delete(ctx, r.Key)).To(Succeed())
			Expect(svc.NewRetrieve().Count(ctx, tx)).To(BeZero())
			Expect(writer.Delete(ctx, r.Key)).To(Succeed())
		})
	})

	Describe("DeleteGroups", func() {
		It("Should delete the rules of the groups alone", func(ctx SpecContext) {
			other := createFolder(ctx, tx, "Thermal rig")
			gone := retention.Rule{Target: new(group.ResourceID(folder.Key))}
			kept := retention.Rule{Target: new(group.ResourceID(other.Key))}
			Expect(writer.Create(ctx, &gone)).To(Succeed())
			Expect(writer.Create(ctx, &kept)).To(Succeed())
			Expect(writer.DeleteGroups(ctx, folder.Key)).To(Succeed())
			var rules []retention.Rule
			Expect(svc.NewRetrieve().Entries(&rules).Exec(ctx, tx)).To(Succeed())
			Expect(rules).To(ConsistOf(kept))
		})
	})

	Describe("Links", func() {
		It("Should delete the rule of a project with the project", func(
			ctx SpecContext,
		) {
			p := project.Project{Name: "Engine"}
			Expect(projects.NewWriter(tx).Create(ctx, &p)).To(Succeed())
			Expect(writer.Create(ctx, &retention.Rule{
				Target: new(project.ResourceID(p.Key)),
			})).To(Succeed())
			Expect(projects.NewWriter(tx).Delete(ctx, p.Key)).To(Succeed())
			Expect(svc.NewRetrieve().Count(ctx, tx)).To(BeZero())
		})

		It("Should refuse to delete a label that a rule uses", func(ctx SpecContext) {
			l := createLabel(ctx, tx, "Qualification")
			r := retention.Rule{KeepLonger: []retention.Protection{{Label: new(l.Key)}}}
			Expect(writer.Create(ctx, &r)).To(Succeed())
			Expect(labels.NewWriter(tx).Delete(ctx, l.Key)).To(MatchError(
				gorp.RestrictError{
					Target: gorp.Target{Table: "label", Key: l.Key.String()},
					Holder: gorp.Target{
						Table: "retention_rule",
						Key:   r.Key.String(),
					},
					Reference: "keep_longer.label",
				},
			))
		})
	})
})

var _ = Describe("Actions", func() {
	It("Should broadcast the edit and the new start with the dispatch key", func(
		ctx SpecContext,
	) {
		r := retention.Rule{Keep: new(48 * telem.Hour)}
		rec := &Recorder[retention.Key, retention.Action]{}
		DeferCleanup(svc.Actions().OnChange(rec.Record))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, r.Key)
			})).To(Succeed())
		})
		edit := set("keep", 24*telem.Hour)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).WithDispatchKey("dk").Apply(ctx, r.Key, edit)
		})).To(Succeed())
		batches := rec.Snapshot()
		Expect(batches).To(HaveLen(2))
		Expect(batches[0].Actions).To(Equal([]retention.Action{
			retention.NewCreateAction(retention.CreatePayload{Rule: r}),
		}))
		Expect(batches[1].DispatchKey).To(Equal("dk"))
		Expect(batches[1].Actions).To(Equal([]retention.Action{edit}))
	})
})
