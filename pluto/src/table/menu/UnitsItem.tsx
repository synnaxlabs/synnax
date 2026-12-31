// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ReactElement } from "react";

import { useSingleDispatch } from "@/table/dispatch";
import { useContext } from "@/table/menu/context";
import { useCells, useSetChanged } from "@/table/queries";
import { Unit } from "@/unit";

/**
 * Shows the number of each selected cell in another unit. Renders nothing in view mode.
 */
export const UnitsItem = (): ReactElement | null => {
  const { editable, cells } = useContext();
  const configs = useCells({ cellKeys: editable ? cells : [] });
  const setChanged = useSetChanged();
  const dispatch = useSingleDispatch();
  return (
    <Unit.MenuItem
      targets={
        new Map([...configs].flatMap(([k, c]) => ("units" in c ? [[k, c]] : [])))
      }
      onChange={(targets) =>
        dispatch(
          setChanged(
            [...targets].flatMap(([key, next]) => {
              const base = configs.get(key);
              return base == null ? [] : [{ key, base, next }];
            }),
          ),
        )
      }
    />
  );
};
