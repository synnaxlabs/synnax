// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package text_test

import (
	"context"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

const (
	// clampFunc writes its channel input only when the value is out of range.
	clampFunc = `func clamp(v chan f32) {
    if v > 100 {
        v = 100
    } else if v < 0 {
        v = 0
    }
}`
	// clampEachFunc also writes each value in range back.
	clampEachFunc = `func clamp(v chan f32) {
    if v > 100 {
        v = 100
    } else if v < 0 {
        v = 0
    } else {
        v = v
    }
}`
	clampReturnFunc = `func clamp(v chan f32) f32 {
    if v > 100 {
        return 100.0
    } else if v < 0.0 {
        return 0.0
    }
    return v
}`
	bumpFunc = `func bump() {
    count = count + 1
}`
	doubleFunc = `func double() {v f32} f32 {
    return v * 2
}`
	addFunc = `func add(k f32) {x f32} f32 {
    return k + 1
}`
	addHeadFunc = `func add_head(k f32) f32 {
    return k + 1
}`
)

// program joins the lines of an Arc program.
func program(lines ...string) string { return strings.Join(lines, "\n") }

// inStage puts lines in a stage of a sequence that runs. The first line is line 3.
func inStage(lines ...string) string {
	body := make([]string, 0, len(lines)+5)
	body = append(body, "sequence main() {", "    stage s {")
	for _, line := range lines {
		body = append(body, "        "+line)
	}
	return program(append(body, "    }", "}", "true => main()")...)
}

var _ = Describe("Channel loops", func() {
	var modules map[string]string
	BeforeEach(func() { modules = map[string]string{} })
	ambient := func() []*symbol.Symbol {
		syms := stl.NewSymbols()
		for i, name := range []string{
			"a", "b", "c", "out", "tick", "cmd_ch", "count", "first", "second",
		} {
			syms = append(syms, &symbol.Symbol{
				Name: name,
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F32()),
				ID:   100 + i,
			})
		}
		return append(
			syms,
			&symbol.Symbol{
				Name: "log",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.String()),
				ID:   200,
			},
			&symbol.Symbol{
				Name: "cmd",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.Bool()),
				ID:   201,
			},
			&symbol.Symbol{
				Name: "valve_cmd",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.U8()),
				ID:   202,
			},
		)
	}
	newRoot := func() *symbol.Symbol {
		loader := text.NewLoader(text.LoaderConfig{
			Source: func(_ context.Context, path string) (text.Module, error) {
				src, ok := modules[path]
				if !ok {
					return text.Module{}, errors.Wrapf(
						symbol.ErrModuleNotFound,
						"%q",
						path,
					)
				}
				return text.Module{Text: text.Text{Raw: src}}, nil
			},
			Ambient: ambient,
		})
		return symbol.NewRoot(nil, ambient(), symbol.WithModules(loader))
	}
	analyze := func(ctx SpecContext, source string) diagnostics.Diagnostics {
		GinkgoHelper()
		parsed := MustSucceed(text.Parse(text.Text{Raw: source}))
		_, diag := text.Analyze(ctx, parsed, newRoot())
		if diag == nil {
			return nil
		}
		return *diag
	}
	message := func(channels string) string {
		return "flow loop: " + channels +
			": each write triggers the next one, with no end"
	}
	// expectLoop expects one diagnostic for source: the loop error on line, with the
	// names of channels.
	expectLoop := func(ctx SpecContext, source string, line int, channels string) {
		GinkgoHelper()
		diag := analyze(ctx, source)
		Expect(diag).To(HaveLen(1), diag.String())
		Expect(diag[0].Code).To(Equal(codes.FlowLoop.Code))
		Expect(diag[0].Severity).To(Equal(codes.FlowLoop.Severity))
		Expect(diag[0].Message).To(Equal(message(channels)))
		Expect(diag[0].Range.Start.Line).To(BeEquivalentTo(line - 1))
	}
	warning := func(channels string) string {
		return "possible flow loop: " + channels +
			": if these flows run at the same time, each write triggers the next " +
			"one, with no end"
	}
	// expectWarning expects one diagnostic for source: the loop warning on line, with
	// the names of channels.
	expectWarning := func(ctx SpecContext, source string, line int, channels string) {
		GinkgoHelper()
		diag := analyze(ctx, source)
		Expect(diag).To(HaveLen(1), diag.String())
		Expect(diag.Errors()).To(BeEmpty())
		Expect(diag[0].Code).To(Equal(codes.PossibleFlowLoop.Code))
		Expect(diag[0].Severity).To(Equal(codes.PossibleFlowLoop.Severity))
		Expect(diag[0].Message).To(Equal(warning(channels)))
		Expect(diag[0].Range.Start.Line).To(BeEquivalentTo(line - 1))
	}
	expectNone := func(ctx SpecContext, source string) {
		GinkgoHelper()
		diag := analyze(ctx, source)
		Expect(diag).To(HaveNoDiagnostics())
	}

	Describe("One flow", func() {
		DescribeTable("Should report a flow that writes a channel that triggers it",
			expectLoop,
			Entry("an expression that reads its target",
				program(`"start" -> log`, `log + "!" -> log`),
				2, "'log' -> 'log'"),
			Entry("a channel through an expression to itself",
				program(`true -> cmd`, `cmd -> not cmd -> cmd`),
				2, "'cmd' -> 'cmd'"),
			Entry("a format string that reads its target",
				`f"{log}!" -> log`,
				1, "'log' -> 'log'"),
			Entry("a function between a channel and itself",
				program(doubleFunc, `a -> double() -> a`),
				4, "'a' -> 'a'"),
			Entry("a function body that writes its channel input",
				program(clampFunc, `cmd_ch -> clamp(cmd_ch)`),
				8, "'cmd_ch' -> 'cmd_ch'"),
			Entry("a function body that writes each value back",
				program(clampEachFunc, `cmd_ch -> clamp(cmd_ch)`),
				10, "'cmd_ch' -> 'cmd_ch'"),
			Entry("a function body that writes a channel by name",
				program(bumpFunc, `count -> bump()`),
				4, "'count' -> 'count'"),
			Entry("a call with no trigger in a stage",
				program(clampFunc, `stage {`, `    clamp(cmd_ch)`, `}`),
				9, "'cmd_ch' -> 'cmd_ch'"),
			Entry("a call with no trigger that writes each value back",
				program(clampEachFunc, `stage {`, `    clamp(cmd_ch)`, `}`),
				11, "'cmd_ch' -> 'cmd_ch'"),
			Entry("a call with no trigger that reads and writes a channel by name",
				program(bumpFunc, `stage {`, `    bump()`, `}`),
				5, "'count' -> 'count'"),
			Entry("a function that returns into the channel that it reads",
				program(clampReturnFunc, `clamp(cmd_ch) -> cmd_ch`),
				9, "'cmd_ch' -> 'cmd_ch'"),
			Entry("an entry of a routing table",
				program(
					`cmd_ch > 100 -> select() -> {`,
					`    true: 100 -> cmd_ch`,
					`}`,
				),
				1, "'cmd_ch' -> 'cmd_ch'"),
			Entry("one entry of a routing table with two entries",
				program(
					`func split() {v f32} (low f32, high f32) {`,
					`    low = v`,
					`    high = v`,
					`}`,
					`a -> split() -> {`,
					`    low: 1.0 -> b,`,
					`    high: 1.0 -> a`,
					`}`,
				),
				5, "'a' -> 'a'"),
			Entry("an anonymous stage of a routing table",
				program(
					`func demux(threshold f32) {value f32} (high f32, low f32) {`,
					`    if value > threshold {`,
					`        high = value`,
					`    } else {`,
					`        low = value`,
					`    }`,
					`}`,
					`func increment(ch chan f32) {`,
					`    ch = ch + 1`,
					`}`,
					`cmd_ch -> demux(threshold=100.0) -> {`,
					`    high: stage { increment(ch=count) }`,
					`}`,
				),
				12, "'count' -> 'count'"),
			Entry("a channel alias as the trigger",
				program(`vlv := cmd_ch`, `vlv + 1 -> cmd_ch`),
				2, "'cmd_ch' -> 'cmd_ch'"),
			Entry("a channel alias as the target",
				program(`vlv := cmd_ch`, `cmd_ch + 1 -> vlv`),
				2, "'cmd_ch' -> 'cmd_ch'"),
			Entry("an alias that the code can point at the trigger",
				program(
					`sequence main() {`,
					`    dst := b`,
					`    stage s {`,
					`        a + 1 -> dst`,
					`    }`,
					`    dst = a`,
					`}`,
					`true => main()`,
				),
				4, "'a' -> 'a'"),
			Entry("a stage of a sequence",
				inStage(`a + 1 -> a`),
				3, "'a' -> 'a'"),
		)
	})

	Describe("Flows that always run together", func() {
		DescribeTable(
			"Should report flows in one chain of scopes that trigger each other",
			expectLoop,
			Entry("two flows at the top level",
				program(`a -> b`, `b -> a`),
				1, "'a' -> 'b' -> 'a'"),
			Entry("three flows at the top level",
				program(`a -> b`, `b -> c`, `c -> a`),
				1, "'a' -> 'b' -> 'c' -> 'a'"),
			Entry("two flows in one stage",
				inStage(`a -> b`, `b -> a`),
				3, "'a' -> 'b' -> 'a'"),
			Entry("a top-level flow and a flow in a stage",
				program(`a -> b`, inStage(`b -> a`)),
				4, "'b' -> 'a' -> 'b'"),
			Entry(
				"a top-level flow and a top-level stage",
				program(
					`a -> b`,
					`stage hold() {`,
					`    b -> a`,
					`}`,
					`true => hold()`,
				),
				3,
				"'b' -> 'a' -> 'b'",
			),
		)

		It("Should report a top-level loop one time when stages hold flows of its "+
			"channels", func(ctx SpecContext) {
			diag := analyze(ctx, program(
				`a -> b`,
				`b -> a`,
				`sequence main() {`,
				`    stage s1 {`,
				`        b -> c`,
				`    }`,
				`    stage s2 {`,
				`        c -> b`,
				`    }`,
				`}`,
				`true => main()`,
			))
			Expect(diag.Errors()).To(HaveLen(1), diag.String())
			Expect(diag.Errors()[0].Message).To(Equal(message("'a' -> 'b' -> 'a'")))
			Expect(diag.Errors()[0].Range.Start.Line).To(BeEquivalentTo(0))
		})

		It("Should report the loop of each stage that closes one with the top level",
			func(ctx SpecContext) {
				diag := analyze(ctx, program(
					`a -> b`,
					`sequence main() {`,
					`    stage s1 {`,
					`        b -> a`,
					`    }`,
					`    stage s2 {`,
					`        b -> a`,
					`    }`,
					`}`,
					`true => main()`,
				))
				Expect(diag.Errors()).To(HaveLen(2), diag.String())
				Expect(diag.Errors()[0].Range.Start.Line).To(BeEquivalentTo(3))
				Expect(diag.Errors()[1].Range.Start.Line).To(BeEquivalentTo(6))
			})

		It("Should report each loop of a program", func(ctx SpecContext) {
			diag := analyze(ctx, program(`a -> b`, `b -> a`, `c + 1 -> c`))
			Expect(diag).To(HaveLen(2), diag.String())
			Expect(diag[0].Message).To(Equal(message("'a' -> 'b' -> 'a'")))
			Expect(diag[1].Message).To(Equal(message("'c' -> 'c'")))
			Expect(diag[1].Range.Start.Line).To(BeEquivalentTo(2))
		})

		It("Should give the position of the flow that writes", func(ctx SpecContext) {
			diag := analyze(ctx, program(`a -> b`, inStage(`b -> a`)))
			Expect(diag).To(HaveLen(1), diag.String())
			Expect(diag[0].Range.Start.Line).To(BeEquivalentTo(3))
			Expect(diag[0].Range.Start.Character).To(BeEquivalentTo(8))
			Expect(diag[0].Range.End.Line).To(BeEquivalentTo(3))
			Expect(diag[0].Range.End.Character).To(BeEquivalentTo(14))
		})
	})

	Describe("Variables", func() {
		DescribeTable("Should follow a variable that triggers the flow that reads it",
			expectLoop,
			Entry("a read-only variable at the top level",
				program(`x := a + 1`, `x -> a`),
				2, "'a' -> 'a'"),
			Entry("a read-only variable in an expression",
				program(`x := a + 1`, `x * 2 -> a`),
				2, "'a' -> 'a'"),
			Entry("a read-only variable through a function",
				program(doubleFunc, `x := a + 1`, `x -> double() -> a`),
				5, "'a' -> 'a'"),
			Entry("a read-only variable in a stage",
				inStage(`x := a + 1`, `x -> a`),
				4, "'a' -> 'a'"),
			Entry("a read-only variable of the sequence that a stage reads",
				program(
					`sequence main() {`,
					`    x := a + 1`,
					`    stage s {`,
					`        x -> a`,
					`    }`,
					`}`,
					`true => main()`,
				),
				4, "'a' -> 'a'"),
			Entry("a read-only variable that a stage points at the target",
				program(
					`sequence main() {`,
					`    x := b + 1`,
					`    stage s {`,
					`        x = a + 1`,
					`        x -> a`,
					`    }`,
					`}`,
					`true => main()`,
				),
				5, "'a' -> 'a'"),
			Entry("a variable that a flow writes and a flow reads",
				inStage(`v f32 := 0.0`, `a -> v`, `v -> a`),
				5, "'a' -> 'a'"),
			Entry("a variable that a flow writes and an expression reads",
				inStage(`v f32 := 0.0`, `a -> v`, `v + 1 -> a`),
				5, "'a' -> 'a'"),
			Entry(
				"a variable that a flow writes and a function reads",
				program(
					doubleFunc,
					inStage(`v f32 := 0.0`, `a -> v`, `v -> double() -> a`),
				),
				8,
				"'a' -> 'a'",
			),
			Entry("a stateful variable that a flow writes and a flow reads",
				inStage(`v f32 $= 0.0`, `a -> v`, `v -> a`),
				5, "'a' -> 'a'"),
			Entry("a stateful variable that a flow writes and an expression reads",
				inStage(`v f32 $= 0.0`, `a -> v`, `v + 1 -> a`),
				5, "'a' -> 'a'"),
			Entry("a chain of two variables",
				inStage(`v f32 := 0.0`, `w f32 := 0.0`, `a -> v`, `v -> w`, `w -> a`),
				7, "'a' -> 'a'"),
			Entry(
				"a chain of two variables with an expression",
				inStage(
					`v f32 := 0.0`,
					`w f32 := 0.0`,
					`a -> v`,
					`v -> w`,
					`w + 1 -> a`,
				),
				7,
				"'a' -> 'a'",
			),
			Entry("a variable of the sequence that one stage writes and reads",
				program(
					`sequence main() {`,
					`    v f32 := 0.0`,
					`    stage s {`,
					`        a -> v`,
					`        v -> a`,
					`    }`,
					`}`,
					`true => main()`,
				),
				5, "'a' -> 'a'"),
			Entry("a stateful variable of the sequence that one stage writes and reads",
				program(
					`sequence main() {`,
					`    v f32 $= 0.0`,
					`    stage s {`,
					`        a -> v`,
					`        v + 1 -> a`,
					`    }`,
					`}`,
					`true => main()`,
				),
				5, "'a' -> 'a'"),
			Entry("a variable between two channels that trigger each other",
				inStage(`v f32 := 0.0`, `a -> v`, `v -> b`, `b -> a`),
				5, "'a' -> 'b' -> 'a'"),
		)

		DescribeTable("Should not follow a variable that does not trigger its reader",
			expectNone,
			Entry("an expression with a different trigger reads the variable",
				inStage(`v f32 := 0.0`, `a -> v`, `tick -> v + 1 -> a`)),
			Entry(
				"a function input with a different trigger reads the variable",
				program(
					addFunc,
					inStage(`v f32 := 0.0`, `a -> v`, `tick -> add(k=v) -> a`),
				),
			),
			Entry("a stateful variable in an expression with a different trigger",
				inStage(`v f32 $= 0.0`, `a -> v`, `tick -> v + 1 -> a`)),
			Entry(
				"an input of a call with no trigger reads the variable",
				program(
					addHeadFunc,
					inStage(`v f32 := 0.0`, `a -> v`, `add_head(k=v) -> a`),
				),
			),
		)

		DescribeTable(
			"Should not report a variable with no channel loop",
			expectNone,
			Entry("a flow reads and writes one variable",
				inStage(`n f32 $= 0.0`, `n + 1 -> n`)),
			Entry("a flow reads and writes one variable, and a flow sends it",
				inStage(`n f32 $= 0.0`, `n + 1 -> n`, `n -> out`)),
			Entry(
				"a flow writes a variable, and a flow sends it to a different channel",
				inStage(`v f32 := 0.0`, `a -> v`, `v -> out`),
			),
			Entry("a channel adds to a variable, and a flow sends it",
				inStage(`n f32 $= 0.0`, `a + n -> n`, `n -> out`)),
			Entry("a read-only variable goes to a different channel",
				program(`x := a + 1`, `x -> b`)),
			Entry("a constant variable goes to a channel that a flow reads",
				inStage(`k f32 := 5.0`, `k -> a`, `a -> b`)),
			Entry(
				"two variables carry a channel to a different channel",
				inStage(
					`v f32 := 0.0`,
					`w f32 := 0.0`,
					`a -> v`,
					`v -> w`,
					`w -> out`,
				),
			),
		)
	})

	Describe("Steps of a sequence", func() {
		DescribeTable("Should give no diagnostic for a step that ends when it writes",
			expectNone,
			Entry("a step that writes the channel that triggers it",
				program(`sequence main() {`, `    a + 1 -> a`, `}`, `true => main()`)),
			Entry(
				"a step that writes the channel that triggers it on a true value",
				program(
					`sequence main() {`,
					`    not cmd => cmd`,
					`}`,
					`true => main()`,
				),
			),
			Entry(
				"a step that calls a function with no output",
				program(
					bumpFunc,
					`sequence main() {`,
					`    bump()`,
					`}`,
					`true => main()`,
				),
			),
			Entry("a step that gives its trigger channel to a function with no output",
				program(
					clampEachFunc,
					`sequence main() {`,
					`    cmd_ch -> clamp(cmd_ch)`,
					`}`,
					`true => main()`,
				)),
			Entry(
				"a top-level flow and a step",
				program(
					`a -> b`,
					`sequence main() {`,
					`    b -> a`,
					`}`,
					`true => main()`,
				),
			),
			Entry(
				"two steps of one sequence",
				program(
					`sequence main() {`,
					`    a -> b`,
					`    b -> a`,
					`}`,
					`true => main()`,
				),
			),
			Entry("a stage and a step of one sequence",
				program(
					`sequence main() {`,
					`    stage s {`,
					`        a -> b`,
					`        a > 100 => next`,
					`    }`,
					`    b -> a`,
					`}`,
					`true => main()`,
				)),
			Entry("a stage and a sequence inside it",
				program(
					`sequence main() {`,
					`    stage s {`,
					`        a -> b`,
					`        sequence {`,
					`            b -> a`,
					`        }`,
					`    }`,
					`}`,
					`true => main()`,
				)),
			Entry("the top level, a stage, and a sequence inside it",
				program(
					`a -> b`,
					`sequence main() {`,
					`    stage s {`,
					`        b -> c`,
					`        sequence {`,
					`            c -> a`,
					`        }`,
					`    }`,
					`}`,
					`true => main()`,
				)),
			Entry("a top-level flow and a sequence that is a step",
				program(
					`a -> b`,
					`sequence main() {`,
					`    sequence inner {`,
					`        b -> a`,
					`    }`,
					`    1 -> out`,
					`}`,
					`true => main()`,
				)),
			Entry("a step in one sequence and a stage in a second sequence",
				program(
					`sequence one() {`,
					`    b -> a`,
					`}`,
					`sequence two() {`,
					`    stage s {`,
					`        a -> b`,
					`    }`,
					`}`,
					`true => one()`,
					`true => two()`,
				)),
			Entry("a step that writes a variable that a later stage reads",
				program(
					`sequence main() {`,
					`    v f32 := 0.0`,
					`    a -> v`,
					`    stage s {`,
					`        v -> a`,
					`    }`,
					`}`,
					`true => main()`,
				)),
		)

		DescribeTable("Should report a loop that no transition stops",
			expectLoop,
			Entry("a step that waits for a true output of its function",
				program(
					`func bump_more() f32 {`,
					`    count = count + 1`,
					`    return 0.0`,
					`}`,
					`sequence main() {`,
					`    bump_more()`,
					`}`,
					`true => main()`,
				),
				6, "'count' -> 'count'"),
			Entry("a stage that reads and writes a variable that ends an earlier stage",
				program(
					`sequence main() {`,
					`    v f32 $= 0.0`,
					`    stage s {`,
					`        b -> v`,
					`        v > 0 => next`,
					`    }`,
					`    stage t {`,
					`        a -> v`,
					`        v -> a`,
					`    }`,
					`}`,
					`true => main()`,
				),
				9, "'a' -> 'a'"),
		)
	})

	Describe("No loop", func() {
		DescribeTable("Should give no diagnostic", expectNone,
			Entry("a flow reads the channel that a different flow writes",
				program(`1 -> first`, `first -> second`)),
			Entry("a chain of three channels",
				program(`a -> b`, `b -> c`)),
			Entry("two flows write one channel",
				program(`a -> c`, `b -> c`)),
			Entry("two flows read one channel",
				program(`a -> b`, `a -> c`)),
			Entry(
				"a timer runs a function that reads and writes one channel",
				program(
					`import time`,
					``,
					bumpFunc,
					`time.interval(period=1s) -> bump()`,
				),
			),
			Entry("a channel runs a function that reads and writes a different channel",
				program(bumpFunc, `tick -> bump()`)),
			Entry("a channel runs a function that writes its channel input",
				program(clampEachFunc, `tick -> clamp(cmd_ch)`)),
			Entry("a channel changes the authority of the task on that channel",
				program(
					`import control`,
					``,
					`valve_cmd -> control.set_authority(value=200, channel=valve_cmd)`,
				)),
			Entry("a function body reads one channel and writes a different one",
				program(
					`func regulate() {p f32} {`,
					`    if p > count {`,
					`        b = 0`,
					`    }`,
					`}`,
					`a -> regulate()`,
				)),
			Entry("an expression after a trigger reads the target",
				program(`tick -> a + 1 -> a`)),
			Entry("a stage writes a channel at its start, and a flow reads it",
				inStage(`1 -> a`, `a -> b`)),
			Entry("a transition starts a sequence that writes its condition channel",
				program(`sequence main() {`, `    0 -> a`, `}`, `a > 10 => main()`)),
			Entry("a routing table writes two channels that no flow reads",
				program(
					`func split() {v f32} (low f32, high f32) {`,
					`    low = v`,
					`    high = v`,
					`}`,
					`a -> split() -> {`,
					`    low: 1.0 -> b,`,
					`    high: 1.0 -> c`,
					`}`,
				)),
			Entry("an alias reads one channel and a flow writes a different one",
				program(`vlv := cmd_ch`, `vlv + 1 -> out`)),
		)
	})

	Describe("Flows that can run at different times", func() {
		DescribeTable(
			"Should warn about flows in different scopes that trigger each other",
			expectWarning,
			Entry("two stages of one sequence",
				program(
					`sequence main() {`,
					`    stage s1 {`,
					`        a -> b`,
					`    }`,
					`    stage s2 {`,
					`        b -> a`,
					`    }`,
					`}`,
					`true => main()`,
				),
				3, "'a' -> 'b' -> 'a'"),
			Entry("three stages of one sequence",
				program(
					`sequence main() {`,
					`    stage s1 {`,
					`        a -> b`,
					`    }`,
					`    stage s2 {`,
					`        b -> c`,
					`    }`,
					`    stage s3 {`,
					`        c -> a`,
					`    }`,
					`}`,
					`true => main()`,
				),
				3, "'a' -> 'b' -> 'c' -> 'a'"),
			Entry("two sequences",
				program(
					`sequence one() {`,
					`    stage s {`,
					`        a -> b`,
					`    }`,
					`}`,
					`sequence two() {`,
					`    stage s {`,
					`        b -> a`,
					`    }`,
					`}`,
					`true => one()`,
					`true => two()`,
				),
				3, "'a' -> 'b' -> 'a'"),
			Entry("two top-level stages",
				program(
					`stage s1() {`,
					`    a -> b`,
					`}`,
					`stage s2() {`,
					`    b -> a`,
					`}`,
					`true => s1()`,
					`true => s2()`,
				),
				2, "'a' -> 'b' -> 'a'"),
			Entry("a variable that one stage writes and a second stage reads",
				program(
					`sequence main() {`,
					`    v f32 := 0.0`,
					`    stage s1 {`,
					`        a -> v`,
					`    }`,
					`    stage s2 {`,
					`        v -> a`,
					`    }`,
					`}`,
					`true => main()`,
				),
				7, "'a' -> 'a'"),
			Entry("a stateful variable that one stage writes and a second stage reads",
				program(
					`sequence main() {`,
					`    v f32 $= 0.0`,
					`    stage s1 {`,
					`        a -> v`,
					`    }`,
					`    stage s2 {`,
					`        v + 1 -> a`,
					`    }`,
					`}`,
					`true => main()`,
				),
				7, "'a' -> 'a'"),
			Entry("a read-only variable of the sequence between two stages",
				program(
					`sequence main() {`,
					`    x := a + 1`,
					`    stage s1 {`,
					`        b -> a`,
					`    }`,
					`    stage s2 {`,
					`        x -> b`,
					`    }`,
					`}`,
					`true => main()`,
				),
				4, "'b' -> 'a' -> 'b'"),
		)

		It(
			"Should give one error and one warning when a group holds both kinds of loop",
			func(ctx SpecContext) {
				diag := analyze(ctx, program(
					`a -> b`,
					`b -> a`,
					`sequence main() {`,
					`    stage s1 {`,
					`        b -> c`,
					`    }`,
					`    stage s2 {`,
					`        c -> b`,
					`    }`,
					`}`,
					`true => main()`,
				))
				Expect(diag).To(HaveLen(2), diag.String())
				Expect(diag[0].Code).To(Equal(codes.FlowLoop.Code))
				Expect(diag[0].Message).To(Equal(message("'a' -> 'b' -> 'a'")))
				Expect(diag[0].Range.Start.Line).To(BeEquivalentTo(0))
				Expect(diag[1].Code).To(Equal(codes.PossibleFlowLoop.Code))
				Expect(diag[1].Message).To(Equal(warning("'b' -> 'c' -> 'b'")))
				Expect(diag[1].Range.Start.Line).To(BeEquivalentTo(4))
			},
		)

		It("Should give one warning for a group of channels", func(ctx SpecContext) {
			diag := analyze(ctx, program(
				`sequence main() {`,
				`    stage s1 {`,
				`        a -> b`,
				`    }`,
				`    stage s2 {`,
				`        b -> a`,
				`    }`,
				`    stage s3 {`,
				`        b -> a`,
				`    }`,
				`}`,
				`true => main()`,
			))
			Expect(diag).To(HaveLen(1), diag.String())
			Expect(diag[0].Code).To(Equal(codes.PossibleFlowLoop.Code))
		})

		It("Should give no warning when each stage closes its loop with the top level",
			func(ctx SpecContext) {
				diag := analyze(ctx, program(
					`a -> b`,
					`sequence main() {`,
					`    stage s1 {`,
					`        b -> a`,
					`    }`,
					`    stage s2 {`,
					`        b -> a`,
					`    }`,
					`}`,
					`true => main()`,
				))
				Expect(diag).To(HaveLen(2), diag.String())
				Expect(diag[0].Code).To(Equal(codes.FlowLoop.Code))
				Expect(diag[1].Code).To(Equal(codes.FlowLoop.Code))
			})

		It("Should warn about a stage of the program and a stage of a module",
			func(ctx SpecContext) {
				modules["m"] = program(`export stage s() {`, `    b -> a`, `}`)
				expectWarning(
					ctx,
					program(
						`import m`,
						``,
						`stage local() {`,
						`    a -> b`,
						`}`,
						`true => local()`,
						`true => m.s()`,
					),
					4, "'a' -> 'b' -> 'a'",
				)
			})

		It("Should warn about the stages of a module that is analyzed alone",
			func(ctx SpecContext) {
				parsed := MustSucceed(text.Parse(text.Text{Raw: program(
					`export stage s1() {`,
					`    a -> b`,
					`}`,
					`export stage s2() {`,
					`    b -> a`,
					`}`,
				)}))
				_, diag := text.AnalyzeModule(ctx, parsed, newRoot())
				Expect(*diag).To(HaveLen(1), diag.String())
				Expect((*diag)[0].Code).To(Equal(codes.PossibleFlowLoop.Code))
				Expect((*diag)[0].Range.Start.Line).To(BeEquivalentTo(1))
			})

		It("Should leave the warning of a module to the module", func(ctx SpecContext) {
			modules["m"] = program(
				`export stage s1() {`,
				`    a -> b`,
				`}`,
				`export stage s2() {`,
				`    b -> a`,
				`}`,
			)
			expectNone(ctx, program(`import m`, ``, `true => m.s1()`, `true => m.s2()`))
		})
	})

	Describe("Channel parameters", func() {
		DescribeTable("Should name the channel that a channel parameter is bound to",
			expectLoop,
			Entry("a flow in a stage",
				program(
					`stage relay(src chan f32, dst chan f32) {`,
					`    src -> dst`,
					`}`,
					`stage main() {`,
					`    relay(a, a)`,
					`}`,
					`true => main()`,
				),
				2, "'a' -> 'a'"),
			Entry("a function call in a stage",
				program(
					clampFunc,
					`stage guard(c chan f32) {`,
					`    c -> clamp(c)`,
					`}`,
					`stage main() {`,
					`    guard(cmd_ch)`,
					`}`,
					`true => main()`,
				),
				9, "'cmd_ch' -> 'cmd_ch'"),
			Entry("a parameter that a stage gives to a second stage",
				program(
					`stage relay(src chan f32, dst chan f32) {`,
					`    src -> dst`,
					`}`,
					`stage outer(c chan f32) {`,
					`    relay(c, c)`,
					`}`,
					`stage main() {`,
					`    outer(a)`,
					`}`,
					`true => main()`,
				),
				2, "'a' -> 'a'"),
			Entry("a call after a trigger in a stage",
				program(
					`stage relay(src chan f32, dst chan f32) {`,
					`    src -> dst`,
					`}`,
					`stage main() {`,
					`    tick > 0 => relay(a, a)`,
					`}`,
					`true => main()`,
				),
				2, "'a' -> 'a'"),
		)
	})

	Describe("Copies of a stage or sequence", func() {
		DescribeTable("Should give the line that makes the copy of a body with a loop",
			func(ctx SpecContext, source string, notes ...string) {
				diag := analyze(ctx, source)
				Expect(diag).To(HaveLen(1), diag.String())
				messages := make([]string, 0, len(diag[0].Notes))
				for _, note := range diag[0].Notes {
					messages = append(messages, note.Message)
				}
				Expect(messages).To(Equal(notes))
			},
			Entry("a copy in place",
				program(
					`stage relay(src chan f32, dst chan f32) {`,
					`    src -> dst`,
					`}`,
					`stage main() {`,
					`    relay(a, a)`,
					`}`,
					`true => main()`,
				),
				"in the copy of 'relay' from line 5"),
			Entry("the copy of a body of a variable",
				program(
					`stage relay(src chan f32, dst chan f32) {`,
					`    src -> dst`,
					`}`,
					`r := relay(a, a)`,
					`tick > 0 => r`,
				),
				"in the copy of 'relay' from line 4"),
			Entry("a line at the top level",
				program(`stage s() {`, `    a + 1 -> a`, `}`, `true => s()`),
				"in the copy of 's' from line 4"),
			Entry("a copy in a copy, with the nearest line",
				program(
					`stage relay(src chan f32, dst chan f32) {`,
					`    src -> dst`,
					`}`,
					`stage outer(c chan f32) {`,
					`    relay(c, c)`,
					`}`,
					`stage main() {`,
					`    outer(a)`,
					`}`,
					`true => main()`,
				),
				"in the copy of 'relay' from line 5"),
			Entry("no line for a body that no line starts",
				program(`stage s() {`, `    a + 1 -> a`, `}`)),
			Entry("no line for a flow at the top level", `a + 1 -> a`),
		)
	})

	Describe("Bodies that no line starts", func() {
		twoBodies := program(
			`export stage relay(src chan f32, dst chan f32) {`,
			`    src -> dst`,
			`}`,
			`export stage mirror(dst chan f32, src chan f32) {`,
			`    src -> dst`,
			`}`,
		)

		It("Should keep the channel parameters of two bodies apart",
			func(ctx SpecContext) {
				expectNone(ctx, strings.ReplaceAll(twoBodies, "export ", ""))
			})

		It("Should keep the channel parameters of two bodies of a module apart",
			func(ctx SpecContext) {
				parsed := MustSucceed(text.Parse(text.Text{Raw: twoBodies}))
				_, diag := text.AnalyzeModule(ctx, parsed, newRoot())
				Expect(diag).To(HaveNoDiagnostics())
			})

		It("Should report a loop through one channel parameter",
			func(ctx SpecContext) {
				expectLoop(
					ctx,
					program(`stage bump(c chan f32) {`, `    c + 1 -> c`, `}`),
					2, "'c' -> 'c'",
				)
			})
	})

	Describe("Modules", func() {
		It("Should report a module function that writes the channel that triggers it",
			func(ctx SpecContext) {
				modules["m"] = program(
					`export func pass(v chan f32) {`,
					`    v = v + 1`,
					`}`,
				)
				expectLoop(
					ctx,
					program(`import m`, ``, `a -> m.pass(a)`),
					3,
					"'a' -> 'a'",
				)
			})

		It(
			"Should give no diagnostic when a module function writes a different channel",
			func(ctx SpecContext) {
				modules["m"] = program(
					`export func pass(v chan f32) {`,
					`    v = v + 1`,
					`}`,
				)
				expectNone(ctx, program(`import m`, ``, `a -> m.pass(b)`))
			},
		)

		It("Should follow a read-only variable of a module", func(ctx SpecContext) {
			modules["m"] = `export doubled := a * 2`
			expectLoop(ctx, program(`import m`, ``, `m.doubled -> a`), 3, "'a' -> 'a'")
		})

		It("Should report a top-level flow and a stage of a module at the flow",
			func(ctx SpecContext) {
				modules["m"] = program(`export stage s() {`, `    b -> a`, `}`)
				expectLoop(
					ctx,
					program(`import m`, ``, `a -> b`, `true => m.s()`),
					3, "'a' -> 'b' -> 'a'",
				)
			})

		Describe("A stage of a module with channel parameters", func() {
			BeforeEach(func() {
				modules["m"] = program(
					`export stage relay(src chan f32, dst chan f32) {`,
					`    src -> dst`,
					`}`,
				)
			})

			DescribeTable("Should report a loop that the arguments make, at the call",
				expectLoop,
				Entry("a copy in place with one channel for both parameters",
					program(
						`import m`,
						``,
						`stage main() {`,
						`    m.relay(a, a)`,
						`}`,
						`true => main()`,
					),
					4, "'a' -> 'a'"),
				Entry("a line at the top level with one channel for both parameters",
					program(`import m`, ``, `tick > 0 => m.relay(a, a)`),
					3, "'a' -> 'a'"),
				Entry("a copy in place and a flow of the program",
					program(
						`import m`,
						``,
						`stage main() {`,
						`    m.relay(a, b)`,
						`    b -> a`,
						`}`,
						`true => main()`,
					),
					4, "'a' -> 'b' -> 'a'"),
			)

			DescribeTable("Should warn about two copies that cross their channels",
				expectWarning,
				Entry("copies of a stage of a module",
					program(
						`import m`,
						``,
						`stage main() {`,
						`    m.relay(a, b)`,
						`    m.relay(b, a)`,
						`}`,
						`true => main()`,
					),
					4, "'a' -> 'b' -> 'a'"),
				Entry("copies of a stage of the program",
					program(
						`stage relay(src chan f32, dst chan f32) {`,
						`    src -> dst`,
						`}`,
						`stage main() {`,
						`    relay(a, b)`,
						`    relay(b, a)`,
						`}`,
						`true => main()`,
					),
					2, "'a' -> 'b' -> 'a'"),
			)

			It("Should give no diagnostic when the arguments make no loop",
				func(ctx SpecContext) {
					expectNone(ctx, program(
						`import m`,
						``,
						`stage main() {`,
						`    m.relay(a, b)`,
						`}`,
						`true => main()`,
					))
				})
		})

		It("Should fail the import of a module that has a loop", func(ctx SpecContext) {
			modules["m"] = program(`export stage s() {`, `    a + 1 -> a`, `}`)
			diag := analyze(ctx, program(`import m`, ``, `true => m.s`))
			Expect(diag).To(HaveLen(1), diag.String())
			Expect(diag[0].Code).To(Equal(codes.ImportFailed.Code))
			Expect(diag[0].Message).To(ContainSubstring(
				`module "m" does not compile: 2:4 ` + message("'a' -> 'a'"),
			))
		})

		It("Should fail the import of a module whose stage loops through a module it "+
			"imports", func(ctx SpecContext) {
			modules["m"] = `export doubled := a * 2`
			modules["n"] = program(
				`import m`,
				``,
				`export stage s() {`,
				`    m.doubled -> a`,
				`}`,
			)
			diag := analyze(ctx, program(`import n`, ``, `true => n.s()`))
			Expect(diag).To(HaveLen(1), diag.String())
			Expect(diag[0].Code).To(Equal(codes.ImportFailed.Code))
			Expect(diag[0].Message).To(ContainSubstring(
				`module "n" does not compile: 4:4 ` + message("'a' -> 'a'"),
			))
		})

		It("Should report the loop of a module that is analyzed alone",
			func(ctx SpecContext) {
				parsed := MustSucceed(text.Parse(text.Text{Raw: program(
					`export stage s() {`,
					`    a + 1 -> a`,
					`}`,
				)}))
				_, diag := text.AnalyzeModule(ctx, parsed, newRoot())
				Expect(*diag).To(HaveLen(1), diag.String())
				Expect((*diag)[0].Code).To(Equal(codes.FlowLoop.Code))
				Expect((*diag)[0].Range.Start.Line).To(BeEquivalentTo(1))
			})
	})
})
