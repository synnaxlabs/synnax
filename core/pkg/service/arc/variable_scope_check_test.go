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
	"github.com/google/uuid"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	arctext "github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// A rename of a channel edits each reference in a stored text that binds to the
// channel. A variable of a stage with the name of the channel is not one.
var _ = Describe("Check: a stage variable with the name of a channel", func() {
	DescribeTable("Should not bind to the channel that a rename edits",
		func(ctx SpecContext, open, end string) {
			ch := channel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.Float64T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			src := "func read() f64 {\n    return " + ch.Name + "\n}\n" +
				open + "\n    " + ch.Name + " := 1.0\n    y := " + ch.Name +
				" * 2.0\n" + end
			b := textArc(src)
			b.Name = "text_" + uuid.New().String()[:8]
			a := newAutomation(b)
			key := createScoped(ctx, &a)
			scopeAt, parsed := MustSucceed2(
				svc.AnalyzeText(ctx, db, &resolver.Lookups{}, key, src),
			)
			Expect(parsed).To(BeTrue())
			var lines []int
			MustSucceed2(arctext.EditPaths(
				ctx, src, parser.Config{}, scopeAt, parsed,
				func(ref arctext.Reference, sym *symbol.Symbol) (string, bool) {
					if sym != nil && sym.ID == int(ch.Key()) {
						lines = append(lines, ref.Line)
					}
					return "", false
				},
			))
			// Only the function reads the channel.
			Expect(lines).To(Equal([]int{2}))
		},
		Entry("a named sequence", "sequence main() {\nstage a {", "}\n}"),
		Entry("a named stage", "stage main() {", "}"),
		Entry("a sequence in a variable", "main := sequence {\nstage a {", "}\n}"),
		Entry("a stage in a variable", "main := stage {", "}"),
	)
})
