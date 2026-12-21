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
	"fmt"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("User modules", func() {
	const (
		trig    uint32 = 100
		fnOut   uint32 = 101
		seqOut  uint32 = 102
		textOut uint32 = 103
		trig2   uint32 = 104
		fnOut2  uint32 = 105
	)
	resolver := channelSymbols(map[string]channelDef{
		"trig":     {types.U8(), int(trig)},
		"fn_out":   {types.I64(), int(fnOut)},
		"seq_out":  {types.U8(), int(seqOut)},
		"text_out": {types.String(), int(textOut)},
		"trig2":    {types.U8(), int(trig2)},
		"fn_out2":  {types.I64(), int(fnOut2)},
	})
	digests := []channels.Digest{
		{Key: trig, DataType: telem.Uint8T},
		{Key: fnOut, DataType: telem.Int64T},
		{Key: seqOut, DataType: telem.Uint8T},
		{Key: textOut, DataType: telem.StringT},
		{Key: trig2, DataType: telem.Uint8T},
		{Key: fnOut2, DataType: telem.Int64T},
	}
	last := func(fr telem.Frame[uint32], key uint32) telem.Series {
		GinkgoHelper()
		ch := fr.Get(key)
		Expect(ch.Series).ToNot(BeEmpty(), "channel %d not written", key)
		return ch.Series[len(ch.Series)-1]
	}
	// run ingests one trigger sample per pulse, settles the program after each,
	// and returns what it wrote.
	run := func(ctx SpecContext, h *runtimeHarness, pulses int) telem.Frame[uint32] {
		GinkgoHelper()
		elapsed := telem.TimeSpan(0)
		for range pulses {
			h.Ingest(trig, telem.NewSeriesV[uint8](1))
			for range 3 {
				elapsed += telem.Millisecond
				h.Tick(ctx, elapsed)
				h.channelState.ClearReads()
			}
		}
		out, _ := h.Flush()
		return out
	}
	// pulses ingests one trigger sample per value, settles the program after each,
	// and returns what it wrote after each sample.
	pulses := func(
		ctx SpecContext,
		h *runtimeHarness,
		values ...uint8,
	) []telem.Frame[uint32] {
		GinkgoHelper()
		elapsed := telem.TimeSpan(0)
		frames := make([]telem.Frame[uint32], 0, len(values))
		for _, v := range values {
			h.Ingest(trig, telem.NewSeriesV[uint8](v))
			for range 3 {
				elapsed += telem.Millisecond
				h.Tick(ctx, elapsed)
				h.channelState.ClearReads()
			}
			out, _ := h.Flush()
			frames = append(frames, out)
		}
		return frames
	}

	// send ingests v on key, settles the program, and returns what it wrote.
	send := func(
		ctx SpecContext,
		h *runtimeHarness,
		key uint32,
		v uint8,
	) telem.Frame[uint32] {
		GinkgoHelper()
		h.Ingest(key, telem.NewSeriesV[uint8](v))
		for i := range 3 {
			h.Tick(ctx, telem.TimeSpan(i+1)*telem.Millisecond)
			h.channelState.ClearReads()
		}
		out, _ := h.Flush()
		return out
	}
	// all returns every sample written to key across frames.
	all := func(frames []telem.Frame[uint32], key uint32) []int64 {
		r := make([]int64, 0, len(frames))
		for _, fr := range frames {
			r = append(r, readAll[int64](fr, key)...)
		}
		return r
	}

	It("Should call an exported function and activate an exported sequence", func(
		ctx SpecContext,
	) {
		h := newModuleRuntimeHarness(ctx, `
import m

trig -> m.f() -> fn_out
trig == 1 => m.s()
`, map[string]string{"m": `
export func f() {t u8} i64 { return 7 }
export sequence s() { stage a { 1 -> seq_out } }
`}, resolver, digests...)
		defer h.Close(ctx)
		out := run(ctx, h, 1)
		Expect(last(out, fnOut).Unmarshal[int64]()).To(Equal([]int64{7}))
		Expect(last(out, seqOut).Unmarshal[uint8]()).To(Equal([]uint8{1}))
	})

	It("Should call through a module that imports a module", func(ctx SpecContext) {
		h := newModuleRuntimeHarness(ctx, `
import lib.a

trig -> a.f() -> fn_out
`, map[string]string{
			"lib.a": "import lib.b\n\nexport func f() {t u8} i64 { return b.h() + 1 }",
			"lib.b": "export func h() i64 { return 41 }",
		}, resolver, digests...)
		defer h.Close(ctx)
		out := run(ctx, h, 1)
		Expect(last(out, fnOut).Unmarshal[int64]()).To(Equal([]int64{42}))
	})

	It("Should read an exported expression variable", func(ctx SpecContext) {
		h := newModuleRuntimeHarness(ctx, `
import m

m.doubled -> fn_out
`, map[string]string{"m": `
export doubled := i64(trig) * 2
`}, resolver, digests...)
		defer h.Close(ctx)
		out := run(ctx, h, 1)
		Expect(last(out, fnOut).Unmarshal[int64]()).To(Equal([]int64{2}))
	})

	It("Should read a dependency's expression variable from a module stage", func(
		ctx SpecContext,
	) {
		h := newModuleRuntimeHarness(ctx, `
import a

trig == 1 => a.s()
`, map[string]string{
			"a": "import b\n\nexport stage s() { b.doubled -> fn_out }",
			"b": "export doubled := i64(trig) * 2",
		}, resolver, digests...)
		defer h.Close(ctx)
		out := run(ctx, h, 2)
		vals := last(out, fnOut).Unmarshal[int64]()
		Expect(vals[len(vals)-1]).To(Equal(int64(2)))
	})

	It("Should read an exported expression variable inside an expression", func(
		ctx SpecContext,
	) {
		h := newModuleRuntimeHarness(ctx, `
import m

m.doubled + 1 -> fn_out
`, map[string]string{"m": `
export doubled := i64(trig) * 2
`}, resolver, digests...)
		defer h.Close(ctx)
		vals := last(run(ctx, h, 1), fnOut).Unmarshal[int64]()
		Expect(vals[len(vals)-1]).To(Equal(int64(3)))
	})

	It("Should format an exported expression variable", func(ctx SpecContext) {
		h := newModuleRuntimeHarness(ctx, `
import m

trig -> f"v={m.doubled}" -> text_out
`, map[string]string{"m": `
export doubled := i64(trig) * 2
`}, resolver, digests...)
		defer h.Close(ctx)
		texts := last(run(ctx, h, 1), textOut).Unmarshal[string]()
		Expect(texts[len(texts)-1]).To(Equal("v=2"))
	})

	It(
		"Should read a dependency's expression variable inside a module expression",
		func(
			ctx SpecContext,
		) {
			h := newModuleRuntimeHarness(ctx, `
import a

trig == 1 => a.s()
`, map[string]string{
				"a": "import b\n\nexport stage s() { b.doubled + 1 -> fn_out }",
				"b": "export doubled := i64(trig) * 2",
			}, resolver, digests...)
			defer h.Close(ctx)
			vals := last(run(ctx, h, 2), fnOut).Unmarshal[int64]()
			Expect(vals[len(vals)-1]).To(Equal(int64(3)))
		},
	)

	It("Should bind a variable to an exported channel alias", func(ctx SpecContext) {
		h := newModuleRuntimeHarness(ctx, `
import m

x := m.b
x -> seq_out
`, map[string]string{"m": "export b := trig"}, resolver, digests...)
		defer h.Close(ctx)
		vals := last(run(ctx, h, 1), seqOut).Unmarshal[uint8]()
		Expect(vals[len(vals)-1]).To(Equal(uint8(1)))
	})

	It("Should alias an exported channel alias inside a function", func(
		ctx SpecContext,
	) {
		h := newModuleRuntimeHarness(ctx, `
import m

func f() u8 {
    x := m.b
    return x
}

trig -> f() -> seq_out
`, map[string]string{"m": "export b := trig"}, resolver, digests...)
		defer h.Close(ctx)
		vals := last(run(ctx, h, 1), seqOut).Unmarshal[uint8]()
		Expect(vals[len(vals)-1]).To(Equal(uint8(1)))
	})

	It("Should bind a variable to an exported function that reads a channel", func(
		ctx SpecContext,
	) {
		h := newModuleRuntimeHarness(ctx, `
import m

x := m.f()
x + 1 -> fn_out
`, map[string]string{"m": "export func f() i64 { return i64(trig) * 2 }"},
			resolver, digests...)
		defer h.Close(ctx)
		vals := last(run(ctx, h, 1), fnOut).Unmarshal[int64]()
		Expect(vals[len(vals)-1]).To(Equal(int64(3)))
	})

	Describe("Triggers", func() {
		It("Should fire an expression on each sample of an exported alias", func(
			ctx SpecContext,
		) {
			h := newModuleRuntimeHarness(ctx, `
import m

i64(m.b) * 2 -> fn_out
`, map[string]string{"m": "export b := trig"}, resolver, digests...)
			defer h.Close(ctx)
			frames := pulses(ctx, h, 1, 3)
			Expect(
				last(frames[0], fnOut).Unmarshal[int64](),
			).To(ContainElement(int64(2)))
			Expect(
				last(frames[1], fnOut).Unmarshal[int64](),
			).To(ContainElement(int64(6)))
		})

		It(
			"Should fire an expression on each value of an exported expression variable",
			func(
				ctx SpecContext,
			) {
				h := newModuleRuntimeHarness(ctx, `
import m

m.doubled + 1 -> fn_out
`, map[string]string{"m": "export doubled := i64(trig) * 2"}, resolver, digests...)
				defer h.Close(ctx)
				frames := pulses(ctx, h, 1, 2)
				Expect(
					last(frames[0], fnOut).Unmarshal[int64](),
				).To(ContainElement(int64(3)))
				Expect(
					last(frames[1], fnOut).Unmarshal[int64](),
				).To(ContainElement(int64(5)))
			},
		)

		It("Should fire a flow from a variable bound to an exported alias", func(
			ctx SpecContext,
		) {
			h := newModuleRuntimeHarness(ctx, `
import m

x := m.b
x -> seq_out
`, map[string]string{"m": "export b := trig"}, resolver, digests...)
			defer h.Close(ctx)
			frames := pulses(ctx, h, 1, 4)
			Expect(
				last(frames[0], seqOut).Unmarshal[uint8](),
			).To(ContainElement(uint8(1)))
			Expect(
				last(frames[1], seqOut).Unmarshal[uint8](),
			).To(ContainElement(uint8(4)))
		})

		It("Should fire a flow from a variable bound to an exported function", func(
			ctx SpecContext,
		) {
			h := newModuleRuntimeHarness(ctx, `
import m

x := m.f()
x -> fn_out
`, map[string]string{"m": "export func f() i64 { return i64(trig) * 2 }"},
				resolver, digests...)
			defer h.Close(ctx)
			frames := pulses(ctx, h, 1, 3)
			Expect(
				last(frames[0], fnOut).Unmarshal[int64](),
			).To(ContainElement(int64(2)))
			Expect(
				last(frames[1], fnOut).Unmarshal[int64](),
			).To(ContainElement(int64(6)))
		})

		It("Should transition on an exported expression variable", func(
			ctx SpecContext,
		) {
			h := newModuleRuntimeHarness(ctx, `
import m

sequence main() {
    stage wait {
        m.doubled > 2 => next
    }
    stage done {
        u8(1) -> seq_out
    }
}

trig == 1 => main()
`, map[string]string{"m": "export doubled := i64(trig) * 2"}, resolver, digests...)
			defer h.Close(ctx)
			frames := pulses(ctx, h, 1, 2)
			Expect(frames[0].Get(seqOut).Series).To(BeEmpty())
			Expect(
				last(frames[1], seqOut).Unmarshal[uint8](),
			).To(ContainElement(uint8(1)))
		})

		It("Should transition a module sequence on a dependency's variable", func(
			ctx SpecContext,
		) {
			h := newModuleRuntimeHarness(ctx, `
import a

trig == 1 => a.s()
`, map[string]string{
				"a": `
import b

export sequence s() {
    stage wait {
        b.doubled > 2 => next
    }
    stage done {
        u8(1) -> seq_out
    }
}`,
				"b": "export doubled := i64(trig) * 2",
			}, resolver, digests...)
			defer h.Close(ctx)
			frames := pulses(ctx, h, 1, 2)
			Expect(frames[0].Get(seqOut).Series).To(BeEmpty())
			Expect(
				last(frames[1], seqOut).Unmarshal[uint8](),
			).To(ContainElement(uint8(1)))
		})

		Describe("Calls that read channels", func() {
			const (
				a    uint32 = 110
				b    uint32 = 111
				c    uint32 = 112
				done uint32 = 113
				sum  uint32 = 114
			)
			const turbo = `
limit f32 := 15

export func stopped() bool {
    return a < limit and b < limit and c < limit
}

export func total() f32 {
    return a + b + c
}`
			const cooldown = `
sequence s() {
    stage cool {
        %s => next
    }
    stage evacuate {
        u8(1) -> done
        trig == 2 => cool
    }
}

trig == 1 => s()
`
			newHarness := func(
				ctx SpecContext,
				source string,
				modules map[string]string,
			) *runtimeHarness {
				GinkgoHelper()
				return newModuleRuntimeHarness(
					ctx,
					source,
					modules,
					slices.Concat(resolver, channelSymbols(map[string]channelDef{
						"a":    {types.F32(), int(a)},
						"b":    {types.F32(), int(b)},
						"c":    {types.F32(), int(c)},
						"done": {types.U8(), int(done)},
						"sum":  {types.F32(), int(sum)},
					})),
					slices.Concat(digests, []channels.Digest{
						{Key: done, DataType: telem.Uint8T},
						{Key: sum, DataType: telem.Float32T},
					})...,
				)
			}
			// set ingests v on key, settles the program, and returns what it wrote.
			set := func(
				ctx SpecContext,
				h *runtimeHarness,
				key uint32,
				v float32,
			) telem.Frame[uint32] {
				GinkgoHelper()
				h.Ingest(key, telem.NewSeriesV(v))
				for t := range 3 {
					h.Tick(ctx, telem.TimeSpan(t+1)*telem.Millisecond)
					h.channelState.ClearReads()
				}
				out, _ := h.Flush()
				return out
			}
			// SY-5483 will make a call wait for a value. Until then, an empty channel
			// reads as 0, so every channel gets a value before the sequence starts.
			start := func(ctx SpecContext, h *runtimeHarness) {
				GinkgoHelper()
				for _, key := range []uint32{a, b, c} {
					set(ctx, h, key, 20)
				}
				Expect(pulses(ctx, h, 1)[0].Get(done).Series).To(BeEmpty())
			}
			// drop lowers each channel below the limit in order and returns what the
			// last drop wrote. The earlier drops must write nothing.
			drop := func(
				ctx SpecContext,
				h *runtimeHarness,
				order ...uint32,
			) telem.Frame[uint32] {
				GinkgoHelper()
				for _, key := range order[:len(order)-1] {
					Expect(set(ctx, h, key, 10).Get(done).Series).To(BeEmpty())
				}
				return set(ctx, h, order[len(order)-1], 10)
			}
			modules := map[string]string{"turbo": turbo}
			module := "import turbo\n" + fmt.Sprintf(cooldown, "turbo.stopped()")

			DescribeTable(
				"Should transition when the last channel a function reads updates",
				func(ctx SpecContext, order ...uint32) {
					h := newHarness(ctx, module, modules)
					defer h.Close(ctx)
					start(ctx, h)
					Expect(last(drop(ctx, h, order...), done).Unmarshal[uint8]()).
						To(Equal([]uint8{1}))
				},
				Entry("a updates last", b, c, a),
				Entry("b updates last", a, c, b),
				Entry("c updates last", a, b, c),
			)

			It("Should not transition on a channel that rose again", func(
				ctx SpecContext,
			) {
				h := newHarness(ctx, module, modules)
				defer h.Close(ctx)
				start(ctx, h)
				Expect(set(ctx, h, a, 10).Get(done).Series).To(BeEmpty())
				Expect(set(ctx, h, a, 20).Get(done).Series).To(BeEmpty())
				Expect(drop(ctx, h, b, c).Get(done).Series).To(BeEmpty())
				Expect(last(set(ctx, h, a, 10), done).Unmarshal[uint8]()).
					To(Equal([]uint8{1}))
			})

			DescribeTable(
				"Should transition on a function defined",
				func(ctx SpecContext, source string, modules map[string]string) {
					h := newHarness(ctx, source, modules)
					defer h.Close(ctx)
					start(ctx, h)
					Expect(last(drop(ctx, h, a, b, c), done).Unmarshal[uint8]()).
						To(Equal([]uint8{1}))
				},
				Entry(
					"in the automation",
					strings.ReplaceAll(turbo, "export ", "")+
						fmt.Sprintf(cooldown, "stopped()"),
					nil,
				),
				Entry(
					"in a module that imports a module",
					"import lib.turbo\n"+fmt.Sprintf(cooldown, "turbo.stopped()"),
					map[string]string{
						"lib.limits": "export limit f32 := 15",
						"lib.turbo": `
import lib.limits

export func stopped() bool {
    return a < limits.limit and b < limits.limit and c < limits.limit
}`,
					},
				),
			)

			It("Should transition again after the stage is re-entered", func(
				ctx SpecContext,
			) {
				h := newHarness(ctx, module, modules)
				defer h.Close(ctx)
				start(ctx, h)
				Expect(last(drop(ctx, h, a, b, c), done).Unmarshal[uint8]()).
					To(Equal([]uint8{1}))
				for _, key := range []uint32{a, b, c} {
					set(ctx, h, key, 20)
				}
				Expect(pulses(ctx, h, 2)[0].Get(done).Series).To(BeEmpty())
				Expect(last(drop(ctx, h, b, c, a), done).Unmarshal[uint8]()).
					To(Equal([]uint8{1}))
			})

			It("Should write a function's result when any channel it reads updates",
				func(ctx SpecContext) {
					h := newHarness(
						ctx,
						"import turbo\n\nturbo.total() -> sum",
						modules,
					)
					defer h.Close(ctx)
					keys := []uint32{a, b, c}
					for _, key := range keys {
						set(ctx, h, key, 1)
					}
					sums := make([]float32, len(keys))
					for i, key := range keys {
						vals := last(set(ctx, h, key, 2), sum).Unmarshal[float32]()
						sums[i] = vals[len(vals)-1]
					}
					Expect(sums).To(Equal([]float32{4, 5, 6}))
				},
			)
		})
	})

	It("Should run an exported function that formats a channel it reads", func(
		ctx SpecContext,
	) {
		h := newModuleRuntimeHarness(ctx, `
import m

m.reactive() -> text_out
`, map[string]string{"m": `
export func reactive() str { return f"Data: {trig}" }
`}, resolver, digests...)
		defer h.Close(ctx)
		out := run(ctx, h, 1)
		texts := last(out, textOut).Unmarshal[string]()
		Expect(texts[len(texts)-1]).To(Equal("Data: 1"))
	})

	Describe("Stateful variables", func() {
		const counter = `
export func count() i64 {
    n i64 $= 0
    n = n + 1
    return n
}`

		It("Should keep a stateful variable across calls to an exported function", func(
			ctx SpecContext,
		) {
			h := newModuleRuntimeHarness(ctx, `
import m

trig -> m.count() -> fn_out
`, map[string]string{"m": counter}, resolver, digests...)
			defer h.Close(ctx)
			Expect(all(pulses(ctx, h, 1, 1, 1, 1), fnOut)).
				To(Equal([]int64{1, 2, 3, 4}))
		})

		It("Should keep separate state for each call site", func(ctx SpecContext) {
			h := newModuleRuntimeHarness(ctx, `
import m

trig -> m.count() -> fn_out
trig2 -> m.count() -> fn_out2
`, map[string]string{"m": counter}, resolver, digests...)
			defer h.Close(ctx)
			frames := pulses(ctx, h, 1, 1, 1)
			h.Ingest(trig2, telem.NewSeriesV[uint8](1))
			frames = append(frames, pulses(ctx, h, 1)...)
			Expect(all(frames, fnOut)).To(Equal([]int64{1, 2, 3, 4}))
			Expect(all(frames, fnOut2)).To(Equal([]int64{1}))
		})

		It("Should keep state in a function called from a module stage", func(
			ctx SpecContext,
		) {
			h := newModuleRuntimeHarness(ctx, `
import m

true => m.s()
`, map[string]string{"m": counter + `

export sequence s() { stage a { trig -> count() -> fn_out } }`},
				resolver, digests...)
			defer h.Close(ctx)
			// The first pulse is in the cycle that starts the sequence.
			Expect(all(pulses(ctx, h, 1, 1, 1, 1), fnOut)).
				To(Equal([]int64{1, 2, 3}))
		})

		It("Should keep state in a function of a module that a module imports", func(
			ctx SpecContext,
		) {
			h := newModuleRuntimeHarness(ctx, `
import lib.a

trig -> a.f() -> fn_out
`, map[string]string{
				"lib.a": `
import lib.b

export func f() {t u8} i64 {
    calls i64 $= 0
    calls = calls + 1
    return calls * 100 + b.count()
}`,
				"lib.b": counter,
			}, resolver, digests...)
			defer h.Close(ctx)
			Expect(all(pulses(ctx, h, 1, 1, 1, 1), fnOut)).
				To(Equal([]int64{101, 202, 303, 404}))
		})

		It("Should keep separate state for each module that imports a module", func(
			ctx SpecContext,
		) {
			h := newModuleRuntimeHarness(ctx, `
import lib.a
import lib.c

trig -> a.f() -> fn_out
trig -> c.f() -> fn_out2
`, map[string]string{
				"lib.a": "import lib.b\n\nexport func f() {t u8} i64 { return b.count() }",
				"lib.c": "import lib.b\n\nexport func f() {t u8} i64 { return b.count() }",
				"lib.b": counter,
			}, resolver, digests...)
			defer h.Close(ctx)
			frames := pulses(ctx, h, 1, 1, 1)
			Expect(all(frames, fnOut)).To(Equal([]int64{1, 2, 3}))
			Expect(all(frames, fnOut2)).To(Equal([]int64{1, 2, 3}))
		})

		It("Should keep state in an exported function bound to a variable", func(
			ctx SpecContext,
		) {
			h := newModuleRuntimeHarness(ctx, `
import m

x := m.sum()
x -> fn_out
`, map[string]string{"m": `
export func sum() i64 {
    n i64 $= 0
    n = n + i64(trig)
    return n
}`}, resolver, digests...)
			defer h.Close(ctx)
			Expect(all(pulses(ctx, h, 1, 2, 3), fnOut)).To(Equal([]int64{1, 3, 6}))
		})

		It("Should reset a function's state when its module stage is re-entered", func(
			ctx SpecContext,
		) {
			h := newModuleRuntimeHarness(ctx, `
import m

trig2 == 1 => m.s()
`, map[string]string{"m": counter + `

export sequence s() {
    stage a {
        trig -> count() -> fn_out
        trig2 == 2 => next
    }
    stage b {
        trig2 == 3 => a
    }
}`}, resolver, digests...)
			defer h.Close(ctx)
			send(ctx, h, trig2, 1)
			Expect(all([]telem.Frame[uint32]{
				send(ctx, h, trig, 1),
				send(ctx, h, trig, 1),
			}, fnOut)).To(Equal([]int64{1, 2}))
			send(ctx, h, trig2, 2)
			send(ctx, h, trig2, 3)
			Expect(all([]telem.Frame[uint32]{send(ctx, h, trig, 1)}, fnOut)).
				To(Equal([]int64{1}))
		})

		It("Should keep a module sequence's state across stage re-entry", func(
			ctx SpecContext,
		) {
			h := newModuleRuntimeHarness(ctx, `
import m

trig2 == 1 => m.s()
`, map[string]string{"m": `
export sequence s() {
    x i64 $= 0
    stage a {
        x = x + 1
        x -> fn_out
        trig2 == 2 => next
    }
    stage b {
        trig2 == 3 => a
    }
}`}, resolver, digests...)
			defer h.Close(ctx)
			first := last(send(ctx, h, trig2, 1), fnOut).Unmarshal[int64]()
			Expect(first[len(first)-1]).To(Equal(int64(1)))
			Expect(send(ctx, h, trig2, 2).Get(fnOut).Series).To(BeEmpty())
			again := send(ctx, h, trig2, 3)
			Expect(all([]telem.Frame[uint32]{again}, fnOut)).To(Equal([]int64{2}))
		})
	})

	It("Should activate a module sequence from inside a sequence", func(
		ctx SpecContext,
	) {
		h := newModuleRuntimeHarness(ctx, `
import m as mm

sequence main() {
    stage go { trig == 1 => mm.s() }
}

true => main()
`, map[string]string{"m": `
export sequence s() { stage a { 1 -> seq_out } }
`}, resolver, digests...)
		defer h.Close(ctx)
		// The first pulse is in the cycle that starts main, so the second leaves go.
		out := run(ctx, h, 2)
		Expect(last(out, seqOut).Unmarshal[uint8]()).To(Equal([]uint8{1}))
	})

	Describe("Sequences and stages with parameters", func() {
		written := func(fr telem.Frame[uint32], key uint32) bool {
			return len(fr.Get(key).Series) > 0
		}

		It("Should run each call of an exported sequence as its own instance", func(
			ctx SpecContext,
		) {
			h := newModuleRuntimeHarness(ctx, `
import m

trig == 1 => m.set(fn_out, 1)
trig2 == 1 => m.set(fn_out2, 2)
`, map[string]string{"m": `
offset i64 := 5

export sequence set(out chan i64, value i64) {
    stage write {
        value + offset -> out
    }
}
`}, resolver, digests...)
			defer h.Close(ctx)
			out := send(ctx, h, trig, 1)
			Expect(last(out, fnOut).Unmarshal[int64]()).To(Equal([]int64{6}))
			Expect(written(out, fnOut2)).To(BeFalse())
			out = send(ctx, h, trig2, 1)
			Expect(last(out, fnOut2).Unmarshal[int64]()).To(Equal([]int64{7}))
		})

		It("Should run each call of an exported stage as its own instance", func(
			ctx SpecContext,
		) {
			h := newModuleRuntimeHarness(ctx, `
import m

trig == 1 => m.hold(fn_out, 1)
trig2 == 1 => m.hold(fn_out2, 2)
`, map[string]string{"m": `
offset i64 := 5

export stage hold(out chan i64, value i64) {
    value + offset -> out
}
`}, resolver, digests...)
			defer h.Close(ctx)
			out := send(ctx, h, trig, 1)
			Expect(last(out, fnOut).Unmarshal[int64]()).To(Equal([]int64{6}))
			Expect(written(out, fnOut2)).To(BeFalse())
			out = send(ctx, h, trig2, 1)
			Expect(last(out, fnOut2).Unmarshal[int64]()).To(Equal([]int64{7}))
		})

		It("Should start the copy of an exported stage that a variable names", func(
			ctx SpecContext,
		) {
			h := newModuleRuntimeHarness(ctx, `
import m

a := m.hold(fn_out, 1)
trig == 1 => a
`, map[string]string{"m": `
offset i64 := 5

export stage hold(out chan i64, value i64) {
    value + offset -> out
}
`}, resolver, digests...)
			defer h.Close(ctx)
			out := send(ctx, h, trig2, 1)
			Expect(written(out, fnOut)).To(BeFalse())
			out = send(ctx, h, trig, 1)
			Expect(last(out, fnOut).Unmarshal[int64]()).To(Equal([]int64{6}))
		})

		DescribeTable("Should set authority on a channel parameter of an exported",
			func(ctx SpecContext, module string) {
				h := newModuleRuntimeHarness(ctx, `
import m

trig == 1 => m.take(fn_out, 220)
trig2 == 1 => m.take(fn_out2, 90)
`, map[string]string{"m": module}, resolver, digests...)
				defer h.Close(ctx)
				send(ctx, h, trig, 1)
				changes := h.FlushAuthority()
				Expect(changes).To(HaveLen(1))
				Expect(changes[0].Authority).To(Equal(uint8(220)))
				Expect(changes[0].Channel).To(HaveValue(Equal(fnOut)))
				send(ctx, h, trig2, 1)
				changes = h.FlushAuthority()
				Expect(changes).To(HaveLen(1))
				Expect(changes[0].Authority).To(Equal(uint8(90)))
				Expect(changes[0].Channel).To(HaveValue(Equal(fnOut2)))
			},
			Entry("stage", `
import control

export stage take(out chan i64, level u8) {
    control.set_authority(value=level, channel=out)
    1 -> out
}
`),
			Entry("sequence", `
import control

export sequence take(out chan i64, level u8) {
    stage run {
        control.set_authority(value=level, channel=out)
        1 -> out
    }
}
`),
		)

		It("Should call a sequence the module does not export from one it does", func(
			ctx SpecContext,
		) {
			h := newModuleRuntimeHarness(ctx, `
import m

trig == 1 => m.arm(fn_out)
`, map[string]string{"m": `
sequence set(out chan i64, value i64) {
    stage write {
        value -> out
    }
}

export sequence arm(out chan i64) {
    stage wait {
        trig2 == 1 => set(out, 9)
    }
}
`}, resolver, digests...)
			defer h.Close(ctx)
			out := send(ctx, h, trig, 1)
			Expect(written(out, fnOut)).To(BeFalse())
			out = send(ctx, h, trig2, 1)
			Expect(last(out, fnOut).Unmarshal[int64]()).To(Equal([]int64{9}))
		})

		It("Should run a call that the module makes itself", func(ctx SpecContext) {
			h := newModuleRuntimeHarness(ctx, `
import m

trig == 1 => m.s()
`, map[string]string{"m": `
sequence set(out chan i64, value i64) {
    stage write {
        value -> out
    }
}

export sequence s() {
    stage wait {
        trig2 == 1 => set(fn_out, 3)
    }
}
`}, resolver, digests...)
			defer h.Close(ctx)
			send(ctx, h, trig, 1)
			out := send(ctx, h, trig2, 1)
			Expect(last(out, fnOut).Unmarshal[int64]()).To(Equal([]int64{3}))
		})

		DescribeTable(
			"Should start the sequence that a call passes to an exported stage",
			func(ctx SpecContext, source string, value int64) {
				modules := map[string]string{"m": `
offset i64 := 5

export sequence fill(out chan i64, value i64) {
    stage open {
        value + offset -> out
    }
    stage close {
        value + offset + 10 -> out
    }
}

export stage monitor(run sequence) {
    trig2 == 1 => run.close
}

export a := fill(fn_out, 1)
`}
				h := newModuleRuntimeHarness(
					ctx, "import m\n"+source, modules, resolver, digests...,
				)
				defer h.Close(ctx)
				out := send(ctx, h, trig, 1)
				Expect(written(out, fnOut)).To(BeFalse())
				out = send(ctx, h, trig2, 1)
				Expect(last(out, fnOut).Unmarshal[int64]()).To(Equal([]int64{value}))
			},
			Entry("as a variable that the module exports",
				"trig == 1 => m.monitor(m.a)", int64(16)),
			Entry("as a variable of the program",
				"b := m.fill(fn_out, 2)\ntrig == 1 => m.monitor(b)", int64(17)),
		)

		It("Should go to the step an exported stage gets from an inline call", func(
			ctx SpecContext,
		) {
			h := newModuleRuntimeHarness(ctx, `
import m

sequence main() {
    stage press {
        inline m.watch(vent)
    }
    stage vent {
        9 -> fn_out
    }
}

trig == 1 => main()
`, map[string]string{"m": `
export stage watch(target stage) {
    trig2 == 1 => target
}
`}, resolver, digests...)
			defer h.Close(ctx)
			out := send(ctx, h, trig, 1)
			Expect(written(out, fnOut)).To(BeFalse())
			out = send(ctx, h, trig2, 1)
			Expect(last(out, fnOut).Unmarshal[int64]()).To(Equal([]int64{9}))
		})

		Describe("An exported variable that names a copy of a body", func() {
			modules := map[string]string{"m": `
offset i64 := 5
gain i64 := 3

export sequence fill(out chan i64, value i64) {
    stage open {
        value + offset -> out
    }
    stage close {
        value + offset + 10 -> out
    }
}

export a := fill(fn_out, 1)
export scaled := fill(fn_out2, gain * 2)
`}
			open := func(ctx SpecContext, source string) *runtimeHarness {
				GinkgoHelper()
				h := newModuleRuntimeHarness(
					ctx, "import m\n"+source, modules, resolver, digests...,
				)
				DeferCleanup(func() { h.Close(ctx) })
				return h
			}

			It("Should start the copy of the body that the module declares", func(
				ctx SpecContext,
			) {
				h := open(ctx, "trig == 1 => m.a")
				out := send(ctx, h, trig2, 1)
				Expect(written(out, fnOut)).To(BeFalse())
				out = send(ctx, h, trig, 1)
				Expect(last(out, fnOut).Unmarshal[int64]()).To(Equal([]int64{6}))
			})

			It("Should start a stopped copy of the body at the stage", func(
				ctx SpecContext,
			) {
				h := open(ctx, "trig == 1 => m.a.close")
				out := send(ctx, h, trig, 1)
				Expect(last(out, fnOut).Unmarshal[int64]()).To(Equal([]int64{16}))
			})

			It("Should use one copy of the body for each flow that names it", func(
				ctx SpecContext,
			) {
				h := open(ctx, "trig == 1 => m.a\ntrig2 == 1 => m.a.close")
				out := send(ctx, h, trig, 1)
				Expect(last(out, fnOut).Unmarshal[int64]()).To(Equal([]int64{6}))
				out = send(ctx, h, trig2, 1)
				Expect(last(out, fnOut).Unmarshal[int64]()).To(Equal([]int64{16}))
			})

			It("Should use the copy of the module for a variable of the program", func(
				ctx SpecContext,
			) {
				h := open(ctx, "u := m.a\ntrig == 1 => m.a\ntrig2 == 1 => u.close")
				out := send(ctx, h, trig, 1)
				Expect(last(out, fnOut).Unmarshal[int64]()).To(Equal([]int64{6}))
				out = send(ctx, h, trig2, 1)
				Expect(last(out, fnOut).Unmarshal[int64]()).To(Equal([]int64{16}))
			})

			It(
				"Should use the copy of a module for a variable that a second exports",
				func(
					ctx SpecContext,
				) {
					h := newModuleRuntimeHarness(ctx, `
import (m c)

trig == 1 => m.a
trig2 == 1 => c.u.close
`, map[string]string{"m": modules["m"], "c": `
import m

export u := m.a
`}, resolver, digests...)
					defer h.Close(ctx)
					out := send(ctx, h, trig, 1)
					Expect(last(out, fnOut).Unmarshal[int64]()).To(Equal([]int64{6}))
					out = send(ctx, h, trig2, 1)
					Expect(last(out, fnOut).Unmarshal[int64]()).To(Equal([]int64{16}))
				},
			)

			It("Should bind an argument that reads a variable the module keeps", func(
				ctx SpecContext,
			) {
				h := open(ctx, "trig == 1 => m.scaled")
				out := send(ctx, h, trig, 1)
				Expect(last(out, fnOut2).Unmarshal[int64]()).To(Equal([]int64{11}))
			})

			It("Should start the body that an exported variable declares", func(
				ctx SpecContext,
			) {
				h := newModuleRuntimeHarness(ctx, `
import m

trig == 1 => m.main
trig2 == 1 => m.main.close
`, map[string]string{"m": `
export main := sequence {
    stage open {
        1 -> fn_out
    }
    stage close {
        2 -> fn_out
    }
}
`}, resolver, digests...)
				defer h.Close(ctx)
				out := send(ctx, h, trig, 1)
				Expect(last(out, fnOut).Unmarshal[int64]()).To(Equal([]int64{1}))
				out = send(ctx, h, trig2, 1)
				Expect(last(out, fnOut).Unmarshal[int64]()).To(Equal([]int64{2}))
			})

			It("Should start a new copy of a body of the module at the stage", func(
				ctx SpecContext,
			) {
				h := open(ctx, "trig == 1 => m.fill(fn_out, 1).close")
				out := send(ctx, h, trig, 1)
				Expect(last(out, fnOut).Unmarshal[int64]()).To(Equal([]int64{16}))
			})

			DescribeTable(
				"Should keep a flow of the module that starts the copy of the body",
				func(ctx SpecContext, starter string) {
					h := newModuleRuntimeHarness(ctx, `
import m

trig == 1 => `+starter+`
trig == 1 => m.a
`, map[string]string{"m": modules["m"] + `
export sequence starter() {
    stage wait {
        trig2 == 1 => a.close
    }
}

export waiter := starter()
`}, resolver, digests...)
					defer h.Close(ctx)
					out := send(ctx, h, trig, 1)
					Expect(last(out, fnOut).Unmarshal[int64]()).To(Equal([]int64{6}))
					out = send(ctx, h, trig2, 1)
					Expect(last(out, fnOut).Unmarshal[int64]()).To(Equal([]int64{16}))
				},
				Entry("in a sequence that the program starts", "m.starter()"),
				Entry("in a variable that the module declares", "m.waiter"),
			)

			It(
				"Should start the copy of the body again from a body that it exited to",
				func(
					ctx SpecContext,
				) {
					h := newModuleRuntimeHarness(ctx, `
import m

trig == 1 => m.b
`, map[string]string{"m": modules["m"] + `
sequence run() {
    stage go {
        1 -> fn_out
        trig2 == 1 => stop()
    }
}

stage stop() {
    2 -> fn_out
}

export b := run()
`}, resolver, digests...)
					defer h.Close(ctx)
					out := send(ctx, h, trig, 1)
					Expect(last(out, fnOut).Unmarshal[int64]()).To(Equal([]int64{1}))
					out = send(ctx, h, trig2, 1)
					Expect(last(out, fnOut).Unmarshal[int64]()).To(Equal([]int64{2}))
					out = send(ctx, h, trig, 1)
					Expect(last(out, fnOut).Unmarshal[int64]()).To(Equal([]int64{1}))
				},
			)

			DescribeTable("Should start the copy of the body from a stage",
				func(ctx SpecContext, target string, value int64) {
					h := open(ctx, `
stage wait() {
    trig2 == 1 => `+target+`
}
trig == 1 => wait()`)
					out := send(ctx, h, trig, 1)
					Expect(written(out, fnOut)).To(BeFalse())
					out = send(ctx, h, trig2, 1)
					Expect(
						last(out, fnOut).Unmarshal[int64](),
					).To(Equal([]int64{value}))
				},
				Entry("at the top", "m.a", int64(6)),
				Entry("at a stage", "m.a.close", int64(16)),
			)

			DescribeTable(
				"Should start the copy of the body from a module that imports it",
				func(ctx SpecContext, starter string) {
					h := newModuleRuntimeHarness(ctx, `
import outer

trig == 1 => `+starter+`
`, map[string]string{"m": modules["m"], "outer": `
import m

export sequence starter() {
    stage wait {
        trig2 == 1 => m.a.close
    }
}

export waiter := starter()
`}, resolver, digests...)
					defer h.Close(ctx)
					send(ctx, h, trig, 1)
					out := send(ctx, h, trig2, 1)
					Expect(last(out, fnOut).Unmarshal[int64]()).To(Equal([]int64{16}))
				},
				Entry("in a sequence that the program starts", "outer.starter()"),
				Entry("in a variable that the module declares", "outer.waiter"),
			)

			DescribeTable("Should run a new copy of the body after inline",
				func(ctx SpecContext, use string, key uint32, value int64) {
					h := open(
						ctx,
						"stage holder() {\n"+use+"\n}\ntrig == 1 => holder()",
					)
					out := send(ctx, h, trig, 1)
					Expect(last(out, key).Unmarshal[int64]()).To(Equal([]int64{value}))
				},
				Entry("from the top", "inline m.a", fnOut, int64(6)),
				Entry("from a stage", "inline m.a.close", fnOut, int64(16)),
				Entry("with an argument that reads a variable the module keeps",
					"inline m.scaled.close", fnOut2, int64(21)),
			)
		})
	})
})
