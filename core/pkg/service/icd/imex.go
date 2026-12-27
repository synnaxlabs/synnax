// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package icd

import (
	"context"
	"slices"
	"strconv"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	enumerationversions "github.com/synnaxlabs/synnax/pkg/service/enumeration/versions"
	"github.com/synnaxlabs/synnax/pkg/service/icd/versions"
	v0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	v1 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

var _ imex.ImportExporter = (*Service)(nil)

// Type implements imex.ImportExporter.
func (s *Service) Type() resource.Type { return resource.TypeICD }

// Match reports false: ICDs have no Console-era file shape to recognize.
func (*Service) Match(map[string]any) bool { return false }

// RequiresLinks reports false: the file holds no channel link.
func (*Service) RequiresLinks() bool { return false }

// Format implements imex.Importer.
func (*Service) Format(string) imex.Format {
	return imex.Format{
		Type:       resource.TypeICD,
		Version:    versions.Latest,
		Definition: versions.Definition,
		Links: append(slices.Clip(versions.Links), imex.Link{
			Path: "messages.*.payload.fields.*.states.enumeration",
			Type: resource.TypeEnumeration,
		}),
		Carried: []string{"enumeration_version", "enumerations"},
	}
}

// file is the body of an ICD file: the ICD and each enumeration that its fields link.
type file struct {
	ICD
	EnumerationVersion imex.Version              `json:"enumeration_version"`
	Enumerations       []enumeration.Enumeration `json:"enumerations"`
}

// carried is the part of an ICD file that holds its enumerations, each one at
// EnumerationVersion.
type carried struct {
	EnumerationVersion imex.Version          `json:"enumeration_version"`
	Enumerations       []msgpack.EncodedJSON `json:"enumerations"`
}

// Export retrieves the ICD identified by id from snap and serializes it with each
// enumeration that its fields link, stamping versions.Latest. The file leaves out the
// project of each record. Export returns query.ErrNotFound if no ICD has id.Key.
func (s *Service) Export(
	ctx context.Context,
	snap gorp.Snapshot,
	id resource.ID,
) (imex.Envelope, error) {
	key, err := uuid.Parse(id.Key)
	if err != nil {
		return imex.Envelope{}, err
	}
	f := file{EnumerationVersion: enumerationversions.Latest}
	if err := s.NewRetrieve().
		Where(MatchKeys(key)).
		Entry(&f.ICD).
		Exec(ctx, snap); err != nil {
		return imex.Envelope{}, err
	}
	if err := s.enumerations.NewRetrieve().
		Where(enumeration.MatchKeys(linkedEnumerations(f.ICD)...)).
		Entries(&f.Enumerations).
		Exec(ctx, snap); err != nil {
		return imex.Envelope{}, err
	}
	for i := range f.Enumerations {
		f.Enumerations[i].Project = nil
	}
	return s.envelopeOf(f)
}

// Lift implements imex.Importer. The returned envelope carries no enumerations, as a
// file of a tree carries none. The states of a v0 file need stored enumerations, so
// Lift cannot lift one.
func (s *Service) Lift(
	ctx context.Context,
	env imex.Envelope,
) (imex.Envelope, error) {
	if env.Version == v0.Version {
		return imex.Envelope{}, imex.NewErrTooOld(env.Type, env.Version, v1.Version)
	}
	ic, err := versions.DecodeImExEnvelope(ctx, env)
	if err != nil {
		return imex.Envelope{}, err
	}
	return s.envelopeOf(file{ICD: ic})
}

func (s *Service) envelopeOf(f file) (imex.Envelope, error) {
	env := imex.Envelope{
		Version: versions.Latest, Type: string(s.Type()), Name: f.Name,
	}
	if err := env.Encode(f, "project"); err != nil {
		return imex.Envelope{}, err
	}
	return env, nil
}

// Decode decodes env into an ICD that its Write persists. The key and the project on
// the wire are discarded: a new ICD gets a new key, in the project of a file of a tree
// (project.SharedOwner) and global for any other file, and opts.Record keeps its own
// key and project. Message and field keys are kept, so references to them survive. Each
// field links the stored enumeration with the key that the file gives it when that one
// holds each entry that a word names with the same key and value, and either
// opts.Record links it already, or it is global and opts.Retrievable allows it.
// Otherwise the field links a new global copy of the enumeration that the file carries.
// A file of a tree carries none, and each field links the stored enumeration with its
// key. Each number and boolean field of a v0 file with enum values gets a new
// enumeration, as at upgrade, shared with equal values of the same file. Decode, or the
// Write for a file with no list of enumerations, returns a path-scoped validation error
// when a field links an enumeration that the file does not carry. Decode returns one
// when two carried enumerations share a key. The Write ignores opts.Group: an ICD has
// no group.
func (s *Service) Decode(ctx context.Context, env imex.Envelope) (imex.Write, error) {
	ic, err := versions.DecodeImExEnvelope(ctx, env)
	if err != nil {
		return nil, err
	}
	f := decodedFile{icd: ic}
	if f.old, f.isOld, err = versions.DecodeV0(env); err != nil {
		return nil, err
	}
	if f.enumerations, err = decodeEnumerations(ctx, env); err != nil {
		return nil, err
	}
	if f.enumerations != nil {
		if err := checkCarried(ic, f.enumerations); err != nil {
			return nil, err
		}
	}
	return func(
		ctx context.Context,
		tx gorp.Tx,
		opts imex.ImportOptions,
	) (resource.ID, error) {
		return s.writeFile(ctx, tx, f, opts)
	}, nil
}

// decodedFile is the content of a file of an ICD.
type decodedFile struct {
	icd ICD
	// old is the ICD of a v0 file. It is set when isOld is true.
	old   v0.ICD
	isOld bool
	// enumerations are the enumerations that the file carries. It is nil for a file
	// with no list of them.
	enumerations []enumeration.Enumeration
}

// writeFile is the Write of f.
func (s *Service) writeFile(
	ctx context.Context,
	tx gorp.Tx,
	f decodedFile,
	opts imex.ImportOptions,
) (resource.ID, error) {
	ic := f.icd
	var err error
	if ic.Project, err = project.SharedOwner(opts.Parent, opts.Tree); err != nil {
		return resource.ID{}, err
	}
	if f.enumerations == nil && !opts.Tree {
		if err := checkCarried(ic, nil); err != nil {
			return resource.ID{}, err
		}
	}
	mayLink, err := s.newLinkCheck(ctx, tx, opts)
	if err != nil {
		return resource.ID{}, err
	}
	if err := s.linkEnumerations(ctx, tx, &ic, f.enumerations, mayLink); err != nil {
		return resource.ID{}, err
	}
	if f.isOld {
		if err := v1.InternStates(
			ctx,
			&ic,
			f.old,
			nil,
			s.enumerations.NewWriter(tx).NewInterner().Intern,
			s.noteImport(ic.Name),
		); err != nil {
			return resource.ID{}, err
		}
	}
	w := s.NewWriter(tx).WithRenameIfTaken(opts.RenameIfTaken)
	if opts.Record != nil {
		err = w.replace(ctx, *opts.Record, &ic)
	} else {
		err = w.Create(ctx, &ic)
	}
	if err != nil {
		return resource.ID{}, err
	}
	return ResourceID(ic.Key), nil
}

// noteImport returns the note for v1.InternStates that logs each change to a field of
// the imported ICD named name.
func (s *Service) noteImport(name string) func(path, change string) {
	return func(path, change string) {
		s.ins.L.Warn(
			"changed an imported ICD field to states",
			zap.String("icd", name),
			zap.String("field", path),
			zap.String("change", change),
		)
	}
}

// decodeEnumerations returns the enumerations that env carries, lifted to the current
// shape. It returns nil when env has no list of enumerations.
func decodeEnumerations(
	ctx context.Context,
	env imex.Envelope,
) ([]enumeration.Enumeration, error) {
	c, err := env.Decode[carried]()
	if err != nil || c.Enumerations == nil {
		return nil, err
	}
	latest := enumerationversions.Latest
	if len(c.Enumerations) > 0 && c.EnumerationVersion > latest {
		return nil, validate.PathedError(errors.Wrapf(
			validate.ErrValidation,
			"enumeration version %d is newer than this Core supports (latest: %d)",
			c.EnumerationVersion,
			latest,
		), "enumeration_version")
	}
	out := make([]enumeration.Enumeration, len(c.Enumerations))
	for i, data := range c.Enumerations {
		if out[i], err = enumerationversions.DecodeBody(
			ctx, c.EnumerationVersion, data,
		); err != nil {
			return nil, validate.PathedError(err, "enumerations", strconv.Itoa(i))
		}
	}
	return out, nil
}

// checkCarried returns a path-scoped validation error when two of the enumerations
// share a key, or a field of ic links an enumeration that they lack.
func checkCarried(ic ICD, enumerations []enumeration.Enumeration) error {
	keys := make(set.Set[enumeration.Key], len(enumerations))
	for i, en := range enumerations {
		if keys.Contains(en.Key) {
			return validate.PathedError(errors.Wrapf(
				validate.ErrValidation,
				"another enumeration has the key %s",
				en.Key,
			), "enumerations", strconv.Itoa(i), "key")
		}
		keys.Add(en.Key)
	}
	for _, f := range linkedFields(ic) {
		if !keys.Contains(f.states.Enumeration) {
			return validate.PathedError(errors.Wrapf(
				validate.ErrValidation,
				"the file carries no enumeration %s",
				f.states.Enumeration,
			), slices.Concat(f.indexPath, []string{"enumeration"})...)
		}
	}
	return nil
}

// newLinkCheck returns the check of whether an import with opts may link a stored
// enumeration in place of the one that its file carries: one that the ICD opts.Record
// links already, or a global one that opts.Retrievable allows. A nil opts.Retrievable
// allows none. It returns query.ErrNotFound when opts.Record does not exist.
func (s *Service) newLinkCheck(
	ctx context.Context,
	tx gorp.Tx,
	opts imex.ImportOptions,
) (func(enumeration.Enumeration) bool, error) {
	linked := make(set.Set[enumeration.Key])
	if opts.Record != nil {
		key, err := resource.ParseUUIDKey(*opts.Record)
		if err != nil {
			return nil, err
		}
		var current ICD
		if err := s.NewRetrieve().
			Where(MatchKeys(key)).
			Entry(&current).
			Exec(ctx, tx); err != nil {
			return nil, err
		}
		linked.Add(linkedEnumerations(current)...)
	}
	return func(en enumeration.Enumeration) bool {
		return linked.Contains(en.Key) ||
			(en.Project == nil && opts.Retrievable != nil &&
				opts.Retrievable(enumeration.ResourceID(en.Key)))
	}, nil
}

// linkEnumerations moves each field of ic from the carried enumeration that it links to
// a stored one, and does nothing when enumerations is nil. The stored one is the
// enumeration with the same key when mayLink accepts it and it holds each entry that a
// word of ic names with the key and value of the file, else a copy of the carried one
// without the named colors that tx lacks. A copy keeps the carried key when no record
// holds it, so a later import of the file reuses the copy. Fields that link one
// enumeration share one copy. Errors from a copy are rooted at its carried index.
func (s *Service) linkEnumerations(
	ctx context.Context,
	tx gorp.Tx,
	ic *ICD,
	enumerations []enumeration.Enumeration,
	mayLink func(enumeration.Enumeration) bool,
) error {
	if enumerations == nil {
		return nil
	}
	fields := linkedFields(*ic)
	read := newEnumerationReader(ctx, tx, s.enumerations)
	to := make(map[enumeration.Key]enumeration.Key)
	for _, f := range fields {
		k := f.states.Enumeration
		if _, ok := to[k]; ok {
			continue
		}
		i := slices.IndexFunc(enumerations, func(en enumeration.Enumeration) bool {
			return en.Key == k
		})
		en := enumerations[i]
		stored, err := read(k)
		held := err == nil
		if !held && !errors.Is(err, query.ErrNotFound) {
			return err
		}
		if held && mayLink(stored) && sameEntries(en, stored, usedEntries(fields, k)) {
			to[k] = k
			continue
		}
		if held {
			en.Key = uuid.Nil()
		}
		en.Project = nil
		if err := s.enumerations.DropDangling(ctx, tx, &en); err != nil {
			return err
		}
		copies := []enumeration.Enumeration{en}
		w := s.enumerations.NewWriter(tx).WithRenameIfTaken(true)
		if err = w.CreateMany(ctx, copies); err != nil {
			return validate.PathedError(err, "enumerations", strconv.Itoa(i))
		}
		to[k] = copies[0].Key
	}
	for _, f := range fields {
		f.states.Enumeration = to[f.states.Enumeration]
	}
	return nil
}

// sameEntries reports whether stored holds each entry in used with the key and value
// that en gives it.
func sameEntries(en, stored enumeration.Enumeration, used set.Set[string]) bool {
	inFile, inStore := entryValues(en), entryValues(stored)
	for k := range used {
		want, ok := inFile[k]
		if got, held := inStore[k]; !ok || !held || got != want {
			return false
		}
	}
	return true
}

// usedEntries returns the key of each entry that a word of a field in fields names in
// the enumeration with key k.
func usedEntries(fields []linkedField, k enumeration.Key) set.Set[string] {
	used := make(set.Set[string])
	for _, f := range fields {
		if f.states.Enumeration != k {
			continue
		}
		for _, w := range f.states.Words {
			used.Add(w.Entry)
		}
	}
	return used
}
