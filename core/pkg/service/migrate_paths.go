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
	"slices"
	"strings"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// newPathMigration returns the migration that moves stored text to paths, since a bare
// name now reads only a channel that is not in a folder. In the text of each Arc, each
// graph function body, and the expression of each calculated channel, a bare name reads
// the channel that it read before (channelv1.PathRename). When that channel is in a
// folder, the name becomes its path, read with cfg. The name stays bare when Arc cannot
// read the path, or when the text cannot take it, and then an Arc adds the channel to
// its lists, so that its compile refuses the bare name. A warning status reports each
// name kept bare, and each name read in a folder that channels in other folders also
// hold. It runs after newRenameReport, so text holds the new names.
func newPathMigration(cfg parser.Config, statuses *status.Service) gorp.Migration {
	return migrate.New(
		"v63_channel_paths",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			p, err := newPathPass(ctx, tx, cfg)
			if err != nil || p == nil {
				return err
			}
			w := statuses.NewWriter(tx)
			if err = p.arcs(ctx, tx, w); err != nil {
				return err
			}
			return p.calculations(ctx, tx, w)
		},
	)
}

// pathPass is how stored text reads each channel name, and where each channel is.
type pathPass struct {
	cfg     parser.Config
	renames *channelv1.Renames
	// channels holds each channel in key order.
	channels []channel.Channel
	// paths holds the path of each channel in a folder.
	paths map[channel.Key]string
	// holders holds the channels that hold each name.
	holders map[string][]channel.Key
}

// newPathPass returns the pass over the channels of tx, or nil when no channel is in a
// folder.
func newPathPass(
	ctx context.Context,
	tx gorp.Tx,
	cfg parser.Config,
) (*pathPass, error) {
	p := &pathPass{cfg: cfg, holders: make(map[string][]channel.Key)}
	if err := gorp.NewRetrieve[channel.Key, channel.Channel]().
		Entries(&p.channels).
		Exec(ctx, tx); err != nil {
		return nil, err
	}
	texts := make(map[channel.Key]channelv1.TextChannel, len(p.channels))
	var folded []channel.Channel
	for _, c := range p.channels {
		texts[c.Key()] = channelv1.TextChannel{Name: c.Name, DataType: c.DataType}
		p.holders[c.Name] = append(p.holders[c.Name], c.Key())
		if c.Group != nil {
			folded = append(folded, c)
		}
	}
	if len(folded) == 0 {
		return nil, nil
	}
	paths, err := channel.Paths(ctx, tx, folded)
	if err != nil {
		return nil, err
	}
	p.paths = make(map[channel.Key]string, len(folded))
	for i, path := range channel.PathTexts(paths) {
		p.paths[folded[i].Key()] = path
	}
	p.renames = channelv1.PathRename(texts, p.paths, cfg)
	return p, nil
}

// arcs rewrites the text of each Arc. Each channel in a folder that a text still reads
// by a bare name joins the lists of its Arc.
func (p *pathPass) arcs(ctx context.Context, tx gorp.Tx, w status.Writer) error {
	rw := channelv1.Rewriter{
		Renames: p.renames,
		Config:  p.cfg,
		Ambient: storedArcSymbols(),
	}
	var arcs []arc.Arc
	if err := gorp.NewRetrieve[arc.Key, arc.Arc]().
		Entries(&arcs).
		Exec(ctx, tx); err != nil {
		return err
	}
	var changed []arc.Arc
	for _, a := range arcs {
		b := a.Base()
		reads, writes := slices.Clone(b.Reads), slices.Clone(b.Writes)
		read := make(set.Set[channel.Key])
		done := func(src channelv1.Source, res channelv1.Result) error {
			if err := p.reportKept(
				ctx,
				w,
				"Arc",
				b.Name,
				src.Function,
				res,
			); err != nil {
				return err
			}
			if !res.Parsed {
				return nil
			}
			r, wr, err := rw.Channels(ctx, src)
			if err != nil {
				return err
			}
			kept := slices.ContainsFunc(
				res.References,
				func(r channelv1.Reference) bool {
					return r.Kept
				},
			)
			written := func(k channel.Key) bool { return p.written(k, kept) }
			reads = append(reads, slices.DeleteFunc(slices.Clone(r), written)...)
			writes = append(writes, slices.DeleteFunc(slices.Clone(wr), written)...)
			read.Add(r...)
			read.Add(wr...)
			return nil
		}
		renamed, err := renameSource(ctx, rw, &b.Source, done)
		if err != nil {
			return err
		}
		slices.Sort(reads)
		slices.Sort(writes)
		reads, writes = slices.Compact(reads), slices.Compact(writes)
		listed := !slices.Equal(reads, b.Reads) || !slices.Equal(writes, b.Writes)
		if renamed || listed {
			b.Reads, b.Writes = reads, writes
			a.SetBase(b)
			changed = append(changed, a)
		}
		if err = p.reportRepeats(ctx, w, "Arc", b.Name, read); err != nil {
			return err
		}
	}
	return gorp.WrapWriter[arc.Key, arc.Arc](tx).Set(ctx, changed...)
}

