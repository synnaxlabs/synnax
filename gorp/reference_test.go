// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package gorp_test

import (
	"bytes"
	"context"
	"slices"
	"strconv"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv/pebblekv"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/validate"
)

type refRack struct{ Key uint32 }

func (r refRack) GorpKey() uint32 { return r.Key }

type refIssuer struct{ Key uint32 }

func (r refIssuer) GorpKey() uint32 { return r.Key }

type refLabel struct{ Key string }

func (l refLabel) GorpKey() string { return l.Key }

type refDevice struct {
	Key    string
	Rack   uint32
	Parent string
	Labels []string
}

func (d refDevice) GorpKey() string { return d.Key }

// refDeviceName reads the table of refDevice as another entry type.
type refDeviceName struct{ Key string }

func (d refDeviceName) GorpKey() string      { return d.Key }
func (refDeviceName) CustomTypeName() string { return types.Name[*refDevice]() }

// refDeviceNote is an entry of another table that shares its keys with refDevice.
type refDeviceNote struct {
	Key  string
	Note string
}

func (d refDeviceNote) GorpKey() string { return d.Key }

type refOwner struct {
	Table string
	Key   string
}

type refStatus struct {
	Key   string
	Owner *refOwner
}

func (s refStatus) GorpKey() string { return s.Key }

type refProject struct{ Key string }

func (p refProject) GorpKey() string { return p.Key }

type refGroup struct {
	Key     string
	Project string
}

func (g refGroup) GorpKey() string { return g.Key }

// refPair is keyed by the rack it references.
type refPair struct {
	Rack uint32
	Name string
}

func (p refPair) GorpKey() string { return strconv.Itoa(int(p.Rack)) + "/" + p.Name }

// refBadge holds a label through each of two references.
type refBadge struct {
	Key   string
	Front string
	Back  string
}

func (b refBadge) GorpKey() string { return b.Key }

type refSwatch struct {
	Key   string
	Group string
	Value string
}

func (s refSwatch) GorpKey() string { return s.Key }

// refFill holds a swatch by key, or a value once the swatch is gone.
type refFill struct {
	Key    string
	Group  string
	Swatch string
	Value  string
}

func (f refFill) GorpKey() string { return f.Key }

type refSchematic struct {
	Key     string
	Project string
	Group   string
}

func (s refSchematic) GorpKey() string { return s.Key }

// deviceRefs are the references of a refDevice, in the shape that Oracle generates.
type deviceRefs struct {
	rack   *gorp.KeyReference[string, *refDevice, uint32]
	parent *gorp.KeyReference[string, *refDevice, string]
	labels *gorp.KeyReference[string, *refDevice, string]
}

func newDeviceRefs() deviceRefs {
	return deviceRefs{
		rack: gorp.NewKeyReference(gorp.KeyReferenceConfig[string, *refDevice, uint32]{
			Name:     "rack",
			Table:    "rack",
			OnDelete: gorp.Restrict,
			Kind:     gorp.Place,
			Targets:  func(d *refDevice) []uint32 { return []uint32{d.Rack} },
		}),
		parent: newParentRef(),
		labels: newLabelsRef(),
	}
}

func newParentRef() *gorp.KeyReference[string, *refDevice, string] {
	return gorp.NewKeyReference(
		gorp.KeyReferenceConfig[string, *refDevice, string]{
			Name:     "parent",
			Table:    "device",
			OnDelete: gorp.Cascade,
			Kind:     gorp.Place,
			Acyclic:  true,
			Targets: func(d *refDevice) []string {
				if d.Parent == "" {
					return nil
				}
				return []string{d.Parent}
			},
			Retarget: func(
				_ context.Context,
				_ gorp.Tx,
				d *refDevice,
				to map[string]string,
			) error {
				if t, ok := to[d.Parent]; ok {
					d.Parent = t
				}
				return nil
			},
		},
	)
}

func newLabelsRef() *gorp.KeyReference[string, *refDevice, string] {
	return gorp.NewKeyReference(
		gorp.KeyReferenceConfig[string, *refDevice, string]{
			Name:     "labels",
			Table:    "label",
			OnDelete: gorp.Detach,
			Kind:     gorp.Use,
			Targets:  func(d *refDevice) []string { return d.Labels },
			// Only a device on rack 2 may hold the label "r2".
			Check: func(_ context.Context, _ gorp.Tx, d *refDevice, l string) error {
				if l == "r2" && d.Rack != 2 {
					return errors.Wrapf(
						validate.ErrValidation,
						"%s needs rack 2",
						l,
					)
				}
				return nil
			},
			Detach: func(d *refDevice, l string) {
				d.Labels = slices.DeleteFunc(
					slices.Clone(d.Labels),
					func(v string) bool {
						return v == l
					},
				)
			},
			Retarget: func(
				_ context.Context,
				_ gorp.Tx,
				d *refDevice,
				to map[string]string,
			) error {
				d.Labels = gorp.RetargetEach(
					slices.Clone(d.Labels),
					to,
					func(v string) string { return v },
					func(v *string, t string) { *v = t },
				)
				return nil
			},
		},
	)
}

func (r deviceRefs) all() []gorp.Reference[string, *refDevice] {
	return []gorp.Reference[string, *refDevice]{r.rack, r.parent, r.labels}
}

func newOwnerRef() *gorp.TargetReference[string, *refStatus] {
	return gorp.NewTargetReference(gorp.TargetReferenceConfig[string, *refStatus]{
		Name:     "owner",
		Tables:   []string{"rack", "device"},
		OnDelete: gorp.Cascade,
		Kind:     gorp.Place,
		Unique:   true,
		Targets: func(s *refStatus) []gorp.Target {
			if s.Owner == nil {
				return nil
			}
			return []gorp.Target{{Table: s.Owner.Table, Key: s.Owner.Key}}
		},
		Retarget: func(
			_ context.Context,
			_ gorp.Tx,
			s *refStatus,
			to map[gorp.Target]gorp.Target,
		) error {
			if s.Owner == nil {
				return nil
			}
			if t, ok := to[gorp.Target{Table: s.Owner.Table, Key: s.Owner.Key}]; ok {
				s.Owner = &refOwner{Table: t.Table, Key: t.Key}
			}
			return nil
		},
	})
}

