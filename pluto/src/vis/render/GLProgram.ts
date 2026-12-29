// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color, type destructor, errors, xy } from "@synnaxlabs/x";

import type { GLContext } from "@/vis/render/GLContext";

const errorCompile = (msg: string): Error =>
  new Error(`failed to compile webgl program: ${msg}`);

/**
 * Calls create, which compiles programs on gl. Every compile on a lost context fails,
 * so a failure then says nothing of the programs.
 * @returns undefined when the context is lost. Compile again when it is restored.
 * @throws {Error} if create throws on a live context.
 */
export const createPrograms = <T>(
  gl: WebGL2RenderingContext,
  create: () => T,
): T | undefined => {
  try {
    return create();
  } catch (e) {
    if (gl.isContextLost()) return undefined;
    throw errors.fromUnknown(e);
  }
};

/** A general purpose compiler and utility container for working with WebGL programs. */
export class GLProgram {
  /** The render context used by this program. */
  readonly renderCtx: GLContext;
  /** The underlying webgl program. */
  readonly prog: WebGLProgram;
  /** The code for the vertex shader. */
  private readonly vertShader: string;
  /** The code for the fragment shader. */
  private readonly fragShader: string;
  uniformLocCache = new Map<string, WebGLUniformLocation>();

  /**
   * @constructor compiles the given vertex and fragment shaders under the given render
   * context into a program.
   * @param ctx - The render context to use.
   * @param vertShader - The vertex shader code.
   * @param fragShader - The fragment shader code.
   */
  constructor(ctx: GLContext, vertShader: string, fragShader: string) {
    this.renderCtx = ctx;
    const prog = ctx.gl.createProgram();
    if (prog == null) throw errorCompile("failed to create program");
    this.prog = prog;
    this.vertShader = vertShader;
    this.fragShader = fragShader;
    this.compile();
  }

  /** Sets the current program as the active program used by the context. */
  setAsActive(): destructor.Destructor {
    this.renderCtx.gl.useProgram(this.prog);
    return (): void => this.renderCtx.gl.useProgram(null);
  }

  /** Sets a uniform XY coordinate value. */
  uniformXY(name: string, value: xy.Crude): void {
    this.renderCtx.gl.uniform2fv(this.getUniformLoc(name), xy.couple(value));
  }

  /** Sets a uniform float value. */
  uniformFloat(name: string, value: number): void {
    this.renderCtx.gl.uniform1f(this.getUniformLoc(name), value);
  }

  /** Sets a uniform color value. */
  uniformColor(name: string, value: color.Color): void {
    this.renderCtx.gl.uniform4fv(this.getUniformLoc(name), color.rgba1(value));
  }

  private getUniformLoc(name: string): WebGLUniformLocation {
    const v = this.uniformLocCache.get(name);
    if (v != null) return v;
    const loc = this.renderCtx.gl.getUniformLocation(this.prog, name);
    if (loc == null) throw new Error(`unexpected missing uniform ${name}`);
    this.uniformLocCache.set(name, loc);
    return loc;
  }

  private compile(): void {
    const gl = this.renderCtx.gl;
    this.compileShader(this.vertShader, gl.VERTEX_SHADER);
    this.compileShader(this.fragShader, gl.FRAGMENT_SHADER);
    gl.linkProgram(this.prog);
    const linked = gl.getProgramParameter(this.prog, gl.LINK_STATUS) as GLboolean;
    if (!linked) throw errorCompile(gl.getProgramInfoLog(this.prog) ?? "unknown");
  }

  private compileShader(shader: string, type: number): void {
    const gl = this.renderCtx.gl;
    const vs = gl.createShader(type);
    if (vs == null) throw new Error("null shader encountered");
    gl.shaderSource(vs, shader);
    gl.compileShader(vs);
    const compiled = gl.getShaderParameter(vs, gl.COMPILE_STATUS) as GLboolean;
    if (!compiled) {
      const error = gl.getShaderInfoLog(vs);
      gl.deleteShader(vs);
      throw errorCompile(error ?? "unknown");
    }
    gl.attachShader(this.prog, vs);
  }
}
