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
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Line ends", func() {
	It("Should write a negative value under a call in a stage", func(ctx SpecContext) {
		h := newRuntimeHarness(
			ctx,
			"func five() f64 {\nreturn 5.0\n}\n"+
				"trig => main()\nstage main() {\nfive()\n-1.0 -> out\n}\n",
			channelSymbols(map[string]channelDef{
				"trig": {types.U8(), 100},
				"out":  {types.F64(), 101},
			}),
			channels.Digest{Key: 100, DataType: telem.Uint8T},
			channels.Digest{Key: 101, DataType: telem.Float64T},
		)
		defer h.Close(ctx)
		h.Ingest(100, telem.NewSeriesV[uint8](1))
		h.Tick(ctx, telem.Millisecond)
		out, _ := h.Flush()
		Expect(readAll[float64](out, 101)).To(Equal([]float64{-1}))
	})
})
