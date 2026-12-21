// Copyright 2026 Synnax Labs, Inc.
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

// NewCalculationTextMigration returns the migration that writes the new name of each
// renamed channel into the expression of each calculated channel (TextRename), read
// with cfg as a v0.62 Core read it. It runs after the name and clash passes, and
// before anything compiles a calculation.
func NewCalculationTextMigration(cfg parser.Config) gorp.Migration {
	return migrate.New(
		"v63_rename_calculation_channels",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			var channels []Channel
			if err := gorp.BindValues(gorp.NewRetrieve[Key, *Channel](), &channels).
				Exec(ctx, tx); err != nil {
				return err
			}
			renames, err := TextRename(tx, textChannels(channels))
			if err != nil || renames == nil {
				return err
			}
			w := Rewriter{Renames: renames, Config: cfg, Ambient: stl.NewSymbols()}
			var changed []Channel
			for _, c := range channels {
				if c.Expression == "" {
					continue
				}
				res, err := w.Rewrite(
					ctx,
					Source{Text: c.Expression, Form: FormCalculation},
				)
				if err != nil {
					return err
				}
				if err = StageKept(ctx, tx, c.ResourceID(), "", res); err != nil {
					return err
				}
				if res.Text != c.Expression {
					c.Expression = res.Text
					changed = append(changed, c)
				}
			}
			return gorp.WrapWriter[Key, *Channel](
				tx,
			).Set(ctx, lo.ToSlicePtr(changed)...)
		},
	)
}

// TextRename returns how text that a v0.62 Core stored reads each channel name, or nil
// when the upgrade staged no rename and Arc reads each name with no quotes. A name that
// needs quotes, such as pt-01, counts as renamed, so that a rewrite quotes it. channels
// holds each channel as it is now, by key.
// A name in text reads, of the channels that held it before the upgrade (each staged
// rename put back), the one with the highest key, since a v0.62 Core read any one of
// them, in no fixed order.
func TextRename(r kv.Reader, channels map[Key]TextChannel) (*Renames, error) {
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
