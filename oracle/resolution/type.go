// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package resolution

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/x/set"
)

type Type struct {
	Domains       map[string]Domain
	Form          TypeForm
	AST           any
	Name          string
	Namespace     string
	QualifiedName string
	FilePath      string
	// Synthetic marks analyzer-fabricated types (inline union variant payloads) that
	// resolve like any other type but are excluded from standalone code generation.
	Synthetic bool
	// Filter is the filter definition the type was declared as, or nil. Form holds
	// the struct the definition expands into.
	Filter *Filter
}

// RetrieveKey returns the key type that a `@retrieve key` expression declares on typ,
// whose key is computed instead of stored in a field.
func RetrieveKey(typ Type) (TypeRef, bool) {
	dom, ok := typ.Domains["retrieve"]
	if !ok {
		return TypeRef{}, false
	}
	expr, ok := dom.Expressions.Find("key")
	if !ok || len(expr.Values) == 0 {
		return TypeRef{}, false
	}
	name := expr.Values[0].StringValue
	if !strings.Contains(name, ".") && !IsPrimitive(name) {
		name = typ.Namespace + "." + name
	}
	return TypeRef{Name: name}, true
}

// RemovedMembers returns the members that `@removed` expressions on the enum typ name,
// each mapped to the keys of the Core migrations that delete its stored values. A
// removed member no longer exists, but data that a release stored may still hold it.
func RemovedMembers(typ Type) map[string][]string {
	dom, ok := typ.Domains["removed"]
	if !ok {
		return nil
	}
	removed := make(map[string][]string, len(dom.Expressions))
	for _, expr := range dom.Expressions {
		keys := make([]string, len(expr.Values))
		for i, v := range expr.Values {
			keys[i] = v.StringValue
		}
		removed[expr.Name] = keys
	}
	return removed
}

// DropsUnknown reports whether typ is an enum with `@unknown drop`. A reader of an
// array of such an enum drops each value that no member has, so a newer writer can add
// a member that an older reader does not know.
func DropsUnknown(typ Type) bool {
	_, ok := typ.Domains["unknown"].Expressions.Find("drop")
	return ok
}

// DropUnknownElem returns the element enum of ref when ref is a list written as T[] and
// the enum drops unknown values.
func DropUnknownElem(ref TypeRef, table *Table) (Type, bool) {
	if ref.Name != "Array" || ref.ArraySize != nil || len(ref.TypeArgs) != 1 {
		return Type{}, false
	}
	elem, _, ok := Dealias(ref.TypeArgs[0], table)
	if !ok || !DropsUnknown(elem) {
		return Type{}, false
	}
	return elem, true
}

// RetrieveNoun returns the noun that a `@retrieve noun` expression declares on typ.
// Generated field names and docs use it and its plural in place of the type name.
func RetrieveNoun(typ Type) (string, bool) {
	expr, ok := typ.Domains["retrieve"].Expressions.Find("noun")
	if !ok || len(expr.Values) == 0 {
		return "", false
	}
	return expr.Values[0].StringValue, true
}

// FilterNamespace is the namespace of the operator types that a filter's bare lines
// expand to.
const FilterNamespace = "filter"

// The qualified names of the operator types that a filter's bare lines expand to.
const (
	OperatorSet      = FilterNamespace + ".Set"
	OperatorOrdered  = FilterNamespace + ".Ordered"
	OperatorContains = FilterNamespace + ".Contains"
	OperatorString   = FilterNamespace + ".String"
	OperatorBool     = FilterNamespace + ".Bool"
)

// IsOperator reports whether ref names an operator type, such as OperatorBool. A typed
// line of an operator type reads as a bare line, with a hand-written matcher.
func IsOperator(ref TypeRef) bool {
	_, ok := operatorMembers[ref.Name]
	return ok
}

var operatorMembers = map[string][]string{
	OperatorSet:      {"eq", "in"},
	OperatorOrdered:  {"eq", "in", "gt", "gte", "lt", "lte"},
	OperatorContains: {"any"},
	OperatorString: {
		"eq",
		"in",
		"contains",
		"starts_with",
		"regex",
		"case_insensitive",
	},
	OperatorBool: {"eq"},
}

// OperatorMembers returns the members that the interpreters of the operator type op
// check, where op is a qualified name such as OperatorSet. It returns false when op is
// not an operator type.
func OperatorMembers(op string) ([]string, bool) {
	members, ok := operatorMembers[op]
	return members, ok
}

