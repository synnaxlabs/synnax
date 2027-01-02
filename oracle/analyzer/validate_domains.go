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
	"math"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/samber/lo"
	"github.com/synnaxlabs/oracle/domain/key"
	"github.com/synnaxlabs/oracle/domain/omit"
	"github.com/synnaxlabs/oracle/domain/validation"
	"github.com/synnaxlabs/oracle/paths"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/diagnostics"
	xmath "github.com/synnaxlabs/x/math"
	"github.com/synnaxlabs/x/set"
)

// generatedLangs are the language domains whose omission rules the analyzer validates.
// pb is excluded: proto messages reference schema types by name only, so omission there
// never dangles.
var generatedLangs = []string{"go", "ts", "py", "cpp"}

// validateDomainOmits enforces cross-language omission consistency over the resolved
// table:
//
//  1. A type that generates in a language must not reference a type omitted in
//     that language (@lang omit means the type does not exist there). Fields
//     with their own @lang omit or @lang type override escape the check, as do
//     references to @lang hand types, which exist hand-written. Nor may it
//     reference a type with no output in that language. A struct may extend a
//     parent absent from the language; it then declares the inherited fields. The
//     same holds for the type of a constant.
//  2. A file-level @lang output where every declared type omits the language —
//     with no hand-written anchors or actions — generates nothing and should
//     be removed.
//  3. A field that overrides an inherited field cannot omit a language the parent
//     field keeps.
func validateDomainOmits(table *resolution.Table, diag *diagnostics.Files) {
	for _, lang := range generatedLangs {
		validateOmitRefs(table, lang, diag)
	}
	validateOmitOverrides(table, diag)
}

func validateOmitRefs(
	table *resolution.Table,
	lang string,
	diag *diagnostics.Files,
) {
	for _, t := range table.Types {
		if getPath(t, lang) == "" || omit.IsSkipped(t, lang) {
			continue
		}
		check := func(ref resolution.TypeRef, context string) {
			checkOmitRef(table, lang, diag, t.Namespace, t.QualifiedName, ref, context)
		}
		switch form := t.Form.(type) {
		case resolution.UnionForm:
			if form.BorrowsEnum() {
				check(form.Enum, "its discriminator enum")
			}
			// An inline payload is a type of the table, so the loop checks it.
			for _, v := range form.Variants {
				if !v.Inline {
					check(v.Type, "variant "+v.Name)
				}
			}
		case resolution.AliasForm:
			check(form.Target, "its alias target")
		case resolution.DistinctForm:
			check(form.Base, "its base type")
		case resolution.StructForm:
			checkStructRefs(table, lang, t, form, check)
		}
	}
	for _, k := range table.Constants {
		if k.OutputPath(lang) != "" {
			checkOmitRef(
				table, lang, diag, k.Namespace, k.QualifiedName, k.Type, "its type",
			)
		}
	}
}

// checkStructRefs calls check with each type that t, a struct of form, references in
// lang and with where it does.
func checkStructRefs(
	table *resolution.Table,
	lang string,
	t resolution.Type,
	form resolution.StructForm,
	check func(ref resolution.TypeRef, context string),
) {
	// A struct with a parent absent from lang declares its inherited fields itself, so
	// only those fields must exist there.
	fields := form.Fields
	if slices.ContainsFunc(form.Extends, func(ref resolution.TypeRef) bool {
		parent, ok := ref.Resolve(table)
		return ok && omit.IsAbsent(parent, lang)
	}) {
		fields = resolution.UnifiedFields(t, table)
	} else {
		for _, ext := range form.Extends {
			check(ext, "its extends clause")
		}
	}
	for _, f := range fields {
		if fieldEscapesLang(f, lang) {
			continue
		}
		check(f.Type, "field "+f.Name)
	}
}

// checkOmitRef reports when ref or one of its type arguments resolves to a type that
// is omitted in lang or has no output there. name is the qualified name of the
// definition of namespace that holds ref, and context names where it does.
func checkOmitRef(
	table *resolution.Table,
	lang string,
	diag *diagnostics.Files,
	namespace, name string,
	ref resolution.TypeRef,
	context string,
) {
	for _, arg := range ref.TypeArgs {
		checkOmitRef(table, lang, diag, namespace, name, arg, context)
	}
	resolved, ok := ref.Resolve(table)
	if !ok {
		return
	}
	if omit.IsType(resolved, lang) {
		d := diagnostics.Errorf(
			nil,
			"%s generates for %s but %s references %s, which is omitted in %s",
			name,
			lang,
			context,
			resolved.QualifiedName,
			lang,
		)
		diag.Report(namespace+".oracle", d)
		return
	}
	if !hasOutput(resolved, lang, table) {
		d := diagnostics.Errorf(
			nil,
			"%s generates for %s but %s references %s, which has no %s output",
			name,
			lang,
			context,
			resolved.QualifiedName,
			lang,
		)
		diag.Report(namespace+".oracle", d)
	}
}

// fieldEscapesLang reports whether the field's own domain removes or replaces it in the
// language: an omit expression or a type override.
func fieldEscapesLang(f resolution.Field, lang string) bool {
	dom, ok := f.Domains[lang]
	if !ok {
		return false
	}
	for _, expr := range dom.Expressions {
		if expr.Name == "omit" || expr.Name == "type" {
			return true
		}
	}
	return false
}

// validateNoVersionTag errors on any @go version declaration: the tag is
// retired. Membership in the resource's current version file marks a type
// versioned; the versions directory is the sole authority.
func validateNoVersionTag(c *analysisCtx, types []resolution.Type) {
	if dom, ok := c.fileDomains["go"]; ok {
		if _, has := dom.Expressions.Find("version"); has {
			c.report(diagnostics.Errorf(nil,
				"%s declares the retired @go version tag; membership in the "+
					"current version file marks a type versioned",
				c.namespace,
			))
		}
	}
	for _, t := range types {
		dom, ok := t.Domains["go"]
		if !ok {
			continue
		}
		if _, has := dom.Expressions.Find("version"); has {
			c.report(diagnostics.Errorf(nil,
				"%s declares the retired @go version tag; membership in the "+
					"current version file marks a type versioned",
				t.QualifiedName,
			))
		}
	}
}

// validateImex errors on malformed @go imex declarations: the marker is per-type and
// takes no argument, `body`, `hand`, `prepare`, or `schema`. The Go imex plugin rejects
// a marked type whose version chain leaves it unversioned.
func validateImex(c *analysisCtx, types []resolution.Type) {
	if dom, ok := c.fileDomains["go"]; ok {
		if _, has := dom.Expressions.Find("imex"); has {
			c.report(diagnostics.Errorf(nil,
				"%s declares @go imex file-level; declare it per type instead",
				c.namespace,
			))
			return
		}
	}
	for _, t := range types {
		dom, ok := t.Domains["go"]
		if !ok {
			continue
		}
		expr, ok := dom.Expressions.Find("imex")
		if !ok || len(expr.Values) == 0 || len(expr.Values) == 1 &&
			slices.Contains(imexMarkers(), expr.Values[0].IdentValue) {
			continue
		}
		c.report(diagnostics.Errorf(nil,
			"%s has a malformed @go imex; the marker takes no argument, body, hand, "+
				"prepare, or schema",
			t.QualifiedName,
		))
	}
}

// imexMarkers returns the arguments that `@go imex` takes on a type.
func imexMarkers() []string {
	return []string{"body", "hand", "prepare", "schema"}
}

// validateMigrate errors on a malformed @go migrate: the marker takes no argument or
// decodes.
func validateMigrate(c *analysisCtx, types []resolution.Type) {
	for _, t := range types {
		dom, ok := t.Domains["go"]
		if !ok {
			continue
		}
		expr, ok := dom.Expressions.Find("migrate")
		if !ok || len(expr.Values) == 0 ||
			len(expr.Values) == 1 && expr.Values[0].IdentValue == "decodes" {
			continue
		}
		c.report(diagnostics.Errorf(nil,
			"%s has a malformed @go migrate; the marker takes no argument or decodes",
			t.QualifiedName,
		))
	}
}

