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
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/vis"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/patch"
)

var _ = Describe("Units", func() {
	const command, state channel.Key = 1, 2
	type units = map[channel.Key]string
	// held returns the units of has, as a channel service does.
	held := func(has units) vis.UnitsFunc {
		return func(
			_ context.Context,
			_ gorp.Snapshot,
			keys ...channel.Key,
		) (map[channel.Key]string, error) {
			out := make(units)
			for _, key := range keys {
				if text, ok := has[key]; ok {
					out[key] = text
				}
			}
			return out, nil
		}
	}
	at := patch.Set{
		Path:   []string{"config", "units"},
		Guards: []patch.Guard{{Path: []string{"config", "variant"}, Value: "readout"}},
	}
	text := func(typed string, channels ...channel.Key) []vis.UnitText {
		return []vis.UnitText{{At: at, Text: typed, Channels: channels}}
	}

	DescribeTable(
		"AdoptUnits for one channel",
		func(ctx SpecContext, typed, unit, expected string) {
			sets, err := vis.AdoptUnits(
				ctx, nil, text(typed, state), units{state: unit}, nil,
			)
			Expect(err).ToNot(HaveOccurred())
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
		Entry("leaves free text", "turns", "psi", ""),
		Entry("leaves a unit of another quantity", "V", "psi", ""),
		Entry("leaves a gauge pressure on an absolute one", "psig", "psia", ""),
		Entry(
			"leaves a unit when the unit of the channel is free text",
			"bar",
			"turns",
			"",
		),
	)

	DescribeTable("AdoptUnits for a control",
		func(ctx SpecContext, typed string, first, others units, expected string) {
			sets, err := vis.AdoptUnits(
				ctx, nil, text(typed, command, state), first, held(others),
			)
			Expect(err).ToNot(HaveOccurred())
			if expected == "" {
				Expect(sets).To(BeEmpty())
				return
			}
			Expect(sets).To(HaveLen(1))
			Expect(sets[0].Value).To(Equal(expected))
		},
		Entry("follows the command channel", "bar",
			units{command: "psi"}, nil, "psi"),
		Entry("follows the state channel while the command has no unit", "bar",
			units{state: "psi"}, nil, "psi"),
		Entry("follows the command channel when both get a unit", "bar",
			units{command: "psi", state: "kPa"}, nil, "psi"),
		Entry("follows the command channel after the state channel", "kPa",
			units{command: "psi"}, units{state: "kPa"}, "psi"),
		Entry("keeps the unit that the command channel already converts", "bar",
			units{state: "kPa"}, units{command: "psi"}, ""),
		Entry("keeps the unit of the command channel", "psi",
			units{state: "bar"}, units{command: "psi"}, ""),
		Entry("follows the state channel past a command of another quantity", "bar",
			units{state: "psi"}, units{command: "V"}, "psi"),
		Entry("keeps a text for no channel", "bar", units{3: "psi"}, nil, ""),
	)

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
		sets, err := vis.AdoptUnits(ctx, nil, texts, units{1: "psi"}, nil)
		Expect(err).ToNot(HaveOccurred())
		Expect(sets).To(HaveExactElements(
			patch.Set{Path: []string{"a"}, Value: "psi"},
			patch.Set{Path: []string{"d"}, Value: "psi"},
		))
	})

	It("Should adopt every unit for a document whose units were only text", func(
		ctx SpecContext,
	) {
		texts := append(text("bar", command, state), text("bar", state)...)
		sets, err := vis.AdoptAllUnits(
			ctx, nil, texts, held(units{command: "psi", state: "kPa"}),
		)
		Expect(err).ToNot(HaveOccurred())
		Expect(sets).To(HaveLen(2))
		Expect(sets[0].Value).To(Equal("psi"))
		Expect(sets[1].Value).To(Equal("kPa"))
	})

	It("Should adopt nothing when no channel can have a unit", func(ctx SpecContext) {
		Expect(vis.AdoptAllUnits(ctx, nil, text("bar", state), nil)).To(BeEmpty())
	})

	It("Should fail when the units of the channels do not read", func(ctx SpecContext) {
		fail := func(
			context.Context, gorp.Snapshot, ...channel.Key,
		) (map[channel.Key]string, error) {
			return nil, errors.New("the store is closed")
		}
		texts := text("bar", command, state)
		Expect(vis.AdoptUnits(ctx, nil, texts, units{state: "psi"}, fail)).Error().
			To(MatchError("the store is closed"))
		Expect(vis.AdoptAllUnits(ctx, nil, texts, fail)).Error().
			To(MatchError("the store is closed"))
	})
})
