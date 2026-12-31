// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package query generates gorp Retrieve query wrappers from Oracle schema definitions.
package query

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"text/template"

	"github.com/samber/lo"
	"github.com/synnaxlabs/oracle/domain/doc"
	groupdomain "github.com/synnaxlabs/oracle/domain/group"
	"github.com/synnaxlabs/oracle/domain/key"
	refdomain "github.com/synnaxlabs/oracle/domain/ref"
	"github.com/synnaxlabs/oracle/plugin"
	plugindomain "github.com/synnaxlabs/oracle/plugin/domain"
	"github.com/synnaxlabs/oracle/plugin/enum"
	"github.com/synnaxlabs/oracle/plugin/go/internal/imports"
	"github.com/synnaxlabs/oracle/plugin/go/internal/matcher"
	"github.com/synnaxlabs/oracle/plugin/go/internal/naming"
	goprimitives "github.com/synnaxlabs/oracle/plugin/go/primitives"
	"github.com/synnaxlabs/oracle/plugin/go/types"
	"github.com/synnaxlabs/oracle/plugin/gomod"
	"github.com/synnaxlabs/oracle/plugin/output"
	"github.com/synnaxlabs/oracle/plugin/resolver"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/pluralize"
	"github.com/synnaxlabs/x/set"
)

// Plugin generates gorp Retrieve query wrappers for structs annotated with @retrieve.
type Plugin struct{ Options Options }

// Options configures the go/query plugin.
type Options struct {
	FilenamePattern string
}

// DefaultOptions returns the default plugin options.
func DefaultOptions() Options {
	return Options{FilenamePattern: "retrieve.gen.go"}
}

// New creates a new go/query plugin with the given options.
func New(opts Options) *Plugin { return &Plugin{Options: opts} }

// Name returns the plugin identifier.
func (p *Plugin) Name() string { return "go/query" }

// Domains returns the domains this plugin handles.
func (p *Plugin) Domains() []string { return []string{"go"} }

// Requires returns plugin dependencies.
func (p *Plugin) Requires() []string { return []string{"go/types"} }

// outputEntry holds the @retrieve types of one output path.
type outputEntry struct {
	path    string
	structs []resolution.Type
	// roots are the @retrieve references types, which several can share.
	roots []resolution.Type
}

// Generate produces retrieve.gen.go files for structs and unions with a @retrieve
// annotation.
func (p *Plugin) Generate(req *plugin.Request) (*plugin.Response, error) {
	resp := &plugin.Response{Files: make([]plugin.File, 0)}
	table := req.Resolutions

	entries := make(map[string]*outputEntry)
	searched := make(set.Set[fieldDecl])
	referenced := make(set.Set[fieldDecl])
	targets := refdomain.NewTargets(table)
	if err := checkNamespacedRetrieves(table); err != nil {
		return nil, err
	}

	for _, typ := range slices.Concat(table.StructTypes(), table.UnionTypes()) {
		if plugindomain.HasDomainFromType(typ, "search") {
			return nil, errors.Newf(
				"%s: @search goes on the fields to search, not on the type",
				typ.QualifiedName,
			)
		}
		if !plugindomain.HasDomainFromType(typ, "retrieve") {
			continue
		}
		outputPath := output.GetPath(typ, "go")
		if outputPath == "" {
			continue
		}
		e, ok := entries[outputPath]
		if !ok {
			e = &outputEntry{path: outputPath}
			entries[outputPath] = e
		}
		root := plugindomain.HasExprFromType(typ, "retrieve", "references")
		if err := addReadFields(typ, root, table, searched, referenced); err != nil {
			return nil, err
		}
		if root {
			e.roots = append(e.roots, typ)
		} else {
			e.structs = append(e.structs, typ)
		}
	}

	if err := checkFieldReaders(table, searched, referenced); err != nil {
		return nil, err
	}

	for _, e := range entries {
		file, err := p.generateOutput(e, req, targets)
		if err != nil {
			return nil, err
		}
		resp.Files = append(resp.Files, file)
	}

	return resp, nil
}

// generateOutput returns the retrieve file of the output e.
func (p *Plugin) generateOutput(
	e *outputEntry,
	req *plugin.Request,
	targets refdomain.Targets,
) (plugin.File, error) {
	// Every entry emits the same Retrieve, Filter, and MatchKeys names.
	if len(e.structs) > 1 {
		return plugin.File{}, errors.Newf(
			"%s: only one @retrieve type is allowed per output, found %d",
			e.path,
			len(e.structs),
		)
	}
	content, err := generateRetrieveFile(
		e.path,
		e.structs,
		e.roots,
		req.Resolutions,
		targets,
		req.RepoRoot,
	)
	if err != nil {
		return plugin.File{}, errors.Wrapf(err, "failed to generate %s", e.path)
	}
	return plugin.File{
		Path:    fmt.Sprintf("%s/%s", e.path, p.Options.FilenamePattern),
		Content: content,
	}, nil
}

// addReadFields adds the fields that the @retrieve type typ searches to searched, and
// the @ref fields that it stores to referenced. A root, a type with @retrieve
// references, adds only its @ref fields.
func addReadFields(
	typ resolution.Type,
	root bool,
	table *resolution.Table,
	searched, referenced set.Set[fieldDecl],
) error {
	if !root {
		addDeclared(typ, table, "search", searched)
		sw := newSearchWalker(table)
		if _, err := sw.walk(typ); err != nil {
			return err
		}
		searched.Add(sw.declared.Slice()...)
		addDeclared(typ, table, "ref", referenced)
	}
	w := newRefWalker(table)
	if _, err := w.walk(typ); err != nil {
		return err
	}
	referenced.Add(w.declared.Slice()...)
	return nil
}

// checkFieldReaders returns an error for a @search field that no @retrieve type reads,
// in searched, and for a @ref field that no @retrieve type stores, in referenced.
func checkFieldReaders(
	table *resolution.Table,
	searched, referenced set.Set[fieldDecl],
) error {
	for _, typ := range table.StructTypes() {
		form := resolution.MustForm[resolution.StructForm](typ)
		inherited := resolution.InheritedFields(form.Extends, table)
		for _, f := range form.Fields {
			// An inherited @search is checked on the parent that declares it.
			if parent, ok := inherited[f.Name]; ok &&
				plugindomain.HasDomainFromField(parent, "search") {
				continue
			}
			if plugindomain.HasDomainFromField(f, "search") &&
				!searched.Contains(fieldDecl{typ: typ.QualifiedName, field: f.Name}) {
				return errors.Newf(
					"%s: @search field %s needs a @retrieve type to read it",
					typ.QualifiedName,
					f.Name,
				)
			}
			if _, ok := inherited[f.Name]; !ok &&
				plugindomain.HasDomainFromField(f, "ref") &&
				!referenced.Contains(fieldDecl{typ: typ.QualifiedName, field: f.Name}) {
				return errors.Newf(
					"%s: @ref field %s needs a @retrieve type to store it",
					typ.QualifiedName,
					f.Name,
				)
			}
		}
	}
	return nil
}

// filterInfo holds extracted data about a field with a matcher.
type filterInfo struct {
	FieldName  string // oracle field name
	GoName     string // PascalCase
	Access     string // selector that reads the field from an entry
	Func       string // matcher function name
	GoType     string // resolved Go type (full type, including Array<...> if a slice)
	ElemGoType string // resolved Go type of the slice element (only set when IsSlice)
	IsScalar   bool   // the matcher takes one value
	IsBool     bool   // underlying primitive is bool
	IsSlice    bool   // field is a slice/array; emit a contains-style filter
	// IndexFieldName is the camelCase field name on the per-Retrieve indexes struct if
	// the same field also carries @index. When non-empty, the generated MatchX /
	// MatchXs routes through r.indexes.<IndexFieldName> instead of a bespoke scan
	// closure. Empty means no index on this field.
	IndexFieldName string
	// IndexTextual is true when that index holds compare.TextKey of the value, so the
	// filter narrows by the index and then keeps only exact matches.
	IndexTextual bool
	// IgnoresCase is true for a handle. Two handles that differ only in case are one,
	// so
	// the filter compares compare.TextKey of each.
	IgnoresCase bool
	// Ref is the reference the field holds, if it carries @ref. The generated filter
	// then routes through the reference's index.
	Ref *refInfo
	// Value reads the field's value from an entry e, after Guard holds.
	Value string
	// Elems reads the elements of a slice or fixed-size array field as a slice, after
	// Guard holds. It is set only when IsSlice.
	Elems string
	// IsArrayValue is true when the field is a required fixed-size array. Elems then
	// slices a local copy, since a union's Base() returns a value with no address.
	IsArrayValue bool
	// Guard is the condition, joined by &&, that e holds the field. It is empty when
	// every entry holds it.
	Guard string
	// HasFunc is the matcher that selects entries by whether they hold the field. It
	// is empty when the field is not optional.
	HasFunc string
}

// indexInfo holds extracted data about an @index-annotated field. Emitted as a
// constructor function (newXIndex) and a field on the per-Retrieve indexes struct that
// the Service constructs once and threads onto every Retrieve.
type indexInfo struct {
	FieldName   string // oracle field name (e.g. "created_at")
	GoName      string // PascalCase field name (e.g. "CreatedAt")
	Access      string // selector that reads the field from an entry
	GoType      string // Go type of the indexed value (e.g. "telem.TimeStamp")
	ValueGoType string // Go type of the field's value, which GoType keys for Text
	StructField string // camelCase field on the indexes struct (e.g. "createdAt")
	Kind        string // "lookup", "sorted", or "unique"
	// Textual is true for a sorted index on a string, which holds compare.TextKey of
	// the value.
	Textual bool
	// Rank holds the Go constants of an enum's members in the order of a sorted index.
	Rank []string
	// Then is the text field that orders entries with the same member, set with Rank.
	Then *indexInfo
	// Fallback is the selector of the text field whose value stands in for an empty
	// value of a sorted index. It is empty when none does.
	Fallback string
	// FallbackName is the name of the Fallback field.
	FallbackName string
	// Space is the space of a unique index, in which no two entries hold one value.
	Space string
	// Optional is true when a unique index holds an optional field, whose entries
	// without a value it skips.
	Optional bool
}

// IsSorted reports whether the index is a sorted index. Used by the template
// to decide whether to emit an OrderBy helper.
func (i indexInfo) IsSorted() bool { return i.Kind == "sorted" }

// Order describes the order of a sorted index.
func (i indexInfo) Order() string {
	if i.Then != nil {
		return i.FieldName + ", then by " + i.Then.Order()
	}
	order := i.FieldName + lo.Ternary(i.Textual, " in lower case", "")
	if i.Fallback != "" {
		order += ", or by " + i.FallbackName + " where that is empty"
	}
	return order
}

