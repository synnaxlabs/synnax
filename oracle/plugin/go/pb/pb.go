// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package pb provides an Oracle plugin that generates protobuf translator functions
// for the pb/ subdirectory pattern. It produces translator.gen.go files that convert
// between Go domain types and protobuf types.
package pb

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/oracle/domain/key"
	"github.com/synnaxlabs/oracle/domain/omit"
	"github.com/synnaxlabs/oracle/internal/casing"
	"github.com/synnaxlabs/oracle/plugin"
	"github.com/synnaxlabs/oracle/plugin/enum"
	"github.com/synnaxlabs/oracle/plugin/go/internal/imports"
	"github.com/synnaxlabs/oracle/plugin/go/internal/naming"
	"github.com/synnaxlabs/oracle/plugin/go/internal/typemap"
	goprimitives "github.com/synnaxlabs/oracle/plugin/go/primitives"
	gotypes "github.com/synnaxlabs/oracle/plugin/go/types"
	"github.com/synnaxlabs/oracle/plugin/gomod"
	"github.com/synnaxlabs/oracle/plugin/internal/arrays"
	"github.com/synnaxlabs/oracle/plugin/output"
	"github.com/synnaxlabs/oracle/plugin/pb/instance"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/pluralize"
	"github.com/synnaxlabs/x/set"
)

var primitiveMapper = goprimitives.Mapper()

// Plugin generates protobuf translator functions for the pb/ subdirectory pattern.
type Plugin struct{ Options Options }

// Options configures the go/pb plugin.
type Options struct {
	// TranslatorFilenamePattern is the filename pattern for translator files.
	TranslatorFilenamePattern string
}

// DefaultOptions returns the default plugin options.
func DefaultOptions() Options {
	return Options{
		TranslatorFilenamePattern: "translator.gen.go",
	}
}

// New creates a new go/pb plugin with the given options.
func New(opts Options) *Plugin { return &Plugin{Options: opts} }

// Name returns the plugin identifier.
func (*Plugin) Name() string { return "go/pb" }

// Domains returns the domains this plugin handles.
func (*Plugin) Domains() []string { return []string{"pb"} }

// Requires returns plugin dependencies.
func (*Plugin) Requires() []string { return []string{"go/types", "pb/types"} }

// Generate produces translator functions for structs with @pb flag.
func (p *Plugin) Generate(req *plugin.Request) (*plugin.Response, error) {
	req = req.OmitFields("pb")
	resp := &plugin.Response{Files: make([]plugin.File, 0)}
	outputs, err := p.collectOutputs(req)
	if err != nil {
		return nil, err
	}
	for _, outputPath := range outputs.order {
		structs := outputs.structs[outputPath]
		typeDefs := outputs.typeDefs[outputPath]
		unions := outputs.unions[outputPath]
		// CollectNamespaceEnums with FindPBOutputPath respects each enum's own @pb
		// opt-in (HasPB) and FilePath, so an enum declared in a different schema that
		// happens to share this namespace name does not bleed into this output.
		enums := enum.CollectNamespaceEnums(
			outputs.namespace(outputPath),
			outputPath,
			req.Resolutions,
			"pb",
			enum.FindPBOutputPath,
		)
		content, err := p.generateFile(
			outputPath,
			structs,
			typeDefs,
			unions,
			enums,
			req,
		)
		if err != nil {
			return nil, errors.Wrapf(err, "failed to generate %s", outputPath)
		}
		if len(content) > 0 {
			resp.Files = append(resp.Files, plugin.File{
				Path: fmt.Sprintf(
					"%s/%s",
					outputPath,
					p.Options.TranslatorFilenamePattern,
				),
				Content: content,
			})
		}
	}

	return resp, nil
}

// pbOutputs groups the types that generate translators by pb output path.
type pbOutputs struct {
	structs  map[string][]resolution.Type
	typeDefs map[string][]resolution.Type
	unions   map[string][]resolution.Type
	// enumOnly maps an output path whose schema declares only enums to its namespace.
	enumOnly map[string]string
	// order lists each output path once, in the order it was first seen.
	order []string
}

func (p *Plugin) collectOutputs(req *plugin.Request) (*pbOutputs, error) {
	o := &pbOutputs{
		structs:  make(map[string][]resolution.Type),
		typeDefs: make(map[string][]resolution.Type),
		unions:   make(map[string][]resolution.Type),
		enumOnly: make(map[string]string),
	}
	if err := o.addStructs(req); err != nil {
		return nil, err
	}
	if err := o.addTypeDefs(p, req); err != nil {
		return nil, err
	}
	if err := o.addUnions(req); err != nil {
		return nil, err
	}
	o.addEnumOnly(req)
	return o, nil
}

func validateOutputPath(req *plugin.Request, outputPath, kind, name string) error {
	if req.RepoRoot == "" {
		return nil
	}
	if err := req.ValidateOutputPath(outputPath); err != nil {
		return errors.Wrapf(err, "invalid output path for %s %s", kind, name)
	}
	return nil
}

func (o *pbOutputs) addStructs(req *plugin.Request) error {
	for _, entry := range req.Resolutions.StructTypes() {
		outputPath := output.GetPBPath(entry)
		if outputPath == "" {
			continue
		}
		if omit.IsSkipped(entry, "pb") || omit.IsType(entry, "go") {
			continue
		}
		if err := validateOutputPath(
			req,
			outputPath,
			"struct",
			entry.Name,
		); err != nil {
			return err
		}
		if _, exists := o.structs[outputPath]; !exists {
			o.order = append(o.order, outputPath)
		}
		o.structs[outputPath] = append(o.structs[outputPath], entry)
	}
	return nil
}

func (o *pbOutputs) addTypeDefs(p *Plugin, req *plugin.Request) error {
	for _, entry := range req.Resolutions.DistinctTypes() {
		outputPath := output.GetPBPath(entry)
		if outputPath == "" {
			continue
		}
		if omit.IsSkipped(entry, "pb") || omit.IsType(entry, "go") {
			continue
		}
		form, ok := entry.Form.(resolution.DistinctForm)
		if !ok {
			continue
		}
		if !p.isStructWrappingTypedef(form.Base, req.Resolutions) {
			continue
		}
		if err := validateOutputPath(
			req,
			outputPath,
			"typedef",
			entry.Name,
		); err != nil {
			return err
		}
		_, hasStruct := o.structs[outputPath]
		if _, exists := o.typeDefs[outputPath]; !exists && !hasStruct {
			o.order = append(o.order, outputPath)
		}
		o.typeDefs[outputPath] = append(o.typeDefs[outputPath], entry)
	}
	return nil
}

func (o *pbOutputs) addUnions(req *plugin.Request) error {
	for _, entry := range req.Resolutions.UnionTypes() {
		outputPath := output.GetPBPath(entry)
		if outputPath == "" {
			continue
		}
		if omit.IsSkipped(entry, "pb") || omit.IsType(entry, "go") {
			continue
		}
		if err := validateOutputPath(req, outputPath, "union", entry.Name); err != nil {
			return err
		}
		_, hasStruct := o.structs[outputPath]
		_, hasTypeDef := o.typeDefs[outputPath]
		if _, exists := o.unions[outputPath]; !exists && !hasStruct && !hasTypeDef {
			o.order = append(o.order, outputPath)
		}
		o.unions[outputPath] = append(o.unions[outputPath], entry)
	}
	return nil
}

// addEnumOnly registers pb output paths for schemas that opt into @pb but declare only
// enums (no structs or distinct typedefs). Cross-namespace fields referencing these
// enums depend on the foreign translator existing; without this pass the schema
// produces nothing and the dependent schema fails to compile against its missing
// import.
func (o *pbOutputs) addEnumOnly(req *plugin.Request) {
	for _, e := range req.Resolutions.EnumTypes() {
		if omit.IsSkipped(e, "pb") || omit.IsType(e, "go") {
			continue
		}
		outputPath := enum.FindPBOutputPath(e, req.Resolutions)
		if outputPath == "" {
			continue
		}
		if _, hasStruct := o.structs[outputPath]; hasStruct {
			continue
		}
		if _, hasTypeDef := o.typeDefs[outputPath]; hasTypeDef {
			continue
		}
		if _, hasUnion := o.unions[outputPath]; hasUnion {
			continue
		}
		if _, alreadyRegistered := o.enumOnly[outputPath]; alreadyRegistered {
			continue
		}
		o.enumOnly[outputPath] = e.Namespace
		o.order = append(o.order, outputPath)
	}
}

// namespace returns the namespace of the types that generate into outputPath.
func (o *pbOutputs) namespace(outputPath string) string {
	if structs := o.structs[outputPath]; len(structs) > 0 {
		return structs[0].Namespace
	}
	if typeDefs := o.typeDefs[outputPath]; len(typeDefs) > 0 {
		return typeDefs[0].Namespace
	}
	if unions := o.unions[outputPath]; len(unions) > 0 {
		return unions[0].Namespace
	}
	return o.enumOnly[outputPath]
}

// isStructWrappingTypedef checks if a typeRef ultimately resolves to a struct type.
func (p *Plugin) isStructWrappingTypedef(
	typeRef resolution.TypeRef,
	table *resolution.Table,
) bool {
	resolved, ok := typeRef.Resolve(table)
	if !ok {
		return false
	}
	if _, isStruct := resolved.Form.(resolution.StructForm); isStruct {
		return true
	}
	if aliasForm, isAlias := resolved.Form.(resolution.AliasForm); isAlias {
		return p.isStructWrappingTypedef(aliasForm.Target, table)
	}
	return false
}

func (p *Plugin) generateFile(
	outputPath string,
	structs []resolution.Type,
	typeDefs []resolution.Type,
	unions []resolution.Type,
	enums []resolution.Type,
	req *plugin.Request,
) ([]byte, error) {
	namespace, filePath := schemaOf(structs, typeDefs, unions)
	parentGoPath := strings.TrimSuffix(outputPath, "/pb")

	data := &templateData{
		Package:               "pb",
		OutputPath:            outputPath,
		ParentGoPath:          parentGoPath,
		Namespace:             namespace,
		filePath:              filePath,
		Translators:           make([]translatorData, 0, len(structs)),
		GenericTranslators:    make([]genericTranslatorData, 0),
		EnumTranslators:       make([]enumTranslatorData, 0),
		DelegationTranslators: make([]delegationTranslatorData, 0),
		Manager:               imports.NewManager(),
		repoRoot:              req.RepoRoot,
		table:                 req.Resolutions,
		usedEnums:             make(map[string]*resolution.Type),
		instances:             make(set.Set[string]),
		pbAliases:             make(map[string]string),
		pbAliasPaths:          make(map[string]string),
	}

	parentImportPath := resolveGoImportPath(parentGoPath, req.RepoRoot)
	parentAlias := naming.DerivePackageName(parentGoPath)
	data.AddInternal(parentAlias, parentImportPath)
	data.parentAlias = parentAlias

	p.addStructTranslators(structs, data)
	if err := p.addUnionTranslators(unions, data); err != nil {
		return nil, err
	}
	p.addEnumTranslators(enums, outputPath, data)
	p.addDelegationTranslators(typeDefs, data)

	if len(data.Translators) == 0 && len(data.GenericTranslators) == 0 &&
		len(data.EnumTranslators) == 0 &&
		len(data.DelegationTranslators) == 0 &&
		len(data.UnionTranslators) == 0 {
		return nil, nil
	}

	if conflicts := data.Conflicts(); len(conflicts) > 0 {
		return nil, errors.Newf("import alias conflicts: %v", conflicts)
	}
	return plugin.Render(translatorFileTemplate, data)
}

// schemaOf returns the namespace and the schema file of the first type in groups, or
// empty strings when groups holds no type.
func schemaOf(groups ...[]resolution.Type) (namespace, filePath string) {
	for _, types := range groups {
		if len(types) > 0 {
			return types[0].Namespace, types[0].FilePath
		}
	}
	return "", ""
}

func (p *Plugin) addStructTranslators(structs []resolution.Type, data *templateData) {
	for _, s := range structs {
		if omit.IsSkipped(s, "pb") || omit.IsType(s, "go") {
			continue
		}
		form, ok := s.Form.(resolution.StructForm)
		if !ok {
			continue
		}
		if form.IsGeneric() {
			genericTranslator := p.processGenericStructForTranslation(s, form, data)
			if genericTranslator != nil {
				data.GenericTranslators = append(
					data.GenericTranslators,
					*genericTranslator,
				)
			}
		} else {
			translator := p.processStructForTranslation(s, data)
			if translator != nil {
				data.Translators = append(data.Translators, *translator)
			}
		}
	}
}

func (p *Plugin) addUnionTranslators(
	unions []resolution.Type,
	data *templateData,
) error {
	for _, u := range unions {
		form, ok := u.Form.(resolution.UnionForm)
		if !ok {
			return errors.Newf(
				"union %s has unexpected form %T in the resolution table",
				u.Name,
				u.Form,
			)
		}
		ut, err := p.processUnionForTranslation(u, form, data)
		if err != nil {
			return errors.Wrapf(err, "failed to process union %s", u.Name)
		}
		data.UnionTranslators = append(data.UnionTranslators, *ut)
		p.addInlineVariantTranslators(u, form, data)
	}
	if len(data.UnionTranslators) > 0 {
		data.AddExternal("github.com/synnaxlabs/x/errors")
		data.AddExternal("github.com/synnaxlabs/x/validate")
	}
	return nil
}

// addInlineVariantTranslators adds a payload translator for each inline variant of u.
// Inline variants have no standalone Go payload type, so their payload message
// translates against the variant member itself: the member declares the payload's
// fields directly (and promotes base-embed fields), so field access lines up with the
// payload message.
func (p *Plugin) addInlineVariantTranslators(
	u resolution.Type,
	form resolution.UnionForm,
	data *templateData,
) {
	goName := naming.GetGoName(u)
	for _, v := range form.Variants {
		if !v.Inline {
			continue
		}
		payload, ok := v.Type.Resolve(data.table)
		if !ok {
			continue
		}
		if _, ok = payload.Form.(resolution.StructForm); !ok {
			continue
		}
		pt := p.processStructForTranslation(payload, data)
		// The translator is named after the member, not the payload message: a union
		// composed from this one inherits the variant and generates its own member
		// translator against the same payload message, so payload-message naming would
		// collide.
		memberName := casing.VariantTypeName(goName, v.Name)
		pt.Name = memberName
		pt.SliceName = p.sliceName(memberName, data.OutputPath, data.table)
		pt.GoType = fmt.Sprintf("%s.%s", data.parentAlias, memberName)
		pt.GoTypeShort = memberName
		data.Translators = append(data.Translators, *pt)
	}
}

