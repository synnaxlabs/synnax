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
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/oracle/domain/doc"
	"github.com/synnaxlabs/oracle/internal/casing"
	"github.com/synnaxlabs/oracle/plugin/domain"
	"github.com/synnaxlabs/oracle/plugin/go/internal/naming"
	"github.com/synnaxlabs/oracle/plugin/resolver"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// unionData is the template view of a discriminated union. A union renders as a
// sealed variant interface, one concrete struct per variant (each embedding the
// shared base and the variant payload), and a concrete wrapper struct that holds
// the active variant and owns internally-tagged JSON marshaling. The wrapper is
// what union-typed fields reference, so a union field round-trips like any other
// struct field.
type unionData struct {
	// Name is the wrapper struct name and the type union fields reference
	// (e.g. "Scale").
	Name string
	// Doc is the rendered documentation comment, if any.
	Doc string
	// InterfaceName is the sealed variant interface (e.g. "ScaleVariant").
	InterfaceName string
	// InterfaceDoc is the documentation comment of InterfaceName.
	InterfaceDoc string
	// Marker is the unexported sealing method (e.g. "isScaleVariant").
	Marker string
	// DiscType is the discriminator type (e.g. "ScaleType", or the borrowed enum).
	DiscType string
	// DiscDoc is the documentation comment of a discriminator type the union declares.
	DiscDoc string
	// BorrowsEnum reports that DiscType is a declared enum, so the union emits no
	// discriminator type or constants of its own.
	BorrowsEnum bool
	// DiscJSONName is the discriminator JSON tag (e.g. "type").
	DiscJSONName string
	// Variants lists every variant in declaration order.
	Variants []unionVariantData
	// Base is the struct every variant embeds (e.g. "BaseAIChannel"), set only when
	// resolver.SharedBase finds one. The wrapper then emits Base and SetBase.
	Base string
	// BaseField is the selector of Base's embedded field in each variant.
	BaseField string
	// TagMethod is the method that returns the tag of the active variant, or empty
	// when the union has none.
	TagMethod string
}

// unionVariantData is the template view of one variant of a discriminated union.
type unionVariantData struct {
	// TypeName is the concrete variant struct name (e.g. "ScaleLinear").
	TypeName string
	// ConstName is the discriminator constant (e.g. "ScaleTypeLinear").
	ConstName string
	// ConstDoc is the documentation comment of ConstName.
	ConstDoc string
	// Value is the discriminator string value (e.g. "linear").
	Value string
	// Doc is the rendered per-variant documentation comment, if any.
	Doc string
	// Embeds are the embedded type names contributing the variant's fields:
	// the union's shared base structs followed by the variant payload struct
	// (or, for inline variants, the payload's extends bases).
	Embeds []string
	// Fields are the variant's own fields, declared directly on the variant
	// struct. Populated only for inline variants, whose Synthetic payload has
	// no standalone type to embed.
	Fields []fieldData
	// Receiver is the receiver identifier used by the variant's generated methods.
	Receiver string
	// ValidateRecurse is the nested Validate calls the variant makes into its embedded
	// types and inline fields. An embed step carries an empty JSONName: its fields are
	// promoted to the variant's level, so they take no path segment.
	ValidateRecurse []recurseStepData
	// EnumChecks and ConstraintChecks are the variant's own inline fields' assertions,
	// mirroring the struct-level equivalents.
	EnumChecks       []enumCheckData
	ConstraintChecks []constraintCheckData
	// DefaultGroups is the variant's inline fields grouped by `@default group`, each
	// set only when all of its members are zero.
	DefaultGroups []defaultGroupData
	// SetSteps and SetFills are the nested SetDefaults calls and the assignments of
	// the variant's SetDefaults. The wrapper decodes a variant over them.
	SetSteps []recurseStepData
	SetFills []defaultFillData
	// NeedsValidate reports whether the variant emits Validate.
	NeedsValidate bool
}

// ValidatesVariants reports whether a variant of the union emits Validate.
func (u unionData) ValidatesVariants() bool {
	return slices.ContainsFunc(
		u.Variants,
		func(v unionVariantData) bool { return v.NeedsValidate },
	)
}

