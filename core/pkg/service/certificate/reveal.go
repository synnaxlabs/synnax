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
	"encoding/pem"
	"io"
	"os"
	"path/filepath"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/x/encoding"
	xpem "github.com/synnaxlabs/x/encoding/pem"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// PEM is a certificate chain and its private key, as PEM.
type PEM struct {
	// Chain is the certificate chain, leaf first.
	Chain []byte
	// PrivateKey is the private key, or nil when the certificate has none.
	PrivateKey []byte
}

// Reveal returns the PEM of each certificate with the given keys, with no access check.
// It is for Core code that connects with a certificate itself, which must never send
// the private keys to a client. Reveal reads a file certificate of the Core's rack from
// its path, and its private key from the Core's secrets folder. It returns
// query.ErrNotFound when a certificate or the stored secret of its private key does not
// exist, and a validation error for a file certificate of another rack. When it cannot
// read a file, it logs each new cause once, and returns a validation error that is the
// same for each cause.
func (s *Service) Reveal(ctx context.Context, snap gorp.Snapshot, keys ...Key) (
	map[Key]PEM,
	error,
) {
	var certs []Certificate
	if err := s.NewRetrieve().
		Where(MatchKeys(keys...)).
		Entries(&certs).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	var privateKeys []secret.Key
	for _, c := range certs {
		if stored, ok := c.Variant.(StoredCertificate); ok && stored.PrivateKey != nil {
			privateKeys = append(privateKeys, *stored.PrivateKey)
		}
	}
	values, err := s.cfg.Secret.Reveal(ctx, snap, privateKeys...)
	if err != nil {
		return nil, err
	}
	pems := make(map[Key]PEM, len(certs))
	for _, c := range certs {
		p, err := s.reveal(c, values)
		if err != nil {
			return nil, errors.Wrapf(err, "read certificate %q", c.Base().Name)
		}
		pems[c.Base().Key] = p
	}
	return pems, nil
}

// reveal returns the PEM of c. values holds the private key of a stored certificate.
func (s *Service) reveal(c Certificate, values map[secret.Key][]byte) (PEM, error) {
	switch v := c.Variant.(type) {
	case StoredCertificate:
		p := PEM{Chain: []byte(v.Pem)}
		if v.PrivateKey != nil {
			p.PrivateKey = values[*v.PrivateKey]
		}
		return p, nil
	case FileCertificate:
		if v.Rack != s.cfg.Rack {
			return PEM{}, errors.Wrapf(
				validate.ErrValidation,
				"certificate is a file of rack %d, which the Core cannot read",
				v.Rack,
			)
		}
		chain, err := readChainFile(v.Path)
		if err != nil {
			// Clients read this error in a status, so only the log has the cause.
			s.logReadFailure(v, v.Path, err)
			return PEM{}, validate.Errorf(
				"the Core cannot read a certificate from `%s`. Make sure that the file "+
					"exists, that the user who runs the Core can read it, and that it "+
					"is a PEM or DER certificate of at most 1 MiB. The log of the Core "+
					"gives the cause.",
				v.Path,
			)
		}
		p := PEM{Chain: chain}
		if v.PrivateKeyFile != nil {
			if p.PrivateKey, err = s.cfg.Secret.ReadFile(
				*v.PrivateKeyFile,
			); err != nil {
				s.logReadFailure(v, *v.PrivateKeyFile, err)
				return PEM{}, validate.Errorf(
					"the Core cannot read the private key file `%s`. Make sure that "+
						"the Core has a secrets folder, that the folder holds the "+
						"file, and that the user who runs the Core can read it. The "+
						"log of the Core gives the cause.",
					*v.PrivateKeyFile,
				)
			}
		}
		s.failures.remove(v.Key)
		return p, nil
	default:
		return PEM{}, errors.Newf("unknown certificate variant %T", v)
	}
}

// logReadFailure logs why the Core cannot read file, a file of c. It logs again only
// when the file or the cause changes, or when a read of c succeeded in between.
func (s *Service) logReadFailure(c FileCertificate, file string, err error) {
	if !s.failures.add(c.Key, readFailure{file: file, cause: err.Error()}) {
		return
	}
	s.cfg.L.Warn(
		"failed to read a file of a certificate",
		zap.String("name", c.Name),
		zap.String("file", file),
		zap.Error(err),
	)
}

// maxChainFileSize is the size in bytes of the largest certificate file that Reveal
// reads.
const maxChainFileSize = 1 << 20

// readChainFile returns the certificates of the file at path as a PEM chain. A DER file
// holds one certificate. A broken block is left out, so a connection that works with
// the other certificates keeps working. It returns a validation error when the file is
// not a regular file, is larger than maxChainFileSize, or holds no whole certificate.
func readChainFile(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.Wrapf(
			validate.ErrValidation,
			`"%s" is not a regular file`,
			path,
		)
	}
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(f, maxChainFileSize+1))
	if err := errors.Join(err, f.Close()); err != nil {
		return nil, err
	}
	if len(data) > maxChainFileSize {
		return nil, errors.Wrapf(
			validate.ErrValidation,
			`"%s" is larger than %d bytes`,
			path,
			maxChainFileSize,
		)
	}
	if isDER(data) {
		return derChain(path, data)
	}
	var chain []byte
	blocks, whole := xpem.DecodeAll(encoding.RemoveBOMs(data))
	for _, block := range blocks {
		if block.Type == "CERTIFICATE" {
			chain = append(chain, pem.EncodeToMemory(
				&pem.Block{Type: "CERTIFICATE", Bytes: block.Bytes},
			)...)
		}
	}
	if chain != nil {
		return chain, nil
	}
	if !whole {
		return nil, validate.Errorf("%s %s", path, damagedCertificate)
	}
	return derChain(path, data)
}

// derChain returns the DER certificate der of the file at path as a PEM chain, or a
// validation error when der is not a certificate.
func derChain(path string, der []byte) ([]byte, error) {
	if _, err := parseCertificate(der); err != nil {
		if isDER(der) {
			return nil, validate.WithCause(err, "%s %s", path, damagedCertificate)
		}
		return nil, validate.WithCause(
			err,
			"%s must be a certificate in PEM or DER format",
			path,
		)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), nil
}
