// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan, type TimeStamp } from "@synnaxlabs/x";

const HOLD = TimeSpan.seconds(10);

/** Holds the greatest of the widths it saw in the last ten seconds. */
export class RecentWidth {
  private readonly seen = new Map<number, TimeStamp>();

  /** Records width at now, and returns the greatest recent width. */
  push(width: number, now: TimeStamp): number {
    this.seen.set(width, now);
    let greatest = width;
    this.seen.forEach((at, w) => {
      if (now.span(at).greaterThan(HOLD)) this.seen.delete(w);
      else if (w > greatest) greatest = w;
    });
    return greatest;
  }
}
