// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package filter generates the TypeScript matcher and input of a filter definition. The
// matcher keeps cached lists live: matches checks a record against a Where, and
// serverComputed tells whether only the Core can check one. The hand-written client
// passes in a Lines table with a function, or an explicit null, for each typed line.
// The input reads a partial record, in which a plain value or a list stands for an
// operator, into a Where, beside options that the client gives.
package filter

import (
	"strconv"
	"strings"
	"text/template"

	"github.com/samber/lo"
	"github.com/synnaxlabs/oracle/domain/doc"
	refdomain "github.com/synnaxlabs/oracle/domain/ref"
	"github.com/synnaxlabs/oracle/paths"
	"github.com/synnaxlabs/oracle/plugin"
	"github.com/synnaxlabs/oracle/plugin/domain"
	"github.com/synnaxlabs/oracle/plugin/internal/arrays"
	"github.com/synnaxlabs/oracle/plugin/output"
	"github.com/synnaxlabs/oracle/plugin/ts/internal/imports"
	tspaths "github.com/synnaxlabs/oracle/plugin/ts/internal/paths"
	tstypes "github.com/synnaxlabs/oracle/plugin/ts/types"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/errors"
)

// Options configures the ts/filter plugin.
type Options struct {
	// FilenamePattern is the basename written for each output package.
	FilenamePattern string
}

// DefaultOptions returns the default plugin options.
func DefaultOptions() Options { return Options{FilenamePattern: "where.gen.ts"} }

// Plugin generates the TypeScript matcher of each filter definition.
type Plugin struct {
	// Options sets the names of the generated files.
	Options Options
}

// New creates a new ts/filter plugin with the given options.
func New(opts Options) *Plugin { return &Plugin{Options: opts} }

// Name returns the plugin identifier.
func (p *Plugin) Name() string { return "ts/filter" }

// Domains returns the domains this plugin handles.
func (p *Plugin) Domains() []string { return []string{"ts"} }

// Requires returns plugin dependencies.
func (p *Plugin) Requires() []string { return []string{"ts/types"} }

// Generate emits a where.gen.ts next to each filter definition with a TypeScript
// output. A filter in a version file gets none.
func (p *Plugin) Generate(req *plugin.Request) (*plugin.Response, error) {
	req, err := tstypes.Request(req)
	if err != nil {
		return nil, err
	}
	resp := &plugin.Response{}
	for _, typ := range req.Resolutions.StructTypes() {
		if typ.Filter == nil || output.IsOmitted(typ, "ts") {
			continue
		}
		if _, _, ok := paths.VersionFile(typ.FilePath); ok {
			continue
		}
		outputPath := output.GetPath(typ, "ts")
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
	}
	return resp, nil
}

// checks maps each operator type to the x/ts/src/filter function that checks it.
var checks = map[string]string{
	resolution.OperatorSet:      "matchesSet",
	resolution.OperatorBool:     "matchesSet",
	resolution.OperatorOrdered:  "matchesOrdered",
	resolution.OperatorContains: "matchesContains",
	resolution.OperatorString:   "matchesString",
}

// inputs maps each operator type to the x/ts/src/filter schema that reads it from a
// plain value, a list, or the operator.
var inputs = map[string]string{
	resolution.OperatorSet:      "setInputZ",
	resolution.OperatorBool:     "boolInputZ",
	resolution.OperatorOrdered:  "orderedInputZ",
	resolution.OperatorContains: "containsInputZ",
	resolution.OperatorString:   "stringInputZ",
}

type templateData struct {
	*imports.Manager
	// Record is the TypeScript type of a cached record.
	Record string
	// Lines are the lines of the filter definition.
	Lines []lineData
	// ShortcutKey is the Zod schema of the key that shortcutZ reads beside a name, and
	// empty when the filter takes no name shortcut.
	ShortcutKey string
	// Cursor is true when the request takes a cursor, so lists of the target can page.
	Cursor bool
	// ListFields are the top-level fields that a list of the target can read, set only
	// for a target with actions.
	ListFields []string
	// Orders holds the sorts that the request's order can select.
	Orders []orderData
	// KeyCompare is the function that orders two record keys.
	KeyCompare string
}

