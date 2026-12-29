// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { render } from "@/vis/render";
import { canvasTest } from "@/vis/render/testutil";

describe("render.GLProgram", () => {
  describe("constructor", () => {
    it("should throw the link log when the program does not link", () => {
      const { gl } = canvasTest.createGL({
        getProgramParameter: () => false,
        getProgramInfoLog: () => "varying v_pos not written",
      });
      const ctx = { gl } as unknown as render.GLContext;
      expect(() => new render.GLProgram(ctx, "vert", "frag")).toThrow(
        "failed to compile webgl program: varying v_pos not written",
      );
    });

    it("should throw the shader log when a shader does not compile", () => {
      const { gl } = canvasTest.createGL({
        getShaderParameter: () => false,
        getShaderInfoLog: () => "syntax error",
      });
      const ctx = { gl } as unknown as render.GLContext;
      expect(() => new render.GLProgram(ctx, "vert", "frag")).toThrow(
        "failed to compile webgl program: syntax error",
      );
    });

    it("should not throw while the context is lost", () => {
      const { gl } = canvasTest.createGL(canvasTest.LOST);
      const ctx = { gl } as unknown as render.GLContext;
      expect(() => new render.GLProgram(ctx, "vert", "frag")).not.toThrow();
    });
  });
});
