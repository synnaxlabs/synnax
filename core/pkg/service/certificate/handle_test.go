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
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/telem"
)

var _ = svctestutil.DescribeHandles(func(
	ctx SpecContext,
) svctestutil.Handles[certificate.Key, *certificate.Certificate] {
	env := newEnv(ctx, telem.Hour)
	return svctestutil.Handles[certificate.Key, *certificate.Certificate]{
		DB: env.db,
		New: func(name string, h handle.Handle) *certificate.Certificate {
			return &certificate.Certificate{Variant: certificate.FileCertificate{
				Base: certificate.Base{Key: uuid.New(), Name: name, Handle: h},
				Path: "/etc/plant/cert.pem",
				Rack: coreRack,
			}}
		},
		Handle: func(e *certificate.Certificate) handle.Handle { return e.Base().Handle },
		Create: func(ctx context.Context, tx gorp.Tx, e *certificate.Certificate) error {
			return env.svc.NewWriter(tx).Create(ctx, e, nil)
		},
		Stored: func(
			ctx context.Context,
			tx gorp.Tx,
			key certificate.Key,
		) (*certificate.Certificate, error) {
			var e certificate.Certificate
			err := env.svc.NewRetrieve().
				Where(certificate.MatchKeys(key)).
				Entry(&e).
				Exec(ctx, tx)
			return &e, err
		},
		FillHandles: env.svc.FillHandles,
	}
})
