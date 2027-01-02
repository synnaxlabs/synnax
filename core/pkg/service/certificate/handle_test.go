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
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = svctestutil.DescribeHandles(func(
	ctx SpecContext,
) svctestutil.Handles[certificate.Key, *certificate.Certificate] {
	env := newEnv(ctx, telem.Hour)
	tx := DeferClose(env.db.OpenTx())
	return svctestutil.Handles[certificate.Key, *certificate.Certificate]{
		Tx: tx,
		New: func(name string, h handle.Handle) *certificate.Certificate {
			return &certificate.Certificate{Variant: certificate.FileCertificate{
				Base: certificate.Base{Key: uuid.New(), Name: name, Handle: h},
				Path: "/etc/plant/cert.pem",
				Rack: coreRack,
			}}
		},
		Handle: func(e *certificate.Certificate) handle.Handle { return e.Base().Handle },
		Create: func(ctx context.Context, e *certificate.Certificate, rename bool) error {
			return env.svc.NewWriter(tx).WithRenameIfTaken(rename).Create(ctx, e, nil)
		},
		Set: func(
			ctx context.Context,
			key certificate.Key,
			field string,
			value any,
		) error {
			_, err := env.svc.NewWriter(tx).Apply(ctx, key, certificate.NewSetAction(
				certificate.SetPayload{Path: []string{field}, Value: value},
			))
			return err
		},
		Matched: func(
			ctx context.Context,
			where filter.String,
		) ([]*certificate.Certificate, error) {
			match, err := certificate.MatchWhere(certificate.Where{Handle: &where})
			if err != nil {
				return nil, err
			}
			var es []certificate.Certificate
			err = env.svc.NewRetrieve().Where(match).Entries(&es).Exec(ctx, tx)
			return lo.ToSlicePtr(es), err
		},
		FillHandles: env.svc.FillHandles,
	}
})
