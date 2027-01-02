// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation

import (
	"context"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/versions"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelversions "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/jsonschema"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

var _ imex.ImportExporter = (*Service)(nil)

// Type implements imex.ImportExporter.
func (*Service) Type() resource.Type { return resource.TypeCalculation }

// Match reports false: calculations have no Console-era file shape to recognize.
func (*Service) Match(map[string]any) bool { return false }

// RequiresLinks reports false: a calculation works with no primary and no reset
// channel.
func (*Service) RequiresLinks() bool { return false }

// Format implements imex.Importer.
func (*Service) Format(string) imex.Format {
	return imex.Format{
		Type:       resource.TypeCalculation,
		Version:    versions.Latest,
		Definition: versions.Definition,
		Absent:     []string{readsField, channelversions.UnitsField},
		Added: map[string]*jsonschema.Schema{
			channelversions.UnitsField: channelversions.FileUnitsSchema(),
		},
		Links: versions.Links,
	}
}

// readsField holds the channels that a compile finds, so a file leaves it out.
const readsField = "reads"

// file is the body of the file of a calculation, which has the name of its output.
type file struct {
	// DataType is the data type of the output.
	DataType telem.DataType `json:"data_type"`
	Calculation
	// Units replaces the units of Calculation, which hold keys of this Core.
	Units []channelversions.FileUnit `json:"units,omitzero"`
}

// Export retrieves the calculation identified by id from snap and serializes it with
// the name and the data type of its output, stamping versions.Latest. Export returns
// query.ErrNotFound if no calculation has id.Key.
func (s *Service) Export(
	ctx context.Context,
	snap gorp.Snapshot,
	id resource.ID,
) (imex.Envelope, error) {
	key, err := resource.ParseUUIDKey(id)
	if err != nil {
		return imex.Envelope{}, err
	}
	var c Calculation
	if err = s.NewRetrieve().
		Where(MatchKeys(key)).
		Entry(&c).
		Exec(ctx, snap); err != nil {
		return imex.Envelope{}, err
	}
	output, err := s.output(ctx, snap, c)
	if err != nil {
		return imex.Envelope{}, err
	}
	units, err := s.channels.FileUnits(ctx, snap, fileChannels(c), c.Units)
	if err != nil {
		return imex.Envelope{}, err
	}
	return s.envelopeOf(output.Handle, file{
		DataType: output.DataType, Calculation: c, Units: units,
	})
}

// Lift implements imex.Importer.
func (s *Service) Lift(
	ctx context.Context,
	env imex.Envelope,
) (imex.Envelope, error) {
	f, err := decodeFile(ctx, env)
	if err != nil {
		return imex.Envelope{}, err
	}
	return s.envelopeOf(env.Name, f)
}

func (s *Service) envelopeOf(name string, f file) (imex.Envelope, error) {
	env := imex.Envelope{
		Version: versions.Latest, Type: string(s.Type()), Name: name,
	}
	if err := env.Encode(f, "output", readsField); err != nil {
		return imex.Envelope{}, err
	}
	return env, nil
}

// decodeFile returns the file that env holds.
func decodeFile(ctx context.Context, env imex.Envelope) (file, error) {
	c, err := versions.DecodeImExEnvelope(ctx, env)
	if err != nil {
		return file{}, err
	}
	units, err := versions.DecodeUnits(env)
	if err != nil {
		return file{}, err
	}
	f, err := env.Decode[struct {
		DataType telem.DataType `json:"data_type"`
	}]()
	return file{DataType: f.DataType, Calculation: c, Units: units}, err
}

// Decode decodes env into a Calculation that its Write persists on the channel with the
// name of env in opts.Group, or with no group at the top of the project of the tree
// (project.SharedOwner). The Write runs after that channel and each channel that the
// expression reads exist, and after the write of each calculation that it reads. It
// returns a path-scoped validation error for a file outside a tree, when the folder has
// no such channel, and when the expression does not give the data type of the file. It
// fails as Writer.Create and Writer.Apply do.
func (s *Service) Decode(ctx context.Context, env imex.Envelope) (imex.Write, error) {
	f, err := decodeFile(ctx, env)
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
		output, err := s.outputAt(ctx, tx, env.Name, opts)
		if err != nil {
			return resource.ID{}, err
		}
		c := f.Calculation
		c.Output = output.Key()
		w := s.importWriter(tx, opts)
		if opts.Record != nil {
			err = w.update(ctx, *opts.Record, output, &c, f.Units)
		} else {
			c.Units, err = w.unitsOfFile(ctx, output, c, f.Units, Calculation{})
			if err != nil {
				return resource.ID{}, err
			}
			err = withoutOutput(w.Create(ctx, &c))
		}
		if err != nil {
			return resource.ID{}, uncompiled(err)
		}
		output, err = s.output(ctx, tx, c)
		if err != nil {
			return resource.ID{}, err
		}
		if output.DataType != f.DataType {
			return resource.ID{}, validate.PathedError(errors.Wrapf(
				validate.ErrValidation,
				"the expression gives %s, but the file says %s",
				output.DataType,
				f.DataType,
			), "data_type")
		}
		return ResourceID(c.Key), nil
	}, nil
}

