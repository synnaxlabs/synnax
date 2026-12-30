// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v2_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	channel "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	v1 "github.com/synnaxlabs/synnax/pkg/service/ni/device/versions/v1"
	v2 "github.com/synnaxlabs/synnax/pkg/service/ni/device/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

var _ = Describe("Migration", func() {
	It("Should make an empty serial and identifier absent", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[v1.Key, *v1.Device]{DB: db}))
		old := v1.Device{Key: uuid.New(), Name: "Simulated", ResourceName: "{GUID}"}
		Expect(gorp.NewCreate[v1.Key, *v1.Device]().Entry(&old).Exec(ctx, db)).
			To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "ni_device",
			Migrations: []gorp.Migration{v2.Migration},
		})).To(Succeed())
		var got v2.Device
		Expect(gorp.BindValue(gorp.NewRetrieve[v2.Key, *v2.Device]().
			Where(gorp.MatchKeys[v2.Key, *v2.Device](old.Key)), &got).
			Exec(ctx, db)).To(Succeed())
		Expect(got.Serial).To(BeNil())
		Expect(got.Identifier).To(BeNil())
	})

	It("Should leave unset channels absent and drop commandless lines", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[v1.Key, *v1.Device]{DB: db}))
		old := v1.Device{
			Key:          uuid.New(),
			Rack:         1,
			Name:         "NI 9205",
			Serial:       "01A",
			ResourceName: "{GUID}",
			Model:        "9205",
			Identifier:   "dev1",
			AnalogInput: v1.AnalogInputPorts{
				Index:    1,
				Channels: map[uint16]channel.Key{0: 2},
			},
			CounterInput: map[uint16]v1.CounterInputChannels{1: {Channel: 3}},
			AnalogOutput: map[uint16]v1.AnalogOutputChannels{
				0: {StateIndex: 4, Command: 5},
			},
			DigitalInput: map[uint16]v1.DigitalInputChannels{
				0: {Lines: map[uint8]channel.Key{1: 6}},
			},
			DigitalOutput: map[uint16]v1.DigitalOutputChannels{
				0: {
					StateIndex: 7,
					Lines: map[uint8]v1.CommandStatePair{
						2: {Command: 8},
						3: {},
						4: {State: 9},
						5: {Command: 10, State: 11},
					},
				},
			},
		}
		Expect(gorp.NewCreate[v1.Key, *v1.Device]().Entry(&old).Exec(ctx, db)).
			To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "ni_device",
			Migrations: []gorp.Migration{v2.Migration},
		})).To(Succeed())
		var got v2.Device
		Expect(gorp.BindValue(gorp.NewRetrieve[v2.Key, *v2.Device]().
			Where(gorp.MatchKeys[v2.Key, *v2.Device](old.Key)), &got).
			Exec(ctx, db)).To(Succeed())
		Expect(got.Hardware).To(BeNil())
		Expect(got.Serial).To(Equal(new("01A")))
		Expect(got.Identifier).To(Equal(new("dev1")))
		Expect(got.Name).To(Equal("NI 9205"))
		Expect(got.Identifier).To(Equal(new("dev1")))
		Expect(got.ResourceName).To(Equal("{GUID}"))
		Expect(got.AnalogInput.Channels).To(Equal(map[uint16]channel.Key{0: 2}))
		Expect(got.AnalogInput.Temperature).To(BeNil())
		Expect(got.CounterInput[1].Channel).To(Equal(new(channel.Key(3))))
		Expect(got.AnalogOutput[0]).To(Equal(v2.AnalogOutputChannels{
			Command: new(channel.Key(5)),
		}))
		Expect(got.DigitalInput[0].Lines).To(Equal(map[uint8]channel.Key{1: 6}))
		Expect(got.DigitalOutput[0].Lines).To(Equal(map[uint8]channel.CommandStatePair{
			2: {Command: 8},
			5: {Command: 10, State: new(channel.Key(11))},
		}))
	})

	It("Should keep the first port of a repeated channel and log the others", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[v1.Key, *v1.Device]{DB: db}))
		old := v1.Device{
			Key:          uuid.New(),
			Name:         "NI 9205",
			ResourceName: "{GUID}",
			AnalogInput: v1.AnalogInputPorts{
				Channels: map[uint16]channel.Key{2: 1, 10: 1, 3: 2},
			},
			AnalogOutput: map[uint16]v1.AnalogOutputChannels{
				0: {Command: 3, State: 2},
				1: {Command: 3, State: 4},
			},
		}
		Expect(gorp.NewCreate[v1.Key, *v1.Device]().Entry(&old).Exec(ctx, db)).
			To(Succeed())
		core, logs := observer.New(zapcore.WarnLevel)
		logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
			ZapLogger: zap.New(core),
		}))
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			Instrumentation: alamos.New("test", alamos.WithLogger(logger)),
			DB:              db,
			Namespace:       "ni_device",
			Migrations:      []gorp.Migration{v2.Migration},
		})).To(Succeed())
		var got v2.Device
		Expect(gorp.BindValue(gorp.NewRetrieve[v2.Key, *v2.Device]().
			Where(gorp.MatchKeys[v2.Key, *v2.Device](old.Key)), &got).
			Exec(ctx, db)).To(Succeed())
		Expect(got.AnalogInput.Channels).
			To(Equal(map[uint16]channel.Key{2: 1, 3: 2}))
		Expect(got.AnalogOutput).To(Equal(map[uint16]v2.AnalogOutputChannels{
			0: {Command: new(channel.Key(3))},
			1: {Command: new(channel.Key(3)), State: new(channel.Key(4))},
		}))
		entries := logs.
			FilterMessageSnippet("repeats the channel of another port").
			FilterField(zap.String("key", old.Key.String())).
			All()
		ports := make([]any, 0, len(entries))
		for _, e := range entries {
			ports = append(ports, e.ContextMap()["port"])
		}
		Expect(ports).To(ConsistOf("ai10", "ao0"))
	})

	It("Should leave the identifier of an unconfigured device absent", func(
		ctx SpecContext,
	) {
		old := v1.Device{Key: uuid.New(), Name: "NI 9205"}
		got := MustSucceed(v2.MigrateDevice(ctx, old))
		Expect(got.Identifier).To(BeNil())
	})
})

