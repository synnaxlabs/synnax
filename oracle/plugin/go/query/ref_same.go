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
	"fmt"
	"slices"
	"strings"

	"github.com/samber/lo"
	refdomain "github.com/synnaxlabs/oracle/domain/ref"
	plugindomain "github.com/synnaxlabs/oracle/plugin/domain"
	"github.com/synnaxlabs/oracle/plugin/go/internal/matcher"
	"github.com/synnaxlabs/oracle/plugin/go/internal/naming"
	"github.com/synnaxlabs/oracle/plugin/go/types"
	"github.com/synnaxlabs/oracle/plugin/resolver"
	"github.com/synnaxlabs/oracle/resolution"
)

// sameExpr is the @ref expression that names a field whose value the target must share
// with the entry, such as same rack.
const sameExpr = "same"

// refInput is a parameter of the function that returns the references of a record. It
// gives a @ref same the value of a field that the record does not have.
type refInput struct {
	// Name is the name of the parameter, such as ownRack.
	Name string
	// Field is the Oracle name of the field.
	Field string
	// GoType is the Go type of the field.
	GoType string
}

// refInputs returns each input that refs read, once.
func refInputs(refs []refInfo) []refInput {
	return lo.Uniq(lo.FilterMap(refs, func(r refInfo, _ int) (refInput, bool) {
		return r.Input, r.Input != (refInput{})
	}))
}

// refParams declares inputs as the parameters of a function.
func refParams(inputs []refInput) string {
	return strings.Join(lo.Map(inputs, func(in refInput, _ int) string {
		return in.Name + " " + in.GoType
	}), ", ")
}

// addSameCheck sets the check of info, the reference that field of typ holds, when the
// field has a same expression, or returns what is wrong with the expression. A target
// whose variant does not have the named field passes.
func addSameCheck(
	info *refInfo,
	typ resolution.Type,
	field resolution.Field,
	targets refdomain.Targets,
	table *resolution.Table,
	r *resolver.Resolver,
	ctx *resolver.Context,
) string {
	if !plugindomain.HasExprFromField(field, "ref", sameExpr) {
		return ""
	}
	name := plugindomain.GetStringFromField(field, "ref", sameExpr)
	if name == "" {
		return "needs the name of a field for same"
	}
	if info.IsID {
		return "needs the key type of one resource for same"
	}
	// A weak target can be gone, and then the check fails each write of the entry.
	if info.OnDelete == "Weak" {
		return "cannot be weak for same"
	}
	record := targets.Record(info.Tables[0])
	target, variants, problem := sameField(record, name, table)
	if problem != "" {
		return problem
	}
	own, problem := sameValue(info, typ, target, table, r, ctx)
	if problem != "" {
		return problem
	}
	info.TargetGoType = r.ResolveTypeRef(
		resolution.TypeRef{Name: record.QualifiedName},
		ctx,
	)
	rd := &renderer{r: r, ctx: ctx, info: *info}
	info.CheckBody = rd.sameCheckBody(record, variants, target, own)
	return ""
}

// sameVariant is a variant of a target that has the field of a @ref same.
type sameVariant struct {
	// name is the Oracle name of the variant.
	name string
	// value and label are the selectors that read the field and the name of the target
	// from the variant.
	value, label string
}

// sameField returns the field named name of record, the type of a target, and the
// variants that have it, or what keeps a check from reading it.
func sameField(
	record resolution.Type,
	name string,
	table *resolution.Table,
) (field resolution.Field, variants []sameVariant, problem string) {
	form, isUnion := record.Form.(resolution.UnionForm)
	fields, _ := resolution.RecordFields(record, table)
	// The check names the target in its error.
	label, hasName := lo.Find(fields, func(f resolution.Field) bool {
		return f.Name == nameField
	})
	if !isUnion || !hasName {
		return resolution.Field{}, nil, fmt.Sprintf(
			"needs a union with a name to have the same %s, not %s",
			name,
			record.Name,
		)
	}
	for _, v := range form.Variants {
		for _, of := range resolver.VariantFields(form, v, "go", table) {
			if of.Field.Name == name {
				field = of.Field
				variants = append(variants, sameVariant{
					name:  v.Name,
					value: types.VariantSelector(form, v, field, table),
					label: types.VariantSelector(form, v, label, table),
				})
			}
		}
	}
	if len(variants) == 0 {
		return resolution.Field{}, nil, fmt.Sprintf(
			"names %s for same, which no %s has",
			name,
			record.Name,
		)
	}
	return field, variants, ""
}

// sameCheckBody returns the code that reads the target t, a record, and refuses it when
// it is one of variants and its field differs from own, a Go expression.
func (rd *renderer) sameCheckBody(
	record resolution.Type,
	variants []sameVariant,
	field resolution.Field,
	own string,
) string {
	var b strings.Builder
	b.WriteString(rd.info.readTarget())
	for _, v := range variants {
		fmt.Fprintf(
			&b,
			"if v, ok := target.Variant.(%s); ok && v.%s != %s {\n"+
				"return errors.Wrapf(\nvalidate.ErrValidation,\n%q,\n"+
				"v.%s,\nv.%s,\n%s,\n)\n}\n",
			rd.variantGoType(refStep{union: record, variant: v.name}),
			v.value,
			own,
			fmt.Sprintf(
				"%s %%q is a %s of %s %%v, not of %s %%v",
				rd.info.Tables[0],
				v.name,
				field.Name,
				field.Name,
			),
			v.label,
			v.value,
			own,
		)
	}
	b.WriteString("return nil\n")
	return b.String()
}

// sameValue returns the Go expression of the value that the holder of info, an entry of
// typ, has for the field target, or what keeps the two from being compared. It reads
// the field of typ with the same name. When typ has none, it sets the input of info.
func sameValue(
	info *refInfo,
	typ resolution.Type,
	target resolution.Field,
	table *resolution.Table,
	r *resolver.Resolver,
	ctx *resolver.Context,
) (value, problem string) {
	mismatch := fmt.Sprintf(
		"needs one required type of %s on both records for same",
		target.Name,
	)
	if target.Optional {
		return "", mismatch
	}
	fields, _ := resolution.RecordFields(typ, table)
	i := slices.IndexFunc(fields, func(f resolution.Field) bool {
		return f.Name == target.Name
	})
	if i < 0 {
		info.Input = refInput{
			Name:   "own" + naming.ToPascalCase(target.Name),
			Field:  target.Name,
			GoType: r.ResolveTypeRef(target.Type, ctx),
		}
		return info.Input.Name, ""
	}
	access, ok := matcher.Access(typ, fields[i], table)
	if !ok || fields[i].Optional || fields[i].Type.Name != target.Type.Name {
		return "", mismatch
	}
	return "e." + access, ""
}

// readTarget returns the code that reads the target t of the reference into target.
func (r refInfo) readTarget() string {
	return fmt.Sprintf(
		"var target %s\nif err := gorp.BindValue(\n"+
			"gorp.NewRetrieve[%s, *%s]().\n"+
			"Where(gorp.MatchKeys[%s, *%s](t)),\n"+
			"&target,\n).Exec(ctx, tx); err != nil {\nreturn err\n}\n",
		r.TargetGoType,
		r.ElemGoType,
		r.TargetGoType,
		r.ElemGoType,
		r.TargetGoType,
	)
}