// IsUnique reports whether the index refuses a value that another entry holds.
func (i indexInfo) IsUnique() bool { return i.Kind == "unique" }

// Type returns the name of the Gorp type of the index.
func (i indexInfo) Type() string {
	switch i.Kind {
	case "sorted":
		return "SortedIndex"
	case "unique":
		return "UniqueIndex"
	}
	return "LookupIndex"
}

// searchInfo holds extracted data about a @search-annotated field.
type searchInfo struct {
	Access string // selector that reads the field from an entry
	// IsString is false when the field's type is not the string primitive itself, so
	// the generated code converts it.
	IsString bool
	// Secondary is true for a field marked @search secondary, whose matches rank below
	// the matches of the other @search fields.
	Secondary bool
}

// retrieveInfo holds extracted data about a @retrieve-annotated struct.
type retrieveInfo struct {
	// TableName is the type's @resource type, which names its table for references.
	TableName string
	// Name is the Go name of the retrieved type, with no type arguments.
	Name string
	// AnyArgs passes any for each type parameter of an indexes-only generic type, whose
	// table holds records of every type argument.
	AnyArgs string
	// Params declares the type parameters of a generic type, such as [D any], and Args
	// passes them, such as [D]. Both are empty for a type with none.
	Params, Args string
	// GoName is the Go type of a record in the table.
	GoName string
	entryForm
	// Noun names one record in docs: the type's @retrieve noun, or its lowercase
	// name.
	Noun     string
	KeyType  string
	IsCustom bool // user defines the struct (@retrieve custom)
	// IndexesOnly is true under @retrieve indexes: the service writes its own Retrieve
	// and matchers, so only the indexes are generated.
	IndexesOnly bool
	// Filtered is true when a filter definition targets the table, whose generated
	// Apply skips missing keys.
	Filtered bool
	Filters  []filterInfo
	Indexes  []indexInfo
	Refs     []refInfo
	// NestedRefs are the references the type holds below its top-level fields.
	NestedRefs []nestedRef
	Search     []searchInfo
	// SearchText is the body of the function that returns the text of an entry, and
	// SecondaryText of the one that returns its secondary text, or empty when the type
	// has no @search secondary field.
	SearchText, SecondaryText string
	// Sibling is the sibling index of a record whose group field is @group namespaced,
	// or nil.
	Sibling *siblingInfo
	// Place is the sibling index of a record whose name is @index sibling, or nil.
	Place *siblingPlace
	// HandlePlace is the sibling index of a record whose handle is @index sibling, or
	// nil.
	HandlePlace *siblingPlace
}

// entryForm renders the entry type that a table of records of a Go type holds: a
// pointer to the type.
type entryForm struct {
	// name is the Go type of a record.
	name string
}

// Entry returns the entry type of the table.
func (f entryForm) Entry() string { return f.EntryOf(f.name) }

// Param declares the parameter of a function that Gorp passes an entry.
func (f entryForm) Param() string { return "e *" + f.name }

// EntryOf returns the entry type of a table of records of the Go type name.
func (f entryForm) EntryOf(name string) string { return "*" + name }

// siblingInfo is the sibling index that keeps the names of a namespaced record unique
// among the records and the groups in its group.
type siblingInfo struct {
	// Group qualifies the names of the group package, such as "group.", or is empty in
	// that package.
	Group string
	// Scope is the constant of the scope of the groups that hold the record.
	Scope string
	// Field is the Go field that holds the record's group, and Optional is true when it
	// is a pointer.
	Field    string
	Optional bool
	// Project is the Go field that holds the record's project, which places the record
	// when it is in no group. It is empty when the record has none, or is always in a
	// group. ProjectOptional is true when it is a pointer.
	Project         string
	ProjectOptional bool
	// Name is the Go field that holds the record's name. NameOptional is true when it
	// is a pointer, and NameDistinct is true when its type is a distinct string type.
	Name         string
	NameOptional bool
	NameDistinct bool
}

// HasSearch reports whether the retrieve declared any @search fields.
func (r retrieveInfo) HasSearch() bool { return len(r.Search) > 0 }

// HasIndexes reports whether the retrieve declared any @index, @ref, or @search fields.
// Used by the template to gate the indexes struct.
func (r retrieveInfo) HasIndexes() bool {
	return len(r.Indexes) > 0 || len(r.Refs) > 0 || len(r.NestedRefs) > 0 ||
		r.HasSearch() || r.Sibling != nil || r.Place != nil || r.HandlePlace != nil
}

// HasRefs reports whether the type holds any reference.
func (r retrieveInfo) HasRefs() bool { return len(r.Refs) > 0 || len(r.NestedRefs) > 0 }

// allRefs returns each reference of the type, on a top-level field or below one.
func (r retrieveInfo) allRefs() []refInfo {
	return slices.Concat(r.Refs, refInfos(r.NestedRefs))
}

// Inputs returns the inputs that the references read.
func (r retrieveInfo) Inputs() []refInput { return refInputs(r.allRefs()) }

// needsErrors reports whether the generated code makes a validation error.
func (r retrieveInfo) needsErrors() bool {
	return lo.SomeBy(r.allRefs(), refInfo.checks)
}

// idRef returns the first @ref field that holds resource IDs. A union's base fields
// declare their references through NestedRefs, so their filters carry the field.
func (r retrieveInfo) idRef() (refInfo, bool) {
	for _, ref := range r.Refs {
		if ref.IsID {
			return ref, true
		}
	}
	for _, f := range r.Filters {
		if f.Ref != nil && f.Ref.IsID {
			return *f.Ref, true
		}
	}
	return refInfo{}, false
}

// IDGoType returns the Go type of a resource ID, as the first @ref field that holds
// resource IDs resolves it.
func (r retrieveInfo) IDGoType() string {
	ref, _ := r.idRef()
	return ref.ElemGoType
}

// HasIDRefs reports whether any @ref field holds resource IDs.
func (r retrieveInfo) HasIDRefs() bool {
	_, ok := r.idRef()
	return ok
}

// needsSlices reports whether the generated code calls the slices package.
func (r retrieveInfo) needsSlices() bool {
	return lo.SomeBy(r.Filters, func(f filterInfo) bool {
		return f.Ref == nil && f.IsSlice
	}) || lo.SomeBy(r.Refs, func(ref refInfo) bool {
		// Only the Detach and the Drop of an array reference call the slices package.
		return ref.IsSlice && (ref.Detaches() || ref.Drops())
	}) || lo.SomeBy(r.NestedRefs, func(ref nestedRef) bool { return ref.usesSlices })
}

// needsMaps reports whether the generated code calls the maps package.
func (r retrieveInfo) needsMaps() bool {
	return lo.SomeBy(r.NestedRefs, func(ref nestedRef) bool { return ref.usesMaps })
}

// needsStrconv reports whether the generated code calls the strconv package.
func (r retrieveInfo) needsStrconv() bool {
	return lo.SomeBy(r.Refs, func(ref refInfo) bool { return ref.IsSlice }) ||
		lo.SomeBy(r.NestedRefs, func(ref nestedRef) bool { return ref.usesStrconv })
}

// needsFmt reports whether the generated code calls the fmt package.
func (r retrieveInfo) needsFmt() bool {
	return lo.SomeBy(r.NestedRefs, func(ref nestedRef) bool { return ref.usesFmt })
}

// needsSet reports whether the generated code calls the set package.
func (r retrieveInfo) needsSet() bool {
	return lo.SomeBy(r.Filters, func(f filterInfo) bool {
		if f.Ref != nil || f.IsScalar {
			return false
		}
		if f.IgnoresCase {
			return !f.IndexTextual
		}
		return f.IndexFieldName == "" || f.IndexTextual
	})
}

// filtersByTextKey reports whether a generated filter calls compare.TextKey.
func (r retrieveInfo) filtersByTextKey() bool {
	return lo.SomeBy(r.Filters, func(f filterInfo) bool { return f.IgnoresCase })
}

// HasSortedIndex reports whether the retrieve declared any @index sorted fields. Used
// by the template to gate the Order closure type, the Retrieve.OrderBy method, and the
// per-field OrderByX free functions.
func (r retrieveInfo) HasSortedIndex() bool {
	for _, idx := range r.Indexes {
		if idx.IsSorted() {
			return true
		}
	}
	return false
}

func generateRetrieveFile(
	outputPath string,
	structs []resolution.Type,
	roots []resolution.Type,
	table *resolution.Table,
	targets refdomain.Targets,
	repoRoot string,
) ([]byte, error) {
	content, conflicts, err := renderRetrieveFile(
		outputPath, structs, roots, table, targets, repoRoot, nil,
	)
	if err != nil || len(conflicts) == 0 {
		return content, err
	}
	// Two packages with one name derive the same alias. Rebind them and render again.
	var conflicted []string
	for _, paths := range conflicts {
		conflicted = append(conflicted, paths...)
	}
	overrides := naming.ImportAliases(
		conflicted,
		gomod.ResolveImportPath(outputPath, repoRoot, gomod.DefaultModulePrefix),
	)
	content, conflicts, err = renderRetrieveFile(
		outputPath, structs, roots, table, targets, repoRoot, overrides,
	)
	if err == nil && len(conflicts) > 0 {
		return nil, errors.Newf(
			"unresolvable import alias conflicts in %s: %v", outputPath, conflicts,
		)
	}
	return content, err
}

// renderRetrieveFile renders the retrieve file of outputPath, binding each import path
// in aliasOverrides to its alias. It returns the import paths that requested one alias.
func renderRetrieveFile(
	outputPath string,
	structs []resolution.Type,
	roots []resolution.Type,
	table *resolution.Table,
	targets refdomain.Targets,
	repoRoot string,
	aliasOverrides map[string]string,
) ([]byte, map[string][]string, error) {
	pkg := naming.DerivePackageName(outputPath)
	imps := imports.NewManager()
	ctx := &resolver.Context{
		Table:                         table,
		OutputPath:                    outputPath,
		Namespace:                     slices.Concat(structs, roots)[0].Namespace,
		RepoRoot:                      repoRoot,
		DomainName:                    "go",
		SubstituteDefaultedTypeParams: true,
	}
	r := &resolver.Resolver{
		Formatter: types.GoFormatter(),
		ImportResolver: &types.GoImportResolver{
			RepoRoot:       repoRoot,
			CurrentPackage: pkg,
			AliasOverrides: aliasOverrides,
		},
		ImportAdder:     imps,
		PrimitiveMapper: goprimitives.Mapper(),
	}
	infos, refRoots, err := extractInfos(
		structs, roots, table, targets, r, ctx, imps, aliasOverrides,
	)
	if err != nil || (len(infos) == 0 && len(refRoots) == 0) {
		return nil, nil, err
	}
	addImports(imps, infos, refRoots, repoRoot)
	data := &templateData{
		Package:    pkg,
		Retrieves:  infos,
		References: refRoots,
		Manager:    imps,
	}
	var buf bytes.Buffer
	if err := retrieveTemplate.Execute(&buf, data); err != nil {
		return nil, nil, err
	}
	return buf.Bytes(), imps.Conflicts(), nil
}

