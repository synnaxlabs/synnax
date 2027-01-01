// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package task_test

import (
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"sync"
	"sync/atomic"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	arctask "github.com/synnaxlabs/synnax/pkg/service/arc/task"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/kafka"
	kafkaversions "github.com/synnaxlabs/synnax/pkg/service/kafka/versions"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/labjack"
	ljdevice "github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/pagerduty"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	"github.com/synnaxlabs/x/content"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/search"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

// The status keys that watched configs name. A config names its status by a cluster
// key, so each is a UUID.
const (
	stWatch  = "00000000-0000-4000-8000-000000000001"
	stOther  = "00000000-0000-4000-8000-000000000002"
	stDetach = "00000000-0000-4000-8000-000000000003"
	stA      = "00000000-0000-4000-8000-000000000004"
	stB      = "00000000-0000-4000-8000-000000000005"
)

const (
	testType = pagerduty.AlertTaskType
	// namedType is a task type whose config hook records the task name it receives.
	namedType = "named"
	// watchedType is a task type whose config hash covers the message of the status
	// that its device field names.
	watchedType = "watched"
)

// routingKey1 and routingKey2 are secret keys for the routing keys of alert configs.
const (
	routingKey1 = "6c1f4f6e-2b0a-4b8e-9d55-0e3c5f1a7b01"
	routingKey2 = "6c1f4f6e-2b0a-4b8e-9d55-0e3c5f1a7b02"
)

// errorPath returns the path of err, or nil when err is not a path error.
func errorPath(err error) []string {
	pathErr, _ := errors.AsType[validate.PathError](err)
	return pathErr.Path
}

// errorPaths returns the path of each member of a joined error.
func errorPaths(err error) [][]string {
	members := errors.UnwrapMulti(err)
	if members == nil {
		return [][]string{errorPath(err)}
	}
	var paths [][]string
	for _, member := range members {
		paths = append(paths, errorPaths(member)...)
	}
	return paths
}

// createRoutingKeys creates a stored secret under each key, so that an alert config
// can name it.
func createRoutingKeys(
	ctx context.Context,
	db *gorp.DB,
	secrets *secret.Service,
	keys ...string,
) {
	GinkgoHelper()
	for _, key := range keys {
		s := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Key: uuid.MustParse(key), Name: key},
		}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return secrets.NewWriter(tx).Create(ctx, &s, []byte(key))
		})).To(Succeed())
	}
}

// brokenMessage is the status message that no watched config fits.
const brokenMessage = "broken"

// detachMessage is the status message that removes the targets of a watched config.
const detachMessage = "detach"

// openWatched opens the config store of watchedType on db, as newWatchedConfig
// configures it, and closes it when the spec ends.
func openWatched(
	ctx context.Context,
	db *gorp.DB,
	stat *status.Service,
) *config.Service[kafka.WriteConfig, *kafka.WriteConfig] {
	GinkgoHelper()
	return MustOpen(config.OpenService(ctx, newWatchedConfig(db, stat)))
}

// newWatchedConfig returns the config of the watchedType store on db. Its hash covers
// the message of the status, read through stat, that the device field of a config
// names. A config does not fit a status whose message is brokenMessage or no status at
// all, and loses its targets to one whose message is detachMessage.
func newWatchedConfig(
	db *gorp.DB,
	stat *status.Service,
) config.ServiceConfig[kafka.WriteConfig, *kafka.WriteConfig] {
	w := watchedRefs{stat: stat}
	return config.ServiceConfig[kafka.WriteConfig, *kafka.WriteConfig]{
		DB:          db,
		Type:        watchedType,
		Ladder:      kafkaversions.WriteConfigLadder,
		SetEntryKey: (*kafka.WriteConfig).SetKey,
		PatchEntry:  (*kafka.WriteConfig).Patch,
		HashEntry:   (*kafka.WriteConfig).HashContent,
		References: []gorp.Reference[uuid.UUID, *kafka.WriteConfig]{
			gorp.NewKeyReference(
				gorp.KeyReferenceConfig[uuid.UUID, *kafka.WriteConfig, string]{
					Name:     "device",
					Table:    "status",
					OnDelete: gorp.Detach,
					Kind:     gorp.Use,
					Targets: func(c *kafka.WriteConfig) []string {
						if c.Device == nil {
							return nil
						}
						return []string{c.Device.String()}
					},
					Locate: func(c *kafka.WriteConfig, t string) []string {
						if c.Device == nil || c.Device.String() != t {
							return nil
						}
						return []string{"device"}
					},
					Detach: func(c *kafka.WriteConfig, _ string) { c.Device = nil },
				},
			),
		},
		HashedTables:     []string{"status"},
		HashReferences:   w.hash,
		CheckReferences:  w.check,
		DetachReferences: w.detach,
	}
}

// watchedRefs checks a watched config against the status that its device field names.
type watchedRefs struct{ stat *status.Service }

func (w watchedRefs) status(
	ctx context.Context,
	snap gorp.Snapshot,
	c *kafka.WriteConfig,
) (status.Status[any], error) {
	var st status.Status[any]
	err := w.stat.NewRetrieve[any]().
		Where(status.MatchKeys[any](c.Device.String())).
		Entry(&st).
		Exec(ctx, snap)
	return st, err
}

func (w watchedRefs) hash(
	ctx context.Context,
	snap gorp.Snapshot,
	c *kafka.WriteConfig,
	h *content.Hash,
) error {
	if c.Device == nil {
		return nil
	}
	st, err := w.status(ctx, snap, c)
	if err != nil {
		return err
	}
	h.String(st.Message)
	return nil
}

func (w watchedRefs) check(
	ctx context.Context,
	snap gorp.Snapshot,
	c *kafka.WriteConfig,
) error {
	if c.Device == nil {
		return validate.PathedError(
			validate.Errorf("the device names no status"),
			"device",
		)
	}
	st, err := w.status(ctx, snap, c)
	if err != nil {
		return err
	}
	if st.Message == brokenMessage {
		return validate.PathedError(
			validate.Errorf("the status of the device is broken"),
			"device",
		)
	}
	return nil
}

func (w watchedRefs) detach(
	ctx context.Context,
	snap gorp.Snapshot,
	c *kafka.WriteConfig,
) (bool, error) {
	if c.Device == nil {
		return false, nil
	}
	st, err := w.status(ctx, snap, c)
	if err != nil {
		return false, err
	}
	if st.Message != detachMessage || len(c.Targets) == 0 {
		return false, nil
	}
	c.Targets = nil
	return true, nil
}

// createLabJackDevice creates a typed LabJack device on rack for LabJack configs to
// reference and returns its key.
func createLabJackDevice(
	ctx context.Context,
	db *gorp.DB,
	lj *labjack.Service,
	rack rack.Key,
	serial uint32,
) ljdevice.Key {
	GinkgoHelper()
	dev := ljdevice.Device{
		Rack:       rack,
		Name:       uuid.New().String(),
		Serial:     serial,
		Connection: ljdevice.ConnectionUSB,
		Model:      ljdevice.ModelT7,
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return lj.Devices.NewWriter(tx).Create(ctx, &dev)
	})).To(Succeed())
	return dev.Key
}

// setStatus stores an info status under key with the given message.
func setStatus(
	ctx context.Context,
	db *gorp.DB,
	stat *status.Service,
	key, message string,
) {
	GinkgoHelper()
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return stat.NewWriter(tx).Set(ctx, &status.Status[any]{
			Key:     key,
			Name:    key,
			Message: message,
			Variant: status.VariantInfo,
			Time:    telem.Now(),
		})
	})).To(Succeed())
}

