// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Command core-fiber is the core bench server for a Core that serves its router
// through Fiber. It serves a Freighter unary echo route and two stream routes through
// the server package of the Core, over TLS and beside a gRPC branch, as the Core does.
// The
// TLS configuration and its ALPN list come from the security package. It writes the
// PEM trust anchor to the file that -cert names, then prints "ready". With -insecure,
// it serves without TLS, as an insecure Core does.
package main

import (
	"context"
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
)

// message is the payload of every route.
type message struct {
	ID      int    `json:"id"      msgpack:"id"`
	Message string `json:"message" msgpack:"message"`
}

func main() {
	addr := flag.String("addr", "localhost:9443", "address to serve TLS on")
	certFile := flag.String("cert", "cert.pem", "file to write the trust anchor to")
	grpcFirst := flag.Bool(
		"grpc-first",
		false,
		"list the gRPC branch before the HTTP branch, as the Core of the side does",
	)
	insecure := flag.Bool("insecure", false, "serve without TLS")
	flag.Parse()
	ctx, stop := signal.NotifyContext(
		context.Background(),
		os.Interrupt,
		syscall.SIGTERM,
	)
	defer stop()
	if err := run(
		ctx,
		address.Address(*addr),
		*certFile,
		*grpcFirst,
		*insecure,
	); err != nil {
		log.Fatal(err)
	}
}

func run(
	ctx context.Context,
	addr address.Address,
	certFile string,
	grpcFirst bool,
	insecure bool,
) error {
	fs := xfs.NewMem()
	ca, err := cert.NewFactory(cert.FactoryConfig{
		FS:    fs,
		Hosts: []address.Address{addr},
	})
	if err != nil {
		return err
	}
	if err = errors.Combine(ca.CreateCAPair(), ca.CreateNodePair()); err != nil {
		return err
	}
	prov, err := security.NewProvider(security.ProviderConfig{
		FS:       fs,
		Insecure: new(insecure),
	})
	if err != nil {
		return err
	}
	src, err := auto.NewSource(ca, addr)
	if err != nil {
		return err
	}
	loader, err := cert.NewLoader(cert.LoaderConfig{FS: fs})
	if err != nil {
		return err
	}
	anchors, err := loader.TrustAnchorsPEM()
	if err != nil {
		return err
	}
	if err = os.WriteFile(certFile, anchors, 0o600); err != nil {
		return err
	}
	router, err := fhttp.NewRouter(
		ctx,
		fhttp.RouterConfig{Errors: errors.NewCodec(freighter.ErrorProvider())},
	)
	if err != nil {
		return err
	}
	router.NewUnaryServer[message, message]("/api/echo").BindHandler(
		func(_ context.Context, m message) (message, error) { return m, nil },
	)
	bindStreams(router)
	branches := []server.Branch{
		&server.SecureHTTPBranch{
			Transports: []fhttp.BindableTransport{router},
		},
		&server.GRPCBranch{},
	}
	if grpcFirst {
		branches[0], branches[1] = branches[1], branches[0]
	}
	srv, err := server.Serve(server.Config{
		Listeners: []server.Listener{{Address: addr, TLS: prov.TLSConfigFor(src)}},
		Security:  server.SecurityConfig{Insecure: new(insecure)},
		Branches:  branches,
	})
	if err != nil {
		return err
	}
	fmt.Println("ready")
	<-ctx.Done()
	return srv.Close()
}

// bindStreams binds /api/stream/echo, which sends back each message, and
// /api/stream/write, which reads each message and sends nothing.
func bindStreams(router *fhttp.Router) {
	router.NewStreamServer[message, message]("/api/stream/echo").BindHandler(
		func(_ context.Context, s freighter.ServerStream[message, message]) error {
			for {
				m, err := s.Receive()
				if err != nil {
					return errors.Skip(err, io.EOF)
				}
				if err = s.Send(m); err != nil {
					return err
				}
			}
		},
	)
	router.NewStreamServer[message, message]("/api/stream/write").BindHandler(
		func(_ context.Context, s freighter.ServerStream[message, message]) error {
			for {
				if _, err := s.Receive(); err != nil {
					return errors.Skip(err, io.EOF)
				}
			}
		},
	)
}
