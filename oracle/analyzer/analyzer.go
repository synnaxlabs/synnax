// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package analyzer resolves Oracle schema files and their imports into a resolution
// table. It reports diagnostics for invalid types, domains, and version files.
package analyzer

import (
	"fmt"
	"maps"
	"math"
	"math/big"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/samber/lo"
	"github.com/synnaxlabs/oracle/internal/casing"
	"github.com/synnaxlabs/oracle/parser"
	"github.com/synnaxlabs/oracle/paths"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/set"
)

type analysisCtx struct {
	rules       ApplyRules
	fileDomains map[string]resolution.Domain
	diag        *diagnostics.Files
	table       *resolution.Table
	loader      FileLoader
	ast         parser.ISchemaContext
	filePath    string
	namespace   string
	// copied holds the earlier-version declarations the file copies. Their references
	// count as the file's own when checking for unused imports.
	copied []parsedRule
	// removals holds the fields patches removed from copied declarations, for
	// omitRemovedFields.
	removals []removal
}

// owns reports whether the file under analysis declares typ. Two schemas can share a
// namespace, so the namespace alone does not tell.
func (c *analysisCtx) owns(typ resolution.Type) bool {
	return typ.Namespace == c.namespace && typ.FilePath == c.filePath
}

// ownTypes returns the types that the file under analysis declares.
func (c *analysisCtx) ownTypes() []resolution.Type {
	return lo.Filter(c.table.Types, func(t resolution.Type, _ int) bool {
		return c.owns(t)
	})
}

// parsedRule is a parsed rule together with the parser that holds its tokens.
type parsedRule interface {
	antlr.ParserRuleContext
	GetParser() antlr.Parser
}

// report records a diagnostic against the file currently being analyzed.
func (c *analysisCtx) report(d diagnostics.Diagnostic) { c.diag.Report(c.filePath, d) }

// ApplyRules gives the types that filePath declares the validation rules stated outside
// the file, such as in its version files.
type ApplyRules func(
	table *resolution.Table, filePath string, diag *diagnostics.Files,
) error

// Analyze resolves files and their imports into one table. rules, when not nil, runs on
// each file after its types resolve, so every rule check sees the rules it applies.
func Analyze(
	files []string,
	loader FileLoader,
	rules ApplyRules,
) (*resolution.Table, *diagnostics.Files) {
	diag := diagnostics.NewFiles()
	table := resolution.NewTable()

	for _, file := range files {
		importPath := strings.TrimSuffix(file, ".oracle")
		if table.IsImported(importPath) {
			continue
		}
		table.MarkImported(importPath)

		source, filePath, err := loader.Load(file)
		if err != nil {
			diag.Report(file, diagnostics.Errorf(nil, "failed to load file: %v", err))
			continue
		}
		ast, parseDiag := parser.Parse(source)
		if parseDiag != nil && !parseDiag.Ok() {
			diag.MergeFile(filePath, *parseDiag)
			continue
		}
		c := &analysisCtx{
			rules:       rules,
			diag:        diag,
			table:       table,
			loader:      loader,
			ast:         ast,
			filePath:    filePath,
			namespace:   paths.DeriveNamespace(filePath),
			fileDomains: make(map[string]resolution.Domain),
		}
		analyze(c)
	}
	if !diag.Ok() {
		return nil, diag
	}
	detectRecursiveTypes(table)
	validateDomainOmits(table, diag)
	validateSensitive(table, diag)
	validateLengthRules(table, diag)
	validateCollectionRules(table, diag)
	validateFiniteRules(table, diag)
	validateNonNilRules(table, diag)
	validateByteRules(table, diag)
	validateUniqueRules(table, diag)
	validateIncreasingRules(table, diag)
	validateSamplesPerReadRules(table, diag)
	validateAtMostRules(table, diag)
	validateMultipleOfRules(table, diag)
	validateUnitRules(table, diag)
	validatePatternRules(table, diag)
	validateComparisonRules(table, diag)
	validateRuleRanges(table, diag)
	validateRestatedRules(table, diag)
	return table, diag
}

// AnalyzeSeeded analyzes source into an existing table under an explicit namespace.
// Callers pre-register the namespaces the source resolves against (sibling schema
// versions, pinned dependency surfaces) and mark their import paths on the table so the
// import walk does not re-load them.
func AnalyzeSeeded(
	source, filePath, namespace string,
	loader FileLoader,
	table *resolution.Table,
) *diagnostics.Files {
	diag := diagnostics.NewFiles()
	ast, parseDiag := parser.Parse(source)
	if parseDiag != nil && !parseDiag.Ok() {
		diag.MergeFile(filePath, *parseDiag)
		return diag
	}
	c := &analysisCtx{
		diag:        diag,
		table:       table,
		loader:      loader,
		ast:         ast,
		filePath:    filePath,
		namespace:   namespace,
		fileDomains: make(map[string]resolution.Domain),
	}
	analyze(c)
	if !diag.Ok() {
		return diag
	}
	detectRecursiveTypes(table)
	validateDomainOmits(table, diag)
	validateSensitive(table, diag)
	validateLengthRules(table, diag)
	validateCollectionRules(table, diag)
	validateFiniteRules(table, diag)
	validateNonNilRules(table, diag)
	validateByteRules(table, diag)
	validateUniqueRules(table, diag)
	validateIncreasingRules(table, diag)
	validateSamplesPerReadRules(table, diag)
	validateAtMostRules(table, diag)
	validateMultipleOfRules(table, diag)
	validateUnitRules(table, diag)
	validatePatternRules(table, diag)
	validateComparisonRules(table, diag)
	validateRuleRanges(table, diag)
	validateRestatedRules(table, diag)
	return diag
}

// defaultTokens returns the default-channel tokens of each rule, in order.
func defaultTokens(rules ...parsedRule) [][]antlr.Token {
	out := make([][]antlr.Token, 0, len(rules))
	for _, rule := range rules {
		stream, ok := rule.GetParser().GetTokenStream().(*antlr.CommonTokenStream)
		if !ok {
			continue
		}
		// An empty file has no stop token.
		start, stop := rule.GetStart(), rule.GetStop()
		if start == nil || stop == nil {
			continue
		}
		var toks []antlr.Token
		for i := start.GetTokenIndex(); i <= stop.GetTokenIndex(); i++ {
			if tok := stream.Get(i); tok.GetChannel() == antlr.TokenDefaultChannel {
				toks = append(toks, tok)
			}
		}
		out = append(out, toks)
	}
	return out
}

// UsedNamespaces returns the namespaces that a parsed file references, which are the
// namespaces it must import.
func UsedNamespaces(ast parser.ISchemaContext) set.Set[string] {
	return usedNamespaces(ast, defaultTokens(ast))
}

// QualifiedNames returns each qualified name ("qualifier.member") that src references,
// where src is any run of Oracle source, such as a declaration or one line of one.
func QualifiedNames(src string) set.Set[string] {
	lexer := parser.NewOracleLexer(antlr.NewInputStream(src))
	lexer.RemoveErrorListeners()
	var toks []antlr.Token
	for {
		t := lexer.NextToken()
		if t.GetTokenType() == antlr.TokenEOF {
			return usedQualifiedNames([][]antlr.Token{toks})
		}
		if t.GetChannel() == antlr.TokenDefaultChannel {
			toks = append(toks, t)
		}
	}
}

// usedNamespaces returns the qualifiers that runs reference, plus the filter namespace
// when ast declares a filter, whose bare lines read the filter schema's types.
func usedNamespaces(ast parser.ISchemaContext, runs [][]antlr.Token) set.Set[string] {
	used := usedQualifiers(runs)
	if declaresFilter(ast) {
		used.Add(resolution.FilterNamespace)
	}
	return used
}

// usedQualifiers collects the package qualifiers the token runs reference: every
// identifier immediately followed by a dot, in any position (type references, extends
// clauses, domain expressions).
func usedQualifiers(runs [][]antlr.Token) set.Set[string] {
	used := make(set.Set[string])
	for _, toks := range runs {
		for i := 0; i+1 < len(toks); i++ {
			if toks[i].GetTokenType() == parser.OracleLexerIDENT &&
				toks[i+1].GetTokenType() == parser.OracleLexerDOT {
				used.Add(toks[i].GetText())
			}
		}
	}
	return used
}

// usedQualifiedNames collects every qualified reference in the token runs as a
// "qualifier.member" string: an identifier, a dot, and an identifier, in any position.
func usedQualifiedNames(runs [][]antlr.Token) set.Set[string] {
	used := make(set.Set[string])
	for _, toks := range runs {
		for i := 0; i+2 < len(toks); i++ {
			if toks[i].GetTokenType() == parser.OracleLexerIDENT &&
				toks[i+1].GetTokenType() == parser.OracleLexerDOT &&
				toks[i+2].GetTokenType() == parser.OracleLexerIDENT {
				used.Add(toks[i].GetText() + "." + toks[i+2].GetText())
			}
		}
	}
	return used
}

// importUse records one import statement for the post-analysis usage check.
type importUse struct {
	stmt   parser.IImportStmtContext
	path   string
	failed bool
}

// reportUnusedImports flags imports whose content the file never references. The check
// is namespace-keyed, except when several imports bind the same namespace: there each
// import must itself declare a referenced name, which catches a stale import hiding
// behind a used sibling. Runs after imports load, so provenance comes from the table's
// declared file paths.
func reportUnusedImports(c *analysisCtx, imports []importUse) {
	runs := defaultTokens(append([]parsedRule{c.ast}, c.copied...)...)
	qualifiers := usedNamespaces(c.ast, runs)
	names := usedQualifiedNames(runs)
	byNS := make(map[string][]importUse)
	for _, iu := range imports {
		ns := paths.DeriveNamespace(iu.path)
		byNS[ns] = append(byNS[ns], iu)
	}
	for ns, group := range byNS {
		if !qualifiers.Contains(ns) {
			for _, iu := range group {
				c.report(diagnostics.Errorf(iu.stmt, "unused import %q", iu.path))
			}
			continue
		}
		if len(group) == 1 {
			continue
		}
		matched, anyMatch := matchGroupImports(c, ns, group, names)
		// No referenced name traces to any import in the group: provenance is
		// unavailable (e.g. seeded tables), so stay silent rather than guess.
		if !anyMatch {
			continue
		}
		for i, iu := range group {
			if !matched[i] && !iu.failed {
				c.report(diagnostics.Errorf(iu.stmt, "unused import %q", iu.path))
			}
		}
	}
}

// matchGroupImports reports which imports in a group that binds namespace ns declare a
// referenced name, and whether any of them does.
func matchGroupImports(
	c *analysisCtx, ns string, group []importUse, names set.Set[string],
) ([]bool, bool) {
	matched := make([]bool, len(group))
	var anyMatch bool
	for name := range names {
		if !strings.HasPrefix(name, ns+".") {
			continue
		}
		t, ok := c.table.Get(name)
		if !ok {
			continue
		}
		for i, iu := range group {
			if importDeclares(iu.path, t) {
				matched[i] = true
				anyMatch = true
			}
		}
	}
	return matched, anyMatch
}

// importDeclares reports whether an import of path brings t in: the file declares t, or
// it is a version file and an earlier version of its chain declares t.
func importDeclares(path string, t resolution.Type) bool {
	path = paths.EnsureOracleExtension(path)
	if t.FilePath == path {
		return true
	}
	_, pin, isVersion := paths.VersionFile(path)
	_, definer, defined := paths.VersionFile(t.FilePath)
	return isVersion && defined && definer < pin &&
		filepath.Dir(t.FilePath) == filepath.Dir(path)
}

func analyze(c *analysisCtx) {
	if c.ast == nil {
		return
	}
	collectDefinitions(c)
	reportUnusedImports(c, analyzeImports(c))
	if !resolveOwnTypes(c) {
		return
	}
	if c.rules != nil {
		if err := c.rules(c.table, c.filePath, c.diag); err != nil {
			c.report(diagnostics.Errorf(nil, "%v", err))
		}
	}
	finalizeOwnTypes(c)
}

func collectDefinitions(c *analysisCtx) {
	for _, fd := range c.ast.AllFileDomain() {
		de := collectFileDomain(c, fd)
		if existing, ok := c.fileDomains[de.Name]; ok {
			c.fileDomains[de.Name] = de.Merge(existing)
		} else {
			c.fileDomains[de.Name] = de
		}
	}

	for _, def := range c.ast.AllDefinition() {
		if s := def.StructDef(); s != nil {
			collectStruct(c, s)
		}
		if e := def.EnumDef(); e != nil {
			collectEnum(c, e)
		}
		if td := def.TypeDefDef(); td != nil {
			collectTypeDef(c, td)
		}
		if u := def.UnionDef(); u != nil {
			collectUnion(c, u)
		}
		if f := def.FilterDef(); f != nil {
			collectFilter(c, f)
		}
		if k := def.ConstDef(); k != nil {
			collectConstant(c, k)
		}
	}
}

// analyzeImports loads and analyzes each file the AST imports that the table has not
// imported yet, and returns every import statement for the usage check.
func analyzeImports(c *analysisCtx) []importUse {
	stmts := c.ast.AllImportStmt()
	imports := make([]importUse, 0, len(stmts))
	for _, imp := range stmts {
		imports = append(imports, analyzeImport(c, imp))
	}
	return imports
}

func analyzeImport(c *analysisCtx, imp parser.IImportStmtContext) importUse {
	path := strings.Trim(imp.STRING_LIT().GetText(), `"`)
	iu := importUse{stmt: imp, path: path}
	if c.table.IsImported(path) {
		return iu
	}
	c.table.MarkImported(path)
	source, filePath, err := c.loader.Load(path)
	if err != nil {
		c.report(diagnostics.Errorf(imp, "failed to import %s: %v", path, err))
		iu.failed = true
		return iu
	}
	ast, parseDiag := parser.Parse(source)
	if parseDiag != nil && !parseDiag.Ok() {
		c.diag.MergeFile(filePath, *parseDiag)
		iu.failed = true
		return iu
	}
	analyze(&analysisCtx{
		rules:       c.rules,
		diag:        c.diag,
		table:       c.table,
		loader:      c.loader,
		ast:         ast,
		filePath:    filePath,
		namespace:   paths.DeriveNamespace(filePath),
		fileDomains: make(map[string]resolution.Domain),
	})
	return iu
}

