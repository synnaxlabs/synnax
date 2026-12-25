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
	"context"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc"
	symtestutil "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/retired"
)

// measuredNames are the channels of the measured programs after the upgrade.
var measuredNames = symtestutil.StaticResolver{
	channelSymbol("trig", trig, types.F64()),
	channelSymbol("cmd", c0, types.U8()),
	channelSymbol("guard", c1, types.U8()),
	channelSymbol("p_a", ai0, types.F64()),
	channelSymbol("p_b", ai1, types.F64()),
	channelSymbol("p_v", flag, types.F64()),
	channelSymbol("p_o", vent, types.F64()),
}

var measuredCluster = levelCluster{
	before: measuredNames.With(
		channelSymbol("p_time", daqTime, types.TimeStamp()),
	).With(
		channelSymbol("p_otime", ventTime, types.TimeStamp()),
	),
	after: measuredNames,
	clocks: []levelClock{
		{key: daqTime, users: []retired.User{
			{Key: ai0, Path: "p_a", Last: 3}, {Key: ai1, Path: "p_b", Last: 5},
		}},
		{key: ventTime, users: []retired.User{{Key: vent, Path: "p_o", Last: 4}}},
	},
}

// measuredOrders are the samples that each program took. A new start came before each
// order.
var measuredOrders = [][]map[channel.Key]float64{
	{{c0: 20}, {c1: 1}},
	{{c1: 1}, {c0: 20}},
	{{c0: 7}, {c0: 20}},
}

// measuredLevel returns the name of level in the measurement, which had a second writer
// at each of these levels.
func measuredLevel(level int) string {
	n, _ := slices.BinarySearch(
		[]int{10, 35, 55, 75, 95, 125, 175, 210, 235, 252}, level,
	)
	return []string{
		"<10", "20", "50", "60", "90", "100", "150", "200", "220", "250", "255",
	}[n]
}

// playLevels returns the levels of the data channel key at the start and after each
// sample of each order: those of the model of v0.62, and those after the upgrade.
func playLevels(
	ctx context.Context,
	before, after string,
	key channel.Key,
) (was, is string) {
	GinkgoHelper()
	var (
		old = make([]string, 0, len(measuredOrders))
		now = make([]string, 0, len(measuredOrders))
	)
	for _, order := range measuredOrders {
		var (
			p            = openLevelPair(ctx, measuredCluster, before, after)
			said, saidIs []string
		)
		play := func(in map[channel.Key]float64) {
			for _, cycle := range []map[channel.Key]float64{in, {trig: 1}, {trig: 2}} {
				p.was[0].apply(p.old.step(ctx, cycle))
				p.is.apply(p.converted.step(ctx, cycle))
			}
			said = append(said, measuredLevel(p.was[0].of(key)))
			saidIs = append(saidIs, measuredLevel(p.is[key]))
		}
		play(nil)
		for _, in := range order {
			play(in)
		}
		old = append(old, strings.Join(said, " "))
		now = append(now, strings.Join(saidIs, " "))
	}
	return strings.Join(old, " / "), strings.Join(now, " / ")
}

// meets reports whether calls of text by different triggers act in one cycle.
func meets(ctx context.Context, text string) bool {
	GinkgoHelper()
	return slices.ContainsFunc(measuredOrders, func(
		order []map[channel.Key]float64,
	) bool {
		p := openLevelProgram(ctx, text, measuredCluster.before)
		return slices.ContainsFunc(
			append([]map[channel.Key]float64{nil, {trig: 1}}, order...),
			func(in map[channel.Key]float64) bool {
				return meet(p.step(ctx, in), daqTime)
			},
		)
	})
}

