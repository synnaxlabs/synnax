// Copyright 2027 Synnax Labs, Inc.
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
	"fmt"
	"runtime"
	"runtime/metrics"
	"strings"
	"testing"
	gotime "time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc"
	guestwasm "github.com/synnaxlabs/arc/compiler/wasm"
	"github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/arc/runtime/scheduler"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/stl/control"
	stlerrors "github.com/synnaxlabs/arc/stl/errors"
	stlmath "github.com/synnaxlabs/arc/stl/math"
	"github.com/synnaxlabs/arc/stl/series"
	"github.com/synnaxlabs/arc/stl/stateful"
	stlstrings "github.com/synnaxlabs/arc/stl/strings"
	"github.com/synnaxlabs/arc/stl/time"
	"github.com/synnaxlabs/arc/stl/wasm"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

const (
	// fuzzLoopBudget is small, so a program with an endless loop ends its cycle fast.
	fuzzLoopBudget = 1000
	// fuzzCycleTimeout is far above the time of a cycle that uses its whole budget.
	fuzzCycleTimeout = 30 * gotime.Second
	// fuzzMaxHeap is far above what the limits of strings and series let it hold.
	fuzzMaxHeap = 2 << 30
	// nodePanicPrefix starts the error of a WASM node that recovered a panic.
	nodePanicPrefix = "WASM trap in node"
)

// fuzzDataTypes are the types that the channels of a fuzzed program can have.
var fuzzDataTypes = []telem.DataType{
	telem.Float32T, telem.Float64T, telem.Int64T, telem.Uint8T, telem.StringT,
	telem.Int32T, telem.BooleanT, telem.TimestampT,
}

// anyChannel resolves each name as a channel. The names that end in the name of a data
// type have that type, and the others have dataType.
type anyChannel struct {
	dataType telem.DataType
	byName   map[string]*symbol.Symbol
	digests  []channels.Digest
}

var _ symbol.Resolver = (*anyChannel)(nil)

func (r *anyChannel) Resolve(_ context.Context, name string) (*symbol.Symbol, error) {
	if s, ok := r.byName[name]; ok {
		return s, nil
	}
	if name == stlstrings.Name {
		// A channel with this name hides the module that f-strings call.
		return nil, query.ErrNotFound
	}
	dt := r.dataType
	for _, t := range fuzzDataTypes {
		if strings.HasSuffix(name, string(t)) {
			dt = t
		}
	}
	key := uint32(len(r.digests) + 1)
	s := &symbol.Symbol{
		Name: name,
		Kind: symbol.KindChannel,
		Type: types.Chan(types.FromTelem(dt)),
		ID:   int(key),
	}
	r.byName[name] = s
	r.digests = append(r.digests, channels.Digest{Key: key, Name: name, DataType: dt})
	return s, nil
}

func (r *anyChannel) ResolveKey(_ context.Context, key uint32) (*symbol.Symbol, error) {
	for _, s := range r.byName {
		if s.ID == int(key) {
			return s, nil
		}
	}
	return nil, query.ErrNotFound
}

func (*anyChannel) Search(context.Context, string) ([]*symbol.Symbol, error) {
	return nil, nil
}

// fuzzHarness runs a program like the Core does.
type fuzzHarness struct {
	*runtimeHarness
	strings *stlstrings.ProgramState
	series  *series.ProgramState
	budget  api.MutableGlobal
	errs    []error
}

