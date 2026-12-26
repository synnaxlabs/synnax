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
	"context"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

// ownedName is a name that a stand can own.
type ownedName struct{ Stand, Name string }

func (n ownedName) Unowned() (ownedName, bool) {
	return ownedName{Name: n.Name}, n.Stand != ""
}

type ownedValve struct {
	Key   uint32
	Stand string
	Name  string
	// Exempt entries hold no value.
	Exempt bool
}

func (v ownedValve) GorpKey() uint32 { return v.Key }

type ownedSensor struct {
	Key   string
	Stand string
	Name  string
}

func (s ownedSensor) GorpKey() string { return s.Key }

func newValveIndex() *gorp.UniqueIndex[uint32, *ownedValve, ownedName] {
	return gorp.NewOwnedUniqueIndex(
		"name",
		uniqueSpaceName,
		func(v *ownedValve) (ownedName, bool) {
			return ownedName{Stand: v.Stand, Name: v.Name}, !v.Exempt
		},
	)
}

func newSensorIndex() *gorp.UniqueIndex[string, *ownedSensor, ownedName] {
	return gorp.NewOwnedUniqueIndex(
		"name",
		uniqueSpaceName,
		func(s *ownedSensor) (ownedName, bool) {
			return ownedName{Stand: s.Stand, Name: s.Name}, true
		},
	)
}

