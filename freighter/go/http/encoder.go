// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package http

import (
	"context"
	"io"

	xhttp "github.com/synnaxlabs/x/http"
)

// Encoder writes the body of a unary response in the content type it names.
type Encoder interface {
	// ContentType returns the media type of the body.
	ContentType() string
	// EncodeStream writes v to w. ctx is the context of the request, so work that
	// EncodeStream starts ends with the request.
	EncodeStream(ctx context.Context, w io.Writer, v any) error
}

// NewEncoder returns an Encoder that writes with e and ignores the context.
func NewEncoder(e xhttp.Encoder) Encoder { return encoder{e: e} }

type encoder struct{ e xhttp.Encoder }

// ContentType implements Encoder.
func (e encoder) ContentType() string { return e.e.ContentType() }

// EncodeStream implements Encoder.
func (e encoder) EncodeStream(_ context.Context, w io.Writer, v any) error {
	return e.e.EncodeStream(w, v)
}
