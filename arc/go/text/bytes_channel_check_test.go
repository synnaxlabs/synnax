// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package text_test

import (
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

const bytesChannelKey = 8

func bytesCheckRoot() *symbol.Symbol {
	return NewRoot(
		nil,
		symbol.Symbol{
			Name: "start_cmd",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.U8()),
			ID:   1,
		},
		symbol.Symbol{
			Name: "sensor",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.F64()),
			ID:   2,
		},
		symbol.Symbol{
			Name: "out",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.F64()),
			ID:   3,
		},
		symbol.Symbol{
			Name: "flag",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.FromTelem(telem.BooleanT)),
			ID:   4,
		},
		symbol.Symbol{
			Name: "frame",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.FromTelem(telem.BytesT)),
			ID:   bytesChannelKey,
		},
	)
}

func analyzeBytesCheck(ctx SpecContext, raw string) (ir.IR, *diagnostics.Diagnostics) {
	GinkgoHelper()
	return text.Analyze(
		ctx,
		MustSucceed(text.Parse(text.Text{Raw: raw})),
		bytesCheckRoot(),
	)
}

func writesChannel(program ir.IR, key uint32) bool {
	for _, n := range program.Nodes {
		for k := range n.Channels.Write {
			if k == key {
				return true
			}
		}
	}
	return false
}

const authorityStage = `import control

start_cmd == 1 => main()

sequence main() {
    stage s {
        %s(value=255, channel=frame)
    }
}`

var _ = Describe("Bytes channel check", func() {
	DescribeTable("Should compile set_authority on a bytes channel and write it",
		func(ctx SpecContext, callee string) {
			program, diag := analyzeBytesCheck(ctx, fmt.Sprintf(authorityStage, callee))
			Expect(diag.Errors()).To(BeEmpty(), diag.String())
			Expect(writesChannel(program, bytesChannelKey)).To(BeTrue())
		},
		Entry("through the control module", "control.set_authority"),
		Entry("through the deprecated bare name", "set_authority"),
	)

	It("Should compile set_authority with positional arguments on a bytes channel",
		func(ctx SpecContext) {
			program, diag := analyzeBytesCheck(ctx, "import control\n\n"+
				"start_cmd == 1 => main()\n\nsequence main() {\n    stage s {\n"+
				"        control.set_authority(255, frame)\n    }\n}")
			Expect(diag.Errors()).To(BeEmpty(), diag.String())
			Expect(writesChannel(program, bytesChannelKey)).To(BeTrue())
		})

	It("Should compile a static authority block on a bytes channel",
		func(ctx SpecContext) {
			_, diag := analyzeBytesCheck(ctx, "authority (frame 100)\n\nsensor -> out")
			Expect(diag.Errors()).To(BeEmpty(), diag.String())
		})

	DescribeTable("Should report one E5016 that names the channel",
		func(ctx SpecContext, raw string) {
			_, diag := analyzeBytesCheck(ctx, raw)
			errs := diag.Errors()
			Expect(errs).To(HaveLen(1), diag.String())
			Expect(string(errs[0].Code)).To(Equal("E5016"))
			Expect(errs[0].Message).To(ContainSubstring("'frame'"))
		},
		Entry("for a flow read", "frame -> out"),
		Entry("for a flow write", "sensor -> frame"),
		Entry("for a read in a function body", "func f() f64 {\n    return frame\n}"),
		Entry("for a stateful read in a function body",
			"func f() {\n    x $= frame\n}"),
		Entry("for a read through an alias",
			"func f() {\n    x := frame\n    y := x\n}"),
		Entry("for a write through an alias",
			"func f() {\n    x := frame\n    x = 1\n}"),
		Entry("for a write in a function body", "func f() {\n    frame = 1\n}"),
		Entry("for a flow expression", "frame > 0 -> flag"),
		Entry("for a channel argument",
			"func g(c chan f64) f64 {\n    return c\n}\n\n"+
				"func f() f64 {\n    return g(frame)\n}"),
		Entry("for an on node", "on(channel=frame) -> out"),
		Entry("for a write node", "sensor -> write(channel=frame)"),
	)
})
