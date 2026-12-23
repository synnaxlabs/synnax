// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package retired_test

import (
	"fmt"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
)

var _ = Describe("Check: the levels of a stage, in the order of its calls", func() {
	// The rule of the upgrade takes the calls at the start of a stage as the first ones
	// of the stage. Each bare call sets 1, and each line with a trigger sets 2.
	DescribeTable("Should make the calls at the start of a stage first",
		func(ctx SpecContext, text string) {
			p := openLevelProgram(ctx, "import control\n\n"+text, levelNamesBefore)
			var report strings.Builder
			started, early := false, false
			for cycle := range 8 {
				in := make(map[channel.Key]float64)
				if cycle > 0 {
					in = map[channel.Key]float64{c0: 1, c1: float64(cycle % 2)}
				}
				if cycle == 5 {
					in[c2] = 1
				}
				var levels []int
				for _, c := range p.step(ctx, in) {
					levels = append(levels, c.level)
					switch c.level {
					case 1:
						started = true
					case 2:
						early = early || !started
					case 3:
						started = false
					}
				}
				fmt.Fprintf(&report, "cycle %d %v: %v\n", cycle, in, levels)
			}
			AddReportEntry("the calls", "ORDER "+text+report.String()+"END")
			Expect(early).To(BeFalse(), report.String())
		},
		Entry("a channel, above the bare call", `sequence {
    stage {
        c_0 -> control.set_authority(value=2, channel=daq_time)
        control.set_authority(value=1, channel=ai_0)
    }
}
`),
		Entry("a constant, above the bare call", `sequence {
    stage {
        1 -> control.set_authority(value=2, channel=daq_time)
        control.set_authority(value=1, channel=ai_0)
    }
}
`),
		Entry("an expression, above the bare call", `sequence {
    stage {
        u8(c_0 > 0) => control.set_authority(value=2, channel=daq_time)
        control.set_authority(value=1, channel=ai_0)
    }
}
`),
		Entry("a variable of the program, above the bare call", `armed u8 := 1
sequence {
    stage {
        armed -> control.set_authority(value=2, channel=daq_time)
        control.set_authority(value=1, channel=ai_0)
    }
}
`),
		Entry("a variable of the stage, above the bare call", `sequence {
    stage {
        armed u8 := 1
        armed -> control.set_authority(value=2, channel=daq_time)
        control.set_authority(value=1, channel=ai_0)
    }
}
`),
		Entry("an expression of a variable, above the bare call", `armed u8 := 1
sequence {
    stage {
        u8(armed > 0) => control.set_authority(value=2, channel=daq_time)
        control.set_authority(value=1, channel=ai_0)
    }
}
`),
		Entry("a bare call with the level of a variable", `level u8 := 1
sequence {
    stage {
        c_0 -> control.set_authority(value=2, channel=daq_time)
        control.set_authority(value=level, channel=ai_0)
    }
}
`),
		Entry("a stage in the stage, below the bare call", `sequence {
    stage {
        control.set_authority(value=1, channel=ai_0)
        sequence {
            stage {
                1 -> control.set_authority(value=2, channel=daq_time)
            }
        }
    }
}
`),
		Entry("a second entry", `c_1 => main()
sequence main() {
    stage {
        c_0 -> control.set_authority(value=2, channel=daq_time)
        control.set_authority(value=1, channel=ai_0)
        c_0 => next
    }
    control.set_authority(value=3, channel=flag)
}
`),
		Entry("a stage that starts itself again", `sequence {
    stage first {
        c_0 -> control.set_authority(value=2, channel=daq_time)
        control.set_authority(value=1, channel=ai_0)
        c_1 => second
    }
    stage second {
        control.set_authority(value=3, channel=flag)
        c_0 => first
    }
}
`),
	)

	// The last call for a channel counts, so the order of these three does too.
	It("Should start a stage in a stage in the order of the text", func(
		ctx SpecContext,
	) {
		p := openLevelProgram(ctx, `import control

sequence {
    stage {
        1 -> control.set_authority(value=3, channel=ai_0)
        sequence {
            stage {
                control.set_authority(value=1, channel=ai_0)
            }
        }
        control.set_authority(value=2, channel=ai_0)
    }
}
`, levelNamesBefore)
		Expect(p.step(ctx, nil)).To(HaveExactElements(
			HaveField("level", 1), HaveField("level", 2), HaveField("level", 3),
		))
	})

	// These calls act in one cycle each time, by one trigger or one start. The level 1
	// goes to the time and the level 2 to its data.
	DescribeTable(
		"Should show which calls one start makes",
		func(ctx SpecContext, text string) {
			p := openLevelProgram(ctx, "import control\n\n"+text, levelNamesBefore)
			var report strings.Builder
			for cycle := range 6 {
				in := make(map[channel.Key]float64)
				if cycle > 1 {
					in = map[channel.Key]float64{c0: 1}
				}
				var levels []int
				for _, c := range p.step(ctx, in) {
					levels = append(levels, c.level)
				}
				fmt.Fprintf(&report, "cycle %d %v: %v\n", cycle, in, levels)
			}
			AddReportEntry("the calls", "ORDER "+text+report.String()+"END")
			Expect(report.String()).To(MatchRegexp(`\[(1 2|2 1)\]`))
		},
		Entry("a step before a stage", `sequence {
    control.set_authority(value=1, channel=daq_time)
    stage {
        control.set_authority(value=2, channel=ai_0)
    }
}
`),
		Entry("a stage in a stage", `sequence {
    stage {
        control.set_authority(value=1, channel=daq_time)
        sequence {
            stage {
                control.set_authority(value=2, channel=ai_0)
            }
        }
    }
}
`),
		Entry(
			"a call and a sequence of one trigger",
			`c_0 => control.set_authority(value=1, channel=daq_time)
c_0 => main()
sequence main() {
    stage {
        control.set_authority(value=2, channel=ai_0)
    }
}
`,
		),
		Entry("a stage and the stage that its condition starts at once", `sequence {
    stage {
        control.set_authority(value=1, channel=daq_time)
        1 => next
    }
    stage {
        control.set_authority(value=2, channel=ai_0)
    }
}
`),
	)
})
