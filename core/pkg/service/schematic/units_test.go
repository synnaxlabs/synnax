// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package schematic_test

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"os"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Units", func() {
	type labels = map[channel.Key]channel.UnitLabel

	createChannel := func(ctx context.Context, unit string) channel.Key {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			DataType: telem.Float64T,
			Virtual:  true,
		}
		if unit != "" {
			ch.Units = map[channel.UnitKey]string{channel.UnlabeledUnit: unit}
		}
		channeltestutil.Create(ctx, db, channelSvc, &ch)
		return ch.Key()
	}
	decode := func(doc string) schematic.Schematic {
		GinkgoHelper()
		var s schematic.Schematic
		Expect(json.Unmarshal([]byte(doc), &s)).To(Succeed())
		s.Project, s.Name = &proj.Key, uuid.New().String()
		return s
	}
	// showing returns a schematic with one of each item that shows a unit. Each shows a
	// number of key in unit.
	showing := func(key channel.Key, unit string) schematic.Schematic {
		GinkgoHelper()
		number := fmt.Sprintf(`"channel":%d,"units":%q`, key, unit)
		source := fmt.Sprintf(
			`"units":%q,"source":{"type":"channel","key":%d}`,
			unit,
			key,
		)
		return decode(fmt.Sprintf(
			`{"nodes":[
				{"key":"readout","config":{"variant":"readout",%[1]s}},
				{"key":"gauge","config":{"variant":"gauge",%[1]s}},
				{"key":"scale","config":{"variant":"scale",%[1]s}},
				{"key":"tank","config":{"variant":"tank",%[1]s}},
				{"key":"setpoint","config":{
					"variant":"setpoint","units":%[2]q,"state_channel":%[3]d
				}},
				{"key":"pump","config":{
					"variant":"symbol",
					"spec":{"type":"builtin","name":"pump"},
					"states":[{"key":"rate",%[4]s}]
				}}
			],"edges":[{
				"key":"pipe",
				"source":{"node":"tank","param":"right"},
				"target":{"node":"pump","param":"left"},
				"config":{"variant":"pipe","states":[{"key":"flow",%[4]s}]}
			}]}`,
			number, unit, key, source,
		))
	}
	create := func(ctx context.Context, s schematic.Schematic) schematic.Schematic {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &s)
		})).To(Succeed())
		return s
	}
	stored := func(ctx context.Context, key schematic.Key) schematic.Schematic {
		GinkgoHelper()
		var s schematic.Schematic
		Expect(svc.NewRetrieve().
			Where(schematic.MatchKeys(key)).
			Entry(&s).
			Exec(ctx, db)).To(Succeed())
		return s
	}
	adopt := func(ctx context.Context, given labels) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.AdoptUnits(ctx, tx, given, nil)
		})
	}
	// keep moves the channel with key from psi to bar.
	keep := func(ctx context.Context, key channel.Key) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.KeepUnits(ctx, tx, key, channel.UnitMove{
				Old: "psi", New: "bar",
			}, nil)
		})).To(Succeed())
	}

	DescribeTable("Should give each item that shows the channel its first unit", func(
		ctx SpecContext,
		unit string,
	) {
		key := createChannel(ctx, "")
		s := create(ctx, showing(key, unit))
		Expect(adopt(ctx, labels{key: {New: "psi"}})).To(Succeed())
		res, expected := stored(ctx, s.Key), showing(key, "psi")
		Expect(res.Nodes).To(Equal(expected.Nodes))
		Expect(res.Edges).To(Equal(expected.Edges))
	},
		Entry("in place of one that converts", "bar"),
		Entry("in place of one of another quantity", "V"),
	)

	DescribeTable("Should keep the numbers of each item when its channel moves to "+
		"another unit",
		func(ctx SpecContext, unit, expected string) {
			key := createChannel(ctx, "bar")
			s := create(ctx, showing(key, unit))
			keep(ctx, key)
			res, after := stored(ctx, s.Key), showing(key, expected)
			Expect(res.Nodes).To(Equal(after.Nodes))
			Expect(res.Edges).To(Equal(after.Edges))
		},
		Entry("with the old unit in place of no text", "", "psi"),
		Entry("with the unit that already converted them", "kPa", "kPa"),
	)

	DescribeTable(
		"Should keep the number of an item that names the channel in one place",
		func(ctx SpecContext, item string) {
			key := createChannel(ctx, "bar")
			s := create(ctx, decode(fmt.Sprintf(item, key, "")))
			keep(ctx, key)
			res, after := stored(ctx, s.Key), decode(fmt.Sprintf(item, key, "psi"))
			Expect(res.Nodes).To(Equal(after.Nodes))
			Expect(res.Edges).To(Equal(after.Edges))
		},
		Entry("as the channel of a readout", `{"nodes":[{"key":"n","config":{
			"variant":"readout","channel":%d,"units":%q
		}}]}`),
		Entry("as the target of a gauge", `{"nodes":[{"key":"n","config":{
			"variant":"gauge","target_channel":%d,"units":%q
		}}]}`),
		Entry("as the command of a setpoint", `{"nodes":[{"key":"n","config":{
			"variant":"setpoint","command_channel":%d,"units":%q
		}}]}`),
		Entry("as the state of a setpoint", `{"nodes":[{"key":"n","config":{
			"variant":"setpoint","state_channel":%d,"units":%q
		}}]}`),
		Entry("as the source of a state of a symbol", `{"nodes":[{"key":"n","config":{
			"variant":"symbol","spec":{"type":"builtin","name":"pump"},"states":[{
				"key":"rate","source":{"type":"channel","key":%d},"units":%q
			}]
		}}]}`),
		Entry("as the command of a state of a symbol", `{"nodes":[{"key":"n","config":{
			"variant":"symbol","spec":{"type":"builtin","name":"pump"},"states":[{
				"key":"rate","source":{"type":"channel","command":%d},"units":%q
			}]
		}}]}`),
		Entry("as the source of a state of a line", `{"nodes":[
			{"key":"a","config":{"variant":"tank"}},
			{"key":"b","config":{"variant":"tank"}}
		],"edges":[{
			"key":"e",
			"source":{"node":"a","param":"right"},
			"target":{"node":"b","param":"left"},
			"config":{"variant":"pipe","states":[{
				"key":"flow","source":{"type":"channel","key":%d},"units":%q
			}]}
		}]}`),
		Entry("as the command of a state of a line", `{"nodes":[
			{"key":"a","config":{"variant":"tank"}},
			{"key":"b","config":{"variant":"tank"}}
		],"edges":[{
			"key":"e",
			"source":{"node":"a","param":"right"},
			"target":{"node":"b","param":"left"},
			"config":{"variant":"pipe","states":[{
				"key":"flow","source":{"type":"channel","command":%d},"units":%q
			}]}
		}]}`),
	)

	// commanding returns a stored schematic with one fixed command of key in unit, and
	// no other use of the channel.
	commanding := func(
		ctx SpecContext,
		key channel.Key,
		unit *string,
	) schematic.Schematic {
		GinkgoHelper()
		sym := heater()
		createSymbol(ctx, &sym)
		s := schematic.Schematic{
			Project: &proj.Key,
			Name:    uuid.New().String(),
			Nodes: []schematic.Node{symbolNode("n", schematic.SymbolNodeConfig{
				Spec: customRef(sym),
				Commands: []schematic.CommandBinding{{
					Key: "reset", Channel: key, Units: unit,
				}},
			})},
		}
		createSchematic(ctx, &s)
		return s
	}
	commandUnit := func(s schematic.Schematic) *string {
		GinkgoHelper()
		cfg, ok := s.Nodes[0].Config.Variant.(schematic.SymbolNodeConfig)
		Expect(ok).To(BeTrue())
		return cfg.Commands[0].Units
	}

	DescribeTable("Should keep a fixed command of a symbol with no other use of the "+
		"channel",
		func(ctx SpecContext, unit, expected *string) {
			key := createChannel(ctx, "bar")
			s := commanding(ctx, key, unit)
			keep(ctx, key)
			Expect(commandUnit(stored(ctx, s.Key))).To(Equal(expected))
		},
		Entry("with the old unit in place of none", nil, new("psi")),
		Entry("with the unit that it already has", new("kPa"), new("kPa")),
	)

	DescribeTable("Should give a fixed command the corrected label of its unit",
		func(ctx SpecContext, unit, expected *string) {
			key := createChannel(ctx, "")
			s := commanding(ctx, key, unit)
			Expect(adopt(ctx, labels{key: {Old: "psi", New: "bar"}})).To(Succeed())
			Expect(commandUnit(stored(ctx, s.Key))).To(Equal(expected))
		},
		Entry("in place of the old one", new("psi"), new("bar")),
		Entry("and keep another unit", new("kPa"), new("kPa")),
	)

	DescribeTable("Should keep a unit that changes no number", func(
		ctx SpecContext,
		unit string,
	) {
		key := createChannel(ctx, "")
		s := create(ctx, showing(key, unit))
		rec := &Recorder[schematic.Key, schematic.Action]{}
		DeferCleanup(svc.OnAction(rec.Record))
		Expect(adopt(ctx, labels{key: {New: "psi"}})).To(Succeed())
		Expect(stored(ctx, s.Key)).To(Equal(s))
		Expect(rec.Snapshot()).To(BeEmpty())
	},
		Entry("for no text", ""),
		Entry("for free text", "turns"),
		Entry("for the unit of the channel", "psi"),
	)

	DescribeTable("Should give each item the corrected label of the unit that it shows",
		func(ctx SpecContext, unit, expected string) {
			key := createChannel(ctx, "")
			s := create(ctx, showing(key, unit))
			Expect(adopt(ctx, labels{key: {Old: "psi", New: "bar"}})).To(Succeed())
			res, after := stored(ctx, s.Key), showing(key, expected)
			Expect(res.Nodes).To(Equal(after.Nodes))
			Expect(res.Edges).To(Equal(after.Edges))
		},
		Entry("in place of the old unit", "psi", "bar"),
		Entry("and keep a unit that converted the number", "kPa", "kPa"),
	)

	It("Should send a set for each unit that it changes", func(ctx SpecContext) {
		key, other := createChannel(ctx, ""), createChannel(ctx, "")
		s := create(ctx, decode(fmt.Sprintf(
			`{"nodes":[
				{"key":"a","config":{"variant":"readout","channel":%[1]d,"units":"bar"}},
				{"key":"b","config":{"variant":"readout","channel":%[2]d,"units":"bar"}},
				{"key":"c","config":{
					"variant":"symbol",
					"spec":{"type":"builtin","name":"pump"},
					"states":[{
						"key":"rate",
						"units":"kPa",
						"source":{"type":"channel","key":%[1]d}
					}]
				}}
			]}`, key, other,
		)))
		create(ctx, showing(other, "bar"))
		rec := &Recorder[schematic.Key, schematic.Action]{}
		DeferCleanup(svc.OnAction(rec.Record))
		Expect(adopt(ctx, labels{key: {New: "psi"}})).To(Succeed())
		seen := rec.Snapshot()
		Expect(seen).To(HaveLen(1))
		Expect(seen[0].Key).To(Equal(s.Key))
		set := func(node, variant string, path ...string) schematic.Action {
			at := []string{"nodes", node, "config"}
			return schematic.NewSetAction(schematic.SetPayload{
				Path:  append(at[:3:3], path...),
				Value: "psi",
				Guards: []patch.Guard{{
					Path: append(at[:3:3], "variant"), Value: variant,
				}},
			})
		}
		Expect(seen[0].Actions).To(HaveExactElements(
			set("a", "readout", "units"),
			set("c", "symbol", "states", "rate", "units"),
		))
	})

	It("Should leave a schematic that the caller keeps", func(ctx SpecContext) {
		key := createChannel(ctx, "")
		kept := create(ctx, showing(key, "bar"))
		other := create(ctx, showing(key, "bar"))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.AdoptUnits(
				ctx,
				tx,
				labels{key: {New: "psi"}},
				func(h gorp.Target) bool {
					return h == gorp.NewTarget("schematic", kept.Key)
				},
			)
		})).To(Succeed())
		Expect(stored(ctx, kept.Key)).To(Equal(kept))
		Expect(stored(ctx, other.Key).Nodes).To(Equal(showing(key, "psi").Nodes))
	})

	DescribeTableSubtree("An item with two channels", func(
		// config is the config of the node, with the channel that the unit goes with
		// first, the other channel, and the unit left open.
		config string,
	) {
		item := func(first, second channel.Key, unit string) schematic.Schematic {
			GinkgoHelper()
			return decode(fmt.Sprintf(
				`{"nodes":[{"key":"n","config":`+config+`}]}`, first, second, unit,
			))
		}

		It("Should take the unit of the first when both channels get one", func(
			ctx SpecContext,
		) {
			first, second := createChannel(ctx, ""), createChannel(ctx, "")
			s := create(ctx, item(first, second, "bar"))
			Expect(
				adopt(ctx, labels{first: {New: "psi"}, second: {New: "kPa"}}),
			).To(Succeed())
			Expect(stored(ctx, s.Key).Nodes).
				To(Equal(item(first, second, "psi").Nodes))
		})

		It("Should take the unit of the second while the first has none", func(
			ctx SpecContext,
		) {
			first, second := createChannel(ctx, ""), createChannel(ctx, "")
			s := create(ctx, item(first, second, "bar"))
			Expect(adopt(ctx, labels{second: {New: "kPa"}})).To(Succeed())
			Expect(stored(ctx, s.Key).Nodes).
				To(Equal(item(first, second, "kPa").Nodes))
		})

		It("Should take the unit of a first channel that the text does not fit", func(
			ctx SpecContext,
		) {
			first, second := createChannel(ctx, ""), createChannel(ctx, "psi")
			s := create(ctx, item(first, second, "psi"))
			Expect(adopt(ctx, labels{first: {New: "V"}})).To(Succeed())
			Expect(stored(ctx, s.Key).Nodes).
				To(Equal(item(first, second, "V").Nodes))
		})

		It("Should take the corrected label of the first", func(ctx SpecContext) {
			first, second := createChannel(ctx, ""), createChannel(ctx, "psi")
			s := create(ctx, item(first, second, "psi"))
			Expect(adopt(ctx, labels{first: {Old: "psi", New: "bar"}})).To(Succeed())
			Expect(stored(ctx, s.Key).Nodes).
				To(Equal(item(first, second, "bar").Nodes))
		})

		It("Should keep the unit of the first for a corrected second", func(
			ctx SpecContext,
		) {
			first, second := createChannel(ctx, "psi"), createChannel(ctx, "")
			s := create(ctx, item(first, second, "psi"))
			Expect(adopt(ctx, labels{second: {Old: "psi", New: "bar"}})).To(Succeed())
			Expect(stored(ctx, s.Key).Nodes).To(Equal(s.Nodes))
		})

		It("Should keep a unit that the first converts into", func(ctx SpecContext) {
			first, second := createChannel(ctx, "psi"), createChannel(ctx, "")
			s := create(ctx, item(first, second, "bar"))
			Expect(adopt(ctx, labels{second: {New: "kPa"}})).To(Succeed())
			Expect(stored(ctx, s.Key).Nodes).To(Equal(s.Nodes))
		})

		It("Should stay as it is when the second moves and the first has a unit", func(
			ctx SpecContext,
		) {
			first, second := createChannel(ctx, "kPa"), createChannel(ctx, "bar")
			s := create(ctx, item(first, second, ""))
			keep(ctx, second)
			Expect(stored(ctx, s.Key).Nodes).To(Equal(s.Nodes))
		})

		It("Should take the unit of the first after that of the second", func(
			ctx SpecContext,
		) {
			first, second := createChannel(ctx, ""), createChannel(ctx, "kPa")
			s := create(ctx, item(first, second, "kPa"))
			Expect(adopt(ctx, labels{first: {New: "psi"}})).To(Succeed())
			Expect(stored(ctx, s.Key).Nodes).
				To(Equal(item(first, second, "psi").Nodes))
		})
	},
		Entry("in a gauge with a target", `{
			"variant":"gauge","channel":%d,"target_channel":%d,"units":%q
		}`),
		Entry("in a scale with a target", `{
			"variant":"scale","channel":%d,"target_channel":%d,"units":%q
		}`),
		Entry("in a tank with a target", `{
			"variant":"tank","channel":%d,"target_channel":%d,"units":%q
		}`),
		Entry("in a setpoint", `{
			"variant":"setpoint","command_channel":%d,"state_channel":%d,"units":%q
		}`),
		Entry("in a state of a symbol", `{
			"variant":"symbol",
			"spec":{"type":"builtin","name":"pump"},
			"states":[{
				"key":"rate",
				"source":{"type":"channel","command":%d,"key":%d},
				"units":%q
			}]
		}`),
	)

	It("Should change nothing when its transaction fails", func(ctx SpecContext) {
		key := createChannel(ctx, "")
		s := create(ctx, showing(key, "bar"))
		rec := &Recorder[schematic.Key, schematic.Action]{}
		DeferCleanup(svc.OnAction(rec.Record))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := svc.AdoptUnits(
				ctx,
				tx,
				labels{key: {New: "psi"}},
				nil,
			); err != nil {
				return err
			}
			return errors.New("the label failed")
		})).To(MatchError("the label failed"))
		Expect(stored(ctx, s.Key)).To(Equal(s))
		Expect(rec.Snapshot()).To(BeEmpty())
	})

	Describe("Import", func() {
		importEnvelope := func(ctx context.Context, env imex.Envelope) schematic.Schematic {
			GinkgoHelper()
			var key schematic.Key
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				id, err := imexSvc.Import(ctx, tx, env, imex.ImportOptions{
					Parent: proj.ResourceID(), RenameIfTaken: true,
				})
				if err != nil {
					return err
				}
				key, err = uuid.Parse(id.Key)
				return err
			})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Delete(ctx, key)
				})).To(Succeed())
			})
			return stored(ctx, key)
		}

		It("Should keep the numbers of a file from before units converted them", func(
			ctx SpecContext,
		) {
			key := createChannel(ctx, "psi")
			file := string(
				MustSucceed(os.ReadFile("versions/testdata/import_v13.json")),
			)
			file = strings.NewReplacer(
				`"channel": 0`, fmt.Sprintf(`"channel": %d`, key),
				`"units": ""`, `"units": "bar"`,
			).Replace(file)
			var env imex.Envelope
			Expect(json.Unmarshal([]byte(file), &env)).To(Succeed())
			res := importEnvelope(ctx, env)
			readout, ok := res.Nodes[1].Config.Variant.(schematic.ReadoutNodeConfig)
			Expect(ok).To(BeTrue())
			Expect(readout.Channel).To(Equal(key))
			Expect(readout.Units).To(Equal("psi"))
		})

		It("Should keep the units of a file from after", func(ctx SpecContext) {
			key := createChannel(ctx, "psi")
			s := create(ctx, showing(key, "bar"))
			env := MustSucceed(svc.Export(ctx, db, schematic.ResourceID(s.Key)))
			res := importEnvelope(ctx, WireRoundTrip(env))
			readout, ok := res.Nodes[0].Config.Variant.(schematic.ReadoutNodeConfig)
			Expect(ok).To(BeTrue())
			Expect(readout.Channel).To(Equal(key))
			Expect(readout.Units).To(Equal("bar"))
		})

		It("Should keep the unit that an export names for a fixed command", func(
			ctx SpecContext,
		) {
			s := commanding(ctx, createChannel(ctx, "psi"), nil)
			env := MustSucceed(svc.Export(ctx, db, schematic.ResourceID(s.Key)))
			res := importEnvelope(ctx, WireRoundTrip(env))
			Expect(commandUnit(res)).To(HaveValue(Equal("psi")))
		})

		It("Should read a fixed command with no unit in the first unit of its "+
			"channel", func(ctx SpecContext) {
			key := createChannel(ctx, "")
			s := commanding(ctx, key, nil)
			env := MustSucceed(svc.Export(ctx, db, schematic.ResourceID(s.Key)))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := channelSvc.NewWriter(tx).Apply(
					ctx,
					key,
					channel.NewSetUnitAction(channel.SetUnitPayload{Unit: "psi"}),
					channel.NewSetUnitAction(channel.SetUnitPayload{Unit: "bar"}),
				)
				return err
			})).To(Succeed())
			res := importEnvelope(ctx, WireRoundTrip(env))
			Expect(commandUnit(res)).To(HaveValue(Equal("psi")))
		})
	})
})
