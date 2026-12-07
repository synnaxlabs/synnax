// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package versions

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/synnaxlabs/oracle/resolution"
)

// Decl is one version-file declaration to render: a full declaration, or an
// alias line when Alias is set.
type Decl struct {
	Type  resolution.Type
	Alias *Alias
}

// RenderOptions configures version-file rendering.
type RenderOptions struct {
	// Imports are the file's import paths, one line each.
	Imports []string
	// KeepExpression reports whether a domain expression is rendered. Nil
	// keeps everything.
	KeepExpression func(domain string, expr resolution.Expression) bool
	// Qualifier rewrites a reference's namespace qualifier. Returning ""
	// renders the name bare. Nil leaves qualifiers untouched.
	Qualifier func(ns string) string
	// Resolve looks up a referenced type by resolved name. Required to render
	// inline union variants, whose synthetic payload structs re-inline.
	Resolve func(name string) (resolution.Type, bool)
	// ExtraTypeLines returns extra domain-expression lines appended to the
	// named declaration's domain body. Nil appends nothing.
	ExtraTypeLines func(typeName string) []string
	// ExtraFieldLines returns extra domain-expression lines appended to the
	// named field's domain body. Nil appends nothing.
	ExtraFieldLines func(typeName, fieldName string) []string
	// ExtraValueLines returns extra domain-expression lines appended to the
	// named enum value's domain body. Nil appends nothing.
	ExtraValueLines func(typeName, valueName string) []string
	// ExtraVariantLines returns extra domain-expression lines appended to the
	// named union variant's domain body. Nil appends nothing.
	ExtraVariantLines func(typeName, variantName string) []string
	// ExtraBodyBlocks returns verbatim multi-line blocks (live-owned action
	// definitions) rendered inside the named struct's body, between its fields
	// and its domains. Nil renders nothing.
	ExtraBodyBlocks func(typeName string) []string
}

// Render renders declarations into version-file source text. The output is
// structurally canonical but not byte-canonical: callers run the formatter
// over it for canonical bytes.
func Render(decls []Decl, opts RenderOptions) string {
	r := renderer{opts: opts}
	imports := append([]string(nil), opts.Imports...)
	sort.Strings(imports)
	for _, imp := range imports {
		r.linef(`import %q`, imp)
	}
	if len(imports) > 0 {
		r.line("")
	}
	for i, d := range decls {
		if i > 0 {
			r.line("")
		}
		if d.Alias != nil {
			r.linef("%s = v%d.%s", d.Type.Name, d.Alias.Version, d.Alias.Name)
			continue
		}
		r.renderType(d.Type)
	}
	return r.b.String()
}

type renderer struct {
	b      strings.Builder
	opts   RenderOptions
	indent int
}

func (r *renderer) line(s string) {
	if s != "" {
		r.b.WriteString(strings.Repeat("    ", r.indent))
		r.b.WriteString(s)
	}
	r.b.WriteByte('\n')
}

func (r *renderer) linef(format string, args ...any) {
	r.line(fmt.Sprintf(format, args...))
}

func (r *renderer) renderType(t resolution.Type) {
	if t.Filter != nil {
		r.renderFilter(t, *t.Filter)
		return
	}
	switch f := t.Form.(type) {
	case resolution.StructForm:
		r.renderStruct(t, f)
	case resolution.EnumForm:
		r.renderEnum(t, f)
	case resolution.UnionForm:
		r.renderUnion(t, f)
	case resolution.DistinctForm:
		r.renderDistinct(t, f)
	case resolution.AliasForm:
		r.renderAlias(t, f)
	}
}

// extraTypeLines returns the caller-injected extra lines for a declaration.
func (r *renderer) extraTypeLines(typeName string) []string {
	if r.opts.ExtraTypeLines == nil {
		return nil
	}
	return r.opts.ExtraTypeLines(typeName)
}

// extraFieldLines returns the caller-injected extra lines for a field.
func (r *renderer) extraFieldLines(typeName, fieldName string) []string {
	if r.opts.ExtraFieldLines == nil {
		return nil
	}
	return r.opts.ExtraFieldLines(typeName, fieldName)
}

// extraValueLines returns the caller-injected extra lines for an enum value.
func (r *renderer) extraValueLines(typeName, valueName string) []string {
	if r.opts.ExtraValueLines == nil {
		return nil
	}
	return r.opts.ExtraValueLines(typeName, valueName)
}

