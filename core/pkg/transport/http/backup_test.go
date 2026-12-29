// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package http_test

import (
	"archive/tar"
	"bytes"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	fhttp "github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/synnax/pkg/api/auth/session"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	httptestutil "github.com/synnaxlabs/x/http/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Core backup", func() {
	const path = "/api/v1/core/backup"
	creds := auth.Credentials{Username: "root", Password: "synnax-password"}
	var app *fhttp.Router
	BeforeEach(func(ctx SpecContext) {
		layer, _ := openLicensed(ctx, creds)
		app = bindRouter(layer)
	})
	backUp := func(headers map[string]string) httptestutil.Response {
		GinkgoHelper()
		headers["Accept"] = "application/x-tar"
		return postJSON(app, path, headers, struct{}{})
	}

	// logIn returns the Authorization header of a new session of the administrator.
	logIn := func(app http.Handler) string {
		GinkgoHelper()
		var res session.CreateResponse
		login := postJSON(
			app,
			"/api/v1/auth/session/create",
			nil,
			session.CreateRequest{
				Proof: auth.Proof{Variant: auth.PasswordProof{Credentials: creds}},
			},
		)
		Expect(json.Unmarshal(login.Body, &res)).To(Succeed())
		return "Bearer " + res.Token
	}

	It("Should answer an administrator with a tar archive", func() {
		backup := backUp(map[string]string{"Authorization": logIn(app)})
		Expect(backup.StatusCode).To(Equal(http.StatusOK), string(backup.Body))
		Expect(backup.Header.Get("Content-Type")).To(Equal("application/x-tar"))
		archive := tar.NewReader(bytes.NewReader(backup.Body))
		Expect(MustSucceed(archive.Next()).Name).To(Equal("kv/"))
	})

	It("Should answer a request with no login with an error in JSON", func() {
		backup := backUp(map[string]string{})
		Expect(backup.StatusCode).To(Equal(http.StatusBadRequest))
		Expect(backup.Header.Get("Content-Type")).To(Equal("application/json"))
	})

	It("Should remove the checkpoint when the client stops reading", func(
		ctx SpecContext,
	) {
		kvFS := vfs.NewMem()
		store := DeferClose(storagetestutil.OpenLayer(
			GinkgoT().Context(), storage.LayerConfig{KVFS: kvFS},
		))
		layer, _ := openLicensed(
			ctx, creds, distribution.LayerConfig{Storage: store.Layer},
		)
		app := bindRouter(layer, fhttp.RouterConfig{
			ResponseWriteDeadline: 300 * time.Millisecond,
		})
		// The sockets cannot hold this much, so a write waits for the client.
		large := make([]byte, 32<<20)
		MustSucceed(rand.Read(large))
		Expect(store.KV.Set(ctx, []byte("large"), large)).To(Succeed())
		srv := httptest.NewServer(app)
		DeferCleanup(srv.Close)
		req := MustSucceed(http.NewRequestWithContext(
			ctx, http.MethodPost, srv.URL+path, strings.NewReader("{}"),
		))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/x-tar")
		req.Header.Set("Authorization", logIn(app))
		send := func() *http.Response {
			GinkgoHelper()
			return MustSucceed(srv.Client().Do(req))
		}
		res := send()
		defer func() { Expect(res.Body.Close()).To(Succeed()) }()
		Expect(res.StatusCode).To(Equal(http.StatusOK))
		Eventually(func() ([]string, error) {
			return kvFS.List("kv/synnax-kv.checkpoints")
		}).WithTimeout(20 * time.Second).Should(BeEmpty())
		n, err := io.Copy(io.Discard, res.Body)
		Expect(err).To(MatchError(io.ErrUnexpectedEOF))
		Expect(n).To(BeNumerically("<", len(large)))
	}, SpecTimeout(time.Minute))
})
