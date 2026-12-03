// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package enum provides utilities for working with enums in Oracle schemas.
package enum

import (
	"slices"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/oracle/plugin/cpp/keywords"
	"github.com/synnaxlabs/oracle/plugin/output"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/set"
)

// CollectReferenced collects unique enums referenced by struct fields that belong
// to the same schema file as the referencing structs. Enums of other schemas are
// excluded because they should be imported rather than generated locally.
// Returns a deduplicated slice of enum types based on QualifiedName.
func CollectReferenced(
	structs []resolution.Type,
	table *resolution.Table,
) []resolution.Type {
	seen := make(set.Set[string])
	var enums []resolution.Type
	files := make(set.Set[string])
	for _, s := range structs {
		files.Add(s.FilePath)
	}
	for _, s := range structs {
		form, ok := s.Form.(resolution.StructForm)
		if !ok {
			continue
		}
		for _, f := range form.Fields {
			collectEnumsFromTypeRef(f.Type, table, seen, &enums, files)
		}
	}
	return enums
}

// collectEnumsFromTypeRef recursively collects enums from a type reference,
// filtering to only include enums whose schema file is in the allowed set.
func collectEnumsFromTypeRef(
	ref resolution.TypeRef,
	table *resolution.Table,
	seen set.Set[string],
	enums *[]resolution.Type,
	files set.Set[string],
) {
	// Check type args first (for generic types like Array<EnumType>)
	for _, arg := range ref.TypeArgs {
		collectEnumsFromTypeRef(arg, table, seen, enums, files)
	}

	// Handle type parameters with defaults (e.g., V extends Variant = Variant)
	// When a field has a type param, check if it has a default and collect from that
	if ref.IsTypeParam() && ref.TypeParam != nil && ref.TypeParam.HasDefault() {
		collectEnumsFromTypeRef(*ref.TypeParam.Default, table, seen, enums, files)
		return
	}

	resolved, _, ok := resolution.Dealias(ref, table)
	if !ok {
		return
	}
	if _, isEnum := resolved.Form.(resolution.EnumForm); isEnum {
		if !seen.Contains(resolved.QualifiedName) &&
			files.Contains(resolved.FilePath) {
			seen.Add(resolved.QualifiedName)
			*enums = append(*enums, resolved)
		}
	}
}

// PathFunc is a function that returns the output path for a type.
type PathFunc func(typ resolution.Type, table *resolution.Table) string

// FindOutputPath finds the output path for an enum type.
// First checks if the enum has its own output domain, then falls back to
// searching for a struct in the same namespace that has an output domain.
// domainName specifies which domain to look up (e.g., "ts", "py").
func FindOutputPath(
	e resolution.Type,
	table *resolution.Table,
	domainName string,
) string {
	if path := output.GetPath(e, domainName); path != "" {
		return path
	}
	// Fall back to a struct declared in the same schema file. Filtering by
	// FilePath in addition to Namespace prevents schemas that happen to
	// share a namespace name (e.g., schemas/text.oracle and
	// schemas/arc/text.oracle, both deriving namespace 'text') from leaking
	// each other's output paths.
	for _, s := range table.StructTypes() {
		if s.Namespace == e.Namespace && s.FilePath == e.FilePath {
			if path := output.GetPath(s, domainName); path != "" {
				return path
			}
		}
	}
	return ""
}

func makePathFunc(domainName string) PathFunc {
	return func(typ resolution.Type, table *resolution.Table) string {
		return FindOutputPath(typ, table, domainName)
	}
}

// CollectWithOwnOutput collects enum types that have their own output domain defined.
// These are standalone enums not just referenced by structs.
func CollectWithOwnOutput(
	allEnums []resolution.Type,
	domainName string,
) []resolution.Type {
	var result []resolution.Type
	for _, e := range allEnums {
		if output.GetPath(e, domainName) != "" && !output.IsOmitted(e, domainName) {
			result = append(result, e)
		}
	}
	return result
}

// FindPBOutputPath returns the pb output directory for an enum, or "" when
// the enum has not opted into pb output via its own @pb directive (most often
// inherited from a file-level @pb). Membership is anchored to the enum's own
// FilePath so two schemas that derive the same namespace from different files
// do not leak each other's pb output paths.
func FindPBOutputPath(e resolution.Type, table *resolution.Table) string {
	if !output.HasPB(e) {
		return ""
	}
	if path := output.GetPBPath(e); path != "" {
		return path
	}
	for _, s := range table.StructTypes() {
		if s.Namespace == e.Namespace && s.FilePath == e.FilePath {
			if path := output.GetPBPath(s); path != "" {
				return path
			}
		}
	}
	return ""
}

// CollectNamespaceEnums returns the enums of namespace that CollectOutputEnums returns
// for outputPath.
func CollectNamespaceEnums(
	namespace, outputPath string,
	table *resolution.Table,
	domainName string,
	pathFunc PathFunc,
) []resolution.Type {
	return slices.DeleteFunc(
		CollectOutputEnums(outputPath, table, domainName, pathFunc),
		func(e resolution.Type) bool { return e.Namespace != namespace },
	)
}

// CollectOutputEnums returns each enum that generates at outputPath and is not omitted
// in domainName, from every schema, once each. pathFunc finds the output of an enum,
// and nil uses FindOutputPath.
func CollectOutputEnums(
	outputPath string,
	table *resolution.Table,
	domainName string,
	pathFunc PathFunc,
) []resolution.Type {
	if pathFunc == nil {
		pathFunc = makePathFunc(domainName)
	}
	var result []resolution.Type
	seen := make(set.Set[string])
	for _, e := range table.EnumTypes() {
		if output.IsOmitted(e, domainName) || seen.Contains(e.QualifiedName) {
			continue
		}
		if pathFunc(e, table) == outputPath {
			seen.Add(e.QualifiedName)
			result = append(result, e)
		}
	}
	return result
}

// PBValueName returns the protobuf name of the value of an enum. A name that a platform
// macro holds takes a _VALUE suffix, since protoc writes C++ enumerators with the
// protobuf names, and buf lint refuses a trailing underscore.
func PBValueName(enum, value string) string {
	name := strings.ToUpper(lo.SnakeCase(enum) + "_" + lo.SnakeCase(value))
	if keywords.Escape(name) != name {
		return name + "_VALUE"
	}
	return name
}
