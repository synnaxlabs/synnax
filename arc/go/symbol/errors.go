// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package symbol

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
)

// ErrImportFailed is returned for a member of an import that did not resolve. The
// import already reports why.
var ErrImportFailed = errors.Wrap(diagnostics.ErrReported, "import failed")

// notExportedError is returned when a user module holds the member but does not
// export it.
type notExportedError struct {
	// Name is the member that the module does not export.
	Name string
	// Module is the import path of the module that holds the member.
	Module string
}

// Error implements the error interface.
func (e *notExportedError) Error() string {
	return fmt.Sprintf("not exported: '%s' in module %q", e.Name, e.Module)
}

// noFieldError is returned for a name that is no field of its struct variable.
type noFieldError struct {
	// Struct is the name of the struct.
	Struct string
	// Field is the name that the struct does not have.
	Field string
}

// Error implements the error interface.
func (e *noFieldError) Error() string {
	return fmt.Sprintf("struct '%s' has no field '%s'", e.Struct, e.Field)
}

// pathClashError is returned for a dotted name that is both the path of a channel and
// a member of an imported module or of the body that a variable names.
type pathClashError struct {
	// Path is the dotted name.
	Path string
	// Module is the name of the module that holds the member.
	Module string
	// Variable is the name of the variable whose body holds the member.
	Variable string
	// Parameter is the name of the parameter whose argument holds the member.
	Parameter string
}

// Error implements the error interface.
func (e *pathClashError) Error() string {
	if e.Parameter != "" {
		return fmt.Sprintf("%s (parameter %s)", e.Path, e.Parameter)
	}
	if e.Variable != "" {
		return fmt.Sprintf("%s (variable %s)", e.Path, e.Variable)
	}
	return fmt.Sprintf("%s (module %s)", e.Path, e.Module)
}

// GetHint implements the hint interface of diagnostics.
func (e *pathClashError) GetHint() string {
	if e.Parameter != "" {
		return parser.QuoteHint(e.Path) + ", or rename the parameter"
	}
	if e.Variable != "" {
		return parser.QuoteHint(e.Path) + ", or rename the variable"
	}
	return parser.QuoteHint(e.Path) + ", or import the module with `as`"
}

// UndefinedSymbolError is returned when a symbol cannot be resolved. It lazily
// computes "did you mean" suggestions only when GetHint() is called, avoiding
// expensive search operations on the common path where the error is discarded
// (e.g., during Add conflict checking).
type UndefinedSymbolError struct {
	ctx   context.Context
	Name  string
	scope *Symbol
	// channel is true when only a channel could have matched Name.
	channel bool
	// keyword is true for a dotted name with a keyword segment, which is the path of a
	// channel only in quotes.
	keyword bool
	// dashed returns Name with the text after it in the source that a channel handle
	// with a dash would hold, or "" (parser.Name.Dashed). It is nil with no source.
	dashed func() string
}

// Error implements the error interface.
func (e *UndefinedSymbolError) Error() string {
	if e.channel {
		return "channel " + e.Name + " does not exist"
	}
	return "undefined symbol: " + e.Name
}

func isUndefined(err error) bool {
	_, undefined := errors.AsType[*UndefinedSymbolError](err)
	return undefined || errors.Is(err, query.ErrNotFound)
}

