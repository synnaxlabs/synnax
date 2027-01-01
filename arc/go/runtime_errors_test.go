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
	"encoding/json/v2"
	"os"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/x/telem"
)

// runtimeErrorsPath is the file with the programs of these specs. A C++ spec runs the
// same programs, so that both runtimes give the same results.
const runtimeErrorsPath = "../testdata/runtime_errors.json"

type runtimeErrorsProgram struct {
	Name   string   `json:"name"`
	Source []string `json:"source"`
	// Inputs holds the samples that each step sends to x.
	Inputs [][]float64 `json:"inputs"`
	// Expected holds the samples that each step writes to out.
	Expected [][]float64 `json:"expected"`
}

type runtimeErrorsPrograms struct {
	Prelude  []string               `json:"prelude"`
	Programs []runtimeErrorsProgram `json:"programs"`
}

var _ = Describe("Runtime errors in an argument", func() {
	// The tree needs the programs before a spec runs, so an assertion cannot check
	// the read.
	var data runtimeErrorsPrograms
	file, readErr := os.ReadFile(runtimeErrorsPath)
	if readErr == nil {
		readErr = json.Unmarshal(file, &data)
	}
	names := strings.NewReplacer("%x%", "x", "%out%", "out")
	prelude := strings.Join(data.Prelude, "\n") + "\n"

	It("Should read the programs", func() {
		Expect(readErr).ToNot(HaveOccurred())
		Expect(data.Programs).ToNot(BeEmpty())
	})

	DescribeTable("Should not run the function in that cycle",
		func(ctx SpecContext, program runtimeErrorsProgram) {
			h := newFlowHarness(
				ctx,
				prelude+names.Replace(strings.Join(program.Source, "\n")),
				telem.Float64T,
				telem.Float64T,
			)
			defer h.Close(ctx)
			Expect(program.Inputs).To(HaveLen(len(program.Expected)))
			for i, input := range program.Inputs {
				h.Step(ctx, 100, telem.NewSeriesV(input...))
				written := []float64{}
				if fr, ok := h.Flush(); ok {
					written = append(written, readAll[float64](fr, 200)...)
				}
				Expect(written).To(Equal(program.Expected[i]), "step %d", i)
			}
		},
		lo.Map(data.Programs, func(p runtimeErrorsProgram, _ int) TableEntry {
			return Entry(p.Name, p)
		}),
	)

	It("Should not change the authority on an argument with an error", func(
		ctx SpecContext,
	) {
		h := newFlowHarness(
			ctx,
			"u8(x) -> set_authority(value=100 / u8(x), channel=out)",
			telem.Float64T,
			telem.Float64T,
		)
		defer h.Close(ctx)
		h.Step(ctx, 100, telem.NewSeriesV(0.0))
		Expect(h.FlushAuthority()).To(BeEmpty())
		h.Step(ctx, 100, telem.NewSeriesV(5.0))
		changes := h.FlushAuthority()
		Expect(changes).To(HaveLen(1))
		Expect(changes[0].Authority).To(Equal(uint8(20)))
	})
})
