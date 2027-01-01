// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	modbusv2 "github.com/synnaxlabs/synnax/pkg/service/modbus/versions/v2"
	modbusv3 "github.com/synnaxlabs/synnax/pkg/service/modbus/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	taskv4 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v4"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
)

var _ = Describe("Modbus cut", func() {
	var (
		node    testutil.Node
		rackKey rack.Key
	)
	BeforeEach(func(ctx SpecContext) {
		node, rackKey = newLegacyDeviceNode(ctx, device.Device{
			Key:      "pump-plc",
			Location: "127.0.0.1:502",
			Make:     "modbus",
			Model:    "Modbus",
			Name:     "Pump PLC",
			Properties: map[string]any{"connection": map[string]any{
				"host": "127.0.0.1",
				"port": 502,
			}},
		})
	})

	It("Should move a legacy Modbus device into the server table", func(
		ctx SpecContext,
	) {
		layer := MustOpenContext(svclayer.Open(ctx, node))

		var s server.Server
		Expect(layer.Modbus.Servers.NewRetrieve().
			Where(server.MatchKeys(device.TypedKey("pump-plc"))).
			Entry(&s).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(s.Name).To(Equal("Pump PLC"))
		Expect(s.Rack).To(Equal(rackKey))
		tcp, ok := s.Connection.Variant.(server.TCPConnection)
		Expect(ok).To(BeTrue())
		Expect(tcp.Address.Host).To(Equal("127.0.0.1"))
		By("Deleting the legacy row")
		Expect(layer.Device.NewRetrieve().
			Where(gorp.MatchKeys[device.Key, *device.Device]("pump-plc")).
			Exists(ctx, node.DB)).To(BeFalse())
	})

	It("Should point a policy on a legacy Modbus device at the moved server", func(
		ctx SpecContext,
	) {
		one, _ := cutPolicies(ctx, node, "pump-plc")
		Expect(one).To(Equal([]resource.ID{
			server.ResourceID(device.TypedKey("pump-plc")),
		}))
	})

	DescribeTable("Should hash the moved server in a task that a 0.62 Core stored",
		func(
			ctx SpecContext,
			typ string,
			storeConfig func(ctx context.Context, tx gorp.Tx, key uuid.UUID) error,
			storeOf func(layer *service.Layer) config.Store,
		) {
			db, key := node.DB, uuid.New()
			markTaskChain(ctx, db, "v62_task_drop_snapshot")
			markChainApplied(
				ctx,
				db,
				types.Name[modbusv3.ReadConfig](),
				[]gorp.Migration{
					modbusv2.ReadMigration, modbusv3.ReadMigration,
				},
			)
			markChainApplied(
				ctx,
				db,
				types.Name[modbusv3.WriteConfig](),
				[]gorp.Migration{
					modbusv2.WriteMigration, modbusv3.WriteMigration,
				},
			)
			const releasedHash = "dc2a79257e83a667"
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := storeConfig(ctx, tx, key); err != nil {
					return err
				}
				return gorp.WrapWriter[taskv4.Key, *taskv4.Task](
					tx,
				).Set(ctx, &taskv4.Task{
					Key:        key,
					Rack:       rackKey,
					Name:       "Pump",
					Type:       typ,
					ConfigHash: releasedHash,
				})
			})).To(Succeed())

			layer := MustOpenContext(svclayer.Open(ctx, node))
			// A Driver deploys a task with the hash that the task stores.
			stored := func() string {
				GinkgoHelper()
				var t task.Task
				Expect(layer.Task.NewRetrieve().
					Where(task.MatchKeys(key)).
					Entry(&t).
					Exec(ctx, db)).To(Succeed())
				return t.ConfigHash
			}
			upgraded := stored()
			Expect(upgraded).ToNot(Equal(releasedHash))
			Expect(storeOf(layer).Hash(ctx, db, key)).To(Equal(upgraded))

			By("Keeping the hash at the next start of the Core")
			Expect(layer.Task.SyncConfigs(ctx)).To(Succeed())
			Expect(stored()).To(Equal(upgraded))

			edit := func(path []string, value any) {
				GinkgoHelper()
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return layer.Modbus.Servers.NewWriter(tx).Apply(
						ctx,
						device.TypedKey("pump-plc"),
						server.NewSetAction(
							server.SetPayload{Path: path, Value: value},
						),
					)
				})).To(Succeed())
			}
			By("Keeping the hash with a new handle of the moved server")
			edit([]string{"handle"}, "main_pump")
			Expect(stored()).To(Equal(upgraded))

			By("Changing the hash with an edit to the connection of the moved server")
			edit([]string{"connection", "address", "port"}, 503)
			Expect(stored()).ToNot(Equal(upgraded))
		},
		Entry(
			"read",
			"modbus_read",
			func(ctx context.Context, tx gorp.Tx, key uuid.UUID) error {
				c := modbusv3.ReadConfig{Key: key, Device: "pump-plc"}
				return gorp.WrapWriter[uuid.UUID, *modbusv3.ReadConfig](tx).Set(ctx, &c)
			},
			func(layer *service.Layer) config.Store { return layer.Modbus.Read },
		),
		Entry(
			"write",
			"modbus_write",
			func(ctx context.Context, tx gorp.Tx, key uuid.UUID) error {
				c := modbusv3.WriteConfig{Key: key, Device: "pump-plc"}
				return gorp.WrapWriter[uuid.UUID, *modbusv3.WriteConfig](
					tx,
				).Set(ctx, &c)
			},
			func(layer *service.Layer) config.Store { return layer.Modbus.Write },
		),
	)
})
