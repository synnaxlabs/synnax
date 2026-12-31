// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package tls defines the TLS settings that the Core uses to connect to a server, such
// as a Kafka cluster or a Sift environment. It builds the Go TLS configuration from
// stored certificates.
package tls

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// Validate returns a validation error when the client certificate of t has no private
// key, because the client signs with it. It reads the certificate in tx.
func Validate(
	ctx context.Context,
	tx gorp.Tx,
	certs *certificate.Service,
	t TLS,
) error {
	if t.ClientCertificate == nil {
		return nil
	}
	hasKey, err := certs.HasPrivateKey(ctx, tx, *t.ClientCertificate)
	if err != nil {
		return err
	}
	v := validate.New()
	v.Ternary("client_certificate", !hasKey, "certificate has no private key")
	return v.Error()
}

// Certificates returns the keys of the certificates that t names.
func Certificates(t TLS) []certificate.Key {
	var keys []certificate.Key
	if ca, ok := t.ServerTrust.Variant.(CertificateAuthorityServerTrust); ok {
		keys = append(keys, ca.Certificate)
	}
	if t.ClientCertificate != nil {
		keys = append(keys, *t.ClientCertificate)
	}
	return keys
}

// CheckGranted returns an error when t names a client certificate whose private key
// granted does not hold: the Core signs with the key only for a command whose sender
// may
// use it. The error is access.ErrDenied, or query.ErrNotFound when the certificate does
// not exist in snap.
func CheckGranted(
	ctx context.Context,
	snap gorp.Snapshot,
	certs *certificate.Service,
	t TLS,
	granted secret.Granted,
) error {
	if t.ClientCertificate == nil {
		return nil
	}
	key := *t.ClientCertificate
	var cert certificate.Certificate
	if err := certs.NewRetrieve().
		Where(certificate.MatchKeys(key)).
		Entry(&cert).
		Exec(ctx, snap); err != nil {
		return err
	}
	switch v := cert.Variant.(type) {
	case certificate.StoredCertificate:
		if v.PrivateKey == nil || granted.HoldsSecret(*v.PrivateKey) {
			return nil
		}
	case certificate.FileCertificate:
		if granted.HoldsCertificate(key) {
			return nil
		}
	}
	return errors.Wrapf(
		access.ErrDenied, "grant does not hold client certificate %s", key,
	)
}