var _ = Describe("Task", Ordered, func() {
	var (
		db          *gorp.DB
		svc         *task.Service
		w           task.Writer
		tx          gorp.Tx
		rackService *rack.Service
		testRack    *rack.Rack
		stat        *status.Service
		configs     config.Registry
		testArc     arc.Key
		ljDevice    ljdevice.Key
		names       []string
		// frozenNow pins the clock of the rack monitor when it is not zero.
		frozenNow atomic.Int64
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		MustOpen(label.OpenService(ctx, label.ServiceConfig{
			DB: db,
		}))
		stat = MustOpen(status.OpenService(ctx, status.ServiceConfig{
			DB: db,
		}))
		roleSvc := MustOpen(role.OpenService(ctx, role.ServiceConfig{
			DB: db,
		}))
		rackService = MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
			DB:                  db,
			HostKey:             1,
			Status:              stat,
			HealthCheckInterval: 10 * telem.Millisecond,
			Now: func() telem.TimeStamp {
				if t := frozenNow.Load(); t != 0 {
					return telem.TimeStamp(t)
				}
				return telem.Now()
			},
			DriverRole: MustSucceed(
				racktestutil.CreateDriverRole(ctx, db, roleSvc),
			),
		}))
		StartRun(rackService.Run)
		secrets := secrettestutil.OpenService(ctx, db)
		createRoutingKeys(ctx, db, secrets, routingKey1, routingKey2)
		pd := MustOpen(pagerduty.OpenService(ctx, pagerduty.ServiceConfig{
			DB:     db,
			Secret: secrets,
			Rack:   secrettestutil.CoreRack,
		}))
		MustOpen(arc.OpenTable(ctx, arc.TableConfig{DB: db, Status: stat}))
		a := arc.Arc{
			Variant: arc.AutomationArc{
				Base: arc.Base{
					Key:    uuid.New(),
					Name:   "Test Arc",
					Source: arc.Source{Variant: arc.TextSource{}},
				},
			},
		}
		Expect(gorp.NewCreate[arc.Key, *arc.Arc]().Entry(&a).Exec(ctx, db)).
			To(Succeed())
		testArc = a.Base().Key
		at := MustOpen(arctask.OpenService(ctx, arctask.ServiceConfig{DB: db}))
		lj := MustOpen(labjack.OpenService(ctx, labjack.ServiceConfig{
			DB:     db,
			Status: stat,
			Scale:  MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db})),
		}))
		named := MustOpen(
			config.OpenService(
				ctx,
				config.ServiceConfig[kafka.ReadConfig, *kafka.ReadConfig]{
					DB:          db,
					Type:        namedType,
					Ladder:      kafkaversions.ReadConfigLadder,
					SetEntryKey: (*kafka.ReadConfig).SetKey,
					PatchEntry:  (*kafka.ReadConfig).Patch,
					HashEntry:   (*kafka.ReadConfig).HashContent,
					ResolveEntry: func(
						_ context.Context,
						_ gorp.Snapshot,
						name string,
						_, _ *kafka.ReadConfig,
					) (func(context.Context, gorp.Tx) error, error) {
						names = append(names, name)
						return nil, nil
					},
				},
			),
		)
		watched := openWatched(ctx, db, stat)
		configs = MustSucceed(config.NewRegistry(slices.Concat(
			pd.Stores(),
			at.Stores(),
			lj.Stores(),
			[]config.Store{named, watched},
		)...))
		svc = MustOpen(task.OpenService(ctx, task.ServiceConfig{
			DB:      db,
			Rack:    rackService,
			Status:  stat,
			ImEx:    imex.NewService(),
			Configs: configs,
		}))
		testRack = &rack.Rack{Name: "Test Rack"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rackService.NewWriter(tx).Create(ctx, testRack)
		})).To(Succeed())
		ljDevice = createLabJackDevice(ctx, db, lj, testRack.Key, 470010001)
		for _, k := range []status.Key{"st-1", "st-2", stA, stB} {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return stat.NewWriter(tx).Set(ctx, &status.Status[any]{
					Key:     k,
					Name:    k,
					Variant: status.VariantInfo,
					Time:    telem.Now(),
				})
			})).To(Succeed())
		}
	})
	openTx := func() {
		tx = DeferClose(db.OpenTx())
		w = svc.NewWriter(tx)
	}
	type frame = actions.Scoped[task.Key, task.Action]
	collect := func() *[]frame {
		GinkgoHelper()
		var frames []frame
		DeferCleanup(svc.OnAction(func(_ context.Context, f frame) {
			frames = append(frames, f)
		}))
		return &frames
	}
	Describe("Idempotency", func() {
		It("Should record the keys of a create in the index", func(ctx SpecContext) {
			tx := DeferClose(db.OpenTx())
			rec := gorp.IdempotencyRecord[task.Key]{
				Keys: []task.Key{uuid.New()},
				Hash: []byte{1},
			}
			Expect(svc.Idempotency().Set(ctx, tx, "user", "a", rec)).To(Succeed())
			Expect(svc.Idempotency().Get(tx, "user", "a")).To(Equal(rec))
		})
	})

	Describe("CommandChannelKey", func() {
		It(
			"Should return zero when no channel service is configured",
			func() {
				Expect(svc.CommandChannelKey()).To(Equal(channel.Key(0)))
			},
		)
	})
	Describe("StatusDetails msgpack round-trip", func() {
		It("Should round-trip the details", func() {
			original := task.StatusDetails{
				Rack:    new(testRack.Key),
				Running: true,
				Cmd:     "start",
			}
			data := MustSucceed(msgpack.Codec.Encode(original))
			var decoded task.StatusDetails
			Expect(msgpack.Codec.Decode(data, &decoded)).To(Succeed())
			Expect(decoded).To(Equal(original))
		})
	})

	Describe("Create", func() {
		It("Should mint a unique key when none is provided", func(ctx SpecContext) {
			openTx()
			m := &task.Task{
				Type: testType,
				Rack: new(testRack.Key),
				Name: "Test Task",
			}
			Expect(w.Create(ctx, m)).To(Succeed())
			Expect(m.Key).ToNot(Equal(uuid.Nil()))
			Expect(m.Name).To(Equal("Test Task"))
		})
		It("Should give the config hook the name of the task", func(ctx SpecContext) {
			openTx()
			names = nil
			Expect(w.Create(ctx, &task.Task{
				Type:   namedType,
				Rack:   new(testRack.Key),
				Name:   "Created",
				Config: msgpack.EncodedJSON{"group": "pumps"},
			})).To(Succeed())
			Expect(names).To(Equal([]string{"Created"}))
		})
		It("Should preserve a client-provided key", func(ctx SpecContext) {
			openTx()
			key := uuid.New()
			m := &task.Task{
				Type: testType,
				Key:  key,
				Rack: new(testRack.Key),
				Name: "Test Task",
			}
			Expect(w.Create(ctx, m)).To(Succeed())
			Expect(m.Key).To(Equal(key))
		})
		It("Should create a rackless draft", func(ctx SpecContext) {
			openTx()
			m := &task.Task{Type: testType, Name: "Draft Task"}
			Expect(w.Create(ctx, m)).To(Succeed())
			Expect(m.Key).ToNot(Equal(uuid.Nil()))
			Expect(m.Rack).To(BeNil())
		})
		It("Should reject a task with an empty name", func(ctx SpecContext) {
			openTx()
			m := &task.Task{Type: testType, Rack: new(testRack.Key)}
			Expect(w.Create(ctx, m)).To(MatchError(ContainSubstring("name: required")))
		})
		It(
			"Should broadcast a create with the dispatch key after the commit",
			func(ctx SpecContext) {
				frames := collect()
				createTx := db.OpenTx()
				defer func() { Expect(createTx.Close()).To(Succeed()) }()
				m := &task.Task{
					Type:   testType,
					Rack:   new(testRack.Key),
					Name:   "Broadcast",
					Config: msgpack.EncodedJSON{"routing_key": routingKey1},
				}
				Expect(svc.NewWriter(createTx).
					WithDispatchKey("dk-create").
					Create(ctx, m)).To(Succeed())
				Expect(*frames).To(BeEmpty())
				Expect(createTx.Commit(ctx)).To(Succeed())
				Expect(*frames).To(HaveLen(1))
				f := (*frames)[0]
				Expect(f.Key).To(Equal(m.Key))
				Expect(f.DispatchKey).To(Equal("dk-create"))
				Expect(f.Actions).To(Equal([]task.Action{
					task.NewCreateAction(task.CreatePayload{Task: *m}),
				}))
			},
		)
		It(
			"Should not broadcast when the transaction closes without a commit",
			func(ctx SpecContext) {
				frames := collect()
				discardTx := db.OpenTx()
				Expect(svc.NewWriter(discardTx).Create(ctx, &task.Task{
					Type: testType,
					Rack: new(testRack.Key),
					Name: "Discarded",
				})).To(Succeed())
				Expect(discardTx.Close()).To(Succeed())
				Expect(*frames).To(BeEmpty())
			},
		)
	})

	Describe("ConfigHash", func() {
		BeforeEach(openTx)
		create := func(ctx context.Context, config msgpack.EncodedJSON) string {
			GinkgoHelper()
			t := &task.Task{
				Type:   testType,
				Rack:   new(testRack.Key),
				Name:   "Test Task " + uuid.New().String(),
				Config: config,
			}
			Expect(w.Create(ctx, t)).To(Succeed())
			return t.ConfigHash
		}
		It("Should assign a hash on create", func(ctx SpecContext) {
			Expect(
				create(ctx, msgpack.EncodedJSON{"routing_key": routingKey1}),
			).ToNot(BeEmpty())
		})
		It(
			"Should hash equal configs equally regardless of key order",
			func(ctx SpecContext) {
				first := create(ctx, msgpack.EncodedJSON{
					"routing_key": routingKey1, "auto_start": true,
				})
				second := create(ctx, msgpack.EncodedJSON{
					"auto_start": true, "routing_key": routingKey1,
				})
				Expect(first).To(Equal(second))
			},
		)
		// A row deleted and re-added carries a fresh key, which must not read as a
		// config change and ask the user to redeploy.
		It("Should ignore the keys of nested rows", func(ctx SpecContext) {
			alert := func(key string) map[string]any {
				return map[string]any{"key": key, "status": "st-1"}
			}
			first := create(ctx, msgpack.EncodedJSON{
				"routing_key": routingKey1, "alerts": []any{alert("a-1")},
			})
			second := create(ctx, msgpack.EncodedJSON{
				"routing_key": routingKey1, "alerts": []any{alert("a-2")},
			})
			Expect(first).To(Equal(second))
		})
		It("Should hash nested rows that differ in content differently", func(
			ctx SpecContext,
		) {
			alert := func(status string) map[string]any {
				return map[string]any{"key": "a-1", "status": status}
			}
			first := create(ctx, msgpack.EncodedJSON{"alerts": []any{alert("st-1")}})
			second := create(ctx, msgpack.EncodedJSON{"alerts": []any{alert("st-2")}})
			Expect(first).ToNot(Equal(second))
		})
		It("Should hash differing configs differently", func(ctx SpecContext) {
			first := create(ctx, msgpack.EncodedJSON{"routing_key": routingKey1})
			second := create(ctx, msgpack.EncodedJSON{"routing_key": routingKey2})
			Expect(first).ToNot(Equal(second))
		})
		It("Should hash a nil and an empty config identically", func(ctx SpecContext) {
			Expect(create(ctx, nil)).To(Equal(create(ctx, msgpack.EncodedJSON{})))
		})
		// msgpack clients send integers where JSON clients send floats, so the two
		// encodings of one config must not read as drift.
		It(
			"Should hash integer and integral float values identically",
			func(ctx SpecContext) {
				createRead := func(config msgpack.EncodedJSON) string {
					GinkgoHelper()
					config["device"] = ljDevice.String()
					t := &task.Task{
						Type:   "labjack_read",
						Rack:   new(testRack.Key),
						Name:   "LabJack Read " + uuid.New().String(),
						Config: config,
					}
					Expect(w.Create(ctx, t)).To(Succeed())
					return t.ConfigHash
				}
				Expect(createRead(msgpack.EncodedJSON{"sample_rate": 50})).
					To(Equal(createRead(msgpack.EncodedJSON{"sample_rate": 50.0})))
			},
		)
		It(
			"Should restore the original hash when an edit is undone",
			func(ctx SpecContext) {
				t := &task.Task{
					Type:   testType,
					Rack:   new(testRack.Key),
					Name:   "Test Task",
					Config: msgpack.EncodedJSON{"routing_key": routingKey1},
				}
				Expect(w.Create(ctx, t)).To(Succeed())
				original := t.ConfigHash
				setRoutingKey := func(routingKey string) string {
					GinkgoHelper()
					MustSucceed(w.Apply(ctx, t.Key, task.NewSetAction(task.SetPayload{
						Path:  []string{"config", "routing_key"},
						Value: routingKey,
					})))
					var stored task.Task
					Expect(svc.NewRetrieve().
						Where(task.MatchKeys(t.Key)).
						Entry(&stored).
						Exec(ctx, tx)).To(Succeed())
					return stored.ConfigHash
				}
				Expect(setRoutingKey(routingKey2)).ToNot(Equal(original))
				Expect(setRoutingKey(routingKey1)).To(Equal(original))
			},
		)
		It("Should ignore a client-provided hash", func(ctx SpecContext) {
			t := &task.Task{
				Type:       testType,
				Rack:       new(testRack.Key),
				Name:       "Test Task",
				Config:     msgpack.EncodedJSON{"routing_key": routingKey1},
				ConfigHash: "deadbeefdeadbeef",
			}
			Expect(w.Create(ctx, t)).To(Succeed())
			Expect(t.ConfigHash).ToNot(Equal("deadbeefdeadbeef"))
			Expect(t.ConfigHash).To(Equal(
				create(ctx, msgpack.EncodedJSON{"routing_key": routingKey1}),
			))
		})
		// A NaN cannot encode to JSON, so the config store must reject it before
		// anything is persisted.
		It("Should reject a config that cannot be encoded", func(ctx SpecContext) {
			t := &task.Task{
				Type:   testType,
				Rack:   new(testRack.Key),
				Name:   "Test Task",
				Config: msgpack.EncodedJSON{"routing_key": math.NaN()},
			}
			Expect(w.Create(ctx, t)).To(MatchError(validate.ErrValidation))
		})
		It("Should persist the hash alongside the task", func(ctx SpecContext) {
			t := &task.Task{
				Type:   testType,
				Rack:   new(testRack.Key),
				Name:   "Test Task",
				Config: msgpack.EncodedJSON{"routing_key": routingKey1},
			}
			Expect(w.Create(ctx, t)).To(Succeed())
			var retrieved task.Task
			Expect(svc.NewRetrieve().
				Where(task.MatchKeys(t.Key)).
				Entry(&retrieved).
				Exec(ctx, tx)).To(Succeed())
			Expect(retrieved.ConfigHash).To(Equal(t.ConfigHash))
		})
	})

	Describe("Config storage", func() {
		BeforeEach(openTx)
		It("Should reject a task with an unregistered type", func(ctx SpecContext) {
			t := &task.Task{Type: "made_up", Rack: new(testRack.Key), Name: "Bad"}
			Expect(w.Create(ctx, t)).To(MatchError(validate.ErrValidation))
			Expect(w.Create(ctx, t)).To(MatchError(ContainSubstring("made_up")))
		})
		// LabJack read checks its stream rate on validation, and an alert checks its
		// secret on write.
		DescribeTable(
			"Should root a refused config at the config of the task",
			func(ctx SpecContext, taskType string, cfg msgpack.EncodedJSON, field string) {
				Expect(w.Create(ctx, &task.Task{
					Type:   taskType,
					Rack:   new(testRack.Key),
					Name:   "Refused Task",
					Config: cfg,
				})).To(WithTransform(errorPath, Equal([]string{"config", field})))
			},
			Entry("on validation", "labjack_read",
				msgpack.EncodedJSON{"stream_rate": -5}, "stream_rate"),
			Entry("on write", testType,
				msgpack.EncodedJSON{"routing_key": uuid.New().String()}, "routing_key"),
		)
		DescribeTable("Should root a refused config edit at the config of the task",
			func(
				ctx SpecContext,
				taskType string,
				cfg func() msgpack.EncodedJSON,
				field string,
				value any,
			) {
				t := &task.Task{
					Type:   taskType,
					Rack:   new(testRack.Key),
					Name:   "Edited Task",
					Config: cfg(),
				}
				Expect(w.Create(ctx, t)).To(Succeed())
				Expect(w.Apply(ctx, t.Key, task.NewSetAction(task.SetPayload{
					Path:  []string{"config", field},
					Value: value,
				}))).Error().To(WithTransform(errorPath, Equal([]string{"config", field})))
			},
			Entry("on validation", "labjack_read", func() msgpack.EncodedJSON {
				return msgpack.EncodedJSON{
					"device":      ljDevice.String(),
					"sample_rate": 50,
				}
			}, "stream_rate", -5),
			Entry("on write", testType, func() msgpack.EncodedJSON {
				return msgpack.EncodedJSON{"routing_key": routingKey1}
			}, "routing_key", uuid.New().String()),
		)
		It(
			"Should keep a config edit error that names no path as it is",
			func(ctx SpecContext) {
				t := &task.Task{
					Type:   testType,
					Rack:   new(testRack.Key),
					Name:   "Edited Task",
					Config: msgpack.EncodedJSON{"routing_key": routingKey1},
				}
				Expect(w.Create(ctx, t)).To(Succeed())
				Expect(w.Apply(ctx, t.Key, task.NewSetAction(task.SetPayload{
					Path:  []string{"config", "made_up"},
					Value: 1,
				}))).Error().To(SatisfyAll(
					MatchError(ContainSubstring("the path names no editable field")),
					WithTransform(errorPath, BeNil()),
				))
			},
		)
		DescribeTable(
			"Should refuse an action whose payload does not match its type",
			func(ctx SpecContext, act task.Action, msg string) {
				t := &task.Task{
					Type:   testType,
					Rack:   new(testRack.Key),
					Name:   "Edited Task",
					Config: msgpack.EncodedJSON{"routing_key": routingKey1},
				}
				Expect(w.Create(ctx, t)).To(Succeed())
				Expect(w.Apply(ctx, t.Key, act)).Error().
					To(MatchError(ContainSubstring(msg)))
				var stored task.Task
				Expect(svc.NewRetrieve().
					Where(task.MatchKeys(t.Key)).
					Entry(&stored).
					Exec(ctx, tx)).To(Succeed())
				Expect(stored.Config).To(HaveKeyWithValue("routing_key", routingKey1))
			},
			Entry("a create that carries a set", task.Action{
				Type: task.ActionTypeCreate,
				Set: &task.SetPayload{
					Path:  []string{"config", "routing_key"},
					Value: routingKey2,
				},
			}, `variant "create"`),
			Entry("a set that carries a remove", task.Action{
				Type: task.ActionTypeSet,
				Remove: &task.RemovePayload{
					Path: []string{"config"},
					Key:  "routing_key",
				},
			}, `variant "set"`),
		)
		It(
			"Should store the config as a record under the task's key",
			func(ctx SpecContext) {
				t := &task.Task{
					Type:   testType,
					Rack:   new(testRack.Key),
					Name:   "Stored Config Task",
					Config: msgpack.EncodedJSON{"routing_key": routingKey1},
				}
				Expect(w.Create(ctx, t)).To(Succeed())
				store := MustBeOK(configs.Store(testType))
				data := MustSucceed(store.Read(ctx, tx, t.Key))
				Expect(data).To(HaveKeyWithValue("routing_key", routingKey1))
				Expect(t.Config).To(HaveKeyWithValue("routing_key", routingKey1))
			},
		)
		It("Should refuse a task whose key exists", func(ctx SpecContext) {
			t := &task.Task{
				Type:   testType,
				Rack:   new(testRack.Key),
				Name:   "Existing Task",
				Config: msgpack.EncodedJSON{"routing_key": routingKey1},
			}
			Expect(w.Create(ctx, t)).To(Succeed())
			again := &task.Task{
				Key:    t.Key,
				Type:   testType,
				Rack:   new(testRack.Key),
				Name:   "Again",
				Config: msgpack.EncodedJSON{"routing_key": routingKey2},
			}
			Expect(w.Create(ctx, again)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("task %s already exists", t.Key)),
			))
			var res task.Task
			Expect(svc.NewRetrieve().
				Where(task.MatchKeys(t.Key)).
				Entry(&res).
				Exec(ctx, tx)).To(Succeed())
			Expect(res.Name).To(Equal("Existing Task"))
			Expect(res.ConfigHash).To(Equal(t.ConfigHash))
			Expect(res.Config).To(HaveKeyWithValue("routing_key", routingKey1))
		})
		It(
			"Should compose the stored config on retrieve",
			func(ctx SpecContext) {
				t := &task.Task{
					Type:   testType,
					Rack:   new(testRack.Key),
					Name:   "Composed Task",
					Config: msgpack.EncodedJSON{"routing_key": routingKey1},
				}
				Expect(w.Create(ctx, t)).To(Succeed())
				var res task.Task
				Expect(svc.NewRetrieve().
					Where(task.MatchKeys(t.Key)).
					Entry(&res).
					Exec(ctx, tx)).To(Succeed())
				Expect(res.Config).To(HaveKeyWithValue("routing_key", routingKey1))
				Expect(res.Config).To(HaveKey("key"))
			},
		)
		It(
			"Should delete the config record with the task",
			func(ctx SpecContext) {
				t := &task.Task{
					Type:   testType,
					Rack:   new(testRack.Key),
					Name:   "Deleted Record Task",
					Config: msgpack.EncodedJSON{"routing_key": routingKey1},
				}
				Expect(w.Create(ctx, t)).To(Succeed())
				Expect(w.Delete(ctx, t.Key, false)).To(Succeed())
				store := MustBeOK(configs.Store(testType))
				Expect(
					store.Read(ctx, tx, t.Key),
				).Error().To(MatchError(query.ErrNotFound))
			},
		)
	})

	Describe("DisableAutoStarts", func() {
		BeforeEach(openTx)
		It("Should turn off auto start, store the hash, and name the task", func(
			ctx SpecContext,
		) {
			create := func(name string, start bool) *task.Task {
				GinkgoHelper()
				t := &task.Task{
					Type: testType,
					Rack: new(testRack.Key),
					Name: name,
					Config: msgpack.EncodedJSON{
						"routing_key": routingKey1,
						"auto_start":  start,
					},
				}
				Expect(w.Create(ctx, t)).To(Succeed())
				return t
			}
			starts := create("starts_alone", true)
			create("waits_already", false)
			Expect(svc.DisableAutoStarts(ctx, tx)).To(Succeed())
			store := MustBeOK(configs.Store(testType))
			Expect(store.Read(ctx, tx, starts.Key)).
				To(HaveKeyWithValue("auto_start", false))
			var stored task.Task
			Expect(svc.NewRetrieve().Where(task.MatchKeys(starts.Key)).
				Entry(&stored).Exec(ctx, tx)).To(Succeed())
			Expect(stored.ConfigHash).To(SatisfyAll(
				Not(Equal(starts.ConfigHash)),
				Equal(MustSucceed(store.Hash(ctx, tx, starts.Key))),
			))
			var report status.Status[any]
			Expect(stat.NewRetrieve[any]().
				Where(status.MatchKeys[any]("task_auto_start")).
				Entry(&report).Exec(ctx, tx)).To(Succeed())
			Expect(report.Description).To(SatisfyAll(
				ContainSubstring("starts_alone"),
				Not(ContainSubstring("waits_already")),
			))
		})
	})

	Describe("CreateMany", func() {
		BeforeEach(openTx)
		It("Should create multiple tasks", func(ctx SpecContext) {
			tasks := []task.Task{
				{
					Type: testType,
					Rack: new(testRack.Key),
					Name: "Task 1",
				},
				{
					Type: testType,
					Rack: new(testRack.Key),
					Name: "Task 2",
				},
			}
			Expect(w.CreateMany(ctx, &tasks)).To(Succeed())

			var retrieved []task.Task
			Expect(svc.NewRetrieve().Where(task.MatchKeys(
				tasks[0].Key,
				tasks[1].Key,
			)).Entries(&retrieved).Exec(ctx, tx)).To(Succeed())
			Expect(retrieved).To(HaveLen(2))
		})
	})

	Describe("Create from a retrieved config", func() {
		It(
			"Should create the same config from a retrieved task",
			func(ctx SpecContext) {
				create := func(t *task.Task) {
					GinkgoHelper()
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).Create(ctx, t)
					})).To(Succeed())
					DeferCleanup(func(ctx SpecContext) {
						Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
							return svc.NewWriter(tx).Delete(ctx, t.Key, true)
						})).To(Succeed())
					})
				}
				retrieveConfig := func(key task.Key) msgpack.EncodedJSON {
					GinkgoHelper()
					var t task.Task
					Expect(svc.NewRetrieve().
						Where(task.MatchKeys(key)).
						Entry(&t).
						Exec(ctx, db)).To(Succeed())
					delete(t.Config, "key")
					return t.Config
				}
				orig := &task.Task{
					Type: testType,
					Rack: new(testRack.Key),
					Name: "Original",
					Config: msgpack.EncodedJSON{
						"plain_routing_key": "plain-key",
						"alerts": []any{
							map[string]any{"key": "a", "status": stA},
						},
					},
				}
				create(orig)
				stored := retrieveConfig(orig.Key)
				Expect(stored).ToNot(HaveKey("plain_routing_key"))
				Expect(stored).To(HaveKey("routing_key"))
				copied := &task.Task{
					Type:   testType,
					Rack:   new(testRack.Key),
					Name:   "Copied",
					Config: maps.Clone(stored),
				}
				create(copied)
				Expect(retrieveConfig(copied.Key)).To(Equal(stored))
			},
		)
	})

	Describe("Dispatch", func() {
		// Each dispatch commits in a transaction of its own, so its tasks commit too
		// and are deleted after each spec.
		createCommitted := func(ctx context.Context, t *task.Task) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, t)
			})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Delete(ctx, t.Key, true)
				})).To(Succeed())
			})
		}
		var alerts *task.Task
		BeforeEach(func(ctx SpecContext) {
			alerts = &task.Task{
				Type: testType,
				Rack: new(testRack.Key),
				Name: "Alerts",
				Config: msgpack.EncodedJSON{
					"routing_key": routingKey1,
					"alerts":      []any{map[string]any{"key": "a", "status": stA}},
				},
			}
			createCommitted(ctx, alerts)
		})
		set := func(path []string, value any) task.Action {
			return task.NewSetAction(task.SetPayload{Path: path, Value: value})
		}
		dispatch := func(
			ctx context.Context,
			key task.Key,
			dispatchKey string,
			acts []task.Action,
		) ([]task.Action, error) {
			var added []task.Action
			if err := db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				added, err = svc.NewWriter(tx).
					WithDispatchKey(dispatchKey).
					Apply(ctx, key, acts...)
				return err
			}); err != nil {
				return nil, err
			}
			return added, nil
		}
		retrieve := func(ctx context.Context, key task.Key) task.Task {
			GinkgoHelper()
			var res task.Task
			Expect(svc.NewRetrieve().
				Where(task.MatchKeys(key)).
				Entry(&res).
				Exec(ctx, db)).To(Succeed())
			return res
		}
		expectUnchanged := func(ctx context.Context) {
			GinkgoHelper()
			res := retrieve(ctx, alerts.Key)
			Expect(res.Name).To(Equal(alerts.Name))
			Expect(res.Config).To(Equal(alerts.Config))
			Expect(res.ConfigHash).To(Equal(alerts.ConfigHash))
		}

		It("Should give the config hook the name that the batch sets", func(
			ctx SpecContext,
		) {
			named := &task.Task{
				Type:   namedType,
				Rack:   new(testRack.Key),
				Name:   "Before",
				Config: msgpack.EncodedJSON{"group": "pumps"},
			}
			createCommitted(ctx, named)
			names = nil
			MustSucceed(dispatch(ctx, named.Key, "dk", []task.Action{
				set([]string{"name"}, "After"),
				set([]string{"config", "group"}, "valves"),
			}))
			Expect(names).To(Equal([]string{"After"}))
		})

		It("Should store the new config and its hash", func(ctx SpecContext) {
			MustSucceed(dispatch(ctx, alerts.Key, "dk", []task.Action{
				set([]string{"config", "routing_key"}, routingKey2),
			}))
			res := retrieve(ctx, alerts.Key)
			Expect(res.Config["routing_key"]).To(Equal(routingKey2))
			Expect(res.ConfigHash).ToNot(Equal(alerts.ConfigHash))
		})

		It("Should hash the config as a create of the same config does", func(
			ctx SpecContext,
		) {
			MustSucceed(dispatch(ctx, alerts.Key, "dk", []task.Action{
				set([]string{"config", "routing_key"}, routingKey2),
			}))
			same := &task.Task{
				Type: testType,
				Rack: new(testRack.Key),
				Name: "Same",
				Config: msgpack.EncodedJSON{
					"routing_key": routingKey2,
					"alerts":      []any{map[string]any{"key": "a", "status": stA}},
				},
			}
			createCommitted(ctx, same)
			Expect(same.ConfigHash).To(Equal(retrieve(ctx, alerts.Key).ConfigHash))
		})

		It("Should apply list actions to the config", func(ctx SpecContext) {
			MustSucceed(dispatch(ctx, alerts.Key, "dk", []task.Action{
				task.NewInsertAction(task.InsertPayload{
					Path:  []string{"config", "alerts"},
					Value: map[string]any{"key": "b", "status": stB},
					After: new("a"),
				}),
				task.NewMoveAction(task.MovePayload{
					Path: []string{"config", "alerts"},
					Key:  "b",
				}),
				task.NewRemoveAction(task.RemovePayload{
					Path: []string{"config", "alerts"},
					Key:  "a",
				}),
			}))
			res := retrieve(ctx, alerts.Key)
			Expect(res.Config["alerts"]).To(HaveExactElements(
				HaveKeyWithValue("key", "b"),
			))
		})

		It("Should set a field of a list entry by its key", func(ctx SpecContext) {
			MustSucceed(dispatch(ctx, alerts.Key, "dk", []task.Action{
				set([]string{"config", "alerts", "a", "status"}, stB),
			}))
			Expect(retrieve(ctx, alerts.Key).Config["alerts"]).To(HaveExactElements(
				SatisfyAll(
					HaveKeyWithValue("key", "a"),
					HaveKeyWithValue("status", stB),
				),
			))
		})

		It("Should do nothing for a path through a missing list entry", func(
			ctx SpecContext,
		) {
			computed := MustSucceed(dispatch(ctx, alerts.Key, "dk", []task.Action{
				set([]string{"config", "alerts", "z", "status"}, stB),
			}))
			Expect(computed).To(Equal([]task.Action{
				set([]string{"config_hash"}, alerts.ConfigHash),
			}))
			expectUnchanged(ctx)
		})

		It("Should leave the config and its hash alone for a rename", func(
			ctx SpecContext,
		) {
			computed := MustSucceed(dispatch(ctx, alerts.Key, "dk", []task.Action{
				set([]string{"name"}, "Renamed"),
			}))
			Expect(computed).To(BeEmpty())
			res := retrieve(ctx, alerts.Key)
			Expect(res.Config).To(Equal(alerts.Config))
			Expect(res.ConfigHash).To(Equal(alerts.ConfigHash))
		})

		It("Should rename the task and its status", func(ctx SpecContext) {
			MustSucceed(dispatch(ctx, alerts.Key, "dk", []task.Action{
				set([]string{"name"}, "Renamed"),
			}))
			Expect(retrieve(ctx, alerts.Key).Name).To(Equal("Renamed"))
			var renamed task.Status
			Expect(stat.NewRetrieve[task.StatusDetails]().
				Where(status.MatchOwners[task.StatusDetails](alerts.ResourceID())).
				Entry(&renamed).
				Exec(ctx, db)).To(Succeed())
			Expect(renamed.Name).To(Equal("Renamed"))
		})

		It("Should rename a task that has no status", func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return stat.NewWriter(tx).DeleteOwned(ctx, alerts.ResourceID())
			})).
				To(Succeed())
			MustSucceed(dispatch(ctx, alerts.Key, "dk", []task.Action{
				set([]string{"name"}, "Renamed"),
			}))
			Expect(retrieve(ctx, alerts.Key).Name).To(Equal("Renamed"))
		})

		It("Should move the task to another rack", func(ctx SpecContext) {
			other := &rack.Rack{Name: "Other Rack"}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return rackService.NewWriter(tx).Create(ctx, other)
			})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return rackService.NewWriter(tx).Delete(ctx, nil, other.Key)
				})).To(Succeed())
			})
			MustSucceed(dispatch(ctx, alerts.Key, "dk", []task.Action{
				set([]string{"rack"}, other.Key),
			}))
			Expect(retrieve(ctx, alerts.Key).Rack).To(HaveValue(Equal(other.Key)))
		})

		It("Should apply none of the actions when one fails", func(ctx SpecContext) {
			Expect(dispatch(ctx, alerts.Key, "dk", []task.Action{
				set([]string{"config", "routing_key"}, routingKey2),
				set([]string{"type"}, "arc"),
			})).Error().To(MatchError(validate.ErrValidation))
			expectUnchanged(ctx)
		})

		It("Should reject a member the config does not declare", func(
			ctx SpecContext,
		) {
			Expect(dispatch(ctx, alerts.Key, "dk", []task.Action{
				set([]string{"config", "routng_key"}, routingKey2),
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("the path names no editable field")),
			))
			expectUnchanged(ctx)
		})

		It("Should reject a config that fails validation", func(ctx SpecContext) {
			arcTask := &task.Task{
				Type:   arctask.Type,
				Rack:   new(testRack.Key),
				Name:   "Arc",
				Config: msgpack.EncodedJSON{"arc_key": testArc.String()},
			}
			createCommitted(ctx, arcTask)
			Expect(dispatch(ctx, arcTask.Key, "dk", []task.Action{
				set([]string{"config", "performance"}, "BOGUS"),
			})).Error().
				To(MatchError(ContainSubstring("invalid performance: BOGUS")))
		})

		It("Should reject an empty name", func(ctx SpecContext) {
			Expect(dispatch(ctx, alerts.Key, "dk", []task.Action{
				set([]string{"name"}, ""),
			})).Error().To(MatchError(ContainSubstring("name: required")))
			expectUnchanged(ctx)
		})

		It("Should reject a create", func(ctx SpecContext) {
			overwritten := *alerts
			overwritten.Name = "Overwritten"
			Expect(dispatch(ctx, alerts.Key, "dk", []task.Action{
				task.NewCreateAction(task.CreatePayload{Task: overwritten}),
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("only the Core dispatches a task create")),
			))
			expectUnchanged(ctx)
		})

		It("Should return not found for a missing task", func(ctx SpecContext) {
			Expect(dispatch(ctx, uuid.New(), "dk", []task.Action{
				set([]string{"name"}, "Renamed"),
			})).Error().To(MatchError(query.ErrNotFound))
		})

		It("Should broadcast and return a set of the new config hash", func(
			ctx SpecContext,
		) {
			frames := collect()
			acts := []task.Action{set([]string{"config", "routing_key"}, routingKey2)}
			computed := MustSucceed(dispatch(ctx, alerts.Key, "dk-1", acts))
			hash := retrieve(ctx, alerts.Key).ConfigHash
			Expect(
				computed,
			).To(Equal([]task.Action{set([]string{"config_hash"}, hash)}))
			Expect(*frames).To(HaveLen(1))
			f := (*frames)[0]
			Expect(f.Key).To(Equal(alerts.Key))
			Expect(f.DispatchKey).To(Equal("dk-1"))
			Expect(f.Seq).To(BeNumerically(">", 0))
			Expect(f.Actions).To(Equal(slices.Concat(acts, computed)))
		})

		It(
			"Should broadcast and return the stored config when it fills a default",
			func(
				ctx SpecContext,
			) {
				arcTask := &task.Task{
					Type: arctask.Type,
					Rack: new(testRack.Key),
					Name: "Arc",
					Config: msgpack.EncodedJSON{
						"arc_key":     testArc.String(),
						"performance": "high",
					},
				}
				createCommitted(ctx, arcTask)
				frames := collect()
				acts := []task.Action{task.NewRemoveAction(task.RemovePayload{
					Path: []string{"config"},
					Key:  "performance",
				})}
				computed := MustSucceed(dispatch(ctx, arcTask.Key, "dk", acts))
				stored := retrieve(ctx, arcTask.Key)
				Expect(stored.Config).To(HaveKeyWithValue("performance", "auto"))
				Expect(computed).To(Equal([]task.Action{
					set([]string{"config"}, stored.Config),
					set([]string{"config_hash"}, stored.ConfigHash),
				}))
				Expect(*frames).To(HaveLen(1))
				Expect((*frames)[0].Actions).To(Equal(slices.Concat(acts, computed)))
			},
		)

		It("Should not broadcast a rejected dispatch", func(ctx SpecContext) {
			frames := collect()
			Expect(dispatch(ctx, alerts.Key, "dk", []task.Action{
				set([]string{"type"}, "arc"),
			})).Error().To(MatchError(validate.ErrValidation))
			Expect(*frames).To(BeEmpty())
		})

		It("Should hash and broadcast a config that a status delete detaches", func(
			ctx SpecContext,
		) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return stat.NewWriter(tx).Set(ctx, &status.Status[any]{
					Key:     stDetach,
					Name:    stDetach,
					Variant: status.VariantInfo,
					Time:    telem.Now(),
				})
			})).To(Succeed())
			detached := &task.Task{
				Type: testType,
				Rack: new(testRack.Key),
				Name: "Detached",
				Config: msgpack.EncodedJSON{
					"routing_key": routingKey1,
					"alerts": []any{
						map[string]any{"key": "a", "status": stDetach},
					},
				},
			}
			createCommitted(ctx, detached)
			frames := collect()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return stat.NewWriter(tx).Delete(ctx, stDetach)
			})).To(Succeed())
			stored := retrieve(ctx, detached.Key)
			Expect(stored.Config["alerts"]).To(HaveExactElements(
				HaveKeyWithValue("status", ""),
			))
			twin := &task.Task{
				Type:   testType,
				Rack:   new(testRack.Key),
				Name:   "Twin",
				Config: stored.Config,
			}
			Expect(svc.NewWriter(DeferClose(db.OpenTx())).Create(ctx, twin)).
				To(Succeed())
			Expect(stored.ConfigHash).To(Equal(twin.ConfigHash))
			Expect(stored.ConfigHash).ToNot(Equal(detached.ConfigHash))
			Expect(*frames).To(HaveLen(1))
			Expect((*frames)[0].Key).To(Equal(detached.Key))
			Expect((*frames)[0].Actions).To(Equal([]task.Action{
				set([]string{"config"}, stored.Config),
				set([]string{"config_hash"}, stored.ConfigHash),
			}))
		})

		Describe("A config whose hash covers a record it uses", func() {
			var (
				watched *task.Task
				store   config.Store
			)
			stored := func(ctx context.Context) string {
				GinkgoHelper()
				return retrieve(ctx, watched.Key).ConfigHash
			}
			current := func(ctx context.Context) string {
				GinkgoHelper()
				return MustSucceed(store.Hash(ctx, db, watched.Key))
			}
			BeforeEach(func(ctx SpecContext) {
				store = MustBeOK(configs.Store(watchedType))
				setStatus(ctx, db, stat, stWatch, "a")
				watched = &task.Task{
					Type:   watchedType,
					Rack:   new(testRack.Key),
					Name:   "Watched",
					Config: msgpack.EncodedJSON{"device": stWatch},
				}
				createCommitted(ctx, watched)
			})

			It("Should store a hash that covers the record on create", func(
				ctx SpecContext,
			) {
				Expect(stored(ctx)).To(Equal(current(ctx)))
			})

			It("Should store a hash that covers the record on a config edit", func(
				ctx SpecContext,
			) {
				setStatus(ctx, db, stat, stOther, "b")
				Expect(dispatch(ctx, watched.Key, "dk", []task.Action{
					set([]string{"config", "device"}, stOther),
				})).Error().ToNot(HaveOccurred())
				Expect(stored(ctx)).ToNot(Equal(watched.ConfigHash))
				Expect(stored(ctx)).To(Equal(current(ctx)))
			})

			It("Should store and broadcast a new hash when the record changes", func(
				ctx SpecContext,
			) {
				frames := collect()
				setStatus(ctx, db, stat, stWatch, "b")
				Expect(stored(ctx)).ToNot(Equal(watched.ConfigHash))
				Expect(stored(ctx)).To(Equal(current(ctx)))
				Expect(*frames).To(HaveLen(1))
				Expect((*frames)[0].Key).To(Equal(watched.Key))
				Expect((*frames)[0].Actions).To(Equal([]task.Action{
					set([]string{"config_hash"}, stored(ctx)),
				}))
			})

			It("Should not broadcast when the record's change leaves the hash", func(
				ctx SpecContext,
			) {
				frames := collect()
				setStatus(ctx, db, stat, stWatch, "a")
				Expect(stored(ctx)).To(Equal(watched.ConfigHash))
				Expect(*frames).To(BeEmpty())
			})

			// taskStatus returns the status of the watched task.
			taskStatus := func(ctx context.Context) task.Status {
				GinkgoHelper()
				var st task.Status
				Expect(stat.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](watched.ResourceID())).
					Entry(&st).
					Exec(ctx, db)).To(Succeed())
				return st
			}
			// setTaskStatus stores st as the status of the watched task.
			setTaskStatus := func(ctx context.Context, st task.Status) {
				GinkgoHelper()
				st.Key = taskStatus(ctx).Key
				st.Owner = new(watched.ResourceID())
				st.Name = watched.Name
				st.Time = telem.Now()
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return stat.NewWriter(tx).Set(ctx, &st)
				})).To(Succeed())
			}
			const unfitDescription = "The status of the device is broken. Change " +
				"the config, then deploy the task."

			It("Should report a record write that the config no longer fits on the "+
				"task status", func(ctx SpecContext) {
				frames := collect()
				setStatus(ctx, db, stat, stWatch, brokenMessage)
				Expect(stored(ctx)).To(Equal(current(ctx)))
				Expect(*frames).To(HaveLen(1))
				st := taskStatus(ctx)
				Expect(st.Variant).To(Equal(status.VariantError))
				Expect(st.Message).To(Equal("Task cannot start"))
				Expect(st.Description).To(Equal(unfitDescription))
			})

			It("Should report a config edit that does not fit on a task that was "+
				"never deployed", func(ctx SpecContext) {
				setStatus(ctx, db, stat, stOther, brokenMessage)
				Expect(dispatch(ctx, watched.Key, "dk", []task.Action{
					set([]string{"config", "device"}, stOther),
				})).Error().ToNot(HaveOccurred())
				st := taskStatus(ctx)
				Expect(st.Variant).To(Equal(status.VariantError))
				Expect(st.Message).To(Equal("Task cannot start"))
				Expect(st.Description).To(Equal(unfitDescription))
				Expect(st.Details.ConfigHash).To(BeEmpty())
			})

			It("Should keep the details of a running instance in the error", func(
				ctx SpecContext,
			) {
				// A running status that names the test rack ends its outage, so the
				// monitor copies a new outage onto running tasks. The frozen clock
				// holds it off until the checks end, and the wait keeps it out of later
				// specs.
				frozenNow.Store(int64(telem.Now()))
				DeferCleanup(func() { frozenNow.Store(0) })
				details := task.StatusDetails{
					Running:    true,
					ConfigHash: watched.ConfigHash,
					Rack:       new(testRack.Key),
				}
				setTaskStatus(ctx, task.Status{
					Variant: status.VariantSuccess,
					Message: "Task running",
					Details: details,
				})
				setStatus(ctx, db, stat, stWatch, brokenMessage)
				st := taskStatus(ctx)
				Expect(st.Variant).To(Equal(status.VariantError))
				Expect(st.Description).To(Equal(
					"The task still runs its last deployed config. " + unfitDescription,
				))
				Expect(st.Details).To(Equal(details))
				frozenNow.Store(0)
				Eventually(func(g Gomega) {
					g.Expect(taskStatus(ctx).Message).
						To(Equal("Task stopped responding"))
				}).Should(Succeed())
			})

			It("Should restore the placeholder once the config of a task that was "+
				"never deployed fits again", func(ctx SpecContext) {
				setStatus(ctx, db, stat, stWatch, brokenMessage)
				setStatus(ctx, db, stat, stWatch, "c")
				st := taskStatus(ctx)
				Expect(st.Variant).To(Equal(status.VariantDisabled))
				Expect(st.Message).To(Equal("Task not deployed"))
			})

			DescribeTable("Should name the state of a deployed task once its config "+
				"fits again",
				func(
					ctx SpecContext,
					running bool,
					message string,
					variant status.Variant,
					expected, description string,
				) {
					setTaskStatus(ctx, task.Status{
						Variant: status.VariantSuccess,
						Message: "Task running",
						Details: task.StatusDetails{
							Running:    running,
							ConfigHash: watched.ConfigHash,
						},
					})
					setStatus(ctx, db, stat, stWatch, brokenMessage)
					setStatus(ctx, db, stat, stWatch, message)
					st := taskStatus(ctx)
					Expect(st.Variant).To(Equal(variant))
					Expect(st.Message).To(Equal(expected))
					Expect(st.Description).To(Equal(description))
					Expect(st.Details.Running).To(Equal(running))
				},
				Entry("running its current config", true, "a",
					status.VariantSuccess, "Task running", ""),
				Entry("running an older config", true, "c",
					status.VariantSuccess, "Task running",
					"The task still runs its last deployed config. Deploy the task "+
						"to run the new one."),
				Entry("stopped", false, "c", status.VariantInfo, "Task can start",
					"Deploy the task to run the new config."),
			)

			It("Should report a record delete that the config no longer fits, in "+
				"place of an earlier error", func(ctx SpecContext) {
				setStatus(ctx, db, stat, stWatch, brokenMessage)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return stat.NewWriter(tx).Delete(ctx, stWatch)
				})).To(Succeed())
				Expect(MustSucceed(store.Read(ctx, db, watched.Key))).
					ToNot(HaveKey("device"))
				st := taskStatus(ctx)
				Expect(st.Variant).To(Equal(status.VariantError))
				Expect(st.Description).To(Equal("The device names no status. Change " +
					"the config, then deploy the task."))
			})

			It("Should store, return, and broadcast the error status of a created "+
				"config that cannot start", func(ctx SpecContext) {
				setStatus(ctx, db, stat, stWatch, brokenMessage)
				frames := collect()
				created := &task.Task{
					Type:   watchedType,
					Rack:   new(testRack.Key),
					Name:   "Created",
					Config: msgpack.EncodedJSON{"device": stWatch},
					Status: &task.Status{
						Variant: status.VariantSuccess,
						Message: "Task running",
						Time:    telem.Now(),
					},
				}
				createCommitted(ctx, created)
				var st task.Status
				Expect(stat.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](created.ResourceID())).
					Entry(&st).
					Exec(ctx, db)).To(Succeed())
				Expect(st.Variant).To(Equal(status.VariantError))
				Expect(st.Message).To(Equal("Task cannot start"))
				Expect(st.Description).To(Equal(unfitDescription))
				Expect(created.Status).To(HaveValue(Equal(st)))
				Expect(*frames).To(HaveExactElements(HaveField(
					"Actions",
					HaveExactElements(
						HaveField("Create.Task.Status", HaveValue(Equal(st))),
					),
				)))
			})

			It("Should replace the error when a config edit makes the config fit",
				func(ctx SpecContext) {
					setStatus(ctx, db, stat, stWatch, brokenMessage)
					setStatus(ctx, db, stat, stOther, "b")
					Expect(dispatch(ctx, watched.Key, "dk", []task.Action{
						set([]string{"config", "device"}, stOther),
					})).Error().ToNot(HaveOccurred())
					Expect(taskStatus(ctx).Message).To(Equal("Task not deployed"))
				},
			)

			It("Should leave the status of a task whose config fits", func(
				ctx SpecContext,
			) {
				before := taskStatus(ctx)
				setStatus(ctx, db, stat, stWatch, "b")
				Expect(taskStatus(ctx)).To(Equal(before))
			})

			It("Should remove the parts of the config that the record no longer "+
				"holds, and broadcast the config", func(ctx SpecContext) {
				Expect(dispatch(ctx, watched.Key, "dk", []task.Action{
					set([]string{"config", "targets"}, []any{map[string]any{
						"key": "t", "topic": "plant",
					}}),
				})).Error().ToNot(HaveOccurred())
				frames := collect()
				setStatus(ctx, db, stat, stWatch, detachMessage)
				cfg := MustSucceed(store.Read(ctx, db, watched.Key))
				Expect(cfg["targets"]).To(BeEmpty())
				Expect(stored(ctx)).To(Equal(current(ctx)))
				Expect(*frames).To(HaveLen(1))
				Expect((*frames)[0].Actions).To(Equal([]task.Action{
					set([]string{"config"}, cfg),
					set([]string{"config_hash"}, stored(ctx)),
				}))
			})
		})
	})

	It("Should retrieve a task and its config through a snapshot", func(
		ctx SpecContext,
	) {
		t := &task.Task{
			Type:   testType,
			Rack:   new(testRack.Key),
			Name:   "Snapshot Task",
			Config: msgpack.EncodedJSON{"routing_key": routingKey1},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, t)
		})).To(Succeed())
		var res task.Task
		Expect(db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
			return svc.NewRetrieve().Where(task.MatchKeys(t.Key)).Entry(&res).
				Exec(ctx, snap)
		})).To(Succeed())
		Expect(res.Config).To(HaveKeyWithValue("routing_key", routingKey1))
	})

	Describe("Retrieve", func() {
		BeforeEach(openTx)
		It("Should correctly retrieve a task", func(ctx SpecContext) {
			m := &task.Task{
				Type: testType,
				Rack: new(testRack.Key),
				Name: "Test Task",
			}
			Expect(w.Create(ctx, m)).To(Succeed())
			Expect(m.Name).To(Equal("Test Task"))
			var res task.Task
			Expect(
				svc.NewRetrieve().
					Where(task.MatchKeys(m.Key)).
					Entry(&res).
					Exec(ctx, tx),
			).To(Succeed())
			expected := *m
			// The retrieve does not ask for a status; Create returns the one it wrote.
			expected.Status = nil
			Expect(res).To(Equal(expected))
		})

		It("Should resume strictly past the key", func(ctx SpecContext) {
			keys := make([]task.Key, 3)
			for i := range keys {
				t := &task.Task{
					Type: testType,
					Rack: new(testRack.Key),
					Name: fmt.Sprintf("Paged %d", i),
				}
				Expect(w.Create(ctx, t)).To(Succeed())
				keys[i] = t.Key
			}
			// Each key's cursor drops it and the keys before it in storage order.
			counts := lo.Map(keys, func(k task.Key, _ int) int {
				var res []task.Task
				Expect(svc.NewRetrieve().
					Where(task.MatchKeys(keys...)).
					After(k).
					Entries(&res).
					Exec(ctx, tx)).To(Succeed())
				Expect(res).NotTo(ContainElement(HaveField("Key", k)))
				return len(res)
			})
			Expect(counts).To(ConsistOf(0, 1, 2))
		})

		It(
			"Should fail to filter by Arc on a service that cannot match Arcs",
			func(ctx SpecContext) {
				Expect(svc.NewRetrieve().
					Where(task.MatchArcs(testArc)).
					Entries(&[]task.Task{}).
					Exec(ctx, tx)).
					To(MatchError("this task service cannot filter tasks by Arc"))
			},
		)

		It(
			"Should fail to filter by ICD on a service that cannot match ICDs",
			func(ctx SpecContext) {
				Expect(svc.NewRetrieve().
					Where(task.MatchICDs(uuid.New())).
					Entries(&[]task.Task{}).
					Exec(ctx, tx)).
					To(MatchError("this task service cannot filter tasks by ICD"))
			},
		)

		It("Should filter tasks by handle", func(ctx SpecContext) {
			first := &task.Task{
				Type: testType, Rack: new(testRack.Key), Name: "Handle Task A",
			}
			second := &task.Task{
				Type: testType, Rack: new(testRack.Key), Name: "Handle Task B",
			}
			Expect(w.Create(ctx, first)).To(Succeed())
			Expect(w.Create(ctx, second)).To(Succeed())
			var found []task.Task
			Expect(svc.NewRetrieve().
				Where(task.MatchHandles("handle_task_b", "no_such_task")).
				Entries(&found).
				Exec(ctx, tx)).To(Succeed())
			Expect(found).To(HaveLen(1))
			Expect(found[0].Key).To(Equal(second.Key))
		})

		It("Should filter tasks by internal status", func(ctx SpecContext) {
			regular := &task.Task{
				Type: testType,
				Rack: new(testRack.Key),
				Name: "Regular Task 2",
			}
			Expect(w.Create(ctx, regular)).To(Succeed())
			internal := &task.Task{
				Type:     testType,
				Rack:     new(testRack.Key),
				Name:     "Internal Task",
				Internal: true,
			}
			Expect(w.Create(ctx, internal)).To(Succeed())
			var internals []task.Task
			Expect(
				svc.NewRetrieve().
					Where(task.MatchInternal(true)).
					Entries(&internals).
					Exec(ctx, tx),
			).To(Succeed())
			Expect(internals).To(HaveLen(1))
			Expect(internals[0].Name).To(Equal("Internal Task"))
			Expect(internals[0].Internal).To(BeTrue())
			var regulars []task.Task
			Expect(
				svc.NewRetrieve().
					Where(task.MatchInternal(false)).
					Entries(&regulars).
					Exec(ctx, tx),
			).To(Succeed())
			Expect(regulars).ToNot(BeEmpty())
			for _, t := range regulars {
				Expect(t.Internal).To(BeFalse())
			}
		})

		It("Should combine MatchInternal with other filters", func(ctx SpecContext) {
			internal1 := &task.Task{
				Type:     testType,
				Rack:     new(testRack.Key),
				Name:     "Internal Task 1",
				Internal: true,
			}
			Expect(w.Create(ctx, internal1)).To(Succeed())
			internal2 := &task.Task{
				Type:     testType,
				Rack:     new(testRack.Key),
				Name:     "Internal Task 2",
				Internal: true,
			}
			Expect(w.Create(ctx, internal2)).To(Succeed())
			var res task.Task
			Expect(
				svc.NewRetrieve().
					Where(task.And(task.MatchInternal(true), task.MatchNames("Internal Task 1"))).
					Entry(&res).
					Exec(ctx, tx),
			).To(Succeed())
			Expect(res.Name).To(Equal("Internal Task 1"))
			Expect(res.Internal).To(BeTrue())
		})
	})

	Describe("Delete", func() {
		BeforeEach(openTx)
		It(
			"Should correctly delete a task and its associated status",
			func(ctx SpecContext) {
				m := &task.Task{
					Type: testType,
					Rack: new(testRack.Key),
					Name: "Test Task",
				}
				Expect(w.Create(ctx, m)).To(Succeed())
				Expect(w.Delete(ctx, m.Key, false)).To(Succeed())
				Expect(
					svc.NewRetrieve().Where(task.MatchKeys(m.Key)).Exec(ctx, tx),
				).To(MatchError(query.ErrNotFound))
				Expect(stat.NewRetrieve[any]().
					Where(status.MatchOwners[any](m.ResourceID())).
					Entry(new(status.Status[any])).
					Exec(ctx, tx)).To(MatchError(query.ErrNotFound))
			},
		)

		It("Should delete the task's config record", func(ctx SpecContext) {
			m := &task.Task{
				Type:   testType,
				Rack:   new(testRack.Key),
				Name:   "Config Record Task",
				Config: msgpack.EncodedJSON{"routing_key": routingKey1},
			}
			Expect(w.Create(ctx, m)).To(Succeed())
			store := MustBeOK(configs.Store(testType))
			Expect(store.Read(ctx, tx, m.Key)).Error().ToNot(HaveOccurred())
			Expect(w.Delete(ctx, m.Key, false)).To(Succeed())
			Expect(
				store.Read(ctx, tx, m.Key),
			).Error().To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Rack", func() {
		BeforeEach(openTx)
		createRack := func(ctx context.Context) rack.Rack {
			GinkgoHelper()
			r := rack.Rack{Name: "Other Rack"}
			Expect(rackService.NewWriter(tx).Create(ctx, &r)).To(Succeed())
			return r
		}
		exists := func(ctx context.Context, key task.Key) bool {
			GinkgoHelper()
			return MustSucceed(svc.NewRetrieve().
				Where(task.MatchKeys(key)).
				Exists(ctx, tx))
		}

		It("Should delete the internal tasks of a deleted rack", func(ctx SpecContext) {
			r := createRack(ctx)
			internal := &task.Task{
				Type:     testType,
				Rack:     new(r.Key),
				Name:     "Internal Scan Task",
				Internal: true,
			}
			elsewhere := &task.Task{
				Type: testType,
				Rack: new(testRack.Key),
				Name: "Kept",
			}
			Expect(w.Create(ctx, internal)).To(Succeed())
			Expect(w.Create(ctx, elsewhere)).To(Succeed())
			Expect(w.DeleteRacks(ctx, r.Key)).To(Succeed())
			Expect(exists(ctx, internal.Key)).To(BeFalse())
			Expect(exists(ctx, elsewhere.Key)).To(BeTrue())
		})

		It(
			"Should delete the config records of the tasks of a deleted rack",
			func(ctx SpecContext) {
				r := createRack(ctx)
				t := &task.Task{
					Type:     testType,
					Rack:     new(r.Key),
					Name:     "Internal Scan Task",
					Internal: true,
				}
				Expect(w.Create(ctx, t)).To(Succeed())
				store := MustBeOK(configs.Store(testType))
				MustSucceed(store.Read(ctx, tx, t.Key))
				Expect(w.DeleteRacks(ctx, r.Key)).To(Succeed())
				Expect(store.Read(ctx, tx, t.Key)).Error().
					To(MatchError(query.ErrNotFound))
			},
		)

		It(
			"Should refuse to delete a rack that holds a task that is not internal",
			func(ctx SpecContext) {
				r := createRack(ctx)
				t := &task.Task{Type: testType, Rack: new(r.Key), Name: "User Task"}
				Expect(w.Create(ctx, t)).To(Succeed())
				Expect(w.DeleteRacks(ctx, r.Key)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						"cannot delete rack Other Rack because it still holds tasks",
					)),
				))
				Expect(exists(ctx, t.Key)).To(BeTrue())
				Expect(rackService.NewRetrieve().
					Where(rack.MatchKeys(r.Key)).
					Exists(ctx, tx)).To(BeTrue())
			},
		)

		It("Should refuse a task on a rack that does not exist", func(ctx SpecContext) {
			t := &task.Task{
				Type: testType,
				Rack: new(rack.NewKey(1, 999)),
				Name: "Lost",
			}
			Expect(w.Create(ctx, t)).To(MatchError(fmt.Sprintf(
				"rack: rack %d does not exist: validation error",
				rack.NewKey(1, 999),
			)))
		})

		It("Should store a draft with no rack", func(ctx SpecContext) {
			t := &task.Task{Type: testType, Name: "Draft"}
			Expect(w.Create(ctx, t)).To(Succeed())
			Expect(exists(ctx, t.Key)).To(BeTrue())
		})

		It("Should refuse a task on rack zero", func(ctx SpecContext) {
			t := &task.Task{Type: testType, Rack: new(rack.Key(0)), Name: "Zero"}
			Expect(w.Create(ctx, t)).To(MatchError(validate.ErrValidation))
			Expect(exists(ctx, t.Key)).To(BeFalse())
		})

		It("Should find the drafts with no rack", func(ctx SpecContext) {
			r := createRack(ctx)
			draft := &task.Task{Type: testType, Name: "Draft"}
			onRack := &task.Task{Type: testType, Rack: new(r.Key), Name: "On Rack"}
			Expect(w.Create(ctx, draft)).To(Succeed())
			Expect(w.Create(ctx, onRack)).To(Succeed())
			keys := func(f task.Filter) []task.Key {
				GinkgoHelper()
				var res []task.Task
				Expect(svc.NewRetrieve().Where(f).Entries(&res).Exec(ctx, tx)).
					To(Succeed())
				return lo.Map(res, func(t task.Task, _ int) task.Key { return t.Key })
			}
			Expect(keys(task.MatchOnRack(false))).To(And(
				ContainElement(draft.Key),
				Not(ContainElement(onRack.Key)),
			))
			Expect(keys(task.MatchOnRack(true))).To(And(
				ContainElement(onRack.Key),
				Not(ContainElement(draft.Key)),
			))
			Expect(keys(task.MatchRacks(r.Key))).To(Equal([]task.Key{onRack.Key}))
		})

		It("Should find the tasks on a rack", func(ctx SpecContext) {
			r := createRack(ctx)
			t := &task.Task{Type: testType, Rack: new(r.Key), Name: "On Rack"}
			Expect(w.Create(ctx, t)).To(Succeed())
			var res []task.Task
			Expect(svc.NewRetrieve().
				Where(task.MatchRacks(r.Key)).
				Entries(&res).
				Exec(ctx, tx)).To(Succeed())
			Expect(res).To(HaveLen(1))
			Expect(res[0].Key).To(Equal(t.Key))
		})
	})

	Describe("Status", func() {
		BeforeEach(openTx)
		It(
			"Should create a not-deployed status when creating a task",
			func(ctx SpecContext) {
				m := &task.Task{
					Type: testType,
					Rack: new(testRack.Key),
					Name: "Status Test Task",
				}
				Expect(w.Create(ctx, m)).To(Succeed())

				var taskStatus task.Status
				Expect(stat.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](m.ResourceID())).
					Entry(&taskStatus).
					Exec(ctx, tx)).To(Succeed())
				Expect(taskStatus.Variant).To(Equal(status.VariantDisabled))
				Expect(
					taskStatus.Message,
				).To(Equal("Task not deployed"))
				Expect(taskStatus.Owner).To(HaveValue(Equal(m.ResourceID())))
			},
		)

		It(
			"Should use the provided status when creating a task",
			func(ctx SpecContext) {
				providedStatus := &task.Status{
					Variant:     status.VariantSuccess,
					Message:     "Custom task status",
					Description: "Task is running",
					Time:        telem.Now(),
					Details: task.StatusDetails{
						Running: true,
					},
				}
				m := &task.Task{
					Type:   testType,
					Rack:   new(testRack.Key),
					Name:   "Task with custom status",
					Status: providedStatus,
				}
				Expect(w.Create(ctx, m)).To(Succeed())

				var taskStatus task.Status
				Expect(stat.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](m.ResourceID())).
					Entry(&taskStatus).
					Exec(ctx, tx)).To(Succeed())
				Expect(taskStatus.Variant).To(Equal(status.VariantSuccess))
				Expect(taskStatus.Message).To(Equal("Custom task status"))
				Expect(taskStatus.Description).To(Equal("Task is running"))
				Expect(taskStatus.Owner).To(HaveValue(Equal(m.ResourceID())))
				// Name should be auto-filled
				Expect(taskStatus.Name).To(Equal(m.Name))
				// Provided details should be preserved
				Expect(taskStatus.Details.Running).To(BeTrue())
			},
		)

		It(
			"Should return a validation error if provided status has empty variant",
			func(ctx SpecContext) {
				providedStatus := &task.Status{
					Time:    telem.Now(),
					Message: "Status with no variant",
				}
				m := &task.Task{
					Type:   testType,
					Rack:   new(testRack.Key),
					Name:   "Task with invalid status",
					Status: providedStatus,
				}
				Expect(
					w.Create(ctx, m),
				).Error().
					To(MatchError(ContainSubstring("variant")))
			},
		)
		It(
			"Should not write a provided status over the status of another task",
			func(ctx SpecContext) {
				a := &task.Task{Type: testType, Rack: new(testRack.Key), Name: "A"}
				Expect(w.Create(ctx, a)).To(Succeed())
				b := &task.Task{
					Type: testType,
					Rack: new(testRack.Key),
					Name: "B",
					Status: &task.Status{
						Key:     a.Status.Key,
						Variant: status.VariantSuccess,
						Message: "forged",
						Time:    telem.Now(),
					},
				}
				Expect(w.Create(ctx, b)).To(Succeed())
				var aStatus, bStatus task.Status
				Expect(stat.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](a.ResourceID())).
					Entry(&aStatus).
					Exec(ctx, tx)).To(Succeed())
				Expect(aStatus.Message).To(Equal("Task not deployed"))
				Expect(stat.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](b.ResourceID())).
					Entry(&bStatus).
					Exec(ctx, tx)).To(Succeed())
				Expect(bStatus.Message).To(Equal("forged"))
				Expect(bStatus.Key).ToNot(Equal(aStatus.Key))
			},
		)

		It(
			"Should keep a live status when an apply renames the task",
			func(ctx SpecContext) {
				t := &task.Task{
					Type: testType,
					Rack: new(testRack.Key),
					Name: "Before Task",
					Status: &task.Status{
						Variant: status.VariantSuccess,
						Message: "Task is running",
						Time:    telem.Now(),
					},
				}
				Expect(w.Create(ctx, t)).To(Succeed())

				MustSucceed(w.Apply(ctx, t.Key, task.NewSetAction(task.SetPayload{
					Path:  []string{"name"},
					Value: "After Task",
				})))

				var renamed task.Status
				Expect(stat.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](t.ResourceID())).
					Entry(&renamed).
					Exec(ctx, tx)).To(Succeed())
				Expect(renamed.Name).To(Equal("After Task"))
				Expect(renamed.Message).To(Equal("Task is running"))
			},
		)

		It(
			"Should return the status it wrote for a new task",
			func(ctx SpecContext) {
				m := &task.Task{
					Type: testType,
					Rack: new(testRack.Key),
					Name: "Returned Status Task",
				}
				Expect(w.Create(ctx, m)).To(Succeed())
				Expect(m.Status).ToNot(BeNil())
				Expect(m.Status.Variant).To(Equal(status.VariantDisabled))
				Expect(
					m.Status.Message,
				).To(Equal("Task not deployed"))
				Expect(m.Status.Owner).To(HaveValue(Equal(m.ResourceID())))
			},
		)
	})

	Describe("Suspect Rack", func() {
		retrieveStatus := func(ctx context.Context, t *task.Task) task.Status {
			GinkgoHelper()
			var got task.Status
			Expect(stat.NewRetrieve[task.StatusDetails]().
				Where(status.MatchOwners[task.StatusDetails](t.ResourceID())).
				Entry(&got).
				Exec(ctx, db)).To(Succeed())
			return got
		}

		It(
			"Should copy the rack's problem onto a running task",
			func(ctx SpecContext) {
				// The rack and its tasks commit together, so the rack cannot go silent
				// before the tasks exist.
				createTx := db.OpenTx()
				defer func() { Expect(createTx.Close()).To(Succeed()) }()
				r := rack.Rack{Name: "suspect rack"}
				Expect(rackService.NewWriter(createTx).Create(ctx, &r)).To(Succeed())
				t := &task.Task{
					Type: testType,
					Rack: new(r.Key),
					Name: "Suspect Task",
					Status: &task.Status{
						Variant: status.VariantSuccess,
						Message: "Task is running",
						Time:    telem.Now(),
						Details: task.StatusDetails{
							Running:    true,
							ConfigHash: "deployed",
						},
					},
				}
				Expect(svc.NewWriter(createTx).Create(ctx, t)).To(Succeed())
				Expect(createTx.Commit(ctx)).To(Succeed())

				Eventually(func(g Gomega) {
					var taskStatus task.Status
					g.Expect(stat.NewRetrieve[task.StatusDetails]().
						Where(status.MatchOwners[task.StatusDetails](t.ResourceID())).
						Entry(&taskStatus).
						Exec(ctx, db)).To(Succeed())
					g.Expect(taskStatus.Message).To(Equal("Task stopped responding"))
					g.Expect(taskStatus.Variant).To(Equal(status.VariantWarning))
					g.Expect(taskStatus.Name).To(Equal("Suspect Task"))
					g.Expect(taskStatus.Description).To(Equal(
						"The Core lost contact with the Driver on suspect rack " +
							"while the task was running.",
					))
					g.Expect(taskStatus.Owner).To(HaveValue(Equal(t.ResourceID())))
					g.Expect(taskStatus.Details).To(Equal(task.StatusDetails{
						Running:    false,
						ConfigHash: "deployed",
						Rack:       new(r.Key),
					}))
				}).Should(Succeed())
			},
		)

		It(
			"Should keep a task running while its Driver reports it before a heartbeat",
			func(ctx SpecContext) {
				now := telem.Now()
				frozenNow.Store(int64(now))
				DeferCleanup(func() { frozenNow.Store(0) })
				createTx := db.OpenTx()
				defer func() { Expect(createTx.Close()).To(Succeed()) }()
				r := rack.Rack{Name: "reconnecting rack"}
				Expect(rackService.NewWriter(createTx).Create(ctx, &r)).To(Succeed())
				t := &task.Task{Type: testType, Rack: new(r.Key), Name: "Reported Task"}
				Expect(svc.NewWriter(createTx).Create(ctx, t)).To(Succeed())
				Expect(createTx.Commit(ctx)).To(Succeed())
				for range 4 {
					now = now.Add(rackService.HealthCheckInterval / 2)
					frozenNow.Store(int64(now))
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return stat.NewWriter(tx).Set(ctx, &task.Status{
							Owner:   new(t.ResourceID()),
							Name:    t.Name,
							Time:    now,
							Variant: status.VariantSuccess,
							Message: "Task started",
							Details: task.StatusDetails{
								Running: true,
								Rack:    new(r.Key),
							},
						})
					})).To(Succeed())
				}
				Consistently(func(g Gomega) {
					g.Expect(retrieveStatus(ctx, t).Message).To(Equal("Task started"))
				}, 50*time.Millisecond, 5*time.Millisecond).Should(Succeed())

				By("Marking the task once its Driver stops reporting")
				frozenNow.Store(int64(now.Add(rackService.HealthCheckInterval)))
				Eventually(func(g Gomega) {
					g.Expect(retrieveStatus(ctx, t).Message).
						To(Equal("Task stopped responding"))
				}).Should(Succeed())
			},
		)

		It(
			"Should not overwrite a running status written while it copies an outage",
			func(ctx SpecContext) {
				// Every stored rack goes silent first, so only the outage below is
				// copied.
				now := telem.Now().Add(telem.Hour)
				frozenNow.Store(int64(now))
				DeferCleanup(func() { frozenNow.Store(0) })
				Eventually(func(g Gomega) {
					silent := []rack.Key{testRack.Key, rackService.EmbeddedKey}
					for _, k := range silent {
						var s rack.Status
						g.Expect(stat.NewRetrieve[rack.StatusDetails]().
							Where(
								status.MatchOwners[rack.StatusDetails](k.ResourceID()),
							).
							Entry(&s).
							Exec(ctx, db)).To(Succeed())
						g.Expect(s.Message).To(Equal("Driver not running"))
					}
				}).Should(Succeed())
				r := rack.Rack{Name: "copied rack"}
				t := &task.Task{Type: testType, Name: "Copied Task"}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					if err := rackService.NewWriter(tx).Create(ctx, &r); err != nil {
						return err
					}
					t.Rack = new(r.Key)
					return svc.NewWriter(tx).Create(ctx, t)
				})).To(Succeed())
				setRunning := func(at telem.TimeStamp, hash string) {
					GinkgoHelper()
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return stat.NewWriter(tx).Set(ctx, &task.Status{
							Owner:   new(t.ResourceID()),
							Name:    t.Name,
							Time:    at,
							Variant: status.VariantSuccess,
							Message: "Task started",
							Details: task.StatusDetails{
								Running:    true,
								Rack:       new(r.Key),
								ConfigHash: hash,
							},
						})
					})).To(Succeed())
				}
				setRunning(now, "old")
				// Once the outage commits, a held transaction blocks the copy. The
				// Driver's report then queues behind the copy's read, which is where a
				// copy that reads and writes in two transactions lets it in.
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
								tx := db.OpenTx()
								close(held)
								time.Sleep(50 * time.Millisecond)
								go func() {
									defer GinkgoRecover()
									defer close(reported)
									setRunning(now.Add(telem.Millisecond), "new")
								}()
								time.Sleep(50 * time.Millisecond)
								Expect(tx.Close()).To(Succeed())
							}()
							<-held
						})
					}
				}))
				frozenNow.Store(int64(now.Add(rackService.HealthCheckInterval)))
				Eventually(reported).Should(BeClosed())
				Consistently(func(g Gomega) {
					g.Expect(retrieveStatus(ctx, t).Details.ConfigHash).To(Equal("new"))
				}, 100*time.Millisecond, 5*time.Millisecond).Should(Succeed())
			},
		)

		It(
			"Should keep a running status reported after the outage before the copy",
			func(ctx SpecContext) {
				now := telem.Now().Add(2 * telem.Hour)
				frozenNow.Store(int64(now))
				DeferCleanup(func() { frozenNow.Store(0) })
				r := rack.Rack{Name: "reported rack"}
				t := &task.Task{Type: testType, Name: "Task Reported Late"}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					if err := rackService.NewWriter(tx).Create(ctx, &r); err != nil {
						return err
					}
					t.Rack = new(r.Key)
					return svc.NewWriter(tx).Create(ctx, t)
				})).To(Succeed())
				setRunning := func(tx gorp.Tx, at telem.TimeStamp, hash string) error {
					return stat.NewWriter(tx).Set(ctx, &task.Status{
						Owner:   new(t.ResourceID()),
						Name:    t.Name,
						Time:    at,
						Variant: status.VariantSuccess,
						Message: "Task started",
						Details: task.StatusDetails{
							Running:    true,
							Rack:       new(r.Key),
							ConfigHash: hash,
						},
					})
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return setRunning(tx, now, "old")
				})).To(Succeed())
				// The report commits in a transaction that blocks the copy, so it lands
				// after the monitor captures the outage and before the copy reads.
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
								Expect(setRunning(
									tx,
									now.Add(telem.Millisecond),
									"new",
								)).To(Succeed())
								Expect(tx.Commit(ctx)).To(Succeed())
								Expect(tx.Close()).To(Succeed())
							}()
							<-held
						})
					}
				}))
				frozenNow.Store(int64(now.Add(rackService.HealthCheckInterval)))
				Eventually(reported).Should(BeClosed())
				Consistently(func(g Gomega) {
					g.Expect(retrieveStatus(ctx, t).Message).To(Equal("Task started"))
				}, 100*time.Millisecond, 5*time.Millisecond).Should(Succeed())
			},
		)

		It(
			"Should fail a task that was starting when its rack went silent",
			func(ctx SpecContext) {
				// The rack and its tasks commit together, so the rack cannot go silent
				// before the tasks exist.
				createTx := db.OpenTx()
				defer func() { Expect(createTx.Close()).To(Succeed()) }()
				r := rack.Rack{Name: "suspect rack"}
				Expect(rackService.NewWriter(createTx).Create(ctx, &r)).To(Succeed())
				t := &task.Task{
					Type: testType,
					Rack: new(r.Key),
					Name: "Starting Task",
					Status: &task.Status{
						Variant: status.VariantLoading,
						Message: "Starting task",
						Time:    telem.Now(),
						Details: task.StatusDetails{ConfigHash: "deployed"},
					},
				}
				Expect(svc.NewWriter(createTx).Create(ctx, t)).To(Succeed())
				Expect(createTx.Commit(ctx)).To(Succeed())

				Eventually(func(g Gomega) {
					var taskStatus task.Status
					g.Expect(stat.NewRetrieve[task.StatusDetails]().
						Where(status.MatchOwners[task.StatusDetails](t.ResourceID())).
						Entry(&taskStatus).
						Exec(ctx, db)).To(Succeed())
					g.Expect(taskStatus.Message).To(Equal("Failed to start task"))
					g.Expect(taskStatus.Variant).To(Equal(status.VariantError))
					g.Expect(taskStatus.Description).To(Equal(
						"The Core lost contact with the Driver on suspect rack " +
							"while the task was starting.",
					))
					g.Expect(taskStatus.Details).To(Equal(task.StatusDetails{
						ConfigHash: "deployed",
						Rack:       new(r.Key),
					}))
				}).Should(Succeed())
			},
		)

		It(
			"Should not copy the rack's problem onto a task that is not running",
			func(ctx SpecContext) {
				// The rack and its tasks commit together, so the rack cannot go silent
				// before the tasks exist.
				createTx := db.OpenTx()
				defer func() { Expect(createTx.Close()).To(Succeed()) }()
				r := rack.Rack{Name: "suspect rack"}
				Expect(rackService.NewWriter(createTx).Create(ctx, &r)).To(Succeed())
				running := &task.Task{
					Type: testType,
					Rack: new(r.Key),
					Name: "Running Task",
					Status: &task.Status{
						Variant: status.VariantSuccess,
						Message: "Task is running",
						Time:    telem.Now(),
						Details: task.StatusDetails{Running: true},
					},
				}
				Expect(svc.NewWriter(createTx).Create(ctx, running)).To(Succeed())
				stopped := &task.Task{
					Type: testType,
					Rack: new(r.Key),
					Name: "Stopped Task",
					Status: &task.Status{
						Variant: status.VariantSuccess,
						Message: "Task stopped",
						Time:    telem.Now(),
					},
				}
				Expect(svc.NewWriter(createTx).Create(ctx, stopped)).To(Succeed())
				undeployed := &task.Task{
					Type: testType,
					Rack: new(r.Key),
					Name: "New Task",
				}
				Expect(svc.NewWriter(createTx).Create(ctx, undeployed)).To(Succeed())
				Expect(createTx.Commit(ctx)).To(Succeed())

				By("Waiting for the copy onto the running task, written in one batch")
				Eventually(func(g Gomega) {
					var taskStatus task.Status
					g.Expect(stat.NewRetrieve[task.StatusDetails]().
						Where(status.MatchOwners[task.StatusDetails](
							running.ResourceID(),
						)).
						Entry(&taskStatus).
						Exec(ctx, db)).To(Succeed())
					g.Expect(taskStatus.Message).To(Equal("Task stopped responding"))
				}).Should(Succeed())

				stoppedStatus := retrieveStatus(ctx, stopped)
				Expect(stoppedStatus.Variant).To(Equal(status.VariantSuccess))
				Expect(stoppedStatus.Message).To(Equal("Task stopped"))
				undeployedStatus := retrieveStatus(ctx, undeployed)
				Expect(undeployedStatus.Variant).To(Equal(status.VariantDisabled))
				Expect(undeployedStatus.Message).To(Equal("Task not deployed"))
			},
		)
	})

	Describe("Command", func() {
		Describe("String", func() {
			It(
				"Should return a string representation of the command",
				func() {
					k := uuid.New()
					c := &task.Command{
						Key:  "cmd",
						Task: k,
						Type: "doc",
					}
					Expect(
						c.String(),
					).To(Equal("doc (key=cmd, task=" + k.String() + ")"))
				},
			)
		})
	})

	Describe("NewStatusDetails", func() {
		It("Should echo the task's config hash and rack", func() {
			t := task.Task{
				Key:        uuid.New(),
				Rack:       new(testRack.Key),
				ConfigHash: "hash1",
			}
			Expect(task.NewStatusDetails(t, true)).To(Equal(task.StatusDetails{
				Running:    true,
				ConfigHash: "hash1",
				Rack:       new(testRack.Key),
			}))
		})

		It("Should mark the task as not running when running is false", func() {
			d := task.NewStatusDetails(task.Task{Key: uuid.New()}, false)
			Expect(d.Running).To(BeFalse())
		})
	})

	Describe("Observe", func() {
		It("Should notify when a task is created", func(ctx SpecContext) {
			tx := db.OpenTx()
			defer func() { Expect(tx.Close()).To(Succeed()) }()
			w := svc.NewWriter(tx)
			t := &task.Task{
				Rack: new(testRack.Key),
				Name: "observe-test",
				Type: testType,
			}
			Expect(w.Create(ctx, t)).To(Succeed())
			called := false
			svc.Observe().
				OnChange(func(ctx context.Context, _ gorp.TxReader[task.Key, *task.Task]) {
					called = true
				})
			Expect(tx.Commit(ctx)).To(Succeed())
			Expect(called).To(BeTrue())
		})
	})

	Describe("Search", func() {
		BeforeEach(openTx)
		create := func(ctx SpecContext, name string) resource.ID {
			GinkgoHelper()
			t := task.Task{Type: testType, Rack: new(testRack.Key), Name: name}
			Expect(w.Create(ctx, &t)).To(Succeed())
			return task.ResourceID(t.Key)
		}

		It(
			"Should return the matching tasks, closest match first",
			func(ctx SpecContext) {
				a := create(ctx, "turbopump test")
				b := create(ctx, "turbopump")
				q := search.Query[resource.ID]{Term: "turbopump"}
				Expect(MustSucceed(svc.Resources().Search(ctx, tx, q)).Keys).
					To(Equal([]resource.ID{b, a}))
				q.Limit = 1
				Expect(MustSucceed(svc.Resources().Search(ctx, tx, q)).Keys).
					To(Equal([]resource.ID{b}))
			},
		)

		It("Should match a task by its type", func(ctx SpecContext) {
			id := create(ctx, "igniter")
			q := search.Query[resource.ID]{Term: testType}
			Expect(MustSucceed(svc.Resources().Search(ctx, tx, q)).Keys).
				To(ContainElement(id))
		})

		It(
			"Should not match a staged task outside its transaction",
			func(ctx SpecContext) {
				create(ctx, "injector")
				q := search.Query[resource.ID]{Term: "injector"}
				Expect(
					MustSucceed(svc.Resources().Search(ctx, db, q)).Keys,
				).To(BeEmpty())
			},
		)
	})
})

