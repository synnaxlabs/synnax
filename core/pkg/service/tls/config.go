// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package tls

import (
	"context"
	"crypto/tls"
	"crypto/x509"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// ClientConfig returns the Go TLS configuration of a client that connects with t, from
// the certificates that the Core's rack reads in snap. It returns the errors of
// certificate.Service.Reveal, and a validation error when a certificate authority holds
// no certificate that Go can read or a client certificate does not match its private
// key.
func ClientConfig(
	ctx context.Context,
	snap gorp.Snapshot,
	certs *certificate.Service,
	t TLS,
) (*tls.Config, error) {
	pems, err := certs.Reveal(ctx, snap, Certificates(t)...)
	if err != nil {
		return nil, err
	}
	_, validationDisabled := t.ServerTrust.Variant.(ValidationDisabledServerTrust)
	cfg := &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: validationDisabled,
	}
	switch v := t.ServerTrust.Variant.(type) {
	case SystemRootsServerTrust, ValidationDisabledServerTrust:
	case CertificateAuthorityServerTrust:
		cfg.RootCAs = x509.NewCertPool()
		if !cfg.RootCAs.AppendCertsFromPEM(pems[v.Certificate].Chain) {
			return nil, errors.Wrap(
				validate.ErrValidation,
				"server_trust.certificate: is damaged or of a type that the Core cannot "+
					"use. Copy the whole certificate again, or use a different one.",
			)
		}
	default:
		return nil, errors.Newf("unknown server trust %T", v)
	}
	if t.ClientCertificate == nil {
		return cfg, nil
	}
	p := pems[*t.ClientCertificate]
	pair, err := tls.X509KeyPair(p.Chain, p.PrivateKey)
	if err != nil {
		return nil, errors.Wrapf(
			validate.ErrValidation,
			"client_certificate: %s",
			err,
		)
	}
	cfg.Certificates = []tls.Certificate{pair}
	return cfg, nil
}