// resolveOwnTypes resolves and validates the file's own types and writes them to the
// table. It returns false when the inheritance graph has a cycle.
func resolveOwnTypes(c *analysisCtx) bool {
	types := c.ownTypes()
	for i := range types {
		typ := &types[i]
		resolveTypeRefs(c, typ)
	}
	validateDeadOutputs(c, types)
	validateNoVersionTag(c, types)
	validateImex(c, types)
	validateMigrate(c, types)
	validateKeyTypes(c, types)
	validateFieldOmits(c, types)
	validateImportPlacement(c)
	validateNoVersionFileActions(c)
	for _, typ := range types {
		replaceType(c.table, typ)
	}
	return !reportCircularInheritance(c)
}

func finalizeOwnTypes(c *analysisCtx) {
	expandPatternRefs(c)
	omitRemovedFields(c)
	expandFilters(c)

	finalizeEnumExtensions(c)
	finalizeUnionExtensions(c)

	for _, typ := range c.ownTypes() {
		validateExtends(c, typ)
		validateActionExtends(c, typ)
		validateActionAliases(c, typ)
		validateTypeParams(c, typ)
		validateUnion(c, typ)
		validateEnumValues(c, typ)
		validateRemovedMembers(c, typ)
		validateUnknownDrop(c, typ)
		validateUnknownDropFields(c, typ)
		validateImexRemovedReach(c, typ)
		validateFieldOverrides(c, typ)
	}

	desugarPartialOverrides(c)
	finalizeActions(c)
	checkOptionalDefaultInvariant(c)
	checkDefaultInvariant(c)
	checkIdentDefaultResolves(c)
	checkUnitDefaults(c)
	checkBytesDefaults(c)
	checkUnionDefaultConstructible(c)
	checkLiteralDefaults(c)
	finalizeConstants(c)
	checkDefaultGroups(c)
	synthesizeCreateTypes(c)
	synthesizeRetrieveTypes(c)
}

// desugarPartialOverrides rewrites each struct's typeless override fields into complete
// fields, resolving the inherited type, optionality, (when omitted) default, and
// domains from the parent. The field's own domains win on a name conflict, matching
// MergeOverrideField. After this pass a typeless override (key?) is indistinguishable
// from a full restatement (key Key?), so the code generators make the same
// embed-vs-flatten decision and emit identical output. Domain removal (-@domain) is
// intentionally left for the generators to handle, since it has no full-restatement
// equivalent and cannot be expressed through embedding.
func desugarPartialOverrides(c *analysisCtx) {
	for i := range c.table.Types {
		typ := c.table.Types[i]
		if !c.owns(typ) {
			continue
		}
		form, ok := typ.Form.(resolution.StructForm)
		if !ok || len(form.Extends) == 0 {
			continue
		}
		parents := resolution.InheritedFields(form.Extends, c.table)
		fields, changed := desugarFields(form.Fields, parents)
		if !changed {
			continue
		}
		form.Fields = fields
		typ.Form = form
		c.table.Types[i] = typ
	}
}

// desugarFields returns a copy of fields with each typeless override completed from its
// parent field, and whether any field changed.
func desugarFields(
	fields []resolution.Field, parents map[string]resolution.Field,
) ([]resolution.Field, bool) {
	out := make([]resolution.Field, len(fields))
	copy(out, fields)
	var changed bool
	for j := range out {
		f := &out[j]
		if f.HasType() {
			continue
		}
		pf, ok := parents[f.Name]
		if !ok {
			continue
		}
		f.Type = pf.Type
		if !f.Optional {
			f.Optional = pf.Optional
		}
		if f.Default == nil {
			f.Default = pf.Default
		}
		if len(pf.Domains) > 0 {
			f.Domains = overrideDomains(pf.Domains, f.Domains)
		}
		changed = true
	}
	return out, changed
}

// overrideDomains returns the parent domains merged with the override's own, which win
// on a name conflict.
func overrideDomains(
	parent, own map[string]resolution.Domain,
) map[string]resolution.Domain {
	domains := make(map[string]resolution.Domain, len(parent)+len(own))
	maps.Copy(domains, parent)
	for k, v := range own {
		if existing, ok := domains[k]; ok {
			domains[k] = v.Merge(existing)
		} else {
			domains[k] = v
		}
	}
	return domains
}

// validateFieldOverrides reports partial-override syntax that cannot resolve: a field
// that omits its type, or removes a domain with `-@domain`, must name a field inherited
// from a parent struct to inherit from. Outside an extends chain, or naming no parent
// field, there is nothing to inherit.
func validateFieldOverrides(c *analysisCtx, typ resolution.Type) {
	form, ok := typ.Form.(resolution.StructForm)
	if !ok {
		return
	}
	parentFields := make(set.Set[string])
	for _, extendsRef := range form.Extends {
		parent, _, ok := resolution.Dealias(extendsRef, c.table)
		if !ok {
			continue
		}
		for _, f := range resolution.UnifiedFields(parent, c.table) {
			parentFields.Add(f.Name)
		}
	}
	for _, f := range form.Fields {
		if parentFields.Contains(f.Name) {
			continue
		}
		if !f.HasType() {
			d := diagnostics.Errorf(nil,
				"field %q in struct %s declares no type and overrides no parent field",
				f.Name, typ.Name)
			c.report(d)
		}
		if len(f.OmittedDomains) > 0 {
			d := diagnostics.Errorf(
				nil,
				"field %q in struct %s removes a domain with -@ but overrides no parent field",
				f.Name,
				typ.Name,
			)
			c.report(d)
		}
	}
}

// finalizeEnumExtensions resolves the members of each enum that extends or narrows
// other enums, reporting malformed parents, supersets, and members. It mutates the
// table in place so downstream plugins read a fully populated member list just like a
// plain enum's.
func finalizeEnumExtensions(c *analysisCtx) {
	for _, typ := range c.ownTypes() {
		form, ok := typ.Form.(resolution.EnumForm)
		if !ok || (len(form.Extends) == 0 && !form.Narrows()) {
			continue
		}
		merged, isInt, ok := effectiveEnumValues(c, typ, set.New[string]())
		if !ok {
			continue
		}
		form.Declared = append([]resolution.EnumValue{}, form.Values...)
		form.Values = merged
		form.IsIntEnum = isInt
		typ.Form = form
		for i, t := range c.table.Types {
			if t.QualifiedName == typ.QualifiedName {
				c.table.Types[i] = typ
				break
			}
		}
	}
}

// narrowedEnumValues returns the members of form's superset that form's body names, in
// body order, or for an exclusion the members it does not name, in superset order. A
// kept member's own domains replace the superset member's domains of the same name. The
// final bool is false when the superset is malformed, a member is unknown or repeated,
// or no member is left.
func narrowedEnumValues(
	c *analysisCtx,
	typ resolution.Type,
	form resolution.EnumForm,
	visited set.Set[string],
) ([]resolution.EnumValue, bool, bool) {
	superset, _, ok := resolution.Dealias(form.Superset, c.table)
	if !ok {
		addTypeDiagf(c, typ, "enum %s narrows unknown enum %q",
			typ.QualifiedName, form.Superset.Name)
		return nil, false, false
	}
	if _, ok := superset.Form.(resolution.EnumForm); !ok {
		addTypeDiagf(c, typ, "enum %s narrows %s, which is not an enum",
			typ.QualifiedName, superset.QualifiedName)
		return nil, false, false
	}
	members, isInt, ok := effectiveEnumValues(c, superset, visited)
	if !ok {
		return nil, false, false
	}
	// A resolved form holds the kept members in Values and its body in Declared.
	body := form.Values
	if form.Declared != nil {
		body = form.Declared
	}
	named := make(map[string]resolution.EnumValue, len(body))
	for _, v := range body {
		if _, dup := named[v.Name]; dup {
			addTypeDiagf(c, typ, "enum %s names member %s twice",
				typ.QualifiedName, v.Name)
			return nil, false, false
		}
		if !lo.ContainsBy(members, func(m resolution.EnumValue) bool {
			return m.Name == v.Name
		}) {
			addTypeDiagf(c, typ, "enum %s names %s, which is not a member of %s",
				typ.QualifiedName, v.Name, superset.QualifiedName)
			return nil, false, false
		}
		named[v.Name] = v
	}
	picked := pickEnumMembers(form.Exclusion, body, members, named)
	if len(picked) == 0 {
		addTypeDiagf(c, typ, "enum %s narrows %s to no members",
			typ.QualifiedName, superset.QualifiedName)
		return nil, false, false
	}
	return picked, isInt, true
}

// pickEnumMembers returns the members of a superset that a narrowing enum keeps, given
// the body that names them, or the members to leave out when exclusion is true.
func pickEnumMembers(
	exclusion bool,
	body, members []resolution.EnumValue,
	named map[string]resolution.EnumValue,
) []resolution.EnumValue {
	if exclusion {
		return lo.Reject(members, func(m resolution.EnumValue, _ int) bool {
			_, omitted := named[m.Name]
			return omitted
		})
	}
	return lo.Map(body, func(v resolution.EnumValue, _ int) resolution.EnumValue {
		member, _ := lo.Find(members, func(m resolution.EnumValue) bool {
			return m.Name == v.Name
		})
		member.Domains = maps.Clone(member.Domains)
		maps.Copy(member.Domains, v.Domains)
		return member
	})
}

// addTypeDiagf records an error diagnostic attributed to the file that declares typ.
func addTypeDiagf(c *analysisCtx, typ resolution.Type, format string, args ...any) {
	d := diagnostics.Errorf(nil, format, args...)
	c.diag.Report(typ.FilePath, d)
}

// effectiveEnumValues returns an enum's fully-resolved members. For an extending enum,
// they are the union of the members of every enum it extends (recursively), followed by
// its own declared members. For a narrowing enum, see narrowedEnumValues. visited
// guards against cycles. The returned bool is the int/string kind; the final bool is
// false when the enum or a parent is malformed (a diagnostic is added in that case).
func effectiveEnumValues(
	c *analysisCtx, typ resolution.Type, visited set.Set[string],
) ([]resolution.EnumValue, bool, bool) {
	form, ok := typ.Form.(resolution.EnumForm)
	if !ok {
		return nil, false, false
	}
	if visited.Contains(typ.QualifiedName) {
		addTypeDiagf(c, typ, "enum %s derives from itself", typ.QualifiedName)
		return nil, false, false
	}
	visited.Add(typ.QualifiedName)
	if form.Narrows() {
		return narrowedEnumValues(c, typ, form, visited)
	}

	var (
		members = enumMembers{
			c:      c,
			typ:    typ,
			byName: make(map[string]resolution.EnumValue),
		}
		isInt   = form.IsIntEnum
		kindSet bool
	)
	for i := range form.Extends {
		parent, ok := enumParent(c, typ, form.Extends[i])
		if !ok {
			return nil, false, false
		}
		// Each branch gets its own copy so visited tracks the ancestor path, not every
		// node seen. A shared set would falsely flag a diamond (two parents extending a
		// common ancestor) as a cyclic chain.
		pVals, pInt, ok := effectiveEnumValues(c, parent, visited.Copy())
		if !ok {
			return nil, false, false
		}
		if kindSet && pInt != isInt {
			addTypeDiagf(c, typ,
				"enum %s extends enums of mixed integer and string kinds",
				typ.QualifiedName)
			return nil, false, false
		}
		isInt, kindSet = pInt, true
		for _, v := range pVals {
			if !members.add(parent.QualifiedName, v) {
				return nil, false, false
			}
		}
	}
	if kindSet && len(form.Values) > 0 && form.IsIntEnum != isInt {
		addTypeDiagf(c, typ,
			"enum %s adds members of a different kind than the enums it extends",
			typ.QualifiedName)
		return nil, false, false
	}
	for _, v := range form.Values {
		if !members.add(typ.QualifiedName, v) {
			return nil, false, false
		}
	}
	return members.merged, isInt, true
}

// enumMembers accumulates the members of the enum typ in order, once each.
type enumMembers struct {
	c      *analysisCtx
	typ    resolution.Type
	byName map[string]resolution.EnumValue
	merged []resolution.EnumValue
}

// add adds v, which typ inherits from parentName. It returns false and adds a
// diagnostic when a member of the same name has a different value.
func (m *enumMembers) add(parentName string, v resolution.EnumValue) bool {
	if existing, dup := m.byName[v.Name]; dup {
		if existing.Value != v.Value {
			addTypeDiagf(
				m.c,
				m.typ,
				"enum %s inherits member %q with conflicting values from %s",
				m.typ.QualifiedName,
				v.Name,
				parentName,
			)
			return false
		}
		return true
	}
	m.byName[v.Name] = v
	m.merged = append(m.merged, v)
	return true
}

// enumParent resolves an enum's extends target. It returns false and adds a diagnostic
// when the target is unknown or not an enum.
func enumParent(
	c *analysisCtx, typ resolution.Type, ref resolution.TypeRef,
) (resolution.Type, bool) {
	parent, _, ok := resolution.Dealias(ref, c.table)
	if !ok {
		addTypeDiagf(
			c,
			typ,
			"enum %s extends unknown enum %q",
			typ.QualifiedName,
			ref.Name,
		)
		return resolution.Type{}, false
	}
	if _, ok := parent.Form.(resolution.EnumForm); !ok {
		addTypeDiagf(
			c,
			typ,
			"enum %s extends %s, which is not an enum",
			typ.QualifiedName,
			parent.QualifiedName,
		)
		return resolution.Type{}, false
	}
	return parent, true
}

// finalizeUnionExtensions resolves each union whose extends targets are other unions
// into a flat variant list: the variants of every extended union (recursively),
// followed by the union's own declared variants. Extends targets that are structs keep
// the shared-base-field semantics and are left untouched; mixing the two in one
// declaration is an error. The table is mutated in place so downstream plugins read a
// plain, fully populated union; the union bases move to Included, where a renderer
// reading the table back finds the declared form.
func finalizeUnionExtensions(c *analysisCtx) {
	for _, typ := range c.ownTypes() {
		form, ok := typ.Form.(resolution.UnionForm)
		if !ok || len(form.Extends) == 0 {
			continue
		}
		if !hasUnionBases(form, c.table) {
			continue
		}
		merged, ok := effectiveUnionVariants(c, typ, set.New[string]())
		if !ok {
			continue
		}
		form.Declared = form.Variants
		form.Variants = merged
		form.Included, form.Extends = form.Extends, nil
		typ.Form = form
		for i, t := range c.table.Types {
			if t.QualifiedName == typ.QualifiedName {
				c.table.Types[i] = typ
				break
			}
		}
	}
}

// hasUnionBases reports whether any of a union's extends targets resolves to another
// union.
func hasUnionBases(form resolution.UnionForm, table *resolution.Table) bool {
	for _, ref := range form.Extends {
		if base, _, ok := resolution.Dealias(ref, table); ok {
			if _, isUnion := base.Form.(resolution.UnionForm); isUnion {
				return true
			}
		}
	}
	return false
}

