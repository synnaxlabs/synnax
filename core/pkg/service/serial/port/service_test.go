// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package port_test

import (
	"context"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/serial/port"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/content"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	var (
		env     *racktestutil.Services
		svc     *port.Service
		tx      gorp.Tx
		rackKey rack.Key
	)
	BeforeEach(func(ctx SpecContext) {
		env = racktestutil.OpenServices(ctx)
		rackKey = env.Rack.EmbeddedKey
		svc = MustOpen(port.OpenService(ctx, hardware.Config{
			DB:     env.DB,
			Status: env.Status,
		}))
		MustOpen(project.OpenService(ctx, project.ServiceConfig{DB: env.DB}))
		tx = DeferClose(env.DB.OpenTx())
	})

	newPort := func() port.Port {
		return port.Port{
			Rack: rackKey,
			Name: "GPS receiver " + uuid.New().String(),
			Path: "/dev/ttyUSB0",
			Line: port.Line{
				BaudRate:    9600,
				DataBits:    8,
				Parity:      port.ParityNone,
				StopBits:    port.StopBitsOne,
				FlowControl: port.FlowControlNone,
			},
		}
	}
	create := func(ctx context.Context) port.Port {
		GinkgoHelper()
		s := newPort()
		Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
		return s
	}
	retrieve := func(ctx context.Context, key port.Key) port.Port {
		GinkgoHelper()
		var s port.Port
		Expect(svc.NewRetrieve().
			Where(port.MatchKeys(key)).
			Entry(&s).
			Exec(ctx, tx)).To(Succeed())
		return s
	}
	retrieveStatus := func(ctx context.Context, key port.Key) (port.Status, error) {
		var s port.Status
		err := env.Status.NewRetrieve[port.StatusDetails]().
			Where(status.MatchOwners[port.StatusDetails](port.ResourceID(key))).
			Entry(&s).
			Exec(ctx, tx)
		return s, err
	}
	set := func(path []string, value any) port.Action {
		return port.NewSetAction(port.SetPayload{Path: path, Value: value})
	}

	svctestutil.DescribeHandles(func(
		_ SpecContext,
	) svctestutil.Handles[port.Key, *port.Port] {
		return svctestutil.Handles[port.Key, *port.Port]{
			Tx: tx,
			New: func(name string, h handle.Handle) *port.Port {
				r := newPort()
				r.Key, r.Name, r.Handle = uuid.New(), name, h
				return &r
			},
			Handle: func(r *port.Port) handle.Handle { return r.Handle },
			Create: func(ctx context.Context, r *port.Port, rename bool) error {
				return svc.NewWriter(tx).WithRenameIfTaken(rename).Create(ctx, r)
			},
			Set: func(
				ctx context.Context,
				key port.Key,
				field string,
				value any,
			) error {
				return svc.NewWriter(tx).Apply(ctx, key, port.NewSetAction(
					port.SetPayload{Path: []string{field}, Value: value},
				))
			},
			Matched: func(
				ctx context.Context,
				where filter.String,
			) ([]*port.Port, error) {
				match, err := port.MatchWhere(port.Where{Handle: &where})
				if err != nil {
					return nil, err
				}
				var es []port.Port
				err = svc.NewRetrieve().Where(match).Entries(&es).Exec(ctx, tx)
				return lo.ToSlicePtr(es), err
			},
			FillHandles: svc.FillHandles,
		}
	})

	Describe("Idempotency", func() {
		It("Should record the keys of a create in the index", func(ctx SpecContext) {
			rec := gorp.IdempotencyRecord[port.Key]{
				Keys: []port.Key{uuid.New()},
				Hash: []byte{1},
			}
			Expect(svc.Idempotency().Set(ctx, tx, "user", "a", rec)).To(Succeed())
			Expect(svc.Idempotency().Get(tx, "user", "a")).To(Equal(rec))
		})
	})

	Describe("OpenService", func() {
		DescribeTable("Should reject a config missing a required field",
			func(ctx SpecContext, field string, unset func(*hardware.Config)) {
				cfg := hardware.Config{DB: env.DB, Status: env.Status}
				unset(&cfg)
				Expect(port.OpenService(ctx, cfg)).Error().
					To(MatchError(ContainSubstring(field + ": must be non-nil")))
			},
			Entry("db", "db", func(c *hardware.Config) { c.DB = nil }),
			Entry("status", "status", func(c *hardware.Config) { c.Status = nil }),
		)

		It("Should let a later config override an earlier one", func() {
			cfg := hardware.Config{
				DB: env.DB,
			}.Override(
				hardware.Config{Status: env.Status},
			)
			Expect(cfg.DB).To(BeIdenticalTo(env.DB))
			Expect(cfg.Status).To(BeIdenticalTo(env.Status))
			Expect(cfg.Validate()).To(Succeed())
		})
	})

	Describe("Create", func() {
		It("Should mint a key, store the port, and write a pending status", func(
			ctx SpecContext,
		) {
			s := create(ctx)
			Expect(s.Key).ToNot(Equal(uuid.Nil()))
			Expect(retrieve(ctx, s.Key)).To(Equal(s))
			st := MustSucceed(retrieveStatus(ctx, s.Key))
			Expect(st.Name).To(Equal(s.Name))
			Expect(st.Variant).To(Equal(status.VariantInfo))
			Expect(st.Message).To(Equal("Waiting for the Driver"))
			Expect(st.Details).
				To(Equal(port.StatusDetails{Rack: rackKey, Port: s.Key}))
		})

		It("Should refuse an empty path", func(ctx SpecContext) {
			s := newPort()
			s.Path = ""
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("path")),
			))
		})

		It("Should refuse a port on a rack that does not exist", func(
			ctx SpecContext,
		) {
			s := newPort()
			s.Rack = rack.NewKey(1, 999)
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("does not exist")),
			))
		})

		It("Should refuse a key that another port holds", func(ctx SpecContext) {
			s := create(ctx)
			again := newPort()
			again.Key = s.Key
			again.Name = "Other"
			Expect(svc.NewWriter(tx).Create(ctx, &again)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("already exists")),
			))
			Expect(retrieve(ctx, s.Key).Name).To(Equal(s.Name))
		})
	})

	Describe("Apply", func() {
		It("Should do nothing for an empty action list", func(ctx SpecContext) {
			Expect(svc.NewWriter(tx).Apply(ctx, uuid.New())).To(Succeed())
		})

		It("Should set the baud rate and keep the other line settings", func(
			ctx SpecContext,
		) {
			s := create(ctx)
			Expect(svc.NewWriter(tx).
				Apply(ctx, s.Key, set([]string{"line", "baud_rate"}, 115200))).
				To(Succeed())
			Expect(retrieve(ctx, s.Key).Line.BaudRate).To(Equal(uint32(115200)))
			Expect(retrieve(ctx, s.Key).Line.Parity).To(Equal(port.ParityNone))
		})

		It("Should rename the status with the port", func(ctx SpecContext) {
			s := create(ctx)
			Expect(svc.NewWriter(tx).
				Apply(ctx, s.Key, set([]string{"name"}, "Compass"))).
				To(Succeed())
			Expect(MustSucceed(retrieveStatus(ctx, s.Key)).Name).To(Equal("Compass"))
		})

		It("Should move the status with the port to another rack", func(
			ctx SpecContext,
		) {
			s := create(ctx)
			other := rack.Rack{Name: "Other"}
			Expect(env.Rack.NewWriter(tx).Create(ctx, &other)).To(Succeed())
			Expect(svc.NewWriter(tx).
				Apply(ctx, s.Key, set([]string{"rack"}, other.Key))).
				To(Succeed())
			Expect(MustSucceed(retrieveStatus(ctx, s.Key)).Details.Rack).
				To(Equal(other.Key))
		})

		It("Should refuse more than 8 data bits", func(ctx SpecContext) {
			s := create(ctx)
			Expect(svc.NewWriter(tx).
				Apply(ctx, s.Key, set([]string{"line", "data_bits"}, 9))).
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("data_bits")),
				))
			Expect(retrieve(ctx, s.Key).Line.DataBits).To(Equal(uint8(8)))
		})

		It("Should refuse a create action", func(ctx SpecContext) {
			s := create(ctx)
			Expect(svc.NewWriter(tx).Apply(ctx, s.Key, port.NewCreateAction(
				port.CreatePayload{Port: s},
			))).To(MatchError(validate.ErrValidation))
		})

		It("Should return not found for a missing port", func(ctx SpecContext) {
			Expect(svc.NewWriter(tx).
				Apply(ctx, uuid.New(), set([]string{"name"}, "Compass"))).
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Hash", func() {
		hash := func(ctx context.Context, key *port.Key) string {
			GinkgoHelper()
			h := content.NewHash()
			Expect(svc.Hash(ctx, tx, &h, key)).To(Succeed())
			return h.Sum()
		}
		apply := func(ctx context.Context, key port.Key, a port.Action) {
			GinkgoHelper()
			Expect(svc.NewWriter(tx).Apply(ctx, key, a)).To(Succeed())
		}

		It("Should read the port table", func() {
			Expect(port.HashedTables()).To(ConsistOf("serial_port"))
		})

		DescribeTable(
			"Should change with an edit to the connection",
			func(ctx SpecContext, a port.Action) {
				s := create(ctx)
				before := hash(ctx, &s.Key)
				apply(ctx, s.Key, a)
				Expect(hash(ctx, &s.Key)).ToNot(Equal(before))
			},
			Entry("path", set([]string{"path"}, "/dev/ttyUSB1")),
			Entry("baud rate", set([]string{"line", "baud_rate"}, 115200)),
			Entry("data bits", set([]string{"line", "data_bits"}, 7)),
			Entry("parity", set([]string{"line", "parity"}, port.ParityEven)),
			Entry("stop bits", set([]string{"line", "stop_bits"}, port.StopBitsTwo)),
			Entry(
				"flow control",
				set([]string{"line", "flow_control"}, port.FlowControlHardware),
			),
		)

		DescribeTable(
			"Should not change with an edit that leaves the connection",
			func(ctx SpecContext, a port.Action) {
				s := create(ctx)
				before := hash(ctx, &s.Key)
				apply(ctx, s.Key, a)
				Expect(hash(ctx, &s.Key)).To(Equal(before))
			},
			Entry("a rename", set([]string{"name"}, "Renamed")),
			Entry("a new handle", set([]string{"handle"}, "renamed")),
		)

		It("Should not change when the port moves to a group", func(ctx SpecContext) {
			s := create(ctx)
			before := hash(ctx, &s.Key)
			g := group.Group{
				Key:    uuid.New(),
				Name:   "Pumps",
				Parent: new(s.Rack.ResourceID()),
				Scope:  resource.TypeDevice,
			}
			Expect(gorp.NewCreate[group.Key, *group.Group]().
				Entry(&g).
				Exec(ctx, tx)).To(Succeed())
			apply(ctx, s.Key, set([]string{"group"}, g.Key))
			Expect(hash(ctx, &s.Key)).To(Equal(before))
		})

		It("Should not change when the port moves to a project", func(ctx SpecContext) {
			s := create(ctx)
			before := hash(ctx, &s.Key)
			p := project.Project{Key: uuid.New(), Name: "Plant"}
			Expect(gorp.NewCreate[project.Key, *project.Project]().
				Entry(&p).
				Exec(ctx, tx)).To(Succeed())
			apply(ctx, s.Key, set([]string{"project"}, p.Key))
			Expect(hash(ctx, &s.Key)).To(Equal(before))
		})

		It("Should hash no port and a missing port alike", func(ctx SpecContext) {
			s := create(ctx)
			missing := hash(ctx, new(uuid.New()))
			Expect(missing).To(Equal(hash(ctx, nil)))
			Expect(missing).ToNot(Equal(hash(ctx, &s.Key)))
		})
	})

	Describe("Delete", func() {
		It("Should remove the port and its status", func(ctx SpecContext) {
			s := create(ctx)
			Expect(svc.NewWriter(tx).Delete(ctx, s.Key)).To(Succeed())
			Expect(svc.NewRetrieve().
				Where(port.MatchKeys(s.Key)).
				Exists(ctx, tx)).To(BeFalse())
			Expect(retrieveStatus(ctx, s.Key)).Error().
				To(MatchError(query.ErrNotFound))
		})

		It("Should keep a rack that holds a port from deletion", func(
			ctx SpecContext,
		) {
			other := rack.Rack{Name: "Other"}
			Expect(env.Rack.NewWriter(tx).Create(ctx, &other)).To(Succeed())
			s := newPort()
			s.Rack = other.Key
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
			Expect(env.Rack.NewWriter(tx).Delete(ctx, nil, other.Key)).
				To(MatchError(ContainSubstring("serial_port")))
		})

		It("Should succeed for a missing port", func(ctx SpecContext) {
			Expect(svc.NewWriter(tx).Delete(ctx, uuid.New())).To(Succeed())
		})
	})

	Describe("Resources", func() {
		It("Should name each port by its name", func(ctx SpecContext) {
			s := create(ctx)
			Expect(svc.Resources().Retrieve(ctx, tx, []resource.ID{s.ResourceID()})).
				To(Equal([]resource.Resource{{ID: s.ResourceID(), Name: s.Name}}))
		})

		It("Should reject a key that is not a UUID", func(ctx SpecContext) {
			Expect(svc.Resources().Retrieve(ctx, tx, []resource.ID{{
				Type: resource.TypeSerialPort,
				Key:  "not-a-uuid",
			}})).Error().To(MatchError(validate.ErrValidation))
		})
	})

	Describe("OrderBy", func() {
		var (
			breaker port.Port
			prefix  string
		)
		BeforeEach(func(ctx SpecContext) {
			prefix = uuid.New().String()
			var created []port.Key
			// A sorted walk reads committed entries, so the ports commit. The spec's
			// transaction holds the write lock, so it closes first.
			Expect(tx.Close()).To(Succeed())
			Expect(env.DB.WithTx(ctx, func(tx gorp.Tx) error {
				for _, name := range []string{"Valve", "amber", "Breaker"} {
					p := newPort()
					p.Name = prefix + name
					if err := svc.NewWriter(tx).Create(ctx, &p); err != nil {
						return err
					}
					created = append(created, p.Key)
					breaker = p
				}
				return nil
			})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(env.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Delete(ctx, created...)
				})).To(Succeed())
			})
		})
		names := func(ctx SpecContext, o port.Order) []string {
			GinkgoHelper()
			var res []port.Port
			Expect(svc.NewRetrieve().OrderBy(o).Entries(&res).Exec(ctx, env.DB)).
				To(Succeed())
			return lo.FilterMap(res, func(p port.Port, _ int) (string, bool) {
				return strings.CutPrefix(p.Name, prefix)
			})
		}
		svctestutil.DescribeNameOrder(
			"ports",
			port.OrderByName,
			func(dir gorp.Direction) port.Order {
				return port.OrderByNameAfter(dir, breaker.Name, breaker.Key)
			},
			names,
		)
	})

	racktestutil.DescribeGroups(
		"port",
		func() racktestutil.Groups[port.Key, port.Action] {
			return racktestutil.Groups[port.Key, port.Action]{
				Tx:    tx,
				Racks: env.Rack,
				Create: func(
					ctx context.Context,
					g *group.Key,
				) (port.Key, rack.Key, error) {
					e := newPort()
					e.Group = g
					if err := svc.NewWriter(tx).Create(ctx, &e); err != nil {
						return uuid.Nil(), 0, err
					}
					return e.Key, e.Rack, nil
				},
				Apply: svc.NewWriter(tx).Apply,
				Set: func(path string, value any) port.Action {
					return port.NewSetAction(
						port.SetPayload{Path: []string{path}, Value: value},
					)
				},
				Group: func(ctx context.Context, key port.Key) *group.Key {
					return retrieve(ctx, key).Group
				},
			}
		},
	)
})
