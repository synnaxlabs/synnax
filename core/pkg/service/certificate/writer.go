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
	"slices"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// Writer creates, changes, and deletes certificates.
type Writer struct {
	tx         gorp.Tx
	table      *gorp.Table[Key, Certificate]
	now        func() telem.TimeStamp
	secrets    secret.Writer
	statuses   status.Writer
	dispatcher actions.Dispatcher[Key, Action]
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the
// broadcasts it emits, so the client that sent the write recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	return w
}

// Create creates the certificate and writes its expiry status. It returns a validation
// error for an invalid certificate or key, or when a certificate with the key exists.
//
// For a stored certificate, Create reads the details from the PEM and keeps only its
// certificate blocks. An optional PEM privateKey must match the leaf, and Create saves
// it in a new secret that the certificate uses. A file certificate takes no privateKey.
// The commit carries a create action that holds the certificate.
func (w Writer) Create(ctx context.Context, c *Certificate, privateKey []byte) error {
	return w.write(ctx, c, privateKey, true)
}

// Set creates the certificate, or replaces the one with the same key, and writes its
// expiry status. It takes the same arguments as Create. It returns a validation error
// for a replace of a certificate of another source. It returns a gorp.RestrictError
// for a replace that moves a file certificate that anything uses to another rack, or
// that removes its private key file.
//
// A PEM privateKey replaces the value of the certificate's key secret. A replace cannot
// add a key to a certificate saved without one. Without privateKey, a replacement keeps
// the old key only when the public key is unchanged, and renames its secret after a new
// name.
func (w Writer) Set(ctx context.Context, c *Certificate, privateKey []byte) error {
	return w.write(ctx, c, privateKey, false)
}

func (w Writer) write(
	ctx context.Context,
	c *Certificate,
	privateKey []byte,
	exclusive bool,
) error {
	if c.Variant == nil {
		v := validate.New("certificate")
		v.Ternary("source", true, "required")
		return v.Error()
	}
	base := c.Base()
	if base.Key == uuid.Nil() {
		base.Key = uuid.New()
		c.SetBase(base)
	}
	if err := c.Validate(); err != nil {
		return err
	}
	var (
		prev Certificate
		err  error
	)
	if !exclusive {
		if prev, err = w.retrieveReplaced(ctx, *c); err != nil {
			return err
		}
	}
	switch variant := c.Variant.(type) {
	case StoredCertificate:
		prevStored, _ := prev.Variant.(StoredCertificate)
		if err = checkKeyAdded(prev, privateKey); err != nil {
			return err
		}
		if variant, err = w.prepareStored(
			ctx,
			variant,
			privateKey,
			prevStored,
		); err != nil {
			return err
		}
		c.Variant = variant
	case FileCertificate:
		if err = w.checkFile(ctx, base.Key, variant, prev, privateKey); err != nil {
			return err
		}
	}
	q := w.table.NewCreate().Entry(c)
	if exclusive {
		q = q.Exclusive()
	}
	if err = q.Exec(ctx, w.tx); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, base.Key, NewCreateAction(CreatePayload{Certificate: *c}))
	return w.writeStatus(ctx, prev, *c)
}

// retrieveReplaced returns the certificate that c replaces, or a zero certificate when
// none has its key. It returns a validation error when the source changes.
func (w Writer) retrieveReplaced(
	ctx context.Context,
	c Certificate,
) (Certificate, error) {
	var prev Certificate
	err := w.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, Certificate](c.Base().Key)).
		Entry(&prev).
		Exec(ctx, w.tx)
	if errors.Skip(err, query.ErrNotFound) != nil {
		return Certificate{}, err
	}
	if err = checkSource(prev, c); err != nil {
		return Certificate{}, err
	}
	return prev, nil
}

// checkKeyAdded returns a validation error when privateKey adds a key to a stored
// certificate saved without one. A rack may use a certificate that has no key, so a
// key added later would reach the rack through a use that no user vouched for.
func checkKeyAdded(prev Certificate, privateKey []byte) error {
	prevStored, replaced := prev.Variant.(StoredCertificate)
	if !replaced || prevStored.PrivateKey != nil || len(privateKey) == 0 {
		return nil
	}
	v := validate.New("certificate")
	v.Ternary(
		"private_key_pem",
		true,
		"must be empty for a certificate saved without a private key",
	)
	return v.Error()
}

// checkSource returns a validation error when c replaces a certificate of another
// source.
func checkSource(prev, c Certificate) error {
	if prev.Variant == nil || prev.Source() == c.Source() {
		return nil
	}
	v := validate.New("certificate")
	v.Ternaryf("source", true, "cannot change from %s to %s", prev.Source(), c.Source())
	return v.Error()
}