// SetDefaultsView returns the view of the variant's SetDefaults method.
func (v unionVariantData) SetDefaultsView() setDefaultsView {
	return setDefaultsView{
		Receiver: v.Receiver,
		Name:     v.TypeName,
		Steps:    v.SetSteps,
		Fills:    v.SetFills,
		Groups:   v.DefaultGroups,
	}
}

// interfaceDoc returns the documentation comment of a union's variant interface.
func interfaceDoc(union string) string {
	return fmt.Sprintf("is implemented by every %s variant.", union)
}

// discDoc returns the documentation comment of a union's discriminator type.
func discDoc(union, discJSONName string) string {
	return fmt.Sprintf(
		"is the %q value that selects a variant of %s.",
		discJSONName,
		union,
	)
}

// constDoc returns the documentation comment of a variant's discriminator constant:
// the variant's own documentation, or a description of the variant it selects.
func constDoc(variantDoc, variantType string) string {
	if variantDoc != "" {
		return variantDoc
	}
	return fmt.Sprintf("selects the %s variant.", variantType)
}

func processUnion(entry resolution.Type, data *templateData) (unionData, error) {
	form := resolution.MustForm[resolution.UnionForm](entry)
	// Use the raw schema name (with @go name override) so the wrapper matches
	// resolver.GetTypeName, which union-typed fields resolve through.
	name := entry.Name
	if override := domain.GetStringFromType(entry, "go", "name"); override != "" {
		name = override
	}
	data.AddExternal("encoding/json/v2")
	data.AddExternal("encoding/json/jsontext")
	data.AddExternal("github.com/synnaxlabs/x/errors")
	data.AddExternal(validateImportPath)

	discName := casing.FieldSnake(form.Discriminator)
	ud := unionData{
		Name:          name,
		Doc:           doc.Get(entry.Domains),
		InterfaceName: name + "Variant",
		InterfaceDoc:  interfaceDoc(name),
		Marker:        "is" + name + "Variant",
		DiscType:      name + "Type",
		DiscDoc:       discDoc(name, discName),
		DiscJSONName:  discName,
	}
	constName := func(v resolution.UnionVariant) string {
		return casing.VariantConstName(name, v.Name)
	}
	if form.BorrowsEnum() {
		ud.BorrowsEnum = true
		ud.DiscType = data.resolver.ResolveTypeRef(form.Enum, data.ctx)
		constName = borrowedConstName(name, form, data)
	}
	baseEmbeds := embedBases(form.Extends, data)
	if base, ok := resolver.SharedBase(form, "go", data.table); ok {
		parent, resolved := base.Resolve(data.table)
		if !resolved {
			panic(fmt.Sprintf("union %s extends unresolved base %s", name, base.Name))
		}
		ud.Base = resolveExtendsType(base, parent, data)
		ud.BaseField = embedFieldName(ud.Base)
	}
	if method, ok := naming.UnionTagMethod(form); ok {
		ud.TagMethod = method
	}
	if err := checkTagMethod(entry, form, ud); err != nil {
		return unionData{}, err
	}
	for _, v := range form.Variants {
		vd := unionVariantData{
			TypeName:  casing.VariantTypeName(name, v.Name),
			ConstName: constName(v),
			Value:     v.Name,
			Doc:       doc.Get(v.Domains),
		}
		vd.ConstDoc = constDoc(vd.Doc, vd.TypeName)
		if err := processVariant(&vd, form, v, baseEmbeds, data); err != nil {
			return unionData{}, err
		}
		ud.Variants = append(ud.Variants, vd)
	}
	return ud, nil
}

// borrowedConstName returns the Go name of a variant's constant when the union borrows
// an enum as its discriminator. An alias need not re-declare its enum's members, so it
// names them through the package that declares the enum.
func borrowedConstName(
	name string,
	form resolution.UnionForm,
	data *templateData,
) func(resolution.UnionVariant) string {
	enumType, enumRef, ok := resolution.Dealias(form.Enum, data.table)
	if !ok {
		panic(fmt.Sprintf(
			"union %s borrows unresolved enum %s as its discriminator",
			name, form.Enum.Name,
		))
	}
	prefix, _, _ := strings.Cut(
		data.resolver.ResolveTypeRef(enumRef, data.ctx), naming.GetGoName(enumType),
	)
	return func(v resolution.UnionVariant) string {
		return prefix + enumConstName(enumType, v.Name)
	}
}

