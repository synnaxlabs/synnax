// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/api/idempotency"
	apilabel "github.com/synnaxlabs/synnax/pkg/api/label"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	. "github.com/synnaxlabs/x/testutil"
)

type labelsRequest struct {
	Labels []label.Label `json:"labels"`
}

type labelsResponse struct {
	Labels []label.Label `json:"labels"`
}

func (r labelsResponse) Returned() []resource.ID {
	return lo.Map(r.Labels, func(l label.Label, _ int) resource.ID {
		return label.ResourceID(l.Key)
	})
}

func bindLabelCreate(
	binder *bind.Service,
	svc *service.Layer,
) freighter.UnaryHandler[labelsRequest, labelsResponse] {
	return BindCreate(
		binder,
		func(
			ctx context.Context,
			tx gorp.Tx,
			req labelsRequest,
		) (labelsResponse, error) {
			err := svc.Label.NewWriter(tx).CreateMany(ctx, &req.Labels)
			return labelsResponse(req), err
		},
		bind.Replay[labelsResponse, label.Key]{
			Index: svc.Label.Idempotency(),
			Keys: func(res labelsResponse) []label.Key {
				return lo.Map(res.Labels, func(l label.Label, _ int) label.Key {
					return l.Key
				})
			},
			Retrieve: func(
				ctx context.Context,
				tx gorp.Tx,
				rec gorp.IdempotencyRecord[label.Key],
			) (labelsResponse, error) {
				var res labelsResponse
				err := svc.Label.NewRetrieve().
					Where(label.MatchKeys(rec.Keys...)).
					Entries(&res.Labels).
					Exec(ctx, tx)
				return res, err
			},
		},
	)
}

func newLabelsRequest() labelsRequest {
	return labelsRequest{Labels: []label.Label{{
		Name:  "Bound",
		Color: color.Ref{Variant: color.FixedRef{}},
	}}}
}

var _ = Describe("BindCreate", func() {
	var (
		create freighter.UnaryHandler[labelsRequest, labelsResponse]
		u      user.User
	)
	BeforeEach(func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		svc := layer.Start(ctx, node)
		create = bindLabelCreate(NewBinder(node.DB, svc), svc)
		u = CreateUser(ctx, node.DB, svc)
		Grant(
			ctx,
			node.DB,
			svc,
			u,
			[]access.Action{access.ActionCreate, access.ActionRetrieve},
			resource.ID{Type: resource.TypeLabel},
		)
	})

	It("Should replay a create that carries the same key", func(ctx SpecContext) {
		send := func() labelsResponse {
			GinkgoHelper()
			return MustSucceed(create(
				KeyedCtx(AuthedCtx(ctx, u), "key"),
				newLabelsRequest(),
			))
		}
		first := send()
		Expect(send().Labels).To(Equal(first.Labels))
	})

	Describe("ReplayCreate", func() {
		It("Should return the same labels from the create and its replay", func(
			ctx SpecContext,
		) {
			first, replayed := ReplayCreate(ctx, u, create, newLabelsRequest)
			Expect(first.Labels).To(HaveLen(1))
			Expect(replayed.Labels).To(Equal(first.Labels))
		})
	})
})

var _ = Describe("KeyedCtx", func() {
	It("Should set the quoted key and leave the params of ctx as they were", func(
		ctx SpecContext,
	) {
		params := freighter.Params{"other": "value"}
		base := freighter.Context{Context: ctx, Params: params}
		keyed := KeyedCtx(base, "key")
		Expect(keyed.Params).To(HaveKeyWithValue(
			idempotency.Header,
			`"key"`,
		))
		Expect(keyed.Params).To(HaveKeyWithValue("other", "value"))
		Expect(params).ToNot(HaveKey(idempotency.Header))
	})
})

var _ = Describe("ItFailsMissingReplay", func() {
	var (
		db     *gorp.DB
		apiSvc *apilabel.Service
	)
	BeforeEach(func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		db = node.DB
		svc := layer.Start(ctx, node)
		apiSvc = MustSucceed(apilabel.NewService(apilabel.ServiceConfig{
			Label: svc.Label,
		}))
	})
	ItFailsMissingReplay(&db, &apiSvc)
})

var _ = Describe("ItFailsStaleReplay", func() {
	var (
		db     *gorp.DB
		svc    *service.Layer
		create freighter.UnaryHandler[labelsRequest, labelsResponse]
		u      user.User
		key    string
	)
	BeforeEach(func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		db = node.DB
		svc = layer.Start(ctx, node)
		create = bindLabelCreate(NewBinder(db, svc), svc)
		u = CreateUser(ctx, db, svc)
		Grant(
			ctx,
			db,
			svc,
			u,
			[]access.Action{access.ActionCreate, access.ActionRetrieve},
			resource.ID{Type: resource.TypeLabel},
		)
		key = uuid.New().String()
	})
	ItFailsStaleReplay(
		func(ctx context.Context, name string) (labelsResponse, error) {
			return create(KeyedCtx(AuthedCtx(ctx, u), key), labelsRequest{
				Labels: []label.Label{{
					Name:  name,
					Color: color.Ref{Variant: color.FixedRef{}},
				}},
			})
		},
		func(ctx context.Context, res labelsResponse) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Label.NewWriter(tx).Delete(ctx, res.Labels[0].Key)
			})).To(Succeed())
		},
	)
})
