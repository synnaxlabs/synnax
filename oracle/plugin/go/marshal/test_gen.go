// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package marshal

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"text/template"

	"github.com/synnaxlabs/oracle/internal/casing"
	"github.com/synnaxlabs/oracle/plugin"
	"github.com/synnaxlabs/oracle/plugin/domain"
	"github.com/synnaxlabs/oracle/plugin/go/internal/naming"
	"github.com/synnaxlabs/oracle/plugin/go/internal/typemap"
	"github.com/synnaxlabs/oracle/plugin/go/internal/versioning"
	"github.com/synnaxlabs/oracle/plugin/go/types"
	"github.com/synnaxlabs/oracle/plugin/output"
	"github.com/synnaxlabs/oracle/plugin/resolver"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

type testFileOutput struct {
	Package        string
	PkgImport      string
	ExtraImports   map[string]string
	NeedsUUID      bool
	SharedFixtures []sharedFixture
	Tests          []testEntry
	GenericTests   []genericTestEntry
	// NeedsTypes is true when a test pins a stored name with types.Name.
	NeedsTypes bool
	// TypesAlias names the x/types import when another import takes the name types.
	TypesAlias string
}

// sharedFixture is a package-level fixture var shared by every test case that
// embeds the same struct, replacing per-entry copies of identical literals.
type sharedFixture struct {
	VarName   string
	ValueExpr string
}

type genericTestEntry struct {
	GoName     string
	Receiver   string
	TypeParams []typeParamData
	Cases      []testCase
	// StoredName is the name of the Gorp table that stores the type, or empty when the
	// type is not a @go entry.
	StoredName string
}

type testCase struct {
	Name      string
	ValueExpr string
}

type testEntry struct {
	GoName   string
	Receiver string
	Cases    []testCase
	// StoredName is the name of the Gorp table that stores the type, or empty when the
	// type is not a @go entry.
	StoredName string
}

type valueMode int

const (
	modeFullyPopulated valueMode = iota
	modeZeroValue
	modeEmptyCollections
)

// generateTestCodecFile renders the codec test file, then renders it again when it
// imports two packages that derive one alias, so the aliases follow
// naming.ImportAliases.
func generateTestCodecFile(
	packageName string,
	parentPath string,
	entries []codecEntry,
	table *resolution.Table,
	repoRoot string,
	pins versioning.Pins,
) ([]byte, error) {
	pkgImport := resolveGoImportPath(parentPath, repoRoot)
	imports := make(map[string]string)
	content, err := renderTestCodecFile(
		packageName, parentPath, pkgImport, entries, table, repoRoot, pins, nil,
		imports,
	)
	if err != nil {
		return nil, err
	}
	aliases := naming.ImportAliases(slices.Collect(maps.Keys(imports)), pkgImport)
	if len(aliases) == 0 {
		return content, nil
	}
	return renderTestCodecFile(
		packageName, parentPath, pkgImport, entries, table, repoRoot, pins,
		aliases, make(map[string]string),
	)
}

// renderTestCodecFile renders the codec test file, recording its imports into
// imports. aliases forces the alias of each import path it holds.
func renderTestCodecFile(
	packageName string,
	parentPath string,
	pkgImport string,
	entries []codecEntry,
	table *resolution.Table,
	repoRoot string,
	pins versioning.Pins,
	aliases map[string]string,
	imports map[string]string,
) ([]byte, error) {
	r := &testFileRenderer{
		fo: testFileOutput{
			Package:      packageName,
			PkgImport:    pkgImport,
			ExtraImports: imports,
		},
		table:        table,
		repoRoot:     repoRoot,
		packageName:  packageName,
		parentPath:   parentPath,
		aliases:      aliases,
		pins:         pins,
		sharedVars:   make(map[string]string),
		varNameOwner: make(map[string]string),
	}
	for _, e := range entries {
		if err := r.addSharedFixtures(e); err != nil {
			return nil, err
		}
	}
	for _, e := range entries {
		if err := r.addTests(e); err != nil {
			return nil, err
		}
	}
	if len(r.fo.Tests) == 0 && len(r.fo.GenericTests) == 0 {
		return nil, nil
	}
	if r.fo.NeedsTypes {
		r.fo.setTypesAlias(imports)
	}
	tmpl, err := template.New("codec_test").Funcs(template.FuncMap{
		"concreteGoType": concreteGoTypeForConstraint,
		"tpNames":        tpNames,
		"sortedImports":  sortedImports,
	}).Parse(testCodecTemplate)
	if err != nil {
		return nil, errors.Wrap(err, "failed to parse test template")
	}
	content, err := plugin.Render(tmpl, r.fo)
	if err != nil {
		return nil, errors.Wrap(err, "failed to execute test template")
	}
	return content, nil
}

// setTypesAlias sets the alias of the x/types import of a file that also has imports.
func (o *testFileOutput) setTypesAlias(imports map[string]string) {
	const typesImport = "github.com/synnaxlabs/x/types"
	if alias, ok := imports[typesImport]; ok {
		// A uint12 or uint20 value already imports it. The caller reads imports to find
		// name clashes, so it keeps the path.
		o.ExtraImports = maps.Clone(imports)
		delete(o.ExtraImports, typesImport)
		o.TypesAlias = alias
	} else if importsName(imports, "types") {
		o.TypesAlias = "xtypes"
	}
}

// importsName reports whether an import in imports binds name.
func importsName(imports map[string]string, name string) bool {
	for path, alias := range imports {
		if alias == name || (alias == "" && naming.AssumedImportName(path) == name) {
			return true
		}
	}
	return false
}

// testFileRenderer accumulates the fixtures and test entries of one codec test file.
type testFileRenderer struct {
	fo          testFileOutput
	table       *resolution.Table
	repoRoot    string
	packageName string
	parentPath  string
	aliases     map[string]string
	pins        versioning.Pins
	// sharedVars maps a struct's qualified name to its shared fixture var.
	sharedVars map[string]string
	// varNameOwner maps a fixture var name to the qualified name that claimed it.
	varNameOwner map[string]string
}

type testMode struct {
	name string
	mode valueMode
}

func (r *testFileRenderer) newBuilder(mode valueMode) *testValueBuilder {
	return &testValueBuilder{
		table:       r.table,
		repoRoot:    r.repoRoot,
		packageName: r.packageName,
		parentPath:  r.parentPath,
		imports:     r.fo.ExtraImports,
		aliases:     r.aliases,
		scope:       pinScope{pins: r.pins},
		pkgPrefix:   r.packageName + ".",
		mode:        mode,
		sharedVars:  r.sharedVars,
	}
}

func (r *testFileRenderer) collectUUID(b *testValueBuilder) {
	if b.needsUUID {
		r.fo.NeedsUUID = true
	}
}

// addSharedFixtures adds a shared fixture for each struct that a union entry embeds.
func (r *testFileRenderer) addSharedFixtures(e codecEntry) error {
	uform, isUnion := e.Type.Form.(resolution.UnionForm)
	if !isUnion {
		return nil
	}
	if err := r.ensureSharedExtends(uform.Extends); err != nil {
		return err
	}
	for _, v := range uform.Variants {
		payload, ok := v.Type.Resolve(r.table)
		if !ok {
			continue
		}
		if err := r.ensureShared(payload, v.Type); err != nil {
			return err
		}
		pform, ok := payload.Form.(resolution.StructForm)
		if !ok || !v.Inline {
			continue
		}
		if err := r.ensureSharedExtends(pform.Extends); err != nil {
			return err
		}
	}
	return nil
}

