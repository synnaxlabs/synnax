// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package jsonschema

import (
	"encoding/json/jsontext"
	"maps"
	"slices"
	"strings"

	"github.com/synnaxlabs/oracle/domain/doc"
	imexdomain "github.com/synnaxlabs/oracle/domain/imex"
	refdomain "github.com/synnaxlabs/oracle/domain/ref"
	"github.com/synnaxlabs/oracle/domain/validation"
	"github.com/synnaxlabs/oracle/internal/casing"
	"github.com/synnaxlabs/oracle/plugin/domain"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/jsonschema"
	"github.com/synnaxlabs/x/set"
)

// patternLanguage is the language whose @validate patterns a schema takes, since both
// use ECMAScript syntax.
const patternLanguage = "ts"

// wholeNumber is the form of a 64-bit integer that keeps every digit: a string, which
// an export writes, or a number.
var wholeNumber = jsonschema.Types{jsonschema.TypeString, jsonschema.TypeInteger}

// handForms holds the JSON form of each type whose Go type writes it by hand. Generate
// returns an error when it names a type that is not there.
var handForms = map[string]jsonschema.Schema{
	"color.Color": {Types: jsonschema.Types{jsonschema.TypeString}},
	"payload.Float": {
		Types: jsonschema.Types{jsonschema.TypeNumber, jsonschema.TypeString},
	},
	"payload.Integer":  {Types: wholeNumber},
	"payload.Unsigned": {Types: wholeNumber},
	"telem.Alignment":  {Types: wholeNumber},
	"telem.TimeSpan":   {Types: wholeNumber},
	"telem.TimeStamp":  {Types: wholeNumber},
}

// checkHandForms returns an error when handForms names a type that the schema of its
// namespace does not hold, such as one with another name now.
func checkHandForms(table *resolution.Table) error {
	for _, name := range slices.Sorted(maps.Keys(handForms)) {
		namespace, _, _ := strings.Cut(name, ".")
		_, ok := table.Get(name)
		if !ok && len(table.TypesInNamespace(namespace)) > 0 {
			return errors.Newf("handForms names %s, which is no type", name)
		}
	}
	return nil
}

// pageType is a resource ID in a type of its own: the page that an off-page reference
// of a schematic opens.
const pageType = "schematic.Page"

// builder makes the schemas of types.
type builder struct {
	table   *resolution.Table
	targets refdomain.Targets
	// omit holds the wire names of the fields that the file of each record leaves out,
	// by the qualified name of its type.
	omit map[string]set.Set[string]
	defs map[string]*jsonschema.Schema
}

// schemaOf returns a new schema of the values of ref. It puts the schema of a struct,
// a union, or an enum in defs, and returns a reference to it.
func (b *builder) schemaOf(ref resolution.TypeRef) (*jsonschema.Schema, error) {
	if s, ok := primitive(ref.Name); ok {
		return s, nil
	}
	// A file names a record by its path. The record that a file holds has no key there.
	if target, ok := b.targets.Keyed(ref.Name); ok {
		return linkTo(target), nil
	}
	switch ref.Name {
	case "Array":
		return b.array(ref)
	case "Map":
		values, err := b.schemaOf(ref.TypeArgs[len(ref.TypeArgs)-1])
		if err != nil {
			return nil, err
		}
		return &jsonschema.Schema{
			Types:                jsonschema.Types{jsonschema.TypeObject},
			AdditionalProperties: values,
		}, nil
	}
	typ, ok := ref.Resolve(b.table)
	if !ok {
		return nil, errors.Newf("a schema cannot state the type %q", ref.Name)
	}
	if form, ok := handForms[typ.QualifiedName]; ok {
		return &form, nil
	}
	if domain.GetStringFromType(typ, "go", "json") == "hand" {
		return nil, errors.Newf(
			"Go writes the JSON of %s by hand, so handForms must state it",
			typ.QualifiedName,
		)
	}
	args := resolution.TypeArgMap(resolution.TypeParams(typ.Form), ref.TypeArgs)
	var target resolution.TypeRef
	switch form := typ.Form.(type) {
	case resolution.AliasForm:
		target = form.Target
	case resolution.DistinctForm:
		target = form.Base
	default:
		return b.define(typ, ref, args)
	}
	target = resolution.SubstituteTypeRef(target, args)
	s, err := b.schemaOf(target)
	if err != nil {
		return nil, err
	}
	b.constrain(s, target, validation.LangTypeRules(
		[]resolution.Type{typ}, patternLanguage,
	))
	return s, nil
}