// listFields returns the wire names of the fields that a bare line, a filter, a
// search, a reference, or a sort can read.
func listFields(fields, lines []resolution.Field) []string {
	return lo.FilterMap(fields, func(f resolution.Field, _ int) (string, bool) {
		read := domain.HasDomainFromField(f, "filter") ||
			domain.HasDomainFromField(f, "search") ||
			refdomain.Declares(f) ||
			domain.HasExprFromField(f, "index", "sorted") ||
			lo.ContainsBy(lines, func(l resolution.Field) bool {
				return !l.HasType() && l.Name == f.Name
			})
		return f.Name, read
	})
}

type orderData struct {
	// Name is the sort's OrderField value.
	Name string
	// Cursor is the Cursor field that holds the sort value.
	Cursor string
	// Access reads the sort value from a record.
	Access string
	// Fallback reads the value that stands in for an empty sort value, if any.
	Fallback string
	// Compare is the function that orders two sort values.
	Compare string
	// Then is the order of records with the same sort value, for an enum's order.
	Then *orderData
}

type lineData struct {
	// Name is the line's field on Where.
	Name string
	// Check is the x/ts/src/filter function of a bare line, and empty for a typed line.
	Check string
	// Input is the Zod schema that reads the line from a partial record.
	Input string
	// Doc is the line's doc comment.
	Doc string
}

// TypedLines returns the typed lines of the filter.
func (d templateData) TypedLines() []lineData {
	return lo.Filter(d.Lines, func(l lineData, _ int) bool { return l.Check == "" })
}

// BareLines returns the bare lines of the filter.
func (d templateData) BareLines() []lineData {
	return lo.Filter(d.Lines, func(l lineData, _ int) bool { return l.Check != "" })
}

// HasTyped reports whether the filter has a typed line.
func (d templateData) HasTyped() bool { return len(d.TypedLines()) > 0 }

func generateFile(
	where resolution.Type,
	outputPath string,
	req *plugin.Request,
) ([]byte, error) {
	content, err := imports.Render(
		func(aliases map[imports.Key]string) ([]byte, *imports.Manager, error) {
			data, err := buildData(where, outputPath, req, aliases)
			if err != nil {
				return nil, nil, err
			}
			content, err := plugin.Render(fileTemplate, data)
			return content, data.Manager, err
		},
		imports.Key{Path: "zod", Name: "z"},
		imports.Key{Path: xModule(outputPath, "filter"), Name: "filter"},
		imports.Key{Path: xModule(outputPath, "compare"), Name: "compare"},
		imports.Key{Path: xModule(outputPath, "telem"), Name: "telem"},
	)
	return content, errors.Wrapf(err, "filter %s", where.QualifiedName)
}

// xModule returns the module of x/ts that exports name.
func xModule(outputPath, name string) string {
	return tspaths.CalculateImport(outputPath, "x/ts/src/"+name)
}

func buildData(
	where resolution.Type,
	outputPath string,
	req *plugin.Request,
	aliases map[imports.Key]string,
) (templateData, error) {
	table := req.Resolutions
	record, fields, err := cachedRecord(where, table)
	if err != nil {
		return templateData{}, err
	}
	data := templateData{
		Manager: imports.NewManager(),
		Record:  domain.GetName(record, "ts"),
	}
	lb := lineBuilder{
		where:  where,
		table:  table,
		record: record,
		fields: fields,
		fp: &tstypes.FieldProcessor{
			Imports:    data.Manager,
			Namespace:  where.Namespace,
			OutputPath: outputPath,
			Aliases:    aliases,
			Request:    req,
		},
	}
	key, named, err := lb.addLines(&data)
	if err != nil {
		return templateData{}, err
	}
	// A name could look like a free-text key, so a name needs another key type.
	if key != nil && named && resolution.PrimitiveBase(*key, table) != "string" {
		data.ShortcutKey = lb.zodOf(*key)
	}
	// The analyzer derives a Cursor for a target with a key, and its sorts from the
	// target's marks.
	if cursor, ok := table.Get(where.Namespace + ".Cursor"); ok {
		if err := addCursor(
			&data,
			where,
			cursor,
			record,
			fields,
			outputPath,
			table,
		); err != nil {
			return templateData{}, err
		}
	}

	data.AddNamespaceImport("zod", "z")
	data.AddImport(xModule(outputPath, "filter"), "filter")
	data.AddImport(
		tspaths.CalculateImport(outputPath, outputPath)+"/types.gen",
		"Where",
	)
	data.AddImport(
		tspaths.CalculateImport(outputPath, output.GetPath(record, "ts"))+"/types.gen",
		data.Record,
	)
	return data, nil
}

