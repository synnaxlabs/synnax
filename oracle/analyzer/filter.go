// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package analyzer

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/oracle/internal/casing"
	"github.com/synnaxlabs/oracle/parser"
	"github.com/synnaxlabs/oracle/paths"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/pluralize"
	"github.com/synnaxlabs/x/set"
)

const (
	// filterKeyword separates a filter definition's name from its target.
	filterKeyword = "filter"
	// filterName is the name of every filter definition, which the generators and the
	// clients rely on.
	filterName = "Where"
)

// treeFields are the fields every expanded filter starts with.
var treeFields = []string{"and", "or", "not"}

// oneOption is the client retrieve option that asks for one record.
const oneOption = "one"

// collectFilter registers a filter definition as a struct holding the tree fields and
// the typed lines. expandFilters adds the bare lines once the target resolves.
func collectFilter(c *analysisCtx, def parser.IFilterDefContext) {
	idents := def.AllIDENT()
	if len(idents) < 2 || def.TypeRef() == nil {
		return
	}
	name := idents[0].GetText()
	qname := c.namespace + "." + name
	if !validFilterHeader(c, def, name, qname) {
		return
	}
	filter := &resolution.Filter{Target: collectTypeRef(
		c, def.TypeRef(), nil, "filter target",
	)}
	self := resolution.TypeRef{Name: name}
	form := resolution.StructForm{Fields: []resolution.Field{
		treeField("and", arrayOf(self), "matches when every child matches."),
		treeField("or", arrayOf(self), "matches when any child matches."),
		treeField("not", self, "matches when the child does not match."),
	}}
	domains := make(map[string]resolution.Domain)
	if body := def.FilterBody(); body != nil {
		collectFilterLines(c, name, body, filter, &form)
		for _, d := range body.AllDomain() {
			addDomain(domains, collectDomain(c, d))
		}
	}
	lo.Must0(c.table.Add(resolution.Type{
		Name:          name,
		Namespace:     c.namespace,
		QualifiedName: qname,
		FilePath:      c.filePath,
		Form:          form,
		Domains:       mergeDomains(c.fileDomains, domains),
		AST:           def,
		Filter:        filter,
	}))
}

// validFilterHeader reports whether a filter definition has a valid keyword, name, and
// target, reporting the first problem it finds.
func validFilterHeader(
	c *analysisCtx, def parser.IFilterDefContext, name, qname string,
) bool {
	if kw := def.AllIDENT()[1].GetText(); kw != filterKeyword {
		c.report(diagnostics.Errorf(
			def, "%s: expected 'filter' before the target, got %q", name, kw,
		))
		return false
	}
	if name != filterName {
		c.report(diagnostics.Errorf(
			def, "filter %s: a filter must be named %s", name, filterName,
		))
		return false
	}
	if _, exists := c.table.Get(qname); exists {
		c.report(diagnostics.Errorf(def, "duplicate type definition: %s", qname))
		return false
	}
	if !plainTypeRef(def.TypeRef()) {
		c.report(diagnostics.Errorf(
			def,
			"filter %s: the target must be a plain type reference, got %q",
			name,
			def.TypeRef().GetText(),
		))
		return false
	}
	return true
}

// collectFilterLines adds the lines of a filter body to filter, and a field to form for
// each typed line.
func collectFilterLines(
	c *analysisCtx,
	name string,
	body parser.IFilterBodyContext,
	filter *resolution.Filter,
	form *resolution.StructForm,
) {
	names := set.New(treeFields...)
	for _, fd := range body.AllFieldDef() {
		line, ok := collectFilterLine(c, name, fd)
		if !ok {
			continue
		}
		if names.Contains(line.Name) {
			msg := "filter %s: duplicate line %q"
			if slices.Contains(treeFields, line.Name) {
				msg = "filter %s: %q is reserved for the tree"
			}
			c.report(diagnostics.Errorf(fd, msg, name, line.Name))
			continue
		}
		names.Add(line.Name)
		filter.Lines = append(filter.Lines, line)
		if line.HasType() {
			form.Fields = append(form.Fields, lineField(line, line.Type))
		}
	}
}

func collectFilterLine(
	c *analysisCtx, filterName string, def parser.IFieldDefContext,
) (resolution.Field, bool) {
	field := collectField(c, def, nil)
	var problem string
	switch {
	case field.Optional:
		problem = "is always optional; remove the ?"
	case field.Default != nil:
		problem = "cannot have a default"
	case len(field.OmittedDomains) > 0:
		problem = "cannot remove domains"
	}
	if problem != "" {
		c.report(diagnostics.Errorf(
			def, "filter %s: line %s %s", filterName, field.Name, problem,
		))
		return resolution.Field{}, false
	}
	return field, true
}

