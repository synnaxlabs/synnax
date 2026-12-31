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
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

func newFoldedValveIndex() *gorp.UniqueIndex[uint32, *ownedValve, ownedName] {
	return gorp.NewFoldedUniqueIndex(
		"name",
		uniqueSpaceName,
		func(v *ownedValve) (ownedName, bool) {
			return ownedName{Stand: v.Stand, Name: v.Name}, !v.Exempt
		},
		func(n ownedName) ownedName {
			n.Name = strings.ToLower(n.Name)
			return n
		},
	)
}

var _ = Describe("NewFoldedUniqueIndex", func() {
	var (
		db     *gorp.DB
		valves *gorp.Table[uint32, *ownedValve]
		index  *gorp.UniqueIndex[uint32, *ownedValve, ownedName]
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))
		StartRun(db.Run)
		index = newFoldedValveIndex()
		valves = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[uint32, *ownedValve]{
			DB:      db,
			Name:    "valve",
			Indexes: []gorp.Index[uint32, *ownedValve]{index},
		}))
	})
	set := func(ctx context.Context, tx gorp.Tx, key uint32, stand, name string) error {
		return valves.NewCreate().
			Entry(&ownedValve{Key: key, Stand: stand, Name: name}).
			Exec(ctx, tx)
	}

	DescribeTable(
		"Should refuse a value that differs only in case, and keep both as written",
		func(ctx SpecContext, stored, written string) {
			Expect(set(ctx, db, 1, stored, "Ox_PT")).To(Succeed())
			err := set(ctx, db, 2, written, "ox_pt")
			Expect(err).To(MatchError(query.ErrUniqueViolation))
			Expect(MustBeOK(errors.AsType[gorp.UniqueError](err))).
				To(Equal(gorp.UniqueError{
					Space:  uniqueSpaceName,
					Holder: gorp.NewTarget("valve", uint32(1)),
					Value:  ownedName{Stand: written, Name: "ox_pt"},
					Held:   ownedName{Stand: stored, Name: "Ox_PT"},
				}))
		},
		Entry("one owner twice", "stand_3", "stand_3"),
		Entry("no owner, then an owner", "", "stand_3"),
		Entry("an owner, then no owner", "stand_3", ""),
	)

	It("Should let two owners hold one value", func(ctx SpecContext) {
		Expect(set(ctx, db, 1, "stand_3", "Ox_PT")).To(Succeed())
		Expect(set(ctx, db, 2, "stand_4", "ox_pt")).To(Succeed())
	})

	It("Should let an entry change only the case of its value", func(ctx SpecContext) {
		Expect(set(ctx, db, 1, "", "Ox_PT")).To(Succeed())
		Expect(set(ctx, db, 1, "", "ox_pt")).To(Succeed())
		Expect(set(ctx, db, 2, "", "OX_PT")).To(MatchError(query.ErrUniqueViolation))
	})

	It("Should keep stored duplicates writable, and refuse a third", func(
		ctx SpecContext,
	) {
		w := gorp.WrapWriter[uint32, *ownedValve](db)
		Expect(w.Set(ctx, &ownedValve{Key: 1, Name: "PT1"})).To(Succeed())
		Expect(w.Set(ctx, &ownedValve{Key: 2, Name: "pt1"})).To(Succeed())
		Expect(set(ctx, db, 2, "", "pt1")).To(Succeed())
		Expect(set(ctx, db, 3, "", "Pt1")).To(MatchError(query.ErrUniqueViolation))
	})

	Describe("Lookups", func() {
		asked := ownedName{Name: "OX_pt"}
		BeforeEach(func(ctx SpecContext) {
			Expect(set(ctx, db, 1, "", "Ox_PT")).To(Succeed())
			Expect(set(ctx, db, 2, "", "tc")).To(Succeed())
		})

		It("Should find a holder in any case", func(ctx SpecContext) {
			holder, found := MustSucceed2(index.Holder(ctx, db, asked))
			Expect(found).To(BeTrue())
			Expect(holder).To(Equal(gorp.NewTarget("valve", uint32(1))))
			Expect(index.Clashes(ctx, db, asked)).To(ConsistOf(
				HaveField("Held", ownedName{Name: "Ox_PT"}),
			))
		})

		It("Should find a key and a clash in a transaction in any case", func(
			ctx SpecContext,
		) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				Expect(set(ctx, tx, 3, "", "Staged")).To(Succeed())
				key, found := MustSucceed2(
					index.Key(ctx, tx, ownedName{Name: "STAGED"}),
				)
				Expect(found).To(BeTrue())
				Expect(key).To(Equal(uint32(3)))
				clash, taken := MustSucceed2(index.Taken(ctx, tx, asked))
				Expect(taken).To(BeTrue())
				Expect(clash.Held).To(Equal(ownedName{Name: "Ox_PT"}))
				return nil
			})).To(Succeed())
		})

		DescribeTable(
			"Should filter in any case",
			func(
				ctx SpecContext,
				filter func() gorp.Filter[uint32, *ownedValve],
			) {
				var found []*ownedValve
				Expect(valves.NewRetrieve().
					Where(filter()).
					Entries(&found).
					Exec(ctx, db)).To(Succeed())
				Expect(found).To(ConsistOf(HaveField("Name", "Ox_PT")))
			},
			Entry("with Filter", func() gorp.Filter[uint32, *ownedValve] {
				return index.Filter(asked)
			}),
			Entry("with FilterFunc", func() gorp.Filter[uint32, *ownedValve] {
				return index.FilterFunc(func(gorp.Context) ([]ownedName, error) {
					return []ownedName{asked}, nil
				})
			}),
		)

		It(
			"Should return the error of the function of a filter",
			func(ctx SpecContext) {
				failure := errors.New("no values")
				Expect(valves.NewRetrieve().
					Where(index.FilterFunc(func(gorp.Context) ([]ownedName, error) {
						return nil, failure
					})).
					Entries(&[]*ownedValve{}).
					Exec(ctx, db)).To(MatchError(failure))
			},
		)
	})

	It("Should fail a space where only some indexes fold", func(ctx SpecContext) {
		Expect(gorp.OpenTable(ctx, gorp.TableConfig[string, *ownedSensor]{
			DB:      db,
			Name:    "sensor",
			Indexes: []gorp.Index[string, *ownedSensor]{newSensorIndex()},
		})).Error().To(MatchError(ContainSubstring(
			`only some indexes of space "` + uniqueSpaceName + `" fold their values`,
		)))
	})
})
