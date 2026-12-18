// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package server_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json/v2"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	fgrpc "github.com/synnaxlabs/freighter/grpc"
	fhttp "github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/synnax/pkg/security"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/security/cert/auto"
	"github.com/synnaxlabs/synnax/pkg/security/testutil"
	"github.com/synnaxlabs/synnax/pkg/server"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

// bodyRead is how a handler's read of its request body ended.
type bodyRead struct {
	Proto int
	Err   error
}

var _ = Describe("HTTP/2", func() {
	var (
		base    string
		anchors *x509.CertPool
		secure  chan bool
		bodies  chan bodyRead
	)
	BeforeEach(func(ctx SpecContext) {
		fs := xfs.NewMem()
		testutil.GenerateCerts(fs)
		prov := MustSucceed(security.NewProvider(security.ProviderConfig{
			FS:       fs,
			Insecure: new(false),
		}))
		ca := MustSucceed(cert.NewFactory(cert.FactoryConfig{
			FS:      fs,
			KeySize: testutil.SmallKeySize,
		}))
		src := MustSucceed(auto.NewSource(ca, loopbackAddress))
		l := MustSucceed(cert.NewLoader(cert.LoaderConfig{FS: fs}))
		anchors = certPool(MustSucceed(l.TrustAnchorsPEM()))
		router := MustSucceed(fhttp.NewRouter(
			fhttp.RouterConfig{Errors: errors.NewCodec(freighter.ErrorProvider())},
		))
		router.NewUnaryServer[int, int]("/api/basic").BindHandler(
			func(_ context.Context, req int) (int, error) { return req + 1, nil },
		)
		secure = make(chan bool, 200)
		bodies = make(chan bodyRead, 1)
		router.Use(freighter.MiddlewareFunc(func(
			ctx freighter.Context,
			next freighter.Next,
		) (freighter.Context, error) {
			secure <- ctx.Sec.TLS.Used
			return next(ctx)
		}))
		srv := MustSucceed(server.Serve(server.Config{
			Listeners: []server.Listener{
				{Address: loopbackAddress, TLS: prov.TLSConfigFor(src), Loopback: true},
			},
			Security: server.SecurityConfig{Insecure: new(false)},
			Branches: []server.Branch{
				&server.GRPCBranch{Transports: []fgrpc.BindableTransport{
					healthTransport{Server: health.NewServer()},
				}},
				&server.SecureHTTPBranch{
					Router: router,
					Fallback: http.HandlerFunc(
						func(w http.ResponseWriter, r *http.Request) {
							_, err := io.ReadAll(r.Body)
							if r.URL.Path != "/slow" {
								bodies <- bodyRead{Proto: r.ProtoMajor, Err: err}
								return
							}
							// Outlast the read timeout, and fail if it ended the
							// request or changed the result of a later read.
							select {
							case <-r.Context().Done():
								w.WriteHeader(http.StatusServiceUnavailable)
								return
							case <-time.After(300 * time.Millisecond):
							}
							_, again := r.Body.Read(make([]byte, 1))
							want := io.EOF
							if err != nil {
								want = os.ErrDeadlineExceeded
							}
							if !errors.Is(again, want) {
								w.WriteHeader(http.StatusInternalServerError)
								return
							}
							w.WriteHeader(http.StatusOK)
						},
					),
					ReadTimeout: 100 * time.Millisecond,
				},
			},
		}))
		DeferCleanup(srv.Close)
		base = "https://" + srv.Addresses()[0].String()
	})

	// post sends n calls through client and expects each to arrive over TLS on the
	// given HTTP major version.
	post := func(ctx context.Context, client *http.Client, n, proto int) {
		GinkgoHelper()
		for i := range n {
			req := MustSucceed(http.NewRequestWithContext(
				ctx,
				http.MethodPost,
				base+"/api/basic",
				bytes.NewReader(MustSucceed(json.Marshal(i))),
			))
			req.Header.Set("Content-Type", "application/json")
			res := MustSucceed(client.Do(req))
			var got int
			Expect(json.UnmarshalRead(res.Body, &got)).To(Succeed())
			Expect(res.Body.Close()).To(Succeed())
			Expect(res.ProtoMajor).To(Equal(proto))
			Expect(got).To(Equal(i + 1))
			Expect(secure).To(Receive(BeTrue()))
		}
	}

	It(
		"Should serve calls over HTTP/2 to a client that offers h2",
		func(ctx SpecContext) {
			t := &http.Transport{
				TLSClientConfig:   &tls.Config{RootCAs: anchors},
				ForceAttemptHTTP2: true,
			}
			DeferCleanup(t.CloseIdleConnections)
			post(ctx, &http.Client{Transport: t}, 100, 2)
		},
	)

	DescribeTable(
		"Should not end an HTTP/2 handler that runs past the read timeout",
		func(ctx SpecContext, stalls bool) {
			t := &http.Transport{
				TLSClientConfig:   &tls.Config{RootCAs: anchors},
				ForceAttemptHTTP2: true,
			}
			DeferCleanup(t.CloseIdleConnections)
			var body io.Reader = strings.NewReader("body")
			if stalls {
				r, stall := io.Pipe()
				DeferCleanup(stall.Close)
				body = io.MultiReader(strings.NewReader("partial"), r)
			}
			req := MustSucceed(http.NewRequestWithContext(
				ctx,
				http.MethodPost,
				base+"/slow",
				body,
			))
			res := MustSucceed(t.RoundTrip(req))
			Expect(res.Body.Close()).To(Succeed())
			Expect(res.ProtoMajor).To(Equal(2))
			Expect(res.StatusCode).To(Equal(http.StatusOK))
		},
		Entry("when its body reaches EOF", false),
		Entry("when the timer closes its body", true),
	)

	DescribeTable("Should end a request whose body stalls", func(
		ctx SpecContext,
		proto int,
		nextProtos []string,
	) {
		t := &http.Transport{
			TLSClientConfig:   &tls.Config{RootCAs: anchors, NextProtos: nextProtos},
			ForceAttemptHTTP2: proto == 2,
		}
		DeferCleanup(t.CloseIdleConnections)
		body, stall := io.Pipe()
		DeferCleanup(stall.Close)
		req := MustSucceed(http.NewRequestWithContext(
			ctx,
			http.MethodPost,
			base+"/upload",
			body,
		))
		go func() {
			defer GinkgoRecover()
			if res, err := t.RoundTrip(req); err == nil {
				Expect(res.Body.Close()).To(Succeed())
			}
		}()
		MustSucceed(stall.Write([]byte("partial")))
		Eventually(bodies).Should(Receive(SatisfyAll(
			HaveField("Proto", proto),
			HaveField("Err", MatchError(os.ErrDeadlineExceeded)),
		)))
	},
		Entry("on HTTP/2", 2, nil),
		Entry("on HTTP/1.1", 1, []string{"http/1.1"}),
	)

	It("Should serve HTTP/1.1 to a client that offers only http/1.1", func(
		ctx SpecContext,
	) {
		t := &http.Transport{TLSClientConfig: &tls.Config{
			RootCAs:    anchors,
			NextProtos: []string{"http/1.1"},
		}}
		DeferCleanup(t.CloseIdleConnections)
		post(ctx, &http.Client{Transport: t}, 3, 1)
	})

	It("Should keep each SETTINGS value it declares on a connection", func() {
		// RFC 9218 §2.1: a client closes a connection on which the server changes
		// SETTINGS_NO_RFC7540_PRIORITIES. The multiplexer and net/http each send
		// SETTINGS here.
		conn := MustSucceed(tls.Dial("tcp", base[len("https://"):], &tls.Config{
			RootCAs:    anchors,
			NextProtos: []string{"h2"},
		}))
		DeferCleanup(conn.Close)
		Expect(conn.SetDeadline(time.Now().Add(5 * time.Second))).To(Succeed())
		var block bytes.Buffer
		enc := hpack.NewEncoder(&block)
		for _, f := range []hpack.HeaderField{
			{Name: ":method", Value: "GET"},
			{Name: ":scheme", Value: "https"},
			{Name: ":path", Value: "/api/missing"},
			{Name: ":authority", Value: "localhost"},
		} {
			Expect(enc.WriteField(f)).To(Succeed())
		}
		MustSucceed(conn.Write([]byte(http2.ClientPreface)))
		framer := http2.NewFramer(conn, conn)
		Expect(framer.WriteSettings()).To(Succeed())
		Expect(framer.WriteHeaders(http2.HeadersFrameParam{
			StreamID:      1,
			BlockFragment: block.Bytes(),
			EndHeaders:    true,
			EndStream:     true,
		})).To(Succeed())
		declared := map[http2.SettingID]uint32{}
		settingsFrames := 0
		for {
			frame := MustSucceed(framer.ReadFrame())
			switch f := frame.(type) {
			case *http2.SettingsFrame:
				if f.IsAck() {
					continue
				}
				settingsFrames++
				Expect(framer.WriteSettingsAck()).To(Succeed())
				Expect(f.ForeachSetting(func(s http2.Setting) error {
					if s.ID == http2.SettingNoRFC7540Priorities {
						if prev, ok := declared[s.ID]; ok {
							Expect(s.Val).To(Equal(prev))
						}
					}
					declared[s.ID] = s.Val
					return nil
				})).To(Succeed())
				if settingsFrames == 1 {
					Expect(declared).To(HaveKeyWithValue(
						http2.SettingNoRFC7540Priorities,
						uint32(1),
					))
				}
			case *http2.GoAwayFrame:
				Fail("the server sent GOAWAY: " + f.ErrCode.String())
			case *http2.HeadersFrame:
				Expect(settingsFrames).To(Equal(2))
				return
			}
		}
	})

	It("Should route a gRPC client by its content type", func(ctx SpecContext) {
		conn := MustSucceed(grpc.NewClient(
			base[len("https://"):],
			grpc.WithTransportCredentials(
				credentials.NewTLS(&tls.Config{RootCAs: anchors}),
			),
		))
		DeferCleanup(conn.Close)
		res := MustSucceed(
			healthpb.NewHealthClient(conn).Check(ctx, &healthpb.HealthCheckRequest{}),
		)
		Expect(res.Status).To(Equal(healthpb.HealthCheckResponse_SERVING))
	})
})