func embedBases(refs []resolution.TypeRef, data *templateData) []embeddedType {
	var out []embeddedType
	for _, ext := range refs {
		parent, ok := ext.Resolve(data.table)
		if !ok {
			continue
		}
		out = append(
			out,
			embeddedType{ref: ext, rendered: resolveExtendsType(ext, parent, data)},
		)
	}
	return out
}

// checkTagMethod fails when the discriminator's getter has the name of a method that
// every union declares.
func checkTagMethod(
	entry resolution.Type,
	form resolution.UnionForm,
	ud unionData,
) error {
	methods := set.New(
		"MarshalJSONTo",
		"UnmarshalJSONFrom",
		"SetDefaults",
		"Validate",
	)
	if ud.Base != "" {
		methods.Add("Base", "SetBase")
	}
	if methods.Contains(ud.TagMethod) {
		return errors.Newf(
			"%s: the getter for the discriminator %s has the name of another union "+
				"method; rename the discriminator",
			entry.QualifiedName, form.Discriminator,
		)
	}
	return nil
}

// processVariant fills the embeds, fields, defaults, and validation of the variant vd.
func processVariant(
	vd *unionVariantData,
	form resolution.UnionForm,
	v resolution.UnionVariant,
	baseEmbeds []embeddedType,
	data *templateData,
) error {
	embeds := append([]embeddedType{}, baseEmbeds...)
	var inlineFields []resolution.Field
	if v.Inline {
		if payload, ok := v.Type.Resolve(data.table); ok {
			var err error
			embeds, inlineFields, err = processInlineVariant(vd, form, v, payload, data)
			if err != nil {
				return err
			}
		}
	} else {
		embeds = append(
			embeds,
			embeddedType{
				ref:      v.Type,
				rendered: data.resolver.ResolveTypeRef(v.Type, data.ctx),
			},
		)
	}
	for _, e := range embeds {
		vd.Embeds = append(vd.Embeds, e.rendered)
	}
	vd.SetSteps = setDefaultsSteps(embeds, inlineFields, data)
	vd.ValidateRecurse = embedRecurseSteps(
		embeds,
		inlineFields,
		data,
		validateRule,
	)
	vd.Receiver = receiverName(
		vd.TypeName, hasLoops(vd.ValidateRecurse, vd.ConstraintChecks),
	)
	vd.NeedsValidate = len(vd.ValidateRecurse) > 0 ||
		len(vd.EnumChecks) > 0 || len(vd.ConstraintChecks) > 0
	addRecurseImports(vd.ValidateRecurse, data)
	return nil
}