// checkFile validates the file certificate f that replaces prev, if any, under key. It
// returns a gorp.RestrictError when the replace moves f to another rack or removes its
// private key file while anything uses it, since a use may sign with the key.
func (w Writer) checkFile(
	ctx context.Context,
	key Key,
	f FileCertificate,
	prev Certificate,
	privateKey []byte,
) error {
	prevFile, replaced := prev.Variant.(FileCertificate)
	if replaced && prevFile.Rack != f.Rack {
		if err := w.table.RestrictChange(ctx, w.tx, key, "rack"); err != nil {
			return err
		}
	}
	if replaced && prevFile.PrivateKeyFile != nil && f.PrivateKeyFile == nil {
		if err := w.table.RestrictChange(
			ctx,
			w.tx,
			key,
			"private_key_file",
		); err != nil {
			return err
		}
	}
	v := validate.New("certificate")
	v.NotEmptyString("certificate_path", f.CertificatePath)
	if f.PrivateKeyFile != nil {
		secret.ValidateFileName(v, "private_key_file", *f.PrivateKeyFile)
	}
	v.Ternary(
		"private_key_file",
		replaced && prevFile.PrivateKeyFile == nil && f.PrivateKeyFile != nil,
		"must be empty for a certificate saved without a private key file",
	)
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
	prev StoredCertificate,
) (StoredCertificate, error) {
	chain, leaf, err := parseChain(c.Pem)
	if err != nil {
		return StoredCertificate{}, err
	}
	c.Pem = chain
	c.Details = newDetails(leaf)
	c.PrivateKey = prev.PrivateKey
	if len(privateKey) != 0 {
		if err = checkPrivateKey(leaf, privateKey); err != nil {
			return StoredCertificate{}, err
		}
		key := secret.Secret{Variant: secret.StoredSecret{Base: secret.Base{
			Key:  lo.FromPtr(c.PrivateKey),
			Name: keyName(c.Name),
		}}}
		if err = w.secrets.Set(ctx, &key, privateKey); err != nil {
			return StoredCertificate{}, err
		}
		c.PrivateKey = new(key.Base().Key)
		return c, nil
	}
	if c.PrivateKey == nil {
		return c, nil
	}
	_, prevLeaf, err := parseChain(prev.Pem)
	if err != nil {
		return StoredCertificate{}, err
	}
	if !samePublicKey(prevLeaf.PublicKey, leaf.PublicKey) {
		v := validate.New("certificate")
		v.Ternary(
			"private_key_pem",
			true,
			"required, because the new certificate does not match the saved key",
		)
		return StoredCertificate{}, v.Error()
	}
	if err = w.renameKey(ctx, c, prev.Name); err != nil {
		return StoredCertificate{}, err
	}
	return c, nil
}

// keyName is the name of the secret that holds the private key of the certificate with
// the given name.
func keyName(certificate string) string { return certificate + " private key" }

func (w Writer) renameKey(ctx context.Context, c StoredCertificate, prev string) error {
	if c.PrivateKey == nil || c.Name == prev {
		return nil
	}
	return w.secrets.Rename(ctx, *c.PrivateKey, keyName(c.Name))
}

// Apply applies the actions to the certificate with the given key, renames its key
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
	if err := w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, Certificate](key)).
		ChangeErr(func(_ gorp.Context, c Certificate) (Certificate, error) {
			var err error
			prev, next, added = c, c, nil
			for i, a := range acts {
				if next, err = Reduce(next, a); err != nil {
					return Certificate{}, err
				}
				if a.Type == ActionTypeReplacePem {
					s, _ := next.Variant.(StoredCertificate)
					broadcast[i] = NewPemChangedAction(
						PemChangedPayload{Pem: s.Pem, Details: s.Details},
					)
					added = append(added, broadcast[i])
				}
			}
			if err = next.Validate(); err != nil {
				return Certificate{}, err
			}
			return next, nil
		}).
		Exec(ctx, w.tx); err != nil {
		return nil, err
	}
	if stored, ok := next.Variant.(StoredCertificate); ok {
		if err := w.renameKey(ctx, stored, prev.Base().Name); err != nil {
			return nil, err
		}
	}
	w.dispatcher.Attach(w.tx, key, broadcast...)
	if err := w.writeStatus(ctx, prev, next); err != nil {
		return nil, err
	}
	return added, nil
}

// Rename renames the certificate with the given key, its key secret, and its expiry
// status by applying a set of the name.
func (w Writer) Rename(ctx context.Context, key Key, name string) error {
	_, err := w.Apply(
		ctx,
		key,
		NewSetAction(SetPayload{Path: []string{"name"}, Value: name}),
	)
	return err
}

// Delete deletes the certificates with the given keys, the secrets that hold their
// private keys, and their expiry statuses. Delete is idempotent.
func (w Writer) Delete(ctx context.Context, keys ...Key) error {
	var certs []Certificate
	if err := w.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, Certificate](keys...)).
		Entries(&certs).
		Exec(ctx, w.tx); errors.Skip(err, query.ErrNotFound) != nil {
		return err
	}
	if err := w.table.NewDelete().
		Where(gorp.MatchKeys[Key, Certificate](keys...)).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	privateKeys := lo.FilterMap(certs, func(c Certificate, _ int) (secret.Key, bool) {
		key := privateKey(c)
		return lo.FromPtr(key), key != nil
	})
	if len(privateKeys) == 0 {
		return nil
	}
	return w.secrets.Delete(ctx, privateKeys...)
}

func privateKey(c Certificate) *secret.Key {
	if stored, ok := c.Variant.(StoredCertificate); ok {
		return stored.PrivateKey
	}
	return nil
}