func (p *Plugin) addEnumTranslators(
	enums []resolution.Type,
	outputPath string,
	data *templateData,
) {
	for i := range enums {
		e := enums[i]
		if omit.IsSkipped(e, "pb") || omit.IsType(e, "go") ||
			resolution.DropsUnknown(e) {
			continue
		}
		enumPBPath := output.GetPBPath(e)
		if enumPBPath != "" && enumPBPath != outputPath {
			continue
		}
		data.usedEnums[e.QualifiedName] = &e
	}

	enumKeys := make([]string, 0, len(data.usedEnums))
	for k := range data.usedEnums {
		enumKeys = append(enumKeys, k)
	}
	slices.Sort(enumKeys)
	for _, k := range enumKeys {
		enumTranslator := p.generateEnumTranslator(data.usedEnums[k], data)
		if enumTranslator != nil {
			data.EnumTranslators = append(data.EnumTranslators, *enumTranslator)
		}
	}

	if len(data.EnumTranslators) > 0 {
		data.AddExternal("github.com/synnaxlabs/x/errors")
	}
}

func (p *Plugin) addDelegationTranslators(
	typeDefs []resolution.Type,
	data *templateData,
) {
	for _, td := range typeDefs {
		if omit.IsSkipped(td, "pb") || omit.IsType(td, "go") {
			continue
		}
		form, ok := td.Form.(resolution.DistinctForm)
		if !ok {
			continue
		}
		delegator := p.processDelegationTranslator(td, form, data)
		if delegator != nil {
			data.DelegationTranslators = append(data.DelegationTranslators, *delegator)
		}
	}
}

// unionTranslatorData holds data for translating a discriminated union between its Go
// sealed-interface form and its protobuf oneof wrapper message.
type unionTranslatorData struct {
	Name        string
	SliceName   string
	GoType      string
	PBType      string
	GoTypeShort string
	PBTypeShort string
	// Bases lists the union's extends bases, which nest as message fields on the
	// wrapper and translate through the bases' own translator functions.
	Bases []unionBaseTranslatorData
	// Variants lists every variant in declaration order.
	Variants []unionVariantTranslatorData
}

// BasesHaveError reports whether the translators of a base return an error.
func (u unionTranslatorData) BasesHaveError() bool {
	return lo.SomeBy(
		u.Bases,
		func(b unionBaseTranslatorData) bool { return b.HasError },
	)
}

// unionBaseTranslatorData holds data for one extends base of a union translator.
type unionBaseTranslatorData struct {
	// GoEmbed is the embedded base field on the Go variant struct (e.g. "TabBase").
	GoEmbed string
	// PBGoName is the protoc-generated Go field for the base message on the wrapper
	// (e.g. "TabBase" for proto field "tab_base").
	PBGoName string
	// ToPB and FromPB are the base struct's translator functions.
	ToPB   string
	FromPB string
	// HasError is true when ToPB and FromPB return an error.
	HasError bool
}

type unionVariantTranslatorData struct {
	// GoVariantType is the qualified Go variant struct (e.g.
	// "schematic.NodeConfigCap").
	GoVariantType string
	// PBWrapper is the protoc-generated oneof wrapper type (e.g. "NodeConfig_Cap").
	PBWrapper string
	// PBField is the field name inside the oneof wrapper (e.g. "Cap").
	PBField string
	// IsInline marks an inline variant: the payload translators take the variant member
	// itself rather than an embedded payload field.
	IsInline bool
	// PayloadGoField is the embedded payload field on the Go variant struct. Empty for
	// inline variants.
	PayloadGoField string
	// PayloadToPB and PayloadFromPB are the payload struct's translator functions.
	PayloadToPB   string
	PayloadFromPB string
	// PayloadHasError is true when PayloadToPB and PayloadFromPB return an error.
	PayloadHasError bool
}

// processUnionForTranslation builds the translator view for a discriminated union: a
// nil-variant-aware ToPB that switches on the Go variant type and sets the
// corresponding protobuf oneof wrapper, and the inverse FromPB.
func (p *Plugin) processUnionForTranslation(
	u resolution.Type,
	form resolution.UnionForm,
	data *templateData,
) (*unionTranslatorData, error) {
	goName := naming.GetGoName(u)
	pbName := getPBName(u)
	if pbName == "" {
		pbName = u.Name
	}
	ut := &unionTranslatorData{
		Name:        pbName,
		SliceName:   p.sliceName(pbName, data.OutputPath, data.table),
		GoType:      fmt.Sprintf("%s.%s", data.parentAlias, goName),
		PBType:      pbName,
		GoTypeShort: goName,
		PBTypeShort: pbName,
	}
	for _, ext := range form.Extends {
		target, _, ok := resolution.Dealias(ext, data.table)
		if !ok {
			return nil, errors.Newf("union %s: unresolved base %s", u.Name, ext.Name)
		}
		if _, isStruct := target.Form.(resolution.StructForm); !isStruct {
			continue
		}
		// An alias base embeds under its own name but translates through the struct it
		// stands for.
		base, _ := ext.Resolve(data.table)
		prefix, baseName := p.resolvePBTranslatorInfo(target, data)
		ut.Bases = append(ut.Bases, unionBaseTranslatorData{
			GoEmbed:  naming.GetGoName(base),
			PBGoName: protocGoName(base.Name),
			ToPB:     prefix + baseName + "ToPB",
			FromPB:   prefix + baseName + "FromPB",
			HasError: !isHand(target, data.table),
		})
	}
	for _, v := range form.Variants {
		target, _, ok := resolution.Dealias(v.Type, data.table)
		if !ok {
			return nil, errors.Newf(
				"union %s variant %q: unresolved payload type",
				u.Name,
				v.Name,
			)
		}
		ut.Variants = append(
			ut.Variants,
			p.unionVariant(goName, pbName, v, target, data),
		)
	}
	return ut, nil
}

// unionVariant returns the translator data of union variant v, whose payload resolves
// to target.
func (p *Plugin) unionVariant(
	goName, pbName string,
	v resolution.UnionVariant,
	target resolution.Type,
	data *templateData,
) unionVariantTranslatorData {
	pbField := protocGoName(v.Name)
	vt := unionVariantTranslatorData{
		GoVariantType: fmt.Sprintf(
			"%s.%s",
			data.parentAlias,
			casing.VariantTypeName(goName, v.Name),
		),
		PBWrapper: fmt.Sprintf("%s_%s", pbName, pbField),
		PBField:   pbField,
		IsInline:  v.Inline,
	}
	if v.Inline {
		// Inline payload translators are member-typed and generated locally for each
		// union that carries the variant, so they are referenced without a package
		// prefix.
		memberName := casing.VariantTypeName(goName, v.Name)
		vt.PayloadToPB = memberName + "ToPB"
		vt.PayloadFromPB = memberName + "FromPB"
		vt.PayloadHasError = true
		return vt
	}
	payload, _ := v.Type.Resolve(data.table)
	prefix, payloadName := p.resolvePBTranslatorInfo(target, data)
	vt.PayloadGoField = naming.GetGoName(payload)
	vt.PayloadToPB = prefix + payloadName + "ToPB"
	vt.PayloadFromPB = prefix + payloadName + "FromPB"
	vt.PayloadHasError = !isHand(target, data.table)
	return vt
}

// protocGoName returns the Go name that protoc-gen-go gives the proto field that
// pb/types declares for the schema field name. It mirrors protoc-gen-go's GoCamelCase,
// which keeps an underscore that a digit follows (a_1 becomes A_1), and adds a trailing
// underscore to each name that protoc-gen-go reserves for a field.
func protocGoName(name string) string {
	goName := protocCamelCase(name)
	switch goName {
	case "Reset", "String", "ProtoMessage", "Marshal", "Unmarshal",
		"ExtensionRangeArray", "ExtensionMap", "Descriptor":
		return goName + "_"
	}
	return goName
}

func protocCamelCase(name string) string {
	s := casing.FieldSnake(name)
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '_' && i == 0:
			b.WriteByte('X')
		case c == '_' && i+1 < len(s) && isASCIILower(s[i+1]):
		case c >= '0' && c <= '9':
			b.WriteByte(c)
		default:
			if isASCIILower(c) {
				c -= 'a' - 'A'
			}
			b.WriteByte(c)
			for ; i+1 < len(s) && isASCIILower(s[i+1]); i++ {
				b.WriteByte(s[i+1])
			}
		}
	}
	return b.String()
}

func isASCIILower(c byte) bool { return c >= 'a' && c <= 'z' }

// resolveUnionTranslatorName returns the package prefix and function base name for a
// union's pb translator, adding the cross-package import when the union lives in a
// different proto package.
func (p *Plugin) resolveUnionTranslatorName(
	u resolution.Type,
	data *templateData,
) (prefix, name string) {
	name = getPBName(u)
	if name == "" {
		name = u.Name
	}
	pbPath := output.GetPBPath(u)
	if u.FilePath != data.filePath || (pbPath != "" && pbPath != data.OutputPath) {
		alias := data.pbAlias(u.Namespace, pbPath)
		prefix = alias + "."
	}
	return prefix, name
}

func (p *Plugin) processStructForTranslation(
	s resolution.Type,
	data *templateData,
) *translatorData {
	if _, ok := s.Form.(resolution.AliasForm); ok {
		return nil
	}

	goName := naming.GetGoName(s)

	pbName := getPBName(s)
	if pbName == "" {
		pbName = s.Name
	}

	translator := &translatorData{
		Name:           pbName,
		SliceName:      p.sliceName(pbName, data.OutputPath, data.table),
		GoType:         fmt.Sprintf("%s.%s", data.parentAlias, goName),
		PBType:         pbName,
		GoTypeShort:    goName,
		PBTypeShort:    pbName,
		Fields:         make([]fieldTranslatorData, 0),
		ErrorFields:    make([]fieldTranslatorData, 0),
		OptionalFields: make([]fieldTranslatorData, 0),
		Defaults:       mayHaveDefaults(s, data.table, set.New[string]()),
	}
	if translator.Defaults {
		data.AddInternal("defaults", "github.com/synnaxlabs/x/defaults")
	}

	for _, field := range resolution.UnifiedFields(s, data.table) {
		fieldData := p.processFieldForTranslation(s, field, data)
		switch {
		case fieldData.IsOptional:
			translator.OptionalFields = append(translator.OptionalFields, fieldData)
		case fieldData.HasError || fieldData.HasBackwardError:
			translator.ErrorFields = append(translator.ErrorFields, fieldData)
		default:
			translator.Fields = append(translator.Fields, fieldData)
		}
	}

	return translator
}

func (p *Plugin) processFieldForTranslation(
	owner resolution.Type,
	field resolution.Field,
	data *templateData,
) fieldTranslatorData {
	goName := gotypes.FieldSelector(owner, field, data.table)
	pbName := protocGoName(field.Name)

	isOptional := field.Optional
	isOptionalStruct := isOptional && isMessageType(field.Type, data.table)
	isOptionalEnum := isOptional && isEnumType(field.Type, data.table)

	forwardExpr, backwardExpr, backwardCast, hasError, hasBackwardError := p.generateFieldConversion(
		goName,
		field,
		data,
	)

	fd := fieldTranslatorData{
		GoName:           goName,
		PBName:           pbName,
		ForwardExpr:      forwardExpr,
		BackwardExpr:     backwardExpr,
		BackwardCast:     backwardCast,
		IsOptional:       isOptional,
		IsOptionalStruct: isOptionalStruct,
		IsOptionalEnum:   isOptionalEnum,
		HasError:         hasError,
		HasBackwardError: hasBackwardError,
		IsMessage: !isOptional && !arrays.IsArray(field.Type, data.table) &&
			isMessageType(field.Type, data.table),
	}

	typeRef := dealiasPrimitive(field.Type, data.table)

	p.setPtrConversion(&fd, field, data)

	// Maps whose value type does not survive a direct copy (numeric primitives that
	// widen, opaque records that bridge through structpb.Struct, struct values that
	// have their own pb translator) require element-wise conversion loops. Force into
	// OptionalFields so the template renders a nil-guarded loop rather than a direct
	// struct initializer assignment.
	if typeRef.Name == "Map" && len(typeRef.TypeArgs) == 2 {
		if mvc := p.buildMapValueConversion(typeRef, data); mvc != nil {
			fd.MapValueConversion = mvc
			fd.IsOptional = true
			fd.ForwardExpr = ""
			fd.BackwardExpr = ""
		}
	}

	p.setOptionalListConversion(&fd, field, typeRef, data)
	return fd
}

// setOptionalListConversion sets an optional list field to convert through its nullable
// wrapper message in proto (see pb/types). The forward converts the slice (to be
// wrapped in &Wrapper{Values: ...}); the backward reads from <pbField>.Values. A nil
// slice maps to a nil wrapper.
func (p *Plugin) setOptionalListConversion(
	fd *fieldTranslatorData,
	field resolution.Field,
	typeRef resolution.TypeRef,
	data *templateData,
) {
	if !field.Optional {
		return
	}
	// Proto holds a fixed-size byte array as optional bytes, not in a wrapper.
	if arrays.IsFixedSizeUint8(typeRef, data.table) {
		fd.IsOptionalFixedBytes = true
		return
	}
	if !arrays.IsArray(typeRef, data.table) || arrays.IsNested(typeRef, data.table) {
		return
	}
	f, b, e, be := p.generateArrayConversion(
		field,
		data,
		"r."+fd.GoName,
		"pb."+fd.PBName+".Values",
	)
	addOptionalList(fd, typeRef, data)
	fd.ForwardExpr = f
	fd.BackwardExpr = b
	fd.HasError = e
	fd.HasBackwardError = be
}

// addOptionalList marks fd as an optional list, which proto wraps in a nullable
// message. Protobuf decodes an empty list as nil, so the backward conversion keeps a
// present list through xpb.ListValues.
func addOptionalList(
	fd *fieldTranslatorData,
	list resolution.TypeRef,
	data *templateData,
) {
	fd.IsOptionalArrayWrapper = true
	fd.WrapperName = arrays.OptionalWrapperName(list, data.Namespace, data.table)
	data.AddInternal("xpb", "github.com/synnaxlabs/x/pb")
}

