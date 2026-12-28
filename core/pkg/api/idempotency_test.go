// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package api_test

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/api/idempotency"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Idempotency keys", func() {
	// sendKeyed returns the error of a request to path that carries a key.
	sendKeyed := func(path string) error {
		GinkgoHelper()
		req := httptest.NewRequest(
			http.MethodPost, path, bytes.NewReader([]byte("{}")),
		)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Authorization", "Bearer "+rootToken)
		req.Header.Set(idempotency.Header, `"key"`)
		res := send(req)
		body := MustSucceed(io.ReadAll(res.Body))
		Expect(res.Body.Close()).To(Succeed())
		Expect(res.StatusCode).To(Equal(http.StatusBadRequest))
		return decodeError(body)
	}

	It("Should reject a key on a route that is not a create", func() {
		Expect(sendKeyed("/api/v1/rack/retrieve")).
			To(MatchError(validate.ErrValidation))
	})

	It("Should leave the key of a passed call to the other Core", func() {
		// The call gets as far as the link, which does not exist.
		Expect(sendKeyed("/api/v1/link/" + uuid.New().String() + "/label/create")).
			To(MatchError(query.ErrNotFound))
	})
})
