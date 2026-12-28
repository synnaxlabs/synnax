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
	"context"
	"testing"
	"testing/fstest"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/core"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestLink(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Link Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// services holds a link service and the services that it needs.
type services struct {
	link    *link.Service
	core    *core.Service
	secrets *secret.Service
	certs   *certificate.Service
	users   *user.Service
	cfg     link.ServiceConfig
}

// openServices opens the services of a Core that has a name. Its link service cannot
// pass a call, because that alone reads the policies.
func openServices(
	ctx context.Context,
	db *gorp.DB,
	stat *status.Service,
	racks *rack.Service,
	sigs *signals.Provider,
	cfgs ...link.ServiceConfig,
) services {
	GinkgoHelper()
	cfg := link.ServiceConfig{
		DB:      db,
		Status:  stat,
		Access:  new(rbac.Service),
		Signals: sigs,
	}
	for _, c := range cfgs {
		cfg = cfg.Override(c)
	}
	return openServicesFor(
		ctx,
		MustOpen(user.OpenService(ctx, user.ServiceConfig{DB: db})),
		racks,
		cfg,
	)
}

func openServicesFor(
	ctx context.Context,
	users *user.Service,
	racks *rack.Service,
	cfg link.ServiceConfig,
) (s services) {
	GinkgoHelper()
	db := cfg.DB
	s.users = users
	s.secrets = secrettestutil.OpenService(
		ctx,
		db,
		secret.ServiceConfig{
			EncryptionKey: secret.NewEncryptionKey(),
			Rack:          racks.EmbeddedKey,
			Folder:        fstest.MapFS{"core_a": {Data: []byte("file key\n")}},
		},
	)
	s.certs = MustOpen(certificate.OpenService(ctx, certificate.ServiceConfig{
		DB:      db,
		Secret:  s.secrets,
		Status:  cfg.Status,
		Rack:    racks.EmbeddedKey,
		HostKey: 1,
	}))
	s.core = MustOpen(core.OpenService(ctx, core.ServiceConfig{
		DB:      db,
		Storage: DeferClose(storagetestutil.OpenLayer(ctx)).Layer,
		Key:     uuid.New(),
	}))
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return s.core.NewWriter(tx).Rename(ctx, "Core B")
	})).To(Succeed())
	cfg.Core, cfg.Secret, cfg.Certificate = s.core, s.secrets, s.certs
	cfg.User, cfg.Rack = users, racks.EmbeddedKey
	s.cfg = cfg
	s.link = MustOpen(link.OpenService(ctx, s.cfg))
	return s
}

func (s services) createSecret(ctx context.Context, tx gorp.Tx) secret.Key {
	GinkgoHelper()
	return s.storeSecret(ctx, tx, "key")
}

func (s services) storeSecret(
	ctx context.Context,
	tx gorp.Tx,
	apiKey string,
) secret.Key {
	GinkgoHelper()
	stored := secret.Secret{Variant: secret.StoredSecret{
		Base: secret.Base{Name: uuid.New().String()},
	}}
	Expect(s.secrets.NewWriter(tx).Create(ctx, &stored, []byte(apiKey))).To(Succeed())
	return stored.Base().Key
}

// createFileSecret stores a secret in the file core_a of the rack with key r. On the
// Core's own rack, the file holds "file key".
func (s services) createFileSecret(
	ctx context.Context,
	tx gorp.Tx,
	r rack.Key,
) secret.Key {
	GinkgoHelper()
	file := secret.Secret{Variant: secret.FileSecret{
		Base:     secret.Base{Name: "Key of Core A"},
		Filename: "core_a",
		Rack:     r,
	}}
	Expect(s.secrets.NewWriter(tx).Create(ctx, &file, nil)).To(Succeed())
	return file.Base().Key
}

// createUser stores a user with no role, which a link does not read.
func createUser(ctx context.Context, tx gorp.Tx, key user.Key) {
	GinkgoHelper()
	Expect(gorp.WrapWriter[user.Key, *user.User](tx).
		Set(ctx, &user.User{Key: key, Name: key.String()})).To(Succeed())
}
