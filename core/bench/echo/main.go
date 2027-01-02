// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Command echo serves a Freighter unary echo route and two stream routes through the
// server package of the Core, over TLS and beside a gRPC branch, in the branch order of
// the Core. The TLS configuration and its ALPN list come from the security package. It
// writes the PEM trust anchor to the file that -cert names, then prints "ready". With
// -insecure, it serves without TLS, as an insecure Core does. With -protocols, it
// prints the protocols it serves and exits: alpn and h1tls over TLS, and h1 with
// -insecure.
package main

import (
	"context"
	"crypto/tls"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/synnaxlabs/freighter"
	fhttp "github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/synnax/pkg/security"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/security/cert/auto"
	"github.com/synnaxlabs/synnax/pkg/server"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	xnet "github.com/synnaxlabs/x/net"
)

type message struct {
	ID      int    `json:"id"      msgpack:"id"`
	Message string `json:"message" msgpack:"message"`
}

func main() {
	addr := flag.String("addr", "localhost:9443", "address to serve TLS on")
	certFile := flag.String("cert", "cert.pem", "file to write the trust anchor to")
	protocols := flag.Bool("protocols", false, "print the protocols served and exit")
	insecure := flag.Bool("insecure", false, "serve without TLS")
	flag.Parse()
	if *protocols {
		if _, err := fmt.Fprintln(os.Stdout, "alpn h1tls h1"); err != nil {
			log.Fatal(err)
		}
		return
	}
	interrupted := make(chan os.Signal, 1)
	signal.Notify(interrupted, os.Interrupt, syscall.SIGTERM)
	err := run(
		context.Background(),
		interrupted,
		address.Address(*addr),
		*certFile,
		*insecure,
	)
	signal.Stop(interrupted)
	if err != nil {
		log.Fatal(err)
	}
}

// run serves until interrupted receives. The streams end after the server drains.
func run(
	ctx context.Context,
	interrupted <-chan os.Signal,
	addr address.Address,
	certFile string,
	insecure bool,
) (err error) {
	listenAddr, err := xnet.Parse(string(addr))
	if err != nil {
		return err
	}
	tlsConfig, err := newTLSConfig(listenAddr.Host, certFile, insecure)
	if err != nil {
		return err
	}
	router, err := fhttp.NewRouter(
		fhttp.RouterConfig{Errors: errors.NewCodec(freighter.ErrorProvider())},
	)
	if err != nil {
		return err
	}
	router.NewUnaryServer[message, message]("/api/echo").BindHandler(
		func(_ context.Context, m message) (message, error) { return m, nil },
	)
	bindStreams(router)
	routerCtx, endStreams := context.WithCancel(ctx)
	ran := make(chan error, 1)
	go func() { ran <- router.Run(routerCtx) }()
	defer func() {
		endStreams()
		err = errors.Combine(err, <-ran)
	}()
	srv, err := server.Open(ctx, server.Config{
		Listeners: []server.Listener{{Address: listenAddr, TLS: tlsConfig}},
		Security:  server.SecurityConfig{Insecure: new(insecure)},
		Branches: []server.Branch{
			&server.GRPCBranch{},
			&server.SecureHTTPBranch{Router: router},
		},
	})
	if err != nil {
		return err
	}
	serverCtx, stopServer := context.WithCancel(routerCtx)
	served := make(chan error, 1)
	go func() { served <- srv.Run(serverCtx) }()
	if _, err = fmt.Fprintln(os.Stdout, "ready"); err == nil {
		<-interrupted
	}
	stopServer()
	return errors.Join(err, <-served, srv.Close(ctx))
}

// newTLSConfig makes a CA and a node certificate for host in memory and writes the PEM
// trust anchor to certFile.
func newTLSConfig(
	host string,
	certFile string,
	insecure bool,
) (*tls.Config, error) {
	fs := xfs.NewMem()
	ca, err := cert.NewFactory(cert.FactoryConfig{
		FS:    fs,
		Hosts: []string{host},
	})
	if err != nil {
		return nil, err
	}
	if err = errors.Combine(ca.CreateCAPair(), ca.CreateNodePair()); err != nil {
		return nil, err
	}
	prov, err := security.NewProvider(security.ProviderConfig{
		FS:       fs,
		Insecure: new(insecure),
	})
	if err != nil {
		return nil, err
	}
	src, err := auto.NewSource(auto.Config{CA: ca, Host: host})
	if err != nil {
		return nil, err
	}
	loader, err := cert.NewLoader(cert.LoaderConfig{FS: fs})
	if err != nil {
		return nil, err
	}
	anchors, err := loader.TrustAnchorsPEM()
	if err != nil {
		return nil, err
	}
	if err = os.WriteFile(certFile, anchors, 0o600); err != nil {
		return nil, err
	}
	return prov.TLSConfigFor(src), nil
}

// bindStreams binds /api/stream/echo, which sends back each message, and
// /api/stream/write, which reads each message and sends nothing.
func bindStreams(router *fhttp.Router) {
	router.NewStreamServer[message, message]("/api/stream/echo").BindHandler(
		func(ctx context.Context, s freighter.ServerStream[message, message]) error {
			for {
				m, err := s.Receive(ctx)
				if err != nil {
					return errors.Skip(err, io.EOF)
				}
				if err = s.Send(ctx, m); err != nil {
					return err
				}
			}
		},
	)
	router.NewStreamServer[message, message]("/api/stream/write").BindHandler(
		func(ctx context.Context, s freighter.ServerStream[message, message]) error {
			for {
				if _, err := s.Receive(ctx); err != nil {
					return errors.Skip(err, io.EOF)
				}
			}
		},
	)
}
