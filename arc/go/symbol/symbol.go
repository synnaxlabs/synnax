// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package symbol implements symbol table management for the Arc programming language.
//
// A Symbol is the unit of named entity. Variables, functions, modules, channels,
// blocks, loops, sequences, and stages are all Symbols distinguished by Kind. A
// Symbol can be a leaf (no Children) or a container (Children populated). The
// language's lexical scope is exactly the tree of Symbols rooted at the program's
// root Symbol.
//
// Resolution is uniform across all Symbols. Calling Resolve on a container Symbol
// asks "from inside this Symbol, what does this name mean?". The search proceeds:
// children → DynamicResolver (when set) → parent. Dotted names recurse — Resolve
// splits at the first dot, resolves the head, then resolves the tail against the
// head's children.
//
// Sealed namespaces (modules, aliases) have Parent == nil. The walk-up cannot
// escape the seal, which gives modules their member-access semantics for free.
// Transparent containers (functions, blocks, loops) keep Parent set; lexical
// resolution from inside them walks outward as usual.
package symbol

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/compare"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/lsp/doc"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
)

// TriggerBinding declares what an upstream wire does to a symbol in flow context.
type TriggerBinding struct {
	// Target names the param the wire binds its value to, or empty (TriggerOnly)
	// for pure activation.
	Target string
}

// TriggerOnly is the zero TriggerBinding: the wire activates without binding a value.
var TriggerOnly = TriggerBinding{}

// TriggerInput declares that an upstream wire binds its value to the named param.
func TriggerInput(name string) TriggerBinding { return TriggerBinding{Target: name} }

// ExecContext indicates which execution context a symbol is valid in.
type ExecContext int

const (
	// ExecWASM marks a symbol as only usable in func blocks (WASM compilation).
	ExecWASM ExecContext = 1 << iota
	// ExecFlow marks a symbol as only usable in flow statements (graph nodes).
	ExecFlow
	// ExecBoth marks a symbol as usable in both contexts. WASM-form inputs must
	// mirror flow-form inputs one-for-one (N=0 allowed); upstream edges in flow
	// form are triggers, not typed inputs. Invariant enforced in stl_test.go.
	ExecBoth = ExecWASM | ExecFlow
)

// Compatible reports whether a symbol with exec context e is visible in a
// context that filters for target. An untagged symbol (e == 0) is never
// visible. An unset filter (target == 0) shows all tagged symbols.
func (e ExecContext) Compatible(target ExecContext) bool {
	if e == 0 {
		return false
	}
	if target == 0 {
		return true
	}
	return e&target != 0
}

// Kind categorizes symbols by their role in the Arc program.
type Kind int

//go:generate go tool stringer -type=Kind
const (
	// KindVariable represents a regular variable within a function or block scope.
	KindVariable Kind = iota
	// KindStatefulVariable represents a variable that persists across reactive stage
	// executions.
	KindStatefulVariable
	// KindChannel represents a channel type for inter-task communication via unbounded
	// FIFO queues.
	KindChannel
	// KindFunction represents a function declaration.
	KindFunction
	// KindBlock represents a block scope such as a task or stage.
	KindBlock
	// KindInput represents an input parameter to a function or task.
	KindInput
	// KindOutput represents an output parameter from a function or task.
	KindOutput
	// KindSequence represents a sequence (state machine) declaration.
	KindSequence
	// KindStage represents a stage declaration.
	KindStage
	// KindConstant represents a pure literal value in a flow statement, or a module
	// member whose DefaultValue is a fixed value, such as math.nan.
	KindConstant
	// KindLoop represents a loop scope (for break/continue validation).
	KindLoop
	// KindLoopVariable represents an immutable loop iteration variable.
	KindLoopVariable
	// KindModule represents a namespace container (e.g., math, time). Module
	// symbols are sealed: lookup of a member inside a module is restricted
	// to that module's children — the Resolve walk does not continue out
	// through Parent. This is what gives module access its member-only
	// semantics: `math.foo` cannot accidentally find an unrelated `foo` in
	// an enclosing scope.
	KindModule
	// KindModuleAlias represents an import alias bound in a file's root. The
	// Target field points at the underlying module symbol; member lookups on
	// the alias indirect through Target. Target is nil when the import failed.
	KindModuleAlias
	// KindAmbient represents the prelude scope that sits as Parent of the
	// program root. It holds STL bare globals (deprecated aliases,
	// operators, len, select, ...) and the program root itself. Root()
	// recognizes KindAmbient as the boundary above the user program — it
	// walks to the topmost user-program scope and stops there.
	KindAmbient
	// KindStruct represents a struct declaration. Its Type.Inputs are its fields.
	KindStruct
)

// IsValueVariable reports whether s is a `:=`/`$=` value binding.
func (s *Symbol) IsValueVariable() bool {
	return s.Kind == KindVariable || s.Kind == KindStatefulVariable
}

// IsChannelReadWrite reports whether s is a value variable aliasing a channel.
func (s *Symbol) IsChannelReadWrite() bool {
	return s.IsValueVariable() && s.Type.Kind == types.KindChan &&
		s.Type.ChanDirection.IsWrite()
}

// IsReactive reports whether s is a value variable derived from a channel read:
// a read-only, channel-backed stream.
func (s *Symbol) IsReactive() bool {
	return s.IsValueVariable() && s.Type.Kind == types.KindChan &&
		!s.Type.ChanDirection.IsWrite()
}

// IsLiteral reports whether s is a value variable holding a literal, not a channel.
func (s *Symbol) IsLiteral() bool {
	return s.IsValueVariable() && s.Type.Kind != types.KindChan
}

// IsComputed reports whether s is a flow-level value variable whose initializer
// is neither a literal nor a channel, so its value exists only at runtime.
func (s *Symbol) IsComputed() bool {
	if !s.IsLiteral() || s.SourceID != nil || s.DefaultValue != nil {
		return false
	}
	_, err := s.ClosestAncestorOfKind(KindFunction)
	return errors.Is(err, query.ErrNotFound)
}

// IsTemplate reports whether s is a named stage or sequence at the top level of a
// program or a module. Each use of its name is a copy of it.
func (s *Symbol) IsTemplate() bool { return s.isNamedBody() && s.Parent == s.Root() }

// isNamedBody reports whether s is a stage or sequence that its source gives a name.
func (s *Symbol) isNamedBody() bool {
	decl, ok := s.AST.(interface{ IDENTIFIER() antlr.TerminalNode })
	return ok && s.isBody() && decl.IDENTIFIER() != nil
}

// NamesBodyCopy reports whether s names a copy of a stage or sequence.
func (s *Symbol) NamesBodyCopy() bool {
	return s.Kind == KindVariable && s.Target != nil
}

// CopyOrigin returns the variable that declares the copy of a body that s names.
func (s *Symbol) CopyOrigin() *Symbol {
	if s.Origin != nil {
		return s.Origin
	}
	return s
}

// HoldsStruct reports whether s is a variable or a parameter that holds a struct.
func (s *Symbol) HoldsStruct() bool { return s.Struct != nil }

// FieldName returns the name of the variable that holds field of a struct variable.
func FieldName(variable, field string) string { return variable + "." + field }

// Field returns the symbol of the field name of the struct that s holds, or nil.
func (s *Symbol) Field(name string) *Symbol {
	if !s.HoldsStruct() || s.Parent == nil {
		return nil
	}
	return s.Parent.FindChild(FieldName(s.Name, name))
}

// IsField reports whether s is a field of the struct that a variable or parameter
// holds.
func (s *Symbol) IsField() bool {
	head, _, dotted := strings.Cut(s.Name, ".")
	if !dotted || s.Parent == nil {
		return false
	}
	holder := s.Parent.FindChild(head)
	return holder != nil && holder.HoldsStruct()
}

