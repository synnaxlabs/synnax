// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/schematic/symbol/edit/Edit.css";

import { Flex } from "@synnaxlabs/lyra/flex";
import { Select } from "@synnaxlabs/lyra/select";
import { Enumeration } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import type { Scope } from "@/feature/schematic/symbol/edit/scope";
import { useValues } from "@/feature/schematic/symbol/edit/useValues";
import { CSS } from "@/platform/css";

// ALL is the key of every value, which the buttons cannot hold as undefined.
const ALL = "all";

type Key = number | typeof ALL;

export interface StateStripProps {
  value: Scope;
  onChange: (value: Scope) => void;
}

/**
 * StateStrip picks what the editor edits and the canvas draws: every state at once, or
 * one value of a state.
 */
export const StateStrip = ({ value, onChange }: StateStripProps): ReactElement => {
  const { states, list, entries } = useValues(value.state);
  return (
    <Flex.Box
      x
      align="center"
      gap="medium"
      className={CSS.BE("symbol-editor", "strip")}
    >
      {states.length > 1 && (
        <Select.Simple<string>
          resourceName="state"
          value={value.state}
          onChange={(state: string) => onChange({ state })}
          allowNone={false}
          triggerProps={{ "aria-label": "State", size: "small" }}
        >
          {states.map((s) => (
            <Select.Item<string> key={s.key} itemKey={s.key}>
              {s.name}
            </Select.Item>
          ))}
        </Select.Simple>
      )}
      <Select.Buttons<Key>
        aria-label="Edit state"
        size="small"
        className={CSS.BE("symbol-editor", "states")}
        value={value.value ?? ALL}
        onChange={(key: Key) =>
          onChange({ state: value.state, value: key === ALL ? undefined : key })
        }
      >
        <Select.Item<Key> itemKey={ALL} size="small">
          All states
        </Select.Item>
        {list.map((v) => (
          <Select.Item<Key> key={v.value} itemKey={v.value} size="small">
            <Enumeration.Colors entries={entries.filter((e) => e.value === v.value)} />
            {v.name}
          </Select.Item>
        ))}
      </Select.Buttons>
    </Flex.Box>
  );
};
