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
	"math"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("format-string end-to-end runtime", func() {
	lastString := func(fr telem.Frame[uint32], key uint32) string {
		GinkgoHelper()
		ch := fr.Get(key)
		Expect(ch.Series).ToNot(BeEmpty(), "channel %d not written", key)
		s := ch.Series[len(ch.Series)-1]
		vals := s.Unmarshal[string]()
		Expect(vals).ToNot(BeEmpty())
		return vals[len(vals)-1]
	}

	runFmtTrigger := func(ctx SpecContext, source string) string {
		GinkgoHelper()
		resolver := channelSymbols(map[string]channelDef{
			"trig": {types.U8(), 100},
			"log":  {types.String(), 101},
		})
		h := newRuntimeHarness(ctx,
			`func f() {
			    log = `+source+`
			}
			trig -> f()`, resolver,
			channels.Digest{Key: 100, DataType: telem.Uint8T},
			channels.Digest{Key: 101, DataType: telem.StringT},
		)
		defer h.Close(ctx)
		h.Ingest(100, telem.NewSeriesV[uint8](1))
		for range 5 {
			h.Tick(ctx, telem.Millisecond)
			h.channelState.ClearReads()
		}
		out, _ := h.Flush()
		return lastString(out, 101)
	}

	// Runs a whole program that writes to log, driven by a u8 trigger.
	runProgram := func(ctx SpecContext, program string) string {
		GinkgoHelper()
		resolver := channelSymbols(map[string]channelDef{
			"trig": {types.U8(), 100},
			"log":  {types.String(), 101},
		})
		h := newRuntimeHarness(ctx, program, resolver,
			channels.Digest{Key: 100, DataType: telem.Uint8T},
			channels.Digest{Key: 101, DataType: telem.StringT},
		)
		defer h.Close(ctx)
		h.Ingest(100, telem.NewSeriesV[uint8](1))
		h.Tick(ctx, telem.Millisecond)
		out, _ := h.Flush()
		return lastString(out, 101)
	}

	runFmtChannel := func(
		ctx SpecContext,
		source, arcType string,
		valueType types.Type,
		valueDT telem.DataType,
		ingest func(*runtimeHarness),
	) string {
		GinkgoHelper()
		resolver := channelSymbols(map[string]channelDef{
			"v":   {valueType, 100},
			"log": {types.String(), 101},
		})
		h := newRuntimeHarness(ctx,
			`func f() {val `+arcType+`} {
			    log = `+source+`
			}
			v -> f()`, resolver,
			channels.Digest{Key: 100, DataType: valueDT},
			channels.Digest{Key: 101, DataType: telem.StringT},
		)
		defer h.Close(ctx)
		ingest(h)
		for range 5 {
			h.Tick(ctx, telem.Millisecond)
			h.channelState.ClearReads()
		}
		out, _ := h.Flush()
		return lastString(out, 101)
	}

	Describe("Literal raw strings (no placeholders)", func() {
		DescribeTable(
			"emits literal text verbatim",
			func(ctx SpecContext, source, expected string) {
				Expect(runFmtTrigger(ctx, source)).To(Equal(expected))
			},
			Entry("plain word", `f"static"`, "static"),
			Entry("single space", `f" "`, " "),
			Entry("multi-word with punctuation", `f"hello, world!"`, "hello, world!"),
			Entry("doubled open brace", `f"{{"`, "{"),
			Entry("doubled close brace", `f"}}"`, "}"),
			Entry("bare close brace is literal", `f"}"`, "}"),
			Entry("doubled braces around literal", `f"{{x}}"`, "{x}"),
			Entry(
				"doubled braces mixed with text",
				`f"pre {{ mid }} post"`,
				"pre { mid } post",
			),
			Entry("embedded double quotes", `f"he said \"hi\""`, `he said "hi"`),
		)
	})

	Describe("Single placeholder, no format spec", func() {
		DescribeTable("renders numeric literal placeholders via str() conversion",
			func(ctx SpecContext, source, expected string) {
				Expect(runFmtTrigger(ctx, source)).To(Equal(expected))
			},
			Entry("integer literal", `f"the answer is {42}"`, "the answer is 42"),
			Entry("negative integer literal", `f"negative: {-7}"`, "negative: -7"),
			Entry("zero", `f"zero: {0}"`, "zero: 0"),
			Entry("float literal", `f"pi: {3.14}"`, "pi: 3.14"),
			Entry("float literal trailing zeros stripped", `f"x: {1.0}"`, "x: 1"),
			Entry("explicit f32 cast", `f"x: {f32(3.14)}"`, "x: 3.14"),
			Entry("explicit f64 cast", `f"x: {f64(3.14)}"`, "x: 3.14"),
			Entry("explicit i32 cast", `f"x: {i32(42)}"`, "x: 42"),
			Entry("explicit u32 cast", `f"x: {u32(42)}"`, "x: 42"),
			Entry("explicit u8 cast", `f"x: {u8(255)}"`, "x: 255"),
		)

		DescribeTable("renders channel value of each numeric type",
			func(
				ctx SpecContext,
				arcType string,
				valueType types.Type,
				valueDT telem.DataType,
				ingest func(*runtimeHarness),
				expected string,
			) {
				Expect(
					runFmtChannel(
						ctx,
						`f"x={val}"`,
						arcType,
						valueType,
						valueDT,
						ingest,
					),
				).
					To(Equal(expected))
			},
			Entry(
				"u8 channel",
				"u8",
				types.U8(),
				telem.Uint8T,
				func(h *runtimeHarness) { h.Ingest(100, telem.NewSeriesV[uint8](7)) },
				"x=7",
			),
			Entry(
				"u16 channel",
				"u16",
				types.U16(),
				telem.Uint16T,
				func(h *runtimeHarness) { h.Ingest(100, telem.NewSeriesV[uint16](7)) },
				"x=7",
			),
			Entry(
				"u32 channel",
				"u32",
				types.U32(),
				telem.Uint32T,
				func(h *runtimeHarness) { h.Ingest(100, telem.NewSeriesV[uint32](4000000000)) },
				"x=4000000000",
			),
			Entry(
				"u64 channel",
				"u64",
				types.U64(),
				telem.Uint64T,
				func(h *runtimeHarness) { h.Ingest(100, telem.NewSeriesV[uint64](18000000000000000000)) },
				"x=18000000000000000000",
			),
			Entry(
				"i32 channel",
				"i32",
				types.I32(),
				telem.Int32T,
				func(h *runtimeHarness) { h.Ingest(100, telem.NewSeriesV[int32](-42)) },
				"x=-42",
			),
			Entry(
				"i64 channel",
				"i64",
				types.I64(),
				telem.Int64T,
				func(h *runtimeHarness) { h.Ingest(100, telem.NewSeriesV[int64](-1700000000)) },
				"x=-1700000000",
			),
			Entry(
				"f32 channel",
				"f32",
				types.F32(),
				telem.Float32T,
				func(h *runtimeHarness) { h.Ingest(100, telem.NewSeriesV[float32](3.14)) },
				"x=3.14",
			),
			Entry(
				"f64 channel high precision",
				"f64",
				types.F64(),
				telem.Float64T,
				func(h *runtimeHarness) {
					h.Ingest(100, telem.NewSeriesV(0.1234567890123456))
				},
				"x=0.1234567890123456",
			),
		)

		It(
			"renders a string-typed placeholder bound to a local string",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"trig": {types.U8(), 100},
					"log":  {types.String(), 101},
				})
				h := newRuntimeHarness(ctx, `
				func f() {
				    name := "probe"
				    log = `+`f"hello, {name}"`+`
				}
				trig -> f()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.StringT},
				)
				defer h.Close(ctx)
				h.Ingest(100, telem.NewSeriesV[uint8](1))
				for range 5 {
					h.Tick(ctx, telem.Millisecond)
					h.channelState.ClearReads()
				}
				out, _ := h.Flush()
				Expect(lastString(out, 101)).To(Equal("hello, probe"))
			},
		)
	})

	Describe("Bool placeholders", func() {
		DescribeTable(
			"renders bool literals",
			func(ctx SpecContext, source, expected string) {
				Expect(runFmtTrigger(ctx, source)).To(Equal(expected))
			},
			Entry("true literal", `f"{true}"`, "true"),
			Entry("false literal", `f"{false}"`, "false"),
			Entry(
				"bool literal with surrounding text",
				`f"active={true}"`,
				"active=true",
			),
			Entry("two bool placeholders", `f"{true} and {false}"`, "true and false"),
		)

		DescribeTable("renders a literal-const bool variable placeholder",
			func(ctx SpecContext, program, expected string) {
				Expect(runProgram(ctx, program)).To(Equal(expected))
			},
			Entry("flow context true", `flag := true
trig -> f"v={flag}" -> log`, "v=true"),
			Entry("flow context false", `flag := false
trig -> f"v={flag}" -> log`, "v=false"),
			Entry("func context true", `func f() {
    b := true
    log = f"v={b}"
}
trig -> f()`, "v=true"),
			Entry("func context false", `func f() {
    b := false
    log = f"v={b}"
}
trig -> f()`, "v=false"),
		)
	})

	Describe("Unit variable placeholders", func() {
		DescribeTable("renders a flow variable in the unit of its type",
			func(ctx SpecContext, program, expected string) {
				Expect(runProgram(ctx, program)).To(Equal(expected))
			},
			Entry("inferred integer", `r := 10khz
trig -> f"v={r}" -> log`, "v=10"),
			Entry("inferred float", `q := 14.7psi
trig -> f"v={q}" -> log`, "v=14.7"),
			Entry("inferred duration", `d := 5s
trig -> f"v={d}" -> log`, "v=5"),
			Entry("typed duration", `d i64 ns := 5s
trig -> f"v={d}" -> log`, "v=5000000000"),
			Entry("typed duration in milliseconds", `d i64 ms := 5s
trig -> f"v={d}" -> log`, "v=5000"),
			Entry("duration in a plain integer", `d i64 := 5s
trig -> f"v={d}" -> log`, "v=5"),
			Entry("pressure in a plain float", `q f64 := 14.7psi
trig -> f"v={q}" -> log`, "v=14.7"),
		)
	})

	Describe("Placeholder strings outside a lone flow node", func() {
		// An event changes the inputs of a program before a run of ticks.
		type event func(h *runtimeHarness)
		value := func(v float64) event {
			return func(h *runtimeHarness) { h.Ingest(102, telem.NewSeriesV(v)) }
		}
		fire := event(func(h *runtimeHarness) {
			h.Ingest(100, telem.NewSeriesV[uint8](1))
		})
		say := func(v string) event {
			return func(h *runtimeHarness) { h.Ingest(103, telem.NewSeriesV(v)) }
		}
		// Runs program for five ticks of one millisecond after each event and returns
		// each string that it writes to log.
		run := func(ctx SpecContext, program string, events ...event) []string {
			GinkgoHelper()
			resolver := channelSymbols(map[string]channelDef{
				"trig":   {types.U8(), 100},
				"log":    {types.String(), 101},
				"sensor": {types.F64(), 102},
				"text":   {types.String(), 103},
			})
			h := newRuntimeHarness(ctx, program, resolver,
				channels.Digest{Key: 100, DataType: telem.Uint8T},
				channels.Digest{Key: 101, DataType: telem.StringT},
				channels.Digest{Key: 102, DataType: telem.Float64T},
				channels.Digest{Key: 103, DataType: telem.StringT},
			)
			defer h.Close(ctx)
			logged := make([]string, 0, len(events))
			elapsed := telem.TimeSpan(0)
			for _, e := range events {
				e(h)
				for range 5 {
					h.Tick(ctx, elapsed)
					elapsed += telem.Millisecond
					h.channelState.ClearReads()
					out, _ := h.Flush()
					for _, s := range out.Get(101).Series {
						logged = append(logged, s.Unmarshal[string]()...)
					}
				}
			}
			return logged
		}
		// Runs program with each sensor value and a trigger at the same time.
		runSensor := func(
			ctx SpecContext,
			program string,
			values ...float64,
		) []string {
			GinkgoHelper()
			events := make([]event, len(values))
			for i, v := range values {
				events[i] = func(h *runtimeHarness) {
					value(v)(h)
					fire(h)
				}
			}
			return run(ctx, program, events...)
		}

		DescribeTable(
			"renders the placeholder",
			func(ctx SpecContext, program, expected string) {
				logged := runSensor(ctx, program, 1.5)
				Expect(logged).ToNot(BeEmpty())
				Expect(logged).To(HaveEach(expected))
			},
			Entry("variable value at the top level", `v := 1.23
msg := f"{v}"
msg -> log`, "1.23"),
			Entry("variable value in a sequence", `sequence main {
    v := 1.23
    msg := f"{v}"
    msg -> log
}
trig => main`, "1.23"),
			Entry("variable value in a stage", `sequence main {
    stage s1 {
        v := 1.23
        msg := f"{v}"
        msg -> log
    }
}
trig => main`, "1.23"),
			Entry("stateful variable value", `sequence main {
    v := 1.23
    msg str $= f"{v}"
    stage s1 {
        msg -> log
    }
}
trig => main`, "1.23"),
			Entry("function input", `func show(s str) {
    log = s
}
v := 1.23
trig -> show(f"{v}")`, "1.23"),
			Entry("function input that reads a channel", `func show(s str) {
    log = s
}
trig -> show(f"{sensor}")`, "1.5"),
			Entry("inside a larger expression", `v := 1.23
f"{v}" + "!" -> log`, "1.23!"),
			Entry("computed variable inside a larger expression", `v := 1.0 + 0.23
f"{v}" + "!" -> log`, "1.23!"),
			Entry(
				"function input with a call that takes a string",
				"func show(s str) {\n"+
					"    log = s\n}\ntrig -> show(f`n={len(\"abc\")}`)",
				"n=3",
			),
			Entry("function input with escaped quotes in a call", `func show(s str) {
    log = s
}
trig -> show(f"n={len(\"abc\")}")`, "n=3"),
			Entry("local variable value in a function", `func show() {
    a := 7
    msg := f"{a}"
    log = msg
}
trig -> show()`, "7"),
			Entry("assignment in a function", `func show() {
    x := 1.23
    s := "a"
    s = f"{x}"
    log = s
}
trig -> show()`, "1.23"),
			Entry("assignment in a sequence", `sequence main {
    x := 1.23
    s := "a"
    s = f"{x}"
    s -> log
}
trig => main`, "1.23"),
			Entry("named function input", `func show(s str) {
    log = s
}
x := 1.23
trig -> show(s=f"{x}")`, "1.23"),
		)

		It("Should take a transition on a placeholder string", func(ctx SpecContext) {
			Expect(runSensor(ctx, `sequence main {
    stage s1 {
        f"{sensor}" => next
    }
    stage s2 {
        "moved" -> log
    }
}
true => main`, 1.5, 2.5)).To(Equal([]string{"moved"}))
		})

		DescribeTable("follows a channel",
			func(ctx SpecContext, program string, expected []string) {
				Expect(runSensor(ctx, program, 1.5, 2.5)).To(Equal(expected))
			},
			Entry("lone flow node", `f"{sensor}" -> log`, []string{"1.5", "2.5"}),
			Entry("variable value", `msg := f"{sensor}"
msg -> log`, []string{"1.5", "2.5"}),
			Entry("function input", `func show(s str) {
    log = s
}
sensor -> show(f"{sensor}")`, []string{"1.5", "2.5"}),
			Entry("inside a larger expression", `f"{sensor}" + "!" -> log`,
				[]string{"1.5!", "2.5!"}),
			Entry("named function input", `func show(s str) {
    log = s
}
trig -> show(s=f"{sensor}")`, []string{"1.5", "2.5"}),
			Entry("two function inputs", `func show(a str, b str) {
    log = a + b
}
trig -> show(f"{sensor}", f"!{sensor}")`, []string{"1.5!1.5", "2.5!2.5"}),
			Entry("function input beside a trigger", `func tag(prefix str) {x f64} str {
    return prefix + "|"
}
sensor -> tag(f"p{sensor}") -> log`, []string{"p1.5|", "p2.5|"}),
			Entry("function trigger", `func show() {s str} {
    log = s
}
f"{sensor}" -> show()`, []string{"1.5", "2.5"}),
			Entry("reassigned variable value", `sequence main {
    msg := "a"
    msg = f"{sensor}"
    msg -> log
}
trig => main`, []string{"1.5", "2.5"}),
			Entry("format string in a placeholder", "f\"a{f`{sensor}`}\" -> log",
				[]string{"a1.5", "a2.5"}),
			Entry("assignment in a function", `func show() {
    s := "a"
    s = f"{sensor}"
    log = s
}
trig -> show()`, []string{"1.5", "2.5"}),
		)

		DescribeTable("follows a channel that changes with no trigger",
			func(ctx SpecContext, program string, expected []string) {
				Expect(run(
					ctx, program, fire, value(1.5), value(2.5), value(3.5),
				)).To(Equal(expected))
			},
			Entry("lone flow node", `f"{sensor}" -> log`,
				[]string{"1.5", "2.5", "3.5"}),
			Entry("variable value", `msg := f"{sensor}"
msg -> log`, []string{"1.5", "2.5", "3.5"}),
			Entry("channel read/write variable", `x := sensor
f"{x}" -> log`, []string{"1.5", "2.5", "3.5"}),
			Entry("channel-read variable in a variable value", `x := sensor * 2.0
msg := f"{x}"
msg -> log`, []string{"3", "5", "7"}),
			Entry("flow write to a variable in a stage", `sequence main {
    stage s1 {
        s := "a"
        f"{sensor}" -> s
        s -> log
    }
}
trig => main`, []string{"a", "1.5", "2.5", "3.5"}),
			Entry("inside a larger expression", `f"{sensor}" + "!" -> log`,
				[]string{"1.5!", "2.5!", "3.5!"}),
			Entry("function input", `func show(s str) {
    log = s
}
sensor -> show(f"{sensor}")`, []string{"1.5", "2.5", "3.5"}),
		)

		DescribeTable("takes the latest value of a channel when a trigger fires",
			func(ctx SpecContext, program string) {
				Expect(run(
					ctx, program, value(1.5), value(2.5), fire, value(3.5), fire,
				)).To(Equal([]string{"2.5", "3.5"}))
			},
			Entry("flow node", `trig -> f"{sensor}" -> log`),
			Entry("function input", `func show(s str) {
    log = s
}
trig -> show(f"{sensor}")`),
			Entry("named function input", `func show(s str) {
    log = s
}
trig -> show(s=f"{sensor}")`),
			Entry("assignment in a function", `func show() {
    s := "a"
    s = f"{sensor}"
    log = s
}
trig -> show()`),
			Entry("channel read/write variable", `x := sensor
trig -> f"{x}" -> log`),
		)

		It("Should follow a channel through an assignment in a stage", func(
			ctx SpecContext,
		) {
			logged := run(ctx, `sequence main {
    stage s1 {
        s := "a"
        s = f"{sensor}"
        s -> log
    }
}
trig => main`, fire, value(1.5), value(2.5), value(3.5))
			// The assignment runs on each pass, so each value repeats.
			Expect(slices.Compact(logged)).To(Equal(
				[]string{"a", "0", "1.5", "2.5", "3.5"},
			))
		})

		It("Should follow a channel through a string joined to a format string", func(
			ctx SpecContext,
		) {
			logged := run(ctx, `sequence main {
    stage s1 {
        s2 := "const" + text + f" {text}"
        s2 -> log
    }
}
trig => main`, fire, say("x"), say("y"), say("z"))
			Expect(logged).To(Equal([]string{"constx x", "consty y", "constz z"}))
		})

		It("Should read a module constant in a call in a function input", func(
			ctx SpecContext,
		) {
			resolver := channelSymbols(map[string]channelDef{
				"log": {types.String(), 101},
			})
			h := newModuleRuntimeHarness(ctx, `import (
    time
    codes as c
)
func create(name str) str {
    log = name
    return name
}
a := c.layout

true => inline sequence {
    key := create(f"Daily Range ({time.format(time.now(), a)})")
    time.wait(5s)
}`, map[string]string{"codes": `export layout := "day"`}, resolver,
				channels.Digest{Key: 101, DataType: telem.StringT},
			)
			defer h.Close(ctx)
			logged := make([]string, 0, 1)
			for i := range 5 {
				h.Tick(ctx, telem.TimeSpan(i)*telem.Millisecond)
				h.channelState.ClearReads()
				out, _ := h.Flush()
				for _, s := range out.Get(101).Series {
					logged = append(logged, s.Unmarshal[string]()...)
				}
			}
			Expect(logged).To(Equal([]string{"Daily Range (day)"}))
		})

		It(
			"Should render the entry value and then the reassigned value on a timer",
			func(ctx SpecContext) {
				logged := runSensor(ctx, `import time
sequence main {
    stage s1 {
        v := 0.5
        v = 1.23
        time.interval(2ms) -> f"{v}" -> log
    }
}
true => main`, 1.5)
				Expect(logged).To(Equal([]string{"0.5", "1.23", "1.23"}))
			},
		)

		It(
			"Should read a reassigned variable inside a larger expression",
			func(ctx SpecContext) {
				logged := runSensor(ctx, `sequence main {
    v := 0.5
    v = 1.23
    f"{v}" + "!" -> log
}
trig => main`, 1.5)
				Expect(logged).To(Equal([]string{"1.23!"}))
			},
		)

		It(
			"Should follow a channel-read variable inside a larger expression",
			func(ctx SpecContext) {
				logged := runSensor(ctx, `v := sensor * 2.0
f"{v}" + "!" -> log`, 1.5, 2.5)
				Expect(logged).To(Equal([]string{"3!", "5!"}))
			},
		)
	})

	Describe("Single placeholder with valid format spec", func() {
		DescribeTable("integer types format with valid Go fmt verbs",
			func(ctx SpecContext, source, expected string) {
				Expect(runFmtTrigger(ctx, source)).To(Equal(expected))
			},
			Entry("decimal", `f"{i32(42):d}"`, "42"),
			Entry("decimal with width", `f"{i32(42):5d}"`, "   42"),
			Entry("decimal zero-padded", `f"{i32(7):05d}"`, "00007"),
			Entry("decimal with sign", `f"{i32(42):+d}"`, "+42"),
			Entry("hex lower", `f"{i32(255):x}"`, "ff"),
			Entry("hex upper", `f"{i32(255):X}"`, "FF"),
			Entry("hex zero-padded", `f"{i32(255):04x}"`, "00ff"),
			Entry("octal", `f"{i32(8):o}"`, "10"),
			Entry("binary", `f"{i32(5):b}"`, "101"),
			Entry("negative decimal", `f"{i32(-42):d}"`, "-42"),
		)

		DescribeTable(
			"integer channel values format with valid specs (i8/i16/i32/i64 promotion)",
			func(
				ctx SpecContext,
				source, arcType string,
				valueType types.Type,
				valueDT telem.DataType,
				ingest func(*runtimeHarness),
				expected string,
			) {
				Expect(runFmtChannel(ctx, source, arcType, valueType, valueDT, ingest)).
					To(Equal(expected))
			},
			Entry(
				"i32 channel :05d",
				`f"{val:05d}"`,
				"i32",
				types.I32(),
				telem.Int32T,
				func(h *runtimeHarness) { h.Ingest(100, telem.NewSeriesV[int32](7)) },
				"00007",
			),
			Entry(
				"i32 channel :+d",
				`f"{val:+d}"`,
				"i32",
				types.I32(),
				telem.Int32T,
				func(h *runtimeHarness) { h.Ingest(100, telem.NewSeriesV[int32](42)) },
				"+42",
			),
			Entry(
				"i64 channel :d",
				`f"{val:d}"`,
				"i64",
				types.I64(),
				telem.Int64T,
				func(h *runtimeHarness) { h.Ingest(100, telem.NewSeriesV[int64](1700000000)) },
				"1700000000",
			),
			Entry(
				"i64 channel :x",
				`f"{val:x}"`,
				"i64",
				types.I64(),
				telem.Int64T,
				func(h *runtimeHarness) { h.Ingest(100, telem.NewSeriesV[int64](255)) },
				"ff",
			),
		)

		DescribeTable("unsigned integer types format with valid Go fmt verbs",
			func(ctx SpecContext, source, expected string) {
				Expect(runFmtTrigger(ctx, source)).To(Equal(expected))
			},
			Entry("u8 decimal", `f"{u8(255):d}"`, "255"),
			Entry("u8 hex", `f"{u8(255):x}"`, "ff"),
			Entry("u8 binary", `f"{u8(255):b}"`, "11111111"),
			Entry("u32 decimal", `f"{u32(4000000000):d}"`, "4000000000"),
			Entry("u32 hex zero-padded", `f"{u32(255):08x}"`, "000000ff"),
			Entry("u32 octal", `f"{u32(8):o}"`, "10"),
			Entry("u64 decimal", `f"{u64(12345):d}"`, "12345"),
			Entry("u64 hex", `f"{u64(255):x}"`, "ff"),
		)

		DescribeTable(
			"unsigned integer channel values format with valid specs (u8/u16/u32/u64 promotion)",
			func(
				ctx SpecContext,
				source, arcType string,
				valueType types.Type,
				valueDT telem.DataType,
				ingest func(*runtimeHarness),
				expected string,
			) {
				Expect(runFmtChannel(ctx, source, arcType, valueType, valueDT, ingest)).
					To(Equal(expected))
			},
			Entry(
				"u8 channel :d",
				`f"{val:d}"`,
				"u8",
				types.U8(),
				telem.Uint8T,
				func(h *runtimeHarness) { h.Ingest(100, telem.NewSeriesV[uint8](255)) },
				"255",
			),
			Entry(
				"u8 channel :x (promoted to u32)",
				`f"{val:x}"`,
				"u8",
				types.U8(),
				telem.Uint8T,
				func(h *runtimeHarness) { h.Ingest(100, telem.NewSeriesV[uint8](255)) },
				"ff",
			),
			Entry(
				"u16 channel :d",
				`f"{val:d}"`,
				"u16",
				types.U16(),
				telem.Uint16T,
				func(h *runtimeHarness) { h.Ingest(100, telem.NewSeriesV[uint16](65000)) },
				"65000",
			),
			Entry(
				"u32 channel :X",
				`f"{val:X}"`,
				"u32",
				types.U32(),
				telem.Uint32T,
				func(h *runtimeHarness) { h.Ingest(100, telem.NewSeriesV[uint32](255)) },
				"FF",
			),
			Entry(
				"u64 channel :x",
				`f"{val:x}"`,
				"u64",
				types.U64(),
				telem.Uint64T,
				func(h *runtimeHarness) { h.Ingest(100, telem.NewSeriesV[uint64](255)) },
				"ff",
			),
		)

		DescribeTable("float types format with valid Go fmt verbs",
			func(ctx SpecContext, source, expected string) {
				Expect(runFmtTrigger(ctx, source)).To(Equal(expected))
			},
			Entry("f64 fixed default", `f"{f64(3.14159):f}"`, "3.141590"),
			Entry("f64 fixed 2 decimals", `f"{f64(3.14159):.2f}"`, "3.14"),
			Entry("f64 fixed 4 decimals", `f"{f64(3.14159):.4f}"`, "3.1416"),
			Entry("f64 fixed width.precision", `f"{f64(3.14):8.3f}"`, "   3.140"),
			Entry("f64 fixed 0 decimals", `f"{f64(3.7):.0f}"`, "4"),
			Entry("f64 scientific lower", `f"{f64(12345.678):e}"`, "1.234568e+04"),
			Entry("f64 scientific upper", `f"{f64(12345.678):E}"`, "1.234568E+04"),
			Entry("f64 general lower", `f"{f64(0.000123):g}"`, "0.000123"),
			Entry("f64 general upper", `f"{f64(0.000123):G}"`, "0.000123"),
			Entry("f32 fixed 2 decimals", `f"{f32(3.14159):.2f}"`, "3.14"),
		)

		DescribeTable(
			"float channel values format with valid specs",
			func(
				ctx SpecContext,
				source, arcType string,
				valueType types.Type,
				valueDT telem.DataType,
				ingest func(*runtimeHarness),
				expected string,
			) {
				Expect(runFmtChannel(ctx, source, arcType, valueType, valueDT, ingest)).
					To(Equal(expected))
			},
			Entry(
				"f32 channel :.2f",
				`f"{val:.2f}"`,
				"f32",
				types.F32(),
				telem.Float32T,
				func(h *runtimeHarness) { h.Ingest(100, telem.NewSeriesV[float32](3.14159)) },
				"3.14",
			),
			Entry(
				"f32 channel :e",
				`f"{val:e}"`,
				"f32",
				types.F32(),
				telem.Float32T,
				func(h *runtimeHarness) { h.Ingest(100, telem.NewSeriesV[float32](12345.678)) },
				"1.234568e+04",
			),
			Entry(
				"f64 channel :.4f",
				`f"{val:.4f}"`,
				"f64",
				types.F64(),
				telem.Float64T,
				func(h *runtimeHarness) { h.Ingest(100, telem.NewSeriesV(3.14159)) },
				"3.1416",
			),
			Entry(
				"f64 channel infinity :10.2f",
				`f"{val:10.2f}"`,
				"f64",
				types.F64(),
				telem.Float64T,
				func(h *runtimeHarness) { h.Ingest(100, telem.NewSeriesV(math.Inf(1))) },
				"  Infinity",
			),
			Entry(
				"f64 channel infinity :+f",
				`f"{val:+f}"`,
				"f64",
				types.F64(),
				telem.Float64T,
				func(h *runtimeHarness) { h.Ingest(100, telem.NewSeriesV(math.Inf(1))) },
				"+Infinity",
			),
			Entry(
				"f64 channel negative infinity :-10e",
				`f"{val:-10e}"`,
				"f64",
				types.F64(),
				telem.Float64T,
				func(h *runtimeHarness) { h.Ingest(100, telem.NewSeriesV(math.Inf(-1))) },
				"-Infinity ",
			),
			Entry(
				"f64 channel :g",
				`f"{val:g}"`,
				"f64",
				types.F64(),
				telem.Float64T,
				func(h *runtimeHarness) { h.Ingest(100, telem.NewSeriesV(0.000123)) },
				"0.000123",
			),
		)
	})

	Describe("Documented Examples table (syntax.mdx)", func() {
		runFmtExample := func(ctx SpecContext, declarations, body string) string {
			GinkgoHelper()
			resolver := channelSymbols(map[string]channelDef{
				"trig": {types.U8(), 100},
				"log":  {types.String(), 101},
			})
			src := `func f() {
			    ` + declarations + `
			    log = ` + body + `
			}
			trig -> f()`
			h := newRuntimeHarness(ctx, src, resolver,
				channels.Digest{Key: 100, DataType: telem.Uint8T},
				channels.Digest{Key: 101, DataType: telem.StringT},
			)
			defer h.Close(ctx)
			h.Ingest(100, telem.NewSeriesV[uint8](1))
			for range 5 {
				h.Tick(ctx, telem.Millisecond)
				h.channelState.ClearReads()
			}
			out, _ := h.Flush()
			return lastString(out, 101)
		}
		DescribeTable(
			"each documented spec produces the documented output",
			func(ctx SpecContext, declarations, body, expected string) {
				Expect(runFmtExample(ctx, declarations, body)).To(Equal(expected))
			},
			Entry("#b alternate-form binary", "", `f"{i32(5):#b}"`, "0b101"),
			Entry("#o alternate-form octal", "", `f"{i32(8):#o}"`, "010"),
			Entry("#x alternate-form hex", "", `f"{i32(255):#x}"`, "0xff"),
			Entry("X uppercase hex", "", `f"{i32(255):X}"`, "FF"),
			Entry("E uppercase scientific", "", `f"{f64(3.14):E}"`, "3.140000E+00"),
			Entry("G uppercase compact", "", `f"{f64(3.14):G}"`, "3.14"),
			Entry("+d signed decimal", "", `f"{i32(42):+d}"`, "+42"),
			Entry("space d leading space", "", `f"{i32(42): d}"`, " 42"),
			Entry("5d width", "", `f"{i32(42):5d}"`, "   42"),
			Entry("-5d left-aligned width", "", `f"{i32(42):-5d}"`, "42   "),
			Entry("05d zero-padded width", "", `f"{i32(42):05d}"`, "00042"),
			Entry("5s string width", `name := "ok"`, `f"{name:5s}"`, "   ok"),
			Entry(
				"-5s left-aligned string width",
				`name := "ok"`,
				`f"{name:-5s}"`,
				"ok   ",
			),
			Entry(".2f float precision", "", `f"{f64(3.14159):.2f}"`, "3.14"),
			Entry("+f signed float", "", `f"{f64(3.14):+f}"`, "+3.140000"),
			Entry("6.2f width and precision", "", `f"{f64(3.14):6.2f}"`, "  3.14"),
			Entry(
				"+08.2f sign zero-pad width precision",
				"",
				`f"{f64(3.14):+08.2f}"`,
				"+0003.14",
			),
			Entry(
				"#06x alternate-form zero-pad hex",
				"",
				`f"{i32(255):#06x}"`,
				"0x0000ff",
			),
		)
	})

	Describe("Multiple placeholders and interleaved escapes", func() {
		DescribeTable("multi-segment concat chains",
			func(ctx SpecContext, source, expected string) {
				Expect(runFmtTrigger(ctx, source)).To(Equal(expected))
			},
			Entry("two placeholders with literal between",
				`f"pre {1} mid {2} post"`, "pre 1 mid 2 post"),
			Entry("adjacent placeholders no separator",
				`f"{1}{2}"`, "12"),
			Entry("placeholder at start",
				`f"{42} trailing"`, "42 trailing"),
			Entry("placeholder at end",
				`f"leading {42}"`, "leading 42"),
			Entry("doubled braces interleaved with placeholders",
				`f"{{ {7} }}"`, "{ 7 }"),
			Entry("three placeholders with mixed specs",
				`f"{1}, {i32(2):05d}, {f64(3.14):.2f}"`, "1, 00002, 3.14"),
			Entry("doubled braces around placeholder",
				`f"{{{42}}}"`, "{42}"),
			Entry("raw string with backslash adjacent to placeholder",
				`rf"C:\logs\{42}.txt"`, `C:\logs\42.txt`),
			Entry("raw string with backslash adjacent and doubled-brace literal",
				`rf"C:\out\{{tag}}-{42}.bin"`, `C:\out\{tag}-42.bin`),
			Entry("raw format string with only doubled braces (no placeholder)",
				`rf"C:\logs\{{abc}}.txt"`, `C:\logs\{abc}.txt`),
		)
	})

	Describe("Flow-form format strings", func() {
		It(
			"renders a raw string with placeholders in flow form",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"sensor": {types.F32(), 100},
					"log":    {types.String(), 101},
				})
				h := newRuntimeHarness(ctx,
					`sensor -> f"v={sensor}" -> log`, resolver,
					channels.Digest{Key: 100, DataType: telem.Float32T},
					channels.Digest{Key: 101, DataType: telem.StringT},
				)
				defer h.Close(ctx)
				h.Ingest(100, telem.NewSeriesV[float32](3.14))
				for range 5 {
					h.Tick(ctx, telem.Millisecond)
					h.channelState.ClearReads()
				}
				out, _ := h.Flush()
				Expect(lastString(out, 101)).To(Equal("v=3.14"))
			},
		)

		It(
			"preserves a numeric format spec in flow form",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"sensor": {types.F64(), 100},
					"log":    {types.String(), 101},
				})
				h := newRuntimeHarness(ctx,
					`sensor -> f"v={sensor:.2f}" -> log`, resolver,
					channels.Digest{Key: 100, DataType: telem.Float64T},
					channels.Digest{Key: 101, DataType: telem.StringT},
				)
				defer h.Close(ctx)
				h.Ingest(100, telem.NewSeriesV(3.14159))
				for range 5 {
					h.Tick(ctx, telem.Millisecond)
					h.channelState.ClearReads()
				}
				out, _ := h.Flush()
				Expect(lastString(out, 101)).To(Equal("v=3.14"))
			},
		)

		It(
			"renders a multi-channel placeholder body in flow form",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"sensor": {types.F32(), 100},
					"t":      {types.I32(), 102},
					"log":    {types.String(), 101},
				})
				h := newRuntimeHarness(ctx,
					`sensor -> f"v={sensor} t={t}" -> log`, resolver,
					channels.Digest{Key: 100, DataType: telem.Float32T},
					channels.Digest{Key: 102, DataType: telem.Int32T},
					channels.Digest{Key: 101, DataType: telem.StringT},
				)
				defer h.Close(ctx)
				h.Ingest(102, telem.NewSeriesV[int32](7))
				h.Ingest(100, telem.NewSeriesV[float32](3.14))
				for range 5 {
					h.Tick(ctx, telem.Millisecond)
					h.channelState.ClearReads()
				}
				out, _ := h.Flush()
				Expect(lastString(out, 101)).To(Equal("v=3.14 t=7"))
			},
		)

		It(
			"renders an rf-prefixed multi-line format string preserving backslashes across newlines",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"sensor": {types.F32(), 100},
					"t":      {types.I32(), 102},
					"log":    {types.String(), 101},
				})
				h := newRuntimeHarness(ctx,
					"sensor -> rf`path\\to: {sensor}\nt={t}` -> log", resolver,
					channels.Digest{Key: 100, DataType: telem.Float32T},
					channels.Digest{Key: 102, DataType: telem.Int32T},
					channels.Digest{Key: 101, DataType: telem.StringT},
				)
				defer h.Close(ctx)
				h.Ingest(102, telem.NewSeriesV[int32](7))
				h.Ingest(100, telem.NewSeriesV[float32](3.14))
				for range 5 {
					h.Tick(ctx, telem.Millisecond)
					h.channelState.ClearReads()
				}
				out, _ := h.Flush()
				Expect(lastString(out, 101)).To(Equal("path\\to: 3.14\nt=7"))
			},
		)

		It(
			"renders an rf-prefixed format string preserving backslashes",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"sensor": {types.F32(), 100},
					"log":    {types.String(), 101},
				})
				h := newRuntimeHarness(ctx,
					`sensor -> rf"path\to: {sensor}" -> log`, resolver,
					channels.Digest{Key: 100, DataType: telem.Float32T},
					channels.Digest{Key: 101, DataType: telem.StringT},
				)
				defer h.Close(ctx)
				h.Ingest(100, telem.NewSeriesV[float32](3.14))
				for range 5 {
					h.Tick(ctx, telem.Millisecond)
					h.channelState.ClearReads()
				}
				out, _ := h.Flush()
				Expect(lastString(out, 101)).To(Equal(`path\to: 3.14`))
			},
		)

		It(
			"renders a multi-line format string with placeholders across newlines",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"sensor": {types.F32(), 100},
					"t":      {types.I32(), 102},
					"log":    {types.String(), 101},
				})
				h := newRuntimeHarness(ctx,
					"sensor -> f`v={sensor}\nt={t}` -> log", resolver,
					channels.Digest{Key: 100, DataType: telem.Float32T},
					channels.Digest{Key: 102, DataType: telem.Int32T},
					channels.Digest{Key: 101, DataType: telem.StringT},
				)
				defer h.Close(ctx)
				h.Ingest(102, telem.NewSeriesV[int32](7))
				h.Ingest(100, telem.NewSeriesV[float32](3.14))
				for range 5 {
					h.Tick(ctx, telem.Millisecond)
					h.channelState.ClearReads()
				}
				out, _ := h.Flush()
				Expect(lastString(out, 101)).To(Equal("v=3.14\nt=7"))
			},
		)

		It(
			"flows a literal raw string (no placeholders) without synthesizing a function",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"trig": {types.U8(), 100},
					"log":  {types.String(), 101},
				})
				h := newRuntimeHarness(ctx,
					`trig -> f"static" -> log`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.StringT},
				)
				defer h.Close(ctx)
				h.Ingest(100, telem.NewSeriesV[uint8](1))
				for range 5 {
					h.Tick(ctx, telem.Millisecond)
					h.channelState.ClearReads()
				}
				out, _ := h.Flush()
				Expect(lastString(out, 101)).To(Equal("static"))
			},
		)

		It(
			"flows a raw format string with only doubled-brace literals (no placeholders)",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"trig": {types.U8(), 100},
					"log":  {types.String(), 101},
				})
				h := newRuntimeHarness(ctx,
					`trig -> rf"C:\logs\{{abc}}.txt" -> log`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.StringT},
				)
				defer h.Close(ctx)
				h.Ingest(100, telem.NewSeriesV[uint8](1))
				for range 5 {
					h.Tick(ctx, telem.Millisecond)
					h.channelState.ClearReads()
				}
				out, _ := h.Flush()
				Expect(lastString(out, 101)).To(Equal(`C:\logs\{abc}.txt`))
			},
		)
	})
	Describe("Placeholder types", func() {
		// run calls f with a = 2 and returns the string f writes.
		run := func(ctx SpecContext, body string) string {
			GinkgoHelper()
			h := newRuntimeHarness(ctx, `
			func double(x f32) f32 {
				return x * 2
			}
			func f() {a f32} {
				b i64 := 7
				c i32 := 4
				s := "x"
				`+body+`
			}
			v -> f()`, channelSymbols(map[string]channelDef{
				"v":   {types.F32(), 100},
				"log": {types.String(), 101},
			}),
				channels.Digest{Key: 100, DataType: telem.Float32T},
				channels.Digest{Key: 101, DataType: telem.StringT},
			)
			defer h.Close(ctx)
			h.Ingest(100, telem.NewSeriesV[float32](2))
			h.Tick(ctx, telem.Millisecond)
			out, _ := h.Flush()
			return lastString(out, 101)
		}

		DescribeTable("Should render a placeholder at its analyzed type",
			func(ctx SpecContext, source, expected string) {
				Expect(run(ctx, "log = "+source+"\nb = b\nc = c\ns = s")).
					To(Equal(expected))
			},
			Entry("literal then variable", `f"{1 + a}"`, "3"),
			Entry("variable then literal", `f"{a + 1}"`, "3"),
			Entry("integer literal on an i32", `f"{c + 1}"`, "5"),
			Entry("integer literal on an i64", `f"{1 + b}"`, "8"),
			Entry("float literal", `f"{1.5}"`, "1.5"),
			Entry("literal arithmetic", `f"{1.5 * 2.0}"`, "3"),
			Entry("a call", `f"{double(a)}"`, "4"),
			Entry("a call with a literal", `f"{double(1 + a)}"`, "6"),
			Entry("nested", `f"{(1 + a) * (2 + a)}"`, "12"),
			Entry("a comparison", `f"{1 < a}"`, "true"),
			Entry(
				"several types",
				`f"{1 + a} {1 + b} {c} {a > 1} {s}"`,
				"3 8 4 true x",
			),
			Entry("the same shape twice", `f"{1 + a}{1 + c}"`, "35"),
			Entry("after doubled braces", `f"{{a}{1 + a}"`, "{a}3"),
			Entry("after an escape", `f"\t{1 + a}"`, "\t3"),
			Entry("an escaped brace doubling a brace", `f"\u007B{1 + a}}"`, "{1 + a}"),
			Entry("after non-ASCII text", `f"°C: {1 + a}"`, "°C: 3"),
			Entry("after CJK text", `f"温度{a + 1}温度{1 + c}"`, "温度3温度5"),
		)
	})
})