// FlatParams returns params with each struct parameter replaced by its fields.
func FlatParams(params types.Params) types.Params {
	if !slices.ContainsFunc(params, isStructParam) {
		return params
	}
	flat := make(types.Params, 0, len(params))
	for _, param := range params {
		if !isStructParam(param) {
			flat = append(flat, param)
			continue
		}
		for _, field := range param.Type.Inputs {
			field.Name = FieldName(param.Name, field.Name)
			flat = append(flat, field)
		}
	}
	return flat
}

func isStructParam(
	param types.Param,
) bool {
	return param.Type.Kind == types.KindStruct
}

// IsSequenceInput reports whether s is a parameter of a sequence or a top-level stage.
func (s *Symbol) IsSequenceInput() bool {
	return s.Kind == KindInput && s.Parent != nil && s.Parent.isBody()
}

// IsBodyInput reports whether s is a parameter that takes a stage or a sequence.
func (s *Symbol) IsBodyInput() bool {
	return s.IsSequenceInput() &&
		(s.Type.Kind == types.KindStage || s.Type.Kind == types.KindSequence)
}

func (s *Symbol) isBody() bool { return s.Kind == KindSequence || s.Kind == KindStage }

// Symbol is a named entity in an Arc program and, when it has Children, a
// container that holds other Symbols. Variables, functions, modules, channels,
// blocks, loops, sequences, stages, and aliases are all Symbols distinguished
// by Kind.
//
// ID Assignment: Symbols whose Kind allocates a runtime slot (KindVariable,
// KindStatefulVariable, KindChannel, KindInput, KindOutput,
// KindLoopVariable) receive a unique ID from the nearest ancestor that owns an
// ID counter (the root and each function, sequence, or top-level stage).
type Symbol struct {
	// Type is the symbol's type from Arc's type system.
	Type types.Type
	// AST is the parser node for source location information. Built-in symbols
	// from a resolver or pre-populated module members have AST == nil.
	AST antlr.ParserRuleContext
	// DefaultValue holds the symbol's default value, or nil if it has none:
	// an optional parameter's default, or a literal variable's initial value.
	DefaultValue any
	// Name is the symbol's identifier. Container symbols of anonymous kinds
	// (KindBlock, KindLoop, top-level stages) may have an empty Name.
	Name string
	// Kind categorizes the symbol.
	Kind Kind
	// ID is a unique identifier within the containing function scope. Only
	// assigned to symbols whose Kind allocates a runtime slot.
	ID int
	// SourceID tracks the ID of the source symbol for channel type propagation.
	// When a variable or input param holds a channel reference, this field
	// stores the ID of the original source (input param or global channel) so
	// that Channels.Read/Write can be correctly resolved at instantiation time.
	// A nil value means this symbol is the original source (e.g., an input param).
	SourceID *int
	// Internal marks symbols that are only accessible to the compiler (e.g.,
	// WASM host function signatures used for type suffix derivation). Internal
	// symbols are skipped during user-facing Resolve so user code cannot
	// reference them, but remain visible to the compiler's resolve.Resolver
	// which passes IncludeInternal to bypass the filter.
	Internal bool
	// Exported marks a declaration of a user-defined module that importers can see.
	Exported bool
	// UserDefined marks a module built from Arc source. Importers see only its
	// Exported members.
	UserDefined bool
	// Reassigned marks a flow-level value variable written after declaration
	// (`x = v` or `-> x`), which lowers to a variable node instead of a constant.
	Reassigned bool
	// Renameable marks symbols whose backing resource the host can rename via an
	// out-of-band side effect. Source-defined symbols (AST != nil) are renameable
	// by source-text edits alone and do not need this flag; resolver-supplied
	// symbols (e.g., Synnax channels) set it to opt into the LSP rename flow,
	// which dispatches to the host via OnRename. Independent of Internal — the
	// resolver decides the policy for its kind.
	Renameable bool
	// Exec indicates which execution context this symbol is valid in (WASM,
	// Flow, or Both). A zero value is invalid and will cause resolution to
	// fail, forcing every symbol to be explicitly tagged.
	Exec ExecContext
	// AnalyzeArguments runs optional symbol-specific argument validation.
	AnalyzeArguments ArgumentsHook
	// ReciprocalInput names the input that takes a value in the reciprocal unit.
	ReciprocalInput string
	// Trigger names the param an upstream wire binds to in flow context; the
	// zero value (TriggerOnly) means pure activation.
	Trigger TriggerBinding
	// Deprecated points at the canonical replacement Symbol for a deprecated
	// reference. Nil means not deprecated. When non-nil, analysis helpers
	// emit a deprecation warning naming Deprecated.QualifiedName(), and the
	// compiler routes the emitted call to Deprecated rather than s.
	Deprecated *Symbol
	// Doc is the user-facing documentation body for this symbol. The LSP
	// hover renderer appends it after the auto-generated title and
	// signature. Contains only the description and examples — the title,
	// kind annotation, and signature are derived from Name / Kind / Type
	// and must not be duplicated here. Empty Doc is rendered as nothing.
	Doc doc.Doc

	// --- Tree structure (zero on leaf symbols, populated on containers) ---

	// Parent is the lexically enclosing symbol. Nil for sealed namespaces
	// (KindModule, KindModuleAlias) and for the topmost scope in a tree.
	// For a program with an ambient prelude, the program root's Parent is
	// the prelude; resolution walks through the prelude via the standard
	// parent walk.
	Parent *Symbol
	// children are the symbols directly contained by this scope. Access
	// goes through the Children() method so KindModuleAlias can
	// transparently delegate to its Target — callers iterating a scope
	// don't need to special-case aliases. The one consumer that needs
	// the alias's own (empty) child list — LSP semantic-token tagging —
	// uses FindChild to obtain the alias and works with its
	// fields directly.
	children []*Symbol
	// counter assigns unique IDs to slot-allocating descendants. Non-nil on
	// the root and on each function, sequence, and top-level stage; nil elsewhere.
	counter *int
	// Channels tracks which Synnax channels this symbol's AST node reads
	// from and writes to. Populated for function symbols.
	Channels types.Channels
	// Target is the aliased symbol for KindModuleAlias, which member resolution goes
	// through. For a variable, it is the stage or sequence that it names a copy of.
	Target *Symbol
	// Origin is the variable whose copy of a body this variable names, if not its own.
	Origin *Symbol
	// Struct is the declaration of the struct that this variable holds a value of.
	Struct *Symbol
	// Used reports whether this alias has been consulted by a Resolve call.
	// Drives unused-import diagnostics. Only set on KindModuleAlias symbols;
	// other Kinds leave it false because nothing reads it and writing to
	// shared STL members would race across concurrent NewRoot calls.
	Used bool
	// globalResolver provides on-demand lookups for symbols not pre-materialized
	// in the symbol tree (e.g., global channels). Consulted by Resolve
	// when a name is not found among Children. Set on the root only via NewRoot.
	globalResolver Resolver
	// resolvedChannels holds the key of each channel that a lookup with usage tracking
	// got from globalResolver, by the name or path that the lookup read. Set on the
	// root only.
	resolvedChannels map[string]uint32
	// moduleResolver supplies the modules the ambient prelude does not hold.
	moduleResolver ModuleResolver
	// localChannelLimit bounds the IDs of the root counter, which key the
	// program-local channels. Set on the root only.
	localChannelLimit int
	// channelNamesHidden makes the diagnostics of the root omit each channel, path, and
	// folder that its programs do not write. Set on the root only.
	channelNamesHidden bool
	// conversionsReported makes the analysis of the root report each unit conversion.
	// Set on the root only.
	conversionsReported bool
	// importedNames holds the result of importedName, by its argument. Set on the root
	// only.
	importedNames map[*Symbol]*Symbol
}

