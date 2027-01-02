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
	"strconv"
	"strings"

	"github.com/synnaxlabs/oracle/domain/key"
	refdomain "github.com/synnaxlabs/oracle/domain/ref"
	plugindomain "github.com/synnaxlabs/oracle/plugin/domain"
	"github.com/synnaxlabs/oracle/plugin/go/internal/naming"
	"github.com/synnaxlabs/oracle/plugin/resolver"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// refInfo holds extracted data about a @ref-annotated field.
type refInfo struct {
	// FieldName is the Oracle field name, used as the reference's name.
	FieldName string
	// GoName is the PascalCase field name.
	GoName string
	// Access is the selector that reads a top-level field from an entry.
	Access string
	// StructField is the camelCase field on the indexes struct.
	StructField string
	// ElemGoType is the Go type of one target: a resource key type or the ID type.
	ElemGoType string
	// Tables are the names of the tables the reference may point at.
	Tables []string
	// OnDelete is "Restrict", "Cascade", "Detach", "Inline", or "Weak".
	OnDelete string
	// TargetGoType is the Go type of the entries of the one target table, set when
	// OnDelete is "Inline" or the @ref has a same.
	TargetGoType string
	// Kind is "Place" or "Use".
	Kind string
	// Direction is how the holder uses its targets, which the reference's Tag holds.
	Direction refdomain.Direction
	// Owner is true when the target owns the entry.
	Owner bool
	// Unique is true when at most one entry may hold each target.
	Unique bool
	// Acyclic is true when a chain of references within the table may not return to
	// its start.
	Acyclic bool
	// IsOptional is true when the field is a pointer.
	IsOptional bool
	// IsSlice is true when the field is an array of targets.
	IsSlice bool
	// IsID is true when each target is a resource ID instead of the key of one table.
	IsID bool
	// Zero is the Go zero value of a scalar field that holds no target while it is
	// zero, because its default is zero. It is empty for any other field.
	Zero string
	// RetargetBody is the body of the reference's Retarget function.
	RetargetBody string
	// CheckBody is the body of the reference's Check function, or empty when the @ref
	// has no same.
	CheckBody string
	// Input is the input that CheckBody reads, or zero when it reads a field of the
	// entry.
	Input refInput
}

// checks reports whether the reference gets a Check.
func (r refInfo) checks() bool { return r.CheckBody != "" }

// HoldsNone reports whether an entry can hold no target through the field.
func (r refInfo) HoldsNone() bool { return r.IsOptional || r.IsSlice || r.Zero != "" }

// Detaches reports whether the reference gets a Detach: a Detach reference, or a Weak
// one that can hold no target, whose Detach clears a key that was never issued.
func (r refInfo) Detaches() bool {
	return r.OnDelete == "Detach" || (r.OnDelete == "Weak" && r.HoldsNone())
}

// Drops reports whether the reference gets a Drop where an array or a map holds its
// field: a Restrict reference, whose holder a delete can drop in place of failing.
func (r refInfo) Drops() bool { return r.OnDelete == "Restrict" }

// ZeroOperand returns Zero in a form that can follow == in Go.
func (r refInfo) ZeroOperand() string {
	if strings.HasSuffix(r.Zero, "{}") {
		return "(" + r.Zero + ")"
	}
	return r.Zero
}

// TargetType returns the Go type of one target: the key type for a reference to one
// table, or gorp.Target for a reference to resource IDs.
func (r refInfo) TargetType() string {
	if r.IsID {
		return "gorp.Target"
	}
	return r.ElemGoType
}

// TargetOf returns the Go expression that converts expr, one value of the field, to a
// target of TargetType.
func (r refInfo) TargetOf(expr string) string {
	if r.IsID {
		return fmt.Sprintf("resourceTarget(%s)", expr)
	}
	return expr
}

// GorpType returns the Go type of the reference on a table of entries entry with keys
// of type key.
func (r refInfo) GorpType(key, entry string) string {
	if r.IsID {
		return fmt.Sprintf("gorp.TargetReference[%s, %s]", key, entry)
	}
	return fmt.Sprintf("gorp.KeyReference[%s, %s, %s]", key, entry, r.ElemGoType)
}

// Constructor returns the Go expression that opens the config literal of the reference
// on a table of entries entry with keys of type key.
func (r refInfo) Constructor(key, entry string) string {
	if r.IsID {
		return fmt.Sprintf(
			"gorp.NewTargetReference(gorp.TargetReferenceConfig[%s, %s]",
			key,
			entry,
		)
	}
	return fmt.Sprintf(
		"gorp.NewKeyReference(gorp.KeyReferenceConfig[%s, %s, %s]",
		key,
		entry,
		r.ElemGoType,
	)
}

