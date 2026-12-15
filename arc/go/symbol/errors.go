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
	"unicode/utf8"

	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"golang.org/x/text/unicode/norm"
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

// noMemberError is returned for a path that is no member of the type of a parameter.
type noMemberError struct {
	// Body is the stage, sequence, or list of members that the type names.
	Body *Symbol
	// Parameter is the name of the parameter.
	Parameter string
	// Member is the dotted path that Body does not hold.
	Member string
}

// Error implements the error interface.
func (e *noMemberError) Error() string {
	if e.Body.IsMemberList() {
		return fmt.Sprintf(
			"member '%s' of the type of '%s' does not exist", e.Member, e.Parameter,
		)
	}
	return fmt.Sprintf(
		"member '%s' of %s '%s' does not exist",
		e.Member,
		e.Body.Kind.noun(),
		e.Body.QualifiedName(),
	)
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
		return "rename the parameter, or rename the channel"
	}
	if e.Variable != "" {
		return "rename the variable, or rename the channel"
	}
	return "import the module with `as`, or rename the channel"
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
	// keyword is true for a dotted name with a keyword segment, which Arc cannot read
	// as the path of a channel.
	keyword bool
	// before returns the source on the line of Name before Name, if it has a source.
	before func() string
}

// Error implements the error interface.
func (e *UndefinedSymbolError) Error() string {
	if e.channel {
		return e.Name + " does not exist"
	}
	return "undefined symbol: " + e.Name
}

func isUndefined(err error) bool {
	_, undefined := errors.AsType[*UndefinedSymbolError](err)
	return undefined || errors.Is(err, query.ErrNotFound)
}

// GetHint implements the hint interface of diagnostics. For a bare name that channels
// in folders have, it lists the path of each that Arc can read and the folder to rename
// of each other, in an order that does not depend on their keys. Otherwise it suggests
// similar names in scope ("did you mean ...?"), or the import that a module name needs.
// It never suggests a channel that Arc cannot read by its path. When that channel is
// the closest match, the hint offers a rename of its folder or of the channel instead.
// When the root hides channel names, the hint names no channel, path, or folder that
// the text does not write: it says that channels in folders have a bare name, offers
// the rename of a folder as the text spells it, or says that only channels have
// similar names, which the editor shows.
func (e *UndefinedSymbolError) GetHint() string {
	head := e.Name
	if dot := strings.IndexByte(head, '.'); dot > 0 {
		head = head[:dot]
	}
	cfg := e.scope.Root().parserConfig
	if e.keyword {
		hint, _ := parser.UnreadableHint(e.Name, cfg)
		return hint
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
		if hint := e.holderHint(cfg, hidden); hint != "" {
			return hint
		}
	}
	if hidden {
		return e.hiddenHint(cfg)
	}
	keep := keepAll
	if e.channel {
		keep = isChannel
	}
	var names []string
	for i, sym := range e.scope.suggestSimilar(e.ctx, e.Name, 2, keep) {
		if sym.Kind == KindChannel {
			if hint, unreadable := parser.UnreadableHint(sym.Name, cfg); unreadable {
				if i == 0 {
					return hint
				}
				continue
			}
		}
		names = append(names, sym.Name)
	}
	if len(names) > 0 {
		return fmt.Sprintf("did you mean: %s?", strings.Join(names, ", "))
	}
	return ""
}

// hiddenHint returns the hint of a root that hides channel names: the similar names
// that are not channels, the rename of a folder that the text spells, or else a pointer
// to the editor when a channel has a similar name.
func (e *UndefinedSymbolError) hiddenHint(cfg parser.Config) string {
	if !e.channel {
		similar := e.scope.suggestSimilar(e.ctx, e.Name, 2, isNotChannel)
		if len(similar) > 0 {
			names := make([]string, len(similar))
			for i, sym := range similar {
				names[i] = sym.Name
			}
			return fmt.Sprintf("did you mean: %s?", strings.Join(names, ", "))
		}
	}
	similar := e.scope.suggestSimilar(e.ctx, e.Name, 1, isChannel)
	if len(similar) == 0 {
		return ""
	}
	if hint, ok := e.writtenRename(similar[0].Name, cfg); ok {
		return hint
	}
	return fmt.Sprintf(
		"no channel has the name %q. open it in the editor to see similar names",
		e.Name,
	)
}

// writtenRename returns the rename of the folder that Arc cannot read in path, when the
// source before Name and Name spell path in any Unicode normal form. The hint quotes
// the folder as the source spells it.
func (e *UndefinedSymbolError) writtenRename(
	path string,
	cfg parser.Config,
) (string, bool) {
	if e.before == nil {
		return "", false
	}
	if _, unreadable := parser.UnreadableHint(path, cfg); !unreadable {
		return "", false
	}
	before, want := e.before(), norm.NFC.String(path)
	// NFC keeps at least a third of the bytes of a text, so no longer suffix spells
	// path.
	stop := max(len(before)-4*len(want), 0)
	for i := len(before) - 1; i >= stop; i-- {
		if !utf8.RuneStart(before[i]) {
			continue
		}
		if written := before[i:] + e.Name; norm.NFC.String(written) == want {
			return parser.UnreadableHint(written, cfg)
		}
	}
	return "", false
}

// holderHint returns the hint for the channels in folders whose name is e.Name, or ""
// when none has it: the sorted path of each that Arc can read as "did you mean", then
// the rename of each folder that Arc cannot read. With hidden, it names none of them.
func (e *UndefinedSymbolError) holderHint(cfg parser.Config, hidden bool) string {
	var readable []string
	renames := make(set.Set[string])
	for _, sym := range e.scope.search(e.ctx, e.Name, isChannel) {
		dot := strings.LastIndexByte(sym.Name, '.')
		if dot < 0 || sym.Name[dot+1:] != e.Name {
			continue
		}
		if hidden {
			return fmt.Sprintf(
				"channels in folders have the name %q. read one by its path",
				e.Name,
			)
		}
		if hint, unreadable := parser.UnreadableHint(sym.Name, cfg); unreadable {
			renames.Add(hint)
			continue
		}
		readable = append(readable, sym.Name)
	}
	folders := renames.Slice()
	slices.Sort(folders)
	hint := strings.Join(folders, ". ")
	if len(readable) == 0 {
		return hint
	}
	slices.Sort(readable)
	suggestion := fmt.Sprintf("did you mean: %s?", strings.Join(readable, ", "))
	if hint == "" {
		return suggestion
	}
	return suggestion + " " + hint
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
		if child := cur.FindChild(
			name,
		); child != nil && child.Kind == KindModule &&
			!child.Internal {
			return true
		}
	}
	return false
}