// effectiveUnionVariants returns a union's fully-resolved variant list: the variants of
// every union it extends (recursively), followed by its own declared variants. visited
// guards against cycles. The bool is false when the union or a parent is malformed (a
// diagnostic is added in that case).
func effectiveUnionVariants(
	c *analysisCtx, typ resolution.Type, visited set.Set[string],
) ([]resolution.UnionVariant, bool) {
	form, ok := typ.Form.(resolution.UnionForm)
	if !ok {
		return nil, false
	}
	if visited.Contains(typ.QualifiedName) {
		addTypeDiagf(c, typ, "union %s has a cyclic extends chain", typ.QualifiedName)
		return nil, false
	}
	visited.Add(typ.QualifiedName)

	variants := unionVariants{
		c:      c,
		typ:    typ,
		byName: make(map[string]resolution.UnionVariant),
	}

	for i := range form.Extends {
		parent, pform, ok := unionParent(c, typ, form, form.Extends[i])
		if !ok {
			return nil, false
		}
		pVars := pform.Variants
		if len(pform.Extends) > 0 {
			if !hasUnionBases(pform, c.table) {
				addTypeDiagf(c, typ,
					"union %s cannot extend union %s, which extends base structs",
					typ.QualifiedName, parent.QualifiedName)
				return nil, false
			}
			// Each branch gets its own copy so visited tracks the ancestor path, not
			// every node seen, matching effectiveEnumValues.
			if pVars, ok = effectiveUnionVariants(c, parent, visited.Copy()); !ok {
				return nil, false
			}
		}
		for _, v := range pVars {
			if !variants.add(parent.QualifiedName, v) {
				return nil, false
			}
		}
	}
	for _, v := range form.Variants {
		if !variants.add(typ.QualifiedName, v) {
			return nil, false
		}
	}
	return variants.merged, true
}

// unionVariants accumulates the variants of the union typ in order, once each.
type unionVariants struct {
	c      *analysisCtx
	typ    resolution.Type
	byName map[string]resolution.UnionVariant
	merged []resolution.UnionVariant
}

// add adds v, which typ inherits from parentName. It returns false and adds a
// diagnostic when a variant of the same name has a different payload type.
func (u *unionVariants) add(parentName string, v resolution.UnionVariant) bool {
	if existing, dup := u.byName[v.Name]; dup {
		if existing.Type.Name != v.Type.Name {
			addTypeDiagf(
				u.c,
				u.typ,
				"union %s inherits variant %q with conflicting payload types from %s (%s vs %s)",
				u.typ.QualifiedName,
				v.Name,
				parentName,
				existing.Type.Name,
				v.Type.Name,
			)
			return false
		}
		return true
	}
	u.byName[v.Name] = v
	u.merged = append(u.merged, v)
	return true
}

// unionParent resolves a union's extends target and its form. It returns false and adds
// a diagnostic when the target is unresolved, not a union, or uses a different
// discriminator.
func unionParent(
	c *analysisCtx,
	typ resolution.Type,
	form resolution.UnionForm,
	ref resolution.TypeRef,
) (resolution.Type, resolution.UnionForm, bool) {
	parent, _, ok := resolution.Dealias(ref, c.table)
	if !ok {
		addTypeDiagf(c, typ, "union %s extends unresolved type: %s",
			typ.QualifiedName, ref.Name)
		return resolution.Type{}, resolution.UnionForm{}, false
	}
	pform, isUnion := parent.Form.(resolution.UnionForm)
	if !isUnion {
		addTypeDiagf(
			c,
			typ,
			"union %s cannot mix struct and union bases in extends; %s is not a union",
			typ.QualifiedName,
			parent.QualifiedName,
		)
		return resolution.Type{}, resolution.UnionForm{}, false
	}
	if pform.Discriminator != form.Discriminator {
		addTypeDiagf(
			c,
			typ,
			"union %s extends union %s with a different discriminator (%q vs %q)",
			typ.QualifiedName,
			parent.QualifiedName,
			pform.Discriminator,
			form.Discriminator,
		)
		return resolution.Type{}, resolution.UnionForm{}, false
	}
	return parent, pform, true
}

func collectStruct(c *analysisCtx, def parser.IStructDefContext) {
	switch d := def.(type) {
	case *parser.StructFullContext:
		collectStructFull(c, d)
	case *parser.StructAliasContext:
		collectStructAlias(c, d)
	}
}

func collectStructFull(c *analysisCtx, def *parser.StructFullContext) {
	name := def.IDENT().GetText()
	qname := c.namespace + "." + name
	if _, exists := c.table.Get(qname); exists {
		d := diagnostics.Errorf(def, "duplicate type definition: %s", qname)
		c.report(d)
		return
	}

	if body := def.StructBody(); body != nil {
		reportRepeatedNames(c, "struct "+name, "field", body.AllFieldDef())
		reportRepeatedActions(c, "struct "+name, body.AllActionDef())
	}
	decl, ok := collectStructDecl(c, def, fileVersion(c))
	if !ok {
		return
	}
	domains := mergeDomains(c.fileDomains, decl.domains)
	checkRetrieveNoun(c, def, domains)
	lo.Must0(c.table.Add(resolution.Type{
		Name:          name,
		Namespace:     c.namespace,
		QualifiedName: qname,
		FilePath:      c.filePath,
		Form:          decl.form,
		Domains:       domains,
		AST:           def,
	}))
	if len(decl.removed) > 0 {
		c.removals = append(c.removals, removal{typ: qname, fields: decl.removed})
	}
}

// namedEntry is an entry of a declaration body that the generators emit under its name.
type namedEntry interface {
	antlr.ParserRuleContext
	IDENT() antlr.TerminalNode
}

// reportRepeatedNames reports each entry of kind in the body of decl whose name an
// earlier entry holds. Generated code would declare the name twice.
func reportRepeatedNames[E namedEntry](c *analysisCtx, decl, kind string, entries []E) {
	reportRepeated(c, decl, kind, entries, identName[E])
}

// identName returns the name of the entry e.
func identName[E namedEntry](e E) string { return e.IDENT().GetText() }

// enumMemberName returns the name of the enum member v.
func enumMemberName(v parser.IEnumValueContext) string {
	return v.VariantName().GetText()
}

// reportRepeated reports each entry of kind that repeats the name of an earlier one.
func reportRepeated[E antlr.ParserRuleContext](
	c *analysisCtx,
	decl, kind string,
	entries []E,
	name func(E) string,
) {
	seen := set.New[string]()
	for _, e := range entries {
		n := name(e)
		if seen.Contains(n) {
			c.report(diagnostics.Errorf(e, "%s declares %s %q twice", decl, kind, n))
		}
		seen.Add(n)
	}
}

// reportRepeatedActions reports a repeated action name in the body of decl, and a
// repeated field name in the body of each action.
func reportRepeatedActions(
	c *analysisCtx,
	decl string,
	actions []parser.IActionDefContext,
) {
	reportRepeatedNames(c, decl, "action", actions)
	for _, a := range actions {
		if body := a.ActionBody(); body != nil {
			owner := decl + " action " + a.IDENT().GetText()
			reportRepeatedNames(c, owner, "field", body.AllFieldDef())
		}
	}
}

// checkRetrieveNoun reports a `@retrieve noun` in domains that is not one string of
// lowercase words, each one space apart.
func checkRetrieveNoun(
	c *analysisCtx, def antlr.ParserRuleContext, domains map[string]resolution.Domain,
) {
	expr, ok := domains["retrieve"].Expressions.Find("noun")
	if !ok {
		return
	}
	if len(expr.Values) == 1 && expr.Values[0].Kind == resolution.ValueKindString &&
		lo.EveryBy(strings.Split(expr.Values[0].StringValue, " "), isLowerWord) {
		return
	}
	c.report(diagnostics.Errorf(
		def, "@retrieve noun takes one string of lowercase words, such as \"color\"",
	))
}

func isLowerWord(w string) bool {
	return w != "" && strings.IndexFunc(w, func(r rune) bool {
		return r < 'a' || r > 'z'
	}) == -1
}

// structDecl is a struct declaration collected but not yet registered. Its domains
// leave out the file's domains.
type structDecl struct {
	form    resolution.StructForm
	domains map[string]resolution.Domain
	// removed names the copied fields a patch removed. See omitRemovedFields.
	removed []string
}

// collectStructDecl collects def, declared in version below of the file's chain (0
// outside a version file). See copyStruct for an extends entry naming an earlier
// version.
func collectStructDecl(
	c *analysisCtx, def *parser.StructFullContext, below int,
) (structDecl, bool) {
	decl := structDecl{
		form: resolution.StructForm{
			TypeParams: collectTypeParams(c, def.TypeParams()),
		},
		domains: make(map[string]resolution.Domain),
	}
	if def.EXTENDS() != nil {
		if typeRefList := def.TypeRefList(); typeRefList != nil {
			for _, tr := range typeRefList.AllTypeRef() {
				decl.form.Extends = append(
					decl.form.Extends,
					collectTypeRef(c, tr, nil, "extended type"),
				)
			}
		}
	}
	if body := def.StructBody(); body != nil {
		for _, f := range body.AllFieldDef() {
			decl.form.Fields = append(
				decl.form.Fields,
				collectField(c, f, decl.form.TypeParams),
			)
		}
		for _, fo := range body.AllFieldOmit() {
			decl.form.OmittedFields = append(
				decl.form.OmittedFields,
				fo.IDENT().GetText(),
			)
		}
		for _, a := range body.AllActionDef() {
			decl.form.Actions = append(
				decl.form.Actions,
				collectAction(c, a, decl.form.TypeParams),
			)
		}
		for _, d := range body.AllDomain() {
			addBodyDomain(c, decl.domains, collectDomain(c, d))
		}
	}
	return copyStruct(c, def, decl, below)
}

// addDomain adds d to domains, merging it over a domain of the same name.
func addDomain(domains map[string]resolution.Domain, d resolution.Domain) {
	if existing, ok := domains[d.Name]; ok {
		domains[d.Name] = d.Merge(existing)
	} else {
		domains[d.Name] = d
	}
}

// addBodyDomain adds d to the domains of a declaration body. Merging keeps one
// expression per name, so a second @pb reserved fails instead of replacing the first.
func addBodyDomain(
	c *analysisCtx,
	domains map[string]resolution.Domain,
	d resolution.Domain,
) {
	if existing, ok := domains[d.Name]; ok && d.Name == "pb" {
		_, had := existing.Expressions.Find("reserved")
		if e, has := d.Expressions.Find("reserved"); had && has {
			c.report(diagnostics.Errorf(
				e.AST,
				"repeated @pb reserved: list every number on one line",
			))
		}
	}
	addDomain(domains, d)
}

// mergeDomains returns child merged over parent. A domain in both takes child's
// expressions where their names match.
func mergeDomains(
	parent, child map[string]resolution.Domain,
) map[string]resolution.Domain {
	out := make(map[string]resolution.Domain, len(parent)+len(child))
	maps.Copy(out, parent)
	for _, d := range child {
		addDomain(out, d)
	}
	return out
}

// collectAction translates a parsed action block into a resolution.Action, reusing
// collectField for payload fields so action-field semantics match struct-field
// semantics (optionality, validation, type refs).
func collectAction(
	c *analysisCtx,
	def parser.IActionDefContext,
	typeParams []resolution.TypeParam,
) resolution.Action {
	action := resolution.Action{
		Name:    def.IDENT().GetText(),
		Domains: make(map[string]resolution.Domain),
		AST:     def,
	}
	if tr := def.TypeRef(); tr != nil {
		if !plainTypeRef(tr) {
			c.report(diagnostics.Errorf(
				def,
				"action %s: the alias target must be a plain struct reference, got %q",
				action.Name,
				tr.GetText(),
			))
			return action
		}
		action.Alias = collectTypeRef(c, tr, nil, "alias target")
		if body := def.AliasBody(); body != nil {
			for _, d := range body.AllDomain() {
				addDomain(action.Domains, collectDomain(c, d))
			}
		}
		return action
	}
	if def.EXTENDS() != nil {
		if typeRefList := def.TypeRefList(); typeRefList != nil {
			for _, tr := range typeRefList.AllTypeRef() {
				action.Extends = append(
					action.Extends,
					collectTypeRef(c, tr, typeParams, "extended type"),
				)
			}
		}
	}
	body := def.ActionBody()
	if body == nil {
		return action
	}
	for _, f := range body.AllFieldDef() {
		field := collectField(c, f, typeParams)
		if !field.HasType() {
			d := diagnostics.Errorf(
				f,
				"action %s field %q must declare a type",
				action.Name,
				field.Name,
			)
			c.report(d)
		}
		action.Fields = append(action.Fields, field)
	}
	for _, d := range body.AllDomain() {
		addDomain(action.Domains, collectDomain(c, d))
	}
	return action
}

func collectStructAlias(c *analysisCtx, def *parser.StructAliasContext) {
	name := def.IDENT().GetText()
	qname := c.namespace + "." + name

	if _, exists := c.table.Get(qname); exists {
		d := diagnostics.Errorf(def, "duplicate type definition: %s", qname)
		c.report(d)
		return
	}

	typeParams := collectTypeParams(c, def.TypeParams())
	tr := def.TypeRef()
	target := collectTypeRef(c, tr, typeParams, "alias target")

	domains := make(map[string]resolution.Domain)
	maps.Copy(domains, c.fileDomains)
	if body := def.AliasBody(); body != nil {
		for _, d := range body.AllDomain() {
			de := collectDomain(c, d)
			if existing, ok := domains[de.Name]; ok {
				domains[de.Name] = de.Merge(existing)
			} else {
				domains[de.Name] = de
			}
		}
	}

	lo.Must0(c.table.Add(resolution.Type{
		Name:          name,
		Namespace:     c.namespace,
		QualifiedName: qname,
		FilePath:      c.filePath,
		Form: resolution.AliasForm{
			Target:     target,
			TypeParams: typeParams,
		},
		Domains: domains,
		AST:     def,
	}))
}

func collectTypeParams(
	c *analysisCtx,
	params parser.ITypeParamsContext,
) []resolution.TypeParam {
	if params == nil {
		return nil
	}
	var result []resolution.TypeParam
	for _, p := range params.AllTypeParam() {
		tp := resolution.TypeParam{
			Name:     p.IDENT().GetText(),
			Optional: p.QUESTION() != nil,
		}
		typeRefs := p.AllTypeRef()
		hasExtends := p.EXTENDS() != nil
		hasEquals := p.EQUALS() != nil
		if hasExtends && len(typeRefs) > 0 {
			ref := collectTypeRef(c, typeRefs[0], nil, "type parameter constraint")
			tp.Constraint = &ref
		}
		if hasEquals {
			idx := 0
			if hasExtends {
				idx = 1
			}
			if idx < len(typeRefs) {
				ref := collectTypeRef(c, typeRefs[idx], nil, "type parameter default")
				tp.Default = &ref
			}
		}
		result = append(result, tp)
	}
	return result
}