// setPtrConversion sets an optional field to convert through its dereferenced value
// (e.g. *channel.Key <-> *uint32) when Go holds a primitive, or a distinct type over
// one, behind a pointer and proto holds it as another type.
func (p *Plugin) setPtrConversion(
	fd *fieldTranslatorData,
	field resolution.Field,
	data *templateData,
) {
	if !field.Optional || typemap.Nilable(field.Type, data.table) {
		return
	}
	ref := dealiasPrimitive(field.Type, data.table)
	resolved, _, _ := resolution.Dealias(ref, data.table)
	form, isDistinct := resolved.Form.(resolution.DistinctForm)
	base := ref.Name
	if isDistinct {
		base = dealiasPrimitive(form.Base, data.table).Name
	}
	// Proto holds these plain primitives as another type.
	retyped := primitiveNeedsConversion(base) || base == "uuid" || base == "any"
	if !resolution.IsPrimitive(base) || (!isDistinct && !retyped) {
		return
	}
	fd.NeedsPtrConversion = true
	// Proto holds an optional scalar behind a pointer, and any as bytes.
	fd.PBIndirect = base != "any"
	goField, pbField := "*r."+fd.GoName, "pb."+fd.PBName
	if fd.PBIndirect {
		pbField = "*" + pbField
	}
	var fwd, bwd, cast string
	var fwdErr, bwdErr bool
	if isDistinct {
		fwd, bwd, cast, fwdErr, bwdErr = p.generateTypeDefConversion(
			resolved,
			form,
			data,
			goField,
			pbField,
		)
	} else {
		if base == "uuid" {
			// A method call dereferences the pointer itself.
			goField = "r." + fd.GoName
		}
		fwd, bwd, fwdErr, bwdErr = p.generatePrimitiveConversion(
			base,
			goField,
			pbField,
			data,
		)
	}
	fd.ForwardExpr, fd.BackwardExpr, fd.BackwardCast = fwd, bwd, cast
	fd.HasError, fd.HasBackwardError = fwdErr, bwdErr
}

// buildMapValueConversion returns the per-element conversion data for a Map field whose
// value type does not round-trip directly between the Go domain type and the proto wire
// type. Returns nil when no conversion is needed (the caller should fall back to direct
// field copy).
func (p *Plugin) buildMapValueConversion(
	typeRef resolution.TypeRef, data *templateData,
) *mapValueConversionData {
	keyRef := typeRef.TypeArgs[0]
	if isStringEnum(keyRef, data) {
		return p.enumKeyMapConversion(typeRef, data)
	}
	if isUUID(keyRef, data) {
		return p.uuidKeyMapConversion(typeRef, data)
	}
	if resolved, ok := distinctKey(keyRef, data); ok {
		return p.distinctKeyMapConversion(typeRef, resolved, data)
	}
	keyName := dealiasPrimitive(keyRef, data.table).Name
	mvc := p.buildMapElementConversion(typeRef, data)
	if !narrowPrimitive(keyName) {
		return mvc
	}
	keyType := primitiveToProtoType(keyName)
	goKeyType := p.primitiveGoType(keyName, data)
	mvc = directMapConversion(mvc, keyType, typeRef, data)
	if mvc == nil {
		return nil
	}
	mvc.GoMapType = "map[" + goKeyType + strings.TrimPrefix(
		mvc.GoMapType,
		"map["+keyType,
	)
	mvc.ForwardKeyExpr = keyType + "(k)"
	mvc.BackwardKeyExpr = narrowBackward(goKeyType, "k", data)
	mvc.BackwardKeyHasError = true
	return mvc
}

// distinctKey returns the distinct type that ref resolves to when it is a distinct type
// over a primitive that converts to its proto type by a cast.
func distinctKey(
	ref resolution.TypeRef,
	data *templateData,
) (resolution.Type, bool) {
	resolved, _, _ := resolution.Dealias(ref, data.table)
	_, isDistinct := resolved.Form.(resolution.DistinctForm)
	return resolved, isDistinct &&
		castablePrimitive(key.ResolvePrimitive(ref, data.table))
}

// distinctKeyMapConversion returns the conversion data of a Map field whose key is the
// distinct type resolved, which proto holds as the key's base primitive.
func (p *Plugin) distinctKeyMapConversion(
	typeRef resolution.TypeRef,
	resolved resolution.Type,
	data *templateData,
) *mapValueConversionData {
	base := key.ResolvePrimitive(typeRef.TypeArgs[0], data.table)
	keyType := primitiveToProtoType(base)
	mvc := directMapConversion(
		p.buildMapElementConversion(typeRef, data),
		keyType,
		typeRef,
		data,
	)
	if mvc == nil {
		return nil
	}
	goKeyType, ok := p.qualifiedDistinctGoName(resolved, data)
	if !ok {
		return nil
	}
	mvc.GoMapType = "map[" + goKeyType + strings.TrimPrefix(
		mvc.GoMapType,
		"map["+keyType,
	)
	mvc.ForwardKeyExpr = keyType + "(k)"
	if narrowPrimitive(base) {
		mvc.BackwardKeyExpr = narrowBackward(goKeyType, "k", data)
		mvc.BackwardKeyHasError = true
	} else {
		mvc.BackwardKeyExpr = goKeyType + "(k)"
	}
	return mvc
}

// enumKeyMapConversion returns the conversion data of a Map field whose key is a
// string enum, which proto holds as a string. The backward conversion refuses a key
// that no member of the enum has.
func (p *Plugin) enumKeyMapConversion(
	typeRef resolution.TypeRef, data *templateData,
) *mapValueConversionData {
	const keyType = "string"
	mvc := directMapConversion(
		p.buildMapElementConversion(typeRef, data),
		keyType,
		typeRef,
		data,
	)
	if mvc == nil {
		return nil
	}
	goKeyType := p.resolveGoTypeLiteral(typeRef.TypeArgs[0], data)
	data.AddInternal("xpb", "github.com/synnaxlabs/x/pb")
	mvc.GoMapType = "map[" + goKeyType + strings.TrimPrefix(
		mvc.GoMapType,
		"map["+keyType,
	)
	mvc.ForwardKeyExpr = keyType + "(k)"
	mvc.BackwardKeyExpr = "xpb.Enum[" + goKeyType + "](k)"
	mvc.BackwardKeyHasError = true
	return mvc
}

// uuidKeyMapConversion returns the conversion data of a Map field whose key is a UUID,
// which proto holds as a string. The backward conversion refuses a key that does not
// parse.
func (p *Plugin) uuidKeyMapConversion(
	typeRef resolution.TypeRef, data *templateData,
) *mapValueConversionData {
	const keyType = "string"
	mvc := directMapConversion(
		p.buildMapElementConversion(typeRef, data),
		keyType,
		typeRef,
		data,
	)
	if mvc == nil {
		return nil
	}
	goKeyType, ok := p.uuidGoType(typeRef.TypeArgs[0], data)
	if !ok {
		return nil
	}
	mvc.GoMapType = "map[" + goKeyType + strings.TrimPrefix(
		mvc.GoMapType,
		"map["+keyType,
	)
	mvc.ForwardKeyExpr = "uuid.UUID(k).String()"
	mvc.BackwardKeyExpr = uuidBackward(goKeyType, "k")
	mvc.BackwardKeyHasError = true
	return mvc
}

// isUUID reports whether ref resolves to a UUID through aliases and distinct types.
func isUUID(ref resolution.TypeRef, data *templateData) bool {
	return key.ResolvePrimitive(ref, data.table) == "uuid"
}

// uuidGoType returns the Go type of ref, which resolves to a UUID, as the file's Go
// code refers to it.
func (p *Plugin) uuidGoType(
	ref resolution.TypeRef,
	data *templateData,
) (string, bool) {
	data.AddExternal("uuid")
	resolved, ok := ref.Resolve(data.table)
	return p.uuidElemGoName(ref, resolved, ok, data)
}

// uuidBackward returns the conversion of the proto string pbField to the UUID Go type
// goType, which returns an error when the string does not parse.
func uuidBackward(goType, pbField string) string {
	if goType == "uuid.UUID" {
		return "uuid.Parse(" + pbField + ")"
	}
	return fmt.Sprintf(
		"func() (%s, error) { u, err := uuid.Parse(%s); return %s(u), err }()",
		goType,
		pbField,
		goType,
	)
}

// directMapConversion returns mvc, or, when mvc is nil, the conversion data of a map
// whose values copy directly. It returns nil when the values need a conversion that
// mvc does not hold.
func directMapConversion(
	mvc *mapValueConversionData,
	keyType string,
	typeRef resolution.TypeRef,
	data *templateData,
) *mapValueConversionData {
	if mvc != nil {
		return mvc
	}
	valType := dealiasPrimitive(typeRef.TypeArgs[1], data.table).Name
	if valType == "bytes" {
		valType = "[]byte"
	} else if !castablePrimitive(valType) || primitiveNeedsConversion(valType) {
		return nil
	}
	return &mapValueConversionData{
		GoMapType:         fmt.Sprintf("map[%s]%s", keyType, valType),
		PBMapType:         fmt.Sprintf("map[%s]%s", keyType, valType),
		ForwardValueExpr:  "v",
		BackwardValueExpr: "v",
	}
}

// isStringEnum reports whether ref resolves to an enum with string members.
func isStringEnum(ref resolution.TypeRef, data *templateData) bool {
	resolved, _, ok := resolution.Dealias(ref, data.table)
	if !ok {
		return false
	}
	form, isEnum := resolved.Form.(resolution.EnumForm)
	return isEnum && !form.IsIntEnum
}

// narrowPrimitive reports whether the Go type of a primitive is narrower than its proto
// type, so that a cast from proto can drop bits.
func narrowPrimitive(name string) bool {
	switch name {
	case "int8", "int16", "uint8", "uint12", "uint16":
		return true
	}
	return false
}

// narrowBackward returns the conversion of the proto integer pbField to the narrower Go
// type goType, which returns an error when the value does not fit.
func narrowBackward(goType, pbField string, data *templateData) string {
	data.AddInternal("xpb", "github.com/synnaxlabs/x/pb")
	return "xpb.Narrow[" + goType + "](" + pbField + ")"
}

// narrowArrayBackward returns the element by element conversion of the proto integer
// array pbField to an array of the narrower Go type goType.
func narrowArrayBackward(goType, pbField string, data *templateData) string {
	return fmt.Sprintf(`func() ([]%s, error) {
		result := make([]%s, len(%s))
		for i, v := range %s {
			var err error
			if result[i], err = %s; err != nil {
				return nil, err
			}
		}
		return result, nil
	}()`, goType, goType, pbField, pbField, narrowBackward(goType, "v", data))
}

// castablePrimitive reports whether a primitive has the same Go type as its proto
// type, or converts to it by a plain cast.
func castablePrimitive(name string) bool {
	switch name {
	case "bool", "string", "float32", "float64",
		"int8", "int16", "int32", "int64",
		"uint8", "uint12", "uint16", "uint20", "uint32", "uint64":
		return true
	}
	return false
}

// buildMapElementConversion returns the per-value conversion data of a Map field, with
// the proto key type on both sides. Returns nil when the values copy directly.
func (p *Plugin) buildMapElementConversion(
	typeRef resolution.TypeRef, data *templateData,
) *mapValueConversionData {
	keyType := mapKeyProtoType(typeRef.TypeArgs[0], data)
	valArg := dealiasPrimitive(typeRef.TypeArgs[1], data.table)

	if isUUID(valArg, data) {
		return p.uuidMapElementConversion(keyType, valArg, data)
	}
	if e, ok := p.opaqueElemConversion(valArg, data); ok {
		return &mapValueConversionData{
			GoMapType:         fmt.Sprintf("map[%s]%s", keyType, e.goType),
			PBMapType:         fmt.Sprintf("map[%s]%s", keyType, e.pbType),
			ForwardValueExpr:  e.forward,
			BackwardValueExpr: e.backward,
			ForwardHasError:   e.forwardHasError,
		}
	}
	if resolution.IsPrimitive(valArg.Name) {
		return p.primitiveMapElementConversion(keyType, valArg.Name, data)
	}

	if inst, ok := instance.Of(valArg, data.Namespace, data.table); ok {
		p.addInstance(inst, data)
		return &mapValueConversionData{
			GoMapType: fmt.Sprintf(
				"map[%s]%s", keyType, p.instanceGoType(inst, data),
			),
			PBMapType:         fmt.Sprintf("map[%s]*%s", keyType, inst.Name),
			ForwardValueExpr:  inst.Name + "ToPB(v)",
			BackwardValueExpr: inst.Name + "FromPB(v)",
			ForwardHasError:   true,
			BackwardHasError:  true,
		}
	}
	resolved, _, ok := resolution.Dealias(valArg, data.table)
	if !ok {
		return nil
	}
	if d, ok := p.resolveDistinctStruct(valArg, data); ok {
		return &mapValueConversionData{
			GoMapType:         fmt.Sprintf("map[%s]%s", keyType, d.goType),
			PBMapType:         fmt.Sprintf("map[%s]*%s", keyType, d.translator),
			ForwardValueExpr:  d.forward("v"),
			BackwardValueExpr: d.backward("v"),
			ForwardHasError:   d.hasError,
			BackwardHasError:  d.hasError,
		}
	}
	if form, isDistinct := resolved.Form.(resolution.DistinctForm); isDistinct {
		return p.distinctMapElementConversion(keyType, resolved, form, data)
	}
	return p.declaredMapElementConversion(keyType, valArg, resolved, data)
}

// mapKeyProtoType returns the proto type of the map key keyRef.
func mapKeyProtoType(keyRef resolution.TypeRef, data *templateData) string {
	if _, ok := distinctKey(keyRef, data); ok {
		return primitiveToProtoType(key.ResolvePrimitive(keyRef, data.table))
	}
	if isStringEnum(keyRef, data) || isUUID(keyRef, data) {
		return "string"
	}
	return primitiveToProtoType(dealiasPrimitive(keyRef, data.table).Name)
}

// uuidMapElementConversion returns the per-value conversion data of a Map field whose
// values valArg are uuids. It returns nil when valArg has no Go type.
func (p *Plugin) uuidMapElementConversion(
	keyType string,
	valArg resolution.TypeRef,
	data *templateData,
) *mapValueConversionData {
	goValType, ok := p.uuidGoType(valArg, data)
	if !ok {
		return nil
	}
	return &mapValueConversionData{
		GoMapType:         fmt.Sprintf("map[%s]%s", keyType, goValType),
		PBMapType:         fmt.Sprintf("map[%s]string", keyType),
		ForwardValueExpr:  "uuid.UUID(v).String()",
		BackwardValueExpr: uuidBackward(goValType, "v"),
		BackwardHasError:  true,
	}
}

