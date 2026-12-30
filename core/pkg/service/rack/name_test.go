// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package rack_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	v3 "github.com/synnaxlabs/synnax/pkg/service/rack/versions/v3"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = svctestutil.DescribeNames(func(
	ctx SpecContext,
) svctestutil.Names[rack.Key, *rack.Rack] {
	db := DeferClose(gorp.Wrap(memkv.New()))
	StartRun(db.Run)
	s := DeferClose(openStack(ctx, db, rack.ServiceConfig{}))
	svc, local := s.rack, uint16(100)
	return svctestutil.Names[rack.Key, *rack.Rack]{
		DB:          db,
		SharedNames: true,
		New: func(name string) *rack.Rack {
			local++
			return &rack.Rack{Key: rack.NewKey(1, local), Name: name}
		},
		Name: func(e *rack.Rack) string { return e.Name },
		Create: func(ctx context.Context, tx gorp.Tx, e *rack.Rack, _ bool) error {
			return svc.NewWriter(tx).Create(ctx, e)
		},
		Rename: func(ctx context.Context, tx gorp.Tx, e *rack.Rack, name string) error {
			return svc.NewWriter(tx).Apply(ctx, e.Key, rack.NewSetAction(
				rack.SetPayload{Path: []string{"name"}, Value: name},
			))
		},
		NameMigration: v3.NewNameMigration(s.status),
		EmptyName:     "Rack",
	}
})
