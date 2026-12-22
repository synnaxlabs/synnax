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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Alias probe", func() {
	const body = " {\n\tstage a {\n\t\ty := %s\n\t\tpt := 2.0\n\t\ty -> out\n\t}\n}"
	DescribeTable("Should compile and read the channel",
		func(ctx SpecContext, head, tail, place, want string) {
			n := testutil.NewNode(ctx)
			f := folder("plant")
			if place != "" {
				f = folder(place)
			}
			stored := storeV062(
				ctx,
				n,
				[]string{"out", "trig", "pt"},
				func(cs []channelv1.Channel) {
					if place != "" {
						cs[2].Group = &f.Key
					}
				},
				f,
			)
			var key arc.Key
			if text := head + fmt.Sprintf(body, "pt") + tail; head == "sequence main" {
				key = storeArcV062(ctx, n, text)
			} else {
				key = storeArcs(ctx, n, []string{text}, nil)[0]
			}
			l := MustOpenContext(layer.Open(ctx, n))
			got := sourceOf(ctx, n, key)
			AddReportEntry("upgraded text", got)
			Expect(got).To(Equal("main := sequence" + fmt.Sprintf(body, want) + tail))
			compiled := MustSucceed(l.Arc.CompileProgram(ctx, key))
			AddReportEntry("nodes", len(compiled.Program.Nodes))
			if tail != "" {
				Expect(compiled.Program.Nodes).To(ContainElement(
					HaveField("Channels.Read", HaveKey(uint32(stored[2].Key()))),
				))
			}
		},
		Entry("sequence main, not started, top level",
			"sequence main", "", "", "pt"),
		Entry("sequence main, not started, plant",
			"sequence main", "", "plant", "plant.pt"),
		Entry("sequence main, not started, Stand A",
			"sequence main", "", "Stand A", "'Stand A.pt'"),
		Entry("sequence main, started, top level",
			"sequence main", "\ntrig => main", "", "pt"),
		Entry("sequence main, started, plant",
			"sequence main", "\ntrig => main", "plant", "plant.pt"),
		Entry("sequence main, started, Stand A",
			"sequence main", "\ntrig => main", "Stand A", "'Stand A.pt'"),
		Entry("main := sequence, not started, top level",
			"main := sequence", "", "", "pt"),
		Entry("main := sequence, not started, plant",
			"main := sequence", "", "plant", "plant.pt"),
		Entry("main := sequence, not started, Stand A",
			"main := sequence", "", "Stand A", "'Stand A.pt'"),
		Entry("main := sequence, started, top level",
			"main := sequence", "\ntrig => main", "", "pt"),
		Entry("main := sequence, started, plant",
			"main := sequence", "\ntrig => main", "plant", "plant.pt"),
		Entry("main := sequence, started, Stand A",
			"main := sequence", "\ntrig => main", "Stand A", "'Stand A.pt'"),
	)
})