var _ = Describe("Reference", func() {
	var (
		db        *gorp.DB
		racks     *gorp.Table[uint32, *refRack]
		labels    *gorp.Table[string, *refLabel]
		devices   *gorp.Table[string, *refDevice]
		statuses  *gorp.Table[string, *refStatus]
		deviceRef deviceRefs
		ownerRef  *gorp.TargetReference[string, *refStatus]
		// onRewrite is the rewrite hook of the device table. Nil runs no hook.
		onRewrite func(ctx context.Context, tx gorp.Tx, d *refDevice) error
		// onTargetSet is the target hook of the device table. Nil runs no hook.
		onTargetSet func(ctx context.Context, tx gorp.Tx, d *refDevice) error
		// watched names the tables whose writes onTargetSet watches.
		watched []string
		open    = func(ctx SpecContext, opts ...gorp.Option) {
			GinkgoHelper()
			db = DeferClose(
				gorp.Wrap(memkv.New(), append(opts, gorp.WithCodec(msgpack.Codec))...),
			)
			StartRun(db.Run)
			racks = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[uint32, *refRack]{
				DB:   db,
				Name: "rack",
			}))
			labels = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *refLabel]{
				DB:   db,
				Name: "label",
			}))
			deviceRef = newDeviceRefs()
			onRewrite = nil
			onTargetSet = nil
			hooks := make(map[string]func(context.Context, gorp.Tx, *refDevice) error)
			for _, table := range watched {
				hooks[table] = func(ctx context.Context, tx gorp.Tx, d *refDevice) error {
					if onTargetSet == nil {
						return nil
					}
					return onTargetSet(ctx, tx, d)
				}
			}
			devices = MustOpen(
				gorp.OpenTable(ctx, gorp.TableConfig[string, *refDevice]{
					DB:         db,
					Name:       "device",
					References: deviceRef.all(),
					OnRewrite: func(
						ctx context.Context,
						tx gorp.Tx,
						d *refDevice,
					) error {
						if onRewrite == nil {
							return nil
						}
						return onRewrite(ctx, tx, d)
					},
					OnTargetSet: hooks,
				}),
			)
			ownerRef = newOwnerRef()
			statuses = MustOpen(gorp.OpenTable(
				ctx,
				gorp.TableConfig[string, *refStatus]{
					DB:         db,
					Name:       "status",
					References: []gorp.Reference[string, *refStatus]{ownerRef},
				},
			))
		}
		createRack = func(ctx SpecContext, key uint32) {
			GinkgoHelper()
			Expect(
				racks.NewCreate().Entry(&refRack{Key: key}).Exec(ctx, db),
			).To(Succeed())
		}
		createLabels = func(ctx SpecContext, keys ...string) {
			GinkgoHelper()
			for _, k := range keys {
				Expect(labels.NewCreate().Entry(&refLabel{Key: k}).Exec(ctx, db)).
					To(Succeed())
			}
		}
		createDevice = func(ctx SpecContext, d *refDevice) error {
			return devices.NewCreate().Entry(d).Exec(ctx, db)
		}
		deviceExists = func(ctx SpecContext, key string) bool {
			GinkgoHelper()
			return MustSucceed(devices.NewRetrieve().
				Where(gorp.MatchKeys[string, *refDevice](key)).
				Exists(ctx, db))
		}
		rackExists = func(ctx SpecContext, key uint32) bool {
			GinkgoHelper()
			return MustSucceed(racks.NewRetrieve().
				Where(gorp.MatchKeys[uint32, *refRack](key)).
				Exists(ctx, db))
		}
	)

	Describe("Writes", func() {
		BeforeEach(func(ctx SpecContext) { open(ctx) })

		It("Should reject a reference to a missing entry", func(ctx SpecContext) {
			Expect(createDevice(ctx, &refDevice{Key: "d1", Rack: 1})).To(And(
				BeAssignableToTypeOf(validate.PathError{}),
				MatchError(ContainSubstring("rack: rack 1 does not exist")),
			))
		})

		It("Should look up a target that an entry holds many times once",
			func(ctx SpecContext) {
				gets := 0
				store := memkv.NewHooked(pebblekv.Config{OnGet: func(k []byte) error {
					if bytes.Contains(k, []byte("shared-label")) {
						gets++
					}
					return nil
				}})
				db := DeferClose(gorp.Wrap(store, gorp.WithCodec(msgpack.Codec)))
				StartRun(db.Run)
				labels := MustOpen(gorp.OpenTable(
					ctx,
					gorp.TableConfig[string, *refLabel]{DB: db, Name: "label"},
				))
				devices := MustOpen(gorp.OpenTable(
					ctx,
					gorp.TableConfig[string, *refDevice]{
						DB:   db,
						Name: "device",
						References: []gorp.Reference[string, *refDevice]{
							gorp.NewKeyReference(
								gorp.KeyReferenceConfig[string, *refDevice, string]{
									Name:     "labels",
									Table:    "label",
									OnDelete: gorp.Restrict,
									Kind:     gorp.Use,
									Targets:  func(d *refDevice) []string { return d.Labels },
								},
							),
						},
					},
				))
				Expect(labels.NewCreate().
					Entry(&refLabel{Key: "shared-label"}).
					Exec(ctx, db)).To(Succeed())
				gets = 0
				Expect(devices.NewCreate().Entry(&refDevice{
					Key:    "d1",
					Labels: slices.Repeat([]string{"shared-label"}, 50),
				}).Exec(ctx, db)).To(Succeed())
				Expect(gets).To(Equal(1))
			},
		)

		It("Should accept a reference to an existing entry", func(ctx SpecContext) {
			createRack(ctx, 1)
			Expect(createDevice(ctx, &refDevice{Key: "d1", Rack: 1})).To(Succeed())
		})

		It(
			"Should accept a target created earlier in the same transaction",
			func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					if err := racks.NewCreate().
						Entry(&refRack{Key: 1}).
						Exec(ctx, tx); err != nil {
						return err
					}
					return devices.NewCreate().
						Entry(&refDevice{Key: "d1", Rack: 1}).
						Exec(ctx, tx)
				})).To(Succeed())
			},
		)

		It(
			"Should reject a target in a table the reference does not allow",
			func(ctx SpecContext) {
				Expect(statuses.NewCreate().Entry(&refStatus{
					Key:   "s1",
					Owner: &refOwner{Table: "label", Key: "l1"},
				}).Exec(ctx, db)).To(MatchError(ContainSubstring(
					"owner: status cannot reference label l1",
				)))
			},
		)

		DescribeTable("Should reject a key that is not in its text form",
			func(ctx SpecContext, k string) {
				createRack(ctx, 7)
				Expect(statuses.NewCreate().Entry(&refStatus{
					Key:   "s1",
					Owner: &refOwner{Table: "rack", Key: k},
				}).Exec(ctx, db)).To(And(
					BeAssignableToTypeOf(validate.PathError{}),
					MatchError(ContainSubstring(
						"owner: \""+k+"\" is not a key of rack",
					)),
				))
			},
			Entry("leading zero", "07"),
			Entry("sign", "+7"),
			Entry("not a number", "seven"),
		)

		It("Should resolve a target by its table name", func(ctx SpecContext) {
			createRack(ctx, 7)
			Expect(statuses.NewCreate().Entry(&refStatus{
				Key:   "s1",
				Owner: &refOwner{Table: "rack", Key: "7"},
			}).Exec(ctx, db)).To(Succeed())
		})

		It(
			"Should reject a second entry holding a unique target",
			func(ctx SpecContext) {
				createRack(ctx, 1)
				owner := &refOwner{Table: "rack", Key: "1"}
				Expect(statuses.NewCreate().
					Entry(&refStatus{Key: "s1", Owner: owner}).
					Exec(ctx, db)).To(Succeed())
				Expect(statuses.NewCreate().
					Entry(&refStatus{Key: "s2", Owner: owner}).
					Exec(ctx, db)).To(MatchError(ContainSubstring(
					"owner: status s1 already references rack 1",
				)))
			},
		)

		It(
			"Should let the holder of a unique target rewrite itself",
			func(ctx SpecContext) {
				createRack(ctx, 1)
				s := &refStatus{Key: "s1", Owner: &refOwner{Table: "rack", Key: "1"}}
				Expect(statuses.NewCreate().Entry(s).Exec(ctx, db)).To(Succeed())
				Expect(statuses.NewCreate().Entry(s).Exec(ctx, db)).To(Succeed())
			},
		)

		It("Should reject a write that forms a cycle", func(ctx SpecContext) {
			createRack(ctx, 1)
			Expect(createDevice(ctx, &refDevice{Key: "a", Rack: 1})).To(Succeed())
			Expect(createDevice(ctx, &refDevice{Key: "b", Rack: 1, Parent: "a"})).
				To(Succeed())
			Expect(createDevice(ctx, &refDevice{Key: "a", Rack: 1, Parent: "b"})).
				To(MatchError(ContainSubstring("parent: device a would form a cycle")))
			Expect(createDevice(ctx, &refDevice{Key: "c", Rack: 1})).To(Succeed())
			Expect(createDevice(ctx, &refDevice{Key: "c", Rack: 1, Parent: "c"})).
				To(MatchError(ContainSubstring("parent: device c would form a cycle")))
		})

		It("Should check the references of an update", func(ctx SpecContext) {
			createRack(ctx, 1)
			Expect(createDevice(ctx, &refDevice{Key: "d1", Rack: 1})).To(Succeed())
			Expect(devices.NewUpdate().
				Where(gorp.MatchKeys[string, *refDevice]("d1")).
				Change(func(_ gorp.Context, d *refDevice) *refDevice {
					d.Rack = 2
					return d
				}).
				Exec(ctx, db)).To(MatchError(ContainSubstring(
				"rack: rack 2 does not exist",
			)))
		})

		Describe("Check", func() {
			BeforeEach(func(ctx SpecContext) {
				createRack(ctx, 1)
				createRack(ctx, 2)
				createLabels(ctx, "r2")
			})

			It("Should accept a target that the check allows", func(ctx SpecContext) {
				Expect(
					createDevice(
						ctx,
						&refDevice{Key: "d1", Rack: 2, Labels: []string{"r2"}},
					),
				).
					To(Succeed())
			})

			It("Should reject a create that the check refuses", func(ctx SpecContext) {
				Expect(
					createDevice(
						ctx,
						&refDevice{Key: "d1", Rack: 1, Labels: []string{"r2"}},
					),
				).
					To(SatisfyAll(
						BeAssignableToTypeOf(validate.PathError{}),
						MatchError("labels: r2 needs rack 2: validation error"),
					))
				Expect(deviceExists(ctx, "d1")).To(BeFalse())
			})

			It(
				"Should check a target that an update keeps",
				func(ctx SpecContext) {
					Expect(createDevice(ctx, &refDevice{
						Key:    "d1",
						Rack:   2,
						Labels: []string{"r2"},
					})).To(Succeed())
					Expect(devices.NewUpdate().
						Where(gorp.MatchKeys[string, *refDevice]("d1")).
						Change(func(_ gorp.Context, d *refDevice) *refDevice {
							d.Rack = 1
							return d
						}).
						Exec(ctx, db)).To(MatchError(
						"labels: r2 needs rack 2: validation error",
					))
				},
			)

			It("Should roll back the transaction it fails", func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					if err := racks.NewCreate().
						Entry(&refRack{Key: 3}).
						Exec(ctx, tx); err != nil {
						return err
					}
					return devices.NewCreate().
						Entry(&refDevice{Key: "d1", Rack: 3, Labels: []string{"r2"}}).
						Exec(ctx, tx)
				})).To(MatchError("labels: r2 needs rack 2: validation error"))
				Expect(rackExists(ctx, 3)).To(BeFalse())
				Expect(deviceExists(ctx, "d1")).To(BeFalse())
			})
		})

		It(
			"Should let many entries that hold no unique target exist",
			func(ctx SpecContext) {
				for _, k := range []string{"s1", "s2"} {
					Expect(statuses.NewCreate().
						Entry(&refStatus{Key: k}).
						Exec(ctx, db)).To(Succeed())
				}
			},
		)

		It(
			"Should reject a target in a table that is not open",
			func(ctx SpecContext) {
				createRack(ctx, 1)
				Expect(racks.Close()).To(Succeed())
				Expect(createDevice(ctx, &refDevice{Key: "d1", Rack: 1})).
					To(MatchError(ContainSubstring(`no open table is named "rack"`)))
			},
		)

		It(
			"Should leave writes through package-level queries unchecked",
			func(ctx SpecContext) {
				Expect(gorp.NewCreate[string, *refDevice]().
					Entry(&refDevice{Key: "d1", Rack: 99}).
					Exec(ctx, db)).To(Succeed())
			},
		)
	})

	Describe("Concurrent writes", func() {
		BeforeEach(func(ctx SpecContext) { open(ctx) })

		It(
			"Should keep one of two concurrent first writes of a unique target",
			func(ctx SpecContext) {
				createRack(ctx, 1)
				owner := &refOwner{Table: "rack", Key: "1"}
				first := DeferClose(db.OpenTx())
				Expect(statuses.NewCreate().
					Entry(&refStatus{Key: "s1", Owner: owner}).
					Exec(ctx, first)).To(Succeed())
				second := make(chan error, 1)
				go func() {
					second <- statuses.NewCreate().
						Entry(&refStatus{Key: "s2", Owner: owner}).
						Exec(ctx, db)
				}()
				Consistently(second, 50*time.Millisecond).ShouldNot(Receive())
				Expect(first.Commit(ctx)).To(Succeed())
				Eventually(second).Should(Receive(MatchError(ContainSubstring(
					"owner: status s1 already references rack 1",
				))))
				var all []*refStatus
				Expect(statuses.NewRetrieve().Entries(&all).Exec(ctx, db)).
					To(Succeed())
				Expect(all).To(ConsistOf(&refStatus{Key: "s1", Owner: owner}))
			},
		)

		It(
			"Should not commit both a restrict delete and a create of a dependent",
			func(ctx SpecContext) {
				createRack(ctx, 1)
				first := DeferClose(db.OpenTx())
				Expect(racks.NewDelete().
					Where(gorp.MatchKeys[uint32, *refRack](1)).
					Exec(ctx, first)).To(Succeed())
				second := make(chan error, 1)
				go func() {
					second <- createDevice(ctx, &refDevice{Key: "d1", Rack: 1})
				}()
				Consistently(second, 50*time.Millisecond).ShouldNot(Receive())
				Expect(first.Commit(ctx)).To(Succeed())
				Eventually(second).Should(Receive(MatchError(ContainSubstring(
					"rack: rack 1 does not exist",
				))))
				Expect(rackExists(ctx, 1)).To(BeFalse())
				Expect(deviceExists(ctx, "d1")).To(BeFalse())
			},
		)
	})

	Describe("NewUncheckedWriter", func() {
		BeforeEach(func(ctx SpecContext) {
			open(ctx)
		})

		It("Should keep the indexes current without checks", func(ctx SpecContext) {
			Expect(devices.NewUncheckedWriter(db).
				Set(ctx, &refDevice{Key: "a", Rack: 9})).To(Succeed())
			Expect(gorp.WrapWriter[string, *refDevice](db).
				Set(ctx, &refDevice{Key: "b", Rack: 9})).To(Succeed())
			Expect(deviceRef.rack.Get(ctx, db, 9)).
				To(ConsistOf("a", "b"))
		})

		It("Should only check targets that a write changes", func(ctx SpecContext) {
			Expect(devices.NewUncheckedWriter(db).
				Set(ctx, &refDevice{Key: "a", Rack: 9})).To(Succeed())
			createLabels(ctx, "l1")
			labeled := &refDevice{Key: "a", Rack: 9, Labels: []string{"l1"}}
			Expect(createDevice(ctx, labeled)).To(Succeed())
			Expect(createDevice(ctx, &refDevice{Key: "a", Rack: 8})).
				To(MatchError(ContainSubstring("rack: rack 8 does not exist")))
		})

		DescribeTable("Should not check a target that a write keeps, at any position",
			func(ctx SpecContext, labels []string) {
				Expect(devices.NewUncheckedWriter(db).Set(ctx, &refDevice{
					Key:    "a",
					Labels: []string{"gone", "l1"},
				})).To(Succeed())
				createLabels(ctx, "l1", "l2", "l3")
				Expect(createDevice(ctx, &refDevice{Key: "a", Labels: labels})).
					To(Succeed())
			},
			Entry("at its position", []string{"gone", "l1", "l2"}),
			Entry("at a moved position", []string{"l2", "gone", "l1"}),
			Entry("two positions away", []string{"l2", "l3", "gone", "l1"}),
		)

		It("Should index the last of two target changes in one transaction",
			func(ctx SpecContext) {
				createRack(ctx, 1)
				createRack(ctx, 2)
				createRack(ctx, 3)
				Expect(createDevice(ctx, &refDevice{Key: "a", Rack: 1})).To(Succeed())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					for _, rack := range []uint32{2, 3} {
						d := &refDevice{Key: "a", Rack: rack}
						if err := devices.NewCreate().
							Entry(d).
							Exec(ctx, tx); err != nil {
							return err
						}
					}
					return nil
				})).To(Succeed())
				Expect(deviceRef.rack.Get(ctx, db, 3)).To(ConsistOf("a"))
				Expect(deviceRef.rack.Get(ctx, db, 2)).To(BeEmpty())
			},
		)
	})

	Describe("Get", func() {
		BeforeEach(func(ctx SpecContext) {
			open(ctx)
		})

		It(
			"Should find an entry from an observer of its commit",
			func(ctx SpecContext) {
				createRack(ctx, 1)
				var found []string
				DeferCleanup(devices.Observe().OnChange(func(
					context.Context,
					gorp.TxReader[string, *refDevice],
				) {
					found = MustSucceed(deviceRef.rack.Get(ctx, nil, 1))
				}))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return devices.NewCreate().
						Entry(&refDevice{Key: "a", Rack: 1}).
						Exec(ctx, tx)
				})).To(Succeed())
				Expect(found).To(Equal([]string{"a"}))
			},
		)
	})

	Describe("Filter", func() {
		BeforeEach(func(ctx SpecContext) { open(ctx) })

		It("Should find the entries holding a target", func(ctx SpecContext) {
			createRack(ctx, 1)
			createLabels(ctx, "l1", "l2")
			Expect(
				createDevice(
					ctx,
					&refDevice{Key: "a", Rack: 1, Labels: []string{"l1"}},
				),
			).
				To(Succeed())
			Expect(createDevice(ctx, &refDevice{
				Key:    "b",
				Rack:   1,
				Labels: []string{"l1", "l2"},
			})).To(Succeed())
			var res []*refDevice
			Expect(devices.NewRetrieve().
				Where(deviceRef.labels.Filter("l2")).
				Entries(&res).
				Exec(ctx, db)).To(Succeed())
			Expect(res).To(HaveLen(1))
			Expect(res[0].Key).To(Equal("b"))
		})

		It(
			"Should page the entries holding a target in storage order",
			func(ctx SpecContext) {
				createRack(ctx, 1)
				keys := []string{"e", "b", "d", "a", "c"}
				for _, k := range keys {
					Expect(createDevice(ctx, &refDevice{Key: k, Rack: 1})).To(Succeed())
				}
				page := func(after string) []string {
					GinkgoHelper()
					q := devices.NewRetrieve().Where(deviceRef.rack.Filter(1)).Limit(2)
					if after != "" {
						q = q.After(after)
					}
					var res []*refDevice
					Expect(q.Entries(&res).Exec(ctx, db)).To(Succeed())
					return lo.Map(
						res,
						func(d *refDevice, _ int) string { return d.Key },
					)
				}
				first := page("")
				second := page(first[1])
				Expect(slices.Concat(first, second, page(second[1]))).
					To(Equal([]string{"a", "b", "c", "d", "e"}))
			},
		)

		It("Should see writes staged in the same transaction", func(ctx SpecContext) {
			createRack(ctx, 1)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := devices.NewCreate().
					Entry(&refDevice{Key: "a", Rack: 1}).
					Exec(ctx, tx); err != nil {
					return err
				}
				Expect(deviceRef.rack.Get(ctx, tx, 1)).
					To(ConsistOf("a"))
				return nil
			})).To(Succeed())
		})
	})

	Describe("FilterFunc", func() {
		keysAt := func(ctx SpecContext, snap gorp.Snapshot, f gorp.Filter[string, *refDevice]) []string {
			GinkgoHelper()
			var res []*refDevice
			Expect(devices.NewRetrieve().Where(f).Entries(&res).Exec(ctx, snap)).
				To(Succeed())
			return lo.Map(res, func(d *refDevice, _ int) string { return d.Key })
		}
		holdingFunc := func(labels ...string) gorp.Filter[string, *refDevice] {
			return deviceRef.labels.FilterFunc(func(gorp.Context) ([]string, error) {
				return labels, nil
			})
		}
		BeforeEach(func(ctx SpecContext) {
			open(ctx)
			createRack(ctx, 1)
			createLabels(ctx, "l1", "l2", "l3")
			Expect(
				createDevice(
					ctx,
					&refDevice{Key: "a", Rack: 1, Labels: []string{"l1"}},
				),
			).To(Succeed())
			Expect(createDevice(ctx, &refDevice{
				Key:    "b",
				Rack:   1,
				Labels: []string{"l1", "l2"},
			})).To(Succeed())
		})

		It("Should find the entries holding a target", func(ctx SpecContext) {
			Expect(keysAt(ctx, db, holdingFunc("l2"))).To(ConsistOf("b"))
			Expect(keysAt(ctx, db, holdingFunc("l1", "l2"))).To(ConsistOf("a", "b"))
		})

		It("Should match nothing when no entry holds a target", func(ctx SpecContext) {
			Expect(keysAt(ctx, db, holdingFunc("l3"))).To(BeEmpty())
			Expect(keysAt(ctx, db, holdingFunc())).To(BeEmpty())
		})

		It("Should read the targets when the query runs", func(ctx SpecContext) {
			var labels []string
			f := deviceRef.labels.FilterFunc(func(gorp.Context) ([]string, error) {
				return labels, nil
			})
			labels = []string{"l2"}
			Expect(keysAt(ctx, db, f)).To(ConsistOf("b"))
		})

		It("Should pass the snapshot of the query to the function", func(
			ctx SpecContext,
		) {
			tx := DeferClose(db.OpenTx())
			var seen gorp.Snapshot
			f := deviceRef.labels.FilterFunc(func(c gorp.Context) ([]string, error) {
				seen = c.Snapshot
				return []string{"l2"}, nil
			})
			Expect(keysAt(ctx, tx, f)).To(ConsistOf("b"))
			Expect(seen).To(BeIdenticalTo(tx))
		})

		It(
			"Should see a holder staged in the transaction, and only there",
			func(ctx SpecContext) {
				tx := DeferClose(db.OpenTx())
				Expect(devices.NewCreate().
					Entry(&refDevice{Key: "c", Rack: 1, Labels: []string{"l3"}}).
					Exec(ctx, tx)).To(Succeed())
				Expect(devices.NewCreate().
					Entry(&refDevice{Key: "b", Rack: 1, Labels: []string{"l1"}}).
					Exec(ctx, tx)).To(Succeed())
				Expect(keysAt(ctx, tx, holdingFunc("l2", "l3"))).To(ConsistOf("c"))
				Expect(keysAt(ctx, db, holdingFunc("l2", "l3"))).To(ConsistOf("b"))
			},
		)

		It("Should return the error of the function", func(ctx SpecContext) {
			errTargets := errors.New("targets")
			f := deviceRef.labels.FilterFunc(func(gorp.Context) ([]string, error) {
				return nil, errTargets
			})
			var res []*refDevice
			Expect(devices.NewRetrieve().Where(f).Entries(&res).Exec(ctx, db)).
				To(MatchError(errTargets))
		})

		It("Should allocate at most once to build the filter", func(ctx SpecContext) {
			targets := func(gorp.Context) ([]string, error) { return []string{"l2"}, nil }
			var f gorp.Filter[string, *refDevice]
			Expect(testing.AllocsPerRun(100, func() {
				f = deviceRef.labels.FilterFunc(targets)
			})).To(BeNumerically("<=", 1))
			Expect(keysAt(ctx, db, f)).To(ConsistOf("b"))
		})
	})

	Describe("Referenced", func() {
		all := func(string) bool { return true }
		BeforeEach(func(ctx SpecContext) {
			open(ctx)
			createRack(ctx, 1)
			createRack(ctx, 2)
			createRack(ctx, 3)
			Expect(createDevice(ctx, &refDevice{Key: "a", Rack: 1})).To(Succeed())
			Expect(createDevice(ctx, &refDevice{Key: "b", Rack: 2})).To(Succeed())
		})

		It("Should return the targets that an entry holds", func(ctx SpecContext) {
			Expect(deviceRef.rack.Referenced(ctx, db, all, 1, 2, 3)).
				To(Equal(set.New[uint32](1, 2)))
		})

		It("Should count only the entries that in accepts", func(ctx SpecContext) {
			Expect(createDevice(ctx, &refDevice{Key: "c", Rack: 2})).To(Succeed())
			c := func(k string) bool { return k == "c" }
			Expect(deviceRef.rack.Referenced(ctx, db, c, 1, 2, 3)).
				To(Equal(set.New[uint32](2)))
		})

		It("Should see writes staged in the same transaction", func(ctx SpecContext) {
			tx := DeferClose(db.OpenTx())
			Expect(devices.NewCreate().
				Entry(&refDevice{Key: "a", Rack: 3}).
				Exec(ctx, tx)).To(Succeed())
			Expect(deviceRef.rack.Referenced(ctx, tx, all, 1, 2, 3)).
				To(Equal(set.New[uint32](2, 3)))
			Expect(deviceRef.rack.Referenced(ctx, db, all, 1, 2, 3)).
				To(Equal(set.New[uint32](1, 2)))
		})

		It("Should drop a target once no entry holds it", func(ctx SpecContext) {
			Expect(devices.NewDelete().
				Where(gorp.MatchKeys[string, *refDevice]("b")).
				Exec(ctx, db)).To(Succeed())
			Expect(deviceRef.rack.Referenced(ctx, db, all, 1, 2)).
				To(Equal(set.New[uint32](1)))
		})

		It(
			"Should count the holders of a commit that applies while it reads",
			func(ctx SpecContext) {
				store := &commitHook{}
				slow := DeferClose(wrapMsgpack(store.open()))
				StartRun(slow.Run)
				rackTable := MustOpen(gorp.OpenTable(
					ctx,
					gorp.TableConfig[uint32, *refRack]{DB: slow, Name: "rack"},
				))
				rack := newDeviceRefs().rack
				deviceTable := MustOpen(gorp.OpenTable(
					ctx,
					gorp.TableConfig[string, *refDevice]{
						DB:         slow,
						Name:       "device",
						References: []gorp.Reference[string, *refDevice]{rack},
					},
				))
				Expect(rackTable.NewCreate().
					Entries(&[]*refRack{{Key: 1}, {Key: 2}}).
					Exec(ctx, slow)).To(Succeed())
				tx := DeferClose(slow.OpenTx())
				Expect(deviceTable.NewCreate().
					Entries(&[]*refDevice{{Key: "a", Rack: 1}, {Key: "b", Rack: 2}}).
					Exec(ctx, tx)).To(Succeed())
				var (
					reading   = make(chan struct{})
					committed = make(chan struct{})
					result    = make(chan set.Set[uint32], 1)
					once      bool
				)
				in := func(string) bool {
					if !once {
						once = true
						close(reading)
						select {
						case <-committed:
						case <-ctx.Done():
						}
					}
					return true
				}
				store.during = func() {
					store.during = nil
					go func() {
						defer GinkgoRecover()
						result <- MustSucceed(rack.Referenced(ctx, slow, in, 1, 2))
					}()
					Eventually(reading).Should(BeClosed())
				}
				Expect(tx.Commit(ctx)).To(Succeed())
				close(committed)
				Eventually(result).Should(Receive(Equal(set.New[uint32](1, 2))))
			},
		)
	})

	Describe("AllReferenced", func() {
		BeforeEach(func(ctx SpecContext) {
			open(ctx)
			createRack(ctx, 1)
			createRack(ctx, 2)
			createRack(ctx, 3)
			Expect(createDevice(ctx, &refDevice{Key: "a", Rack: 1})).To(Succeed())
			Expect(createDevice(ctx, &refDevice{Key: "b", Rack: 2})).To(Succeed())
		})

		It("Should return every target that an entry holds", func(ctx SpecContext) {
			Expect(deviceRef.rack.AllReferenced(ctx, db)).
				To(ConsistOf(uint32(1), uint32(2)))
		})

		It("Should see writes staged in the same transaction", func(ctx SpecContext) {
			tx := DeferClose(db.OpenTx())
			Expect(devices.NewCreate().
				Entry(&refDevice{Key: "a", Rack: 3}).
				Exec(ctx, tx)).To(Succeed())
			Expect(deviceRef.rack.AllReferenced(ctx, tx)).
				To(ConsistOf(uint32(2), uint32(3)))
			Expect(deviceRef.rack.AllReferenced(ctx, db)).
				To(ConsistOf(uint32(1), uint32(2)))
		})

		It("Should drop a target once no entry holds it", func(ctx SpecContext) {
			Expect(devices.NewDelete().
				Where(gorp.MatchKeys[string, *refDevice]("b")).
				Exec(ctx, db)).To(Succeed())
			Expect(deviceRef.rack.AllReferenced(ctx, db)).To(ConsistOf(uint32(1)))
		})

		It("Should count a target of a commit in flight", func(ctx SpecContext) {
			store := &commitHook{}
			inFlight := DeferClose(wrapMsgpack(store.open()))
			StartRun(inFlight.Run)
			refs := newDeviceRefs()
			rackTable := MustOpen(
				gorp.OpenTable(ctx, gorp.TableConfig[uint32, *refRack]{
					DB:   inFlight,
					Name: "rack",
				}),
			)
			deviceTable := MustOpen(
				gorp.OpenTable(ctx, gorp.TableConfig[string, *refDevice]{
					DB:         inFlight,
					Name:       "device",
					References: refs.all(),
				}),
			)
			Expect(rackTable.NewCreate().
				Entry(&refRack{Key: 1}).
				Exec(ctx, inFlight)).To(Succeed())
			var held []uint32
			store.during = func() { held = MustSucceed(refs.rack.AllReferenced(ctx, nil)) }
			Expect(deviceTable.NewCreate().
				Entry(&refDevice{Key: "a", Rack: 1}).
				Exec(ctx, inFlight)).To(Succeed())
			Expect(held).To(ConsistOf(uint32(1)))
		})
	})

	Describe("FilterHolding", func() {
		BeforeEach(func(ctx SpecContext) {
			open(ctx)
			createRack(ctx, 1)
			createLabels(ctx, "l")
			Expect(
				createDevice(ctx, &refDevice{Key: "a", Rack: 1, Labels: []string{"l"}}),
			).
				To(Succeed())
			Expect(createDevice(ctx, &refDevice{Key: "b", Rack: 1})).To(Succeed())
		})
		keysOf := func(ctx SpecContext, tx gorp.Tx, holding bool) []string {
			GinkgoHelper()
			var res []*refDevice
			Expect(devices.NewRetrieve().
				Where(deviceRef.labels.FilterHolding(holding)).
				Entries(&res).
				Exec(ctx, tx)).To(Succeed())
			return lo.Map(res, func(d *refDevice, _ int) string { return d.Key })
		}

		It("Should find the entries that hold a target or none", func(ctx SpecContext) {
			Expect(keysOf(ctx, db, true)).To(ConsistOf("a"))
			Expect(keysOf(ctx, db, false)).To(ConsistOf("b"))
		})

		It("Should see writes staged in the same transaction", func(ctx SpecContext) {
			tx := DeferClose(db.OpenTx())
			Expect(devices.NewCreate().
				Entry(&refDevice{Key: "a", Rack: 1}).
				Exec(ctx, tx)).To(Succeed())
			Expect(keysOf(ctx, tx, false)).To(ConsistOf("a", "b"))
			Expect(keysOf(ctx, tx, true)).To(BeEmpty())
		})

		It("Should drop the entries a delete removes", func(ctx SpecContext) {
			Expect(devices.NewDelete().
				Where(gorp.MatchKeys[string, *refDevice]("b")).
				Exec(ctx, db)).To(Succeed())
			Expect(keysOf(ctx, db, false)).To(BeEmpty())
		})
	})

	Describe("FilterAs", func() {
		BeforeEach(func(ctx SpecContext) {
			open(ctx)
			createRack(ctx, 1)
			createRack(ctx, 2)
			Expect(createDevice(ctx, &refDevice{Key: "a", Rack: 1})).To(Succeed())
			Expect(createDevice(ctx, &refDevice{Key: "b", Rack: 2})).To(Succeed())
		})

		It(
			"Should find the entries holding a target as another entry type",
			func(ctx SpecContext) {
				var res []*refDeviceName
				Expect(gorp.NewRetrieve[string, *refDeviceName]().
					Where(deviceRef.rack.FilterAs[*refDeviceName](2)).
					Entries(&res).
					Exec(ctx, db)).To(Succeed())
				Expect(res).To(Equal([]*refDeviceName{{Key: "b"}}))
			},
		)

		It(
			"Should match no entry that a concurrent write moved off the target",
			func(ctx SpecContext) {
				done := make(chan struct{})
				go func() {
					defer GinkgoRecover()
					defer close(done)
					for i := range 2000 {
						Expect(createDevice(
							ctx,
							&refDevice{Key: "a", Rack: uint32(1 + i%2)},
						)).To(Succeed())
					}
				}()
				matched := set.New[uint32]()
				for writing := true; writing; {
					select {
					case <-done:
						writing = false
					default:
					}
					var res []*refDeviceRack
					Expect(gorp.NewRetrieve[string, *refDeviceRack]().
						Where(deviceRef.rack.FilterAs[*refDeviceRack](2)).
						Entries(&res).
						Exec(ctx, db)).To(Succeed())
					for _, d := range res {
						matched.Add(d.Rack)
					}
				}
				Expect(matched).To(Equal(set.New[uint32](2)))
			},
		)

		It(
			"Should find the entries of another table whose key holds a target",
			func(ctx SpecContext) {
				Expect(gorp.NewCreate[string, *refDeviceNote]().
					Entries(&[]*refDeviceNote{
						{Key: "a", Note: "x"},
						{Key: "b", Note: "y"},
						{Key: "c", Note: "z"},
					}).
					Exec(ctx, db)).To(Succeed())
				var res []*refDeviceNote
				Expect(gorp.NewRetrieve[string, *refDeviceNote]().
					Where(deviceRef.rack.FilterAs[*refDeviceNote](2)).
					Entries(&res).
					Exec(ctx, db)).To(Succeed())
				Expect(res).To(Equal([]*refDeviceNote{{Key: "b", Note: "y"}}))
			},
		)

		It("Should see writes staged in the same transaction", func(ctx SpecContext) {
			tx := DeferClose(db.OpenTx())
			Expect(devices.NewCreate().
				Entry(&refDevice{Key: "c", Rack: 2}).
				Exec(ctx, tx)).To(Succeed())
			var res []*refDeviceName
			Expect(gorp.NewRetrieve[string, *refDeviceName]().
				Where(deviceRef.rack.FilterAs[*refDeviceName](2)).
				Entries(&res).
				Exec(ctx, tx)).To(Succeed())
			Expect(
				res,
			).To(ConsistOf(&refDeviceName{Key: "b"}, &refDeviceName{Key: "c"}))
		})
	})

	Describe("Targets", func() {
		BeforeEach(func(ctx SpecContext) { open(ctx) })

		It("Should return each target of an entry in the order of the references", func(
			ctx SpecContext,
		) {
			d := &refDevice{Key: "a", Rack: 1, Parent: "p", Labels: []string{"x", "y"}}
			Expect(devices.Targets(d)).To(Equal([]gorp.Target{
				{Table: "rack", Key: "1"},
				{Table: "device", Key: "p"},
				{Table: "label", Key: "x"},
				{Table: "label", Key: "y"},
			}))
		})

		It("Should return nothing for an entry that holds no target", func() {
			Expect(statuses.Targets(&refStatus{Key: "s"})).To(BeEmpty())
		})
	})

	Describe("Dependents", func() {
		BeforeEach(func(ctx SpecContext) { open(ctx) })

		It(
			"Should list the entries of every table that hold a target",
			func(ctx SpecContext) {
				createRack(ctx, 1)
				Expect(createDevice(ctx, &refDevice{Key: "a", Rack: 1})).To(Succeed())
				Expect(statuses.NewCreate().
					Entry(&refStatus{Key: "s", Owner: &refOwner{Table: "rack", Key: "1"}}).
					Exec(ctx, db)).To(Succeed())
				Expect(racks.Dependents(ctx, db, 1)).To(ConsistOf(
					gorp.Dependent{
						Holder:    gorp.Target{Table: "device", Key: "a"},
						Reference: "rack",
						Kind:      gorp.Place,
					},
					gorp.Dependent{
						Holder:    gorp.Target{Table: "status", Key: "s"},
						Reference: "owner",
						Kind:      gorp.Place,
					},
				))
			},
		)

		It("Should return nothing for a target no entry holds", func(ctx SpecContext) {
			createRack(ctx, 1)
			Expect(racks.Dependents(ctx, db, 1)).To(BeEmpty())
		})

		It("Should list the entries that hold a target through a snapshot", func(
			ctx SpecContext,
		) {
			createRack(ctx, 1)
			Expect(createDevice(ctx, &refDevice{Key: "a", Rack: 1})).To(Succeed())
			var deps []gorp.Dependent
			Expect(db.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
				deps, err = racks.Dependents(ctx, snap, 1)
				return err
			})).To(Succeed())
			Expect(deps).To(Equal([]gorp.Dependent{{
				Holder:    gorp.Target{Table: "device", Key: "a"},
				Reference: "rack",
				Kind:      gorp.Place,
			}}))
		})

		It("Should see writes staged in the same transaction", func(ctx SpecContext) {
			createRack(ctx, 1)
			Expect(createDevice(ctx, &refDevice{Key: "a", Rack: 1})).To(Succeed())
			tx := DeferClose(db.OpenTx())
			Expect(devices.NewDelete().
				Where(gorp.MatchKeys[string, *refDevice]("a")).
				Exec(ctx, tx)).To(Succeed())
			Expect(racks.Dependents(ctx, tx, 1)).To(BeEmpty())
			Expect(racks.Dependents(ctx, db, 1)).To(HaveLen(1))
		})

		It("Should list the dependents of each key at its position", func(
			ctx SpecContext,
		) {
			createRack(ctx, 1)
			createRack(ctx, 2)
			createRack(ctx, 3)
			Expect(createDevice(ctx, &refDevice{Key: "a", Rack: 1})).To(Succeed())
			Expect(createDevice(ctx, &refDevice{Key: "b", Rack: 2})).To(Succeed())
			Expect(statuses.NewCreate().
				Entry(&refStatus{Key: "s", Owner: &refOwner{Table: "rack", Key: "2"}}).
				Exec(ctx, db)).To(Succeed())
			deps := MustSucceed(racks.DependentsEach(ctx, db, []uint32{1, 2, 3}))
			Expect(deps).To(HaveLen(3))
			Expect(deps[0]).To(Equal([]gorp.Dependent{{
				Holder:    gorp.Target{Table: "device", Key: "a"},
				Reference: "rack",
				Kind:      gorp.Place,
			}}))
			Expect(deps[1]).To(ConsistOf(
				gorp.Dependent{
					Holder:    gorp.Target{Table: "device", Key: "b"},
					Reference: "rack",
					Kind:      gorp.Place,
				},
				gorp.Dependent{
					Holder:    gorp.Target{Table: "status", Key: "s"},
					Reference: "owner",
					Kind:      gorp.Place,
				},
			))
			Expect(deps[2]).To(BeEmpty())
		})

		It("Should see writes staged in the same transaction for each key", func(
			ctx SpecContext,
		) {
			createRack(ctx, 1)
			createRack(ctx, 2)
			Expect(createDevice(ctx, &refDevice{Key: "a", Rack: 1})).To(Succeed())
			tx := DeferClose(db.OpenTx())
			Expect(devices.NewCreate().
				Entry(&refDevice{Key: "a", Rack: 2}).
				Exec(ctx, tx)).To(Succeed())
			deps := MustSucceed(racks.DependentsEach(ctx, tx, []uint32{1, 2}))
			Expect(deps[0]).To(BeEmpty())
			Expect(deps[1]).To(HaveLen(1))
		})
	})

	Describe("Uses", func() {
		BeforeEach(func(ctx SpecContext) { open(ctx) })

		It("Should list the entries that hold a target through a use reference", func(
			ctx SpecContext,
		) {
			createRack(ctx, 1)
			createLabels(ctx, "l1")
			Expect(
				createDevice(
					ctx,
					&refDevice{Key: "a", Rack: 1, Labels: []string{"l1"}},
				),
			).
				To(Succeed())
			Expect(labels.Uses(ctx, db, "l1")).
				To(Equal([]gorp.Target{{Table: "device", Key: "a"}}))
		})

		It("Should list an entry that holds a target through two use references once",
			func(ctx SpecContext) {
				use := func(name string, of func(b *refBadge) string) gorp.Reference[
					string,
					*refBadge,
				] {
					return gorp.NewKeyReference(
						gorp.KeyReferenceConfig[string, *refBadge, string]{
							Name:     name,
							Table:    "label",
							OnDelete: gorp.Restrict,
							Kind:     gorp.Use,
							Targets:  func(b *refBadge) []string { return []string{of(b)} },
						},
					)
				}
				badges := MustOpen(
					gorp.OpenTable(ctx, gorp.TableConfig[string, *refBadge]{
						DB:   db,
						Name: "badge",
						References: []gorp.Reference[string, *refBadge]{
							use("front", func(b *refBadge) string { return b.Front }),
							use("back", func(b *refBadge) string { return b.Back }),
						},
					}),
				)
				createLabels(ctx, "l1")
				Expect(badges.NewCreate().
					Entry(&refBadge{Key: "b", Front: "l1", Back: "l1"}).
					Exec(ctx, db)).To(Succeed())
				Expect(labels.Uses(ctx, db, "l1")).
					To(Equal([]gorp.Target{{Table: "badge", Key: "b"}}))
			},
		)

		It("Should leave out the entries that hold a target through a place reference",
			func(ctx SpecContext) {
				createRack(ctx, 1)
				Expect(createDevice(ctx, &refDevice{Key: "a", Rack: 1})).To(Succeed())
				Expect(statuses.NewCreate().
					Entry(&refStatus{Key: "s", Owner: &refOwner{Table: "rack", Key: "1"}}).
					Exec(ctx, db)).To(Succeed())
				Expect(racks.Uses(ctx, db, 1)).To(BeEmpty())
			},
		)
	})

	Describe("DB.Uses", func() {
		BeforeEach(func(ctx SpecContext) { open(ctx) })

		It("Should list the records that use a target", func(ctx SpecContext) {
			createRack(ctx, 1)
			createLabels(ctx, "l1", "l2")
			Expect(createDevice(ctx, &refDevice{
				Key:    "a",
				Rack:   1,
				Labels: []string{"l1"},
			})).To(Succeed())
			Expect(db.Uses(ctx, db, gorp.Target{Table: "label", Key: "l1"})).
				To(Equal([]gorp.Target{{Table: "device", Key: "a"}}))
			Expect(db.Uses(ctx, db, gorp.Target{Table: "label", Key: "l2"})).
				To(BeEmpty())
		})

		It("Should leave out the records placed in the target", func(ctx SpecContext) {
			createRack(ctx, 1)
			Expect(createDevice(ctx, &refDevice{Key: "a", Rack: 1})).To(Succeed())
			Expect(db.Uses(ctx, db, gorp.Target{Table: "rack", Key: "1"})).
				To(BeEmpty())
		})

		It("Should see writes staged in the same transaction", func(ctx SpecContext) {
			createRack(ctx, 1)
			createLabels(ctx, "l1")
			tx := DeferClose(db.OpenTx())
			Expect(devices.NewCreate().
				Entry(&refDevice{Key: "a", Rack: 1, Labels: []string{"l1"}}).
				Exec(ctx, tx)).To(Succeed())
			label := gorp.Target{Table: "label", Key: "l1"}
			Expect(db.Uses(ctx, tx, label)).
				To(Equal([]gorp.Target{{Table: "device", Key: "a"}}))
			Expect(db.Uses(ctx, db, label)).To(BeEmpty())
		})

		It("Should return none for a table that no reference points at", func(
			ctx SpecContext,
		) {
			Expect(db.Uses(ctx, db, gorp.Target{Table: "none", Key: "a"})).To(BeEmpty())
		})
	})

	Describe("PlacedIn", func() {
		BeforeEach(func(ctx SpecContext) { open(ctx) })

		It("Should list the records placed in a target", func(ctx SpecContext) {
			createRack(ctx, 1)
			Expect(createDevice(ctx, &refDevice{Key: "a", Rack: 1})).To(Succeed())
			Expect(statuses.NewCreate().
				Entry(&refStatus{Key: "s", Owner: &refOwner{Table: "rack", Key: "1"}}).
				Exec(ctx, db)).To(Succeed())
			Expect(gorp.PlacedIn(ctx, db, gorp.Target{Table: "rack", Key: "1"})).
				To(ConsistOf(
					gorp.Target{Table: "device", Key: "a"},
					gorp.Target{Table: "status", Key: "s"},
				))
		})

		It("Should leave out the records that only use a target", func(
			ctx SpecContext,
		) {
			createRack(ctx, 1)
			createLabels(ctx, "l1")
			Expect(createDevice(ctx, &refDevice{
				Key:    "a",
				Rack:   1,
				Labels: []string{"l1"},
			})).To(Succeed())
			Expect(
				gorp.PlacedIn(ctx, db, gorp.Target{Table: "label", Key: "l1"}),
			).To(BeEmpty())
		})
	})

	Describe("PlacedIn and LinksOf in a transaction", func() {
		BeforeEach(func(ctx SpecContext) { open(ctx) })

		It("Should see writes staged in the same transaction", func(ctx SpecContext) {
			createRack(ctx, 1)
			tx := DeferClose(db.OpenTx())
			Expect(devices.NewCreate().
				Entry(&refDevice{Key: "a", Rack: 1}).
				Exec(ctx, tx)).To(Succeed())
			rack := gorp.Target{Table: "rack", Key: "1"}
			device := gorp.Target{Table: "device", Key: "a"}
			Expect(gorp.PlacedIn(ctx, tx, rack)).To(Equal([]gorp.Target{device}))
			Expect(gorp.LinksOf(ctx, tx, device)).To(Equal([]gorp.Link{
				{Target: rack, Kind: gorp.Place},
			}))
			Expect(gorp.PlacedIn(ctx, db, rack)).To(BeEmpty())
			Expect(gorp.LinksOf(ctx, db, device)).Error().
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("LinksOf", func() {
		BeforeEach(func(ctx SpecContext) { open(ctx) })

		It("Should return the links that a stored record holds", func(ctx SpecContext) {
			createRack(ctx, 1)
			createLabels(ctx, "l1")
			Expect(createDevice(ctx, &refDevice{
				Key:    "a",
				Rack:   1,
				Labels: []string{"l1"},
			})).To(Succeed())
			Expect(gorp.LinksOf(ctx, db, gorp.Target{Table: "device", Key: "a"})).
				To(ConsistOf(
					gorp.Link{
						Target: gorp.Target{Table: "rack", Key: "1"},
						Kind:   gorp.Place,
					},
					gorp.Link{
						Target: gorp.Target{Table: "label", Key: "l1"},
						Kind:   gorp.Use,
					},
				))
		})

		It("Should return a not found error for a missing record", func(
			ctx SpecContext,
		) {
			Expect(gorp.LinksOf(ctx, db, gorp.Target{Table: "device", Key: "z"})).
				Error().To(MatchError(query.ErrNotFound))
		})

		It("Should return an error for a table that is not open", func(
			ctx SpecContext,
		) {
			Expect(gorp.LinksOf(ctx, db, gorp.Target{Table: "pump", Key: "a"})).
				Error().To(MatchError(`[gorp] - no open table is named "pump"`))
		})
	})

	Describe("LinksIn", func() {
		BeforeEach(func(ctx SpecContext) { open(ctx) })

		It("Should return the links of an entry that is not stored", func() {
			Expect(devices.LinksIn(&refDevice{
				Key:    "a",
				Rack:   1,
				Labels: []string{"l1", "l2"},
			})).To(ConsistOf(
				gorp.Link{
					Target: gorp.Target{Table: "rack", Key: "1"}, Kind: gorp.Place,
				},
				gorp.Link{
					Target: gorp.Target{Table: "label", Key: "l1"}, Kind: gorp.Use,
				},
				gorp.Link{
					Target: gorp.Target{Table: "label", Key: "l2"}, Kind: gorp.Use,
				},
			))
		})
	})

	Describe("Delete", func() {
		BeforeEach(func(ctx SpecContext) { open(ctx) })

		It(
			"Should refuse to delete a target that an entry restricts",
			func(ctx SpecContext) {
				createRack(ctx, 1)
				Expect(createDevice(ctx, &refDevice{Key: "d1", Rack: 1})).To(Succeed())
				err := racks.NewDelete().
					Where(gorp.MatchKeys[uint32, *refRack](1)).
					Exec(ctx, db)
				Expect(err).To(MatchError(validate.ErrValidation))
				Expect(err).To(MatchError(
					"cannot delete rack 1 because device d1 references it through rack: " +
						"validation error",
				))
				Expect(
					MustBeOK(errors.AsType[gorp.RestrictError](err)),
				).To(Equal(gorp.RestrictError{
					Target:    gorp.NewTarget("rack", uint32(1)),
					Holder:    gorp.NewTarget("device", "d1"),
					Reference: "rack",
				}))
				Expect(rackExists(ctx, 1)).To(BeTrue())
			},
		)

		It(
			"Should stop following the references of a closed table",
			func(ctx SpecContext) {
				createRack(ctx, 1)
				Expect(createDevice(ctx, &refDevice{Key: "d1", Rack: 1})).To(Succeed())
				Expect(devices.Close()).To(Succeed())
				Expect(racks.NewDelete().
					Where(gorp.MatchKeys[uint32, *refRack](1)).
					Exec(ctx, db)).To(Succeed())
			},
		)
		It(
			"Should delete a restricted target once nothing references it",
			func(ctx SpecContext) {
				createRack(ctx, 1)
				Expect(createDevice(ctx, &refDevice{Key: "d1", Rack: 1})).To(Succeed())
				Expect(devices.NewDelete().
					Where(gorp.MatchKeys[string, *refDevice]("d1")).
					Exec(ctx, db)).To(Succeed())
				Expect(racks.NewDelete().
					Where(gorp.MatchKeys[uint32, *refRack](1)).
					Exec(ctx, db)).To(Succeed())
			},
		)

		It(
			"Should see a dependent created earlier in the same transaction",
			func(ctx SpecContext) {
				createRack(ctx, 1)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					if err := devices.NewCreate().
						Entry(&refDevice{Key: "d1", Rack: 1}).
						Exec(ctx, tx); err != nil {
						return err
					}
					return racks.NewDelete().
						Where(gorp.MatchKeys[uint32, *refRack](1)).
						Exec(ctx, tx)
				})).To(MatchError(ContainSubstring("references it through rack")))
			},
		)

		It(
			"Should cascade through self and polymorphic references",
			func(ctx SpecContext) {
				createRack(ctx, 1)
				Expect(createDevice(ctx, &refDevice{Key: "a", Rack: 1})).To(Succeed())
				Expect(createDevice(ctx, &refDevice{Key: "b", Rack: 1, Parent: "a"})).
					To(Succeed())
				Expect(createDevice(ctx, &refDevice{Key: "c", Rack: 1, Parent: "b"})).
					To(Succeed())
				Expect(statuses.NewCreate().Entry(&refStatus{
					Key:   "s",
					Owner: &refOwner{Table: "device", Key: "c"},
				}).Exec(ctx, db)).To(Succeed())
				Expect(devices.NewDelete().
					Where(gorp.MatchKeys[string, *refDevice]("a")).
					Exec(ctx, db)).To(Succeed())
				Expect(deviceExists(ctx, "a")).To(BeFalse())
				Expect(deviceExists(ctx, "b")).To(BeFalse())
				Expect(deviceExists(ctx, "c")).To(BeFalse())
				Expect(statuses.NewRetrieve().
					Where(gorp.MatchKeys[string, *refStatus]("s")).
					Exec(ctx, db)).To(MatchError(query.ErrNotFound))
			},
		)

		It(
			"Should run guards only on the entries the query matches",
			func(ctx SpecContext) {
				createRack(ctx, 1)
				Expect(createDevice(ctx, &refDevice{Key: "a", Rack: 1})).To(Succeed())
				Expect(createDevice(ctx, &refDevice{Key: "b", Rack: 1, Parent: "a"})).
					To(Succeed())
				Expect(devices.NewDelete().
					Where(gorp.MatchKeys[string, *refDevice]("a")).
					Guard(func(_ gorp.Context, d *refDevice) error {
						if d.Parent != "" {
							return validate.ErrValidation
						}
						return nil
					}).
					Exec(ctx, db)).To(Succeed())
				Expect(deviceExists(ctx, "b")).To(BeFalse())
			},
		)

		It(
			"Should detach a deleted target from the entries it keeps",
			func(ctx SpecContext) {
				createRack(ctx, 1)
				createLabels(ctx, "l1", "l2")
				Expect(createDevice(ctx, &refDevice{
					Key:    "d1",
					Rack:   1,
					Labels: []string{"l1", "l2"},
				})).To(Succeed())
				Expect(labels.NewDelete().
					Where(gorp.MatchKeys[string, *refLabel]("l1")).
					Exec(ctx, db)).To(Succeed())
				var d *refDevice
				Expect(devices.NewRetrieve().
					Where(gorp.MatchKeys[string, *refDevice]("d1")).
					Entry(&d).
					Exec(ctx, db)).To(Succeed())
				Expect(d.Labels).To(Equal([]string{"l2"}))
				keys := MustSucceed(deviceRef.labels.Get(ctx, nil, "l1"))
				Expect(keys).To(BeEmpty())
			},
		)

		Describe("OnRewrite", func() {
			var detached []*refDevice
			BeforeEach(func(ctx SpecContext) {
				detached = nil
				onRewrite = func(ctx context.Context, tx gorp.Tx, d *refDevice) error {
					detached = append(detached, d)
					return racks.NewCreate().Entry(&refRack{Key: 7}).Exec(ctx, tx)
				}
				createRack(ctx, 1)
				createLabels(ctx, "l1", "l2")
				Expect(createDevice(ctx, &refDevice{
					Key:    "d1",
					Rack:   1,
					Labels: []string{"l1", "l2"},
				})).To(Succeed())
				Expect(createDevice(ctx, &refDevice{
					Key:    "d2",
					Rack:   1,
					Labels: []string{"l2"},
				})).To(Succeed())
			})

			It(
				"Should run the hook in the delete's transaction with the entry as written",
				func(ctx SpecContext) {
					tx := DeferClose(db.OpenTx())
					Expect(labels.NewDelete().
						Where(gorp.MatchKeys[string, *refLabel]("l1")).
						Exec(ctx, tx)).To(Succeed())
					Expect(detached).To(HaveLen(1))
					Expect(detached[0].Key).To(Equal("d1"))
					Expect(detached[0].Labels).To(Equal([]string{"l2"}))
					Expect(rackExists(ctx, 7)).To(BeFalse())
					Expect(tx.Commit(ctx)).To(Succeed())
					Expect(rackExists(ctx, 7)).To(BeTrue())
				},
			)

			It("Should fail the delete when the hook fails", func(ctx SpecContext) {
				hookErr := errors.New("hook failed")
				onRewrite = func(context.Context, gorp.Tx, *refDevice) error {
					return hookErr
				}
				Expect(labels.NewDelete().
					Where(gorp.MatchKeys[string, *refLabel]("l1")).
					Exec(ctx, db)).To(MatchError(hookErr))
				var d *refDevice
				Expect(devices.NewRetrieve().
					Where(gorp.MatchKeys[string, *refDevice]("d1")).
					Entry(&d).
					Exec(ctx, db)).To(Succeed())
				Expect(d.Labels).To(Equal([]string{"l1", "l2"}))
			})
		})
	})

	Describe("OnTargetSet", func() {
		var set []string
		BeforeEach(func() {
			watched = []string{"label", "rack"}
			DeferCleanup(func() { watched = nil })
		})
		JustBeforeEach(func(ctx SpecContext) {
			open(ctx)
			createRack(ctx, 1)
			createLabels(ctx, "l1", "l2")
			Expect(createDevice(ctx, &refDevice{
				Key:    "d1",
				Rack:   1,
				Labels: []string{"l1", "l2"},
			})).To(Succeed())
			Expect(createDevice(ctx, &refDevice{
				Key:    "d2",
				Rack:   1,
				Labels: []string{"l2"},
			})).To(Succeed())
			set = nil
			onTargetSet = func(ctx context.Context, tx gorp.Tx, d *refDevice) error {
				set = append(set, d.Key)
				return racks.NewCreate().Entry(&refRack{Key: 7}).Exec(ctx, tx)
			}
		})

		It(
			"Should run the hook in the write's transaction for each entry that uses "+
				"the target",
			func(ctx SpecContext) {
				tx := DeferClose(db.OpenTx())
				Expect(
					labels.NewCreate().Entry(&refLabel{Key: "l2"}).Exec(ctx, tx),
				).
					To(Succeed())
				Expect(set).To(ConsistOf("d1", "d2"))
				Expect(rackExists(ctx, 7)).To(BeFalse())
				Expect(tx.Commit(ctx)).To(Succeed())
				Expect(rackExists(ctx, 7)).To(BeTrue())
			},
		)

		It("Should not run the hook for a target that no entry uses", func(
			ctx SpecContext,
		) {
			createLabels(ctx, "l3")
			Expect(set).To(BeEmpty())
		})

		It("Should not run the hook for a Place reference", func(ctx SpecContext) {
			createRack(ctx, 1)
			Expect(set).To(BeEmpty())
		})

		It("Should fail the write when the hook fails", func(ctx SpecContext) {
			hookErr := errors.New("hook failed")
			onTargetSet = func(context.Context, gorp.Tx, *refDevice) error {
				return hookErr
			}
			Expect(labels.NewCreate().Entry(&refLabel{Key: "l1"}).Exec(ctx, db)).
				To(MatchError(hookErr))
		})

		Context("When the table does not watch the target's table", func() {
			BeforeEach(func() { watched = []string{"rack"} })

			It("Should not run the hook", func(ctx SpecContext) {
				createLabels(ctx, "l1")
				Expect(set).To(BeEmpty())
			})
		})
	})

	Describe("Delete size", func() {
		BeforeEach(func(ctx SpecContext) { open(ctx, gorp.WithMaxDeleteSize(2)) })

		It(
			"Should refuse a delete that cascades past the limit",
			func(ctx SpecContext) {
				createRack(ctx, 1)
				Expect(createDevice(ctx, &refDevice{Key: "a", Rack: 1})).To(Succeed())
				Expect(createDevice(ctx, &refDevice{Key: "b", Rack: 1, Parent: "a"})).
					To(Succeed())
				Expect(createDevice(ctx, &refDevice{Key: "c", Rack: 1, Parent: "b"})).
					To(Succeed())
				Expect(devices.NewDelete().
					Where(gorp.MatchKeys[string, *refDevice]("a")).
					Exec(ctx, db)).To(MatchError(ContainSubstring(
					"deleting device a would change more than 2 entries",
				)))
				Expect(deviceExists(ctx, "a")).To(BeTrue())
				Expect(deviceExists(ctx, "c")).To(BeTrue())
			},
		)

		It("Should count detached dependents toward the limit", func(ctx SpecContext) {
			createRack(ctx, 1)
			Expect(labels.NewCreate().Entry(&refLabel{Key: "l"}).Exec(ctx, db)).
				To(Succeed())
			for _, k := range []string{"a", "b"} {
				Expect(createDevice(ctx, &refDevice{
					Key:    k,
					Rack:   1,
					Labels: []string{"l"},
				})).To(Succeed())
			}
			Expect(labels.NewDelete().
				Where(gorp.MatchKeys[string, *refLabel]("l")).
				Exec(ctx, db)).To(MatchError(ContainSubstring(
				"deleting label l would change more than 2 entries",
			)))
		})

		It(
			"Should refuse a delete that more dependents restrict than the limit",
			func(ctx SpecContext) {
				createRack(ctx, 1)
				for _, k := range []string{"a", "b", "c"} {
					Expect(createDevice(ctx, &refDevice{Key: k, Rack: 1})).To(Succeed())
				}
				Expect(racks.NewDelete().
					Where(gorp.MatchKeys[uint32, *refRack](1)).
					Exec(ctx, db)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("cannot delete rack 1 because device")),
				))
				Expect(rackExists(ctx, 1)).To(BeTrue())
			},
		)

		It(
			"Should count the entries the query names toward the limit",
			func(ctx SpecContext) {
				for _, k := range []uint32{1, 2, 3} {
					createRack(ctx, k)
				}
				Expect(racks.NewDelete().
					Where(gorp.MatchKeys[uint32, *refRack](1, 2, 3)).
					Exec(ctx, db)).To(MatchError(ContainSubstring(
					"would change more than 2 entries",
				)))
			},
		)
	})

	Describe("References", func() {
		BeforeEach(func(ctx SpecContext) { open(ctx) })

		It("Should list each reference that points at a table", func() {
			Expect(db.References("rack")).To(ConsistOf(
				gorp.ReferenceInfo{
					ID:       gorp.ReferenceID{Table: "device", Name: "rack"},
					OnDelete: gorp.Restrict,
					Kind:     gorp.Place,
				},
				gorp.ReferenceInfo{
					ID:        gorp.ReferenceID{Table: "status", Name: "owner"},
					OnDelete:  gorp.Cascade,
					Kind:      gorp.Place,
					Retargets: true,
				},
			))
		})

		It("Should list no reference for a table that none points at", func() {
			Expect(db.References("nothing")).To(BeEmpty())
		})
	})

	Describe("Retarget", func() {
		BeforeEach(func(ctx SpecContext) {
			open(ctx)
			createRack(ctx, 1)
		})
		retrieveDevice := func(ctx SpecContext, key string) *refDevice {
			GinkgoHelper()
			var d *refDevice
			Expect(devices.NewRetrieve().
				Where(gorp.MatchKeys[string, *refDevice](key)).
				Entry(&d).
				Exec(ctx, db)).To(Succeed())
			return d
		}
		createLabeled := func(ctx SpecContext, key string, held ...string) {
			GinkgoHelper()
			Expect(createDevice(ctx, &refDevice{Key: key, Rack: 1, Labels: held})).
				To(Succeed())
		}
		openBadges := func(
			ctx SpecContext,
			retarget func(context.Context, gorp.Tx, *refBadge, map[string]string) error,
		) *gorp.Table[string, *refBadge] {
			GinkgoHelper()
			return MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *refBadge]{
				DB:   db,
				Name: "badge",
				References: []gorp.Reference[string, *refBadge]{
					gorp.NewKeyReference(
						gorp.KeyReferenceConfig[string, *refBadge, string]{
							Name:     "front",
							Table:    "label",
							OnDelete: gorp.Restrict,
							Kind:     gorp.Use,
							Targets: func(b *refBadge) []string {
								return []string{b.Front}
							},
							Retarget: retarget,
						},
					),
				},
			}))
		}
		frontOf := func(
			ctx SpecContext,
			snap gorp.Snapshot,
			badges *gorp.Table[string, *refBadge],
			key string,
		) string {
			GinkgoHelper()
			var b *refBadge
			Expect(badges.NewRetrieve().
				Where(gorp.MatchKeys[string, *refBadge](key)).
				Entry(&b).
				Exec(ctx, snap)).To(Succeed())
			return b.Front
		}

		It(
			"Should move every holder from one target to another",
			func(ctx SpecContext) {
				createLabels(ctx, "l1", "l2", "l3")
				createLabeled(ctx, "a", "l1", "l3")
				createLabeled(ctx, "b", "l1")
				Expect(labels.Retarget(ctx, db, map[string]string{"l1": "l2"})).
					To(Succeed())
				Expect(retrieveDevice(ctx, "a").Labels).To(Equal([]string{"l2", "l3"}))
				Expect(retrieveDevice(ctx, "b").Labels).To(Equal([]string{"l2"}))
				Expect(deviceRef.labels.Get(ctx, nil, "l1")).To(BeEmpty())
				Expect(deviceRef.labels.Get(ctx, nil, "l2")).To(ConsistOf("a", "b"))
			},
		)

		It("Should swap the holders of two targets in one retarget", func(
			ctx SpecContext,
		) {
			createLabels(ctx, "l1", "l2")
			createLabeled(ctx, "a", "l1")
			createLabeled(ctx, "b", "l2")
			createLabeled(ctx, "c", "l1", "l2")
			Expect(labels.Retarget(ctx, db, map[string]string{"l1": "l2", "l2": "l1"})).
				To(Succeed())
			Expect(retrieveDevice(ctx, "a").Labels).To(Equal([]string{"l2"}))
			Expect(retrieveDevice(ctx, "b").Labels).To(Equal([]string{"l1"}))
			Expect(retrieveDevice(ctx, "c").Labels).To(Equal([]string{"l2", "l1"}))
			Expect(deviceRef.labels.Get(ctx, nil, "l1")).To(ConsistOf("b", "c"))
			Expect(deviceRef.labels.Get(ctx, nil, "l2")).To(ConsistOf("a", "c"))
		})

		It("Should swap the holders of two entries of a single target field", func(
			ctx SpecContext,
		) {
			Expect(createDevice(ctx, &refDevice{Key: "a", Rack: 1})).To(Succeed())
			Expect(createDevice(ctx, &refDevice{Key: "b", Rack: 1})).To(Succeed())
			Expect(createDevice(ctx, &refDevice{Key: "c", Rack: 1, Parent: "a"})).
				To(Succeed())
			Expect(createDevice(ctx, &refDevice{Key: "d", Rack: 1, Parent: "b"})).
				To(Succeed())
			Expect(devices.Retarget(ctx, db, map[string]string{"a": "b", "b": "a"})).
				To(Succeed())
			Expect(retrieveDevice(ctx, "c").Parent).To(Equal("b"))
			Expect(retrieveDevice(ctx, "d").Parent).To(Equal("a"))
		})

		It("Should succeed with no moves", func(ctx SpecContext) {
			Expect(labels.Retarget(ctx, db, nil)).To(Succeed())
		})

		It("Should leave the old target in place for the caller to delete", func(
			ctx SpecContext,
		) {
			createLabels(ctx, "l1", "l2")
			createLabeled(ctx, "a", "l1")
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				moves := map[string]string{"l1": "l2"}
				if err := labels.Retarget(ctx, tx, moves); err != nil {
					return err
				}
				return labels.NewDelete().
					Where(gorp.MatchKeys[string, *refLabel]("l1")).
					Exec(ctx, tx)
			})).To(Succeed())
			Expect(retrieveDevice(ctx, "a").Labels).To(Equal([]string{"l2"}))
		})

		It("Should move the holders of a reference to several tables", func(
			ctx SpecContext,
		) {
			Expect(createDevice(ctx, &refDevice{Key: "a", Rack: 1})).To(Succeed())
			Expect(createDevice(ctx, &refDevice{Key: "b", Rack: 1})).To(Succeed())
			owner := &refOwner{Table: "device", Key: "a"}
			Expect(statuses.NewCreate().
				Entry(&refStatus{Key: "s", Owner: owner}).
				Exec(ctx, db)).To(Succeed())
			Expect(devices.Retarget(ctx, db, map[string]string{"a": "b"})).To(Succeed())
			var s *refStatus
			Expect(statuses.NewRetrieve().
				Where(gorp.MatchKeys[string, *refStatus]("s")).
				Entry(&s).
				Exec(ctx, db)).To(Succeed())
			Expect(s.Owner).To(Equal(&refOwner{Table: "device", Key: "b"}))
			Expect(ownerRef.Get(ctx, nil, gorp.Target{Table: "device", Key: "a"})).
				To(BeEmpty())
		})

		It(
			"Should mark each rewrite as derived and run the hook in its transaction",
			func(ctx SpecContext) {
				createLabels(ctx, "l1", "l2")
				createLabeled(ctx, "a", "l1")
				var (
					commits   []gorp.Commit
					rewritten []*refDevice
				)
				DeferCleanup(
					db.Observe().OnChange(func(_ context.Context, c gorp.Commit) {
						commits = append(commits, c)
					}),
				)
				onRewrite = func(ctx context.Context, tx gorp.Tx, d *refDevice) error {
					rewritten = append(rewritten, d)
					return racks.NewCreate().Entry(&refRack{Key: 7}).Exec(ctx, tx)
				}
				tx := DeferClose(db.OpenTx())
				Expect(labels.Retarget(ctx, tx, map[string]string{"l1": "l2"})).
					To(Succeed())
				written := &refDevice{Key: "a", Rack: 1, Labels: []string{"l2"}}
				Expect(rewritten).To(Equal([]*refDevice{written}))
				Expect(rackExists(ctx, 7)).To(BeFalse())
				Expect(tx.Commit(ctx)).To(Succeed())
				Expect(rackExists(ctx, 7)).To(BeTrue())
				Expect(commits).To(HaveLen(1))
				Expect(slices.Collect(devices.Changes(commits[0]))).To(Equal(
					[]gorp.EntryChange[string, *refDevice]{{
						Key:     "a",
						Value:   written,
						Kind:    gorp.ChangeUpdate,
						Derived: true,
					}},
				))
			},
		)

		It("Should fail the retarget when the hook fails", func(ctx SpecContext) {
			createLabels(ctx, "l1", "l2")
			createLabeled(ctx, "a", "l1")
			hookErr := errors.New("hook failed")
			onRewrite = func(context.Context, gorp.Tx, *refDevice) error {
				return hookErr
			}
			Expect(
				labels.Retarget(ctx, db, map[string]string{"l1": "l2"}),
			).To(MatchError(hookErr))
			Expect(retrieveDevice(ctx, "a").Labels).To(Equal([]string{"l1"}))
		})

		It("Should run each Retarget in the transaction of the retarget", func(
			ctx SpecContext,
		) {
			createLabels(ctx, "l1")
			badges := openBadges(ctx, func(
				ctx context.Context,
				tx gorp.Tx,
				b *refBadge,
				to map[string]string,
			) error {
				t, ok := to[b.Front]
				if !ok {
					return nil
				}
				// Only the transaction of the retarget holds the target.
				var l *refLabel
				if err := labels.NewRetrieve().
					Where(gorp.MatchKeys[string, *refLabel](t)).
					Entry(&l).
					Exec(ctx, tx); err != nil {
					return err
				}
				b.Front = l.Key
				return nil
			})
			Expect(badges.NewCreate().
				Entry(&refBadge{Key: "a", Front: "l1"}).
				Exec(ctx, db)).To(Succeed())
			tx := db.OpenTx()
			Expect(labels.NewCreate().Entry(&refLabel{Key: "l2"}).Exec(ctx, tx)).
				To(Succeed())
			Expect(labels.Retarget(ctx, tx, map[string]string{"l1": "l2"})).
				To(Succeed())
			Expect(frontOf(ctx, tx, badges, "a")).To(Equal("l2"))
			Expect(tx.Close()).To(Succeed())
			Expect(frontOf(ctx, db, badges, "a")).To(Equal("l1"))
		})

		It("Should fail the retarget with the error of a Retarget", func(
			ctx SpecContext,
		) {
			createLabels(ctx, "l1", "l2")
			retargetErr := errors.New("retarget failed")
			badges := openBadges(ctx, func(
				context.Context,
				gorp.Tx,
				*refBadge,
				map[string]string,
			) error {
				return retargetErr
			})
			Expect(badges.NewCreate().
				Entry(&refBadge{Key: "a", Front: "l1"}).
				Exec(ctx, db)).To(Succeed())
			Expect(labels.Retarget(ctx, db, map[string]string{"l1": "l2"})).
				To(MatchError(retargetErr))
			Expect(frontOf(ctx, db, badges, "a")).To(Equal("l1"))
		})

		It("Should succeed when no entry holds the target", func(
			ctx SpecContext,
		) {
			createLabels(ctx, "l1", "l2")
			Expect(
				labels.Retarget(ctx, db, map[string]string{"l1": "l2"}),
			).To(Succeed())
		})

		It("Should refuse to retarget an entry to itself", func(ctx SpecContext) {
			createLabels(ctx, "l1")
			Expect(labels.Retarget(ctx, db, map[string]string{"l1": "l1"})).To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("cannot retarget label l1 to itself")),
			))
		})

		DescribeTable("Should fail when an entry does not exist",
			func(ctx SpecContext, from, to, missing string) {
				createLabels(ctx, "l1")
				Expect(labels.Retarget(ctx, db, map[string]string{from: to})).To(And(
					MatchError(query.ErrNotFound),
					MatchError(ContainSubstring("label "+missing+" does not exist")),
				))
			},
			Entry("from", "l9", "l1", "l9"),
			Entry("to", "l1", "l9", "l9"),
		)

		It(
			"Should refuse a holder whose reference has no Retarget and change nothing",
			func(ctx SpecContext) {
				createRack(ctx, 2)
				createLabels(ctx, "l1")
				owner := &refOwner{Table: "rack", Key: "1"}
				Expect(statuses.NewCreate().
					Entry(&refStatus{Key: "s", Owner: owner}).
					Exec(ctx, db)).To(Succeed())
				Expect(createDevice(ctx, &refDevice{Key: "a", Rack: 1})).To(Succeed())
				Expect(racks.Retarget(ctx, db, map[uint32]uint32{1: 2})).To(And(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						"cannot retarget rack 1 because device a references it "+
							"through rack, which cannot retarget",
					)),
				))
				Expect(ownerRef.Get(ctx, nil, gorp.Target{Table: "rack", Key: "1"})).
					To(Equal([]string{"s"}))
			},
		)

		It("Should move only the references that RetargetOnly accepts", func(
			ctx SpecContext,
		) {
			createRack(ctx, 2)
			owner := &refOwner{Table: "rack", Key: "1"}
			Expect(statuses.NewCreate().
				Entry(&refStatus{Key: "s", Owner: owner}).
				Exec(ctx, db)).To(Succeed())
			Expect(createDevice(ctx, &refDevice{Key: "a", Rack: 1})).To(Succeed())
			owners := gorp.ReferenceID{Table: "status", Name: "owner"}
			Expect(racks.Retarget(
				ctx,
				db,
				map[uint32]uint32{1: 2},
				gorp.RetargetOnly(
					func(id gorp.ReferenceID) bool { return id == owners },
				),
			)).To(Succeed())
			Expect(ownerRef.Get(ctx, nil, gorp.Target{Table: "rack", Key: "2"})).
				To(Equal([]string{"s"}))
			Expect(retrieveDevice(ctx, "a").Rack).To(BeEquivalentTo(1))
		})

		It("Should leave the holders that RetargetKeep accepts with no Retarget", func(
			ctx SpecContext,
		) {
			createRack(ctx, 2)
			owner := &refOwner{Table: "rack", Key: "1"}
			Expect(statuses.NewCreate().
				Entry(&refStatus{Key: "s", Owner: owner}).
				Exec(ctx, db)).To(Succeed())
			Expect(createDevice(ctx, &refDevice{Key: "a", Rack: 1})).To(Succeed())
			device := gorp.Target{Table: "device", Key: "a"}
			Expect(racks.Retarget(
				ctx,
				db,
				map[uint32]uint32{1: 2},
				gorp.RetargetKeep(func(h gorp.Target) bool { return h == device }),
			)).To(Succeed())
			Expect(ownerRef.Get(ctx, nil, gorp.Target{Table: "rack", Key: "2"})).
				To(Equal([]string{"s"}))
			Expect(retrieveDevice(ctx, "a").Rack).To(BeEquivalentTo(1))
		})

		It(
			"Should move a holder that RetargetOnly accepts and RetargetKeep does not",
			func(
				ctx SpecContext,
			) {
				for _, k := range []uint32{2, 3, 4} {
					createRack(ctx, k)
				}
				Expect(statuses.NewCreate().Entries(&[]*refStatus{
					{Key: "s1", Owner: &refOwner{Table: "rack", Key: "1"}},
					{Key: "s2", Owner: &refOwner{Table: "rack", Key: "3"}},
				}).Exec(ctx, db)).To(Succeed())
				Expect(createDevice(ctx, &refDevice{Key: "a", Rack: 1})).To(Succeed())
				owners := gorp.ReferenceID{Table: "status", Name: "owner"}
				kept := gorp.Target{Table: "status", Key: "s1"}
				Expect(racks.Retarget(
					ctx,
					db,
					map[uint32]uint32{1: 2, 3: 4},
					gorp.RetargetOnly(
						func(id gorp.ReferenceID) bool { return id == owners },
					),
					gorp.RetargetKeep(func(h gorp.Target) bool { return h == kept }),
				)).To(Succeed())
				Expect(ownerRef.Get(ctx, nil, gorp.Target{Table: "rack", Key: "1"})).
					To(Equal([]string{"s1"}))
				Expect(ownerRef.Get(ctx, nil, gorp.Target{Table: "rack", Key: "4"})).
					To(Equal([]string{"s2"}))
				Expect(retrieveDevice(ctx, "a").Rack).To(BeEquivalentTo(1))
			},
		)

		DescribeTable("Should move the holders of a unique reference in one retarget",
			func(ctx SpecContext, moves, owners map[string]string) {
				for _, k := range []string{"a", "b", "c"} {
					Expect(createDevice(ctx, &refDevice{Key: k, Rack: 1})).To(Succeed())
				}
				Expect(statuses.NewCreate().Entries(&[]*refStatus{
					{Key: "s1", Owner: &refOwner{Table: "device", Key: "a"}},
					{Key: "s2", Owner: &refOwner{Table: "device", Key: "b"}},
				}).Exec(ctx, db)).To(Succeed())
				Expect(devices.Retarget(ctx, db, moves)).To(Succeed())
				for key, owner := range owners {
					var s *refStatus
					Expect(statuses.NewRetrieve().
						Where(gorp.MatchKeys[string, *refStatus](key)).
						Entry(&s).
						Exec(ctx, db)).To(Succeed())
					Expect(s.Owner).To(Equal(&refOwner{Table: "device", Key: owner}))
				}
			},
			Entry(
				"a swap",
				map[string]string{"a": "b", "b": "a"},
				map[string]string{"s1": "b", "s2": "a"},
			),
			Entry(
				"a chain",
				map[string]string{"a": "b", "b": "c"},
				map[string]string{"s1": "b", "s2": "c"},
			),
		)

		It("Should refuse a rewrite that breaks a unique reference", func(
			ctx SpecContext,
		) {
			Expect(createDevice(ctx, &refDevice{Key: "a", Rack: 1})).To(Succeed())
			Expect(createDevice(ctx, &refDevice{Key: "b", Rack: 1})).To(Succeed())
			Expect(statuses.NewCreate().Entries(&[]*refStatus{
				{Key: "s1", Owner: &refOwner{Table: "device", Key: "a"}},
				{Key: "s2", Owner: &refOwner{Table: "device", Key: "b"}},
			}).Exec(ctx, db)).To(Succeed())
			Expect(devices.Retarget(ctx, db, map[string]string{"a": "b"})).To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"owner: status s2 already references device b",
				)),
			))
		})

		It("Should refuse a rewrite that changes the key of a holder", func(
			ctx SpecContext,
		) {
			createRack(ctx, 2)
			pairs := MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *refPair]{
				DB:   db,
				Name: "pair",
				References: []gorp.Reference[string, *refPair]{
					gorp.NewKeyReference(
						gorp.KeyReferenceConfig[string, *refPair, uint32]{
							Name:     "rack",
							Table:    "rack",
							OnDelete: gorp.Cascade,
							Kind:     gorp.Place,
							Targets: func(p *refPair) []uint32 {
								return []uint32{p.Rack}
							},
							Retarget: func(
								_ context.Context,
								_ gorp.Tx,
								p *refPair,
								to map[uint32]uint32,
							) error {
								if t, ok := to[p.Rack]; ok {
									p.Rack = t
								}
								return nil
							},
						},
					),
				},
			}))
			Expect(pairs.NewCreate().
				Entry(&refPair{Rack: 1, Name: "a"}).
				Exec(ctx, db)).To(Succeed())
			Expect(racks.Retarget(ctx, db, map[uint32]uint32{1: 2})).To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"cannot retarget rack 1 because the key of pair 1/a holds it",
				)),
			))
		})

		It("Should rewrite a holder once when two references hold the target", func(
			ctx SpecContext,
		) {
			open(ctx, gorp.WithMaxDeleteSize(1))
			var rewritten []*refBadge
			badges := MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *refBadge]{
				DB:   db,
				Name: "badge",
				References: []gorp.Reference[string, *refBadge]{
					gorp.NewKeyReference(
						gorp.KeyReferenceConfig[string, *refBadge, string]{
							Name:     "front",
							Table:    "label",
							OnDelete: gorp.Restrict,
							Kind:     gorp.Use,
							Targets: func(b *refBadge) []string {
								return []string{b.Front}
							},
							Retarget: func(
								_ context.Context,
								_ gorp.Tx,
								b *refBadge,
								to map[string]string,
							) error {
								if t, ok := to[b.Front]; ok {
									b.Front = t
								}
								return nil
							},
						},
					),
					gorp.NewKeyReference(
						gorp.KeyReferenceConfig[string, *refBadge, string]{
							Name:     "back",
							Table:    "label",
							OnDelete: gorp.Restrict,
							Kind:     gorp.Use,
							Targets: func(b *refBadge) []string {
								return []string{b.Back}
							},
							Retarget: func(
								_ context.Context,
								_ gorp.Tx,
								b *refBadge,
								to map[string]string,
							) error {
								if t, ok := to[b.Back]; ok {
									b.Back = t
								}
								return nil
							},
						},
					),
				},
				OnRewrite: func(_ context.Context, _ gorp.Tx, b *refBadge) error {
					rewritten = append(rewritten, b)
					return nil
				},
			}))
			createLabels(ctx, "l1", "l2")
			Expect(badges.NewCreate().
				Entry(&refBadge{Key: "a", Front: "l1", Back: "l1"}).
				Exec(ctx, db)).To(Succeed())
			Expect(
				labels.Retarget(ctx, db, map[string]string{"l1": "l2"}),
			).To(Succeed())
			moved := &refBadge{Key: "a", Front: "l2", Back: "l2"}
			Expect(rewritten).To(Equal([]*refBadge{moved}))
			var b *refBadge
			Expect(badges.NewRetrieve().
				Where(gorp.MatchKeys[string, *refBadge]("a")).
				Entry(&b).
				Exec(ctx, db)).To(Succeed())
			Expect(b).To(Equal(moved))
		})

		It("Should refuse a rewrite that forms a cycle", func(ctx SpecContext) {
			Expect(createDevice(ctx, &refDevice{Key: "a", Rack: 1})).To(Succeed())
			Expect(createDevice(ctx, &refDevice{Key: "b", Rack: 1, Parent: "a"})).
				To(Succeed())
			Expect(devices.Retarget(ctx, db, map[string]string{"a": "b"})).To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("parent: device b would form a cycle")),
			))
			Expect(retrieveDevice(ctx, "b").Parent).To(Equal("a"))
		})

		It("Should refuse a retarget that rewrites more than the limit", func(
			ctx SpecContext,
		) {
			open(ctx, gorp.WithMaxDeleteSize(1))
			createRack(ctx, 1)
			createLabels(ctx, "l1", "l2")
			createLabeled(ctx, "a", "l1")
			createLabeled(ctx, "b", "l1")
			Expect(labels.Retarget(ctx, db, map[string]string{"l1": "l2"})).To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"retargeting label l1 would change more than 1 entries",
				)),
			))
		})
	})

	Describe("Populate", func() {
		It(
			"Should index entries written before the table opened",
			func(ctx SpecContext) {
				kvs := memkv.New()
				pre := gorp.Wrap(kvs, gorp.WithCodec(msgpack.Codec))
				Expect(gorp.NewCreate[uint32, *refRack]().
					Entry(&refRack{Key: 1}).
					Exec(ctx, pre)).To(Succeed())
				Expect(gorp.NewCreate[string, *refDevice]().
					Entry(&refDevice{Key: "d1", Rack: 1}).
					Exec(ctx, pre)).To(Succeed())
				db = DeferClose(gorp.Wrap(kvs, gorp.WithCodec(msgpack.Codec)))
				StartRun(db.Run)
				racks = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[uint32, *refRack]{
					DB:   db,
					Name: "rack",
				}))
				MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *refDevice]{
					DB:         db,
					Name:       "device",
					References: newDeviceRefs().all(),
				}))
				Expect(racks.NewDelete().
					Where(gorp.MatchKeys[uint32, *refRack](1)).
					Exec(ctx, db)).To(MatchError(ContainSubstring("through rack")))
			},
		)

		It(
			"Should end a probe that waits for the index when its context ends",
			func(ctx SpecContext) {
				kvs := newBlockingDB()
				db = DeferClose(gorp.Wrap(kvs, gorp.WithCodec(msgpack.Codec)))
				StartRun(db.Run)
				racks = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[uint32, *refRack]{
					DB:   db,
					Name: "rack",
				}))
				deviceRef = newDeviceRefs()
				MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *refDevice]{
					DB:         db,
					Name:       "device",
					References: deviceRef.all(),
				}))
				DeferCleanup(kvs.unblock)
				canceled, cancel := context.WithCancel(ctx)
				cancel()
				Expect(deviceRef.rack.Get(canceled, nil, 1)).Error().
					To(MatchError(context.Canceled))
				Expect(racks.Dependents(canceled, db, 1)).Error().
					To(MatchError(context.Canceled))
			},
		)

		Describe("Failure", func() {
			BeforeEach(func(ctx SpecContext) {
				kvs := DeferClose(memkv.New())
				pre := gorp.Wrap(kvs, gorp.WithCodec(msgpack.Codec))
				Expect(gorp.NewCreate[uint32, *refRack]().
					Entries(&[]*refRack{{Key: 1}, {Key: 2}}).
					Exec(ctx, pre)).To(Succeed())
				Expect(gorp.NewCreate[string, *refDevice]().
					Entry(&refDevice{Key: "d1", Rack: 1}).
					Exec(ctx, pre)).To(Succeed())
				db = gorp.Wrap(
					&failOnceDB{DB: kvs, err: errors.New("populate boom")},
					gorp.WithCodec(msgpack.Codec),
				)
				StartRun(db.Run)
				deviceRef = newDeviceRefs()
				devices = MustOpen(
					gorp.OpenTable(ctx, gorp.TableConfig[string, *refDevice]{
						DB:         db,
						Name:       "device",
						References: deviceRef.all(),
					}),
				)
				racks = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[uint32, *refRack]{
					DB:   db,
					Name: "rack",
				}))
			})

			It("Should fail a probe of the reference", func(ctx SpecContext) {
				Expect(deviceRef.rack.Get(ctx, nil, 1)).Error().
					To(matchIndexInvalid())
				Expect(racks.Dependents(ctx, db, 1)).Error().
					To(matchIndexInvalid())
			})

			It("Should fail a delete of a target", func(ctx SpecContext) {
				Expect(racks.NewDelete().
					Where(gorp.MatchKeys[uint32, *refRack](1)).
					Exec(ctx, db)).To(matchIndexInvalid())
				Expect(rackExists(ctx, 1)).To(BeTrue())
			})

			It("Should fail a retarget of a target", func(ctx SpecContext) {
				Expect(racks.Retarget(ctx, db, map[uint32]uint32{1: 2})).
					To(matchIndexInvalid())
			})

			DescribeTable(
				"Should fail a filter on the reference",
				func(ctx SpecContext, filter func() gorp.Filter[string, *refDevice]) {
					var res []*refDevice
					Expect(devices.NewRetrieve().
						Where(filter()).
						Entries(&res).
						Exec(ctx, db)).To(matchIndexInvalid())
				},
				Entry("by target", func() gorp.Filter[string, *refDevice] {
					return deviceRef.rack.Filter(1)
				}),
				Entry("by holding", func() gorp.Filter[string, *refDevice] {
					return deviceRef.labels.FilterHolding(false)
				}),
			)

			It("Should fail AllReferenced", func(ctx SpecContext) {
				Expect(deviceRef.rack.AllReferenced(ctx, db)).Error().
					To(matchIndexInvalid())
			})

			It("Should fail Referenced", func(ctx SpecContext) {
				all := func(string) bool { return true }
				Expect(deviceRef.rack.Referenced(ctx, db, all, 1)).Error().
					To(matchIndexInvalid())
			})

			It("Should fail a filter on another entry type", func(ctx SpecContext) {
				var res []*refDeviceName
				Expect(gorp.NewRetrieve[string, *refDeviceName]().
					Where(deviceRef.rack.FilterAs[*refDeviceName](1)).
					Entries(&res).
					Exec(ctx, db)).To(matchIndexInvalid())
			})
		})
	})

	Describe("Registry", func() {
		BeforeEach(func(ctx SpecContext) { open(ctx) })

		It(
			"Should refuse a second open table with the same name",
			func(ctx SpecContext) {
				Expect(gorp.OpenTable(ctx, gorp.TableConfig[uint32, *refRack]{
					DB:   db,
					Name: "rack",
				})).Error().To(MatchError(ContainSubstring(`table "rack" is already open`)))
			},
		)

		It(
			"Should refuse a second open table that stores under the same key prefix",
			func(ctx SpecContext) {
				Expect(gorp.OpenTable(ctx, gorp.TableConfig[uint32, *refRack]{
					DB:   db,
					Name: "other_rack",
				})).Error().To(MatchError(
					`[gorp] - table "other_rack" stores under the key prefix of open ` +
						`table "rack"`,
				))
			},
		)

		It("Should free the key prefix of a closed table", func(ctx SpecContext) {
			Expect(racks.Close()).To(Succeed())
			MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[uint32, *refRack]{
				DB:   db,
				Name: "other_rack",
			}))
		})

		DescribeTable(
			"Should reject an invalid reference",
			func(
				ctx SpecContext,
				cfg gorp.KeyReferenceConfig[string, *refProject, string],
				msg string,
			) {
				Expect(gorp.OpenTable(ctx, gorp.TableConfig[string, *refProject]{
					DB:   db,
					Name: "project",
					References: []gorp.Reference[string, *refProject]{
						gorp.NewKeyReference(
							gorp.KeyReferenceConfig[string, *refProject, string]{
								Name:     "parent",
								Table:    "project",
								OnDelete: gorp.Cascade,
								Kind:     gorp.Place,
								Targets:  func(*refProject) []string { return nil },
							},
						),
						gorp.NewKeyReference(cfg),
					},
				})).Error().To(MatchError(ContainSubstring(msg)))
			},
			Entry("with no name", gorp.KeyReferenceConfig[string, *refProject, string]{
				Table:    "label",
				OnDelete: gorp.Restrict,
				Kind:     gorp.Use,
				Targets:  func(*refProject) []string { return nil },
			}, "project.references.1.name: required"),
			Entry("with no table", gorp.KeyReferenceConfig[string, *refProject, string]{
				Name:     "label",
				OnDelete: gorp.Restrict,
				Kind:     gorp.Use,
				Targets:  func(*refProject) []string { return nil },
			}, "project.references.1.table: must name at least one table"),
			Entry(
				"with no targets",
				gorp.KeyReferenceConfig[string, *refProject, string]{
					Name:     "label",
					Table:    "label",
					OnDelete: gorp.Restrict,
					Kind:     gorp.Use,
				},
				"project.references.1.targets: must be non-nil",
			),
			Entry(
				"with no policy",
				gorp.KeyReferenceConfig[string, *refProject, string]{
					Name:    "label",
					Table:   "label",
					Kind:    gorp.Use,
					Targets: func(*refProject) []string { return nil },
				},
				"project.references.1.on_delete: "+
					"must be Restrict, Cascade, Detach, Inline, or Weak",
			),
			Entry("with no kind", gorp.KeyReferenceConfig[string, *refProject, string]{
				Name:     "label",
				Table:    "label",
				OnDelete: gorp.Restrict,
				Targets:  func(*refProject) []string { return nil },
			}, "project.references.1.kind: must be Place or Use"),
			Entry(
				"detaching with no Detach",
				gorp.KeyReferenceConfig[string, *refProject, string]{
					Name:     "label",
					Table:    "label",
					OnDelete: gorp.Detach,
					Kind:     gorp.Use,
					Targets:  func(*refProject) []string { return nil },
				},
				"project.references.1.detach: must be set when on_delete is Detach",
			),
			Entry(
				"inlining with no Inline",
				gorp.KeyReferenceConfig[string, *refProject, string]{
					Name:     "label",
					Table:    "label",
					OnDelete: gorp.Inline,
					Kind:     gorp.Use,
					Targets:  func(*refProject) []string { return nil },
				},
				"project.references.1.inline: must be set when on_delete is Inline",
			),
			Entry(
				"acyclic across tables",
				gorp.KeyReferenceConfig[string, *refProject, string]{
					Name:     "label",
					Table:    "label",
					OnDelete: gorp.Cascade,
					Kind:     gorp.Use,
					Acyclic:  true,
					Targets:  func(*refProject) []string { return nil },
				},
				"project.references.1.acyclic: requires the reference to point at its own table",
			),
		)
	})
})