func treeField(name string, typ resolution.TypeRef, doc string) resolution.Field {
	return resolution.Field{
		Name:     name,
		Type:     typ,
		Optional: true,
		Domains:  map[string]resolution.Domain{"doc": docValue(doc)},
	}
}

// lineField returns the struct field a line expands to. A line without a doc gets one.
func lineField(line resolution.Field, typ resolution.TypeRef) resolution.Field {
	domains := cloneDomains(line.Domains)
	if _, ok := domains["doc"]; !ok {
		domains["doc"] = docValue(fmt.Sprintf("selects by %s.", line.Name))
	}
	return resolution.Field{
		AST:      line.AST,
		Name:     line.Name,
		Type:     typ,
		Optional: true,
		Domains:  domains,
	}
}

func cloneDomains(m map[string]resolution.Domain) map[string]resolution.Domain {
	out := make(map[string]resolution.Domain, len(m)+1)
	maps.Copy(out, m)
	return out
}

func arrayOf(elem resolution.TypeRef) resolution.TypeRef {
	return resolution.TypeRef{Name: "Array", TypeArgs: []resolution.TypeRef{elem}}
}

func docValue(doc string) resolution.Domain {
	return resolution.Domain{
		Name: "doc",
		Expressions: resolution.Expressions{{
			Name: "value",
			Values: []resolution.ExpressionValue{{
				Kind:        resolution.ValueKindString,
				StringValue: doc,
			}},
		}},
	}
}

// declaresFilter reports whether the file declares a filter, whose bare lines read the
// types of the filter schema.
func declaresFilter(ast parser.ISchemaContext) bool {
	return lo.SomeBy(ast.AllDefinition(), func(def parser.IDefinitionContext) bool {
		return def.FilterDef() != nil
	})
}

// importsFilterSchema reports whether the file imports a schema in the filter
// namespace.
func importsFilterSchema(ast parser.ISchemaContext) bool {
	for _, imp := range ast.AllImportStmt() {
		path := imp.STRING_LIT().GetText()
		if paths.DeriveNamespace(path[1:len(path)-1]) == resolution.FilterNamespace {
			return true
		}
	}
	return false
}

// expandFilters resolves each filter's target and adds its bare lines as fields typed
// by their operator types, in declared line order.
func expandFilters(c *analysisCtx) {
	for i := range c.table.Types {
		if typ := c.table.Types[i]; c.owns(typ) && typ.Filter != nil {
			c.table.Types[i] = expandFilter(c, typ)
		}
	}
}

// filterDef returns the filter definition that declares where. It panics if where is
// not a filter, which is an analyzer bug.
func filterDef(where resolution.Type) parser.IFilterDefContext {
	def, ok := where.AST.(parser.IFilterDefContext)
	if !ok {
		panic(
			fmt.Sprintf("%s is declared by a %T, not a filter", where.Name, where.AST),
		)
	}
	return def
}

func expandFilter(c *analysisCtx, typ resolution.Type) resolution.Type {
	filter := *typ.Filter
	filter.Lines = slices.Clone(filter.Lines)
	typ.Filter = &filter
	def := filterDef(typ)
	written := def.TypeRef().GetText()
	report := func(format string) resolution.Type {
		c.report(diagnostics.Errorf(def, "filter %s: "+format, typ.Name, written))
		return typ
	}
	resolveTypeRef(c, &typ, &filter.Target)
	declared, ok := c.table.Get(filter.Target.Name)
	if !ok {
		return report("unknown target %s")
	}
	if declared.Namespace != typ.Namespace {
		return report("the target %s must be declared in the same schema")
	}
	target, fields, ok := filterTarget(filter.Target, c.table)
	if !ok {
		return report("the target %s must be a struct or a union")
	}
	hasBare := lo.SomeBy(filter.Lines, func(l resolution.Field) bool {
		return !l.HasType()
	})
	if hasBare && !importsFilterSchema(c.ast) {
		c.report(diagnostics.Errorf(
			def,
			"filter %s: bare lines need an import of the filter schema "+
				"(\"schemas/x/filter\")",
			typ.Name,
		))
		return typ
	}
	form := resolution.MustForm[resolution.StructForm](typ)
	form.Fields = expandFilterLines(c, &typ, &filter, form.Fields, target, fields)
	typ.Form = form
	return typ
}

