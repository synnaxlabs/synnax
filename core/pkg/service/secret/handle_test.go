// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package secret_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/handle"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = svctestutil.DescribeHandles(func(
	ctx SpecContext,
) svctestutil.Handles[secret.Key, *secret.Secret] {
	env := newEnv(ctx)
	tx := DeferClose(env.db.OpenTx())
	return svctestutil.Handles[secret.Key, *secret.Secret]{
		Tx: tx,
		New: func(name string, h handle.Handle) *secret.Secret {
			return &secret.Secret{Variant: secret.FileSecret{
				Base:     secret.Base{Key: uuid.New(), Name: name, Handle: h},
				Filename: "password",
				Rack:     coreRack,
			}}
		},
		Handle: func(e *secret.Secret) handle.Handle { return e.Base().Handle },
		Create: func(ctx context.Context, e *secret.Secret, rename bool) error {
			return env.svc.NewWriter(tx).WithRenameIfTaken(rename).Create(ctx, e, nil)
		},
		Set: func(
			ctx context.Context,
			key secret.Key,
			field string,
			value any,
		) error {
			_, err := env.svc.NewWriter(tx).Apply(ctx, key, secret.NewSetAction(
				secret.SetPayload{Path: []string{field}, Value: value},
			))
			return err
		},
		Matched: func(
			ctx context.Context,
			where filter.String,
		) ([]*secret.Secret, error) {
			match, err := secret.MatchWhere(secret.Where{Handle: &where})
			if err != nil {
				return nil, err
			}
			var es []secret.Secret
			err = env.svc.NewRetrieve().Where(match).Entries(&es).Exec(ctx, tx)
			return lo.ToSlicePtr(es), err
		},
		FillHandles: env.svc.FillHandles,
	}
})
