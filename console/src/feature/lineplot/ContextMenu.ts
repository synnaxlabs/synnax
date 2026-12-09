// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { lineplot } from "@synnaxlabs/client";
import { LinePlot } from "@synnaxlabs/pluto";

import { Vis } from "@/platform/vis";
import { Session } from "@/session";

/** The menu for line plots, wherever a line plot shows. */
export const ContextMenu = Vis.createContextMenu({
  type: "lineplot",
  typeName: "Line plot",
  icon: "LinePlot",
  resourceID: lineplot.resourceID,
  retrieve: async (client, key) => await client.lineplots.retrieve(key),
  useResultMultiple: LinePlot.useResultMultiple,
  useDelete: LinePlot.useDelete,
  remove: Session.LinePlot.remove,
});
