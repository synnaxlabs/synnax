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
	"encoding/json/v2"
	"fmt"
	"strconv"
	"testing"
	"time"
	"uuid"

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
	opcua "github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/notation"
	"github.com/synnaxlabs/x/telem"
)

// benchGroups is the number of channel groups that the channels of a bench log sit in.
const benchGroups = 10

// sharedKeys is the number of channels that the value nodes of a bench schematic show.
const sharedKeys = 10

// BenchmarkLinks measures the export and the import of one log whose entries link n
// channels in ten groups, through the plain registry that writes raw keys and through
// a session that writes paths, and the impact plan of the file with raw keys. It also
// plans a raw-key schematic of n value nodes that show only sharedKeys channels, whose
// plan has sharedKeys entries. It reports the time per link, which stays flat as n
// grows when each path resolves once.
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
		benchLinks(b, node.DB, l, proj.Key, n)
	}
}

// benchLinks runs the sub-benchmarks of BenchmarkLinks for n links.
func benchLinks(
	b *testing.B,
	db *gorp.DB,
	l *service.Layer,
	proj project.Key,
	n int,
) {
	b.Helper()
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
	id := createBenchLog(b, db, l, proj, n)
	for _, paths := range []bool{false, true} {
		name := "keys"
		if paths {
			name = "paths"
		}
		file := exportBenchFile(b, db, l, id, paths)
		b.Run(fmt.Sprintf("export/%s/%d", name, n), func(b *testing.B) {
			perLink(b, func() { exportBenchFile(b, db, l, id, paths) })
		})
		b.Run(fmt.Sprintf("import/%s/%d", name, n), func(b *testing.B) {
			perLink(b, func() { importBenchFile(b, db, l, proj, file, paths) })
		})
		if !paths {
			b.Run(fmt.Sprintf("plan/keys/%d", n), func(b *testing.B) {
				perLink(b, func() { planBenchFile(b, db, l, proj, file) })
			})
		}
	}
	shared := exportBenchFile(b, db, l, createBenchSchematic(b, db, l, proj, n), false)
	b.Run(fmt.Sprintf("import/shared/%d", n), func(b *testing.B) {
		perLink(b, func() { importBenchFile(b, db, l, proj, shared, false) })
	})
	b.Run(fmt.Sprintf("plan/shared/%d", n), func(b *testing.B) {
		perLink(b, func() { planBenchFile(b, db, l, proj, shared) })
	})
}

// benchTasks is the number of tasks that share the nodes of a bench server.
const benchTasks = 10

// BenchmarkTaskFiles measures the task files of a project tree, where benchTasks tasks
// each read a share of the n nodes of one OPC UA server. The whole files hold each
// channel, and the wired files leave out the ones that the server holds.
func BenchmarkTaskFiles(b *testing.B) {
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
	for _, n := range []int{100, 1000} {
		owner := project.ResourceID(createBenchTasks(b, node.DB, l, n))
		for name, wired := range map[string]config.WiredFunc{
			"whole": nil,
			"wired": l.TaskWired,
		} {
			b.Run(fmt.Sprintf("%s/%d", name, n), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					files, err := session.NewTree(
						ctx, l.ImEx, l.Channel, l.Resource, wired, node.DB, nil, owner,
					).Files(resource.TypeTask)
					if err != nil {
						b.Fatalf("failed to export: %v", err)
					}
					if len(files) != benchTasks {
						b.Fatalf("exported %d files", len(files))
					}
				}
			})
		}
	}
}

