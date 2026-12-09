// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package api_test

package api_test

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"

	"github.com/gofiber/fiber/v3"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/api/idempotency"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Idempotency keys", func() {
	It("Should reject a key on a route that is not a create", func() {
		req := httptest.NewRequest(
			http.MethodPost,
			"/api/v1/rack/retrieve",
			bytes.NewReader([]byte("{}")),
		)
		req.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
		req.Header.Set(fiber.HeaderAccept, fiber.MIMEApplicationJSON)
		req.Header.Set(fiber.HeaderAuthorization, "Bearer "+rootToken)
		req.Header.Set(idempotency.Header, `"key"`)
		res := send(req)
		body := MustSucceed(io.ReadAll(res.Body))
		Expect(res.Body.Close()).To(Succeed())
		Expect(res.StatusCode).To(Equal(http.StatusBadRequest))
		Expect(decodeError(body)).To(MatchError(validate.ErrValidation))
	})
})
