// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type CrudeTimeSpan,
  type CrudeTimeStamp,
  TimeSpan,
  TimeStamp,
} from "@/telem/time";

/**
 * Calculates and tracks clock skew between two systems using a midpoint synchronization
 * algorithm.
 */
export class ClockSkewCalculator {
  private readonly now: () => TimeStamp;
  private localStartT: TimeStamp = new TimeStamp(0);
  private lastSkew: TimeSpan = TimeSpan.ZERO;
  private lastRoundTrip: TimeSpan = TimeSpan.ZERO;

  constructor(now: () => TimeStamp = () => TimeStamp.now()) {
    this.now = now;
  }

  start(): void {
    this.localStartT = this.now();
  }

  /**
   * Ends a measurement against the remote time at the midpoint of the round trip.
   * @throws when remoteMidpointT is a string that does not parse as a timestamp.
   */
  end(remoteMidpointT: CrudeTimeStamp): void {
    const localEndT = this.now();
    this.lastRoundTrip = localEndT.span(this.localStartT);
    const halfSpan = this.lastRoundTrip.valueOf() / 2n;
    const thisMidpointT = this.localStartT.add(halfSpan);
    this.lastSkew = new TimeSpan(
      thisMidpointT.valueOf() - new TimeStamp(remoteMidpointT).valueOf(),
    );
  }

  get skew(): TimeSpan {
    return this.lastSkew;
  }

  /** The round trip of the most recent measurement. The skew is off by at most half. */
  get roundTrip(): TimeSpan {
    return this.lastRoundTrip;
  }

  exceeds(threshold: CrudeTimeSpan): boolean {
    const skewVal = this.skew.valueOf();
    const abs = skewVal < 0n ? -skewVal : skewVal;
    return abs > new TimeSpan(threshold).valueOf();
  }
}
