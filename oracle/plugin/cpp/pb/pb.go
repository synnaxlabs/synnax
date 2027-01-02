// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package pb is the Oracle plugin that generates C++ functions to convert between
// generated C++ types and their Protocol Buffers messages.
package pb

import (
	"fmt"
	"slices"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/oracle/domain/key"
	"github.com/synnaxlabs/oracle/domain/omit"
	"github.com/synnaxlabs/oracle/internal/casing"
	"github.com/synnaxlabs/oracle/plugin"
	"github.com/synnaxlabs/oracle/plugin/cpp/internal/includes"
	"github.com/synnaxlabs/oracle/plugin/cpp/json"
	"github.com/synnaxlabs/oracle/plugin/cpp/keywords"
	"github.com/synnaxlabs/oracle/plugin/cpp/naming"
	cppprimitives "github.com/synnaxlabs/oracle/plugin/cpp/primitives"
	"github.com/synnaxlabs/oracle/plugin/domain"
	"github.com/synnaxlabs/oracle/plugin/enum"
	"github.com/synnaxlabs/oracle/plugin/internal/arrays"
	"github.com/synnaxlabs/oracle/plugin/internal/literal"
	"github.com/synnaxlabs/oracle/plugin/output"
	"github.com/synnaxlabs/oracle/plugin/pb/instance"
	"github.com/synnaxlabs/oracle/plugin/resolver"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

var primitiveMapper = cppprimitives.Mapper()

type Plugin struct{ Options Options }

type Options struct {
	FilenamePattern string
}

func DefaultOptions() Options {
	return Options{
		FilenamePattern: "proto.gen.h",
	}
}

func New(opts Options) *Plugin { return &Plugin{Options: opts} }

func (p *Plugin) Name() string { return "cpp/pb" }

func (p *Plugin) Domains() []string { return []string{"cpp", "pb"} }

func (p *Plugin) Requires() []string { return []string{"cpp/types", "pb/types"} }

func (p *Plugin) Generate(req *plugin.Request) (*plugin.Response, error) {
	req = req.OmitFields("cpp", "pb")
	resp := &plugin.Response{Files: make([]plugin.File, 0)}
	o, err := collectOutputs(req)
	if err != nil {
		return nil, err
	}
	jsonPaths, err := json.ContentPaths(req)
	if err != nil {
		return nil, err
	}
	protoPaths := make(set.Set[string])
	for _, outputPath := range o.order {
		protoPaths.Add(outputPath)
	}
	for _, outputPath := range o.order {
		content, err := p.generateOutput(outputPath, o, jsonPaths, protoPaths, req)
		if err != nil {
			return nil, errors.Wrapf(err, "failed to generate proto for %s", outputPath)
		}
		if len(content) > 0 {
			resp.Files = append(resp.Files, plugin.File{
				Path:    fmt.Sprintf("%s/%s", outputPath, p.Options.FilenamePattern),
				Content: content,
			})
		}
	}
	return resp, nil
}

// outputs groups the pb types to translate by their C++ output path.
type outputs struct {
	order    []string
	structs  map[string][]resolution.Type
	distinct map[string][]resolution.Type
	unions   map[string][]resolution.Type
	enums    map[string][]resolution.Type
}

func collectOutputs(req *plugin.Request) (outputs, error) {
	o := outputs{
		structs:  make(map[string][]resolution.Type),
		distinct: make(map[string][]resolution.Type),
		unions:   make(map[string][]resolution.Type),
		enums:    make(map[string][]resolution.Type),
	}
	if err := o.addStructs(req); err != nil {
		return outputs{}, err
	}
	o.addDistinct(req)
	o.addUnions(req)
	o.addEnums(req)
	return o, nil
}

func (o *outputs) addStructs(req *plugin.Request) error {
	for _, entry := range req.Resolutions.StructTypes() {
		cppOutputPath := output.GetPath(entry, "cpp")
		if cppOutputPath == "" {
			continue
		}
		if !hasPBFlag(entry) {
			continue
		}
		if omit.IsSkipped(entry, "pb") {
			continue
		}
		if omit.IsSkipped(entry, "cpp") {
			continue
		}
		if req.RepoRoot != "" {
			if err := req.ValidateOutputPath(cppOutputPath); err != nil {
				return errors.Wrapf(
					err,
					"invalid output path for struct %s",
					entry.Name,
				)
			}
		}
		if _, exists := o.structs[cppOutputPath]; !exists {
			o.order = append(o.order, cppOutputPath)
		}
		o.structs[cppOutputPath] = append(o.structs[cppOutputPath], entry)
	}
	return nil
}

func (o *outputs) addDistinct(req *plugin.Request) {
	for _, entry := range req.Resolutions.DistinctTypes() {
		cppOutputPath := output.GetPath(entry, "cpp")
		if cppOutputPath == "" || !isArrayWrapper(entry, req.Resolutions) {
			continue
		}
		_, hasStructs := o.structs[cppOutputPath]
		_, hasDistinct := o.distinct[cppOutputPath]
		if !hasStructs && !hasDistinct {
			o.order = append(o.order, cppOutputPath)
		}
		o.distinct[cppOutputPath] = append(o.distinct[cppOutputPath], entry)
	}
}

// isArrayWrapper reports whether entry is a distinct pb type that wraps an array and
// has an explicit pb name.
func isArrayWrapper(entry resolution.Type, table *resolution.Table) bool {
	if omit.IsSkipped(entry, "cpp") || omit.IsSkipped(entry, "pb") {
		return false
	}
	if !hasExplicitPBName(entry) {
		return false
	}
	form, ok := entry.Form.(resolution.DistinctForm)
	if !ok {
		return false
	}
	_, wraps := arrays.Wrapped(form, table)
	return wraps
}

func (o *outputs) addUnions(req *plugin.Request) {
	for _, u := range req.Resolutions.UnionTypes() {
		cppOutputPath := output.GetPath(u, "cpp")
		if cppOutputPath == "" || !hasPBFlag(u) {
			continue
		}
		if omit.IsSkipped(u, "pb") || omit.IsSkipped(u, "cpp") {
			continue
		}
		if !slices.Contains(o.order, cppOutputPath) {
			o.order = append(o.order, cppOutputPath)
		}
		o.unions[cppOutputPath] = append(o.unions[cppOutputPath], u)
	}
}

func (o *outputs) addEnums(req *plugin.Request) {
	for _, e := range req.Resolutions.EnumTypes() {
		if omit.IsSkipped(e, "cpp") || omit.IsSkipped(e, "pb") {
			continue
		}
		if !hasPBFlag(e) {
			continue
		}
		enumPath := enum.FindOutputPath(e, req.Resolutions, "cpp")
		if enumPath == "" {
			continue
		}
		o.enums[enumPath] = append(o.enums[enumPath], e)
	}
	for path := range o.enums {
		if !slices.Contains(o.order, path) {
			o.order = append(o.order, path)
		}
	}
}

func (p *Plugin) generateOutput(
	outputPath string,
	o outputs,
	jsonPaths set.Set[string],
	protoPaths set.Set[string],
	req *plugin.Request,
) ([]byte, error) {
	structs := o.structs[outputPath]
	unions := o.unions[outputPath]
	distinct := o.distinct[outputPath]
	var namespace, filePath string
	switch {
	case len(structs) > 0:
		namespace, filePath = structs[0].Namespace, structs[0].FilePath
	case len(unions) > 0:
		namespace, filePath = unions[0].Namespace, unions[0].FilePath
	case len(distinct) > 0:
		namespace, filePath = distinct[0].Namespace, distinct[0].FilePath
	}
	enums := enum.CollectReferenced(structs, req.Resolutions)
	// Standalone pb enums must translate even when no sibling pb struct references
	// them: cross-namespace callers resolve the translator here.
	if standalone, ok := o.enums[outputPath]; ok {
		enums = append(enums, standalone...)
		if namespace == "" && len(standalone) > 0 {
			namespace, filePath = standalone[0].Namespace, standalone[0].FilePath
		}
	}
	return p.generateProto(
		outputPath,
		structs,
		unions,
		distinct,
		enums,
		namespace,
		filePath,
		jsonPaths,
		protoPaths,
		req,
	)
}

func hasPBFlag(t resolution.Type) bool {
	_, hasPB := t.Domains["pb"]
	return hasPB
}

func hasExplicitPBName(t resolution.Type) bool {
	if domain, ok := t.Domains["pb"]; ok {
		for _, expr := range domain.Expressions {
			if expr.Name == "name" && len(expr.Values) > 0 &&
				expr.Values[0].StringValue != "" {
				return true
			}
		}
	}
	return false
}

func (p *Plugin) generateProto(
	outputPath string,
	structs []resolution.Type,
	unions []resolution.Type,
	distinct []resolution.Type,
	enums []resolution.Type,
	namespace string,
	filePath string,
	jsonPaths set.Set[string],
	protoPaths set.Set[string],
	req *plugin.Request,
) ([]byte, error) {
	data := &templateData{
		Namespace:        naming.Namespace(outputPath),
		Translators:      make([]translatorData, 0, len(structs)),
		UnionTranslators: make([]unionTranslatorData, 0, len(unions)),
		EnumTranslators:  make([]enumTranslatorData, 0),
		ArrayWrappers:    make([]arrayWrapperTranslatorData, 0),
		Manager:          includes.NewManager(),
		table:            req.Resolutions,
		jsonPaths:        jsonPaths,
		protoPaths:       protoPaths,
		rawNs:            namespace,
		filePath:         filePath,
		processedEnums:   make(set.Set[string]),
		instances:        make(set.Set[string]),
	}
	data.AddSystem("utility")
	data.AddInternal(outputPath + "/types.gen.h")
	data.AddInternal(data.jsonInclude(outputPath))
	data.AddInternal("x/cpp/errors/errors.h")
	data.AddInternal("x/cpp/pb/pb.h")
	addProtoIncludes(data, slices.Concat(structs, unions, distinct))
	p.addStructTranslators(data, structs)
	p.addUnionTranslators(data, unions)
	if slices.ContainsFunc(data.Translators, func(t translatorData) bool {
		return t.IsGeneric
	}) {
		data.AddSystem("type_traits")
	}
	p.addEnumTranslators(data, enums, filePath)
	p.addArrayWrappers(data, outputPath, req.Resolutions)
	if len(data.Translators) == 0 && len(data.EnumTranslators) == 0 &&
		len(data.ArrayWrappers) == 0 && len(data.UnionTranslators) == 0 {
		return nil, nil
	}
	return plugin.Render(protoTemplate, data)
}

// addProtoIncludes includes the generated protobuf header of each type's pb output
// path.
func addProtoIncludes(data *templateData, types []resolution.Type) {
	pbOutputPaths := make(set.Set[string])
	for _, s := range types {
		pbPath := output.GetPBPath(s)
		if pbPath != "" && !pbOutputPaths.Contains(pbPath) {
			pbOutputPaths.Add(pbPath)
			protoInclude := deriveProtoInclude(pbPath, s.Namespace)
			if protoInclude != "" {
				data.AddInternal(protoInclude)
			}
		}
	}
}

func (p *Plugin) addStructTranslators(data *templateData, structs []resolution.Type) {
	for _, s := range structs {
		if omit.IsSkipped(s, "pb") {
			continue
		}
		if omit.IsSkipped(s, "cpp") {
			continue
		}
		form, ok := s.Form.(resolution.StructForm)
		if !ok {
			continue
		}
		translator := p.processStructForTranslation(s, form, data)
		if translator != nil {
			data.Translators = append(data.Translators, *translator)
		}
	}
}

func (p *Plugin) addUnionTranslators(data *templateData, unions []resolution.Type) {
	for _, u := range unions {
		form, ok := u.Form.(resolution.UnionForm)
		if !ok {
			continue
		}
		data.UnionTranslators = append(
			data.UnionTranslators,
			p.processUnionForTranslation(u, form, data),
		)
	}
	if len(data.UnionTranslators) > 0 {
		data.AddSystem("variant")
		data.AddSystem("type_traits")
	}
}

func (p *Plugin) addEnumTranslators(
	data *templateData,
	enums []resolution.Type,
	filePath string,
) {
	for _, e := range enums {
		if omit.IsSkipped(e, "cpp") || omit.IsSkipped(e, "pb") {
			continue
		}
		if e.FilePath != filePath {
			continue
		}
		if data.processedEnums.Contains(e.QualifiedName) {
			continue
		}
		data.processedEnums.Add(e.QualifiedName)
		enumTranslator := p.processEnumForTranslation(e, data)
		if enumTranslator == nil {
			continue
		}
		data.EnumTranslators = append(data.EnumTranslators, *enumTranslator)
		addProtoIncludes(data, []resolution.Type{e})
		data.AddSystem("string")
		if enumTranslator.IsIntEnum {
			data.AddSystem("cstdint")
		} else {
			data.AddSystem("unordered_map")
		}
	}
}

func (p *Plugin) addArrayWrappers(
	data *templateData,
	outputPath string,
	table *resolution.Table,
) {
	for _, dt := range table.DistinctTypes() {
		if output.GetPath(dt, "cpp") != outputPath {
			continue
		}
		if omit.IsSkipped(dt, "cpp") || omit.IsSkipped(dt, "pb") {
			continue
		}
		if !hasExplicitPBName(dt) {
			continue
		}
		form, ok := dt.Form.(resolution.DistinctForm)
		if !ok {
			continue
		}
		arrayWrapper := p.processArrayWrapperForTranslation(dt, form, data)
		if arrayWrapper != nil {
			data.ArrayWrappers = append(data.ArrayWrappers, *arrayWrapper)
		}
	}
}

func (p *Plugin) resolveExtendsType(
	extendsRef resolution.TypeRef,
	parent resolution.Type,
	data *templateData,
) string {
	name := domain.GetName(parent, "cpp")

	if parent.FilePath != data.filePath {
		targetOutputPath := output.GetPath(parent, "cpp")
		if targetOutputPath != "" {
			if data.protoPaths.Contains(targetOutputPath) {
				data.AddInternal(targetOutputPath + "/proto.gen.h")
			}
			ns := naming.Namespace(targetOutputPath)
			name = fmt.Sprintf("::%s::%s", ns, name)
		}
	}

	name += p.typeArgsToCpp(
		resolution.TypeParams(parent.Form),
		extendsRef.TypeArgs,
		data,
	)

	return name
}

// processUnionForTranslation builds the translator view for a discriminated union:
// a member translator per variant struct against its payload message, and the free
// functions that dispatch between the std::variant and the protobuf oneof wrapper.
// The union's extends bases are message fields on the wrapper, so the dispatch
// converts them beside the variant payload.
func (p *Plugin) processUnionForTranslation(
	u resolution.Type,
	form resolution.UnionForm,
	data *templateData,
) unionTranslatorData {
	cppName := domain.GetName(u, "cpp")
	pbNamespace := naming.PBNamespace(output.GetPBPath(u), u.Namespace)
	data.pbNamespace = pbNamespace
	ut := unionTranslatorData{
		CppName:   cppName,
		SnakeName: casing.FieldSnake(cppName),
		PBType:    fmt.Sprintf("%s::%s", pbNamespace, naming.PBName(u)),
	}
	for _, ext := range form.Extends {
		base, ok := ext.Resolve(data.table)
		if !ok {
			continue
		}
		// An alias base keeps its own field name but translates through the struct it
		// stands for.
		target, targetRef, ok := resolution.Dealias(ext, data.table)
		if !ok {
			continue
		}
		if _, isStruct := target.Form.(resolution.StructForm); !isStruct {
			continue
		}
		ut.Bases = append(ut.Bases, unionBaseTranslatorData{
			CppType:    p.resolveExtendsType(targetRef, target, data),
			PBAccessor: keywords.Escape(casing.FieldSnake(base.Name)),
		})
	}
	for _, v := range form.Variants {
		payload, _, ok := resolution.Dealias(v.Type, data.table)
		if !ok {
			continue
		}
		variantName := naming.VariantTypeName(cppName, v.Name)
		messageNamespace, header := naming.VariantPBNamespace(u, v, payload)
		data.AddInternal(header)
		translator := translatorData{
			CppName:     variantName,
			PBName:      naming.PBName(payload),
			PBNamespace: messageNamespace,
			Fields:      make([]fieldTranslatorData, 0),
		}
		for _, field := range resolution.UnifiedFields(payload, data.table) {
			translator.Fields = append(
				translator.Fields,
				p.processFieldForTranslation(field, data),
			)
		}
		data.Translators = append(data.Translators, translator)
		accessor := casing.FieldSnake(v.Name)
		ut.Variants = append(ut.Variants, unionVariantTranslatorData{
			TypeName:   variantName,
			PBAccessor: keywords.Escape(accessor),
			CaseName:   lo.PascalCase(accessor),
		})
	}
	return ut
}

// unionTranslatorNames returns the to_proto and from_proto functions for a union.
// Both are namespace-qualified: a call from inside a struct's own to_proto would
// otherwise resolve to that member function.
func (p *Plugin) unionTranslatorNames(
	resolved resolution.Type,
	data *templateData,
) (toProto, fromProto string) {
	fromProto = casing.FieldSnake(domain.GetName(resolved, "cpp")) + "_from_proto"
	ns := data.Namespace
	if resolved.FilePath != data.filePath {
		if targetOutputPath := output.GetPath(resolved, "cpp"); targetOutputPath != "" {
			data.addConversionIncludes(resolved, targetOutputPath)
			ns = naming.Namespace(targetOutputPath)
		}
	}
	return fmt.Sprintf("::%s::to_proto", ns), fmt.Sprintf("::%s::%s", ns, fromProto)
}

func (p *Plugin) generateUnionConversion(
	resolved resolution.Type,
	isOptional bool,
	data *templateData,
	cppFieldName, pbAccessorName string,
) (forward, backward string) {
	toProto, fromProto := p.unionTranslatorNames(resolved, data)
	return freeConversion(toProto, fromProto, isOptional, cppFieldName, pbAccessorName)
}

// freeConversion converts a field through the free functions toProto and fromProto.
func freeConversion(
	toProto, fromProto string,
	isOptional bool,
	cppFieldName, pbAccessorName string,
) (forward, backward string) {
	if isOptional {
		forward = fmt.Sprintf(`if (this->%s.has_value()) {
        auto [v, err] = %s(*this->%s);
        if (err) return {{}, err};
        *pb.mutable_%s() = v;
    }`, cppFieldName, toProto, cppFieldName, pbAccessorName)
		backward = fmt.Sprintf(`if (pb.has_%s()) {
        auto [v, err] = %s(pb.%s());
        if (err) return {{}, err};
        cpp.%s = v;
    }`, pbAccessorName, fromProto, pbAccessorName, cppFieldName)
		return forward, backward
	}
	forward = fmt.Sprintf(`{
        auto [v, err] = %s(this->%s);
        if (err) return {{}, err};
        *pb.mutable_%s() = v;
    }`, toProto, cppFieldName, pbAccessorName)
	backward = fmt.Sprintf(`{
        auto [v, err] = %s(pb.%s());
        if (err) return {{}, err};
        cpp.%s = v;
    }`, fromProto, pbAccessorName, cppFieldName)
	return forward, backward
}

func (p *Plugin) processStructForTranslation(
	s resolution.Type,
	form resolution.StructForm,
	data *templateData,
) *translatorData {
	cppName := domain.GetName(s, "cpp")

	pbName := naming.PBName(s)
	pbOutputPath := output.GetPBPath(s)
	pbNamespace := naming.PBNamespace(pbOutputPath, s.Namespace)
	// The proto file of s holds the message of each generic use in its fields.
	data.pbNamespace = pbNamespace

	typeParams := make([]typeParamData, 0, len(form.TypeParams))
	typeParamNames := make([]string, 0, len(form.TypeParams))
	for _, tp := range form.TypeParams {
		if tp.HasDefault() {
			continue
		}
		typeParams = append(typeParams, typeParamData{Name: tp.Name})
		typeParamNames = append(typeParamNames, tp.Name)
	}

	translator := &translatorData{
		CppName:        cppName,
		PBName:         pbName,
		PBNamespace:    pbNamespace,
		Fields:         make([]fieldTranslatorData, 0),
		IsGeneric:      len(typeParams) > 0,
		TypeParams:     typeParams,
		TypeParamNames: strings.Join(typeParamNames, ", "),
	}

	if len(typeParams) > 0 {
		data.AddInternal("x/cpp/json/any.h")
		data.AddInternal("x/cpp/json/json.h")
	}

	if resolver.CanUseInheritance(form, "cpp", data.table) {
		p.addInheritedFields(translator, s, form, data)
	} else {
		for _, field := range resolution.UnifiedFields(s, data.table) {
			fieldData := p.processFieldForTranslation(field, data)
			translator.Fields = append(translator.Fields, fieldData)
		}
	}

	return translator
}

// addInheritedFields adds the parent types of a struct that inherits from them, its own
// fields, and all fields it holds with its parents' fields.
func (p *Plugin) addInheritedFields(
	translator *translatorData,
	s resolution.Type,
	form resolution.StructForm,
	data *templateData,
) {
	translator.HasExtends = true
	for _, extendsRef := range form.Extends {
		parent, ok := extendsRef.Resolve(data.table)
		if !ok {
			continue
		}
		qualifiedName := p.resolveExtendsType(extendsRef, parent, data)
		translator.ParentTypes = append(translator.ParentTypes, parentTypeData{
			QualifiedName: qualifiedName,
		})
	}
	for _, field := range form.Fields {
		fieldData := p.processFieldForTranslation(field, data)
		translator.Fields = append(translator.Fields, fieldData)
	}
	for _, field := range resolution.UnifiedFields(s, data.table) {
		fieldData := p.processFieldForTranslation(field, data)
		translator.AllFields = append(translator.AllFields, fieldData)
	}
}

func (p *Plugin) processFieldForTranslation(
	field resolution.Field,
	data *templateData,
) fieldTranslatorData {
	pbFieldName := casing.FieldSnake(field.Name)

	cppFieldName := domain.GetFieldName(field, "cpp")
	if cppFieldName == field.Name {
		cppFieldName = casing.FieldSnake(field.Name)
	}
	cppFieldName = keywords.Escape(cppFieldName)

	isGenericField := false
	typeParamName := ""
	if field.Type.TypeParam != nil {
		if !field.Type.TypeParam.HasDefault() {
			isGenericField = true
			typeParamName = field.Type.TypeParam.Name
		}
	}

	forwardExpr, backwardExpr := p.generateFieldConversion(field, cppFieldName, data)
	var forwardJSONExpr, backwardJSONExpr string
	if isGenericField {
		pbAccessorName := keywords.Escape(pbFieldName)
		forwardJSONExpr, backwardJSONExpr = p.generateJSONFieldConversion(
			field,
			cppFieldName,
			pbAccessorName,
		)
	}

	return fieldTranslatorData{
		CppName:          cppFieldName,
		PBName:           pbFieldName,
		ForwardExpr:      forwardExpr,
		BackwardExpr:     backwardExpr,
		ForwardJSONExpr:  forwardJSONExpr,
		BackwardJSONExpr: backwardJSONExpr,
		IsGenericField:   isGenericField,
		TypeParamName:    typeParamName,
	}
}

func (p *Plugin) generateFieldConversion(
	field resolution.Field,
	cppFieldName string,
	data *templateData,
) (forward, backward string) {
	typeRef := field.Type
	pbFieldName := casing.FieldSnake(field.Name)
	pbAccessorName := keywords.Escape(pbFieldName)
	pbSetter := "pb.set_" + pbAccessorName

	if p.isFixedSizeUint8Array(typeRef, data.table) {
		return p.generateFixedSizeUint8ArrayConversion(
			cppFieldName,
			pbAccessorName,
			field.Optional,
			data,
		)
	}

	if typeRef.Name == "Array" && len(typeRef.TypeArgs) > 0 {
		return p.generateArrayConversion(field, cppFieldName, data)
	}

	if typeRef.Name == "Map" && len(typeRef.TypeArgs) >= 2 {
		return p.generateMapConversion(field, cppFieldName, data)
	}

	if resolution.IsPrimitive(typeRef.Name) {
		return p.generatePrimitiveConversion(
			typeRef.Name,
			cppFieldName,
			pbAccessorName,
			pbSetter,
			field.Optional,
			data,
		)
	}

	if typeRef.TypeParam != nil {
		if typeRef.TypeParam.HasDefault() {
			substitutedField := field
			substitutedField.Type = *typeRef.TypeParam.Default
			return p.generateFieldConversion(substitutedField, cppFieldName, data)
		}
		return p.generateTypeParamConversion(field, cppFieldName, pbAccessorName)
	}

	resolved, ok := typeRef.Resolve(data.table)
	if !ok {
		return fmt.Sprintf("%s(this->%s)", pbSetter, cppFieldName),
			fmt.Sprintf("cpp.%s = pb.%s();", cppFieldName, pbAccessorName)
	}

	return p.generateNamedConversion(
		field,
		resolved,
		cppFieldName,
		pbAccessorName,
		pbSetter,
		data,
	)
}

// generateNamedConversion converts a field whose type resolves to a named struct,
// union, enum, distinct, or alias type.
func (p *Plugin) generateNamedConversion(
	field resolution.Field,
	resolved resolution.Type,
	cppFieldName, pbAccessorName, pbSetter string,
	data *templateData,
) (forward, backward string) {
	typeRef := field.Type
	switch form := resolved.Form.(type) {
	case resolution.StructForm:
		return p.generateStructConversion(
			typeRef,
			resolved,
			field.Optional,
			data,
			cppFieldName,
			pbAccessorName,
		)
	case resolution.UnionForm:
		return p.generateUnionConversion(
			resolved,
			field.Optional,
			data,
			cppFieldName,
			pbAccessorName,
		)
	case resolution.EnumForm:
		return p.generateEnumConversion(
			resolved,
			field.Optional,
			cppFieldName,
			pbAccessorName,
			pbSetter,
			data,
		)
	case resolution.DistinctForm:
		return p.generateDistinctConversion(
			field,
			resolved,
			form,
			cppFieldName,
			pbAccessorName,
			pbSetter,
			data,
		)
	case resolution.AliasForm:
		return p.generateAliasConversion(
			field,
			form,
			cppFieldName,
			pbAccessorName,
			data,
		)
	default:
		return fmt.Sprintf("%s(this->%s)", pbSetter, cppFieldName),
			fmt.Sprintf("cpp.%s = pb.%s();", cppFieldName, pbAccessorName)
	}
}

// generateDistinctConversion converts a field whose type is a distinct type. A
// hand-written type converts through its own members, and a generated one as its base.
func (p *Plugin) generateDistinctConversion(
	field resolution.Field,
	resolved resolution.Type,
	form resolution.DistinctForm,
	cppFieldName, pbAccessorName, pbSetter string,
	data *templateData,
) (forward, backward string) {
	if omit.IsSkipped(resolved, "cpp") {
		return p.generateHandWrittenConversion(
			resolved,
			field.Optional,
			cppFieldName,
			pbAccessorName,
			pbSetter,
			data,
		)
	}
	field.Type = resolution.SubstituteTypeRef(
		form.Base,
		resolution.TypeArgMap(form.TypeParams, field.Type.TypeArgs),
	)
	return p.generateFieldConversion(field, cppFieldName, data)
}

// generateAliasConversion converts a field whose type is an alias as the alias's
// target.
func (p *Plugin) generateAliasConversion(
	field resolution.Field,
	form resolution.AliasForm,
	cppFieldName, pbAccessorName string,
	data *templateData,
) (forward, backward string) {
	typeRef := field.Type
	field.Type = resolution.SubstituteTypeRef(
		form.Target,
		resolution.TypeArgMap(form.TypeParams, typeRef.TypeArgs),
	)
	// A C++ alias is a using declaration, so a struct converts through its name.
	if target, ok := field.Type.Resolve(data.table); ok {
		if _, isStruct := target.Form.(resolution.StructForm); isStruct {
			return p.generateStructConversion(
				typeRef,
				target,
				field.Optional,
				data,
				cppFieldName,
				pbAccessorName,
			)
		}
	}
	return p.generateFieldConversion(field, cppFieldName, data)
}

func (p *Plugin) generateJSONFieldConversion(
	field resolution.Field,
	cppFieldName,
	pbAccessorName string,
) (forward, backward string) {
	if field.Optional {
		forward = fmt.Sprintf(`if (this->%s.has_value() && !this->%s->is_null()) {
        auto [v, err] = x::json::to_any(*this->%s);
        if (err) return {{}, err};
        *pb.mutable_%s() = v;
    }`, cppFieldName, cppFieldName, cppFieldName, pbAccessorName)
		backward = fmt.Sprintf(`if (pb.has_%s()) {
        auto [v, err] = x::json::from_any(pb.%s());
        if (err) return {{}, err};
        cpp.%s = v;
    }`, pbAccessorName, pbAccessorName, cppFieldName)
	} else {
		forward = fmt.Sprintf(`if (!this->%s.is_null()) {
        auto [v, err] = x::json::to_any(this->%s);
        if (err) return {{}, err};
        *pb.mutable_%s() = v;
    }`, cppFieldName, cppFieldName, pbAccessorName)
		backward = fmt.Sprintf(`auto [v, err] = x::json::from_any(pb.%s());
        if (err) return {{}, err};
        cpp.%s = v;`, pbAccessorName, cppFieldName)
	}
	return forward, backward
}

func (p *Plugin) generatePrimitiveConversion(
	primitive, cppFieldName, pbAccessorName, pbSetter string,
	isOptional bool,
	data *templateData,
) (forward, backward string) {
	switch primitive {
	case "uuid":
		return uuidConversion(cppFieldName, pbAccessorName, pbSetter, isOptional)
	case "timestamp":
		return fmt.Sprintf("%s(this->%s.nanoseconds())", pbSetter, cppFieldName),
			fmt.Sprintf(
				"cpp.%s = x::telem::Timestamp(pb.%s());",
				cppFieldName,
				pbAccessorName,
			)
	case "timespan":
		return fmt.Sprintf("%s(this->%s.nanoseconds())", pbSetter, cppFieldName),
			fmt.Sprintf(
				"cpp.%s = x::telem::TimeSpan(pb.%s());",
				cppFieldName,
				pbAccessorName,
			)
	case "data_type":
		return fmt.Sprintf("%s(this->%s.to_proto())", pbSetter, cppFieldName),
			fmt.Sprintf(
				"cpp.%s = x::telem::DataType::from_proto(pb.%s());",
				cppFieldName,
				pbAccessorName,
			)
	case "record":
		data.AddInternal("x/cpp/json/struct.h")
		return recordConversion(cppFieldName, pbAccessorName, isOptional)
	case "any":
		data.AddInternal("x/cpp/json/json.h")
		return anyConversion(cppFieldName, pbAccessorName, isOptional)
	default:
		if narrow := narrowType(primitive); narrow != "" {
			return narrowConversion(
				narrow,
				cppFieldName,
				pbAccessorName,
				pbSetter,
				isOptional,
			)
		}
		return plainConversion(
			primitive,
			cppFieldName,
			pbAccessorName,
			pbSetter,
			isOptional,
		)
	}
}

// plainConversion converts bytes and the primitives that proto holds as is.
func plainConversion(
	primitive, cppFieldName, pbAccessorName, pbSetter string,
	isOptional bool,
) (forward, backward string) {
	if primitive == "bytes" && isOptional {
		return fmt.Sprintf(
				"if (this->%s.has_value()) pb.set_%s(this->%s->data(), this->%s->size())",
				cppFieldName,
				pbAccessorName,
				cppFieldName,
				cppFieldName,
			),
			fmt.Sprintf(
				"if (pb.has_%s()) cpp.%s.emplace(pb.%s().begin(), pb.%s().end());",
				pbAccessorName,
				cppFieldName,
				pbAccessorName,
				pbAccessorName,
			)
	}
	if primitive == "bytes" {
		return fmt.Sprintf(
				"pb.set_%s(this->%s.data(), this->%s.size())",
				pbAccessorName,
				cppFieldName,
				cppFieldName,
			),
			fmt.Sprintf(
				"cpp.%s.assign(pb.%s().begin(), pb.%s().end());",
				cppFieldName,
				pbAccessorName,
				pbAccessorName,
			)
	}
	if isOptional {
		return fmt.Sprintf(
				"if (this->%s.has_value()) %s(*this->%s)",
				cppFieldName,
				pbSetter,
				cppFieldName,
			),
			fmt.Sprintf(
				"if (pb.has_%s()) cpp.%s = pb.%s();",
				pbAccessorName,
				cppFieldName,
				pbAccessorName,
			)
	}
	return fmt.Sprintf("%s(this->%s)", pbSetter, cppFieldName),
		fmt.Sprintf("cpp.%s = pb.%s();", cppFieldName, pbAccessorName)
}

// narrowType returns the C++ type of an integer primitive that proto holds in a wider
// integer, or "" for any other primitive.
func narrowType(primitive string) string {
	switch primitive {
	case "int8", "int16", "uint8", "uint12", "uint16":
		return primitiveMapper.Map(primitive).TargetType
	}
	return ""
}

// narrowConversion converts an integer that proto holds in a wider integer. The
// backward conversion returns an error for a value that does not fit in narrow.
func narrowConversion(
	narrow, cppFieldName, pbAccessorName, pbSetter string,
	isOptional bool,
) (forward, backward string) {
	backward = fmt.Sprintf(`{
        auto [v, err] = x::pb::narrow<%s>(pb.%s());
        if (err) return {{}, err};
        cpp.%s = v;
    }`, narrow, pbAccessorName, cppFieldName)
	if isOptional {
		forward = fmt.Sprintf(
			"if (this->%s.has_value()) %s(*this->%s)",
			cppFieldName,
			pbSetter,
			cppFieldName,
		)
		return forward, fmt.Sprintf("if (pb.has_%s()) %s", pbAccessorName, backward)
	}
	return fmt.Sprintf("%s(this->%s)", pbSetter, cppFieldName), backward
}

func uuidConversion(
	cppFieldName, pbAccessorName, pbSetter string,
	isOptional bool,
) (forward, backward string) {
	if isOptional {
		forward = fmt.Sprintf(
			"if (this->%s.has_value()) %s(this->%s->to_string())",
			cppFieldName,
			pbSetter,
			cppFieldName,
		)
		backward = fmt.Sprintf(`if (pb.has_%s()) {
        auto [v, err] = x::uuid::UUID::parse(pb.%s());
        if (err) return {{}, err};
        cpp.%s = v;
    }`, pbAccessorName, pbAccessorName, cppFieldName)
	} else {
		forward = fmt.Sprintf("%s(this->%s.to_string())", pbSetter, cppFieldName)
		backward = fmt.Sprintf(`{
        auto [v, err] = x::uuid::UUID::parse(pb.%s());
        if (err) return {{}, err};
        cpp.%s = v;
    }`, pbAccessorName, cppFieldName)
	}
	return forward, backward
}

func recordConversion(
	cppFieldName, pbAccessorName string,
	isOptional bool,
) (forward, backward string) {
	if isOptional {
		forward = fmt.Sprintf(`if (this->%s.has_value()) {
        auto [v, err] = x::json::to_struct(*this->%s);
        if (err) return {{}, err};
        *pb.mutable_%s() = v;
    }`, cppFieldName, cppFieldName, pbAccessorName)
		backward = fmt.Sprintf(`if (pb.has_%s()) {
        auto [v, err] = x::json::from_struct(pb.%s());
        if (err) return {{}, err};
        cpp.%s = v;
    }`, pbAccessorName, pbAccessorName, cppFieldName)
	} else {
		forward = fmt.Sprintf(`{
        auto [v, err] = x::json::to_struct(this->%s);
        if (err) return {{}, err};
        *pb.mutable_%s() = v;
    }`, cppFieldName, pbAccessorName)
		backward = fmt.Sprintf(`{
        auto [v, err] = x::json::from_struct(pb.%s());
        if (err) return {{}, err};
        cpp.%s = v;
    }`, pbAccessorName, cppFieldName)
	}
	return forward, backward
}

func anyConversion(
	cppFieldName, pbAccessorName string,
	isOptional bool,
) (forward, backward string) {
	if isOptional {
		forward = fmt.Sprintf(
			"if (this->%s.has_value()) pb.set_%s((*this->%s).dump())",
			cppFieldName,
			pbAccessorName,
			cppFieldName,
		)
		backward = fmt.Sprintf(`if (pb.has_%s()) {
        cpp.%s = x::json::json::parse(pb.%s(), nullptr, false);
    }`, pbAccessorName, cppFieldName, pbAccessorName)
	} else {
		forward = fmt.Sprintf(
			"pb.set_%s(this->%s.dump())",
			pbAccessorName,
			cppFieldName,
		)
		backward = fmt.Sprintf(
			"cpp.%s = x::json::json::parse(pb.%s(), nullptr, false);",
			cppFieldName,
			pbAccessorName,
		)
	}
	return forward, backward
}

func (p *Plugin) generateStructConversion(
	typeRef resolution.TypeRef,
	resolved resolution.Type,
	isOptional bool,
	data *templateData,
	cppFieldName, pbAccessorName string,
) (forward, backward string) {
	if inst, ok := instance.Of(typeRef, data.rawNs, data.table); ok {
		name := p.addInstance(inst, data)
		return freeConversion(
			name+"_to_proto",
			name+"_from_proto",
			isOptional,
			cppFieldName,
			pbAccessorName,
		)
	}
	if resolved.FilePath != data.filePath {
		targetOutputPath := output.GetPath(resolved, "cpp")
		if targetOutputPath != "" {
			data.addConversionIncludes(resolved, targetOutputPath)
		}
	}

	cppType := p.typeRefToCppForTranslator(typeRef, data)
	if isOptional {
		forward = fmt.Sprintf(`if (this->%s.has_value()) {
        auto [v, err] = this->%s->to_proto();
        if (err) return {{}, err};
        *pb.mutable_%s() = v;
    }`, cppFieldName, cppFieldName, pbAccessorName)
		backward = fmt.Sprintf(`if (pb.has_%s()) {
        auto [v, err] = %s::from_proto(pb.%s());
        if (err) return {{}, err};
        cpp.%s = v;
    }`, pbAccessorName, cppType, pbAccessorName, cppFieldName)
	} else {
		forward = fmt.Sprintf(`{
        auto [v, err] = this->%s.to_proto();
        if (err) return {{}, err};
        *pb.mutable_%s() = v;
    }`, cppFieldName, pbAccessorName)
		backward = fmt.Sprintf(`{
        auto [v, err] = %s::from_proto(pb.%s());
        if (err) return {{}, err};
        cpp.%s = v;
    }`, cppType, pbAccessorName, cppFieldName)
	}

	return forward, backward
}

// addInstance adds the translators for inst once and returns their name prefix. They
// are snake-named free functions, not to_proto overloads: Set<Key> and Set<uint32> are
// the same C++ type when Key is a distinct uint32.
func (p *Plugin) addInstance(inst instance.Instance, data *templateData) string {
	name := casing.FieldSnake(inst.Name)
	if data.instances.Contains(inst.Name) {
		return name
	}
	data.instances.Add(inst.Name)
	t := instanceTranslatorData{
		Name:    name,
		CppType: p.typeRefToCppForTranslator(inst.Ref, data),
		PBType:  fmt.Sprintf("%s::%s", data.pbNamespace, inst.Name),
	}
	for _, field := range inst.Fields {
		f := p.processFieldForTranslation(field, data)
		// Field conversions read the struct through this->. An instance translator
		// is a free function, so it reads its self argument.
		f.ForwardExpr = strings.ReplaceAll(f.ForwardExpr, "this->", "self.")
		t.Fields = append(t.Fields, f)
	}
	data.InstanceTranslators = append(data.InstanceTranslators, t)
	return name
}

func (p *Plugin) typeRefToCppForTranslator(
	typeRef resolution.TypeRef,
	data *templateData,
) string {
	if typeRef.IsTypeParam() && typeRef.TypeParam != nil {
		// For defaulted type params, substitute the default
		if typeRef.TypeParam.HasDefault() {
			return p.typeRefToCppForTranslator(*typeRef.TypeParam.Default, data)
		}
		return typeRef.TypeParam.Name
	}

	if typeRef.Name == "Map" && len(typeRef.TypeArgs) == 2 {
		return fmt.Sprintf(
			"std::unordered_map<%s, %s>",
			p.typeRefToCppForTranslator(typeRef.TypeArgs[0], data),
			p.typeRefToCppForTranslator(typeRef.TypeArgs[1], data),
		)
	}
	if mapping := primitiveMapper.Map(typeRef.Name); mapping.TargetType != "" &&
		mapping.TargetType != "void" {
		return mapping.TargetType
	}

	resolved, ok := typeRef.Resolve(data.table)
	if !ok {
		return typeRef.Name
	}
	if form, ok := resolved.Form.(resolution.EnumForm); ok && !form.IsIntEnum {
		return "std::string"
	}

	name := resolved.Name
	if cppDomain, ok := resolved.Domains["cpp"]; ok {
		for _, expr := range cppDomain.Expressions {
			if expr.Name == "name" && len(expr.Values) > 0 {
				name = expr.Values[0].StringValue
			}
		}
	}

	if resolved.FilePath != data.filePath {
		targetOutputPath := output.GetPath(resolved, "cpp")
		if targetOutputPath != "" {
			ns := naming.Namespace(targetOutputPath)
			name = fmt.Sprintf("::%s::%s", ns, name)
		}
	}

	return name + p.typeArgsToCpp(
		resolution.TypeParams(resolved.Form),
		typeRef.TypeArgs,
		data,
	)
}

// typeArgsToCpp returns args as a C++ template argument list, leaving out each argument
// bound to a defaulted parameter in params. It returns "" when no argument is left.
func (p *Plugin) typeArgsToCpp(
	params []resolution.TypeParam,
	args []resolution.TypeRef,
	data *templateData,
) string {
	var out []string
	for i, arg := range args {
		if i < len(params) && params[i].HasDefault() {
			continue
		}
		out = append(out, p.typeRefToCppForTranslator(arg, data))
	}
	if len(out) == 0 {
		return ""
	}
	return "<" + strings.Join(out, ", ") + ">"
}

func (p *Plugin) generateTypeParamConversion(
	field resolution.Field,
	cppFieldName, pbAccessorName string,
) (forward, backward string) {
	typeParamName := field.Type.TypeParam.Name
	// Always use JSON serialization for generic type parameters.
	// This ensures compatibility with the Go server which stores details as JSON.
	// Handle monostate specially since it doesn't have to_json()/parse() methods.
	if field.Optional {
		forward = fmt.Sprintf(`if constexpr (!std::is_same_v<%s, std::monostate>) {
        if (this->%s.has_value()) {
            if (const auto j = this->%s->to_json(); !j.is_null()) {
                auto [v, err] = x::json::to_any(j);
                if (err) return {{}, err};
                *pb.mutable_%s() = v;
            }
        }
    }`, typeParamName, cppFieldName, cppFieldName, pbAccessorName)
		backward = fmt.Sprintf(`if (pb.has_%s()) {
        auto [v, err] = x::json::from_any(pb.%s());
        if (err) return {{}, err};
        if constexpr (std::is_same_v<%s, std::monostate>)
            cpp.%s = std::monostate{};
        else
            cpp.%s = %s::parse(x::json::Parser(v));
    }`,
			pbAccessorName,
			pbAccessorName,
			typeParamName,
			cppFieldName,
			cppFieldName,
			typeParamName,
		)
	} else {
		forward = fmt.Sprintf(`if constexpr (!std::is_same_v<%s, std::monostate>) {
        if (const auto j = this->%s.to_json(); !j.is_null()) {
            auto [v, err] = x::json::to_any(j);
            if (err) return {{}, err};
            *pb.mutable_%s() = v;
        }
    }`, typeParamName, cppFieldName, pbAccessorName)
		backward = fmt.Sprintf(`auto [v, err] = x::json::from_any(pb.%s());
        if (err) return {{}, err};
        if constexpr (std::is_same_v<%s, std::monostate>)
            cpp.%s = std::monostate{};
        else
            cpp.%s = %s::parse(x::json::Parser(v));`,
			pbAccessorName,
			typeParamName,
			cppFieldName,
			cppFieldName,
			typeParamName,
		)
	}
	return forward, backward
}

func (p *Plugin) generateEnumConversion(
	resolved resolution.Type,
	isOptional bool,
	cppFieldName, pbAccessorName, pbSetter string,
	data *templateData,
) (forward, backward string) {
	funcNamespace := enumFuncNamespace(resolved, data)
	value := "this->" + cppFieldName
	if isOptional {
		value = "*" + value
	}
	funcName := funcNamespace + casing.TypeSnake(resolved.Name)
	forward = fmt.Sprintf(`{
        auto [v, err] = %s_to_pb(%s);
        if (err) return {{}, err};
        %s(v);
    }`, funcName, value, pbSetter)
	backward = fmt.Sprintf(`{
        auto [v, err] = %s_from_pb(pb.%s());
        if (err) return {{}, err};
        cpp.%s = v;
    }`, funcName, pbAccessorName, cppFieldName)
	if isOptional {
		forward = fmt.Sprintf("if (this->%s.has_value()) %s", cppFieldName, forward)
		backward = fmt.Sprintf("if (pb.has_%s()) %s", pbAccessorName, backward)
	}
	return forward, backward
}

// enumFuncNamespace returns the namespace prefix of an enum's translator functions,
// qualified when the enum lives in another file. It registers the include the foreign
// translators need.
func enumFuncNamespace(resolved resolution.Type, data *templateData) string {
	if resolved.FilePath == data.filePath {
		return ""
	}
	targetOutputPath := output.GetPath(resolved, "cpp")
	if targetOutputPath == "" {
		return ""
	}
	data.addConversionIncludes(resolved, targetOutputPath)
	return fmt.Sprintf("::%s::", naming.Namespace(targetOutputPath))
}

// generateHandWrittenConversion converts a type hand-written in C++ through its
// to_proto and from_proto members.
func (p *Plugin) generateHandWrittenConversion(
	resolved resolution.Type,
	isOptional bool,
	cppFieldName, pbAccessorName, pbSetter string,
	data *templateData,
) (forward, backward string) {
	cppName := handWrittenName(resolved, data)
	if isOptional {
		return fmt.Sprintf(
				"if (this->%s.has_value()) %s(this->%s->to_proto())",
				cppFieldName,
				pbSetter,
				cppFieldName,
			),
			fmt.Sprintf(
				"if (pb.has_%s()) cpp.%s = %s::from_proto(pb.%s());",
				pbAccessorName,
				cppFieldName,
				cppName,
				pbAccessorName,
			)
	}
	return fmt.Sprintf("%s(this->%s.to_proto())", pbSetter, cppFieldName),
		fmt.Sprintf(
			"cpp.%s = %s::from_proto(pb.%s());",
			cppFieldName,
			cppName,
			pbAccessorName,
		)
}

// handWrittenName returns the C++ name of a type hand-written in C++, qualified when
// it lives in another schema.
func handWrittenName(resolved resolution.Type, data *templateData) string {
	cppName := domain.GetName(resolved, "cpp")
	if resolved.FilePath == data.filePath {
		return cppName
	}
	if target := output.GetPath(resolved, "cpp"); target != "" {
		return fmt.Sprintf("::%s::%s", naming.Namespace(target), cppName)
	}
	return cppName
}

func (p *Plugin) generateArrayConversion(
	field resolution.Field,
	cppFieldName string,
	data *templateData,
) (forward, backward string) {
	pbFieldName := casing.FieldSnake(field.Name)
	pbAccessorName := keywords.Escape(pbFieldName)
	typeRef := field.Type

	if len(typeRef.TypeArgs) == 0 {
		return "// TODO: array without type args", "// TODO: array without type args"
	}

	if arrays.IsNested(typeRef, data.table) {
		return p.generateNestedArrayConversion(
			cppFieldName,
			pbAccessorName,
			typeRef,
			field.Optional,
			data,
		)
	}

	elemType := typeParamDefault(typeRef.TypeArgs[0])
	return p.generateArrayElementConversion(
		cppFieldName,
		pbAccessorName,
		elemType,
		field.Optional,
		data,
	)
}

// typeParamDefault returns the default of the type parameter ref, or ref when it is not
// a type parameter with a default.
func typeParamDefault(ref resolution.TypeRef) resolution.TypeRef {
	for ref.TypeParam != nil && ref.TypeParam.HasDefault() {
		ref = *ref.TypeParam.Default
	}
	return ref
}

// distinctStructBase returns the struct that ref stands for when ref resolves to a
// distinct type over a struct, and ref otherwise. C++ declares such a distinct type as
// an alias of the struct, so a container of it converts as a container of the struct.
func distinctStructBase(
	ref resolution.TypeRef,
	table *resolution.Table,
) resolution.TypeRef {
	resolved, dealiased, ok := resolution.Dealias(ref, table)
	if !ok {
		return ref
	}
	form, ok := resolved.Form.(resolution.DistinctForm)
	if !ok || omit.IsSkipped(resolved, "cpp") {
		return ref
	}
	base := resolution.SubstituteTypeRef(
		form.Base,
		resolution.TypeArgMap(form.TypeParams, dealiased.TypeArgs),
	)
	target, _, ok := resolution.Dealias(base, table)
	if !ok {
		return ref
	}
	if _, isStruct := target.Form.(resolution.StructForm); !isStruct {
		return ref
	}
	return base
}

// instanceArrayConversion converts each element of an array of a generic struct
// instance through the instance's free functions.
func instanceArrayConversion(
	name string,
	isOptional bool,
	cppFieldName, pbAccessorName string,
) (forward, backward string) {
	if isOptional {
		forward = fmt.Sprintf(`if (this->%s.has_value()) {
        auto* wrapper = pb.mutable_%s();
        for (const auto& item : *this->%s) {
            auto [v, err] = %s_to_proto(item);
            if (err) return {{}, err};
            *wrapper->add_values() = v;
        }
    }`, cppFieldName, pbAccessorName, cppFieldName, name)
		backward = fmt.Sprintf(`if (pb.has_%s()) {
        cpp.%s.emplace();
        for (const auto& item : pb.%s().values()) {
            auto [v, err] = %s_from_proto(item);
            if (err) return {{}, err};
            cpp.%s->push_back(std::move(v));
        }
    }`, pbAccessorName, cppFieldName, pbAccessorName, name, cppFieldName)
		return forward, backward
	}
	forward = fmt.Sprintf(`for (const auto& item : this->%s) {
        auto [v, err] = %s_to_proto(item);
        if (err) return {{}, err};
        *pb.add_%s() = v;
    }`, cppFieldName, name, pbAccessorName)
	backward = fmt.Sprintf(`for (const auto& item : pb.%s()) {
        auto [v, err] = %s_from_proto(item);
        if (err) return {{}, err};
        cpp.%s.push_back(std::move(v));
    }`, pbAccessorName, name, cppFieldName)
	return forward, backward
}

// generateArrayElementConversion renders the proto conversion for an array field.
// A nullable array maps to a wrapper message (a list message whose repeated field
// is named values) so absence is distinguishable from emptiness; the generated
// code unwraps the std::optional and gates the wrapper on presence. A required
// array maps to a plain repeated field.
func (p *Plugin) generateArrayElementConversion(
	cppFieldName, pbAccessorName string,
	elemType resolution.TypeRef,
	isOptional bool,
	data *templateData,
) (forward, backward string) {
	elemType = distinctStructBase(elemType, data.table)
	if inst, ok := instance.Of(elemType, data.rawNs, data.table); ok {
		return instanceArrayConversion(
			p.addInstance(inst, data),
			isOptional,
			cppFieldName,
			pbAccessorName,
		)
	}
	if !resolution.IsPrimitive(elemType.Name) {
		forward, backward, ok := p.namedArrayConversion(
			cppFieldName,
			pbAccessorName,
			elemType,
			isOptional,
			data,
		)
		if ok {
			return forward, backward
		}
	}
	if toPB, fromPB, ok := p.elementConversion(elemType, data); ok {
		return itemArrayConversion(
			cppFieldName,
			pbAccessorName,
			toPB,
			fromPB,
			isOptional,
		)
	}
	return primitiveArrayConversion(cppFieldName, pbAccessorName, isOptional)
}

// namedArrayConversion translates an array of structs or unions. It returns false for
// any other element type.
func (p *Plugin) namedArrayConversion(
	cppFieldName, pbAccessorName string,
	elemType resolution.TypeRef,
	isOptional bool,
	data *templateData,
) (forward, backward string, ok bool) {
	resolved, _, ok := resolution.Dealias(elemType, data.table)
	if !ok {
		return "", "", false
	}
	if _, isUnion := resolved.Form.(resolution.UnionForm); isUnion {
		forward, backward = p.generateUnionArrayConversion(
			resolved,
			cppFieldName,
			pbAccessorName,
			isOptional,
			data,
		)
		return forward, backward, true
	}
	if _, isStruct := resolved.Form.(resolution.StructForm); !isStruct {
		return "", "", false
	}
	if resolved.FilePath != data.filePath {
		targetOutputPath := output.GetPath(resolved, "cpp")
		if targetOutputPath != "" {
			data.addConversionIncludes(resolved, targetOutputPath)
		}
	}
	elemCppType := p.typeRefToCppForTranslator(elemType, data)
	if isOptional {
		forward = fmt.Sprintf(`if (this->%s.has_value()) {
        auto* wrapper = pb.mutable_%s();
        for (const auto& item : *this->%s) {
            auto [v, err] = item.to_proto();
            if (err) return {{}, err};
            *wrapper->add_values() = v;
        }
    }`, cppFieldName, pbAccessorName, cppFieldName)
		backward = fmt.Sprintf(`if (pb.has_%s()) {
        cpp.%s.emplace();
        if (auto err = x::pb::from_proto_repeated<%s>(*cpp.%s, pb.%s().values())) return {{}, err};
    }`, pbAccessorName, cppFieldName, elemCppType, cppFieldName, pbAccessorName)
		return forward, backward, true
	}
	forward = fmt.Sprintf(`for (const auto& item : this->%s) {
        auto [v, err] = item.to_proto();
        if (err) return {{}, err};
        *pb.add_%s() = v;
    }`, cppFieldName, pbAccessorName)
	backward = fmt.Sprintf(
		"if (auto err = x::pb::from_proto_repeated<%s>(cpp.%s, pb.%s())) return {{}, err};",
		elemCppType,
		cppFieldName,
		pbAccessorName,
	)
	return forward, backward, true
}

// itemArrayConversion translates an array whose elements each need the toPB and fromPB
// statements of elementConversion.
func itemArrayConversion(
	cppFieldName, pbAccessorName string,
	toPB, fromPB func(string) string,
	isOptional bool,
) (forward, backward string) {
	if isOptional {
		forward = fmt.Sprintf(`if (this->%s.has_value()) {
        auto* wrapper = pb.mutable_%s();
        for (const auto& item : *this->%s) {
            %s
        }
    }`, cppFieldName, pbAccessorName, cppFieldName, toPB("wrapper->add_values"))
		backward = fmt.Sprintf(`if (pb.has_%s()) {
        cpp.%s.emplace();
        for (const auto& item : pb.%s().values()) {
            %s
        }
    }`, pbAccessorName, cppFieldName, pbAccessorName, fromPB("cpp."+cppFieldName+"->"))
		return forward, backward
	}
	forward = fmt.Sprintf(`for (const auto& item : this->%s) {
        %s
    }`, cppFieldName, toPB("pb.add_"+pbAccessorName))
	backward = fmt.Sprintf(`for (const auto& item : pb.%s()) {
        %s
    }`, pbAccessorName, fromPB("cpp."+cppFieldName+"."))
	return forward, backward
}

func primitiveArrayConversion(
	cppFieldName, pbAccessorName string,
	isOptional bool,
) (forward, backward string) {
	if isOptional {
		forward = fmt.Sprintf(`if (this->%s.has_value()) {
        auto* wrapper = pb.mutable_%s();
        for (const auto& item : *this->%s) wrapper->add_values(item);
    }`, cppFieldName, pbAccessorName, cppFieldName)
		backward = fmt.Sprintf(`if (pb.has_%s()) {
        cpp.%s.emplace();
        for (const auto& item : pb.%s().values()) cpp.%s->push_back(item);
    }`, pbAccessorName, cppFieldName, pbAccessorName, cppFieldName)
		return forward, backward
	}
	forward = fmt.Sprintf(
		"for (const auto& item : this->%s) pb.add_%s(item)",
		cppFieldName,
		pbAccessorName,
	)
	backward = fmt.Sprintf(
		"for (const auto& item : pb.%s()) cpp.%s.push_back(item);",
		pbAccessorName,
		cppFieldName,
	)
	return forward, backward
}

// elementConversion returns the per-item statements that translate an array element
// that proto cannot hold as is: a type parameter, a uuid or bytes (directly or through
// aliases and distinct types), a type hand-written in C++, or an enum. toPB takes the
// proto adder and fromPB takes the C++ container prefix ("cpp.field." or
// "cpp.field->"). Both read the loop variable item.
func (p *Plugin) elementConversion(
	elemType resolution.TypeRef,
	data *templateData,
) (toPB, fromPB func(string) string, ok bool) {
	if elemType.TypeParam != nil {
		toPB, fromPB = typeParamElementConversion(elemType.TypeParam.Name)
		return toPB, fromPB, true
	}
	if toPB, fromPB, ok = primitiveElementConversion(elemType, data); ok {
		return toPB, fromPB, true
	}
	resolved, _, ok := resolution.Dealias(elemType, data.table)
	if !ok {
		return narrowElementConversion(elemType, data)
	}
	if _, isDistinct := resolved.Form.(resolution.DistinctForm); isDistinct &&
		omit.IsSkipped(resolved, "cpp") {
		cppName := handWrittenName(resolved, data)
		toPB = func(add string) string {
			return add + "(item.to_proto());"
		}
		fromPB = func(dst string) string {
			return dst + fmt.Sprintf("push_back(%s::from_proto(item));", cppName)
		}
		return toPB, fromPB, true
	}
	if _, ok := resolved.Form.(resolution.EnumForm); !ok {
		return narrowElementConversion(elemType, data)
	}
	if resolution.DropsUnknown(resolved) {
		toPB, fromPB = dropUnknownElementConversion(resolved, data)
		return toPB, fromPB, true
	}
	toPB, fromPB = enumElementConversion(resolved, data)
	return toPB, fromPB, true
}

// typeParamElementConversion returns the statements of elementConversion for an element
// of the type parameter name, which proto holds as an Any.
func typeParamElementConversion(name string) (toPB, fromPB func(string) string) {
	toPB = func(add string) string {
		return fmt.Sprintf(`auto [v, err] = x::json::to_any(x::json::to_json(item));
            if (err) return {{}, err};
            *%s() = v;`, add)
	}
	fromPB = func(dst string) string {
		return fmt.Sprintf(`auto [v, err] = x::json::from_any(item);
            if (err) return {{}, err};
            x::json::Parser parser(v);
            auto value = parser.field<%s>();
            if (parser.error()) return {{}, parser.error()};
            `, name) + dst + "push_back(std::move(value));"
	}
	return toPB, fromPB
}

// primitiveElementConversion returns the statements of elementConversion for an element
// that resolves to a uuid, bytes, a record, or any.
func primitiveElementConversion(
	elemType resolution.TypeRef,
	data *templateData,
) (toPB, fromPB func(string) string, ok bool) {
	switch key.ResolvePrimitive(elemType, data.table) {
	case "uuid":
		toPB = func(add string) string {
			return add + "(item.to_string());"
		}
		fromPB = func(dst string) string {
			return `auto [v, err] = x::uuid::UUID::parse(item);
            if (err) return {{}, err};
            ` + dst + "push_back(v);"
		}
		return toPB, fromPB, true
	case "bytes":
		toPB = func(add string) string {
			return add + "(item.data(), item.size());"
		}
		fromPB = func(dst string) string {
			return dst + "emplace_back(item.begin(), item.end());"
		}
		return toPB, fromPB, true
	case "record":
		data.AddInternal("x/cpp/json/struct.h")
		toPB = func(add string) string {
			return fmt.Sprintf(`auto [v, err] = x::json::to_struct(item);
            if (err) return {{}, err};
            *%s() = v;`, add)
		}
		fromPB = func(dst string) string {
			return `auto [v, err] = x::json::from_struct(item);
            if (err) return {{}, err};
            ` + dst + "push_back(v);"
		}
		return toPB, fromPB, true
	case "any":
		data.AddInternal("x/cpp/json/json.h")
		toPB = func(add string) string {
			return add + "(item.dump());"
		}
		fromPB = func(dst string) string {
			return dst + "push_back(x::json::json::parse(item, nullptr, false));"
		}
		return toPB, fromPB, true
	}
	return nil, nil, false
}

// narrowElementConversion returns the per-item statements that translate an integer
// element that proto holds in a wider integer. The backward statement returns an error
// for an element that does not fit.
func narrowElementConversion(
	elemType resolution.TypeRef,
	data *templateData,
) (toPB, fromPB func(string) string, ok bool) {
	narrow := narrowType(key.ResolvePrimitive(elemType, data.table))
	if narrow == "" {
		return nil, nil, false
	}
	toPB = func(add string) string { return add + "(item);" }
	fromPB = func(dst string) string {
		return fmt.Sprintf(`auto [v, err] = x::pb::narrow<%s>(item);
            if (err) return {{}, err};
            %spush_back(v);`, narrow, dst)
	}
	return toPB, fromPB, true
}

// dropUnknownElementConversion returns the per-item statements that translate an
// element of an enum with @unknown drop, which proto holds as a string. The backward
// statement drops a value that no member has.
func dropUnknownElementConversion(
	resolved resolution.Type,
	data *templateData,
) (toPB, fromPB func(string) string) {
	is := enumFuncNamespace(resolved, data) + naming.EnumIs(resolved.Name)
	toPB = func(add string) string { return add + "(item);" }
	fromPB = func(dst string) string {
		return fmt.Sprintf("if (%s(item)) %spush_back(item);", is, dst)
	}
	return toPB, fromPB
}

// enumElementConversion returns the per-item statements that translate an enum array
// element.
func enumElementConversion(
	resolved resolution.Type,
	data *templateData,
) (toPB, fromPB func(string) string) {
	funcNamespace := enumFuncNamespace(resolved, data)
	pbEnumType := fmt.Sprintf(
		"%s::%s",
		naming.PBNamespace(
			enum.FindPBOutputPath(resolved, data.table),
			resolved.Namespace,
		),
		resolved.Name,
	)
	funcName := funcNamespace + casing.TypeSnake(resolved.Name)
	toPB = func(add string) string {
		return fmt.Sprintf(`auto [v, err] = %s_to_pb(item);
            if (err) return {{}, err};
            %s(v);`, funcName, add)
	}
	fromPB = func(dst string) string {
		return fmt.Sprintf(`auto [v, err] = %s_from_pb(static_cast<%s>(item));
            if (err) return {{}, err};
            %spush_back(v);`, funcName, pbEnumType, dst)
	}
	return toPB, fromPB
}

func (p *Plugin) generateUnionArrayConversion(
	resolved resolution.Type,
	cppFieldName, pbAccessorName string,
	isOptional bool,
	data *templateData,
) (forward, backward string) {
	toProto, fromProto := p.unionTranslatorNames(resolved, data)
	if isOptional {
		forward = fmt.Sprintf(`if (this->%s.has_value()) {
        auto* wrapper = pb.mutable_%s();
        for (const auto& item : *this->%s) {
            auto [v, err] = %s(item);
            if (err) return {{}, err};
            *wrapper->add_values() = v;
        }
    }`, cppFieldName, pbAccessorName, cppFieldName, toProto)
		backward = fmt.Sprintf(`if (pb.has_%s()) {
        cpp.%s.emplace();
        for (const auto& item : pb.%s().values()) {
            auto [v, err] = %s(item);
            if (err) return {{}, err};
            cpp.%s->push_back(v);
        }
    }`, pbAccessorName, cppFieldName, pbAccessorName, fromProto, cppFieldName)
		return forward, backward
	}
	forward = fmt.Sprintf(`for (const auto& item : this->%s) {
        auto [v, err] = %s(item);
        if (err) return {{}, err};
        *pb.add_%s() = v;
    }`, cppFieldName, toProto, pbAccessorName)
	backward = fmt.Sprintf(`for (const auto& item : pb.%s()) {
        auto [v, err] = %s(item);
        if (err) return {{}, err};
        cpp.%s.push_back(v);
    }`, pbAccessorName, fromProto, cppFieldName)
	return forward, backward
}

func (p *Plugin) generateMapConversion(
	field resolution.Field,
	cppFieldName string,
	data *templateData,
) (forward, backward string) {
	src, dst := "this->"+cppFieldName, "cpp."+cppFieldName
	if field.Optional {
		src, dst = "*this->"+cppFieldName, "(*cpp."+cppFieldName+")"
	}
	forward, backward = p.generateMapLoops(field, src, dst, data)
	if len(field.Type.TypeArgs) >= 2 {
		if key.ResolvePrimitive(field.Type.TypeArgs[0], data.table) == "uuid" {
			forward = strings.ReplaceAll(forward, "[k]", "[k.to_string()]")
		}
		backward = p.checkMapKeys(field.Type.TypeArgs[0], backward, data)
	}
	if !field.Optional {
		return forward, backward
	}
	data.AddSystem("type_traits")
	accessorName := keywords.Escape(casing.FieldSnake(field.Name))
	if !strings.HasSuffix(forward, "}") {
		forward += ";"
	}
	forward = fmt.Sprintf(`if (this->%s.has_value()) {
        %s
    }`, cppFieldName, forward)
	backward = fmt.Sprintf(`if (!pb.%s().empty()) {
        cpp.%s = std::decay_t<decltype(*cpp.%s)>{};
        %s
    }`, accessorName, cppFieldName, cppFieldName, backward)
	return forward, backward
}

// checkMapKeys rewrites a map's backward loop so that it validates each protobuf key
// against the C++ key type keyRef.
func (p *Plugin) checkMapKeys(
	keyRef resolution.TypeRef,
	backward string,
	data *templateData,
) string {
	if members, ok := stringEnumMembers(keyRef, data); ok {
		return checkMapKey(backward, members)
	}
	primitive := key.ResolvePrimitive(keyRef, data.table)
	if primitive == "uuid" {
		return parseMapKey(backward)
	}
	if narrow := narrowType(primitive); narrow != "" {
		return narrowMapKey(backward, narrow)
	}
	return backward
}

// narrowMapKey rewrites a map's backward loop so that it narrows each protobuf key to
// keyType and returns a validation error for a key that does not fit.
func narrowMapKey(backward, keyType string) string {
	check := fmt.Sprintf(`
        auto [key, key_err] = x::pb::narrow<%s>(k);
        if (key_err) return {{}, key_err};`, keyType)
	return strings.ReplaceAll(prependToMapLoop(backward, check), "[k]", "[key]")
}

// parseMapKey rewrites a map's backward loop so that it parses each protobuf key as a
// UUID and returns the error of a key that does not parse.
func parseMapKey(backward string) string {
	check := `
        auto [key, key_err] = x::uuid::UUID::parse(k);
        if (key_err) return {{}, key_err};`
	return strings.ReplaceAll(prependToMapLoop(backward, check), "[k]", "[key]")
}

// checkMapKey rewrites a map's backward loop so that it returns a validation error for
// a protobuf key that names no member of the string enum with the given values.
func checkMapKey(backward string, members []string) string {
	quoted := make([]string, len(members))
	for i, m := range members {
		quoted[i] = literal.CppString(m)
	}
	check := fmt.Sprintf(`
        if (auto key_err = x::pb::member(k, {%s}); key_err) return {{}, key_err};`,
		strings.Join(quoted, ", "),
	)
	return prependToMapLoop(backward, check)
}

// prependToMapLoop inserts check at the start of the body of a map's backward loop.
func prependToMapLoop(backward, check string) string {
	if head, body, ok := strings.Cut(backward, ") {"); ok {
		return head + ") {" + check + body
	}
	if head, body, ok := strings.Cut(backward, "()) "); ok {
		return head + "()) {" + check + "\n        " + body + "\n    }"
	}
	return backward
}

// stringEnumMembers returns the values of the members of the string enum that ref
// resolves to. ok is false when ref is not a string enum.
func stringEnumMembers(ref resolution.TypeRef, data *templateData) ([]string, bool) {
	resolved, _, ok := resolution.Dealias(ref, data.table)
	if !ok {
		return nil, false
	}
	form, isEnum := resolved.Form.(resolution.EnumForm)
	if !isEnum || form.IsIntEnum {
		return nil, false
	}
	members := make([]string, len(form.Values))
	for i, v := range form.Values {
		members[i] = v.StringValue()
	}
	return members, true
}

// generateMapLoops returns the loops that translate a map field. The forward loop
// reads the C++ map src, and the backward loop writes the C++ map dst.
func (p *Plugin) generateMapLoops(
	field resolution.Field,
	src, dst string,
	data *templateData,
) (forward, backward string) {
	accessorName := keywords.Escape(casing.FieldSnake(field.Name))
	typeRef := field.Type

	if len(typeRef.TypeArgs) < 2 {
		return "// TODO: map without enough type args", "// TODO: map without enough type args"
	}

	valueType := typeParamDefault(typeRef.TypeArgs[1])
	if valueType.TypeParam != nil {
		return typeParamMapLoops(src, dst, accessorName, valueType.TypeParam.Name)
	}
	valueType = distinctStructBase(valueType, data.table)
	if inst, ok := instance.Of(valueType, data.rawNs, data.table); ok {
		name := p.addInstance(inst, data)
		return callMapLoops(
			src,
			dst,
			accessorName,
			name+"_to_proto",
			name+"_from_proto",
		)
	}
	primitive := key.ResolvePrimitive(valueType, data.table)
	switch primitive {
	case "uuid":
		return uuidMapLoops(src, dst, accessorName)
	case "record":
		data.AddInternal("x/cpp/json/struct.h")
		return recordMapLoops(src, dst, accessorName)
	case "any":
		data.AddInternal("x/cpp/json/json.h")
		return anyMapLoops(src, dst, accessorName)
	case "bytes":
		return bytesMapLoops(src, dst, accessorName)
	}
	// An alias value converts as the type it stands for.
	if value, _, ok := resolution.Dealias(valueType, data.table); ok {
		forward, backward, ok = p.declaredMapLoops(
			src, dst, accessorName, value, valueType, data,
		)
		if ok {
			return forward, backward
		}
	}
	return primitiveMapLoops(src, dst, accessorName, primitive)
}

// declaredMapLoops returns the loops for a map whose value type ref resolves to value,
// a type that a schema declares. ok is false when value converts as a primitive.
func (p *Plugin) declaredMapLoops(
	src, dst, accessorName string,
	value resolution.Type,
	ref resolution.TypeRef,
	data *templateData,
) (forward, backward string, ok bool) {
	if _, isUnion := value.Form.(resolution.UnionForm); isUnion {
		toProto, fromProto := p.unionTranslatorNames(value, data)
		forward, backward = callMapLoops(src, dst, accessorName, toProto, fromProto)
		return forward, backward, true
	}
	if _, isDistinct := value.Form.(resolution.DistinctForm); isDistinct &&
		omit.IsSkipped(value, "cpp") {
		forward, backward = handWrittenMapLoops(
			src, dst, accessorName, handWrittenName(value, data),
		)
		return forward, backward, true
	}
	if _, isStruct := value.Form.(resolution.StructForm); isStruct {
		forward, backward = p.structMapLoops(src, dst, accessorName, value, ref, data)
		return forward, backward, true
	}
	if _, isEnum := value.Form.(resolution.EnumForm); isEnum {
		forward, backward = enumMapLoops(src, dst, accessorName, value, data)
		return forward, backward, true
	}
	return "", "", false
}

// callMapLoops translates a map whose values the functions toProto and fromProto
// translate.
func callMapLoops(
	src, dst, accessorName, toProto, fromProto string,
) (forward, backward string) {
	forward = fmt.Sprintf(`for (const auto& [k, v] : %s) {
        auto [pb_v, err] = %s(v);
        if (err) return {{}, err};
        (*pb.mutable_%s())[k] = pb_v;
    }`, src, toProto, accessorName)
	backward = fmt.Sprintf(`for (const auto& [k, v] : pb.%s()) {
        auto [cpp_v, err] = %s(v);
        if (err) return {{}, err};
        %s[k] = cpp_v;
    }`, accessorName, fromProto, dst)
	return forward, backward
}

// typeParamMapLoops translates a map whose values are the type parameter name, which
// proto holds as an Any.
func typeParamMapLoops(
	src, dst, accessorName, name string,
) (forward, backward string) {
	forward = fmt.Sprintf(`for (const auto& [k, v] : %s) {
        auto [pb_v, err] = x::json::to_any(x::json::to_json(v));
        if (err) return {{}, err};
        (*pb.mutable_%s())[k] = pb_v;
    }`, src, accessorName)
	backward = fmt.Sprintf(`for (const auto& [k, v] : pb.%s()) {
        auto [json_v, err] = x::json::from_any(v);
        if (err) return {{}, err};
        x::json::Parser parser(json_v);
        auto cpp_v = parser.field<%s>();
        if (parser.error()) return {{}, parser.error()};
        %s[k] = std::move(cpp_v);
    }`, accessorName, name, dst)
	return forward, backward
}

// handWrittenMapLoops translates a map whose values are the type cppName, hand-written
// in C++, through its to_proto and from_proto members.
func handWrittenMapLoops(
	src, dst, accessorName, cppName string,
) (forward, backward string) {
	return fmt.Sprintf(
			"for (const auto& [k, v] : %s) (*pb.mutable_%s())[k] = v.to_proto()",
			src,
			accessorName,
		), fmt.Sprintf(
			"for (const auto& [k, v] : pb.%s()) %s[k] = %s::from_proto(v);",
			accessorName,
			dst,
			cppName,
		)
}

// primitiveMapLoops translates a map whose values are primitive. A value that proto
// holds in a wider type is narrowed.
func primitiveMapLoops(
	src, dst, accessorName, primitive string,
) (forward, backward string) {
	forward = fmt.Sprintf(
		"for (const auto& [k, v] : %s) (*pb.mutable_%s())[k] = v",
		src,
		accessorName,
	)
	if narrow := narrowType(primitive); narrow != "" {
		backward = fmt.Sprintf(`for (const auto& [k, v] : pb.%s()) {
        auto [cpp_v, err] = x::pb::narrow<%s>(v);
        if (err) return {{}, err};
        %s[k] = cpp_v;
    }`, accessorName, narrow, dst)
		return forward, backward
	}
	backward = fmt.Sprintf(
		"for (const auto& [k, v] : pb.%s()) %s[k] = v;",
		accessorName,
		dst,
	)

	return forward, backward
}

// uuidMapLoops translates a map whose values are UUIDs, which proto holds as strings.
func uuidMapLoops(src, dst, accessorName string) (forward, backward string) {
	forward = fmt.Sprintf(
		"for (const auto& [k, v] : %s) (*pb.mutable_%s())[k] = v.to_string()",
		src,
		accessorName,
	)
	backward = fmt.Sprintf(`for (const auto& [k, v] : pb.%s()) {
        auto [cpp_v, err] = x::uuid::UUID::parse(v);
        if (err) return {{}, err};
        %s[k] = cpp_v;
    }`, accessorName, dst)
	return forward, backward
}

// enumMapLoops translates a map whose values are the enum value.
func enumMapLoops(
	src, dst, accessorName string,
	value resolution.Type,
	data *templateData,
) (forward, backward string) {
	funcName := enumFuncNamespace(value, data) + casing.TypeSnake(value.Name)
	forward = fmt.Sprintf(`for (const auto& [k, v] : %s) {
        auto [pb_v, err] = %s_to_pb(v);
        if (err) return {{}, err};
        (*pb.mutable_%s())[k] = pb_v;
    }`, src, funcName, accessorName)
	backward = fmt.Sprintf(`for (const auto& [k, v] : pb.%s()) {
        auto [cpp_v, err] = %s_from_pb(v);
        if (err) return {{}, err};
        %s[k] = cpp_v;
    }`, accessorName, funcName, dst)
	return forward, backward
}

// anyMapLoops translates a map whose values are any, which proto holds as JSON bytes.
func anyMapLoops(src, dst, accessorName string) (forward, backward string) {
	forward = fmt.Sprintf(
		"for (const auto& [k, v] : %s) (*pb.mutable_%s())[k] = v.dump()",
		src,
		accessorName,
	)
	backward = fmt.Sprintf(
		"for (const auto& [k, v] : pb.%s()) "+
			"%s[k] = x::json::json::parse(v, nullptr, false);",
		accessorName,
		dst,
	)
	return forward, backward
}

// bytesMapLoops translates a map whose values are bytes, which proto holds as strings.
func bytesMapLoops(src, dst, accessorName string) (forward, backward string) {
	forward = fmt.Sprintf(
		"for (const auto& [k, v] : %s) "+
			"(*pb.mutable_%s())[k].assign(v.begin(), v.end())",
		src,
		accessorName,
	)
	backward = fmt.Sprintf(
		"for (const auto& [k, v] : pb.%s()) %s[k].assign(v.begin(), v.end());",
		accessorName,
		dst,
	)
	return forward, backward
}

func recordMapLoops(src, dst, accessorName string) (forward, backward string) {
	forward = fmt.Sprintf(`for (const auto& [k, v] : %s) {
        auto [pb_v, err] = x::json::to_struct(v);
        if (err) return {{}, err};
        (*pb.mutable_%s())[k] = pb_v;
    }`, src, accessorName)
	backward = fmt.Sprintf(`for (const auto& [k, v] : pb.%s()) {
        auto [cpp_v, err] = x::json::from_struct(v);
        if (err) return {{}, err};
        %s[k] = cpp_v;
    }`, accessorName, dst)
	return forward, backward
}

// structMapLoops translates a map whose values are the struct value.
func (p *Plugin) structMapLoops(
	src, dst, accessorName string,
	value resolution.Type,
	valueType resolution.TypeRef,
	data *templateData,
) (forward, backward string) {
	if value.FilePath != data.filePath {
		targetOutputPath := output.GetPath(value, "cpp")
		if targetOutputPath != "" {
			data.addConversionIncludes(value, targetOutputPath)
		}
	}
	valueCppType := p.typeRefToCppForTranslator(valueType, data)
	forward = fmt.Sprintf(`for (const auto& [k, v] : %s) {
        auto [pb_v, err] = v.to_proto();
        if (err) return {{}, err};
        (*pb.mutable_%s())[k] = pb_v;
    }`, src, accessorName)
	backward = fmt.Sprintf(`for (const auto& [k, v] : pb.%s()) {
        auto [cpp_v, err] = %s::from_proto(v);
        if (err) return {{}, err};
        %s[k] = cpp_v;
    }`, accessorName, valueCppType, dst)
	return forward, backward
}

func (p *Plugin) isFixedSizeUint8Array(
	typeRef resolution.TypeRef,
	table *resolution.Table,
) bool {
	resolved, ok := typeRef.Resolve(table)
	if !ok {
		return false
	}

	form, ok := resolved.Form.(resolution.DistinctForm)
	if !ok {
		return false
	}
	base, ok := arrays.Wrapped(form, table)
	return ok && base.ArraySize != nil && base.TypeArgs[0].Name == "uint8"
}

func (p *Plugin) generateFixedSizeUint8ArrayConversion(
	fieldName, accessorName string,
	optional bool,
	data *templateData,
) (forward, backward string) {
	data.AddSystem("algorithm")

	if optional {
		forward = fmt.Sprintf(
			"if (this->%s.has_value()) pb.set_%s(this->%s->data(), this->%s->size())",
			fieldName,
			accessorName,
			fieldName,
			fieldName,
		)
		backward = fmt.Sprintf(
			"if (pb.has_%s()) std::copy(pb.%s().begin(), pb.%s().end(), "+
				"cpp.%s.emplace().begin());",
			accessorName,
			accessorName,
			accessorName,
			fieldName,
		)
		return forward, backward
	}

	forward = fmt.Sprintf(
		"pb.set_%s(this->%s.data(), this->%s.size())",
		accessorName,
		fieldName,
		fieldName,
	)
	backward = fmt.Sprintf(
		"std::copy(pb.%s().begin(), pb.%s().end(), cpp.%s.begin());",
		accessorName,
		accessorName,
		fieldName,
	)
	return forward, backward
}

func (p *Plugin) generateNestedArrayConversion(
	cppFieldName, pbAccessorName string,
	typeRef resolution.TypeRef,
	isOptional bool,
	data *templateData,
) (forward, backward string) {
	src, dst := "this->"+cppFieldName, "cpp."+cppFieldName+"."
	if isOptional {
		src, dst = "*this->"+cppFieldName, "cpp."+cppFieldName+"->"
	}
	forward, backward, ok := p.structNestedArrayConversion(
		src,
		dst,
		pbAccessorName,
		typeRef,
		data,
	)
	if !ok {
		forward = fmt.Sprintf(`for (const auto& item : %s) {
        auto* wrapper = pb.add_%s();
        for (const auto& v : item) wrapper->add_values(v);
    }`, src, pbAccessorName)
		backward = fmt.Sprintf(`for (const auto& wrapper : pb.%s())
        %spush_back({wrapper.values().begin(), wrapper.values().end()});`, pbAccessorName, dst)
		if narrow := nestedNarrowType(typeRef, data.table); narrow != "" {
			backward = fmt.Sprintf(`for (const auto& wrapper : pb.%s()) {
        auto& inner = %semplace_back();
        for (const auto& v : wrapper.values()) {
            auto [n, err] = x::pb::narrow<%s>(v);
            if (err) return {{}, err};
            inner.push_back(n);
        }
    }`, pbAccessorName, dst, narrow)
		}
	}
	if !isOptional {
		return forward, backward
	}
	// Proto holds an optional nested array as a plain repeated field, so an empty one
	// reads back as absent.
	forward = fmt.Sprintf(`if (this->%s.has_value()) {
        %s
    }`, cppFieldName, forward)
	backward = fmt.Sprintf(`if (!pb.%s().empty()) {
        cpp.%s.emplace();
        %s
    }`, pbAccessorName, cppFieldName, backward)
	return forward, backward
}

// nestedNarrowType returns the C++ type of the inner element of the nested array
// typeRef when proto holds that element in a wider integer, and "" otherwise.
func nestedNarrowType(typeRef resolution.TypeRef, table *resolution.Table) string {
	elemType, ok := arrays.ElementType(typeRef, table)
	if !ok {
		return ""
	}
	innerElem, ok := arrays.ElementType(elemType, table)
	if !ok {
		return ""
	}
	return narrowType(key.ResolvePrimitive(innerElem, table))
}

// structNestedArrayConversion translates an array of arrays of structs (e.g., Member
// for []Members where Members = []Member) through the struct's to_proto and from_proto
// helpers, so the nested conversion type-checks and propagates errors. It returns false
// when the inner element is not a struct.
func (p *Plugin) structNestedArrayConversion(
	src, dst, pbAccessorName string,
	typeRef resolution.TypeRef,
	data *templateData,
) (forward, backward string, ok bool) {
	elemType, ok := arrays.ElementType(typeRef, data.table)
	if !ok {
		return "", "", false
	}
	innerElem, ok := arrays.ElementType(elemType, data.table)
	if !ok {
		return "", "", false
	}
	innerResolved, _, ok := resolution.Dealias(innerElem, data.table)
	if !ok {
		return "", "", false
	}
	if _, isStruct := innerResolved.Form.(resolution.StructForm); !isStruct {
		return "", "", false
	}
	if innerResolved.FilePath != data.filePath {
		targetOutputPath := output.GetPath(innerResolved, "cpp")
		if targetOutputPath != "" {
			data.addConversionIncludes(innerResolved, targetOutputPath)
		}
	}
	innerCppType := p.typeRefToCppForTranslator(innerElem, data)
	forward = fmt.Sprintf(`for (const auto& item : %s) {
        auto* wrapper = pb.add_%s();
        for (const auto& v : item) {
            auto [v_pb, err] = v.to_proto();
            if (err) return {{}, err};
            *wrapper->add_values() = v_pb;
        }
    }`, src, pbAccessorName)
	backward = fmt.Sprintf(`for (const auto& wrapper : pb.%s()) {
        std::vector<%s> inner;
        if (auto err = x::pb::from_proto_repeated<%s>(inner, wrapper.values())) return {{}, err};
        %spush_back(std::move(inner));
    }`, pbAccessorName, innerCppType, innerCppType, dst)
	return forward, backward, true
}

func (p *Plugin) processEnumForTranslation(
	e resolution.Type,
	data *templateData,
) *enumTranslatorData {
	form, ok := e.Form.(resolution.EnumForm)
	if !ok || resolution.DropsUnknown(e) {
		return nil
	}

	pbOutputPath := enum.FindPBOutputPath(e, data.table)
	pbNamespace := naming.PBNamespace(pbOutputPath, e.Namespace)
	cppName := domain.GetName(e, "cpp")

	values := make([]enumValueTranslatorData, 0, len(form.Values))
	for _, v := range form.Values {
		cppValueName := naming.EnumConstant(e.Name, v.Name)
		if form.IsIntEnum {
			cppValueName = cppName + "::" + keywords.Escape(lo.PascalCase(v.Name))
		}
		pbValueName := enum.PBValueName(e.Name, v.Name)

		values = append(values, enumValueTranslatorData{
			CppValue: cppValueName,
			PBValue:  pbValueName,
		})
	}

	return &enumTranslatorData{
		Name:        e.Name,
		CppName:     cppName,
		FuncName:    casing.TypeSnake(e.Name),
		PBNamespace: pbNamespace,
		IsIntEnum:   form.IsIntEnum,
		Values:      values,
	}
}

func (p *Plugin) processArrayWrapperForTranslation(
	dt resolution.Type,
	form resolution.DistinctForm,
	data *templateData,
) *arrayWrapperTranslatorData {
	base, ok := arrays.Wrapped(form, data.table)
	if !ok {
		return nil
	}

	cppName := domain.GetName(dt, "cpp")
	pbName := naming.PBName(dt)
	pbOutputPath := output.GetPBPath(dt)
	pbNamespace := naming.PBNamespace(pbOutputPath, dt.Namespace)

	elemType := base.TypeArgs[0]
	elemCppType := p.typeRefToCppForTranslator(elemType, data)

	elementNeedsConvert := false
	if !resolution.IsPrimitive(elemType.Name) {
		if resolved, _, ok := resolution.Dealias(elemType, data.table); ok {
			_, elementNeedsConvert = resolved.Form.(resolution.StructForm)
		}
	}

	return &arrayWrapperTranslatorData{
		CppName:             cppName,
		PBName:              pbName,
		PBNamespace:         pbNamespace,
		ElementType:         elemCppType,
		ElementNeedsConvert: elementNeedsConvert,
		ElementNarrowType:   narrowType(key.ResolvePrimitive(elemType, data.table)),
	}
}

func deriveProtoInclude(pbOutputPath, namespace string) string {
	if pbOutputPath == "" {
		return ""
	}
	return fmt.Sprintf("%s/%s.pb.h", pbOutputPath, namespace)
}

type templateData struct {
	processedEnums set.Set[string]
	instances      set.Set[string]
	*includes.Manager
	table       *resolution.Table
	jsonPaths   set.Set[string]
	protoPaths  set.Set[string]
	Namespace   string
	rawNs       string
	filePath    string
	pbNamespace string
	Translators []translatorData
	// InstanceTranslators translate the generic uses that have their own message.
	InstanceTranslators []instanceTranslatorData
	UnionTranslators    []unionTranslatorData
	EnumTranslators     []enumTranslatorData
	ArrayWrappers       []arrayWrapperTranslatorData
}

// instanceTranslatorData is the template view of the free functions that move a use of
// a generic struct between its C++ type and its own protobuf message.
type instanceTranslatorData struct {
	// Name prefixes the functions (e.g. key_set_to_proto).
	Name string
	// CppType is the qualified use of the generic struct (e.g. ::x::filter::Set<Key>).
	CppType string
	// PBType is the qualified protobuf message.
	PBType string
	// Fields translate the fields of the generic struct, with its type arguments set.
	Fields []fieldTranslatorData
}

// unionTranslatorData is the template view of the free functions that move a
// discriminated union between its std::variant alias and its protobuf wrapper.
type unionTranslatorData struct {
	// CppName is the std::variant alias (e.g. "Target").
	CppName string
	// SnakeName names the from_proto function (e.g. target_from_proto).
	SnakeName string
	// PBType is the qualified protobuf wrapper message.
	PBType string
	// Bases are the union's extends bases, nested as message fields on the wrapper.
	Bases []unionBaseTranslatorData
	// Variants lists every variant in declaration order.
	Variants []unionVariantTranslatorData
}

type unionBaseTranslatorData struct {
	// CppType is the qualified base struct the variant structs inherit.
	CppType string
	// PBAccessor is the wrapper's message field for the base.
	PBAccessor string
}

type unionVariantTranslatorData struct {
	// TypeName is the variant struct (e.g. "ExitTarget").
	TypeName string
	// PBAccessor is the oneof member field (e.g. "exit").
	PBAccessor string
	// CaseName is the protoc oneof case without its k prefix (e.g. "Exit").
	CaseName string
}

// jsonInclude returns the header to include for a reference to types generated at
// outputPath.
func (d *templateData) jsonInclude(outputPath string) string {
	return json.IncludeFor(d.jsonPaths, outputPath)
}

// addConversionIncludes registers the headers a cross-package conversion of target
// needs: the target's proto.gen.h when the plugin emits one (otherwise the conversions
// are hand-written next to the type) and its JSON header. In a package with no JSON
// header, a cpp include expression on target names the header in place of types.gen.h.
func (d *templateData) addConversionIncludes(
	target resolution.Type,
	targetOutputPath string,
) {
	if d.protoPaths.Contains(targetOutputPath) {
		d.AddInternal(targetOutputPath + "/proto.gen.h")
	}
	if include := domain.GetStringFromType(target, "cpp", "include"); include != "" &&
		!d.jsonPaths.Contains(targetOutputPath) {
		d.AddInternal(include)
		return
	}
	d.AddInternal(d.jsonInclude(targetOutputPath))
}

type arrayWrapperTranslatorData struct {
	CppName             string
	PBName              string
	PBNamespace         string
	ElementType         string
	ElementNeedsConvert bool
	// ElementNarrowType is the C++ type of an integer element that proto holds in a
	// wider integer, or "" for any other element.
	ElementNarrowType string
}

type translatorData struct {
	CppName        string
	PBName         string
	PBNamespace    string
	TypeParamNames string
	Fields         []fieldTranslatorData
	TypeParams     []typeParamData
	ParentTypes    []parentTypeData
	AllFields      []fieldTranslatorData
	IsGeneric      bool
	HasExtends     bool
}

type parentTypeData struct {
	QualifiedName string
}

type typeParamData struct {
	Name string
}

type fieldTranslatorData struct {
	CppName          string
	PBName           string
	ForwardExpr      string
	BackwardExpr     string
	ForwardJSONExpr  string
	BackwardJSONExpr string
	TypeParamName    string
	IsGenericField   bool
}

type enumTranslatorData struct {
	Name        string
	CppName     string
	FuncName    string
	PBNamespace string
	IsIntEnum   bool
	Values      []enumValueTranslatorData
}

type enumValueTranslatorData struct {
	CppValue string
	PBValue  string
}
