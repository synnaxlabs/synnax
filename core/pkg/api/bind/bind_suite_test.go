// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package bind_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apicalculation "github.com/synnaxlabs/synnax/pkg/api/calculation"
	apicertificate "github.com/synnaxlabs/synnax/pkg/api/certificate"
	apipanel "github.com/synnaxlabs/synnax/pkg/api/panel"
	apiproject "github.com/synnaxlabs/synnax/pkg/api/project"
	apisecret "github.com/synnaxlabs/synnax/pkg/api/secret"
	apitext "github.com/synnaxlabs/synnax/pkg/api/text"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestBind(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "API Bind Suite", SuiteConfig())
}

var (
	db     *gorp.DB
	svc    *service.Layer
	binder *bind.Service
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db = node.DB
	svc = MustOpenContext(layer.Open(ctx, node))
	binder = MustSucceed(bind.NewService(bind.ServiceConfig{
		IdempotencySecret: []byte("secret"),
		Holders:           svc.TaskHolders,
		DB:                db,
		RBAC:              svc.RBAC,
		Held:              apiauth.HeldTables(),
		Credentials:       apiauth.CredentialTables(),
		Owned: append(
			apipanel.OwnedTables(),
			apicertificate.OwnedTables()...,
		),
		OwnedPlaces: apipanel.OwnedPlaces(),
		Carriers:    apiproject.Carriers(),
		Mirrors:     channel.MirrorTables(),
		Compound:    apicalculation.CompoundTables(),
		Shipped:     apitext.ShippedRecords(),
		Vouched:     apisecret.Vouched(svc.Certificate),
		Redirects:   MustSucceed(svc.SecretRedirects(db)),
	}))
})

var _ = ShouldNotLeakGoroutinesPerSpec()
