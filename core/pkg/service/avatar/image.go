// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package avatar

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
	"golang.org/x/image/draw"
	"golang.org/x/image/webp"
)

const (
	// side is the width and height of a stored picture, in pixels.
	side = 256
	// maxSide is the largest width or height of a picture that the service decodes.
	maxSide = 4096
	// quality is the JPEG quality of a stored picture.
	quality = 82
)

// Image is a picture in its stored form: a square JPEG, 256 pixels on a side. Only
// [Service.Prepare] makes one.
type Image struct{ data []byte }

// decoder reads one image format.
type decoder struct {
	config func(io.Reader) (image.Config, error)
	decode func(io.Reader) (image.Image, error)
}

// decoderOf returns the decoder for the format that the first bytes of data name.
func decoderOf(data []byte) (decoder, bool) {
	switch http.DetectContentType(data) {
	case "image/jpeg":
		return decoder{config: jpeg.DecodeConfig, decode: jpeg.Decode}, true
	case "image/png":
		return decoder{config: png.DecodeConfig, decode: png.Decode}, true
	case "image/gif":
		return decoder{config: gif.DecodeConfig, decode: gif.Decode}, true
	case "image/webp":
		return decoder{config: webp.DecodeConfig, decode: webp.Decode}, true
	default:
		return decoder{}, false
	}
}

// Prepare makes the stored form of a picture: it cuts the largest centered square of
// data, scales it, and encodes it again without any metadata. Transparent parts become
// white. Prepare is slow, so call it outside any write transaction. It decodes one
// picture at a time, and returns the error of ctx when ctx ends while it waits. It
// returns a validation error when data is not a JPEG, PNG, GIF, or WebP image, or when
// the image is over 4096 pixels on a side.
func (s *Service) Prepare(ctx context.Context, data []byte) (Image, error) {
	dec, ok := decoderOf(data)
	if !ok {
		return Image{}, invalid("must be a JPEG, PNG, GIF, or WebP image")
	}
	cfg, err := dec.config(bytes.NewReader(data))
	if err != nil {
		return Image{}, invalid("cannot be read: " + err.Error())
	}
	if cfg.Width > maxSide || cfg.Height > maxSide {
		return Image{}, invalid("must be at most 4096 pixels on a side")
	}
	select {
	case s.decoding <- struct{}{}:
	case <-ctx.Done():
		return Image{}, ctx.Err()
	}
	defer func() { <-s.decoding }()
	src, err := dec.decode(bytes.NewReader(data))
	if err != nil {
		return Image{}, invalid("cannot be read: " + err.Error())
	}
	crop := centerSquare(src.Bounds())
	if crop.Empty() {
		return Image{}, invalid("must not be empty")
	}
	dst := image.NewRGBA(image.Rect(0, 0, side, side))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, crop, draw.Over, nil)
	var out bytes.Buffer
	if err = jpeg.Encode(&out, dst, &jpeg.Options{Quality: quality}); err != nil {
		return Image{}, err
	}
	return Image{data: out.Bytes()}, nil
}

// centerSquare returns the largest square centered in r.
func centerSquare(r image.Rectangle) image.Rectangle {
	size := min(r.Dx(), r.Dy())
	corner := image.Pt(r.Min.X+(r.Dx()-size)/2, r.Min.Y+(r.Dy()-size)/2)
	return image.Rectangle{Min: corner, Max: corner.Add(image.Pt(size, size))}
}

// invalid returns a validation error on the image field.
func invalid(msg string) error {
	return validate.PathedError(errors.Wrap(validate.ErrValidation, msg), "image")
}
