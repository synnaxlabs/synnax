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
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/idempotency"
	apiscale "github.com/synnaxlabs/synnax/pkg/api/scale"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/curve"
	"github.com/synnaxlabs/x/encoding/orc"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// line is a valid curve for a scale whose curve no spec reads.
var line = curve.Curve{Variant: curve.LinearCurve{Slope: 1}}

// deleteAfter deletes the scale with the given key after the spec.
func deleteAfter(key scale.Key) {
	DeferCleanup(func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Scale.NewWriter(tx).Delete(ctx, key)
		})).To(Succeed())
	})
}

func createScale(ctx SpecContext, name string) scale.Scale {
	GinkgoHelper()
	s := scale.Scale{
		Name:  name,
		Curve: line,
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return createOne(ctx, svc.Scale.NewWriter(tx), &s)
	})).To(Succeed())
	deleteAfter(s.Key)
	return s
}

func retrieveScale(ctx SpecContext, key scale.Key) scale.Scale {
	GinkgoHelper()
	var s scale.Scale
	Expect(svc.Scale.NewRetrieve().
		Where(scale.MatchKeys(key)).
		Entry(&s).
		Exec(ctx, db)).To(Succeed())
	return s
}

func scaleExists(ctx SpecContext, key scale.Key) bool {
	GinkgoHelper()
	return MustSucceed(
		svc.Scale.NewRetrieve().Where(scale.MatchKeys(key)).Exists(ctx, db),
	)
}

var anyScale = resource.ID{Type: resource.TypeScale}

var _ = Describe("Create", func() {
	Describe("With an idempotency key", func() {
		var (
			u   user.User
			key string
		)
		BeforeEach(func(ctx SpecContext) {
			u = CreateUser(ctx, db, svc)
			grant(ctx, access.ActionCreate, u.ResourceID(), anyScale)
			grant(ctx, access.ActionRetrieve, u.ResourceID(), anyScale)
			key = uuid.New().String()
		})
		send := func(ctx context.Context, name string) (apiscale.CreateResponse, error) {
			return create(
				KeyedCtx(AuthedCtx(ctx, u), key),
				apiscale.CreateRequest{
					Scales: []scale.Scale{{Name: name, Curve: line}},
				},
			)
		}

		It("Should return the same scale for a retry", func(ctx SpecContext) {
			first := MustSucceed(send(ctx, key))
			second := MustSucceed(send(ctx, key))
			Expect(second.Scales).To(HaveLen(1))
			Expect(second.Scales[0].Key).To(Equal(first.Scales[0].Key))
		})

		It("Should send no broadcast for a retry", func(ctx SpecContext) {
			MustSucceed(send(ctx, key))
			rec := &Recorder[scale.Key, scale.Action]{}
			DeferCleanup(svc.Scale.Actions().OnChange(rec.Record))
			MustSucceed(send(ctx, key))
			Expect(rec.Snapshot()).To(BeEmpty())
		})

		It("Should return a not found error for a deleted scale", func(
			ctx SpecContext,
		) {
			first := MustSucceed(send(ctx, key))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Scale.NewWriter(tx).
					Delete(ctx, first.Scales[0].Key)
			})).To(Succeed())
			Expect(send(ctx, key)).Error().To(MatchError(query.ErrNotFound))
		})

		It("Should deny a retry without retrieve on the scale", func(
			ctx SpecContext,
		) {
			u = CreateUser(ctx, db, svc)
			grant(ctx, access.ActionCreate, u.ResourceID(), anyScale)
			first := MustSucceed(send(ctx, key))
			Expect(send(ctx, key)).Error().To(
				Denied(
					u,
					access.ActionRetrieve,
					scale.ResourceID(first.Scales[0].Key),
				),
			)
		})

		It("Should return a mismatch for another request", func(ctx SpecContext) {
			MustSucceed(send(ctx, key))
			Expect(send(ctx, "other")).Error().To(MatchError(idempotency.ErrMismatch))
		})
	})

	It(
		"Should create the scales and stamp the dispatch key onto the broadcast",
		func(ctx SpecContext) {
			u := CreateUser(ctx, db, svc)
			grant(ctx, access.ActionCreate, u.ResourceID(), anyScale)
			rec := &Recorder[scale.Key, scale.Action]{}
			DeferCleanup(svc.Scale.Actions().OnChange(rec.Record))
			res := MustSucceed(create(AuthedCtx(ctx, u), apiscale.CreateRequest{
				Scales:      []scale.Scale{{Name: "PT-104", Curve: line}},
				DispatchKey: "dk-create",
			}))
			Expect(res.Scales).To(HaveLen(1))
			deleteAfter(res.Scales[0].Key)
			Expect(retrieveScale(ctx, res.Scales[0].Key)).
				To(Equal(res.Scales[0]))
			frames := rec.Snapshot()
			Expect(frames).To(HaveLen(1))
			Expect(frames[0].DispatchKey).To(Equal("dk-create"))
		},
	)

	It("Should refuse a create without create on the scale", func(
		ctx SpecContext,
	) {
		u := CreateUser(ctx, db, svc)
		s := scale.Scale{Key: uuid.New(), Name: "PT-104", Curve: line}
		Expect(create(AuthedCtx(ctx, u), apiscale.CreateRequest{
			Scales: []scale.Scale{s},
		})).Error().To(Denied(u, access.ActionCreate, s.ResourceID()))
		Expect(scaleExists(ctx, s.Key)).To(BeFalse())
	})

	It("Should refuse a scale with no curve", func(ctx SpecContext) {
		u := CreateUser(ctx, db, svc)
		grant(ctx, access.ActionCreate, u.ResourceID(), anyScale)
		Expect(create(AuthedCtx(ctx, u), apiscale.CreateRequest{
			Scales: []scale.Scale{{Name: "PT-104"}},
		})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("curve")),
		))
	})
})

