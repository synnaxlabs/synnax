// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Calculations in projects", func() {
	var (
		db             *gorp.DB
		groups         *group.Service
		channels       *channel.Service
		svc            *calculation.Service
		stand3, stand4 *project.Key
		// folder3 and folder4 share one name in two projects, and hold at3 and at4,
		// which share the path.
		folder3, folder4 group.Group
		at3, at4         channel.Channel
		path             string
	)
	create := func(ctx SpecContext, ch channel.Channel) channel.Channel {
		GinkgoHelper()
		ch.DataType, ch.Virtual = telem.Float32T, true
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	BeforeEach(func(ctx SpecContext) {
		node := disttestutil.NewNode(ctx)
		db = node.DB
		groups = OpenGroups(ctx, db)
		statuses := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		channels = MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
			Channel: node.Channel,
			TS:      node.Storage.TS,
			Framer:  node.Framer,
			DB:      db,
			HostKey: node.Identity.HostKey,
			Status:  statuses,
			Group:   groups,
		}))
		svc = openCalculations(ctx, node, channels)
		MustOpen(project.OpenService(ctx, project.ServiceConfig{DB: db}))
		createProject := func(name string) *project.Key {
			GinkgoHelper()
			p := project.Project{Key: uuid.New(), Name: name}
			Expect(gorp.WrapWriter[project.Key, *project.Project](db).Set(ctx, &p)).
				To(Succeed())
			return &p.Key
		}
		stand3, stand4 = createProject("stand_3"), createProject("stand_4")
		createFolder := func(p project.Key) group.Group {
			GinkgoHelper()
			g := group.Group{
				Name:   "pressure",
				Scope:  resource.TypeChannel,
				Parent: new(project.ResourceID(p)),
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groups.NewWriter(tx).Create(ctx, &g)
			})).To(Succeed())
			return g
		}
		folder3, folder4 = createFolder(*stand3), createFolder(*stand4)
		at3 = create(ctx, channel.Channel{Name: "pt_01", Group: &folder3.Key})
		at4 = create(ctx, channel.Channel{Name: "pt_01", Group: &folder4.Key})
		path = "pressure.pt_01"
	})
	// createOutput creates a calculation of expression with the given output.
	createOutput := func(
		ctx SpecContext,
		expression string,
		output channel.Channel,
	) (calculation.Calculation, error) {
		c := calculation.Calculation{Expression: expression}
		if err := db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := svc.NewWriter(tx).CreateOutput(ctx, &c, output)
			return err
		}); err != nil {
			return calculation.Calculation{}, err
		}
		return c, nil
	}
	stored := func(ctx SpecContext, k channel.Key) channel.Channel {
		GinkgoHelper()
		var ch channel.Channel
		Expect(channels.NewRetrieve().
			Where(channel.MatchKeys(k)).
			Entry(&ch).
			Exec(ctx, db)).To(Succeed())
		return ch
	}

	DescribeTable(
		"Should read the channels of the project of the output",
		func(ctx SpecContext, output func() (channel.Channel, project.Key, channel.Key)) {
			ch, proj, read := output()
			c := MustSucceed(createOutput(ctx, "return "+path+" * 2", ch))
			Expect(c.Reads).To(ConsistOf(read))
			Expect(stored(ctx, c.Output).Project).To(HaveValue(Equal(proj)))
			text, ok := MustSucceed2(svc.ReadText(ctx, db, c.Key))
			Expect(ok).To(BeTrue())
			Expect(text).To(Equal(resolver.Text{
				Source:  "return " + path + " * 2",
				Project: &proj,
				Output:  c.Output,
			}))
		},
		Entry("in a folder of a project", func() (
			channel.Channel, project.Key, channel.Key,
		) {
			return channel.Channel{Name: "doubled", Group: &folder3.Key},
				*stand3, at3.Key()
		}),
		Entry("in the folder of that name of another project", func() (
			channel.Channel, project.Key, channel.Key,
		) {
			return channel.Channel{Name: "doubled", Group: &folder4.Key},
				*stand4, at4.Key()
		}),
		Entry("at the top of a project", func() (
			channel.Channel, project.Key, channel.Key,
		) {
			return channel.Channel{Name: "doubled", Project: stand4},
				*stand4, at4.Key()
		}),
	)

	It("Should refuse a Core-wide calculation that reads a channel of a project", func(
		ctx SpecContext,
	) {
		Expect(createOutput(
			ctx, "return "+path, channel.Channel{Name: "doubled"},
		)).Error().To(MatchError(ContainSubstring(path)))
	})

	It("Should read a new expression in the project of the output", func(
		ctx SpecContext,
	) {
		wide := create(ctx, channel.Channel{Name: "ambient"})
		c := MustSucceed(createOutput(
			ctx, "return ambient", channel.Channel{Name: "doubled", Project: stand4},
		))
		Expect(c.Reads).To(ConsistOf(wide.Key()))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := svc.NewWriter(tx).Apply(ctx, c.Key,
				calculation.NewSetExpressionAction(calculation.SetExpressionPayload{
					Expression: "return " + path,
				}),
			)
			return err
		})).To(Succeed())
		var next calculation.Calculation
		Expect(svc.NewRetrieve().
			Where(calculation.MatchKeys(c.Key)).
			Entry(&next).
			Exec(ctx, db)).To(Succeed())
		Expect(next.Reads).To(ConsistOf(at4.Key()))
	})
})
