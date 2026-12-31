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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/retention"
	"github.com/synnaxlabs/x/search"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Resources", func() {
	var tx gorp.Tx
	BeforeEach(func() { tx = DeferClose(db.OpenTx()) })

	DescribeTable("Should name a rule by its target",
		func(ctx SpecContext, target func(SpecContext) *resource.ID, name string) {
			r := retention.Rule{Target: target(ctx)}
			Expect(svc.NewWriter(tx).Create(ctx, &r)).To(Succeed())
			id := retention.ResourceID(r.Key)
			Expect(id).To(Equal(resource.ID{
				Type: resource.TypeRetentionRule,
				Key:  r.Key.String(),
			}))
			Expect(svc.Resources().Retrieve(ctx, tx, []resource.ID{id})).
				To(Equal([]resource.Resource{{ID: id, Name: name}}))
		},
		Entry("a folder", func(ctx SpecContext) *resource.ID {
			return new(group.ResourceID(createFolder(ctx, tx, "Vibration rig").Key))
		}, "Vibration rig"),
		Entry("a project", func(ctx SpecContext) *resource.ID {
			p := project.Project{Name: "Engine"}
			Expect(projects.NewWriter(tx).Create(ctx, &p)).To(Succeed())
			return new(project.ResourceID(p.Key))
		}, "Engine"),
		Entry("a channel", func(ctx SpecContext) *resource.ID {
			ch := channel.Channel{
				Handle:   "fuel_pressure",
				DataType: telem.Float64T,
				Virtual:  true,
			}
			Expect(channels.NewWriter(tx).Create(ctx, &ch)).To(Succeed())
			return new(channel.ResourceID(ch.Key()))
		}, "fuel_pressure"),
		Entry("a channel with a name", func(ctx SpecContext) *resource.ID {
			ch := channel.Channel{
				Handle:   "fuel_pressure",
				Name:     "Fuel pressure (psi)",
				DataType: telem.Float64T,
				Virtual:  true,
			}
			Expect(channels.NewWriter(tx).Create(ctx, &ch)).To(Succeed())
			return new(channel.ResourceID(ch.Key()))
		}, "Fuel pressure (psi)"),
		Entry(
			"the whole Core",
			func(SpecContext) *resource.ID { return nil },
			"Whole Core",
		),
	)

	It("Should leave out a rule that does not exist", func(ctx SpecContext) {
		Expect(svc.Resources().Retrieve(
			ctx, tx, []resource.ID{retention.ResourceID(uuid.New())},
		)).To(BeEmpty())
	})

	DescribeTable("Should refuse a malformed key", func(ctx SpecContext, key string) {
		Expect(svc.Resources().Retrieve(
			ctx, tx, []resource.ID{{Type: resource.TypeRetentionRule, Key: key}},
		)).Error().To(MatchError(validate.ErrValidation))
	},
		Entry("text", "rig"),
		Entry("a key with braces", "{9a1f4c52-3a4e-4d0e-8f0b-0d6a1f1b7c11}"),
	)

	It("Should leave rules out of each search, list, and tree", func(ctx SpecContext) {
		folder := createFolder(ctx, tx, channeltestutil.UniqueChannelName())
		Expect(svc.NewWriter(tx).Create(ctx, &retention.Rule{
			Target: new(group.ResourceID(folder.Key)),
		})).To(Succeed())
		Expect(MustSucceed(svc.Resources().Search(
			ctx,
			tx,
			search.Query[resource.ID]{Term: folder.Name},
		)).Keys).To(BeEmpty())
		Expect(svc.Resources().List(ctx, tx, 100, nil)).To(BeEmpty())
		Expect(svc.Resources().Placed(ctx, tx)).To(BeEmpty())
	})
})
