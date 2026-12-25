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
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"os"
	"path"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	fgrpc "github.com/synnaxlabs/freighter/grpc"
	fhttp "github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/synnax/pkg/security"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/security/cert/auto"
	"github.com/synnaxlabs/synnax/pkg/security/cert/file"
	"github.com/synnaxlabs/synnax/pkg/security/testutil"
	"github.com/synnaxlabs/synnax/pkg/server"
	"github.com/synnaxlabs/x/errors"
	httptestutil "github.com/synnaxlabs/x/http/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	xnet "github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

var _ = Describe("MultiListener", func() {
	It("Should present each listener's own certificate", func() {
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
		srcA := MustSucceed(auto.NewSource(auto.Config{CA: ca, Host: "hostA"}))
		srcB := MustSucceed(auto.NewSource(auto.Config{CA: ca, Host: "hostB"}))
		s := MustSucceed(server.Serve(server.Config{
			Listeners: []server.Listener{
				{
					Address:  loopbackAddress,
					TLS:      prov.TLSConfigFor(srcA),
					Loopback: true,
				},
				{
					Address:  loopbackAddress,
					TLS:      prov.TLSConfigFor(srcB),
					Loopback: true,
				},
			},
			Security: server.SecurityConfig{Insecure: new(false)},
			Branches: []server.Branch{
				&server.SecureHTTPBranch{},
			},
		}))
		l := MustSucceed(cert.NewLoader(cert.LoaderConfig{FS: fs}))
		anchors := certPool(MustSucceed(l.TrustAnchorsPEM()))
		Expect(handshake(s.Addresses()[0], anchors, "hostA")).To(Succeed())
		Expect(handshake(s.Addresses()[1], anchors, "hostB")).To(Succeed())
		Expect(handshake(s.Addresses()[0], anchors, "hostB")).
			To(MatchError(ContainSubstring("not hostB")))
		Expect(s.Close()).To(Succeed())
	})

	It("Should serve certificates a client verifies with the trust anchor", func() {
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
		l := MustSucceed(cert.NewLoader(cert.LoaderConfig{FS: fs}))
		autoSrc := MustSucceed(auto.NewSource(auto.Config{CA: ca, Host: "localhost"}))
		fileSrc := MustSucceed(file.NewSource(
			fs,
			cert.DefaultLoaderConfig.AbsoluteNodeCertPath(),
			cert.DefaultLoaderConfig.AbsoluteNodeKeyPath(),
		))
		s := MustSucceed(server.Serve(server.Config{
			Listeners: []server.Listener{
				{
					Address:  loopbackAddress,
					TLS:      prov.TLSConfigFor(autoSrc),
					Loopback: true,
				},
				{
					Address:  loopbackAddress,
					TLS:      prov.TLSConfigFor(fileSrc),
					Loopback: true,
				},
			},
			Security: server.SecurityConfig{Insecure: new(false)},
			Branches: []server.Branch{
				&server.SecureHTTPBranch{},
			},
		}))
		anchors := certPool(MustSucceed(l.TrustAnchorsPEM()))
		Expect(handshake(s.Addresses()[0], anchors, "localhost")).To(Succeed())
		Expect(handshake(s.Addresses()[1], anchors, "localhost")).To(Succeed())
		// The node certificate anchors only itself, so on its own it cannot verify the
		// separate certificate the auto source signs for its listener. The CA follows
		// it in the file.
		node, _ := pem.Decode(
			MustSucceed(readFile(fs, cert.DefaultLoaderConfig.AbsoluteNodeCertPath())),
		)
		nodeOnly := certPool(pem.EncodeToMemory(node))
		Expect(handshake(s.Addresses()[0], nodeOnly, "localhost")).
			To(MatchError(ContainSubstring("certificate signed by unknown authority")))
		Expect(s.Close()).To(Succeed())
	})

	It("Should serve a node certificate an unrelated CA did not sign", func() {
		fs := xfs.NewMem()
		testutil.GenerateCerts(fs)
		l := MustSucceed(cert.NewLoader(cert.LoaderConfig{FS: fs}))
		// Stand in for a Core whose node certificate came from outside, leaving a CA on
		// disk that signed nothing the listeners serve.
		foreign := xfs.NewMem()
		testutil.GenerateCerts(foreign)
		caCertPath := path.Join(
			cert.DefaultLoaderConfig.CertsDir,
			cert.DefaultLoaderConfig.CACertPath,
		)
		writeFile(fs, caCertPath, MustSucceed(readFile(foreign, caCertPath)))
		prov := MustSucceed(security.NewProvider(security.ProviderConfig{
			FS:       fs,
			Insecure: new(false),
		}))
		src := MustSucceed(file.NewSource(
			fs,
			cert.DefaultLoaderConfig.AbsoluteNodeCertPath(),
			cert.DefaultLoaderConfig.AbsoluteNodeKeyPath(),
		))
		s := MustSucceed(server.Serve(server.Config{
			Listeners: []server.Listener{
				{
					Address:  loopbackAddress,
					TLS:      prov.TLSConfigFor(src),
					Loopback: true,
				},
			},
			Security: server.SecurityConfig{Insecure: new(false)},
			Branches: []server.Branch{
				&server.SecureHTTPBranch{},
			},
		}))
		anchors := certPool(MustSucceed(l.TrustAnchorsPEM()))
		Expect(handshake(s.Addresses()[0], anchors, "localhost")).To(Succeed())
		Expect(s.Close()).To(Succeed())
	})

	It("Should close earlier listeners when a later listener fails to bind", func() {
		// A first server holds the port on every interface, the same way the second
		// binds it.
		occupier := MustOpen(server.Serve(server.Config{
			Debug:     new(false),
			Security:  server.SecurityConfig{Insecure: new(true)},
			Listeners: []server.Listener{{Address: localhost}},
		}))
		occupiedAddr := occupier.Addresses()[0]
		Expect(server.Serve(server.Config{
			Debug:    new(false),
			Security: server.SecurityConfig{Insecure: new(true)},
			Listeners: []server.Listener{
				{Address: localhost},
				{Address: occupiedAddr},
			},
		})).Error().To(MatchError(
			HavePrefix("port %s is in use by ", port(occupiedAddr)),
		))
	})

	Describe("Loopback", func() {
		// reachable reports whether a TCP dial to host on the address's port succeeds.
		reachable := func(host string, addr xnet.Address) bool {
			GinkgoHelper()
			conn, err := net.DialTimeout(
				"tcp",
				net.JoinHostPort(host, port(addr)),
				250*time.Millisecond,
			)
			if err != nil {
				return false
			}
			Expect(conn.Close()).To(Succeed())
			return true
		}
		DescribeTable("Should bind the interfaces the listener selects",
			func(loopback bool) {
				external := externalIPv4()
				if external == "" {
					Skip("no non-loopback IPv4 interface")
				}
				s := MustOpen(server.Serve(server.Config{
					Debug:    new(false),
					Security: server.SecurityConfig{Insecure: new(true)},
					Listeners: []server.Listener{
						{Address: localhost, Loopback: loopback},
					},
					Branches: []server.Branch{&server.SecureHTTPBranch{}},
				}))
				addr := s.Addresses()[0]
				Expect(reachable("127.0.0.1", addr)).To(BeTrue())
				Expect(reachable(external, addr)).To(Equal(!loopback))
			},
			Entry("every interface by default", false),
			Entry("only the loopback interface when Loopback is set", true),
		)
		serveLoopback := func(addr xnet.Address, rec *listenRecorder) *server.Server {
			GinkgoHelper()
			return MustOpen(server.Serve(server.Config{
				Debug:    new(false),
				Security: server.SecurityConfig{Insecure: new(true)},
				Listeners: []server.Listener{
					{Address: addr, Loopback: true},
				},
				Branches: []server.Branch{&server.SecureHTTPBranch{}},
				Listen:   rec.listen,
			}))
		}
		It("Should serve HTTP and gRPC over TLS on both loopback interfaces for the "+
			"host localhost", func(ctx SpecContext) {
			skipWithoutIPv6()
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
			src := MustSucceed(auto.NewSource(auto.Config{CA: ca, Host: "localhost"}))
			rec := &listenRecorder{}
			r := MustSucceed(fhttp.NewRouter(
				fhttp.RouterConfig{Errors: errors.NewCodec()},
			))
			r.NewUnaryServer[int, int]("/api/basic").
				BindHandler(func(_ context.Context, req int) (int, error) {
					return req + 1, nil
				})
			s := MustOpen(server.Serve(server.Config{
				Debug:    new(false),
				Security: server.SecurityConfig{Insecure: new(false)},
				Listeners: []server.Listener{{
					Address:  localhost,
					Loopback: true,
					TLS:      prov.TLSConfigFor(src),
				}},
				Branches: []server.Branch{
					&server.GRPCBranch{Transports: []fgrpc.BindableTransport{
						healthTransport{Server: health.NewServer()},
					}},
					&server.SecureHTTPBranch{Router: r},
				},
				Listen: rec.listen,
			}))
			l := MustSucceed(cert.NewLoader(cert.LoaderConfig{FS: fs}))
			tlsCfg := &tls.Config{
				RootCAs:    certPool(MustSucceed(l.TrustAnchorsPEM())),
				ServerName: "localhost",
			}
			ipv4 := s.Addresses()[0]
			Expect(rec.requested).To(Equal([]string{
				"127.0.0.1:0",
				net.JoinHostPort("::1", port(ipv4)),
			}))
			Expect(rec.bound).To(HaveLen(2))
			for _, target := range []string{
				net.JoinHostPort("127.0.0.1", port(ipv4)),
				rec.bound[1].Addr().String(),
			} {
				By("Serving HTTP on " + target)
				client := &http.Client{Transport: &http.Transport{
					TLSClientConfig:   tlsCfg,
					DisableKeepAlives: true,
				}}
				req := MustSucceed(http.NewRequestWithContext(
					ctx,
					http.MethodPost,
					"https://"+target+"/api/basic",
					bytes.NewReader(MustSucceed(json.Marshal(1))),
				))
				req.Header.Set("Content-Type", "application/json")
				res := MustSucceed(httptestutil.Send(client.Do, req))
				Expect(res.StatusCode).To(Equal(http.StatusOK))
				var got int
				Expect(json.Unmarshal(res.Body, &got)).To(Succeed())
				Expect(got).To(Equal(2))

				By("Serving gRPC on " + target)
				conn := MustSucceed(grpc.NewClient(
					target,
					grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg)),
				))
				check := MustSucceed(healthpb.NewHealthClient(conn).
					Check(ctx, &healthpb.HealthCheckRequest{}))
				Expect(check.Status).To(Equal(healthpb.HealthCheckResponse_SERVING))
				Expect(conn.Close()).To(Succeed())
			}
		})
		It("Should bind only IPv4 for the host 127.0.0.1", func() {
			rec := &listenRecorder{}
			addr := serveLoopback(
				xnet.Address{Host: "127.0.0.1", Port: new(uint16(0))},
				rec,
			).Addresses()[0]
			Expect(addr.Host).To(Equal("127.0.0.1"))
			Expect(rec.requested).To(Equal([]string{"127.0.0.1:0"}))
			Expect(reachable("127.0.0.1", addr)).To(BeTrue())
		})
		It("Should serve IPv4 when the IPv6 loopback bind fails", func() {
			rec := &listenRecorder{ipv6Failed: true}
			addr := serveLoopback(localhost, rec).Addresses()[0]
			Expect(rec.requested).To(Equal([]string{
				"127.0.0.1:0",
				net.JoinHostPort("::1", port(addr)),
			}))
			Expect(rec.bound).To(HaveLen(1))
			Expect(reachable("127.0.0.1", addr)).To(BeTrue())
		})
	})
})