// ImportFile is the file of a calculation in a tree, and the options of its import.
type ImportFile struct {
	Envelope imex.Envelope
	Options  imex.ImportOptions
}

// ImportOrder returns the indexes of files in the order in which the writes that Decode
// returns for them succeed: each calculation after those of files that it reads. The
// channels of files must exist in tx. The place of a calculation that is not valid, or
// that reads itself through others, means nothing, and its write returns the error.
func (s *Service) ImportOrder(
	ctx context.Context,
	tx gorp.Tx,
	files []ImportFile,
) ([]int, error) {
	var (
		reads    = make([][]channel.Key, len(files))
		byOutput = make(map[channel.Key]int, len(files))
		analyzer = s.NewWriter(tx).newAnalyzer()
	)
	for i, f := range files {
		c, err := versions.DecodeImExEnvelope(ctx, f.Envelope)
		if err != nil {
			continue
		}
		output, err := s.outputAt(ctx, tx, f.Envelope.Name, f.Options)
		if errors.Is(err, validate.ErrValidation) {
			continue
		}
		if err != nil {
			return nil, err
		}
		byOutput[output.Key()] = i
		// The reads need no units: the result names them also when units do not match.
		result, err := analyzer.AnalyzeExpression(
			ctx, output, c.Expression, compiler.HasDerivative(c.Operations), nil,
		)
		if _, ok := errors.AsType[*diagnostics.Diagnostics](err); err != nil && !ok {
			return nil, err
		}
		reads[i] = slices.Concat(result.Deps, Resets(c.Operations))
	}
	order := make([]int, 0, len(files))
	seen := make(set.Set[int], len(files))
	var add func(i int)
	add = func(i int) {
		if seen.Contains(i) {
			return
		}
		seen.Add(i)
		for _, read := range reads[i] {
			if j, ok := byOutput[read]; ok {
				add(j)
			}
		}
		order = append(order, i)
	}
	for i := range files {
		add(i)
	}
	return order, nil
}

// outputAt returns the channel with name at the place of opts.
func (s *Service) outputAt(
	ctx context.Context,
	tx gorp.Tx,
	name string,
	opts imex.ImportOptions,
) (channel.Channel, error) {
	place := group.Sibling{Name: name}
	if opts.Group != nil {
		place.Parent = *opts.Group
	} else {
		owner, err := project.SharedOwner(opts.Parent, opts.Tree)
		if err != nil {
			return channel.Channel{}, err
		}
		if owner != nil {
			place.Project = *owner
		}
	}
	var output channel.Channel
	err := s.channels.NewRetrieve().
		Where(channel.MatchSiblings(place)).
		Entry(&output).
		Exec(ctx, tx)
	if errors.Is(err, query.ErrNotFound) {
		return channel.Channel{}, validate.PathedError(errors.Wrapf(
			validate.ErrValidation, "the folder has no channel named %q", name,
		), "name")
	}
	if err != nil {
		return channel.Channel{}, err
	}
	return output, nil
}