// calculations rewrites the expression of each calculated channel.
func (p *pathPass) calculations(
	ctx context.Context,
	tx gorp.Tx,
	w status.Writer,
) error {
	rw := channelv1.Rewriter{
		Renames: p.renames,
		Config:  p.cfg,
		Ambient: stl.NewSymbols(),
	}
	var changed []channel.Channel
	for _, c := range p.channels {
		if c.Expression == "" {
			continue
		}
		res, err := rw.Rewrite(
			ctx,
			channelv1.Source{Text: c.Expression, Form: channelv1.FormCalculation},
		)
		if err != nil {
			return err
		}
		const noun = "calculated channel"
		if err = p.reportKept(ctx, w, noun, c.Name, "", res); err != nil {
			return err
		}
		read := make(set.Set[channel.Key])
		for _, r := range res.References {
			if k, ok := p.renames.Bound(r.Name); ok && r.Binding == symbol.KindChannel {
				read.Add(k)
			}
		}
		if err = p.reportRepeats(ctx, w, noun, c.Name, read); err != nil {
			return err
		}
		if res.Text != c.Expression {
			c.Expression = res.Text
			changed = append(changed, c)
		}
	}
	return gorp.WrapWriter[channel.Key, channel.Channel](tx).Set(ctx, changed...)
}

// written reports whether a text that reads the channel with key reads it by a path
// after the pass: the channel is in a folder that Arc can read, and the text kept no
// reference. A channel that is not in a folder counts as written.
func (p *pathPass) written(key channel.Key, kept bool) bool {
	path, ok := p.paths[key]
	if !ok {
		return true
	}
	_, unreadable := parser.UnreadableHint(path, p.cfg)
	return !kept && !unreadable
}

// reportKept writes a warning status for each reference that res kept bare in the text
// of the noun named holder, or of its graph function named function.
func (p *pathPass) reportKept(
	ctx context.Context,
	w status.Writer,
	noun, holder, function string,
	res channelv1.Result,
) error {
	if function != "" {
		noun = fmt.Sprintf("function %q of %s", function, noun)
	}
	for _, r := range res.References {
		if !r.Kept {
			continue
		}
		why := "the text does not parse, or its names do not bind"
		switch {
		case r.Captured:
			why = "a symbol that the text declares holds the name there, or the " +
				"path names a member of an imported module"
		case r.Bound:
			why = "the upgrade keeps a whole text when it cannot write one of its paths"
		}
		s := status.Status[any]{
			Name:    holder,
			Variant: status.VariantWarning,
			Message: "Kept a channel name in text",
			Description: fmt.Sprintf(
				"The text of %s %q reads channel %q at line %d, column %d. A bare "+
					"name now reads only a channel that is not in a folder, but the "+
					"upgrade did not write the path %q, because %s. Edit the text, or "+
					"rename a folder of the path, so that the text reads the path.",
				noun,
				holder,
				r.Name,
				r.Line,
				r.Column+1,
				r.NewName,
				why,
			),
			Time: telem.Now(),
		}
		if err := w.Set(ctx, &s); err != nil {
			return err
		}
	}
	return nil
}

// reportRepeats writes a warning status for each channel in a folder that the text of
// the noun named holder reads, of the keys in read, when other channels hold its name.
func (p *pathPass) reportRepeats(
	ctx context.Context,
	w status.Writer,
	noun, holder string,
	read set.Set[channel.Key],
) error {
	keys := read.Slice()
	slices.Sort(keys)
	for _, k := range keys {
		path, folded := p.paths[k]
		if !folded {
			continue
		}
		name := p.pathName(k)
		holders := p.holders[name]
		if len(holders) < 2 {
			continue
		}
		var others []string
		for _, h := range holders {
			if other, ok := p.paths[h]; h != k {
				if !ok {
					other = name
				}
				others = append(others, fmt.Sprintf("%q", other))
			}
		}
		s := status.Status[any]{
			Name:    holder,
			Variant: status.VariantWarning,
			Message: "Chose one of several channels of a name",
			Description: fmt.Sprintf(
				"The text of %s %q reads %q, which more than one channel holds. The "+
					"upgrade kept the channel that the Core read before, %q. The "+
					"others are %s. To read one of them, use its path.",
				noun,
				holder,
				name,
				path,
				strings.Join(others, ", "),
			),
			Time: telem.Now(),
		}
		if err := w.Set(ctx, &s); err != nil {
			return err
		}
	}
	return nil
}

// pathName returns the name of the channel in a folder with key: the last segment of
// its path.
func (p *pathPass) pathName(key channel.Key) string {
	path := p.paths[key]
	return path[strings.LastIndex(path, ".")+1:]
}
