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
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("A channel whose calculation keeps the time of another one", func() {
	var (
		data, kept, stamp string
		// timestamps creates a calculated channel of expression and returns its name.
		timestamps func(expression string) string
	)
	BeforeEach(func(ctx SpecContext) {
		data = channeltestutil.UniqueChannelName()
		createIn(ctx, "", data)
		calculations := calctestutil.Creator{
			DB: db, Channel: channelSvc, Calculation: calculationSvc,
		}
		timestamps = func(expression string) string {
			GinkgoHelper()
			return MustSucceed(calculations.Create(ctx, calctestutil.Calculation{
				Handle:     channeltestutil.UniqueChannelName(),
				Expression: expression,
			})).Handle
		}
		kept = timestamps("return time.of(" + data + ")")
		stamp = timestamps("return " + kept)
	})
	compile := func(ctx SpecContext, raw string) error {
		GinkgoHelper()
		a := newAutomation(arc.Base{
			Name:   channeltestutil.UniqueChannelName(),
			Source: arc.Source{Variant: arc.TextSource{Text: text.Text{Raw: raw}}},
		})
		_, err := svc.CompileProgram(ctx, createScoped(ctx, &a))
		return err
	}

	It("Should fail the compile of an Arc that writes it", func(ctx SpecContext) {
		Expect(compile(ctx, stamp+" -> "+kept)).To(MatchError(SatisfyAll(
			ContainSubstring(string(codes.ReadOnlyWrite.Code)),
			ContainSubstring("cannot write to channel '"+kept+"': it is read-only"),
		)))
	})

	It("Should compile an Arc that reads it", func(ctx SpecContext) {
		Expect(compile(ctx, "import time\n\n"+
			"time.of("+kept+") -> "+stamp+"\n"+kept+" -> "+stamp)).To(Succeed())
	})

	It("Should compile an Arc that writes another calculated channel, as v0.62 did",
		func(ctx SpecContext) {
			Expect(compile(ctx, kept+" -> "+stamp)).To(Succeed())
		})

	It("Should compile an Arc that writes a channel with time.of in a comment only",
		func(ctx SpecContext) {
			noted := timestamps("// Not time.of(" + data + ").\nreturn " + kept)
			Expect(compile(ctx, kept+" -> "+noted)).To(Succeed())
		})
})
