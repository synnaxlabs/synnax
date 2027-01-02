// Copyright 2027 Synnax Labs, Inc.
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
	"io"
	"net"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/freighter"
	fgrpc "github.com/synnaxlabs/freighter/grpc"
	. "github.com/synnaxlabs/freighter/grpc/testutil"
	v1 "github.com/synnaxlabs/freighter/grpc/testutil/v1"
	"github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/x/errors"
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
	// block is where headers encodes a header block.
	block   bytes.Buffer
	headers *hpack.Encoder
}

// beClosed matches the error of a client whose connection the server closed. The code
// of a reset depends on the platform, so it matches each socket error but a timeout.
func beClosed() types.GomegaMatcher {
	return Or(
		MatchError(io.EOF),
		Satisfy(func(err error) bool {
			op, ok := errors.AsType[*net.OpError](err)
			return ok && !op.Timeout()
		}),
	)
}

func dialPartial(ctx context.Context, addr string) *partialClient {
	GinkgoHelper()
	conn := MustSucceed((&net.Dialer{}).DialContext(ctx, "tcp", addr))
	DeferCleanup(func() {
		// Some specs close the connection.
		Expect(errors.Skip(conn.Close(), net.ErrClosed)).To(Succeed())
	})
	deadline, ok := ctx.Deadline()
	if ok {
		Expect(conn.SetDeadline(deadline)).To(Succeed())
	}
	MustSucceed(conn.Write([]byte(http2.ClientPreface)))
	c := &partialClient{Conn: conn, framer: http2.NewFramer(conn, conn), stream: 1}
	c.framer.ReadMetaHeaders = hpack.NewDecoder(4<<10, nil)
	c.headers = hpack.NewEncoder(&c.block)
	Expect(c.framer.WriteSettings()).To(Succeed())
	return c
}

// begin sends the headers of a request to method, with token when it is not empty.
func (c *partialClient) begin(method, token string) {
	GinkgoHelper()
	c.beginHeaders(method, token, true)
}

// beginHeaders is begin, but it leaves the headers unfinished when end is false.
func (c *partialClient) beginHeaders(method, token string, end bool) {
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
	c.block.Reset()
	for _, f := range fields {
		Expect(c.headers.WriteField(f)).To(Succeed())
	}
	c.stream += 2
	Expect(c.framer.WriteHeaders(http2.HeadersFrameParam{
		StreamID:      c.stream,
		BlockFragment: c.block.Bytes(),
		EndHeaders:    end,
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
		timeout    = time.Minute
		headerSize = 1536
		total      = 8 << 10
		connSize   = 2 << 10
		unary      = v1.TestUnaryService_Exec_FullMethodName
		stream     = v1.TestStreamService_Exec_FullMethodName
		token      = "token"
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
		// The first byte says that the message is not compressed.
		framed := append(make([]byte, 0, 5+len(msg)), 0)
		framed = binary.BigEndian.AppendUint32(framed, uint32(len(msg)))
		return append(framed, msg...)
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
			HeaderSize:     headerSize,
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

	It("Should not limit the request of an authenticated caller", func(
		ctx SpecContext,
	) {
		c := dialPartial(ctx, addr)
		body := request(2 * total)
		c.begin(unary, token)
		c.send(body[:10], false)
		Expect(c.settle()).To(Succeed())
		Eventually(clock.Pending).Should(BeZero())
		clock.Advance(timeout)
		c.send(body[10:], true)
		release <- struct{}{}
		Expect(c.status()).To(Equal("0"))
	})

	It("Should not limit a later request on the connection of an authenticated caller",
		func(ctx SpecContext) {
			c := dialPartial(ctx, addr)
			release <- struct{}{}
			c.begin(unary, token)
			c.send(request(100), true)
			Expect(c.status()).To(Equal("0"))
			body := request(2 * total)
			c.begin(unary, "")
			c.send(body[:len(body)-10], false)
			Expect(c.settle()).To(Succeed())
			Expect(clock.Pending()).To(BeZero())
			clock.Advance(timeout)
			release <- struct{}{}
			c.send(body[len(body)-10:], true)
			Expect(c.status()).To(Equal("0"))
		},
	)

	It("Should refuse a request with headers over the limit", func(ctx SpecContext) {
		c := dialPartial(ctx, addr)
		c.begin(unary, strings.Repeat("a", headerSize))
		var reset *http2.RSTStreamFrame
		for reset == nil {
			reset, _ = MustSucceed(c.framer.ReadFrame()).(*http2.RSTStreamFrame)
		}
		Expect(reset.StreamID).To(Equal(c.stream))
		Expect(reset.ErrCode).To(Equal(http2.ErrCodeFrameSize))
	})

	It("Should close a connection with unfinished headers over the limit", func(
		ctx SpecContext,
	) {
		c := dialPartial(ctx, addr)
		c.beginHeaders(unary, strings.Repeat("a", headerSize), false)
		Expect(c.framer.WriteContinuation(c.stream, false, []byte{0x82})).To(Succeed())
		_, err := c.status()
		Expect(err).To(beClosed())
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
			Expect(second.settle()).To(beClosed())
			Expect(first.settle()).To(Succeed())
		})

		It("Should count the decoded size of compressed headers", func(
			ctx SpecContext,
		) {
			fill(ctx)
			c := dialPartial(ctx, addr)
			// The second request takes only some bytes on the connection.
			c.begin(unary, strings.Repeat("a", connSize/3))
			c.begin(unary, strings.Repeat("a", connSize/3))
			Expect(c.status()).To(Equal("8"))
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