// declaredMapElementConversion returns the per-value conversion data of a Map field
// whose values valArg resolve to the enum, union, or struct resolved. It returns nil
// when the values copy directly.
func (p *Plugin) declaredMapElementConversion(
	keyType string,
	valArg resolution.TypeRef,
	resolved resolution.Type,
	data *templateData,
) *mapValueConversionData {
	switch resolved.Form.(type) {
	case resolution.EnumForm:
		goValType, ok := p.qualifiedDistinctGoName(resolved, data)
		if !ok {
			return nil
		}
		pbName := p.enumPBName(resolved, data)
		return &mapValueConversionData{
			GoMapType:         fmt.Sprintf("map[%s]%s", keyType, goValType),
			PBMapType:         fmt.Sprintf("map[%s]%s", keyType, pbName),
			ForwardValueExpr:  pbName + "ToPB(v)",
			BackwardValueExpr: pbName + "FromPB(v)",
			ForwardHasError:   true,
			BackwardHasError:  true,
		}
	case resolution.UnionForm:
		goValType := p.resolveGoTypeLiteral(valArg, data)
		prefix, name := p.resolveUnionTranslatorName(resolved, data)
		return translatedMapElementConversion(keyType, goValType, prefix+name, true)
	case resolution.StructForm:
		goValType := p.resolveGoTypeLiteral(valArg, data)
		prefix, name := p.resolvePBTranslatorInfo(resolved, data)
		return translatedMapElementConversion(
			keyType,
			goValType,
			prefix+name,
			!isHand(resolved, data.table),
		)
	}
	return nil
}

// translatedMapElementConversion returns the per-value conversion data of a Map field
// whose values of Go type goValType convert through the pb translator named translator,
// which returns an error when hasError is true.
func translatedMapElementConversion(
	keyType, goValType, translator string,
	hasError bool,
) *mapValueConversionData {
	return &mapValueConversionData{
		GoMapType:         fmt.Sprintf("map[%s]%s", keyType, goValType),
		PBMapType:         fmt.Sprintf("map[%s]*%s", keyType, translator),
		ForwardValueExpr:  translator + "ToPB(v)",
		BackwardValueExpr: translator + "FromPB(v)",
		ForwardHasError:   hasError,
		BackwardHasError:  hasError,
	}
}

// genericTypeParams returns the template data and the names of the type parameters in
// params that have no default.
func genericTypeParams(params []resolution.TypeParam) ([]typeParamData, []string) {
	typeParams := make([]typeParamData, 0, len(params))
	typeParamNames := make([]string, 0, len(params))
	for _, tp := range resolution.NonDefaultedTypeParams(params) {
		typeParams = append(
			typeParams,
			typeParamData{Name: tp.Name, Constraint: typemap.TypeParamConstraint(tp)},
		)
		typeParamNames = append(typeParamNames, tp.Name)
	}
	return typeParams, typeParamNames
}

// primitiveMapElementConversion returns the per-value conversion data of a Map field
// whose values are the primitive valName, or nil when the values copy directly.
func (p *Plugin) primitiveMapElementConversion(
	keyType, valName string, data *templateData,
) *mapValueConversionData {
	if valName == "record" {
		data.AddInternal(
			"msgpack",
			"github.com/synnaxlabs/x/encoding/msgpack",
		)
		data.AddExternal("google.golang.org/protobuf/types/known/structpb")
		return &mapValueConversionData{
			GoMapType:         fmt.Sprintf("map[%s]msgpack.EncodedJSON", keyType),
			PBMapType:         fmt.Sprintf("map[%s]*structpb.Struct", keyType),
			ForwardValueExpr:  "structpb.NewStruct(v)",
			BackwardValueExpr: "msgpack.EncodedJSON(v.AsMap())",
			ForwardHasError:   true,
		}
	}
	if !primitiveNeedsConversion(valName) {
		return nil
	}
	fwd, bwd, _, bwdErr := p.generatePrimitiveConversion(valName, "v", "v", data)
	return &mapValueConversionData{
		GoMapType: fmt.Sprintf(
			"map[%s]%s",
			keyType,
			p.primitiveGoType(valName, data),
		),
		PBMapType: fmt.Sprintf(
			"map[%s]%s",
			keyType,
			primitiveToProtoType(valName),
		),
		ForwardValueExpr:  fwd,
		BackwardValueExpr: bwd,
		BackwardHasError:  bwdErr,
	}
}

// distinctMapElementConversion returns the per-value conversion data of a Map field
// whose values are the distinct type resolved, or nil when its base is not a castable
// primitive.
func (p *Plugin) distinctMapElementConversion(
	keyType string,
	resolved resolution.Type,
	form resolution.DistinctForm,
	data *templateData,
) *mapValueConversionData {
	base := dealiasPrimitive(form.Base, data.table)
	if !castablePrimitive(base.Name) {
		return nil
	}
	goValType, ok := p.qualifiedDistinctGoName(resolved, data)
	if !ok {
		return nil
	}
	protoType := primitiveToProtoType(base.Name)
	mvc := &mapValueConversionData{
		GoMapType:         fmt.Sprintf("map[%s]%s", keyType, goValType),
		PBMapType:         fmt.Sprintf("map[%s]%s", keyType, protoType),
		ForwardValueExpr:  protoType + "(v)",
		BackwardValueExpr: goValType + "(v)",
	}
	if narrowPrimitive(base.Name) {
		mvc.BackwardValueExpr = narrowBackward(goValType, "v", data)
		mvc.BackwardHasError = true
	}
	return mvc
}

func (p *Plugin) processGenericStructForTranslation(
	s resolution.Type,
	form resolution.StructForm,
	data *templateData,
) *genericTranslatorData {
	if _, ok := s.Form.(resolution.AliasForm); ok {
		return nil
	}

	goName := naming.GetGoName(s)

	pbName := getPBName(s)
	if pbName == "" {
		pbName = s.Name
	}

	typeParams, typeParamNames := genericTypeParams(form.TypeParams)

	// anypb is only referenced from translator signatures of structs whose generics
	// survive default-substitution; for fully-defaulted generics the emitted translator
	// is concrete and the import would be unused.
	if len(typeParamNames) > 0 {
		data.AddExternal("google.golang.org/protobuf/types/known/anypb")
	}

	goTypeBase := fmt.Sprintf("%s.%s", data.parentAlias, goName)
	goTypeWithParams := goTypeBase
	if len(typeParamNames) > 0 {
		goTypeWithParams = fmt.Sprintf(
			"%s[%s]",
			goTypeBase,
			strings.Join(typeParamNames, ", "),
		)
	}

	translator := &genericTranslatorData{
		Name:            pbName,
		SliceName:       p.sliceName(pbName, data.OutputPath, data.table),
		GoType:          goTypeWithParams,
		PBType:          pbName,
		GoTypeShort:     goName,
		PBTypeShort:     pbName,
		TypeParams:      typeParams,
		Fields:          make([]fieldTranslatorData, 0),
		ErrorFields:     make([]fieldTranslatorData, 0),
		TypeParamFields: make([]fieldTranslatorData, 0),
		OptionalFields:  make([]fieldTranslatorData, 0),
	}

	for _, field := range resolution.UnifiedFields(s, data.table) {
		fieldData, isTypeParam := p.processGenericFieldForTranslation(s, field, data)
		switch {
		case isTypeParam:
			translator.TypeParamFields = append(translator.TypeParamFields, fieldData)
		case fieldData.IsOptional:
			translator.OptionalFields = append(translator.OptionalFields, fieldData)
		case fieldData.HasError || fieldData.HasBackwardError:
			translator.ErrorFields = append(translator.ErrorFields, fieldData)
		default:
			translator.Fields = append(translator.Fields, fieldData)
		}
	}

	return translator
}

func (p *Plugin) processGenericFieldForTranslation(
	owner resolution.Type,
	field resolution.Field,
	data *templateData,
) (fieldTranslatorData, bool) {
	goName := gotypes.FieldSelector(owner, field, data.table)
	pbName := protocGoName(field.Name)
	typeRef := field.Type

	isOptional := field.Optional

	if typeRef.IsTypeParam() && typeRef.TypeParam != nil {
		if typeRef.TypeParam.HasDefault() {
			resolved := field
			resolved.Type = *typeRef.TypeParam.Default
			return p.processFieldForTranslation(owner, resolved, data), false
		}
		return typeParamField(goName, pbName, typeRef.TypeParam.Name, isOptional)
	}

	forwardExpr, backwardExpr, backwardCast, hasError, hasBackwardError := p.generateFieldConversion(
		goName,
		field,
		data,
	)
	isOptionalStruct := isOptional && isMessageType(typeRef, data.table)

	fd := fieldTranslatorData{
		GoName:           goName,
		PBName:           pbName,
		ForwardExpr:      forwardExpr,
		BackwardExpr:     backwardExpr,
		BackwardCast:     backwardCast,
		IsOptional:       isOptional,
		IsOptionalStruct: isOptionalStruct,
		IsOptionalEnum:   isOptional && isEnumType(typeRef, data.table),
		HasError:         hasError,
		HasBackwardError: hasBackwardError,
	}

	p.setPtrConversion(&fd, field, data)
	if !setTypeParamListConversion(&fd, typeRef, data) {
		p.setOptionalListConversion(&fd, field, typeRef, data)
	}
	return fd, false
}

// typeParamField returns the translator data of a field whose type is the type
// parameter paramName, and whether the field goes in the type-parameter fields. An
// optional value is a pointer in Go and a nullable Any in proto.
func typeParamField(
	goName, pbName, paramName string,
	isOptional bool,
) (fieldTranslatorData, bool) {
	converterFunc := "translate" + paramName
	goFieldName := "r." + goName
	pbFieldName := "pb." + pbName
	if isOptional {
		return fieldTranslatorData{
			GoName:             goName,
			PBName:             pbName,
			ForwardExpr:        fmt.Sprintf("%s(*%s)", converterFunc, goFieldName),
			BackwardExpr:       fmt.Sprintf("%s(%s)", converterFunc, pbFieldName),
			IsOptional:         true,
			NeedsPtrConversion: true,
			HasError:           true,
			HasBackwardError:   true,
		}, false
	}
	return fieldTranslatorData{
		GoName:           goName,
		PBName:           pbName,
		ForwardExpr:      fmt.Sprintf("%s(%s)", converterFunc, goFieldName),
		BackwardExpr:     fmt.Sprintf("%s(%s)", converterFunc, pbFieldName),
		IsOptional:       isOptional,
		IsOptionalStruct: false,
		HasError:         true,
		HasBackwardError: true,
	}, true
}

// setTypeParamListConversion sets a list of a type parameter's values to translate each
// one with its converter. It returns false when typeRef is not such a list.
func setTypeParamListConversion(
	fd *fieldTranslatorData,
	typeRef resolution.TypeRef,
	data *templateData,
) bool {
	elem, ok := arrays.ElementType(typeRef, data.table)
	if !ok || !arrays.IsArray(typeRef, data.table) || !elem.IsTypeParam() ||
		elem.TypeParam == nil || elem.TypeParam.HasDefault() {
		return false
	}
	data.AddExternal("github.com/samber/lo")
	name := elem.TypeParam.Name
	pbValues := "pb." + fd.PBName
	if fd.IsOptional {
		addOptionalList(fd, typeRef, data)
		pbValues += ".Values"
	}
	fd.ForwardExpr = fmt.Sprintf(
		"lo.MapErr(r.%s, func(v %s, _ int) (*anypb.Any, error) { "+
			"return translate%s(v) })",
		fd.GoName,
		name,
		name,
	)
	fd.BackwardExpr = fmt.Sprintf(
		"lo.MapErr(%s, func(v *anypb.Any, _ int) (%s, error) { "+
			"return translate%s(v) })",
		pbValues,
		name,
		name,
	)
	fd.HasError, fd.HasBackwardError = true, true
	return true
}

func (p *Plugin) processDelegationTranslator(
	td resolution.Type,
	form resolution.DistinctForm,
	data *templateData,
) *delegationTranslatorData {
	goName := naming.GetGoName(td)

	typeParams, typeParamNames := genericTypeParams(form.TypeParams)

	goType := genericGoType(data.parentAlias, goName, typeParamNames)

	actualStruct, _, ok := resolution.Dealias(form.Base, data.table)
	if !ok {
		return nil
	}

	underlyingGoName := naming.GetGoName(actualStruct)
	underlyingGoAlias, underlyingPBPrefix, ok := addUnderlyingImports(
		actualStruct,
		data,
	)
	if !ok {
		return nil
	}

	if len(typeParams) > 0 {
		data.AddExternal("google.golang.org/protobuf/types/known/anypb")
	}

	underlyingGoType := genericGoType(
		underlyingGoAlias,
		underlyingGoName,
		typeParamNames,
	)

	underlyingPBName := getPBName(actualStruct)
	if underlyingPBName == "" {
		underlyingPBName = actualStruct.Name
	}

	return &delegationTranslatorData{
		Name:                       goName,
		GoType:                     goType,
		TypeParams:                 typeParams,
		UnderlyingName:             underlyingPBName,
		UnderlyingGoType:           underlyingGoType,
		UnderlyingPBType:           underlyingPBPrefix + underlyingPBName,
		UnderlyingTranslatorPrefix: underlyingPBPrefix,
		HasError:                   !isHand(actualStruct, data.table),
	}
}

// genericGoType returns the Go type name in the package alias, instantiated with the
// type parameters typeParamNames when there are any.
func genericGoType(alias, name string, typeParamNames []string) string {
	if len(typeParamNames) == 0 {
		return fmt.Sprintf("%s.%s", alias, name)
	}
	return fmt.Sprintf("%s.%s[%s]", alias, name, strings.Join(typeParamNames, ", "))
}

// addUnderlyingImports imports the Go and pb packages of the struct that a delegating
// typedef wraps, unless they are the packages of the file, and returns the Go alias and
// the prefix of the pb names. It returns false when either package is unknown.
func addUnderlyingImports(
	actualStruct resolution.Type,
	data *templateData,
) (goAlias, pbPrefix string, ok bool) {
	underlyingPBPath := output.GetPBPath(actualStruct)
	if underlyingPBPath == "" {
		_, underlyingPBPath = findStructWithPB(actualStruct, data.table)
		if underlyingPBPath == "" {
			return "", "", false
		}
	}
	underlyingGoPath := output.GetPath(actualStruct, "go")
	if underlyingGoPath == "" {
		return "", "", false
	}
	goAlias = data.parentAlias
	if underlyingGoPath != data.ParentGoPath {
		goAlias = naming.DerivePackageAlias(underlyingGoPath, data.parentAlias)
		data.AddInternal(goAlias, resolveGoImportPath(underlyingGoPath, data.repoRoot))
	}
	if underlyingPBPath == data.OutputPath {
		return goAlias, "", true
	}
	pbAlias := goAlias + "_pb"
	data.AddInternal(pbAlias, resolveGoImportPath(underlyingPBPath, data.repoRoot))
	return goAlias, pbAlias + ".", true
}

