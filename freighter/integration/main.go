// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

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
	life, endStreams := context.WithCancel(context.Background())
	handler, err := ihttp.New(life)
	if err != nil {
		log.Fatal(err)
	}
	srv := &http.Server{
		Addr:              ":8080",
		Handler:           logRequests(handler),
		ReadHeaderTimeout: 5 * time.Second,
	}
	srv.RegisterOnShutdown(endStreams)
	interruptC := make(chan os.Signal, 1)
	signal.Notify(interruptC, os.Interrupt)

	err = func() error {
		sCtx, cancel := xsignal.Isolated()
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

// logRequests logs the method and path of each request.
func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		zap.S().Infow(
			"request",
			"method", r.Method,
			"path", r.URL.Path,
			"duration", time.Since(start),
		)
	})
}

func configureInstrumentation() {
	l, err := zap.NewDevelopmentConfig().Build()
	if err != nil {
		log.Fatal(err)
	}
	zap.ReplaceGlobals(l)
}