// InFilterRequest reports whether typ is part of a filter request: a filter, the
// request derived from one, or an operator type of the filter schema. Clients decode
// these strictly, since a tree matched with an unknown key ignores the key.
func InFilterRequest(typ Type, table *Table) bool {
	if typ.Filter != nil || typ.Namespace == FilterNamespace {
		return true
	}
	return slices.ContainsFunc(table.StructTypes(), func(t Type) bool {
		return t.Filter != nil && t.Filter.Request == typ.QualifiedName
	})
}

// handleText is the qualified name of the type under each handle type
// (schemas/x/handle.oracle).
const handleText = "handle.Text"

// IsHandle reports whether ref is a handle: handle.Text, or a type over it at any
// depth. Two handles that differ only in case are one, so generated code compares them
// without their case.
func IsHandle(ref TypeRef, table *Table) bool {
	typ, ok := ref.Resolve(table)
	if !ok {
		return false
	}
	if typ.QualifiedName == handleText {
		return true
	}
	switch form := typ.Form.(type) {
	case DistinctForm:
		return IsHandle(form.Base, table)
	case AliasForm:
		return IsHandle(form.Target, table)
	}
	return false
}

// Filter is a filter definition: the lines a filter tree over Target can set.
type Filter struct {
	// Target is the struct or union the filter selects.
	Target TypeRef
	// Lines are the lines as declared. A bare line has no type and names a field of the
	// target. A typed line names a hand-written matcher that takes its type, or the
	// values of its type when the type is an operator type.
	Lines []Field
	// Request and Response are the qualified names of the derived retrieve request and
	// response, or empty when the analyzer derived none.
	Request, Response string
}

// Actions returns the actions of a struct or union type, and nil for any other form.
func (t Type) Actions() []Action {
	switch form := t.Form.(type) {
	case StructForm:
		return form.Actions
	case UnionForm:
		return form.Actions
	}
	return nil
}

type TypeForm interface {
	typeForm()
}

// MustForm returns the form of t as an F. It panics if t has another form, which is a
// caller bug: callers only ask for the form they selected t by.
func MustForm[F TypeForm](t Type) F {
	form, ok := t.Form.(F)
	if !ok {
		panic(fmt.Sprintf("%s is a %T, not a %T", t.QualifiedName, t.Form, form))
	}
	return form
}

type StructForm struct {
	Fields        []Field
	Actions       []Action
	TypeParams    []TypeParam
	Extends       []TypeRef
	OmittedFields []string
	IsRecursive   bool
}

func (StructForm) typeForm() {}

func (f StructForm) IsGeneric() bool { return len(f.TypeParams) > 0 }

func (f StructForm) Field(name string) (Field, bool) {
	return lo.Find(f.Fields, func(fld Field) bool { return fld.Name == name })
}

func (f StructForm) isFieldOmitted(name string) bool {
	return lo.Contains(f.OmittedFields, name)
}

type EnumForm struct {
	// Values are the enum's members, fully resolved. For an extending enum the analyzer
	// expands this to the union of the parents' members plus any members declared in
	// the enum's own body. For a narrowing enum it holds the superset's members that
	// the body names, in body order, or for an exclusion the superset's members that
	// the body does not name, in superset order.
	Values []EnumValue
	// Declared holds the members the enum's own body declares, set only when the
	// enum extends or narrows. Only a renderer writing the declaration back wants it.
	Declared []EnumValue
	// IsIntEnum reports whether members carry integer (vs string) values. An extending
	// or narrowing enum matches the kind of the enums it derives from.
	IsIntEnum bool
	// Extends names the enums this enum is the union of. Empty for a plain
	// (non-extending) enum.
	Extends []TypeRef
	// Superset names the enum this enum narrows. The zero TypeRef means the enum
	// does not narrow one.
	Superset TypeRef
	// Exclusion is true when a narrowing enum's body names the superset members to
	// leave out, instead of the members to keep.
	Exclusion bool
}

func (EnumForm) typeForm() {}

// Narrows reports whether the enum keeps a subset of another enum's members.
func (f EnumForm) Narrows() bool { return f.Superset.Name != "" }

