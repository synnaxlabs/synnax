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
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

type unstoredEntry struct{ Key string }

func (e unstoredEntry) GorpKey() string { return e.Key }

type write = func(SpecContext, gorp.Tx) error

func rackLink(k uint32) gorp.Link {
	return gorp.Link{Target: gorp.NewTarget("rack", k), Kind: gorp.Place}
}

func parentLink() gorp.Link {
	return gorp.Link{Target: gorp.NewTarget("device", "a"), Kind: gorp.Place}
}

func labelLink(k string) gorp.Link {
	return gorp.Link{Target: gorp.NewTarget("label", k), Kind: gorp.Use}
}

// refReader reads and writes labels through two references with their own tags.
type refReader struct {
	Key    string
	Reads  []string
	Writes []string
}

func (r refReader) GorpKey() string { return r.Key }

const (
	readTag  uint8 = 1
	writeTag uint8 = 2
)

func newReaderRefs() []gorp.Reference[string, *refReader] {
	ref := func(
		name string,
		tag uint8,
		targets func(*refReader) []string,
	) gorp.Reference[string, *refReader] {
		return gorp.NewKeyReference(gorp.KeyReferenceConfig[string, *refReader, string]{
			Name:     name,
			Table:    "label",
			OnDelete: gorp.Restrict,
			Kind:     gorp.Use,
			Tag:      tag,
			Targets:  targets,
		})
	}
	return []gorp.Reference[string, *refReader]{
		ref("reads", readTag, func(r *refReader) []string { return r.Reads }),
		ref("writes", writeTag, func(r *refReader) []string { return r.Writes }),
	}
}

var errUndecodable = errors.New("undecodable")

// deviceRefusingCodec fails to decode a refDevice, as a store does with a record that a
// migration missed.
type deviceRefusingCodec struct{ encoding.Codec }

func (c deviceRefusingCodec) Decode(data []byte, value any) error {
	if _, ok := value.(*refDevice); ok {
		return errUndecodable
	}
	return c.Codec.Decode(data, value)
}

var (
	record  = gorp.NewTarget("record", int32(1))
	created = []gorp.Link{rackLink(1), labelLink("l1"), labelLink("l2")}
)

// openDevices opens the rack, label, and device tables on db, in that order. The device
// table holds every reference of refs.
func openDevices(ctx SpecContext, db *gorp.DB, refs deviceRefs) (
	*gorp.Table[uint32, *refRack],
	*gorp.Table[string, *refLabel],
	*gorp.Table[string, *refDevice],
) {
	GinkgoHelper()
	racks := MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[uint32, *refRack]{
		DB:   db,
		Name: "rack",
	}))
	labels := MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *refLabel]{
		DB:   db,
		Name: "label",
	}))
	devices := MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *refDevice]{
		DB:         db,
		Name:       "device",
		References: refs.all(),
	}))
	return racks, labels, devices
}

// openLinkedDevices opens the device, rack, and label tables on kvs. The device table
// holds links. When loaded is false, the population of the indexes fails once, so they
// stay unloaded.
func openLinkedDevices(
	ctx SpecContext,
	kvs kv.DB,
	loaded bool,
	refs deviceRefs,
	links []gorp.Reference[string, *refDevice],
) (*gorp.DB, *gorp.Table[string, *refDevice]) {
	GinkgoHelper()
	store := kvs
	if !loaded {
		store = &failOnceDB{DB: kvs, err: errors.New("populate failed")}
	}
	linked := gorp.Wrap(store, gorp.WithCodec(msgpack.Codec))
	StartRun(linked.Run)
	devices := MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *refDevice]{
		DB:         linked,
		Name:       "device",
		References: links,
	}))
	MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[uint32, *refRack]{
		DB:   linked,
		Name: "rack",
	}))
	MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *refLabel]{
		DB:   linked,
		Name: "label",
	}))
	if loaded {
		Expect(refs.rack.Get(ctx, nil, 1)).To(ConsistOf("d"))
	} else {
		Expect(refs.rack.Get(ctx, nil, 1)).Error().To(matchIndexInvalid())
	}
	return linked, devices
}