func (p *Plugin) generateFixedSizeUint8ArrayConversion(
	typeRef resolution.TypeRef,
	data *templateData,
	goField, pbField string,
) (forward, backward string) {
	// A plain [N]uint8 copies back, since a []byte may not have length N.
	plainForward := goField + "[:]"
	plainBackward := fmt.Sprintf(
		"func() (a [%d]uint8) { copy(a[:], %s); return a }()",
		*arrays.Size(typeRef, data.table),
		pbField,
	)
	resolved, ok := typeRef.Resolve(data.table)
	if !ok {
		return plainForward, plainBackward
	}

	goOutput := output.GetPath(resolved, "go")
	if goOutput == "" {
		return plainForward, plainBackward
	}

	importPath := resolveGoImportPath(goOutput, data.repoRoot)

	alias := naming.DerivePackageName(goOutput)
	data.AddInternal(alias, importPath)

	forward = goField + ".Bytes()"
	backward = fmt.Sprintf("%s.FromBytes(%s)", alias, pbField)

	return forward, backward
}

func (p *Plugin) generateFieldConversion(
	goName string,
	field resolution.Field,
	data *templateData,
) (forward, backward, backwardCast string, hasError, hasBackwardError bool) {
	typeRef := dealiasPrimitive(field.Type, data.table)
	goFieldName := "r." + goName
	pbFieldName := "pb." + protocGoName(field.Name)

	if arrays.IsFixedSizeUint8(typeRef, data.table) {
		f, b := p.generateFixedSizeUint8ArrayConversion(
			typeRef,
			data,
			goFieldName,
			pbFieldName,
		)
		return f, b, "", false, false
	}

	if arrays.IsArray(typeRef, data.table) {
		f, b, e, be := p.generateArrayConversion(field, data, goFieldName, pbFieldName)
		return f, b, "", e, be
	}

	if resolution.IsPrimitive(typeRef.Name) {
		f, b, e, be := p.generatePrimitiveConversion(
			typeRef.Name,
			goFieldName,
			pbFieldName,
			data,
		)
		return f, b, "", e, be
	}

	// An alias converts as the type it stands for.
	target, _, ok := resolution.Dealias(typeRef, data.table)
	if !ok {
		return goFieldName, pbFieldName, "", false, false
	}
	return p.namedTypeConversion(field, typeRef, target, data, goFieldName, pbFieldName)
}

// namedTypeConversion returns the conversion of a field whose type ref typeRef resolves
// to the named type target.
func (p *Plugin) namedTypeConversion(
	field resolution.Field,
	typeRef resolution.TypeRef,
	target resolution.Type,
	data *templateData,
	goFieldName, pbFieldName string,
) (forward, backward, backwardCast string, hasError, hasBackwardError bool) {
	switch form := target.Form.(type) {
	case resolution.UnionForm:
		prefix, name := p.resolveUnionTranslatorName(target, data)
		deref := ""
		if field.Optional {
			deref = "*"
		}
		return fmt.Sprintf("%s%sToPB(%s%s)", prefix, name, deref, goFieldName),
			fmt.Sprintf("%s%sFromPB(%s)", prefix, name, pbFieldName),
			"", true, true
	case resolution.StructForm:
		f, b, c, hasErr := p.generateStructConversion(
			typeRef,
			field.Optional,
			data,
			goFieldName,
			pbFieldName,
		)
		return f, b, c, hasErr, hasErr
	case resolution.EnumForm:
		f, b := p.generateEnumConversion(
			target,
			data,
			goFieldName,
			pbFieldName,
			field.Optional,
		)
		return f, b, "", true, true
	case resolution.DistinctForm:
		if d, ok := p.resolveDistinctStruct(typeRef, data); ok {
			deref := ""
			if field.Optional {
				deref = "*"
			}
			return d.forward(deref + goFieldName), d.backward(pbFieldName), "",
				d.hasError, d.hasError
		}
		if base, _, ok := resolution.Dealias(form.Base, data.table); ok {
			if _, isStruct := base.Form.(resolution.StructForm); isStruct {
				f, b, c, hasErr := p.generateStructConversion(
					typeRef,
					field.Optional,
					data,
					goFieldName,
					pbFieldName,
				)
				return f, b, c, hasErr, hasErr
			}
		}
		return p.generateTypeDefConversion(target, form, data, goFieldName, pbFieldName)
	}
	return goFieldName, pbFieldName, "", false, false
}

// primitiveCast is a primitive that converts to and from protobuf by a plain cast.
type primitiveCast struct{ goType, pbType, pkg string }

var primitiveCasts = map[string]primitiveCast{
	"timestamp": {"telem.TimeStamp", "int64", "github.com/synnaxlabs/x/telem"},
	"timespan":  {"telem.TimeSpan", "int64", "github.com/synnaxlabs/x/telem"},
	"data_type": {"telem.DataType", "string", "github.com/synnaxlabs/x/telem"},
	"uint12":    {"types.Uint12", "uint32", "github.com/synnaxlabs/x/types"},
	"uint20":    {"types.Uint20", "uint32", "github.com/synnaxlabs/x/types"},
}

func (p *Plugin) generatePrimitiveConversion(
	primitive, goField, pbField string,
	data *templateData,
) (forward, backward string, hasError, hasBackwardError bool) {
	if narrowPrimitive(primitive) {
		return fmt.Sprintf("%s(%s)", primitiveToProtoType(primitive), goField),
			narrowBackward(p.primitiveGoType(primitive, data), pbField, data),
			false, true
	}
	if cast, ok := primitiveCasts[primitive]; ok {
		if cast.pkg != "" {
			data.AddExternal(cast.pkg)
		}
		return fmt.Sprintf("%s(%s)", cast.pbType, goField),
			fmt.Sprintf("%s(%s)", cast.goType, pbField), false, false
	}
	switch primitive {
	case "uuid":
		data.AddExternal("uuid")
		return goField + ".String()",
			fmt.Sprintf("uuid.Parse(%s)", pbField), false, true
	case "time_range", "time_range_bounded":
		data.AddExternal("github.com/synnaxlabs/x/telem")
		return fmt.Sprintf("telem.TranslateTimeRangeForward(%s)", goField),
			fmt.Sprintf("telem.TranslateTimeRangeBackward(%s)", pbField), false, false
	case "record":
		data.AddExternal("google.golang.org/protobuf/types/known/structpb")
		return fmt.Sprintf("structpb.NewStruct(%s)", goField),
			pbField + ".AsMap()", true, false
	case "any":
		data.AddExternal("encoding/json/v2")
		return fmt.Sprintf("json.Marshal(%s)", goField),
			fmt.Sprintf(
				"func() any { var v any; "+
					"_ = json.Unmarshal(%s, &v); return v }()",
				pbField,
			), true, false
	default:
		return goField, pbField, false, false
	}
}

func (p *Plugin) generateStructConversion(
	typeRef resolution.TypeRef,
	isOptional bool,
	data *templateData,
	goField, pbField string,
) (forward, backward, backwardCast string, hasError bool) {
	actualStruct, actualRef, ok := resolution.Dealias(typeRef, data.table)
	if !ok {
		return goField, pbField, "", false
	}
	actualForm, ok := actualStruct.Form.(resolution.StructForm)
	if !ok {
		return goField, pbField, "", false
	}
	typeArgs := actualRef.TypeArgs

	if inst, ok := instance.Of(actualRef, data.Namespace, data.table); ok {
		p.addInstance(inst, data)
		deref := ""
		if isOptional {
			deref = "*"
		}
		return fmt.Sprintf("%sToPB(%s%s)", inst.Name, deref, goField),
			fmt.Sprintf("%sFromPB(%s)", inst.Name, pbField), "", true
	}

	if actualForm.IsGeneric() && len(typeArgs) > 0 {
		return p.generateGenericStructConversion(
			actualStruct,
			actualForm,
			typeArgs,
			data,
			goField,
			pbField,
			isOptional,
		)
	}

	// A fully-defaulted generic struct (every type param has a default and the
	// caller supplied no args) emits a non-generic Go pb translator under its
	// bare name, so the call site falls through to the regular non-generic
	// branch below instead of returning the raw field names.
	translatorPrefix, translatorStructName := p.resolvePBTranslatorInfo(
		actualStruct,
		data,
	)
	deref := ""
	if isOptional {
		deref = "*"
	}
	forward = fmt.Sprintf(
		"%s%sToPB(%s%s)",
		translatorPrefix,
		translatorStructName,
		deref,
		goField,
	)
	backward = fmt.Sprintf(
		"%s%sFromPB(%s)",
		translatorPrefix,
		translatorStructName,
		pbField,
	)
	return forward, backward, "", !isHand(actualStruct, data.table)
}

// distinctStruct holds what a distinct type over a struct needs to translate through
// the translators of the struct, since a Go distinct type converts to its base by a
// cast.
type distinctStruct struct {
	// goType is the distinct type, and baseGoType the struct it is defined over.
	goType, baseGoType string
	// translator prefixes the struct's ToPB and FromPB, and names its proto message.
	translator string
	// hasError is true when the struct's translators return an error.
	hasError bool
}

// resolveDistinctStruct returns the translation of ref when it resolves to a distinct
// type over a struct, and false otherwise or when either type has type parameters.
func (p *Plugin) resolveDistinctStruct(
	ref resolution.TypeRef,
	data *templateData,
) (distinctStruct, bool) {
	resolved, _, ok := resolution.Dealias(ref, data.table)
	if !ok {
		return distinctStruct{}, false
	}
	form, ok := resolved.Form.(resolution.DistinctForm)
	if !ok || len(form.TypeParams) > 0 {
		return distinctStruct{}, false
	}
	base, baseRef, ok := resolution.Dealias(form.Base, data.table)
	if !ok || len(baseRef.TypeArgs) > 0 {
		return distinctStruct{}, false
	}
	if baseForm, isStruct := base.Form.(resolution.StructForm); !isStruct ||
		baseForm.IsGeneric() {
		return distinctStruct{}, false
	}
	goType, ok := p.qualifiedDistinctGoName(resolved, data)
	if !ok {
		return distinctStruct{}, false
	}
	prefix, name := p.resolvePBTranslatorInfo(base, data)
	return distinctStruct{
		goType: goType,
		baseGoType: p.resolveGoTypeLiteral(
			resolution.TypeRef{Name: base.QualifiedName},
			data,
		),
		translator: prefix + name,
		hasError:   !isHand(base, data.table),
	}, true
}

// forward returns the conversion of the Go value v to its proto message.
func (d distinctStruct) forward(v string) string {
	return fmt.Sprintf("%sToPB(%s(%s))", d.translator, d.baseGoType, v)
}

// backward returns the conversion of the proto message v to the distinct type, which
// also returns an error when hasError is true.
func (d distinctStruct) backward(v string) string {
	if !d.hasError {
		return fmt.Sprintf("%s(%sFromPB(%s))", d.goType, d.translator, v)
	}
	return fmt.Sprintf(
		"func() (%s, error) { b, err := %sFromPB(%s); return %s(b), err }()",
		d.goType,
		d.translator,
		v,
		d.goType,
	)
}

// arrayConversion returns the element by element conversion of an array of the
// distinct type.
func (d distinctStruct) arrayConversion(
	goField, pbField string,
	data *templateData,
) (forward, backward string) {
	data.AddExternal("github.com/samber/lo")
	pbType := "*" + d.translator
	if !d.hasError {
		return fmt.Sprintf(
				"lo.Map(%s, func(v %s, _ int) %s { return %s })",
				goField, d.goType, pbType, d.forward("v"),
			), fmt.Sprintf(
				"lo.Map(%s, func(v %s, _ int) %s { return %s })",
				pbField, pbType, d.goType, d.backward("v"),
			)
	}
	return fmt.Sprintf(
			"lo.MapErr(%s, func(v %s, _ int) (%s, error) { return %s })",
			goField, d.goType, pbType, d.forward("v"),
		), fmt.Sprintf(
			"lo.MapErr(%s, func(v %s, _ int) (%s, error) { "+
				"b, err := %sFromPB(v); return %s(b), err })",
			pbField, pbType, d.goType, d.translator, d.goType,
		)
}

// isHand reports whether s converts through hand-written pb translators, which return
// no error.
func isHand(s resolution.Type, table *resolution.Table) bool {
	pbStruct, _ := findStructWithPB(s, table)
	return pbStruct != nil && omit.IsHand(*pbStruct, "pb")
}

// instanceGoType returns the Go type of a generic use, such as filter.Set[uuid.UUID].
func (p *Plugin) instanceGoType(inst instance.Instance, data *templateData) string {
	return lo.Must(typemap.GoTypeRefName(
		inst.Ref,
		data.table,
		func(t resolution.Type) (string, error) { return p.goTypeName(t, data), nil },
	))
}

// addInstance adds the translators of inst to the file once.
func (p *Plugin) addInstance(inst instance.Instance, data *templateData) {
	if data.instances.Contains(inst.Name) {
		return
	}
	data.instances.Add(inst.Name)
	goType := p.instanceGoType(inst, data)
	translator := translatorData{
		Name:        inst.Name,
		SliceName:   p.sliceName(inst.Name, data.OutputPath, data.table),
		GoType:      goType,
		PBType:      inst.Name,
		GoTypeShort: goType,
		PBTypeShort: inst.Name,
	}
	generic, _ := inst.Ref.Resolve(data.table)
	for _, field := range inst.Fields {
		fd := p.processFieldForTranslation(generic, field, data)
		switch {
		case fd.IsOptional:
			translator.OptionalFields = append(translator.OptionalFields, fd)
		case fd.HasError || fd.HasBackwardError:
			translator.ErrorFields = append(translator.ErrorFields, fd)
		default:
			translator.Fields = append(translator.Fields, fd)
		}
	}
	data.Translators = append(data.Translators, translator)
}

// primitiveGoType names the Go type of the primitive name as the file's Go code refers
// to it.
func (p *Plugin) primitiveGoType(name string, data *templateData) string {
	return p.goTypeName(
		resolution.Type{Name: name, Form: resolution.PrimitiveForm{}},
		data,
	)
}

// goTypeName names typ as the file's Go code refers to it.
func (p *Plugin) goTypeName(typ resolution.Type, data *templateData) string {
	if _, ok := typ.Form.(resolution.PrimitiveForm); !ok {
		return p.resolveGoTypeLiteral(resolution.TypeRef{Name: typ.QualifiedName}, data)
	}
	mapping := primitiveMapper.Map(typ.Name)
	for _, imp := range mapping.Imports {
		data.AddImport(imp.Category, imp.Path, imp.Name)
	}
	return mapping.TargetType
}