var _ = Describe("NewOwnedUniqueIndex", func() {
	var (
		db      *gorp.DB
		valves  *gorp.Table[uint32, *ownedValve]
		sensors *gorp.Table[string, *ownedSensor]
		index   *gorp.UniqueIndex[uint32, *ownedValve, ownedName]
	)
	open := func(ctx SpecContext) {
		GinkgoHelper()
		index = newValveIndex()
		valves = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[uint32, *ownedValve]{
			DB:      db,
			Name:    "valve",
			Indexes: []gorp.Index[uint32, *ownedValve]{index},
		}))
		sensors = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *ownedSensor]{
			DB:      db,
			Name:    "sensor",
			Indexes: []gorp.Index[string, *ownedSensor]{newSensorIndex()},
		}))
	}
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))
		StartRun(db.Run)
		open(ctx)
	})
	setValve := func(ctx context.Context, tx gorp.Tx, v ownedValve) error {
		return valves.NewCreate().Entry(&v).Exec(ctx, tx)
	}
	setSensor := func(ctx context.Context, tx gorp.Tx, s ownedSensor) error {
		return sensors.NewCreate().Entry(&s).Exec(ctx, tx)
	}
	deleteValve := func(ctx context.Context, tx gorp.Tx, key uint32) error {
		return valves.NewDelete().
			Where(gorp.MatchKeys[uint32, *ownedValve](key)).
			Exec(ctx, tx)
	}
	valveTarget := func(key uint32) gorp.Target { return gorp.NewTarget("valve", key) }
	clashOf := func(holder gorp.Target, value, held ownedName) gorp.UniqueError {
		return gorp.UniqueError{
			Space: uniqueSpaceName, Holder: holder, Value: value, Held: held,
		}
	}
	expectRefused := func(err error, clash gorp.UniqueError) {
		GinkgoHelper()
		Expect(err).To(MatchError(query.ErrUniqueViolation))
		Expect(MustBeOK(errors.AsType[gorp.UniqueError](err))).To(Equal(clash))
	}

	DescribeTable(
		"Should refuse a name that the same owner holds, or that no owner holds",
		func(ctx SpecContext, stored, written string) {
			held := ownedName{Stand: stored, Name: "pt"}
			value := ownedName{Stand: written, Name: "pt"}
			Expect(setValve(ctx, db, ownedValve{Key: 1, Stand: stored, Name: "pt"})).
				To(Succeed())
			expectRefused(
				setValve(ctx, db, ownedValve{Key: 2, Stand: written, Name: "pt"}),
				clashOf(valveTarget(1), value, held),
			)
			expectRefused(
				setSensor(ctx, db, ownedSensor{Key: "s", Stand: written, Name: "pt"}),
				clashOf(valveTarget(1), value, held),
			)
		},
		Entry("one owner twice", "stand_3", "stand_3"),
		Entry("no owner twice", "", ""),
		Entry("no owner, then an owner", "", "stand_3"),
		Entry("an owner, then no owner", "stand_3", ""),
	)

	It("Should let two owners hold one name", func(ctx SpecContext) {
		Expect(setValve(ctx, db, ownedValve{Key: 1, Stand: "stand_3", Name: "pt"})).
			To(Succeed())
		Expect(setValve(ctx, db, ownedValve{Key: 2, Stand: "stand_4", Name: "pt"})).
			To(Succeed())
		Expect(setSensor(
			ctx, db, ownedSensor{Key: "s", Stand: "stand_5", Name: "pt"},
		)).To(Succeed())
	})

	It("Should let an entry give up its owner and take one", func(ctx SpecContext) {
		for _, stand := range []string{"stand_3", "", "stand_4", "stand_4"} {
			Expect(setValve(ctx, db, ownedValve{Key: 1, Stand: stand, Name: "pt"})).
				To(Succeed())
		}
	})

	It("Should refuse to give up an owner while another owner holds the name", func(
		ctx SpecContext,
	) {
		Expect(setValve(ctx, db, ownedValve{Key: 1, Stand: "stand_3", Name: "pt"})).
			To(Succeed())
		Expect(setValve(ctx, db, ownedValve{Key: 2, Stand: "stand_4", Name: "pt"})).
			To(Succeed())
		expectRefused(
			setValve(ctx, db, ownedValve{Key: 1, Name: "pt"}),
			clashOf(
				valveTarget(2),
				ownedName{Name: "pt"},
				ownedName{Stand: "stand_4", Name: "pt"},
			),
		)
	})

	It("Should see an owned name that the transaction staged or freed", func(
		ctx SpecContext,
	) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			Expect(setValve(ctx, tx, ownedValve{Key: 1, Stand: "stand_3", Name: "pt"})).
				To(Succeed())
			Expect(setSensor(ctx, tx, ownedSensor{Key: "s", Name: "pt"})).
				To(MatchError(query.ErrUniqueViolation))
			Expect(deleteValve(ctx, tx, 1)).To(Succeed())
			return setSensor(ctx, tx, ownedSensor{Key: "s", Name: "pt"})
		})).To(Succeed())
	})

	DescribeTable(
		"Should free an owned name for a write with no owner",
		func(ctx SpecContext, free func(ctx context.Context) error) {
			Expect(setValve(ctx, db, ownedValve{Key: 1, Stand: "stand_3", Name: "pt"})).
				To(Succeed())
			Expect(free(ctx)).To(Succeed())
			Expect(setValve(ctx, db, ownedValve{Key: 2, Name: "pt"})).To(Succeed())
		},
		Entry("when its entry is deleted", func(ctx context.Context) error {
			return deleteValve(ctx, db, 1)
		}),
		Entry("when its entry takes another name", func(ctx context.Context) error {
			return setValve(ctx, db, ownedValve{Key: 1, Stand: "stand_3", Name: "tc"})
		}),
		Entry("when its entry becomes exempt", func(ctx context.Context) error {
			return setValve(ctx, db, ownedValve{
				Key: 1, Stand: "stand_3", Name: "pt", Exempt: true,
			})
		}),
	)

	It("Should check the names that storage held at open", func(ctx SpecContext) {
		Expect(setValve(ctx, db, ownedValve{Key: 1, Stand: "stand_3", Name: "pt"})).
			To(Succeed())
		Expect(valves.Close()).To(Succeed())
		Expect(sensors.Close()).To(Succeed())
		open(ctx)
		Expect(setValve(ctx, db, ownedValve{Key: 2, Name: "pt"})).
			To(MatchError(query.ErrUniqueViolation))
		Expect(setValve(ctx, db, ownedValve{Key: 2, Stand: "stand_4", Name: "pt"})).
			To(Succeed())
	})

	It("Should fail a space where another index gives its values no owner", func(
		ctx SpecContext,
	) {
		Expect(gorp.OpenTable(ctx, gorp.TableConfig[uint32, *uniqueItem]{
			DB:   db,
			Name: "item",
			Indexes: []gorp.Index[uint32, *uniqueItem]{gorp.NewUniqueIndex(
				"name",
				uniqueSpaceName,
				func(i *uniqueItem) (ownedName, bool) {
					return ownedName{Name: i.Name}, true
				},
			)},
		})).Error().To(MatchError(ContainSubstring(
			`only some indexes of space "namespace.item" give their values an owner`,
		)))
	})

	Describe("Reads", func() {
		pt := func(stand string) ownedName { return ownedName{Stand: stand, Name: "pt"} }
		BeforeEach(func(ctx SpecContext) {
			Expect(setValve(ctx, db, ownedValve{Key: 1, Stand: "stand_3", Name: "pt"})).
				To(Succeed())
			Expect(setSensor(
				ctx, db, ownedSensor{Key: "s", Stand: "stand_4", Name: "pt"},
			)).To(Succeed())
			Expect(setValve(ctx, db, ownedValve{Key: 2, Name: "tc"})).To(Succeed())
		})

		It("Should match an owner exactly in Holder", func(ctx SpecContext) {
			holder, found := MustSucceed2(index.Holder(ctx, db, pt("stand_4")))
			Expect(found).To(BeTrue())
			Expect(holder).To(Equal(gorp.NewTarget("sensor", "s")))
			for _, name := range []ownedName{
				pt(""), pt("stand_5"), {Stand: "stand_3", Name: "tc"},
			} {
				_, found = MustSucceed2(index.Holder(ctx, db, name))
				Expect(found).To(BeFalse())
			}
		})

		It("Should return the clash of either tier from Taken", func(ctx SpecContext) {
			tx := db.OpenTx()
			defer func() { Expect(tx.Close()).To(Succeed()) }()
			clash, found := MustSucceed2(index.Taken(ctx, tx, pt("")))
			Expect(found).To(BeTrue())
			Expect(clash).To(
				Equal(clashOf(valveTarget(1), pt(""), pt("stand_3"))),
			)
			tc := ownedName{Stand: "stand_3", Name: "tc"}
			clash, found = MustSucceed2(index.Taken(ctx, tx, tc))
			Expect(found).To(BeTrue())
			Expect(clash).To(
				Equal(clashOf(valveTarget(2), tc, ownedName{Name: "tc"})),
			)
			clash, found = MustSucceed2(index.Taken(ctx, tx, pt("stand_5")))
			Expect(found).To(BeFalse())
			Expect(clash).To(BeZero())
		})

		DescribeTable(
			"Should allocate nothing in Taken for a free name",
			func(ctx SpecContext, free ownedName) {
				tx := db.OpenTx()
				defer func() { Expect(tx.Close()).To(Succeed()) }()
				var (
					clash gorp.UniqueError
					found bool
					err   error
				)
				allocs := testing.AllocsPerRun(100, func() {
					clash, found, err = index.Taken(ctx, tx, free)
				})
				Expect(err).ToNot(HaveOccurred())
				Expect(found).To(BeFalse())
				Expect(clash).To(BeZero())
				Expect(allocs).To(BeZero())
			},
			Entry("with an owner", ownedName{Stand: "stand_3", Name: "free"}),
			Entry("with no owner", ownedName{Name: "free"}),
		)

		Describe("Clashes", func() {
			It("Should return the entry of each owner for a name with no owner", func(
				ctx SpecContext,
			) {
				Expect(index.Clashes(ctx, db, pt(""))).To(ConsistOf(
					clashOf(valveTarget(1), pt(""), pt("stand_3")),
					clashOf(gorp.NewTarget("sensor", "s"), pt(""), pt("stand_4")),
				))
			})

			It("Should return the holder of its owner and the one with no owner", func(
				ctx SpecContext,
			) {
				Expect(index.Clashes(ctx, db, pt("stand_3"))).To(ConsistOf(
					clashOf(valveTarget(1), pt("stand_3"), pt("stand_3")),
				))
				tc := ownedName{Stand: "stand_3", Name: "tc"}
				Expect(index.Clashes(ctx, db, tc)).To(ConsistOf(
					clashOf(valveTarget(2), tc, ownedName{Name: "tc"}),
				))
			})

			It("Should return none for a name that only another owner holds", func(
				ctx SpecContext,
			) {
				Expect(index.Clashes(ctx, db, pt("stand_5"))).To(BeEmpty())
			})

			It("Should see what the snapshot staged, and only in the snapshot", func(
				ctx SpecContext,
			) {
				tx := db.OpenTx()
				defer func() { Expect(tx.Close()).To(Succeed()) }()
				Expect(deleteValve(ctx, tx, 1)).To(Succeed())
				Expect(index.Clashes(ctx, tx, pt(""))).To(HaveLen(1))
				Expect(index.Clashes(ctx, db, pt(""))).To(HaveLen(2))
			})

			It("Should fail when an entry does not decode", func(ctx SpecContext) {
				corrupt[uint32, *ownedValve](ctx, db, 1)
				Expect(index.Clashes(ctx, db, pt(""))).Error().
					To(MatchError(ContainSubstring("failed to decode")))
			})
		})
	})
})