// cachedRecord returns the record type that the client cache holds for where, and the
// fields of that record.
func cachedRecord(
	where resolution.Type,
	table *resolution.Table,
) (resolution.Type, []resolution.Field, error) {
	record, fields := tstypes.CachedRecord(where, table)
	// The matcher names the record with no type arguments, as the client cache does.
	if tp, ok := lo.Find(
		resolution.TypeParams(record.Form),
		func(tp resolution.TypeParam) bool { return !tp.Optional && !tp.HasDefault() },
	); ok {
		return resolution.Type{}, nil, errors.Newf(
			"the type parameter %s of %s needs a default, since the matcher names %s "+
				"with no type arguments",
			tp.Name,
			record.Name,
			record.Name,
		)
	}
	return record, fields, nil
}

// lineBuilder builds the lines of a filter. Bare lines read the fields of record,
// which the client cache holds.
type lineBuilder struct {
	where  resolution.Type
	table  *resolution.Table
	fp     *tstypes.FieldProcessor
	record resolution.Type
	fields []resolution.Field
}

// zodOf returns the Zod schema of a plain, required value of ref.
func (b lineBuilder) zodOf(ref resolution.TypeRef) string {
	b.fp.CollectTypeImports(&ref)
	return b.fp.ProcessField(resolution.Field{Type: ref}, b.where).ZodType
}

// addLines adds the lines of the filter to data. It returns the key type of a bare
// key line, and whether a bare name line checks a string.
func (b lineBuilder) addLines(
	data *templateData,
) (key *resolution.TypeRef, named bool, err error) {
	form := resolution.MustForm[resolution.StructForm](b.where)
	for _, line := range b.where.Filter.Lines {
		field := lo.Must(form.Field(line.Name))
		ld := lineData{Name: tstypes.FieldName(line.Name), Doc: doc.Get(field.Domains)}
		if line.HasType() {
			if arrays.IsArray(field.Type, b.table) &&
				arrays.Size(field.Type, b.table) == nil {
				elem, _ := arrays.ElementType(field.Type, b.table)
				ld.Input = "filter.listInputZ(" + b.zodOf(elem) + ")"
			} else {
				ld.Input = b.zodOf(field.Type)
			}
			if resolution.IsOperator(field.Type) {
				ld.Input = b.operatorInput(field.Type)
			}
			data.Lines = append(data.Lines, ld)
			continue
		}
		op, err := b.bareLine(&ld, line, field)
		if err != nil {
			return nil, false, err
		}
		opRef := field.Type
		switch {
		case line.Name == "key" && len(opRef.TypeArgs) == 1:
			key = &opRef.TypeArgs[0]
		case line.Name == "name" && op.QualifiedName == resolution.OperatorString:
			named = true
		}
		data.Lines = append(data.Lines, ld)
	}
	return key, named, nil
}

