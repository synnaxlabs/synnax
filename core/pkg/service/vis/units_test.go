// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package vis_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/vis"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/patch"
	. "github.com/synnaxlabs/x/testutil"
)

// held gives the units of channels, as a channel service does. err fails each call.
type held struct {
	units map[channel.Key]string
	moves map[channel.Key]channel.UnitMove
	err   error
}

func (h held) UnitTexts(
	_ context.Context,
	_ gorp.Snapshot,
	keys ...channel.Key,
) (map[channel.Key]string, error) {
	return lo.PickByKeys(h.units, keys), h.err
}

func (h held) UnitMoves(
	_ context.Context,
	_ gorp.Snapshot,
	keys ...channel.Key,
) (map[channel.Key]channel.UnitMove, error) {
	return lo.PickByKeys(h.moves, keys), h.err
}

var _ = Describe("Units", func() {
	const command, state channel.Key = 1, 2
	type (
		units  = map[channel.Key]string
		labels = map[channel.Key]channel.UnitLabel
		moves  = map[channel.Key]channel.UnitMove
	)
	at := patch.Set{
		Path:   []string{"config", "units"},
		Guards: []patch.Guard{{Path: []string{"config", "variant"}, Value: "readout"}},
	}
	text := func(typed string, channels ...channel.Key) []vis.UnitText {
		return []vis.UnitText{{At: at, Text: typed, Channels: channels}}
	}

	DescribeTable(
		"AdoptUnits for the first unit of a channel",
		func(ctx SpecContext, typed, unit, expected string) {
			sets := MustSucceed(vis.AdoptUnits(
				ctx, nil, text(typed, state), vis.FirstLabels(units{state: unit}), nil,
			))
			if expected == "" {
				Expect(sets).To(BeEmpty())
				return
			}
			Expect(sets).To(HaveExactElements(patch.Set{
				Path: at.Path, Guards: at.Guards, Value: expected,
			}))
		},
		Entry("sets a unit of another size", "bar", "psi", "psi"),
		Entry("sets a unit typed in another way", "BAR", "psi", "psi"),
		Entry("sets a unit with another zero", "°F", "K", "K"),
		Entry("sets a unit of another quantity", "psi", "V", "V"),
		Entry("sets a gauge pressure on an absolute one", "psig", "psia", "psia"),
		Entry("sets a unit on a channel in free text", "bar", "turns", "turns"),
		Entry(
			"sets a unit that people also write for the other",
			"torr",
			"mmHg",
			"mmHg",
		),
		Entry("leaves the unit of the channel", "psi", "psi", ""),
		Entry("leaves another name of the unit of the channel", "lbf/in2", "psi", ""),
		Entry("leaves a unit of the same size", "hPa", "mbar", ""),
		Entry("leaves an empty text", "", "psi", ""),
		Entry("leaves a loose name of the unit of the channel", "psi", "psig", ""),
		Entry("leaves free text", "turns", "psi", ""),
		Entry("leaves free text on a channel in other free text", "turns", "rev", ""),
	)

	DescribeTable(
		"AdoptUnits for a corrected label",
		func(ctx SpecContext, typed, before, after, expected string) {
			sets := MustSucceed(vis.AdoptUnits(
				ctx,
				nil,
				text(typed, state),
				labels{state: {Old: before, New: after}},
				nil,
			))
			if expected == "" {
				Expect(sets).To(BeEmpty())
				return
			}
			Expect(sets).To(HaveLen(1))
			Expect(sets[0].Value).To(Equal(expected))
		},
		Entry("sets the old unit", "psi", "psi", "bar", "bar"),
		Entry("sets the old unit typed in another way", "PSI", "psi", "bar", "bar"),
		Entry("sets the old unit for one of another quantity", "V", "V", "psi", "psi"),
		Entry("sets the old unit for a looser one", "psig", "psig", "psi", "psi"),
		Entry("sets the old unit for free text", "psi", "psi", "turns", "turns"),
		Entry("sets the free text that was the unit", "turns", "turns", "psi", "psi"),
		Entry("sets a loose name that no longer fits", "psi", "psig", "bar", "bar"),
		Entry("sets a unit of the same size that would convert",
			"hPa", "mbar", "bar", "bar"),
		Entry("leaves a loose name that still fits", "psi", "psig", "psia", ""),
		Entry("leaves a unit that converted the number", "kPa", "psi", "bar", ""),
		Entry("leaves the new unit", "bar", "psi", "bar", ""),
		Entry("leaves a unit of another quantity than both", "V", "psi", "bar", ""),
		Entry("leaves free text", "turns", "psi", "bar", ""),
		Entry("leaves an empty text", "", "psi", "bar", ""),
		Entry(
			"leaves the old unit when nobody knows the new one",
			"psi",
			"psi",
			"",
			"",
		),
	)

	DescribeTable(
		"AdoptUnits for a control",
		func(ctx SpecContext, typed string, given labels, others units, expected string) {
			sets := MustSucceed(vis.AdoptUnits(
				ctx, nil, text(typed, command, state), given, held{units: others},
			))
			if expected == "" {
				Expect(sets).To(BeEmpty())
				return
			}
			Expect(sets).To(HaveLen(1))
			Expect(sets[0].Value).To(Equal(expected))
		},
		Entry("follows the command channel", "bar",
			labels{command: {New: "psi"}}, nil, "psi"),
		Entry("follows the state channel while the command has no unit", "bar",
			labels{state: {New: "psi"}}, nil, "psi"),
		Entry("follows the command channel when both get a unit", "bar",
			labels{command: {New: "psi"}, state: {New: "kPa"}}, nil, "psi"),
		Entry("follows the command channel after the state channel", "kPa",
			labels{command: {New: "psi"}}, units{state: "kPa"}, "psi"),
		Entry("follows a command of another quantity past a state that converts", "bar",
			labels{command: {New: "V"}}, units{state: "psi"}, "V"),
		Entry("follows a command of another quantity when both get a unit", "psi",
			labels{command: {New: "V"}, state: {New: "psi"}}, nil, "V"),
		Entry("keeps the unit that the command channel already converts", "bar",
			labels{state: {New: "kPa"}}, units{command: "psi"}, ""),
		Entry("keeps the unit of the command channel", "psi",
			labels{state: {New: "bar"}}, units{command: "psi"}, ""),
		Entry("keeps a loose name of the unit of the command channel", "psi",
			labels{state: {New: "bar"}}, units{command: "psig"}, ""),
		Entry("follows the state channel past a command that it refuses", "bar",
			labels{state: {New: "psi"}}, units{command: "V"}, "psi"),
		Entry("follows a corrected command", "psi",
			labels{command: {Old: "psi", New: "bar"}}, units{state: "psi"}, "bar"),
		Entry("follows a corrected state while the command has no unit", "psi",
			labels{state: {Old: "psi", New: "bar"}}, nil, "bar"),
		Entry("keeps the unit of the command when the state is corrected", "psi",
			labels{state: {Old: "psi", New: "bar"}}, units{command: "psi"}, ""),
		Entry("keeps a text for no channel", "bar",
			labels{3: {New: "psi"}}, nil, ""),
	)

	DescribeTable("Follows",
		func(text string, label channel.UnitLabel, expected bool) {
			Expect(vis.Follows(text, label)).To(Equal(expected))
		},
		Entry("a first unit that would convert the number",
			"bar", channel.UnitLabel{New: "psi"}, true),
		Entry("no first unit that keeps the number",
			"psi", channel.UnitLabel{New: "psi"}, false),
		Entry("the correction of the unit that it names",
			"psi", channel.UnitLabel{Old: "psi", New: "bar"}, true),
		Entry("no correction of a unit that it converted",
			"kPa", channel.UnitLabel{Old: "psi", New: "bar"}, false),
		Entry("the unit that it names when nobody knows it anymore",
			"psi", channel.UnitLabel{Old: "psi"}, true),
	)

	It("Should give each channel its first unit in FirstLabels", func() {
		Expect(vis.FirstLabels(units{command: "psi", state: "bar"})).
			To(Equal(labels{command: {New: "psi"}, state: {New: "bar"}}))
	})

	It("Should return only the sets of the texts that change", func(ctx SpecContext) {
		texts := []vis.UnitText{
			{
				At:       patch.Set{Path: []string{"a"}},
				Text:     "bar",
				Channels: channel.Keys{1},
			},
			{
				At:       patch.Set{Path: []string{"b"}},
				Text:     "psi",
				Channels: channel.Keys{1},
			},
			{
				At:       patch.Set{Path: []string{"c"}},
				Text:     "kPa",
				Channels: channel.Keys{2},
			},
			{
				At:       patch.Set{Path: []string{"d"}},
				Text:     "kPa",
				Channels: channel.Keys{1},
			},
		}
		Expect(vis.AdoptUnits(
			ctx, nil, texts, vis.FirstLabels(units{1: "psi"}), nil,
		)).To(HaveExactElements(
			patch.Set{Path: []string{"a"}, Value: "psi"},
			patch.Set{Path: []string{"d"}, Value: "psi"},
		))
	})

	DescribeTable(
		"KeepUnits",
		func(ctx SpecContext, typed, old, expected string) {
			sets := MustSucceed(vis.KeepUnits(
				ctx, nil, text(typed, state), moves{state: {Old: old}}, nil,
			))
			if expected == "" {
				Expect(sets).To(BeEmpty())
				return
			}
			Expect(sets).To(HaveExactElements(patch.Set{
				Path: at.Path, Guards: at.Guards, Value: expected,
			}))
		},
		Entry("sets the old unit in place of no text", "", "psi", "psi"),
		Entry("sets the old unit in place of free text", "turns", "psi", "psi"),
		Entry("sets the old unit in place of a looser one", "psig", "psi", "psi"),
		Entry("sets an old unit in free text", "", "turns", "turns"),
		Entry("leaves the old unit", "psi", "psi", ""),
		Entry("leaves another name of the old unit", "lbf/in2", "psi", ""),
		Entry("leaves an old unit in free text", "turns", "turns", ""),
		Entry("leaves a unit that converts the number", "kPa", "psi", ""),
		Entry("leaves a unit of the same size", "hPa", "mbar", ""),
		Entry("leaves a unit of another quantity", "V", "psi", ""),
	)

	DescribeTable(
		"KeepUnits for a control",
		func(ctx SpecContext, moved channel.Key, typed, other, expected string) {
			has := units{command: other}
			if moved == command {
				has = units{state: other}
			}
			sets := MustSucceed(vis.KeepUnits(
				ctx,
				nil,
				text(typed, command, state),
				moves{moved: {Old: "psi"}},
				held{units: has},
			))
			if expected == "" {
				Expect(sets).To(BeEmpty())
				return
			}
			Expect(sets).To(HaveLen(1))
			Expect(sets[0].Value).To(Equal(expected))
		},
		Entry("sets the unit of the command", command, "", "bar", "psi"),
		Entry("leaves a text that the command gives a unit", state, "", "bar", ""),
		Entry(
			"sets the unit of the state of a command with none",
			state,
			"",
			"",
			"psi",
		),
		Entry("sets the unit of a state whose command does not fit",
			state, "psig", "V", "psi"),
	)

	It("Should fail to keep units when those of the other channels do not read", func(
		ctx SpecContext,
	) {
		Expect(vis.KeepUnits(
			ctx,
			nil,
			text("", command, state),
			moves{state: {Old: "psi"}},
			held{err: errors.New("the store is closed")},
		)).Error().To(MatchError("the store is closed"))
	})

	DescribeTable(
		"ExportUnits",
		func(ctx SpecContext, typed string, has units, expected string) {
			sets := MustSucceed(vis.ExportUnits(
				ctx, nil, text(typed, command, state), held{units: has},
			))
			if expected == "" {
				Expect(sets).To(BeEmpty())
				return
			}
			Expect(sets).To(HaveExactElements(patch.Set{
				Path: at.Path, Guards: at.Guards, Value: expected,
			}))
		},
		Entry("names the unit of the command first",
			"", units{command: "psi", state: "bar"}, "psi"),
		Entry("names the unit of the state when the command has none",
			"", units{state: "bar"}, "bar"),
		Entry("names no unit when no channel has one", "", units{}, ""),
		Entry("leaves a unit of its own", "bar", units{command: "psi"}, ""),
		Entry("leaves free text", "turns", units{command: "psi"}, ""),
	)

	DescribeTable(
		"ExportUnits for a channel that moved from psi to bar",
		func(ctx SpecContext, typed, expected string) {
			sets := MustSucceed(vis.ExportUnits(ctx, nil, text(typed, state), held{
				units: units{state: "bar"},
				moves: moves{state: {Old: "psi", New: "bar"}},
			}))
			if expected == "" {
				Expect(sets).To(BeEmpty())
				return
			}
			Expect(sets).To(HaveExactElements(patch.Set{
				Path: at.Path, Guards: at.Guards, Value: expected,
			}))
		},
		Entry("names the unit of now in place of no text", "", "bar"),
		Entry("names it in place of free text", "turns", "bar"),
		Entry("leaves the unit of now", "bar", ""),
		Entry("leaves a unit that converts", "kPa", ""),
		Entry("leaves a unit of another quantity", "V", ""),
	)

	DescribeTable(
		"ImportUnits for a channel that moved from psi to bar",
		func(ctx SpecContext, typed string, converts bool, expected string) {
			sets := MustSucceed(vis.ImportUnits(
				ctx, nil, text(typed, state), converts, held{
					units: units{state: "bar"},
					moves: moves{state: {Old: "psi", New: "bar"}},
				},
			))
			if expected == "" {
				Expect(sets).To(BeEmpty())
				return
			}
			Expect(sets).To(HaveExactElements(patch.Set{
				Path: at.Path, Guards: at.Guards, Value: expected,
			}))
		},
		Entry("names the first unit in place of no text", "", true, "psi"),
		Entry("names it in place of free text", "turns", true, "psi"),
		Entry("leaves the first unit", "psi", true, ""),
		Entry("leaves the unit of now", "bar", true, ""),
		Entry("leaves a unit that converts", "kPa", true, ""),
		Entry("names it for an older file with no text", "", false, "psi"),
		Entry("names it for an older file with the unit of now", "bar", false, "psi"),
		Entry("leaves it in an older file", "psi", false, ""),
	)

	DescribeTable(
		"ImportUnits for channels that did not move",
		func(ctx SpecContext, typed string, converts bool, expected ...string) {
			texts := append(text(typed, command, state), text(typed, state)...)
			sets := MustSucceed(vis.ImportUnits(ctx, nil, texts, converts, held{
				units: units{command: "psi", state: "kPa"},
			}))
			Expect(lo.Map(sets, func(s patch.Set, _ int) string {
				return s.Value.(string)
			})).To(Equal(append([]string{}, expected...)))
		},
		Entry("leaves no text", "", true),
		Entry("leaves a unit that converts", "bar", true),
		Entry("leaves no text of an older file", "", false),
		Entry("names each unit for an older file whose text would convert",
			"bar", false, "psi", "kPa"),
	)

	It("Should set nothing when no channel can have a unit", func(ctx SpecContext) {
		Expect(vis.ExportUnits(ctx, nil, text("", state), nil)).To(BeEmpty())
		Expect(vis.ImportUnits(ctx, nil, text("bar", state), false, nil)).
			To(BeEmpty())
	})

	It("Should fail when the units of the channels do not read", func(ctx SpecContext) {
		fail := held{err: errors.New("the store is closed")}
		texts := text("bar", command, state)
		Expect(vis.AdoptUnits(
			ctx, nil, texts, vis.FirstLabels(units{state: "psi"}), fail,
		)).Error().
			To(MatchError("the store is closed"))
		Expect(vis.ExportUnits(ctx, nil, texts, fail)).Error().
			To(MatchError("the store is closed"))
		Expect(vis.ImportUnits(ctx, nil, texts, true, fail)).Error().
			To(MatchError("the store is closed"))
	})
})
