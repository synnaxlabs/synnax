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
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	v1 "github.com/synnaxlabs/synnax/pkg/service/secret/versions/v1"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
)

var _ = svctestutil.DescribeNames(func(
	ctx SpecContext,
) svctestutil.Names[secret.Key, *secret.Secret] {
	e := newEnv(ctx)
	return svctestutil.Names[secret.Key, *secret.Secret]{
		DB:   e.db,
		Kind: "a secret",
		New: func(name string) *secret.Secret {
			return &secret.Secret{Variant: secret.FileSecret{
				Base:     secret.Base{Key: uuid.New(), Name: name},
				Filename: "password",
				Rack:     coreRack,
			}}
		},
		Name: func(s *secret.Secret) string { return s.Base().Name },
		Create: func(
			ctx context.Context,
			tx gorp.Tx,
			s *secret.Secret,
			rename bool,
		) error {
			return e.svc.NewWriter(tx).WithRenameIfTaken(rename).Create(ctx, s, nil)
		},
		Rename: func(
			ctx context.Context,
			tx gorp.Tx,
			s *secret.Secret,
			name string,
		) error {
			return e.svc.NewWriter(tx).Rename(ctx, s.Base().Key, name)
		},
		NumberDuplicateNames: e.svc.NumberDuplicateNames,
		NameMigration:        v1.NameMigration,
		EmptyName:            "Secret",
	}
})