// IntBase returns the name of the smallest integer primitive that holds every member
// of an integer enum: unsigned, unless a member is negative. It returns "uint8" for an
// enum with no members.
func (f EnumForm) IntBase() string {
	var low, high int64
	for _, v := range f.Values {
		low, high = min(low, v.IntValue()), max(high, v.IntValue())
	}
	if low < 0 {
		switch {
		case low >= math.MinInt8 && high <= math.MaxInt8:
			return "int8"
		case low >= math.MinInt16 && high <= math.MaxInt16:
			return "int16"
		case low >= math.MinInt32 && high <= math.MaxInt32:
			return "int32"
		}
		return "int64"
	}
	switch {
	case high <= math.MaxUint8:
		return "uint8"
	case high <= math.MaxUint16:
		return "uint16"
	case high <= math.MaxUint32:
		return "uint32"
	}
	return "uint64"
}

// ZeroMember returns the integer enum member whose value is 0, the zero value of the
// enum's type in every language. It returns false for a string enum and for an integer
// enum with no member of 0.
func (f EnumForm) ZeroMember() (EnumValue, bool) {
	if !f.IsIntEnum {
		return EnumValue{}, false
	}
	return lo.Find(f.Values, func(v EnumValue) bool { return v.IntValue() == 0 })
}

// UnionForm describes a discriminated union: a closed set of struct variants
// distinguished by the string value of a single shared discriminator field. All
// variants share an optional set of base fields contributed by Extends.
//
// The discriminator field is owned by the union declaration and must not be declared by
// any variant struct or by any base in Extends. Plugins read Discriminator and the
// per-variant Name to emit the discriminator field in their target language (Zod
// literal, Go tagged field, Pydantic Literal, etc.).
type UnionForm struct {
	// Discriminator is the JSON field name whose string value selects a variant.
	Discriminator string
	// Enum names the declared enum the discriminator borrows its type from. Its
	// members are the variant names, so plugins emit no discriminator type of their
	// own. The zero TypeRef means the union generates one.
	Enum TypeRef
	// Variants lists every concrete shape the union admits, in declaration order.
	Variants []UnionVariant
	// Declared holds the variants the union's own body declares, set only when
	// Included is non-empty. Only a renderer writing the declaration back wants it.
	Declared []UnionVariant
	// Extends names struct types whose fields are shared across all variants. Resolved
	// later by the analyzer; struct-form is validated there.
	Extends []TypeRef
	// Included names the unions this union takes the variants of. The analyzer
	// moves them out of Extends, which readers take as struct bases.
	Included []TypeRef
	// Actions are the wire mutations declared in the union body.
	Actions []Action
}

func (UnionForm) typeForm() {}

// BorrowsEnum reports whether the discriminator takes its type from a declared enum.
func (f UnionForm) BorrowsEnum() bool { return f.Enum.Name != "" }

func (f UnionForm) Variant(name string) (UnionVariant, bool) {
	return lo.Find(f.Variants, func(v UnionVariant) bool { return v.Name == name })
}

// UnionVariant is one concrete shape inside a UnionForm. Name is both the variant's
// identifier in source and the string the discriminator field takes in JSON. Type
// references the variant's payload struct.
type UnionVariant struct {
	AST     any
	Domains map[string]Domain
	Name    string
	Type    TypeRef
	// Inline reports that the payload was declared inline in the union body. Type then
	// references a Synthetic struct whose fields generators flatten into the variant
	// member instead of embedding a named payload type.
	Inline bool
}

type DistinctForm struct {
	Base       TypeRef
	TypeParams []TypeParam
}

func (DistinctForm) typeForm() {}

type AliasForm struct {
	Target     TypeRef
	TypeParams []TypeParam
}

func (AliasForm) typeForm() {}

func (f AliasForm) IsGeneric() bool { return len(f.TypeParams) > 0 }

type PrimitiveForm struct {
	Name string
}

func (PrimitiveForm) typeForm() {}

type BuiltinGenericForm struct {
	Name  string
	Arity int
}

func (BuiltinGenericForm) typeForm() {}

// Action is a named typed mutation declared inside a struct body. The struct's
// generated codec includes a discriminated-union envelope that dispatches by
// Name; per-action handlers live in hand-written sibling files.
type Action struct {
	AST     any
	Domains map[string]Domain
	Name    string
	Fields  []Field
	// Extends names struct types whose fields are flattened into the action's payload.
	// The analyzer resolves these and prepends the inherited fields to Fields, so by
	// code-generation time Fields already holds the unified list.
	Extends []TypeRef
	// Inherited is the number of leading Fields that the analyzer copied from Extends.
	Inherited int
	// Alias names the struct that an `action Name = Struct` declaration uses as its
	// payload. Fields is then empty, and the analyzer copies the struct's doc into
	// Domains when the action declares no doc of its own. The zero TypeRef means the
	// action declares its own payload.
	Alias TypeRef
}

