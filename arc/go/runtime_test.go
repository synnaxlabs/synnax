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
	"context"
	"math"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/arc/runtime/scheduler"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/stl/constant"
	"github.com/synnaxlabs/arc/stl/control"
	stlerrors "github.com/synnaxlabs/arc/stl/errors"
	stlmath "github.com/synnaxlabs/arc/stl/math"
	stlop "github.com/synnaxlabs/arc/stl/op"
	"github.com/synnaxlabs/arc/stl/selector"
	"github.com/synnaxlabs/arc/stl/series"
	"github.com/synnaxlabs/arc/stl/stable"
	"github.com/synnaxlabs/arc/stl/stateful"
	stlstrings "github.com/synnaxlabs/arc/stl/strings"
	"github.com/synnaxlabs/arc/stl/time"
	"github.com/synnaxlabs/arc/stl/variable"
	"github.com/synnaxlabs/arc/stl/wasm"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

// runtimeHarness provides a full end-to-end test harness that compiles Arc source
// code and executes it through the scheduler with real wasm nodes.
type runtimeHarness struct {
	scheduler      *scheduler.Scheduler
	channelState   *channels.ProgramState
	authorityState *control.ProgramState
	nodeState      *node.ProgramState
	timeMod        *time.Host
	clock          telem.MonoClock
	cycleNow       telem.TimeStamp
	wasmRT         wazero.Runtime
	closers        []func(context.Context) error
	alignment      telem.Alignment
}

func newRuntimeHarness(
	ctx context.Context,
	source string,
	channelSyms []symbol.Symbol,
	channelDigests ...channels.Digest,
) *runtimeHarness {
	GinkgoHelper()
	return newModuleRuntimeHarness(ctx, source, nil, channelSyms, channelDigests...)
}

// newFlowHarness opens a runtime harness for source with an input channel x of data
// type in at key 100 and an output channel out of data type out at key 200.
func newFlowHarness(
	ctx context.Context,
	source string,
	in, out telem.DataType,
) *runtimeHarness {
	GinkgoHelper()
	return newRuntimeHarness(ctx, source, channelSymbols(map[string]channelDef{
		"x":   {types.FromTelem(in), 100},
		"out": {types.FromTelem(out), 200},
	}),
		channels.Digest{Key: 100, DataType: in},
		channels.Digest{Key: 200, DataType: out},
	)
}

// compileWithModules compiles source with the STL, channelSyms, and the user modules in
// modules, keyed by import path.
func compileWithModules(
	ctx context.Context,
	source string,
	modules map[string]string,
	channelSyms []symbol.Symbol,
) arc.Program {
	GinkgoHelper()
	root := moduleRoot(modules, channelSyms)
	return MustSucceed(arc.CompileText(ctx, arc.Text{Raw: source}, root))
}

// moduleRoot returns a root with the STL, channelSyms, and the user modules in modules.
func moduleRoot(modules map[string]string, channelSyms []symbol.Symbol) *symbol.Symbol {
	ambient := func() []*symbol.Symbol {
		stlSyms := stl.NewSymbols()
		syms := make([]*symbol.Symbol, 0, len(stlSyms)+len(channelSyms))
		syms = append(syms, stlSyms...)
		for i := range channelSyms {
			s := channelSyms[i]
			syms = append(syms, &s)
		}
		return syms
	}
	loader := text.NewLoader(text.LoaderConfig{
		Source: func(_ context.Context, path string) (text.Text, error) {
			src, ok := modules[path]
			if !ok {
				return text.Text{}, errors.Wrapf(symbol.ErrModuleNotFound, "%q", path)
			}
			return text.Text{Raw: src}, nil
		},
		Ambient: ambient,
	})
	return symbol.NewRoot(nil, ambient(), symbol.WithModules(loader))
}

func createNodes(
	factory node.Factory,
	prog arc.Program,
	nodeState *node.ProgramState,
) map[string]node.Node {
	GinkgoHelper()
	nodes := make(map[string]node.Node, len(prog.Nodes))
	for _, irNode := range prog.Nodes {
		nodes[irNode.Key] = MustSucceed(factory.Create(node.Config{
			Node:    irNode,
			Program: prog,
			State:   nodeState.Node(irNode.Key),
		}))
	}
	return nodes
}

// newModuleRuntimeHarness compiles source with the user modules in modules, keyed by
// import path, and runs the program.
func newModuleRuntimeHarness(
	ctx context.Context,
	source string,
	modules map[string]string,
	channelSyms []symbol.Symbol,
	channelDigests ...channels.Digest,
) *runtimeHarness {
	GinkgoHelper()
	prog := compileWithModules(ctx, source, modules, channelSyms)
	return newProgramHarness(ctx, prog, channelDigests...)
}

