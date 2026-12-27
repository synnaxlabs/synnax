// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package session_test

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/telem"
)

// benchTypes maps each type of record that BenchmarkUnit measures to the function that
// makes the record of proj at the index i.
var benchTypes = map[resource.Type]func(
	ctx context.Context, tx gorp.Tx, l *service.Layer, proj project.Key, i int,
) error{
	resource.TypeLog: func(
		ctx context.Context, tx gorp.Tx, l *service.Layer, proj project.Key, i int,
	) error {
		lg := defaults.Fill(log.Log{
			Name: fmt.Sprintf("bench_%d", i), Project: &proj,
		})
		return l.Log.NewWriter(tx).Create(ctx, &lg)
	},
	resource.TypeChannel: func(
		ctx context.Context, tx gorp.Tx, l *service.Layer, proj project.Key, i int,
	) error {
		ch := channel.Channel{
			Name:        fmt.Sprintf("bench_%d", i),
			Description: fmt.Sprintf("Channel %d", i),
			DataType:    telem.Float32T,
			Virtual:     true,
			Project:     &proj,
		}
		err := l.Channel.NewWriter(tx).Create(ctx, &ch)
		if err != nil || i%10 != 9 {
			return err
		}
		return l.Calculation.NewWriter(tx).Create(ctx, &calculation.Calculation{
			Output:     ch.Key(),
			Expression: fmt.Sprintf("return bench_%d * 2", i-1),
		})
	},
}

// BenchmarkUnit measures the plan of a project with n logs, each in a file of its own,
// or n channels in one file, a tenth of which are calculated, once with no change and
// once with a new name for each. A plan writes what an apply writes, so it also holds
// the write lock as long. It reports the time per record, which stays flat as n grows,
// and the time in the lock.
func BenchmarkUnit(b *testing.B) {
	gomega.RegisterTestingT(b)
	ctx := b.Context()
	node := disttestutil.OpenNode(ctx)
	l, err := svclayer.Open(ctx, node)
	if err != nil {
		b.Fatalf("failed to open the layer: %v", err)
	}
	defer func() {
		if err := l.Close(b.Context()); err != nil {
			b.Errorf("failed to close the layer: %v", err)
		}
		if err := node.Close(); err != nil {
			b.Errorf("failed to close the node: %v", err)
		}
	}()
	for _, t := range slices.Sorted(maps.Keys(benchTypes)) {
		for _, n := range []int{10, 1000, 5000} {
			benchUnit(b, node.DB, l, t, n)
		}
	}
}

func benchUnit(
	b *testing.B,
	db *gorp.DB,
	l *service.Layer,
	t resource.Type,
	n int,
) {
	b.Helper()
	ctx := b.Context()
	unit := createBenchUnit(b, db, l, t, n)
	renamed := unit
	renamed.Files = maps.Clone(unit.Files)
	for at, text := range renamed.Files {
		renamed.Files[at] = strings.ReplaceAll(text, "bench_", "renamed_")
	}
	for _, c := range []struct {
		name  string
		unit  session.Unit
		lines int
	}{{"same", unit, 0}, {"renamed", renamed, n}} {
		b.Run(fmt.Sprintf("%s/%s/%d", t, c.name, n), func(b *testing.B) {
			b.ReportAllocs()
			var locked time.Duration
			start := time.Now()
			for b.Loop() {
				read, err := l.Applier.Read(ctx, c.unit)
				if err != nil {
					b.Fatalf("failed to read the files: %v", err)
				}
				tx := db.OpenTx()
				opened := time.Now()
				res, err := l.Applier.Plan(ctx, tx, read, session.UnitOptions{})
				if err != nil {
					b.Fatalf("failed to plan: %v", err)
				}
				if err = tx.Close(); err != nil {
					b.Fatalf("failed to roll back: %v", err)
				}
				locked += time.Since(opened)
				if len(res.Lines) != c.lines {
					b.Fatalf("got %d lines, want %d", len(res.Lines), c.lines)
				}
			}
			b.ReportMetric(
				float64(time.Since(start).Nanoseconds())/float64(b.N*n), "ns/record",
			)
			b.ReportMetric(
				float64(locked.Milliseconds())/float64(b.N), "locked-ms/op",
			)
		})
	}
}

// createBenchUnit creates a project with n records of type t, applies its files, and
// returns the unit with them as its base.
func createBenchUnit(
	b *testing.B,
	db *gorp.DB,
	l *service.Layer,
	t resource.Type,
	n int,
) session.Unit {
	b.Helper()
	ctx := b.Context()
	proj := project.Project{Name: fmt.Sprintf("Bench %s %d", t, n)}
	if err := db.WithTx(ctx, func(tx gorp.Tx) error {
		if err := l.Project.NewWriter(tx).Create(ctx, &proj); err != nil {
			return err
		}
		for i := range n {
			if err := benchTypes[t](ctx, tx, l, proj.Key, i); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		b.Fatalf("failed to create the project: %v", err)
	}
	tree := session.NewTree(
		ctx, l.ImEx, l.Channel, l.Resource, db, nil, proj.ResourceID(),
	)
	header, err := tree.Header()
	if err != nil {
		b.Fatalf("failed to write the file of the project: %v", err)
	}
	files, err := tree.Files(t)
	if err != nil {
		b.Fatalf("failed to write the files: %v", err)
	}
	commit := strings.Repeat("1", 40)
	unit := session.Unit{
		Path:    fmt.Sprintf("projects/bench %s %d", t, n),
		Project: &proj.Key,
		Files:   contents(append(files, header)),
		Commit:  commit,
	}
	read, err := l.Applier.Read(ctx, unit)
	if err != nil {
		b.Fatalf("failed to read the files: %v", err)
	}
	if err = db.WithTx(ctx, func(tx gorp.Tx) error {
		_, err := l.Applier.Apply(ctx, tx, read, session.UnitOptions{})
		return err
	}); err != nil {
		b.Fatalf("failed to apply: %v", err)
	}
	unit.Base, unit.BaseFiles = &commit, unit.Files
	return unit
}
