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

	fmock "github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/label"
)

func retrieveNone(context.Context, bind.Snapshot, labelQuery) ([]label.Label, error) {
	return nil, nil
}

// benchBind times each call of bind and reports its P50, P99, and P100.
func benchBind(
	b *testing.B,
	bindTo func(*fmock.UnaryServer[labelQuery, []label.Label]),
) {
	b.Helper()
	server := fmock.NewNetwork[labelQuery, []label.Label]().UnaryServer("")
	latencies := make([]time.Duration, 0, b.N)
	for b.Loop() {
		start := time.Now()
		bindTo(server)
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

func BenchmarkBindRetrieve(b *testing.B) {
	s := &bind.Service{}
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
