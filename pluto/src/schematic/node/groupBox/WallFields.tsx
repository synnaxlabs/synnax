// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { type ReactElement, useState } from "react";

import {
  isOutline,
  KIND_OUTLINES,
  type Outline,
  OUTLINE_NAMES,
  OUTLINES,
} from "@/schematic/node/groupBox/outline";
import { Symbol } from "@/schematic/symbol";

// KIND_NAMES holds the name that the Console shows for each kind of wall.
const KIND_NAMES: Record<schematic.WallKind, string> = {
  sealed: "Sealed",
  shield: "Shield",
  enclosure: "Enclosure",
  scope: "Scope",
};

const KINDS = Object.keys(KIND_NAMES) as schematic.WallKind[];

/** CUSTOM is the key of the outline option that draws a custom symbol. */
const CUSTOM = "custom";

type OutlineKey = Outline | typeof CUSTOM;

const builtin = (name: Outline): schematic.symbol.Ref => ({ type: "builtin", name });

// withKind returns wall with its kind set. A built-in outline that is the outline of
// the old kind takes the outline of the new kind, and any other outline stays.
const withKind = (wall: schematic.Wall, kind: schematic.WallKind): schematic.Wall => {
  const { outline } = wall;
  const follows =
    outline.type === "builtin" && outline.name === KIND_OUTLINES[wall.kind];
  return {
    ...wall,
    kind,
    outline: follows ? builtin(KIND_OUTLINES[kind]) : outline,
  };
};

export interface WallFieldsProps {
  value: schematic.Wall;
  onChange: (wall: schematic.Wall) => void;
}

/**
 * WallFields edit the wall of a container: its kind, and the outline that draws it, a
 * built-in or a custom symbol. A custom outline shows a symbol picker, and the pick
 * sets the outline.
 */
export const WallFields = ({ value, onChange }: WallFieldsProps): ReactElement => {
  const { outline } = value;
  const [picking, setPicking] = useState(false);
  const custom = picking || outline.type !== "builtin";
  let outlineKey: OutlineKey = CUSTOM;
  if (!custom)
    outlineKey =
      outline.type === "builtin" && isOutline(outline.name)
        ? outline.name
        : "outline_box";
  const handleOutlineChange = (key: OutlineKey): void => {
    if (key === CUSTOM) {
      setPicking(true);
      return;
    }
    setPicking(false);
    onChange({ ...value, outline: builtin(key) });
  };
  return (
    <>
      <Input.Item label="Wall" align="start" padHelpText={false}>
        <Select.Simple<schematic.WallKind>
          resourceName="wall"
          value={value.kind}
          onChange={(kind: schematic.WallKind) => onChange(withKind(value, kind))}
        >
          {KINDS.map((kind) => (
            <Select.Item key={kind} itemKey={kind}>
              {KIND_NAMES[kind]}
            </Select.Item>
          ))}
        </Select.Simple>
      </Input.Item>
      <Input.Item label="Outline" align="start" padHelpText={false}>
        <Select.Simple<OutlineKey>
          resourceName="outline"
          value={outlineKey}
          onChange={handleOutlineChange}
        >
          {OUTLINES.map((name) => (
            <Select.Item key={name} itemKey={name}>
              {OUTLINE_NAMES[name]}
            </Select.Item>
          ))}
          <Select.Item itemKey={CUSTOM}>Custom symbol</Select.Item>
        </Select.Simple>
      </Input.Item>
      {custom && (
        <Input.Item label="Symbol" align="start" padHelpText={false}>
          <Symbol.SelectSingle
            value={outline.type === "custom" ? outline.key : undefined}
            onChange={(key: schematic.symbol.Key | null) => {
              if (key != null) onChange({ ...value, outline: { type: "custom", key } });
            }}
          />
        </Input.Item>
      )}
    </>
  );
};
