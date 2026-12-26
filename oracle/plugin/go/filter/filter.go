// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package filter generates the Go interpreter of a filter definition. MatchWhere turns
// a Where into the service's Filter, and ApplyRetrieve, generated wherever the request
// is, narrows a Retrieve to the records a request selects. The request also rejects
// unknown JSON members.
package filter

import (
	"bytes"
	"slices"
	"strings"
	"text/template"

	"github.com/samber/lo"
	"github.com/synnaxlabs/oracle/paths"
	"github.com/synnaxlabs/oracle/plugin"
	plugindomain "github.com/synnaxlabs/oracle/plugin/domain"
	"github.com/synnaxlabs/oracle/plugin/go/internal/imports"
	"github.com/synnaxlabs/oracle/plugin/go/internal/matcher"
	"github.com/synnaxlabs/oracle/plugin/go/internal/naming"
	"github.com/synnaxlabs/oracle/plugin/go/internal/typemap"
	"github.com/synnaxlabs/oracle/plugin/gomod"
	"github.com/synnaxlabs/oracle/plugin/internal/arrays"
	"github.com/synnaxlabs/oracle/plugin/output"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// Options configures the go/filter plugin.
type Options struct {
	// FilenamePattern is the basename written next to each filter.
	FilenamePattern string
	// RequestFilenamePattern is the basename written next to each derived request.
	RequestFilenamePattern string
}

// DefaultOptions returns the default plugin options.
func DefaultOptions() Options {
	return Options{
		FilenamePattern:        "where.gen.go",
		RequestFilenamePattern: "request.gen.go",
	}
}

// Plugin generates the Go interpreter of each filter definition.
type Plugin struct {
	// Options sets the names of the generated files.
	Options Options
}

// New creates a new go/filter plugin with the given options.
func New(opts Options) *Plugin { return &Plugin{Options: opts} }

// Name returns the plugin identifier.
func (p *Plugin) Name() string { return "go/filter" }

// Domains returns the domains this plugin handles.
func (p *Plugin) Domains() []string { return []string{"go"} }

// Requires returns plugin dependencies.
func (p *Plugin) Requires() []string { return []string{"go/types", "go/query"} }

// Generate emits a where.gen.go next to each filter definition with a Go output, and a
// request.gen.go next to its derived request. A filter in a version file gets neither,
// since the service reads only the live one.
func (p *Plugin) Generate(req *plugin.Request) (*plugin.Response, error) {
	resp := &plugin.Response{}
	for _, typ := range req.Resolutions.StructTypes() {
		if typ.Filter == nil || output.IsOmitted(typ, "go") {
			continue
		}
		if _, _, ok := paths.VersionFile(typ.FilePath); ok {
			continue
		}
		outputPath := output.GetPath(typ, "go")
		if outputPath == "" {
			continue
		}
		content, err := generateFile(typ, outputPath, req)
		if err != nil {
			return nil, err
		}
		resp.Files = append(resp.Files, plugin.File{
			Path:    outputPath + "/" + p.Options.FilenamePattern,
			Content: content,
		})
		request, ok := req.Resolutions.Get(typ.Filter.Request)
		if !ok {
			return nil, errors.Newf(
				"filter %s: has no derived retrieve request", typ.QualifiedName,
			)
		}
		requestPath := output.GetPath(request, "go")
		content, err = generateRequestFile(typ, request, outputPath, requestPath, req)
		if err != nil {
			return nil, err
		}
		resp.Files = append(resp.Files, plugin.File{
			Path:    requestPath + "/" + p.Options.RequestFilenamePattern,
			Content: content,
		})
	}
	return resp, nil
}

// comparisons maps each ordering member to its Go operator.
var comparisons = map[string]string{"gt": ">", "gte": ">=", "lt": "<", "lte": "<="}

type templateData struct {
	*imports.Manager
	// Package is the Go package of the generated file.
	Package string
	// Target is the Go type of a target record, such as Status[Details].
	Target string
	// TypeParams declares the target's type parameters, such as [Details any].
	TypeParams string
	// TypeArgs passes the target's type parameters, such as [Details].
	TypeArgs string
	// Lines are the lines of the filter definition.
	Lines []lineData
}

type lineData struct {
	// Path is the line's name in a validate.PathError.
	Path string
	// GoName is the Where field that holds the line.
	GoName string
	// Func is the matcher of a bare line, or the function a typed line calls.
	Func string
	// Typed is true when the line calls a matcher that takes its value.
	Typed bool
	// Members are the members of a bare line's operator.
	Members []string
	// Operators are the Go names of the optional members, the ones that select values.
	Operators []string
	// Scalar is true when Func takes one value, so an `in` ORs one call per value.
	Scalar bool
	// Value reads the target field from an entry e, for members no matcher covers.
	Value string
	// Guard is the condition, joined by &&, that e holds the target field before Value
	// reads it. It is empty when every entry holds the field.
	Guard string
	// Pointer is true when a typed line's value is a pointer.
	Pointer bool
	// Variadic is true when a typed line's value is a slice passed as variadic values.
	Variadic bool
	// Enum is true when a line selects string enum values, which it validates.
	Enum bool
	// Text is true when a bare line's operator is filter.String.
	Text bool
}

// Has reports whether the line's operator has the member.
func (l lineData) Has(member string) bool { return lo.Contains(l.Members, member) }

// checksEnum reports whether the line checks that a value is a member of its enum. An
// any operator matches each value as written, so it checks none.
func (l lineData) checksEnum() bool {
	return l.Enum && (l.Typed || (!l.Text && (l.Has("eq") || l.Has("in"))))
}

// NoOperator returns the condition that the line sets no operator, wrapped to the line
// width of the generated file.
func (l lineData) NoOperator() string {
	const width, tab = 88, 4
	var b strings.Builder
	col := 2*tab + len("if ")
	for i, op := range l.Operators {
		term := "l." + op + " == nil"
		end := " &&"
		if i == len(l.Operators)-1 {
			end = " {"
		}
		if i > 0 && col+len(" && ")+len(term)+len(end) > width {
			b.WriteString(" &&\n\t\t\t")
			col = 3 * tab
		} else if i > 0 {
			b.WriteString(" && ")
			col += len(" && ")
		}
		b.WriteString(term)
		col += len(term)
	}
	return b.String()
}

type comparisonData struct {
	// Member is the Go field of the ordering member, such as Gt.
	Member string
	// Op is the Go operator of the member, such as >.
	Op string
}

// Comparisons returns the ordering members the line compares with a closure.
func (l lineData) Comparisons() []comparisonData {
	var out []comparisonData
	for _, m := range []string{"gt", "gte", "lt", "lte"} {
		if l.Has(m) {
			out = append(out, comparisonData{
				Member: naming.ToPascalCase(m),
				Op:     comparisons[m],
			})
		}
	}
	return out
}

func generateFile(
	where resolution.Type,
	outputPath string,
	req *plugin.Request,
) ([]byte, error) {
	table := req.Resolutions
	target, err := resolveTarget(where, outputPath, table)
	if err != nil {
		return nil, err
	}
	matchers, err := matcher.List(target, table)
	if err != nil {
		return nil, err
	}
	byField := lo.KeyBy(
		matchers,
		func(m matcher.Matcher) string { return m.Field.Name },
	)
	funcs := set.New(lo.Map(matchers, func(m matcher.Matcher, _ int) string {
		return m.Func
	})...).Add("MatchKeys", "MatchWhere")
	for _, m := range matchers {
		if m.Optional {
			funcs.Add(m.HasFunc())
		}
	}
	if hasSearch(target, table) {
		funcs.Add("MatchSearch")
	}

	data := templateData{
		Manager: imports.NewManager(),
		Package: naming.DerivePackageName(outputPath),
	}
	if err := setTarget(&data, where, target); err != nil {
		return nil, err
	}
	form := resolution.MustForm[resolution.StructForm](where)
	for _, line := range where.Filter.Lines {
		field := lo.Must(form.Field(line.Name))
		var ld lineData
		switch {
		case !line.HasType():
			ld, err = bareLine(where, line, field, byField, table)
		case resolution.IsOperator(line.Type):
			ld, err = operatorLine(where, line, field, funcs, table)
		default:
			ld, err = typedLine(where, line, field, funcs, table)
		}
		if err != nil {
			return nil, err
		}
		data.Lines = append(data.Lines, ld)
	}

	addImports(data, req.RepoRoot)
	var buf bytes.Buffer
	if err := fileTemplate.Execute(&buf, data); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// failf returns an error about the filter where.
func failf(where resolution.Type, format string, args ...any) error {
	return errors.Newf(
		"filter %s: "+format,
		append([]any{where.QualifiedName}, args...)...,
	)
}

// resolveTarget returns the record type that where filters. The target must have a
// Retrieve and generate into outputPath.
func resolveTarget(
	where resolution.Type,
	outputPath string,
	table *resolution.Table,
) (resolution.Type, error) {
	target, _, ok := resolution.Dealias(where.Filter.Target, table)
	if !ok {
		return resolution.Type{}, failf(
			where,
			"unknown target %s",
			where.Filter.Target.Name,
		)
	}
	if !plugindomain.HasDomainFromType(target, "retrieve") {
		return resolution.Type{}, failf(
			where,
			"the target %s has no @retrieve, so it has no Retrieve or Filter to build on",
			target.QualifiedName,
		)
	}
	if got := output.GetPath(target, "go"); got != outputPath {
		return resolution.Type{}, failf(
			where,
			"the target %s generates into %q, but the filter generates into %q",
			target.QualifiedName,
			got,
			outputPath,
		)
	}
	return target, nil
}

// setTarget sets the target type and its type parameters on data.
func setTarget(data *templateData, where, target resolution.Type) error {
	var params []string
	for _, tp := range resolution.NonDefaultedTypeParams(
		resolution.TypeParams(target.Form),
	) {
		if tp.Constraint != nil {
			return failf(
				where,
				"the type parameter %s of %s has a constraint, which the interpreter "+
					"cannot declare",
				tp.Name,
				target.Name,
			)
		}
		params = append(params, tp.Name)
	}
	data.Target = naming.GetGoName(target)
	if len(params) > 0 {
		data.TypeParams = "[" + strings.Join(params, ", ") + " any]"
		data.TypeArgs = "[" + strings.Join(params, ", ") + "]"
		data.Target += data.TypeArgs
	}
	return nil
}

// typedLine returns the data of a line that calls a matcher with its value. funcs holds
// the functions that the generated code declares.
func typedLine(
	where resolution.Type,
	line, field resolution.Field,
	funcs set.Set[string],
	table *resolution.Table,
) (lineData, error) {
	ld := lineData{
		Path:   line.Name,
		GoName: naming.GetFieldName(field),
		Typed:  true,
	}
	ld.Func = "Match" + ld.GoName
	// A `@go match` names a declared matcher that takes the line's value.
	match := plugindomain.GetStringFromField(line, "go", "match")
	if match != "" {
		ld.Func = match
	} else if funcs.Contains(ld.Func) {
		return lineData{}, failf(
			where,
			"typed line %s calls %s, which the generated code already declares; "+
				"rename the line",
			line.Name,
			ld.Func,
		)
	}
	ld.Variadic = arrays.IsArray(field.Type, table) &&
		arrays.Size(field.Type, table) == nil
	ld.Pointer = !typemap.Nilable(field.Type, table)
	value := field.Type
	if ld.Variadic {
		value, _ = arrays.ElementType(field.Type, table)
	}
	ld.Enum = isStringEnum(value, table)
	return ld, nil
}

// operatorLine returns the data of a typed line of an operator type. It reads as a bare
// line whose hand-written matcher takes the values of the operator, so an in passes all
// of its values in one call.
func operatorLine(
	where resolution.Type,
	line, field resolution.Field,
	funcs set.Set[string],
	table *resolution.Table,
) (lineData, error) {
	typed, err := typedLine(where, line, field, funcs, table)
	if err != nil {
		return lineData{}, err
	}
	ld, err := bareLine(where, line, field, nil, table)
	if err != nil {
		return lineData{}, err
	}
	if ld.Text || len(ld.Comparisons()) > 0 {
		return lineData{}, failf(
			where,
			"line %s: a hand-written matcher cannot interpret the operator %s",
			line.Name,
			field.Type.Name,
		)
	}
	ld.Func = typed.Func
	return ld, nil
}

// bareLine returns the data of a line whose operator selects values of a target field.
// byField holds the matcher of each target field.
func bareLine(
	where resolution.Type,
	line, field resolution.Field,
	byField map[string]matcher.Matcher,
	table *resolution.Table,
) (lineData, error) {
	op, ok := table.Get(field.Type.Name)
	if !ok {
		return lineData{}, failf(
			where,
			"line %s has the unknown operator %s",
			line.Name,
			field.Type.Name,
		)
	}
	opForm, ok := op.Form.(resolution.StructForm)
	if !ok || len(field.Type.TypeArgs) > 1 {
		return lineData{}, failf(
			where,
			"line %s: the operator %s is not a struct",
			line.Name,
			op.Name,
		)
	}
	ld := lineData{Path: line.Name, GoName: naming.GetFieldName(field)}
	ld.Members = lo.Map(opForm.Fields, func(f resolution.Field, _ int) string {
		return f.Name
	})
	ld.Operators = lo.FilterMap(
		opForm.Fields,
		func(f resolution.Field, _ int) (string, bool) {
			return naming.GetFieldName(f), f.Optional
		},
	)
	if err := checkMembers(where, line, op, ld.Members); err != nil {
		return lineData{}, err
	}
	ld.Text = op.QualifiedName == resolution.OperatorString
	ld.Enum = len(field.Type.TypeArgs) == 1 &&
		isStringEnum(field.Type.TypeArgs[0], table)
	// The matcher list leaves out the key, which the service's MatchKeys matches.
	m, ok := byField[line.Name]
	if !ok {
		ld.Func = "MatchKeys"
		return ld, nil
	}
	ld.Func = m.Func
	ld.Scalar = m.Kind.Scalar()
	ld.Value, ld.Guard = m.Value(), m.Guard()
	return ld, nil
}

// checkMembers returns an error when go/filter cannot interpret one of the members of
// the operator op.
func checkMembers(
	where resolution.Type,
	line resolution.Field,
	op resolution.Type,
	members []string,
) error {
	known, ok := resolution.OperatorMembers(op.QualifiedName)
	if !ok {
		return failf(
			where,
			"line %s: go/filter has no interpreter for the operator %s",
			line.Name,
			op.QualifiedName,
		)
	}
	for _, m := range members {
		if !lo.Contains(known, m) {
			return failf(
				where,
				"line %s: go/filter cannot interpret the member %s of %s",
				line.Name,
				m,
				op.Name,
			)
		}
	}
	return nil
}

type requestData struct {
	*imports.Manager
	// Package is the Go package of the generated file.
	Package string
	// Service qualifies the identifiers of the filter's package, such as "rack.", and
	// is empty when the request is in the same package.
	Service string
	// Args passes any for each type parameter of the target, since a request selects
	// records of every type argument.
	Args string
	// Search is true when the request has a search_term.
	Search bool
	// After is true when the request has a cursor to resume after.
	After bool
	// Orders holds the sorts that the request's order can select.
	Orders []orderData
}

// orderData is a sort that a request's order can select.
type orderData struct {
	// Name is the sort's name on the wire.
	Name string
	// Const is the OrderField constant that selects the sort.
	Const string
	// Values are the sorts whose values the cursor holds: the sort itself and, for an
	// enum, the text sort that breaks its ties.
	Values []orderData
	// Field is the Cursor field that holds the sort value.
	Field string
	// Func is the service function that returns the sort's Order.
	Func string
}

func generateRequestFile(
	where, request resolution.Type,
	wherePath, requestPath string,
	req *plugin.Request,
) ([]byte, error) {
	target, _, ok := resolution.Dealias(where.Filter.Target, req.Resolutions)
	if !ok {
		return nil, errors.Newf(
			"filter %s: unknown target %s",
			where.QualifiedName,
			where.Filter.Target.Name,
		)
	}
	pkg := naming.DerivePackageName(requestPath)
	data := requestData{Manager: imports.NewManager(), Package: pkg}
	if requestPath != wherePath {
		alias := naming.DerivePackageAlias(wherePath, pkg)
		data.AddInternal(
			alias,
			gomod.ResolveImportPath(wherePath, req.RepoRoot, gomod.DefaultModulePrefix),
		)
		data.Service = alias + "."
	}
	if n := len(resolution.NonDefaultedTypeParams(
		resolution.TypeParams(target.Form),
	)); n > 0 {
		data.Args = "[" + strings.Join(slices.Repeat([]string{"any"}, n), ", ") + "]"
	}
	requestForm := resolution.MustForm[resolution.StructForm](request)
	_, data.Search = requestForm.Field("search_term")
	_, data.After = requestForm.Field("after")
	orders, err := requestOrders(where, target, req.Resolutions)
	if err != nil {
		return nil, err
	}
	data.Orders = orders
	addRequestImports(data, req.RepoRoot)
	var buf bytes.Buffer
	if err := requestTemplate.Execute(&buf, data); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// requestOrders returns the sorts that a request for the target of where can select.
func requestOrders(
	where, target resolution.Type,
	table *resolution.Table,
) ([]orderData, error) {
	fields, _ := resolution.RecordFields(target, table)
	sorts, err := resolution.Sorts(fields, table)
	if err != nil {
		return nil, errors.Wrapf(err, "filter %s", where.QualifiedName)
	}
	var orders []orderData
	for _, sort := range sorts {
		order := orderOf(sort)
		order.Values = []orderData{order}
		if sort.Then != nil {
			order.Values = append(order.Values, orderOf(*sort.Then))
		}
		orders = append(orders, order)
	}
	return orders, nil
}

func orderOf(sort resolution.Sort) orderData {
	goName := naming.ToPascalCase(sort.Name)
	return orderData{
		Name:  sort.Name,
		Const: "OrderField" + goName,
		Field: goName,
		Func:  "OrderBy" + goName,
	}
}

func addRequestImports(data requestData, repoRoot string) {
	internal := func(name, path string) {
		data.AddInternal(
			name,
			gomod.ResolveImportPath(path, repoRoot, gomod.DefaultModulePrefix),
		)
	}
	data.AddExternal("encoding/json/jsontext")
	data.AddExternal("encoding/json/v2")
	data.AddExternal("github.com/vmihailenco/msgpack/v5")
	internal("validate", "x/go/validate")
	if (data.Search && data.After) || len(data.Orders) > 0 {
		internal("errors", "x/go/errors")
	}
	if len(data.Orders) > 0 {
		internal("gorp", "gorp")
	}
}

func hasSearch(target resolution.Type, table *resolution.Table) bool {
	fields, _ := resolution.RecordFields(target, table)
	return lo.SomeBy(fields, func(f resolution.Field) bool {
		return plugindomain.HasDomainFromField(f, "search")
	})
}

func isStringEnum(ref resolution.TypeRef, table *resolution.Table) bool {
	typ, _, ok := resolution.Dealias(ref, table)
	if !ok {
		return false
	}
	form, ok := typ.Form.(resolution.EnumForm)
	return ok && !form.IsIntEnum
}

func addImports(data templateData, repoRoot string) {
	internal := func(name, path string) {
		data.AddInternal(
			name,
			gomod.ResolveImportPath(path, repoRoot, gomod.DefaultModulePrefix),
		)
	}
	data.AddExternal("strconv")
	internal("validate", "x/go/validate")
	hasText := lo.SomeBy(data.Lines, func(l lineData) bool { return l.Text })
	hasBare := lo.SomeBy(data.Lines, func(l lineData) bool { return !l.Typed })
	needsMatch := hasText || lo.SomeBy(data.Lines, func(l lineData) bool {
		return len(l.Comparisons()) > 0
	})
	if hasBare {
		internal("filter", "x/go/filter")
	}
	if lo.SomeBy(data.Lines, lineData.checksEnum) {
		internal("errors", "x/go/errors")
	}
	if needsMatch {
		internal("gorp", "gorp")
	}
}

var fileTemplate = template.Must(
	template.New("go-filter").Parse(`// Code generated by oracle. DO NOT EDIT.

package {{.Package}}

` + imports.Block + `

// MatchWhere returns the filter that w describes. It returns a validate.PathError for a
// value that no filter can hold, such as an invalid regex.
func MatchWhere{{.TypeParams}}(w Where) (Filter{{.TypeArgs}}, error) {
	var fs []Filter{{.TypeArgs}}
	if w.And != nil {
		and, err := matchWheres{{.TypeArgs}}(w.And, "and")
		if err != nil {
			return nil, err
		}
		fs = append(fs, And{{.TypeArgs}}(and...))
	}
	if w.Or != nil {
		or, err := matchWheres{{.TypeArgs}}(w.Or, "or")
		if err != nil {
			return nil, err
		}
		fs = append(fs, Or{{.TypeArgs}}(or...))
	}
	if w.Not != nil {
		not, err := MatchWhere{{.TypeArgs}}(*w.Not)
		if err != nil {
			return nil, validate.PathedError(err, "not")
		}
		fs = append(fs, Not{{.TypeArgs}}(not))
	}
{{- range .Lines}}
{{- $line := .}}
	if l := w.{{.GoName}}; l != nil {
{{- if not .Typed}}
		if {{.NoOperator}} {
			return nil, validate.PathedError(filter.ErrNoOperator, "{{.Path}}")
		}
{{- end}}
{{- if .Typed}}
{{- if and .Enum .Variadic}}
		for i, v := range l {
			if !v.IsValid() {
				return nil, validate.PathedError(
					errors.Wrapf(validate.ErrValidation, "invalid {{.Path}} %q", v),
					"{{.Path}}",
					strconv.Itoa(i),
				)
			}
		}
{{- else if .Enum}}
		if !l.IsValid() {
			return nil, validate.PathedError(
				errors.Wrapf(validate.ErrValidation, "invalid {{.Path}} %q", *l),
				"{{.Path}}",
			)
		}
{{- end}}
		fs = append(fs, {{.Func}}{{$.TypeArgs}}({{if .Pointer}}*{{end}}l{{if .Variadic}}...{{end}}))
{{- else if .Text}}
		text := *l
		if !l.CaseInsensitive {
			if l.Eq != nil {
				fs = append(fs, {{.Func}}{{$.TypeArgs}}(*l.Eq))
			}
{{- if not .Scalar}}
			if l.In != nil {
				fs = append(fs, {{.Func}}{{$.TypeArgs}}(l.In...))
			}
			text.In = nil
{{- end}}
			text.Eq = nil
		}
		if text.CaseInsensitive || text.In != nil || text.Contains != nil ||
			text.StartsWith != nil || text.Regex != nil {
			match, err := filter.CompileString(text)
			if err != nil {
				return nil, validate.PathedError(err, "{{.Path}}")
			}
			fs = append(fs, Match{{$.TypeArgs}}(func(
				_ gorp.Context,
				_ Retrieve{{$.TypeArgs}},
				e *{{$.Target}},
			) (bool, error) {
				return {{.Guard}}match({{.Value}}), nil
			}))
		}
{{- else}}
{{- if .Has "eq"}}
		if l.Eq != nil {
{{- if .Enum}}
			if !l.Eq.IsValid() {
				return nil, validate.PathedError(
					errors.Wrapf(validate.ErrValidation, "invalid {{.Path}} %q", *l.Eq),
					"{{.Path}}",
					"eq",
				)
			}
{{- end}}
			fs = append(fs, {{.Func}}{{$.TypeArgs}}(*l.Eq))
		}
{{- end}}
{{- if .Has "in"}}
		if l.In != nil {
{{- if .Enum}}
			for i, v := range l.In {
				if !v.IsValid() {
					return nil, validate.PathedError(
						errors.Wrapf(validate.ErrValidation, "invalid {{.Path}} %q", v),
						"{{.Path}}",
						"in",
						strconv.Itoa(i),
					)
				}
			}
{{- end}}
{{- if .Scalar}}
			in := make([]Filter{{$.TypeArgs}}, len(l.In))
			for i, v := range l.In {
				in[i] = {{.Func}}{{$.TypeArgs}}(v)
			}
			fs = append(fs, Or{{$.TypeArgs}}(in...))
{{- else}}
			fs = append(fs, {{.Func}}{{$.TypeArgs}}(l.In...))
{{- end}}
		}
{{- end}}
{{- if .Has "any"}}
		if l.Any != nil {
			anyOf := make([]Filter{{$.TypeArgs}}, len(l.Any))
			for i, v := range l.Any {
				anyOf[i] = {{.Func}}{{$.TypeArgs}}(v)
			}
			fs = append(fs, Or{{$.TypeArgs}}(anyOf...))
		}
{{- end}}
{{- range .Comparisons}}
		if l.{{.Member}} != nil {
			v := *l.{{.Member}}
			fs = append(fs, Match{{$.TypeArgs}}(func(
				_ gorp.Context,
				_ Retrieve{{$.TypeArgs}},
				e *{{$.Target}},
			) (bool, error) {
				return {{$line.Guard}}{{$line.Value}} {{.Op}} v, nil
			}))
		}
{{- end}}
{{- end}}
	}
{{- end}}
	return And{{.TypeArgs}}(fs...), nil
}

func matchWheres{{.TypeParams}}(ws []Where, path string) ([]Filter{{.TypeArgs}}, error) {
	fs := make([]Filter{{.TypeArgs}}, len(ws))
	for i, w := range ws {
		f, err := MatchWhere{{.TypeArgs}}(w)
		if err != nil {
			return nil, validate.PathedError(err, path, strconv.Itoa(i))
		}
		fs[i] = f
	}
	return fs, nil
}
`),
)

var requestTemplate = template.Must(
	template.New("go-filter-request").Parse(`// Code generated by oracle. DO NOT EDIT.

package {{.Package}}

` + imports.Block + `

// ApplyRetrieve narrows q to the records that r selects. A key with no record is a
// non-match, as for every other line. It returns a validate.PathError for a value that
// no filter can hold.
//
// ApplyRetrieve is a function, not a method, to cut compile time. As a method, it would
// make every package that names RetrieveRequest compile each generic method of the
// Retrieve.
func ApplyRetrieve(r RetrieveRequest, q {{$.Service}}Retrieve{{$.Args}}) ({{$.Service}}Retrieve{{$.Args}}, error) {
	q = q.SkipMissingKeys()
	if r.Where != nil {
		f, err := {{$.Service}}MatchWhere{{$.Args}}(*r.Where)
		if err != nil {
			return {{$.Service}}Retrieve{{$.Args}}{}, validate.PathedError(err, "where")
		}
		q = q.Where(f)
	}
{{- if .Search}}
	if r.SearchTerm != "" {
{{- if .After}}
		if r.After != nil {
			return {{$.Service}}Retrieve{{$.Args}}{}, validate.PathedError(
				errors.Wrap(
					validate.ErrValidation,
					"a search cannot resume after a position",
				),
				"after",
			)
		}
{{- end}}
{{- if .Orders}}
		if r.Order != nil {
			return {{$.Service}}Retrieve{{$.Args}}{}, validate.PathedError(
				errors.Wrap(validate.ErrValidation, "a search sorts by relevance"),
				"order",
			)
		}
{{- end}}
		q = q.Where({{.Service}}MatchSearch(r.SearchTerm))
	}
{{- end}}
{{- if .Orders}}
	if r.Order != nil {
		o, err := retrieveOrder(r)
		if err != nil {
			return {{$.Service}}Retrieve{{$.Args}}{}, err
		}
		q = q.OrderBy(o)
	} else if r.After != nil {
		q = q.After(r.After.Key)
	}
{{- else if .After}}
	if r.After != nil {
		q = q.After(r.After.Key)
	}
{{- end}}
	if r.Limit != nil {
		// Gorp reads a zero limit as no limit, and an empty key set matches no record.
		if *r.Limit == 0 {
			return q.Where({{$.Service}}MatchKeys{{$.Args}}()), nil
		}
		q = q.Limit(int(*r.Limit))
	}
	return q, nil
}
{{- if .Orders}}

// retrieveOrder returns the walk that the order of r selects, starting past the cursor
// of r when it has one.
func retrieveOrder(r RetrieveRequest) ({{$.Service}}Order{{$.Args}}, error) {
	dir := gorp.DirectionAsc
	if r.Order.Descending {
		dir = gorp.DirectionDesc
	}
	switch r.Order.Field {
{{- range .Orders}}
	case {{.Const}}:
		if r.After == nil {
			return {{$.Service}}{{.Func}}(dir), nil
		}
{{- $order := .}}
{{- if gt (len .Values) 1}}
		if err := r.After.Validate(); err != nil {
			return nil, validate.PathedError(err, "after")
		}
{{- end}}
{{- range .Values}}
		if r.After.{{.Field}} == nil {
			return nil, validate.PathedError(
				errors.Wrap(
					validate.ErrValidation,
					"is required to resume an order by {{$order.Name}}",
				),
				"after",
				"{{.Name}}",
			)
		}
{{- end}}
		return {{$.Service}}{{.Func}}After(
			dir,
{{- range .Values}}
			*r.After.{{.Field}},
{{- end}}
			r.After.Key,
		), nil
{{- end}}
	}
	return nil, validate.PathedError(
		errors.Wrapf(
			validate.ErrValidation,
			"%q is not a field to sort by",
			r.Order.Field,
		),
		"order",
		"field",
	)
}
{{- end}}

// UnmarshalJSONFrom decodes the request and rejects a member that it does not declare,
// at any depth, so a client that sends a field the Core removed fails.
func (r *RetrieveRequest) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	type plain RetrieveRequest
	return json.UnmarshalDecode(dec, (*plain)(r), json.RejectUnknownMembers(true))
}

// DecodeMsgpack decodes the request and rejects a member that it does not declare, at
// any depth, as UnmarshalJSONFrom does.
func (r *RetrieveRequest) DecodeMsgpack(dec *msgpack.Decoder) error {
	type plain RetrieveRequest
	dec.DisallowUnknownFields(true)
	// The rest of an enclosing value decodes without the flag.
	defer dec.DisallowUnknownFields(false)
	return dec.Decode((*plain)(r))
}
`),
)
