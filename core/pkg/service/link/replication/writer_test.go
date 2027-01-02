// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package replication_test

import (
	"math"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/slot"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

func set(path string, value any) replication.Action {
	return replication.NewSetAction(
		replication.SetPayload{Path: []string{path}, Value: value},
	)
}

func beInvalid(message string) OmegaMatcher {
	return SatisfyAll(
		MatchError(validate.ErrValidation), MatchError(ContainSubstring(message)),
	)
}

var _ = Describe("Writer", func() {
	var (
		tx     gorp.Tx
		writer replication.Writer
		// rig is a folder at the top, with a folder and a channel in it.
		rig, inner group.Key
		ch         channel.Key
	)
	BeforeEach(func(ctx SpecContext) {
		tx = DeferClose(core.DB.OpenTx())
		writer = svc.NewWriter(tx)
		rig = createFolder(ctx, tx, "Vibration rig", nil)
		inner = createFolder(ctx, tx, "Motor", new(group.ResourceID(rig)))
		ch = createChannel(ctx, tx, &rig)
	})
	retrieve := func(ctx SpecContext, key replication.Key) (r replication.Rule) {
		GinkgoHelper()
		Expect(svc.NewRetrieve().
			Where(replication.MatchKeys(key)).
			Entry(&r).
			Exec(ctx, tx)).To(Succeed())
		return r
	}

	Describe("Create", func() {
		It("Should store the rule and give it a key", func(ctx SpecContext) {
			r := replication.Rule{
				Link:    plant,
				Targets: []resource.ID{group.ResourceID(rig)},
				Except:  []resource.ID{group.ResourceID(inner), channel.ResourceID(ch)},
				Samples: reduced(100, telem.AggregationAverage),
			}
			Expect(writer.Create(ctx, &r)).To(Succeed())
			Expect(r.Key).ToNot(Equal(uuid.Nil()))
			Expect(retrieve(ctx, r.Key)).To(Equal(r))
		})

		It("Should leave a folder of a project out of a rule for the whole Core", func(
			ctx SpecContext,
		) {
			p := createProject(ctx, tx)
			debug := createFolder(ctx, tx, "Debug", new(project.ResourceID(p)))
			r := replication.Rule{
				Link: plant, Everything: true, Samples: every(),
				Except: []resource.ID{group.ResourceID(debug)},
			}
			Expect(writer.Create(ctx, &r)).To(Succeed())
			Expect(retrieve(ctx, r.Key)).To(Equal(r))
		})

		DescribeTable("Should find the rules for everything, or the others",
			func(ctx SpecContext, everything bool) {
				for _, r := range []replication.Rule{
					{Link: plant, Everything: true, Samples: every()},
					{
						Link:    plant,
						Targets: []resource.ID{group.ResourceID(rig)},
						Samples: every(),
					},
				} {
					Expect(writer.Create(ctx, &r)).To(Succeed())
				}
				var got []replication.Rule
				Expect(svc.NewRetrieve().
					Where(replication.And(
						replication.MatchLinks(plant),
						replication.MatchEverything(everything),
					)).
					Entries(&got).
					Exec(ctx, tx)).To(Succeed())
				Expect(got).To(HaveExactElements(HaveField("Everything", everything)))
			},
			Entry("for everything", true),
			Entry("for the others", false),
		)

		It("Should store a rule for each target of each link", func(ctx SpecContext) {
			p := createProject(ctx, tx)
			rules := make([]replication.Rule, 0, 8)
			for _, l := range []link.Key{plant, cloud} {
				rules = append(
					rules,
					replication.Rule{Link: l, Everything: true, Samples: every()},
					replication.Rule{
						Link:    l,
						Targets: []resource.ID{project.ResourceID(p)},
						Samples: every(),
					},
					replication.Rule{
						Link:    l,
						Targets: []resource.ID{group.ResourceID(rig)},
						Samples: every(),
					},
					replication.Rule{
						Link:    l,
						Targets: []resource.ID{channel.ResourceID(ch)},
						Samples: every(),
					},
				)
			}
			Expect(writer.CreateMany(ctx, &rules)).To(Succeed())
			Expect(svc.NewRetrieve().Count(ctx, tx)).To(Equal(8))
		})

		DescribeTable("Should refuse a second rule of a link for one target",
			func(ctx SpecContext, name func(*replication.Rule), message string) {
				r := replication.Rule{Link: plant, Samples: every()}
				name(&r)
				Expect(writer.Create(ctx, &r)).To(Succeed())
				r.Key = uuid.Nil()
				Expect(writer.Create(ctx, &r)).To(beInvalid(
					message,
				))
			},
			Entry("a folder", func(r *replication.Rule) {
				r.Targets = []resource.ID{
					group.ResourceID(inner), group.ResourceID(rig),
				}
			}, "targets.0: the link already has a policy for this target"),
			Entry("everything", func(r *replication.Rule) { r.Everything = true },
				"everything: the link already has a policy for everything"),
		)

		It("Should store everything beside targets, and a target inside another", func(
			ctx SpecContext,
		) {
			r := replication.Rule{
				Link: plant, Everything: true, Samples: every(),
				Targets: []resource.ID{
					group.ResourceID(rig), group.ResourceID(inner),
					channel.ResourceID(ch),
				},
			}
			Expect(writer.Create(ctx, &r)).To(Succeed())
			Expect(retrieve(ctx, r.Key)).To(Equal(r))
		})

		It("Should refuse a rule that names nothing to copy", func(ctx SpecContext) {
			Expect(writer.Create(ctx, &replication.Rule{
				Samples: every(), Link: plant,
			})).To(beInvalid("targets: must name something to copy"))
		})

		It("Should refuse a link that does not exist", func(ctx SpecContext) {
			Expect(writer.Create(ctx, &replication.Rule{
				Link: uuid.New(), Everything: true, Samples: every(),
			})).To(beInvalid("link"))
		})

		DescribeTable("Should refuse a target that no rule can copy",
			func(
				ctx SpecContext,
				target func(SpecContext) resource.ID,
				message string,
			) {
				Expect(writer.Create(ctx, &replication.Rule{
					Link: plant, Targets: []resource.ID{target(ctx)}, Samples: every(),
				})).To(beInvalid(message))
			},
			Entry("a folder of colors", func(ctx SpecContext) resource.ID {
				g := group.Group{Name: "Colors", Scope: resource.TypeColor}
				Expect(core.Group.NewWriter(tx).Create(ctx, &g)).To(Succeed())
				return group.ResourceID(g.Key)
			}, "targets.0: must be a folder of channels"),
			Entry("a folder that does not exist", func(SpecContext) resource.ID {
				return group.ResourceID(uuid.New())
			}, "target"),
			Entry("a folder with a malformed key", func(SpecContext) resource.ID {
				return resource.ID{Type: resource.TypeGroup, Key: "rig"}
			}, "target"),
			Entry("a channel that does not exist", func(SpecContext) resource.ID {
				return channel.ResourceID(distchannel.NewKey(1, 1<<19))
			}, "target"),
			Entry("a channel with a malformed key", func(SpecContext) resource.ID {
				return resource.ID{Type: resource.TypeChannel, Key: "rig"}
			}, "target"),
			Entry("a link", func(SpecContext) resource.ID {
				return link.ResourceID(cloud)
			}, "target"),
			Entry("the metrics of this Core", func(SpecContext) resource.ID {
				return group.ResourceID(core.Metrics.Folder())
			}, "targets.0: the metrics of this Core stay on this Core"),
			Entry("a virtual channel", func(ctx SpecContext) resource.ID {
				return channel.ResourceID(createChannel(
					ctx, tx, nil, func(c *channel.Channel) { c.Virtual = true },
				))
			}, "It is virtual, so it has no stored samples."),
		)

		DescribeTable("Should refuse an entry of except",
			func(
				ctx SpecContext,
				except func(SpecContext) []resource.ID,
				message string,
			) {
				Expect(writer.Create(ctx, &replication.Rule{
					Link:    plant,
					Targets: []resource.ID{group.ResourceID(rig)},
					Except:  except(ctx),
					Samples: every(),
				})).To(beInvalid(message))
			},
			Entry("outside the target", func(ctx SpecContext) []resource.ID {
				return []resource.ID{
					channel.ResourceID(ch),
					channel.ResourceID(createChannel(ctx, tx, nil)),
				}
			}, "except.1: must be inside a target of the policy"),
			Entry("that is the target", func(SpecContext) []resource.ID {
				return []resource.ID{group.ResourceID(rig)}
			}, "except.0: must not be a target of the policy"),
			Entry("that is there twice", func(SpecContext) []resource.ID {
				return []resource.ID{channel.ResourceID(ch), channel.ResourceID(ch)}
			}, "except.1: must not be in the list twice"),
			Entry("that does not exist", func(SpecContext) []resource.ID {
				return []resource.ID{
					channel.ResourceID(ch), group.ResourceID(uuid.New()),
				}
			}, "except.1: does not exist"),
			Entry("with a malformed key", func(SpecContext) []resource.ID {
				return []resource.ID{{Type: resource.TypeGroup, Key: "rig"}}
			}, "except"),
		)

		It("Should refuse a folder of another type in except of the whole Core", func(
			ctx SpecContext,
		) {
			g := group.Group{Name: "Colors", Scope: resource.TypeColor}
			Expect(core.Group.NewWriter(tx).Create(ctx, &g)).To(Succeed())
			Expect(writer.Create(ctx, &replication.Rule{
				Link: plant, Everything: true,
				Except:  []resource.ID{group.ResourceID(g.Key)},
				Samples: every(),
			})).To(beInvalid("except.0: must be a folder of channels"))
		})

		DescribeTable("SlotOf",
			func(samples replication.Samples, length telem.TimeSpan) {
				Expect(MustBeOK(replication.SlotOf(samples))).
					To(Equal(slot.Slot(length)))
			},
			Entry("Should be zero for every sample", every(), telem.TimeSpan(0)),
			Entry("Should hold one value of an average",
				reduced(10, telem.AggregationAverage), 100*telem.Millisecond),
			Entry("Should hold both values of extremes",
				reduced(10, telem.AggregationMinMax), 200*telem.Millisecond),
		)

		It("Should give no slots for a rate of zero", func() {
			Expect(lo.T2(
				replication.SlotOf(reduced(0, telem.AggregationAverage)),
			)).To(Equal(lo.T2(slot.Slot(0), false)))
		})

		DescribeTable("Should refuse a rate that gives no slots",
			func(ctx SpecContext, rate telem.Rate, aggregation telem.Aggregation) {
				Expect(writer.Create(ctx, &replication.Rule{
					Link: plant, Everything: true, Samples: reduced(rate, aggregation),
				})).To(beInvalid("samples.rate: "))
			},
			Entry("of zero", telem.Rate(0), telem.AggregationDecimate),
			Entry("below zero", telem.Rate(-1), telem.AggregationAverage),
			Entry("that is no number", telem.Rate(math.NaN()), telem.AggregationMinMax),
			Entry("without end", telem.Rate(math.Inf(1)), telem.AggregationAverage),
			Entry("above one a nanosecond", 2*telem.MaxRate, telem.AggregationAverage),
			Entry("below one a lifetime", telem.Rate(1e-12), telem.AggregationMinMax),
		)

		DescribeTable("Should accept every rate that gives slots",
			func(ctx SpecContext, rate telem.Rate, aggregation telem.Aggregation) {
				Expect(writer.Create(ctx, &replication.Rule{
					Link: plant, Everything: true, Samples: reduced(rate, aggregation),
				})).To(Succeed())
			},
			Entry("of one a nanosecond", telem.MaxRate, telem.AggregationDecimate),
			Entry("of one a day", telem.Rate(1.0/86400), telem.AggregationAverage),
			Entry("of a few a second", telem.Rate(2.5), telem.AggregationMinMax),
		)
	})

	Describe("Apply", func() {
		var (
			rule replication.Rule
			// taken is a folder that another rule of the link copies.
			taken group.Key
		)
		BeforeEach(func(ctx SpecContext) {
			rule = replication.Rule{
				Link:    plant,
				Targets: []resource.ID{group.ResourceID(rig)},
				Samples: every(),
			}
			Expect(writer.Create(ctx, &rule)).To(Succeed())
			taken = createFolder(ctx, tx, "Tank farm", nil)
			Expect(writer.Create(ctx, &replication.Rule{
				Link: plant, Everything: true, Samples: every(),
				Targets: []resource.ID{group.ResourceID(taken)},
			})).To(Succeed())
		})

		It("Should change the samples and the parts left out", func(ctx SpecContext) {
			Expect(writer.Apply(
				ctx,
				rule.Key,
				set("samples", reduced(10, telem.AggregationMinMax)),
				set("except", []resource.ID{group.ResourceID(inner)}),
			)).To(Succeed())
			rule.Samples = reduced(10, telem.AggregationMinMax)
			rule.Except = []resource.ID{group.ResourceID(inner)}
			Expect(retrieve(ctx, rule.Key)).To(Equal(rule))
		})

		Describe("After a move of an entry of except out of the target", func() {
			BeforeEach(func(ctx SpecContext) {
				rule.Except = []resource.ID{group.ResourceID(inner)}
				Expect(writer.Apply(ctx, rule.Key, set("except", rule.Except))).
					To(Succeed())
				Expect(core.Group.NewWriter(tx).SetParent(ctx, nil, inner)).
					To(Succeed())
			})

			It("Should change the samples", func(ctx SpecContext) {
				rule.Samples = reduced(10, telem.AggregationAverage)
				Expect(writer.Apply(ctx, rule.Key, set("samples", rule.Samples))).
					To(Succeed())
				Expect(retrieve(ctx, rule.Key)).To(Equal(rule))
			})

			It("Should refuse a new entry outside the target", func(ctx SpecContext) {
				outside := createFolder(ctx, tx, "Tank", nil)
				Expect(writer.Apply(ctx, rule.Key, set("except", []resource.ID{
					group.ResourceID(inner), group.ResourceID(outside),
				}))).To(beInvalid(
					"except.1: must be inside a target of the policy",
				))
			})
		})

		It("Should refuse a target that the rule already leaves out", func(
			ctx SpecContext,
		) {
			rule.Except = []resource.ID{group.ResourceID(inner)}
			Expect(writer.Apply(ctx, rule.Key, set("except", rule.Except))).
				To(Succeed())
			Expect(writer.Apply(ctx, rule.Key, set("targets", []resource.ID{
				group.ResourceID(rig), group.ResourceID(inner),
			}))).To(beInvalid("except.0: must not be a target of the policy"))
			Expect(retrieve(ctx, rule.Key)).To(Equal(rule))
		})

		DescribeTable("Should refuse an edit and keep the rule",
			func(ctx SpecContext, edit func() replication.Action, message string) {
				Expect(writer.Apply(ctx, rule.Key, edit())).To(beInvalid(message))
				Expect(retrieve(ctx, rule.Key)).To(Equal(rule))
			},
			Entry("that takes the last target away", func() replication.Action {
				return set("targets", []resource.ID{})
			}, "targets: must name something to copy"),
			Entry("to a target that is there twice", func() replication.Action {
				id := group.ResourceID(rig)
				return set("targets", []resource.ID{id, id})
			}, "targets.1: must not be in the list twice"),
			Entry("to a target that does not exist", func() replication.Action {
				return set("targets", []resource.ID{
					group.ResourceID(rig), group.ResourceID(uuid.New()),
				})
			}, "targets.1"),
			Entry("to a target of another rule", func() replication.Action {
				return set("targets", []resource.ID{
					group.ResourceID(rig), group.ResourceID(taken),
				})
			}, "targets.1: the link already has a policy for this target"),
			Entry("to everything, which another rule has", func() replication.Action {
				return set("everything", true)
			}, "everything: the link already has a policy for everything"),
			Entry("of the link", func() replication.Action {
				return set("link", cloud)
			}, "link"),
			Entry("to a rate that gives no slots", func() replication.Action {
				return set("samples", reduced(0, telem.AggregationMinMax))
			}, "samples.rate"),
			Entry("to a part outside the target", func() replication.Action {
				return set("except", []resource.ID{group.ResourceID(rig)})
			}, "except.0"),
			Entry("that only the Core sends", func() replication.Action {
				return replication.NewCreateAction(
					replication.CreatePayload{Rule: rule},
				)
			}, "only the Core dispatches a replication policy create"),
		)

		It("Should return an error for a rule that does not exist", func(
			ctx SpecContext,
		) {
			Expect(writer.Apply(ctx, uuid.New(), set("samples", every()))).
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Delete", func() {
		It("Should delete the rule, and do nothing the second time", func(
			ctx SpecContext,
		) {
			r := replication.Rule{Link: plant, Everything: true, Samples: every()}
			Expect(writer.Create(ctx, &r)).To(Succeed())
			Expect(writer.Delete(ctx, r.Key)).To(Succeed())
			Expect(svc.NewRetrieve().Count(ctx, tx)).To(BeZero())
			Expect(writer.Delete(ctx, r.Key)).To(Succeed())
		})
	})

	Describe("FolderEntries", func() {
		It(
			"Should list each rule that copies one of the folders or leaves it out",
			func(
				ctx SpecContext,
			) {
				rules := []replication.Rule{
					{
						Link:    plant,
						Targets: []resource.ID{group.ResourceID(rig)},
						Samples: every(),
					},
					{
						Link:    cloud,
						Targets: []resource.ID{group.ResourceID(rig)},
						Samples: every(),
					},
					{
						Link:    plant,
						Targets: []resource.ID{group.ResourceID(inner)},
						Samples: every(),
					},
					{Link: plant, Everything: true, Samples: every()},
					{
						Link: cloud, Everything: true,
						Except:  []resource.ID{group.ResourceID(rig)},
						Samples: every(),
					},
				}
				Expect(writer.CreateMany(ctx, &rules)).To(Succeed())
				entry := func(i int, e impact.Effect) impact.Entry {
					return impact.Entry{
						Record: replication.ResourceID(rules[i].Key), Effect: e,
					}
				}
				Expect(
					svc.FolderEntries(ctx, tx, []resource.ID{group.ResourceID(rig)}),
				).
					To(ConsistOf(
						entry(0, impact.EffectDetach),
						entry(1, impact.EffectDetach),
						entry(4, impact.EffectDetach),
					))
			},
		)
	})

	Describe("Links", func() {
		It("Should delete the rules and the destination of a link with it", func(
			ctx SpecContext,
		) {
			Expect(writer.CreateMany(ctx, &[]replication.Rule{
				{
					Link:       plant,
					Everything: true,
					Samples:    every(),
				},
				{Link: cloud, Everything: true, Samples: every()},
			})).To(Succeed())
			Expect(writer.SetDestination(ctx, replication.Destination{
				Link: plant, KeepDeleted: true,
			})).To(Succeed())
			Expect(core.Link.NewWriter(tx).Delete(ctx, plant)).To(Succeed())
			var rules []replication.Rule
			Expect(svc.NewRetrieve().Entries(&rules).Exec(ctx, tx)).To(Succeed())
			Expect(rules).To(HaveLen(1))
			Expect(rules[0].Link).To(Equal(cloud))
			Expect(svc.Destination(ctx, tx, plant)).
				To(Equal(replication.Destination{Link: plant}))
		})

		DescribeTable("Should keep a rule whose last target goes, and copy nothing",
			func(
				ctx SpecContext,
				target func(SpecContext) resource.ID,
				del func(SpecContext, resource.ID) error,
			) {
				id := target(ctx)
				r := replication.Rule{
					Link: plant, Targets: []resource.ID{id}, Samples: every(),
				}
				Expect(writer.Create(ctx, &r)).To(Succeed())
				Expect(del(ctx, id)).To(Succeed())
				left := retrieve(ctx, r.Key)
				Expect(left.Targets).To(BeEmpty())
				Expect(left.Everything).To(BeFalse())
				res := MustSucceed(svc.Resolve(ctx, tx, plant))
				Expect(res.Copied).To(BeEmpty())
				Expect(res.HasRules).To(BeTrue())
				Expect(res.NamesNothing).To(BeTrue())
				Expect(svc.Resources().Retrieve(
					ctx, tx, []resource.ID{replication.ResourceID(r.Key)},
				)).To(HaveExactElements(HaveField("Name", "Nothing")))
				Expect(svc.Covers(ctx, tx, plant, ch)).To(BeEmpty())
				samples := reduced(10, telem.AggregationAverage)
				Expect(writer.Apply(ctx, r.Key, set("samples", samples))).
					To(Succeed())
				Expect(writer.Apply(
					ctx, r.Key, set("targets", []resource.ID{group.ResourceID(rig)}),
				)).To(Succeed())
				res = MustSucceed(svc.Resolve(ctx, tx, plant))
				Expect(res.Copied).ToNot(BeEmpty())
				Expect(res.NamesNothing).To(BeFalse())
			},
			Entry("a channel",
				func(ctx SpecContext) resource.ID {
					return channel.ResourceID(createChannel(ctx, tx, &rig))
				},
				func(ctx SpecContext, id resource.ID) error {
					return core.Channel.NewWriter(tx).
						Delete(ctx, MustSucceed(channel.ParseKey(id.Key)), false)
				},
			),
			Entry("a folder",
				func(SpecContext) resource.ID { return group.ResourceID(inner) },
				func(ctx SpecContext, id resource.ID) error {
					return core.Group.NewWriter(tx).
						Delete(ctx, MustSucceed(resource.ParseUUIDKey(id)))
				},
			),
			Entry("a project",
				func(ctx SpecContext) resource.ID {
					return project.ResourceID(createProject(ctx, tx))
				},
				func(ctx SpecContext, id resource.ID) error {
					return core.Project.NewWriter(tx).
						Delete(ctx, MustSucceed(resource.ParseUUIDKey(id)))
				},
			),
		)

		It("Should keep the other targets when one of them goes", func(
			ctx SpecContext,
		) {
			r := replication.Rule{
				Link: plant, Samples: every(),
				Targets: []resource.ID{
					channel.ResourceID(ch), group.ResourceID(inner),
				},
			}
			Expect(writer.Create(ctx, &r)).To(Succeed())
			Expect(core.Group.NewWriter(tx).Delete(ctx, inner)).To(Succeed())
			r.Targets = r.Targets[:1]
			Expect(retrieve(ctx, r.Key)).To(Equal(r))
			Expect(svc.Covers(ctx, tx, plant, ch)).To(ConsistOf(ch))
		})

		It("Should take a channel out of except when it goes", func(ctx SpecContext) {
			r := replication.Rule{
				Link:       plant,
				Everything: true,
				Except:     []resource.ID{channel.ResourceID(ch)},
				Samples:    every(),
			}
			Expect(writer.Create(ctx, &r)).To(Succeed())
			Expect(core.Channel.NewWriter(tx).Delete(ctx, ch, false)).To(Succeed())
			Expect(retrieve(ctx, r.Key).Except).To(BeEmpty())
		})
	})
})

// The specs of Writer hold a transaction, and these commit their own.
var _ = Describe("Actions", func() {
	It("Should broadcast a create and an edit with the dispatch key", func(
		ctx SpecContext,
	) {
		r := replication.Rule{Link: plant, Everything: true, Samples: every()}
		rec := &Recorder[replication.Key, replication.Action]{}
		DeferCleanup(svc.Actions().OnChange(rec.Record))
		Expect(core.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(core.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, r.Key)
			})).To(Succeed())
		})
		edit := set("samples", reduced(10, telem.AggregationDecimate))
		Expect(core.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).WithDispatchKey("dk").Apply(ctx, r.Key, edit)
		})).To(Succeed())
		batches := rec.Snapshot()
		Expect(batches).To(HaveLen(2))
		Expect(batches[0].Actions).To(Equal([]replication.Action{
			replication.NewCreateAction(replication.CreatePayload{Rule: r}),
		}))
		Expect(batches[1].DispatchKey).To(Equal("dk"))
		Expect(batches[1].Actions).To(Equal([]replication.Action{edit}))
	})
})
