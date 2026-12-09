// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Series } from "@synnaxlabs/x";

// Props are the props of a series that grow allocates.
export type Props = Omit<Parameters<typeof Series.alloc>[0], "capacity">;

/**
 * @returns s with values written at its end. s keeps its identity while it has room.
 * Else s and values go to a new series with the props that props gives, which is
 * acquired, and s is released.
 * The new series has room for capacity samples, or for its samples rounded up to a
 * power of 2 when that is more.
 */
export const grow = (
  s: Series | null | undefined,
  values: Series,
  capacity: number,
  props: () => Props,
): Series => {
  const length = (s?.length ?? 0) + values.length;
  if (s == null || length > s.capacity) {
    const grown = Series.alloc({
      ...props(),
      capacity: Math.max(capacity, 2 ** Math.ceil(Math.log2(length))),
    });
    grown.acquire();
    if (s != null) {
      grown.write(s);
      s.release();
    }
    s = grown;
  }
  s.write(values);
  return s;
};