// expandFilterLines returns the fields of a filter in declared line order: the tree
// fields, each typed line's field, and a field typed by its operator type for each bare
// line. It sets the type of each typed line in filter.
func expandFilterLines(
	c *analysisCtx,
	typ *resolution.Type,
	filter *resolution.Filter,
	collected []resolution.Field,
	target resolution.Type,
	fields []resolution.Field,
) []resolution.Field {
	def := filterDef(*typ)
	typed := make(map[string]resolution.Field)
	for _, f := range collected[len(treeFields):] {
		typed[f.Name] = f
	}
	expanded := slices.Clone(collected[:len(treeFields)])
	for i, line := range filter.Lines {
		if line.HasType() {
			f := typed[line.Name]
			filter.Lines[i].Type = f.Type
			expanded = append(expanded, f)
			continue
		}
		if _, ok := line.Domains["go"].Expressions.Find("match"); ok {
			c.report(diagnostics.Errorf(
				def,
				"filter %s: line %s takes an operator, so it cannot carry @go match",
				typ.Name,
				line.Name,
			))
		}
		op, ok := bareLineOperator(c, typ.Name, target, fields, line)
		if !ok {
			continue
		}
		resolveTypeRef(c, typ, &op)
		expanded = append(expanded, lineField(line, op))
	}
	return expanded
}

// filterTarget dealiases a filter's target and returns it with the fields its records
// hold.
func filterTarget(
	ref resolution.TypeRef, table *resolution.Table,
) (resolution.Type, []resolution.Field, bool) {
	target, _, ok := resolution.Dealias(ref, table)
	if !ok {
		return resolution.Type{}, nil, false
	}
	fields, ok := resolution.RecordFields(target, table)
	return target, fields, ok
}

// bareLineOperator returns the operator type a bare line expands to, chosen by the type
// of the target field it names.
func bareLineOperator(
	c *analysisCtx,
	filterName string,
	target resolution.Type,
	fields []resolution.Field,
	line resolution.Field,
) (resolution.TypeRef, bool) {
	def, ok := line.AST.(parser.IFieldDefContext)
	if !ok {
		panic(
			fmt.Sprintf("filter %s: line %s is a %T", filterName, line.Name, line.AST),
		)
	}
	report := func(format string, args ...any) (resolution.TypeRef, bool) {
		c.report(diagnostics.Errorf(
			def,
			"filter %s: "+format,
			append([]any{filterName}, args...)...,
		))
		return resolution.TypeRef{}, false
	}
	field, ok := lo.Find(fields, func(f resolution.Field) bool {
		return f.Name == line.Name
	})
	if !ok {
		return missingFieldOperator(target, line.Name, report)
	}
	ref := field.Type
	if ref.IsTypeParam() {
		return report(
			"%s.%s has the type parameter %s, which has no default; give the line a "+
				"type to make it a typed line",
			target.Name,
			field.Name,
			ref.TypeParam.Name,
		)
	}
	if ref.Name == "Array" && len(ref.TypeArgs) == 1 {
		return arrayFieldOperator(c, target, field, report)
	}
	if op, ok := fieldOperator(field, c.table); ok {
		return op, true
	}
	return report(
		"%s.%s has no operators for its type; give the line a type to make it a "+
			"typed line",
		target.Name,
		field.Name,
	)
}

// missingFieldOperator returns the operator type for a bare line that names no field of
// target, which only the retrieve key has.
func missingFieldOperator(
	target resolution.Type,
	name string,
	report func(format string, args ...any) (resolution.TypeRef, bool),
) (resolution.TypeRef, bool) {
	if key, ok := resolution.RetrieveKey(target); ok && name == "key" {
		return operator(resolution.OperatorSet, key), true
	}
	if form, ok := target.Form.(resolution.UnionForm); ok &&
		name == form.Discriminator {
		return report(
			"%s takes its %s from an unnamed enum; declare an enum and borrow it "+
				"with `union on %s <Enum>`",
			target.Name,
			name,
			name,
		)
	}
	return report(
		"%s has no field %s; give the line a type to make it a typed line",
		target.Name,
		name,
	)
}

// arrayFieldOperator returns the operator type for a bare line on an array field.
func arrayFieldOperator(
	c *analysisCtx,
	target resolution.Type,
	field resolution.Field,
	report func(format string, args ...any) (resolution.TypeRef, bool),
) (resolution.TypeRef, bool) {
	ref := field.Type
	if ref.ArraySize != nil {
		return report(
			"%s.%s is a fixed-size array, which bare lines do not support; give "+
				"the line a type to make it a typed line",
			target.Name,
			field.Name,
		)
	}
	if !isComparable(ref.TypeArgs[0], c.table) {
		return report(
			"%s.%s has elements that cannot be compared; give the line a type to "+
				"make it a typed line",
			target.Name,
			field.Name,
		)
	}
	return operator(resolution.OperatorContains, ref.TypeArgs[0]), true
}

