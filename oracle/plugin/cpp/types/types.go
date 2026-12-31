// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package types is the Oracle plugin that generates C++ structs and enums from schemas.
package types

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"text/template"

	"github.com/samber/lo"
	"github.com/synnaxlabs/oracle/domain/doc"
	"github.com/synnaxlabs/oracle/domain/key"
	"github.com/synnaxlabs/oracle/domain/omit"
	"github.com/synnaxlabs/oracle/domain/resource"
	"github.com/synnaxlabs/oracle/domain/validation"
	"github.com/synnaxlabs/oracle/internal/casing"
	"github.com/synnaxlabs/oracle/plugin"
	"github.com/synnaxlabs/oracle/plugin/cpp/internal/defaults"
	"github.com/synnaxlabs/oracle/plugin/cpp/internal/includes"
	"github.com/synnaxlabs/oracle/plugin/cpp/keywords"
	cppnaming "github.com/synnaxlabs/oracle/plugin/cpp/naming"
	cppprimitives "github.com/synnaxlabs/oracle/plugin/cpp/primitives"
	"github.com/synnaxlabs/oracle/plugin/domain"
	"github.com/synnaxlabs/oracle/plugin/enum"
	"github.com/synnaxlabs/oracle/plugin/framework"
	"github.com/synnaxlabs/oracle/plugin/internal/arrays"
	"github.com/synnaxlabs/oracle/plugin/output"
	"github.com/synnaxlabs/oracle/plugin/resolver"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// primitiveMapper is the C++-specific primitive type mapper.
var primitiveMapper = cppprimitives.Mapper()

type Plugin struct{ Options Options }

type Options struct {
	FilenamePattern string
}

func DefaultOptions() Options {
	return Options{
		FilenamePattern: "types.gen.h",
	}
}

func New(opts Options) *Plugin { return &Plugin{Options: opts} }

func (p *Plugin) Name() string { return "cpp/types" }

func (p *Plugin) Domains() []string { return []string{"cpp"} }

func (p *Plugin) Requires() []string { return nil }

func (p *Plugin) Generate(req *plugin.Request) (*plugin.Response, error) {
	req = req.OmitFields("cpp")
	resp := &plugin.Response{Files: make([]plugin.File, 0)}

	c, err := collect(req)
	if err != nil {
		return nil, err
	}
	combinedOrder, enumOutputPaths := outputOrder(
		c.structs,
		c.aliases,
		c.typeDefs,
		c.unions,
		req.Resolutions,
	)
	for _, outputPath := range combinedOrder {
		structs := c.structs.Get(outputPath)
		standalone, hasStandalone := enumOutputPaths[outputPath]
		unions := c.unions.Get(outputPath)
		enums := outputEnums(
			outputPath,
			structs,
			c.aliases.Get(outputPath),
			unions,
			standalone,
			hasStandalone,
			req.Resolutions,
		)
		typeDefs := c.typeDefs.Remove(outputPath)
		aliases := c.aliases.Get(outputPath)
		content, err := p.generateFile(
			outputPath,
			structs,
			enums,
			typeDefs,
			aliases,
			unions,
			req.Resolutions,
		)
		if err != nil {
			return nil, errors.Wrapf(err, "failed to generate %s", outputPath)
		}
		resp.Files = append(resp.Files, p.file(outputPath, content))
	}

	typeDefFiles, err := p.generateTypeDefFiles(c.typeDefs, req.Resolutions)
	if err != nil {
		return nil, err
	}
	resp.Files = append(resp.Files, typeDefFiles...)
	return resp, nil
}

// collectors hold the types of each kind that the plugin generates, by output path.
type collectors struct {
	typeDefs, structs, aliases, unions *framework.Collector
}

// collect returns the types of req that the plugin generates.
func collect(req *plugin.Request) (collectors, error) {
	var (
		c   collectors
		err error
	)
	if c.typeDefs, err = framework.CollectDistinct("cpp", req); err != nil {
		return collectors{}, err
	}
	if c.structs, err = framework.CollectStructs("cpp", req); err != nil {
		return collectors{}, err
	}
	if c.aliases, err = framework.CollectAliases("cpp", req); err != nil {
		return collectors{}, err
	}
	c.unions = framework.NewCollector("cpp", req)
	if err = c.unions.AddAll(req.Resolutions.UnionTypes()); err != nil {
		return collectors{}, err
	}
	return c, nil
}

// outputOrder returns the output paths to generate, in order, and the enums that get a
// standalone file because no struct, alias, union, or distinct type shares their path.
// A path that holds only unions gets a file of its own.
func outputOrder(
	structs *framework.Collector,
	aliases *framework.Collector,
	typeDefs *framework.Collector,
	unions *framework.Collector,
	table *resolution.Table,
) ([]string, map[string][]resolution.Type) {
	var order []string
	order = append(order, structs.Paths()...)
	for _, path := range aliases.Paths() {
		if !structs.Has(path) && !typeDefs.Has(path) {
			order = append(order, path)
		}
	}
	for _, path := range unions.Paths() {
		if !structs.Has(path) && !typeDefs.Has(path) && !aliases.Has(path) {
			order = append(order, path)
		}
	}
	standalone := make(map[string][]resolution.Type)
	for _, e := range table.EnumTypes() {
		if omit.IsSkipped(e, "cpp") {
			continue
		}
		enumPath := enum.FindOutputPath(e, table, "cpp")
		if enumPath == "" {
			continue
		}
		if !structs.Has(enumPath) && !aliases.Has(enumPath) &&
			!typeDefs.Has(enumPath) &&
			!unions.Has(enumPath) {
			standalone[enumPath] = append(standalone[enumPath], e)
		}
	}
	for path := range standalone {
		if !slices.Contains(order, path) {
			order = append(order, path)
		}
	}
	return order, standalone
}

// generateTypeDefFiles generates a file for each output path left in typeDefs.
func (p *Plugin) generateTypeDefFiles(
	typeDefs *framework.Collector,
	table *resolution.Table,
) ([]plugin.File, error) {
	var files []plugin.File
	if err := typeDefs.ForEach(
		func(outputPath string, defs []resolution.Type) error {
			var enums []resolution.Type
			if len(defs) > 0 {
				enums = enum.CollectNamespaceEnums(
					defs[0].Namespace,
					outputPath,
					table,
					"cpp",
					nil,
				)
			}
			content, err := p.generateFile(
				outputPath,
				nil,
				enums,
				defs,
				nil,
				nil,
				table,
			)
			if err != nil {
				return errors.Wrapf(err, "failed to generate %s", outputPath)
			}
			files = append(files, p.file(outputPath, content))
			return nil
		},
	); err != nil {
		return nil, err
	}
	return files, nil
}

func (p *Plugin) file(outputPath string, content []byte) plugin.File {
	return plugin.File{
		Path:    fmt.Sprintf("%s/%s", outputPath, p.Options.FilenamePattern),
		Content: content,
	}
}

// outputEnums returns the enums the file at outputPath declares: those its structs
// reference, plus the namespace's enums or the standalone enums at the path.
func outputEnums(
	outputPath string,
	structs []resolution.Type,
	aliases []resolution.Type,
	unions []resolution.Type,
	standalone []resolution.Type,
	hasStandalone bool,
	table *resolution.Table,
) []resolution.Type {
	enums := enum.CollectReferenced(structs, table)
	var namespace string
	switch {
	case len(structs) > 0:
		namespace = structs[0].Namespace
	case hasStandalone:
		return framework.MergeTypes(enums, standalone)
	case len(aliases) > 0 && aliases[0].Namespace != "":
		namespace = aliases[0].Namespace
	case len(unions) > 0:
		namespace = unions[0].Namespace
	default:
		return enums
	}
	return framework.MergeTypes(
		enums,
		enum.CollectNamespaceEnums(namespace, outputPath, table, "cpp", nil),
	)
}

