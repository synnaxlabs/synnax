// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package device_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	labjack "github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("PolicyMigration", func() {
	var (
		policies *policy.Service
		roleKey  role.Key
		run      func(ctx SpecContext)
		create   func(ctx SpecContext, objects ...resource.ID) policy.Policy
		objects  func(ctx SpecContext, p policy.Policy) []resource.ID
		typed    resource.ID
		raw      uuid.UUID
		rawTyped resource.ID
		pdb      *gorp.DB
	)
	BeforeEach(func(ctx SpecContext) {
		pdb = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(pdb.Run)
		MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: pdb}))
		stat := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: pdb}))
		roles := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: pdb}))
		racks := MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
			DB:         pdb,
			HostKey:    1,
			Status:     stat,
			DriverRole: MustSucceed(racktestutil.CreateDriverRole(ctx, pdb, roles)),
		}))
		devices := MustOpen(labjack.OpenService(ctx, hardware.Config{
			DB:     pdb,
			Status: stat,
		}))
		policies = MustOpen(policy.OpenService(ctx, policy.ServiceConfig{
			DB:   pdb,
			Role: roles,
		}))
		resources := MustSucceed(resource.NewService(resource.ServiceConfig{
			Providers: map[resource.Type]resource.Provider{
				resource.TypeLabjackDevice: devices.Resources(),
			},
		}))
		r := role.Role{Name: "Operator"}
		Expect(pdb.WithTx(ctx, func(tx gorp.Tx) error {
			return roles.NewWriter(tx, true).Create(ctx, &r)
		})).To(Succeed())
		roleKey = r.Key
		d := labjack.Device{
			Key:        device.TypedKey("LJ-1"),
			Rack:       racks.EmbeddedKey,
			Name:       "T7",
			Serial:     470010001,
			Connection: labjack.ConnectionUSB,
			Model:      labjack.ModelT7,
			Ports:      labjack.Ports{Variant: labjack.T7Ports{}},
		}
		Expect(pdb.WithTx(ctx, func(tx gorp.Tx) error {
			return devices.NewWriter(tx).Create(ctx, &d)
		})).To(Succeed())
		typed = labjack.ResourceID(d.Key)
		raw = uuid.New()
		rawDevice := labjack.Device{
			Key:        raw,
			Rack:       racks.EmbeddedKey,
			Name:       "T4",
			Serial:     440010001,
			Connection: labjack.ConnectionUSB,
			Model:      labjack.ModelT7,
			Ports:      labjack.Ports{Variant: labjack.T7Ports{}},
		}
		Expect(pdb.WithTx(ctx, func(tx gorp.Tx) error {
			return devices.NewWriter(tx).Create(ctx, &rawDevice)
		})).To(Succeed())
		rawTyped = labjack.ResourceID(raw)
		run = func(ctx SpecContext) {
			GinkgoHelper()
			Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
				DB:        pdb,
				Namespace: "policy_spec",
				Migrations: []gorp.Migration{device.PolicyMigration(
					policies,
					resources,
					[]resource.Type{resource.TypeLabjackDevice},
				)},
			})).To(Succeed())
		}
		create = func(ctx SpecContext, objects ...resource.ID) policy.Policy {
			GinkgoHelper()
			p := policy.Policy{
				Name:    "Devices",
				Objects: objects,
				Actions: []access.Action{access.ActionRetrieve},
				Role:    roleKey,
			}
			Expect(pdb.WithTx(ctx, func(tx gorp.Tx) error {
				return policies.NewWriter(tx, true).Create(ctx, &p)
			})).To(Succeed())
			return p
		}
		objects = func(ctx SpecContext, p policy.Policy) []resource.ID {
			GinkgoHelper()
			var got policy.Policy
			Expect(policies.NewRetrieve().
				Where(policy.MatchKeys(p.Key)).
				Entry(&got).
				Exec(ctx, pdb)).To(Succeed())
			return got.Objects
		}
	})

	It("Should point an object at the typed device of its legacy key", func(
		ctx SpecContext,
	) {
		p := create(ctx, resource.ID{Type: resource.TypeDevice, Key: "LJ-1"})
		run(ctx)
		Expect(objects(ctx, p)).To(Equal([]resource.ID{typed}))
	})

	It("Should point an object at the typed device under its own UUID key", func(
		ctx SpecContext,
	) {
		p := create(ctx, resource.ID{Type: resource.TypeDevice, Key: raw.String()})
		run(ctx)
		Expect(objects(ctx, p)).To(Equal([]resource.ID{rawTyped}))
	})

	It("Should keep an object with no typed device", func(ctx SpecContext) {
		legacy := resource.ID{Type: resource.TypeDevice, Key: "LJ-2"}
		p := create(ctx, legacy)
		run(ctx)
		Expect(objects(ctx, p)).To(Equal([]resource.ID{legacy}))
	})

	It("Should add every typed type to a policy on all devices", func(
		ctx SpecContext,
	) {
		all := resource.ID{Type: resource.TypeDevice}
		ni := resource.ID{Type: resource.TypeNIDevice}
		p := create(ctx, all, ni)
		run(ctx)
		Expect(objects(ctx, p)).To(Equal([]resource.ID{
			all,
			{Type: resource.TypeLabjackDevice},
			ni,
		}))
	})

	It("Should not change a policy with no device objects", func(ctx SpecContext) {
		rackID := resource.ID{Type: resource.TypeRack}
		p := create(ctx, rackID)
		run(ctx)
		Expect(objects(ctx, p)).To(Equal([]resource.ID{rackID}))
	})
})
