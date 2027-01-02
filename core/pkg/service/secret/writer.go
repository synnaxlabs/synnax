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
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// Writer creates, changes, and deletes secrets.
type Writer struct {
	tx         gorp.Tx
	aead       cipher.AEAD
	table      *gorp.Table[Key, *Secret]
	named      group.NamedTable[Key, *Secret]
	handled    group.HandledTable[Key, *Secret]
	now        func() telem.TimeStamp
	dispatcher actions.Dispatcher[Key, Action]
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the
// broadcasts it emits, so the client that sent the write recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	return w
}

// WithRenameIfTaken returns a copy of the writer. When rename is true, its creates and
// its renames give a free name, such as "Overview (1)", to a secret whose name is
// taken.
func (w Writer) WithRenameIfTaken(rename bool) Writer {
	w.named.RenameIfTaken = rename
	return w
}

// Create creates the secret. For a stored secret, value is the plain text, which Create
// encrypts and must not be empty. For a file secret, value must be empty. Create gives
// a secret without a key a new one, and sets Updated. It returns an error wrapping
// validate.ErrValidation when a secret with the key or the name exists. The commit
// carries a create action that holds the secret without its value.
func (w Writer) Create(ctx context.Context, s *Secret, value []byte) error {
	if s.Variant != nil {
		if err := w.handled.Take(ctx, w.tx, s, w.named.RenameIfTaken); err != nil {
			return err
		}
	}
	if err := validateSecret(*s, value); err != nil {
		return err
	}
	base := s.Base()
	if base.Key == uuid.Nil() {
		base.Key = uuid.New()
	}
	base.Updated = w.now()
	s.SetBase(base)
	if stored, ok := s.Variant.(StoredSecret); ok {
		stored.Value = w.aead.Seal(nil, nil, value, base.Key[:])
		s.Variant = stored
	}
	if err := w.named.Create(ctx, w.tx, s); err != nil {
		return err
	}
	w.attachCreate(*s)
	return nil
}

// replace gives s the key of the stored secret id and writes s in its place. A stored
// secret keeps its value, and a file secret keeps its rack. It sets Updated only when
// the filename changes. It returns an error wrapping query.ErrNotFound when there is no
// such secret, and one wrapping validate.ErrValidation when s has another source, as a
// secret that leaves the Core loses its value.
func (w Writer) replace(ctx context.Context, id resource.ID, s *Secret) error {
	key, err := resource.ParseUUIDKey(id)
	if err != nil {
		return err
	}
	if err := w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Secret](key)).
		ChangeErr(func(_ gorp.Context, stored *Secret) (*Secret, error) {
			base := s.Base()
			prior := stored.Base()
			base.Key, base.Handle, base.Updated = key, prior.Handle, prior.Updated
			switch prev := stored.Variant.(type) {
			case StoredSecret:
				next, ok := s.Variant.(StoredSecret)
				if !ok {
					return nil, sourceError(prev.Name, SourceStored)
				}
				next.Value = prev.Value
				s.Variant = next
			case FileSecret:
				next, ok := s.Variant.(FileSecret)
				if !ok {
					return nil, sourceError(prev.Name, SourceFile)
				}
				next.Rack = prev.Rack
				if next.Filename != prev.Filename {
					base.Updated = w.now()
				}
				s.Variant = next
			}
			s.SetBase(base)
			if err := checkFields(*s); err != nil {
				return nil, err
			}
			return s, nil
		}).
		Exec(ctx, w.tx); err != nil {
		return group.SiblingError(err)
	}
	w.attachCreate(*s)
	return nil
}

func sourceError(name string, source Source) error {
	return validate.PathedError(errors.Wrapf(
		validate.ErrValidation,
		"cannot change the source of secret %q from %q; delete the secret first",
		name,
		source,
	), "source")
}

// attachCreate attaches a create action that holds s without its value.
func (w Writer) attachCreate(s Secret) {
	if stored, ok := s.Variant.(StoredSecret); ok {
		stored.Value = nil
		s.Variant = stored
	}
	w.dispatcher.Attach(
		w.tx, s.Base().Key, NewCreateAction(CreatePayload{Secret: s}),
	)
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
	var followed handle.Handle
	if err := w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Secret](key)).
		ChangeErr(func(_ gorp.Context, s *Secret) (*Secret, error) {
			var (
				next Secret
				err  error
			)
			prev := *s
			added = nil
			for i, a := range acts {
				if a.Type == ActionTypeReplaceValue && a.ReplaceValue != nil {
					if next, err = w.replaceValue(*s, *a.ReplaceValue); err != nil {
						return nil, err
					}
					*s = next
					broadcast[i] = NewValueChangedAction(
						ValueChangedPayload{Updated: s.Base().Updated},
					)
					added = append(added, broadcast[i])
					continue
				}
				if next, err = Reduce(*s, a); err != nil {
					return nil, err
				}
				*s = next
			}
			if followed, err = w.handled.Follow(ctx, w.tx, &prev, s); err != nil {
				return nil, err
			}
			if err := s.Validate(); err != nil {
				return nil, err
			}
			return s, nil
		}).
		Exec(ctx, w.tx); err != nil {
		return nil, group.SiblingError(err)
	}
	w.dispatcher.Attach(w.tx, key, broadcast...)
	group.AttachFollowed(w.dispatcher, w.tx, key, followed, NewSetAction)
	return added, nil
}

// replaceValue encrypts the value into the stored secret s and sets Updated.
func (w Writer) replaceValue(s Secret, p ReplaceValuePayload) (Secret, error) {
	stored, ok := s.Variant.(StoredSecret)
	v := validate.New()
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
	if w.named.RenameIfTaken {
		free, err := w.named.FreeName(ctx, w.tx, key, group.Sibling{Name: name})
		if err != nil {
			return err
		}
		name = free
	}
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
		Where(gorp.MatchKeys[Key, *Secret](keys...)).
		Exec(ctx, w.tx)
}

// ValidateFilename adds an error to v at field unless name is a filename, so a rack
// that joins it to a folder stays in that folder. A colon starts a Windows drive, such
// as C:key.pem.
func ValidateFilename(v *validate.Validator, field, name string) {
	if name == "" {
		v.Ternary(field, true, "required")
		return
	}
	v.Ternary(
		field,
		name == "." || name == ".." || strings.ContainsAny(name, `/\:`),
		"must be a filename, not a path",
	)
}

func validateSecret(s Secret, value []byte) error {
	v := validate.New()
	switch s.Variant.(type) {
	case StoredSecret:
		v.Ternary("value", len(value) == 0, "required")
	case FileSecret:
		v.Ternary("value", len(value) != 0, "must be empty for a file secret")
	}
	v.Exec(func() error { return checkFields(s) })
	return v.Error()
}

// checkFields checks every field of s but its value.
func checkFields(s Secret) error {
	v := validate.New()
	switch variant := s.Variant.(type) {
	case StoredSecret:
	case FileSecret:
		ValidateFilename(v, "filename", variant.Filename)
	default:
		v.Ternary("source", true, "required")
	}
	v.Exec(s.Validate)
	return v.Error()
}
