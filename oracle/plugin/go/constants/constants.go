// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package constants generates the constants that a schema declares as Go functions,
// next to the types of the schema.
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
	"github.com/synnaxlabs/oracle/domain/validation"
	"github.com/synnaxlabs/oracle/plugin"
	"github.com/synnaxlabs/oracle/plugin/go/internal/naming"
	"github.com/synnaxlabs/oracle/plugin/go/internal/typemap"
	"github.com/synnaxlabs/oracle/resolution"
)

// Options configures the go/constants plugin.
type Options struct {
	// FilenamePattern is the basename written next to the types of the schema.
	FilenamePattern string
}

// DefaultOptions returns the default plugin options.
func DefaultOptions() Options { return Options{FilenamePattern: "constants.gen.go"} }

// Plugin generates the Go functions that return constants.
type Plugin struct {
	// Options sets the name of the generated file.
	Options Options
}

// New creates a new go/constants plugin with the given options.
func New(opts Options) *Plugin { return &Plugin{Options: opts} }

// Name returns the plugin identifier.
func (p *Plugin) Name() string { return "go/constants" }

// Domains returns the domains this plugin handles.
func (p *Plugin) Domains() []string { return []string{"go"} }

// Requires returns plugin dependencies.
func (p *Plugin) Requires() []string { return []string{"go/types"} }

// Generate emits one file for each Go package that holds a constant.
func (p *Plugin) Generate(req *plugin.Request) (*plugin.Response, error) {
	resp := &plugin.Response{}
	byPath := lo.GroupBy(
		req.Resolutions.Constants,
		func(k resolution.Constant) string { return k.OutputPath("go") },
	)
	delete(byPath, "")
	for path, constants := range byPath {
		data := templateData{
			Package: naming.DerivePackageName(path),
			Constants: lo.Map(
				constants,
				func(k resolution.Constant, _ int) constantData {
					return newConstantData(k, req.Resolutions)
				},
			),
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

func newConstantData(k resolution.Constant, table *resolution.Table) constantData {
	name := naming.ToPascalCase(k.Name)
	elem := lo.Must1(resolution.ArrayElement(k.Type, table))
	text := cmp.Or(doc.Get(k.Domains), "is a constant of the schema.")
	return constantData{
		Name: name,
		Doc:  doc.FormatGo(name, text+"\n\nEach call returns a new list."),
		Type: goType(k.Type, table),
		Elements: lo.Map(
			k.Value.Elements,
			func(el resolution.ExpressionValue, _ int) string {
				return element(elem, el, table)
			},
		),
	}
}

// goType returns the Go name of the type of ref, which the package under generation
// declares or which is built in.
func goType(ref resolution.TypeRef, table *resolution.Table) string {
	if elem, ok := resolution.ArrayElement(ref, table); ok {
		var size string
		if n, fixed := resolution.ArraySize(ref, table); fixed {
			size = strconv.FormatInt(n, 10)
		}
		return "[" + size + "]" + goType(elem, table)
	}
	typ, _, ok := resolution.Dealias(ref, table)
	if !ok {
		panic("unresolved type " + ref.Name)
	}
	if primitive, ok := typ.Form.(resolution.PrimitiveForm); ok {
		return lo.Must1(typemap.PrimitiveGoType(primitive.Name))
	}
	return naming.GetGoName(typ)
}

// element renders v as an element of a Go list, where a struct or a list needs no type.
func element(
	ref resolution.TypeRef,
	v resolution.ExpressionValue,
	table *resolution.Table,
) string {
	expr := literal(ref, v, table)
	if body, ok := strings.CutPrefix(expr, goType(ref, table)+"{"); ok {
		return "{" + body
	}
	return expr
}

// literal renders v as a Go expression of the type of ref.
func literal(
	ref resolution.TypeRef,
	v resolution.ExpressionValue,
	table *resolution.Table,
) string {
	switch v.Kind {
	case resolution.ValueKindString:
		return strconv.Quote(v.StringValue)
	case resolution.ValueKindInt:
		return strconv.FormatInt(v.IntValue, 10)
	case resolution.ValueKindFloat:
		return strconv.FormatFloat(v.FloatValue, 'g', -1, 64)
	case resolution.ValueKindBool:
		return strconv.FormatBool(v.BoolValue)
	case resolution.ValueKindIdent:
		member := lo.Must1(validation.ResolveEnumVariant(v.IdentValue, ref, table))
		return naming.GetGoName(member.Type) + naming.GetEnumValueName(member.Variant)
	case resolution.ValueKindArray:
		elem := lo.Must1(resolution.ArrayElement(ref, table))
		parts := lo.Map(v.Elements, func(el resolution.ExpressionValue, _ int) string {
			return element(elem, el, table)
		})
		return goType(ref, table) + "{" + strings.Join(parts, ", ") + "}"
	case resolution.ValueKindStruct:
		return structLiteral(ref, v, table)
	default:
		panic(fmt.Sprintf("unknown value kind %d", v.Kind))
	}
}

// structLiteral renders v as a Go struct literal without its zero fields.
func structLiteral(
	ref resolution.TypeRef,
	v resolution.ExpressionValue,
	table *resolution.Table,
) string {
	typ, _ := lo.Must2(resolution.Dealias(ref, table))
	fields := lo.KeyBy(
		resolution.UnifiedFields(typ, table),
		func(f resolution.Field) string { return f.Name },
	)
	parts := lo.FilterMap(
		v.Fields,
		func(fv resolution.StructFieldValue, _ int) (string, bool) {
			field := fields[fv.Name]
			return naming.GetFieldName(field) + ": " +
				literal(field.Type, fv.Value, table), !zero(fv.Value)
		},
	)
	return naming.GetGoName(typ) + "{" + strings.Join(parts, ", ") + "}"
}

// zero reports whether v is the zero value of its Go type.
func zero(v resolution.ExpressionValue) bool {
	switch v.Kind {
	case resolution.ValueKindString:
		return v.StringValue == ""
	case resolution.ValueKindInt:
		return v.IntValue == 0
	case resolution.ValueKindFloat:
		return v.FloatValue == 0
	case resolution.ValueKindBool:
		return !v.BoolValue
	case resolution.ValueKindArray:
		return len(v.Elements) == 0
	case resolution.ValueKindIdent, resolution.ValueKindStruct:
		return false
	default:
		panic(fmt.Sprintf("unknown value kind %d", v.Kind))
	}
}

type templateData struct {
	// Package is the Go package of the generated file.
	Package string
	// Constants are the constants of the file, in the order of the schemas.
	Constants []constantData
}

type constantData struct {
	// Name is the name of the Go function.
	Name string
	// Doc is the doc comment of the function.
	Doc string
	// Type is the Go type of the list.
	Type string
	// Elements are the Go expressions of the elements.
	Elements []string
}

var fileTemplate = template.Must(
	template.New("go-constants").Parse(`// Code generated by oracle. DO NOT EDIT.

package {{.Package}}
{{range .Constants}}
{{.Doc}}
func {{.Name}}() {{.Type}} {
	return {{.Type}}{
	{{- range .Elements}}
		{{.}},
	{{- end}}
	{{- if .Elements}}
	{{end}}}
}
{{end}}`),
)
