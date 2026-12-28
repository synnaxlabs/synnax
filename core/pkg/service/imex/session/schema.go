// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package session

import (
	_ "embed"
	"encoding/json/v2"
	"maps"
	"slices"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	projectversions "github.com/synnaxlabs/synnax/pkg/service/project/versions"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/jsonschema"
	"github.com/synnaxlabs/x/set"
)

// recordSchemas is the JSON Schema document that Oracle writes for the records of the
// files (imex.Format.Definition).
//
//go:embed records.schema.gen.json
var recordSchemas []byte

const (
	versionField = "version"
	typeField    = "type"
	nameField    = "name"
	formatField  = "format"
)

// Schema returns one JSON Schema for every JSON file of a tree, in the form that an
// export writes today for the types of registry. The type in a file picks the schema of
// the file. Schema accepts no version but the one of today, and no field that a file
// does not hold.
func Schema(registry *imex.Service) (jsonschema.Schema, error) {
	var root jsonschema.Schema
	if err := json.Unmarshal(recordSchemas, &root); err != nil {
		return jsonschema.Schema{}, err
	}
	root.Title, root.Description = "Synnax tree file", ""
	root.Types = jsonschema.Types{jsonschema.TypeObject}
	b := schemaBuilder{root: &root, formats: registry.Formats()}
	parts := make(set.Set[string])
	for _, format := range b.formats {
		if format.Part != nil {
			parts.Add(string(format.Part.Type))
		}
	}
	for _, typ := range slices.Sorted(maps.Keys(b.formats)) {
		format := b.formats[typ]
		if format.Definition == "" || parts.Contains(typ) {
			continue
		}
		file, err := b.file(typ, format)
		if err != nil {
			return jsonschema.Schema{}, errors.Wrap(err, typ)
		}
		if err = b.add(typ, file); err != nil {
			return jsonschema.Schema{}, err
		}
	}
	proj, err := b.named()
	if err != nil {
		return jsonschema.Schema{}, err
	}
	if err = errors.Join(
		b.setHeaders(proj, string(resource.TypeProject), projectversions.Latest),
		b.add(string(resource.TypeProject), proj),
		b.addTypeless(),
	); err != nil {
		return jsonschema.Schema{}, err
	}
	return root, nil
}

// schemaBuilder adds the schemas of files to root, which holds the ones of the records.
type schemaBuilder struct {
	root *jsonschema.Schema
	// formats holds the format of each type of the registry.
	formats map[string]imex.Format
}

// file returns the schema of a file of a tree whose type is typ. A record that is a
// union has one schema for each of its variants.
func (b *schemaBuilder) file(
	typ string,
	format imex.Format,
) (*jsonschema.Schema, error) {
	def, err := b.definition(format)
	if err != nil {
		return nil, err
	}
	if err = b.checkFields(format, def); err != nil {
		return nil, err
	}
	if def.AllOf == nil {
		return b.record(typ, format, def)
	}
	union := *def
	union.AllOf = make([]*jsonschema.Schema, 0, len(def.AllOf))
	for _, arm := range def.AllOf {
		name, _ := arm.Then.DefName()
		variant, err := b.record(typ, format, b.root.Defs[name])
		if err != nil {
			return nil, err
		}
		name = "file." + name
		b.root.Defs[name] = variant
		union.AllOf = append(union.AllOf, &jsonschema.Schema{
			If: arm.If, Then: &jsonschema.Schema{Ref: jsonschema.DefRef(name)},
		})
	}
	return &union, nil
}