// bareLine fills ld for a bare line, which checks the record field of the same name
// with the operator that field's type names. It returns the operator.
func (b lineBuilder) bareLine(
	ld *lineData,
	line, field resolution.Field,
) (resolution.Type, error) {
	target, ok := lo.Find(b.fields, func(f resolution.Field) bool {
		return f.Name == line.Name
	})
	if !ok {
		return resolution.Type{}, errors.Newf(
			"the bare line %s names no field of %s, which the cache holds",
			line.Name,
			b.record.Name,
		)
	}
	opRef := field.Type
	op, ok := b.table.Get(opRef.Name)
	if !ok {
		return resolution.Type{}, errors.Newf(
			"line %s has the unknown operator %s",
			line.Name,
			opRef.Name,
		)
	}
	opForm, ok := op.Form.(resolution.StructForm)
	if !ok {
		return resolution.Type{}, errors.Newf(
			"line %s: the operator %s is not a struct",
			line.Name,
			op.Name,
		)
	}
	known, isOperator := resolution.OperatorMembers(op.QualifiedName)
	ld.Check, ok = checks[op.QualifiedName]
	if !ok || !isOperator {
		return resolution.Type{}, errors.Newf(
			"line %s: ts/filter has no check for the operator %s",
			line.Name,
			op.QualifiedName,
		)
	}
	if op.QualifiedName == resolution.OperatorString &&
		resolution.IsHandle(target.Type, b.table) {
		ld.Check = "matchesHandle"
	}
	ms := lo.Map(opForm.Fields, func(f resolution.Field, _ int) string {
		return f.Name
	})
	if m, ok := lo.Find(ms, func(m string) bool { return !lo.Contains(known, m) }); ok {
		return resolution.Type{}, errors.Newf(
			"line %s: ts/filter cannot check the member %s of %s",
			line.Name,
			m,
			op.Name,
		)
	}
	ld.Input = b.operatorInput(opRef)
	return op, nil
}

// operatorInput returns the Zod schema that reads the operator op from a partial
// record, which takes a plain value or a list in its place.
func (b lineBuilder) operatorInput(op resolution.TypeRef) string {
	input := "filter." + inputs[op.Name]
	if len(op.TypeArgs) == 1 {
		input += "(" + b.zodOf(op.TypeArgs[0]) + ")"
	}
	return input
}

// addCursor sets up data to order records by the fields of cursor, the Cursor that the
// analyzer derives for the target of where.
func addCursor(
	data *templateData,
	where resolution.Type,
	cursor resolution.Type,
	record resolution.Type,
	fields []resolution.Field,
	outputPath string,
	table *resolution.Table,
) error {
	target, _, _ := resolution.Dealias(where.Filter.Target, table)
	targetFields, _ := resolution.RecordFields(target, table)
	sorts, err := resolution.Sorts(targetFields, table)
	if err != nil {
		return err
	}
	for _, sort := range sorts {
		if !lo.ContainsBy(fields, func(f resolution.Field) bool {
			return f.Name == sort.Path[0].Name
		}) {
			return errors.Newf(
				"%s sorts by %s, which the cache's %s does not hold",
				target.Name,
				sort.Path[0].Name,
				record.Name,
			)
		}
	}
	keyField := lo.Must(resolution.MustForm[resolution.StructForm](cursor).Field("key"))
	switch keyType := resolution.PrimitiveBase(keyField.Type, table); {
	case keyType == "string":
		data.KeyCompare = "compare.codePoints"
	case keyType == "uuid":
		data.KeyCompare = "compare.uuids"
	case resolution.IsNumberPrimitive(keyType):
		data.KeyCompare = "compareNumbers"
	default:
		return errors.Newf("cannot order the %s key of %s", keyType, record.Name)
	}
	data.Cursor = true
	// Only a type that changes through actions needs them: a patch names the field.
	if len(target.Actions()) > 0 {
		data.ListFields = listFields(targetFields, where.Filter.Lines)
	}
	typesPath := tspaths.CalculateImport(outputPath, outputPath) + "/types.gen"
	data.AddImport(xModule(outputPath, "compare"), "compare")
	data.AddImport(typesPath, "Cursor")
	if len(sorts) > 0 {
		data.AddImport(typesPath, "Order")
	}
	for _, sort := range sorts {
		data.Orders = append(data.Orders, orderOf(sort, data, outputPath))
	}
	return nil
}

func orderOf(sort resolution.Sort, data *templateData, outputPath string) orderData {
	od := orderData{
		Name:   sort.Name,
		Cursor: tstypes.FieldName(sort.Name),
		Access: strings.Join(
			lo.Map(sort.Path, func(f resolution.Field, _ int) string {
				return tstypes.FieldName(f.Name)
			}),
			".",
		),
	}
	if sort.Fallback != nil {
		od.Fallback = tstypes.FieldName(sort.Fallback.Name)
	}
	switch {
	case sort.Then != nil:
		od.Compare = "compare.ranked([" + strings.Join(
			lo.Map(sort.Rank, func(v resolution.EnumValue, _ int) string {
				return strconv.Quote(v.StringValue())
			}), ", ",
		) + "])"
		od.Then = new(orderOf(*sort.Then, data, outputPath))
	case sort.Textual:
		od.Compare = "compare.text"
	case sort.Type.Name == "telem.TimeStamp":
		od.Compare = "telem.TimeStamp.sort"
		data.AddImport(xModule(outputPath, "telem"), "telem")
	default:
		od.Compare = "compareNumbers"
	}
	return od
}

