// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { observe, TimeSpan } from "@synnaxlabs/x";

/** Key names a lens: what the schematic keeps bright. */
export type Key = "all" | "active" | "controls";

/** Facts is what a part knows of itself that a lens reads. */
export interface Facts {
  /** Whether live data says that the part is open, on, or moving. */
  active?: boolean;
  /** Whether a person can send a command with the part. */
  control?: boolean;
  /** Whether the part shows a measured value. */
  reading?: boolean;
  /**
   * Whether that value is in a band with a color that is not normal, or names an entry
   * that is marked abnormal.
   */
  offNominal?: boolean;
  /** Whether the data of the part is stale, missing, or on a deleted channel. */
  lost?: boolean;
}

const KEEPS: Record<Key, (facts: Facts) => boolean> = {
  all: () => true,
  active: ({ active, offNominal, lost }) =>
    active === true || offNominal === true || lost === true,
  controls: ({ control, reading, lost }) =>
    control === true || reading === true || lost === true,
};

// REST is how long a part stays bright after it comes to rest, so a pulse or a noisy
// rate never flickers.
const REST = TimeSpan.seconds(1);

/** Focus is the parts that stay bright over any lens. */
export interface Focus {
  parts: ReadonlySet<string>;
  /** Whether a part that lost its data fades too when it is not in parts. */
  fadesLost?: boolean;
}

/**
 * Store holds which parts of one schematic its lens keeps bright. A part with no facts
 * shows only under the lens that shows everything.
 */
export class Store {
  private lens: Key;
  private readonly facts = new Map<string, Facts>();
  private readonly kept = new Set<string>();
  // The parts that came to rest and fade when their timer ends.
  private readonly resting = new Map<string, ReturnType<typeof setTimeout>>();
  private hovered: string | null = null;
  private focus: Focus | null = null;
  private readonly observer = new observe.Observer<void>();

  constructor(lens: Key) {
    this.lens = lens;
  }

  readonly subscribe = (onChange: () => void): (() => void) =>
    this.observer.onChange(onChange);

  /**
   * @returns whether the part draws faded. The part under the pointer never does, nor
   * does one that lost its data, unless the focus fades it.
   */
  isFaded(key: string): boolean {
    if (this.hovered === key) return false;
    const { focus } = this;
    if (this.facts.get(key)?.lost === true && focus?.fadesLost !== true) return false;
    if (focus != null) return !focus.parts.has(key);
    return this.lens !== "all" && !this.kept.has(key);
  }

  /** @returns the keys among keys that draw faded. */
  filterFaded(keys: string[]): string[] {
    return this.lens === "all" && this.focus == null
      ? []
      : keys.filter((key) => this.isFaded(key));
  }

  readonly getLens = (): Key => this.lens;

  /** setFocus keeps only the given parts bright, over any lens, until it gets null. */
  setFocus(focus: Focus | null): void {
    if (this.focus === focus) return;
    this.focus = focus;
    this.observer.notify();
  }

  /** setLens applies to every part at once, with no wait for a part at rest. */
  setLens(lens: Key): void {
    if (this.lens === lens) return;
    this.lens = lens;
    this.resting.forEach((timer) => clearTimeout(timer));
    this.resting.clear();
    this.kept.clear();
    this.facts.forEach((facts, key) => {
      if (KEEPS[lens](facts)) this.kept.add(key);
    });
    this.observer.notify();
  }

  setHovered(key: string | null): void {
    if (this.hovered === key) return;
    this.hovered = key;
    if (this.lens !== "all") this.observer.notify();
  }

  report(key: string, facts: Facts): void {
    const wasLost = this.facts.get(key)?.lost === true;
    this.facts.set(key, facts);
    if (this.focus != null && wasLost !== (facts.lost === true)) this.observer.notify();
    if (KEEPS[this.lens](facts)) {
      this.wake(key);
      if (this.kept.has(key)) return;
      this.kept.add(key);
      this.observer.notify();
      return;
    }
    if (!this.kept.has(key) || this.resting.has(key)) return;
    const timer = setTimeout(() => {
      this.resting.delete(key);
      this.kept.delete(key);
      this.observer.notify();
    }, REST.milliseconds);
    this.resting.set(key, timer);
  }

  remove(key: string): void {
    this.wake(key);
    this.facts.delete(key);
    this.kept.delete(key);
  }

  private wake(key: string): void {
    clearTimeout(this.resting.get(key));
    this.resting.delete(key);
  }
}
