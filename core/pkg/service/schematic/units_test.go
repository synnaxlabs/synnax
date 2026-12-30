// Copyright 2026 Synnax Labs, Inc.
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
	type first = map[channel.Key]string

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
	adopt := func(ctx context.Context, units first) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.AdoptUnits(ctx, tx, units, nil)
		})
	}

	It("Should give each item that shows the channel its unit", func(ctx SpecContext) {
		key := createChannel(ctx, "")
		s := create(ctx, showing(key, "bar"))
		Expect(adopt(ctx, first{key: "psi"})).To(Succeed())
		res, expected := stored(ctx, s.Key), showing(key, "psi")
		Expect(res.Nodes).To(Equal(expected.Nodes))
		Expect(res.Edges).To(Equal(expected.Edges))
	})

	DescribeTable("Should keep a unit that changes no number", func(
		ctx SpecContext,
		unit string,
	) {
		key := createChannel(ctx, "")
		s := create(ctx, showing(key, unit))
		rec := &Recorder[schematic.Key, schematic.Action]{}
		DeferCleanup(svc.OnAction(rec.Record))
		Expect(adopt(ctx, first{key: "psi"})).To(Succeed())
		Expect(stored(ctx, s.Key)).To(Equal(s))
		Expect(rec.Snapshot()).To(BeEmpty())
	},
		Entry("for no text", ""),
		Entry("for free text", "turns"),
		Entry("for a unit of another quantity", "V"),
		Entry("for the unit of the channel", "psi"),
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
		Expect(adopt(ctx, first{key: "psi"})).To(Succeed())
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
			return svc.AdoptUnits(ctx, tx, first{key: "psi"}, func(h gorp.Target) bool {
				return h == gorp.NewTarget("schematic", kept.Key)
			})
		})).To(Succeed())
		Expect(stored(ctx, kept.Key)).To(Equal(kept))
		Expect(stored(ctx, other.Key).Nodes).To(Equal(showing(key, "psi").Nodes))
	})

	DescribeTableSubtree("A control with a command and a state channel", func(
		// config is the config of the node, with the command channel, the state
		// channel,
		// and the unit left open.
		config string,
	) {
		control := func(command, state channel.Key, unit string) schematic.Schematic {
			GinkgoHelper()
			return decode(fmt.Sprintf(
				`{"nodes":[{"key":"n","config":`+config+`}]}`, command, state, unit,
			))
		}

		It("Should take the unit of the command when both channels get one", func(
			ctx SpecContext,
		) {
			command, state := createChannel(ctx, ""), createChannel(ctx, "")
			s := create(ctx, control(command, state, "bar"))
			Expect(adopt(ctx, first{command: "psi", state: "kPa"})).To(Succeed())
			Expect(stored(ctx, s.Key).Nodes).
				To(Equal(control(command, state, "psi").Nodes))
		})

		It("Should take the unit of the state while the command has none", func(
			ctx SpecContext,
		) {
			command, state := createChannel(ctx, ""), createChannel(ctx, "")
			s := create(ctx, control(command, state, "bar"))
			Expect(adopt(ctx, first{state: "kPa"})).To(Succeed())
			Expect(stored(ctx, s.Key).Nodes).
				To(Equal(control(command, state, "kPa").Nodes))
		})

		It("Should keep a unit that the command converts into", func(ctx SpecContext) {
			command, state := createChannel(ctx, "psi"), createChannel(ctx, "")
			s := create(ctx, control(command, state, "bar"))
			Expect(adopt(ctx, first{state: "kPa"})).To(Succeed())
			Expect(stored(ctx, s.Key).Nodes).To(Equal(s.Nodes))
		})

		It("Should take the unit of the command after that of the state", func(
			ctx SpecContext,
		) {
			command, state := createChannel(ctx, ""), createChannel(ctx, "kPa")
			s := create(ctx, control(command, state, "kPa"))
			Expect(adopt(ctx, first{command: "psi"})).To(Succeed())
			Expect(stored(ctx, s.Key).Nodes).
				To(Equal(control(command, state, "psi").Nodes))
		})
	},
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
			if err := svc.AdoptUnits(ctx, tx, first{key: "psi"}, nil); err != nil {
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
	})
})
