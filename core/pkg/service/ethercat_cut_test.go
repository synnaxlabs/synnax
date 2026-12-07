// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	policyversions "github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy/versions"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	roleversions "github.com/synnaxlabs/synnax/pkg/service/access/rbac/role/versions"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	v1 "github.com/synnaxlabs/synnax/pkg/service/ethercat/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	deviceversions "github.com/synnaxlabs/synnax/pkg/service/legacy/device/versions"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
)

var _ = Describe("EtherCAT cut", func() {
	var node testutil.Node
	BeforeEach(func(ctx SpecContext) {
		probe := testutil.NewNode(ctx)
		rackKey := MustOpenContext(svctestutil.OpenLayer(ctx, probe)).Rack.EmbeddedKey
		node = testutil.NewNode(ctx)
		markApplied(
			ctx,
			node.DB,
			types.Name[device.Device](),
			lo.Map(
				deviceversions.NewMigrations(deviceversions.MigrationsConfig{}),
				func(m gorp.Migration, _ int) string { return m.Key() },
			)...,
		)
		Expect(gorp.WrapWriter[device.Key, device.Device](node.DB).Set(
			ctx,
			device.Device{
				Key:      "ethercat_slave_1",
				Rack:     rackKey,
				Location: "eth0",
				Make:     "ethercat",
				Model:    "slave",
				Name:     "EL3104",
				Properties: map[string]any{
					"network":  "eth0",
					"position": 0,
					"serial":   1,
					"pdos": map[string]any{
						"inputs":  []any{},
						"outputs": []any{},
					},
				},
			},
		)).To(Succeed())
	})

	It("Should move a legacy slave before the stored configs re-key to it", func(
		ctx SpecContext,
	) {
		var write v1.WriteConfig
		write.Key = uuid.New()
		write.Channels = []v1.WriteChannel{{Variant: v1.AutomaticWriteChannel{
			BaseWriteChannel: v1.BaseWriteChannel{Key: "c", Device: "ethercat_slave_1"},
			PDO:              "Output",
		}}}
		Expect(gorp.WrapWriter[uuid.UUID, v1.WriteConfig](node.DB).Set(ctx, write)).
			To(Succeed())

		layer := MustOpenContext(svctestutil.OpenLayer(ctx, node))

		key := device.TypedKey("ethercat_slave_1")
		var s slave.Slave
		Expect(layer.EtherCAT.Slaves.NewRetrieve().
			Where(slave.MatchKeys(key)).
			Entry(&s).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(s.Name).To(Equal("EL3104"))
		data := MustSucceed(layer.EtherCAT.Write.Read(ctx, node.DB, write.Key))
		channels, ok := data["channels"].([]any)
		Expect(ok).To(BeTrue())
		Expect(channels[0]).To(HaveKeyWithValue("device", key.String()))
	})

	It("Should move the policies on a legacy slave onto the typed slave", func(
		ctx SpecContext,
	) {
		chainKeys := func(chain []gorp.Migration) []string {
			return lo.Map(chain, func(m gorp.Migration, _ int) string {
				return m.Key()
			})
		}
		markApplied(
			ctx,
			node.DB,
			types.Name[role.Role](),
			chainKeys(roleversions.Migrations)...,
		)
		markApplied(
			ctx,
			node.DB,
			types.Name[policy.Policy](),
			chainKeys(policyversions.Migrations)...,
		)
		r := role.Role{Key: uuid.New(), Name: "Operator"}
		Expect(gorp.WrapWriter[role.Key, role.Role](node.DB).Set(ctx, r)).
			To(Succeed())
		one := policy.Policy{
			Key:     uuid.New(),
			Name:    "One slave",
			Role:    r.Key,
			Objects: []resource.ID{device.ResourceID("ethercat_slave_1")},
			Actions: []access.Action{access.ActionRetrieve},
		}
		every := policy.Policy{
			Key:     uuid.New(),
			Name:    "Every device",
			Role:    r.Key,
			Objects: []resource.ID{{Type: resource.TypeDevice}},
			Actions: []access.Action{access.ActionRetrieve},
		}
		Expect(gorp.WrapWriter[policy.Key, policy.Policy](node.DB).Set(
			ctx,
			one,
			every,
		)).To(Succeed())

		layer := MustOpenContext(svctestutil.OpenLayer(ctx, node))

		objects := func(key policy.Key) []resource.ID {
			GinkgoHelper()
			var p policy.Policy
			Expect(layer.RBAC.Policy.NewRetrieve().
				Where(policy.MatchKeys(key)).
				Entry(&p).
				Exec(ctx, node.DB)).To(Succeed())
			return p.Objects
		}
		Expect(objects(one.Key)).To(Equal([]resource.ID{
			slave.ResourceID(device.TypedKey("ethercat_slave_1")),
		}))
		Expect(objects(every.Key)).To(ContainElements(
			resource.ID{Type: resource.TypeDevice},
			resource.ID{Type: resource.TypeEtherCATMaster},
			resource.ID{Type: resource.TypeEtherCATSlave},
		))
	})
})
