// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer_test

import (
	"bytes"
	"context"
	"io"
	"runtime"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/gorp"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/codec"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	httpframer "github.com/synnaxlabs/synnax/pkg/transport/http/framer"
	"github.com/synnaxlabs/x/telem"
)

// float32Resolver resolves each channel as a float32 channel.
type float32Resolver struct{}

var _ codec.ChannelResolver = float32Resolver{}

func (float32Resolver) RetrieveDataTypes(
	_ context.Context,
	keys channel.Keys,
) ([]telem.DataType, error) {
	dataTypes := make([]telem.DataType, len(keys))
	for i := range dataTypes {
		dataTypes[i] = telem.Float32T
	}
	return dataTypes, nil
}

func (float32Resolver) RetrieveName(context.Context, channel.Key) string { return "" }

// updatingStream is the server end of a stream whose client opens on keys and sends
// updates key updates, and then one more with an ack request for each value of last.
// Each message passes through the codec of the WebSocket transport.
type updatingStream struct {
	// ended closes when the spec ends.
	ended   <-chan struct{}
	codec   *httpframer.Codec
	keys    channel.Keys
	updates int
	// acked asks for an ack of each update.
	acked bool
	// received is the number of requests that the Core took.
	received int
	// taken closes when the Core asks for the request after the updates.
	taken chan struct{}
	last  chan struct{}
	// acks gets a value for each ack.
	acks chan struct{}
}

func (s *updatingStream) Receive(
	context.Context,
) (apiframer.StreamerRequest, error) {
	if s.received == s.updates+1 {
		close(s.taken)
	}
	ack := s.acked && s.received > 0
	if s.received > s.updates {
		select {
		case <-s.ended:
			return apiframer.StreamerRequest{}, context.Canceled
		case _, ok := <-s.last:
			if !ok {
				return apiframer.StreamerRequest{}, io.EOF
			}
			ack = true
		}
	}
	s.received++
	msg := http.WSMessage[apiframer.StreamerRequest]{Type: http.WSMessageTypeData}
	msg.Payload.Keys, msg.Payload.AckRequested = s.keys, ack
	data, err := s.codec.Encode(msg)
	if err != nil {
		return apiframer.StreamerRequest{}, err
	}
	var decoded http.WSMessage[apiframer.StreamerRequest]
	err = s.codec.Decode(data, &decoded)
	return decoded.Payload, err
}

func (s *updatingStream) Send(
	_ context.Context,
	res apiframer.StreamerResponse,
) error {
	msg := http.WSMessage[apiframer.StreamerResponse]{
		Type:    http.WSMessageTypeData,
		Payload: res,
	}
	if err := s.codec.EncodeStream(&bytes.Buffer{}, msg); err != nil {
		return err
	}
	if res.Ack {
		s.acks <- struct{}{}
	}
	return nil
}

// maxGrowth is more than a stream holds for a few key updates of the specs, and much
// less than for all of them.
const maxGrowth = 8 * telem.Megabyte

// heapInUse returns the bytes of the live objects.
func heapInUse() telem.Size {
	// The second collection frees what the first one finalized.
	runtime.GC()
	runtime.GC()
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	return telem.Size(stats.HeapAlloc)
}

var _ = Describe("Key updates of a quiet stream", func() {
	DescribeTable("Should hold no keys of the updates before the last", func(
		ctx SpecContext,
		acked bool,
	) {
		const updates = 1000
		channels := make([]channel.Channel, 500)
		for i := range channels {
			channels[i] = channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Channel.NewWriter(tx).CreateMany(ctx, &channels)
		})).To(Succeed())
		stream := &updatingStream{
			ended:   ctx.Done(),
			codec:   httpframer.NewCodec(ctx, codec.NewDynamic(float32Resolver{})),
			keys:    channel.KeysFromChannels(channels),
			updates: updates,
			acked:   acked,
			taken:   make(chan struct{}),
			last:    make(chan struct{}),
			acks:    make(chan struct{}, updates+1),
		}
		before := heapInUse()
		done := make(chan error, 1)
		go func() { done <- apiSvc.Stream(rootCtx(ctx), stream) }()
		Eventually(ctx, stream.taken).Should(BeClosed())
		Expect(heapInUse()).To(BeNumerically("<", before+maxGrowth))
		stream.last <- struct{}{}
		acks := 1
		if acked {
			acks += updates
		}
		for range acks {
			Eventually(ctx, stream.acks).Should(Receive())
		}
		Expect(heapInUse()).To(BeNumerically("<", before+maxGrowth))
		close(stream.last)
		Eventually(ctx, done).Should(Receive(Succeed()))
	},
		Entry("with no acks", SpecTimeout(time.Minute), false),
		Entry("with an ack of each update", SpecTimeout(time.Minute), true),
	)
})
