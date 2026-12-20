// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package slave_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/content"
	"github.com/synnaxlabs/x/search"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	var (
		svc     *slave.Service
		stat    *status.Service
		rackSvc *rack.Service
		tx      gorp.Tx
		m       master.Master
	)
	BeforeEach(func(ctx SpecContext) {
		channeltestutil.OpenGroups(ctx, db)
		MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
		stat = MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		roleSvc := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: db}))
		rackSvc = MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
			DB:         db,
			HostKey:    1,
			Status:     stat,
			DriverRole: MustSucceed(racktestutil.CreateDriverRole(ctx, db, roleSvc)),
		}))
		MustOpen(master.OpenService(ctx, master.ServiceConfig{
			DB:     db,
			Status: stat,
		}))
		svc = MustOpen(slave.OpenService(ctx, slave.ServiceConfig{
			DB:     db,
			Status: stat,
		}))
		tx = DeferClose(db.OpenTx())
		m = master.Master{
			Key:       uuid.New(),
			Rack:      rackSvc.EmbeddedKey,
			Name:      "EtherCAT eth0",
			Interface: "eth0",
		}
		Expect(gorp.NewCreate[master.Key, *master.Master]().Entry(&m).Exec(ctx, tx)).
			To(Succeed())
	})

	create := func(ctx context.Context, serial uint64) slave.Slave {
		GinkgoHelper()
		s := slave.Slave{
			Key:         uuid.New(),
			Rack:        m.Rack,
			Name:        "EL3102",
			Serial:      serial,
			VendorID:    2,
			ProductCode: 0x0C1E3052,
			Master:      m.Key,
		}
		Expect(gorp.NewCreate[slave.Key, *slave.Slave]().Entry(&s).Exec(ctx, tx)).
			To(Succeed())
		return s
	}

	Describe("Hash", func() {
		hash := func(ctx context.Context, key slave.Key) string {
			GinkgoHelper()
			h := content.NewHash()
			MustSucceed(svc.Hash(ctx, tx, &h, key))
			return h.Sum()
		}
		apply := func(ctx context.Context, key slave.Key, path string, value any) {
			GinkgoHelper()
			Expect(svc.NewWriter(tx).Apply(ctx, key, slave.NewSetAction(
				slave.SetPayload{Path: []string{path}, Value: value},
			))).To(Succeed())
		}
		// settings returns the settings of a slave with one input, whose one entry has
		// a
		// calibration with divisor, and whose one setting holds value.
		settings := func(divisor, value float64) slave.Settings {
			return slave.Settings{Channels: []slave.CatalogInput{{
				Entries: []slave.CatalogEntry{{
					Address: slave.Address{Index: 0x6000, SubIndex: 0x11},
					Calibration: &slave.Calibration{
						DataType:       telem.Float32T,
						Index:          0x8000,
						GainSubIndex:   1,
						OffsetSubIndex: 2,
						Divisor:        divisor,
					},
				}},
				Settings: []slave.Setting{{
					Address:  slave.Address{Index: 0x8000, SubIndex: 0x15},
					Name:     "Filter",
					DataType: telem.Uint16T,
					Value:    &value,
				}},
			}}}
		}

		It("Should read the slave table", func() {
			Expect(slave.HashedTables()).To(ConsistOf("ethercat_slave"))
		})

		It("Should return the slave", func(ctx SpecContext) {
			s := create(ctx, 1001)
			h := content.NewHash()
			got := MustSucceed(svc.Hash(ctx, tx, &h, s.Key))
			Expect(got.Name).To(Equal(s.Name))
			Expect(got.Serial).To(Equal(s.Serial))
			Expect(got.Master).To(Equal(m.Key))
		})

		DescribeTable(
			"Should change with an edit that a task reads",
			func(ctx SpecContext, path string, value any) {
				s := create(ctx, 1001)
				apply(ctx, s.Key, "settings", settings(1, 5))
				before := hash(ctx, s.Key)
				apply(ctx, s.Key, path, value)
				Expect(hash(ctx, s.Key)).ToNot(Equal(before))
			},
			Entry("serial", "serial", 1002),
			Entry("vendor ID", "vendor_id", 3),
			Entry("product code", "product_code", 1),
			Entry("revision", "revision", 7),
			Entry("PDO entries", "pdos", slave.PDOs{Inputs: []slave.InputEntry{{
				PDOEntry: slave.PDOEntry{
					Name:      "Value",
					Index:     0x6000,
					SubIndex:  0x11,
					BitLength: 16,
					DataType:  telem.Int16T,
				},
				PDOIndex: 0x1A00,
			}}}),
			Entry("calibration", "settings", settings(2, 5)),
		)

		DescribeTable(
			"Should not change with an edit that no task reads when it is configured",
			func(ctx SpecContext, path string, value any) {
				s := create(ctx, 1001)
				apply(ctx, s.Key, "settings", settings(1, 5))
				before := hash(ctx, s.Key)
				apply(ctx, s.Key, path, value)
				Expect(hash(ctx, s.Key)).To(Equal(before))
			},
			Entry("name", "name", "Renamed"),
			Entry("identifier", "identifier", "el"),
			Entry("disabled flag", "disabled", true),
			Entry("value of a setting", "settings", settings(1, 6)),
		)

		It("Should hash every missing slave alike and return no slave", func(
			ctx SpecContext,
		) {
			s := create(ctx, 1001)
			missing := hash(ctx, uuid.New())
			Expect(missing).To(Equal(hash(ctx, uuid.New())))
			Expect(missing).ToNot(Equal(hash(ctx, s.Key)))
			h := content.NewHash()
			Expect(svc.Hash(ctx, tx, &h, uuid.New())).To(BeZero())
		})
	})

	Describe("Idempotency", func() {
		It("Should record the keys of a create in the index", func(ctx SpecContext) {
			rec := gorp.IdempotencyRecord[slave.Key]{
				Keys: []slave.Key{uuid.New()},
				Hash: []byte{1},
			}
			Expect(svc.Idempotency().Set(ctx, tx, "user", "a", rec)).To(Succeed())
			Expect(svc.Idempotency().Get(tx, "user", "a")).To(Equal(rec))
		})
	})

	Describe("OpenService", func() {
		It("Should reject a config missing the DB", func(ctx SpecContext) {
			Expect(slave.OpenService(ctx, slave.ServiceConfig{})).Error().
				To(MatchError(ContainSubstring("db: must be non-nil")))
		})

		It("Should reject a config missing the status service", func(ctx SpecContext) {
			Expect(slave.OpenService(ctx, slave.ServiceConfig{DB: db})).Error().
				To(MatchError(ContainSubstring("status: must be non-nil")))
		})

		It("Should let a later config override an earlier one", func() {
			cfg := slave.ServiceConfig{
				DB: db,
			}.Override(
				slave.ServiceConfig{Status: stat},
			)
			Expect(cfg.DB).To(BeIdenticalTo(db))
			Expect(cfg.Status).To(BeIdenticalTo(stat))
			Expect(cfg.Validate()).To(Succeed())
		})
	})

	Describe("Retrieve", func() {
		It("Should match slaves by serial", func(ctx SpecContext) {
			s := create(ctx, 1001)
			create(ctx, 1002)
			var got []slave.Slave
			Expect(svc.NewRetrieve().
				Where(slave.MatchSerials(1001)).
				Entries(&got).
				Exec(ctx, tx)).To(Succeed())
			Expect(got).To(HaveLen(1))
			Expect(got[0].Key).To(Equal(s.Key))
		})

		It("Should store and match a serial wider than 32 bits", func(ctx SpecContext) {
			const wide = 1<<40 + 1
			s := create(ctx, wide)
			create(ctx, 1)
			var got []slave.Slave
			Expect(svc.NewRetrieve().
				Where(slave.MatchSerials(wide)).
				Entries(&got).
				Exec(ctx, tx)).To(Succeed())
			Expect(got).To(HaveLen(1))
			Expect(got[0].Key).To(Equal(s.Key))
			Expect(got[0].Serial).To(Equal(uint64(wide)))
		})

		It("Should match the slaves of a master", func(ctx SpecContext) {
			s := create(ctx, 1003)
			var got []slave.Slave
			Expect(svc.NewRetrieve().
				Where(slave.MatchMasters(m.Key)).
				Entries(&got).
				Exec(ctx, tx)).To(Succeed())
			Expect(got).To(ConsistOf(HaveField("Key", s.Key)))
		})
	})

	Describe("Rack", func() {
		It("Should refuse to delete a rack that holds a slave", func(ctx SpecContext) {
			r := rack.Rack{Name: "Bench"}
			Expect(rackSvc.NewWriter(tx).Create(ctx, &r)).To(Succeed())
			s := create(ctx, 1007)
			s.Rack = r.Key
			Expect(gorp.NewCreate[slave.Key, *slave.Slave]().Entry(&s).Exec(ctx, tx)).
				To(Succeed())
			Expect(rackSvc.NewWriter(tx).Delete(ctx, nil, r.Key)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("because ethercat_slave")),
			))
		})
	})

	It("Should name slaves by their key and resource type", func() {
		key := uuid.New()
		Expect(slave.ResourceID(key)).To(Equal(resource.ID{
			Type: resource.TypeEtherCATSlave,
			Key:  key.String(),
		}))
	})

	Describe("Resources", func() {
		It("Should name each slave by its name", func(ctx SpecContext) {
			s := create(ctx, 1005)
			Expect(svc.Resources().Retrieve(ctx, tx, []resource.ID{s.ResourceID()})).
				To(Equal([]resource.Resource{{ID: s.ResourceID(), Name: s.Name}}))
		})

		It("Should reject a key that is not a UUID", func(ctx SpecContext) {
			Expect(svc.Resources().Retrieve(ctx, tx, []resource.ID{{
				Type: resource.TypeEtherCATSlave,
				Key:  "not-a-uuid",
			}})).Error().To(MatchError(validate.ErrValidation))
		})

		It("Should find a slave by its name", func(ctx SpecContext) {
			s := create(ctx, 1006)
			res := MustSucceed(svc.Resources().Search(
				ctx,
				tx,
				search.Query[resource.ID]{Term: s.Name, Limit: 10},
			))
			Expect(res.Keys).To(ContainElement(s.ResourceID()))
		})
	})
})