// processInlineVariant adds the fields of an inline variant's payload to vd. It returns
// the variant's embedded bases and its inline fields.
func processInlineVariant(
	vd *unionVariantData,
	form resolution.UnionForm,
	v resolution.UnionVariant,
	payload resolution.Type,
	data *templateData,
) ([]embeddedType, []resolution.Field, error) {
	pform := resolution.MustForm[resolution.StructForm](payload)
	inherited, declared := resolver.VariantBases(form, v, "go", data.table)
	embeds := embedBases(inherited, data)
	inlineFields := append(slices.Clone(declared), pform.Fields...)
	// A field that only restates an inherited default keeps the embedded parent's
	// declaration and contributes a fill alone.
	defaultOnly := resolver.DefaultOnlyOverrides(inherited, pform.Fields, data.table)
	parents := resolution.InheritedFields(inherited, data.table)
	siblings := slices.Clone(inlineFields)
	for _, ref := range inherited {
		if base, _, ok := resolution.Dealias(ref, data.table); ok {
			siblings = append(siblings, resolution.UnifiedFields(base, data.table)...)
		}
	}
	for _, f := range inlineFields {
		if err := checkHeldEmbedded(vd.TypeName, f, data); err != nil {
			return nil, nil, err
		}
		if !defaultOnly.Contains(f.Name) {
			vd.Fields = append(vd.Fields, processField(f, data))
		}
		fd := data.forField(f)
		if defaultGroupName(f) == "" {
			fills := goDefaultFills(f, fd)
			if defaultOnly.Contains(f.Name) {
				fills = overrideFills(f, fd)
			}
			vd.SetFills = append(vd.SetFills, fills...)
		}
		if validateSkip(f, fd) {
			continue
		}
		if chk, ok := goEnumCheck(f, fd); ok {
			vd.EnumChecks = append(vd.EnumChecks, chk)
		}
		vd.ConstraintChecks = append(
			vd.ConstraintChecks,
			goConstraintChecks(f, defaultOnly.Contains(f.Name), fd)...,
		)
		parent := restated(f, defaultOnly, parents)
		if chk, ok := goLessThanCheck(f, siblings, parent); ok {
			vd.ConstraintChecks = append(vd.ConstraintChecks, chk)
		}
		if chk, ok := goPatternCheck(f, parent, data); ok {
			vd.ConstraintChecks = append(vd.ConstraintChecks, chk)
		}
		if !defaultOnly.Contains(f.Name) {
			vd.ConstraintChecks = append(vd.ConstraintChecks, itemChecks(f, data)...)
		}
	}
	vd.DefaultGroups = goDefaultGroups(inlineFields, data)
	return embeds, inlineFields, nil
}

// embeddedType pairs an embedded type reference with its rendered Go type, so the
// recursion predicate can inspect the type while the field selector is derived from
// the rendered name.
type embeddedType struct {
	ref      resolution.TypeRef
	rendered string
}

// embedRecurseSteps returns the nested-method steps for a type that embeds others: a
// value step per embedded type that (transitively) needs the method, followed by the
// steps for any direct fields. Embed steps carry no JSONName, since an embedded type's
// fields are promoted to the embedder's level and take no Validate path segment.
func embedRecurseSteps(
	embeds []embeddedType,
	inlineFields []resolution.Field,
	data *templateData,
	rule methodRule,
) []recurseStepData {
	var steps []recurseStepData
	for _, e := range embeds {
		if resolvesToMethodType(e.ref, data) &&
			typeNeedsMethod(e.ref, data, set.New[string](), rule) {
			steps = append(
				steps,
				recurseStepData{GoName: embedFieldName(e.rendered), Kind: recurseValue},
			)
		}
	}
	refs := lo.Map(embeds, func(e embeddedType, _ int) resolution.TypeRef {
		return e.ref
	})
	// The embedded parent already reaches a field that only restates its default.
	defaultOnly := resolver.DefaultOnlyOverrides(refs, inlineFields, data.table)
	for _, f := range inlineFields {
		fd := data.forField(f)
		if rule.skip(f, fd) || defaultOnly.Contains(f.Name) {
			continue
		}
		if step, ok := goRecurseStep(f, fd, rule); ok {
			steps = append(steps, step)
		}
	}
	return steps
}

// embedFieldName derives the Go field selector for an embedded type from its rendered
// type expression, dropping any package qualifier and type arguments (spatial.Bounds ->
// Bounds, Box[Item] -> Box).
func embedFieldName(rendered string) string {
	if i := strings.IndexByte(rendered, '['); i >= 0 {
		rendered = rendered[:i]
	}
	if _, name, ok := strings.CutLast(rendered, "."); ok {
		return name
	}
	return rendered
}

// enumConstName returns the Go constant of the enum member whose value is value, as
// the enum's own package declares it. The analyzer guarantees a member exists for
// every variant of a union that borrows the enum, so a miss is a generator bug.
func enumConstName(enumType resolution.Type, value string) string {
	form := resolution.MustForm[resolution.EnumForm](enumType)
	for _, m := range form.Values {
		if m.StringValue() == value {
			return naming.GetGoName(enumType) + naming.GetEnumValueName(m)
		}
	}
	panic(fmt.Sprintf("enum %s has no member with value %q", enumType.Name, value))
}
