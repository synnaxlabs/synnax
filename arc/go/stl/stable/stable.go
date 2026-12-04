// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package stable defines the Arc stable.for node. It emits a value only after the value
// stays the same for a duration.
package stable

import (
	"bytes"

	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/lsp/doc"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/zyn"
)

const (
	bareSymbolName      = "stable_for"
	qualifiedMemberName = "for"
	name                = "stable"
)

var (
	memberDoc = doc.New(
		doc.Paragraph(
			"Debounces a signal: emits a value only after it stays stable for the given duration, suppressing transient fluctuations.",
		),
		doc.Divider(),
		doc.Code("arc", "sensor -> stable.for(duration=5s) -> output"),
	)
	moduleDoc = doc.New(
		doc.Paragraph(
			"Debouncing helpers that emit only after values remain stable for a duration.",
		),
	)
)

func newSymbolType() types.Type {
	return types.Function(types.FunctionProperties{
		Inputs: types.Params{
			{Name: ir.DefaultInputParam, Type: types.Variable("T", nil)},
			{Name: "duration", Type: types.TimeSpan()},
		},
		Outputs: types.Params{
			{Name: ir.DefaultOutputParam, Type: types.Variable("T", nil)},
		},
	})
}

// NewSymbols returns a fresh slice of ambient prelude symbols this package
// contributes: the stable module plus the deprecated `stable_for` bare
// alias whose Deprecated field points at the canonical stable.for member.
func NewSymbols() []*symbol.Symbol {
	member := &symbol.Symbol{
		Name:    qualifiedMemberName,
		Kind:    symbol.KindFunction,
		Exec:    symbol.ExecFlow,
		Type:    newSymbolType(),
		Trigger: symbol.TriggerInput(ir.DefaultInputParam),
		Doc:     memberDoc,
	}
	mod := &symbol.Symbol{Name: name, Kind: symbol.KindModule, Doc: moduleDoc}
	mod.AddChild(member)
	bare := *member
	bare.Parent = nil
	bare.Name = bareSymbolName
	bare.Deprecated = mod.FindChild(qualifiedMemberName)
	return []*symbol.Symbol{mod, &bare}
}

// Host is the runtime host-side support for the stable module: a node
// factory for stable.for. Stable has no WASM host bindings.
type Host struct{}

// NewHost constructs a stable Host.
func NewHost() *Host { return &Host{} }

// ModuleName implements the node module lookup.
func (*Host) ModuleName() string { return name }

// BareNames returns the deprecated bare names that the Host still creates nodes for.
func (*Host) BareNames() []string { return []string{bareSymbolName} }

func (h *Host) Create(cfg node.Config) (node.Node, error) {
	if cfg.Node.Type != bareSymbolName && cfg.Node.Type != qualifiedMemberName {
		return nil, query.ErrNotFound
	}
	var inputs nodeInputs
	if err := inputsSchema.Parse(cfg.Node.Inputs.ValueMap(), &inputs); err != nil {
		return nil, err
	}
	inputIdx, err := cfg.State.ResolveInput(ir.DefaultInputParam)
	if err != nil {
		return nil, err
	}
	return &forNode{
		State:    cfg.State,
		inputIdx: inputIdx,
		duration: inputs.Duration,
	}, nil
}

type nodeInputs struct {
	Duration telem.TimeSpan
}

var inputsSchema = zyn.Object(map[string]zyn.Schema{
	"duration": zyn.Int64().Coerce(),
})

type forNode struct {
	*node.State
	value       []byte
	lastSent    []byte
	inputIdx    int
	duration    telem.TimeSpan
	lastChanged telem.TimeStamp
}

// refreshDuration latches the var-bound live duration at a window start;
// an in-flight window completes under the duration it began with.
func (s *forNode) refreshDuration() {
	i, err := s.ResolveInput("duration")
	if err != nil || !s.RefSourced(i) {
		return
	}
	if v := s.RefInput(i); v.Len() > 0 {
		s.duration = telem.TimeSpan(s.NumericInput[int64]("duration"))
	}
}

func (s *forNode) Reset(node.Context) {
	s.AbsorbInputs()
	s.value = nil
	s.lastSent = nil
	s.lastChanged = 0
}

var _ node.Node = (*forNode)(nil)

// Next walks the batch sample by sample. A sample that holds the value for
// duration since its last change is sent with its own stamp, so one batch can
// carry several confirmations.
func (s *forNode) Next(ctx node.Context) {
	if !s.RefreshInputs() {
		return
	}
	inputData := s.Input(s.inputIdx)
	inputTime := s.InputTime(s.inputIdx)
	var (
		held   []byte
		stamps []telem.TimeStamp
	)
	for i := range int(inputData.Len()) {
		current := inputData.At(i)
		stamp := inputTime.ValueAt[telem.TimeStamp](i)
		if s.value == nil || !bytes.Equal(s.value, current) {
			s.value = bytes.Clone(current)
			s.lastChanged = stamp
			s.refreshDuration()
		}
		if telem.TimeSpan(stamp-s.lastChanged) < s.duration ||
			bytes.Equal(s.lastSent, s.value) {
			continue
		}
		held = append(held, s.value...)
		stamps = append(stamps, stamp)
		s.lastSent = bytes.Clone(s.value)
	}
	if len(stamps) == 0 {
		return
	}
	out := s.Output(0)
	*out = out.Resized(int64(len(stamps)))
	copy(out.Data, held)
	*s.OutputTime(0) = telem.NewSeriesV(stamps...)
	s.Emit(ctx, 0)
}
