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
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	fhttp "github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/link/conn"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Connect", func() {
	const path = "/connect"
	var (
		address string
		visitor user.Key
		key     apikey.APIKey
		session auth.Session
		token   string
		errs    = errors.NewCodec(auth.ErrorProvider(), validate.ErrorProvider())
	)
	BeforeEach(func(ctx SpecContext) {
		router := MustSucceed(fhttp.NewRouter(fhttp.RouterConfig{Errors: errs}))
		route := router.NewRawServer("GET " + path)
		route.Use(apiauth.Middleware(svc.Auth))
		route.BindHandler(apiSvc.Connect)
		StartRun(router.Run)
		srv := httptest.NewServer(router)
		DeferCleanup(srv.Close)
		address = strings.TrimPrefix(srv.URL, "http://")

		visitor = uuid.New()
		var secret string
		Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			if err = gorp.WrapWriter[user.Key, *user.User](tx).Set(
				ctx, &user.User{Key: visitor, Name: "Core A"},
			); err != nil {
				return err
			}
			key, secret, err = svc.APIKey.NewWriter(tx).Create(
				ctx, user.ResourceID(visitor), "link", apikey.Expiry{},
			)
			return err
		})).To(Succeed())
		session, token = MustSucceed2(svc.Auth.LogIn(
			ctx,
			auth.Proof{Variant: auth.APIKeyProof{
				APIKeyCredentials: auth.APIKeyCredentials{Key: secret},
			}},
			&auth.Scope{Name: "Core A"},
		))
	})
	dial := func(ctx SpecContext, token string) (*conn.Conn, error) {
		return conn.Dial(ctx, conn.DialConfig{
			Address: address,
			URL:     path,
			Header:  http.Header{"Authorization": {"Bearer " + token}},
			Errors:  errs,
		})
	}
	// connect returns a connection and a channel that gets why it ended.
	connect := func(ctx SpecContext) (*conn.Conn, <-chan error) {
		GinkgoHelper()
		c := DeferClose(MustSucceed(dial(ctx, token)))
		ended := make(chan error, 1)
		go func() {
			_, err := c.Read(make([]byte, 1))
			ended <- err
		}()
		Consistently(ended).ShouldNot(Receive())
		return c, ended
	}

	It("Should refuse a caller without a login", func(ctx SpecContext) {
		Expect(dial(ctx, "sys_unknown")).Error().To(MatchError(auth.ErrInvalidToken))
	})

	It("Should refuse a second Core that logs in as the same user",
		func(ctx SpecContext) {
			first, ended := connect(ctx)
			Expect(dial(ctx, token)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("another Core is connected as this user")),
			))
			Consistently(ended).ShouldNot(Receive())

			By("Letting it in once the first connection ends")
			Expect(first.Close()).To(Succeed())
			Eventually(func() error {
				c, err := dial(ctx, token)
				if err != nil {
					return err
				}
				return c.Close()
			}).Should(Succeed())
		})

	It("Should keep the session of a quiet link active", func(ctx SpecContext) {
		_, ended := connect(ctx)
		before := telem.Now()
		Expect(svc.Auth.Sweep(ctx)).To(Succeed())
		var stored auth.Session
		Expect(svc.Auth.NewRetrieve().
			Where(auth.MatchKeys(session.Key)).
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		Expect(stored.LastActive).To(BeNumerically(">=", before))
		Consistently(ended).ShouldNot(Receive())
	})

	DescribeTable("Should end the link when its login ends",
		func(ctx SpecContext, end func(SpecContext, gorp.Tx) error) {
			_, ended := connect(ctx)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return end(ctx, tx)
			})).To(Succeed())
			Eventually(ended).Should(Receive())
			Expect(dial(ctx, token)).Error().To(MatchError(auth.ErrInvalidToken))
		},
		Entry("a key that is deleted", func(ctx SpecContext, tx gorp.Tx) error {
			if err := svc.APIKey.NewWriter(tx).Delete(ctx, key.Key); err != nil {
				return err
			}
			return svc.Auth.NewWriter(tx).RevokeCredential(ctx, key.Key)
		}),
		Entry("a user that is deleted", func(ctx SpecContext, tx gorp.Tx) error {
			return svc.User.NewWriter(tx).Delete(ctx, visitor)
		}),
		Entry("a logout", func(ctx SpecContext, tx gorp.Tx) error {
			return svc.Auth.NewWriter(tx).Delete(ctx, session.Key)
		}),
	)
})
