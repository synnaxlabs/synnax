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
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/defaults"
)

// BenchmarkUnit measures the plan of a project with n logs, once with no change, and
// once with a new name in each file. A plan writes what an apply writes, so it also
// holds the write lock as long. It reports the time per record, which stays flat as n
// grows.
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
	for _, n := range []int{10, 1000, 5000} {
		benchUnit(b, node.DB, l, n)
	}
}

func benchUnit(b *testing.B, db *gorp.DB, l *service.Layer, n int) {
	b.Helper()
	ctx := b.Context()
	unit := createBenchUnit(b, db, l, n)
	renamed := unit
	renamed.Files = maps.Clone(unit.Files)
	for at, text := range renamed.Files {
		renamed.Files[at] = strings.Replace(text, `"Bench log`, `"Renamed log`, 1)
	}
	for _, c := range []struct {
		name  string
		unit  session.Unit
		lines int
	}{{"same", unit, 0}, {"renamed", renamed, n}} {
		b.Run(fmt.Sprintf("%s/%d", c.name, n), func(b *testing.B) {
			b.ReportAllocs()
			start := time.Now()
			for b.Loop() {
				read, err := l.Applier.Read(c.unit)
				if err != nil {
					b.Fatalf("failed to read the files: %v", err)
				}
				tx := db.OpenTx()
				res, err := l.Applier.Plan(ctx, tx, read, session.UnitOptions{})
				if err != nil {
					b.Fatalf("failed to plan: %v", err)
				}
				if err = tx.Close(); err != nil {
					b.Fatalf("failed to roll back: %v", err)
				}
				if len(res.Lines) != c.lines {
					b.Fatalf("got %d lines, want %d", len(res.Lines), c.lines)
				}
			}
			b.ReportMetric(
				float64(time.Since(start).Nanoseconds())/float64(b.N*n), "ns/record",
			)
		})
	}
}

// createBenchUnit creates a project with n logs, applies its files, and returns the
// unit with them as its base.
func createBenchUnit(
	b *testing.B,
	db *gorp.DB,
	l *service.Layer,
	n int,
) session.Unit {
	b.Helper()
	ctx := b.Context()
	proj := project.Project{Name: fmt.Sprintf("Bench %d", n)}
	if err := db.WithTx(ctx, func(tx gorp.Tx) error {
		if err := l.Project.NewWriter(tx).Create(ctx, &proj); err != nil {
			return err
		}
		for i := range n {
			lg := defaults.Fill(log.Log{
				Name: fmt.Sprintf("Bench log %d", i), Project: &proj.Key,
			})
			if err := l.Log.NewWriter(tx).Create(ctx, &lg); err != nil {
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
	files, err := tree.Files(resource.TypeLog)
	if err != nil {
		b.Fatalf("failed to write the files: %v", err)
	}
	commit := strings.Repeat("1", 40)
	unit := session.Unit{
		Path:    fmt.Sprintf("projects/bench %d", n),
		Project: &proj.Key,
		Files:   contents(append(files, header)),
		Commit:  commit,
	}
	read, err := l.Applier.Read(unit)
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
