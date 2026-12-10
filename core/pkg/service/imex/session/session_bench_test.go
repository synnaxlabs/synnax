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
	"encoding/json/v2"
	"fmt"
	"testing"
	"time"

	"github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/notation"
	"github.com/synnaxlabs/x/telem"
)

// benchGroups is the number of channel groups that the channels of a bench log sit in.
const benchGroups = 10

// BenchmarkLinks measures the export and the import of one log whose entries link n
// channels in ten groups, through the plain registry that writes raw keys and through
// a session that writes paths, and the impact plan of the file with raw keys. It
// reports the time per link, which stays flat as n grows when each path resolves once.
func BenchmarkLinks(b *testing.B) {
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
	proj := project.Project{Name: "Bench"}
	if err = node.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return l.Project.NewWriter(tx).Create(ctx, &proj)
	}); err != nil {
		b.Fatalf("failed to create the project: %v", err)
	}
	for _, n := range []int{10, 100, 1000} {
		id := createBenchLog(b, node.DB, l, proj.Key, n)
		perLink := func(b *testing.B, f func()) {
			b.Helper()
			b.ReportAllocs()
			start := time.Now()
			for b.Loop() {
				f()
			}
			b.ReportMetric(
				float64(time.Since(start).Nanoseconds())/float64(b.N*n),
				"ns/link",
			)
		}
		for _, paths := range []bool{false, true} {
			name := "keys"
			if paths {
				name = "paths"
			}
			file := exportBenchLog(b, node.DB, l, id, paths)
			b.Run(fmt.Sprintf("export/%s/%d", name, n), func(b *testing.B) {
				perLink(b, func() { exportBenchLog(b, node.DB, l, id, paths) })
			})
			b.Run(fmt.Sprintf("import/%s/%d", name, n), func(b *testing.B) {
				perLink(
					b,
					func() { importBenchLog(b, node.DB, l, proj.Key, file, paths) },
				)
			})
			if !paths {
				b.Run(fmt.Sprintf("plan/keys/%d", n), func(b *testing.B) {
					perLink(b, func() { planBenchLog(b, node.DB, l, proj.Key, file) })
				})
			}
		}
	}
}

// createBenchLog creates n channels spread over benchGroups groups, and a log in proj
// with one entry per channel. It returns the resource ID of the log.
func createBenchLog(
	b *testing.B,
	db *gorp.DB,
	l *service.Layer,
	proj project.Key,
	n int,
) resource.ID {
	b.Helper()
	ctx := b.Context()
	lg := defaults.Fill(log.Log{Name: fmt.Sprintf("Bench %d", n), Project: &proj})
	if err := db.WithTx(ctx, func(tx gorp.Tx) error {
		groups := make([]group.Group, benchGroups)
		for i := range groups {
			groups[i] = group.Group{
				Name:  fmt.Sprintf("bench_%d_%d", n, i),
				Scope: resource.TypeChannel,
			}
			if err := l.Group.NewWriter(tx).Create(ctx, &groups[i]); err != nil {
				return err
			}
		}
		for i := range n {
			ch := channel.Channel{
				Name:     fmt.Sprintf("pt_%d_%d", n, i),
				DataType: telem.Float32T,
				Virtual:  true,
				Group:    new(groups[i%benchGroups].Key),
			}
			if err := l.Channel.NewWriter(tx).Create(ctx, &ch); err != nil {
				return err
			}
			lg.Channels = append(lg.Channels, defaults.Fill(log.ChannelEntry{
				Channel:  ch.Key(),
				Notation: notation.NotationStandard,
			}))
		}
		return l.Log.NewWriter(tx).Create(ctx, &lg)
	}); err != nil {
		b.Fatalf("failed to create the log: %v", err)
	}
	return log.ResourceID(lg.Key)
}

// exportBenchLog exports the log id to file bytes, with paths when paths is true and
// with raw keys otherwise.
func exportBenchLog(
	b *testing.B,
	db *gorp.DB,
	l *service.Layer,
	id resource.ID,
	paths bool,
) []byte {
	b.Helper()
	var (
		env imex.Envelope
		err error
	)
	if paths {
		env, err = session.NewExport(b.Context(), l.ImEx, l.Channel, db, nil).Export(id)
	} else {
		env, err = l.ImEx.Export(b.Context(), db, id)
	}
	if err != nil {
		b.Fatalf("failed to export: %v", err)
	}
	file, err := json.Marshal(env)
	if err != nil {
		b.Fatalf("failed to marshal: %v", err)
	}
	return file
}

// importBenchLog decodes file and writes it into proj in a transaction that it never
// commits, resolving paths through a session when paths is true.
func importBenchLog(
	b *testing.B,
	db *gorp.DB,
	l *service.Layer,
	proj project.Key,
	file []byte,
	paths bool,
) {
	b.Helper()
	ctx := b.Context()
	var env imex.Envelope
	if err := json.Unmarshal(file, &env); err != nil {
		b.Fatalf("failed to unmarshal: %v", err)
	}
	tx := db.OpenTx()
	defer func() {
		if err := tx.Close(); err != nil {
			b.Errorf("failed to close the transaction: %v", err)
		}
	}()
	var (
		write imex.Write
		err   error
	)
	if paths {
		imp := session.NewImport(ctx, l.ImEx, l.Channel, tx, nil)
		if write, err = imp.Decode(env, "Bench.json"); err == nil {
			err = imp.Err()
		}
	} else {
		write, err = l.ImEx.Decode(ctx, env, "Bench.json")
	}
	if err != nil {
		b.Fatalf("failed to decode: %v", err)
	}
	if _, err = write(ctx, tx, imex.ImportOptions{
		Parent: project.ResourceID(proj),
	}); err != nil {
		b.Fatalf("failed to write: %v", err)
	}
}

// planBenchLog plans the import of file into proj through impact, with no picks.
func planBenchLog(
	b *testing.B,
	db *gorp.DB,
	l *service.Layer,
	proj project.Key,
	file []byte,
) {
	b.Helper()
	f := session.File{
		Text: string(file),
		Options: imex.ImportOptions{
			Filename: "Bench.json",
			Parent:   project.ResourceID(proj),
		},
	}
	if _, err := session.PlanImport(
		b.Context(), l.ImEx, l.Channel, db, f, impact.PlanOptions{},
	); err != nil {
		b.Fatalf("failed to plan: %v", err)
	}
}
