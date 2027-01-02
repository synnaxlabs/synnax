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

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate/versions"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
)

var _ imex.ImportExporter = (*Service)(nil)

// Type implements imex.ImportExporter.
func (*Service) Type() resource.Type { return resource.TypeCertificate }

// Match reports false: certificates have no Console-era file shape to recognize.
func (*Service) Match(map[string]any) bool { return false }

// RequiresLinks reports false: the file holds no channel link.
func (*Service) RequiresLinks() bool { return false }

// Format implements imex.Importer.
func (*Service) Format(string) imex.Format {
	return imex.Format{
		Type:       resource.TypeCertificate,
		Version:    versions.Latest,
		Definition: versions.Definition,
		Links:      versions.Links,
	}
}

// Decode decodes env into a global Certificate that its Write persists with its expiry
// status. The file of a stored certificate holds its chain and names the secret of its
// private key, never the key. The Write reads the details from the chain, and returns a
// validation error on the private_key field when the Core holds no such secret, or its
// value does not match the leaf. A new file certificate is on opts.Rack, as a file
// secret is (secret.RackOf). An update keeps the rack of a file certificate, and
// refuses another source. The key on the wire is discarded. An unknown envelope version
// is a path-scoped validation error. The Write ignores opts.Parent and opts.Group: a
// certificate has no parent and no group.
func (s *Service) Decode(ctx context.Context, env imex.Envelope) (imex.Write, error) {
	c, err := versions.DecodeImExEnvelope(ctx, env)
	if err != nil {
		return nil, err
	}
	return func(
		ctx context.Context,
		tx gorp.Tx,
		opts imex.ImportOptions,
	) (resource.ID, error) {
		err := opts.CheckTree(resource.TypeCertificate)
		if err != nil {
			return resource.ID{}, err
		}
		switch v := c.Variant.(type) {
		case StoredCertificate:
			c.Variant, err = s.linkStored(ctx, tx, v)
		case FileCertificate:
			if opts.Record == nil {
				v.Rack, err = secret.RackOf(opts)
			}
			err = errors.Combine(err, checkFile(v, nil))
			c.Variant = v
		}
		if err != nil {
			return resource.ID{}, err
		}
		w := s.NewWriter(tx).WithRenameIfTaken(opts.RenameIfTaken)
		if opts.Record != nil {
			err = w.replace(ctx, *opts.Record, &c)
		} else if err = c.Validate(); err == nil {
			err = w.create(ctx, &c)
		}
		if err != nil {
			return resource.ID{}, err
		}
		return c.ResourceID(), nil
	}, nil
}

// linkStored returns c with its details read from its chain, after it checks that the
// secret that c names, if any, holds the private key of the leaf.
func (s *Service) linkStored(
	ctx context.Context,
	tx gorp.Tx,
	c StoredCertificate,
) (StoredCertificate, error) {
	c, leaf, err := readStored(c)
	if err != nil || c.PrivateKey == nil {
		return c, err
	}
	values, err := s.cfg.Secret.Reveal(ctx, tx, *c.PrivateKey)
	if errors.Is(err, query.ErrNotFound) {
		err = errors.Wrap(validate.ErrValidation, "no secret has this key")
	}
	if err != nil {
		return StoredCertificate{}, validate.PathedError(err, "private_key")
	}
	return c, checkPrivateKey(
		leaf, encoding.TrimBOM(values[*c.PrivateKey]), "private_key",
	)
}