// RootOption configures a root built by NewRoot.
type RootOption func(*Symbol)

// WithModules resolves import paths missing from the ambient prelude through r.
func WithModules(r ModuleResolver) RootOption {
	return func(root *Symbol) { root.moduleResolver = r }
}

// WithChannelNamesHidden sets whether the diagnostics of the root omit each channel,
// path, and folder that its programs do not write. Hide them when the resolver of the
// root finds channels that a reader of the diagnostics may not see.
func WithChannelNamesHidden(hidden bool) RootOption {
	return func(root *Symbol) { root.channelNamesHidden = hidden }
}

// ChannelNamesHidden reports whether the diagnostics of the root of s omit each
// channel, path, and folder that its programs do not write (WithChannelNamesHidden).
func (s *Symbol) ChannelNamesHidden() bool { return s.Root().channelNamesHidden }

// WithConversionsReported makes the analysis of the root add a warning for each value
// that converts between units.
func WithConversionsReported() RootOption {
	return func(root *Symbol) { root.conversionsReported = true }
}

// ConversionsReported reports whether the analysis of the root of s adds a warning for
// each value that converts between units (WithConversionsReported).
func (s *Symbol) ConversionsReported() bool { return s.Root().conversionsReported }

// DefaultLocalChannelLimit is the default and the largest limit on the program-local
// channels of a program. Local channel keys stay below it, so they never match the key
// of a real channel.
const DefaultLocalChannelLimit = 1 << 20

// WithLocalChannelLimit sets the most program-local channels that a program of the root
// can have. Each top-level variable takes one, and so do the flow expressions,
// constants, and sequences that the root names. The limit covers only this root: the
// root of each imported module keeps the default. The limit must be in
// (0, DefaultLocalChannelLimit], or WithLocalChannelLimit panics.
func WithLocalChannelLimit(limit int) RootOption {
	if limit <= 0 || limit > DefaultLocalChannelLimit {
		panic(fmt.Sprintf(
			"local channel limit %d is not in (0, %d]",
			limit,
			DefaultLocalChannelLimit,
		))
	}
	return func(root *Symbol) { root.localChannelLimit = limit }
}

// ErrModuleNotFound is returned by a module resolver when no module has the path.
var ErrModuleNotFound = errors.New("module not found")

// ModuleResolver returns the resolver installed by WithModules, nil if none.
func (s *Symbol) ModuleResolver() ModuleResolver { return s.Root().moduleResolver }

// ResolveModule returns the module at path, or ErrModuleNotFound.
func (s *Symbol) ResolveModule(ctx context.Context, path string) (*Symbol, error) {
	r := s.Root().moduleResolver
	if r == nil {
		return nil, errors.Wrapf(ErrModuleNotFound, "%q", path)
	}
	return r.Resolve(ctx, path)
}

// NewRoot creates a user-program root attached to an empty ambient
// prelude with ambientGlobals already attached. The optional
// dynamicResolver is consulted for external symbols (e.g., cluster
// channels) when local lookup misses. The ambientGlobals are added
// directly to the ambient prelude as siblings of the root — this is
// where STL symbols, test channels, and custom modules belong.
//
// Each ambient global is shallow-copied before being attached so the
// per-root Parent assignment does not mutate the caller's symbol. This
// matters when a caller reuses the same slice across multiple roots:
// without the copy, the second NewRoot call would re-parent symbols
// away from the first root's ambient.
func NewRoot(
	dynamicResolver Resolver,
	ambientGlobals []*Symbol,
	opts ...RootOption,
) *Symbol {
	ambient := &Symbol{Kind: KindAmbient}
	root := &Symbol{
		Kind:              KindBlock,
		counter:           new(int),
		globalResolver:    dynamicResolver,
		localChannelLimit: DefaultLocalChannelLimit,
	}
	ambient.AddChild(root)
	for _, sym := range ambientGlobals {
		clone := *sym
		ambient.AddChild(&clone)
	}
	for _, opt := range opts {
		opt(root)
	}
	return root
}

// GetChildByParserRule finds a direct child with the given AST parser rule.
// Returns an error if no matching child is found.
func (s *Symbol) GetChildByParserRule(rule antlr.ParserRuleContext) (*Symbol, error) {
	res := s.findChild(func(child *Symbol) bool { return child.AST == rule })
	if res == nil {
		return nil, errors.New("could not find symbol matching parser rule")
	}
	return res, nil
}

// Children returns the symbols directly contained by s. A KindModuleAlias
// transparently returns its Target's children, so callers iterating a
// scope's members do not need to special-case aliases. Callers that need
// the alias's own (empty) child slice — LSP semantic-token tagging,
// rename refactors — obtain the alias via FindChild and access its
// fields directly.
func (s *Symbol) Children() []*Symbol {
	if s.Kind == KindModuleAlias && s.Target != nil {
		return s.Target.Children()
	}
	return s.children
}

// FindChild searches for a direct child with the given name. Returns nil
// if no matching child is found.
func (s *Symbol) FindChild(name string) *Symbol {
	return s.findChild(func(child *Symbol) bool { return child.Name == name })
}

func (s *Symbol) findChild(predicate func(*Symbol) bool) *Symbol {
	res, _ := lo.Find(s.children, predicate)
	return res
}

// FilterChildrenByKind returns all direct children of the given kind.
func (s *Symbol) FilterChildrenByKind(kind Kind) []*Symbol {
	return lo.Filter(s.children, func(item *Symbol, _ int) bool {
		return item.Kind == kind
	})
}

// AutoName assigns a name that no sibling has, by appending a numeric ID from the
// parent's counter. Returns s for method chaining.
func (s *Symbol) AutoName(prefix string) *Symbol {
	for {
		name := prefix + strconv.Itoa(s.Parent.addIndex())
		if s.Parent.FindChild(name) == nil {
			s.Name = name
			return s
		}
	}
}

// Add creates a new child Symbol from sym and appends it to s.children.
//
// If sym has a non-empty Name, Add checks for naming conflicts in the lexical
// chain. Built-in symbols (AST == nil) can be shadowed; Internal symbols are
// compiler-emitted and skip the check. Returns an error if a locally-defined
// symbol with the same name already exists.
//
// Functions, sequences, and top-level stages receive a new ID counter so their slot
// IDs are independent. Slot-allocating Kinds (variables, channels, params) receive an
// ID from the nearest ancestor counter.
func (s *Symbol) Add(ctx context.Context, sym Symbol) (*Symbol, error) {
	if sym.Name != "" && !sym.Internal {
		existing, err := s.Resolve(ctx, sym.Name, WithoutUsageTracking, AsDeclared)
		if err != nil && !isUndefined(err) {
			return nil, err
		}
		if err == nil && existing.AST != nil {
			return nil, existing.NameConflict()
		}
	}
	child := &sym
	child.Parent = s
	if sym.Kind == KindFunction || sym.Kind == KindSequence ||
		(sym.Kind == KindStage && !s.isBody()) {
		child.counter = new(int)
	}
	if sym.Kind == KindFunction {
		child.Channels = types.NewChannels()
	}
	switch sym.Kind {
	case KindVariable, KindStatefulVariable:
		if _, err := s.ClosestAncestorOfKind(KindFunction); err != nil {
			root := s.Root()
			child.ID = root.addIndex()
			if child.ID >= root.localChannelLimit {
				return nil, codes.ChannelLimit.Errorf(
					"program exceeds the maximum of %d program-local channels",
					root.localChannelLimit,
				)
			}
		} else {
			child.ID = s.addIndex()
		}
	case KindInput, KindOutput, KindLoopVariable:
		// A parameter that holds a struct is no value, so it takes no slot.
		if !child.HoldsStruct() {
			child.ID = s.addIndex()
		}
	case KindChannel, KindFunction, KindBlock, KindSequence, KindStage, KindConstant,
		KindLoop, KindModule, KindModuleAlias, KindAmbient, KindStruct:
	default:
		panic("unknown symbol kind " + sym.Kind.String())
	}
	s.children = append(s.children, child)
	return child, nil
}