// TablesField returns the config field and Go literal that name the reference's
// target tables.
func (r refInfo) TablesField() string {
	if r.IsID {
		return fmt.Sprintf("Tables:   []string{%s},", r.QuotedTables())
	}
	return fmt.Sprintf("Table:    %q,", r.Tables[0])
}

// QuotedTables returns Tables as a comma-separated list of Go string literals.
func (r refInfo) QuotedTables() string {
	quoted := make([]string, len(r.Tables))
	for i, t := range r.Tables {
		quoted[i] = strconv.Quote(t)
	}
	return strings.Join(quoted, ", ")
}

var onDeleteNames = map[string]string{
	"restrict": "Restrict",
	"cascade":  "Cascade",
	"detach":   "Detach",
	"inline":   "Inline",
	"weak":     "Weak",
}

var kindNames = map[string]string{"place": "Place", "use": "Use"}

// refExpressions are the expressions a @ref domain may hold.
var refExpressions = set.New(
	"on_delete",
	"kind",
	"types",
	"owner",
	"unique",
	"acyclic",
	"direction",
	sameExpr,
)

// singleRefExpressions are the @ref expressions that hold one value.
var singleRefExpressions = set.New("on_delete", "kind", "direction", sameExpr)

// flagRefExpressions are the @ref expressions that hold no value.
var flagRefExpressions = set.New("owner", "unique", "acyclic")

// extractRef returns the reference that field of typ holds. inElem is true when a
// detach can drop the array element or map entry that holds field, or reset the union
// that holds it to its default.
func extractRef(
	typ resolution.Type,
	field resolution.Field,
	ownTable string,
	inElem bool,
	targets refdomain.Targets,
	table *resolution.Table,
	r *resolver.Resolver,
	ctx *resolver.Context,
) (refInfo, error) {
	fail := func(problem string) (refInfo, error) {
		return refInfo{}, refError(typ, field, problem)
	}
	elem, isSlice := refElem(field)
	onDelete, kind, problem := refMode(field)
	if problem != "" {
		return fail(problem)
	}
	direction, err := refdomain.DirectionOf(field)
	if err != nil {
		return refInfo{}, errors.Wrap(err, typ.QualifiedName)
	}
	info := newRefInfo(field, elem, onDelete, kind, isSlice)
	info.Direction = direction
	if !info.IsOptional && !isSlice && isZeroDefault(field.Default) {
		info.Zero = zeroValue(elem, table, func() string {
			return r.ResolveTypeRef(elem, ctx)
		})
	}
	if onDelete == "Detach" && !info.IsOptional && !isSlice && info.Zero == "" &&
		!inElem {
		return fail("needs to be optional, an array, or zero by default to detach")
	}
	info.ElemGoType = r.ResolveTypeRef(elem, ctx)
	if info.Tables, err = targets.Of(field, elem); err != nil {
		return fail(err.Error())
	}
	if problem := addInlineTarget(&info, targets, r, ctx); problem != "" {
		return fail(problem)
	}
	if problem := addSameCheck(
		&info,
		typ,
		field,
		targets,
		table,
		r,
		ctx,
	); problem != "" {
		return fail(problem)
	}
	if info.Acyclic && !slices.Contains(info.Tables, ownTable) {
		return fail("can be acyclic only when it references its own type")
	}
	if problem := ownerProblem(info, ownTable); problem != "" {
		return fail(problem)
	}
	return info, nil
}

// ownerProblem returns what keeps the target of info from owning its entries, a record
// of ownTable, or "" when nothing does or info names no owner.
func ownerProblem(info refInfo, ownTable string) string {
	switch {
	case !info.Owner:
		return ""
	case info.Kind != "Place":
		return "needs kind place to name the owner"
	case info.IsSlice || info.IsID || strings.Contains(info.FieldName, "."):
		return "needs to hold one key, directly on the record, to name the owner"
	case slices.Contains(info.Tables, ownTable):
		return "cannot name an owner of its own type"
	}
	return ""
}

// checkOneOwner errors when more than one of refs, the references of typ, names the
// owner of the record.
func checkOneOwner(typ resolution.Type, refs []refInfo) error {
	first := ""
	for _, ref := range refs {
		if !ref.Owner {
			continue
		}
		if first != "" {
			return errors.Newf(
				"%s: @ref fields %s and %s both name the owner, and a record has one",
				typ.QualifiedName,
				first,
				ref.FieldName,
			)
		}
		first = ref.FieldName
	}
	return nil
}

// refElem returns the type of each reference in field, which is the element type of an
// array, and whether field is an array.
func refElem(field resolution.Field) (elem resolution.TypeRef, isSlice bool) {
	if field.Type.Name == "Array" && len(field.Type.TypeArgs) == 1 {
		return field.Type.TypeArgs[0], true
	}
	return field.Type, false
}

