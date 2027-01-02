// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package certificate

import (
	"context"
	"crypto/x509"
	"regexp"
	"slices"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// Writer creates, changes, and deletes certificates.
type Writer struct {
	tx         gorp.Tx
	table      *gorp.Table[Key, *Certificate]
	named      group.NamedTable[Key, *Certificate]
	handled    group.HandledTable[Key, *Certificate]
	now        func() telem.TimeStamp
	secrets    *secret.Service
	keys       secret.Writer
	statuses   status.Writer
	dispatcher actions.Dispatcher[Key, Action]
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the
// broadcasts it emits, so the client that sent the write recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	return w
}

// WithRenameIfTaken returns a copy of the writer. When rename is true, its creates give
// a free name, such as "Overview (1)", to a certificate whose name is taken.
func (w Writer) WithRenameIfTaken(rename bool) Writer {
	w.named.RenameIfTaken = rename
	return w
}

// Create creates the certificate and writes its expiry status. It returns a validation
// error for an invalid certificate or key, or when a certificate with the key or the
// name exists.
//
// For a stored certificate, Create reads the details from the PEM and keeps only its
// certificate blocks. An optional PEM privateKey must match the leaf, and Create saves
// it in a new secret that the certificate uses. A file certificate takes no privateKey.
// The commit carries a create action that holds the certificate.
func (w Writer) Create(ctx context.Context, c *Certificate, privateKey []byte) error {
	if c.Variant == nil {
		v := validate.New()
		v.Ternary("source", true, "required")
		return v.Error()
	}
	if err := c.Validate(); err != nil {
		return err
	}
	switch variant := c.Variant.(type) {
	case StoredCertificate:
		variant, err := w.prepareStored(ctx, variant, privateKey)
		if err != nil {
			return err
		}
		c.Variant = variant
	case FileCertificate:
		if err := checkFile(variant, privateKey); err != nil {
			return err
		}
	}
	return w.create(ctx, c)
}

// create writes c, which the caller checked, with its expiry status. It gives c a key
// when it has none.
func (w Writer) create(ctx context.Context, c *Certificate) error {
	base := c.Base()
	if base.Key == uuid.Nil() {
		base.Key = uuid.New()
		c.SetBase(base)
	}
	if err := w.handled.Take(ctx, w.tx, c, w.named.RenameIfTaken); err != nil {
		return err
	}
	if err := w.named.Create(ctx, w.tx, c); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, base.Key, NewCreateAction(CreatePayload{Certificate: *c}))
	return w.writeStatus(ctx, Certificate{}, *c)
}

// replace gives c, which the caller checked, the key of the stored certificate id, and
// writes c in its place with its expiry status. A file certificate keeps its rack, and
// it keeps its details while its path stays. The secret of the private key keeps its
// name. It returns an error wrapping query.ErrNotFound when there is no such
// certificate, and one wrapping validate.ErrValidation when c has another source.
func (w Writer) replace(ctx context.Context, id resource.ID, c *Certificate) error {
	key, err := resource.ParseUUIDKey(id)
	if err != nil {
		return err
	}
	base := c.Base()
	base.Key = key
	var prev Certificate
	if err := w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Certificate](key)).
		ChangeErr(func(_ gorp.Context, stored *Certificate) (*Certificate, error) {
			prev = *stored
			base.Handle = stored.Base().Handle
			c.SetBase(base)
			switch old := stored.Variant.(type) {
			case StoredCertificate:
				if _, ok := c.Variant.(StoredCertificate); !ok {
					return nil, sourceError(old.Name, secret.SourceStored)
				}
			case FileCertificate:
				next, ok := c.Variant.(FileCertificate)
				if !ok {
					return nil, sourceError(old.Name, secret.SourceFile)
				}
				next.Rack, next.Details = old.Rack, nil
				if next.Path == old.Path {
					next.Details = old.Details
				}
				c.Variant = next
			}
			return c, c.Validate()
		}).
		Exec(ctx, w.tx); err != nil {
		return group.SiblingError(err)
	}
	w.dispatcher.Attach(w.tx, key, NewCreateAction(CreatePayload{Certificate: *c}))
	return w.writeStatus(ctx, prev, *c)
}

func sourceError(name string, source secret.Source) error {
	return validate.PathedError(errors.Wrapf(
		validate.ErrValidation,
		"cannot change the source of certificate %q from %q; delete the certificate "+
			"first",
		name,
		source,
	), "source")
}

