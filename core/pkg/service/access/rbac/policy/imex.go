// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package policy

import (
	"context"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy/versions"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/jsonschema"
)

var _ imex.ImportExporter = (*Service)(nil)

// Type implements imex.ImportExporter.
func (*Service) Type() resource.Type { return resource.TypePolicy }

// Match reports false: policies have no Console-era file shape to recognize.
func (*Service) Match(map[string]any) bool { return false }

// RequiresLinks reports false: the file holds no channel link.
func (*Service) RequiresLinks() bool { return false }

// Format implements imex.Importer.
func (*Service) Format(string) imex.Format {
	return imex.Format{
		Type:       resource.TypePolicy,
		Version:    versions.Latest,
		Definition: versions.Definition,
		Absent:     []string{internalField},
		Added: map[string]*jsonschema.Schema{"role": {
			Description: "role is the name of the role that grants the policy.",
			Types:       jsonschema.Types{jsonschema.TypeString},
		}},
		Links: links,
	}
}

// internalField marks a policy that every Core has. No file holds one.
const internalField = "internal"

// links are the fields of a policy file that name other records. An object can be a
// record of any type and of any project.
var links = []imex.Link{
	{Path: "role", Type: resource.TypeRole},
	{Path: "objects.*", ID: true},
}

// Export retrieves the policy identified by id from snap and serializes it with its
// role, stamping versions.Latest. It returns query.ErrNotFound if no policy has id.Key.
func (s *Service) Export(
	ctx context.Context,
	snap gorp.Snapshot,
	id resource.ID,
) (imex.Envelope, error) {
	key, err := uuid.Parse(id.Key)
	if err != nil {
		return imex.Envelope{}, err
	}
	var p Policy
	if err := s.NewRetrieve().
		Where(MatchKeys(key)).
		Entry(&p).
		Exec(ctx, snap); err != nil {
		return imex.Envelope{}, err
	}
	return s.envelopeOf(p)
}

// Lift implements imex.Importer.
func (s *Service) Lift(
	ctx context.Context,
	env imex.Envelope,
) (imex.Envelope, error) {
	p, err := versions.DecodeImExEnvelope(ctx, env)
	if err != nil {
		return imex.Envelope{}, err
	}
	return s.envelopeOf(p)
}

func (s *Service) envelopeOf(p Policy) (imex.Envelope, error) {
	env := imex.Envelope{
		Version: versions.Latest, Type: string(s.Type()), Name: p.Name,
	}
	if err := env.Encode(p, internalField); err != nil {
		return imex.Envelope{}, err
	}
	return env, nil
}

// Decode decodes env into a global Policy that its Write persists under the role that
// the file names. The key on the wire is discarded: a new policy gets a new key, and
// opts.Record keeps its own. No file makes or changes a policy of a built-in role. An
// unknown envelope version is a path-scoped validation error. The Write ignores
// opts.Parent and opts.Group: a policy has no parent and no group.
func (s *Service) Decode(ctx context.Context, env imex.Envelope) (imex.Write, error) {
	p, err := versions.DecodeImExEnvelope(ctx, env)
	if err != nil {
		return nil, err
	}
	return func(
		ctx context.Context,
		tx gorp.Tx,
		opts imex.ImportOptions,
	) (resource.ID, error) {
		err := opts.CheckTree(resource.TypePolicy)
		if err != nil {
			return resource.ID{}, err
		}
		p.Internal = false
		w := s.NewWriter(tx, false).WithRenameIfTaken(opts.RenameIfTaken)
		if opts.Record != nil {
			err = w.replace(ctx, *opts.Record, &p)
		} else {
			err = w.Create(ctx, &p)
		}
		if err != nil {
			return resource.ID{}, err
		}
		return ResourceID(p.Key), nil
	}, nil
}
