// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package rack_test

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	modbusserver "github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	tcpserver "github.com/synnaxlabs/synnax/pkg/service/tcp/server"
	udpsocket "github.com/synnaxlabs/synnax/pkg/service/udp/socket"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("CopyOutages", func() {
	var (
		db            *gorp.DB
		stat          *status.Service
		rackSvc       *rack.Service
		servers       *tcpserver.Service
		sockets       *udpsocket.Service
		modbusServers *modbusserver.Service
		r             rack.Rack
		roles         *role.Service
		// frozenNow is the time of the rack clock, or zero for the wall clock.
		frozenNow atomic.Int64
	)
	clock := func() telem.TimeStamp {
		if now := frozenNow.Load(); now != 0 {
			return telem.TimeStamp(now)
		}
		return telem.Now()
	}
	BeforeEach(func(ctx SpecContext) {
		frozenNow.Store(0)
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
		stat = MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		roles = MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: db}))
		rackSvc = MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
			DB:                  db,
			HostKey:             1,
			Status:              stat,
			HealthCheckInterval: 10 * telem.Millisecond,
			Now:                 clock,
			DriverRole: MustSucceed(
				racktestutil.CreateDriverRole(ctx, db, roles),
			),
		}))
		servers = MustOpen(tcpserver.OpenService(ctx, hardware.Config{
			DB:     db,
			Status: stat,
		}))
		modbusServers = MustOpen(modbusserver.OpenService(
			ctx,
			hardware.Config{DB: db, Status: stat},
		))
		sockets = MustOpen(udpsocket.OpenService(ctx, hardware.Config{
			DB:     db,
			Status: stat,
		}))
		r = rack.Rack{Name: "suspect rack"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rackSvc.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
	})

	// outageOf checks that the status of owner holds the outage, and that it keeps the
	// detail field idField that names the owner.
	outageOf := func(
		ctx SpecContext,
		owner resource.ID,
		idField string,
	) func(Gomega) {
		return func(g Gomega) {
			var s status.Status[map[string]any]
			g.Expect(stat.NewRetrieve[map[string]any]().
				Where(status.MatchOwners[map[string]any](owner)).
				Entry(&s).
				Exec(ctx, db)).To(Succeed())
			g.Expect(s.Variant).To(Equal(status.VariantWarning))
			g.Expect(s.Message).To(Equal("Driver not running"))
			g.Expect(s.Details).To(HaveKeyWithValue("rack", BeNumerically("==", r.Key)))
			g.Expect(s.Details).To(HaveKeyWithValue(idField, owner.Key))
		}
	}

	It("Should copy the outage of a rack onto its TCP servers", func(ctx SpecContext) {
		DeferCleanup(rackSvc.CopyOutages(resource.TypeTCPServer))
		s := tcpserver.Server{
			Rack:    r.Key,
			Name:    "PLC",
			Address: net.Endpoint{Host: "10.0.0.5", Port: 502},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return servers.NewWriter(tx).Create(ctx, &s)
		})).To(Succeed())
		StartRun(rackSvc.Run)
		Eventually(outageOf(ctx, tcpserver.ResourceID(s.Key), "server")).
			Should(Succeed())
	})

	It("Should copy the outage of a rack onto its UDP sockets", func(ctx SpecContext) {
		DeferCleanup(rackSvc.CopyOutages(resource.TypeUDPSocket))
		s := udpsocket.Socket{
			Rack:   r.Key,
			Name:   "Telemetry downlink",
			Local:  net.BindAddress{Port: new(uint16(5020))},
			Remote: &net.Endpoint{Host: "10.0.0.5", Port: 6000},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return sockets.NewWriter(tx).Create(ctx, &s)
		})).To(Succeed())
		StartRun(rackSvc.Run)
		Eventually(outageOf(ctx, udpsocket.ResourceID(s.Key), "socket")).
			Should(Succeed())
	})

	It("Should mark a Modbus server as not connected", func(ctx SpecContext) {
		DeferCleanup(rackSvc.CopyOutages(resource.TypeModbusServer))
		s := modbusserver.Server{
			Rack: r.Key,
			Name: "Boiler PLC",
			Connection: modbusserver.Connection{Variant: modbusserver.TCPConnection{
				Timeout: telem.Second,
				Retries: 1,
				Address: net.Address{Host: "boiler"},
				UnitID:  255,
			}},
			RequestPolicy: modbusserver.RequestPolicy{
				MaxReadRegisters:  125,
				MaxWriteRegisters: 123,
				MaxReadBits:       2000,
				MaxWriteBits:      1968,
				MaxGap:            125,
				WriteFunction:     modbusserver.WriteFunctionMultiple,
			},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return modbusServers.NewWriter(tx).Create(ctx, &s)
		})).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return stat.NewWriter(tx).Set(ctx, &status.Status[any]{
				Name:    s.Name,
				Variant: status.VariantSuccess,
				Message: "Connected",
				Time:    telem.Now(),
				Owner:   new(modbusserver.ResourceID(s.Key)),
				Details: map[string]any{
					"rack":      r.Key,
					"server":    s.Key.String(),
					"connected": true,
				},
			})
		})).To(Succeed())
		StartRun(rackSvc.Run)
		Eventually(func(g Gomega) {
			outageOf(ctx, modbusserver.ResourceID(s.Key), "server")(g)
			var st status.Status[map[string]any]
			g.Expect(stat.NewRetrieve[map[string]any]().
				Where(status.MatchOwners[map[string]any](modbusserver.ResourceID(s.Key))).
				Entry(&st).
				Exec(ctx, db)).To(Succeed())
			g.Expect(st.Details).To(HaveKeyWithValue("connected", false))
		}).Should(Succeed())
	})

	It("Should leave the records of a type that it does not copy to", func(
		ctx SpecContext,
	) {
		DeferCleanup(rackSvc.CopyOutages(resource.TypeUDPSocket))
		s := tcpserver.Server{
			Rack:    r.Key,
			Name:    "PLC",
			Address: net.Endpoint{Host: "10.0.0.5", Port: 502},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return servers.NewWriter(tx).Create(ctx, &s)
		})).To(Succeed())
		var before status.Status[any]
		Expect(stat.NewRetrieve[any]().
			Where(status.MatchOwners[any](tcpserver.ResourceID(s.Key))).
			Entry(&before).
			Exec(ctx, db)).To(Succeed())
		StartRun(rackSvc.Run)
		Consistently(func(g Gomega) {
			var after status.Status[any]
			g.Expect(stat.NewRetrieve[any]().
				Where(status.MatchOwners[any](tcpserver.ResourceID(s.Key))).
				Entry(&after).
				Exec(ctx, db)).To(Succeed())
			g.Expect(after.Time).To(Equal(before.Time))
		}).WithTimeout(100 * telem.Millisecond.Duration()).Should(Succeed())
	})
	createServer := func(ctx SpecContext) tcpserver.Server {
		GinkgoHelper()
		s := tcpserver.Server{
			Rack:    r.Key,
			Name:    "PLC",
			Address: net.Endpoint{Host: "10.0.0.5", Port: 502},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return servers.NewWriter(tx).Create(ctx, &s)
		})).To(Succeed())
		return s
	}
	connected := func(s tcpserver.Server, at telem.TimeStamp) *status.Status[any] {
		return &status.Status[any]{
			Name:    s.Name,
			Variant: status.VariantSuccess,
			Message: "Connected",
			Time:    at,
			Owner:   new(tcpserver.ResourceID(s.Key)),
			Details: map[string]any{"rack": r.Key, "server": s.Key.String()},
		}
	}
	retrieveStatus := func(ctx SpecContext, g Gomega, s tcpserver.Server) []status.Status[any] {
		GinkgoHelper()
		var out []status.Status[any]
		g.Expect(stat.NewRetrieve[any]().
			Where(status.MatchOwners[any](tcpserver.ResourceID(s.Key))).
			Entries(&out).
			Exec(ctx, db)).To(Succeed())
		return out
	}

	It("Should keep a status that the Driver reports after the outage", func(
		ctx SpecContext,
	) {
		now := telem.Now().Add(2 * telem.Hour)
		frozenNow.Store(int64(now))
		DeferCleanup(rackSvc.CopyOutages(resource.TypeTCPServer))
		s := createServer(ctx)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return stat.NewWriter(tx).Set(ctx, connected(s, now))
		})).To(Succeed())
		// The report commits in a transaction that blocks the copy, so it lands after
		// the monitor captures the outage and before the copy reads.
		reported := make(chan struct{})
		var once sync.Once
		DeferCleanup(stat.Observe().OnChange(func(
			_ context.Context,
			changes gorp.TxReader[status.Key, *status.Status[any]],
		) {
			for ch := range changes {
				if ch.Value.Owner == nil || *ch.Value.Owner != r.ResourceID() ||
					ch.Value.Message != "Driver not running" {
					continue
				}
				once.Do(func() {
					held := make(chan struct{})
					go func() {
						defer GinkgoRecover()
						defer close(reported)
						tx := db.OpenTx()
						close(held)
						time.Sleep(50 * time.Millisecond)
						Expect(stat.NewWriter(tx).Set(
							ctx,
							connected(s, now.Add(telem.Millisecond)),
						)).To(Succeed())
						Expect(tx.Commit(ctx)).To(Succeed())
						Expect(tx.Close()).To(Succeed())
					}()
					<-held
				})
			}
		}))
		StartRun(rackSvc.Run)
		frozenNow.Store(int64(now.Add(rackSvc.HealthCheckInterval)))
		Eventually(reported).Should(BeClosed())
		Consistently(func(g Gomega) {
			statuses := retrieveStatus(ctx, g, s)
			g.Expect(statuses).To(HaveLen(1))
			g.Expect(statuses[0].Message).To(Equal("Connected"))
		}, 100*time.Millisecond, 5*time.Millisecond).Should(Succeed())
	})

	It("Should give no status to a record that has none", func(ctx SpecContext) {
		DeferCleanup(rackSvc.CopyOutages(resource.TypeTCPServer))
		s := createServer(ctx)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return stat.NewWriter(tx).DeleteOwned(ctx, tcpserver.ResourceID(s.Key))
		})).To(Succeed())
		StartRun(rackSvc.Run)
		Eventually(func(g Gomega) {
			var rs status.Status[any]
			g.Expect(stat.NewRetrieve[any]().
				Where(status.MatchOwners[any](r.ResourceID())).
				Entry(&rs).
				Exec(ctx, db)).To(Succeed())
			g.Expect(rs.Message).To(Equal("Driver not running"))
		}).Should(Succeed())
		Consistently(func(g Gomega) {
			g.Expect(retrieveStatus(ctx, g, s)).To(BeEmpty())
		}, 100*time.Millisecond, 5*time.Millisecond).Should(Succeed())
	})

	It("Should copy the outage onto a status stored before the rack service opened",
		func(ctx SpecContext) {
			s := createServer(ctx)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return stat.NewWriter(tx).Set(ctx, connected(s, telem.Now()))
			})).To(Succeed())
			Expect(rackSvc.Close()).To(Succeed())
			reopened := MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
				DB:                  db,
				HostKey:             1,
				Status:              stat,
				HealthCheckInterval: 10 * telem.Millisecond,
				DriverRole: MustSucceed(
					racktestutil.CreateDriverRole(ctx, db, roles),
				),
			}))
			DeferCleanup(reopened.CopyOutages(resource.TypeTCPServer))
			StartRun(reopened.Run)
			Eventually(outageOf(ctx, tcpserver.ResourceID(s.Key), "server")).
				Should(Succeed())
		},
	)
})