// Refresh saves the details that a rack read from the file of the file certificate
// with the given key, and rewrites its expiry status. It returns a validation error
// for a stored certificate, whose details the Core reads, and an error wrapping
// query.ErrNotFound when no certificate has the key.
func (w Writer) Refresh(ctx context.Context, key Key, details Details) error {
	var prev, next Certificate
	if err := w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Certificate](key)).
		ChangeErr(func(_ gorp.Context, c *Certificate) (*Certificate, error) {
			file, ok := c.Variant.(FileCertificate)
			if !ok {
				v := validate.New()
				v.Ternaryf(
					"key",
					true,
					"certificate %q is stored, so the Core reads its details",
					c.Base().Name,
				)
				return nil, v.Error()
			}
			prev = *c
			file.Details = &details
			next = Certificate{Variant: file}
			return &next, nil
		}).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, key, NewCreateAction(CreatePayload{Certificate: next}))
	return w.writeStatus(ctx, prev, next)
}

func checkFile(f FileCertificate, privateKey []byte) error {
	v := validate.New()
	v.NotEmptyString("path", f.Path)
	if f.PrivateKeyFile != nil {
		secret.ValidateFilename(v, "private_key_file", *f.PrivateKeyFile)
	}
	v.Ternary(
		"private_key_pem",
		len(privateKey) != 0,
		"must be empty for a file certificate",
	)
	return v.Error()
}

// writeStatus writes the expiry status of next, which replaces prev. A certificate with
// no details keeps the status it owns, such as a migration warning, under its new name.
// When prev had details, writeStatus deletes that status, a stale expiry status.
func (w Writer) writeStatus(ctx context.Context, prev, next Certificate) error {
	if st, ok := expiryStatus(next, w.now()); ok {
		return w.statuses.Set(ctx, &st)
	}
	if _, ok := prev.Details(); ok {
		return w.statuses.DeleteOwned(ctx, next.ResourceID())
	}
	name := next.Base().Name
	if prev.Variant == nil || prev.Base().Name == name {
		return nil
	}
	// A certificate with no details may own no status.
	return errors.Skip(
		w.statuses.RenameOwned(ctx, next.ResourceID(), name),
		query.ErrNotFound,
	)
}

func (w Writer) prepareStored(
	ctx context.Context,
	c StoredCertificate,
	privateKey []byte,
) (StoredCertificate, error) {
	c, leaf, err := readStored(c)
	if err != nil {
		return StoredCertificate{}, err
	}
	c.PrivateKey = nil
	if len(privateKey) == 0 {
		return c, nil
	}
	privateKey = encoding.TrimBOM(privateKey)
	if err := checkPrivateKey(leaf, privateKey, "private_key_pem"); err != nil {
		return StoredCertificate{}, err
	}
	key := secret.Secret{Variant: secret.StoredSecret{
		Base: secret.Base{Name: keyName(c.Name)},
	}}
	if err := w.keys.Create(ctx, &key, privateKey); err != nil {
		return StoredCertificate{}, err
	}
	c.PrivateKey = new(key.Base().Key)
	return c, nil
}

// readStored returns c with only the certificate blocks of its PEM and the details of
// its leaf, and the leaf.
func readStored(c StoredCertificate) (StoredCertificate, *x509.Certificate, error) {
	chain, leaf, err := parseChain(c.Pem)
	if err != nil {
		return StoredCertificate{}, nil, err
	}
	c.Pem, c.Details = chain, newDetails(leaf)
	return c, leaf, nil
}

// keyName is the name of the secret that holds the private key of the certificate with
// the given name. A create numbers the name when another secret holds it.
func keyName(certificate string) string { return certificate + " private key" }

// numberSuffix matches the number at the end of a name that another record held.
var numberSuffix = regexp.MustCompile(` \(\d+\)$`)

// ownsKey reports whether the secret of the private key of c, which has or had name,
// goes with c: it has the name that Create gave it, and only the certificates with the
// keys in users use it. Create numbers the names of the certificate and of the secret
// apart. A person can name one secret in the files of two certificates.
func ownsKey(
	ctx context.Context,
	snap gorp.Snapshot,
	secrets *secret.Service,
	c StoredCertificate,
	name string,
	users []Key,
) (bool, error) {
	if c.PrivateKey == nil {
		return false, nil
	}
	var key secret.Secret
	if err := secrets.NewRetrieve().
		Where(secret.MatchKeys(*c.PrivateKey)).
		Entry(&key).
		Exec(ctx, snap); errors.Skip(err, query.ErrNotFound) != nil {
		return false, err
	}
	created := numberSuffix.ReplaceAllString(key.Base().Name, "")
	if created != keyName(name) &&
		created != keyName(numberSuffix.ReplaceAllString(name, "")) {
		return false, nil
	}
	uses, err := secrets.Uses(ctx, snap, *c.PrivateKey)
	if err != nil {
		return false, err
	}
	return !slices.ContainsFunc(uses, func(id resource.ID) bool {
		return !slices.ContainsFunc(users, func(k Key) bool {
			return id == ResourceID(k)
		})
	}), nil
}

