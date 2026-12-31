// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package http_test

import (
	"context"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/http"
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	icdtestutil "github.com/synnaxlabs/synnax/pkg/service/icd/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var (
	node           testutil.Node
	db             *gorp.DB
	statusSvc      *status.Service
	channelSvc     *channel.Service
	icdSvc         *icd.Service
	enumerationSvc *enumeration.Service
	secretSvc      *secret.Service
	certSvc        *certificate.Service
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node = testutil.NewNode(ctx)
	db = node.DB
	MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
	statusSvc = MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
	groupSvc := OpenGroups(ctx, db)
	channelSvc = OpenService(ctx, node, statusSvc, groupSvc)
	enumerationSvc = MustOpen(enumeration.OpenService(
		ctx,
		enumeration.ServiceConfig{DB: db},
	))
	icdSvc = MustOpen(icd.OpenService(ctx, icd.ServiceConfig{
		DB:          db,
		ImEx:        imex.NewService(),
		Enumeration: enumerationSvc,
		Scale:       MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db})),
	}))
	secretSvc = secrettestutil.OpenService(ctx, db)
	certSvc = MustOpen(certificate.OpenService(ctx, certificate.ServiceConfig{
		DB:      db,
		Secret:  secretSvc,
		Status:  statusSvc,
		Rack:    secrettestutil.CoreRack,
		HostKey: node.Identity.HostKey,
	}))
})

// stageIndex stages that index was an index channel that timed each channel of timed.
func stageIndex(ctx context.Context, index channel.Channel, timed ...channel.Channel) {
	GinkgoHelper()
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		StageIndexFacts(ctx, tx, index.Key(), channel.KeysFromChannels(timed)...)
		return nil
	})).To(Succeed())
}

// createChannel creates a channel of data type dt.
func createChannel(ctx context.Context, dt telem.DataType) channel.Channel {
	GinkgoHelper()
	ch := channel.Channel{
		Handle:     UniqueChannelName(),
		DataType: dt,
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return channelSvc.NewWriter(tx).Create(ctx, &ch)
	})).To(Succeed())
	return ch
}

// createICD creates ic, and frees its name when the spec ends, because the specs share
// one store.
func createICD(ctx context.Context, ic *icd.ICD) {
	GinkgoHelper()
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return icdtestutil.Create(ctx, tx, icdSvc, ic)
	})).To(Succeed())
	DeferCleanup(func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return icdSvc.NewWriter(tx).Apply(ctx, ic.Key, icd.NewSetAction(
				icd.SetPayload{Path: []string{"name"}, Value: ic.Key.String()},
			))
		})).To(Succeed())
	})
}

func openRacks(ctx context.Context) *rack.Service {
	GinkgoHelper()
	roles := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: db}))
	return MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
		DB:                  db,
		HostKey:             node.Identity.HostKey,
		Status:              statusSvc,
		DriverRole:          MustSucceed(racktestutil.CreateDriverRole(ctx, db, roles)),
		HealthCheckInterval: telem.Hour,
	}))
}

// openService opens an HTTP service on the services of the suite.
func openService(ctx context.Context) *http.Service {
	GinkgoHelper()
	return MustOpen(http.OpenService(ctx, http.ServiceConfig{
		DB:          db,
		Channel:     channelSvc,
		ICD:         icdSvc,
		Enumeration: enumerationSvc,
		Status:      statusSvc,
		Secret:      secretSvc,
		Certificate: certSvc,
	}))
}

func createServer(ctx context.Context, svc *http.Service, rk rack.Key, key server.Key) {
	GinkgoHelper()
	srv := server.Server{
		Key:     key,
		Rack:    rk,
		Name:    "Weather API " + key.String(),
		Address: net.Address{Host: "10.0.0.5"},
	}
	srv.SetDefaults()
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Servers.NewWriter(tx).Create(ctx, &srv)
	})).To(Succeed())
}

func TestHTTP(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service HTTP Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// as returns v as a T, and fails the spec when v is not a T.
func as[T any](v any) T {
	GinkgoHelper()
	t, ok := v.(T)
	Expect(ok).To(BeTrue())
	return t
}
