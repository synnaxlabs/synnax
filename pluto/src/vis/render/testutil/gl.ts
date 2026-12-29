// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Call } from "@/vis/render/testutil/Recorder";

/** Stand-in values for the WebGL enums that recorded calls are asserted against. */
export const GL_ENUMS = {
  ARRAY_BUFFER: 1,
  FLOAT: 2,
  UNSIGNED_BYTE: 3,
  STATIC_DRAW: 4,
  DYNAMIC_DRAW: 5,
  VERTEX_SHADER: 8,
  FRAGMENT_SHADER: 9,
  COMPILE_STATUS: 10,
  TRIANGLES: 11,
  DEPTH_TEST: 12,
  STENCIL_TEST: 13,
  CULL_FACE: 14,
  DITHER: 15,
  QUERY_RESULT_AVAILABLE: 16,
  QUERY_RESULT: 17,
  TRIANGLE_STRIP: 18,
  BLEND: 19,
  LINK_STATUS: 20,
};

type Returns = Record<string, (...args: unknown[]) => unknown>;

const RETURNS: Returns = {
  createProgram: () => ({}),
  createShader: () => ({}),
  createBuffer: () => ({}),
  createVertexArray: () => ({}),
  getShaderParameter: () => true,
  getProgramParameter: () => true,
  getAttribLocation: () => 0,
  getUniformLocation: (_, name) => ({ name }),
  isContextLost: () => false,
};

/** What a lost context returns: its queries give null, and its handles do nothing. */
export const LOST: Returns = {
  isContextLost: () => true,
  getShaderParameter: () => null,
  getShaderInfoLog: () => null,
  getProgramParameter: () => null,
  getProgramInfoLog: () => null,
  getAttribLocation: () => -1,
  getUniformLocation: () => null,
};

/** What a lost context returns in older browsers, such as Safari 26: no handles. */
export const LOST_NO_HANDLES: Returns = {
  ...LOST,
  createProgram: () => null,
  createShader: () => null,
  createBuffer: () => null,
  createVertexArray: () => null,
  createFramebuffer: () => null,
  createRenderbuffer: () => null,
};

export interface RecordingGL {
  gl: WebGL2RenderingContext;
  /** Every GL method call, in encounter order. */
  calls: Call[];
}

/**
 * Creates a WebGL2 context that records every method call. Calls that return a handle
 * hand back a stub.
 * @param returns - Replaces the return value of the named methods. Each function gets
 * the arguments of the call.
 */
export const createGL = (returns: Returns = {}): RecordingGL => {
  const calls: Call[] = [];
  const target: Record<string, unknown> = { ...GL_ENUMS };
  const handler: ProxyHandler<Record<string, unknown>> = {
    get(t, prop) {
      if (typeof prop !== "string") return undefined;
      t[prop] ??= (...args: unknown[]): unknown => {
        calls.push({ op: prop, args });
        return (returns[prop] ?? RETURNS[prop])?.(...args);
      };
      return t[prop];
    },
  };
  return { gl: new Proxy(target, handler) as unknown as WebGL2RenderingContext, calls };
};
