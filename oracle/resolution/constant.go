// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package resolution

// Constant is a list of values that a schema declares once for every language.
type Constant struct {
	// Domains are the domains of the file and of the constant.
	Domains map[string]Domain
	// Name is the declared name, such as Units.
	Name string
	// Namespace is the namespace of the file.
	Namespace string
	// QualifiedName is the name with its namespace, such as unit.Units.
	QualifiedName string
	// FilePath is the path of the file.
	FilePath string
	// Type is the type of the list, such as Unit[].
	Type TypeRef
	// Value is the list. Each struct in it has the fields of its type in the order of
	// their declaration, with the default of each field that the schema leaves out.
	Value ExpressionValue
}

// OutputPath returns the folder that holds the constant in lang, or "" when Oracle
// generates no code for it there.
func (k Constant) OutputPath(lang string) string {
	domain := k.Domains[lang]
	if _, omitted := domain.Expressions.Find("omit"); omitted {
		return ""
	}
	out, ok := domain.Expressions.Find("output")
	if !ok || len(out.Values) == 0 {
		return ""
	}
	return out.Values[0].StringValue
}
