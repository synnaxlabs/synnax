// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package labjack_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/labjack"
	v3 "github.com/synnaxlabs/synnax/pkg/service/labjack/versions/v3"
	legacy "github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	taskv2 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v2"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
)

// The Console of v0.62.1 stored the port of a task in the device before the Driver
// checked it, also a port that the model does not have.
var _ = DescribeTable(
	"Check: a port of another model costs no other entry its channel",
	func(ctx SpecContext, model, kind, port string) {
		node := testutil.NewNode(ctx)
		env := racktestutil.OpenServicesOn(ctx, node.DB, node.Identity.HostKey)
		channels := channeltestutil.OpenService(ctx, node, env.Status, env.Group)
		devices := MustOpen(legacy.OpenService(ctx, legacy.ServiceConfig{
			DB:     node.DB,
			Status: env.Status,
		}))
		chs := make([]channel.Channel, 2)
		for i := range chs {
			chs[i] = channel.Channel{
				Handle:     channeltestutil.UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
		}
		cfg := v3.ReadConfig{
			Key:    uuid.New(),
			Device: "470010001",
			Channels: []v3.ReadChannel{{Variant: v3.AnalogReadChannel{
				BaseReadChannel: v3.BaseReadChannel{Key: "a", Port: "AIN0"},
				Range:           10,
				Scale:           taskv2.Scale{Variant: taskv2.NoneScale{}},
			}}},
		}
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         node.DB,
			Namespace:  types.Name[*v3.ReadConfig](),
			Migrations: []gorp.Migration{v3.ReadMigration},
		})).To(Succeed())
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if err := channels.NewWriter(tx).CreateMany(ctx, &chs); err != nil {
				return err
			}
			ports := map[string]map[string]channel.Key{"AI": {}, "DI": {}}
			ports["AI"]["AIN0"] = chs[0].Key()
			ports[kind][port] = chs[1].Key()
			props := map[string]any{}
			for k, v := range ports {
				props[k] = map[string]any{"channels": v}
			}
			if err := gorp.WrapWriter[legacy.Key, *legacy.Device](
				tx,
			).Set(ctx, &legacy.Device{
				Key:        "470010001",
				Rack:       env.Rack.EmbeddedKey,
				Make:       "LabJack",
				Model:      model,
				Location:   "LJM_ctUSB",
				Name:       "Stand",
				Properties: props,
			}); err != nil {
				return err
			}
			return gorp.NewCreate[uuid.UUID, *v3.ReadConfig]().
				Entry(&cfg).
				Exec(ctx, tx)
		})).To(Succeed())
		svc := MustOpen(labjack.OpenService(ctx, labjack.ServiceConfig{
			DB:      node.DB,
			Status:  env.Status,
			Legacy:  devices,
			Channel: channels,
			Scale:   MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: node.DB})),
		}))
		Expect(svc.Devices.NewRetrieve().Count(ctx, node.DB)).To(Equal(1))
		var got labjack.ReadConfig
		Expect(gorp.BindValue(
			gorp.NewRetrieve[uuid.UUID, *labjack.ReadConfig]().
				Where(gorp.MatchKeys[uuid.UUID, *labjack.ReadConfig](cfg.Key)),
			&got,
		).Exec(ctx, node.DB)).To(Succeed())
		Expect(got.Channels).To(HaveExactElements(
			HaveField("Variant.Channel", chs[0].Key()),
		))
	},
	Entry("DIO0 on a T4", "LJM_dtT4", "DI", "DIO0"),
	Entry("AIN20 on a T4", "LJM_dtT4", "AI", "AIN20"),
	Entry("DIO21 on a T8", "LJM_dtT8", "DI", "DIO21"),
)
