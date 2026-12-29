// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package constants generates the constants that a schema declares as TypeScript
// arrays, next to the types of the schema.
package constants

import (
	"bytes"
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"text/template"

	"github.com/samber/lo"
	"github.com/synnaxlabs/oracle/domain/doc"
	"github.com/synnaxlabs/oracle/domain/omit"
	"github.com/synnaxlabs/oracle/domain/validation"
	"github.com/synnaxlabs/oracle/internal/casing"
	"github.com/synnaxlabs/oracle/plugin"
	"github.com/synnaxlabs/oracle/plugin/domain"
	"github.com/synnaxlabs/oracle/plugin/internal/literal"
	"github.com/synnaxlabs/oracle/plugin/ts/internal/imports"
	"github.com/synnaxlabs/oracle/plugin/ts/internal/paths"
	"github.com/synnaxlabs/oracle/plugin/ts/types"
	"github.com/synnaxlabs/oracle/resolution"
)

// Options configures the ts/constants plugin.
type Options struct {
	// FilenamePattern is the basename written next to the types of the schema.
	FilenamePattern string
}

// DefaultOptions returns the default plugin options.
func DefaultOptions() Options { return Options{FilenamePattern: "constants.gen.ts"} }

// Plugin generates the TypeScript arrays that hold constants.
type Plugin struct {
	// Options sets the name of the generated file.
	Options Options
}

// New creates a new ts/constants plugin with the given options.
func New(opts Options) *Plugin { return &Plugin{Options: opts} }

// Name returns the plugin identifier.
func (p *Plugin) Name() string { return "ts/constants" }

// Domains returns the domains this plugin handles.
func (p *Plugin) Domains() []string { return []string{"ts"} }

// Requires returns plugin dependencies.
func (p *Plugin) Requires() []string { return []string{"ts/types"} }

// Generate emits one file for each TypeScript module that holds a constant.
func (p *Plugin) Generate(req *plugin.Request) (*plugin.Response, error) {
	resp := &plugin.Response{}
	byPath := lo.GroupBy(
		req.Resolutions.Constants,
		func(k resolution.Constant) string { return k.OutputPath("ts") },
	)
	delete(byPath, "")
	for path, constants := range byPath {
		w := writer{
			Manager: imports.NewManager(),
			table:   req.Resolutions,
			types:   paths.CalculateImport(path, path) + "/types.gen",
		}
		data := templateData{Manager: w.Manager}
		for _, k := range constants {
			data.Constants = append(data.Constants, w.constant(k))
		}
		var buf bytes.Buffer
		if err := fileTemplate.Execute(&buf, data); err != nil {
			return nil, err
		}
		resp.Files = append(resp.Files, plugin.File{
			Path:    path + "/" + p.Options.FilenamePattern,
			Content: buf.Bytes(),
		})
	}
	slices.SortFunc(resp.Files, func(a, b plugin.File) int {
		return cmp.Compare(a.Path, b.Path)
	})
	return resp, nil
}

// writer renders the constants of one module.
type writer struct {
	*imports.Manager
	table *resolution.Table
	// types is the module that declares the types of the schema.
	types string
}

func (w writer) constant(k resolution.Constant) constantData {
	name := strings.ToUpper(casing.TypeSnake(k.Name))
	elem := lo.Must1(resolution.ArrayElement(k.Type, w.table))
	return constantData{
		Name: name,
		Doc:  doc.FormatTS(name, doc.Get(k.Domains)),
		Type: w.typeName(elem),
		Elements: lo.Map(
			k.Value.Elements,
			func(el resolution.ExpressionValue, _ int) string {
				return w.literal(elem, el)
			},
		),
	}
}

// typeName returns the TypeScript name of the type of ref, and imports it when the
// schema declares it.
func (w writer) typeName(ref resolution.TypeRef) string {
	if elem, ok := resolution.ArrayElement(ref, w.table); ok {
		return w.typeName(elem) + "[]"
	}
	typ, _, ok := resolution.Dealias(ref, w.table)
	if !ok {
		panic("unresolved type " + ref.Name)
	}
	primitive, ok := typ.Form.(resolution.PrimitiveForm)
	if !ok {
		name := domain.GetName(typ, "ts")
		w.AddImport(w.types, name)
		return name
	}
	switch primitive.Name {
	case "string":
		return "string"
	case "bool":
		return "boolean"
	default:
		return "number"
	}
}

// literal renders v as a TypeScript expression of the type of ref.
func (w writer) literal(ref resolution.TypeRef, v resolution.ExpressionValue) string {
	switch v.Kind {
	case resolution.ValueKindString:
		return literal.TSString(v.StringValue)
	case resolution.ValueKindInt:
		return strconv.FormatInt(v.IntValue, 10)
	case resolution.ValueKindFloat:
		return strconv.FormatFloat(v.FloatValue, 'g', -1, 64)
	case resolution.ValueKindBool:
		return strconv.FormatBool(v.BoolValue)
	case resolution.ValueKindIdent:
		member := lo.Must1(validation.ResolveEnumVariant(v.IdentValue, ref, w.table))
		return literal.TSString(member.Variant.StringValue())
	case resolution.ValueKindArray:
		elem := lo.Must1(resolution.ArrayElement(ref, w.table))
		parts := lo.Map(v.Elements, func(el resolution.ExpressionValue, _ int) string {
			return w.literal(elem, el)
		})
		return "[" + strings.Join(parts, ", ") + "]"
	case resolution.ValueKindStruct:
		return w.structLiteral(ref, v)
	default:
		panic(fmt.Sprintf("unknown value kind %d", v.Kind))
	}
}

func (w writer) structLiteral(
	ref resolution.TypeRef,
	v resolution.ExpressionValue,
) string {
	typ, _ := lo.Must2(resolution.Dealias(ref, w.table))
	fields := lo.KeyBy(
		resolution.UnifiedFields(typ, w.table),
		func(f resolution.Field) string { return f.Name },
	)
	parts := lo.FilterMap(
		v.Fields,
		func(fv resolution.StructFieldValue, _ int) (string, bool) {
			field := fields[fv.Name]
			return types.FieldName(fv.Name) + ": " + w.literal(field.Type, fv.Value),
				!omit.IsField(field, "ts")
		},
	)
	return "{ " + strings.Join(parts, ", ") + " }"
}

type templateData struct {
	*imports.Manager
	// Constants are the constants of the file, in the order of the schemas.
	Constants []constantData
}

type constantData struct {
	// Name is the name of the exported array.
	Name string
	// Doc is the doc comment of the array, or "".
	Doc string
	// Type is the TypeScript type of an element.
	Type string
	// Elements are the TypeScript expressions of the elements.
	Elements []string
}

var fileTemplate = template.Must(
	template.New("ts-constants").Parse(`// Code generated by Oracle. DO NOT EDIT.
{{- range .InternalNamedImports }}
import { {{ range $i, $name := .Names }}{{ if $i }}, {{ end }}{{ $name }}{{ end }} } from "{{ .Path }}";
{{- end }}
{{range .Constants}}
{{- if .Doc}}
{{.Doc}}
{{- end}}
export const {{.Name}}: readonly {{.Type}}[] = [
{{- range .Elements}}
  {{.}},
{{- end}}
{{- if .Elements}}
{{end}}];
{{end}}`),
)
