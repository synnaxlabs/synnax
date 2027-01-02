// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package matcher lists the field matchers of a retrieved type, so that go/query, which
// generates them, and go/filter, which calls them, agree on their names.
package matcher

import (
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/oracle/domain/key"
	refdomain "github.com/synnaxlabs/oracle/domain/ref"
	plugindomain "github.com/synnaxlabs/oracle/plugin/domain"
	"github.com/synnaxlabs/oracle/plugin/go/internal/naming"
	"github.com/synnaxlabs/oracle/plugin/go/internal/typemap"
	gotypes "github.com/synnaxlabs/oracle/plugin/go/types"
	"github.com/synnaxlabs/oracle/plugin/resolver"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/pluralize"
	"github.com/synnaxlabs/x/set"
)

// Kind is the signature of a matcher.
type Kind int

const (
	// Variadic matches a field equal to any of the values: MatchNames(vals ...string).
	Variadic Kind = iota
	// Single matches a field equal to one value: MatchInternal(v bool).
	Single
	// Element matches a slice field that holds a value: MatchTag(v string).
	Element
)

// Scalar reports whether a matcher of kind k takes one value.
func (k Kind) Scalar() bool { return k != Variadic }

// Matcher is one field matcher.
type Matcher struct {
	// Field is the field that the matcher reads.
	Field resolution.Field
	// Func is the name of the matcher function.
	Func string
	// Access is the selector that reads the field from an entry, as Access returns it.
	Access string
	// Kind is the signature of the matcher function.
	Kind Kind
	// Optional is true when the field can be absent. A matcher then matches only the
	// entries that hold a value, and MatchHas matches by presence.
	Optional bool
	// Pointer is true when an absent field is a nil pointer, so a matcher dereferences
	// the field to read its value.
	Pointer bool
}

// HasFunc returns the name of the matcher that selects entries by whether they hold
// the field, which an optional field has.
func (m Matcher) HasFunc() string { return "MatchHas" + naming.GetFieldName(m.Field) }

// Value returns the expression that reads the value of the field from the entry e.
func (m Matcher) Value() string {
	if m.Pointer {
		return "*e." + m.Access
	}
	return "e." + m.Access
}

// Guard returns the condition, joined by &&, that an entry holds the field before
// Value reads it. It is empty when Value reads every entry.
func (m Matcher) Guard() string {
	if m.Pointer {
		return "e." + m.Access + " != nil && "
	}
	return ""
}

// List returns the matchers of typ in field order: one for each field with @filter or
// named by a bare line of a filter over typ. A @key field has none, since MatchKeys
// matches it.
func List(typ resolution.Type, table *resolution.Table) ([]Matcher, error) {
	bare := bareLines(typ, table)
	var out []Matcher
	fields, _ := resolution.RecordFields(typ, table)
	for _, f := range fields {
		filtered := plugindomain.HasDomainFromField(f, "filter")
		if _, isKey := f.Domains["key"]; isKey {
			if filtered {
				return nil, errors.Newf(
					"%s: @filter on the @key field %s duplicates MatchKeys",
					typ.QualifiedName,
					f.Name,
				)
			}
			continue
		}
		if !filtered && !bare.Contains(f.Name) {
			continue
		}
		access, ok := Access(typ, f, table)
		if !ok {
			return nil, errors.Newf(
				"%s: a variant drops field %s, so no matcher can read it",
				typ.QualifiedName,
				f.Name,
			)
		}
		m := newMatcher(f, table)
		m.Access = access
		m.Optional = f.Optional
		m.Pointer = f.Optional && !typemap.Nilable(f.Type, table)
		out = append(out, m)
	}
	funcs := set.New(lo.Map(out, func(m Matcher, _ int) string { return m.Func })...)
	for _, m := range out {
		if m.Optional && funcs.Contains(m.HasFunc()) {
			return nil, errors.Newf(
				"%s: the matcher %s of field %s clashes with the presence matcher of "+
					"the optional field %s",
				typ.QualifiedName,
				m.HasFunc(),
				lo.Must(lo.Find(out, func(o Matcher) bool {
					return o.Func == m.HasFunc()
				})).Field.Name,
				m.Field.Name,
			)
		}
	}
	return out, nil
}