// extractInfos returns the retrieves of structs and the references of roots.
func extractInfos(
	structs []resolution.Type,
	roots []resolution.Type,
	table *resolution.Table,
	targets refdomain.Targets,
	r *resolver.Resolver,
	ctx *resolver.Context,
	imps *imports.Manager,
	aliasOverrides map[string]string,
) ([]retrieveInfo, []referencesInfo, error) {
	groups, err := groupdomain.Extract(table)
	if err != nil {
		return nil, nil, err
	}
	var infos []retrieveInfo
	for _, typ := range structs {
		info, err := extractRetrieveInfo(typ, table, targets, r, ctx)
		if err != nil {
			return nil, nil, err
		}
		if info != nil {
			info.Sibling = newSiblingInfo(
				typ,
				groups,
				ctx.OutputPath,
				ctx.RepoRoot,
				table,
				imps,
				aliasOverrides,
			)
			place := func(field string) (*siblingPlace, error) {
				return placeOf(
					typ,
					field,
					info.TableName,
					groups,
					r,
					ctx,
					table,
					imps,
					aliasOverrides,
				)
			}
			if info.Place, err = place(nameField); err != nil {
				return nil, nil, err
			}
			if info.HandlePlace, err = place(handleField); err != nil {
				return nil, nil, err
			}
			infos = append(infos, *info)
		}
	}
	var refRoots []referencesInfo
	for _, typ := range roots {
		info, err := extractReferencesInfo(typ, table, targets, r, ctx)
		if err != nil {
			return nil, nil, err
		}
		refRoots = append(refRoots, info)
	}
	return infos, refRoots, nil
}

// addImports adds to imps the packages that the retrieves of infos and the references
// of refRoots call.
func addImports(
	imps *imports.Manager,
	infos []retrieveInfo,
	refRoots []referencesInfo,
	repoRoot string,
) {
	// addX adds the package name of x/go.
	addX := func(name string) {
		imps.AddInternal(name, gomod.ResolveImportPath(
			"x/go/"+name,
			repoRoot,
			gomod.DefaultModulePrefix,
		))
	}
	// Every reference has a Retarget, which takes a context.
	if lo.SomeBy(infos, func(i retrieveInfo) bool {
		return !i.IndexesOnly || i.HasRefs()
	}) || lo.SomeBy(refRoots, func(r referencesInfo) bool { return len(r.Refs) > 0 }) {
		imps.AddExternal("context")
	}
	imps.AddInternal(
		"gorp",
		gomod.ResolveImportPath("gorp", repoRoot, gomod.DefaultModulePrefix),
	)

	if lo.SomeBy(infos, func(i retrieveInfo) bool {
		return i.filtersByTextKey() ||
			lo.SomeBy(i.Indexes, func(idx indexInfo) bool { return idx.Textual })
	}) {
		addX("compare")
	}
	if lo.SomeBy(infos, func(i retrieveInfo) bool {
		return lo.SomeBy(
			i.Indexes,
			func(idx indexInfo) bool { return idx.Fallback != "" },
		)
	}) {
		imps.AddExternal("cmp")
	}
	if lo.SomeBy(infos, retrieveInfo.needsSlices) ||
		lo.SomeBy(refRoots, referencesInfo.needsSlices) {
		imps.AddExternal("slices")
	}
	if lo.SomeBy(infos, retrieveInfo.needsMaps) ||
		lo.SomeBy(refRoots, referencesInfo.needsMaps) {
		imps.AddExternal("maps")
	}
	if lo.SomeBy(infos, retrieveInfo.needsStrconv) ||
		lo.SomeBy(refRoots, referencesInfo.needsStrconv) {
		imps.AddExternal("strconv")
	}
	if lo.SomeBy(infos, retrieveInfo.needsFmt) ||
		lo.SomeBy(refRoots, referencesInfo.needsFmt) {
		imps.AddExternal("fmt")
	}
	if lo.SomeBy(infos, retrieveInfo.needsErrors) ||
		lo.SomeBy(refRoots, referencesInfo.needsErrors) {
		addX("errors")
		addX("validate")
	}
	if lo.SomeBy(infos, retrieveInfo.needsSet) {
		addX("set")
	}
}

// checkNamespacedRetrieves returns an error when the record of a @group namespaced
// member has no @retrieve, since the indexes of its retrieve hold its sibling index.
func checkNamespacedRetrieves(table *resolution.Table) error {
	groups, err := groupdomain.Extract(table)
	if err != nil || groups == nil {
		return err
	}
	for _, m := range groups.Members {
		if m.Namespaced && (!plugindomain.HasDomainFromType(m.Record, "retrieve") ||
			plugindomain.HasExprFromType(m.Record, "retrieve", "references")) {
			return errors.Newf(
				"%s: @group namespaced needs @retrieve on the record, whose indexes "+
					"hold its sibling index",
				m.Record.QualifiedName,
			)
		}
	}
	return nil
}

// newSiblingInfo returns the sibling index of typ when its group field is @group
// namespaced, and adds the imports that the index needs to imps. It returns nil
// otherwise.
func newSiblingInfo(
	typ resolution.Type,
	groups *groupdomain.Data,
	outputPath, repoRoot string,
	table *resolution.Table,
	imps *imports.Manager,
	aliasOverrides map[string]string,
) *siblingInfo {
	if groups == nil {
		return nil
	}
	i := slices.IndexFunc(groups.Members, func(m groupdomain.Member) bool {
		return m.Namespaced && m.Record.QualifiedName == typ.QualifiedName
	})
	if i < 0 {
		return nil
	}
	m := groups.Members[i]
	qualify := qualifier(outputPath, repoRoot, imps, aliasOverrides)
	enumPath := enum.FindOutputPath(groups.Enum, table, "go")
	fields := resolution.UnifiedFields(typ, table)
	named := func(name string) int {
		return slices.IndexFunc(fields, func(f resolution.Field) bool {
			return f.Name == name
		})
	}
	// The name of a record with a handle is free text that can repeat.
	at := named(handleField)
	if at < 0 {
		at = named("name")
	}
	name := fields[at]
	info := &siblingInfo{
		Group: qualify(output.GetPath(groups.Record, "go")),
		Scope: qualify(enumPath) + naming.GetGoName(groups.Enum) +
			naming.ToPascalCase(m.Scope.Name),
		Field:        naming.GetFieldName(m.Field),
		Optional:     m.Field.Optional,
		Name:         naming.GetFieldName(name),
		NameOptional: name.Optional,
		NameDistinct: isDistinct(name.Type, table),
	}
	if i := slices.IndexFunc(fields, func(f resolution.Field) bool {
		return f.Name == "project" && f.Type.Name == projectKeyType
	}); i >= 0 && m.Field.Optional {
		info.Project = naming.GetFieldName(fields[i])
		info.ProjectOptional = fields[i].Optional
	}
	return info
}

// qualifier returns a function that returns the prefix of the names of the package at
// path, such as "group.", and adds its import to imps. The prefix is empty for the
// package at outputPath.
func qualifier(
	outputPath, repoRoot string,
	imps *imports.Manager,
	aliasOverrides map[string]string,
) func(path string) string {
	return func(path string) string {
		if path == outputPath {
			return ""
		}
		importPath := gomod.ResolveImportPath(path, repoRoot, gomod.DefaultModulePrefix)
		alias, ok := aliasOverrides[importPath]
		if !ok {
			alias = naming.DerivePackageName(path)
		}
		imps.AddInternal(alias, importPath)
		return alias + "."
	}
}

// isDistinct reports whether ref names a distinct type, through any aliases.
func isDistinct(ref resolution.TypeRef, table *resolution.Table) bool {
	for !resolution.IsPrimitive(ref.Name) {
		typ, ok := table.Get(ref.Name)
		if !ok {
			return false
		}
		alias, ok := typ.Form.(resolution.AliasForm)
		if !ok {
			_, distinct := typ.Form.(resolution.DistinctForm)
			return distinct
		}
		ref = alias.Target
	}
	return false
}

func extractRetrieveInfo(
	typ resolution.Type,
	table *resolution.Table,
	targets refdomain.Targets,
	r *resolver.Resolver,
	ctx *resolver.Context,
) (*retrieveInfo, error) {
	allFields, ok := resolution.RecordFields(typ, table)
	if !ok {
		return nil, nil
	}
	indexesOnly := plugindomain.HasExprFromType(typ, "retrieve", "indexes")
	c, err := newFieldCollector(typ, table, targets, r, ctx, indexesOnly)
	if err != nil {
		return nil, err
	}
	keyType, ok := retrieveKeyType(typ, allFields, r, ctx)
	if !ok {
		return nil, errors.Newf(
			"%s: @retrieve needs a @key field or a @retrieve key",
			typ.QualifiedName,
		)
	}
	name := naming.GetGoName(typ)
	anyArgs, typeArgs, typeParams, err := retrieveTypeArgs(typ, indexesOnly)
	if err != nil {
		return nil, err
	}
	entry := entryForm{name: name + anyArgs}
	if err := c.collect(allFields, keyType, entry); err != nil {
		return nil, err
	}
	info := &retrieveInfo{
		TableName:   c.ownTable,
		Name:        name,
		AnyArgs:     anyArgs,
		Params:      typeParams,
		Args:        typeArgs,
		GoName:      name + anyArgs,
		entryForm:   entry,
		Noun:        retrieveNoun(typ, name),
		KeyType:     keyType,
		IsCustom:    plugindomain.HasExprFromType(typ, "retrieve", "custom"),
		IndexesOnly: indexesOnly,
		Filtered:    isFilterTarget(typ, table),
		Filters:     c.filters,
		Indexes:     c.indexes,
		Refs:        c.refs,
		NestedRefs:  c.nested,
		Search:      c.search,
	}
	info.SearchText, info.SecondaryText = c.searchBodies()
	if indexesOnly && !info.HasIndexes() {
		return nil, errors.Newf(
			"%s: @retrieve indexes needs a field with @index, @ref, or @search",
			typ.QualifiedName,
		)
	}
	return info, nil
}

func retrieveNoun(typ resolution.Type, name string) string {
	if noun, ok := resolution.RetrieveNoun(typ); ok {
		return noun
	}
	return strings.ToLower(name)
}

