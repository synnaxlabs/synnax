// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Command echo serves a Freighter unary echo route through the server package of the
// Core, over TLS and beside a gRPC branch, in the branch order of the Core. The TLS
// configuration and its ALPN list come from the security package. It writes the PEM
// trust anchor to the file that -cert names, then prints "ready". With -protocols, it
// prints the protocols it serves and exits.
package main

import (
	"context"
	"crypto/tls"
	"flag"
	"fmt"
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

type message struct {
	ID      int    `json:"id"      msgpack:"id"`
	Message string `json:"message" msgpack:"message"`
}

func main() {
	addr := flag.String("addr", "localhost:9443", "address to serve TLS on")
	certFile := flag.String("cert", "cert.pem", "file to write the trust anchor to")
	protocols := flag.Bool("protocols", false, "print the protocols served and exit")
	flag.Parse()
	if *protocols {
		if _, err := fmt.Fprintln(os.Stdout, "alpn"); err != nil {
			log.Fatal(err)
		}
		return
	}
	ctx, stop := signal.NotifyContext(
		context.Background(),
		os.Interrupt,
		syscall.SIGTERM,
	)
	err := run(ctx, address.Address(*addr), *certFile)
	stop()
	if err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, addr address.Address, certFile string) error {
	tlsConfig, err := newTLSConfig(addr, certFile)
	if err != nil {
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
	srv, err := server.Serve(server.Config{
		Listeners: []server.Listener{{Address: addr, TLS: tlsConfig}},
		Security:  server.SecurityConfig{Insecure: new(false)},
		Branches: []server.Branch{
			&server.SecureHTTPBranch{Transports: []fhttp.BindableTransport{router}},
			&server.GRPCBranch{},
		},
	})
	if err != nil {
		return err
	}
	if _, err = fmt.Fprintln(os.Stdout, "ready"); err != nil {
		return err
	}
	<-ctx.Done()
	return srv.Close()
}

// newTLSConfig makes a CA and a node certificate for addr in memory and writes the PEM
// trust anchor to certFile.
func newTLSConfig(addr address.Address, certFile string) (*tls.Config, error) {
	fs := xfs.NewMem()
	ca, err := cert.NewFactory(cert.FactoryConfig{
		FS:    fs,
		Hosts: []address.Address{addr},
	})
	if err != nil {
		return nil, err
	}
	if err = errors.Combine(ca.CreateCAPair(), ca.CreateNodePair()); err != nil {
		return nil, err
	}
	prov, err := security.NewProvider(security.ProviderConfig{
		FS:       fs,
		Insecure: new(false),
	})
	if err != nil {
		return nil, err
	}
	src, err := auto.NewSource(ca, addr)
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
