// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package types is the Oracle plugin that generates Protocol Buffers message
// definitions from schemas. Other plugins convert between these messages and the native
// types of each language.
package types

import (
	"bytes"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"text/template"

	"github.com/samber/lo"
	"github.com/synnaxlabs/oracle/domain/doc"
	"github.com/synnaxlabs/oracle/domain/omit"
	"github.com/synnaxlabs/oracle/internal/casing"
	"github.com/synnaxlabs/oracle/plugin"
	"github.com/synnaxlabs/oracle/plugin/domain"
	"github.com/synnaxlabs/oracle/plugin/enum"
	"github.com/synnaxlabs/oracle/plugin/framework"
	"github.com/synnaxlabs/oracle/plugin/gomod"
	"github.com/synnaxlabs/oracle/plugin/internal/arrays"
	"github.com/synnaxlabs/oracle/plugin/output"
	"github.com/synnaxlabs/oracle/plugin/pb/instance"
	pbprimitives "github.com/synnaxlabs/oracle/plugin/pb/primitives"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

const defaultModulePrefix = "github.com/synnaxlabs/synnax/"

// primitiveMapper is the Protobuf-specific primitive type mapper.
var primitiveMapper = pbprimitives.Mapper()

type Plugin struct{ Options Options }

type Options struct {
	FilenamePattern string
}

func DefaultOptions() Options {
	return Options{
		FilenamePattern: "types.gen.proto",
	}
}

func New(opts Options) *Plugin { return &Plugin{Options: opts} }

func (p *Plugin) Name() string { return "pb/types" }

func (p *Plugin) Domains() []string { return []string{"pb"} }

func (p *Plugin) Requires() []string { return nil }

func (p *Plugin) Generate(req *plugin.Request) (*plugin.Response, error) {
	resp := &plugin.Response{Files: make([]plugin.File, 0)}

	structCollector := framework.NewCollector("pb", req).
		WithPathFunc(output.GetPBPath).
		WithSkipFunc(nil)
	if err := structCollector.AddAll(req.Resolutions.StructTypes()); err != nil {
		return nil, err
	}
	// Inline union variant payloads have no standalone type in other targets,
	// but protobuf oneof members must reference a named message, so synthetic
	// payloads generate messages here.
	if err := structCollector.AddAll(
		req.Resolutions.SyntheticStructTypes(),
	); err != nil {
		return nil, err
	}

	unionCollector := framework.NewCollector("pb", req).
		WithPathFunc(output.GetPBPath).
		WithSkipFunc(nil)
	if err := unionCollector.AddAll(req.Resolutions.UnionTypes()); err != nil {
		return nil, err
	}

	if err := p.generateStructFiles(
		req,
		resp,
		structCollector,
		unionCollector,
	); err != nil {
		return nil, err
	}
	if err := p.generateEnumFiles(
		req,
		resp,
		structCollector,
		unionCollector,
	); err != nil {
		return nil, err
	}
	if err := p.generateUnionFiles(req, resp, unionCollector); err != nil {
		return nil, err
	}
	return resp, nil
}

// generateStructFiles adds a file to resp for each output path that holds structs, with
// the enums they reference and the unions at the same path. It removes those unions
// from unionCollector.
func (p *Plugin) generateStructFiles(
	req *plugin.Request,
	resp *plugin.Response,
	structCollector *framework.Collector,
	unionCollector *framework.Collector,
) error {
	return structCollector.ForEach(
		func(outputPath string, structs []resolution.Type) error {
			namespace := ""
			if len(structs) > 0 {
				namespace = structs[0].Namespace
			}
			enums := collectEnums(structs, namespace, outputPath, req.Resolutions)
			var unions []resolution.Type
			if unionCollector.Has(outputPath) {
				unions = unionCollector.Remove(outputPath)
			}
			if !hasEmittableType(structs, enums, unions) {
				return nil
			}
			return p.addFile(req, resp, outputPath, namespace, structs, enums, unions)
		},
	)
}

// generateEnumFiles adds a file to resp for each output path of a schema that holds
// only enums and opts into pb output. Cross-namespace fields that reference these enums
// need the foreign translator to exist.
func (p *Plugin) generateEnumFiles(
	req *plugin.Request,
	resp *plugin.Response,
	structCollector *framework.Collector,
	unionCollector *framework.Collector,
) error {
	enumCollector := framework.NewCollector("pb", req).
		WithPathFunc(func(typ resolution.Type) string {
			return enum.FindPBOutputPath(typ, req.Resolutions)
		}).
		WithSkipFunc(nil)
	if err := enumCollector.AddAll(req.Resolutions.EnumTypes()); err != nil {
		return err
	}
	return enumCollector.ForEach(
		func(outputPath string, enums []resolution.Type) error {
			if structCollector.Has(outputPath) || unionCollector.Has(outputPath) {
				return nil
			}
			var kept []resolution.Type
			for _, e := range enums {
				if !omit.IsSkipped(e, "pb") {
					kept = append(kept, e)
				}
			}
			if len(kept) == 0 {
				return nil
			}
			return p.addFile(req, resp, outputPath, kept[0].Namespace, nil, kept, nil)
		},
	)
}

// generateUnionFiles adds a file to resp for each output path left in unionCollector,
// along with the enums its unions reference.
func (p *Plugin) generateUnionFiles(
	req *plugin.Request,
	resp *plugin.Response,
	unionCollector *framework.Collector,
) error {
	return unionCollector.ForEach(
		func(outputPath string, unions []resolution.Type) error {
			namespace := unions[0].Namespace
			enums := collectEnums(unions, namespace, outputPath, req.Resolutions)
			return p.addFile(req, resp, outputPath, namespace, nil, enums, unions)
		},
	)
}

// collectEnums returns the enums that types reference, merged with the enums of
// namespace that generate at outputPath.
func collectEnums(
	types []resolution.Type,
	namespace string,
	outputPath string,
	table *resolution.Table,
) []resolution.Type {
	return framework.MergeTypes(
		enum.CollectReferenced(types, table),
		enum.CollectNamespaceEnums(
			namespace,
			outputPath,
			table,
			"pb",
			enum.FindPBOutputPath,
		),
	)
}

// addFile generates the proto file for namespace at outputPath and appends it to resp.
func (p *Plugin) addFile(
	req *plugin.Request,
	resp *plugin.Response,
	outputPath string,
	namespace string,
	structs []resolution.Type,
	enums []resolution.Type,
	unions []resolution.Type,
) error {
	content, err := p.generateFile(
		outputPath,
		structs,
		enums,
		unions,
		req.Resolutions,
		req.RepoRoot,
	)
	if err != nil {
		return errors.Wrapf(err, "failed to generate %s", outputPath)
	}
	resp.Files = append(resp.Files, plugin.File{
		Path:    fmt.Sprintf("%s/%s", outputPath, namespace+".proto"),
		Content: content,
	})
	return nil
}

// hasEmittableType reports whether at least one type survives @pb omit
// filtering, so an output path whose types are all omitted produces no file.
func hasEmittableType(structs, enums, unions []resolution.Type) bool {
	for _, group := range [][]resolution.Type{structs, enums, unions} {
		if slices.ContainsFunc(group, func(t resolution.Type) bool {
			return !omit.IsSkipped(t, "pb")
		}) {
			return true
		}
	}
	return false
}

func (p *Plugin) generateFile(
	outputPath string,
	structs []resolution.Type,
	enums []resolution.Type,
	unions []resolution.Type,
	table *resolution.Table,
	repoRoot string,
) ([]byte, error) {
	var namespace, filePath string
	switch {
	case len(structs) > 0:
		namespace, filePath = structs[0].Namespace, structs[0].FilePath
	case len(unions) > 0:
		namespace, filePath = unions[0].Namespace, unions[0].FilePath
	case len(enums) > 0:
		namespace, filePath = enums[0].Namespace, enums[0].FilePath
	}

	data := &templateData{
		Package:    derivePackageName(outputPath, namespace),
		GoPackage:  deriveGoPackage(outputPath, repoRoot),
		OutputPath: outputPath,
		Namespace:  namespace,
		filePath:   filePath,
		Messages:   make([]messageData, 0, len(structs)),
		Enums:      make([]enumData, 0, len(enums)),
		imports:    newImportManager(),
		instances:  make(map[string]string),
		table:      table,
	}

	if err := p.addTypes(data, structs, enums, unions); err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	if err := fileTemplate.Execute(&buf, data); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// addTypes adds to data the enums, structs, and unions that survive @pb omit filtering.
// It keeps only the enums declared in the file that data generates.
func (p *Plugin) addTypes(
	data *templateData,
	structs []resolution.Type,
	enums []resolution.Type,
	unions []resolution.Type,
) error {
	for _, e := range enums {
		if e.FilePath != data.filePath || omit.IsSkipped(e, "pb") ||
			resolution.DropsUnknown(e) {
			continue
		}
		ed, err := processEnum(e)
		if err != nil {
			return errors.Wrapf(err, "enum %s", e.Name)
		}
		data.Enums = append(data.Enums, ed)
	}
	for _, entry := range structs {
		if omit.IsSkipped(entry, "pb") {
			continue
		}
		msg, err := p.processStruct(entry, data)
		if err != nil {
			return err
		}
		if !msg.Skip {
			data.Messages = append(data.Messages, msg)
		}
	}
	for _, entry := range unions {
		if omit.IsSkipped(entry, "pb") {
			continue
		}
		msg, err := p.processUnion(entry, data)
		if err != nil {
			return err
		}
		data.Messages = append(data.Messages, msg)
	}
	return nil
}

// derivePackageName names the proto package generated at outputPath for the schema
// namespace. The C++ plugins mirror it in naming.PBNamespace.
func derivePackageName(outputPath, namespace string) string {
	return deriveLayerPrefix(outputPath) + "." + namespace + ".pb"
}

func deriveLayerPrefix(outputPath string) string {
	parts := strings.Split(outputPath, "/")
	// For core/pkg/{layer}/... paths, use the layer as prefix
	if len(parts) >= 3 && parts[0] == "core" && parts[1] == "pkg" {
		return parts[2]
	}
	// For other paths, use the first component
	if len(parts) >= 1 && parts[0] != "" {
		return parts[0]
	}
	return "synnax"
}

func deriveGoPackage(outputPath, repoRoot string) string {
	return gomod.ResolveImportPath(outputPath, repoRoot, defaultModulePrefix)
}

func processEnum(e resolution.Type) (enumData, error) {
	form, ok := e.Form.(resolution.EnumForm)
	if !ok {
		return enumData{Name: e.Name}, nil
	}
	ed := enumData{
		Name:   e.Name,
		Doc:    doc.Get(e.Domains),
		Values: make([]enumValueData, 0, len(form.Values)+1),
	}
	prefix := toScreamingSnake(e.Name) + "_"
	unspecified := prefix + "UNSPECIFIED"
	// Translators map members by name, so numbers need not match member values. An
	// unset proto3 field reads as 0, which names no member unless the enum declares
	// its own unspecified member first or keeps the numbers a stable release shipped.
	legacy := hasLegacyNumbers(e)
	offset := 1
	first := ""
	if len(form.Values) > 0 {
		first = prefix + toScreamingSnake(form.Values[0].Name)
	}
	if first == unspecified || legacy {
		offset = 0
	} else {
		ed.Values = append(ed.Values, enumValueData{Name: unspecified})
	}
	// A legacy string enum numbers its members by position. A removed member's number
	// stays reserved, so the members after it keep the numbers a release shipped.
	reserved, err := pbInts(e.Domains, "reserved")
	if err != nil {
		return enumData{}, err
	}
	if len(reserved) > 0 && (!legacy || form.IsIntEnum) {
		return enumData{}, errors.New(
			"@pb reserved on an enum needs @pb legacy_numbers and string members",
		)
	}
	if removed := len(resolution.RemovedMembers(e)); legacy && !form.IsIntEnum &&
		removed != len(reserved) {
		return enumData{}, errors.Newf(
			"removes %d members but reserves %d protobuf numbers",
			removed,
			len(reserved),
		)
	}
	slices.Sort(reserved)
	ed.Reserved = strings.Join(lo.Map(reserved, func(n, _ int) string {
		return strconv.Itoa(n)
	}), ", ")
	number := offset
	for _, v := range form.Values {
		for slices.Contains(reserved, number) {
			number++
		}
		n := number
		if legacy && form.IsIntEnum {
			n = int(v.IntValue())
		}
		ed.Values = append(ed.Values, enumValueData{
			Name:   enum.PBValueName(e.Name, v.Name),
			Number: n,
		})
		number++
	}
	return ed, nil
}

func (p *Plugin) processStruct(
	entry resolution.Type,
	data *templateData,
) (messageData, error) {
	_, ok := entry.Form.(resolution.StructForm)
	if !ok {
		if _, isAlias := entry.Form.(resolution.AliasForm); isAlias {
			return messageData{Skip: true}, nil
		}
		return messageData{Skip: true}, nil
	}

	name := getPBName(entry)
	if name == "" {
		name = entry.Name
	}

	md := messageData{Name: name, Doc: doc.Get(entry.Domains)}
	if err := p.processFields(
		&md,
		resolution.UnifiedFields(entry, data.table),
		entry.Domains,
		data,
	); err != nil {
		return messageData{}, errors.Wrapf(err, "struct %q", entry.Name)
	}
	return md, nil
}

func (p *Plugin) processFields(
	md *messageData,
	fields []resolution.Field,
	domains map[string]resolution.Domain,
	data *templateData,
) error {
	md.Fields = make([]fieldData, 0, len(fields))
	reserved, err := pbInts(domains, "reserved")
	if err != nil {
		return err
	}
	owners := make(map[int]string, len(fields))
	for _, n := range reserved {
		owners[n] = ""
	}
	for i, field := range fields {
		number := i + 1
		pinned, err := pbInts(field.Domains, "number")
		if err != nil {
			return errors.Wrapf(err, "field %q", field.Name)
		}
		if len(pinned) > 1 {
			return errors.Newf("field %q: @pb number takes one number", field.Name)
		}
		if len(pinned) == 1 {
			number = pinned[0]
		}
		if owner, taken := owners[number]; taken {
			if owner == "" {
				return errors.Newf(
					"field %q: protobuf number %d is reserved",
					field.Name,
					number,
				)
			}
			return errors.Newf(
				"fields %q and %q share protobuf number %d",
				owner,
				field.Name,
				number,
			)
		}
		owners[number] = field.Name
		// An omitted field keeps its number, reserved, so later fields never shift.
		if omit.IsField(field, "pb") {
			reserved = append(reserved, number)
			continue
		}
		fd, err := p.processField(field, number, data)
		if err != nil {
			return err
		}
		md.Fields = append(md.Fields, fd)
	}
	slices.Sort(reserved)
	md.Reserved = strings.Join(lo.Map(reserved, func(n, _ int) string {
		return strconv.Itoa(n)
	}), ", ")
	return nil
}

// hasLegacyNumbers reports whether an enum declares @pb legacy_numbers, which keeps the
// numbers a stable release shipped: member values for an int enum, positions from 0 for
// a string enum, and no unspecified member.
func hasLegacyNumbers(e resolution.Type) bool {
	d, ok := e.Domains["pb"]
	if !ok {
		return false
	}
	_, ok = d.Expressions.Find("legacy_numbers")
	return ok
}

// pbInts returns the positive integer values of the @pb expression of the given name.
func pbInts(domains map[string]resolution.Domain, name string) ([]int, error) {
	d, ok := domains["pb"]
	if !ok {
		return nil, nil
	}
	var ints []int
	for _, expr := range d.Expressions {
		if expr.Name != name {
			continue
		}
		if len(expr.Values) == 0 {
			return nil, errors.Newf("@pb %s needs a number", name)
		}
		for _, v := range expr.Values {
			if v.Kind != resolution.ValueKindInt || v.IntValue < 1 {
				return nil, errors.Newf("@pb %s takes positive integers", name)
			}
			ints = append(ints, int(v.IntValue))
		}
	}
	return ints, nil
}

// addInstance adds the message of inst to the file once and returns its name. It fails
// when a different generic use already has the name.
func (p *Plugin) addInstance(
	inst instance.Instance,
	data *templateData,
) (string, error) {
	use := typeString(inst.Ref)
	if prev, ok := data.instances[inst.Name]; ok {
		if prev != use {
			return "", errors.Newf(
				"generic uses %s and %s share the protobuf message name %s",
				prev,
				use,
				inst.Name,
			)
		}
		return inst.Name, nil
	}
	data.instances[inst.Name] = use
	md := messageData{Name: inst.Name, Doc: doc.Get(inst.Generic.Domains)}
	err := p.processFields(&md, inst.Fields, inst.Generic.Domains, data)
	if err != nil {
		return "", errors.Wrapf(err, "instance %q", inst.Name)
	}
	data.Messages = append(data.Messages, md)
	return inst.Name, nil
}

// typeString writes ref with its namespaces and array sizes, such as
// first.Box<string>.
func typeString(ref resolution.TypeRef) string {
	s := ref.Name
	if len(ref.TypeArgs) > 0 {
		args := lo.Map(ref.TypeArgs, func(arg resolution.TypeRef, _ int) string {
			return typeString(arg)
		})
		s += "<" + strings.Join(args, ", ") + ">"
	}
	if ref.ArraySize != nil {
		s += "[" + strconv.FormatInt(*ref.ArraySize, 10) + "]"
	}
	return s
}

func (p *Plugin) processField(
	field resolution.Field,
	number int,
	data *templateData,
) (fieldData, error) {
	field.Type = protoShape(field.Type)
	if arrays.IsFixedSizeUint8(field.Type, data.table) {
		return fieldData{
			Name:       casing.FieldSnake(field.Name),
			Doc:        doc.Get(field.Domains),
			Type:       "bytes",
			Number:     number,
			IsOptional: field.Optional,
			IsRepeated: false, // bytes is not repeated
		}, nil
	}

	isArray := arrays.IsArray(field.Type, data.table)

	if arrays.IsNested(field.Type, data.table) {
		wrapperName, err := p.generateNestedArrayWrapper(field.Type, data)
		if err != nil {
			return fieldData{}, errors.Wrapf(err, "field %q", field.Name)
		}
		return fieldData{
			Name:       casing.FieldSnake(field.Name),
			Doc:        doc.Get(field.Domains),
			Type:       wrapperName,
			Number:     number,
			IsOptional: field.Optional,
			IsRepeated: true,
		}, nil
	}

	// An optional list cannot be `optional repeated` in proto3, so wrap the repeated
	// field in a message: an absent message is "not loaded" (null), a present message
	// with an empty list is "loaded, empty". The message field is inherently nullable.
	if field.Optional && isArray {
		wrapperName, err := p.generateOptionalArrayWrapper(field.Type, data)
		if err != nil {
			return fieldData{}, errors.Wrapf(err, "field %q", field.Name)
		}
		return fieldData{
			Name:       casing.FieldSnake(field.Name),
			Doc:        doc.Get(field.Domains),
			Type:       wrapperName,
			Number:     number,
			IsOptional: false,
			IsRepeated: false,
		}, nil
	}

	protoType, err := p.typeToProto(field.Type, data)
	if err != nil {
		return fieldData{}, errors.Wrapf(err, "field %q", field.Name)
	}

	// Protobuf allows no label on a map field.
	kind, _ := resolution.CollectionKind(field.Type, data.table)
	isMap := kind == "Map" && !field.Type.IsTypeParam()
	return fieldData{
		Name:       casing.FieldSnake(field.Name),
		Doc:        doc.Get(field.Domains),
		Type:       protoType,
		Number:     number,
		IsOptional: field.Optional && !isMap,
		IsRepeated: isArray,
	}, nil
}

// generateOptionalArrayWrapper registers (once) a wrapper message holding the
// repeated element type, so an optional list can be represented as a nullable
// message field. Returns the wrapper message name.
func (p *Plugin) generateOptionalArrayWrapper(
	typeRef resolution.TypeRef,
	data *templateData,
) (string, error) {
	elemType, ok := arrays.ElementType(typeRef, data.table)
	if !ok {
		return "", errors.New("could not get element type for optional array")
	}
	elemProtoType, err := p.typeToProto(elemType, data)
	if err != nil {
		return "", errors.Wrap(
			err,
			"could not convert optional array element type to proto",
		)
	}
	wrapperName := arrays.OptionalWrapperName(typeRef, data.Namespace, data.table)
	if data.wrapperMessages == nil {
		data.wrapperMessages = make(set.Set[string])
	}
	if !data.wrapperMessages.Contains(wrapperName) {
		data.wrapperMessages.Add(wrapperName)
		data.Messages = append(data.Messages, messageData{
			Name: wrapperName,
			Fields: []fieldData{
				{Name: "values", Type: elemProtoType, Number: 1, IsRepeated: true},
			},
		})
	}
	return wrapperName, nil
}

func (p *Plugin) generateNestedArrayWrapper(
	typeRef resolution.TypeRef,
	data *templateData,
) (string, error) {
	elemType, ok := arrays.ElementType(typeRef, data.table)
	if !ok {
		return "", errors.New("could not get element type for nested array")
	}

	innerElemType, ok := arrays.ElementType(elemType, data.table)
	if !ok {
		return "", errors.New("could not get inner element type for nested array")
	}

	innerProtoType, err := p.typeToProto(innerElemType, data)
	if err != nil {
		return "", errors.Wrap(err, "could not convert inner element type to proto")
	}

	wrapperName := arrays.NestedWrapperName(typeRef, data.Namespace, data.table)

	if data.wrapperMessages == nil {
		data.wrapperMessages = make(set.Set[string])
	}
	if !data.wrapperMessages.Contains(wrapperName) {
		data.wrapperMessages.Add(wrapperName)
		data.Messages = append(data.Messages, messageData{
			Name: wrapperName,
			Fields: []fieldData{
				{Name: "values", Type: innerProtoType, Number: 1, IsRepeated: true},
			},
		})
	}

	return wrapperName, nil
}

// protoShape follows a type parameter to its default, the type typeToProto renders for
// it. A type parameter with no default stays as it is and renders as Any.
func protoShape(ref resolution.TypeRef) resolution.TypeRef {
	for ref.IsTypeParam() && ref.TypeParam != nil && ref.TypeParam.HasDefault() {
		ref = *ref.TypeParam.Default
	}
	return ref
}

func (p *Plugin) typeToProto(
	typeRef resolution.TypeRef,
	data *templateData,
) (string, error) {
	if typeRef.IsTypeParam() && typeRef.TypeParam != nil {
		if typeRef.TypeParam.HasDefault() {
			return p.typeToProto(*typeRef.TypeParam.Default, data)
		}
		data.imports.add("google/protobuf/any.proto")
		return "google.protobuf.Any", nil
	}

	resolved, ok := typeRef.Resolve(data.table)
	if !ok {
		return "", errors.Newf("failed to resolve type reference %q", typeRef.Name)
	}

	switch form := resolved.Form.(type) {
	case resolution.PrimitiveForm:
		return primitiveToProto(form, data)

	case resolution.BuiltinGenericForm:
		return p.builtinGenericToProto(form, typeRef, data)

	case resolution.StructForm:
		if inst, ok := instance.Of(typeRef, data.Namespace, data.table); ok {
			return p.addInstance(inst, data)
		}
		return p.resolveStructType(resolved, data)

	case resolution.EnumForm:
		// A reader drops an unknown value, so protobuf holds the raw string.
		if resolution.DropsUnknown(resolved) {
			return "string", nil
		}
		return p.resolveEnumType(resolved, data), nil

	case resolution.AliasForm:
		return p.typeToProto(resolution.SubstituteTypeRef(
			form.Target,
			resolution.TypeArgMap(form.TypeParams, typeRef.TypeArgs),
		), data)

	case resolution.DistinctForm:
		return p.typeToProto(resolution.SubstituteTypeRef(
			form.Base,
			resolution.TypeArgMap(form.TypeParams, typeRef.TypeArgs),
		), data)

	case resolution.UnionForm:
		return p.resolveUnionType(resolved, data)

	default:
		return "", errors.Newf(
			"unknown type form %T for type %q",
			resolved.Form,
			resolved.Name,
		)
	}
}

func primitiveToProto(
	form resolution.PrimitiveForm,
	data *templateData,
) (string, error) {
	mapping := primitiveMapper.Map(form.Name)
	if mapping.TargetType == "any" {
		return "", errors.Newf("primitive type %q has no protobuf mapping", form.Name)
	}
	for _, imp := range mapping.Imports {
		data.imports.add(imp.Path)
	}
	return mapping.TargetType, nil
}

func (p *Plugin) builtinGenericToProto(
	form resolution.BuiltinGenericForm,
	typeRef resolution.TypeRef,
	data *templateData,
) (string, error) {
	switch form.Name {
	case "Array":
		if len(typeRef.TypeArgs) > 0 {
			return p.typeToProto(typeRef.TypeArgs[0], data)
		}
		return "", errors.New("Array type has no type arguments")
	case "Map":
		return p.resolveMapType(typeRef, data)
	default:
		return "", errors.Newf("unknown builtin generic type %q", form.Name)
	}
}

// resolveUnionType resolves a discriminated union to its protobuf wrapper
// message name, adding the cross-package import when the union lives in a
// different proto package.
func (p *Plugin) resolveUnionType(
	resolved resolution.Type,
	data *templateData,
) (string, error) {
	pbName := getPBName(resolved)
	if pbName == "" {
		pbName = resolved.Name
	}
	targetOutputPath := output.GetPBPath(resolved)
	if targetOutputPath == data.OutputPath {
		return pbName, nil
	}
	if targetOutputPath == "" {
		return "", errors.Newf("union %q has no @pb output defined", resolved.Name)
	}
	importPath := targetOutputPath + "/" + resolved.Namespace + ".proto"
	data.imports.add(importPath)
	pkg := derivePackageName(targetOutputPath, resolved.Namespace)
	return fmt.Sprintf(".%s.%s", pkg, pbName), nil
}

// processUnion builds the protobuf wrapper message for a discriminated union:
// one message field per extends base, followed by a oneof whose members are
// the variant payload messages keyed by discriminator value. Protobuf is
// adjacently tagged (the oneof field number is the discriminator), so the
// variant messages are referenced directly rather than flattened, and bases
// nest as messages so translators can delegate to the bases' own translators.
func (p *Plugin) processUnion(
	entry resolution.Type,
	data *templateData,
) (messageData, error) {
	form := resolution.MustForm[resolution.UnionForm](entry)
	name := getPBName(entry)
	if name == "" {
		name = entry.Name
	}
	md := messageData{Name: name, Doc: doc.Get(entry.Domains)}
	var err error
	if md.Fields, err = p.unionBaseFields(entry, form, data); err != nil {
		return messageData{}, err
	}

	fieldNumber := len(md.Fields) + 1
	oneof := &oneofData{Name: "variant"}
	for _, v := range form.Variants {
		// The union's bases are one shared message field, not per-variant, so a
		// variant cannot drop a field from them.
		if payload, _, ok := resolution.Dealias(v.Type, data.table); ok {
			if pform, ok := payload.Form.(resolution.StructForm); ok &&
				len(pform.OmittedFields) > 0 {
				return messageData{}, errors.Newf(
					"union %q variant %q omits inherited field(s) %v, which "+
						"protobuf cannot express; drop @pb or the omission",
					entry.Name, v.Name, pform.OmittedFields,
				)
			}
		}
		protoType, err := p.typeToProto(v.Type, data)
		if err != nil {
			return messageData{}, errors.Wrapf(
				err,
				"union %q variant %q",
				entry.Name,
				v.Name,
			)
		}
		oneof.Variants = append(oneof.Variants, oneofVariantData{
			Name:   casing.FieldSnake(v.Name),
			Type:   protoType,
			Number: fieldNumber,
		})
		fieldNumber++
	}
	md.Oneof = oneof
	return md, nil
}

// unionBaseFields returns one message field for each struct base that the union entry
// extends, numbered from 1.
func (p *Plugin) unionBaseFields(
	entry resolution.Type,
	form resolution.UnionForm,
	data *templateData,
) ([]fieldData, error) {
	var fields []fieldData
	for _, baseRef := range form.Extends {
		target, _, ok := resolution.Dealias(baseRef, data.table)
		if !ok {
			continue
		}
		if _, isStruct := target.Form.(resolution.StructForm); !isStruct {
			continue
		}
		base, _ := baseRef.Resolve(data.table)
		protoType, err := p.typeToProto(baseRef, data)
		if err != nil {
			return nil, errors.Wrapf(err, "union %q base", entry.Name)
		}
		fields = append(fields, fieldData{
			Name:   casing.FieldSnake(base.Name),
			Type:   protoType,
			Number: len(fields) + 1,
		})
	}
	return fields, nil
}

func (p *Plugin) resolveStructType(
	resolved resolution.Type,
	data *templateData,
) (string, error) {
	form, ok := resolved.Form.(resolution.StructForm)
	if !ok {
		if aliasForm, isAlias := resolved.Form.(resolution.AliasForm); isAlias {
			return p.typeToProto(aliasForm.Target, data)
		}
		return "", errors.Newf(
			"expected struct form for type %q, got %T",
			resolved.Name,
			resolved.Form,
		)
	}
	_ = form

	pbName := getPBName(resolved)
	if pbName == "" {
		pbName = resolved.Name
	}

	targetOutputPath := output.GetPBPath(resolved)

	if targetOutputPath == data.OutputPath {
		return pbName, nil
	}

	if targetOutputPath == "" {
		return "", errors.Newf("struct %q has no @pb output defined", resolved.Name)
	}

	importPath := targetOutputPath + "/" + resolved.Namespace + ".proto"
	data.imports.add(importPath)

	pkg := derivePackageName(targetOutputPath, resolved.Namespace)
	return fmt.Sprintf(".%s.%s", pkg, pbName), nil
}

func (p *Plugin) resolveEnumType(resolved resolution.Type, data *templateData) string {
	if resolved.FilePath == data.filePath {
		return resolved.Name
	}

	targetOutputPath := enum.FindPBOutputPath(resolved, data.table)
	if targetOutputPath == "" {
		return "int32"
	}

	importPath := targetOutputPath + "/" + resolved.Namespace + ".proto"
	data.imports.add(importPath)

	pkg := derivePackageName(targetOutputPath, resolved.Namespace)
	return fmt.Sprintf(".%s.%s", pkg, resolved.Name)
}

// mapKeyToProto returns the protobuf type of a map key. Protobuf refuses an enum key,
// so a string enum key becomes a string.
func (p *Plugin) mapKeyToProto(
	keyRef resolution.TypeRef,
	data *templateData,
) (string, error) {
	if resolved, _, ok := resolution.Dealias(keyRef, data.table); ok {
		if form, isEnum := resolved.Form.(resolution.EnumForm); isEnum &&
			!form.IsIntEnum {
			return "string", nil
		}
	}
	return p.typeToProto(keyRef, data)
}

func (p *Plugin) resolveMapType(
	typeRef resolution.TypeRef,
	data *templateData,
) (string, error) {
	if len(typeRef.TypeArgs) < 2 {
		return "", errors.Newf(
			"Map type requires 2 type arguments, got %d",
			len(typeRef.TypeArgs),
		)
	}

	for _, arg := range typeRef.TypeArgs[:2] {
		arg = protoShape(arg)
		if arg.IsTypeParam() {
			continue
		}
		if kind, _ := resolution.CollectionKind(arg, data.table); kind == "Array" {
			return "", errors.New(
				"protobuf map keys and values cannot be lists; wrap the list in a struct",
			)
		}
	}
	keyType, err := p.mapKeyToProto(typeRef.TypeArgs[0], data)
	if err != nil {
		return "", errors.Wrap(err, "map key type")
	}

	valueType, err := p.typeToProto(typeRef.TypeArgs[1], data)
	if err != nil {
		return "", errors.Wrap(err, "map value type")
	}

	return fmt.Sprintf("map<%s, %s>", keyType, valueType), nil
}

func getPBName(typ resolution.Type) string {
	return domain.GetStringFromType(typ, "pb", "name")
}

func toScreamingSnake(s string) string {
	return strings.ToUpper(lo.SnakeCase(s))
}

type importManager struct {
	imports []string
}

func newImportManager() *importManager {
	return &importManager{}
}

func (m *importManager) add(path string) {
	if !lo.Contains(m.imports, path) {
		m.imports = append(m.imports, path)
	}
}

type templateData struct {
	wrapperMessages set.Set[string]
	instances       map[string]string
	imports         *importManager
	table           *resolution.Table
	Package         string
	GoPackage       string
	OutputPath      string
	Namespace       string
	filePath        string
	Messages        []messageData
	Enums           []enumData
}

func (d *templateData) Imports() []string {
	return d.imports.imports
}

type messageData struct {
	Name string
	Doc  string
	// Reserved lists the reserved field numbers, comma-separated.
	Reserved string
	Fields   []fieldData
	Oneof    *oneofData
	Skip     bool
}

type oneofData struct {
	Name     string
	Variants []oneofVariantData
}

type oneofVariantData struct {
	Name   string
	Type   string
	Number int
}

type fieldData struct {
	Name       string
	Doc        string
	Type       string
	Number     int
	IsOptional bool
	IsRepeated bool
}

type enumData struct {
	Name string
	Doc  string
	// Reserved lists the reserved member numbers, comma-separated.
	Reserved string
	Values   []enumValueData
}

type enumValueData struct {
	Name   string
	Number int
}

var templateFuncs = template.FuncMap{
	"formatDoc": doc.FormatProto,
}

var fileTemplate = template.Must(
	template.New("proto").
		Funcs(templateFuncs).
		Parse(`// Code generated by oracle. DO NOT EDIT.

syntax = "proto3";

package {{.Package}};
{{- if .Imports}}
{{range .Imports}}
import "{{.}}";
{{- end}}
{{- end}}

option go_package = "{{.GoPackage}}";
{{- range .Enums}}
{{- if .Doc}}

{{formatDoc .Name .Doc}}
{{- end}}
enum {{.Name}} {
{{- with .Reserved}}
  reserved {{.}};
{{- end}}
{{- range .Values}}
  {{.Name}} = {{.Number}};
{{- end}}
}
{{- end}}
{{- range .Messages}}
{{- if .Doc}}

{{formatDoc .Name .Doc}}
{{- end}}
message {{.Name}} {
{{- with .Reserved}}
  reserved {{.}};
{{- end}}
{{- range .Fields}}
{{- if .Doc}}
  {{formatDoc .Name .Doc 2}}
{{- end}}
  {{if .IsRepeated}}repeated {{else if .IsOptional}}optional {{end}}{{.Type}} {{.Name}} = {{.Number}};
{{- end}}
{{- with .Oneof}}
  oneof {{.Name}} {
{{- range .Variants}}
    {{.Type}} {{.Name}} = {{.Number}};
{{- end}}
  }
{{- end}}
}
{{- end}}
`),
)
