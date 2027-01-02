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
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/oracle/domain/doc"
	"github.com/synnaxlabs/oracle/domain/sensitive"
	"github.com/synnaxlabs/oracle/internal/casing"
	"github.com/synnaxlabs/oracle/plugin/py/keywords"
	"github.com/synnaxlabs/oracle/plugin/resolver"
	"github.com/synnaxlabs/oracle/resolution"
)

// unionData is the template view of a discriminated union. A union renders as
// one Pydantic BaseModel per variant plus an Annotated[A | B,
// Field(discriminator=...)] alias that ties them together.
type unionData struct {
	// Name is the union alias name (e.g. "Scale").
	Name string
	// Doc is the rendered documentation comment, if any.
	Doc string
	// DiscName is the discriminator field name (e.g. "type").
	DiscName string
	// DiscAlias is the wire name of the discriminator when DiscName escapes it, or
	// empty.
	DiscAlias string
	// Field is the name pydantic's Field is imported as.
	Field string
	// Variants lists every variant in declaration order.
	Variants []unionVariantData
}

// unionVariantData is the template view of one variant of a discriminated union.
type unionVariantData struct {
	// ClassName is the variant model class name (e.g. "ScaleLinear").
	ClassName string
	// Value is the discriminator string value (e.g. "linear").
	Value string
	// Doc is the rendered per-variant documentation comment, if any.
	Doc string
	// Parents are the base classes the variant inherits: the union's extends
	// base(s) followed by the variant's payload struct. Inherited fields keep
	// their own declarations and docs on those classes, so the variant declares
	// only the discriminator.
	Parents []string
	// Fields are the variant's own fields, declared directly on the variant
	// model. Populated only for inline variants, whose Synthetic payload has
	// no standalone model to inherit.
	Fields []fieldData
	// ModelConfig is the pydantic model_config of the variant, or empty for none.
	ModelConfig string
}

// processUnion builds the template view for a discriminated union. Each variant
// inherits the union's shared base struct(s) and its own payload struct via
// Pydantic multiple inheritance, declaring only the discriminator itself, so the
// shared fields are not duplicated across variants.
func processUnion(
	entry resolution.Type,
	table *resolution.Table,
	data *templateData,
) unionData {
	form := resolution.MustForm[resolution.UnionForm](entry)
	field := data.imports.addField()
	data.imports.addTyping("Annotated")
	data.imports.addTyping("Literal")
	ud := unionData{
		Name:     getPyName(entry),
		Doc:      doc.Get(entry.Domains),
		DiscName: fieldName(form.Discriminator),
		Field:    field,
	}
	if wire := casing.FieldSnake(form.Discriminator); wire != ud.DiscName {
		ud.DiscAlias = wire
	}
	for _, v := range form.Variants {
		ud.Variants = append(ud.Variants, processVariant(ud, form, v, table, data))
	}
	return ud
}

// processVariant builds the template view for the variant v of the union ud.
func processVariant(
	ud unionData,
	form resolution.UnionForm,
	v resolution.UnionVariant,
	table *resolution.Table,
	data *templateData,
) unionVariantData {
	vd := unionVariantData{
		ClassName: casing.VariantTypeName(ud.Name, v.Name),
		Value:     v.Name,
		Doc:       doc.Get(v.Domains),
	}
	inherited, declared := resolver.VariantBases(form, v, "py", table)
	hides := sensitive.InRef(v.Type, table) || sensitive.InFields(declared, table)
	parents := inherited
	if !v.Inline {
		parents = append(slices.Clone(inherited), v.Type)
	}
	for _, ext := range inherited {
		if parent, ok := ext.Resolve(table); ok {
			vd.Parents = append(
				vd.Parents,
				buildExtendsExpr(ext, parent, table, data),
			)
		}
	}
	addPayload(&vd, form, v, declared, table, data)
	hasAlias := ud.DiscAlias != "" || lo.SomeBy(
		vd.Fields,
		func(f fieldData) bool { return f.Alias != "" },
	)
	protected := lo.SomeBy(vd.Fields, func(f fieldData) bool {
		return keywords.Protected(f.Name)
	})
	vd.ModelConfig = modelConfig(hasAlias, false, protected)
	if vd.ModelConfig != "" {
		data.imports.addPydantic("ConfigDict")
	}
	if hides && !inheritsSensitive(parents, table) {
		vd.Parents = slices.Insert(vd.Parents, 0, data.imports.addSensitiveModel())
	}
	if len(vd.Parents) == 0 {
		data.imports.addPydantic("BaseModel")
		vd.Parents = append(vd.Parents, "BaseModel")
	}
	return vd
}

// addPayload adds the payload of the variant v of form to vd: the fields of an inline
// payload after declared, or else the payload struct as a parent.
func addPayload(
	vd *unionVariantData,
	form resolution.UnionForm,
	v resolution.UnionVariant,
	declared []resolution.Field,
	table *resolution.Table,
	data *templateData,
) {
	payload, ok := v.Type.Resolve(table)
	if !ok {
		return
	}
	if !v.Inline {
		vd.Parents = append(
			vd.Parents,
			buildExtendsExpr(v.Type, payload, table, data),
		)
		return
	}
	pform := resolution.MustForm[resolution.StructForm](payload)
	bases := resolution.InheritedFields(
		slices.Concat(form.Extends, pform.Extends), table,
	)
	for _, f := range slices.Concat(declared, pform.Fields) {
		if pf, ok := bases[f.Name]; ok {
			f = resolution.MergeOverrideField(pf, f)
		}
		vd.Fields = append(vd.Fields, processField(f, table, data, nil))
	}
}