// linkTo returns the schema of a path that names a record of the resource type target.
func linkTo(target string) *jsonschema.Schema {
	if target == "channel" {
		// 0 names no channel.
		return &jsonschema.Schema{Types: wholeNumber}
	}
	return &jsonschema.Schema{Types: jsonschema.Types{jsonschema.TypeString}}
}

// array returns the schema of ref, a list.
func (b *builder) array(ref resolution.TypeRef) (*jsonschema.Schema, error) {
	elem := ref.TypeArgs[0]
	if resolution.PrimitiveBase(elem, b.table) == "uint8" {
		return nil, errors.New("a schema cannot state a list of bytes")
	}
	items, err := b.schemaOf(elem)
	if err != nil {
		return nil, err
	}
	return &jsonschema.Schema{
		Types:    jsonschema.Types{jsonschema.TypeArray},
		Items:    items,
		MinItems: ref.ArraySize,
		MaxItems: ref.ArraySize,
	}, nil
}

// define puts the schema of typ in defs, unless it is there, and returns a reference to
// it. ref names typ with its type arguments, which args holds by the name of their
// parameters.
func (b *builder) define(
	typ resolution.Type,
	ref resolution.TypeRef,
	args map[string]resolution.TypeRef,
) (*jsonschema.Schema, error) {
	name := nameOf(ref)
	out := &jsonschema.Schema{Ref: jsonschema.DefRef(name)}
	if _, ok := b.defs[name]; ok {
		return out, nil
	}
	def := new(jsonschema.Schema)
	// A type can hold itself.
	b.defs[name] = def
	var err error
	switch form := typ.Form.(type) {
	case resolution.EnumForm:
		err = enum(def, form)
	case resolution.StructForm:
		err = b.object(def, typ, resolution.UnifiedFields(typ, b.table), args)
	case resolution.UnionForm:
		err = b.union(def, name, typ, form, args)
	default:
		err = errors.Newf("a schema cannot state a %T", form)
	}
	if err != nil {
		return nil, errors.Wrap(err, name)
	}
	def.Description = describe(typ.Name, doc.Get(typ.Domains))
	return out, nil
}

// nameOf returns the name of ref in defs.
func nameOf(ref resolution.TypeRef) string {
	if len(ref.TypeArgs) == 0 {
		return ref.Name
	}
	args := make([]string, len(ref.TypeArgs))
	for i, arg := range ref.TypeArgs {
		args[i] = nameOf(arg)
	}
	return ref.Name + "<" + strings.Join(args, ",") + ">"
}

func enum(def *jsonschema.Schema, form resolution.EnumForm) error {
	def.Types = jsonschema.Types{jsonschema.TypeString}
	if form.IsIntEnum {
		def.Types = jsonschema.Types{jsonschema.TypeInteger}
	}
	for _, v := range form.Values {
		value, err := jsonschema.Value(v.Value)
		if err != nil {
			return err
		}
		def.Enum = append(def.Enum, value)
	}
	return nil
}

// object gives def the fields of typ. It accepts no other field.
func (b *builder) object(
	def *jsonschema.Schema,
	typ resolution.Type,
	fields []resolution.Field,
	args map[string]resolution.TypeRef,
) error {
	def.Types = jsonschema.Types{jsonschema.TypeObject}
	def.Properties = make(map[string]*jsonschema.Schema, len(fields))
	def.AdditionalProperties = &jsonschema.Schema{Never: true}
	left := b.omit[typ.QualifiedName]
	for _, f := range fields {
		name := casing.FieldSnake(f.Name)
		if left.Contains(name) || imexdomain.Omits(f) || !imexdomain.Encoded(f) {
			continue
		}
		f.Type = resolution.SubstituteTypeRef(f.Type, args)
		s, needed, err := b.field(name, f)
		if err != nil {
			return errors.Wrap(err, name)
		}
		def.Properties[name] = s
		if needed {
			def.Required = append(def.Required, name)
		}
	}
	if typ.QualifiedName == refdomain.IDType || typ.QualifiedName == pageType {
		def.Properties["project"] = &jsonschema.Schema{
			Description: "project is the name of the project that holds the record. " +
				"A global record has none.",
			Types: jsonschema.Types{jsonschema.TypeString},
		}
	}
	return nil
}

