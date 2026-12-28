// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/origin/DirectionSwitch.css";

import { Flex } from "@synnaxlabs/lyra/flex";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { type ReactElement, useSyncExternalStore } from "react";

import { CSS } from "@/platform/css";

/** How the prototype shows the ranges of several Cores. */
export type Direction = "today" | "cores" | "tests";

const DIRECTIONS: { key: Direction; name: string }[] = [
  { key: "today", name: "Today" },
  { key: "cores", name: "A. Cores first" },
  { key: "tests", name: "B. Ranges first" },
];

const STORAGE_KEY = "prototype_direction";
const EVENT = "prototype_direction";

const read = (): Direction =>
  DIRECTIONS.find(({ key }) => key === localStorage.getItem(STORAGE_KEY))?.key ??
  "tests";

const subscribe = (listener: () => void): (() => void) => {
  window.addEventListener(EVENT, listener);
  return () => window.removeEventListener(EVENT, listener);
};

export const useDirection = (): Direction => useSyncExternalStore(subscribe, read);

const setDirection = (next: Direction): void => {
  localStorage.setItem(STORAGE_KEY, next);
  window.dispatchEvent(new Event(EVENT));
};

/** Picks the direction that the prototype shows. It is not a part of either one. */
export const DirectionSwitch = (): ReactElement => (
  <Flex.Box x align="center" gap="medium" className={CSS.B("direction-switch")}>
    <Text.Text level="small" color={9}>
      Prototype
    </Text.Text>
    <Select.Buttons<Direction> value={useDirection()} onChange={setDirection}>
      {DIRECTIONS.map(({ key, name }) => (
        <Select.Item<Direction> key={key} itemKey={key} size="small">
          {name}
        </Select.Item>
      ))}
    </Select.Buttons>
  </Flex.Box>
);