// IsAlias reports whether the action uses an existing struct as its payload.
func (a Action) IsAlias() bool { return a.Alias.Name != "" }

type Field struct {
	AST     any
	Domains map[string]Domain
	Name    string
	Type    TypeRef
	// Default is the field's default value, declared inline as `name type = value`.
	// It is nil when the field has no default.
	Default *ExpressionValue
	// Optional reports whether the field is optional, declared with a trailing `?`
	// on the field. An optional field admits an explicit absence (a Go pointer, a
	// TypeScript `.optional()`, a Python `| None`, a C++ `std::optional`, a proto3
	// `optional`) that round-trips faithfully rather than collapsing to the zero
	// value.
	Optional bool
	// OmittedDomains names domains to drop from the inherited parent field during
	// override resolution, declared with the `-@domain` syntax.
	OmittedDomains []string
}

// HasType reports whether the field declares a type. It is false only for a partial
// override in an extending struct: a field that names an inherited field and omits its
// type to inherit the parent's type, optionality, and (unless the override sets its
// own) default.
func (f Field) HasType() bool {
	return f.Type.Name != "" || f.Type.TypeParam != nil
}

type EnumValue struct {
	Domains map[string]Domain
	Value   any
	Name    string
}

func (v EnumValue) StringValue() string {
	if s, ok := v.Value.(string); ok {
		return s
	}
	return ""
}

func (v EnumValue) IntValue() int64 {
	if i, ok := v.Value.(int64); ok {
		return i
	}
	return 0
}

type TypeRef struct {
	TypeParam *TypeParam
	ArraySize *int64
	Name      string
	TypeArgs  []TypeRef
}

func (r TypeRef) IsTypeParam() bool {
	return r.TypeParam != nil
}

func (r TypeRef) Resolve(table *Table) (Type, bool) {
	return table.Get(r.Name)
}

// Dealias follows ref through alias declarations to the type it stands for, and returns
// that type with the reference to it. A generic alias's type arguments carry over to
// the target. A distinct type is not an alias, so the walk stops there. ok is false
// when ref is a bare type parameter, or when ref or an alias target does not resolve or
// forms a cycle.
func Dealias(ref TypeRef, table *Table) (Type, TypeRef, bool) {
	visited := make(set.Set[string])
	for {
		if ref.IsTypeParam() || visited.Contains(ref.Name) {
			return Type{}, TypeRef{}, false
		}
		visited.Add(ref.Name)
		resolved, ok := ref.Resolve(table)
		if !ok {
			return Type{}, TypeRef{}, false
		}
		form, isAlias := resolved.Form.(AliasForm)
		if !isAlias {
			return resolved, ref, true
		}
		ref = SubstituteTypeRef(form.Target, TypeArgMap(form.TypeParams, ref.TypeArgs))
	}
}

// IsDistinct reports whether ref, or the type its aliases stand for, is a distinct
// type. Primitives and references the table cannot resolve are not distinct.
func IsDistinct(ref TypeRef, table *Table) bool {
	resolved, _, ok := Dealias(ref, table)
	if !ok {
		return false
	}
	_, isDistinct := resolved.Form.(DistinctForm)
	return isDistinct
}

// RefersTo reports whether ref directly or transitively references a type identified by
// targetQualifiedName. The search follows type arguments, struct field types and
// extends bases, union bases and variant payloads, alias targets, and distinct bases,
// so mutual-recursion cycles (A → B → A) are detected, not just direct self-reference
// (A → A). A visited set prevents infinite loops on non-target cycles.
//
// This is the shared primitive behind the analyzer's IsRecursive detection and the C++
// plugin's decision between std::optional<T> and x::mem::indirect<T> for optional
// fields.
func RefersTo(ref TypeRef, targetQualifiedName string, table *Table) bool {
	return refersTo(ref, targetQualifiedName, table, set.New[string]())
}