func (w Writer) renameKey(ctx context.Context, c StoredCertificate, prev string) error {
	if c.Name == prev {
		return nil
	}
	owns, err := ownsKey(ctx, w.tx, w.secrets, c, prev, []Key{c.Key})
	if err != nil || !owns {
		return err
	}
	return w.keys.Rename(ctx, *c.PrivateKey, keyName(c.Name))
}

// Apply applies the actions to the certificate with the given key, renames its own key
// secret after a new name, rewrites its expiry status, and attaches the actions to the
// transaction of w, so its commit broadcasts them with the dispatch key of w. The
// broadcast of a PEM replace is a PEM change that holds the new PEM and its details.
// Apply returns an error wrapping validate.ErrValidation when an action is a create or
// a PEM change, or the result fails to validate, and an error wrapping
// query.ErrNotFound when no certificate has the key. Apply returns the PEM changes it
// broadcasts, which the caller did not send.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) ([]Action, error) {
	var (
		prev, next Certificate
		added      []Action
	)
	broadcast := slices.Clone(acts)
	var followed handle.Handle
	if err := w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Certificate](key)).
		ChangeErr(func(_ gorp.Context, c *Certificate) (*Certificate, error) {
			var err error
			prev, next, added = *c, *c, nil
			for i, a := range acts {
				if next, err = Reduce(next, a); err != nil {
					return nil, err
				}
				if a.Type == ActionTypeReplacePem {
					s, ok := next.Variant.(StoredCertificate)
					if !ok {
						return nil, errors.Newf(
							"cannot replace the PEM of a %T certificate",
							next.Variant,
						)
					}
					broadcast[i] = NewPemChangedAction(
						PemChangedPayload{Pem: s.Pem, Details: s.Details},
					)
					added = append(added, broadcast[i])
				}
			}
			if followed, err = w.handled.Follow(ctx, w.tx, &prev, &next); err != nil {
				return nil, err
			}
			if err := next.Validate(); err != nil {
				return nil, err
			}
			return &next, nil
		}).
		Exec(ctx, w.tx); err != nil {
		return nil, group.SiblingError(err)
	}
	if stored, ok := next.Variant.(StoredCertificate); ok {
		if err := w.renameKey(ctx, stored, prev.Base().Name); err != nil {
			return nil, err
		}
	}
	w.dispatcher.Attach(w.tx, key, broadcast...)
	group.AttachFollowed(w.dispatcher, w.tx, key, followed, NewSetAction)
	if err := w.writeStatus(ctx, prev, next); err != nil {
		return nil, err
	}
	return added, nil
}

// Rename renames the certificate with the given key, its own key secret, and its expiry
// status by applying a set of the name.
func (w Writer) Rename(ctx context.Context, key Key, name string) error {
	_, err := w.Apply(
		ctx,
		key,
		NewSetAction(SetPayload{Path: []string{"name"}, Value: name}),
	)
	return err
}

// Delete deletes the certificates with the given keys, the secrets that Create made for
// their private keys, and their expiry statuses. It keeps a secret that another record
// uses or that a person named. Delete is idempotent.
func (w Writer) Delete(ctx context.Context, keys ...Key) error {
	owned, err := ownedSecrets(ctx, w.tx, w.table, w.secrets, keys)
	if err != nil {
		return err
	}
	if err := w.table.NewDelete().
		Where(gorp.MatchKeys[Key, *Certificate](keys...)).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	if len(owned) == 0 {
		return nil
	}
	return w.keys.Delete(ctx, owned...)
}

// OwnedSecrets returns the secrets in snap that Writer.Delete deletes with the
// certificates with keys: those that a create made for their private keys, and that no
// other record uses.
func (s *Service) OwnedSecrets(
	ctx context.Context,
	snap gorp.Snapshot,
	keys ...Key,
) ([]secret.Key, error) {
	return ownedSecrets(ctx, snap, s.table, s.cfg.Secret, keys)
}

func ownedSecrets(
	ctx context.Context,
	snap gorp.Snapshot,
	table *gorp.Table[Key, *Certificate],
	secrets *secret.Service,
	keys []Key,
) ([]secret.Key, error) {
	var certs []Certificate
	if err := gorp.BindValues(table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Certificate](keys...)), &certs).
		Exec(ctx, snap); errors.Skip(err, query.ErrNotFound) != nil {
		return nil, err
	}
	var owned []secret.Key
	for _, c := range certs {
		stored, ok := c.Variant.(StoredCertificate)
		if !ok {
			continue
		}
		owns, err := ownsKey(ctx, snap, secrets, stored, stored.Name, keys)
		if err != nil {
			return nil, err
		}
		if owns && !slices.Contains(owned, *stored.PrivateKey) {
			owned = append(owned, *stored.PrivateKey)
		}
	}
	return owned, nil
}
