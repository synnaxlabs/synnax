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

	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// missingSteps is how many steps must find an input missing, with no output between
// them, before Group reports it. The first frames of a live open can lack an input that
// is still starting.
const missingSteps = 4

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
// that names the inputs with no value for each calculator that has given no output for
// missingSteps steps because of them. After either, it reports a success status on each
// clean step with output until report saves the success.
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
			c.failed, c.missing, c.waited = true, nil, 0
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
		if !changedLocal {
			c.reportMissing(ctx, report)
			continue
		}
		changed, c.waited = true, 0
		if (c.failed || len(c.missing) > 0) && report(
			ctx,
			c.Channel().Key(),
			c.expression(),
			Status{
				Name:    c.Channel().Name,
				Variant: status.VariantSuccess,
				Message: "Calculation running",
			},
		) {
			c.failed, c.missing = false, nil
		}
	}
	return output, changed
}

// Wait returns the time until a calculator of g has a step to do with no new input, and
// false when none has. The caller then calls Next with an empty frame.
func (g Group) Wait() (wait telem.TimeSpan, ok bool) {
	for _, c := range g {
		if at, waits := c.Wait(); waits && (!ok || at < wait) {
			wait, ok = at, true
		}
	}
	return wait, ok
}

// AppendWritten appends to out the series of fr from raw position from on, which the
// last Next of c wrote, with their time under the clock of the primary input. It leaves
// out a time series whose clock out holds with the same alignment bounds: calculations
// on one clock write the same time for one alignment.
func (c *Calculator) AppendWritten(out, fr framer.Frame, from int) framer.Frame {
	for i := from; i < len(fr.RawKeys()); i++ {
		if fr.ShouldExcludeRaw(i) {
			continue
		}
		key, s := fr.RawKeyAt(i), fr.RawSeriesAt(i)
		s.Clock = c.timeClock
		if uint32(key) == c.timeKey {
			key = channel.Key(c.timeClock)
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

// reportMissing counts a step with no output that found an input missing, and from
// missingSteps on saves a status that names the missing inputs, once for each set.
func (c *Calculator) reportMissing(ctx context.Context, report Report) {
	missing := c.join.missing
	if len(missing) == 0 {
		return
	}
	c.waited++
	if c.waited < missingSteps || slices.Equal(missing, c.missing) {
		return
	}
	sentences := make([]string, len(missing))
	for i, in := range missing {
		sentences[i] = fmt.Sprintf(
			"%s has no value yet, so %s has no output.",
			c.cfg.Module.JoinInputs[in].Name,
			c.Channel().Name,
		)
	}
	if report(ctx, c.Channel().Key(), c.expression(), Status{
		Name:        c.Channel().Name,
		Variant:     status.VariantWarning,
		Message:     "Input has no value",
		Description: strings.Join(sentences, " "),
	}) {
		c.missing = slices.Clone(missing)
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