func refersTo(
	ref TypeRef,
	targetQN string,
	table *Table,
	visited set.Set[string],
) bool {
	if ref.Name == targetQN {
		return true
	}
	if anyRefersTo(ref.TypeArgs, targetQN, table, visited) {
		return true
	}
	if visited.Contains(ref.Name) {
		return false
	}
	visited.Add(ref.Name)
	resolved, ok := table.Get(ref.Name)
	if !ok {
		return false
	}
	switch form := resolved.Form.(type) {
	case StructForm:
		if anyRefersTo(form.Extends, targetQN, table, visited) {
			return true
		}
		return slices.ContainsFunc(form.Fields, func(f Field) bool {
			return refersTo(f.Type, targetQN, table, visited)
		})
	case UnionForm:
		if anyRefersTo(form.Extends, targetQN, table, visited) {
			return true
		}
		if form.BorrowsEnum() && refersTo(form.Enum, targetQN, table, visited) {
			return true
		}
		return slices.ContainsFunc(form.Variants, func(v UnionVariant) bool {
			return refersTo(v.Type, targetQN, table, visited)
		})
	case AliasForm:
		return refersTo(form.Target, targetQN, table, visited)
	case DistinctForm:
		return refersTo(form.Base, targetQN, table, visited)
	}
	return false
}

// anyRefersTo reports whether any of refs refers to the type named targetQN.
func anyRefersTo(
	refs []TypeRef, targetQN string, table *Table, visited set.Set[string],
) bool {
	return slices.ContainsFunc(refs, func(ref TypeRef) bool {
		return refersTo(ref, targetQN, table, visited)
	})
}

// PrimitiveBase follows ref through distinct-type and alias chains to the underlying
// primitive type name (e.g. a distinct Key over uint32 resolves to "uint32"). It
// returns the primitive name when ref bottoms out at a primitive, or "" when it does
// not (a struct, union, builtin container, or unresolved reference). A reference whose
// surface name is already a primitive is returned directly. A type parameter resolves
// through its default, or else its constraint. Used to classify named numeric and
// string types for validation, where the constraint applies to the underlying
// primitive.
func PrimitiveBase(ref TypeRef, table *Table) string {
	return primitiveBase(ref, table, set.New[string]())
}

func primitiveBase(ref TypeRef, table *Table, visited set.Set[string]) string {
	if ref.IsTypeParam() {
		if ref.TypeParam == nil {
			return ""
		}
		if ref.TypeParam.Default != nil {
			return primitiveBase(*ref.TypeParam.Default, table, visited)
		}
		if ref.TypeParam.Constraint != nil {
			return primitiveBase(*ref.TypeParam.Constraint, table, visited)
		}
		return ""
	}
	if IsPrimitive(ref.Name) {
		return ref.Name
	}
	if visited.Contains(ref.Name) {
		return ""
	}
	visited.Add(ref.Name)
	resolved, ok := table.Get(ref.Name)
	if !ok {
		return ""
	}
	switch form := resolved.Form.(type) {
	case DistinctForm:
		return primitiveBase(form.Base, table, visited)
	case AliasForm:
		return primitiveBase(form.Target, table, visited)
	}
	return ""
}

const (
	// maxCollectionDepth bounds the steps of Collection, so a cyclic alias or distinct
	// chain ends.
	maxCollectionDepth = 64
	// maxCollectionRefSize bounds the references Collection builds, so an alias whose
	// target grows at each step ends.
	maxCollectionRefSize = 1024
)

// Collection returns the builtin collection reference ("Array", "Map", or "record")
// that ref ultimately resolves to. It follows type-parameter constraints and defaults,
// alias targets, and distinct bases, and applies the type arguments of a generic alias
// or distinct type. ok is false when ref does not resolve to a collection.
func Collection(ref TypeRef, table *Table) (TypeRef, bool) {
	for range maxCollectionDepth {
		if ref.IsTypeParam() {
			switch {
			case ref.TypeParam == nil:
				return TypeRef{}, false
			case ref.TypeParam.Constraint != nil:
				ref = *ref.TypeParam.Constraint
			case ref.TypeParam.Default != nil:
				ref = *ref.TypeParam.Default
			default:
				return TypeRef{}, false
			}
			continue
		}
		if ref.Name == "Array" || ref.Name == "Map" || ref.Name == "record" {
			return ref, true
		}
		resolved, ok := table.Get(ref.Name)
		if !ok {
			return TypeRef{}, false
		}
		switch form := resolved.Form.(type) {
		case DistinctForm:
			args := TypeArgMap(form.TypeParams, ref.TypeArgs)
			ref = SubstituteTypeRef(form.Base, args)
		case AliasForm:
			args := TypeArgMap(form.TypeParams, ref.TypeArgs)
			ref = SubstituteTypeRef(form.Target, args)
		default:
			return TypeRef{}, false
		}
		if refSize(ref, maxCollectionRefSize) > maxCollectionRefSize {
			return TypeRef{}, false
		}
	}
	return TypeRef{}, false
}

