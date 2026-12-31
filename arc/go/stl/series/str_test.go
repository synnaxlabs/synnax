// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package series_test

import (
	stdstrings "strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/stl/series"
	"github.com/synnaxlabs/arc/stl/strings"
	"github.com/synnaxlabs/arc/stl/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Str series", func() {
	const unknown = uint32(9999)
	var (
		rt   *testutil.Runtime
		ss   *series.ProgramState
		strs *strings.ProgramState
		call = func(ctx SpecContext, fn string, args ...uint32) uint32 {
			GinkgoHelper()
			words := make([]uint64, len(args))
			for i, arg := range args {
				words[i] = testutil.U32(arg)
			}
			return testutil.AsU32(rt.Call(ctx, series.Name, fn, words...)[0])
		}
		store = func(samples ...string) uint32 {
			return ss.Store(telem.NewSeries(samples))
		}
		read = func(handle uint32) []string {
			GinkgoHelper()
			ser := MustBeOK(ss.Get(handle))
			Expect(ser.DataType).To(Equal(telem.StringT))
			return ser.Unmarshal[string]()
		}
	)

	BeforeEach(func(ctx SpecContext) {
		rt = testutil.NewRuntime(ctx)
		DeferCleanup(func(ctx SpecContext) error { return rt.Close(ctx) })
		ss, strs = series.NewProgramState(), strings.NewProgramState()
		MustSucceed(series.NewHost(ctx, rt.Underlying(), ss, strs))
		rt.Passthrough(ctx, series.Name)
	})

	Describe("set_element_str", func() {
		DescribeTable("Should replace one sample",
			func(ctx SpecContext, index int32, value string, expected []string) {
				h := store("a", "bb", "ccc")
				Expect(
					call(ctx, "set_element_str", h, uint32(index), strs.Create(value)),
				).
					To(Equal(h))
				Expect(read(h)).To(Equal(expected))
			},
			Entry("the first", int32(0), "long", []string{"long", "bb", "ccc"}),
			Entry("the last", int32(2), "é", []string{"a", "bb", "é"}),
			Entry("a negative index", int32(-2), "x", []string{"a", "x", "ccc"}),
			Entry("with an empty string", int32(1), "", []string{"a", "", "ccc"}),
		)

		It("Should do nothing for an unknown handle", func(ctx SpecContext) {
			h := store("a")
			Expect(call(ctx, "set_element_str", h, 0, unknown)).To(Equal(h))
			Expect(read(h)).To(Equal([]string{"a"}))
			Expect(call(ctx, "set_element_str", unknown, 0, strs.Create("b"))).
				To(Equal(unknown))
		})
	})

	Describe("index_str", func() {
		DescribeTable("Should return a handle of the sample",
			func(ctx SpecContext, index int32, expected string) {
				h := store("a", "", "日本")
				Expect(MustBeOK(strs.Get(call(ctx, "index_str", h, uint32(index))))).
					To(Equal(expected))
			},
			Entry("the first", int32(0), "a"),
			Entry("an empty string", int32(1), ""),
			Entry("a negative index", int32(-1), "日本"),
		)

		It("Should return 0 for an unknown handle", func(ctx SpecContext) {
			Expect(call(ctx, "index_str", unknown, 0)).To(BeZero())
		})
	})

	DescribeTable("Should trap for an index outside the series",
		func(ctx SpecContext, fn string, index int32, message string) {
			args := []uint32{store("a", "b"), uint32(index)}
			if fn == "set_element_str" {
				args = append(args, strs.Create("c"))
			}
			Expect(func() { call(ctx, fn, args...) }).
				To(PanicWith(ContainSubstring(message)))
		},
		Entry("a read past the end", "index_str", int32(2),
			"index 2 out of bounds for series of size 2"),
		Entry("a read before the start", "index_str", int32(-3),
			"index -3 out of bounds for series of size 2"),
		Entry("a write past the end", "set_element_str", int32(2),
			"index 2 out of bounds for series of size 2"),
	)

	DescribeTable("Should slice",
		func(ctx SpecContext, start, end int32, expected []string) {
			h := store("a", "bb", "", "ccc")
			Expect(read(call(ctx, "slice", h, uint32(start), uint32(end)))).
				To(HaveExactElements(expected))
		},
		Entry("the middle", int32(1), int32(3), []string{"bb", ""}),
		Entry("from a negative bound", int32(-1), int32(4), []string{"ccc"}),
		Entry("past the end", int32(3), int32(99), []string{"ccc"}),
		Entry("nothing", int32(2), int32(1), []string{}),
	)

	Describe("Concatenation", func() {
		It("Should join two series sample by sample", func(ctx SpecContext) {
			Expect(read(call(ctx, "series_add_str", store("a", ""), store("x", "yy")))).
				To(Equal([]string{"ax", "yy"}))
		})

		It("Should put a scalar after or before each sample", func(ctx SpecContext) {
			h, v := store("a", ""), strs.Create("-")
			Expect(read(call(ctx, "element_add_str", h, v))).
				To(Equal([]string{"a-", "-"}))
			Expect(read(call(ctx, "element_radd_str", v, h))).
				To(Equal([]string{"-a", "-"}))
		})
	})

	DescribeTable("Should compare for equality",
		func(ctx SpecContext, fn string, expected []bool) {
			right := strs.Create("a")
			if !stdstrings.Contains(fn, "scalar") {
				right = store("a", "a")
			}
			ser := MustBeOK(ss.Get(call(ctx, fn, store("a", "b"), right)))
			Expect(ser.DataType).To(Equal(telem.BooleanT))
			Expect(ser.Unmarshal[bool]()).To(Equal(expected))
		},
		Entry("== of a series", "compare_eq_str", []bool{true, false}),
		Entry("!= of a series", "compare_ne_str", []bool{false, true}),
		Entry("== of a scalar", "compare_eq_scalar_str", []bool{true, false}),
		Entry("!= of a scalar", "compare_ne_scalar_str", []bool{false, true}),
	)

	DescribeTable(
		"Should trap for series of different lengths",
		func(ctx SpecContext, fn, message string) {
			Expect(func() { call(ctx, fn, store("a", "b"), store("a")) }).
				To(PanicWith(ContainSubstring(message)))
		},
		Entry("+", "series_add_str", "arc panic: series length mismatch in addition"),
		Entry(
			"==",
			"compare_eq_str",
			"arc panic: series length mismatch in comparison",
		),
		Entry(
			"!=",
			"compare_ne_str",
			"arc panic: series length mismatch in comparison",
		),
	)

	DescribeTable("Should return 0 for an unknown scalar",
		func(ctx SpecContext, fn string) {
			args := []uint32{store("a"), unknown}
			if fn == "element_radd_str" {
				args = []uint32{unknown, store("a")}
			}
			Expect(call(ctx, fn, args...)).To(BeZero())
		},
		Entry("s + v", "element_add_str"),
		Entry("v + s", "element_radd_str"),
		Entry("s == v", "compare_eq_scalar_str"),
		Entry("s != v", "compare_ne_scalar_str"),
	)

	DescribeTable("Should trap before it makes a result past the byte limit",
		func(ctx SpecContext, fn string) {
			h := store(make([]string, 8)...)
			v := strs.Create(stdstrings.Repeat("a", 10<<20))
			args := []uint32{h, v}
			if fn == "element_radd_str" {
				args = []uint32{v, h}
			}
			Expect(func() { call(ctx, fn, args...) }).
				To(PanicWith(ContainSubstring(series.ErrLimit.Error())))
		},
		Entry("s + v", "element_add_str"),
		Entry("v + s", "element_radd_str"),
	)
})

var _ = Describe("ReplaceString", func() {
	It("Should leave the series it copies", func() {
		ser := telem.NewSeriesV("a", "b")
		Expect(series.ReplaceString(ser, -1, "ccc").Unmarshal[string]()).
			To(Equal([]string{"a", "ccc"}))
		Expect(ser.Unmarshal[string]()).To(Equal([]string{"a", "b"}))
	})

	It("Should panic for an index outside the series", func() {
		Expect(func() { series.ReplaceString(telem.NewSeriesV("a"), 1, "b") }).
			To(PanicWith(ContainSubstring("split at sample")))
	})
})
