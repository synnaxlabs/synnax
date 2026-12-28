// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/linked/OptionSwitch.css";

import { Flex } from "@synnaxlabs/lyra/flex";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";
import { Session } from "@/session";

const OPTIONS: { key: Session.Linked.Option; name: string }[] = [
  { key: "today", name: "Today" },
  { key: "panels", name: "1. Panels of each Core" },
  { key: "window", name: "2. Window switches Core" },
  { key: "projects", name: "3. Project list" },
];

/** Picks how the prototype shows several Cores. It is not a part of either option. */
export const OptionSwitch = (): ReactElement | null => {
  const option = Session.Linked.useOption();
  if (!Session.Linked.ENABLED) return null;
  return (
    <Flex.Box x align="center" gap="medium" className={CSS.B("option-switch")}>
      <Text.Text level="small" color={9}>
        Prototype
      </Text.Text>
      <Select.Buttons<Session.Linked.Option>
        value={option}
        onChange={Session.Linked.setOption}
      >
        {OPTIONS.map(({ key, name }) => (
          <Select.Item<Session.Linked.Option> key={key} itemKey={key} size="small">
            {name}
          </Select.Item>
        ))}
      </Select.Buttons>
    </Flex.Box>
  );
};
