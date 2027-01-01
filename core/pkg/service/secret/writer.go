// Copyright 2027 Synnax Labs, Inc.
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
	created := *s
	if stored, ok := created.Variant.(StoredSecret); ok {
		stored.Value = nil
		created.Variant = stored
	}
	w.dispatcher.Attach(w.tx, base.Key, NewCreateAction(CreatePayload{Secret: created}))
	return nil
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
	switch variant := s.Variant.(type) {
	case StoredSecret:
		v.Ternary("value", len(value) == 0, "required")
	case FileSecret:
		ValidateFilename(v, "filename", variant.Filename)
		v.Ternary("value", len(value) != 0, "must be empty for a file secret")
	default:
		v.Ternary("source", true, "required")
	}
	v.Exec(s.Validate)
	return v.Error()
}
