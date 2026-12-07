// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Schematic } from "@synnaxlabs/pluto";
import pluralize from "pluralize";
import type { ReactElement } from "react";

import { Pane } from "@/feature/schematic/symbol/edit/pane";
import { type Actions, MenuItems } from "@/feature/schematic/symbol/edit/Selection";
import { Spec } from "@/feature/schematic/symbol/spec";
import { CSS } from "@/platform/css";

const path = Schematic.Symbol.formPath;

export interface SelectionInspectorProps {
  members: Spec.Members;
  actions: Actions;
}

/**
 * SelectionInspector names a selection that no one part holds, such as shapes of
 * several parts or a shape of no part, and offers the actions on it.
 */
export const SelectionInspector = ({
  members,
  actions,
}: SelectionInspectorProps): ReactElement => {
  const parts = Form.useFieldValue(path.data.parts);
  const drawing = Form.useFieldValue(path.data.drawing);
  const holders = Spec.holdings({ drawing, parts }, members.shapes);
  const counts = [
    members.parts.length > 0 && pluralize("part", members.parts.length, true),
    members.shapes.length > 0 && pluralize("shape", members.shapes.length, true),
  ].filter((c) => c !== false);
  const root =
    members.parts.length === 0 && members.shapes.length === 1
      ? Schematic.Node.Region.parseSVG(drawing.markup)
      : null;
  const one = root == null ? undefined : Spec.shapesOf(root, members.shapes)[0]?.name;
  // The detail names the parts that the selection touches.
  const names = [
    ...new Set([
      ...parts.filter((p) => members.parts.includes(p.key)).map((p) => p.name),
      ...holders.flatMap((h) => (h == null ? [] : [h.part.name])),
    ]),
  ];
  const loose = holders.some((h) => h == null);
  let detail = names.join(", ");
  if (loose) detail = names.length === 0 ? "In no part" : `${detail}, no part`;
  return (
    <Pane.Pane>
      <Pane.Header title={one ?? counts.join(", ")} detail={detail} />
      <Flex.Box y className={CSS.BE("symbol-inspector", "actions")}>
        <Menu.Menu gap="small">
          <MenuItems members={members} actions={actions} />
        </Menu.Menu>
      </Flex.Box>
    </Pane.Pane>
  );
};
