// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package opcua_test

import (
	"encoding/json"
	"os"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/opcua"
	v2 "github.com/synnaxlabs/synnax/pkg/service/opcua/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// indexOnlyFixture is the config that the Core gives the Driver for a v0.62 read task
// whose only enabled entry is an index channel. The Driver spec of the task reads the
// same file. The Driver puts its own server and channel in place of device and channel.
const indexOnlyFixture = "../../../../driver/opcua/testdata/v0_62_index_only_read.json"

var _ = Describe("Fixture", func() {
	var e *env
	BeforeEach(func(ctx SpecContext) { e = openEnv(ctx) })

	It("Should give the Driver the config of the fixture for a v0.62.1 task whose "+
		"only enabled entry is an index channel", func(ctx SpecContext) {
		var index channel.Channel
		Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
			w := e.channels.NewWriter(tx)
			index = channel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.TimestampT,
			}
			if err := w.Create(ctx, &index); err != nil {
				return err
			}
			data := channel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.Float64T,
			}
			if err := w.Create(ctx, &data); err != nil {
				return err
			}
			channeltestutil.StageIndexFacts(ctx, tx, index.Key(), data.Key())
			return nil
		})).To(Succeed())
		dev := e.create(ctx, opcMake, map[string]any{"endpoint": "localhost:4840"})
		var old v2.ReadConfig
		old.Key = uuid.MustParse("3f0c8d2e-6b1a-4c5e-9d7f-2a4b6c8e0f13")
		old.Device = dev.Key
		old.SampleRate, old.StreamRate = 50, 25
		old.Sampling.Variant = v2.UnarySampling{}
		var entry v2.ReadChannel
		entry.Key = "NS=1;S=TestTimes"
		entry.Name = "Test Times"
		entry.NodeID = "NS=1;S=TestTimes"
		entry.NodeName = "Test Times"
		entry.DataType = telem.TimestampT
		entry.Channel = index.Key()
		entry.IsIndex = true
		old.Channels = []v2.ReadChannel{entry}
		// v0.62.1 stored its records at v2, with these migrations run.
		stored := MustSucceed(gorp.OpenTable(ctx, gorp.TableConfig[
			uuid.UUID,
			*v2.ReadConfig,
		]{
			DB:   e.db,
			Name: config.TableName("opc_read"),
			Migrations: []gorp.Migration{
				v2.ReadMigration,
				gorp.DanglingMigration("v61_dangling_references"),
			},
		}))
		Expect(gorp.NewCreate[uuid.UUID, *v2.ReadConfig]().
			Entry(&old).
			Exec(ctx, e.db)).To(Succeed())
		Expect(stored.Close()).To(Succeed())
		svc := MustOpen(opcua.OpenService(ctx, opcua.ServiceConfig{
			DB:          e.db,
			Status:      e.statuses,
			Secret:      e.secrets,
			Certificate: e.certs,
			Legacy:      e.devices,
			Channel:     e.channels,
			Scale: MustOpen(
				scale.OpenService(ctx, scale.ServiceConfig{DB: e.db}),
			),
		}))
		got := MustSucceed(svc.Read.Read(ctx, e.db, old.Key))
		Expect(got["device"]).To(Equal(device.TypedKey(dev.Key).String()))
		got["device"] = "DEVICE"
		channels, ok := got["channels"].([]any)
		Expect(ok).To(BeTrue())
		Expect(channels).To(HaveLen(1))
		entryOut, ok := channels[0].(map[string]any)
		Expect(ok).To(BeTrue())
		Expect(entryOut["channel"]).To(BeEquivalentTo(index.Key()))
		entryOut["channel"] = 0
		want := MustSucceed(os.ReadFile(indexOnlyFixture))
		Expect(json.Marshal(got)).To(MatchJSON(want))
	})
})
