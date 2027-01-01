// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer

import (
	"bytes"
	"context"
	"io"

	"github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/codec"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/errors"
	xhttp "github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/telem"
)

const (
	path             = "/api/v1/frame/write"
	frameContentType = "application/vnd.synnax.frame"
)

// The first byte of a message on the write route says how the rest is encoded.
const (
	jsonMessage  byte = 254
	frameMessage byte = 255
)

type (
	// Request is a message to the write route of another Core.
	Request struct {
		Config  config               `json:"config"`
		Command framer.WriterCommand `json:"command"`
		// frame is what a write holds. It never goes as JSON.
		frame framer.Frame
	}
	// Response is an answer of the write route of another Core.
	Response struct {
		Err    errors.Payload `json:"err"`
		Clocks channel.Keys   `json:"clocks"`
		// Command is the command that the Core answers.
		Command framer.WriterCommand `json:"command"`
		// Authorized is false when the Core refused samples or kept a domain, since
		// another writer has control of a channel.
		Authorized bool `json:"authorized"`
		// Unsaved is true when the Core stored no samples, since its disk is full.
		Unsaved bool `json:"unsaved"`
	}
	config struct {
		ControlSubject control.WriterSubject          `json:"control_subject"`
		Keys           channel.Keys                   `json:"keys"`
		TimeGroups     []channel.Keys                 `json:"time_groups"`
		DataTypes      map[channel.Key]telem.DataType `json:"data_types"`
		// UnitKeys names each channel, since the other Core refuses a new unit for a
		// channel while a writer that names none has it open.
		UnitKeys map[channel.Key]uint16 `json:"unit_keys"`
		Mode     framer.WriterMode      `json:"mode"`
	}
)

// frameCodec encodes the messages of one writer on another Core.
type frameCodec struct{ frame *codec.Codec }

var _ xhttp.Codec = frameCodec{}

// newCodec returns the codec of a writer to keys, channels of the other Core,
// that hold samples of types.
func newCodec(keys channel.Keys, types []telem.DataType) frameCodec {
	return frameCodec{frame: codec.NewStatic(keys, types)}
}

// ContentType implements http.Codec.
func (frameCodec) ContentType() string { return frameContentType }

// Encode implements http.Codec.
func (c frameCodec) Encode(value any) ([]byte, error) {
	var b bytes.Buffer
	err := c.EncodeStream(&b, value)
	return b.Bytes(), err
}

// EncodeStream implements http.Codec.
func (c frameCodec) EncodeStream(w io.Writer, value any) error {
	req, ok := value.(http.WSMessage[Request])
	if ok && req.Type == http.WSMessageTypeData &&
		req.Payload.Command == framer.WriterCommandWrite {
		if _, err := w.Write([]byte{frameMessage}); err != nil {
			return err
		}
		return c.frame.EncodeStream(context.Background(), w, req.Payload.frame)
	}
	if _, err := w.Write([]byte{jsonMessage}); err != nil {
		return err
	}
	return json.Codec.EncodeStream(w, value)
}

// Decode implements http.Codec.
func (c frameCodec) Decode(data []byte, value any) error {
	return c.DecodeStream(bytes.NewReader(data), value)
}

// DecodeStream implements http.Codec. The write route answers only with JSON.
func (frameCodec) DecodeStream(r io.Reader, value any) error {
	var kind [1]byte
	if _, err := io.ReadFull(r, kind[:]); err != nil {
		return err
	}
	if kind[0] != jsonMessage {
		return errors.Newf("the other Core sent a message of kind %d", kind[0])
	}
	return json.Codec.DecodeStream(r, value)
}
