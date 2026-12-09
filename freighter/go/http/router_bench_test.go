// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package http_test

import (
	"context"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/synnaxlabs/freighter"
	fhttp "github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/errors"
)

// serveBench serves router on a loopback listener until the benchmark ends.
func serveBench(b *testing.B, router *fhttp.Router) address.Address {
	b.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	srv := &http.Server{Handler: router, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := srv.Serve(lis); !errors.Is(err, http.ErrServerClosed) {
			b.Error(err)
		}
	}()
	b.Cleanup(func() {
		if err := srv.Shutdown(context.Background()); err != nil {
			b.Error(err)
		}
		router.Stop()
	})
	return address.Address(lis.Addr().String())
}

func newBenchRouter(b *testing.B) *fhttp.Router {
	b.Helper()
	router, err := fhttp.NewRouter(
		b.Context(),
		fhttp.RouterConfig{Errors: errorCodec()},
	)
	if err != nil {
		b.Fatal(err)
	}
	return router
}

// BenchmarkUnary measures the round trip of a small unary request over loopback, with
// each client on its own goroutine.
func BenchmarkUnary(b *testing.B) {
	for _, clients := range []int{1, 16, 64} {
		b.Run("clients="+strconv.Itoa(clients), func(b *testing.B) {
			router := newBenchRouter(b)
			router.NewUnaryServer[testutil.Request, testutil.Response]("/echo").
				BindHandler(func(
					_ context.Context,
					req testutil.Request,
				) (testutil.Response, error) {
					return testutil.Response(req), nil
				})
			addr := serveBench(b, router) + "/echo"
			client, err := fhttp.NewUnaryClient[testutil.Request, testutil.Response](
				fhttp.UnaryClientConfig{Errors: errorCodec()},
			)
			if err != nil {
				b.Fatal(err)
			}
			req := testutil.Request{ID: 1, Message: "channel"}
			var wg sync.WaitGroup
			b.ResetTimer()
			for c := range clients {
				n := b.N / clients
				if c < b.N%clients {
					n++
				}
				wg.Go(func() {
					for range n {
						if _, err := client.Send(b.Context(), addr, req); err != nil {
							b.Error(err)
							return
						}
					}
				})
			}
			wg.Wait()
		})
	}
}

// BenchmarkStreamWrite measures how fast a client sends 1 KiB messages to a stream
// server, as a frame writer does.
func BenchmarkStreamWrite(b *testing.B) {
	router := newBenchRouter(b)
	received := make(chan int, 1)
	router.NewStreamServer[testutil.Request, testutil.Response]("/write").
		BindHandler(func(
			_ context.Context,
			stream freighter.ServerStream[testutil.Request, testutil.Response],
		) error {
			n := 0
			for {
				if _, err := stream.Receive(); err != nil {
					received <- n
					return nil
				}
				n++
			}
		})
	addr := serveBench(b, router) + "/write"
	client, err := fhttp.NewStreamClient[testutil.Request, testutil.Response](
		fhttp.StreamClientConfig{Codec: json.Codec, Errors: errorCodec()},
	)
	if err != nil {
		b.Fatal(err)
	}
	stream, err := client.Stream(b.Context(), addr)
	if err != nil {
		b.Fatal(err)
	}
	req := testutil.Request{ID: 1, Message: strings.Repeat("x", 1024)}
	b.SetBytes(1024)
	b.ResetTimer()
	for range b.N {
		if err := stream.Send(req); err != nil {
			b.Fatal(err)
		}
	}
	if err := stream.CloseSend(); err != nil {
		b.Fatal(err)
	}
	if n := <-received; n != b.N {
		b.Fatalf("server received %d of %d messages", n, b.N)
	}
}
