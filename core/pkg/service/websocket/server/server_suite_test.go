// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package server_test

import (
	"context"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

var (
	node testutil.Node
	db   *gorp.DB
)

// secretsKey encrypts the secrets of every spec.
var secretsKey = secret.NewEncryptionKey()

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node = testutil.NewNode(ctx)
	db = node.DB
})

// openSecrets opens the secret and certificate services on d, with rk as the Core's
// rack.
func openSecrets(
	ctx context.Context,
	d *gorp.DB,
	stat *status.Service,
	rk rack.Key,
) (*secret.Service, *certificate.Service) {
	GinkgoHelper()
	secrets := secrettestutil.OpenService(
		ctx,
		d,
		secret.ServiceConfig{EncryptionKey: secretsKey},
	)
	certs := MustOpen(certificate.OpenService(ctx, certificate.ServiceConfig{
		DB:      d,
		Secret:  secrets,
		Status:  stat,
		Rack:    rk,
		HostKey: 1,
	}))
	return secrets, certs
}

func TestServer(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service WebSocket Server Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()
