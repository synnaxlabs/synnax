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

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// newEarlyUseMigration returns the migration for stored text that uses the name of a
// channel above a declaration of that name, which no longer compiles
// (channelv1.EarlyUses). It puts the channel name of an alias in quotes, in each Arc,
// and writes a warning status for each other name that an Arc or a calculation uses so.
// It runs after newPathMigration, so a bare name reads only a channel in no folder. It
// leaves a name that newPathMigration kept, which has its own warning.
func newEarlyUseMigration(statuses *status.Service) gorp.Migration {
	return migrate.New(
		"v63_early_channel_uses",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			var channels []channel.Channel
			if err := gorp.BindValues(gorp.NewRetrieve[channel.Key, *channel.Channel](), &channels).
				Exec(ctx, tx); err != nil {
				return err
			}
			names, err := channel.PathNames(ctx, tx, channels)
			if err != nil {
				return err
			}
			w := statuses.NewWriter(tx)
			if err := earlyArcUses(ctx, tx, w, names); err != nil {
				return err
			}
			return earlyCalculationUses(ctx, tx, w, names, channels)
		},
	)
}

func earlyArcUses(
	ctx context.Context,
	tx gorp.Tx,
	w status.Writer,
	names *channelv1.Renames,
) error {
	ambient := storedArcSymbols()
	var arcs, changed []arc.Arc
	if err := gorp.BindValues(gorp.NewRetrieve[arc.Key, *arc.Arc](), &arcs).
		Exec(ctx, tx); err != nil {
		return err
	}
	for _, a := range arcs {
		b := a.Base()
		rw := channelv1.EarlyUses{
			Names:   names,
			Ambient: ambient,
			Kept:    slices.Concat(b.Reads, b.Writes),
		}
		rewritten, err := arc.RewriteSource(ctx, rw, a.Type(), &b.Source, func(
			src channelv1.Source,
			res channelv1.Result,
		) error {
			return reportEarlyUses(ctx, w, "Arc", b.Name, src.Function, res)
		})
		if err != nil {
			return err
		}
		if rewritten {
			a.SetBase(b)
			changed = append(changed, a)
		}
	}
	return gorp.WrapWriter[arc.Key, *arc.Arc](tx).Set(ctx, lo.ToSlicePtr(changed)...)
}

// earlyCalculationUses only reports: the expression of a calculation is the body of a
// function, so it holds no alias to rewrite.
func earlyCalculationUses(
	ctx context.Context,
	tx gorp.Tx,
	w status.Writer,
	names *channelv1.Renames,
	channels []channel.Channel,
) error {
	ambient := stl.NewSymbols()
	var calcs []calculation.Calculation
	if err := gorp.BindValues(gorp.NewRetrieve[calculation.Key, *calculation.Calculation](), &calcs).
		Exec(ctx, tx); err != nil {
		return err
	}
	outputs := lo.SliceToMap(channels, func(c channel.Channel) (channel.Key, string) {
		return c.Key(), c.Name
	})
	for _, c := range calcs {
		rw := channelv1.EarlyUses{Names: names, Ambient: ambient, Kept: c.Reads}
		res, err := rw.Rewrite(ctx, channelv1.Source{
			Text: c.Expression,
			Form: channelv1.FormCalculation,
		})
		if err != nil {
			return err
		}
		if err := reportEarlyUses(
			ctx,
			w,
			"calculated channel",
			outputs[c.Output],
			"",
			res,
		); err != nil {
			return err
		}
	}
	return nil
}

// reportEarlyUses writes a warning status for the first use of each name that res kept
// above its declaration, in the text of the noun named holder, or of its graph function
// named function.
func reportEarlyUses(
	ctx context.Context,
	w status.Writer,
	noun, holder, function string,
	res channelv1.Result,
) error {
	text := noun
	if function != "" {
		text = fmt.Sprintf("function %q of %s", function, noun)
	}
	reported := make(set.Set[string])
	for _, r := range res.References {
		if !r.Kept || reported.Contains(r.Name) {
			continue
		}
		reported.Add(r.Name)
		if err := w.Set(ctx, &status.Status[any]{
			Name:    holder,
			Variant: status.VariantWarning,
			Message: "Used a channel name above a variable of that name",
			Description: fmt.Sprintf(
				"The text of %s %q uses %q at line %d, column %d, and declares a "+
					"variable of that name below. An older Core compiled this text, "+
					"but did not use the channel there. The %s now does not compile. "+
					"To use the channel, write `%s` there. To use the variable, "+
					"declare it above that line.",
				text,
				holder,
				r.Name,
				r.Line,
				r.Column+1,
				noun,
				parser.QuotePath(r.Name),
			),
			Time: telem.Now(),
		}); err != nil {
			return err
		}
	}
	return nil
}