// fieldOperator returns the operator type for a bare line on a non-array field. It
// returns false when the field's type has no operators.
func fieldOperator(
	field resolution.Field, table *resolution.Table,
) (resolution.TypeRef, bool) {
	ref := field.Type
	if _, isKey := field.Domains["key"]; isKey {
		return operator(resolution.OperatorSet, ref), true
	}
	if resolved, _, ok := resolution.Dealias(ref, table); ok {
		_, isKeyType := resolved.Domains["key"]
		_, isEnum := resolved.Form.(resolution.EnumForm)
		if isKeyType || isEnum {
			return operator(resolution.OperatorSet, ref), true
		}
	}
	base := resolution.PrimitiveBase(ref, table)
	distinct := resolution.IsDistinct(ref, table)
	switch {
	case base == "string" && !distinct:
		return resolution.TypeRef{Name: resolution.OperatorString}, true
	case base == "bool" && !distinct:
		return resolution.TypeRef{Name: resolution.OperatorBool}, true
	case base == "uuid" || base == "string" || base == "bool":
		return operator(resolution.OperatorSet, ref), true
	case resolution.IsNumberPrimitive(base):
		return operator(resolution.OperatorOrdered, ref), true
	}
	return resolution.TypeRef{}, false
}

// isComparable reports whether the generated matchers can compare ref by value.
func isComparable(ref resolution.TypeRef, table *resolution.Table) bool {
	if resolved, _, ok := resolution.Dealias(ref, table); ok {
		if _, isEnum := resolved.Form.(resolution.EnumForm); isEnum {
			return true
		}
	}
	base := resolution.PrimitiveBase(ref, table)
	return base == "string" || base == "bool" || base == "uuid" ||
		resolution.IsNumberPrimitive(base)
}

func operator(name string, arg resolution.TypeRef) resolution.TypeRef {
	return resolution.TypeRef{Name: name, TypeArgs: []resolution.TypeRef{arg}}
}

// synthesizeRetrieveTypes derives the retrieve request and response of a live schema's
// filter. A schema declares at most one filter.
func synthesizeRetrieveTypes(c *analysisCtx) {
	if _, _, inVersionFile := paths.VersionFile(c.filePath); inVersionFile {
		return
	}
	where, ok := lo.Find(
		c.ownTypes(),
		func(t resolution.Type) bool { return t.Filter != nil },
	)
	if !ok {
		return
	}
	if !validRequestOutput(c, where) {
		return
	}
	target, fields, ok := filterTarget(where.Filter.Target, c.table)
	if !ok {
		return
	}
	plural := casing.TypeSnake(pluralize.String(target.Name))
	if noun, ok := resolution.RetrieveNoun(target); ok {
		plural = strings.ReplaceAll(pluralize.String(noun), " ", "_")
	}
	words := strings.ReplaceAll(plural, "_", " ")
	// The request goes wherever the tree it carries goes, unless the filter names a
	// request output.
	domains := atRequestOutput(
		layDomains(c.fileDomains, where.Domains, "output", "omit"),
		where,
	)
	request := selectionFields(where, fields, words)
	ordering, sorted, ok := orderingTypes(c, where, target, fields, domains, words)
	if !ok {
		return
	}
	request = append(request, pageFields(c, sorted, len(ordering) > 0, words)...)
	response, records, ok := retrieveResponse(c, where, target, fields, plural, words)
	if !ok {
		return
	}
	request = append(request, includeFields(records)...)
	if request, ok = addRequestOptions(c, where, request); !ok {
		return
	}
	if !checkRetrieveOptions(c, where, request) {
		return
	}
	// The request refers to the ordering types, so they resolve first.
	created := append(slices.Clone(ordering), resolution.Type{
		Name: "RetrieveRequest",
		Form: resolution.StructForm{Fields: request},
		Domains: withDoc(domains, fmt.Sprintf(
			"is a request to retrieve %s.", words,
		)),
	}, response)
	if !addDerivedTypes(c, where, created) {
		return
	}
	filter := *where.Filter
	filter.Request = c.namespace + ".RetrieveRequest"
	filter.Response = c.namespace + "." + response.Name
	where.Filter = &filter
	replaceType(c.table, where)
}

