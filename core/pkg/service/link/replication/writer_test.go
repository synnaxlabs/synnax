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
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/slot"
	. "github.com/synnaxlabs/synnax/pkg/service/link/replication/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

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

	DescribeTable("CheckSamples should refuse a rate that gives no slots",
		func(rate telem.Rate, aggregation telem.Aggregation) {
			Expect(replication.CheckSamples(reduced(rate, aggregation))).
				To(beInvalid("samples.rate: must be above 0"))
		},
		Entry("of zero", telem.Rate(0), telem.AggregationDecimate),
		Entry("below zero", telem.Rate(-1), telem.AggregationAverage),
		Entry("that is no number", telem.Rate(math.NaN()), telem.AggregationMinMax),
		Entry("without end", telem.Rate(math.Inf(1)), telem.AggregationAverage),
		Entry("above one a nanosecond", 2*telem.MaxRate, telem.AggregationAverage),
		Entry("below one a lifetime", telem.Rate(1e-12), telem.AggregationMinMax),
	)

	DescribeTable("CheckSamples should accept",
		func(samples replication.Samples) {
			Expect(replication.CheckSamples(samples)).To(Succeed())
		},
		Entry("every sample", every()),
		Entry("one a nanosecond", reduced(telem.MaxRate, telem.AggregationDecimate)),
		Entry("one a day", reduced(1.0/86400, telem.AggregationAverage)),
		Entry("a few a second", reduced(2.5, telem.AggregationMinMax)),
	)

	It("CheckParts should accept parts that do not exist", func() {
		folder := group.ResourceID(uuid.New())
		Expect(replication.CheckParts(
			[]resource.ID{project.ResourceID(uuid.New()), folder},
			[]resource.ID{channel.ResourceID(5)},
		)).To(Succeed())
	})

	DescribeTable("CheckParts should refuse what is no part",
		func(id resource.ID, reason string) {
			part := group.ResourceID(uuid.New())
			Expect(replication.CheckParts([]resource.ID{part, id}, nil)).
				To(beInvalid("targets.1: " + reason))
			Expect(replication.CheckParts([]resource.ID{part}, []resource.ID{id})).
				To(beInvalid("except.0: " + reason))
		},
		Entry("of another type", resource.ID{Type: resource.TypeUser, Key: "a"},
			"must be a project, a folder, or a channel"),
		Entry("with a malformed channel key",
			resource.ID{Type: resource.TypeChannel, Key: "speed"},
			`"speed" is not a valid channel key`),
		Entry("with a malformed folder key",
			resource.ID{Type: resource.TypeGroup, Key: "Motor"}, "invalid group key"),
	)

	DescribeTable("Should find the rules for everything, or the others",
		func(ctx SpecContext, everything bool) {
			Expect(Store(
				ctx, svc, tx,
				&replication.Rule{Link: plant, Everything: true, Samples: every()},
				&replication.Rule{
					Link:    plant,
					Targets: []resource.ID{group.ResourceID(rig)},
					Samples: every(),
				},
			)).To(Succeed())
			var got []replication.Rule
			Expect(svc.NewRetrieve().
				Where(replication.MatchEverything(everything)).
				Entries(&got).
				Exec(ctx, tx)).To(Succeed())
			Expect(got).To(HaveExactElements(HaveField("Everything", everything)))
		},
		Entry("for everything", true),
		Entry("for the others", false),
	)

	Describe("Delete", func() {
		It("Should delete the rule, and do nothing the second time", func(
			ctx SpecContext,
		) {
			r := replication.Rule{Link: plant, Everything: true, Samples: every()}
			Expect(Store(ctx, svc, tx, &r)).To(Succeed())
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
				rules := []*replication.Rule{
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
				Expect(Store(ctx, svc, tx, rules...)).To(Succeed())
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
			Expect(Store(
				ctx, svc, tx,
				&replication.Rule{Link: plant, Everything: true, Samples: every()},
				&replication.Rule{Link: cloud, Everything: true, Samples: every()},
			)).To(Succeed())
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
				Expect(Store(ctx, svc, tx, &r)).To(Succeed())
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
				r.Targets = []resource.ID{group.ResourceID(rig)}
				Expect(Store(ctx, svc, tx, &r)).To(Succeed())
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
			Expect(Store(ctx, svc, tx, &r)).To(Succeed())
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
			Expect(Store(ctx, svc, tx, &r)).To(Succeed())
			Expect(core.Channel.NewWriter(tx).Delete(ctx, ch, false)).To(Succeed())
			Expect(retrieve(ctx, r.Key).Except).To(BeEmpty())
		})
	})
})
