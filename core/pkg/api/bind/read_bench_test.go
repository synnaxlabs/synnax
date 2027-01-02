// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package bind_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/onsi/gomega"
	fmock "github.com/synnaxlabs/freighter/testutil"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
)

func retrieveNone(context.Context, bind.Snapshot, labelQuery) ([]label.Label, error) {
	return nil, nil
}

// benchCalls times each call of f and reports its P50, P99, and P100.
func benchCalls(b *testing.B, f func()) {
	b.Helper()
	latencies := make([]time.Duration, 0, b.N)
	for b.Loop() {
		start := time.Now()
		f()
		latencies = append(latencies, time.Since(start))
	}
	slices.Sort(latencies)
	at := func(p float64) float64 {
		return float64(latencies[max(int(p*float64(len(latencies)))-1, 0)])
	}
	b.ReportMetric(at(0.50), "p50-ns")
	b.ReportMetric(at(0.99), "p99-ns")
	b.ReportMetric(at(1), "p100-ns")
}

// benchBind times each call of bindTo.
func benchBind(
	b *testing.B,
	bindTo func(*fmock.UnaryServer[labelQuery, []label.Label]),
) {
	b.Helper()
	server := fmock.NewNetwork[labelQuery, []label.Label]().UnaryServer("")
	benchCalls(b, func() { bindTo(server) })
}

// openBenchBinder opens a bind service on a test node.
func openBenchBinder(b *testing.B) *bind.Service {
	b.Helper()
	gomega.RegisterTestingT(b)
	node := disttestutil.OpenNode(b.Context())
	layer, err := svclayer.Open(b.Context(), node)
	if err != nil {
		b.Fatalf("failed to open the layer: %v", err)
	}
	b.Cleanup(func() {
		// b's context ends before its cleanups.
		if err := layer.Close(context.Background()); err != nil {
			b.Errorf("failed to close the layer: %v", err)
		}
		if err := node.Close(); err != nil {
			b.Errorf("failed to close the node: %v", err)
		}
	})
	s, err := bind.NewService(bind.ServiceConfig{
		DB:                node.DB,
		RBAC:              layer.RBAC,
		Held:              apiauth.HeldTables(),
		Holders:           layer.TaskHolders,
		IdempotencySecret: []byte("secret"),
	})
	if err != nil {
		b.Fatalf("failed to open the binder: %v", err)
	}
	return s
}

func BenchmarkBindRetrieve(b *testing.B) {
	s := openBenchBinder(b)
	b.Run("read", func(b *testing.B) {
		benchBind(b, func(server *fmock.UnaryServer[labelQuery, []label.Label]) {
			server.BindHandler(bind.Read(s, retrieveNone))
		})
	})
	b.Run("retrieve", func(b *testing.B) {
		benchBind(b, func(server *fmock.UnaryServer[labelQuery, []label.Label]) {
			bind.Retrieve(s, server, retrieveNone)
		})
	})
}
