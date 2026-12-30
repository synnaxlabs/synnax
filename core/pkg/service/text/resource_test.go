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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	"github.com/synnaxlabs/x/search"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Resources", func() {
	var (
		db  *gorp.DB
		svc *text.Service
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		svc = MustOpen(text.OpenService(ctx, text.ServiceConfig{DB: db}))
	})
	create := func(ctx SpecContext, name string) resource.Resource {
		GinkgoHelper()
		s := text.Style{Name: name, Size: 16, Weight: 600}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return createOne(ctx, svc.NewWriter(tx), &s)
		})).To(Succeed())
		return resource.Resource{ID: text.ResourceID(s.Key), Name: name}
	}

	It("Should name each text style by its name", func(ctx SpecContext) {
		r := create(ctx, "Banner")
		Expect(svc.Resources().Retrieve(ctx, db, []resource.ID{r.ID})).
			To(Equal([]resource.Resource{r}))
	})

	It("Should return a validation error for a malformed key", func(ctx SpecContext) {
		Expect(svc.Resources().Retrieve(
			ctx,
			db,
			[]resource.ID{{Type: resource.TypeTextStyle, Key: "banner"}},
		)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(`invalid text_style key "banner"`)),
		))
	})

	It("Should leave out an ID that names no text style", func(ctx SpecContext) {
		r := create(ctx, "Banner")
		missing := text.ResourceID(uuid.New())
		Expect(svc.Resources().Retrieve(ctx, db, []resource.ID{missing, r.ID})).
			To(Equal([]resource.Resource{r}))
	})

	It("Should list each text style by its name", func(ctx SpecContext) {
		r := create(ctx, "Banner")
		Expect(svc.Resources().List(ctx, db, 100, nil)).To(ContainElement(r))
	})

	It("Should search text styles by name, closest first", func(ctx SpecContext) {
		a := create(ctx, "Banner small")
		b := create(ctx, "Banner")
		q := search.Query[resource.ID]{Term: "banner"}
		Expect(MustSucceed(svc.Resources().Search(ctx, db, q)).Keys).
			To(Equal([]resource.ID{b.ID, a.ID}))
		q.Limit = 1
		Expect(MustSucceed(svc.Resources().Search(ctx, db, q)).Keys).
			To(Equal([]resource.ID{b.ID}))
	})
})
