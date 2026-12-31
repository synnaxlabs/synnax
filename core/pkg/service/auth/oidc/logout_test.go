// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package oidc_test

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc/testutil"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

var _ = Describe("LogOut", func() {
	var (
		svc   *oidc.Service
		logs  *observer.ObservedLogs
		sub   string
		link  oidc.LinkKey
		ended []oidc.LinkKey
	)
	open := func(ctx SpecContext, issuer string) *oidc.Service {
		GinkgoHelper()
		var core zapcore.Core
		core, logs = observer.New(zap.InfoLevel)
		cfg := oidc.ServiceConfig{
			Instrumentation: alamos.New("oidc", alamos.WithLogger(
				MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
					ZapLogger: zap.New(core),
				})),
			)),
			DB: DeferClose(gorp.Wrap(memkv.New())),
			Providers: []oidc.Provider{{
				Name:                "idp",
				Issuer:              issuer,
				ClientID:            testutil.ClientID,
				UserCreationEnabled: true,
			}},
		}
		cfg.User, cfg.NewUserRole = openUsers(ctx, cfg.DB)
		return run(MustOpen(oidc.OpenService(ctx, cfg)))
	}
	end := func(_ gorp.Tx, key oidc.LinkKey) error {
		ended = append(ended, key)
		return nil
	}
	refused := MatchError(validate.ErrValidation)
	BeforeEach(func(ctx SpecContext) {
		ended = nil
		svc = open(ctx, provider.Issuer())
		sub = uuid.New().String()
		link = MustSucceed(logIn(svc, ctx, "idp", sub)).Credential
	})

	It("Should end the sessions of the account", func(ctx SpecContext) {
		Expect(svc.LogOut(ctx, provider.LogoutToken(sub, nil), end)).To(Succeed())
		Expect(ended).To(Equal([]oidc.LinkKey{link}))
	})
	It("Should accept a list of audiences", func(ctx SpecContext) {
		token := provider.LogoutToken(sub, map[string]any{
			"aud": []string{"other", testutil.ClientID},
		})
		Expect(svc.LogOut(ctx, token, end)).To(Succeed())
		Expect(ended).To(HaveLen(1))
	})
	It("Should end nothing for an account with no link", func(ctx SpecContext) {
		token := provider.LogoutToken(uuid.New().String(), nil)
		Expect(svc.LogOut(ctx, token, end)).To(Succeed())
		Expect(ended).To(BeEmpty())
	})
	It("Should end nothing for a token that was used before", func(ctx SpecContext) {
		token := provider.LogoutToken(sub, nil)
		Expect(svc.LogOut(ctx, token, end)).To(Succeed())
		Expect(svc.LogOut(ctx, token, end)).To(refused)
		Expect(ended).To(HaveLen(1))
	})
	It("Should accept a token again after the logout failed", func(ctx SpecContext) {
		token := provider.LogoutToken(sub, nil)
		failure := errors.New("disk full")
		Expect(svc.LogOut(ctx, token, func(gorp.Tx, oidc.LinkKey) error {
			return failure
		})).To(MatchError(failure))
		Expect(logs.FilterLevelExact(zap.WarnLevel).All()).To(ConsistOf(
			HaveField("ContextMap()", HaveKeyWithValue("error", "disk full")),
		))
		Expect(svc.LogOut(ctx, token, end)).To(Succeed())
		Expect(ended).To(HaveLen(1))
	})
	DescribeTable("Should refuse a token with a wrong claim",
		func(ctx SpecContext, changes map[string]any) {
			token := provider.LogoutToken(sub, changes)
			Expect(svc.LogOut(ctx, token, end)).To(refused)
			Expect(ended).To(BeEmpty())
			entries := logs.FilterLevelExact(zap.WarnLevel).All()
			Expect(entries).To(HaveLen(1))
			Expect(fmt.Sprint(entries[0].ContextMap())).To(And(
				ContainSubstring("invalid logout token: "),
				Not(ContainSubstring(token)),
			))
		},
		Entry("another issuer", map[string]any{"iss": "https://sso.example.com"}),
		Entry("no issuer", map[string]any{"iss": nil}),
		Entry("another audience", map[string]any{"aud": "other"}),
		Entry("no audience", map[string]any{"aud": nil}),
		Entry("an audience that is a number", map[string]any{"aud": 1}),
		Entry("no expiry", map[string]any{"exp": nil}),
		Entry("an expiry in the past", map[string]any{
			"exp": time.Now().Add(-time.Hour).Unix(),
		}),
		Entry("no issue time", map[string]any{"iat": nil}),
		Entry("an old issue time", map[string]any{
			"iat": time.Now().Add(-time.Hour).Unix(),
		}),
		Entry("an issue time in the future", map[string]any{
			"iat": time.Now().Add(time.Hour).Unix(),
			"exp": time.Now().Add(2 * time.Hour).Unix(),
		}),
		Entry("no token ID", map[string]any{"jti": nil}),
		Entry("no subject", map[string]any{"sub": nil}),
		Entry("only a session ID", map[string]any{"sub": nil, "sid": "session"}),
		Entry("no events", map[string]any{"events": nil}),
		Entry("another event", map[string]any{
			"events": map[string]any{"other": map[string]any{}},
		}),
		Entry("an event that is not an object", map[string]any{
			"events": map[string]any{testutil.LogoutEvent: "yes"},
		}),
		Entry("a nonce", map[string]any{"nonce": "n"}),
	)
	DescribeTable("Should refuse a token that is not a JWT",
		func(ctx SpecContext, token string) {
			Expect(svc.LogOut(ctx, token, end)).To(refused)
		},
		Entry("empty", ""),
		Entry("two parts", "a.b"),
		Entry("claims that are not base64", "a.!.c"),
		Entry("claims that are not JSON", "a.YQ.c"),
	)
	It("Should refuse a token with the signature of another key", func(
		ctx SpecContext,
	) {
		other := testutil.NewProvider()
		DeferCleanup(other.Close)
		token := other.LogoutToken(sub, map[string]any{"iss": provider.Issuer()})
		Expect(svc.LogOut(ctx, token, end)).To(refused)
		Expect(ended).To(BeEmpty())
	})
	It("Should read the keys of the provider once for many forged tokens", func(
		ctx SpecContext,
	) {
		own, forger := testutil.NewProvider(), testutil.NewProvider()
		DeferCleanup(own.Close)
		DeferCleanup(forger.Close)
		flooded := open(ctx, own.Issuer())
		for range 5 {
			forged := forger.LogoutToken(sub, map[string]any{"iss": own.Issuer()})
			Expect(flooded.LogOut(ctx, forged, end)).To(refused)
		}
		Expect(own.KeyReads()).To(Equal(int64(1)))
		Expect(flooded.LogOut(ctx, own.LogoutToken(sub, nil), end)).To(Succeed())
	})
	It("Should refuse a token with no signature", func(ctx SpecContext) {
		parts := strings.Split(provider.LogoutToken(sub, nil), ".")
		header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none"}`))
		Expect(svc.LogOut(ctx, header+"."+parts[1]+".", end)).To(refused)
		Expect(ended).To(BeEmpty())
	})
	It("Should send no request for a token of another issuer", func(ctx SpecContext) {
		var requests atomic.Int64
		down := httptest.NewServer(http.HandlerFunc(
			func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				w.WriteHeader(http.StatusServiceUnavailable)
			},
		))
		DeferCleanup(down.Close)
		unreached := open(ctx, down.URL)
		own := provider.LogoutToken(sub, map[string]any{"iss": down.URL})
		Expect(unreached.LogOut(ctx, own, end)).To(MatchError(ContainSubstring("503")))
		before := requests.Load()
		Expect(unreached.LogOut(ctx, provider.LogoutToken(sub, nil), end)).To(refused)
		Expect(requests.Load()).To(Equal(before))
	})
	It("Should return when the caller cancels", func(ctx SpecContext) {
		release := make(chan struct{})
		slow := httptest.NewServer(http.HandlerFunc(
			func(http.ResponseWriter, *http.Request) { <-release },
		))
		DeferCleanup(func() {
			close(release)
			slow.Close()
		})
		waiting := open(ctx, slow.URL)
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		token := provider.LogoutToken(sub, map[string]any{"iss": slow.URL})
		Expect(waiting.LogOut(canceled, token, end)).
			To(MatchError(context.Canceled))
		Expect(ended).To(BeEmpty())
	})
})
