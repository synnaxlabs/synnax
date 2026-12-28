// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package group extracts @group domain data: the record types that can sit in a group.
// A record marks the field that holds its group with @group. scope names the scope of
// the groups that can hold the record, and pinned says that the top parent of the group
// must be the record's holder, or none when the record has no holder. namespaced says
// that the names of the records and the groups in one group are unique. tiered says
// that a group of the scope can sit directly under a project.
package group

import (
	"cmp"
	"slices"

	"github.com/synnaxlabs/oracle/domain/key"
	"github.com/synnaxlabs/oracle/paths"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// Data is the @group data of a schema set.
type Data struct {
	// Record is the group record that the marked fields hold the key of.
	Record resolution.Type
	// Enum is the enum of resource types, the type of the group record's scope field.
	Enum resolution.Type
	// Members holds the record types that can sit in a group, ordered by value.
	Members []Member
}

// Member is a record type that can sit in a group.
type Member struct {
	// Type is the resource type of the record.
	Type resolution.EnumValue
	// Scope is the scope of the groups that can hold the record.
	Scope resolution.EnumValue
	// Pinned is true when the top parent of the group must be the record's holder.
	Pinned bool
	// Namespaced is true when the names of the records and the groups in one group are
	// unique.
	Namespaced bool
	// Tiered is true when a group of the scope can sit directly under a project.
	Tiered bool
	// Record is the record type, and Field is its field that holds its group.
	Record resolution.Type
	Field  resolution.Field
}

// Extract returns the @group data of table, or nil when no field carries @group. A type
// in a version file is skipped. It returns an error when a marked field does not hold
// the key of one group record, when a record or scope is not a member of the group
// record's scope enum, or when two fields mark the same resource type.
func Extract(table *resolution.Table) (*Data, error) {
	var (
		data   *Data
		marked = make(set.Set[string])
	)
	for _, typ := range table.StructTypes() {
		if _, _, ok := paths.VersionFile(typ.FilePath); ok {
			continue
		}
		// An extending type inherits the field, so only the declaring type counts.
		for _, f := range resolution.MustForm[resolution.StructForm](typ).Fields {
			domain, ok := f.Domains["group"]
			if !ok {
				continue
			}
			if data == nil {
				d, err := newData(f, table)
				if err != nil {
					return nil, errors.Wrapf(err, "%s.%s", typ.QualifiedName, f.Name)
				}
				data = &d
			}
			m, err := newMember(typ, f, domain, *data, table)
			if err == nil && marked.Contains(m.Type.StringValue()) {
				err = errors.Newf(
					"@group marks resource type %s a second time",
					m.Type.StringValue(),
				)
			}
			if err != nil {
				return nil, errors.Wrapf(err, "%s.%s", typ.QualifiedName, f.Name)
			}
			marked.Add(m.Type.StringValue())
			data.Members = append(data.Members, m)
		}
	}
	if data == nil {
		return nil, nil
	}
	slices.SortFunc(data.Members, func(a, b Member) int {
		return cmp.Compare(a.Type.StringValue(), b.Type.StringValue())
	})
	if err := checkNamespaced(data.Members); err != nil {
		return nil, err
	}
	if err := checkTiered(data.Members); err != nil {
		return nil, err
	}
	return data, nil
}

// checkNamespaced returns an error when the members of one scope differ on namespaced,
// since a scope keeps the names in its groups unique for all of its members or none, or
// when a namespaced member is pinned, since its groups then sit under its holder.
func checkNamespaced(members []Member) error {
	namespaced := make(map[string]Member)
	for _, m := range members {
		if m.Namespaced && m.Pinned {
			return errors.Newf(
				"%s: @group namespaced cannot go with pinned",
				m.Record.QualifiedName,
			)
		}
		scope := m.Scope.StringValue()
		first, ok := namespaced[scope]
		if !ok {
			namespaced[scope] = m
			continue
		}
		if first.Namespaced != m.Namespaced {
			return errors.Newf(
				"@group namespaced must mark every member of scope %s or none: %s "+
					"and %s differ",
				scope,
				first.Record.QualifiedName,
				m.Record.QualifiedName,
			)
		}
	}
	return nil
}

// checkTiered returns an error when the members of one scope differ on tiered, since
// the mark says where the groups of the scope can sit, or when a tiered member is
// pinned, since its groups then sit under its holder.
func checkTiered(members []Member) error {
	tiered := make(map[string]Member)
	for _, m := range members {
		if m.Tiered && m.Pinned {
			return errors.Newf(
				"%s: @group tiered cannot go with pinned",
				m.Record.QualifiedName,
			)
		}
		scope := m.Scope.StringValue()
		first, ok := tiered[scope]
		if !ok {
			tiered[scope] = m
			continue
		}
		if first.Tiered != m.Tiered {
			return errors.Newf(
				"@group tiered must mark every member of scope %s or none: %s and %s "+
					"differ",
				scope,
				first.Record.QualifiedName,
				m.Record.QualifiedName,
			)
		}
	}
	return nil
}

// newData finds the group record whose key f holds, and the enum of its scope field.
func newData(f resolution.Field, table *resolution.Table) (Data, error) {
	for _, typ := range table.StructTypes() {
		if _, _, ok := paths.VersionFile(typ.FilePath); ok {
			continue
		}
		if keyName(typ, table) != f.Type.Name {
			continue
		}
		fields := resolution.UnifiedFields(typ, table)
		i := slices.IndexFunc(fields, func(f resolution.Field) bool {
			return f.Name == "scope"
		})
		if i < 0 {
			return Data{}, errors.Newf(
				"@group needs %s to have a scope field", typ.QualifiedName,
			)
		}
		enum, _, ok := resolution.Dealias(fields[i].Type, table)
		if _, isEnum := enum.Form.(resolution.EnumForm); !ok || !isEnum {
			return Data{}, errors.Newf(
				"@group needs the scope of %s to be an enum", typ.QualifiedName,
			)
		}
		return Data{Record: typ, Enum: enum}, nil
	}
	return Data{}, errors.Newf("@group holds %s, which is no record's key", f.Type.Name)
}

// newMember returns the member that f, a field of typ marked with domain, declares.
func newMember(
	typ resolution.Type,
	f resolution.Field,
	domain resolution.Domain,
	data Data,
	table *resolution.Table,
) (Member, error) {
	if f.Type.Name != keyName(data.Record, table) {
		return Member{}, errors.Newf(
			"@group holds %s, not the key of %s",
			f.Type.Name,
			data.Record.QualifiedName,
		)
	}
	m := Member{Record: typ, Field: f}
	for _, expr := range domain.Expressions {
		switch expr.Name {
		case "scope":
			scope, err := scopeOf(expr, data.Enum)
			if err != nil {
				return Member{}, err
			}
			m.Scope = scope
		case "pinned":
			if len(expr.Values) > 0 {
				return Member{}, errors.New("@group needs no value for pinned")
			}
			m.Pinned = true
		case "namespaced":
			if len(expr.Values) > 0 {
				return Member{}, errors.New("@group needs no value for namespaced")
			}
			if !hasNameField(typ, table) {
				return Member{}, errors.Newf(
					"@group namespaced needs %s to have a string name field",
					typ.QualifiedName,
				)
			}
			m.Namespaced = true
		case "tiered":
			if len(expr.Values) > 0 {
				return Member{}, errors.New("@group needs no value for tiered")
			}
			m.Tiered = true
		default:
			return Member{}, errors.Newf("@group has unknown expression %s", expr.Name)
		}
	}
	if m.Scope.Name == "" {
		return Member{}, errors.New("@group needs a scope")
	}
	var err error
	if m.Type, err = resourceTypeOf(typ, data.Enum); err != nil {
		return Member{}, err
	}
	return m, nil
}

// resourceTypeOf returns the member of enum that the @resource type of typ names.
func resourceTypeOf(typ, enum resolution.Type) (resolution.EnumValue, error) {
	var name string
	if expr, ok := typ.Domains["resource"].Expressions.Find("type"); ok &&
		len(expr.Values) > 0 {
		name = valueOf(expr.Values[0])
	}
	if name == "" {
		return resolution.EnumValue{}, errors.New(
			"@group needs a type with a @resource type",
		)
	}
	member, ok := enumMember(enum, name)
	if !ok {
		return resolution.EnumValue{}, errors.Newf(
			"@group has resource type %s, which %s does not hold",
			name,
			enum.QualifiedName,
		)
	}
	return member, nil
}

// hasNameField reports whether typ has a string field named name.
func hasNameField(typ resolution.Type, table *resolution.Table) bool {
	return slices.ContainsFunc(
		resolution.UnifiedFields(typ, table),
		func(f resolution.Field) bool {
			return f.Name == "name" &&
				resolution.PrimitiveBase(f.Type, table) == "string"
		},
	)
}

// keyName returns the name of the type of typ's key field, or "" when it has none.
func keyName(typ resolution.Type, table *resolution.Table) string {
	for _, f := range resolution.UnifiedFields(typ, table) {
		if key.HasKey(f) {
			return f.Type.Name
		}
	}
	return ""
}

// scopeOf returns the member of enum that the scope expression expr names.
func scopeOf(
	expr resolution.Expression,
	enum resolution.Type,
) (resolution.EnumValue, error) {
	if len(expr.Values) != 1 {
		return resolution.EnumValue{}, errors.Newf(
			"@group needs one value for scope, not %d", len(expr.Values),
		)
	}
	scope, ok := enumMember(enum, valueOf(expr.Values[0]))
	if !ok {
		return resolution.EnumValue{}, errors.Newf(
			"@group has scope %s, which %s does not hold",
			valueOf(expr.Values[0]),
			enum.QualifiedName,
		)
	}
	return scope, nil
}

// enumMember returns the member of enum whose value is value.
func enumMember(enum resolution.Type, value string) (resolution.EnumValue, bool) {
	form := resolution.MustForm[resolution.EnumForm](enum)
	i := slices.IndexFunc(form.Values, func(v resolution.EnumValue) bool {
		return v.StringValue() == value
	})
	if i < 0 {
		return resolution.EnumValue{}, false
	}
	return form.Values[i], true
}

// valueOf returns the text of v, which may be a string or an identifier.
func valueOf(v resolution.ExpressionValue) string {
	if v.StringValue != "" {
		return v.StringValue
	}
	return v.IdentValue
}
