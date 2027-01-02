// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package schematic

import (
	"context"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic/symbol"
	"github.com/synnaxlabs/synnax/pkg/service/schematic/versions"
	v13 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v13"
	v14 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v14"
	"github.com/synnaxlabs/x/patch"
)

var _ imex.ImportExporter = (*Service)(nil)

// Type implements imex.ImportExporter.
func (s *Service) Type() resource.Type { return resource.TypeSchematic }

// Match reports whether body is a legacy Console schematic state, which persists the
// document inline under nodes and props. The markers are frozen historical file shapes.
func (*Service) Match(body map[string]any) bool {
	_, hasNodes := body["nodes"]
	_, hasProps := body["props"]
	return hasNodes && hasProps
}

// RequiresLinks reports false: a schematic works with no channel in a node, and the
// import keeps a link that holds 0 as no channel.
func (*Service) RequiresLinks() bool { return false }

// Format implements imex.Importer.
func (*Service) Format(string) imex.Format {
	return imex.Format{
		Type:       resource.TypeSchematic,
		Version:    versions.Latest,
		Definition: versions.Definition,
		Links:      links,
	}
}

// links are the fields of a schematic file that name other records. The page of an
// off-page reference can be a view of several types, so no generated link covers it.
var links = append(slices.Clip(versions.Links), imex.Link{
	Path:     "nodes.*.config.page",
	ID:       true,
	Union:    "nodes.*.config.variant",
	Variants: []string{string(OffPageReferenceNodeConfigType)},
})

// Decode decodes env into a Schematic that its Write creates in project.ViewOwner. A
// group must be in the same project. Without opts.Record, the key of env is
// discarded so every import mints a new resource. Each select and state indicator of a
// file older than v14 gets an enumeration for its options, as at upgrade, shared with
// equal lists of the same file. Each light of such a file with an on color gets an
// enumeration with On in that color. Each custom node of such a file with state
// overrides gets the enumeration or symbol copy that the upgrade gives it, and each
// custom actuator whose symbol does not actuate gets a copy that does, when
// opts.Retrievable allows the symbol and each enumeration that the node needs. A copy
// goes in the group of its symbol, so the import needs create on symbols and update on
// that group. The schematic clears each channel key the Core never issued. It drops
// each named color and each enumeration that the Core does not hold, so a select that
// loses its enumeration draws no states and a readout draws the number. A node whose
// custom symbol the Core does not hold draws a missing symbol with the same key, and
// every other node or line drops the bindings that its kind orphans. A unit of a file
// older than v14 is only text, so a number keeps its value: it takes the unit of its
// channel when it would convert. A symbol that names no unit is in the first unit of
// its channel. An unknown envelope version is a path-scoped validation error.
func (s *Service) Decode(ctx context.Context, env imex.Envelope) (imex.Write, error) {
	sch, err := versions.DecodeImExEnvelope(ctx, env)
	if err != nil {
		return nil, err
	}
	old, isOld, err := versions.DecodeV13(ctx, env)
	if err != nil {
		return nil, err
	}
	return func(
		ctx context.Context,
		tx gorp.Tx,
		opts imex.ImportOptions,
	) (resource.ID, error) {
		proj, err := project.ViewOwner(opts.Parent, opts.Tree)
		if err != nil {
			return resource.ID{}, err
		}
		if err := project.ValidateGroup(
			ctx, tx, proj, opts.Group, resource.TypeSchematic,
		); err != nil {
			return resource.ID{}, err
		}
		sch.Group, sch.Project = nil, nil
		if isOld {
			if err := s.importOld(ctx, tx, &sch, old, opts.Retrievable); err != nil {
				return resource.ID{}, err
			}
		}
		if err := s.fitNodes(ctx, tx, &sch); err != nil {
			return resource.ID{}, err
		}
		if err := s.fitLines(&sch); err != nil {
			return resource.ID{}, err
		}
		if err = s.table.MoveTargets(ctx, tx, &sch, opts.Move); err != nil {
			return resource.ID{}, err
		}
		if _, err = s.table.DropDangling(ctx, tx, &sch); err != nil {
			return resource.ID{}, err
		}
		if err = s.units().Import(ctx, tx, &sch, !isOld); err != nil {
			return resource.ID{}, err
		}
		sch.Group, sch.Project = opts.Group, proj
		w := s.NewWriter(tx).WithRenameIfTaken(opts.RenameIfTaken)
		if opts.Record != nil {
			err = w.replace(ctx, *opts.Record, &sch)
		} else {
			err = w.Create(ctx, &sch)
		}
		if err != nil {
			return resource.ID{}, err
		}
		return ResourceID(sch.Key), nil
	}, nil
}

