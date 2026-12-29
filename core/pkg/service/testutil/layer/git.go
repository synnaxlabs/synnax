// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package layer

import (
	"context"
	"encoding/pem"
	"uuid"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	gittestutil "github.com/synnaxlabs/synnax/pkg/service/git/remote/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
)

// FollowGit makes l, which stores its records in db, follow the branch main of the
// repository on host, with folder as the folder of the configuration.
func FollowGit(
	ctx context.Context,
	db *gorp.DB,
	l *service.Layer,
	host gittestutil.HTTPS,
	folder string,
) {
	ginkgo.GinkgoHelper()
	token := secret.Secret{Variant: secret.StoredSecret{
		Base: secret.Base{Name: uuid.New().String()},
	}}
	authority := certificate.Certificate{Variant: certificate.StoredCertificate{
		Base: certificate.Base{Name: uuid.New().String()},
		Pem: string(pem.EncodeToMemory(&pem.Block{
			Type: "CERTIFICATE", Bytes: host.Certificate().Raw,
		})),
	}}
	gomega.Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		if err := l.Secret.NewWriter(tx).
			Create(ctx, &token, []byte(gittestutil.Password)); err != nil {
			return err
		}
		if err := l.Certificate.NewWriter(tx).Create(ctx, &authority, nil); err != nil {
			return err
		}
		return l.GitRemote.NewWriter(tx).Create(ctx, &remote.Remote{
			URL:    host.Repository().String(),
			Branch: "main",
			Folder: folder,
			Auth: remote.Auth{Variant: remote.TokenAuth{
				TLS: tls.TLS{ServerTrust: tls.ServerTrust{
					Variant: tls.CertificateAuthorityServerTrust{
						Certificate: authority.Base().Key,
					},
				}},
				Username: gittestutil.Username,
				Token:    token.Base().Key,
			}},
		})
	})).To(gomega.Succeed())
}
