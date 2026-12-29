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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/encoding/orc"
	. "github.com/synnaxlabs/x/testutil"
)

// user is a record that holds the key of a slave, as a task does.
type user struct {
	Key   string
	Slave slave.Key
}

func (u user) GorpKey() string { return u.Key }

func (u user) EncodeOrc(w *orc.Writer) error {
	w.String(u.Key)
	w.Write(u.Slave[:])
	return nil
}

func (u *user) DecodeOrc(r *orc.Reader) (err error) {
	if u.Key, err = r.String(); err != nil {
		return err
	}
	_, err = r.Read(u.Slave[:])
	return err
}

// openUsers opens a table of users whose reference refuses the delete of the slave that
// a user holds.
func openUsers(ctx context.Context, db *gorp.DB) *gorp.Table[string, *user] {
	GinkgoHelper()
	return MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *user]{
		DB:   db,
		Name: "slave_user",
		References: []gorp.Reference[string, *user]{gorp.NewKeyReference(
			gorp.KeyReferenceConfig[string, *user, slave.Key]{
				Name:     "slave",
				Table:    "ethercat_slave",
				OnDelete: gorp.Restrict,
				Kind:     gorp.Use,
				Targets:  func(u *user) []slave.Key { return []slave.Key{u.Slave} },
			},
		)},
	}))
}

var _ = Describe("Uses", func() {
	var (
		svc   *slave.Service
		users *gorp.Table[string, *user]
		tx    gorp.Tx
		s     slave.Slave
	)
	BeforeEach(func(ctx SpecContext) {
		env := racktestutil.OpenServicesOn(ctx, db, node.Identity.HostKey)
		cfg := hardware.Config{DB: db, Status: env.Status}
		masters := MustOpen(master.OpenService(ctx, cfg))
		svc = MustOpen(slave.OpenService(ctx, cfg))
		users = openUsers(ctx, db)
		tx = DeferClose(db.OpenTx())
		m := master.Master{
			Rack:      env.Rack.EmbeddedKey,
			Name:      "EtherCAT eth0",
			Interface: "eth0",
		}
		Expect(masters.NewWriter(tx).Create(ctx, &m)).To(Succeed())
		s = slave.Slave{
			Rack:        m.Rack,
			Master:      m.Key,
			Name:        "EL3102",
			Serial:      1001,
			VendorID:    2,
			ProductCode: 3102,
		}
		Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
	})

	It("Should return no records for an unused slave", func(ctx SpecContext) {
		Expect(svc.Uses(ctx, tx, s.Key)).To(BeEmpty())
	})

	It("Should return each record that uses the slave", func(ctx SpecContext) {
		Expect(users.NewCreate().Entries(&[]*user{
			{Key: "a", Slave: s.Key},
			{Key: "b", Slave: s.Key},
		}).Exec(ctx, tx)).To(Succeed())
		Expect(svc.Uses(ctx, tx, s.Key)).To(ConsistOf(
			resource.ID{Type: "slave_user", Key: "a"},
			resource.ID{Type: "slave_user", Key: "b"},
		))
	})
})