// validRequestOutput reports whether the `@go request_output` of where, if any, holds
// one path.
func validRequestOutput(c *analysisCtx, where resolution.Type) bool {
	expr, ok := where.Domains["go"].Expressions.Find("request_output")
	if !ok ||
		(len(expr.Values) == 1 && expr.Values[0].Kind == resolution.ValueKindString) {
		return true
	}
	c.report(diagnostics.Errorf(
		filterDef(where), "filter %s: @go request_output takes one path", where.Name,
	))
	return false
}

// pageFields returns the request fields that order and page a retrieve: order when the
// target is sorted, after when it has a cursor, and limit.
func pageFields(
	c *analysisCtx, sorted, hasCursor bool, words string,
) []resolution.Field {
	var fields []resolution.Field
	if sorted {
		fields = append(fields, optionalField(
			"order",
			resolution.TypeRef{Name: c.namespace + ".Order"},
			fmt.Sprintf(
				"sorts the %s. An absent order returns them in no set order.", words,
			),
		))
	}
	if hasCursor {
		fields = append(fields, optionalField(
			"after",
			resolution.TypeRef{Name: c.namespace + ".Cursor"},
			fmt.Sprintf(
				"starts the %s strictly past this position in their order.", words,
			),
		))
	}
	return append(fields, optionalField(
		"limit",
		resolution.TypeRef{Name: "uint32"},
		fmt.Sprintf("is the most %s to return.", words),
	))
}

// includeFields returns a request field for each record field marked @include.
func includeFields(records []resolution.Field) []resolution.Field {
	var fields []resolution.Field
	for _, f := range records {
		if _, ok := f.Domains["include"]; ok {
			flag := defaultField(
				"include_"+f.Name,
				resolution.TypeRef{Name: "bool"},
				fmt.Sprintf("includes the %s of each record.", f.Name),
				resolution.ExpressionValue{Kind: resolution.ValueKindBool},
			)
			// A language that omits the field has no use for its flag.
			flag.Domains = layDomains(flag.Domains, f.Domains, "omit")
			fields = append(fields, flag)
		}
	}
	return fields
}

// addRequestOptions appends to request an option for each @request of where: an
// optional field of the type that the expression names, or a bool that is false by
// default when it names none. It reports false when an option is malformed, names an
// unknown type, or takes the name of another retrieve option.
func addRequestOptions(
	c *analysisCtx, where resolution.Type, request []resolution.Field,
) ([]resolution.Field, bool) {
	for _, expr := range where.Domains["request"].Expressions {
		typed := len(expr.Values) == 2 &&
			expr.Values[0].Kind == resolution.ValueKindIdent
		doc := lo.LastOrEmpty(expr.Values)
		if doc.Kind != resolution.ValueKindString || (len(expr.Values) != 1 && !typed) {
			c.report(diagnostics.Errorf(
				filterDef(where),
				"filter %s: @request %s takes an optional type and one doc string",
				where.Name,
				expr.Name,
			))
			return nil, false
		}
		name := casing.FieldSnake(expr.Name)
		if name == oneOption || lo.ContainsBy(request, func(f resolution.Field) bool {
			return f.Name == name
		}) {
			c.report(diagnostics.Errorf(
				filterDef(where),
				"filter %s: @request %s takes the name of another retrieve option",
				where.Name,
				expr.Name,
			))
			return nil, false
		}
		if !typed {
			request = append(request, defaultField(
				name,
				resolution.TypeRef{Name: "bool"},
				doc.StringValue,
				resolution.ExpressionValue{Kind: resolution.ValueKindBool},
			))
			continue
		}
		ref := resolution.TypeRef{Name: expr.Values[0].IdentValue}
		resolveTypeRef(c, &where, &ref)
		if _, ok := c.table.Get(ref.Name); !ok {
			c.report(diagnostics.Errorf(
				filterDef(where),
				"filter %s: @request %s names the unknown type %s",
				where.Name,
				expr.Name,
				expr.Values[0].IdentValue,
			))
			return nil, false
		}
		request = append(request, optionalField(name, ref, doc.StringValue))
	}
	return request, true
}

// checkRetrieveOptions reports whether no line of where shares a name with a request
// field or a retrieve option in any casing. A client takes lines and retrieve options
// side by side.
func checkRetrieveOptions(
	c *analysisCtx, where resolution.Type, request []resolution.Field,
) bool {
	options := append(
		lo.Map(request, func(f resolution.Field, _ int) string { return f.Name }),
		oneOption,
	)
	for _, line := range where.Filter.Lines {
		if lo.Contains(options, casing.FieldSnake(line.Name)) {
			c.report(diagnostics.Errorf(
				filterDef(where),
				"filter %s: %q is reserved for retrieve",
				where.Name,
				line.Name,
			))
			return false
		}
	}
	return true
}