var _ = Describe("Changes", func() {
	var (
		db      *gorp.DB
		records *gorp.Table[int32, *entry]
		// encodeB returns the encoded entry 1 with data "b".
		encodeB = func() []byte {
			GinkgoHelper()
			return MustSucceed(msgpack.Codec.Encode(&entry{ID: 1, Data: "b"}))
		}
		create = func(data string) write {
			return func(ctx SpecContext, tx gorp.Tx) error {
				return records.NewCreate().
					Entry(&entry{ID: 1, Data: data}).
					Exec(ctx, tx)
			}
		}
		update = func(data string) write {
			return func(ctx SpecContext, tx gorp.Tx) error {
				return records.NewUpdate().
					Where(gorp.MatchKeys[int32, *entry](1)).
					Change(func(_ gorp.Context, e *entry) *entry {
						e.Data = data
						return e
					}).
					Exec(ctx, tx)
			}
		}
		remove = func(ctx SpecContext, tx gorp.Tx) error {
			return records.NewDelete().
				Where(gorp.MatchKeys[int32, *entry](1)).
				Exec(ctx, tx)
		}
		wrapped = func(data string) write {
			return func(ctx SpecContext, tx gorp.Tx) error {
				w := gorp.WrapWriter[int32, *entry](tx)
				return w.Set(ctx, &entry{ID: 1, Data: data})
			}
		}
	)

	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))
		StartRun(db.Run)
		records = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[int32, *entry]{
			DB:   db,
			Name: "record",
		}))
	})

	DescribeTable(
		"Should merge the writes to a record into one change",
		func(ctx SpecContext, existing bool, writes []write, want gorp.Changes) {
			if existing {
				Expect(create("a")(ctx, db)).To(Succeed())
			}
			tx := DeferClose(db.OpenTx())
			for _, w := range writes {
				Expect(w(ctx, tx)).To(Succeed())
			}
			Expect(gorp.ChangesOf(tx)).To(Equal(want))
		},
		Entry("a create", false, []write{create("b")}, gorp.Changes{
			{Record: record, Kind: gorp.ChangeCreate, Value: encodeB()},
		}),
		Entry(
			"a create over an existing record",
			true,
			[]write{create("b")},
			gorp.Changes{
				{Record: record, Kind: gorp.ChangeUpdate, Value: encodeB()},
			},
		),
		Entry("an update", true, []write{update("b")}, gorp.Changes{
			{Record: record, Kind: gorp.ChangeUpdate, Value: encodeB()},
		}),
		Entry("a delete", true, []write{remove}, gorp.Changes{
			{Record: record, Kind: gorp.ChangeDelete},
		}),
		Entry(
			"a create then a delete",
			false,
			[]write{create("b"), remove},
			gorp.Changes(nil),
		),
		Entry(
			"a delete then a create",
			true,
			[]write{remove, create("b")},
			gorp.Changes{
				{Record: record, Kind: gorp.ChangeUpdate, Value: encodeB()},
			},
		),
		Entry("a set through WrapWriter", false, []write{wrapped("b")}, gorp.Changes{
			{Record: record, Kind: gorp.ChangeCreate, Value: encodeB()},
		}),
	)

	It("Should list records in the order of their first write", func(ctx SpecContext) {
		tx := DeferClose(db.OpenTx())
		Expect(records.NewCreate().
			Entries(&[]*entry{{ID: 2, Data: "a"}, {ID: 1, Data: "a"}}).
			Exec(ctx, tx)).To(Succeed())
		Expect(records.NewCreate().Entry(&entry{ID: 2, Data: "b"}).Exec(ctx, tx)).
			To(Succeed())
		Expect(gorp.ChangesOf(tx)).To(HaveExactElements(
			HaveField("Record", gorp.NewTarget("record", int32(2))),
			HaveField("Record", gorp.NewTarget("record", int32(1))),
		))
	})

	It(
		"Should name the table of an entry type that no table stores by the type",
		func(ctx SpecContext) {
			tx := DeferClose(db.OpenTx())
			Expect(gorp.WrapWriter[string, *unstoredEntry](tx).
				Set(ctx, &unstoredEntry{Key: "u"})).To(Succeed())
			Expect(gorp.ChangesOf(tx)).To(HaveExactElements(
				HaveField("Record", gorp.NewTarget("unstoredEntry", "u")),
			))
		},
	)

	It(
		"Should name a write through an unnamed table by the named table of its type",
		func(ctx SpecContext) {
			unnamed := MustOpen(
				gorp.OpenTable(ctx, gorp.TableConfig[int32, *entry]{DB: db}),
			)
			tx := DeferClose(db.OpenTx())
			Expect(
				unnamed.NewCreate().Entry(&entry{ID: 1, Data: "a"}).Exec(ctx, tx),
			).
				To(Succeed())
			Expect(
				gorp.ChangesOf(tx),
			).To(HaveExactElements(HaveField("Record", record)))
			Expect(remove(ctx, tx)).To(Succeed())
			Expect(gorp.ChangesOf(tx)).To(BeEmpty())
		},
	)

	It("Should not record a raw key-value write", func(ctx SpecContext) {
		tx := DeferClose(db.OpenTx())
		Expect(tx.Set(ctx, []byte("raw"), []byte("value"))).To(Succeed())
		Expect(gorp.ChangesOf(tx)).To(BeEmpty())
	})

	It("Should panic for a DB", func() {
		Expect(func() { gorp.ChangesOf(db) }).
			To(PanicWith("[gorp] - ChangesOf needs a transaction, not a DB"))
	})

	Describe("ChangesIn", func() {
		It("Should return the changes of the transaction that it reads through", func(
			ctx SpecContext,
		) {
			tx := DeferClose(db.OpenTx())
			Expect(records.NewCreate().
				Entry(&entry{ID: 1, Data: "a"}).
				Exec(ctx, tx)).To(Succeed())
			Expect(gorp.ChangesIn(tx)).To(Equal(gorp.ChangesOf(tx)))
			Expect(gorp.ChangesIn(tx)).To(HaveLen(1))
		})

		It("Should return nothing for a DB or a snapshot", func(ctx SpecContext) {
			Expect(gorp.ChangesIn(db)).To(BeEmpty())
			Expect(db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
				Expect(gorp.ChangesIn(snap)).To(BeEmpty())
				return nil
			})).To(Succeed())
		})
	})

	Describe("Derive", func() {
		derived := func(tx gorp.Tx) bool {
			GinkgoHelper()
			changes := gorp.ChangesOf(tx)
			Expect(changes).To(HaveLen(1))
			return changes[0].Derived
		}
		DescribeTable("Should record a write inside f as derived",
			func(ctx SpecContext, w write) {
				Expect(create("a")(ctx, db)).To(Succeed())
				tx := DeferClose(db.OpenTx())
				Expect(
					gorp.Derive(tx, func() error { return w(ctx, tx) }),
				).To(Succeed())
				Expect(derived(tx)).To(BeTrue())
			},
			Entry("an update", update("b")),
			Entry("a delete", remove),
		)

		DescribeTable("Should keep a record that tx also writes outside f not derived",
			func(ctx SpecContext, outsideFirst bool) {
				tx := DeferClose(db.OpenTx())
				outside := func() {
					GinkgoHelper()
					Expect(create("a")(ctx, tx)).To(Succeed())
				}
				if outsideFirst {
					outside()
				}
				Expect(gorp.Derive(tx, func() error { return create("b")(ctx, tx) })).
					To(Succeed())
				if !outsideFirst {
					outside()
				}
				Expect(derived(tx)).To(BeFalse())
			},
			Entry("written before f", true),
			Entry("written after f", false),
		)

		It("Should record a write after f fails as not derived, and return its error",
			func(ctx SpecContext) {
				tx := DeferClose(db.OpenTx())
				errF := errors.New("f failed")
				Expect(
					gorp.Derive(tx, func() error { return errF }),
				).To(MatchError(errF))
				Expect(create("a")(ctx, tx)).To(Succeed())
				Expect(derived(tx)).To(BeFalse())
			})

		It("Should record a write after a nested Derive returns as derived",
			func(ctx SpecContext) {
				Expect(create("a")(ctx, db)).To(Succeed())
				tx := DeferClose(db.OpenTx())
				Expect(gorp.Derive(tx, func() error {
					Expect(gorp.Derive(tx, func() error { return nil })).To(Succeed())
					return update("b")(ctx, tx)
				})).To(Succeed())
				Expect(derived(tx)).To(BeTrue())
			})

		It("Should panic for a DB", func() {
			derive := func() {
				GinkgoHelper()
				Expect(gorp.Derive(db, func() error { return nil })).To(Succeed())
			}
			Expect(
				derive,
			).To(PanicWith("[gorp] - Derive needs a transaction, not a DB"))
		})
	})

	Describe("References", func() {
		var (
			labels  *gorp.Table[string, *refLabel]
			devices *gorp.Table[string, *refDevice]
			device  *refDevice
			unlink  = func(ctx SpecContext, tx gorp.Tx) error {
				return devices.NewDelete().
					Where(gorp.MatchKeys[string, *refDevice]("d")).
					Exec(ctx, tx)
			}
		)

		BeforeEach(func(ctx SpecContext) {
			device = &refDevice{Key: "d", Rack: 1, Labels: []string{"l1", "l2"}}
			var racks *gorp.Table[uint32, *refRack]
			racks, labels, devices = openDevices(ctx, db, newDeviceRefs())
			Expect(racks.NewCreate().
				Entries(&[]*refRack{{Key: 1}, {Key: 2}}).
				Exec(ctx, db)).To(Succeed())
			Expect(labels.NewCreate().
				Entries(&[]*refLabel{{Key: "l1"}, {Key: "l2"}, {Key: "l3"}}).
				Exec(ctx, db)).To(Succeed())
		})

		DescribeTable(
			"Should add every link of a created record",
			func(ctx SpecContext, w write) {
				tx := DeferClose(db.OpenTx())
				Expect(w(ctx, tx)).To(Succeed())
				Expect(gorp.ChangesOf(tx)).To(HaveExactElements(SatisfyAll(
					HaveField("Kind", gorp.ChangeCreate),
					HaveField("Added", created),
					HaveField("Removed", BeNil()),
					HaveField("Links", created),
				)))
			},
			Entry("through a table", func(ctx SpecContext, tx gorp.Tx) error {
				return devices.NewCreate().Entry(device).Exec(ctx, tx)
			}),
			Entry("through WrapWriter", func(ctx SpecContext, tx gorp.Tx) error {
				return gorp.WrapWriter[string, *refDevice](tx).Set(ctx, device)
			}),
			Entry(
				"through a Create without a table",
				func(ctx SpecContext, tx gorp.Tx) error {
					return gorp.NewCreate[string, *refDevice]().Entry(device).
						Exec(ctx, tx)
				},
			),
		)

		It(
			"Should list a link once when a record holds its target twice",
			func(ctx SpecContext) {
				twice := &refDevice{Key: "d", Rack: 1, Labels: []string{"l1", "l1"}}
				tx := DeferClose(db.OpenTx())
				Expect(devices.NewCreate().Entry(twice).Exec(ctx, tx)).To(Succeed())
				once := []gorp.Link{rackLink(1), labelLink("l1")}
				Expect(gorp.ChangesOf(tx)).To(HaveExactElements(SatisfyAll(
					HaveField("Added", once),
					HaveField("Links", once),
				)))
			},
		)

		It("Should record the links of an update that holds many targets", func(
			ctx SpecContext,
		) {
			names := func(from, to int) []string {
				out := make([]string, 0, to-from)
				for i := from; i < to; i++ {
					out = append(out, fmt.Sprintf("l%d", i))
				}
				return out
			}
			links := func(from, to int) []gorp.Link {
				return lo.Map(names(from, to), func(l string, _ int) gorp.Link {
					return labelLink(l)
				})
			}
			all := lo.Map(names(0, 50), func(k string, _ int) *refLabel {
				return &refLabel{Key: k}
			})
			Expect(labels.NewCreate().Entries(&all).Exec(ctx, db)).To(Succeed())
			// Enough links that the change list compares them through a set.
			many := &refDevice{Key: "d", Rack: 1, Labels: names(0, 40)}
			Expect(devices.NewCreate().Entry(many).Exec(ctx, db)).To(Succeed())
			tx := DeferClose(db.OpenTx())
			Expect(devices.NewUpdate().
				Where(gorp.MatchKeys[string, *refDevice]("d")).
				Change(func(_ gorp.Context, d *refDevice) *refDevice {
					d.Labels = append(names(10, 50), "l45")
					return d
				}).
				Exec(ctx, tx)).To(Succeed())
			Expect(gorp.ChangesOf(tx)).To(HaveExactElements(SatisfyAll(
				HaveField("Added", links(40, 50)),
				HaveField("Removed", links(0, 10)),
				HaveField("Links", append([]gorp.Link{rackLink(1)}, links(10, 50)...)),
			)))
		})

		DescribeTable(
			"Should record the links that an update adds, removes, and keeps",
			func(
				ctx SpecContext,
				change func(*refDevice) *refDevice,
				added, removed, links []gorp.Link,
			) {
				Expect(devices.NewCreate().Entry(device).Exec(ctx, db)).To(Succeed())
				tx := DeferClose(db.OpenTx())
				Expect(devices.NewUpdate().
					Where(gorp.MatchKeys[string, *refDevice]("d")).
					Change(func(_ gorp.Context, d *refDevice) *refDevice {
						return change(d)
					}).
					Exec(ctx, tx)).To(Succeed())
				Expect(gorp.ChangesOf(tx)).To(HaveExactElements(SatisfyAll(
					HaveField("Kind", gorp.ChangeUpdate),
					HaveField("Added", added),
					HaveField("Removed", removed),
					HaveField("Links", links),
				)))
			},
			Entry(
				"a key reference that moves",
				func(d *refDevice) *refDevice {
					d.Rack = 2
					return d
				},
				[]gorp.Link{rackLink(2)},
				[]gorp.Link{rackLink(1)},
				[]gorp.Link{rackLink(2), labelLink("l1"), labelLink("l2")},
			),
			Entry(
				"an array reference that changes",
				func(d *refDevice) *refDevice {
					d.Labels = []string{"l2", "l3"}
					return d
				},
				[]gorp.Link{labelLink("l3")},
				[]gorp.Link{labelLink("l1")},
				[]gorp.Link{rackLink(1), labelLink("l2"), labelLink("l3")},
			),
			Entry(
				"no reference",
				func(d *refDevice) *refDevice { return d },
				[]gorp.Link(nil),
				[]gorp.Link(nil),
				created,
			),
		)

		It("Should record the links of a second write that keeps the new targets",
			func(ctx SpecContext) {
				Expect(devices.NewCreate().Entry(device).Exec(ctx, db)).To(Succeed())
				tx := DeferClose(db.OpenTx())
				for range 2 {
					Expect(devices.NewUpdate().
						Where(gorp.MatchKeys[string, *refDevice]("d")).
						Change(func(_ gorp.Context, d *refDevice) *refDevice {
							d.Rack = 2
							return d
						}).
						Exec(ctx, tx)).To(Succeed())
				}
				Expect(gorp.ChangesOf(tx)).To(HaveExactElements(SatisfyAll(
					HaveField("Kind", gorp.ChangeUpdate),
					HaveField("Added", []gorp.Link{rackLink(2)}),
					HaveField("Removed", []gorp.Link{rackLink(1)}),
					HaveField(
						"Links",
						[]gorp.Link{rackLink(2), labelLink("l1"), labelLink("l2")},
					),
				)))
			},
		)

		DescribeTable(
			"Should remove every link of a deleted record",
			func(ctx SpecContext, writes []write) {
				Expect(devices.NewCreate().Entry(device).Exec(ctx, db)).To(Succeed())
				tx := DeferClose(db.OpenTx())
				for _, w := range writes {
					Expect(w(ctx, tx)).To(Succeed())
				}
				Expect(gorp.ChangesOf(tx)).To(HaveExactElements(SatisfyAll(
					HaveField("Kind", gorp.ChangeDelete),
					HaveField("Added", BeNil()),
					HaveField("Removed", created),
					HaveField("Links", created),
				)))
			},
			Entry("a delete through a table", []write{unlink}),
			Entry("a delete without a table", []write{
				func(ctx SpecContext, tx gorp.Tx) error {
					return gorp.NewDelete[string, *refDevice]().
						Where(gorp.MatchKeys[string, *refDevice]("d")).
						Exec(ctx, tx)
				},
			}),
			Entry("an update then a delete", []write{
				func(ctx SpecContext, tx gorp.Tx) error {
					moved := &refDevice{Key: "d", Rack: 2}
					return devices.NewCreate().Entry(moved).Exec(ctx, tx)
				},
				unlink,
			}),
		)

		It("Should take the kind of a link from its reference", func(ctx SpecContext) {
			statuses := MustOpen(
				gorp.OpenTable(ctx, gorp.TableConfig[string, *refStatus]{
					DB:         db,
					Name:       "status",
					References: []gorp.Reference[string, *refStatus]{newOwnerRef()},
				}),
			)
			tx := DeferClose(db.OpenTx())
			Expect(statuses.NewCreate().
				Entry(&refStatus{Key: "s", Owner: &refOwner{Table: "rack", Key: "1"}}).
				Exec(ctx, tx)).To(Succeed())
			Expect(gorp.ChangesOf(tx)).To(HaveExactElements(
				HaveField("Added", []gorp.Link{rackLink(1)}),
			))
		})

		It(
			"Should record a change of a link's tag alone as a removed and an added link",
			func(ctx SpecContext) {
				readers := MustOpen(
					gorp.OpenTable(ctx, gorp.TableConfig[string, *refReader]{
						DB:         db,
						Name:       "reader",
						References: newReaderRefs(),
					}),
				)
				Expect(readers.NewCreate().
					Entry(&refReader{Key: "r", Reads: []string{"l1"}}).
					Exec(ctx, db)).To(Succeed())
				tx := DeferClose(db.OpenTx())
				Expect(readers.NewCreate().
					Entry(&refReader{Key: "r", Writes: []string{"l1"}}).
					Exec(ctx, tx)).To(Succeed())
				read, write := labelLink("l1"), labelLink("l1")
				read.Tag, write.Tag = readTag, writeTag
				Expect(gorp.ChangesOf(tx)).To(HaveExactElements(SatisfyAll(
					HaveField("Kind", gorp.ChangeUpdate),
					HaveField("Added", []gorp.Link{write}),
					HaveField("Removed", []gorp.Link{read}),
					HaveField("Links", []gorp.Link{write}),
				)))
			},
		)

		It("Should mark a cascaded delete as derived", func(ctx SpecContext) {
			Expect(devices.NewCreate().Entries(&[]*refDevice{
				{Key: "a", Rack: 1},
				{Key: "b", Rack: 1, Parent: "a"},
			}).Exec(ctx, db)).To(Succeed())
			tx := DeferClose(db.OpenTx())
			Expect(devices.NewDelete().
				Where(gorp.MatchKeys[string, *refDevice]("a")).
				Exec(ctx, tx)).To(Succeed())
			Expect(gorp.ChangesOf(tx)).To(ConsistOf(
				gorp.Change{
					Record:  gorp.NewTarget("device", "a"),
					Kind:    gorp.ChangeDelete,
					Removed: []gorp.Link{rackLink(1)},
					Links:   []gorp.Link{rackLink(1)},
				},
				gorp.Change{
					Record:  gorp.NewTarget("device", "b"),
					Kind:    gorp.ChangeDelete,
					Derived: true,
					Removed: []gorp.Link{rackLink(1), parentLink()},
					Links:   []gorp.Link{rackLink(1), parentLink()},
				},
			))
		})

		It(
			"Should not mark a record that the caller also writes as derived",
			func(ctx SpecContext) {
				Expect(devices.NewCreate().Entries(&[]*refDevice{
					{Key: "a", Rack: 1},
					{Key: "b", Rack: 1, Parent: "a"},
				}).Exec(ctx, db)).To(Succeed())
				tx := DeferClose(db.OpenTx())
				Expect(devices.NewCreate().
					Entry(&refDevice{Key: "b", Rack: 1, Parent: "a"}).
					Exec(ctx, tx)).To(Succeed())
				Expect(devices.NewDelete().
					Where(gorp.MatchKeys[string, *refDevice]("a")).
					Exec(ctx, tx)).To(Succeed())
				Expect(gorp.ChangesOf(tx)).To(ContainElement(gorp.Change{
					Record:  gorp.NewTarget("device", "b"),
					Kind:    gorp.ChangeDelete,
					Removed: []gorp.Link{rackLink(1), parentLink()},
					Links:   []gorp.Link{rackLink(1), parentLink()},
				}))
			},
		)

		It("Should mark a detach as derived", func(ctx SpecContext) {
			Expect(devices.NewCreate().Entry(device).Exec(ctx, db)).To(Succeed())
			tx := DeferClose(db.OpenTx())
			Expect(labels.NewDelete().
				Where(gorp.MatchKeys[string, *refLabel]("l1")).
				Exec(ctx, tx)).To(Succeed())
			detached := &refDevice{Key: "d", Rack: 1, Labels: []string{"l2"}}
			Expect(gorp.ChangesOf(tx)).To(ConsistOf(
				gorp.Change{
					Record: gorp.NewTarget("label", "l1"),
					Kind:   gorp.ChangeDelete,
				},
				gorp.Change{
					Record:  gorp.NewTarget("device", "d"),
					Kind:    gorp.ChangeUpdate,
					Derived: true,
					Value:   MustSucceed(msgpack.Codec.Encode(detached)),
					Removed: []gorp.Link{labelLink("l1")},
					Links:   []gorp.Link{rackLink(1), labelLink("l2")},
				},
			))
		})
	})

	DescribeTable(
		"Should read the links before a write from the index or the stored record",
		func(ctx SpecContext, loaded bool) {
			kvs := DeferClose(memkv.New())
			pre := gorp.Wrap(kvs, gorp.WithCodec(msgpack.Codec))
			Expect(gorp.NewCreate[uint32, *refRack]().
				Entries(&[]*refRack{{Key: 1}, {Key: 2}}).
				Exec(ctx, pre)).To(Succeed())
			Expect(gorp.NewCreate[string, *refLabel]().
				Entries(&[]*refLabel{{Key: "l1"}, {Key: "l2"}, {Key: "l3"}}).
				Exec(ctx, pre)).To(Succeed())
			Expect(gorp.NewCreate[string, *refDevice]().
				Entry(&refDevice{Key: "d", Rack: 1, Labels: []string{"l1", "l2"}}).
				Exec(ctx, pre)).To(Succeed())
			refs := newDeviceRefs()
			linked, devices := openLinkedDevices(ctx, kvs, loaded, refs, refs.all())
			tx := DeferClose(linked.OpenTx())
			Expect(devices.NewUpdate().
				Where(gorp.MatchKeys[string, *refDevice]("d")).
				Change(func(_ gorp.Context, d *refDevice) *refDevice {
					d.Rack = 2
					d.Labels = []string{"l2", "l3"}
					return d
				}).
				Exec(ctx, tx)).To(Succeed())
			Expect(gorp.ChangesOf(tx)).To(HaveExactElements(SatisfyAll(
				HaveField("Added", []gorp.Link{rackLink(2), labelLink("l3")}),
				HaveField("Removed", []gorp.Link{rackLink(1), labelLink("l1")}),
			)))
		},
		Entry("when the index has loaded", true),
		Entry("when the index has not loaded", false),
	)

	DescribeTable(
		"Should read the links of a deleted record from the index or the record "+
			"that the delete read",
		func(ctx SpecContext, loaded bool) {
			kvs := DeferClose(memkv.New())
			pre := gorp.Wrap(kvs, gorp.WithCodec(msgpack.Codec))
			Expect(gorp.NewCreate[uint32, *refRack]().
				Entry(&refRack{Key: 1}).
				Exec(ctx, pre)).To(Succeed())
			Expect(gorp.NewCreate[string, *refLabel]().
				Entries(&[]*refLabel{{Key: "l1"}, {Key: "l2"}}).
				Exec(ctx, pre)).To(Succeed())
			Expect(gorp.NewCreate[string, *refDevice]().
				Entry(&refDevice{Key: "d", Rack: 1, Labels: []string{"l1", "l2"}}).
				Exec(ctx, pre)).To(Succeed())
			refs := newDeviceRefs()
			linked, devices := openLinkedDevices(
				ctx,
				kvs,
				loaded,
				refs,
				[]gorp.Reference[string, *refDevice]{refs.rack, refs.labels},
			)
			tx := DeferClose(linked.OpenTx())
			Expect(devices.NewDelete().
				Where(gorp.MatchKeys[string, *refDevice]("d")).
				Exec(ctx, tx)).To(Succeed())
			links := []gorp.Link{rackLink(1), labelLink("l1"), labelLink("l2")}
			Expect(gorp.ChangesOf(tx)).To(HaveExactElements(gorp.Change{
				Record:  gorp.NewTarget("device", "d"),
				Kind:    gorp.ChangeDelete,
				Removed: links,
				Links:   links,
			}))
		},
		Entry("when the index has loaded", true),
		Entry("when the index has not loaded", false),
	)

	It(
		"Should fail a write whose stored record cannot be decoded, naming the record",
		func(ctx SpecContext) {
			kvs := DeferClose(memkv.New())
			pre := gorp.Wrap(kvs, gorp.WithCodec(msgpack.Codec))
			Expect(gorp.NewCreate[uint32, *refRack]().
				Entry(&refRack{Key: 1}).
				Exec(ctx, pre)).To(Succeed())
			Expect(gorp.NewCreate[string, *refDevice]().
				Entry(&refDevice{Key: "d", Rack: 1}).
				Exec(ctx, pre)).To(Succeed())
			linked := gorp.Wrap(
				kvs,
				gorp.WithCodec(deviceRefusingCodec{Codec: msgpack.Codec}),
			)
			StartRun(linked.Run)
			refs := newDeviceRefs()
			MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *refDevice]{
				DB:         linked,
				Name:       "device",
				References: refs.all(),
			}))
			MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[uint32, *refRack]{
				DB:   linked,
				Name: "rack",
			}))
			MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *refLabel]{
				DB:   linked,
				Name: "label",
			}))
			Expect(refs.rack.Get(ctx, nil, 1)).Error().
				To(matchIndexInvalid())
			tx := DeferClose(linked.OpenTx())
			Expect(
				gorp.WrapWriter[string, *refDevice](tx).Delete(ctx, "d"),
			).To(SatisfyAll(
				MatchError(errUndecodable),
				MatchError("[gorp] - read the links of device d: undecodable"),
			))
			Expect(gorp.ChangesOf(tx)).To(BeEmpty())
		},
	)
})
