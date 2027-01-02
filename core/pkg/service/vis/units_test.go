// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package vis_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/vis"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/hookkv"
	"github.com/synnaxlabs/x/types"
)

// screen is a document whose texts each spec gives.
type screen struct{ Key uuid.UUID }

func (s *screen) GorpKey() uuid.UUID { return s.Key }

var _ = Describe("Units", Ordered, func() {
	const command, state channel.Key = 1, 2
	type (
		units   = map[channel.Key]string
		changes = map[channel.Key]channel.UnitChange
		config  = vis.UnitsConfig[uuid.UUID, *screen, patch.Set]
	)
	var (
		store      *hookkv.DB
		db         *gorp.DB
		channelSvc *channel.Service
		table      *gorp.Table[uuid.UUID, *screen]
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		// A screen has no generated codec, so the store encodes with msgpack.
		store = hookkv.New()
		db = DeferClose(gorp.Wrap(store, gorp.WithCodec(msgpack.Codec)))
		StartRun(db.Run)
		node.DB = db
		channelSvc = channeltestutil.OpenService(
			ctx,
			node,
			MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db})),
			channeltestutil.OpenGroups(ctx, db),
		)
		table = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[uuid.UUID, *screen]{
			DB: db,
		}))
	})
	// edited returns the sets that edit makes in a screen with texts. It stores the
	// channels of has, and edit gets the key of each by its key in has and in texts.
	edited := func(
		ctx SpecContext,
		texts []vis.UnitText,
		has map[channel.Key]channel.Channel,
		edit func(gorp.Tx, config, *screen, map[channel.Key]channel.Key) error,
	) (sets []patch.Set) {
		GinkgoHelper()
		keys := make(map[channel.Key]channel.Key, len(has))
		for key, ch := range has {
			ch.Name, ch.Virtual = channeltestutil.UniqueChannelName(), true
			ch.DataType = telem.Float64T
			channeltestutil.Create(ctx, db, channelSvc, &ch)
			keys[key] = ch.Key()
		}
		texts = lo.Map(texts, func(t vis.UnitText, _ int) vis.UnitText {
			t.Channels = lo.Map(t.Channels, func(key channel.Key, _ int) channel.Key {
				return keys[key]
			})
			return t
		})
		s := &screen{Key: uuid.New()}
		cfg := config{
			Channel: channelSvc,
			Table:   table,
			Actions: actions.NewState[uuid.UUID, patch.Set](db),
			Using: func(...channel.Key) gorp.Filter[uuid.UUID, *screen] {
				return gorp.MatchKeys[uuid.UUID, *screen](s.Key)
			},
			Texts: func(*screen) []vis.UnitText { return texts },
			Set: func(at patch.Set, text string) patch.Set {
				at.Value = text
				return at
			},
			Reduce: func(_ *screen, acts ...patch.Set) error {
				sets = acts
				return nil
			},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := table.NewCreate().Entry(s).Exec(ctx, tx); err != nil {
				return err
			}
			return edit(tx, cfg, s, keys)
		})).To(Succeed())
		return sets
	}
	in := func(unit string) channel.Channel {
		return channel.Channel{Units: map[channel.UnitKey]string{0: unit}}
	}
	// moved returns a channel that moved from psi to bar.
	moved := func() channel.Channel {
		return channel.Channel{
			Unit: 40_000, Units: map[channel.UnitKey]string{0: "psi", 40_000: "bar"},
		}
	}
	// stand returns a channel in each unit of has.
	stand := func(has units) map[channel.Key]channel.Channel {
		return lo.MapValues(has, func(unit string, _ channel.Key) channel.Channel {
			return in(unit)
		})
	}
	// changed returns the sets that keep texts through given. others holds the units of
	// the channels that do not change.
	changed := func(
		ctx SpecContext, texts []vis.UnitText, given changes, others units,
	) []patch.Set {
		GinkgoHelper()
		has := stand(others)
		for key, c := range given {
			has[key] = in(c.New)
		}
		return edited(ctx, texts, has, func(
			tx gorp.Tx, cfg config, _ *screen, keys map[channel.Key]channel.Key,
		) error {
			return cfg.Change(ctx, tx, lo.MapKeys(given,
				func(_ channel.UnitChange, key channel.Key) channel.Key {
					return keys[key]
				},
			), nil)
		})
	}
	exported := func(
		ctx SpecContext, texts []vis.UnitText, has map[channel.Key]channel.Channel,
	) []patch.Set {
		GinkgoHelper()
		return edited(ctx, texts, has, func(
			tx gorp.Tx, cfg config, s *screen, _ map[channel.Key]channel.Key,
		) error {
			return cfg.Export(ctx, tx, s)
		})
	}
	imported := func(
		ctx SpecContext,
		texts []vis.UnitText,
		converts bool,
		has map[channel.Key]channel.Channel,
	) []patch.Set {
		GinkgoHelper()
		return edited(ctx, texts, has, func(
			tx gorp.Tx, cfg config, s *screen, _ map[channel.Key]channel.Key,
		) error {
			return cfg.Import(ctx, tx, s, converts)
		})
	}
	at := patch.Set{
		Path:   []string{"config", "units"},
		Guards: []patch.Guard{{Path: []string{"config", "variant"}, Value: "readout"}},
	}
	text := func(typed string, channels ...channel.Key) []vis.UnitText {
		return []vis.UnitText{{At: at, Text: typed, Channels: channels}}
	}

	DescribeTable(
		"Change for the first unit of a channel",
		func(ctx SpecContext, typed, unit, expected string) {
			sets := changed(ctx, text(typed, state), changes{state: {New: unit}}, nil)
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
		"Change for a corrected label",
		func(ctx SpecContext, typed, before, after, expected string) {
			sets := changed(
				ctx,
				text(typed, state),
				changes{state: {Old: before, New: after}},
				nil,
			)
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
		"Change for a control",
		func(ctx SpecContext, typed string, given changes, others units, expected string) {
			sets := changed(ctx, text(typed, command, state), given, others)
			if expected == "" {
				Expect(sets).To(BeEmpty())
				return
			}
			Expect(sets).To(HaveLen(1))
			Expect(sets[0].Value).To(Equal(expected))
		},
		Entry("follows the command channel", "bar",
			changes{command: {New: "psi"}}, nil, "psi"),
		Entry("follows the state channel while the command has no unit", "bar",
			changes{state: {New: "psi"}}, nil, "psi"),
		Entry("follows the command channel when both get a unit", "bar",
			changes{command: {New: "psi"}, state: {New: "kPa"}}, nil, "psi"),
		Entry("follows the command channel after the state channel", "kPa",
			changes{command: {New: "psi"}}, units{state: "kPa"}, "psi"),
		Entry("follows a command of another quantity past a state that converts", "bar",
			changes{command: {New: "V"}}, units{state: "psi"}, "V"),
		Entry("follows a command of another quantity when both get a unit", "psi",
			changes{command: {New: "V"}, state: {New: "psi"}}, nil, "V"),
		Entry("keeps the unit that the command channel already converts", "bar",
			changes{state: {New: "kPa"}}, units{command: "psi"}, ""),
		Entry("keeps the unit of the command channel", "psi",
			changes{state: {New: "bar"}}, units{command: "psi"}, ""),
		Entry("keeps a loose name of the unit of the command channel", "psi",
			changes{state: {New: "bar"}}, units{command: "psig"}, ""),
		Entry("follows the state channel past a command that it refuses", "bar",
			changes{state: {New: "psi"}}, units{command: "V"}, "psi"),
		Entry("follows a corrected command", "psi",
			changes{command: {Old: "psi", New: "bar"}}, units{state: "psi"}, "bar"),
		Entry("follows a corrected state while the command has no unit", "psi",
			changes{state: {Old: "psi", New: "bar"}}, nil, "bar"),
		Entry("keeps the unit of the command when the state is corrected", "psi",
			changes{state: {Old: "psi", New: "bar"}}, units{command: "psi"}, ""),
		Entry("keeps a text for no channel", "bar",
			changes{3: {New: "psi"}}, nil, ""),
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
		Expect(changed(
			ctx, texts, changes{1: {New: "psi"}}, nil,
		)).To(HaveExactElements(
			patch.Set{Path: []string{"a"}, Value: "psi"},
			patch.Set{Path: []string{"d"}, Value: "psi"},
		))
	})

	DescribeTable(
		"Change for a move",
		func(ctx SpecContext, typed, old, expected string) {
			sets := changed(
				ctx, text(typed, state), changes{state: {Moved: true, Old: old}}, nil,
			)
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
		"Change for a move of a control",
		func(ctx SpecContext, moved channel.Key, typed, other, expected string) {
			has := units{command: other}
			if moved == command {
				has = units{state: other}
			}
			sets := changed(
				ctx,
				text(typed, command, state),
				changes{moved: {Moved: true, Old: "psi"}},
				has,
			)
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

	DescribeTable(
		"Export",
		func(ctx SpecContext, typed string, has units, expected string) {
			sets := exported(ctx, text(typed, command, state), stand(has))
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
		"Export for a channel that moved from psi to bar",
		func(ctx SpecContext, typed, expected string) {
			sets := exported(ctx, text(typed, state),
				map[channel.Key]channel.Channel{state: moved()})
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
		"Import for a channel that moved from psi to bar",
		func(ctx SpecContext, typed string, converts bool, expected string) {
			sets := imported(ctx, text(typed, state), converts,
				map[channel.Key]channel.Channel{state: moved()})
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
		"Import for channels that did not move",
		func(ctx SpecContext, typed string, converts bool, expected ...string) {
			texts := append(text(typed, command, state), text(typed, state)...)
			sets := imported(
				ctx, texts, converts, stand(units{command: "psi", state: "kPa"}),
			)
			Expect(lo.Map(sets, func(s patch.Set, _ int) any {
				return s.Value
			})).To(Equal(lo.ToAnySlice(expected)))
		},
		Entry("leaves no text", "", true),
		Entry("leaves a unit that converts", "bar", true),
		Entry("leaves no text of an older file", "", false),
		Entry("names each unit for an older file whose text would convert",
			"bar", false, "psi", "kPa"),
	)

	It("Should fail when the channels do not read", func(ctx SpecContext) {
		edited(ctx, text("bar", state), stand(units{state: "psi"}), func(
			tx gorp.Tx, cfg config, s *screen, keys map[channel.Key]channel.Key,
		) error {
			failed := errors.New("the read failed")
			defer store.FailOp(
				hookkv.OpGet, []byte("gorp."+types.Name[channel.Channel]()), failed,
			)()
			given := changes{keys[state]: {New: "psi"}}
			Expect(cfg.Change(ctx, tx, given, nil)).To(MatchError(failed))
			Expect(cfg.Export(ctx, tx, s)).To(MatchError(failed))
			Expect(cfg.Import(ctx, tx, s, true)).To(MatchError(failed))
			return nil
		})
	})
})
