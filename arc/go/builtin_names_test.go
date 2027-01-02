// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/telem"
)

// builtInModules returns the name of each built-in module that a program can also give
// to a symbol of its own. `series` is a keyword.
func builtInModules() []string {
	return lo.FilterMap(stl.NewSymbols(), func(s *symbol.Symbol, _ int) (string, bool) {
		return s.Name, s.Kind == symbol.KindModule && s.Name != "series"
	})
}

var _ = Describe("Names of built-in modules", func() {
	// body calls the host functions of each module that the compiler calls by itself.
	const body = `
	total i64 $= 0
	total = total + v
	s := [v, v]
	log = str(s[1]) + f" {total:03d} {v}" + str(v == 7)
}
trig -> f()`
	run := func(ctx SpecContext, source string) {
		GinkgoHelper()
		h := newRuntimeHarness(ctx, source, channelSymbols(map[string]channelDef{
			"trig": {types.I64(), 100},
			"log":  {types.String(), 101},
		}),
			channels.Digest{Key: 100, DataType: telem.Int64T},
			channels.Digest{Key: 101, DataType: telem.StringT},
		)
		defer h.Close(ctx)
		h.Ingest(100, telem.NewSeriesV[int64](7))
		h.Tick(ctx, telem.Millisecond)
		out, _ := h.Flush()
		Expect(readAll[string](out, 101)).To(Equal([]string{"7 007 7true"}))
	}
	for _, name := range builtInModules() {
		It("Should run beside a variable named "+name, func(ctx SpecContext) {
			run(ctx, fmt.Sprintf("%s := 1\nfunc f() {v i64} {%s", name, body))
		})
		It("Should run beside a function named "+name, func(ctx SpecContext) {
			run(ctx, fmt.Sprintf("func %s() {}\nfunc f() {v i64} {%s", name, body))
		})
		It("Should run with a local variable named "+name, func(ctx SpecContext) {
			run(ctx, fmt.Sprintf("func f() {v i64} {\n\t%s := 1%s", name, body))
		})
	}
})
