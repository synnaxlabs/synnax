// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package actions generates a discriminated-union action codec for any oracle struct
// that declares one or more actions. Each action becomes a payload type with JSON tags,
// an Action envelope dispatches by Type, and a variadic Reduce applies one or more
// actions sequentially to the target struct value. Per-action behavior (the Handle
// method on each payload type) is hand-written in a sibling file and is not generated
// by this plugin.
package actions

import (
	"bytes"
	"strings"
	"text/template"

	"github.com/synnaxlabs/oracle/domain/doc"
	"github.com/synnaxlabs/oracle/internal/casing"
	"github.com/synnaxlabs/oracle/plugin"
	"github.com/synnaxlabs/oracle/plugin/go/internal/imports"
	"github.com/synnaxlabs/oracle/plugin/go/internal/naming"
	goprimitives "github.com/synnaxlabs/oracle/plugin/go/primitives"
	gotypes "github.com/synnaxlabs/oracle/plugin/go/types"
	"github.com/synnaxlabs/oracle/plugin/output"
	"github.com/synnaxlabs/oracle/plugin/resolver"
	"github.com/synnaxlabs/oracle/resolution"
)

// Options configures the actions plugin output.
type Options struct {
	// FileNamePattern is the basename written for each output package.
	FileNamePattern string
}

// DefaultOptions returns the production defaults: actions.gen.go.
func DefaultOptions() Options {
	return Options{FileNamePattern: "actions.gen.go"}
}

// Plugin emits the generated action codec.
type Plugin struct{ Options Options }

// New constructs a Plugin with the given options.
func New(opts Options) *Plugin { return &Plugin{Options: opts} }

func (p *Plugin) Name() string       { return "go/actions" }
func (p *Plugin) Domains() []string  { return []string{"go"} }
func (p *Plugin) Requires() []string { return []string{"go/types"} }

// Generate emits one actions.gen.go per output package containing a struct or union
// that declares actions. Types without actions are skipped.
func (p *Plugin) Generate(req *plugin.Request) (*plugin.Response, error) {
	resp := &plugin.Response{}
	types := append(req.Resolutions.StructTypes(), req.Resolutions.UnionTypes()...)
	for _, typ := range types {
		actions := typ.Actions()
		if len(actions) == 0 {
			continue
		}
		outputPath := output.GetPath(typ, "go")
		if outputPath == "" {
			continue
		}
		content, err := p.generateFile(typ, actions, outputPath, req)
		if err != nil {
			return nil, err
		}
		resp.Files = append(resp.Files, plugin.File{
			Path:    outputPath + "/" + p.Options.FileNamePattern,
			Content: content,
		})
	}
	return resp, nil
}

