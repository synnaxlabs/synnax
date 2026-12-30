// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/security"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	"github.com/synnaxlabs/synnax/pkg/service/license"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Password hashes", func() {
	root := auth.Credentials{Username: "root", Password: "synnax-password"}
	rootHash := func(ctx context.Context, l *service.Layer, n testutil.Node) string {
		GinkgoHelper()
		var ps []password.Password
		Expect(l.Password.NewRetrieve().Entries(&ps).Exec(ctx, n.DB)).To(Succeed())
		Expect(ps).To(HaveLen(1))
		aead := MustSucceed(secret.OpenCipher(
			ctx,
			n.DB,
			secret.EncryptionKey{1},
			"sy_password_data_key",
		))
		return string(MustSucceed(aead.Open(nil, nil, ps[0].Hash, ps[0].Key[:])))
	}

	It("Should hash the root password at the OWASP parameters by default", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		sec := MustSucceed(security.NewProvider(security.ProviderConfig{
			Insecure: new(true),
		}))
		signer := svctestutil.NewSigner()
		l := MustOpenContext(service.OpenLayer(ctx, service.LayerConfig{
			Distribution: n.Layer,
			Security:     sec,
			Storage:      n.Storage,
			License: license.ServiceConfig{
				Key:     signer.Sign(svctestutil.NewLicense()),
				Anchors: signer.Anchors,
			},
			SecretsKey:      secret.EncryptionKey{1},
			RootCredentials: root,
		}))
		Expect(rootHash(ctx, l, n)).To(HavePrefix("$pbkdf2-sha512$i=220000$"))
	})

	It("Should pass weak hashes to the password service", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		l := MustOpenContext(layer.Open(ctx, n, service.LayerConfig{
			RootCredentials: root,
		}))
		Expect(rootHash(ctx, l, n)).To(HavePrefix("$pbkdf2-sha512$i=1$"))
	})

	It("Should log in with a stored password after a reopen", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		first := MustSucceed(layer.Open(ctx, n, service.LayerConfig{
			RootCredentials: root,
		}))
		Expect(first.Close(ctx)).To(Succeed())
		second := MustOpenContext(layer.Open(ctx, n, service.LayerConfig{
			RootCredentials: root,
		}))
		MustSucceed2(second.Auth.LogIn(ctx, auth.Proof{
			Variant: auth.PasswordProof{Credentials: root},
		}, auth.Origin{}))
	})
})
