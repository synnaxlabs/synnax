// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package bus_test

import (
	"context"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/can/bus"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/content"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	var (
		env     *racktestutil.Services
		svc     *bus.Service
		tx      gorp.Tx
		rackKey rack.Key
	)
	BeforeEach(func(ctx SpecContext) {
		env = racktestutil.OpenServices(ctx)
		rackKey = env.Rack.EmbeddedKey
		svc = MustOpen(bus.OpenService(ctx, hardware.Config{
			DB:     env.DB,
			Status: env.Status,
		}))
		tx = DeferClose(env.DB.OpenTx())
	})

	newBus := func() bus.Bus {
		return bus.Bus{
			Rack:    rackKey,
			Name:    "Engine bus",
			Adapter: bus.Adapter{Variant: bus.SocketcanAdapter{Interface: "can0"}},
			Bitrate: 500000,
		}
	}
	create := func(ctx context.Context) bus.Bus {
		GinkgoHelper()
		s := newBus()
		Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
		return s
	}
	retrieve := func(ctx context.Context, key bus.Key) bus.Bus {
		GinkgoHelper()
		var s bus.Bus
		Expect(svc.NewRetrieve().
			Where(bus.MatchKeys(key)).
			Entry(&s).
			Exec(ctx, tx)).To(Succeed())
		return s
	}
	retrieveStatus := func(ctx context.Context, key bus.Key) (bus.Status, error) {
		var s bus.Status
		err := env.Status.NewRetrieve[bus.StatusDetails]().
			Where(status.MatchOwners[bus.StatusDetails](bus.ResourceID(key))).
			Entry(&s).
			Exec(ctx, tx)
		return s, err
	}
	set := func(path []string, value any) bus.Action {
		return bus.NewSetAction(bus.SetPayload{Path: path, Value: value})
	}

	svctestutil.DescribeHandles(func(
		_ SpecContext,
	) svctestutil.Handles[bus.Key, *bus.Bus] {
		return svctestutil.Handles[bus.Key, *bus.Bus]{
			Tx: tx,
			New: func(name string, h handle.Handle) *bus.Bus {
				r := newBus()
				r.Key, r.Name, r.Handle = uuid.New(), name, h
				return &r
			},
			Handle: func(r *bus.Bus) handle.Handle { return r.Handle },
			Create: func(ctx context.Context, r *bus.Bus) error {
				return svc.NewWriter(tx).Create(ctx, r)
			},
			CreateLater: func(ctx context.Context, r *bus.Bus) error {
				return svc.NewWriter(tx).WithHandlesLater().Create(ctx, r)
			},
			SetHandle: func(
				ctx context.Context,
				key bus.Key,
				h handle.Handle,
			) error {
				return svc.NewWriter(tx).Apply(ctx, key, bus.NewSetAction(
					bus.SetPayload{Path: []string{"handle"}, Value: h},
				))
			},
			Matched: func(
				ctx context.Context,
				where filter.String,
			) ([]*bus.Bus, error) {
				match, err := bus.MatchWhere(bus.Where{Handle: &where})
				if err != nil {
					return nil, err
				}
				var es []bus.Bus
				err = svc.NewRetrieve().Where(match).Entries(&es).Exec(ctx, tx)
				return lo.ToSlicePtr(es), err
			},
			FillHandles: svc.FillHandles,
		}
	})

	Describe("OpenService", func() {
		DescribeTable("Should reject a config missing a required field",
			func(ctx SpecContext, field string, unset func(*hardware.Config)) {
				cfg := hardware.Config{DB: env.DB, Status: env.Status}
				unset(&cfg)
				Expect(bus.OpenService(ctx, cfg)).Error().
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
		It("Should mint a key, store the bus, and write a pending status", func(
			ctx SpecContext,
		) {
			s := create(ctx)
			Expect(s.Key).ToNot(Equal(uuid.Nil()))
			Expect(retrieve(ctx, s.Key)).To(Equal(s))
			st := MustSucceed(retrieveStatus(ctx, s.Key))
			Expect(st.Name).To(Equal("Engine bus"))
			Expect(st.Variant).To(Equal(status.VariantInfo))
			Expect(st.Message).To(Equal("Waiting for the Driver"))
			Expect(st.Details).To(Equal(bus.StatusDetails{
				Rack:  rackKey,
				Bus:   s.Key,
				State: bus.StateClosed,
			}))
		})

		It("Should refuse an empty interface", func(ctx SpecContext) {
			s := newBus()
			s.Adapter = bus.Adapter{Variant: bus.SocketcanAdapter{}}
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("interface")),
			))
		})

		It("Should refuse a bus on a rack that does not exist", func(
			ctx SpecContext,
		) {
			s := newBus()
			s.Rack = rack.NewKey(1, 999)
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("does not exist")),
			))
		})

		It("Should refuse a key that another bus holds", func(ctx SpecContext) {
			s := create(ctx)
			again := newBus()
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

		It("Should set the bitrate and keep the adapter", func(ctx SpecContext) {
			s := create(ctx)
			Expect(svc.NewWriter(tx).
				Apply(ctx, s.Key, set([]string{"bitrate"}, 250000))).
				To(Succeed())
			Expect(retrieve(ctx, s.Key).Bitrate).To(Equal(uint32(250000)))
			Expect(retrieve(ctx, s.Key).Adapter).To(Equal(s.Adapter))
		})

		It("Should turn on CAN FD", func(ctx SpecContext) {
			s := create(ctx)
			Expect(svc.NewWriter(tx).Apply(ctx, s.Key, set(
				[]string{"fd"},
				map[string]any{"data_bitrate": 5000000},
			))).To(Succeed())
			Expect(retrieve(ctx, s.Key).Fd).To(Equal(&bus.FD{DataBitrate: 5000000}))
		})

		It("Should rename the status with the bus", func(ctx SpecContext) {
			s := create(ctx)
			Expect(svc.NewWriter(tx).
				Apply(ctx, s.Key, set([]string{"name"}, "Chassis bus"))).
				To(Succeed())
			Expect(
				MustSucceed(retrieveStatus(ctx, s.Key)).Name,
			).To(Equal("Chassis bus"))
		})

		It("Should store valid details on a rename after a status with none", func(
			ctx SpecContext,
		) {
			s := create(ctx)
			owner := s.ResourceID()
			Expect(env.Status.NewWriter(tx).Set(ctx, &status.Status[any]{
				Owner:   &owner,
				Variant: status.VariantWarning,
				Message: "Wiring under repair",
				Time:    telem.Now(),
			})).To(Succeed())
			Expect(svc.NewWriter(tx).
				Apply(ctx, s.Key, set([]string{"name"}, "Chassis bus"))).
				To(Succeed())
			Expect(MustSucceed(retrieveStatus(ctx, s.Key)).Details).
				To(Equal(bus.StatusDetails{
					Rack: rackKey, Bus: s.Key, State: bus.StateClosed,
				}))
		})

		It("Should move the status with the bus to another rack", func(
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

		It("Should refuse a bitrate of zero", func(ctx SpecContext) {
			s := create(ctx)
			Expect(svc.NewWriter(tx).
				Apply(ctx, s.Key, set([]string{"bitrate"}, 0))).
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("bitrate")),
				))
			Expect(retrieve(ctx, s.Key).Bitrate).To(Equal(uint32(500000)))
		})

		It("Should refuse a create action", func(ctx SpecContext) {
			s := create(ctx)
			Expect(svc.NewWriter(tx).Apply(ctx, s.Key, bus.NewCreateAction(
				bus.CreatePayload{Bus: s},
			))).To(MatchError(validate.ErrValidation))
		})

		It("Should return not found for a missing bus", func(ctx SpecContext) {
			Expect(svc.NewWriter(tx).
				Apply(ctx, uuid.New(), set([]string{"name"}, "Chassis bus"))).
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Hash", func() {
		hash := func(ctx context.Context, key *bus.Key) string {
			GinkgoHelper()
			h := content.NewHash()
			Expect(svc.Hash(ctx, tx, &h, key)).To(Succeed())
			return h.Sum()
		}
		apply := func(ctx context.Context, key bus.Key, a bus.Action) {
			GinkgoHelper()
			Expect(svc.NewWriter(tx).Apply(ctx, key, a)).To(Succeed())
		}

		It("Should read the bus table", func() {
			Expect(bus.HashedTables()).To(ConsistOf("can_bus"))
		})

		DescribeTable(
			"Should change with an edit to the connection",
			func(ctx SpecContext, a bus.Action) {
				s := create(ctx)
				before := hash(ctx, &s.Key)
				apply(ctx, s.Key, a)
				Expect(hash(ctx, &s.Key)).ToNot(Equal(before))
			},
			Entry(
				"adapter",
				set(
					[]string{"adapter"},
					map[string]any{"backend": "socketcan", "interface": "can1"},
				),
			),
			Entry("bitrate", set([]string{"bitrate"}, 1000000)),
			Entry(
				"CAN FD",
				set([]string{"fd"}, map[string]any{"data_bitrate": 5000000}),
			),
			Entry("listen-only", set([]string{"listen_only"}, true)),
		)

		DescribeTable(
			"Should not change with an edit that leaves the connection",
			func(ctx SpecContext, a bus.Action) {
				s := create(ctx)
				before := hash(ctx, &s.Key)
				apply(ctx, s.Key, a)
				Expect(hash(ctx, &s.Key)).To(Equal(before))
			},
			Entry("a rename", set([]string{"name"}, "Renamed")),
			Entry(
				"the channels of reads",
				set(
					[]string{"reads"},
					map[string]bus.ReadChannels{"entry#message": {}},
				),
			),
			Entry(
				"the channels of writes",
				set([]string{"writes"}, map[string]bus.WriteChannel{"target#cmd": {}}),
			),
		)

		It("Should hash no bus and a missing bus alike", func(ctx SpecContext) {
			s := create(ctx)
			missing := hash(ctx, new(uuid.New()))
			Expect(missing).To(Equal(hash(ctx, nil)))
			Expect(missing).ToNot(Equal(hash(ctx, &s.Key)))
		})
	})

	Describe("Delete", func() {
		It("Should remove the bus and its status", func(ctx SpecContext) {
			s := create(ctx)
			Expect(svc.NewWriter(tx).Delete(ctx, s.Key)).To(Succeed())
			Expect(svc.NewRetrieve().
				Where(bus.MatchKeys(s.Key)).
				Exists(ctx, tx)).To(BeFalse())
			Expect(retrieveStatus(ctx, s.Key)).Error().
				To(MatchError(query.ErrNotFound))
		})

		It("Should keep a rack that holds a bus from deletion", func(
			ctx SpecContext,
		) {
			other := rack.Rack{Name: "Other"}
			Expect(env.Rack.NewWriter(tx).Create(ctx, &other)).To(Succeed())
			s := newBus()
			s.Rack = other.Key
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
			Expect(env.Rack.NewWriter(tx).Delete(ctx, nil, other.Key)).
				To(MatchError(ContainSubstring("can_bus")))
		})

		It("Should succeed for a missing bus", func(ctx SpecContext) {
			Expect(svc.NewWriter(tx).Delete(ctx, uuid.New())).To(Succeed())
		})
	})

	Describe("Resources", func() {
		It("Should name each bus by its name", func(ctx SpecContext) {
			s := create(ctx)
			Expect(svc.Resources().Retrieve(ctx, tx, []resource.ID{s.ResourceID()})).
				To(Equal([]resource.Resource{{ID: s.ResourceID(), Name: s.Name}}))
		})

		It("Should reject a key that is not a UUID", func(ctx SpecContext) {
			Expect(svc.Resources().Retrieve(ctx, tx, []resource.ID{{
				Type: resource.TypeCANBus,
				Key:  "not-a-uuid",
			}})).Error().To(MatchError(validate.ErrValidation))
		})
	})

	Describe("OrderBy", func() {
		var (
			breaker bus.Bus
			prefix  string
		)
		BeforeEach(func(ctx SpecContext) {
			prefix = uuid.New().String()
			var created []bus.Key
			// A sorted walk reads committed entries, so the buses commit. The spec's
			// transaction holds the write lock, so it closes first.
			Expect(tx.Close()).To(Succeed())
			Expect(env.DB.WithTx(ctx, func(tx gorp.Tx) error {
				for _, name := range []string{"Valve", "amber", "Breaker"} {
					p := newBus()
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
		names := func(ctx SpecContext, o bus.Order) []string {
			GinkgoHelper()
			var res []bus.Bus
			Expect(svc.NewRetrieve().OrderBy(o).Entries(&res).Exec(ctx, env.DB)).
				To(Succeed())
			return lo.FilterMap(res, func(p bus.Bus, _ int) (string, bool) {
				return strings.CutPrefix(p.Name, prefix)
			})
		}
		svctestutil.DescribeNameOrder(
			"buses",
			bus.OrderByName,
			func(dir gorp.Direction) bus.Order {
				return bus.OrderByNameAfter(dir, breaker.Name, breaker.Key)
			},
			names,
		)
	})
})

var _ = Describe("Channels", func() {
	var (
		channelSvc *channel.Service
		ch         channel.Keys
		svc        *bus.Service
		rackKey    rack.Key
	)
	BeforeEach(func(ctx SpecContext) {
		env := racktestutil.OpenServicesOn(ctx, db, node.Identity.HostKey)
		groups := env.Group
		stat := env.Status
		rackSvc := env.Rack
		rackKey = rackSvc.EmbeddedKey
		svc = MustOpen(bus.OpenService(ctx, hardware.Config{DB: db, Status: stat}))
		channelSvc = channeltestutil.OpenService(ctx, node, stat, groups)
		ch = MustSucceed(channeltestutil.CreateVirtual(ctx, db, channelSvc, 4))
	})

	createWithChannels := func(ctx context.Context) bus.Bus {
		GinkgoHelper()
		p := bus.Bus{
			Rack:    rackKey,
			Name:    "Engine bus " + uuid.New().String(),
			Adapter: bus.Adapter{Variant: bus.SocketcanAdapter{Interface: "can0"}},
			Bitrate: 500000,
			Reads: map[string]bus.ReadChannels{
				"entry#message": {
					Channels: map[string]channel.Key{"/rpm": ch[1], "/temp": ch[2]},
				},
			},
			Writes: map[string]bus.WriteChannel{"target#cmd": {Channel: ch[3]}},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &p)
		})).To(Succeed())
		return p
	}
	retrieve := func(ctx context.Context, key bus.Key) bus.Bus {
		GinkgoHelper()
		var p bus.Bus
		Expect(svc.NewRetrieve().
			Where(bus.MatchKeys(key)).
			Entry(&p).
			Exec(ctx, db)).To(Succeed())
		return p
	}
	deleteChannel := func(ctx context.Context, key channel.Key) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channeltestutil.Delete(ctx, channelSvc, tx, key)
		})).To(Succeed())
	}

	It("Should keep the channels that deploys made", func(ctx SpecContext) {
		p := createWithChannels(ctx)
		got := retrieve(ctx, p.Key)
		Expect(got.Reads).To(Equal(p.Reads))
		Expect(got.Writes).To(Equal(p.Writes))
	})

	It("Should make the bus a use that writes its read channels and reads its "+
		"command channels", func(ctx SpecContext) {
		p := createWithChannels(ctx)
		holder := HaveField("Holder.Key", gorp.FormatKey(p.Key))
		Expect(channelSvc.Uses(ctx, db, []channel.Key{ch[1], ch[3]})).
			To(HaveExactElements(
				HaveExactElements(SatisfyAll(
					holder,
					HaveField("Direction", channel.DirectionWrite),
				)),
				HaveExactElements(SatisfyAll(
					holder,
					HaveField("Direction", channel.DirectionRead),
				)),
			))
	})

	It("Should drop a deleted field channel from its message", func(
		ctx SpecContext,
	) {
		p := createWithChannels(ctx)
		deleteChannel(ctx, ch[1])
		Expect(retrieve(ctx, p.Key).Reads["entry#message"].Channels).
			To(Equal(map[string]channel.Key{"/temp": ch[2]}))
	})

	It("Should clear a deleted command channel", func(ctx SpecContext) {
		p := createWithChannels(ctx)
		deleteChannel(ctx, ch[3])
		Expect(retrieve(ctx, p.Key).Writes["target#cmd"].Channel).To(BeZero())
	})

	Describe("DropDangling", func() {
		It("Should drop the channels that do not exist and report it", func(
			ctx SpecContext,
		) {
			deleteChannel(ctx, ch[2])
			deleteChannel(ctx, ch[3])
			b := bus.Bus{
				Reads: map[string]bus.ReadChannels{
					"entry#message": {
						Channels: map[string]channel.Key{"/rpm": ch[1], "/temp": ch[2]},
					},
				},
				Writes: map[string]bus.WriteChannel{"target#cmd": {Channel: ch[3]}},
			}
			tx := DeferClose(db.OpenTx())
			Expect(svc.DropDangling(ctx, tx, &b)).To(BeTrue())
			Expect(b.Reads["entry#message"].Channels).
				To(Equal(map[string]channel.Key{"/rpm": ch[1]}))
			Expect(b.Writes["target#cmd"].Channel).To(BeZero())
		})

		It("Should report no drop when every channel exists", func(ctx SpecContext) {
			b := bus.Bus{Writes: map[string]bus.WriteChannel{"t#c": {Channel: ch[3]}}}
			tx := DeferClose(db.OpenTx())
			Expect(svc.DropDangling(ctx, tx, &b)).To(BeFalse())
			Expect(b.Writes["t#c"].Channel).To(Equal(ch[3]))
		})
	})

	It("Should replace the reads as one set", func(ctx SpecContext) {
		p := createWithChannels(ctx)
		reads := map[string]bus.ReadChannels{
			"entry#other": {
				Channels: map[string]channel.Key{"/alt": ch[2]},
			},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Apply(ctx, p.Key, bus.NewSetAction(
				bus.SetPayload{Path: []string{"reads"}, Value: reads},
			))
		})).To(Succeed())
		Expect(retrieve(ctx, p.Key).Reads).To(Equal(reads))
	})

	It("Should replace the writes as one set", func(ctx SpecContext) {
		p := createWithChannels(ctx)
		writes := map[string]bus.WriteChannel{"target#valve": {Channel: ch[2]}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Apply(ctx, p.Key, bus.NewSetAction(
				bus.SetPayload{Path: []string{"writes"}, Value: writes},
			))
		})).To(Succeed())
		Expect(retrieve(ctx, p.Key).Writes).To(Equal(writes))
	})

	It("Should set one entry of the reads and keep the others", func(ctx SpecContext) {
		p := createWithChannels(ctx)
		read := bus.ReadChannels{
			Channels: map[string]channel.Key{"/alt": ch[2]},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Apply(ctx, p.Key, bus.NewSetAction(
				bus.SetPayload{Path: []string{"reads", "entry#other"}, Value: read},
			))
		})).To(Succeed())
		Expect(retrieve(ctx, p.Key).Reads).To(Equal(map[string]bus.ReadChannels{
			"entry#message": p.Reads["entry#message"],
			"entry#other":   read,
		}))
	})

	It("Should remove one entry of the writes and keep the others", func(
		ctx SpecContext,
	) {
		p := createWithChannels(ctx)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := svc.NewWriter(tx).Apply(ctx, p.Key, bus.NewSetAction(
				bus.SetPayload{
					Path:  []string{"writes", "target#valve"},
					Value: bus.WriteChannel{Channel: ch[2]},
				},
			)); err != nil {
				return err
			}
			return svc.NewWriter(tx).Apply(ctx, p.Key, bus.NewRemoveAction(
				bus.RemovePayload{Path: []string{"writes"}, Key: "target#cmd"},
			))
		})).To(Succeed())
		Expect(retrieve(ctx, p.Key).Writes).To(Equal(map[string]bus.WriteChannel{
			"target#valve": {Channel: ch[2]},
		}))
	})

	DescribeTable(
		"Should refuse a path into one entry of the maps",
		func(
			ctx SpecContext,
			path []string,
		) {
			p := createWithChannels(ctx)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Apply(ctx, p.Key, bus.NewSetAction(
					bus.SetPayload{Path: path, Value: ch[0]},
				))
			})).To(MatchError(validate.ErrValidation))
			got := retrieve(ctx, p.Key)
			Expect(got.Reads).To(Equal(p.Reads))
			Expect(got.Writes).To(Equal(p.Writes))
		},
		Entry("an index of reads", []string{"reads", "entry#message", "index"}),
		Entry(
			"a command channel of writes",
			[]string{"writes", "target#cmd", "channel"},
		),
	)
})