// addDerivedTypes adds the types that where derives to the table, in order. It reports
// whether the schema declares none of them already.
func addDerivedTypes(
	c *analysisCtx, where resolution.Type, created []resolution.Type,
) bool {
	derived := true
	for _, t := range created {
		t.Namespace = c.namespace
		t.QualifiedName = c.namespace + "." + t.Name
		t.FilePath = c.filePath
		if _, exists := c.table.Get(t.QualifiedName); exists {
			c.report(diagnostics.Errorf(
				filterDef(where),
				"filter %s: %s derives %s, which the schema already declares",
				where.Name,
				where.Name,
				t.QualifiedName,
			))
			derived = false
			continue
		}
		resolveTypeRefs(c, &t)
		lo.Must0(c.table.Add(t))
	}
	return derived
}

// selectionFields returns the request fields that select records: where, and
// search_term when a target field is searchable.
func selectionFields(
	where resolution.Type, fields []resolution.Field, words string,
) []resolution.Field {
	request := []resolution.Field{
		optionalField(
			"where",
			resolution.TypeRef{Name: where.QualifiedName},
			fmt.Sprintf(
				"selects the %s to retrieve. An absent where selects all of them.",
				words,
			),
		),
	}
	if lo.SomeBy(fields, func(f resolution.Field) bool {
		_, ok := f.Domains["search"]
		return ok
	}) {
		request = append(request, defaultField(
			"search_term",
			resolution.TypeRef{Name: "string"},
			fmt.Sprintf(
				"keeps the %s that match the term, closest match first.", words,
			),
			resolution.ExpressionValue{Kind: resolution.ValueKindString},
		))
	}
	return request
}

// orderingTypes derives the types that order a retrieve: the cursor that `after` holds
// and, when the target marks fields `@index sorted`, the order that `order` holds and
// the enum of fields it can sort by. sorted reports whether the target marks any.
func orderingTypes(
	c *analysisCtx,
	where, target resolution.Type,
	fields []resolution.Field,
	domains map[string]resolution.Domain,
	words string,
) (types []resolution.Type, sorted, ok bool) {
	def := filterDef(where)
	sorts, err := resolution.Sorts(fields, c.table)
	if err != nil {
		c.report(diagnostics.Errorf(def, "filter %s: %v", where.Name, err))
		return nil, false, false
	}
	key, found := orderingKey(target, fields)
	if !found && len(sorts) > 0 {
		c.report(diagnostics.Errorf(
			def,
			"filter %s: %s has sorted fields but no key to order ties by",
			where.Name,
			target.Name,
		))
		return nil, false, false
	}
	// A target with no key has no position to resume after.
	if !found {
		return nil, false, true
	}
	if lo.ContainsBy(sorts, func(s resolution.Sort) bool { return s.Name == "key" }) {
		c.report(diagnostics.Errorf(
			def,
			"filter %s: %s sorts by key, which the cursor holds as its key; drop "+
				"@index sorted, since the key already orders ties",
			where.Name,
			target.Name,
		))
		return nil, false, false
	}
	singular := strings.ReplaceAll(casing.TypeSnake(target.Name), "_", " ")
	if noun, ok := resolution.RetrieveNoun(target); ok {
		singular = noun
	}
	cursor, values := cursorFields(key, sorts, singular, words)
	cursorType := resolution.Type{
		Name: "Cursor",
		Form: resolution.StructForm{Fields: cursor},
		Domains: withDoc(domains, fmt.Sprintf(
			"is a position in an order of %s: the sort value and the key of a %s.",
			words,
			singular,
		)),
	}
	if len(sorts) == 0 {
		return []resolution.Type{cursorType}, false, true
	}
	return append(
		[]resolution.Type{cursorType}, orderTypes(c, domains, values, words)...,
	), true, true
}

