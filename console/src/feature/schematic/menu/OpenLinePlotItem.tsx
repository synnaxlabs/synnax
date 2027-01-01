// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Schematic } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { LinePlot } from "@/platform/lineplot";

/**
 * Open line plot, for the channels that one symbol reads, named after the symbol.
 * Renders nothing for any other target.
 */
export const OpenLinePlotItem = (): ReactElement | null => {
  const { target, keys } = Schematic.Menu.useContext();
  const elKey = target === "symbol" ? keys[0] : "";
  const config = Schematic.useElementConfig({ elKey });
  const name = Schematic.useElementName({ elKey });
  if (config == null || !Schematic.Node.isConfig(config)) return null;
  return (
    <LinePlot.OpenItem
      channels={Schematic.Node.channelsOf(config)}
      name={Schematic.nameOf({ name, config })}
    />
  );
};