// refError returns the error of the @ref field of typ with problem.
func refError(typ resolution.Type, field resolution.Field, problem string) error {
	return errors.Newf("%s: @ref field %s %s", typ.QualifiedName, field.Name, problem)
}

// newRefInfo returns the reference that field holds to elem, without its Go types, zero
// value, or tables.
func newRefInfo(
	field resolution.Field,
	elem resolution.TypeRef,
	onDelete, kind string,
	isSlice bool,
) refInfo {
	return refInfo{
		FieldName:   field.Name,
		GoName:      naming.GetFieldName(field),
		StructField: naming.LowerFirst(naming.GetFieldName(field)),
		OnDelete:    onDelete,
		Kind:        kind,
		Owner:       plugindomain.HasExprFromField(field, "ref", "owner"),
		Unique:      plugindomain.HasExprFromField(field, "ref", "unique"),
		Acyclic:     plugindomain.HasExprFromField(field, "ref", "acyclic"),
		IsOptional:  field.Optional && !isSlice,
		IsSlice:     isSlice,
		IsID:        elem.Name == refdomain.IDType,
	}
}

// refMode returns the on_delete and kind of field's @ref, or what is wrong with its
// expressions.
func refMode(field resolution.Field) (onDelete, kind, problem string) {
	if problem := refExpressionProblem(field); problem != "" {
		return "", "", problem
	}
	onDelete, ok := onDeleteNames[plugindomain.GetStringFromField(
		field,
		"ref",
		"on_delete",
	)]
	if !ok {
		return "", "", "needs on_delete cascade, restrict, detach, inline, or weak"
	}
	kind, ok = kindNames[plugindomain.GetStringFromField(field, "ref", "kind")]
	if !ok {
		return "", "", "needs kind place or use"
	}
	return onDelete, kind, ""
}

// addInlineTarget sets the Go type of the record that info copies when it is an inline
// reference. It returns what keeps info from inlining the record, or "".
func addInlineTarget(
	info *refInfo,
	targets refdomain.Targets,
	r *resolver.Resolver,
	ctx *resolver.Context,
) string {
	if info.OnDelete != "Inline" {
		return ""
	}
	record, problem := inlineRecord(*info, targets)
	if problem != "" {
		return problem
	}
	info.TargetGoType = r.ResolveTypeRef(
		resolution.TypeRef{Name: record.QualifiedName},
		ctx,
	)
	return ""
}

// inlineRecord returns the record type that an inline reference copies, or what keeps
// info from inlining it.
func inlineRecord(
	info refInfo, targets refdomain.Targets,
) (resolution.Type, string) {
	if info.IsID {
		return resolution.Type{}, "needs the key type of one resource to inline"
	}
	record := targets.Record(info.Tables[0])
	if len(resolution.TypeParams(record.Form)) > 0 {
		return resolution.Type{}, "cannot inline the generic type " + record.Name
	}
	return record, ""
}

// refExpressionProblem returns what is wrong with the expressions of field's @ref, or
// "" when nothing is.
func refExpressionProblem(field resolution.Field) string {
	for _, expr := range field.Domains["ref"].Expressions {
		if !refExpressions.Contains(expr.Name) {
			return "has unknown expression " + expr.Name
		}
		if singleRefExpressions.Contains(expr.Name) && len(expr.Values) > 1 {
			return fmt.Sprintf(
				"needs one value for %s, not %d", expr.Name, len(expr.Values),
			)
		}
		if flagRefExpressions.Contains(expr.Name) && len(expr.Values) > 0 {
			return fmt.Sprintf(
				"needs no value for %s, not %d", expr.Name, len(expr.Values),
			)
		}
	}
	return ""
}

// isZeroDefault reports whether v is the zero of a string or integer field.
func isZeroDefault(v *resolution.ExpressionValue) bool {
	if v == nil {
		return false
	}
	switch v.Kind {
	case resolution.ValueKindString:
		return v.StringValue == ""
	case resolution.ValueKindInt:
		return v.IntValue == 0
	case resolution.ValueKindFloat,
		resolution.ValueKindBool,
		resolution.ValueKindIdent,
		resolution.ValueKindArray,
		resolution.ValueKindStruct:
	default:
		panic(fmt.Sprintf("unknown value kind %d", v.Kind))
	}
	return false
}

// zeroValue returns the Go zero value of the type that ref names. goType returns the
// Go type of ref.
func zeroValue(
	ref resolution.TypeRef,
	table *resolution.Table,
	goType func() string,
) string {
	switch p := key.ResolvePrimitive(ref, table); {
	case p == "string":
		return `""`
	case strings.HasPrefix(p, "int"), strings.HasPrefix(p, "uint"):
		return "0"
	default:
		return goType() + "{}"
	}
}