// refSize counts the references in ref and its type arguments, stopping once the count
// passes limit.
func refSize(ref TypeRef, limit int) int {
	size := 1
	for _, arg := range ref.TypeArgs {
		if size > limit {
			break
		}
		size += refSize(arg, limit-size)
	}
	return size
}

// CollectionKind reports the collection kind that ref ultimately resolves to: "Array",
// "Map", or "record", as Collection resolves it. ok is false when ref does not resolve
// to a collection. Generators use it to decide which fields are nilable collections
// (for omitzero tagging and empty defaults) even when the field is typed through an
// alias or a constrained type parameter.
func CollectionKind(ref TypeRef, table *Table) (kind string, ok bool) {
	collection, ok := Collection(ref, table)
	return collection.Name, ok
}

// ArrayElement returns the element type of the array that ref ultimately resolves to,
// as Collection resolves it. ok is false when ref is not an array.
func ArrayElement(ref TypeRef, table *Table) (TypeRef, bool) {
	collection, ok := Collection(ref, table)
	if !ok || collection.Name != "Array" || len(collection.TypeArgs) == 0 {
		return TypeRef{}, false
	}
	return collection.TypeArgs[0], true
}

// ArraySize returns the size of the fixed-size array that ref ultimately resolves to,
// as Collection resolves it. ok is false when ref is not a fixed-size array.
func ArraySize(ref TypeRef, table *Table) (size int64, ok bool) {
	collection, ok := Collection(ref, table)
	if !ok || collection.Name != "Array" || collection.ArraySize == nil {
		return 0, false
	}
	return *collection.ArraySize, true
}

type TypeParam struct {
	Constraint *TypeRef
	Default    *TypeRef
	Name       string
	Optional   bool
}

// HasDefault returns true if the type parameter has a default value. For languages that
// don't support literal type narrowing or advanced generics (Go, Python, C++, Proto),
// type parameters with defaults should be skipped and substituted with their default
// value instead.
func (tp TypeParam) HasDefault() bool {
	return tp.Default != nil
}

// TypeParams returns the type parameters form declares, or nil when form cannot declare
// any.
func TypeParams(form TypeForm) []TypeParam {
	switch f := form.(type) {
	case StructForm:
		return f.TypeParams
	case AliasForm:
		return f.TypeParams
	case DistinctForm:
		return f.TypeParams
	}
	return nil
}

// NonDefaultedTypeParams returns the subset of type params that do NOT have a default
// value, preserving input order. Languages that can't express literal narrowing or
// advanced generics (Go, Python, C++, Proto) substitute defaulted params with their
// default value at codegen time and therefore must exclude them from emitted signatures
// and instantiations.
func NonDefaultedTypeParams(tps []TypeParam) []TypeParam {
	out := make([]TypeParam, 0, len(tps))
	for _, tp := range tps {
		if tp.HasDefault() {
			continue
		}
		out = append(out, tp)
	}
	return out
}

// RecordFields returns the fields every record of typ holds: the fields of a struct, or
// the fields of a union's bases and the tag of a union that borrows its enum. A field
// typed by a type parameter with a default takes the default. It returns false when typ
// is neither a struct nor a union.
func RecordFields(typ Type, table *Table) ([]Field, bool) {
	return recordFields(typ, nil, table)
}

// recordFields returns the fields of typ instantiated with args. A type parameter with
// no argument takes its default.
func recordFields(typ Type, args []TypeRef, table *Table) ([]Field, bool) {
	var fields []Field
	switch form := typ.Form.(type) {
	case StructForm:
		fields = slices.Clone(UnifiedFields(typ, table))
	case UnionForm:
		for _, ext := range form.Extends {
			base, ref, ok := Dealias(ext, table)
			if !ok {
				continue
			}
			baseArgs := TypeArgMap(TypeParams(base.Form), ref.TypeArgs)
			for _, f := range UnifiedFields(base, table) {
				f.Type = SubstituteTypeRef(f.Type, baseArgs)
				fields = append(fields, f)
			}
		}
		// The tag of an unnamed enum has no type to give the field.
		if form.BorrowsEnum() {
			fields = append(fields, Field{Name: form.Discriminator, Type: form.Enum})
		}
	default:
		return nil, false
	}
	typeArgs := TypeArgMap(TypeParams(typ.Form), args)
	for i := range fields {
		fields[i].Type = SubstituteTypeRef(fields[i].Type, typeArgs)
	}
	return fields, true
}

