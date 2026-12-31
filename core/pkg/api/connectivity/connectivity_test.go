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
	"io"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/api/connectivity"
	"github.com/synnaxlabs/synnax/pkg/service/core"
	"github.com/synnaxlabs/synnax/pkg/service/license"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

// failingDB is a database whose reads of one key fail.
type failingDB struct{ kv.DB }

var errRead = errors.New("the disk is gone")

func (*failingDB) Get([]byte, ...any) ([]byte, io.Closer, error) {
	return nil, nil, errRead
}

var _ = Describe("Check", func() {
	var (
		db      kv.DB
		gorpDB  *gorp.DB
		coreSvc *core.Service
		signer  svctestutil.Signer
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(memkv.New())
		gorpDB = DeferClose(gorp.Wrap(memkv.New()))
		coreSvc = MustOpen(core.OpenService(ctx, core.ServiceConfig{
			DB:      gorpDB,
			Storage: node.Storage,
			Key:     node.Identity.Key,
		}))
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
	large := []bind.LargeRoute{{Path: "/table/dispatch", SizeLimit: 32}}
	newService := func(lic *license.Service, routes []bind.Route) *connectivity.Service {
		GinkgoHelper()
		return MustSucceed(connectivity.NewService(connectivity.ServiceConfig{
			DB:         gorpDB,
			Identity:   node.Identity,
			Core:       coreSvc,
			License:    lic,
			Replayable: func() []bind.Route { return routes },
			Large:      func() []bind.LargeRoute { return large },
		}))
	}
	check := func(ctx SpecContext, lic *license.Service) connectivity.CheckResponse {
		GinkgoHelper()
		return MustSucceed(
			newService(lic, routes).Check(ctx, connectivity.CheckRequest{}),
		)
	}

	It("Should describe the Core", func(ctx SpecContext) {
		res := check(ctx, openLicense(ctx))
		Expect(res.ClusterKey).To(Equal(node.Identity.Key.String()))
		Expect(res.NodeKey).To(Equal(node.Identity.HostKey))
		Expect(res.NodeVersion).To(Equal(version.Get()))
		Expect(res.StoreKey).To(Equal(coreSvc.StoreKey()))
	})

	It("Should leave out the name of a Core that nobody named", func(ctx SpecContext) {
		encoded := MustSucceed(json.Marshal(check(ctx, openLicense(ctx))))
		var fields map[string]any
		Expect(json.Unmarshal(encoded, &fields)).To(Succeed())
		Expect(fields).ToNot(HaveKey("name"))
	})

	It("Should return the last name that the Core was given", func(ctx SpecContext) {
		svc := newService(openLicense(ctx), routes)
		for _, name := range []string{"Core A", "Core B"} {
			Expect(gorpDB.WithTx(ctx, func(tx gorp.Tx) error {
				return coreSvc.NewWriter(tx).Rename(ctx, name)
			})).To(Succeed())
			Expect(svc.Check(ctx, connectivity.CheckRequest{})).
				To(HaveField("Name", name))
		}
	})

	It("Should answer with no name when it cannot be read", func(ctx SpecContext) {
		store := &failingDB{DB: db}
		zapCore, logs := observer.New(zap.WarnLevel)
		logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
			ZapLogger: zap.New(zapCore),
		}))
		svc := MustSucceed(connectivity.NewService(connectivity.ServiceConfig{
			DB:              gorp.Wrap(store),
			Identity:        node.Identity,
			Core:            coreSvc,
			License:         openLicense(ctx),
			Replayable:      func() []bind.Route { return routes },
			Large:           func() []bind.LargeRoute { return large },
			Instrumentation: alamos.New("connectivity", alamos.WithLogger(logger)),
		}))
		res := MustSucceed(svc.Check(ctx, connectivity.CheckRequest{}))
		Expect(res.ClusterKey).To(Equal(node.Identity.Key.String()))
		Expect(res.Name).To(BeEmpty())
		Expect(logs.All()).To(ConsistOf(HaveField("Context", ContainElement(
			zap.Error(errRead),
		))))
	})

	It(
		"Should list the routes and their hash for a client that sends no hash",
		func(ctx SpecContext) {
			res := check(ctx, openLicense(ctx))
			Expect(res.ReplayableRoutes).To(Equal(routes))
			Expect(res.LargeRoutes).To(Equal(large))
			Expect(res.ReplayableHash).To(HaveLen(16))
		},
	)

	It("Should leave out the routes for a client that holds the hash", func(
		ctx SpecContext,
	) {
		svc := newService(openLicense(ctx), routes)
		first := MustSucceed(svc.Check(ctx, connectivity.CheckRequest{}))
		res := MustSucceed(svc.Check(ctx, connectivity.CheckRequest{
			ReplayableHash: first.ReplayableHash,
		}))
		Expect(res.ReplayableRoutes).To(BeNil())
		Expect(res.LargeRoutes).To(BeNil())
		Expect(res.ReplayableHash).To(Equal(first.ReplayableHash))
	})

	It("Should list the routes for a client that holds another hash", func(
		ctx SpecContext,
	) {
		res := MustSucceed(newService(openLicense(ctx), routes).Check(
			ctx,
			connectivity.CheckRequest{ReplayableHash: "0000000000000000"},
		))
		Expect(res.ReplayableRoutes).To(Equal(routes))
	})

	It("Should give another hash to another list", func(ctx SpecContext) {
		lic := openLicense(ctx)
		hash := func(routes []bind.Route) string {
			GinkgoHelper()
			return MustSucceed(newService(lic, routes).Check(
				ctx,
				connectivity.CheckRequest{},
			)).ReplayableHash
		}
		Expect(hash(routes)).ToNot(Equal(hash(routes[:1])))
		Expect(hash(routes)).ToNot(Equal(hash([]bind.Route{
			{Path: "/label/create"},
			{Path: "/label/retrieve"},
		})))
	})

	It("Should give another hash to another size limit", func(ctx SpecContext) {
		lic := openLicense(ctx)
		hash := func(limit int64) string {
			GinkgoHelper()
			svc := MustSucceed(connectivity.NewService(connectivity.ServiceConfig{
				DB:         gorpDB,
				Identity:   node.Identity,
				Core:       coreSvc,
				License:    lic,
				Replayable: func() []bind.Route { return routes },
				Large: func() []bind.LargeRoute {
					return []bind.LargeRoute{
						{Path: "/table/dispatch", SizeLimit: limit},
					}
				},
			}))
			return MustSucceed(svc.Check(ctx, connectivity.CheckRequest{})).
				ReplayableHash
		}
		Expect(hash(32)).ToNot(Equal(hash(64)))
	})

	It("Should read the routes once", func(ctx SpecContext) {
		reads := 0
		svc := MustSucceed(connectivity.NewService(connectivity.ServiceConfig{
			DB:       gorpDB,
			Identity: node.Identity,
			Core:     coreSvc,
			License:  openLicense(ctx),
			Replayable: func() []bind.Route {
				reads++
				return routes
			},
			Large: func() []bind.LargeRoute { return large },
		}))
		for range 3 {
			MustSucceed(svc.Check(ctx, connectivity.CheckRequest{}))
		}
		Expect(reads).To(Equal(1))
	})

	It("Should encode the routes for a client", func(ctx SpecContext) {
		b := MustSucceed(json.Marshal(check(ctx, openLicense(ctx))))
		Expect(string(b)).To(ContainSubstring(
			`"replayable_routes":[{"path":"/label/create","keyed":true},` +
				`{"path":"/label/retrieve","keyed":false}],` +
				`"large_routes":[{"path":"/table/dispatch","size_limit":32}]`,
		))
	})

	It("Should encode no routes for a client that holds the hash", func(
		ctx SpecContext,
	) {
		svc := newService(openLicense(ctx), routes)
		first := MustSucceed(svc.Check(ctx, connectivity.CheckRequest{}))
		res := MustSucceed(svc.Check(ctx, connectivity.CheckRequest{
			ReplayableHash: first.ReplayableHash,
		}))
		b := MustSucceed(json.Marshal(res))
		Expect(string(b)).ToNot(ContainSubstring("replayable_routes"))
		Expect(string(b)).To(ContainSubstring(
			`"replayable_hash":"` + first.ReplayableHash + `"`,
		))
	})

	It("Should decode the request of a client that sends no hash", func() {
		var req connectivity.CheckRequest
		Expect(json.Unmarshal([]byte(`{}`), &req)).To(Succeed())
		Expect(req.ReplayableHash).To(BeEmpty())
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
