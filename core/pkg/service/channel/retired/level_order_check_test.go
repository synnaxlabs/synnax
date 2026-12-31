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
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc"
	symtestutil "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
)

// levelSample is a sample of a channel, and the level that a data channel has after it.
type levelSample struct {
	key   channel.Key
	value float64
	want  int
}

// levelLateFree has a division that frees ai_0 only when it acts after the lines of its
// channel.
const levelLateFree = `import control

trig -> ai_0
trig -> 'rig.ai 1'
trig -> ai_2
trig -> vent
c_0 -> control.set_authority(value=50)
c_0 -> control.set_authority(value=255, channel=ai_0)
u8(10 / c_0) -> control.set_authority(value=0, channel=ai_2)
u8(10 / c_0) -> control.set_authority(value=255, channel=ai_2)
c_1 => main()
sequence main() {
    control.set_authority(value=0, channel=daq_time)
    stage {
    }
}
`

// levelLateFreeStage has a modulo that frees ai_2 only when it acts after the lines of
// its channel.
const levelLateFreeStage = `import control

authority (200 ai_0 20 'rig.ai 1' 0)
trig -> ai_0
trig -> 'rig.ai 1'
trig -> ai_2
trig -> vent
u8(10 % c_0) -> control.set_authority(value=150, channel=daq_time)
sequence {
    stage {
        u8(10 % c_1) -> control.set_authority(value=20, channel='rig.ai 1')
        c_1 -> control.set_authority(value=150, channel=daq_time)
        c_1 -> control.set_authority(value=150, channel=vent)
    }
}
`

const (
	levelEveryCall = `import control

trig -> ai_0
c_0 => control.set_authority(150)
sequence {
    stage {
        c_1 -> control.set_authority(value=150, channel=daq_time)
        c_2 -> control.set_authority(value=150, channel=vent)
    }
}
`
	levelLoneStages = `import control

trig -> ai_0
sequence {
    stage one {
        c_2 -> control.set_authority(value=150, channel=daq_time)
    }
    stage two {
        c_2 -> control.set_authority(value=20, channel=ai_0)
    }
}
`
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
		levels := lo.Map(p.step(ctx, nil), func(c levelCall, _ int) int {
			return c.level
		})
		Expect(levels).To(Equal([]int{1, 2, 3}))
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
				levels := lo.Map(p.step(ctx, in), func(c levelCall, _ int) int {
					return c.level
				})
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

	DescribeTable("Should stop a form whose level depends on the order",
		func(
			ctx SpecContext, text string, data channel.Key, start int, samples ...levelSample,
		) {
			c := levelMaker{users: levelUsers}.cluster()
			p := openLevelProgram(ctx, text, c.before)
			levels := openLevels(p, c.clocks[0])
			levels.apply(p.step(ctx, nil))
			Expect(levels.of(data)).To(Equal(start))
			for i, sample := range samples {
				levels.apply(
					p.step(ctx, map[channel.Key]float64{sample.key: sample.value}),
				)
				Expect(levels.of(data)).To(Equal(sample.want), "after sample %d", i)
			}
			Expect(convertLevels(ctx, text, c).Stops).ToNot(BeEmpty())
		},
		Entry("a call for every channel, after it", levelEveryCall, ai0, 255,
			levelSample{c0, 1, 150}, levelSample{c1, 1, 150}, levelSample{c2, 1, 150}),
		Entry("a call for every channel, without it", levelEveryCall, ai0, 255,
			levelSample{c1, 1, 150}, levelSample{c2, 1, 255}),
		Entry("two stages with no way between them", levelLoneStages, ai0, 255,
			levelSample{c2, 1, 150}, levelSample{c2, 1, 150}),
		Entry("a division that acts with its channel", levelLateFree, ai0, 255,
			levelSample{c0, 1, 50}, levelSample{c0, 1, 50}),
		Entry("a division that acts later", levelLateFree, ai0, 255,
			levelSample{c0, 0, 50}, levelSample{c0, 1, 255}),
		Entry("a modulo that acts with its channel", levelLateFreeStage, ai2, 200,
			levelSample{c1, 1, 150}, levelSample{c1, 1, 150}),
		Entry("a modulo that acts later", levelLateFreeStage, ai2, 200,
			levelSample{c1, 0, 150}, levelSample{c1, 1, 200}),
	)

	// The text is the one of part 3.9 of the page of the user, which has no import.
	It("Should show the levels of one trigger at the root and in a stage", func(
		ctx SpecContext,
	) {
		const (
			head = "import control\n\n"
			page = `authority (daq_time 100)
trig -> ai_0
c_1  -> control.set_authority(value=200, channel=flag)
sequence {
    stage {
        c_1 -> control.set_authority(value=150, channel=ai_2)
    }
}
`
			byHand = `authority (ai_0 100 ai_2 100)
trig -> ai_0
c_1  -> control.set_authority(value=200, channel=flag)
c_1  -> control.set_authority(value=255, channel=ai_0)
sequence {
    stage {
        c_1 -> control.set_authority(value=150, channel=ai_2)
    }
}
`
		)
		_, err := arc.CompileText(
			ctx, arc.Text{Raw: page}, symtestutil.NewRoot(levelNamesBefore),
		)
		c := levelMaker{users: levelUsers}.cluster()
		p := openLevelProgram(ctx, head+page, c.before)
		levels := openLevels(p, c.clocks[0])
		var report strings.Builder
		show := func(when string) {
			fmt.Fprintf(
				&report, "%s: time %d, ai_0 %d, all data %v\n",
				when, levels.time, levels.of(ai0), levels.data,
			)
		}
		show("at the open")
		levels.apply(p.step(ctx, nil))
		show("after the start")
		for sample := range 2 {
			calls := p.step(ctx, map[channel.Key]float64{c1: 1})
			levels.apply(calls)
			show(fmt.Sprintf("after sample %d of c_1, %d calls", sample+1, len(calls)))
		}
		res := convertLevels(ctx, head+page, c)
		d := openLevelPair(ctx, c, head+page, head+byHand).compare(
			ctx, func() map[channel.Key]float64 {
				return map[channel.Key]float64{c1: 1}
			}, 5,
		)
		// first gets samples from the cycle that starts the stage.
		first := openLevelPair(ctx, c, head+page, head+byHand)
		var late strings.Builder
		for range 3 {
			acted, met := first.step(ctx, map[channel.Key]float64{c1: 1})
			fmt.Fprintf(
				&late, "acted %t, met %t, v0.62.1 %v, by hand %v, difference %q\n",
				acted, met, first.was, first.is, first.difference(),
			)
		}
		AddReportEntry("the page", fmt.Sprintf(
			"PAGE with no import: %v\n%sstops %+v\na text by hand: %q\n"+
				"with a sample in the first cycle:\n%sEND",
			err, report.String(), res.Stops, d.String(), late.String(),
		))
		Expect(levels.of(ai0)).To(Equal(255))
		Expect(res.Stops).ToNot(BeEmpty())
		Expect(d.met).To(BeFalse())
	})
})