var _ = Describe("Reference closure", func() {
	var (
		db         *gorp.DB
		projects   *gorp.Table[string, *refProject]
		groups     *gorp.Table[string, *refGroup]
		schematics *gorp.Table[string, *refSchematic]
	)
	// open opens a project that groups and schematics cascade from, and schematics
	// that reference their group with policy.
	open := func(ctx SpecContext, policy gorp.OnDelete, opts ...gorp.Option) {
		GinkgoHelper()
		db = DeferClose(
			gorp.Wrap(memkv.New(), append(opts, gorp.WithCodec(msgpack.Codec))...),
		)
		StartRun(db.Run)
		projects = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *refProject]{
			DB:   db,
			Name: "project",
		}))
		groups = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *refGroup]{
			DB:   db,
			Name: "group",
			References: []gorp.Reference[string, *refGroup]{
				gorp.NewKeyReference(gorp.KeyReferenceConfig[string, *refGroup, string]{
					Name:     "project",
					Table:    "project",
					OnDelete: gorp.Cascade,
					Kind:     gorp.Place,
					Targets:  func(g *refGroup) []string { return []string{g.Project} },
				}),
			},
		}))
		group := gorp.KeyReferenceConfig[string, *refSchematic, string]{
			Name:     "group",
			Table:    "group",
			OnDelete: policy,
			Kind:     gorp.Place,
			Targets: func(s *refSchematic) []string {
				if s.Group == "" {
					return nil
				}
				return []string{s.Group}
			},
		}
		if policy == gorp.Detach {
			group.Detach = func(s *refSchematic, _ string) { s.Group = "" }
		}
		schematics = MustOpen(gorp.OpenTable(
			ctx,
			gorp.TableConfig[string, *refSchematic]{
				DB:   db,
				Name: "schematic",
				References: []gorp.Reference[string, *refSchematic]{
					gorp.NewKeyReference(
						gorp.KeyReferenceConfig[string, *refSchematic, string]{
							Name:     "project",
							Table:    "project",
							OnDelete: gorp.Cascade,
							Kind:     gorp.Place,
							Targets: func(s *refSchematic) []string {
								return []string{s.Project}
							},
						},
					),
					gorp.NewKeyReference(group),
				},
			},
		))
		Expect(projects.NewCreate().Entry(&refProject{Key: "p"}).Exec(ctx, db)).
			To(Succeed())
		Expect(groups.NewCreate().
			Entry(&refGroup{Key: "g", Project: "p"}).
			Exec(ctx, db)).To(Succeed())
		Expect(schematics.NewCreate().
			Entry(&refSchematic{Key: "s", Project: "p", Group: "g"}).
			Exec(ctx, db)).To(Succeed())
	}
	deleteProject := func(ctx SpecContext) error {
		return projects.NewDelete().
			Where(gorp.MatchKeys[string, *refProject]("p")).
			Exec(ctx, db)
	}
	schematicExists := func(ctx SpecContext) bool {
		GinkgoHelper()
		return MustSucceed(schematics.NewRetrieve().
			Where(gorp.MatchKeys[string, *refSchematic]("s")).
			Exists(ctx, db))
	}

	It(
		"Should not restrict a delete on a dependent the delete removes",
		func(ctx SpecContext) {
			open(ctx, gorp.Restrict)
			Expect(groups.NewDelete().
				Where(gorp.MatchKeys[string, *refGroup]("g")).
				Exec(ctx, db)).To(MatchError(ContainSubstring("through group")))
			Expect(deleteProject(ctx)).To(Succeed())
			Expect(schematicExists(ctx)).To(BeFalse())
		},
	)

	It(
		"Should not detach a target from an entry the delete removes",
		func(ctx SpecContext) {
			open(ctx, gorp.Detach, gorp.WithMaxDeleteSize(3))
			Expect(deleteProject(ctx)).To(Succeed())
			Expect(schematicExists(ctx)).To(BeFalse())
		},
	)
})