// NameConflict returns the error for a declaration that reuses the name of s.
func (s *Symbol) NameConflict() error {
	tok := s.AST.GetStart()
	return codes.SymbolRedefined.Errorf(
		"name %s conflicts with existing %s at line %d, col %d",
		s.Name,
		s.Kind.noun(),
		tok.GetLine(),
		tok.GetColumn(),
	)
}

// Shadowers returns the nested declarations that reuse the name of s.
func (s *Symbol) Shadowers() []*Symbol {
	var shadowers []*Symbol
	for _, sibling := range s.Parent.children {
		shadowers = sibling.appendValues(s.Name, shadowers)
	}
	return shadowers
}

func (s *Symbol) appendValues(name string, values []*Symbol) []*Symbol {
	for _, child := range s.children {
		switch child.Kind {
		case KindVariable,
			KindStatefulVariable,
			KindLoopVariable,
			KindInput,
			KindOutput:
			if child.Name == name && child.AST != nil && !child.Internal {
				values = append(values, child)
			}
		case KindChannel, KindFunction, KindBlock, KindSequence, KindStage,
			KindConstant, KindLoop, KindModule, KindModuleAlias, KindAmbient,
			KindStruct:
		default:
			panic("unknown symbol kind " + child.Kind.String())
		}
		values = child.appendValues(name, values)
	}
	return values
}

// noun returns a human-readable noun for k, used in diagnostics so a
// name conflict names what it collides with (variable, channel, function, ...).
func (k Kind) noun() string {
	switch k {
	case KindVariable, KindStatefulVariable, KindLoopVariable:
		return "variable"
	case KindChannel:
		return "channel"
	case KindFunction:
		return "function"
	case KindInput:
		return "input parameter"
	case KindOutput:
		return "output parameter"
	case KindSequence:
		return "sequence"
	case KindStage:
		return "stage"
	case KindConstant:
		return "constant"
	case KindModule, KindModuleAlias:
		return "import"
	case KindStruct:
		return "struct"
	case KindBlock, KindLoop, KindAmbient:
		return "symbol"
	default:
		panic("unknown symbol kind " + k.String())
	}
}

// AddChild appends each already-constructed child to s.children and sets
// its Parent to s. Used by builders (e.g., STL module construction) that
// prepare children before attaching them. Does not check for naming
// conflicts and does not assign IDs; callers are responsible for these
// when constructing tree fragments directly. Returns s so calls can be
// chained.
func (s *Symbol) AddChild(children ...*Symbol) *Symbol {
	for _, child := range children {
		child.Parent = s
		s.children = append(s.children, child)
	}
	return s
}

// AutoImportModules aliases each non-Internal KindModule in root's
// ambient as a KindModuleAlias child of root. Used by graph mode and
// other entry points that reference module-qualified names
// (`control.set_authority`, `time.interval`) without producing `import`
// statements. Internal modules are skipped — they are compiler-only and
// must not become reachable by name from user code. Text-mode callers
// do not call this — the analyzer installs aliases from source-level
// import declarations.
func AutoImportModules(root *Symbol) {
	if root.Parent == nil {
		return
	}
	for _, child := range root.Parent.children {
		if child.Kind != KindModule || child.Internal {
			continue
		}
		alias := &Symbol{
			Name:   child.Name,
			Kind:   KindModuleAlias,
			Target: child,
			Parent: root,
		}
		root.children = append(root.children, alias)
	}
}

// InternalHostFunc builds a KindFunction Symbol for a WASM host shim that
// is hidden from user code. Used by STL packages to declare host bindings
// (channels.read, state.load, etc.) with the common shape factored out:
// every WASM host shim is Kind=KindFunction, Exec=ExecWASM, Internal=true.
func InternalHostFunc(name string, inputs, outputs types.Params) *Symbol {
	return &Symbol{
		Name:     name,
		Kind:     KindFunction,
		Exec:     ExecWASM,
		Internal: true,
		Type: types.Function(types.FunctionProperties{
			Inputs:  inputs,
			Outputs: outputs,
		}),
	}
}

func (s *Symbol) addIndex() int {
	if s.counter != nil {
		v := *s.counter
		*s.counter++
		return v
	}
	return s.Parent.addIndex()
}

// Root returns the user program's root scope. The walk stops at the
// topmost scope before crossing into a KindAmbient prelude (or at the
// topmost scope if there is no ambient). This is the scope that holds
// the user's imports and the slot-counter for their variables.
func (s *Symbol) Root() *Symbol {
	for {
		if s.Parent == nil || s.Parent.Kind == KindAmbient {
			return s
		}
		s = s.Parent
	}
}

// QualifiedName returns s's canonical dotted name. For a module member
// (s.Parent.Kind == KindModule), returns "<module>.<name>". For a top-level
// symbol, returns s.Name. This is the canonical string identifier used at
// IR/emission boundaries that need a single name token; it never produces
// an alias-prefixed form because the symbol tree itself has already
// resolved aliases via Target indirection.
func (s *Symbol) QualifiedName() string {
	if p := s.Parent; p != nil && (p.Kind == KindModule || p.UserDefined) {
		return p.Name + "." + s.Name
	}
	return s.Name
}

// functionKeySuffix ends the key of a function whose name the runtimes use. An Arc
// identifier cannot hold '$', so no other function has the key.
const functionKeySuffix = "$user"

// runtimeNames holds the names that the runtimes use and the ambient prelude does not
// declare: the types of variable nodes, the export of the guest memory, and the bare
// names that the Driver takes for members of the status and ranges modules.
var runtimeNames = set.New(
	"variable", "stateful_variable", "memory", "set", "create", "end",
)

// FunctionKey returns the key of the function s in a compiled program, which is also
// the type of its nodes and the name of its WASM export. It is the qualified name of s,
// with a suffix when s is declared in source and the runtimes use its name.
func (s *Symbol) FunctionKey() string {
	name := s.QualifiedName()
	if s.AST == nil || s.Parent == nil || s.Parent.UserDefined {
		return name
	}
	if runtimeNames.Contains(name) || s.Root().hidesFunction(name) {
		return name + functionKeySuffix
	}
	return name
}

// FunctionName returns the name in source of the function with the key, for messages.
func FunctionName(key string) string {
	return strings.TrimSuffix(key, functionKeySuffix)
}

// hidesFunction reports whether the ambient prelude of the root s declares a function
// with the name.
func (s *Symbol) hidesFunction(name string) bool {
	return s.Parent != nil && s.Parent.findChild(func(child *Symbol) bool {
		return child.Kind == KindFunction && child.Name == name
	}) != nil
}

// ResolveOption tunes Resolve's behavior. The zero set of options is the
// user-code view: Internal symbols are hidden, bare module access is
// blocked, and successful lookups mark the alias chain as Used. Options
// flip those filters for callers that need a different view of the tree.
type ResolveOption func(*resolveOpts)

