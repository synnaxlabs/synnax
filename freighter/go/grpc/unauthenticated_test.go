// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package grpc_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"net"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	fgrpc "github.com/synnaxlabs/freighter/grpc"
	. "github.com/synnaxlabs/freighter/grpc/testutil"
	v1 "github.com/synnaxlabs/freighter/grpc/v1"
	"github.com/synnaxlabs/freighter/testutil"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/encoding/protowire"
)

// partialClient is an HTTP/2 client that can leave a gRPC request unfinished.
type partialClient struct {
	net.Conn
	framer *http2.Framer
	stream uint32
}

func dialPartial(ctx context.Context, addr string) *partialClient {
	GinkgoHelper()
	conn := MustSucceed((&net.Dialer{}).DialContext(ctx, "tcp", addr))
	DeferCleanup(func() { _ = conn.Close() })
	deadline, ok := ctx.Deadline()
	if ok {
		Expect(conn.SetDeadline(deadline)).To(Succeed())
	}
	MustSucceed(conn.Write([]byte(http2.ClientPreface)))
	c := &partialClient{Conn: conn, framer: http2.NewFramer(conn, conn), stream: 1}
	c.framer.ReadMetaHeaders = hpack.NewDecoder(4<<10, nil)
	Expect(c.framer.WriteSettings()).To(Succeed())
	return c
}

// begin sends the headers of a request to method, with token when it is not empty.
func (c *partialClient) begin(method, token string) {
	GinkgoHelper()
	fields := []hpack.HeaderField{
		{Name: ":method", Value: "POST"},
		{Name: ":scheme", Value: "http"},
		{Name: ":path", Value: method},
		{Name: ":authority", Value: "localhost"},
		{Name: "content-type", Value: "application/grpc"},
		{Name: "te", Value: "trailers"},
	}
	if token != "" {
		fields = append(fields, hpack.HeaderField{Name: "authorization", Value: token})
	}
	var block bytes.Buffer
	enc := hpack.NewEncoder(&block)
	enc.SetMaxDynamicTableSizeLimit(0)
	for _, f := range fields {
		Expect(enc.WriteField(f)).To(Succeed())
	}
	c.stream += 2
	Expect(c.framer.WriteHeaders(http2.HeadersFrameParam{
		StreamID:      c.stream,
		BlockFragment: block.Bytes(),
		EndHeaders:    true,
	})).To(Succeed())
}

func (c *partialClient) send(data []byte, end bool) {
	GinkgoHelper()
	Expect(c.framer.WriteData(c.stream, end, data)).To(Succeed())
}

// settle returns when the server has read every frame sent so far.
func (c *partialClient) settle() error {
	if err := c.framer.WritePing(false, [8]byte{1}); err != nil {
		return err
	}
	for {
		frame, err := c.framer.ReadFrame()
		if err != nil {
			return err
		}
		if p, ok := frame.(*http2.PingFrame); ok && p.IsAck() && p.Data == [8]byte{1} {
			return nil
		}
	}
}

// status returns the gRPC status of the last request.
func (c *partialClient) status() (string, error) {
	for {
		frame, err := c.framer.ReadFrame()
		if err != nil {
			return "", err
		}
		h, ok := frame.(*http2.MetaHeadersFrame)
		if !ok || h.StreamID != c.stream {
			continue
		}
		for _, f := range h.Fields {
			if f.Name == "grpc-status" {
				return f.Value, nil
			}
		}
	}
}