// newFuzzHarness returns an error, as the start of a task does, when a node refuses the
// value of an input.
func newFuzzHarness(
	ctx context.Context,
	prog arc.Program,
	digests []channels.Digest,
) (*fuzzHarness, error) {
	GinkgoHelper()
	groups := outputGroups(prog, digests)
	h := &fuzzHarness{
		runtimeHarness: &runtimeHarness{
			channelState:   channels.NewProgramState(digests, groups),
			authorityState: &control.ProgramState{},
			nodeState:      MustSucceed(node.New(prog.IR)),
			wasmRT: wazero.NewRuntimeWithConfig(
				ctx,
				wazero.NewRuntimeConfigCompiler(),
			),
			clock: telem.MonoClock{
				Source: func() telem.TimeStamp { return telem.SecondTS },
			},
		},
		strings: stlstrings.NewProgramState(),
		series:  series.NewProgramState(),
	}
	h.closers = append(h.closers, h.wasmRT.Close)
	for i, g := range groups {
		h.channelState.SetClock(g.Channels[0], uint32(len(digests)+i+1))
	}
	nodes, err := h.createNodes(h.instantiateModules(ctx, prog.WASM), prog)
	if err != nil {
		h.Close(ctx)
		return nil, err
	}
	h.scheduler = MustSucceed(scheduler.New(prog.IR, nodes))
	h.scheduler.SetErrorHandler(scheduler.ErrorHandlerFunc(
		func(_ context.Context, _ string, err error) { h.errs = append(h.errs, err) },
	))
	return h, nil
}

// instantiateModules instantiates the host modules and the guest, and returns the
// factory of their nodes.
func (h *fuzzHarness) instantiateModules(
	ctx context.Context,
	guestWASM []byte,
) node.Factory {
	GinkgoHelper()
	h.timeMod = MustSucceed(time.NewHost(
		ctx, h.wasmRT, h.strings, h.channelState, discardReport,
	))
	channelMod := MustSucceed(
		channels.NewHost(ctx, h.wasmRT, h.channelState, h.series, h.strings),
	)
	statefulMod := MustSucceed(stateful.NewHost(ctx, h.wasmRT, h.series, h.strings))
	MustSucceed(series.NewHost(ctx, h.wasmRT, h.series, h.strings))
	stringsMod := MustSucceed(stlstrings.NewHost(ctx, h.wasmRT, h.strings, nil))
	mathMod := MustSucceed(stlmath.NewHost(ctx, h.wasmRT))
	errorsMod := MustSucceed(stlerrors.NewHost(ctx, h.wasmRT, nil))
	guest := h.instantiate(ctx, guestWASM, stringsMod, errorsMod)
	budget, ok := guest.ExportedGlobal(guestwasm.LoopBudgetExport).(api.MutableGlobal)
	Expect(ok).To(BeTrue())
	h.budget = budget
	return append(
		statelessHosts(),
		channelMod, statefulMod, h.timeMod, control.NewHost(h.authorityState), mathMod,
		&wasm.Module{
			Module:        guest,
			Memory:        guest.Memory(),
			Strings:       h.strings,
			Series:        h.series,
			Channels:      h.channelState,
			NodeKeySetter: statefulMod,
			BatchCapacity: wasm.DefaultBatchCapacity,
		},
	)
}

// createNodes returns the error of the first node that factory does not create.
func (h *fuzzHarness) createNodes(
	factory node.Factory,
	prog arc.Program,
) (map[string]node.Node, error) {
	nodes := make(map[string]node.Node, len(prog.Nodes))
	for _, n := range prog.Nodes {
		created, err := factory.Create(node.Config{
			Node:    n,
			Program: prog,
			State:   h.nodeState.Node(n.Key),
		})
		if err != nil {
			return nil, err
		}
		nodes[n.Key] = created
	}
	return nodes, nil
}

// cycle gives each channel of digests values and runs one cycle.
func (h *fuzzHarness) cycle(
	ctx context.Context,
	digests []channels.Digest,
	values []any,
	elapsed telem.TimeSpan,
) telem.Frame[uint32] {
	var fr telem.Frame[uint32]
	for _, d := range digests {
		if len(values) == 0 {
			break
		}
		s := telem.Series{DataType: d.DataType, Alignment: h.alignment}
		for _, v := range values {
			s.Data = append(s.Data, telem.NewSeriesFromAny(v, d.DataType).Data...)
		}
		fr = fr.Append(d.Key, s)
	}
	h.alignment += telem.Alignment(len(values))
	h.channelState.Ingest(fr)
	h.channelState.JoinSeries()
	h.errs = nil
	h.budget.Set(fuzzLoopBudget)
	h.Tick(ctx, elapsed)
	h.channelState.ClearReads()
	h.FlushAuthority()
	h.series.Clear()
	h.strings.Clear()
	out, _ := h.Flush()
	return out
}

