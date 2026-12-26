// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";
import * as z from "zod";

import type { Factory } from "@/telem/aether/factory";
import {
  AbstractSource,
  type NumberSource,
  type NumberSourceSpec,
  type Result,
  type Spec,
  success,
  type Telem,
} from "@/telem/aether/telem";

export class StaticFactory implements Factory {
  type = "static";
  create(spec: Spec): Telem | null {
    switch (spec.type) {
      case FixedNumber.TYPE:
        return new FixedNumber(spec.props);
      case Clock.TYPE:
        return new Clock(spec.props);
      default:
        return null;
    }
  }
}

export const fixedNumberPropsZ = z.number();

export type FixedNumberProps = z.infer<typeof fixedNumberPropsZ>;

export class FixedNumber
  extends AbstractSource<typeof fixedNumberPropsZ>
  implements NumberSource
{
  static readonly TYPE = "static-numeric";
  schema = fixedNumberPropsZ;

  value(): Result<number> {
    return success(this.props);
  }
}

export const clockPropsZ = z.object({ period: TimeSpan.z });

export type ClockProps = z.input<typeof clockPropsZ>;

/**
 * A number source that counts the periods elapsed since the Unix epoch and notifies at
 * each period boundary. Clocks with the same period tick in phase.
 */
export class Clock extends AbstractSource<typeof clockPropsZ> implements NumberSource {
  static readonly TYPE = "clock";
  schema = clockPropsZ;

  private timeout?: ReturnType<typeof setTimeout>;

  constructor(props: unknown) {
    super(props);
    this.schedule();
  }

  value(): Result<number> {
    return success(
      Math.floor(TimeStamp.now().milliseconds / this.props.period.milliseconds),
    );
  }

  override cleanup(): void {
    clearTimeout(this.timeout);
  }

  private schedule(): void {
    const period = this.props.period.milliseconds;
    const delay = period - (TimeStamp.now().milliseconds % period);
    this.timeout = setTimeout(() => {
      this.observer.notify();
      this.schedule();
    }, delay);
  }
}

export const fixedNumber = (value: number): NumberSourceSpec => ({
  type: FixedNumber.TYPE,
  props: value,
  variant: "source",
  valueType: "number",
});

export const clock = (props: ClockProps): NumberSourceSpec => ({
  type: Clock.TYPE,
  props,
  variant: "source",
  valueType: "number",
});

/** The clock of every flash: an odd tick starts the half of a flash that dims. */
export const flashClock = (): NumberSourceSpec =>
  clock({ period: TimeSpan.milliseconds(500) });
