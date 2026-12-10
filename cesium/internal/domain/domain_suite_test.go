// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package domain_test

import (
	"context"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

func TestDomain(t *testing.T) {
	RegisterFailHandler(Fail)
	// The race build on a loaded CI runner can stall background work past 1 s.
	SetDefaultEventuallyTimeout(10 * time.Second)
	RunSpecs(t, "Domain Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// writeDomain writes data to db as one domain over tr.
func writeDomain(ctx context.Context, db *domain.DB, tr telem.TimeRange, data []byte) {
	GinkgoHelper()
	Expect(testutil.WriteDomain(ctx, db, tr, data)).To(Succeed())
}
