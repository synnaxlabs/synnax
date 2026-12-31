// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Project, Synnax } from "@synnaxlabs/pluto";
import { binary } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { pythonCode, typescriptCode } from "@/feature/channel/code";
import { Channel } from "@/platform/channel";
import { Core } from "@/platform/core";
import { Tree } from "@/platform/tree";
import { Session } from "@/session";

export interface CopyProps {
  channels: channel.Channel[];
}

/**
 * Copies the link, names, paths, code, or JSON of the channels. One call in the code
 * reads from one project, so channels of several projects have no code to copy, and a
 * channel in a folder that the user cannot retrieve has no path to copy.
 */
export const Copy = ({ channels }: CopyProps): ReactElement => {
  const client = Synnax.use();
  const copyLink = Core.useCopyLinkToClipboard();
  const copyNames = Tree.useCopy();
  const { copy: shortcut } = Tree.useMenuCommands();
  const [first] = channels;
  const shared = channels.every((ch) => ch.project === first.project);
  const project = Project.useResult(
    shared && first.project != null ? { key: first.project } : null,
  ).data?.name;
  const single = channels.length === 1 ? first : null;
  const name = single == null ? "" : channel.displayName(single);
  // A channel has no path when the user cannot retrieve every folder on it.
  const paths = channels.flatMap((ch) => ch.path ?? []);
  const hasPaths = paths.length === channels.length;
  // Code with no project reads global channels, so it waits for the name.
  const hasCode = hasPaths && shared && (first.project == null || project != null);
  return (
    <Menu.Sub itemKey="copy" textValue="Copy">
      <Menu.SubTrigger>
        <Icon.Copy />
        Copy
      </Menu.SubTrigger>
      <Menu.Dialog aria-label="Copy">
        <Menu.Menu gap="small">
          {single != null && !Session.Runtime.LINKS_DISABLED && (
            <Menu.Item
              itemKey="link"
              onClick={() =>
                copyLink({ name, resourceID: channel.resourceID(single.key) })
              }
            >
              <Icon.Link />
              Link
            </Menu.Item>
          )}
          <Menu.Item
            itemKey="name"
            shortcut={shortcut}
            onClick={() => copyNames.toClipboard(channels.map(Channel.toTreeResource))}
          >
            <Icon.Rename />
            {single != null ? "Name" : "Names"}
          </Menu.Item>
          {hasPaths && (
            <Menu.CopyItem
              itemKey="path"
              text={paths.join("\n")}
              successMessage={{
                message:
                  single != null
                    ? "Copied path to clipboard"
                    : `Copied ${paths.length} paths to clipboard`,
                name,
              }}
            >
              <Icon.Group />
              {single != null ? "Path" : "Paths"}
            </Menu.CopyItem>
          )}
          {hasCode && (
            <>
              <Menu.CopyItem
                itemKey="python"
                text={pythonCode(paths, { project })}
                successMessage={{ message: "Copied Python code to clipboard", name }}
              >
                <Icon.Python />
                Python code
              </Menu.CopyItem>
              <Menu.CopyItem
                itemKey="typescript"
                text={typescriptCode(paths, { project })}
                successMessage={{
                  message: "Copied TypeScript code to clipboard",
                  name,
                }}
              >
                <Icon.TypeScript />
                TypeScript code
              </Menu.CopyItem>
            </>
          )}
          {single != null && client != null && (
            <Menu.CopyItem
              itemKey="json"
              text={async () =>
                binary.JSON_CODEC.encodeString(
                  (await client.channels.retrieve(single.key)).payload,
                )
              }
              successMessage={{ message: "Copied JSON to clipboard", name }}
            >
              <Icon.JSON />
              JSON
            </Menu.CopyItem>
          )}
        </Menu.Menu>
      </Menu.Dialog>
    </Menu.Sub>
  );
};
