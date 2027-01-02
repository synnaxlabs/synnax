// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1

import (
	"context"
	"slices"
	"strconv"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	resource "github.com/synnaxlabs/synnax/pkg/service/resource/versions/v0"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
)

// CalculationTextMigration rewrites the expression of each calculated channel: a name
// struct as Structs does, a name with a '-' as Dashes does, a line that is only a value
// as LoneValues does, a cast as Casts does, and then the name of each renamed channel
// (TextRename). It runs after the name and clash passes, and before anything compiles a
// calculation.
var CalculationTextMigration = migrate.New(
	"v63_rename_calculation_channels",
	func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
		var channels []Channel
		if err := gorp.BindValues(gorp.NewRetrieve[Key, *Channel](), &channels).
			Exec(ctx, tx); err != nil {
			return err
		}
		channelTexts := textChannels(channels)
		stored, err := DashRename(tx, channelTexts)
		if err != nil {
			return err
		}
		var srcs []Source
		calculated := lo.Filter(channels, func(c Channel, _ int) bool {
			return c.Expression != ""
		})
		for _, c := range calculated {
			srcs = append(srcs, Source{Text: c.Expression, Form: FormCalculation})
		}
		ambient := stl.NewSymbols()
		structs := NewStructs(stored, ambient, srcs)
		if srcs, err = rewriteEach(ctx, structs, srcs); err != nil {
			return err
		}
		dashes, err := NewDashes(ctx, stored, ambient, srcs)
		if err != nil {
			return err
		}
		rewriters := []TextRewriter{
			structs,
			dashes,
			LoneValues{Renames: stored, Ambient: ambient},
			Casts{Renames: stored, Ambient: ambient},
		}
		renames, err := TextRename(tx, channelTexts)
		if err != nil {
			return err
		}
		if renames != nil {
			rewriters = append(rewriters, Rewriter{Renames: renames, Ambient: ambient})
		}
		var changed []Channel
		for _, c := range calculated {
			before := c.Expression
			for _, w := range rewriters {
				res, err := w.RewriteAll(
					ctx,
					[]Source{{Text: c.Expression, Form: FormCalculation}},
				)
				if err != nil {
					return err
				}
				if err := StageKept(ctx, tx, c.ResourceID(), "", res[0]); err != nil {
					return err
				}
				c.Expression = res[0].Text
			}
			if c.Expression != before {
				changed = append(changed, c)
			}
		}
		return gorp.WrapWriter[Key, *Channel](tx).Set(ctx, lo.ToSlicePtr(changed)...)
	},
)

// rewriteEach returns srcs with the text that w makes of each.
func rewriteEach(
	ctx context.Context,
	w TextRewriter,
	srcs []Source,
) ([]Source, error) {
	results, err := w.RewriteAll(ctx, srcs)
	if err != nil {
		return nil, err
	}
	out := slices.Clone(srcs)
	for i, res := range results {
		out[i].Text = res.Text
	}
	return out, nil
}

// TextRename returns how text that a v0.62 Core stored reads each channel name, or nil
// when no name reads a renamed channel or needs quotes. A name that needs quotes, such
// as pt-01, counts as renamed, so that a rewrite quotes it. channels holds each channel
// as it is now, by key. A name in text reads, of the channels that held it before the
// upgrade (each staged rename put back), the one with the highest key, since a v0.62
// Core read any one of them, in no fixed order.
func TextRename(r kv.Reader, channels map[Key]TextChannel) (*Renames, error) {
	from, err := stagedNames(r, channels)
	if err != nil {
		return nil, err
	}
	t := &Renames{
		bound:    make(map[string]binding, len(channels)),
		channels: channels,
		after:    make(map[string]Key, len(from)),
	}
	for key, ch := range channels {
		before, renamed := from[key]
		if !renamed {
			before = ch.Name
		} else if k, ok := t.after[ch.Name]; !ok || key > k {
			t.after[ch.Name] = key
		}
		if b, ok := t.bound[before]; !ok || key > b.key {
			t.bound[before] = binding{key: key, renamed: renamed || needsQuotes(before)}
		}
	}
	for _, b := range t.bound {
		if b.renamed {
			return t, nil
		}
	}
	return nil, nil
}

// stagedNames returns the name that each renamed channel of channels held before the
// upgrade, by key.
func stagedNames(r kv.Reader, channels map[Key]TextChannel) (map[Key]string, error) {
	renames, err := StagedRenames(r)
	if err != nil {
		return nil, err
	}
	from := make(map[Key]string, len(renames))
	for _, rn := range renames {
		if rn.ID.Type != resource.TypeChannel {
			continue
		}
		local, err := strconv.ParseUint(rn.ID.Key, 10, 32)
		if err != nil {
			return nil, err
		}
		key := Key(local)
		if _, ok := channels[key]; !ok {
			return nil, errors.Newf("staged rename of %s names no record", rn.ID)
		}
		from[key] = rn.From
	}
	return from, nil
}

// needsQuotes reports whether Arc reads the channel at path only in quotes.
func needsQuotes(path string) bool {
	return parser.ChannelText(path, free) != path
}

// free reports that no symbol takes a name.
func free(string) bool { return false }

// textChannels returns each of channels as the text passes read it, by key.
func textChannels(channels []Channel) map[Key]TextChannel {
	out := make(map[Key]TextChannel, len(channels))
	for _, c := range channels {
		out[c.Key()] = TextChannel{Name: c.Name, DataType: c.DataType}
	}
	return out
}