func newFieldCollector(
	typ resolution.Type,
	table *resolution.Table,
	targets refdomain.Targets,
	r *resolver.Resolver,
	ctx *resolver.Context,
	indexesOnly bool,
) (*fieldCollector, error) {
	matchers, err := matcher.List(typ, table)
	if err != nil {
		return nil, err
	}
	return &fieldCollector{
		typ:         typ,
		table:       table,
		targets:     targets,
		r:           r,
		ctx:         ctx,
		indexesOnly: indexesOnly,
		ownTable:    plugindomain.GetStringFromType(typ, "resource", "type"),
		byField: lo.KeyBy(
			matchers,
			func(m matcher.Matcher) string { return m.Field.Name },
		),
	}, nil
}

// retrieveKeyType resolves the Go type of the table key. A struct-level
// `@retrieve key "TypeName"` override wins, for an entry whose GorpKey is computed
// rather than stored (e.g. channel.Channel). Otherwise the first `@key` field sets it.
// It returns false when the type has neither.
func retrieveKeyType(
	typ resolution.Type,
	fields []resolution.Field,
	r *resolver.Resolver,
	ctx *resolver.Context,
) (string, bool) {
	if keyRef, ok := resolution.RetrieveKey(typ); ok {
		return r.ResolveTypeRef(keyRef, ctx), true
	}
	for _, f := range fields {
		if plugindomain.HasDomainFromField(f, "key") {
			return r.ResolveTypeRef(f.Type, ctx), true
		}
	}
	return "", false
}

// retrieveTypeArgs returns the type argument lists of a generic retrieved type: any for
// each parameter, the parameter names, and their declarations. All are empty for a type
// with no parameters.
func retrieveTypeArgs(
	typ resolution.Type,
	indexesOnly bool,
) (anyArgs, typeArgs, typeParams string, err error) {
	form, ok := typ.Form.(resolution.StructForm)
	if !ok {
		return "", "", "", nil
	}
	params := resolution.NonDefaultedTypeParams(form.TypeParams)
	if len(params) == 0 {
		return "", "", "", nil
	}
	if !indexesOnly {
		return "", "", "", errors.Newf(
			"%s: a generic @retrieve type needs @retrieve indexes",
			typ.QualifiedName,
		)
	}
	// The table of a generic type holds records of every type argument.
	anys := make([]string, len(params))
	names := make([]string, len(params))
	decls := make([]string, len(params))
	for i, tp := range params {
		anys[i], names[i], decls[i] = "any", tp.Name, tp.Name+" any"
	}
	return "[" + strings.Join(anys, ", ") + "]",
		"[" + strings.Join(names, ", ") + "]",
		"[" + strings.Join(decls, ", ") + "]",
		nil
}

// fieldCollector gathers the @filter, @index, @ref, and @search fields of a retrieved
// type. It resolves Go types only for fields that generate code, so retrieve.gen.go
// imports nothing it does not use.
type fieldCollector struct {
	typ         resolution.Type
	table       *resolution.Table
	targets     refdomain.Targets
	r           *resolver.Resolver
	ctx         *resolver.Context
	indexesOnly bool
	ownTable    string
	byField     map[string]matcher.Matcher
	sorts       []resolution.Sort
	nested      []nestedRef
	filters     []filterInfo
	indexes     []indexInfo
	refs        []refInfo
	search      []searchInfo
	// nestedSearch are the @search fields below the top-level fields.
	nestedSearch []searchSite
}

// collect gathers the fields of a retrieved type, then the references below them.
func (c *fieldCollector) collect(
	fields []resolution.Field,
	keyType string,
	entry entryForm,
) error {
	var err error
	if c.sorts, err = resolution.Sorts(fields, c.table); err != nil {
		return errors.Wrapf(err, "%s", c.typ.QualifiedName)
	}
	for _, field := range fields {
		if err := c.add(field); err != nil {
			return err
		}
	}
	if err := checkOneOwner(c.typ, c.refs); err != nil {
		return err
	}
	nested, err := retrieveNestedRefs(
		c.typ, c.ownTable, keyType, entry, c.targets, c.table, c.r, c.ctx,
	)
	if err != nil {
		return err
	}
	c.nested = nested
	if c.nestedSearch, err = newSearchWalker(c.table).walk(c.typ); err != nil {
		return err
	}
	if len(c.search) == 0 {
		if len(c.nestedSearch) > 0 {
			// Only a top-level @search field gives a retrieve request a search term.
			return errors.Newf(
				"%s: a @search field below the top-level fields needs a top-level "+
					"@search field",
				c.typ.QualifiedName,
			)
		}
		return nil
	}
	if lo.EveryBy(c.search, func(f searchInfo) bool { return f.Secondary }) &&
		lo.EveryBy(c.nestedSearch, func(s searchSite) bool { return s.secondary }) {
		return errors.Newf(
			"%s: @search secondary needs a @search field that is not secondary",
			c.typ.QualifiedName,
		)
	}
	return checkSearchCollisions(c.typ, c.indexes, c.refs, nested)
}

func (c *fieldCollector) add(field resolution.Field) error {
	if c.indexesOnly && plugindomain.HasDomainFromField(field, "filter") {
		return errors.Newf(
			"%s: @retrieve indexes generates no matchers, so field %s cannot "+
				"take @filter",
			c.typ.QualifiedName,
			field.Name,
		)
	}
	m, hasFilter := c.byField[field.Name]
	// The service writes the matchers for the filter's bare lines.
	hasFilter = hasFilter && !c.indexesOnly
	hasIndex := plugindomain.HasDomainFromField(field, "index")
	hasSearch := plugindomain.HasDomainFromField(field, "search")
	hasRef := refdomain.Declares(field)
	if !hasFilter && !hasIndex && !hasSearch && !hasRef {
		return nil
	}
	// Gorp indexes a written entry in memory, but rebuilds its indexes from stored
	// entries.
	if (hasIndex || hasSearch || hasRef) &&
		plugindomain.GetStringFromField(field, "go", "marshal") == "omit" {
		return errors.Newf(
			"%s: the codec omits field %s, so no index can read it from a stored "+
				"entry",
			c.typ.QualifiedName,
			field.Name,
		)
	}
	access, ok := matcher.Access(c.typ, field, c.table)
	if !ok {
		return errors.Newf(
			"%s: a variant drops field %s, so no index can read it",
			c.typ.QualifiedName,
			field.Name,
		)
	}
	if hasSearch {
		if err := c.addSearch(field, access); err != nil {
			return err
		}
	}
	if hasRef {
		return c.addRef(field, hasIndex)
	}
	if !hasFilter && !hasIndex {
		return nil
	}
	var filter *matcher.Matcher
	if hasFilter {
		filter = &m
	}
	return c.addFilterOrIndex(field, access, filter, hasIndex)
}

// addFilterOrIndex adds the indexes of an @index field and the matcher of a field with
// a non-nil filter.
func (c *fieldCollector) addFilterOrIndex(
	field resolution.Field,
	access string,
	filter *matcher.Matcher,
	hasIndex bool,
) error {
	goType := c.r.ResolveTypeRef(field.Type, c.ctx)
	var elemGoType string
	if field.Type.Name == "Array" && len(field.Type.TypeArgs) == 1 {
		elemGoType = c.r.ResolveTypeRef(field.Type.TypeArgs[0], c.ctx)
	}
	goFieldName := naming.GetFieldName(field)
	// indexField names the index that backs the field's filter. A sub-field index holds
	// part of the value, so it cannot answer a match on the field.
	var (
		indexField   string
		indexTextual bool
	)
	if hasIndex {
		var err error
		indexField, indexTextual, err = c.addIndexes(field, access, goType, goFieldName)
		if err != nil {
			return err
		}
	}
	if filter != nil {
		elems, isArrayValue := filterElems(filter, field)
		c.filters = append(c.filters, filterInfo{
			FieldName:      field.Name,
			GoName:         goFieldName,
			Access:         access,
			Func:           filter.Func,
			GoType:         goType,
			ElemGoType:     elemGoType,
			IsScalar:       filter.Kind.Scalar(),
			IsBool:         key.ResolvePrimitive(field.Type, c.table) == "bool",
			IsSlice:        filter.Kind == matcher.Element,
			IndexFieldName: indexField,
			IndexTextual:   indexTextual,
			IgnoresCase: filter.Kind == matcher.Variadic &&
				resolution.IsHandle(field.Type, c.table),
			Value:        filter.Value(),
			Elems:        elems,
			IsArrayValue: isArrayValue,
			Guard:        filter.Guard(),
			HasFunc:      lo.Ternary(filter.Optional, filter.HasFunc(), ""),
		})
	}
	return nil
}

// filterElems returns the slice of elements that an element filter on field reads, and
// true when the filter takes a fixed-size array by value.
func filterElems(filter *matcher.Matcher, field resolution.Field) (string, bool) {
	if filter.Kind != matcher.Element {
		return "", false
	}
	elems := filter.Value()
	if field.Type.ArraySize == nil {
		return elems, false
	}
	if !filter.Pointer {
		return "elems[:]", true
	}
	return "(" + elems + ")[:]", false
}

func (c *fieldCollector) addSearch(field resolution.Field, access string) error {
	isString, err := checkSearch(c.typ, field, field.Name, c.table)
	if err != nil {
		return err
	}
	c.search = append(c.search, searchInfo{
		Access:    access,
		IsString:  isString,
		Secondary: plugindomain.HasExprFromField(field, "search", "secondary"),
	})
	return nil
}

// searchBodies returns the bodies of the functions that return the text and the
// secondary text of an entry. The secondary body is empty when the type has no @search
// secondary field.
func (c *fieldCollector) searchBodies() (text, secondary string) {
	if len(c.search) == 0 {
		return "", ""
	}
	isSecondary := func(f searchInfo, _ int) bool { return f.Secondary }
	siteSecondary := func(s searchSite, _ int) bool { return s.secondary }
	text = searchBody(
		lo.Reject(c.search, isSecondary),
		lo.Reject(c.nestedSearch, siteSecondary),
		false,
	)
	top := lo.Filter(c.search, isSecondary)
	sites := lo.Filter(c.nestedSearch, siteSecondary)
	if len(top) == 0 && len(sites) == 0 {
		return text, ""
	}
	return text, searchBody(top, sites, true)
}

