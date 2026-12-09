// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package connectivity_test

import (
	"encoding/json"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/api/connectivity"
	"github.com/synnaxlabs/synnax/pkg/service/license"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/kv"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Check", func() {
	var (
		db     kv.DB
		signer svctestutil.Signer
	)
	BeforeEach(func() {
		db = DeferClose(memkv.New())
		signer = svctestutil.NewSigner()
	})
	openLicense := func(
		ctx SpecContext,
		cfgs ...license.ServiceConfig,
	) *license.Service {
		GinkgoHelper()
		return MustOpen(license.OpenService(ctx, append(
			[]license.ServiceConfig{{DB: db, Anchors: signer.Anchors}},
			cfgs...,
		)...))
	}
	routes := []bind.Route{
		{Path: "/label/create", Keyed: true},
		{Path: "/label/retrieve"},
	}
	check := func(ctx SpecContext, lic *license.Service) connectivity.CheckResponse {
		GinkgoHelper()
		svc := MustSucceed(connectivity.NewService(connectivity.ServiceConfig{
			Identity:   node.Identity,
			License:    lic,
			Replayable: func() []bind.Route { return routes },
		}))
		return MustSucceed(svc.Check(ctx, struct{}{}))
	}

	It("Should describe the Core", func(ctx SpecContext) {
		res := check(ctx, openLicense(ctx))
		Expect(res.ClusterKey).To(Equal(node.Identity.Key.String()))
		Expect(res.NodeKey).To(Equal(node.Identity.HostKey))
		Expect(res.NodeVersion).To(Equal(version.Get()))
	})

	It(
		"Should list the routes that a client can safely send again",
		func(ctx SpecContext) {
			Expect(check(ctx, openLicense(ctx)).ReplayableRoutes).To(Equal(routes))
		},
	)

	It("Should encode the routes for a client", func(ctx SpecContext) {
		b := MustSucceed(json.Marshal(check(ctx, openLicense(ctx))))
		Expect(string(b)).To(ContainSubstring(
			`"replayable_routes":[{"path":"/label/create","keyed":true},` +
				`{"path":"/label/retrieve","keyed":false}]`,
		))
	})

	It("Should report a missing license", func(ctx SpecContext) {
		Expect(check(ctx, openLicense(ctx)).License).To(Equal(license.StateMissing))
	})

	It("Should report an active license", func(ctx SpecContext) {
		lic := openLicense(ctx, license.ServiceConfig{
			Key: signer.Sign(svctestutil.NewLicense()),
		})
		Expect(check(ctx, lic).License).To(Equal(license.StateOk))
	})

	It("Should report an expired license", func(ctx SpecContext) {
		lic := openLicense(ctx, license.ServiceConfig{
			Key: signer.Sign(svctestutil.NewLicense()),
		})
		Expect(lic.Close()).To(Succeed())
		later := time.Now().AddDate(60, 0, 0)
		lic = openLicense(ctx, license.ServiceConfig{
			Now: func() time.Time { return later },
		})
		Expect(check(ctx, lic).License).To(Equal(license.StateExpired))
	})
})