// collectTypeRef collects tr, written at position outside a field. A `?` on tr is an
// error naming position: only a field can be absent.
func collectTypeRef(
	c *analysisCtx,
	tr parser.ITypeRefContext,
	typeParams []resolution.TypeParam,
	position string,
) resolution.TypeRef {
	if typeRefOptional(tr) {
		c.report(diagnostics.Errorf(
			tr,
			"%s %s cannot be optional: only a field can be absent",
			position,
			tr.GetText(),
		))
	}
	return collectTypeShape(c, tr, typeParams)
}

// collectTypeShape collects tr without its optionality marker.
func collectTypeShape(
	c *analysisCtx,
	tr parser.ITypeRefContext,
	typeParams []resolution.TypeParam,
) resolution.TypeRef {
	if mapCtx, ok := tr.(*parser.TypeRefMapContext); ok {
		return collectMapTypeRef(c, mapCtx, typeParams)
	}

	normalCtx, ok := tr.(*parser.TypeRefNormalContext)
	if !ok {
		panic(fmt.Sprintf("type reference is a %T", tr))
	}
	rawType := extractTypeNormal(normalCtx)

	ref := resolution.TypeRef{Name: rawType}

	for i := range typeParams {
		if typeParams[i].Name == rawType {
			ref.TypeParam = &typeParams[i]
			ref.Name = ""
			break
		}
	}

	if args := normalCtx.TypeArgs(); args != nil {
		for _, arg := range args.AllTypeRef() {
			ref.TypeArgs = append(
				ref.TypeArgs, collectTypeRef(c, arg, typeParams, "type argument"),
			)
		}
	}

	arrMod := normalCtx.ArrayModifier()
	if arrMod == nil {
		return ref
	}
	array := resolution.TypeRef{Name: "Array", TypeArgs: []resolution.TypeRef{ref}}
	if intLit := arrMod.INT_LIT(); intLit != nil {
		size := parseInt(c, arrMod, intLit.GetText())
		if size < 0 {
			c.report(diagnostics.Errorf(arrMod, "array size %d is negative", size))
		}
		array.ArraySize = &size
	}
	return array
}

func typeRefOptional(tr parser.ITypeRefContext) bool {
	switch t := tr.(type) {
	case *parser.TypeRefNormalContext:
		return modifiersFrom(t.TypeModifiers())
	case *parser.TypeRefMapContext:
		return modifiersFrom(t.TypeModifiers())
	}
	return false
}

// plainTypeRef reports whether tr names a type with no type arguments, array
// modifier, or optionality marker.
func plainTypeRef(tr parser.ITypeRefContext) bool {
	normal, ok := tr.(*parser.TypeRefNormalContext)
	return ok && normal.TypeArgs() == nil && normal.ArrayModifier() == nil &&
		normal.TypeModifiers() == nil
}

func collectMapTypeRef(
	c *analysisCtx,
	mapCtx *parser.TypeRefMapContext,
	typeParams []resolution.TypeParam,
) resolution.TypeRef {
	mt := mapCtx.MapType()
	typeRefs := mt.AllTypeRef()

	ref := resolution.TypeRef{Name: "Map"}
	if len(typeRefs) >= 2 {
		keyRef := collectTypeRef(c, typeRefs[0], typeParams, "type argument")
		valueRef := collectTypeRef(c, typeRefs[1], typeParams, "type argument")
		ref.TypeArgs = []resolution.TypeRef{keyRef, valueRef}
	}
	return ref
}

func collectField(c *analysisCtx,
	def parser.IFieldDefContext,
	typeParams []resolution.TypeParam,
) resolution.Field {
	field := resolution.Field{
		Name:    def.IDENT().GetText(),
		Domains: make(map[string]resolution.Domain),
		AST:     def,
	}

	// A field may omit its type to partially override an inherited field, in which case
	// the type and optionality are resolved from the parent later.
	if tr := def.TypeRef(); tr != nil {
		field.Optional = typeRefOptional(tr)
		field.Type = collectTypeShape(c, tr, typeParams)
	} else if mods := def.TypeModifiers(); mods != nil {
		// Typeless override that overrides only nullability (key?); the type is
		// inherited from the parent during override resolution.
		field.Optional = modifiersFrom(mods)
	}

	if fd := def.FieldDefault(); fd != nil {
		dv := collectFieldDefault(c, fd)
		field.Default = &dv
	}

	for _, inl := range def.AllInlineDomain() {
		addFieldDomain(c, &field, collectInlineDomain(c, inl))
	}
	for _, om := range def.AllDomainOmit() {
		field.OmittedDomains = append(field.OmittedDomains, om.IDENT().GetText())
	}

	if fb := def.FieldBody(); fb != nil {
		for _, d := range fb.AllDomain() {
			addFieldDomain(c, &field, collectDomain(c, d))
		}
		for _, om := range fb.AllDomainOmit() {
			field.OmittedDomains = append(field.OmittedDomains, om.IDENT().GetText())
		}
	}
	return field
}

// addFieldDomain adds d to the domains of field, merging it over a domain of the same
// name. It reports an expression that the field declares twice, since only one can win.
func addFieldDomain(c *analysisCtx, field *resolution.Field, d resolution.Domain) {
	existing := field.Domains[d.Name]
	declared := set.New[string]()
	for _, expr := range slices.Concat(existing.Expressions, d.Expressions) {
		if declared.Contains(expr.Identity()) {
			c.report(diagnostics.Errorf(
				d.AST,
				"field %s declares @%s %s twice",
				field.Name,
				d.Name,
				expr.Identity(),
			))
		}
		declared.Add(expr.Identity())
	}
	field.Domains[d.Name] = d.Merge(existing)
}

func collectFileDomain(c *analysisCtx, fd parser.IFileDomainContext) resolution.Domain {
	entry := resolution.Domain{AST: fd, Name: fd.IDENT().GetText()}
	if content := fd.DomainContent(); content != nil {
		collectDomainContent(c, &entry, content)
	}
	return entry
}

func collectDomain(c *analysisCtx, def parser.IDomainContext) resolution.Domain {
	entry := resolution.Domain{AST: def, Name: def.IDENT().GetText()}
	if content := def.DomainContent(); content != nil {
		collectDomainContent(c, &entry, content)
	}
	return entry
}

func collectInlineDomain(
	c *analysisCtx,
	def parser.IInlineDomainContext,
) resolution.Domain {
	entry := resolution.Domain{AST: def, Name: def.IDENT().GetText()}
	if content := def.DomainContent(); content != nil {
		collectDomainContent(c, &entry, content)
	}
	return entry
}

func collectDomainContent(c *analysisCtx,
	entry *resolution.Domain,
	content parser.IDomainContentContext,
) {
	if block := content.DomainBlock(); block != nil {
		for _, e := range block.AllExpression() {
			entry.Expressions = append(entry.Expressions, collectExpression(c, e))
		}
		return
	}
	if e := content.Expression(); e != nil {
		entry.Expressions = append(entry.Expressions, collectExpression(c, e))
	}
}

// collectExpression collects the name and the values of e in source order. A duration
// value becomes an int in nanoseconds, and a rate a number in Hz.
func collectExpression(
	c *analysisCtx,
	e parser.IExpressionContext,
) resolution.Expression {
	expr := resolution.Expression{AST: e, Name: e.IDENT().GetText()}
	for _, child := range e.GetChildren()[1:] {
		switch v := child.(type) {
		case parser.IExpressionValueContext:
			expr.Values = append(expr.Values, collectValue(c, v))
		case antlr.TerminalNode:
			expr.Values = append(expr.Values, collectUnitLiteral(c, e, v))
		}
	}
	return expr
}

func collectFieldDefault(
	c *analysisCtx,
	fd parser.IFieldDefaultContext,
) resolution.ExpressionValue {
	if ev := fd.ExpressionValue(); ev != nil {
		return collectValue(c, ev)
	}
	if d := fd.DURATION_LIT(); d != nil {
		return collectDuration(c, fd, d.GetText())
	}
	if r := fd.RATE_LIT(); r != nil {
		return collectRate(c, fd, r.GetText())
	}
	if arr := fd.ArrayDefault(); arr != nil {
		return collectArrayDefault(c, arr)
	}
	if st := fd.StructDefault(); st != nil {
		return collectStructDefault(c, st)
	}
	return resolution.ExpressionValue{}
}

// collectDefaultValue collects a default value in a nested position (an array element
// or a struct field), recursing into arrays and structs.
func collectDefaultValue(
	c *analysisCtx,
	dv parser.IDefaultValueContext,
) resolution.ExpressionValue {
	if ev := dv.ExpressionValue(); ev != nil {
		return collectValue(c, ev)
	}
	if arr := dv.ArrayDefault(); arr != nil {
		return collectArrayDefault(c, arr)
	}
	if st := dv.StructDefault(); st != nil {
		return collectStructDefault(c, st)
	}
	return resolution.ExpressionValue{}
}

func collectArrayDefault(
	c *analysisCtx,
	arr parser.IArrayDefaultContext,
) resolution.ExpressionValue {
	out := resolution.ExpressionValue{Kind: resolution.ValueKindArray}
	for _, el := range arr.AllDefaultValue() {
		out.Elements = append(out.Elements, collectDefaultValue(c, el))
	}
	return out
}

func collectStructDefault(
	c *analysisCtx,
	st parser.IStructDefaultContext,
) resolution.ExpressionValue {
	out := resolution.ExpressionValue{Kind: resolution.ValueKindStruct}
	for _, f := range st.AllStructFieldDefault() {
		out.Fields = append(out.Fields, resolution.StructFieldValue{
			Name:  f.IDENT().GetText(),
			Value: collectDefaultValue(c, f.DefaultValue()),
		})
	}
	return out
}

func collectValue(
	c *analysisCtx,
	v parser.IExpressionValueContext,
) resolution.ExpressionValue {
	if ts := v.TRIPLE_STRING_LIT(); ts != nil {
		t := ts.GetText()
		content := t[3 : len(t)-3]
		dedented := dedent(content)
		return resolution.ExpressionValue{
			Kind:        resolution.ValueKindString,
			StringValue: dedented,
		}
	}
	if s := v.STRING_LIT(); s != nil {
		t := s.GetText()
		unquoted, err := strconv.Unquote(t)
		if err != nil {
			unquoted = t[1 : len(t)-1]
		}
		return resolution.ExpressionValue{
			Kind:        resolution.ValueKindString,
			StringValue: unquoted,
		}
	}
	if i := v.INT_LIT(); i != nil {
		n := parseInt(c, v, i.GetText())
		return resolution.ExpressionValue{Kind: resolution.ValueKindInt, IntValue: n}
	}
	if f := v.FLOAT_LIT(); f != nil {
		n := parseFloat(c, v, f.GetText())
		return resolution.ExpressionValue{
			Kind:       resolution.ValueKindFloat,
			FloatValue: n,
		}
	}
	if b := v.BOOL_LIT(); b != nil {
		return resolution.ExpressionValue{
			Kind:      resolution.ValueKindBool,
			BoolValue: b.GetText() == "true",
		}
	}
	if q := v.QualifiedIdent(); q != nil {
		ids := q.AllIDENT()
		if len(ids) == 2 {
			return resolution.ExpressionValue{
				Kind:       resolution.ValueKindIdent,
				IdentValue: ids[0].GetText() + "." + ids[1].GetText(),
			}
		}
		return resolution.ExpressionValue{
			Kind:       resolution.ValueKindIdent,
			IdentValue: ids[0].GetText(),
		}
	}
	return resolution.ExpressionValue{Kind: resolution.ValueKindIdent}
}

// parseInt parses an integer literal of node and reports one that does not fit in an
// int64.
func parseInt(c *analysisCtx, node antlr.ParserRuleContext, lit string) int64 {
	n, err := strconv.ParseInt(lit, 10, 64)
	if err != nil {
		c.report(diagnostics.Errorf(node, "integer %s does not fit in an int64", lit))
	}
	return n
}

// collectDuration converts the duration literal lit of node, such as 1m30s, to an int
// value in nanoseconds. It reports a literal that is not a whole number of nanoseconds
// or does not fit in an int64.
func collectDuration(
	c *analysisCtx,
	node antlr.ParserRuleContext,
	lit string,
) resolution.ExpressionValue {
	out := resolution.ExpressionValue{Kind: resolution.ValueKindInt, UnitLiteral: lit}
	total := new(big.Rat)
	for _, seg := range durationSegment.FindAllStringSubmatch(lit, -1) {
		n, _ := new(big.Rat).SetString(seg[1])
		total.Add(total, n.Mul(n, new(big.Rat).SetInt64(durationUnits[seg[2]])))
	}
	if strings.HasPrefix(lit, "-") {
		total.Neg(total)
	}
	if !total.IsInt() {
		c.report(diagnostics.Errorf(
			node,
			"duration %s is not a whole number of nanoseconds",
			lit,
		))
		return out
	}
	if !total.Num().IsInt64() {
		c.report(diagnostics.Errorf(node, "duration %s does not fit in an int64", lit))
		return out
	}
	out.IntValue = total.Num().Int64()
	return out
}

func collectUnitLiteral(
	c *analysisCtx,
	node antlr.ParserRuleContext,
	token antlr.TerminalNode,
) resolution.ExpressionValue {
	if token.GetSymbol().GetTokenType() == parser.OracleLexerRATE_LIT {
		return collectRate(c, node, token.GetText())
	}
	return collectDuration(c, node, token.GetText())
}

// collectRate converts the rate literal lit, such as 1kHz, to a value in Hz. A whole
// number of Hz becomes an int, as the same number written without a unit does.
func collectRate(
	c *analysisCtx,
	node antlr.ParserRuleContext,
	lit string,
) resolution.ExpressionValue {
	m := rateLiteral.FindStringSubmatch(lit)
	hz, _ := new(big.Rat).SetString(m[1])
	hz.Mul(hz, new(big.Rat).SetInt64(rateUnits[m[2]]))
	if hz.IsInt() && hz.Num().IsInt64() {
		return resolution.ExpressionValue{
			Kind:        resolution.ValueKindInt,
			IntValue:    hz.Num().Int64(),
			UnitLiteral: lit,
		}
	}
	f, _ := hz.Float64()
	if math.IsInf(f, 0) {
		c.report(diagnostics.Errorf(node, "rate %s does not fit in a float64", lit))
	}
	return resolution.ExpressionValue{
		Kind:        resolution.ValueKindFloat,
		FloatValue:  f,
		UnitLiteral: lit,
	}
}