var _ = Describe("Reference migrations", func() {
	var db *gorp.DB
	BeforeEach(func() {
		db = DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))
		StartRun(db.Run)
	})

	It(
		"Should let a migration write a reference to the table it migrates",
		func(ctx SpecContext) {
			devices := MustOpen(gorp.OpenTable(
				ctx,
				gorp.TableConfig[string, *refDevice]{
					DB:         db,
					Name:       "device",
					References: newDeviceRefs().all(),
				},
			))
			MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[uint32, *refRack]{
				DB:   db,
				Name: "rack",
				Migrations: []gorp.Migration{
					migrate.New(
						"create_device",
						func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
							if err := gorp.WrapWriter[uint32, *refRack](tx).
								Set(ctx, &refRack{Key: 1}); err != nil {
								return err
							}
							return devices.NewCreate().
								Entry(&refDevice{Key: "a", Rack: 1}).
								Exec(ctx, tx)
						},
					),
				},
			}))
			Expect(devices.NewRetrieve().
				Where(gorp.MatchKeys[string, *refDevice]("a")).
				Exists(ctx, db)).To(BeTrue())
		},
	)

	It(
		"Should not follow the references of a table while it migrates",
		func(ctx SpecContext) {
			racks := MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[uint32, *refRack]{
				DB:   db,
				Name: "rack",
			}))
			Expect(racks.NewCreate().Entry(&refRack{Key: 1}).Exec(ctx, db)).
				To(Succeed())
			MustOpen(gorp.OpenTable(
				ctx,
				gorp.TableConfig[string, *refDevice]{
					DB:         db,
					Name:       "device",
					References: newDeviceRefs().all(),
					Migrations: []gorp.Migration{
						migrate.New(
							"delete_rack",
							func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
								return racks.NewDelete().
									Where(gorp.MatchKeys[uint32, *refRack](1)).
									Exec(ctx, tx)
							},
						),
					},
				},
			))
			Expect(racks.NewRetrieve().
				Where(gorp.MatchKeys[uint32, *refRack](1)).
				Exists(ctx, db)).To(BeFalse())
		},
		SpecTimeout(5*time.Second),
	)

	It("Should free the name of a table whose migrations fail", func(ctx SpecContext) {
		Expect(gorp.OpenTable(ctx, gorp.TableConfig[uint32, *refRack]{
			DB:   db,
			Name: "rack",
			Migrations: []gorp.Migration{migrate.New(
				"fail",
				func(context.Context, gorp.Tx, alamos.Instrumentation) error {
					return errors.New("migration failed")
				},
			)},
		})).Error().To(MatchError(ContainSubstring("migration failed")))
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[uint32, *refRack]{
			DB:   db,
			Name: "rack",
		}))
	})
})