var _ = Describe("NewNameMigration", func() {
	It("Should give the corrected name to the status of the NI device", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
		statuses := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		named := v2.Device{Key: uuid.New(), Rack: 1, Name: "USB-6000 "}
		blank := v2.Device{Key: uuid.New(), Rack: 1, Name: "  "}
		owner := resource.ID{Type: resource.TypeNIDevice, Key: named.Key.String()}
		Expect(gorp.NewCreate[v2.Key, *v2.Device]().
			Entries(new([]*v2.Device{&named, &blank})).
			Exec(ctx, db)).To(Succeed())
		// The owner table is not open, so the status skips reference checks.
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return statuses.NewMigrationWriter(tx).Set(ctx, &status.Status[any]{
				Key:     "stored",
				Owner:   &owner,
				Name:    named.Name,
				Variant: status.VariantSuccess,
				Message: "Connected",
				Time:    telem.Now(),
			})
		})).To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "ni_device",
			Migrations: []gorp.Migration{v2.NewNameMigration(statuses)},
		})).To(Succeed())
		var got []v2.Device
		Expect(gorp.BindValues(gorp.NewRetrieve[v2.Key, *v2.Device](), &got).
			Exec(ctx, db)).To(Succeed())
		Expect(lo.Map(got, func(e v2.Device, _ int) string { return e.Name })).
			To(ConsistOf("USB-6000", "NI device "+blank.Key.String()[:8]))
		var s status.Status[any]
		Expect(statuses.NewRetrieve[any]().
			Where(status.MatchOwners[any](owner)).
			Entry(&s).
			Exec(ctx, db)).To(Succeed())
		Expect(s.Name).To(Equal("USB-6000"))
		Expect(s.Message).To(Equal("Connected"))
	})
})
