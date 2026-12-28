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
	"strings"
	"testing"
	"time"

	"github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/retention"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
)

// BenchmarkUnitRules measures the plan of a project with 10,000 stored channels that
// all hold data: with a new name for each channel, first with no retention rule and
// then with one that stays, and with a new rule for all of them.
func BenchmarkUnitRules(b *testing.B) {
	gomega.RegisterTestingT(b)
	const n = 10_000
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
	proj, unit := createRecordedUnit(b, node.DB, l, n)
	renamed := unit
	renamed.Files = maps.Clone(unit.Files)
	for at, text := range renamed.Files {
		renamed.Files[at] = strings.ReplaceAll(text, "bench_", "renamed_")
	}
	benchPlan(b, node.DB, l, "renamed", renamed, n)
	ruled := unit
	ruled.Files = maps.Clone(unit.Files)
	const (
		header = "projects/bench rules/project.json"
		name   = `"name":"Bench rules"`
		rule   = `"retention_version":0,` + name +
			`,"retention":{"keep":"30d","keep_longer":[]}`
	)
	ruled.Files[header] = strings.Replace(unit.Files[header], name, rule, 1)
	benchPlan(b, node.DB, l, "new rule", ruled, 1)
	if err = node.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return l.Retention.NewWriter(tx).Create(ctx, &retention.Rule{
			Target: new(proj.ResourceID()), Keep: new(30 * telem.Day),
		})
	}); err != nil {
		b.Fatalf("failed to create the rule: %v", err)
	}
	renamed.Files[header], renamed.BaseFiles = ruled.Files[header], ruled.Files
	benchPlan(b, node.DB, l, "renamed with a rule", renamed, n)
}

// benchPlan measures the plan of unit, which has the given number of lines.
func benchPlan(
	b *testing.B,
	db *gorp.DB,
	l *service.Layer,
	name string,
	unit session.Unit,
	lines int,
) {
	b.Helper()
	b.Run(name, func(b *testing.B) {
		ctx := b.Context()
		var locked time.Duration
		for b.Loop() {
			read, err := l.Applier.Read(ctx, unit)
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
			if len(res.Lines) != lines {
				b.Fatalf("got %d lines, want %d", len(res.Lines), lines)
			}
		}
		b.ReportMetric(float64(locked.Milliseconds())/float64(b.N), "locked-ms/op")
	})
}

// createRecordedUnit creates a project with n channels that hold data and applies its
// files, which are the base of the unit that it returns.
func createRecordedUnit(
	b *testing.B,
	db *gorp.DB,
	l *service.Layer,
	n int,
) (project.Project, session.Unit) {
	b.Helper()
	ctx := b.Context()
	proj := project.Project{Name: "Bench rules"}
	channels := make([]channel.Channel, n)
	if err := db.WithTx(ctx, func(tx gorp.Tx) error {
		if err := l.Project.NewWriter(tx).Create(ctx, &proj); err != nil {
			return err
		}
		for i := range channels {
			channels[i] = channel.Channel{
				Name:        fmt.Sprintf("bench_%d", i),
				Description: fmt.Sprintf("Channel %d", i),
				DataType:    telem.Float32T,
				Project:     &proj.Key,
			}
		}
		return l.Channel.NewWriter(tx).CreateMany(ctx, &channels)
	}); err != nil {
		b.Fatalf("failed to create the channels: %v", err)
	}
	if err := recordAll(ctx, l, channel.KeysFromChannels(channels)); err != nil {
		b.Fatalf("failed to record data: %v", err)
	}
	tree := session.NewTree(
		ctx, l.ImEx, l.Channel, l.Resource, db, nil, proj.ResourceID(),
	)
	header, err := tree.Header()
	if err != nil {
		b.Fatalf("failed to write the file of the project: %v", err)
	}
	files, err := tree.Files(resource.TypeChannel)
	if err != nil {
		b.Fatalf("failed to write the files: %v", err)
	}
	commit := strings.Repeat("1", 40)
	unit := session.Unit{
		Path:    "projects/bench rules",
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
	return proj, unit
}

// recordAll records two samples in each of keys.
func recordAll(ctx context.Context, l *service.Layer, keys channel.Keys) error {
	w, err := l.Framer.OpenWriter(ctx, framer.WriterConfig{
		Keys:           keys,
		Start:          telem.Now(),
		ArrivalTimed:   new(true),
		ControlSubject: control.Subject{Name: "bench"},
	})
	if err != nil {
		return err
	}
	series := make([]telem.Series, len(keys))
	for i := range series {
		series[i] = telem.NewSeriesV[float32](1, 2)
	}
	if _, err = w.Write(frame.NewMulti(keys, series)); err != nil {
		return err
	}
	if _, _, err = w.Commit(); err != nil {
		return err
	}
	return w.Close()
}
