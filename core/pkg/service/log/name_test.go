// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package log_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	v6 "github.com/synnaxlabs/synnax/pkg/service/log/versions/v6"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/defaults"
)

var _ = svctestutil.DescribeNames(func(
	_ SpecContext,
) svctestutil.Names[log.Key, *log.Log] {
	return svctestutil.Names[log.Key, *log.Log]{
		DB:   db,
		Kind: "a log",
		New: func(name string) *log.Log {
			return new(defaults.Fill(log.Log{
				Key: uuid.New(), Name: name, Project: &proj.Key,
			}))
		},
		Name: func(e *log.Log) string { return e.Name },
		Create: func(ctx context.Context, tx gorp.Tx, e *log.Log, rename bool) error {
			return svc.NewWriter(tx).WithRenameIfTaken(rename).Create(ctx, e)
		},
		Rename: func(ctx context.Context, tx gorp.Tx, e *log.Log, name string) error {
			_, err := svc.NewWriter(tx).Apply(ctx, e.Key, log.NewSetAction(
				log.SetPayload{Path: []string{"name"}, Value: name},
			))
			return err
		},
		NumberDuplicateNames: svc.NumberDuplicateNames,
		NameMigration:        v6.NameMigration,
		EmptyName:            "Log",
	}
})
