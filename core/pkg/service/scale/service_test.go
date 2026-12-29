// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package scale_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/x/encoding/orc"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

// user is a record that holds the key of a scale, as an input does.
type user struct {
	Key   string
	Scale scale.Key
}

func (u user) GorpKey() string { return u.Key }

func (u user) EncodeOrc(w *orc.Writer) error {
	w.String(u.Key)
	w.Write(u.Scale[:])
	return nil
}

func (u *user) DecodeOrc(r *orc.Reader) (err error) {
	if u.Key, err = r.String(); err != nil {
		return err
	}
	_, err = r.Read(u.Scale[:])
	return err
}

// openUsers opens a table of users whose reference refuses the delete of the
// scale that a user holds.
func openUsers(ctx context.Context, db *gorp.DB) *gorp.Table[string, *user] {
	GinkgoHelper()
	return MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *user]{
		DB:   db,
		Name: "user",
		References: []gorp.Reference[string, *user]{gorp.NewKeyReference(
			gorp.KeyReferenceConfig[string, *user, scale.Key]{
				Name:     "scale",
				Table:    "scale",
				OnDelete: gorp.Restrict,
				Kind:     gorp.Use,
				Targets: func(u *user) []scale.Key {
					return []scale.Key{u.Scale}
				},
			},
		)},
	}))
}

var _ = Describe("Service", func() {
	var (
		db  *gorp.DB
		svc *scale.Service
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		svc = MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db}))
	})

	Describe("OpenService", func() {
		It("Should refuse a config with no DB", func(ctx SpecContext) {
			Expect(scale.OpenService(ctx, scale.ServiceConfig{})).
				Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("db: must be non-nil")),
				))
		})
	})

	Describe("Changes", func() {
		It("Should return the scale that a commit creates", func(
			ctx SpecContext,
		) {
			var names []string
			DeferCleanup(
				db.Observe().OnChange(func(ctx context.Context, c gorp.Commit) {
					for ch := range svc.Changes(c) {
						names = append(names, ch.Value.Name)
					}
				}),
			)
			s := scale.Scale{Name: "PT-104", Curve: line}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return createOne(ctx, svc.NewWriter(tx), &s)
			})).To(Succeed())
			Expect(names).To(Equal([]string{"PT-104"}))
		})
	})

	Describe("Uses", func() {
		var (
			users *gorp.Table[string, *user]
			s     scale.Scale
			tx    gorp.Tx
		)
		BeforeEach(func(ctx SpecContext) {
			users = openUsers(ctx, db)
			tx = DeferClose(db.OpenTx())
			s = scale.Scale{Name: "PT-104", Curve: line}
			Expect(createOne(ctx, svc.NewWriter(tx), &s)).To(Succeed())
		})

		It("Should return no records for an unused scale", func(
			ctx SpecContext,
		) {
			Expect(svc.Uses(ctx, tx, s.Key)).To(BeEmpty())
		})

		It("Should return each record that uses the scale", func(
			ctx SpecContext,
		) {
			Expect(users.NewCreate().Entries(&[]*user{
				{Key: "a", Scale: s.Key},
				{Key: "b", Scale: s.Key},
			}).Exec(ctx, tx)).To(Succeed())
			Expect(svc.Uses(ctx, tx, s.Key)).To(ConsistOf(
				resource.ID{Type: "user", Key: "a"},
				resource.ID{Type: "user", Key: "b"},
			))
		})

		It("Should refuse the delete of a scale in use", func(ctx SpecContext) {
			Expect(users.NewCreate().
				Entry(&user{Key: "a", Scale: s.Key}).
				Exec(ctx, tx)).To(Succeed())
			Expect(svc.NewWriter(tx).Delete(ctx, s.Key)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"cannot delete scale %s because user a references it",
					s.Key,
				)),
			))
			Expect(svc.NewRetrieve().
				Where(scale.MatchKeys(s.Key)).
				Exists(ctx, tx)).To(BeTrue())
		})
	})
})

var _ = Describe("Idempotency", func() {
	It("Should record the keys of a create in the index", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		svc := MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db}))
		tx := DeferClose(db.OpenTx())
		rec := gorp.IdempotencyRecord[scale.Key]{
			Keys: []scale.Key{uuid.New()},
			Hash: []byte{1},
		}
		Expect(svc.Idempotency().Set(ctx, tx, "user", "a", rec)).To(Succeed())
		Expect(svc.Idempotency().Get(tx, "user", "a")).To(Equal(rec))
	})
})
