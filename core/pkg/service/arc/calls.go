// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc

import (
	"context"

	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/stl/op"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	taskversions "github.com/synnaxlabs/synnax/pkg/service/arc/task/versions"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/task"
)

// NewStoredSymbols returns the symbols that an Arc which a release before v0.63 stored
// reads with no import (stl.NewStoredSymbols).
func NewStoredSymbols() []*symbol.Symbol { return ambientSymbols(stl.NewStoredSymbols()) }

// ConvertCalls writes each call in the text of a, which a release before v0.63 stored,
// of a function that only the compiler can call now as equal text
// (text.ReplaceStoredCalls), with the channels and modules of tx that a sees. It does
// not change a graph, or a text that does not parse. changed reports whether it changed
// a. compared reports whether the program of a compares samples with such a function,
// in
// its text or in a module that it imports. The Driver could not start one before v0.63.
func (s *Service) ConvertCalls(
	ctx context.Context,
	tx gorp.Tx,
	a *Arc,
) (changed, compared bool, err error) {
	b := a.Base()
	src, ok := b.Source.Variant.(TextSource)
	if !ok {
		return false, false, nil
	}
	if automation, ok := a.Variant.(AutomationArc); ok {
		root, r := s.storedRoot(tx, b)
		program, err := s.compileWith(ctx, root, automation)
		if r.err != nil {
			return false, false, r.err
		}
		compared = err == nil && compares(program.IR)
	}
	stored := src.Text.Materialize()
	parsed, diag := text.Parse(stored)
	if diag != nil && !diag.Ok() {
		return false, compared, nil
	}
	root, r := s.storedRoot(tx, b)
	raw, declared := text.ReplaceStoredCalls(
		ctx, parsed, root, a.Type() == TypeModule, parser.Config{},
	)
	if r.err != nil {
		return false, false, r.err
	}
	// A program that does not compile yet can still start once its channels exist.
	compared = compared || declared
	if raw == stored.Raw {
		return false, compared, nil
	}
	b.Source = Source{Variant: TextSource{Text: text.Text{Doc: text.Create(raw)}}}
	a.SetBase(b)
	return true, compared, nil
}

// compares reports whether a node of program compares samples with a function that the
// program does not declare.
func compares(program ir.IR) bool {
	for _, n := range program.Nodes {
		if !op.IsComparison(n.Type) {
			continue
		}
		if _, declared := program.Functions.Find(n.Type); !declared {
			return true
		}
	}
	return false
}

// storedRoot returns a root for the source of b, which a release before v0.63 stored,
// and the resolver that keeps the first failed read of tx.
func (s *Service) storedRoot(tx gorp.Tx, b Base) (*symbol.Symbol, *pathResolver) {
	r := &pathResolver{
		Resolver: resolver.New(s.cfg.Channel, tx, b.Project),
		channels: s.cfg.Channel,
		snap:     tx,
	}
	return s.newRoot(
		r, r, s.moduleSource(tx, b.Project), nil, NewStoredSymbols, true,
	), r
}

// DisableAutoStart makes each task that runs the Arc with key on a Driver, not on a
// Core, wait for a person to start it. It reports whether the Arc has such a task.
func (s *Service) DisableAutoStart(
	ctx context.Context,
	tx gorp.Tx,
	key Key,
	racks *rack.Service,
) (found bool, err error) {
	var tasks []task.Task
	if err = s.cfg.Task.NewRetrieve().
		Where(s.cfg.MatchTasks(key)).
		Entries(&tasks).
		Exec(ctx, tx); err != nil {
		return false, err
	}
	w := s.cfg.Task.NewWriter(tx)
	for _, t := range tasks {
		if t.Rack == nil {
			continue
		}
		core, err := racks.IsCore(ctx, tx, *t.Rack)
		if err != nil {
			return false, err
		}
		if core {
			continue
		}
		found = true
		var cfg taskversions.Config
		if err = t.Config.Unmarshal(&cfg); err != nil {
			return false, err
		}
		if !cfg.AutoStart {
			continue
		}
		if _, err = w.Apply(ctx, t.Key, task.NewSetAction(task.SetPayload{
			Path:  []string{"config", "auto_start"},
			Value: false,
		})); err != nil {
			return false, err
		}
	}
	return found, nil
}
