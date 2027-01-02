// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	runtimetestutil "github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestReplicationTestutil(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Link Replication Testutil Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	core  runtimetestutil.Core
	plant link.Key
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	core = runtimetestutil.Open(ctx)
	// A Core without a name can have no link.
	Expect(core.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return core.Core.NewWriter(tx).Rename(ctx, "Lab Core")
	})).To(Succeed())
	plant = core.LinkDown(ctx, "Plant Core")
})
