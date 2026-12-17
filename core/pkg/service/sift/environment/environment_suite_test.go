// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package environment_test

import (
	"context"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var db *gorp.DB

// secretsKey encrypts the secrets of every spec, which share db.
var secretsKey = secret.NewEncryptionKey()

var _ = BeforeSuite(func() {
	ShouldNotLeakGoroutines()
	db = DeferClose(gorp.Wrap(memkv.New()))
	StartRun(db.Run)
})

func TestEnvironment(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Sift Environment Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// openService opens an environment service on db with the secret and certificate
// services it needs.
func openService(
	ctx context.Context,
	db *gorp.DB,
	stat *status.Service,
	racks *rack.Service,
	sigs *signals.Provider,
) (*environment.Service, *secret.Service, *certificate.Service) {
	GinkgoHelper()
	secrets := secrettestutil.OpenService(
		ctx,
		db,
		secret.ServiceConfig{EncryptionKey: secretsKey},
	)
	certs := MustOpen(certificate.OpenService(ctx, certificate.ServiceConfig{
		DB:      db,
		Secret:  secrets,
		Status:  stat,
		Rack:    racks.EmbeddedKey,
		HostKey: 1,
	}))
	svc := MustOpen(environment.OpenService(ctx, environment.ServiceConfig{
		DB:          db,
		Status:      stat,
		Secret:      secrets,
		Certificate: certs,
		Rack:        racks,
		Signals:     sigs,
	}))
	return svc, secrets, certs
}
