// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package text_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/idempotency"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	apitext "github.com/synnaxlabs/synnax/pkg/api/text"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// deleteAfter deletes the text style with the given key after the spec.
func deleteAfter(key text.Key) {
	DeferCleanup(func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Text.NewWriter(tx).Delete(ctx, key)
		})).To(Succeed())
	})
}

func createStyle(ctx SpecContext, name string) text.Style {
	GinkgoHelper()
	s := text.Style{Name: name, Size: 33, Weight: 600}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return createOne(ctx, svc.Text.NewWriter(tx), &s)
	})).To(Succeed())
	deleteAfter(s.Key)
	return s
}

func retrieveStyle(ctx SpecContext, key text.Key) text.Style {
	GinkgoHelper()
	var s text.Style
	Expect(svc.Text.NewRetrieve().
		Where(text.MatchKeys(key)).
		Entry(&s).
		Exec(ctx, db)).To(Succeed())
	return s
}

func styleExists(ctx SpecContext, key text.Key) bool {
	GinkgoHelper()
	return MustSucceed(
		svc.Text.NewRetrieve().Where(text.MatchKeys(key)).Exists(ctx, db),
	)
}

var anyStyle = resource.ID{Type: resource.TypeTextStyle}

var _ = Describe("Create", func() {
	Describe("With an idempotency key", func() {
		var (
			u   user.User
			key string
		)
		BeforeEach(func(ctx SpecContext) {
			u = CreateUser(ctx, db, svc)
			grant(ctx, access.ActionCreate, u.ResourceID(), anyStyle)
			grant(ctx, access.ActionRetrieve, u.ResourceID(), anyStyle)
			key = uuid.New().String()
		})
		send := func(ctx context.Context, name string) (apitext.CreateResponse, error) {
			return create(
				KeyedCtx(AuthedCtx(ctx, u), key),
				apitext.CreateRequest{
					TextStyles: []text.Style{{Name: name, Size: 33, Weight: 600}},
				},
			)
		}

		It("Should return the same text style for a retry", func(ctx SpecContext) {
			first := MustSucceed(send(ctx, key))
			second := MustSucceed(send(ctx, key))
			Expect(second.TextStyles).To(HaveLen(1))
			Expect(second.TextStyles[0].Key).To(Equal(first.TextStyles[0].Key))
		})

		It("Should send no broadcast for a retry", func(ctx SpecContext) {
			MustSucceed(send(ctx, key))
			rec := &Recorder[text.Key, text.Action]{}
			DeferCleanup(svc.Text.Actions().OnChange(rec.Record))
			MustSucceed(send(ctx, key))
			Expect(rec.Snapshot()).To(BeEmpty())
		})

		It("Should return a not found error for a deleted text style", func(
			ctx SpecContext,
		) {
			first := MustSucceed(send(ctx, key))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Text.NewWriter(tx).
					Delete(ctx, first.TextStyles[0].Key)
			})).To(Succeed())
			Expect(send(ctx, key)).Error().To(MatchError(query.ErrNotFound))
		})

		It("Should deny a retry without retrieve on the text style", func(
			ctx SpecContext,
		) {
			u = CreateUser(ctx, db, svc)
			grant(ctx, access.ActionCreate, u.ResourceID(), anyStyle)
			first := MustSucceed(send(ctx, key))
			Expect(send(ctx, key)).Error().To(
				Denied(
					u,
					access.ActionRetrieve,
					text.ResourceID(first.TextStyles[0].Key),
				),
			)
		})

		It("Should return a mismatch for another request", func(ctx SpecContext) {
			MustSucceed(send(ctx, key))
			Expect(send(ctx, "other")).Error().To(MatchError(idempotency.ErrMismatch))
		})
	})

	It(
		"Should create the text styles and stamp the dispatch key onto the broadcast",
		func(ctx SpecContext) {
			u := CreateUser(ctx, db, svc)
			grant(ctx, access.ActionCreate, u.ResourceID(), anyStyle)
			rec := &Recorder[text.Key, text.Action]{}
			DeferCleanup(svc.Text.Actions().OnChange(rec.Record))
			res := MustSucceed(create(AuthedCtx(ctx, u), apitext.CreateRequest{
				TextStyles:  []text.Style{{Name: "Banner", Size: 33, Weight: 600}},
				DispatchKey: "dk-create",
			}))
			Expect(res.TextStyles).To(HaveLen(1))
			deleteAfter(res.TextStyles[0].Key)
			Expect(retrieveStyle(ctx, res.TextStyles[0].Key)).
				To(Equal(res.TextStyles[0]))
			frames := rec.Snapshot()
			Expect(frames).To(HaveLen(1))
			Expect(frames[0].DispatchKey).To(Equal("dk-create"))
		},
	)

	It("Should refuse a create without create on the text style", func(
		ctx SpecContext,
	) {
		u := CreateUser(ctx, db, svc)
		s := text.Style{Key: uuid.New(), Name: "Banner", Size: 33, Weight: 600}
		Expect(create(AuthedCtx(ctx, u), apitext.CreateRequest{
			TextStyles: []text.Style{s},
		})).Error().To(Denied(u, access.ActionCreate, s.ResourceID()))
		Expect(styleExists(ctx, s.Key)).To(BeFalse())
	})

	It("Should refuse a text style with no size", func(ctx SpecContext) {
		u := CreateUser(ctx, db, svc)
		grant(ctx, access.ActionCreate, u.ResourceID(), anyStyle)
		Expect(create(AuthedCtx(ctx, u), apitext.CreateRequest{
			TextStyles: []text.Style{{Name: "Banner", Weight: 600}},
		})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("size: ")),
		))
	})
})

