// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer_test

import (
	"testing"

	"github.com/onsi/gomega"
	freightertestutil "github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/gorp"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	xtestutil "github.com/synnaxlabs/x/testutil"
)

// BenchmarkWriteCommand measures a write of one task command, from its send to its
// place in the relay. A test_connection command needs access on its task, and a browse
// command needs none.
func BenchmarkWriteCommand(b *testing.B) {
	layer, db := openServiceLayer(b)
	api := openService(layer, db)
	ctx := b.Context()
	r := rack.Rack{Name: "Commands rack"}
	t := task.Task{
		Name:   "Kafka scan",
		Type:   "kafka_scan",
		Config: msgpack.EncodedJSON{},
	}
	gomega.Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		if err := layer.Rack.NewWriter(tx).Create(ctx, &r); err != nil {
			return err
		}
		t.Rack = &r.Key
		return layer.Task.NewWriter(tx).Create(ctx, &t)
	})).To(gomega.Succeed())
	fCtx := rootContext(ctx, layer, db)
	key := layer.Task.CommandChannelKey()
	for _, cmdType := range []string{"test_connection", "browse"} {
		b.Run("type="+cmdType, func(b *testing.B) {
			client, server := freightertestutil.NewStreams[
				apiframer.WriterRequest,
				apiframer.WriterResponse,
			](ctx)
			done := make(chan error, 1)
			go func() { done <- api.Write(fCtx, server) }()
			gomega.Expect(client.Send(b.Context(), apiframer.WriterRequest{
				Config: apiframer.WriterConfig{
					ControlSubject: control.WriterSubject{Name: "bench"},
					Keys:           channel.Keys{key},
				},
			})).To(gomega.Succeed())
			gomega.Expect(xtestutil.MustSucceed(client.Receive(b.Context())).Command).
				To(gomega.Equal(svcframer.WriterCommandOpen))
			req := apiframer.WriterRequest{
				Command: svcframer.WriterCommandWrite,
				Frame: frame.NewUnary(key, xtestutil.MustSucceed(
					telem.NewJSONSeries([]any{
						task.Command{Task: t.Key, Type: cmdType, Key: "cmd"},
					}),
				)),
			}
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				if err := client.Send(b.Context(), req); err != nil {
					b.Fatal(err)
				}
			}
			if err := client.CloseSend(); err != nil {
				b.Fatal(err)
			}
			// Write returns once it took each request.
			if err := <-done; err != nil {
				b.Fatal(err)
			}
		})
	}
}
