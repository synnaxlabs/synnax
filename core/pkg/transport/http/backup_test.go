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
	"encoding/json"
	"net/http"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	fhttp "github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/synnax/pkg/api/auth/session"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	httptestutil "github.com/synnaxlabs/x/http/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Core backup", func() {
	const path = "/api/v1/core/backup"
	creds := auth.Credentials{Username: "root", Password: "root"}
	var app *fhttp.Router
	BeforeEach(func(ctx SpecContext) { app = openLicensed(ctx, creds) })
	backUp := func(headers map[string]string) httptestutil.Response {
		GinkgoHelper()
		headers["Accept"] = "application/x-tar"
		return postJSON(app, path, headers, struct{}{})
	}

	It("Should answer an administrator with a tar archive", func() {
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
		backup := backUp(map[string]string{"Authorization": "Bearer " + res.Token})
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
})
