// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Flex } from "@synnaxlabs/lyra/flex";
import { Select } from "@synnaxlabs/lyra/select";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";
import { Linked } from "@/platform/linked";
import { Session } from "@/session";

/** Names each Core with the state of its link, and picks the one the window shows. */
export const Switcher = (): ReactElement => (
  <Flex.Box x className={CSS.B("core-switcher")}>
    <Select.Buttons<string>
      value={Session.Linked.useActive()}
      onChange={Session.Linked.activate}
    >
      {Session.Linked.CORES.map(({ key, name }) => (
        <Select.Item<string> key={key} itemKey={key}>
          <Linked.LinkIndicator core={key} />
          {name}
        </Select.Item>
      ))}
    </Select.Buttons>
  </Flex.Box>
);