// validateKeyTypes errors on a type-level @key outside a distinct type. Filters read
// the mark through aliases to the distinct type, so it means nothing elsewhere.
func validateKeyTypes(c *analysisCtx, types []resolution.Type) {
	for _, t := range types {
		if _, ok := t.Domains["key"]; !ok {
			continue
		}
		if _, ok := t.Form.(resolution.DistinctForm); ok {
			continue
		}
		c.report(diagnostics.Errorf(nil,
			"%s has @key, which marks only a distinct type such as Key uint32",
			t.QualifiedName,
		))
	}
}

// validateSensitive errors on a @sensitive that is not on a field, where no generator
// reads it, on one with an argument, and on the retired @ts sensitive and its
// no_sensitive form.
func validateSensitive(table *resolution.Table, diag *diagnostics.Files) {
	report := func(t resolution.Type, name, problem string) {
		diag.Report(
			t.Namespace+".oracle",
			diagnostics.Errorf(nil, "%s has %s", name, problem),
		)
	}
	refuseRetired := func(
		t resolution.Type, name string, domains map[string]resolution.Domain,
	) {
		if problem := retiredSensitive(domains["ts"]); problem != "" {
			report(t, name, problem)
		}
	}
	refuse := func(
		t resolution.Type, name string, domains map[string]resolution.Domain,
	) {
		refuseRetired(t, name, domains)
		if _, ok := domains["sensitive"]; ok {
			report(t, name, "@sensitive, which goes on the fields that hold a secret")
		}
	}
	for _, t := range table.Types {
		refuse(t, t.QualifiedName, t.Domains)
		switch form := t.Form.(type) {
		case resolution.UnionForm:
			for _, v := range form.Variants {
				refuse(t, t.QualifiedName+"."+v.Name, v.Domains)
			}
		case resolution.EnumForm:
			members := form.Values
			if len(form.Extends) > 0 || form.Narrows() {
				members = form.Declared
			}
			for _, v := range members {
				refuse(t, t.QualifiedName+"."+v.Name, v.Domains)
			}
		}
		for _, a := range t.Actions() {
			refuse(t, t.QualifiedName+"."+a.Name, a.Domains)
		}
	}
	for _, t := range ruleOwners(table) {
		form, ok := t.Form.(resolution.StructForm)
		if !ok {
			continue
		}
		for _, f := range form.Fields {
			name := t.QualifiedName + "." + f.Name
			refuseRetired(t, name, f.Domains)
			if len(f.Domains["sensitive"].Expressions) > 0 {
				report(t, name, "@sensitive, which takes no argument")
			}
		}
	}
}

// retiredSensitive names the retired mark in the @ts domain ts and the mark that
// replaces it, or returns "" when ts has none.
func retiredSensitive(ts resolution.Domain) string {
	if _, ok := ts.Expressions.Find("sensitive"); ok {
		return "the retired @ts sensitive; write @sensitive on the field"
	}
	if _, ok := ts.Expressions.Find("no_sensitive"); ok {
		return "the retired @ts no_sensitive; write -@sensitive on the field"
	}
	return ""
}

// validateDeadOutputs errors when a file declares a language output that nothing uses:
// every type omits the language, none is hand-written, and no constant uses it.
func validateDeadOutputs(c *analysisCtx, types []resolution.Type) {
	for _, lang := range generatedLangs {
		dom, ok := c.fileDomains[lang]
		if !ok {
			continue
		}
		if _, hasOutput := dom.Expressions.Find("output"); !hasOutput {
			continue
		}
		alive := slices.ContainsFunc(
			c.table.Constants, func(k resolution.Constant) bool {
				return k.FilePath == c.filePath && k.OutputPath(lang) != ""
			},
		)
		for _, t := range types {
			if omit.IsType(t, lang) {
				continue
			}
			// Generating or hand-written types both justify the output.
			alive = true
			break
		}
		if len(types) > 0 && !alive {
			d := diagnostics.Errorf(nil,
				"every type in %s omits %s; remove the @%s output declaration",
				c.namespace, lang, lang,
			)
			c.report(d)
		}
	}
}

// validateFieldOmits errors on an illegal field-level omit. A field may omit any
// generated language but Go, which has an omit for its codec (@go marshal), its wire
// form (@go wire), and its exported file (@go imex) instead. A key field may not leave
// any language, the wire, or an exported file, a field may not omit a language its type
// does not generate in, and a field must stay in at least one language.
func validateFieldOmits(c *analysisCtx, types []resolution.Type) {
	for _, t := range types {
		form, ok := t.Form.(resolution.StructForm)
		if !ok {
			continue
		}
		for _, f := range form.Fields {
			validateFieldOmit(c, t, f)
		}
	}
}

// validateFieldOmit errors on an illegal omit of field f of t, as validateFieldOmits
// describes.
func validateFieldOmit(c *analysisCtx, t resolution.Type, f resolution.Field) {
	name := t.QualifiedName + "." + f.Name
	if omit.IsField(f, "go") {
		c.report(diagnostics.Errorf(nil,
			"%s omits go; use @go marshal omit or @go wire omit instead", name,
		))
	}
	if wire := getFieldString(f, "go", "wire"); wire != "" && wire != "omit" {
		c.report(diagnostics.Errorf(nil,
			"%s has @go wire %s; the only value is omit", name, wire,
		))
	}
	isKey := key.HasKey(f)
	if isKey && getFieldString(f, "go", "wire") == "omit" {
		c.report(diagnostics.Errorf(nil,
			"%s is a key and cannot carry @go wire omit", name,
		))
	}
	if expr, ok := f.Domains["go"].Expressions.Find("imex"); ok {
		if len(expr.Values) != 1 || expr.Values[0].IdentValue != "omit" {
			c.report(diagnostics.Errorf(nil,
				"%s has a malformed @go imex; the only value on a field is omit", name,
			))
		} else if isKey {
			c.report(diagnostics.Errorf(nil,
				"%s is a key and cannot carry @go imex omit", name,
			))
		}
	}
	var generating, omitted int
	for _, lang := range fieldOmitLangs {
		generates := generatesIn(t, lang)
		if generates {
			generating++
		}
		if lang == "go" || !omit.IsField(f, lang) {
			continue
		}
		omitted++
		if isKey {
			c.report(diagnostics.Errorf(nil,
				"%s is a key and cannot omit %s", name, lang,
			))
		}
		if !generates {
			c.report(diagnostics.Errorf(nil,
				"%s omits %s, but %s does not generate in %s",
				name, lang, t.QualifiedName, lang,
			))
		}
	}
	if omitted > 0 && omitted == generating {
		c.report(diagnostics.Errorf(nil,
			"%s is omitted in every language %s generates in; remove the field",
			name, t.QualifiedName,
		))
	}
}

// fieldOmitLangs are the languages a field-level omit can name: the generated
// languages plus pb, whose messages hold the field too.
var fieldOmitLangs = append(slices.Clone(generatedLangs), "pb")

// generatesIn reports whether t generates a declaration in lang. A pb message needs a
// pb domain and a Go output, which sets its package.
func generatesIn(t resolution.Type, lang string) bool {
	if omit.IsSkipped(t, lang) {
		return false
	}
	if lang != "pb" {
		return getPath(t, lang) != ""
	}
	_, hasPB := t.Domains["pb"]
	return hasPB && getPath(t, "go") != ""
}

// validateOmitOverrides errors when a field overrides an inherited field and omits a
// language the parent field keeps. The parent would still contribute the field, so the
// omit would not take effect.
func validateOmitOverrides(table *resolution.Table, diag *diagnostics.Files) {
	for _, t := range table.Types {
		form, ok := t.Form.(resolution.StructForm)
		if !ok || len(form.Extends) == 0 {
			continue
		}
		inherited := make(map[string]resolution.Field)
		for _, ext := range form.Extends {
			parent, _, ok := resolution.Dealias(ext, table)
			if !ok {
				continue
			}
			for _, pf := range resolution.UnifiedFields(parent, table) {
				if _, seen := inherited[pf.Name]; !seen {
					inherited[pf.Name] = pf
				}
			}
		}
		for _, f := range form.Fields {
			pf, ok := inherited[f.Name]
			if !ok {
				continue
			}
			for _, lang := range fieldOmitLangs {
				if omit.IsField(f, lang) && !omit.IsField(pf, lang) {
					diag.Report(t.Namespace+".oracle", diagnostics.Errorf(nil,
						"%s.%s overrides an inherited field and cannot omit %s; "+
							"omit it on the parent field or drop it with -%s",
						t.QualifiedName, f.Name, lang, f.Name,
					))
				}
			}
		}
	}
}