// rateLiteral splits a rate literal into its number and its unit.
var rateLiteral = regexp.MustCompile(`^([0-9.]+)([kM]?Hz)$`)

// rateUnits maps each rate literal unit to its size in Hz.
var rateUnits = map[string]int64{"Hz": 1, "kHz": 1e3, "MHz": 1e6}

// durationSegment matches one number-unit segment of a duration literal.
var durationSegment = regexp.MustCompile(`([0-9.]+)([a-z]+)`)

// durationUnits maps each duration literal unit to its length in nanoseconds.
var durationUnits = map[string]int64{
	"ns": 1,
	"us": 1e3,
	"ms": 1e6,
	"s":  1e9,
	"m":  60e9,
	"h":  3600e9,
}

// parseFloat parses a float literal of node and reports one that does not fit in a
// float64.
func parseFloat(c *analysisCtx, node antlr.ParserRuleContext, lit string) float64 {
	n, err := strconv.ParseFloat(lit, 64)
	if err != nil {
		c.report(diagnostics.Errorf(node, "number %s does not fit in a float64", lit))
	}
	return n
}

func collectUnion(c *analysisCtx, def parser.IUnionDefContext) {
	idents := def.AllIDENT()
	if len(idents) < 3 {
		return
	}
	name := idents[0].GetText()
	if idents[1].GetText() != "on" {
		d := diagnostics.Errorf(def,
			"union %s: expected 'on' before the discriminator field, got %q",
			name, idents[1].GetText())
		c.report(d)
		return
	}
	discriminator := idents[2].GetText()
	qname := c.namespace + "." + name
	if _, exists := c.table.Get(qname); exists {
		d := diagnostics.Errorf(def, "duplicate type definition: %s", qname)
		c.report(d)
		return
	}

	form := resolution.UnionForm{Discriminator: discriminator}
	if tr := def.TypeRef(); tr != nil {
		if !plainTypeRef(tr) {
			c.report(diagnostics.Errorf(
				def,
				"union %s: the discriminator type must be a plain enum reference, got %q",
				name,
				tr.GetText(),
			))
			return
		}
		form.Enum = collectTypeRef(c, tr, nil, "discriminator type")
	}

	if body := def.UnionBody(); body != nil {
		reportRepeatedActions(c, "union "+name, body.AllActionDef())
		reportRepeatedVariantFields(c, name, body)
	}
	decl, ok := collectUnionDecl(c, name, def, fileVersion(c))
	if !ok {
		return
	}
	form.Extends = decl.extends
	form.Actions = decl.actions
	domains := mergeDomains(c.fileDomains, decl.domains)
	checkRetrieveNoun(c, def, domains)
	for _, v := range decl.variants {
		form.Variants = append(form.Variants, registerVariant(c, name, domains, v))
	}

	lo.Must0(c.table.Add(resolution.Type{
		Name:          name,
		Namespace:     c.namespace,
		QualifiedName: qname,
		FilePath:      c.filePath,
		Form:          form,
		Domains:       domains,
		AST:           def,
	}))
}

// reportRepeatedVariantFields reports the repeated field names of each inline variant
// in body, the body of the union name.
func reportRepeatedVariantFields(
	c *analysisCtx,
	name string,
	body parser.IUnionBodyContext,
) {
	for _, v := range body.AllUnionVariant() {
		inline, ok := v.(*parser.InlineVariantContext)
		if !ok || inline.StructBody() == nil {
			continue
		}
		owner := fmt.Sprintf(
			"union %s variant %q",
			name,
			inline.VariantName().GetText(),
		)
		reportRepeatedNames(c, owner, "field", inline.StructBody().AllFieldDef())
	}
}

// unionDecl is a union declaration collected but not yet registered: no inline payload
// is in the table yet. Its domains leave out the file's domains.
type unionDecl struct {
	extends  []resolution.TypeRef
	variants []variantDecl
	// omits are the variants that the declaration removes from the earlier version of
	// itself that it patches. See copyUnion.
	omits   []parser.IVariantOmitContext
	actions []resolution.Action
	domains map[string]resolution.Domain
}

// variantDecl is a union variant collected but not yet registered. payload holds the
// body of an inline variant and is nil for a named one.
type variantDecl struct {
	variant resolution.UnionVariant
	payload *structDecl
}

// collectUnionDecl collects the extends clause and body of def, the declaration of
// union name in version below of the file's chain (0 outside a version file). See
// copyUnion for an extends entry naming an earlier version.
func collectUnionDecl(
	c *analysisCtx, name string, def parser.IUnionDefContext, below int,
) (unionDecl, bool) {
	decl := unionDecl{domains: make(map[string]resolution.Domain)}
	if def.EXTENDS() != nil {
		if typeRefList := def.TypeRefList(); typeRefList != nil {
			for _, tr := range typeRefList.AllTypeRef() {
				decl.extends = append(
					decl.extends, collectTypeRef(c, tr, nil, "extended type"),
				)
			}
		}
	}
	if body := def.UnionBody(); body != nil {
		for _, d := range body.AllDomain() {
			addDomain(decl.domains, collectDomain(c, d))
		}
		for _, v := range body.AllUnionVariant() {
			decl.variants = append(decl.variants, collectVariantDecl(c, name, v))
		}
		decl.omits = body.AllVariantOmit()
		for _, a := range body.AllActionDef() {
			decl.actions = append(decl.actions, collectAction(c, a, nil))
		}
	}
	return copyUnion(c, def, decl, below)
}

func collectVariantDecl(
	c *analysisCtx, unionName string, def parser.IUnionVariantContext,
) variantDecl {
	switch v := def.(type) {
	case *parser.NamedVariantContext:
		variant := resolution.UnionVariant{
			Name:    v.VariantName().GetText(),
			Type:    collectTypeRef(c, v.TypeRef(), nil, "variant type"),
			Domains: make(map[string]resolution.Domain),
			AST:     def,
		}
		if body := v.UnionVariantBody(); body != nil {
			for _, d := range body.AllDomain() {
				addDomain(variant.Domains, collectDomain(c, d))
			}
		}
		return variantDecl{variant: variant}
	case *parser.InlineVariantContext:
		return collectInlineVariantDecl(c, unionName, v)
	default:
		return variantDecl{}
	}
}

func collectInlineVariantDecl(
	c *analysisCtx, unionName string, def *parser.InlineVariantContext,
) variantDecl {
	variantName := def.VariantName().GetText()
	decl := variantDecl{
		variant: resolution.UnionVariant{
			Name:    variantName,
			Domains: make(map[string]resolution.Domain),
			AST:     def,
			Inline:  true,
		},
		payload: &structDecl{},
	}
	form := &decl.payload.form
	if def.EXTENDS() != nil {
		if typeRefList := def.TypeRefList(); typeRefList != nil {
			for _, tr := range typeRefList.AllTypeRef() {
				form.Extends = append(
					form.Extends, collectTypeRef(c, tr, nil, "extended type"),
				)
			}
		}
	}
	if body := def.StructBody(); body != nil {
		for _, f := range body.AllFieldDef() {
			form.Fields = append(form.Fields, collectField(c, f, nil))
		}
		for _, fo := range body.AllFieldOmit() {
			form.OmittedFields = append(form.OmittedFields, fo.IDENT().GetText())
		}
		for _, a := range body.AllActionDef() {
			d := diagnostics.Errorf(
				a,
				"union %s variant %q: declare actions in the union body",
				unionName,
				variantName,
			)
			c.report(d)
		}
		for _, d := range body.AllDomain() {
			addBodyDomain(c, decl.variant.Domains, collectDomain(c, d))
		}
	}
	return decl
}

// registerVariant registers the payload of an inline variant as a Synthetic struct
// type, so the variant resolves and validates like a named payload while generators
// flatten its fields into the variant member instead of emitting a standalone type.
// The payload takes every omit of the union. It returns the variant, which references
// the payload.
func registerVariant(
	c *analysisCtx,
	unionName string,
	unionDomains map[string]resolution.Domain,
	decl variantDecl,
) resolution.UnionVariant {
	variant := decl.variant
	if decl.payload == nil {
		return variant
	}
	name := unionName + pascalIdent(variant.Name) + "Payload"
	qname := c.namespace + "." + name
	if _, exists := c.table.Get(qname); exists {
		d := diagnostics.Errorf(
			ruleCtx(variant.AST),
			"union %s variant %q: inline payload name %s collides with an existing type",
			unionName,
			variant.Name,
			qname,
		)
		c.report(d)
		return variant
	}
	domains := make(map[string]resolution.Domain)
	maps.Copy(domains, c.fileDomains)
	inheritOmits(domains, unionDomains)
	// Protobuf emits the payload as its own message, so the variant's @pb applies to
	// it.
	if pb, ok := variant.Domains["pb"]; ok {
		domains["pb"] = pb.Merge(domains["pb"])
	}
	lo.Must0(c.table.Add(resolution.Type{
		Name:          name,
		Namespace:     c.namespace,
		QualifiedName: qname,
		FilePath:      c.filePath,
		Form:          decl.payload.form,
		Domains:       domains,
		AST:           variant.AST,
		Synthetic:     true,
	}))
	if len(decl.payload.removed) > 0 {
		c.removals = append(c.removals, removal{
			typ:    qname,
			union:  c.namespace + "." + unionName,
			fields: decl.payload.removed,
		})
	}
	variant.Type = resolution.TypeRef{Name: name}
	return variant
}

// inheritOmits adds each omit expression in from to the same-named domain in to,
// unless that domain already omits.
func inheritOmits(to, from map[string]resolution.Domain) {
	for name, d := range from {
		for _, e := range d.Expressions {
			if e.Name != "omit" {
				continue
			}
			target := to[name]
			if _, ok := target.Expressions.Find("omit"); ok {
				continue
			}
			target.Name = name
			target.Expressions = append(slices.Clone(target.Expressions), e)
			to[name] = target
		}
	}
}

// pascalIdent converts a snake_case variant name to PascalCase for the synthesized
// payload type name.
func pascalIdent(s string) string {
	parts := strings.Split(s, "_")
	var b strings.Builder
	for _, p := range parts {
		if p == "" {
			continue
		}
		b.WriteString(strings.ToUpper(p[:1]))
		b.WriteString(p[1:])
	}
	return b.String()
}

// collectEnumSuperset sets the superset and exclusion of form from the `of` clause of
// def, if def has one. It returns false after reporting a malformed clause.
func collectEnumSuperset(
	c *analysisCtx,
	def parser.IEnumDefContext,
	name string,
	form *resolution.EnumForm,
) bool {
	keyword := def.IDENT(1)
	if keyword == nil {
		return true
	}
	fail := func(format string, args ...any) bool {
		c.report(
			diagnostics.Errorf(def, "enum %s"+format, append([]any{name}, args...)...),
		)
		return false
	}
	if keyword.GetText() != "of" {
		return fail(
			": expected 'of' before the enum it narrows, got %q",
			keyword.GetText(),
		)
	}
	tr := def.TypeRef()
	if !plainTypeRef(tr) {
		return fail(
			": the narrowed type must be a plain enum reference, got %q", tr.GetText(),
		)
	}
	if def.EXTENDS() != nil {
		return fail(" cannot both narrow and extend enums")
	}
	form.Superset = collectTypeRef(c, tr, nil, "narrowed type")
	mode := def.IDENT(2)
	if mode == nil {
		return true
	}
	if mode.GetText() != "omit" {
		return fail(
			": expected 'omit' or a body after the enum it narrows, got %q",
			mode.GetText(),
		)
	}
	form.Exclusion = true
	return true
}

func collectEnum(c *analysisCtx, def parser.IEnumDefContext) {
	name := def.IDENT(0).GetText()
	qname := c.namespace + "." + name
	if _, exists := c.table.Get(qname); exists {
		d := diagnostics.Errorf(def, "duplicate type definition: %s", qname)
		c.report(d)
		return
	}

	form := resolution.EnumForm{}
	if !collectEnumSuperset(c, def, name, &form) {
		return
	}
	if def.EXTENDS() != nil {
		if typeRefList := def.TypeRefList(); typeRefList != nil {
			for _, tr := range typeRefList.AllTypeRef() {
				form.Extends = append(
					form.Extends, collectTypeRef(c, tr, nil, "extended type"),
				)
			}
		}
	}
	domains := make(map[string]resolution.Domain)
	maps.Copy(domains, c.fileDomains)

	if body := def.EnumBody(); body != nil {
		vals := body.AllEnumValue()
		// A narrowing enum reports a repeated member when it resolves.
		if !form.Narrows() {
			reportRepeated(c, "enum "+name, "member", vals, enumMemberName)
		}
		if len(vals) > 0 {
			form.IsIntEnum = vals[0].INT_LIT() != nil
		}
		for _, v := range vals {
			checkEnumMember(c, name, form, vals[0], v)
			form.Values = append(form.Values, collectEnumValue(c, v))
		}
		for _, d := range body.AllDomain() {
			de := collectDomain(c, d)
			if existing, ok := domains[de.Name]; ok {
				domains[de.Name] = de.Merge(existing)
			} else {
				domains[de.Name] = de
			}
		}
	}

	lo.Must0(c.table.Add(resolution.Type{
		Name:          name,
		Namespace:     c.namespace,
		QualifiedName: qname,
		FilePath:      c.filePath,
		Form:          form,
		Domains:       domains,
		AST:           def,
	}))
}

// checkEnumMember reports member v of enum name when its value or body does not fit
// form. first is the enum's first member.
func checkEnumMember(
	c *analysisCtx,
	name string,
	form resolution.EnumForm,
	first, v parser.IEnumValueContext,
) {
	member := v.VariantName().GetText()
	if !form.Narrows() {
		checkEnumValueKind(c, name, first, v)
	}
	if bare := v.EQUALS() == nil; bare != form.Narrows() {
		format := "enum %s: member %s needs a value"
		if !bare {
			format = "enum %s: member %s takes its value from the narrowed enum"
		}
		c.report(diagnostics.Errorf(v, format, name, member))
	}
	if form.Exclusion && v.EnumValueBody() != nil {
		c.report(diagnostics.Errorf(
			v,
			"enum %s: omitted member %s takes no domains",
			name,
			member,
		))
	}
}