var _ = Describe("DropDangling", func() {
	var (
		db   *gorp.DB
		gets int
		refs = func(
			rack func(d *refDevice) []gorp.Target,
			rackDetach func(d *refDevice, t gorp.Target),
		) []gorp.Reference[string, *refDevice] {
			return []gorp.Reference[string, *refDevice]{
				gorp.NewTargetReference(gorp.TargetReferenceConfig[string, *refDevice]{
					Name:     "rack",
					Tables:   []string{"rack"},
					OnDelete: gorp.Restrict,
					Kind:     gorp.Place,
					Targets:  rack,
					Detach:   rackDetach,
				}),
				gorp.NewKeyReference(
					gorp.KeyReferenceConfig[string, *refDevice, string]{
						Name:     "labels",
						Table:    "label",
						OnDelete: gorp.Detach,
						Kind:     gorp.Use,
						Targets:  func(d *refDevice) []string { return d.Labels },
						Detach: func(d *refDevice, t string) {
							d.Labels = slices.DeleteFunc(
								d.Labels,
								func(l string) bool {
									return l == t
								},
							)
						},
					},
				),
			}
		}
		rackTarget = func(d *refDevice) []gorp.Target {
			if d.Rack == 0 {
				return nil
			}
			return []gorp.Target{gorp.NewTarget("rack", d.Rack)}
		}
		clearRack = func(d *refDevice, _ gorp.Target) { d.Rack = 0 }
		open      = func(
			ctx SpecContext,
			refs []gorp.Reference[string, *refDevice],
			migrations ...gorp.Migration,
		) *gorp.Table[string, *refDevice] {
			GinkgoHelper()
			return MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *refDevice]{
				DB:         db,
				Name:       "device",
				References: refs,
				Migrations: migrations,
			}))
		}
	)
	BeforeEach(func(ctx SpecContext) {
		store := memkv.NewHooked(pebblekv.Config{OnGet: func([]byte) error {
			gets++
			return nil
		}})
		db = DeferClose(gorp.Wrap(store, gorp.WithCodec(msgpack.Codec)))
		StartRun(db.Run)
		racks := MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[uint32, *refRack]{
			DB:   db,
			Name: "rack",
		}))
		labels := MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *refLabel]{
			DB:   db,
			Name: "label",
		}))
		Expect(
			racks.NewCreate().Entry(&refRack{Key: 1}).Exec(ctx, db),
		).To(Succeed())
		Expect(labels.NewCreate().Entry(&refLabel{Key: "a"}).Exec(ctx, db)).
			To(Succeed())
	})

	Describe("Table", func() {
		It(
			"Should drop each missing target and keep the others",
			func(ctx SpecContext) {
				devices := open(ctx, refs(rackTarget, clearRack))
				d := &refDevice{Key: "d", Rack: 2, Labels: []string{"a", "b"}}
				Expect(devices.DropDangling(ctx, db, d)).To(BeTrue())
				Expect(d).To(Equal(&refDevice{Key: "d", Labels: []string{"a"}}))
			},
		)

		It("Should report false when every target exists", func(ctx SpecContext) {
			devices := open(ctx, refs(rackTarget, clearRack))
			d := &refDevice{Key: "d", Rack: 1, Labels: []string{"a"}}
			Expect(devices.DropDangling(ctx, db, d)).To(BeFalse())
			Expect(d).To(Equal(&refDevice{Key: "d", Rack: 1, Labels: []string{"a"}}))
		})

		DescribeTable(
			"Should look up each different target once",
			func(ctx SpecContext, d, expected *refDevice, dropped bool, lookups int) {
				devices := open(ctx, refs(rackTarget, clearRack))
				tx := DeferClose(db.OpenTx())
				gets = 0
				Expect(devices.DropDangling(ctx, tx, d)).To(Equal(dropped))
				Expect(gets).To(Equal(lookups))
				Expect(d).To(Equal(expected))
			},
			Entry("held many times",
				&refDevice{Key: "d", Labels: slices.Repeat([]string{"a"}, 50)},
				&refDevice{Key: "d", Labels: slices.Repeat([]string{"a"}, 50)},
				false, 1,
			),
			Entry("missing and held many times",
				&refDevice{Key: "d", Labels: slices.Repeat([]string{"b", "a"}, 50)},
				&refDevice{Key: "d", Labels: slices.Repeat([]string{"a"}, 50)},
				true, 2,
			),
			Entry("with the key of a target in another table",
				&refDevice{Key: "d", Rack: 1, Labels: []string{"1", "1"}},
				&refDevice{Key: "d", Rack: 1, Labels: []string{}},
				true, 2,
			),
			Entry("with no target",
				&refDevice{Key: "d", Labels: []string{}},
				&refDevice{Key: "d", Labels: []string{}},
				false, 0,
			),
		)

		It(
			"Should keep a deleted target of a weak reference and drop it from another",
			func(ctx SpecContext) {
				MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[uint32, *refIssuer]{
					DB:     db,
					Name:   "issuer",
					Issued: func(k uint32) bool { return k == 1 },
				}))
				issuer := func(*refDevice) []gorp.Target {
					return []gorp.Target{gorp.NewTarget("issuer", uint32(1))}
				}
				devices := open(ctx, []gorp.Reference[string, *refDevice]{
					gorp.NewTargetReference(
						gorp.TargetReferenceConfig[string, *refDevice]{
							Name:     "rack",
							Tables:   []string{"issuer"},
							OnDelete: gorp.Weak,
							Kind:     gorp.Use,
							Targets:  issuer,
							Detach:   clearRack,
						},
					),
					gorp.NewTargetReference(
						gorp.TargetReferenceConfig[string, *refDevice]{
							Name:     "parent",
							Tables:   []string{"issuer"},
							OnDelete: gorp.Detach,
							Kind:     gorp.Use,
							Targets:  issuer,
							Detach:   func(d *refDevice, _ gorp.Target) { d.Parent = "" },
						},
					),
				})
				d := &refDevice{Key: "d", Rack: 1, Parent: "1"}
				Expect(devices.DropDangling(ctx, db, d)).To(BeTrue())
				Expect(d).To(Equal(&refDevice{Key: "d", Rack: 1}))
			},
		)

		It("Should drop a target whose key is not in text form", func(ctx SpecContext) {
			nonCanonical := func(*refDevice) []gorp.Target {
				return []gorp.Target{{Table: "rack", Key: "01"}}
			}
			devices := open(ctx, refs(nonCanonical, clearRack))
			d := &refDevice{Key: "d", Rack: 1}
			Expect(devices.DropDangling(ctx, db, d)).To(BeTrue())
			Expect(d.Rack).To(BeZero())
		})

		It(
			"Should keep a missing target whose reference cannot drop it",
			func(ctx SpecContext) {
				devices := open(ctx, refs(rackTarget, nil))
				d := &refDevice{Key: "d", Rack: 2, Labels: []string{"b"}}
				Expect(devices.DropDangling(ctx, db, d)).To(BeTrue())
				Expect(d).To(Equal(&refDevice{Key: "d", Rack: 2, Labels: []string{}}))
			},
		)

		It(
			"Should skip a reference with no Detach when its table is not open",
			func(ctx SpecContext) {
				missingTable := func(*refDevice) []gorp.Target {
					return []gorp.Target{gorp.NewTarget("channel", uint32(1))}
				}
				devices := open(ctx, refs(missingTable, nil))
				d := &refDevice{Key: "d"}
				Expect(devices.DropDangling(ctx, db, d)).To(BeFalse())
			},
		)

		It("Should fail when a target's table is not open", func(ctx SpecContext) {
			missingTable := func(*refDevice) []gorp.Target {
				return []gorp.Target{gorp.NewTarget("channel", uint32(1))}
			}
			devices := open(ctx, refs(missingTable, clearRack))
			d := &refDevice{Key: "d"}
			Expect(devices.DropDangling(ctx, db, d)).
				Error().To(MatchError(`[gorp] - no open table is named "channel"`))
		})
	})

	Describe("MoveTargets", func() {
		// moving returns a reference with tag 3 to the rack of a device, which moves
		// it when retarget is true, and drops it when detach is true.
		moving := func(retarget, detach bool) []gorp.Reference[string, *refDevice] {
			cfg := gorp.TargetReferenceConfig[string, *refDevice]{
				Name:     "rack",
				Tables:   []string{"rack"},
				OnDelete: gorp.Restrict,
				Kind:     gorp.Place,
				Tag:      3,
				Targets:  rackTarget,
			}
			if detach {
				cfg.Detach = clearRack
			}
			if retarget {
				cfg.Retarget = func(
					_ context.Context,
					_ gorp.Tx,
					d *refDevice,
					to map[gorp.Target]gorp.Target,
				) error {
					key, err := strconv.ParseUint(
						to[gorp.NewTarget("rack", d.Rack)].Key, 10, 32,
					)
					d.Rack = uint32(key)
					return err
				}
			}
			return []gorp.Reference[string, *refDevice]{
				gorp.NewTargetReference(cfg),
			}
		}
		to := func(targets map[gorp.Target]gorp.Target) gorp.MoveFunc {
			return func(
				context.Context, gorp.Tx, uint8, []gorp.Target,
			) (map[gorp.Target]gorp.Target, error) {
				return targets, nil
			}
		}
		rack := func(key uint32) gorp.Target { return gorp.NewTarget("rack", key) }

		It("Should give the tag and the targets of a reference, and move them", func(
			ctx SpecContext,
		) {
			devices := open(ctx, moving(true, true))
			d := &refDevice{Key: "d", Rack: 2}
			Expect(devices.MoveTargets(ctx, db, d, func(
				_ context.Context, _ gorp.Tx, tag uint8, held []gorp.Target,
			) (map[gorp.Target]gorp.Target, error) {
				Expect(tag).To(Equal(uint8(3)))
				Expect(held).To(Equal([]gorp.Target{rack(2)}))
				return map[gorp.Target]gorp.Target{rack(2): rack(1)}, nil
			})).To(Succeed())
			Expect(d.Rack).To(Equal(uint32(1)))
		})

		DescribeTable(
			"Should leave the entry with",
			func(ctx SpecContext, move gorp.MoveFunc, retarget, detach bool, want uint32) {
				devices := open(ctx, moving(retarget, detach))
				d := &refDevice{Key: "d", Rack: 2}
				Expect(devices.MoveTargets(ctx, db, d, move)).To(Succeed())
				Expect(d.Rack).To(Equal(want))
			},
			Entry("no target that maps to the zero Target",
				to(map[gorp.Target]gorp.Target{rack(2): {}}), true, true, uint32(0)),
			Entry("a target that the map does not hold",
				to(nil), true, true, uint32(2)),
			Entry("its target when move is nil", nil, true, true, uint32(2)),
			Entry(
				"its target when the reference has no Retarget",
				to(
					map[gorp.Target]gorp.Target{rack(2): rack(1)},
				),
				false,
				true,
				uint32(2),
			),
			Entry(
				"the new target of a reference with no Detach",
				to(
					map[gorp.Target]gorp.Target{rack(2): rack(1)},
				),
				true,
				false,
				uint32(1),
			),
		)

		It("Should fail when a target must leave a reference with no Detach", func(
			ctx SpecContext,
		) {
			devices := open(ctx, moving(true, false))
			d := &refDevice{Key: "d", Rack: 2}
			Expect(devices.MoveTargets(
				ctx, db, d, to(map[gorp.Target]gorp.Target{rack(2): {}}),
			)).To(MatchError(ContainSubstring("it has no Detach")))
			Expect(d.Rack).To(Equal(uint32(2)))
		})

		It("Should fail with the error of move", func(ctx SpecContext) {
			devices := open(ctx, moving(true, true))
			failed := errors.New("no channel")
			d := &refDevice{Key: "d", Rack: 2}
			Expect(devices.MoveTargets(ctx, db, d, func(
				context.Context, gorp.Tx, uint8, []gorp.Target,
			) (map[gorp.Target]gorp.Target, error) {
				return nil, failed
			})).To(MatchError(failed))
			Expect(d.Rack).To(Equal(uint32(2)))
		})
	})

	Describe("Migration", func() {
		It(
			"Should drop the missing targets of every entry when the table opens",
			func(ctx SpecContext) {
				w := gorp.WrapWriter[string, *refDevice](db)
				d1 := &refDevice{Key: "d1", Rack: 2, Labels: []string{"a"}}
				d2 := &refDevice{Key: "d2", Rack: 1, Labels: []string{"b"}}
				Expect(w.Set(ctx, d1)).To(Succeed())
				Expect(w.Set(ctx, d2)).To(Succeed())
				devices := open(
					ctx,
					refs(rackTarget, clearRack),
					gorp.DanglingMigration("drop_dangling"),
				)
				var entries []*refDevice
				Expect(devices.NewRetrieve().Entries(&entries).Exec(ctx, db)).
					To(Succeed())
				Expect(entries).To(ConsistOf(
					&refDevice{Key: "d1", Labels: []string{"a"}},
					&refDevice{Key: "d2", Rack: 1, Labels: []string{}},
				))
			},
		)

		It("Should run on an open table", func(ctx SpecContext) {
			devices := open(ctx, refs(rackTarget, clearRack))
			Expect(gorp.WrapWriter[string, *refDevice](db).
				Set(ctx, &refDevice{Key: "d", Rack: 2})).To(Succeed())
			Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
				DB:         db,
				Namespace:  "dangling",
				Migrations: []gorp.Migration{devices.DanglingMigration("drop")},
			})).To(Succeed())
			var d *refDevice
			Expect(devices.NewRetrieve().
				Where(gorp.MatchKeys[string, *refDevice]("d")).
				Entry(&d).
				Exec(ctx, db)).To(Succeed())
			Expect(d).To(Equal(&refDevice{Key: "d"}))
		})

		It(
			"Should ask an issued function in place of a weak target's table",
			func(ctx SpecContext) {
				// The table's own answer is the opposite of issued's, so the result
				// shows which one the migration asked.
				MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[uint32, *refIssuer]{
					DB:     db,
					Name:   "issuer",
					Issued: func(k uint32) bool { return k == 1 },
				}))
				target := func(d *refDevice) []gorp.Target {
					return []gorp.Target{gorp.NewTarget("issuer", d.Rack)}
				}
				weak := []gorp.Reference[string, *refDevice]{
					gorp.NewTargetReference(
						gorp.TargetReferenceConfig[string, *refDevice]{
							Name:     "rack",
							Tables:   []string{"issuer"},
							OnDelete: gorp.Weak,
							Kind:     gorp.Use,
							Targets:  target,
							Detach:   clearRack,
						},
					),
				}
				devices := open(ctx, weak)
				w := gorp.WrapWriter[string, *refDevice](db)
				Expect(w.Set(ctx, &refDevice{Key: "kept", Rack: 7})).To(Succeed())
				Expect(w.Set(ctx, &refDevice{Key: "cleared", Rack: 1})).To(Succeed())
				var asked []gorp.Target
				issued := func(t gorp.Target) (bool, error) {
					asked = append(asked, t)
					return t == gorp.NewTarget("issuer", uint32(7)), nil
				}
				Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
					DB:        db,
					Namespace: "dangling",
					Migrations: []gorp.Migration{
						devices.IssuedDanglingMigration("drop", issued),
					},
				})).To(Succeed())
				var entries []*refDevice
				Expect(devices.NewRetrieve().Entries(&entries).Exec(ctx, db)).
					To(Succeed())
				Expect(entries).To(ConsistOf(
					&refDevice{Key: "kept", Rack: 7},
					&refDevice{Key: "cleared"},
				))
				Expect(asked).To(ConsistOf(
					gorp.NewTarget("issuer", uint32(7)),
					gorp.NewTarget("issuer", uint32(1)),
				))
			},
		)

		It("Should fail outside the config of its table", func(ctx SpecContext) {
			Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
				DB:         db,
				Namespace:  "dangling",
				Migrations: []gorp.Migration{gorp.DanglingMigration("drop")},
			})).To(MatchError(ContainSubstring(
				"[gorp] - dangling migration drop runs only in the config of its table",
			)))
		})
	})
})

