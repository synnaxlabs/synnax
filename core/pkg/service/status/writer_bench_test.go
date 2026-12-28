// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package status_test

import (
	"context"
	"fmt"
	"runtime"
	"testing"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/testutil/memkv"
)

// openBenchService opens a status service on an empty database, and closes both when
// the benchmark ends.
func openBenchService(b *testing.B) (*gorp.DB, *status.Service) {
	b.Helper()
	ctx := b.Context()
	db := gorp.Wrap(memkv.New())
	runCtx, stop := context.WithCancel(ctx)
	ran := make(chan error, 1)
	go func() { ran <- db.Run(runCtx) }()
	b.Cleanup(func() {
		stop()
		if err := <-ran; err != nil && !errors.Is(err, context.Canceled) {
			b.Error(err)
		}
		if err := db.Close(); err != nil {
			b.Error(err)
		}
	})
	labels, err := label.OpenService(ctx, label.ServiceConfig{DB: db})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() {
		if err := labels.Close(); err != nil {
			b.Error(err)
		}
	})
	svc, err := status.OpenService(ctx, status.ServiceConfig{DB: db})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() {
		if err := svc.Close(); err != nil {
			b.Error(err)
		}
	})
	return db, svc
}

// BenchmarkWriterSet measures a set of one status that exists, in a table of the given
// size. Each set gives the status a later time, as a Driver does. The status with the
// earliest time goes first, so each one moves past all the others in time order.
func BenchmarkWriterSet(b *testing.B) {
	for _, size := range []int{100, 1_000, 10_000} {
		b.Run(fmt.Sprintf("statuses=%d", size), func(b *testing.B) {
			ctx := b.Context()
			db, svc := openBenchService(b)
			statuses := make([]status.Status[any], size)
			for i := range statuses {
				statuses[i] = status.Status[any]{
					Key:     fmt.Sprintf("status-%d", i),
					Name:    fmt.Sprintf("Status %d", i),
					Variant: status.VariantSuccess,
					Message: "Driver running",
					Time:    telem.TimeStamp(i + 1),
				}
			}
			if err := db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).SetMany(ctx, &statuses)
			}); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			// The setup leaves garbage, and its collection would otherwise run in the
			// timed loop.
			runtime.GC()
			b.ResetTimer()
			for i := range b.N {
				s := statuses[i%size]
				s.Time = telem.TimeStamp(size + i + 1)
				if err := db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Set(ctx, &s)
				}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkRetrieveOrdered measures a read of the first 50 statuses in an order, from a
// table of the given size. The statuses share the six variants evenly.
func BenchmarkRetrieveOrdered(b *testing.B) {
	variants := []status.Variant{
		status.VariantSuccess, status.VariantInfo, status.VariantWarning,
		status.VariantError, status.VariantLoading, status.VariantDisabled,
	}
	for _, order := range []struct {
		name string
		by   status.Order[any]
	}{
		{name: "name", by: status.OrderByName(gorp.DirectionAsc)},
		{name: "time", by: status.OrderByTime(gorp.DirectionDesc)},
		{name: "variant", by: status.OrderByVariant(gorp.DirectionAsc)},
	} {
		for _, size := range []int{100, 10_000} {
			b.Run(fmt.Sprintf("order=%s/statuses=%d", order.name, size), func(
				b *testing.B,
			) {
				ctx := b.Context()
				db, svc := openBenchService(b)
				statuses := make([]status.Status[any], size)
				for i := range statuses {
					statuses[i] = status.Status[any]{
						Key:     fmt.Sprintf("status-%d", i),
						Name:    fmt.Sprintf("Status %d", i),
						Variant: variants[i%len(variants)],
						Message: "Driver running",
						Time:    telem.TimeStamp(i + 1),
					}
				}
				if err := db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).SetMany(ctx, &statuses)
				}); err != nil {
					b.Fatal(err)
				}
				b.ReportAllocs()
				runtime.GC()
				b.ResetTimer()
				for range b.N {
					var res []status.Status[any]
					if err := svc.NewRetrieve[any]().
						OrderBy(order.by).
						Limit(50).
						Entries(&res).
						Exec(ctx, db); err != nil {
						b.Fatal(err)
					}
					if len(res) != 50 {
						b.Fatalf("read %d statuses, not 50", len(res))
					}
				}
			})
		}
	}
}