var _ = Describe("Retrieve", func() {
	It("Should leave out the scales that the subject cannot retrieve", func(
		ctx SpecContext,
	) {
		u := CreateUser(ctx, db, svc)
		granted := createScale(ctx, "PT-104")
		createScale(ctx, "TC-12")
		grant(ctx, access.ActionRetrieve, u.ResourceID(), granted.ResourceID())
		res := MustSucceed(
			retrieve(AuthedCtx(ctx, u), apiscale.RetrieveRequest{}),
		)
		Expect(res.Scales).To(Equal([]scale.Scale{granted}))
	})

	It("Should refuse a key that the subject cannot retrieve", func(ctx SpecContext) {
		u := CreateUser(ctx, db, svc)
		s := createScale(ctx, "PT-104")
		Expect(retrieve(AuthedCtx(ctx, u), apiscale.RetrieveRequest{
			Where: &scale.Where{Key: &filter.Set[scale.Key]{Eq: &s.Key}},
		})).Error().To(Denied(u, access.ActionRetrieve, s.ResourceID()))
	})

	It("Should search the scales by name, closest first", func(
		ctx SpecContext,
	) {
		u := CreateUser(ctx, db, svc)
		spare := createScale(ctx, "PT-104 spare")
		pt104 := createScale(ctx, "PT-104")
		createScale(ctx, "TC-12")
		grant(ctx, access.ActionRetrieve, u.ResourceID(), anyScale)
		res := MustSucceed(retrieve(AuthedCtx(ctx, u), apiscale.RetrieveRequest{
			SearchTerm: "pt-104",
		}))
		Expect(res.Scales).To(Equal([]scale.Scale{pt104, spare}))
	})

	It("Should sort the scales by name", func(ctx SpecContext) {
		u := CreateUser(ctx, db, svc)
		mine := []scale.Scale{
			createScale(ctx, "TC-12"),
			createScale(ctx, "lc-203"),
			createScale(ctx, "PT-104"),
		}
		grant(ctx, access.ActionRetrieve, u.ResourceID(), anyScale)
		keys := lo.Map(mine, func(s scale.Scale, _ int) scale.Key {
			return s.Key
		})
		res := MustSucceed(retrieve(AuthedCtx(ctx, u), apiscale.RetrieveRequest{
			Where: &scale.Where{Key: &filter.Set[scale.Key]{In: keys}},
			Order: &apiscale.Order{Field: apiscale.OrderFieldName},
		}))
		Expect(lo.Map(res.Scales, func(s scale.Scale, _ int) string {
			return s.Name
		})).To(Equal([]string{"lc-203", "PT-104", "TC-12"}))
	})
})

