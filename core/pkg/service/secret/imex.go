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

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret/versions"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

var _ imex.ImportExporter = (*Service)(nil)

// Type implements imex.ImportExporter.
func (*Service) Type() resource.Type { return resource.TypeSecret }

// Match reports false: secrets have no Console-era file shape to recognize.
func (*Service) Match(map[string]any) bool { return false }

// RequiresLinks reports false: the file holds no channel link.
func (*Service) RequiresLinks() bool { return false }

// Format implements imex.Importer.
func (*Service) Format(string) imex.Format {
	return imex.Format{
		Type:       resource.TypeSecret,
		Version:    versions.Latest,
		Definition: versions.Definition,
	}
}

// Decode decodes env into a global Secret that its Write persists. No file holds the
// value of a secret, so the Write makes no stored secret: without opts.Record it
// returns a validation error that names the secret, which a person makes first. An
// update keeps the value of a stored secret and the rack of a file secret, and refuses
// another source. A new file secret is on opts.Rack, and the Write returns a validation
// error on the rack field when that is zero. The key on the wire is discarded. An
// unknown envelope version is a path-scoped validation error. The Write ignores
// opts.Parent and opts.Group: a secret has no parent and no group.
func (s *Service) Decode(ctx context.Context, env imex.Envelope) (imex.Write, error) {
	sec, err := versions.DecodeImExEnvelope(ctx, env)
	if err != nil {
		return nil, err
	}
	return func(
		ctx context.Context,
		tx gorp.Tx,
		opts imex.ImportOptions,
	) (resource.ID, error) {
		if err := opts.CheckTree(resource.TypeSecret); err != nil {
			return resource.ID{}, err
		}
		w := s.NewWriter(tx).WithRenameIfTaken(opts.RenameIfTaken)
		if opts.Record != nil {
			if err := w.replace(ctx, *opts.Record, &sec); err != nil {
				return resource.ID{}, err
			}
			return sec.ResourceID(), nil
		}
		file, ok := sec.Variant.(FileSecret)
		if !ok {
			return resource.ID{}, errors.Wrapf(
				validate.ErrValidation,
				"no secret is named %q: create it first, since a file holds no value",
				sec.Base().Name,
			)
		}
		if file.Rack, err = RackOf(opts); err != nil {
			return resource.ID{}, err
		}
		sec.Variant = file
		if err := w.Create(ctx, &sec, nil); err != nil {
			return resource.ID{}, err
		}
		return sec.ResourceID(), nil
	}, nil
}

// RackOf returns the rack of a new record, such as a file secret, that an import with
// opts makes. It returns a validation error on the rack field when opts names no rack.
func RackOf(opts imex.ImportOptions) (rack.Key, error) {
	if opts.Rack.IsZero() {
		return 0, validate.PathedError(
			errors.Wrap(validate.ErrValidation, "pick the rack that holds the file"),
			"rack",
		)
	}
	key, err := rack.KeyFromResourceID(opts.Rack)
	return key, validate.PathedError(err, "rack")
}