// GetHint implements the hint interface of diagnostics. For the start of a channel path
// with a dash, it quotes the path. For a bare name that channels in folders have, it
// lists the text that names each. Otherwise it suggests similar names in scope ("did
// you mean ...?"), or the import that a module name needs. When the root hides channel
// names, the hint names no channel, path, or folder that the text does not write: it
// says that channels in folders have a bare name, or that only channels have similar
// paths, which the editor shows.
func (e *UndefinedSymbolError) GetHint() string {
	if e.keyword {
		return parser.QuoteHint(e.Name)
	}
	if path := e.dashedPath(); path != "" {
		return parser.QuoteHint(path)
	}
	head := e.Name
	if dot := strings.IndexByte(head, '.'); dot > 0 {
		head = head[:dot]
	}
	if !e.channel && e.scope.IsAmbientModule(head) {
		return fmt.Sprintf(
			"module %q is not imported. add `import %s` at the top of the file",
			head,
			head,
		)
	}
	hidden := e.scope.ChannelNamesHidden()
	if head == e.Name {
		if hint := e.holderHint(hidden); hint != "" {
			return hint
		}
	}
	if hidden {
		return e.hiddenHint()
	}
	keep := keepAll
	if e.channel {
		keep = isChannel
	}
	return e.didYouMean(e.scope.suggestSimilar(e.ctx, e.Name, 2, keep))
}

// didYouMean returns the hint that lists the text that names each of symbols, or ""
// when there are none.
func (e *UndefinedSymbolError) didYouMean(symbols []*Symbol) string {
	if len(symbols) == 0 {
		return ""
	}
	names := make([]string, len(symbols))
	for i, sym := range symbols {
		names[i] = sym.Name
		if sym.Kind == KindChannel {
			names[i] = e.scope.ChannelText(sym.Name)
		}
	}
	return fmt.Sprintf("did you mean: %s?", strings.Join(names, ", "))
}

// hiddenHint returns the hint of a root that hides channel paths: the similar paths
// that are not channels, or else a pointer to the editor when a channel has a similar
// path.
func (e *UndefinedSymbolError) hiddenHint() string {
	if !e.channel {
		similar := e.scope.suggestSimilar(e.ctx, e.Name, 2, isNotChannel)
		if hint := e.didYouMean(similar); hint != "" {
			return hint
		}
	}
	similar := e.scope.suggestSimilar(e.ctx, e.Name, 1, isChannel)
	if len(similar) == 0 {
		return ""
	}
	return fmt.Sprintf(
		"no channel has the path %q. open it in the editor to see similar paths",
		e.Name,
	)
}

// dashedPath returns the longest path of a channel with a dash in its handle that the
// source spells from the start of Name, or "" when there is none.
func (e *UndefinedSymbolError) dashedPath() string {
	if e.dashed == nil {
		return ""
	}
	for path := e.dashed(); len(path) > len(e.Name); {
		channel, err := e.scope.findChannel(
			e.ctx,
			channelLookup{path: path},
			resolveOpts{suppressUsage: true},
		)
		if err != nil {
			return ""
		}
		if channel != nil {
			return path
		}
		path = path[:strings.LastIndexByte(path, '-')]
	}
	return ""
}

// holderHint returns the hint for the channels in folders whose name is e.Name, sorted
// by path, or "" when none has it. With hidden, it names none of them.
func (e *UndefinedSymbolError) holderHint(hidden bool) string {
	var holders []*Symbol
	for _, sym := range e.scope.search(e.ctx, e.Name, isChannel) {
		dot := strings.LastIndexByte(sym.Name, '.')
		if dot < 0 || sym.Name[dot+1:] != e.Name {
			continue
		}
		if hidden {
			return fmt.Sprintf(
				"channels in folders have the handle %q. read one by its path",
				e.Name,
			)
		}
		holders = append(holders, sym)
	}
	slices.SortFunc(
		holders,
		func(a, b *Symbol) int { return strings.Compare(a.Name, b.Name) },
	)
	return e.didYouMean(holders)
}

// IsAmbientModule reports whether name matches a non-Internal KindModule
// child of an ancestor scope of kind KindAmbient reachable from s. Used to
// detect unimported references to modules available in the ambient prelude
// so callers can suggest an `import` fix. Internal modules are excluded
// because user code cannot import them.
func (s *Symbol) IsAmbientModule(name string) bool {
	for cur := s; cur != nil; cur = cur.Parent {
		if cur.Kind != KindAmbient {
			continue
		}
		child := cur.FindChild(name)
		if child != nil && child.Kind == KindModule && !child.Internal {
			return true
		}
	}
	return false
}
