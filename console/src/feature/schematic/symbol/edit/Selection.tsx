// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Text } from "@synnaxlabs/lyra/text";
import { Diagram, Schematic } from "@synnaxlabs/pluto";
import { id } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { Spec } from "@/feature/schematic/symbol/spec";

const path = Schematic.Symbol.formPath;

/**
 * Selection is what the inspector edits: parts and shapes of the drawing, where none
 * means the whole drawing, or one handle, state, or command.
 */
export type Selection =
  | ({ type: "drawing" } & Spec.Members)
  | { type: "handle" | "state" | "command"; key: string };

/** WHOLE selects the whole drawing. */
export const WHOLE: Selection = { type: "drawing", parts: [], shapes: [] };

/** Actions are the edits on the parts and shapes of a selection. */
export interface Actions {
  /** make makes a part of shapes, or an empty part, and selects it to take a name. */
  make: (shapes: string[]) => void;
  /** moveInto moves members into part. Each other part of members merges into it. */
  moveInto: (members: Spec.Members, part: string) => void;
  /** release takes shapes out of their parts. */
  release: (shapes: string[]) => void;
  /** remove removes parts with their looks and clicks. */
  remove: (parts: string[]) => void;
  /** selectParent selects the nearest group around the shapes of members. */
  selectParent: (members: Spec.Members) => void;
  /** copyLooks copies the looks of part, for pasteLooks. */
  copyLooks: (part: string) => void;
  /** pasteLooks gives parts the copied looks. Undefined until looks are copied. */
  pasteLooks?: (parts: string[]) => void;
}

export interface UseActionsArgs {
  form: Pick<Form.ContextValue<typeof Schematic.Symbol.formSchema>, "get" | "set">;
  /** select replaces the selection. */
  select: (members: Spec.Members) => void;
}

/** @returns the actions on the selections of the symbol that form edits. */
export const useActions = ({ form, select }: UseActionsArgs): Actions => {
  const [copied, setCopied] = useState<schematic.symbol.Look[] | null>(null);
  const spec = () => form.get(path.data).value;
  const update = (next: schematic.symbol.Spec) => form.set(path.data, next);
  const make = (shapes: string[]) => {
    const current = spec();
    // A part of one shape takes the name of the shape.
    const root =
      shapes.length === 1
        ? Schematic.Node.Region.parseSVG(current.drawing.markup)
        : null;
    const part: schematic.symbol.Part = {
      key: `part-${id.create()}`,
      name:
        (root == null ? undefined : Spec.shapesOf(root, shapes)[0]?.name) ??
        Spec.nextPartName(current.parts),
      selectors: [],
    };
    update(
      Spec.moveInto({ ...current, parts: [...current.parts, part] }, part.key, {
        parts: [],
        shapes,
      }),
    );
    select({ parts: [part.key], shapes: [] });
    console.log(
      `[PROBE] ${Math.round(performance.now())} make ${part.key} ${new Error().stack}`,
    );
    Text.edit(List.itemNameID(part.key));
  };
  const selectParent = ({ parts, shapes }: Spec.Members) => {
    const current = spec();
    const selectors = [
      ...current.parts.filter((p) => parts.includes(p.key)).flatMap((p) => p.selectors),
      ...shapes,
    ];
    const group = Spec.parentGroup(current, selectors);
    if (group != null)
      select({ parts: [], shapes: [Schematic.Node.Region.nameOf(group)] });
  };
  return {
    make,
    moveInto: (members, part) => {
      update(Spec.moveInto(spec(), part, members));
      select(
        members.shapes.length > 0
          ? { parts: [], shapes: members.shapes }
          : { parts: [part], shapes: [] },
      );
    },
    release: (shapes) => update(Spec.release(spec(), shapes)),
    remove: (parts) => {
      update(parts.reduce(Spec.removePart, spec()));
      select({ parts: [], shapes: [] });
    },
    selectParent,
    copyLooks: (part) => setCopied(spec().looks.filter((l) => l.part === part)),
    pasteLooks:
      copied == null
        ? undefined
        : (parts) => update(Spec.pasteLooks(spec(), copied, parts)),
  };
};

