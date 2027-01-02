// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package session

import (
	"context"
	"slices"
	"strconv"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// importChange names an import in the token of its plan, as the impact API names it.
const importChange = "import"

// File is one file to import through impact.
type File struct {
	// Text is the text of the file, as the import route takes it.
	Text string
	// Options are the options of the import. Options.Retrievable also decides which
	// channels and groups a path of the file can name.
	Options imex.ImportOptions
	// Tree reports whether the file is a file of a tree, which holds no key of its
	// record and names each other record by its path. Its import updates the record of
	// its type that has its name, in Options.Group and in the project Options.Parent,
	// and makes a new record there when none has it. An update keeps the fields that an
	// export leaves out. The file can be of any version. One from before trees names
	// each other record by its key, as a file that is not of a tree does.
	// Options.Parent is zero for a global record. The caller refuses a plan with a
	// record that the subject cannot read. A nil Options.Retrievable lets a path name
	// every record.
	Tree bool
	// Beside is the text of the file of the tree beside this one with the same name,
	// such as the source of an Arc program (imex.Format.Text). Nil means none.
	Beside *string
}

// PlanImport plans the import of f as snap holds it, with the picks of opts. The plan
// holds one entry for each distinct raw key of a channel link in f. The entry of a live
// channel keeps the link by default, and has the path of the channel unless the subject
// cannot retrieve a group above it. It offers drop too, unless a record of the type of
// f needs each of its channel links (imex.Importer.RequiresLinks). The entry of a key
// of no live channel takes drop, or detach for such a type, or retarget with the path
// of another channel when a link that reads it moves there (imex.Service.PlanMove). It
// offers nothing, and a pick for it has no effect. A path of f that matches no channel
// fails, as the import route fails. The records of the plan hold the record that a file
// of a tree updates. PlanImport writes nothing.
func PlanImport(
	ctx context.Context,
	registry *imex.Service,
	channels *channel.Service,
	resources *resource.Service,
	snap gorp.Snapshot,
	f File,
	opts impact.PlanOptions,
) (impact.Plan, error) {
	chosen, err := impact.NewPicks(opts)
	if err != nil {
		return impact.Plan{}, err
	}
	p, err := planFile(ctx, registry, channels, resources, snap, f, &chosen)
	if err != nil {
		return impact.Plan{}, err
	}
	return p.plan, nil
}

// ApplyImport imports f in tx with the picks of opts, as PlanImport plans it, and
// returns a plan whose records hold the record that it wrote. It fails with an
// impact.PlanChangedError before any write when opts.Token names another plan; an empty
// token skips the check. With no picks and no token, the plan holds no entries, and
// the import writes what the import route writes: it drops the keys that Import.DropNew
// drops, and reports the rest through ReportKeyLinks. Each link of an entry that takes
// drop or detach holds 0 when the importer writes the record.
func ApplyImport(
	ctx context.Context,
	registry *imex.Service,
	channels *channel.Service,
	resources *resource.Service,
	statuses *status.Service,
	ins alamos.Instrumentation,
	tx gorp.Tx,
	f File,
	opts impact.ApplyOptions,
) (impact.Plan, error) {
	var chosen *impact.Picks
	if opts.Token != "" || len(opts.Picks) > 0 {
		picks, err := impact.NewPicks(impact.PlanOptions{Picks: opts.Picks})
		if err != nil {
			return impact.Plan{}, err
		}
		chosen = &picks
	}
	p, err := planFile(ctx, registry, channels, resources, tx, f, chosen)
	if err != nil {
		return impact.Plan{}, err
	}
	if opts.Token != "" && p.plan.Token != opts.Token {
		return impact.Plan{}, impact.PlanChangedError{Plan: p.plan}
	}
	write := p.write
	if len(p.dropped) > 0 {
		p.imp.links.Drop(p.dropped...)
		if write, err = p.imp.Decode(p.env, f.Options.Filename); err != nil {
			return impact.Plan{}, err
		}
	}
	id, err := write(ctx, tx, p.options)
	if err != nil {
		return impact.Plan{}, err
	}
	if chosen == nil {
		links, err := p.imp.KeyLinks()
		if err != nil {
			return impact.Plan{}, err
		}
		if err = ReportKeyLinks(
			ctx,
			tx,
			p.options,
			statuses,
			ins,
			imex.NameOf(p.env, f.Options.Filename),
			links,
		); err != nil {
			return impact.Plan{}, err
		}
	}
	p.plan.Records = []resource.ID{id}
	p.plan.Token = opts.Token
	return p.plan, nil
}

// filePlan is the plan of the import of one file, and what its apply needs.
type filePlan struct {
	plan impact.Plan
	imp  *Import
	env  imex.Envelope
	// options are the options of the write.
	options imex.ImportOptions
	// write writes the file as it was decoded, with each live channel kept.
	write imex.Write
	// dropped are the live channels whose entries take drop.
	dropped []channel.Key
}

// planFile decodes f through a new Import on snap and plans its raw keys. With nil
// chosen, the plan holds no entries. A pick for the entry of a key of no channel has no
// effect. Another pick that chosen.Check refuses fails.
func planFile(
	ctx context.Context,
	registry *imex.Service,
	channels *channel.Service,
	resources *resource.Service,
	snap gorp.Snapshot,
	f File,
	chosen *impact.Picks,
) (filePlan, error) {
	env, err := decodeText(f)
	if err != nil {
		return filePlan{}, err
	}
	options := f.Options
	options.Tree = f.Tree
	if f.Tree {
		if env, options.Record, err = readTree(
			ctx, registry, channels, resources, snap, f, env,
		); err != nil {
			return filePlan{}, err
		}
	}
	required, err := registry.RequiresLinks(env)
	if err != nil {
		return filePlan{}, err
	}
	proj, err := ProjectOf(registry, env, options)
	if err != nil {
		return filePlan{}, err
	}
	imp := NewImport(ctx, registry, channels, snap, proj, f.Options.Retrievable)
	if chosen == nil {
		imp.DropNew()
	}
	write, err := imp.Decode(env, f.Options.Filename)
	if err != nil {
		return filePlan{}, err
	}
	if err = imp.Err(); err != nil {
		return filePlan{}, err
	}
	p := filePlan{imp: imp, env: env, options: options, write: write}
	if options.Record != nil {
		p.plan.Records = []resource.ID{*options.Record}
	}
	if chosen == nil {
		return p, nil
	}
	if err = p.planKeys(
		ctx, registry, channels, snap, f.Options, required, *chosen,
	); err != nil {
		return filePlan{}, err
	}
	p.plan.Token = tokenOf(f, p.plan)
	return p, nil
}

// planKeys adds an entry to the plan for each raw key of the file, with the pick that
// chosen holds for it. It fails on a pick that chosen.Check refuses.
func (p *filePlan) planKeys(
	ctx context.Context,
	registry *imex.Service,
	channels *channel.Service,
	snap gorp.Snapshot,
	opts imex.ImportOptions,
	required bool,
	chosen impact.Picks,
) error {
	var keys []channel.Key
	for _, f := range p.imp.raw {
		keys = append(keys, f.keys...)
	}
	paths, err := channels.LinkPaths(ctx, snap, opts.Retrievable, keys...)
	if err != nil {
		return err
	}
	p.plan.Entries = make([]impact.Entry, 0, len(keys))
	for _, k := range keys {
		e := entryOf(k, paths, required, chosen)
		if len(e.Choices) == 0 {
			target := gorp.NewTarget(string(resource.TypeChannel), k)
			path, moves, err := registry.PlanMove(ctx, snap, p.env, opts, target)
			if err != nil {
				return err
			}
			if moves {
				e.Effect = impact.EffectRetarget
			}
			if path != "" {
				e.Path = &path
			}
		}
		if e.Effect == impact.EffectDrop && len(e.Choices) > 0 {
			p.dropped = append(p.dropped, k)
		}
		p.plan.Entries = append(p.plan.Entries, e)
	}
	if err = chosen.Check(offered(p.plan.Entries)); err != nil {
		return err
	}
	slices.SortFunc(p.plan.Entries, impact.CompareEntries)
	return nil
}

// decodeText returns the envelope of the text of f.
func decodeText(f File) (imex.Envelope, error) {
	var env imex.Envelope
	if err := imex.Codec.Decode([]byte(f.Text), &env); err != nil {
		return imex.Envelope{}, validate.PathedError(
			errors.Wrapf(validate.ErrValidation, "invalid file: %v", err),
			"file",
		)
	}
	return env, nil
}

// tokenOf returns the token of plan, a plan of the import of f.
func tokenOf(f File, plan impact.Plan) string {
	return impact.Token(
		importChange,
		plan.Records,
		plan,
		f.Text,
		f.Options.Filename,
		f.Options.Parent.String(),
		groupText(f),
		strconv.FormatBool(f.Tree),
		f.Options.Folder.String(),
		f.Options.Rack.String(),
		strconv.FormatBool(f.Beside != nil),
		lo.FromPtr(f.Beside),
	)
}

// offered returns the entries that offer a choice. The entry of a key of no channel
// offers nothing. A pick for it comes from a plan made while the channel was live, as a
// pick for a record that no entry holds does.
func offered(entries []impact.Entry) []impact.Entry {
	return slices.DeleteFunc(slices.Clone(entries), func(e impact.Entry) bool {
		return len(e.Choices) == 0
	})
}

// entryOf returns the entry of the raw key k with its pick in chosen. paths holds the
// path of each live channel, empty when the subject cannot retrieve it or a group above
// it. The entry of a key of no live channel offers nothing.
func entryOf(
	k channel.Key,
	paths map[channel.Key]string,
	required bool,
	chosen impact.Picks,
) impact.Entry {
	e := impact.Entry{Record: channel.ResourceID(k)}
	path, live := paths[k]
	if !live {
		e.Effect = impact.EffectDrop
		if required {
			e.Effect = impact.EffectDetach
		}
		return e
	}
	e.Choices = []impact.Effect{impact.EffectKeep}
	if !required {
		e.Choices = append(e.Choices, impact.EffectDrop)
	}
	e.Default = new(impact.EffectKeep)
	if path != "" {
		e.Path = &path
	}
	e.Effect = chosen.Of(e)
	return e
}

// groupText returns the key of the group of f as text, or "" for none.
func groupText(f File) string {
	if f.Options.Group == nil {
		return ""
	}
	return f.Options.Group.String()
}
