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
	"fmt"
	"slices"

	"github.com/synnaxlabs/oracle/domain/doc"
	"github.com/synnaxlabs/oracle/domain/omit"
	"github.com/synnaxlabs/oracle/domain/validation"
	"github.com/synnaxlabs/oracle/internal/casing"
	"github.com/synnaxlabs/oracle/plugin/cpp/keywords"
	cppnaming "github.com/synnaxlabs/oracle/plugin/cpp/naming"
	"github.com/synnaxlabs/oracle/plugin/domain"
	"github.com/synnaxlabs/oracle/plugin/enum"
	"github.com/synnaxlabs/oracle/plugin/resolver"
	"github.com/synnaxlabs/oracle/resolution"
)

// unionData is the template view of a discriminated union's std::variant alias.
// The variant structs themselves are emitted as ordinary struct declarations
// ahead of the alias so they pick up the standard parse/to_json members.
type unionData struct {
	// Name is the union alias name (e.g. "Scale").
	Name string
	// SnakeName is the snake_case form used for the free parse function
	// (e.g. "scale" -> parse_scale).
	SnakeName string
	// Doc is the rendered documentation comment, if any.
	Doc string
	// DiscJSON is the discriminator JSON field name (e.g. "type").
	DiscJSON string
	// Variants holds the dispatch info for each variant.
	Variants []unionVariantData
	// ProtoType is the qualified protobuf wrapper message, set when HasProto.
	ProtoType string
	// HasProto marks a union that translates to and from a protobuf message.
	HasProto bool
	// Base is the struct every variant inherits (e.g. "BaseAIChannel"), set only when
	// resolver.SharedBase finds one. The union then gets a base() accessor.
	Base string
}

// unionVariantData is the template view of one variant for the dispatch alias.
type unionVariantData struct {
	// TypeName is the variant struct name (e.g. "ScaleLinear").
	TypeName string
	// Value is the discriminator string value (e.g. "linear").
	Value string
}

// processUnion builds the variant struct declarations and the std::variant
// alias for a discriminated union. Each variant struct carries the
// discriminator as a defaulted std::string field followed by the flattened
// base and variant fields, so the existing struct template and JSON codec
// handle it like any other struct.
func (p *Plugin) processUnion(
	entry resolution.Type,
	data *templateData,
) ([]structData, unionData) {
	form := resolution.MustForm[resolution.UnionForm](entry)
	name := domain.GetName(entry, "cpp")
	data.AddSystem("variant")
	data.AddSystem("string")

	discField := keywords.Escape(casing.FieldSnake(form.Discriminator))
	ud := unionData{
		Name:      name,
		SnakeName: casing.FieldSnake(name),
		Doc:       doc.Get(entry.Domains),
		DiscJSON:  casing.FieldSnake(form.Discriminator),
	}
	if hasPBFlag(entry) && !omit.IsSkipped(entry, "pb") {
		if msg, ok := addProtoMessage(entry, data); ok {
			ud.HasProto = true
			ud.ProtoType = msg.typ
		}
	}

	ud.Base = p.unionBase(name, form, data)

	enumType, _, borrows := resolution.Dealias(form.Enum, data.table)
	borrows = borrows && form.BorrowsEnum()
	if borrows && enumType.FilePath != data.filePath {
		if path := enum.FindOutputPath(enumType, data.table, "cpp"); path != "" {
			data.AddInternal(path + "/types.gen.h")
		}
	}
	variants := make([]structData, 0, len(form.Variants))
	for _, v := range form.Variants {
		variantName := cppnaming.VariantTypeName(name, v.Name)
		discDefault := fmt.Sprintf("%q", v.Name)
		if borrows {
			discDefault = p.borrowedDiscriminator(name, v.Name, enumType, data)
		}
		sd := structData{
			Name: variantName,
			Doc:  doc.Get(v.Domains),
			Fields: []fieldData{{
				Name:         discField,
				CppType:      "std::string",
				DefaultValue: discDefault,
			}},
		}
		p.addVariantBody(&sd, entry, form, v, ud.HasProto, data)
		sd.HasExtends = len(sd.ExtendsTypes) > 0
		data.AddInternal("x/cpp/json/json.h")
		variants = append(variants, sd)
		ud.Variants = append(ud.Variants, unionVariantData{
			TypeName: variantName,
			Value:    v.Name,
		})
	}
	return variants, ud
}

