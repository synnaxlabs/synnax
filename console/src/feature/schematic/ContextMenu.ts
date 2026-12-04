// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { Schematic } from "@synnaxlabs/pluto";

import { Vis } from "@/platform/vis";
import { Session } from "@/session";

/** The menu for schematics, wherever a schematic shows. */
export const ContextMenu = Vis.createContextMenu({
  type: "schematic",
  typeName: "Schematic",
  resourceID: schematic.resourceID,
  retrieve: async (client, key) => await client.schematics.retrieve(key),
  useResultMultiple: Schematic.useResultMultiple,
  useDelete: Schematic.useDelete,
  remove: Session.Schematic.remove,
});