// checkEnumValueKind reports member v of enum name when its value is not of the same
// kind, integer or string, as the value of first, the enum's first member.
func checkEnumValueKind(
	c *analysisCtx,
	name string,
	first, v parser.IEnumValueContext,
) {
	if v.EQUALS() == nil || first.EQUALS() == nil ||
		(v.INT_LIT() == nil) == (first.INT_LIT() == nil) {
		return
	}
	kind := func(m parser.IEnumValueContext) string {
		if m.INT_LIT() != nil {
			return "an integer"
		}
		return "a string"
	}
	c.report(diagnostics.Errorf(
		v,
		"enum %s: member %s is %s, but member %s is %s",
		name,
		v.VariantName().GetText(),
		kind(v),
		first.VariantName().GetText(),
		kind(first),
	))
}

func collectEnumValue(c *analysisCtx, v parser.IEnumValueContext) resolution.EnumValue {
	ev := resolution.EnumValue{
		Name:    v.VariantName().GetText(),
		Domains: make(map[string]resolution.Domain),
	}
	if i := v.INT_LIT(); i != nil {
		ev.Value = parseInt(c, v, i.GetText())
	} else if s := v.STRING_LIT(); s != nil {
		t := s.GetText()
		unquoted, err := strconv.Unquote(t)
		if err != nil {
			unquoted = t[1 : len(t)-1]
		}
		ev.Value = unquoted
	}
	if body := v.EnumValueBody(); body != nil {
		for _, d := range body.AllDomain() {
			addDomain(ev.Domains, collectDomain(c, d))
		}
	}
	return ev
}

func collectTypeDef(c *analysisCtx, def parser.ITypeDefDefContext) {
	name := def.IDENT().GetText()
	qname := c.namespace + "." + name
	if _, exists := c.table.Get(qname); exists {
		d := diagnostics.Errorf(def, "duplicate type definition: %s", qname)
		c.report(d)
		return
	}

	typeParams := collectTypeParams(c, def.TypeParams())
	tr := def.TypeRef()
	base := collectTypeRef(c, tr, typeParams, "base type")

	domains := make(map[string]resolution.Domain)
	maps.Copy(domains, c.fileDomains)

	if body := def.TypeDefBody(); body != nil {
		for _, d := range body.AllDomain() {
			de := collectDomain(c, d)
			if existing, ok := domains[de.Name]; ok {
				domains[de.Name] = de.Merge(existing)
			} else {
				domains[de.Name] = de
			}
		}
	}

	lo.Must0(c.table.Add(resolution.Type{
		Name:          name,
		Namespace:     c.namespace,
		QualifiedName: qname,
		FilePath:      c.filePath,
		Form:          resolution.DistinctForm{Base: base, TypeParams: typeParams},
		Domains:       domains,
		AST:           def,
	}))
}

func resolveActionRefs(
	c *analysisCtx,
	typ *resolution.Type,
	actions []resolution.Action,
) {
	for i := range actions {
		for j := range actions[i].Fields {
			resolveTypeRef(c, typ, &actions[i].Fields[j].Type)
		}
		for j := range actions[i].Extends {
			resolveTypeRef(c, typ, &actions[i].Extends[j])
		}
		if actions[i].IsAlias() {
			// No current type, so a type parameter name does not resolve.
			resolveTypeRef(c, nil, &actions[i].Alias)
		}
	}
}

func resolveTypeParamRefs(
	c *analysisCtx, typ *resolution.Type, params []resolution.TypeParam,
) {
	for i := range params {
		if params[i].Constraint != nil {
			resolveTypeRef(c, typ, params[i].Constraint)
		}
		if params[i].Default != nil {
			resolveTypeRef(c, typ, params[i].Default)
		}
	}
}

func resolveTypeRefs(c *analysisCtx, typ *resolution.Type) {
	switch form := typ.Form.(type) {
	case resolution.StructForm:
		for i := range form.Fields {
			// A typeless override takes its parent's type later.
			if form.Fields[i].HasType() {
				resolveTypeRef(c, typ, &form.Fields[i].Type)
			}
		}
		resolveActionRefs(c, typ, form.Actions)
		resolveTypeParamRefs(c, typ, form.TypeParams)
		for i := range form.Extends {
			resolveTypeRef(c, typ, &form.Extends[i])
		}
		typ.Form = form
	case resolution.AliasForm:
		resolveTypeRef(c, typ, &form.Target)
		resolveTypeParamRefs(c, typ, form.TypeParams)
		typ.Form = form
	case resolution.DistinctForm:
		resolveTypeRef(c, typ, &form.Base)
		resolveTypeParamRefs(c, typ, form.TypeParams)
		typ.Form = form
	case resolution.UnionForm:
		if form.BorrowsEnum() {
			resolveTypeRef(c, typ, &form.Enum)
		}
		for i := range form.Extends {
			resolveTypeRef(c, typ, &form.Extends[i])
		}
		for i := range form.Variants {
			resolveTypeRef(c, typ, &form.Variants[i].Type)
		}
		resolveActionRefs(c, typ, form.Actions)
		typ.Form = form
	case resolution.EnumForm:
		for i := range form.Extends {
			resolveTypeRef(c, typ, &form.Extends[i])
		}
		if form.Narrows() {
			resolveTypeRef(c, typ, &form.Superset)
		}
		typ.Form = form
	}
}

func resolveTypeRef(
	c *analysisCtx,
	currentType *resolution.Type,
	ref *resolution.TypeRef,
) {
	if ref.TypeParam != nil {
		return
	}

	parts := strings.Split(ref.Name, ".")
	ns, name := c.namespace, parts[0]
	if len(parts) == 2 {
		ns, name = parts[0], parts[1]
	}

	if currentType != nil && len(parts) == 1 && bindTypeParam(*currentType, name, ref) {
		return
	}

	_, isVersion := paths.Version(ns)
	otherResource := len(parts) == 2 && !isVersion

	var params []resolution.TypeParam
	if (resolution.IsPrimitive(name) || resolution.IsConstraint(name)) &&
		len(parts) == 1 {
		ref.Name = name
	} else if typ, ok := lookupRef(c.table, len(parts) == 2, ns, name); ok {
		ref.Name = typ.QualifiedName
		// An omitted optional type argument is nil.
		params = resolution.TypeParams(typ.Form)
		for i := len(ref.TypeArgs); i < len(params) &&
			params[i].Optional && !params[i].HasDefault(); i++ {
			ref.TypeArgs = append(ref.TypeArgs, resolution.TypeRef{Name: "nil"})
		}
	} else if otherResource && !namespaceSettled(c, ns) ||
		isVersion && !versionsSeeded(c) {
		c.report(diagnostics.Warningf(nil, "unresolved type: %s", ref.Name))
	} else {
		c.report(diagnostics.Errorf(nil, "unresolved type: %s", ref.Name))
	}

	for i := range ref.TypeArgs {
		resolveTypeRef(c, currentType, &ref.TypeArgs[i])
	}
	rejectDefaultedTypeArgs(c, *ref, params)
}

// bindTypeParam points ref at the type parameter of currentType named name. It returns
// false when currentType declares no such parameter.
func bindTypeParam(
	currentType resolution.Type,
	name string,
	ref *resolution.TypeRef,
) bool {
	var params []resolution.TypeParam
	switch form := currentType.Form.(type) {
	case resolution.StructForm:
		params = form.TypeParams
	case resolution.AliasForm:
		params = form.TypeParams
	case resolution.DistinctForm:
		params = form.TypeParams
	}
	for i := range params {
		if params[i].Name == name {
			ref.TypeParam = &params[i]
			ref.Name = ""
			return true
		}
	}
	return false
}

// rejectDefaultedTypeArgs reports an explicit type argument for a defaulted type
// parameter, which the Go, Python, and C++ generators drop for the default. It allows
// a pass-through of the enclosing type's own type parameter with the same default.
func rejectDefaultedTypeArgs(
	c *analysisCtx,
	ref resolution.TypeRef,
	params []resolution.TypeParam,
) {
	for i, arg := range ref.TypeArgs {
		if i >= len(params) || !params[i].HasDefault() {
			continue
		}
		if arg.IsTypeParam() && arg.TypeParam.HasDefault() &&
			sameTypeRef(c, *arg.TypeParam.Default, *params[i].Default) {
			continue
		}
		c.report(diagnostics.Errorf(
			nil,
			"%s cannot take a type argument for defaulted type parameter %s: omit "+
				"it to use the default, or pass a type parameter with the same default",
			ref.Name,
			params[i].Name,
		))
	}
}

// sameTypeRef reports whether a and b name the same type. Either may be unresolved, so
// a bare name counts as a type in the namespace under analysis.
func sameTypeRef(c *analysisCtx, a, b resolution.TypeRef) bool {
	if qualifiedRefName(c, a) != qualifiedRefName(c, b) ||
		(a.ArraySize == nil) != (b.ArraySize == nil) ||
		lo.FromPtr(a.ArraySize) != lo.FromPtr(b.ArraySize) ||
		len(a.TypeArgs) != len(b.TypeArgs) {
		return false
	}
	for i := range a.TypeArgs {
		if !sameTypeRef(c, a.TypeArgs[i], b.TypeArgs[i]) {
			return false
		}
	}
	return true
}

func qualifiedRefName(c *analysisCtx, ref resolution.TypeRef) string {
	switch {
	case ref.TypeParam != nil:
		return ref.TypeParam.Name
	case strings.Contains(ref.Name, "."),
		resolution.IsPrimitive(ref.Name),
		resolution.IsConstraint(ref.Name),
		ref.Name == "Array",
		ref.Name == "Map":
		return ref.Name
	}
	return c.namespace + "." + ref.Name
}

// namespaceSettled reports whether a name missing from namespace is a schema error. It
// is not when the namespace is available but holds no types: the LSP analyzes one file
// at a time, and the filter namespace needs no import.
func namespaceSettled(c *analysisCtx, namespace string) bool {
	if len(c.table.TypesInNamespace(namespace)) > 0 {
		return true
	}
	if namespace == resolution.FilterNamespace {
		return false
	}
	for _, imp := range c.ast.AllImportStmt() {
		path := strings.Trim(imp.STRING_LIT().GetText(), `"`)
		if paths.DeriveNamespace(path) == namespace {
			return false
		}
	}
	return true
}

// versionsSeeded reports whether the table holds the file's sibling versions. Only the
// version resolver seeds them, and it analyzes under a version namespace. The LSP
// analyzes a version file alone, under its resource namespace.
func versionsSeeded(c *analysisCtx) bool {
	_, ok := paths.Version(c.namespace)
	return ok
}

// lookupRef resolves a reference. A qualified name never binds a built-in.
func lookupRef(
	table *resolution.Table,
	qualified bool,
	ns, name string,
) (resolution.Type, bool) {
	typ, ok := table.Lookup(ns, name)
	if ok && qualified && typ.Namespace == "" {
		return resolution.Type{}, false
	}
	return typ, ok
}

func extractTypeNormal(tr *parser.TypeRefNormalContext) string {
	ids := tr.QualifiedIdent().AllIDENT()
	if len(ids) == 2 {
		return ids[0].GetText() + "." + ids[1].GetText()
	}
	return ids[0].GetText()
}

// modifiersFrom reports whether an optionality modifier context marks the field
// optional. A trailing `?` makes the field optional; `??` is a grammar error and is
// rejected by the parser before this function is reached.
func modifiersFrom(mods parser.ITypeModifiersContext) (optional bool) {
	if mods == nil {
		return false
	}
	return mods.QUESTION() != nil
}

func detectRecursiveTypes(table *resolution.Table) {
	for i := range table.Types {
		if form, ok := table.Types[i].Form.(resolution.StructForm); ok {
			if isRecursive(&table.Types[i], table) {
				form.IsRecursive = true
				table.Types[i].Form = form
			}
		}
	}
}

func isRecursive(typ *resolution.Type, table *resolution.Table) bool {
	form, ok := typ.Form.(resolution.StructForm)
	if !ok {
		return false
	}
	for _, field := range form.Fields {
		if resolution.RefersTo(field.Type, typ.QualifiedName, table) {
			return true
		}
	}
	return false
}

func validateExtends(c *analysisCtx, typ resolution.Type) {
	form, ok := typ.Form.(resolution.StructForm)
	if !ok || len(form.Extends) == 0 {
		return
	}

	for i, declared := range form.Extends {
		validateExtendsParent(c, typ, i, declared)
	}

	reportInheritedFieldConflicts(
		c, "struct "+typ.Name, form.Extends, set.New(form.OmittedFields...),
	)

	// A synthetic union-variant payload may omit a field the union's bases
	// contribute, and those bases are not visible here. validateUnion checks it.
	if typ.Synthetic {
		return
	}
	validateOmittedFields(c, form)
}

// validateExtendsParent checks that the struct parent at index i of typ's extends list
// resolves to a struct and receives all its required type arguments.
func validateExtendsParent(
	c *analysisCtx, typ resolution.Type, i int, declared resolution.TypeRef,
) {
	parent, extendsRef, ok := resolution.Dealias(declared, c.table)
	if !ok {
		d := diagnostics.Errorf(nil,
			"struct %s extends unresolved type at position %d: %s",
			typ.Name, i+1, declared.Name)
		c.report(d)
		return
	}
	parentForm, ok := parent.Form.(resolution.StructForm)
	if !ok {
		d := diagnostics.Errorf(nil,
			"struct %s extends non-struct type at position %d: %s",
			typ.Name, i+1, parent.Name)
		c.report(d)
		return
	}
	if len(parentForm.TypeParams) == 0 {
		return
	}
	requiredParams := 0
	for _, tp := range parentForm.TypeParams {
		if tp.Default == nil && !tp.Optional {
			requiredParams++
		}
	}
	if len(extendsRef.TypeArgs) < requiredParams {
		d := diagnostics.Errorf(
			nil,
			"struct %s extends %s but provides %d type arguments (need at least %d)",
			typ.Name,
			parent.Name,
			len(extendsRef.TypeArgs),
			requiredParams,
		)
		c.report(d)
	}
}

// validateOmittedFields checks that every field a struct omits is one of its parents'.
func validateOmittedFields(c *analysisCtx, form resolution.StructForm) {
	allParentFields := make(set.Set[string])
	for _, extendsRef := range form.Extends {
		parent, _, ok := resolution.Dealias(extendsRef, c.table)
		if !ok {
			continue
		}
		for _, f := range resolution.UnifiedFields(parent, c.table) {
			allParentFields.Add(f.Name)
		}
	}
	for _, omitted := range form.OmittedFields {
		if !allParentFields.Contains(omitted) {
			d := diagnostics.Errorf(nil,
				"cannot omit field %q: not found in any parent struct",
				omitted)
			c.report(d)
		}
	}
}