type resolveOpts struct {
	// includeInternal disables the Internal-skipping filter and the bare
	// KindModule filter. Used by the compiler to reach host-function
	// shims and module members that user code is not allowed to see.
	includeInternal bool
	// suppressUsage stops Resolve from recording that a module alias was consulted or
	// that a channel was resolved. Read-only callers operating on an already-analyzed
	// tree set this so the lookup leaves no trace; see WithoutUsageTracking.
	suppressUsage bool
	// excludeGlobals stops Resolve from asking the global resolver, so a channel
	// never hides a function of the same name.
	excludeGlobals bool
	// declared makes Resolve return a second name for a parameter as its variable.
	declared bool
}

// IncludeInternal causes Resolve to walk past the user-visibility filters:
// Internal symbols are returned, and bare module names resolve to their
// module symbol. Aliases are still followed and Used is still recorded.
// Use this from the compiler when resolving host-function shims; do not
// use it from analysis paths that surface symbols to user code.
func IncludeInternal(o *resolveOpts) { o.includeInternal = true }

// WithoutUsageTracking causes Resolve to leave the alias Used flag and the record of
// ResolvedChannels untouched. Marking an alias Used is a write into the symbol tree,
// which is unsafe when the tree is a shared, already-analyzed snapshot read
// concurrently by other callers. Feature queries (hover, rename, definition,
// completion) run against such snapshots and must pass this, and so must a lookup that
// only probes a name, such as the conflict check of Add. A lookup of the analysis pass
// that reads a name must not, since unused imports and ResolvedChannels rely on it.
func WithoutUsageTracking(o *resolveOpts) { o.suppressUsage = true }

// withoutGlobals causes Resolve to skip the global resolver, so it finds only the
// symbols of the tree. A scope that SetLexicalResolver links stays in the walk.
func withoutGlobals(o *resolveOpts) { o.excludeGlobals = true }

// AsDeclared causes Resolve to return a second name for a parameter as its variable.
func AsDeclared(o *resolveOpts) { o.declared = true }

// Resolve looks up a single name using lexical scoping rules: children →
// global resolver → parent. A KindModule or KindModuleAlias searches only its own
// children, so `math.foo` cannot find an unrelated `foo`. By default the walk skips
// KindModule entries encountered along the way: bare module names are
// not accessible from user code; modules are reached only through
// KindModuleAlias children installed by `import`. Pass IncludeInternal
// to disable the visibility filters.
//
// Resolve does not split dotted names. Member access (`math.abs`) is the
// caller's job: resolve the head against the current scope, follow
// alias.Target if the result is an alias, then resolve the tail against
// the resulting symbol. The grammar already produces the head and tail
// as separate tokens; reconstructing them as `"math.abs"` and splitting
// here would throw that structure away.
func (s *Symbol) Resolve(
	ctx context.Context,
	name string,
	options ...ResolveOption,
) (*Symbol, error) {
	var opts resolveOpts
	for _, o := range options {
		o(&opts)
	}
	return s.resolve(ctx, name, opts, s)
}

// ResolveMember resolves head, then tail as a member of head when tail is not empty.
// options apply to head only, so a module member stays subject to export. Only a
// module head has members: any other head returns an UndefinedSymbolError.
func (s *Symbol) ResolveMember(
	ctx context.Context,
	head, tail string,
	options ...ResolveOption,
) (*Symbol, error) {
	sym, err := s.Resolve(ctx, head, options...)
	if err != nil {
		return nil, err
	}
	if tail == "" {
		return sym, nil
	}
	if sym.Kind != KindModule && sym.Kind != KindModuleAlias {
		return nil, codes.SymbolUndefined.Mark(
			&UndefinedSymbolError{ctx: ctx, Name: head + "." + tail, scope: s},
		)
	}
	return sym.Resolve(ctx, tail)
}

// ResolveCallee resolves the function that a call or a node names, as ResolveMember
// does. A callee is never a channel, so a channel never hides a function of its name.
func (s *Symbol) ResolveCallee(
	ctx context.Context,
	head, tail string,
	options ...ResolveOption,
) (*Symbol, error) {
	return s.ResolveMember(ctx, head, tail, append(options, withoutGlobals)...)
}

// resolve does the actual lexical walk. origin is the scope the caller
// invoked Resolve on; it is propagated unchanged through the parent walk
// so that UndefinedSymbolError reports the original scope (where "did
// you mean" suggestions should be drawn from), not the topmost ancestor.
//
// Resolving on a KindModuleAlias transparently dispatches to its
// Target — that is, member lookups (`alias.Resolve("foo")`) walk into
// the module the alias points at. Direct lookups that *find* an alias
// return the alias itself; this keeps duplicate-name detection honest
// (the alias is the thing that conflicts with a second import) and
// lets LSP refactor operations work on alias declaration sites.
func (s *Symbol) resolve(
	ctx context.Context,
	name string,
	opts resolveOpts,
	origin *Symbol,
) (*Symbol, error) {
	if s.Kind == KindModuleAlias {
		if s.Target == nil {
			return nil, ErrImportFailed
		}
		return s.Target.resolveMember(ctx, name, opts)
	}
	if s.Kind == KindModule {
		return s.resolveMember(ctx, name, opts)
	}
	return s.resolveLexical(ctx, name, opts, origin)
}

// ResolveName resolves the name that a value site in Arc source holds. A quoted name is
// the channel at its path, whatever else has that name. A name that a call follows
// resolves as ResolveCallee does. A dotted name that no call follows is the channel at
// that path, or a member of an imported module or of the body that a variable names,
// and fails when it is both. A dotted name with a keyword segment is a member only. Any
// other name resolves as Resolve does.
func (s *Symbol) ResolveName(
	ctx context.Context,
	n parser.Name,
	options ...ResolveOption,
) (*Symbol, error) {
	var opts resolveOpts
	for _, o := range options {
		o(&opts)
	}
	switch {
	case n.Quoted:
		return s.resolveQuoted(ctx, n.Head, opts)
	case n.Callee:
		return s.ResolveCallee(ctx, n.Head, n.Tail, options...)
	case n.Bare():
		return s.Resolve(ctx, n.Head, options...)
	}
	return s.resolvePath(ctx, n, opts)
}

// resolveQuoted resolves the channel at path.
func (s *Symbol) resolveQuoted(
	ctx context.Context,
	path string,
	opts resolveOpts,
) (*Symbol, error) {
	channel, err := s.findChannel(ctx, channelLookup{path: path}, opts)
	if err != nil || channel != nil {
		return channel, err
	}
	return nil, codes.ChannelUndefined.Mark(
		&UndefinedSymbolError{ctx: ctx, Name: path, scope: s, channel: true},
	)
}

// resolvePath resolves the bare dotted name n.
func (s *Symbol) resolvePath(
	ctx context.Context,
	n parser.Name,
	opts resolveOpts,
) (*Symbol, error) {
	var (
		member  *Symbol
		channel *Symbol
		path    = n.String()
		module  = s.findModule(n.Head)
		keyword = n.KeywordSegment()
	)
	variable, tail, memberErr := s.copyVariable(ctx, n, opts)
	param := s.BodyInput(n)
	holder, field, fieldErr := s.structField(ctx, n)
	switch {
	case param != nil:
		// Only a call knows the stage or sequence, so the call checks the member.
		member = param
	case memberErr != nil:
	case variable != nil && tail != "":
		member = variable.Target.BodyMember(tail)
	case holder != "":
		member, memberErr = field, fieldErr
	case module != nil && !strings.Contains(n.Tail, "."):
		member, memberErr = module.Resolve(ctx, n.Tail)
	}
	if !keyword {
		var err error
		channel, err = s.findChannel(ctx, channelLookup{path: path}, opts)
		if err != nil {
			return nil, err
		}
	}
	switch {
	case member != nil && channel != nil:
		clash := newPathClashError(n, param, variable, tail)
		if holder != "" && param == nil {
			clash = &pathClashError{Path: path, Variable: holder}
		}
		return nil, codes.PathClash.Mark(clash)
	case member != nil:
		if module != nil && !opts.suppressUsage {
			module.Used = true
		}
		if module != nil {
			return s.importedName(ctx, member, opts)
		}
		return member, nil
	case channel != nil:
		return channel, nil
	case memberErr != nil:
		return nil, memberErr
	}
	return nil, s.undefinedPathError(ctx, n, module)
}

