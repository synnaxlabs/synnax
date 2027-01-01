// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel/versions"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/jsonschema"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/validate"
)

var _ imex.ImportExporter = (*Service)(nil)

// Type implements imex.ImportExporter.
func (*Service) Type() resource.Type { return resource.TypeChannel }

// Match reports false: channels have no Console-era file shape to recognize.
func (*Service) Match(map[string]any) bool { return false }

// RequiresLinks reports false: the file holds no channel link.
func (*Service) RequiresLinks() bool { return false }

// Format implements imex.Importer.
func (*Service) Format(string) imex.Format {
	return imex.Format{
		Type:       resource.TypeChannel,
		Version:    versions.Latest,
		Definition: versions.Definition,
		Absent:     []string{"unit", "units"},
		Added: map[string]*jsonschema.Schema{"unit": {
			Description: "unit is the unit of new samples and of reads, such as psi. " +
				"Empty means no unit.",
			Types: jsonschema.Types{jsonschema.TypeString},
		}},
		Links: versions.Links,
		List:  "channels",
		Part: &imex.Part{
			Field:  "calculation",
			Type:   resource.TypeCalculation,
			Shared: []string{"data_type"},
		},
	}
}

// file is a channel as a file holds it: with the text of its unit, in place of the
// entry of Units that it names.
type file struct {
	Channel
	Unit string `json:"unit"`
}

// Export retrieves the channel identified by id from snap and serializes it, stamping
// versions.Latest. The file leaves out the group, the project, and the units that the
// channel has had, which only its stored samples need. Export returns query.ErrNotFound
// if no channel has id.Key.
func (s *Service) Export(
	ctx context.Context,
	snap gorp.Snapshot,
	id resource.ID,
) (imex.Envelope, error) {
	key, err := ParseKey(id.Key)
	if err != nil {
		return imex.Envelope{}, err
	}
	var c Channel
	if err := s.NewRetrieve().
		Where(MatchKeys(key)).
		Entry(&c).
		Exec(ctx, snap); err != nil {
		return imex.Envelope{}, err
	}
	return s.envelopeOf(c)
}

// Lift implements imex.Importer.
func (s *Service) Lift(
	ctx context.Context,
	env imex.Envelope,
) (imex.Envelope, error) {
	c, err := decode(ctx, env)
	if err != nil {
		return imex.Envelope{}, err
	}
	return s.envelopeOf(c)
}

// decode decodes env into a Channel that has the unit of the file as the Core stores
// it. The name in a file is the handle, which text and files find a channel by.
func decode(ctx context.Context, env imex.Envelope) (Channel, error) {
	c, err := versions.DecodeImExEnvelope(ctx, env)
	if err != nil {
		return Channel{}, err
	}
	c.Handle, c.Name = c.Name, ""
	return LabelUnit(c, UnlabeledUnit, c.UnitText())
}

func (s *Service) envelopeOf(c Channel) (imex.Envelope, error) {
	c.Name = c.Handle
	env := imex.Envelope{Version: versions.Latest, Type: string(s.Type()), Name: c.Name}
	if err := env.Encode(
		file{Channel: c, Unit: c.UnitText()}, "group", "project", "units",
	); err != nil {
		return imex.Envelope{}, err
	}
	return env, nil
}

// Decode decodes env into a Channel that its Write persists in opts.Group, or with no
// group in the project of the tree (project.SharedOwner). The Write returns a
// path-scoped validation error for a file outside a tree, and when it would make
// opts.Record virtual or stored. It changes the data type of a calculated channel too,
// so the caller checks it against the calculation.
func (s *Service) Decode(ctx context.Context, env imex.Envelope) (imex.Write, error) {
	c, err := decode(ctx, env)
	if err != nil {
		return nil, err
	}
	return func(
		ctx context.Context,
		tx gorp.Tx,
		opts imex.ImportOptions,
	) (resource.ID, error) {
		if err := opts.CheckTree(s.Type()); err != nil {
			return resource.ID{}, err
		}
		owner, err := project.SharedOwner(opts.Parent, opts.Tree)
		if err != nil {
			return resource.ID{}, err
		}
		c := c
		c.Group, c.Project = opts.Group, owner
		w := s.NewWriter(tx)
		if opts.Record != nil {
			c.RawKey, err = w.update(ctx, *opts.Record, c)
		} else {
			err = w.Create(ctx, &c)
		}
		if err != nil {
			return resource.ID{}, WithoutPosition(err)
		}
		return c.ResourceID(), nil
	}, nil
}

// update writes the handle, the place, the description, the unit, and the data type of
// next to the stored channel id, and returns its key. It sends only what differs.
func (w Writer) update(
	ctx context.Context,
	id resource.ID,
	next Channel,
) (Key, error) {
	key, err := ParseKey(id.Key)
	if err != nil {
		return 0, err
	}
	var prev Channel
	if err := w.svc.NewRetrieve().
		Where(MatchKeys(key)).
		Entry(&prev).
		Exec(ctx, w.tx); err != nil {
		return 0, err
	}
	if next.Virtual != prev.Virtual {
		return 0, validate.PathedError(errors.Wrap(
			validate.ErrValidation,
			"a channel that stores its samples cannot become virtual, and a virtual "+
				"channel cannot start to store them",
		), "virtual")
	}
	if acts := changes(prev, next); len(acts) > 0 {
		if _, err := w.Apply(ctx, key, acts...); err != nil {
			return 0, err
		}
	}
	if next.DataType == prev.DataType {
		return key, nil
	}
	if err := w.ChangeDataType(ctx, key, next.DataType); err != nil {
		return 0, err
	}
	return key, nil
}

// changes returns the actions that give prev the handle, the place, the description,
// and
// the unit of next. The name stays, since a file does not hold it.
func changes(prev, next Channel) []Action {
	var acts []Action
	if next.Handle != prev.Handle {
		acts = append(acts, newSetAction(patch.Set{
			Path: []string{"handle"}, Value: next.Handle,
		}))
	}
	if !sameGroup(prev.Group, next.Group) {
		acts = append(acts, newSetAction(patch.Set{
			Path: []string{"group"}, Value: next.Group,
		}))
	}
	// The group gives the project.
	if next.Group == nil && lo.FromPtr(prev.Project) != lo.FromPtr(next.Project) {
		acts = append(acts, newSetAction(patch.Set{
			Path: []string{"project"}, Value: next.Project,
		}))
	}
	if next.Description != prev.Description {
		acts = append(acts, newSetAction(patch.Set{
			Path: []string{"description"}, Value: next.Description,
		}))
	}
	if text := next.UnitText(); text != prev.UnitText() {
		acts = append(acts, NewSetUnitAction(SetUnitPayload{Unit: text}))
	}
	return acts
}