// importOld gives sch, lifted from the old schematic old, the enumerations and symbol
// copies that its selects, state indicators, lights, and custom nodes need. Each import
// makes its own records. A node keeps its symbol when retrievable rejects the symbol or
// an enumeration that the node needs, and a nil retrievable rejects all.
func (s *Service) importOld(
	ctx context.Context,
	tx gorp.Tx,
	sch *Schematic,
	old v13.Schematic,
	retrievable func(resource.ID) bool,
) error {
	intern := s.cfg.Enumeration.NewWriter(tx).NewInterner().Intern
	if err := v14.InternStates(
		ctx,
		sch,
		old,
		intern,
		s.cfg.Instrumentation,
	); err != nil {
		return err
	}
	if err := v14.InternLights(ctx, sch, old, intern); err != nil {
		return err
	}
	return v14.ImportCustomNodes(
		ctx,
		tx,
		sch,
		old,
		func(id resource.ID) bool { return retrievable != nil && retrievable(id) },
		intern,
		func(ctx context.Context, sym *symbol.Symbol) error {
			return s.Symbol.NewWriter(tx).WithRenameIfTaken(true).Create(ctx, sym)
		},
	)
}

// fitNodes makes each node of sch whose custom symbol tx lacks draw a missing symbol
// with the same key, so DropDangling keeps the node, and drops the bindings that the
// symbol of each other node orphans. A container whose custom outline tx lacks draws a
// missing outline with the same key in the same way.
func (s *Service) fitNodes(ctx context.Context, tx gorp.Tx, sch *Schematic) error {
	held, err := s.NewWriter(tx).customSymbols(ctx, customKeys(*sch))
	if err != nil {
		return err
	}
	for i, n := range sch.Nodes {
		if box, ok := n.Config.Variant.(GroupBoxNodeConfig); ok && box.Wall != nil {
			box.Wall.Outline = fitRef(box.Wall.Outline, held)
			sch.Nodes[i].Config.Variant = box
			continue
		}
		cfg, ok := n.Config.Variant.(SymbolNodeConfig)
		if !ok {
			continue
		}
		switch ref := cfg.Spec.Variant.(type) {
		case symbol.BuiltinRef:
			if b, ok := s.builtins[ref.Name]; ok {
				cfg, _ = dropOrphans(cfg, b.States, b.Commands)
			}
		case symbol.CustomRef:
			if sym, ok := held[ref.Key]; ok {
				cfg, _ = dropOrphans(cfg, sym.Data.States, sym.Data.Commands)
			} else {
				cfg.Spec = fitRef(cfg.Spec, held)
			}
		}
		sch.Nodes[i].Config.Variant = cfg
	}
	return nil
}

// fitLines drops bindings that no longer apply to a line before resolving links.
func (s *Service) fitLines(sch *Schematic) error {
	for i, e := range sch.Edges {
		kind, bindings := lineBindings(e.Config)
		if len(bindings) == 0 {
			continue
		}
		kept, changed := dropOrphanStates(bindings, s.lines[kind].States)
		for j := range kept {
			b := &kept[j]
			if overridesLineEnumeration(*b) {
				b.Enumeration, b.Match, b.Default = nil, nil, nil
				changed = true
			}
			if src, ok := lineCommand(*b); ok {
				src.Command = nil
				b.Source = &Source{Variant: src}
				changed = true
			}
		}
		if !changed {
			continue
		}
		c, err := patch.Begin(patch.Set{Path: []string{"states"}, Value: kept})
		if err != nil {
			return err
		}
		if err := sch.Edges[i].Config.Patch(c); err != nil {
			return err
		}
	}
	return nil
}

// fitRef returns ref, or a missing symbol with the same key when ref names a custom
// symbol that held lacks.
func fitRef(ref symbol.Ref, held map[symbol.Key]symbol.Symbol) symbol.Ref {
	custom, ok := ref.Variant.(symbol.CustomRef)
	if !ok {
		return ref
	}
	if _, ok = held[custom.Key]; ok {
		return ref
	}
	return symbol.Ref{Variant: symbol.MissingRef{Key: custom.Key.String()}}
}

// customKeys returns the keys of the custom symbols that the nodes of s draw, and of
// the custom outlines of its containers.
func customKeys(s Schematic) []symbol.Key {
	var keys []symbol.Key
	for _, n := range s.Nodes {
		var ref symbol.Ref
		switch cfg := n.Config.Variant.(type) {
		case SymbolNodeConfig:
			ref = cfg.Spec
		case GroupBoxNodeConfig:
			if cfg.Wall == nil {
				continue
			}
			ref = cfg.Wall.Outline
		default:
			continue
		}
		if custom, ok := ref.Variant.(symbol.CustomRef); ok {
			keys = append(keys, custom.Key)
		}
	}
	return lo.Uniq(keys)
}