// newProgramHarness runs prog, with each channel of channelDigests as an output.
func newProgramHarness(
	ctx context.Context,
	prog arc.Program,
	channelDigests ...channels.Digest,
) *runtimeHarness {
	GinkgoHelper()
	return newGroupsHarness(
		ctx,
		prog,
		outputGroups(prog, channelDigests),
		channelDigests...,
	)
}

// outputGroups returns the groups of prog with each channel of channelDigests as an
// output.
func outputGroups(prog arc.Program, channelDigests []channels.Digest) []channels.Group {
	outputs := set.New(lo.Map(channelDigests, func(d channels.Digest, _ int) uint32 {
		return d.Key
	})...)
	return channels.NewGroups(channelDigests, outputs, prog.TimeGroups)
}

// statelessHosts returns the hosts that need neither the runtime nor a program state.
func statelessHosts() node.CompoundFactory {
	return node.CompoundFactory{
		selector.NewHost(),
		constant.NewHost(),
		variable.NewHost(),
		stlop.NewHost(),
		stable.NewHost(),
	}
}

// newGroupsHarness runs prog with the outputs in groups.
func newGroupsHarness(
	ctx context.Context,
	prog arc.Program,
	groups []channels.Group,
	channelDigests ...channels.Digest,
) *runtimeHarness {
	GinkgoHelper()
	nodeState := MustSucceed(node.New(prog.IR))
	channelState := channels.NewProgramState(channelDigests, groups)
	seriesState := series.NewProgramState()
	stringsState := stlstrings.NewProgramState()
	authorityState := &control.ProgramState{}
	wasmRT := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigCompiler())

	timeMod := MustSucceed(time.NewHost(
		ctx,
		wasmRT,
		stringsState,
		channelState,
		discardReport,
	))
	channelMod := MustSucceed(channels.NewHost(ctx, wasmRT, channelState, stringsState))
	statefulMod := MustSucceed(stateful.NewHost(ctx, wasmRT, seriesState, stringsState))
	MustSucceed(series.NewHost(ctx, wasmRT, seriesState, stringsState))
	stringsMod := MustSucceed(stlstrings.NewHost(ctx, wasmRT, stringsState, nil))
	mathMod := MustSucceed(stlmath.NewHost(ctx, wasmRT))
	errorsMod := MustSucceed(stlerrors.NewHost(ctx, wasmRT, nil))

	factory := append(
		statelessHosts(),
		channelMod, statefulMod, timeMod, control.NewHost(authorityState), mathMod,
	)

	h := &runtimeHarness{
		channelState:   channelState,
		authorityState: authorityState,
		nodeState:      nodeState,
		wasmRT:         wasmRT,
		timeMod:        timeMod,
	}

	if len(prog.WASM) > 0 {
		guest := h.instantiate(ctx, prog.WASM, stringsMod, errorsMod)
		factory = append(factory, &wasm.Module{
			Module:        guest,
			Memory:        guest.Memory(),
			Strings:       stringsState,
			Channels:      channelState,
			NodeKeySetter: statefulMod,
			BatchCapacity: wasm.DefaultBatchCapacity,
		})
	}

	nodes := createNodes(factory, prog, nodeState)
	h.scheduler = MustSucceed(scheduler.New(prog.IR, nodes))
	h.closers = append(h.closers, wasmRT.Close)
	return h
}

// instantiate instantiates the guest module and points the hosts at its memory.
func (h *runtimeHarness) instantiate(
	ctx context.Context,
	guestWASM []byte,
	stringsMod *stlstrings.Host,
	errorsMod *stlerrors.Host,
) api.Module {
	GinkgoHelper()
	guest := MustSucceed(h.wasmRT.Instantiate(ctx, guestWASM))
	h.closers = append(h.closers, guest.Close)
	stringsMod.SetMemory(guest.Memory())
	errorsMod.SetMemory(guest.Memory())
	return guest
}

func (h *runtimeHarness) Close(ctx context.Context) {
	GinkgoHelper()
	for _, v := range slices.Backward(h.closers) {
		Expect(v(ctx)).To(Succeed())
	}
}

func (h *runtimeHarness) Tick(ctx context.Context, elapsed telem.TimeSpan) {
	cycle := node.Cycle{
		Now:     h.clock.Now(),
		Elapsed: elapsed,
		Reason:  node.ReasonTimerTick,
	}
	h.cycleNow = cycle.Now
	h.timeMod.SetNow(cycle.Now)
	reserved := h.scheduler.Next(ctx, cycle)
	h.clock.Advance(reserved)
	h.channelState.SetReserved(reserved)
}

func (h *runtimeHarness) Ingest(channelKey uint32, data telem.Series) {
	data.Alignment = h.alignment
	h.alignment += telem.Alignment(data.Len())
	fr := telem.Frame[uint32]{}
	fr = fr.Append(channelKey, data)
	h.channelState.Ingest(fr)
}

// Step ingests data on the channel with key, runs one tick of a millisecond, and clears
// the channel reads.
func (h *runtimeHarness) Step(ctx context.Context, key uint32, data telem.Series) {
	h.Ingest(key, data)
	h.Tick(ctx, telem.Millisecond)
	h.channelState.ClearReads()
}

