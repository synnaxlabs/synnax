// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package retention

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/retention/versions"
	"github.com/synnaxlabs/x/jsonschema"
)

var _ imex.ImportExporter = (*Service)(nil)

// Type implements imex.ImportExporter.
func (*Service) Type() resource.Type { return resource.TypeRetentionRule }

// Match reports false: rules have no Console-era file shape to recognize.
func (*Service) Match(map[string]any) bool { return false }

// RequiresLinks reports false: a rule holds no channel link.
func (*Service) RequiresLinks() bool { return false }

// Format implements imex.Importer.
func (*Service) Format(string) imex.Format {
	keep := func(description string) *jsonschema.Schema {
		return &jsonschema.Schema{
			Description: description +
				`, such as "30d" or "1d 12h", with days or hours first and at ` +
				`least one hour, or "forever".`,
			Types:   jsonschema.Types{jsonschema.TypeString},
			Pattern: versions.KeepPattern,
		}
	}
	return imex.Format{
		Type:       resource.TypeRetentionRule,
		Version:    versions.Latest,
		Definition: versions.Definition,
		Absent:     []string{"keep", "keep_longer"},
		Added: map[string]*jsonschema.Schema{
			"keep": keep("keep is how long the rule keeps data"),
			"keep_longer": {
				Description: "keep_longer is the data that the rule keeps longer than " +
					"keep. The longest time applies to data in several entries.",
				Types: jsonschema.Types{jsonschema.TypeArray},
				Items: &jsonschema.Schema{
					Types: jsonschema.Types{jsonschema.TypeObject},
					Properties: map[string]*jsonschema.Schema{
						"label": {
							Description: "label is the name of the label of the ranges " +
								"whose data the entry keeps. An entry with no label " +
								"keeps the data inside any range.",
							Types: jsonschema.Types{jsonschema.TypeString},
						},
						"keep": keep("keep is how long the entry keeps the data"),
					},
					Required:             []string{"keep"},
					AdditionalProperties: &jsonschema.Schema{Never: true},
				},
			},
		},
		Links: versions.Links,
	}
}

// Export retrieves the rule identified by id from snap and serializes it in the form of
// versions.File, stamping versions.Latest. The file holds no name and no target. It
// returns query.ErrNotFound if no rule has id.Key.
func (s *Service) Export(
	ctx context.Context,
	snap gorp.Snapshot,
	id resource.ID,
) (imex.Envelope, error) {
	key, err := resource.ParseUUIDKey(id)
	if err != nil {
		return imex.Envelope{}, err
	}
	var r Rule
	if err := s.NewRetrieve().
		Where(MatchKeys(key)).
		Entry(&r).
		Exec(ctx, snap); err != nil {
		return imex.Envelope{}, err
	}
	return s.envelopeOf(r)
}

// Lift implements imex.Importer.
func (s *Service) Lift(
	ctx context.Context,
	env imex.Envelope,
) (imex.Envelope, error) {
	r, err := versions.DecodeImExEnvelope(ctx, env)
	if err != nil {
		return imex.Envelope{}, err
	}
	return s.envelopeOf(r)
}

func (s *Service) envelopeOf(r Rule) (imex.Envelope, error) {
	env := imex.Envelope{Version: versions.Latest, Type: string(s.Type())}
	if err := env.Encode(versions.NewFile(r), "name"); err != nil {
		return imex.Envelope{}, err
	}
	return env, nil
}

// Decode returns a validation error for every envelope. The place of a rule in a tree
// says what its target is, so only the import of a whole tree writes one.
func (s *Service) Decode(context.Context, imex.Envelope) (imex.Write, error) {
	return nil, imex.ImportOptions{}.CheckTree(s.Type())
}
