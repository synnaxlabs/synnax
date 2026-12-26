// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { xy } from "@synnaxlabs/x";

import { speed } from "@/schematic/flow/states";
import { staleness } from "@/vis/staleness/aether";

const PERIOD = 36;
const PACKET = 12;
const SPACING = 34;
const EASE = 0.25;

export interface Pattern {
  length: number;
  front: number;
}

export const BORE = { length: 26, front: 0.32 };
export const WIRE = { length: 14, front: 0.9 };
export const DATA = { length: PACKET, front: 0.95 };

interface Packet {
  distance: number;
  reverse: boolean;
}

/** Packets finish crossing at a fixed speed even after the sender stops. */
class Packets {
  private due = 1;
  private flying: Packet[] = [];

  advance(dt: number, rate: number, total: number): boolean {
    this.due += (Math.abs(rate) * dt) / 1.2;
    if (rate !== 0 && this.due >= 1) {
      this.due--;
      this.flying.push({ distance: 0, reverse: rate < 0 });
    }
    for (const packet of this.flying) packet.distance += 66 * dt;
    while (this.flying.length && this.flying[0].distance > total + PACKET)
      this.flying.shift();
    if (this.flying.length === 0 && rate === 0) this.due = 1;
    return this.flying.length > 0;
  }

  dashes(length: number, total: number): string {
    const spans = this.flying.map(({ distance, reverse }) => {
      const start = reverse ? total - distance : distance - length;
      return [Math.max(0, start), Math.min(total, start + length)];
    });
    const dash = [0];
    let at = 0;
    for (const [start, end] of spans.sort((a, b) => a[0] - b[0])) {
      const from = Math.max(at, start);
      if (end <= from) continue;
      dash.push(from - at, end - from);
      at = end;
    }
    dash.push(total + 1);
    return dash.join(" ");
  }
}

const chevrons = (
  points: xy.XY[],
  phase: number,
  sign: number,
  width: number,
): string => {
  let d = "";
  const half = Math.min(2.6, Math.max(0.5, (width - 1.5) / 2));
  let offset = ((phase % SPACING) + SPACING) % SPACING;
  for (let i = 1; i < points.length; i++) {
    const a = points[i - 1],
      b = points[i];
    const dx = b.x - a.x,
      dy = b.y - a.y;
    const len = Math.hypot(dx, dy);
    if (len === 0) continue;
    const ux = dx / len,
      uy = dy / len;
    for (let at = offset; at < len; at += SPACING) {
      if (at < 6 || len - at < 6) continue;
      const x = a.x + ux * at,
        y = a.y + uy * at;
      const tx = x - sign * ux * 2,
        ty = y - sign * uy * 2;
      d += `M${tx - uy * half},${ty + ux * half}L${x + sign * ux * 1.5},${y + sign * uy * 1.5}L${tx + uy * half},${ty - ux * half}`;
    }
    offset = (((offset - len) % SPACING) + SPACING) % SPACING;
  }
  return d;
};

export interface Sample {
  fraction: number;
  stale: boolean;
}

export interface Track {
  marks: SVGGElement;
  pattern: Pattern;
  width: number;
  vacuum?: xy.XY[];
  offset: number;
  total: number;
}

/** Motion holds one line's phase across path edits and telemetry updates. */
export class Motion {
  private phase = 0;
  private last?: number;
  private velocity = 0;
  private alpha = 0;
  private target = 0;
  private forward?: boolean;
  private packets?: Packets;
  private sample?: Sample;
  private track?: Track;

  /** Start the next reading at its own speed after the line loses flow data. */
  reset(): void {
    this.track = undefined;
    this.sample = undefined;
  }

  update(track: Track, sample: Sample, reduced: boolean): boolean {
    const { fraction, stale } = sample;
    const target = speed(fraction, track.vacuum == null ? 66 : 24);
    if (this.track?.pattern !== track.pattern) {
      this.packets = track.pattern === DATA ? new Packets() : undefined;
      this.velocity = target;
      this.alpha = target === 0 ? 0 : 1;
      this.last = undefined;
      // Packets move by their dashes, so they take no offset from an earlier pattern.
      for (const layer of track.marks.children)
        layer.removeAttribute("stroke-dashoffset");
    }
    this.target = target;
    this.sample = sample;
    if (
      this.track?.marks !== track.marks ||
      this.track?.pattern !== track.pattern ||
      (this.track.vacuum != null) !== (track.vacuum != null)
    )
      this.forward = undefined;
    this.track = track;
    if (stale || reduced) {
      this.last = undefined;
      if (reduced) {
        this.velocity = target;
        this.alpha = target === 0 ? 0 : 1;
      }
      this.paint();
      return false;
    }
    return this.advance(0);
  }

