// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Command fiber serves a Freighter unary echo route through Fiber over HTTP/1.1, for a
// Core that still runs Fiber. It prints "ready" once it listens.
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
	flag.Parse()
	ctx, stop := signal.NotifyContext(
		context.Background(),
		os.Interrupt,
		syscall.SIGTERM,
	)
	defer stop()
	router, err := fhttp.NewRouter(
		ctx,
		fhttp.RouterConfig{Errors: errors.NewCodec(freighter.ErrorProvider())},
	)
	if err != nil {
		log.Fatal(err)
	}
	router.NewUnaryServer[message, message]("/echo").BindHandler(
		func(_ context.Context, m message) (message, error) { return m, nil },
	)
	app := fiber.New()
	router.BindTo(app)
	lis, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatal(err)
	}
	go func() {
		err := app.Listener(lis, fiber.ListenConfig{DisableStartupMessage: true})
		if err != nil {
			log.Fatal(err)
		}
	}()
	fmt.Println("ready")
	<-ctx.Done()
	if err := app.Shutdown(); err != nil {
		log.Fatal(err)
	}
}
