// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service

import (
	"context"
	"fmt"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/set"
)

// newTimeNameMigration returns the migration that finds each place where an Arc or a
// calculation uses a time channel that a v0.62 Core gave a calculated channel: a name
// in text, or a graph node input. It adds the places to uses, which
// calculation.Service.ClockMigration reads later in the same transaction, and changes
// no record. It runs before newPathMigration, while text still holds the bare names.
func newTimeNameMigration(
	arcs *arc.Service,
	uses calculation.TimeUses,
) gorp.Migration {
	return migrate.New(
		"v63_calculation_time_names",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			p, err := newTimeNamePass(ctx, tx)
			if err != nil || p == nil {
				return err
			}
			p.service, p.uses = arcs, uses
			if err := p.arcs(ctx, tx); err != nil {
				return err
			}
			return p.calculations(ctx)
		},
	)
}

// timeNamePass is the old time channels, and how stored text reads each channel name.
type timeNamePass struct {
	service *arc.Service
	uses    calculation.TimeUses
	// found holds the key of each old time channel, and of each channel that one times.
	found    set.Set[channel.Key]
	calcs    []calculation.Calculation
	channels map[channel.Key]channel.Channel
	// names binds each name as the text does, and gives each channel of found its own
	// name to write, so that a rewrite finds each place that names one.
	names *channelv1.Renames
	// oldNames holds the old names of renamed channels that the text of each resource
	// still has (channelv1.StagedOldNames).
	oldNames map[resource.ID]set.Set[string]
}

// newTimeNamePass returns the pass over the channels and calculations of tx, or nil
// when tx holds no old time channel.
func newTimeNamePass(ctx context.Context, tx gorp.Tx) (*timeNamePass, error) {
	p := &timeNamePass{found: set.New[channel.Key]()}
	if err := gorp.BindValues(gorp.NewRetrieve[calculation.Key, *calculation.Calculation](), &p.calcs).
		Exec(ctx, tx); err != nil ||
		len(p.calcs) == 0 {
		return nil, err
	}
	var channels []channel.Channel
	if err := gorp.BindValues(gorp.NewRetrieve[channel.Key, *channel.Channel](), &channels).
		Exec(ctx, tx); err != nil {
		return nil, err
	}
	p.channels = lo.KeyBy(channels, channel.Channel.Key)
	facts, err := channel.IndexFacts(ctx, tx)
	if err != nil {
		return nil, err
	}
	p.findOld(facts)
	if len(p.found) == 0 {
		return nil, nil
	}
	if p.oldNames, err = channelv1.StagedOldNames(tx); err != nil {
		return nil, err
	}
	texts := make(map[channel.Key]channelv1.TextChannel, len(channels))
	for _, c := range channels {
		texts[c.Key()] = channelv1.TextChannel{Name: c.Handle, DataType: c.DataType}
	}
	same := make(map[channel.Key]string, len(p.found))
	for k := range p.found {
		same[k] = p.channels[k].Handle
	}
	p.names = channelv1.PathRename(texts, same)
	return p, nil
}

// findOld fills p.found with each virtual index that times the output of a calculation,
// and with those outputs. facts holds the fact of each channel.
func (p *timeNamePass) findOld(facts map[channel.Key]channel.IndexFact) {
	for _, c := range p.calcs {
		out, ok := facts[c.Output]
		if !ok || out.IsIndex || out.Index == 0 {
			continue
		}
		if index, ok := facts[out.Index]; ok && index.Virtual && index.IsIndex {
			p.found.Add(index.Key, c.Output)
		}
	}
}

// find adds to p.uses each reference to a channel of p.found in srcs, the texts of the
// resource holder, which read ambient with no import. use holds the record of the
// texts.
func (p *timeNamePass) find(
	ctx context.Context,
	holder resource.ID,
	ambient []*symbol.Symbol,
	srcs []channelv1.Source,
	use calculation.TimeUse,
) error {
	results, err := channelv1.Rewriter{
		Renames:  p.names,
		Ambient:  ambient,
		OldNames: p.oldNames[holder],
	}.RewriteAll(ctx, srcs)
	if err != nil {
		return err
	}
	for i, src := range srcs {
		res := results[i]
		for _, r := range res.References {
			key, _ := p.names.Bound(r.Name)
			if !p.found.Contains(key) ||
				res.Parsed && (!r.Bound || r.Binding != symbol.KindChannel) {
				continue
			}
			use.At = fmt.Sprintf("at line %d, column %d", r.Line, r.Column+1)
			if f := src.Function; f != "" {
				use.At += fmt.Sprintf(" of function %q", f)
			}
			p.uses[key] = append(p.uses[key], use)
		}
	}
	return nil
}

// arcs finds the channels of p.found in the texts and node inputs of each Arc.
func (p *timeNamePass) arcs(ctx context.Context, tx gorp.Tx) error {
	arcs, err := storedArcs(ctx, tx)
	if err != nil {
		return err
	}
	for _, a := range arcs {
		b := a.Base()
		use := calculation.TimeUse{
			Holder: gorp.NewTarget(string(resource.TypeArc), b.Key),
			Name:   b.Name,
			Record: fmt.Sprintf("Arc %q", b.Name),
		}
		if use.Starts, err = p.service.AutoStarts(ctx, tx, b.Key); err != nil {
			return err
		}
		if err = p.find(
			ctx,
			a.ResourceID(),
			storedArcSymbols(),
			arc.Texts(a.Type(), b.Source),
			use,
		); err != nil {
			return err
		}
		for _, in := range p.service.NodeInputs(b.Source) {
			if !p.found.Contains(in.Channel) {
				continue
			}
			use.At = fmt.Sprintf("in input %q of a node of type %q", in.Param, in.Type)
			p.uses[in.Channel] = append(p.uses[in.Channel], use)
		}
	}
	return nil
}

// calculations finds the channels of p.found in the expression of each calculation.
func (p *timeNamePass) calculations(ctx context.Context) error {
	for _, c := range p.calcs {
		name := p.channels[c.Output].Handle
		if err := p.find(
			ctx,
			channel.ResourceID(c.Output),
			stl.NewSymbols(),
			[]channelv1.Source{{
				Text: c.Expression,
				Form: channelv1.FormCalculation,
			}},
			calculation.TimeUse{
				Holder: gorp.NewTarget(string(resource.TypeCalculation), c.Key),
				Name:   name,
				Record: fmt.Sprintf("Calculated channel %q", name),
			},
		); err != nil {
			return err
		}
	}
	return nil
}