// createBenchTasks creates a project with an OPC UA server of n nodes and the
// benchTasks tasks that read them. It returns the key of the project.
func createBenchTasks(
	b *testing.B,
	db *gorp.DB,
	l *service.Layer,
	n int,
) project.Key {
	b.Helper()
	ctx := b.Context()
	proj := project.Project{Name: fmt.Sprintf("Bench %d", n)}
	if err := db.WithTx(ctx, func(tx gorp.Tx) error {
		if err := l.Project.NewWriter(tx).Create(ctx, &proj); err != nil {
			return err
		}
		keys, err := createBenchChannels(ctx, tx, l, fmt.Sprintf("nodes_%d", n), n)
		if err != nil {
			return err
		}
		srv := opcua.Server{
			Rack: l.Rack.EmbeddedKey, Name: "Bench PLC", Project: &proj.Key,
		}
		srv.Connection.Endpoint = "opc.tcp://bench:4840"
		channels := make([][]any, benchTasks)
		for i, k := range keys {
			at := fmt.Sprintf("nsu=urn:plc;i=%d", i+1)
			srv.Reads = append(srv.Reads, opcua.Read{
				Key: strconv.Itoa(i), Node: at, Channel: k,
			})
			channels[i%benchTasks] = append(channels[i%benchTasks], map[string]any{
				"key": strconv.Itoa(i), "node_id": at, "channel": k,
			})
		}
		srv = defaults.Fill(srv)
		if err = l.OPCUA.Servers.NewWriter(tx).Create(ctx, &srv); err != nil {
			return err
		}
		for i, entries := range channels {
			if err = l.Task.NewWriter(tx).Create(ctx, &task.Task{
				Name:    fmt.Sprintf("Bench %d", i),
				Type:    "opc_read",
				Project: &proj.Key,
				Rack:    new(l.Rack.EmbeddedKey),
				Config: msgpack.EncodedJSON{
					"device": srv.Key.String(), "channels": entries,
				},
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		b.Fatalf("failed to create the tasks: %v", err)
	}
	return proj.Key
}

// createBenchChannels creates n channels named after name in tx, spread over
// benchGroups groups.
func createBenchChannels(
	ctx context.Context,
	tx gorp.Tx,
	l *service.Layer,
	name string,
	n int,
) ([]channel.Key, error) {
	groups := make([]group.Group, benchGroups)
	for i := range groups {
		groups[i] = group.Group{
			Name:  fmt.Sprintf("bench_%s_%d", name, i),
			Scope: resource.TypeChannel,
		}
		if err := l.Group.NewWriter(tx).Create(ctx, &groups[i]); err != nil {
			return nil, err
		}
	}
	keys := make([]channel.Key, n)
	for i := range keys {
		ch := channel.Channel{
			Name:     fmt.Sprintf("pt_%s_%d", name, i),
			DataType: telem.Float32T,
			Virtual:  true,
			Group:    new(groups[i%benchGroups].Key),
		}
		if err := l.Channel.NewWriter(tx).Create(ctx, &ch); err != nil {
			return nil, err
		}
		keys[i] = ch.Key()
	}
	return keys, nil
}

// createBenchLog creates n channels and a log in proj with one entry per channel. It
// returns the resource ID of the log.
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
		keys, err := createBenchChannels(ctx, tx, l, strconv.Itoa(n), n)
		if err != nil {
			return err
		}
		for _, k := range keys {
			lg.Channels = append(lg.Channels, defaults.Fill(log.ChannelEntry{
				Channel:  k,
				Notation: notation.NotationStandard,
			}))
		}
		return l.Log.NewWriter(tx).Create(ctx, &lg)
	}); err != nil {
		b.Fatalf("failed to create the log: %v", err)
	}
	return log.ResourceID(lg.Key)
}

// createBenchSchematic creates sharedKeys channels and a schematic in proj with n value
// nodes that show them in turn. It returns the resource ID of the schematic.
func createBenchSchematic(
	b *testing.B,
	db *gorp.DB,
	l *service.Layer,
	proj project.Key,
	n int,
) resource.ID {
	b.Helper()
	ctx := b.Context()
	sch := schematic.Schematic{Name: fmt.Sprintf("Bench %d", n), Project: &proj}
	if err := db.WithTx(ctx, func(tx gorp.Tx) error {
		keys, err := createBenchChannels(
			ctx, tx, l, fmt.Sprintf("shared_%d", n), sharedKeys,
		)
		if err != nil {
			return err
		}
		for i := range n {
			var value schematic.ReadoutNodeConfig
			value.SetDefaults()
			value.Channel = keys[i%sharedKeys]
			sch.Nodes = append(sch.Nodes, schematic.Node{
				Key:    fmt.Sprintf("value_%d", i),
				Config: schematic.NodeConfig{Variant: value},
			})
		}
		return l.Schematic.NewWriter(tx).Create(ctx, &sch)
	}); err != nil {
		b.Fatalf("failed to create the schematic: %v", err)
	}
	return schematic.ResourceID(sch.Key)
}

// exportBenchFile exports the record id to file bytes, with paths when paths is true
// and with raw keys otherwise.
func exportBenchFile(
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

// importBenchFile decodes file and writes it into proj in a transaction that it never
// commits, resolving paths through a session when paths is true.
func importBenchFile(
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
		imp := session.NewImport(ctx, l.ImEx, l.Channel, tx, uuid.Nil(), nil)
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

// planBenchFile plans the import of file into proj through impact, with no picks.
func planBenchFile(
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
		b.Context(), l.ImEx, l.Channel, l.Resource, db, f, impact.PlanOptions{},
	); err != nil {
		b.Fatalf("failed to plan: %v", err)
	}
}
