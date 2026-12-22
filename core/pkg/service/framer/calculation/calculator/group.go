// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculator

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/synnaxlabs/arc/join"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

type Status = calculation.Status

// Report saves st for the calculation of the channel with the given key, which ran
// expression, and returns true when it saved st.
type Report = func(
	ctx context.Context,
	key channel.Key,
	expression string,
	st Status,
) bool

type Group []*Calculator

func (g Group) ReadFrom() channel.Keys {
	keys := make(set.Set[channel.Key])
	calcKeys := make(set.Set[channel.Key])
	for _, c := range g {
		keys.Add(c.ReadFrom()...)
		calcKeys.Add(c.Channel().Key())
	}
	return keys.Difference(calcKeys).Slice()
}

func (g Group) WriteTo() channel.Keys {
	keys := make(set.Set[channel.Key])
	for _, c := range g {
		keys.Add(c.WriteTo()...)
	}
	return keys.Slice()
}

// Next runs every calculator in the group on input, and returns the series that the
// calculators wrote: their outputs and the time of each output under its clock. It
// reports an error status for each calculator whose step fails, and a warning status
// for each calculator whose step finds a set of stale inputs other than the one it
// last reported. After a failed step or a stale input, it reports a success status on
// each clean step with output until report saves the success.
func (g Group) Next(
	ctx context.Context,
	input framer.Frame,
	report Report,
) (output framer.Frame, changed bool) {
	// Copy without the filter of input: a filtered frame that grows past its mask moves
	// its raw positions.
	shared := framer.Frame{}.Extend(input)
	for _, c := range g {
		from := len(shared.RawKeys())
		next, changedLocal, err := c.Next(ctx, shared, shared)
		if err != nil {
			c.failed, c.stale = true, nil
			report(ctx, c.Channel().Key(), c.expression(), Status{
				Name:        c.Channel().Name,
				Variant:     status.VariantError,
				Message:     "Failed to run calculation",
				Description: err.Error(),
			})
			continue
		}
		shared = next
		output = c.AppendWritten(output, shared, from)
		stale := c.join.stale
		if len(stale) > 0 && !sameInputs(stale, c.stale) && report(
			ctx,
			c.Channel().Key(),
			c.expression(),
			c.staleStatus(stale),
		) {
			c.stale = slices.Clone(stale)
		}
		if !changedLocal {
			continue
		}
		changed = true
		if len(stale) == 0 && (c.failed || len(c.stale) > 0) && report(
			ctx,
			c.Channel().Key(),
			c.expression(),
			Status{
				Name:    c.Channel().Name,
				Variant: status.VariantSuccess,
				Message: "Calculation running",
			},
		) {
			c.failed, c.stale = false, nil
		}
	}
	return output, changed
}

// AppendWritten appends to out the series of fr from raw position from on, which the
// last Next of c wrote, with their time under the clock of the calculated channel. It
// leaves out a time series whose clock out holds with the same alignment bounds:
// calculations on one clock write the same time for one alignment.
func (c *Calculator) AppendWritten(out, fr framer.Frame, from int) framer.Frame {
	for i := from; i < len(fr.RawKeys()); i++ {
		if fr.ShouldExcludeRaw(i) {
			continue
		}
		key, s := fr.RawKeyAt(i), fr.RawSeriesAt(i)
		s.Clock = uint32(c.cfg.Module.Clock)
		if uint32(key) == c.timeKey {
			key = c.cfg.Module.Clock
			if slices.ContainsFunc(out.Get(key).Series, func(held telem.Series) bool {
				return held.AlignmentBounds() == s.AlignmentBounds()
			}) {
				continue
			}
		}
		out = out.Append(key, s)
	}
	return out
}

func sameInputs(a, b []join.Stale) bool {
	return len(a) == len(b) && !slices.ContainsFunc(a, func(st join.Stale) bool {
		return !slices.ContainsFunc(b, func(other join.Stale) bool {
			return other.Input == st.Input
		})
	})
}

// staleStatus returns the status that reports the stale inputs of c.
func (c *Calculator) staleStatus(stale []join.Stale) Status {
	var description strings.Builder
	for i, st := range stale {
		if i > 0 {
			description.WriteString(" ")
		}
		name := c.cfg.Module.JoinInputs[st.Input].Name
		if st.Limit == 0 {
			fmt.Fprintf(
				&description,
				"%s has no sample before the output's stamps.",
				name,
			)
		} else {
			fmt.Fprintf(
				&description,
				"%s has no sample within its hold limit of %s.",
				name,
				st.Limit,
			)
		}
	}
	return Status{
		Name:        c.Channel().Name,
		Variant:     status.VariantWarning,
		Message:     "Input stale",
		Description: description.String(),
	}
}

// Close closes each calculator of g on ctx.
func (g Group) Close(ctx context.Context) error {
	var err error
	for _, calc := range g {
		err = errors.Join(err, calc.Close(ctx))
	}
	return err
}
