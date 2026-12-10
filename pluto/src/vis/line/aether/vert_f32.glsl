#version 300 es

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

precision highp float;

// Each instance is one segment, from a start sample to an end sample, drawn as a quad
// around it. a_corner gives the four corners: x is 0 at the start and 1 at the end,
// and y is the side.
layout(location = 0) in vec2 a_corner;
layout(location = 1) in float a_x0;
layout(location = 2) in float a_x1;
layout(location = 3) in float a_y0;
layout(location = 4) in float a_y1;

uniform vec2 u_scale_aggregate;
uniform vec2 u_offset_aggregate;
// The size of the drawing buffer in device pixels.
uniform vec2 u_viewport;
// Half the width of the line in device pixels.
uniform float u_half_width;

void main(void) {
  vec2 half_viewport = 0.5 * u_viewport;
  vec2 start = (u_scale_aggregate * vec2(a_x0, float(a_y0)) + u_offset_aggregate) *
    half_viewport;
  // The segment comes from the difference of its samples, not of its scaled ends, which
  // the compiler may round apart. Two equal samples then give a segment of zero length,
  // which draws nothing: the segments on each side cover the sample.
  vec2 d = u_scale_aggregate * vec2(a_x1 - a_x0, float(a_y1) - float(a_y0)) *
    half_viewport;
  float len = length(d);
  vec2 dir = len > 0.0 ? d / len : vec2(0.0);
  // Each end reaches past its sample by half the width, so segments overlap at a join.
  float along = mix(-u_half_width, len + u_half_width, a_corner.x);
  vec2 corner = start + dir * along + vec2(-dir.y, dir.x) * a_corner.y * u_half_width;
  gl_Position = vec4(corner / half_viewport, 0.0, 1.0);
}