func (p *Plugin) generateFile(
	outputPath string,
	structs []resolution.Type,
	enums []resolution.Type,
	typeDefs []resolution.Type,
	aliases []resolution.Type,
	unions []resolution.Type,
	table *resolution.Table,
) ([]byte, error) {
	namespace, filePath := fileOrigin(structs, typeDefs, aliases, enums, unions)
	data := &templateData{
		OutputPath:  outputPath,
		Namespace:   cppnaming.Namespace(outputPath),
		Enums:       make([]enumData, 0, len(enums)),
		SortedDecls: make([]sortedDeclData, 0),
		Manager:     includes.NewManager(),
		table:       table,
		filePath:    filePath,
	}

	for _, e := range enums {
		if e.FilePath == filePath && !omit.IsSkipped(e, "cpp") {
			data.Enums = append(data.Enums, p.processEnum(e, data))
		}
	}

	data.Resource = p.extractResource(structs, table, data)

	var combinedTypes []resolution.Type
	combinedTypes = append(combinedTypes, typeDefs...)
	combinedTypes = append(combinedTypes, aliases...)
	combinedTypes = append(combinedTypes, structs...)

	if namespace != "" {
		combinedTypes = append(
			combinedTypes,
			namespaceTypes(namespace, outputPath, combinedTypes, table)...,
		)
	}

	var sortedTypes []resolution.Type
	for _, typ := range table.TopologicalSort(combinedTypes) {
		if !omit.IsSkipped(typ, "cpp") {
			sortedTypes = append(sortedTypes, typ)
		}
	}
	for _, typ := range sortedTypes {
		if form, ok := typ.Form.(resolution.StructForm); ok && !form.IsGeneric() {
			name := domain.GetName(typ, "cpp")
			data.ForwardDecls = append(data.ForwardDecls, name)
		}
	}

	p.addSortedDecls(sortedTypes, data)

	var buf bytes.Buffer
	if err := fileTemplate.Execute(&buf, data); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// fileOrigin returns the namespace and schema file of the first of structs, typeDefs,
// aliases, enums, and unions that is not empty.
func fileOrigin(
	structs, typeDefs, aliases, enums, unions []resolution.Type,
) (namespace, filePath string) {
	for _, types := range [][]resolution.Type{structs, typeDefs, aliases, enums, unions} {
		if len(types) > 0 {
			return types[0].Namespace, types[0].FilePath
		}
	}
	return "", ""
}

// namespaceTypes returns the types of namespace not in existing that belong to the
// file at outputPath.
func namespaceTypes(
	namespace string,
	outputPath string,
	existing []resolution.Type,
	table *resolution.Table,
) []resolution.Type {
	existingQNames := make(set.Set[string])
	files := make(set.Set[string])
	for _, t := range existing {
		existingQNames.Add(t.QualifiedName)
		files.Add(t.FilePath)
	}
	var types []resolution.Type
	for _, t := range table.TypesInNamespace(namespace) {
		// Synthetic inline variant payloads flatten into their variant
		// structs; they have no standalone C++ type.
		if existingQNames.Contains(t.QualifiedName) || t.Synthetic {
			continue
		}
		// A type belongs to the file its @cpp output names. One with no output
		// belongs here only when its schema does, since two schemas with one file
		// name share a namespace.
		if p := output.GetPath(t, "cpp"); p != outputPath &&
			(p != "" || !files.Contains(t.FilePath)) {
			continue
		}
		types = append(types, t)
	}
	return types
}

// addSortedDecls adds the declaration of each type in sortedTypes to data, in order.
func (p *Plugin) addSortedDecls(sortedTypes []resolution.Type, data *templateData) {
	declaredNames := make(set.Set[string])
	for _, typ := range sortedTypes {
		switch typ.Form.(type) {
		case resolution.DistinctForm:
			tdd := p.processTypeDef(typ, data)
			if !declaredNames.Contains(tdd.Name) {
				declaredNames.Add(tdd.Name)
				data.SortedDecls = append(data.SortedDecls, sortedDeclData{
					IsTypeDef: true,
					TypeDef:   tdd,
				})
			}
		case resolution.AliasForm:
			aliasData := p.processAlias(typ, data)
			data.SortedDecls = append(data.SortedDecls, sortedDeclData{
				IsAlias: true,
				Alias:   aliasData,
			})
		case resolution.StructForm:
			structData := p.processStruct(typ, data)
			data.SortedDecls = append(data.SortedDecls, sortedDeclData{
				IsStruct: true,
				Struct:   structData,
			})
		case resolution.UnionForm:
			variants, ud := p.processUnion(typ, data)
			for _, v := range variants {
				data.SortedDecls = append(data.SortedDecls, sortedDeclData{
					IsStruct: true,
					Struct:   v,
				})
			}
			data.SortedDecls = append(data.SortedDecls, sortedDeclData{
				IsUnion: true,
				Union:   ud,
			})
		}
	}
}

func (p *Plugin) processEnum(e resolution.Type, data *templateData) enumData {
	form, ok := e.Form.(resolution.EnumForm)
	if !ok {
		return enumData{Name: e.Name}
	}
	addDomainExtras(e, data)
	if form.IsIntEnum {
		data.AddSystem("cstdint")
	}
	values := make([]enumValueData, 0, len(form.Values))
	for _, v := range form.Values {
		// Use snake_case for string enum constants, PascalCase for int enums
		name := keywords.Escape(lo.PascalCase(v.Name))
		if !form.IsIntEnum {
			name = casing.FieldSnake(v.Name)
		}
		values = append(values, enumValueData{
			Name:     name,
			Value:    v.StringValue(),
			IntValue: v.IntValue(),
		})
	}
	dropsUnknown := resolution.DropsUnknown(e)
	var sizes []enumSizeData
	if dropsUnknown {
		data.AddSystem("array")
		data.AddSystem("string_view")
		sizes = groupBySize(values)
	}
	return enumData{
		Name:         e.Name,
		Values:       values,
		IsIntEnum:    form.IsIntEnum,
		Base:         "std::" + form.IntBase() + "_t",
		DropsUnknown: dropsUnknown,
		Sizes:        sizes,
	}
}

// groupBySize groups the values of a string enum by their length in bytes, shortest
// first, so the member check compares a string only with values of its length.
func groupBySize(values []enumValueData) []enumSizeData {
	var sizes []enumSizeData
	for _, v := range values {
		i := slices.IndexFunc(sizes, func(s enumSizeData) bool {
			return s.Size == len(v.Value)
		})
		if i < 0 {
			sizes = append(sizes, enumSizeData{Size: len(v.Value)})
			i = len(sizes) - 1
		}
		sizes[i].Values = append(sizes[i].Values, v)
	}
	slices.SortFunc(sizes, func(a, b enumSizeData) int { return a.Size - b.Size })
	return sizes
}

func (p *Plugin) processTypeDef(td resolution.Type, data *templateData) typeDefData {
	form, ok := td.Form.(resolution.DistinctForm)
	if !ok {
		return typeDefData{Name: td.Name, CppType: "void"}
	}
	name := domain.GetName(td, "cpp")

	tdd := typeDefData{
		Name:    name,
		CppType: p.typeRefToCpp(form.Base, data),
		Doc:     doc.Get(td.Domains),
	}

	if base, ok := arrays.Wrapped(form, data.table); ok {
		p.addArrayWrapper(&tdd, td, base, data)
	}

	return tdd
}

func (p *Plugin) processAlias(alias resolution.Type, data *templateData) aliasData {
	form, ok := alias.Form.(resolution.AliasForm)
	if !ok {
		return aliasData{Name: alias.Name, Target: "void"}
	}

	name := domain.GetName(alias, "cpp")
	target := p.aliasTargetToCpp(form.Target, data)

	var typeParams []string
	for _, tp := range form.TypeParams {
		if tp.HasDefault() {
			continue
		}
		typeParams = append(typeParams, tp.Name)
	}

	return aliasData{
		Name:       name,
		Target:     target,
		IsGeneric:  len(typeParams) > 0,
		TypeParams: typeParams,
	}
}

func (p *Plugin) aliasTargetToCpp(
	typeRef resolution.TypeRef,
	data *templateData,
) string {
	if typeRef.IsTypeParam() && typeRef.TypeParam != nil {
		if typeRef.TypeParam.HasDefault() {
			return p.aliasTargetToCpp(*typeRef.TypeParam.Default, data)
		}
		return typeRef.TypeParam.Name
	}

	if typeRef.Name == "Array" {
		data.AddSystem("vector")
		elementType := "void"
		if len(typeRef.TypeArgs) > 0 {
			elementType = p.aliasTargetToCpp(typeRef.TypeArgs[0], data)
		}
		return fmt.Sprintf("std::vector<%s>", elementType)
	}

	if typeRef.Name == "Map" {
		data.AddSystem("unordered_map")
		keyType := "std::string"
		valueType := "void"
		if len(typeRef.TypeArgs) > 0 {
			keyType = p.aliasTargetToCpp(typeRef.TypeArgs[0], data)
		}
		if len(typeRef.TypeArgs) > 1 {
			valueType = p.aliasTargetToCpp(typeRef.TypeArgs[1], data)
		}
		return fmt.Sprintf("std::unordered_map<%s, %s>", keyType, valueType)
	}

	if resolution.IsPrimitive(typeRef.Name) {
		return p.primitiveToCpp(typeRef.Name, data)
	}

	resolved, ok := typeRef.Resolve(data.table)
	if !ok {
		return typeRef.Name
	}
	// A string enum declares no C++ type, only its member constants.
	if form, ok := resolved.Form.(resolution.EnumForm); ok && !form.IsIntEnum {
		return p.resolveEnumType(resolved, form, data)
	}

	name := qualifiedAliasTarget(resolved, data)
	return p.instantiateAliasTarget(name, typeRef, resolved, data)
}

// instantiateAliasTarget returns the C++ name of the alias target resolved with the
// type arguments of typeRef, omitting arguments whose parameters have defaults.
func (p *Plugin) instantiateAliasTarget(
	name string,
	typeRef resolution.TypeRef,
	resolved resolution.Type,
	data *templateData,
) string {
	var args []string
	form, isStruct := resolved.Form.(resolution.StructForm)
	for i, arg := range typeRef.TypeArgs {
		if isStruct && i < len(form.TypeParams) && form.TypeParams[i].HasDefault() {
			continue
		}
		args = append(args, p.aliasTargetToCpp(arg, data))
	}
	if len(args) > 0 {
		return fmt.Sprintf("%s<%s>", name, strings.Join(args, ", "))
	}
	if isCppTemplateWithAllDefaults(resolved) {
		return name + "<>"
	}
	return name
}

// qualifiedAliasTarget returns the C++ name of the alias target resolved, qualified by
// its namespace when it lives in another file, and adds the include it needs.
func qualifiedAliasTarget(resolved resolution.Type, data *templateData) string {
	name, cppInclude := cppNameAndInclude(resolved)
	targetOutputPath := output.GetPath(resolved, "cpp")
	if resolved.FilePath == data.filePath {
		addLocalHandInclude(resolved, data)
		return name
	}
	if !omit.IsSkipped(resolved, "cpp") && targetOutputPath != "" {
		includePath := cppInclude
		if includePath == "" {
			includePath = fmt.Sprintf("%s/%s", targetOutputPath, "types.gen.h")
		}
		data.AddInternal(includePath)
		return fmt.Sprintf("::%s::%s", cppnaming.Namespace(targetOutputPath), name)
	}
	return qualifyUngenerated(resolved, name, cppInclude, targetOutputPath, data)
}

// cppNameAndInclude returns the C++ name of resolved and the header its @cpp include
// names, or "" when it names none.
func cppNameAndInclude(resolved resolution.Type) (name, include string) {
	name = resolved.Name
	cppDomain, ok := resolved.Domains["cpp"]
	if !ok {
		return name, ""
	}
	for _, expr := range cppDomain.Expressions {
		if len(expr.Values) == 0 {
			continue
		}
		switch expr.Name {
		case "include":
			include = expr.Values[0].StringValue
		case "name":
			name = expr.Values[0].StringValue
		}
	}
	return name, include
}

// qualifyUngenerated returns name qualified for a type in another file that Oracle does
// not generate C++ for, and adds the header its @cpp include names.
func qualifyUngenerated(
	resolved resolution.Type,
	name string,
	cppInclude string,
	targetOutputPath string,
	data *templateData,
) string {
	if cppInclude != "" {
		data.AddInternal(cppInclude)
	}
	if targetOutputPath != "" {
		return fmt.Sprintf("::%s::%s", cppnaming.Namespace(targetOutputPath), name)
	}
	if resolved.Namespace != "" {
		return fmt.Sprintf("::%s::%s", resolved.Namespace, name)
	}
	return name
}

func (p *Plugin) processStruct(entry resolution.Type, data *templateData) structData {
	form, ok := entry.Form.(resolution.StructForm)
	if !ok {
		return structData{Name: entry.Name}
	}
	aliasForm, isAlias := entry.Form.(resolution.AliasForm)
	sd := structData{
		Name:    domain.GetName(entry, "cpp"),
		Doc:     doc.Get(entry.Domains),
		Fields:  make([]fieldData, 0, len(form.Fields)),
		IsAlias: isAlias,
	}
	for _, tp := range form.TypeParams {
		if tp.HasDefault() {
			continue
		}
		sd.TypeParams = append(sd.TypeParams, p.processTypeParam(tp, data))
	}
	sd.IsGeneric = len(sd.TypeParams) > 0
	if isAlias {
		sd.AliasOf = p.typeRefToCpp(aliasForm.Target, data)
		return sd
	}
	p.addStructFields(&sd, entry, form, data)
	addFilter(&sd, entry, data)
	if form.IsGeneric() {
		data.AddSystem("type_traits")
	}
	if hasPBFlag(entry) && !omit.IsSkipped(entry, "pb") {
		if msg, ok := addProtoMessage(entry, data); ok {
			sd.HasProto = true
			sd.ProtoType = msg.typ
			sd.ProtoNamespace = msg.namespace
			sd.ProtoClass = msg.class
		}
	}
	sd.Methods = append(sd.Methods, addDomainExtras(entry, data)...)
	saved := validation.AtMosts(entry, data.table)
	if sd.HasExtends {
		saved = validation.OwnAtMosts(entry, data.table)
	}
	if len(saved) > 0 {
		sd.Methods = append(
			sd.Methods,
			`/// @brief adds a field error to parser for each field above the field that
    /// bounds it. parse does not, since a stored value can break the rule.
    void validate_save(x::json::Parser &parser) const`,
		)
	}
	return sd
}

// addStructFields adds the fields of the struct entry to sd, inherited from its bases
// when C++ inheritance can express them.
func (p *Plugin) addStructFields(
	sd *structData,
	entry resolution.Type,
	form resolution.StructForm,
	data *templateData,
) {
	if resolver.CanUseInheritance(form, "cpp", data.table) {
		p.addInheritedFields(sd, entry, form, data)
	} else {
		for _, field := range resolution.UnifiedFields(entry, data.table) {
			sd.Fields = append(sd.Fields, p.processField(field, entry, data))
		}
	}
	if len(sd.Fields) > 0 || sd.HasExtends {
		data.AddInternal("x/cpp/json/json.h")
	}
}

// addFilter marks sd as a filter struct or as a request that carries a filter, and adds
// the options struct of such a request.
func addFilter(sd *structData, entry resolution.Type, data *templateData) {
	if entry.Filter != nil {
		sd.IsFilter = true
		data.AddSystem("utility")
	}
	where, ok := requestFilter(entry, data.table)
	if !ok {
		return
	}
	sd.Where = where.Name
	sd.OptionsName = strings.TrimSuffix(sd.Name, "Request") + "Options"
	sd.Options = lo.Filter(sd.Fields, func(f fieldData, _ int) bool {
		return f.Name != "where"
	})
	data.AddSystem("utility")
}

// addArrayWrapper fills tdd for a distinct type td that wraps the array base.
func (p *Plugin) addArrayWrapper(
	tdd *typeDefData,
	td resolution.Type,
	base resolution.TypeRef,
	data *templateData,
) {
	tdd.IsArrayWrapper = true
	elemTypeRef := base.TypeArgs[0]
	tdd.ElementType = p.typeRefToCpp(elemTypeRef, data)
	tdd.ElementIsPrimitive = resolution.IsPrimitive(elemTypeRef.Name)
	if base.ArraySize != nil {
		tdd.IsFixedSizeArray = true
		tdd.ArraySize = *base.ArraySize
		data.AddSystem("array")
	} else {
		data.AddSystem("vector")
	}
	tdd.Methods = append(tdd.Methods, addDomainExtras(td, data)...)
	if !omit.IsSkipped(td, "pb") && hasExplicitPBName(td) {
		if msg, ok := addProtoMessage(td, data); ok {
			tdd.HasProto = true
			tdd.ProtoType = msg.typ
			tdd.ProtoNamespace = msg.namespace
			tdd.ProtoClass = msg.class
		}
	}
	data.AddInternal("x/cpp/json/json.h")
}

// protoMessage is the protobuf message that a generated C++ type converts to.
type protoMessage struct{ typ, namespace, class string }

// addProtoMessage returns the protobuf message of t, and adds the includes and the
// forward declaration its conversion declarations need. It returns false when t has no
// pb output path.
func addProtoMessage(t resolution.Type, data *templateData) (protoMessage, bool) {
	pbOutputPath := output.GetPBPath(t)
	if pbOutputPath == "" {
		return protoMessage{}, false
	}
	pbName := cppnaming.PBName(t)
	pbNamespace := cppnaming.PBNamespace(pbOutputPath, t.Namespace)
	data.AddSystem("utility")
	data.AddInternal("x/cpp/errors/errors.h")
	data.addProtoDecl(pbNamespace, pbName)
	return protoMessage{
		typ:       fmt.Sprintf("%s::%s", pbNamespace, pbName),
		namespace: pbNamespace,
		class:     pbName,
	}, true
}

// addDomainExtras adds the includes that the cpp domain of t names, and returns the
// methods it names.
func addDomainExtras(t resolution.Type, data *templateData) []string {
	cppDomain, ok := t.Domains["cpp"]
	if !ok {
		return nil
	}
	var methods []string
	if methodsExpr, found := cppDomain.Expressions.Find("methods"); found {
		for _, v := range methodsExpr.Values {
			if v.StringValue != "" {
				methods = append(methods, v.StringValue)
			}
		}
	}
	if includesExpr, found := cppDomain.Expressions.Find("includes"); found {
		for _, v := range includesExpr.Values {
			if v.StringValue != "" {
				data.AddInternal(v.StringValue)
			}
		}
	}
	if sysIncludesExpr, found := cppDomain.Expressions.Find("system_includes"); found {
		for _, v := range sysIncludesExpr.Values {
			if v.StringValue != "" {
				data.AddSystem(v.StringValue)
			}
		}
	}
	return methods
}

// addInheritedFields adds the bases and own fields of a struct that inherits from its
// bases.
func (p *Plugin) addInheritedFields(
	sd *structData,
	entry resolution.Type,
	form resolution.StructForm,
	data *templateData,
) {
	sd.HasExtends = true
	for _, extendsRef := range form.Extends {
		parent, ok := extendsRef.Resolve(data.table)
		if !ok {
			continue
		}
		qualifiedName := p.resolveExtendsType(extendsRef, parent, data)
		sd.ExtendsTypes = append(sd.ExtendsTypes, qualifiedName)
	}
	// A field that only restates an inherited default keeps the base's member. C++
	// cannot replace a base member's initializer, so the new default moves into a
	// generated constructor; declaring the member again would hide the base's, which
	// every reference through a base type would still see.
	defaultOnly := resolver.DefaultOnlyOverrides(form.Extends, form.Fields, data.table)
	for _, field := range form.Fields {
		fd := p.processField(field, entry, data)
		if !defaultOnly.Contains(field.Name) {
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

func (p *Plugin) processTypeParam(
	tp resolution.TypeParam,
	data *templateData,
) typeParamData {
	tpd := typeParamData{Name: tp.Name}
	if tp.Optional {
		tpd.HasDefault = true
		tpd.Default = "std::monostate"
		data.AddSystem("variant")
	}
	return tpd
}

// cppDefaultValue returns the default initializer for a C++ type based on both
// the C++ type string and the underlying primitive type (if any).
// Returns empty string if no explicit default is needed (e.g., for types with
// proper default constructors like std::string, std::vector, std::optional).
func cppDefaultValue(cppType, underlyingPrimitive string) string {
	if strings.Contains(cppType, "::telem::Timestamp") {
		return "x::telem::Timestamp(0)"
	}
	if strings.Contains(cppType, "::telem::TimeSpan") {
		return "x::telem::TimeSpan(0)"
	}
	if strings.Contains(cppType, "::telem::TimeRange") {
		return "x::telem::TimeRange{}"
	}
	if strings.Contains(cppType, "::telem::Rate") {
		return "x::telem::Rate(0)"
	}
	if strings.Contains(cppType, "::telem::Size") {
		return "x::telem::Size(0)"
	}
	if strings.Contains(cppType, "::telem::Alignment") {
		return "x::telem::Alignment(0)"
	}

	if v := primitiveDefaultValue(underlyingPrimitive); v != "" {
		return v
	}

	switch cppType {
	case "bool":
		return "false"
	case "float", "double":
		return "0"
	case "std::int8_t", "std::int16_t", "std::int32_t", "std::int64_t":
		return "0"
	case "std::uint8_t", "std::uint16_t", "std::uint32_t", "std::uint64_t":
		return "0"
	}

	if strings.HasPrefix(cppType, "x::telem::") {
		switch cppType {
		case "x::telem::Timestamp":
			return "x::telem::Timestamp(0)"
		case "x::telem::TimeSpan":
			return "x::telem::TimeSpan(0)"
		case "x::telem::TimeRange":
			return "x::telem::TimeRange{}"
		default:
			return "{}"
		}
	}

	return ""
}

// primitiveDefaultValue returns the default initializer for the Oracle primitive, or ""
// when the primitive needs none.
func primitiveDefaultValue(primitive string) string {
	switch primitive {
	case "bool":
		return "false"
	case "float32", "float64":
		return "0"
	case "int8", "int16", "int32", "int64":
		return "0"
	case "uint8", "uint12", "uint16", "uint20", "uint32", "uint64":
		return "0"
	case "timestamp":
		return "x::telem::Timestamp(0)"
	case "timespan":
		return "x::telem::TimeSpan(0)"
	case "time_range", "time_range_bounded":
		return "x::telem::TimeRange{}"
	}
	return ""
}

func getUnderlyingPrimitive(
	typeRef resolution.TypeRef,
	table *resolution.Table,
) string {
	if resolution.IsPrimitive(typeRef.Name) {
		return typeRef.Name
	}

	resolved, _, ok := resolution.Dealias(typeRef, table)
	if !ok {
		return ""
	}

	switch form := resolved.Form.(type) {
	case resolution.PrimitiveForm:
		return form.Name
	case resolution.DistinctForm:
		return getUnderlyingPrimitive(form.Base, table)
	}

	return ""
}

// zeroValue returns the member initializer of a required field of typeRef, or "" when
// the type's default constructor gives the zero value.
func (p *Plugin) zeroValue(typeRef resolution.TypeRef, data *templateData) string {
	if isIntEnum(typeRef, data.table) {
		return "{}"
	}
	held := typeRef
	if hand, ok := handWritten(typeRef, data.table); ok {
		held = hand
	}
	return cppDefaultValue(
		p.typeRefToCpp(held, data),
		getUnderlyingPrimitive(typeRef, data.table),
	)
}

// handWritten returns the type that ref stands for through aliases and distinct types
// when that type is hand-written in C++. Both are using declarations in C++, so a field
// of ref holds the hand-written type.
func handWritten(
	ref resolution.TypeRef,
	table *resolution.Table,
) (resolution.TypeRef, bool) {
	resolved, ok := ref.Resolve(table)
	if !ok {
		return resolution.TypeRef{}, false
	}
	if omit.IsHand(resolved, "cpp") {
		return ref, true
	}
	switch form := resolved.Form.(type) {
	case resolution.AliasForm:
		return handWritten(form.Target, table)
	case resolution.DistinctForm:
		return handWritten(form.Base, table)
	}
	return resolution.TypeRef{}, false
}

func isIntEnum(typeRef resolution.TypeRef, table *resolution.Table) bool {
	resolved, _, ok := resolution.Dealias(typeRef, table)
	if !ok {
		return false
	}
	form, ok := resolved.Form.(resolution.EnumForm)
	return ok && form.IsIntEnum
}

// Indirect reports whether field is an x::mem::indirect: an optional field whose value
// holds parent, which std::optional cannot hold before parent is complete. A
// std::vector accepts an incomplete element, so a list field is never indirect.
func Indirect(
	field resolution.Field,
	parent resolution.Type,
	table *resolution.Table,
) bool {
	return field.Optional && field.Type.Name != "Array" &&
		resolution.RefersTo(field.Type, parent.QualifiedName, table)
}

func (p *Plugin) processField(
	field resolution.Field,
	entry resolution.Type,
	data *templateData,
) fieldData {
	cppType := p.typeRefToCpp(field.Type, data)

	var defaultValue string
	if !field.Optional {
		defaultValue = p.zeroValue(field.Type, data)
	} else if lineType, ok := p.filterLineType(field, entry, data); ok {
		cppType = lineType
	} else if Indirect(field, entry, data.table) {
		data.AddInternal("x/cpp/mem/indirect.h")
		cppType = fmt.Sprintf("x::mem::indirect<%s>", cppType)
	} else {
		data.AddSystem("optional")
		cppType = fmt.Sprintf("std::optional<%s>", cppType)
	}

	cppFieldName := domain.GetFieldName(field, "cpp")
	if cppFieldName == field.Name {
		cppFieldName = casing.FieldSnake(field.Name)
	}
	cppFieldName = keywords.Escape(cppFieldName)

	if field.Default != nil {
		if lit := p.defaultRenderer(data).
			Literal(field.Type, *field.Default); lit != "" {
			defaultValue = lit
		}
	}

	return fieldData{
		Name:         cppFieldName,
		CppType:      cppType,
		Doc:          doc.Get(field.Domains),
		DefaultValue: defaultValue,
	}
}

// requestFilter returns the filter that derives entry as its retrieve request.
func requestFilter(
	entry resolution.Type,
	table *resolution.Table,
) (resolution.Type, bool) {
	return lo.Find(table.StructTypes(), func(t resolution.Type) bool {
		return t.Filter != nil && t.Filter.Request == entry.QualifiedName
	})
}

// filterLineType returns the C++ type of a line of the filter entry, which takes a
// plain value or a list in a designated initializer. A bare line, or a typed line of an
// operator type, holds an operator in an x::filter::Field, and a typed list line is an
// x::filter::List. It returns false for any other field.
func (p *Plugin) filterLineType(
	field resolution.Field,
	entry resolution.Type,
	data *templateData,
) (string, bool) {
	if entry.Filter == nil {
		return "", false
	}
	line, ok := lo.Find(entry.Filter.Lines, func(l resolution.Field) bool {
		return l.Name == field.Name
	})
	if !ok {
		return "", false
	}
	if !line.HasType() || resolution.IsOperator(line.Type) {
		data.AddInternal("x/cpp/filter/field.h")
		op := p.typeRefToCpp(field.Type, data)
		return fmt.Sprintf("::x::filter::Field<%s>", op), true
	}
	if field.Type.Name == "Array" && field.Type.ArraySize == nil {
		data.AddInternal("x/cpp/filter/field.h")
		elem := p.typeRefToCpp(field.Type.TypeArgs[0], data)
		return fmt.Sprintf("::x::filter::List<%s>", elem), true
	}
	return "", false
}

func (p *Plugin) defaultRenderer(data *templateData) defaults.Renderer {
	return defaults.Renderer{
		Table:    data.table,
		FilePath: data.filePath,
		TypeName: func(typeRef resolution.TypeRef) string {
			return p.typeRefToCpp(typeRef, data)
		},
		Include: data.AddInternal,
	}
}

func (p *Plugin) typeRefToCpp(typeRef resolution.TypeRef, data *templateData) string {
	if typeRef.IsTypeParam() && typeRef.TypeParam != nil {
		if typeRef.TypeParam.HasDefault() {
			return p.typeRefToCpp(*typeRef.TypeParam.Default, data)
		}
		return typeRef.TypeParam.Name
	}

	if typeRef.Name == "Array" {
		data.AddSystem("vector")
		elementType := "void"
		if len(typeRef.TypeArgs) > 0 {
			elementType = p.typeRefToCpp(typeRef.TypeArgs[0], data)
		}
		return fmt.Sprintf("std::vector<%s>", elementType)
	}

	if typeRef.Name == "Map" {
		data.AddSystem("unordered_map")
		keyType := "std::string"
		valueType := "void"
		if len(typeRef.TypeArgs) > 0 {
			keyType = p.typeRefToCpp(typeRef.TypeArgs[0], data)
		}
		if len(typeRef.TypeArgs) > 1 {
			valueType = p.typeRefToCpp(typeRef.TypeArgs[1], data)
		}
		return fmt.Sprintf("std::unordered_map<%s, %s>", keyType, valueType)
	}

	if resolution.IsPrimitive(typeRef.Name) {
		return p.primitiveToCpp(typeRef.Name, data)
	}

	resolved, ok := typeRef.Resolve(data.table)
	if !ok {
		return "void"
	}

	switch form := resolved.Form.(type) {
	case resolution.StructForm:
		return p.resolveStructType(resolved, typeRef.TypeArgs, data)
	case resolution.EnumForm:
		return p.resolveEnumType(resolved, form, data)
	case resolution.DistinctForm:
		return p.resolveDistinctType(resolved, data)
	case resolution.AliasForm:
		return p.resolveAliasType(resolved, typeRef.TypeArgs, data)
	case resolution.UnionForm:
		return p.resolveUnionType(resolved, data)
	default:
		return "void"
	}
}

// resolveUnionType resolves a discriminated union to its C++ std::variant alias
// name, adding the cross-namespace include when the union lives elsewhere.
func (p *Plugin) resolveUnionType(resolved resolution.Type, data *templateData) string {
	name := domain.GetName(resolved, "cpp")
	if resolved.FilePath != data.filePath {
		targetOutputPath := output.GetPath(resolved, "cpp")
		if targetOutputPath != "" {
			includePath := fmt.Sprintf("%s/%s", targetOutputPath, "types.gen.h")
			data.AddInternal(includePath)
			ns := cppnaming.Namespace(targetOutputPath)
			return fmt.Sprintf("::%s::%s", ns, name)
		}
	}
	return name
}

func (p *Plugin) primitiveToCpp(primitive string, data *templateData) string {
	mapping := primitiveMapper.Map(primitive)
	if mapping.TargetType == "any" {
		return "void"
	}

	for _, imp := range mapping.Imports {
		switch imp.Category {
		case "system":
			data.AddSystem(imp.Path)
		case "internal":
			data.AddInternal(imp.Path)
		}
	}

	return mapping.TargetType
}

func (p *Plugin) resolveStructType(
	resolved resolution.Type,
	typeArgs []resolution.TypeRef,
	data *templateData,
) string {
	name, cppInclude := cppNameAndInclude(resolved)
	targetOutputPath := output.GetPath(resolved, "cpp")
	switch {
	case resolved.FilePath == data.filePath:
		addLocalHandInclude(resolved, data)
	case omit.IsSkipped(resolved, "cpp") || targetOutputPath == "":
		name = qualifyUngenerated(resolved, name, cppInclude, targetOutputPath, data)
	default:
		data.AddInternal(fmt.Sprintf("%s/%s", targetOutputPath, "types.gen.h"))
		name = fmt.Sprintf("::%s::%s", cppnaming.Namespace(targetOutputPath), name)
	}
	return p.buildGenericType(name, typeArgs, &resolved, data)
}

func (p *Plugin) resolveEnumType(
	resolved resolution.Type,
	form resolution.EnumForm,
	data *templateData,
) string {
	if !form.IsIntEnum {
		data.AddSystem("string")
		return "std::string"
	}

	name := resolved.Name

	if resolved.FilePath != data.filePath {
		targetOutputPath := enum.FindOutputPath(resolved, data.table, "cpp")
		if targetOutputPath != "" {
			includePath := fmt.Sprintf("%s/%s", targetOutputPath, "types.gen.h")
			data.AddInternal(includePath)
			ns := cppnaming.Namespace(targetOutputPath)
			name = fmt.Sprintf("::%s::%s", ns, name)
		}
	}

	return name
}

// explicitInclude returns the header declared via `@cpp include` on the type,
// letting a type override the default <output>/types.gen.h include (e.g. to break
// a header cycle with a small hand-written header).
func explicitInclude(resolved resolution.Type) string {
	cppDomain, ok := resolved.Domains["cpp"]
	if !ok {
		return ""
	}
	expr, found := cppDomain.Expressions.Find("include")
	if !found || len(expr.Values) == 0 {
		return ""
	}
	return expr.Values[0].StringValue
}

// addLocalHandInclude adds the `@cpp include` header for a reference to a
// hand-written type in the same namespace. The generated file carries no declaration
// for it, so the reference dangles without the hand header.
func addLocalHandInclude(resolved resolution.Type, data *templateData) {
	if !omit.IsSkipped(resolved, "cpp") {
		return
	}
	if include := explicitInclude(resolved); include != "" {
		data.AddInternal(include)
	}
}

func (p *Plugin) resolveDistinctType(
	resolved resolution.Type,
	data *templateData,
) string {
	name := domain.GetName(resolved, "cpp")

	if resolved.FilePath != data.filePath {
		targetOutputPath := output.GetPath(resolved, "cpp")
		if targetOutputPath != "" {
			includePath := explicitInclude(resolved)
			if includePath == "" {
				includePath = fmt.Sprintf("%s/%s", targetOutputPath, "types.gen.h")
			}
			data.AddInternal(includePath)
		}
		ns := cppnaming.Namespace(targetOutputPath)
		return fmt.Sprintf("::%s::%s", ns, name)
	}
	addLocalHandInclude(resolved, data)
	return name
}

func (p *Plugin) resolveAliasType(
	resolved resolution.Type,
	typeArgs []resolution.TypeRef,
	data *templateData,
) string {
	name := domain.GetName(resolved, "cpp")
	if resolved.FilePath != data.filePath {
		targetOutputPath := output.GetPath(resolved, "cpp")
		if targetOutputPath != "" {
			includePath := explicitInclude(resolved)
			if includePath == "" {
				includePath = fmt.Sprintf("%s/%s", targetOutputPath, "types.gen.h")
			}
			data.AddInternal(includePath)
			ns := cppnaming.Namespace(targetOutputPath)
			name = fmt.Sprintf("::%s::%s", ns, name)
		}
	} else {
		addLocalHandInclude(resolved, data)
	}
	return p.buildGenericType(name, typeArgs, &resolved, data)
}

func (p *Plugin) buildGenericType(
	baseName string,
	typeArgs []resolution.TypeRef,
	targetType *resolution.Type,
	data *templateData,
) string {
	if len(typeArgs) == 0 {
		return baseName
	}

	var typeParams []resolution.TypeParam
	if targetType != nil {
		typeParams = resolution.TypeParams(targetType.Form)
	}
	var args []string
	for i, arg := range typeArgs {
		if i < len(typeParams) && typeParams[i].HasDefault() {
			continue
		}
		args = append(args, p.typeRefToCpp(arg, data))
	}

	if len(args) == 0 {
		if targetType != nil && isCppTemplateWithAllDefaults(*targetType) {
			return baseName + "<>"
		}
		return baseName
	}
	return fmt.Sprintf("%s<%s>", baseName, strings.Join(args, ", "))
}

// isCppTemplateWithAllDefaults reports whether t is a C++ template whose params all
// have defaults. A type param with an explicit default is substituted at generation, so
// it is not a template param, and an optional param gets a std::monostate default.
func isCppTemplateWithAllDefaults(t resolution.Type) bool {
	form, ok := t.Form.(resolution.StructForm)
	if !ok {
		return false
	}

	hasCppTemplateParams := false
	for _, tp := range form.TypeParams {
		if tp.HasDefault() {
			continue
		}
		hasCppTemplateParams = true
		if !tp.Optional {
			return false
		}
	}
	return hasCppTemplateParams
}

type templateData struct {
	Resource *resourceData
	*includes.Manager
	table        *resolution.Table
	OutputPath   string
	Namespace    string
	filePath     string
	ForwardDecls []string
	Enums        []enumData
	SortedDecls  []sortedDeclData
	// protoDecls maps each protobuf namespace to the messages the file names in it.
	protoDecls map[string]set.Set[string]
}

// protoNamespaceData is a protobuf namespace and the messages a file forward-declares
// in it.
type protoNamespaceData struct {
	Namespace string
	Classes   []string
}

// addProtoDecl records that the file names the protobuf message class in the
// namespace ns. The file forward-declares it, so that only proto.gen.h, which defines
// the conversions, includes the .pb.h.
func (d *templateData) addProtoDecl(ns, class string) {
	if d.protoDecls == nil {
		d.protoDecls = make(map[string]set.Set[string])
	}
	ns = strings.TrimPrefix(ns, "::")
	if _, ok := d.protoDecls[ns]; !ok {
		d.protoDecls[ns] = make(set.Set[string])
	}
	d.protoDecls[ns].Add(class)
}

// ProtoForwardDecls returns the protobuf messages the file names, grouped by namespace
// and sorted.
func (d *templateData) ProtoForwardDecls() []protoNamespaceData {
	namespaces := lo.Keys(d.protoDecls)
	slices.Sort(namespaces)
	decls := make([]protoNamespaceData, 0, len(namespaces))
	for _, ns := range namespaces {
		classes := d.protoDecls[ns].Slice()
		slices.Sort(classes)
		decls = append(decls, protoNamespaceData{Namespace: ns, Classes: classes})
	}
	return decls
}

// resourceData contains information for generating resource ID support.
type resourceData struct {
	// TypeName is the resource type name (e.g., "channel", "device", "task").
	TypeName string
	// KeyType is the C++ type name (e.g., "Key").
	KeyType string
	// KeyConversion is the expression to convert key to string (e.g.,
	// "std::to_string(key)" or "key").
	KeyConversion string
}

type sortedDeclData struct {
	Alias     aliasData
	Struct    structData
	TypeDef   typeDefData
	Union     unionData
	IsAlias   bool
	IsStruct  bool
	IsTypeDef bool
	IsUnion   bool
}

type typeDefData struct {
	Name               string
	CppType            string
	Doc                string
	ElementType        string
	ProtoType          string
	ProtoNamespace     string
	ProtoClass         string
	Methods            []string
	ArraySize          int64
	IsArrayWrapper     bool
	IsFixedSizeArray   bool
	ElementIsPrimitive bool
	HasProto           bool
}

type aliasData struct {
	Name       string
	Target     string
	TypeParams []string
	IsGeneric  bool
}

type structData struct {
	ProtoClass     string
	ProtoType      string
	Name           string
	Doc            string
	ProtoNamespace string
	AliasOf        string
	Methods        []string
	ExtendsTypes   []string
	TypeParams     []typeParamData
	Fields         []fieldData
	// InheritedDefaults are inherited members the struct redeclares to change only
	// their default. A generated constructor assigns them.
	InheritedDefaults []inheritedDefaultData
	HasProto          bool
	IsAlias           bool
	IsGeneric         bool
	HasExtends        bool
	// IsFilter is true for the Where of a filter, which combines with &&, ||, and !.
	IsFilter bool
	// Where is the filter of a retrieve request, and is empty for any other struct.
	Where string
	// OptionsName names the struct that holds Options.
	OptionsName string
	// Options are the fields of a retrieve request other than where.
	Options []fieldData
}

// inheritedDefaultData assigns a new default to a member declared by a base struct.
type inheritedDefaultData struct {
	Name  string
	Value string
}

type typeParamData struct {
	Name       string
	Default    string
	HasDefault bool
}

type fieldData struct {
	Name string
	// DefaultValue is the default initializer (e.g., "0", "false", "{}").
	DefaultValue string
	CppType      string
	Doc          string
}

type enumData struct {
	Name      string
	Values    []enumValueData
	IsIntEnum bool
	// Base is the underlying type of an integer enum class.
	Base string
	// DropsUnknown is true when readers drop a value that no member has, so the enum
	// also gets an array of its member values and a member check.
	DropsUnknown bool
	// Sizes groups the values of an enum that drops unknown values by length.
	Sizes []enumSizeData
}

type enumSizeData struct {
	Size   int
	Values []enumValueData
}

type enumValueData struct {
	Name     string
	Value    string
	IntValue int64
}

func hasPBFlag(t resolution.Type) bool {
	_, hasPB := t.Domains["pb"]
	return hasPB
}

// hasExplicitPBName returns true if the type has an explicit @pb name directive.
// This is used to determine if an array wrapper has a corresponding proto message.
func hasExplicitPBName(s resolution.Type) bool {
	if domain, ok := s.Domains["pb"]; ok {
		for _, expr := range domain.Expressions {
			if expr.Name == "name" && len(expr.Values) > 0 &&
				expr.Values[0].StringValue != "" {
				return true
			}
		}
	}
	return false
}

// resolveExtendsType converts a parent TypeRef to a fully qualified C++ type string.
// It also adds the necessary include for the parent's header.
func (p *Plugin) resolveExtendsType(
	extendsRef resolution.TypeRef,
	parent resolution.Type,
	data *templateData,
) string {
	name := domain.GetName(parent, "cpp")

	if parent.FilePath != data.filePath {
		targetOutputPath := output.GetPath(parent, "cpp")
		if targetOutputPath != "" {
			includePath := fmt.Sprintf("%s/%s", targetOutputPath, "types.gen.h")
			data.AddInternal(includePath)
			ns := cppnaming.Namespace(targetOutputPath)
			name = fmt.Sprintf("::%s::%s", ns, name)
		}
	}
	return p.buildGenericType(name, extendsRef.TypeArgs, &parent, data)
}

// extractResource extracts resource metadata from the struct or union with a @resource
// domain, keyed by a struct field with an @key annotation. Returns nil if no suitable
// type is found.
func (p *Plugin) extractResource(
	structs []resolution.Type,
	table *resolution.Table,
	data *templateData,
) *resourceData {
	skip := func(typ resolution.Type) bool { return omit.IsSkipped(typ, "cpp") }
	rawKeyFields := key.Collect(structs, table, skip)
	unions := lo.Filter(table.UnionTypes(), func(typ resolution.Type, _ int) bool {
		return output.GetPath(typ, "cpp") == data.OutputPath
	})
	resData := resource.Extract(
		slices.Concat(structs, unions),
		rawKeyFields,
		skip,
		table,
	)
	if resData == nil {
		return nil
	}
	keyType := p.typeRefToCpp(resData.KeyField.Type, data)

	primitive := resData.KeyField.Primitive
	var keyConversion string
	switch primitive {
	case "string":
		keyConversion = "key"
	case "uuid":
		keyConversion = "key.to_string()"
	default:
		keyConversion = "std::to_string(key)"
	}

	data.AddInternal("client/cpp/resource/id.h")

	return &resourceData{
		TypeName:      resData.TypeName,
		KeyType:       keyType,
		KeyConversion: keyConversion,
	}
}

var templateFuncs = template.FuncMap{
	"enumConstant": cppnaming.EnumConstant,
	"enumValues":   cppnaming.EnumValues,
	"enumIs":       cppnaming.EnumIs,
	"formatDoc":    doc.FormatCpp,
}

var fileTemplate = template.Must(
	template.New("cpp-types").
		Funcs(templateFuncs).
		Parse(`// Code generated by oracle. DO NOT EDIT.

#pragma once
{{- if .HasIncludes}}

{{range .SystemIncludes -}}
#include <{{.}}>
{{end -}}
{{range .InternalIncludes -}}
#include "{{.}}"
{{end}}
{{- end}}
{{- range .ProtoForwardDecls}}

namespace {{.Namespace}} {
{{- range .Classes}}
class {{.}};
{{- end}}
}
{{- end}}

namespace {{.Namespace}} {
{{- if .ForwardDecls}}
{{range .ForwardDecls}}
struct {{.}};
{{- end}}
{{end}}
{{- range $i, $enum := .Enums}}
{{if $i}}
{{end}}
{{if $enum.IsIntEnum}}
enum class {{$enum.Name}} : {{$enum.Base}} {
{{- range $j, $v := $enum.Values}}
    {{$v.Name}} = {{$v.IntValue}},
{{- end}}
};
{{- else}}
{{- range $enum.Values}}
constexpr const char* {{enumConstant $enum.Name .Name}} = "{{.Value}}";
{{- end}}
{{- if $enum.DropsUnknown}}
/// @brief {{enumValues $enum.Name}} holds the value of each {{$enum.Name}} member.
inline constexpr std::array<std::string_view, {{len $enum.Values}}> {{enumValues $enum.Name}} = {
{{- range $enum.Values}}
    {{enumConstant $enum.Name .Name}},
{{- end}}
};

/// @brief {{enumIs $enum.Name}} returns true when v is the value of one of the
/// {{$enum.Name}} members. A reader drops a value for which it returns false.
constexpr bool {{enumIs $enum.Name}}(const std::string_view v) {
    switch (v.size()) {
{{- range $enum.Sizes}}
        case {{.Size}}:
            return {{range $j, $v := .Values}}{{if $j}} || {{end}}v == {{enumConstant $enum.Name $v.Name}}{{end}};
{{- end}}
        default:
            return false;
    }
}
{{- end}}
{{- end}}
{{- end}}
{{- range $i, $d := .SortedDecls}}
{{- if $d.IsTypeDef}}
{{- $td := $d.TypeDef}}
{{if or $i (gt (len $.Enums) 0)}}
{{end}}
{{- if $td.Doc}}
{{formatDoc $td.Name $td.Doc}}
{{- end}}
{{- if $td.IsArrayWrapper}}
{{- if $td.IsFixedSizeArray}}
struct {{$td.Name}} : private std::array<{{$td.ElementType}}, {{$td.ArraySize}}> {
    using Base = std::array<{{$td.ElementType}}, {{$td.ArraySize}}>;

    // Inherit constructors
    using Base::Base;
    {{$td.Name}}() = default;
    {{$td.Name}}(const Base& init) : Base(init) {}

    // Container interface
    using Base::value_type;
    using Base::iterator;
    using Base::const_iterator;
    using Base::reverse_iterator;
    using Base::const_reverse_iterator;
    using Base::size_type;
    using Base::difference_type;
    using Base::reference;
    using Base::const_reference;
    using Base::begin;
    using Base::end;
    using Base::cbegin;
    using Base::cend;
    using Base::rbegin;
    using Base::rend;
    using Base::crbegin;
    using Base::crend;
    using Base::size;
    using Base::empty;
    using Base::max_size;
    using Base::operator[];
    using Base::at;
    using Base::front;
    using Base::back;
    using Base::data;
    using Base::fill;
    using Base::swap;

    static {{$td.Name}} parse(x::json::Parser parser);
    [[nodiscard]] x::json::json to_json() const;
{{- else}}
struct {{$td.Name}} : private std::vector<{{$td.ElementType}}> {
    using Base = std::vector<{{$td.ElementType}}>;

    // Inherit constructors - these are instantiated at point of use, not declaration
    using Base::Base;
    // The default constructor is defined out-of-line below so it instantiates the
    // element type's destructor only after the element type is complete; the element
    // may be forward-declared here to break a reference cycle.
    {{$td.Name}}();
{{- if $td.ElementIsPrimitive}}
    {{$td.Name}}(std::initializer_list<{{$td.ElementType}}> init) : Base(init) {}
{{- end}}

    // Container interface
    using Base::value_type;
    using Base::iterator;
    using Base::const_iterator;
    using Base::reverse_iterator;
    using Base::const_reverse_iterator;
    using Base::size_type;
    using Base::difference_type;
    using Base::reference;
    using Base::const_reference;
    using Base::begin;
    using Base::end;
    using Base::cbegin;
    using Base::cend;
    using Base::rbegin;
    using Base::rend;
    using Base::crbegin;
    using Base::crend;
    using Base::size;
    using Base::empty;
    using Base::max_size;
    using Base::capacity;
    using Base::reserve;
    using Base::shrink_to_fit;
    using Base::operator[];
    using Base::at;
    using Base::front;
    using Base::back;
    using Base::data;
    using Base::push_back;
    using Base::emplace_back;
    using Base::pop_back;
    using Base::insert;
    using Base::emplace;
    using Base::erase;
    using Base::clear;
    using Base::resize;
    using Base::swap;
    using Base::assign;

    static {{$td.Name}} parse(x::json::Parser parser);
    [[nodiscard]] x::json::json to_json() const;
{{- end}}
{{- if $td.HasProto}}

    using proto_type = {{$td.ProtoType}};
    [[nodiscard]] std::pair<{{$td.ProtoType}}, x::errors::Error> to_proto() const;
    static std::pair<{{$td.Name}}, x::errors::Error> from_proto(const {{$td.ProtoType}}& pb);
{{- end}}
{{- if $td.Methods}}

{{- range $td.Methods}}
    {{.}};
{{- end}}
{{- end}}
};
{{- else}}
using {{$td.Name}} = {{$td.CppType}};
{{- end}}
{{- else if $d.IsAlias}}
{{- $a := $d.Alias}}
{{if or $i (gt (len $.Enums) 0)}}
{{end}}
{{- if $a.IsGeneric}}template <{{range $j, $p := $a.TypeParams}}{{if $j}}, {{end}}typename {{$p}}{{end}}>
{{end}}using {{$a.Name}} = {{$a.Target}};
{{- else if $d.IsStruct}}
{{- $s := $d.Struct}}
{{if or $i (gt (len $.Enums) 0)}}
{{end}}
{{- if $s.Options}}
/// @brief {{$s.OptionsName}} holds every field of a {{$s.Name}} except where.
struct {{$s.OptionsName}} {
{{- range $s.Options}}
{{- if .Doc}}
    {{formatDoc .Name .Doc 4 | printf "%s"}}
{{- end}}
    {{.CppType}} {{.Name}}{{if .DefaultValue}} = {{.DefaultValue}}{{end}};
{{- end}}
};

{{end}}
{{- if $s.Doc}}
{{formatDoc $s.Name $s.Doc}}
{{end}}
{{- if $s.IsAlias}}
{{- if $s.IsGeneric}}template <{{range $j, $p := $s.TypeParams}}{{if $j}}, {{end}}typename {{$p.Name}}{{if $p.HasDefault}} = {{$p.Default}}{{end}}{{end}}>
{{end}}using {{$s.Name}} = {{$s.AliasOf}};
{{- else}}
{{- if $s.IsGeneric}}template <{{range $j, $p := $s.TypeParams}}{{if $j}}, {{end}}typename {{$p.Name}}{{if $p.HasDefault}} = {{$p.Default}}{{end}}{{end}}>
{{end}}struct {{$s.Name}}{{if $s.HasExtends}} : {{range $i, $parent := $s.ExtendsTypes}}{{if $i}}, {{end}}public {{$parent}}{{end}}{{end}} {
{{- range $s.Fields}}
{{- if .Doc}}
    {{formatDoc .Name .Doc 4 | printf "%s"}}
{{- end}}
    {{.CppType}} {{.Name}}{{if .DefaultValue}} = {{.DefaultValue}}{{end}};
{{- end}}
{{- if $s.InheritedDefaults}}

    {{$s.Name}}() {
{{- range $s.InheritedDefaults}}
        this->{{.Name}} = {{.Value}};
{{- end}}
    }
{{- end}}

{{- if $s.IsFilter}}

    /// @brief returns a filter that matches when both a and b match.
    friend {{$s.Name}} operator&&({{$s.Name}} a, {{$s.Name}} b) {
        {{$s.Name}} w;
        w.and_.emplace();
        w.and_->push_back(std::move(a));
        w.and_->push_back(std::move(b));
        return w;
    }

    /// @brief returns a filter that matches when a or b matches.
    friend {{$s.Name}} operator||({{$s.Name}} a, {{$s.Name}} b) {
        {{$s.Name}} w;
        w.or_.emplace();
        w.or_->push_back(std::move(a));
        w.or_->push_back(std::move(b));
        return w;
    }

    /// @brief returns a filter that matches when a does not match.
    friend {{$s.Name}} operator!({{$s.Name}} a) {
        {{$s.Name}} w;
        w.not_ = std::move(a);
        return w;
    }
{{- end}}
{{- if $s.Options}}

    /// @brief returns a request for the records that where selects.
    static {{$s.Name}}
    from({{$s.Where}} where, const {{$s.OptionsName}} &options = {}) {
        return {
            .where = std::move(where),
{{- range $s.Options}}
            .{{.Name}} = options.{{.Name}},
{{- end}}
        };
    }
{{- end}}

    static {{$s.Name}} parse(x::json::Parser parser);
    [[nodiscard]] x::json::json to_json() const;
{{- if $s.HasProto}}

    using proto_type = {{$s.ProtoType}};
    [[nodiscard]] std::pair<{{$s.ProtoType}}, x::errors::Error> to_proto() const;
    static std::pair<{{$s.Name}}, x::errors::Error> from_proto(const {{$s.ProtoType}}& pb);
{{- end}}
{{- if $s.Methods}}

{{- range $s.Methods}}
    {{.}};
{{- end}}
{{- end}}
};
{{- end}}
{{- else if $d.IsUnion}}
{{- $u := $d.Union}}
{{if or $i (gt (len $.Enums) 0)}}
{{end}}
{{- if $u.Doc}}
{{formatDoc $u.Name $u.Doc}}
{{- end}}
using {{$u.Name}} = std::variant<{{range $j, $v := $u.Variants}}{{if $j}}, {{end}}{{$v.TypeName}}{{end}}>;

{{$u.Name}} parse_{{$u.SnakeName}}(x::json::Parser parser);
[[nodiscard]] x::json::json to_json(const {{$u.Name}}& value);
{{- if $u.HasProto}}
[[nodiscard]] std::pair<{{$u.ProtoType}}, x::errors::Error> to_proto(const {{$u.Name}}& value);
std::pair<{{$u.Name}}, x::errors::Error> {{$u.SnakeName}}_from_proto(const {{$u.ProtoType}}& pb);
{{- end}}
{{- if $u.Base}}

/// @brief returns the fields every variant of the union shares.
[[nodiscard]] inline const {{$u.Base}}& base(const {{$u.Name}}& value) {
    return std::visit([](const auto& v) -> const {{$u.Base}}& { return v; }, value);
}
{{- end}}
{{- end}}
{{- end}}
{{- range $d := .SortedDecls}}
{{- if and $d.IsTypeDef $d.TypeDef.IsArrayWrapper (not $d.TypeDef.IsFixedSizeArray)}}

inline {{$d.TypeDef.Name}}::{{$d.TypeDef.Name}}() = default;
{{- end}}
{{- end}}
{{- if .Resource}}

const synnax::resource::ID TYPE_RESOURCE_ID("{{.Resource.TypeName}}", "");

inline synnax::resource::ID resource_id(const {{.Resource.KeyType}}& key) {
    return synnax::resource::ID("{{.Resource.TypeName}}", {{.Resource.KeyConversion}});
}
{{- end}}
}
`),
)
