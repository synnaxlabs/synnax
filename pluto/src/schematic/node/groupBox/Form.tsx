// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { Form as Base } from "@synnaxlabs/lyra/form";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Label } from "@/schematic/node/common/label";
import { WallFields } from "@/schematic/node/groupBox/WallFields";

const path = deep.path<schematic.GroupBoxNodeConfig>();

/** GroupBoxForm edits the name of a group, and the wall of a container. */
export const GroupBoxForm = (): ReactElement => {
  const { set } = Base.useContext();
  const wall = Base.useFieldValue(path.wall, { optional: true });
  return (
    <Base.Sections x>
      <Base.Section title={wall == null ? "Group" : "Container"}>
        <Label.NameField />
        {wall != null && (
          <WallFields value={wall} onChange={(next) => set(path.wall, next)} />
        )}
      </Base.Section>
    </Base.Sections>
  );
};