var _ = Describe("A TLS client on an insecure Core", func() {
	It("Should get the SETTINGS of gRPC as its first record", func() {
		srv := MustSucceed(server.Serve(server.Config{
			Listeners: []server.Listener{{Address: "localhost:0"}},
			Security:  server.SecurityConfig{Insecure: new(true)},
			Branches: []server.Branch{
				&server.GRPCBranch{},
				&server.SecureHTTPBranch{},
			},
		}))
		DeferCleanup(srv.Close)
		conn := tls.Client(
			MustSucceed(net.Dial("tcp", srv.Addresses()[0].String())),
			&tls.Config{InsecureSkipVerify: true},
		)
		DeferCleanup(conn.Close)
		var recordErr tls.RecordHeaderError
		Expect(errors.As(conn.Handshake(), &recordErr)).To(BeTrue())
		Expect(http2.FrameType(recordErr.RecordHeader[3])).
			To(Equal(http2.FrameSettings))
	})

	It("Should close with a FIN after the answer, not a reset", func() {
		srv := MustSucceed(server.Serve(server.Config{
			Listeners: []server.Listener{{Address: "localhost:0"}},
			Security:  server.SecurityConfig{Insecure: new(true)},
			Branches:  []server.Branch{&server.GRPCBranch{}},
		}))
		DeferCleanup(srv.Close)
		conn := MustSucceed(net.Dial("tcp", srv.Addresses()[0].String()))
		DeferCleanup(conn.Close)
		Expect(conn.SetDeadline(time.Now().Add(5 * time.Second))).To(Succeed())
		MustSucceed(conn.Write(clientHello()))
		// An OS resets a connection that closes with unread data, and the Core reads
		// only the start of the handshake before it answers.
		answer := MustSucceed(io.ReadAll(conn))
		Expect(http2.FrameType(answer[3])).To(Equal(http2.FrameSettings))
	})
})

