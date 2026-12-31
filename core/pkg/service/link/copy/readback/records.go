// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package readback

import (
	"bufio"
	"encoding/binary"
	"io"

	"github.com/synnaxlabs/synnax/pkg/distribution/framer/codec"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

const (
	// readPath is the read route of a Core.
	readPath = "/api/v1/frame/read"
	// frameContentType is the content type of a read whose body is records.
	frameContentType = "application/vnd.synnax.frame"
	// A record is a kind, the length of its payload, and the payload.
	recordHeaderSize = 5
	recordTerminator = 1
	// maxRecordSize is the most bytes of a record. The other Core reads far less at a
	// time, so more is not a record.
	maxRecordSize = 1 << 30
)

// ReadRequest is a request to the read route of another Core.
type ReadRequest struct {
	Keys       channel.Keys      `json:"keys"`
	TimeRanges []telem.TimeRange `json:"time_ranges"`
	// Units asks for the samples as the other Core stores them, since each one goes
	// back into the unit that it had here.
	Units framer.UnitSelection `json:"units"`
}

// records reads the frames in the body of a read.
type records struct {
	body  *bufio.Reader
	codec *codec.Codec
	buf   []byte
}

// newRecords returns the records in body, a read of keys, which hold samples of types.
func newRecords(
	body io.Reader,
	keys channel.Keys,
	types []telem.DataType,
) *records {
	return &records{body: bufio.NewReader(body), codec: codec.NewStatic(keys, types)}
}

// next returns the next frame, or io.EOF after the last one. It returns
// io.ErrUnexpectedEOF for a body that was cut short.
func (r *records) next() (framer.Frame, error) {
	var header [recordHeaderSize]byte
	if _, err := io.ReadFull(r.body, header[:]); err != nil {
		return framer.Frame{}, cutShort(err)
	}
	size := binary.LittleEndian.Uint32(header[1:])
	if size > maxRecordSize {
		return framer.Frame{}, errors.Newf(
			"the other Core sent a record of %d bytes", size,
		)
	}
	if uint32(cap(r.buf)) < size {
		r.buf = make([]byte, size)
	}
	r.buf = r.buf[:size]
	if _, err := io.ReadFull(r.body, r.buf); err != nil {
		return framer.Frame{}, cutShort(err)
	}
	if header[0] != recordTerminator {
		return r.codec.Decode(r.buf)
	}
	if size == 0 {
		return framer.Frame{}, io.EOF
	}
	var failed errors.Payload
	if err := json.Codec.Decode(r.buf, &failed); err != nil {
		return framer.Frame{}, err
	}
	return framer.Frame{}, link.NewErrorCodec().Decode(failed)
}

// cutShort returns err, the error of a read inside the records.
func cutShort(err error) error {
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}
