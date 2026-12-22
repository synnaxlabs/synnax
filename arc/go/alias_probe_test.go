// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
)

var _ = Describe("Alias probe", func() {
	DescribeTable("Should report what this Core does",
		func(ctx SpecContext, src string) {
			root := symbol.NewRoot(nil, stl.NewSymbols())
			for i, name := range []string{"out", "trig", "pt"} {
				root.Parent.AddChild(&symbol.Symbol{
					Name: name,
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F32()),
					ID:   i + 1,
				})
			}
			prog, err := arc.CompileText(ctx, arc.Text{Raw: src}, root)
			if err != nil {
				AddReportEntry("REFUSED", err.Error())
				return
			}
			AddReportEntry("ACCEPTED", len(prog.Nodes))
			for _, n := range prog.Nodes {
				AddReportEntry("node "+n.Key, n.Channels.Read)
			}
		},
		Entry("sequence main, not started",
			"sequence main {\n\tstage a {\n\t\ty := pt\n\t\tpt := 2.0\n\t\ty -> out\n\t}\n}"),
		Entry("sequence main, started",
			"sequence main {\n\tstage a {\n\t\ty := pt\n\t\tpt := 2.0\n\t\ty -> out\n\t}\n}\ntrig => main"),
		Entry("main := sequence, not started",
			"main := sequence {\n\tstage a {\n\t\ty := pt\n\t\tpt := 2.0\n\t\ty -> out\n\t}\n}"),
		Entry("main := sequence, started",
			"main := sequence {\n\tstage a {\n\t\ty := pt\n\t\tpt := 2.0\n\t\ty -> out\n\t}\n}\ntrig => main"),
		Entry("control: no variable of the name, started",
			"sequence main {\n\tstage a {\n\t\ty := pt\n\t\ty -> out\n\t}\n}\ntrig => main"),
	)
})
