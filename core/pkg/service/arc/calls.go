// Copyright 2027 Synnax Labs, Inc.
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
	"fmt"
	"strings"

	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/stl/op"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	taskversions "github.com/synnaxlabs/synnax/pkg/service/arc/task/versions"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/task"
)

// NewStoredSymbols returns the symbols that an Arc which a release before v0.63 stored
// reads with no import (stl.NewStoredSymbols).
func NewStoredSymbols() []*symbol.Symbol { return ambientSymbols(stl.NewStoredSymbols()) }

// Calls is what ConvertCalls found in an Arc.
type Calls struct {
	// Changed is true when the Arc has new text.
	Changed bool
	// Compares is true when the program compares samples with a function that only the
	// compiler can call now, in its text or in a module that it imports. The Driver
	// could not start one before v0.63.
	Compares bool
	// Newest and Counts hold the channels whose read or write has no equal text, so
	// that the Arc now does something else (text.StoredCalls).
	Newest, Counts []string
	// Kept holds the name of each function that the text still calls because its values
	// have no type, and Unsplit each channel whose write stays because the flow cannot
	// split there (text.StoredCalls). An Arc with either does not compile.
	Kept, Unsplit []string
}

// Broken reports whether the text still has a call, so that the Arc does not compile.
func (c Calls) Broken() bool { return len(c.Kept) > 0 || len(c.Unsplit) > 0 }

// Warning returns the message and the description of a warning about what a person must
// know after the conversion. Both are empty when the Arc does the same as before.
func (c Calls) Warning() (message, description string) {
	description = c.description()
	if description != "" {
		message = "Check this Arc"
	}
	if !c.Broken() {
		return message, description
	}
	return "Change this Arc by hand", strings.TrimSpace(c.kept() + " " + description)
}

// kept returns why the text still has calls, and what to write in place of them.
func (c Calls) kept() string {
	parts := []string{"The Arc does not compile, so it does not start."}
	if len(c.Kept) > 0 {
		parts = append(parts, fmt.Sprintf(
			"Its text calls %s, which Arc no longer has, and the Core found no type for "+
				"the values, so it kept the text. Make sure that each channel in the text "+
				"exists. In place of `on` or `write`, use the name of the channel. In "+
				"place of a comparison, declare a function that compares its input, and "+
				"call it. An operator in a flow gives only one value for each batch, not "+
				"one for each sample.",
			codeList(c.Kept),
		))
	}
	if len(c.Unsplit) > 0 {
		parts = append(parts, fmt.Sprintf(
			"Its text calls `write` for %s in a place where the Core cannot split the "+
				"flow, and Arc no longer has `write`. Write two flows: one that ends "+
				"with the name of the channel, and one that goes on to the next node "+
				"through a function that returns 1.",
			codeList(c.Unsplit),
		))
	}
	return strings.Join(parts, " ")
}

// description returns what the Arc does in another way since the conversion. It is
// empty when the Arc does the same as before.
func (c Calls) description() string {
	if len(c.Newest) == 0 && len(c.Counts) == 0 {
		return ""
	}
	parts := []string{
		"Arc no longer has a function that this Arc called, so the Core changed its " +
			"text to the closest form.",
	}
	if len(c.Newest) > 0 {
		names := codeList(c.Newest)
		parts = append(parts, fmt.Sprintf(
			"Where another node starts a read of %s, the next node now gets only the "+
				"newest value of %s, with the time of the read, not the whole last batch "+
				"with its times.", names, names,
		))
	}
	if len(c.Counts) > 0 {
		names := codeList(c.Counts)
		parts = append(parts, fmt.Sprintf(
			"The node after a write to %s now gets one 1 for each sample, not one for "+
				"each batch. The samples in %s stay the same.", names, names,
		))
	}
	return strings.Join(parts, " ")
}

// codeList returns names as code, for a sentence.
func codeList(names []string) string {
	return "`" + strings.Join(names, "` and `") + "`"
}

// ConvertCalls writes each call in the text of a, which a release before v0.63 stored,
// of a function that only the compiler can call now as equal text
// (text.ReplaceStoredCalls), with the channels and modules of tx that a sees. It is for
// a migration that runs before FillHandles, so it reads modules as StoredModules does.
// It does not change a graph, or a text that does not parse.
func (s *Service) ConvertCalls(
	ctx context.Context,
	tx gorp.Tx,
	a *Arc,
) (calls Calls, err error) {
	return s.convertCalls(ctx, tx, a, func(channels unitChannels) moduleReader {
		return s.storedModuleSource(tx, channels)
	})
}

// moduleReader reads the module at an import path.
type moduleReader = func(context.Context, string) (text.Module, error)

// convertCalls is ConvertCalls with the modules that modules reads.
func (s *Service) convertCalls(
	ctx context.Context,
	tx gorp.Tx,
	a *Arc,
	modules func(unitChannels) moduleReader,
) (calls Calls, err error) {
	b := a.Base()
	src, ok := b.Source.Variant.(TextSource)
	if !ok {
		return Calls{}, nil
	}
	// A file gives a text with no document.
	src = withDocument(src)
	b.Source.Variant = src
	if automation, ok := a.Variant.(AutomationArc); ok {
		automation.Base = b
		root, r := s.storedRoot(tx, b, modules)
		program, err := s.compileWith(ctx, root, automation)
		if *r.err != nil {
			return Calls{}, *r.err
		}
		calls.Compares = err == nil && compares(program.IR)
	}
	stored := src.Text.Materialize()
	parsed, diag := text.Parse(stored)
	if diag != nil && !diag.Ok() {
		return calls, nil
	}
	root, r := s.storedRoot(tx, b, modules)
	res := text.ReplaceStoredCalls(
		ctx, parsed, root, a.Type() == TypeModule, parser.Config{},
	)
	if *r.err != nil {
		return Calls{}, *r.err
	}
	// A program that does not compile yet can still start once its channels exist.
	calls.Compares = calls.Compares || res.Compares
	calls.Newest, calls.Counts = res.Newest, res.Counts
	calls.Kept, calls.Unsplit = res.Kept, res.Unsplit
	if res.Raw == stored.Raw {
		return calls, nil
	}
	b.Source = Source{Variant: TextSource{Text: text.Text{Doc: text.Create(res.Raw)}}}
	a.SetBase(b)
	calls.Changed = true
	return calls, nil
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
// with the modules that modules reads, and the resolver that keeps the first failed
// read of tx.
func (s *Service) storedRoot(
	tx gorp.Tx,
	b Base,
	modules func(unitChannels) moduleReader,
) (*symbol.Symbol, *pathResolver) {
	r := s.newPathResolver(tx, b.Project, b.Units)
	channels := func(units []channel.UnitUse) symbol.Resolver {
		m := *r
		m.Resolver = resolver.New(s.cfg.Channel, tx, b.Project, units...)
		return &m
	}
	return s.newRoot(r, modules(channels), nil, NewStoredSymbols, true), r
}

// DisableAutoStart makes each task that runs the Arc with key on a Driver, not on a
// Core, wait for a person to start it. It reports whether it changed a task.
func (s *Service) DisableAutoStart(
	ctx context.Context,
	tx gorp.Tx,
	key Key,
	racks *rack.Service,
) (changed bool, err error) {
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
		changed = true
	}
	return changed, nil
}
