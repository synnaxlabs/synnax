// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/schematic/symbol/edit/Edit.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Header } from "@synnaxlabs/lyra/header";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Text } from "@synnaxlabs/lyra/text";
import { type PropsWithChildren, type ReactElement, useState } from "react";

import { CSS } from "@/platform/css";

export interface GroupProps extends PropsWithChildren {
  /** title names the items, such as Parts. */
  title: string;
  count: number;
  /** noun names one item in the tooltip of the add button, such as part. */
  noun: string;
  onAdd: () => void;
  className?: string;
}

/** Group is a list of the symbol editor under a heading that opens and closes it. */
export const Group = ({
  title,
  count,
  noun,
  onAdd,
  className,
  children,
}: GroupProps): ReactElement => {
  const [open, setOpen] = useState(true);
  return (
    <Flex.Box y gap={1} className={className}>
      <Header.Group
        size="medium"
        open={open}
        onOpenChange={setOpen}
        className={CSS.BE("symbol-editor", "group")}
        actions={
          <Button.Button
            onClick={onAdd}
            size="small"
            variant="text"
            textColor={9}
            tooltip={`Add ${noun}`}
            aria-label={`Add ${noun}`}
          >
            <Icon.Add />
          </Button.Button>
        }
      >
        {title}
        <Text.Text level="tiny" color={9}>
          {count}
        </Text.Text>
      </Header.Group>
      {open && children}
    </Flex.Box>
  );
};
