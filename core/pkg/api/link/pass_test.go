// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package link_test

import (
	"net/http"
	"net/http/httptest"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	fhttp "github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/errors"
	httptestutil "github.com/synnaxlabs/x/http/testutil"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Pass", func() {
	var (
		address string
		alice   user.User
		// session is the login of Alice, with token.
		session auth.Session
		token   string
		errs    = errors.NewCodec(
			auth.ErrorProvider(),
			validate.ErrorProvider(),
			query.ErrorProvider(),
			link.ErrorProvider(),
		)
	)
	BeforeEach(func(ctx SpecContext) {
		router := MustSucceed(fhttp.NewRouter(fhttp.RouterConfig{Errors: errs}))
		route := router.NewRawServer("/api/v1/link/{key}/{path...}")
		route.Use(apiauth.Middleware(svc.Auth))
		route.BindHandler(apiSvc.Pass)
		StartRun(router.Run)
		srv := httptest.NewServer(router)
		DeferCleanup(srv.Close)
		address = srv.URL + "/api/v1/link/"
		alice = apitestutil.CreateUser(ctx, db, svc)
		var secret string
		Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			_, secret, err = svc.APIKey.NewWriter(tx).Create(
				ctx, alice.ResourceID(), "key", apikey.Expiry{},
			)
			return err
		})).To(Succeed())
		session, token = MustSucceed2(svc.Auth.LogIn(
			ctx,
			auth.Proof{Variant: auth.APIKeyProof{
				APIKeyCredentials: auth.APIKeyCredentials{Key: secret},
			}},
			nil,
		))
	})
	refusal := func(ctx SpecContext, token, path string) error {
		GinkgoHelper()
		req := MustSucceed(http.NewRequestWithContext(
			ctx, http.MethodPost, address+path, http.NoBody,
		))
		req.Header.Set("Authorization", "Bearer "+token)
		res := MustSucceed(httptestutil.Send(http.DefaultTransport.RoundTrip, req))
		Expect(res.StatusCode).To(Equal(http.StatusBadRequest))
		var payload errors.Payload
		Expect(json.Codec.Decode(res.Body, &payload)).To(Succeed())
		return errs.Decode(payload)
	}
	createLink := func(ctx SpecContext) link.Key {
		GinkgoHelper()
		l := link.Link{
			Name:   uuid.New().String(),
			Route:  link.Route{Variant: link.AnswerRoute{User: alice.Key}},
			Secret: apiKey,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Link.NewWriter(tx).Create(ctx, &l)
		})).To(Succeed())
		return l.Key
	}

	It("Should refuse a caller without a login", func(ctx SpecContext) {
		Expect(refusal(ctx, "sys_unknown", createLink(ctx).String()+"/channel/create")).
			To(MatchError(auth.ErrInvalidToken))
	})

	It("Should refuse a person who cannot retrieve the link", func(ctx SpecContext) {
		Expect(refusal(ctx, token, createLink(ctx).String()+"/channel/create")).
			To(MatchError(access.ErrDenied))
	})

	It("Should pass a call of a person who can retrieve the link",
		func(ctx SpecContext) {
			key := createLink(ctx)
			apitestutil.GrantRetrieve(ctx, db, svc, alice, link.ResourceID(key))
			Expect(refusal(ctx, token, key.String()+"/channel/create")).
				To(MatchError(link.ErrDown))
		})

	It("Should pass no call of a person who logged out", func(ctx SpecContext) {
		key := createLink(ctx)
		apitestutil.GrantRetrieve(ctx, db, svc, alice, link.ResourceID(key))
		path := key.String() + "/channel/create"
		Expect(refusal(ctx, token, path)).To(MatchError(link.ErrDown))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Auth.NewWriter(tx).Delete(ctx, session.Key)
		})).To(Succeed())
		Expect(refusal(ctx, token, path)).To(SatisfyAll(
			MatchError(auth.ErrInvalidToken), Not(MatchError(link.ErrDown)),
		))
	})

	It("Should keep the path escaped", func(ctx SpecContext) {
		key := createLink(ctx)
		apitestutil.GrantRetrieve(ctx, db, svc, alice, link.ResourceID(key))
		Expect(refusal(ctx, token, key.String()+"/a/..%2F..%2Fname")).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("dot segments")),
		))
	})

	It("Should refuse a key that is not a UUID", func(ctx SpecContext) {
		Expect(refusal(ctx, token, "core_a/channel/create")).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("must be the key of a link")),
		))
	})
})