// field returns the schema of f, whose wire name is name. needed reports that a file
// must hold f.
func (b *builder) field(
	name string,
	f resolution.Field,
) (s *jsonschema.Schema, needed bool, err error) {
	if s, err = b.schemaOf(f.Type); err != nil {
		return nil, false, err
	}
	s.Description = describe(name, doc.Get(f.Domains))
	// A file leaves out a link that no path can state, and no rule of a key holds for a
	// path.
	_, link := b.targets.Keyed(f.Type.Name)
	link = link || refdomain.Declares(f)
	rules := validation.LangFieldRules(f, b.table, patternLanguage)
	if f.Optional {
		rules.Required = false
	}
	if !link && !rules.Skip {
		b.constrain(s, f.Type, rules)
	}
	if f.Default != nil && !link {
		if s.Default, err = b.value(*f.Default, f.Type); err != nil {
			return nil, false, err
		}
	}
	return s, rules.Required && !rules.Skip && !link && f.Default == nil, nil
}

// union gives def the variants of form, the union typ whose name in defs is name.
func (b *builder) union(
	def *jsonschema.Schema,
	name string,
	typ resolution.Type,
	form resolution.UnionForm,
	args map[string]resolution.TypeRef,
) error {
	tag := casing.FieldSnake(form.Discriminator)
	names := make([]jsontext.Value, len(form.Variants))
	def.AllOf = make([]*jsonschema.Schema, len(form.Variants))
	for i, v := range form.Variants {
		value, err := jsonschema.Value(v.Name)
		if err != nil {
			return err
		}
		only := &jsonschema.Schema{Const: value}
		variant := new(jsonschema.Schema)
		b.defs[name+"."+v.Name] = variant
		if err = b.object(
			variant, typ, resolution.UnifiedVariantFields(typ, v, b.table), args,
		); err != nil {
			return errors.Wrap(err, v.Name)
		}
		if variant.Description = describe(v.Name, doc.Get(v.Domains)); v.Inline &&
			variant.Description == "" {
			if payload, ok := v.Type.Resolve(b.table); ok {
				variant.Description = describe(v.Name, doc.Get(payload.Domains))
			}
		}
		variant.Properties[tag] = only
		variant.Required = slices.Insert(variant.Required, 0, tag)
		names[i] = value
		def.AllOf[i] = &jsonschema.Schema{
			If: &jsonschema.Schema{
				Properties: map[string]*jsonschema.Schema{tag: only},
				Required:   []string{tag},
			},
			Then: &jsonschema.Schema{Ref: jsonschema.DefRef(name + "." + v.Name)},
		}
	}
	def.Types = jsonschema.Types{jsonschema.TypeObject}
	def.Properties = map[string]*jsonschema.Schema{tag: {Enum: names}}
	def.Required = []string{tag}
	return nil
}

// constrain gives s, the schema of the values of ref, each rule that a schema can
// state.
func (b *builder) constrain(
	s *jsonschema.Schema,
	ref resolution.TypeRef,
	rules *validation.Rules,
) {
	least, most := rules.MinLength, rules.MaxLength
	if rules.Required && least == nil {
		least = new(int64(1))
	}
	if kind, ok := resolution.CollectionKind(ref, b.table); ok {
		if kind == "Array" {
			s.MinItems = first(least, s.MinItems)
			s.MaxItems = first(most, s.MaxItems)
		}
		return
	}
	base := resolution.PrimitiveBase(ref, b.table)
	if resolution.IsNumberPrimitive(base) {
		if rules.GT != nil {
			s.Minimum = nil
		}
		s.Minimum = first(number(rules.Min), s.Minimum)
		s.ExclusiveMinimum = first(number(rules.GT), s.ExclusiveMinimum)
		s.Maximum = first(number(rules.Max), s.Maximum)
		s.MultipleOf = first(number(rules.MultipleOf), s.MultipleOf)
		return
	}
	if !resolution.IsStringPrimitive(base) {
		return
	}
	// A text has at least one byte for each character.
	if rules.MaxBytes != nil && (most == nil || *rules.MaxBytes < *most) {
		most = rules.MaxBytes
	}
	s.MinLength = first(least, s.MinLength)
	s.MaxLength = first(most, s.MaxLength)
	if rules.Pattern != nil {
		s.Pattern = *rules.Pattern
	}
}