func (p *Plugin) generateFile(
	typ resolution.Type,
	actions []resolution.Action,
	outputPath string,
	req *plugin.Request,
) ([]byte, error) {
	pkg := naming.DerivePackageName(outputPath)
	mgr := imports.NewManager()
	ctx := &resolver.Context{
		Table:                         req.Resolutions,
		OutputPath:                    outputPath,
		Namespace:                     typ.Namespace,
		RepoRoot:                      req.RepoRoot,
		DomainName:                    "go",
		SubstituteDefaultedTypeParams: true,
	}
	r := &resolver.Resolver{
		Formatter: gotypes.GoFormatter(),
		ImportResolver: &gotypes.GoImportResolver{
			RepoRoot:       req.RepoRoot,
			CurrentPackage: pkg,
		},
		ImportAdder:     mgr,
		PrimitiveMapper: goprimitives.Mapper(),
	}

	data := templateData{
		Package:    pkg,
		TargetName: naming.GetGoName(typ),
		TargetType: targetType(typ),
		Manager:    mgr,
	}

	for _, action := range actions {
		ad := actionData{
			Name:     naming.ToPascalCase(action.Name),
			TypeName: casing.TypeSnake(action.Name),
			Doc:      doc.Get(action.Domains),
		}
		if action.IsAlias() {
			ad.Target = r.ResolveTypeRef(action.Alias, ctx)
		}
		for _, field := range action.Fields {
			ad.Fields = append(ad.Fields, processField(field, r, ctx))
		}
		data.Actions = append(data.Actions, ad)
	}

	if len(data.Actions) > 0 {
		mgr.AddExternal("github.com/synnaxlabs/x/union")
	}

	var buf bytes.Buffer
	if err := fileTemplate.Execute(&buf, &data); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// targetType returns the Go type that Reduce takes. Go keeps only the type parameters
// that have no default, and Reduce instantiates each one with any.
func targetType(typ resolution.Type) string {
	name := naming.GetGoName(typ)
	params := resolution.NonDefaultedTypeParams(resolution.TypeParams(typ.Form))
	if len(params) == 0 {
		return name
	}
	return name + "[" + strings.Repeat("any, ", len(params)-1) + "any]"
}

// processField mirrors gotypes' optionality handling: optional values get a
// pointer prefix only when the underlying type is not already a slice, map, or
// msgpack.EncodedJSON (which carry their own nil semantics).
func processField(
	field resolution.Field,
	r *resolver.Resolver,
	ctx *resolver.Context,
) fieldData {
	goType := r.ResolveTypeRef(field.Type, ctx)
	if field.Optional &&
		!strings.HasPrefix(goType, "[]") &&
		!strings.HasPrefix(goType, "map[") &&
		!strings.HasPrefix(goType, "msgpack.EncodedJSON") {
		goType = "*" + goType
	}
	return fieldData{
		GoName:     naming.GetFieldName(field),
		GoType:     goType,
		JSONName:   casing.FieldSnake(field.Name),
		IsOptional: field.Optional,
	}
}

type templateData struct {
	Package    string
	TargetName string
	TargetType string
	Actions    []actionData
	*imports.Manager
}

type actionData struct {
	Name     string
	TypeName string
	Doc      string
	// Target is the Go type of the struct that an action alias uses as its payload. The
	// payload is a defined type over it, not a Go alias, so the package can declare its
	// Handle method.
	Target string
	Fields []fieldData
}

type fieldData struct {
	GoName     string
	GoType     string
	JSONName   string
	IsOptional bool
}

// JSONTagSuffix returns the JSON tag suffix for the field. An optional field uses
// `,omitzero` so its Go zero is omitted and any allocated value serializes.
func (f fieldData) JSONTagSuffix() string {
	if f.IsOptional {
		return ",omitzero"
	}
	return ""
}

// constDocIndent is the display width of the single tab indenting a constant's doc
// comment in a const block.
const constDocIndent = 4

var templateFuncs = template.FuncMap{
	"formatDoc": doc.FormatGo,
	"formatFieldDoc": func(name, docStr string) string {
		return doc.FormatGo(name, docStr, constDocIndent)
	},
	"typeDoc": func(name string) string {
		return "is the Type of an Action that carries " + name + "Payload."
	},
}

var fileTemplate = template.Must(
	template.New("go-actions").
		Funcs(templateFuncs).
		Parse(`// Code generated by oracle. DO NOT EDIT.

package {{.Package}}
{{- if .HasImports}}

import (
{{- range .StdImports}}
	"{{.}}"
{{- end}}
{{- if and .StdImports .NonStdImports}}
{{end}}
{{- range .NonStdImports}}
{{- if .NeedsAlias}}
	{{.Alias}} "{{.Path}}"
{{- else}}
	"{{.Path}}"
{{- end}}
{{- end}}
)
{{- end}}

{{- if eq (len .Actions) 1}}
{{- with index .Actions 0}}
{{formatDoc (printf "ActionType%s" .Name) (typeDoc .Name)}}
const ActionType{{.Name}} = "{{.TypeName}}"
{{- end}}
{{- else}}
const (
{{- range .Actions}}
	{{formatFieldDoc (printf "ActionType%s" .Name) (typeDoc .Name)}}
	ActionType{{.Name}} = "{{.TypeName}}"
{{- end}}
)
{{- end}}
{{range .Actions}}
{{- if .Doc}}
{{formatDoc (printf "%sPayload" .Name) .Doc}}
{{end -}}
{{if .Target -}}
type {{.Name}}Payload {{.Target}}
{{- else -}}
type {{.Name}}Payload struct {
{{- range .Fields}}
	{{.GoName}} {{.GoType}} ` + "`" + `json:"{{.JSONName}}{{.JSONTagSuffix}}"` + "`" + `
{{- end}}
}
{{- end}}
{{end}}
// Action is a discriminated union for all {{.TargetName}} mutations. Type names
// the variant; the matching pointer field carries the payload and others are nil.
type Action struct {
	Type string ` + "`" + `json:"type"` + "`" + `
{{- range .Actions}}
	{{.Name}} *{{.Name}}Payload ` + "`" + `json:"{{.TypeName}},omitzero"` + "`" + `
{{- end}}
}

// Reduce applies the given actions sequentially to state by dispatching on each
// action's Type to the matching payload's Handle method. It returns the first error
// with a zero {{.TargetType}}: an unknown action type, a known type with a nil payload
// pointer, or an error from a Handle method.
func Reduce(state {{.TargetType}}, actions ...Action) ({{.TargetType}}, error) {
	var err error
	for _, a := range actions {
		switch a.Type {
{{- range .Actions}}
		case ActionType{{.Name}}:
			if a.{{.Name}} == nil {
				return {{$.TargetType}}{}, union.MissingPayload(a.Type)
			}
			state, err = a.{{.Name}}.Handle(state)
{{- end}}
		default:
			return {{.TargetType}}{}, union.UnknownVariant(a.Type)
		}
		if err != nil {
			return {{.TargetType}}{}, err
		}
	}
	return state, nil
}
{{range .Actions}}
// New{{.Name}}Action wraps a {{.Name}}Payload in an Action envelope.
func New{{.Name}}Action(p {{.Name}}Payload) Action {
	return Action{Type: ActionType{{.Name}}, {{.Name}}: &p}
}
{{end -}}
`),
)
