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
	"strconv"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	apiethercatslave "github.com/synnaxlabs/synnax/pkg/api/ethercat/slave"
	"github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

var slaveType = resource.ID{Type: resource.TypeEtherCATSlave}

var _ = Describe("Service", func() {
	var (
		u      user.User
		m      master.Master
		serial uint64
	)
	createMaster := func(ctx SpecContext, iface string) master.Master {
		GinkgoHelper()
		m := master.Master{
			Key:       uuid.New(),
			Rack:      svc.Rack.EmbeddedKey,
			Name:      "EtherCAT bus " + iface,
			Interface: iface,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.EtherCAT.Masters.NewWriter(tx).Create(ctx, &m)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.EtherCAT.Masters.NewWriter(tx).Delete(ctx, m.Key)
			})).To(Succeed())
		})
		return m
	}
	BeforeEach(func(ctx SpecContext) {
		u = testutil.CreateUser(ctx, db, svc)
		m = createMaster(ctx, "eth0")
	})

	newSlave := func(overrides ...func(*slave.Slave)) slave.Slave {
		serial++
		s := slave.Slave{
			Key:         uuid.New(),
			Rack:        m.Rack,
			Name:        "EL3102",
			Serial:      serial,
			VendorID:    2,
			ProductCode: 0x0C1E3052,
			Master:      m.Key,
		}
		for _, override := range overrides {
			override(&s)
		}
		return s
	}
	// grantWrites lets u write any slave and its status, and update the rack and
	// master that the slave sits under.
	grantWrites := func(ctx SpecContext) {
		GinkgoHelper()
		testutil.GrantWrites(
			ctx,
			db,
			svc,
			u,
			slaveType,
			m.Rack.ResourceID(),
			m.ResourceID(),
		)
	}
	retrieveSlave := func(ctx SpecContext, key slave.Key) slave.Slave {
		GinkgoHelper()
		var s slave.Slave
		Expect(svc.EtherCAT.Slaves.NewRetrieve().
			Where(slave.MatchKeys(key)).
			Entry(&s).
			Exec(ctx, db)).To(Succeed())
		return s
	}
	writeSlave := func(ctx SpecContext, overrides ...func(*slave.Slave)) slave.Slave {
		GinkgoHelper()
		s := newSlave(overrides...)
		s.Name += " " + uuid.New().String()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.EtherCAT.Slaves.NewWriter(tx).Create(ctx, &s)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.EtherCAT.Slaves.NewWriter(tx).Delete(ctx, s.Key)
			})).To(Succeed())
		})
		return s
	}
	grantRetrieve := func(ctx SpecContext) {
		GinkgoHelper()
		testutil.GrantRetrieve(ctx, db, svc, u, slaveType)
	}
	createSlave := func(ctx SpecContext, overrides ...func(*slave.Slave)) slave.Slave {
		GinkgoHelper()
		s := newSlave(overrides...)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewCreate[slave.Key, *slave.Slave]().Entry(&s).Exec(ctx, tx)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return gorp.NewDelete[slave.Key, *slave.Slave]().
					Where(gorp.MatchKeys[slave.Key, *slave.Slave](s.Key)).
					Exec(ctx, tx)
			})).To(Succeed())
		})
		return s
	}

	Describe("NewService", func() {
		DescribeTable("Should reject a config missing a required field",
			func(field string, unset func(*apiethercatslave.ServiceConfig)) {
				cfg := apiethercatslave.ServiceConfig{
					EtherCAT: svc.EtherCAT,
					Task:     svc.Task,
					Status:   svc.Status,
					Stopper:  svc.TaskStopper,
				}
				unset(&cfg)
				Expect(apiethercatslave.NewService(cfg)).Error().
					To(MatchError(ContainSubstring(field + ": must be non-nil")))
			},
			Entry("ethercat", "ethercat", func(c *apiethercatslave.ServiceConfig) {
				c.EtherCAT = nil
			}),
			Entry("task", "task", func(c *apiethercatslave.ServiceConfig) {
				c.Task = nil
			}),
			Entry("stopper", "stopper", func(c *apiethercatslave.ServiceConfig) {
				c.Stopper = nil
			}),
			Entry("status", "status", func(c *apiethercatslave.ServiceConfig) {
				c.Status = nil
			}),
		)

		It("Should let a later config override an earlier one", func() {
			base := apiethercatslave.ServiceConfig{
				EtherCAT: svc.EtherCAT,
				Task:     svc.Task,
			}
			Expect(apiethercatslave.NewService(base, apiethercatslave.ServiceConfig{
				Status:  svc.Status,
				Stopper: svc.TaskStopper,
			})).ToNot(BeNil())
		})
	})

	Describe("Create", func() {
		testutil.ItRenamesIfTaken(func(
			ctx context.Context, name string, renameIfTaken bool,
		) (string, error) {
			testutil.GrantWrites(
				ctx, db, svc, u, slaveType, m.Rack.ResourceID(), m.ResourceID(),
			)
			record := newSlave()
			record.Key, record.Name = uuid.Nil(), name
			res, err := create(
				testutil.AuthedCtx(ctx, u),
				apiethercatslave.CreateRequest{
					Slaves:        []slave.Slave{record},
					RenameIfTaken: renameIfTaken,
				},
			)
			if err != nil {
				return "", err
			}
			return res.Slaves[0].Name, nil
		})

		testutil.ItFailsMissingReplay(&db, &apiSvc)

		It(
			"Should replay a create that carries an idempotency key",
			func(ctx SpecContext) {
				grantWrites(ctx)
				grantRetrieve(ctx)
				s := newSlave()
				s.Key = uuid.Nil()
				req := func() apiethercatslave.CreateRequest {
					return apiethercatslave.CreateRequest{Slaves: []slave.Slave{s}}
				}
				res, again := testutil.ReplayCreate(ctx, u, create, req)
				Expect(again.Slaves[0].Key).To(Equal(res.Slaves[0].Key))
				Expect(res.Slaves[0].Key).ToNot(Equal(uuid.Nil()))
				Expect(retrieveSlave(ctx, res.Slaves[0].Key).Master).To(Equal(m.Key))
			},
		)

		It("Should mint a key when writes are granted", func(ctx SpecContext) {
			grantWrites(ctx)
			s := newSlave()
			s.Key = uuid.Nil()
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apiethercatslave.CreateRequest{Slaves: []slave.Slave{s}},
			))
			Expect(res.Slaves[0].Key).ToNot(Equal(uuid.Nil()))
			Expect(retrieveSlave(ctx, res.Slaves[0].Key).Master).To(Equal(m.Key))
		})

		It("Should stamp the dispatch key onto the create broadcast", func(
			ctx SpecContext,
		) {
			grantWrites(ctx)
			next := testutil.StreamDispatchKeys(
				ctx,
				db,
				svc,
				"sy_ethercat_slave_action_set",
			)
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apiethercatslave.CreateRequest{
					Slaves:      []slave.Slave{newSlave()},
					DispatchKey: "dk-create",
				},
			))
			Expect(next(res.Slaves[0].Key)).To(Equal("dk-create"))
		})

		It("Should not echo a status the client sent", func(ctx SpecContext) {
			grantWrites(ctx)
			s := newSlave(func(s *slave.Slave) {
				s.Status = &slave.Status{Message: "Connected"}
			})
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apiethercatslave.CreateRequest{Slaves: []slave.Slave{s}},
			))
			Expect(res.Slaves[0].Status).To(BeNil())
		})

		It("Should not create a slave without update access on its rack", func(
			ctx SpecContext,
		) {
			testutil.GrantWrites(ctx, db, svc, u, slaveType, m.ResourceID())
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apiethercatslave.CreateRequest{Slaves: []slave.Slave{newSlave()}},
			)).Error().To(MatchError(access.ErrDenied))
		})

		It("Should not create a slave without update access on its master", func(
			ctx SpecContext,
		) {
			testutil.GrantWrites(ctx, db, svc, u, slaveType, m.Rack.ResourceID())
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apiethercatslave.CreateRequest{Slaves: []slave.Slave{newSlave()}},
			)).Error().To(MatchError(access.ErrDenied))
		})
	})

	Describe("Retrieve", func() {
		testutil.DescribeRetrieve(func() testutil.NameOrder[slave.Key] {
			return testutil.NameOrder[slave.Key]{
				Create: func(ctx SpecContext, name string) slave.Key {
					return createSlave(ctx, func(s *slave.Slave) { s.Name = name }).Key
				},
				Grant: grantRetrieve,
				Retrieve: func(
					ctx SpecContext,
					q testutil.OrderQuery[slave.Key],
				) ([]testutil.Named[slave.Key], error) {
					req := apiethercatslave.RetrieveRequest{
						SearchTerm: q.SearchTerm,
						Limit:      q.Limit,
					}
					if q.Names != nil {
						req.Where = &slave.Where{Name: &filter.String{In: q.Names}}
					}
					if q.Field != "" {
						req.Order = &apiethercatslave.Order{
							Field:      apiethercatslave.OrderField(q.Field),
							Descending: q.Descending,
						}
					}
					if q.After != nil {
						req.After = &apiethercatslave.Cursor{
							Key:  *q.After,
							Name: q.AfterName,
						}
					}
					res, err := retrieve(testutil.AuthedCtx(ctx, u), req)
					if err != nil {
						return nil, err
					}
					named := make([]testutil.Named[slave.Key], len(res.Slaves))
					for i, e := range res.Slaves {
						named[i] = testutil.Named[slave.Key]{Key: e.Key, Name: e.Name}
					}
					return named, nil
				},
			}
		})

		It("Should reject a named slave when retrieve is not granted", func(
			ctx SpecContext,
		) {
			key := createSlave(ctx).Key
			Expect(retrieve(
				testutil.AuthedCtx(ctx, u),
				apiethercatslave.RetrieveRequest{
					Where: &slave.Where{Key: &filter.Set[slave.Key]{Eq: &key}},
				},
			)).Error().To(MatchError(access.ErrDenied))
		})

		It("Should filter by key and attach the status", func(ctx SpecContext) {
			s := createSlave(ctx)
			createSlave(ctx)
			st := slave.Status{
				Owner:   new(s.ResourceID()),
				Name:    s.Name,
				Time:    telem.Now(),
				Variant: status.VariantSuccess,
				Message: "Running",
				Details: slave.StatusDetails{Slave: s.Key, Connected: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Status.NewWriter(tx).Set(ctx, &st)
			})).To(Succeed())
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apiethercatslave.RetrieveRequest{
					Where: &slave.Where{
						Key: &filter.Set[slave.Key]{Eq: &s.Key},
					},
					IncludeStatus: true,
				},
			))
			Expect(res.Slaves).To(HaveLen(1))
			Expect(res.Slaves[0].Key).To(Equal(s.Key))
			Expect(res.Slaves[0].Status.Message).To(Equal("Running"))
			Expect(res.Slaves[0].Status.Details.Connected).To(BeTrue())
		})

		It("Should find a slave by its name", func(ctx SpecContext) {
			s := createSlave(ctx, func(s *slave.Slave) { s.Name = "Pump module" })
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apiethercatslave.RetrieveRequest{SearchTerm: "pump module"},
			))
			Expect(lo.Map(res.Slaves, func(s slave.Slave, _ int) slave.Key {
				return s.Key
			})).To(ContainElement(s.Key))
		})

		It("Should return a path error for a malformed where", func(ctx SpecContext) {
			grantRetrieve(ctx)
			Expect(
				retrieve(testutil.AuthedCtx(ctx, u), apiethercatslave.RetrieveRequest{
					Where: &slave.Where{Name: &filter.String{Regex: new("(a")}},
				}),
			).Error().
				To(SatisfyAll(
					BeAssignableToTypeOf(validate.PathError{}),
					MatchError(
						ContainSubstring("where.name.regex: error parsing regexp"),
					),
					MatchError(validate.ErrValidation),
				))
		})

		It("Should return no slaves for a missing key", func(ctx SpecContext) {
			grantRetrieve(ctx)
			missing := uuid.New()
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apiethercatslave.RetrieveRequest{
					Where: &slave.Where{Key: &filter.Set[slave.Key]{Eq: &missing}},
				},
			))
			Expect(res.Slaves).To(BeEmpty())
		})
	})

	Describe("Dispatch", func() {
		rename := func(key slave.Key) apiethercatslave.DispatchRequest {
			return apiethercatslave.DispatchRequest{
				Key: key,
				Actions: []slave.Action{slave.NewSetAction(slave.SetPayload{
					Path:  []string{"name"},
					Value: "Renamed",
				})},
			}
		}

		It("Should apply the actions when update is granted", func(ctx SpecContext) {
			s := createSlave(ctx)
			grantWrites(ctx)
			MustSucceed(dispatch(testutil.AuthedCtx(ctx, u), rename(s.Key)))
			got := retrieveSlave(ctx, s.Key)
			Expect(got.Name).To(Equal("Renamed"))
			Expect(got.Serial).To(Equal(s.Serial))
		})

		It("Should reject the request when update is not granted", func(
			ctx SpecContext,
		) {
			s := createSlave(ctx)
			Expect(dispatch(testutil.AuthedCtx(ctx, u), rename(s.Key))).
				Error().To(MatchError(access.ErrDenied))
			Expect(retrieveSlave(ctx, s.Key).Name).To(Equal(s.Name))
		})
	})

	Describe("Delete", func() {
		It("Should remove the slave when delete is granted", func(ctx SpecContext) {
			s := writeSlave(ctx)
			grantWrites(ctx)
			Expect(del(
				testutil.AuthedCtx(ctx, u),
				apiethercatslave.DeleteRequest{Keys: []slave.Key{s.Key}},
			)).Error().ToNot(HaveOccurred())
			Expect(svc.EtherCAT.Slaves.NewRetrieve().
				Where(slave.MatchKeys(s.Key)).
				Exists(ctx, db)).To(BeFalse())
		})

		It("Should reject the request when delete is not granted", func(
			ctx SpecContext,
		) {
			s := writeSlave(ctx)
			Expect(del(
				testutil.AuthedCtx(ctx, u),
				apiethercatslave.DeleteRequest{Keys: []slave.Key{s.Key}},
			)).Error().To(MatchError(access.ErrDenied))
			Expect(retrieveSlave(ctx, s.Key).Key).To(Equal(s.Key))
		})
	})

	Describe("ReplaceHandler", func() {
		const timeout = 10 * time.Second
		var (
			clock     *timetestutil.Clock
			old, next slave.Slave
		)
		BeforeEach(func(ctx SpecContext) {
			clock = &timetestutil.Clock{}
			old, next = writeSlave(ctx), writeSlave(ctx)
			testutil.GrantRetrieve(ctx, db, svc, u, slaveType)
		})
		// replace sends the request with the stop timeout on clock, and returns the
		// channel of its error.
		replace := func(ctx context.Context) <-chan error {
			GinkgoHelper()
			handler := MustSucceed(
				apiethercatslave.NewService(apiethercatslave.ServiceConfig{
					EtherCAT: svc.EtherCAT,
					Task:     svc.Task,
					Status:   svc.Status,
					Stopper: MustSucceed(task.NewStopper(task.StopperConfig{
						DB:      db,
						Task:    svc.Task,
						Status:  svc.Status,
						Framer:  svc.Framer,
						Timeout: timeout,
						Clock:   clock,
					})),
				}),
			).ReplaceHandler(binder)
			done := make(chan error, 1)
			go func() {
				_, err := handler(
					testutil.AuthedCtx(ctx, u),
					apiethercatslave.ReplaceRequest{
						Key: old.Key, Replacement: next.Key,
					},
				)
				done <- err
			}()
			return done
		}
		setRunning := func(ctx context.Context, t task.Task, running bool) {
			GinkgoHelper()
			stat := task.Status{
				Owner:   new(t.ResourceID()),
				Variant: status.VariantSuccess,
				Message: "Task status",
				Time:    telem.Now(),
				Details: task.StatusDetails{Running: running},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Status.NewWriter(tx).Set(ctx, &stat)
			})).To(Succeed())
		}
		// createRunning creates a running read task with one channel on the slave with
		// key.
		createRunning := func(ctx SpecContext, key slave.Key) task.Task {
			GinkgoHelper()
			t := task.Task{
				Type: svc.EtherCAT.Read.Type(),
				Rack: &m.Rack,
				Name: "Read " + uuid.New().String(),
				Config: msgpack.EncodedJSON{"channels": []any{map[string]any{
					"type":       "entry",
					"key":        "a",
					"device":     key,
					"index":      0x6000,
					"sub_index":  1,
					"bit_length": 16,
					"data_type":  "int16",
				}}},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Task.NewWriter(tx).Create(ctx, &t)
			})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.Task.NewWriter(tx).Delete(ctx, t.Key, false)
				})).To(Succeed())
			})
			setRunning(ctx, t, true)
			return t
		}
		expectReplaced := func(ctx SpecContext) {
			GinkgoHelper()
			Expect(retrieveSlave(ctx, old.Key).Serial).To(Equal(next.Serial))
			Expect(svc.EtherCAT.Slaves.NewRetrieve().
				Where(slave.MatchKeys(next.Key)).
				Exists(ctx, db)).To(BeFalse())
		}

		It("Should move the module when no task runs on the bus", func(
			ctx SpecContext,
		) {
			grantWrites(ctx)
			setRunning(ctx, createRunning(ctx, writeSlave(ctx).Key), false)
			createRunning(ctx, writeSlave(ctx, func(s *slave.Slave) {
				s.Master = createMaster(ctx, "eth1").Key
			}).Key)
			Eventually(replace(ctx)).Should(Receive(Succeed()))
			expectReplaced(ctx)
		})

		It("Should move the module after each task on the bus stops", func(
			ctx SpecContext,
		) {
			grantWrites(ctx)
			t := createRunning(ctx, writeSlave(ctx).Key)
			testutil.Grant(
				ctx, db, svc, u, []access.Action{access.ActionUpdate}, t.ResourceID(),
			)
			done := replace(ctx)
			Eventually(clock.Pending).Should(Equal(1))
			Expect(retrieveSlave(ctx, old.Key).Serial).To(Equal(old.Serial))
			setRunning(ctx, t, false)
			Eventually(done).Should(Receive(Succeed()))
			expectReplaced(ctx)
		})

		DescribeTable("Should change nothing when a task does not stop in time",
			func(
				ctx SpecContext,
				message func(task.Task) string,
				actions ...access.Action,
			) {
				grantWrites(ctx)
				t := createRunning(ctx, writeSlave(ctx).Key)
				testutil.Grant(ctx, db, svc, u, actions, t.ResourceID())
				done := replace(ctx)
				Eventually(clock.Pending).Should(Equal(1))
				clock.Advance(timeout)
				Eventually(done).Should(Receive(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message(t)+" did not stop in time")),
				)))
				Expect(retrieveSlave(ctx, old.Key).Serial).To(Equal(old.Serial))
			},
			Entry("by the name of the task",
				func(t task.Task) string { return strconv.Quote(t.Name) },
				access.ActionUpdate, access.ActionRetrieve,
			),
			Entry("with no name when the subject cannot retrieve the task",
				func(task.Task) string { return "a task on the bus" },
				access.ActionUpdate,
			),
		)

		It("Should stop no task when the subject cannot update one", func(
			ctx SpecContext,
		) {
			grantWrites(ctx)
			createRunning(ctx, writeSlave(ctx).Key)
			Eventually(replace(ctx)).Should(Receive(MatchError(access.ErrDenied)))
			Expect(clock.Pending()).To(BeZero())
			Expect(retrieveSlave(ctx, old.Key).Serial).To(Equal(old.Serial))
		})

		It("Should stop no task when a task uses the replacement", func(
			ctx SpecContext,
		) {
			grantWrites(ctx)
			t := createRunning(ctx, next.Key)
			testutil.Grant(
				ctx, db, svc, u, []access.Action{access.ActionUpdate}, t.ResourceID(),
			)
			var err error
			Eventually(replace(ctx)).Should(Receive(&err))
			_, restricted := errors.AsType[gorp.RestrictError](err)
			Expect(restricted).To(BeTrue())
			Expect(clock.Pending()).To(BeZero())
			Expect(retrieveSlave(ctx, old.Key).Serial).To(Equal(old.Serial))
		})

		It("Should stop no task when the replace is refused", func(ctx SpecContext) {
			t := createRunning(ctx, writeSlave(ctx).Key)
			testutil.Grant(
				ctx, db, svc, u, []access.Action{access.ActionUpdate}, t.ResourceID(),
			)
			Eventually(replace(ctx)).Should(Receive(MatchError(access.ErrDenied)))
			Expect(clock.Pending()).To(BeZero())
			Expect(retrieveSlave(ctx, old.Key).Serial).To(Equal(old.Serial))
		})
	})
})
