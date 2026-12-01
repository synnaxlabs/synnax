// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package secret

import (
	"context"
	"crypto/cipher"
	"slices"
	"strings"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// Writer creates, changes, and deletes secrets.
type Writer struct {
	tx         gorp.Tx
	aead       cipher.AEAD
	table      *gorp.Table[Key, Secret]
	now        func() telem.TimeStamp
	dispatcher actions.Dispatcher[Key, Action]
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the
// broadcasts it emits, so the client that sent the write recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	return w
}

// Create creates the secret. For a stored secret, value is the plain text, which Create
// encrypts and must not be empty. For a file secret, value must be empty. Create gives
// a secret without a key a new one, and sets Updated. It returns an error wrapping
// validate.ErrValidation when a secret with the key exists. The commit carries a create
// action that holds the secret without its value.
func (w Writer) Create(ctx context.Context, s *Secret, value []byte) error {
	return w.write(ctx, s, value, true)
}

// Set creates the secret, or replaces the secret with the same key. It takes the same
// arguments as Create. A replace must keep the source of the secret, and the rack of a
// file secret that anything uses.
func (w Writer) Set(ctx context.Context, s *Secret, value []byte) error {
	return w.write(ctx, s, value, false)
}

func (w Writer) write(
	ctx context.Context,
	s *Secret,
	value []byte,
	exclusive bool,
) error {
	if err := validateSecret(*s, value); err != nil {
		return err
	}
	base := s.Base()
	if base.Key == uuid.Nil() {
		base.Key = uuid.New()
	} else if !exclusive {
		if err := w.checkReplace(ctx, *s); err != nil {
			return err
		}
	}
	base.Updated = w.now()
	s.SetBase(base)
	if stored, ok := s.Variant.(StoredSecret); ok {
		stored.Value = w.aead.Seal(nil, nil, value, base.Key[:])
		s.Variant = stored
	}
	q := w.table.NewCreate().Entry(s)
	if exclusive {
		q = q.Exclusive()
	}
	if err := q.Exec(ctx, w.tx); err != nil {
		return err
	}
	created := *s
	if stored, ok := created.Variant.(StoredSecret); ok {
		stored.Value = nil
		created.Variant = stored
	}
	w.dispatcher.Attach(w.tx, base.Key, NewCreateAction(CreatePayload{Secret: created}))
	return nil
}

// checkReplace returns a validation error when s replaces a secret of another source,
// and a gorp.RestrictError when it moves a file secret that anything uses to another
// rack.
func (w Writer) checkReplace(ctx context.Context, s Secret) error {
	key := s.Base().Key
	var prev []Secret
	if err := w.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, Secret](key)).
		SkipMissingKeys().
		Entries(&prev).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	v := validate.New("secret")
	for _, p := range prev {
		v.Ternaryf(
			"source",
			p.Source() != s.Source(),
			"cannot change from %s to %s",
			p.Source(),
			s.Source(),
		)
		prevFile, wasFile := p.Variant.(FileSecret)
		file, isFile := s.Variant.(FileSecret)
		if wasFile && isFile && prevFile.Rack != file.Rack {
			if err := w.table.RestrictChange(ctx, w.tx, key, "rack"); err != nil {
				return err
			}
		}
	}
	return v.Error()
}

// Apply applies the actions to the secret with the given key and attaches them to the
// transaction of w, so its commit broadcasts them with the dispatch key of w. A value
// replace encrypts the value and sets Updated, and its broadcast is a value change that
// holds no value. Apply returns an error wrapping validate.ErrValidation when an action
// is a create or a value change, a value replace is empty or targets a file secret, or
// the result fails to validate, and an error wrapping query.ErrNotFound when no secret
// has the key. Apply returns the value changes it broadcasts, which the caller did not
// send.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) ([]Action, error) {
	broadcast := slices.Clone(acts)
	var added []Action
	if err := w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, Secret](key)).
		ChangeErr(func(_ gorp.Context, s Secret) (Secret, error) {
			var err error
			added = nil
			for i, a := range acts {
				if a.Type == ActionTypeReplaceValue && a.ReplaceValue != nil {
					if s, err = w.replaceValue(s, *a.ReplaceValue); err != nil {
						return Secret{}, err
					}
					broadcast[i] = NewValueChangedAction(
						ValueChangedPayload{Updated: s.Base().Updated},
					)
					added = append(added, broadcast[i])
					continue
				}
				if s, err = Reduce(s, a); err != nil {
					return Secret{}, err
				}
			}
			if err = s.Validate(); err != nil {
				return Secret{}, err
			}
			return s, nil
		}).
		Exec(ctx, w.tx); err != nil {
		return nil, err
	}
	w.dispatcher.Attach(w.tx, key, broadcast...)
	return added, nil
}

// replaceValue encrypts the value into the stored secret s and sets Updated.
func (w Writer) replaceValue(s Secret, p ReplaceValuePayload) (Secret, error) {
	stored, ok := s.Variant.(StoredSecret)
	v := validate.New("secret")
	v.Ternary("source", !ok, "must be stored to replace the value")
	v.Ternary("value", p.Value == "", "required")
	if err := v.Error(); err != nil {
		return Secret{}, err
	}
	stored.Updated = w.now()
	stored.Value = w.aead.Seal(nil, nil, []byte(p.Value), stored.Key[:])
	s.Variant = stored
	return s, nil
}

// Rename renames the secret with the given key by applying a set of the name. It keeps
// the value.
func (w Writer) Rename(ctx context.Context, key Key, name string) error {
	_, err := w.Apply(
		ctx,
		key,
		NewSetAction(SetPayload{Path: []string{"name"}, Value: name}),
	)
	return err
}

// Delete deletes the secrets with the given keys. It returns a gorp.RestrictError when
// anything uses one of them. Delete is idempotent.
func (w Writer) Delete(ctx context.Context, keys ...Key) error {
	return w.table.NewDelete().
		Where(gorp.MatchKeys[Key, Secret](keys...)).
		Exec(ctx, w.tx)
}

// ValidateFileName adds an error to v at field unless name is a file name, so a rack
// that joins it to a folder stays in that folder. A colon starts a Windows drive, such
// as C:key.pem.
func ValidateFileName(v *validate.Validator, field, name string) {
	if name == "" {
		v.Ternary(field, true, "required")
		return
	}
	v.Ternary(
		field,
		name == "." || name == ".." || strings.ContainsAny(name, `/\:`),
		"must be a file name, not a path",
	)
}

func validateSecret(s Secret, value []byte) error {
	v := validate.New("secret")
	switch variant := s.Variant.(type) {
	case StoredSecret:
		v.Ternary("value", len(value) == 0, "required")
	case FileSecret:
		ValidateFileName(v, "file_name", variant.FileName)
		v.Ternary("value", len(value) != 0, "must be empty for a file secret")
	default:
		v.Ternary("source", true, "required")
	}
	v.Exec(s.Validate)
	return v.Error()
}
