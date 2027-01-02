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
	stlchannels "github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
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

// Member is a calculator of a Group, with what the group reported of it.
type Member struct {
	*Calculator
	// Failed makes each clean step with output report a success, until one is saved.
	// The group sets it when a step fails or an input has no value. Set it at the start
	// when the stored status is an error or a warning.
	Failed bool
	// missing holds the inputs of the last "Input has no value" status that was saved,
	// until a step fails or clears Failed.
	missing []int
	// waited counts the steps since the last output that found an input missing.
	waited int
	// status is the last status that was reported, without the skipped samples and the
	// overflow.
	status Status
	// skips holds each channel with samples that the calculator did not use, once.
	skips []stlchannels.Skip
	// savedSkips counts the skips that the last saved status names.
	savedSkips int
	// overflowed is true after a unit conversion of the calculator stopped at the
	// bounds of its type, and savedOverflow when the last saved status tells it.
	overflowed, savedOverflow bool
}

// Group holds the calculators that run on the same frames, each after the ones it
// reads.
type Group []*Member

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
// their channel, and a warning takes the place of a success. The same applies from the
// first unit conversion that stops at the bounds of its type.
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
	for _, m := range g {
		from := len(shared.RawKeys())
		next, changedLocal, err := m.Next(ctx, shared, shared)
		m.skips = append(m.skips, m.state.channel.TakeSkips()...)
		m.overflowed = m.state.series.TakeUnitOverflow() || m.overflowed
		if err != nil {
			m.Failed, m.missing, m.waited = true, nil, 0
			m.save(ctx, report, Status{
				Name:        m.Channel().Name,
				Variant:     status.VariantError,
				Message:     "Failed to run calculation",
				Description: errors.MessageWithout(err, validate.ErrValidation),
			})
			continue
		}
		shared = next
		output.Append(m.Calculator, shared, from)
		if !changedLocal {
			m.reportMissing(ctx, report)
			m.reportNotes(ctx, report)
			continue
		}
		changed, m.waited = true, 0
		if m.Failed && m.save(ctx, report, m.running()) {
			m.Failed, m.missing = false, nil
		}
		m.reportNotes(ctx, report)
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
func (m *Member) reportMissing(ctx context.Context, report Report) {
	missing := m.join.missing
	if len(missing) == 0 {
		return
	}
	m.waited++
	if m.waited < missingSteps || slices.Equal(missing, m.missing) {
		return
	}
	sentences := make([]string, len(missing))
	for i, in := range missing {
		sentences[i] = fmt.Sprintf(
			"%s has no value yet, so %s has no output.",
			m.cfg.Module.JoinInputs[in].Name,
			m.Channel().Name,
		)
	}
	if m.save(ctx, report, Status{
		Name:    m.Channel().Name,
		Variant: status.VariantWarning,
		Message: "Input has no value",
		// The samples and the stamps of one channel are two inputs.
		Description: strings.Join(lo.Uniq(sentences), " "),
	}) {
		m.Failed, m.missing = true, slices.Clone(missing)
	}
}

// running returns the status of m after a clean step with output.
func (m *Member) running() Status {
	return Status{
		Name:    m.Channel().Name,
		Variant: status.VariantSuccess,
		Message: "Calculation running",
	}
}

// reportNotes saves the status of m again when it does not tell every skip and the
// overflow yet.
func (m *Member) reportNotes(ctx context.Context, report Report) {
	if m.savedSkips == len(m.skips) && m.savedOverflow == m.overflowed {
		return
	}
	st := m.status
	if st.Variant == "" {
		st = m.running()
	}
	m.save(ctx, report, st)
}

// withNotes returns st with the skips and the overflow of m. A success that has one of
// them is a warning.
func (m *Member) withNotes(st Status) Status {
	if len(m.skips) == 0 && !m.overflowed {
		return st
	}
	sentences := make([]string, len(m.skips), len(m.skips)+2)
	for i, skip := range m.skips {
		sentences[i] = fmt.Sprintf(
			"%[1]s may have left out some samples of %[2]s (%[3]d), because their "+
				"times did not arrive. The stored data is complete. Check the "+
				"writer that gives the times of %[2]s.",
			m.Channel().Name,
			skip.Name,
			skip.Key,
		)
	}
	if m.overflowed {
		sentences = append(sentences, fmt.Sprintf(
			"A unit conversion in %s gave a value past the limit of its type, so it "+
				"used the limit. Use a wider type, such as i64, or a larger unit.",
			m.Channel().Name,
		))
	}
	if st.Variant == status.VariantSuccess {
		st.Variant = status.VariantWarning
		st.Message = "A value does not fit in its unit"
		if len(m.skips) > 0 {
			st.Message = "Skipped samples of a channel"
		}
	} else {
		sentences = slices.Insert(sentences, 0, st.Description)
	}
	st.Description = strings.Join(sentences, " ")
	return st
}

// save reports st with the skips and the overflow of m, and returns true when report
// saved it.
func (m *Member) save(ctx context.Context, report Report, st Status) bool {
	m.status = st
	st = m.withNotes(st)
	if !report(ctx, m.Channel().Key(), m.Module().Calculation.Expression, st) {
		return false
	}
	m.savedSkips, m.savedOverflow = len(m.skips), m.overflowed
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
