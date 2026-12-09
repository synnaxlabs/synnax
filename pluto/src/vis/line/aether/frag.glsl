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

uniform vec4 u_color;
uniform float u_half_width;
// The size of the drawing buffer in device pixels.
uniform vec2 u_viewport;
// x is 1 when the line goes on to the sample before the segment, and y is 1 when it
// goes on to the sample after it, else 0.
uniform vec2 u_joined;

flat in vec2 v_before;
flat in vec2 v_start;
flat in vec2 v_end;
flat in vec2 v_after;

out vec4 fragColor;

// distance_to returns the distance from p to the segment from a to b.
float distance_to(vec2 p, vec2 a, vec2 b) {
  vec2 ab = b - a;
  float len = length(ab);
  vec2 pa = p - a;
  vec2 pb = p - b;
  if (len == 0.0) return length(pa);
  vec2 dir = ab / len;
  if (dot(pa, dir) <= 0.0) return length(pa);
  if (dot(pb, dir) >= 0.0) return length(pb);
  // Across from the nearer end, which stays precise when the other end is far away.
  vec2 near = dot(pa, pa) < dot(pb, pb) ? pa : pb;
  return abs(near.x * dir.y - near.y * dir.x);
}

// Colors each pixel by how much of it lies within half the width of the line. Each
// pixel takes its color from the nearest segment only, so the round ends of two
// segments that meet never blend twice into one pixel. A tie goes to the later segment.
// Every segment computes the same distances from the same samples and the same pixel
// position, so exactly one of two neighbors keeps each pixel.
//
// Two equal samples, as min-max gives for a group of equal values, make a segment of
// zero length that ties with both neighbors behind its point and hides them from each
// other. A tie between it and a longer segment goes to the zero-length one, so it keeps
// only the pixels that both neighbors would tie on. Three or more equal samples in a
// row can still blend twice near their point, because no segment then sees both
// neighbors.
void main(void) {
  vec2 p = gl_FragCoord.xy - 0.5 * u_viewport;
  float dist = distance_to(p, v_start, v_end);
  bool zero = v_start == v_end;
  if (u_joined.x > 0.5) {
    float prev = distance_to(p, v_before, v_start);
    if (prev < dist || (prev == dist && v_before == v_start && !zero)) discard;
  }
  if (u_joined.y > 0.5) {
    float next = distance_to(p, v_end, v_after);
    if (next < dist || (next == dist && !(zero && v_end != v_after))) discard;
  }
  float coverage = clamp(u_half_width + 0.5 - dist, 0.0, 1.0);
  fragColor = vec4(u_color.rgb * u_color.a, u_color.a) * coverage;
}