var _ = Describe("UnauthenticatedLimits", func() {
	const (
		timeout  = time.Minute
		total    = 8 << 10
		connSize = 2 << 10
		unary    = v1.TestUnaryService_Exec_FullMethodName
		stream   = v1.TestStreamService_Exec_FullMethodName
		token    = "token"
	)
	var (
		clock *timetestutil.Clock
		addr  string
		// started receives when a handler starts, and a value on release ends it.
		started, release chan struct{}
	)
	// request returns an encoded request of size bytes in a gRPC message frame.
	request := func(size int) []byte {
		msg := protowire.AppendTag(nil, 2, protowire.BytesType)
		msg = protowire.AppendString(msg, strings.Repeat("a", size))
		header := make([]byte, 5)
		binary.BigEndian.PutUint32(header[1:], uint32(len(msg)))
		return append(header, msg...)
	}
	BeforeEach(func() {
		clock = timetestutil.NewClock(time.Unix(0, 0))
		started, release = make(chan struct{}, 10), make(chan struct{}, 10)
		authenticate := freighter.MiddlewareFunc(func(
			ctx freighter.Context,
			next freighter.Next,
		) (freighter.Context, error) {
			if v, ok := ctx.Get("authorization"); ok && v == token {
				freighter.Authenticated(ctx)
			}
			return next(ctx)
		})
		hold := func(ctx context.Context) error {
			started <- struct{}{}
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		limits := fgrpc.UnauthenticatedLimits{
			Clock:          clock,
			ReceiveTimeout: timeout,
			TotalSize:      total,
			ConnSize:       connSize,
		}
		addr = string(StartServer(func(reg grpc.ServiceRegistrar, _ *Pool) {
			u := newUnaryServer()
			u.Use(authenticate)
			u.BindHandler(func(
				ctx context.Context,
				_ testutil.Request,
			) (testutil.Response, error) {
				return testutil.Response{}, hold(ctx)
			})
			u.BindTo(reg)
			s := newStreamServer()
			s.Use(authenticate)
			s.BindHandler(func(
				ctx context.Context,
				_ freighter.ServerStream[testutil.Request, testutil.Response],
			) error {
				return hold(ctx)
			})
			s.BindTo(reg)
		}, limits.ServerOptions(insecure.NewCredentials())...))
	})

	It("Should end a request that does not arrive in time", func(ctx SpecContext) {
		c := dialPartial(ctx, addr)
		c.begin(unary, "")
		c.send(request(100)[:50], false)
		Expect(c.settle()).To(Succeed())
		Expect(clock.Pending()).To(Equal(1))
		clock.Advance(timeout)
		Expect(c.status()).To(Equal("4"))
		Expect(started).ToNot(Receive())
	})

	It("Should not limit the time of a handler", func(ctx SpecContext) {
		c := dialPartial(ctx, addr)
		c.begin(unary, "")
		c.send(request(100), true)
		Eventually(started).Should(Receive())
		Expect(clock.Pending()).To(BeZero())
		clock.Advance(timeout)
		release <- struct{}{}
		Expect(c.status()).To(Equal("0"))
	})

	It("Should not limit the time of a stream", func(ctx SpecContext) {
		c := dialPartial(ctx, addr)
		c.begin(stream, "")
		Eventually(started).Should(Receive())
		Expect(clock.Pending()).To(BeZero())
		clock.Advance(timeout)
		release <- struct{}{}
		Expect(c.status()).To(Equal("0"))
	})

	It("Should let a slow request finish after a caller authenticates", func(
		ctx SpecContext,
	) {
		c := dialPartial(ctx, addr)
		release <- struct{}{}
		c.begin(unary, token)
		c.send(request(10), true)
		Expect(c.status()).To(Equal("0"))
		body := request(2 * total)
		c.begin(unary, token)
		c.send(body[:total+1], false)
		Expect(c.settle()).To(Succeed())
		Expect(clock.Pending()).To(BeZero())
		clock.Advance(timeout)
		release <- struct{}{}
		c.send(body[total+1:], true)
		Expect(c.status()).To(Equal("0"))
	})

	Describe("Size", func() {
		// fill holds nearly all of the total size.
		fill := func(ctx context.Context) *partialClient {
			GinkgoHelper()
			c := dialPartial(ctx, addr)
			c.begin(unary, "")
			c.send(request(2 * total)[:total-512], false)
			Expect(c.settle()).To(Succeed())
			return c
		}

		It("Should close a connection that holds more than its part", func(
			ctx SpecContext,
		) {
			first := fill(ctx)
			second := dialPartial(ctx, addr)
			second.begin(unary, "")
			second.send(request(total)[:connSize+512], false)
			Expect(second.settle()).To(HaveOccurred())
			Expect(first.settle()).To(Succeed())
		})

		It("Should take a small request when the total is held", func(
			ctx SpecContext,
		) {
			fill(ctx)
			release <- struct{}{}
			c := dialPartial(ctx, addr)
			c.begin(unary, "")
			c.send(request(connSize/2), true)
			Expect(c.status()).To(Equal("0"))
		})

		It("Should free the bytes of a request that ends", func(ctx SpecContext) {
			first := fill(ctx)
			clock.Advance(timeout)
			Expect(first.status()).To(Equal("4"))
			Expect(fill(ctx).settle()).To(Succeed())
			Expect(first.settle()).To(Succeed())
		})

		It("Should free the bytes of a connection that closes", func(
			ctx SpecContext,
		) {
			first := fill(ctx)
			Expect(first.Close()).To(Succeed())
			// The server stops the timer when it sees the close.
			Eventually(clock.Pending).Should(BeZero())
			Expect(fill(ctx).settle()).To(Succeed())
		})
	})
})