// extraVariantLines returns the caller-injected extra lines for a union variant.
func (r *renderer) extraVariantLines(typeName, variantName string) []string {
	if r.opts.ExtraVariantLines == nil {
		return nil
	}
	return r.opts.ExtraVariantLines(typeName, variantName)
}

func (r *renderer) renderStruct(t resolution.Type, f resolution.StructForm) {
	head := t.Name + " struct" + r.params(f.TypeParams)
	if len(f.Extends) > 0 {
		head += " extends " + r.refList(f.Extends)
	}
	r.line(head + " {")
	r.indent++
	r.renderOmissions(f.OmittedFields)
	for _, field := range f.Fields {
		r.renderField(t.Name, "", field)
	}
	r.renderExtraBodyBlocks(t.Name)
	r.renderDomains(t.Domains, r.extraTypeLines(t.Name))
	r.indent--
	r.line("}")
}

// renderExtraBodyBlocks splices the live-owned blocks of typeName into its body.
func (r *renderer) renderExtraBodyBlocks(typeName string) {
	if r.opts.ExtraBodyBlocks == nil {
		return
	}
	for _, block := range r.opts.ExtraBodyBlocks(typeName) {
		r.line("")
		// Blocks splice verbatim; the caller's formatter pass re-indents.
		for line := range strings.SplitSeq(block, "\n") {
			r.line(strings.TrimRight(line, " \t"))
		}
	}
}

// renderFilter renders a filter definition from its lines, not from the struct it
// expands into.
func (r *renderer) renderFilter(t resolution.Type, f resolution.Filter) {
	// Analysis fills in the defaulted type arguments of a generic target, but the
	// grammar takes only a plain reference.
	target := resolution.TypeRef{Name: f.Target.Name}
	r.line(t.Name + " filter " + r.ref(target) + " {")
	r.indent++
	for _, l := range f.Lines {
		head := l.Name
		if l.HasType() {
			head += " " + r.ref(l.Type)
		}
		r.renderMember(head, append(
			r.keptExpressions(l.Domains),
			r.extraFieldLines(t.Name, l.Name)...,
		))
	}
	r.renderDomains(t.Domains, r.extraTypeLines(t.Name))
	r.indent--
	r.line("}")
}

// renderMember renders a member's head line, with a domain body when exprs is not
// empty.
func (r *renderer) renderMember(head string, exprs []string) {
	if len(exprs) == 0 {
		r.line(head)
		return
	}
	r.line(head + " {")
	r.indent++
	for _, e := range exprs {
		r.line(e)
	}
	r.indent--
	r.line("}")
}

// renderOmissions writes the `-name` lines that drop inherited fields.
func (r *renderer) renderOmissions(names []string) {
	for _, name := range names {
		r.line("-" + name)
	}
}

// renderField renders one field. keyPrefix scopes the extra-line lookup: struct fields
// pass "", inline union variant fields pass "<variant>." so two variants declaring the
// same field name keep their own annotations.
func (r *renderer) renderField(typeName, keyPrefix string, f resolution.Field) {
	head := f.Name + " " + r.ref(f.Type)
	if f.Optional {
		head += "?"
	}
	if f.Default != nil {
		head += " = " + r.value(*f.Default)
	}
	r.renderMember(head, append(
		r.keptExpressions(f.Domains),
		r.extraFieldLines(typeName, keyPrefix+f.Name)...,
	))
}

func (r *renderer) renderEnum(t resolution.Type, f resolution.EnumForm) {
	head := t.Name + " enum"
	values := f.Values
	if f.Narrows() {
		head += " of " + r.ref(f.Superset)
		if f.Exclusion {
			head += " omit"
		}
		values = f.Declared
	}
	if len(f.Extends) > 0 {
		head += " extends " + r.refList(f.Extends)
		values = f.Declared
	}
	r.line(head + " {")
	r.indent++
	for _, v := range values {
		line := v.Name
		switch {
		case f.Narrows():
		case f.IsIntEnum:
			line += " = " + strconv.FormatInt(v.IntValue(), 10)
		default:
			line += " = " + strconv.Quote(v.StringValue())
		}
		exprs := append(
			r.keptExpressions(v.Domains), r.extraValueLines(t.Name, v.Name)...,
		)
		if len(exprs) == 0 {
			r.line(line)
			continue
		}
		r.line(line + " {")
		r.indent++
		for _, e := range exprs {
			r.line(e)
		}
		r.indent--
		r.line("}")
	}
	r.renderDomains(t.Domains, r.extraTypeLines(t.Name))
	r.indent--
	r.line("}")
}