func (p *Plugin) generateGenericStructConversion(
	actualStruct resolution.Type,
	actualForm resolution.StructForm,
	typeArgs []resolution.TypeRef,
	data *templateData,
	goField, pbField string,
	isOptional bool,
) (forward, backward, backwardCast string, hasError bool) {
	translatorPrefix, structName := p.resolvePBTranslatorInfo(actualStruct, data)
	forwardConverters, backwardConverters, explicitTypeArgs := p.typeArgConverters(
		actualForm,
		typeArgs,
		data,
	)

	forwardArgs := strings.Join(forwardConverters, ", ")
	backwardArgs := strings.Join(backwardConverters, ", ")

	// The generated Go field type is (an alias of) the instantiated generic: the
	// forward argument pins every type parameter and the backward result assigns
	// directly. Backward inference needs a typed converter, so a nil converter keeps
	// the explicit instantiation.
	backwardTypeArgs := ""
	if slices.Contains(backwardConverters, "nil") {
		backwardTypeArgs = "[" + strings.Join(explicitTypeArgs, ", ") + "]"
	}

	deref := ""
	if isOptional {
		deref = "*"
	}
	forward = fmt.Sprintf(
		"%s%sToPB(%s%s, %s)",
		translatorPrefix,
		structName,
		deref,
		goField,
		forwardArgs,
	)
	backward = fmt.Sprintf(
		"%s%sFromPB%s(%s, %s)",
		translatorPrefix,
		structName,
		backwardTypeArgs,
		pbField,
		backwardArgs,
	)
	return forward, backward, "", true
}

// typeArgConverters returns, for each type argument that Go does not substitute with a
// default, the functions that translate its values to and from an Any, and its Go type.
func (p *Plugin) typeArgConverters(
	form resolution.StructForm,
	typeArgs []resolution.TypeRef,
	data *templateData,
) (forward, backward, goTypes []string) {
	for i, typeArg := range typeArgs {
		if i < len(form.TypeParams) && form.TypeParams[i].HasDefault() {
			continue
		}
		if typeArg.IsTypeParam() && typeArg.TypeParam != nil &&
			!typeArg.TypeParam.HasDefault() {
			paramName := typeArg.TypeParam.Name
			forward = append(forward, "translate"+paramName)
			backward = append(backward, "translate"+paramName)
			goTypes = append(goTypes, paramName)
			continue
		}
		if typeArg.Name == "any" {
			data.AddInternal("xpb", "github.com/synnaxlabs/x/pb")
			forward = append(forward, "xpb.AnyToPBAny")
			backward = append(backward, "xpb.AnyFromPBAny")
			goTypes = append(goTypes, "any")
			continue
		}
		arg, _, ok := resolution.Dealias(typeArg, data.table)
		if ok && isStructForm(arg) {
			// The converters translate the struct an alias stands for.
			argType := p.resolveGoTypeLiteral(
				resolution.TypeRef{Name: arg.QualifiedName},
				data,
			)
			data.AddInternal("xpb", "github.com/synnaxlabs/x/pb")
			forward = append(forward, "xpb.ToAny["+argType+"]")
			backward = append(backward, "xpb.FromAny["+argType+"]")
			goTypes = append(goTypes, p.resolveGoTypeLiteral(typeArg, data))
			continue
		}
		if typeArg.Name == "nil" {
			data.AddInternal("xpb", "github.com/synnaxlabs/x/pb")
			forward = append(forward, "xpb.NilToPBAny")
			backward = append(backward, "xpb.NilFromPBAny")
			goTypes = append(goTypes, "struct{}")
			continue
		}
		forward = append(forward, "nil")
		backward = append(backward, "nil")
		goTypes = append(goTypes, "any")
	}
	return forward, backward, goTypes
}

func (p *Plugin) generateEnumConversion(
	resolved resolution.Type,
	data *templateData,
	goField, pbField string,
	isOptional bool,
) (forward, backward string) {
	forwardArg := goField
	backwardArg := pbField
	if isOptional {
		forwardArg = "*" + goField
		backwardArg = "*" + pbField
	}
	pbName := p.enumPBName(resolved, data)
	return fmt.Sprintf("%sToPB(%s)", pbName, forwardArg),
		fmt.Sprintf("%sFromPB(%s)", pbName, backwardArg)
}

// enumPBName returns the name of an enum's proto type as the translator file refers to
// it, which also prefixes the enum's ToPB and FromPB translators. It registers the
// import or the local translator the name needs.
func (p *Plugin) enumPBName(resolved resolution.Type, data *templateData) string {
	pbPath := enum.FindPBOutputPath(resolved, data.table)
	if pbPath != "" && pbPath != data.OutputPath {
		alias := data.pbAlias(resolved.Namespace, pbPath)
		return alias + "." + resolved.Name
	}
	if _, exists := data.usedEnums[resolved.QualifiedName]; !exists {
		data.usedEnums[resolved.QualifiedName] = &resolved
	}
	return resolved.Name
}

// generateEnumArrayConversion translates a slice of enums element by element. Both
// directions return an error.
func (p *Plugin) generateEnumArrayConversion(
	resolved resolution.Type,
	data *templateData,
	goField, pbField string,
) (forward, backward string, ok bool) {
	goName, ok := p.qualifiedDistinctGoName(resolved, data)
	if !ok {
		return "", "", false
	}
	pbName := p.enumPBName(resolved, data)
	data.AddExternal("github.com/samber/lo")
	forward = fmt.Sprintf(
		"lo.MapErr(%s, func(v %s, _ int) (%s, error) { return %sToPB(v) })",
		goField, goName, pbName, pbName,
	)
	backward = fmt.Sprintf(
		"lo.MapErr(%s, func(v %s, _ int) (%s, error) { return %sFromPB(v) })",
		pbField, pbName, goName, pbName,
	)
	return forward, backward, true
}

// dropUnknownArrayConversion translates a slice of an enum with @unknown drop, which
// protobuf holds as strings. The backward conversion drops each value that no member
// has.
func (p *Plugin) dropUnknownArrayConversion(
	resolved resolution.Type,
	data *templateData,
	goField, pbField string,
) (forward, backward string, ok bool) {
	goName, ok := p.qualifiedDistinctGoName(resolved, data)
	if !ok {
		return "", "", false
	}
	data.AddExternal("github.com/samber/lo")
	data.AddInternal("xpb", "github.com/synnaxlabs/x/pb")
	forward = fmt.Sprintf(
		"lo.Map(%s, func(v %s, _ int) string { return string(v) })",
		goField, goName,
	)
	return forward, fmt.Sprintf("xpb.KnownEnums[%s](%s)", goName, pbField), true
}

// generateTypeDefConversion converts a distinct type over a primitive. A Go distinct
// type is a defined type, which has none of its base's methods, so it converts to and
// from its base around the base's own conversion.
func (p *Plugin) generateTypeDefConversion(
	resolved resolution.Type,
	form resolution.DistinctForm,
	data *templateData,
	goField, pbField string,
) (forward, backward, backwardCast string, hasError, hasBackwardError bool) {
	baseType := dealiasPrimitive(form.Base, data.table)
	if !resolution.IsPrimitive(baseType.Name) {
		return goField, pbField, "", false, false
	}

	typedefPrefix := ""
	goOutput := output.GetPath(resolved, "go")
	if resolved.FilePath != data.filePath ||
		(goOutput != "" && goOutput != data.ParentGoPath) {
		if goOutput != "" {
			alias := naming.DerivePackageAlias(goOutput, data.parentAlias)
			data.AddInternal(alias, resolveGoImportPath(goOutput, data.repoRoot))
			typedefPrefix = alias + "."
		}
	} else {
		typedefPrefix = data.parentAlias + "."
	}

	cast := typedefPrefix + naming.GetGoName(resolved)
	switch baseType.Name {
	case "uuid", "record", "bytes", "any":
		operand := goField
		if baseType.Name == "uuid" {
			operand = fmt.Sprintf("uuid.UUID(%s)", goField)
		}
		forward, backward, hasError, hasBackwardError = p.generatePrimitiveConversion(
			baseType.Name,
			operand,
			pbField,
			data,
		)
		if hasBackwardError {
			return forward, backward, cast, hasError, true
		}
		return forward, fmt.Sprintf("%s(%s)", cast, backward), "", hasError, false
	}
	forward = fmt.Sprintf("%s(%s)", primitiveToProtoType(baseType.Name), goField)
	if narrowPrimitive(baseType.Name) {
		return forward, narrowBackward(cast, pbField, data), "", false, true
	}
	return forward, fmt.Sprintf("%s(%s)", cast, pbField), "", false, false
}

func (p *Plugin) generateArrayConversion(
	field resolution.Field,
	data *templateData,
	goField, pbField string,
) (forward, backward string, hasError, hasBackwardError bool) {
	typeRef := field.Type

	if arrays.IsNested(typeRef, data.table) {
		return p.generateNestedArrayConversion(typeRef, data, goField, pbField)
	}

	elemType, ok := arrays.ElementType(typeRef, data.table)
	if !ok {
		return goField, pbField, false, false
	}

	if dealiasPrimitive(elemType, data.table).Name == "record" {
		data.NeedsRecordArrayHelpers = true
		data.AddExternal("google.golang.org/protobuf/types/known/structpb")
		data.AddExternal("github.com/synnaxlabs/x/encoding/msgpack")
		return fmt.Sprintf("recordsToPB(%s)", goField),
			fmt.Sprintf("recordsFromPB(%s)", pbField),
			true, false
	}

	if inst, ok := instance.Of(elemType, data.Namespace, data.table); ok {
		p.addInstance(inst, data)
		name := p.sliceName(inst.Name, data.OutputPath, data.table)
		return fmt.Sprintf("%sToPB(%s)", name, goField),
			fmt.Sprintf("%sFromPB(%s)", name, pbField),
			true, true
	}
	return p.elementArrayConversion(elemType, data, goField, pbField)
}

// elementArrayConversion returns the conversion of an array of elemType elements that
// are not records, nested arrays, or generic instances.
func (p *Plugin) elementArrayConversion(
	elemType resolution.TypeRef,
	data *templateData,
	goField, pbField string,
) (forward, backward string, hasError, hasBackwardError bool) {
	// An alias element converts as the type it stands for.
	elem, elemRef, dealiased := resolution.Dealias(elemType, data.table)
	if dealiased && resolution.DropsUnknown(elem) {
		if f, b, ok := p.dropUnknownArrayConversion(elem, data, goField, pbField); ok {
			return f, b, false, false
		}
	}
	if dealiased && isHand(elem, data.table) {
		f, b := p.handArrayConversion(elem, elemRef, data, goField, pbField)
		return f, b, false, false
	}
	if d, ok := p.resolveDistinctStruct(elemType, data); ok {
		f, b := d.arrayConversion(goField, pbField, data)
		return f, b, d.hasError, d.hasError
	}
	if e, ok := p.opaqueElemConversion(elemType, data); ok {
		f, b := e.arrayConversion(goField, pbField, data)
		return f, b, e.forwardHasError, false
	}
	if dealiased {
		if f, b, converted := p.namedArrayConversion(
			elem,
			elemRef,
			data,
			goField,
			pbField,
		); converted {
			return f, b, true, true
		}
	}

	if f, b, isUUID := p.uuidArrayConversion(elemType, data, goField, pbField); isUUID {
		return f, b, false, true
	}

	// Distinct element types over primitive bases require per-element casts:
	// `[]channel.Key` cannot be assigned to `[]uint32` (and vice-versa), so emit lo.Map
	// conversions in both directions using the proto/distinct type names.
	if dealiased {
		if f, b, narrow, converted := p.distinctArrayConversion(
			elem,
			data,
			goField,
			pbField,
		); converted {
			return f, b, false, narrow
		}
	}

	if name := dealiasPrimitive(elemType, data.table).Name; narrowPrimitive(name) {
		f, b := p.narrowArrayConversion(name, data, goField, pbField)
		return f, b, false, true
	}

	// A primitive that protobuf retypes converts element by element.
	if cast, ok := primitiveCasts[dealiasPrimitive(elemType, data.table).Name]; ok {
		f, b := castArrayConversion(cast, data, goField, pbField)
		return f, b, false, false
	}

	return goField, pbField, false, false
}

// opaqueElem holds the conversion of one element v of a list or a map whose elements
// proto holds as a Struct or as bytes.
type opaqueElem struct {
	goType, pbType    string
	forward, backward string
	// forwardHasError is true when forward returns (T, error).
	forwardHasError bool
}

// opaqueElemConversion returns the conversion of an element of type ref when ref is
// any, or a distinct type over record, bytes, or any. It returns false for any other
// type.
func (p *Plugin) opaqueElemConversion(
	ref resolution.TypeRef,
	data *templateData,
) (opaqueElem, bool) {
	base := key.ResolvePrimitive(ref, data.table)
	if base != "record" && base != "bytes" && base != "any" {
		return opaqueElem{}, false
	}
	e := opaqueElem{goType: "any", pbType: "[]byte"}
	resolved, _, ok := resolution.Dealias(ref, data.table)
	_, distinct := resolved.Form.(resolution.DistinctForm)
	if ok && distinct {
		if e.goType, ok = p.qualifiedDistinctGoName(resolved, data); !ok {
			return opaqueElem{}, false
		}
	} else if base != "any" {
		return opaqueElem{}, false
	}
	if base == "record" {
		e.pbType = "*structpb.Struct"
	}
	e.forward, e.backward, e.forwardHasError, _ = p.generatePrimitiveConversion(
		base,
		"v",
		"v",
		data,
	)
	if base == "any" {
		// The field form declares its own v, which would shadow the element.
		e.backward = "func() (a any) { _ = json.Unmarshal(v, &a); return a }()"
	}
	if distinct {
		e.backward = e.goType + "(" + e.backward + ")"
	}
	return e, true
}

// arrayConversion returns the element by element conversion of an array of e.
func (e opaqueElem) arrayConversion(
	goField, pbField string,
	data *templateData,
) (forward, backward string) {
	data.AddExternal("github.com/samber/lo")
	backward = fmt.Sprintf(
		"lo.Map(%s, func(v %s, _ int) %s { return %s })",
		pbField, e.pbType, e.goType, e.backward,
	)
	if e.forwardHasError {
		return fmt.Sprintf(
			"lo.MapErr(%s, func(v %s, _ int) (%s, error) { return %s })",
			goField, e.goType, e.pbType, e.forward,
		), backward
	}
	return fmt.Sprintf(
		"lo.Map(%s, func(v %s, _ int) %s { return %s })",
		goField, e.goType, e.pbType, e.forward,
	), backward
}

// uuidArrayConversion returns the conversion of an array of UUID elements, and false
// when elemType is not a UUID.
func (p *Plugin) uuidArrayConversion(
	elemType resolution.TypeRef,
	data *templateData,
	goField, pbField string,
) (forward, backward string, ok bool) {
	elemResolved, resolved := elemType.Resolve(data.table)
	uuidGoName, isUUID := p.uuidElemGoName(elemType, elemResolved, resolved, data)
	if !isUUID {
		return "", "", false
	}
	data.AddExternal("uuid")
	data.AddExternal("github.com/samber/lo")
	return fmt.Sprintf(
			"lo.Map(%s, func(u %s, _ int) string { return uuid.UUID(u).String() })",
			goField,
			uuidGoName,
		),
		uuidArrayBackward(uuidGoName, pbField), true
}

