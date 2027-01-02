// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"context"
	"maps"
	"slices"
	"uuid"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/api/idempotency"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/policy"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/testutil"
)

// NewBinder opens a bind.Service that checks access through the task holders and RBAC
// of svc, the held tables of the API, and the mirror tables of channels, Git,
// sessions, and replication.
func NewBinder(db *gorp.DB, svc *service.Layer) *bind.Service {
	ginkgo.GinkgoHelper()
	return testutil.MustSucceed(bind.NewService(bind.ServiceConfig{
		IdempotencySecret: svc.IdempotencySecret,
		Holders:           svc.TaskHolders,
		DB:                db,
		RBAC:              svc.RBAC,
		Held:              apiauth.HeldTables(),
		Mirrors: slices.Concat(
			channel.MirrorTables(),
			git.MirrorTables(),
			apiauth.MirrorTables(),
			replication.MirrorTables(),
			policy.MirrorTables(),
		),
	}))
}

// handlerServer is a server that keeps the handler bound to it.
type handlerServer[RQ, RS freighter.Payload] struct {
	freighter.Reporter
	freighter.MiddlewareCollector
	handler freighter.UnaryHandler[RQ, RS]
}

func (s *handlerServer[RQ, RS]) BindHandler(h freighter.UnaryHandler[RQ, RS]) {
	s.handler = h
}

// BindCreate binds create and replay with bind.Create and returns the bound handler.
func BindCreate[RQ freighter.Payload, RS interface {
	freighter.Payload
	bind.Returns
}, K gorp.Key](
	binder *bind.Service,
	create func(context.Context, gorp.Tx, RQ) (RS, error),
	replay bind.Replay[RS, K],
) freighter.UnaryHandler[RQ, RS] {
	s := &handlerServer[RQ, RS]{}
	bind.Create(binder, s, create, replay)
	return s.handler
}

// KeyedCtx returns ctx with key as the idempotency key of the request, quoted as
// clients send it.
func KeyedCtx(ctx freighter.Context, key string) freighter.Context {
	params := make(freighter.Params, len(ctx.Params)+1)
	maps.Copy(params, ctx.Params)
	params[idempotency.Header] = `"` + key + `"`
	ctx.Params = params
	return ctx
}

// ReplayCreate sends the request that req builds through create twice as u, under one
// idempotency key, and returns both responses. It expects an empty request under the
// same key to fail with idempotency.ErrMismatch.
func ReplayCreate[RQ, RS freighter.Payload](
	ctx context.Context,
	u user.User,
	create freighter.UnaryHandler[RQ, RS],
	req func() RQ,
) (first, replayed RS) {
	ginkgo.GinkgoHelper()
	idemKey := uuid.New().String()
	keyed := func() freighter.Context { return KeyedCtx(AuthedCtx(ctx, u), idemKey) }
	first = testutil.MustSucceed(create(keyed(), req()))
	replayed = testutil.MustSucceed(create(keyed(), req()))
	var empty RQ
	gomega.Expect(create(keyed(), empty)).Error().
		To(gomega.MatchError(idempotency.ErrMismatch))
	return first, replayed
}

// ItFailsMissingReplay adds the spec that a replay of a record whose entries no longer
// exist fails with query.ErrNotFound. It reads db and svc in the spec, so the suite
// setup can assign them later.
func ItFailsMissingReplay[
	RS freighter.Payload,
	S interface {
		Replay() bind.Replay[RS, uuid.UUID]
	},
](db **gorp.DB, svc *S) {
	ginkgo.GinkgoHelper()
	ginkgo.It(
		"Should fail a replay of a record that no longer exists",
		func(ctx ginkgo.SpecContext) {
			tx := testutil.DeferClose((*db).OpenTx())
			gomega.Expect((*svc).Replay().Retrieve(
				ctx,
				tx,
				gorp.IdempotencyRecord[uuid.UUID]{Keys: []uuid.UUID{uuid.New()}},
			)).Error().To(gomega.MatchError(query.ErrNotFound))
		},
	)
}

// ItFailsStaleReplay adds the specs that a retry under one idempotency key fails once
// its record is gone or its request changed. send creates a record named name under
// the key of the spec, and remove deletes the record of res.
func ItFailsStaleReplay[RS any](
	send func(ctx context.Context, name string) (RS, error),
	remove func(ctx context.Context, res RS),
) {
	ginkgo.GinkgoHelper()
	ginkgo.It("Should return a not found error for a deleted record", func(
		ctx ginkgo.SpecContext,
	) {
		name := uuid.New().String()
		remove(ctx, testutil.MustSucceed(send(ctx, name)))
		gomega.Expect(send(ctx, name)).Error().To(gomega.MatchError(query.ErrNotFound))
	})
	ginkgo.It("Should return a mismatch for another request", func(
		ctx ginkgo.SpecContext,
	) {
		testutil.MustSucceed(send(ctx, uuid.New().String()))
		gomega.Expect(send(ctx, "other")).Error().
			To(gomega.MatchError(idempotency.ErrMismatch))
	})
}
