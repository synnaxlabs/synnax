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

in vec2 v_pos;
flat in float v_length;

out vec4 fragColor;

// Colors each pixel by how much of it lies within half the width of the segment. Where
// two segments meet, their round ends overlap into a round join.
void main(void) {
  float dist = length(vec2(v_pos.x - clamp(v_pos.x, 0.0, v_length), v_pos.y));
  float coverage = clamp(u_half_width + 0.5 - dist, 0.0, 1.0);
  fragColor = vec4(u_color.rgb * u_color.a, u_color.a) * coverage;
}