// reportInheritedFieldConflicts reports every field name that two of the parents
// contribute. Parents unify left to right, so a shared name silently takes the leftmost
// parent's field and drops the other, even when both parents inherit the name from one
// ancestor. Names in omitted never reach the child.
func reportInheritedFieldConflicts(
	c *analysisCtx,
	subject string,
	extends []resolution.TypeRef,
	omitted set.Set[string],
) {
	if len(extends) < 2 {
		return
	}
	inheritedFrom := make(map[string]string)
	for _, ext := range extends {
		parent, _, ok := resolution.Dealias(ext, c.table)
		if !ok {
			continue
		}
		if _, isStruct := parent.Form.(resolution.StructForm); !isStruct {
			continue
		}
		for _, f := range resolution.UnifiedFields(parent, c.table) {
			if omitted.Contains(f.Name) {
				continue
			}
			if first, seen := inheritedFrom[f.Name]; seen {
				c.report(diagnostics.Errorf(
					nil,
					"%s inherits field %q from both %s and %s",
					subject,
					f.Name,
					first,
					parent.Name,
				))
				continue
			}
			inheritedFrom[f.Name] = parent.Name
		}
	}
}

// validateActionExtends checks that every action's extends clause names a struct type,
// mirroring validateExtends. A generic parent must be supplied with enough type
// arguments to bind its required parameters.
func validateActionExtends(c *analysisCtx, typ resolution.Type) {
	for _, action := range typ.Actions() {
		for i, declared := range action.Extends {
			parent, ext, ok := resolution.Dealias(declared, c.table)
			if !ok {
				d := diagnostics.Errorf(nil,
					"action %s extends unresolved type at position %d: %s",
					action.Name, i+1, declared.Name)
				c.report(d)
				continue
			}
			parentForm, ok := parent.Form.(resolution.StructForm)
			if !ok {
				d := diagnostics.Errorf(nil,
					"action %s extends non-struct type at position %d: %s",
					action.Name, i+1, parent.Name)
				c.report(d)
				continue
			}
			requiredParams := 0
			for _, tp := range parentForm.TypeParams {
				if tp.Default == nil && !tp.Optional {
					requiredParams++
				}
			}
			if len(ext.TypeArgs) < requiredParams {
				d := diagnostics.Errorf(
					nil,
					"action %s extends %s but provides %d type arguments (need at least %d)",
					action.Name,
					parent.Name,
					len(ext.TypeArgs),
					requiredParams,
				)
				c.report(d)
			}
		}
		reportInheritedFieldConflicts(c, "action "+action.Name, action.Extends, nil)
	}
}

// validateActionAliases checks that every action alias names a struct with no type
// parameters, and that no two actions of typ alias the same struct, which a C++
// std::variant cannot hold twice.
func validateActionAliases(c *analysisCtx, typ resolution.Type) {
	aliased := make(map[string]string)
	for _, action := range typ.Actions() {
		if !action.IsAlias() {
			continue
		}
		target, _, ok := resolution.Dealias(action.Alias, c.table)
		form, isStruct := target.Form.(resolution.StructForm)
		if !ok || !isStruct {
			c.report(diagnostics.Errorf(
				nil,
				"action %s of %s must alias a struct, got %s",
				action.Name,
				typ.Name,
				action.Alias.Name,
			))
			continue
		}
		if len(form.TypeParams) > 0 {
			c.report(diagnostics.Errorf(
				nil,
				"action %s of %s cannot alias generic struct %s, because an alias "+
					"takes no type arguments",
				action.Name,
				typ.Name,
				target.QualifiedName,
			))
			continue
		}
		key := target.QualifiedName
		if first, dup := aliased[key]; dup {
			c.report(diagnostics.Errorf(
				nil,
				"actions %s and %s of %s both alias %s; give each action its own "+
					"struct",
				first,
				action.Name,
				typ.Name,
				key,
			))
			continue
		}
		aliased[key] = action.Name
	}
}

// finalizeActions flattens each action's extends clause, prepending the inherited
// struct fields to the action's own fields, and gives each action alias without a doc
// the doc of its struct. After this pass code generators consume Action.Fields and
// Domains unchanged.
func finalizeActions(c *analysisCtx) {
	for _, typ := range c.table.Types {
		if !c.owns(typ) {
			continue
		}
		// The slice shares its array with the table, so each update lands in place.
		actions := typ.Actions()
		for ai := range actions {
			if actions[ai].IsAlias() {
				if _, own := actions[ai].Domains["doc"]; own {
					continue
				}
				target, _, _ := resolution.Dealias(actions[ai].Alias, c.table)
				if d, ok := target.Domains["doc"]; ok {
					actions[ai].Domains["doc"] = d
				}
			} else if len(actions[ai].Extends) > 0 {
				own := len(actions[ai].Fields)
				actions[ai].Fields = unifyActionFields(c, actions[ai])
				actions[ai].Inherited = len(actions[ai].Fields) - own
			}
		}
	}
}

// unifyActionFields returns the action's payload fields with inherited struct fields
// prepended. Parents are walked left-to-right (first wins on a name conflict between
// parents) and an action's own field overrides any inherited field of the same name,
// keeping its declared position.
func unifyActionFields(c *analysisCtx, action resolution.Action) []resolution.Field {
	own := make(set.Set[string])
	for _, f := range action.Fields {
		own.Add(f.Name)
	}
	seen := make(set.Set[string])
	var inherited []resolution.Field
	for _, declared := range action.Extends {
		parent, ext, ok := resolution.Dealias(declared, c.table)
		if !ok {
			continue
		}
		parentForm, ok := parent.Form.(resolution.StructForm)
		if !ok {
			continue
		}
		typeArgMap := resolution.TypeArgMap(parentForm.TypeParams, ext.TypeArgs)
		for _, pf := range resolution.UnifiedFields(parent, c.table) {
			if own.Contains(pf.Name) || seen.Contains(pf.Name) {
				continue
			}
			seen.Add(pf.Name)
			pf.Type = resolution.SubstituteTypeRef(pf.Type, typeArgMap)
			inherited = append(inherited, pf)
		}
	}
	if len(inherited) == 0 {
		return action.Fields
	}
	return append(inherited, action.Fields...)
}

func validateTypeParams(c *analysisCtx, typ resolution.Type) {
	var omittable string
	for _, tp := range resolution.TypeParams(typ.Form) {
		if tp.Default != nil || tp.Optional {
			omittable = tp.Name
		} else if omittable != "" {
			c.report(diagnostics.Errorf(
				nil,
				"required type parameter %s of %s cannot follow optional or defaulted type parameter %s",
				tp.Name,
				typ.Name,
				omittable,
			))
		}
		if tp.Constraint == nil {
			continue
		}
		if tp.Constraint.Name != "numeric" {
			continue
		}
		if tp.Default == nil {
			d := diagnostics.Errorf(
				nil,
				"type parameter %s of %s constrained by 'numeric' requires a default (e.g. = float64); the constraint cannot be expressed concretely in Go, C++, Python, or Proto",
				tp.Name,
				typ.Name,
			)
			c.report(d)
			continue
		}
		if !resolution.IsNumberPrimitive(tp.Default.Name) {
			d := diagnostics.Errorf(
				nil,
				"type parameter %s of %s constrained by 'numeric' has non-numeric default %q; default must be a number primitive (int*, uint*, float32, float64)",
				tp.Name,
				typ.Name,
				tp.Default.Name,
			)
			c.report(d)
		}
	}
}

// ruleCtx returns the parser rule a type or variant was collected from, or nil when
// the AST is not one.
func ruleCtx(ast any) antlr.ParserRuleContext {
	if ctx, ok := ast.(antlr.ParserRuleContext); ok {
		return ctx
	}
	return nil
}

// validateUnionEnum checks the enum a union borrows as its discriminator: it must
// resolve to a string enum whose members are exactly the union's variant names.
func validateUnionEnum(c *analysisCtx, typ resolution.Type, form resolution.UnionForm) {
	if !form.BorrowsEnum() {
		return
	}
	enumType, _, ok := resolution.Dealias(form.Enum, c.table)
	if !ok {
		c.report(diagnostics.Errorf(ruleCtx(typ.AST),
			"union %s borrows unresolved type %s as its discriminator",
			typ.Name, form.Enum.Name))
		return
	}
	enumForm, isEnum := enumType.Form.(resolution.EnumForm)
	if !isEnum {
		c.report(diagnostics.Errorf(ruleCtx(typ.AST),
			"union %s borrows %s as its discriminator, which is not an enum",
			typ.Name, enumType.Name))
		return
	}
	if enumForm.IsIntEnum {
		c.report(diagnostics.Errorf(
			ruleCtx(typ.AST),
			"union %s borrows int enum %s as its discriminator; the discriminator is a string",
			typ.Name,
			enumType.Name,
		))
		return
	}
	if resolution.DropsUnknown(enumType) {
		c.report(diagnostics.Errorf(ruleCtx(typ.AST),
			"union %s borrows enum %s, which has @unknown drop; a reader cannot drop "+
				"the discriminator of a variant", typ.Name, enumType.Name))
		return
	}
	if _, removes := enumType.Domains["removed"]; removes {
		c.report(diagnostics.Errorf(ruleCtx(typ.AST),
			"union %s borrows enum %s, which has @removed; stored values of the "+
				"removed variant would not decode, so mint a new version instead",
			typ.Name, enumType.Name))
		return
	}
	members := set.New[string]()
	for _, v := range enumForm.Values {
		members.Add(v.StringValue())
	}
	variants := set.New[string]()
	for _, v := range form.Variants {
		variants.Add(v.Name)
		if !members.Contains(v.Name) {
			c.report(diagnostics.Errorf(ruleCtx(v.AST),
				"union %s declares variant %q, which enum %s has no member for",
				typ.Name, v.Name, enumType.Name))
		}
	}
	for _, v := range enumForm.Values {
		if !variants.Contains(v.StringValue()) {
			c.report(diagnostics.Errorf(ruleCtx(typ.AST),
				"enum %s member %q has no variant in union %s",
				enumType.Name, v.StringValue(), typ.Name))
		}
	}
}

// validateEnumValues reports two members of an enum that share a value.
func validateEnumValues(c *analysisCtx, typ resolution.Type) {
	form, ok := typ.Form.(resolution.EnumForm)
	if !ok {
		return
	}
	byValue := make(map[any]string, len(form.Values))
	for _, v := range form.Values {
		// A member with no value is reported where it is collected.
		if v.Value == nil {
			continue
		}
		if other, dup := byValue[v.Value]; dup {
			value := strconv.Quote(v.StringValue())
			if form.IsIntEnum {
				value = strconv.FormatInt(v.IntValue(), 10)
			}
			c.report(diagnostics.Errorf(
				ruleCtx(typ.AST),
				"enum %s members %s and %s have the same value %s",
				typ.Name, other, v.Name, value,
			))
			continue
		}
		byValue[v.Value] = v.Name
	}
}

// validateRemovedMembers checks the `@removed` expressions of typ. Only an enum can
// remove a member. Each names a member the enum no longer declares and the keys of the
// Core migrations that delete its stored values.
func validateRemovedMembers(c *analysisCtx, typ resolution.Type) {
	dom, ok := typ.Domains["removed"]
	if !ok {
		return
	}
	form, ok := typ.Form.(resolution.EnumForm)
	if !ok {
		c.report(diagnostics.Errorf(ruleCtx(typ.AST),
			"%s has @removed, but only an enum can remove a member", typ.Name))
		return
	}
	for _, expr := range dom.Expressions {
		if slices.ContainsFunc(form.Values, func(v resolution.EnumValue) bool {
			return v.Name == expr.Name
		}) {
			c.report(diagnostics.Errorf(
				ruleCtx(typ.AST),
				"enum %s removes member %s, but still declares it",
				typ.Name, expr.Name,
			))
		}
		if len(expr.Values) == 0 || slices.ContainsFunc(
			expr.Values,
			func(v resolution.ExpressionValue) bool {
				return v.Kind != resolution.ValueKindString || v.StringValue == ""
			},
		) {
			c.report(diagnostics.Errorf(ruleCtx(typ.AST),
				"enum %s removes member %s, but names no migration key that deletes "+
					"its stored values", typ.Name, expr.Name))
		}
	}
}

// validateUnknownDrop checks the `@unknown` domain of typ: only a string enum can
// carry it, and its one expression is a bare drop.
func validateUnknownDrop(c *analysisCtx, typ resolution.Type) {
	dom, ok := typ.Domains["unknown"]
	if !ok {
		return
	}
	form, isEnum := typ.Form.(resolution.EnumForm)
	if !isEnum || form.IsIntEnum {
		c.report(diagnostics.Errorf(ruleCtx(typ.AST),
			"%s has @unknown, but only a string enum can drop unknown values",
			typ.Name))
		return
	}
	if len(dom.Expressions) != 1 || dom.Expressions[0].Name != "drop" ||
		len(dom.Expressions[0].Values) != 0 {
		c.report(diagnostics.Errorf(ruleCtx(typ.AST),
			"enum %s has @unknown, whose one form is @unknown drop", typ.Name))
	}
}

// validateUnknownDropFields refuses a field of typ that holds an enum with
// `@unknown drop` anywhere but as the element of the field's own `T[]` list, and a
// base or union variant that holds one. A reader drops an unknown value from a list,
// but a single value or a map key has nothing to drop to.
func validateUnknownDropFields(c *analysisCtx, typ resolution.Type) {
	var bases, variants []resolution.TypeRef
	var fields []resolution.Field
	switch form := typ.Form.(type) {
	case resolution.StructForm:
		bases, fields = form.Extends, form.Fields
	case resolution.UnionForm:
		bases = form.Extends
		for _, v := range form.Variants {
			variants = append(variants, v.Type)
		}
	default:
		return
	}
	for _, ref := range append(bases, variants...) {
		if enum, ok := reachUnknownDrop(ref, c.table, make(set.Set[string])); ok {
			c.report(diagnostics.Errorf(ruleCtx(typ.AST),
				"%s takes its shape from a type that holds enum %s, which has "+
					"@unknown drop; only a list %s[] can hold it",
				typ.Name, enum.Name, enum.Name))
		}
	}
	for _, f := range fields {
		if typ.Filter != nil && filterOperatorOverEnum(f.Type, c.table) {
			continue
		}
		if enum, ok := resolution.DropUnknownElem(f.Type, c.table); ok {
			if len(f.Domains["validate"].Expressions) > 0 {
				c.report(diagnostics.Errorf(ruleCtx(f.AST),
					"field %s of %s is a list of enum %s, which has @unknown drop; "+
						"it cannot have @validate rules, since a reader can drop "+
						"elements", f.Name, typ.Name, enum.Name))
			}
			continue
		}
		enum, ok := reachUnknownDrop(f.Type, c.table, make(set.Set[string]))
		if !ok {
			continue
		}
		c.report(diagnostics.Errorf(ruleCtx(f.AST),
			"field %s of %s holds enum %s, which has @unknown drop; only a list "+
				"%s[] can hold it", f.Name, typ.Name, enum.Name, enum.Name))
	}
}

