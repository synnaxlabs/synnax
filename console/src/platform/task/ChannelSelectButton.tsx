// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/task/ChannelSelectButton.css";

import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";
import { type ChannelPaths, ChannelSelect } from "@/platform/task/ChannelField";

export interface ChannelSelectButtonProps extends ChannelPaths {
  "aria-label": string;
}

/** Picks the channel that the name beside it shows. The name itself takes a rename. */
export const ChannelSelectButton = ({
  path,
  namePath,
  rawPath,
  ...rest
}: ChannelSelectButtonProps): ReactElement => (
  <Form.Field path={path} showLabel={false} showHelpText={false} padHelpText={false}>
    {({ preview }) => (
      <ChannelSelect
        path={path}
        namePath={namePath}
        rawPath={rawPath}
        preview={preview}
        dialogProps={{ className: CSS.BE("channel-select-button", "options") }}
        triggerProps={{
          ...rest,
          iconOnly: true,
          variant: "shadow",
          renderIcon: undefined,
          icon: <Icon.Caret.Down />,
        }}
      />
    )}
  </Form.Field>
);
