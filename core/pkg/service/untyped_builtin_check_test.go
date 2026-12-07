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
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	groupv1 "github.com/synnaxlabs/synnax/pkg/service/group/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Untyped built-in holders at start", func() {
	const taskCmd = "sy_task_cmd"
	untypedCalc := func(c *channelv1.Channel) {
		c.DataType = ""
		c.Expression = "x f32 := 1.0"
	}
	// expectBuiltin expects the top-level channel named name to be built in. A channel
	// in a folder can hold the name too.
	expectBuiltin := func(
		ctx SpecContext,
		n testutil.Node,
		l *service.Layer,
		name string,
	) {
		GinkgoHelper()
		var chs []channel.Channel
		Expect(l.Channel.NewRetrieve().
			Where(channel.MatchNames(name)).
			Entries(&chs).
			Exec(ctx, n.DB)).To(Succeed())
		top := slices.DeleteFunc(
			chs,
			func(ch channel.Channel) bool { return ch.Group != nil },
		)
		Expect(top).To(HaveLen(1))
		Expect(l.Channel.IsBuiltin(top[0].Key())).To(BeTrue())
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
			expectBuiltin(ctx, n, l, taskCmd)
			expectBuiltin(ctx, n, l, lineplotSet)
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
			expectBuiltin(ctx, n, l, taskCmd)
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
			expectBuiltin(ctx, n, l, taskCmd)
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

	// layout places an untyped calculation that holds taskCmd at the top level, and the
	// names around it.
	type layout struct {
		// beside names folders at the top level, beside the holder.
		beside []string
		// below names folders in a top-level folder.
		below []string
		// channels names other channels at the top level.
		channels []string
		// want is the name that the holder must take.
		want string
	}
	DescribeTable("Free names past folders and channels",
		func(ctx SpecContext, at layout) {
			n := testutil.NewNode(ctx)
			folders := make([]groupv1.Group, 0, len(at.beside)+len(at.below)+1)
			for _, name := range at.beside {
				folders = append(folders, folder(name))
			}
			if len(at.below) > 0 {
				home := folder(UniqueChannelName())
				folders = append(folders, home)
				for _, name := range at.below {
					f := folder(name)
					f.Parent = new(group.ResourceID(home.Key))
					folders = append(folders, f)
				}
			}
			stored := storeV062(
				ctx,
				n,
				append([]string{taskCmd}, at.channels...),
				func(cs []channelv1.Channel) { untypedCalc(&cs[0]) },
				folders...,
			)
			l := MustOpenContext(svctestutil.OpenLayer(ctx, n))
			expectBuiltin(ctx, n, l, taskCmd)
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
		Entry("Should take a name that only a folder at another level holds", layout{
			below: []string{taskCmd + "_2"},
			want:  taskCmd + "_2",
		}),
	)

	// Names are unique in a folder, so a holder in a folder keeps the name of a
	// built-in.
	It("Should keep the name of an untyped calculation in a folder", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		home := folder(UniqueChannelName())
		next := folder(taskCmd + "_2")
		next.Parent = new(group.ResourceID(home.Key))
		stored := storeV062(
			ctx,
			n,
			[]string{taskCmd},
			func(cs []channelv1.Channel) {
				untypedCalc(&cs[0])
				cs[0].Group = &home.Key
			},
			home,
			next,
		)
		l := MustOpenContext(svctestutil.OpenLayer(ctx, n))
		expectBuiltin(ctx, n, l, taskCmd)
		Expect(namesOf(ctx, n, stored)).To(HaveKeyWithValue(stored[0].Key(), taskCmd))
		Expect(renameStatuses(ctx, n)).To(BeEmpty())
	})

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

	It("Should move two top-level folders off two built-in names once across a "+
		"restart", func(ctx SpecContext) {
		const lineplotSet = "sy_lineplot_set"
		n := testutil.NewNode(ctx)
		cmd, set := folder(taskCmd), folder(lineplotSet)
		storeV062(
			ctx,
			n,
			[]string{UniqueChannelName()},
			func([]channelv1.Channel) {},
			cmd,
			set,
		)
		// folderWarnings returns the number of folder rename warnings.
		folderWarnings := func() int {
			GinkgoHelper()
			isFolder := func(_ gorp.Context, s *status.Status[any]) (bool, error) {
				return s.Message == "Renamed folder", nil
			}
			var statuses []status.Status[any]
			Expect(gorp.NewRetrieve[status.Key, status.Status[any]]().
				Where(gorp.Match(isFolder)).
				Entries(&statuses).
				Exec(ctx, n.DB)).To(Succeed())
			return len(statuses)
		}
		first := MustSucceed(svctestutil.OpenLayer(ctx, n))
		expectBuiltin(ctx, n, first, taskCmd)
		expectBuiltin(ctx, n, first, lineplotSet)
		Expect(folderName(ctx, n, cmd.Key)).To(Equal(taskCmd + "_2"))
		Expect(folderName(ctx, n, set.Key)).To(Equal(lineplotSet + "_2"))
		Expect(renameStatuses(ctx, n)).
			To(SatisfyAll(HaveKey(taskCmd+"_2"), HaveKey(lineplotSet+"_2")))
		Expect(folderWarnings()).To(Equal(2))
		Expect(first.Close(ctx)).To(Succeed())
		l := MustOpenContext(svctestutil.OpenLayer(ctx, n))
		expectBuiltin(ctx, n, l, taskCmd)
		expectBuiltin(ctx, n, l, lineplotSet)
		Expect(folderName(ctx, n, cmd.Key)).To(Equal(taskCmd + "_2"))
		Expect(folderName(ctx, n, set.Key)).To(Equal(lineplotSet + "_2"))
		Expect(folderWarnings()).To(Equal(2))
	})
})
