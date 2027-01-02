// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { group } from "@synnaxlabs/client";
import { Group, Schematic } from "@synnaxlabs/pluto";

/**
 * @returns the top folders of custom symbols that the schematic around the caller can
 * use: those of its project and the global ones. Undefined until they load.
 */
export const useCustomGroups = (): group.Group[] | undefined => {
  const project = Schematic.useProject();
  const { data } = Group.useResultList(Schematic.Symbol.GROUP_QUERY);
  return data?.filter(
    ({ parent }) =>
      parent == null || (parent.type === "project" && parent.key === project),
  );
};
