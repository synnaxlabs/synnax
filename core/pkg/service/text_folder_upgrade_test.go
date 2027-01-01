// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"fmt"
	"strconv"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Folder text upgrade", func() {
	DescribeTable(
		"Should keep and report once a read beside a captured read of another "+
			"channel, when a built-in in the same folder holds its old name",
		func(ctx SpecContext, name string) {
			n := testutil.NewNode(ctx)
			stand := folder(name)
			// The text passes read "pt" as the user's channel, the higher key, which
			// the built-in of the name in its folder takes from it. The top-level
			// folder takes "Metrics" from the channel.
			stored := storeV062(
				ctx,
				n,
				[]string{"pt", "pt", channelv1.MetricsFolder, "doubled"},
				func(cs []channelv1.Channel) {
					cs[0].Internal, cs[0].Group = true, &stand.Key
					cs[1].Group = &stand.Key
					cs[3].Expression = "y := Metrics * 1.0\nMetrics := 2.0\n" +
						"return y + Metrics + pt"
				},
				stand,
				folder(channelv1.MetricsFolder),
			)
			program := "x := Metrics * 1.0\nMetrics := 2.0\ny := pt * 1.0"
			body := "{\n\ty := Metrics * 1.0\n\tMetrics := 2.0\n" +
				"\treturn y + Metrics + pt\n}"
			arcs := storeArcs(ctx, n, []string{program}, []string{body})
			MustOpenContext(layer.Open(ctx, n))
			names := namesOf(ctx, n, stored)
			Expect(names[stored[1].Key()]).To(Equal("pt_2"))
			Expect(names[stored[2].Key()]).To(Equal("Metrics_2"))
			Expect(expressionOf(ctx, n, stored[3].Key())).
				To(Equal(stored[3].Expression))
			Expect(sourceOf(ctx, n, arcs[0])).To(Equal(program))
			Expect(sourceOf(ctx, n, arcs[1])).To(Equal(body))
			kept := keptStatuses(ctx, n)
			descriptions := make([]string, 0, len(kept))
			for _, s := range kept {
				descriptions = append(descriptions, s.Description)
			}
			Expect(descriptions).To(ContainElement(
				`The upgrade renamed channel "pt" to "pt_2", but the text of ` +
					`calculated channel "doubled" still reads the old name at line ` +
					`3, column 22, because the upgrade keeps a whole text when a ` +
					`symbol that it declares holds the name of one of its reads. ` +
					`Edit the text so that it reads the channel.`,
			))
			again := func(_ gorp.Context, s *status.Status[any]) (bool, error) {
				return s.Message == "Kept a channel name in text", nil
			}
			Expect(gorp.NewRetrieve[status.Key, *status.Status[any]]().
				Where(gorp.Match(again)).
				Count(ctx, n.DB)).To(BeZero())
		},
		Entry("a folder that a path names bare", "stand"),
		Entry("a folder that a path names in quotes", "Stand A"),
	)

	It("Should write in quotes the path of a renamed channel under a folder with a "+
		"space", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		stand, plant := folder("Stand A"), folder("plant")
		plant.Parent = &resource.ID{Type: resource.TypeGroup, Key: stand.Key.String()}
		stored := storeV062(
			ctx,
			n,
			[]string{"pt", "pt", "doubled"},
			func(cs []channelv1.Channel) {
				cs[0].Internal, cs[0].Group = true, &plant.Key
				cs[1].Group = &plant.Key
				cs[2].Expression = "return pt * 2"
			},
			stand,
			plant,
		)
		arcs := storeArcs(ctx, n, []string{"x := pt"}, []string{"{ return pt }"})
		MustOpenContext(layer.Open(ctx, n))
		Expect(namesOf(ctx, n, stored)[stored[1].Key()]).To(Equal("pt_2"))
		Expect(
			expressionOf(ctx, n, stored[2].Key()),
		).To(Equal("return 'Stand A.plant.pt_2' * 2"))
		Expect(sourceOf(ctx, n, arcs[0])).To(Equal("x := 'Stand A.plant.pt_2'"))
		Expect(sourceOf(ctx, n, arcs[1])).To(Equal("{ return 'Stand A.plant.pt_2' }"))
		Expect(keptStatuses(ctx, n)).To(BeEmpty())
	})

	It("Should write the path of a channel in place of its key in an Arc", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		stand := folder("Stand A")
		stored := storeV062(
			ctx,
			n,
			[]string{"pt", "pt"},
			func(cs []channelv1.Channel) {
				cs[0].Internal, cs[0].Group = true, &stand.Key
				cs[1].Group = &stand.Key
			},
			stand,
		)
		const program = "func f(c chan f32) { c = 5.0 }\ninterval(1s) -> f(c=%s)"
		arcs := storeArcs(ctx, n, []string{
			fmt.Sprintf(program, strconv.Itoa(int(stored[1].Key()))),
			fmt.Sprintf(program, "4000000"),
		}, nil)
		MustOpenContext(layer.Open(ctx, n))
		Expect(namesOf(ctx, n, stored)[stored[1].Key()]).To(Equal("pt_2"))
		Expect(sourceOf(ctx, n, arcs[0])).
			To(Equal(fmt.Sprintf(program, "'Stand A.pt_2'")))
		Expect(sourceOf(ctx, n, arcs[1])).To(Equal(fmt.Sprintf(program, "4000000")))
	})

	// A v0.62 Core moved a folder with no check of its own chain, so a store can hold a
	// folder whose chain comes back to it.
	It("Should open a v0.62 store that holds a channel in a folder whose chain comes "+
		"back to itself", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		plant, rig := folder("plant"), folder("rig")
		plant.Parent = &resource.ID{Type: resource.TypeGroup, Key: rig.Key.String()}
		rig.Parent = &resource.ID{Type: resource.TypeGroup, Key: plant.Key.String()}
		storeV062(
			ctx,
			n,
			[]string{"pt"},
			func(cs []channelv1.Channel) { cs[0].Group = &plant.Key },
			plant,
			rig,
		)
		MustOpenContext(layer.Open(ctx, n))
	}, SpecTimeout(30*time.Second))
})