func getFieldString(f resolution.Field, lang, expr string) string {
	dom, ok := f.Domains[lang]
	if !ok {
		return ""
	}
	e, ok := dom.Expressions.Find(expr)
	if !ok || len(e.Values) == 0 {
		return ""
	}
	if v := e.Values[0].StringValue; v != "" {
		return v
	}
	return e.Values[0].IdentValue
}

// hasOutput reports whether the type exists in the language at some output path. An
// enum without its own path takes the path of a struct in the same schema file.
// Built-in and version-file types have no declared path, since plugins place them.
func hasOutput(t resolution.Type, lang string, table *resolution.Table) bool {
	switch t.Form.(type) {
	case resolution.PrimitiveForm, resolution.BuiltinGenericForm:
		return true
	}
	if getPath(t, lang) != "" {
		return true
	}
	if _, _, ok := paths.VersionFile(t.FilePath); ok {
		return true
	}
	if _, ok := t.Form.(resolution.EnumForm); !ok {
		return false
	}
	return slices.ContainsFunc(table.StructTypes(), func(s resolution.Type) bool {
		return s.Namespace == t.Namespace && s.FilePath == t.FilePath &&
			getPath(s, lang) != ""
	})
}

// getPath returns the type's output path for the language, or "".
func getPath(t resolution.Type, lang string) string {
	dom, ok := t.Domains[lang]
	if !ok {
		return ""
	}
	expr, ok := dom.Expressions.Find("output")
	if !ok || len(expr.Values) == 0 {
		return ""
	}
	return expr.Values[0].StringValue
}

// ruleOwners returns the types of table and, for each action with its own payload, a
// struct type named after the action. The struct declares the action's own fields,
// extends the action's bases, and keeps the output domains of the action's type.
func ruleOwners(table *resolution.Table) []resolution.Type {
	owners := slices.Clone(table.Types)
	for _, t := range table.Types {
		for _, a := range t.Actions() {
			if a.IsAlias() {
				continue
			}
			payload := t
			payload.Name = a.Name
			payload.QualifiedName = t.QualifiedName + "." + a.Name
			payload.Domains = withoutRules(t.Domains)
			payload.Form = resolution.StructForm{
				Fields:     a.Fields[a.Inherited:],
				Extends:    a.Extends,
				TypeParams: resolution.TypeParams(t.Form),
			}
			owners = append(owners, payload)
		}
	}
	return owners
}

// withoutRules returns a copy of domains with no @<lang> validate expression.
func withoutRules(
	domains map[string]resolution.Domain,
) map[string]resolution.Domain {
	out := make(map[string]resolution.Domain, len(domains))
	for name, d := range domains {
		d.Expressions = lo.Reject(
			d.Expressions,
			func(e resolution.Expression, _ int) bool { return e.Name == "validate" },
		)
		out[name] = d
	}
	return out
}

// validateLengthRules errors on a min_length or max_length rule on a field whose type
// is not a string, bytes, or a T[] list, such as a uuid or a number. It also errors on
// a max_length rule on a list or, in a type that generates Go, on bytes, which have no
// check for it, and on a min_length rule on a list with a default, since an absent list
// must fail.
func validateLengthRules(table *resolution.Table, diag *diagnostics.Files) {
	for _, t := range ruleOwners(table) {
		form, ok := t.Form.(resolution.StructForm)
		if !ok {
			continue
		}
		for _, f := range form.Fields {
			rules := validation.Parse(f.Domains["validate"])
			if rules.MinLength == nil && rules.MaxLength == nil {
				continue
			}
			typeRef := f.Type
			if !f.HasType() {
				unified := resolution.UnifiedFields(t, table)
				if inherited, ok := lo.Find(unified, func(u resolution.Field) bool {
					return u.Name == f.Name
				}); ok {
					typeRef = inherited.Type
				}
			}
			switch base := resolution.PrimitiveBase(typeRef, table); {
			case validation.IsList(typeRef) && rules.MaxLength != nil:
				diag.Report(t.Namespace+".oracle", diagnostics.Errorf(nil,
					"%s.%s has a max_length rule, which a list cannot have",
					t.QualifiedName, f.Name,
				))
			case validation.IsList(typeRef) && *rules.MinLength < 1:
				diag.Report(t.Namespace+".oracle", diagnostics.Errorf(nil,
					"%s.%s has a min_length rule below 1, which a list cannot have",
					t.QualifiedName, f.Name,
				))
			case validation.IsList(typeRef) && f.Default != nil:
				diag.Report(t.Namespace+".oracle", diagnostics.Errorf(
					nil,
					"%s.%s has a min_length rule and a default, which a list cannot have",
					t.QualifiedName,
					f.Name,
				))
			case validation.IsList(typeRef):
			case base != "string" && base != "bytes":
				diag.Report(t.Namespace+".oracle", diagnostics.Errorf(
					nil,
					"%s.%s has a length rule, but its type is not a string, bytes, or a list",
					t.QualifiedName,
					f.Name,
				))
			case base == "bytes" && rules.MaxLength != nil && generatesIn(t, "go"):
				diag.Report(t.Namespace+".oracle", diagnostics.Errorf(nil,
					"%s.%s has a max_length rule on bytes, which Go does not check",
					t.QualifiedName, f.Name,
				))
			}
		}
	}
}

// validateCollectionRules errors on a required rule on a collection other than a T[]
// field, and on a required T[] field with a default, since an absent list must fail.
func validateCollectionRules(table *resolution.Table, diag *diagnostics.Files) {
	const notList = "only a T[] field can require a nonempty collection"
	report := func(t resolution.Type, name, problem string) {
		diag.Report(t.Namespace+".oracle", diagnostics.Errorf(nil,
			"%s has a required rule, but %s", name, problem,
		))
	}
	for _, t := range ruleOwners(table) {
		switch form := t.Form.(type) {
		case resolution.AliasForm, resolution.DistinctForm:
			ref := resolution.TypeRef{Name: t.QualifiedName}
			if _, ok := resolution.Collection(ref, table); ok &&
				validation.Parse(t.Domains["validate"]).Required {
				report(t, t.QualifiedName, notList)
			}
		case resolution.StructForm:
			// A restated field merges with the one it overrides, so check the merge.
			for _, f := range resolution.UnifiedFields(t, table) {
				_, declared := form.Field(f.Name)
				if !declared || !validation.Parse(f.Domains["validate"]).Required {
					continue
				}
				if _, ok := resolution.Collection(f.Type, table); !ok {
					continue
				}
				name := t.QualifiedName + "." + f.Name
				switch {
				case !validation.IsList(f.Type):
					report(t, name, notList)
				case f.Default != nil:
					report(t, name, "it has a default, which a required list cannot")
				}
			}
		}
	}
}

// validateFiniteRules errors on a finite rule on a field or a type that is not a float.
func validateFiniteRules(table *resolution.Table, diag *diagnostics.Files) {
	report := func(t resolution.Type, name string, ref resolution.TypeRef) {
		if base := resolution.PrimitiveBase(ref, table); base != "float32" &&
			base != "float64" {
			diag.Report(t.Namespace+".oracle", diagnostics.Errorf(nil,
				"%s has a finite rule, but its type is not a float", name,
			))
		}
	}
	for _, t := range ruleOwners(table) {
		switch form := t.Form.(type) {
		case resolution.AliasForm, resolution.DistinctForm:
			if validation.Parse(t.Domains["validate"]).Finite {
				report(t, t.QualifiedName, resolution.TypeRef{Name: t.QualifiedName})
			}
		case resolution.StructForm:
			for _, f := range resolution.OwnedFields(t, form, table) {
				if validation.Parse(f.Domains["validate"]).Finite {
					report(t, t.QualifiedName+"."+f.Name, f.Type)
				}
			}
		}
	}
}

