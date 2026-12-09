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

// Each instance is one segment, from sample i to sample i + 1. The four corners of a
// quad around it come from a_corner: x is 0 at the start and 1 at the end, and y is the
// side. The samples before and after the segment come with it, and a_joined is 1 for
// each of them that the line joins to the segment, else 0.
layout(location = 0) in vec2 a_corner;
layout(location = 1) in float a_x0;
layout(location = 2) in float a_x1;
layout(location = 3) in uint a_y0;
layout(location = 4) in uint a_y1;
layout(location = 5) in float a_x_before;
layout(location = 6) in uint a_y_before;
layout(location = 7) in float a_x_after;
layout(location = 8) in uint a_y_after;
layout(location = 9) in vec2 a_joined;

uniform vec2 u_scale_aggregate;
uniform vec2 u_offset_aggregate;
// The size of the drawing buffer in device pixels.
uniform vec2 u_viewport;
// Half the width of the line in device pixels.
uniform float u_half_width;

// The samples, in device pixels from the center of the drawing buffer.
flat out vec2 v_before;
flat out vec2 v_start;
flat out vec2 v_end;
flat out vec2 v_after;
flat out vec2 v_joined;

// to_pixels returns the place of a sample in device pixels from the center of the
// drawing buffer.
vec2 to_pixels(vec2 sample_pos, vec2 half_viewport) {
  return (u_scale_aggregate * sample_pos + u_offset_aggregate) * half_viewport;
}

void main(void) {
  vec2 half_viewport = 0.5 * u_viewport;
  v_before = to_pixels(vec2(a_x_before, float(a_y_before)), half_viewport);
  v_start = to_pixels(vec2(a_x0, float(a_y0)), half_viewport);
  v_end = to_pixels(vec2(a_x1, float(a_y1)), half_viewport);
  v_after = to_pixels(vec2(a_x_after, float(a_y_after)), half_viewport);
  v_joined = a_joined;
  vec2 d = v_end - v_start;
  float len = length(d);
  vec2 dir = len > 0.0 ? d / len : vec2(1.0, 0.0);
  vec2 normal = vec2(-dir.y, dir.x);
  // One pixel past the edge leaves room for the soft edge.
  float r = u_half_width + 1.0;
  float along = mix(-r, len + r, a_corner.x);
  vec2 corner = v_start + dir * along + normal * a_corner.y * r;
  gl_Position = vec4(corner / half_viewport, 0.0, 1.0);
}
