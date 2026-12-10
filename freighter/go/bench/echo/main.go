// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Command echo serves a Freighter unary echo route over HTTP/1.1 for the Go HTTP
// latency bench. It prints "ready" once it listens. With -protocols, it prints the
// protocols it serves and exits. A server that lists h2 also takes -tls-addr and -cert,
// serves h2 over TLS on -tls-addr, and writes its certificate to -cert.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"syscall"

	"github.com/gofiber/fiber/v3"
	"github.com/synnaxlabs/freighter"
	fhttp "github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/x/errors"
)

type message struct {
	ID      int    `json:"id"      msgpack:"id"`
	Message string `json:"message" msgpack:"message"`
}

func main() {
	addr := flag.String("addr", "127.0.0.1:9090", "address for HTTP/1.1")
	protocols := flag.Bool("protocols", false, "print the protocols served and exit")
	flag.Parse()
	if *protocols {
		if _, err := fmt.Fprintln(os.Stdout, "h1"); err != nil {
			log.Fatal(err)
		}
		return
	}
	ctx, stop := signal.NotifyContext(
		context.Background(),
		os.Interrupt,
		syscall.SIGTERM,
	)
	err := run(ctx, *addr)
	stop()
	if err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, addr string) error {
	router, err := fhttp.NewRouter(
		ctx,
		fhttp.RouterConfig{Errors: errors.NewCodec(freighter.ErrorProvider())},
	)
	if err != nil {
		return err
	}
	router.NewUnaryServer[message, message]("/echo").BindHandler(
		func(_ context.Context, m message) (message, error) { return m, nil },
	)
	app := fiber.New()
	router.BindTo(app)
	lis, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	go func() {
		err := app.Listener(lis, fiber.ListenConfig{DisableStartupMessage: true})
		if err != nil {
			log.Fatal(err)
		}
	}()
	if _, err = fmt.Fprintln(os.Stdout, "ready"); err != nil {
		return err
	}
	<-ctx.Done()
	return app.Shutdown()
}