func (c *fieldCollector) addRef(field resolution.Field, hasIndex bool) error {
	if hasIndex || plugindomain.HasDomainFromField(field, "filter") {
		return errors.Newf(
			"%s: @ref field %s has its own index and filter, so it cannot "+
				"carry @index or @filter",
			c.typ.QualifiedName,
			field.Name,
		)
	}
	info, err := extractRef(
		c.typ,
		field,
		c.ownTable,
		false,
		c.targets,
		c.table,
		c.r,
		c.ctx,
	)
	if err != nil {
		return err
	}
	if info.OnDelete == "Inline" {
		return errors.Newf(
			"%s: @ref field %s needs a union variant to hold it to inline",
			c.typ.QualifiedName,
			field.Name,
		)
	}
	// The walk over a union's variants declares the reference, because each variant
	// holds the base field.
	if _, isUnion := c.typ.Form.(resolution.UnionForm); isUnion {
		if info.OnDelete == "Detach" {
			return errors.Newf(
				"%s: @ref on_delete detach is not supported on the base fields "+
					"of a union (%s)",
				c.typ.QualifiedName,
				field.Name,
			)
		}
		// The variant walk names the index after the field, ignoring @go name.
		info.StructField = naming.LowerFirst(naming.ToPascalCase(field.Name))
	} else {
		renderRetarget(&info, field, c.r, c.ctx)
		c.refs = append(c.refs, info)
	}
	c.filters = append(c.filters, filterInfo{
		FieldName:  field.Name,
		GoName:     info.GoName,
		Func:       matcher.RefFunc(info.GoName, info.IsSlice),
		GoType:     info.ElemGoType,
		ElemGoType: info.ElemGoType,
		IsSlice:    info.IsSlice,
		Ref:        &info,
	})
	return nil
}

// addIndexes adds the indexes of an @index field and returns the struct field and
// textual flag of the index that reads the whole field, if any.
func (c *fieldCollector) addIndexes(
	field resolution.Field,
	access, goType, goFieldName string,
) (indexField string, textual bool, err error) {
	base := indexInfo{
		FieldName:   field.Name,
		GoName:      goFieldName,
		Access:      access,
		GoType:      goType,
		ValueGoType: goType,
		Kind:        "lookup",
	}
	fieldIndexes := []indexInfo{base}
	sorted := plugindomain.HasExprFromField(field, "index", "sorted")
	unique := plugindomain.HasExprFromField(field, "index", "unique")
	sibling := plugindomain.HasExprFromField(field, "index", "sibling")
	if sibling && !sorted && !unique &&
		!plugindomain.HasExprFromField(field, "index", "lookup") {
		return "", false, nil
	}
	if unique {
		if err := c.checkUnique(field, sorted || sibling); err != nil {
			return "", false, err
		}
		fieldIndexes[0].Kind = "unique"
		fieldIndexes[0].Space = c.typ.QualifiedName + "." + field.Name
		fieldIndexes[0].Optional = field.Optional
	} else if field.Optional && !sorted {
		return "", false, errors.Newf(
			"%s: a lookup index cannot hold the optional field %s",
			c.typ.QualifiedName,
			field.Name,
		)
	}
	if sorted {
		fieldIndexes = c.sortedIndexes(field, base)
	}
	for _, idx := range fieldIndexes {
		// Unexported, because the indexes struct itself is unexported.
		idx.StructField = naming.LowerFirst(idx.GoName)
		// A ranked index holds text after the member, and a fallback holds the text of
		// another field, so neither can match on the field.
		if idx.Access == access && idx.Then == nil && idx.Fallback == "" {
			indexField, textual = idx.StructField, idx.Textual
		}
		c.indexes = append(c.indexes, idx)
	}
	return indexField, textual, nil
}

// checkUnique returns an error when a unique index cannot hold field. other is true
// when the field takes a sorted or a sibling index.
func (c *fieldCollector) checkUnique(field resolution.Field, other bool) error {
	fail := func(reason string) error {
		return errors.Newf(
			"%s: a unique index cannot hold the field %s, %s",
			c.typ.QualifiedName,
			field.Name,
			reason,
		)
	}
	if other || plugindomain.HasExprFromField(field, "index", "lookup") {
		return fail("which takes another index")
	}
	if !isScalar(field.Type, c.table) {
		return fail("which is not a string, number, bool, UUID, or enum")
	}
	return nil
}

// isScalar reports whether ref, through aliases and distinct types, is a string,
// number, bool, UUID, or enum, which Go compares by value.
func isScalar(ref resolution.TypeRef, table *resolution.Table) bool {
	if ref.IsTypeParam() {
		return false
	}
	if resolved, _, ok := resolution.Dealias(ref, table); ok {
		if _, isEnum := resolved.Form.(resolution.EnumForm); isEnum {
			return true
		}
	}
	switch base := resolution.PrimitiveBase(ref, table); base {
	case "string", "bool", "uuid":
		return true
	default:
		return resolution.IsNumberPrimitive(base)
	}
}

func (c *fieldCollector) sortedIndexes(
	field resolution.Field,
	base indexInfo,
) []indexInfo {
	sorts := lo.Filter(c.sorts, func(sort resolution.Sort, _ int) bool {
		return sort.Path[0].Name == field.Name
	})
	return lo.Map(sorts, func(sort resolution.Sort, _ int) indexInfo {
		idx := base
		idx.Kind, idx.Textual = "sorted", sort.Textual
		idx.FieldName = sort.Name
		if len(sort.Path) > 1 {
			leaf := sort.Leaf()
			idx.GoName += naming.GetFieldName(leaf)
			idx.Access += "." + naming.GetFieldName(leaf)
			idx.ValueGoType = c.r.ResolveTypeRef(leaf.Type, c.ctx)
		}
		idx.GoType = idx.ValueGoType
		if idx.Textual {
			idx.GoType = "string"
		}
		if sort.Fallback != nil {
			// The index of the field itself reports a field that a variant drops.
			idx.Fallback, _ = matcher.Access(c.typ, *sort.Fallback, c.table)
			idx.FallbackName = sort.Fallback.Name
		}
		if sort.Then != nil {
			idx.GoType = "string"
			idx.ValueGoType = c.r.ResolveTypeRef(sort.Type, c.ctx)
			idx.Rank = lo.Map(sort.Rank, func(v resolution.EnumValue, _ int) string {
				return idx.ValueGoType + naming.GetEnumValueName(v)
			})
			then := sort.Then.Leaf()
			// The index of the field itself reports a field that a variant drops.
			access, _ := matcher.Access(c.typ, then, c.table)
			idx.Then = &indexInfo{
				FieldName:   then.Name,
				Access:      access,
				StructField: naming.LowerFirst(naming.GetFieldName(then)),
				ValueGoType: c.r.ResolveTypeRef(then.Type, c.ctx),
				Textual:     true,
			}
		}
		return idx
	})
}

// retrieveNestedRefs renders the references that the field loop does not declare: those
// below a struct's top-level fields, and every reference of a union.
func retrieveNestedRefs(
	typ resolution.Type,
	ownTable, keyType string,
	entry entryForm,
	targets refdomain.Targets,
	table *resolution.Table,
	r *resolver.Resolver,
	ctx *resolver.Context,
) ([]nestedRef, error) {
	walked, err := newRefWalker(table).walk(typ)
	if err != nil {
		return nil, err
	}
	if _, ok := typ.Form.(resolution.StructForm); ok {
		walked = lo.Filter(walked, func(ref *walkedRef, _ int) bool {
			return strings.Contains(ref.path, ".")
		})
	}
	return renderNestedRefs(
		typ,
		walked,
		ownTable,
		keyType,
		entry,
		targets,
		table,
		r,
		ctx,
	)
}

// checkSearchCollisions errors when an index or reference takes the name of the search
// index.
func checkSearchCollisions(
	typ resolution.Type,
	indexes []indexInfo,
	refs []refInfo,
	nested []nestedRef,
) error {
	for _, idx := range indexes {
		if idx.StructField == "search" {
			return errors.Newf(
				"%s: @index field %s collides with the search index",
				typ.QualifiedName,
				idx.FieldName,
			)
		}
	}
	// A union's variant references have no dotted path, so one can be named search.
	nestedRefs := lo.Map(nested, func(n nestedRef, _ int) refInfo { return n.refInfo })
	for _, ref := range slices.Concat(refs, nestedRefs) {
		if ref.StructField == "search" {
			return errors.Newf(
				"%s: @ref field %s collides with the search index",
				typ.QualifiedName,
				ref.FieldName,
			)
		}
	}
	return nil
}

// isFilterTarget reports whether a filter definition targets typ.
func isFilterTarget(typ resolution.Type, table *resolution.Table) bool {
	return lo.SomeBy(table.StructTypes(), func(t resolution.Type) bool {
		if t.Filter == nil {
			return false
		}
		target, _, ok := resolution.Dealias(t.Filter.Target, table)
		return ok && target.QualifiedName == typ.QualifiedName
	})
}

// fieldDecl names a field of a struct.
type fieldDecl struct{ typ, field string }

// addDeclared adds to declared each field annotated with domainName that the table of
// retrieved reads: a field of retrieved, or of a type it extends, that keeps the
// annotation in the fields of retrieved.
func addDeclared(
	retrieved resolution.Type,
	table *resolution.Table,
	domainName string,
	declared set.Set[fieldDecl],
) {
	read := make(set.Set[string])
	fields, _ := resolution.RecordFields(retrieved, table)
	for _, f := range fields {
		if plugindomain.HasDomainFromField(f, domainName) {
			read.Add(f.Name)
		}
	}
	visited := make(set.Set[string])
	var visit func(typ resolution.Type)
	visit = func(typ resolution.Type) {
		if visited.Contains(typ.QualifiedName) {
			return
		}
		visited.Add(typ.QualifiedName)
		var extends []resolution.TypeRef
		switch form := typ.Form.(type) {
		case resolution.StructForm:
			for _, f := range form.Fields {
				if read.Contains(f.Name) {
					declared.Add(fieldDecl{typ: typ.QualifiedName, field: f.Name})
				}
			}
			extends = form.Extends
		case resolution.UnionForm:
			extends = form.Extends
		}
		for _, ext := range extends {
			if parent, _, ok := resolution.Dealias(ext, table); ok {
				visit(parent)
			}
		}
	}
	visit(retrieved)
}

type templateData struct {
	*imports.Manager
	Package    string
	Retrieves  []retrieveInfo
	References []referencesInfo
}

var templateFuncs = template.FuncMap{
	"formatDoc": doc.FormatGo,
	"pluralize": pluralize.String,
	"refParams": refParams,
}

