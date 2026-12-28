// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Nearest", func() {
	var (
		ch           = channel.Channel{RawKey: 1<<20 | 7, Name: "pressure"}
		top, inner   = group.Group{Key: uuid.New()}, group.Group{Key: uuid.New()}
		proj         = uuid.New()
		path         = channel.Path{Project: proj, Folders: group.Path{top, inner}}
		core         = resource.ID{}
		ofProject    = project.ResourceID(proj)
		ofTop        = group.ResourceID(top.Key)
		ofInner      = group.ResourceID(inner.Key)
		otherChannel = channel.ResourceID(1<<20 | 8)
	)

	DescribeTable("Should return the value of the nearest item",
		func(nearest resource.ID, others ...resource.ID) {
			byItem := map[resource.ID]string{nearest: "nearest", otherChannel: "other"}
			for _, id := range others {
				byItem[id] = "farther"
			}
			Expect(MustBeOK(channel.Nearest(byItem, ch, path))).To(Equal("nearest"))
		},
		Entry("the channel", ch.ResourceID(), ofInner, ofTop, ofProject, core),
		Entry("its folder", ofInner, ofTop, ofProject, core),
		Entry("a folder above", ofTop, ofProject, core),
		Entry("its project", ofProject, core),
		Entry("the whole Core", core),
	)

	It("Should return false when no item holds the channel", func() {
		byItem := map[resource.ID]string{
			otherChannel:                   "other channel",
			group.ResourceID(uuid.New()):   "other folder",
			project.ResourceID(uuid.New()): "other project",
		}
		v, ok := channel.Nearest(byItem, ch, path)
		Expect(ok).To(BeFalse())
		Expect(v).To(BeEmpty())
	})
})
