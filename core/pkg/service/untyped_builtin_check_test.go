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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Untyped built-in holders at start", func() {
	const taskCmd = "sy_task_cmd"
	untypedCalc := func(c *channelv1.Channel) {
		c.DataType = ""
		c.Expression = "x f32 := 1.0"
	}
	expectBuiltIn := func(
		ctx SpecContext,
		n testutil.Node,
		l *service.Layer,
		name string,
	) {
		GinkgoHelper()
		var ch channel.Channel
		Expect(l.Channel.NewRetrieve().
			Where(channel.MatchNames(name)).
			Entry(&ch).
			Exec(ctx, n.DB)).To(Succeed())
		Expect(l.Channel.IsBuiltIn(ch.Key())).To(BeTrue())
	}

	It("Should start on untyped calculations that hold two built-in names",
		func(ctx SpecContext) {
			const lineplotSet = "sy_lineplot_set"
			n := testutil.NewNode(ctx)
			stored := storeV062(
				ctx,
				n,
				[]string{taskCmd, lineplotSet},
				func(cs []channelv1.Channel) {
					untypedCalc(&cs[0])
					untypedCalc(&cs[1])
				},
			)
			l := MustOpenContext(svctestutil.OpenLayer(ctx, n))
			expectBuiltIn(ctx, n, l, taskCmd)
			expectBuiltIn(ctx, n, l, lineplotSet)
			Expect(namesOf(ctx, n, stored)).To(Equal(map[channel.Key]string{
				stored[0].Key(): taskCmd + "_2",
				stored[1].Key(): lineplotSet + "_2",
			}))
			Expect(renameStatuses(ctx, n)).
				To(SatisfyAll(HaveKey(taskCmd+"_2"), HaveKey(lineplotSet+"_2")))
		})

	It("Should move an untyped calculation past a name that another channel holds",
		func(ctx SpecContext) {
			n := testutil.NewNode(ctx)
			stored := storeV062(
				ctx,
				n,
				[]string{taskCmd, taskCmd + "_2"},
				func(cs []channelv1.Channel) { untypedCalc(&cs[0]) },
			)
			l := MustOpenContext(svctestutil.OpenLayer(ctx, n))
			expectBuiltIn(ctx, n, l, taskCmd)
			Expect(namesOf(ctx, n, stored)).To(Equal(map[channel.Key]string{
				stored[0].Key(): taskCmd + "_3",
				stored[1].Key(): taskCmd + "_2",
			}))
		})

	DescribeTable("A top-level folder that holds the first free name",
		func(ctx SpecContext, edit func([]channelv1.Channel)) {
			n := testutil.NewNode(ctx)
			stored := storeV062(ctx, n, []string{taskCmd}, edit, folder(taskCmd+"_2"))
			l := MustOpenContext(svctestutil.OpenLayer(ctx, n))
			expectBuiltIn(ctx, n, l, taskCmd)
			Expect(namesOf(ctx, n, stored)).
				To(HaveKeyWithValue(stored[0].Key(), taskCmd+"_3"))
			Expect(renameStatuses(ctx, n)).To(HaveKey(taskCmd + "_3"))
		},
		Entry("Should move an untyped calculation past the folder",
			func(cs []channelv1.Channel) { untypedCalc(&cs[0]) },
		),
		Entry("Should move a channel of another data type past the folder",
			func([]channelv1.Channel) {},
		),
	)

	It("Should start on an untyped calculation that holds the metrics folder name",
		func(ctx SpecContext) {
			n := testutil.NewNode(ctx)
			stored := storeV062(
				ctx,
				n,
				[]string{channelv1.MetricsFolder},
				func(cs []channelv1.Channel) { untypedCalc(&cs[0]) },
			)
			MustOpenContext(svctestutil.OpenLayer(ctx, n))
			Expect(namesOf(ctx, n, stored)).
				To(HaveKeyWithValue(
					stored[0].Key(),
					Not(Equal(channelv1.MetricsFolder)),
				))
		})
})