// Access returns the selector that reads field f from an entry of typ: Name on a
// struct, and a generated method such as Base().Name or Type() on a union. It returns
// false for a union field that no generated method reads.
func Access(
	typ resolution.Type,
	f resolution.Field,
	table *resolution.Table,
) (string, bool) {
	form, ok := typ.Form.(resolution.UnionForm)
	if !ok {
		return gotypes.FieldSelector(typ, f, table), true
	}
	if f.Name == form.Discriminator {
		method, ok := naming.UnionTagMethod(form)
		return method + "()", ok
	}
	ref, ok := resolver.SharedBase(form, "go", table)
	if !ok {
		return "", false
	}
	base, _, ok := resolution.Dealias(ref, table)
	if ok && lo.ContainsBy(
		resolution.UnifiedFields(base, table),
		func(bf resolution.Field) bool { return bf.Name == f.Name },
	) {
		return "Base()." + gotypes.FieldSelector(base, f, table), true
	}
	return "", false
}

// bareLines returns the names of the bare lines of every filter over typ.
func bareLines(typ resolution.Type, table *resolution.Table) set.Set[string] {
	names := make(set.Set[string])
	for _, t := range table.Types {
		if t.Filter == nil {
			continue
		}
		target, _, ok := resolution.Dealias(t.Filter.Target, table)
		if !ok || target.QualifiedName != typ.QualifiedName {
			continue
		}
		for _, line := range t.Filter.Lines {
			if !line.HasType() {
				names.Add(line.Name)
			}
		}
	}
	return names
}

func newMatcher(f resolution.Field, table *resolution.Table) Matcher {
	goName := naming.GetFieldName(f)
	isArray := f.Type.Name == "Array" && len(f.Type.TypeArgs) == 1
	switch {
	case refdomain.Declares(f):
		return Matcher{Field: f, Func: RefFunc(goName, isArray), Kind: Variadic}
	case key.ResolvePrimitive(f.Type, table) == "bool":
		return Matcher{Field: f, Func: "Match" + goName, Kind: Single}
	case isArray:
		return Matcher{Field: f, Func: "Match" + Singular(goName), Kind: Element}
	case plugindomain.HasExprFromField(f, "filter", "scalar"):
		return Matcher{Field: f, Func: "Match" + goName, Kind: Single}
	}
	return Matcher{Field: f, Func: "Match" + Plural(goName), Kind: Variadic}
}

// RefFunc returns the name of the matcher of the @ref field goName, which matches the
// entries that hold any of a set of targets.
func RefFunc(goName string, slice bool) string {
	if slice {
		goName = Singular(goName)
	}
	return "Match" + Plural(goName)
}

// Plural returns the plural form of a name. A name that is already plural
// ("Properties") gets "List" appended, so the two forms stay distinct.
func Plural(name string) string {
	plural := pluralize.String(name)
	if plural == name {
		return name + "List"
	}
	return plural
}

// Singular returns a best-effort singular form of a plural noun ("Integrations" to
// "Integration"). It returns a name that matches no plural rule unchanged.
func Singular(name string) string {
	switch {
	case strings.HasSuffix(name, "ies") && len(name) > 3:
		return name[:len(name)-3] + "y"
	case strings.HasSuffix(name, "ches"),
		strings.HasSuffix(name, "shes"),
		strings.HasSuffix(name, "xes"),
		strings.HasSuffix(name, "ses"):
		return name[:len(name)-2]
	case strings.HasSuffix(name, "s") && !strings.HasSuffix(name, "ss") && len(name) > 1:
		return name[:len(name)-1]
	}
	return name
}
