// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package enumeration

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// ReferenceConfig configures a reference from an entry to the enumerations that it
// names, and to entries of them by key.
type ReferenceConfig[K gorp.Key, E gorp.Entry[K]] struct {
	// Name names the reference in errors. Use the name of the field that holds it.
	//
	// [REQUIRED]
	Name string
	// Targets returns the keys of the enumerations that e names, or nil when it names
	// none.
	//
	// [REQUIRED]
	Targets func(e *E) []Key
	// Entries returns each entry of the enumeration with key target that e names.
	//
	// [REQUIRED]
	Entries func(e *E, target Key) []EntryRef
	// Locate returns the path to the first place in e that names target. See
	// gorp.KeyReferenceConfig.Locate.
	Locate func(e *E, target Key) []string
	// Retarget moves e from each enumeration that to holds to the one that to maps it
	// to. See gorp.KeyReferenceConfig.Retarget.
	Retarget func(ctx context.Context, tx gorp.Tx, e *E, to map[Key]Key) error
}

// EntryKeys returns the keys of the entries of e.
func EntryKeys(e Enumeration) set.Set[string] {
	keys := make(set.Set[string], len(e.Entries))
	for _, entry := range e.Entries {
		keys.Add(entry.Key)
	}
	return keys
}

// EntryRef is a place in an entry that names an entry of an enumeration.
type EntryRef struct {
	// Path is the path to the place from the root of the entry.
	Path []string
	// Key is the key of the named entry.
	Key string
}

// NewReference returns a reference from an entry to the enumerations that it names. An
// enumeration cannot be deleted while an entry names it. A write of the entry fails
// with a validation error at the path of each place that names an entry its enumeration
// lacks. The check reads the enumeration in the write's transaction.
func NewReference[K gorp.Key, E gorp.Entry[K]](
	enumerations *Service,
	cfg ReferenceConfig[K, E],
) *gorp.KeyReference[K, E, Key] {
	return gorp.NewKeyReference(gorp.KeyReferenceConfig[K, E, Key]{
		Name:     cfg.Name,
		Table:    tableName,
		OnDelete: gorp.Restrict,
		Kind:     gorp.Use,
		Targets:  cfg.Targets,
		Locate:   cfg.Locate,
		Retarget: cfg.Retarget,
		Check: func(ctx context.Context, tx gorp.Tx, e *E, target Key) error {
			var en Enumeration
			if err := enumerations.NewRetrieve().
				Where(MatchKeys(target)).
				Entry(&en).
				Exec(ctx, tx); err != nil {
				return err
			}
			keys := EntryKeys(en)
			var errs []error
			for _, ref := range cfg.Entries(e, target) {
				if !keys.Contains(ref.Key) {
					errs = append(errs, validate.PathedError(errors.Wrapf(
						validate.ErrValidation,
						"enumeration %q has no entry %q",
						en.Name,
						ref.Key,
					), ref.Path...))
				}
			}
			return errors.Join(errs...)
		},
	})
}
