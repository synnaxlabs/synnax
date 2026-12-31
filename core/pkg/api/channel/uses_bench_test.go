// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	modbustestutil "github.com/synnaxlabs/synnax/pkg/service/modbus/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/telem"
)

// BenchmarkRetrieveUses measures the retrieve route for a page of channels by key, with
// and without their uses. Each channel of a "page" sits in three schematics, and each
// channel of a "task_page" is a coil of a Modbus read task. The subject can retrieve
// the channels and the records that use them.
func BenchmarkRetrieveUses(b *testing.B) {
	db, layer := openBenchLayer(b)
	retrieve := benchRetrieve(b, db, layer)
	subject := benchSubject(b, db, layer)
	keys := createUsedChannels(b, db, layer)
	run := func(b *testing.B, keys channel.Keys, uses bool) {
		b.Helper()
		b.ReportAllocs()
		for range b.N {
			res, err := retrieve(subject, apichannel.RetrieveRequest{
				Where:       &channel.Where{Key: &filter.Set[channel.Key]{In: keys}},
				IncludeUses: uses,
			})
			if err != nil {
				b.Fatalf("failed to retrieve: %v", err)
			}
			if len(res.Channels) != len(keys) {
				b.Fatalf("expected %d channels, got %d", len(keys), len(res.Channels))
			}
		}
	}
	b.Run("page", func(b *testing.B) { run(b, keys, false) })
	b.Run("page_uses", func(b *testing.B) { run(b, keys, true) })
	read := createReadChannels(b, db, layer)
	for _, count := range []int{1, len(read)} {
		name := fmt.Sprintf("task_page_%d", count)
		b.Run(name, func(b *testing.B) { run(b, read[:count], false) })
		b.Run(name+"_uses", func(b *testing.B) { run(b, read[:count], true) })
	}
	for _, tc := range []struct {
		name  string
		where channel.Where
	}{
		{"key", channel.Where{Key: &filter.Set[channel.Key]{Eq: &keys[0]}}},
		{"name", channel.Where{Handle: &filter.String{Eq: new("bench_used_0")}}},
	} {
		for _, uses := range []bool{false, true} {
			name := tc.name
			if uses {
				name += "_uses"
			}
			b.Run(name, func(b *testing.B) {
				req := apichannel.RetrieveRequest{Where: &tc.where, IncludeUses: uses}
				b.ReportAllocs()
				for b.Loop() {
					res, err := retrieve(subject, req)
					if err != nil {
						b.Fatal(err)
					}
					if len(res.Channels) != 1 || res.Channels[0].Key != keys[0] {
						b.Fatal("expected the first channel")
					}
				}
			})
		}
	}
}

// benchRetrieve returns the retrieve route as the API layer binds it.
func benchRetrieve(
	b *testing.B,
	db *gorp.DB,
	layer *service.Layer,
) freighter.UnaryHandler[apichannel.RetrieveRequest, apichannel.RetrieveResponse] {
	b.Helper()
	svc := openBenchService(b, db, layer)
	binder, err := bind.NewService(bind.ServiceConfig{
		IdempotencySecret: []byte("secret"),
		Holders:           layer.TaskHolders,
		DB:                db,
		RBAC:              layer.RBAC,
		Held:              apiauth.HeldTables(),
	})
	if err != nil {
		b.Fatalf("failed to open the binder: %v", err)
	}
	return bind.Read(binder, svc.Retrieve)
}

// benchSubject returns a context whose subject can retrieve channels, schematics,
// tasks, and Modbus servers.
func benchSubject(b *testing.B, db *gorp.DB, layer *service.Layer) freighter.Context {
	b.Helper()
	u, err := rbactestutil.CreateUser(
		b.Context(), db, layer.RBAC, layer.User, user.User{Name: "bench"},
	)
	if err != nil {
		b.Fatalf("failed to create the user: %v", err)
	}
	if _, err = rbactestutil.Grant(
		b.Context(),
		db,
		layer.RBAC,
		layer.User,
		u.Key,
		[]access.Action{access.ActionRetrieve},
		resource.ID{Type: resource.TypeChannel},
		resource.ID{Type: resource.TypeSchematic},
		resource.ID{Type: resource.TypeTask},
		resource.ID{Type: resource.TypeModbusServer},
	); err != nil {
		b.Fatalf("failed to grant retrieve: %v", err)
	}
	return AuthedCtx(b.Context(), u)
}

// createUsedChannels creates 100 channels and 30 schematics of 10 value symbols each,
// so three schematics hold each channel, and returns the keys of the channels.
func createUsedChannels(b *testing.B, db *gorp.DB, layer *service.Layer) channel.Keys {
	b.Helper()
	ctx := b.Context()
	channels := make([]channel.Channel, 100)
	for i := range channels {
		channels[i] = channel.Channel{
			Handle:     fmt.Sprintf("bench_used_%d", i),
			DataType: telem.Float32T,
			Virtual:  true,
		}
	}
	proj := project.Project{Name: "Bench"}
	if err := db.WithTx(ctx, func(tx gorp.Tx) error {
		if err := layer.Project.NewWriter(tx).Create(ctx, &proj); err != nil {
			return err
		}
		return layer.Channel.NewWriter(tx).CreateMany(ctx, &channels)
	}); err != nil {
		b.Fatalf("failed to create the channels: %v", err)
	}
	keys := channel.KeysFromChannels(channels)
	for i := range 30 {
		sch := schematic.Schematic{Name: fmt.Sprintf("bench_%d", i), Project: &proj.Key}
		for j := range 10 {
			var value schematic.ReadoutNodeConfig
			value.SetDefaults()
			value.Channel = keys[(i*10+j)%len(keys)]
			sch.Nodes = append(sch.Nodes, schematic.Node{
				Key:    fmt.Sprintf("value_%d", j),
				Config: schematic.NodeConfig{Variant: value},
			})
		}
		if err := db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Schematic.NewWriter(tx).Create(ctx, &sch)
		}); err != nil {
			b.Fatalf("failed to create a schematic: %v", err)
		}
	}
	return keys
}

// createReadChannels creates 300 channels and 10 Modbus read tasks of 30 coils each,
// every task on a server of its own, so one task holds each channel. It returns the
// keys of the channels.
func createReadChannels(b *testing.B, db *gorp.DB, layer *service.Layer) channel.Keys {
	b.Helper()
	ctx := b.Context()
	const tasks, coils = 10, 30
	keys, err := channeltestutil.CreateVirtual(ctx, db, layer.Channel, tasks*coils)
	if err != nil {
		b.Fatalf("failed to create the channels: %v", err)
	}
	for held := range slices.Chunk(keys, coils) {
		srv := modbustestutil.NewServer(layer.Rack.EmbeddedKey)
		tsk := modbustestutil.NewReadTask(srv.Key, held[0])
		tsk.Config["channels"] = lo.Map(held, func(key channel.Key, i int) any {
			return map[string]any{
				"type":    "coil",
				"key":     fmt.Sprintf("coil_%d", i),
				"address": i,
				"channel": key,
			}
		})
		if err = db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.Modbus.Servers.NewWriter(tx).Create(ctx, &srv); err != nil {
				return err
			}
			return layer.Task.NewWriter(tx).Create(ctx, &tsk)
		}); err != nil {
			b.Fatalf("failed to create a task: %v", err)
		}
	}
	return keys
}