// filterOperatorOverEnum reports whether ref is a filter operator over an enum with
// `@unknown drop`. An operator holds query values, and a reader matches an unknown
// value against nothing, so it needs no drop.
func filterOperatorOverEnum(ref resolution.TypeRef, table *resolution.Table) bool {
	if !strings.HasPrefix(ref.Name, resolution.FilterNamespace+".") ||
		len(ref.TypeArgs) != 1 {
		return false
	}
	enum, _, ok := resolution.Dealias(ref.TypeArgs[0], table)
	return ok && resolution.DropsUnknown(enum)
}

// reachUnknownDrop returns the enum with `@unknown drop` that ref holds, through its
// type arguments, aliases, and distinct types. It does not walk the fields of a
// struct, since the analyzer checks each struct on its own.
func reachUnknownDrop(
	ref resolution.TypeRef,
	table *resolution.Table,
	visited set.Set[string],
) (resolution.Type, bool) {
	for _, arg := range ref.TypeArgs {
		if enum, ok := reachUnknownDrop(arg, table, visited); ok {
			return enum, true
		}
	}
	if ref.IsTypeParam() {
		return resolution.Type{}, false
	}
	resolved, ok := ref.Resolve(table)
	if !ok || visited.Contains(resolved.QualifiedName) {
		return resolution.Type{}, false
	}
	if resolution.DropsUnknown(resolved) {
		return resolved, true
	}
	visited.Add(resolved.QualifiedName)
	switch form := resolved.Form.(type) {
	case resolution.AliasForm:
		target := resolution.SubstituteTypeRef(
			form.Target,
			resolution.TypeArgMap(form.TypeParams, ref.TypeArgs),
		)
		return reachUnknownDrop(target, table, visited)
	case resolution.DistinctForm:
		return reachUnknownDrop(form.Base, table, visited)
	}
	return resolution.Type{}, false
}

// validateImexRemovedReach refuses an `@go imex` type that reaches an enum with
// `@removed` through an exported field. An export file that an earlier release wrote
// can hold the removed member, and no Core migration rewrites a file. A type marked
// `@go imex schema` passes: its schema states only the files of today, and its service
// reads the older ones.
func validateImexRemovedReach(c *analysisCtx, typ resolution.Type) {
	dom, ok := typ.Domains["go"]
	if !ok {
		return
	}
	expr, ok := dom.Expressions.Find("imex")
	if !ok || len(expr.Values) == 1 && expr.Values[0].IdentValue == "schema" {
		return
	}
	visited := make(set.Set[string])
	var walk func(ref resolution.TypeRef) string
	walk = func(ref resolution.TypeRef) string {
		for _, arg := range ref.TypeArgs {
			if name := walk(arg); name != "" {
				return name
			}
		}
		t, _, ok := resolution.Dealias(ref, c.table)
		if !ok || visited.Contains(t.QualifiedName) {
			return ""
		}
		visited.Add(t.QualifiedName)
		if _, removes := t.Domains["removed"]; removes {
			return t.QualifiedName
		}
		for _, r := range storedRefs(t) {
			if name := walk(r); name != "" {
				return name
			}
		}
		return ""
	}
	if name := walk(resolution.TypeRef{Name: typ.QualifiedName}); name != "" {
		c.report(diagnostics.Errorf(ruleCtx(typ.AST),
			"%s has @go imex and reaches enum %s, which has @removed; an export file "+
				"can hold the removed member, so mint a new version instead",
			typ.Name, name))
	}
}

// storedRefs returns the types that t's stored bytes reference directly.
func storedRefs(t resolution.Type) []resolution.TypeRef {
	var refs []resolution.TypeRef
	switch form := t.Form.(type) {
	case resolution.StructForm:
		for _, f := range form.Fields {
			// The Core never stores an omit field, so no export holds one.
			if m, ok := f.Domains["go"].Expressions.Find("marshal"); ok &&
				len(m.Values) == 1 && m.Values[0].IdentValue == "omit" {
				continue
			}
			refs = append(refs, f.Type)
		}
		refs = append(refs, form.Extends...)
	case resolution.UnionForm:
		for _, v := range form.Variants {
			refs = append(refs, v.Type)
		}
		refs = append(refs, form.Extends...)
	case resolution.DistinctForm:
		refs = append(refs, form.Base)
	}
	return refs
}

// validateUnion checks the structural constraints on a discriminated union:
//
//   - At least one variant is declared.
//   - Variant names (the JSON discriminator string values) are unique.
//   - Each Extends target resolves to a struct type.
//   - No two base structs contribute the same field name.
//   - Each variant references a struct type.
//   - Neither the base structs nor the variant structs redeclare the
//     discriminator field; the union declaration owns it exclusively.
//
// Generic variant/base types are permitted but not yet type-checked: an open question
// for a follow-up that introduces unions parameterized by a type argument applied to
// every variant.
func validateUnion(c *analysisCtx, typ resolution.Type) {
	form, ok := typ.Form.(resolution.UnionForm)
	if !ok {
		return
	}

	if len(form.Variants) == 0 {
		d := diagnostics.Errorf(nil, "union %s has no variants", typ.Name)
		c.report(d)
		return
	}

	validateUnionEnum(c, typ, form)
	validateVariantValues(c, typ, form)
	baseFields := unionBaseFields(c, typ, form)
	reportInheritedFieldConflicts(c, "union "+typ.Name, form.Extends, nil)

	if _, ok := baseFields[form.Discriminator]; ok {
		d := diagnostics.Errorf(
			nil,
			"union %s base struct declares the discriminator field %q, which is owned by the union",
			typ.Name,
			form.Discriminator,
		)
		c.report(d)
	}

	if _, ok := baseFields["variant"]; ok {
		d := diagnostics.Errorf(
			nil,
			"union %s base struct declares a field named \"variant\", which is reserved for the union's generated protobuf oneof",
			typ.Name,
		)
		c.report(d)
	}

	for _, variant := range form.Variants {
		validateVariant(c, typ, form, variant, baseFields)
	}
}

// validateVariantValues checks that no union variant value repeats or collides with the
// discriminator field name.
func validateVariantValues(
	c *analysisCtx,
	typ resolution.Type,
	form resolution.UnionForm,
) {
	seenValues := set.New[string]()
	for _, variant := range form.Variants {
		if variant.Name == form.Discriminator {
			d := diagnostics.Errorf(
				nil,
				"union %s declares a variant value %q that collides with the discriminator field name; the generated per-variant and discriminator type names would clash",
				typ.Name,
				variant.Name,
			)
			c.report(d)
		}
		if seenValues.Contains(variant.Name) {
			d := diagnostics.Errorf(nil,
				"union %s declares duplicate variant value %q",
				typ.Name, variant.Name)
			c.report(d)
		}
		seenValues.Add(variant.Name)
	}
}

// unionBaseFields returns the fields that a union's base structs contribute, keyed by
// name, reporting each base that does not resolve to a struct. The first base wins a
// name collision.
func unionBaseFields(
	c *analysisCtx, typ resolution.Type, form resolution.UnionForm,
) map[string]resolution.Field {
	baseFields := make(map[string]resolution.Field)
	for i, baseRef := range form.Extends {
		base, _, ok := resolution.Dealias(baseRef, c.table)
		if !ok {
			d := diagnostics.Errorf(nil,
				"union %s extends unresolved type at position %d: %s",
				typ.Name, i+1, baseRef.Name)
			c.report(d)
			continue
		}
		if _, isStruct := base.Form.(resolution.StructForm); !isStruct {
			d := diagnostics.Errorf(nil,
				"union %s extends non-struct type at position %d: %s",
				typ.Name, i+1, base.Name)
			c.report(d)
			continue
		}
		for _, f := range resolution.UnifiedFields(base, c.table) {
			if _, seen := baseFields[f.Name]; !seen {
				baseFields[f.Name] = f
			}
		}
	}
	return baseFields
}

// validateVariant checks that a union variant's generated type name is free and that
// its payload is a struct that leaves the discriminator field to the union.
func validateVariant(
	c *analysisCtx,
	typ resolution.Type,
	form resolution.UnionForm,
	variant resolution.UnionVariant,
	baseFields map[string]resolution.Field,
) {
	derived := casing.VariantTypeName(typ.Name, variant.Name)
	if existing, exists := c.table.Get(c.namespace + "." + derived); exists &&
		existing.QualifiedName != typ.QualifiedName {
		d := diagnostics.Errorf(
			nil,
			"union %s variant %q: generated variant type name %s collides with an existing type; rename the type or inline it into the variant",
			typ.Name,
			variant.Name,
			derived,
		)
		c.report(d)
	}
	variantType, _, ok := resolution.Dealias(variant.Type, c.table)
	if !ok {
		d := diagnostics.Errorf(nil,
			"union %s variant %q references unresolved type: %s",
			typ.Name, variant.Name, variant.Type.Name)
		c.report(d)
		return
	}
	variantForm, isStruct := variantType.Form.(resolution.StructForm)
	if !isStruct {
		d := diagnostics.Errorf(nil,
			"union %s variant %q must reference a struct type, got: %s",
			typ.Name, variant.Name, variantType.QualifiedName)
		c.report(d)
		return
	}
	for _, f := range resolution.UnifiedFields(variantType, c.table) {
		if conflictsWithBase(f, variant, variantForm, baseFields) {
			c.report(diagnostics.Errorf(
				ruleCtx(variant.AST),
				"union %s variant %q (%s) declares field %q, which a base of the "+
					"union also declares",
				typ.Name,
				variant.Name,
				variantType.QualifiedName,
				f.Name,
			))
		}
		if f.Name == form.Discriminator {
			d := diagnostics.Errorf(
				nil,
				"union %s variant %q (%s) declares the discriminator field %q, which is owned by the union",
				typ.Name,
				variant.Name,
				variantType.QualifiedName,
				form.Discriminator,
			)
			c.report(d)
			break
		}
	}
	validateVariantOmissions(c, typ, form, variant, variantType, baseFields)
}

// conflictsWithBase reports whether field f of a variant reaches the variant from a
// different declaration than the union base field of the same name. An inline variant
// overrides a base field it declares itself.
func conflictsWithBase(
	f resolution.Field,
	variant resolution.UnionVariant,
	variantForm resolution.StructForm,
	baseFields map[string]resolution.Field,
) bool {
	base, ok := baseFields[f.Name]
	if !ok {
		return false
	}
	if _, declared := variantForm.Field(f.Name); declared {
		return !variant.Inline
	}
	return f.AST != base.AST
}

// validateVariantOmissions checks that every field a variant drops with `-name` is
// one it actually inherits, from the union's bases or the variant's own extends.
func validateVariantOmissions(
	c *analysisCtx,
	typ resolution.Type,
	form resolution.UnionForm,
	variant resolution.UnionVariant,
	variantType resolution.Type,
	baseFields map[string]resolution.Field,
) {
	variantForm, ok := variantType.Form.(resolution.StructForm)
	if !ok || len(variantForm.OmittedFields) == 0 {
		return
	}
	inherited := set.New(lo.Keys(baseFields)...)
	for _, ext := range variantForm.Extends {
		parent, _, ok := resolution.Dealias(ext, c.table)
		if !ok {
			continue
		}
		for _, f := range resolution.UnifiedFields(parent, c.table) {
			inherited.Add(f.Name)
		}
	}
	for _, omitted := range variantForm.OmittedFields {
		if omitted == form.Discriminator {
			c.report(diagnostics.Errorf(
				nil,
				"union %s variant %q: cannot omit the discriminator field %q, which is owned by the union",
				typ.Name,
				variant.Name,
				form.Discriminator,
			))
			continue
		}
		if inherited.Contains(omitted) {
			continue
		}
		c.report(diagnostics.Errorf(
			nil,
			"union %s variant %q: cannot omit field %q, which the variant does not inherit",
			typ.Name,
			variant.Name,
			omitted,
		))
	}
}

// reportCircularInheritance reports each struct of the file whose extends chain reaches
// a cycle. It returns whether any struct in the table does, imported ones included,
// since passes that read inherited fields would recurse without bound.
func reportCircularInheritance(c *analysisCtx) bool {
	var found bool
	for _, typ := range c.table.Types {
		form, ok := typ.Form.(resolution.StructForm)
		if !ok || !hasCircularInheritance(typ, c.table, set.New[string]()) {
			continue
		}
		found = true
		if !c.owns(typ) {
			continue
		}
		if slices.ContainsFunc(form.Extends, func(ref resolution.TypeRef) bool {
			base, _, ok := resolution.Dealias(ref, c.table)
			return ok && base.QualifiedName == typ.QualifiedName
		}) {
			c.report(diagnostics.Errorf(
				nil, "struct %s cannot extend itself", typ.Name,
			))
			continue
		}
		c.report(diagnostics.Errorf(
			nil, "circular inheritance detected: struct %s", typ.Name,
		))
	}
	return found
}

func hasCircularInheritance(
	typ resolution.Type,
	table *resolution.Table,
	visited set.Set[string],
) bool {
	if visited.Contains(typ.QualifiedName) {
		return true
	}
	form, ok := typ.Form.(resolution.StructForm)
	if !ok || len(form.Extends) == 0 {
		return false
	}
	visited.Add(typ.QualifiedName)
	for _, extendsRef := range form.Extends {
		parent, _, ok := resolution.Dealias(extendsRef, table)
		if !ok {
			continue
		}
		if hasCircularInheritance(parent, table, visited.Copy()) {
			return true
		}
	}
	return false
}

// dedent removes leading indentation from a multi-line string. It finds the minimum
// indentation (ignoring empty lines) and removes that amount from each line.
// Leading/trailing empty lines are also trimmed.
func dedent(s string) string {
	lines := strings.Split(s, "\n")

	minIndent := -1
	for _, line := range lines {
		if len(strings.TrimSpace(line)) == 0 {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		if minIndent < 0 || indent < minIndent {
			minIndent = indent
		}
	}

	if minIndent <= 0 {
		return strings.TrimSpace(s)
	}

	var result []string
	for _, line := range lines {
		switch {
		case len(strings.TrimSpace(line)) == 0:
			result = append(result, "")
		case len(line) >= minIndent:
			result = append(result, line[minIndent:])
		default:
			result = append(result, line)
		}
	}

	start, end := 0, len(result)
	for start < end && strings.TrimSpace(result[start]) == "" {
		start++
	}
	for end > start && strings.TrimSpace(result[end-1]) == "" {
		end--
	}
	if start >= end {
		return ""
	}
	return strings.Join(result[start:end], "\n")
}