// importedName returns member, a member of an imported module. When member is a name
// for a channel, it has the type that the resolver of s gives the channel, since a
// module and a program that imports it can read one channel in two units.
func (s *Symbol) importedName(
	ctx context.Context,
	member *Symbol,
	opts resolveOpts,
) (*Symbol, error) {
	if !member.namesChannel() {
		return member, nil
	}
	root := s.Root()
	if name, ok := root.importedNames[member]; ok {
		return name, nil
	}
	channel, err := s.findChannel(
		ctx,
		channelLookup{key: uint32(*member.SourceID), byKey: true},
		resolveOpts{},
	)
	if err != nil {
		return nil, err
	}
	name := member
	if channel != nil && !types.Equal(channel.Type, member.Type) {
		own := *member
		own.Type = channel.Type
		own.Type.ChanDirection = member.Type.ChanDirection
		name = &own
	}
	// Such a lookup comes from an editor request, and two of them can run at once.
	if opts.suppressUsage {
		return name, nil
	}
	if root.importedNames == nil {
		root.importedNames = make(map[*Symbol]*Symbol)
	}
	root.importedNames[member] = name
	return name, nil
}

// namesChannel reports whether s is a name that a declaration gives a channel, and no
// field of a struct.
func (s *Symbol) namesChannel() bool {
	return s.Type.Kind == types.KindChan && s.SourceID != nil && !s.IsField()
}

// SameExports reports whether a program that imports a module reads each name that the
// module exports in the same type from a and from b, the roots of two analyses of the
// module. A name for a channel is the same in both, because the program reads the
// channel in its own unit.
func SameExports(a, b *Symbol) bool {
	return !slices.ContainsFunc(a.Children(), func(s *Symbol) bool {
		if !s.Exported || s.namesChannel() {
			return false
		}
		other := b.FindChild(s.Name)
		return other == nil || !types.Equal(s.Type, other.Type)
	})
}

// undefinedPathError returns the error for the dotted name n, which names no symbol and
// no channel. module is the module that the head of n names, or nil.
func (s *Symbol) undefinedPathError(
	ctx context.Context,
	n parser.Name,
	module *Symbol,
) error {
	if module == nil && s.IsAmbientModule(n.Head) {
		// The hint names the import that the module needs.
		return codes.SymbolUndefined.Mark(
			&UndefinedSymbolError{ctx: ctx, Name: n.String(), scope: s},
		)
	}
	return codes.ChannelUndefined.Mark(&UndefinedSymbolError{
		ctx:     ctx,
		Name:    n.String(),
		scope:   s,
		channel: true,
		keyword: n.KeywordSegment(),
		before:  n.Before,
	})
}

// structField returns the struct variable that starts n and the variable of its field.
func (s *Symbol) structField(
	ctx context.Context,
	n parser.Name,
) (holder string, field *Symbol, err error) {
	if variable := s.findDeclared(n.Head, (*Symbol).HoldsStruct); variable != nil {
		if field = variable.Field(n.Tail); field == nil {
			err = codes.SymbolUndefined.Mark(
				&noFieldError{Struct: variable.Struct.Name, Field: n.Tail},
			)
		}
		return n.Head, field, err
	}
	module := s.findModule(n.Head)
	name, rest, dotted := strings.Cut(n.Tail, ".")
	if module == nil || module.Target == nil || !dotted {
		return "", nil, nil
	}
	variable := module.Target.FindChild(name)
	if variable == nil || !variable.HoldsStruct() {
		return "", nil, nil
	}
	holder = n.Head + "." + name
	if variable.Field(rest) == nil {
		return holder, nil, codes.SymbolUndefined.Mark(
			&noFieldError{Struct: variable.Struct.Name, Field: rest},
		)
	}
	field, err = module.Resolve(ctx, FieldName(name, rest))
	return holder, field, err
}

// newPathClashError returns the error of n, a name of both a channel and a member of
// param, of variable at tail, or of a module when both are nil.
func newPathClashError(
	n parser.Name,
	param,
	variable *Symbol,
	tail string,
) *pathClashError {
	clash := &pathClashError{Path: n.String()}
	switch {
	case param != nil:
		clash.Parameter = n.Head
	case variable != nil:
		clash.Variable = strings.TrimSuffix(clash.Path, "."+tail)
	default:
		clash.Module = n.Head
	}
	return clash
}

// findModule returns the import alias that name refers to from s. Only an import makes
// a name a module.
func (s *Symbol) findModule(name string) *Symbol {
	return s.findDeclared(name, func(c *Symbol) bool {
		return c.Kind == KindModuleAlias
	})
}

// findDeclared returns the symbol named name that accepts takes, in s or an ancestor.
func (s *Symbol) findDeclared(name string, accepts func(*Symbol) bool) *Symbol {
	for scope := s; scope != nil; scope = scope.Parent {
		for _, child := range scope.children {
			if child.Name == name && accepts(child) {
				return child
			}
		}
		if r, ok := scope.globalResolver.(scopeResolver); ok {
			if found := r.scope.findDeclared(name, accepts); found != nil {
				return found
			}
		}
	}
	return nil
}

// bodyCopy returns the variable named name that names a copy of a body, or nil.
func (s *Symbol) bodyCopy(name string) *Symbol {
	return s.findDeclared(name, (*Symbol).NamesBodyCopy)
}

// BodyInput returns the stage or sequence parameter that the head of n names, or nil.
func (s *Symbol) BodyInput(n parser.Name) *Symbol {
	if n.Quoted {
		return nil
	}
	named := s.findDeclared(n.Head, func(c *Symbol) bool {
		return c.CopyOrigin().IsBodyInput()
	})
	if named == nil {
		return nil
	}
	return named.CopyOrigin()
}

// CopyVariable returns the variable of a copy of a body that starts n, and the rest.
func (s *Symbol) CopyVariable(
	ctx context.Context,
	n parser.Name,
	options ...ResolveOption,
) (*Symbol, string, error) {
	var opts resolveOpts
	for _, o := range options {
		o(&opts)
	}
	return s.copyVariable(ctx, n, opts)
}

func (s *Symbol) copyVariable(
	ctx context.Context,
	n parser.Name,
	opts resolveOpts,
) (*Symbol, string, error) {
	if n.Quoted {
		return nil, "", nil
	}
	if variable := s.bodyCopy(n.Head); variable != nil {
		return variable.CopyOrigin(), n.Tail, nil
	}
	module := s.findModule(n.Head)
	if module == nil || module.Target == nil || n.Tail == "" {
		return nil, "", nil
	}
	name, path, _ := strings.Cut(n.Tail, ".")
	if member := module.Target.FindChild(name); member == nil ||
		!member.NamesBodyCopy() {
		return nil, "", nil
	}
	variable, err := module.Resolve(ctx, name)
	if err != nil {
		return variable, path, err
	}
	if !opts.suppressUsage {
		module.Used = true
	}
	return variable.CopyOrigin(), path, nil
}

// BodyMembers returns the members that the body s holds.
func (s *Symbol) BodyMembers() []*Symbol {
	return lo.Filter(
		s.children,
		func(c *Symbol, _ int) bool { return c.isBodyMember() },
	)
}