export interface MenuItemsProps {
  members: Spec.Members;
  actions: Actions;
}

/**
 * MenuItems are the actions on members that fit them, for a menu. A part merges into
 * the part it moves to.
 */
export const MenuItems = ({ members, actions }: MenuItemsProps): ReactElement => {
  const parts = Form.useFieldValue(path.data.parts);
  const drawing = Form.useFieldValue(path.data.drawing);
  const { shapes } = members;
  const picked = parts.filter((p) => members.parts.includes(p.key));
  const holders = Spec.holdings({ drawing, parts }, shapes).map((h) => h?.part);
  const onlyShapes = picked.length === 0 && shapes.length > 0;
  const onlyParts = picked.length > 0 && shapes.length === 0;
  // A part is no target when every member is already in it.
  const targets = parts.filter(
    (p) =>
      !picked.every((q) => q.key === p.key) || !holders.every((h) => h?.key === p.key),
  );
  const moveLabel = onlyParts ? "Merge into" : "Move to part";
  const single = picked.length + shapes.length === 1;
  const grouped =
    single &&
    Spec.parentGroup({ drawing }, [...picked.flatMap((p) => p.selectors), ...shapes]) !=
      null;
  const held = [...new Set(holders.filter((h) => h != null))];
  const pasteLooks = onlyParts ? actions.pasteLooks : undefined;
  const takesOut = onlyShapes && held.length > 0;
  return (
    <>
      {onlyShapes && (
        <Menu.Item
          itemKey="make"
          onClick={() => actions.make(shapes)}
          shortcut={Diagram.GROUP_COMMAND}
        >
          <Icon.Add />
          Make part
        </Menu.Item>
      )}
      {targets.length > 0 && (
        <Menu.Sub itemKey="move" textValue={moveLabel}>
          <Menu.SubTrigger>
            <Icon.Group />
            {moveLabel}
          </Menu.SubTrigger>
          <Menu.Dialog aria-label={moveLabel}>
            <Menu.Menu gap="small">
              {targets.map((p) => (
                <Menu.Item
                  key={p.key}
                  itemKey={`move-${p.key}`}
                  onClick={() => actions.moveInto(members, p.key)}
                >
                  {p.name}
                </Menu.Item>
              ))}
            </Menu.Menu>
          </Menu.Dialog>
        </Menu.Sub>
      )}
      {single && (
        <Menu.Item
          itemKey="parent"
          disabled={!grouped}
          tooltip={grouped ? undefined : "No group holds these shapes"}
          onClick={() => actions.selectParent(members)}
        >
          <Icon.Selection />
          Select parent group
        </Menu.Item>
      )}
      {onlyParts && picked.length === 1 && (
        <Menu.Item
          itemKey="copy-looks"
          onClick={() => actions.copyLooks(picked[0].key)}
        >
          <Icon.Copy />
          Copy look
        </Menu.Item>
      )}
      {pasteLooks != null && (
        <Menu.Item itemKey="paste-looks" onClick={() => pasteLooks(members.parts)}>
          <Icon.Paste />
          Paste look
        </Menu.Item>
      )}
      {(takesOut || onlyParts) && <Menu.Divider />}
      {takesOut && (
        <Menu.Item itemKey="release" onClick={() => actions.release(shapes)}>
          <Icon.Close />
          {held.length === 1 ? `Remove from ${held[0].name}` : "Remove from parts"}
        </Menu.Item>
      )}
      {onlyParts && (
        <Menu.Item itemKey="remove" onClick={() => actions.remove(members.parts)}>
          <Icon.Delete />
          {picked.length === 1 ? "Remove part" : `Remove ${picked.length} parts`}
        </Menu.Item>
      )}
    </>
  );
};
