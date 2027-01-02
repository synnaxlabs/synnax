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
	"context"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication"
	. "github.com/synnaxlabs/synnax/pkg/service/link/replication/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Resolve", func() {
	var (
		tx gorp.Tx
		// rig is a folder at the top of the project engine, and motor is in rig.
		engine           project.Key
		rig, motor       group.Key
		inRig, inMotor   channel.Key
		global, inEngine channel.Key
	)
	BeforeEach(func(ctx SpecContext) {
		tx = DeferClose(core.DB.OpenTx())
		engine = createProject(ctx, tx)
		rig = createFolder(
			ctx, tx, "Vibration rig", new(project.ResourceID(engine)),
		)
		motor = createFolder(ctx, tx, "Motor", new(group.ResourceID(rig)))
		inRig, inMotor = createChannel(ctx, tx, &rig), createChannel(ctx, tx, &motor)
		global = createChannel(ctx, tx, nil)
		inEngine = createChannel(
			ctx, tx, nil, func(c *channel.Channel) { c.Project = &engine },
		)
	})
	// create stores a rule of link l, for everything with the zero target, and returns
	// its key.
	create := func(
		ctx SpecContext,
		l link.Key,
		target resource.ID,
		samples replication.Samples,
		except ...resource.ID,
	) replication.Key {
		GinkgoHelper()
		r := replication.Rule{Link: l, Samples: samples, Except: except}
		if r.Everything = target.IsZero(); !r.Everything {
			r.Targets = []resource.ID{target}
		}
		Expect(Store(ctx, svc, tx, &r)).To(Succeed())
		return r.Key
	}

	Describe("Resolve", func() {
		copied := func(ctx SpecContext) map[channel.Key]replication.Samples {
			GinkgoHelper()
			return lo.SliceToMap(
				MustSucceed(svc.Resolve(ctx, tx, plant)).Copied,
				func(c replication.Copied) (channel.Key, replication.Samples) {
					return c.Key(), c.Samples
				},
			)
		}

		It("Should copy nothing for a link with no rule", func(ctx SpecContext) {
			create(ctx, cloud, resource.ID{}, every())
			res := MustSucceed(svc.Resolve(ctx, tx, plant))
			Expect(res.HasRules).To(BeFalse())
			Expect(res.NamesNothing).To(BeFalse())
			Expect(res.Copied).To(BeEmpty())
			Expect(res.Stored.Contains(global)).To(BeTrue())
		})

		It("Should copy each stored channel for the whole Core", func(ctx SpecContext) {
			createChannel(
				ctx, tx, nil, func(c *channel.Channel) { c.Virtual = true },
			)
			create(ctx, plant, resource.ID{}, every())
			Expect(copied(ctx)).To(Equal(map[channel.Key]replication.Samples{
				inRig: every(), inMotor: every(), global: every(), inEngine: every(),
			}))
		})

		It("Should leave out a metric that a person moved out of its folder", func(
			ctx SpecContext,
		) {
			var metrics []channel.Channel
			Expect(core.Channel.NewRetrieve().
				Where(channel.MatchGroups(core.Metrics.Folder())).
				Entries(&metrics).
				Exec(ctx, tx)).To(Succeed())
			// A calculation reads the two sizes, so they cannot move into a project.
			moved := MustBeOK(lo.Find(metrics, func(ch channel.Channel) bool {
				return strings.HasSuffix(ch.Name, "_cpu_percentage")
			}))
			Expect(core.Channel.NewWriter(tx).SetGroup(ctx, &rig, moved.Key())).
				To(Succeed())
			create(ctx, plant, group.ResourceID(rig), every())
			Expect(lo.Keys(copied(ctx))).To(ConsistOf(inRig, inMotor))
			Expect(Store(ctx, svc, tx, &replication.Rule{
				Link: plant, Targets: []resource.ID{channel.ResourceID(moved.Key())},
				Samples: every(),
			})).To(beInvalid(moved.Name + " cannot be copied. It is a metric"))
		})

		It("Should use the rule nearest to each channel", func(ctx SpecContext) {
			create(ctx, plant, resource.ID{}, every())
			create(
				ctx, plant, project.ResourceID(engine),
				reduced(2, telem.AggregationDecimate),
			)
			create(
				ctx, plant, group.ResourceID(rig),
				reduced(3, telem.AggregationDecimate),
			)
			create(
				ctx, plant, channel.ResourceID(inMotor),
				reduced(4, telem.AggregationDecimate),
			)
			Expect(copied(ctx)).To(Equal(map[channel.Key]replication.Samples{
				global:   every(),
				inEngine: reduced(2, telem.AggregationDecimate),
				inRig:    reduced(3, telem.AggregationDecimate),
				inMotor:  reduced(4, telem.AggregationDecimate),
			}))
		})

		It("Should leave out except, but not a nearer rule inside it", func(
			ctx SpecContext,
		) {
			create(
				ctx, plant, resource.ID{}, every(),
				group.ResourceID(rig), channel.ResourceID(global),
			)
			create(ctx, plant, channel.ResourceID(inMotor), every())
			Expect(lo.Keys(copied(ctx))).To(ConsistOf(inEngine, inMotor))
		})

		It("Should let the nearest entry of one rule decide", func(ctx SpecContext) {
			Expect(Store(ctx, svc, tx, &replication.Rule{
				Link: plant, Everything: true, Samples: every(),
				Targets: []resource.ID{channel.ResourceID(inMotor)},
				Except: []resource.ID{
					group.ResourceID(motor), channel.ResourceID(global),
				},
			})).To(Succeed())
			Expect(lo.Keys(copied(ctx))).To(ConsistOf(inRig, inMotor, inEngine))
		})

		It("Should leave out an entry of except that moved to another target", func(
			ctx SpecContext,
		) {
			tanks := createFolder(ctx, tx, "Tank farm", nil)
			inTanks := createChannel(ctx, tx, &tanks)
			r := replication.Rule{
				Link: plant, Samples: every(),
				Targets: []resource.ID{
					group.ResourceID(rig), group.ResourceID(tanks),
				},
				Except: []resource.ID{group.ResourceID(motor)},
			}
			Expect(Store(ctx, svc, tx, &r)).To(Succeed())
			Expect(core.Group.NewWriter(tx).
				SetParent(ctx, new(group.ResourceID(tanks)), motor)).To(Succeed())
			Expect(copied(ctx)).To(Equal(map[channel.Key]replication.Samples{
				inRig: every(), inTanks: every(),
			}))
		})

		It("Should ignore an entry of except that a move put around the target", func(
			ctx SpecContext,
		) {
			create(
				ctx, plant, group.ResourceID(rig), every(),
				group.ResourceID(motor),
			)
			Expect(lo.Keys(copied(ctx))).To(ConsistOf(inRig))
			w := core.Group.NewWriter(tx)
			Expect(w.SetParent(ctx, new(project.ResourceID(engine)), motor)).
				To(Succeed())
			Expect(w.SetParent(ctx, new(group.ResourceID(motor)), rig)).To(Succeed())
			Expect(lo.Keys(copied(ctx))).To(ConsistOf(inRig))
		})
	})

	Describe("Applied", func() {
		It("Should say what each link does with each channel", func(ctx SpecContext) {
			virtual := createChannel(
				ctx, tx, &rig, func(c *channel.Channel) { c.Virtual = true },
			)
			rule := create(
				ctx, plant, group.ResourceID(rig), every(),
				group.ResourceID(motor),
			)
			applied := MustSucceed(svc.Applied(
				ctx, tx, []link.Key{plant, cloud}, inRig, inMotor, virtual, global,
			))
			outcome := func(l link.Key, ch channel.Key) any {
				GinkgoHelper()
				return MustBeOK(lo.Find(applied, func(a replication.Applied) bool {
					return a.Link == l && a.Channel == ch
				})).Outcome.Variant
			}
			Expect(applied).To(HaveLen(8))
			Expect(outcome(plant, inRig)).
				To(Equal(replication.CopiedOutcome{Rule: rule}))
			Expect(outcome(plant, inMotor)).
				To(Equal(replication.LeftOutOutcome{Rule: rule}))
			Expect(outcome(plant, virtual)).To(Equal(replication.RefusedOutcome{
				Reason: "It is virtual, so it has no stored samples.",
			}))
			Expect(outcome(plant, global)).To(Equal(replication.UncoveredOutcome{}))
			Expect(outcome(cloud, inRig)).To(Equal(replication.UncoveredOutcome{}))
		})

		It("Should return an error for a channel that does not exist", func(
			ctx SpecContext,
		) {
			Expect(svc.Applied(
				ctx, tx, []link.Key{plant}, distchannel.NewKey(1, 1<<19),
			)).Error().To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Covers", func() {
		It("Should return the channels that a rule of the link copies", func(
			ctx SpecContext,
		) {
			virtual := createChannel(
				ctx, tx, &rig, func(c *channel.Channel) { c.Virtual = true },
			)
			create(
				ctx, plant, group.ResourceID(rig), every(),
				group.ResourceID(motor),
			)
			create(ctx, cloud, resource.ID{}, every())
			Expect(svc.Covers(ctx, tx, plant, inRig, inMotor, virtual, global)).
				To(ConsistOf(inRig))
			Expect(svc.Covers(ctx, tx, cloud, inRig, inMotor, virtual, global)).
				To(ConsistOf(inRig, inMotor, global))
		})

		It("Should return nothing for a link with no rule", func(ctx SpecContext) {
			create(ctx, cloud, resource.ID{}, every())
			Expect(svc.Covers(ctx, tx, plant, inRig)).To(BeEmpty())
		})

		It("Should leave out a channel that does not exist", func(ctx SpecContext) {
			create(ctx, plant, resource.ID{}, every())
			Expect(svc.Covers(
				ctx, tx, plant, inRig, distchannel.NewKey(1, 1<<19),
			)).To(ConsistOf(inRig))
		})
	})

	Describe("PreviewPaths", func() {
		// rule is a draft for everything.
		rule := func() replication.Rule {
			return replication.Rule{
				Policy: uuid.New(), Link: plant, Everything: true, Samples: every(),
			}
		}
		nameOf := func(ctx SpecContext, key channel.Key) string {
			GinkgoHelper()
			var ch channel.Channel
			Expect(core.Channel.NewRetrieve().
				Where(channel.MatchKeys(key)).
				Entry(&ch).
				Exec(ctx, tx)).To(Succeed())
			return ch.Name
		}

		It("Should give the paths of the projects it is asked for", func(
			ctx SpecContext,
		) {
			empty := project.Project{Name: "Tank farm"}
			Expect(core.Project.NewWriter(tx).Create(ctx, &empty)).To(Succeed())
			other := empty.Key
			Expect(svc.PreviewPaths(
				ctx, tx, rule(), []*project.Key{&engine, nil, &other},
			)).To(HaveExactElements(
				replication.ProjectPaths{Project: &engine, Paths: []string{
					"Vibration rig." + nameOf(ctx, inRig),
					"Vibration rig.Motor." + nameOf(ctx, inMotor),
					nameOf(ctx, inEngine),
				}},
				replication.ProjectPaths{Paths: []string{nameOf(ctx, global)}},
				replication.ProjectPaths{Project: &other, Paths: []string{}},
			))
		})

		It("Should leave out what a nearer rule copies", func(ctx SpecContext) {
			create(ctx, plant, group.ResourceID(motor), every())
			r := rule()
			r.Except = []resource.ID{project.ResourceID(engine)}
			Expect(svc.PreviewPaths(ctx, tx, r, []*project.Key{&engine})).
				To(HaveExactElements(HaveField("Paths", BeEmpty())))
			Expect(svc.PreviewPaths(ctx, tx, rule(), []*project.Key{&engine})).
				To(HaveExactElements(HaveField("Paths", HaveLen(2))))
		})

		It("Should refuse a rule that a save refuses", func(ctx SpecContext) {
			r := rule()
			r.Link = uuid.New()
			Expect(svc.PreviewPaths(ctx, tx, r, []*project.Key{nil})).Error().
				To(beInvalid("link: "))
		})
	})

	Describe("Draft", func() {
		policyOf := func(ctx context.Context, key replication.Key) replication.PolicyKey {
			GinkgoHelper()
			var r replication.Rule
			Expect(svc.NewRetrieve().
				Where(replication.MatchKeys(key)).
				Entry(&r).
				Exec(ctx, tx)).To(Succeed())
			return r.Policy
		}

		It("Should give one change for each way that channels are copied now", func(
			ctx SpecContext,
		) {
			whole := create(
				ctx, plant, project.ResourceID(engine),
				reduced(10, telem.AggregationAverage),
			)
			own := create(ctx, plant, channel.ResourceID(inMotor), every())
			p, keys := MustSucceed2(svc.Draft(
				ctx,
				tx,
				replication.Rule{
					Policy: uuid.New(), Link: plant, Everything: true, Samples: every(),
				},
			))
			Expect(p).To(Equal(replication.Preview{
				Changes: []replication.Change{{Channels: 1}},
				Nearer:  p.Nearer,
			}))
			Expect(p.Nearer).To(ConsistOf(whole, own))
			Expect(keys).To(ConsistOf(global))
			p, keys = MustSucceed2(svc.Draft(ctx, tx, replication.Rule{
				Policy:  uuid.New(),
				Link:    plant,
				Targets: []resource.ID{group.ResourceID(rig)},
				Samples: every(),
			}))
			Expect(p).To(Equal(replication.Preview{
				Changes: []replication.Change{{
					Channels: 1,
					Rule:     &whole,
					Samples:  new(reduced(10, telem.AggregationAverage)),
				}},
				Nearer: []replication.Key{own},
			}))
			Expect(keys).To(ConsistOf(inRig))
		})

		It("Should list each rule with a target inside one of several", func(
			ctx SpecContext,
		) {
			first := create(ctx, plant, channel.ResourceID(inEngine), every())
			second := replication.Rule{
				Link: plant, Samples: every(), Targets: []resource.ID{
					channel.ResourceID(global), channel.ResourceID(inMotor),
				},
			}
			Expect(Store(ctx, svc, tx, &second)).To(Succeed())
			create(ctx, plant, channel.ResourceID(createChannel(ctx, tx, nil)), every())
			p, keys := MustSucceed2(svc.Draft(ctx, tx, replication.Rule{
				Policy: uuid.New(),
				Link:   plant, Samples: every(), Targets: []resource.ID{
					project.ResourceID(engine), group.ResourceID(motor),
				},
			}))
			Expect(p.Nearer).To(ConsistOf(first, second.Key))
			Expect(keys).To(ConsistOf(inRig))
		})

		It("Should put the channels that no rule copies now first", func(
			ctx SpecContext,
		) {
			create(ctx, cloud, resource.ID{}, every())
			own := create(ctx, plant, resource.ID{}, every(), group.ResourceID(rig))
			p, keys := MustSucceed2(svc.Draft(ctx, tx, replication.Rule{
				Policy: policyOf(
					ctx,
					own,
				),
				Link:       plant,
				Everything: true,
				Samples:    every(),
			}))
			Expect(p).To(Equal(replication.Preview{Changes: []replication.Change{
				{Channels: 2},
				{Channels: 2, Rule: &own, Samples: new(every())},
			}, Nearer: []replication.Key{}}))
			Expect(keys).To(ConsistOf(inRig, inMotor, global, inEngine))
		})

		It("Should count the channels that no rule copies any more", func(
			ctx SpecContext,
		) {
			own := create(ctx, plant, resource.ID{}, every())
			p, keys := MustSucceed2(svc.Draft(ctx, tx, replication.Rule{
				Policy: policyOf(ctx, own),
				Link:   plant, Everything: true,
				Except:  []resource.ID{group.ResourceID(rig)},
				Samples: every(),
			}))
			Expect(p).To(Equal(replication.Preview{
				Changes: []replication.Change{
					{Channels: 2, Rule: &own, Samples: new(every())},
				},
				Stopped: 2,
				Nearer:  []replication.Key{},
			}))
			Expect(keys).To(ConsistOf(global, inEngine))
		})

		It("Should accept an entry of except that a move took out of the target", func(
			ctx SpecContext,
		) {
			own := create(
				ctx, plant, group.ResourceID(rig), every(),
				group.ResourceID(motor),
			)
			Expect(core.Group.NewWriter(tx).SetParent(
				ctx, new(project.ResourceID(engine)), motor,
			)).To(Succeed())
			p, keys := MustSucceed2(svc.Draft(ctx, tx, replication.Rule{
				Policy:  policyOf(ctx, own),
				Link:    plant,
				Targets: []resource.ID{group.ResourceID(rig)},
				Except:  []resource.ID{group.ResourceID(motor)},
				Samples: reduced(2, telem.AggregationAverage),
			}))
			Expect(p).To(Equal(replication.Preview{
				Changes: []replication.Change{
					{Channels: 1, Rule: &own, Samples: new(every())},
				},
				Nearer: []replication.Key{},
			}))
			Expect(keys).To(ConsistOf(inRig))
		})

		It("Should refuse an entry of except that does not exist", func(
			ctx SpecContext,
		) {
			p, keys, err := svc.Draft(ctx, tx, replication.Rule{
				Policy:     uuid.New(),
				Link:       plant,
				Everything: true,
				Except:     []resource.ID{group.ResourceID(uuid.New())},
				Samples:    every(),
			})
			Expect(err).To(beInvalid("except.0: does not exist"))
			Expect(p).To(BeZero())
			Expect(keys).To(BeEmpty())
		})

		It("Should store nothing", func(ctx SpecContext) {
			MustSucceed2(svc.Draft(
				ctx,
				tx,
				replication.Rule{
					Policy: uuid.New(), Link: plant, Everything: true, Samples: every(),
				},
			))
			Expect(svc.NewRetrieve().Count(ctx, tx)).To(BeZero())
		})

		It("Should refuse a rule that a save refuses", func(ctx SpecContext) {
			p, keys, err := svc.Draft(ctx, tx, replication.Rule{
				Policy:     uuid.New(),
				Link:       plant,
				Everything: true,
				Samples:    reduced(0, telem.AggregationMinMax),
			})
			Expect(err).To(beInvalid("samples.rate"))
			Expect(p).To(BeZero())
			Expect(keys).To(BeEmpty())
		})

		It("Should refuse the folder of the metrics", func(ctx SpecContext) {
			Expect(svc.ResolveDraft(ctx, tx, replication.Rule{
				Policy: uuid.New(), Link: plant, Samples: every(),
				Targets: []resource.ID{group.ResourceID(core.Metrics.Folder())},
			})).Error().To(beInvalid(
				"targets.0: the metrics of a Core are never copied",
			))
		})

		DescribeTable("Should refuse",
			func(ctx SpecContext, r func() replication.Rule, path string) {
				p, keys, err := svc.Draft(ctx, tx, r())
				Expect(err).To(
					SatisfyAll(beInvalid(path), beInvalid("does not exist")),
				)
				Expect(p).To(BeZero())
				Expect(keys).To(BeEmpty())
			},
			Entry("a link that does not exist", func() replication.Rule {
				return replication.Rule{
					Policy:     uuid.New(),
					Link:       uuid.New(),
					Everything: true,
					Samples:    every(),
				}
			}, "link: "),
			Entry("a target that does not exist", func() replication.Rule {
				return replication.Rule{
					Policy: uuid.New(), Link: plant,
					Targets: []resource.ID{group.ResourceID(uuid.New())},
					Samples: every(),
				}
			}, "targets.0: "),
		)
	})
})
