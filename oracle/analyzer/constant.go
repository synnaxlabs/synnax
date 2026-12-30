// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package analyzer

import (
	"fmt"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/oracle/parser"
	"github.com/synnaxlabs/oracle/paths"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/set"
)

// constantKeyword separates a constant's name from its type.
const constantKeyword = "const"

// constantLangs are the languages that Oracle generates constants for.
var constantLangs = []string{"go", "ts", "cpp"}

// constantPrimitives are the primitives that a constant can hold. A 64-bit integer is
// not one of them, because TypeScript has no number that holds all its values. Nor are
// uint12 and uint20, which Go imports, because the file of a constant has no imports.
var constantPrimitives = set.New(
	"string", "bool", "float32", "float64",
	"int8", "int16", "int32", "uint8", "uint16", "uint32",
)

func collectConstant(c *analysisCtx, def parser.IConstDefContext) {
	idents := def.AllIDENT()
	if len(idents) < 2 || def.TypeRef() == nil || def.ArrayDefault() == nil {
		return
	}
	name := idents[0].GetText()
	if kw := idents[1].GetText(); kw != constantKeyword {
		c.report(diagnostics.Errorf(
			def, "%s: expected 'const' before the type, got %q", name, kw,
		))
		return
	}
	if _, _, inVersionFile := paths.VersionFile(c.filePath); inVersionFile {
		c.report(diagnostics.Errorf(
			def,
			"constants are not stored; declare %q in the live schema, not a version "+
				"file",
			name,
		))
		return
	}
	domains := make(map[string]resolution.Domain)
	if body := def.AliasBody(); body != nil {
		for _, d := range body.AllDomain() {
			addDomain(domains, collectDomain(c, d))
		}
	}
	c.table.Constants = append(c.table.Constants, resolution.Constant{
		Name:          name,
		Namespace:     c.namespace,
		QualifiedName: c.namespace + "." + name,
		FilePath:      c.filePath,
		Type:          collectTypeRef(c, def.TypeRef(), nil, "constant type"),
		Value:         collectArrayDefault(c, def.ArrayDefault()),
		Domains:       mergeDomains(c.fileDomains, domains),
	})
}

// finalizeConstants checks each constant that the file declares and writes the default
// of each field that a value leaves out, so a generator reads complete values.
func finalizeConstants(c *analysisCtx) {
	names := set.New[string]()
	for i := range c.table.Constants {
		constant := &c.table.Constants[i]
		if constant.Namespace != c.namespace || constant.FilePath != c.filePath {
			continue
		}
		_, isType := c.table.Get(constant.QualifiedName)
		if isType || names.Contains(constant.Name) {
			c.report(diagnostics.Errorf(
				nil, "duplicate definition: %s", constant.QualifiedName,
			))
			continue
		}
		names.Add(constant.Name)
		validateConstantOutputs(c, *constant)
		resolveTypeRef(c, nil, &constant.Type)
		if !validateConstantType(c, *constant) {
			continue
		}
		elem, _ := resolution.ArrayElement(constant.Type, c.table)
		for j, val := range constant.Value.Elements {
			literal{
				c:        c,
				subject:  fmt.Sprintf("value %d of constant %q", j+1, constant.Name),
				complete: true,
			}.check(constant.Name, elem, val)
		}
		constant.Value = fillDefaults(constant.Type, constant.Value, c.table)
	}
}

// validateConstantOutputs reports an output in a language that has no generator of
// constants.
func validateConstantOutputs(c *analysisCtx, constant resolution.Constant) {
	for _, lang := range generatedLangs {
		if slices.Contains(constantLangs, lang) || constant.OutputPath(lang) == "" {
			continue
		}
		c.report(diagnostics.Errorf(
			nil,
			"constant %q has a @%s output, but Oracle generates constants only for "+
				"Go, TypeScript, and C++; add @%s omit to it",
			constant.Name,
			lang,
			lang,
		))
	}
}

// validateConstantType reports whether a generator can write each value that the type
// of constant holds, and reports the first type that it cannot.
func validateConstantType(c *analysisCtx, constant resolution.Constant) bool {
	problem := "must be a list of any length, such as Unit[]"
	_, fixed := resolution.ArraySize(constant.Type, c.table)
	if elem, ok := resolution.ArrayElement(constant.Type, c.table); ok && !fixed {
		problem = constantTypes{c: c, visited: set.New[string]()}.problem(elem)
	}
	if problem == "" {
		return true
	}
	c.report(diagnostics.Errorf(nil, "constant %q %s", constant.Name, problem))
	return false
}

// constantTypes finds the types that a constant cannot hold.
type constantTypes struct {
	c       *analysisCtx
	visited set.Set[string]
}

// problem says why a constant cannot hold ref, or returns "" when it can.
func (t constantTypes) problem(ref resolution.TypeRef) string {
	if elem, ok := resolution.ArrayElement(ref, t.c.table); ok {
		return t.problem(elem)
	}
	typ, _, ok := resolution.Dealias(ref, t.c.table)
	if !ok {
		return "has a type that does not resolve"
	}
	if t.visited.Contains(typ.QualifiedName) {
		return ""
	}
	t.visited.Add(typ.QualifiedName)
	prefix := "cannot hold " + typ.QualifiedName
	_, primitive := typ.Form.(resolution.PrimitiveForm)
	if !primitive && !t.c.owns(typ) {
		return prefix + ", which another file declares"
	}
	switch form := typ.Form.(type) {
	case resolution.EnumForm:
		if form.IsIntEnum {
			return prefix + ", an integer enum"
		}
		return ""
	case resolution.StructForm:
		if len(form.Extends) > 0 || form.IsGeneric() {
			return prefix + ", a struct with extends or type parameters"
		}
		return t.fieldProblem(prefix, form.Fields)
	}
	if constantPrimitives.Contains(resolution.PrimitiveBase(ref, t.c.table)) {
		return ""
	}
	return prefix
}

func (t constantTypes) fieldProblem(prefix string, fields []resolution.Field) string {
	for _, field := range fields {
		if field.Optional {
			return fmt.Sprintf("%s, whose field %q is optional", prefix, field.Name)
		}
		if problem := t.problem(field.Type); problem != "" {
			return problem
		}
	}
	return ""
}

// fillDefaults returns val, a literal of type ref that fits it, with each struct field
// in the order of its declaration, and with the default of each field that a struct
// literal leaves out.
func fillDefaults(
	ref resolution.TypeRef,
	val resolution.ExpressionValue,
	table *resolution.Table,
) resolution.ExpressionValue {
	if elem, ok := resolution.ArrayElement(ref, table); ok {
		val.Elements = lo.Map(
			val.Elements,
			func(el resolution.ExpressionValue, _ int) resolution.ExpressionValue {
				return fillDefaults(elem, el, table)
			},
		)
		return val
	}
	fields, ok := literalFields(ref, val, table)
	if val.Kind != resolution.ValueKindStruct || !ok {
		return val
	}
	written := lo.SliceToMap(
		val.Fields,
		func(fv resolution.StructFieldValue) (string, resolution.ExpressionValue) {
			return fv.Name, fv.Value
		},
	)
	val.Fields = lo.FilterMap(
		fields,
		func(field resolution.Field, _ int) (resolution.StructFieldValue, bool) {
			value, ok := written[field.Name]
			if !ok && field.Default != nil {
				value, ok = *field.Default, true
			}
			return resolution.StructFieldValue{
				Name:  field.Name,
				Value: fillDefaults(field.Type, value, table),
			}, ok
		},
	)
	return val
}
