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
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// newPathMigration returns the migration that moves stored text to paths, since a bare
// name now reads only a channel that is not in a folder. In the text of each Arc, each
// graph function body, and the expression of each calculation, a bare name reads the
// channel of that name with the highest key (channelv1.PathRename), since an older Core
// read any one of them, in no fixed order. When that channel is in a folder, the name
// becomes its path, in quotes where Arc needs them. The name stays when the text cannot
// take the path, and then an Arc adds the channel to its lists, and a calculation to
// its reads, which their compiles check. A warning status reports each name kept. It
// also reports each name in a folder whose path the upgrade wrote, when channels in
// other folders also hold the name. It runs after newRenameReport, so text holds the
// new names. A text that still holds the old name of a renamed channel keeps it, since
// another channel can hold that name now, and newRenameReport reported it.
func newPathMigration(statuses *status.Service) gorp.Migration {
	return migrate.New(
		"v63_channel_paths",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			p, err := newPathPass(ctx, tx)
			if err != nil {
				return err
			}
			if p != nil {
				w := statuses.NewWriter(tx)
				if err := p.arcs(ctx, tx, w); err != nil {
					return err
				}
				if err := p.calculations(ctx, tx, w); err != nil {
					return err
				}
			}
			return channelv1.ClearTextSites(ctx, tx)
		},
	)
}

// pathPass is how stored text reads each channel name, and where each channel is.
type pathPass struct {
	renames *channelv1.Renames
	// channels holds each channel in key order.
	channels []channel.Channel
	// holders holds the channels that hold each name.
	holders map[string][]channel.Key
	// oldNames holds the old names of renamed channels that the text of each resource
	// still has (channelv1.StagedOldNames).
	oldNames map[resource.ID]set.Set[string]
}

// newPathPass returns the pass over the channels of tx, or nil when no channel is in a
// folder.
func newPathPass(
	ctx context.Context,
	tx gorp.Tx,
) (*pathPass, error) {
	p := &pathPass{holders: make(map[string][]channel.Key)}
	if err := gorp.BindValues(gorp.NewRetrieve[channel.Key, *channel.Channel](), &p.channels).
		Exec(ctx, tx); err != nil {
		return nil, err
	}
	folded := false
	for _, c := range p.channels {
		p.holders[c.Handle] = append(p.holders[c.Handle], c.Key())
		folded = folded || c.Group != nil
	}
	if !folded {
		return nil, nil
	}
	var err error
	if p.oldNames, err = channelv1.StagedOldNames(tx); err != nil {
		return nil, err
	}
	p.renames, err = channel.PathRename(ctx, tx, p.channels)
	return p, err
}

// arcs rewrites the text of each Arc. Each channel in a folder that a text still reads
// by a bare name joins the lists of its Arc.
func (p *pathPass) arcs(ctx context.Context, tx gorp.Tx, w status.Writer) error {
	rw := channelv1.Rewriter{
		Renames: p.renames,
		Ambient: storedArcSymbols(),
	}
	var arcs []arc.Arc
	if err := gorp.BindValues(gorp.NewRetrieve[arc.Key, *arc.Arc](), &arcs).
		Exec(ctx, tx); err != nil {
		return err
	}
	var changed []arc.Arc
	for _, a := range arcs {
		rw.OldNames = p.oldNames[a.ResourceID()]
		updated, err := p.arc(ctx, rw, w, &a)
		if err != nil {
			return err
		}
		if updated {
			changed = append(changed, a)
		}
	}
	return gorp.WrapWriter[arc.Key, *arc.Arc](tx).Set(ctx, lo.ToSlicePtr(changed)...)
}

// arc rewrites the text of a with rw, adds to its lists each channel in a folder that
// the text still reads by a bare name, and reports whether it changed a.
func (p *pathPass) arc(
	ctx context.Context,
	rw channelv1.Rewriter,
	w status.Writer,
	a *arc.Arc,
) (bool, error) {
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
			rw.OldNames,
		); err != nil {
			return err
		}
		r, wr, err := rw.Held(ctx, src, res)
		if err != nil {
			return err
		}
		reads = append(reads, r...)
		writes = append(writes, wr...)
		read.Add(p.rewritten(res)...)
		return nil
	}
	renamed, err := arc.RewriteSource(ctx, rw, a.Type(), &b.Source, done)
	if err != nil {
		return false, err
	}
	if err := p.reportRepeats(ctx, w, "Arc", b.Name, read); err != nil {
		return false, err
	}
	slices.Sort(reads)
	slices.Sort(writes)
	reads, writes = slices.Compact(reads), slices.Compact(writes)
	if !renamed && slices.Equal(reads, b.Reads) && slices.Equal(writes, b.Writes) {
		return false, nil
	}
	b.Reads, b.Writes = reads, writes
	a.SetBase(b)
	return true, nil
}