var _ = Describe("Retrieve", func() {
	keysOf := func(styles []text.Style) []text.Key {
		return lo.Map(styles, func(s text.Style, _ int) text.Key { return s.Key })
	}

	It("Should leave out the text styles that the subject cannot retrieve", func(
		ctx SpecContext,
	) {
		u := CreateUser(ctx, db, svc)
		granted := createStyle(ctx, "Banner")
		createStyle(ctx, "Caption")
		grant(ctx, access.ActionRetrieve, u.ResourceID(), granted.ResourceID())
		res := MustSucceed(
			retrieve(AuthedCtx(ctx, u), apitext.RetrieveRequest{}),
		)
		Expect(keysOf(res.TextStyles)).To(
			ConsistOf(append(keysOf(text.Builtins()), granted.Key)),
		)
	})

	It("Should return a built-in by key to a subject with no policy on it", func(
		ctx SpecContext,
	) {
		u := CreateUser(ctx, db, svc)
		keys := keysOf(text.Builtins())
		res := MustSucceed(retrieve(AuthedCtx(ctx, u), apitext.RetrieveRequest{
			Where: &text.Where{Key: &filter.Set[text.Key]{In: keys}},
		}))
		Expect(keysOf(res.TextStyles)).To(ConsistOf(keys))
	})

	It("Should refuse a key that the subject cannot retrieve", func(ctx SpecContext) {
		u := CreateUser(ctx, db, svc)
		s := createStyle(ctx, "Banner")
		Expect(retrieve(AuthedCtx(ctx, u), apitext.RetrieveRequest{
			Where: &text.Where{Key: &filter.Set[text.Key]{Eq: &s.Key}},
		})).Error().To(Denied(u, access.ActionRetrieve, s.ResourceID()))
	})

	It("Should search the text styles by name, closest first", func(
		ctx SpecContext,
	) {
		u := CreateUser(ctx, db, svc)
		small := createStyle(ctx, "Banner small")
		banner := createStyle(ctx, "Banner")
		createStyle(ctx, "Caption")
		grant(ctx, access.ActionRetrieve, u.ResourceID(), anyStyle)
		res := MustSucceed(retrieve(AuthedCtx(ctx, u), apitext.RetrieveRequest{
			SearchTerm: "banner",
		}))
		Expect(res.TextStyles).To(Equal([]text.Style{banner, small}))
	})

	It("Should sort the text styles by name", func(ctx SpecContext) {
		u := CreateUser(ctx, db, svc)
		mine := []text.Style{
			createStyle(ctx, "Caption"),
			createStyle(ctx, "axis"),
			createStyle(ctx, "Banner"),
		}
		grant(ctx, access.ActionRetrieve, u.ResourceID(), anyStyle)
		keys := lo.Map(mine, func(s text.Style, _ int) text.Key {
			return s.Key
		})
		res := MustSucceed(retrieve(AuthedCtx(ctx, u), apitext.RetrieveRequest{
			Where: &text.Where{Key: &filter.Set[text.Key]{In: keys}},
			Order: &apitext.Order{Field: apitext.OrderFieldName},
		}))
		Expect(lo.Map(res.TextStyles, func(s text.Style, _ int) string {
			return s.Name
		})).To(Equal([]string{"axis", "Banner", "Caption"}))
	})
})

