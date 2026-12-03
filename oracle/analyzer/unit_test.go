// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package analyzer_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/analyzer"
	"github.com/synnaxlabs/oracle/resolution"
	. "github.com/synnaxlabs/oracle/testutil"
)

var _ = Describe("Unit literals", func() {
	var loader *MockFileLoader
	BeforeEach(func() {
		loader = NewMockFileLoader()
		loader.Files["schemas/x/telem"] = `
			TimeSpan int64
			NumericTimeSpan = TimeSpan
			Rate float64
		`
	})

	DescribeTable("Should require a unit on a value of a unit type",
		func(body, want string) {
			_, diag := Analyze(`
				import "schemas/x/telem"
				`+body, "test", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.String()).To(ContainSubstring(want))
		},
		Entry("a TimeSpan default", `
			Cfg struct { timeout telem.TimeSpan = 100000000 }
		`, `default 100000000 on field "timeout" in "Cfg" has no unit, but the `+
			`field's type is telem.TimeSpan. Write the value with a unit: = 100ms.`),
		Entry("a zero TimeSpan default", `
			Cfg struct { delay telem.TimeSpan = 0 }
		`, `default 0 on field "delay" in "Cfg" has no unit, but the field's type `+
			`is telem.TimeSpan. Write the value with a unit: = 0s.`),
		Entry("a default on an alias of TimeSpan", `
			Cfg struct { delay telem.NumericTimeSpan = 90000000000 }
		`, "Write the value with a unit: = 90s."),
		Entry("a default on a distinct type over TimeSpan", `
			Timeout telem.TimeSpan
			Cfg struct { timeout Timeout = 1500 }
		`, "Write the value with a unit: = 1500ns."),
		Entry("a default on an override of a TimeSpan field", `
			Parent struct { timeout telem.TimeSpan = 1s }
			Child struct extends Parent { timeout = 7200000000000 }
		`, `default 7200000000000 on field "timeout" in "Child" has no unit`),
		Entry("a Rate default", `
			Cfg struct { rate telem.Rate = 1000 }
		`, `default 1000 on field "rate" in "Cfg" has no unit, but the field's type `+
			`is telem.Rate. Write the value with a unit: = 1kHz.`),
		Entry("a fractional Rate default", `
			Cfg struct { rate telem.Rate = 0.2 }
		`, "Write the value with a unit: = 0.2Hz."),
		Entry("a TimeSpan rule", `
			Cfg struct { timeout telem.TimeSpan = 1s { @validate min 100000000 } }
		`, "test.Cfg.timeout has a min rule of 100000000, but its type is "+
			"telem.TimeSpan. Write the value with a unit: @validate min 100ms."),
		Entry("a Rate rule", `
			Cfg struct { rate telem.Rate = 1Hz { @validate gt 0 } }
		`, "test.Cfg.rate has a gt rule of 0, but its type is telem.Rate. Write "+
			"the value with a unit: @validate gt 0Hz."),
		Entry("a rule on a distinct type over TimeSpan", `
			Timeout telem.TimeSpan { @validate max 2000000 }
		`, "test.Timeout has a max rule of 2000000, but its type is telem.TimeSpan. "+
			"Write the value with a unit: @validate max 2ms."),
	)

	It("Should accept values with units", func() {
		_, diag := Analyze(`
			import "schemas/x/telem"
			Cfg struct {
				timeout telem.TimeSpan = 5s {
					@validate min 100ms
					@validate max 1h
				}
				rate telem.Rate = 1kHz { @validate gt 0Hz }
			}
		`, "test", loader)
		Expect(diag.Ok()).To(BeTrue(), diag.String())
	})

	It("Should require a unit in a version file of telem itself", func() {
		diag := analyzer.AnalyzeSeeded(`
			TimeSpan int64
			Window struct { span TimeSpan = 0 }
		`, "schemas/x/versions/telem/v0.oracle", "v0", loader, resolution.NewTable())
		Expect(diag.String()).To(ContainSubstring(
			`default 0 on field "span" in "Window" has no unit`,
		))
	})

	It("Should accept a number without a unit in a shipped version file", func() {
		diag := analyzer.AnalyzeShipped(`
			import "schemas/x/telem"
			Cfg struct { timeout telem.TimeSpan = 1000 }
		`, "schemas/synnax/versions/test/v0.oracle", "v0", loader, resolution.NewTable())
		Expect(diag.Ok()).To(BeTrue(), diag.String())
	})

	It("Should accept a number without a unit on another type", func() {
		_, diag := Analyze(`
			Cfg struct {
				count int64 = 5 { @validate max 10 }
				level float64 = 0.5
			}
		`, "test", loader)
		Expect(diag.Ok()).To(BeTrue(), diag.String())
	})
})