// unionBase returns the C++ type of the struct every variant of the union inherits, or
// "" when the variants share no base.
func (p *Plugin) unionBase(
	name string,
	form resolution.UnionForm,
	data *templateData,
) string {
	base, ok := resolver.SharedBase(form, "cpp", data.table)
	if !ok {
		return ""
	}
	parent, resolved := base.Resolve(data.table)
	if !resolved {
		panic(fmt.Sprintf("union %s extends unresolved base %s", name, base.Name))
	}
	return p.resolveExtendsType(base, parent, data)
}

// borrowedDiscriminator returns the discriminator default of the variant value of the
// union name, written as the member of the borrowed enum enumType.
func (p *Plugin) borrowedDiscriminator(
	name string,
	value string,
	enumType resolution.Type,
	data *templateData,
) string {
	member, ok := enumMember(enumType, value)
	if !ok {
		panic(fmt.Sprintf(
			"union %s variant %q has no member in enum %s",
			name, value, enumType.Name,
		))
	}
	return p.defaultRenderer(data).EnumVariant(validation.EnumVariant{
		Type:    enumType,
		Variant: member,
	})
}

// addVariantBody adds the bases, payload fields, and protobuf message of the variant v
// to sd. hasProto reports whether the union translates to protobuf.
func (p *Plugin) addVariantBody(
	sd *structData,
	entry resolution.Type,
	form resolution.UnionForm,
	v resolution.UnionVariant,
	hasProto bool,
	data *templateData,
) {
	inherited, declared := resolver.VariantBases(form, v, "cpp", data.table)
	for _, ext := range inherited {
		if parent, ok := ext.Resolve(data.table); ok {
			sd.ExtendsTypes = append(
				sd.ExtendsTypes,
				p.resolveExtendsType(ext, parent, data),
			)
		}
	}
	message, _, ok := resolution.Dealias(v.Type, data.table)
	if !ok {
		return
	}
	payload, _ := v.Type.Resolve(data.table)
	// The variant translates against its payload message: a synthetic one for an inline
	// body, the referenced struct's own message otherwise.
	if hasProto {
		ns, _ := cppnaming.VariantPBNamespace(entry, v, message)
		sd.HasProto = true
		sd.ProtoNamespace = ns
		sd.ProtoClass = cppnaming.PBName(message)
		data.addProtoDecl(ns, sd.ProtoClass)
		sd.ProtoType = fmt.Sprintf("%s::%s", ns, sd.ProtoClass)
	}
	if !v.Inline {
		sd.ExtendsTypes = append(
			sd.ExtendsTypes,
			p.resolveExtendsType(v.Type, payload, data),
		)
		return
	}
	pform := resolution.MustForm[resolution.StructForm](payload)
	// A field that only restates an inherited default keeps the base's member; the new
	// default moves into a generated constructor.
	defaultOnly := resolver.DefaultOnlyOverrides(inherited, pform.Fields, data.table)
	for _, f := range append(slices.Clone(declared), pform.Fields...) {
		fd := p.processField(f, payload, data)
		if !defaultOnly.Contains(f.Name) {
			sd.Fields = append(sd.Fields, fd)
			continue
		}
		if fd.DefaultValue == "" {
			continue
		}
		sd.InheritedDefaults = append(
			sd.InheritedDefaults,
			inheritedDefaultData{Name: fd.Name, Value: fd.DefaultValue},
		)
	}
}

// enumMember returns the member of enumType whose value is value. The analyzer
// guarantees one exists for every variant of a union that borrows the enum.
func enumMember(enumType resolution.Type, value string) (resolution.EnumValue, bool) {
	form := resolution.MustForm[resolution.EnumForm](enumType)
	for _, m := range form.Values {
		if m.StringValue() == value {
			return m, true
		}
	}
	return resolution.EnumValue{}, false
}
