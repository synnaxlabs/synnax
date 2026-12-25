// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package json

import (
	"slices"

	"github.com/synnaxlabs/oracle/internal/casing"
	cppnaming "github.com/synnaxlabs/oracle/plugin/cpp/naming"
	"github.com/synnaxlabs/oracle/plugin/domain"
	"github.com/synnaxlabs/oracle/plugin/resolver"
	"github.com/synnaxlabs/oracle/resolution"
)

// unionDispatchData drives generation of the free parse_<name> /
// to_json(const <Name>&) functions for a discriminated union.
type unionDispatchData struct {
	// Name is the union alias name (e.g. "Scale").
	Name string
	// SnakeName is used for the free parse function (e.g. parse_scale).
	SnakeName string
	// DiscJSON is the discriminator JSON field name (e.g. "type").
	DiscJSON string
	// Variants holds the discriminator-value to variant-type mapping.
	Variants []unionDispatchVariant
}

type unionDispatchVariant struct {
	// TypeName is the variant struct name (e.g. "ScaleLinear").
	TypeName string
	// Value is the discriminator string value (e.g. "linear").
	Value string
}

// processUnion builds a serializer for every variant struct of a discriminated union
// (so each gets parse/to_json bodies like a regular struct) plus the dispatch data for
// the union's free parse and to_json functions. The variant serializers carry the
// discriminator as a leading std::string field followed by the flattened base and
// variant fields, matching the declarations emitted by the cpp/types plugin.
func (p *Plugin) processUnion(
	u resolution.Type,
	data *templateData,
) ([]serializerData, unionDispatchData) {
	form := resolution.MustForm[resolution.UnionForm](u)
	name := domain.GetName(u, "cpp")
	data.AddSystem("variant")

	dispatch := unionDispatchData{
		Name:      name,
		SnakeName: casing.FieldSnake(name),
		DiscJSON:  casing.FieldSnake(form.Discriminator),
	}
	discField := resolution.Field{
		Name: form.Discriminator,
		Type: resolution.TypeRef{Name: "string"},
	}

	serializers := make([]serializerData, 0, len(form.Variants))
	for _, v := range form.Variants {
		variantName := cppnaming.VariantTypeName(name, v.Name)
		s := p.variantSerializer(u, form, v, variantName, data)
		s.Fields = append(s.Fields, p.processField(discField, u, data))
		serializers = append(serializers, s)
		dispatch.Variants = append(dispatch.Variants, unionDispatchVariant{
			TypeName: variantName,
			Value:    v.Name,
		})
	}
	return serializers, dispatch
}

// variantSerializer returns the serializer of variant v of the union u, which has form,
// under name. It holds no discriminator.
func (p *Plugin) variantSerializer(
	u resolution.Type,
	form resolution.UnionForm,
	v resolution.UnionVariant,
	name string,
	data *templateData,
) serializerData {
	s := serializerData{
		Name:       name,
		HasExtends: true,
		Fields:     make([]fieldData, 0),
	}
	inherited, declared := resolver.VariantBases(form, v, "cpp", data.table)
	for _, ext := range inherited {
		if parent, ok := ext.Resolve(data.table); ok {
			s.ParentTypes = append(s.ParentTypes, parentTypeData{
				QualifiedName: p.resolveExtendsType(ext, parent, data),
			})
		}
	}
	if payload, ok := v.Type.Resolve(data.table); ok {
		if v.Inline {
			pform := resolution.MustForm[resolution.StructForm](payload)
			fields := append(slices.Clone(declared), pform.Fields...)
			for _, f := range fields {
				s.Fields = append(s.Fields, p.processField(f, payload, data))
			}
			checked := variantChecked(form, pform, declared, data)
			s.Checks = append(
				lessThans(
					checked,
					resolution.UnifiedVariantFields(u, v, data.table),
					resolution.InheritedFields(inherited, data.table),
				),
				ruleChecks(checked, data)...,
			)
		} else {
			s.ParentTypes = append(s.ParentTypes, parentTypeData{
				QualifiedName: p.resolveExtendsType(v.Type, payload, data),
			})
		}
	}
	return s
}

// variantChecked returns the fields that an inline variant checks: the base fields it
// declares, and its own fields, each restated one with the rules of its base field.
func variantChecked(
	form resolution.UnionForm,
	pform resolution.StructForm,
	declared []resolution.Field,
	data *templateData,
) []resolution.Field {
	bases := append(slices.Clone(form.Extends), pform.Extends...)
	parents := resolution.InheritedFields(bases, data.table)
	checked := slices.Clone(declared)
	for _, f := range pform.Fields {
		if pf, ok := parents[f.Name]; ok {
			f = resolution.MergeOverrideField(pf, f)
		}
		checked = append(checked, f)
	}
	return checked
}
