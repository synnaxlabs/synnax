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
	"fmt"
	"runtime"
	"testing"

	"github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/telem"
)

// benchServices opens a calculation service over a fresh node, with a virtual input
// channel named bench_input and a stored one named bench_stored that holds 17 samples.
func benchServices(b *testing.B) (*calculation.Service, *gorp.DB) {
	b.Helper()
	gomega.RegisterTestingT(b)
	node := testutil.OpenNode(b.Context())
	statuses, err := status.OpenService(b.Context(), status.ServiceConfig{DB: node.DB})
	if err != nil {
		b.Fatalf("failed to open status service: %v", err)
	}
	groups, err := group.OpenService(b.Context(), group.ServiceConfig{
		DB:        node.DB,
		NameRules: channeltestutil.NameRules(),
	})
	if err != nil {
		b.Fatalf("failed to open group service: %v", err)
	}
	channels, err := channel.OpenService(b.Context(), channel.ServiceConfig{
		Channel: node.Channel,
		TS:      node.Storage.TS,
		Framer:  node.Framer,
		DB:      node.DB,
		HostKey: node.Identity.HostKey,
		Status:  statuses,
		Group:   groups,
	})
	if err != nil {
		b.Fatalf("failed to open channel service: %v", err)
	}
	svc, err := calculation.OpenService(b.Context(), calculation.ServiceConfig{
		DB:      node.DB,
		Channel: channels,
		Framer:  node.Framer,
	})
	if err != nil {
		b.Fatalf("failed to open calculation service: %v", err)
	}
	b.Cleanup(func() {
		if err := (io.MultiCloser{node, svc, channels, groups, statuses}).Close(); err != nil {
			b.Errorf("failed to close: %v", err)
		}
	})
	input := channel.Channel{
		Name:     "bench_input",
		DataType: telem.Float32T,
		Virtual:  true,
	}
	index := channel.Channel{
		Name:     "bench_stored_time",
		DataType: telem.TimestampT,
		IsIndex:  true,
	}
	stored := channel.Channel{Name: "bench_stored", DataType: telem.Float32T}
	if err := node.DB.WithTx(b.Context(), func(tx gorp.Tx) error {
		w := channels.NewWriter(tx)
		if err := w.Create(b.Context(), &input); err != nil {
			return err
		}
		if err := w.Create(b.Context(), &index); err != nil {
			return err
		}
		stored.LocalIndex = index.LocalKey
		return w.Create(b.Context(), &stored)
	}); err != nil {
		b.Fatalf("failed to create inputs: %v", err)
	}
	stamps := make([]telem.TimeStamp, 17)
	for i := range stamps {
		stamps[i] = telem.TimeStamp(i+1) * telem.SecondTS
	}
	w, err := node.Framer.OpenWriter(b.Context(), writer.Config{
		Keys:           channel.Keys{index.Key()},
		Start:          stamps[0],
		Sync:           new(true),
		ControlSubject: control.Subject{Name: "bench_stored"},
	})
	if err != nil {
		b.Fatalf("failed to open writer: %v", err)
	}
	if _, err = w.Write(
		frame.NewUnary(index.Key(), telem.NewSeriesV(stamps...)),
	); err != nil {
		b.Fatalf("failed to write samples: %v", err)
	}
	if _, _, err = w.Commit(); err != nil {
		b.Fatalf("failed to commit samples: %v", err)
	}
	if err = w.Close(); err != nil {
		b.Fatalf("failed to close writer: %v", err)
	}
	return svc, node.DB
}

// createOutputs creates count calculations of bench_input with outputs, and returns
// their keys.
func createOutputs(
	b *testing.B,
	svc *calculation.Service,
	db *gorp.DB,
	count int,
) []calculation.Key {
	b.Helper()
	keys := make([]calculation.Key, count)
	for i := range keys {
		c := calculation.Calculation{Expression: "return bench_input * 2"}
		if err := db.WithTx(b.Context(), func(tx gorp.Tx) error {
			_, err := svc.NewWriter(tx).CreateOutput(
				b.Context(),
				&c,
				channel.Channel{Name: fmt.Sprintf("bench_output_%d", i)},
			)
			return err
		}); err != nil {
			b.Fatalf("failed to create calculation: %v", err)
		}
		keys[i] = c.Key
	}
	return keys
}

// BenchmarkCreateOutput measures a create of one calculation and the output it makes,
// one transaction each.
func BenchmarkCreateOutput(b *testing.B) {
	svc, db := benchServices(b)
	names := make([]string, b.N)
	for i := range names {
		names[i] = fmt.Sprintf("bench_output_%d", i)
	}
	runtime.GC()
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		c := calculation.Calculation{Expression: "return bench_input * 2"}
		if err := db.WithTx(b.Context(), func(tx gorp.Tx) error {
			_, err := svc.NewWriter(tx).
				CreateOutput(b.Context(), &c, channel.Channel{Name: names[i]})
			return err
		}); err != nil {
			b.Fatalf("failed to create calculation: %v", err)
		}
	}
}

// BenchmarkDelete measures a delete of one calculation, one transaction each.
func BenchmarkDelete(b *testing.B) {
	svc, db := benchServices(b)
	keys := createOutputs(b, svc, db, b.N)
	runtime.GC()
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		if err := db.WithTx(b.Context(), func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Delete(b.Context(), keys[i])
		}); err != nil {
			b.Fatalf("failed to delete calculation: %v", err)
		}
	}
}

// setExpression returns an action that sets the expression.
func setExpression(expression string) calculation.Action {
	return calculation.NewSetExpressionAction(
		calculation.SetExpressionPayload{Expression: expression},
	)
}

// setOperations returns an action that sets the operations.
func setOperations(ops []calculation.Operation) calculation.Action {
	return calculation.NewSetAction(calculation.SetPayload{
		Path:  []string{"operations"},
		Value: ops,
	})
}

// BenchmarkApply measures an edit of the expression or the operations of count
// calculations in one transaction, and an edit that changes neither. The stored edit
// reads a channel that stores its samples, so each save of an automatic primary reads
// them. Each iteration alternates between two values.
func BenchmarkApply(b *testing.B) {
	avg := calculation.AvgOperation{Duration: new(telem.Second)}
	edits := map[string][2]calculation.Action{
		"expression": {
			setExpression("return bench_input * 3"),
			setExpression("return bench_input * 2"),
		},
		"operations": {
			setOperations([]calculation.Operation{{Variant: avg}}),
			setOperations([]calculation.Operation{}),
		},
		"unchanged": {
			setExpression("return bench_input * 2"),
			setExpression("return bench_input * 2"),
		},
		"stored": {
			setExpression("return bench_stored * 3"),
			setExpression("return bench_stored * 2"),
		},
	}
	for _, name := range []string{"expression", "operations", "unchanged", "stored"} {
		for _, count := range []int{1, 100} {
			b.Run(fmt.Sprintf("%s/count=%d", name, count), func(b *testing.B) {
				svc, db := benchServices(b)
				keys := createOutputs(b, svc, db, count)
				runtime.GC()
				b.ReportAllocs()
				b.ResetTimer()
				for i := range b.N {
					edit := edits[name][i%2]
					if err := db.WithTx(b.Context(), func(tx gorp.Tx) error {
						w := svc.NewWriter(tx)
						for _, key := range keys {
							if _, err := w.Apply(b.Context(), key, edit); err != nil {
								return err
							}
						}
						return nil
					}); err != nil {
						b.Fatalf("failed to apply: %v", err)
					}
				}
			})
		}
	}
}
