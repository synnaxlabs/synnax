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
	"github.com/synnaxlabs/synnax/pkg/service/log"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/handle"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = svctestutil.DescribeHandles(func(
	_ SpecContext,
) svctestutil.Handles[log.Key, *log.Log] {
	tx := DeferClose(db.OpenTx())
	return svctestutil.Handles[log.Key, *log.Log]{
		Tx: tx,
		New: func(name string, h handle.Handle) *log.Log {
			return new(defaults.Fill(log.Log{
				Key: uuid.New(), Name: name, Handle: h, Project: &proj.Key,
			}))
		},
		Handle: func(e *log.Log) handle.Handle { return e.Handle },
		Create: func(ctx context.Context, e *log.Log) error {
			return svc.NewWriter(tx).Create(ctx, e)
		},
		SetHandle: func(ctx context.Context, key log.Key, h handle.Handle) error {
			_, err := svc.NewWriter(tx).Apply(ctx, key, log.NewSetAction(
				log.SetPayload{Path: []string{"handle"}, Value: h},
			))
			return err
		},
		FillHandles: svc.FillHandles,
	}
})
