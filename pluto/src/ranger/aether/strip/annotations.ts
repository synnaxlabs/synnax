// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { color, ranger, Synnax } from "@synnaxlabs/client";
import { TimeRange } from "@synnaxlabs/x";

import { color as aetherColor } from "@/color/aether";
import { flux } from "@/flux/aether";
import { ranger as aetherRanger } from "@/ranger/aether";
import type { status } from "@/status/aether";

/**
 * The most ranges that a strip draws for one viewport. A denser viewport draws none:
 * the strip cannot label them legibly, and the Core answers a limited query in key
 * order, so drawing a truncated answer would show an arbitrary subset that changes as
 * the viewport moves.
 */
const MAX_ANNOTATIONS = 100;

// The fetch window is the viewport padded by its span on each side, so a pan or a live
// strip's slide queries again at most once per viewport span.
const WINDOW_SPANS = 3n;

// One over the cap, so a saturated answer is distinguishable from a full one.
const FETCH_LIMIT = Number(WINDOW_SPANS) * MAX_ANNOTATIONS + 1;

const pad = (viewport: TimeRange): TimeRange =>
  new TimeRange(
    viewport.start.sub(viewport.span),
    viewport.end.add(viewport.span),
  ).boundBy(TimeRange.MAX);

// Zooming in 2x also queries again, so a saturated answer does not blank the strip at
// every deeper zoom.
const covers = (window: TimeRange, viewport: TimeRange): boolean =>
  window.contains(viewport) &&
  window.span.valueOf() <= 2n * WINDOW_SPANS * viewport.span.valueOf();

export interface AnnotationsProps {
  /** Called when the ranges or the named colors change. */
  onChange: () => void;
  handleError: status.ErrorHandler;
}

/** Holds the ranges that a strip draws, and the named colors that they use. */
export class Annotations {
  /** The named colors by key. */
  named = new Map<color.Key, color.Named>();
  private windows: TimeRange[] = [];
  private readonly retrieve: flux.Retrieve<aetherRanger.ListQuery, ranger.Range[]>;
  private readonly colors: flux.Retrieve<aetherColor.ListQuery, color.Named[]>;

  constructor({ onChange, handleError }: AnnotationsProps) {
    this.retrieve = new flux.Retrieve({
      definition: aetherRanger.listDefinition,
      onChange,
      onError: (error) => handleError(error, "Failed to retrieve ranges"),
    });
    this.colors = new flux.Retrieve({
      definition: aetherColor.listDefinition,
      onChange: () => {
        this.named = new Map((this.colors.value ?? []).map((c) => [c.key, c]));
        onChange();
      },
      onError: (error) => handleError(error, "Failed to retrieve colors"),
    });
  }

  /** @returns the loaded ranges in the viewports, or none when they are too dense. */
  within(viewports: TimeRange[]): ranger.Range[] {
    const fetched = this.retrieve.value ?? [];
    if (fetched.length >= FETCH_LIMIT) return [];
    const inView = fetched.filter(({ timeRange: { start, end } }) =>
      viewports.some(
        (v) => end.valueOf() >= v.start.valueOf() && start.valueOf() <= v.end.valueOf(),
      ),
    );
    return inView.length > MAX_ANNOTATIONS ? [] : inView;
  }

  /** Loads the ranges in and near the viewports. */
  update(client: Synnax, viewports: TimeRange[]): void {
    const { windows } = this;
    if (
      windows.length !== viewports.length ||
      viewports.some((v, i) => !covers(windows[i], v))
    )
      this.windows = viewports.map(pad);
    this.retrieve.update(client, {
      where:
        this.windows.length === 1
          ? { overlaps: this.windows[0] }
          : { or: this.windows.map((overlaps) => ({ overlaps })) },
      limit: FETCH_LIMIT,
    });
    this.colors.update(client, {});
  }

  close(): void {
    this.retrieve.close();
    this.colors.close();
  }
}
