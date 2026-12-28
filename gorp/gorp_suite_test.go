// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package gorp_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/kv"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var (
	kvDB kv.DB
	db   *gorp.DB
)

var _ = BeforeSuite(func() {
	ShouldNotLeakGoroutines()
	kvDB = memkv.New()
	db = DeferClose(gorp.Wrap(kvDB, gorp.WithCodec(msgpack.Codec)))
	StartRun(db.Run)
})

func TestGorp(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Gorp Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// matchIndexInvalid matches the error of a read of an index that failed to populate.
func matchIndexInvalid() types.GomegaMatcher {
	return MatchError(ContainSubstring("index failed to populate"))
}
