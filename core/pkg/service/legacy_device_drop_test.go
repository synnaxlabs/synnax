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
	"context"
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	policyversions "github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy/versions"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	roleversions "github.com/synnaxlabs/synnax/pkg/service/access/rbac/role/versions"
	"github.com/synnaxlabs/synnax/pkg/service/can"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	deviceversions "github.com/synnaxlabs/synnax/pkg/service/legacy/device/versions"
	devicev2 "github.com/synnaxlabs/synnax/pkg/service/legacy/device/versions/v2"
	nidevice "github.com/synnaxlabs/synnax/pkg/service/ni/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	statusversions "github.com/synnaxlabs/synnax/pkg/service/status/versions"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/kv"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// The specs seed the device table as a v0.62 Core stores it.
var _ = Describe("Legacy device drop", func() {
	var (
		node    testutil.Node
		rackKey = func(ctx context.Context) rack.Key {
			probe := testutil.NewNode(ctx)
			return MustOpenContext(svctestutil.OpenLayer(ctx, probe)).Rack.EmbeddedKey
		}
		unknown device.Device
		badNI   device.Device
		knownNI device.Device
		canDev  device.Device
		r       role.Role
		pol     policy.Policy
	)
	chainKeys := func(chain []gorp.Migration) []string {
		return lo.Map(chain, func(m gorp.Migration, _ int) string { return m.Key() })
	}
	tableEmpty := func(ctx context.Context) {
		GinkgoHelper()
		var left []device.Device
		Expect(gorp.NewRetrieve[device.Key, device.Device]().
			Entries(&left).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(left).To(ConsistOf(HaveField("Key", canDev.Key)))
		itr := MustSucceed(node.DB.KV().OpenIterator(
			kv.IterPrefix([]byte("sy_device_quarantine/")),
		))
		Expect(itr.First()).To(BeFalse())
		Expect(itr.Close()).To(Succeed())
	}
	BeforeEach(func(ctx SpecContext) {
		rk := rackKey(ctx)
		node = testutil.NewNode(ctx)
		// A v0.62 Core applied the device chain up to the make and model migration.
		chain := chainKeys(
			deviceversions.NewMigrations(deviceversions.MigrationsConfig{}),
		)
		shipped := slices.Index(chain, devicev2.MakeModelMigration.Key())
		Expect(shipped).To(BeNumerically(">", 0))
		markApplied(ctx, node.DB, types.Name[device.Device](), chain[:shipped+1]...)
		markApplied(
			ctx,
			node.DB,
			types.Name[status.Status[any]](),
			chainKeys(statusversions.Migrations)...,
		)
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
		unknown = device.Device{
			Key:        "acme-1",
			Rack:       rk,
			Location:   "bench",
			Make:       "Acme",
			Model:      "Widget",
			Name:       "Custom",
			Properties: msgpack.EncodedJSON{"anything": 1.0},
		}
		badNI = device.Device{
			Key:        "01BB4F2B",
			Rack:       rk,
			Location:   "Dev2",
			Make:       "NI",
			Model:      "NI 9205",
			Name:       "Broken",
			Properties: msgpack.EncodedJSON{"is_chassis": "not a bool"},
		}
		knownNI = device.Device{
			Key:        "01BB4F2A",
			Rack:       rk,
			Location:   "Dev1",
			Make:       "NI",
			Model:      "NI 9205",
			Name:       "Module",
			Properties: msgpack.EncodedJSON{"resource_name": "Dev1"},
		}
		canDev = device.Device{
			Key:        "can-1",
			Rack:       rk,
			Location:   "can0",
			Make:       can.Make,
			Model:      "SocketCAN",
			Name:       "Bus",
			Properties: msgpack.EncodedJSON{"interface": "can0"},
		}
		Expect(gorp.WrapWriter[device.Key, device.Device](node.DB).Set(
			ctx,
			unknown,
			badNI,
			knownNI,
			canDev,
		)).To(Succeed())
		Expect(gorp.WrapWriter[status.Key, status.Status[any]](node.DB).Set(
			ctx,
			status.Status[any]{
				Key:     uuid.New().String(),
				Name:    unknown.Name,
				Variant: status.VariantSuccess,
				Message: "Connected",
				Owner:   new(device.ResourceID(unknown.Key)),
			},
		)).To(Succeed())
		r = role.Role{Key: uuid.New(), Name: "Operator"}
		Expect(gorp.WrapWriter[role.Key, role.Role](node.DB).Set(ctx, r)).To(Succeed())
		pol = policy.Policy{
			Key:  uuid.New(),
			Name: "Devices",
			Role: r.Key,
			Objects: []resource.ID{
				device.ResourceID(unknown.Key),
				device.ResourceID(canDev.Key),
				{Type: resource.TypeDevice},
			},
			Actions: []access.Action{access.ActionRetrieve},
		}
		Expect(gorp.WrapWriter[policy.Key, policy.Policy](node.DB).Set(ctx, pol)).
			To(Succeed())
	})

	open := func(ctx context.Context) (*service.Layer, *observer.ObservedLogs) {
		GinkgoHelper()
		core, logs := observer.New(zapcore.WarnLevel)
		logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
			ZapLogger: zap.New(core),
		}))
		layer := MustOpenContext(svctestutil.OpenLayer(ctx, node, service.LayerConfig{
			Instrumentation: alamos.New("test", alamos.WithLogger(logger)),
		}))
		return layer, logs
	}

	It("Should drop a device whose make has no typed table, and log it", func(
		ctx SpecContext,
	) {
		_, logs := open(ctx)
		dropped := logs.FilterMessage(
			"dropped a legacy device that has no typed table",
		).All()
		Expect(dropped).To(HaveLen(1))
		Expect(dropped[0].ContextMap()).To(Equal(map[string]any{
			"key":  unknown.Key,
			"name": unknown.Name,
			"make": unknown.Make,
		}))
		tableEmpty(ctx)
	})

	It("Should drop a device whose properties do not decode, and log it", func(
		ctx SpecContext,
	) {
		_, logs := open(ctx)
		Expect(
			logs.FilterField(zap.String("key", badNI.Key)).Len(),
		).To(BeNumerically(">", 0))
		tableEmpty(ctx)
	})

	It("Should keep the device of a known make in its typed table", func(
		ctx SpecContext,
	) {
		layer, _ := open(ctx)
		var d nidevice.Device
		Expect(layer.NI.Devices.NewRetrieve().
			Where(nidevice.MatchKeys(device.TypedKey(knownNI.Key))).
			Entry(&d).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(d.Name).To(Equal(knownNI.Name))
	})

	It("Should keep a CAN device, which has no typed table yet", func(
		ctx SpecContext,
	) {
		layer, logs := open(ctx)
		Expect(logs.FilterField(zap.String("key", canDev.Key)).Len()).To(BeZero())
		var d device.Device
		Expect(layer.Device.NewRetrieve().
			Where(device.MatchKeys(canDev.Key)).
			Entry(&d).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(d.Name).To(Equal(canDev.Name))
	})

	It("Should delete the status of a dropped device", func(ctx SpecContext) {
		layer, _ := open(ctx)
		var owned []status.Status[any]
		Expect(layer.Status.NewRetrieve[any]().
			Where(status.MatchOwners[any](device.ResourceID(unknown.Key))).
			Entries(&owned).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(owned).To(BeEmpty())
	})

	It("Should remove the policy objects of a dropped device", func(ctx SpecContext) {
		layer, _ := open(ctx)
		var p policy.Policy
		Expect(layer.RBAC.Policy.NewRetrieve().
			Where(policy.MatchKeys(pol.Key)).
			Entry(&p).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(p.Objects).ToNot(ContainElement(device.ResourceID(unknown.Key)))
		Expect(p.Objects).To(ContainElement(device.ResourceID(canDev.Key)))
		Expect(p.Objects).To(ContainElement(resource.ID{Type: resource.TypeDevice}))
	})

	It("Should do nothing on a second start", func(ctx SpecContext) {
		layer, _ := open(ctx)
		Expect(layer.Close(ctx)).To(Succeed())
		_, logs := open(ctx)
		Expect(logs.FilterMessage(
			"dropped a legacy device that has no typed table",
		).Len()).To(BeZero())
		tableEmpty(ctx)
	})
})