// validateNonNilRules errors on a non_nil rule on a type, which would also refuse the
// nil key that asks the Core to mint one, and on a field that is not a UUID. It also
// errors on a required rule on an optional UUID field, which no language checks.
func validateNonNilRules(table *resolution.Table, diag *diagnostics.Files) {
	report := func(t resolution.Type, format, name string) {
		diag.Report(t.Namespace+".oracle", diagnostics.Errorf(nil, format, name))
	}
	isUUID := func(ref resolution.TypeRef) bool {
		return resolution.PrimitiveBase(ref, table) == "uuid"
	}
	const notUUID = "%s has a non_nil rule, but its type is not a UUID"
	for _, t := range ruleOwners(table) {
		switch form := t.Form.(type) {
		case resolution.AliasForm, resolution.DistinctForm:
			if validation.Parse(t.Domains["validate"]).NonNil {
				report(t, "%s has a non_nil rule, which only a field can have",
					t.QualifiedName)
			}
		case resolution.StructForm:
			for _, f := range resolution.OwnedFields(t, form, table) {
				rules := validation.Parse(f.Domains["validate"])
				name := t.QualifiedName + "." + f.Name
				switch {
				case rules.NonNil && !isUUID(f.Type):
					report(t, notUUID, name)
				case rules.Required && f.Optional && isUUID(f.Type):
					report(t, "%s is an optional UUID with a required rule, "+
						"which checks nothing: use non_nil", name)
				}
			}
		}
	}
}

// comparisonLangs are the languages whose domains can set a `validate` comparison
// rule.
var comparisonLangs = []string{"go", "ts", "py", "cpp"}

// patternLangs are the languages whose domains can set a `validate pattern` rule.
var patternLangs = []string{"go", "ts", "py"}

// validateComparisonRules errors on a `@<lang> validate` rule that is not lt <field>
// or, outside C++, pattern "<regex>", on an lt rule outside a struct field, on a
// pattern rule outside a struct field, an alias, or a distinct type, on an lt rule in a
// struct with a type parameter that has no default or whose field and compared field
// are not two required numbers of one type in the same struct, and on a pattern rule
// outside a string, with a bad regex, or with syntax that the engines read differently.
func validateComparisonRules(table *resolution.Table, diag *diagnostics.Files) {
	for _, t := range ruleOwners(table) {
		var problems []string
		for _, lang := range comparisonLangs {
			if _, set := t.Domains[lang].Expressions.Find("validate"); set {
				problems = append(problems, typeComparisonProblems(t, lang, table)...)
			}
			if form, ok := t.Form.(resolution.StructForm); ok {
				problems = append(
					problems,
					structComparisonProblems(t, form, lang, table)...,
				)
			}
		}
		for _, p := range problems {
			diag.Report(t.Namespace+".oracle", diagnostics.Errorf(nil, "%s", p))
		}
	}
}

// typeComparisonProblems returns the problems of the @<lang> validate rule on the type
// t. Only a pattern rule on an alias or a distinct type is valid.
func typeComparisonProblems(
	t resolution.Type,
	lang string,
	table *resolution.Table,
) []string {
	switch t.Form.(type) {
	case resolution.AliasForm, resolution.DistinctForm:
		if m := validation.Matches(t.Domains, lang); m != nil &&
			slices.Contains(patternLangs, lang) {
			ref := resolution.TypeRef{Name: t.QualifiedName}
			return matchProblems(t.QualifiedName, t.Domains, ref, lang, *m, table)
		}
	}
	return []string{fmt.Sprintf(
		"%s has a @%s validate rule, but only a struct field can have one",
		t.QualifiedName, lang,
	)}
}

// structComparisonProblems returns the problems of the @<lang> validate rules on the
// fields of t.
func structComparisonProblems(
	t resolution.Type,
	form resolution.StructForm,
	lang string,
	table *resolution.Table,
) []string {
	var problems []string
	// A struct whose type parameters all have defaults emits as a concrete type, so its
	// fields compare at those defaults.
	fields, _ := resolution.RecordFields(t, table)
	for _, f := range fields {
		name := t.QualifiedName + "." + f.Name
		_, declared := form.Field(f.Name)
		if m := validation.Matches(f.Domains, lang); m != nil &&
			slices.Contains(patternLangs, lang) {
			switch {
			case len(form.TypeParams) > 0:
				problems = append(problems, fmt.Sprintf(
					"%s has a pattern rule, but %s is generic", name, t.QualifiedName,
				))
			case declared:
				problems = append(
					problems,
					matchProblems(name, f.Domains, f.Type, lang, *m, table)...,
				)
			}
			continue
		}
		if slices.Contains(patternLangs, lang) && declared &&
			len(form.TypeParams) > 0 &&
			(validation.FieldMatches(f, table, lang) != nil ||
				itemMatches(f, table, lang) != nil) {
			problems = append(problems, fmt.Sprintf(
				"%s has a pattern rule from its type, but %s is generic",
				name, t.QualifiedName,
			))
		}
		lt := validation.LessThan(f.Domains, lang)
		if lt == nil {
			if _, set := f.Domains[lang].Expressions.Find("validate"); set && declared {
				supported := "only lt <field> is supported"
				if slices.Contains(patternLangs, lang) {
					supported = `only lt <field> and pattern "<regex>" are supported`
				}
				problems = append(problems, fmt.Sprintf(
					"%s has a @%s validate rule, but %s", name, lang, supported,
				))
			}
			continue
		}
		if len(resolution.NonDefaultedTypeParams(form.TypeParams)) > 0 {
			problems = append(problems, fmt.Sprintf(
				"%s has an lt rule, but %s is generic", name, t.QualifiedName,
			))
			continue
		}
		if p := lessThanProblem(t, f, fields, lt.Field, table); p != "" {
			problems = append(problems, p)
		}
	}
	return problems
}

// lessThanProblem returns the problem of the rule that field f of t is less than the
// field named less, or an empty string when the rule holds. fields are the fields of t.
func lessThanProblem(
	t resolution.Type,
	f resolution.Field,
	fields []resolution.Field,
	less string,
	table *resolution.Table,
) string {
	prefix := t.QualifiedName + "." + f.Name + " is less than " + less + ", but "
	other, ok := lo.Find(fields, func(o resolution.Field) bool {
		return o.Name == less
	})
	switch {
	case less == f.Name:
		return prefix + "a field cannot be less than itself"
	case !ok:
		return fmt.Sprintf("%s%s has no field %s", prefix, t.QualifiedName, less)
	case !isRequiredNumber(f, table) || !isRequiredNumber(other, table):
		return prefix + "both must be required numbers"
	case typeName(f.Type, table) != typeName(other.Type, table):
		return prefix + "the two have different types"
	}
	return ""
}

// itemMatches returns the pattern rule for lang that the item type of a list,
// fixed-size array, or map field sets, or nil.
func itemMatches(
	f resolution.Field,
	table *resolution.Table,
	lang string,
) *validation.Match {
	c, ok := resolution.Collection(f.Type, table)
	if !ok || len(c.TypeArgs) == 0 {
		return nil
	}
	item := c.TypeArgs[len(c.TypeArgs)-1]
	return validation.TypeMatches(validation.TypeChain(item, table), lang)
}

const patternArgsProblem = ` has a pattern rule, but it takes a "regex" and an ` +
	`optional "message"`

// matchProblems returns the problems of the pattern rule m that the lang domain of
// domains sets on the field or type named name, whose type is ref.
func matchProblems(
	name string,
	domains map[string]resolution.Domain,
	ref resolution.TypeRef,
	lang string,
	m validation.Match,
	table *resolution.Table,
) []string {
	if resolution.PrimitiveBase(ref, table) != "string" {
		return []string{name + " has a pattern rule, but only a string can"}
	}
	expr, _ := domains[lang].Expressions.Find("validate")
	for _, v := range expr.Values[1:] {
		if v.Kind != resolution.ValueKindString {
			return []string{name + patternArgsProblem}
		}
	}
	if m.Pattern == "" || len(expr.Values) > 3 {
		return []string{name + patternArgsProblem}
	}
	if _, err := regexp.Compile(m.Pattern); err != nil {
		return []string{
			fmt.Sprintf("%s has a pattern rule that is not valid: %v", name, err),
		}
	}
	if lang == "go" {
		return nil
	}
	// A hand-written Zod schema skips the string rules of a generated one.
	if lang == "ts" && slices.ContainsFunc(
		validation.TypeChain(ref, table),
		func(t resolution.Type) bool { return omit.IsSkipped(t, "ts") },
	) {
		return []string{
			name + " has a @ts pattern rule, but its schema is hand-written",
		}
	}
	if syntax := patternSyntax(m.Pattern, true); syntax != "" {
		return []string{fmt.Sprintf(
			"%s has a pattern rule with %s, which Go, JavaScript, and Rust do not "+
				"all read the same way",
			name, syntax,
		)}
	}
	return nil
}

