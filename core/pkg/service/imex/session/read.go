// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package session

import (
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	projectversions "github.com/synnaxlabs/synnax/pkg/service/project/versions"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// folderTypes are the types of the records in each folder that an apply reads.
var folderTypes = lo.GroupBy(
	slices.Sorted(maps.Keys(typeFolders)),
	func(t resource.Type) string { return typeFolders[t] },
)

// unitFiles are the records that the files of one unit of a tree hold. A unit is one
// project, or the global records.
type unitFiles struct {
	// folder is the path of the unit in the tree, or "" for the global records.
	folder string
	// name is the name of the project, or "" for the global records.
	name    string
	records []fileRecord
	// rule is the retention rule of the project, or of the whole Core for the global
	// records, or nil.
	rule *fileRecord
	// folderRules are the retention rules of the folders of channels. The folders of
	// each one end with its own.
	folderRules []fileRecord
}

// fileRecord is one record that a file of a tree holds, as an export writes it today.
type fileRecord struct {
	// text is the text of the file of the record alone. It can lack the key of a part
	// that env holds (liftedFile).
	text string
	// file is the path of the file from the root of the tree.
	file string
	// entry is the path of the record in a file with a list of records, or nil when the
	// file holds only this one.
	entry []string
	// part is the record that the entry also holds, such as the calculation of a
	// channel, or nil. It has the name and the place of this one.
	part *fileRecord
	// rule is the retention rule of the record, or nil. It has no name.
	rule *fileRecord
	// in says how the file holds the record when the record is a part of another one or
	// the rule of a folder, or nil.
	in  *imex.Part
	typ resource.Type
	// folders are the names of the folders above the record, from the top down.
	folders []string
	env     imex.Envelope
	// beside is the text of the file beside the file (imex.Format.Text), or nil.
	beside *string
}

// at returns err, an error of the record, with the path of the file and of its entry.
func (r fileRecord) at(err error) error { return inFile(r.pathed(err), r.file) }

// inFile returns err, an error of the file or folder at p, with p before each message.
// The path of an error that is no refusal of a value becomes text, so that a client
// still reads the error as what it is, such as a denial.
func inFile(err error, p string) error {
	if members := errors.UnwrapMulti(err); members != nil {
		return errors.Join(lo.Map(members, func(m error, _ int) error {
			return inFile(m, p)
		})...)
	}
	pathed, ok := errors.AsType[validate.PathError](err)
	if ok && !errors.Is(pathed.Err, validate.ErrValidation) {
		return errors.Wrapf(pathed.Err, "%s: %s", p, strings.Join(pathed.Path, "."))
	}
	return errors.Wrap(err, p)
}

// pathed returns err, an error of the record, with the path of its entry.
func (r fileRecord) pathed(err error) error {
	if r.in == nil {
		if len(r.entry) == 0 {
			return err
		}
		return validate.PathedError(err, r.entry...)
	}
	pe, ok := errors.AsType[validate.PathError](err)
	if ok && len(pe.Path) > 0 && r.in.Outside(pe.Path[0]) {
		return validate.PathedError(err, r.entry...)
	}
	return validate.PathedError(
		err, append(slices.Clip(r.entry), r.in.Field)...,
	)
}

// path returns the path that names the record in the files.
func (r fileRecord) path() string {
	return strings.Join(append(slices.Clip(r.folders), r.env.Name), pathSeparator)
}

// linkName returns what the file of another record names the record by: its name alone
// for a device, and its path for any other one.
func (r fileRecord) linkName() string {
	if resource.IsDevice(r.typ) {
		return r.env.Name
	}
	return r.path()
}

// linePath returns the path of the line of the record: that of its file, and for a file
// with a list, "#" and the name of the record.
func (r fileRecord) linePath() string {
	if r.entry == nil {
		return r.file
	}
	return r.file + "#" + r.env.Name
}

// uniqueTypes are the types whose name is unique among all records of the type in a
// unit, whatever their folder. The name of any other type is unique in its folder.
var uniqueTypes = set.New(
	resource.TypeCertificate,
	resource.TypeEnumeration,
	resource.TypeICD,
	resource.TypeLabel,
	resource.TypePanel,
	resource.TypePolicy,
	resource.TypeRole,
	resource.TypeScale,
	resource.TypeSecret,
	resource.TypeTask,
	resource.TypeTextStyle,
)

// place returns text that is equal for two records that take one place in the Core, so
// that only one of them can be there.
func (r fileRecord) place() string {
	at := string(r.typ) + "/"
	if r.typ == resource.TypeProject {
		// A unit has one project.
		return at
	}
	if shipped, ok := r.env.Field(imex.BuiltinField); ok {
		return at + imex.BuiltinField + "/" + strconv.Quote(shipped)
	}
	if uniqueTypes.Contains(r.typ) || resource.IsDevice(r.typ) {
		return at + strconv.Quote(r.env.Name)
	}
	return at + quoted(append(slices.Clone(r.folders), r.env.Name))
}

// readFiles reads the files of a tree, which files holds by their paths from its root,
// with slashes. It returns the units by folder, sorted. It passes over each file whose
// name or folder starts with a dot, and each file that is not JSON and not the text of
// a record, such as a README. The error names every file that it cannot read. readFiles
// does not look for the records that the links name. lift brings each record to the
// form that an export writes today. A nil lift means that this Core wrote files, which
// can then hold the retention rule of a folder with no channel.
func readFiles(
	registry *imex.Service,
	files map[string]string,
	lift *lifter,
) ([]unitFiles, error) {
	r, paths := newFileReader(registry, files, lift)
	if err := r.each(paths, r.readNames); err != nil {
		return nil, err
	}
	if err := r.each(paths, r.readRecords); err != nil {
		return nil, err
	}
	units := make([]unitFiles, 0, len(r.units))
	for _, folder := range slices.Sorted(maps.Keys(r.units)) {
		units = append(units, *r.units[folder])
	}
	err := checkPlaces(units)
	if lift != nil {
		err = errors.Join(err, checkFolderRules(units))
	}
	return units, err
}

// isHidden reports whether the name of the file at p, or of a folder above it, starts
// with a dot.
func isHidden(p string) bool {
	return slices.ContainsFunc(strings.Split(p, "/"), func(s string) bool {
		return strings.HasPrefix(s, ".")
	})
}

type fileReader struct {
	registry *imex.Service
	lift     *lifter
	files    map[string]string
	units    map[string]*unitFiles
	// folders holds the true name of each folder that has a file with one.
	folders map[string]string
}

// newFileReader returns a reader of files, and the sorted paths of those to read. Read
// the names of every path before the records.
func newFileReader(
	registry *imex.Service,
	files map[string]string,
	lift *lifter,
) (r *fileReader, paths []string) {
	return &fileReader{
		registry: registry,
		lift:     lift,
		files:    files,
		units:    map[string]*unitFiles{"": {}},
		folders:  make(map[string]string),
	}, slices.DeleteFunc(slices.Sorted(maps.Keys(files)), isHidden)
}

// each calls read with each of paths and joins the errors, each with its path.
func (r *fileReader) each(paths []string, read func(string) error) error {
	var wrong []error
	for _, p := range paths {
		if err := read(p); err != nil {
			wrong = append(wrong, inFile(err, p))
		}
	}
	return errors.Join(wrong...)
}

// split returns the folder of the unit that holds the file at p, and the rest of p.
func split(p string) (unit, rest string) {
	parts := strings.SplitN(p, "/", 3)
	if len(parts) < 3 || parts[0] != projectsFolder {
		return "", p
	}
	return path.Join(parts[0], parts[1]), parts[2]
}

// readNames reads the file at p when it holds the name of a folder or a project.
func (r *fileReader) readNames(p string) error {
	unit, rest := split(p)
	if p == imex.FormatFilename {
		return imex.CheckTreeFormat(r.files[p])
	}
	if unit != "" && rest == projectFilename {
		return r.readProject(unit, p)
	}
	if path.Base(p) != imex.FolderFilename {
		return nil
	}
	if strings.Count(rest, "/") < 2 {
		return errors.Wrap(
			validate.ErrValidation, "only a folder of records can have a name",
		)
	}
	env, err := decodeText(File{Text: r.files[p]})
	if err != nil {
		return err
	}
	if env.Name == "" {
		return validate.PathedError(validate.ErrRequired, "name")
	}
	r.folders[path.Dir(p)] = env.Name
	return checkHolder(r.files[p], "folder", "name")
}

// readProject reads the file at p, which holds the project of unit.
func (r *fileReader) readProject(unit, p string) error {
	env, err := decodeText(File{Text: r.files[p]})
	if err != nil {
		return err
	}
	if env.Type != string(resource.TypeProject) {
		return validate.PathedError(errors.Wrapf(
			validate.ErrValidation, "must be %q", resource.TypeProject,
		), "type")
	}
	if env.Version > projectversions.Latest {
		return imex.NewErrUnsupportedVersion(
			env.Type, env.Version, projectversions.Latest,
		)
	}
	if env.Name == "" {
		return validate.PathedError(validate.ErrRequired, "name")
	}
	if err = checkHolder(
		r.files[p], string(resource.TypeProject), "version", "type", "name",
	); err != nil {
		return err
	}
	rule, err := r.readRule(p, nil)
	r.units[unit] = &unitFiles{folder: unit, name: env.Name, rule: rule}
	return err
}

// folderOfFile returns the top folder of the file at rest, a path inside its unit.
func folderOfFile(rest string) (string, error) {
	top, _, inFolder := strings.Cut(rest, "/")
	if _, ok := folderTypes[top]; !inFolder || !ok {
		return "", errors.Wrap(
			validate.ErrValidation, "a tree has no such file or folder",
		)
	}
	return top, nil
}

// readRecords adds the records of the file at p to its unit.
func (r *fileReader) readRecords(p string) error {
	folder, rest := split(p)
	if path.Ext(p) != fileExtension {
		return r.checkText(p, rest)
	}
	if p == imex.FormatFilename || folder != "" && rest == projectFilename {
		return nil
	}
	unit, ok := r.units[folder]
	if !ok {
		return errors.Wrapf(
			validate.ErrValidation, "folder %s has no %s", folder, projectFilename,
		)
	}
	if p == ruleFilename {
		return r.readCoreRule(unit, p)
	}
	if path.Base(p) == imex.FolderFilename {
		top, _, _ := strings.Cut(rest, "/")
		names := r.folderNames(p, folder, top)
		return r.readFolderRule(unit, p, top, names)
	}
	top, err := folderOfFile(rest)
	if err != nil {
		return err
	}
	env, format, err := r.readFormat(p, top)
	if err != nil {
		return err
	}
	rec := fileRecord{file: p, typ: format.Type, folders: r.folderNames(p, folder, top)}
	if format.List != "" {
		return r.addList(unit, rec, env, format)
	}
	if env.Name == "" {
		return validate.PathedError(validate.ErrRequired, "name")
	}
	rec.env, rec.text = env, r.files[p]
	if format.Text != (imex.TextFile{}) {
		text, ok := r.files[besideOf(p, format.Text.Extension)]
		if ok {
			rec.beside = &text
		}
	}
	if rec, err = r.lifted(rec); err != nil {
		return err
	}
	unit.records = append(unit.records, rec)
	return nil
}

// readFormat returns the file at p with its format. It returns a validation error when
// the folder top holds files of another type.
func (r *fileReader) readFormat(p, top string) (imex.Envelope, imex.Format, error) {
	env, err := decodeText(File{Text: r.files[p]})
	if err != nil {
		return imex.Envelope{}, imex.Format{}, err
	}
	if env, err = identify(r.registry, env, p); err != nil {
		return imex.Envelope{}, imex.Format{}, err
	}
	format, err := r.registry.Format(env)
	if err != nil {
		return imex.Envelope{}, imex.Format{}, err
	}
	if types := folderTypes[top]; !slices.Contains(types, format.Type) {
		holds := "type " + string(types[0])
		if top == devicesFolder {
			holds = "devices"
		}
		return imex.Envelope{}, imex.Format{}, validate.PathedError(errors.Wrapf(
			validate.ErrValidation,
			"folder %s holds files of %s, and this file is a %s",
			top,
			holds,
			env.Type,
		), "type")
	}
	return env, format, nil
}

// lifted returns rec in the form that lifter.lift gives its file. It returns rec as it
// is beside an error.
func (r *fileReader) lifted(rec fileRecord) (fileRecord, error) {
	if r.lift == nil {
		return rec, nil
	}
	to, err := r.lift.lift(rec.env, rec.text, rec.beside)
	if err != nil {
		return rec, err
	}
	rec.env, rec.text, rec.beside = to.env, to.text, to.beside
	return rec, nil
}

// folderNames returns the names of the folders between the folder top of the unit at
// folder and the file at p.
func (r *fileReader) folderNames(p, folder, top string) []string {
	var names []string
	for dir := path.Dir(p); dir != path.Join(folder, top); dir = path.Dir(dir) {
		name, ok := r.folders[dir]
		if !ok {
			name = path.Base(dir)
		}
		names = append(names, name)
	}
	slices.Reverse(names)
	return names
}

// addList adds to unit each record that the list of format in env holds, with its part
// and its retention rule. rec holds what they share.
func (r *fileReader) addList(
	unit *unitFiles,
	rec fileRecord,
	env imex.Envelope,
	format imex.Format,
) error {
	parts := ruleParts(format)
	texts, err := env.Unpack(format, parts...)
	if err != nil {
		return err
	}
	if format.Part != nil {
		parts = append(parts, *format.Part)
	}
	recs := make([]fileRecord, 0, len(texts))
	for _, text := range texts {
		next := rec
		next.text, next.typ = text, format.Type
		next.entry = []string{format.List, strconv.Itoa(len(recs))}
		if next.env, err = decodeText(File{Text: text}); err != nil {
			return validate.PathedError(err, next.entry...)
		}
		var whole *fileRecord
		if in, ok := lo.Find(parts, func(p imex.Part) bool {
			return next.env.Type == string(p.Type)
		}); ok {
			whole = &recs[len(recs)-1]
			next.typ, next.in, next.entry = in.Type, &in, whole.entry
		} else if next.env.Name == "" {
			return next.pathed(validate.PathedError(validate.ErrRequired, "name"))
		}
		if next, err = r.lifted(next); err != nil {
			return next.pathed(err)
		}
		switch {
		case whole == nil:
			recs = append(recs, next)
		case next.typ == resource.TypeRetentionRule:
			whole.rule = &next
		default:
			whole.part = &next
		}
	}
	unit.records = append(unit.records, recs...)
	return nil
}

// besideOf returns the path of the file beside the file at p with extension.
func besideOf(p, extension string) string {
	return strings.TrimSuffix(p, path.Ext(p)) + extension
}

// checkText returns an error when the file at p, whose path in its unit is rest, holds
// the text of a record and no file of the record is beside it. Any other file that is
// not JSON, such as a README, belongs to no record.
func (r *fileReader) checkText(p, rest string) error {
	top, _, _ := strings.Cut(rest, "/")
	if top != typeFolders[resource.TypeArc] {
		return nil
	}
	format, err := r.registry.Format(imex.Envelope{Type: string(resource.TypeArc)})
	if err != nil || path.Ext(p) != format.Text.Extension {
		return err
	}
	if _, ok := r.files[besideOf(p, fileExtension)]; ok {
		return nil
	}
	return errors.Wrapf(
		validate.ErrValidation, "needs a %s file beside it", fileExtension,
	)
}

// checkPlaces returns an error for each two records of units that take one place in the
// Core.
func checkPlaces(units []unitFiles) error {
	var wrong []error
	for _, u := range units {
		held := make(map[string]fileRecord, len(u.records))
		for _, rec := range u.records {
			at := rec.place()
			if other, ok := held[at]; ok {
				wrong = append(wrong, rec.at(errDouble(rec, other.file)))
				continue
			}
			held[at] = rec
		}
	}
	return errors.Join(wrong...)
}

// errDouble returns the error for rec, whose place the file at other takes too.
func errDouble(rec fileRecord, other string) error {
	if shipped, ok := rec.env.Field(imex.BuiltinField); ok {
		return validate.PathedError(errors.Wrapf(
			validate.ErrValidation,
			"%s holds the built-in %s %q too", other, rec.typ, shipped,
		), imex.BuiltinField)
	}
	return validate.PathedError(errors.Wrapf(
		validate.ErrValidation,
		"%s holds a %s with the name %q too", other, rec.typ, rec.env.Name,
	), "name")
}
