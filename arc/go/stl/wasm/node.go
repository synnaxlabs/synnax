// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package wasm

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/runtime/node"
	stlchannels "github.com/synnaxlabs/arc/stl/channels"
	stlseries "github.com/synnaxlabs/arc/stl/series"
	stlstrings "github.com/synnaxlabs/arc/stl/strings"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/fault"
	"github.com/synnaxlabs/x/telem"
	"github.com/tetratelabs/wazero/api"
	"go.uber.org/zap"
)

var _ node.Node = (*nodeImpl)(nil)

// NodeKeySetter is implemented by modules that need to know which node is
// currently executing (e.g., stateful variable scoping). The runtime calls
// SetNodeKey before each WASM invocation. It is supplied via
// Module.NodeKeySetter.
type NodeKeySetter interface {
	SetNodeKey(key string)
	ClearNode(key string)
}

type result struct {
	Value   uint64
	Changed bool
}

type nodeImpl struct {
	*node.State
	ir            ir.Node
	fn            api.Function
	mem           api.Memory
	fnOutputs     types.Params
	memOffsets    []uint32
	outputValues  []result
	memBase       uint32
	params        []uint64
	stack         []uint64
	offsets       []int
	selIdx        int
	nodeKeySetter NodeKeySetter
	// handleInputs marks the inputs that the guest takes as a handle to a str or a
	// series.
	handleInputs []bool
	// elements holds the data type of the elements of each series input, and an empty
	// data type for each other input.
	elements []telem.DataType
	// samples views each sample of each streamed handle input in this cycle, and the
	// one sample of each variable reference to a series. A view past the length is nil,
	// so it holds no earlier input.
	samples    [][][]byte
	chanInputs []bool
	varInputs  []bool
	// handleOutputs marks the outputs that the guest gives as a handle to a str or a
	// series.
	handleOutputs []bool
	seriesOutputs []bool
	// packed holds the samples of each handle output in this cycle, in the layout of
	// a variable-length series. It swaps with the data of the output at the end.
	packed   [][]byte
	strings  *stlstrings.ProgramState
	series   *stlseries.ProgramState
	channels *stlchannels.ProgramState
	// batch is nil when the node's signature does not admit vectorization.
	batch        *batchCall
	inputsJoined bool
	// once is true when the function runs once for each batch of its inputs, and gets
	// the last sample of each. See compiler.OnceSuffix.
	once       bool
	faultGuard fault.Guard
}

// trapCause returns the error that wazero wrapped in its stack trace, or err if none.
func trapCause(err error) error {
	var wrapper interface{ Unwrap() error }
	if errors.As(err, &wrapper) {
		return wrapper.Unwrap()
	}
	return err
}

func (n *nodeImpl) call(ctx context.Context) ([]result, error) {
	for i := range n.outputValues {
		n.outputValues[i].Changed = false
	}
	copy(n.stack, n.params)
	n.channels.StartRun()
	if err := n.fn.CallWithStack(ctx, n.stack); err != nil {
		n.faultGuard.Check(err)
		return nil, trapCause(err)
	}
	if n.memBase == 0 {
		if len(n.outputValues) > 0 {
			n.outputValues[0] = result{Value: n.stack[0], Changed: true}
		}
		return n.outputValues, nil
	}
	dirtyFlags := lo.Must(n.mem.ReadUint64Le(n.memBase))
	for i := range n.fnOutputs {
		if (dirtyFlags & (1 << i)) != 0 {
			n.outputValues[i] = result{
				Value:   lo.Must(n.mem.ReadUint64Le(n.memOffsets[i])),
				Changed: true,
			}
		}
	}
	return n.outputValues, nil
}

// dataFresh reports whether any input other than $sel has unconsumed data.
func (n *nodeImpl) dataFresh() bool {
	for i := range n.ir.Inputs {
		if i == n.selIdx || n.ir.Inputs[i].Value != nil || n.chanInputs[i] ||
			n.varInputs[i] {
			continue
		}
		if n.InputFresh(i) {
			return true
		}
	}
	return false
}

