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
	"encoding/json/v2"
	"io"
	"net/http"
	"time"

	"github.com/gofiber/fiber/v3"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	fhttp "github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/synnax/pkg/server"
	"github.com/synnaxlabs/x/errors"
	xnet "github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("HTTP", func() {
	It("Should serve http requests", func(ctx context.Context) {
		r := MustSucceed(fhttp.NewRouter(
			ctx,
			fhttp.RouterConfig{Errors: errors.NewCodec()},
		))
		s := r.NewUnaryServer[int, int]("/basic")
		s.BindHandler(func(_ context.Context, req int) (int, error) {
			req++
			return req, nil
		})
		srv := MustOpen(server.Serve(server.Config{
			Listeners: []server.Listener{{Address: localhost}},
			Security:  server.SecurityConfig{Insecure: new(true)},
			Branches: []server.Branch{
				&server.SecureHTTPBranch{
					Transports:            []fhttp.BindableTransport{r},
					MaxIdleWorkerDuration: 100 * time.Millisecond,
				},
			},
		}))
		url := "http://" + xnet.HostPort(srv.Addresses()[0], 0) + "/basic"
		body := MustSucceed(json.Marshal(1))
		req := MustSucceed(http.NewRequestWithContext(
			ctx, http.MethodPost, url, bytes.NewReader(body),
		))
		req.Header.Set(fiber.HeaderContentType, "application/json")
		res := MustSucceed((&http.Client{}).Do(req))
		defer func() { Expect(res.Body.Close()).To(Succeed()) }()
		Expect(res.StatusCode).To(Equal(http.StatusOK))
		respBody := MustSucceed(io.ReadAll(res.Body))
		var got int
		Expect(json.Unmarshal(respBody, &got)).To(Succeed())
		Expect(got).To(Equal(2))
	})
})
