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

	"github.com/samber/lo"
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
// clean step with output until report saves the success. From the first samples that a
// calculator does not use because their times did not arrive, each status of it names
// their channel, and a warning takes the place of a success.
func (g Group) Next(
	ctx context.Context,
	input framer.Frame,
	report Report,
) (framer.Frame, bool) {
	// Copy without the filter of input: a filtered frame that grows past its mask moves
	// its raw positions.
	var (
		shared  = framer.Frame{}.Extend(input)
		output  Output
		changed bool
	)
	for _, c := range g {
		from := len(shared.RawKeys())
		next, changedLocal, err := c.Next(ctx, shared, shared)
		c.skips = append(c.skips, c.state.channel.TakeSkips()...)
		if err != nil {
			c.failed, c.missing, c.waited = true, nil, 0
			c.save(ctx, report, Status{
				Name:        c.Channel().Name,
				Variant:     status.VariantError,
				Message:     "Failed to run calculation",
				Description: err.Error(),
			})
			continue
		}
		shared = next
		output.Append(c, shared, from)
		if !changedLocal {
			c.reportMissing(ctx, report)
			c.reportSkips(ctx, report)
			continue
		}
		changed, c.waited = true, 0
		if (c.failed || len(c.missing) > 0) && c.save(ctx, report, c.running()) {
			c.failed, c.missing = false, nil
		}
		c.reportSkips(ctx, report)
	}
	return output.Frame(), changed
}

// Wait returns the time until a calculator of g has a step to do with no new input, and
// false when none has. The caller then calls Next with an empty frame.
func (g Group) Wait() (wait telem.TimeSpan, ok bool) {
	for _, c := range g {
		if at, waits := c.wait(); waits && (!ok || at < wait) {
			wait, ok = at, true
		}
	}
	return wait, ok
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
	if c.save(ctx, report, Status{
		Name:    c.Channel().Name,
		Variant: status.VariantWarning,
		Message: "Input has no value",
		// The samples and the stamps of one channel are two inputs.
		Description: strings.Join(lo.Uniq(sentences), " "),
	}) {
		c.missing = slices.Clone(missing)
	}
}

// running returns the status of c after a clean step with output.
func (c *Calculator) running() Status {
	return Status{
		Name:    c.Channel().Name,
		Variant: status.VariantSuccess,
		Message: "Calculation running",
	}
}

// reportSkips saves the status of c again when it does not name every skip yet.
func (c *Calculator) reportSkips(ctx context.Context, report Report) {
	if c.savedSkips == len(c.skips) {
		return
	}
	st := c.status
	if st.Variant == "" {
		st = c.running()
	}
	c.save(ctx, report, st)
}

// save reports st with the skips of c, and returns true when report saved it.
func (c *Calculator) save(ctx context.Context, report Report, st Status) bool {
	c.status = st
	if len(c.skips) > 0 {
		sentences := make([]string, len(c.skips), len(c.skips)+1)
		for i, skip := range c.skips {
			sentences[i] = fmt.Sprintf(
				"%[1]s may have left out some samples of %[2]s (%[3]d), because their "+
					"times did not arrive. The stored data is complete. Check the "+
					"writer that gives the times of %[2]s.",
				c.Channel().Name,
				skip.Name,
				skip.Key,
			)
		}
		if st.Variant == status.VariantSuccess {
			st.Variant = status.VariantWarning
			st.Message = "Skipped samples of a channel"
		} else {
			sentences = slices.Insert(sentences, 0, st.Description)
		}
		st.Description = strings.Join(sentences, " ")
	}
	if !report(ctx, c.Channel().Key(), c.expression(), st) {
		return false
	}
	c.savedSkips = len(c.skips)
	return true
}

// Close closes each calculator of g on ctx.
func (g Group) Close(ctx context.Context) error {
	var err error
	for _, calc := range g {
		err = errors.Join(err, calc.Close(ctx))
	}
	return err
}
