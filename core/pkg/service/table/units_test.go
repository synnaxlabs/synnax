// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package table_test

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
	"github.com/synnaxlabs/synnax/pkg/service/table"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Units", func() {
	type labels = map[channel.Key]channel.UnitChange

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
	// showing returns a table with a readout of key, and a setpoint and a select that
	// write command and read key, each with the text unit.
	showing := func(key, command channel.Key, unit string) table.Table {
		GinkgoHelper()
		var t table.Table
		Expect(json.Unmarshal([]byte(fmt.Sprintf(
			`{"columns":[
				{"key":"c0","size":80},{"key":"c1","size":80},
				{"key":"c2","size":80},{"key":"c3","size":80}
			],"rows":[{"key":"r0","size":30,"cells":[
				{"key":"text","config":{"variant":"text","value":"Pressure"}},
				{"key":"readout","config":{
					"variant":"readout","channel":%[1]d,"units":%[3]q
				}},
				{"key":"setpoint","config":{
					"variant":"setpoint",
					"state_channel":%[1]d,"command_channel":%[2]d,"units":%[3]q
				}},
				{"key":"select","config":{
					"variant":"select",
					"state_channel":%[1]d,"command_channel":%[2]d,"units":%[3]q
				}}
			]}]}`, key, command, unit,
		)), &t)).To(Succeed())
		t.Project, t.Name = &proj.Key, uuid.New().String()
		return t
	}
	create := func(ctx context.Context, t table.Table) table.Table {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &t)
		})).To(Succeed())
		return t
	}
	stored := func(ctx context.Context, key table.Key) table.Table {
		GinkgoHelper()
		var t table.Table
		Expect(svc.NewRetrieve().
			Where(table.MatchKeys(key)).
			Entry(&t).
			Exec(ctx, db)).To(Succeed())
		return t
	}
	adopt := func(ctx context.Context, given labels) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.ChangeUnits(ctx, tx, given, nil)
		})
	}
	// move moves the channel with key from psi to bar.
	move := func(ctx context.Context, key channel.Key) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.ChangeUnits(
				ctx,
				tx,
				labels{key: {Moved: true, Old: "psi", New: "bar"}},
				nil,
			)
		})).To(Succeed())
	}

	It("Should give each cell that shows the channel its unit", func(ctx SpecContext) {
		key := createChannel(ctx, "")
		t := create(ctx, showing(key, 0, "bar"))
		rec := &Recorder[table.Key, table.Action]{}
		DeferCleanup(svc.OnAction(rec.Record))
		Expect(adopt(ctx, labels{key: {New: "psi"}})).To(Succeed())
		Expect(stored(ctx, t.Key).Rows).To(Equal(showing(key, 0, "psi").Rows))
		seen := rec.Snapshot()
		Expect(seen).To(HaveLen(1))
		Expect(seen[0].Key).To(Equal(t.Key))
		set := func(cell string) table.Action {
			return table.NewSetAction(table.SetPayload{
				Path:  []string{"rows", "r0", "cells", cell, "config", "units"},
				Value: "psi",
				Guards: []patch.Guard{{
					Path:  []string{"rows", "r0", "cells", cell, "config", "variant"},
					Value: cell,
				}},
			})
		}
		Expect(seen[0].Actions).To(
			HaveExactElements(set("readout"), set("setpoint"), set("select")),
		)
	})

	DescribeTable("Should keep the numbers of each cell when its channel moves to "+
		"another unit",
		func(ctx SpecContext, unit, expected string) {
			key := createChannel(ctx, "bar")
			t := create(ctx, showing(key, 0, unit))
			move(ctx, key)
			Expect(stored(ctx, t.Key).Rows).To(Equal(showing(key, 0, expected).Rows))
		},
		Entry("with the old unit in place of no text", "", "psi"),
		Entry("with the unit that already converted them", "kPa", "kPa"),
	)

	DescribeTable(
		"Should keep the number of a cell that names the channel in one place",
		func(ctx SpecContext, place string) {
			key := createChannel(ctx, "bar")
			cell := func(unit string) table.Table {
				GinkgoHelper()
				var t table.Table
				Expect(json.Unmarshal([]byte(fmt.Sprintf(
					`{"columns":[{"key":"c0","size":80}],"rows":[
						{"key":"r0","size":30,"cells":[{"key":"cell","config":{
							`+place+`,"units":%q
						}}]}
					]}`, key, unit,
				)), &t)).To(Succeed())
				t.Project, t.Name = &proj.Key, uuid.New().String()
				return t
			}
			t := create(ctx, cell(""))
			move(ctx, key)
			Expect(stored(ctx, t.Key).Rows).To(Equal(cell("psi").Rows))
		},
		Entry("as the channel of a readout", `"variant":"readout","channel":%d`),
		Entry("as the command of a setpoint",
			`"variant":"setpoint","command_channel":%d`),
		Entry("as the state of a setpoint",
			`"variant":"setpoint","state_channel":%d`),
	)

	It(
		"Should leave a setpoint whose command gives it a unit when its state moves",
		func(
			ctx SpecContext,
		) {
			key, command := createChannel(ctx, "bar"), createChannel(ctx, "kPa")
			t := create(ctx, showing(key, command, ""))
			move(ctx, key)
			cells, expected := stored(ctx, t.Key).Rows[0].Cells, showing(
				key,
				command,
				"psi",
			)
			Expect(cells[1]).To(Equal(expected.Rows[0].Cells[1]))
			Expect(cells[2]).To(Equal(t.Rows[0].Cells[2]))
		},
	)

	DescribeTable("Should keep a unit that changes no number", func(
		ctx SpecContext,
		unit string,
	) {
		key := createChannel(ctx, "")
		t := create(ctx, showing(key, 0, unit))
		rec := &Recorder[table.Key, table.Action]{}
		DeferCleanup(svc.OnAction(rec.Record))
		Expect(adopt(ctx, labels{key: {New: "psi"}})).To(Succeed())
		Expect(stored(ctx, t.Key)).To(Equal(t))
		Expect(rec.Snapshot()).To(BeEmpty())
	},
		Entry("for no text", ""),
		Entry("for free text", "turns"),
		Entry("for the unit of the channel", "psi"),
	)

	DescribeTable("Should give each cell the corrected label of the unit that it shows",
		func(ctx SpecContext, unit, expected string) {
			key := createChannel(ctx, "")
			t := create(ctx, showing(key, 0, unit))
			Expect(adopt(ctx, labels{key: {Old: "psi", New: "bar"}})).To(Succeed())
			Expect(stored(ctx, t.Key).Rows).To(Equal(showing(key, 0, expected).Rows))
		},
		Entry("in place of the old unit", "psi", "bar"),
		Entry("and keep a unit that converted the number", "kPa", "kPa"),
	)

	It("Should give each cell the first unit of its channel in place of one of "+
		"another quantity", func(ctx SpecContext) {
		key := createChannel(ctx, "")
		t := create(ctx, showing(key, 0, "V"))
		Expect(adopt(ctx, labels{key: {New: "psi"}})).To(Succeed())
		Expect(stored(ctx, t.Key).Rows).To(Equal(showing(key, 0, "psi").Rows))
	})

	It("Should keep the unit of a control that its command converts into", func(
		ctx SpecContext,
	) {
		key, command := createChannel(ctx, ""), createChannel(ctx, "psi")
		t := create(ctx, showing(key, command, "bar"))
		Expect(adopt(ctx, labels{key: {New: "kPa"}})).To(Succeed())
		cells := stored(ctx, t.Key).Rows[0].Cells
		readout, ok := cells[1].Config.Variant.(table.ReadoutCellConfig)
		Expect(ok).To(BeTrue())
		Expect(readout.Units).To(Equal("kPa"))
		Expect(cells[2:]).To(Equal(t.Rows[0].Cells[2:]))
	})

	It("Should leave a table that the caller keeps", func(ctx SpecContext) {
		key := createChannel(ctx, "")
		kept := create(ctx, showing(key, 0, "bar"))
		other := create(ctx, showing(key, 0, "bar"))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.ChangeUnits(
				ctx,
				tx,
				labels{key: {New: "psi"}},
				func(h gorp.Target) bool {
					return h == gorp.NewTarget("table", kept.Key)
				},
			)
		})).To(Succeed())
		Expect(stored(ctx, kept.Key)).To(Equal(kept))
		Expect(stored(ctx, other.Key).Rows).To(Equal(showing(key, 0, "psi").Rows))
	})

	It("Should change nothing when its transaction fails", func(ctx SpecContext) {
		key := createChannel(ctx, "")
		t := create(ctx, showing(key, 0, "bar"))
		rec := &Recorder[table.Key, table.Action]{}
		DeferCleanup(svc.OnAction(rec.Record))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := svc.ChangeUnits(
				ctx,
				tx,
				labels{key: {New: "psi"}},
				nil,
			); err != nil {
				return err
			}
			return errors.New("the label failed")
		})).To(MatchError("the label failed"))
		Expect(stored(ctx, t.Key)).To(Equal(t))
		Expect(rec.Snapshot()).To(BeEmpty())
	})

	Describe("Import", func() {
		importEnvelope := func(ctx context.Context, env imex.Envelope) table.Table {
			GinkgoHelper()
			var key table.Key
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
			file := string(MustSucceed(os.ReadFile("versions/testdata/import_v6.json")))
			file = strings.NewReplacer(
				`"channel": 1`, fmt.Sprintf(`"channel": %d`, key),
				`"units": ""`, `"units": "bar"`,
			).Replace(file)
			var env imex.Envelope
			Expect(json.Unmarshal([]byte(file), &env)).To(Succeed())
			res := importEnvelope(ctx, env)
			readout, ok := res.Rows[0].Cells[1].Config.Variant.(table.ReadoutCellConfig)
			Expect(ok).To(BeTrue())
			Expect(readout.Channel).To(Equal(key))
			Expect(readout.Units).To(Equal("psi"))
		})

		It("Should keep the units of a file from after", func(ctx SpecContext) {
			key := createChannel(ctx, "psi")
			t := create(ctx, showing(key, 0, "bar"))
			env := MustSucceed(svc.Export(ctx, db, table.ResourceID(t.Key)))
			res := importEnvelope(ctx, WireRoundTrip(env))
			readout, ok := res.Rows[0].Cells[1].Config.Variant.(table.ReadoutCellConfig)
			Expect(ok).To(BeTrue())
			Expect(readout.Channel).To(Equal(key))
			Expect(readout.Units).To(Equal("bar"))
		})
	})
})