var _ = Describe("Check: the levels of the programs measured on v0.62.1", func() {
	// Each entry has the levels of p_a, and of p_b when the program writes it, that a
	// real Core of v0.62.1 gave in each of measuredOrders. The sequences have the
	// parentheses that an earlier step of the upgrade gives them.
	DescribeTable(
		"Should keep each level, or tell that it differs",
		func(
			ctx SpecContext,
			text string,
			measured ...string,
		) {
			res := convertLevels(ctx, text, measuredCluster)
			after := res.Program.Sources[0].Text
			_, err := arc.CompileText(
				ctx, arc.Text{Raw: after}, symtestutil.NewRoot(measuredCluster.after),
			)
			if len(res.Stops) > 0 {
				AddReportEntry("the form", "FORM stopped "+text+"==== after\n"+after)
				Expect(err).To(MatchError(Or(
					ContainSubstring("undefined symbol"), ContainSubstring("not found"),
				)))
				return
			}
			Expect(err).ToNot(HaveOccurred(), after)
			var was, is []string
			for i := range measured {
				old, now := playLevels(
					ctx, text, after, measuredCluster.clocks[0].users[i].Key,
				)
				was, is = append(was, old), append(is, now)
			}
			Expect(was).To(Equal(measured), "the model of v0.62 is wrong")
			if slices.Equal(is, measured) {
				AddReportEntry("the form", "FORM exact")
				return
			}
			// Calls of two triggers that meet in one cycle can give another level, with
			// no status.
			if meets(ctx, text) {
				AddReportEntry("the form", "FORM met "+text+"==== after\n"+after)
				return
			}
			AddReportEntry("the form", "FORM differs "+text+"==== after\n"+after)
			Expect(res.Limits).ToNot(BeEmpty(), "%s\nhas %v and no status", after, is)
		},
		Entry("docs: stage raises and lowers all, two data", `import control

authority 100
func f() {
    p_a = trig
    p_b = trig
}
trig -> f()
sequence hold() {
    stage {
        control.set_authority(value=220, channel=p_time)
        control.set_authority(value=220, channel=p_a)
        control.set_authority(value=220, channel=p_b)
        guard => next
    }
    stage {
        control.set_authority(value=90, channel=p_time)
        control.set_authority(value=90, channel=p_a)
        control.set_authority(value=90, channel=p_b)
    }
}
cmd => hold()
`, "100 220 90 / 100 100 220 / 100 220 220", "100 220 90 / 100 100 220 / 100 220 220"),
		Entry("stage sets only the time, two data", `import control

func f() {
    p_a = trig
    p_b = trig
}
trig -> f()
sequence hold() {
    stage {
        control.set_authority(value=50, channel=p_time)
    }
}
cmd => hold()
`, "255 50 50 / 255 255 50 / 255 50 50", "255 50 50 / 255 255 50 / 255 50 50"),
		Entry("stage sets only the time, one data", `import control

sequence hold() {
    stage {
        control.set_authority(value=50, channel=p_time)
    }
}
cmd => hold()
trig -> p_a
`, "255 50 50 / 255 255 50 / 255 50 50"),
		Entry("stage, time under the data", `import control

sequence hold() {
    stage {
        control.set_authority(value=100, channel=p_time)
        control.set_authority(value=150, channel=p_a)
    }
}
cmd => hold()
trig -> p_a
`, "255 100 100 / 255 255 100 / 255 100 100"),
		Entry("stage, time never under the data", `import control

authority 50
sequence hold() {
    stage {
        control.set_authority(value=60, channel=p_time)
    }
}
cmd => hold()
trig -> p_a
`, "50 50 50 / 50 50 50 / 50 50 50"),
		Entry("entry at the level, data raised one by one", `import control

authority (100 p_time 100)
func f() {
    p_a = trig
    p_b = trig
}
trig -> f()
cmd -> control.set_authority(value=220, channel=p_a)
guard -> control.set_authority(value=220, channel=p_b)
`, "100 220 220 / 100 100 220 / 100 220 220", "100 100 220 / 100 220 220 / 100 100 100"),
		Entry("same call twice", `import control

cmd -> control.set_authority(value=100, channel=p_time)
cmd -> control.set_authority(value=100, channel=p_time)
trig -> p_a
`, "255 100 100 / 255 255 100 / 255 100 100"),
		Entry("two levels on one trigger, low last", `import control

cmd -> control.set_authority(value=100, channel=p_time)
cmd -> control.set_authority(value=50, channel=p_time)
trig -> p_a
`, "255 50 50 / 255 255 50 / 255 50 50"),
		Entry("two levels on one trigger, high last", `import control

cmd -> control.set_authority(value=50, channel=p_time)
cmd -> control.set_authority(value=100, channel=p_time)
trig -> p_a
`, "255 100 100 / 255 255 100 / 255 100 100"),
		Entry("pair", `import control

cmd -> control.set_authority(value=100, channel=p_time)
cmd -> control.set_authority(value=150, channel=p_a)
trig -> p_a
`, "255 100 100 / 255 255 100 / 255 100 100"),
		Entry("pair and a lone data call", `import control

cmd -> control.set_authority(value=100, channel=p_time)
cmd -> control.set_authority(value=150, channel=p_a)
guard -> control.set_authority(value=20, channel=p_a)
trig -> p_a
`, "255 100 20 / 255 20 100 / 255 100 100"),
		Entry("pair and a lone high data call", `import control

cmd -> control.set_authority(value=100, channel=p_time)
cmd -> control.set_authority(value=150, channel=p_a)
guard -> control.set_authority(value=220, channel=p_a)
trig -> p_a
`, "255 100 220 / 255 220 100 / 255 100 100"),
		Entry("pair and a lone time call", `import control

cmd -> control.set_authority(value=100, channel=p_time)
cmd -> control.set_authority(value=150, channel=p_a)
guard -> control.set_authority(value=50, channel=p_time)
trig -> p_a
`, "255 100 50 / 255 50 100 / 255 100 100"),
		Entry("all channels, then the time", `import control

cmd -> control.set_authority(value=100)
cmd -> control.set_authority(value=50, channel=p_time)
trig -> p_a
`, "255 50 50 / 255 255 50 / 255 50 50"),
		Entry("the time, then all channels", `import control

cmd -> control.set_authority(value=50, channel=p_time)
cmd -> control.set_authority(value=100)
trig -> p_a
`, "255 100 100 / 255 255 100 / 255 100 100"),
		Entry("default under the entry of the data", `import control

authority (100 p_a 200)
cmd -> control.set_authority(value=50, channel=p_time)
trig -> p_a
`, "100 50 50 / 100 100 50 / 100 50 50"),
		Entry("steps: time, then data", `import control

sequence hold() {
    control.set_authority(value=100, channel=p_time)
    control.set_authority(value=150, channel=p_a)
}
cmd => hold()
trig -> p_a
`, "255 100 100 / 255 255 100 / 255 100 100"),
		Entry("steps: data, then time", `import control

sequence hold() {
    control.set_authority(value=150, channel=p_a)
    control.set_authority(value=100, channel=p_time)
}
cmd => hold()
trig -> p_a
`, "255 100 100 / 255 255 100 / 255 100 100"),
		Entry("steps: time, then data, from a low default", `import control

authority 50
sequence hold() {
    control.set_authority(value=100, channel=p_time)
    control.set_authority(value=150, channel=p_a)
}
cmd => hold()
trig -> p_a
`, "50 100 100 / 50 50 100 / 50 100 100"),
		Entry("steps: 1 -> time, then 1 -> data", `import control

sequence hold() {
    1 -> control.set_authority(value=100, channel=p_time)
    1 -> control.set_authority(value=150, channel=p_a)
}
cmd => hold()
trig -> p_a
`, "255 100 100 / 255 255 100 / 255 100 100"),
		Entry("steps that wait: cmd -> time, then guard -> data", `import control

sequence hold() {
    guard -> control.set_authority(value=100, channel=p_time)
    guard -> control.set_authority(value=150, channel=p_a)
}
cmd => hold()
trig -> p_a
`, "255 255 100 / 255 255 255 / 255 255 255"),
		Entry("stage: the time alone, 1 -> data", `import control

sequence hold() {
    stage {
        control.set_authority(value=100, channel=p_time)
        1 -> control.set_authority(value=150, channel=p_a)
    }
}
cmd => hold()
trig -> p_a
`, "255 100 100 / 255 255 100 / 255 100 100"),
		Entry("stage: 1 -> time, 1 -> data", `import control

sequence hold() {
    stage {
        1 -> control.set_authority(value=100, channel=p_time)
        1 -> control.set_authority(value=150, channel=p_a)
    }
}
cmd => hold()
trig -> p_a
`, "255 100 100 / 255 255 100 / 255 100 100"),
		Entry("routing tables, a pair", `import control

cmd > 5 -> select() -> { true: 1 -> control.set_authority(value=100, channel=p_time) }
cmd > 5 -> select() -> { true: 1 -> control.set_authority(value=150, channel=p_a) }
trig -> p_a
`, "255 100 100 / 255 255 100 / 255 100 100"),
		Entry("routing table, the time on both routes", `import control

cmd > 10 -> select() -> {
    true: 1 -> control.set_authority(value=50, channel=p_time),
    false: 1 -> control.set_authority(value=100, channel=p_time)
}
trig -> p_a
`, "255 50 50 / 255 255 50 / 255 100 50"),
		Entry("behind a function, one data", `import control

func g() {x u8} u8 {
    return x
}
cmd -> g() -> control.set_authority(value=50, channel=p_time)
trig -> p_a
`, "255 50 50 / 255 255 50 / 255 50 50"),
		Entry(
			"checker 1: a data channel above the default, time not named",
			`import control

authority (50 p_a 200)
func f() {
    p_a = trig
    p_b = trig
}
trig -> f()

`,
			"50 50 50 / 50 50 50 / 50 50 50",
			"50 50 50 / 50 50 50 / 50 50 50",
		),
		Entry(
			"checker 2: default 50, a call of 200 for a virtual channel",
			`import control

authority 50
trig -> p_v
cmd -> control.set_authority(value=200, channel=p_v)
trig -> p_a
`,
			"50 50 50 / 50 50 50 / 50 50 50",
		),
		Entry("checker 3: time 50 under 200, a call of 150 for one", `import control

authority (200 p_time 50)
func f() {
    p_a = trig
    p_b = trig
}
trig -> f()
cmd -> control.set_authority(value=150, channel=p_a)
`, "50 150 150 / 50 50 150 / 50 150 150", "50 200 200 / 50 50 200 / 50 200 200"),
		Entry("checker 4: cmd -> time 50, u8(cmd > 0) -> data 200", `import control

func f() {
    p_a = trig
    p_b = trig
}
trig -> f()
cmd -> control.set_authority(value=50, channel=p_time)
u8(cmd > 0) -> control.set_authority(value=200, channel=p_a)
`, "255 50 50 / 255 255 50 / 255 50 50", "255 50 50 / 255 255 50 / 255 50 50"),
		Entry(
			"checker 5: time 50 under 200, a call for a virtual channel",
			`import control

authority (200 p_time 50)
trig -> p_v
func f() {
    p_a = trig
    p_b = trig
}
trig -> f()
cmd -> control.set_authority(value=150, channel=p_v)
`,
			"50 200 200 / 50 50 200 / 50 200 200",
			"50 200 200 / 50 50 200 / 50 200 200",
		),
		Entry(
			"checker 6: time 50 under 200, a call for a stored channel of another time",
			`import control

authority (200 p_time 50)
trig -> p_o
func f() {
    p_a = trig
    p_b = trig
}
trig -> f()
cmd -> control.set_authority(value=150, channel=p_o)
`,
			"50 200 200 / 50 50 200 / 50 200 200",
			"50 200 200 / 50 50 200 / 50 200 200",
		),
		Entry("time alone at 50, then a call for a virtual channel", `import control

trig -> p_v
cmd -> control.set_authority(value=50, channel=p_time)
guard -> control.set_authority(value=150, channel=p_v)
trig -> p_a
`, "255 50 255 / 255 255 50 / 255 50 50"),
		Entry(
			"time alone at 50, then a call for a stored channel of another time",
			`import control

trig -> p_o
cmd -> control.set_authority(value=50, channel=p_time)
guard -> control.set_authority(value=150, channel=p_o)
trig -> p_a
`,
			"255 50 255 / 255 255 50 / 255 50 50",
		),
		Entry("time alone at 50, then a call for another time channel", `import control

trig -> p_o
cmd -> control.set_authority(value=50, channel=p_time)
guard -> control.set_authority(value=150, channel=p_otime)
trig -> p_a
`, "255 50 255 / 255 255 50 / 255 50 50"),
		Entry(
			"pair at one level, then a call for a stored channel of another time",
			`import control

trig -> p_o
cmd -> control.set_authority(value=100, channel=p_time)
cmd -> control.set_authority(value=100, channel=p_a)
guard -> control.set_authority(value=150, channel=p_o)
trig -> p_a
`,
			"255 100 100 / 255 255 100 / 255 100 100",
		),
		Entry("depth: 1 -> data 100, bare data 50, time 70", `import control

sequence hold() {
    stage {
        1 -> control.set_authority(value=100, channel=p_a)
        control.set_authority(value=50, channel=p_a)
        control.set_authority(value=70, channel=p_time)
    }
}
cmd => hold()
trig -> p_a
`, "255 60 60 / 255 255 60 / 255 60 60"),
		Entry("depth: 1 -> data 50, bare data 100, time 70", `import control

sequence hold() {
    stage {
        1 -> control.set_authority(value=50, channel=p_a)
        control.set_authority(value=100, channel=p_a)
        control.set_authority(value=70, channel=p_time)
    }
}
cmd => hold()
trig -> p_a
`, "255 50 50 / 255 255 50 / 255 50 50"),
		Entry("stage: the time 100, trig -> data 150", `import control

sequence hold() {
    stage {
        control.set_authority(value=100, channel=p_time)
        1.0 -> control.set_authority(value=150, channel=p_a)
    }
}
cmd => hold()
trig -> p_a
`, "255 100 100 / 255 255 100 / 255 100 100"),
		Entry("all channels 50, then data 200, on one trigger", `import control

authority 50
cmd -> control.set_authority(value=50)
cmd -> control.set_authority(value=200, channel=p_a)
trig -> p_a
`, "50 50 50 / 50 50 50 / 50 50 50"),
		Entry("data 200, then all channels 50, on one trigger", `import control

authority 50
cmd -> control.set_authority(value=200, channel=p_a)
cmd -> control.set_authority(value=50)
trig -> p_a
`, "50 50 50 / 50 50 50 / 50 50 50"),
		Entry(
			"data above the default, then a call for a virtual channel",
			`import control

authority (50 p_a 200)
trig -> p_v
func f() {
    p_a = trig
    p_b = trig
}
trig -> f()
cmd -> control.set_authority(value=1, channel=p_v)
`,
			"50 200 200 / 50 50 200 / 50 200 200",
			"50 50 50 / 50 50 50 / 50 50 50",
		),
		Entry("data above the default, then a call of its own", `import control

authority (50 p_a 200)
cmd -> control.set_authority(value=150, channel=p_a)
trig -> p_a
`, "50 150 150 / 50 50 150 / 50 150 150"),
		Entry("steps: guard -> the time 100, then bare data 150", `import control

sequence hold() {
    guard -> control.set_authority(value=100, channel=p_time)
    control.set_authority(value=150, channel=p_a)
}
cmd => hold()
trig -> p_a
`, "255 255 100 / 255 255 255 / 255 255 255"),
		Entry("steps: bare time 100, then guard -> data 150", `import control

sequence hold() {
    control.set_authority(value=100, channel=p_time)
    guard -> control.set_authority(value=150, channel=p_a)
}
cmd => hold()
trig -> p_a
`, "255 100 150 / 255 255 100 / 255 100 100"),
		Entry("steps: guard -> the time 100, two data", `import control

func f() {
    p_a = trig
    p_b = trig
}
trig -> f()
sequence hold() {
    guard -> control.set_authority(value=100, channel=p_time)
}
cmd => hold()
`, "255 255 100 / 255 255 255 / 255 255 255", "255 255 100 / 255 255 255 / 255 255 255"),
		Entry("steps: time 50, then guard -> a virtual channel", `import control

trig -> p_v
sequence hold() {
    control.set_authority(value=50, channel=p_time)
    guard -> control.set_authority(value=1, channel=p_v)
}
cmd => hold()
trig -> p_a
`, "255 50 255 / 255 255 50 / 255 50 50"),
		Entry("stage: time 50, and guard -> a virtual channel", `import control

trig -> p_v
sequence hold() {
    stage {
        control.set_authority(value=50, channel=p_time)
        guard -> control.set_authority(value=1, channel=p_v)
    }
}
cmd => hold()
trig -> p_a
`, "255 50 255 / 255 255 50 / 255 50 50"),
		Entry(
			"case A: data with a call of its own, then a call for a virtual channel",
			`import control

authority (200 p_time 50)
trig -> p_v
cmd -> control.set_authority(value=100, channel=p_a)
guard -> control.set_authority(value=1, channel=p_v)
trig -> p_a
`,
			"50 100 100 / 50 200 100 / 50 100 100",
		),
		Entry("case 3.2: case A with the time not named", `import control

authority (50 p_a 200)
trig -> p_v
cmd -> control.set_authority(value=100, channel=p_a)
guard -> control.set_authority(value=20, channel=p_v)
trig -> p_a
`, "50 100 100 / 50 200 100 / 50 100 100"),
		Entry("case B: a call for a virtual channel behind a function", `import control

authority (200 p_time 50)
func g() {x u8} u8 {
    return x
}
trig -> p_v
cmd -> g() -> control.set_authority(value=1, channel=p_v)
trig -> p_a
`, "50 200 200 / 50 50 200 / 50 200 200"),
		Entry("one cycle, time 50 and a call for a virtual channel", `import control

trig -> p_v
u8(cmd > 5) => control.set_authority(value=50, channel=p_time)
u8(cmd > 10) => control.set_authority(value=1, channel=p_v)
trig -> p_a
`, "255 50 50 / 255 255 50 / 255 50 255"),
		Entry("one cycle, lone call last", `import control

u8(cmd > 5) => control.set_authority(value=100, channel=p_time)
u8(cmd > 5) => control.set_authority(value=100, channel=p_a)
u8(cmd > 10) => control.set_authority(value=220, channel=p_a)
trig -> p_a
`, "255 100 100 / 255 255 100 / 255 100 220"),
		Entry("one cycle, pair last", `import control

u8(cmd > 10) => control.set_authority(value=220, channel=p_a)
u8(cmd > 5) => control.set_authority(value=100, channel=p_time)
u8(cmd > 5) => control.set_authority(value=100, channel=p_a)
trig -> p_a
`, "255 100 100 / 255 255 100 / 255 100 220"),
		Entry("STOP form 3: pair, then a call for the other data", `import control

func f() {
    p_a = trig
    p_b = trig
}
trig -> f()
cmd -> control.set_authority(value=100, channel=p_time)
cmd -> control.set_authority(value=150, channel=p_a)
guard -> control.set_authority(value=200, channel=p_b)
`, "255 100 150 / 255 255 100 / 255 100 100", "255 100 200 / 255 200 100 / 255 100 100"),
	)
})
