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
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	groupv1 "github.com/synnaxlabs/synnax/pkg/service/group/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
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

	// layout places an untyped calculation that holds taskCmd, and the names around it.
	type layout struct {
		// nested puts the holder in a folder of its own.
		nested bool
		// beside names folders beside the holder.
		beside []string
		// top names folders at the top level.
		top []string
		// channels names other channels at the top level.
		channels []string
		// want is the name that the holder must take.
		want string
	}
	DescribeTable("Free names past folders and channels",
		func(ctx SpecContext, at layout) {
			n := testutil.NewNode(ctx)
			home := folder(UniqueChannelName())
			var (
				folders []groupv1.Group
				parent  *resource.ID
			)
			if at.nested {
				folders = append(folders, home)
				parent = new(group.ResourceID(home.Key))
			}
			for _, name := range at.beside {
				f := folder(name)
				f.Parent = parent
				folders = append(folders, f)
			}
			for _, name := range at.top {
				folders = append(folders, folder(name))
			}
			stored := storeV062(
				ctx,
				n,
				append([]string{taskCmd}, at.channels...),
				func(cs []channelv1.Channel) {
					untypedCalc(&cs[0])
					if at.nested {
						cs[0].Group = &home.Key
					}
				},
				folders...,
			)
			l := MustOpenContext(svctestutil.OpenLayer(ctx, n))
			expectBuiltIn(ctx, n, l, taskCmd)
			Expect(namesOf(ctx, n, stored)).
				To(HaveKeyWithValue(stored[0].Key(), at.want))
			Expect(renameStatuses(ctx, n)).To(HaveKey(at.want))
		},
		Entry("Should skip two folders in a row", layout{
			beside: []string{taskCmd + "_2", taskCmd + "_3"},
			want:   taskCmd + "_4",
		}),
		Entry("Should skip a folder and then a channel", layout{
			beside:   []string{taskCmd + "_2"},
			channels: []string{taskCmd + "_3"},
			want:     taskCmd + "_4",
		}),
		Entry("Should skip a folder beside a holder in a folder", layout{
			nested: true,
			beside: []string{taskCmd + "_2"},
			want:   taskCmd + "_3",
		}),
		Entry("Should take a name that only a folder at another level holds", layout{
			nested: true,
			top:    []string{taskCmd + "_2"},
			want:   taskCmd + "_2",
		}),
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
