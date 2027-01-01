// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package pb holds the protobuf form of a color, packed into one 0xRRGGBBAA integer. It
// converts colors to and from that form.
package pb

import "github.com/synnaxlabs/x/color"

// ColorToPB converts a color to its packed protobuf form.
func ColorToPB(c color.Color) *Color { return &Color{Rgba: c.Uint32()} }

// ColorFromPB converts a packed protobuf color to a color. A nil message is the zero
// color.
func ColorFromPB(pb *Color) color.Color { return color.FromUint32(pb.GetRgba()) }