// isRuntimeDefect reports whether err comes from a Go panic that no program may cause.
// A WASM node reports a panic of its own Go code as text, and only a panic for too many
// strings or series is the fault of the program.
func isRuntimeDefect(err error) bool {
	if _, ok := errors.AsType[runtime.Error](err); ok {
		return true
	}
	message := err.Error()
	return strings.HasPrefix(message, nodePanicPrefix) &&
		!strings.HasSuffix(message, stlstrings.ErrLimit.Error()) &&
		!strings.HasSuffix(message, series.ErrLimit.Error())
}

// The WASM node keeps no cause for these panics, so isRuntimeDefect matches their text.
// This spec fails when the text changes.
var _ = DescribeTable("Should tell a runtime defect from a limit that a program passes",
	func(ctx SpecContext, prepare func(*stlstrings.ProgramState), want bool) {
		resolver := &anyChannel{
			dataType: telem.StringT,
			byName:   make(map[string]*symbol.Symbol),
		}
		prog := MustSucceed(arc.CompileText(
			ctx,
			arc.Text{Raw: "func f() {v str} str { return v }\nlabel -> f() -> text"},
			symbol.NewRoot(resolver, stl.NewSymbols()),
		))
		h := MustSucceed(newFuzzHarness(ctx, prog, resolver.digests))
		defer h.Close(ctx)
		prepare(h.strings)
		h.cycle(ctx, resolver.digests, []any{"a"}, telem.Millisecond)
		Expect(h.errs).To(HaveLen(1))
		Expect(h.errs[0]).To(MatchError(HavePrefix(nodePanicPrefix)))
		Expect(isRuntimeDefect(h.errs[0])).To(Equal(want))
	},
	Entry("a Go panic in the node", func(s *stlstrings.ProgramState) {
		*s = stlstrings.ProgramState{}
	}, true),
	Entry("too many strings", func(s *stlstrings.ProgramState) {
		s.Create(strings.Repeat("a", stlstrings.MaxBytes-stlstrings.HandleBytes))
	}, false),
)

func liveHeap() uint64 {
	sample := []metrics.Sample{{Name: "/gc/heap/live:bytes"}}
	metrics.Read(sample)
	return sample[0].Value.Uint64()
}

// runCycle runs cycle i of fuzzCycles. It panics when the cycle does not end in time.
func (h *fuzzHarness) runCycle(
	ctx context.Context,
	i int,
	source string,
	digests []channels.Digest,
) telem.Frame[uint32] {
	timer := gotime.AfterFunc(fuzzCycleTimeout, func() {
		panic(fmt.Sprintf("cycle %d of %q does not end", i, source))
	})
	// The engine recovers a panic, so the timer must not fire after one.
	defer timer.Stop()
	return h.cycle(ctx, digests, fuzzCycles[i].values, fuzzCycles[i].elapsed)
}

// checkCycle fails t when cycle i of source, which wrote out, shows a defect of the
// runtime. It returns false when the program used its loop budget, so it must stop.
func (h *fuzzHarness) checkCycle(
	t *testing.T,
	i int,
	source string,
	out telem.Frame[uint32],
) bool {
	t.Helper()
	for _, err := range h.errs {
		if isRuntimeDefect(err) {
			t.Fatalf("the runtime failed in %q: %v", source, err)
		}
	}
	for key, s := range out.Entries() {
		if err := s.Validate(); err != nil {
			t.Fatalf("channel %d of %q has invalid data: %v", key, source, err)
		}
	}
	if int64(h.budget.Get()) <= 0 {
		if len(h.errs) == 0 {
			t.Fatalf("cycle %d of %q used its budget with no error", i, source)
		}
		return false
	}
	if live := liveHeap(); live > fuzzMaxHeap {
		t.Fatalf("%q holds %d bytes after cycle %d", source, live, i)
	}
	return true
}

