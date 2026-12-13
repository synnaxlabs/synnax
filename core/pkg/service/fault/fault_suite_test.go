// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package fault_test

import (
	"context"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/kv"
	. "github.com/synnaxlabs/x/testutil"
)

func TestFault(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Service Fault Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// statusStore is a memory-backed Gorp DB with a status service on it.
type statusStore struct {
	kv       kv.DB
	db       *gorp.DB
	statuses *status.Service
}

// openStore opens a statusStore that closes when the spec ends.
func openStore(ctx context.Context) statusStore {
	GinkgoHelper()
	l := DeferClose(storagetestutil.OpenLayer(GinkgoT().Context()))
	return statusStore{
		kv: l.KV,
		db: l.Gorp,
		statuses: MustOpen(
			status.OpenService(ctx, status.ServiceConfig{DB: l.Gorp}),
		),
	}
}