func (r *renderer) renderUnion(t resolution.Type, f resolution.UnionForm) {
	head := t.Name + " union on " + f.Discriminator
	if f.BorrowsEnum() {
		head += " " + r.ref(f.Enum)
	}
	variants := f.Variants
	if bases := append(slices.Clone(f.Extends), f.Included...); len(bases) > 0 {
		head += " extends " + r.refList(bases)
		if len(f.Included) > 0 {
			variants = f.Declared
		}
	}
	r.line(head + " {")
	r.indent++
	for _, v := range variants {
		r.renderVariant(t.Name, v)
	}
	r.renderExtraBodyBlocks(t.Name)
	r.renderDomains(t.Domains, r.extraTypeLines(t.Name))
	r.indent--
	r.line("}")
}

// renderVariant renders one union variant: inline payloads re-inline their
// synthetic struct's fields; named payloads reference their type. Either form
// carries a domain body when variant domains survive filtering.
func (r *renderer) renderVariant(typeName string, v resolution.UnionVariant) {
	exprs := append(
		r.keptExpressions(v.Domains),
		r.extraVariantLines(typeName, v.Name)...,
	)
	if sf, ok := r.inlineStruct(v); ok {
		r.renderInlineVariant(typeName, v.Name, sf, exprs)
		return
	}
	head := v.Name + " " + r.ref(v.Type)
	if len(exprs) == 0 {
		r.line(head)
		return
	}
	r.line(head + " {")
	r.indent++
	for _, e := range exprs {
		r.line(e)
	}
	r.indent--
	r.line("}")
}

// inlineStruct returns the synthetic struct of an inline variant.
func (r *renderer) inlineStruct(
	v resolution.UnionVariant,
) (resolution.StructForm, bool) {
	if !v.Inline || r.opts.Resolve == nil {
		return resolution.StructForm{}, false
	}
	t, ok := r.opts.Resolve(v.Type.Name)
	if !ok {
		return resolution.StructForm{}, false
	}
	sf, ok := t.Form.(resolution.StructForm)
	return sf, ok
}

func (r *renderer) renderInlineVariant(
	typeName, variant string, sf resolution.StructForm, exprs []string,
) {
	head := variant
	if len(sf.Extends) > 0 {
		head += " extends " + r.refList(sf.Extends)
	}
	r.line(head + " {")
	r.indent++
	r.renderOmissions(sf.OmittedFields)
	for _, field := range sf.Fields {
		r.renderField(typeName, variant+".", field)
	}
	if len(exprs) > 0 {
		r.line("")
		for _, e := range exprs {
			r.line(e)
		}
	}
	r.indent--
	r.line("}")
}

func (r *renderer) renderDistinct(t resolution.Type, f resolution.DistinctForm) {
	head := t.Name + r.params(f.TypeParams) + " " + r.ref(f.Base)
	r.renderWithBody(head, t.Domains, r.extraTypeLines(t.Name))
}

func (r *renderer) renderAlias(t resolution.Type, f resolution.AliasForm) {
	head := t.Name + r.params(f.TypeParams) + " = " + r.ref(f.Target)
	r.renderWithBody(head, t.Domains, r.extraTypeLines(t.Name))
}

// renderWithBody renders a single-line declaration, appending a domain body
// when any domain expressions survive filtering or extra lines exist.
func (r *renderer) renderWithBody(
	head string, domains map[string]resolution.Domain, extra []string,
) {
	exprs := append(keptDomainExpressions(domains, r.opts.KeepExpression, r), extra...)
	if len(exprs) == 0 {
		r.line(head)
		return
	}
	r.line(head + " {")
	r.indent++
	for _, e := range exprs {
		r.line(e)
	}
	r.indent--
	r.line("}")
}

func (r *renderer) renderDomains(
	domains map[string]resolution.Domain, extra []string,
) {
	exprs := append(keptDomainExpressions(domains, r.opts.KeepExpression, r), extra...)
	if len(exprs) == 0 {
		return
	}
	r.line("")
	for _, e := range exprs {
		r.line(e)
	}
}

func (r *renderer) keptExpressions(
	domains map[string]resolution.Domain,
) []string {
	return keptDomainExpressions(domains, r.opts.KeepExpression, r)
}

