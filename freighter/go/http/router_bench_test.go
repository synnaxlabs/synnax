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
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"slices"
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

// reportLatency reports the median, 99th percentile, and maximum of latencies.
func reportLatency(b *testing.B, latencies []time.Duration) {
	b.Helper()
	if len(latencies) == 0 {
		return
	}
	slices.Sort(latencies)
	at := func(p float64) float64 {
		return float64(latencies[int(p*float64(len(latencies)-1))].Microseconds())
	}
	b.ReportMetric(at(0.5), "p50-µs")
	b.ReportMetric(at(0.99), "p99-µs")
	b.ReportMetric(at(1), "p100-µs")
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
			latencies := make([][]time.Duration, clients)
			var wg sync.WaitGroup
			b.ResetTimer()
			for c := range clients {
				n := b.N / clients
				if c < b.N%clients {
					n++
				}
				latencies[c] = make([]time.Duration, 0, n)
				wg.Go(func() {
					for range n {
						start := time.Now()
						if _, err := client.Send(b.Context(), addr, req); err != nil {
							b.Error(err)
							return
						}
						latencies[c] = append(latencies[c], time.Since(start))
					}
				})
			}
			wg.Wait()
			b.StopTimer()
			reportLatency(b, slices.Concat(latencies...))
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
					return errors.Skip(err, io.EOF)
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

// BenchmarkStreamEcho measures the round trip of a 1 KiB message through a stream
// server that echoes it back.
func BenchmarkStreamEcho(b *testing.B) {
	router := newBenchRouter(b)
	router.NewStreamServer[testutil.Request, testutil.Response]("/echo").
		BindHandler(func(
			_ context.Context,
			stream freighter.ServerStream[testutil.Request, testutil.Response],
		) error {
			for {
				req, err := stream.Receive()
				if err != nil {
					return errors.Skip(err, io.EOF)
				}
				if err := stream.Send(testutil.Response(req)); err != nil {
					return err
				}
			}
		})
	addr := serveBench(b, router) + "/echo"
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
	latencies := make([]time.Duration, 0, b.N)
	b.ResetTimer()
	for range b.N {
		start := time.Now()
		if err := stream.Send(req); err != nil {
			b.Fatal(err)
		}
		if _, err := stream.Receive(); err != nil {
			b.Fatal(err)
		}
		latencies = append(latencies, time.Since(start))
	}
	b.StopTimer()
	if err := stream.CloseSend(); err != nil {
		b.Fatal(err)
	}
	if _, err := stream.Receive(); !errors.Is(err, io.EOF) {
		b.Fatalf("stream ended with %v", err)
	}
	reportLatency(b, latencies)
}

// postJSON posts body to url and reads the whole response.
func postJSON(ctx context.Context, client *http.Client, url string, body []byte) error {
	req, err := http.NewRequestWithContext(
		ctx, http.MethodPost, url, bytes.NewReader(body),
	)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	_, err = io.Copy(io.Discard, res.Body)
	if err = errors.Combine(err, res.Body.Close()); err != nil {
		return err
	}
	if res.StatusCode != http.StatusOK {
		return errors.Newf("status %d", res.StatusCode)
	}
	return nil
}

// BenchmarkUnaryKeepAlive measures the round trip of a small unary request from
// clients that reuse their connections, as the TypeScript and Python clients do.
func BenchmarkUnaryKeepAlive(b *testing.B) {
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
			url := "http://" + serveBench(b, router).String() + "/echo"
			transport := &http.Transport{MaxIdleConnsPerHost: clients}
			b.Cleanup(transport.CloseIdleConnections)
			client := &http.Client{Transport: transport}
			body, err := json.Codec.Encode(testutil.Request{ID: 1, Message: "channel"})
			if err != nil {
				b.Fatal(err)
			}
			latencies := make([][]time.Duration, clients)
			var wg sync.WaitGroup
			b.ResetTimer()
			for c := range clients {
				n := b.N / clients
				if c < b.N%clients {
					n++
				}
				latencies[c] = make([]time.Duration, 0, n)
				wg.Go(func() {
					for range n {
						start := time.Now()
						if err := postJSON(b.Context(), client, url, body); err != nil {
							b.Error(err)
							return
						}
						latencies[c] = append(latencies[c], time.Since(start))
					}
				})
			}
			wg.Wait()
			b.StopTimer()
			reportLatency(b, slices.Concat(latencies...))
		})
	}
}