func (r *testFileRenderer) ensureSharedExtends(extends []resolution.TypeRef) error {
	for _, ext := range extends {
		if parent, ok := ext.Resolve(r.table); ok {
			if err := r.ensureShared(parent, ext); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *testFileRenderer) ensureShared(
	typ resolution.Type,
	ref resolution.TypeRef,
) error {
	form, ok := typ.Form.(resolution.StructForm)
	if !ok || form.IsGeneric() || typ.Synthetic {
		return nil
	}
	if _, ok := r.sharedVars[typ.QualifiedName]; ok {
		return nil
	}
	varName := "fullyPopulated" + naming.GetGoName(typ)
	if owner, taken := r.varNameOwner[varName]; taken && owner != typ.QualifiedName {
		return nil
	}
	b := r.newBuilder(modeFullyPopulated)
	b.sharedVars = nil
	expr, err := b.valueExpr(typ, ref)
	if err != nil {
		return errors.Wrapf(err, "failed to generate shared fixture for %s", typ.Name)
	}
	if expr == "" {
		return nil
	}
	r.collectUUID(b)
	r.varNameOwner[varName] = typ.QualifiedName
	r.sharedVars[typ.QualifiedName] = varName
	r.fo.SharedFixtures = append(r.fo.SharedFixtures, sharedFixture{
		VarName:   varName,
		ValueExpr: expr,
	})
	return nil
}

// storedName returns the name that types.Name gives a @go entry type, which Gorp
// stores as its key prefix, table name, and migration namespace. It returns "" for a
// type that is not a @go entry. A generic entry needs a table name, since the Go name
// of an instance holds its type arguments.
func (r *testFileRenderer) storedName(e codecEntry) (string, error) {
	if !domain.HasExprFromType(e.Type, "go", "entry") {
		return "", nil
	}
	if table := domain.GetStringFromType(e.Type, "go", "entry"); table != "" {
		r.fo.NeedsTypes = true
		return table, nil
	}
	if form, ok := e.Type.Form.(resolution.StructForm); ok &&
		len(nonDefaultedTypeParams(form)) > 0 {
		return "", errors.Newf("generic @go entry %s needs a table name", e.GoName)
	}
	r.fo.NeedsTypes = true
	return e.GoName, nil
}

func (r *testFileRenderer) addTests(e codecEntry) error {
	recv := receiverName(e.GoName)
	// In test files the receiver is used as a local variable, so it must not shadow the
	// package import alias.
	if recv == r.packageName {
		recv += "v"
	}
	storedName, err := r.storedName(e)
	if err != nil {
		return err
	}
	if uform, isUnion := e.Type.Form.(resolution.UnionForm); isUnion {
		return r.addUnionTest(e, uform, recv, storedName)
	}
	form, ok := e.Type.Form.(resolution.StructForm)
	if !ok {
		return nil
	}
	modes := []testMode{
		{"fully populated", modeFullyPopulated},
		{"zero values", modeZeroValue},
	}
	if typeHasCollections(e.Type, r.table) {
		modes = append(modes, testMode{"empty collections", modeEmptyCollections})
	}
	if typeParams := nonDefaultedTypeParams(form); len(typeParams) > 0 {
		return r.addGenericTest(e, form, recv, typeParams, modes, storedName)
	}
	return r.addStructTest(e, recv, modes, storedName)
}

func (r *testFileRenderer) addUnionTest(
	e codecEntry,
	uform resolution.UnionForm,
	recv string,
	storedName string,
) error {
	te := testEntry{GoName: e.GoName, Receiver: recv, StoredName: storedName}
	for _, v := range uform.Variants {
		b := r.newBuilder(modeFullyPopulated)
		valueExpr, err := b.unionExpr(e.Type, uform, v)
		if err != nil {
			return errors.Wrapf(
				err,
				"failed to generate test value for %s variant %q",
				e.GoName,
				v.Name,
			)
		}
		r.collectUUID(b)
		te.Cases = append(te.Cases, testCase{
			Name:      v.Name + " variant",
			ValueExpr: valueExpr,
		})
	}
	r.fo.Tests = append(r.fo.Tests, te)
	return nil
}

// nonDefaultedTypeParams returns the type params the encoder keeps generic.
func nonDefaultedTypeParams(form resolution.StructForm) []typeParamData {
	if !form.IsGeneric() {
		return nil
	}
	var typeParams []typeParamData
	for _, tp := range form.TypeParams {
		if tp.HasDefault() {
			continue
		}
		typeParams = append(typeParams, typeParamData{
			Name:       tp.Name,
			Constraint: typemap.TypeParamConstraint(tp),
		})
	}
	return typeParams
}

// addGenericTest adds a test for a generic struct, with concrete types substituted for
// its type params.
func (r *testFileRenderer) addGenericTest(
	e codecEntry,
	form resolution.StructForm,
	recv string,
	typeParams []typeParamData,
	modes []testMode,
	storedName string,
) error {
	typeArgMap := make(map[string]resolution.TypeRef)
	for _, tp := range form.TypeParams {
		if tp.HasDefault() {
			typeArgMap[tp.Name] = *tp.Default
		} else {
			typeArgMap[tp.Name] = concreteTypeRefForConstraint(tp)
		}
	}
	fields := resolution.UnifiedFields(e.Type, r.table)
	substituted := make([]resolution.Field, len(fields))
	for i, f := range fields {
		substituted[i] = f
		substituted[i].Type = resolution.SubstituteTypeRef(f.Type, typeArgMap)
	}
	concreteTypeArgs := make([]string, 0, len(typeParams))
	for _, tp := range typeParams {
		concreteTypeArgs = append(
			concreteTypeArgs,
			concreteGoTypeForConstraint(tp.Constraint),
		)
	}
	concreteGoName := e.GoName + "[" + strings.Join(concreteTypeArgs, ", ") + "]"
	gte := genericTestEntry{
		GoName:     e.GoName,
		Receiver:   recv,
		TypeParams: typeParams,
		StoredName: storedName,
	}
	for _, m := range modes {
		b := r.newBuilder(m.mode)
		b.scope.owners = []string{e.Type.QualifiedName}
		fieldExprs, err := b.substitutedFieldExprs(substituted, m.name, e.GoName)
		if err != nil {
			return err
		}
		if fieldExprs, err = b.wrapHidden(e.Type, typeArgMap, fieldExprs); err != nil {
			return err
		}
		r.collectUUID(b)
		valueExpr := b.formatComposite(b.pkgPrefix+concreteGoName, fieldExprs)
		gte.Cases = append(gte.Cases, testCase{Name: m.name, ValueExpr: valueExpr})
	}
	r.fo.GenericTests = append(r.fo.GenericTests, gte)
	return nil
}

// substitutedFieldExprs returns a `Name: value` expression for each field the codec
// encodes. Its errors name the test case and the struct.
func (b *testValueBuilder) substitutedFieldExprs(
	fields []resolution.Field,
	caseName, goName string,
) ([]string, error) {
	var fieldExprs []string
	for _, f := range fields {
		if f.Type.Name == "nil" {
			continue
		}
		if domain.GetStringFromField(f, "go", "marshal") == "omit" {
			continue
		}
		r, ok := f.Type.Resolve(b.table)
		if !ok {
			continue
		}
		b.fieldIndex++
		fieldGoName := naming.GetFieldName(f)
		var expr string
		var err error
		if f.Optional && !typemap.Nilable(f.Type, b.table) {
			expr, err = b.optionalExpr(r, f.Type)
		} else {
			expr, err = b.valueExpr(r, f.Type)
		}
		if err != nil {
			return nil, errors.Wrapf(
				err,
				"failed to generate %s test value for %s field %s",
				caseName,
				goName,
				fieldGoName,
			)
		}
		if expr != "" {
			fieldExprs = append(fieldExprs, fieldGoName+": "+expr)
		}
	}
	return fieldExprs, nil
}

func (r *testFileRenderer) addStructTest(
	e codecEntry,
	recv string,
	modes []testMode,
	storedName string,
) error {
	te := testEntry{GoName: e.GoName, Receiver: recv, StoredName: storedName}
	for _, m := range modes {
		if m.mode == modeFullyPopulated {
			if varName, ok := r.sharedVars[e.Type.QualifiedName]; ok {
				te.Cases = append(te.Cases, testCase{Name: m.name, ValueExpr: varName})
				continue
			}
		}
		b := r.newBuilder(m.mode)
		valueExpr, err := b.buildStructLiteral(e.Type, e.GoName)
		if err != nil {
			return errors.Wrapf(
				err,
				"failed to generate %s test value for %s",
				m.name,
				e.GoName,
			)
		}
		r.collectUUID(b)
		te.Cases = append(te.Cases, testCase{Name: m.name, ValueExpr: valueExpr})
	}
	r.fo.Tests = append(r.fo.Tests, te)
	return nil
}

func concreteTypeRefForConstraint(tp resolution.TypeParam) resolution.TypeRef {
	return resolution.TypeRef{Name: concreteOracleTypeForConstraint(tp)}
}

func concreteOracleTypeForConstraint(tp resolution.TypeParam) string {
	if tp.Constraint != nil {
		switch tp.Constraint.Name {
		case "comparable":
			return "string"
		case "integer":
			return "int64"
		case "float":
			return "float64"
		case "number":
			return "int64"
		}
	}
	return "string"
}

func concreteGoTypeForConstraint(constraint string) string {
	switch constraint {
	case "comparable":
		return "string"
	case "integer":
		return "int64"
	case "float":
		return "float64"
	case "number":
		return "int64"
	case "any":
		return "string"
	default:
		return "string"
	}
}

func typeHasCollections(typ resolution.Type, table *resolution.Table) bool {
	fields := resolution.UnifiedFields(typ, table)
	for _, f := range fields {
		resolved, ok := f.Type.Resolve(table)
		if !ok {
			continue
		}
		actual, _ := typemap.UnwrapTypeRef(resolved, f.Type, table)
		if bg, ok := actual.Form.(resolution.BuiltinGenericForm); ok {
			if bg.Name == "Array" || bg.Name == "Map" {
				return true
			}
		}
	}
	return false
}

// testValueBuilder generates Go expressions for test values.
type testValueBuilder struct {
	table       *resolution.Table
	repoRoot    string
	packageName string
	parentPath  string
	imports     map[string]string
	// aliases forces the alias of each import path it holds.
	aliases   map[string]string
	scope     pinScope
	pkgPrefix string
	needsUUID bool
	depth     int
	// visits counts the values of each type on the path from the fixture root, so a
	// recursive type nests one populated level.
	visits     map[string]int
	fieldIndex int
	mode       valueMode
	// sharedVars maps a struct's qualified name to a package-level fixture
	// var that union embeds reference instead of inlining the literal. Nil
	// while building the fixtures themselves, so they never reference each
	// other (package-level init cycles).
	sharedVars map[string]string
}

func (b *testValueBuilder) buildStructLiteral(
	typ resolution.Type, goName string,
) (string, error) {
	defer b.visit(typ.QualifiedName)()
	fieldExprs, err := b.buildStructFieldExprs(typ)
	if err != nil {
		return "", errors.Wrapf(err, "type %s", goName)
	}
	return b.formatComposite(b.pkgPrefix+goName, fieldExprs), nil
}

// visit records a value of the named type on the path and returns a func that removes
// it.
func (b *testValueBuilder) visit(name string) func() {
	if b.visits == nil {
		b.visits = make(map[string]int)
	}
	b.visits[name]++
	return func() { b.visits[name]-- }
}

// cutsStruct reports whether structExpr cuts a value of the struct typ, with the type
// arguments args, to an empty literal: typ repeats on the path, or it nests too deep
// and its zero value encodes. Go has no struct that holds itself in a required field,
// so building a deep struct that holds a union ends.
func (b *testValueBuilder) cutsStruct(
	typ resolution.Type,
	args []resolution.TypeRef,
) bool {
	return b.visits[typ.QualifiedName] > 1 ||
		(b.depth > 2 && !holdsUnion(typ, args, b.table, set.New[string]()))
}

// enterZeroMode builds values in the zero mode until the returned func runs. The zero
// mode holds no element and no optional value, so it ends a recursive type.
func (b *testValueBuilder) enterZeroMode() func() {
	mode := b.mode
	b.mode = modeZeroValue
	return func() { b.mode = mode }
}

// cutsToInvalid reports whether building a value of ref cuts a struct, itself or one it
// holds in a required field, to an empty literal that does not encode, since the struct
// holds a union with no variant. A collection or optional value then holds no element.
func (b *testValueBuilder) cutsToInvalid(
	_ resolution.Type,
	ref resolution.TypeRef,
) bool {
	return b.reachesInvalidCut(ref, set.New[string]())
}

// reachesInvalidCut reports whether ref, or a type that ref holds through required
// fields or through every variant of a union, is a struct that repeats on the path and
// holds a union, or a union that repeats and has no variant whose empty payload
// encodes. seen holds the types on the path, to guard against cycles.
func (b *testValueBuilder) reachesInvalidCut(
	ref resolution.TypeRef,
	seen set.Set[string],
) bool {
	if size, fixed := resolution.ArraySize(ref, b.table); fixed {
		elem, ok := resolution.ArrayElement(ref, b.table)
		return ok && size > 0 && b.reachesInvalidCut(elem, seen)
	}
	resolved, ok := ref.Resolve(b.table)
	if !ok {
		return false
	}
	actual, args := typemap.UnwrapTypeRef(resolved, ref, b.table)
	if seen.Contains(actual.QualifiedName) {
		return false
	}
	if form, ok := actual.Form.(resolution.UnionForm); ok {
		if b.visits[actual.QualifiedName] > 1 {
			_, encodes := cutVariant(form, resolution.UnionVariant{}, b.table)
			return !encodes
		}
		seen.Add(actual.QualifiedName)
		defer seen.Remove(actual.QualifiedName)
		return b.unionReachesInvalidCut(form, seen)
	}
	if _, ok := actual.Form.(resolution.StructForm); !ok {
		return false
	}
	seen.Add(actual.QualifiedName)
	defer seen.Remove(actual.QualifiedName)
	if b.visits[actual.QualifiedName] > 1 &&
		holdsUnion(actual, args, b.table, set.New[string]()) {
		return true
	}
	argMap := resolution.TypeArgMap(resolution.TypeParams(actual.Form), args)
	for _, f := range resolution.UnifiedFields(actual, b.table) {
		if f.Optional || f.Type.Name == "nil" ||
			domain.GetStringFromField(f, "go", "marshal") == "omit" {
			continue
		}
		if b.reachesInvalidCut(resolution.SubstituteTypeRef(f.Type, argMap), seen) {
			return true
		}
	}
	return false
}

// unionReachesInvalidCut reports whether a base of the union form, or the payload of
// each of its variants, reaches an invalid cut.
func (b *testValueBuilder) unionReachesInvalidCut(
	form resolution.UnionForm,
	seen set.Set[string],
) bool {
	for _, ext := range form.Extends {
		if b.reachesInvalidCut(ext, seen) {
			return true
		}
	}
	for _, v := range form.Variants {
		if !b.reachesInvalidCut(v.Type, seen) {
			return false
		}
	}
	return len(form.Variants) > 0
}

// cutVariant returns the variant that a union cut at the nesting limit holds: the
// first variant whose empty payload encodes, or v when none does. encodes reports
// whether the empty payload of the returned variant encodes.
func cutVariant(
	form resolution.UnionForm,
	v resolution.UnionVariant,
	table *resolution.Table,
) (cut resolution.UnionVariant, encodes bool) {
	for _, ext := range form.Extends {
		if refHoldsUnion(ext, table, set.New[string]()) {
			return v, false
		}
	}
	for _, candidate := range form.Variants {
		if !refHoldsUnion(candidate.Type, table, set.New[string]()) {
			return candidate, true
		}
	}
	return v, false
}

// buildVariant returns the variant that unionExpr builds in place of v: v when its
// payload cuts no struct to an empty literal that does not encode, else the first
// variant that cuts none, else v.
func (b *testValueBuilder) buildVariant(
	form resolution.UnionForm,
	v resolution.UnionVariant,
) resolution.UnionVariant {
	if !b.reachesInvalidCut(v.Type, set.New[string]()) {
		return v
	}
	for _, candidate := range form.Variants {
		if !b.reachesInvalidCut(candidate.Type, set.New[string]()) {
			return candidate
		}
	}
	return v
}

func (b *testValueBuilder) formatComposite(typeName string, entries []string) string {
	if len(entries) == 0 {
		return typeName + "{}"
	}
	singleLine := typeName + "{" + strings.Join(entries, ", ") + "}"
	if len(entries) <= 2 && len(singleLine) <= 80 {
		return singleLine
	}
	return typeName + "{\n" + strings.Join(entries, ",\n") + ",\n}"
}

func (b *testValueBuilder) buildFieldExprs(
	fields []resolution.Field,
) ([]string, error) {
	var fieldExprs []string
	for _, f := range fields {
		if f.Type.Name == "nil" {
			continue
		}
		if domain.GetStringFromField(f, "go", "marshal") == "omit" {
			continue
		}
		resolved, ok := f.Type.Resolve(b.table)
		if !ok {
			continue
		}
		b.fieldIndex++
		fieldGoName := naming.GetFieldName(f)
		var expr string
		var err error
		if f.Optional && !typemap.Nilable(f.Type, b.table) {
			expr, err = b.optionalExpr(resolved, f.Type)
		} else {
			expr, err = b.valueExpr(resolved, f.Type)
		}
		if err != nil {
			return nil, errors.Wrapf(err, "field %s", fieldGoName)
		}
		if expr != "" {
			fieldExprs = append(fieldExprs, fieldGoName+": "+expr)
		}
	}
	return fieldExprs, nil
}

func (b *testValueBuilder) buildStructFieldExprs(
	typ resolution.Type,
) ([]string, error) {
	form, ok := typ.Form.(resolution.StructForm)
	if !ok {
		return nil, nil
	}
	// An inline payload belongs to its union, which already owns the fields.
	if !typ.Synthetic {
		defer b.scope.enter(typ.QualifiedName)()
	}
	if types.CanEmbed(form, b.table) {
		return b.buildEmbeddedStructFieldExprs(form)
	}
	fields := resolution.UnifiedFields(typ, b.table)
	return b.buildFieldExprs(substituteDefaultTypeParams(form, fields))
}

// substituteDefaultTypeParams rewrites fields typed by a type parameter that carries a
// default to the default's type. Go monomorphizes such a parameter away, so the
// generated struct holds the default and the fixture must build a value for it.
func substituteDefaultTypeParams(
	form resolution.StructForm,
	fields []resolution.Field,
) []resolution.Field {
	if !form.IsGeneric() {
		return fields
	}
	typeArgs := make(map[string]resolution.TypeRef)
	for _, tp := range form.TypeParams {
		if tp.HasDefault() {
			typeArgs[tp.Name] = *tp.Default
		}
	}
	if len(typeArgs) == 0 {
		return fields
	}
	out := make([]resolution.Field, len(fields))
	for i, f := range fields {
		out[i] = f
		out[i].Type = resolution.SubstituteTypeRef(f.Type, typeArgs)
	}
	return out
}

func (b *testValueBuilder) buildEmbeddedStructFieldExprs(
	form resolution.StructForm,
) ([]string, error) {
	type embed struct {
		typ    resolution.Type
		goName string
		fields []string
	}
	var embeds []embed
	for _, extendsRef := range form.Extends {
		parent, ok := extendsRef.Resolve(b.table)
		if !ok {
			continue
		}
		parentFieldExprs, err := b.buildStructFieldExprs(parent)
		if err != nil {
			return nil, err
		}
		embeds = append(embeds, embed{
			typ:    parent,
			goName: naming.GetGoName(parent),
			fields: parentFieldExprs,
		})
	}
	childFieldExprs, err := b.buildFieldExprs(
		declaredFields(form.Extends, form.Fields, b.table),
	)
	if err != nil {
		return nil, err
	}
	// An embedded name outranks a field promoted out of a sibling embed, and Go rejects
	// a literal keying both an embed and a field promoted out of it. Reserve every
	// embed name first so a colliding sibling keeps its wrapper.
	taken := literalKeys(childFieldExprs)
	b.reserveEmbedNames(form, taken)
	var exprs []string
	for _, e := range embeds {
		// A promoted field may key the outer literal directly, so the embedded wrapper
		// is only needed when the name is already spoken for.
		if len(e.fields) > 0 && !anyKeyTaken(taken, e.fields) {
			for _, f := range e.fields {
				taken.Add(literalKey(f))
			}
			exprs = append(exprs, e.fields...)
			continue
		}
		parentGoType, err := b.goTypeName(e.typ)
		if err != nil {
			return nil, err
		}
		exprs = append(exprs, e.goName+": "+b.formatComposite(parentGoType, e.fields))
	}
	exprs = append(exprs, childFieldExprs...)
	return exprs, nil
}

// reserveEmbedNames adds to taken the name of each type that the struct form embeds,
// itself or through its parents.
func (b *testValueBuilder) reserveEmbedNames(
	form resolution.StructForm,
	taken set.Set[string],
) {
	if !types.CanEmbed(form, b.table) {
		return
	}
	for _, ref := range form.Extends {
		if parent, ok := ref.Resolve(b.table); ok {
			taken.Add(naming.GetGoName(parent))
		}
		if base, _, ok := resolution.Dealias(ref, b.table); ok {
			if baseForm, ok := base.Form.(resolution.StructForm); ok {
				b.reserveEmbedNames(baseForm, taken)
			}
		}
	}
}

// literalKey returns the field name a "Name: value" literal entry sets.
func literalKey(expr string) string {
	name, _, _ := strings.Cut(expr, ":")
	return strings.TrimSpace(name)
}

func literalKeys(exprs []string) set.Set[string] {
	keys := make(set.Set[string], len(exprs))
	for _, e := range exprs {
		keys.Add(literalKey(e))
	}
	return keys
}

func anyKeyTaken(taken set.Set[string], exprs []string) bool {
	for _, e := range exprs {
		if taken.Contains(literalKey(e)) {
			return true
		}
	}
	return false
}

// declaredFields drops fields that restate an inherited default without changing
// the type. An embedded parent declares them, so the type has no own member.
func declaredFields(
	extends []resolution.TypeRef,
	fields []resolution.Field,
	table *resolution.Table,
) []resolution.Field {
	defaultOnly := resolver.DefaultOnlyOverrides(extends, fields, table)
	if len(defaultOnly) == 0 {
		return fields
	}
	own := make([]resolution.Field, 0, len(fields))
	for _, f := range fields {
		if !defaultOnly.Contains(f.Name) {
			own = append(own, f)
		}
	}
	return own
}

func (b *testValueBuilder) optionalExpr(
	resolved resolution.Type, ref resolution.TypeRef,
) (string, error) {
	if b.mode == modeZeroValue || b.cutsToInvalid(resolved, ref) {
		return "nil", nil
	}
	inner, err := b.valueExpr(resolved, ref)
	if err != nil {
		return "", err
	}
	if inner == "" {
		return "nil", nil
	}
	// Composite literals carry their type; bare primitives are cast so the
	// pointer gets the declared type (e.g., new(uint8(5)), not *int).
	if strings.Contains(inner, "{") {
		return fmt.Sprintf("new(%s)", inner), nil
	}
	goType, err := b.goTypeName(resolved)
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(inner, goType+"(") {
		return fmt.Sprintf("new(%s)", inner), nil
	}
	return fmt.Sprintf("new(%s(%s))", goType, inner), nil
}

func (b *testValueBuilder) valueExpr(
	resolved resolution.Type, ref resolution.TypeRef,
) (string, error) {
	actual, effectiveTypeArgs := typemap.UnwrapTypeRef(resolved, ref, b.table)

	switch form := actual.Form.(type) {
	case resolution.StructForm:
		return b.structExpr(actual, form, effectiveTypeArgs)
	case resolution.BuiltinGenericForm:
		if form.Name == "Array" && len(effectiveTypeArgs) > 0 {
			prefix := "[]"
			size, fixed := resolution.ArraySize(ref, b.table)
			if fixed {
				prefix = fmt.Sprintf("[%d]", size)
			}
			return b.arrayExpr(prefix, effectiveTypeArgs[0], fixed, size)
		}
		if form.Name == "Map" && len(effectiveTypeArgs) >= 2 {
			return b.mapExpr(effectiveTypeArgs[0], effectiveTypeArgs[1])
		}
		return "", nil

	case resolution.EnumForm:
		return b.enumExpr(resolved, form)

	case resolution.UnionForm:
		if len(form.Variants) == 0 {
			return "", errors.Newf("union %s has no variants", actual.Name)
		}
		return b.unionExpr(actual, form, form.Variants[0])
	default:
		return b.primitiveExpr(resolved)
	}
}

// structExpr builds a literal of the struct actual with each field it encodes
// populated. Beyond the depth cutoff it falls back to an empty literal.
func (b *testValueBuilder) structExpr(
	actual resolution.Type,
	form resolution.StructForm,
	effectiveTypeArgs []resolution.TypeRef,
) (string, error) {
	typeArgSuffix := ""
	if form.IsGeneric() {
		var err error
		if typeArgSuffix, err = b.typeArgSuffix(effectiveTypeArgs); err != nil {
			return "", err
		}
	}
	if b.cutsStruct(actual, effectiveTypeArgs) {
		goType, err := b.goTypeName(actual)
		if err != nil {
			return "", err
		}
		// A struct that holds a union has no zero value that encodes, in any mode.
		if zeroReadsBack(actual, effectiveTypeArgs, b.table, set.New[string]()) ||
			holdsUnion(actual, effectiveTypeArgs, b.table, set.New[string]()) {
			return goType + typeArgSuffix + "{}", nil
		}
		defer b.enterZeroMode()()
	}
	b.depth++
	defer func() { b.depth-- }()
	defer b.visit(actual.QualifiedName)()
	goName := naming.GetGoName(actual)
	structPath := output.GetPath(actual, "go")
	prefix := b.pkgPrefix
	if structPath != "" && structPath != b.parentPath {
		goType, err := b.goTypeName(actual)
		if err != nil {
			return "", err
		}
		prefix = strings.TrimSuffix(goType, goName)
	}
	if form.IsGeneric() && len(effectiveTypeArgs) > 0 {
		fieldExprs, err := b.genericFieldExprs(actual, form, effectiveTypeArgs)
		if err != nil {
			return "", err
		}
		return b.formatComposite(prefix+goName+typeArgSuffix, fieldExprs), nil
	}
	fieldExprs, err := b.buildStructFieldExprs(actual)
	if err != nil {
		return "", err
	}
	return b.formatComposite(prefix+goName, fieldExprs), nil
}

// genericFieldExprs returns a `Name: value` expression for each field of the generic
// struct actual that the codec encodes, with its type params substituted.
func (b *testValueBuilder) genericFieldExprs(
	actual resolution.Type,
	form resolution.StructForm,
	effectiveTypeArgs []resolution.TypeRef,
) ([]string, error) {
	typeArgMap := make(map[string]resolution.TypeRef)
	for i, tp := range form.TypeParams {
		if i < len(effectiveTypeArgs) {
			typeArgMap[tp.Name] = effectiveTypeArgs[i]
		} else if tp.HasDefault() {
			typeArgMap[tp.Name] = *tp.Default
		}
	}
	fields := resolution.UnifiedFields(actual, b.table)
	substituted := make([]resolution.Field, len(fields))
	for i, f := range fields {
		substituted[i] = f
		substituted[i].Type = resolution.SubstituteTypeRef(f.Type, typeArgMap)
	}
	var fieldExprs []string
	for i, f := range substituted {
		if f.Type.Name == "nil" {
			continue
		}
		if domain.GetStringFromField(f, "go", "marshal") == "omit" {
			continue
		}
		r, ok := f.Type.Resolve(b.table)
		if !ok {
			continue
		}
		b.fieldIndex++
		fieldGoName := naming.GetFieldName(f)
		// A field typed by a type argument was written in the outer declaration's file,
		// so it keeps the outer pins.
		leave := func() {}
		if !actual.Synthetic && !usesTypeParam(fields[i].Type) {
			leave = b.scope.enter(actual.QualifiedName)
		}
		var expr string
		var err error
		if f.Optional && !typemap.Nilable(f.Type, b.table) {
			expr, err = b.optionalExpr(r, f.Type)
		} else {
			expr, err = b.valueExpr(r, f.Type)
		}
		leave()
		if err != nil {
			return nil, err
		}
		if expr != "" {
			fieldExprs = append(fieldExprs, fieldGoName+": "+expr)
		}
	}
	if !actual.Synthetic {
		defer b.scope.enter(actual.QualifiedName)()
	}
	return b.wrapHidden(actual, typeArgMap, fieldExprs)
}

// wrapHidden returns the `Name: value` entries of a literal of the struct typ, whose
// type params stand for typeArgs. An embedded parent that holds a field which another
// embedded name hides gets a literal of its own. entries holds one entry per field.
func (b *testValueBuilder) wrapHidden(
	typ resolution.Type,
	typeArgs map[string]resolution.TypeRef,
	entries []string,
) ([]string, error) {
	var (
		own      []string
		byParent = make(map[string][]string)
		hidden   = make(set.Set[string])
	)
	for _, f := range resolution.UnifiedFields(typ, b.table) {
		i := slices.IndexFunc(entries, func(e string) bool {
			return literalKey(e) == naming.GetFieldName(f)
		})
		if i < 0 {
			continue
		}
		path := types.EmbedPath(typ, f.Name, b.table)
		if len(path) == 0 {
			own = append(own, entries[i])
			continue
		}
		byParent[path[0]] = append(byParent[path[0]], entries[i])
		if types.FieldSelector(typ, f, b.table) != naming.GetFieldName(f) {
			hidden.Add(path[0])
		}
	}
	if len(hidden) == 0 {
		return entries, nil
	}
	out := make([]string, 0, len(entries))
	for _, ref := range resolution.MustForm[resolution.StructForm](typ).Extends {
		// A struct with a hidden field embeds its parents, so each one resolves.
		parent, _ := ref.Resolve(b.table)
		name := naming.GetGoName(parent)
		if !hidden.Contains(name) {
			out = append(out, byParent[name]...)
			continue
		}
		entry, err := b.wrapParent(
			parent, resolution.SubstituteTypeRef(ref, typeArgs), byParent[name],
		)
		if err != nil {
			return nil, err
		}
		out = append(out, name+": "+entry)
	}
	return append(out, own...), nil
}

// wrapParent returns a literal of the embedded parent that ref names.
func (b *testValueBuilder) wrapParent(
	parent resolution.Type,
	ref resolution.TypeRef,
	entries []string,
) (string, error) {
	goType, err := b.goTypeName(parent)
	if err != nil {
		return "", err
	}
	suffix, err := b.typeArgSuffix(ref.TypeArgs)
	if err != nil {
		return "", err
	}
	base, args := typemap.UnwrapTypeRef(parent, ref, b.table)
	entries, err = b.wrapHidden(
		base, resolution.TypeArgMap(resolution.TypeParams(base.Form), args), entries,
	)
	if err != nil {
		return "", err
	}
	return b.formatComposite(goType+suffix, entries), nil
}

// unionExpr builds a wrapper literal holding the given variant with its base
// and payload structs populated. Beyond the depth cutoff it falls back to an
// empty variant struct, which still encodes (a zero Variant field would not).
func (b *testValueBuilder) unionExpr(
	actual resolution.Type, form resolution.UnionForm, v resolution.UnionVariant,
) (string, error) {
	goType, err := b.goTypeName(actual)
	if err != nil {
		return "", err
	}
	defer b.scope.enter(actual.QualifiedName)()
	goName := naming.GetGoName(actual)
	// A union that holds a union in every variant cuts only when it repeats, since
	// its empty variant does not encode. A union cannot hold itself in every
	// variant, so building it ends.
	cut, encodes := cutVariant(form, v, b.table)
	if b.visits[actual.QualifiedName] > 1 || (b.depth > 2 && encodes) {
		if !encodes || b.variantReadsBack(form, cut) {
			return fmt.Sprintf(
				"%s{Variant: %s%s{}}",
				goType,
				strings.TrimSuffix(goType, goName),
				casing.VariantTypeName(goName, cut.Name),
			), nil
		}
		defer b.enterZeroMode()()
		v = cut
	}
	b.depth++
	defer func() { b.depth-- }()
	defer b.visit(actual.QualifiedName)()
	v = b.buildVariant(form, v)
	variantType := strings.TrimSuffix(goType, goName) +
		casing.VariantTypeName(goName, v.Name)
	payload, ok := v.Type.Resolve(b.table)
	if !ok {
		return "", errors.Newf(
			"union %s variant %q: unresolved payload", actual.Name, v.Name,
		)
	}

	inherited, declared := resolver.VariantBases(form, v, "go", b.table)

	embeds, err := b.baseEmbeds(inherited)
	if err != nil {
		return "", err
	}
	payloadExprs, err := b.payloadExprs(actual, v, payload, inherited, declared)
	if err != nil {
		return "", err
	}
	embeds = append(embeds, payloadExprs...)
	return fmt.Sprintf(
		"%s{Variant: %s}", goType, b.formatComposite(variantType, embeds),
	), nil
}

// variantReadsBack reports whether the empty variant v of form decodes as it was
// encoded.
func (b *testValueBuilder) variantReadsBack(
	form resolution.UnionForm,
	v resolution.UnionVariant,
) bool {
	return !slices.ContainsFunc(
		append(slices.Clone(form.Extends), v.Type),
		func(ref resolution.TypeRef) bool {
			return !refZeroReadsBack(ref, b.table, set.New[string]())
		},
	)
}

// payloadExprs returns the expressions that populate the payload of the union variant
// v: its fields when the payload is inline, else the embedded payload struct.
func (b *testValueBuilder) payloadExprs(
	actual resolution.Type,
	v resolution.UnionVariant,
	payload resolution.Type,
	inherited []resolution.TypeRef,
	declared []resolution.Field,
) ([]string, error) {
	if v.Inline {
		pform, ok := payload.Form.(resolution.StructForm)
		if !ok {
			return nil, errors.Newf(
				"union %s variant %q: inline payload is not a struct",
				actual.Name,
				v.Name,
			)
		}
		return b.buildFieldExprs(append(
			slices.Clone(declared),
			declaredFields(inherited, pform.Fields, b.table)...,
		))
	}
	if varName, ok := b.sharedVars[payload.QualifiedName]; ok &&
		b.mode == modeFullyPopulated {
		return []string{naming.GetGoName(payload) + ": " + varName}, nil
	}
	payloadExpr, err := b.valueExpr(payload, v.Type)
	if err != nil {
		return nil, err
	}
	return []string{naming.GetGoName(payload) + ": " + payloadExpr}, nil
}

// baseEmbeds returns an embedded field expression for each resolved base of a union
// variant.
func (b *testValueBuilder) baseEmbeds(
	inherited []resolution.TypeRef,
) ([]string, error) {
	var embeds []string
	for _, ext := range inherited {
		parent, ok := ext.Resolve(b.table)
		if !ok {
			continue
		}
		if varName, ok := b.sharedVars[parent.QualifiedName]; ok &&
			b.mode == modeFullyPopulated {
			embeds = append(embeds, naming.GetGoName(parent)+": "+varName)
			continue
		}
		parentGoType, err := b.goTypeName(parent)
		if err != nil {
			return nil, err
		}
		parentExprs, err := b.buildStructFieldExprs(parent)
		if err != nil {
			return nil, err
		}
		embeds = append(embeds,
			naming.GetGoName(parent)+": "+b.formatComposite(parentGoType, parentExprs))
	}
	return embeds, nil
}

func (b *testValueBuilder) primitiveExpr(typ resolution.Type) (string, error) {
	primName, goTypeCast, err := typemap.ResolveLeafPrimitive(
		typ,
		b.table,
		b.goTypeName,
	)
	if err != nil {
		return "", err
	}
	if b.mode == modeZeroValue {
		return b.zeroPrimitiveExpr(primName, goTypeCast)
	}
	idx := b.fieldIndex
	var base string
	switch primName {
	case "string":
		base = fmt.Sprintf(`"test_%d"`, idx)
	case "bool":
		if idx%2 == 0 {
			base = "false"
		} else {
			base = "true"
		}
	case "int8":
		base = strconv.Itoa((idx % 126) + 1)
	case "int16", "int32", "int64", "uint12", "uint16", "uint20", "uint32", "uint64":
		base = strconv.Itoa(idx + 1)
	case "uint8":
		base = strconv.Itoa((idx % 254) + 1)
	case "float32", "float64":
		base = fmt.Sprintf("%d.5", idx)
	case "uuid":
		b.needsUUID = true
		base = fmt.Sprintf(
			`uuid.MustParse("a1b2c3d4-e5f6-7890-abcd-ef12345678%02x")`,
			idx%256,
		)
	case "bytes":
		base = fmt.Sprintf("[]byte{%d, %d, %d}", idx%256, (idx+1)%256, (idx+2)%256)
	case "record":
		base = b.recordExpr(idx)
	case "any":
		// Wrap in any(...) so an optional field pointerizes to *any instead of
		// *map[string]any.
		base = fmt.Sprintf(`any(map[string]any{"key_%d": "value_%d"})`, idx, idx)
	default:
		return "", errors.Newf("unsupported primitive for test value: %s", primName)
	}
	if goTypeCast != "" {
		return goTypeCast + "(" + base + ")", nil
	}
	return base, nil
}

// recordExpr builds a msgpack.EncodedJSON literal, so the value satisfies fields and
// map elements typed as map[string]msgpack.EncodedJSON without an explicit cast.
func (b *testValueBuilder) recordExpr(idx int) string {
	const importPath = "github.com/synnaxlabs/x/encoding/msgpack"
	alias, registered := b.imports[importPath]
	if !registered {
		b.imports[importPath] = ""
	}
	qualifier := alias
	if qualifier == "" {
		qualifier = "msgpack"
	}
	return fmt.Sprintf(`%s.EncodedJSON{"key_%d": "value_%d"}`, qualifier, idx, idx)
}

func (b *testValueBuilder) zeroPrimitiveExpr(
	primName, goTypeCast string,
) (string, error) {
	var base string
	switch primName {
	case "string":
		base = `""`
	case "bool":
		base = "false"
	case "int8", "int16", "int32", "int64",
		"uint8", "uint12", "uint16", "uint20", "uint32", "uint64":
		base = "0"
	case "float32", "float64":
		base = "0"
	case "uuid":
		b.needsUUID = true
		base = "uuid.Nil()"
	case "bytes":
		return "nil", nil
	case "record":
		// A record is a map, and a nil map decodes as an allocated empty one, so the
		// round-trippable zero is the empty value rather than nil.
		const importPath = "github.com/synnaxlabs/x/encoding/msgpack"
		if _, registered := b.imports[importPath]; !registered {
			b.imports[importPath] = ""
		}
		qualifier := b.imports[importPath]
		if qualifier == "" {
			qualifier = "msgpack"
		}
		base = qualifier + ".EncodedJSON{}"
	case "any":
		return "nil", nil
	default:
		return "", errors.Newf(
			"unsupported primitive for zero test value: %s",
			primName,
		)
	}
	if goTypeCast != "" {
		return goTypeCast + "(" + base + ")", nil
	}
	return base, nil
}

func (b *testValueBuilder) enumExpr(
	typ resolution.Type, form resolution.EnumForm,
) (string, error) {
	goType, err := b.goTypeName(typ)
	if err != nil {
		return "", err
	}
	if b.mode == modeZeroValue || len(form.Values) == 0 {
		if form.IsIntEnum {
			return goType + "(0)", nil
		}
		return goType + `("")`, nil
	}
	v := form.Values[0]
	if form.IsIntEnum {
		return fmt.Sprintf("%s(%v)", goType, v.Value), nil
	}
	return fmt.Sprintf("%s(%q)", goType, v.Value), nil
}

// typeArgSuffix renders the type argument list of a generic struct literal, or the
// empty string when no argument resolves.
func (b *testValueBuilder) typeArgSuffix(args []resolution.TypeRef) (string, error) {
	var rendered []string
	for _, arg := range args {
		if arg.Name == "nil" {
			rendered = append(rendered, "struct{}")
			continue
		}
		if _, ok := arg.Resolve(b.table); !ok {
			continue
		}
		goType, err := typemap.GoTypeRefName(arg, b.table, b.goTypeName)
		if err != nil {
			return "", err
		}
		rendered = append(rendered, goType)
	}
	if len(rendered) == 0 {
		return "", nil
	}
	return "[" + strings.Join(rendered, ", ") + "]", nil
}

// arrayExpr builds a literal of an array. prefix is the array part of the type: [] for
// a slice, [N] for a fixed-size array. The array holds one element, or none in the zero
// and empty collection modes. A fixed-size array writes out each of its size elements
// when the Go zero value of one does not encode, or does not decode to itself.
func (b *testValueBuilder) arrayExpr(
	prefix string,
	elemRef resolution.TypeRef,
	fixed bool,
	size int64,
) (string, error) {
	elemType, ok := elemRef.Resolve(b.table)
	if !ok {
		return "nil", nil
	}
	goType, err := typemap.ResolveGoSliceElemType(elemRef, b.table, b.goTypeName)
	if err != nil {
		return "", err
	}
	count := int64(1)
	switch {
	case fixed && !refZeroReadsBack(elemRef, b.table, set.New[string]()):
		count = size
	case fixed && size == 0:
		count = 0
	case b.mode == modeZeroValue || b.mode == modeEmptyCollections ||
		b.cutsToInvalid(elemType, elemRef):
		// A nil collection decodes as an allocated empty one, so the round-trippable
		// zero of a collection field is the empty value, not nil.
		count = 0
	}
	elems := make([]string, 0, count)
	multiline := false
	for range count {
		elemExpr, err := b.valueExpr(elemType, elemRef)
		if err != nil {
			return "", err
		}
		multiline = multiline || strings.Contains(elemExpr, "\n")
		elems = append(elems, elemExpr)
	}
	if multiline {
		return b.formatComposite(prefix+goType, elems), nil
	}
	return fmt.Sprintf("%s%s{%s}", prefix, goType, strings.Join(elems, ", ")), nil
}

// zeroReadsBack reports whether the Go zero value of the struct typ, with the type
// arguments args, encodes and decodes to itself. seen guards against cycles.
func zeroReadsBack(
	typ resolution.Type,
	args []resolution.TypeRef,
	table *resolution.Table,
	seen set.Set[string],
) bool {
	key := typ.QualifiedName + fmt.Sprint(args)
	if seen.Contains(key) {
		return true
	}
	seen.Add(key)
	argMap := resolution.TypeArgMap(resolution.TypeParams(typ.Form), args)
	for _, f := range resolution.UnifiedFields(typ, table) {
		if f.Optional || f.Type.Name == "nil" ||
			domain.GetStringFromField(f, "go", "marshal") == "omit" {
			continue
		}
		ref := resolution.SubstituteTypeRef(f.Type, argMap)
		if !refZeroReadsBack(ref, table, seen) {
			return false
		}
	}
	return true
}

// refZeroReadsBack reports whether the Go zero value of ref encodes and decodes to
// itself. A union has no variant to encode, and a nil record encodes as {}, so it
// decodes as an empty one. Lists and maps carry a presence bit that keeps nil.
func refZeroReadsBack(
	ref resolution.TypeRef,
	table *resolution.Table,
	seen set.Set[string],
) bool {
	if size, fixed := resolution.ArraySize(ref, table); fixed {
		elem, ok := resolution.ArrayElement(ref, table)
		return !ok || size == 0 || refZeroReadsBack(elem, table, seen)
	}
	resolved, ok := ref.Resolve(table)
	if !ok {
		return true
	}
	actual, args := typemap.UnwrapTypeRef(resolved, ref, table)
	switch form := actual.Form.(type) {
	case resolution.UnionForm:
		return false
	case resolution.StructForm:
		return zeroReadsBack(actual, args, table, seen)
	case resolution.PrimitiveForm:
		return form.Name != "record"
	}
	return true
}

// holdsUnion reports whether a required field of the struct typ, with the type
// arguments args, holds a union, itself or through a struct or a fixed-size array. The
// zero value of such a struct does not encode. seen guards against cycles.
func holdsUnion(
	typ resolution.Type,
	args []resolution.TypeRef,
	table *resolution.Table,
	seen set.Set[string],
) bool {
	key := typ.QualifiedName
	if len(args) > 0 {
		key += fmt.Sprint(args)
	}
	if seen.Contains(key) {
		return false
	}
	seen.Add(key)
	argMap := resolution.TypeArgMap(resolution.TypeParams(typ.Form), args)
	for _, f := range resolution.UnifiedFields(typ, table) {
		if f.Optional || f.Type.Name == "nil" ||
			domain.GetStringFromField(f, "go", "marshal") == "omit" {
			continue
		}
		if refHoldsUnion(resolution.SubstituteTypeRef(f.Type, argMap), table, seen) {
			return true
		}
	}
	return false
}

// refHoldsUnion reports whether the zero value of ref holds a union: ref is a union, a
// struct for which holdsUnion is true, or a fixed-size array of either.
func refHoldsUnion(
	ref resolution.TypeRef,
	table *resolution.Table,
	seen set.Set[string],
) bool {
	if size, fixed := resolution.ArraySize(ref, table); fixed {
		elem, ok := resolution.ArrayElement(ref, table)
		return ok && size > 0 && refHoldsUnion(elem, table, seen)
	}
	resolved, ok := ref.Resolve(table)
	if !ok {
		return false
	}
	actual, args := typemap.UnwrapTypeRef(resolved, ref, table)
	switch actual.Form.(type) {
	case resolution.UnionForm:
		return true
	case resolution.StructForm:
		return holdsUnion(actual, args, table, seen)
	}
	return false
}

func (b *testValueBuilder) mapExpr(keyRef, valRef resolution.TypeRef) (string, error) {
	keyType, ok := keyRef.Resolve(b.table)
	if !ok {
		return "nil", nil
	}
	valType, ok := valRef.Resolve(b.table)
	if !ok {
		return "nil", nil
	}
	mapType, err := typemap.GoTypeRefName(
		resolution.TypeRef{Name: "Map", TypeArgs: []resolution.TypeRef{keyRef, valRef}},
		b.table,
		b.goTypeName,
	)
	if err != nil {
		return "", err
	}
	if b.mode == modeZeroValue || b.mode == modeEmptyCollections ||
		b.cutsToInvalid(valType, valRef) {
		return mapType + "{}", nil
	}
	keyExpr, err := b.valueExpr(keyType, keyRef)
	if err != nil {
		return "", err
	}
	valExpr, err := b.valueExpr(valType, valRef)
	if err != nil {
		return "", err
	}
	entry := keyExpr + ": " + valExpr
	if strings.Contains(valExpr, "\n") {
		return b.formatComposite(mapType, []string{entry}), nil
	}
	return fmt.Sprintf("%s{%s}", mapType, entry), nil
}

func (b *testValueBuilder) goTypeName(typ resolution.Type) (string, error) {
	if prim, ok := typ.Form.(resolution.PrimitiveForm); ok {
		// The template imports uuid itself.
		if prim.Name == "uuid" {
			b.needsUUID = true
			return goPrimitives.Map(prim.Name).TargetType, nil
		}
		return primitiveGoType(prim.Name, b.imports)
	}
	goName := naming.GetGoName(typ)
	goPath := output.GetPath(typ, "go")
	if goPath == "" || goPath == b.parentPath {
		return b.pkgPrefix + goName, nil
	}
	if p, ok := b.scope.path(typ); ok {
		goPath = p
	}
	importPath := resolveGoImportPath(goPath, b.repoRoot)
	alias, forced := b.aliases[importPath]
	// A versioned sub-package (…/versions/v0) aliases to its bare resource name, which
	// shadows that resource's root package or another already-imported package sharing
	// the name. Disambiguate with the version-suffixed alias, matching the migration
	// import convention (spatialv0).
	if !forced {
		alias = naming.DerivePackageAlias(goPath, b.packageName)
		if b.aliasCollides(importPath, alias) {
			alias = naming.DeriveVersionedAlias(goPath, b.packageName)
		}
	}
	actualPkg := naming.AssumedImportName(importPath)
	if alias == actualPkg {
		if _, ok := b.imports[importPath]; !ok {
			b.imports[importPath] = ""
		}
	} else {
		b.imports[importPath] = alias
	}
	qualifier := alias
	if existing, ok := b.imports[importPath]; ok && existing != "" {
		qualifier = existing
	}
	return qualifier + "." + goName, nil
}

// aliasCollides reports whether alias would shadow the package under test or an
// already-registered import other than importPath. An import stored with an empty alias
// qualifies under its bare package name.
func (b *testValueBuilder) aliasCollides(importPath, alias string) bool {
	if alias == b.packageName {
		return true
	}
	for path, existing := range b.imports {
		if path == importPath {
			continue
		}
		if existing == "" {
			existing = naming.AssumedImportName(path)
		}
		if existing == alias {
			return true
		}
	}
	return false
}

const testCodecTemplate = `// Code generated by oracle. DO NOT EDIT.

package {{.Package}}_test

import (
	"testing"
{{- if .NeedsUUID}}
	"uuid"
{{- end}}

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/encoding/orc"
	"github.com/synnaxlabs/x/testutil"
{{- if .NeedsTypes}}
	{{if .TypesAlias}}{{.TypesAlias}} {{end}}"github.com/synnaxlabs/x/types"
{{- end}}
	"{{.PkgImport}}"
{{- range sortedImports .ExtraImports}}
	{{if .Alias}}{{.Alias}} {{end}}"{{.Path}}"
{{- end}}
)
{{- if .SharedFixtures}}

var (
{{- range .SharedFixtures}}
	{{.VarName}} = {{.ValueExpr}}
{{- end}}
)
{{- end}}

var _ = Describe("Codec", func() {
{{- range .Tests}}
	Describe("{{.GoName}}", func() {
		DescribeTable("should round-trip encode and decode",
			func(original {{$.Package}}.{{.GoName}}) {
				w := orc.NewWriter(0)
				Expect(original.EncodeOrc(w)).To(Succeed())
				var decoded {{$.Package}}.{{.GoName}}
				r := orc.NewReader(nil)
				r.ResetBytes(w.Bytes())
				Expect(decoded.DecodeOrc(r)).To(Succeed())
				Expect(decoded).To(Equal(original))
			},
			{{- range .Cases}}
			Entry("{{.Name}}", {{.ValueExpr}}),
			{{- end}}
		)
		{{- if .StoredName}}
		It("should keep the stored name", func() {
			Expect({{or $.TypesAlias "types"}}.Name[{{$.Package}}.{{.GoName}}]()).To(Equal("{{.StoredName}}"))
			Expect({{or $.TypesAlias "types"}}.Name[*{{$.Package}}.{{.GoName}}]()).To(Equal("{{.StoredName}}"))
		})
		{{- end}}
	})
{{- end}}
{{- range .GenericTests}}
	Describe("{{.GoName}}", func() {
		DescribeTable("should round-trip encode and decode",
			func(original {{$.Package}}.{{.GoName}}[{{range $i, $tp := .TypeParams}}{{if $i}}, {{end}}{{concreteGoType $tp.Constraint}}{{end}}]) {
				w := orc.NewWriter(0)
				Expect(original.EncodeOrc(w)).To(Succeed())
				var decoded {{$.Package}}.{{.GoName}}[{{range $i, $tp := .TypeParams}}{{if $i}}, {{end}}{{concreteGoType $tp.Constraint}}{{end}}]
				r := orc.NewReader(nil)
				r.ResetBytes(w.Bytes())
				Expect(decoded.DecodeOrc(r)).To(Succeed())
				Expect(decoded).To(Equal(original))
			},
			{{- range .Cases}}
			Entry("{{.Name}}", {{.ValueExpr}}),
			{{- end}}
		)
		{{- if .StoredName}}
		It("should keep the stored name", func() {
			Expect({{or $.TypesAlias "types"}}.Name[{{$.Package}}.{{.GoName}}[{{range $i, $tp := .TypeParams}}{{if $i}}, {{end}}{{concreteGoType $tp.Constraint}}{{end}}]]()).To(Equal("{{.StoredName}}"))
			Expect({{or $.TypesAlias "types"}}.Name[*{{$.Package}}.{{.GoName}}[{{range $i, $tp := .TypeParams}}{{if $i}}, {{end}}{{concreteGoType $tp.Constraint}}{{end}}]]()).To(Equal("{{.StoredName}}"))
		})
		{{- end}}
	})
{{- end}}
})
{{range .GenericTests}}
func BenchmarkEncodeDecode{{.GoName}}(b *testing.B) {
	seed := {{(index .Cases 0).ValueExpr}}
	w := orc.NewWriter(0)
	r := orc.NewReader(nil)
	for b.Loop() {
		w.Reset()
		if err := seed.EncodeOrc(w); err != nil {
			b.Fatal(err)
		}
		var decoded {{$.Package}}.{{.GoName}}[{{range $i, $tp := .TypeParams}}{{if $i}}, {{end}}{{concreteGoType $tp.Constraint}}{{end}}]
		r.ResetBytes(w.Bytes())
		if err := decoded.DecodeOrc(r); err != nil {
			b.Fatal(err)
		}
	}
}
{{end}}{{range .GenericTests}}
func FuzzDecode{{.GoName}}(f *testing.F) {
	{{- $goName := .GoName}}
	{{- $typeParams := .TypeParams}}
	{{- $recv := .Receiver}}
	{{- range .Cases}}
	{
		seed := {{.ValueExpr}}
		w := orc.NewWriter(0)
		if err := seed.EncodeOrc(w); err != nil {
			f.Fatal(err)
		}
		f.Add(w.Bytes())
	}
	{{- end}}
	f.Fuzz(func(t *testing.T, data []byte) {
		var decoded {{$.Package}}.{{.GoName}}[{{range $i, $tp := .TypeParams}}{{if $i}}, {{end}}{{concreteGoType $tp.Constraint}}{{end}}]
		r := orc.NewReader(nil)
		r.ResetBytes(data)
		if err := decoded.DecodeOrc(r); err != nil {
			return
		}
		w1 := orc.NewWriter(len(data))
		if err := decoded.EncodeOrc(w1); err != nil {
			t.Fatalf("encode after successful decode failed: %v", err)
		}
		var redecoded {{$.Package}}.{{.GoName}}[{{range $i, $tp := .TypeParams}}{{if $i}}, {{end}}{{concreteGoType $tp.Constraint}}{{end}}]
		r.ResetBytes(w1.Bytes())
		if err := redecoded.DecodeOrc(r); err != nil {
			t.Fatalf("re-decode failed: %v", err)
		}
		if !testutil.DeepEqual(decoded, redecoded) {
			t.Fatal("round-trip mismatch: decoded value changed after an encode/decode cycle")
		}
	})
}
{{end}}{{range .Tests}}
func BenchmarkEncodeDecode{{.GoName}}(b *testing.B) {
	seed := {{(index .Cases 0).ValueExpr}}
	w := orc.NewWriter(0)
	r := orc.NewReader(nil)
	for b.Loop() {
		w.Reset()
		if err := seed.EncodeOrc(w); err != nil {
			b.Fatal(err)
		}
		var decoded {{$.Package}}.{{.GoName}}
		r.ResetBytes(w.Bytes())
		if err := decoded.DecodeOrc(r); err != nil {
			b.Fatal(err)
		}
	}
}
{{end}}{{range .Tests}}
func FuzzDecode{{.GoName}}(f *testing.F) {
	{{- $goName := .GoName}}
	{{- range .Cases}}
	{
		seed := {{.ValueExpr}}
		w := orc.NewWriter(0)
		if err := seed.EncodeOrc(w); err != nil {
			f.Fatal(err)
		}
		f.Add(w.Bytes())
	}
	{{- end}}
	f.Fuzz(func(t *testing.T, data []byte) {
		var decoded {{$.Package}}.{{.GoName}}
		r := orc.NewReader(nil)
		r.ResetBytes(data)
		if err := decoded.DecodeOrc(r); err != nil {
			return
		}
		w1 := orc.NewWriter(len(data))
		if err := decoded.EncodeOrc(w1); err != nil {
			t.Fatalf("encode after successful decode failed: %v", err)
		}
		var redecoded {{$.Package}}.{{.GoName}}
		r.ResetBytes(w1.Bytes())
		if err := redecoded.DecodeOrc(r); err != nil {
			t.Fatalf("re-decode failed: %v", err)
		}
		if !testutil.DeepEqual(decoded, redecoded) {
			t.Fatal("round-trip mismatch: decoded value changed after an encode/decode cycle")
		}
	})
}
{{end}}`

// usesTypeParam reports whether ref names one of its declaration's type parameters.
func usesTypeParam(ref resolution.TypeRef) bool {
	return ref.IsTypeParam() || slices.ContainsFunc(ref.TypeArgs, usesTypeParam)
}