var _ = Describe("Retrieve uses", func() {
	// createLog creates a log whose text has the style with the given key.
	createLog := func(ctx SpecContext, name string, key text.Key) log.Log {
		GinkgoHelper()
		l := defaults.Fill(log.Log{
			Project:   &proj.Key,
			Name:      name,
			TextStyle: text.Ref{Variant: text.NamedRef{Key: key}},
		})
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Log.NewWriter(tx).Create(ctx, &l)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Log.NewWriter(tx).Delete(ctx, l.Key)
			})).To(Succeed())
		})
		return l
	}

	// retrieveOne returns the text style with key as u sees it.
	retrieveOne := func(
		ctx SpecContext,
		u user.User,
		key text.Key,
		uses bool,
	) text.Style {
		GinkgoHelper()
		res := MustSucceed(retrieve(AuthedCtx(ctx, u), apitext.RetrieveRequest{
			Where:       &text.Where{Key: &filter.Set[text.Key]{Eq: &key}},
			IncludeUses: uses,
		}))
		Expect(res.TextStyles).To(HaveLen(1))
		return res.TextStyles[0]
	}

	It("Should return the uses that the subject can retrieve", func(ctx SpecContext) {
		u := CreateUser(ctx, db, svc)
		s := createStyle(ctx, "Banner")
		readable := createLog(ctx, "readable", s.Key)
		createLog(ctx, "hidden", s.Key)
		grant(
			ctx,
			access.ActionRetrieve,
			u.ResourceID(),
			s.ResourceID(),
			readable.ResourceID(),
		)
		Expect(retrieveOne(ctx, u, s.Key, true).Uses).
			To(Equal([]resource.ID{readable.ResourceID()}))
	})

	It("Should return empty uses for a text style that nothing uses", func(
		ctx SpecContext,
	) {
		u := CreateUser(ctx, db, svc)
		s := createStyle(ctx, "Banner")
		grant(ctx, access.ActionRetrieve, u.ResourceID(), s.ResourceID())
		Expect(retrieveOne(ctx, u, s.Key, true).Uses).To(Equal([]resource.ID{}))
	})

	It("Should leave out uses that the request does not ask for", func(
		ctx SpecContext,
	) {
		u := CreateUser(ctx, db, svc)
		s := createStyle(ctx, "Banner")
		grant(ctx, access.ActionRetrieve, u.ResourceID(), s.ResourceID())
		Expect(retrieveOne(ctx, u, s.Key, false).Uses).To(BeNil())
	})
})

