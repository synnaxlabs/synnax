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
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Stateful series", func() {
	DescribeTable("Should keep its state when a write goes through another name",
		func(ctx SpecContext, source string) {
			h := newFlowHarness(ctx, source, telem.Int64T, telem.Int64T)
			defer h.Close(ctx)
			firsts := make([]int64, 0, 3)
			for i := range 3 {
				h.Ingest(100, telem.NewSeriesV[int64](int64(i)))
				h.Tick(ctx, telem.TimeSpan(i+1)*telem.Millisecond)
				out, _ := h.Flush()
				firsts = append(firsts, out.Get(200).Series[0].Unmarshal[int64]()[0])
			}
			Expect(firsts).To(Equal([]int64{1, 1, 1}))
		},
		Entry("a local", `
		func f() {v i64} i64 {
			buf series i64 $= [1, 2]
			first := buf[0]
			t := buf
			t[0] = 9
			return first
		}
		x -> f() -> out`),
		Entry("a parameter", `
		func set(s series i64) i64 {
			s[0] = 9
			return 0
		}
		func f() {v i64} i64 {
			buf series i64 $= [1, 2]
			first := buf[0]
			set(buf)
			return first
		}
		x -> f() -> out`),
		Entry("another stateful series", `
		func f() {v i64} i64 {
			buf series i64 $= [1, 2]
			other series i64 $= [0, 0]
			first := buf[0]
			other = buf
			other[0] = 9
			return first
		}
		x -> f() -> out`),
	)
})