var retrieveTemplate = template.Must(
	template.New("go-retrieve").
		Funcs(templateFuncs).
		Parse(imports.Header + `
{{range $ret := .Retrieves}}
{{- if $ret.TableName}}
// tableName names the {{$ret.Name}} table for references. Pass it as
// gorp.TableConfig.Name.
const tableName = "{{$ret.TableName}}"
{{end}}
{{- if not (or $ret.IsCustom $ret.IndexesOnly)}}
// Retrieve is used to retrieve {{$ret.GoName}} records from the database using a
// builder pattern for constructing queries.
type Retrieve struct {
	gorp gorp.Retrieve[{{$ret.KeyType}}, {{$ret.Entry}}]
{{- if $ret.HasIndexes}}
	indexes    indexes
{{- end}}
}
{{- end}}
{{- if $ret.HasIndexes}}

// indexes bundles the per-Service secondary indexes registered on the
// {{$ret.GoName}} table. Each index is constructed via newIndexes and threaded
// onto the Retrieve so filter functions can resolve them off r.indexes
// instead of relying on package-level state.
type indexes struct {
{{- range $idx := $ret.Indexes}}
	{{$idx.StructField}} *gorp.{{$idx.Type}}[{{$ret.KeyType}}, {{$ret.Entry}}, {{$idx.GoType}}]
{{- end}}
{{- range $ref := $ret.Refs}}
	{{$ref.StructField}} *{{$ref.GorpType $ret.KeyType $ret.Entry}}
{{- end}}
{{- range $ref := $ret.NestedRefs}}
	{{$ref.StructField}} *{{$ref.GorpType $ret.KeyType $ret.Entry}}
{{- end}}
{{- if $ret.HasSearch}}
	search *gorp.SearchIndex[{{$ret.KeyType}}, {{$ret.Entry}}]
{{- end}}
{{- with $ret.Sibling}}
	sibling *gorp.UniqueIndex[{{$ret.KeyType}}, {{$ret.Entry}}, {{.Group}}Sibling]
{{- end}}
{{- with $ret.Place}}
	sibling *gorp.UniqueIndex[{{$ret.KeyType}}, {{$ret.Entry}}, {{.Group}}Sibling]
{{- end}}
{{- with $ret.HandlePlace}}
	handleSibling *gorp.UniqueIndex[{{$ret.KeyType}}, {{$ret.Entry}}, {{.Group}}Sibling]
{{- end}}
}

// newIndexes constructs a fresh indexes value, allocating one instance of each
// index. Call once per Service in OpenService and store the result on the
// Service struct.
{{- range $in := $ret.Inputs}}
//
// {{$in.Name}} stands in for the {{$in.Field}} field, which {{$ret.GoName}} does not
// have.
{{- end}}
func newIndexes({{refParams $ret.Inputs}}) indexes {
	return indexes{
{{- range $idx := $ret.Indexes}}
		{{$idx.StructField}}: gorp.New{{$idx.Type}}[{{$ret.KeyType}}, {{$ret.Entry}}, {{$idx.GoType}}](
			"{{$idx.FieldName}}",
{{- if $idx.IsUnique}}
			"{{$idx.Space}}",
{{- if $idx.Optional}}
			func({{$ret.Param}}) ({{$idx.GoType}}, bool) {
				if e.{{$idx.Access}} == nil {
					var none {{$idx.GoType}}
					return none, false
				}
				return *e.{{$idx.Access}}, true
			},
{{- else}}
			func({{$ret.Param}}) ({{$idx.GoType}}, bool) { return e.{{$idx.Access}}, true },
{{- end}}
{{- else if $idx.Then}}
			func({{$ret.Param}}) string {
				return {{$idx.StructField}}Key(e.{{$idx.Access}}, e.{{$idx.Then.Access}})
			},
{{- else if $idx.Fallback}}
			func({{$ret.Param}}) string {
				return compare.TextKey(
					cmp.Or(string(e.{{$idx.Access}}), string(e.{{$idx.Fallback}})),
				)
			},
{{- else if $idx.Textual}}
			func({{$ret.Param}}) string { return compare.TextKey(string(e.{{$idx.Access}})) },
{{- else}}
			func({{$ret.Param}}) {{$idx.GoType}} { return e.{{$idx.Access}} },
{{- end}}
		),
{{- end}}
{{- range $ref := $ret.Refs}}
		{{$ref.StructField}}: {{$ref.Constructor $ret.KeyType $ret.Entry}}{
			Name:     "{{$ref.FieldName}}",
			{{$ref.TablesField}}
			OnDelete: gorp.{{$ref.OnDelete}},
			Kind:     gorp.{{$ref.Kind}},
{{- if $ref.Direction}}
			Tag:      {{printf "%d" $ref.Direction}}, // direction {{$ref.Direction}}
{{- end}}
{{- if $ref.Owner}}
			Owner:    true,
{{- end}}
{{- if $ref.Unique}}
			Unique:   true,
{{- end}}
{{- if $ref.Acyclic}}
			Acyclic:  true,
{{- end}}
			Targets: func({{$ret.Param}}) []{{$ref.TargetType}} {
{{- if and $ref.IsSlice (not $ref.IsID)}}
				return e.{{$ref.GoName}}
{{- else if $ref.IsSlice}}
				targets := make([]gorp.Target, len(e.{{$ref.GoName}}))
				for i, v := range e.{{$ref.GoName}} {
					targets[i] = {{$ref.TargetOf "v"}}
				}
				return targets
{{- else if $ref.IsOptional}}
				if e.{{$ref.GoName}} == nil {
					return nil
				}
				return []{{$ref.TargetType}}{ {{- $ref.TargetOf (printf "*e.%s" $ref.GoName) -}} }
{{- else if $ref.Zero}}
				if e.{{$ref.GoName}} == {{$ref.ZeroOperand}} {
					return nil
				}
				return []{{$ref.TargetType}}{ {{- $ref.TargetOf (printf "e.%s" $ref.GoName) -}} }
{{- else}}
				return []{{$ref.TargetType}}{ {{- $ref.TargetOf (printf "e.%s" $ref.GoName) -}} }
{{- end}}
			},
{{- if $ref.IsSlice}}
			Locate: func({{$ret.Param}}, t {{$ref.TargetType}}) []string {
				for i, v := range e.{{$ref.GoName}} {
					if {{$ref.TargetOf "v"}} == t {
						return []string{"{{$ref.FieldName}}", strconv.Itoa(i)}
					}
				}
				return nil
			},
{{- end}}
{{- if $ref.Detaches}}
{{- if $ref.IsSlice}}
			Detach: func({{$ret.Param}}, t {{$ref.TargetType}}) {
				e.{{$ref.GoName}} = slices.DeleteFunc(e.{{$ref.GoName}}, func(v {{$ref.ElemGoType}}) bool {
					return {{$ref.TargetOf "v"}} == t
				})
			},
{{- else if $ref.Zero}}
			Detach: func({{$ret.Param}}, _ {{$ref.TargetType}}) { e.{{$ref.GoName}} = {{$ref.Zero}} },
{{- else}}
			Detach: func({{$ret.Param}}, _ {{$ref.TargetType}}) { e.{{$ref.GoName}} = nil },
{{- end}}
{{- end}}
{{- if and $ref.IsSlice $ref.Drops}}
			Drop: func({{$ret.Param}}, t {{$ref.TargetType}}) {
				e.{{$ref.GoName}} = slices.DeleteFunc(e.{{$ref.GoName}}, func(v {{$ref.ElemGoType}}) bool {
					return {{$ref.TargetOf "v"}} == t
				})
			},
{{- end}}
			Retarget: func(
				_ context.Context,
				_ gorp.Tx,
				{{$ret.Param}},
				to map[{{$ref.TargetType}}]{{$ref.TargetType}},
			) error {
				{{$ref.RetargetBody -}}
				return nil
			},
{{- if $ref.CheckBody}}
			Check: func(
				ctx context.Context,
				tx gorp.Tx,
				{{$ret.Param}},
				t {{$ref.TargetType}},
			) error {
				{{$ref.CheckBody -}}
			},
{{- end}}
		}),
{{- end}}
{{- range $ref := $ret.NestedRefs}}
		{{$ref.StructField}}: {{template "nestedReference" $ref}},
{{- end}}
{{- if $ret.SecondaryText}}
		search: gorp.NewWeightedSearchIndex[{{$ret.KeyType}}, {{$ret.Entry}}](
			"search",
			func({{$ret.Param}}) []string {
				{{$ret.SearchText}}
			},
			func({{$ret.Param}}) []string {
				{{$ret.SecondaryText}}
			},
		),
{{- else if $ret.HasSearch}}
		search: gorp.NewSearchIndex[{{$ret.KeyType}}, {{$ret.Entry}}](
			"search",
			func({{$ret.Param}}) []string {
				{{$ret.SearchText}}
			},
		),
{{- end}}
{{- with $ret.Sibling}}
		sibling: {{.Group}}NewMemberIndex[{{$ret.KeyType}}, {{$ret.Entry}}](
			{{.Scope}},
			func({{$ret.Param}}) {{.Group}}Sibling {
				var s {{.Group}}Sibling
{{- if .Optional}}
				if e.{{.Field}} != nil {
					s.Parent = *e.{{.Field}}
				}
{{- else}}
				s.Parent = e.{{.Field}}
{{- end}}
{{- if .Project}}
				if e.{{.Field}} == nil{{if .ProjectOptional}} && e.{{.Project}} != nil{{end}} {
					s.Project = {{if .ProjectOptional}}*{{end}}e.{{.Project}}
				}
{{- end}}
{{- if .NameOptional}}
				if e.{{.Name}} != nil {
					s.Name = {{if .NameDistinct}}string(*e.{{.Name}}){{else}}*e.{{.Name}}{{end}}
				}
{{- else}}
				s.Name = {{if .NameDistinct}}string(e.{{.Name}}){{else}}e.{{.Name}}{{end}}
{{- end}}
				return s
			},
		),
{{- end}}
{{- with $ret.Place}}
		sibling: {{.Group}}NewNameIndex({{if .Space}}{{printf "%q" .Space}}{{else}}tableName{{end}}, siblingOf),
{{- end}}
{{- with $ret.HandlePlace}}
		handleSibling: {{.Group}}NewHandleIndex({{if .Space}}{{printf "%q" .Space}}{{else}}tableName{{end}}, handleSiblingOf),
{{- end}}
	}
}
{{- with $ret.Place}}

// siblingOf returns the place of e among the {{$ret.GoName}} records
{{- if .Exempt}}, and false when e can
// share its name{{end}}.
func siblingOf({{$ret.Param}}) ({{.Group}}Sibling, bool) {
{{- template "place" .}}
}

// named returns table with the rule that keeps the names of its records unique.
func (i indexes) named(
	table *gorp.Table[{{$ret.KeyType}}, {{$ret.Entry}}],
) {{.Group}}NamedTable[{{$ret.KeyType}}, {{$ret.Entry}}] {
	return {{.Group}}NamedTable[{{$ret.KeyType}}, {{$ret.Entry}}]{
		Type:      tableName,
		Table:     table,
		Index:     i.sibling,
		SiblingOf: siblingOf,
{{- if .IsUnion}}
		SetName: func({{$ret.Param}}, name string) {
			base := e.Base()
			base.Name = name
			e.SetBase(base)
		},
{{- else}}
		SetName: func({{$ret.Param}}, name string) { e.{{.Name}} = name },
{{- end}}
	}
}
{{- end}}
{{- with $ret.HandlePlace}}

// handleSiblingOf returns the place of the handle of e among the {{$ret.GoName}}
// records
{{- if .Exempt}}, and false
// when e can share its handle{{end}}.
func handleSiblingOf({{$ret.Param}}) ({{.Group}}Sibling, bool) {
{{- template "place" .}}
}

// handled returns table with the rule that keeps the handles of its records unique.
func (i indexes) handled(
	table *gorp.Table[{{$ret.KeyType}}, {{$ret.Entry}}],
) {{.Group}}HandledTable[{{$ret.KeyType}}, {{$ret.Entry}}] {
	return {{.Group}}HandledTable[{{$ret.KeyType}}, {{$ret.Entry}}]{
		Type:      tableName,
		Table:     table,
		Index:     i.handleSibling,
		SiblingOf: handleSiblingOf,
		NameOf:    func({{$ret.Param}}) string { return e.{{.Name}} },
{{- if .IsUnion}}
		SetHandle: func({{$ret.Param}}, handle {{.HandleType}}) {
			base := e.Base()
			base.Handle = handle
			e.SetBase(base)
		},
{{- else}}
		SetHandle: func({{$ret.Param}}, handle {{.HandleType}}) { e.{{.Handle}} = handle },
{{- end}}
	}
}
{{- end}}

// all returns the indexes packaged as a heterogeneous slice for registration
// via gorp.TableConfig.Indexes when opening the underlying table.
func (i indexes) all() []gorp.Index[{{$ret.KeyType}}, {{$ret.Entry}}] {
	return []gorp.Index[{{$ret.KeyType}}, {{$ret.Entry}}]{
{{- range $idx := $ret.Indexes}}
		i.{{$idx.StructField}},
{{- end}}
{{- if $ret.HasSearch}}
		i.search,
{{- end}}
{{- if or $ret.Sibling $ret.Place}}
		i.sibling,
{{- end}}
{{- if $ret.HandlePlace}}
		i.handleSibling,
{{- end}}
	}
}
{{- if $ret.HasRefs}}

// references returns the references packaged for registration via
// gorp.TableConfig.References when opening the underlying table.
func (i indexes) references() []gorp.Reference[{{$ret.KeyType}}, {{$ret.Entry}}] {
	return []gorp.Reference[{{$ret.KeyType}}, {{$ret.Entry}}]{
{{- range $ref := $ret.Refs}}
		i.{{$ref.StructField}},
{{- end}}
{{- range $ref := $ret.NestedRefs}}
		i.{{$ref.StructField}},
{{- end}}
	}
}
{{- end}}
{{- if $ret.HasIDRefs}}

// resourceTarget returns the gorp.Target of the resource that id identifies.
func resourceTarget(id {{$ret.IDGoType}}) gorp.Target {
	return gorp.Target{Table: string(id.Type), Key: id.Key}
}
{{- end}}
{{- if $ret.HasSearch}}

// MatchSearch matches the {{$ret.Noun | pluralize}} whose text matches term.
// The closest match comes first.
func MatchSearch(term string) Filter{{$ret.AnyArgs}} {
	return func(r Retrieve{{$ret.AnyArgs}}) gorp.Filter[{{$ret.KeyType}}, {{$ret.Entry}}] {
		return r.indexes.search.Filter(term)
	}
}
{{- end}}
{{- if $ret.HasSortedIndex}}

// Order is a sort that OrderBy applies. An OrderBy function builds one.
type Order{{$ret.Params}} func(r Retrieve{{$ret.Args}}) gorp.OrderQuery[{{$ret.KeyType}}, {{$ret.EntryOf (print $ret.Name $ret.Args)}}]

// OrderBy walks the {{$ret.Noun | pluralize}} in the order o defines.
func (r Retrieve{{$ret.Args}}) OrderBy(o Order{{$ret.Args}}) Retrieve{{$ret.Args}} {
	r.gorp = r.gorp.OrderBy(o(r))
	return r
}
{{- range $idx := $ret.Indexes}}
{{- with $idx.Then}}

{{formatDoc (print $idx.StructField "Key") (print "returns the key that orders by " $idx.Order ". A value that is not a member comes last.")}}
func {{$idx.StructField}}Key(value {{$idx.ValueGoType}}, {{.StructField}} {{.ValueGoType}}) string {
	rank := "{{printf "\\x%02x" (len $idx.Rank)}}"
	switch value {
{{- range $i, $member := $idx.Rank}}
	case {{$member}}:
		rank = "{{printf "\\x%02x" $i}}"
{{- end}}
	}
	return rank + compare.TextKey(string({{.StructField}}))
}
{{- end}}
{{- if $idx.IsSorted}}

{{formatDoc (print "OrderBy" $idx.GoName) (print "returns an Order by " $idx.Order ", then in storage order.")}}
func OrderBy{{$idx.GoName}}(dir gorp.Direction) Order{{$ret.AnyArgs}} {
	return func(r Retrieve{{$ret.AnyArgs}}) gorp.OrderQuery[{{$ret.KeyType}}, {{$ret.Entry}}] {
		return r.indexes.{{$idx.StructField}}.Ordered(dir)
	}
}

{{formatDoc (print "OrderBy" $idx.GoName "After") (print "returns an Order like OrderBy" $idx.GoName " that starts strictly past the position of " (or (and $idx.Then (print "value, " $idx.Then.StructField ", and key")) "value and key") ".")}}
func OrderBy{{$idx.GoName}}After(
	dir gorp.Direction,
	value {{$idx.ValueGoType}},
{{- with $idx.Then}}
	{{.StructField}} {{.ValueGoType}},
{{- end}}
	key {{$ret.KeyType}},
) Order{{$ret.AnyArgs}} {
	return func(r Retrieve{{$ret.AnyArgs}}) gorp.OrderQuery[{{$ret.KeyType}}, {{$ret.Entry}}] {
{{- if $idx.Then}}
		return r.indexes.{{$idx.StructField}}.Ordered(dir).After(
			{{$idx.StructField}}Key(value, {{$idx.Then.StructField}}),
			key,
		)
{{- else if $idx.Textual}}
		return r.indexes.{{$idx.StructField}}.Ordered(dir).After(
			compare.TextKey(string(value)),
			key,
		)
{{- else}}
		return r.indexes.{{$idx.StructField}}.Ordered(dir).After(value, key)
{{- end}}
	}
}
{{- end}}
{{- end}}
{{- end}}
{{- end}}
{{- if not $ret.IndexesOnly}}

// Filter is a per-service filter that is bound to the Retrieve when passed to
// Where. Pure filters ignore the Retrieve argument; service-bound filters read
// from it (e.g. r.indexes, r.label, r.hostProvider) to evaluate. Use Match to
// construct one from a closure.
//
// Filter is a type alias for gorp.BoundFilter[Retrieve, K, E] so the
// composition helpers (Match / And / Or / Not) can be one-line wrappers
// around their gorp.*Bound counterparts instead of re-emitting closure
// plumbing per service.
type Filter = gorp.BoundFilter[Retrieve, {{$ret.KeyType}}, {{$ret.Entry}}]

// Match wraps a closure that needs the Retrieve into a Filter. The Retrieve
// value is supplied by Retrieve.Where at evaluation time.
func Match(f func(ctx gorp.Context, r Retrieve, e *{{$ret.GoName}}) (bool, error)) Filter {
	return gorp.MatchBound[Retrieve, {{$ret.KeyType}}, {{$ret.Entry}}](f)
}

// And returns a filter that matches when all provided filters match.
func And(fs ...Filter) Filter {
	return gorp.AndBound[Retrieve, {{$ret.KeyType}}, {{$ret.Entry}}](fs...)
}

// Or returns a filter that matches when any provided filter matches.
func Or(fs ...Filter) Filter {
	return gorp.OrBound[Retrieve, {{$ret.KeyType}}, {{$ret.Entry}}](fs...)
}

// Not returns a filter that inverts the provided filter.
func Not(f Filter) Filter {
	return gorp.NotBound[Retrieve, {{$ret.KeyType}}, {{$ret.Entry}}](f)
}
{{if $ret.HasSearch}}
// Search filters the {{$ret.Noun | pluralize}} to those whose text matches
// term, closest match first. An empty term adds no filter.
func (r Retrieve) Search(term string) Retrieve {
	if term == "" {
		return r
	}
	return r.Where(MatchSearch(term))
}
{{end}}
// MatchKeys returns a filter that restricts results to
// {{$ret.Noun | pluralize}} whose key matches any of the provided
// values. Composing MatchKeys at the top level of a Where clause (i.e.
// r.Where(MatchKeys(...))) dispatches Exec to the multi-get fast path; composing
// inside Or / Not falls back to a full scan.
func MatchKeys(keys ...{{$ret.KeyType}}) Filter {
	return func(Retrieve) gorp.Filter[{{$ret.KeyType}}, {{$ret.Entry}}] {
		return gorp.MatchKeys[{{$ret.KeyType}}, {{$ret.Entry}}](keys...)
	}
}
{{range .Filters}}
{{- if .Ref}}
// {{.Func}} returns a filter for {{$ret.Noun | pluralize}}
// whose {{.GoName}} {{if .IsSlice}}contains{{else}}matches{{end}} any of the provided
// values.
func {{.Func}}(vals ...{{.ElemGoType}}) Filter {
	return func(r Retrieve) gorp.Filter[{{$ret.KeyType}}, {{$ret.Entry}}] {
{{- if .Ref.IsID}}
		targets := make([]gorp.Target, len(vals))
		for i, v := range vals {
			targets[i] = {{.Ref.TargetOf "v"}}
		}
		return r.indexes.{{.Ref.StructField}}.Filter(targets...)
{{- else}}
		return r.indexes.{{.Ref.StructField}}.Filter(vals...)
{{- end}}
	}
}
{{- if .Ref.HoldsNone}}

// MatchHas{{.GoName}} returns a filter for {{$ret.Noun | pluralize}} whose
// {{.GoName}} holds a target when has is true, and holds none when has is false.
func MatchHas{{.GoName}}(has bool) Filter {
	return func(r Retrieve) gorp.Filter[{{$ret.KeyType}}, {{$ret.Entry}}] {
		return r.indexes.{{.Ref.StructField}}.FilterHolding(has)
	}
}
{{- end}}
{{- if and (eq .Ref.OnDelete "Detach") (not .IsSlice)}}

// set{{.GoName}} returns an update that sets the {{.GoName}} of the
// {{$ret.Noun | pluralize}} with keys to v.
func set{{.GoName}}(
	table *gorp.Table[{{$ret.KeyType}}, {{$ret.Entry}}],
	v {{if .Ref.IsOptional}}*{{end}}{{.ElemGoType}},
	keys ...{{$ret.KeyType}},
) gorp.Update[{{$ret.KeyType}}, {{$ret.Entry}}] {
	return table.NewUpdate().
		Where(gorp.MatchKeys[{{$ret.KeyType}}, {{$ret.Entry}}](keys...)).
		Change(func(_ gorp.Context, e {{$ret.Entry}}) {{$ret.Entry}} {
			e.{{.GoName}} = v
			return e
		})
}
{{- end}}
{{else if .IsBool}}
// {{.Func}} returns a filter for {{$ret.Noun | pluralize}} by their
// {{.GoName}} field.
func {{.Func}}(v {{.GoType}}) Filter {
	return func({{if .IndexFieldName}}r {{end}}Retrieve) gorp.Filter[{{$ret.KeyType}}, {{$ret.Entry}}] {
{{- if .IndexFieldName}}
		return r.indexes.{{.IndexFieldName}}.Filter(v)
{{- else}}
		return gorp.Match(func(_ gorp.Context, {{$ret.Param}}) (bool, error) {
			return {{.Guard}}{{.Value}} == v, nil
		})
{{- end}}
	}
}
{{else if .IsSlice}}
// {{.Func}} returns a filter for {{$ret.Noun | pluralize}} whose
// {{.GoName}} contains the provided value.
func {{.Func}}(v {{.ElemGoType}}) Filter {
	return func(Retrieve) gorp.Filter[{{$ret.KeyType}}, {{$ret.Entry}}] {
		return gorp.Match(func(_ gorp.Context, {{$ret.Param}}) (bool, error) {
{{- if .IsArrayValue}}
			elems := {{.Value}}
{{- end}}
			return {{.Guard}}slices.Contains({{.Elems}}, v), nil
		})
	}
}
{{else if .IsScalar}}
// {{.Func}} returns a filter for {{$ret.Noun | pluralize}} whose
// {{.GoName}} matches the provided value.
func {{.Func}}(v {{.GoType}}) Filter {
	return func({{if .IndexFieldName}}r {{end}}Retrieve) gorp.Filter[{{$ret.KeyType}}, {{$ret.Entry}}] {
{{- if .IndexTextual}}
		return gorp.And(
			r.indexes.{{.IndexFieldName}}.Filter(compare.TextKey(string(v))),
			gorp.Match(func(_ gorp.Context, {{$ret.Param}}) (bool, error) {
				return {{.Guard}}{{.Value}} == v, nil
			}),
		)
{{- else if .IndexFieldName}}
		return r.indexes.{{.IndexFieldName}}.Filter(v)
{{- else}}
		return gorp.Match(func(_ gorp.Context, {{$ret.Param}}) (bool, error) {
			return {{.Guard}}{{.Value}} == v, nil
		})
{{- end}}
	}
}
{{else}}
// {{.Func}} returns a filter for
// {{$ret.Noun | pluralize}} whose {{.GoName}} matches any of the
// provided values{{if .IgnoresCase}}, in any case{{end}}.
func {{.Func}}(vals ...{{.GoType}}) Filter {
	return func({{if .IndexFieldName}}r {{end}}Retrieve) gorp.Filter[{{$ret.KeyType}}, {{$ret.Entry}}] {
{{- if .IndexTextual}}
		keys := make([]string, len(vals))
		for i, v := range vals {
			keys[i] = compare.TextKey(string(v))
		}
{{- if .IgnoresCase}}
		return r.indexes.{{.IndexFieldName}}.Filter(keys...)
{{- else}}
		want := set.New(vals...)
		return gorp.And(
			r.indexes.{{.IndexFieldName}}.Filter(keys...),
			gorp.Match(func(_ gorp.Context, {{$ret.Param}}) (bool, error) {
				return {{.Guard}}want.Contains({{.Value}}), nil
			}),
		)
{{- end}}
{{- else if .IgnoresCase}}
		want := make(set.Set[string], len(vals))
		for _, v := range vals {
			want.Add(compare.TextKey(string(v)))
		}
		return gorp.Match(func(_ gorp.Context, {{$ret.Param}}) (bool, error) {
			return {{.Guard}}want.Contains(compare.TextKey(string({{.Value}}))), nil
		})
{{- else if .IndexFieldName}}
		return r.indexes.{{.IndexFieldName}}.Filter(vals...)
{{- else}}
		want := set.New(vals...)
		return gorp.Match(func(_ gorp.Context, {{$ret.Param}}) (bool, error) {
			return {{.Guard}}want.Contains({{.Value}}), nil
		})
{{- end}}
	}
}
{{end}}
{{- if .HasFunc}}
// {{.HasFunc}} returns a filter for {{$ret.Noun | pluralize}} that hold a
// {{.GoName}} when has is true, and hold none when has is false.
func {{.HasFunc}}(has bool) Filter {
	return func(Retrieve) gorp.Filter[{{$ret.KeyType}}, {{$ret.Entry}}] {
		return gorp.Match(func(_ gorp.Context, {{$ret.Param}}) (bool, error) {
			return (e.{{.Access}} != nil) == has, nil
		})
	}
}
{{end}}
{{- end}}
// Where applies the provided filter to the query, binding it to the Retrieve
// so service-bound filters can read from r.indexes, r.label, r.hostProvider,
// etc. To compose multiple filters, chain Where calls or pass a combined
// filter via And / Or.
func (r Retrieve) Where(filter Filter) Retrieve {
	r.gorp = r.gorp.Where(filter(r))
	return r
}

// Entry binds the provided {{$ret.Noun}} as the result container for the
// query. If multiple {{$ret.Noun | pluralize}} match, the first one is
// used.
func (r Retrieve) Entry(e *{{$ret.GoName}}) Retrieve {
	r.gorp = gorp.BindValue(r.gorp, e)
	return r
}

// Entries binds the provided slice of {{$ret.Noun | pluralize}} as the
// result container for the query.
func (r Retrieve) Entries(es *[]{{$ret.GoName}}) Retrieve {
	r.gorp = gorp.BindValues(r.gorp, es)
	return r
}

// Limit sets the maximum number of {{$ret.Noun | pluralize}} to return.
func (r Retrieve) Limit(limit int) Retrieve { r.gorp = r.gorp.Limit(limit); return r }

// After starts the query strictly past key in storage order. It panics on a query with
// an OrderBy, since an Order carries its own cursor.
func (r Retrieve) After(key {{$ret.KeyType}}) Retrieve {
	r.gorp = r.gorp.After(key)
	return r
}
{{- if $ret.Filtered}}

// SkipMissingKeys makes Exec treat a key with no {{$ret.Noun}} as a
// non-match instead of returning query.ErrNotFound.
func (r Retrieve) SkipMissingKeys() Retrieve {
	r.gorp = r.gorp.SkipMissingKeys()
	return r
}
{{- end}}
// Exec executes the query against snap. It panics when snap is nil.
func (r Retrieve) Exec(ctx context.Context, snap gorp.Snapshot) error {
	return r.gorp.Exec(ctx, snap)
}

// Count returns the number of {{$ret.Noun | pluralize}} in snap that match
// the query. It panics when snap is nil.
func (r Retrieve) Count(ctx context.Context, snap gorp.Snapshot) (int, error) {
	return r.gorp.Count(ctx, snap)
}

// Exists checks whether any {{$ret.Noun | pluralize}} in snap match the
// query. It panics when snap is nil.
func (r Retrieve) Exists(ctx context.Context, snap gorp.Snapshot) (bool, error) {
	return r.gorp.Exists(ctx, snap)
}
{{- end}}
{{end}}
{{- range $root := .References}}
// {{$root.FuncName}} returns the references of {{$root.GoName}}.
{{- range $in := $root.Inputs}}
//
// {{$in.Name}} stands in for the {{$in.Field}} field, which {{$root.GoName}} does not
// have.
{{- end}}
func {{$root.FuncName}}({{refParams $root.Inputs}}) []gorp.Reference[{{$root.KeyType}}, {{$root.Entry}}] {
	return []gorp.Reference[{{$root.KeyType}}, {{$root.Entry}}]{
{{- range $ref := $root.Refs}}
		{{template "nestedReference" $ref}},
{{- end}}
	}
}
{{end}}
{{- define "nestedReference"}}{{.Constructor .KeyType .Entry}}{
			Name:     "{{.FieldName}}",
			{{.TablesField}}
			OnDelete: gorp.{{.OnDelete}},
			Kind:     gorp.{{.Kind}},
{{- if .Direction}}
			Tag:      {{printf "%d" .Direction}}, // direction {{.Direction}}
{{- end}}
{{- if .Owner}}
			Owner:    true,
{{- end}}
{{- if .Unique}}
			Unique:   true,
{{- end}}
{{- if .Acyclic}}
			Acyclic:  true,
{{- end}}
			Targets: func({{.Param}}) []{{.TargetType}} {
				{{.TargetsBody}}
			},
{{- if .LocateBody}}
			Locate: func({{.Param}}, t {{.TargetType}}) []string {
				{{.LocateBody -}}
			},
{{- end}}
{{- if .DetachBody}}
			Detach: func({{.Param}}, t {{.TargetType}}) {
				{{.DetachBody -}}
			},
{{- end}}
{{- if .DropBody}}
			Drop: func({{.Param}}, t {{.TargetType}}) {
				{{.DropBody -}}
			},
{{- end}}
			Retarget: func(
				_ context.Context,
				_ gorp.Tx,
				{{.Param}},
				to map[{{.TargetType}}]{{.TargetType}},
			) error {
				{{.RetargetBody -}}
				return nil
			},
{{- if .InlineBody}}
			Inline: func(
				ctx context.Context,
				tx gorp.Tx,
				{{.Param}},
				t {{.TargetType}},
			) error {
				{{.InlineBody -}}
			},
{{- end}}
{{- if .CheckBody}}
			Check: func(
				ctx context.Context,
				tx gorp.Tx,
				{{.Param}},
				t {{.TargetType}},
			) error {
				{{.CheckBody -}}
			},
{{- end}}
		}){{end}}{{- define "place"}}

{{- if .Exempt}}
	if {{.Exempt}} {
		return {{.Group}}Sibling{}, false
	}
{{- end}}
	s := {{.Group}}Sibling{Name: {{if .Handle}}string(e.{{.Handle}}){{else}}e.{{.Name}}{{end}}}
{{- if .Parent}}
	if e.{{.Parent}} != nil {
		s.Parent = *e.{{.Parent}}
	}
{{- end}}
{{- if .Project}}
	if {{if .Parent}}e.{{.Parent}} == nil && {{end}}e.{{.Project}} != nil {
		s.Project = *e.{{.Project}}
	}
{{- end}}
	return s, true
{{- end}}
`),
)