var _ = Describe("Dispatch", func() {
	rename := []text.Action{text.NewSetAction(text.SetPayload{
		Path:  []string{"name"},
		Value: "Caption",
	})}
	It("Should apply the actions when update is granted", func(ctx SpecContext) {
		u := CreateUser(ctx, db, svc)
		s := createStyle(ctx, "Banner")
		grant(ctx, access.ActionUpdate, u.ResourceID(), s.ResourceID())
		MustSucceed(dispatch(
			AuthedCtx(ctx, u),
			apitext.DispatchRequest{
				Key:         s.Key,
				DispatchKey: "dk",
				Actions:     rename,
			},
		))
		Expect(retrieveStyle(ctx, s.Key).Name).To(Equal("Caption"))
	})
	It("Should refuse the actions when update is not granted", func(ctx SpecContext) {
		u := CreateUser(ctx, db, svc)
		s := createStyle(ctx, "Banner")
		Expect(dispatch(
			AuthedCtx(ctx, u),
			apitext.DispatchRequest{
				Key:         s.Key,
				DispatchKey: "dk",
				Actions:     rename,
			},
		)).Error().To(Denied(u, access.ActionUpdate, s.ResourceID()))
		Expect(retrieveStyle(ctx, s.Key).Name).To(Equal("Banner"))
	})
	It("Should return the error of the dispatch", func(ctx SpecContext) {
		u := CreateUser(ctx, db, svc)
		key := uuid.New()
		grant(ctx, access.ActionUpdate, u.ResourceID(), text.ResourceID(key))
		Expect(dispatch(
			AuthedCtx(ctx, u),
			apitext.DispatchRequest{
				Key:         key,
				DispatchKey: "dk",
				Actions:     rename,
			},
		)).Error().To(MatchError(query.ErrNotFound))
	})
})

var _ = Describe("Delete", func() {
	It("Should refuse to delete a built-in text style", func(ctx SpecContext) {
		u := CreateUser(ctx, db, svc)
		title := text.Builtins()[0]
		grant(ctx, access.ActionDelete, u.ResourceID(), title.ResourceID())
		Expect(del(AuthedCtx(ctx, u), apitext.DeleteRequest{
			Keys: []text.Key{title.Key},
		})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("cannot delete built-in text style Title")),
		))
		Expect(styleExists(ctx, title.Key)).To(BeTrue())
	})
	It("Should delete the text styles when delete is granted", func(
		ctx SpecContext,
	) {
		u := CreateUser(ctx, db, svc)
		s := createStyle(ctx, "Banner")
		grant(ctx, access.ActionDelete, u.ResourceID(), s.ResourceID())
		MustSucceed(del(AuthedCtx(ctx, u), apitext.DeleteRequest{
			Keys: []text.Key{s.Key},
		}))
		Expect(styleExists(ctx, s.Key)).To(BeFalse())
	})
	It("Should refuse the delete without delete on the text style", func(
		ctx SpecContext,
	) {
		u := CreateUser(ctx, db, svc)
		s := createStyle(ctx, "Banner")
		Expect(del(AuthedCtx(ctx, u), apitext.DeleteRequest{
			Keys: []text.Key{s.Key},
		})).Error().To(Denied(u, access.ActionDelete, s.ResourceID()))
		Expect(styleExists(ctx, s.Key)).To(BeTrue())
	})
})

var _ = Describe("ShippedRecords", func() {
	It("Should return each built-in text style", func() {
		Expect(apitext.ShippedRecords()).To(HaveExactElements(
			lo.Map(text.Builtins(), func(s text.Style, _ int) resource.ID {
				return text.ResourceID(s.Key)
			}),
		))
	})
})

var _ = Describe("RetrieveBuiltins", func() {
	It("Should return the shipped values after a built-in is edited", func(
		ctx SpecContext,
	) {
		title := text.Builtins()[0]
		resize := func(ctx SpecContext, size uint8) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Text.NewWriter(tx).Apply(ctx, title.Key, text.NewSetAction(
					text.SetPayload{Path: []string{"size"}, Value: size},
				))
			})).To(Succeed())
		}
		resize(ctx, 40)
		DeferCleanup(func(ctx SpecContext) { resize(ctx, title.Size) })
		res := MustSucceed(apiSvc.RetrieveBuiltins(ctx, struct{}{}))
		Expect(res.TextStyles).To(Equal(text.Builtins()))
		Expect(res.TextStyles[0].Size).To(BeEquivalentTo(27))
	})
})