var _ = Describe("Inline reference", func() {
	var (
		db       *gorp.DB
		groups   *gorp.Table[string, *refGroup]
		swatches *gorp.Table[string, *refSwatch]
		fills    *gorp.Table[string, *refFill]
		// inlineErr fails each Inline when it is not nil.
		inlineErr error
		// rewritten holds each fill that the detach hook gets.
		rewritten []*refFill
	)
	BeforeEach(func(ctx SpecContext) {
		inlineErr, rewritten = nil, nil
		db = DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))
		StartRun(db.Run)
		groups = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *refGroup]{
			DB:   db,
			Name: "group",
		}))
		swatches = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *refSwatch]{
			DB:   db,
			Name: "swatch",
			References: []gorp.Reference[string, *refSwatch]{
				gorp.NewKeyReference(
					gorp.KeyReferenceConfig[string, *refSwatch, string]{
						Name:     "group",
						Table:    "group",
						OnDelete: gorp.Cascade,
						Kind:     gorp.Place,
						Targets:  func(s *refSwatch) []string { return []string{s.Group} },
					},
				),
			},
		}))
		fills = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *refFill]{
			DB:   db,
			Name: "fill",
			References: []gorp.Reference[string, *refFill]{
				gorp.NewKeyReference(gorp.KeyReferenceConfig[string, *refFill, string]{
					Name:     "group",
					Table:    "group",
					OnDelete: gorp.Cascade,
					Kind:     gorp.Place,
					Targets: func(f *refFill) []string {
						if f.Group == "" {
							return nil
						}
						return []string{f.Group}
					},
				}),
				gorp.NewKeyReference(gorp.KeyReferenceConfig[string, *refFill, string]{
					Name:     "swatch",
					Table:    "swatch",
					OnDelete: gorp.Inline,
					Kind:     gorp.Use,
					Targets: func(f *refFill) []string {
						if f.Swatch == "" {
							return nil
						}
						return []string{f.Swatch}
					},
					Inline: func(
						ctx context.Context,
						tx gorp.Tx,
						f *refFill,
						key string,
					) error {
						if inlineErr != nil {
							return inlineErr
						}
						var s *refSwatch
						if err := gorp.NewRetrieve[string, *refSwatch]().
							Where(gorp.MatchKeys[string, *refSwatch](key)).
							Entry(&s).
							Exec(ctx, tx); err != nil {
							return err
						}
						f.Swatch, f.Value = "", s.Value
						return nil
					},
				}),
			},
			OnRewrite: func(_ context.Context, _ gorp.Tx, f *refFill) error {
				rewritten = append(rewritten, f)
				return nil
			},
		}))
		Expect(groups.NewCreate().Entry(&refGroup{Key: "g"}).Exec(ctx, db)).
			To(Succeed())
		Expect(swatches.NewCreate().
			Entries(&[]*refSwatch{
				{Key: "red", Group: "g", Value: "#ff0000"},
				{Key: "blue", Group: "g", Value: "#0000ff"},
			}).
			Exec(ctx, db)).To(Succeed())
		Expect(fills.NewCreate().
			Entries(&[]*refFill{
				{Key: "a", Swatch: "red"},
				{Key: "b", Swatch: "red"},
				{Key: "c", Swatch: "blue"},
				{Key: "d", Group: "g", Swatch: "red"},
			}).
			Exec(ctx, db)).To(Succeed())
	})
	retrieveFills := func(ctx SpecContext) []*refFill {
		GinkgoHelper()
		var out []*refFill
		Expect(fills.NewRetrieve().Entries(&out).Exec(ctx, db)).To(Succeed())
		return out
	}

	It(
		"Should replace a deleted target with the value read from it",
		func(ctx SpecContext) {
			Expect(swatches.NewDelete().
				Where(gorp.MatchKeys[string, *refSwatch]("red")).
				Exec(ctx, db)).To(Succeed())
			Expect(retrieveFills(ctx)).To(ConsistOf(
				&refFill{Key: "a", Value: "#ff0000"},
				&refFill{Key: "b", Value: "#ff0000"},
				&refFill{Key: "c", Swatch: "blue"},
				&refFill{Key: "d", Group: "g", Value: "#ff0000"},
			))
			Expect(rewritten).To(ConsistOf(
				&refFill{Key: "a", Value: "#ff0000"},
				&refFill{Key: "b", Value: "#ff0000"},
				&refFill{Key: "d", Group: "g", Value: "#ff0000"},
			))
			Expect(MustSucceed(swatches.NewRetrieve().
				Where(gorp.MatchKeys[string, *refSwatch]("red")).
				Exists(ctx, db))).To(BeFalse())
		},
	)

	It(
		"Should inline the targets of a cascade in each holder the cascade keeps",
		func(ctx SpecContext) {
			Expect(groups.NewDelete().
				Where(gorp.MatchKeys[string, *refGroup]("g")).
				Exec(ctx, db)).To(Succeed())
			Expect(retrieveFills(ctx)).To(ConsistOf(
				&refFill{Key: "a", Value: "#ff0000"},
				&refFill{Key: "b", Value: "#ff0000"},
				&refFill{Key: "c", Value: "#0000ff"},
			))
			Expect(rewritten).To(HaveLen(3))
			Expect(rewritten).ToNot(ContainElement(HaveField("Key", "d")))
		},
	)

	It("Should fail the delete when an Inline fails", func(ctx SpecContext) {
		inlineErr = errors.New("inline failed")
		Expect(swatches.NewDelete().
			Where(gorp.MatchKeys[string, *refSwatch]("red")).
			Exec(ctx, db)).To(MatchError(inlineErr))
		Expect(retrieveFills(ctx)).To(ContainElement(&refFill{Key: "a", Swatch: "red"}))
		Expect(MustSucceed(swatches.NewRetrieve().
			Where(gorp.MatchKeys[string, *refSwatch]("red")).
			Exists(ctx, db))).To(BeTrue())
	})

	It("Should refuse Inline on a target reference", func(ctx SpecContext) {
		Expect(gorp.OpenTable(ctx, gorp.TableConfig[string, *refStatus]{
			DB:   db,
			Name: "status",
			References: []gorp.Reference[string, *refStatus]{
				gorp.NewTargetReference(gorp.TargetReferenceConfig[string, *refStatus]{
					Name:     "owner",
					Tables:   []string{"swatch"},
					OnDelete: gorp.Inline,
					Kind:     gorp.Use,
					Targets:  func(*refStatus) []gorp.Target { return nil },
				}),
			},
		})).Error().To(MatchError(ContainSubstring(
			"status.references.0.on_delete: cannot be Inline on a TargetReference",
		)))
	})
})
