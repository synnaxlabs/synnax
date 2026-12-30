// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// auto_copy.go generates the autoMigrateX functions of migrate.gen.go files, which
// convert between frozen and live type versions.

package migrate

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"text/template"

	"github.com/synnaxlabs/oracle/internal/casing"
	"github.com/synnaxlabs/oracle/plugin/domain"
	"github.com/synnaxlabs/oracle/plugin/go/internal/naming"
	"github.com/synnaxlabs/oracle/plugin/go/internal/schemadiff"
	"github.com/synnaxlabs/oracle/plugin/go/internal/typemap"
	goprimitives "github.com/synnaxlabs/oracle/plugin/go/primitives"
	gotypes "github.com/synnaxlabs/oracle/plugin/go/types"
	"github.com/synnaxlabs/oracle/plugin/gomod"
	"github.com/synnaxlabs/oracle/plugin/internal/arrays"
	"github.com/synnaxlabs/oracle/plugin/output"
	"github.com/synnaxlabs/oracle/plugin/resolver"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/oracle/versions"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// generateAutoCopy generates a migrate.gen.go file for the given types. mapping
// relates the two versions' surfaces.
func generateAutoCopy(
	pkg, outputPath, repoRoot string,
	types []resolution.Type,
	diff map[string]schemadiff.TypeDiff,
	oldTable, newTable *resolution.Table,
	mapping chainMapping,
	wrappers map[string]string,
) ([]byte, error) {
	valueSteps, err := valueStepNames(filepath.Join(repoRoot, outputPath))
	if err != nil {
		return nil, err
	}
	newCollector := func(aliases map[string]string) *collector {
		return &collector{
			pkg: pkg, outputPath: outputPath, repoRoot: repoRoot,
			diff: diff, oldTable: oldTable, newTable: newTable,
			mapping: mapping,
			imports: make(map[string]importEntry), generated: make(set.Set[string]),
			wrappers: wrappers, aliases: aliases, valueSteps: valueSteps,
		}
	}
	c := newCollector(nil)
	data := c.collect(types)
	if len(data.Funcs) == 0 {
		return nil, nil
	}
	paths := make([]string, len(data.Imports))
	for i, imp := range data.Imports {
		paths[i] = imp.Path
	}
	current := gomod.ResolveImportPath(outputPath, repoRoot, gomod.DefaultModulePrefix)
	if aliases := naming.ImportAliases(paths, current); len(aliases) > 0 {
		data = newCollector(aliases).collect(types)
	}
	var buf bytes.Buffer
	if err := autoCopyTmpl.Execute(&buf, data); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

const errorsImportPath = "github.com/synnaxlabs/x/errors"

var goPrimitives = goprimitives.Mapper()

type fileData struct {
	Package string
	Imports []importEntry
	Funcs   []funcData
}

type importEntry struct {
	Alias string
	Path  string
}

// NeedsAlias reports whether the import renders with an explicit alias. The alias
// always qualifies references in the body; it reaches the import line only when it
// differs from the name the path is already assumed to bind.
func (i importEntry) NeedsAlias() bool {
	return i.Alias != naming.AssumedImportName(i.Path)
}

type funcData struct {
	GoName         string
	TypeParamsDecl string // "" for non-generic, "[Details any]" for generic
	OldTypeName    string
	NewTypeName    string
	UsesCtx        bool
	ZeroValue      string
	Kind           string // "struct", "slice", "map", "cast", "union", "hand"
	Preamble       []step
	Fields         []field
	SliceElemExpr  string
	SliceOldElem   string
	SliceNewElem   string
	SliceHasErr    bool
	// SliceFixed marks a "slice" function over a fixed-size Go array, which the lo
	// helpers cannot map.
	SliceFixed bool
	// HandCall is the hand-written step a "hand" function returns, and HandValue
	// marks a step that returns no error.
	HandCall  string
	HandValue bool
	// Cases holds one conversion per variant a "union" function carries across.
	Cases []unionCase
	// recv is the identifier the function reads old fields through. No preamble
	// variable may take it.
	recv string
	// dropped marks a function that leaves out stored data of a field or variant that
	// both versions have.
	dropped bool
}

// unionCase converts one variant of a union. Its preamble and fields read the old
// variant through the bound variable of the generated type switch.
type unionCase struct {
	OldType   string
	NewType   string
	ZeroValue string
	Preamble  []step
	Fields    []field
}

type step struct {
	// Kind is one of "migrate", "valueMigrate", "optionalMigrate", "optionalCast",
	// "sliceMigrate", "sliceCast", "sliceKnown", "arrayMigrate", or "mapMigrate".
	Kind     string
	VarName  string
	Accessor string
	Call     string
	Type     string
	ElemExpr string
	OldElem  string
	NewElem  string
	// Optional marks an "arrayMigrate" step that reads and writes a pointer.
	Optional bool
	// ElemErr marks an "arrayMigrate" step whose ElemExpr returns an error.
	ElemErr bool
}

type field struct {
	Name  string
	Value string
}

type classification struct {
	needsPreamble bool
	inline        string
	step          step
	usesCtx       bool
	// omit leaves the field to the hand-written migration: no copy of it
	// type-checks.
	omit bool
}

var autoCopyTmpl = template.Must(
	template.New("autoCopy").Parse(`{{define "preamble"}}
{{- $zero := .ZeroValue}}
{{- range .Preamble}}
{{- if eq .Kind "migrate"}}
	{{.VarName}}, err := {{.Call}}
	if err != nil {
		return {{$zero}}, err
	}
{{- else if eq .Kind "valueMigrate"}}
	{{.VarName}} := {{.Call}}
{{- else if eq .Kind "optionalMigrate"}}
	var {{.VarName}} *{{.Type}}
	if {{.Accessor}} != nil {
		v, err := {{.Call}}
		if err != nil {
			return {{$zero}}, err
		}
		{{.VarName}} = &v
	}
{{- else if eq .Kind "optionalCast"}}
	var {{.VarName}} *{{.Type}}
	if {{.Accessor}} != nil {
		v := {{.Type}}(*{{.Accessor}})
		{{.VarName}} = &v
	}
{{- else if eq .Kind "sliceMigrate"}}
	{{.VarName}}, err := lo.MapErr({{.Accessor}}, func(v {{.OldElem}}, _ int) ({{.NewElem}}, error) {
		return {{.ElemExpr}}
	})
	if err != nil {
		return {{$zero}}, err
	}
{{- else if eq .Kind "mapMigrate"}}
	{{.VarName}} := make({{.Type}}, len({{.Accessor}}))
	for k, v := range {{.Accessor}} {
		nv, err := {{.ElemExpr}}
		if err != nil {
			return {{$zero}}, err
		}
		{{.VarName}}[k] = nv
	}
{{- else if eq .Kind "sliceCast"}}
	{{.VarName}} := lo.Map({{.Accessor}}, func(v {{.OldElem}}, _ int) {{.NewElem}} {
		return {{.ElemExpr}}
	})
{{- else if eq .Kind "arrayMigrate"}}
{{- if .Optional}}
	var {{.VarName}} *{{.Type}}
	if {{.Accessor}} != nil {
		{{.VarName}} = new({{.Type}})
{{- else}}
	var {{.VarName}} {{.Type}}
{{- end}}
	for i, v := range {{.Accessor}} {
{{- if .ElemErr}}
		nv, err := {{.ElemExpr}}
		if err != nil {
			return {{$zero}}, err
		}
		{{.VarName}}[i] = nv
{{- else}}
		{{.VarName}}[i] = {{.ElemExpr}}
{{- end}}
	}
{{- if .Optional}}
	}
{{- end}}
{{- else if eq .Kind "sliceKnown"}}
	{{.VarName}} := lo.FilterMap({{.Accessor}}, func(v string, _ int) ({{.NewElem}}, bool) {
		e := {{.NewElem}}(v)
		return e, e.IsValid()
	})
{{- end}}
{{- end}}
{{- end}}
{{- define "fields"}}
{{- range .Fields}}
		{{.Name}}: {{.Value}},
{{- end}}
{{- end}}
{{- /* file */ -}}
// Code generated by oracle. DO NOT EDIT.

package {{.Package}}

import (
	"context"
{{- if .Imports}}
{{end}}
{{- range .Imports}}
	{{if .NeedsAlias}}{{.Alias}} {{end}}"{{.Path}}"
{{- end}}
)
{{range $fn := .Funcs}}
{{- if eq $fn.Kind "cast"}}
func autoMigrate{{$fn.GoName}}{{$fn.TypeParamsDecl}}({{- if $fn.UsesCtx}}ctx{{else}}_{{end}} context.Context, old {{$fn.OldTypeName}}) ({{$fn.NewTypeName}}, error) {
	return {{$fn.NewTypeName}}(old), nil
}
{{else if eq $fn.Kind "hand"}}
func autoMigrate{{$fn.GoName}}{{$fn.TypeParamsDecl}}(ctx context.Context, old {{$fn.OldTypeName}}) ({{$fn.NewTypeName}}, error) {
{{- if $fn.HandValue}}
	return {{$fn.HandCall}}(ctx, old), nil
{{- else}}
	return {{$fn.HandCall}}(ctx, old)
{{- end}}
}
{{else if eq $fn.Kind "slice"}}
func autoMigrate{{$fn.GoName}}{{$fn.TypeParamsDecl}}({{- if $fn.UsesCtx}}ctx{{else}}_{{end}} context.Context, old {{$fn.OldTypeName}}) ({{$fn.NewTypeName}}, error) {
{{- if $fn.SliceFixed}}
	var migrated {{$fn.NewTypeName}}
	for i, v := range old {
{{- if $fn.SliceHasErr}}
		nv, err := {{$fn.SliceElemExpr}}
		if err != nil {
			return {{$fn.NewTypeName}}{}, err
		}
		migrated[i] = nv
{{- else}}
		migrated[i] = {{$fn.SliceElemExpr}}
{{- end}}
	}
	return migrated, nil
{{- else if $fn.SliceHasErr}}
	return lo.MapErr(old, func(v {{$fn.SliceOldElem}}, _ int) ({{$fn.SliceNewElem}}, error) {
		return {{$fn.SliceElemExpr}}
	})
{{- else}}
	return lo.Map(old, func(v {{$fn.SliceOldElem}}, _ int) {{$fn.SliceNewElem}} {
		return {{$fn.SliceElemExpr}}
	}), nil
{{- end}}
}
{{else if eq $fn.Kind "map"}}
func autoMigrate{{$fn.GoName}}{{$fn.TypeParamsDecl}}(ctx context.Context, old {{$fn.OldTypeName}}) ({{$fn.NewTypeName}}, error) {
	if old == nil {
		return nil, nil
	}
{{- template "preamble" $fn}}
{{- range $fn.Preamble}}
	return {{.VarName}}, nil
{{- end}}
}
{{else if eq $fn.Kind "struct"}}
func autoMigrate{{$fn.GoName}}{{$fn.TypeParamsDecl}}({{- if $fn.UsesCtx}}ctx{{else}}_{{end}} context.Context, old {{$fn.OldTypeName}}) ({{$fn.NewTypeName}}, error) {
{{- template "preamble" $fn}}
	return {{$fn.NewTypeName}}{
{{- template "fields" $fn}}
	}, nil
}
{{else if eq $fn.Kind "union"}}
func autoMigrate{{$fn.GoName}}({{- if $fn.UsesCtx}}ctx{{else}}_{{end}} context.Context, old {{$fn.OldTypeName}}) ({{$fn.NewTypeName}}, error) {
	switch variant := old.Variant.(type) {
	case nil:
		return {{$fn.ZeroValue}}, nil
{{- range $fn.Cases}}
	case {{.OldType}}:
{{- template "preamble" .}}
		return {{$fn.NewTypeName}}{Variant: {{.NewType}}{
{{- template "fields" .}}
		}}, nil
{{- end}}
	default:
		return {{$fn.ZeroValue}}, errors.Newf("unknown {{$fn.GoName}} variant %T", variant)
	}
}
{{end}}
{{- end}}`),
)

type collector struct {
	pkg, outputPath, repoRoot string
	diff                      map[string]schemadiff.TypeDiff
	oldTable, newTable        *resolution.Table
	// mapping relates a qualified name in oldTable to the incoming version's
	// surface.
	mapping   chainMapping
	imports   map[string]importEntry
	generated set.Set[string]
	pending   []resolution.Type
	funcs     []funcData
	// wrappers maps qualified type names to their developer-wrapper names,
	// deciding exported vs unexported routing (see wrapperNames).
	wrappers map[string]string
	// usesLo marks that an emitted function body calls a samber/lo helper.
	usesLo bool
	// aliases forces the alias of each import path it holds.
	aliases map[string]string
	// valueSteps holds the hand-written steps that return a value and no error.
	valueSteps set.Set[string]
}

func (c *collector) collect(types []resolution.Type) fileData {
	for _, typ := range types {
		td, hasDiff := c.diff[typ.QualifiedName]
		if !hasDiff || td.Kind == schemadiff.TypeUnchanged {
			continue
		}
		c.ensureFunc(typ)
	}
	for len(c.pending) > 0 {
		typ := c.pending[0]
		c.pending = c.pending[1:]
		c.ensureFunc(typ)
	}
	if c.usesLo {
		c.imports["github.com/samber/lo"] = importEntry{Path: "github.com/samber/lo"}
	}
	c.renameShadowingVars()
	// context renders as its own standard-library group in the template;
	// every function signature includes context.Context.
	imps := make([]importEntry, 0, len(c.imports))
	for _, imp := range c.imports {
		imps = append(imps, imp)
	}
	sort.Slice(imps, func(i, j int) bool { return imps[i].Path < imps[j].Path })
	return fileData{Package: c.pkg, Imports: imps, Funcs: c.funcs}
}

// bodyNames are the names the template declares in a function body: the context
// parameter, the error, and the variables of its loops and closures.
var bodyNames = []string{"ctx", "err", "i", "k", "v", "nv"}

// renameShadowingVars renames each preamble variable that takes the name of an
// imported package or a name the template declares, since the variable would shadow
// the name or the name would shadow it. The new name appends "Val" until it matches no
// such name and no other variable of the function.
func (c *collector) renameShadowingVars() {
	aliases := set.New(bodyNames...)
	for _, imp := range c.imports {
		alias := imp.Alias
		if alias == "" {
			alias = path.Base(imp.Path)
		}
		aliases.Add(alias)
	}
	rename := func(recv string, steps []step, fields []field) {
		taken := set.New(recv)
		for _, s := range steps {
			taken.Add(s.VarName)
		}
		for i := range steps {
			if !aliases.Contains(steps[i].VarName) {
				continue
			}
			old := steps[i].VarName
			name := old + "Val"
			for aliases.Contains(name) || taken.Contains(name) {
				name += "Val"
			}
			taken.Add(name)
			steps[i].VarName = name
			for j := range fields {
				if fields[j].Value == old {
					fields[j].Value = name
				}
			}
		}
	}
	for i := range c.funcs {
		fn := &c.funcs[i]
		rename(fn.recv, fn.Preamble, fn.Fields)
		for j := range fn.Cases {
			rename(fn.recv, fn.Cases[j].Preamble, fn.Cases[j].Fields)
		}
	}
}

func (c *collector) ensureFunc(typ resolution.Type) {
	if c.generated.Contains(typ.QualifiedName) {
		return
	}
	c.generated.Add(typ.QualifiedName)
	switch form := typ.Form.(type) {
	case resolution.StructForm:
		c.funcs = append(c.funcs, c.structFunc(typ, form))
	case resolution.AliasForm:
		c.funcs = append(c.funcs, c.wrapperFunc(typ, form.TypeParams))
	case resolution.DistinctForm:
		c.funcs = append(c.funcs, c.wrapperFunc(typ, form.TypeParams))
	case resolution.UnionForm:
		c.funcs = append(c.funcs, c.unionFunc(typ, form))
	default:
		c.funcs = append(c.funcs, c.castFunc(typ))
	}
}

func (c *collector) structFunc(typ resolution.Type, sf resolution.StructForm) funcData {
	newTarget, newRef := c.newTarget(typ)
	newSF, _ := newTarget.Form.(resolution.StructForm)
	// Substitute defaulted type params (e.g., V extends Variant = Variant) so
	// fields referencing them resolve to concrete types. The types plugin
	// performs the same substitution for the struct definition; matching it
	// here keeps the migration's per-field classification aligned with the
	// generated struct shape.
	return decorateWithTypeParams(c.flatStructFunc(
		naming.GetGoName(typ),
		c.resolveTypeName(typ, c.oldTable),
		c.resolveNewTypeName(typ),
		substituteTypeParams(sf, nil),
		substituteTypeParams(newSF, newRef.TypeArgs),
	), sf.TypeParams)
}

// flatStructFunc builds the conversion from oldSF to newSF as structFuncFromForms does,
// and first flattens the parents that the Go struct of either side does not embed.
func (c *collector) flatStructFunc(
	goName, oldTypeName, newTypeName string,
	oldSF, newSF resolution.StructForm,
) funcData {
	// When the new struct flattens a parent, each kept field copies through the old
	// struct's promoted field, so both sides flatten.
	oldForm, newForm := oldSF, newSF
	oldFlat := !embedsParents(oldForm, c.oldTable)
	if !embedsParents(newForm, c.newTable) {
		newForm = flattenParents(newForm, c.newTable)
		oldFlat = true
	}
	if oldFlat {
		oldForm = flattenParents(oldForm, c.oldTable)
	}
	fn := c.structFuncFromForms(
		goName, oldTypeName, newTypeName, "old", oldForm, newForm,
	)
	// A Go composite literal cannot set promoted fields, so a parent the new version
	// embeds and the old version flattens needs a hand-written step.
	if len(oldForm.Extends) == 0 && len(oldSF.Extends) > 0 {
		flattened := make(set.Set[string], len(oldSF.Extends))
		for _, ext := range oldSF.Extends {
			if parent, ok := c.resolveRef(ext); ok {
				flattened.Add(naming.GetGoName(parent))
			}
		}
		for _, ext := range newForm.Extends {
			parent, ok := ext.Resolve(c.newTable)
			if ok && flattened.Contains(naming.GetGoName(parent)) {
				c.addHandField(&fn, goName, "old", naming.GetGoName(parent))
			}
		}
	}
	fn.dropped = c.dropsField(fn.Fields, oldSF, newSF)
	return fn
}

// dropsField reports whether copied, the fields and parents that a conversion from
// oldSF to newSF sets, leaves out a stored field that both forms have.
func (c *collector) dropsField(
	copied []field,
	oldSF, newSF resolution.StructForm,
) bool {
	names := make(set.Set[string], len(copied))
	for _, f := range copied {
		names.Add(f.Name)
	}
	var kept, lost []resolution.TypeRef
	for _, ext := range oldSF.Extends {
		if parent, ok := c.resolveRef(
			ext,
		); ok &&
			names.Contains(naming.GetGoName(parent)) {
			kept = append(kept, ext)
		} else {
			lost = append(lost, ext)
		}
	}
	carried := resolver.DefaultOnlyOverrides(kept, oldSF.Fields, c.oldTable)
	oldSF.Extends = lost
	newFields := resolution.UnifiedFields(resolution.Type{Form: newSF}, c.newTable)
	return slices.ContainsFunc(
		resolution.UnifiedFields(resolution.Type{Form: oldSF}, c.oldTable),
		func(f resolution.Field) bool {
			if carried.Contains(f.Name) || names.Contains(naming.GetFieldName(f)) ||
				omitsMarshal(f) {
				return false
			}
			newField := findField(newFields, f.Name)
			return newField != nil && !omitsMarshal(*newField)
		},
	)
}

// omitsMarshal reports whether f never reaches the stored bytes.
func omitsMarshal(f resolution.Field) bool {
	return domain.GetStringFromField(f, "go", "marshal") == "omit"
}

// embedsParents reports whether the Go struct of form embeds each of its parents.
func embedsParents(form resolution.StructForm, table *resolution.Table) bool {
	return len(form.Extends) == 0 || gotypes.CanEmbed(form, table)
}

// flattenParents returns form with its inherited fields declared in place of its
// parents.
func flattenParents(
	form resolution.StructForm,
	table *resolution.Table,
) resolution.StructForm {
	if len(form.Extends) == 0 {
		return form
	}
	flat := form
	flat.Fields = resolution.UnifiedFields(resolution.Type{Form: form}, table)
	flat.Extends = nil
	flat.OmittedFields = nil
	return flat
}

// wrapperFunc converts typ, an alias or distinct type.
func (c *collector) wrapperFunc(
	typ resolution.Type,
	typeParams []resolution.TypeParam,
) funcData {
	var fn funcData
	if elemRef, isArr := arrayBaseRef(typ, c.oldTable); isArr {
		fn = c.sliceFunc(typ, elemRef)
	} else if mapRef, isMap := mapBaseRef(typ, c.oldTable); isMap {
		fn = c.mapFunc(typ, mapRef)
	} else {
		fn = c.targetFunc(typ)
	}
	return decorateWithTypeParams(fn, typeParams)
}

// targetFunc converts an alias or distinct type through the fields of the struct or
// the variants of the union that it wraps, and casts any other type. A type whose new
// version wraps another declaration, or a copy that would leave out stored data, needs
// a hand-written step that the build requires, since no other hand-written code sees
// the old value.
func (c *collector) targetFunc(typ resolution.Type) funcData {
	ref, _ := wrappedRef(typ)
	oldTarget, oldRef, _ := underlyingTarget(ref, c.oldTable)
	newTarget, newRef := c.newTarget(typ)
	sameTarget := oldTarget.Name == newTarget.Name &&
		!movedNamespace(oldTarget, newTarget)
	goName := naming.GetGoName(typ)
	oldName := c.resolveTypeName(typ, c.oldTable)
	newName := c.resolveNewTypeName(typ)
	// A rejected copy must leave behind none of the imports and functions it needed.
	trial := *c
	trial.imports, trial.generated = maps.Clone(c.imports), maps.Clone(c.generated)
	trial.funcs, trial.pending = slices.Clip(c.funcs), slices.Clip(c.pending)
	var fn funcData
	switch oldForm := oldTarget.Form.(type) {
	case resolution.StructForm:
		newForm, ok := newTarget.Form.(resolution.StructForm)
		if !ok || !sameTarget {
			return c.handFunc(typ)
		}
		fn = trial.flatStructFunc(
			goName, oldName, newName,
			substituteTypeParams(oldForm, oldRef.TypeArgs),
			substituteTypeParams(newForm, newRef.TypeArgs),
		)
	case resolution.UnionForm:
		if _, ok := newTarget.Form.(resolution.UnionForm); !ok || !sameTarget {
			return c.handFunc(typ)
		}
		// A Go alias is its target's type, and a distinct type has its target's fields,
		// so the variants keep the union's names.
		fn = trial.unionFunc(oldTarget, oldForm)
		fn.GoName, fn.OldTypeName, fn.NewTypeName = goName, oldName, newName
		fn.ZeroValue = newName + "{}"
		for i := range fn.Cases {
			fn.Cases[i].ZeroValue = fn.ZeroValue
		}
	default:
		return c.castFunc(typ)
	}
	if fn.dropped {
		return c.handFunc(typ)
	}
	*c = trial
	return fn
}

// newTarget returns the type whose Go shape the new version of typ has, through any
// chain of aliases and distinct types, with the reference to it.
func (c *collector) newTarget(
	typ resolution.Type,
) (resolution.Type, resolution.TypeRef) {
	target, _ := c.newCounterpart(typ)
	ref, ok := wrappedRef(target)
	if ok {
		target, ref, _ = underlyingTarget(ref, c.newTable)
	}
	return target, ref
}

// wrappedRef returns the type that an alias or distinct type names.
func wrappedRef(typ resolution.Type) (resolution.TypeRef, bool) {
	switch form := typ.Form.(type) {
	case resolution.AliasForm:
		return withDefaults(form.Target, form.TypeParams), true
	case resolution.DistinctForm:
		return withDefaults(form.Base, form.TypeParams), true
	default:
		return resolution.TypeRef{}, false
	}
}

// withDefaults fills each defaulted type parameter of tparams in ref with its default,
// as the generated Go type does.
func withDefaults(
	ref resolution.TypeRef, tparams []resolution.TypeParam,
) resolution.TypeRef {
	return resolution.SubstituteTypeRef(ref, resolution.TypeArgMap(tparams, nil))
}

// underlyingTarget resolves ref through any chain of aliases and distinct types to the
// type whose fields or variants the Go type of ref has.
func underlyingTarget(
	ref resolution.TypeRef,
	table *resolution.Table,
) (resolution.Type, resolution.TypeRef, bool) {
	visited := make(set.Set[string])
	for {
		resolved, resolvedRef, ok := resolution.Dealias(ref, table)
		form, isDistinct := resolved.Form.(resolution.DistinctForm)
		if !isDistinct || visited.Contains(resolved.QualifiedName) {
			return resolved, resolvedRef, ok
		}
		visited.Add(resolved.QualifiedName)
		ref = resolution.SubstituteTypeRef(
			form.Base, resolution.TypeArgMap(form.TypeParams, resolvedRef.TypeArgs),
		)
	}
}

// mapFunc converts each value of the map that an alias or distinct type is. A map
// whose values no conversion bridges needs a hand-written step that the build
// requires.
func (c *collector) mapFunc(typ resolution.Type, mapRef resolution.TypeRef) funcData {
	if !c.sameMapShape(typ, mapRef) {
		return c.handFunc(typ)
	}
	cls := c.classifyMap(mapRef.TypeArgs[0], mapRef.TypeArgs[1], "old", "migrated")
	if cls.omit {
		return c.handFunc(typ)
	}
	fd := c.newFunc(typ, "cast")
	if cls.needsPreamble {
		fd.Kind, fd.UsesCtx, fd.ZeroValue, fd.recv = "map", true, "nil", "old"
		fd.Preamble = []step{cls.step}
	}
	return fd
}

// sameMapShape reports whether the new version of typ is still a map whose key has the
// Go type of the key of oldMap, and whose value is the new version of the value of
// oldMap. Go converts neither a map with another key type nor a map to another kind of
// type, and the per-value conversion yields only the new version of the old value.
func (c *collector) sameMapShape(typ resolution.Type, oldMap resolution.TypeRef) bool {
	newT, _ := c.newCounterpart(typ)
	newMap, isMap := mapBaseRef(newT, c.newTable)
	if !isMap || c.heldTypeChanged(oldMap.TypeArgs[1], newMap.TypeArgs[1]) {
		return false
	}
	oldKey, newKey := oldMap.TypeArgs[0], newMap.TypeArgs[0]
	return !c.heldTypeChanged(oldKey, newKey) && c.keepsGoTypes(oldKey)
}

// heldTypeChanged reports whether newRef, a type that a map or list holds, is not the
// new version of oldRef: another primitive Go type, another declaration,
// a union in place of a struct or the reverse, or another kind or size of list or map.
func (c *collector) heldTypeChanged(oldRef, newRef resolution.TypeRef) bool {
	_, oldPrim := typemap.PrimitiveGoType(oldRef.Name)
	_, newPrim := typemap.PrimitiveGoType(newRef.Name)
	if oldPrim || newPrim {
		return !oldPrim || !newPrim ||
			goPrimitives.Map(oldRef.Name).TargetType !=
				goPrimitives.Map(newRef.Name).TargetType
	}
	if builtinKind(oldRef) != builtinKind(newRef) ||
		len(oldRef.TypeArgs) != len(newRef.TypeArgs) || !sameSize(oldRef, newRef) {
		return true
	}
	for i := range oldRef.TypeArgs {
		if c.heldTypeChanged(oldRef.TypeArgs[i], newRef.TypeArgs[i]) {
			return true
		}
	}
	return c.declarationMismatch(oldRef, newRef) || c.unionMismatch(oldRef, newRef)
}

// castFunc converts typ with a Go conversion, or with a hand-written step that the
// build requires when Go does not convert the primitive of one version to the other.
func (c *collector) castFunc(typ resolution.Type) funcData {
	newType, _ := c.newCounterpart(typ)
	oldRef := resolution.TypeRef{Name: typ.QualifiedName}
	newRef := resolution.TypeRef{Name: newType.QualifiedName}
	_, oldOk := leafPrimitive(oldRef, c.oldTable)
	_, newOk := leafPrimitive(newRef, c.newTable)
	if oldOk != newOk || c.castMismatch(oldRef, newRef) {
		return c.handFunc(typ)
	}
	return c.newFunc(typ, "cast")
}

// handFunc converts typ through migrate<Type>, a hand-written step that the build
// requires.
func (c *collector) handFunc(typ resolution.Type) funcData {
	fd := c.newFunc(typ, "hand")
	fd.HandCall = "migrate" + fd.GoName
	fd.HandValue = c.valueSteps.Contains(fd.HandCall)
	return fd
}

func (c *collector) newFunc(typ resolution.Type, kind string) funcData {
	return funcData{
		GoName:      naming.GetGoName(typ),
		OldTypeName: c.resolveTypeName(typ, c.oldTable),
		NewTypeName: c.resolveNewTypeName(typ),
		Kind:        kind,
	}
}

// structFuncFromForms builds the conversion from oldSF to newSF, reading each old field
// through recv.
func (c *collector) structFuncFromForms(
	goName, oldTypeName, newTypeName, recv string,
	oldSF, newSF resolution.StructForm,
) funcData {
	fn := funcData{
		GoName: goName, OldTypeName: oldTypeName, NewTypeName: newTypeName,
		ZeroValue: newTypeName + "{}", Kind: "struct", recv: recv,
	}
	copied := c.addParents(&fn, recv, oldSF, newSF)
	// A field that overrides only the default of a copied parent's field is that
	// parent's field in Go, so the parent's copy carries it.
	carried := resolver.DefaultOnlyOverrides(copied, oldSF.Fields, c.oldTable)
	for _, oldField := range oldSF.Fields {
		if carried.Contains(oldField.Name) {
			continue
		}
		// A field omitted on either side never reaches the wire: a decoded old
		// entry carries the zero value, and the encoder drops the new field.
		// Copying would also couple versions whose memory-only types diverged.
		if omitsMarshal(oldField) {
			continue
		}
		newField := findField(newSF.Fields, oldField.Name)
		if newField == nil {
			continue
		}
		if omitsMarshal(*newField) {
			continue
		}
		name := naming.GetFieldName(oldField)
		if c.addMoved(
			&fn, oldField.Type, newField.Type, recv+"."+name, name,
			oldField.Optional, newField.Optional,
		) {
			continue
		}
		if oldField.Optional == newField.Optional &&
			c.aliasesPrimitive(oldField.Type, newField.Type) {
			fn.Fields = append(fn.Fields, field{Name: name, Value: recv + "." + name})
			continue
		}
		if !oldField.Optional && !newField.Optional &&
			c.addKnownField(&fn, oldField.Type, newField.Type, recv+"."+name, name) {
			continue
		}
		// Any other field the two versions shape differently — an optional
		// appearing, a union replacing a struct, a declaration replacing a raw
		// record, a leaf primitive Go cannot cast across — has no copy that
		// type-checks; the hand-written migration carries it.
		if oldField.Optional != newField.Optional ||
			c.sizeMismatch(oldField.Type, newField.Type) ||
			c.unionMismatch(oldField.Type, newField.Type) ||
			c.declarationMismatch(oldField.Type, newField.Type) ||
			c.castMismatch(oldField.Type, newField.Type) {
			continue
		}
		c.addField(&fn, oldField.Type, recv+"."+name, name, oldField.Optional)
	}
	return fn
}

// addParents adds a copy to fn of each parent that oldSF and newSF both extend, reading
// it through recv, and returns the copied parents.
func (c *collector) addParents(
	fn *funcData, recv string, oldSF, newSF resolution.StructForm,
) []resolution.TypeRef {
	newExtends := make(map[string]resolution.TypeRef, len(newSF.Extends))
	for _, ext := range newSF.Extends {
		if newParent, ok := ext.Resolve(c.newTable); ok {
			newExtends[naming.GetGoName(newParent)] = ext
		}
	}
	var copied []resolution.TypeRef
	for _, ext := range oldSF.Extends {
		oldParent, ok := c.resolveRef(ext)
		if !ok {
			continue
		}
		name := naming.GetGoName(oldParent)
		newExt, ok := newExtends[name]
		if !ok {
			continue
		}
		accessor := recv + "." + name
		if !c.addMoved(fn, ext, newExt, accessor, name, false, false) {
			c.addField(fn, ext, accessor, name, false)
		}
		copied = append(copied, ext)
	}
	return copied
}

// unionFunc converts a union variant by variant. A variant the incoming version drops
// or reshapes between inline and named has no case, so the generated default returns
// an error naming it until the hand-written migration handles it.
func (c *collector) unionFunc(
	typ resolution.Type,
	oldUF resolution.UnionForm,
) funcData {
	goName := naming.GetGoName(typ)
	oldName := c.resolveTypeName(typ, c.oldTable)
	newName := c.resolveNewTypeName(typ)
	fn := funcData{
		GoName: goName, OldTypeName: oldName, NewTypeName: newName,
		ZeroValue: newName + "{}", Kind: "union",
	}
	c.imports[errorsImportPath] = importEntry{Path: errorsImportPath}
	newType, _ := c.newCounterpart(typ)
	var newUF resolution.UnionForm
	if form, ok := newType.Form.(resolution.UnionForm); ok {
		newUF = form
	}
	oldPrefix := strings.TrimSuffix(oldName, goName)
	newPrefix := strings.TrimSuffix(newName, goName)
	for _, ov := range oldUF.Variants {
		nv, ok := findVariant(newUF.Variants, ov.Name)
		if !ok || nv.Inline != ov.Inline {
			fn.dropped = true
			continue
		}
		variantName := casing.VariantTypeName(goName, ov.Name)
		oldForm := variantForm(oldUF, ov, c.oldTable)
		newForm := variantForm(newUF, nv, c.newTable)
		vf := c.structFuncFromForms(variantName, "", "", "variant", oldForm, newForm)
		fn.dropped = fn.dropped || c.dropsField(vf.Fields, oldForm, newForm) ||
			(!ov.Inline && c.declarationMismatch(ov.Type, nv.Type) &&
				!c.movedResource(ov.Type, nv.Type))
		fn.UsesCtx = fn.UsesCtx || vf.UsesCtx
		fn.Cases = append(fn.Cases, unionCase{
			OldType:   oldPrefix + variantName,
			NewType:   newPrefix + variantName,
			ZeroValue: fn.ZeroValue,
			Preamble:  vf.Preamble,
			Fields:    vf.Fields,
		})
	}
	return fn
}

// variantForm returns the struct shape a union variant renders as in Go: the union's
// bases and the named payload as embeds, or the inherited bases and own fields of an
// inline payload.
func variantForm(
	uf resolution.UnionForm,
	v resolution.UnionVariant,
	table *resolution.Table,
) resolution.StructForm {
	if !v.Inline {
		return resolution.StructForm{Extends: append(slices.Clone(uf.Extends), v.Type)}
	}
	payload, ok := v.Type.Resolve(table)
	if !ok {
		return resolution.StructForm{}
	}
	var pform resolution.StructForm
	if form, ok := payload.Form.(resolution.StructForm); ok {
		pform = form
	}
	inherited, declared := resolver.VariantBases(uf, v, "go", table)
	defaultOnly := resolver.DefaultOnlyOverrides(inherited, pform.Fields, table)
	fields := slices.Clone(declared)
	for _, f := range pform.Fields {
		if !defaultOnly.Contains(f.Name) {
			fields = append(fields, f)
		}
	}
	return resolution.StructForm{Extends: inherited, Fields: fields}
}

func findVariant(
	variants []resolution.UnionVariant,
	name string,
) (resolution.UnionVariant, bool) {
	for _, v := range variants {
		if v.Name == name {
			return v, true
		}
	}
	return resolution.UnionVariant{}, false
}

// unionMismatch reports whether a field's old and new types disagree on
// union-ness at any position, which auto-copy cannot bridge; such fields are
// left to the hand-written migration.
func (c *collector) unionMismatch(oldRef, newRef resolution.TypeRef) bool {
	if isUnionIn(oldRef, c.oldTable) != isUnionIn(newRef, c.newTable) {
		return true
	}
	n := min(len(oldRef.TypeArgs), len(newRef.TypeArgs))
	for i := range n {
		if c.unionMismatch(oldRef.TypeArgs[i], newRef.TypeArgs[i]) {
			return true
		}
	}
	return false
}

// aliasesPrimitive reports whether one of a field's old and new types is a primitive
// and the other is an alias of it, so the two are the same type in Go.
func (c *collector) aliasesPrimitive(oldRef, newRef resolution.TypeRef) bool {
	if resolution.IsPrimitive(oldRef.Name) == resolution.IsPrimitive(newRef.Name) {
		return false
	}
	oldType, _, oldOk := resolution.Dealias(oldRef, c.oldTable)
	newType, _, newOk := resolution.Dealias(newRef, c.newTable)
	return oldOk && newOk && oldType.Name == newType.Name
}

// declarationMismatch reports whether a field's old and new types name different
// declarations at any position: a raw record becoming a named struct, a rename, or a
// type moving to another resource.
func (c *collector) declarationMismatch(oldRef, newRef resolution.TypeRef) bool {
	// A Go alias is its target's type, so an alias of a primitive copies to the
	// primitive and back.
	if oldLeaf, ok := aliasedPrimitive(oldRef, c.oldTable); ok {
		if newLeaf, ok := aliasedPrimitive(newRef, c.newTable); ok {
			return oldLeaf != newLeaf
		}
	}
	oldResolved, oldOk := oldRef.Resolve(c.oldTable)
	newResolved, newOk := newRef.Resolve(c.newTable)
	if !oldOk || !newOk {
		return false
	}
	if oldResolved.Name != newResolved.Name {
		return true
	}
	if movedNamespace(oldResolved, newResolved) {
		return true
	}
	n := min(len(oldRef.TypeArgs), len(newRef.TypeArgs))
	for i := range n {
		if c.declarationMismatch(oldRef.TypeArgs[i], newRef.TypeArgs[i]) {
			return true
		}
	}
	return false
}

// aliasedPrimitive returns the primitive that ref names directly or through aliases
// only. A distinct type on the way reports no primitive.
func aliasedPrimitive(ref resolution.TypeRef, table *resolution.Table) (string, bool) {
	if resolution.IsPrimitive(ref.Name) {
		return ref.Name, true
	}
	resolved, _, ok := resolution.Dealias(ref, table)
	if !ok {
		return "", false
	}
	form, ok := resolved.Form.(resolution.PrimitiveForm)
	return form.Name, ok
}

// movedNamespace reports whether two versioned declarations belong to different
// resources.
func movedNamespace(oldT, newT resolution.Type) bool {
	oldLive, _, oldVersioned := versions.ParseDepNS(oldT.Namespace)
	newLive, _, newVersioned := versions.ParseDepNS(newT.Namespace)
	return oldVersioned && newVersioned && oldLive != newLive
}

// movedResource reports whether every declaration mismatch between a field's old and
// new types is a declaration of the same name moving to another resource.
func (c *collector) movedResource(oldRef, newRef resolution.TypeRef) bool {
	oldT, oldOk := oldRef.Resolve(c.oldTable)
	newT, newOk := newRef.Resolve(c.newTable)
	if !oldOk || !newOk || oldT.Name != newT.Name {
		return false
	}
	if len(oldRef.TypeArgs) != len(newRef.TypeArgs) {
		return false
	}
	for i := range oldRef.TypeArgs {
		if c.declarationMismatch(oldRef.TypeArgs[i], newRef.TypeArgs[i]) &&
			!c.movedResource(oldRef.TypeArgs[i], newRef.TypeArgs[i]) {
			return false
		}
	}
	return true
}

// sameShape reports whether a value of the old type converts to the new type member
// for member and field for field: the same primitives, the same enum values, and
// structs with the same fields in the same shapes.
func (c *collector) sameShape(oldRef, newRef resolution.TypeRef) bool {
	return c.sameShapeVisiting(oldRef, newRef, make(set.Set[string]))
}

// sameShapeVisiting is sameShape, treating a pair already in visiting as the same
// shape so that recursive types terminate.
func (c *collector) sameShapeVisiting(
	oldRef, newRef resolution.TypeRef,
	visiting set.Set[string],
) bool {
	if resolution.IsPrimitive(oldRef.Name) || resolution.IsPrimitive(newRef.Name) {
		return oldRef.Name == newRef.Name
	}
	if !c.declarationMismatch(oldRef, newRef) {
		return true
	}
	if !c.movedResource(oldRef, newRef) {
		return false
	}
	if oldRef.Name == "Array" || newRef.Name == "Array" {
		return oldRef.Name == newRef.Name && sameSize(oldRef, newRef) &&
			len(oldRef.TypeArgs) == 1 &&
			len(newRef.TypeArgs) == 1 &&
			c.sameShapeVisiting(oldRef.TypeArgs[0], newRef.TypeArgs[0], visiting)
	}
	oldT, _, oldOk := resolution.Dealias(oldRef, c.oldTable)
	newT, _, newOk := resolution.Dealias(newRef, c.newTable)
	if !oldOk || !newOk {
		return false
	}
	pair := oldT.QualifiedName + "->" + newT.QualifiedName
	if visiting.Contains(pair) {
		return true
	}
	visiting.Add(pair)
	switch of := oldT.Form.(type) {
	case resolution.EnumForm:
		nf, ok := newT.Form.(resolution.EnumForm)
		return ok && of.IsIntEnum == nf.IsIntEnum && sameEnumValues(of, nf)
	case resolution.StructForm:
		nf, ok := newT.Form.(resolution.StructForm)
		if !ok || of.IsGeneric() || nf.IsGeneric() || len(of.Extends) > 0 ||
			len(nf.Extends) > 0 || len(of.Fields) != len(nf.Fields) {
			return false
		}
		for _, f := range of.Fields {
			g := findField(nf.Fields, f.Name)
			if g == nil || f.Optional != g.Optional ||
				!c.sameShapeVisiting(f.Type, g.Type, visiting) {
				return false
			}
		}
		return true
	}
	return false
}

// sizeMismatch reports whether a field's old and new types are arrays of different
// fixed sizes, or a fixed-size array and a slice.
func (c *collector) sizeMismatch(oldRef, newRef resolution.TypeRef) bool {
	return !equalSize(arrays.Size(oldRef, c.oldTable), arrays.Size(newRef, c.newTable))
}

// equalSize reports whether two array sizes are equal, with nil for a slice.
func equalSize(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// sameSize reports whether two array references have the same fixed size, or are both
// slices.
func sameSize(a, b resolution.TypeRef) bool {
	return equalSize(a.ArraySize, b.ArraySize)
}

func sameEnumValues(a, b resolution.EnumForm) bool {
	if len(a.Values) != len(b.Values) {
		return false
	}
	values := make(map[string]any, len(a.Values))
	for _, v := range a.Values {
		values[v.Name] = v.Value
	}
	for _, v := range b.Values {
		if old, ok := values[v.Name]; !ok || old != v.Value {
			return false
		}
	}
	return true
}

// addMoved adds to fn a field or parent whose type moved to another resource: a copy
// when the shape holds, else a hand-written step that the build requires. It reports
// false when the type did not move.
func (c *collector) addMoved(
	fn *funcData,
	oldRef, newRef resolution.TypeRef,
	accessor, goName string,
	oldOptional, newOptional bool,
) bool {
	if !c.declarationMismatch(oldRef, newRef) || !c.movedResource(oldRef, newRef) {
		return false
	}
	if oldOptional == newOptional && c.sameShape(oldRef, newRef) {
		c.addMovedField(fn, oldRef, newRef, accessor, goName, oldOptional)
	} else {
		c.addHandField(fn, fn.GoName, accessor, goName)
	}
	return true
}

// addMovedField copies a field whose type moved to another resource with the same
// shape: an enum converts, and a struct copies through a generated step.
func (c *collector) addMovedField(
	fn *funcData,
	oldRef, newRef resolution.TypeRef,
	accessor, goName string,
	isOptional bool,
) {
	if oldRef.Name == "Array" && len(oldRef.TypeArgs) == 1 {
		c.addMovedArrayField(fn, oldRef, newRef, accessor, goName, isOptional)
		return
	}
	oldT, _, _ := resolution.Dealias(oldRef, c.oldTable)
	newT, _, _ := resolution.Dealias(newRef, c.newTable)
	newName := c.resolveTypeName(newT, c.newTable)
	varName := fn.varName(goName)
	if _, isEnum := oldT.Form.(resolution.EnumForm); isEnum {
		if !isOptional {
			fn.Fields = append(fn.Fields, field{
				Name: goName, Value: newName + "(" + accessor + ")",
			})
			return
		}
		fn.Preamble = append(fn.Preamble, step{
			Kind: "optionalCast", VarName: varName, Accessor: accessor, Type: newName,
		})
		fn.Fields = append(fn.Fields, field{Name: goName, Value: varName})
		return
	}
	call := c.requireMovedFunc(oldT, newT)
	fn.UsesCtx = true
	if isOptional {
		fn.Preamble = append(fn.Preamble, step{
			Kind: "optionalMigrate", VarName: varName, Accessor: accessor,
			Call: fmt.Sprintf("%s(ctx, *%s)", call, accessor), Type: newName,
		})
	} else {
		fn.Preamble = append(fn.Preamble, step{
			Kind: "migrate", VarName: varName,
			Call: fmt.Sprintf("%s(ctx, %s)", call, accessor),
		})
	}
	fn.Fields = append(fn.Fields, field{Name: goName, Value: varName})
}

// addMovedArrayField copies an array field whose element type moved to another
// resource with the same shape.
func (c *collector) addMovedArrayField(
	fn *funcData,
	oldRef, newRef resolution.TypeRef,
	accessor, goName string,
	isOptional bool,
) {
	oldElem, newElem := oldRef.TypeArgs[0], newRef.TypeArgs[0]
	oldT, _, _ := resolution.Dealias(oldElem, c.oldTable)
	newT, _, _ := resolution.Dealias(newElem, c.newTable)
	varName := fn.varName(goName)
	oldName := c.resolveTypeName(oldT, c.oldTable)
	newName := c.resolveTypeName(newT, c.newTable)
	_, isEnum := oldT.Form.(resolution.EnumForm)
	switch {
	case oldRef.ArraySize != nil:
		s := step{
			Kind: "arrayMigrate", VarName: varName, Accessor: accessor,
			Type:     fmt.Sprintf("[%d]%s", *oldRef.ArraySize, newName),
			ElemExpr: newName + "(v)", Optional: isOptional,
		}
		if !isEnum {
			s.ElemExpr = c.requireMovedFunc(oldT, newT) + "(ctx, v)"
			s.ElemErr = true
			fn.UsesCtx = true
		}
		fn.Preamble = append(fn.Preamble, s)
	case isEnum:
		c.usesLo = true
		fn.Preamble = append(fn.Preamble, step{
			Kind: "sliceCast", VarName: varName, Accessor: accessor,
			ElemExpr: newName + "(v)", OldElem: oldName, NewElem: newName,
		})
	default:
		c.usesLo = true
		fn.Preamble = append(fn.Preamble, step{
			Kind: "sliceMigrate", VarName: varName, Accessor: accessor,
			ElemExpr: c.requireMovedFunc(oldT, newT) + "(ctx, v)",
			OldElem:  oldName, NewElem: newName,
		})
		fn.UsesCtx = true
	}
	fn.Fields = append(fn.Fields, field{Name: goName, Value: varName})
}

// addKnownField adds a copy to fn of a string list that becomes a list of an enum that
// drops unknown values, and drops each value that no member has. It reports false for
// any other pair of types.
func (c *collector) addKnownField(
	fn *funcData,
	oldRef, newRef resolution.TypeRef,
	accessor, goName string,
) bool {
	elem, ok := resolution.DropUnknownElem(newRef, c.newTable)
	if !ok || oldRef.Name != "Array" || len(oldRef.TypeArgs) != 1 ||
		oldRef.TypeArgs[0].Name != "string" {
		return false
	}
	c.usesLo = true
	varName := fn.varName(goName)
	fn.Preamble = append(fn.Preamble, step{
		Kind: "sliceKnown", VarName: varName, Accessor: accessor,
		NewElem: c.resolveTypeName(elem, c.newTable),
	})
	fn.Fields = append(fn.Fields, field{Name: goName, Value: varName})
	return true
}

// varName returns the variable that holds a converted field, apart from the receiver
// the function reads old fields through.
func (fn *funcData) varName(goName string) string {
	name := naming.LowerFirst(goName)
	if name == fn.recv {
		name += "Val"
	}
	return name
}

// addHandField reads a field whose type moved to another resource with a new shape
// through a hand-written step, migrate<Type><Field>, that the build requires. The step
// returns (T, error), or only T when the package declares it that way. The type of an
// inline variant's field is the variant's Go type, such as AITempBuiltinChannel.
func (c *collector) addHandField(
	fn *funcData,
	owner string,
	accessor, goName string,
) {
	varName := fn.varName(goName)
	fn.UsesCtx = true
	name := "migrate" + owner + goName
	kind := "migrate"
	if c.valueSteps.Contains(name) {
		kind = "valueMigrate"
	}
	fn.Preamble = append(fn.Preamble, step{
		Kind: kind, VarName: varName,
		Call: fmt.Sprintf("%s(ctx, %s)", name, accessor),
	})
	fn.Fields = append(fn.Fields, field{Name: goName, Value: varName})
}

// pascalJoin joins the parts of a qualified Go name, such as v0.Entry, into one
// PascalCase name, such as V0Entry.
func pascalJoin(qualified string) string {
	var b strings.Builder
	for part := range strings.SplitSeq(qualified, ".") {
		b.WriteString(strings.ToUpper(part[:1]))
		b.WriteString(part[1:])
	}
	return b.String()
}

// requireMovedFunc returns the step that copies a struct moved to another resource,
// queueing its generation the first time.
func (c *collector) requireMovedFunc(oldT, newT resolution.Type) string {
	oldName := c.resolveTypeName(oldT, c.oldTable)
	newName := c.resolveTypeName(newT, c.newTable)
	goName := pascalJoin(oldName) + "To" + pascalJoin(newName)
	name := "autoMigrate" + goName
	key := oldT.QualifiedName + "->" + newT.QualifiedName
	if c.generated.Contains(key) {
		return name
	}
	c.generated.Add(key)
	var oldSF, newSF resolution.StructForm
	if form, ok := oldT.Form.(resolution.StructForm); ok {
		oldSF = form
	}
	if form, ok := newT.Form.(resolution.StructForm); ok {
		newSF = form
	}
	c.funcs = append(c.funcs, c.structFuncFromForms(
		goName,
		oldName,
		newName,
		"old",
		oldSF,
		newSF,
	))
	return name
}

// castMismatch reports whether a field's old and new types resolve to leaf
// primitives a Go conversion cannot bridge, such as a numeric key becoming a
// UUID. Such fields are left to the hand-written migration.
func (c *collector) castMismatch(oldRef, newRef resolution.TypeRef) bool {
	oldLeaf, oldOk := leafPrimitive(oldRef, c.oldTable)
	newLeaf, newOk := leafPrimitive(newRef, c.newTable)
	if !oldOk || !newOk || oldLeaf == newLeaf {
		return false
	}
	return !resolution.IsNumberPrimitive(oldLeaf) ||
		!resolution.IsNumberPrimitive(newLeaf)
}

// leafPrimitive chases distinct bases and alias targets to the primitive a reference
// bottoms out on, which for an enum is the kind of its values. Non-scalar forms report
// no leaf.
func leafPrimitive(ref resolution.TypeRef, table *resolution.Table) (string, bool) {
	if resolution.IsPrimitive(ref.Name) {
		return ref.Name, true
	}
	resolved, ok := ref.Resolve(table)
	if !ok {
		return "", false
	}
	switch form := resolved.Form.(type) {
	case resolution.PrimitiveForm:
		return form.Name, true
	case resolution.DistinctForm:
		return leafPrimitive(form.Base, table)
	case resolution.AliasForm:
		return leafPrimitive(form.Target, table)
	case resolution.EnumForm:
		if form.IsIntEnum {
			return "int64", true
		}
		return "string", true
	}
	return "", false
}

// isUnionIn reports whether a type reference resolves to a discriminated
// union within the given table.
func isUnionIn(ref resolution.TypeRef, table *resolution.Table) bool {
	resolved, _, ok := resolution.Dealias(ref, table)
	if !ok {
		return false
	}
	_, isUnion := resolved.Form.(resolution.UnionForm)
	return isUnion
}

func (c *collector) addField(
	fn *funcData,
	ref resolution.TypeRef,
	accessor, goName string,
	isOptional bool,
) {
	cls := c.classifyField(ref, accessor, goName, isOptional)
	if cls.omit {
		return
	}
	if cls.needsPreamble {
		if cls.step.VarName == fn.recv {
			cls.step.VarName += "Val"
		}
		fn.Preamble = append(fn.Preamble, cls.step)
		fn.Fields = append(fn.Fields, field{Name: goName, Value: cls.step.VarName})
		fn.UsesCtx = fn.UsesCtx || cls.usesCtx
	} else {
		fn.Fields = append(fn.Fields, field{Name: goName, Value: cls.inline})
	}
}

// builtinKind returns "Array" or "Map" for a list or map reference, else "".
func builtinKind(ref resolution.TypeRef) string {
	if ref.Name == "Array" || ref.Name == "Map" {
		return ref.Name
	}
	return ""
}

// sameElem reports whether the new version of typ is an array whose element is the new
// version of oldElem.
func (c *collector) sameElem(typ resolution.Type, oldElem resolution.TypeRef) bool {
	newT, _ := c.newCounterpart(typ)
	newElem, isArr := arrayBaseRef(newT, c.newTable)
	return isArr && !c.heldTypeChanged(oldElem, newElem)
}

func (c *collector) sliceFunc(
	typ resolution.Type,
	elemRef resolution.TypeRef,
) funcData {
	oldSize := typeArraySize(typ, c.oldTable)
	var newSize *int64
	if newT, ok := c.newCounterpart(typ); ok {
		newSize = typeArraySize(newT, c.newTable)
	}
	// Go cannot convert an array to another kind of type, a fixed-size array to another
	// size or to a slice, and a conversion from a slice to an array panics on a short
	// slice and drops the items of a long one, so a hand-written step that the build
	// requires carries it.
	if !c.sameElem(typ, elemRef) || !equalSize(oldSize, newSize) {
		return c.handFunc(typ)
	}
	elemResolved, ok := c.resolveRef(elemRef)
	if !ok {
		elemResolved, ok = c.oldTable.Lookup(typ.Namespace, elemRef.Name)
	}
	// The auto-copy converts only one level, so a nested list or map that holds a
	// changed type needs a hand-written step too.
	if ok && isBuiltinGeneric(elemResolved) && !c.keepsGoTypes(elemRef) {
		return c.handFunc(typ)
	}
	fd := c.newFunc(typ, "cast")
	if !ok || c.isSameType(elemResolved) {
		return fd
	}
	td, hasDiff := c.diff[elemResolved.QualifiedName]
	needsMigration := hasDiff && td.Kind != schemadiff.TypeUnchanged
	switch {
	case needsMigration || c.hasOracleDefinedFields(elemResolved):
		fd.UsesCtx, fd.SliceHasErr = true, true
		fd.SliceElemExpr = c.requireFunc(elemResolved) + "(ctx, v)"
	case c.isOracleDefined(elemResolved):
		fd.SliceElemExpr = c.resolveNewTypeName(elemResolved) + "(v)"
	default:
		return fd
	}
	fd.SliceFixed = oldSize != nil
	c.usesLo = c.usesLo || !fd.SliceFixed
	fd.Kind = "slice"
	fd.SliceOldElem = c.resolveTypeName(elemResolved, c.oldTable)
	fd.SliceNewElem = c.resolveNewTypeName(elemResolved)
	return fd
}

func (c *collector) classifyField(
	ref resolution.TypeRef, accessor, goName string, isOptional bool,
) classification {
	resolved, ok := c.resolveRef(ref)
	if !ok {
		return classification{inline: accessor}
	}
	if bgf, ok := resolved.Form.(resolution.BuiltinGenericForm); ok {
		if bgf.Name == "Array" && len(ref.TypeArgs) > 0 {
			return c.classifySlice(
				ref.TypeArgs[0], accessor, goName, ref.ArraySize, isOptional,
			)
		}
		if bgf.Name == "Map" && len(ref.TypeArgs) >= 2 {
			return c.classifyMap(
				ref.TypeArgs[0], ref.TypeArgs[1], accessor, goName,
			)
		}
		return classification{inline: accessor}
	}
	if elemRef, ok := arrayBaseRef(
		resolved,
		c.oldTable,
	); ok &&
		c.sameElem(resolved, elemRef) {
		cls := c.classifySlice(
			elemRef, accessor, goName, arrays.Size(ref, c.oldTable), isOptional,
		)
		// A pointer to a distinct type is not a pointer to its base array.
		if cls.step.Kind == "arrayMigrate" && len(ref.TypeArgs) == 0 {
			cls.step.Type = c.resolveNewTypeName(resolved)
		}
		return cls
	}
	if !c.isOracleDefined(resolved) {
		return classification{inline: accessor}
	}
	// A type the incoming version aliases to its predecessor denotes the same Go
	// type, so the value assigns directly. Structural equality alone is not enough:
	// an add-only enum is wire-compatible yet still redeclared, giving the two
	// versions distinct Go types that only a conversion bridges.
	if c.isSameType(resolved) {
		return classification{inline: accessor}
	}
	varName := naming.LowerFirst(goName)
	helper := c.requireFunc(resolved)
	// An optional slice or map is nil when absent, not a pointer.
	if isOptional && !typemap.Nilable(ref, c.oldTable) {
		newType := c.resolveNewTypeName(resolved)
		return classification{needsPreamble: true, usesCtx: true, step: step{
			Kind: "optionalMigrate", VarName: varName, Accessor: accessor,
			Call: fmt.Sprintf("%s(ctx, *%s)", helper, accessor), Type: newType,
		}}
	}
	return classification{needsPreamble: true, usesCtx: true, step: step{
		Kind: "migrate", VarName: varName,
		Call: fmt.Sprintf("%s(ctx, %s)", helper, accessor),
	}}
}

// classifySlice converts each element of a list. size is the length of a fixed-size
// array, or nil for a slice. An optional fixed-size array is a pointer in Go.
func (c *collector) classifySlice(
	elemRef resolution.TypeRef,
	accessor, goName string,
	size *int64,
	isOptional bool,
) classification {
	elemResolved, ok := c.resolveRef(elemRef)
	if !ok {
		return classification{inline: accessor}
	}
	if isBuiltinGeneric(elemResolved) {
		return c.classifyNested(elemRef, accessor)
	}
	// Element types the incoming version aliases to their predecessors make the two
	// slice types identical, so the value assigns directly.
	if c.isSameType(elemResolved) {
		return classification{inline: accessor}
	}
	varName := naming.LowerFirst(goName)
	elemExpr := c.requireFunc(elemResolved) + "(ctx, v)"
	newElem := c.resolveNewTypeName(elemResolved)
	if size != nil {
		return classification{needsPreamble: true, usesCtx: true, step: step{
			Kind: "arrayMigrate", VarName: varName, Accessor: accessor,
			Type: fmt.Sprintf("[%d]%s", *size, newElem), ElemExpr: elemExpr,
			ElemErr: true, Optional: isOptional,
		}}
	}
	c.usesLo = true
	return classification{needsPreamble: true, usesCtx: true, step: step{
		Kind: "sliceMigrate", VarName: varName, Accessor: accessor,
		ElemExpr: elemExpr,
		OldElem:  c.resolveTypeName(elemResolved, c.oldTable),
		NewElem:  newElem,
	}}
}

// classifyMap emits a per-entry conversion when a map field's value type changed
// between versions. A map whose value type the incoming version cannot bridge
// mechanically (a non-primitive key alongside a changed value) is left to the
// hand-written migration.
func (c *collector) classifyMap(
	keyRef, valRef resolution.TypeRef, accessor, goName string,
) classification {
	valResolved, ok := c.resolveRef(valRef)
	if !ok {
		return classification{inline: accessor}
	}
	if isBuiltinGeneric(valResolved) {
		return c.classifyNested(valRef, accessor)
	}
	if c.isSameType(valResolved) {
		return classification{inline: accessor}
	}
	keyGo, ok := c.primitiveGoType(keyRef.Name)
	if !ok {
		return classification{omit: true}
	}
	varName := naming.LowerFirst(goName)
	return classification{needsPreamble: true, usesCtx: true, step: step{
		Kind:     "mapMigrate",
		VarName:  varName,
		Accessor: accessor,
		Type:     "map[" + keyGo + "]" + c.resolveNewTypeName(valResolved),
		ElemExpr: c.requireFunc(valResolved) + "(ctx, v)",
	}}
}

// primitiveGoType returns the Go type that the types plugin gives the primitive name,
// and adds its import. It returns false when name is not a primitive.
func (c *collector) primitiveGoType(name string) (string, bool) {
	if _, ok := typemap.PrimitiveGoType(name); !ok {
		return "", false
	}
	mapping := goPrimitives.Map(name)
	if len(mapping.Imports) == 0 {
		return mapping.TargetType, true
	}
	importPath := mapping.Imports[0].Path
	imp, ok := c.imports[importPath]
	if !ok {
		imp = importEntry{Alias: naming.AssumedImportName(importPath), Path: importPath}
		if alias, forced := c.aliases[importPath]; forced {
			imp.Alias = alias
		}
		c.imports[importPath] = imp
	}
	_, typeName, _ := strings.Cut(mapping.TargetType, ".")
	return imp.Alias + "." + typeName, true
}

// classifyNested copies a list or map held in another list or map when every type it
// holds keeps its Go type. Else it leaves the field to the hand-written migration,
// since the auto-copy converts only one level.
func (c *collector) classifyNested(
	ref resolution.TypeRef,
	accessor string,
) classification {
	if c.keepsGoTypes(ref) {
		return classification{inline: accessor}
	}
	return classification{omit: true}
}

// keepsGoTypes reports whether both versions denote ref and each type it holds with one
// Go type.
func (c *collector) keepsGoTypes(ref resolution.TypeRef) bool {
	for _, arg := range ref.TypeArgs {
		if !c.keepsGoTypes(arg) {
			return false
		}
	}
	resolved, ok := c.resolveRef(ref)
	if !ok || isBuiltinGeneric(resolved) {
		return true
	}
	return !c.isOracleDefined(resolved) || c.isSameType(resolved)
}

func isBuiltinGeneric(typ resolution.Type) bool {
	_, ok := typ.Form.(resolution.BuiltinGenericForm)
	return ok
}

// isSameType reports whether both versions denote typ with one Go type, making any
// migration a pure copy. A version that aliases the name back to the declaring version
// shares its Go type even though the two packages differ.
func (c *collector) isSameType(typ resolution.Type) bool {
	if same, known := c.mapping.sameGoType(typ.QualifiedName); known {
		return same
	}
	oldT, ok := c.oldTable.Get(typ.QualifiedName)
	if !ok {
		return false
	}
	newT, ok := c.newCounterpart(typ)
	if !ok {
		return false
	}
	return naming.GetGoName(oldT) == naming.GetGoName(newT) &&
		output.GetPath(oldT, "go") == output.GetPath(newT, "go")
}

func (c *collector) requireFunc(typ resolution.Type) string {
	goName := naming.GetGoName(typ)
	goPath := output.GetPath(typ, "go")
	isLocal := goPath == c.outputPath
	if !isLocal {
		if nt, ok := c.newCounterpart(typ); ok {
			isLocal = output.GetPath(nt, "go") == c.outputPath
		}
	}
	if !isLocal {
		td, ok := c.diff[typ.QualifiedName]
		isLocal = !ok || td.Kind == schemadiff.TypeUnchanged
	}
	if isLocal {
		if !c.generated.Contains(typ.QualifiedName) {
			c.pending = append(c.pending, typ)
		}
		// Every changed struct or union gets a MigrateX/migrateX wrapper in the
		// developer template; route local references through it so
		// hand-written fixups in the wrapper apply to nested occurrences too.
		td, hasDiff := c.diff[typ.QualifiedName]
		_, isStruct := typ.Form.(resolution.StructForm)
		_, isUnion := typ.Form.(resolution.UnionForm)
		if hasDiff && td.Kind == schemadiff.TypeChanged && (isStruct || isUnion) {
			if n, ok := c.wrappers[typ.QualifiedName]; ok {
				return n
			}
			return "Migrate" + goName
		}
		return "autoMigrate" + goName
	}
	// External packages expose only MigrateX (the developer template); the
	// auto-copy helpers are unexported. Both live in the dependency's incoming
	// version package, so the import targets the type's NEW path, not the
	// frozen one being read from.
	prefix := "Migrate"
	if nt, ok := c.newCounterpart(typ); ok {
		if p := output.GetPath(nt, "go"); p != "" {
			goPath = p
		}
	}
	imp := c.addImport(goPath)
	return imp.Alias + "." + prefix + goName
}

func (c *collector) resolveTypeName(
	typ resolution.Type,
	table *resolution.Table,
) string {
	t, ok := table.Get(typ.QualifiedName)
	if !ok {
		return naming.GetGoName(typ)
	}
	goName := naming.GetGoName(t)
	goPath := output.GetPath(t, "go")
	if goPath == "" || goPath == c.outputPath {
		return goName
	}
	return c.addImport(goPath).Alias + "." + goName
}

// newCounterpart returns typ's counterpart in the incoming version's table.
func (c *collector) newCounterpart(typ resolution.Type) (resolution.Type, bool) {
	return c.newTable.Get(c.mapping.counterpart(typ.QualifiedName))
}

func (c *collector) resolveNewTypeName(typ resolution.Type) string {
	nt, ok := c.newCounterpart(typ)
	if !ok {
		return naming.GetGoName(typ)
	}
	return c.resolveTypeName(nt, c.newTable)
}

func (c *collector) addImport(goPath string) importEntry {
	importPath := gomod.ResolveImportPath(goPath, c.repoRoot, gomod.DefaultModulePrefix)
	if imp, ok := c.imports[importPath]; ok {
		return imp
	}
	// A sibling version of the same resource imports under its bare directory
	// name, matching the hand-written migration convention (v0 "…/versions/v0").
	// Other resources import under their resource name, falling back to the
	// versioned form only when two versions of one resource meet in a file.
	alias, forced := c.aliases[importPath]
	if forced {
		imp := importEntry{Alias: alias, Path: importPath}
		c.imports[importPath] = imp
		return imp
	}
	alias = naming.DerivePackageAlias(goPath, c.pkg)
	if filepath.Dir(goPath) == filepath.Dir(c.outputPath) {
		alias = filepath.Base(goPath)
	} else {
		for _, existing := range c.imports {
			if existing.Alias == alias {
				alias = naming.DeriveVersionedAlias(goPath, c.pkg)
				break
			}
		}
	}
	imp := importEntry{Alias: alias, Path: importPath}
	c.imports[importPath] = imp
	return imp
}

func (c *collector) resolveRef(ref resolution.TypeRef) (resolution.Type, bool) {
	if resolved, ok := ref.Resolve(c.oldTable); ok {
		return resolved, true
	}
	if ref.Name == "" {
		return resolution.Type{}, false
	}
	for _, typ := range c.oldTable.Types {
		if typ.Name == ref.Name {
			return typ, true
		}
	}
	return resolution.Type{}, false
}

func (c *collector) isOracleDefined(typ resolution.Type) bool {
	nt, ok := c.newCounterpart(typ)
	return ok && output.GetPath(nt, "go") != ""
}

func (c *collector) hasOracleDefinedFields(typ resolution.Type) bool {
	sf, ok := typ.Form.(resolution.StructForm)
	if !ok {
		return c.isStructLike(typ)
	}
	for _, f := range sf.Fields {
		if c.refHasOracleType(f.Type) {
			return true
		}
	}
	return slices.ContainsFunc(sf.Extends, c.refHasOracleType)
}

func (c *collector) refHasOracleType(ref resolution.TypeRef) bool {
	if slices.ContainsFunc(ref.TypeArgs, c.refHasOracleType) {
		return true
	}
	resolved, ok := ref.Resolve(c.oldTable)
	if !ok {
		return false
	}
	return c.isOracleDefined(resolved)
}

func (c *collector) isStructLike(typ resolution.Type) bool {
	switch form := typ.Form.(type) {
	case resolution.StructForm:
		return true
	// The variant interface of a union differs between versions, so no Go conversion
	// bridges two versions of a union.
	case resolution.UnionForm:
		return true
	case resolution.AliasForm:
		// An alias to an array of an oracle struct (e.g. Members = Member[]) is
		// struct-like: its elements need a per-element migrate, not a slice cast.
		if elemRef, isArr := arrayBaseRef(typ, c.oldTable); isArr {
			if elem, ok := c.resolveRef(elemRef); ok {
				return c.isStructLike(elem)
			}
		}
		if r, ok := form.Target.Resolve(c.oldTable); ok {
			switch r.Form.(type) {
			case resolution.StructForm, resolution.UnionForm:
				return true
			}
		}
	case resolution.DistinctForm:
		if elemRef, isArr := arrayBaseRef(typ, c.oldTable); isArr {
			if elem, ok := c.resolveRef(elemRef); ok {
				return c.isStructLike(elem)
			}
		}
		if r, ok := form.Base.Resolve(c.oldTable); ok {
			if _, s := r.Form.(resolution.StructForm); s {
				return true
			}
		}
	}
	return false
}

func needsAutoMigrate(
	types []resolution.Type,
	diff map[string]schemadiff.TypeDiff,
) bool {
	for _, typ := range types {
		if td, ok := diff[typ.QualifiedName]; ok &&
			td.Kind != schemadiff.TypeUnchanged {
			return true
		}
	}
	return false
}

// isMigrateEntry reports whether t carries the @go migrate directive, marking
// it as a top-level migration entry whose Migrate/AutoMigrate functions are
// generated in its own package rather than a sub-package mirror.
func isMigrateEntry(t resolution.Type) bool {
	return domain.HasExprFromType(t, "go", "migrate")
}

// decorateWithTypeParams applies generic type-param decoration to a funcData:
// appends the type-param reference (e.g., "[Details]") to OldTypeName and
// NewTypeName, sets TypeParamsDecl (e.g., "[Details any]"), and (for struct
// kinds) rebuilds ZeroValue against the now-decorated NewTypeName. A no-op
// when tparams is empty, so non-generic callers can use the helper unchanged.
func decorateWithTypeParams(fn funcData, tparams []resolution.TypeParam) funcData {
	if len(resolution.NonDefaultedTypeParams(tparams)) == 0 {
		return fn
	}
	tref := formatTypeParamsRef(tparams)
	fn.OldTypeName += tref
	fn.NewTypeName += tref
	fn.TypeParamsDecl = formatTypeParamsDecl(tparams)
	if fn.Kind == "struct" {
		fn.ZeroValue = fn.NewTypeName + "{}"
	}
	return fn
}

// formatTypeParamsDecl renders the type-param list as it appears in a function
// signature: "" when the slice is empty, "[Details any, V comparable]" when
// non-empty. Constraints fall back to "any" when none is set on the param.
func formatTypeParamsDecl(tps []resolution.TypeParam) string {
	tps = resolution.NonDefaultedTypeParams(tps)
	if len(tps) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("[")
	for i, tp := range tps {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(tp.Name)
		b.WriteString(" ")
		if tp.Constraint != nil {
			b.WriteString(tp.Constraint.Name)
		} else {
			b.WriteString("any")
		}
	}
	b.WriteString("]")
	return b.String()
}

// formatTypeParamsRef renders the type-param list as it appears at a use site
// (parameter type, return type, type-param pass-through): "" when empty,
// "[Details, V]" otherwise.
func formatTypeParamsRef(tps []resolution.TypeParam) string {
	tps = resolution.NonDefaultedTypeParams(tps)
	if len(tps) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("[")
	for i, tp := range tps {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(tp.Name)
	}
	b.WriteString("]")
	return b.String()
}

func findField(fields []resolution.Field, name string) *resolution.Field {
	for i := range fields {
		if fields[i].Name == name {
			return &fields[i]
		}
	}
	return nil
}

// arrayBaseRef returns the element of the array that the Go type of an alias or
// distinct type is, through any chain of aliases and distinct types.
func arrayBaseRef(
	typ resolution.Type,
	table *resolution.Table,
) (resolution.TypeRef, bool) {
	ref, ok := genericBaseRef(typ, table, "Array", 1)
	if !ok {
		return resolution.TypeRef{}, false
	}
	return ref.TypeArgs[0], true
}

// mapBaseRef returns the map that the Go type of an alias or distinct type is, through
// any chain of aliases and distinct types.
func mapBaseRef(
	typ resolution.Type,
	table *resolution.Table,
) (resolution.TypeRef, bool) {
	return genericBaseRef(typ, table, "Map", 2)
}

// genericBaseRef returns the reference to the builtin generic name, with at least
// minArgs type arguments, that the Go type of an alias or distinct type is.
func genericBaseRef(
	typ resolution.Type,
	table *resolution.Table,
	name string,
	minArgs int,
) (resolution.TypeRef, bool) {
	base, ok := wrappedRef(typ)
	if !ok {
		return resolution.TypeRef{}, false
	}
	_, ref, ok := underlyingTarget(base, table)
	return ref, ok && ref.Name == name && len(ref.TypeArgs) >= minArgs
}

// typeArraySize returns the size of the fixed-size array an alias or distinct type
// names in Go, or nil for any other type.
func typeArraySize(typ resolution.Type, table *resolution.Table) *int64 {
	switch form := typ.Form.(type) {
	case resolution.AliasForm:
		return arrays.Size(form.Target, table)
	case resolution.DistinctForm:
		return arrays.Size(form.Base, table)
	default:
		return nil
	}
}

func substituteTypeParams(
	sf resolution.StructForm,
	typeArgs []resolution.TypeRef,
) resolution.StructForm {
	if len(sf.TypeParams) == 0 {
		return sf
	}
	paramMap := make(map[string]resolution.TypeRef, len(sf.TypeParams))
	for i, tp := range sf.TypeParams {
		if i < len(typeArgs) {
			paramMap[tp.Name] = typeArgs[i]
		} else if tp.HasDefault() {
			paramMap[tp.Name] = *tp.Default
		}
	}
	newFields := make([]resolution.Field, len(sf.Fields))
	for i, f := range sf.Fields {
		newFields[i] = f
		newFields[i].Type = substituteRef(f.Type, paramMap)
	}
	result := sf
	result.Fields = newFields
	return result
}

func substituteRef(
	ref resolution.TypeRef,
	paramMap map[string]resolution.TypeRef,
) resolution.TypeRef {
	if ref.TypeParam != nil {
		if concrete, ok := paramMap[ref.TypeParam.Name]; ok {
			return concrete
		}
	}
	if len(ref.TypeArgs) > 0 {
		newArgs := make([]resolution.TypeRef, len(ref.TypeArgs))
		for i, arg := range ref.TypeArgs {
			newArgs[i] = substituteRef(arg, paramMap)
		}
		result := ref
		result.TypeArgs = newArgs
		return result
	}
	return ref
}

// valueStepNames returns the functions in the hand-written Go files of dir that return
// exactly one value. A missing dir holds none.
func valueStepNames(dir string) (set.Set[string], error) {
	names := make(set.Set[string])
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return names, nil
	}
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".go") ||
			strings.HasSuffix(n, ".gen.go") || strings.HasSuffix(n, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(
			fset, filepath.Join(dir, n), nil, parser.SkipObjectResolution,
		)
		if err != nil {
			return nil, err
		}
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if ok && fd.Recv == nil && fd.Type.Results.NumFields() == 1 {
				names.Add(fd.Name.Name)
			}
		}
	}
	return names, nil
}