var _ = Describe("SyncConfigs", func() {
	const (
		device            = stWatch
		reportMessage     = "Removed deleted fields from the task"
		reportDescription = "The ICD of this task no longer holds some fields that " +
			"the task used, so the upgrade removed them from the task. Open the task, " +
			"and add a field for each channel that still needs data."
	)
	var (
		db    *gorp.DB
		stat  *status.Service
		racks *rack.Service
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		stat = MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		roles := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: db}))
		racks = MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
			DB:         db,
			HostKey:    1,
			Status:     stat,
			DriverRole: MustSucceed(racktestutil.CreateDriverRole(ctx, db, roles)),
		}))
	})
	// start opens the task service and the watched config store, as a Core does at
	// start, runs f, then closes both. Nothing reacts to a write between two starts, as
	// when a migration writes before the services open.
	start := func(
		ctx context.Context,
		f func(svc *task.Service, watched *config.Service[kafka.WriteConfig, *kafka.WriteConfig]),
	) {
		GinkgoHelper()
		watched := MustSucceed(config.OpenService(ctx, newWatchedConfig(db, stat)))
		defer func() { Expect(watched.Close()).To(Succeed()) }()
		svc := MustSucceed(task.OpenService(ctx, task.ServiceConfig{
			DB:      db,
			Rack:    racks,
			Status:  stat,
			ImEx:    imex.NewService(),
			Configs: MustSucceed(config.NewRegistry(watched)),
		}))
		defer func() { Expect(svc.Close()).To(Succeed()) }()
		f(svc, watched)
	}
	createTask := func(ctx context.Context, t task.Task) task.Task {
		GinkgoHelper()
		t.Type = watchedType
		start(
			ctx,
			func(svc *task.Service, _ *config.Service[kafka.WriteConfig, *kafka.WriteConfig]) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
			},
		)
		return t
	}
	create := func(ctx context.Context, cfg msgpack.EncodedJSON) task.Task {
		GinkgoHelper()
		return createTask(ctx, task.Task{Name: "Watched", Config: cfg})
	}
	sync := func(ctx context.Context) {
		GinkgoHelper()
		start(
			ctx,
			func(svc *task.Service, _ *config.Service[kafka.WriteConfig, *kafka.WriteConfig]) {
				Expect(svc.SyncConfigs(ctx)).To(Succeed())
			},
		)
	}
	retrieve := func(ctx context.Context, key task.Key) task.Task {
		GinkgoHelper()
		var res task.Task
		Expect(gorp.BindValue(gorp.NewRetrieve[task.Key, *task.Task]().
			Where(gorp.MatchKeys[task.Key, *task.Task](key)), &res).
			Exec(ctx, db)).To(Succeed())
		return res
	}
	// stored returns the targets of the stored config of the task with key, and whether
	// its stored hash is the hash of that config.
	stored := func(ctx context.Context, key task.Key) (targets []any, hashed bool) {
		GinkgoHelper()
		start(
			ctx,
			func(_ *task.Service, watched *config.Service[kafka.WriteConfig, *kafka.WriteConfig]) {
				targets, _ = MustSucceed(watched.Read(ctx, db, key))["targets"].([]any)
				hashed = retrieve(ctx, key).ConfigHash ==
					MustSucceed(watched.Hash(ctx, db, key))
			},
		)
		return targets, hashed
	}
	// reports returns the statuses that SyncConfigs writes: no resource owns them, and
	// they are not the status that the config names.
	reports := func(ctx context.Context) []status.Status[any] {
		GinkgoHelper()
		var all []status.Status[any]
		Expect(stat.NewRetrieve[any]().Entries(&all).Exec(ctx, db)).To(Succeed())
		return lo.Filter(all, func(s status.Status[any], _ int) bool {
			return s.Owner == nil && s.Key != device
		})
	}
	taskStatus := func(ctx context.Context, t task.Task) task.Status {
		GinkgoHelper()
		var st task.Status
		Expect(stat.NewRetrieve[task.StatusDetails]().
			Where(status.MatchOwners[task.StatusDetails](t.ResourceID())).
			Entry(&st).
			Exec(ctx, db)).To(Succeed())
		return st
	}
	targets := []any{map[string]any{"key": "t", "topic": "plant"}}

	It("Should store the current config hash of each task", func(ctx SpecContext) {
		setStatus(ctx, db, stat, device, "a")
		t := create(ctx, msgpack.EncodedJSON{"device": device})
		row := t
		row.Config, row.Status, row.ConfigHash = nil, nil, "stale"
		Expect(gorp.NewCreate[task.Key, *task.Task]().Entry(&row).Exec(ctx, db)).
			To(Succeed())
		sync(ctx)
		Expect(retrieve(ctx, t.Key).ConfigHash).To(Equal(t.ConfigHash))
		_, hashed := stored(ctx, t.Key)
		Expect(hashed).To(BeTrue())
	})

	It("Should remove each part of a config that references a deleted part of a "+
		"record, and report the task in a status with no owner", func(ctx SpecContext) {
		setStatus(ctx, db, stat, device, detachMessage)
		t := create(
			ctx, msgpack.EncodedJSON{"device": device, "targets": targets},
		)
		before, _ := stored(ctx, t.Key)
		Expect(before).To(HaveLen(1))
		sync(ctx)
		after, hashed := stored(ctx, t.Key)
		Expect(after).To(BeEmpty())
		Expect(hashed).To(BeTrue())
		Expect(reports(ctx)).To(HaveExactElements(SatisfyAll(
			HaveField("Name", "Watched"),
			HaveField("Variant", status.VariantWarning),
			HaveField("Message", reportMessage),
			HaveField("Description", reportDescription),
		)))
	})

	DescribeTable("Should say in the report when another task has the same name",
		func(
			ctx SpecContext,
			other string,
			repaired bool,
			reported int,
			description string,
		) {
			setStatus(ctx, db, stat, device, detachMessage)
			projects := MustOpen(
				project.OpenService(ctx, project.ServiceConfig{DB: db}),
			)
			stand3, stand4 := project.Project{Name: "stand_3"},
				project.Project{Name: "stand_4"}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				w := projects.NewWriter(tx)
				return errors.Combine(w.Create(ctx, &stand3), w.Create(ctx, &stand4))
			})).To(Succeed())
			createTask(ctx, task.Task{
				Name:    "Pump",
				Project: &stand3.Key,
				Config:  msgpack.EncodedJSON{"device": device, "targets": targets},
			})
			cfg := msgpack.EncodedJSON{"device": device}
			if repaired {
				cfg["targets"] = targets
			}
			createTask(ctx, task.Task{Name: other, Project: &stand4.Key, Config: cfg})
			sync(ctx)
			Expect(reports(ctx)).To(HaveLen(reported))
			Expect(reports(ctx)).To(HaveEach(SatisfyAll(
				HaveField("Name", "Pump"),
				HaveField("Description", description),
			)))
		},
		Entry("two repaired tasks with one name",
			"Pump",
			true,
			2,
			reportDescription+` Another task is also named "Pump", so check each `+
				"task with this name.",
		),
		Entry("a repaired task and a task that loses nothing, with one name",
			"Pump",
			false,
			1,
			reportDescription+` Another task is also named "Pump", so check each `+
				"task with this name.",
		),
		Entry("a repaired task with a name of its own",
			"Fan",
			false,
			1,
			reportDescription,
		),
	)

	It("Should write no status when a second start finds nothing to remove", func(
		ctx SpecContext,
	) {
		setStatus(ctx, db, stat, device, detachMessage)
		t := create(
			ctx, msgpack.EncodedJSON{"device": device, "targets": targets},
		)
		sync(ctx)
		before, own := reports(ctx), taskStatus(ctx, t)
		sync(ctx)
		Expect(reports(ctx)).To(Equal(before))
		Expect(taskStatus(ctx, t)).To(Equal(own))
	})

	It("Should write no status for a task whose config fits and loses nothing", func(
		ctx SpecContext,
	) {
		setStatus(ctx, db, stat, device, "a")
		t := create(
			ctx, msgpack.EncodedJSON{"device": device, "targets": targets},
		)
		own := taskStatus(ctx, t)
		sync(ctx)
		Expect(reports(ctx)).To(BeEmpty())
		Expect(taskStatus(ctx, t)).To(Equal(own))
		after, _ := stored(ctx, t.Key)
		Expect(after).To(HaveLen(1))
	})

	It("Should report a task whose config no longer fits as unable to start", func(
		ctx SpecContext,
	) {
		setStatus(ctx, db, stat, device, "a")
		t := create(ctx, msgpack.EncodedJSON{"device": device})
		setStatus(ctx, db, stat, device, brokenMessage)
		Expect(taskStatus(ctx, t).Message).ToNot(Equal("Task cannot start"))
		sync(ctx)
		Expect(taskStatus(ctx, t).Message).To(Equal("Task cannot start"))
		Expect(reports(ctx)).To(BeEmpty())
	})
})