func isRequiredNumber(f resolution.Field, table *resolution.Table) bool {
	return !f.Optional &&
		resolution.IsNumberPrimitive(resolution.PrimitiveBase(f.Type, table))
}

// typeName returns the name of the type that ref stands for once its aliases resolve.
func typeName(ref resolution.TypeRef, table *resolution.Table) string {
	for visited := set.New[string](); !visited.Contains(ref.Name); {
		visited.Add(ref.Name)
		t, ok := ref.Resolve(table)
		if !ok {
			break
		}
		alias, isAlias := t.Form.(resolution.AliasForm)
		if !isAlias {
			return t.QualifiedName
		}
		ref = alias.Target
	}
	return ref.Name
}

// validatePatternRules errors on a @validate pattern that is malformed or not on a
// string, on a field or a type that would carry both a @validate and a @<lang> validate
// pattern, and on a field or a type that sets a pattern rule when its type chain
// already sets one of the same kind.
func validatePatternRules(table *resolution.Table, diag *diagnostics.Files) {
	for _, t := range ruleOwners(table) {
		report := func(p string) {
			diag.Report(t.Namespace+".oracle", diagnostics.Errorf(nil, "%s", p))
		}
		check := func(
			name string,
			domains map[string]resolution.Domain,
			ref resolution.TypeRef,
			chain []resolution.Type,
		) {
			for _, p := range patternProblems(name, domains, ref, chain, table) {
				report(p)
			}
		}
		switch form := t.Form.(type) {
		case resolution.AliasForm, resolution.DistinctForm:
			ref := resolution.TypeRef{Name: t.QualifiedName}
			chain := validation.TypeChain(ref, table)
			if len(chain) > 0 {
				check(t.QualifiedName, t.Domains, ref, chain[1:])
			}
		case resolution.StructForm:
			for _, f := range resolution.OwnedFields(t, form, table) {
				name := t.QualifiedName + "." + f.Name
				check(name, f.Domains, f.Type, validation.TypeChain(f.Type, table))
			}
		}
	}
}

// patternProblems returns the problems of the pattern rules in domains, set on the
// field or type name of type ref, whose type chain is chain.
func patternProblems(
	name string,
	domains map[string]resolution.Domain,
	ref resolution.TypeRef,
	chain []resolution.Type,
	table *resolution.Table,
) []string {
	problems := portablePatternProblems(name, domains, ref, table)
	own := hasPattern(domains)
	typePattern := validation.TypeRules(chain).Pattern != nil
	if own && typePattern {
		problems = append(
			problems,
			name+" has a pattern rule, but its type already sets one",
		)
	}
	for _, lang := range patternLangs {
		ownLang := validation.Matches(domains, lang) != nil
		typeLang := validation.TypeMatches(chain, lang) != nil
		if (ownLang && (own || typePattern)) || (own && typeLang) {
			problems = append(problems, fmt.Sprintf(
				"%s has both a @validate and a @%s validate pattern rule",
				name, lang,
			))
		}
		if ownLang && typeLang {
			problems = append(
				problems,
				name+" has a pattern rule, but its type already sets one",
			)
		}
	}
	return problems
}

// validateRuleRanges errors on a field or a type whose merged rules no value can
// satisfy, and on a length rule on a type that is not a string. It reports where a rule
// first empties the range, so a field or type without rules of its own never reports.
// It does not check the type arguments of a generic struct used as a field type.
func validateRuleRanges(table *resolution.Table, diag *diagnostics.Files) {
	for _, t := range ruleOwners(table) {
		switch form := t.Form.(type) {
		case resolution.AliasForm, resolution.DistinctForm:
			own := validation.Parse(t.Domains["validate"])
			if validation.IsEmpty(own) {
				continue
			}
			ref := resolution.TypeRef{Name: t.QualifiedName}
			if (own.MinLength != nil || own.MaxLength != nil) &&
				resolution.PrimitiveBase(ref, table) != "string" {
				diag.Report(t.Namespace+".oracle", diagnostics.Errorf(nil,
					"%s has a length rule, but its type is not a string",
					t.QualifiedName,
				))
			}
			chain := validation.TypeChain(ref, table)
			if len(chain) > 0 &&
				emptiesRange(own, validation.TypeRules(chain[1:])) {
				diag.Report(t.Namespace+".oracle", diagnostics.Errorf(nil,
					"%s has rules that no value can satisfy",
					t.QualifiedName,
				))
			}
		case resolution.StructForm:
			for _, f := range resolution.OwnedFields(t, form, table) {
				own := validation.Parse(f.Domains["validate"])
				inherited := validation.TypeRules(validation.TypeChain(f.Type, table))
				if emptiesRange(own, inherited) {
					diag.Report(t.Namespace+".oracle", diagnostics.Errorf(nil,
						"%s.%s has rules that no value can satisfy",
						t.QualifiedName, f.Name,
					))
				}
			}
		}
	}
}

// validateRestatedRules errors on a field that restates a parent field and loosens one
// of its rules. Where Go embeds the parent it checks both rules, and elsewhere every
// language checks the merged rules, so only a tighter rule means the same in both.
func validateRestatedRules(table *resolution.Table, diag *diagnostics.Files) {
	check := func(t resolution.Type, extends []resolution.TypeRef, fields []resolution.Field) {
		parents := resolution.InheritedFields(extends, table)
		for _, f := range fields {
			pf, ok := parents[f.Name]
			if !ok {
				continue
			}
			if rule := loosenedRule(
				validation.Parse(pf.Domains["validate"]),
				validation.Parse(f.Domains["validate"]),
			); rule != "" {
				diag.Report(t.Namespace+".oracle", diagnostics.Errorf(nil,
					"%s.%s restates the %s rule of its parent with a looser or "+
						"other value. A restated rule can only tighten.",
					t.QualifiedName, f.Name, rule,
				))
			}
		}
	}
	for _, t := range ruleOwners(table) {
		switch form := t.Form.(type) {
		case resolution.StructForm:
			check(t, form.Extends, form.Fields)
		case resolution.UnionForm:
			for _, v := range form.Variants {
				payload, ok := v.Type.Resolve(table)
				if !v.Inline || !ok {
					continue
				}
				pform := resolution.MustForm[resolution.StructForm](payload)
				check(t, slices.Concat(form.Extends, pform.Extends), pform.Fields)
			}
		}
	}
}

// loosenedRule returns the name of the first rule that own states with a value that
// does not tighten parent's value of the same rule, or "" when there is none.
func loosenedRule(parent, own *validation.Rules) string {
	lower := func(p, o *validation.Number) bool {
		return p != nil && o != nil && o.Compare(*p) < 0
	}
	upper := func(p, o *validation.Number) bool {
		return p != nil && o != nil && o.Compare(*p) > 0
	}
	longer := func(p, o *int64) bool { return p != nil && o != nil && *o > *p }
	shorter := func(p, o *int64) bool { return p != nil && o != nil && *o < *p }
	switch {
	case lower(parent.Min, own.Min):
		return "min"
	case lower(parent.GT, own.GT):
		return "gt"
	case upper(parent.Max, own.Max):
		return "max"
	case shorter(parent.MinLength, own.MinLength):
		return "min_length"
	case longer(parent.MaxLength, own.MaxLength):
		return "max_length"
	case longer(parent.MaxBytes, own.MaxBytes):
		return "max_bytes"
	case parent.MultipleOf != nil && own.MultipleOf != nil &&
		!multipleOf(*own.MultipleOf, *parent.MultipleOf):
		return "multiple_of"
	case parent.Pattern != nil && own.Pattern != nil && *parent.Pattern != *own.Pattern:
		return "pattern"
	}
	return ""
}

// multipleOf reports whether step is a whole multiple of base, so that a value on step
// is also on base.
func multipleOf(step, base validation.Number) bool {
	if step.IsInt && base.IsInt {
		return base.Int != 0 && step.Int%base.Int == 0
	}
	return step.Compare(base) == 0
}