var _ = Describe("Dispatch", func() {
	rename := []scale.Action{scale.NewSetAction(scale.SetPayload{
		Path:  []string{"name"},
		Value: "TC-12",
	})}
	It("Should apply the actions when update is granted", func(ctx SpecContext) {
		u := CreateUser(ctx, db, svc)
		s := createScale(ctx, "PT-104")
		grant(ctx, access.ActionUpdate, u.ResourceID(), s.ResourceID())
		MustSucceed(dispatch(
			AuthedCtx(ctx, u),
			apiscale.DispatchRequest{
				Key:         s.Key,
				DispatchKey: "dk",
				Actions:     rename,
			},
		))
		Expect(retrieveScale(ctx, s.Key).Name).To(Equal("TC-12"))
	})
	It("Should refuse the actions when update is not granted", func(ctx SpecContext) {
		u := CreateUser(ctx, db, svc)
		s := createScale(ctx, "PT-104")
		Expect(dispatch(
			AuthedCtx(ctx, u),
			apiscale.DispatchRequest{
				Key:         s.Key,
				DispatchKey: "dk",
				Actions:     rename,
			},
		)).Error().To(Denied(u, access.ActionUpdate, s.ResourceID()))
		Expect(retrieveScale(ctx, s.Key).Name).To(Equal("PT-104"))
	})
	It("Should return the error of the dispatch", func(ctx SpecContext) {
		u := CreateUser(ctx, db, svc)
		key := uuid.New()
		grant(ctx, access.ActionUpdate, u.ResourceID(), scale.ResourceID(key))
		Expect(dispatch(
			AuthedCtx(ctx, u),
			apiscale.DispatchRequest{
				Key:         key,
				DispatchKey: "dk",
				Actions:     rename,
			},
		)).Error().To(MatchError(query.ErrNotFound))
	})
})

var _ = Describe("Delete", func() {
	It("Should delete the scales when delete is granted", func(
		ctx SpecContext,
	) {
		u := CreateUser(ctx, db, svc)
		s := createScale(ctx, "PT-104")
		grant(ctx, access.ActionDelete, u.ResourceID(), s.ResourceID())
		MustSucceed(del(AuthedCtx(ctx, u), apiscale.DeleteRequest{
			Keys: []scale.Key{s.Key},
		}))
		Expect(scaleExists(ctx, s.Key)).To(BeFalse())
	})
	It("Should refuse the delete without delete on the scale", func(
		ctx SpecContext,
	) {
		u := CreateUser(ctx, db, svc)
		s := createScale(ctx, "PT-104")
		Expect(del(AuthedCtx(ctx, u), apiscale.DeleteRequest{
			Keys: []scale.Key{s.Key},
		})).Error().To(Denied(u, access.ActionDelete, s.ResourceID()))
		Expect(scaleExists(ctx, s.Key)).To(BeTrue())
	})
})

// holder is a record that holds the key of a scale, as a symbol does. Its table
// takes the name of a resource type that no Core table uses, so a policy can name it.
type holder struct {
	Key   string
	Scale scale.Key
}

