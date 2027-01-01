// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package types

import (
	"bytes"
	"fmt"
	"slices"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/oracle/domain/omit"
	"github.com/synnaxlabs/oracle/domain/validation"
	"github.com/synnaxlabs/oracle/internal/casing"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// FieldData is the Python declaration of a model field.
type FieldData = fieldData

// FieldProcessor renders Python model fields for sibling plugins, such as py/actions,
// that write a module beside the types module of a namespace. It collects the imports
// that the fields need, and imports the types of the namespace from its types module.
type FieldProcessor struct {
	data  *templateData
	table *resolution.Table
	// collisions holds the namespace types whose names the module binds to something
	// else, so their import cannot keep the name.
	collisions set.Set[string]
}

// NewFieldProcessor returns a FieldProcessor for a module of the given schema namespace
// at the given output path.
func NewFieldProcessor(
	namespace string,
	outputPath string,
	table *resolution.Table,
) *FieldProcessor {
	return &FieldProcessor{
		data: &templateData{
			Namespace:       namespace,
			OutputPath:      outputPath,
			table:           table,
			GeneratedModule: generatedModule(),
			imports:         newImportManager(),
			missingIncludes: make(set.Set[string]),
		},
		table:      table,
		collisions: make(set.Set[string]),
	}
}

// generatedModule returns the name of the types module in each output package.
func generatedModule() string {
	return strings.TrimSuffix(DefaultOptions().FilenamePattern, ".py")
}

// Reserve marks name as bound in the module, so a module import takes an alias.
func (fp *FieldProcessor) Reserve(name string) { fp.data.imports.reserve(name) }

// ReserveField reserves the attribute name of field. Reserve every field of a model
// before processing any, so no module import takes a name that a class body binds.
func (fp *FieldProcessor) ReserveField(field resolution.Field) {
	fp.Reserve(fieldName(field.Name))
}

// AddTyping imports name from typing.
func (fp *FieldProcessor) AddTyping(name string) { fp.data.imports.addTyping(name) }

// AddPydantic imports name from pydantic.
func (fp *FieldProcessor) AddPydantic(name string) { fp.data.imports.addPydantic(name) }

// AddSensitiveModel imports SensitiveModel, the base of a model that contains a secret,
// and returns the name to call it by. Reserve every name of the module first.
func (fp *FieldProcessor) AddSensitiveModel() string {
	return fp.data.imports.addSensitiveModel()
}

// ProcessField returns the declaration of field, a field of a model in the module.
func (fp *FieldProcessor) ProcessField(field resolution.Field) FieldData {
	fd := processField(field, fp.table, fp.data, nil)
	fp.importNamespaceTypes(field.Type)
	if field.Default != nil {
		fp.importDefaultTypes(field.Type, *field.Default)
	}
	return fd
}

// importNamespaceTypes imports every type of the namespace that ref names from the
// types module that declares it. A hand-written type is imported by typeToPython.
func (fp *FieldProcessor) importNamespaceTypes(ref resolution.TypeRef) {
	if ref.IsTypeParam() {
		return
	}
	for _, arg := range ref.TypeArgs {
		fp.importNamespaceTypes(arg)
	}
	resolved, ok := ref.Resolve(fp.table)
	if !ok {
		return
	}
	if form, isAlias := resolved.Form.(resolution.AliasForm); isAlias {
		if target, bound := boundAliasTarget(form, ref.TypeArgs); bound {
			fp.importNamespaceTypes(target)
			return
		}
	}
	fp.importDeclared(resolved, getPyName(resolved))
}

// importDefaultTypes imports the namespace classes that the literal of val, a default
// of type ref, constructs or reads a member of.
func (fp *FieldProcessor) importDefaultTypes(
	ref resolution.TypeRef,
	val resolution.ExpressionValue,
) {
	switch val.Kind {
	case resolution.ValueKindIdent:
		if uv, ok := validation.ResolveUnionVariant(val.IdentValue, ref, fp.table); ok {
			fp.importVariant(uv.Type, uv.Variant)
		}
		// A string enum value is a plain string, so only an IntEnum needs its class.
		ev, ok := validation.ResolveEnumVariant(val.IdentValue, ref, fp.table)
		if form, isEnum := ev.Type.Form.(resolution.EnumForm); ok && isEnum &&
			form.IsIntEnum {
			fp.importDeclared(ev.Type, getPyName(ev.Type))
		}
	case resolution.ValueKindArray:
		elem := pyArrayElementType(ref, fp.table)
		for _, el := range val.Elements {
			fp.importDefaultTypes(elem, el)
		}
	case resolution.ValueKindStruct:
		if value, ok := dictValueType(ref, fp.table); ok {
			for _, fv := range val.Fields {
				fp.importDefaultTypes(value, fv.Value)
			}
			return
		}
		var fields []resolution.Field
		union, _, _ := resolution.Dealias(ref, fp.table)
		if form, ok := union.Form.(resolution.UnionForm); ok {
			disc, _ := lo.Find(val.Fields, func(fv resolution.StructFieldValue) bool {
				return fv.Name == form.Discriminator
			})
			variant, ok := form.Variant(disc.Value.StringValue)
			if !ok {
				return
			}
			fp.importVariant(union, variant)
			fields = resolution.UnifiedVariantFields(union, variant, fp.table)
		} else if resolved, ok := ref.Resolve(fp.table); ok {
			fp.importDeclared(resolved, getPyName(resolved))
			fields = structFields(ref, fp.table)
		}
		byName := lo.KeyBy(fields, func(f resolution.Field) string { return f.Name })
		for _, fv := range val.Fields {
			fp.importDefaultTypes(byName[fv.Name].Type, fv.Value)
		}
	case resolution.ValueKindString,
		resolution.ValueKindInt,
		resolution.ValueKindFloat,
		resolution.ValueKindBool:
	default:
		panic(fmt.Sprintf("unknown value kind %d", val.Kind))
	}
}

// importVariant imports the class of variant, a variant of union.
func (fp *FieldProcessor) importVariant(
	union resolution.Type,
	variant resolution.UnionVariant,
) {
	fp.importDeclared(union, casing.VariantTypeName(getPyName(union), variant.Name))
}

// importDeclared imports name, the class of typ, from the types module of the
// namespace when that module declares typ.
func (fp *FieldProcessor) importDeclared(typ resolution.Type, name string) {
	if !fp.data.declares(typ) || omit.IsSkipped(typ, "py") {
		return
	}
	module := toPythonModulePath(fp.data.OutputPath) + "." + generatedModule()
	if alias := fp.data.imports.addModuleImport(module, name); alias != name {
		fp.collisions.Add(typ.QualifiedName)
	}
}

// Imports returns the import lines of the module. It returns an error when a field
// names a hand-written type with no @py include module, or a namespace type whose name
// the module binds to something else.
func (fp *FieldProcessor) Imports() (string, error) {
	if err := fp.data.missingIncludesErr(); err != nil {
		return "", err
	}
	if len(fp.collisions) > 0 {
		return "", errors.Wrapf(
			validate.ErrValidation,
			"types whose names the %s module binds to something else: %s",
			fp.data.OutputPath,
			sortedJoin(fp.collisions),
		)
	}
	var buf bytes.Buffer
	if err := fileTemplate.ExecuteTemplate(&buf, "imports", fp.data); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func sortedJoin(names set.Set[string]) string {
	s := names.Slice()
	slices.Sort(s)
	return strings.Join(s, ", ")
}