// emptiesRange reports whether own rules empty the range that inherited rules leave.
func emptiesRange(own, inherited *validation.Rules) bool {
	return !validation.IsEmpty(own) && !isEmptyRange(inherited) &&
		isEmptyRange(validation.Merge(own, inherited))
}

// isEmptyRange reports whether a lower bound of rules exceeds its upper bound.
func isEmptyRange(rules *validation.Rules) bool {
	if rules.Max != nil {
		if rules.Min != nil && rules.Min.Compare(*rules.Max) > 0 {
			return true
		}
		if rules.GT != nil && rules.GT.Compare(*rules.Max) >= 0 {
			return true
		}
	}
	return rules.MinLength != nil && rules.MaxLength != nil &&
		*rules.MinLength > *rules.MaxLength
}

func hasPattern(domains map[string]resolution.Domain) bool {
	return validation.Parse(domains["validate"]).Pattern != nil
}

// portablePatternProblems returns the problems of the @validate pattern in domains on
// the field or type named name, whose type is ref.
func portablePatternProblems(
	name string,
	domains map[string]resolution.Domain,
	ref resolution.TypeRef,
	table *resolution.Table,
) []string {
	expr, ok := domains["validate"].Expressions.Find("pattern")
	if !ok {
		return nil
	}
	if resolution.PrimitiveBase(ref, table) != "string" {
		return []string{name + " has a pattern rule, but only a string can"}
	}
	if len(expr.Values) == 0 || len(expr.Values) > 2 ||
		expr.Values[0].StringValue == "" ||
		lo.SomeBy(expr.Values, func(v resolution.ExpressionValue) bool {
			return v.Kind != resolution.ValueKindString
		}) {
		return []string{name + patternArgsProblem}
	}
	pattern := expr.Values[0].StringValue
	if _, err := regexp.Compile(pattern); err != nil {
		return []string{
			fmt.Sprintf("%s has a pattern rule that is not valid: %v", name, err),
		}
	}
	syntax := patternSyntax(pattern, false)
	if syntax == "" {
		return nil
	}
	return []string{fmt.Sprintf(
		"%s has a pattern rule with %s, which Go, JavaScript, Rust, and C++ do "+
			"not all read the same way",
		name, syntax,
	)}
}

// patternEscapes are the characters that every engine reads the same way after a
// backslash. A class also takes \-.
const patternEscapes = `\^$.|?*+()[]{}/tnrfv`

// unicodeCategories are the general categories that a language pattern can name in
// \p{...} or \P{...}. Go has no Cn and no Cs in a string, and its C holds neither.
var unicodeCategories = set.New(
	"L", "Lu", "Ll", "Lt", "Lm", "Lo", "M", "Mn", "Mc", "Me", "N", "Nd", "Nl", "No",
	"P", "Pc", "Pd", "Ps", "Pe", "Pi", "Pf", "Po", "S", "Sm", "Sc", "Sk", "So",
	"Z", "Zs", "Zl", "Zp", "Cc", "Cf", "Co",
)

// repeatPrefix matches a counted repeat at the start of a string. JavaScript in u mode
// refuses any other brace.
var repeatPrefix = regexp.MustCompile(`^\{[0-9]+(,[0-9]*)?\}`)

// patternSyntax returns the first syntax in pattern that RE2, JavaScript in u mode, and
// the Rust regex crate do not all read the same way, or "" if there is none. Unless
// unicode is true, it also refuses non-ASCII text, a negated class, and \p, since C++
// matches bytes.
func patternSyntax(pattern string, unicode bool) string {
	s := patternScanner{unicode: unicode}
	for i := 0; i < len(pattern); {
		size, syntax := s.next(pattern[i:])
		if syntax != "" {
			return syntax
		}
		i += size
	}
	return ""
}

// patternScanner reads a pattern one item at a time for patternSyntax.
type patternScanner struct {
	unicode bool
	inClass bool
	// classEscape is true after a \p{...} or \P{...} in a class.
	classEscape bool
	// repeatable is true after an item that a repeat can follow.
	repeatable bool
}

// next returns the length of the item at the start of rest, or the syntax that the
// engines do not all read the same way.
func (s *patternScanner) next(rest string) (int, string) {
	r, size := utf8.DecodeRuneInString(rest)
	switch {
	case r >= utf8.RuneSelf && !s.unicode:
		return 0, rest[:size]
	case s.inClass:
		return s.classItem(rest, r, size)
	case r == '\\':
		if size = escapeSize(rest, false, s.unicode); size == 0 {
			return 0, rest[:min(2, len(rest))]
		}
	case r == '[':
		if strings.HasPrefix(rest, "[^") {
			if !s.unicode {
				return 0, "[^"
			}
			size++
		}
		if strings.HasPrefix(rest[size:], "]") {
			return 0, rest[:size+1]
		}
		s.inClass, s.repeatable = true, false
		return size, ""
	case strings.ContainsRune("*+?{", r):
		return s.repeat(rest)
	case strings.HasPrefix(rest, "(?"):
		if !strings.HasPrefix(rest, "(?:") {
			return 0, rest[:min(3, len(rest))]
		}
		s.repeatable = false
		return 3, ""
	case strings.ContainsRune(".]}", r):
		return 0, rest[:1]
	}
	s.repeatable = !strings.ContainsRune("(^$|", r)
	return size, ""
}

// classItem is next inside a class. Rust reads [ as a nested class and &&, --, and ~~
// as set operations. Go reads a - after a class escape as a literal, which JavaScript
// and Rust refuse.
func (s *patternScanner) classItem(rest string, r rune, size int) (int, string) {
	afterEscape := s.classEscape
	s.classEscape = false
	switch {
	case r == '\\':
		if size = escapeSize(rest, true, s.unicode); size == 0 {
			return 0, rest[:min(2, len(rest))]
		}
		s.classEscape = size > 2
	case r == ']':
		s.inClass, s.repeatable = false, true
	case r == '[':
		if len(rest) > 1 && strings.IndexByte(":.=", rest[1]) >= 0 {
			return 0, rest[:2]
		}
		return 0, "["
	case strings.HasPrefix(rest, "&&") || strings.HasPrefix(rest, "~~") ||
		strings.HasPrefix(rest, "--"):
		return 0, rest[:2]
	case r == '-' && afterEscape && !strings.HasPrefix(rest[1:], "]"):
		return 0, rest[:min(3, len(rest))]
	}
	return size, ""
}

// repeat returns the length of the repeat at the start of rest, with its lazy ?, or the
// repeat when nothing it can follow comes before it.
func (s *patternScanner) repeat(rest string) (int, string) {
	size := 1
	if rest[0] == '{' {
		if size = len(repeatPrefix.FindString(rest)); size == 0 {
			return 0, "{"
		}
	}
	if !s.repeatable {
		return 0, rest[:size]
	}
	if strings.HasPrefix(rest[size:], "?") {
		size++
	}
	s.repeatable = false
	return size, ""
}

// escapeSize returns the length of the escape at the start of rest, or 0 when the
// engines do not all read it the same way.
func escapeSize(rest string, inClass, unicode bool) int {
	if len(rest) < 2 {
		return 0
	}
	c := rest[1]
	if strings.IndexByte(patternEscapes, c) >= 0 || (inClass && c == '-') {
		return 2
	}
	end := strings.IndexByte(rest, '}')
	if unicode && (c == 'p' || c == 'P') && strings.HasPrefix(rest[2:], "{") &&
		end > 0 && unicodeCategories.Contains(rest[3:end]) {
		return end + 1
	}
	return 0
}

// validateByteRules errors on a max_bytes rule on a field or a type that is not a
// string.
func validateByteRules(table *resolution.Table, diag *diagnostics.Files) {
	report := func(t resolution.Type, name string, ref resolution.TypeRef) {
		if resolution.PrimitiveBase(ref, table) != "string" {
			diag.Report(t.Namespace+".oracle", diagnostics.Errorf(nil,
				"%s has a max_bytes rule, but its type is not a string", name,
			))
		}
	}
	for _, t := range ruleOwners(table) {
		switch form := t.Form.(type) {
		case resolution.AliasForm, resolution.DistinctForm:
			if validation.Parse(t.Domains["validate"]).MaxBytes != nil {
				report(t, t.QualifiedName, resolution.TypeRef{Name: t.QualifiedName})
			}
		case resolution.StructForm:
			for _, f := range resolution.OwnedFields(t, form, table) {
				if validation.Parse(f.Domains["validate"]).MaxBytes != nil {
					report(t, t.QualifiedName+"."+f.Name, f.Type)
				}
			}
		}
	}
}

