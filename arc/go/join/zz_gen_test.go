// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package join_test

import (
	"encoding/json"
	"fmt"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/join"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("GEN", func() {
	It("prints the live cases", func() {
		var cases []leadLiveVector
		Expect(
			json.Unmarshal(MustSucceed(os.ReadFile(os.Getenv("GEN_CASES"))), &cases),
		).
			To(Succeed())
		for c, v := range cases {
			var now telem.TimeStamp
			j := MustSucceed(join.New(join.Config{
				Inputs: floatInputs(len(v.Starts)), Primary: join.Automatic, Live: true,
				Now: func() telem.TimeStamp { return now },
			}))
			pushed := make([][]telem.TimeStamp, len(v.Starts))
			for step, s := range v.Steps {
				add, p := j.Load, s.Load
				if s.Push != nil {
					add, p = j.Push, s.Push
					now = parse(p.At)
				}
				if p != nil {
					in, from := p.Input, len(pushed[p.Input])
					pushed[in] = append(pushed[in], parseAll(p.Stamps)...)
					numbered(uint32(in+1), v.Starts[in], pushed[in]).
						add(add, in, from, len(pushed[in]))
					continue
				}
				now = parse(s.Next.At)
				var out join.Output
				j.Next(telem.TimeStampMax, &out)
				wake, ok := j.Wake()
				fmt.Printf(
					"\nGEN %d %d %v %d %v",
					c,
					step,
					ok,
					int64(wake),
					out.Missing,
				)
				for _, o := range leadOutputs(out) {
					fmt.Printf(
						" | %d %v %d",
						int64(o.Stamp),
						o.Samples,
						uint64(o.Number),
					)
				}
			}
		}
		fmt.Println()
	})
})
