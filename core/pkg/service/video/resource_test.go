// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package video_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/video"
	"github.com/synnaxlabs/x/search"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Resources", func() {
	It("Should name each video view by its name", func(ctx SpecContext) {
		tx := DeferClose(db.OpenTx())
		v := video.Video{Project: &proj.Key, Name: "resource-video"}
		Expect(svc.NewWriter(tx).Create(ctx, &v)).To(Succeed())
		Expect(svc.Resources().Retrieve(ctx, tx, []resource.ID{v.ResourceID()})).
			To(Equal([]resource.Resource{{ID: v.ResourceID(), Name: v.Name}}))
	})

	It("Should return a validation error for a malformed key", func(ctx SpecContext) {
		Expect(svc.Resources().Retrieve(
			ctx,
			db,
			[]resource.ID{{Type: resource.TypeVideo, Key: "pump"}},
		)).Error().To(And(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(`invalid video key "pump"`)),
		))
	})

	It("Should leave out an ID that names no video view", func(ctx SpecContext) {
		tx := DeferClose(db.OpenTx())
		v := video.Video{Project: &proj.Key, Name: "listed-video"}
		Expect(svc.NewWriter(tx).Create(ctx, &v)).To(Succeed())
		missing := resource.ID{Type: resource.TypeVideo, Key: uuid.New().String()}
		Expect(svc.Resources().Retrieve(
			ctx,
			tx,
			[]resource.ID{missing, v.ResourceID()},
		)).To(Equal([]resource.Resource{{ID: v.ResourceID(), Name: v.Name}}))
	})

	It("Should list each video view by its name", func(ctx SpecContext) {
		tx := DeferClose(db.OpenTx())
		v := video.Video{Project: &proj.Key, Name: "listed-video"}
		Expect(svc.NewWriter(tx).Create(ctx, &v)).To(Succeed())
		Expect(svc.Resources().List(ctx, tx, 10000, nil)).To(ContainElement(
			resource.Resource{ID: v.ResourceID(), Name: v.Name},
		))
	})
})

var _ = Describe("Search", func() {
	var tx gorp.Tx
	BeforeEach(func() { tx = DeferClose(db.OpenTx()) })
	create := func(ctx SpecContext, name string) resource.ID {
		GinkgoHelper()
		v := video.Video{Project: &proj.Key, Name: name}
		Expect(svc.NewWriter(tx).Create(ctx, &v)).To(Succeed())
		return video.ResourceID(v.Key)
	}

	It(
		"Should return the matching video views, closest match first",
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

	It(
		"Should not match a staged video view outside its transaction",
		func(ctx SpecContext) {
			create(ctx, "injector")
			q := search.Query[resource.ID]{Term: "injector"}
			Expect(MustSucceed(svc.Resources().Search(ctx, db, q)).Keys).To(BeEmpty())
		},
	)
})