// narrowArrayConversion returns the conversion of an array of the primitive name, which
// protobuf holds in a wider type.
func (p *Plugin) narrowArrayConversion(
	name string,
	data *templateData,
	goField, pbField string,
) (forward, backward string) {
	data.AddExternal("github.com/samber/lo")
	protoType := primitiveToProtoType(name)
	goType := p.primitiveGoType(name, data)
	return fmt.Sprintf(
			"lo.Map(%s, func(v %s, _ int) %s { return %s(v) })",
			goField, goType, protoType, protoType,
		),
		narrowArrayBackward(goType, pbField, data)
}

// castArrayConversion returns the element-by-element cast conversion of an array of a
// primitive that protobuf retypes.
func castArrayConversion(
	cast primitiveCast,
	data *templateData,
	goField, pbField string,
) (forward, backward string) {
	data.AddExternal("github.com/samber/lo")
	if cast.pkg != "" {
		data.AddExternal(cast.pkg)
	}
	return fmt.Sprintf(
			"lo.Map(%s, func(v %s, _ int) %s { return %s(v) })",
			goField, cast.goType, cast.pbType, cast.pbType,
		),
		fmt.Sprintf(
			"lo.Map(%s, func(v %s, _ int) %s { return %s(v) })",
			pbField, cast.pbType, cast.goType, cast.goType,
		)
}

// handArrayConversion returns the element-by-element conversion of an array of elem,
// whose hand-written pb translators return no error.
func (p *Plugin) handArrayConversion(
	elem resolution.Type,
	elemRef resolution.TypeRef,
	data *templateData,
	goField, pbField string,
) (forward, backward string) {
	data.AddExternal("github.com/samber/lo")
	goType := p.resolveGoTypeLiteral(elemRef, data)
	prefix, name := p.resolvePBTranslatorInfo(elem, data)
	pbType := "*" + prefix + name
	return fmt.Sprintf(
			"lo.Map(%s, func(v %s, _ int) %s { return %s%sToPB(v) })",
			goField, goType, pbType, prefix, name,
		),
		fmt.Sprintf(
			"lo.Map(%s, func(v %s, _ int) %s { return %s%sFromPB(v) })",
			pbField, pbType, goType, prefix, name,
		)
}

// namedArrayConversion returns the conversion of an array whose elements are the enum,
// union, or struct elem, which converts with an error in both directions. It returns
// false for any other element.
func (p *Plugin) namedArrayConversion(
	elem resolution.Type,
	elemRef resolution.TypeRef,
	data *templateData,
	goField, pbField string,
) (forward, backward string, ok bool) {
	if _, isEnum := elem.Form.(resolution.EnumForm); isEnum {
		if f, b, ok := p.generateEnumArrayConversion(
			elem,
			data,
			goField,
			pbField,
		); ok {
			return f, b, true
		}
	}
	if _, isUnion := elem.Form.(resolution.UnionForm); isUnion {
		prefix, name := p.resolveUnionTranslatorName(elem, data)
		pluralName := p.sliceName(name, pbOutputPath(elem, data), data.table)
		return fmt.Sprintf("%s%sToPB(%s)", prefix, pluralName, goField),
			fmt.Sprintf("%s%sFromPB(%s)", prefix, pluralName, pbField),
			true
	}
	structForm, isStruct := elem.Form.(resolution.StructForm)
	if !isStruct {
		return "", "", false
	}
	translatorPrefix, _ := p.resolvePBTranslatorInfo(elem, data)
	pluralName := p.structSliceName(elem, data)
	if structForm.IsGeneric() && len(elemRef.TypeArgs) > 0 {
		forward, backward, goTypes := p.typeArgConverters(
			structForm,
			elemRef.TypeArgs,
			data,
		)
		if len(goTypes) > 0 {
			typeArgsStr := "[" + strings.Join(goTypes, ", ") + "]"
			return fmt.Sprintf(
					"%s%sToPB%s(%s, %s)",
					translatorPrefix,
					pluralName,
					typeArgsStr,
					goField,
					strings.Join(forward, ", "),
				),
				fmt.Sprintf(
					"%s%sFromPB%s(%s, %s)",
					translatorPrefix,
					pluralName,
					typeArgsStr,
					pbField,
					strings.Join(backward, ", "),
				),
				true
		}
	}
	return fmt.Sprintf("%s%sToPB(%s)", translatorPrefix, pluralName, goField),
		fmt.Sprintf("%s%sFromPB(%s)", translatorPrefix, pluralName, pbField),
		true
}

// uuidArrayBackward returns the backward conversion of a uuid array, which parses each
// element and returns the first error.
func uuidArrayBackward(uuidGoName, pbField string) string {
	return fmt.Sprintf(`func() ([]%s, error) {
		result := make([]%s, len(%s))
		for i, s := range %s {
			parsed, err := uuid.Parse(s)
			if err != nil {
				return nil, err
			}
			result[i] = %s(parsed)
		}
		return result, nil
	}()`, uuidGoName, uuidGoName, pbField, pbField, uuidGoName)
}

// distinctArrayConversion returns the per-element conversion of an array whose elements
// are a distinct type over a primitive other than uuid, and whether the backward
// conversion narrows with an error. It returns false for any other element.
func (p *Plugin) distinctArrayConversion(
	elem resolution.Type,
	data *templateData,
	goField, pbField string,
) (forward, backward string, narrow, ok bool) {
	distinctForm, isDistinct := elem.Form.(resolution.DistinctForm)
	if !isDistinct {
		return "", "", false, false
	}
	base := dealiasPrimitive(distinctForm.Base, data.table)
	if !resolution.IsPrimitive(base.Name) || base.Name == "uuid" {
		return "", "", false, false
	}
	data.AddExternal("github.com/samber/lo")
	elemGoType, ok := p.qualifiedDistinctGoName(elem, data)
	if !ok {
		return "", "", false, false
	}
	protoType := primitiveToProtoType(base.Name)
	forward = fmt.Sprintf(
		"lo.Map(%s, func(v %s, _ int) %s { return %s(v) })",
		goField,
		elemGoType,
		protoType,
		protoType,
	)
	if narrowPrimitive(base.Name) {
		return forward, narrowArrayBackward(elemGoType, pbField, data), true, true
	}
	backward = fmt.Sprintf(
		"lo.Map(%s, func(v %s, _ int) %s { return %s(v) })",
		pbField,
		protoType,
		elemGoType,
		elemGoType,
	)
	return forward, backward, false, true
}

// uuidElemGoName reports whether an array element is a uuid, directly or through
// distinct types and aliases, and returns the element's Go type name.
func (p *Plugin) uuidElemGoName(
	elemType resolution.TypeRef,
	resolved resolution.Type,
	resolvedOK bool,
	data *templateData,
) (string, bool) {
	if elemType.Name == "uuid" {
		return "uuid.UUID", true
	}
	if !resolvedOK || key.ResolvePrimitive(elemType, data.table) != "uuid" {
		return "", false
	}
	return p.qualifiedDistinctGoName(resolved, data)
}

// qualifiedDistinctGoName returns the Go identifier for a distinct type as it should
// appear in the generated translator file, including any package prefix and registering
// the import if the type lives in a different package.
func (p *Plugin) qualifiedDistinctGoName(
	resolved resolution.Type,
	data *templateData,
) (string, bool) {
	var prefix string
	goOutput := output.GetPath(resolved, "go")
	if resolved.FilePath != data.filePath ||
		(goOutput != "" && goOutput != data.ParentGoPath) {
		if goOutput == "" {
			return "", false
		}
		alias := naming.DerivePackageAlias(goOutput, data.parentAlias)
		data.AddInternal(alias, resolveGoImportPath(goOutput, data.repoRoot))
		prefix = alias + "."
	} else {
		prefix = data.parentAlias + "."
	}
	return prefix + naming.GetGoName(resolved), true
}

func (p *Plugin) generateNestedArrayConversion(
	typeRef resolution.TypeRef,
	data *templateData,
	goField, pbField string,
) (forward, backward string, hasError, hasBackwardError bool) {
	wrapperName := arrays.NestedWrapperName(typeRef, data.Namespace, data.table)

	// Delegate per-element conversion to the inner slice's XYZToPB / XYZFromPB helpers,
	// which keep each element's error (e.g., Strata []Members). Any other inner array
	// converts each element as a flat array does.
	if f, b, ok := p.generateStructNestedArrayConversion(
		typeRef,
		data,
		goField,
		pbField,
		wrapperName,
	); ok {
		return f, b, true, true
	}

	elemType, ok := arrays.ElementType(typeRef, data.table)
	if !ok {
		return goField, pbField, false, false
	}
	innerElem, ok := arrays.ElementType(elemType, data.table)
	if !ok {
		return goField, pbField, false, false
	}
	goTypeName := func(t resolution.Type) (string, error) {
		return p.goTypeName(t, data), nil
	}
	innerGoType := lo.Must(typemap.GoTypeRefName(elemType, data.table, goTypeName))
	innerForward, innerBackward, innerErr, innerBackwardErr := p.elementArrayConversion(
		innerElem,
		data,
		"inner",
		"w.Values",
	)
	if innerErr {
		forward = nestedArrayLoop("[]*"+wrapperName, goField, "inner", fmt.Sprintf(
			"&%s{Values: vals}", wrapperName,
		), innerForward)
	} else {
		data.AddExternal("github.com/samber/lo")
		forward = fmt.Sprintf(
			"lo.Map(%s, func(inner %s, _ int) *%s { return &%s{Values: %s} })",
			goField, innerGoType, wrapperName, wrapperName, innerForward,
		)
	}
	if innerBackwardErr {
		outerGoType := lo.Must(typemap.GoTypeRefName(typeRef, data.table, goTypeName))
		backward = nestedArrayLoop(outerGoType, pbField, "w", "vals", innerBackward)
	} else {
		data.AddExternal("github.com/samber/lo")
		backward = fmt.Sprintf(
			"lo.Map(%s, func(w *%s, _ int) %s { return %s })",
			pbField, wrapperName, innerGoType, innerBackward,
		)
	}
	return forward, backward, innerErr, innerBackwardErr
}

// nestedArrayLoop returns the conversion of the nested array field into outerType.
// The loop binds each element to elemVar, converts it with inner, which also returns
// an error, and stores elem, which reads the result as vals.
func nestedArrayLoop(outerType, field, elemVar, elem, inner string) string {
	return fmt.Sprintf(`func() (%s, error) {
		result := make(%s, len(%s))
		for i, %s := range %s {
			vals, err := %s
			if err != nil {
				return nil, err
			}
			result[i] = %s
		}
		return result, nil
	}()`, outerType, outerType, field, elemVar, field, inner, elem)
}

// generateStructNestedArrayConversion emits the nested-array translation for the common
// case of a slice-of-named-slice-of-struct (e.g., field type []Members where Members =
// []Member). Returns ok=false if the schema does not match this shape (e.g.,
// [][]primitive), in which case the caller should fall back to a simpler emission.
//
// The emitted forward expression has signature `([]*<Wrapper>, error)` and the backward
// expression has signature `(<outer-go-type>, error)`. Both delegate to the
// pre-existing XYZToPB / XYZFromPB helpers that the generator emits for every named
// array type, so per-element error handling and type conversions stay in one place.
func (p *Plugin) generateStructNestedArrayConversion(
	typeRef resolution.TypeRef,
	data *templateData,
	goField, pbField, wrapperName string,
) (forward, backward string, ok bool) {
	elemType, ok := arrays.ElementType(typeRef, data.table)
	if !ok {
		return "", "", false
	}
	innerElem, ok := arrays.ElementType(elemType, data.table)
	if !ok {
		return "", "", false
	}
	innerElemResolved, _, ok := resolution.Dealias(innerElem, data.table)
	if !ok {
		return "", "", false
	}
	if !isStructForm(innerElemResolved) || isHand(innerElemResolved, data.table) {
		return "", "", false
	}

	translatorPrefix, _ := p.resolvePBTranslatorInfo(innerElemResolved, data)
	pluralName := p.structSliceName(innerElemResolved, data)

	outerGoType := lo.Must(typemap.GoTypeRefName(
		typeRef,
		data.table,
		func(t resolution.Type) (string, error) { return p.goTypeName(t, data), nil },
	))

	forward = fmt.Sprintf(`func() ([]*%s, error) {
		result := make([]*%s, len(%s))
		for i, inner := range %s {
			vals, err := %s%sToPB(inner)
			if err != nil {
				return nil, err
			}
			result[i] = &%s{Values: vals}
		}
		return result, nil
	}()`, wrapperName, wrapperName, goField, goField, translatorPrefix, pluralName, wrapperName)

	backward = fmt.Sprintf(`func() (%s, error) {
		result := make(%s, len(%s))
		for i, w := range %s {
			vals, err := %s%sFromPB(w.Values)
			if err != nil {
				return nil, err
			}
			result[i] = vals
		}
		return result, nil
	}()`, outerGoType, outerGoType, pbField, pbField, translatorPrefix, pluralName)

	return forward, backward, true
}

func (p *Plugin) generateEnumTranslator(
	enumRef *resolution.Type,
	data *templateData,
) *enumTranslatorData {
	form, ok := enumRef.Form.(resolution.EnumForm)
	if !ok {
		return nil
	}

	goName := naming.GetGoName(*enumRef)

	values := make([]enumValueTranslatorData, 0, len(form.Values))

	goAlias := data.parentAlias

	for _, v := range form.Values {
		valueName := naming.GetEnumValueName(v)

		goValue := fmt.Sprintf("%s.%s%s", goAlias, goName, valueName)

		pbValueName := enumRef.Name + "_" + enum.PBValueName(enumRef.Name, v.Name)

		values = append(values, enumValueTranslatorData{
			GoValue: goValue,
			PBValue: pbValueName,
		})
	}

	return &enumTranslatorData{
		Name:      enumRef.Name,
		GoType:    fmt.Sprintf("%s.%s", goAlias, goName),
		PBType:    enumRef.Name,
		IsIntEnum: form.IsIntEnum,
		Values:    values,
	}
}

func resolveGoImportPath(outputPath, repoRoot string) string {
	return gomod.ResolveImportPath(outputPath, repoRoot, gomod.DefaultModulePrefix)
}

func getPBName(s resolution.Type) string {
	if domain, ok := s.Domains["pb"]; ok {
		for _, expr := range domain.Expressions {
			if expr.Name == "name" && len(expr.Values) > 0 {
				return expr.Values[0].StringValue
			}
		}
	}
	return ""
}

// translatorName returns the name that the translators of t carry: its pb name, or
// its schema name when it has none.
func translatorName(t resolution.Type) string {
	if name := getPBName(t); name != "" {
		return name
	}
	return t.Name
}