// cursorFields returns the fields of a retrieve cursor and the order field values, one
// for each sorted field.
func cursorFields(
	key resolution.TypeRef, sorts []resolution.Sort, singular, words string,
) ([]resolution.Field, []resolution.EnumValue) {
	cursor := make([]resolution.Field, 0, 1+len(sorts))
	cursor = append(cursor, requiredField(
		"key",
		key,
		fmt.Sprintf("is the key of the %s at the position.", singular),
	))
	values := make([]resolution.EnumValue, len(sorts))
	for i, sort := range sorts {
		path := strings.ReplaceAll(sort.Name, "_", " ")
		by := path
		if sort.Then != nil {
			by = fmt.Sprintf(
				"%s (%s), then by %s",
				path,
				strings.Join(
					lo.Map(sort.Rank, func(v resolution.EnumValue, _ int) string {
						return v.StringValue()
					}),
					", ",
				),
				strings.ReplaceAll(sort.Then.Name, "_", " "),
			)
		}
		at := fmt.Sprintf("%s of the %s at the position", path, singular)
		if sort.Fallback != nil {
			fallback := strings.ReplaceAll(sort.Fallback.Name, "_", " ")
			by += ", or by " + fallback + " where that is empty"
			at += ", or its " + fallback + " where that is empty"
		}
		values[i] = resolution.EnumValue{
			Name:  sort.Name,
			Value: sort.Name,
			Domains: map[string]resolution.Domain{"doc": docValue(fmt.Sprintf(
				"sorts the %s by %s.", words, by,
			))},
		}
		cursor = append(cursor, optionalField(
			sort.Name,
			sort.Type,
			fmt.Sprintf(
				"is the %s, when the order sorts by it.",
				at,
			),
		))
	}
	return cursor, values
}

// orderingKey returns the type of the key that orders ties in a retrieve of target, and
// false when target has no key.
func orderingKey(
	target resolution.Type, fields []resolution.Field,
) (resolution.TypeRef, bool) {
	if key, ok := resolution.RetrieveKey(target); ok {
		return key, true
	}
	keyField, found := lo.Find(fields, func(f resolution.Field) bool {
		_, ok := f.Domains["key"]
		return ok
	})
	if !found {
		return resolution.TypeRef{}, false
	}
	return keyField.Type, true
}

// orderTypes returns the enum of the fields a retrieve can sort by, with values, and
// the order that holds one of them.
func orderTypes(
	c *analysisCtx,
	domains map[string]resolution.Domain,
	values []resolution.EnumValue,
	words string,
) []resolution.Type {
	return []resolution.Type{{
		Name: "OrderField",
		Form: resolution.EnumForm{Values: values},
		Domains: withDoc(domains, fmt.Sprintf(
			"is a field that %s can be sorted by.", words,
		)),
	}, {
		Name: "Order",
		Form: resolution.StructForm{Fields: []resolution.Field{
			requiredField(
				"field",
				resolution.TypeRef{Name: c.namespace + ".OrderField"},
				"is the field to sort by. Records with equal values sort in storage order.",
			),
			defaultField(
				"descending",
				resolution.TypeRef{Name: "bool"},
				"sorts from the greatest value to the least.",
				resolution.ExpressionValue{Kind: resolution.ValueKindBool},
			),
		}},
		Domains: withDoc(domains, fmt.Sprintf("is a sort of %s.", words)),
	}}
}

// retrieveResponse derives the response and returns it with the fields of the records
// it holds. A `@response type T` on the filter replaces the target with T, and the
// response takes T's outputs.
func retrieveResponse(
	c *analysisCtx,
	where, target resolution.Type,
	fields []resolution.Field,
	plural, words string,
) (resolution.Type, []resolution.Field, bool) {
	elem := recordRef(target)
	domains := c.fileDomains
	if dom, ok := where.Domains["response"]; ok {
		def := filterDef(where)
		expr, ok := dom.Expressions.Find("type")
		if !ok || len(expr.Values) == 0 ||
			expr.Values[0].Kind != resolution.ValueKindIdent {
			c.report(diagnostics.Errorf(
				def, "filter %s: @response takes `type <Type>`", where.Name,
			))
			return resolution.Type{}, nil, false
		}
		elem = resolution.TypeRef{Name: expr.Values[0].IdentValue}
		resolveTypeRef(c, &where, &elem)
		override, ok := c.table.Get(elem.Name)
		if !ok {
			c.report(diagnostics.Errorf(
				def,
				"filter %s: unknown response type %s",
				where.Name,
				expr.Values[0].IdentValue,
			))
			return resolution.Type{}, nil, false
		}
		target = override
		elem = recordRef(override)
		if fields, ok = resolution.RecordFields(override, c.table); !ok {
			c.report(diagnostics.Errorf(
				def,
				"filter %s: the response type %s must be a struct or a union",
				where.Name,
				elem.Name,
			))
			return resolution.Type{}, nil, false
		}
		domains = layDomains(c.fileDomains, override.Domains, "output", "omit")
	}
	// The response exists only where the request does.
	domains = atRequestOutput(layDomains(domains, where.Domains, "omit"), where)
	return resolution.Type{
		Name: "RetrieveResponse",
		Form: resolution.StructForm{Fields: []resolution.Field{
			requiredField(
				plural,
				arrayOf(elem),
				fmt.Sprintf("are the %s the request selects.", words),
			),
			seqField(),
		}},
		Domains: withDoc(domains, fmt.Sprintf(
			"holds the %s a RetrieveRequest selects.", words,
		)),
	}, withVariantFields(target, fields, c.table), true
}

