// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Command integration serves the Freighter endpoints that the TypeScript and Python
// clients run their specs against. It listens on port 8080 until an interrupt.
package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"time"

	ihttp "github.com/synnaxlabs/freighter/integration/http"
	"github.com/synnaxlabs/x/errors"
	xsignal "github.com/synnaxlabs/x/signal"
	"go.uber.org/zap"
)

func main() {
	configureInstrumentation()
	handler, err := ihttp.New()
	if err != nil {
		log.Fatal(err)
	}
	srv := &http.Server{
		Addr:              ":8080",
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
	}
	interruptC := make(chan os.Signal, 1)
	signal.Notify(interruptC, os.Interrupt)

	err = func() error {
		sCtx, cancel := xsignal.Isolated()
		// cancel ends the streams after the server drains.
		sCtx.Go(handler.Run)
		sCtx.Go(func(context.Context) error {
			return errors.Skip(srv.ListenAndServe(), http.ErrServerClosed)
		})
		<-interruptC
		if err := srv.Shutdown(context.Background()); err != nil {
			return err
		}
		cancel()
		return sCtx.Wait()
	}()
	if err != nil {
		zap.S().Fatalw("failed to start server", "error", err)
	}
}

func configureInstrumentation() {
	l, err := zap.NewDevelopmentConfig().Build()
	if err != nil {
		log.Fatal(err)
	}
	zap.ReplaceGlobals(l)
}