// importWriter returns a writer whose errors name only the channels that
// opts.Retrievable allows.
func (s *Service) importWriter(tx gorp.Tx, opts imex.ImportOptions) Writer {
	allowed := opts.Retrievable
	if allowed == nil {
		allowed = func(resource.ID) bool { return false }
	}
	return s.NewWriter(tx).WithAllowed(allowed)
}

// update gives c, which writes output, the key of the stored calculation id, and writes
// what differs in c and in units, the units of its file, to it.
func (w Writer) update(
	ctx context.Context,
	id resource.ID,
	output channel.Channel,
	c *Calculation,
	units []channelversions.FileUnit,
) (err error) {
	if c.Key, err = resource.ParseUUIDKey(id); err != nil {
		return err
	}
	var prev Calculation
	if err := w.svc.NewRetrieve().
		Where(MatchKeys(c.Key)).
		Entry(&prev).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	if prev.Output != c.Output {
		return validate.PathedError(errors.Wrap(
			validate.ErrValidation, "a calculation cannot move to another channel",
		), "name")
	}
	if c.Units, err = w.unitsOfFile(ctx, output, *c, units, prev); err != nil {
		return err
	}
	if !slices.Equal(c.Units, prev.Units) {
		if err = w.setUnits(ctx, c.Key, c.Units); err != nil {
			return err
		}
	}
	acts := changes(prev, *c)
	// Without a set, the save drops a primary that does not fit the new expression.
	if c.Primary != nil && samePrimary(c.Primary, prev.Primary) {
		acts = append(acts, primaryAction(c.Primary))
	}
	// Also with no action, Apply gives the output the data type of the expression.
	_, err = w.Apply(ctx, c.Key, acts...)
	return err
}

// uncompiled returns err as a validation error of the expression when err says that the
// expression does not compile, since the file is wrong then. It returns every other
// error unchanged.
func uncompiled(err error) error {
	d, ok := errors.AsType[*diagnostics.Diagnostics](err)
	if !ok {
		return err
	}
	return validate.PathedError(
		errors.Wrap(validate.ErrValidation, d.Error()), "expression",
	)
}

// fileChannels returns the channels whose units the file of c names: the ones that c
// reads, and its output when c gives it another unit than the one of the channel.
func fileChannels(c Calculation) []channel.Key {
	return lo.Filter(channelsOf(c), func(key channel.Key, _ int) bool {
		return key != c.Output ||
			slices.ContainsFunc(c.Units, func(u channel.UnitUse) bool {
				return u.Channel == key
			})
	})
}

// unitsOfFile returns the units of c, the calculation of a file that names file. prev
// is the stored calculation that the file changes, or the zero Calculation for a new
// one. The numbers are in the first unit of a channel that gets no unit from the file.
func (w Writer) unitsOfFile(
	ctx context.Context,
	output channel.Channel,
	c Calculation,
	file []channelversions.FileUnit,
	prev Calculation,
) ([]channel.UnitUse, error) {
	uses, settled, err := w.channels.NewWriter(w.tx).
		UsesOfFile(ctx, file, prev.Units, fileChannels(prev))
	if err != nil {
		return nil, err
	}
	// An expression that does not compile names its channels too. The write reports it.
	result, err := w.newAnalyzer().AnalyzeExpression(
		ctx, output, c.Expression, compiler.HasDerivative(c.Operations), uses,
	)
	if _, ok := errors.AsType[*diagnostics.Diagnostics](err); err != nil && !ok {
		return nil, err
	}
	return w.channels.PinFirstUnits(
		ctx, w.tx, uses, lo.Without(result.Deps, append(settled, output.Key())...),
	)
}

// withoutOutput returns err without the path of the output, which no file holds.
func withoutOutput(err error) error {
	pe, ok := errors.AsType[validate.PathError](err)
	if !ok || !slices.Equal(pe.Path, []string{"output"}) {
		return err
	}
	return pe.Err
}
