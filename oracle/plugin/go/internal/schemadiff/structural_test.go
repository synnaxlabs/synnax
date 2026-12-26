// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package schemadiff_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/analyzer"
	"github.com/synnaxlabs/oracle/plugin/go/internal/schemadiff"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/oracle/testutil"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("StructurallyEqual", func() {
	analyze := func(source string) *resolution.Table {
		GinkgoHelper()
		table := resolution.NewTable()
		diag := analyzer.AnalyzeSeeded(
			source,
			"schemas/synnax/channel.oracle", "channel",
			testutil.NewMockFileLoader(), table,
		)
		Expect(diag).To(HaveNoDiagnostics())
		return table
	}
	typeOf := func(t *resolution.Table, name string) resolution.Type {
		GinkgoHelper()
		typ := MustBeOK(t.Get("channel." + name))
		return typ
	}

	It("Should equate identical declarations", func() {
		a := analyze("Channel struct {\n\tkey uuid @key\n\tname string\n}\n")
		b := analyze("Channel struct {\n\tkey uuid @key\n\tname string\n}\n")
		Expect(schemadiff.StructurallyEqual(
			typeOf(a, "Channel"), typeOf(b, "Channel"), a, b,
		)).To(BeTrue())
	})

	It("Should distinguish declarations by field list", func() {
		a := analyze("Channel struct {\n\tkey uuid @key\n}\n")
		b := analyze("Channel struct {\n\tkey uuid @key\n\tname string\n}\n")
		Expect(schemadiff.StructurallyEqual(
			typeOf(a, "Channel"), typeOf(b, "Channel"), a, b,
		)).To(BeFalse())
	})

	It("Should distinguish declarations by field marshal value", func() {
		a := analyze("Channel struct {\n\tkey uuid @key\n\tname string\n}\n")
		b := analyze(
			"Channel struct {\n\tkey uuid @key\n\tname string {\n" +
				"\t\t@go marshal omit\n\t}\n}\n",
		)
		Expect(schemadiff.StructurallyEqual(
			typeOf(a, "Channel"), typeOf(b, "Channel"), a, b,
		)).To(BeFalse())
	})

	It("Should distinguish declarations by @go wire omit", func() {
		a := analyze("Session struct {\n\tkey uuid @key\n\thash bytes\n}\n")
		b := analyze(
			"Session struct {\n\tkey uuid @key\n\thash bytes {\n" +
				"\t\t@go wire omit\n\t}\n}\n",
		)
		Expect(schemadiff.StructurallyEqual(
			typeOf(a, "Session"), typeOf(b, "Session"), a, b,
		)).To(BeFalse())
	})

	It("Should distinguish declarations by field default", func() {
		a := analyze("Row struct {\n\tsize float64\n}\n")
		b := analyze("Row struct {\n\tsize float64 = 36\n}\n")
		Expect(schemadiff.StructurallyEqual(
			typeOf(a, "Row"), typeOf(b, "Row"), a, b,
		)).To(BeFalse())
	})

	It("Should distinguish declarations by default value", func() {
		a := analyze("Row struct {\n\tsize float64 = 36\n}\n")
		b := analyze("Row struct {\n\tsize float64 = 72\n}\n")
		Expect(schemadiff.StructurallyEqual(
			typeOf(a, "Row"), typeOf(b, "Row"), a, b,
		)).To(BeFalse())
	})

	It("Should equate declarations with identical defaults", func() {
		a := analyze("Row struct {\n\tsize float64 = 36\n}\n")
		b := analyze("Row struct {\n\tsize float64 = 36\n}\n")
		Expect(schemadiff.StructurallyEqual(
			typeOf(a, "Row"), typeOf(b, "Row"), a, b,
		)).To(BeTrue())
	})

	It("Should equate a duration default with its nanoseconds", func() {
		loader := testutil.NewMockFileLoader()
		loader.Files["schemas/x/telem"] = "TimeSpan int64"
		analyzeSpan := func(def string) *resolution.Table {
			GinkgoHelper()
			table := resolution.NewTable()
			diag := analyzer.AnalyzeSeeded(
				"import \"schemas/x/telem\"\nRow struct {\n\tt telem.TimeSpan = "+
					def+"\n}\n",
				"schemas/synnax/channel.oracle", "channel", loader, table,
			)
			Expect(diag).To(HaveNoDiagnostics())
			return table
		}
		a, b, c := analyzeSpan("5000000000"), analyzeSpan("5s"), analyzeSpan("6s")
		Expect(schemadiff.StructurallyEqual(
			typeOf(a, "Row"), typeOf(b, "Row"), a, b,
		)).To(BeTrue())
		Expect(schemadiff.StructurallyEqual(
			typeOf(b, "Row"), typeOf(c, "Row"), b, c,
		)).To(BeFalse())
	})

	It("Should distinguish declarations by type parameter default", func() {
		a := analyze("Row struct<T extends numeric = int32> {\n\tvalue T\n}\n")
		b := analyze("Row struct<T extends numeric = float64> {\n\tvalue T\n}\n")
		Expect(schemadiff.StructurallyEqual(
			typeOf(a, "Row"), typeOf(b, "Row"), a, b,
		)).To(BeFalse())
	})

	It("Should distinguish a type parameter that loses its default", func() {
		a := analyze("Row struct<T = int32> {\n\tvalue T\n}\n")
		b := analyze("Row struct<T> {\n\tvalue T\n}\n")
		Expect(schemadiff.StructurallyEqual(
			typeOf(a, "Row"), typeOf(b, "Row"), a, b,
		)).To(BeFalse())
	})

	It("Should equate declarations with identical type parameters", func() {
		a := analyze("Row struct<T extends numeric = int32> {\n\tvalue T\n}\n")
		b := analyze("Row struct<T extends numeric = int32> {\n\tvalue T\n}\n")
		Expect(schemadiff.StructurallyEqual(
			typeOf(a, "Row"), typeOf(b, "Row"), a, b,
		)).To(BeTrue())
	})

	It("Should distinguish enums by member list", func() {
		a := analyze("State enum {\n\tidle = 0\n}\n")
		b := analyze("State enum {\n\tidle = 0\n\trunning = 1\n}\n")
		Expect(schemadiff.StructurallyEqual(
			typeOf(a, "State"), typeOf(b, "State"), a, b,
		)).To(BeFalse())
	})

	It("Should equate identical enums", func() {
		a := analyze("State enum {\n\tidle = 0\n\trunning = 1\n}\n")
		b := analyze("State enum {\n\tidle = 0\n\trunning = 1\n}\n")
		Expect(schemadiff.StructurallyEqual(
			typeOf(a, "State"), typeOf(b, "State"), a, b,
		)).To(BeTrue())
	})

	Describe("Field types from another resource", func() {
		const state = "State enum {\n\tidle = 0\n\trunning = 1\n}\n"
		analyzeWithShared := func(source string) *resolution.Table {
			GinkgoHelper()
			table := resolution.NewTable()
			loader := testutil.NewMockFileLoader().Add("schemas/synnax/shared", state)
			diag := analyzer.AnalyzeSeeded(
				source,
				"schemas/synnax/channel.oracle", "channel", loader, table,
			)
			Expect(diag).To(HaveNoDiagnostics())
			return table
		}

		It("Should distinguish a field whose type moves to another resource", func() {
			a := analyzeWithShared(state + "Channel struct {\n\tstate State\n}\n")
			b := analyzeWithShared(
				"import \"schemas/synnax/shared\"\n\n" +
					"Channel struct {\n\tstate shared.State\n}\n",
			)
			Expect(schemadiff.StructurallyEqual(
				typeOf(a, "Channel"), typeOf(b, "Channel"), a, b,
			)).To(BeFalse())
		})

		It("Should distinguish a list whose element moves to another resource", func() {
			a := analyzeWithShared(state + "Channel struct {\n\tstates State[]\n}\n")
			b := analyzeWithShared(
				"import \"schemas/synnax/shared\"\n\n" +
					"Channel struct {\n\tstates shared.State[]\n}\n",
			)
			Expect(schemadiff.StructurallyEqual(
				typeOf(a, "Channel"), typeOf(b, "Channel"), a, b,
			)).To(BeFalse())
		})

		It("Should equate fields that name the same imported type", func() {
			source := "import \"schemas/synnax/shared\"\n\n" +
				"Channel struct {\n\tstate shared.State\n}\n"
			a := analyzeWithShared(source)
			b := analyzeWithShared(source)
			Expect(schemadiff.StructurallyEqual(
				typeOf(a, "Channel"), typeOf(b, "Channel"), a, b,
			)).To(BeTrue())
		})
	})
})