var _ = Describe("MatchArcs", func() {
	It(
		"Should filter tasks by Arc through the configured matcher",
		func(ctx SpecContext) {
			db := DeferClose(gorp.Wrap(memkv.New()))
			StartRun(db.Run)
			pd := MustOpen(pagerduty.OpenService(ctx, pagerduty.ServiceConfig{
				DB:     db,
				Secret: secrettestutil.OpenService(ctx, db),
				Rack:   secrettestutil.CoreRack,
			}))
			var (
				want  task.Key
				asked []arc.Key
			)
			tasks := MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
				DB:     db,
				Stores: pd.Stores(),
				MatchArcs: func(arcs ...arc.Key) task.Filter {
					asked = append(asked, arcs...)
					return task.MatchKeys(want)
				},
			}))
			create := func() task.Key {
				GinkgoHelper()
				return MustSucceed(tasks.Create(ctx, pd.Alert, msgpack.EncodedJSON{}))
			}
			want = create()
			create()
			arcKey := uuid.New()
			var res []task.Task
			Expect(tasks.NewRetrieve().
				Where(task.MatchArcs(arcKey)).
				Entries(&res).
				Exec(ctx, db)).To(Succeed())
			Expect(lo.Map(res, func(t task.Task, _ int) task.Key { return t.Key })).
				To(Equal([]task.Key{want}))
			Expect(asked).To(Equal([]arc.Key{arcKey}))
		},
	)
})

