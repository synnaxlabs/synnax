// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package certificate_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	apicertificate "github.com/synnaxlabs/synnax/pkg/api/certificate"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
)

var _ = Describe("Create with a taken name", func() {
	apitestutil.ItRenamesIfTaken(func(
		ctx context.Context,
		name string,
		renameIfTaken bool,
	) (string, error) {
		u := apitestutil.CreateUser(ctx, db, svc)
		apitestutil.Grant(
			ctx, db, svc, u, access.AllActions,
			resource.ID{Type: resource.TypeCertificate},
			resource.ID{Type: resource.TypeSecret},
			resource.ID{Type: resource.TypeStatus},
		)
		certPEM, keyPEM := certtestutil.NewPair()
		res, err := create(apitestutil.AuthedCtx(ctx, u), apicertificate.CreateRequest{
			Certificates: []apicertificate.Input{
				{
					Source:        secret.SourceStored,
					Name:          name,
					Pem:           certPEM,
					PrivateKeyPem: keyPEM,
				},
			},
			RenameIfTaken: renameIfTaken,
		})
		if err != nil {
			return "", err
		}
		return res.Certificates[0].Base().Name, nil
	})
})