// clientHello returns the first flight of a TLS client.
func clientHello() []byte {
	GinkgoHelper()
	client, peer := net.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- tls.Client(client, &tls.Config{ServerName: "localhost"}).Handshake()
	}()
	b := make([]byte, 16<<10)
	n := MustSucceed(peer.Read(b))
	Expect(peer.Close()).To(Succeed())
	Eventually(done).Should(Receive(MatchError(io.EOF)))
	Expect(client.Close()).To(Succeed())
	return b[:n]
}

// loopbackAddress is the address of a TLS Core in these specs. On macOS, another
// process can bind a loopback address on the port of a Core that binds every interface,
// or [::1] on the port of a Core that binds localhost, and take its connections. No
// process can bind 127.0.0.1 on the port of a Core that binds it.
const loopbackAddress = "127.0.0.1:0"

// serveSecure serves branches on a Core over TLS and returns its address and the trust
// anchors of its certificate. The Core binds 127.0.0.1 alone: see loopbackAddress.
func serveSecure(branches ...server.Branch) (string, *x509.CertPool) {
	GinkgoHelper()
	fs := xfs.NewMem()
	testutil.GenerateCerts(fs)
	prov := MustSucceed(security.NewProvider(security.ProviderConfig{
		FS:       fs,
		Insecure: new(false),
	}))
	ca := MustSucceed(cert.NewFactory(cert.FactoryConfig{
		FS:      fs,
		KeySize: testutil.SmallKeySize,
	}))
	src := MustSucceed(auto.NewSource(ca, loopbackAddress))
	srv := MustSucceed(server.Serve(server.Config{
		Listeners: []server.Listener{
			{Address: loopbackAddress, TLS: prov.TLSConfigFor(src), Loopback: true},
		},
		Security: server.SecurityConfig{Insecure: new(false)},
		Branches: branches,
	}))
	DeferCleanup(srv.Close)
	l := MustSucceed(cert.NewLoader(cert.LoaderConfig{FS: fs}))
	return srv.Addresses()[0].String(), certPool(MustSucceed(l.TrustAnchorsPEM()))
}

