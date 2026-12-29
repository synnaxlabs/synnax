// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/app/palette/Palette.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Text } from "@synnaxlabs/lyra/text";
import { type ReactElement, useState } from "react";

import { Command } from "@/app/command";
import { Search } from "@/app/search";
import { Command as FeatureCommand } from "@/feature/command";
import { CSS } from "@/platform/css";

const tooltipContent = (
  <Flex.Box gap="small">
    <Flex.Box x justify="between" align="center">
      <Text.Text level="small">Search</Text.Text>
      <Shortcut.Text command={FeatureCommand.SEARCH_COMMAND} level="small" />
    </Flex.Box>
    <Flex.Box x justify="between" align="center">
      <Text.Text level="small">Command palette</Text.Text>
      <Shortcut.Text command={FeatureCommand.LIST_COMMAND} level="small" />
    </Flex.Box>
  </Flex.Box>
);

const inputPlaceholder = (
  <>
    <Icon.Search />
    Type to search or {FeatureCommand.PREFIX} to view commands
  </>
);

export const Palette = (): ReactElement => {
  const [value, setValue] = useState("");
  const [visible, setVisible] = useState(false);
  const open = (prefix: string) => {
    setValue(prefix);
    setVisible(true);
  };
  Shortcut.useCommand(FeatureCommand.SEARCH_COMMAND, () => open(""));
  Shortcut.useCommand(FeatureCommand.LIST_COMMAND, () => open(FeatureCommand.PREFIX));

  const List = value.startsWith(FeatureCommand.PREFIX) ? Command.List : Search.List;

  return (
    <Dialog.Frame
      visible={visible}
      onVisibleChange={setVisible}
      className={CSS.B("palette")}
      location="bottom"
      variant="modal"
      bordered={false}
    >
      <Button.Button
        onClick={() => setVisible(true)}
        className={CSS.BE("palette", "btn")}
        variant="outlined"
        align="center"
        justify="center"
        textColor={9}
        gap="small"
        full="x"
        tooltip={tooltipContent}
        tooltipLocation="right"
        hideTooltip={visible}
      >
        <Icon.Search />
      </Button.Button>
      <Dialog.Dialog
        aria-label="Command palette"
        className={CSS.BE("palette", "content")}
        pack
        rounded="small"
      >
        <List value={value} inputPlaceholder={inputPlaceholder} onChange={setValue} />
      </Dialog.Dialog>
    </Dialog.Frame>
  );
};