var fuzzSources = []string{
	"sensor * 2 -> command",
	"func endless() {v f32} f32 {\n\tn f32 := 0\n\tfor true { n += v }\n\treturn n\n}\n" +
		"sensor -> endless() -> command",
	"func grow() {v f32} i64 {\n\ts str $= \"a\"\n" +
		"\tfor i := range(30) { s = s + s }\n\treturn len(s)\n}\n" +
		"sensor -> grow() -> total_int64",
	"func at() {v f32} f32 {\n\ts series f32 $= [1, 2, 3]\n\ts[1] = v\n" +
		"\treturn s[i64(v)] / s[0]\n}\nsensor -> at() -> command",
	"func split() {v i64} (a i64, b i64) {\n\tif v > 1 { a = 10 % v } " +
		"else { b = 10 / v }\n}\nn_int64 -> split() -> {a: x_int64, b: y_int64}",
	"import time\nimport math\ntime.interval(1s) -> tick_uint8\n" +
		"sensor -> math.avg(duration=2s) -> command\n" +
		"sensor -> stable_for(duration=1s) -> held",
	"func read() {t u8} {\n\tout = sensor + other\n}\nstart_uint8 -> read()",
	"import time\nstart_uint8 != 0 => main()\nsequence main() {\n" +
		"\tn i64 $= 0\n\tstage a {\n\t\t1 -> command\n" +
		"\t\tsensor > 50 => next\n\t}\n\tstage b {\n\t\t0 -> command\n" +
		"\t\tsensor < 5 => a\n\t\ttime.wait(1s) => a\n\t}\n}",
	"label_string + f\"{sensor:.2f}\" -> text_string",
	"sensor > 1 -> select() -> {\n\ttrue: x_uint8,\n\tfalse: y_uint8\n}",
}

// fuzzCycles are the samples that each channel gets in each cycle, and its time.
var fuzzCycles = []struct {
	values  []any
	elapsed telem.TimeSpan
}{
	{elapsed: 0},
	{values: []any{1}, elapsed: telem.Millisecond},
	{values: []any{0, 2, -250.5}, elapsed: 2 * telem.Millisecond},
	{elapsed: telem.Second},
	{values: []any{60}, elapsed: 2 * telem.Second},
	{elapsed: telem.Hour},
}

// FuzzRuntime asserts that a program that compiles runs for some cycles with no panic,
// in bounded time and memory. The samples that it writes must be valid, and a program
// that uses its whole loop budget must report an error.
func FuzzRuntime(f *testing.F) {
	for _, source := range fuzzSources {
		f.Add(source, uint8(0))
	}
	f.Fuzz(func(t *testing.T, source string, dataType uint8) {
		RegisterTestingT(t)
		resolver := &anyChannel{
			dataType: fuzzDataTypes[int(dataType)%len(fuzzDataTypes)],
			byName:   make(map[string]*symbol.Symbol),
		}
		prog, err := arc.CompileText(
			t.Context(),
			arc.Text{Raw: source},
			symbol.NewRoot(resolver, stl.NewSymbols()),
		)
		if err != nil || len(prog.Root.Strata)+len(prog.Root.Steps) == 0 {
			return
		}
		h, err := newFuzzHarness(t.Context(), prog, resolver.digests)
		if err != nil {
			return
		}
		defer h.Close(context.Background())
		for i := range fuzzCycles {
			out := h.runCycle(t.Context(), i, source, resolver.digests)
			if !h.checkCycle(t, i, source, out) {
				return
			}
		}
	})
}