// dialSecure opens a TLS connection that offers protocol and has 5 seconds to finish.
func dialSecure(addr string, anchors *x509.CertPool, protocol string) *tls.Conn {
	GinkgoHelper()
	// Closing the TCP connection, not the TLS one, does not fail when the Core has
	// already closed it.
	raw := MustSucceed(net.Dial("tcp", addr))
	DeferCleanup(raw.Close)
	host, _ := MustSucceed2(net.SplitHostPort(addr))
	conn := tls.Client(raw, &tls.Config{
		RootCAs:    anchors,
		ServerName: host,
		NextProtos: []string{protocol},
	})
	Expect(conn.SetDeadline(time.Now().Add(5 * time.Second))).To(Succeed())
	Expect(conn.Handshake()).To(Succeed())
	return conn
}

// frame builds an HTTP/2 frame.
func frame(
	kind http2.FrameType,
	flags http2.Flags,
	stream byte,
	payload string,
) string {
	n := len(payload)
	return string([]byte{
		byte(n >> 16), byte(n >> 8), byte(n), byte(kind), byte(flags), 0, 0, 0, stream,
	}) + payload
}

// getHeaders is a HEADERS frame on stream 1 for a GET with no body.
func getHeaders() string {
	GinkgoHelper()
	var block bytes.Buffer
	enc := hpack.NewEncoder(&block)
	for _, f := range []hpack.HeaderField{
		{Name: ":method", Value: "GET"},
		{Name: ":scheme", Value: "https"},
		{Name: ":path", Value: "/api/missing"},
		{Name: ":authority", Value: "localhost"},
	} {
		Expect(enc.WriteField(f)).To(Succeed())
	}
	return frame(
		http2.FrameHeaders,
		http2.FlagHeadersEndHeaders|http2.FlagHeadersEndStream,
		1,
		block.String(),
	)
}