var _ = Describe("MatchICDs", func() {
	var (
		db      *gorp.DB
		stat    *status.Service
		racks   *rack.Service
		icds    *icd.Service
		configs config.Registry
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		stat = MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		roles := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: db}))
		racks = MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
			DB:         db,
			HostKey:    1,
			Status:     stat,
			DriverRole: MustSucceed(racktestutil.CreateDriverRole(ctx, db, roles)),
		}))
		icds = MustOpen(icd.OpenService(ctx, icd.ServiceConfig{
			DB:   db,
			ImEx: imex.NewService(),
			Enumeration: MustOpen(enumeration.OpenService(
				ctx,
				enumeration.ServiceConfig{DB: db},
			)),
			Scale: MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db})),
		}))
		writes := MustOpen(
			config.OpenService(
				ctx,
				config.ServiceConfig[kafka.WriteConfig, *kafka.WriteConfig]{
					DB:          db,
					Type:        kafka.WriteTaskType,
					Ladder:      kafkaversions.WriteConfigLadder,
					SetEntryKey: (*kafka.WriteConfig).SetKey,
					PatchEntry:  (*kafka.WriteConfig).Patch,
					HashEntry:   (*kafka.WriteConfig).HashContent,
					References: []gorp.Reference[uuid.UUID, *kafka.WriteConfig]{
						gorp.NewKeyReference(
							gorp.KeyReferenceConfig[uuid.UUID, *kafka.WriteConfig, icd.Key]{
								Name:     "targets.icd",
								Table:    "icd",
								OnDelete: gorp.Restrict,
								Kind:     gorp.Use,
								Targets: func(c *kafka.WriteConfig) []icd.Key {
									return lo.Map(
										c.Targets,
										func(t kafka.WriteTarget, _ int) icd.Key {
											return t.ICD
										},
									)
								},
							},
						),
					},
				},
			),
		)
		configs = MustSucceed(config.NewRegistry(writes))
	})
	openService := func(ctx SpecContext, holders *config.Holders) *task.Service {
		GinkgoHelper()
		return MustOpen(task.OpenService(ctx, task.ServiceConfig{
			DB:      db,
			Rack:    racks,
			Status:  stat,
			ImEx:    imex.NewService(),
			Configs: configs,
			ICDUses: icds.Uses,
			Holders: holders,
		}))
	}
	It("Should keep the tasks and drafts whose config uses the ICDs", func(
		ctx SpecContext,
	) {
		svc := openService(ctx, config.NewHolders())
		createICD := func() icd.Key {
			GinkgoHelper()
			ic := icd.ICD{Name: "Plant " + uuid.New().String()}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icds.NewWriter(tx).Create(ctx, &ic)
			})).To(Succeed())
			return ic.Key
		}
		createUsing := func(ic icd.Key, r *rack.Key) task.Key {
			GinkgoHelper()
			t := task.Task{
				Type: kafka.WriteTaskType,
				Rack: r,
				Name: "Setpoints " + uuid.New().String(),
				Config: msgpack.EncodedJSON{"targets": []any{
					map[string]any{"key": "plant", "icd": ic.String()},
				}},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &t)
			})).To(Succeed())
			return t.Key
		}
		used := createICD()
		saved := createUsing(used, new(racks.EmbeddedKey))
		draft := createUsing(used, nil)
		createUsing(createICD(), new(racks.EmbeddedKey))
		var res []task.Task
		Expect(svc.NewRetrieve().
			Where(task.MatchICDs(used)).
			Entries(&res).
			Exec(ctx, db)).To(Succeed())
		Expect(lo.Map(res, func(t task.Task, _ int) task.Key { return t.Key })).
			To(ConsistOf(saved, draft))
	})

	It("Should fail to filter by ICD on a service with no holders", func(
		ctx SpecContext,
	) {
		Expect(openService(ctx, nil).NewRetrieve().
			Where(task.MatchICDs(uuid.New())).
			Entries(&[]task.Task{}).
			Exec(ctx, db)).
			To(MatchError("this task service cannot filter tasks by ICD"))
	})
})