func UnifiedFields(typ Type, table *Table) []Field {
	form, ok := typ.Form.(StructForm)
	if !ok {
		return nil
	}
	if len(form.Extends) == 0 {
		return form.Fields
	}

	childFieldMap := make(map[string]*Field, len(form.Fields))
	for i := range form.Fields {
		childFieldMap[form.Fields[i].Name] = &form.Fields[i]
	}

	allParentFields := inheritedFields(form, table)
	parentFieldMap := make(map[string]*Field, len(allParentFields))
	for i := range allParentFields {
		parentFieldMap[allParentFields[i].Name] = &allParentFields[i]
	}

	// Parent fields the child does not override, in parent order. Overrides are emitted
	// below in child-declaration order.
	var result []Field
	for _, pf := range allParentFields {
		if childFieldMap[pf.Name] != nil {
			continue
		}
		result = append(result, pf)
	}

	for _, cf := range form.Fields {
		if pf, isOverride := parentFieldMap[cf.Name]; isOverride {
			result = append(result, MergeOverrideField(*pf, cf))
		} else {
			result = append(result, cf)
		}
	}
	return result
}

// OwnedFields returns the unified fields of t that t checks: the fields it declares,
// and the inherited fields its parents type with a type parameter that t substitutes.
// A parent checks the rest.
func OwnedFields(t Type, form StructForm, table *Table) []Field {
	generic := set.New[string]()
	for _, ext := range form.Extends {
		if parent, _, ok := Dealias(ext, table); ok {
			for _, f := range UnifiedFields(parent, table) {
				if f.Type.IsTypeParam() {
					generic.Add(f.Name)
				}
			}
		}
	}
	return lo.Filter(UnifiedFields(t, table), func(f Field, _ int) bool {
		_, declared := form.Field(f.Name)
		return declared || generic.Contains(f.Name)
	})
}

// inheritedFields returns the fields that form takes from its parents, left to right.
// The first parent wins on a conflict, and omitted fields drop.
func inheritedFields(form StructForm, table *Table) []Field {
	seenFields := make(set.Set[string])
	var allParentFields []Field
	for _, ext := range form.Extends {
		parent, extendsRef, ok := Dealias(ext, table)
		if !ok {
			continue
		}
		parentForm, ok := parent.Form.(StructForm)
		if !ok {
			continue
		}

		typeArgMap := TypeArgMap(parentForm.TypeParams, extendsRef.TypeArgs)

		// Copy parent fields before modifying to avoid mutating the table
		parentFieldsOrig := UnifiedFields(parent, table)
		for _, pf := range parentFieldsOrig {
			if form.isFieldOmitted(pf.Name) {
				continue
			}
			if seenFields.Contains(pf.Name) {
				continue // First parent wins
			}
			pf.Type = SubstituteTypeRef(pf.Type, typeArgMap)
			seenFields.Add(pf.Name)
			allParentFields = append(allParentFields, pf)
		}
	}
	return allParentFields
}

// InheritedFields returns the fields the given parents contribute, keyed by name, with
// each parent's type arguments substituted. The leftmost parent wins a name collision,
// matching UnifiedFields.
func InheritedFields(extends []TypeRef, table *Table) map[string]Field {
	out := make(map[string]Field)
	for _, declared := range extends {
		parent, ext, ok := Dealias(declared, table)
		if !ok {
			continue
		}
		parentForm, ok := parent.Form.(StructForm)
		if !ok {
			continue
		}
		typeArgs := TypeArgMap(parentForm.TypeParams, ext.TypeArgs)
		for _, f := range UnifiedFields(parent, table) {
			if _, seen := out[f.Name]; seen {
				continue
			}
			f.Type = SubstituteTypeRef(f.Type, typeArgs)
			out[f.Name] = f
		}
	}
	return out
}

