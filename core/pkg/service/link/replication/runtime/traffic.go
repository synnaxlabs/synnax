// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package runtime

import (
	"io"

	freighterhttp "github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/writer"
	"github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/telem"
)

// countedCodec gives count the size of each message with samples that it encodes for a
// writer on the other Core. It leaves out the other messages, since an idle writer
// still commits every few seconds.
type countedCodec struct {
	http.Codec
	count func(telem.Size)
}

// EncodeStream implements http.Codec.
func (c countedCodec) EncodeStream(w io.Writer, value any) error {
	msg, ok := value.(freighterhttp.WSMessage[writer.Request])
	if !ok || msg.Payload.Command != framer.WriterCommandWrite {
		return c.Codec.EncodeStream(w, value)
	}
	counted := &countedWriter{Writer: w}
	if err := c.Codec.EncodeStream(counted, value); err != nil {
		return err
	}
	c.count(counted.size)
	return nil
}

type countedWriter struct {
	io.Writer
	size telem.Size
}

// Write implements io.Writer.
func (w *countedWriter) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	w.size += telem.Size(n)
	return n, err
}

// countedBody gives count the size of each read.
type countedBody struct {
	io.ReadCloser
	count func(telem.Size)
}

// Read implements io.Reader.
func (b countedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.count(telem.Size(n))
	return n, err
}