var _ = Describe("MatchDevices", func() {
	var (
		db    *gorp.DB
		stat  *status.Service
		racks *rack.Service
		lj    *labjack.Service
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		stat = MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		roles := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: db}))
		racks = MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
			DB:         db,
			HostKey:    1,
			Status:     stat,
			DriverRole: MustSucceed(racktestutil.CreateDriverRole(ctx, db, roles)),
		}))
		lj = MustOpen(labjack.OpenService(ctx, labjack.ServiceConfig{
			DB:     db,
			Status: stat,
			Scale:  MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db})),
		}))
	})
	openService := func(ctx SpecContext, holders *config.Holders) *task.Service {
		GinkgoHelper()
		return MustOpen(task.OpenService(ctx, task.ServiceConfig{
			DB:      db,
			Rack:    racks,
			Status:  stat,
			ImEx:    imex.NewService(),
			Configs: MustSucceed(config.NewRegistry(lj.Stores()...)),
			Holders: holders,
		}))
	}
	createDevice := func(ctx SpecContext, serial uint32) resource.ID {
		GinkgoHelper()
		return ljdevice.ResourceID(
			createLabJackDevice(ctx, db, lj, racks.EmbeddedKey, serial),
		)
	}

	It("Should keep the tasks and drafts whose config uses any of the devices", func(
		ctx SpecContext,
	) {
		svc := openService(ctx, config.NewHolders())
		create := func(device resource.ID, r *rack.Key) task.Key {
			GinkgoHelper()
			t := task.Task{
				Type:   "labjack_read",
				Rack:   r,
				Name:   "Read " + uuid.New().String(),
				Config: msgpack.EncodedJSON{"device": device.Key},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &t)
			})).To(Succeed())
			return t.Key
		}
		matched := func(devices ...resource.ID) []task.Key {
			GinkgoHelper()
			var res []task.Task
			Expect(svc.NewRetrieve().
				Where(task.MatchDevices(devices...)).
				Entries(&res).
				Exec(ctx, db)).To(Succeed())
			return lo.Map(res, func(t task.Task, _ int) task.Key { return t.Key })
		}
		left, right := createDevice(ctx, 470010011), createDevice(ctx, 470010012)
		unused := createDevice(ctx, 470010013)
		saved, draft := create(left, new(racks.EmbeddedKey)), create(left, nil)
		other := create(right, new(racks.EmbeddedKey))
		Expect(matched(left)).To(ConsistOf(saved, draft))
		Expect(matched(left, right)).To(ConsistOf(saved, draft, other))
		Expect(matched(unused)).To(BeEmpty())
		Expect(matched()).To(BeEmpty())
	})

	It("Should fail to filter by device on a service with no holders", func(
		ctx SpecContext,
	) {
		Expect(openService(ctx, nil).NewRetrieve().
			Where(task.MatchDevices(createDevice(ctx, 470010014))).
			Entries(&[]task.Task{}).
			Exec(ctx, db)).
			To(MatchError("this task service cannot filter tasks by device"))
	})
})

