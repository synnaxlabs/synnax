// Copyright 2027 Synnax Labs, Inc.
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
	"github.com/synnaxlabs/gorp"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	modbustestutil "github.com/synnaxlabs/synnax/pkg/service/modbus/testutil"
)

// BenchmarkSearchByPoint measures the retrieve route for a search term, with and
// without the match by point, on 30 devices named "DAQ 1" to "DAQ 30" with 80 channels
// each. Each term matches the name of every device in one word.
func BenchmarkSearchByPoint(b *testing.B) {
	db, layer := openBenchLayer(b)
	retrieve := benchRetrieve(b, db, layer)
	subject := benchSubject(b, db, layer)
	createNamedDevices(b, db, layer)
	for _, term := range []string{"valve", "daq", "daq coil"} {
		for _, byPoint := range []bool{false, true} {
			name := term
			if byPoint {
				name += "_by_point"
			}
			b.Run(name, func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if _, err := retrieve(subject, apichannel.RetrieveRequest{
						SearchTerm: term,
						Limit:      new(uint32(100)),
						ByPoint:    byPoint,
					}); err != nil {
						b.Fatalf("failed to search: %v", err)
					}
				}
			})
		}
	}
}

func createNamedDevices(b *testing.B, db *gorp.DB, layer *service.Layer) {
	b.Helper()
	ctx := b.Context()
	const devices, coils = 30, 80
	keys, err := channeltestutil.CreateVirtual(ctx, db, layer.Channel, devices*coils)
	if err != nil {
		b.Fatalf("failed to create the channels: %v", err)
	}
	n := 0
	for held := range slices.Chunk(keys, coils) {
		n++
		srv := modbustestutil.NewServer(layer.Rack.EmbeddedKey)
		srv.Name = fmt.Sprintf("DAQ %d", n)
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
}