// isBodyMember reports whether s is a named stage or sequence or a variable that names
// a copy of one.
func (s *Symbol) isBodyMember() bool { return s.isNamedBody() || s.NamesBodyCopy() }

// bodyMember returns the member called name of the body that s is or names, or nil.
func (s *Symbol) bodyMember(name string) *Symbol {
	if s.NamesBodyCopy() {
		s = s.CopyOrigin().Target
	}
	return s.findChild(
		func(c *Symbol) bool { return c.Name == name && c.isBodyMember() },
	)
}

// BodyMember returns the member at the dotted path under s, or nil.
func (s *Symbol) BodyMember(path string) *Symbol {
	for segment := range strings.SplitSeq(path, ".") {
		if s = s.bodyMember(segment); s == nil {
			return nil
		}
	}
	return s
}

// StageHolder returns the first stage that path goes into under s and the path to it.
func (s *Symbol) StageHolder(path string) (*Symbol, string) {
	if path == "" || s.BodyMember(path) == nil {
		return nil, ""
	}
	var to []string
	for segment := range strings.SplitSeq(path, ".") {
		if s.NamesBodyCopy() {
			s = s.CopyOrigin().Target
		}
		if s.Kind == KindStage {
			return s, strings.Join(to, ".")
		}
		s = s.bodyMember(segment)
		to = append(to, segment)
	}
	return nil, ""
}

// ResolveChannelKey finds the channel with key that s or an ancestor holds, or that a
// global resolver gives.
func (s *Symbol) ResolveChannelKey(ctx context.Context, key uint32) (*Symbol, error) {
	sym, err := s.findChannel(ctx, channelLookup{key: key, byKey: true}, resolveOpts{})
	if sym != nil || err != nil {
		return sym, err
	}
	return nil, codes.ChannelUndefined.Mark(&UndefinedSymbolError{
		ctx:     ctx,
		Name:    strconv.FormatUint(uint64(key), 10),
		scope:   s,
		channel: true,
	})
}

// ChannelKey returns the key of the channel that s is, or that s is an alias of. It
// reports false when s is neither.
func (s *Symbol) ChannelKey(ctx context.Context) (uint32, bool, error) {
	if s.Kind == KindChannel {
		return uint32(s.ID), true, nil
	}
	if s.SourceID == nil {
		return 0, false, nil
	}
	// The source can also be a variable that holds a calculation.
	key := uint32(*s.SourceID)
	channel, err := s.findChannel(
		ctx,
		channelLookup{key: key, byKey: true},
		resolveOpts{},
	)
	if channel == nil || err != nil {
		return 0, false, err
	}
	return key, true, nil
}

// resolveMember finds the member of module s that the caller may see.
func (s *Symbol) resolveMember(
	ctx context.Context,
	name string,
	opts resolveOpts,
) (*Symbol, error) {
	child, exported := s.member(name, opts)
	if child == nil {
		return nil, codes.SymbolUndefined.Mark(
			&UndefinedSymbolError{ctx: ctx, Name: name, scope: s},
		)
	}
	if !exported {
		return nil, codes.NotExported.Mark(
			&notExportedError{Name: name, Module: s.Name},
		)
	}
	return child, nil
}

// member returns the member name of module s, or nil when the caller cannot see one,
// and whether s exports it to the caller.
func (s *Symbol) member(name string, opts resolveOpts) (*Symbol, bool) {
	child := s.FindChild(name)
	if child == nil || (!opts.includeInternal && child.Internal) {
		return nil, false
	}
	return child, opts.includeInternal || !s.UserDefined || child.Exported
}

// ChannelText returns the text that names the channel at path at s: path as it is, or
// in single quotes when Arc does not read it there as the channel. The path must not be
// empty.
func (s *Symbol) ChannelText(path string) string {
	return parser.ChannelText(path, s.Captures)
}

// Captures reports whether a symbol that is not a channel takes text at s, so that Arc
// does not read text there as a channel. A bare name is taken by a symbol that s or a
// scope above it declares, by an ambient symbol, or by an import alias. A dotted name
// is taken by a member of an imported module, by a member of the body that a variable
// names, by a field of a struct that a variable holds, or by a parameter that takes a
// stage or a sequence. Captures consults no channel resolver.
func (s *Symbol) Captures(text string) bool {
	head, tail, dotted := strings.Cut(text, ".")
	if !dotted {
		sym := s.lexical(text)
		return sym != nil && sym.Kind != KindChannel
	}
	if s.BodyInput(parser.Name{Head: head, Tail: tail}) != nil {
		return true
	}
	if variable := s.bodyCopy(head); variable != nil {
		return variable.CopyOrigin().Target.BodyMember(tail) != nil
	}
	if variable := s.findDeclared(head, (*Symbol).HoldsStruct); variable != nil {
		return variable.Field(tail) != nil
	}
	alias := s.findModule(head)
	if alias == nil || alias.Target == nil {
		return false
	}
	name, path, nested := strings.Cut(tail, ".")
	member, exported := alias.Target.member(name, resolveOpts{})
	if member == nil || !exported {
		return false
	}
	if nested && member.HoldsStruct() {
		field, exported := alias.Target.member(FieldName(name, path), resolveOpts{})
		return field != nil && exported
	}
	return !nested ||
		(member.NamesBodyCopy() && member.CopyOrigin().Target.BodyMember(path) != nil)
}

// lexical returns the symbol that name resolves to at s through declared and ambient
// scopes alone, or nil when none holds it.
func (s *Symbol) lexical(name string) *Symbol {
	for scope := s; scope != nil; scope = scope.Parent {
		child := scope.FindChild(name)
		if child != nil && !child.Internal && child.Kind != KindModule {
			return child
		}
		if r, ok := scope.globalResolver.(scopeResolver); ok {
			if sym := r.scope.lexical(name); sym != nil {
				return sym
			}
		}
	}
	return nil
}

// channelLookup is one lookup of a channel: by key, or else by path.
type channelLookup struct {
	path  string
	key   uint32
	byKey bool
}

func (l channelLookup) matches(sym *Symbol) bool {
	if l.byKey {
		return uint32(sym.ID) == l.key
	}
	return sym.Name == l.path
}

func (l channelLookup) resolve(ctx context.Context, r Resolver) (*Symbol, error) {
	if l.byKey {
		return r.ResolveKey(ctx, l.key)
	}
	return r.Resolve(ctx, l.path)
}

// findChannel returns the channel that l matches in s or its ancestors: a channel
// child, or one that a global resolver gives. It returns no symbol and no error when
// none matches.
func (s *Symbol) findChannel(
	ctx context.Context,
	l channelLookup,
	opts resolveOpts,
) (*Symbol, error) {
	for scope := s; scope != nil; scope = scope.Parent {
		for _, child := range scope.children {
			if child.Kind == KindChannel && l.matches(child) {
				return child, nil
			}
		}
		switch r := scope.globalResolver.(type) {
		case nil:
		case scopeResolver:
			// The scope of the resolver can hold a variable of the same name, so the
			// walk goes on through its channels only.
			if sym, err := r.scope.findChannel(ctx, l, opts); sym != nil || err != nil {
				return sym, err
			}
		default:
			sym, err := l.resolve(ctx, r)
			if err != nil && !isUndefined(err) {
				return nil, err
			}
			if err == nil && sym.Kind == KindChannel &&
				(opts.includeInternal || !sym.Internal) {
				if !l.byKey {
					scope.recordChannel(l.path, sym, opts)
				}
				return sym, nil
			}
		}
	}
	return nil, nil
}