func (n *nodeImpl) Next(ctx node.Context) {
	defer func() {
		if r := recover(); r != nil {
			n.faultGuard.Check(r)
			ctx.ReportError(errors.Newf("WASM trap in node %s: %v", n.ir.Key, r))
		}
	}()
	defer func() {
		if err := n.channels.TakeWriteError(); err != nil {
			ctx.ReportError(err)
		}
	}()

	// A $sel-only change re-points without emitting; the value fires on the next input.
	if n.selIdx >= 0 && !n.dataFresh() {
		n.RefreshInputs()
		return
	}

	if !n.RefreshInputs() || !n.readRefInputs() {
		return
	}
	n.readHandleInputs()

	maxLength, stampInputIdx := n.longestInput()
	if maxLength <= 0 {
		return
	}
	if n.once {
		maxLength, stampInputIdx = 1, n.latestInput()
	}
	for j := range n.offsets {
		n.offsets[j] = 0
	}
	n.resizeOutputs(maxLength)
	n.copyInputBounds(stampInputIdx)
	// Dispatcher drivers alternate; no input's time is honest, so stamp the clock.
	stamps := sampleStamps{clock: stampInputIdx < 0 || n.selIdx >= 0}
	if stampInputIdx >= 0 {
		stamps.input = n.InputTime(stampInputIdx)
		if n.once {
			stamps.offset = stamps.input.Len() - 1
		}
	}
	if stamps.clock {
		stamps.clockStart = ctx.ReserveStamps(int(maxLength))
	}
	if n.nodeKeySetter != nil {
		n.nodeKeySetter.SetNodeKey(n.ir.Key)
	}
	n.channels.SetReserveStamps(ctx.ReserveStamps)
	n.channels.SetNode(n.ir.Key)
	batched := n.batch != nil && maxLength > 1 && n.runBatch(ctx, maxLength, stamps)
	trapped := !batched && n.runSamples(ctx, maxLength, stamps)
	n.emitOutputs(ctx)
	if !batched && !trapped {
		ctx.MarkDone()
	}
}

// readRefInputs re-reads the latest value of each channel and variable reference
// input, reporting false when one has no data yet. A KindChan param holds the key of
// the channel the body targets, and the key is edge-fed and can rebind at runtime.
func (n *nodeImpl) readRefInputs() bool {
	for i := range n.ir.Inputs {
		if !n.chanInputs[i] || n.ir.Inputs[i].Value != nil {
			continue
		}
		t := n.RefInput(i)
		if t.Len() == 0 {
			return false
		}
		n.params[i] = uint64(t.ValueAt[uint32](-1))
	}
	for i := range n.ir.Inputs {
		if !n.varInputs[i] {
			continue
		}
		t := n.RefInput(i)
		if t.Len() == 0 {
			return false
		}
		switch {
		case n.elements[i] != "":
			// Each sample gets its own handle, so a write to the series does not reach
			// the next sample.
			n.samples[i] = append(n.samples[i][:0], t.At(-1))
		case n.handleInputs[i]:
			n.params[i] = n.inputHandle(i, t.At(-1))
		default:
			n.params[i] = valueAt(t, int(t.Len()-1))
		}
	}
	return true
}

func (n *nodeImpl) streamed(i int) bool {
	return n.ir.Inputs[i].Value == nil && !n.chanInputs[i] && !n.varInputs[i]
}

// inputHandle returns a new handle to the value of handle input i that sample holds. A
// series shares the memory of sample until the guest writes to it, so the write does
// not reach another reader of the edge.
func (n *nodeImpl) inputHandle(i int, sample []byte) uint64 {
	if element := n.elements[i]; element != "" {
		return uint64(n.series.StoreView(telem.Series{DataType: element, Data: sample}))
	}
	return uint64(n.strings.Create(string(sample)))
}