var fileTemplate = template.Must(
	template.New("ts-filter").
		Funcs(template.FuncMap{
			"formatDoc": doc.FormatTS,
			"hasNumberOrder": func(orders []orderData) bool {
				return lo.SomeBy(orders, func(o orderData) bool {
					return o.Compare == "compareNumbers"
				})
			},
		}).
		Parse(`// Code generated by Oracle. DO NOT EDIT.
{{- range .SynnaxImports }}
import {{ if .Namespace }}* as {{ .Namespace }}{{ else }}{ {{ range $i, $name := .Names }}{{ if $i }}, {{ end }}{{ $name }}{{ end }} }{{ end }} from "{{ .Path }}";
{{- end }}
{{- range .ExternalNamedImports }}
import {{ if .Namespace }}* as {{ .Namespace }}{{ else }}{ {{ range $i, $name := .Names }}{{ if $i }}, {{ end }}{{ $name }}{{ end }} }{{ end }} from "{{ .Path }}";
{{- end }}
{{- range .InternalNamedImports }}
import {{ if .Namespace }}* as {{ .Namespace }}{{ else }}{ {{ range $i, $name := .Names }}{{ if $i }}, {{ end }}{{ $name }}{{ end }} }{{ end }} from "{{ .Path }}";
{{- end }}

{{- if .HasTyped }}

/**
 * Lines checks the typed lines of a Where against a record. A null entry marks a line
 * that only the Core can check.
 */
export type Lines = filter.Lines<{{ .Record }}, Where, {{ range $i, $l := .TypedLines }}{{ if $i }} | {{ end }}"{{ $l.Name }}"{{ end }}>;
{{- end }}

const matcher = /* @__PURE__ */ filter.createMatcher<{{ .Record }}, Where, {{ with .BareLines }}{{ range $i, $l := . }}{{ if $i }} | {{ end }}"{{ $l.Name }}"{{ end }}{{ else }}never{{ end }}{{ if .HasTyped }}, keyof Lines{{ end }}>({
{{- range .Lines }}
{{- if .Check }}
  {{ .Name }}: filter.{{ .Check }},
{{- end }}
{{- end }}
});

/**
 * @returns whether the record matches where. An absent where matches every record.
{{- if .HasTyped }}
 * @throws {Error} if where is server-computed, since only the Core can check it.
{{- end }}
 */
{{- if .HasTyped }}
export const matches: (lines: Lines, record: {{ .Record }}, where?: Where) => boolean =
  matcher.matches;
{{- else }}
export const matches = (record: {{ .Record }}, where?: Where): boolean =>
  matcher.matches({}, record, where);
{{- end }}

/**
{{- if .HasTyped }}
 * @returns whether only the Core can check where, because it holds a regex or a line
 * whose entry in lines is null. An absent where is not server-computed.
{{- else }}
 * @returns whether only the Core can check where, because it holds a regex. An absent
 * where is not server-computed.
{{- end }}
 */
{{- if .HasTyped }}
export const serverComputed: (lines: Lines, where?: Where) => boolean =
  matcher.serverComputed;
{{- else }}
export const serverComputed = (where?: Where): boolean =>
  matcher.serverComputed({}, where);
{{- end }}

const inputsShape = {
{{- range .Lines }}
{{- if .Doc }}
  {{ formatDoc .Name .Doc 2 }}
{{- end }}
  {{ .Name }}: {{ .Input }}.exactOptional(),
{{- end }}
};
type InputsShape = typeof inputsShape;
interface Inputs extends InputsShape {}
const inputs: Inputs = inputsShape;

/** WhereInput is a Where that takes a value or a list in place of an operator. */
export type WhereInput = filter.Input<typeof inputs> & {
  and?: WhereInput[];
  or?: WhereInput[];
  not?: WhereInput;
};

const whereInputZ: z.ZodType<Where, WhereInput> = /* @__PURE__ */ filter.whereInputZ(
  inputs,
  () => whereInputZ,
);

type TreeInputShape = ReturnType<typeof filter.treeInputShape<Where, WhereInput>>;

/** RetrieveInputZ is the schema that {@link retrieveInputZ} returns. */
export interface RetrieveInputZ<O extends z.core.$ZodShape> extends filter.FieldsInputZ<
  TreeInputShape & Inputs & O,
  keyof (TreeInputShape & Inputs)
> {}

/**
 * retrieveInputZ reads the fields of a WhereInput and the given options, side by side,
 * into a request whose where holds the fields. A field set to undefined throws, since
 * dropping it would select every record.
 */
export const retrieveInputZ = <O extends z.core.$ZodShape>(
  options: O,
): RetrieveInputZ<O> =>
  filter.fieldsInputZ(
    { ...filter.treeInputShape(whereInputZ), ...inputs, ...options },
    ["and", "or", "not"{{ range .Lines }}, "{{ .Name }}"{{ end }}],
  );
{{- if .Cursor }}
{{- if .ListFields }}

/** LIST_FIELDS are the top-level fields that a list can read, by wire name. */
export const LIST_FIELDS: readonly string[] = [{{ range $i, $f := .ListFields }}{{ if $i }}, {{ end }}"{{ $f }}"{{ end }}];
{{- end }}
{{- if or (eq .KeyCompare "compareNumbers") (hasNumberOrder .Orders) }}

const compareNumbers = (a: number | bigint, b: number | bigint): number =>
  a < b ? -1 : a > b ? 1 : 0;
{{- end }}
{{- if .Orders }}

const orderer = /* @__PURE__ */ filter.createOrderer(
  (record: {{ .Record }}): Cursor => ({ key: record.key }),
  {{ .KeyCompare }},
  {
{{- range .Orders }}
    {{ .Name }}: /* @__PURE__ */ filter.orderBy(
      (record: {{ $.Record }}): Cursor => ({ key: record.key, {{ .Cursor }}: record.{{ .Access }}{{ with .Fallback }} || record.{{ . }}{{ end }}{{ with .Then }}, {{ .Cursor }}: record.{{ .Access }}{{ end }} }),
      (cursor: Cursor) => cursor.{{ .Cursor }},
      {{ .Compare }},
{{- with .Then }}
      {
        field: "{{ .Name }}",
        value: (cursor: Cursor) => cursor.{{ .Cursor }},
        compare: {{ .Compare }},
      },
{{- end }}
    ),
{{- end }}
  },
);

/**
 * @returns the position of record in order, or in storage order when order is absent.
 */
export const cursor: (record: {{ .Record }}, order?: Order) => Cursor = orderer.cursor;

/**
 * Orders two positions as the Core walks them: by the order's field, then in storage
 * order, or in storage order alone when order is absent.
 *
 * @returns a negative number if a comes before b, a positive number if after, and 0 if
 * they are the same position.
 * @throws {Error} if a or b holds no value for the order's field.
 */
export const compareCursors: (a: Cursor, b: Cursor, order?: Order) => number =
  orderer.compareCursors;
{{- else }}

/** @returns the position of record in storage order. */
export const cursor = (record: {{ .Record }}): Cursor => ({ key: record.key });

/**
 * Orders two positions in storage order, as the Core walks them.
 *
 * @returns a negative number if a comes before b, a positive number if after, and 0 if
 * they are the same position.
 */
export const compareCursors = (a: Cursor, b: Cursor): number =>
  {{ .KeyCompare }}(a.key, b.key);
{{- end }}
{{- end }}
{{- with .ShortcutKey }}

/**
 * shortcutZ reads a key, a name, or a list of either into a request whose where holds
 * it. A list reads as keys only when every member is a key.
 */
export const shortcutZ = /* @__PURE__ */ filter.shortcutZ({{ . }});
{{- end }}
`),
)