// keptDomainExpressions renders each surviving domain expression as one
// "@domain expr values" line, in sorted domain order for determinism.
func keptDomainExpressions(
	domains map[string]resolution.Domain,
	keep func(string, resolution.Expression) bool,
	r *renderer,
) []string {
	names := make([]string, 0, len(domains))
	for name := range domains {
		names = append(names, name)
	}
	sort.Strings(names)
	var lines []string
	for _, name := range names {
		dom := domains[name]
		if len(dom.Expressions) == 0 {
			if keep == nil || keep(name, resolution.Expression{}) {
				lines = append(lines, "@"+name)
			}
			continue
		}
		for _, expr := range dom.Expressions {
			if keep != nil && !keep(name, expr) {
				continue
			}
			parts := []string{"@" + name}
			if expr.Name != "" {
				parts = append(parts, expr.Name)
			}
			for _, v := range expr.Values {
				parts = append(parts, r.value(v))
			}
			lines = append(lines, strings.Join(parts, " "))
		}
	}
	return lines
}

func (r *renderer) value(v resolution.ExpressionValue) string {
	switch v.Kind {
	case resolution.ValueKindString:
		// A triple-quoted string is trimmed and dedented on parse, so only text that
		// survives that keeps the triple form.
		s := v.StringValue
		if strings.Contains(s, "\n") && strings.TrimSpace(s) == s &&
			!strings.Contains(s, `"""`) {
			return `"""` + s + `"""`
		}
		return strconv.Quote(s)
	case resolution.ValueKindInt:
		if v.UnitLiteral != "" {
			return v.UnitLiteral
		}
		return strconv.FormatInt(v.IntValue, 10)
	case resolution.ValueKindFloat:
		if v.UnitLiteral != "" {
			return v.UnitLiteral
		}
		// The schema grammar has no exponent form, so 'f' keeps tiny magnitudes
		// like 0.000006 parseable where 'g' would emit 6e-06.
		s := strconv.FormatFloat(v.FloatValue, 'f', -1, 64)
		if !strings.Contains(s, ".") {
			s += ".0"
		}
		return s
	case resolution.ValueKindBool:
		return strconv.FormatBool(v.BoolValue)
	case resolution.ValueKindIdent:
		return r.qualify(v.IdentValue)
	case resolution.ValueKindArray:
		parts := make([]string, len(v.Elements))
		for i, e := range v.Elements {
			parts[i] = r.value(e)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case resolution.ValueKindStruct:
		parts := make([]string, len(v.Fields))
		for i, f := range v.Fields {
			parts[i] = f.Name + " = " + r.value(f.Value)
		}
		return "{" + strings.Join(parts, ", ") + "}"
	default:
		return ""
	}
}

func (r *renderer) params(params []resolution.TypeParam) string {
	if len(params) == 0 {
		return ""
	}
	parts := make([]string, len(params))
	for i, p := range params {
		s := p.Name
		if p.Optional {
			s += "?"
		}
		if p.Constraint != nil {
			s += " extends " + r.ref(*p.Constraint)
		}
		if p.Default != nil {
			s += " = " + r.ref(*p.Default)
		}
		parts[i] = s
	}
	return "<" + strings.Join(parts, ", ") + ">"
}

func (r *renderer) refList(refs []resolution.TypeRef) string {
	parts := make([]string, len(refs))
	for i, ref := range refs {
		parts[i] = r.ref(ref)
	}
	return strings.Join(parts, ", ")
}

func (r *renderer) ref(ref resolution.TypeRef) string {
	if ref.TypeParam != nil {
		return ref.TypeParam.Name
	}
	if ref.Name == "Array" && len(ref.TypeArgs) == 1 {
		var size string
		if ref.ArraySize != nil {
			size = strconv.FormatInt(*ref.ArraySize, 10)
		}
		return r.ref(ref.TypeArgs[0]) + "[" + size + "]"
	}
	if ref.Name == "Map" && len(ref.TypeArgs) == 2 {
		return "map<" + r.ref(ref.TypeArgs[0]) + ", " + r.ref(ref.TypeArgs[1]) + ">"
	}
	name := r.qualify(ref.Name)
	if len(ref.TypeArgs) == 0 {
		return name
	}
	args := make([]string, len(ref.TypeArgs))
	for i, a := range ref.TypeArgs {
		args[i] = r.ref(a)
	}
	return name + "<" + strings.Join(args, ", ") + ">"
}

// qualify rewrites a possibly-qualified name's namespace through the
// Qualifier option.
func (r *renderer) qualify(name string) string {
	if r.opts.Qualifier == nil {
		return name
	}
	prefix, rest, found := strings.Cut(name, ".")
	if !found {
		return name
	}
	ns := r.opts.Qualifier(prefix)
	if ns == "" {
		return rest
	}
	return ns + "." + rest
}