// readHandleInputs views the samples of each streamed handle input once per cycle. A
// variable-length series finds a sample by a scan from its start, so the node must not
// index it per sample.
func (n *nodeImpl) readHandleInputs() {
	for i := range n.ir.Inputs {
		if !n.handleInputs[i] || !n.streamed(i) {
			continue
		}
		views := n.samples[i]
		samples := views[:0]
		for data := n.Input(i).Data; ; {
			sample, size := telem.UnmarshalVariableSample(data)
			if size == 0 {
				break
			}
			samples = append(samples, sample)
			data = data[size:]
		}
		if len(samples) < len(views) {
			clear(views[len(samples):])
		}
		n.samples[i] = samples
	}
}

func (n *nodeImpl) inputLen(i int) int64 {
	if n.handleInputs[i] {
		return int64(len(n.samples[i]))
	}
	return n.Input(i).Len()
}

// longestInput returns the number of samples to compute and the index of the streamed
// input that sets it, or -1 when no input is streamed.
func (n *nodeImpl) longestInput() (int64, int) {
	maxLength := int64(0)
	longestInputIdx := -1
	for i := range n.ir.Inputs {
		if !n.streamed(i) {
			continue
		}
		dataLen := n.inputLen(i)
		// A fresh input wins a tie, so stamps come from new data.
		if dataLen > maxLength ||
			(dataLen == maxLength && !n.InputStale(i) && n.InputStale(longestInputIdx)) {
			maxLength = dataLen
			longestInputIdx = i
		}
	}
	// With no edge-fed inputs, the node executes once over its literal inputs.
	if longestInputIdx == -1 {
		maxLength = 1
	}
	return maxLength, longestInputIdx
}

// latestInput returns the index of the streamed input whose last sample has the latest
// timestamp, or -1 when no input is streamed. A fresh input wins a tie.
func (n *nodeImpl) latestInput() int {
	latest := telem.TimeStampMin
	idx := -1
	for i := range n.ir.Inputs {
		if !n.streamed(i) {
			continue
		}
		stamp := n.InputTime(i).ValueAt[telem.TimeStamp](-1)
		if idx == -1 || stamp > latest ||
			(stamp == latest && !n.InputStale(i) && n.InputStale(idx)) {
			latest, idx = stamp, i
		}
	}
	return idx
}

// resizeOutputs pre-sizes numeric outputs so setValueAt can do fixed-stride writes per
// sample. A handle output has a variable length, so its samples go to an empty buffer.
func (n *nodeImpl) resizeOutputs(maxLength int64) {
	for i := range n.ir.Outputs {
		if n.handleOutputs[i] {
			n.packed[i] = n.packed[i][:0]
		} else {
			out := n.Output(i)
			*out = out.Resized(maxLength)
		}
		outTime := n.OutputTime(i)
		*outTime = outTime.Resized(maxLength)
	}
}

// copyInputBounds copies alignment and time range from the inputs to the outputs. When
// the inputs are joined, the outputs take the bounds of the input at stamps. Otherwise
// the output alignment is the sum of the input alignments. It rises while every input
// rises, and a change of domain in one input can step it down.
func (n *nodeImpl) copyInputBounds(stamps int) {
	if n.inputsJoined && stamps >= 0 {
		input := n.Input(stamps)
		n.setOutputBounds(input.Alignment, input.TimeRange)
		return
	}
	var alignmentSum telem.Alignment
	var timeRange telem.TimeRange
	for i := range n.ir.Inputs {
		if !n.streamed(i) {
			continue
		}
		input := n.Input(i)
		alignmentSum += input.Alignment
		if timeRange.Start.IsZero() || input.TimeRange.Start < timeRange.Start {
			timeRange.Start = input.TimeRange.Start
		}
		if input.TimeRange.End > timeRange.End {
			timeRange.End = input.TimeRange.End
		}
	}
	n.setOutputBounds(alignmentSum, timeRange)
}

