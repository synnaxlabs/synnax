// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package query

import (
	"slices"
	"strconv"
	"strings"

	"github.com/synnaxlabs/oracle/domain/group"
	"github.com/synnaxlabs/oracle/domain/validation"
	plugindomain "github.com/synnaxlabs/oracle/plugin/domain"
	"github.com/synnaxlabs/oracle/plugin/go/internal/imports"
	"github.com/synnaxlabs/oracle/plugin/go/internal/matcher"
	"github.com/synnaxlabs/oracle/plugin/output"
	"github.com/synnaxlabs/oracle/plugin/resolver"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/errors"
)

const (
	groupKeyType   = "group.Key"
	projectKeyType = "project.Key"
	nameField      = "name"
	handleField    = "handle"
	// baseCall starts the selector of a base field of a union.
	baseCall = "Base()."
)

// siblingPlace is what the @index sibling, @index space, and @index exempt marks of the
// name or the handle of a record declare.
type siblingPlace struct {
	// Group qualifies the names of the group package, such as "group.", or is empty in
	// that package.
	Group string
	// Name is the selector that reads the record's name from an entry, such as Name, or
	// Base().Name when IsUnion is true.
	Name    string
	IsUnion bool
	// Handle is the selector that reads the record's handle, and HandleType its Go
	// type. Both are empty when the marks are on the name.
	Handle, HandleType string
	// Parent is the selector of the record's group, and Project the one of its project.
	// Each reads a pointer, and is empty when the mark does not name it.
	Parent, Project string
	// Space is the name of the space of names that the record shares with other types,
	// or empty when its names are its own.
	Space string
	// Exempt is the Go condition on an entry e that the rule leaves out, or empty.
	Exempt string
}

// BaseName returns the selector that reads the name from the base of a union.
func (p *siblingPlace) BaseName() string { return strings.TrimPrefix(p.Name, baseCall) }

// BaseHandle returns the selector that reads the handle from the base of a union.
func (p *siblingPlace) BaseHandle() string {
	return strings.TrimPrefix(p.Handle, baseCall)
}

// placeOf returns the place that newSiblingPlace returns for the field of typ called
// field, and adds the import of the group package to imps when it returns one. The
// table of typ is named tableName.
func placeOf(
	typ resolution.Type,
	field, tableName string,
	groups *group.Data,
	r *resolver.Resolver,
	ctx *resolver.Context,
	table *resolution.Table,
	imps *imports.Manager,
	aliasOverrides map[string]string,
) (*siblingPlace, error) {
	place, err := newSiblingPlace(typ, field, r, ctx, table)
	if err != nil || place == nil {
		return nil, err
	}
	if tableName == "" {
		return nil, errors.Newf(
			"%s: @index sibling needs @resource type on the record",
			typ.QualifiedName,
		)
	}
	if groups == nil {
		return nil, errors.Newf(
			"%s: @index sibling needs a group record in the schemas",
			typ.QualifiedName,
		)
	}
	place.Group = qualifier(ctx.OutputPath, ctx.RepoRoot, imps, aliasOverrides)(
		output.GetPath(groups.Record, "go"),
	)
	return place, nil
}

// checkSiblingMarks returns an error when a field of fields, the fields of typ, has a
// sibling mark that it cannot take, or an exempt or space mark with no sibling mark.
func checkSiblingMarks(
	typ resolution.Type,
	fields []resolution.Field,
	table *resolution.Table,
) error {
	for _, f := range fields {
		if !plugindomain.HasExprFromField(f, "index", "sibling") {
			for _, mark := range []string{"exempt", "space"} {
				if plugindomain.HasExprFromField(f, "index", mark) {
					return errors.Newf(
						"%s: @index %s needs @index sibling",
						typ.QualifiedName,
						mark,
					)
				}
			}
			continue
		}
		isName := f.Name == nameField && isString(f.Type, table)
		if f.Optional || (!isName && f.Name != handleField) {
			return errors.Newf(
				"%s: @index sibling goes on a required string called name or on a "+
					"required handle, not on %s",
				typ.QualifiedName,
				f.Name,
			)
		}
	}
	return nil
}

// newSiblingPlace returns the place that the @index sibling mark of the field of typ
// called field declares, or nil when that field has none.
func newSiblingPlace(
	typ resolution.Type,
	field string,
	r *resolver.Resolver,
	ctx *resolver.Context,
	table *resolution.Table,
) (*siblingPlace, error) {
	fields, _ := resolution.RecordFields(typ, table)
	if err := checkSiblingMarks(typ, fields, table); err != nil {
		return nil, err
	}
	i := slices.IndexFunc(fields, func(f resolution.Field) bool {
		return f.Name == field && plugindomain.HasExprFromField(f, "index", "sibling")
	})
	if i < 0 {
		return nil, nil
	}
	name, err := findField(typ, fields, "sibling", nameField)
	if err != nil {
		return nil, err
	}
	selector, err := accessOf(typ, name, table)
	if err != nil {
		return nil, err
	}
	_, isUnion := typ.Form.(resolution.UnionForm)
	place := &siblingPlace{Name: selector, IsUnion: isUnion}
	if field == handleField {
		if place.Handle, err = accessOf(typ, fields[i], table); err != nil {
			return nil, err
		}
		place.HandleType = r.ResolveTypeRef(fields[i].Type, ctx)
	}
	index := fields[i].Domains["index"]
	sibling, _ := index.Expressions.Find("sibling")
	for _, value := range sibling.Values {
		if err := place.add(typ, fields, value.IdentValue, table); err != nil {
			return nil, err
		}
	}
	if space, ok := index.Expressions.Find("space"); ok {
		if len(space.Values) != 1 ||
			space.Values[0].Kind != resolution.ValueKindString ||
			space.Values[0].StringValue == "" {
			return nil, errors.Newf(
				"%s: @index space takes one name in quotes",
				typ.QualifiedName,
			)
		}
		place.Space = space.Values[0].StringValue
	}
	if exempt, ok := index.Expressions.Find("exempt"); ok {
		if place.Exempt, err = exemption(typ, fields, exempt, table); err != nil {
			return nil, err
		}
	}
	return place, nil
}

