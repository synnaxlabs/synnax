// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Experiment only; never committed.
package main

import (
	"context"
	"crypto/tls"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"runtime/pprof"
	"syscall"
	"time"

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

var (
	mode        = flag.String("mode", "core", "core, plain, or raw")
	addr        = flag.String("addr", "localhost:9443", "")
	certFile    = flag.String("cert", "cert.pem", "")
	cpuProf     = flag.String("cpuprofile", "", "")
	blockProf   = flag.String("blockprofile", "", "")
	mutexProf   = flag.String("mutexprofile", "", "")
	maxStreams  = flag.Int("maxstreams", 0, "")
	maxFrame    = flag.Int("maxframe", 0, "")
	recvConn    = flag.Int("recvconn", 0, "")
	recvStream  = flag.Int("recvstream", 0, "")
	noPriority  = flag.Bool("nopriority", false, "DisableClientPriority")
	countErrors = flag.Bool("counterror", false, "set a CountError func")
)

func main() {
	flag.Parse()
	ctx, stop := signal.NotifyContext(
		context.Background(),
		os.Interrupt,
		syscall.SIGTERM,
	)
	defer stop()
	if *blockProf != "" {
		runtime.SetBlockProfileRate(1000)
	}
	if *mutexProf != "" {
		runtime.SetMutexProfileFraction(5)
	}
	if *cpuProf != "" {
		f, err := os.Create(*cpuProf)
		if err != nil {
			log.Fatal(err)
		}
		if err = pprof.StartCPUProfile(f); err != nil {
			log.Fatal(err)
		}
		defer pprof.StopCPUProfile()
	}
	a := address.Address(*addr)
	fs := xfs.NewMem()
	ca := must(cert.NewFactory(cert.FactoryConfig{FS: fs, Hosts: []address.Address{a}}))
	if err := errors.Combine(ca.CreateCAPair(), ca.CreateNodePair()); err != nil {
		log.Fatal(err)
	}
	prov := must(
		security.NewProvider(security.ProviderConfig{FS: fs, Insecure: new(false)}),
	)
	src := must(auto.NewSource(ca, a))
	loader := must(cert.NewLoader(cert.LoaderConfig{FS: fs}))
	if err := os.WriteFile(
		*certFile,
		must(loader.TrustAnchorsPEM()),
		0o600,
	); err != nil {
		log.Fatal(err)
	}
	tlsCfg := prov.TLSConfigFor(src)
	router := must(fhttp.NewRouter(ctx, fhttp.RouterConfig{
		Errors: errors.NewCodec(freighter.ErrorProvider()),
	}))
	router.NewUnaryServer[message, message]("/api/echo").BindHandler(
		func(_ context.Context, m message) (message, error) { return m, nil },
	)
	var closer func() error
	switch *mode {
	case "core":
		srv := must(server.Serve(server.Config{
			Listeners: []server.Listener{{Address: a, TLS: tlsCfg}},
			Security:  server.SecurityConfig{Insecure: new(false)},
			Branches: []server.Branch{
				&server.GRPCBranch{},
				&server.SecureHTTPBranch{Router: router},
			},
		}))
		closer = srv.Close
	case "plain", "raw":
		var protocols http.Protocols
		protocols.SetHTTP1(true)
		protocols.SetHTTP2(true)
		hs := &http.Server{
			Handler:               router,
			ReadHeaderTimeout:     5 * time.Second,
			Protocols:             &protocols,
			DisableClientPriority: *noPriority,
			HTTP2: &http.HTTP2Config{
				MaxConcurrentStreams:          *maxStreams,
				MaxReadFrameSize:              *maxFrame,
				MaxReceiveBufferPerConnection: *recvConn,
				MaxReceiveBufferPerStream:     *recvStream,
			},
		}
		if *countErrors {
			hs.HTTP2.CountError = func(string) {}
		}
		if *mode == "raw" {
			// The echo handler alone, without the Freighter router.
			hs.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b := make([]byte, 64)
				n, _ := r.Body.Read(b)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write(b[:n])
			})
		}
		lis := must(net.Listen("tcp", *addr))
		go func() {
			_ = hs.Serve(tls.NewListener(lis, tlsCfg))
		}()
		closer = hs.Close
	}
	fmt.Println("ready")
	<-ctx.Done()
	_ = closer()
	if *blockProf != "" {
		write("block", *blockProf)
	}
	if *mutexProf != "" {
		write("mutex", *mutexProf)
	}
}

func write(name, file string) {
	f, err := os.Create(file)
	if err != nil {
		log.Fatal(err)
	}
	if err = pprof.Lookup(name).WriteTo(f, 0); err != nil {
		log.Fatal(err)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		log.Fatal(err)
	}
	return v
}