func (h *runtimeHarness) IngestIndexed(
	indexKey uint32,
	timestamps telem.Series,
	dataKey uint32,
	data telem.Series,
) {
	timestamps.Alignment, timestamps.Clock = h.alignment, indexKey
	data.Alignment, data.Clock = h.alignment, indexKey
	h.alignment += telem.Alignment(data.Len())
	fr := telem.Frame[uint32]{}
	fr = fr.Append(indexKey, timestamps)
	fr = fr.Append(dataKey, data)
	h.channelState.Ingest(fr)
}

func (h *runtimeHarness) Flush() (telem.Frame[uint32], bool) {
	fr, highest, changed := h.channelState.Flush(telem.Frame[uint32]{}, h.cycleNow)
	h.clock.Advance(highest)
	return fr, changed
}

func (h *runtimeHarness) Output(nodeKey string, paramIdx int) telem.Series {
	return *h.nodeState.Node(nodeKey).Output(paramIdx)
}

func (h *runtimeHarness) OutputTime(nodeKey string, paramIdx int) telem.Series {
	return *h.nodeState.Node(nodeKey).OutputTime(paramIdx)
}

// FlushAuthority drains and returns all authority changes buffered by
// set_authority nodes this cycle. Tests assert on the returned slice to
// verify authority semantics that aren't observable via channel writes.
func (h *runtimeHarness) FlushAuthority() []control.AuthorityChange {
	return h.authorityState.Flush()
}

type channelDef struct {
	dt types.Type
	id int
}

// readAll returns every sample of type T that fr holds for the channel with key.
func readAll[T telem.Sample](fr telem.Frame[uint32], key uint32) []T {
	series := fr.Get(key)
	out := make([]T, 0, series.Len())
	for _, s := range series.Series {
		out = append(out, s.Unmarshal[T]()...)
	}
	return out
}

// lastI64 returns the last int64 that fr holds for the channel with key.
func lastI64(fr telem.Frame[uint32], key uint32) int64 {
	GinkgoHelper()
	ch := fr.Get(key)
	Expect(ch.Series).ToNot(BeEmpty(), "channel %d not written", key)
	s := ch.Series[len(ch.Series)-1]
	vals := s.Unmarshal[int64]()
	Expect(vals).ToNot(BeEmpty())
	return vals[len(vals)-1]
}

// channelSymbols builds a flat list of channel symbols from a map of
// (name → typed-id) entries. Used by runtime tests to attach a fixed set
// of channels to a test root's ambient prelude.
func channelSymbols(channels map[string]channelDef) []symbol.Symbol {
	r := make([]symbol.Symbol, 0, len(channels))
	for name, ch := range channels {
		r = append(r, symbol.Symbol{
			Name: name,
			Kind: symbol.KindChannel,
			Type: types.Chan(ch.dt),
			ID:   ch.id,
		})
	}
	return r
}

var _ = Describe("Runtime harness", func() {
	It("Should run a WASM node with no error", func(ctx SpecContext) {
		h := newFlowHarness(ctx, `
		func double() {v f32} f32 {
			return v * 2
		}
		x -> double() -> out`, telem.Float32T, telem.Float32T)
		defer h.Close(ctx)
		var errs []error
		h.scheduler.SetErrorHandler(scheduler.ErrorHandlerFunc(
			func(_ context.Context, _ string, err error) { errs = append(errs, err) },
		))
		h.Ingest(100, telem.NewSeriesV[float32](3))
		h.Tick(ctx, telem.Millisecond)
		Expect(errs).To(BeEmpty())
		out, _ := h.Flush()
		Expect(out.Get(200).Series).To(HaveLen(1))
	})
})

var _ = Describe("Negation of an unsigned type", func() {
	DescribeTable("Should wrap a scalar and a series the same", func(
		ctx SpecContext,
		element string,
		expected float64,
	) {
		h := newFlowHarness(ctx, `
		func scalar() {v f64} f64 {
			return f64(-`+element+`(v))
		}
		func elements() {v f64} f64 {
			data series `+element+` := [`+element+`(v)]
			negated := -data
			return f64(negated[0])
		}
		x -> scalar() -> out
		x -> elements() -> out`, telem.Float64T, telem.Float64T)
		defer h.Close(ctx)
		h.Ingest(100, telem.NewSeriesV(5.0))
		h.Tick(ctx, telem.Millisecond)
		out, _ := h.Flush()
		Expect(out.Get(200).Series[0].Unmarshal[float64]()).
			To(Equal([]float64{expected, expected}))
	},
		Entry("u8", "u8", float64(1<<8-5)),
		Entry("u16", "u16", float64(1<<16-5)),
		Entry("u32", "u32", float64(1<<32-5)),
		Entry("u64", "u64", float64(math.MaxUint64-4)),
	)
})