// validateUniqueRules errors on a unique rule outside a T[] struct field, and on one
// whose key is not a required scalar field of the item struct.
func validateUniqueRules(table *resolution.Table, diag *diagnostics.Files) {
	for _, t := range ruleOwners(table) {
		switch form := t.Form.(type) {
		case resolution.AliasForm, resolution.DistinctForm:
			if len(validation.Parse(t.Domains["validate"]).Unique) > 0 {
				diag.Report(t.Namespace+".oracle", diagnostics.Errorf(nil,
					"%s has a unique rule, but only a T[] field can have one",
					t.QualifiedName,
				))
			}
		case resolution.StructForm:
			for _, f := range resolution.OwnedFields(t, form, table) {
				for _, key := range validation.Parse(f.Domains["validate"]).Unique {
					if problem := uniqueProblem(f, key, table); problem != "" {
						diag.Report(t.Namespace+".oracle", diagnostics.Errorf(
							nil,
							"%s.%s has a unique rule, but %s",
							t.QualifiedName,
							f.Name,
							problem,
						))
					}
				}
			}
		}
	}
}

// validateIncreasingRules errors on an increasing rule outside a T[] field, on a bare
// one whose items are not numbers, and on one whose key is not a required number field
// of the item struct.
func validateIncreasingRules(table *resolution.Table, diag *diagnostics.Files) {
	for _, t := range ruleOwners(table) {
		form, ok := t.Form.(resolution.StructForm)
		if !ok {
			if validation.Parse(t.Domains["validate"]).Increasing != nil {
				diag.Report(t.Namespace+".oracle", diagnostics.Errorf(nil,
					"%s has an increasing rule, but only a T[] field can have one",
					t.QualifiedName,
				))
			}
			continue
		}
		for _, f := range resolution.OwnedFields(t, form, table) {
			key := validation.Parse(f.Domains["validate"]).Increasing
			if key == nil {
				continue
			}
			if problem := increasingProblem(f, *key, table); problem != "" {
				diag.Report(t.Namespace+".oracle", diagnostics.Errorf(nil,
					"%s.%s has an increasing rule, but %s",
					t.QualifiedName, f.Name, problem,
				))
			}
		}
	}
}

// increasingProblem returns why the increasing rule with key cannot apply to f, or ""
// when it can.
func increasingProblem(f resolution.Field, key string, table *resolution.Table) string {
	if !validation.IsList(f.Type) || len(f.Type.TypeArgs) == 0 {
		return "only a T[] field can have one"
	}
	elem := f.Type.TypeArgs[0]
	if key == "" {
		if !resolution.IsNumberPrimitive(resolution.PrimitiveBase(elem, table)) {
			return "its items are not numbers, so it must name a field of the item"
		}
		if handInTS(elem, table) {
			return "its items are a hand-written TypeScript type"
		}
		return ""
	}
	item, ok := elem.Resolve(table)
	if !ok {
		return "its items are not structs"
	}
	if _, ok := item.Form.(resolution.StructForm); !ok {
		return "its items are not structs"
	}
	field, ok := lo.Find(
		resolution.UnifiedFields(item, table),
		func(u resolution.Field) bool { return u.Name == key },
	)
	if !ok {
		return fmt.Sprintf("%s has no field %s", item.QualifiedName, key)
	}
	if field.Optional ||
		!resolution.IsNumberPrimitive(resolution.PrimitiveBase(field.Type, table)) {
		return fmt.Sprintf("its key %s is not a required number field", key)
	}
	if handInTS(field.Type, table) {
		return fmt.Sprintf("its key %s has a hand-written TypeScript type", key)
	}
	return ""
}

// handInTS reports whether ref or a type it aliases is hand-written in TypeScript,
// such as telem.TimeStamp, whose values are class instances that do not compare.
func handInTS(ref resolution.TypeRef, table *resolution.Table) bool {
	for {
		t, ok := ref.Resolve(table)
		if !ok {
			return false
		}
		if omit.IsHand(t, "ts") {
			return true
		}
		switch form := t.Form.(type) {
		case resolution.AliasForm:
			ref = form.Target
		case resolution.DistinctForm:
			ref = form.Base
		default:
			return false
		}
	}
}

// uniqueProblem returns why the unique rule with key cannot apply to f, or "" when it
// can.
func uniqueProblem(f resolution.Field, key string, table *resolution.Table) string {
	if !validation.IsList(f.Type) || len(f.Type.TypeArgs) == 0 {
		return "only a T[] field can have one"
	}
	if key == "" || strings.Contains(key, ".") {
		return "its key must name one field of the item, not a path"
	}
	item, ok := f.Type.TypeArgs[0].Resolve(table)
	if !ok {
		return "its items are not structs"
	}
	if _, ok := item.Form.(resolution.StructForm); !ok {
		return "its items are not structs"
	}
	field, ok := lo.Find(
		resolution.UnifiedFields(item, table),
		func(u resolution.Field) bool {
			return u.Name == key
		},
	)
	if !ok {
		return fmt.Sprintf("%s has no field %s", item.QualifiedName, key)
	}
	if field.Optional || !isScalar(field.Type, table) {
		return fmt.Sprintf("its key %s is not a required scalar field", key)
	}
	return ""
}

// isScalar reports whether a value of ref compares by value in every language: a
// string, number, bool, or UUID, or an enum.
func isScalar(ref resolution.TypeRef, table *resolution.Table) bool {
	switch base := resolution.PrimitiveBase(ref, table); {
	case resolution.IsStringPrimitive(base), resolution.IsNumberPrimitive(base),
		base == "bool", base == "uuid":
		return true
	}
	resolved, _, ok := resolution.Dealias(ref, table)
	if !ok {
		return false
	}
	_, isEnum := resolved.Form.(resolution.EnumForm)
	return isEnum
}

// validateMultipleOfRules errors on a multiple_of rule on a field or a type that is not
// a number, on a float, on a step that is not positive, that is not a whole number, or
// that does not fit the type, and on a step where the type chain sets one.
func validateMultipleOfRules(table *resolution.Table, diag *diagnostics.Files) {
	report := func(
		t resolution.Type,
		name string,
		ref resolution.TypeRef,
		chain []resolution.Type,
		step *validation.Number,
	) {
		if problem := multipleOfProblem(ref, chain, step, table); problem != "" {
			diag.Report(t.Namespace+".oracle", diagnostics.Errorf(nil,
				"%s has a multiple_of rule, but %s", name, problem,
			))
		}
	}
	for _, t := range ruleOwners(table) {
		switch form := t.Form.(type) {
		case resolution.AliasForm, resolution.DistinctForm:
			ref := resolution.TypeRef{Name: t.QualifiedName}
			if step := validation.Parse(t.Domains["validate"]).MultipleOf; step != nil {
				chain := validation.TypeChain(ref, table)
				if len(chain) > 0 {
					chain = chain[1:]
				}
				report(t, t.QualifiedName, ref, chain, step)
			}
		case resolution.StructForm:
			for _, f := range resolution.OwnedFields(t, form, table) {
				step := validation.Parse(f.Domains["validate"]).MultipleOf
				if step != nil {
					chain := validation.TypeChain(f.Type, table)
					report(t, t.QualifiedName+"."+f.Name, f.Type, chain, step)
				}
			}
		}
	}
}

// multipleOfProblem returns why the multiple_of rule with step cannot apply to a value
// of ref whose type chain is chain, or "" when it can.
func multipleOfProblem(
	ref resolution.TypeRef,
	chain []resolution.Type,
	step *validation.Number,
	table *resolution.Table,
) string {
	base := resolution.PrimitiveBase(ref, table)
	switch {
	case !resolution.IsNumberPrimitive(base):
		return "its type is not a number"
	case step.Compare(validation.Number{IsInt: true}) <= 0:
		return "its step is not positive"
	case validation.TypeRules(chain).MultipleOf != nil:
		return "its type already sets one"
	case base == "float32" || base == "float64":
		return "its type is a float, which has no exact multiple"
	case !step.IsInt:
		return "its step is not a whole number"
	}
	if limit, ok := integerMax[base]; ok {
		if u, err := xmath.Narrow[uint64](step.Int); err != nil || u > limit {
			return "its step does not fit in a " + base
		}
	}
	return ""
}