// checkFields returns an error when format takes away a field that def, the schema of
// its record, does not hold, or adds one that def holds and format does not take away.
func (b *schemaBuilder) checkFields(
	format imex.Format,
	def *jsonschema.Schema,
) error {
	held := set.New(slices.Collect(maps.Keys(def.Properties))...)
	for _, arm := range def.AllOf {
		name, _ := arm.Then.DefName()
		held.Add(slices.Collect(maps.Keys(b.root.Defs[name].Properties))...)
	}
	for _, name := range format.Absent {
		if !held.Contains(name) {
			return errors.Newf("%s has no field %q to take away",
				format.Definition, name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(format.Added)) {
		if held.Contains(name) && !slices.Contains(format.Absent, name) {
			return errors.Newf("%s has the added field %q", format.Definition, name)
		}
	}
	return nil
}

// definition returns the schema of a record whose file has format.
func (b *schemaBuilder) definition(format imex.Format) (*jsonschema.Schema, error) {
	def, ok := b.root.Defs[format.Definition]
	if !ok {
		return nil, errors.Newf("there is no schema %q", format.Definition)
	}
	return def, nil
}

// dropFields returns a copy of def that has no field that drop reports.
func dropFields(
	def *jsonschema.Schema,
	drop func(field string) bool,
) *jsonschema.Schema {
	out := *def
	out.Required = slices.DeleteFunc(slices.Clone(def.Required), drop)
	out.Properties = lo.OmitBy(
		def.Properties,
		func(name string, _ *jsonschema.Schema) bool { return drop(name) },
	)
	return &out
}

// record returns the schema of a file of a tree that holds a record of the schema def.
func (b *schemaBuilder) record(
	typ string,
	format imex.Format,
	def *jsonschema.Schema,
) (*jsonschema.Schema, error) {
	rec := dropFields(def, func(name string) bool {
		return slices.Contains(format.Absent, name)
	})
	maps.Copy(rec.Properties, format.Added)
	if typ == string(rulePart.Type) {
		// The place of a rule says what it is for, so it has no name.
		require(rec, ruleFields...)
	} else {
		if _, ok := rec.Properties[nameField]; !ok {
			rec.Properties[nameField] = nonEmpty()
		}
		require(rec, nameField)
	}
	if len(format.Builtins) > 0 {
		builtin := &jsonschema.Schema{
			Description: "builtin is the name that the built-in record ships with.",
		}
		for _, name := range slices.Sorted(maps.Keys(format.Builtins)) {
			value, err := jsonschema.Value(name)
			if err != nil {
				return nil, err
			}
			builtin.Enum = append(builtin.Enum, value)
		}
		rec.Properties[imex.BuiltinField] = builtin
	}
	if format.Text != (imex.TextFile{}) {
		if err := b.dropText(rec, format.Text); err != nil {
			return nil, err
		}
	}
	file := rec
	if format.List != "" {
		var err error
		if file, err = b.list(format, rec); err != nil {
			return nil, err
		}
	}
	if err := b.setHeaders(file, typ, format.Version); err != nil {
		return nil, err
	}
	return file, nil
}

// list returns the schema of a file with format that holds a list of records, each one
// of the schema entry.
func (b *schemaBuilder) list(
	format imex.Format,
	entry *jsonschema.Schema,
) (*jsonschema.Schema, error) {
	name := format.Definition + ".entry"
	b.root.Defs[name] = entry
	list := object(map[string]*jsonschema.Schema{format.List: {
		Types: jsonschema.Types{jsonschema.TypeArray},
		Items: &jsonschema.Schema{Ref: jsonschema.DefRef(name)},
	}}, format.List)
	parts := ruleParts(format)
	if format.Part != nil {
		parts = append(parts, *format.Part)
	}
	for _, p := range parts {
		if err := b.addPart(list, entry, format.List, p); err != nil {
			return nil, err
		}
	}
	return list, nil
}

// named returns the schema of the file of a folder or a project, which holds a name and
// can hold a retention rule.
func (b *schemaBuilder) named() (*jsonschema.Schema, error) {
	file := object(map[string]*jsonschema.Schema{nameField: nonEmpty()}, nameField)
	return file, b.addPart(file, file, "", rulePart)
}

// addPart gives entry the field of the part p, and file the version of its parts. entry
// is an entry of the list entries of file, or file itself when entries is empty.
func (b *schemaBuilder) addPart(
	file, entry *jsonschema.Schema,
	entries string,
	p imex.Part,
) error {
	format := b.formats[string(p.Type)]
	def, err := b.definition(format)
	if err != nil {
		return err
	}
	if err = b.checkFields(format, def); err != nil {
		return err
	}
	version, err := jsonschema.Value(format.Version)
	if err != nil {
		return err
	}
	name := format.Definition + ".part"
	part := dropFields(def, func(field string) bool {
		return slices.Contains(format.Absent, field) || p.Outside(field)
	})
	maps.Copy(part.Properties, format.Added)
	if p.Type == rulePart.Type {
		require(part, ruleFields...)
	}
	b.root.Defs[name] = part
	entry.Properties[p.Field] = &jsonschema.Schema{Ref: jsonschema.DefRef(name)}
	file.Properties[p.VersionField()] = &jsonschema.Schema{
		Description: p.VersionField() + " is the version of the form of each " +
			p.Field + ". A file with a " + p.Field + " must hold it.",
		Const: version,
	}
	holds := &jsonschema.Schema{
		Types:    jsonschema.Types{jsonschema.TypeObject},
		Required: []string{p.Field},
	}
	if entries != "" {
		holds = &jsonschema.Schema{
			Properties: map[string]*jsonschema.Schema{entries: {
				Types: jsonschema.Types{jsonschema.TypeArray}, Contains: holds,
			}},
			Required: []string{entries},
		}
	}
	file.AllOf = append(file.AllOf, &jsonschema.Schema{
		If: holds, Then: &jsonschema.Schema{Required: []string{p.VersionField()}},
	})
	return nil
}

// dropText takes the field that holds the text of t out of the schema of rec: the one
// in the variant with a text. Several records can share that variant, so the field can
// be gone.
func (b *schemaBuilder) dropText(rec *jsonschema.Schema, t imex.TextFile) error {
	union, _, _ := strings.Cut(t.Union, ".")
	if field, ok := rec.Properties[union]; ok {
		name, _ := field.DefName()
		if variant, ok := b.root.Defs[name+"."+t.Variant]; ok {
			held, _, _ := strings.Cut(strings.TrimPrefix(t.Path, union+"."), ".")
			delete(variant.Properties, held)
			return nil
		}
	}
	return errors.Newf("the schema holds no variant %q at %s", t.Variant, t.Union)
}

// setHeaders gives file the version and the type that a file starts with.
func (*schemaBuilder) setHeaders(
	file *jsonschema.Schema,
	typ string,
	version imex.Version,
) error {
	v, err := jsonschema.Value(version)
	if err != nil {
		return err
	}
	t, err := jsonschema.Value(typ)
	if err != nil {
		return err
	}
	file.Properties[versionField] = &jsonschema.Schema{
		Description: "version is the version of the form of the file.", Const: v,
	}
	file.Properties[typeField] = &jsonschema.Schema{
		Description: "type is the type of the record.", Const: t,
	}
	require(file, versionField, typeField)
	return nil
}

// add makes root use the schema file for each file whose type is typ.
func (b *schemaBuilder) add(typ string, file *jsonschema.Schema) error {
	value, err := jsonschema.Value(typ)
	if err != nil {
		return err
	}
	name := "file." + typ
	b.root.Defs[name] = file
	if b.root.Properties == nil {
		b.root.Properties = map[string]*jsonschema.Schema{typeField: {}}
	}
	types := b.root.Properties[typeField]
	types.Enum = append(types.Enum, value)
	b.root.AllOf = append(b.root.AllOf, &jsonschema.Schema{
		If: &jsonschema.Schema{
			Properties: map[string]*jsonschema.Schema{typeField: {Const: value}},
			Required:   []string{typeField},
		},
		Then: &jsonschema.Schema{Ref: jsonschema.DefRef(name)},
	})
	return nil
}

// addTypeless adds the schemas of the two files that hold no type: the one at the root
// of a tree, and the one with the name of a folder.
func (b *schemaBuilder) addTypeless() error {
	header, err := imex.TreeFormat()
	if err != nil {
		return err
	}
	format, err := jsonschema.Value(header)
	if err != nil {
		return err
	}
	folder, err := b.named()
	if err != nil {
		return err
	}
	never := &jsonschema.Schema{Never: true}
	b.root.AllOf = append(b.root.AllOf, &jsonschema.Schema{
		If: &jsonschema.Schema{
			Properties: map[string]*jsonschema.Schema{typeField: never},
			Required:   []string{formatField},
		},
		Then: &jsonschema.Schema{Const: format},
	}, &jsonschema.Schema{
		If: &jsonschema.Schema{Properties: map[string]*jsonschema.Schema{
			typeField: never, formatField: never,
		}},
		Then: folder,
	})
	return nil
}

// object returns the schema of an object with only the fields of properties.
func object(
	properties map[string]*jsonschema.Schema,
	required ...string,
) *jsonschema.Schema {
	return &jsonschema.Schema{
		Types:                jsonschema.Types{jsonschema.TypeObject},
		Properties:           properties,
		Required:             required,
		AdditionalProperties: &jsonschema.Schema{Never: true},
	}
}

// nonEmpty returns the schema of a text that is not empty.
func nonEmpty() *jsonschema.Schema {
	return &jsonschema.Schema{
		Types: jsonschema.Types{jsonschema.TypeString}, MinLength: new(int64(1)),
	}
}

// require makes each of fields a required field of s.
func require(s *jsonschema.Schema, fields ...string) {
	for _, f := range fields {
		if !slices.Contains(s.Required, f) {
			s.Required = append(s.Required, f)
		}
	}
}
