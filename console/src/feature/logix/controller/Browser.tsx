// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { logix, Synnax as Client } from "@synnaxlabs/client";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Icon } from "@synnaxlabs/lyra/icon";
import type { Tree } from "@synnaxlabs/lyra/tree";
import type { ReactElement } from "react";

import {
  browse,
  formatType,
  isContainer,
  isProgram,
  isReadable,
  type TagNode,
} from "@/feature/logix/controller/browse";
import { Device } from "@/platform/device";

export const HAUL_TYPE = "logix";

/** A tag in a drag. Its name and its structure number mean nothing elsewhere. */
interface HauledTag extends TagNode {
  controller: logix.controller.Key;
}

export type HaulItem = Haul.Item<typeof HAUL_TYPE, string, HauledTag>;

export const isHaulItem = (item: Haul.Item): item is HaulItem =>
  item.type === HAUL_TYPE;

const createHaulItem = (
  node: TagNode,
  controller: logix.controller.Key,
): HaulItem | null =>
  isReadable(node) || isContainer(node)
    ? { type: HAUL_TYPE, key: node.key, data: { ...node, controller } }
    : null;

const PROGRAM_ICON = <Icon.Group />;

const ARRAY_ICON = <Device.ArrayVariableIcon />;

const TAG_ICON = <Icon.Variable />;

const resolveIcon = (node: TagNode): ReactElement => {
  if (isProgram(node)) return PROGRAM_ICON;
  return node.dims.length > 0 ? ARRAY_ICON : TAG_ICON;
};

const createPreview = (node: TagNode, count: number): ReactElement => (
  <Haul.Preview
    icon={resolveIcon(node)}
    name={node.name}
    facts={[formatType(node)]}
    count={count}
  />
);

interface TagItemProps extends Tree.ItemRenderProps<string> {
  controller: logix.controller.Key;
}

const TagItem = ({ controller, ...rest }: TagItemProps): ReactElement => (
  <Device.BrowserItem<TagNode>
    {...rest}
    haulType={HAUL_TYPE}
    createHaulItem={(node) => createHaulItem(node, controller)}
    createPreview={createPreview}
    resolveIcon={resolveIcon}
    resolveDetail={formatType}
  />
);

const matches = ({ name }: TagNode, search: string): boolean =>
  name.toLowerCase().includes(search);

export interface BrowserProps {
  controller: logix.controller.Controller;
}

/** Shows the tags of a controller, which drag onto the channels of a task. */
export const Browser = ({ controller }: BrowserProps): ReactElement => (
  <Device.Browser<TagNode>
    name={controller.name}
    browse={async (client: Client, parent) => await browse(client, controller, parent)}
    failureMessage="Failed to browse tags"
    noun="tag"
    truncatedDescription="The list stops at a limit. To use a tag that is not shown, add a channel and type the tag."
    matches={matches}
    placeholder="Filter tags"
    unmatchedMessage="No loaded tag matches. Open a structure or an array to load what is in it."
  >
    {({ key, ...props }) => (
      <TagItem key={key} {...props} controller={controller.key} />
    )}
  </Device.Browser>
);