// calculations rewrites the expression of each calculation. Its reads become the
// channels that the expression read before the upgrade, and each channel in a folder
// that it still names bare, which a compile then refuses (resolver.BareGuard). For a
// name in p.oldNames, that is the channel that now holds the name, not the renamed
// one.
func (p *pathPass) calculations(
	ctx context.Context,
	tx gorp.Tx,
	w status.Writer,
) error {
	rw := channelv1.Rewriter{
		Renames: p.renames,
		Ambient: stl.NewSymbols(),
	}
	var calcs []calculation.Calculation
	if err := gorp.BindValues(gorp.NewRetrieve[calculation.Key, *calculation.Calculation](), &calcs).
		Exec(ctx, tx); err != nil {
		return err
	}
	names := make(map[channel.Key]string, len(p.channels))
	for _, c := range p.channels {
		names[c.Key()] = c.Handle
	}
	var changed []calculation.Calculation
	for _, c := range calcs {
		rw.OldNames = p.oldNames[channel.ResourceID(c.Output)]
		src := channelv1.Source{Text: c.Expression, Form: channelv1.FormCalculation}
		res, err := rw.Rewrite(ctx, src)
		if err != nil {
			return err
		}
		const noun = "calculated channel"
		name := names[c.Output]
		if err := p.reportKept(ctx, w, noun, name, "", res, rw.OldNames); err != nil {
			return err
		}
		written := p.rewritten(res)
		if err := p.reportRepeats(ctx, w, noun, name, set.New(written...)); err != nil {
			return err
		}
		reads, err := rw.Reads(ctx, src, res)
		if err != nil {
			return err
		}
		if res.Text != c.Expression || !slices.Equal(reads, c.Reads) {
			c.Expression, c.Reads = res.Text, reads
			changed = append(changed, c)
		}
	}
	return gorp.WrapWriter[calculation.Key, *calculation.Calculation](tx).
		Set(ctx, lo.ToSlicePtr(changed)...)
}

// rewritten returns the channel of each channel reference of res that the upgrade did
// not keep bare.
func (p *pathPass) rewritten(res channelv1.Result) []channel.Key {
	var keys []channel.Key
	for _, r := range res.References {
		k, ok := p.renames.Bound(r.Name)
		if ok && !r.Kept && r.Binding == symbol.KindChannel {
			keys = append(keys, k)
		}
	}
	return keys
}

// reportKept writes a warning status for each reference of a channel in a folder that
// res kept on its name in the text of the noun named holder, or of its graph function
// named function. It leaves out each name in oldNames.
func (p *pathPass) reportKept(
	ctx context.Context,
	w status.Writer,
	noun, holder, function string,
	res channelv1.Result,
	oldNames set.Set[string],
) error {
	text := noun
	if function != "" {
		text = fmt.Sprintf("function %q of %s", function, noun)
	}
	for _, r := range res.References {
		if !r.Kept || oldNames.Contains(r.Name) {
			continue
		}
		key, _ := p.renames.Bound(r.Name)
		if _, folded := p.renames.Path(key); !folded {
			continue
		}
		s := keptStatus(text, noun, holder, r)
		if r.Captured {
			s = capturedStatus(text, noun, holder, r)
		}
		if err := w.Set(ctx, &s); err != nil {
			return err
		}
	}
	return nil
}

// keptStatus returns the warning that r, a channel in a folder that text of the noun
// named holder reads, kept its name.
func keptStatus(text, noun, holder string, r channelv1.Reference) status.Status[any] {
	why := "the text does not parse, or its names do not bind"
	fix := "Fix the text, then write the path in it."
	switch {
	case r.Beside:
		why = "the upgrade could not write the path at another place that reads " +
			"the name"
		fix = "Fix the other place, then write the path at both."
	case r.Bound:
		why = "the raw format string around the name cannot hold the path"
		fix = "Remove the r before the string, then write the path in it."
	}
	return status.Status[any]{
		Name:    holder,
		Variant: status.VariantWarning,
		Message: "Kept a channel name in text",
		Description: fmt.Sprintf(
			"The text of %s %q reads channel %q by a bare name at line %d, "+
				"column %d. A bare name now reads only a channel that is not in a "+
				"folder. The upgrade did not write the path of the channel in a "+
				"folder that the text read before, because %s. Until its text "+
				"reads that path, %s %q does not compile, or it runs without that "+
				"channel. %s Open the text in the editor to see the path.",
			text,
			holder,
			r.Name,
			r.Line,
			r.Column+1,
			why,
			noun,
			holder,
			fix,
		),
		Time: telem.Now(),
	}
}

// capturedStatus returns the warning status for r, a use of the name of a channel in a
// folder in text, which the noun named holder has, above the line where the text
// declares a symbol of that name.
func capturedStatus(
	text, noun, holder string,
	r channelv1.Reference,
) status.Status[any] {
	return status.Status[any]{
		Name:    holder,
		Variant: status.VariantWarning,
		Message: "Kept a channel name in text",
		Description: fmt.Sprintf(
			"The text of %s %q uses %q at line %d, column %d, where a symbol that the "+
				"text declares later also holds the name. An older Core did not use the "+
				"channel in a folder there, so the upgrade did not write its path. %s "+
				"%q does not compile, or it runs without that channel. To use the "+
				"symbol, declare it above that line. To use the channel, rename the "+
				"symbol, then write the path. Open the text in the editor to see the "+
				"path.",
			text,
			holder,
			r.Name,
			r.Line,
			r.Column+1,
			strings.ToUpper(noun[:1])+noun[1:],
			holder,
		),
		Time: telem.Now(),
	}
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
		if _, folded := p.renames.Path(k); !folded {
			continue
		}
		name := p.pathName(k)
		holders := p.holders[name]
		if len(holders) < 2 {
			continue
		}
		s := status.Status[any]{
			Name:    holder,
			Variant: status.VariantWarning,
			Message: "Chose one of several channels of a name",
			Description: fmt.Sprintf(
				"The text of %s %q reads %q, which %d channels hold. An older Core "+
					"read any one of them, in no fixed order. The upgrade chose the "+
					"one with the highest key, and the text now reads it by its path. "+
					"To read another, use its path.",
				noun,
				holder,
				name,
				len(holders),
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
	path, _ := p.renames.Path(key)
	return path[strings.LastIndex(path, ".")+1:]
}