func (s *Symbol) resolveLexical(
	ctx context.Context,
	name string,
	opts resolveOpts,
	origin *Symbol,
) (*Symbol, error) {
	if child := s.FindChild(name); child != nil &&
		(opts.includeInternal || (!child.Internal && child.Kind != KindModule)) {
		if child.Kind == KindModuleAlias && !opts.suppressUsage {
			child.Used = true
		}
		// A second name for a parameter is the parameter.
		if !opts.declared && child.Origin != nil && child.Origin.IsBodyInput() {
			return child.Origin, nil
		}
		return child, nil
	}
	if sym, err := s.resolveGlobal(ctx, name, opts, origin); sym != nil || err != nil {
		return sym, err
	}
	if s.Parent != nil {
		return s.Parent.resolveLexical(ctx, name, opts, origin)
	}
	return nil, codes.SymbolUndefined.Mark(
		&UndefinedSymbolError{ctx: ctx, Name: name, scope: origin},
	)
}

// resolveGlobal returns the symbol that the global resolver of s gives for name, or nil
// when it gives none.
func (s *Symbol) resolveGlobal(
	ctx context.Context,
	name string,
	opts resolveOpts,
	origin *Symbol,
) (*Symbol, error) {
	var (
		sym    *Symbol
		err    error
		scoped bool
	)
	switch r := s.globalResolver.(type) {
	case nil:
		return nil, nil
	case scopeResolver:
		scoped = true
		sym, err = r.scope.resolve(ctx, name, opts, origin)
	default:
		if opts.excludeGlobals {
			return nil, nil
		}
		sym, err = r.Resolve(ctx, name)
	}
	if isUndefined(err) || (err == nil && sym.Internal && !opts.includeInternal) {
		return nil, nil
	}
	if err == nil && !scoped {
		s.recordChannel(name, sym, opts)
	}
	return sym, err
}

// recordChannel records that a lookup of name got sym from the global resolver of s,
// when sym is a channel and the lookup tracks usage.
func (s *Symbol) recordChannel(name string, sym *Symbol, opts resolveOpts) {
	if opts.suppressUsage || sym.Kind != KindChannel {
		return
	}
	if s.resolvedChannels == nil {
		s.resolvedChannels = make(map[string]uint32)
	}
	s.resolvedChannels[name] = uint32(sym.ID)
}

// ResolvedChannels returns the key of each channel that a lookup got from the global
// resolver of the root of s, by the name or path that the lookup read. A lookup with
// WithoutUsageTracking leaves no record, and neither does a lookup by key. The result
// is nil when no lookup got a channel.
func (s *Symbol) ResolvedChannels() map[string]uint32 {
	return maps.Clone(s.Root().resolvedChannels)
}

// Search returns symbols matching the given prefix or fuzzy term using the
// same traversal order as Resolve.
func (s *Symbol) Search(ctx context.Context, term string) ([]*Symbol, error) {
	return s.search(ctx, term, keepAll), nil
}

func keepAll(*Symbol) bool { return true }

func isChannel(s *Symbol) bool { return s.Kind == KindChannel }

func isNotChannel(s *Symbol) bool { return s.Kind != KindChannel }

// search is Search over the symbols that keep accepts, so a symbol that keep refuses
// never hides another of its name.
func (s *Symbol) search(
	ctx context.Context,
	term string,
	keep func(*Symbol) bool,
) []*Symbol {
	seen := make(set.Set[string])
	var results []*Symbol
	add := func(sym *Symbol) {
		if !seen.Contains(sym.Name) {
			results = append(results, sym)
			seen.Add(sym.Name)
		}
	}
	for _, child := range s.children {
		if !child.Internal && child.Name != "" && keep(child) &&
			matchesSearch(child.Name, term) {
			add(child)
		}
	}
	for _, sym := range s.globalMatches(ctx, term, keep) {
		add(sym)
	}
	if s.Parent != nil {
		for _, sym := range s.Parent.search(ctx, term, keep) {
			add(sym)
		}
	}
	return results
}

// globalMatches returns the symbols that the global resolver of s finds for term and
// keep accepts, and none when the search fails.
func (s *Symbol) globalMatches(
	ctx context.Context,
	term string,
	keep func(*Symbol) bool,
) []*Symbol {
	if s.globalResolver == nil {
		return nil
	}
	var (
		matches []*Symbol
		err     error
	)
	if r, ok := s.globalResolver.(scopeResolver); ok {
		matches = r.scope.search(ctx, term, keep)
	} else {
		matches, err = s.globalResolver.Search(ctx, term)
	}
	if err != nil {
		return nil
	}
	return lo.Filter(matches, func(sym *Symbol, _ int) bool {
		return !sym.Internal && keep(sym)
	})
}

func matchesSearch(name, term string) bool {
	if strings.HasPrefix(name, term) {
		return true
	}
	return len(term) > 2 && compare.LevenshteinDistance(name, term) <= 2
}

// ClosestAncestorOfKind walks up the parent chain (including s itself) and
// returns the nearest symbol with the given Kind. Returns query.ErrNotFound
// when no such ancestor exists.
func (s *Symbol) ClosestAncestorOfKind(kind Kind) (*Symbol, error) {
	if s.Kind == kind {
		return s, nil
	}
	if s.Parent == nil {
		return nil, errors.Wrap(query.ErrNotFound, "undefined symbol")
	}
	return s.Parent.ClosestAncestorOfKind(kind)
}

// ResolveInputChannel replaces an internal input param ID with the actual
// channel ID. For user-defined functions, the analyzer populates fnSym.Channels
// with internal param IDs when processing the function body, so we replace
// those with actual channel IDs. For built-in functions, fnSym has no children
// or channels, so we fall back to adding the channel to Read.
func ResolveInputChannel(
	c *types.Channels,
	fnSym *Symbol,
	paramName string,
	channelKey uint32,
	channelName string,
) {
	replaced := false
	if inputParamSym := fnSym.FindChild(paramName); inputParamSym != nil {
		inputParamID := uint32(inputParamSym.ID)
		if _, ok := fnSym.Channels.Write[inputParamID]; ok {
			delete(c.Write, inputParamID)
			c.Write[channelKey] = channelName
			replaced = true
		}
		if _, ok := fnSym.Channels.Read[inputParamID]; ok {
			delete(c.Read, inputParamID)
			c.Read[channelKey] = channelName
			replaced = true
		}
	}
	if !replaced {
		dir := types.ChanDirectionRead
		param, ok := fnSym.Type.Inputs.Get(paramName)
		if ok && param.Type.ChanDirection.IsSet() {
			dir = param.Type.ChanDirection
		}
		if dir.IsRead() {
			c.Read[channelKey] = channelName
		}
		if dir.IsWrite() {
			c.Write[channelKey] = channelName
		}
	}
}

// String returns a human-readable string representation of the symbol tree.
func (s *Symbol) String() string { return s.stringWithIndent("") }

func (s *Symbol) stringWithIndent(indent string) string {
	builder := strings.Builder{}
	if s.Name != "" {
		builder.WriteString(indent)
		builder.WriteString("name: ")
		builder.WriteString(s.Name)
		builder.WriteString("\n")
	}
	builder.WriteString(indent)
	builder.WriteString("kind: ")
	builder.WriteString(s.Kind.String())
	builder.WriteString("\n")
	if s.Type.Kind != types.KindInvalid {
		builder.WriteString(indent)
		builder.WriteString("type: ")
		builder.WriteString(s.Type.String())
		builder.WriteString("\n")
	}
	if len(s.children) > 0 {
		builder.WriteString(indent)
		builder.WriteString("children: \n")
		childIndent := indent + "  "
		for _, child := range s.children {
			builder.WriteString(child.stringWithIndent(childIndent))
			builder.WriteString(childIndent)
			builder.WriteString("---\n")
		}
	}
	return builder.String()
}
