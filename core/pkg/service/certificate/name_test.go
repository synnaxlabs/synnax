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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	v1 "github.com/synnaxlabs/synnax/pkg/service/certificate/versions/v1"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/telem"
)

var _ = svctestutil.DescribeNames(func(
	ctx SpecContext,
) svctestutil.Names[certificate.Key, *certificate.Certificate] {
	e := newEnv(ctx, telem.Hour)
	return svctestutil.Names[certificate.Key, *certificate.Certificate]{
		DB:   e.db,
		Kind: "a certificate",
		New: func(name string) *certificate.Certificate {
			return &certificate.Certificate{Variant: certificate.FileCertificate{
				Base: certificate.Base{Key: uuid.New(), Name: name},
				Path: "/etc/plant/cert.pem",
				Rack: coreRack,
			}}
		},
		Name: func(c *certificate.Certificate) string { return c.Base().Name },
		Create: func(
			ctx context.Context,
			tx gorp.Tx,
			c *certificate.Certificate,
			rename bool,
		) error {
			return e.svc.NewWriter(tx).WithRenameIfTaken(rename).Create(ctx, c, nil)
		},
		Rename: func(
			ctx context.Context,
			tx gorp.Tx,
			c *certificate.Certificate,
			name string,
		) error {
			return e.svc.NewWriter(tx).Rename(ctx, c.Base().Key, name)
		},
		NumberDuplicateNames: e.svc.NumberDuplicateNames,
		NameMigration:        v1.NameMigration,
		EmptyName:            "Certificate",
	}
})
