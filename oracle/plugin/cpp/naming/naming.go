// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package naming holds C++ name derivations shared between the cpp/types and
// cpp/json plugins, so the header and its JSON codec cannot disagree on a name.
package naming

import (
	"fmt"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/oracle/internal/casing"
	"github.com/synnaxlabs/oracle/plugin/cpp/keywords"
	"github.com/synnaxlabs/oracle/plugin/output"
	"github.com/synnaxlabs/oracle/resolution"
)

// VariantTypeName returns the C++ struct name for one variant of a discriminated
// union (e.g. union "Scale" + value "linear" -> "ScaleLinear", union "AIChannel" +
// value "ai_voltage" -> "AIVoltageChannel"). cpp/types declares the variant
// struct under this name and cpp/json emits its parse/to_json bodies, so both
// MUST derive it identically; routing through this one function guarantees they
// cannot drift.
func VariantTypeName(unionCppName, variantValue string) string {
	return casing.VariantTypeName(unionCppName, variantValue)
}

// QualifiedVariantTypeName is VariantTypeName for a union name that may carry a
// C++ namespace qualifier (e.g. "::ni::AIChannel").
func QualifiedVariantTypeName(unionCppName, variantValue string) string {
	return casing.QualifiedVariantTypeName(unionCppName, variantValue, "::")
}

// Namespace converts a C++ output path to its fully qualified namespace. Every C++
// plugin derives namespaces through this one function, so a header, its JSON codec,
// its proto translators, its actions, and its constants cannot disagree.
func Namespace(outputPath string) string {
	parts := strings.Split(outputPath, "/")
	var topLevel string
	rest := parts[len(parts)-1:]
	switch {
	case len(parts) >= 2 && parts[0] == "x" && parts[1] == "cpp":
		topLevel = "x"
		rest = parts[2:]
	case len(parts) >= 2 && parts[0] == "client" && parts[1] == "cpp":
		topLevel = "synnax"
		rest = parts[2:]
	case len(parts) >= 2 && parts[0] == "arc" && parts[1] == "cpp":
		topLevel = "arc"
		rest = parts[2:]
	case parts[0] == "driver":
		topLevel = "driver"
		rest = parts[1:]
	default:
		topLevel = "synnax"
	}

	if len(rest) == 0 {
		return topLevel
	}
	return topLevel + "::" + strings.Join(rest, "::")
}

// PBNamespace returns the C++ namespace of the protobuf package generated at
// pbOutputPath for the schema namespace. It mirrors the pb/types plugin, which
// takes the layer prefix from the path and the package name from the namespace:
// - For "core/pkg/{layer}/.../pb" -> "::{layer}::{namespace}::pb"
// - For "x/go/.../pb" -> "::x::{namespace}::pb".
func PBNamespace(pbOutputPath, namespace string) string {
	if pbOutputPath == "" {
		return "pb"
	}
	parts := strings.Split(pbOutputPath, "/")

	// Derive layer prefix (mirrors deriveLayerPrefix in pb/types)
	var prefix string
	switch {
	case len(parts) >= 3 && parts[0] == "core" && parts[1] == "pkg":
		prefix = parts[2] // e.g., "distribution", "service", "api"
	case len(parts) >= 1 && parts[0] != "":
		prefix = parts[0] // e.g., "x", "freighter"
	default:
		prefix = "synnax"
	}

	return fmt.Sprintf("::%s::%s::pb", prefix, namespace)
}

// VariantPBNamespace returns the C++ namespace of the protobuf message a union variant
// translates against, and the header that declares it. An inline variant's message
// belongs to its union, and any other variant's to its payload struct. cpp/types
// declares the variant's proto members and cpp/pb defines them, so both MUST derive the
// message here.
func VariantPBNamespace(
	union resolution.Type,
	v resolution.UnionVariant,
	payload resolution.Type,
) (namespace, header string) {
	owner := union
	if !v.Inline {
		owner = payload
	}
	path := output.GetPBPath(owner)
	return PBNamespace(path, owner.Namespace),
		fmt.Sprintf("%s/%s.pb.h", path, owner.Namespace)
}

// PBName returns the type's @pb name override, or its declared name.
func PBName(s resolution.Type) string {
	if domain, ok := s.Domains["pb"]; ok {
		for _, expr := range domain.Expressions {
			if expr.Name == "name" && len(expr.Values) > 0 {
				return expr.Values[0].StringValue
			}
		}
	}
	return s.Name
}

// screamingSnake renders a name in screaming snake case. It keeps lo.SnakeCase's word
// splitting so generated constants stay stable.
func screamingSnake(s string) string { return strings.ToUpper(lo.SnakeCase(s)) }

// EnumConstant renders the name of the constant for a value of a string enum.
func EnumConstant(enum, value string) string {
	return keywords.Escape(screamingSnake(enum) + "_" + screamingSnake(value))
}

// EnumValues returns the name of the array that holds the value of each member of the
// string enum enum, such as INTEGRATION_VALUES for Integration.
func EnumValues(enum string) string {
	return keywords.Escape(screamingSnake(enum) + "_VALUES")
}

// EnumIs returns the name of the function that reports whether a string is the value
// of a member of the string enum enum, such as is_integration for Integration.
func EnumIs(enum string) string {
	return keywords.Escape("is_" + casing.TypeSnake(enum))
}
