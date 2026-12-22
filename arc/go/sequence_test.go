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
	"maps"
	"slices"
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// Behavioral coverage for sequence/stage execution. Each test compiles a
// minimal Arc program through the full text → IR → runtime pipeline and
// asserts observable behavior via channel writes.
var _ = Describe("Sequence", func() {
	// lastU8 returns the final u8 value written to a channel in a flushed
	// frame. Fails if the channel was not written.
	lastU8 := func(fr telem.Frame[uint32], key uint32) uint8 {
		GinkgoHelper()
		ch := fr.Get(key)
		Expect(ch.Series).ToNot(BeEmpty(), "channel %d not written", key)
		s := ch.Series[len(ch.Series)-1]
		vals := s.Unmarshal[uint8]()
		Expect(vals).ToNot(BeEmpty())
		return vals[len(vals)-1]
	}

	// lastF32 returns the final f32 value written to a channel.
	lastF32 := func(fr telem.Frame[uint32], key uint32) float32 {
		GinkgoHelper()
		ch := fr.Get(key)
		Expect(ch.Series).ToNot(BeEmpty(), "channel %d not written", key)
		s := ch.Series[len(ch.Series)-1]
		vals := s.Unmarshal[float32]()
		Expect(vals).ToNot(BeEmpty())
		return vals[len(vals)-1]
	}

	// lastString returns the final string value written to a channel.
	lastString := func(fr telem.Frame[uint32], key uint32) string {
		GinkgoHelper()
		ch := fr.Get(key)
		Expect(ch.Series).ToNot(BeEmpty(), "channel %d not written", key)
		s := ch.Series[len(ch.Series)-1]
		vals := s.Unmarshal[string]()
		Expect(vals).ToNot(BeEmpty())
		return vals[len(vals)-1]
	}

	// lastBool returns the final bool value written to a channel.
	lastBool := func(fr telem.Frame[uint32], key uint32) bool {
		GinkgoHelper()
		ch := fr.Get(key)
		Expect(ch.Series).ToNot(BeEmpty(), "channel %d not written", key)
		s := ch.Series[len(ch.Series)-1]
		vals := s.Unmarshal[bool]()
		Expect(vals).ToNot(BeEmpty())
		return vals[len(vals)-1]
	}

	// countOf returns how many samples on a channel equal want.
	countOf := func(fr telem.Frame[uint32], key uint32, want string) int {
		n := 0
		for _, s := range fr.Get(key).Series {
			for _, v := range s.Unmarshal[string]() {
				if v == want {
					n++
				}
			}
		}
		return n
	}

	// drainStrings collects every string value flushed to a channel in order.
	drainStrings := func(fr telem.Frame[uint32], key uint32) []string {
		series := fr.Get(key).Series
		samples := make([][]string, len(series))
		for i, ser := range series {
			samples[i] = ser.Unmarshal[string]()
		}
		return slices.Concat(samples...)
	}

	// trigger ingests a u8=1 onto the given channel and ticks the scheduler
	// long enough for the on-channel-read → entry → step cascade to settle.
	trigger := func(h *runtimeHarness, ctx SpecContext, key uint32) {
		h.Ingest(key, telem.NewSeriesV[uint8](1))
		for range 5 {
			h.Tick(ctx, telem.Millisecond)
			h.channelState.ClearReads()
		}
	}

	// triggerBool is trigger for a bool channel: it ingests true instead of u8=1.
	triggerBool := func(h *runtimeHarness, ctx SpecContext, key uint32) {
		h.Ingest(key, telem.NewSeriesV(true))
		for range 5 {
			h.Tick(ctx, telem.Millisecond)
			h.channelState.ClearReads()
		}
	}

	// advance ticks the scheduler with the given elapsed time.
	advance := func(h *runtimeHarness, ctx SpecContext, elapsed telem.TimeSpan) {
		h.Tick(ctx, elapsed)
		h.channelState.ClearReads()
	}

	// steps maps every native function without outputs to a call that runs it.
	Describe("Native steps without outputs", func() {
		steps := map[string]string{
			"control.set_authority": "control.set_authority(value=200)",
		}
		names := slices.Sorted(maps.Keys(steps))

		It("Should list every native function without outputs", func() {
			var found []string
			var walk func([]*symbol.Symbol)
			walk = func(syms []*symbol.Symbol) {
				for _, s := range syms {
					if s.Kind == symbol.KindFunction && s.Deprecated == nil &&
						s.Exec&symbol.ExecFlow != 0 && len(s.Type.Outputs) == 0 {
						found = append(found, s.QualifiedName())
					}
					walk(s.Children())
				}
			}
			walk(stl.NewSymbols())
			Expect(found).To(
				ConsistOf(names),
				"add the function to steps and call MarkDone in its node",
			)
		})

		advancesPast := func(ctx SpecContext, call string) {
			resolver := channelSymbols(
				map[string]channelDef{"log": {types.String(), 101}},
			)
			module, _, _ := strings.Cut(call, ".")
			h := newRuntimeHarness(ctx, `
			import `+module+`

			sequence main() {
			    `+call+`
			    "after" -> log
			}
			true => main()`, resolver,
				channels.Digest{Key: 101, DataType: telem.StringT},
			)
			defer h.Close(ctx)

			for i := range 5 {
				advance(h, ctx, telem.TimeSpan(i+1)*telem.Millisecond)
			}
			out, _ := h.Flush()
			Expect(drainStrings(out, 101)).To(Equal([]string{"after"}))
		}
		args := append(make([]any, 0, 1+len(names)), advancesPast)
		for _, name := range names {
			args = append(args, Entry(name, steps[name]))
		}
		DescribeTable("Should advance past the step once its node runs", args...)
	})

	// A nested sequence is one step of its parent: when its last step
	// completes, the parent advances, or exits when that step was terminal. A
	// sequence declared inside a stage body freezes on completion instead.
	Describe("Nested sequence completion", func() {
		// settle ticks the scheduler enough times for boot activation and
		// multi-step cascades to fully propagate.
		settle := func(h *runtimeHarness, ctx SpecContext) {
			for i := range 5 {
				advance(h, ctx, telem.TimeSpan(i+1)*telem.Millisecond)
			}
		}

		DescribeTable(
			"Advances past a completed nested sequence to the following step",
			func(ctx SpecContext, header string) {
				resolver := channelSymbols(
					map[string]channelDef{"log": {types.String(), 101}},
				)
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    `+header+` {
				        "one" -> log
				    }
				    "two" -> log
				}
				1 => main()`, resolver,
					channels.Digest{Key: 101, DataType: telem.StringT},
				)
				defer h.Close(ctx)

				settle(h, ctx)
				out, _ := h.Flush()
				Expect(drainStrings(out, 101)).To(Equal([]string{"one", "two"}))
			},
			Entry("named", "sequence first"),
			Entry("anonymous", "sequence"),
		)

		It("Advances through consecutive nested sequences", func(ctx SpecContext) {
			resolver := channelSymbols(
				map[string]channelDef{"log": {types.String(), 101}},
			)
			h := newRuntimeHarness(ctx, `
			sequence main() {
			    sequence a {
			        "a" -> log
			    }
			    sequence b {
			        "b" -> log
			    }
			    "c" -> log
			}
			1 => main()`, resolver,
				channels.Digest{Key: 101, DataType: telem.StringT},
			)
			defer h.Close(ctx)

			settle(h, ctx)
			out, _ := h.Flush()
			Expect(drainStrings(out, 101)).To(Equal([]string{"a", "b", "c"}))
		})

		It(
			"Escalates completion through deeply nested sequences",
			func(ctx SpecContext) {
				resolver := channelSymbols(
					map[string]channelDef{"log": {types.String(), 101}},
				)
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    sequence mid {
				        sequence deep {
				            "deep" -> log
				        }
				    }
				    "after" -> log
				}
				1 => main()`, resolver,
					channels.Digest{Key: 101, DataType: telem.StringT},
				)
				defer h.Close(ctx)

				settle(h, ctx)
				out, _ := h.Flush()
				Expect(drainStrings(out, 101)).To(Equal([]string{"deep", "after"}))
			},
		)

		It(
			"Exits a gated parent whose last step is a nested sequence and re-triggers",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"log":       {types.String(), 101},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    sequence only {
				        "ran" -> log
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.StringT},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(countOf(out, 101, "ran")).To(Equal(1))

				trigger(h, ctx, 100)
				out, _ = h.Flush()
				Expect(countOf(out, 101, "ran")).To(Equal(1),
					"a completed parent must deactivate and accept a new trigger")
			},
		)

		It(
			"Advances past a nested sequence whose only step is an invocation",
			func(ctx SpecContext) {
				resolver := channelSymbols(
					map[string]channelDef{"log": {types.String(), 101}},
				)
				h := newRuntimeHarness(ctx, `import time
				sequence main() {
				    sequence pause {
				        time.wait(100ms)
				    }
				    "done" -> log
				}
				1 => main()`, resolver,
					channels.Digest{Key: 101, DataType: telem.StringT},
				)
				defer h.Close(ctx)

				advance(h, ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(out.Get(101).Series).To(BeEmpty(),
					"main must hold while the nested wait is pending")

				advance(h, ctx, 160*telem.Millisecond)
				advance(h, ctx, 165*telem.Millisecond)
				out, _ = h.Flush()
				Expect(drainStrings(out, 101)).To(Equal([]string{"done"}))
			},
		)

		It(
			"Keeps a sequence inside a stage from exiting the stage on completion",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"trigger": {types.U8(), 100},
					"log":     {types.String(), 101},
				})
				h := newRuntimeHarness(ctx, `import time
				sequence main() {
				    stage monitor {
				        sequence {
				            "ramp start" -> log
				            time.wait(100ms)
				            "ramp done" -> log
				        }
				        trigger == 1 => next
				    }
				    "after" -> log
				}
				1 => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.StringT},
				)
				defer h.Close(ctx)

				advance(h, ctx, telem.Millisecond)
				advance(h, ctx, 160*telem.Millisecond)
				advance(h, ctx, 200*telem.Millisecond)
				out, _ := h.Flush()
				Expect(drainStrings(out, 101)).To(
					Equal([]string{"ramp start", "ramp done"}),
					"inner completion must freeze, not exit the stage",
				)

				h.Ingest(100, telem.NewSeriesV[uint8](1))
				advance(h, ctx, 210*telem.Millisecond)
				advance(h, ctx, 220*telem.Millisecond)
				out, _ = h.Flush()
				Expect(drainStrings(out, 101)).To(Equal([]string{"after"}))
			},
		)

		It(
			"Advances past a completed anonymous sequence flow target",
			func(ctx SpecContext) {
				resolver := channelSymbols(
					map[string]channelDef{"log": {types.String(), 101}},
				)
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    "before" -> log
				    1 => sequence {
				        "s1" -> log
				        "s2" -> log
				    }
				    "final" -> log
				}
				1 => main()`, resolver,
					channels.Digest{Key: 101, DataType: telem.StringT},
				)
				defer h.Close(ctx)

				settle(h, ctx)
				out, _ := h.Flush()
				Expect(drainStrings(out, 101)).To(
					Equal([]string{"before", "s1", "s2", "final"}),
				)
			},
		)

		It(
			"Preserves stage transitions around nested and anonymous stages",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"trigger": {types.U8(), 100},
					"log":     {types.String(), 101},
				})
				h := newRuntimeHarness(ctx, `import time
				sequence main() {
				    stage pressurize {
				        "pressurize" -> log
				        trigger > 0 => next
				    }
				    stage hold {
				        "hold" -> log
				        time.wait(100ms) -> 50 > 40 => next
				    }
				    stage {
				        "anonymous" -> log
				        time.wait(100ms) => pressurize
				    }
				}
				1 => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.StringT},
				)
				defer h.Close(ctx)

				advance(h, ctx, telem.Millisecond)
				trigger(h, ctx, 100)
				advance(h, ctx, 160*telem.Millisecond)
				advance(h, ctx, 170*telem.Millisecond)
				advance(h, ctx, 320*telem.Millisecond)
				advance(h, ctx, 330*telem.Millisecond)
				out, _ := h.Flush()
				Expect(drainStrings(out, 101)).To(
					Equal([]string{"pressurize", "hold", "anonymous", "pressurize"}),
				)
			},
		)

		It(
			"Transitions on the first fire of an interval",
			func(ctx SpecContext) {
				resolver := channelSymbols(
					map[string]channelDef{"log": {types.String(), 101}},
				)
				h := newRuntimeHarness(ctx, `import time
				sequence main() {
				    stage a {
				        "a" -> log
				        time.interval(50ms) => next
				    }
				    stage b {
				        "b" -> log
				    }
				}
				1 => main()`, resolver,
					channels.Digest{Key: 101, DataType: telem.StringT},
				)
				defer h.Close(ctx)

				advance(h, ctx, telem.Millisecond)
				advance(h, ctx, 2*telem.Millisecond)
				advance(h, ctx, 3*telem.Millisecond)
				out, _ := h.Flush()
				Expect(drainStrings(out, 101)).To(Equal([]string{"a", "b"}))
			},
		)

		It(
			"Advances past a nested sequence whose terminal step is an assignment",
			func(ctx SpecContext) {
				resolver := channelSymbols(
					map[string]channelDef{"log": {types.String(), 101}},
				)
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    sequence bump {
				        x := 1
				        str(x) -> log
				        x = x + 1
				    }
				    "after" -> log
				}
				1 => main()`, resolver,
					channels.Digest{Key: 101, DataType: telem.StringT},
				)
				defer h.Close(ctx)

				settle(h, ctx)
				out, _ := h.Flush()
				Expect(drainStrings(out, 101)).To(Equal([]string{"1", "after"}))
			},
		)

		It(
			"Holds forever when a nested sequence ends in a transitionless stage",
			func(ctx SpecContext) {
				resolver := channelSymbols(
					map[string]channelDef{"log": {types.String(), 101}},
				)
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    sequence inner {
				        "held" -> log
				        stage hold {}
				    }
				    "after" -> log
				}
				1 => main()`, resolver,
					channels.Digest{Key: 101, DataType: telem.StringT},
				)
				defer h.Close(ctx)

				settle(h, ctx)
				out, _ := h.Flush()
				Expect(drainStrings(out, 101)).To(Equal([]string{"held"}),
					"a stage without transitions is a deliberate hold; main must not advance")
			},
		)

		It(
			"Keeps an anonymous sequence target inside a stage from exiting the stage",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"trigger": {types.U8(), 100},
					"log":     {types.String(), 101},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    stage m {
				        1 => sequence {
				            "body" -> log
				        }
				        trigger == 1 => next
				    }
				    "after" -> log
				}
				1 => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.StringT},
				)
				defer h.Close(ctx)

				settle(h, ctx)
				out, _ := h.Flush()
				Expect(drainStrings(out, 101)).To(Equal([]string{"body"}),
					"anonymous body completion must freeze, not exit the stage")

				h.Ingest(100, telem.NewSeriesV[uint8](1))
				advance(h, ctx, 10*telem.Millisecond)
				advance(h, ctx, 11*telem.Millisecond)
				out, _ = h.Flush()
				Expect(drainStrings(out, 101)).To(Equal([]string{"after"}))
			},
		)

		It(
			"Re-arms a wait inside a re-entered nested sequence",
			func(ctx SpecContext) {
				resolver := channelSymbols(
					map[string]channelDef{"log": {types.String(), 101}},
				)
				h := newRuntimeHarness(ctx, `import time
				sequence main() {
				    sequence s1 {
				        time.wait(100ms)
				        "tick" -> log
				    }
				    stage s2 {
				        time.wait(100ms) => s1
				    }
				}
				1 => main()`, resolver,
					channels.Digest{Key: 101, DataType: telem.StringT},
				)
				defer h.Close(ctx)

				// Two passes per boundary so each fire settles before the next.
				step := func(now telem.TimeSpan) {
					advance(h, ctx, now)
					advance(h, ctx, now)
				}
				step(0)
				step(100 * telem.Millisecond)
				step(200 * telem.Millisecond)
				step(300 * telem.Millisecond)
				out, _ := h.Flush()
				Expect(countOf(out, 101, "tick")).To(Equal(2),
					"a stale timer would fire immediately on re-entry and over-count")
			},
		)

		It(
			"Advances past a completed routing case body in a sequence step",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"trigger": {types.Bool(), 100},
					"log":     {types.String(), 101},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    trigger -> select() -> {
				        true: sequence {
				            "case" -> log
				        }
				    }
				    "after" -> log
				}
				1 => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.BooleanT},
					channels.Digest{Key: 101, DataType: telem.StringT},
				)
				defer h.Close(ctx)

				settle(h, ctx)
				triggerBool(h, ctx, 100)
				out, _ := h.Flush()
				Expect(drainStrings(out, 101)).To(Equal([]string{"case", "after"}))
			},
		)

		It(
			"Holds on a routing case body that is a stage without a transition",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"trigger": {types.Bool(), 100},
					"log":     {types.String(), 101},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    trigger -> select() -> {
				        true: stage {
				            "case" -> log
				        }
				    }
				    "after" -> log
				}
				1 => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.BooleanT},
					channels.Digest{Key: 101, DataType: telem.StringT},
				)
				defer h.Close(ctx)

				settle(h, ctx)
				triggerBool(h, ctx, 100)
				out, _ := h.Flush()
				Expect(drainStrings(out, 101)).To(Equal([]string{"case"}),
					"a stage case body has no completion; main must hold")
			},
		)

		It(
			"Moves the parent on when a named sequence in a nested sequence completes",
			func(ctx SpecContext) {
				resolver := channelSymbols(
					map[string]channelDef{"log": {types.String(), 101}},
				)
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    sequence ramp {
				        "ramp" -> log
				        abort()
				    }
				    stage hold {
				        "hold" -> log
				    }
				}
				sequence abort() {
				    "abort" -> log
				}
				1 => main()`, resolver,
					channels.Digest{Key: 101, DataType: telem.StringT},
				)
				defer h.Close(ctx)

				settle(h, ctx)
				out, _ := h.Flush()
				Expect(drainStrings(out, 101)).To(
					Equal([]string{"ramp", "abort", "hold"}),
					"abort is the last step of ramp, so ramp completes with it",
				)
			},
		)

		It(
			"Skips the steps after an explicit => in a nested sequence",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"trigger": {types.U8(), 100},
					"log":     {types.String(), 101},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    sequence inner {
				        "inner" -> log
				        trigger => skip
				        "unreachable" -> log
				    }
				    stage skip {
				        "skip" -> log
				    }
				}
				1 => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.StringT},
				)
				defer h.Close(ctx)

				settle(h, ctx)
				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(drainStrings(out, 101)).To(
					Equal([]string{"inner", "skip"}),
					"the write after the explicit => must never run",
				)
			},
		)
	})

	// `=> next` in the last stage of a sequence completes the sequence, the same way
	// a last flow step does.
	Describe("Completion through next in the last stage", func() {
		It(
			"Should exit a top-level sequence and start it again on a new trigger",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"log":       {types.String(), 101},
					"done_cmd":  {types.U8(), 102},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    stage only {
				        "ran" -> log
				        done_cmd == 1 => next
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.StringT},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(countOf(out, 101, "ran")).To(Equal(1))

				trigger(h, ctx, 100)
				out, _ = h.Flush()
				Expect(countOf(out, 101, "ran")).To(Equal(0),
					"a running sequence must not restart on a new trigger")

				trigger(h, ctx, 102)
				trigger(h, ctx, 100)
				out, _ = h.Flush()
				Expect(countOf(out, 101, "ran")).To(Equal(1),
					"a completed sequence must accept a new trigger")
			},
		)

		It(
			"Should advance the parent when the last stage of a nested sequence ends it",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"log":       {types.String(), 101},
					"done_cmd":  {types.U8(), 102},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    sequence inner {
				        stage only {
				            "inner" -> log
				            done_cmd == 1 => next
				        }
				    }
				    "after" -> log
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.StringT},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(drainStrings(out, 101)).To(Equal([]string{"inner"}))

				trigger(h, ctx, 102)
				out, _ = h.Flush()
				Expect(drainStrings(out, 101)).To(Equal([]string{"after"}))
			},
		)

		It(
			"Should keep a stage active when the sequence declared inside it ends",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"log":       {types.String(), 101},
					"done_cmd":  {types.U8(), 102},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    stage hold {
				        sequence inner {
				            stage only {
				                done_cmd == 1 => next
				            }
				        }
				    }
				    stage after {
				        "after" -> log
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.StringT},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				h.Flush()
				trigger(h, ctx, 102)
				out, _ := h.Flush()
				Expect(countOf(out, 101, "after")).To(Equal(0),
					"the stage must not advance when its inner sequence ends")
			},
		)

		It(
			"Should flush the writes of the last stage in the cycle it ends",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"src":       {types.F32(), 101},
					"dst":       {types.F32(), 102},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    stage only {
				        src -> dst
				        src > 5 => next
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Float32T},
					channels.Digest{Key: 102, DataType: telem.Float32T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				h.Flush()
				h.Ingest(101, telem.NewSeriesV[float32](10))
				advance(h, ctx, 10*telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastF32(out, 102)).To(Equal(float32(10)))

				h.Ingest(101, telem.NewSeriesV[float32](20))
				advance(h, ctx, 20*telem.Millisecond)
				out, _ = h.Flush()
				Expect(out.Get(102).Series).To(BeEmpty(),
					"the sequence must have ended in the cycle of the write")
			},
		)
	})

	// A reassignment takes effect when its stage runs, even reached out of source
	// order or after a skipped stage; guards against the old source-order chain.
	Describe("Reactive re-expression", func() {
		src := `
    sequence main() {
        rx f32 := rx_src + 1
        stage rx_entry {
            rx -> rx_out
            e_to_b >= 1 => rx_b
            e_to_c >= 1 => rx_c
        }
        stage rx_a {
            rx = rx_src + 10
            rx -> rx_out
            a_to_d >= 1 => rx_d
        }
        stage rx_b {
            rx = rx_src + 20
            rx -> rx_out
        }
        stage rx_c {
            rx = rx_src + 30
            rx -> rx_out
            c_to_a >= 1 => rx_a
        }
        stage rx_d {
            rx = rx_src + 40
            rx -> rx_out
        }
    }
    start_cmd => main()`
		newH := func(ctx SpecContext) *runtimeHarness {
			GinkgoHelper()
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 100},
				"rx_src":    {types.F32(), 101},
				"rx_out":    {types.F32(), 102},
				"e_to_c":    {types.U8(), 103},
				"e_to_b":    {types.U8(), 104},
				"c_to_a":    {types.U8(), 105},
				"a_to_d":    {types.U8(), 106},
			})
			return newRuntimeHarness(ctx, src, resolver,
				channels.Digest{Key: 100, DataType: telem.Uint8T},
				channels.Digest{Key: 101, DataType: telem.Float32T},
				channels.Digest{Key: 102, DataType: telem.Float32T},
				channels.Digest{Key: 103, DataType: telem.Uint8T},
				channels.Digest{Key: 104, DataType: telem.Uint8T},
				channels.Digest{Key: 105, DataType: telem.Uint8T},
				channels.Digest{Key: 106, DataType: telem.Uint8T},
			)
		}
		pushSrc := func(h *runtimeHarness, ctx SpecContext, v float32) {
			h.Ingest(101, telem.NewSeriesV(v))
			for range 5 {
				advance(h, ctx, telem.Millisecond)
			}
		}

		It(
			"jumps to a re-expression reached by skipping earlier stages",
			func(ctx SpecContext) {
				h := newH(ctx)
				defer h.Close(ctx)
				trigger(h, ctx, 100)
				trigger(h, ctx, 103) // entry => rx_c, skipping rx_a and rx_b
				pushSrc(h, ctx, 2)
				out, _ := h.Flush()
				Expect(lastF32(out, 102)).To(Equal(float32(32))) // rx_c: rx_src + 30
			},
		)

		It(
			"re-expresses to an earlier-source stage after a later one",
			func(ctx SpecContext) {
				h := newH(ctx)
				defer h.Close(ctx)
				trigger(h, ctx, 100)
				trigger(h, ctx, 103) // entry => rx_c
				pushSrc(h, ctx, 2)
				out, _ := h.Flush()
				Expect(lastF32(out, 102)).To(Equal(float32(32)))
				trigger(h, ctx, 105) // rx_c => rx_a (earlier in source order)
				pushSrc(h, ctx, 3)
				out, _ = h.Flush()
				Expect(lastF32(out, 102)).To(Equal(float32(13))) // rx_a: rx_src + 10
			},
		)

		It(
			"does not emit on a rebind until the next source value",
			func(ctx SpecContext) {
				h := newH(ctx)
				defer h.Close(ctx)
				trigger(h, ctx, 100)
				pushSrc(h, ctx, 2)
				out, _ := h.Flush()
				Expect(lastF32(out, 102)).To(Equal(float32(3))) // entry: rx_src + 1
				trigger(
					h,
					ctx,
					104,
				) // entry => rx_b rebinds rx
				out, _ = h.Flush()
				Expect(
					out.Get(102).Series,
				).To(BeEmpty(), "a rebind alone must not emit")
				pushSrc(h, ctx, 5)
				out, _ = h.Flush()
				Expect(lastF32(out, 102)).To(Equal(float32(25))) // rx_b: rx_src + 20
			},
		)

		It("re-emits an unchanged recompute on a fresh sample", func(ctx SpecContext) {
			h := newH(ctx)
			defer h.Close(ctx)
			trigger(h, ctx, 100)
			pushSrc(h, ctx, 2)
			out, _ := h.Flush()
			Expect(lastF32(out, 102)).To(Equal(float32(3)))
			pushSrc(h, ctx, 2)
			out, _ = h.Flush()
			Expect(lastF32(out, 102)).To(Equal(float32(3)),
				"a fresh sample fires even when the value is unchanged")
		})
	})

	Describe("Channel alias re-expression", func() {
		src := `
    sequence main() {
        ra := ch_init
        stage r_entry {
            ra -> ra_out
            e_to_c >= 1 => r_c
        }
        stage r_a {
            ra -> ra_out
        }
        stage r_c {
            ra = chc
            ra -> ra_out
            c_to_a >= 1 => r_a
        }
    }
    start_cmd => main()`
		newH := func(ctx SpecContext) *runtimeHarness {
			GinkgoHelper()
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 100},
				"ch_init":   {types.U8(), 201},
				"chc":       {types.U8(), 202},
				"ra_out":    {types.U8(), 102},
				"e_to_c":    {types.U8(), 103},
				"c_to_a":    {types.U8(), 104},
			})
			return newRuntimeHarness(ctx, src, resolver,
				channels.Digest{Key: 100, DataType: telem.Uint8T},
				channels.Digest{Key: 201, DataType: telem.Uint8T},
				channels.Digest{Key: 202, DataType: telem.Uint8T},
				channels.Digest{Key: 102, DataType: telem.Uint8T},
				channels.Digest{Key: 103, DataType: telem.Uint8T},
				channels.Digest{Key: 104, DataType: telem.Uint8T},
			)
		}
		pushC := func(h *runtimeHarness, ctx SpecContext, v uint8) {
			h.Ingest(202, telem.NewSeriesV(v))
			for range 5 {
				advance(h, ctx, telem.Millisecond)
			}
		}

		It(
			"reads a rebind made in a stage reached by skipping earlier stages",
			func(ctx SpecContext) {
				h := newH(ctx)
				defer h.Close(ctx)
				trigger(h, ctx, 100)
				trigger(h, ctx, 103) // r_entry => r_c, skipping r_a
				pushC(h, ctx, 42)
				out, _ := h.Flush()
				Expect(lastU8(out, 102)).To(Equal(uint8(42))) // r_c: ra = chc
			},
		)

		It(
			"reads a rebind from an earlier-source stage reached after it",
			func(ctx SpecContext) {
				h := newH(ctx)
				defer h.Close(ctx)
				trigger(h, ctx, 100)
				trigger(h, ctx, 103) // r_entry => r_c
				pushC(h, ctx, 42)
				out, _ := h.Flush()
				Expect(lastU8(out, 102)).To(Equal(uint8(42)))
				trigger(h, ctx, 104) // r_c => r_a, compiled before the rebind
				pushC(h, ctx, 99)
				out, _ = h.Flush()
				Expect(
					lastU8(out, 102),
				).To(Equal(uint8(99)))
				// r_a reads chc's latest, not stale ch_init
			},
		)

		It(
			"writes through an alias from an earlier-source stage reached after a rebind",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"ch_init":   {types.U8(), 201},
					"chc":       {types.U8(), 202},
					"e_to_c":    {types.U8(), 103},
					"c_to_a":    {types.U8(), 104},
				})
				h := newRuntimeHarness(ctx, `
    sequence main() {
        ra := ch_init
        stage w_entry {
            e_to_c >= 1 => w_c
        }
        stage w_a {
            u8(9) -> ra
        }
        stage w_c {
            ra = chc
            c_to_a >= 1 => w_a
        }
    }
    start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 201, DataType: telem.Uint8T},
					channels.Digest{Key: 202, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Uint8T},
					channels.Digest{Key: 104, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				trigger(h, ctx, 103) // w_entry => w_c (ra = chc)
				trigger(h, ctx, 104) // w_c => w_a, compiled before the rebind
				out, _ := h.Flush()
				Expect(
					lastU8(out, 202),
				).To(Equal(uint8(9)))
				// w_a writes the current binding chc, not ch_init
			},
		)

		It(
			"reads the latest of two rebinds made across stages before a jump back",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"ch_init":   {types.U8(), 201},
					"chc":       {types.U8(), 202},
					"chd":       {types.U8(), 203},
					"ra_out":    {types.U8(), 102},
					"e_to_c":    {types.U8(), 103},
					"c_to_d":    {types.U8(), 104},
					"d_to_a":    {types.U8(), 105},
				})
				h := newRuntimeHarness(ctx, `
    sequence main() {
        ra := ch_init
        stage r_entry {
            e_to_c >= 1 => r_c
        }
        stage r_a {
            ra -> ra_out
        }
        stage r_c {
            ra = chc
            c_to_d >= 1 => r_d
        }
        stage r_d {
            ra = chd
            d_to_a >= 1 => r_a
        }
    }
    start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 201, DataType: telem.Uint8T},
					channels.Digest{Key: 202, DataType: telem.Uint8T},
					channels.Digest{Key: 203, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Uint8T},
					channels.Digest{Key: 104, DataType: telem.Uint8T},
					channels.Digest{Key: 105, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				trigger(h, ctx, 103) // r_entry => r_c (ra = chc)
				trigger(h, ctx, 104) // r_c => r_d (ra = chd)
				trigger(h, ctx, 105) // r_d => r_a, earliest in source
				h.Ingest(203, telem.NewSeriesV[uint8](7))
				for range 5 {
					advance(h, ctx, telem.Millisecond)
				}
				out, _ := h.Flush()
				Expect(
					lastU8(out, 102),
				).To(Equal(uint8(7)))
				// r_a reads chd, the last rebind, not chc or ch_init
			},
		)
	})

	Describe("Negative literal variable initializers", func() {
		chanFor := func(expected any) (types.Type, telem.DataType) {
			switch expected.(type) {
			case int8:
				return types.I8(), telem.Int8T
			case int16:
				return types.I16(), telem.Int16T
			case int32:
				return types.I32(), telem.Int32T
			case int64:
				return types.I64(), telem.Int64T
			case float32:
				return types.F32(), telem.Float32T
			default:
				return types.F64(), telem.Float64T
			}
		}
		assertLast := func(s telem.Series, expected any) {
			GinkgoHelper()
			switch e := expected.(type) {
			case int8:
				Expect(s.Unmarshal[int8]()).To(ContainElement(e))
			case int16:
				Expect(s.Unmarshal[int16]()).To(ContainElement(e))
			case int32:
				Expect(s.Unmarshal[int32]()).To(ContainElement(e))
			case int64:
				Expect(s.Unmarshal[int64]()).To(ContainElement(e))
			case float32:
				Expect(s.Unmarshal[float32]()).To(ContainElement(e))
			case float64:
				Expect(s.Unmarshal[float64]()).To(ContainElement(e))
			}
		}

		DescribeTable("Reads back the declared negative value across data types",
			func(ctx SpecContext, arcType, lit string, expected any) {
				vt, dt := chanFor(expected)
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"out":       {vt, 101},
				})
				h := newRuntimeHarness(ctx, `
					sequence main() {
					    a `+arcType+` := `+lit+`
					    a -> out
					}
					start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: dt},
				)
				defer h.Close(ctx)
				trigger(h, ctx, 100)
				out, _ := h.Flush()
				s := out.Get(101).Series
				Expect(s).ToNot(BeEmpty(), "var channel not written")
				assertLast(s[len(s)-1], expected)
			},
			Entry("i8", "i8", "-5", int8(-5)),
			Entry("i16", "i16", "-5", int16(-5)),
			Entry("i32", "i32", "-5", int32(-5)),
			Entry("i64", "i64", "-5", int64(-5)),
			Entry("i8 type minimum", "i8", "-128", int8(-128)),
			Entry("i16 type minimum", "i16", "-32768", int16(-32768)),
			Entry("f32", "f32", "-2.5", float32(-2.5)),
			Entry("f64", "f64", "-2.5", float64(-2.5)),
		)

		DescribeTable(
			"Initializes the constant so a stage reading it never surfaces the zero value",
			func(ctx SpecContext, lit string, want int64) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"out":       {types.I64(), 101},
				})
				h := newRuntimeHarness(ctx, `
					sequence main() {
					    a i64 := `+lit+`
					    stage s {
					        a -> out
					    }
					}
					start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Int64T},
				)
				defer h.Close(ctx)
				trigger(h, ctx, 100)
				out, _ := h.Flush()
				s := out.Get(101).Series
				Expect(s).ToNot(BeEmpty(), "var channel not written")
				for _, ser := range s {
					for _, v := range ser.Unmarshal[int64]() {
						Expect(
							v,
						).To(Equal(want), "initialized constant must not glitch through its zero value")
					}
				}
			},
			Entry("negated literal", "-5", int64(-5)),
		)

		DescribeTable("Reassigns a literal variable to a negative value",
			func(ctx SpecContext, lit string, want int64) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"out":       {types.I64(), 101},
				})
				h := newRuntimeHarness(ctx, `
					sequence main() {
					    a i64 := 0
					    stage s {
					        a = `+lit+`
					        a -> out
					    }
					}
					start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Int64T},
				)
				defer h.Close(ctx)
				trigger(h, ctx, 100)
				out, _ := h.Flush()
				s := out.Get(101).Series
				Expect(s).ToNot(BeEmpty(), "var channel not written")
				Expect(
					s[len(s)-1].Unmarshal[int64](),
				).To(ContainElement(want))
			},
			Entry("negated literal", "-100", int64(-100)),
		)
	})

	Describe("Sequential execution", func() {
		It(
			"Executes writes in declaration order, gated by wait",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"valve_cmd": {types.U8(), 101},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    1 -> valve_cmd
				    wait(500ms)
				    0 -> valve_cmd
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(1)))

				advance(h, ctx, 600*telem.Millisecond)
				out, _ = h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(0)))
			},
		)

		It("Cascades consecutive writes within a single tick", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 100},
				"a":         {types.U8(), 101},
				"b":         {types.U8(), 102},
				"c":         {types.U8(), 103},
			})
			h := newRuntimeHarness(ctx, `
				sequence main() {
				    1 -> a
				    1 -> b
				    1 -> c
				}
				start_cmd => main()`, resolver,
				channels.Digest{Key: 100, DataType: telem.Uint8T},
				channels.Digest{Key: 101, DataType: telem.Uint8T},
				channels.Digest{Key: 102, DataType: telem.Uint8T},
				channels.Digest{Key: 103, DataType: telem.Uint8T},
			)
			defer h.Close(ctx)

			trigger(h, ctx, 100)
			out, _ := h.Flush()
			Expect(lastU8(out, 101)).To(Equal(uint8(1)))
			Expect(lastU8(out, 102)).To(Equal(uint8(1)))
			Expect(lastU8(out, 103)).To(Equal(uint8(1)))
		})

		DescribeTable("Completes a step that writes 0",
			func(ctx SpecContext, steps string, written uint32) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"out_a":     {types.U8(), 201},
					"out_b":     {types.U8(), 202},
					"finished":  {types.U8(), 203},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    `+steps+`
				    1 -> finished
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 201, DataType: telem.Uint8T},
					channels.Digest{Key: 202, DataType: telem.Uint8T},
					channels.Digest{Key: 203, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(lastU8(out, written)).To(Equal(uint8(0)))
				Expect(lastU8(out, 203)).To(Equal(uint8(1)))
			},
			Entry("to a channel", "0 -> out_a", uint32(201)),
			Entry("to a fixed alias", "sink := out_a\n0 -> sink", uint32(201)),
			Entry(
				"to a rebound alias",
				"sink := out_a\nsink = out_b\n0 -> sink",
				uint32(202),
			),
			Entry(
				"to a literal variable by flow",
				"d u8 := 1\n0 -> d\nd -> out_a",
				uint32(201),
			),
			Entry(
				"to a literal variable by assignment",
				"d u8 := 1\nd = 0\nd -> out_a",
				uint32(201),
			),
			Entry(
				"to a literal variable from a variable",
				"src u8 := 1\nd u8 := 1\nsrc = 0\nsrc -> d\nd -> out_a",
				uint32(201),
			),
		)

		It(
			"Holds a step with a conditional write to a variable until it writes",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"level":     {types.U8(), 101},
					"out":       {types.U8(), 201},
					"finished":  {types.U8(), 202},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    latched u8 := 1
				    level => latched
				    latched -> out
				    1 -> finished
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 201, DataType: telem.Uint8T},
					channels.Digest{Key: 202, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				h.Ingest(101, telem.NewSeriesV[uint8](0))
				advance(h, ctx, telem.Millisecond)
				advance(h, ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(out.Get(201).Series).To(BeEmpty())
				Expect(out.Get(202).Series).To(BeEmpty())

				h.Ingest(101, telem.NewSeriesV[uint8](7))
				advance(h, ctx, telem.Millisecond)
				advance(h, ctx, telem.Millisecond)
				out, _ = h.Flush()
				Expect(lastU8(out, 201)).To(Equal(uint8(7)))
				Expect(lastU8(out, 202)).To(Equal(uint8(1)))
			},
		)

		It(
			"Holds a step with a conditional copy between variables until it writes",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"level":     {types.U8(), 101},
					"out":       {types.U8(), 201},
					"finished":  {types.U8(), 202},
				})
				h := newRuntimeHarness(ctx, `
				stage outer() {
				    src u8 := 0
				    level -> src
				    1 => sequence {
				        latched u8 := 1
				        src => latched
				        latched -> out
				        1 -> finished
				    }
				}
				start_cmd => outer()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 201, DataType: telem.Uint8T},
					channels.Digest{Key: 202, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(out.Get(201).Series).To(BeEmpty())
				Expect(out.Get(202).Series).To(BeEmpty())

				h.Ingest(101, telem.NewSeriesV[uint8](7))
				advance(h, ctx, telem.Millisecond)
				advance(h, ctx, telem.Millisecond)
				out, _ = h.Flush()
				Expect(lastU8(out, 201)).To(Equal(uint8(7)))
				Expect(lastU8(out, 202)).To(Equal(uint8(1)))
			},
		)

		It(
			"Advances past steps whose terminal node outputs a string",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"done":      {types.U8(), 101},
				})
				h := newRuntimeHarness(ctx, `
				func make_key() str {
				    return "ox_alarm"
				}
				sequence main() {
				    make_key()
				    make_key()
				    make_key()
				    1 -> done
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(1)))
			},
		)

		It("Blocks at a bare expression gate until truthy", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 100},
				"press_cmd": {types.U8(), 101},
				"pressure":  {types.F32(), 102},
			})
			h := newRuntimeHarness(ctx, `
				sequence main() {
				    1 -> press_cmd
				    pressure > 50
				    0 -> press_cmd
				}
				start_cmd => main()`, resolver,
				channels.Digest{Key: 100, DataType: telem.Uint8T},
				channels.Digest{Key: 101, DataType: telem.Uint8T},
				channels.Digest{Key: 102, DataType: telem.Float32T},
			)
			defer h.Close(ctx)

			trigger(h, ctx, 100)
			out, _ := h.Flush()
			Expect(lastU8(out, 101)).To(Equal(uint8(1)))

			h.Ingest(102, telem.NewSeriesV[float32](10))
			advance(h, ctx, telem.Millisecond)
			out, _ = h.Flush()
			Expect(
				out.Get(101).Series,
			).To(BeEmpty(), "press_cmd should not be re-written while gate is falsy")

			h.Ingest(102, telem.NewSeriesV[float32](75))
			advance(h, ctx, telem.Millisecond)
			out, _ = h.Flush()
			Expect(lastU8(out, 101)).To(Equal(uint8(0)))
		})
	})

	Describe("Stage transitions", func() {
		It(
			"Transitions to next stage when comparison becomes truthy",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"press_cmd": {types.U8(), 101},
					"pressure":  {types.F32(), 102},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    stage on {
				        1 -> press_cmd
				        pressure > 50 => off
				    }
				    stage off {
				        0 -> press_cmd
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Float32T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(1)))

				h.Ingest(102, telem.NewSeriesV[float32](75))
				advance(h, ctx, telem.Millisecond)
				out, _ = h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(0)))
			},
		)

		It(
			"Re-runs an interval-driven func flow when re-entering start from yield",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd":     {types.U8(), 100},
					"stop_cmd":      {types.U8(), 101},
					"press_vlv_cmd": {types.U8(), 102},
					"press_pt":      {types.F32(), 103},
				})
				h := newRuntimeHarness(ctx, `
				func bang( sensor chan f32, set_point f32 ) u8 {
				    state u8 $= 0
				    if sensor < set_point {
				        state = 1
				    } else {
				        state = 0
				    }
				    return state
				}
				sequence main() {
				    stage start {
				        interval(200ms) -> bang(sensor=press_pt, set_point=50) -> press_vlv_cmd
				        stop_cmd => yield
				    }
				    stage yield {
				        start_cmd => start
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Float32T},
				)
				defer h.Close(ctx)

				var now telem.TimeSpan
				adv := func(d telem.TimeSpan) {
					now += d
					h.Tick(ctx, now)
					h.channelState.ClearReads()
				}
				fire := func(key uint32) {
					h.Ingest(key, telem.NewSeriesV[uint8](1))
					adv(telem.Millisecond)
				}

				h.Ingest(103, telem.NewSeriesV[float32](0))
				fire(100)
				adv(250 * telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 102)).To(Equal(uint8(1)),
					"bang should drive the valve open while pressure is low")

				fire(101)

				h.Ingest(103, telem.NewSeriesV[float32](0))
				fire(100)
				adv(250 * telem.Millisecond)
				out, _ = h.Flush()
				Expect(lastU8(out, 102)).To(Equal(uint8(1)),
					"interval-driven func flow must re-run and drive the valve open after re-entry")
			},
		)

		It("Transitions to next stage after wait timeout", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd":  {types.U8(), 100},
				"toggle_cmd": {types.U8(), 101},
			})
			h := newRuntimeHarness(ctx, `
				sequence main() {
				    stage on {
				        1 -> toggle_cmd
				        wait(500ms) => off
				    }
				    stage off {
				        0 -> toggle_cmd
				    }
				}
				start_cmd => main()`, resolver,
				channels.Digest{Key: 100, DataType: telem.Uint8T},
				channels.Digest{Key: 101, DataType: telem.Uint8T},
			)
			defer h.Close(ctx)

			trigger(h, ctx, 100)
			out, _ := h.Flush()
			Expect(lastU8(out, 101)).To(Equal(uint8(1)))

			advance(h, ctx, 600*telem.Millisecond)
			out, _ = h.Flush()
			Expect(lastU8(out, 101)).To(Equal(uint8(0)))
		})

		It(
			"Jumps to a named stage via => name from a sibling stage",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd":     {types.U8(), 100},
					"normal_cmd":    {types.U8(), 101},
					"emergency_cmd": {types.U8(), 102},
					"pressure":      {types.F32(), 103},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    stage normal {
				        1 -> normal_cmd
				        pressure > 100 => emergency
				    }
				    stage emergency {
				        0 -> normal_cmd
				        1 -> emergency_cmd
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Float32T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(1)))

				h.Ingest(103, telem.NewSeriesV[float32](150))
				advance(h, ctx, telem.Millisecond)
				out, _ = h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(0)))
				Expect(lastU8(out, 102)).To(Equal(uint8(1)))
			},
		)

		It(
			"Resolves multi-stage sequences through a chain of comparison transitions",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd":     {types.U8(), 100},
					"press_vlv_cmd": {types.U8(), 101},
					"vent_vlv_cmd":  {types.U8(), 102},
					"pressure":      {types.F32(), 103},
				})
				h := newRuntimeHarness(ctx, `
				HIGH f32 := 25
				LOW f32 := 5

				sequence main() {
				    stage press {
				        1 -> press_vlv_cmd
				        pressure > HIGH => vent
				    }
				    stage vent {
				        0 -> press_vlv_cmd
				        1 -> vent_vlv_cmd
				        pressure < LOW => done
				    }
				    stage done {
				        0 -> vent_vlv_cmd
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Float32T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(1)))

				h.Ingest(103, telem.NewSeriesV[float32](50))
				advance(h, ctx, telem.Millisecond)
				out, _ = h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(0)))
				Expect(lastU8(out, 102)).To(Equal(uint8(1)))

				h.Ingest(103, telem.NewSeriesV[float32](2))
				advance(h, ctx, telem.Millisecond)
				out, _ = h.Flush()
				Expect(lastU8(out, 102)).To(Equal(uint8(0)))
			},
		)
	})

	// `=>` enters a scope only on a truthy condition; `->` enters on every value.
	Describe("Transition arrows", func() {
		const (
			sibling = `
			sequence main() {
			    stage a {
			        "a" -> log
			        cmd == 1 ARROW b
			    }
			    stage b {
			        "b" -> log
			    }
			}
			1 => main()`
			next = `
			sequence main() {
			    stage a {
			        "a" -> log
			        cmd == 1 ARROW next
			    }
			    stage b {
			        "b" -> log
			    }
			}
			1 => main()`
			// The copy of abort runs inside flight, so a later cmd == 2 reaches hold.
			copied = `
			sequence main() {
			    stage flight {
			        "flight" -> log
			        cmd == 1 ARROW abort()
			        cmd == 2 => hold
			    }
			    stage hold {
			        "hold" -> log
			    }
			}
			sequence abort() {
			    "abort" -> log
			}
			1 => main()`
			// main completes after one step, so a later value can re-enter it.
			root = `
			sequence main() {
			    "main" -> log
			}
			cmd == 1 ARROW main()`
			anonymous = `
			cmd == 1 ARROW stage {
			    "body" -> log
			}`
		)

		DescribeTable(
			"Should enter the target scope per the arrow",
			func(ctx SpecContext, source, arrow string, cmd uint8, expected []string) {
				resolver := channelSymbols(map[string]channelDef{
					"cmd": {types.U8(), 100},
					"log": {types.String(), 101},
				})
				h := newRuntimeHarness(
					ctx,
					strings.ReplaceAll(source, "ARROW", arrow),
					resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.StringT},
				)
				defer h.Close(ctx)
				var log []string
				settle := func() {
					for range 4 {
						advance(h, ctx, telem.Millisecond)
					}
					out, _ := h.Flush()
					log = append(log, drainStrings(out, 101)...)
				}
				settle()
				h.Ingest(100, telem.NewSeriesV(cmd))
				settle()
				h.Ingest(100, telem.NewSeriesV[uint8](2))
				settle()
				Expect(log).To(Equal(expected))
			},
			Entry("sibling, =>, false", sibling, "=>", uint8(0), []string{"a"}),
			Entry("sibling, =>, true", sibling, "=>", uint8(1), []string{"a", "b"}),
			Entry("next, =>, false", next, "=>", uint8(0), []string{"a"}),
			Entry("next, =>, true", next, "=>", uint8(1), []string{"a", "b"}),
			Entry(
				"copy, =>, false",
				copied, "=>", uint8(0), []string{"flight", "hold"},
			),
			Entry(
				"copy, =>, true",
				copied, "=>", uint8(1), []string{"flight", "abort", "hold"},
			),
			Entry("root, =>, false", root, "=>", uint8(0), []string(nil)),
			Entry("root, =>, true", root, "=>", uint8(1), []string{"main"}),
			Entry("anonymous, =>, false", anonymous, "=>", uint8(0), []string(nil)),
			Entry("anonymous, =>, true", anonymous, "=>", uint8(1), []string{"body"}),
		)
	})

	// A line that names a top-level stage or sequence starts a copy of it.
	Describe("Names of a stage or sequence", func() {
		const (
			start uint32 = iota + 100
			a
			b
			probe
			log
		)
		const (
			aliveMain uint32 = iota + 110
			aliveInner
			aliveFlight
		)
		resolver := channelSymbols(map[string]channelDef{
			"start":        {types.U8(), int(start)},
			"a":            {types.U8(), int(a)},
			"b":            {types.U8(), int(b)},
			"probe":        {types.U8(), int(probe)},
			"log":          {types.String(), int(log)},
			"alive_main":   {types.U8(), int(aliveMain)},
			"alive_inner":  {types.U8(), int(aliveInner)},
			"alive_flight": {types.U8(), int(aliveFlight)},
		})
		inputs := map[string]uint32{"start": start, "a": a, "b": b, "probe": probe}
		aliveNames := map[uint32]string{
			aliveMain:   "alive_main",
			aliveInner:  "alive_inner",
			aliveFlight: "alive_flight",
		}
		// phase is what one flush holds: the log in write order, and the alive_*
		// channels that a probe reached.
		type phase struct {
			log   []string
			alive []string
		}
		// program drives one compiled source. write ingests 1 on each named input in
		// one cycle and settles, writeOnce runs a single cycle instead, and phase
		// flushes what the program wrote since the last flush.
		type program struct {
			write     func(names ...string)
			writeOnce func(names ...string)
			phase     func() phase
		}
		open := func(ctx SpecContext, source string) program {
			digests := make([]channels.Digest, 0, 1+len(inputs)+len(aliveNames))
			digests = append(
				digests,
				channels.Digest{Key: log, DataType: telem.StringT},
			)
			for _, k := range inputs {
				digests = append(
					digests,
					channels.Digest{Key: k, DataType: telem.Uint8T},
				)
			}
			for k := range aliveNames {
				digests = append(
					digests,
					channels.Digest{Key: k, DataType: telem.Uint8T},
				)
			}
			h := newRuntimeHarness(ctx, source, resolver, digests...)
			DeferCleanup(func() { h.Close(ctx) })
			cycles := func(n int) {
				for range n {
					advance(h, ctx, telem.Millisecond)
				}
			}
			cycles(5)
			ingest := func(names []string) {
				for _, name := range names {
					h.Ingest(inputs[name], telem.NewSeriesV[uint8](1))
				}
			}
			return program{
				write: func(names ...string) {
					ingest(names)
					cycles(5)
				},
				writeOnce: func(names ...string) {
					ingest(names)
					cycles(1)
				},
				phase: func() phase {
					out, _ := h.Flush()
					p := phase{log: drainStrings(out, log)}
					for _, k := range []uint32{aliveMain, aliveInner, aliveFlight} {
						if len(out.Get(k).Series) > 0 {
							p.alive = append(p.alive, aliveNames[k])
						}
					}
					return p
				},
			}
		}

		DescribeTable(
			"Should start a copy from each top-level flow",
			func(ctx SpecContext, entry string) {
				p := open(ctx, `
				sequence main() {
				    stage armed { "main" -> log }
				}
				a == 1 => main()
				b == 1 => main()`)
				p.write(entry)
				Expect(p.phase()).To(Equal(phase{log: []string{"main"}}))
			},
			Entry("first flow", "a"),
			Entry("second flow", "b"),
		)

		DescribeTable(
			"Should start each body whose line is true in the same cycle",
			func(ctx SpecContext, source string) {
				p := open(ctx, source)
				p.write("start")
				p.write("a", "b")
				Expect(p.phase().log).To(ConsistOf("abort", "flight"))
			},
			Entry("two lines in a stage of a sequence", `
			sequence main() {
			    stage armed {
			        a == 1 => abort()
			        b == 1 => flight()
			    }
			}
			sequence abort() { stage s { "abort" -> log } }
			sequence flight() { stage f { "flight" -> log } }
			start == 1 => main()`),
			Entry("two lines in a top-level stage", `
			stage armed() {
			    a == 1 => abort()
			    b == 1 => flight()
			}
			sequence abort() { stage s { "abort" -> log } }
			sequence flight() { stage f { "flight" -> log } }
			start == 1 => armed()`),
		)

		It("Should not act on a losing transition after its stage restarts", func(
			ctx SpecContext,
		) {
			p := open(ctx, `
			sequence main() {
			    stage s {
			        "s" -> log
			        a == 1 => s
			        b == 1 => t
			    }
			    stage t { "t" -> log }
			}
			start == 1 => main()`)
			p.write("start")
			p.write("a", "b")
			Expect(p.phase()).To(Equal(phase{log: []string{"s", "s"}}))
		})

		It("Should not start a copy again while it runs", func(ctx SpecContext) {
			p := open(ctx, `
			sequence abort() {
			    stage s {
			        "abort" -> log
			        probe -> alive_flight
			    }
			}
			b == 1 => abort()`)
			p.write("b")
			p.write("b")
			Expect(p.phase()).To(Equal(phase{log: []string{"abort"}}))
			p.write("probe")
			Expect(p.phase()).To(Equal(phase{alive: []string{"alive_flight"}}))
		})

		DescribeTable(
			"Should start a copy in the cycle of the line that starts it",
			func(ctx SpecContext, source string) {
				p := open(ctx, source)
				p.write("start")
				Expect(p.phase()).To(Equal(phase{}))
				p.writeOnce("a")
				Expect(p.phase()).To(Equal(phase{log: []string{"flight"}}))
			},
			Entry("a variable of a sequence", `
			sequence flight() { stage f { "flight" -> log } }
			sequence main() {
			    stage armed { a == 1 => f }
			    f := flight()
			}
			start == 1 => main()`),
			Entry("a call in a stage", `
			sequence flight() { stage f { "flight" -> log } }
			stage main() {
			    a == 1 => flight()
			}
			start == 1 => main()`),
		)

		It(
			"Should not run a triggered body of a stage that left and entered again",
			func(
				ctx SpecContext,
			) {
				p := open(ctx, `
			sequence main() {
			    stage armed {
			        "armed" -> log
			        b == 1 => stage { probe -> alive_inner }
			        a == 1 => next
			    }
			    stage hold { start == 1 => armed }
			}
			start == 1 => main()`)
				p.write("start")
				p.write("b")
				p.write("a")
				p.write("start")
				Expect(p.phase()).To(Equal(phase{log: []string{"armed", "armed"}}))
				p.write("probe")
				Expect(p.phase()).To(Equal(phase{}))
				p.write("b")
				p.write("probe")
				Expect(p.phase()).To(Equal(phase{alive: []string{"alive_inner"}}))
			},
		)
	})

	Describe("Composition", func() {
		It("Anonymous stage in sequence resumes after => next", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 100},
				"ox_cmd":    {types.U8(), 101},
				"pressure":  {types.F32(), 102},
			})
			h := newRuntimeHarness(ctx, `
				sequence main() {
				    1 -> ox_cmd
				    stage {
				        pressure < 15 => next
				    }
				    0 -> ox_cmd
				}
				start_cmd => main()`, resolver,
				channels.Digest{Key: 100, DataType: telem.Uint8T},
				channels.Digest{Key: 101, DataType: telem.Uint8T},
				channels.Digest{Key: 102, DataType: telem.Float32T},
			)
			defer h.Close(ctx)

			trigger(h, ctx, 100)
			out, _ := h.Flush()
			Expect(lastU8(out, 101)).To(Equal(uint8(1)))

			h.Ingest(102, telem.NewSeriesV[float32](100))
			advance(h, ctx, telem.Millisecond)
			out, _ = h.Flush()
			Expect(out.Get(101).Series).To(BeEmpty())

			h.Ingest(102, telem.NewSeriesV[float32](10))
			advance(h, ctx, telem.Millisecond)
			out, _ = h.Flush()
			Expect(lastU8(out, 101)).To(Equal(uint8(0)))
		})

		It(
			"Anonymous sequence in stage runs alongside reactive flows",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"ox_cmd":    {types.U8(), 101},
					"vent_cmd":  {types.U8(), 102},
					"pressure":  {types.F32(), 103},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    stage fire {
				        sequence {
				            1 -> ox_cmd
				        }
				        pressure < 15 => exit
				    }
				    stage exit {
				        0 -> ox_cmd
				        1 -> vent_cmd
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Float32T},
				)
				defer h.Close(ctx)

				h.Ingest(100, telem.NewSeriesV[uint8](1))
				h.Tick(ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(1)),
					"anonymous sub-sequence's first write should fire on stage entry")
				h.channelState.ClearReads()

				h.Ingest(103, telem.NewSeriesV[float32](10))
				h.Tick(ctx, telem.Millisecond)
				out, _ = h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(0)))
				Expect(lastU8(out, 102)).To(Equal(uint8(1)),
					"reactive exit transition should fire alongside the sub-sequence")
			},
		)

		It(
			"Anonymous stages in a sequence address steps by position",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"a":         {types.U8(), 101},
					"b":         {types.F32(), 102},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    stage {
				        1 -> a
				        b > 5 => next
				    }
				    stage {
				        0 -> a
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Float32T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(1)))

				h.Ingest(102, telem.NewSeriesV[float32](10))
				advance(h, ctx, telem.Millisecond)
				out, _ = h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(0)))
			},
		)

		It(
			"Transitions into an anonymous nested sequence step after the preceding flow step",
			func(ctx SpecContext) {
				// Regression: analyzeSequence stamps the nested scope's Key with
				// an AutoName (seq_N) for anonymous nested sequences, but
				// collectStepKeys and autoWireTransition reference it by the
				// outer's step key (step_N). Without the nested-scope Key
				// override in the step iteration, the transition target lookup
				// misses and the sequence stalls at step 0 forever.
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"a":         {types.U8(), 101},
					"b":         {types.U8(), 102},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    1 -> a
				    sequence {
				        1 -> b
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)
				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(1)),
					"outer's first write must fire on trigger")
				Expect(lastU8(out, 102)).To(Equal(uint8(1)),
					"nested anonymous sequence must activate once outer's first step transitions")
			},
		)

		It(
			"Anonymous top-level sequence auto-starts and sequentially runs a nested anonymous valve-timing sub-sequence",
			func(ctx SpecContext) {
				// The outer is anonymous → LivenessAlways → root cascade activates
				// it at boot (no trigger channel needed). The outer is sequential,
				// so its nested sub-sequence is a step member — activated by step
				// machinery (not cascade) when the outer's wait{2s} fires.
				//
				// Expected timeline (all absolute elapsed):
				//     t = 0..2s    outer holds at step 0 (wait{2s}); no writes.
				//     t ≈ 2s       outer → step 1 (inner activates); press = 1.
				//     t ≈ 2.25s    inner's first wait{250ms} fires; press = 0.
				//     t ≈ 2.5s     inner's second wait{250ms} fires; vent = 1.
				//     t ≈ 2.75s    inner's third wait{250ms} fires; vent = 0.
				resolver := channelSymbols(map[string]channelDef{
					"press_vlv_cmd": {types.U8(), 101},
					"vent_vlv_cmd":  {types.U8(), 102},
				})
				h := newRuntimeHarness(ctx, `
				sequence {
				    wait(2s)
				    sequence {
				        1 -> press_vlv_cmd
				        wait(250ms)
				        0 -> press_vlv_cmd
				        wait(250ms)
				        1 -> vent_vlv_cmd
				        wait(250ms)
				        0 -> vent_vlv_cmd
				    }
				}`, resolver,
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				// Prime the scheduler. Outer auto-starts; step 0 (wait{2s}) begins
				// tracking from this tick.
				advance(h, ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(out.Get(101).Series).To(BeEmpty(),
					"press must not fire while outer is holding at wait{2s}")
				Expect(out.Get(102).Series).To(BeEmpty(),
					"vent must not fire while outer is holding at wait{2s}")

				// Still inside outer's wait{2s} — elapsed = 1s, threshold 2s.
				advance(h, ctx, 1*telem.Second)
				out, _ = h.Flush()
				Expect(out.Get(101).Series).To(BeEmpty(),
					"press must not fire at t=1s (outer wait{2s} still blocking)")
				Expect(out.Get(102).Series).To(BeEmpty(),
					"vent must not fire at t=1s")

				// At t ≈ 2.01s outer's wait{2s} fires; step machinery activates
				// the nested sequence; inner step 0 runs press = 1.
				advance(h, ctx, 2*telem.Second+10*telem.Millisecond)
				out, _ = h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(1)),
					"press must open once the outer's 2s wait elapses and step machinery activates the inner sequence")
				Expect(out.Get(102).Series).To(BeEmpty(),
					"vent must not fire yet — inner has only reached its first write")

				// At t ≈ 2.27s inner's first wait{250ms} fires; press = 0.
				advance(h, ctx, 2*telem.Second+270*telem.Millisecond)
				out, _ = h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(0)),
					"press must close after inner's first wait{250ms} elapses")
				Expect(out.Get(102).Series).To(BeEmpty(),
					"vent must still be untouched at t≈2.27s")

				// At t ≈ 2.53s inner's second wait{250ms} fires; vent = 1.
				advance(h, ctx, 2*telem.Second+530*telem.Millisecond)
				out, _ = h.Flush()
				Expect(out.Get(101).Series).To(BeEmpty(),
					"press must not be re-written after it closed")
				Expect(lastU8(out, 102)).To(Equal(uint8(1)),
					"vent must open after inner's second wait{250ms} elapses")

				// At t ≈ 2.79s inner's third wait{250ms} fires; vent = 0.
				advance(h, ctx, 2*telem.Second+790*telem.Millisecond)
				out, _ = h.Flush()
				Expect(lastU8(out, 102)).To(Equal(uint8(0)),
					"vent must close after inner's third wait{250ms} elapses")
			},
		)

		It(
			"Anonymous outer auto-starts, transitions from a gated stage into a named nested sequence via => next",
			func(ctx SpecContext) {
				// The outer is anonymous → LivenessAlways → root cascade activates
				// it at boot. It has two sequential steps:
				//   step 0: stage cat { wait{2s} => next }
				//   step 1: sequence puff { wait{2s}; 1 -> ox_mpv_cmd }
				//
				// Stage body = parallel reactive flows, so cat's wait{2s} gates
				// the => next transition. Sequence body = sequential steps, so
				// puff's wait{2s} blocks before the write. Even though puff is
				// named (normally LivenessGated), as a step of the parent it's
				// activated by step machinery — no explicit => puff is needed.
				//
				// Expected timeline:
				//     t = 0..2s    cat holds at wait{2s}; ox_mpv_cmd untouched.
				//     t ≈ 2s       cat's wait fires, => next advances to puff;
				//                  puff's wait{2s} begins. Still no write.
				//     t ≈ 4s       puff's wait fires; 1 -> ox_mpv_cmd.
				resolver := channelSymbols(map[string]channelDef{
					"ox_mpv_cmd": {types.U8(), 101},
				})
				h := newRuntimeHarness(ctx, `
				sequence {
				    stage cat {
				        wait(2s) => next
				    }
				    sequence puff {
				        wait(2s)
				        1 -> ox_mpv_cmd
				    }
				}`, resolver,
					channels.Digest{Key: 101, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				// Prime the scheduler. Outer auto-starts; cat's wait{2s} begins.
				advance(h, ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(out.Get(101).Series).To(BeEmpty(),
					"ox_mpv_cmd must not fire while cat is holding at wait{2s}")

				// Still inside cat's wait{2s}.
				advance(h, ctx, 1*telem.Second)
				out, _ = h.Flush()
				Expect(out.Get(101).Series).To(BeEmpty(),
					"ox_mpv_cmd must not fire at t=1s (cat still blocking)")

				// At t ≈ 2.01s cat's wait fires, => next activates puff, puff's
				// own wait{2s} begins — the write must not fire yet.
				advance(h, ctx, 2*telem.Second+10*telem.Millisecond)
				out, _ = h.Flush()
				Expect(out.Get(101).Series).To(BeEmpty(),
					"ox_mpv_cmd must not fire when puff activates — its own wait{2s} gates the write")

				// Halfway through puff's wait.
				advance(h, ctx, 3*telem.Second)
				out, _ = h.Flush()
				Expect(out.Get(101).Series).To(BeEmpty(),
					"ox_mpv_cmd must not fire at t≈3s (puff's wait{2s} still blocking)")

				// At t ≈ 4.02s puff's wait fires; 1 -> ox_mpv_cmd.
				advance(h, ctx, 4*telem.Second+20*telem.Millisecond)
				out, _ = h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(1)),
					"ox_mpv_cmd must open once puff's 2s wait elapses after cat transitions")

				// Sequence has completed; no further writes on subsequent ticks.
				advance(h, ctx, 5*telem.Second)
				out, _ = h.Flush()
				Expect(out.Get(101).Series).To(BeEmpty(),
					"ox_mpv_cmd must not be rewritten after the sequence completes")
			},
		)

		It(
			"Resolves => X to an enclosing sequence's member across intermediate stages",
			func(ctx SpecContext) {
				// `=> after` fires from inside an anonymous nested sequence inside
				// stage cat — two structural layers (stage + nested seq) between
				// the firing flow and the target. The target lives in the outer
				// anonymous sequence's memberKeys, so the stack walk finds it
				// there and the transition lives on the outer frame. When the
				// inner wait fires, the outer advances step 0 (cat) → step 1
				// (after); cat freezes, after runs.
				resolver := channelSymbols(map[string]channelDef{
					"x": {types.U8(), 101},
				})
				h := newRuntimeHarness(ctx, `
				sequence {
				    stage cat {
				        sequence {
				            wait(1s) => after
				        }
				    }
				    sequence after {
				        1 -> x
				    }
				}`, resolver,
					channels.Digest{Key: 101, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				advance(h, ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(out.Get(101).Series).To(BeEmpty(),
					"x must not be written while cat holds at wait{1s}")

				advance(h, ctx, 500*telem.Millisecond)
				out, _ = h.Flush()
				Expect(out.Get(101).Series).To(BeEmpty(),
					"x must still be untouched mid-wait")

				advance(h, ctx, 1*telem.Second+10*telem.Millisecond)
				out, _ = h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(1)),
					"after the wait fires, outer must advance to `after` and write 1")
			},
		)

		It(
			"Resolves => b through a nested sequence to a sibling stage",
			func(ctx SpecContext) {
				// `=> b` from inside a nested sequence inside stage a must find
				// b as a member of main (the outer frame) and advance main from
				// stage a to stage b.
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"x":         {types.U8(), 101},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    stage a {
				        sequence {
				            wait(500ms) => b
				        }
				    }
				    stage b {
				        1 -> x
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(out.Get(101).Series).To(BeEmpty(),
					"x must not be written while a holds at wait{500ms}")

				advance(h, ctx, 600*telem.Millisecond)
				out, _ = h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(1)),
					"main must advance from a to b and write 1")
			},
		)

		It(
			"Applies shadowing: innermost sequence's member wins over outer same-name",
			func(ctx SpecContext) {
				// Both `inner` and the outer anonymous sequence contain a member
				// named `target`. From inside stage `a` (a step of inner),
				// `=> target` must resolve to inner's target, not outer's. The
				// shadowing rule is lexical — closer wrapping sequence wins —
				// so adding a same-named sibling in an outer scope cannot
				// silently steal a jump that used to resolve locally.
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"x_inner":   {types.U8(), 101},
					"x_outer":   {types.U8(), 102},
				})
				h := newRuntimeHarness(ctx, `
				sequence {
				    sequence inner {
				        stage a {
				            start_cmd => target
				        }
				        stage target {
				            1 -> x_inner
				        }
				    }
				    sequence target {
				        1 -> x_outer
				    }
				}`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(1)),
					"inner's target must run and write to x_inner")
				Expect(out.Get(102).Series).To(BeEmpty(),
					"outer's target must be shadowed by inner's target and never run")
			},
		)
	})

	Describe("Anonymous routing case body lifetime", func() {
		// mk builds `trigger -> select() -> { true: <body> }` inside a stage,
		// so <body> is entered once when trigger fires select's true output.
		mk := func(ctx SpecContext, body string) *runtimeHarness {
			GinkgoHelper()
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 100},
				"trigger":   {types.Bool(), 101},
				"cpu":       {types.F64(), 102},
				"out":       {types.Bool(), 103},
			})
			prog := "\nsequence WU() {\n stage watcher {\n trigger -> select() -> {\n true: " + body + "\n }\n }\n}\nstart_cmd => WU()"
			return newRuntimeHarness(ctx, prog, resolver,
				channels.Digest{Key: 100, DataType: telem.Uint8T},
				channels.Digest{Key: 101, DataType: telem.BooleanT},
				channels.Digest{Key: 102, DataType: telem.Float64T},
				channels.Digest{Key: 103, DataType: telem.BooleanT},
			)
		}
		enter := func(h *runtimeHarness, ctx SpecContext) {
			h.Ingest(100, telem.NewSeriesV[uint8](1)) // activate WU -> watcher
			h.Tick(ctx, telem.Millisecond)
			h.Ingest(102, telem.NewSeriesV[float64](5)) // cpu > 0
			h.Ingest(
				101,
				telem.NewSeriesV(true),
			) // trigger -> select true -> enter body
			h.Tick(ctx, telem.Millisecond)
			h.channelState.ClearReads()
		}
		// firesPerUpdate counts total out samples across entry + 4 later cpu
		// updates. A once-and-done body writes once; a stage fires each update.
		firesPerUpdate := func(ctx SpecContext, body string) int {
			GinkgoHelper()
			h := mk(ctx, body)
			defer h.Close(ctx)
			h.Ingest(100, telem.NewSeriesV[uint8](1))
			h.Tick(ctx, telem.Millisecond)
			h.Ingest(102, telem.NewSeriesV[float64](5))
			h.Ingest(101, telem.NewSeriesV(true))
			h.Tick(ctx, telem.Millisecond)
			h.channelState.ClearReads()
			out, _ := h.Flush()
			n := len(out.Get(103).Series)
			for range 4 {
				h.Ingest(102, telem.NewSeriesV[float64](5))
				h.Tick(ctx, telem.Millisecond)
				out, _ := h.Flush()
				n += len(out.Get(103).Series)
				h.channelState.ClearReads()
			}
			return n
		}

		It(
			"Re-triggering an active anonymous stage does not stack instances",
			func(ctx SpecContext) {
				h := mk(ctx, "stage { cpu > 0 => out }")
				defer h.Close(ctx)
				enter(h, ctx)
				for range 9 { // spam trigger -> re-activate the already-active stage
					h.Ingest(101, telem.NewSeriesV(true))
					h.Tick(ctx, telem.Millisecond)
					h.channelState.ClearReads()
				}
				h.Ingest(102, telem.NewSeriesV[float64](5)) // one cpu update
				h.Tick(ctx, telem.Millisecond)
				out, _ := h.Flush()
				samples := int64(0)
				for _, s := range out.Get(103).Series {
					samples += s.Len()
				}
				// One instance only: a cpu update writes once, not once per trigger.
				Expect(samples).To(Equal(int64(1)))
			},
		)

		DescribeTable(
			"bare inline flow and sequence fire once; stage fires per update",
			func(ctx SpecContext, body string, want int) {
				Expect(firesPerUpdate(ctx, body)).To(Equal(want))
			},
			Entry("bare inline flow fires once and done", "cpu > 0 => out", 1),
			Entry(
				"anonymous sequence fires once and done",
				"sequence { cpu > 0 => out }",
				1,
			),
			Entry(
				"anonymous stage fires on every cpu update",
				"stage { cpu > 0 => out }",
				4,
			),
		)
	})

	Describe("Routing table => transitions", func() {
		// select() routes flag to one of two sibling stages via `=>`.
		selectProg := `
			sequence WU() {
			    stage router {
			        flag -> select() -> {
			            true: 1 => high_stage,
			            false: 1 => low_stage
			        }
			    }
			    stage high_stage { 1 -> high_out }
			    stage low_stage { 1 -> low_out }
			}
			start_cmd => WU()`

		DescribeTable(
			"select routes the => transition to the stage picked by the input",
			func(ctx SpecContext, flag bool, hit, miss uint32) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"flag":      {types.Bool(), 101},
					"high_out":  {types.U8(), 102},
					"low_out":   {types.U8(), 103},
				})
				h := newRuntimeHarness(ctx, selectProg, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.BooleanT},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				h.Ingest(100, telem.NewSeriesV[uint8](1)) // activate WU -> router
				h.Tick(ctx, telem.Millisecond)
				h.Ingest(101, telem.NewSeriesV(flag))
				h.Tick(ctx, telem.Millisecond)
				h.Tick(ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, hit)).To(Equal(uint8(1)))
				Expect(out.Get(miss).Series).To(BeEmpty())
			},
			Entry("flag 1 jumps to high_stage", true, uint32(102), uint32(103)),
			Entry("flag 0 jumps to low_stage", false, uint32(103), uint32(102)),
		)

		// A custom 3-output router jumps to one of three sibling stages.
		routerProg := `
			func route() {v f64} (lo u8, mid u8, hi u8) {
			    if v < 10.0 {
			        lo = 1
			    } else if v < 20.0 {
			        mid = 1
			    } else {
			        hi = 1
			    }
			}
			sequence WU() {
			    stage router {
			        signal -> route() -> {
			            lo: 1 => lo_stage,
			            mid: 1 => mid_stage,
			            hi: 1 => hi_stage
			        }
			    }
			    stage lo_stage { 1 -> lo_out }
			    stage mid_stage { 1 -> mid_out }
			    stage hi_stage { 1 -> hi_out }
			}
			start_cmd => WU()`

		DescribeTable("custom multi-output router jumps to the matching stage",
			func(ctx SpecContext, signal float64, hit uint32) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"signal":    {types.F64(), 101},
					"lo_out":    {types.U8(), 102},
					"mid_out":   {types.U8(), 103},
					"hi_out":    {types.U8(), 104},
				})
				h := newRuntimeHarness(ctx, routerProg, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Float64T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Uint8T},
					channels.Digest{Key: 104, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				h.Ingest(100, telem.NewSeriesV[uint8](1)) // activate WU -> router
				h.Tick(ctx, telem.Millisecond)
				h.Ingest(101, telem.NewSeriesV(signal))
				h.Tick(ctx, telem.Millisecond)
				h.Tick(ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, hit)).To(Equal(uint8(1)))
				for _, k := range []uint32{102, 103, 104} {
					if k != hit {
						Expect(out.Get(k).Series).To(BeEmpty())
					}
				}
			},
			Entry("signal < 10 jumps to lo_stage", 5.0, uint32(102)),
			Entry("signal in [10,20) jumps to mid_stage", 15.0, uint32(103)),
			Entry("signal >= 20 jumps to hi_stage", 25.0, uint32(104)),
		)
	})

	Describe("Anonymous routing case bodies", func() {
		It(
			"Anonymous top-level stage dispatches into the anonymous branch matching the routed output",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"flag":      {types.Bool(), 100},
					"true_out":  {types.U8(), 101},
					"false_out": {types.U8(), 102},
				})
				h := newRuntimeHarness(ctx, `
				stage {
				    flag -> select() -> {
				        true: stage { 1 -> true_out },
				        false: stage { 1 -> false_out }
				    }
				}`, resolver,
					channels.Digest{Key: 100, DataType: telem.BooleanT},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				h.Ingest(100, telem.NewSeriesV(true))
				h.Tick(ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(1)),
					"true branch anonymous must fire when flag is truthy")
				Expect(out.Get(102).Series).To(BeEmpty(),
					"false branch anonymous must not fire when flag is truthy")
			},
		)

		It(
			"Named gated top-level stage dispatches anonymous branch only after activation",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"flag":      {types.Bool(), 101},
					"true_out":  {types.U8(), 102},
				})
				h := newRuntimeHarness(ctx, `
				start_cmd => main()

				stage main() {
				    flag -> select() -> {
				        true: stage { 1 -> true_out }
				    }
				}`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.BooleanT},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				h.Ingest(101, telem.NewSeriesV(true))
				advance(h, ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(out.Get(102).Series).To(BeEmpty(),
					"anonymous must not fire before main() is activated")

				h.Ingest(100, telem.NewSeriesV[uint8](1))
				h.Tick(ctx, telem.Millisecond)
				h.Ingest(101, telem.NewSeriesV(true))
				h.Tick(ctx, telem.Millisecond)
				out, _ = h.Flush()
				Expect(lastU8(out, 102)).To(Equal(uint8(1)),
					"anonymous must fire once main() is activated and flag is truthy")
			},
		)

		It(
			"Anonymous sequence body in a top-level stage runs its sequential steps in order",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"flag":  {types.Bool(), 100},
					"out_a": {types.U8(), 101},
					"out_b": {types.U8(), 102},
				})
				h := newRuntimeHarness(ctx, `
				stage {
				    flag -> select() -> {
				        true: sequence {
				            1 -> out_a
				            2 -> out_b
				        }
				    }
				}`, resolver,
					channels.Digest{Key: 100, DataType: telem.BooleanT},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				h.Ingest(100, telem.NewSeriesV(true))
				h.Tick(ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(1)),
					"first sequential step of anonymous sequence must fire")
				Expect(lastU8(out, 102)).To(Equal(uint8(2)),
					"second sequential step of anonymous sequence must fire")
			},
		)

		It(
			"Anonymous routing directly in a sequence body dispatches without duplicate transitions",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"flag":      {types.Bool(), 101},
					"true_out":  {types.U8(), 102},
				})
				h := newRuntimeHarness(ctx, `
				start_cmd => main()

				sequence main() {
				    flag -> select() -> {
				        true: stage { 1 -> true_out }
				    }
				}`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.BooleanT},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				h.Ingest(100, telem.NewSeriesV[uint8](1))
				h.Tick(ctx, telem.Millisecond)
				h.Ingest(101, telem.NewSeriesV(true))
				h.Tick(ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 102)).To(Equal(uint8(1)),
					"anonymous must fire once when routed directly from a sequence body")
			},
		)

		It(
			"Anonymous body transition to a sibling stage advances the enclosing sequence",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd":  {types.U8(), 100},
					"flag":       {types.Bool(), 101},
					"first_out":  {types.U8(), 102},
					"second_out": {types.U8(), 103},
				})
				h := newRuntimeHarness(ctx, `
				start_cmd => main()

				sequence main() {
				    stage first_stage {
				        flag -> select() -> {
				            true: stage {
				                1 -> first_out,
				                1 => second_stage
				            }
				        }
				    }
				    stage second_stage {
				        1 -> second_out
				    }
				}`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.BooleanT},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				h.Ingest(100, telem.NewSeriesV[uint8](1))
				h.Tick(ctx, telem.Millisecond)
				h.Ingest(101, telem.NewSeriesV(true))
				h.Tick(ctx, telem.Millisecond)
				h.Tick(ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 102)).To(Equal(uint8(1)),
					"anonymous first_out write must fire")
				Expect(lastU8(out, 103)).To(Equal(uint8(1)),
					"transition from anonymous body to sibling stage must advance main")
			},
		)

		It(
			"Anonymous body navigates to a named sibling stage as its sole write",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd":   {types.U8(), 100},
					"flag":        {types.Bool(), 101},
					"reached_out": {types.U8(), 102},
				})
				h := newRuntimeHarness(ctx, `
				start_cmd => main()

				sequence main() {
				    stage first {
				        flag -> select() -> {
				            true: stage { 1 => following_stage }
				        }
				    }
				    stage following_stage {
				        1 -> reached_out
				    }
				}`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.BooleanT},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				h.Ingest(100, telem.NewSeriesV[uint8](1))
				h.Tick(ctx, telem.Millisecond)
				h.Ingest(101, telem.NewSeriesV(true))
				h.Tick(ctx, telem.Millisecond)
				h.Tick(ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 102)).To(Equal(uint8(1)),
					"following_stage must activate after anonymous body fires its cross-stage write")
			},
		)

		It(
			"Completion of anonymous routing does not auto-advance the enclosing sequence",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd":     {types.U8(), 100},
					"flag":          {types.Bool(), 101},
					"anonymous_out": {types.U8(), 102},
					"second_out":    {types.U8(), 103},
				})
				h := newRuntimeHarness(ctx, `
				start_cmd => main()

				sequence main() {
				    stage first {
				        flag -> select() -> {
				            true: stage { 1 -> anonymous_out }
				        }
				    }
				    stage second {
				        1 -> second_out
				    }
				}`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.BooleanT},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				h.Ingest(100, telem.NewSeriesV[uint8](1))
				h.Tick(ctx, telem.Millisecond)
				h.Ingest(101, telem.NewSeriesV(true))
				h.Tick(ctx, telem.Millisecond)
				h.Tick(ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 102)).To(Equal(uint8(1)),
					"anonymous body must fire its write")
				Expect(out.Get(103).Series).To(BeEmpty(),
					"main must remain on 'first' after anonymous routing completes; "+
						"'second' must not auto-advance")
			},
		)

		It(
			"Doubly-nested anonymous activation fires the inner body in the same cycle",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"inner_out": {types.U8(), 103},
				})
				h := newRuntimeHarness(ctx, `
				start_cmd => main()

				sequence main() {
				    stage hold {
				        true -> select() -> {
				            true: stage {
				                true -> select() -> {
				                    true: stage { 1 -> inner_out }
				                }
				            }
				        }
				    }
				}`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				h.Ingest(100, telem.NewSeriesV[uint8](1))
				h.Tick(ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 103)).To(Equal(uint8(1)),
					"doubly-nested anonymous body must activate when outer body fires its inner select")
			},
		)

		It(
			"Triply-nested anonymous activation fires the innermost body in the same cycle",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd":     {types.U8(), 100},
					"innermost_out": {types.U8(), 103},
				})
				h := newRuntimeHarness(ctx, `
				start_cmd => main()

				sequence main() {
				    stage hold {
				        true -> select() -> {
				            true: stage {
				                true -> select() -> {
				                    true: stage {
				                        true -> select() -> {
				                            true: stage { 1 -> innermost_out }
				                        }
				                    }
				                }
				            }
				        }
				    }
				}`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				h.Ingest(100, telem.NewSeriesV[uint8](1))
				h.Tick(ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 103)).To(Equal(uint8(1)),
					"triply-nested anonymous body must activate via the chain of anonymous selects")
			},
		)

		It(
			"Quadruply-nested anonymous activation fires the innermost body in the same cycle",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd":     {types.U8(), 100},
					"innermost_out": {types.U8(), 103},
				})
				h := newRuntimeHarness(ctx, `
				start_cmd => main()

				sequence main() {
				    stage hold {
				        true -> select() -> {
				            true: stage {
				                true -> select() -> {
				                    true: stage {
				                        true -> select() -> {
				                            true: stage {
				                                true -> select() -> {
				                                    true: stage { 1 -> innermost_out }
				                                }
				                            }
				                        }
				                    }
				                }
				            }
				        }
				    }
				}`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				h.Ingest(100, telem.NewSeriesV[uint8](1))
				h.Tick(ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 103)).To(Equal(uint8(1)),
					"quadruply-nested anonymous body must activate via the chain of anonymous selects")
			},
		)
	})

	Describe("Anonymous flow target bodies", func() {
		It(
			"Anonymous top-level stage fires its anonymous flow body when the source fires",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"flag":     {types.U8(), 100},
					"true_out": {types.U8(), 101},
				})
				h := newRuntimeHarness(ctx, `
				stage {
				    flag => stage { 1 -> true_out }
				}`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				h.Ingest(100, telem.NewSeriesV[uint8](1))
				h.Tick(ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(1)),
					"anonymous flow body must fire when its source channel fires")
			},
		)

		It(
			"Named gated top-level stage fires its anonymous flow body only after activation",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"flag":      {types.U8(), 101},
					"true_out":  {types.U8(), 102},
				})
				h := newRuntimeHarness(ctx, `
				start_cmd => main()

				stage main() {
				    flag => stage { 1 -> true_out }
				}`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				h.Ingest(101, telem.NewSeriesV[uint8](1))
				advance(h, ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(out.Get(102).Series).To(BeEmpty(),
					"anonymous must not fire before main is activated")

				h.Ingest(100, telem.NewSeriesV[uint8](1))
				h.Tick(ctx, telem.Millisecond)
				h.Ingest(101, telem.NewSeriesV[uint8](1))
				h.Tick(ctx, telem.Millisecond)
				out, _ = h.Flush()
				Expect(lastU8(out, 102)).To(Equal(uint8(1)),
					"anonymous must fire once main is activated and flag is truthy")
			},
		)

		It(
			"Anonymous sequence flow body runs its sequential steps in order",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"flag":  {types.U8(), 100},
					"out_a": {types.U8(), 101},
					"out_b": {types.U8(), 102},
				})
				h := newRuntimeHarness(ctx, `
				stage {
				    flag => sequence {
				        1 -> out_a
				        2 -> out_b
				    }
				}`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				h.Ingest(100, telem.NewSeriesV[uint8](1))
				h.Tick(ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(1)),
					"first sequential step of anonymous sequence must fire")
				Expect(lastU8(out, 102)).To(Equal(uint8(2)),
					"second sequential step of anonymous sequence must fire")
			},
		)

		It(
			"Anonymous flow body directly in a sequence body dispatches without duplicate transitions",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"flag":      {types.U8(), 101},
					"true_out":  {types.U8(), 102},
				})
				h := newRuntimeHarness(ctx, `
				start_cmd => main()

				sequence main() {
				    flag => stage { 1 -> true_out }
				}`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				h.Ingest(100, telem.NewSeriesV[uint8](1))
				h.Tick(ctx, telem.Millisecond)
				h.Ingest(101, telem.NewSeriesV[uint8](1))
				h.Tick(ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 102)).To(Equal(uint8(1)),
					"anonymous must fire once when routed directly from a sequence body")
			},
		)

		It(
			"Anonymous flow body transition to a sibling stage advances the enclosing sequence",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd":  {types.U8(), 100},
					"flag":       {types.U8(), 101},
					"first_out":  {types.U8(), 102},
					"second_out": {types.U8(), 103},
				})
				h := newRuntimeHarness(ctx, `
				start_cmd => main()

				sequence main() {
				    stage first_stage {
				        flag => stage {
				            1 -> first_out,
				            1 => second_stage
				        }
				    }
				    stage second_stage {
				        1 -> second_out
				    }
				}`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				h.Ingest(100, telem.NewSeriesV[uint8](1))
				h.Tick(ctx, telem.Millisecond)
				h.Ingest(101, telem.NewSeriesV[uint8](1))
				h.Tick(ctx, telem.Millisecond)
				h.Tick(ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 102)).To(Equal(uint8(1)),
					"anonymous first_out write must fire")
				Expect(lastU8(out, 103)).To(Equal(uint8(1)),
					"transition from anonymous body to sibling stage must advance main")
			},
		)

		It(
			"Anonymous flow body navigates to a named sibling stage as its sole write",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd":   {types.U8(), 100},
					"flag":        {types.U8(), 101},
					"reached_out": {types.U8(), 102},
				})
				h := newRuntimeHarness(ctx, `
				start_cmd => main()

				sequence main() {
				    stage first {
				        flag => stage { 1 => following_stage }
				    }
				    stage following_stage {
				        1 -> reached_out
				    }
				}`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				h.Ingest(100, telem.NewSeriesV[uint8](1))
				h.Tick(ctx, telem.Millisecond)
				h.Ingest(101, telem.NewSeriesV[uint8](1))
				h.Tick(ctx, telem.Millisecond)
				h.Tick(ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 102)).To(Equal(uint8(1)),
					"following_stage must activate after anonymous body fires its cross-stage write")
			},
		)

		It(
			"Completion of an anonymous flow body does not auto-advance the enclosing sequence",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd":     {types.U8(), 100},
					"flag":          {types.U8(), 101},
					"anonymous_out": {types.U8(), 102},
					"second_out":    {types.U8(), 103},
				})
				h := newRuntimeHarness(ctx, `
				start_cmd => main()

				sequence main() {
				    stage first {
				        flag => stage { 1 -> anonymous_out }
				    }
				    stage second {
				        1 -> second_out
				    }
				}`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				h.Ingest(100, telem.NewSeriesV[uint8](1))
				h.Tick(ctx, telem.Millisecond)
				h.Ingest(101, telem.NewSeriesV[uint8](1))
				h.Tick(ctx, telem.Millisecond)
				h.Tick(ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 102)).To(Equal(uint8(1)),
					"anonymous body must fire its write")
				Expect(out.Get(103).Series).To(BeEmpty(),
					"main must remain on 'first' after the anonymous body completes; "+
						"'second' must not auto-advance")
			},
		)

		It(
			"Doubly-nested anonymous flow body fires the inner body in the same cycle",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"inner_out": {types.U8(), 103},
				})
				h := newRuntimeHarness(ctx, `
				start_cmd => main()

				sequence main() {
				    stage hold {
				        1 => stage {
				            1 => stage { 1 -> inner_out }
				        }
				    }
				}`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				h.Ingest(100, telem.NewSeriesV[uint8](1))
				h.Tick(ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 103)).To(Equal(uint8(1)),
					"doubly-nested anonymous flow body must activate when the outer body fires")
			},
		)

		It(
			"Triply-nested anonymous flow body fires the innermost body in the same cycle",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd":     {types.U8(), 100},
					"innermost_out": {types.U8(), 103},
				})
				h := newRuntimeHarness(ctx, `
				start_cmd => main()

				sequence main() {
				    stage hold {
				        1 => stage {
				            1 => stage {
				                1 => stage { 1 -> innermost_out }
				            }
				        }
				    }
				}`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				h.Ingest(100, telem.NewSeriesV[uint8](1))
				h.Tick(ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 103)).To(Equal(uint8(1)),
					"triply-nested anonymous flow body must activate via the chain of anonymous bodies")
			},
		)

		It(
			"Quadruply-nested anonymous flow body fires the innermost body in the same cycle",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd":     {types.U8(), 100},
					"innermost_out": {types.U8(), 103},
				})
				h := newRuntimeHarness(ctx, `
				start_cmd => main()

				sequence main() {
				    stage hold {
				        1 => stage {
				            1 => stage {
				                1 => stage {
				                    1 => stage { 1 -> innermost_out }
				                }
				            }
				        }
				    }
				}`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				h.Ingest(100, telem.NewSeriesV[uint8](1))
				h.Tick(ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 103)).To(Equal(uint8(1)),
					"quadruply-nested anonymous flow body must activate via the chain of anonymous bodies")
			},
		)
	})

	Describe("Mixed anonymous dispatch nesting", func() {
		It(
			"Flow body wrapping an anonymous routing body fires the inner body in the same cycle",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"inner_out": {types.U8(), 103},
				})
				h := newRuntimeHarness(ctx, `
				start_cmd => main()

				sequence main() {
				    stage hold {
				        1 => stage {
				            true -> select() -> {
				                true: stage { 1 -> inner_out }
				            }
				        }
				    }
				}`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				h.Ingest(100, telem.NewSeriesV[uint8](1))
				h.Tick(ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 103)).To(Equal(uint8(1)),
					"anonymous routing body nested in a flow body must fire in the same cycle")
			},
		)

		It(
			"Routing body wrapping an anonymous flow body fires the inner body in the same cycle",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"inner_out": {types.U8(), 103},
				})
				h := newRuntimeHarness(ctx, `
				start_cmd => main()

				sequence main() {
				    stage hold {
				        true -> select() -> {
				            true: stage {
				                1 => stage { 1 -> inner_out }
				            }
				        }
				    }
				}`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				h.Ingest(100, telem.NewSeriesV[uint8](1))
				h.Tick(ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 103)).To(Equal(uint8(1)),
					"anonymous flow body nested in a routing body must fire in the same cycle")
			},
		)

		It(
			"Alternating flow/routing/flow nesting fires the innermost body in the same cycle",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd":     {types.U8(), 100},
					"innermost_out": {types.U8(), 103},
				})
				h := newRuntimeHarness(ctx, `
				start_cmd => main()

				sequence main() {
				    stage hold {
				        1 => stage {
				            true -> select() -> {
				                true: stage {
				                    1 => stage { 1 -> innermost_out }
				                }
				            }
				        }
				    }
				}`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				h.Ingest(100, telem.NewSeriesV[uint8](1))
				h.Tick(ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 103)).To(Equal(uint8(1)),
					"innermost body must fire through alternating flow/routing/flow dispatch")
			},
		)
	})

	Describe("Top-level anonymous flow bodies", func() {
		It(
			"Module-scope anonymous stage flow body fires when its source fires",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"trigger": {types.U8(), 100},
					"out":     {types.U8(), 101},
				})
				h := newRuntimeHarness(ctx, `
				trigger => stage { 1 -> out }`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				h.Ingest(100, telem.NewSeriesV[uint8](1))
				h.Tick(ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(1)),
					"module-scope anonymous flow body must fire when its source channel fires")
			},
		)

		It(
			"Module-scope anonymous stage flow body fires on a single trigger edge",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"trigger":    {types.U8(), 100},
					"direct_out": {types.U8(), 101},
					"stage_out":  {types.U8(), 102},
				})
				h := newRuntimeHarness(ctx, `
				trigger -> direct_out
				trigger => stage { 1 -> stage_out }`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				h.Ingest(100, telem.NewSeriesV[uint8](1))
				h.Tick(ctx, telem.Millisecond)
				out, _ := h.Flush()

				Expect(lastU8(out, 101)).To(Equal(uint8(1)),
					"plain flow must fire on the triggering edge")
				Expect(lastU8(out, 102)).To(Equal(uint8(1)),
					"anonymous stage flow body must fire on the same cycle as the "+
						"triggering edge, not one cycle later")
			},
		)

		It(
			"Module-scope anonymous stage flow body fires every parallel write",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"trigger": {types.U8(), 100},
					"out_a":   {types.U8(), 101},
					"out_b":   {types.U8(), 102},
					"out_c":   {types.U8(), 103},
				})
				h := newRuntimeHarness(ctx, `
				trigger => stage {
				    1 -> out_a
				    2 -> out_b
				    3 -> out_c
				}`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				h.Ingest(100, telem.NewSeriesV[uint8](1))
				h.Tick(ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(1)),
					"first parallel write of module-scope anonymous stage must fire")
				Expect(lastU8(out, 102)).To(Equal(uint8(2)),
					"second parallel write of module-scope anonymous stage must fire")
				Expect(lastU8(out, 103)).To(Equal(uint8(3)),
					"third parallel write of module-scope anonymous stage must fire")
			},
		)

		It(
			"Module-scope anonymous sequence flow body runs three steps in order",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"trigger": {types.U8(), 100},
					"out_a":   {types.U8(), 101},
					"out_b":   {types.U8(), 102},
					"out_c":   {types.U8(), 103},
				})
				h := newRuntimeHarness(ctx, `
				trigger => sequence {
				    1 -> out_a
				    2 -> out_b
				    3 -> out_c
				}`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				h.Ingest(100, telem.NewSeriesV[uint8](1))
				h.Tick(ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(1)),
					"first step of module-scope anonymous sequence must fire")
				Expect(lastU8(out, 102)).To(Equal(uint8(2)),
					"second step of module-scope anonymous sequence must fire")
				Expect(lastU8(out, 103)).To(Equal(uint8(3)),
					"third step of module-scope anonymous sequence must fire")
			},
		)

		It(
			"Module-scope nested anonymous flow bodies fire the inner body in the same cycle",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"trigger":   {types.U8(), 100},
					"inner_out": {types.U8(), 101},
				})
				h := newRuntimeHarness(ctx, `
				trigger => stage {
				    1 => stage { 1 -> inner_out }
				}`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				h.Ingest(100, telem.NewSeriesV[uint8](1))
				h.Tick(ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(1)),
					"nested module-scope anonymous flow body must activate in the same cycle")
			},
		)
	})

	Describe("Sequence-scope anonymous flow bodies", func() {
		It(
			"Fires constant-gated anonymous bodies on stage entry and cascades",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"out_a":     {types.U8(), 101},
					"out_b":     {types.U8(), 102},
					"out_c":     {types.U8(), 103},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    stage s1 {
				        1 => stage {
				            1 -> out_a
				            1 => s2
				        }
				    }
				    stage s2 {
				        1 => sequence {
				            1 -> out_b
				            1 => s3
				        }
				    }
				    stage s3 {
				        1 -> out_c
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(1)),
					"first stage's constant-gated anonymous stage body must fire on entry")
				Expect(lastU8(out, 102)).To(Equal(uint8(1)),
					"second stage's constant-gated anonymous sequence body must fire on entry")
				Expect(lastU8(out, 103)).To(Equal(uint8(1)),
					"third stage must fire after the anonymous-body transitions cascade")
			},
		)

		It(
			"Cascades when the first stage's anonymous body is gated by an external edge",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"out_a":     {types.U8(), 101},
					"out_b":     {types.U8(), 102},
					"out_c":     {types.U8(), 103},
					"ext":       {types.U8(), 104},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    stage s1 {
				        ext => stage {
				            1 -> out_a
				            1 => s2
				        }
				    }
				    stage s2 {
				        1 => sequence {
				            1 -> out_b
				            1 => s3
				        }
				    }
				    stage s3 {
				        1 -> out_c
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Uint8T},
					channels.Digest{Key: 104, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				trigger(h, ctx, 104)
				out, _ := h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(1)),
					"externally-gated anonymous stage body must fire on its edge")
				Expect(lastU8(out, 102)).To(Equal(uint8(1)),
					"second stage's constant-gated anonymous body must fire on entry, "+
						"not wait for another external edge")
				Expect(lastU8(out, 103)).To(Equal(uint8(1)),
					"third stage must fire after the cascade completes")
			},
		)

		It(
			"Cascades constant-gated anonymous bodies within a single tick",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"out_a":     {types.U8(), 101},
					"out_b":     {types.U8(), 102},
					"out_c":     {types.U8(), 103},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    stage s1 {
				        1 => stage {
				            1 -> out_a
				            1 => s2
				        }
				    }
				    stage s2 {
				        1 => sequence {
				            1 -> out_b
				            1 => s3
				        }
				    }
				    stage s3 {
				        1 -> out_c
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				h.Ingest(100, telem.NewSeriesV[uint8](1))
				h.Tick(ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(1)),
					"first anonymous body must fire in the triggering tick")
				Expect(lastU8(out, 102)).To(Equal(uint8(1)),
					"second stage's anonymous body must fire in the same tick, not the next")
				Expect(lastU8(out, 103)).To(Equal(uint8(1)),
					"third stage must fire in the same tick")
			},
		)
	})

	Describe("Reactive flows", func() {
		It(
			"Top-level interval drives a function call repeatedly",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"out": {types.F32(), 100},
				})
				h := newRuntimeHarness(ctx, `
				func emit() {
				    out = 7
				}
				interval(50ms) -> emit()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Float32T},
				)
				defer h.Close(ctx)

				advance(h, ctx, 60*telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastF32(out, 100)).To(BeNumerically("~", 7.0, 0.001))
			},
		)

		It(
			"Channel-driven function executes when the source channel updates",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"sensor": {types.F32(), 100},
					"out":    {types.F32(), 101},
				})
				h := newRuntimeHarness(ctx, `
				func dbl() {v f32} f32 {
				    return v * 2
				}
				sensor -> dbl() -> out`, resolver,
					channels.Digest{Key: 100, DataType: telem.Float32T},
					channels.Digest{Key: 101, DataType: telem.Float32T},
				)
				defer h.Close(ctx)

				h.Ingest(100, telem.NewSeriesV[float32](21))
				advance(h, ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastF32(out, 101)).To(BeNumerically("~", 42.0, 0.001))
			},
		)
	})

	Describe("Channel writes", func() {
		It("Writes a top-level variable to a channel", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd":    {types.U8(), 100},
				"const_output": {types.F32(), 101},
			})
			h := newRuntimeHarness(ctx, `
				SOME_CONST f32 := 42.0

				sequence main() {
				    SOME_CONST => const_output
				}
				start_cmd => main()`, resolver,
				channels.Digest{Key: 100, DataType: telem.Uint8T},
				channels.Digest{Key: 101, DataType: telem.Float32T},
			)
			defer h.Close(ctx)

			trigger(h, ctx, 100)
			out, _ := h.Flush()
			Expect(lastF32(out, 101)).To(BeNumerically("~", 42.0, 0.001))
		})

		It("Writes a string literal to a string channel", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 100},
				"log":       {types.String(), 101},
			})
			h := newRuntimeHarness(ctx, `
				sequence main() {
				    stage a {
				        "hello" -> log
				    }
				}
				start_cmd => main()`, resolver,
				channels.Digest{Key: 100, DataType: telem.Uint8T},
				channels.Digest{Key: 101, DataType: telem.StringT},
			)
			defer h.Close(ctx)

			trigger(h, ctx, 100)
			out, _ := h.Flush()
			Expect(lastString(out, 101)).To(Equal("hello"))
		})
	})

	Describe("Function semantics", func() {
		It("Stateful variable persists across calls", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 100},
				"trigger":   {types.U8(), 101},
				"count":     {types.U8(), 102},
			})
			h := newRuntimeHarness(ctx, `
				func bump() {
				    n u8 $= 0
				    n = n + 1
				    count = n
				}
				trigger -> bump()`, resolver,
				channels.Digest{Key: 100, DataType: telem.Uint8T},
				channels.Digest{Key: 101, DataType: telem.Uint8T},
				channels.Digest{Key: 102, DataType: telem.Uint8T},
			)
			defer h.Close(ctx)

			h.Ingest(101, telem.NewSeriesV[uint8](1))
			advance(h, ctx, telem.Millisecond)
			out, _ := h.Flush()
			Expect(lastU8(out, 102)).To(Equal(uint8(1)))

			h.Ingest(101, telem.NewSeriesV[uint8](1))
			advance(h, ctx, telem.Millisecond)
			out, _ = h.Flush()
			Expect(lastU8(out, 102)).To(Equal(uint8(2)))

			h.Ingest(101, telem.NewSeriesV[uint8](1))
			advance(h, ctx, telem.Millisecond)
			out, _ = h.Flush()
			Expect(lastU8(out, 102)).To(Equal(uint8(3)))
		})

		It(
			"Resolves forward-declared function references through nested calls",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"sensor": {types.F32(), 100},
					"out":    {types.F32(), 101},
				})
				// Functions are defined in scrambled order (1, 3, 2) to verify
				// the analyzer resolves cross-function references regardless of
				// declaration order.
				h := newRuntimeHarness(ctx, `
				func nested_1() {
				    nested_2(sensor)
				}

				func nested_3() {val f32} {
				    out = val
				}

				func nested_2() {val f32} {
				    nested_3(val)
				}

				interval(20ms) -> nested_1()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Float32T},
					channels.Digest{Key: 101, DataType: telem.Float32T},
				)
				defer h.Close(ctx)

				h.Ingest(100, telem.NewSeriesV[float32](3.14))
				advance(h, ctx, 25*telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastF32(out, 101)).To(BeNumerically("~", 3.14, 0.001))
			},
		)

		It(
			"Function with string config writes the configured value",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"log":       {types.String(), 101},
				})
				h := newRuntimeHarness(ctx, `
				func event_log(msg str) {
				    log = msg
				}

				sequence main() {
				    stage a {
				        event_log("pressurizing")
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.StringT},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(lastString(out, 101)).To(Equal("pressurizing"))
			},
		)
	})

	Describe("Signal-triggered control", func() {
		It(
			"Cycles through stages in response to repeated signal channel writes",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"stop_cmd":  {types.U8(), 101},
					"log":       {types.String(), 102},
				})
				h := newRuntimeHarness(ctx, `
				sequence ctrl() {
				    stage start {
				        "start" -> log
				        stop_cmd => stop
				    }
				    stage stop {
				        "stop" -> log
				    }
				}
				start_cmd => ctrl()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.StringT},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(lastString(out, 102)).To(Equal("start"))

				h.Ingest(101, telem.NewSeriesV[uint8](1))
				advance(h, ctx, telem.Millisecond)
				out, _ = h.Flush()
				Expect(lastString(out, 102)).To(Equal("stop"))
			},
		)
	})

	Describe("Compound flow conditions", func() {
		It(
			"Routes a transition only when a compound boolean condition is satisfied",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd":  {types.U8(), 100},
					"heater_cmd": {types.U8(), 101},
					"temp_a":     {types.F32(), 102},
					"temp_b":     {types.F32(), 103},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    stage on {
				        1 -> heater_cmd
				(temp_a > 90 and temp_b > 90) => off
				    }
				    stage off {
				        0 -> heater_cmd
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Float32T},
					channels.Digest{Key: 103, DataType: telem.Float32T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(1)))

				// Only one channel above threshold — should not transition.
				h.Ingest(102, telem.NewSeriesV[float32](100))
				h.Ingest(103, telem.NewSeriesV[float32](50))
				advance(h, ctx, telem.Millisecond)
				out, _ = h.Flush()
				Expect(out.Get(101).Series).To(BeEmpty())

				// Both above threshold — should transition.
				h.Ingest(102, telem.NewSeriesV[float32](100))
				h.Ingest(103, telem.NewSeriesV[float32](100))
				advance(h, ctx, telem.Millisecond)
				out, _ = h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(0)))
			},
		)
	})

	// Re-entry covers stage deactivation and re-activation within a running
	// sequence. Stages that transition away and are later re-entered via a
	// named transition start fresh: the constant writes resume, any reactive
	// flows re-arm, and (per spec) stateful state resets.
	Describe("Re-entry", func() {
		It(
			"Re-activates a stage when a sibling transitions back via => name",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"go_b":      {types.U8(), 101},
					"go_a":      {types.U8(), 102},
					"a_out":     {types.U8(), 103},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    stage a {
				        1 -> a_out
				        go_b => b
				    }
				    stage b {
				        0 -> a_out
				        go_a => a
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(
					out.Get(103).Series,
				).ToNot(BeEmpty(), "stage a should write a_out on first activation")
				Expect(lastU8(out, 103)).To(Equal(uint8(1)))

				h.Ingest(101, telem.NewSeriesV[uint8](1))
				advance(h, ctx, telem.Millisecond)
				out, _ = h.Flush()
				Expect(
					out.Get(103).Series,
				).ToNot(BeEmpty(), "stage b should write a_out=0 on transition from a")
				Expect(lastU8(out, 103)).To(Equal(uint8(0)))

				h.Ingest(102, telem.NewSeriesV[uint8](1))
				advance(h, ctx, telem.Millisecond)
				out, _ = h.Flush()
				Expect(
					out.Get(103).Series,
				).ToNot(BeEmpty(), "stage a should re-activate and re-write a_out=1")
				Expect(lastU8(out, 103)).To(Equal(uint8(1)))
			},
		)

		It(
			"Resets a function's stateful variable when its stage is re-entered",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"go_b":      {types.U8(), 101},
					"go_a":      {types.U8(), 102},
					"tick":      {types.U8(), 103},
					"count":     {types.U8(), 104},
				})
				h := newRuntimeHarness(ctx, `
				func bump() {v u8} u8 {
				    n u8 $= 0
				    n = n + 1
				    return n
				}
				sequence main() {
				    stage a {
				        tick -> bump() -> count
				        go_b => b
				    }
				    stage b {
				        go_a => a
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Uint8T},
					channels.Digest{Key: 104, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)

				h.Ingest(103, telem.NewSeriesV[uint8](1))
				advance(h, ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 104)).To(Equal(uint8(1)))

				h.Ingest(103, telem.NewSeriesV[uint8](1))
				advance(h, ctx, telem.Millisecond)
				out, _ = h.Flush()
				Expect(lastU8(out, 104)).To(Equal(uint8(2)))

				h.Ingest(101, telem.NewSeriesV[uint8](1))
				advance(h, ctx, telem.Millisecond)
				h.Flush()

				h.Ingest(102, telem.NewSeriesV[uint8](1))
				advance(h, ctx, telem.Millisecond)
				h.Flush()

				h.Ingest(103, telem.NewSeriesV[uint8](1))
				advance(h, ctx, telem.Millisecond)
				out, _ = h.Flush()
				Expect(
					lastU8(out, 104),
				).To(Equal(uint8(1)), "stateful variable should reset when stage a is re-entered")
			},
		)

		It(
			"Holds a function's stateful variable while its stage stays active",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"tick":      {types.U8(), 101},
					"count":     {types.U8(), 102},
				})
				h := newRuntimeHarness(ctx, `
				func bump() {v u8} u8 {
				    n u8 $= 0
				    n = n + 1
				    return n
				}
				sequence main() {
				    stage a {
				        tick -> bump() -> count
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				for i := uint8(1); i <= 5; i++ {
					h.Ingest(101, telem.NewSeriesV[uint8](1))
					advance(h, ctx, telem.Millisecond)
					out, _ := h.Flush()
					Expect(
						lastU8(out, 102),
					).To(Equal(i), "stateful variable must accumulate while stage a stays active")
				}
			},
		)

		It(
			"Resets a function's stateful variable on every re-entry across repeated cycles",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"go_b":      {types.U8(), 101},
					"go_a":      {types.U8(), 102},
					"tick":      {types.U8(), 103},
					"count":     {types.U8(), 104},
				})
				h := newRuntimeHarness(ctx, `
				func bump() {v u8} u8 {
				    n u8 $= 0
				    n = n + 1
				    return n
				}
				sequence main() {
				    stage a {
				        tick -> bump() -> count
				        go_b => b
				    }
				    stage b {
				        go_a => a
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Uint8T},
					channels.Digest{Key: 104, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)

				for cycle := range 4 {
					h.Ingest(103, telem.NewSeriesV[uint8](1))
					advance(h, ctx, telem.Millisecond)
					out, _ := h.Flush()
					Expect(
						lastU8(out, 104),
					).To(Equal(uint8(1)), "cycle %d: stateful variable should start from 1", cycle)

					h.Ingest(103, telem.NewSeriesV[uint8](1))
					advance(h, ctx, telem.Millisecond)
					out, _ = h.Flush()
					Expect(
						lastU8(out, 104),
					).To(Equal(uint8(2)), "cycle %d: stateful variable should accumulate within the stage", cycle)

					h.Ingest(101, telem.NewSeriesV[uint8](1))
					advance(h, ctx, telem.Millisecond)
					h.Flush()

					h.Ingest(102, telem.NewSeriesV[uint8](1))
					advance(h, ctx, telem.Millisecond)
					h.Flush()
				}
			},
		)

		It(
			"Resets every stateful variable in a function when its stage is re-entered",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"go_b":      {types.U8(), 101},
					"go_a":      {types.U8(), 102},
					"tick":      {types.U8(), 103},
					"sum_out":   {types.F32(), 104},
				})
				h := newRuntimeHarness(ctx, `
				func accumulate() {v u8} f32 {
				    count u8 $= 0
				    total f32 $= 0.0
				    scale i64 $= 10
				    count = count + 1
				    total = total + f32(count) * f32(scale)
				    return total
				}
				sequence main() {
				    stage a {
				        tick -> accumulate() -> sum_out
				        go_b => b
				    }
				    stage b {
				        go_a => a
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Uint8T},
					channels.Digest{Key: 104, DataType: telem.Float32T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)

				h.Ingest(103, telem.NewSeriesV[uint8](1))
				advance(h, ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastF32(out, 104)).To(Equal(float32(10)))

				h.Ingest(103, telem.NewSeriesV[uint8](1))
				advance(h, ctx, telem.Millisecond)
				out, _ = h.Flush()
				Expect(lastF32(out, 104)).To(Equal(float32(30)))

				h.Ingest(101, telem.NewSeriesV[uint8](1))
				advance(h, ctx, telem.Millisecond)
				h.Flush()
				h.Ingest(102, telem.NewSeriesV[uint8](1))
				advance(h, ctx, telem.Millisecond)
				h.Flush()

				h.Ingest(103, telem.NewSeriesV[uint8](1))
				advance(h, ctx, telem.Millisecond)
				out, _ = h.Flush()
				Expect(
					lastF32(out, 104),
				).To(Equal(float32(10)), "count and total must both reset when stage a is re-entered")
			},
		)

		It(
			"Resets a function's stateful string variable when its stage is re-entered",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"go_b":      {types.U8(), 101},
					"go_a":      {types.U8(), 102},
					"tick":      {types.U8(), 103},
					"log":       {types.String(), 104},
				})
				h := newRuntimeHarness(ctx, `
				func trail() {v u8} str {
				    acc str $= "x"
				    acc = acc + "x"
				    return acc
				}
				sequence main() {
				    stage a {
				        tick -> trail() -> log
				        go_b => b
				    }
				    stage b {
				        go_a => a
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Uint8T},
					channels.Digest{Key: 104, DataType: telem.StringT},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)

				h.Ingest(103, telem.NewSeriesV[uint8](1))
				advance(h, ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastString(out, 104)).To(Equal("xx"))

				h.Ingest(103, telem.NewSeriesV[uint8](1))
				advance(h, ctx, telem.Millisecond)
				out, _ = h.Flush()
				Expect(lastString(out, 104)).To(Equal("xxx"))

				h.Ingest(101, telem.NewSeriesV[uint8](1))
				advance(h, ctx, telem.Millisecond)
				h.Flush()
				h.Ingest(102, telem.NewSeriesV[uint8](1))
				advance(h, ctx, telem.Millisecond)
				h.Flush()

				h.Ingest(103, telem.NewSeriesV[uint8](1))
				advance(h, ctx, telem.Millisecond)
				out, _ = h.Flush()
				Expect(
					lastString(out, 104),
				).To(Equal("xx"), "stateful string should reset when stage a is re-entered")
			},
		)

		It(
			"Scopes the reset to the re-entered stage's own call site",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd":  {types.U8(), 100},
					"go_b":       {types.U8(), 101},
					"go_a":       {types.U8(), 102},
					"tick":       {types.U8(), 103},
					"staged_out": {types.U8(), 104},
					"free_out":   {types.U8(), 105},
				})
				h := newRuntimeHarness(ctx, `
				func bump() {v u8} u8 {
				    n u8 $= 0
				    n = n + 1
				    return n
				}
				sequence main() {
				    stage a {
				        tick -> bump() -> staged_out
				        go_b => b
				    }
				    stage b {
				        go_a => a
				    }
				}
				tick -> bump() -> free_out
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Uint8T},
					channels.Digest{Key: 104, DataType: telem.Uint8T},
					channels.Digest{Key: 105, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)

				h.Ingest(103, telem.NewSeriesV[uint8](1))
				advance(h, ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 104)).To(Equal(uint8(1)))
				free1 := lastU8(out, 105)

				h.Ingest(101, telem.NewSeriesV[uint8](1))
				advance(h, ctx, telem.Millisecond)
				h.Flush()
				h.Ingest(102, telem.NewSeriesV[uint8](1))
				advance(h, ctx, telem.Millisecond)
				h.Flush()

				h.Ingest(103, telem.NewSeriesV[uint8](1))
				advance(h, ctx, telem.Millisecond)
				out, _ = h.Flush()
				Expect(
					lastU8(out, 104),
				).To(Equal(uint8(1)), "the staged call site should reset on re-entry")
				Expect(lastU8(out, 105)).To(BeNumerically(">", free1),
					"the root-scope call site is not inside the re-entered stage and must keep accumulating")
			},
		)

		It(
			"Resets a stateful variable in a nested sequence's stage on inner re-entry",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"go_inner2": {types.U8(), 101},
					"go_inner1": {types.U8(), 102},
					"tick":      {types.U8(), 103},
					"count":     {types.U8(), 104},
				})
				h := newRuntimeHarness(ctx, `
				func bump() {v u8} u8 {
				    n u8 $= 0
				    n = n + 1
				    return n
				}
				sequence main() {
				    stage outer {
				        sequence {
				            stage inner1 {
				                tick -> bump() -> count
				                go_inner2 => inner2
				            }
				            stage inner2 {
				                go_inner1 => inner1
				            }
				        }
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Uint8T},
					channels.Digest{Key: 104, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)

				h.Ingest(103, telem.NewSeriesV[uint8](1))
				advance(h, ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 104)).To(Equal(uint8(1)))

				h.Ingest(103, telem.NewSeriesV[uint8](1))
				advance(h, ctx, telem.Millisecond)
				out, _ = h.Flush()
				Expect(lastU8(out, 104)).To(Equal(uint8(2)))

				h.Ingest(101, telem.NewSeriesV[uint8](1))
				advance(h, ctx, telem.Millisecond)
				h.Flush()
				h.Ingest(102, telem.NewSeriesV[uint8](1))
				advance(h, ctx, telem.Millisecond)
				h.Flush()

				h.Ingest(103, telem.NewSeriesV[uint8](1))
				advance(h, ctx, telem.Millisecond)
				out, _ = h.Flush()
				Expect(
					lastU8(out, 104),
				).To(Equal(uint8(1)), "stateful variable should reset when the inner stage is re-entered")
			},
		)

		// wait{} countdown restarts when its enclosing stage is re-entered via a =>
		// name transition from a sibling stage. The wait fires when elapsed - startTime
		// >= duration (500ms). The probe enters a at 1ms, detours away, and re-enters a
		// at 102ms. At 550ms a stale startTime (1ms) fires the wait, and a reset one
		// (102ms) does not. A reset wait fires at 602ms.
		It(
			"wait() countdown restarts when its stage is re-entered",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd":  {types.U8(), 100},
					"abort_cmd":  {types.U8(), 101},
					"resume_cmd": {types.U8(), 102},
					"heartbeat":  {types.U8(), 103},
					"done_out":   {types.U8(), 104},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    stage a {
				        1 -> heartbeat
				        wait(500ms) => done
				        abort_cmd => parked
				    }
				    stage parked {
				        resume_cmd => a
				    }
				    stage done {
				        1 -> done_out
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Uint8T},
					channels.Digest{Key: 104, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				var elapsed telem.TimeSpan = 0
				tickTo := func(t telem.TimeSpan) {
					elapsed = t
					h.Tick(ctx, elapsed)
					h.channelState.ClearReads()
				}

				h.Ingest(100, telem.NewSeriesV[uint8](1))
				tickTo(telem.Millisecond)
				out, _ := h.Flush()
				Expect(
					lastU8(out, 103),
				).To(Equal(uint8(1)), "stage a should activate and write heartbeat")
				Expect(
					out.Get(104).Series,
				).To(BeEmpty(), "done_out must not be written yet")

				tickTo(100 * telem.Millisecond)
				out, _ = h.Flush()
				Expect(
					out.Get(104).Series,
				).To(BeEmpty(), "at 100ms wait must not have fired (below 500ms threshold)")

				h.Ingest(101, telem.NewSeriesV[uint8](1))
				tickTo(101 * telem.Millisecond)
				out, _ = h.Flush()
				Expect(
					out.Get(103).Series,
				).To(BeEmpty(), "after abort, stage a is inactive so heartbeat stops")
				Expect(
					out.Get(104).Series,
				).To(BeEmpty(), "done_out must not fire during detour")

				h.Ingest(102, telem.NewSeriesV[uint8](1))
				tickTo(102 * telem.Millisecond)
				out, _ = h.Flush()
				Expect(
					lastU8(out, 103),
				).To(Equal(uint8(1)), "re-entering stage a should resume the heartbeat")
				Expect(
					out.Get(104).Series,
				).To(BeEmpty(), "done_out must not fire on re-entry tick")

				tickTo(550 * telem.Millisecond)
				out, _ = h.Flush()
				Expect(out.Get(104).Series).To(BeEmpty(),
					"at 550ms cumulative (448ms post-re-entry), wait must NOT have fired; "+
						"if it did, wait did not reset on re-entry (startTime stuck at 1ms → elapsed-startTime=549ms > 500ms threshold)")

				tickTo(602 * telem.Millisecond)
				out, _ = h.Flush()
				Expect(lastU8(out, 104)).To(Equal(uint8(1)),
					"at 602ms cumulative (500ms post-re-entry), wait should have fired after its reset cycle")
			},
		)

		// interval{} cadence restarts when its enclosing stage is re-entered.
		// Threshold math:
		//   fire when = elapsed - lastFired >= period = 100ms
		//   the first usable run anchors lastFired = elapsed - period, so it fires
		//   immediately
		// The probe fires interval once at elapsed=50ms (lastFired becomes
		// 50ms), detours to parked within 10ms, and re-enters at elapsed=60ms
		// — only 10ms past the last fire, well below the 100ms threshold.
		//   If interval reset on re-entry (started = false): it anchors again and
		//   fires immediately on the re-entry tick.
		//   If interval did NOT reset: lastFired = 50ms (stale), elapsed
		//   - lastFired = 10ms < 100ms, no fire.
		// The assertion on the re-entry tick distinguishes the two cases.
		It(
			"interval() cadence restarts when its stage is re-entered",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd":  {types.U8(), 100},
					"abort_cmd":  {types.U8(), 101},
					"resume_cmd": {types.U8(), 102},
					"pulse":      {types.U8(), 103},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    stage a {
				        interval(100ms) -> pulse
				        abort_cmd => parked
				    }
				    stage parked {
				        resume_cmd => a
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				var elapsed telem.TimeSpan = 0
				tickTo := func(t telem.TimeSpan) {
					elapsed = t
					h.Tick(ctx, elapsed)
					h.channelState.ClearReads()
				}

				h.Ingest(100, telem.NewSeriesV[uint8](1))
				tickTo(50 * telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 103)).To(Equal(uint8(1)),
					"interval should fire on the first tick after stage a activates")

				h.Ingest(101, telem.NewSeriesV[uint8](1))
				tickTo(55 * telem.Millisecond)
				_, _ = h.Flush()

				h.Ingest(102, telem.NewSeriesV[uint8](1))
				tickTo(60 * telem.Millisecond)
				out, _ = h.Flush()
				Expect(lastU8(out, 103)).To(Equal(uint8(1)),
					"interval should fire immediately on stage re-entry (reset clears started); "+
						"if it did not fire, lastFired is stale (10ms since last fire < 100ms threshold)")

				tickTo(70 * telem.Millisecond)
				out, _ = h.Flush()
				Expect(out.Get(103).Series).To(BeEmpty(),
					"interval should NOT fire at elapsed=70ms (only 10ms since the re-entry fire)")

				tickTo(160 * telem.Millisecond)
				out, _ = h.Flush()
				Expect(lastU8(out, 103)).To(Equal(uint8(1)),
					"interval should fire at elapsed=160ms (100ms since re-entry fire, reaching the 100ms threshold)")
			},
		)

		// Channel transitions in a newly-activated stage only fire on writes
		// that arrive AFTER activation. Data buffered before the stage
		// becomes active (high-water mark is ahead of that data) is gated
		// out, so a stale safety command sitting in the buffer from a prior
		// run cannot trigger the transition on entry.
		It(
			"Stale channel writes do not fire transitions on stage activation",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"abort_cmd": {types.U8(), 101},
					"running":   {types.U8(), 102},
					"halted":    {types.U8(), 103},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    stage run {
				        1 -> running
				        abort_cmd => halt
				    }
				    stage halt {
				        0 -> running
				        1 -> halted
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				h.Ingest(101, telem.NewSeriesV[uint8](1))

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(lastU8(out, 102)).To(Equal(uint8(1)),
					"stage run should activate and write running=1")
				Expect(out.Get(103).Series).To(BeEmpty(),
					"halt must NOT activate from the stale pre-activation abort_cmd=1 "+
						"(if it did, the abort_cmd read was not gated to post-activation writes)")

				h.Ingest(101, telem.NewSeriesV[uint8](1))
				advance(h, ctx, telem.Millisecond)
				out, _ = h.Flush()
				Expect(lastU8(out, 102)).To(Equal(uint8(0)),
					"halt should now activate and stop running")
				Expect(lastU8(out, 103)).To(Equal(uint8(1)),
					"halt should write halted=1 on the fresh abort_cmd write")
			},
		)

		// When two => transitions in the same stage go truthy on the same
		// tick, the one declared first in the stage body wins. This is how
		// users encode safety priority: put the abort condition before the
		// success condition, and an abort beats a simultaneous success.
		// The reverse entry (success declared first) confirms the winner
		// follows declaration order, not some fixed heuristic.
		DescribeTable("Transition priority follows declaration order",
			func(ctx SpecContext, source string, winKey, loseKey uint32) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd":      {types.U8(), 100},
					"abort_signal":   {types.U8(), 101},
					"success_signal": {types.U8(), 102},
					"valve":          {types.U8(), 103},
					"aborted":        {types.U8(), 104},
					"succeeded":      {types.U8(), 105},
				})
				h := newRuntimeHarness(ctx, source, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Uint8T},
					channels.Digest{Key: 104, DataType: telem.Uint8T},
					channels.Digest{Key: 105, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(lastU8(out, 103)).To(Equal(uint8(1)),
					"stage run should activate and hold valve open")
				Expect(out.Get(104).Series).To(BeEmpty())
				Expect(out.Get(105).Series).To(BeEmpty())

				h.Ingest(101, telem.NewSeriesV[uint8](1))
				h.Ingest(102, telem.NewSeriesV[uint8](1))
				advance(h, ctx, telem.Millisecond)
				out, _ = h.Flush()

				Expect(lastU8(out, winKey)).To(Equal(uint8(1)),
					"declaration-order-first transition should win when both are truthy same tick")
				Expect(out.Get(loseKey).Series).To(BeEmpty(),
					"the loser's target stage must not have activated at all")
				Expect(lastU8(out, 103)).To(Equal(uint8(0)),
					"whichever target activated, run deactivated so valve drops to 0")
			},
			Entry("abort declared first beats success", `
				sequence main() {
				    stage run {
				        1 -> valve
				        abort_signal => abort
				        success_signal => done
				    }
				    stage abort {
				        0 -> valve
				        1 -> aborted
				    }
				    stage done {
				        0 -> valve
				        1 -> succeeded
				    }
				}
				start_cmd => main()`, uint32(104), uint32(105)),
			Entry("success declared first beats abort", `
				sequence main() {
				    stage run {
				        1 -> valve
				        success_signal => done
				        abort_signal => abort
				    }
				    stage abort {
				        0 -> valve
				        1 -> aborted
				    }
				    stage done {
				        0 -> valve
				        1 -> succeeded
				    }
				}
				start_cmd => main()`, uint32(105), uint32(104)),
		)
	})

	Describe("Stateful flow variables", func() {
		It(
			"Folds an unwritten stateful's initial value into flow reads",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"out":       {types.U8(), 101},
					"out2":      {types.U8(), 102},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    x u8 $= 5
				    stage s1 {
				        x -> out
				        x * 2 -> out2
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(5)))
				Expect(lastU8(out, 102)).To(Equal(uint8(10)))
			},
		)

		It("Interpolates an unwritten stateful's initial value", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 100},
				"out":       {types.String(), 101},
			})
			h := newRuntimeHarness(ctx, `
				sequence main() {
				    x u8 $= 5
				    stage s1 {
				        `+`f"x: {x}"`+` -> out
				    }
				}
				start_cmd => main()`, resolver,
				channels.Digest{Key: 100, DataType: telem.Uint8T},
				channels.Digest{Key: 101, DataType: telem.StringT},
			)
			defer h.Close(ctx)

			trigger(h, ctx, 100)
			out, _ := h.Flush()
			Expect(lastString(out, 101)).To(Equal("x: 5"))
		})

		It(
			"Persists a written stateful across stage re-entries",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"out":       {types.U8(), 101},
					"go2":       {types.U8(), 102},
					"go1":       {types.U8(), 103},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    x u8 $= 0
				    stage s1 {
				        x = x + 1
				        x -> out
				        go2 => next
				    }
				    stage s2 {
				        go1 => s1
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(1)))
				trigger(h, ctx, 102)
				trigger(h, ctx, 103)
				out, _ = h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(2)))
			},
		)

		It(
			"Folds an unwritten bool stateful's initial value into flow reads",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"out":       {types.Bool(), 101},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    x bool $= true
				    stage s1 {
				        x -> out
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.BooleanT},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(lastBool(out, 101)).To(BeTrue())
			},
		)

		It(
			"Persists a toggled bool stateful across stage re-entries",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"out":       {types.Bool(), 101},
					"go2":       {types.U8(), 102},
					"go1":       {types.U8(), 103},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    x bool $= false
				    stage s1 {
				        x = not(x)
				        x -> out
				        go2 => s2
				    }
				    stage s2 {
				        go1 => s1
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.BooleanT},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(lastBool(out, 101)).To(BeTrue())
				trigger(h, ctx, 102)
				trigger(h, ctx, 103)
				out, _ = h.Flush()
				Expect(lastBool(out, 101)).To(BeFalse())
			},
		)
	})

	Describe("Computed stateful initializers", func() {
		// drainI64 collects every i64 value flushed to a channel in order.
		drainI64 := func(fr telem.Frame[uint32], key uint32) []int64 {
			series := fr.Get(key)
			out := make([]int64, 0, series.Len())
			for _, ser := range series.Series {
				out = append(out, ser.Unmarshal[int64]()...)
			}
			return out
		}

		It(
			"Reads a computed stateful's initial value in flow reads",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"out":       {types.U8(), 101},
					"out2":      {types.U8(), 102},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    x u8 $= 2 + 3
				    stage s1 {
				        x -> out
				        x * 2 -> out2
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(5)))
				Expect(lastU8(out, 102)).To(Equal(uint8(10)))
			},
		)

		It("Interpolates a computed stateful's initial value", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 100},
				"out":       {types.String(), 101},
			})
			h := newRuntimeHarness(ctx, `
				sequence main() {
				    x u8 $= 2 + 3
				    stage s1 {
				        `+`f"x: {x}"`+` -> out
				    }
				}
				start_cmd => main()`, resolver,
				channels.Digest{Key: 100, DataType: telem.Uint8T},
				channels.Digest{Key: 101, DataType: telem.StringT},
			)
			defer h.Close(ctx)

			trigger(h, ctx, 100)
			out, _ := h.Flush()
			Expect(lastString(out, 101)).To(Equal("x: 5"))
		})

		It(
			"Persists a written computed stateful across stage re-entries",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"out":       {types.U8(), 101},
					"go2":       {types.U8(), 102},
					"go1":       {types.U8(), 103},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    x u8 $= 2 + 3
				    stage s1 {
				        x = x + 1
				        x -> out
				        go2 => next
				    }
				    stage s2 {
				        go1 => s1
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(6)))
				trigger(h, ctx, 102)
				trigger(h, ctx, 103)
				out, _ = h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(7)))
			},
		)

		It(
			"Reads a top-level computed variable in a stateful initializer",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"out":       {types.I64(), 102},
				})
				h := newRuntimeHarness(ctx, `
				x := 2 + 3
				sequence main() {
				    y i64 $= x + 1
				    stage s1 {
				        y -> out
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 102, DataType: telem.Int64T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(drainI64(out, 102)).To(Equal([]int64{6}))
			},
		)

		It(
			"Keeps a computed stateful's first value across stage re-entries",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"rd":        {types.U8(), 101},
					"go2":       {types.U8(), 102},
					"go1":       {types.U8(), 103},
					"out":       {types.I64(), 104},
				})
				h := newRuntimeHarness(ctx, `
				import time
				sequence main() {
				    start $= time.now()
				    stage s1 {
				        rd -> start + 0 -> out
				        go2 => next
				    }
				    stage s2 {
				        go1 => s1
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 104, DataType: telem.Int64T},
				)
				defer h.Close(ctx)

				advance(h, ctx, 10*telem.Millisecond)
				beforeEntry := int64(h.cycleNow)
				trigger(h, ctx, 100)
				trigger(h, ctx, 101)
				out, _ := h.Flush()
				first := drainI64(out, 104)
				Expect(first).To(HaveLen(1))
				Expect(first[0]).To(BeNumerically(">", beforeEntry),
					"the initializer runs on the first entry, not at program start")
				trigger(h, ctx, 102)
				trigger(h, ctx, 103)
				trigger(h, ctx, 101)
				out, _ = h.Flush()
				Expect(drainI64(out, 104)).To(Equal(first),
					"re-entry must keep the first value")
			},
		)

		It(
			"Reads a variable declared before it in a stateful initializer",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"out":       {types.I64(), 102},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    x := 2 + 3
				    y $= x + 1
				    stage s1 {
				        y -> out
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 102, DataType: telem.Int64T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(drainI64(out, 102)).To(Equal([]int64{6}))
			},
		)

		It(
			"Reads a sequence variable in a stage stateful initializer",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"out":       {types.I64(), 102},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    x := 2 + 3
				    stage s1 {
				        y $= x + 1
				        y -> out
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 102, DataType: telem.Int64T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(drainI64(out, 102)).To(Equal([]int64{6}))
			},
		)

		It(
			"Keeps a written stage stateful across stage re-entries",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"out":       {types.I64(), 101},
					"go2":       {types.U8(), 102},
					"go1":       {types.U8(), 103},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    x := 2 + 3
				    stage s1 {
				        y $= x + 1
				        y = y + 1
				        y -> out
				        go2 => next
				    }
				    stage s2 {
				        go1 => s1
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 101, DataType: telem.Int64T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(drainI64(out, 101)).To(Equal([]int64{6, 7}),
					"the reader sees the initial value, then the write")
				trigger(h, ctx, 102)
				trigger(h, ctx, 103)
				out, _ = h.Flush()
				Expect(drainI64(out, 101)).To(Equal([]int64{8}),
					"re-entry must keep the written value, not re-run the initializer")
			},
		)

		It(
			"Reads a sequence stateful in a stage stateful initializer",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"out":       {types.I64(), 102},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    x $= 2 + 3
				    stage s1 {
				        y $= x + 1
				        y -> out
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 102, DataType: telem.Int64T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(drainI64(out, 102)).To(Equal([]int64{6}))
			},
		)

		It(
			"Reads a computed bool stateful's initial value in flow reads",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"out":       {types.Bool(), 101},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    x bool $= 1 > 0
				    stage s1 {
				        x -> out
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.BooleanT},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(lastBool(out, 101)).To(BeTrue())
			},
		)

		It(
			"Persists a toggled computed bool stateful across stage re-entries",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"out":       {types.Bool(), 101},
					"go2":       {types.U8(), 102},
					"go1":       {types.U8(), 103},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    x bool $= 1 < 0
				    stage s1 {
				        x = not(x)
				        x -> out
				        go2 => s2
				    }
				    stage s2 {
				        go1 => s1
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 101, DataType: telem.BooleanT},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(lastBool(out, 101)).To(BeTrue())
				trigger(h, ctx, 102)
				trigger(h, ctx, 103)
				out, _ = h.Flush()
				Expect(lastBool(out, 101)).To(BeFalse())
			},
		)

		// loop runs four timed passes so a 100ms stage re-enters the nested
		// sequence three times.
		loop := func(h *runtimeHarness, ctx SpecContext) {
			GinkgoHelper()
			step := func(now telem.TimeSpan) {
				h.Tick(ctx, now)
				h.channelState.ClearReads()
				h.Tick(ctx, now)
				h.channelState.ClearReads()
			}
			step(0)
			step(100 * telem.Millisecond)
			step(200 * telem.Millisecond)
			step(300 * telem.Millisecond)
		}

		It(
			"Persists an assigned computed stateful across nested sequence re-entries",
			func(ctx SpecContext) {
				resolver := channelSymbols(
					map[string]channelDef{"log": {types.String(), 101}},
				)
				h := newRuntimeHarness(ctx, `import time
				sequence main() {
				    sequence s1 {
				        counter $= 2 + 3
				        counter = counter + 1
				        str(counter) => log
				    }
				    stage s2 {
				        time.wait(100ms) => s1
				    }
				}
				1 => main()`, resolver,
					channels.Digest{Key: 101, DataType: telem.StringT},
				)
				defer h.Close(ctx)

				loop(h, ctx)
				out, _ := h.Flush()
				Expect(drainStrings(out, 101)).To(Equal([]string{"6", "7", "8", "9"}))
			},
		)

		It(
			"Persists an assigned computed stamp across nested sequence re-entries",
			func(ctx SpecContext) {
				resolver := channelSymbols(
					map[string]channelDef{"log": {types.String(), 101}},
				)
				h := newRuntimeHarness(ctx, `import time
				sequence main() {
				    sequence s1 {
				        stamp $= time.now()
				        stamp = stamp + 1
				        f"{stamp}" => log
				    }
				    stage s2 {
				        time.wait(100ms) => s1
				    }
				}
				1 => main()`, resolver,
					channels.Digest{Key: 101, DataType: telem.StringT},
				)
				defer h.Close(ctx)

				loop(h, ctx)
				out, _ := h.Flush()
				got := drainStrings(out, 101)
				Expect(got).To(HaveLen(4))
				first := MustSucceed(strconv.ParseInt(got[0], 10, 64))
				Expect(first).To(BeNumerically(">", 0))
				for i, s := range got {
					Expect(s).To(Equal(strconv.FormatInt(first+int64(i), 10)),
						"each entry must continue from the last assigned stamp")
				}
			},
		)
	})

	Describe("Reactive locals through late declarations", func() {
		// drainOut collects every i64 value flushed to the out channel in order.
		drainOut := func(fr telem.Frame[uint32]) []int64 {
			series := fr.Get(102)
			out := make([]int64, 0, series.Len())
			for _, ser := range series.Series {
				out = append(out, ser.Unmarshal[int64]()...)
			}
			return out
		}
		resolver := channelSymbols(map[string]channelDef{
			"raw": {types.I64(), 100},
			"out": {types.I64(), 102},
		})
		digests := []channels.Digest{
			{Key: 100, DataType: telem.Int64T},
			{Key: 102, DataType: telem.Int64T},
		}

		It(
			"Follows a channel read through a later-declared function",
			func(ctx SpecContext) {
				h := newRuntimeHarness(ctx, `
				x := rd() + 1
				x -> out
				func rd() i64 {
				    return raw * 2
				}`, resolver, digests...)
				defer h.Close(ctx)

				h.Ingest(100, telem.NewSeriesV[int64](1))
				advance(h, ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(drainOut(out)).To(Equal([]int64{3}))
				for range 5 {
					advance(h, ctx, telem.Millisecond)
				}
				out, _ = h.Flush()
				Expect(drainOut(out)).To(BeEmpty(), "no new data, no new write")
				h.Ingest(100, telem.NewSeriesV[int64](2))
				advance(h, ctx, telem.Millisecond)
				out, _ = h.Flush()
				Expect(drainOut(out)).To(Equal([]int64{5}))
			},
		)

		It(
			"Derives a reactive local from another without an entry value",
			func(ctx SpecContext) {
				h := newRuntimeHarness(ctx, `
				s := raw * 2
				z := s + 1
				z -> out`, resolver, digests...)
				defer h.Close(ctx)

				advance(h, ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(drainOut(out)).To(BeEmpty(), "no sample yet, no write")
				h.Ingest(100, telem.NewSeriesV[int64](1))
				advance(h, ctx, telem.Millisecond)
				out, _ = h.Flush()
				Expect(drainOut(out)).To(Equal([]int64{3}))
			},
		)
	})

	Describe("Computed STL inputs", func() {
		// drainI64 collects every i64 value flushed to a channel in order.
		drainI64 := func(fr telem.Frame[uint32], key uint32) []int64 {
			series := fr.Get(key)
			out := make([]int64, 0, series.Len())
			for _, ser := range series.Series {
				out = append(out, ser.Unmarshal[int64]()...)
			}
			return out
		}
		resolver := channelSymbols(map[string]channelDef{
			"raw": {types.I64(), 100},
			"log": {types.String(), 101},
			"out": {types.I64(), 102},
		})
		digests := []channels.Digest{
			{Key: 100, DataType: telem.Int64T},
			{Key: 101, DataType: telem.StringT},
			{Key: 102, DataType: telem.Int64T},
		}
		// ingestEach feeds raw one value per cycle and returns everything out emits.
		ingestEach := func(ctx SpecContext, h *runtimeHarness, values ...int64) []int64 {
			GinkgoHelper()
			got := make([]int64, 0, len(values))
			for _, v := range values {
				h.Ingest(100, telem.NewSeriesV[int64](v))
				advance(h, ctx, telem.Millisecond)
				out, _ := h.Flush()
				got = append(got, drainI64(out, 102)...)
			}
			return got
		}
		logsOf := func(ctx SpecContext, h *runtimeHarness, triggers int) []string {
			logged := make([]string, 0, triggers)
			for i := range triggers {
				h.Ingest(100, telem.NewSeriesV[int64](1))
				advance(h, ctx, telem.TimeSpan(i+1)*telem.Millisecond)
				out, _ := h.Flush()
				logged = append(logged, drainStrings(out, 101)...)
			}
			return logged
		}
		lastLog := func(ctx SpecContext, h *runtimeHarness) string {
			GinkgoHelper()
			logged := logsOf(ctx, h, 5)
			Expect(logged).ToNot(BeEmpty())
			return logged[len(logged)-1]
		}
		expectWaitOf20ms := func(ctx SpecContext, h *runtimeHarness) {
			GinkgoHelper()
			advance(h, ctx, telem.Millisecond)
			advance(h, ctx, 12*telem.Millisecond)
			out, _ := h.Flush()
			Expect(drainStrings(out, 101)).To(BeEmpty(), "13 ms is short of 20 ms")
			advance(h, ctx, 30*telem.Millisecond)
			advance(h, ctx, 30*telem.Millisecond)
			out, _ = h.Flush()
			Expect(drainStrings(out, 101)).To(Equal([]string{"done"}))
		}

		It("Applies a computed count to a window average", func(ctx SpecContext) {
			h := newRuntimeHarness(ctx, `
				import math
				raw -> math.avg(count=1 + 1) -> out`, resolver, digests...)
			defer h.Close(ctx)
			Expect(ingestEach(ctx, h, 2, 4, 6, 8)).To(Equal([]int64{2, 3, 6, 7}))
		})

		It("Applies a computed count to a window min", func(ctx SpecContext) {
			h := newRuntimeHarness(ctx, `
				import math
				raw -> math.min(count=1 + 1) -> out`, resolver, digests...)
			defer h.Close(ctx)
			Expect(ingestEach(ctx, h, 5, 3, 4, 1)).To(Equal([]int64{5, 3, 4, 1}))
		})

		It("Waits for a computed duration", func(ctx SpecContext) {
			h := newRuntimeHarness(ctx, `
				import time
				sequence main() {
				    sequence pause {
				        time.wait(duration=10ms + 10ms)
				    }
				    "done" -> log
				}
				1 => main()`, resolver, digests...)
			defer h.Close(ctx)
			expectWaitOf20ms(ctx, h)
		})

		It("Waits for a duration held in a computed variable", func(ctx SpecContext) {
			h := newRuntimeHarness(ctx, `
				import time
				d := i64 ns(10ms * 2)
				sequence main() {
				    sequence pause {
				        time.wait(duration=d)
				    }
				    "done" -> log
				}
				1 => main()`, resolver, digests...)
			defer h.Close(ctx)
			expectWaitOf20ms(ctx, h)
		})

		It("Waits for a duration held in a computed variable in another unit", func(
			ctx SpecContext,
		) {
			h := newRuntimeHarness(ctx, `
				import time
				d := 10ms * 2
				sequence main() {
				    sequence pause {
				        time.wait(duration=d)
				    }
				    "done" -> log
				}
				1 => main()`, resolver, digests...)
			defer h.Close(ctx)
			expectWaitOf20ms(ctx, h)
		})

		DescribeTable("Waits for the period of a rate",
			func(ctx SpecContext, declarations, duration string) {
				h := newRuntimeHarness(ctx, `
				import time
				`+declarations+`
				sequence main() {
				    sequence pause {
				        time.wait(duration=`+duration+`)
				    }
				    "done" -> log
				}
				1 => main()`, resolver, digests...)
				defer h.Close(ctx)
				expectWaitOf20ms(ctx, h)
			},
			Entry("a cast of a literal", "", "i64 ns(50hz)"),
			Entry("a cast of a sum of rates", "", "i64 ns(25hz + 25hz)"),
			Entry("a cast of a variable", "r := 50hz", "i64 ns(r)"),
			Entry("a cast of a float rate", "r := 0.05khz", "i64 ns(r)"),
			Entry("a variable that is a time span", "d i64 ns := 50hz", "d"),
			Entry("the result of a function",
				"func period(r i64 hz) i64 ns {\nreturn r\n}", "period(50hz)"),
			Entry("a variable in a function",
				"func period() i64 ns {\nd i64 ns := 50hz\nreturn d\n}", "period()"),
			Entry("an assignment in a function",
				"func period(r i64 hz) i64 ns {\nd i64 ns := 0ns\nd = r\nreturn d\n}",
				"period(50hz)"),
			Entry("a compound sum in a function",
				"func period(r i64 hz) i64 ns {\nd i64 ns := 0ns\nd += r\nreturn d\n}",
				"period(50hz)"),
		)

		// expectWaitOf checks that "done" is logged after span and not before it.
		expectWaitOf := func(ctx SpecContext, h *runtimeHarness, span telem.TimeSpan) {
			GinkgoHelper()
			unit := span / 20
			advance(h, ctx, unit)
			advance(h, ctx, 12*unit)
			out, _ := h.Flush()
			Expect(drainStrings(out, 101)).To(BeEmpty(), "short of the duration")
			advance(h, ctx, 30*unit)
			advance(h, ctx, 30*unit)
			out, _ = h.Flush()
			Expect(drainStrings(out, 101)).To(Equal([]string{"done"}))
		}
		spans := []TableEntry{
			Entry("nanoseconds", `20000000ns`, 20*telem.Millisecond),
			Entry("microseconds", `20000us`, 20*telem.Millisecond),
			Entry("milliseconds", `20ms`, 20*telem.Millisecond),
			Entry("seconds", `2s`, 2*telem.Second),
			Entry("minutes", `1min`, telem.Minute),
			Entry("typed nanoseconds", `i64 ns := 2s`, 2*telem.Second),
			Entry("typed seconds", `i64 s := 2s`, 2*telem.Second),
			Entry("typed seconds from milliseconds", `i64 s := 2000ms`, 2*telem.Second),
			Entry(
				"typed seconds from a number with no unit",
				`i64 s := 2`,
				2*telem.Second,
			),
			Entry(
				"typed nanoseconds from a number with no unit",
				`i64 ns := 2000000000`,
				2*telem.Second,
			),
			Entry("a cast", `:= i64 ms(2s)`, 2*telem.Second),
		}
		// declare builds the declaration of d from a literal or a type with a literal.
		declare := func(entry string) string {
			if strings.Contains(entry, ":=") {
				return "d " + entry
			}
			return "d := " + entry
		}

		DescribeTable("Waits for a duration held in a top-level variable",
			func(ctx SpecContext, entry string, span telem.TimeSpan) {
				h := newRuntimeHarness(ctx, `
				import time
				`+declare(entry)+`
				sequence main() {
				    sequence pause {
				        time.wait(duration=d)
				    }
				    "done" -> log
				}
				1 => main()`, resolver, digests...)
				defer h.Close(ctx)
				expectWaitOf(ctx, h, span)
			},
			spans,
		)

		DescribeTable("Waits for a duration held in a sequence variable",
			func(ctx SpecContext, entry string, span telem.TimeSpan) {
				h := newRuntimeHarness(ctx, `
				import time
				sequence main() {
				    `+declare(entry)+`
				    sequence pause {
				        time.wait(duration=d)
				    }
				    "done" -> log
				}
				1 => main()`, resolver, digests...)
				defer h.Close(ctx)
				expectWaitOf(ctx, h, span)
			},
			spans,
		)

		DescribeTable("Fires an interval at a period held in a variable",
			func(ctx SpecContext, entry string, period telem.TimeSpan) {
				h := newRuntimeHarness(ctx, `
				import time
				`+declare(entry)+`
				stage main() {
				    x u8 := 3
				    time.interval(period=d) -> `+`f"v={x}"`+` -> log
				}
				1 => main()`, resolver, digests...)
				defer h.Close(ctx)
				for elapsed := telem.TimeSpan(0); elapsed <= 5*period/2; elapsed += period / 4 {
					advance(h, ctx, elapsed)
				}
				out, _ := h.Flush()
				Expect(
					countOf(out, 101, "v=3"),
				).To(Equal(3), "fires at 0, 1, and 2 periods")
			},
			spans,
		)

		It("Fires an interval at the period of a reassigned variable", func(
			ctx SpecContext,
		) {
			h := newRuntimeHarness(ctx, `
				import time
				stage main() {
				    d := 2s
				    time.interval(d) -> "tick" -> log
				    raw => sequence {
				        1s -> d
				    }
				}
				1 => main()`, resolver, digests...)
			defer h.Close(ctx)
			// ticksUntil advances in quarter seconds to end and returns the fire times.
			elapsed := telem.TimeSpan(0)
			ticksUntil := func(end telem.TimeSpan) []telem.TimeSpan {
				var fires []telem.TimeSpan
				for ; elapsed <= end; elapsed += 250 * telem.Millisecond {
					advance(h, ctx, elapsed)
					out, _ := h.Flush()
					for range drainStrings(out, 101) {
						fires = append(fires, elapsed)
					}
				}
				return fires
			}
			Expect(ticksUntil(5 * telem.Second)).To(Equal([]telem.TimeSpan{
				0, 2 * telem.Second, 4 * telem.Second,
			}))
			h.Ingest(100, telem.NewSeriesV[int64](1))
			// The 1 s period is overdue at the write, so the interval fires at once.
			Expect(ticksUntil(9 * telem.Second)).To(Equal([]telem.TimeSpan{
				5250 * telem.Millisecond,
				6 * telem.Second,
				7 * telem.Second,
				8 * telem.Second,
				9 * telem.Second,
			}))
		})

		It("Waits for the duration of a reassigned variable", func(ctx SpecContext) {
			h := newRuntimeHarness(ctx, `
				import time
				sequence main() {
				    d := 60000ms
				    stage shorten {
				        20ms -> d
				        d < 1000 => next
				    }
				    sequence pause {
				        time.wait(duration=d)
				    }
				    "done" -> log
				}
				1 => main()`, resolver, digests...)
			defer h.Close(ctx)
			advance(h, ctx, telem.Millisecond)
			advance(h, ctx, 2*telem.Millisecond)
			expectWaitOf(ctx, h, 20*telem.Millisecond)
		})

		pause := "sequence pause {\ntime.wait(duration=d)\n}\n\"done\" -> log"
		DescribeTable("Waits for the 1 s that a variable of 1500 ms typed in s holds",
			func(ctx SpecContext, top, body string) {
				h := newRuntimeHarness(ctx, "import time\n"+top+
					"\nsequence main() {\n"+body+"\n}\n1 => main()", resolver, digests...)
				defer h.Close(ctx)
				advance(h, ctx, telem.Millisecond)
				advance(h, ctx, 2*telem.Millisecond)
				advance(h, ctx, 900*telem.Millisecond)
				out, _ := h.Flush()
				Expect(drainStrings(out, 101)).To(BeEmpty(), "short of 1 s")
				advance(h, ctx, 1300*telem.Millisecond)
				advance(h, ctx, 1300*telem.Millisecond)
				out, _ = h.Flush()
				Expect(drainStrings(out, 101)).To(Equal([]string{"done"}))
			},
			Entry("at the top level", "d i64 s := 1500ms", pause),
			Entry("in a sequence", "", "d i64 s := 1500ms\n"+pause),
			Entry("that a later stage writes", "",
				"d i64 s := 1500ms\n"+pause+"\nstage later {\n5000ms -> d\n}"),
		)

		It("Waits for a duration written to a variable typed in another unit", func(
			ctx SpecContext,
		) {
			h := newRuntimeHarness(ctx, `
				import time
				sequence main() {
				    d i64 s := 1500ms
				    stage lengthen {
				        d = 5000ms
				        d > 1 => next
				    }
				    sequence pause {
				        time.wait(duration=d)
				    }
				    "done" -> log
				}
				1 => main()`, resolver, digests...)
			defer h.Close(ctx)
			advance(h, ctx, telem.Millisecond)
			advance(h, ctx, 2*telem.Millisecond)
			expectWaitOf(ctx, h, 5*telem.Second)
		})

		DescribeTable("Converts a variable written to a variable of another unit",
			func(ctx SpecContext, write, expected string) {
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    d := 1min
				    other := 120s
				    typed i64 ms := 2min
				    p := 1.0bar
				    p_kpa := 250.0kPa
				    stage write {
				        `+write+`
				        raw -> `+`f"d={d} other={other} typed={typed} p={p}"`+` -> log
				    }
				}
				1 => main()`, resolver, digests...)
				defer h.Close(ctx)
				Expect(lastLog(ctx, h)).To(Equal(expected))
			},
			Entry("a literal", `120s -> d`, "d=2 other=120 typed=120000 p=1"),
			Entry("a flow to a larger unit",
				`other -> d`, "d=2 other=120 typed=120000 p=1"),
			Entry("an assignment to a larger unit",
				`d = other`, "d=2 other=120 typed=120000 p=1"),
			Entry("a flow to a smaller unit",
				`d -> other`, "d=1 other=60 typed=120000 p=1"),
			Entry("an assignment to a smaller unit",
				`other = d`, "d=1 other=60 typed=120000 p=1"),
			Entry("a source that is assigned again",
				"180s -> other\nother -> d", "d=3 other=180 typed=120000 p=1"),
			Entry("an integer that truncates",
				"90s -> other\nother -> d", "d=1 other=90 typed=120000 p=1"),
			Entry("a typed source",
				`typed -> d`, "d=2 other=120 typed=120000 p=1"),
			Entry("a typed target",
				`d -> typed`, "d=1 other=120 typed=60000 p=1"),
			Entry("a float flow",
				`p_kpa -> p`, "d=1 other=120 typed=120000 p=2.5"),
			Entry("a float assignment",
				`p = p_kpa`, "d=1 other=120 typed=120000 p=2.5"),
		)

		casts := []TableEntry{
			Entry("a cast with no unit of a unit literal", `i64 ms := i64(5s)`, "d=5"),
			Entry("a cast with a unit of a number", `i64 ms := i64 s(5)`, "d=5000"),
			Entry("a cast that truncates", `i64 ms := i64 s(1500ms)`, "d=1000"),
			Entry("a cast in the unit of the variable", `:= i64 ms(5s)`, "d=5000"),
			Entry(
				"a float cast with a unit of a number",
				`f64 ms := f64 s(1.5)`,
				"d=1500",
			),
		}

		DescribeTable("Gives a sequence variable the value of a cast of a literal",
			func(ctx SpecContext, entry, expected string) {
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    d `+entry+`
				    stage write {
				        raw -> `+`f"d={d}"`+` -> log
				    }
				}
				1 => main()`, resolver, digests...)
				defer h.Close(ctx)
				Expect(lastLog(ctx, h)).To(Equal(expected))
			},
			casts,
		)

		DescribeTable("Gives a function variable the value of a cast of a literal",
			func(ctx SpecContext, entry, expected string) {
				kind := strings.Fields(strings.TrimPrefix(entry, ":= "))[0]
				h := newRuntimeHarness(ctx, `
				func body() `+kind+` ms {
				    d `+entry+`
				    return d
				}
				sequence main() {
				    d `+kind+` ms := 0ms
				    stage write {
				        raw -> body() -> d
				        raw -> `+`f"d={d}"`+` -> log
				    }
				}
				1 => main()`, resolver, digests...)
				defer h.Close(ctx)
				Expect(lastLog(ctx, h)).To(Equal(expected))
			},
			casts,
		)

		DescribeTable("Gives a variable the value of an assigned cast of a literal",
			func(ctx SpecContext, write, expected string) {
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    d i64 ms := 0ms
				    stage write {
				        `+write+`
				        raw -> `+`f"d={d}"`+` -> log
				    }
				}
				1 => main()`, resolver, digests...)
				defer h.Close(ctx)
				Expect(lastLog(ctx, h)).To(Equal(expected))
			},
			Entry("a cast with no unit of a unit literal", `d = i64(5s)`, "d=5"),
			Entry("a cast with a unit of a number", `d = i64 s(5)`, "d=5000"),
			Entry("a cast that truncates", `d = i64 s(1500ms)`, "d=1000"),
		)

		DescribeTable("Gives a calculation of a number and a unit value its unit",
			func(ctx SpecContext, calculation, expected string) {
				h := newRuntimeHarness(ctx, `
				func body() i64 ms {
				    t := 2s
				    x i64 ms := `+calculation+`
				    return x
				}
				sequence main() {
				    t := 2s
				    x i64 ms := 0ms
				    y i64 ms := 0ms
				    stage write {
				        x = `+calculation+`
				        raw -> body() -> y
				        raw -> `+`f"x={x} y={y}"`+` -> log
				    }
				}
				1 => main()`, resolver, digests...)
				defer h.Close(ctx)
				Expect(lastLog(ctx, h)).To(Equal(expected))
			},
			Entry("a number divided by a unit value has no unit", `10 / t`, "x=5 y=5"),
			Entry("a unit value divided by a number", `t / 2`, "x=1000 y=1000"),
			Entry("a number times a unit value", `3 * t`, "x=6000 y=6000"),
		)

		DescribeTable(
			"Gives a compound product or quotient the value of its calculation",
			func(ctx SpecContext, declaration, op, value, expected string) {
				h := newRuntimeHarness(ctx, `
				func compound() i64 {
				    x `+declaration+`
				    t := 120s
				    x `+op+`= `+value+`
				    return i64(x)
				}
				func plain() i64 {
				    x `+declaration+`
				    t := 120s
				    x = x `+op+` `+value+`
				    return i64(x)
				}
				sequence main() {
				    a := 0
				    b := 0
				    stage write {
				        raw -> compound() -> a
				        raw -> plain() -> b
				        raw -> `+`f"a={a} b={b}"`+` -> log
				    }
				}
				1 => main()`, resolver, digests...)
				defer h.Close(ctx)
				Expect(lastLog(ctx, h)).To(Equal(expected))
			},
			Entry(
				"a number divided by a unit value",
				`i64 := 240`,
				"/",
				"t",
				"a=2 b=2",
			),
			Entry("a larger unit divided by a smaller unit",
				`i64 min := 4min`, "/", "t", "a=2 b=2"),
			Entry("a larger unit times a smaller unit",
				`i64 min := 4min`, "*", "t", "a=28800 b=28800"),
			Entry("a smaller unit divided by a larger unit",
				`i64 ms := 240000ms`, "/", "t", "a=2 b=2"),
			Entry(
				"a unit value divided by a number",
				`i64 min := 4min`,
				"/",
				"2",
				"a=2 b=2",
			),
			Entry(
				"a unit value times a number",
				`i64 min := 4min`,
				"*",
				"2",
				"a=8 b=8",
			),
			Entry(
				"a value of another dimension",
				`i64 psi := 4psi`,
				"*",
				"t",
				"a=480 b=480",
			),
		)

		DescribeTable(
			"Keeps an integer exact for a factor that is not exact in a float",
			func(ctx SpecContext, write, expected string) {
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    fine i64 nm := 0nm
				    coarse i64 um := 3um
				    stage write {
				        `+write+`
				        raw -> `+`f"fine={fine} coarse={coarse}"`+` -> log
				    }
				}
				1 => main()`, resolver, digests...)
				defer h.Close(ctx)
				Expect(lastLog(ctx, h)).To(Equal(expected))
			},
			Entry("to a smaller unit", `coarse -> fine`, "fine=3000 coarse=3"),
			Entry("to a larger unit",
				"7000nm -> fine\nfine -> coarse", "fine=7000 coarse=7"),
		)

		DescribeTable("Converts a variable in a unit that is not a time",
			func(ctx SpecContext, declarations, expected string) {
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    `+declarations+`
				    stage write {
				        src -> dst
				        raw -> `+`f"src={src} dst={dst}"`+` -> log
				    }
				}
				1 => main()`, resolver, digests...)
				defer h.Close(ctx)
				Expect(lastLog(ctx, h)).To(Equal(expected))
			},
			Entry("an integer pressure by a factor below one",
				"src i64 psi := 100psi\ndst i64 bar := 0bar", "src=100 dst=6"),
			Entry("an integer pressure by a factor that is not whole",
				"src i64 bar := 7bar\ndst i64 psi := 0psi", "src=7 dst=101"),
			Entry("a float voltage",
				"src := 2500.0mV\ndst := 0.0V", "src=2500 dst=2.5"),
			Entry("a 32-bit float",
				"src f32 bar := 1.5bar\ndst f32 kPa := 0.0kPa", "src=1.5 dst=150"),
			Entry("a 32-bit integer to a smaller unit",
				"src i32 V := 3V\ndst i32 mV := 0mV", "src=3 dst=3000"),
			Entry("a 32-bit integer to a larger unit",
				"src i32 mV := 7000mV\ndst i32 V := 0V", "src=7000 dst=7"),
		)

		DescribeTable("Converts the first value of a stateful variable to its unit",
			func(ctx SpecContext, from, to, value, zero, expected string) {
				h := newRuntimeHarness(ctx, `
				func body(x `+from+`) `+to+` {
				    held `+to+` $= x
				    return held
				}
				sequence main() {
				    src := `+value+`
				    d `+to+` := `+zero+`
				    stage write {
				        raw -> body(x=src) -> d
				        raw -> `+`f"d={d}"`+` -> log
				    }
				}
				1 => main()`, resolver, digests...)
				defer h.Close(ctx)
				Expect(lastLog(ctx, h)).To(Equal(expected))
			},
			Entry("an integer in a larger unit",
				"i64 s", "i64 ms", "2s", "0ms", "d=2000"),
			Entry("an integer in a smaller unit",
				"i64 ms", "i64 s", "5000ms", "0s", "d=5"),
			Entry("a float", "f64 kPa", "f64 bar", "250.0kPa", "0.0bar", "d=2.5"),
		)

		It("Converts the first value of a stateful sequence variable to its unit", func(
			ctx SpecContext,
		) {
			h := newRuntimeHarness(ctx, `
			sequence main() {
			    src := 2s
			    held i64 ms $= src
			    calc i64 ms $= src * 2
			    stage write {
			        raw -> `+`f"held={held} calc={calc}"`+` -> log
			    }
			}
			1 => main()`, resolver, digests...)
			defer h.Close(ctx)
			Expect(lastLog(ctx, h)).To(Equal("held=2000 calc=4000"))
		})

		DescribeTable("Converts a variable written to a variable of another kind",
			func(
				ctx SpecContext,
				declarations string,
				sink types.Type,
				dataType telem.DataType,
				expected string,
			) {
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    `+declarations+`
				    stage write {
				        src -> dst
				        dst -> sink
				        raw -> `+`f"src={src} dst={dst}"`+` -> log
				    }
				}
				1 => main()`,
					channelSymbols(map[string]channelDef{
						"raw":  {types.I64(), 100},
						"log":  {types.String(), 101},
						"sink": {sink, 103},
					}),
					channels.Digest{Key: 100, DataType: telem.Int64T},
					channels.Digest{Key: 101, DataType: telem.StringT},
					channels.Digest{Key: 103, DataType: dataType},
				)
				defer h.Close(ctx)
				Expect(lastLog(ctx, h)).To(Equal(expected))
			},
			Entry("a 64-bit float to a 32-bit float",
				"src := 250.0kPa\ndst := 1.0bar",
				types.F32(), telem.Float32T, "src=250 dst=2.5"),
			Entry("a 64-bit integer to a 32-bit integer",
				"src := 120s\ndst := 1min",
				types.I32(), telem.Int32T, "src=120 dst=2"),
		)

		DescribeTable("Passes a reassigned variable to a function on every trigger",
			func(ctx SpecContext, declaration string) {
				h := newRuntimeHarness(ctx, `
				func show(x i64 ns) str {
				    return `+`f"x={x}"`+`
				}
				sequence main() {
				    `+declaration+`
				    stage write {
				        6s -> d
				        raw -> show(x=d) -> log
				    }
				}
				1 => main()`, resolver, digests...)
				defer h.Close(ctx)
				// The first cycle starts the sequence, and each later trigger logs.
				Expect(logsOf(ctx, h, 4)).To(Equal([]string{
					"x=6000000000", "x=6000000000", "x=6000000000",
				}))
			},
			Entry("in the unit of the input", `d i64 ns := 5s`),
			Entry("in another unit", `d := 5s`),
			Entry("in a typed unit", `d i64 ms := 5s`),
		)

		DescribeTable(
			"Gives a function input a literal and a variable in the same way",
			func(ctx SpecContext, param, arg, expected string) {
				h := newRuntimeHarness(ctx, `
				p := 14.7psi
				func show(x `+param+`) str {
				    return `+`f"{x}"`+`
				}
				raw -> show(x=`+arg+`) -> log`, resolver, digests...)
				defer h.Close(ctx)
				h.Ingest(100, telem.NewSeriesV[int64](1))
				advance(h, ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(drainStrings(out, 101)).To(Equal([]string{expected}))
			},
			Entry("a literal in the same unit", `f64 psi`, `14.7psi`, "14.7"),
			Entry("a variable in the same unit", `f64 psi`, `p`, "14.7"),
			Entry(
				"a literal in another unit",
				`f64 bar`,
				`14.7psi`,
				"1.013529322095749",
			),
			Entry("a variable in another unit", `f64 bar`, `p`, "1.013529322095749"),
		)

		DescribeTable("Holds a value as the number in its unit in a calculation",
			func(ctx SpecContext, funcs, write, expected string) {
				h := newRuntimeHarness(ctx, funcs+`
				sequence main() {
				    a i64 s := 2s
				    b i64 ms := 1ms
				    c i64 s := 0s
				    n i64 := 0
				    p f64 psi := 1.0psi
				    plain f64 := 400.0
				    stage write {
				        `+write+`
				        raw -> `+`f"b={b} c={c} n={n} p={p}"`+` -> log
				    }
				}
				1 => main()`, resolver, digests...)
				defer h.Close(ctx)
				Expect(lastLog(ctx, h)).To(Equal(expected))
			},
			Entry("a unit literal that a function returns",
				"func f(x i64 s) i64 ms {\nreturn 5ms\n}",
				`b = f(a)`, "b=5 c=0 n=0 p=1"),
			Entry("a unit literal that a function returns to a flow",
				"func f(x i64 s) i64 ms {\nreturn 5ms\n}",
				`raw -> f(x=a) -> b`, "b=5 c=0 n=0 p=1"),
			Entry("a float unit literal",
				"func f() f64 psi {\nreturn 0.1psi\n}",
				`p = f()`, "b=1 c=0 n=0 p=0.1"),
			Entry("a local variable",
				"func f(x i64 s) i64 ms {\nt := 5ms\nreturn t\n}",
				`b = f(a)`, "b=5 c=0 n=0 p=1"),
			Entry("a sum with a literal in the same unit",
				"func f(x i64 s) i64 s {\nreturn x + 1s\n}",
				`c = f(a)`, "b=1 c=3 n=0 p=1"),
			Entry("a sum with a literal in a smaller unit",
				"func f(x i64 s) i64 ms {\nreturn x + 500ms\n}",
				`b = f(a)`, "b=2500 c=0 n=0 p=1"),
			Entry("a sum with a literal in a larger unit",
				"func f(x i64 ms) i64 ms {\nreturn x + 1s\n}",
				`b = f(b)`, "b=1001 c=0 n=0 p=1"),
			Entry("a sum of two variables in different units",
				"func f(x i64 s, y i64 ms) i64 ms {\nreturn x + y\n}",
				`b = f(a, b)`, "b=2001 c=0 n=0 p=1"),
			Entry("a result that converts to the unit of the function",
				"func f(x i64 s) i64 ms {\nreturn x + 1s\n}",
				`b = f(a)`, "b=3000 c=0 n=0 p=1"),
			Entry("a declaration that converts",
				"func f(x i64 s) i64 ms {\ny i64 ms := x\nreturn y\n}",
				`b = f(a)`, "b=2000 c=0 n=0 p=1"),
			Entry("an argument that converts",
				"func g(y i64 ms) i64 ms {\nreturn y\n}\n"+
					"func f(x i64 s) i64 ms {\nreturn g(x)\n}",
				`b = f(a)`, "b=2000 c=0 n=0 p=1"),
			Entry("a comparison between units",
				"func f(x i64 s) i64 {\nif x > 1500ms {\nreturn 1\n}\nreturn 0\n}",
				`n = f(a)`, "b=1 c=0 n=1 p=1"),
			Entry("a comparison of a number with no unit",
				"func f(v f64) i64 {\nif v > 300psi {\nreturn 1\n}\nreturn 0\n}",
				`n = f(plain)`, "b=1 c=0 n=1 p=1"),
			Entry("a quotient of two unit values",
				"func f(x i64 s) i64 {\nreturn x / 500ms\n}",
				`n = f(a)`, "b=1 c=0 n=4 p=1"),
			Entry("a product with a number with no unit",
				"func f(x i64 s) i64 s {\nreturn x * 60\n}",
				`c = f(a)`, "b=1 c=120 n=0 p=1"),
			Entry(
				"a narrow integer",
				"func f() i64 {\nx i32 s := 3s\nif x > 2500ms {\nreturn 1\n}\nreturn 0\n}",
				`n = f()`,
				"b=1 c=0 n=1 p=1",
			),
			Entry(
				"an integer in a unit that is not a whole base value",
				"func f() i64 {\nx i64 psi := 5psi\nif x > 4psi {\nreturn 1\n}\nreturn 0\n}",
				`n = f()`,
				"b=1 c=0 n=1 p=1",
			),
			Entry(
				"a series plus a value in a smaller unit",
				"func f(x i64 ms) i64 ms {\nxs := [1s, 2s]\nys := xs + x\nreturn ys[0]\n}",
				`b = f(b)`,
				"b=1001 c=0 n=0 p=1",
			),
			Entry(
				"a value plus a series in a larger unit",
				"func f(x i64 ms) i64 ms {\nxs := [1s, 2s]\nys := x + xs\nreturn ys[1]\n}",
				`b = f(b)`,
				"b=2001 c=0 n=0 p=1",
			),
			Entry("a literal sum declared in a larger unit",
				"func f() i64 s {\nx i64 s := 1500ms + 500ms\nreturn x\n}",
				`c = f()`, "b=1 c=2 n=0 p=1"),
			Entry("a literal sum assigned to a larger unit",
				"func f() i64 s {\nx i64 s := 0s\nx = 1500ms + 500ms\nreturn x\n}",
				`c = f()`, "b=1 c=2 n=0 p=1"),
			Entry("a literal sum added to a larger unit",
				"func f() i64 s {\nx i64 s := 1s\nx += 1500ms + 500ms\nreturn x\n}",
				`c = f()`, "b=1 c=3 n=0 p=1"),
			Entry("a literal sum as an argument in a larger unit",
				"func g(y i64 s) i64 s {\nreturn y\n}\n"+
					"func f() i64 s {\nreturn g(1500ms + 500ms)\n}",
				`c = f()`, "b=1 c=2 n=0 p=1"),
			Entry("a computed variable as a function input in another unit",
				"func f(x i64 ms) i64 ms {\nreturn x\n}",
				"d := raw * 2s\nraw -> f(x=d) -> b", "b=2000 c=0 n=0 p=1"),
			Entry("a variable computed from a variable as a function input",
				"func f(x i64 ms) i64 ms {\nreturn x\n}",
				"d := a * 2\nraw -> f(x=d) -> b", "b=4000 c=0 n=0 p=1"),
			Entry("a series literal with elements in two units",
				"func f() i64 ms {\nxs := [1s, 500ms]\nreturn xs[0] + xs[1]\n}",
				`b = f()`, "b=1500 c=0 n=0 p=1"),
			Entry(
				"a series literal with variables in two units",
				"func f(x i64 s, y i64 ms) i64 ms {\nxs := [y, x]\nreturn xs[0] + xs[1]\n}",
				`b = f(a, b)`,
				"b=2001 c=0 n=0 p=1",
			),
			Entry("a series literal with a variable declared in another unit",
				"func f(x i64 s) i64 ms {\nxs series i64 ms := [x, 1s]\n"+
					"return xs[0] + xs[1]\n}",
				`b = f(a)`, "b=3000 c=0 n=0 p=1"),
			Entry("an integer literal by a factor that is not whole",
				"func f() i64 {\ny i64 Pa := 5psi\nif y == 34473Pa {\nreturn 1\n}\n"+
					"return 0\n}",
				`n = f()`, "b=1 c=0 n=1 p=1"),
			Entry(
				"a series element assigned a value in another unit",
				"func f(x i64 s) i64 ms {\nys := [1ms, 2ms]\nys[0] = x\nreturn ys[0]\n}",
				`b = f(a)`,
				"b=2000 c=0 n=0 p=1",
			),
			Entry("a series added a value in another unit",
				"func f(x i64 s) i64 ms {\nys := [1ms, 2ms]\nys += x\nreturn ys[1]\n}",
				`b = f(a)`, "b=2002 c=0 n=0 p=1"),
			Entry("an assigned literal in another unit",
				"", `c = 3000ms`, "b=1 c=3 n=0 p=1"),
			Entry("a flow calculation assigned to a smaller unit",
				"", `b = a * 60`, "b=120000 c=0 n=0 p=1"),
			Entry("a flow calculation written to a smaller unit",
				"", `a * 60 -> b`, "b=120000 c=0 n=0 p=1"),
			Entry("a flow calculation assigned to a larger unit",
				"", `c = b + 2999ms`, "b=1 c=3 n=0 p=1"),
			Entry("a call result assigned to another unit",
				"func f(x i64 s) i64 s {\nreturn x\n}",
				`b = f(a)`, "b=2000 c=0 n=0 p=1"),
			Entry("a function flow written to another unit",
				"func f(x i64 s) i64 s {\nreturn x\n}",
				`raw -> f(x=a) -> b`, "b=2000 c=0 n=0 p=1"),
			Entry("a calculation as a function input in another unit",
				"func f(x i64 ms) i64 ms {\nreturn x\n}",
				`raw -> f(x=a * 2) -> b`, "b=4000 c=0 n=0 p=1"),
			Entry("a flow calculation with a call",
				"func f(x i64 s) i64 ms {\nreturn 5ms\n}",
				`b = f(a) + 1ms`, "b=6 c=0 n=0 p=1"),
			Entry("a flow calculation with a literal",
				"", `c = a + 1s`, "b=1 c=3 n=0 p=1"),
		)

		It("Prints a unit value in a function as the number in its unit", func(
			ctx SpecContext,
		) {
			h := newRuntimeHarness(ctx, `
			func show(x i64 s) str {
			    t := 5ms
			    return `+`f"t={t} sum={x + 500ms}"`+`
			}
			a i64 s := 2s
			raw -> show(x=a) -> log`, resolver, digests...)
			defer h.Close(ctx)
			h.Ingest(100, telem.NewSeriesV[int64](1))
			advance(h, ctx, telem.Millisecond)
			out, _ := h.Flush()
			Expect(drainStrings(out, 101)).To(Equal([]string{"t=5 sum=2500"}))
		})

		It("Fires an interval at a computed period", func(ctx SpecContext) {
			h := newRuntimeHarness(ctx, `
				import time
				stage main() {
				    x u8 := 3
				    time.interval(period=10ms + 10ms) -> `+`f"v={x}"`+` -> log
				}
				1 => main()`, resolver, digests...)
			defer h.Close(ctx)
			for elapsed := telem.TimeSpan(0); elapsed <= 50*telem.Millisecond; elapsed += 5 * telem.Millisecond {
				advance(h, ctx, elapsed)
			}
			out, _ := h.Flush()
			Expect(countOf(out, 101, "v=3")).To(Equal(3), "fires at 0, 20, and 40 ms")
		})
	})

	Describe("Computed initializers", func() {
		// drainI64 collects every i64 value flushed to a channel in order.
		drainI64 := func(fr telem.Frame[uint32], key uint32) []int64 {
			series := fr.Get(key)
			out := make([]int64, 0, series.Len())
			for _, ser := range series.Series {
				out = append(out, ser.Unmarshal[int64]()...)
			}
			return out
		}

		It("Computes a top-level variable at program start", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"trig": {types.U8(), 100},
				"out":  {types.String(), 102},
			})
			h := newRuntimeHarness(ctx, `
				import time
				start := time.now()
				trig -> f"{start}" -> out`, resolver,
				channels.Digest{Key: 102, DataType: telem.StringT},
			)
			defer h.Close(ctx)

			advance(h, ctx, telem.Millisecond)
			startedAt := strconv.FormatInt(int64(h.cycleNow), 10)
			advance(h, ctx, telem.Millisecond)
			trigger(h, ctx, 100)
			out, _ := h.Flush()
			Expect(drainStrings(out, 102)).To(Equal([]string{startedAt}))
		})

		It("Reads a computed constant expression as a literal", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"trig":    {types.U8(), 100},
				"out_str": {types.String(), 101},
				"out":     {types.I64(), 102},
			})
			h := newRuntimeHarness(ctx, `
				x := 1 + 2
				trig -> f"{x}" -> out_str
				trig -> x * 2 -> out`, resolver,
				channels.Digest{Key: 101, DataType: telem.StringT},
				channels.Digest{Key: 102, DataType: telem.Int64T},
			)
			defer h.Close(ctx)

			trigger(h, ctx, 100)
			out, _ := h.Flush()
			Expect(lastString(out, 101)).To(Equal("3"))
			Expect(drainI64(out, 102)).To(Equal([]int64{6}))
		})

		It("Computes a top-level variable from a bare call", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"trig": {types.U8(), 100},
				"out":  {types.I64(), 102},
			})
			h := newRuntimeHarness(ctx, `
				func one() i64 {
				    return 1
				}
				x := one()
				trig -> x * 2 -> out`, resolver,
				channels.Digest{Key: 102, DataType: telem.Int64T},
			)
			defer h.Close(ctx)

			trigger(h, ctx, 100)
			out, _ := h.Flush()
			Expect(drainI64(out, 102)).To(Equal([]int64{2}))
		})

		It("Computes a top-level variable from a builtin call", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"trig": {types.U8(), 100},
				"out":  {types.I64(), 102},
			})
			h := newRuntimeHarness(ctx, `
				n := len("abc")
				trig -> n * 2 -> out`, resolver,
				channels.Digest{Key: 102, DataType: telem.Int64T},
			)
			defer h.Close(ctx)

			trigger(h, ctx, 100)
			out, _ := h.Flush()
			Expect(drainI64(out, 102)).To(Equal([]int64{6}))
		})

		It("Computes a sequence variable once per entry", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 100},
				"go1":       {types.U8(), 101},
				"out":       {types.I64(), 102},
			})
			h := newRuntimeHarness(ctx, `
				import time
				sequence main() {
				    sequence s1 {
				        k := time.now()
				        k -> out
				    }
				    stage s2 {
				        go1 => s1
				    }
				}
				start_cmd => main()`, resolver,
				channels.Digest{Key: 102, DataType: telem.Int64T},
			)
			defer h.Close(ctx)

			trigger(h, ctx, 100)
			out, _ := h.Flush()
			first := drainI64(out, 102)
			Expect(first).To(HaveLen(1), "entry must fire the initializer once")
			Expect(first[0]).To(BeNumerically(">", 0))
			advance(h, ctx, 10*telem.Millisecond)
			out, _ = h.Flush()
			Expect(drainI64(out, 102)).To(BeEmpty(),
				"idle cycles must not re-fire the initializer")
			trigger(h, ctx, 101)
			out, _ = h.Flush()
			second := drainI64(out, 102)
			Expect(second).To(HaveLen(1))
			Expect(second[0]).To(BeNumerically(">", first[0]),
				"re-entry must recompute the initializer")
		})

		It("Computes a stage variable once per entry", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 100},
				"out":       {types.I64(), 101},
				"go2":       {types.U8(), 102},
				"go1":       {types.U8(), 103},
			})
			h := newRuntimeHarness(ctx, `
				import time
				sequence main() {
				    stage s1 {
				        k := time.now()
				        k -> out
				        go2 => next
				    }
				    stage s2 {
				        go1 => s1
				    }
				}
				start_cmd => main()`, resolver,
				channels.Digest{Key: 101, DataType: telem.Int64T},
			)
			defer h.Close(ctx)

			trigger(h, ctx, 100)
			out, _ := h.Flush()
			first := drainI64(out, 101)
			Expect(first).To(HaveLen(1), "entry must fire the initializer once")
			trigger(h, ctx, 102)
			trigger(h, ctx, 103)
			out, _ = h.Flush()
			second := drainI64(out, 101)
			Expect(second).To(HaveLen(1))
			Expect(second[0]).To(BeNumerically(">", first[0]),
				"re-entry must recompute the initializer")
		})

		It("Samples a computed variable in a later initializer", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 100},
				"out":       {types.I64(), 102},
			})
			h := newRuntimeHarness(ctx, `
				sequence main() {
				    x := 1 + 2
				    y := x + 1
				    y -> out
				}
				start_cmd => main()`, resolver,
				channels.Digest{Key: 102, DataType: telem.Int64T},
			)
			defer h.Close(ctx)

			trigger(h, ctx, 100)
			out, _ := h.Flush()
			Expect(drainI64(out, 102)).To(Equal([]int64{4}))
		})

		It("Lets a reassignment replace a computed initializer", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 100},
				"out":       {types.I64(), 102},
			})
			h := newRuntimeHarness(ctx, `
				sequence main() {
				    x := 1 + 2
				    x = 10
				    x -> out
				}
				start_cmd => main()`, resolver,
				channels.Digest{Key: 102, DataType: telem.Int64T},
			)
			defer h.Close(ctx)

			trigger(h, ctx, 100)
			out, _ := h.Flush()
			Expect(drainI64(out, 102)).To(Equal([]int64{10}))
		})

		It(
			"Copies a computed variable into a later declaration",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"out":       {types.I64(), 102},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    x := 1 + 2
				    y := x
				    y -> out
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 102, DataType: telem.Int64T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(drainI64(out, 102)).To(Equal([]int64{3}))
			},
		)
	})

	Describe("Computed call inputs", func() {
		// drainOut collects every i64 value flushed to the out channel in order.
		drainOut := func(fr telem.Frame[uint32]) []int64 {
			series := fr.Get(102)
			out := make([]int64, 0, series.Len())
			for _, ser := range series.Series {
				out = append(out, ser.Unmarshal[int64]()...)
			}
			return out
		}

		It("Passes the trigger-time stamp to a function input", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"trig": {types.U8(), 100},
				"out":  {types.I64(), 102},
			})
			h := newRuntimeHarness(ctx, `
				import time
				func f(t i64 ns) {n u8} i64 ns {
				    return t
				}
				trig -> f(time.now()) -> out`, resolver,
				channels.Digest{Key: 102, DataType: telem.Int64T},
			)
			defer h.Close(ctx)

			advance(h, ctx, telem.Millisecond)
			startedAt := int64(h.cycleNow)
			trigger(h, ctx, 100)
			out, _ := h.Flush()
			first := drainOut(out)
			Expect(first).To(HaveLen(1))
			Expect(first[0]).To(BeNumerically(">", startedAt),
				"the input must be computed when the trigger fires, not at start")
			trigger(h, ctx, 100)
			out, _ = h.Flush()
			second := drainOut(out)
			Expect(second).To(HaveLen(1))
			Expect(second[0]).To(BeNumerically(">", first[0]))
		})

		It("Samples a computed variable in a function input", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"trig": {types.U8(), 100},
				"out":  {types.I64(), 102},
			})
			h := newRuntimeHarness(ctx, `
				func f(v i64) {n u8} i64 {
				    return v
				}
				x := 1 + 2
				trig -> f(x * 2) -> out`, resolver,
				channels.Digest{Key: 102, DataType: telem.Int64T},
			)
			defer h.Close(ctx)

			trigger(h, ctx, 100)
			out, _ := h.Flush()
			Expect(drainOut(out)).To(Equal([]int64{6}))
		})

		It("Passes a bare call result to a function input", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"trig": {types.U8(), 100},
				"out":  {types.I64(), 102},
			})
			h := newRuntimeHarness(ctx, `
				func one() i64 {
				    return 1
				}
				func f(v i64) {n u8} i64 {
				    return v
				}
				trig -> f(one()) -> out`, resolver,
				channels.Digest{Key: 102, DataType: telem.Int64T},
			)
			defer h.Close(ctx)

			trigger(h, ctx, 100)
			out, _ := h.Flush()
			Expect(drainOut(out)).To(Equal([]int64{1}))
		})

		It(
			"Triggers an untriggered call from its computed input",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"count": {types.I64(), 100},
					"out":   {types.I64(), 102},
				})
				h := newRuntimeHarness(ctx, `
				func f(v i64) {} i64 {
				    return v
				}
				f(count * 2) -> out`, resolver,
					channels.Digest{Key: 100, DataType: telem.Int64T},
					channels.Digest{Key: 102, DataType: telem.Int64T},
				)
				defer h.Close(ctx)

				advance(h, ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(drainOut(out)).To(BeEmpty(), "no sample yet, no call")
				h.Ingest(100, telem.NewSeriesV[int64](5))
				advance(h, ctx, telem.Millisecond)
				h.Ingest(100, telem.NewSeriesV[int64](7))
				advance(h, ctx, telem.Millisecond)
				out, _ = h.Flush()
				Expect(drainOut(out)).To(Equal([]int64{10, 14}))
			},
		)

		It("Keeps a triggered call on its trigger alone", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"trig":  {types.U8(), 99},
				"count": {types.I64(), 100},
				"out":   {types.I64(), 102},
			})
			h := newRuntimeHarness(ctx, `
				func f(v i64) {n u8} i64 {
				    return v
				}
				trig -> f(count * 2) -> out`, resolver,
				channels.Digest{Key: 100, DataType: telem.Int64T},
				channels.Digest{Key: 102, DataType: telem.Int64T},
			)
			defer h.Close(ctx)

			h.Ingest(100, telem.NewSeriesV[int64](5))
			advance(h, ctx, telem.Millisecond)
			out, _ := h.Flush()
			Expect(drainOut(out)).To(BeEmpty(), "count alone must not fire f")
			trigger(h, ctx, 99)
			out, _ = h.Flush()
			Expect(drainOut(out)).To(Equal([]int64{10}))
		})

		It("Advances past a bare call with a computed input", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 100},
				"out":       {types.I64(), 102},
			})
			h := newRuntimeHarness(ctx, `
				import time
				func f(t i64 ns) {} i64 ns {
				    return t
				}
				sequence main() {
				    f(time.now())
				    7 -> out
				}
				start_cmd => main()`, resolver,
				channels.Digest{Key: 102, DataType: telem.Int64T},
			)
			defer h.Close(ctx)

			trigger(h, ctx, 100)
			out, _ := h.Flush()
			Expect(drainOut(out)).To(Equal([]int64{7}))
		})

		It("Passes a computed input to a routed call", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"flag": {types.Bool(), 100},
				"out":  {types.I64(), 102},
			})
			h := newRuntimeHarness(ctx, `
				import time
				func f(t i64 ns) {} i64 ns {
				    return t
				}
				flag -> select() -> {
				    true: f(time.now()) -> out
				}`, resolver,
				channels.Digest{Key: 102, DataType: telem.Int64T},
			)
			defer h.Close(ctx)

			advance(h, ctx, telem.Millisecond)
			startedAt := int64(h.cycleNow)
			h.Ingest(100, telem.NewSeriesV(true))
			h.Tick(ctx, telem.Millisecond)
			out, _ := h.Flush()
			got := drainOut(out)
			Expect(got).To(HaveLen(1))
			Expect(got[0]).To(BeNumerically(">", startedAt))
		})

		Describe("Reactive variable inputs", func() {
			resolver := channelSymbols(map[string]channelDef{
				"trig": {types.U8(), 99},
				"raw":  {types.I64(), 100},
				"out":  {types.I64(), 102},
			})
			digests := []channels.Digest{
				{Key: 100, DataType: telem.Int64T},
				{Key: 102, DataType: telem.Int64T},
			}
			const funcs = `
				func f(v i64) {} i64 {
				    return v
				}
				func g(a i64, b i64) {} i64 {
				    return a + b
				}
				`
			// sendRaw ingests each value into raw on its own cycle and returns what
			// the program wrote to out.
			sendRaw := func(h *runtimeHarness, ctx SpecContext, values ...int64) []int64 {
				advance(h, ctx, telem.Millisecond)
				for _, v := range values {
					h.Ingest(100, telem.NewSeriesV(v))
					advance(h, ctx, telem.Millisecond)
				}
				out, _ := h.Flush()
				return drainOut(out)
			}

			DescribeTable(
				"Fires an untriggered call on each raw sample",
				func(ctx SpecContext, program string, expected []int64) {
					h := newRuntimeHarness(ctx, funcs+program, resolver, digests...)
					defer h.Close(ctx)
					Expect(sendRaw(h, ctx, 5, 7)).To(Equal(expected))
				},
				Entry("an expression over a reactive variable", `
				s := raw * 2
				f(s + 1) -> out`, []int64{11, 15}),
				Entry("a bare reactive variable", `
				s := raw * 2
				f(s) -> out`, []int64{10, 14}),
				Entry("a reactive variable derived from another", `
				s := raw * 2
				u := s + 1
				f(u) -> out`, []int64{11, 15}),
				Entry("a named input", `
				s := raw * 2
				f(v=s + 1) -> out`, []int64{11, 15}),
				Entry("one of several inputs", `
				s := raw * 2
				g(s, 1) -> out`, []int64{11, 15}),
				Entry("an expression head", `
				s := raw * 2
				s + 1 -> out`, []int64{11, 15}),
				Entry("an inline channel read", `
				f(raw * 2 + 1) -> out`, []int64{11, 15}),
				Entry("a later function that reads the channel", `
				f(rd() + 1) -> out
				func rd() i64 {
				    return raw
				}`, []int64{6, 8}),
				Entry("a channel alias", `
				r := raw
				f(r * 2 + 1) -> out`, []int64{11, 15}),
			)

			It("Keeps a triggered call on its trigger alone", func(ctx SpecContext) {
				h := newRuntimeHarness(ctx, funcs+`
				s := raw * 2
				trig -> f(s + 1) -> out`, resolver, digests...)
				defer h.Close(ctx)

				Expect(sendRaw(h, ctx, 5)).To(BeEmpty(), "raw alone must not fire f")
				trigger(h, ctx, 99)
				out, _ := h.Flush()
				Expect(drainOut(out)).To(Equal([]int64{11}))
			})

			It("Fires from a reactive variable in a stage", func(ctx SpecContext) {
				h := newRuntimeHarness(ctx, funcs+`
				sequence main() {
				    stage run {
				        s := raw * 2
				        f(s + 1) -> out
				    }
				}
				trig => main()`, resolver, digests...)
				defer h.Close(ctx)

				trigger(h, ctx, 99)
				Expect(sendRaw(h, ctx, 5, 7)).To(Equal([]int64{11, 15}))
			})

			It("Runs a call over a non-reactive variable once", func(ctx SpecContext) {
				h := newRuntimeHarness(ctx, funcs+`
				k := 2
				f(k + 1) -> out`, resolver, digests...)
				defer h.Close(ctx)

				Expect(sendRaw(h, ctx, 5, 7)).To(Equal([]int64{3}))
			})
		})

		Describe("Bare calls in a stage", func() {
			resolver := channelSymbols(map[string]channelDef{
				"trig": {types.U8(), 99},
				"raw":  {types.I64(), 100},
				"out":  {types.I64(), 102},
			})
			digests := []channels.Digest{
				{Key: 100, DataType: telem.Int64T},
				{Key: 102, DataType: telem.Int64T, Virtual: true},
			}
			const record = `
				func record(v i64) {
				    out = v
				}
				`
			// startMain starts the main sequence, ingests each value into raw on its
			// own cycle, and returns what the program wrote to out.
			startMain := func(ctx SpecContext, program string, values ...int64) []int64 {
				GinkgoHelper()
				h := newRuntimeHarness(
					ctx, record+program+"\ntrig => main()", resolver, digests...,
				)
				defer h.Close(ctx)
				trigger(h, ctx, 99)
				for _, v := range values {
					h.Ingest(100, telem.NewSeriesV(v))
					advance(h, ctx, telem.Millisecond)
				}
				out, _ := h.Flush()
				return drainOut(out)
			}

			DescribeTable(
				"Fires a bare call on each raw sample",
				func(ctx SpecContext, program string, expected []int64) {
					Expect(startMain(ctx, program, 5, 7)).To(Equal(expected))
				},
				Entry("a computed channel input", `
				sequence main() {
				    stage run {
				        record(raw * 2)
				    }
				}`, []int64{10, 14}),
				Entry("a named input", `
				sequence main() {
				    stage run {
				        record(v=raw * 2)
				    }
				}`, []int64{10, 14}),
				Entry("a reactive variable declared in the stage", `
				sequence main() {
				    stage run {
				        s := raw * 2
				        record(s)
				    }
				}`, []int64{10, 14}),
				Entry("a reactive variable declared at the top level", `
				s := raw * 2
				sequence main() {
				    stage run {
				        record(s + 1)
				    }
				}`, []int64{11, 15}),
				Entry("a later function that reads the channel", `
				sequence main() {
				    stage run {
				        record(rd())
				    }
				}
				func rd() i64 {
				    return raw
				}`, []int64{5, 7}),
				Entry("a flow with an explicit trigger", `
				sequence main() {
				    stage run {
				        raw -> record(raw * 2)
				    }
				}`, []int64{10, 14}),
			)

			It("Runs a bare call with no reactive input once", func(ctx SpecContext) {
				Expect(startMain(ctx, `
				sequence main() {
				    stage run {
				        record(2 + 1)
				    }
				}`, 5, 7)).To(Equal([]int64{3}))
			})

			DescribeTable(
				"Waits in a sequence step for a raw sample after the step starts",
				func(ctx SpecContext, program string, expected int64) {
					h := newRuntimeHarness(
						ctx, record+program+"\ntrig => main()", resolver, digests...,
					)
					defer h.Close(ctx)
					h.Ingest(100, telem.NewSeriesV[int64](3))
					advance(h, ctx, telem.Millisecond)
					trigger(h, ctx, 99)
					out, _ := h.Flush()
					Expect(drainOut(out)).To(BeEmpty())
					for _, v := range []int64{5, 7} {
						h.Ingest(100, telem.NewSeriesV(v))
						advance(h, ctx, telem.Millisecond)
					}
					out, _ = h.Flush()
					Expect(drainOut(out)).To(Equal([]int64{expected, 9}))
				},
				Entry("a computed channel input", `
				sequence main() {
				    record(raw * 2)
				    9 -> out
				}`, int64(10)),
				Entry("a named input", `
				sequence main() {
				    record(v=raw * 2)
				    9 -> out
				}`, int64(10)),
				Entry("a reactive variable declared in the sequence", `
				sequence main() {
				    s := raw * 2
				    record(s)
				    9 -> out
				}`, int64(10)),
				Entry("a later function that reads the channel", `
				sequence main() {
				    record(rd())
				    9 -> out
				}
				func rd() i64 {
				    return raw
				}`, int64(5)),
			)

			It("Waits in a step until raw has a sample", func(ctx SpecContext) {
				h := newRuntimeHarness(ctx, record+`
				sequence main() {
				    record(raw * 2)
				    9 -> out
				}
				trig => main()`, resolver, digests...)
				defer h.Close(ctx)
				trigger(h, ctx, 99)
				out, _ := h.Flush()
				Expect(drainOut(out)).To(BeEmpty())
				for _, v := range []int64{5, 7} {
					h.Ingest(100, telem.NewSeriesV(v))
					advance(h, ctx, telem.Millisecond)
				}
				out, _ = h.Flush()
				Expect(drainOut(out)).To(Equal([]int64{10, 9}))
			})

			It("Runs a step with no channel input at once", func(ctx SpecContext) {
				h := newRuntimeHarness(ctx, record+`
				sequence main() {
				    record(2 + 1)
				    9 -> out
				}
				trig => main()`, resolver, digests...)
				defer h.Close(ctx)
				trigger(h, ctx, 99)
				out, _ := h.Flush()
				Expect(drainOut(out)).To(Equal([]int64{3, 9}))
			})
		})
	})

	Describe("Variable initialization on declaration", func() {
		It("Initializes a variable declared in a sequence body", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 100},
				"out":       {types.String(), 102},
			})
			h := newRuntimeHarness(ctx, `
				sequence s() {
				    my_var := "hello"
				    my_var -> out
				}
				start_cmd => s()`, resolver,
				channels.Digest{Key: 102, DataType: telem.StringT},
			)
			defer h.Close(ctx)

			trigger(h, ctx, 100)
			out, _ := h.Flush()
			Expect(lastString(out, 102)).To(Equal("hello"))
		})

		It("Initializes a variable declared in a stage body", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 100},
				"out":       {types.String(), 102},
			})
			h := newRuntimeHarness(ctx, `
				sequence s() {
				    stage read {
				        my_var := "hello"
				        my_var -> out
				    }
				}
				start_cmd => s()`, resolver,
				channels.Digest{Key: 102, DataType: telem.StringT},
			)
			defer h.Close(ctx)

			trigger(h, ctx, 100)
			out, _ := h.Flush()
			Expect(lastString(out, 102)).To(Equal("hello"))
		})

		It("Reflects a flow write to an initialized variable", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 100},
				"out":       {types.String(), 102},
			})
			h := newRuntimeHarness(ctx, `
				sequence s() {
				    my_var := "hello"
				    "updated" -> my_var
				    my_var -> out
				}
				start_cmd => s()`, resolver,
				channels.Digest{Key: 102, DataType: telem.StringT},
			)
			defer h.Close(ctx)

			trigger(h, ctx, 100)
			out, _ := h.Flush()
			Expect(lastString(out, 102)).To(Equal("updated"))
		})

		It(
			"Shares a sequence-scoped variable with a nested stage",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"out":       {types.String(), 102},
				})
				h := newRuntimeHarness(ctx, `
				sequence s() {
				    my_var := "initial"
				    stage write {
				        "updated" -> my_var
				        my_var -> out
				    }
				}
				start_cmd => s()`, resolver,
					channels.Digest{Key: 102, DataType: telem.StringT},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(lastString(out, 102)).To(Equal("updated"))
			},
		)

		// Declarations are bindings, not steps: they must not block step advance.
		It("Advances past sequence-scoped declarations", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 100},
				"out":       {types.U8(), 101},
			})
			h := newRuntimeHarness(ctx, `
				sequence s() {
				    my_var := "my_var"
				    other := "other"
				    1 -> out
				    2 -> out
				}
				start_cmd => s()`, resolver,
				channels.Digest{Key: 101, DataType: telem.Uint8T},
			)
			defer h.Close(ctx)

			trigger(h, ctx, 100)
			out, _ := h.Flush()
			Expect(lastU8(out, 101)).To(Equal(uint8(2)))
		})
	})

	Describe("Reactive variable reads", func() {
		It(
			"Logs a variable once per change across stage re-activations",
			func(ctx SpecContext) {
				resolver := channelSymbols(
					map[string]channelDef{"log": {types.String(), 101}},
				)
				h := newRuntimeHarness(ctx, `import time
				sequence main() {
				    stage s1 {
				        counter $= 0
				        1 => counter + 1 => counter
				        str(counter) => log
				        time.wait(100ms) => next
				    }
				    stage s2 {
				        1 => s1
				    }
				}
				1 => main()`, resolver,
					channels.Digest{Key: 101, DataType: telem.StringT},
				)
				defer h.Close(ctx)

				// Two scheduler passes settle each wait→s2→s1 re-entry; the logged
				// value lags the increment by one activation, so activations log 0, 1,
				// 2, ...
				step := func(now telem.TimeSpan) {
					h.Tick(ctx, now)
					h.channelState.ClearReads()
					h.Tick(ctx, now)
					h.channelState.ClearReads()
				}
				step(0)
				step(100 * telem.Millisecond)
				step(200 * telem.Millisecond)
				step(300 * telem.Millisecond)

				out, _ := h.Flush()
				series := out.Get(101)
				logged := make([]string, 0, series.Len())
				for _, ser := range series.Series {
					logged = append(logged, ser.Unmarshal[string]()...)
				}
				Expect(logged).To(Equal([]string{"0", "1", "2", "3", "4"}))
			},
		)

		It("Re-emits repeated derivations of the same value", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"cpu": {types.U8(), 201},
				"out": {types.U8(), 202},
			})
			h := newRuntimeHarness(ctx, `
				stage {
				    x := cpu * 2
				    x -> out
				}`, resolver,
				channels.Digest{Key: 201, DataType: telem.Uint8T},
				channels.Digest{Key: 202, DataType: telem.Uint8T},
			)
			defer h.Close(ctx)

			for range 4 {
				h.Ingest(201, telem.NewSeriesV[uint8](5))
			}
			for range 5 {
				advance(h, ctx, telem.Millisecond)
			}
			out, _ := h.Flush()
			total := int64(0)
			for _, s := range out.Get(202).Series {
				total += s.Len()
			}
			Expect(total).To(Equal(int64(4)),
				"every fresh sample fires even when the value is unchanged")
			Expect(lastU8(out, 202)).To(Equal(uint8(10)))
		})

		It("Re-fires a derivation on every fresh sample", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"cpu": {types.U8(), 201},
				"out": {types.U8(), 202},
			})
			h := newRuntimeHarness(ctx, `
				stage {
				    x := cpu * 2
				    x -> out
				}`, resolver,
				channels.Digest{Key: 201, DataType: telem.Uint8T},
				channels.Digest{Key: 202, DataType: telem.Uint8T},
			)
			defer h.Close(ctx)

			var got []uint8
			feed := func(v uint8) {
				h.Ingest(201, telem.NewSeriesV(v))
				for range 5 {
					advance(h, ctx, telem.Millisecond)
				}
				out, _ := h.Flush()
				got = append(got, readAll[uint8](out, 202)...)
			}
			feed(5)
			feed(5)
			feed(7)
			feed(7)
			feed(5)
			Expect(got).To(Equal([]uint8{10, 10, 14, 14, 10}))
		})

		It("Re-emits repeated format-string derivations", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"cpu": {types.U8(), 201},
				"out": {types.String(), 202},
			})
			h := newRuntimeHarness(ctx, `
				stage {
				    x := "v: " + str(cpu)
				    x -> out
				}`, resolver,
				channels.Digest{Key: 201, DataType: telem.Uint8T},
				channels.Digest{Key: 202, DataType: telem.StringT},
			)
			defer h.Close(ctx)

			var got []string
			feed := func(v uint8) {
				h.Ingest(201, telem.NewSeriesV(v))
				for range 5 {
					advance(h, ctx, telem.Millisecond)
				}
				out, _ := h.Flush()
				got = append(got, readAll[string](out, 202)...)
			}
			feed(5)
			feed(5)
			feed(7)
			Expect(got).To(Equal([]string{"v: 5", "v: 5", "v: 7"}))
		})

		It("Derives a channel-read variable and reads it", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"cpu":  {types.U8(), 201},
				"out":  {types.U8(), 202},
				"out2": {types.U8(), 203},
			})
			h := newRuntimeHarness(ctx, `
				stage {
				    x := cpu * 2
				    x -> out
				    x + 1 -> out2
				}`, resolver,
				channels.Digest{Key: 201, DataType: telem.Uint8T},
				channels.Digest{Key: 202, DataType: telem.Uint8T},
				channels.Digest{Key: 203, DataType: telem.Uint8T},
			)
			defer h.Close(ctx)

			h.Ingest(201, telem.NewSeriesV[uint8](5))
			for range 5 {
				advance(h, ctx, telem.Millisecond)
			}
			out, _ := h.Flush()
			Expect(lastU8(out, 202)).To(Equal(uint8(10)))
			Expect(lastU8(out, 203)).To(Equal(uint8(11)))

			h.Ingest(201, telem.NewSeriesV[uint8](7))
			for range 5 {
				advance(h, ctx, telem.Millisecond)
			}
			out, _ = h.Flush()
			Expect(lastU8(out, 202)).To(Equal(uint8(14)))
			Expect(lastU8(out, 203)).To(Equal(uint8(15)))
		})
	})

	Describe("Variable reassignment", func() {
		It("Writes through a top-level alias from a function", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 100},
				"in":        {types.U8(), 101},
				"out":       {types.U8(), 102},
				"go2":       {types.U8(), 103},
			})
			h := newRuntimeHarness(ctx, `
				a := out
				func set_value() u8 {
				    a = 7
				    return 0
				}
				func copy_in() u8 {
				    a = in
				    return 0
				}
				start_cmd -> set_value()
				go2 -> copy_in()`, resolver,
				channels.Digest{Key: 102, DataType: telem.Uint8T},
			)
			defer h.Close(ctx)

			trigger(h, ctx, 100)
			out, _ := h.Flush()
			Expect(lastU8(out, 102)).To(Equal(uint8(7)))

			h.Ingest(101, telem.NewSeriesV[uint8](9))
			trigger(h, ctx, 103)
			out, _ = h.Flush()
			Expect(lastU8(out, 102)).To(Equal(uint8(9)))
		})

		It("Reflects a reassignment to an initialized variable", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 100},
				"out":       {types.String(), 102},
			})
			h := newRuntimeHarness(ctx, `
				sequence s() {
				    my_var := "hello"
				    my_var = "updated"
				    my_var -> out
				}
				start_cmd => s()`, resolver,
				channels.Digest{Key: 102, DataType: telem.StringT},
			)
			defer h.Close(ctx)

			trigger(h, ctx, 100)
			out, _ := h.Flush()
			Expect(lastString(out, 102)).To(Equal("updated"))
		})

		It("Reassigns a variable inside a stage body", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 100},
				"out":       {types.String(), 102},
			})
			h := newRuntimeHarness(ctx, `
				sequence s() {
				    my_var := "initial"
				    stage write {
				        my_var = "updated"
				        my_var -> out
				    }
				}
				start_cmd => s()`, resolver,
				channels.Digest{Key: 102, DataType: telem.StringT},
			)
			defer h.Close(ctx)

			trigger(h, ctx, 100)
			out, _ := h.Flush()
			Expect(lastString(out, 102)).To(Equal("updated"))
		})

		It(
			"Reassigns a sequence-declared variable from inside a stage",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"out":       {types.String(), 102},
				})
				h := newRuntimeHarness(ctx, `
				sequence s() {
				    my_var := "top"
				    stage write {
				        my_var = "updated"
				        my_var -> out
				    }
				}
				start_cmd => s()`, resolver,
					channels.Digest{Key: 102, DataType: telem.StringT},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(lastString(out, 102)).To(Equal("updated"))
			},
		)

		It(
			"Increments a variable via self-referential reassignment exactly once",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"out":       {types.U8(), 101},
				})
				h := newRuntimeHarness(ctx, `
				sequence s() {
				    counter u8 := 5
				    counter = counter + 1
				    counter -> out
				}
				start_cmd => s()`, resolver,
					channels.Digest{Key: 101, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(6)))
			},
		)

		It("Writes an integer literal through an alias", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 100},
				"out_a":     {types.U8(), 201},
			})
			h := newRuntimeHarness(ctx, `
				sequence s() {
				    sink := out_a
				    1 -> sink
				}
				start_cmd => s()`, resolver,
				channels.Digest{Key: 201, DataType: telem.Uint8T},
			)
			defer h.Close(ctx)

			trigger(h, ctx, 100)
			out, _ := h.Flush()
			Expect(lastU8(out, 201)).To(Equal(uint8(1)))
		})

		It("Redirects writes through an alias across a rebind", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 100},
				"out_a":     {types.U8(), 201},
				"out_b":     {types.U8(), 202},
			})
			h := newRuntimeHarness(ctx, `
				sequence s() {
				    sink := out_a
				    u8(1) -> sink
				    sink = out_b
				    u8(2) -> sink
				}
				start_cmd => s()`, resolver,
				channels.Digest{Key: 201, DataType: telem.Uint8T},
				channels.Digest{Key: 202, DataType: telem.Uint8T},
			)
			defer h.Close(ctx)

			trigger(h, ctx, 100)
			out, _ := h.Flush()
			Expect(lastU8(out, 201)).To(Equal(uint8(1)))
			Expect(lastU8(out, 202)).To(Equal(uint8(2)))
		})

		It("Reads through an alias that follows a rebind", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 100},
				"sensor_a":  {types.U8(), 201},
				"sensor_b":  {types.U8(), 202},
				"out":       {types.U8(), 102},
			})
			h := newRuntimeHarness(ctx, `
				sequence s() {
				    src := sensor_a
				    src = sensor_b
				    src -> out
				}
				start_cmd => s()`, resolver,
				channels.Digest{Key: 102, DataType: telem.Uint8T},
			)
			defer h.Close(ctx)

			trigger(h, ctx, 100)
			h.Ingest(201, telem.NewSeriesV[uint8](3))
			h.Ingest(202, telem.NewSeriesV[uint8](7))
			advance(h, ctx, telem.Millisecond)
			out, _ := h.Flush()
			Expect(lastU8(out, 102)).To(Equal(uint8(7)))
		})

		It("Rebinds an alias inside a stage body", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 100},
				"trig":      {types.U8(), 105},
				"out_a":     {types.U8(), 201},
				"out_b":     {types.U8(), 202},
			})
			h := newRuntimeHarness(ctx, `
				sequence s() {
				    stage w {
				        sink := out_a
				        sink = out_b
				        trig -> sink
				    }
				}
				start_cmd => s()`, resolver,
				channels.Digest{Key: 201, DataType: telem.Uint8T},
				channels.Digest{Key: 202, DataType: telem.Uint8T},
			)
			defer h.Close(ctx)

			trigger(h, ctx, 100)
			h.Ingest(105, telem.NewSeriesV[uint8](2))
			advance(h, ctx, telem.Millisecond)
			out, _ := h.Flush()
			Expect(lastU8(out, 202)).To(Equal(uint8(2)))
		})

		It(
			"Walks multiple sequential read-alias rebinds to the final binding",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"sensor_a":  {types.U8(), 201},
					"sensor_b":  {types.U8(), 202},
					"sensor_c":  {types.U8(), 203},
					"out":       {types.U8(), 102},
				})
				h := newRuntimeHarness(ctx, `
				sequence s() {
				    src := sensor_a
				    src = sensor_b
				    src = sensor_c
				    src -> out
				}
				start_cmd => s()`, resolver,
					channels.Digest{Key: 102, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				h.Ingest(201, telem.NewSeriesV[uint8](1))
				h.Ingest(202, telem.NewSeriesV[uint8](2))
				h.Ingest(203, telem.NewSeriesV[uint8](3))
				advance(h, ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 102)).To(Equal(uint8(3)))
			},
		)

		It(
			"Walks multiple sequential write-alias rebinds to the final binding",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"out_a":     {types.U8(), 201},
					"out_b":     {types.U8(), 202},
					"out_c":     {types.U8(), 203},
				})
				h := newRuntimeHarness(ctx, `
				sequence s() {
				    sink := out_a
				    sink = out_b
				    sink = out_c
				    u8(9) -> sink
				}
				start_cmd => s()`, resolver,
					channels.Digest{Key: 201, DataType: telem.Uint8T},
					channels.Digest{Key: 202, DataType: telem.Uint8T},
					channels.Digest{Key: 203, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(lastU8(out, 203)).To(Equal(uint8(9)))
				Expect(
					out.Get(201).Series,
				).To(BeEmpty(), "original target must not be written")
				Expect(
					out.Get(202).Series,
				).To(BeEmpty(), "intermediate target must not be written")
			},
		)

		It(
			"Rebinds an alias to the same channel without crashing",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"sensor":    {types.U8(), 201},
					"out":       {types.U8(), 102},
				})
				h := newRuntimeHarness(ctx, `
				sequence s() {
				    src := sensor
				    src = sensor
				    src -> out
				}
				start_cmd => s()`, resolver,
					channels.Digest{Key: 102, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				h.Ingest(201, telem.NewSeriesV[uint8](5))
				advance(h, ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 102)).To(Equal(uint8(5)))
			},
		)

		It(
			"Reads through an alias before its source has data without crashing",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"sensor":    {types.U8(), 201},
					"out":       {types.U8(), 102},
				})
				h := newRuntimeHarness(ctx, `
				sequence s() {
				    src := sensor
				    src -> out
				}
				start_cmd => s()`, resolver,
					channels.Digest{Key: 102, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				advance(h, ctx, telem.Millisecond)
				_, ok := h.Flush()
				Expect(
					ok,
				).To(BeFalse(), "no source data means nothing should be emitted")
			},
		)

		It(
			"Writes through an alias bound to an unbacked channel without crashing",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"ghost":     {types.U8(), 299},
				})
				h := newRuntimeHarness(ctx, `
				sequence s() {
				    sink := ghost
				    u8(1) -> sink
				}
				start_cmd => s()`, resolver,
				)
				defer h.Close(ctx)

				Expect(func() { trigger(h, ctx, 100) }).ToNot(Panic())
			},
		)

		It(
			"Switches a channel-read variable's expression on re-expression",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"in_val":    {types.U8(), 200},
					"out":       {types.U8(), 101},
				})
				h := newRuntimeHarness(ctx, `
				sequence s() {
				    r := in_val + u8(1)
				    r = in_val + u8(100)
				    r -> out
				}
				start_cmd => s()`, resolver,
					channels.Digest{Key: 101, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				h.Ingest(200, telem.NewSeriesV[uint8](5))
				advance(h, ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(105)))
			},
		)

		It(
			"Advances through multiple re-expressions to the final feeder",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"in_val":    {types.U8(), 200},
					"out":       {types.U8(), 101},
				})
				h := newRuntimeHarness(ctx, `
				sequence s() {
				    r := in_val + u8(1)
				    r = in_val + u8(10)
				    r = in_val + u8(100)
				    r -> out
				}
				start_cmd => s()`, resolver,
					channels.Digest{Key: 101, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				h.Ingest(200, telem.NewSeriesV[uint8](5))
				advance(h, ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(105)))
			},
		)

		It(
			"Re-gates a reactive reader on a fresh input after re-expression",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"in_val":    {types.U8(), 200},
					"out":       {types.U8(), 101},
				})
				h := newRuntimeHarness(ctx, `
				sequence s() {
				    r := in_val + u8(1)
				    r -> out
				    r = in_val + u8(100)
				    r -> out
				}
				start_cmd => s()`, resolver,
					channels.Digest{Key: 101, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				var got []uint8
				drain := func() {
					out, _ := h.Flush()
					got = append(got, readAll[uint8](out, 101)...)
				}
				step := func(val uint8) {
					h.Ingest(200, telem.NewSeriesV(val))
					for range 5 {
						advance(h, ctx, telem.Millisecond)
					}
					drain()
				}

				trigger(h, ctx, 100)
				drain()
				step(10) // first reader: in=10 -> r=11
				step(
					100,
				) // second reader (post re-expr): in=100 -> r=200, must not surface stale 11
				Expect(got).To(Equal([]uint8{11, 200}))
			},
		)

		It(
			"Re-fires on an equal input value after re-expression",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"in_val":    {types.U8(), 200},
					"out":       {types.U8(), 101},
				})
				h := newRuntimeHarness(ctx, `
				sequence s() {
				    r := in_val + u8(1)
				    r -> out
				    r = in_val + u8(100)
				    r -> out
				}
				start_cmd => s()`, resolver,
					channels.Digest{Key: 101, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				h.Ingest(200, telem.NewSeriesV[uint8](2))
				for range 5 {
					advance(h, ctx, telem.Millisecond)
				}
				h.Ingest(200, telem.NewSeriesV[uint8](2))
				for range 5 {
					advance(h, ctx, telem.Millisecond)
				}
				out, _ := h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(102)))
			},
		)

		It("Computes an expression over a rebound alias", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 100},
				"sensor_a":  {types.U8(), 201},
				"sensor_b":  {types.U8(), 202},
				"out":       {types.U8(), 101},
			})
			h := newRuntimeHarness(ctx, `
				sequence s() {
				    src := sensor_a
				    src = sensor_b
				    src + u8(1) -> out
				}
				start_cmd => s()`, resolver,
				channels.Digest{Key: 101, DataType: telem.Uint8T},
			)
			defer h.Close(ctx)

			trigger(h, ctx, 100)
			h.Ingest(201, telem.NewSeriesV[uint8](3))
			h.Ingest(202, telem.NewSeriesV[uint8](7))
			for range 5 {
				advance(h, ctx, telem.Millisecond)
			}
			out, _ := h.Flush()
			Expect(lastU8(out, 101)).To(Equal(uint8(8)))
		})

		It(
			"Computes an expression mixing a static and a rebound alias",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"sensor_a":  {types.U8(), 201},
					"sensor_b":  {types.U8(), 202},
					"sensor_c":  {types.U8(), 203},
					"out":       {types.U8(), 101},
				})
				h := newRuntimeHarness(ctx, `
				sequence s() {
				    a := sensor_a
				    b := sensor_b
				    b = sensor_c
				    a + b -> out
				}
				start_cmd => s()`, resolver,
					channels.Digest{Key: 101, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				h.Ingest(201, telem.NewSeriesV[uint8](1))
				h.Ingest(203, telem.NewSeriesV[uint8](5))
				for range 5 {
					advance(h, ctx, telem.Millisecond)
				}
				out, _ := h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(6)))
			},
		)

		It(
			"Does not replay a derivation into a re-entered stage",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"in_val":    {types.U8(), 200},
					"out":       {types.U8(), 101},
					"go2":       {types.U8(), 102},
					"go1":       {types.U8(), 103},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    r := in_val + u8(1)
				    stage s1 {
				        r -> out
				        go2 => next
				    }
				    stage s2 {
				        go1 => s1
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 101, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				var got []uint8
				drain := func() {
					out, _ := h.Flush()
					got = append(got, readAll[uint8](out, 101)...)
				}
				trigger(h, ctx, 100)
				h.Ingest(200, telem.NewSeriesV[uint8](5))
				for range 5 {
					advance(h, ctx, telem.Millisecond)
				}
				drain()
				Expect(got).To(Equal([]uint8{6}))

				trigger(h, ctx, 102) // s1 -> s2
				trigger(h, ctx, 103) // s2 -> s1 re-entry
				drain()
				Expect(
					got,
				).To(Equal([]uint8{6}), "re-entry must not replay the stale value")

				h.Ingest(200, telem.NewSeriesV[uint8](9))
				for range 5 {
					advance(h, ctx, telem.Millisecond)
				}
				drain()
				Expect(got).To(Equal([]uint8{6, 10}))
			},
		)

		It(
			"Swallows a derivation value pending at the re-point",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"in_val":    {types.U8(), 200},
					"gate":      {types.U8(), 104},
					"out":       {types.U8(), 101},
				})
				h := newRuntimeHarness(ctx, `
				sequence s() {
				    r := in_val + u8(1)
				    u8(1) -> gate
				    r = in_val + u8(100)
				    r -> out
				}
				start_cmd => s()`, resolver,
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 104, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				// Data lands on the same tick the sequence enters, so the pre-rebind
				// derivation value is pending exactly when the re-point arrives.
				h.Ingest(100, telem.NewSeriesV[uint8](1))
				h.Ingest(200, telem.NewSeriesV[uint8](5))
				for range 6 {
					advance(h, ctx, telem.Millisecond)
				}
				out, _ := h.Flush()
				Expect(
					out.Get(101).Series,
				).To(BeEmpty(), "a value predating the re-point must not fire")

				h.Ingest(200, telem.NewSeriesV[uint8](7))
				for range 5 {
					advance(h, ctx, telem.Millisecond)
				}
				out, _ = h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(107)))
			},
		)

		It(
			"Reflects a stage reassignment on re-entering a reader stage",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"out":       {types.U8(), 101},
					"go2":       {types.U8(), 102},
					"go1":       {types.U8(), 103},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    my_var u8 := 1
				    stage s1 {
				        my_var -> out
				        go2 => next
				    }
				    stage s2 {
				        my_var = 2
				        go1 => s1
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 101, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(1)))
				trigger(h, ctx, 102)
				trigger(h, ctx, 103)
				out, _ = h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(2)))
			},
		)

		It("Increments a variable once per stage entry", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 100},
				"out":       {types.U8(), 101},
				"go2":       {types.U8(), 102},
				"go1":       {types.U8(), 103},
			})
			h := newRuntimeHarness(ctx, `
				sequence main() {
				    count u8 := 0
				    stage s1 {
				        count + 1 -> count
				        count -> out
				        go2 => next
				    }
				    stage s2 {
				        count = count + 1
				        go1 => s1
				    }
				}
				start_cmd => main()`, resolver,
				channels.Digest{Key: 101, DataType: telem.Uint8T},
			)
			defer h.Close(ctx)

			var got []uint8
			drain := func() {
				out, _ := h.Flush()
				got = append(got, readAll[uint8](out, 101)...)
			}
			// Increments fire once per scope entry; reads fire only on unconsumed
			// values.
			trigger(h, ctx, 100)
			drain()
			Expect(got).To(Equal([]uint8{0, 1}))
			trigger(h, ctx, 102)
			trigger(h, ctx, 103)
			drain()
			Expect(got).To(Equal([]uint8{0, 1, 2, 3}))
		})

		// Re-entry without a reassignment while away: the read must stay silent on
		// entry (already-seen value) and fire once with the new increment.
		It("Emits once per re-entry of an increment loop", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 100},
				"out":       {types.U8(), 101},
				"go2":       {types.U8(), 102},
				"go1":       {types.U8(), 103},
			})
			h := newRuntimeHarness(ctx, `
				sequence main() {
				    count u8 := 0
				    stage s1 {
				        count + 1 -> count
				        count -> out
				        go2 => next
				    }
				    stage s2 {
				        go1 => s1
				    }
				}
				start_cmd => main()`, resolver,
				channels.Digest{Key: 101, DataType: telem.Uint8T},
			)
			defer h.Close(ctx)

			var got []uint8
			drain := func() {
				out, _ := h.Flush()
				got = append(got, readAll[uint8](out, 101)...)
			}
			trigger(h, ctx, 100)
			drain()
			Expect(got).To(Equal([]uint8{0, 1}))
			trigger(h, ctx, 102)
			trigger(h, ctx, 103)
			drain()
			Expect(got).To(Equal([]uint8{0, 1, 2}))
		})

		It(
			"Routes alias writes to the rebound channel across stages",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"out_a":     {types.U8(), 101},
					"out_b":     {types.U8(), 102},
					"go2":       {types.U8(), 103},
					"go1":       {types.U8(), 104},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    l := out_a
				    stage s1 {
				        u8(1) -> l
				        go2 => next
				    }
				    stage s2 {
				        l = out_b
				        go1 => s1
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(lastU8(out, 101)).To(Equal(uint8(1)))
				Expect(out.Get(102).Series).To(BeEmpty())
				trigger(h, ctx, 103)
				trigger(h, ctx, 104)
				out, _ = h.Flush()
				Expect(lastU8(out, 102)).To(Equal(uint8(1)))
			},
		)

		It(
			"Routes alias reads to the rebound channel across stages",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"in_a":      {types.U8(), 101},
					"in_b":      {types.U8(), 102},
					"out":       {types.U8(), 105},
					"go2":       {types.U8(), 103},
					"go1":       {types.U8(), 104},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    r := in_a
				    stage s1 {
				        r -> out
				        go2 => next
				    }
				    stage s2 {
				        r = in_b
				        go1 => s1
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 105, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				h.Ingest(101, telem.NewSeriesV[uint8](10))
				for range 5 {
					advance(h, ctx, telem.Millisecond)
				}
				out, _ := h.Flush()
				Expect(lastU8(out, 105)).To(Equal(uint8(10)))

				trigger(h, ctx, 103)
				trigger(h, ctx, 104)
				h.Ingest(102, telem.NewSeriesV[uint8](20))
				h.Ingest(101, telem.NewSeriesV[uint8](99))
				for range 5 {
					advance(h, ctx, telem.Millisecond)
				}
				out, _ = h.Flush()
				Expect(lastU8(out, 105)).To(Equal(uint8(20)))
			},
		)

		It(
			"Routes alias expression reads to the rebound channel across stages",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"in_a":      {types.U8(), 101},
					"in_b":      {types.U8(), 102},
					"out":       {types.U8(), 105},
					"go2":       {types.U8(), 103},
					"go1":       {types.U8(), 104},
				})
				h := newRuntimeHarness(ctx, `
				sequence main() {
				    r := in_a
				    stage s1 {
				        r * 2 -> out
				        go2 => next
				    }
				    stage s2 {
				        r = in_b
				        go1 => s1
				    }
				}
				start_cmd => main()`, resolver,
					channels.Digest{Key: 105, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				h.Ingest(101, telem.NewSeriesV[uint8](10))
				for range 5 {
					advance(h, ctx, telem.Millisecond)
				}
				out, _ := h.Flush()
				Expect(lastU8(out, 105)).To(Equal(uint8(20)))

				trigger(h, ctx, 103)
				trigger(h, ctx, 104)
				h.Ingest(102, telem.NewSeriesV[uint8](30))
				for range 5 {
					advance(h, ctx, telem.Millisecond)
				}
				out, _ = h.Flush()
				Expect(lastU8(out, 105)).To(Equal(uint8(60)))
			},
		)

		It(
			"Re-points a channel-read variable from an anonymous sequence",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"cpu": {types.U8(), 201},
					"out": {types.U8(), 202},
					"go2": {types.U8(), 203},
				})
				h := newRuntimeHarness(ctx, `
				stage {
				    x := cpu * 2
				    x -> out
				    go2 => sequence {
				        x = cpu * 3
				    }
				}`, resolver,
					channels.Digest{Key: 202, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				h.Ingest(201, telem.NewSeriesV[uint8](5))
				for range 5 {
					advance(h, ctx, telem.Millisecond)
				}
				out, _ := h.Flush()
				Expect(lastU8(out, 202)).To(Equal(uint8(10)))

				trigger(h, ctx, 203)
				out, _ = h.Flush()
				Expect(
					out.Get(202).Series,
				).To(BeEmpty(), "a re-point alone must not emit")

				h.Ingest(201, telem.NewSeriesV[uint8](7))
				for range 5 {
					advance(h, ctx, telem.Millisecond)
				}
				out, _ = h.Flush()
				Expect(lastU8(out, 202)).To(Equal(uint8(21)))
			},
		)
	})

	Describe("Scope-entry variable reset", func() {
		// drainStrings collects every string value flushed to a channel in
		// order across the loop's re-entries.
		drainStrings := func(fr telem.Frame[uint32], key uint32) []string {
			series := fr.Get(key)
			out := make([]string, 0, series.Len())
			for _, ser := range series.Series {
				out = append(out, ser.Unmarshal[string]()...)
			}
			return out
		}

		// loop drives four s1->s2->s1 re-entries via a 100ms wait, two
		// scheduler passes settling each re-entry.
		loop := func(h *runtimeHarness, ctx SpecContext) {
			GinkgoHelper()
			step := func(now telem.TimeSpan) {
				h.Tick(ctx, now)
				h.channelState.ClearReads()
				h.Tick(ctx, now)
				h.channelState.ClearReads()
			}
			step(0)
			step(100 * telem.Millisecond)
			step(200 * telem.Millisecond)
			step(300 * telem.Millisecond)
		}

		It(
			"Resets a := variable declared in the re-entered stage",
			func(ctx SpecContext) {
				resolver := channelSymbols(
					map[string]channelDef{"log": {types.String(), 101}},
				)
				h := newRuntimeHarness(ctx, `import time
				sequence main() {
				    stage s1 {
				        counter := 0
				        1 => counter + 1 => counter
				        str(counter) => log
				        time.wait(100ms) => next
				    }
				    stage s2 {
				        1 => s1
				    }
				}
				1 => main()`, resolver,
					channels.Digest{Key: 101, DataType: telem.StringT},
				)
				defer h.Close(ctx)

				loop(h, ctx)
				out, _ := h.Flush()
				Expect(
					drainStrings(out, 101),
				).To(Equal([]string{"0", "1", "0", "1", "0", "1", "0", "1"}))
			},
		)

		It(
			"Persists a $= variable declared in the re-entered stage",
			func(ctx SpecContext) {
				resolver := channelSymbols(
					map[string]channelDef{"log": {types.String(), 101}},
				)
				h := newRuntimeHarness(ctx, `import time
				sequence main() {
				    stage s1 {
				        counter $= 0
				        1 => counter + 1 => counter
				        str(counter) => log
				        time.wait(100ms) => next
				    }
				    stage s2 {
				        1 => s1
				    }
				}
				1 => main()`, resolver,
					channels.Digest{Key: 101, DataType: telem.StringT},
				)
				defer h.Close(ctx)

				loop(h, ctx)
				out, _ := h.Flush()
				Expect(
					drainStrings(out, 101),
				).To(Equal([]string{"0", "1", "2", "3", "4"}))
			},
		)

		DescribeTable(
			"Scope-entry reset in a re-entered nested sequence",
			func(ctx SpecContext, decl string, expected []string) {
				resolver := channelSymbols(
					map[string]channelDef{"log": {types.String(), 101}},
				)
				h := newRuntimeHarness(ctx, `import time
				sequence main() {
				    sequence s1 {
				        counter `+decl+` 0
				        counter = counter + 1
				        str(counter) => log
				    }
				    stage s2 {
				        time.wait(100ms) => s1
				    }
				}
				1 => main()`, resolver,
					channels.Digest{Key: 101, DataType: telem.StringT},
				)
				defer h.Close(ctx)

				loop(h, ctx)
				out, _ := h.Flush()
				Expect(drainStrings(out, 101)).To(Equal(expected))
			},
			Entry("a $= variable persists", "$=", []string{"1", "2", "3", "4"}),
			Entry("a := variable resets", ":=", []string{"1", "1", "1", "1"}),
		)

		It(
			"Does not reset a variable declared above the sub-scope that writes it",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"log_c": {types.String(), 101},
					"log_s": {types.String(), 102},
				})
				h := newRuntimeHarness(ctx, `import time
				sequence main() {
				    counter_c := 0
				    counter_s $= 0
				    stage s1 {
				        1 => counter_c + 1 => counter_c
				        1 => counter_s + 1 => counter_s
				        str(counter_c) => log_c
				        str(counter_s) => log_s
				        time.wait(100ms) => next
				    }
				    stage s2 {
				        1 => s1
				    }
				}
				1 => main()`, resolver,
					channels.Digest{Key: 101, DataType: telem.StringT},
					channels.Digest{Key: 102, DataType: telem.StringT},
				)
				defer h.Close(ctx)

				loop(h, ctx)
				out, _ := h.Flush()
				Expect(
					drainStrings(out, 101),
				).To(Equal([]string{"0", "1", "2", "3", "4"}))
				Expect(
					drainStrings(out, 102),
				).To(Equal([]string{"0", "1", "2", "3", "4"}))
			},
		)
	})

	Describe("Format-string interpolation of variables", func() {
		It("Interpolates a reassigned literal variable", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 100},
				"out":       {types.String(), 102},
			})
			h := newRuntimeHarness(ctx, `
				sequence s() {
				    my_var := "hello"
				    my_var = "updated"
				    `+`f"val={my_var}"`+` -> out
				}
				start_cmd => s()`, resolver,
				channels.Digest{Key: 102, DataType: telem.StringT},
			)
			defer h.Close(ctx)

			trigger(h, ctx, 100)
			out, _ := h.Flush()
			Expect(lastString(out, 102)).To(Equal("val=updated"))
		})

		It(
			"Interpolates a self-referentially incremented variable",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"out":       {types.String(), 102},
				})
				h := newRuntimeHarness(ctx, `
				sequence s() {
				    counter u8 := 5
				    counter = counter + 1
				    `+`f"n={counter}"`+` -> out
				}
				start_cmd => s()`, resolver,
					channels.Digest{Key: 102, DataType: telem.StringT},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				out, _ := h.Flush()
				Expect(lastString(out, 102)).To(Equal("n=6"))
			},
		)

		It("Interpolates a toggled bool stateful", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 100},
				"out":       {types.String(), 102},
			})
			h := newRuntimeHarness(ctx, `
				sequence main() {
				    flag bool $= false
				    stage s1 {
				        flag = not(flag)
				        f"flag={flag}" -> out
				    }
				}
				start_cmd => main()`, resolver,
				channels.Digest{Key: 102, DataType: telem.StringT},
			)
			defer h.Close(ctx)

			trigger(h, ctx, 100)
			out, _ := h.Flush()
			Expect(lastString(out, 102)).To(Equal("flag=true"))
		})

		It(
			"Interpolates a channel read/write that follows a rebind",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"sensor_a":  {types.U8(), 201},
					"sensor_b":  {types.U8(), 202},
					"out":       {types.String(), 102},
				})
				h := newRuntimeHarness(ctx, `
				sequence s() {
				    src := sensor_a
				    src = sensor_b
				    `+`f"v={src}"`+` -> out
				}
				start_cmd => s()`, resolver,
					channels.Digest{Key: 102, DataType: telem.StringT},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				h.Ingest(201, telem.NewSeriesV[uint8](3))
				h.Ingest(202, telem.NewSeriesV[uint8](7))
				advance(h, ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastString(out, 102)).To(Equal("v=7"))
			},
		)

		It("Interpolates a re-expressed channel-read variable", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 100},
				"in_val":    {types.U8(), 200},
				"out":       {types.String(), 102},
			})
			h := newRuntimeHarness(ctx, `
				sequence s() {
				    r := in_val + u8(1)
				    r = in_val + u8(100)
				    `+`f"r={r}"`+` -> out
				}
				start_cmd => s()`, resolver,
				channels.Digest{Key: 102, DataType: telem.StringT},
			)
			defer h.Close(ctx)

			trigger(h, ctx, 100)
			h.Ingest(200, telem.NewSeriesV[uint8](5))
			advance(h, ctx, telem.Millisecond)
			out, _ := h.Flush()
			Expect(lastString(out, 102)).To(Equal("r=105"))
		})

		It(
			"Reads and interpolates an inherited channel read/write from a nested stage",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd":  {types.U8(), 100},
					"sensor":     {types.U8(), 201},
					"out_direct": {types.U8(), 102},
					"out_fmt":    {types.String(), 103},
				})
				h := newRuntimeHarness(ctx, `
				sequence s() {
				    ia := sensor
				    stage {
				        ia -> out_direct
				        `+`f"a={ia}"`+` -> out_fmt
				    }
				}
				start_cmd => s()`, resolver,
					channels.Digest{Key: 102, DataType: telem.Uint8T},
					channels.Digest{Key: 103, DataType: telem.StringT},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				h.Ingest(201, telem.NewSeriesV[uint8](7))
				advance(h, ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 102)).To(Equal(uint8(7)))
				Expect(lastString(out, 103)).To(Equal("a=7"))
			},
		)

		It(
			"Reads an inherited channel-read variable from a nested stage",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 100},
					"in_val":    {types.U8(), 200},
					"out":       {types.U8(), 102},
				})
				h := newRuntimeHarness(ctx, `
				sequence s() {
				    r := in_val + u8(1)
				    stage {
				        r -> out
				    }
				}
				start_cmd => s()`, resolver,
					channels.Digest{Key: 102, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)

				trigger(h, ctx, 100)
				h.Ingest(200, telem.NewSeriesV[uint8](5))
				for range 5 {
					advance(h, ctx, telem.Millisecond)
				}
				out, _ := h.Flush()
				Expect(lastU8(out, 102)).To(Equal(uint8(6)))
			},
		)
	})

	// A triggered format string or expression samples a variable's latest value
	// at each fire; writes alone never fire it.
	Describe("Triggered expression variable reads", func() {
		fmtSrc := `
    sequence main() {
        v u8 := 3
        stage s1 {
            set_ch -> v
            go_ch -> ` + `f"v={v}"` + ` -> out
        }
    }
    start_cmd => main()`
		newH := func(ctx SpecContext, src string) *runtimeHarness {
			GinkgoHelper()
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 300},
				"set_ch":    {types.U8(), 301},
				"go_ch":     {types.U8(), 302},
				"out":       {types.String(), 303},
			})
			return newRuntimeHarness(ctx, src, resolver,
				channels.Digest{Key: 300, DataType: telem.Uint8T},
				channels.Digest{Key: 301, DataType: telem.Uint8T},
				channels.Digest{Key: 302, DataType: telem.Uint8T},
				channels.Digest{Key: 303, DataType: telem.StringT},
			)
		}
		pushNine := func(h *runtimeHarness, ctx SpecContext) {
			h.Ingest(301, telem.NewSeriesV[uint8](9))
			for range 5 {
				advance(h, ctx, telem.Millisecond)
			}
		}

		It("reads the latest value at each trigger", func(ctx SpecContext) {
			h := newH(ctx, fmtSrc)
			defer h.Close(ctx)
			trigger(h, ctx, 300)
			trigger(h, ctx, 302)
			out, _ := h.Flush()
			Expect(lastString(out, 303)).To(Equal("v=3"))
			pushNine(h, ctx)
			trigger(h, ctx, 302)
			out, _ = h.Flush()
			Expect(lastString(out, 303)).To(Equal("v=9"))
		})

		It(
			"fires exactly once per trigger and never on idle passes",
			func(ctx SpecContext) {
				h := newH(ctx, fmtSrc)
				defer h.Close(ctx)
				trigger(h, ctx, 300)
				trigger(h, ctx, 302)
				out, _ := h.Flush()
				Expect(countOf(out, 303, "v=3")).To(Equal(1))
				for range 10 {
					advance(h, ctx, telem.Millisecond)
				}
				out, _ = h.Flush()
				Expect(countOf(out, 303, "v=3")).To(BeZero())
			},
		)

		It("does not fire on a variable write alone", func(ctx SpecContext) {
			h := newH(ctx, fmtSrc)
			defer h.Close(ctx)
			trigger(h, ctx, 300)
			_, _ = h.Flush()
			pushNine(h, ctx)
			out, _ := h.Flush()
			Expect(out.Get(303).Series).To(BeEmpty(),
				"a write must not fire the triggered read")
		})

		It("re-emits an unchanged value on every trigger", func(ctx SpecContext) {
			h := newH(ctx, fmtSrc)
			defer h.Close(ctx)
			trigger(h, ctx, 300)
			trigger(h, ctx, 302)
			trigger(h, ctx, 302)
			out, _ := h.Flush()
			Expect(countOf(out, 303, "v=3")).To(Equal(2))
		})

		It(
			"reads the latest value through a triggered expression",
			func(ctx SpecContext) {
				h := newH(ctx, `
    sequence main() {
        v u8 := 3
        stage s1 {
            set_ch -> v
            go_ch -> str(v) -> out
        }
    }
    start_cmd => main()`)
				defer h.Close(ctx)
				trigger(h, ctx, 300)
				trigger(h, ctx, 302)
				out, _ := h.Flush()
				Expect(lastString(out, 303)).To(Equal("3"))
				pushNine(h, ctx)
				trigger(h, ctx, 302)
				out, _ = h.Flush()
				Expect(lastString(out, 303)).To(Equal("9"))
			},
		)

		It("reads the latest value of a stateful variable", func(ctx SpecContext) {
			h := newH(ctx, `
    sequence main() {
        v u8 $= 3
        stage s1 {
            set_ch -> v
            go_ch -> `+`f"v={v}"`+` -> out
        }
    }
    start_cmd => main()`)
			defer h.Close(ctx)
			trigger(h, ctx, 300)
			trigger(h, ctx, 302)
			out, _ := h.Flush()
			Expect(lastString(out, 303)).To(Equal("v=3"))
			pushNine(h, ctx)
			trigger(h, ctx, 302)
			out, _ = h.Flush()
			Expect(lastString(out, 303)).To(Equal("v=9"))
		})

		It(
			"samples every variable in a multi-placeholder format string",
			func(ctx SpecContext) {
				h := newH(ctx, `
    sequence main() {
        a u8 := 3
        b u8 := 3
        stage s1 {
            set_ch -> b
            go_ch -> `+`f"{a}-{b}"`+` -> out
        }
    }
    start_cmd => main()`)
				defer h.Close(ctx)
				trigger(h, ctx, 300)
				trigger(h, ctx, 302)
				out, _ := h.Flush()
				Expect(lastString(out, 303)).To(Equal("3-3"))
				pushNine(h, ctx)
				trigger(h, ctx, 302)
				out, _ = h.Flush()
				Expect(lastString(out, 303)).To(Equal("3-9"))
			},
		)

		It("reads the reset initial after stage re-entry", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 300},
				"set_ch":    {types.U8(), 301},
				"go_ch":     {types.U8(), 302},
				"out":       {types.String(), 303},
				"next_ch":   {types.U8(), 304},
				"back_ch":   {types.U8(), 305},
			})
			h := newRuntimeHarness(ctx, `
    sequence main() {
        stage s1 {
            v u8 := 3
            set_ch -> v
            go_ch -> `+`f"v={v}"`+` -> out
            next_ch => next
        }
        stage s2 {
            back_ch => s1
        }
    }
    start_cmd => main()`, resolver,
				channels.Digest{Key: 300, DataType: telem.Uint8T},
				channels.Digest{Key: 301, DataType: telem.Uint8T},
				channels.Digest{Key: 302, DataType: telem.Uint8T},
				channels.Digest{Key: 303, DataType: telem.StringT},
				channels.Digest{Key: 304, DataType: telem.Uint8T},
				channels.Digest{Key: 305, DataType: telem.Uint8T},
			)
			defer h.Close(ctx)
			trigger(h, ctx, 300)
			pushNine(h, ctx)
			trigger(h, ctx, 302)
			out, _ := h.Flush()
			Expect(lastString(out, 303)).To(Equal("v=9"))
			trigger(h, ctx, 304)
			trigger(h, ctx, 305)
			trigger(h, ctx, 302)
			out, _ = h.Flush()
			Expect(lastString(out, 303)).To(Equal("v=3"))
		})

		It("fires per interval tick with the live value", func(ctx SpecContext) {
			h := newH(ctx, `import time
    stage main() {
        x u8 := 3
        set_ch -> x
        time.interval(50ms) -> `+`f"v={x}"`+` -> out
    }
    1 => main()`)
			defer h.Close(ctx)
			advance(h, ctx, 0)
			advance(h, ctx, 60*telem.Millisecond)
			out, _ := h.Flush()
			Expect(countOf(out, 303, "v=3")).To(Equal(2))
			h.Ingest(301, telem.NewSeriesV[uint8](9))
			advance(h, ctx, 65*telem.Millisecond)
			advance(h, ctx, 115*telem.Millisecond)
			out, _ = h.Flush()
			Expect(countOf(out, 303, "v=9")).To(Equal(1))
			Expect(countOf(out, 303, "v=3")).To(BeZero())
		})
	})

	// A func brace input bound to a variable reads the variable's value at
	// each fire; the node fires only on its own trigger.
	Describe("Variable brace inputs", func() {
		src := `
    func echo(tag str) {n u8} str {
        return tag
    }
    sequence main() {
        v str := "initial"
        stage s1 {
            tag_ch -> v
            go_ch -> echo(tag=v) -> echo_out
        }
    }
    start_cmd => main()`
		newH := func(ctx SpecContext) *runtimeHarness {
			GinkgoHelper()
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 300},
				"tag_ch":    {types.String(), 301},
				"go_ch":     {types.U8(), 302},
				"echo_out":  {types.String(), 303},
			})
			return newRuntimeHarness(ctx, src, resolver,
				channels.Digest{Key: 300, DataType: telem.Uint8T},
				channels.Digest{Key: 301, DataType: telem.StringT},
				channels.Digest{Key: 302, DataType: telem.Uint8T},
				channels.Digest{Key: 303, DataType: telem.StringT},
			)
		}
		pushTag := func(h *runtimeHarness, ctx SpecContext, v string) {
			h.Ingest(301, telem.NewSeriesV(v))
			for range 5 {
				advance(h, ctx, telem.Millisecond)
			}
		}

		It("passes the variable's latest value at each fire", func(ctx SpecContext) {
			h := newH(ctx)
			defer h.Close(ctx)
			trigger(h, ctx, 300)
			pushTag(h, ctx, "alpha")
			trigger(h, ctx, 302)
			out, _ := h.Flush()
			Expect(lastString(out, 303)).To(Equal("alpha"))
			pushTag(h, ctx, "beta")
			trigger(h, ctx, 302)
			out, _ = h.Flush()
			Expect(lastString(out, 303)).To(Equal("beta"))
		})

		It("uses the declared initial before any write", func(ctx SpecContext) {
			h := newH(ctx)
			defer h.Close(ctx)
			trigger(h, ctx, 300)
			trigger(h, ctx, 302)
			out, _ := h.Flush()
			Expect(lastString(out, 303)).To(Equal("initial"))
		})

		It("fires the consumer exactly once per trigger", func(ctx SpecContext) {
			h := newH(ctx)
			defer h.Close(ctx)
			trigger(h, ctx, 300)
			pushTag(h, ctx, "alpha")
			trigger(h, ctx, 302)
			out, _ := h.Flush()
			Expect(countOf(out, 303, "alpha")).To(Equal(1))
			// Idle cycles must not re-fire the echo.
			for range 10 {
				advance(h, ctx, telem.Millisecond)
			}
			out, _ = h.Flush()
			Expect(countOf(out, 303, "alpha")).To(BeZero())
			// A fresh trigger still fires, exactly once.
			trigger(h, ctx, 302)
			out, _ = h.Flush()
			Expect(countOf(out, 303, "alpha")).To(Equal(1))
		})
	})

	Describe("Stateful variable brace inputs", func() {
		src := `
    func echo(tag str) {n u8} str {
        return tag
    }
    sequence main() {
        stage s1 {
            acc str $= "initial"
            tag_ch -> acc
            go_ch -> echo(tag=acc) -> echo_out
            hop_ch >= 1 => s2
        }
        stage s2 {
            back_ch >= 1 => s1
        }
    }
    start_cmd => main()`
		newH := func(ctx SpecContext) *runtimeHarness {
			GinkgoHelper()
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 310},
				"tag_ch":    {types.String(), 311},
				"go_ch":     {types.U8(), 312},
				"echo_out":  {types.String(), 313},
				"hop_ch":    {types.U8(), 314},
				"back_ch":   {types.U8(), 315},
			})
			return newRuntimeHarness(ctx, src, resolver,
				channels.Digest{Key: 310, DataType: telem.Uint8T},
				channels.Digest{Key: 311, DataType: telem.StringT},
				channels.Digest{Key: 312, DataType: telem.Uint8T},
				channels.Digest{Key: 313, DataType: telem.StringT},
				channels.Digest{Key: 314, DataType: telem.Uint8T},
				channels.Digest{Key: 315, DataType: telem.Uint8T},
			)
		}
		pushTag := func(h *runtimeHarness, ctx SpecContext, v string) {
			h.Ingest(311, telem.NewSeriesV(v))
			for range 5 {
				advance(h, ctx, telem.Millisecond)
			}
		}

		It(
			"passes the stateful variable's latest value at each fire",
			func(ctx SpecContext) {
				h := newH(ctx)
				defer h.Close(ctx)
				trigger(h, ctx, 310)
				pushTag(h, ctx, "alpha")
				trigger(h, ctx, 312)
				out, _ := h.Flush()
				Expect(lastString(out, 313)).To(Equal("alpha"))
				pushTag(h, ctx, "beta")
				trigger(h, ctx, 312)
				out, _ = h.Flush()
				Expect(lastString(out, 313)).To(Equal("beta"))
			},
		)

		It("uses the declared initial before any write", func(ctx SpecContext) {
			h := newH(ctx)
			defer h.Close(ctx)
			trigger(h, ctx, 310)
			trigger(h, ctx, 312)
			out, _ := h.Flush()
			Expect(lastString(out, 313)).To(Equal("initial"))
		})

		It("fires the consumer exactly once per trigger", func(ctx SpecContext) {
			h := newH(ctx)
			defer h.Close(ctx)
			trigger(h, ctx, 310)
			pushTag(h, ctx, "alpha")
			trigger(h, ctx, 312)
			out, _ := h.Flush()
			Expect(countOf(out, 313, "alpha")).To(Equal(1))
			for range 10 {
				advance(h, ctx, telem.Millisecond)
			}
			out, _ = h.Flush()
			Expect(countOf(out, 313, "alpha")).To(BeZero())
			trigger(h, ctx, 312)
			out, _ = h.Flush()
			Expect(countOf(out, 313, "alpha")).To(Equal(1))
		})

		It("retains the written value across a stage re-entry", func(ctx SpecContext) {
			h := newH(ctx)
			defer h.Close(ctx)
			trigger(h, ctx, 310)
			pushTag(h, ctx, "alpha")
			trigger(h, ctx, 312)
			out, _ := h.Flush()
			Expect(lastString(out, 313)).To(Equal("alpha"))
			// Hop s1 -> s2 -> s1; a := variable would reset to "initial" here.
			trigger(h, ctx, 314)
			trigger(h, ctx, 315)
			trigger(h, ctx, 312)
			out, _ = h.Flush()
			Expect(lastString(out, 313)).To(Equal("alpha"))
		})
	})

	Describe("Channel brace inputs", func() {
		newH := func(ctx SpecContext, src string) *runtimeHarness {
			GinkgoHelper()
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd":  {types.U8(), 320},
				"data_ch":    {types.F32(), 321},
				"reader_out": {types.F32(), 322},
				"go_ch":      {types.U8(), 323},
				"sink_ch":    {types.F32(), 324},
				"data2_ch":   {types.F32(), 325},
			})
			return newRuntimeHarness(ctx, src, resolver,
				channels.Digest{Key: 320, DataType: telem.Uint8T},
				channels.Digest{Key: 321, DataType: telem.Float32T},
				channels.Digest{Key: 322, DataType: telem.Float32T},
				channels.Digest{Key: 323, DataType: telem.Uint8T},
				channels.Digest{Key: 324, DataType: telem.Float32T},
				channels.Digest{Key: 325, DataType: telem.Float32T},
			)
		}
		pushData := func(h *runtimeHarness, ctx SpecContext, v float32) {
			h.Ingest(321, telem.NewSeriesV(v))
			for range 5 {
				advance(h, ctx, telem.Millisecond)
			}
		}
		run := func(ctx SpecContext, src string) {
			GinkgoHelper()
			h := newH(ctx, src)
			defer h.Close(ctx)
			trigger(h, ctx, 320)
			pushData(h, ctx, 1.5)
			trigger(h, ctx, 323)
			out, _ := h.Flush()
			Expect(lastF32(out, 322)).To(Equal(float32(1.5)))
			pushData(h, ctx, 2.5)
			trigger(h, ctx, 323)
			out, _ = h.Flush()
			Expect(lastF32(out, 322)).To(Equal(float32(2.5)))
		}

		It("reads the latest channel data at each fire", func(ctx SpecContext) {
			run(ctx, `
    func reader(channel chan f32) {n u8} f32 {
        return channel
    }
    sequence main() {
        stage s1 {
            go_ch -> reader(channel=data_ch) -> reader_out
        }
    }
    start_cmd => main()`)
		})

		It("reads the latest data through a channel alias", func(ctx SpecContext) {
			run(ctx, `
    func reader(channel chan f32) {n u8} f32 {
        return channel
    }
    sequence main() {
        a := data_ch
        stage s1 {
            go_ch -> reader(channel=a) -> reader_out
        }
    }
    start_cmd => main()`)
		})

		runWrite := func(ctx SpecContext, src string) {
			GinkgoHelper()
			h := newH(ctx, src)
			defer h.Close(ctx)
			trigger(h, ctx, 320)
			pushData(h, ctx, 1.5)
			out, _ := h.Flush()
			Expect(lastF32(out, 324)).To(Equal(float32(1.5)))
			pushData(h, ctx, 2.5)
			out, _ = h.Flush()
			Expect(lastF32(out, 324)).To(Equal(float32(2.5)))
		}

		It("writes each value to the channel", func(ctx SpecContext) {
			runWrite(ctx, `
    func writer(channel chan f32) {value f32} {
        channel = value
    }
    sequence main() {
        stage s1 {
            data_ch -> writer(channel=sink_ch)
        }
    }
    start_cmd => main()`)
		})

		It("writes each value through a channel alias", func(ctx SpecContext) {
			runWrite(ctx, `
    func writer(channel chan f32) {value f32} {
        channel = value
    }
    sequence main() {
        w := sink_ch
        stage s1 {
            data_ch -> writer(channel=w)
        }
    }
    start_cmd => main()`)
		})

		It(
			"writes through the declared binding, then the rebound one",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 330},
					"data_ch":   {types.F32(), 331},
					"sink_a":    {types.F32(), 332},
					"sink_b":    {types.F32(), 333},
					"hop_ch":    {types.U8(), 334},
				})
				h := newRuntimeHarness(ctx, `
    func writer(channel chan f32) {value f32} {
        channel = value
    }
    sequence main() {
        w := sink_a
        stage s1 {
            data_ch -> writer(channel=w)
            hop_ch >= 1 => s2
        }
        stage s2 {
            w = sink_b
            data_ch -> writer(channel=w)
        }
    }
    start_cmd => main()`, resolver,
					channels.Digest{Key: 330, DataType: telem.Uint8T},
					channels.Digest{Key: 331, DataType: telem.Float32T},
					channels.Digest{Key: 332, DataType: telem.Float32T},
					channels.Digest{Key: 333, DataType: telem.Float32T},
					channels.Digest{Key: 334, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)
				trigger(h, ctx, 330)
				h.Ingest(331, telem.NewSeriesV[float32](1.5))
				for range 5 {
					advance(h, ctx, telem.Millisecond)
				}
				out, _ := h.Flush()
				Expect(lastF32(out, 332)).To(Equal(float32(1.5)))
				trigger(h, ctx, 334)
				h.Ingest(331, telem.NewSeriesV[float32](2.5))
				for range 5 {
					advance(h, ctx, telem.Millisecond)
				}
				out, _ = h.Flush()
				Expect(lastF32(out, 333)).To(Equal(float32(2.5)))
			},
		)

		It(
			"reads through the rebound channel, not the declared one",
			func(ctx SpecContext) {
				h := newH(ctx, `
    func reader(channel chan f32) {n u8} f32 {
        return channel
    }
    sequence main() {
        a := data_ch
        stage s1 {
            a = data2_ch
            go_ch -> reader(channel=a) -> reader_out
        }
    }
    start_cmd => main()`)
				defer h.Close(ctx)
				trigger(h, ctx, 320)
				h.Ingest(325, telem.NewSeriesV[float32](7.5))
				for range 5 {
					advance(h, ctx, telem.Millisecond)
				}
				trigger(h, ctx, 323)
				out, _ := h.Flush()
				Expect(lastF32(out, 322)).To(Equal(float32(7.5)))
			},
		)
	})

	Describe("Timer brace inputs", func() {
		It(
			"adopts the reassigned interval period at the next fire",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 340},
					"tick_ch":   {types.U8(), 341},
				})
				h := newRuntimeHarness(ctx, `
    sequence main() {
        rate := i64 ns(100ms)
        stage s1 {
            interval(rate) -> tick_ch
            wait(1s) => sequence {
                rate = i64 ns(2s)
            }
        }
    }
    start_cmd => main()`, resolver,
					channels.Digest{Key: 340, DataType: telem.Uint8T},
					channels.Digest{Key: 341, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)
				// Stage entry: the interval fires immediately.
				trigger(h, ctx, 340)
				out, _ := h.Flush()
				Expect(out.Get(341).Series).ToNot(BeEmpty())
				// 100ms cadence while the declared period holds.
				advance(h, ctx, 141*telem.Millisecond)
				out, _ = h.Flush()
				Expect(out.Get(341).Series).ToNot(BeEmpty())
				advance(h, ctx, 171*telem.Millisecond)
				out, _ = h.Flush()
				Expect(out.Get(341).Series).To(BeEmpty(),
					"30ms after the last fire must not tick at a 100ms period")
				// The 1s wait fires and reassigns rate to 2s; the interval also
				// ticks here, which the flush drains.
				advance(h, ctx, 1101*telem.Millisecond)
				_, _ = h.Flush()
				advance(h, ctx, 1400*telem.Millisecond)
				out, _ = h.Flush()
				Expect(out.Get(341).Series).To(BeEmpty(),
					"the interval must adopt the reassigned 2s period")
				advance(h, ctx, 3*telem.Second)
				out, _ = h.Flush()
				Expect(out.Get(341).Series).To(BeEmpty())
				// 2s after the last fire: ticks again.
				advance(h, ctx, 3200*telem.Millisecond)
				out, _ = h.Flush()
				Expect(out.Get(341).Series).ToNot(BeEmpty())
			},
		)

		It(
			"fires the wait earlier when its duration is shortened mid-wait",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 342},
					"done_ch":   {types.U8(), 343},
				})
				h := newRuntimeHarness(ctx, `
    sequence main() {
        hold := i64 ns(5s)
        stage s1 {
            wait(300ms) => sequence {
                hold = i64 ns(1s)
            }
            wait(duration=hold) -> done_ch
        }
    }
    start_cmd => main()`, resolver,
					channels.Digest{Key: 342, DataType: telem.Uint8T},
					channels.Digest{Key: 343, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)
				trigger(h, ctx, 342)
				// The 300ms wait fires and shortens hold to 1s.
				advance(h, ctx, 400*telem.Millisecond)
				out, _ := h.Flush()
				Expect(out.Get(343).Series).To(BeEmpty())
				advance(h, ctx, 700*telem.Millisecond)
				out, _ = h.Flush()
				Expect(out.Get(343).Series).To(BeEmpty())
				// 1s after entry: fires under the shortened duration, not at 5s.
				advance(h, ctx, 1100*telem.Millisecond)
				out, _ = h.Flush()
				Expect(lastU8(out, 343)).To(Equal(uint8(1)))
			},
		)

		It(
			"holds the wait longer when its duration is lengthened mid-wait",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 344},
					"done_ch":   {types.U8(), 345},
				})
				h := newRuntimeHarness(ctx, `
    sequence main() {
        hold := i64 ns(500ms)
        stage s1 {
            wait(200ms) => sequence {
                hold = i64 ns(3s)
            }
            wait(duration=hold) -> done_ch
        }
    }
    start_cmd => main()`, resolver,
					channels.Digest{Key: 344, DataType: telem.Uint8T},
					channels.Digest{Key: 345, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)
				trigger(h, ctx, 344)
				// The 200ms wait fires and lengthens hold to 3s.
				advance(h, ctx, 260*telem.Millisecond)
				out, _ := h.Flush()
				Expect(out.Get(345).Series).To(BeEmpty())
				// 600ms after entry: the declared 500ms has passed, but the live
				// duration is now 3s.
				advance(h, ctx, 600*telem.Millisecond)
				out, _ = h.Flush()
				Expect(out.Get(345).Series).To(BeEmpty(),
					"the wait must adopt the lengthened duration")
				advance(h, ctx, 3100*telem.Millisecond)
				out, _ = h.Flush()
				Expect(lastU8(out, 345)).To(Equal(uint8(1)))
			},
		)

		It(
			"adopts the period of a reassigned interval rate at the next fire",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 346},
					"tick_ch":   {types.U8(), 347},
				})
				h := newRuntimeHarness(ctx, `
    sequence main() {
        rate := 10hz
        stage s1 {
            interval(period=rate) -> tick_ch
            wait(1s) => sequence {
                rate = 1hz
            }
        }
    }
    start_cmd => main()`, resolver,
					channels.Digest{Key: 346, DataType: telem.Uint8T},
					channels.Digest{Key: 347, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)
				trigger(h, ctx, 346)
				out, _ := h.Flush()
				Expect(out.Get(347).Series).ToNot(BeEmpty())
				// 10 hz is a 100 ms period.
				advance(h, ctx, 141*telem.Millisecond)
				out, _ = h.Flush()
				Expect(out.Get(347).Series).ToNot(BeEmpty())
				advance(h, ctx, 171*telem.Millisecond)
				out, _ = h.Flush()
				Expect(out.Get(347).Series).To(BeEmpty(),
					"30 ms after the last fire must not tick at 10 hz")
				// The wait sets the rate to 1 hz. The interval also ticks here.
				advance(h, ctx, 1101*telem.Millisecond)
				_, _ = h.Flush()
				advance(h, ctx, 1400*telem.Millisecond)
				out, _ = h.Flush()
				Expect(out.Get(347).Series).To(BeEmpty(),
					"the interval must adopt the 1 s period of 1 hz")
				advance(h, ctx, 2*telem.Second)
				out, _ = h.Flush()
				Expect(out.Get(347).Series).To(BeEmpty())
				advance(h, ctx, 2200*telem.Millisecond)
				out, _ = h.Flush()
				Expect(out.Get(347).Series).ToNot(BeEmpty())
			},
		)

		It("parks an interval that reads a rate of zero", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 348},
				"tick_ch":   {types.U8(), 349},
			})
			h := newRuntimeHarness(ctx, `
    sequence main() {
        rate := 10hz
        stage s1 {
            interval(period=rate) -> tick_ch
            wait(300ms) => sequence {
                rate = 0hz
            }
        }
    }
    start_cmd => main()`, resolver,
				channels.Digest{Key: 348, DataType: telem.Uint8T},
				channels.Digest{Key: 349, DataType: telem.Uint8T},
			)
			defer h.Close(ctx)
			trigger(h, ctx, 348)
			advance(h, ctx, 141*telem.Millisecond)
			out, _ := h.Flush()
			Expect(out.Get(349).Series).ToNot(BeEmpty())
			// The wait sets the rate to 0. The flush drains a tick at this time.
			advance(h, ctx, 401*telem.Millisecond)
			_, _ = h.Flush()
			advance(h, ctx, 2*telem.Second)
			out, _ = h.Flush()
			Expect(out.Get(349).Series).To(BeEmpty())
		})

		DescribeTable("fires an interval at the period of a rate",
			func(ctx SpecContext, declarations, period string) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 353},
					"tick_ch":   {types.U8(), 354},
				})
				h := newRuntimeHarness(ctx, declarations+`
    sequence main() {
        stage s1 {
            interval(period=`+period+`) -> tick_ch
        }
    }
    start_cmd => main()`, resolver,
					channels.Digest{Key: 353, DataType: telem.Uint8T},
					channels.Digest{Key: 354, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)
				// fired reports whether the interval fires in the cycle at elapsed.
				fired := func(elapsed telem.TimeSpan) bool {
					advance(h, ctx, elapsed)
					out, _ := h.Flush()
					return len(out.Get(354).Series) > 0
				}
				// The first fire is at 1 ms, and 50 hz is a 20 ms period.
				trigger(h, ctx, 353)
				_, _ = h.Flush()
				Expect(fired(20 * telem.Millisecond)).To(BeFalse())
				Expect(fired(21 * telem.Millisecond)).To(BeTrue())
				Expect(fired(40 * telem.Millisecond)).To(BeFalse())
				Expect(fired(41 * telem.Millisecond)).To(BeTrue())
			},
			Entry("a literal", "", "50hz"),
			Entry("a sum of rates", "", "25hz + 25hz"),
			Entry("a variable", "r := 50hz", "r"),
			Entry("a computed variable", "r := 25hz * 2", "r"),
		)

		It("stops an interval while a rate from a channel is zero", func(
			ctx SpecContext,
		) {
			resolver := channelSymbols(map[string]channelDef{
				"rate_ch": {types.I64(), 350},
				"tick_ch": {types.U8(), 351},
			})
			h := newRuntimeHarness(ctx,
				`interval(period=i64 hz(rate_ch)) -> tick_ch`, resolver,
				channels.Digest{Key: 350, DataType: telem.Int64T},
				channels.Digest{Key: 351, DataType: telem.Uint8T},
			)
			defer h.Close(ctx)
			// fired reports whether the interval fires in the cycle at elapsed.
			fired := func(elapsed telem.TimeSpan) bool {
				advance(h, ctx, elapsed)
				out, _ := h.Flush()
				return len(out.Get(351).Series) > 0
			}
			h.Ingest(350, telem.NewSeriesV[int64](10))
			Expect(fired(20 * telem.Millisecond)).To(BeTrue())
			Expect(fired(130 * telem.Millisecond)).To(BeTrue())
			h.Ingest(350, telem.NewSeriesV[int64](0))
			Expect(fired(140 * telem.Millisecond)).To(BeFalse())
			Expect(fired(3 * telem.Second)).To(BeFalse())
			Expect(h.scheduler.NextDeadline()).To(Equal(telem.TimeSpanMax))
			h.Ingest(350, telem.NewSeriesV[int64](10))
			Expect(fired(3010 * telem.Millisecond)).To(BeTrue())
			// The schedule keeps its phase from the fire at 120 ms.
			Expect(fired(3019 * telem.Millisecond)).To(BeFalse())
			Expect(fired(3020 * telem.Millisecond)).To(BeTrue())
			Expect(fired(3119 * telem.Millisecond)).To(BeFalse())
			Expect(fired(3120 * telem.Millisecond)).To(BeTrue())
		})
	})

	// A triggered mid-chain variable read emits the variable's live value on
	// each fire; the write itself never fires the chain.
	Describe("Mid-chain variable reads", func() {
		It("emits the live string value at each interval fire", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 350},
				"log_ch":    {types.String(), 351},
			})
			h := newRuntimeHarness(ctx, `
    sequence main() {
        text := "hello"
        stage s1 {
            interval(300ms) -> text -> log_ch
            wait(100ms) => sequence {
                text = "goodbye"
            }
        }
    }
    start_cmd => main()`, resolver,
				channels.Digest{Key: 350, DataType: telem.Uint8T},
				channels.Digest{Key: 351, DataType: telem.StringT},
			)
			defer h.Close(ctx)
			// Stage entry: the interval fires and the read emits the initial.
			trigger(h, ctx, 350)
			out, _ := h.Flush()
			Expect(lastString(out, 351)).To(Equal("hello"))
			// The wait fires and reassigns text; the write alone must not
			// re-fire the chain.
			advance(h, ctx, 171*telem.Millisecond)
			advance(h, ctx, 172*telem.Millisecond)
			advance(h, ctx, 173*telem.Millisecond)
			out, _ = h.Flush()
			Expect(out.Get(351).Series).To(BeEmpty(),
				"a variable write must not fire the reading chain")
			// Next interval fire: the read emits the reassigned value.
			advance(h, ctx, 331*telem.Millisecond)
			out, _ = h.Flush()
			Expect(lastString(out, 351)).To(Equal("goodbye"))
			Expect(countOf(out, 351, "hello")).To(Equal(0),
				"the stale initial must not be emitted after the write")
			// The reassigned value persists on later fires.
			advance(h, ctx, 700*telem.Millisecond)
			out, _ = h.Flush()
			Expect(lastString(out, 351)).To(Equal("goodbye"))
		})

		It("emits the live numeric value at each interval fire", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 352},
				"out_ch":    {types.U8(), 353},
			})
			h := newRuntimeHarness(ctx, `
    sequence main() {
        k u8 := 5
        stage s1 {
            interval(300ms) -> k -> out_ch
            wait(100ms) => sequence {
                k = 9
            }
        }
    }
    start_cmd => main()`, resolver,
				channels.Digest{Key: 352, DataType: telem.Uint8T},
				channels.Digest{Key: 353, DataType: telem.Uint8T},
			)
			defer h.Close(ctx)
			trigger(h, ctx, 352)
			out, _ := h.Flush()
			Expect(lastU8(out, 353)).To(Equal(uint8(5)))
			advance(h, ctx, 171*telem.Millisecond)
			advance(h, ctx, 172*telem.Millisecond)
			advance(h, ctx, 173*telem.Millisecond)
			out, _ = h.Flush()
			Expect(out.Get(353).Series).To(BeEmpty(),
				"a variable write must not fire the reading chain")
			advance(h, ctx, 331*telem.Millisecond)
			out, _ = h.Flush()
			Expect(lastU8(out, 353)).To(Equal(uint8(9)))
		})

		It(
			"keeps head reads write-driven while mid-chain reads stay trigger-driven",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 354},
					"slow_out":  {types.U8(), 355},
					"live_out":  {types.U8(), 356},
				})
				h := newRuntimeHarness(ctx, `
    sequence main() {
        k u8 := 5
        stage s1 {
            interval(10s) -> k -> slow_out
            k -> live_out
            wait(100ms) => sequence {
                k = 9
            }
        }
    }
    start_cmd => main()`, resolver,
					channels.Digest{Key: 354, DataType: telem.Uint8T},
					channels.Digest{Key: 355, DataType: telem.Uint8T},
					channels.Digest{Key: 356, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)
				// Entry: the interval fires once and reads the initial.
				trigger(h, ctx, 354)
				out, _ := h.Flush()
				Expect(lastU8(out, 355)).To(Equal(uint8(5)))
				// The reassignment fires the head read but not the interval chain.
				advance(h, ctx, 171*telem.Millisecond)
				advance(h, ctx, 172*telem.Millisecond)
				advance(h, ctx, 173*telem.Millisecond)
				out, _ = h.Flush()
				Expect(lastU8(out, 356)).To(Equal(uint8(9)),
					"the head read must fire on the write")
				Expect(out.Get(355).Series).To(BeEmpty(),
					"the write must not fire the interval chain")
				advance(h, ctx, 500*telem.Millisecond)
				out, _ = h.Flush()
				Expect(out.Get(355).Series).To(BeEmpty(),
					"a 10s interval must stay quiet at 500ms")
			},
		)

		It(
			"emits the live stateful variable value at each interval fire",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 357},
					"out_ch":    {types.U8(), 358},
				})
				h := newRuntimeHarness(ctx, `
    sequence main() {
        k u8 $= 5
        stage s1 {
            interval(300ms) -> k -> out_ch
            wait(100ms) => sequence {
                k = 9
            }
        }
    }
    start_cmd => main()`, resolver,
					channels.Digest{Key: 357, DataType: telem.Uint8T},
					channels.Digest{Key: 358, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)
				trigger(h, ctx, 357)
				out, _ := h.Flush()
				Expect(lastU8(out, 358)).To(Equal(uint8(5)))
				advance(h, ctx, 171*telem.Millisecond)
				advance(h, ctx, 172*telem.Millisecond)
				advance(h, ctx, 173*telem.Millisecond)
				out, _ = h.Flush()
				Expect(out.Get(358).Series).To(BeEmpty(),
					"a variable write must not fire the reading chain")
				advance(h, ctx, 331*telem.Millisecond)
				out, _ = h.Flush()
				Expect(lastU8(out, 358)).To(Equal(uint8(9)))
			},
		)
	})

	// A reactive read variable heads a chain; each source sample must fire
	// the chain exactly once.
	Describe("Reactive read chain cadence", func() {
		It("fires once per source sample", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"src_ch":  {types.F32(), 360},
				"out_str": {types.String(), 361},
			})
			h := newRuntimeHarness(ctx, `
    v := src_ch - f32(1)
    v -> "tick" -> out_str`, resolver,
				channels.Digest{Key: 360, DataType: telem.Float32T},
				channels.Digest{Key: 361, DataType: telem.StringT},
			)
			defer h.Close(ctx)
			h.Ingest(360, telem.NewSeriesV[float32](2.5))
			for range 5 {
				advance(h, ctx, telem.Millisecond)
			}
			out, _ := h.Flush()
			Expect(countOf(out, 361, "tick")).To(Equal(1),
				"one sample must fire the chain exactly once")
			for range 5 {
				advance(h, ctx, telem.Millisecond)
			}
			out, _ = h.Flush()
			Expect(countOf(out, 361, "tick")).To(Equal(0),
				"idle cycles must not re-fire the chain")
			h.Ingest(360, telem.NewSeriesV[float32](3.5))
			for range 5 {
				advance(h, ctx, telem.Millisecond)
			}
			out, _ = h.Flush()
			Expect(countOf(out, 361, "tick")).To(Equal(1),
				"the next sample must fire the chain exactly once")
		})

		It(
			"keeps the cadence when an unrelated timer chain adds cycles",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"src_ch":  {types.F32(), 362},
					"out_str": {types.String(), 363},
					"beat_ch": {types.U8(), 364},
				})
				h := newRuntimeHarness(ctx, `
    v := src_ch - f32(1)
    v -> "tick" -> out_str
    interval(50ms) -> beat_ch`, resolver,
					channels.Digest{Key: 362, DataType: telem.Float32T},
					channels.Digest{Key: 363, DataType: telem.StringT},
					channels.Digest{Key: 364, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)
				h.Ingest(362, telem.NewSeriesV[float32](2.5))
				for range 5 {
					advance(h, ctx, telem.Millisecond)
				}
				advance(h, ctx, 60*telem.Millisecond)
				advance(h, ctx, 120*telem.Millisecond)
				advance(h, ctx, 180*telem.Millisecond)
				out, _ := h.Flush()
				Expect(lastU8(out, 364)).To(Equal(uint8(1)),
					"the timer chain must be adding cycles")
				Expect(countOf(out, 363, "tick")).To(Equal(1),
					"timer cycles must not re-fire the reactive chain")
			},
		)

		It("fires once per distinct sample", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"src_ch":  {types.F32(), 365},
				"out_str": {types.String(), 366},
			})
			h := newRuntimeHarness(ctx, `
    v := src_ch - f32(1)
    v -> "tick" -> out_str`, resolver,
				channels.Digest{Key: 365, DataType: telem.Float32T},
				channels.Digest{Key: 366, DataType: telem.StringT},
			)
			defer h.Close(ctx)
			for _, sample := range []float32{2.5, 3.5, 4.5} {
				h.Ingest(365, telem.NewSeriesV(sample))
				for range 5 {
					advance(h, ctx, telem.Millisecond)
				}
			}
			out, _ := h.Flush()
			Expect(countOf(out, 366, "tick")).To(Equal(3))
		})

		It("re-fires on a recomputed identical value", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"src_ch":  {types.F32(), 367},
				"out_str": {types.String(), 368},
			})
			h := newRuntimeHarness(ctx, `
    v := src_ch - f32(1)
    v -> "tick" -> out_str`, resolver,
				channels.Digest{Key: 367, DataType: telem.Float32T},
				channels.Digest{Key: 368, DataType: telem.StringT},
			)
			defer h.Close(ctx)
			h.Ingest(367, telem.NewSeriesV[float32](2.5))
			for range 5 {
				advance(h, ctx, telem.Millisecond)
			}
			out, _ := h.Flush()
			Expect(countOf(out, 368, "tick")).To(Equal(1))
			h.Ingest(367, telem.NewSeriesV[float32](2.5))
			for range 5 {
				advance(h, ctx, telem.Millisecond)
			}
			out, _ = h.Flush()
			Expect(countOf(out, 368, "tick")).To(Equal(1),
				"a fresh sample fires even when the value is unchanged")
		})

		It(
			"fires once per sample when the chain lives in a stage",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 369},
					"src_ch":    {types.F32(), 370},
					"out_str":   {types.String(), 371},
				})
				h := newRuntimeHarness(ctx, `
    sequence main() {
        v := src_ch - f32(1)
        stage s1 {
            v -> "tick" -> out_str
        }
    }
    start_cmd => main()`, resolver,
					channels.Digest{Key: 369, DataType: telem.Uint8T},
					channels.Digest{Key: 370, DataType: telem.Float32T},
					channels.Digest{Key: 371, DataType: telem.StringT},
				)
				defer h.Close(ctx)
				trigger(h, ctx, 369)
				h.Ingest(370, telem.NewSeriesV[float32](2.5))
				for range 5 {
					advance(h, ctx, telem.Millisecond)
				}
				out, _ := h.Flush()
				Expect(countOf(out, 371, "tick")).To(Equal(1),
					"one sample must fire the staged chain exactly once")
				for range 5 {
					advance(h, ctx, telem.Millisecond)
				}
				out, _ = h.Flush()
				Expect(countOf(out, 371, "tick")).To(Equal(0),
					"idle cycles must not re-fire the staged chain")
				h.Ingest(370, telem.NewSeriesV[float32](3.5))
				for range 5 {
					advance(h, ctx, telem.Millisecond)
				}
				out, _ = h.Flush()
				Expect(countOf(out, 371, "tick")).To(Equal(1))
			},
		)
	})

	// A one-shot entry drives a func whose output rebinds a variable;
	// the loopback must not re-fire the chain.
	Describe("Variable capture dispatch", func() {
		src := `
    func stamp(tag str) {n u8} str {
        return tag
    }
    sequence main() {
        fp str := ""
        stage s1 {
            1 -> stamp(tag="parent") -> fp
            fp -> fp_out
        }
    }
    start_cmd => main()`

		It("executes a one-shot capture chain exactly once", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 400},
				"fp_out":    {types.String(), 401},
			})
			h := newRuntimeHarness(ctx, src, resolver,
				channels.Digest{Key: 400, DataType: telem.Uint8T},
				channels.Digest{Key: 401, DataType: telem.StringT},
			)
			defer h.Close(ctx)
			trigger(h, ctx, 400)
			out, _ := h.Flush()
			Expect(countOf(out, 401, "parent")).To(Equal(1))
			// Settle passes and later cycles must not re-run the capture.
			for range 10 {
				advance(h, ctx, telem.Millisecond)
			}
			out, _ = h.Flush()
			Expect(countOf(out, 401, "parent")).To(BeZero())
		})
	})

	Describe("Head call that reads a channel", func() {
		DescribeTable(
			"runs on each new value of the channel and on no other cycle",
			func(ctx SpecContext, fn, call string) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 420},
					"cpu":       {types.F32(), 421},
					"log":       {types.String(), 422},
					"other":     {types.F32(), 423},
					"other_out": {types.F32(), 424},
				})
				h := newRuntimeHarness(ctx, fn+`
    sequence main() {
        stage s1 {
            `+call+`
            other -> other_out
        }
    }
    start_cmd => main()`, resolver,
					channels.Digest{Key: 420, DataType: telem.Uint8T},
					channels.Digest{Key: 421, DataType: telem.Float32T},
					channels.Digest{Key: 422, DataType: telem.StringT},
					channels.Digest{Key: 423, DataType: telem.Float32T},
					channels.Digest{Key: 424, DataType: telem.Float32T},
				)
				defer h.Close(ctx)
				trigger(h, ctx, 420)
				h.Flush()
				h.Ingest(421, telem.NewSeriesV[float32](1))
				advance(h, ctx, telem.Millisecond)
				advance(h, ctx, telem.Millisecond)
				h.Ingest(423, telem.NewSeriesV[float32](9))
				advance(h, ctx, telem.Millisecond)
				h.Ingest(421, telem.NewSeriesV[float32](2))
				advance(h, ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(drainStrings(out, 422)).To(Equal([]string{"S1: 1.0", "S1: 2.0"}))
				Expect(out.Get(424).Series).To(HaveLen(1))
			},
			Entry(
				"no inputs",
				`func check() { log = f"S1: {cpu:.1f}" }`,
				`check()`,
			),
			Entry(
				"a literal input",
				`func check(prefix str) { log = f"{prefix}: {cpu:.1f}" }`,
				`check("S1")`,
			),
			Entry(
				"a named channel input",
				`func check(prefix str, x chan f32) { log = f"{prefix}: {x:.1f}" }`,
				`check(prefix="S1", x=cpu)`,
			),
			Entry(
				"a positional channel input",
				`func check(prefix str, x chan f32) { log = f"{prefix}: {x:.1f}" }`,
				`check("S1", cpu)`,
			),
			Entry(
				"a declared trigger that keeps its default",
				`func check() {offset f32 = 0.0} { log = f"S1: {cpu + offset:.1f}" }`,
				`check()`,
			),
			Entry(
				"a channel that a called function reads",
				`func read() f32 { return cpu }
    func check() { log = f"S1: {read():.1f}" }`,
				`check()`,
			),
		)
	})

	Describe("Call with a parameter named input", func() {
		// run starts the stage, then gives cpu the value 1 and trig the value 9.
		run := func(ctx SpecContext, fn, flow string) []string {
			GinkgoHelper()
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), 430},
				"cpu":       {types.F32(), 431},
				"trig":      {types.F32(), 432},
				"log":       {types.String(), 433},
			})
			h := newRuntimeHarness(ctx, fn+`
    sequence main() {
        stage s1 {
            `+flow+`
        }
    }
    start_cmd => main()`, resolver,
				channels.Digest{Key: 430, DataType: telem.Uint8T},
				channels.Digest{Key: 431, DataType: telem.Float32T},
				channels.Digest{Key: 432, DataType: telem.Float32T},
				channels.Digest{Key: 433, DataType: telem.StringT},
			)
			defer h.Close(ctx)
			trigger(h, ctx, 430)
			h.Flush()
			h.Ingest(431, telem.NewSeriesV[float32](1))
			h.Ingest(432, telem.NewSeriesV[float32](9))
			advance(h, ctx, telem.Millisecond)
			out, _ := h.Flush()
			return drainStrings(out, 433)
		}

		DescribeTable(
			"keeps the value passed for the parameter",
			func(ctx SpecContext, fn, flow, want string) {
				Expect(run(ctx, fn, flow)).To(Equal([]string{want}))
			},
			Entry(
				"first of two, by position, with no trigger",
				`func f(input f32, b f32) str {
        return f"{input:.0f} {b:.0f} {cpu:.0f}"
    }`,
				`f(5.0, 6.0) -> log`,
				"5 6 1",
			),
			Entry(
				"first of two, by name, with no trigger",
				`func f(input f32, b f32) str {
        return f"{input:.0f} {b:.0f} {cpu:.0f}"
    }`,
				`f(b=6.0, input=5.0) -> log`,
				"5 6 1",
			),
			Entry(
				"middle of three, with no trigger",
				`func f(a f32, input f32, b f32) str {
        return f"{a:.0f} {input:.0f} {b:.0f} {cpu:.0f}"
    }`,
				`f(4.0, 5.0, 6.0) -> log`,
				"4 5 6 1",
			),
			Entry(
				"last of two, with no trigger",
				`func f(a f32, input f32) str {
        return f"{a:.0f} {input:.0f} {cpu:.0f}"
    }`,
				`f(4.0, 5.0) -> log`,
				"4 5 1",
			),
			Entry(
				"last of two, on a bare call",
				`func f(a f32, input f32) {
        log = f"{a:.0f} {input:.0f} {cpu:.0f}"
    }`,
				`f(4.0, 5.0)`,
				"4 5 1",
			),
			Entry(
				"a channel between two literals, with no trigger",
				`func f(a f32, input chan f32, b f32) str {
        return f"{a:.0f} {input:.0f} {b:.0f}"
    }`,
				`f(4.0, cpu, 6.0) -> log`,
				"4 1 6",
			),
			Entry(
				"a declared trigger with a default, with no trigger",
				`func f(b f32) {input f32 = 5.0} str {
        return f"{input:.0f} {b:.0f} {cpu:.0f}"
    }`,
				`f(6.0) -> log`,
				"5 6 1",
			),
			Entry(
				"a second declared trigger, with no trigger",
				`func f(b f32) {x f32 = 7.0, input f32 = 5.0} str {
        return f"{x:.0f} {input:.0f} {b:.0f} {cpu:.0f}"
    }`,
				`f(6.0) -> log`,
				"7 5 6 1",
			),
			Entry(
				"middle of three, with a -> trigger",
				`func f(a f32, input f32, b f32) str {
        return f"{a:.0f} {input:.0f} {b:.0f}"
    }`,
				`trig -> f(4.0, 5.0, 6.0) -> log`,
				"4 5 6",
			),
			Entry(
				"middle of three, with a => trigger",
				`func f(a f32, input f32, b f32) str {
        return f"{a:.0f} {input:.0f} {b:.0f}"
    }`,
				`trig => f(4.0, 5.0, 6.0) -> log`,
				"4 5 6",
			),
			Entry(
				"a channel after a literal, with a -> trigger",
				`func f(a f32, input chan f32) str {
        return f"{a:.0f} {input:.0f}"
    }`,
				`trig -> f(4.0, cpu) -> log`,
				"4 1",
			),
			Entry(
				"a type that differs from the trigger",
				`func f(input u8, b f32) str {
        return f"{input} {b:.0f}"
    }`,
				`trig -> f(5, 6.0) -> log`,
				"5 6",
			),
		)

		It("feeds a declared trigger named input from its wire", func(ctx SpecContext) {
			Expect(run(
				ctx,
				`func f(b f32) {input f32} str {
        return f"{input:.0f} {b:.0f}"
    }`,
				`trig -> f(6.0) -> log`,
			)).To(Equal([]string{"9 6"}))
		})
	})

	// An entry node (no incoming edges, no channel reads) fires once per activation.
	Describe("Entry node one-shot", func() {
		It(
			"fires a config-only function once per stage activation",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 402},
					"log":       {types.String(), 403},
					"data":      {types.F32(), 404},
					"out_str":   {types.String(), 405},
				})
				h := newRuntimeHarness(ctx, `
    func event_log(msg str) {
        log = msg
    }
    func seen() {v f32} str {
        return "seen"
    }
    sequence main() {
        stage s1 {
            event_log("armed")
            data -> seen() -> out_str
        }
    }
    start_cmd => main()`, resolver,
					channels.Digest{Key: 402, DataType: telem.Uint8T},
					channels.Digest{Key: 403, DataType: telem.StringT},
					channels.Digest{Key: 404, DataType: telem.Float32T},
					channels.Digest{Key: 405, DataType: telem.StringT},
				)
				defer h.Close(ctx)
				trigger(h, ctx, 402)
				out, _ := h.Flush()
				Expect(countOf(out, 403, "armed")).To(Equal(1))
				for range 3 {
					h.Ingest(404, telem.NewSeriesV[float32](1.5))
					for range 5 {
						advance(h, ctx, telem.Millisecond)
					}
				}
				out, _ = h.Flush()
				Expect(countOf(out, 405, "seen")).To(Equal(3),
					"each sample must tick the channel-driven flow")
				Expect(countOf(out, 403, "armed")).To(BeZero(),
					"scheduler ticks must not re-fire the config-only entry")
			},
		)

		It(
			"re-fires a config-only function on stage re-entry",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 406},
					"go_b":      {types.U8(), 407},
					"go_a":      {types.U8(), 408},
					"log":       {types.String(), 409},
				})
				h := newRuntimeHarness(ctx, `
    func event_log(msg str) {
        log = msg
    }
    sequence main() {
        stage a {
            event_log("a")
            go_b => b
        }
        stage b {
            go_a => a
        }
    }
    start_cmd => main()`, resolver,
					channels.Digest{Key: 406, DataType: telem.Uint8T},
					channels.Digest{Key: 407, DataType: telem.Uint8T},
					channels.Digest{Key: 408, DataType: telem.Uint8T},
					channels.Digest{Key: 409, DataType: telem.StringT},
				)
				defer h.Close(ctx)
				trigger(h, ctx, 406)
				trigger(h, ctx, 407)
				trigger(h, ctx, 408)
				out, _ := h.Flush()
				Expect(countOf(out, 409, "a")).To(Equal(2),
					"stage re-entry must re-fire the config-only entry")
			},
		)

		It(
			"fires a bare time.now source once per activation",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 410},
					"ts_out":    {types.I64(), 411},
				})
				h := newRuntimeHarness(ctx, `import time
    sequence main() {
        stage s1 {
            time.now() -> ts_out
        }
    }
    start_cmd => main()`, resolver,
					channels.Digest{Key: 410, DataType: telem.Uint8T},
					channels.Digest{Key: 411, DataType: telem.Int64T},
				)
				defer h.Close(ctx)
				trigger(h, ctx, 410)
				out, _ := h.Flush()
				samples := int64(0)
				for _, s := range out.Get(411).Series {
					samples += s.Len()
				}
				Expect(samples).To(Equal(int64(1)))
				advance(h, ctx, 10*telem.Millisecond)
				advance(h, ctx, 20*telem.Millisecond)
				advance(h, ctx, 50*telem.Millisecond)
				out, _ = h.Flush()
				Expect(out.Get(411).Series).To(BeEmpty(),
					"idle cycles must not re-fire the one-shot source")
			},
		)

		// Threshold math for the interval beside the one-shot:
		//   fire when = elapsed - lastFired >= period = 50ms
		//   the first usable run anchors the schedule, so activation fires immediately
		// Fires land at ~1ms (activation), 60ms, 120ms, and 180ms; the 10ms tick
		// is only 9ms past the last fire and stays below the threshold.
		It(
			"keeps an interval repeating beside a one-shot source",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 412},
					"tick_ch":   {types.U8(), 413},
					"log":       {types.String(), 414},
				})
				h := newRuntimeHarness(ctx, `
    func event_log(msg str) {
        log = msg
    }
    sequence main() {
        stage s1 {
            interval(50ms) -> tick_ch
            event_log("once")
        }
    }
    start_cmd => main()`, resolver,
					channels.Digest{Key: 412, DataType: telem.Uint8T},
					channels.Digest{Key: 413, DataType: telem.Uint8T},
					channels.Digest{Key: 414, DataType: telem.StringT},
				)
				defer h.Close(ctx)
				trigger(h, ctx, 412)
				advance(h, ctx, 10*telem.Millisecond)
				advance(h, ctx, 60*telem.Millisecond)
				advance(h, ctx, 120*telem.Millisecond)
				advance(h, ctx, 180*telem.Millisecond)
				out, _ := h.Flush()
				ticks := int64(0)
				for _, s := range out.Get(413).Series {
					ticks += s.Len()
				}
				Expect(ticks).To(BeNumerically(">=", 3),
					"the interval must keep repeating")
				Expect(countOf(out, 414, "once")).To(Equal(1),
					"timer cycles must not re-fire the config-only entry")
			},
		)

		// Threshold math for the wait:
		//   fire when = elapsed - startTime >= duration = 100ms
		// startTime lands at ~1ms during activation, so 20ms is safely below the
		// threshold and 160ms safely past it.
		It(
			"fires time.wait once at its deadline and never again",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"start_cmd": {types.U8(), 415},
					"done_ch":   {types.U8(), 416},
				})
				h := newRuntimeHarness(ctx, `
    sequence main() {
        stage s1 {
            wait(100ms) -> done_ch
        }
    }
    start_cmd => main()`, resolver,
					channels.Digest{Key: 415, DataType: telem.Uint8T},
					channels.Digest{Key: 416, DataType: telem.Uint8T},
				)
				defer h.Close(ctx)
				trigger(h, ctx, 415)
				advance(h, ctx, 20*telem.Millisecond)
				out, _ := h.Flush()
				Expect(out.Get(416).Series).To(BeEmpty(),
					"wait must not fire below its deadline")
				advance(h, ctx, 160*telem.Millisecond)
				out, _ = h.Flush()
				samples := int64(0)
				for _, s := range out.Get(416).Series {
					samples += s.Len()
				}
				Expect(samples).To(Equal(int64(1)))
				advance(h, ctx, 300*telem.Millisecond)
				advance(h, ctx, 500*telem.Millisecond)
				out, _ = h.Flush()
				Expect(out.Get(416).Series).To(BeEmpty(),
					"a fired wait must stay quiet")
			},
		)
	})

	// A stage sees only samples taken after it was entered. A batch sampled before
	// entry but delivered after it must not reach the stage.
	Describe("Stage entry samples", func() {
		const (
			startCmd = 420
			goCmd    = 421
			ptIdx    = 422
			pt       = 423
			ptSeen   = 424
		)
		newH := func(ctx SpecContext) *runtimeHarness {
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd": {types.U8(), startCmd},
				"go_cmd":    {types.U8(), goCmd},
				"pt":        {types.F32(), pt},
				"pt_seen":   {types.F32(), ptSeen},
			})
			return newRuntimeHarness(ctx, `
    sequence main() {
        stage a {
            go_cmd == 1 => next
        }
        stage b {
            pt -> pt_seen
        }
    }
    start_cmd == 1 => main()`, resolver,
				channels.Digest{Key: startCmd, DataType: telem.Uint8T},
				channels.Digest{Key: goCmd, DataType: telem.Uint8T},
				channels.Digest{Key: ptIdx, DataType: telem.TimestampT},
				channels.Digest{Key: pt, DataType: telem.Float32T, Index: ptIdx},
				channels.Digest{Key: ptSeen, DataType: telem.Float32T},
			)
		}
		seen := func(h *runtimeHarness) []float32 {
			out, _ := h.Flush()
			series := out.Get(ptSeen)
			got := make([]float32, 0, series.Len())
			for _, s := range series.Series {
				got = append(got, s.Unmarshal[float32]()...)
			}
			return got
		}

		It("Should drop a batch taken entirely before entry", func(ctx SpecContext) {
			h := newH(ctx)
			defer h.Close(ctx)
			trigger(h, ctx, startCmd)
			pre := h.cycleNow
			trigger(h, ctx, goCmd)
			h.IngestIndexed(
				ptIdx,
				telem.NewSeriesV(
					pre-36*telem.MillisecondTS,
					pre-25*telem.MillisecondTS,
					pre-14*telem.MillisecondTS,
				),
				pt,
				telem.NewSeriesV[float32](289.6, 289.6, 289.6),
			)
			for range 5 {
				advance(h, ctx, telem.Millisecond)
			}
			Expect(seen(h)).To(BeEmpty())
		})

		It(
			"Should emit only the samples taken at or after entry from a straddling batch",
			func(ctx SpecContext) {
				h := newH(ctx)
				defer h.Close(ctx)
				trigger(h, ctx, startCmd)
				pre := h.cycleNow
				trigger(h, ctx, goCmd)
				post := h.cycleNow
				h.IngestIndexed(
					ptIdx,
					telem.NewSeriesV(
						pre-10*telem.MillisecondTS,
						pre,
						post,
						post+telem.MillisecondTS,
					),
					pt,
					telem.NewSeriesV[float32](1, 2, 3, 4),
				)
				for range 5 {
					advance(h, ctx, telem.Millisecond)
				}
				Expect(seen(h)).To(Equal([]float32{3, 4}))
			},
		)
	})

	Describe("Parameters", func() {
		const (
			startA uint32 = 100 + iota
			startB
			tank
			gate
			valveA
			valveB
			outA
			outB
			log
			override
		)
		resolver := channelSymbols(map[string]channelDef{
			"start_a":  {types.U8(), int(startA)},
			"start_b":  {types.U8(), int(startB)},
			"tank":     {types.F32(), int(tank)},
			"gate":     {types.U8(), int(gate)},
			"valve_a":  {types.U8(), int(valveA)},
			"valve_b":  {types.U8(), int(valveB)},
			"out_a":    {types.F32(), int(outA)},
			"out_b":    {types.F32(), int(outB)},
			"log":      {types.String(), int(log)},
			"override": {types.F32(), int(override)},
		})
		open := func(ctx SpecContext, source string) *runtimeHarness {
			GinkgoHelper()
			h := newRuntimeHarness(ctx, source, resolver,
				channels.Digest{Key: startA, DataType: telem.Uint8T},
				channels.Digest{Key: startB, DataType: telem.Uint8T},
				channels.Digest{Key: tank, DataType: telem.Float32T},
				channels.Digest{Key: gate, DataType: telem.Uint8T},
				channels.Digest{Key: valveA, DataType: telem.Uint8T},
				channels.Digest{Key: valveB, DataType: telem.Uint8T},
				channels.Digest{Key: outA, DataType: telem.Float32T},
				channels.Digest{Key: outB, DataType: telem.Float32T},
				channels.Digest{Key: log, DataType: telem.StringT},
				channels.Digest{Key: override, DataType: telem.Float32T},
			)
			DeferCleanup(func() { h.Close(ctx) })
			return h
		}
		// level ingests a tank level and lets the program settle.
		level := func(h *runtimeHarness, ctx SpecContext, value float32) {
			h.Ingest(tank, telem.NewSeriesV(value))
			for range 5 {
				advance(h, ctx, telem.Millisecond)
			}
		}
		// written reports whether the last flush holds a write to key.
		written := func(fr telem.Frame[uint32], key uint32) bool {
			return len(fr.Get(key).Series) > 0
		}

		const fill = `
		sequence fill(limit f32, valve chan u8) {
		    stage open {
		        1 -> valve
		        tank > limit => next
		    }
		    stage close {
		        0 -> valve
		    }
		}`

		It("Should not run a declared copy of a body that no flow starts", func(
			ctx SpecContext,
		) {
			h := open(ctx, fill+`
			a := fill(10, valve_a)`)
			level(h, ctx, 50)
			out, _ := h.Flush()
			Expect(written(out, valveA)).To(BeFalse())
		})

		It("Should start the copy of a body that a variable names", func(
			ctx SpecContext,
		) {
			h := open(ctx, fill+`
			a := fill(10, valve_a)
			start_a == 1 => a`)
			trigger(h, ctx, startA)
			out, _ := h.Flush()
			Expect(lastU8(out, valveA)).To(Equal(uint8(1)))

			level(h, ctx, 15)
			out, _ = h.Flush()
			Expect(lastU8(out, valveA)).To(Equal(uint8(0)))
		})

		It("Should bind the named arguments of a variable that names a copy", func(
			ctx SpecContext,
		) {
			h := open(ctx, fill+`
			a := fill(valve=valve_a, limit=10)
			start_a == 1 => a`)
			trigger(h, ctx, startA)
			out, _ := h.Flush()
			Expect(lastU8(out, valveA)).To(Equal(uint8(1)))

			level(h, ctx, 15)
			out, _ = h.Flush()
			Expect(lastU8(out, valveA)).To(Equal(uint8(0)))
		})

		It("Should start one copy of a body from two flows that name a variable", func(
			ctx SpecContext,
		) {
			h := open(ctx, fill+`
			a := fill(10, valve_a)
			start_a == 1 => a
			start_b == 1 => a`)
			trigger(h, ctx, startA)
			out, _ := h.Flush()
			Expect(lastU8(out, valveA)).To(Equal(uint8(1)))

			trigger(h, ctx, startB)
			out, _ = h.Flush()
			Expect(written(out, valveA)).To(BeFalse())
		})

		It(
			"Should not start a running copy of a body that a variable names again",
			func(
				ctx SpecContext,
			) {
				h := open(ctx, fill+`
			a := fill(10, valve_a)
			start_a == 1 => a`)
				trigger(h, ctx, startA)
				level(h, ctx, 15)
				out, _ := h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(0)))

				level(h, ctx, 5)
				trigger(h, ctx, startA)
				out, _ = h.Flush()
				Expect(written(out, valveA)).To(BeFalse())
			},
		)

		It("Should give each copy of a stage its own copy of the body that it calls",
			func(ctx SpecContext) {
				h := open(ctx, fill+`
				stage arm(l f32, v chan u8) {
				    gate == 1 => fill(l, v)
				}
				start_a == 1 => arm(10, valve_a)
				start_b == 1 => arm(30, valve_b)`)
				trigger(h, ctx, startA)
				trigger(h, ctx, startB)
				trigger(h, ctx, gate)
				out, _ := h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(1)))
				Expect(lastU8(out, valveB)).To(Equal(uint8(1)))

				level(h, ctx, 15)
				out, _ = h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(0)))
				Expect(written(out, valveB)).To(BeFalse())

				level(h, ctx, 35)
				out, _ = h.Flush()
				Expect(lastU8(out, valveB)).To(Equal(uint8(0)))
			},
		)

		Describe("A member of a stage or sequence", func() {
			It(
				"Should go to a variable of a sequence and end the stage of the line",
				func(
					ctx SpecContext,
				) {
					h := open(ctx, fill+`
				sequence main() {
				    stage idle {
				        tank -> out_a
				        gate == 1 => a
				    }
				    a := fill(10, valve_a)
				}
				start_a == 1 => main()`)
					trigger(h, ctx, startA)
					level(h, ctx, 5)
					out, _ := h.Flush()
					Expect(written(out, outA)).To(BeTrue())
					Expect(written(out, valveA)).To(BeFalse())

					trigger(h, ctx, gate)
					out, _ = h.Flush()
					Expect(lastU8(out, valveA)).To(Equal(uint8(1)))

					level(h, ctx, 15)
					out, _ = h.Flush()
					Expect(written(out, outA)).To(BeFalse())
					Expect(lastU8(out, valveA)).To(Equal(uint8(0)))
				},
			)

			It("Should stop a variable of a sequence when the sequence stops", func(
				ctx SpecContext,
			) {
				h := open(ctx, fill+`
				sequence run() {
				    stage idle {
				        gate == 1 => a
				    }
				    a := fill(10, valve_a)
				}
				sequence main() {
				    stage one {
				        run()
				        start_b == 1 => next
				    }
				    stage two {
				        tank -> out_a
				    }
				}
				start_a == 1 => main()`)
				trigger(h, ctx, startA)
				trigger(h, ctx, gate)
				out, _ := h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(1)))

				trigger(h, ctx, startB)
				level(h, ctx, 15)
				out, _ = h.Flush()
				Expect(lastF32(out, outA)).To(Equal(float32(15)))
				Expect(written(out, valveA)).To(BeFalse())
			})

			It("Should give each copy of a sequence its own variable", func(
				ctx SpecContext,
			) {
				h := open(ctx, fill+`
				sequence arm(l f32, v chan u8) {
				    stage idle {
				        gate == 1 => a
				    }
				    a := fill(l, v)
				}
				start_a == 1 => arm(10, valve_a)
				start_b == 1 => arm(30, valve_b)`)
				trigger(h, ctx, startA)
				trigger(h, ctx, startB)
				trigger(h, ctx, gate)
				out, _ := h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(1)))
				Expect(lastU8(out, valveB)).To(Equal(uint8(1)))

				level(h, ctx, 15)
				out, _ = h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(0)))
				Expect(written(out, valveB)).To(BeFalse())
			})

			It("Should keep a copy that starts at a member at the member it goes to",
				func(ctx SpecContext) {
					h := open(ctx, `
					sequence run() {
					    stage open {
					        1 -> valve_a
					    }
					    stage close {
					        0 -> valve_a
					        gate == 1 => hold
					    }
					    stage hold {
					        2 -> valve_a
					    }
					}
					a := run()
					start_b == 1 => a.close`)
					trigger(h, ctx, startB)
					out, _ := h.Flush()
					Expect(lastU8(out, valveA)).To(Equal(uint8(0)))

					trigger(h, ctx, gate)
					out, _ = h.Flush()
					Expect(lastU8(out, valveA)).To(Equal(uint8(2)))

					level(h, ctx, 5)
					out, _ = h.Flush()
					Expect(written(out, valveA)).To(BeFalse())
				},
			)
		})

		Describe("A stage or sequence where it is written", func() {
			// pulse opens its valve until tank is above 10, and ends when tank is below
			// 5.
			const pulse = `
			sequence pulse(valve chan u8) {
			    stage open {
			        1 -> valve
			        tank > 10 => next
			    }
			    stage close {
			        0 -> valve
			        tank < 5 => next
			    }
			}`
			// expectPulse runs the pulse on valve_a to its end, from its first stage.
			expectPulse := func(h *runtimeHarness, ctx SpecContext) {
				GinkgoHelper()
				out, _ := h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(1)))
				level(h, ctx, 15)
				out, _ = h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(0)))
				Expect(written(out, outA)).To(BeFalse())
				level(h, ctx, 2)
				h.Flush()
			}

			DescribeTable("Should run a step of a sequence where it is written",
				func(ctx SpecContext, step string) {
					h := open(ctx, pulse+`
					sequence main() {
					    stage wait {
					        gate == 1 => next
					    }
					    `+step+`
					    stage done {
					        tank -> out_a
					    }
					}
					start_a == 1 => main()`)
					trigger(h, ctx, startA)
					out, _ := h.Flush()
					Expect(written(out, valveA)).To(BeFalse())

					trigger(h, ctx, gate)
					expectPulse(h, ctx)
					level(h, ctx, 3)
					out, _ = h.Flush()
					Expect(lastF32(out, outA)).To(Equal(float32(3)))
				},
				Entry("a call", "pulse(valve_a)"),
				Entry("a variable", "p := pulse(valve_a)"),
			)

			It("Should run a call alone on a line while its stage runs", func(
				ctx SpecContext,
			) {
				h := open(ctx, pulse+`
				stage main() {
				    pulse(valve_a)
				    tank -> out_b
				}
				start_a == 1 => main()`)
				trigger(h, ctx, startA)
				out, _ := h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(1)))

				level(h, ctx, 15)
				out, _ = h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(0)))
				Expect(lastF32(out, outB)).To(Equal(float32(15)))
			})

			It("Should go to a variable from a line above it and a line below it", func(
				ctx SpecContext,
			) {
				h := open(ctx, pulse+`
				sequence main() {
				    stage wait {
				        gate == 1 => p
				    }
				    stage skipped {
				        1 -> valve_b
				    }
				    p := pulse(valve_a)
				    stage done {
				        tank -> out_a
				        start_b == 1 => p
				    }
				}
				start_a == 1 => main()`)
				trigger(h, ctx, startA)
				trigger(h, ctx, gate)
				expectPulse(h, ctx)
				level(h, ctx, 3)
				out, _ := h.Flush()
				Expect(lastF32(out, outA)).To(Equal(float32(3)))
				Expect(written(out, valveB)).To(BeFalse())

				trigger(h, ctx, startB)
				expectPulse(h, ctx)
			})

			DescribeTable(
				"Should go to a variable from the step that gets it",
				func(ctx SpecContext, key uint32, after bool) {
					h := open(ctx, `
					stage safe(valve chan u8) {
					    0 -> valve
					}
					sequence work(valve chan u8, on_fault stage) {
					    stage open {
					        1 -> valve
					        gate == 1 => next
					        start_b == 1 => on_fault
					    }
					}
					sequence main() {
					    w := work(valve_a, s)
					    stage after {
					        tank -> out_a
					    }
					    s := safe(valve_a)
					}
					start_a == 1 => main()`)
					trigger(h, ctx, startA)
					out, _ := h.Flush()
					Expect(lastU8(out, valveA)).To(Equal(uint8(1)))

					trigger(h, ctx, key)
					level(h, ctx, 3)
					out, _ = h.Flush()
					// Only the stage after writes out_a, and only safe writes valve_a
					// again.
					Expect(written(out, outA)).To(Equal(after))
					Expect(written(out, valveA)).To(Equal(!after))
				},
				Entry("at the next step when the step ends", gate, true),
				Entry("at the variable when the step goes to it", startB, false),
			)

			It(
				"Should give each copy of a sequence the step of its own variable",
				func(
					ctx SpecContext,
				) {
					h := open(ctx, pulse+`
				sequence main(v chan u8) {
				    stage wait {
				        gate == 1 => next
				    }
				    p := pulse(v)
				}
				start_a == 1 => main(valve_a)
				start_b == 1 => main(valve_b)`)
					trigger(h, ctx, startA)
					trigger(h, ctx, startB)
					trigger(h, ctx, gate)
					out, _ := h.Flush()
					Expect(lastU8(out, valveA)).To(Equal(uint8(1)))
					Expect(lastU8(out, valveB)).To(Equal(uint8(1)))
				},
			)
		})

		Describe("A start at a member", func() {
			DescribeTable("Should go to a member of a sequence by its name",
				func(ctx SpecContext, source string, key uint32, value int) {
					h := open(ctx, fill+source)
					trigger(h, ctx, startA)
					out, _ := h.Flush()
					Expect(written(out, key)).To(BeFalse())

					trigger(h, ctx, startB)
					out, _ = h.Flush()
					Expect(lastU8(out, key)).To(BeEquivalentTo(value))
				},
				Entry("a variable", `
				sequence run() {
				    stage wait {
				        gate == 1 => next
				    }
				    a := fill(10, valve_a)
				}
				r := run()
				start_a == 1 => r
				start_b == 1 => r.a`, valveA, 1),
				Entry("a stage of a variable", `
				sequence run() {
				    stage wait {
				        gate == 1 => next
				    }
				    a := fill(10, valve_a)
				}
				r := run()
				start_a == 1 => r
				start_b == 1 => r.a.close`, valveA, 0),
				Entry("a stage of a step, from the sequence that declares it", `
				sequence run() {
				    stage wait {
				        start_b == 1 => a.close
				    }
				    a := fill(10, valve_a)
				}
				start_a == 1 => run()`, valveA, 0),
				Entry("a stage of a step, from a sequence that no trigger starts", `
				sequence run() {
				    stage wait {
				        start_b == 1 => a.close
				    }
				    a := fill(10, valve_a)
				}
				stage main() {
				    run()
				}
				start_a == 1 => main()`, valveA, 0),
			)

			DescribeTable("Should run a sequence that passes its abort to its steps",
				func(ctx SpecContext, fault func(*runtimeHarness, SpecContext)) {
					h := open(ctx, `
				stage safe(valve chan u8) {
				    0 -> valve
				}
				sequence abort(valve chan u8, on_done stage) {
				    stage vent {
				        1 -> valve
				        tank < 5 => on_done
				    }
				}
				sequence work(valve chan u8, on_fault sequence) {
				    stage open {
				        1 -> valve
				        tank > 10 => next
				        tank < 0 => on_fault
				    }
				}
				sequence hotfire() {
				    stage ready {
				        gate == 1 => next
				    }
				    w := work(valve_a, a)
				    s := safe(valve_a)
				    a := abort(valve_b, s)
				}
				hf := hotfire()
				start_a == 1 => hf
				start_b == 1 => hf.a`)
					trigger(h, ctx, startA)
					trigger(h, ctx, gate)
					out, _ := h.Flush()
					Expect(lastU8(out, valveA)).To(Equal(uint8(1)))

					// The abort opens valve_b, and then safe closes valve_a.
					fault(h, ctx)
					out, _ = h.Flush()
					Expect(lastU8(out, valveB)).To(Equal(uint8(1)))
					level(h, ctx, 2)
					out, _ = h.Flush()
					Expect(lastU8(out, valveA)).To(Equal(uint8(0)))
				},
				Entry("from the step", func(h *runtimeHarness, ctx SpecContext) {
					level(h, ctx, -1)
					level(h, ctx, 7)
				}),
				Entry("from a line outside", func(h *runtimeHarness, ctx SpecContext) {
					level(h, ctx, 7)
					trigger(h, ctx, startB)
				}),
			)

			It("Should start a stopped copy of a sequence at the stage", func(
				ctx SpecContext,
			) {
				h := open(ctx, fill+`
				a := fill(10, valve_a)
				start_b == 1 => a.close`)
				trigger(h, ctx, startB)
				out, _ := h.Flush()
				series := out.Get(valveA).Series
				Expect(series).To(HaveLen(1))
				Expect(series[0].Unmarshal[uint8]()).To(Equal([]uint8{0}))
			})

			It("Should go to the stage when the copy of the sequence runs", func(
				ctx SpecContext,
			) {
				h := open(ctx, fill+`
				a := fill(10, valve_a)
				start_a == 1 => a
				start_b == 1 => a.close`)
				trigger(h, ctx, startA)
				out, _ := h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(1)))

				trigger(h, ctx, startB)
				out, _ = h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(0)))

				level(h, ctx, 15)
				out, _ = h.Flush()
				Expect(written(out, valveA)).To(BeFalse())
			})

			It("Should use the copy of the variable that a second variable names", func(
				ctx SpecContext,
			) {
				h := open(ctx, fill+`
				a := fill(10, valve_a)
				b := a
				start_a == 1 => a
				start_b == 1 => b.close`)
				trigger(h, ctx, startA)
				out, _ := h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(1)))

				trigger(h, ctx, startB)
				out, _ = h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(0)))

				level(h, ctx, 15)
				out, _ = h.Flush()
				Expect(written(out, valveA)).To(BeFalse())
			})

			It("Should not start the stage again when it is the active one", func(
				ctx SpecContext,
			) {
				h := open(ctx, fill+`
				a := fill(10, valve_a)
				start_b == 1 => a.close`)
				trigger(h, ctx, startB)
				out, _ := h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(0)))

				trigger(h, ctx, startB)
				out, _ = h.Flush()
				Expect(written(out, valveA)).To(BeFalse())
			})

			It("Should go ahead and back to a stage of a copy of a sequence", func(
				ctx SpecContext,
			) {
				h := open(ctx, `
				sequence tour() {
				    stage one {
				        1 -> out_a
				    }
				    stage two {
				        2 -> out_a
				    }
				    stage three {
				        3 -> out_a
				    }
				}
				a := tour()
				start_a == 1 => a
				start_b == 1 => a.three
				gate == 1 => a.one`)
				trigger(h, ctx, startA)
				out, _ := h.Flush()
				Expect(lastF32(out, outA)).To(Equal(float32(1)))

				trigger(h, ctx, startB)
				out, _ = h.Flush()
				Expect(lastF32(out, outA)).To(Equal(float32(3)))

				trigger(h, ctx, gate)
				out, _ = h.Flush()
				Expect(lastF32(out, outA)).To(Equal(float32(1)))

				trigger(h, ctx, startB)
				out, _ = h.Flush()
				Expect(lastF32(out, outA)).To(Equal(float32(3)))
			})

			It("Should keep the variables of a sequence that goes to a stage", func(
				ctx SpecContext,
			) {
				h := open(ctx, `
				sequence fill() {
				    held f32 := 0
				    stage open {
				        tank -> held
				    }
				    stage close {
				        held -> out_a
				    }
				}
				a := fill()
				start_a == 1 => a
				start_b == 1 => a.close`)
				trigger(h, ctx, startA)
				level(h, ctx, 7)
				trigger(h, ctx, startB)
				out, _ := h.Flush()
				Expect(lastF32(out, outA)).To(Equal(float32(7)))
			})

			It("Should start a stage in full through two sequences", func(
				ctx SpecContext,
			) {
				h := open(ctx, `
				sequence outer() {
				    stage idle {
				        1 -> valve_a
				    }
				    sequence phase {
				        stage first {
				            tank -> out_a
				        }
				        stage hold {
				            tank -> out_b
				            stage watch {
				                1 -> valve_b
				            }
				        }
				    }
				}
				a := outer()
				start_a == 1 => a.phase.hold`)
				trigger(h, ctx, startA)
				level(h, ctx, 5)
				out, _ := h.Flush()
				Expect(lastF32(out, outB)).To(Equal(float32(5)))
				Expect(lastU8(out, valveB)).To(Equal(uint8(1)))
				Expect(written(out, valveA)).To(BeFalse())
				Expect(written(out, outA)).To(BeFalse())
			})
		})

		Describe("A variable that declares its stage or sequence", func() {
			const tour = `
			a := sequence {
			    stage one {
			        1 -> out_a
			        gate == 1 => next
			    }
			    stage two {
			        2 -> out_a
			    }
			}`

			It("Should start the sequence", func(ctx SpecContext) {
				h := open(ctx, tour+`
				start_a == 1 => a`)
				trigger(h, ctx, startA)
				out, _ := h.Flush()
				Expect(lastF32(out, outA)).To(Equal(float32(1)))

				trigger(h, ctx, gate)
				out, _ = h.Flush()
				Expect(lastF32(out, outA)).To(Equal(float32(2)))
			})

			It("Should start the stage", func(ctx SpecContext) {
				h := open(ctx, `
				a := stage {
				    1 -> out_a
				}
				start_a == 1 => a`)
				trigger(h, ctx, startA)
				out, _ := h.Flush()
				Expect(lastF32(out, outA)).To(Equal(float32(1)))
			})

			It("Should start one copy from each line that names it", func(
				ctx SpecContext,
			) {
				h := open(ctx, tour+`
				start_a == 1 => a
				start_b == 1 => a`)
				trigger(h, ctx, startA)
				out, _ := h.Flush()
				Expect(lastF32(out, outA)).To(Equal(float32(1)))

				trigger(h, ctx, startB)
				out, _ = h.Flush()
				Expect(written(out, outA)).To(BeFalse())
			})

			It("Should go to a stage of the sequence", func(ctx SpecContext) {
				h := open(ctx, tour+`
				start_a == 1 => a
				start_b == 1 => a.two`)
				trigger(h, ctx, startA)
				out, _ := h.Flush()
				Expect(lastF32(out, outA)).To(Equal(float32(1)))

				trigger(h, ctx, startB)
				out, _ = h.Flush()
				Expect(lastF32(out, outA)).To(Equal(float32(2)))
			})

			It("Should go to a variable that the sequence declares", func(
				ctx SpecContext,
			) {
				h := open(ctx, `
				main := sequence {
				    stage run {
				        1 -> out_a
				        gate == 1 => safe
				    }
				    safe := stage {
				        2 -> out_a
				    }
				}
				start_a == 1 => main`)
				trigger(h, ctx, startA)
				out, _ := h.Flush()
				Expect(lastF32(out, outA)).To(Equal(float32(1)))

				trigger(h, ctx, gate)
				out, _ = h.Flush()
				Expect(lastF32(out, outA)).To(Equal(float32(2)))
			})
		})

		Describe("A member after a call", func() {
			const tour = `
			sequence tour() {
			    stage one {
			        1 -> out_a
			    }
			    stage two {
			        2 -> out_a
			    }
			    stage three {
			        3 -> out_a
			    }
			}`

			It("Should start a new copy of the sequence at the stage", func(
				ctx SpecContext,
			) {
				h := open(ctx, tour+`
				start_a == 1 => tour().three`)
				trigger(h, ctx, startA)
				out, _ := h.Flush()
				Expect(lastF32(out, outA)).To(Equal(float32(3)))
			})

			It("Should bind the arguments of the call", func(ctx SpecContext) {
				h := open(ctx, fill+`
				start_b == 1 => fill(10, valve_a).close`)
				trigger(h, ctx, startB)
				out, _ := h.Flush()
				series := out.Get(valveA).Series
				Expect(series).To(HaveLen(1))
				Expect(series[0].Unmarshal[uint8]()).To(Equal([]uint8{0}))
			})

			It("Should give each line its own copy", func(ctx SpecContext) {
				h := open(ctx, tour+`
				start_a == 1 => tour().two
				start_b == 1 => tour().three`)
				trigger(h, ctx, startA)
				out, _ := h.Flush()
				Expect(lastF32(out, outA)).To(Equal(float32(2)))

				trigger(h, ctx, startB)
				out, _ = h.Flush()
				Expect(lastF32(out, outA)).To(Equal(float32(3)))

				trigger(h, ctx, startA)
				out, _ = h.Flush()
				Expect(written(out, outA)).To(BeFalse())
			})

			It("Should start a stage of a nested sequence", func(ctx SpecContext) {
				h := open(ctx, `
				sequence outer() {
				    stage idle {
				        1 -> out_a
				    }
				    sequence phase {
				        stage first {
				            2 -> out_a
				        }
				        stage hold {
				            3 -> out_a
				        }
				    }
				}
				start_a == 1 => outer().phase.hold`)
				trigger(h, ctx, startA)
				out, _ := h.Flush()
				Expect(lastF32(out, outA)).To(Equal(float32(3)))
			})

			It("Should start the member from a routing table", func(ctx SpecContext) {
				h := open(ctx, tour+`
				start_a == 1 -> select() -> {
				    true: tour().three,
				    false: tour().two
				}`)
				trigger(h, ctx, startA)
				out, _ := h.Flush()
				Expect(lastF32(out, outA)).To(Equal(float32(3)))
			})
		})

		Describe("A sequence that gets its shutdown as an argument", func() {
			const (
				startCmd uint32 = 200 + iota
				goCmd
				holdCmd
				resumeCmd
				doneCmd
				abortCmd
				oxPT
				pressVlv
				ventVlv
				purgeVlv
			)
			resolver := channelSymbols(map[string]channelDef{
				"start_cmd":    {types.Bool(), int(startCmd)},
				"go_cmd":       {types.Bool(), int(goCmd)},
				"hold_cmd":     {types.Bool(), int(holdCmd)},
				"resume_cmd":   {types.Bool(), int(resumeCmd)},
				"done_cmd":     {types.Bool(), int(doneCmd)},
				"abort_cmd":    {types.Bool(), int(abortCmd)},
				"ox_pt":        {types.F32(), int(oxPT)},
				"ox_press_cmd": {types.Bool(), int(pressVlv)},
				"ox_vent_cmd":  {types.Bool(), int(ventVlv)},
				"ox_purge_cmd": {types.Bool(), int(purgeVlv)},
			})
			modules := map[string]string{
				"tank": `
import time

export func safe(press_vlv chan bool, vent_vlv chan bool) {
    press_vlv = false
    vent_vlv = true
}
export func hold(press_vlv chan bool, vent_vlv chan bool) {
    press_vlv = false
    vent_vlv = false
}
export func press(press_vlv chan bool, vent_vlv chan bool) {
    vent_vlv = false
    press_vlv = true
}
export func evaluate(pt chan f32, target f32, band f32, limit f32) (
    low u8,
    high u8,
    ok u8,
    over u8,
) {
    if pt > limit {
        over = 1
    } else if pt < target - band {
        low = 1
    } else if pt > target + band {
        high = 1
    } else {
        ok = 1
    }
}
export sequence purge_down(
    press_vlv chan bool,
    vent_vlv chan bool,
    purge_vlv chan bool,
) {
    stage purge {
        safe(press_vlv, vent_vlv)
        true -> purge_vlv
        time.wait(10s) => next
    }
    false -> purge_vlv
}`,
				"lib": `
import tank

export sequence valve_control(pt chan f32, p chan bool, v chan bool, target f32) {
    stage hold {
        tank.hold(p, v)
        tank.evaluate(pt, target, 10, 500) -> { low: press, high: vent }
    }
    stage press {
        tank.press(p, v)
        tank.evaluate(pt, target, 10, 500) -> { high: vent, ok: hold }
    }
    stage vent {
        tank.safe(p, v)
        tank.evaluate(pt, target, 10, 500) -> { low: press, ok: hold }
    }
}
export sequence press_control(
    pt chan f32,
    press_vlv chan bool,
    vent_vlv chan bool,
    target f32,
    shutdown sequence,
) {
    stage init {
        tank.safe(press_vlv, vent_vlv)
        go_cmd => next
    }
    stage ops {
        valve_control(pt, press_vlv, vent_vlv, target)
        tank.evaluate(pt, target, 10, 500) -> { over: shutdown }
        hold_cmd => paused
        done_cmd => shutdown
    }
    stage paused {
        tank.hold(press_vlv, vent_vlv)
        resume_cmd => ops
        done_cmd => shutdown
    }
}`,
			}
			// open starts ox and moves it to ops.
			open := func(ctx SpecContext) *runtimeHarness {
				GinkgoHelper()
				digests := make([]channels.Digest, 0, purgeVlv-startCmd+1)
				for key := startCmd; key <= purgeVlv; key++ {
					dataType := telem.BooleanT
					if key == oxPT {
						dataType = telem.Float32T
					}
					digests = append(
						digests,
						channels.Digest{Key: key, DataType: dataType},
					)
				}
				h := newModuleRuntimeHarness(ctx, `
import lib
import tank

sequence run() {
    lib.press_control(ox_pt, ox_press_cmd, ox_vent_cmd, 450, shutdown)
    shutdown := tank.purge_down(ox_press_cmd, ox_vent_cmd, ox_purge_cmd)
}
ox := run()

start_cmd => ox
abort_cmd => ox.shutdown`, modules, resolver, digests...)
				DeferCleanup(func() { h.Close(ctx) })
				triggerBool(h, ctx, startCmd)
				triggerBool(h, ctx, goCmd)
				return h
			}
			// pressure ingests a pressure and returns what the program writes.
			pressure := func(
				h *runtimeHarness,
				ctx SpecContext,
				value float32,
			) telem.Frame[uint32] {
				h.Ingest(oxPT, telem.NewSeriesV(value))
				for range 5 {
					advance(h, ctx, telem.Millisecond)
				}
				out, _ := h.Flush()
				return out
			}
			// valves ingests a pressure and returns the press valve and the vent valve.
			valves := func(h *runtimeHarness, ctx SpecContext, value float32) [2]bool {
				GinkgoHelper()
				out := pressure(h, ctx, value)
				return [2]bool{lastBool(out, pressVlv), lastBool(out, ventVlv)}
			}
			// after returns a step that sends each command and returns what the program
			// writes.
			after := func(
				commands ...uint32,
			) func(*runtimeHarness, SpecContext) telem.Frame[uint32] {
				return func(h *runtimeHarness, ctx SpecContext) telem.Frame[uint32] {
					for _, command := range commands {
						triggerBool(h, ctx, command)
					}
					out, _ := h.Flush()
					return out
				}
			}

			It("Should move the valve control of its stage with the pressure", func(
				ctx SpecContext,
			) {
				h := open(ctx)
				Expect(valves(h, ctx, 100)).To(Equal([2]bool{true, false}))
				Expect(valves(h, ctx, 455)).To(Equal([2]bool{false, false}))
				Expect(valves(h, ctx, 470)).To(Equal([2]bool{false, true}))
				Expect(valves(h, ctx, 100)).To(Equal([2]bool{true, false}))
			})

			It("Should stop the valve control while it is paused", func(
				ctx SpecContext,
			) {
				h := open(ctx)
				Expect(valves(h, ctx, 100)).To(Equal([2]bool{true, false}))
				triggerBool(h, ctx, holdCmd)
				Expect(valves(h, ctx, 100)).To(Equal([2]bool{false, false}))

				triggerBool(h, ctx, resumeCmd)
				Expect(valves(h, ctx, 100)).To(Equal([2]bool{true, false}))
			})

			DescribeTable("Should run its shutdown and stop the valve control",
				func(
					ctx SpecContext,
					leave func(*runtimeHarness, SpecContext) telem.Frame[uint32],
				) {
					h := open(ctx)
					Expect(valves(h, ctx, 100)).To(Equal([2]bool{true, false}))
					out := leave(h, ctx)
					Expect(lastBool(out, purgeVlv)).To(BeTrue())
					Expect(lastBool(out, pressVlv)).To(BeFalse())
					Expect(lastBool(out, ventVlv)).To(BeTrue())
					Expect(written(pressure(h, ctx, 100), pressVlv)).To(BeFalse())

					advance(h, ctx, 11*telem.Second)
					advance(h, ctx, 11*telem.Second)
					out, _ = h.Flush()
					Expect(lastBool(out, purgeVlv)).To(BeFalse())
				},
				Entry("over the limit", func(
					h *runtimeHarness,
					ctx SpecContext,
				) telem.Frame[uint32] {
					return pressure(h, ctx, 600)
				}),
				Entry("on done", after(doneCmd)),
				Entry("on done while it is paused", after(holdCmd, doneCmd)),
				Entry("on a go to its shutdown from a line outside", after(abortCmd)),
			)
		})

		It("Should run each call as its own instance", func(ctx SpecContext) {
			h := open(ctx, fill+`
			start_a == 1 => fill(10, valve_a)
			start_b == 1 => fill(20, valve_b)`)
			trigger(h, ctx, startA)
			out, _ := h.Flush()
			Expect(lastU8(out, valveA)).To(Equal(uint8(1)))
			Expect(written(out, valveB)).To(BeFalse())

			trigger(h, ctx, startB)
			out, _ = h.Flush()
			Expect(lastU8(out, valveB)).To(Equal(uint8(1)))

			level(h, ctx, 15)
			out, _ = h.Flush()
			Expect(lastU8(out, valveA)).To(Equal(uint8(0)))
			Expect(written(out, valveB)).To(BeFalse())

			level(h, ctx, 25)
			out, _ = h.Flush()
			Expect(lastU8(out, valveB)).To(Equal(uint8(0)))
		})

		It("Should take arguments by name and a default", func(ctx SpecContext) {
			h := open(ctx, `
			sequence set(out chan f32, value f32 = 7.5) {
			    stage write {
			        value -> out
			    }
			}
			start_a == 1 => set(out=out_a)
			start_b == 1 => set(value=-2.5, out=out_b)`)
			trigger(h, ctx, startA)
			trigger(h, ctx, startB)
			out, _ := h.Flush()
			Expect(lastF32(out, outA)).To(Equal(float32(7.5)))
			Expect(lastF32(out, outB)).To(Equal(float32(-2.5)))
		})

		It("Should give each instance its own variables", func(ctx SpecContext) {
			h := open(ctx, `
			sequence fill(limit f32, valve chan u8) {
			    high := limit * 2
			    stage open {
			        1 -> valve
			        tank > high => next
			    }
			    stage close {
			        0 -> valve
			    }
			}
			start_a == 1 => fill(10, valve_a)
			start_b == 1 => fill(20, valve_b)`)
			trigger(h, ctx, startA)
			trigger(h, ctx, startB)
			h.Flush()

			level(h, ctx, 25)
			out, _ := h.Flush()
			Expect(lastU8(out, valveA)).To(Equal(uint8(0)))
			Expect(written(out, valveB)).To(BeFalse())

			level(h, ctx, 45)
			out, _ = h.Flush()
			Expect(lastU8(out, valveB)).To(Equal(uint8(0)))
		})

		It("Should run a top-level stage with parameters", func(ctx SpecContext) {
			h := open(ctx, `
			stage hold(valve chan u8) {
			    1 -> valve
			}
			start_a == 1 => hold(valve_a)
			start_b == 1 => hold(valve_b)`)
			trigger(h, ctx, startB)
			out, _ := h.Flush()
			Expect(lastU8(out, valveB)).To(Equal(uint8(1)))
			Expect(written(out, valveA)).To(BeFalse())
		})

		// change is an authority change that a spec expects, with 0 for all channels.
		type change struct {
			authority uint8
			channel   uint32
		}
		// step triggers a channel and gives the authority changes that must follow.
		type step struct {
			key     uint32
			changes []change
		}
		// expectChanges runs source and checks the authority changes of each step.
		expectChanges := func(ctx SpecContext, source string, steps []step) {
			GinkgoHelper()
			h := open(ctx, "import control\n"+source)
			for _, s := range steps {
				trigger(h, ctx, s.key)
				flushed := h.FlushAuthority()
				got := make([]change, 0, len(flushed))
				for _, c := range flushed {
					ch := change{authority: c.Authority}
					if c.Channel != nil {
						ch.channel = *c.Channel
					}
					got = append(got, ch)
				}
				if len(s.changes) == 0 {
					Expect(got).To(BeEmpty(), source)
					continue
				}
				Expect(got).To(ConsistOf(s.changes), source)
			}
		}
		const set220 = `
		        control.set_authority(value=220, channel=valve)
		        1 -> valve`

		DescribeTable(
			"Should set authority from a stage and from a sequence",
			func(ctx SpecContext, params, body, calls string, steps ...step) {
				expectChanges(ctx, "stage take("+params+") {"+body+"\n}\n"+calls, steps)
				expectChanges(
					ctx,
					"sequence take("+params+") {\nstage run {"+body+"\n}\n}\n"+calls,
					steps,
				)
			},
			Entry("on the channel of each instance", "valve chan u8", set220, `
			start_a == 1 => take(valve_a)
			start_b == 1 => take(valve_b)`,
				step{startB, []change{{220, valveB}}},
				step{startA, []change{{220, valveA}}},
			),
			Entry("at the authority of each instance", "level u8, valve chan u8", `
			    control.set_authority(value=level, channel=valve)
			    1 -> valve`, `
			start_a == 1 => take(220, valve_a)
			start_b == 1 => take(90, valve_b)`,
				step{startA, []change{{220, valveA}}},
				step{startB, []change{{90, valveB}}},
			),
			Entry("on two channels at two authorities", "high chan u8, low chan u8", `
			    control.set_authority(value=220, channel=high)
			    control.set_authority(value=90, channel=low)
			    1 -> high
			    1 -> low`, `
			start_a == 1 => take(valve_a, valve_b)
			start_b == 1 => take(valve_b, valve_a)`,
				step{startA, []change{{220, valveA}, {90, valveB}}},
				step{startB, []change{{220, valveB}, {90, valveA}}},
			),
			Entry(
				"on all channels with no channel argument",
				"level u8, valve chan u8",
				`
			    control.set_authority(value=level)
			    1 -> valve`,
				`
			start_a == 1 => take(220, valve_a)
			start_b == 1 => take(90, valve_b)`,
				step{startA, []change{{220, 0}}},
				step{startB, []change{{90, 0}}},
			),
			Entry("on a channel parameter and a channel by name", "valve chan u8", `
			    control.set_authority(value=220, channel=valve)
			    control.set_authority(value=90, channel=valve_b)
			    1 -> valve`, `
			start_a == 1 => take(valve_a)`,
				step{startA, []change{{220, valveA}, {90, valveB}}},
			),
			Entry("on a top-level alias", "valve chan u8", set220, `
			sink := valve_a
			start_a == 1 => take(sink)`,
				step{startA, []change{{220, valveA}}},
			),
			Entry("in a callee of a sequence", "valve chan u8", set220, `
			sequence arm(valve chan u8) {
			    stage wait {
			        gate == 1 => t
			    }
			    t := take(valve)
			}
			start_a == 1 => arm(valve_a)
			start_b == 1 => arm(valve_b)`,
				step{startA, nil},
				step{startB, nil},
				step{gate, []change{{220, valveA}, {220, valveB}}},
			),
			Entry("in a callee of a stage", "valve chan u8", set220, `
			stage arm(valve chan u8) {
			    gate == 1 => take(valve)
			}
			start_a == 1 => arm(valve_a)
			start_b == 1 => arm(valve_b)`,
				step{startA, nil},
				step{startB, nil},
				step{gate, []change{{220, valveA}, {220, valveB}}},
			),
		)

		DescribeTable("Should set authority from the steps of a sequence",
			func(ctx SpecContext, source string, steps ...step) {
				expectChanges(ctx, source, steps)
			},
			Entry("in each stage", `
			sequence run(valve chan u8) {
			    stage take {
			        control.set_authority(value=220, channel=valve)
			        1 -> valve
			        gate == 1 => next
			    }
			    stage give {
			        control.set_authority(value=90, channel=valve)
			        0 -> valve
			    }
			}
			start_a == 1 => run(valve_a)`,
				step{startA, []change{{220, valveA}}},
				step{gate, []change{{90, valveA}}},
			),
			Entry("as a step of its own", `
			sequence run(level u8, valve chan u8) {
			    control.set_authority(value=level, channel=valve)
			    stage hold {
			        1 -> valve
			    }
			}
			start_a == 1 => run(220, valve_a)
			start_b == 1 => run(90, valve_b)`,
				step{startA, []change{{220, valveA}}},
				step{startB, []change{{90, valveB}}},
			),
		)

		It("Should take a top-level constant and a top-level alias", func(
			ctx SpecContext,
		) {
			h := open(ctx, fill+`
			threshold f32 := 10
			sink := valve_b
			start_a == 1 => fill(threshold, sink)`)
			trigger(h, ctx, startA)
			out, _ := h.Flush()
			Expect(lastU8(out, valveB)).To(Equal(uint8(1)))
			level(h, ctx, 15)
			out, _ = h.Flush()
			Expect(lastU8(out, valveB)).To(Equal(uint8(0)))
		})

		It("Should pass the parameters of the caller to its callee", func(
			ctx SpecContext,
		) {
			h := open(ctx, fill+`
			sequence arm(limit f32, valve chan u8) {
			    stage wait {
			        gate == 1 => f
			    }
			    f := fill(limit, valve)
			}
			start_a == 1 => arm(10, valve_a)
			start_b == 1 => arm(20, valve_b)`)
			trigger(h, ctx, startA)
			trigger(h, ctx, startB)
			out, _ := h.Flush()
			Expect(written(out, valveA)).To(BeFalse())

			trigger(h, ctx, gate)
			out, _ = h.Flush()
			Expect(lastU8(out, valveA)).To(Equal(uint8(1)))
			Expect(lastU8(out, valveB)).To(Equal(uint8(1)))

			level(h, ctx, 15)
			out, _ = h.Flush()
			Expect(lastU8(out, valveA)).To(Equal(uint8(0)))
			Expect(written(out, valveB)).To(BeFalse())
		})

		It("Should pass a value parameter to a function input", func(ctx SpecContext) {
			h := open(ctx, `
			func add(offset f32) {value f32} f32 {
			    return value + offset
			}
			sequence shift(offset f32, out chan f32) {
			    stage run {
			        tank -> add(offset=offset) -> out
			    }
			}
			start_a == 1 => shift(1, out_a)
			start_b == 1 => shift(100, out_b)`)
			trigger(h, ctx, startA)
			trigger(h, ctx, startB)
			level(h, ctx, 5)
			out, _ := h.Flush()
			Expect(lastF32(out, outA)).To(Equal(float32(6)))
			Expect(lastF32(out, outB)).To(Equal(float32(105)))
		})

		It("Should read a channel parameter in an expression and a variable", func(
			ctx SpecContext,
		) {
			h := open(ctx, `
			sequence scale(src chan f32, gain f32, out chan f32) {
			    doubled := src * 2
			    stage run {
			        doubled + gain -> out
			    }
			}
			start_a == 1 => scale(tank, 1, out_a)
			start_b == 1 => scale(tank, 10, out_b)`)
			trigger(h, ctx, startA)
			trigger(h, ctx, startB)
			level(h, ctx, 3)
			out, _ := h.Flush()
			Expect(lastF32(out, outA)).To(Equal(float32(7)))
			Expect(lastF32(out, outB)).To(Equal(float32(16)))
		})

		// reassigned runs two calls and gives what each wrote before and after the
		// gate.
		reassigned := func(ctx SpecContext, source string) (before, after [2]float32) {
			GinkgoHelper()
			h := open(ctx, source)
			trigger(h, ctx, startA)
			trigger(h, ctx, startB)
			level(h, ctx, 10)
			out, _ := h.Flush()
			before = [2]float32{lastF32(out, outA), lastF32(out, outB)}
			trigger(h, ctx, gate)
			h.Flush()
			level(h, ctx, 20)
			out, _ = h.Flush()
			after = [2]float32{lastF32(out, outA), lastF32(out, outB)}
			return before, after
		}

		DescribeTable("Should reassign a variable that reads a parameter of a sequence",
			func(ctx SpecContext, source string, before, after [2]float32) {
				gotBefore, gotAfter := reassigned(ctx, source)
				Expect(gotBefore).To(Equal(before))
				Expect(gotAfter).To(Equal(after))
			},
			Entry("a value parameter", `
			sequence scale(gain f32, out chan f32) {
			    x := tank * gain
			    stage first {
			        x -> out
			        gate == 1 => next
			    }
			    stage second {
			        x = tank * gain * 2
			        x -> out
			    }
			}
			start_a == 1 => scale(3, out_a)
			start_b == 1 => scale(5, out_b)`,
				[2]float32{30, 50}, [2]float32{120, 200},
			),
			Entry("a channel parameter", `
			sequence scale(src chan f32, out chan f32) {
			    x := src * 3
			    stage first {
			        x -> out
			        gate == 1 => next
			    }
			    stage second {
			        x = src * 6
			        x -> out
			    }
			}
			start_a == 1 => scale(tank, out_a)
			start_b == 1 => scale(tank, out_b)`,
				[2]float32{30, 30}, [2]float32{120, 120},
			),
			Entry("a channel parameter and a value parameter", `
			sequence scale(src chan f32, gain f32, out chan f32) {
			    x := src * gain
			    stage first {
			        x -> out
			        gate == 1 => next
			    }
			    stage second {
			        x = src * gain * 2
			        x -> out
			    }
			}
			start_a == 1 => scale(tank, 3, out_a)
			start_b == 1 => scale(tank, 5, out_b)`,
				[2]float32{30, 50}, [2]float32{120, 200},
			),
			Entry("a top-level constant as the argument", `
			low f32 := 3
			high f32 := 5
			sequence scale(gain f32, out chan f32) {
			    x := tank * gain
			    stage first {
			        x -> out
			        gate == 1 => next
			    }
			    stage second {
			        x = tank * gain * 2
			        x -> out
			    }
			}
			start_a == 1 => scale(low, out_a)
			start_b == 1 => scale(high, out_b)`,
				[2]float32{30, 50}, [2]float32{120, 200},
			),
			Entry("a variable of one stage", `
			sequence scale(src chan f32, gain f32, out chan f32) {
			    stage first {
			        x := src * gain
			        x = src * gain * 2
			        x -> out
			    }
			}
			start_a == 1 => scale(tank, 3, out_a)
			start_b == 1 => scale(tank, 5, out_b)`,
				[2]float32{60, 100}, [2]float32{120, 200},
			),
		)

		DescribeTable("Should reassign a variable that reads a parameter of a stage",
			func(ctx SpecContext, source string, before, after [2]float32) {
				gotBefore, gotAfter := reassigned(ctx, source)
				Expect(gotBefore).To(Equal(before))
				Expect(gotAfter).To(Equal(after))
			},
			Entry("a value parameter", `
			stage scale(gain f32, out chan f32) {
			    x := tank * gain
			    x = tank * gain * 2
			    x -> out
			}
			start_a == 1 => scale(3, out_a)
			start_b == 1 => scale(5, out_b)`,
				[2]float32{60, 100}, [2]float32{120, 200},
			),
			Entry("a channel parameter", `
			stage scale(src chan f32, out chan f32) {
			    x := src * 3
			    x = src * 6
			    x -> out
			}
			start_a == 1 => scale(tank, out_a)
			start_b == 1 => scale(tank, out_b)`,
				[2]float32{60, 60}, [2]float32{120, 120},
			),
			Entry("a channel parameter and a value parameter", `
			stage scale(src chan f32, gain f32, out chan f32) {
			    x := src * gain
			    x = src * gain * 2
			    x -> out
			}
			start_a == 1 => scale(tank, 3, out_a)
			start_b == 1 => scale(tank, 5, out_b)`,
				[2]float32{60, 100}, [2]float32{120, 200},
			),
		)

		DescribeTable("Should wait for the time of a parameter that has a unit",
			func(ctx SpecContext, source string) {
				h := open(ctx, "import time\n"+source)
				trigger(h, ctx, startA)
				advance(h, ctx, telem.Second)
				out, _ := h.Flush()
				Expect(written(out, valveA)).To(BeFalse())
				advance(h, ctx, 2500*telem.Millisecond)
				advance(h, ctx, 2600*telem.Millisecond)
				out, _ = h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(1)))
			},
			Entry("in milliseconds, in a sequence", `
			sequence hold(d i64 ms, valve chan u8) {
			    stage wait {
			        time.wait(duration=d) => next
			    }
			    stage open {
			        1 -> valve
			    }
			}
			start_a == 1 => hold(2s, valve_a)`),
			Entry("in seconds, in a sequence", `
			sequence hold(d i64 s, valve chan u8) {
			    stage wait {
			        time.wait(duration=d) => next
			    }
			    stage open {
			        1 -> valve
			    }
			}
			start_a == 1 => hold(2s, valve_a)`),
			Entry("in milliseconds, in a stage", `
			stage open(valve chan u8) {
			    1 -> valve
			}
			stage hold(d i64 ms, valve chan u8) {
			    time.wait(duration=d) => open(valve)
			}
			start_a == 1 => hold(2s, valve_a)`),
			Entry("in seconds, in a stage", `
			stage open(valve chan u8) {
			    1 -> valve
			}
			stage hold(d i64 s, valve chan u8) {
			    time.wait(duration=d) => open(valve)
			}
			start_a == 1 => hold(2s, valve_a)`),
		)

		It("Should keep an anonymous body in its own instance", func(ctx SpecContext) {
			h := open(ctx, `
			sequence watch(limit f32, valve chan u8) {
			    stage armed {
			        tank > limit => stage {
			            1 -> valve
			        }
			    }
			}
			start_a == 1 => watch(10, valve_a)
			start_b == 1 => watch(20, valve_b)`)
			trigger(h, ctx, startA)
			trigger(h, ctx, startB)
			level(h, ctx, 15)
			out, _ := h.Flush()
			Expect(lastU8(out, valveA)).To(Equal(uint8(1)))
			Expect(written(out, valveB)).To(BeFalse())
		})

		It("Should show a value parameter in a format string", func(ctx SpecContext) {
			h := open(ctx, `
			sequence report(limit f32) {
			    stage write {
			        f"limit {limit}" -> log
			    }
			}
			start_a == 1 => report(10)
			start_b == 1 => report(20)`)
			trigger(h, ctx, startA)
			trigger(h, ctx, startB)
			out, _ := h.Flush()
			Expect(drainStrings(out, log)).To(Equal([]string{"limit 10", "limit 20"}))
		})

		It("Should take a top-level variable computed at run time", func(
			ctx SpecContext,
		) {
			h := open(ctx, fill+`
			threshold f32 := 5.0 * 2.0
			start_a == 1 => fill(threshold, valve_a)`)
			trigger(h, ctx, startA)
			out, _ := h.Flush()
			Expect(lastU8(out, valveA)).To(Equal(uint8(1)))
			level(h, ctx, 15)
			out, _ = h.Flush()
			Expect(lastU8(out, valveA)).To(Equal(uint8(0)))
		})

		// armed holds line in a stage that writes override to its variable l.
		armed := func(declaration, line string) string {
			return `
			stage arm() {
			    ` + declaration + `
			    override -> l
			    ` + line + `
			}
			start_a == 1 => arm()`
		}
		// arm is armed with a variable l that starts at 10.
		arm := func(line string) string { return armed("l f32 := 10", line) }
		// raise sets l to 20.
		raise := func(h *runtimeHarness, ctx SpecContext) {
			h.Ingest(override, telem.NewSeriesV[float32](20))
			for range 5 {
				advance(h, ctx, telem.Millisecond)
			}
		}
		// doubled is fill with a limit that its body doubles.
		const doubled = `
		sequence fill(limit f32, valve chan u8) {
		    stage open {
		        1 -> valve
		        tank > limit * 2 => next
		    }
		    stage close {
		        0 -> valve
		    }
		}`

		DescribeTable(
			"Should keep the value that a variable of the holder has when a copy starts",
			func(ctx SpecContext, source string, scale float32) {
				h := open(ctx, source)
				trigger(h, ctx, startA)
				trigger(h, ctx, gate)
				out, _ := h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(1)))

				raise(h, ctx)
				level(h, ctx, 15*scale)
				out, _ = h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(0)))
			},
			Entry("as the argument",
				fill+arm("gate == 1 => fill(l, valve_a)"), float32(1)),
			Entry("in an expression argument",
				fill+arm("gate == 1 => fill(l * 2, valve_a)"), float32(2)),
			Entry("in the same expression in the body",
				doubled+arm("gate == 1 => fill(l, valve_a)"), float32(2)),
			Entry("with no trigger", fill+arm("fill(l, valve_a)"), float32(1)),
			Entry("in an expression argument with no trigger",
				fill+arm("fill(l * 2, valve_a)"), float32(2)),
			Entry(
				"with no trigger, for a variable that the holder computes",
				fill+armed(
					"l f32 := 5.0 * 2.0",
					"fill(l, valve_a)",
				),
				float32(1),
			),
			Entry("in an expression argument with no trigger, for a variable that the "+
				"holder computes",
				fill+armed("l f32 := 5.0 * 2.0", "fill(l * 2, valve_a)"),
				float32(2)),
			Entry("in a routing table entry", fill+arm(`gate == 1 -> select() -> {
			        true: true => fill(l, valve_a)
			    }`), float32(1)),
		)

		DescribeTable(
			"Should take the value that a variable of the holder has after a write",
			func(ctx SpecContext, source string, scale float32) {
				h := open(ctx, source)
				trigger(h, ctx, startA)
				raise(h, ctx)
				trigger(h, ctx, gate)
				out, _ := h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(1)))

				level(h, ctx, 15*scale)
				out, _ = h.Flush()
				Expect(written(out, valveA)).To(BeFalse())

				level(h, ctx, 25*scale)
				out, _ = h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(0)))
			},
			Entry("as the argument",
				fill+arm("gate == 1 => fill(l, valve_a)"), float32(1)),
			Entry("in an expression argument",
				fill+arm("gate == 1 => fill(l * 2, valve_a)"), float32(2)),
			Entry("in the same expression in the body",
				doubled+arm("gate == 1 => fill(l, valve_a)"), float32(2)),
			Entry("in a routing table entry", fill+arm(`gate == 1 -> select() -> {
			        true: true => fill(l, valve_a)
			    }`), float32(1)),
		)

		DescribeTable(
			"Should take the value again when the holder starts again",
			func(ctx SpecContext, line string, scale float32) {
				h := open(ctx, fill+armed("l f32 $= 10", line+`
			    start_b == 1 => next`))
				trigger(h, ctx, startA)
				out, _ := h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(1)))

				raise(h, ctx)
				trigger(h, ctx, startB)
				trigger(h, ctx, startA)
				level(h, ctx, 15*scale)
				out, _ = h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(1)))

				level(h, ctx, 25*scale)
				out, _ = h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(0)))
			},
			Entry("as the argument", "fill(l, valve_a)", float32(1)),
			Entry(
				"in an expression argument",
				"fill(l * 2, valve_a)",
				float32(2),
			),
		)

		// dose is fill with a last step that ends, so its line starts it again.
		const dose = `
		sequence dose(limit f32, valve chan u8) {
		    stage open {
		        1 -> valve
		        tank > limit => next
		    }
		    0 -> valve
		}`

		DescribeTable(
			"Should take the value again when the copy starts again",
			func(ctx SpecContext, line string, scale float32) {
				h := open(ctx, dose+arm(line))
				trigger(h, ctx, startA)
				trigger(h, ctx, gate)
				level(h, ctx, 15*scale)
				out, _ := h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(0)))

				raise(h, ctx)
				trigger(h, ctx, gate)
				level(h, ctx, 15*scale)
				out, _ = h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(1)))

				level(h, ctx, 25*scale)
				out, _ = h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(0)))
			},
			Entry("as the argument", "gate == 1 => dose(l, valve_a)", float32(1)),
			Entry("in an expression argument",
				"gate == 1 => dose(l * 2, valve_a)", float32(2)),
		)

		// relay holds a copy of fill that starts on start_b, in a copy that arm holds.
		relay := func(call string) string {
			return fill + `
			sequence relay(limit f32, valve chan u8) {
			    stage wait {
			        start_b == 1 => ` + call + `
			    }
			}` + arm("gate == 1 => relay(l, valve_a)")
		}

		DescribeTable(
			"Should keep the value of a parameter that a nested copy takes at its start",
			func(ctx SpecContext, call string, scale float32) {
				h := open(ctx, relay(call))
				trigger(h, ctx, startA)
				trigger(h, ctx, gate)
				trigger(h, ctx, startB)
				out, _ := h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(1)))

				raise(h, ctx)
				level(h, ctx, 15*scale)
				out, _ = h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(0)))
			},
			Entry("as the argument", "fill(limit, valve)", float32(1)),
			Entry("in an expression argument", "fill(limit * 2, valve)", float32(2)),
		)

		DescribeTable(
			"Should give a nested copy the value that its holder took at its own start",
			func(ctx SpecContext, call string, scale float32) {
				h := open(ctx, relay(call))
				trigger(h, ctx, startA)
				trigger(h, ctx, gate)
				raise(h, ctx)
				trigger(h, ctx, startB)
				out, _ := h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(1)))

				level(h, ctx, 15*scale)
				out, _ = h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(0)))
			},
			Entry("as the argument", "fill(limit, valve)", float32(1)),
			Entry("in an expression argument", "fill(limit * 2, valve)", float32(2)),
		)

		It(
			"Should give a call the value that a parameter of its holder has",
			func(
				ctx SpecContext,
			) {
				h := open(ctx, fill+`
			stage watch(limit f32) {
			    gate == 1 => fill(limit, valve_a)
			}`+arm("watch(l)"))
				trigger(h, ctx, startA)
				raise(h, ctx)
				trigger(h, ctx, gate)
				out, _ := h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(1)))

				level(h, ctx, 15)
				out, _ = h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(0)))
			},
		)

		// form is a stage or a sequence, with the text that uses it.
		type form struct{ name, declaration, use string }
		// forms returns items as each kind of stage or sequence, where limit is 10.
		forms := func(keyword, items string) []form {
			var (
				body    = " {\n" + items + "\n}"
				literal = strings.ReplaceAll(body, "limit", "10")
			)
			return []form{
				{"a " + keyword, keyword + " watch()" + literal, "watch()"},
				{
					"a " + keyword + " with parameters",
					keyword + " watch(limit f32)" + body,
					"watch(10)",
				},
				{"an anonymous " + keyword, "", keyword + literal},
			}
		}
		// both returns items as each kind of stage, and of sequence with one stage.
		both := func(items string) []form {
			return append(
				forms("stage", items),
				forms("sequence", "stage run {\n"+items+"\n}")...,
			)
		}
		// inStage returns the lines of a stage that start f on trigger.
		inStage := func(f form, trigger string) string {
			return trigger + " => " + f.use
		}
		// inSequence returns the steps of a sequence that start f on trigger.
		inSequence := func(f form, trigger string) string {
			if f.declaration == "" {
				return trigger + " => " + f.use
			}
			return trigger + " => next\n" + f.use
		}
		// uses returns an entry for each form that a stage starts on gate.
		uses := func(forms []form) []TableEntry {
			entries := make([]TableEntry, len(forms))
			for i, f := range forms {
				entries[i] = Entry(f.name, f.declaration, inStage(f, "gate == 1"))
			}
			return entries
		}
		// starts returns an entry for each form with each way that holder starts it.
		starts := func(holder func(form, string) string, forms []form) []TableEntry {
			entries := make([]TableEntry, 0, 3*len(forms))
			for _, f := range forms {
				entries = append(
					entries,
					Entry(f.name+" with no trigger", f.declaration, f.use),
					Entry(f.name+" on true", f.declaration, holder(f, "true")),
					Entry(
						f.name+" on a trigger",
						f.declaration,
						holder(f, "gate == 1"),
					),
				)
			}
			return entries
		}
		// watch is a body that writes tank plus 10 to out_a.
		const watch = "tank + limit -> out_a"

		DescribeTable("Should run a body inside the stage that holds it",
			func(ctx SpecContext, declaration, use string) {
				h := open(ctx, declaration+`
				stage main() {
				    `+use+`
				    tank -> out_b
				}
				start_a == 1 => main()`)
				trigger(h, ctx, startA)
				trigger(h, ctx, gate)
				level(h, ctx, 5)
				out, _ := h.Flush()
				Expect(lastF32(out, outA)).To(Equal(float32(15)))
				Expect(lastF32(out, outB)).To(Equal(float32(5)))
			},
			starts(inStage, both(watch)),
			Entry("a stage declared in the stage", "",
				"stage watch {\ntank + 10 -> out_a\n}"),
			Entry("a sequence declared in the stage", "",
				"sequence watch {\nstage run {\ntank + 10 -> out_a\n}\n}"),
		)

		DescribeTable("Should run a body as a step of the sequence that holds it",
			func(ctx SpecContext, declaration, use string) {
				h := open(ctx, declaration+`
				sequence main() {
				    `+use+`
				    1 -> valve_b
				}
				start_a == 1 => main()`)
				trigger(h, ctx, startA)
				trigger(h, ctx, gate)
				level(h, ctx, 5)
				out, _ := h.Flush()
				Expect(lastF32(out, outA)).To(Equal(float32(15)))
				Expect(written(out, valveB)).To(BeFalse())
			},
			starts(inSequence, both(watch)),
		)

		// stops runs line in a stage, then leaves the stage on start_b.
		stops := func(ctx SpecContext, declaration, line string) {
			GinkgoHelper()
			h := open(ctx, declaration+`
			sequence outer() {
			    stage main {
			        `+line+`
			        start_b == 1 => next
			    }
			    stage after {
			        1 -> valve_b
			    }
			}
			start_a == 1 => outer()`)
			trigger(h, ctx, startA)
			trigger(h, ctx, gate)
			level(h, ctx, 5)
			out, _ := h.Flush()
			Expect(lastF32(out, outA)).To(Equal(float32(15)))

			trigger(h, ctx, startB)
			out, _ = h.Flush()
			Expect(lastU8(out, valveB)).To(Equal(uint8(1)))

			level(h, ctx, 5)
			out, _ = h.Flush()
			Expect(written(out, outA)).To(BeFalse())
		}

		DescribeTable("Should stop a body when the stage that holds it stops",
			func(ctx SpecContext, declaration, use string) {
				stops(ctx, declaration, use)
			},
			starts(inStage, both(watch)),
		)

		DescribeTable("Should stop a body when the sequence that holds it stops",
			func(ctx SpecContext, declaration, use string) {
				stops(ctx, declaration, "sequence {\n"+use+"\n}")
			},
			starts(inSequence, both(watch)),
		)

		// copies returns a program that uses each form two times, in each place.
		copies := func() []TableEntry {
			var (
				stages    = forms("stage", "limit -> out_a")
				sequences = forms("sequence", "limit -> out_a")
				entries   = make([]TableEntry, 0, 2*len(stages)+3*len(sequences))
			)
			for _, f := range append(stages, sequences...) {
				lines := "start_a == 1 => " + f.use + "\nstart_b == 1 => " + f.use
				entries = append(entries,
					Entry(f.name+" at the top level", f.declaration, lines),
					Entry(f.name+" in a stage", f.declaration,
						"stage main() {\n"+lines+"\n}\ngate == 1 => main()"),
				)
			}
			return entries
		}

		DescribeTable("Should give each use its own copy",
			func(ctx SpecContext, declaration, program string) {
				h := open(ctx, declaration+"\n"+program)
				trigger(h, ctx, gate)
				trigger(h, ctx, startA)
				out, _ := h.Flush()
				Expect(lastF32(out, outA)).To(Equal(float32(10)))

				trigger(h, ctx, startB)
				out, _ = h.Flush()
				Expect(lastF32(out, outA)).To(Equal(float32(10)))
			},
			copies(),
		)

		DescribeTable("Should not start a body again while it runs",
			func(ctx SpecContext, declaration, use string) {
				h := open(ctx, declaration+`
				stage main() {
				    `+use+`
				}
				start_a == 1 => main()`)
				trigger(h, ctx, startA)
				trigger(h, ctx, gate)
				out, _ := h.Flush()
				Expect(lastF32(out, outA)).To(Equal(float32(10)))

				trigger(h, ctx, gate)
				out, _ = h.Flush()
				Expect(written(out, outA)).To(BeFalse())
			},
			uses(both("limit -> out_a")),
		)

		DescribeTable("Should start a sequence again after it completes",
			func(ctx SpecContext, declaration, use string) {
				h := open(ctx, declaration+`
				stage main() {
				    `+use+`
				}
				start_a == 1 => main()`)
				trigger(h, ctx, startA)
				for range 2 {
					trigger(h, ctx, gate)
					out, _ := h.Flush()
					Expect(lastF32(out, outA)).To(Equal(float32(10)))
				}
			},
			uses(forms("sequence", "limit -> out_a")),
		)

		DescribeTable(
			"Should move a sequence to its next step when a body completes",
			func(ctx SpecContext, declaration, use string) {
				h := open(ctx, declaration+`
				sequence main() {
				    `+use+`
				    1 -> valve_b
				}
				start_a == 1 => main()`)
				trigger(h, ctx, startA)
				trigger(h, ctx, gate)
				level(h, ctx, 5)
				out, _ := h.Flush()
				Expect(written(out, valveB)).To(BeFalse())

				level(h, ctx, 15)
				level(h, ctx, 15)
				out, _ = h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(1)))
				Expect(lastU8(out, valveB)).To(Equal(uint8(1)))
			},
			starts(
				inSequence,
				forms(
					"sequence",
					"stage hold {\ntank > limit => next\n}\n1 -> valve_a",
				),
			),
		)

		DescribeTable("Should move a sequence to its next step on next in a stage",
			func(ctx SpecContext, declaration, use string) {
				h := open(ctx, declaration+`
				sequence main() {
				    `+use+`
				    1 -> valve_b
				}
				start_a == 1 => main()`)
				trigger(h, ctx, startA)
				trigger(h, ctx, gate)
				level(h, ctx, 5)
				out, _ := h.Flush()
				Expect(written(out, valveB)).To(BeFalse())

				level(h, ctx, 15)
				out, _ = h.Flush()
				Expect(lastU8(out, valveB)).To(Equal(uint8(1)))
			},
			starts(inSequence, forms("stage", "tank > limit => next")),
		)

		DescribeTable("Should end a body on next and keep its stage active",
			func(ctx SpecContext, declaration, use string) {
				h := open(ctx, declaration+`
				stage main() {
				    `+use+`
				    tank -> out_b
				}
				start_a == 1 => main()`)
				trigger(h, ctx, startA)
				trigger(h, ctx, gate)
				level(h, ctx, 5)
				out, _ := h.Flush()
				Expect(lastF32(out, outA)).To(Equal(float32(15)))

				level(h, ctx, 25)
				h.Flush()
				level(h, ctx, 5)
				out, _ = h.Flush()
				Expect(written(out, outA)).To(BeFalse())
				Expect(lastF32(out, outB)).To(Equal(float32(5)))
			},
			starts(inStage, both(watch+"\ntank > limit * 2 => next")),
		)

		DescribeTable("Should start a stage again after next ends it",
			func(ctx SpecContext, declaration, use string) {
				h := open(ctx, declaration+`
				stage main() {
				    `+use+`
				}
				start_a == 1 => main()`)
				trigger(h, ctx, startA)
				for range 2 {
					trigger(h, ctx, gate)
					level(h, ctx, 5)
					out, _ := h.Flush()
					Expect(lastF32(out, outA)).To(Equal(float32(15)))
					level(h, ctx, 25)
					h.Flush()
				}
			},
			uses(forms("stage", watch+"\ntank > limit * 2 => next")),
		)

		DescribeTable(
			"Should take a variable that its sequence writes before the copy starts",
			func(ctx SpecContext, argument string, expected float32) {
				h := open(ctx, `
				sequence lift(base f32, src chan f32, out chan f32) {
				    stage run {
				        src + base -> out
				    }
				}
				sequence caller() {
				    amount f32 := 1
				    stage set {
				        10 -> amount
				        gate == 1 => a
				    }
				    a := lift(`+argument+`, tank, out_a)
				}
				start_a == 1 => caller()`)
				trigger(h, ctx, startA)
				trigger(h, ctx, gate)
				level(h, ctx, 1)
				out, _ := h.Flush()
				Expect(lastF32(out, outA)).To(Equal(expected))
			},
			Entry("as the argument", "amount", float32(11)),
			Entry("in an expression argument", "amount * 2", float32(21)),
		)

		It("Should pass a variable argument to a function input", func(
			ctx SpecContext,
		) {
			h := open(ctx, `
			func add(offset f32) {value f32} f32 {
			    return value + offset
			}
			sequence shift(offset f32, out chan f32) {
			    stage run {
			        tank -> add(offset=offset) -> out
			    }
			}
			sequence caller() {
			    amount f32 $= 1
			    stage set {
			        10 -> amount
			        gate == 1 => s
			    }
			    s := shift(amount, out_a)
			}
			start_a == 1 => caller()`)
			trigger(h, ctx, startA)
			trigger(h, ctx, gate)
			level(h, ctx, 5)
			out, _ := h.Flush()
			Expect(lastF32(out, outA)).To(Equal(float32(15)))
		})

		// timed starts target on gate from a sequence that writes its variable t.
		timed := func(declaration, target string) string {
			return `
			sequence timed() {
			    t $= 2s
			    stage wait {
			        start_b == 1 => later
			        gate == 1 => ` + target + `
			    }
			    stage later {
			        3s -> t
			    }
			    ` + declaration + `
			}
			start_a == 1 => timed()`
		}

		DescribeTable("Should convert an argument to the unit of its parameter",
			func(ctx SpecContext, source, expected string) {
				h := open(ctx, `
				sequence report(d i64 ms) {
				    stage write {
				        f"d {d}" -> log
				    }
				}`+source)
				trigger(h, ctx, startA)
				trigger(h, ctx, gate)
				out, _ := h.Flush()
				Expect(drainStrings(out, log)).To(Equal([]string{expected}))
			},
			Entry("a literal", `
			start_a == 1 => report(2s)`, "d 2000"),
			Entry("a variable that does not change", `
			t := 2s
			start_a == 1 => report(t)`, "d 2000"),
			Entry("a variable that changes", timed("r := report(t)", "r"), "d 2000"),
			Entry("an expression", timed("r := report(t * 2)", "r"), "d 4000"),
		)

		DescribeTable("Should go to the step that a call passes",
			func(ctx SpecContext, bodies, call string) {
				h := open(ctx, `
				stage watch(target stage) {
				    tank > 50 => target
				}`+bodies+`
				sequence main() {
				    stage s1 {
				        1 -> valve_a
				        `+call+`
				    }
				    stage s2 {
				        0 -> valve_a
				        tank -> out_a
				    }
				}
				start_a == 1 => main()`)
				trigger(h, ctx, startA)
				out, _ := h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(1)))
				Expect(written(out, outA)).To(BeFalse())

				level(h, ctx, 60)
				out, _ = h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(0)))

				level(h, ctx, 70)
				out, _ = h.Flush()
				Expect(lastF32(out, outA)).To(Equal(float32(70)))
				Expect(written(out, valveA)).To(BeFalse())
			},
			Entry("from the stage that takes the step", ``, `watch(s2)`),
			Entry("from a stage that a parameter passes the step on to", `
				stage outer(t stage) {
				    watch(t)
				}`, `outer(s2)`),
		)

		Describe("A variable of a stage or sequence as an argument", func() {
			const monitor = `
			stage monitor(hf sequence) {
			    tank -> out_b
			    gate == 1 => hf.s1
			    gate == 2 => hf.s2
			}
			sequence hotfire(v chan u8) {
			    stage s1 {
			        1 -> v
			    }
			    stage s2 {
			        2 -> v
			    }
			}`
			// set ingests value on the u8 channel key and lets the program settle.
			set := func(h *runtimeHarness, ctx SpecContext, key uint32, value uint8) {
				h.Ingest(key, telem.NewSeriesV(value))
				for range 5 {
					advance(h, ctx, telem.Millisecond)
				}
			}

			DescribeTable("Should start the sequence that a call passes at a member",
				func(ctx SpecContext, source string) {
					h := open(ctx, monitor+source)
					trigger(h, ctx, startA)
					level(h, ctx, 5)
					out, _ := h.Flush()
					Expect(written(out, outB)).To(BeTrue())
					Expect(written(out, valveA)).To(BeFalse())

					set(h, ctx, gate, 1)
					out, _ = h.Flush()
					Expect(lastU8(out, valveA)).To(Equal(uint8(1)))
				},
				Entry("a variable", `
				x := hotfire(valve_a)
				start_a == 1 => monitor(x)`),
				Entry("a parameter that a call passes on", `
				stage outer(run sequence) {
				    monitor(run)
				}
				x := hotfire(valve_a)
				start_a == 1 => outer(x)`),
			)

			It("Should give each variable its one copy", func(ctx SpecContext) {
				h := open(ctx, monitor+`
				a := hotfire(valve_a)
				b := hotfire(valve_b)
				start_a == 1 => monitor(a)
				start_b == 1 => monitor(b)`)
				trigger(h, ctx, startA)
				set(h, ctx, gate, 1)
				out, _ := h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(1)))
				Expect(written(out, valveB)).To(BeFalse())

				trigger(h, ctx, startB)
				set(h, ctx, gate, 2)
				out, _ = h.Flush()
				Expect(lastU8(out, valveB)).To(Equal(uint8(2)))
				Expect(written(out, valveA)).To(BeFalse())
			})

			It("Should start the whole copy for the name of the parameter", func(
				ctx SpecContext,
			) {
				h := open(ctx, fill+`
				stage begin(run sequence) {
				    gate == 1 => run
				}
				f := fill(10, valve_a)
				start_a == 1 => begin(f)`)
				trigger(h, ctx, startA)
				out, _ := h.Flush()
				Expect(written(out, valveA)).To(BeFalse())

				trigger(h, ctx, gate)
				out, _ = h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(1)))

				level(h, ctx, 15)
				out, _ = h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(0)))
			})

			It("Should start a stage that a call passes to a stage parameter", func(
				ctx SpecContext,
			) {
				h := open(ctx, `
				stage watch(target stage) {
				    gate == 1 => target
				}
				stage vent() {
				    0 -> valve_a
				    tank -> out_a
				}
				v := vent()
				start_a == 1 => watch(v)`)
				trigger(h, ctx, startA)
				trigger(h, ctx, gate)
				out, _ := h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(0)))

				level(h, ctx, 7)
				out, _ = h.Flush()
				Expect(lastF32(out, outA)).To(Equal(float32(7)))
			})

			It("Should go to the parameter by a second name for it", func(
				ctx SpecContext,
			) {
				h := open(ctx, fill+`
				stage begin(run sequence) {
				    r := run
				    gate == 1 => r
				}
				f := fill(10, valve_a)
				start_a == 1 => begin(f)`)
				trigger(h, ctx, startA)
				trigger(h, ctx, gate)
				out, _ := h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(1)))

				level(h, ctx, 15)
				out, _ = h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(0)))
			})
		})

		Describe("A call at its line", func() {
			// pulse opens its valve until tank is above 10 and ends when it is below 5.
			const pulse = `
			sequence pulse(valve chan u8) {
			    stage open {
			        1 -> valve
			        tank > 10 => next
			    }
			    stage close {
			        0 -> valve
			        tank < 5 => next
			    }
			}`

			Describe("A variable in a sequence", func() {
				It("Should run the copy from the start as the first step", func(
					ctx SpecContext,
				) {
					h := open(ctx, pulse+`
					sequence main() {
					    p := pulse(valve_a)
					}
					start_a => main()`)
					trigger(h, ctx, startA)
					out, _ := h.Flush()
					Expect(lastU8(out, valveA)).To(Equal(uint8(1)))
				})

				It("Should run a stage in braces as a step at the line of its variable",
					func(ctx SpecContext) {
						h := open(ctx, `
						sequence main() {
						    stage wait {
						        gate => next
						    }
						    v := stage {
						        1 -> valve_a
						    }
						}
						start_a => main()`)
						trigger(h, ctx, startA)
						out, _ := h.Flush()
						Expect(written(out, valveA)).To(BeFalse())

						trigger(h, ctx, gate)
						out, _ = h.Flush()
						Expect(lastU8(out, valveA)).To(Equal(uint8(1)))
					},
				)

				It(
					"Should pass the variable to a call above it",
					func(ctx SpecContext) {
						h := open(ctx, pulse+`
					stage wait(run sequence) {
					    tank -> out_a
					    gate => run
					}
					sequence main() {
					    wait(p)
					    p := pulse(valve_a)
					}
					start_a => main()`)
						trigger(h, ctx, startA)
						level(h, ctx, 5)
						out, _ := h.Flush()
						Expect(lastF32(out, outA)).To(Equal(float32(5)))
						Expect(written(out, valveA)).To(BeFalse())

						trigger(h, ctx, gate)
						out, _ = h.Flush()
						Expect(lastU8(out, valveA)).To(Equal(uint8(1)))

						level(h, ctx, 15)
						out, _ = h.Flush()
						Expect(written(out, outA)).To(BeFalse())
					},
				)
			})

			Describe("A call after a trigger", func() {
				It("Should run the copy beside the lines of its stage", func(
					ctx SpecContext,
				) {
					h := open(ctx, pulse+`
					stage main() {
					    tank -> out_a
					    gate => pulse(valve_a)
					}
					start_a => main()`)
					trigger(h, ctx, startA)
					level(h, ctx, 5)
					out, _ := h.Flush()
					Expect(lastF32(out, outA)).To(Equal(float32(5)))
					Expect(written(out, valveA)).To(BeFalse())

					trigger(h, ctx, gate)
					out, _ = h.Flush()
					Expect(lastU8(out, valveA)).To(Equal(uint8(1)))

					level(h, ctx, 15)
					out, _ = h.Flush()
					Expect(lastF32(out, outA)).To(Equal(float32(15)))
					Expect(lastU8(out, valveA)).To(Equal(uint8(0)))
				})

				It("Should stop the copy when its stage ends", func(ctx SpecContext) {
					h := open(ctx, pulse+`
					sequence main() {
					    stage one {
					        gate => pulse(valve_a)
					        start_b => next
					    }
					    stage two {
					        tank -> out_a
					    }
					}
					start_a => main()`)
					trigger(h, ctx, startA)
					trigger(h, ctx, gate)
					out, _ := h.Flush()
					Expect(lastU8(out, valveA)).To(Equal(uint8(1)))

					trigger(h, ctx, startB)
					level(h, ctx, 15)
					out, _ = h.Flush()
					Expect(lastF32(out, outA)).To(Equal(float32(15)))
					Expect(written(out, valveA)).To(BeFalse())
				})

				It("Should start the copy again only after it ends", func(
					ctx SpecContext,
				) {
					h := open(ctx, pulse+`
					stage main() {
					    gate => pulse(valve_a)
					}
					start_a => main()`)
					trigger(h, ctx, startA)
					trigger(h, ctx, gate)
					out, _ := h.Flush()
					Expect(lastU8(out, valveA)).To(Equal(uint8(1)))

					trigger(h, ctx, gate)
					out, _ = h.Flush()
					Expect(written(out, valveA)).To(BeFalse())

					level(h, ctx, 15)
					level(h, ctx, 2)
					h.Flush()
					trigger(h, ctx, gate)
					out, _ = h.Flush()
					Expect(lastU8(out, valveA)).To(Equal(uint8(1)))
				})

				It("Should give each line its own copy", func(ctx SpecContext) {
					h := open(ctx, pulse+`
					stage main() {
					    gate => pulse(valve_a)
					    start_b => pulse(valve_b)
					}
					start_a => main()`)
					trigger(h, ctx, startA)
					trigger(h, ctx, gate)
					out, _ := h.Flush()
					Expect(lastU8(out, valveA)).To(Equal(uint8(1)))
					Expect(written(out, valveB)).To(BeFalse())

					trigger(h, ctx, startB)
					out, _ = h.Flush()
					Expect(lastU8(out, valveB)).To(Equal(uint8(1)))
				})

				It("Should bind the parameters of the stage that holds the line", func(
					ctx SpecContext,
				) {
					h := open(ctx, pulse+`
					stage arm(v chan u8) {
					    gate => pulse(v)
					}
					start_a => arm(valve_a)
					start_b => arm(valve_b)`)
					trigger(h, ctx, startA)
					trigger(h, ctx, gate)
					out, _ := h.Flush()
					Expect(lastU8(out, valveA)).To(Equal(uint8(1)))
					Expect(written(out, valveB)).To(BeFalse())
				})

				It("Should run the copy as the step of its line in a sequence", func(
					ctx SpecContext,
				) {
					h := open(ctx, pulse+`
					sequence main() {
					    gate => pulse(valve_a)
					    stage done {
					        tank -> out_a
					    }
					}
					start_a => main()`)
					trigger(h, ctx, startA)
					level(h, ctx, 3)
					out, _ := h.Flush()
					Expect(written(out, valveA)).To(BeFalse())
					Expect(written(out, outA)).To(BeFalse())

					trigger(h, ctx, gate)
					out, _ = h.Flush()
					Expect(lastU8(out, valveA)).To(Equal(uint8(1)))

					level(h, ctx, 15)
					level(h, ctx, 2)
					h.Flush()
					level(h, ctx, 3)
					out, _ = h.Flush()
					Expect(lastF32(out, outA)).To(Equal(float32(3)))
				})
			})
		})

		Describe("A call of a stage or sequence as an argument", func() {
			// set ingests value on the u8 channel key and lets the program settle.
			set := func(h *runtimeHarness, ctx SpecContext, key uint32, value uint8) {
				h.Ingest(key, telem.NewSeriesV(value))
				for range 5 {
					advance(h, ctx, telem.Millisecond)
				}
			}

			It("Should move the sequence that takes the copy to it", func(
				ctx SpecContext,
			) {
				h := open(ctx, fill+`
				sequence run(body sequence) {
				    stage wait {
				        tank -> out_b
				        gate == 1 => body
				    }
				}
				start_a == 1 => run(fill(10, valve_a))`)
				trigger(h, ctx, startA)
				level(h, ctx, 5)
				out, _ := h.Flush()
				Expect(written(out, valveA)).To(BeFalse())
				Expect(lastF32(out, outB)).To(Equal(float32(5)))

				set(h, ctx, gate, 1)
				h.Flush()
				level(h, ctx, 15)
				out, _ = h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(0)))
				Expect(written(out, outB)).To(BeFalse())
			})

			It("Should give each call its own copy", func(ctx SpecContext) {
				h := open(ctx, fill+`
				stage begin(run sequence) {
				    gate == 1 => run
				}
				start_a == 1 => begin(fill(10, valve_a))
				start_b == 1 => begin(fill(10, valve_b))`)
				trigger(h, ctx, startA)
				set(h, ctx, gate, 1)
				out, _ := h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(1)))
				Expect(written(out, valveB)).To(BeFalse())
			})

			It("Should go to a member of the copy from the stage that takes it", func(
				ctx SpecContext,
			) {
				h := open(ctx, fill+`
				stage begin(run sequence) {
				    gate == 1 => run.close
				}
				start_a == 1 => begin(fill(10, valve_a))`)
				trigger(h, ctx, startA)
				set(h, ctx, gate, 1)
				out, _ := h.Flush()
				Expect(lastU8(out, valveA)).To(Equal(uint8(0)))
			})
		})

		Describe("A go to a label", func() {
			// set ingests value on the u8 channel key and lets the program settle.
			set := func(h *runtimeHarness, ctx SpecContext, key uint32, value uint8) {
				h.Ingest(key, telem.NewSeriesV(value))
				for range 5 {
					advance(h, ctx, telem.Millisecond)
				}
			}
			// pulse opens its valve until tank is above 10, and ends when tank is below
			// 5.
			const pulse = `
			sequence pulse(valve chan u8) {
			    stage open {
			        1 -> valve
			        tank > 10 => next
			    }
			    stage close {
			        0 -> valve
			        tank < 5 => next
			    }
			}`

			DescribeTable("Should end the stage of a line that goes to its parameter",
				func(ctx SpecContext, target string, first uint8) {
					h := open(ctx, fill+`
					stage watch(run sequence) {
					    tank -> out_a
					    gate == 1 => `+target+`
					}
					x := fill(10, valve_a)
					start_a == 1 => watch(x)`)
					trigger(h, ctx, startA)
					level(h, ctx, 5)
					out, _ := h.Flush()
					Expect(lastF32(out, outA)).To(Equal(float32(5)))
					Expect(written(out, valveA)).To(BeFalse())

					set(h, ctx, gate, 1)
					out, _ = h.Flush()
					Expect(lastU8(out, valveA)).To(Equal(first))

					level(h, ctx, 15)
					out, _ = h.Flush()
					Expect(written(out, outA)).To(BeFalse())
				},
				Entry("the parameter", "run", uint8(1)),
				Entry("a step of the parameter", "run.close", uint8(0)),
			)

			It("Should end the top-level copy that holds the line through two calls",
				func(ctx SpecContext) {
					h := open(ctx, fill+`
					stage watch(run sequence) {
					    gate == 1 => run
					}
					sequence main(run sequence) {
					    stage wait {
					        start_b == 1 => next
					    }
					    watch(run)
					    stage after {
					        tank -> out_a
					    }
					}
					x := fill(10, valve_a)
					start_a == 1 => main(x)`)
					trigger(h, ctx, startA)
					trigger(h, ctx, startB)
					set(h, ctx, gate, 1)
					out, _ := h.Flush()
					Expect(lastU8(out, valveA)).To(Equal(uint8(1)))

					level(h, ctx, 15)
					out, _ = h.Flush()
					Expect(lastU8(out, valveA)).To(Equal(uint8(0)))
					Expect(written(out, outA)).To(BeFalse())
				},
			)

			It("Should start the copy of the line again after the go to ends it", func(
				ctx SpecContext,
			) {
				h := open(ctx, fill+`
				stage watch(run sequence) {
				    tank -> out_a
				    gate == 1 => run
				}
				x := fill(10, valve_a)
				start_a == 1 => watch(x)`)
				trigger(h, ctx, startA)
				set(h, ctx, gate, 1)
				h.Flush()
				set(h, ctx, gate, 0)
				set(h, ctx, startA, 0)

				trigger(h, ctx, startA)
				level(h, ctx, 7)
				out, _ := h.Flush()
				Expect(lastF32(out, outA)).To(Equal(float32(7)))
			})

			It("Should end the stage and go to a step that a call passes", func(
				ctx SpecContext,
			) {
				h := open(ctx, `
				stage watch(target stage) {
				    tank -> out_b
				    gate == 1 => target
				}
				sequence main() {
				    watch(done)
				    stage skipped {
				        1 -> valve_b
				    }
				    stage done {
				        tank -> out_a
				    }
				}
				start_a == 1 => main()`)
				trigger(h, ctx, startA)
				set(h, ctx, gate, 1)
				h.Flush()
				level(h, ctx, 3)
				out, _ := h.Flush()
				Expect(lastF32(out, outA)).To(Equal(float32(3)))
				Expect(written(out, outB)).To(BeFalse())
				Expect(written(out, valveB)).To(BeFalse())
			})

			It("Should end the stage that takes a call and run the copy in its place",
				func(ctx SpecContext) {
					h := open(ctx, pulse+`
					stage begin(run sequence) {
					    tank -> out_b
					    gate == 1 => run
					}
					sequence main() {
					    begin(pulse(valve_a))
					    stage done {
					        tank -> out_a
					    }
					}
					start_a == 1 => main()`)
					trigger(h, ctx, startA)
					level(h, ctx, 7)
					out, _ := h.Flush()
					Expect(lastF32(out, outB)).To(Equal(float32(7)))
					Expect(written(out, valveA)).To(BeFalse())

					set(h, ctx, gate, 1)
					out, _ = h.Flush()
					Expect(lastU8(out, valveA)).To(Equal(uint8(1)))

					level(h, ctx, 15)
					out, _ = h.Flush()
					Expect(lastU8(out, valveA)).To(Equal(uint8(0)))
					Expect(written(out, outB)).To(BeFalse())
					Expect(written(out, outA)).To(BeFalse())

					level(h, ctx, 2)
					h.Flush()
					level(h, ctx, 3)
					out, _ = h.Flush()
					Expect(lastF32(out, outA)).To(Equal(float32(3)))
				},
			)

			It("Should not run the copy of a call when its stage ends on next", func(
				ctx SpecContext,
			) {
				h := open(ctx, pulse+`
				stage begin(run sequence) {
				    gate == 1 => run
				    gate == 2 => next
				}
				sequence main() {
				    begin(pulse(valve_a))
				    stage done {
				        tank -> out_a
				    }
				}
				start_a == 1 => main()`)
				trigger(h, ctx, startA)
				set(h, ctx, gate, 2)
				h.Flush()
				level(h, ctx, 3)
				out, _ := h.Flush()
				Expect(written(out, valveA)).To(BeFalse())
				Expect(lastF32(out, outA)).To(Equal(float32(3)))
			})

			It("Should go from the copy of a variable to a variable that its copy got",
				func(ctx SpecContext) {
					h := open(ctx, `
					a := one()
					b := two()
					stage hop(p stage, cmd chan u8) {
					    cmd == 1 => p
					}
					stage one() {
					    1 -> valve_a
					    hop(b, gate)
					}
					stage two() {
					    1 -> valve_b
					    hop(a, start_b)
					}
					start_a == 1 => a`)
					trigger(h, ctx, startA)
					out, _ := h.Flush()
					Expect(lastU8(out, valveA)).To(Equal(uint8(1)))
					Expect(written(out, valveB)).To(BeFalse())

					set(h, ctx, gate, 1)
					out, _ = h.Flush()
					Expect(lastU8(out, valveB)).To(Equal(uint8(1)))
					Expect(written(out, valveA)).To(BeFalse())

					trigger(h, ctx, startB)
					out, _ = h.Flush()
					Expect(lastU8(out, valveA)).To(Equal(uint8(1)))
				},
			)

			It("Should go to a variable that is declared below the line that starts",
				func(ctx SpecContext) {
					h := open(ctx, fill+`
					start_a == 1 => holder()
					a := fill(10, valve_a)
					stage holder() {
					    watch(a)
					}
					stage watch(target sequence) {
					    gate == 1 => target
					}`)
					trigger(h, ctx, startA)
					out, _ := h.Flush()
					Expect(written(out, valveA)).To(BeFalse())

					set(h, ctx, gate, 1)
					out, _ = h.Flush()
					Expect(lastU8(out, valveA)).To(Equal(uint8(1)))
				},
			)

			It("Should end a top-level stage that takes a call after its copy ends",
				func(ctx SpecContext) {
					h := open(ctx, pulse+`
					stage begin(run sequence) {
					    tank -> out_b
					    gate == 1 => run
					}
					start_a == 1 => begin(pulse(valve_a))`)
					trigger(h, ctx, startA)
					set(h, ctx, gate, 1)
					out, _ := h.Flush()
					Expect(lastU8(out, valveA)).To(Equal(uint8(1)))
					level(h, ctx, 15)
					level(h, ctx, 2)
					set(h, ctx, gate, 0)
					set(h, ctx, startA, 0)
					h.Flush()

					trigger(h, ctx, startA)
					level(h, ctx, 7)
					out, _ = h.Flush()
					Expect(lastF32(out, outB)).To(Equal(float32(7)))
					Expect(written(out, valveA)).To(BeFalse())
				},
			)
		})
	})

	Describe("A condition on several samples of one series", func() {
		const (
			p uint32 = iota + 100
			q
			limit
			startCmd
			fired
			out
		)
		const over = "func over() {v f64} bool { return v > 500.0 }\n"
		open := func(ctx SpecContext, source string) *runtimeHarness {
			GinkgoHelper()
			h := newRuntimeHarness(ctx, source, channelSymbols(map[string]channelDef{
				"p":     {types.F64(), int(p)},
				"q":     {types.F64(), int(q)},
				"limit": {types.F64(), int(limit)},
				"start": {types.U8(), int(startCmd)},
				"fired": {types.U8(), int(fired)},
				"out":   {types.F64(), int(out)},
			}),
				channels.Digest{Key: p, DataType: telem.Float64T, Index: 99},
				channels.Digest{Key: q, DataType: telem.Float64T},
				channels.Digest{Key: limit, DataType: telem.Float64T},
				channels.Digest{Key: startCmd, DataType: telem.Uint8T},
				channels.Digest{Key: fired, DataType: telem.Uint8T},
				channels.Digest{Key: out, DataType: telem.Float64T},
			)
			DeferCleanup(h.Close)
			trigger(h, ctx, startCmd)
			h.Flush()
			return h
		}
		// send ingests values of p, taken a millisecond apart from first on, and
		// returns what the next cycle writes.
		send := func(
			ctx SpecContext,
			h *runtimeHarness,
			first telem.TimeStamp,
			values ...float64,
		) telem.Frame[uint32] {
			GinkgoHelper()
			stamps := make([]telem.TimeStamp, len(values))
			for i := range stamps {
				stamps[i] = first.Add(telem.TimeSpan(i) * telem.Millisecond)
			}
			h.IngestIndexed(99, telem.NewSeries(stamps), p, telem.NewSeries(values))
			advance(h, ctx, telem.Millisecond)
			fr, _ := h.Flush()
			return fr
		}
		watch := func(line string) string {
			return `
			sequence main() {
			    stage watch {
			        ` + line + `
			    }
			    stage abort {
			        1 -> fired
			    }
			    stage low {
			        2 -> fired
			    }
			}
			start => main()`
		}

		DescribeTable("Should start what it leads to on any true sample",
			func(ctx SpecContext, source string) {
				h := open(ctx, source)
				Expect(readAll[uint8](send(ctx, h, telem.Now(), 490, 490), fired)).
					To(BeEmpty())
				Expect(readAll[uint8](send(ctx, h, telem.Now(), 510, 490), fired)).
					To(Equal([]uint8{1}))
			},
			Entry("a stage", watch("p > 500 => abort")),
			Entry("the next step", watch("p > 500 => next")),
			Entry("an anonymous stage",
				watch("p > 500 => stage { 1 -> fired }")),
			Entry("a sequence", `
				sequence vent() {
				    1 -> fired
				}
				p > 500 => vent()`),
			Entry("a stage, on two limits", watch("p > 500 or p < 0 => abort")),
			Entry("a stage, on a call of the channel's value",
				"func high(v f64) bool { return v > 500.0 }\n"+
					watch("high(p) => abort")),
			Entry("a stage, on a parameter", `
				sequence main(x chan f64) {
				    stage watch {
				        x > 500 => abort
				    }
				    stage abort {
				        1 -> fired
				    }
				}
				start => main(p)`),
			Entry("a stage, on a limit that takes a value",
				"max $= 0.0\n500.0 -> max\n"+watch("p > max => abort")),
			Entry("a stage, on a limit that is a parameter", `
				sequence main(high f64) {
				    stage watch {
				        p > high => abort
				    }
				    stage abort {
				        1 -> fired
				    }
				}
				start => main(500)`),
			Entry("a stage, on an alias", "x := p\n"+watch("x > 500 => abort")),
			Entry("a stage, on the output of a function",
				over+watch("p -> over() => abort")),
			Entry("a stage, on an entry of a routing table",
				over+watch("p -> over() -> select() -> { true: abort }")),
		)

		It("Should not start on a sample from before the stage", func(ctx SpecContext) {
			h := open(ctx, watch("p > 500 => abort"))
			now := telem.Now()
			before := now.Add(-telem.Minute)
			h.IngestIndexed(
				99,
				telem.NewSeriesV(before, now),
				p,
				telem.NewSeriesV[float64](510, 490),
			)
			advance(h, ctx, telem.Millisecond)
			fr, _ := h.Flush()
			Expect(readAll[uint8](fr, fired)).To(BeEmpty())
			Expect(readAll[uint8](send(ctx, h, telem.Now(), 510, 490), fired)).
				To(Equal([]uint8{1}))
		})

		DescribeTable("Should start the first line in the code of two that are true",
			func(ctx SpecContext, lines string, want uint8) {
				h := open(ctx, watch(lines))
				Expect(readAll[uint8](send(ctx, h, telem.Now(), 50, 510, 490), fired)).
					To(Equal([]uint8{want}))
			},
			Entry("the high one", "p > 500 => abort\np < 100 => low", uint8(1)),
			Entry("the low one", "p < 100 => low\np > 500 => abort", uint8(2)),
		)

		DescribeTable("Should check only the newest sample",
			func(ctx SpecContext, source string) {
				h := open(ctx, source)
				h.Step(ctx, q, telem.NewSeriesV[float64](1))
				Expect(readAll[uint8](send(ctx, h, telem.Now(), 510, 490), fired)).
					To(BeEmpty())
				Expect(readAll[uint8](send(ctx, h, telem.Now(), 490, 510), fired)).
					To(Equal([]uint8{1}))
			},
			Entry("on two channels", watch("p > 500 and q > 0 => abort")),
			Entry("before select()", watch("p > 500 -> select() -> { true: abort }")),
			Entry("in the body of a function",
				"func high() {v f64} bool { return p > 500.0 }\n"+
					watch("p -> high() => abort")),
			Entry("before a write", "p > 500 => fired"),
		)

		// gate waits for the condition in line, then writes.
		gate := func(line string) string {
			return "sequence main() {\n" + line + "\n1 -> fired\n}\nstart => main()"
		}

		It("Should pass a gate with no => on the value from before it",
			func(ctx SpecContext) {
				h := newProgramHarness(
					ctx,
					compileWithModules(ctx, gate("p > 500"), nil,
						channelSymbols(map[string]channelDef{
							"p":     {types.F64(), int(p)},
							"start": {types.U8(), int(startCmd)},
							"fired": {types.U8(), int(fired)},
						})),
					channels.Digest{Key: p, DataType: telem.Float64T},
					channels.Digest{Key: startCmd, DataType: telem.Uint8T},
					channels.Digest{Key: fired, DataType: telem.Uint8T},
				)
				DeferCleanup(h.Close)
				h.Step(ctx, p, telem.NewSeriesV(510.0))
				trigger(h, ctx, startCmd)
				fr, _ := h.Flush()
				Expect(readAll[uint8](fr, fired)).To(Equal([]uint8{1}))
			},
		)

		DescribeTable("Should pass a gate on a peak after it starts",
			func(ctx SpecContext, line string) {
				h := open(ctx, gate(line))
				Expect(readAll[uint8](send(ctx, h, telem.Now(), 490, 490), fired)).
					To(BeEmpty())
				first := send(ctx, h, telem.Now(), 510, 490)
				advance(h, ctx, telem.Millisecond)
				second, _ := h.Flush()
				Expect(append(
					readAll[uint8](first, fired),
					readAll[uint8](second, fired)...,
				)).To(Equal([]uint8{1}))
			},
			Entry("with => next", "p > 500 => next"),
			Entry("with no =>", "p > 500"),
		)

		It("Should not check old samples again when a variable changes",
			func(ctx SpecContext) {
				h := open(ctx, "max $= 600.0\nlimit -> max\n"+
					watch("p > max => abort"))
				Expect(readAll[uint8](send(ctx, h, telem.Now(), 510, 490), fired)).
					To(BeEmpty())
				h.Step(ctx, limit, telem.NewSeriesV(500.0))
				advance(h, ctx, telem.Millisecond)
				fr, _ := h.Flush()
				Expect(readAll[uint8](fr, fired)).To(BeEmpty())
			},
		)

		It("Should write one value for the samples of an expression before a write",
			func(ctx SpecContext) {
				h := open(ctx, "p * 2 -> out")
				Expect(readAll[float64](send(ctx, h, telem.Now(), 1, 2, 3), out)).
					To(Equal([]float64{6}))
			},
		)
	})
})