var _ = Describe("Writer in concurrent transactions", func() {
	var (
		db       *gorp.DB
		svc      *task.Service
		testRack rack.Rack
		hashes   map[string]string
	)
	routingKey := func(i int) string {
		return fmt.Sprintf("6c1f4f6e-2b0a-4b8e-9d55-0e3c5f1a7c%02d", i)
	}
	newTask := func(key task.Key, i int) task.Task {
		return task.Task{
			Key:    key,
			Type:   testType,
			Rack:   new(testRack.Key),
			Name:   "Concurrent " + key.String(),
			Config: msgpack.EncodedJSON{"routing_key": routingKey(i)},
		}
	}
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		MustOpen(label.OpenService(ctx, label.ServiceConfig{
			DB: db,
		}))
		stat := MustOpen(status.OpenService(ctx, status.ServiceConfig{
			DB: db,
		}))
		roleSvc := MustOpen(role.OpenService(ctx, role.ServiceConfig{
			DB: db,
		}))
		racks := MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
			DB:         db,
			HostKey:    1,
			Status:     stat,
			DriverRole: MustSucceed(racktestutil.CreateDriverRole(ctx, db, roleSvc)),
		}))
		secrets := secrettestutil.OpenService(ctx, db)
		createRoutingKeys(ctx, db, secrets, lo.Times(4, routingKey)...)
		pd := MustOpen(pagerduty.OpenService(ctx, pagerduty.ServiceConfig{
			DB:     db,
			Secret: secrets,
			Rack:   secrettestutil.CoreRack,
		}))
		svc = MustOpen(task.OpenService(ctx, task.ServiceConfig{
			DB:      db,
			Rack:    racks,
			Status:  stat,
			ImEx:    imex.NewService(),
			Configs: MustSucceed(config.NewRegistry(pd.Stores()...)),
		}))
		testRack = rack.Rack{Name: "Test Rack"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return racks.NewWriter(tx).Create(ctx, &testRack)
		})).To(Succeed())
		hashes = make(map[string]string)
		for i := range 4 {
			t := newTask(uuid.New(), i)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &t)
			})).To(Succeed())
			hashes[routingKey(i)] = t.ConfigHash
		}
	})
	expectStoredHash := func(ctx context.Context, key task.Key) {
		GinkgoHelper()
		var t task.Task
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewRetrieve().Where(task.MatchKeys(key)).Entry(&t).Exec(ctx, tx)
		})).To(Succeed())
		rawKey, ok := t.Config["routing_key"].(string)
		Expect(ok).To(BeTrue())
		Expect(t.ConfigHash).To(Equal(hashes[rawKey]))
	}
	applyUntil := func(ctx context.Context, done *atomic.Bool, key task.Key) func() {
		return func() {
			defer GinkgoRecover()
			for i := 0; !done.Load(); i++ {
				set := task.NewSetAction(task.SetPayload{
					Path:  []string{"config"},
					Value: newTask(key, i%len(hashes)).Config,
				})
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := svc.NewWriter(tx).Apply(ctx, key, set)
					return err
				})).To(Succeed())
			}
		}
	}

	It(
		"Should store the hash of the stored config during concurrent applies",
		func(ctx SpecContext) {
			t := newTask(uuid.New(), 0)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &t)
			})).To(Succeed())
			var (
				wg   sync.WaitGroup
				done atomic.Bool
			)
			for range 4 {
				wg.Go(applyUntil(ctx, &done, t.Key))
			}
			wg.Go(func() {
				defer GinkgoRecover()
				defer done.Store(true)
				for range 200 {
					expectStoredHash(ctx, t.Key)
				}
			})
			wg.Wait()
			expectStoredHash(ctx, t.Key)
		},
	)
})
