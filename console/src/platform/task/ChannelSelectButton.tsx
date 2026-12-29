// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/task/ChannelSelectButton.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { type ReactElement, useState } from "react";

import { CSS } from "@/platform/css";
import { type ChannelPaths, ChannelSelect } from "@/platform/task/ChannelField";

interface ClosedProps {
  "aria-label": string;
  preview?: boolean;
  onClick: () => void;
}

/** Looks like the trigger of the select. */
const Closed = ({ preview, ...rest }: ClosedProps): ReactElement => (
  <Button.Button
    className={CSS.BE("channel-select-button", "closed")}
    variant="shadow"
    full="x"
    preview={preview}
    aria-haspopup={preview === true ? undefined : "dialog"}
    aria-expanded={preview === true ? undefined : false}
    {...Input.useItemStatus({})}
    {...rest}
  >
    <Icon.Caret.Down />
  </Button.Button>
);

export interface ChannelSelectButtonProps extends ChannelPaths {
  "aria-label": string;
}

/**
 * Picks the channel that the name beside it shows. The name itself takes a rename. It
 * mounts the select on the first click, because a long list has a button per entry.
 */
export const ChannelSelectButton = ({
  path,
  namePath,
  rawPath,
  ...rest
}: ChannelSelectButtonProps): ReactElement => {
  const [opened, setOpened] = useState(false);
  return (
    <Form.Field path={path} showLabel={false} showHelpText={false} padHelpText={false}>
      {({ preview }) =>
        opened ? (
          <ChannelSelect
            path={path}
            namePath={namePath}
            rawPath={rawPath}
            preview={preview}
            initialVisible
            dialogProps={{ className: CSS.BE("channel-select-button", "options") }}
            triggerProps={{
              ...rest,
              iconOnly: true,
              variant: "shadow",
              renderIcon: undefined,
              icon: <Icon.Caret.Down />,
            }}
          />
        ) : (
          <Closed {...rest} preview={preview} onClick={() => setOpened(true)} />
        )
      }
    </Form.Field>
  );
};