// listenRecorder is a server.Config.Listen that records each address the Server
// requests. It binds an IPv6 address on a port the kernel picks, because another
// process can hold the port the Server requests.
type listenRecorder struct {
	// ipv6Failed fails every IPv6 bind.
	ipv6Failed bool
	requested  []string
	bound      []net.Listener
}

func (r *listenRecorder) listen(
	ctx context.Context,
	network, addr string,
) (net.Listener, error) {
	r.requested = append(r.requested, addr)
	if strings.HasPrefix(addr, "[::1]:") {
		if r.ipv6Failed {
			return nil, errors.New("bind failed")
		}
		addr = "[::1]:0"
	}
	l, err := (&net.ListenConfig{}).Listen(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	r.bound = append(r.bound, l)
	return l, nil
}

// skipWithoutIPv6 skips the spec when this machine cannot bind the IPv6 loopback
// interface.
func skipWithoutIPv6() {
	GinkgoHelper()
	l, err := net.Listen("tcp", "[::1]:0")
	if err != nil {
		Skip("no IPv6 loopback interface")
	}
	Expect(l.Close()).To(Succeed())
}

// externalIPv4 returns an IPv4 address of a non-loopback interface on this machine, or
// an empty string when it has none. It skips a link-local address, which an interface
// with no network gives itself and which can refuse a connection.
func externalIPv4() string {
	GinkgoHelper()
	addrs := MustSucceed(net.InterfaceAddrs())
	for _, a := range addrs {
		ipNet, ok := a.(*net.IPNet)
		if !ok || !ipNet.IP.IsGlobalUnicast() || ipNet.IP.To4() == nil {
			continue
		}
		return ipNet.IP.String()
	}
	return ""
}

func readFile(fs xfs.FS, path string) ([]byte, error) {
	f, err := fs.Open(path, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer func() { Expect(f.Close()).To(Succeed()) }()
	return io.ReadAll(f)
}

func writeFile(fs xfs.FS, path string, b []byte) {
	GinkgoHelper()
	f := MustSucceed(fs.Open(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC))
	defer func() { Expect(f.Close()).To(Succeed()) }()
	Expect(f.Write(b)).To(Equal(len(b)))
}

func certPool(pemBytes []byte) *x509.CertPool {
	GinkgoHelper()
	pool := x509.NewCertPool()
	Expect(pool.AppendCertsFromPEM(pemBytes)).To(BeTrue())
	return pool
}

func handshake(addr xnet.Address, pool *x509.CertPool, serverName string) error {
	conn, err := tls.Dial("tcp", xnet.HostPort(addr, 0), &tls.Config{
		RootCAs:    pool,
		ServerName: serverName,
	})
	if err != nil {
		return err
	}
	return conn.Close()
}
