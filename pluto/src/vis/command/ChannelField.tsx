// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Channel } from "@/channel";
import { withChannel } from "@/vis/command/channel";

const path = deep.path<{ commandChannel: channel.Key }>();

/** ChannelField edits the channel that a control sends its commands to. */
export const ChannelField = (): ReactElement => {
  const { value, onChange } = Form.useField(path);
  return (
    <Input.Item label="Channel" padHelpText={false}>
      <Channel.SelectSingle
        allowNone
        value={value.commandChannel}
        onChange={(key: channel.Key | null) => onChange(withChannel(value, key ?? 0))}
      />
    </Input.Item>
  );
};
