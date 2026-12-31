// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package types is the Oracle plugin that generates Python Pydantic models and enums
// from schemas.
package types

import (
	"bytes"
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"text/template"

	"github.com/samber/lo"
	"github.com/synnaxlabs/oracle/domain/doc"
	"github.com/synnaxlabs/oracle/domain/key"
	"github.com/synnaxlabs/oracle/domain/omit"
	"github.com/synnaxlabs/oracle/domain/resource"
	"github.com/synnaxlabs/oracle/domain/sensitive"
	"github.com/synnaxlabs/oracle/domain/validation"
	"github.com/synnaxlabs/oracle/internal/casing"
	"github.com/synnaxlabs/oracle/plugin"
	"github.com/synnaxlabs/oracle/plugin/domain"
	"github.com/synnaxlabs/oracle/plugin/enum"
	"github.com/synnaxlabs/oracle/plugin/framework"
	"github.com/synnaxlabs/oracle/plugin/internal/literal"
	"github.com/synnaxlabs/oracle/plugin/internal/telem"
	"github.com/synnaxlabs/oracle/plugin/output"
	"github.com/synnaxlabs/oracle/plugin/py/keywords"
	pyprimitives "github.com/synnaxlabs/oracle/plugin/py/primitives"
	"github.com/synnaxlabs/oracle/plugin/resolver"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// primitiveMapper is the Python-specific primitive type mapper.
var primitiveMapper = pyprimitives.Mapper()

type Plugin struct{ Options Options }

type Options struct{ FilenamePattern string }

func DefaultOptions() Options {
	return Options{FilenamePattern: "types_gen.py"}
}

func New(opts Options) *Plugin { return &Plugin{Options: opts} }

func (p *Plugin) Name() string { return "py/types" }

func (p *Plugin) Domains() []string { return nil }

func (p *Plugin) Requires() []string { return nil }

func (p *Plugin) Generate(req *plugin.Request) (*plugin.Response, error) {
	req = req.OmitFields("py")
	gen := &framework.Generator{
		Domain:          "py",
		FilePattern:     p.Options.FilenamePattern,
		FileGenerator:   &pyFileGenerator{filenamePattern: p.Options.FilenamePattern},
		MergeByName:     true,
		CollectTypeDefs: true,
		CollectEnums:    true,
		CollectUnions:   true,
	}
	return gen.Generate(req)
}

// pyFileGenerator implements framework.FileGenerator for Python code generation.
type pyFileGenerator struct{ filenamePattern string }

func (g *pyFileGenerator) GenerateFile(ctx *framework.GenerateContext) (string, error) {
	content, err := generatePyFile(
		ctx.Namespace,
		ctx.OutputPath,
		g.filenamePattern,
		ctx.Structs,
		ctx.Enums,
		ctx.TypeDefs,
		ctx.Unions,
		ctx.Table,
	)
	if err != nil {
		return "", err
	}
	return string(content), nil
}

func generatePyFile(
	namespace string,
	outputPath string,
	filenamePattern string,
	structs []resolution.Type,
	enums []resolution.Type,
	typeDefs []resolution.Type,
	unions []resolution.Type,
	table *resolution.Table,
) ([]byte, error) {
	data := &templateData{
		Namespace:       namespace,
		OutputPath:      outputPath,
		table:           table,
		GeneratedModule: strings.TrimSuffix(filenamePattern, ".py"),
		Structs:         make([]structData, 0, len(structs)),
		Enums:           make([]enumData, 0, len(enums)),
		TypeDefs:        make([]typeDefData, 0, len(typeDefs)),
		SortedDecls:     make([]sortedDeclData, 0),
		imports:         newImportManager(),

		missingIncludes: make(set.Set[string]),
	}
	if len(structs) > 0 {
		data.imports.addPydantic("BaseModel")
	}
	for _, typ := range slices.Concat(structs, enums, typeDefs, unions) {
		if getPyName(typ) == "Field" {
			data.imports.field = "PydanticField"
		}
	}
	setResource(table, data)
	reserveNames(structs, enums, typeDefs, unions, table, data)

	// A TypeAlias assignment evaluates its right-hand side eagerly, so an alias
	// whose target names a type defined in the SAME file (e.g. Nodes = list[Node])
	// must be emitted after that type or list[Node] raises NameError at import.
	// Those are collected into trailingTypeDefs and emitted after every struct and
	// union. Aliases that only reference primitives or imported (cross-namespace)
	// types have no same-file forward-reference hazard and keep their existing
	// position: distinct primitive aliases (e.g. Key = uuid) up-front, other
	// aliases topologically sorted with structs.
	aliasTypeDefs, trailingTypeDefs, err := partitionTypeDefs(typeDefs, table, data)
	if err != nil {
		return nil, err
	}

	for _, e := range enums {
		data.Enums = append(data.Enums, processEnum(e, data))
	}

	// Hazard-free aliases sort up-front with structs and unions, preserving their
	// existing positions. Same-file-referencing aliases are appended last so that
	// when a reference cycle forces the topological sort to fall back to input
	// order, those eagerly-evaluated list[...] / dict[...] assignments land after
	// the classes they name. For acyclic aliases the sort still positions them by
	// dependency (e.g. Functions before IR), so the trailing input order only
	// matters inside a cycle. Any forward reference that remains is resolved by the
	// model_rebuild() calls emitted at the end of the file.
	combinedTypes := slices.Concat(
		aliasTypeDefs,
		structs,
		unions,
		trailingTypeDefs,
	)
	sortedTypes := table.TopologicalSort(combinedTypes)
	if err = addSortedDecls(sortedTypes, table, data); err != nil {
		return nil, err
	}
	return data.render()
}

// addSortedDecls appends the declarations of sortedTypes to data in order.
func addSortedDecls(
	sortedTypes []resolution.Type,
	table *resolution.Table,
	data *templateData,
) error {
	typePos := make(map[string]int, len(sortedTypes))
	for i, typ := range sortedTypes {
		typePos[typ.QualifiedName] = i
	}

	for i, typ := range sortedTypes {
		switch typ.Form.(type) {
		case resolution.AliasForm, resolution.DistinctForm:
			tdd, err := processTypeDef(typ, table, data)
			if err != nil {
				return err
			}
			data.SortedDecls = append(data.SortedDecls, sortedDeclData{
				IsTypeDef: true,
				TypeDef:   tdd,
			})
		case resolution.StructForm:
			sd, err := processStructDecl(typ, table, data)
			if err != nil {
				return err
			}
			data.SortedDecls = append(data.SortedDecls, sortedDeclData{
				IsStruct: true,
				Struct:   sd,
			})
			// A struct that names a same-file type defined at or after its own
			// position (a self-reference or a cycle) leaves a forward reference
			// pydantic cannot resolve until the file finishes loading, so emit a
			// trailing model_rebuild() for it.
			if structHasForwardRef(typ, i, typePos, table) {
				data.RebuildModels = append(data.RebuildModels, sd.PyName)
			}
		case resolution.UnionForm:
			u := processUnion(typ, table, data)
			data.SortedDecls = append(data.SortedDecls, sortedDeclData{
				IsUnion: true,
				Union:   u,
			})
		}
	}
	return nil
}

// render executes the file template over d.
func (d *templateData) render() ([]byte, error) {
	var buf bytes.Buffer
	if err := fileTemplate.Execute(&buf, d); err != nil {
		return nil, err
	}
	if err := d.missingIncludesErr(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// setResource sets the resource of data from the structs and unions in its output path.
func setResource(table *resolution.Table, data *templateData) {
	inOutput := func(typ resolution.Type, _ int) bool {
		return output.GetPath(typ, "py") == data.OutputPath
	}
	allStructs := lo.Filter(table.StructTypes(), inOutput)
	allRawKeyFields := key.Collect(allStructs, table, nil)
	data.Resource = extractResource(
		slices.Concat(allStructs, lo.Filter(table.UnionTypes(), inOutput)),
		allRawKeyFields,
		nil,
		table,
	)
	if data.Resource != nil {
		data.imports.addResource("ID")
	}
}

// reserveNames reserves the declared, field, and TypeVar names of the file, so a
// module import that one would shadow takes an alias.
func reserveNames(
	structs []resolution.Type,
	enums []resolution.Type,
	typeDefs []resolution.Type,
	unions []resolution.Type,
	table *resolution.Table,
	data *templateData,
) {
	for _, typ := range slices.Concat(structs, enums, typeDefs, unions) {
		data.imports.reserve(getPyName(typ))
	}
	for _, typ := range slices.Concat(structs, typeDefs) {
		for _, tp := range resolution.NonDefaultedTypeParams(
			resolution.TypeParams(typ.Form),
		) {
			data.imports.reserve(tp.Name)
		}
	}
	for _, s := range structs {
		if form, ok := s.Form.(resolution.StructForm); ok {
			reserveFieldNames(form.Fields, data)
		}
		// Unified fields include the inherited ones.
		reserveFieldNames(resolution.UnifiedFields(s, table), data)
	}
	for _, u := range unions {
		form := resolution.MustForm[resolution.UnionForm](u)
		for _, v := range form.Variants {
			_, declared := resolver.VariantBases(form, v, "py", table)
			reserveFieldNames(declared, data)
			if payload, ok := v.Type.Resolve(table); ok {
				reserveFieldNames(resolution.UnifiedFields(payload, table), data)
			}
		}
	}
}

func reserveFieldNames(fields []resolution.Field, data *templateData) {
	for _, field := range fields {
		data.imports.reserve(fieldName(field.Name))
	}
}

// partitionTypeDefs adds each type definition that no other declaration needs to
// order against to data.TypeDefs. It returns the aliases that reference no same-file
// type and the definitions that do.
func partitionTypeDefs(
	typeDefs []resolution.Type,
	table *resolution.Table,
	data *templateData,
) ([]resolution.Type, []resolution.Type, error) {
	var aliasTypeDefs, trailingTypeDefs []resolution.Type
	for _, td := range typeDefs {
		_, isAlias := td.Form.(resolution.AliasForm)
		switch {
		case typeDefRefsSameNamespaceType(td, table):
			trailingTypeDefs = append(trailingTypeDefs, td)
		case isAlias:
			aliasTypeDefs = append(aliasTypeDefs, td)
		default:
			tdd, err := processTypeDef(td, table, data)
			if err != nil {
				return nil, nil, err
			}
			data.TypeDefs = append(data.TypeDefs, tdd)
		}
	}
	return aliasTypeDefs, trailingTypeDefs, nil
}

// processStructDecl processes the struct typ with its filter input, override import,
// and model config.
func processStructDecl(
	typ resolution.Type,
	table *resolution.Table,
	data *templateData,
) (structData, error) {
	sd, err := processStruct(typ, table, data)
	if err != nil {
		return structData{}, err
	}
	if err = addFilterInput(typ, &sd, table, data); err != nil {
		return structData{}, err
	}
	if !sd.Skip && !sd.IsAlias {
		setBase(typ, &sd, table, data)
		addAtMostValidators(typ, &sd, table, data)
		addLessThanValidators(typ, &sd, table, data)
		addSamplesPerReadValidator(typ, &sd, data)
	}
	// The alias keeps a field named override from shadowing the decorator in the
	// class body.
	if sd.KeyField != "" && !sd.Skip && !sd.IsAlias {
		data.imports.addTyping("override as _override")
	}
	hasAlias := lo.SomeBy(sd.Fields, func(f fieldData) bool { return f.Alias != "" })
	protected := lo.SomeBy(sd.Fields, func(f fieldData) bool {
		return keywords.Protected(f.Name)
	})
	sd.ModelConfig = modelConfig(
		hasAlias,
		resolution.InFilterRequest(typ, table),
		protected,
	)
	if sd.ModelConfig != "" {
		data.imports.addPydantic("ConfigDict")
	}
	return sd, nil
}

// setBase sets the base class of a struct with no parents, and adds SensitiveModel to
// the parents of a struct that is the first in its hierarchy to contain a secret.
func setBase(
	typ resolution.Type,
	sd *structData,
	table *resolution.Table,
	data *templateData,
) {
	form := resolution.MustForm[resolution.StructForm](typ)
	hides := sensitive.InType(typ, table)
	switch {
	case !sd.HasExtends && hides:
		sd.Base = data.imports.addSensitiveModel()
	case !sd.HasExtends:
		sd.Base = "BaseModel"
	case hides && !inheritsSensitive(form.Extends, table):
		sd.ExtendsNames = slices.Insert(
			sd.ExtendsNames, 0, data.imports.addSensitiveModel(),
		)
	}
}

// inheritsSensitive reports whether the class of one of parents is a SensitiveModel. A
// type argument does not count, because a generic class does not know its arguments.
func inheritsSensitive(parents []resolution.TypeRef, table *resolution.Table) bool {
	return lo.ContainsBy(parents, func(ref resolution.TypeRef) bool {
		parent, ok := ref.Resolve(table)
		return ok && sensitive.InType(parent, table)
	})
}

// missingIncludesErr returns an error naming the hand-written types that the file
// references with no @py include module, or nil when there are none.
func (d *templateData) missingIncludesErr() error {
	if len(d.missingIncludes) == 0 {
		return nil
	}
	return errors.Wrapf(
		validate.ErrValidation,
		"types with no generated Python declaration need a @py include module: %s",
		sortedJoin(d.missingIncludes),
	)
}

func extractResource(
	types []resolution.Type,
	rawFields []key.Field,
	skip resource.SkipFunc,
	table *resolution.Table,
) *resourceData {
	data := resource.Extract(types, rawFields, skip, table)
	if data == nil {
		return nil
	}
	return &resourceData{
		TypeName:   data.TypeName,
		KeyType:    "Key",
		StructName: data.StructName,
	}
}

func processEnum(typ resolution.Type, data *templateData) enumData {
	form, ok := typ.Form.(resolution.EnumForm)
	if !ok {
		return enumData{Name: getPyName(typ)}
	}
	values := make([]enumValueData, 0, len(form.Values))
	var literalValues []string
	for _, v := range form.Values {
		values = append(values, enumValueData{
			Name:      v.Name,
			Value:     v.StringValue(),
			IntValue:  v.IntValue(),
			IsIntEnum: form.IsIntEnum,
		})
		if !form.IsIntEnum {
			literalValues = append(literalValues, fmt.Sprintf("%q", v.StringValue()))
		}
	}
	if form.IsIntEnum {
		data.imports.addEnum("IntEnum")
	} else {
		data.imports.addTyping("Literal")
	}
	return enumData{
		Name:          getPyName(typ),
		Values:        values,
		IsIntEnum:     form.IsIntEnum,
		LiteralValues: strings.Join(literalValues, ", "),
	}
}

// typeDefRefsSameNamespaceType reports whether a type alias's target references a
// type declared in the same namespace (and therefore the same generated file).
// Array and map wrappers and the type arguments of a reference are followed. Only
// these aliases carry a same-file forward-reference hazard: an eagerly-evaluated
// list[...] / dict[...] / Base[...] assignment names a class that may be defined
// later in the file. References to primitives or to imported (cross-namespace) types
// are safe.
func typeDefRefsSameNamespaceType(td resolution.Type, table *resolution.Table) bool {
	var refs func(ref resolution.TypeRef) bool
	refs = func(ref resolution.TypeRef) bool {
		if ref.Name == "Array" || ref.Name == "Map" {
			return slices.ContainsFunc(ref.TypeArgs, refs)
		}
		if ref.Name == "" || ref.IsTypeParam() || resolution.IsPrimitive(ref.Name) {
			return false
		}
		resolved, ok := table.Get(ref.Name)
		if !ok {
			resolved, ok = table.Lookup(td.Namespace, ref.Name)
		}
		if ok && outputOf(resolved, table) == outputOf(td, table) {
			return true
		}
		return slices.ContainsFunc(ref.TypeArgs, refs)
	}
	switch form := td.Form.(type) {
	case resolution.AliasForm:
		return refs(form.Target)
	case resolution.DistinctForm:
		return refs(form.Base)
	default:
		return false
	}
}

// structHasForwardRef reports whether a struct at position selfIdx references a
// type in the same namespace that is emitted at or after selfIdx (a self-reference
// or a member of a reference cycle). With deferred annotations such a reference is
// unresolved at class-definition time; pydantic resolves it once the file finishes
// loading, which requires a model_rebuild() call. References to types defined
// earlier in the file or in imported (cross-namespace) modules are already
// resolvable and need no rebuild.
func structHasForwardRef(
	typ resolution.Type,
	selfIdx int,
	typePos map[string]int,
	table *resolution.Table,
) bool {
	var refs func(ref resolution.TypeRef) bool
	refs = func(ref resolution.TypeRef) bool {
		if ref.Name == "Array" || ref.Name == "Map" {
			return slices.ContainsFunc(ref.TypeArgs, refs)
		}
		if ref.Name == "" || ref.IsTypeParam() || resolution.IsPrimitive(ref.Name) {
			return false
		}
		resolved, ok := table.Get(ref.Name)
		if !ok {
			resolved, ok = table.Lookup(typ.Namespace, ref.Name)
		}
		if slices.ContainsFunc(ref.TypeArgs, refs) {
			return true
		}
		if !ok || outputOf(resolved, table) != outputOf(typ, table) {
			return false
		}
		if pos, ok := typePos[resolved.QualifiedName]; ok && pos >= selfIdx {
			return true
		}
		// Follow a same-namespace alias target (e.g. inputs Params -> list[Param])
		// to the type it ultimately names.
		switch f := resolved.Form.(type) {
		case resolution.AliasForm:
			return refs(f.Target)
		case resolution.DistinctForm:
			return refs(f.Base)
		}
		return false
	}
	for _, field := range resolution.UnifiedFields(typ, table) {
		if refs(field.Type) {
			return true
		}
	}
	return false
}

func processTypeDef(
	typ resolution.Type,
	table *resolution.Table,
	data *templateData,
) (typeDefData, error) {
	switch form := typ.Form.(type) {
	case resolution.DistinctForm:
		data.imports.addTyping("TypeAlias")
		return typeDefData{
			Name:       getPyName(typ),
			BaseType:   typeToPython(form.Base, table, data),
			IsDistinct: false,
		}, nil
	case resolution.AliasForm:
		// For alias types, use typeRefToPythonAlias to properly handle struct
		// references with type arguments (e.g., status.Status<StatusDetails> ->
		// status.Status[StatusDetails])
		data.imports.addTyping("TypeAlias")
		if err := declareTypeVars(
			getPyName(typ),
			processTypeParams(form.TypeParams, table, data),
			data,
		); err != nil {
			return typeDefData{}, err
		}
		return typeDefData{
			Name:       getPyName(typ),
			BaseType:   typeRefToPythonAlias(form.Target, table, data),
			IsDistinct: false,
		}, nil
	default:
		data.imports.addTyping("TypeAlias")
		return typeDefData{
			Name:       getPyName(typ),
			BaseType:   "Any",
			IsDistinct: false,
		}, nil
	}
}

// processTypeParams returns the Python type parameters of params: the non-defaulted
// ones, in declared order.
func processTypeParams(
	params []resolution.TypeParam,
	table *resolution.Table,
	data *templateData,
) []typeParamData {
	return lo.Map(
		resolution.NonDefaultedTypeParams(params),
		func(tp resolution.TypeParam, _ int) typeParamData {
			return processTypeParam(tp, table, data)
		},
	)
}

// declareTypeVars declares a module-level TypeVar for each of params, which a
// declaration named owner needs because it cannot scope its own type parameters. It
// errors when another declaration in the file declares a TypeVar of the same name
// differently.
func declareTypeVars(owner string, params []typeParamData, data *templateData) error {
	for _, tpd := range params {
		tvd := typeVarData{
			Name:       tpd.Name,
			Constraint: tpd.Constraint,
			Default:    tpd.Default,
		}
		// TypeVars are module-level, so declarations in one file share them by name.
		existing, found := lo.Find(
			data.TypeVars,
			func(tv typeVarData) bool { return tv.Name == tpd.Name },
		)
		if !found {
			data.TypeVars = append(data.TypeVars, tvd)
		} else if existing != tvd {
			return errors.Newf(
				"type parameter %s of %s conflicts with another %s in the same "+
					"Python file; rename one of them",
				tpd.Name,
				owner,
				tpd.Name,
			)
		}
	}
	return nil
}

func processTypeParam(
	tp resolution.TypeParam,
	table *resolution.Table,
	data *templateData,
) typeParamData {
	tpd := typeParamData{
		Name:       tp.Name,
		IsOptional: tp.Optional,
	}
	if tp.Constraint != nil {
		tpd.Constraint = constraintToPython(*tp.Constraint, table, data)
	}
	// An omitted optional type argument means its bound, or arbitrary JSON when
	// unbounded.
	if tp.Optional {
		tpd.Default = tpd.Constraint
		if tpd.Default == "" {
			data.imports.addPydantic("JsonValue")
			tpd.Default = "JsonValue"
		}
	}
	return tpd
}

func constraintToPython(
	constraint resolution.TypeRef,
	table *resolution.Table,
	data *templateData,
) string {
	if resolution.IsConstraint(constraint.Name) {
		return ""
	}
	if resolution.IsPrimitive(constraint.Name) {
		return primitiveToPython(constraint.Name, data)
	}
	resolved, ok := constraint.Resolve(table)
	if !ok {
		data.imports.addTyping("Any")
		return "Any"
	}
	if _, isEnum := resolved.Form.(resolution.EnumForm); isEnum {
		if !data.declares(resolved) {
			outputPath := enum.FindOutputPath(resolved, table, "py")
			if outputPath == "" {
				outputPath = resolved.Namespace
			}
			modulePath := toPythonModulePath(outputPath)
			return addCrossNamespaceImport(
				resolved,
				modulePath,
				getPyName(resolved),
				data,
			)
		}
		return getPyName(resolved)
	}
	if _, isStruct := resolved.Form.(resolution.StructForm); isStruct {
		if !data.declares(resolved) {
			outputPath := output.GetPath(resolved, "py")
			if outputPath == "" {
				outputPath = resolved.Namespace
			}
			modulePath := toPythonModulePath(outputPath)
			return addCrossNamespaceImport(
				resolved,
				modulePath,
				getPyName(resolved),
				data,
			)
		}
		return getPyName(resolved)
	}
	data.imports.addTyping("Any")
	return "Any"
}

// hashableKey reports whether field is a @key field that can serve as the basis
// for __hash__. An optional key (e.g. on a creation payload, where the key is
// assigned by the server) is normally absent, so hashing by it is meaningless;
// only a required key yields a __hash__.
func hashableKey(field resolution.Field) bool {
	return key.HasKey(field) && !field.Optional
}

// addAtMostValidators appends to sd the methods of the lte rules on the fields of typ:
// a
// Pydantic validator that fits the default of an absent field to each rule, and a
// validate_save method that checks them. When typ has a parent class, that class holds
// the methods of its own rules, which see the defaults of typ.
func addAtMostValidators(
	typ resolution.Type,
	sd *structData,
	table *resolution.Table,
	data *templateData,
) {
	rules := validation.AtMosts(typ, table)
	if sd.HasExtends {
		rules = validation.OwnAtMosts(typ, table)
	}
	if len(rules) == 0 {
		return
	}
	data.imports.addPydantic("model_validator")
	data.imports.addTyping("Self")
	invalid := data.imports.addModuleImport("synnax.exceptions", "ValidationError")
	if sd.Validators != "" {
		sd.Validators += "\n\n"
	}
	var checks strings.Builder
	for _, a := range rules {
		name, bound := fieldName(a.Field), fieldName(a.Max)
		sd.Validators += fmt.Sprintf(`    @model_validator(mode="after")
    def _fit_%[1]s(self) -> Self:
        if self.%[1]s > self.%[2]s:
            if "%[1]s" not in self.model_fields_set:
                self.%[1]s = self.%[2]s
            elif "%[2]s" not in self.model_fields_set:
                self.%[2]s = self.%[1]s
        return self

`, name, bound)
		fmt.Fprintf(&checks, `
        if self.%s > self.%s:
            raise %s(%s)`,
			name, bound, invalid, strconv.Quote(a.Field+": "+a.Message()))
	}
	sd.Validators += `    def validate_save(self) -> None:
        """Checks the rules that a stored value can break.

        :raises ValidationError: If a field is above the field that bounds it.
        """` + checks.String()
}

// addLessThanValidators appends to sd a Pydantic validator for each `@py validate lt`
// rule on the fields of typ, inherited fields included.
func addLessThanValidators(
	typ resolution.Type,
	sd *structData,
	table *resolution.Table,
	data *templateData,
) {
	fields, _ := resolution.RecordFields(typ, table)
	for _, f := range fields {
		lt := validation.LessThan(f.Domains, "py")
		if lt == nil {
			continue
		}
		message := lt.Message
		if message == "" {
			message = "must be less than " + lt.Field
		}
		name, other := fieldName(f.Name), fieldName(lt.Field)
		data.imports.addPydantic("model_validator")
		data.imports.addTyping("Self")
		if sd.Validators != "" {
			sd.Validators += "\n\n"
		}
		sd.Validators += fmt.Sprintf(`    @model_validator(mode="after")
    def _check_%s_lt(self) -> Self:
        if not self.%s < self.%s:
            raise ValueError(%s)
        return self`, name, name, other, strconv.Quote(f.Name+": "+message))
	}
}

// addSamplesPerReadValidator appends to sd a Pydantic validator for the
// max_samples_per_read rule of typ, if it has one.
func addSamplesPerReadValidator(
	typ resolution.Type,
	sd *structData,
	data *templateData,
) {
	rule := validation.SamplesPerReadOf(typ)
	if rule == nil {
		return
	}
	data.imports.addPydantic("model_validator")
	data.imports.addTyping("Self")
	if sd.Validators != "" {
		sd.Validators += "\n\n"
	}
	items := fieldName(rule.Items)
	count := fmt.Sprintf("len(self.%s)", items)
	if rule.Flag != "" {
		not := "not "
		if rule.Counted {
			not = ""
		}
		count = fmt.Sprintf(
			"sum(1 for c in self.%s if %sc.%s)", items, not, fieldName(rule.Flag),
		)
	}
	sampleRate, streamRate := fieldName(rule.SampleRate), fieldName(rule.StreamRate)
	sd.Validators += fmt.Sprintf(`    @model_validator(mode="after")
    def _check_max_samples_per_read(self) -> Self:
        if self.%[2]s <= 0:
            return self
        counted = %[3]s
        samples = (self.%[1]s / self.%[2]s) // 1 * max(counted, 1)
        if not samples <= %[4]d:
            raise ValueError(
%[5]s
            )
        return self`,
		sampleRate, streamRate, count, rule.Max,
		splitString(rule.SampleRate+": "+rule.Message(), 16, 88),
	)
}

// splitString returns s as Python string literals that implicit concatenation joins,
// one per line at the given indent, each line within width columns where the words
// allow.
func splitString(s string, indent, width int) string {
	pad := strings.Repeat(" ", indent)
	var lines []string
	line := ""
	for _, word := range strings.SplitAfter(s, " ") {
		if line != "" && indent+len(strconv.Quote(line+word)) > width {
			lines = append(lines, pad+strconv.Quote(line))
			line = ""
		}
		line += word
	}
	return strings.Join(append(lines, pad+strconv.Quote(line)), "\n")
}

func processStruct(
	entry resolution.Type,
	table *resolution.Table,
	data *templateData,
) (structData, error) {
	sd := structData{
		Name:   entry.Name,
		Doc:    doc.Get(entry.Domains),
		PyName: entry.Name, // Default to original name
	}

	form, ok := entry.Form.(resolution.StructForm)
	if !ok {
		sd.Skip = true
		return sd, nil
	}

	if domain.HasExprFromType(entry, "py", "omit") ||
		domain.HasExprFromType(entry, "py", "hand") {
		sd.Skip = true
		return sd, nil
	}
	if name := domain.GetStringFromType(entry, "py", "name"); name != "" {
		sd.PyName = name
	}

	if len(form.TypeParams) > 0 {
		sd.IsGeneric = true
		sd.TypeParams = processTypeParams(form.TypeParams, table, data)
	}

	if aliasForm, isAlias := entry.Form.(resolution.AliasForm); isAlias {
		sd.IsAlias = true
		if err := declareTypeVars(entry.Name, sd.TypeParams, data); err != nil {
			return structData{}, err
		}
		sd.AliasOf = typeRefToPythonAlias(aliasForm.Target, table, data)
		return sd, nil
	}

	// Handle struct extension with Pydantic inheritance (supports multiple parents)
	if len(form.Extends) > 0 && resolver.ParentsExist(form.Extends, "py", table) {
		var allParentsValid bool
		sd.ExtendsNames, allParentsValid = extendsNames(form, table, data)
		if allParentsValid {
			return processExtendingStruct(entry, form, sd, table, data), nil
		}
	}

	// Non-extending struct: use all fields (flattened for compatibility)
	allFields := resolution.UnifiedFields(entry, table)
	sd.Fields = make([]fieldData, 0, len(allFields))
	for _, field := range allFields {
		sd.addField(field, table, data, nil)
	}
	return sd, nil
}

// addField appends the processed field to s. Only a required @key field yields a
// __hash__.
func (s *structData) addField(
	field resolution.Field,
	table *resolution.Table,
	data *templateData,
	omitted []string,
) {
	s.Fields = append(s.Fields, processField(field, table, data, omitted))
	if hashableKey(field) {
		s.KeyField = fieldName(field.Name)
	}
}

// extendsNames returns the base class expressions of the parents of form, up to the
// first parent that does not resolve. It reports whether every parent resolves.
func extendsNames(
	form resolution.StructForm,
	table *resolution.Table,
	data *templateData,
) ([]string, bool) {
	var names []string
	for _, extendsRef := range form.Extends {
		parent, ok := extendsRef.Resolve(table)
		if !ok {
			return names, false
		}
		names = append(names, buildExtendsExpr(extendsRef, parent, table, data))
	}
	return names, true
}

// processExtendingStruct sets the fields of sd for a struct whose parents all
// resolve. It inherits from the parents when Python allows it, and flattens the
// fields into a standalone class when it does not.
func processExtendingStruct(
	entry resolution.Type,
	form resolution.StructForm,
	sd structData,
	table *resolution.Table,
	data *templateData,
) structData {
	// A domain removal (-@domain) cannot be expressed through class inheritance —
	// the base class still carries the domain — so emit a flattened standalone
	// class. Typeless overrides are already resolved by the analyzer.
	if resolver.HasDomainOmissions(form) {
		sd.HasExtends = false
		sd.ExtendsNames = nil
		flat := resolution.UnifiedFields(entry, table)
		sd.Fields = make([]fieldData, 0, len(flat))
		for _, field := range flat {
			sd.addField(field, table, data, form.OmittedFields)
		}
		return sd
	}
	parentFields := collectParentFields(form, table)
	if hasInheritanceConflict(form, parentFields, table) {
		return inlineParentFields(form, sd, parentFields, table, data)
	}
	return inheritParentFields(form, sd, parentFields, table, data)
}

// collectParentFields returns the fields of every parent of form with their type
// arguments substituted. The first parent wins on a name conflict.
func collectParentFields(
	form resolution.StructForm,
	table *resolution.Table,
) []resolution.Field {
	parentFields := make([]resolution.Field, 0)
	seenFields := make(set.Set[string])
	for _, extendsRef := range form.Extends {
		parent, ext, _ := resolution.Dealias(extendsRef, table)
		typeArgs := resolution.TypeArgMap(
			resolution.TypeParams(parent.Form),
			ext.TypeArgs,
		)
		for _, pf := range resolution.UnifiedFields(parent, table) {
			if !seenFields.Contains(pf.Name) {
				seenFields.Add(pf.Name)
				pf.Type = resolution.SubstituteTypeRef(pf.Type, typeArgs)
				parentFields = append(parentFields, pf)
			}
		}
	}
	return parentFields
}

// hasInheritanceConflict reports whether form makes a required parent field optional
// or omits one. Inheritance cannot express either without a type: ignore comment.
func hasInheritanceConflict(
	form resolution.StructForm,
	parentFields []resolution.Field,
	table *resolution.Table,
) bool {
	for _, field := range form.Fields {
		requiredInParent := func(pf resolution.Field) bool {
			return pf.Name == field.Name && !pf.Optional
		}
		if field.Optional && lo.ContainsBy(parentFields, requiredInParent) {
			return true
		}
	}
	return lo.ContainsBy(parentFields, func(pf resolution.Field) bool {
		return lo.Contains(form.OmittedFields, pf.Name) && requiredInPython(pf, table)
	})
}

// inlineParentFields sets the fields of sd to the parent fields, with the child
// overrides in their place, followed by the child-only fields. An omitted field
// stays so that it parses, but it is never sent.
func inlineParentFields(
	form resolution.StructForm,
	sd structData,
	parentFields []resolution.Field,
	table *resolution.Table,
	data *templateData,
) structData {
	sd.HasExtends = false
	sd.ExtendsNames = nil
	childFieldsByName := make(map[string]resolution.Field)
	for _, f := range form.Fields {
		childFieldsByName[f.Name] = f
	}
	sd.Fields = make([]fieldData, 0, len(parentFields)+len(form.Fields))
	addedFields := make(set.Set[string])
	for _, pf := range parentFields {
		addedFields.Add(pf.Name)
		if childField, ok := childFieldsByName[pf.Name]; ok {
			pf = resolution.MergeOverrideField(pf, childField)
		}
		sd.addField(pf, table, data, form.OmittedFields)
	}
	for _, field := range form.Fields {
		if !addedFields.Contains(field.Name) {
			sd.addField(field, table, data, form.OmittedFields)
		}
	}
	return sd
}

// inheritParentFields sets the fields of sd to the own fields of form, followed by
// each omitted parent field that form does not redefine. OmittedFields gives the
// omitted fields Field(exclude=True), which excludes them from serialization.
func inheritParentFields(
	form resolution.StructForm,
	sd structData,
	parentFields []resolution.Field,
	table *resolution.Table,
	data *templateData,
) structData {
	sd.HasExtends = true
	sd.Fields = make([]fieldData, 0, len(form.Fields)+len(form.OmittedFields))
	redefinedFields := make(set.Set[string])
	for _, field := range form.Fields {
		redefinedFields.Add(field.Name)
		// The subclass field replaces the parent's, so it restates the parent's rules.
		if pf, ok := lo.Find(parentFields, func(pf resolution.Field) bool {
			return pf.Name == field.Name
		}); ok {
			field = resolution.MergeOverrideField(pf, field)
		}
		sd.addField(field, table, data, form.OmittedFields)
	}
	for _, pf := range parentFields {
		if !redefinedFields.Contains(pf.Name) && hashableKey(pf) {
			sd.KeyField = fieldName(pf.Name)
		}
	}
	for _, omittedName := range form.OmittedFields {
		if redefinedFields.Contains(omittedName) {
			continue
		}
		pf, ok := lo.Find(parentFields, func(pf resolution.Field) bool {
			return pf.Name == omittedName
		})
		if !ok {
			continue
		}
		data.imports.addField()
		// The normal field pipeline keeps the real type, default, and validation of
		// the inherited field. A hand-built default would drop the parent's default
		// and make an excluded defaulted field wrongly required.
		sd.Fields = append(
			sd.Fields,
			processField(pf, table, data, form.OmittedFields),
		)
	}
	return sd
}

func getPyName(typ resolution.Type) string {
	return domain.GetName(typ, "py")
}

// buildExtendsExpr builds the Python extends expression for a parent class.
// If the parent has type params and type args are provided,
// it returns something like "Status[D, V]" instead of just "Status".
func buildExtendsExpr(
	extendsRef resolution.TypeRef,
	parent resolution.Type,
	table *resolution.Table,
	data *templateData,
) string {
	baseName := getPyName(parent)
	baseName = importLocalHand(parent, baseName, data)

	// A base class defined in another schema module must be imported and
	// referenced through its module alias (e.g. task_.ReadConfig).
	if !data.declares(parent) {
		outputPath := output.GetPath(parent, "py")
		if outputPath == "" {
			outputPath = parent.Namespace
		}
		baseName = addCrossNamespaceImport(
			parent,
			toPythonModulePath(outputPath),
			baseName,
			data,
		)
	}

	// An alias re-exports its target class under its own name and type parameters.
	params := resolution.TypeParams(parent.Form)

	// Find the parent type params that have no default.
	var activeParamIndices []int
	for i, tp := range params {
		if !tp.HasDefault() {
			activeParamIndices = append(activeParamIndices, i)
		}
	}

	if len(activeParamIndices) == 0 {
		return baseName
	}

	var typeArgs []string
	for _, idx := range activeParamIndices {
		if idx < len(extendsRef.TypeArgs) {
			arg := extendsRef.TypeArgs[idx]
			typeArgs = append(typeArgs, typeToPython(arg, table, data))
		}
	}

	if len(typeArgs) == 0 {
		return baseName
	}

	return fmt.Sprintf("%s[%s]", baseName, strings.Join(typeArgs, ", "))
}

func processField(
	field resolution.Field,
	table *resolution.Table,
	data *templateData,
	excludedFields []string,
) fieldData {
	wireName := casing.FieldSnake(field.Name)
	fd := fieldData{
		Name:       fieldName(field.Name),
		Doc:        doc.Get(field.Domains),
		IsOptional: optionalInPython(field),
	}
	if fd.Name != wireName {
		fd.Alias = wireName
	}

	// The Core mints a key, so a client sends its zero value on create. An optional
	// field is never required, but a non_nil rule checks it when present.
	_, isKey := field.Domains["key"]
	rules := validation.LangFieldRules(field, table, "py")
	nonNilUUID := (rules.NonNil || (rules.Required && !isKey && !field.Optional)) &&
		resolution.PrimitiveBase(field.Type, table) == "uuid"
	var fieldConstraints []string
	fd.PyType, fieldConstraints = checkedType(
		field.Type,
		rules,
		field.Default,
		!isKey && !field.Optional,
		nonNilUUID,
		table,
		data,
	)

	isExcluded := lo.Contains(excludedFields, field.Name)
	if isExcluded {
		fieldConstraints = append(fieldConstraints, "exclude=True")
	}
	if sensitive.IsField(field) {
		fieldConstraints = append(fieldConstraints, "repr=False")
	}
	// A type never sends an excluded field, so it cannot require one.
	excludedRequired := isExcluded && requiredInPython(field, table)

	// Optional (?) fields become T | None in Python (no pointer distinction). A field
	// typed as an optional type parameter (e.g. details Details, where Details?) is
	// likewise optional: an unspecialized struct may omit it. A required collection
	// defaults an absent value to its empty form, so it is always present and
	// iterable; the server omits a nil ("not loaded") collection from the wire, so
	// the default is what fills it. A fixed-size array has no empty form, so it stays
	// required. CollectionKind sees through aliases and type-parameter constraints so
	// an alias- or type-parameter-typed collection is defaulted too.
	isOptionalTypeParam := field.Type.IsTypeParam() &&
		field.Type.TypeParam != nil && field.Type.TypeParam.Optional
	optional := fd.IsOptional || isOptionalTypeParam || excludedRequired
	if optional {
		fd.PyType += " | None"
	} else if factory, ok := emptyFactory(field, table); ok {
		fieldConstraints = ensureDefaultFactory(fieldConstraints, factory)
	}

	fd.Default = buildDefault(fieldConstraints, fd.Alias, data, optional)

	return fd
}

// checkedType returns the Python type of typeRef and the Field constraints that check
// rules, including the range of a sized integer.
func checkedType(
	typeRef resolution.TypeRef,
	rules *validation.Rules,
	defaultVal *resolution.ExpressionValue,
	refusesZero bool,
	nonNilUUID bool,
	table *resolution.Table,
	data *templateData,
) (string, []string) {
	timeSpan := telem.IsTimeSpan(typeRef, table, "py")
	pyType := annotateChecks(
		typeToPython(typeRef, table, data),
		rules,
		timeSpan,
		nonNilUUID,
		data,
	)
	if _, drops := resolution.DropUnknownElem(typeRef, table); drops {
		pyType = dropUnknown(
			pyType,
			typeToPython(typeRef.TypeArgs[0], table, data),
			data,
		)
	}
	// Pydantic's multiple_of divides a TimeSpan by a plain int, which TimeSpan refuses,
	// so annotateChecks checks a TimeSpan step instead.
	if timeSpan && rules.MultipleOf != nil {
		withoutStep := *rules
		withoutStep.MultipleOf = nil
		rules = &withoutStep
	}
	constraints := collectValidation(
		rules,
		defaultVal,
		typeRef,
		refusesZero,
		table,
		data,
	)
	if bounds, ok := sizedIntBounds(typeRef, table); ok {
		hasLower := lo.ContainsBy(constraints, func(c string) bool {
			return strings.HasPrefix(c, "ge=") || strings.HasPrefix(c, "gt=")
		})
		hasLe := lo.ContainsBy(constraints, func(c string) bool {
			return strings.HasPrefix(c, "le=")
		})
		if !hasLower {
			constraints = append(constraints, "ge="+bounds.min)
		}
		if !hasLe {
			constraints = append(constraints, "le="+bounds.max)
		}
	}
	orderBounds(constraints)
	return pyType, constraints
}

// annotateChecks wraps pyType in Annotated with an AfterValidator for each rule that
// pydantic's own Field constraints cannot state. timeSpan reports whether the field is
// a telem.TimeSpan, whose step pydantic cannot check. nonNilUUID refuses the nil UUID.
func annotateChecks(
	pyType string,
	rules *validation.Rules,
	timeSpan bool,
	nonNilUUID bool,
	data *templateData,
) string {
	var checks []string
	if nonNilUUID {
		checks = append(checks, "non_nil_uuid")
	}
	if timeSpan && rules.MultipleOf != nil {
		checks = append(checks, fmt.Sprintf("multiple_of(%d)", rules.MultipleOf.Int))
	}
	if rules.MaxBytes != nil {
		checks = append(checks, fmt.Sprintf("max_bytes(%d)", *rules.MaxBytes))
	}
	for _, key := range rules.Unique {
		checks = append(checks, fmt.Sprintf("unique(%q)", fieldName(key)))
	}
	switch {
	case rules.Increasing == nil:
	case *rules.Increasing == "":
		checks = append(checks, "increasing()")
	default:
		checks = append(
			checks,
			fmt.Sprintf("increasing(%q)", fieldName(*rules.Increasing)),
		)
	}
	if len(checks) == 0 {
		return pyType
	}
	data.imports.addTyping("Annotated")
	data.imports.addPydantic("AfterValidator")
	module := data.imports.addModuleImport("x", "validate")
	validators := lo.Map(checks, func(c string, _ int) string {
		return "AfterValidator(" + module + "." + c + ")"
	})
	return fmt.Sprintf("Annotated[%s, %s]", pyType, strings.Join(validators, ", "))
}

// dropUnknown wraps the list type pyType in Annotated with a BeforeValidator that drops
// each item that is not a member of the Literal enum.
func dropUnknown(pyType, enum string, data *templateData) string {
	data.imports.addTyping("Annotated")
	data.imports.addPydantic("BeforeValidator")
	module := data.imports.addModuleImport("x", "validate")
	return fmt.Sprintf(
		"Annotated[%s, BeforeValidator(%s.drop_unknown(%s))]",
		pyType, module, enum,
	)
}

// requiredInPython reports whether a Python model must be given field: it is not
// optional and has no default.
func requiredInPython(field resolution.Field, table *resolution.Table) bool {
	if optionalInPython(field) || field.Default != nil {
		return false
	}
	if field.Type.IsTypeParam() && field.Type.TypeParam != nil &&
		field.Type.TypeParam.Optional {
		return false
	}
	_, hasEmpty := emptyFactory(field, table)
	return !hasEmpty
}

// emptyFactory returns the factory of the empty value that a missing collection field
// defaults to. A fixed-size array has no empty value, and a required list must hold an
// element, so neither has a factory.
func emptyFactory(field resolution.Field, table *resolution.Table) (string, bool) {
	kind, isCollection := resolution.CollectionKind(field.Type, table)
	_, fixed := resolution.ArraySize(field.Type, table)
	switch {
	case !isCollection, fixed, validation.NonEmpty(field):
		return "", false
	case kind == "Array":
		return "list", true
	default:
		return "dict", true
	}
}

// optionalInPython reports whether field is optional in Python. `@py optional` makes a
// field optional in Python alone, such as an any field that the JSON codec drops when
// it is None.
func optionalInPython(field resolution.Field) bool {
	return field.Optional || domain.HasExprFromField(field, "py", "optional")
}

// orderBounds moves the lower bounds, then le, then allow_inf_nan to the end of
// constraints, so the output does not depend on which bounds a schema states and which
// its type implies.
func orderBounds(constraints []string) {
	rank := func(c string) int {
		switch {
		case strings.HasPrefix(c, "ge="), strings.HasPrefix(c, "gt="):
			return 1
		case strings.HasPrefix(c, "le="), strings.HasPrefix(c, "multiple_of="):
			return 2
		case c == "allow_inf_nan=False":
			return 3
		default:
			return 0
		}
	}
	slices.SortStableFunc(constraints, func(a, b string) int {
		return cmp.Compare(rank(a), rank(b))
	})
}

// ensureDefaultFactory appends a default_factory constraint unless one is already
// present, so a required collection with no declared default still defaults to empty
// when the field is absent.
func ensureDefaultFactory(constraints []string, factory string) []string {
	for _, c := range constraints {
		if strings.HasPrefix(c, "default_factory=") {
			return constraints
		}
	}
	return append(constraints, "default_factory="+factory)
}

func buildDefault(
	constraints []string,
	alias string,
	data *templateData,
	optional bool,
) string {
	// An optional field has default=None, so remove its default= constraints.
	if optional {
		constraints = lo.Filter(constraints, func(c string, _ int) bool {
			return !strings.HasPrefix(c, "default=")
		})
	}

	if alias != "" {
		constraints = append(constraints, fmt.Sprintf("alias=\"%s\"", alias))
	}

	hasConstraints := len(constraints) > 0

	if optional {
		if hasConstraints {
			return fmt.Sprintf(
				" = %s(default=None, %s)",
				data.imports.addField(),
				strings.Join(constraints, ", "),
			)
		}
		return " = None"
	}

	if hasConstraints {
		// A lone immutable scalar default needs no Field() wrapper: emit a bare
		// default so `name: str = ""` reads more directly than Field(default="").
		// Mutable defaults use default_factory (never default=), so this is safe.
		if len(constraints) == 1 && strings.HasPrefix(constraints[0], "default=") {
			return " = " + strings.TrimPrefix(constraints[0], "default=")
		}
		return fmt.Sprintf(
			" = %s(%s)",
			data.imports.addField(),
			strings.Join(constraints, ", "),
		)
	}

	return ""
}

func collectValidation(
	rules *validation.Rules,
	defaultVal *resolution.ExpressionValue,
	typeRef resolution.TypeRef,
	refusesZero bool,
	table *resolution.Table,
	data *templateData,
) []string {
	if validation.IsEmpty(rules) && defaultVal == nil {
		return nil
	}
	required := rules.Required && refusesZero
	var constraints []string
	primitive := resolution.PrimitiveBase(typeRef, table)
	isString := resolution.IsStringPrimitive(primitive)
	// A required string, aliased or not, is nonempty. A UUID has no length.
	requiredString := required && resolution.PrimitiveBase(typeRef, table) == "string"
	if requiredString && !isString && rules.MinLength == nil {
		constraints = append(constraints, "min_length=1")
	}
	// Pydantic bounds bytes after the base64 decode, so the bound counts bytes.
	if isString || primitive == "bytes" {
		constraints = appendLengthConstraints(constraints, rules, requiredString)
	}
	if isString && rules.Pattern != nil {
		constraints = append(constraints, fmt.Sprintf("pattern=%q", *rules.Pattern))
	}
	if resolution.IsNumberPrimitive(primitive) {
		constraints = appendNumberConstraints(constraints, rules, primitive, required)
	}
	if validation.IsList(typeRef) {
		switch {
		case rules.MinLength != nil:
			constraints = append(
				constraints,
				fmt.Sprintf("min_length=%d", *rules.MinLength),
			)
		case required:
			constraints = append(constraints, "min_length=1")
		}
	}
	if defaultVal != nil {
		constraints = appendDefault(
			constraints,
			*defaultVal,
			typeRef,
			isString,
			table,
			data,
		)
	}
	return constraints
}

func appendLengthConstraints(
	constraints []string,
	rules *validation.Rules,
	requiredString bool,
) []string {
	switch {
	case rules.MinLength != nil:
		constraints = append(
			constraints,
			fmt.Sprintf("min_length=%d", *rules.MinLength),
		)
	case requiredString:
		constraints = append(constraints, "min_length=1")
	}
	if rules.MaxLength != nil {
		constraints = append(
			constraints,
			fmt.Sprintf("max_length=%d", *rules.MaxLength),
		)
	}
	return constraints
}

func appendNumberConstraints(
	constraints []string,
	rules *validation.Rules,
	primitive string,
	required bool,
) []string {
	// A required unsigned integer is nonzero, so it is greater than zero.
	if required && strings.HasPrefix(primitive, "uint") && rules.Min == nil &&
		rules.GT == nil {
		constraints = append(constraints, "gt=0")
	}
	if rules.Min != nil {
		constraints = append(constraints, boundConstraint("ge", *rules.Min))
	}
	if rules.GT != nil {
		constraints = append(constraints, boundConstraint("gt", *rules.GT))
	}
	if rules.Max != nil {
		constraints = append(constraints, boundConstraint("le", *rules.Max))
	}
	if rules.MultipleOf != nil {
		constraints = append(
			constraints,
			boundConstraint("multiple_of", *rules.MultipleOf),
		)
	}
	isFloat := primitive == "float32" || primitive == "float64"
	if isFloat && (len(constraints) > 0 || rules.Finite) {
		constraints = append(constraints, "allow_inf_nan=False")
	}
	return constraints
}

func boundConstraint(name string, n validation.Number) string {
	if n.IsInt {
		return fmt.Sprintf("%s=%d", name, n.Int)
	}
	return fmt.Sprintf("%s=%s", name, literal.Float(n.Float))
}

// scalarDefault returns the default constraint of the integer, float, or string
// defaultVal for a field of typeRef.
func scalarDefault(
	defaultVal resolution.ExpressionValue,
	typeRef resolution.TypeRef,
	table *resolution.Table,
	data *templateData,
) string {
	if lit, ok := uuidLiteral(typeRef, defaultVal, table); ok {
		data.imports.addUUID("UUID")
		return "default=" + lit
	}
	switch defaultVal.Kind {
	case resolution.ValueKindInt:
		// Wrap int defaults in the distinct type constructor (e.g., TimeSpan(0)).
		return distinctDefault("%d", defaultVal.IntValue, typeRef, table, data)
	case resolution.ValueKindFloat:
		value := literal.Float(defaultVal.FloatValue)
		return distinctDefault("%s", value, typeRef, table, data)
	case resolution.ValueKindString:
		if resolution.PrimitiveBase(typeRef, table) == "bytes" {
			return distinctDefault("%s", `b""`, typeRef, table, data)
		}
		return distinctDefault("%q", defaultVal.StringValue, typeRef, table, data)
	case resolution.ValueKindBool,
		resolution.ValueKindIdent,
		resolution.ValueKindArray,
		resolution.ValueKindStruct:
	default:
	}
	panic(fmt.Sprintf("value kind %d is not a scalar", defaultVal.Kind))
}

// appendDefault appends the default= or default_factory= constraints for the default
// value of a field of type typeRef.
func appendDefault(
	constraints []string,
	defaultVal resolution.ExpressionValue,
	typeRef resolution.TypeRef,
	isString bool,
	table *resolution.Table,
	data *templateData,
) []string {
	switch defaultVal.Kind {
	case resolution.ValueKindBool:
		if defaultVal.BoolValue {
			return append(constraints, "default=True")
		}
		return append(constraints, "default=False")
	case resolution.ValueKindInt, resolution.ValueKindFloat, resolution.ValueKindString:
		return append(constraints, scalarDefault(defaultVal, typeRef, table, data))
	case resolution.ValueKindIdent:
		return appendIdentDefault(
			constraints,
			defaultVal,
			typeRef,
			isString,
			table,
			data,
		)
	case resolution.ValueKindArray:
		return append(constraints, arrayDefault(typeRef, defaultVal, table, data))
	case resolution.ValueKindStruct:
		// Records (dict[str, JsonValue]) and maps are mutable dicts, so they use
		// default_factory. An empty default becomes dict; a populated one a dict
		// literal. Other struct types are mutable models and default to a model
		// constructor.
		kind, _ := resolution.CollectionKind(typeRef, table)
		if (typeRef.Name == "record" || kind == "Map") && len(defaultVal.Fields) == 0 {
			return append(constraints, "default_factory=dict")
		}
		return append(constraints, defaultFactory(typeRef, defaultVal, table, data))
	default:
		panic(fmt.Sprintf("unknown value kind %d", defaultVal.Kind))
	}
}

// distinctDefault returns a default= constraint for v in format verb, wrapped in the
// constructor of the distinct type that typeRef names, if any.
func distinctDefault(
	verb string,
	v any,
	typeRef resolution.TypeRef,
	table *resolution.Table,
	data *templateData,
) string {
	if wrapper := resolveDistinctWrapper(typeRef, table, data); wrapper != "" {
		return fmt.Sprintf("default=%s("+verb+")", wrapper, v)
	}
	return fmt.Sprintf("default="+verb, v)
}

// arrayDefault returns the default constraint for an array. Lists are mutable, so
// they must use default_factory, never default=. Tuples are immutable, so they take a
// plain default.
func arrayDefault(
	typeRef resolution.TypeRef,
	defaultVal resolution.ExpressionValue,
	table *resolution.Table,
	data *templateData,
) string {
	if _, fixed := resolution.ArraySize(typeRef, table); fixed {
		return "default=" + pyDefaultLiteral(typeRef, defaultVal, table, data)
	}
	if len(defaultVal.Elements) == 0 {
		return "default_factory=list"
	}
	return defaultFactory(typeRef, defaultVal, table, data)
}

func defaultFactory(
	typeRef resolution.TypeRef,
	defaultVal resolution.ExpressionValue,
	table *resolution.Table,
	data *templateData,
) string {
	literal := pyDefaultLiteral(typeRef, defaultVal, table, data)
	return "default_factory=lambda: " + literal
}

// appendIdentDefault appends the constraints for an identifier default: "now" for a
// timestamp, "create" for a generated key, or an enum or union variant.
func appendIdentDefault(
	constraints []string,
	defaultVal resolution.ExpressionValue,
	typeRef resolution.TypeRef,
	isString bool,
	table *resolution.Table,
	data *templateData,
) []string {
	if defaultVal.IdentValue == "now" {
		if ts, ok := telem.TimeStampRef(typeRef, table, "py"); ok {
			constraints = append(
				constraints,
				"default_factory="+typeToPython(ts, table, data)+".now",
			)
		}
	}
	// uuid keys generate a UUID object; string keys generate a stringified UUID. uuid
	// is a string primitive, so check it first. key.ResolvePrimitive handles type
	// aliases like `Key distinct string`.
	primitive := key.ResolvePrimitive(typeRef, table)
	if defaultVal.IdentValue == "create" {
		if primitive == "uuid" {
			data.imports.addUUID("uuid4")
			constraints = append(constraints, "default_factory=uuid4")
		} else if isString || primitive == "string" {
			data.imports.addUUID("uuid4")
			constraints = append(constraints, "default_factory=lambda: str(uuid4())")
		}
	}
	if ev, ok := validation.ResolveEnumVariant(
		defaultVal.IdentValue,
		typeRef,
		table,
	); ok {
		variantRef := enumVariantToPython(ev, table, data)
		constraints = append(constraints, "default="+variantRef)
	}
	if uv, ok := validation.ResolveUnionVariant(
		defaultVal.IdentValue,
		typeRef,
		table,
	); ok {
		// Models are mutable, so the variant needs default_factory. The discriminator
		// Literal carries no default of its own and must be passed explicitly.
		constraints = append(constraints, fmt.Sprintf(
			"default_factory=lambda: %s(%s=%q)",
			unionVariantToPython(uv, table, data),
			fieldName(uv.Union.Discriminator),
			uv.Variant.Name,
		))
	}
	return constraints
}

// uuidLiteral returns the Python UUID that val, the default of a value of type typeRef,
// stands for, and false when typeRef is not over a uuid. The default is the int 0 or
// the text of a UUID.
func uuidLiteral(
	typeRef resolution.TypeRef,
	val resolution.ExpressionValue,
	table *resolution.Table,
) (string, bool) {
	if resolution.PrimitiveBase(typeRef, table) != "uuid" {
		return "", false
	}
	if val.Kind == resolution.ValueKindInt && val.IntValue == 0 {
		return "UUID(int=0)", true
	}
	if val.Kind == resolution.ValueKindString {
		return fmt.Sprintf("UUID(%q)", val.StringValue), true
	}
	return "", false
}

// pyDefaultLiteral renders a default value as a Python literal. typeRef is the
// declared type of the value, used to resolve enum variants, array element
// types, and nested struct field types. Arrays and structs recurse.
func pyDefaultLiteral(
	typeRef resolution.TypeRef,
	val resolution.ExpressionValue,
	table *resolution.Table,
	data *templateData,
) string {
	if lit, ok := uuidLiteral(typeRef, val, table); ok {
		data.imports.addUUID("UUID")
		return lit
	}
	switch val.Kind {
	case resolution.ValueKindString:
		if resolution.PrimitiveBase(typeRef, table) == "bytes" {
			return `b""`
		}
		return fmt.Sprintf("%q", val.StringValue)
	case resolution.ValueKindInt:
		return strconv.FormatInt(val.IntValue, 10)
	case resolution.ValueKindFloat:
		return literal.Float(val.FloatValue)
	case resolution.ValueKindBool:
		if val.BoolValue {
			return "True"
		}
		return "False"
	case resolution.ValueKindIdent:
		if ev, ok := validation.ResolveEnumVariant(val.IdentValue, typeRef, table); ok {
			return enumVariantToPython(ev, table, data)
		}
		if uv, ok := validation.ResolveUnionVariant(
			val.IdentValue,
			typeRef,
			table,
		); ok {
			return fmt.Sprintf(
				"%s(%s=%q)",
				unionVariantToPython(uv, table, data),
				fieldName(uv.Union.Discriminator),
				uv.Variant.Name,
			)
		}
		return val.IdentValue
	case resolution.ValueKindArray:
		return pyArrayLiteral(typeRef, val, table, data)
	case resolution.ValueKindStruct:
		if value, ok := dictValueType(typeRef, table); ok {
			return pyDictLiteral(value, val, table, data)
		}
		return pyStructLiteral(typeRef, val, table, data)
	default:
		panic(fmt.Sprintf("unknown value kind %d", val.Kind))
	}
}

// pyArrayLiteral renders an array default as a Python list literal, or as a tuple
// literal for a fixed-size array.
func pyArrayLiteral(
	typeRef resolution.TypeRef,
	val resolution.ExpressionValue,
	table *resolution.Table,
	data *templateData,
) string {
	elem := pyArrayElementType(typeRef, table)
	parts := make([]string, 0, len(val.Elements))
	wrapper := resolveDistinctWrapper(elem, table, data)
	for _, el := range val.Elements {
		part := pyDefaultLiteral(elem, el, table, data)
		if wrapper != "" && isWrappedScalar(elem, el, table) {
			part = wrapper + "(" + part + ")"
		}
		parts = append(parts, part)
	}
	if _, fixed := resolution.ArraySize(typeRef, table); !fixed {
		return "[" + strings.Join(parts, ", ") + "]"
	}
	if len(parts) == 1 {
		return "(" + parts[0] + ",)"
	}
	return "(" + strings.Join(parts, ", ") + ")"
}

// dictValueType returns the value type of the map or record that typeRef names, and
// true when typeRef names one. A record, or a value inside one, has the empty value
// type.
func dictValueType(
	typeRef resolution.TypeRef,
	table *resolution.Table,
) (resolution.TypeRef, bool) {
	if typeRef.Name == "" {
		return resolution.TypeRef{}, true
	}
	collection, ok := resolution.Collection(typeRef, table)
	switch {
	case !ok:
		return resolution.TypeRef{}, false
	case collection.Name == "record":
		return resolution.TypeRef{}, true
	case collection.Name == "Map" && len(collection.TypeArgs) >= 2:
		return collection.TypeArgs[1], true
	}
	return resolution.TypeRef{}, false
}

// pyDictLiteral renders a map or record default as a Python dict literal, with each
// value rendered against value, the value type of the map.
func pyDictLiteral(
	value resolution.TypeRef,
	val resolution.ExpressionValue,
	table *resolution.Table,
	data *templateData,
) string {
	wrapper := resolveDistinctWrapper(value, table, data)
	parts := make([]string, 0, len(val.Fields))
	for _, fv := range val.Fields {
		part := pyDefaultLiteral(value, fv.Value, table, data)
		if wrapper != "" && isWrappedScalar(value, fv.Value, table) {
			part = wrapper + "(" + part + ")"
		}
		parts = append(parts, fmt.Sprintf("%q: %s", fv.Name, part))
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

// pyStructLiteral renders a struct default as a Python model constructor call,
// resolving each field's value against its declared type in the struct named by
// typeRef. A union default constructs the variant its discriminator names.
func pyStructLiteral(
	typeRef resolution.TypeRef,
	val resolution.ExpressionValue,
	table *resolution.Table,
	data *templateData,
) string {
	resolved, ok := typeRef.Resolve(table)
	if !ok {
		return "None"
	}
	if union, _, ok := resolution.Dealias(typeRef, table); ok {
		if form, ok := union.Form.(resolution.UnionForm); ok {
			return pyUnionLiteral(union, form, val, table, data)
		}
	}
	className := getPyName(resolved)
	className = importLocalHand(resolved, className, data)
	if !data.declares(resolved) {
		outputPath := output.GetPath(resolved, "py")
		if outputPath == "" {
			outputPath = resolved.Namespace
		}
		className = addCrossNamespaceImport(
			resolved,
			toPythonModulePath(outputPath),
			className,
			data,
		)
	}
	return pyConstructorCall(className, structFields(typeRef, table), val, table, data)
}

// structFields returns the fields of the struct that ref names, with the type
// arguments of ref bound.
func structFields(ref resolution.TypeRef, table *resolution.Table) []resolution.Field {
	resolved, structRef, ok := resolution.Dealias(ref, table)
	if !ok {
		return nil
	}
	args := resolution.TypeArgMap(
		resolution.TypeParams(resolved.Form),
		structRef.TypeArgs,
	)
	fields := slices.Clone(resolution.UnifiedFields(resolved, table))
	for i := range fields {
		fields[i].Type = resolution.SubstituteTypeRef(fields[i].Type, args)
	}
	return fields
}

// pyUnionLiteral renders a union default as a constructor call on the variant class
// its discriminator names.
func pyUnionLiteral(
	union resolution.Type,
	form resolution.UnionForm,
	val resolution.ExpressionValue,
	table *resolution.Table,
	data *templateData,
) string {
	disc, ok := lo.Find(val.Fields, func(fv resolution.StructFieldValue) bool {
		return fv.Name == form.Discriminator
	})
	if !ok {
		panic(fmt.Sprintf(
			"default for union %s does not set its discriminator %s",
			union.QualifiedName,
			form.Discriminator,
		))
	}
	variant, ok := form.Variant(disc.Value.StringValue)
	if !ok {
		panic(fmt.Sprintf(
			"default for union %s names unknown variant %q",
			union.QualifiedName,
			disc.Value.StringValue,
		))
	}
	className := unionVariantToPython(
		validation.UnionVariant{Type: union, Union: form, Variant: variant},
		table,
		data,
	)
	return pyConstructorCall(
		className,
		resolution.UnifiedVariantFields(union, variant, table),
		val,
		table,
		data,
	)
}

// pyConstructorCall renders className called with one keyword argument per literal
// field, resolving each value against its type in fields.
func pyConstructorCall(
	className string,
	fields []resolution.Field,
	val resolution.ExpressionValue,
	table *resolution.Table,
	data *templateData,
) string {
	fieldsByName := lo.KeyBy(fields, func(f resolution.Field) string { return f.Name })
	parts := make([]string, 0, len(val.Fields))
	for _, fv := range val.Fields {
		parts = append(
			parts,
			fmt.Sprintf(
				"%s=%s",
				fieldName(fv.Name),
				pyDefaultLiteral(fieldsByName[fv.Name].Type, fv.Value, table, data),
			),
		)
	}
	return className + "(" + strings.Join(parts, ", ") + ")"
}

// pyArrayElementType returns the element type of an array type reference, or the
// reference itself when it is not an array.
func pyArrayElementType(
	typeRef resolution.TypeRef,
	table *resolution.Table,
) resolution.TypeRef {
	if elem, ok := resolution.ArrayElement(typeRef, table); ok {
		return elem
	}
	return typeRef
}

func enumVariantToPython(
	ev validation.EnumVariant,
	table *resolution.Table,
	data *templateData,
) string {
	// String-valued enums are emitted as a Literal alias with no runtime class to
	// dot into, so reference the variant's string value directly (the field's type
	// is that Literal). Only integer enums become IntEnum classes whose members can
	// be accessed as Enum.variant.
	if form, ok := ev.Type.Form.(resolution.EnumForm); ok && !form.IsIntEnum {
		return fmt.Sprintf("%q", ev.Variant.StringValue())
	}
	enumName := domain.GetName(ev.Type, "py")
	variantRef := fmt.Sprintf("%s.%s", enumName, ev.Variant.Name)
	if !data.declares(ev.Type) {
		outputPath := enum.FindOutputPath(ev.Type, table, "py")
		if outputPath == "" {
			outputPath = ev.Type.Namespace
		}
		modulePath := toPythonModulePath(outputPath)
		qualifiedEnum := addCrossNamespaceImport(ev.Type, modulePath, enumName, data)
		variantRef = fmt.Sprintf("%s.%s", qualifiedEnum, ev.Variant.Name)
	}
	return variantRef
}

// unionVariantToPython renders the variant class a union default names, qualified
// with its module alias when the union is declared in another schema.
func unionVariantToPython(
	uv validation.UnionVariant,
	table *resolution.Table,
	data *templateData,
) string {
	variantName := casing.VariantTypeName(getPyName(uv.Type), uv.Variant.Name)
	if data.declares(uv.Type) {
		return importLocalHand(uv.Type, variantName, data)
	}
	outputPath := enum.FindOutputPath(uv.Type, table, "py")
	if outputPath == "" {
		outputPath = uv.Type.Namespace
	}
	return addCrossNamespaceImport(
		uv.Type,
		toPythonModulePath(outputPath),
		variantName,
		data,
	)
}

// resolveDistinctWrapper returns the Python type name for a distinct type that wraps
// a primitive, or empty string if the type is not a distinct wrapper. This is used to
// wrap default values in the constructor (e.g., TimeSpan(0) instead of just 0).
func resolveDistinctWrapper(
	typeRef resolution.TypeRef,
	table *resolution.Table,
	data *templateData,
) string {
	if resolution.IsPrimitive(typeRef.Name) {
		return ""
	}
	if !resolution.IsDistinct(typeRef, table) {
		return ""
	}
	return typeToPython(typeRef, table, data)
}

type intBounds struct {
	min string
	max string
}

var sizedIntBoundsMap = map[string]intBounds{
	"int8":   {min: "-128", max: "127"},
	"int16":  {min: "-32768", max: "32767"},
	"int32":  {min: "-2147483648", max: "2147483647"},
	"int64":  {min: "-9223372036854775808", max: "9223372036854775807"},
	"uint8":  {min: "0", max: "255"},
	"uint12": {min: "0", max: "4095"},
	"uint16": {min: "0", max: "65535"},
	"uint20": {min: "0", max: "1048575"},
	"uint32": {min: "0", max: "4294967295"},
	"uint64": {min: "0", max: "18446744073709551615"},
}

func sizedIntBounds(
	typeRef resolution.TypeRef,
	table *resolution.Table,
) (intBounds, bool) {
	primitive := key.ResolvePrimitive(typeRef, table)
	if primitive == "" {
		primitive = typeRef.Name
	}
	b, ok := sizedIntBoundsMap[primitive]
	return b, ok
}

// boundedArgToPython returns the Python type of a map key, map value, or list element.
// It carries the rules of its type chain and the range of a sized integer, since field
// bounds do not reach into a collection.
func boundedArgToPython(
	typeRef resolution.TypeRef,
	table *resolution.Table,
	data *templateData,
) string {
	rules := validation.LangTypeRules(validation.TypeChain(typeRef, table), "py")
	nonNilUUID := (rules.Required || rules.NonNil) &&
		resolution.PrimitiveBase(typeRef, table) == "uuid"
	pyType, constraints := checkedType(
		typeRef, rules, nil, true, nonNilUUID, table, data,
	)
	if len(constraints) == 0 {
		return pyType
	}
	data.imports.addTyping("Annotated")
	return fmt.Sprintf(
		"Annotated[%s, %s(%s)]",
		pyType,
		data.imports.addField(),
		strings.Join(constraints, ", "),
	)
}

// collectionToPython returns the Python type of an array (list[...], or a Tuple when
// fixed-size) or a map (dict[...]), and false when typeRef is neither.
func collectionToPython(
	typeRef resolution.TypeRef,
	table *resolution.Table,
	data *templateData,
) (string, bool) {
	if typeRef.Name == "Map" && len(typeRef.TypeArgs) >= 2 {
		return fmt.Sprintf(
			"dict[%s, %s]",
			boundedArgToPython(typeRef.TypeArgs[0], table, data),
			boundedArgToPython(typeRef.TypeArgs[1], table, data),
		), true
	}
	if typeRef.Name != "Array" || len(typeRef.TypeArgs) == 0 {
		return "", false
	}
	elemType := boundedArgToPython(typeRef.TypeArgs[0], table, data)
	if typeRef.ArraySize == nil {
		return fmt.Sprintf("list[%s]", elemType), true
	}
	data.imports.addTyping("Tuple")
	elements := make([]string, *typeRef.ArraySize)
	for i := range elements {
		elements[i] = elemType
	}
	return fmt.Sprintf("Tuple[%s]", strings.Join(elements, ", ")), true
}

// importLocalHand imports name from typ's `@py include` module when typ is
// hand-written or omitted in the namespace being generated, since the generated file
// declares no such type. It returns the name to reference, which is an alias when the
// import takes one. A missing module is recorded so generation fails.
func importLocalHand(typ resolution.Type, name string, data *templateData) string {
	if !data.declares(typ) || !omit.IsSkipped(typ, "py") {
		return name
	}
	module := domain.GetStringFromType(typ, "py", "include")
	if module == "" {
		data.missingIncludes.Add(typ.QualifiedName)
		return name
	}
	return data.imports.addModuleImport(toPythonModulePath(module), name)
}

func addCrossNamespaceImport(
	typ resolution.Type,
	modulePath, typeName string,
	data *templateData,
) string {
	// An ancestor package imports this module before it binds its own names, so a child
	// reads the module that declares the type: the generated module, or the `@py
	// include` module of a hand-written type.
	if strings.HasPrefix(toPythonModulePath(data.OutputPath)+".", modulePath+".") {
		if !omit.IsSkipped(typ, "py") {
			alias := data.imports.addModuleImport(modulePath, data.GeneratedModule)
			return fmt.Sprintf("%s.%s", alias, typeName)
		}
		if module := domain.GetStringFromType(typ, "py", "include"); module != "" {
			return data.imports.addModuleImport(toPythonModulePath(module), typeName)
		}
	}
	parts := strings.Split(modulePath, ".")
	if len(parts) >= 2 {
		parentPath := strings.Join(parts[:len(parts)-1], ".")
		moduleName := parts[len(parts)-1]
		alias := data.imports.addModuleImport(parentPath, moduleName)
		return fmt.Sprintf("%s.%s", alias, typeName)
	}
	// Fallback for single-level module path (rare case)
	alias := data.imports.addModuleImport("", modulePath)
	return fmt.Sprintf("%s.%s", alias, typeName)
}

func typeToPython(
	typeRef resolution.TypeRef,
	table *resolution.Table,
	data *templateData,
) string {
	// Handle type parameter references (e.g., V, Details in Status<Details?, V>)
	if typeRef.IsTypeParam() && typeRef.TypeParam != nil {
		tp := typeRef.TypeParam
		// Type params with defaults are substituted with their default value
		if tp.HasDefault() && tp.Default != nil {
			return typeToPython(*tp.Default, table, data)
		}
		return tp.Name
	}

	if resolution.IsPrimitive(typeRef.Name) {
		return primitiveToPython(typeRef.Name, data)
	}

	if pyType, ok := collectionToPython(typeRef, table, data); ok {
		return pyType
	}

	resolved, ok := typeRef.Resolve(table)
	if !ok {
		data.imports.addTyping("Any")
		return "Any"
	}

	pyName := getPyName(resolved)
	pyName = importLocalHand(resolved, pyName, data)
	switch form := resolved.Form.(type) {
	case resolution.StructForm:
		pyName = importedName(resolved, pyName, table, data)
		return pyName + typeArgsToPython(resolved, typeRef.TypeArgs, table, data)
	case resolution.AliasForm:
		if target, ok := boundAliasTarget(form, typeRef.TypeArgs); ok {
			return typeToPython(target, table, data)
		}
		return importedName(resolved, pyName, table, data)
	case resolution.EnumForm, resolution.DistinctForm, resolution.UnionForm:
		return importedName(resolved, pyName, table, data)
	default:
		data.imports.addTyping("Any")
		return "Any"
	}
}

// boundAliasTarget returns the target of the alias form with args substituted, and
// true when a use of the alias with args names that target instead of the alias. A
// generic TypeAlias binds its arguments in the order its type variables first appear
// in the target, not in the declared order, so a use that binds a type parameter
// without a default names the target.
func boundAliasTarget(
	form resolution.AliasForm,
	args []resolution.TypeRef,
) (resolution.TypeRef, bool) {
	args = trimNilTypeArgs(args)
	if !slices.ContainsFunc(
		form.TypeParams[:min(len(args), len(form.TypeParams))],
		func(tp resolution.TypeParam) bool { return !tp.HasDefault() },
	) {
		return resolution.TypeRef{}, false
	}
	return resolution.SubstituteTypeRef(
		form.Target,
		resolution.TypeArgMap(form.TypeParams, args),
	), true
}

// importedName returns pyName, imported from the output module of resolved when
// resolved is in another file.
func importedName(
	resolved resolution.Type,
	pyName string,
	table *resolution.Table,
	data *templateData,
) string {
	if data.declares(resolved) {
		return pyName
	}
	var outputPath string
	if _, isEnum := resolved.Form.(resolution.EnumForm); isEnum {
		outputPath = enum.FindOutputPath(resolved, table, "py")
	} else {
		outputPath = output.GetPath(resolved, "py")
	}
	if outputPath == "" {
		outputPath = resolved.Namespace
	}
	modulePath := toPythonModulePath(outputPath)
	return addCrossNamespaceImport(resolved, modulePath, pyName, data)
}

func typeRefToPythonAlias(
	typeRef resolution.TypeRef,
	table *resolution.Table,
	data *templateData,
) string {
	if pyType, ok := collectionToPython(typeRef, table, data); ok {
		return pyType
	}
	resolved, ok := typeRef.Resolve(table)
	if !ok {
		return typeToPython(typeRef, table, data)
	}

	_, isStruct := resolved.Form.(resolution.StructForm)
	if !isStruct {
		return typeToPython(typeRef, table, data)
	}

	// getPyName applies the @py name directive, for example GoStatus to Status.
	pyName := getPyName(resolved)
	pyName = importLocalHand(resolved, pyName, data)
	var baseName string
	if !data.declares(resolved) {
		outputPath := output.GetPath(resolved, "py")
		if outputPath == "" {
			outputPath = resolved.Namespace
		}
		modulePath := toPythonModulePath(outputPath)
		baseName = addCrossNamespaceImport(resolved, modulePath, pyName, data)
	} else {
		baseName = pyName
	}

	args := trimNilTypeArgs(typeRef.TypeArgs)
	if len(args) == 0 {
		return baseName
	}

	// Build type arguments for generic: Status[Details] or Status[Details, Data]
	var typeArgs []string
	for _, arg := range args {
		typeArgs = append(typeArgs, typeToPython(arg, table, data))
	}
	return fmt.Sprintf("%s[%s]", baseName, strings.Join(typeArgs, ", "))
}

// typeArgsToPython renders the type argument list a reference to the generic struct or
// alias resolved passes, or the empty string when it passes none. Arguments bound to a
// defaulted type parameter are dropped, as Python declares only the others.
func typeArgsToPython(
	resolved resolution.Type,
	typeArgs []resolution.TypeRef,
	table *resolution.Table,
	data *templateData,
) string {
	params := resolution.TypeParams(resolved.Form)
	var args []string
	for i, arg := range trimNilTypeArgs(typeArgs) {
		if i < len(params) && params[i].HasDefault() {
			continue
		}
		args = append(args, typeToPython(arg, table, data))
	}
	if len(args) == 0 {
		return ""
	}
	return "[" + strings.Join(args, ", ") + "]"
}

// trimNilTypeArgs drops trailing nil type arguments, so the generic uses its type
// parameter defaults. Go sends a nil argument as an empty struct, which None rejects.
func trimNilTypeArgs(args []resolution.TypeRef) []resolution.TypeRef {
	for len(args) > 0 && args[len(args)-1].Name == "nil" {
		args = args[:len(args)-1]
	}
	return args
}

func toPythonModulePath(repoPath string) string {
	prefixes := []string{
		"client/py/",
		"alamos/py/",
		"freighter/py/",
		"x/py/",
	}

	path := repoPath
	for _, prefix := range prefixes {
		if after, ok := strings.CutPrefix(path, prefix); ok {
			path = after
			break
		}
	}

	return strings.ReplaceAll(path, "/", ".")
}

func primitiveToPython(primitive string, data *templateData) string {
	mapping := primitiveMapper.Map(primitive)
	if mapping.TargetType == "any" {
		data.imports.addTyping("Any")
		return "Any"
	}
	for _, imp := range mapping.Imports {
		switch imp.Category {
		case "uuid":
			data.imports.addUUID(imp.Name)
		case "typing":
			data.imports.addTyping(imp.Name)
		case "pydantic":
			data.imports.addPydantic(imp.Name)
		case "synnax":
			data.imports.addSynnax(imp.Name)
		case "codec":
			data.imports.addCodec(imp.Name)
		}
	}
	return mapping.TargetType
}

type importManager struct {
	// reserved holds the field and TypeVar names in the file, which a module import
	// must not bind.
	reserved set.Set[string]
	uuid     []string
	typing   []string
	enum     []string
	pydantic []string
	// field is the name pydantic's Field is imported as. It differs from "Field" when
	// the file declares a type of that name.
	field  string
	synnax []string
	// resource holds imports from synnax.resource.
	resource []string
	// codec holds imports from x.codec.
	codec []string
	// modules holds module imports (for "from parent import module").
	modules []moduleImportData
}

func newImportManager() *importManager {
	return &importManager{
		reserved: make(set.Set[string]),
		field:    "Field",
	}
}

// reserve marks name as bound in the file, so a module import takes an alias instead.
func (m *importManager) reserve(name string) {
	m.reserved.Add(name)
}

func (m *importManager) addUUID(name string) {
	if !lo.Contains(m.uuid, name) {
		m.uuid = append(m.uuid, name)
	}
}

func (m *importManager) addTyping(name string) {
	if !lo.Contains(m.typing, name) {
		m.typing = append(m.typing, name)
	}
}

func (m *importManager) addEnum(name string) {
	if !lo.Contains(m.enum, name) {
		m.enum = append(m.enum, name)
	}
}

func (m *importManager) addPydantic(name string) {
	if !lo.Contains(m.pydantic, name) {
		m.pydantic = append(m.pydantic, name)
	}
}

// addField imports pydantic's Field and returns the name to call it by.
func (m *importManager) addField() string {
	m.addPydantic("Field")
	return m.field
}

// addSensitiveModel imports SensitiveModel and returns the name to call it by.
func (m *importManager) addSensitiveModel() string {
	return m.addModuleImport("x.sensitive", "SensitiveModel")
}

func (m *importManager) addSynnax(name string) {
	if !lo.Contains(m.synnax, name) {
		m.synnax = append(m.synnax, name)
	}
}

func (m *importManager) addCodec(name string) {
	if !lo.Contains(m.codec, name) {
		m.codec = append(m.codec, name)
	}
}

func (m *importManager) addResource(name string) {
	if !lo.Contains(m.resource, name) {
		m.resource = append(m.resource, name)
	}
}

// generatedImportNames holds every name the generator itself imports from typing,
// pydantic, uuid, enum, the resource ID and x.codec. A module import never binds one of
// them, because the generator may add that import later in the same file.
var generatedImportNames = set.New(
	"Annotated", "Any", "BaseModel", "Bytes", "ConfigDict", "Field", "ID",
	"IntEnum", "JsonValue", "Literal", "Tuple", "TypeAlias", "TypeVar", "UUID", "uuid4",
)

// bound reports whether name is reserved or already imported in the file.
func (m *importManager) bound(name string) bool {
	if m.reserved.Contains(name) || generatedImportNames.Contains(name) {
		return true
	}
	for _, names := range [][]string{
		m.uuid, m.typing, m.enum, m.pydantic, m.synnax, m.resource, m.codec,
	} {
		if lo.Contains(names, name) {
			return true
		}
	}
	return lo.ContainsBy(
		m.modules,
		func(mod moduleImportData) bool { return mod.Alias == name },
	)
}

// addModuleImport adds `from parentPath import moduleName` and returns the name that
// binds it. A name that bound reports gets underscore suffixes until it is free.
func (m *importManager) addModuleImport(parentPath, moduleName string) string {
	for _, mod := range m.modules {
		if mod.Parent == parentPath && mod.Module == moduleName {
			return mod.Alias
		}
	}
	alias := moduleName
	for m.bound(alias) {
		alias += "_"
	}

	m.modules = append(m.modules, moduleImportData{
		Module: moduleName,
		Parent: parentPath,
		Alias:  alias,
	})
	return alias
}

// AddImport implements resolver.ImportAdder interface.
// It routes imports to the appropriate category-specific method.
func (m *importManager) AddImport(category, path, name string) {
	switch category {
	case "uuid":
		m.addUUID(name)
	case "typing":
		m.addTyping(name)
	case "enum":
		m.addEnum(name)
	case "pydantic":
		m.addPydantic(name)
	case "synnax":
		m.addSynnax(name)
	case "resource":
		m.addResource(name)
	case "internal":
		// For cross-namespace imports, use module imports
		// Note: the alias is returned but not used here; type references
		// use addCrossNamespaceImport which handles aliasing properly
		_ = m.addModuleImport(path, name)
	}
}

// outputOf returns the Python output of typ. An enum with no output of its own takes
// the output of a struct in its schema.
func outputOf(typ resolution.Type, table *resolution.Table) string {
	if _, isEnum := typ.Form.(resolution.EnumForm); isEnum {
		return enum.FindOutputPath(typ, table, "py")
	}
	return output.GetPath(typ, "py")
}

// declares reports whether the file declares typ, which holds when typ has the file's
// output. Two schemas may share one output.
func (d *templateData) declares(typ resolution.Type) bool {
	return outputOf(typ, d.table) == d.OutputPath
}

type templateData struct {
	imports    *importManager
	Resource   *resourceData
	Namespace  string
	OutputPath string
	// table resolves the types that the file references.
	table *resolution.Table
	// GeneratedModule is the module name of each generated file.
	GeneratedModule string
	Structs         []structData
	Enums           []enumData
	TypeDefs        []typeDefData
	SortedDecls     []sortedDeclData
	TypeVars        []typeVarData
	RebuildModels   []string
	// missingIncludes holds the hand-written types referenced in this namespace that
	// declare no @py include module, so generation fails.
	missingIncludes set.Set[string]
}

type sortedDeclData struct {
	TypeDef   typeDefData
	Struct    structData
	Union     unionData
	IsTypeDef bool
	IsStruct  bool
	IsUnion   bool
}

type typeDefData struct {
	// Name is the type definition name.
	Name string
	// BaseType is the Python base type (e.g., "int", "str").
	BaseType string
	// IsDistinct indicates whether to use NewType (true) or TypeAlias (false).
	// Currently always false.
	IsDistinct bool
}

type resourceData struct {
	TypeName   string
	KeyType    string
	StructName string
}

func (d *templateData) UUIDImports() []string { return d.imports.uuid }
func (d *templateData) TypingImports() []string {
	if len(d.TypeVars) == 0 {
		return d.imports.typing
	}
	return append(slices.Clone(d.imports.typing), "TypeVar")
}
func (d *templateData) EnumImports() []string { return d.imports.enum }
func (d *templateData) PydanticImports() []string {
	return lo.Map(d.imports.pydantic, func(name string, _ int) string {
		if name == "Field" && d.imports.field != name {
			return name + " as " + d.imports.field
		}
		return name
	})
}
func (d *templateData) SynnaxImports() []string   { return d.imports.synnax }
func (d *templateData) ResourceImports() []string { return d.imports.resource }
func (d *templateData) CodecImports() []string    { return d.imports.codec }

func (d *templateData) ModuleImports() []moduleImportData { return d.imports.modules }

type typeParamData struct {
	// Name is the TypeVar name (e.g., "V").
	Name string
	// Constraint is the Python bound type, or empty.
	Constraint string
	// IsOptional is true if optional (defaults to JsonValue).
	IsOptional bool
	// Default is the Python type used when the type argument is omitted, or empty.
	Default string
}

type typeVarData struct {
	Name       string
	Constraint string
	// Default is the Python type used when the type argument is omitted, or empty.
	Default string
}

type structData struct {
	Name         string
	Doc          string
	PyName       string
	AliasOf      string
	KeyField     string
	Fields       []fieldData
	TypeParams   []typeParamData
	ExtendsNames []string
	Skip         bool
	IsAlias      bool
	IsGeneric    bool
	HasExtends   bool
	// Base is the base class of a struct with no parents.
	Base string
	// ModelConfig is the pydantic model_config of the class, or empty for none.
	ModelConfig string
	// Validators is the validator methods at the end of the class body, or empty.
	Validators string
	// After is the declarations that follow the class, or empty.
	After string
}

// modelConfig returns the model_config of a class whose fields have keyword aliases,
// that decodes strictly, or that has a field in a namespace Pydantic protects.
func modelConfig(hasAlias, strict, protected bool) string {
	var opts []string
	if hasAlias {
		opts = append(opts, "populate_by_name=True")
	}
	if strict {
		opts = append(opts, `extra="forbid"`)
	}
	if protected {
		opts = append(opts, "protected_namespaces=()")
	}
	if len(opts) == 0 {
		return ""
	}
	return "ConfigDict(" + strings.Join(opts, ", ") + ")"
}

type fieldData struct {
	Name       string
	Alias      string
	Doc        string
	PyType     string
	Default    string
	IsOptional bool
}

type enumData struct {
	Name          string
	LiteralValues string
	Values        []enumValueData
	IsIntEnum     bool
}

type enumValueData struct {
	Name      string
	Value     string
	IntValue  int64
	IsIntEnum bool
}

type moduleImportData struct {
	// Module is the module name to import (e.g., "status").
	Module string
	// Parent is the parent path to import from (e.g., "synnax").
	Parent string
	// Alias is the alias for the module (e.g., "color_" to avoid field name conflicts).
	Alias string
}

func googleDocstring(docText string, fields []fieldData) string {
	fds := make([]doc.FieldDoc, 0, len(fields))
	for _, f := range fields {
		if f.Doc != "" {
			fds = append(fds, doc.FieldDoc{Name: f.Name, Doc: f.Doc})
		}
	}
	return doc.FormatPyDocstringGoogle(docText, fds)
}

func formatGoogleDocstring(s structData) string {
	return googleDocstring(s.Doc, s.Fields)
}

func hasDocumentation(s structData) bool {
	return s.Doc != "" ||
		lo.ContainsBy(s.Fields, func(f fieldData) bool { return f.Doc != "" })
}

// formatVariantDocstring renders a union variant's summary docstring. A variant
// inherits its fields from the union base and payload classes, which carry the
// field-level docs, so the variant docstring is a bare summary with no
// Attributes section.
func formatVariantDocstring(v unionVariantData) string {
	return googleDocstring(v.Doc, nil)
}

// typeParamList returns the PEP 695 type parameter list of a class, such as
// "[T: Bound = Default]", or empty for a class with no type parameters.
func typeParamList(params []typeParamData) string {
	if len(params) == 0 {
		return ""
	}
	return "[" + strings.Join(lo.Map(params, func(p typeParamData, _ int) string {
		s := p.Name
		if p.Constraint != "" {
			s += ": " + p.Constraint
		}
		if p.Default != "" {
			s += " = " + p.Default
		}
		return s
	}), ", ") + "]"
}

// fieldName returns the Python attribute name for a schema field: its snake_case wire
// key, escaped when it collides with a Python keyword or a BaseModel attribute.
func fieldName(name string) string {
	return keywords.EscapeField(casing.FieldSnake(name))
}

func toScreamingSnake(s string) string {
	return strings.ToUpper(lo.SnakeCase(s))
}

var templateFuncs = template.FuncMap{
	"join":                   strings.Join,
	"upper":                  strings.ToUpper,
	"screamingSnake":         toScreamingSnake,
	"formatGoogleDocstring":  formatGoogleDocstring,
	"hasDocumentation":       hasDocumentation,
	"formatVariantDocstring": formatVariantDocstring,
	"pyDocComment":           doc.FormatPyComment,
	"typeParamList":          typeParamList,
	"fieldName":              fieldName,
}

var fileTemplate = template.Must(
	template.New("python").
		Funcs(templateFuncs).
		Parse(`# Code generated by Oracle. DO NOT EDIT.

from __future__ import annotations
{{- template "imports" . }}
{{- range .TypeDefs }}
{{- if .IsDistinct }}

{{ .Name }} = NewType("{{ .Name }}", {{ .BaseType }})
{{- else }}

{{ .Name }}: TypeAlias = {{ .BaseType }}
{{- end }}
{{- end }}
{{- range .Enums }}
{{- if .IsIntEnum }}


class {{ .Name }}(IntEnum):
{{- range .Values }}
    {{ .Name }} = {{ .IntValue }}
{{- end }}
{{- else }}
{{- $enumName := .Name }}
{{- range .Values }}

{{ screamingSnake $enumName }}_{{ upper .Name }}: Literal["{{ .Value }}"] = "{{ .Value }}"
{{- end }}


{{ .Name }} = Literal[{{ .LiteralValues }}]
{{- end }}
{{- end }}
{{- range .TypeVars }}

{{ .Name }} = TypeVar("{{ .Name }}"{{ if .Constraint }}, bound={{ .Constraint }}{{ end }}{{ if .Default }}, default={{ .Default }}{{ end }})
{{- end }}
{{- range .SortedDecls }}
{{- if .IsTypeDef }}
{{- if .TypeDef.IsDistinct }}

{{ .TypeDef.Name }} = NewType("{{ .TypeDef.Name }}", {{ .TypeDef.BaseType }})
{{- else }}

{{ .TypeDef.Name }}: TypeAlias = {{ .TypeDef.BaseType }}
{{- end }}
{{- else if .IsStruct }}
{{- with .Struct }}
{{- if not .Skip }}
{{- if .IsAlias }}


{{ .PyName }} = {{ .AliasOf }}
{{- else if .HasExtends }}


class {{ .PyName }}{{ typeParamList .TypeParams }}({{ range $i, $n := .ExtendsNames }}{{ if $i }}, {{ end }}{{ $n }}{{ end }}):
{{- if hasDocumentation . }}
{{ formatGoogleDocstring . }}
{{- end }}
{{- if .ModelConfig }}
    model_config = {{ .ModelConfig }}
{{ end }}
{{- if or .Fields .KeyField .Validators }}
{{- range .Fields }}
    {{ .Name }}: {{ .PyType }}{{ .Default }}
{{- end }}
{{- if .KeyField }}

    @_override
    def __hash__(self) -> int:
        return hash(self.{{ .KeyField }})
{{- end }}
{{- if .Validators }}
{{- if or .Fields .KeyField (hasDocumentation .) }}
{{ end }}
{{ .Validators }}
{{- end }}
{{- else if not (hasDocumentation .) }}
    pass
{{- end }}
{{- else }}


class {{ .PyName }}{{ typeParamList .TypeParams }}({{ .Base }}):
{{- if hasDocumentation . }}
{{ formatGoogleDocstring . }}
{{- end }}
{{- if .ModelConfig }}
    model_config = {{ .ModelConfig }}
{{ end }}
{{- range .Fields }}
    {{ .Name }}: {{ .PyType }}{{ .Default }}
{{- end }}
{{- if .KeyField }}

    @_override
    def __hash__(self) -> int:
        return hash(self.{{ .KeyField }})
{{- end }}
{{- if .Validators }}

{{ .Validators }}
{{- end }}
{{- if and (not .Fields) (not .KeyField) (not (hasDocumentation .)) (not .ModelConfig) }}
    pass
{{- end }}
{{- end }}
{{- if .After }}


{{ .After }}
{{- end }}
{{- end }}
{{- end }}
{{- else if .IsUnion }}
{{- with .Union }}
{{- $disc := .DiscName }}
{{- $discAlias := .DiscAlias }}
{{- $field := .Field }}
{{- range .Variants }}


class {{ .ClassName }}({{ range $i, $p := .Parents }}{{ if $i }}, {{ end }}{{ $p }}{{ end }}):
{{- if .Doc }}
{{ formatVariantDocstring . }}
{{- end }}
{{- if .ModelConfig }}
    model_config = {{ .ModelConfig }}
{{ end }}
    {{ $disc }}: Literal["{{ .Value }}"] = {{ if $discAlias }}{{ $field }}(default="{{ .Value }}", alias="{{ $discAlias }}"){{ else }}"{{ .Value }}"{{ end }}
{{- range .Fields }}
    {{ .Name }}: {{ .PyType }}{{ .Default }}
{{- end }}
{{- end }}


{{ if .Doc }}{{ pyDocComment .Doc }}
{{ end -}}
{{ .Name }} = Annotated[
    {{ range $i, $v := .Variants }}{{ if $i }} | {{ end }}{{ $v.ClassName }}{{ end }},
    {{ .Field }}(discriminator="{{ .DiscName }}"),
]
{{- end }}
{{- end }}
{{- end }}
{{- if .RebuildModels }}

{{ range .RebuildModels }}
{{ . }}.model_rebuild()
{{- end }}
{{- end }}
{{- if .Resource }}


TYPE_RESOURCE_ID = ID(type="{{ .Resource.TypeName }}")


def resource_id(key: {{ .Resource.KeyType }}) -> ID:
    return ID(type="{{ .Resource.TypeName }}", key=str(key))
{{- end }}
{{ define "imports" }}
{{- if .UUIDImports }}
from uuid import {{ join .UUIDImports ", " }}
{{- end }}
{{- if .TypingImports }}
from typing import {{ join .TypingImports ", " }}
{{- end }}
{{- if .EnumImports }}
from enum import {{ join .EnumImports ", " }}
{{- end }}
{{- if .PydanticImports }}
from pydantic import {{ join .PydanticImports ", " }}
{{- end }}
{{- if .SynnaxImports }}
from synnax.telem import {{ join .SynnaxImports ", " }}
{{- end }}
{{- if .ResourceImports }}
from synnax.resource import {{ join .ResourceImports ", " }}
{{- end }}
{{- if .CodecImports }}
from x.codec import {{ join .CodecImports ", " }}
{{- end }}
{{- range .ModuleImports }}
{{- if eq .Module .Alias }}
from {{ .Parent }} import {{ .Module }}
{{- else }}
from {{ .Parent }} import {{ .Module }} as {{ .Alias }}
{{- end }}
{{- end }}
{{- end }}`),
)

// isWrappedScalar reports whether the array element el takes the distinct type
// constructor of elem: an integer, a float, or a string, but not a UUID.
func isWrappedScalar(
	elem resolution.TypeRef,
	el resolution.ExpressionValue,
	table *resolution.Table,
) bool {
	scalar := el.Kind == resolution.ValueKindInt ||
		el.Kind == resolution.ValueKindFloat ||
		el.Kind == resolution.ValueKindString
	_, isUUID := uuidLiteral(elem, el, table)
	return scalar && !isUUID
}
