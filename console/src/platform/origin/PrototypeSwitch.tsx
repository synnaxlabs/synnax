// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/origin/PrototypeSwitch.css";

import { Flex } from "@synnaxlabs/lyra/flex";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { type ReactElement, useSyncExternalStore } from "react";

import { CSS } from "@/platform/css";

type Version = "today" | "new";

const STORAGE_KEY = "prototype_version";

const read = (): Version =>
  localStorage.getItem(STORAGE_KEY) === "today" ? "today" : "new";

const subscribe = (listener: () => void): (() => void) => {
  window.addEventListener(STORAGE_KEY, listener);
  return () => window.removeEventListener(STORAGE_KEY, listener);
};

const useVersion = (): Version => useSyncExternalStore(subscribe, read);

/** @returns whether the Console shows the prototype, not the product of today. */
export const usePrototype = (): boolean => useVersion() === "new";

const setVersion = (next: Version): void => {
  localStorage.setItem(STORAGE_KEY, next);
  window.dispatchEvent(new Event(STORAGE_KEY));
};

/** Shows the range explorer as it is today, or as the prototype. */
export const PrototypeSwitch = (): ReactElement => (
  <Flex.Box x align="center" gap="medium" className={CSS.B("prototype-switch")}>
    <Text.Text level="small" color={9}>
      Range explorer
    </Text.Text>
    <Select.Buttons<Version> value={useVersion()} onChange={setVersion}>
      <Select.Item<Version> itemKey="today" size="small">
        Today
      </Select.Item>
      <Select.Item<Version> itemKey="new" size="small">
        New
      </Select.Item>
    </Select.Buttons>
  </Flex.Box>
);