// UnifiedVariantFields returns the flattened field list for one variant of a
// discriminated union: fields contributed by the union's Extends (with their own
// inheritance resolved), followed by the variant struct's own fields (also with its
// inheritance resolved). Each field takes the type arguments of the base or variant
// that declares it. Duplicate names are dropped after the first occurrence, matching
// UnifiedFields' first-wins semantics for struct mixins.
//
// The discriminator field is NOT included in the returned list. Callers know its name
// from UnionForm.Discriminator and its value from variant.Name, and are responsible for
// emitting it in the form their target language requires (a Zod literal, a Go tagged
// field, a Pydantic Literal, etc.).
//
// If union is not a UnionForm, or the variant resolves to a non-struct type, the result
// is the best effort possible: the bases that did resolve, and nothing for the variant.
func UnifiedVariantFields(union Type, variant UnionVariant, table *Table) []Field {
	form, ok := union.Form.(UnionForm)
	if !ok {
		return nil
	}
	seen := make(set.Set[string])
	var result []Field
	// A variant drops a field the union's bases contribute with `-name`.
	var omitted set.Set[string]
	variantType, variantRef, variantOK := Dealias(variant.Type, table)
	variantForm, isStruct := StructForm{}, false
	if variantOK {
		variantForm, isStruct = variantType.Form.(StructForm)
	}
	if isStruct {
		omitted = set.New(variantForm.OmittedFields...)
	}
	appendUnique := func(typ Type, ref TypeRef) {
		typeArgs := TypeArgMap(TypeParams(typ.Form), ref.TypeArgs)
		for _, f := range UnifiedFields(typ, table) {
			if seen.Contains(f.Name) || omitted.Contains(f.Name) {
				continue
			}
			seen.Add(f.Name)
			f.Type = SubstituteTypeRef(f.Type, typeArgs)
			result = append(result, f)
		}
	}
	for _, declared := range form.Extends {
		base, baseRef, ok := Dealias(declared, table)
		if !ok {
			continue
		}
		if _, isStruct := base.Form.(StructForm); !isStruct {
			continue
		}
		appendUnique(base, baseRef)
	}
	if !variantOK || !isStruct {
		return result
	}
	appendUnique(variantType, variantRef)
	return result
}

// MergeOverrideField resolves a child field that overrides parent into a complete
// field. When the child omits its type it inherits the parent's type, optionality, and
// (unless the child declares its own) default; writing a type fully (re)defines both,
// leaving the override to drop the parent's default by omission, matching a
// from-scratch field declaration. Domains are always merged (child expressions win per
// identity: the name, or the name and key of a unique rule), after which any domains
// the child lists via `-@domain` are dropped.
func MergeOverrideField(parent, child Field) Field {
	out := child
	if !child.HasType() {
		out.Type = parent.Type
		// A typeless override inherits the parent's nullability unless it forces
		// its own with a standalone `?` marker (key?).
		if !child.Optional {
			out.Optional = parent.Optional
		}
		if child.Default == nil {
			out.Default = parent.Default
		}
	}
	domains := make(map[string]Domain, len(parent.Domains)+len(child.Domains))
	maps.Copy(domains, parent.Domains)
	for k, v := range child.Domains {
		if existing, ok := domains[k]; ok {
			domains[k] = v.Merge(existing)
		} else {
			domains[k] = v
		}
	}
	for _, name := range child.OmittedDomains {
		delete(domains, name)
	}
	out.Domains = domains
	return out
}

// TypeArgMap maps each of params to the argument at its position in args, for
// SubstituteTypeRef. A parameter with no argument takes its default, or is left out
// when it has none.
func TypeArgMap(params []TypeParam, args []TypeRef) map[string]TypeRef {
	typeArgMap := make(map[string]TypeRef, len(params))
	for i, tp := range params {
		if i < len(args) {
			typeArgMap[tp.Name] = args[i]
		} else if tp.HasDefault() {
			typeArgMap[tp.Name] = SubstituteTypeRef(*tp.Default, typeArgMap)
		}
	}
	return typeArgMap
}

func SubstituteTypeRef(ref TypeRef, typeArgMap map[string]TypeRef) TypeRef {
	if ref.IsTypeParam() && ref.TypeParam != nil {
		if sub, ok := typeArgMap[ref.TypeParam.Name]; ok {
			return sub
		}
		return ref
	}
	if len(ref.TypeArgs) == 0 {
		return ref
	}
	newArgs := make([]TypeRef, len(ref.TypeArgs))
	for i, arg := range ref.TypeArgs {
		newArgs[i] = SubstituteTypeRef(arg, typeArgMap)
	}
	return TypeRef{Name: ref.Name, TypeArgs: newArgs, ArraySize: ref.ArraySize}
}