// seqField returns the field of a retrieve response that holds the number of the last
// commit that the retrieve reads. TypeScript reads it as a number, which holds every
// commit number that a Core reaches. A response with no seq holds none.
func seqField() resolution.Field {
	f := defaultField(
		"seq",
		resolution.TypeRef{Name: "uint64"},
		"is the number of the last commit that the retrieve reads. The response "+
			"holds each action batch with a seq at or below it.",
		resolution.ExpressionValue{Kind: resolution.ValueKindInt},
	)
	f.Domains["ts"] = resolution.Domain{
		Name: "ts",
		Expressions: resolution.Expressions{{
			Name: "type",
			Values: []resolution.ExpressionValue{{
				Kind:        resolution.ValueKindString,
				StringValue: "number",
			}},
		}},
	}
	return f
}

// recordRef returns a reference to the records of target. A generic target's table
// holds records of every type argument.
func recordRef(target resolution.Type) resolution.TypeRef {
	elem := resolution.TypeRef{Name: target.QualifiedName}
	if form, ok := target.Form.(resolution.StructForm); ok {
		for _, param := range form.TypeParams {
			if param.HasDefault() {
				break
			}
			elem.TypeArgs = append(elem.TypeArgs, resolution.TypeRef{Name: "any"})
		}
	}
	return elem
}

// withVariantFields returns fields with the payload fields of each variant of a union
// typ appended, keeping the first field of each name.
func withVariantFields(
	typ resolution.Type, fields []resolution.Field, table *resolution.Table,
) []resolution.Field {
	form, ok := typ.Form.(resolution.UnionForm)
	if !ok {
		return fields
	}
	for _, v := range form.Variants {
		payload, _, ok := resolution.Dealias(v.Type, table)
		if !ok {
			continue
		}
		fields = append(fields, resolution.UnifiedFields(payload, table)...)
	}
	return lo.UniqBy(fields, func(f resolution.Field) string { return f.Name })
}

// atRequestOutput returns domains with the Go output replaced by the filter's `@go
// request_output`, which places the request and response in another package than the
// tree.
func atRequestOutput(
	domains map[string]resolution.Domain, where resolution.Type,
) map[string]resolution.Domain {
	expr, ok := where.Domains["go"].Expressions.Find("request_output")
	if !ok {
		return domains
	}
	return layDomains(domains, map[string]resolution.Domain{"go": {
		Name:        "go",
		Expressions: resolution.Expressions{{Name: "output", Values: expr.Values}},
	}}, "output")
}

// layDomains returns file with the expressions named in names of each domain in from
// laid over it.
func layDomains(
	file, from map[string]resolution.Domain, names ...string,
) map[string]resolution.Domain {
	out := cloneDomains(file)
	for name, d := range from {
		kept := lo.Filter(d.Expressions, func(e resolution.Expression, _ int) bool {
			return lo.Contains(names, e.Name)
		})
		if len(kept) == 0 {
			continue
		}
		addDomain(out, resolution.Domain{Name: name, Expressions: kept})
	}
	return out
}

func withDoc(
	domains map[string]resolution.Domain, doc string,
) map[string]resolution.Domain {
	out := cloneDomains(domains)
	out["doc"] = docValue(doc)
	return out
}

func optionalField(name string, typ resolution.TypeRef, doc string) resolution.Field {
	f := requiredField(name, typ, doc)
	f.Optional = true
	return f
}

func defaultField(
	name string,
	typ resolution.TypeRef,
	doc string,
	value resolution.ExpressionValue,
) resolution.Field {
	f := requiredField(name, typ, doc)
	f.Default = &value
	return f
}

func requiredField(name string, typ resolution.TypeRef, doc string) resolution.Field {
	return resolution.Field{
		Name:    name,
		Type:    typ,
		Domains: map[string]resolution.Domain{"doc": docValue(doc)},
	}
}

func replaceType(table *resolution.Table, typ resolution.Type) {
	for i := range table.Types {
		if table.Types[i].QualifiedName == typ.QualifiedName {
			table.Types[i] = typ
			return
		}
	}
}
