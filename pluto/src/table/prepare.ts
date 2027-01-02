// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useEffect } from "react";

import { Synnax } from "@/synnax";
import { formatOf } from "@/table/format";
import { layoutOf } from "@/table/layout";
import { Merge } from "@/table/merge";
import type { KeyParams } from "@/table/queries";
import { keptOf, readoutsOf } from "@/table/rowReads";
import { Scope } from "@/table/scope";

const ROW_READERS = [layoutOf, formatOf, Merge.marksOf, keptOf, readoutsOf];

const usePrepareBase = ({ key }: KeyParams): void => {
  const client = Synnax.use();
  useEffect(
    () =>
      client?.tables.onPrepare(async ({ rows }, slicer) => {
        for (const row of rows)
          for (const read of ROW_READERS) {
            read({ rows: [row] });
            await slicer.pause();
          }
      }, key),
    [client, key],
  );
};

/**
 * Reads the rows of a large edit from another client a few at a time, before the edit
 * shows. The task that shows the edit then reads no row.
 */
export const usePrepare = Scope.bindHook(usePrepareBase);