  step(now: number): boolean {
    const dt = Math.min(0.1, Math.max(0, (now - (this.last ?? now)) / 1000));
    const moving = this.advance(dt);
    this.last = moving ? now : undefined;
    return moving;
  }

  private advance(dt: number): boolean {
    const { track, sample } = this;
    if (track == null || sample == null || sample.stale) return false;
    const k = 1 - Math.exp(-dt / EASE);
    this.velocity += (this.target - this.velocity) * k;
    if (Math.abs(this.velocity - this.target) < 0.01) this.velocity = this.target;
    this.phase =
      (this.phase + this.velocity * dt) % (track.vacuum == null ? PERIOD : SPACING);
    if (this.packets != null)
      this.alpha = this.packets.advance(dt, speed(sample.fraction, 1), track.total)
        ? 1
        : 0;
    else {
      this.alpha += ((this.target === 0 ? 0 : 1) - this.alpha) * k;
      if (this.alpha < 0.001) this.alpha = 0;
    }
    this.paint();
    return this.target !== 0 || this.alpha > 0;
  }

  private paint(): void {
    const { track, sample } = this;
    if (track == null || sample == null) return;
    const { marks, width, vacuum, pattern, total, offset } = track;
    const alpha =
      this.packets == null
        ? this.alpha * Math.min(1, Math.abs(this.velocity) / 6)
        : this.alpha;
    const opacity = String(alpha * (sample.stale ? staleness.OPACITY : 1));
    if (marks.getAttribute("opacity") !== opacity)
      marks.setAttribute("opacity", opacity);
    if (alpha === 0) return;
    const phase = this.phase - offset;
    if (vacuum != null) {
      marks.firstElementChild?.setAttribute(
        "d",
        chevrons(vacuum, phase, Math.sign(this.velocity), width),
      );
      return;
    }
    const forward = this.velocity > 0;
    if (this.packets == null) {
      // Chromium caches a style for each value that an element inherits. On the group,
      // an offset that changes each frame fills that cache and makes each frame slower.
      const shift = String(-phase);
      for (const layer of marks.children)
        layer.setAttribute("stroke-dashoffset", shift);
      if (this.forward === forward) return;
      this.forward = forward;
    }
    const count = marks.childElementCount;
    for (let i = 0; i < count; i++) {
      const length = (pattern.length * (i + 1)) / count;
      const gap = PERIOD - length;
      // A zero dash puts the gap first. Every layer then takes the same offset.
      const dashes =
        this.packets?.dashes(length, total) ??
        (forward ? `0 ${gap} ${length} 0` : `${length} ${gap}`);
      marks.children[i].setAttribute("stroke-dasharray", dashes);
    }
  }
}

/** FADE is how long a fade takes to reach its target opacity, in milliseconds. */
const FADE = 250;

/**
 * Fade eases the opacity of one element to a target on the motion loop, with a cubic
 * ease out.
 */
export class Fade {
  private el?: Element;
  private value?: number;
  private from = 0;
  private target = 0;
  private start?: number;

  /**
   * Sets the opacity that el eases to. A new element and reduced motion take the target
   * at once, so a line does not fade in when it first draws.
   * @returns whether the fade needs frames from the loop.
   */
  update(el: Element, target: number, reduced: boolean): boolean {
    if (this.el !== el || this.value == null || reduced) {
      this.el = el;
      this.value = target;
      this.target = target;
      this.start = undefined;
      this.paint();
      return false;
    }
    if (target !== this.target) {
      this.from = this.value;
      this.target = target;
      this.start = undefined;
    }
    return this.value !== this.target;
  }

  step(now: number): boolean {
    if (this.value == null) return false;
    if (this.start == null) this.start = now;
    const t = Math.min(1, (now - this.start) / FADE);
    this.value =
      t === 1
        ? this.target
        : this.from + (this.target - this.from) * (1 - (1 - t) ** 3);
    this.paint();
    if (t < 1) return true;
    this.start = undefined;
    return false;
  }

  private paint(): void {
    const opacity = String(this.value);
    if (this.el?.getAttribute("opacity") !== opacity)
      this.el?.setAttribute("opacity", opacity);
  }
}
