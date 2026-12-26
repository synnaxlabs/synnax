// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation_test

import (
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

// failOnceDB fails the first iterator that the DB opens, which is the scan that
// populates the indexes of a table.
type failOnceDB struct {
	kv.DB
	failed atomic.Bool
}

func (f *failOnceDB) OpenIterator(opts kv.IteratorOptions) (kv.Iterator, error) {
	if f.failed.CompareAndSwap(false, true) {
		return nil, errors.New("populate failed")
	}
	return f.DB.OpenIterator(opts)
}

var _ = Describe("Failed index population", func() {
	It("Should fail Outputs", func(ctx SpecContext) {
		node := disttestutil.NewNode(ctx)
		statuses := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: node.DB}))
		groups := channeltestutil.OpenGroups(ctx, node.DB)
		channels := channeltestutil.OpenService(ctx, node, statuses, groups)
		db := DeferClose(gorp.Wrap(&failOnceDB{DB: memkv.New()}))
		StartRun(db.Run)
		svc := MustOpen(calculation.OpenService(ctx, calculation.ServiceConfig{
			DB:      db,
			Channel: channels,
			Framer:  node.Framer,
		}))
		Expect(svc.Outputs(ctx, db, channel.Key(1))).Error().
			To(MatchError(ContainSubstring("index failed to populate")))
	})
})
