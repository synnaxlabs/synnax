// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package host

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/synnaxlabs/x/errors"
)

// maxAnswer bounds the answer of a host to one request.
const maxAnswer = 1 << 20

// call sends one request to the API of a host and decodes the JSON of its answer. It
// returns ErrCredential or ErrRepository when the host answers so.
func call[T any](
	ctx context.Context,
	client *http.Client,
	method, address string,
	header http.Header,
	body any,
) (answer T, err error) {
	var content io.Reader = http.NoBody
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return answer, err
		}
		content = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, address, content)
	if err != nil {
		return answer, err
	}
	req.Header = header
	res, err := client.Do(req)
	if err != nil {
		return answer, explain(ctx, err)
	}
	defer func() { err = errors.Combine(err, res.Body.Close()) }()
	switch {
	case res.StatusCode == http.StatusUnauthorized,
		res.StatusCode == http.StatusForbidden:
		return answer, ErrCredential
	case res.StatusCode == http.StatusUnprocessableEntity:
		// GitHub answers so when an App asks for more than its owner granted.
		return answer, errors.Wrapf(
			ErrCredential,
			"the server at %s answered %s",
			address,
			res.Status,
		)
	case res.StatusCode == http.StatusNotFound:
		return answer, ErrRepository
	case res.StatusCode >= http.StatusBadRequest:
		return answer, errors.Newf("the server at %s answered %s", address, res.Status)
	}
	err = json.NewDecoder(io.LimitReader(res.Body, maxAnswer)).Decode(&answer)
	if err != nil {
		return answer, errors.Wrapf(explain(ctx, err), "read the answer of %s", address)
	}
	return answer, nil
}
