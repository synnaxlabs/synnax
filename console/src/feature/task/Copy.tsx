// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { task } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Synnax } from "@synnaxlabs/pluto";
import { binary } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Core } from "@/platform/core";
import { Session } from "@/session";

export interface CopyProps {
  task: task.Task;
}

/** Copies the link, the JSON, or the configuration of the task. */
export const Copy = ({ task: { key, name, config } }: CopyProps): ReactElement => {
  const client = Synnax.use();
  const copyLink = Core.useCopyLinkToClipboard();
  return (
    <Menu.Sub itemKey="copy" textValue="Copy">
      <Menu.SubTrigger>
        <Icon.Copy />
        Copy
      </Menu.SubTrigger>
      <Menu.Dialog aria-label="Copy">
        <Menu.Menu gap="small">
          {!Session.Runtime.LINKS_DISABLED && (
            <Menu.Item
              itemKey="link"
              onClick={() => copyLink({ name, resourceID: task.resourceID(key) })}
            >
              <Icon.Link />
              Link
            </Menu.Item>
          )}
          {client != null && (
            <Menu.CopyItem
              itemKey="json"
              text={async () =>
                binary.JSON_CODEC.encodeString(
                  (await client.tasks.retrieve({ key })).payload,
                )
              }
              successMessage={{ message: "Copied JSON to clipboard", name }}
            >
              <Icon.JSON />
              JSON
            </Menu.CopyItem>
          )}
          <Menu.CopyItem
            itemKey="config"
            text={() => binary.JSON_CODEC.encodeString(config)}
            successMessage={{
              message: "Copied JSON configuration to clipboard",
              name,
            }}
          >
            <Icon.JSON />
            Configuration JSON
          </Menu.CopyItem>
        </Menu.Menu>
      </Menu.Dialog>
    </Menu.Sub>
  );
};