// sliceName returns the name of the slice translators for a type that translates as
// name into the pb output at outputPath. It is the plural of name, or name plus "List"
// when the plural is name itself or names other translators in that output.
func (p *Plugin) sliceName(name, outputPath string, table *resolution.Table) string {
	plural := pluralize.String(name)
	if plural == name || p.translatorNames(outputPath, table).Contains(plural) {
		return name + "List"
	}
	return plural
}

// translatorNames returns the names of the translators that the types of the pb output
// at outputPath generate.
func (p *Plugin) translatorNames(
	outputPath string,
	table *resolution.Table,
) set.Set[string] {
	names := make(set.Set[string])
	for _, t := range table.Types {
		if omit.IsSkipped(t, "pb") || omit.IsType(t, "go") {
			continue
		}
		switch form := t.Form.(type) {
		case resolution.StructForm:
			if output.GetPBPath(t) == outputPath {
				names.Add(translatorName(t))
			}
		case resolution.DistinctForm:
			if output.GetPBPath(t) == outputPath &&
				p.isStructWrappingTypedef(form.Base, table) {
				names.Add(naming.GetGoName(t))
			}
		case resolution.UnionForm:
			if output.GetPBPath(t) != outputPath {
				continue
			}
			names.Add(translatorName(t))
			goName := naming.GetGoName(t)
			for _, v := range form.Variants {
				if v.Inline {
					names.Add(casing.VariantTypeName(goName, v.Name))
				}
			}
		case resolution.EnumForm:
			if enum.FindPBOutputPath(t, table) == outputPath {
				names.Add(t.Name)
			}
		}
	}
	return names
}

// pbOutputPath returns the pb output that t translates in, which is the output being
// generated when t declares none.
func pbOutputPath(t resolution.Type, data *templateData) string {
	if pbPath := output.GetPBPath(t); pbPath != "" {
		return pbPath
	}
	return data.OutputPath
}

// structSliceName returns the slice translator name of a struct, which translates
// through its first ancestor with a pb output.
func (p *Plugin) structSliceName(s resolution.Type, data *templateData) string {
	pbStruct, pbPath := findStructWithPB(s, data.table)
	if pbStruct == nil {
		return p.sliceName(translatorName(s), data.OutputPath, data.table)
	}
	return p.sliceName(translatorName(*pbStruct), pbPath, data.table)
}

func findStructWithPB(
	s resolution.Type,
	table *resolution.Table,
) (*resolution.Type, string) {
	current := &s
	for current != nil {
		pbPath := output.GetPBPath(*current)
		if pbPath != "" {
			return current, pbPath
		}
		form, ok := current.Form.(resolution.StructForm)
		if !ok || len(form.Extends) == 0 {
			break
		}
		parent, ok := form.Extends[0].Resolve(table)
		if !ok {
			break
		}
		current = &parent
	}
	return nil, ""
}

func (p *Plugin) resolvePBTranslatorInfo(
	structRef resolution.Type,
	data *templateData,
) (translatorPrefix, translatorStructName string) {
	pbStruct, pbPath := findStructWithPB(structRef, data.table)
	if pbStruct == nil {
		return "", structRef.Name
	}

	translatorStructName = getPBName(*pbStruct)
	if translatorStructName == "" {
		translatorStructName = pbStruct.Name
	}

	if pbStruct.FilePath != data.filePath ||
		(pbPath != "" && pbPath != data.OutputPath) {
		alias := data.pbAlias(pbStruct.Namespace, pbPath)
		translatorPrefix = alias + "."
	}

	return translatorPrefix, translatorStructName
}

func primitiveToProtoType(primitive string) string {
	switch primitive {
	case "uint8", "uint12", "uint16", "uint20", "uint32":
		return "uint32"
	case "uint64":
		return "uint64"
	case "int8", "int16", "int32":
		return "int32"
	case "int64":
		return "int64"
	default:
		return primitive
	}
}

func primitiveNeedsConversion(primitive string) bool {
	return primitiveToProtoType(primitive) != primitive
}

// dealiasPrimitive returns the primitive ref stands for through aliases, or ref itself
// when ref is not an alias of a primitive. A Go alias is the same type as its target,
// so an alias of a primitive converts as the primitive does.
func dealiasPrimitive(
	ref resolution.TypeRef,
	table *resolution.Table,
) resolution.TypeRef {
	target, targetRef, ok := resolution.Dealias(ref, table)
	if !ok {
		return ref
	}
	if _, isPrimitive := target.Form.(resolution.PrimitiveForm); !isPrimitive {
		return ref
	}
	return targetRef
}

// isMessageType reports whether proto holds a value of typeRef as a message: a struct,
// a union, or a distinct type over a struct.
func isMessageType(typeRef resolution.TypeRef, table *resolution.Table) bool {
	resolved, _, ok := resolution.Dealias(typeRef, table)
	if !ok {
		return false
	}
	switch form := resolved.Form.(type) {
	case resolution.StructForm, resolution.UnionForm:
		return true
	case resolution.DistinctForm:
		return isStructType(form.Base, table)
	}
	return false
}

func isStructType(typeRef resolution.TypeRef, table *resolution.Table) bool {
	resolved, _, ok := resolution.Dealias(typeRef, table)
	return ok && isStructForm(resolved)
}

func isStructForm(t resolution.Type) bool {
	_, isStruct := t.Form.(resolution.StructForm)
	return isStruct
}

func isEnumType(typeRef resolution.TypeRef, table *resolution.Table) bool {
	resolved, _, ok := resolution.Dealias(typeRef, table)
	if !ok {
		return false
	}
	_, isEnum := resolved.Form.(resolution.EnumForm)
	return isEnum
}

func (p *Plugin) resolveGoTypeLiteral(
	typeRef resolution.TypeRef,
	data *templateData,
) string {
	resolved, ok := typeRef.Resolve(data.table)
	if !ok {
		return ""
	}
	goName := naming.GetGoName(resolved)
	goOutput := output.GetPath(resolved, "go")
	if goOutput == "" || goOutput == data.ParentGoPath {
		return fmt.Sprintf("%s.%s", data.parentAlias, goName)
	}
	alias := naming.DerivePackageAlias(goOutput, data.parentAlias)
	data.AddInternal(alias, resolveGoImportPath(goOutput, data.repoRoot))
	return fmt.Sprintf("%s.%s", alias, goName)
}

type templateData struct {
	usedEnums map[string]*resolution.Type
	table     *resolution.Table
	*imports.Manager
	instances set.Set[string]
	// pbAliases maps the path of each pb package that the file imports to its alias,
	// and pbAliasPaths maps the alias back to the path.
	pbAliases, pbAliasPaths map[string]string
	ParentGoPath            string
	Package                 string
	OutputPath              string
	Namespace               string
	filePath                string
	repoRoot                string
	parentAlias             string
	DelegationTranslators   []delegationTranslatorData
	EnumTranslators         []enumTranslatorData
	GenericTranslators      []genericTranslatorData
	Translators             []translatorData
	UnionTranslators        []unionTranslatorData
	// NeedsRecordArrayHelpers reports whether any field converts a []record, requiring
	// the shared recordsToPB/recordsFromPB helpers.
	NeedsRecordArrayHelpers bool
}

// pbAlias imports the pb package at pbPath, which holds the types of namespace, and
// returns its alias. When a package of another path already holds the alias, it takes
// the name of the folder above its own folder as a prefix ("servicecolorpb").
func (d *templateData) pbAlias(namespace, pbPath string) string {
	if alias, ok := d.pbAliases[pbPath]; ok {
		return alias
	}
	alias := strings.ToLower(namespace) + "pb"
	if _, taken := d.pbAliasPaths[alias]; taken {
		alias = strings.ToLower(
			filepath.Base(filepath.Dir(filepath.Dir(pbPath))),
		) + alias
	}
	d.pbAliases[pbPath] = alias
	d.pbAliasPaths[alias] = pbPath
	d.AddInternal(alias, resolveGoImportPath(pbPath, d.repoRoot))
	return alias
}

type translatorData struct {
	Name        string
	SliceName   string
	GoType      string
	PBType      string
	GoTypeShort string
	PBTypeShort string
	Fields      []fieldTranslatorData
	// ErrorFields holds fields with error-returning conversions.
	ErrorFields    []fieldTranslatorData
	OptionalFields []fieldTranslatorData
	// Defaults marks a type that may have schema defaults. Its FromPB starts from
	// them, as a decode does, since a message the proto omits arrives as nil.
	Defaults bool
}

type fieldTranslatorData struct {
	// IsMessage marks a required struct or union field, which proto holds as a
	// message that is nil when the sender omits it.
	IsMessage bool
	// GoName is the selector of the field on the Go struct, such as "Name", or
	// "Other.Meta" when the name of an embedded parent hides the field.
	GoName       string
	PBName       string
	ForwardExpr  string
	BackwardExpr string
	// BackwardCast is an optional cast for the backward assignment (e.g.,
	// "(*rack.Status)").
	BackwardCast     string
	IsOptional       bool
	IsOptionalStruct bool
	// IsOptionalEnum is true for a optional field whose underlying type is an enum.
	// Triggers the same val/&val backward dance as IsOptionalStruct so the
	// pointer-typed Go field is populated from the value-returning EnumFromPB call.
	IsOptionalEnum bool
	// IsOptionalFixedBytes is true for an optional fixed-size byte array, which Go
	// holds behind a pointer and proto holds as optional bytes.
	IsOptionalFixedBytes bool
	// NeedsPtrConversion is true when a optional primitive needs type conversion (e.g.,
	// *uint8 <-> *uint32). The template must dereference, convert, and re-address.
	NeedsPtrConversion bool
	// PBIndirect is true when proto holds the converted value of a NeedsPtrConversion
	// field behind a pointer.
	PBIndirect bool
	// MapValueConversion holds the forward and backward conversion expressions for map
	// value types that need conversion (e.g., uint8 <-> uint32). When set, the template
	// generates an element-wise conversion loop instead of a direct assignment.
	MapValueConversion *mapValueConversionData
	// HasError is true if forward conversion returns (result, error).
	HasError bool
	// HasBackwardError is true if backward conversion returns (result, error).
	HasBackwardError bool
	// IsOptionalArrayWrapper is true for an optional list, represented in proto as a
	// nullable wrapper message. ToPB wraps the converted slice (&Wrapper{Values: ...});
	// FromPB unwraps Values. ForwardExpr/BackwardExpr hold the inner slice conversions
	// (BackwardExpr already reads from <pbField>.Values).
	IsOptionalArrayWrapper bool
	// WrapperName is the proto wrapper message type for IsOptionalArrayWrapper fields.
	WrapperName string
}

type mapValueConversionData struct {
	GoMapType string // e.g., "map[uint32]uint8"
	PBMapType string // e.g., "map[uint32]uint32"
	// ForwardKeyExpr converts a Go key to a proto key, using "k" as placeholder. Empty
	// when the key types match.
	ForwardKeyExpr string // e.g., "uint32(k)"
	// BackwardKeyExpr converts a proto key to a Go key, using "k" as placeholder. Empty
	// when the key types match.
	BackwardKeyExpr string // e.g., "xpb.Narrow[uint16](k)"
	// BackwardKeyHasError is true when BackwardKeyExpr returns (K, error).
	BackwardKeyHasError bool
	// ForwardValueExpr is the conversion for a single value, using "v" as placeholder.
	ForwardValueExpr string // e.g., "uint32(v)"
	// BackwardValueExpr is the conversion for a single value, using "v" as placeholder.
	BackwardValueExpr string // e.g., "uint8(v)"
	// ForwardHasError is true when ForwardValueExpr returns (T, error). The template
	// must capture both, propagate err on failure, and assign T into the map.
	ForwardHasError bool
	// BackwardHasError is true when BackwardValueExpr returns (T, error). The
	// template emits the same shape on the FromPB side.
	BackwardHasError bool
}

type enumTranslatorData struct {
	Name      string
	GoType    string
	PBType    string
	IsIntEnum bool
	Values    []enumValueTranslatorData
}

// enumValueTranslatorData holds data for a single enum value translation.
type enumValueTranslatorData struct {
	GoValue string
	PBValue string
}

// genericTranslatorData holds data for a generic type's translators. These are
// translator functions with type parameters that accept converter functions for each
// type parameter.
type genericTranslatorData struct {
	Name      string
	SliceName string
	// GoType is the full generic type with parameters (e.g., "status.Status[D]").
	GoType      string
	PBType      string
	GoTypeShort string
	PBTypeShort string
	TypeParams  []typeParamData
	// Fields holds regular fields that don't use type parameters.
	Fields []fieldTranslatorData
	// ErrorFields holds fields with error-returning conversions.
	ErrorFields []fieldTranslatorData
	// TypeParamFields holds fields that use type parameters and need error handling.
	TypeParamFields []fieldTranslatorData
	OptionalFields  []fieldTranslatorData
}

// typeParamData holds data for a type parameter in a generic translator.
type typeParamData struct {
	// Name is the type parameter name (e.g., "D").
	Name string
	// Constraint is the Go type constraint (e.g., "any").
	Constraint string
}

// delegationTranslatorData holds data for translators that delegate to an underlying
// type. Used for DistinctForm types that wrap struct types - instead of generating
// independent translators, we generate thin wrappers that cast and delegate.
type delegationTranslatorData struct {
	Name                       string
	GoType                     string
	UnderlyingName             string
	UnderlyingGoType           string
	UnderlyingPBType           string
	UnderlyingTranslatorPrefix string
	TypeParams                 []typeParamData
	// HasError is true when the underlying translators return an error.
	HasError bool
}

// mayHaveDefaults reports whether the Go type of t can have schema defaults: a field
// of it, of an embedded parent, or of a required struct or union field has a default.
// It errs toward true, since the FromPB that it enables is a no-op for a type without
// defaults. visited guards against cycles in recursive types.
func mayHaveDefaults(
	t resolution.Type,
	table *resolution.Table,
	visited set.Set[string],
) bool {
	if visited.Contains(t.QualifiedName) {
		return false
	}
	visited.Add(t.QualifiedName)
	switch form := t.Form.(type) {
	case resolution.StructForm:
		if form.IsGeneric() {
			return false
		}
		for _, f := range resolution.UnifiedFields(t, table) {
			if f.Default != nil {
				return true
			}
			if f.Optional || arrays.IsArray(f.Type, table) {
				continue
			}
			if r, _, ok := resolution.Dealias(f.Type, table); ok &&
				mayHaveDefaults(r, table, visited) {
				return true
			}
		}
	case resolution.UnionForm:
		for _, v := range form.Variants {
			if r, _, ok := resolution.Dealias(v.Type, table); ok &&
				mayHaveDefaults(r, table, visited) {
				return true
			}
		}
	}
	return false
}