func (h holder) GorpKey() string { return h.Key }

func (h holder) EncodeOrc(w *orc.Writer) error {
	w.String(h.Key)
	w.Write(h.Scale[:])
	return nil
}

func (h *holder) DecodeOrc(r *orc.Reader) (err error) {
	if h.Key, err = r.String(); err != nil {
		return err
	}
	_, err = r.Read(h.Scale[:])
	return err
}

// createHolders creates a holder of the scale for each key, and deletes them
// after the spec.
func createHolders(ctx SpecContext, s scale.Key, keys ...string) {
	GinkgoHelper()
	holders := MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *holder]{
		DB:   db,
		Name: string(resource.TypeFramer),
		References: []gorp.Reference[string, *holder]{gorp.NewKeyReference(
			gorp.KeyReferenceConfig[string, *holder, scale.Key]{
				Name:     "scale",
				Table:    "scale",
				OnDelete: gorp.Restrict,
				Kind:     gorp.Use,
				Targets: func(h *holder) []scale.Key {
					return []scale.Key{h.Scale}
				},
			},
		)},
	}))
	entries := make([]holder, len(keys))
	for i, k := range keys {
		entries[i] = holder{Key: k, Scale: s}
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return holders.NewCreate().Entries(new(lo.ToSlicePtr(entries))).Exec(ctx, tx)
	})).To(Succeed())
	DeferCleanup(func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return holders.NewDelete().
				Where(gorp.MatchKeys[string, *holder](keys...)).
				Exec(ctx, tx)
		})).To(Succeed())
	})
}

// holderID returns the resource ID of the holder with the given key.
func holderID(key string) resource.ID {
	return resource.ID{Type: resource.TypeFramer, Key: key}
}

var _ = Describe("Retrieve uses", func() {
	var s scale.Scale
	BeforeEach(func(ctx SpecContext) {
		s = createScale(ctx, "PT-104")
		createHolders(ctx, s.Key, "a", "b")
	})

	// retrieveUses returns the scale with key as u sees it, with its uses.
	retrieveUses := func(
		ctx SpecContext,
		u user.User,
		key scale.Key,
	) scale.Scale {
		GinkgoHelper()
		res := MustSucceed(retrieve(AuthedCtx(ctx, u), apiscale.RetrieveRequest{
			Where: &scale.Where{
				Key: &filter.Set[scale.Key]{Eq: &key},
			},
			IncludeUses: true,
		}))
		Expect(res.Scales).To(HaveLen(1))
		return res.Scales[0]
	}

	It("Should return the uses that the subject can retrieve", func(ctx SpecContext) {
		u := CreateUser(ctx, db, svc)
		a := holderID("a")
		grant(ctx, access.ActionRetrieve, u.ResourceID(), s.ResourceID(), a)
		Expect(retrieveUses(ctx, u, s.Key).Uses).To(Equal([]resource.ID{a}))
	})

	It("Should return empty uses for a scale that nothing uses", func(
		ctx SpecContext,
	) {
		u := CreateUser(ctx, db, svc)
		unused := createScale(ctx, "TC-12")
		grant(ctx, access.ActionRetrieve, u.ResourceID(), unused.ResourceID())
		Expect(retrieveUses(ctx, u, unused.Key).Uses).To(Equal([]resource.ID{}))
	})

	It("Should leave out uses that the request does not ask for", func(
		ctx SpecContext,
	) {
		u := CreateUser(ctx, db, svc)
		grant(ctx, access.ActionRetrieve, u.ResourceID(), s.ResourceID(), holderID("a"))
		res := MustSucceed(retrieve(AuthedCtx(ctx, u), apiscale.RetrieveRequest{
			Where: &scale.Where{Key: &filter.Set[scale.Key]{Eq: &s.Key}},
		}))
		Expect(res.Scales).To(HaveLen(1))
		Expect(res.Scales[0].Uses).To(BeNil())
	})
})
