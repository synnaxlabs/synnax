// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan } from "@synnaxlabs/x";
import * as z from "zod";

import { agree, type AgreeOptions, approaches } from "@/vis/command/aether/agree";

// A device that responds sooner shows no light, which would only flash.
const SHOWN_AFTER = TimeSpan.milliseconds(200);
/** How long a control waits for an answer to what a person sent. */
export const TIMEOUT = TimeSpan.seconds(5);

const waitPhaseZ = z.enum(["idle", "waiting", "unapplied"]);

/**
 * What a control shows of the value that a person sent from it. It is waiting while the
 * device can still respond, and unapplied once the device did not.
 */
export type WaitPhase = z.infer<typeof waitPhaseZ>;

/** Sent is the value that a person sent last from a control. */
export interface Sent<V> {
  /** value is null before the first send. */
  value: V | null;
  /** sends is how many values the control has sent. A rise marks a new one. */
  sends: number;
  /** waits is false once nothing can answer the value, as when another follows it. */
  waits: boolean;
}

/**
 * @returns the state that a leaf adds to wait for what a person sent, a value of the
 * given schema.
 */
export const waitStateZ = <V extends z.ZodType>(value: V) =>
  z.object({
    // sent is the value that a person sent last from the control that the leaf belongs
    // to. Absent, the leaf waits for nothing.
    sent: z
      .object({ value: value.nullable(), sends: z.number(), waits: z.boolean() })
      .optional(),
    // wait is what the control shows of sent. LeafWait sets it.
    wait: waitPhaseZ.default("idle"),
  });

interface Open<V> {
  value: V;
  /** What the device reported when the value went out, or null when nobody knows it. */
  from: V | null;
  /** from, or else the first value that the device reported after it. */
  base: V | null;
  /** What the device reported last. */
  reported: V | null;
}

/**
 * Wait follows a value that a person sent until the device reports it. It starts to
 * show after 0.2 seconds and stops after 5. The value is unapplied when the device did
 * not move toward it by then, until the device reports it or the person sends again.
 */
export class Wait<V extends number | string> {
  private readonly onChange: () => void;
  private _phase: WaitPhase = "idle";
  private open: Open<V> | null = null;
  // The sends that were looked at. A value sent before the first look is an old one.
  private sends: number | null = null;
  private timeout?: ReturnType<typeof setTimeout>;

  /** @param onChange - Runs after each change of the phase. */
  constructor(onChange: () => void) {
    this.onChange = onChange;
  }

  get phase(): WaitPhase {
    return this._phase;
  }

  /**
   * Call it on each change of sent and of what the device reports.
   * @param reported - The value that the device reports, or null for none.
   */
  update(
    { value, sends, waits }: Sent<V>,
    reported: V | null,
    { precision }: Pick<AgreeOptions, "precision"> = {},
  ): void {
    const isNew = this.sends != null && sends > this.sends;
    this.sends = sends;
    if (value == null || !waits) {
      this.stop();
      return;
    }
    if (isNew) this.start(value, reported);
    const { open } = this;
    if (open == null) return;
    // The channel can hold another value than the one sent, such as a rounded number.
    open.value = value;
    open.reported = reported;
    open.base ??= reported;
    const from = typeof open.from === "number" ? open.from : undefined;
    if (reported != null && agree(value, reported, { from, precision })) this.stop();
  }

  /** Ends the wait. */
  stop(): void {
    clearTimeout(this.timeout);
    this.open = null;
    this.show("idle");
  }

  private start(value: V, reported: V | null): void {
    clearTimeout(this.timeout);
    this.open = { value, from: reported, base: reported, reported };
    // A light that shows goes on, so a second send never makes it blink.
    if (this._phase === "waiting") {
      this.timeout = setTimeout(() => this.expire(), TIMEOUT.milliseconds);
      return;
    }
    this.show("idle");
    this.timeout = setTimeout(() => {
      this.timeout = setTimeout(
        () => this.expire(),
        TIMEOUT.sub(SHOWN_AFTER).milliseconds,
      );
      this.show("waiting");
    }, SHOWN_AFTER.milliseconds);
  }

  private expire(): void {
    const { open } = this;
    if (open == null) return;
    const { value, base, reported } = open;
    if (base != null && reported != null && approaches(value, reported, base))
      this.stop();
    else this.show("unapplied");
  }

  private show(phase: WaitPhase): void {
    if (phase === this._phase) return;
    this._phase = phase;
    this.onChange();
  }
}

interface WaitState<V> {
  sent?: Sent<V>;
  wait: WaitPhase;
}

interface Leaf<S> {
  readonly state: S;
  setState: (next: (prev: S) => S) => void;
}

/** What the device of a leaf reports. */
export interface Reading<V> {
  /** value is null while the device reports nothing. */
  value: V | null;
  /** Whether value is in another kind of unit than the one that was sent. */
  mismatched?: boolean;
  /** How many decimals a number shows with. */
  precision?: number;
}

/**
 * LeafWait follows the value that a person sent from the control of a leaf, and sets
 * the wait of the leaf to what the control shows of it.
 */
export class LeafWait<
  V extends number | string,
  S extends WaitState<V> = WaitState<V>,
> {
  private readonly sent: () => Sent<V> | undefined;
  private readonly read: () => Reading<V>;
  private readonly report: () => void;
  private wait?: Wait<V>;

  /** @param read - Returns what the device reports now. */
  constructor(leaf: Leaf<S>, read: () => Reading<V>) {
    this.sent = () => leaf.state.sent;
    this.read = read;
    this.report = () => {
      const wait = this.wait?.phase ?? "idle";
      if (wait !== leaf.state.wait) leaf.setState((s) => ({ ...s, wait }));
    };
  }

  /** Call it in each afterUpdate of the leaf, and for each sample of the device. */
  update(): void {
    const sent = this.sent();
    if (sent == null) {
      this.wait?.stop();
      return;
    }
    this.wait ??= new Wait(this.report);
    const { value, mismatched, precision } = this.read();
    // A number in another kind of unit says nothing of the one that was sent.
    const waits = sent.waits && mismatched !== true;
    this.wait.update({ ...sent, waits }, value, { precision });
    // An update from main can carry the phase from before the last change.
    this.report();
  }

  /** Ends the wait, for a leaf that is deleted. */
  stop(): void {
    this.wait?.stop();
  }
}
