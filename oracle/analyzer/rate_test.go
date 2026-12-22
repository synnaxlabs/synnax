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
	"github.com/synnaxlabs/oracle/resolution"
	. "github.com/synnaxlabs/oracle/testutil"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
)

var _ = Describe("Rate literals", func() {
	var loader *MockFileLoader
	BeforeEach(func() {
		loader = NewMockFileLoader()
		loader.Files["schemas/x/telem"] = `
			TimeSpan int64
			Rate float64
		`
	})

	DescribeTable("Should read a whole number of Hz as an int",
		func(lit string, want int64) {
			table, diag := Analyze(`
				import "schemas/x/telem"
				Cfg struct {
					rate telem.Rate = `+lit+`
				}
			`, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
			form := resolution.MustForm[resolution.StructForm](
				table.MustGet("test.Cfg"),
			)
			Expect(form.Fields[0].Default.Kind).To(Equal(resolution.ValueKindInt))
			Expect(form.Fields[0].Default.IntValue).To(Equal(want))
			Expect(form.Fields[0].Default.UnitLiteral).To(Equal(lit))
		},
		Entry("hertz", "25Hz", int64(25)),
		Entry("kilohertz", "1kHz", int64(1_000)),
		Entry("megahertz", "2MHz", int64(2_000_000)),
		Entry("a fractional kilohertz", "1.5kHz", int64(1_500)),
	)

	It("Should read a fractional number of Hz as a float", func() {
		table, diag := Analyze(`
			import "schemas/x/telem"
			Cfg struct {
				rate telem.Rate = 0.2Hz
			}
		`, "test", loader)
		Expect(diag).To(HaveNoDiagnostics())
		form := resolution.MustForm[resolution.StructForm](table.MustGet("test.Cfg"))
		Expect(form.Fields[0].Default.Kind).To(Equal(resolution.ValueKindFloat))
		Expect(form.Fields[0].Default.FloatValue).To(Equal(0.2))
	})

	It("Should read a rate rule value in Hz", func() {
		table, diag := Analyze(`
			import "schemas/x/telem"
			Cfg struct {
				rate telem.Rate { @validate max 50kHz }
			}
		`, "test", loader)
		Expect(diag).To(HaveNoDiagnostics())
		form := resolution.MustForm[resolution.StructForm](table.MustGet("test.Cfg"))
		bound := form.Fields[0].Domains["validate"].Expressions[0].Values[0]
		Expect(bound.IntValue).To(Equal(int64(50_000)))
		Expect(bound.UnitLiteral).To(Equal("50kHz"))
	})

	It("Should accept a rate on a distinct type over Rate", func() {
		_, diag := Analyze(`
			import "schemas/x/telem"
			SampleRate telem.Rate
			Cfg struct {
				rate SampleRate = 10Hz
			}
		`, "test", loader)
		Expect(diag).To(HaveNoDiagnostics())
	})

	DescribeTable("Should reject a unit on the wrong type",
		func(source, want string) {
			_, diag := Analyze(source, "test", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.String()).To(ContainSubstring(want))
		},
		Entry("a rate default on an integer", `
			Cfg struct { count int64 = 5Hz }
		`, `default 5Hz on field "count" in "Cfg" has a rate unit, but the field's `+
			`type is not telem.Rate`),
		Entry("a rate default on a TimeSpan", `
			import "schemas/x/telem"
			Cfg struct { span telem.TimeSpan = 5Hz }
		`, `default 5Hz on field "span" in "Cfg" has a rate unit, but the field's `+
			`type is not telem.Rate`),
		Entry("a duration default on a Rate", `
			import "schemas/x/telem"
			Cfg struct { rate telem.Rate = 5s }
		`, `default 5s on field "rate" in "Cfg" has a duration unit, but the field's `+
			`type is not telem.TimeSpan`),
		Entry("a rate rule on a float", `
			Cfg struct { level float64 { @validate min 1Hz } }
		`, "test.Cfg.level has a min rule of 1Hz, but its type is not telem.Rate"),
		Entry("a duration rule on a Rate", `
			import "schemas/x/telem"
			Cfg struct { rate telem.Rate { @validate max 1s } }
		`, "test.Cfg.rate has a max rule of 1s, but its type is not telem.TimeSpan"),
	)
})
