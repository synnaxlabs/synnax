// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package constants generates a C++ function that returns the list of each constant,
// next to the types of the schema.
package constants

import (
	"bytes"
	"cmp"
	"fmt"
	"slices"
	"text/template"

	"github.com/samber/lo"
	"github.com/synnaxlabs/oracle/domain/doc"
	"github.com/synnaxlabs/oracle/plugin"
	"github.com/synnaxlabs/oracle/plugin/cpp/internal/defaults"
	"github.com/synnaxlabs/oracle/plugin/cpp/internal/includes"
	"github.com/synnaxlabs/oracle/plugin/cpp/keywords"
	"github.com/synnaxlabs/oracle/plugin/cpp/naming"
	"github.com/synnaxlabs/oracle/plugin/cpp/primitives"
	"github.com/synnaxlabs/oracle/plugin/domain"
	"github.com/synnaxlabs/oracle/resolution"
)

// Options configures the cpp/constants plugin.
type Options struct {
	// FilenamePattern is the basename written next to the types of the schema.
	FilenamePattern string
}

// DefaultOptions returns the default plugin options.
func DefaultOptions() Options { return Options{FilenamePattern: "constants.gen.h"} }

// Plugin generates the C++ functions that return constants.
type Plugin struct {
	// Options sets the name of the generated file.
	Options Options
}

// New creates a new cpp/constants plugin with the given options.
func New(opts Options) *Plugin { return &Plugin{Options: opts} }

// Name returns the plugin identifier.
func (p *Plugin) Name() string { return "cpp/constants" }

// Domains returns the domains this plugin handles.
func (p *Plugin) Domains() []string { return []string{"cpp"} }

// Requires returns plugin dependencies.
func (p *Plugin) Requires() []string { return []string{"cpp/types"} }

// Generate emits one header for each C++ output path that holds a constant.
func (p *Plugin) Generate(req *plugin.Request) (*plugin.Response, error) {
	resp := &plugin.Response{}
	byPath := lo.GroupBy(
		req.Resolutions.Constants,
		func(k resolution.Constant) string { return k.OutputPath("cpp") },
	)
	delete(byPath, "")
	for path, constants := range byPath {
		f := file{path: path, table: req.Resolutions, includes: includes.NewManager()}
		data := templateData{
			Namespace: naming.Namespace(path),
			Constants: lo.Map(
				constants,
				func(k resolution.Constant, _ int) constantData { return f.constant(k) },
			),
			Manager: f.includes,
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

// file is the header under generation.
type file struct {
	// path is the output path of the header.
	path string
	// table resolves type references.
	table *resolution.Table
	// includes holds the headers that the file needs.
	includes *includes.Manager
}

func (f file) constant(k resolution.Constant) constantData {
	elem := lo.Must1(resolution.ArrayElement(k.Type, f.table))
	name := keywords.Escape(lo.SnakeCase(k.Name))
	renderer := defaults.Renderer{
		Table:    f.table,
		TypeName: f.typeName,
		FilePath: k.FilePath,
	}
	return constantData{
		Name: name,
		Doc: doc.FormatCpp(
			name,
			cmp.Or(doc.Get(k.Domains), "is a constant of the schema."),
		),
		Type: f.typeName(k.Type),
		Elements: lo.Map(
			k.Value.Elements,
			func(el resolution.ExpressionValue, _ int) string {
				return renderer.Literal(elem, el)
			},
		),
	}
}

// typeName returns the C++ name of the type of ref, which types.gen.h of the same path
// declares or which is built in.
func (f file) typeName(ref resolution.TypeRef) string {
	if elem, ok := resolution.ArrayElement(ref, f.table); ok {
		f.includes.AddSystem("vector")
		return "std::vector<" + f.typeName(elem) + ">"
	}
	if resolution.IsPrimitive(ref.Name) {
		mapping := primitives.Mapper().Map(ref.Name)
		for _, imp := range mapping.Imports {
			if imp.Category == "system" {
				f.includes.AddSystem(imp.Path)
			} else {
				f.includes.AddInternal(imp.Path)
			}
		}
		return mapping.TargetType
	}
	typ, ok := ref.Resolve(f.table)
	if !ok {
		panic(fmt.Sprintf("unresolved type %s", ref.Name))
	}
	f.includes.AddInternal(f.path + "/types.gen.h")
	if form, ok := typ.Form.(resolution.EnumForm); ok && !form.IsIntEnum {
		f.includes.AddSystem("string")
		return "std::string"
	}
	return domain.GetName(typ, "cpp")
}

type templateData struct {
	// Namespace is the C++ namespace of the generated file.
	Namespace string
	// Constants are the constants of the file, in the order of the schemas.
	Constants []constantData
	// Manager holds the headers that the file includes.
	*includes.Manager
}

type constantData struct {
	// Name is the name of the C++ function.
	Name string
	// Doc is the doc comment of the function.
	Doc string
	// Type is the C++ type of the list.
	Type string
	// Elements are the C++ expressions of the elements.
	Elements []string
}

var fileTemplate = template.Must(
	template.New("cpp-constants").Parse(`// Code generated by oracle. DO NOT EDIT.

#pragma once
{{range .SystemIncludes}}
#include <{{.}}>
{{- end}}
{{if .InternalIncludes}}
{{- range .InternalIncludes}}
#include "{{.}}"
{{- end}}
{{end}}
namespace {{.Namespace}} {
{{- range .Constants}}
{{.Doc}}
inline const {{.Type}} &{{.Name}}() {
    static const {{.Type}} VALUES = {
{{- range .Elements}}
        {{.}},
{{- end}}
    };
    return VALUES;
}
{{- end}}
}
`),
)
