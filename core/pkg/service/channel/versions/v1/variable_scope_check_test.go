// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/stl"
	v1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// An upgrade writes the path of a channel over each name that reads the channel. A
// variable of a stage with the name of the channel is not one.
var _ = Describe("Check: a stage variable with the name of a channel", func() {
	DescribeTable("Should keep its name in an upgrade",
		func(ctx SpecContext, text, want string) {
			channels := make(map[v1.Key]v1.TextChannel)
			paths := make(map[v1.Key]string)
			for i, name := range []string{"pt", "flow", "out"} {
				k := v1.Key(i + 1)
				channels[k] = v1.TextChannel{Name: name, DataType: telem.Float64T}
				paths[k] = "plant." + name
			}
			w := v1.Rewriter{
				Renames: v1.PathRename(channels, paths),
				Ambient: stl.NewSymbols(),
			}
			res := MustSucceed(w.Rewrite(
				ctx,
				v1.Source{Text: text, Form: v1.FormProgram},
			))
			Expect(res.Text).To(Equal(want))
			// An upgrade reports each name that it kept or that a variable took.
			for _, ref := range res.References {
				Expect(ref.Kept || ref.Captured).To(BeFalse(), "%+v", ref)
			}
		},
		Entry(
			"a named sequence",
			"sequence main {\nstage a {\npt := 2.0\npt * flow -> out\n}\n}",
			"sequence main {\nstage a {\npt := 2.0\npt * plant.flow -> plant.out\n}\n}",
		),
		Entry("a sequence after a trigger",
			"flow > 1.0 => sequence {\nstage a {\npt := 2.0\npt * flow -> out\n}\n}",
			"plant.flow > 1.0 => sequence {\nstage a {\npt := 2.0\n"+
				"pt * plant.flow -> plant.out\n}\n}"),
		Entry("a stage after a trigger",
			"flow > 1.0 => stage {\npt := 2.0\npt * flow -> out\n}",
			"plant.flow > 1.0 => stage {\npt := 2.0\npt * plant.flow -> plant.out\n}"),
		Entry("a stage after a trigger in a named sequence",
			"sequence main {\nstage a {\nflow > 1.0 => stage {\npt := 2.0\n"+
				"pt * flow -> out\n}\n}\n}",
			"sequence main {\nstage a {\nplant.flow > 1.0 => stage {\npt := 2.0\n"+
				"pt * plant.flow -> plant.out\n}\n}\n}"),
		Entry("a sequence in a variable, which v0.62 cannot hold",
			"main := sequence {\nstage a {\npt := 2.0\npt * flow -> out\n}\n}",
			"main := sequence {\nstage a {\npt := 2.0\n"+
				"pt * plant.flow -> plant.out\n}\n}"),
	)
})
