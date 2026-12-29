// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package symbol_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/synnax/pkg/service/schematic/symbol"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/handle"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = svctestutil.DescribeHandles(func(
	_ SpecContext,
) svctestutil.Handles[symbol.Key, *symbol.Symbol] {
	tx := DeferClose(db.OpenTx())
	return svctestutil.Handles[symbol.Key, *symbol.Symbol]{
		Tx: tx,
		New: func(name string, h handle.Handle) *symbol.Symbol {
			return new(defaults.Fill(symbol.Symbol{
				Key:    uuid.New(),
				Name:   name,
				Handle: h,
				Data:   symbol.Spec{Drawing: svg("<svg/>")},
			}))
		},
		Handle: func(e *symbol.Symbol) handle.Handle { return e.Handle },
		Create: func(ctx context.Context, e *symbol.Symbol) error {
			return svc.NewWriter(tx).Create(ctx, e)
		},
		SetHandle: func(ctx context.Context, key symbol.Key, h handle.Handle) error {
			_, err := svc.NewWriter(tx).Apply(ctx, key, symbol.NewSetAction(
				symbol.SetPayload{Path: []string{"handle"}, Value: h},
			))
			return err
		},
		FillHandles: svc.FillHandles,
	}
})
