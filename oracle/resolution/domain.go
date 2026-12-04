// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package resolution

import (
	"reflect"
	"slices"

	"github.com/antlr4-go/antlr/v4"
	"github.com/samber/lo"
	"github.com/synnaxlabs/oracle/parser"
)

// Domain represents a domain annotation on a struct or field.
// The AST can be IDomainContext, IInlineDomainContext, or IFileDomainContext.
type Domain struct {
	AST         antlr.ParserRuleContext
	Name        string
	Expressions Expressions
}

// Merge returns d over parent. An expression in d replaces the parent expression with
// the same identity.
func (d Domain) Merge(parent Domain) Domain {
	merged := Domain{AST: d.AST, Name: d.Name}
	exprMap := make(map[string]Expression)
	for _, expr := range parent.Expressions {
		exprMap[expr.Identity()] = expr
	}
	for _, expr := range d.Expressions {
		exprMap[expr.Identity()] = expr
	}
	for _, expr := range slices.Concat(parent.Expressions, d.Expressions) {
		if e, ok := exprMap[expr.Identity()]; ok {
			merged.Expressions = append(merged.Expressions, e)
			delete(exprMap, expr.Identity())
		}
	}
	return merged
}

// Expression represents a single expression within a domain.
type Expression struct {
	AST    parser.IExpressionContext
	Name   string
	Values []ExpressionValue
}

// Identity returns what Merge keys e by: its name, or, for a unique rule, its name and
// key, since a field may state one unique rule per key.
func (e Expression) Identity() string {
	if e.Name == "unique" && len(e.Values) > 0 {
		return e.Name + " " + e.Values[0].IdentValue
	}
	return e.Name
}

type Expressions []Expression

func (e Expressions) Find(name string) (Expression, bool) {
	return lo.Find(e, func(item Expression) bool {
		return item.Name == name
	})
}

// ExpressionValue holds a parsed value from a domain expression.
type ExpressionValue struct {
	StringValue string
	IdentValue  string
	IntValue    int64
	FloatValue  float64
	Kind        ValueKind
	BoolValue   bool
	// UnitLiteral is the literal with a unit that a number was written as, such as
	// 1m30s or 25Hz. IntValue or FloatValue holds its value in the base unit:
	// nanoseconds or Hz. It is empty for a plain number.
	UnitLiteral string
	// Elements holds the ordered element values when Kind is ValueKindArray.
	Elements []ExpressionValue
	// Fields holds the ordered field values when Kind is ValueKindStruct.
	Fields []StructFieldValue
}

// SameValue reports whether a and b hold the same value, however a unit literal spelled
// it. A nil value equals only another nil value.
func SameValue(a, b *ExpressionValue) bool {
	if a == nil || b == nil {
		return a == b
	}
	x, y := *a, *b
	x.UnitLiteral, y.UnitLiteral = "", ""
	return reflect.DeepEqual(x, y)
}

// StructFieldValue is a single `name = value` binding within a struct default
// literal. Name is the unqualified field name as written in the schema.
type StructFieldValue struct {
	Name  string
	Value ExpressionValue
}