func (n *nodeImpl) setOutputBounds(
	alignment telem.Alignment,
	timeRange telem.TimeRange,
) {
	for i := range n.ir.Outputs {
		n.Output(i).Alignment = alignment
		n.Output(i).TimeRange = timeRange
		n.OutputTime(i).Alignment = alignment
		n.OutputTime(i).TimeRange = timeRange
	}
}

// sampleStamps picks the timestamp of each output sample: the longest input's, or a
// run reserved from the clock.
type sampleStamps struct {
	input telem.Series
	// offset is the index in input of the stamp of the first output sample.
	offset     int64
	clockStart telem.TimeStamp
	clock      bool
}

func (s sampleStamps) at(i int64) uint64 {
	if s.clock {
		return uint64(s.clockStart) + uint64(i)
	}
	return valueAt(s.input, int(s.offset+i))
}

// runSamples calls the guest once per sample, reporting whether a trap ended the cycle.
// It frees the transient strings and series of each sample after it reads the results,
// so their limits apply to one sample. At each sample, the string outputs so far may
// pass the string input samples that its calls loaded so far by at most
// stlstrings.MaxBytes, or the cycle fails with stlstrings.ErrLimit. The series outputs
// have the same rule with stlseries.MaxBytes and stlseries.ErrLimit.
func (n *nodeImpl) runSamples(
	ctx node.Context,
	maxLength int64,
	stamps sampleStamps,
) bool {
	var loaded, appended handleBytes
	for i := range maxLength {
		strs, series := n.strings.Mark(), n.series.Mark()
		n.loadSampleParams(i, &loaded)
		res, err := n.call(ctx.Context)
		if err == nil {
			n.appendResults(res, i, maxLength, stamps.at(i), &appended)
			switch {
			case appended.strings-loaded.strings > stlstrings.MaxBytes:
				err = stlstrings.ErrLimit
			case appended.series-loaded.series > stlseries.MaxBytes:
				err = stlseries.ErrLimit
			}
		}
		if err != nil {
			// A trap ends the cycle. Emitting the samples that already succeeded
			// would make the output depend on where in the series the trap landed.
			ctx.ReportError(errors.Wrapf(
				err,
				"WASM execution failed in node %s at sample %d/%d",
				n.ir.Key,
				i,
				maxLength,
			))
			for j := range n.offsets {
				n.offsets[j] = 0
			}
			return true
		}
		n.strings.Release(strs)
		n.series.Release(series)
	}
	return false
}

// handleBytes counts the bytes of the samples of handle inputs or outputs.
type handleBytes struct{ strings, series int }

func (b *handleBytes) add(series bool, bytes int) {
	if series {
		b.series += bytes
	} else {
		b.strings += bytes
	}
}

// loadSampleParams loads the params of sample i and adds the bytes of its handle inputs
// to loaded.
func (n *nodeImpl) loadSampleParams(i int64, loaded *handleBytes) {
	for j := range n.ir.Inputs {
		if !n.streamed(j) {
			if n.varInputs[j] && n.elements[j] != "" {
				sample := n.samples[j][0]
				loaded.add(true, len(sample))
				n.params[j] = n.inputHandle(j, sample)
			}
			continue
		}
		idx := int(i % n.inputLen(j))
		if n.once {
			idx = int(n.inputLen(j)) - 1
		}
		if n.handleInputs[j] {
			sample := n.samples[j][idx]
			loaded.add(n.elements[j] != "", len(sample))
			n.params[j] = n.inputHandle(j, sample)
		} else {
			n.params[j] = valueAt(n.Input(j), idx)
		}
	}
}