// isString reports whether ref is string or an alias of it. A distinct string type is
// not one, since Go does not assign a string to it.
func isString(ref resolution.TypeRef, table *resolution.Table) bool {
	for _, t := range validation.TypeChain(ref, table) {
		if _, ok := t.Form.(resolution.AliasForm); !ok {
			return false
		}
	}
	return resolution.PrimitiveBase(ref, table) == "string"
}

// add sets the part of p that the field of typ called name holds.
func (p *siblingPlace) add(
	typ resolution.Type,
	fields []resolution.Field,
	name string,
	table *resolution.Table,
) error {
	f, err := findField(typ, fields, "sibling", name)
	if err != nil {
		return err
	}
	selector, err := accessOf(typ, f, table)
	if err != nil {
		return err
	}
	switch {
	case f.Optional && f.Type.Name == groupKeyType:
		p.Parent = selector
	case f.Optional && f.Type.Name == projectKeyType:
		p.Project = selector
	default:
		return errors.Newf(
			"%s: @index sibling takes an optional %s or %s, not %s",
			typ.QualifiedName,
			groupKeyType,
			projectKeyType,
			name,
		)
	}
	return nil
}

// exemption returns the Go condition on an entry e of typ that exempt leaves out: that
// one of its fields is true or set, or is the string after the name of the field.
func exemption(
	typ resolution.Type,
	fields []resolution.Field,
	exempt resolution.Expression,
	table *resolution.Table,
) (string, error) {
	var conditions []string
	for i, value := range exempt.Values {
		if value.Kind == resolution.ValueKindString {
			if i == 0 || exempt.Values[i-1].Kind == resolution.ValueKindString {
				return "", errors.Newf(
					"%s: @index exempt takes the name of a field before the value %q",
					typ.QualifiedName,
					value.StringValue,
				)
			}
			continue
		}
		var equals *string
		if next := i + 1; next < len(exempt.Values) &&
			exempt.Values[next].Kind == resolution.ValueKindString {
			equals = &exempt.Values[next].StringValue
		}
		condition, err := exemptCondition(typ, fields, value.IdentValue, equals, table)
		if err != nil {
			return "", err
		}
		conditions = append(conditions, condition)
	}
	if len(conditions) == 0 {
		return "", errors.Newf(
			"%s: @index exempt takes the name of a field",
			typ.QualifiedName,
		)
	}
	return strings.Join(conditions, " || "), nil
}

// exemptCondition returns the Go condition that the field of typ called name holds
// equals, or, when equals is nil, that it is true or set.
func exemptCondition(
	typ resolution.Type,
	fields []resolution.Field,
	name string,
	equals *string,
	table *resolution.Table,
) (string, error) {
	f, err := findField(typ, fields, "exempt", name)
	if err != nil {
		return "", err
	}
	selector, err := accessOf(typ, f, table)
	if err != nil {
		return "", err
	}
	selector = "e." + selector
	base := resolution.PrimitiveBase(f.Type, table)
	switch {
	case equals != nil && base == "string" && !f.Optional:
		return selector + " == " + strconv.Quote(*equals), nil
	case equals != nil:
		return "", errors.Newf(
			"%s: @index exempt takes a value for a required string, not for %s",
			typ.QualifiedName,
			f.Name,
		)
	case f.Optional && base != "bool":
		return selector + " != nil", nil
	case !f.Optional && base == "bool":
		return selector, nil
	default:
		return "", errors.Newf(
			"%s: @index exempt takes a bool, an optional field, or a string and its "+
				"value, not %s",
			typ.QualifiedName,
			f.Name,
		)
	}
}

// accessOf returns the selector that reads f from an entry of typ.
func accessOf(
	typ resolution.Type,
	f resolution.Field,
	table *resolution.Table,
) (string, error) {
	selector, ok := matcher.Access(typ, f, table)
	if !ok {
		return "", errors.Newf(
			"%s: a variant drops field %s, so no index can read it",
			typ.QualifiedName,
			f.Name,
		)
	}
	return selector, nil
}

func findField(
	typ resolution.Type,
	fields []resolution.Field,
	mark, name string,
) (resolution.Field, error) {
	i := slices.IndexFunc(fields, func(f resolution.Field) bool {
		return f.Name == name
	})
	if i < 0 {
		return resolution.Field{}, errors.Newf(
			"%s: @index %s names %q, which is not a field",
			typ.QualifiedName,
			mark,
			name,
		)
	}
	return fields[i], nil
}
