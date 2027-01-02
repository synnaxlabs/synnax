// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import type { ReactElement } from "react";

import { useContext } from "@/schematic/menu/context";
import { useConfigs, useReadConfig, useSingleDispatch } from "@/schematic/queries";
import { Unit } from "@/unit";

/**
 * Shows the number of each selected symbol in another unit. A symbol with several
 * numbers sets each of them in its properties. Renders nothing in view mode.
 */
export const UnitsItem = (): ReactElement | null => {
  const { editable, target, keys } = useContext();
  const configs = useConfigs({ keys: editable && target !== "canvas" ? keys : [] });
  const read = useReadConfig();
  const dispatch = useSingleDispatch();
  return (
    <Unit.MenuItem
      targets={
        new Map([...configs].flatMap(([k, c]) => ("units" in c ? [[k, c]] : [])))
      }
      onChange={(targets) =>
        dispatch(
          [...targets].flatMap(([key, next]) => {
            const base = read(key);
            return base == null ? [] : schematic.setChanged({ key, base, next });
          }),
        )
      }
    />
  );
};