// appendResults appends the changed results of sample i and adds the bytes of its
// handle outputs to appended.
func (n *nodeImpl) appendResults(
	res []result,
	i, maxLength int64,
	ts uint64,
	appended *handleBytes,
) {
	for j, value := range res {
		if !value.Changed {
			continue
		}
		if n.handleOutputs[j] {
			size, ok := n.packResult(j, uint32(value.Value))
			if !ok {
				// An unregistered handle is an Arc compiler/runtime
				// defect, not anything a .arc program can provoke.
				zap.S().DPanicf(
					"node %s output %d returned unregistered handle %d at sample %d/%d",
					n.ir.Key,
					j,
					value.Value,
					i,
					maxLength,
				)
				continue
			}
			appended.add(n.seriesOutputs[j], size)
		} else {
			setValueAt(*n.Output(j), n.offsets[j], value.Value)
		}
		setValueAt(*n.OutputTime(j), n.offsets[j], ts)
		n.offsets[j]++
	}
}

// packResult appends a copy of the value of handle to the samples of handle output i.
// It returns the bytes of the value, and false when no value has the handle.
func (n *nodeImpl) packResult(i int, handle uint32) (int, bool) {
	if n.seriesOutputs[i] {
		s, ok := n.series.Get(handle)
		if !ok {
			return 0, false
		}
		n.packed[i] = telem.ByteOrder.AppendUint32(n.packed[i], uint32(len(s.Data)))
		n.packed[i] = append(n.packed[i], s.Data...)
		return len(s.Data), true
	}
	s, ok := n.strings.Get(handle)
	if !ok {
		return 0, false
	}
	n.packed[i] = telem.ByteOrder.AppendUint32(n.packed[i], uint32(len(s)))
	n.packed[i] = append(n.packed[i], s...)
	return len(s), true
}

func (n *nodeImpl) emitOutputs(ctx node.Context) {
	for j := range n.ir.Outputs {
		out := n.Output(j)
		switch {
		case !n.handleOutputs[j]:
			*out = out.Resized(int64(n.offsets[j]))
		case n.offsets[j] > 0:
			out.Data, n.packed[j] = n.packed[j], out.Data
		default:
			// A reader can still hold the last data, so the next run must not reuse it.
			out.Data = nil
		}
		outTime := n.OutputTime(j)
		*outTime = outTime.Resized(int64(n.offsets[j]))
		if n.offsets[j] > 0 {
			n.Emit(ctx, j)
		}
	}
}

func (n *nodeImpl) Reset(ctx node.Context) {
	n.State.Reset(ctx)
	if n.nodeKeySetter != nil {
		n.nodeKeySetter.ClearNode(n.ir.Key)
	}
}

// Deactivate implements node.Deactivator.
func (n *nodeImpl) Deactivate() { n.channels.ClearNode(n.ir.Key) }

func setValueAt(s telem.Series, i int, v uint64) {
	density := s.DataType.Density()
	offset := i * int(density)
	switch density {
	case telem.Bit8:
		s.Data[offset] = byte(v)
	case telem.Bit16:
		telem.ByteOrder.PutUint16(s.Data[offset:offset+2], uint16(v))
	case telem.Bit32:
		telem.ByteOrder.PutUint32(s.Data[offset:offset+4], uint32(v))
	case telem.Bit64:
		telem.ByteOrder.PutUint64(s.Data[offset:offset+8], v)
	case telem.UnknownDensity, telem.Bit128:
		fallthrough
	default:
		panic("unsupported data density for WASM conversion")
	}
}

// valueAt marshals one sample for the guest call stack. Narrow signed integers
// sign-extend: the guest operates on them as signed i32.
func valueAt(s telem.Series, i int) uint64 {
	data := s.At(i)
	density := s.DataType.Density()
	switch density {
	case telem.Bit8:
		if s.DataType == telem.Int8T {
			return uint64(int8(data[0]))
		}
		return uint64(data[0])
	case telem.Bit16:
		if s.DataType == telem.Int16T {
			return uint64(int16(telem.ByteOrder.Uint16(data)))
		}
		return uint64(telem.ByteOrder.Uint16(data))
	case telem.Bit32:
		return uint64(telem.ByteOrder.Uint32(data))
	case telem.Bit64:
		return telem.ByteOrder.Uint64(data)
	case telem.UnknownDensity, telem.Bit128:
		fallthrough
	default:
		panic("unsupported data density for WASM conversion")
	}
}