// first returns the first of values that is not nil, or nil.
func first[T any](values ...*T) *T {
	for _, v := range values {
		if v != nil {
			return v
		}
	}
	return nil
}

func number(n *validation.Number) *float64 {
	if n == nil {
		return nil
	}
	if n.IsInt {
		return new(float64(n.Int))
	}
	return &n.Float
}

// value returns the JSON of v, a default of the type ref, or nil for an object and for
// a name that is no member of an enum.
func (b *builder) value(
	v resolution.ExpressionValue,
	ref resolution.TypeRef,
) (jsontext.Value, error) {
	switch v.Kind {
	case resolution.ValueKindString:
		return jsonschema.Value(v.StringValue)
	case resolution.ValueKindInt:
		return jsonschema.Value(v.IntValue)
	case resolution.ValueKindFloat:
		return jsonschema.Value(v.FloatValue)
	case resolution.ValueKindBool:
		return jsonschema.Value(v.BoolValue)
	case resolution.ValueKindIdent:
		member, ok := validation.ResolveEnumVariant(v.IdentValue, ref, b.table)
		if !ok {
			return nil, nil
		}
		return jsonschema.Value(member.Variant.Value)
	case resolution.ValueKindArray:
		elem, ok := resolution.ArrayElement(ref, b.table)
		if !ok {
			return nil, nil
		}
		items := make([]jsontext.Value, len(v.Elements))
		for i, e := range v.Elements {
			item, err := b.value(e, elem)
			if err != nil || item == nil {
				return nil, err
			}
			items[i] = item
		}
		return jsonschema.Value(items)
	case resolution.ValueKindStruct:
		return nil, nil
	default:
		return nil, errors.Newf("a default has the unknown kind %v", v.Kind)
	}
}

// describe returns text, the documentation of name, as sentences about name, with one
// line for each paragraph.
func describe(name, text string) string {
	if text == "" {
		return ""
	}
	paragraphs := strings.Split(name+" "+strings.TrimSpace(text), "\n\n")
	for i, p := range paragraphs {
		paragraphs[i] = strings.Join(strings.Fields(p), " ")
	}
	return strings.Join(paragraphs, "\n\n")
}

// primitive returns the schema of the primitive type name. ok is false for any other
// type.
func primitive(name string) (s *jsonschema.Schema, ok bool) {
	of := func(t jsonschema.Type) *jsonschema.Schema {
		return &jsonschema.Schema{Types: jsonschema.Types{t}}
	}
	switch name {
	case "any":
		return new(jsonschema.Schema), true
	case "bool":
		return of(jsonschema.TypeBoolean), true
	case "bytes", "string":
		return of(jsonschema.TypeString), true
	case "record":
		return of(jsonschema.TypeObject), true
	case "uuid":
		s = of(jsonschema.TypeString)
		s.Format = "uuid"
		return s, true
	case "float32", "float64":
		return of(jsonschema.TypeNumber), true
	}
	bounds, ok := integers[name]
	if !ok {
		return nil, false
	}
	s = of(jsonschema.TypeInteger)
	s.Minimum, s.Maximum = bounds.least, bounds.most
	return s, true
}

// integers holds the bounds of each integer type. A bound that a float cannot state is
// nil.
var integers = map[string]struct{ least, most *float64 }{
	"int8":   {least: new(-128.0), most: new(127.0)},
	"int16":  {least: new(-32768.0), most: new(32767.0)},
	"int32":  {least: new(-2147483648.0), most: new(2147483647.0)},
	"int64":  {},
	"uint8":  {least: new(0.0), most: new(255.0)},
	"uint12": {least: new(0.0), most: new(4095.0)},
	"uint16": {least: new(0.0), most: new(65535.0)},
	"uint20": {least: new(0.0), most: new(1048575.0)},
	"uint32": {least: new(0.0), most: new(4294967295.0)},
	"uint64": {least: new(0.0)},
}
