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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication"
	. "github.com/synnaxlabs/synnax/pkg/service/link/replication/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/search"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Resources", func() {
	var tx gorp.Tx
	BeforeEach(func() { tx = DeferClose(core.DB.OpenTx()) })

	DescribeTable("Should name a rule by its targets",
		func(ctx SpecContext, targets func(SpecContext) []resource.ID, name string) {
			r := replication.Rule{Link: plant, Targets: targets(ctx), Samples: every()}
			r.Everything = len(r.Targets) == 0
			Expect(Store(ctx, svc, tx, &r)).To(Succeed())
			id := replication.ResourceID(r.Key)
			Expect(svc.Resources().Retrieve(ctx, tx, []resource.ID{id})).
				To(Equal([]resource.Resource{{ID: id, Name: name}}))
		},
		Entry("a folder", func(ctx SpecContext) []resource.ID {
			return []resource.ID{
				group.ResourceID(createFolder(ctx, tx, "Vibration rig", nil)),
			}
		}, "Vibration rig"),
		Entry("several", func(ctx SpecContext) []resource.ID {
			return []resource.ID{
				group.ResourceID(createFolder(ctx, tx, "Vibration rig", nil)),
				channel.ResourceID(createChannel(ctx, tx, nil)),
				project.ResourceID(createProject(ctx, tx)),
			}
		}, "Vibration rig and 2 more"),
		Entry("a project", func(ctx SpecContext) []resource.ID {
			return []resource.ID{project.ResourceID(createProject(ctx, tx))}
		}, "Engine"),
		Entry("a channel", func(ctx SpecContext) []resource.ID {
			return []resource.ID{channel.ResourceID(createChannel(
				ctx, tx, nil, func(ch *channel.Channel) { ch.Name = "fuel_pressure" },
			))}
		}, "fuel_pressure"),
		Entry(
			"the whole Core",
			func(SpecContext) []resource.ID { return nil },
			"Whole Core",
		),
	)

	It("Should name a destination by its link", func(ctx SpecContext) {
		Expect(svc.NewWriter(tx).SetDestination(
			ctx, replication.Destination{Link: plant, KeepDeleted: true},
		)).To(Succeed())
		id := replication.DestinationID(plant)
		Expect(svc.DestinationResources().Retrieve(
			ctx, tx, []resource.ID{id, replication.DestinationID(cloud)},
		)).To(Equal([]resource.Resource{{ID: id, Name: "Plant Core"}}))
	})

	DescribeTableSubtree("A provider",
		func(provider func() resource.Provider, idOf func(uuid.UUID) resource.ID) {
			It("Should leave out a record that does not exist", func(ctx SpecContext) {
				Expect(provider().Retrieve(ctx, tx, []resource.ID{idOf(uuid.New())})).
					To(BeEmpty())
			})

			DescribeTable("Should refuse a malformed key",
				func(ctx SpecContext, key string) {
					id := idOf(uuid.New())
					id.Key = key
					Expect(provider().Retrieve(ctx, tx, []resource.ID{id})).Error().
						To(MatchError(validate.ErrValidation))
				},
				Entry("text", "rig"),
				Entry("a key with braces", "{9a1f4c52-3a4e-4d0e-8f0b-0d6a1f1b7c11}"),
			)

			It("Should leave its records out of each search and list", func(
				ctx SpecContext,
			) {
				w := svc.NewWriter(tx)
				Expect(Store(ctx, svc, tx, &replication.Rule{
					Link: plant, Everything: true, Samples: every(),
				})).To(Succeed())
				Expect(w.SetDestination(
					ctx, replication.Destination{Link: plant},
				)).To(Succeed())
				for _, term := range []string{"Whole Core", "Plant Core"} {
					Expect(MustSucceed(provider().Search(
						ctx, tx, search.Query[resource.ID]{Term: term},
					)).Keys).To(BeEmpty())
				}
				Expect(provider().List(ctx, tx, 100, nil)).To(BeEmpty())
				Expect(provider().Placed(ctx, tx)).To(BeEmpty())
			})
		},
		Entry("of rules",
			func() resource.Provider { return svc.Resources() },
			replication.ResourceID,
		),
		Entry("of destinations",
			func() resource.Provider { return svc.DestinationResources() },
			replication.DestinationID,
		),
	)
})
