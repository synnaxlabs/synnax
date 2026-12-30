// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { theme } from "@synnaxlabs/lyra/theme";
import type { destructor } from "@synnaxlabs/x";
import type { z } from "zod";

import type { aether } from "@/aether/aether";
import { telem } from "@/telem/aether";
import { theming } from "@/theming/aether";
import { fade } from "@/vis/fade/aether";
import { render } from "@/vis/render";
import { staleness } from "@/vis/staleness/aether";

/** stateZ is the state that a component adds to draw a live value. */
export const stateZ = staleness.stateZ.extend(fade.stateZ.shape);

interface State extends z.infer<typeof stateZ> {}

interface Leaf<S extends State> {
  readonly key: string;
  readonly state: S;
  setState: (next: (prev: S) => S) => void;
}

export interface Props<V extends number | string> {
  source: telem.Spec;
  /**
   * Returns what the component draws of a value, to skip the values that look the same.
   * Without it, each new value draws.
   */
  look?: (value: V) => number | string;
  /** Runs for each sample that looks different, before it draws. */
  onChange?: () => void;
  /** Runs for each sample that looks the same, which does not draw. */
  onRepeat?: (value: V) => void;
}

// Look is what a component draws of the newest value.
interface Look extends Pick<
  telem.Result<unknown>,
  "unit" | "converted" | "mismatched"
> {
  value: number | string;
  deleted: boolean;
}

const isSame = (a: Look, b: Look): boolean =>
  Object.is(a.value, b.value) &&
  a.unit === b.unit &&
  a.converted === b.converted &&
  a.mismatched === b.mismatched &&
  a.deleted === b.deleted;

/**
 * Live holds what a component needs to draw the newest value of a source on the canvas.
 * It asks for a frame when the look of the value or its staleness changes.
 */
export class Live<V extends number | string, S extends State = State> {
  readonly theme: theme.Theme;
  readonly renderCtx: render.Context;
  readonly requestRender: render.Requestor;
  readonly source: telem.Source<V>;
  readonly fade: fade.Fade;
  private readonly staleness: staleness.Registration;
  // The registration can outlive this Live, so it asks through the newest requestor.
  private readonly requestor: { current: render.Requestor };
  private readonly stopListening: destructor.Destructor;

  /**
   * Call it in each afterUpdate of the leaf, and keep the result for the next.
   * @param prev - The result of the last call, which the new one takes over.
   */
  constructor(
    ctx: aether.Context,
    prev: Live<V> | undefined,
    leaf: Leaf<S>,
    { source, look = (v) => v, onChange, onRepeat }: Props<V>,
  ) {
    this.fade = prev?.fade ?? new fade.Fade();
    this.fade.update(leaf.state.faded);
    this.renderCtx = render.Context.use(ctx);
    this.theme = theming.use(ctx);
    this.requestRender = render.useRequestor(ctx, leaf.key);
    this.requestor = prev?.requestor ?? { current: this.requestRender };
    this.requestor.current = this.requestRender;
    this.source = telem.useSource<V>(ctx, source, prev?.source);
    this.staleness = staleness.useStateRegistration(
      ctx,
      prev?.staleness,
      leaf,
      this.source,
      () => this.requestor.current("data"),
    );
    prev?.stopListening();
    let last: Look | undefined;
    this.stopListening = this.source.onChange(() => {
      this.staleness.received();
      const { data, unit, converted, mismatched, status } = this.source.value();
      const next: Look = {
        value: look(data),
        unit,
        converted,
        mismatched,
        deleted: status === telem.DELETED_STATUS,
      };
      if (last != null && isSame(next, last)) {
        onRepeat?.(data);
        return;
      }
      last = next;
      onChange?.();
      this.requestRender("data");
    });
    this.requestRender("layout");
  }

  /** Starts the stream of the source, for a component that has nothing to lay out. */
  start(): void {
    this.source.value();
  }

  /** Asks for the next frame of a fade that is not over. Call it after each draw. */
  continueFade(): void {
    if (this.fade.easing) this.requestRender("tool");
  }

  /** Releases the source, and draws the frame without the component. */
  cleanup(): void {
    this.stopListening();
    this.staleness.cleanup();
    this.source.cleanup?.();
    this.requestRender("layout");
  }
}
