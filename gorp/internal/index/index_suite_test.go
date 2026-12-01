// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package index_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestIndex(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Index Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// scope is a transaction that runs its cleanups when the spec ends it.
type scope struct {
	cleanups   []func(committed bool)
	committing bool
}

func (s *scope) OnCleanup(fn func(committed bool)) {
	s.cleanups = append(s.cleanups, fn)
}

func (s *scope) Committing() bool { return s.committing }

func (s *scope) end(committed bool) {
	for _, fn := range s.cleanups {
		fn(committed)
	}
	s.cleanups = s.cleanups[:0]
}

// allocsPerScope returns the allocations of one run of stage in txn and the abort of
// txn, after a first run.
func allocsPerScope(txn *scope, stage func()) float64 {
	run := func() {
		stage()
		txn.end(false)
	}
	run()
	return testing.AllocsPerRun(100, run)
}