// integerMax is the largest value of each integer primitive.
var integerMax = map[string]uint64{
	"int8":   math.MaxInt8,
	"int16":  math.MaxInt16,
	"int32":  math.MaxInt32,
	"int64":  math.MaxInt64,
	"uint8":  math.MaxUint8,
	"uint12": 1<<12 - 1,
	"uint16": math.MaxUint16,
	"uint20": 1<<20 - 1,
	"uint32": math.MaxUint32,
	"uint64": math.MaxUint64,
}

// holdsInteger reports whether the integer primitive base can hold v.
func holdsInteger(base string, v int64) bool {
	if v < 0 {
		// The range of a signed integer goes one further below zero than above it.
		return !strings.HasPrefix(base, "u") &&
			xmath.MustNarrow[uint64](-(v+1)) <= integerMax[base]
	}
	return xmath.MustNarrow[uint64](v) <= integerMax[base]
}

// validateUnitRules errors on a @validate value written with a unit, such as 1s or 1Hz,
// on a field or a type that is not the unit's telem type.
func validateUnitRules(table *resolution.Table, diag *diagnostics.Files) {
	report := func(t resolution.Type, name string, ref resolution.TypeRef, d resolution.Domain) {
		for _, expr := range d.Expressions {
			for _, v := range expr.Values {
				if v.UnitLiteral == "" {
					continue
				}
				u := unitOf(v.UnitLiteral)
				if isTelemType(ref, table, u.typ) {
					continue
				}
				diag.Report(t.Namespace+".oracle", diagnostics.Errorf(nil,
					"%s has a %s rule of %s, but its type is not telem.%s. "+
						"Write the value without a unit.",
					name, expr.Name, v.UnitLiteral, u.typ,
				))
			}
		}
	}
	for _, t := range ruleOwners(table) {
		switch form := t.Form.(type) {
		case resolution.AliasForm, resolution.DistinctForm:
			report(
				t,
				t.QualifiedName,
				resolution.TypeRef{Name: t.QualifiedName},
				t.Domains["validate"],
			)
		case resolution.StructForm:
			for _, f := range resolution.OwnedFields(t, form, table) {
				report(t, t.QualifiedName+"."+f.Name, f.Type, f.Domains["validate"])
			}
		}
	}
}

// validateSamplesPerReadRules errors on a malformed max_samples_per_read rule, on one
// outside a struct, and on one whose named fields do not exist or have the wrong types.
func validateSamplesPerReadRules(table *resolution.Table, diag *diagnostics.Files) {
	report := func(t resolution.Type, name, problem string) {
		diag.Report(t.Namespace+".oracle", diagnostics.Errorf(nil,
			"%s has a max_samples_per_read rule, but %s", name, problem,
		))
	}
	for _, t := range table.Types {
		form, isStruct := t.Form.(resolution.StructForm)
		if isStruct {
			for _, f := range form.Fields {
				if _, set := f.Domains["validate"].Expressions.Find(
					validation.MaxSamplesPerReadRule,
				); set {
					report(t, t.QualifiedName+"."+f.Name, "only a struct can have one")
				}
			}
		}
		rule, err := validation.ParseSamplesPerRead(t.Domains)
		if err != nil {
			report(t, t.QualifiedName, err.Error())
			continue
		}
		if rule == nil {
			continue
		}
		if !isStruct {
			report(t, t.QualifiedName, "only a struct can have one")
			continue
		}
		if len(resolution.NonDefaultedTypeParams(form.TypeParams)) > 0 {
			report(t, t.QualifiedName, "it has a type parameter with no default")
			continue
		}
		if problem := samplesPerReadProblem(t, *rule, table); problem != "" {
			report(t, t.QualifiedName, problem)
		}
	}
}

// validateAtMostRules errors on a malformed lte rule, on one outside a struct field,
// and
// on one whose fields are not two required floating-point numbers of the same type with
// defaults.
func validateAtMostRules(table *resolution.Table, diag *diagnostics.Files) {
	for _, t := range table.Types {
		report := func(name, problem string) {
			diag.Report(t.Namespace+".oracle", diagnostics.Errorf(nil,
				"%s has an lte rule, but %s", name, problem,
			))
		}
		if _, set := t.Domains["validate"].Expressions.Find(
			validation.AtMostRule,
		); set {
			report(t.QualifiedName, "only a struct field can have one")
		}
		form, isStruct := t.Form.(resolution.StructForm)
		if !isStruct {
			continue
		}
		fields, _ := resolution.RecordFields(t, table)
		for _, f := range fields {
			name := t.QualifiedName + "." + f.Name
			bound, err := validation.ParseAtMost(f.Domains)
			if err != nil {
				report(name, err.Error())
				continue
			}
			if bound == "" {
				continue
			}
			if len(resolution.NonDefaultedTypeParams(form.TypeParams)) > 0 {
				report(name, t.QualifiedName+" is generic")
				continue
			}
			other, ok := lo.Find(fields, func(o resolution.Field) bool {
				return o.Name == bound
			})
			switch {
			case bound == f.Name:
				report(name, "a field cannot bound itself")
			case !ok:
				report(name, fmt.Sprintf("%s has no field %s", t.QualifiedName, bound))
			case !isRequiredNumber(f, table) || !isRequiredNumber(other, table):
				report(name, "both fields must be required numbers")
			case typeName(f.Type, table) != typeName(other.Type, table):
				report(name, "the two fields have different types")
			case !isFloat(f, table):
				report(name, "both fields must be floating-point numbers")
			case f.Default == nil || other.Default == nil:
				report(name, "both fields must have a default")
			}
		}
	}
}

// isFloat reports whether the type of f is a floating-point number.
func isFloat(f resolution.Field, table *resolution.Table) bool {
	base := resolution.PrimitiveBase(f.Type, table)
	return base == "float32" || base == "float64"
}

// samplesPerReadProblem returns why rule cannot apply to the struct t, or "" when it
// can.
func samplesPerReadProblem(
	t resolution.Type,
	rule validation.SamplesPerRead,
	table *resolution.Table,
) string {
	fields := lo.KeyBy(
		resolution.UnifiedFields(t, table),
		func(f resolution.Field) string { return f.Name },
	)
	for _, name := range []string{rule.SampleRate, rule.StreamRate} {
		f, ok := fields[name]
		if !ok {
			return fmt.Sprintf("%s has no field %s", t.QualifiedName, name)
		}
		if f.Optional ||
			!resolution.IsNumberPrimitive(resolution.PrimitiveBase(f.Type, table)) {
			return fmt.Sprintf("its rate %s is not a required number field", name)
		}
	}
	items, ok := fields[rule.Items]
	if !ok {
		return fmt.Sprintf("%s has no field %s", t.QualifiedName, rule.Items)
	}
	if items.Optional || !validation.IsList(items.Type) ||
		len(items.Type.TypeArgs) == 0 {
		return fmt.Sprintf("its items %s are not a required T[] field", rule.Items)
	}
	if rule.Flag == "" {
		return ""
	}
	item, _, ok := resolution.Dealias(items.Type.TypeArgs[0], table)
	if !ok {
		return fmt.Sprintf("the items of %s are not structs or unions", rule.Items)
	}
	var shapes [][]resolution.Field
	switch form := item.Form.(type) {
	case resolution.StructForm:
		shapes = [][]resolution.Field{resolution.UnifiedFields(item, table)}
	case resolution.UnionForm:
		for _, v := range form.Variants {
			shapes = append(shapes, resolution.UnifiedVariantFields(item, v, table))
		}
	default:
		return fmt.Sprintf("the items of %s are not structs or unions", rule.Items)
	}
	for _, shape := range shapes {
		flag, ok := lo.Find(
			shape,
			func(f resolution.Field) bool { return f.Name == rule.Flag },
		)
		if !ok || flag.Optional ||
			resolution.PrimitiveBase(flag.Type, table) != "bool" {
			return fmt.Sprintf(
				"%s does not give each item a required bool field %s",
				item.QualifiedName, rule.Flag,
			)
		}
	}
	return ""
}
