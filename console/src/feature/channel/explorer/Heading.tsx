// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/channel/explorer/Heading.css";

import type { resource } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Header } from "@synnaxlabs/lyra/header";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Text } from "@synnaxlabs/lyra/text";
import { Task } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import {
  type EntryKey,
  type Heading as HeadingEntry,
  isHeadingKey,
} from "@/feature/channel/explorer/groups";
import { CSS } from "@/platform/css";
import { Task as PlatformTask } from "@/platform/task";
import { Tree } from "@/platform/tree";

const B = "channel-heading";

interface RecordProps {
  record: resource.Resource;
}

const TaskIcon = ({ record }: RecordProps): ReactElement => {
  const { getIcon } = PlatformTask.useRegistry();
  const { data } = Task.useResult({ key: record.id.key });
  return getIcon(data?.type ?? "");
};

const RecordIcon = ({ record }: RecordProps): ReactElement | undefined => {
  const Item = Tree.useItems()[record.id.type] ?? Tree.DefaultItem;
  if (record.id.type === "group") return <Icon.Group />;
  if (record.id.type === "task") return <TaskIcon record={record} />;
  return Item.icon(record);
};

/** Opens the record of a group, such as its task. */
const Open = ({ record }: RecordProps): ReactElement | null => {
  const Item = Tree.useItems()[record.id.type] ?? Tree.DefaultItem;
  if (record.id.type === "group" || !Item.selectable) return null;
  return (
    <Item.OnSelect>
      {(open) => (
        <Button.Button
          variant="text"
          size="small"
          textColor={9}
          tooltip={`Open ${record.name}`}
          tooltipLocation="left"
          onClick={() => open(record)}
        >
          <Icon.Details />
        </Button.Button>
      )}
    </Item.OnSelect>
  );
};

interface HeadingProps {
  itemKey: string;
  /** Where the heading sits in the list, in pixels. */
  translate?: number;
  onOpenChange: (key: string, open: boolean) => void;
}

/**
 * The heading of a group. A click opens or closes the group. It spans the lines of its
 * group, so it stays in view until the last of them scrolls past.
 */
export const Heading = ({
  itemKey,
  translate = 0,
  onOpenChange,
}: HeadingProps): ReactElement | null => {
  const heading = List.useItem<string, HeadingEntry>(itemKey);
  const { itemHeight = 0 } = List.useData();
  if (heading == null) return null;
  const { id, key, name, project, count, open } = heading;
  const record = id == null ? undefined : { id, key, name };
  const height = itemHeight * (open ? count + 1 : 1);
  return (
    <div className={CSS.BE(B, "group")} style={{ top: translate, height }}>
      <div className={CSS.B(B)}>
        <Header.Group
          size="large"
          open={open}
          onOpenChange={(next) => onOpenChange(key, next)}
          actions={record != null && <Open record={record} />}
        >
          {record == null ? <Icon.Group color={8} /> : <RecordIcon record={record} />}
          <span className={CSS.BE(B, "name")}>{name}</span>
          {project != null && (
            <Text.Text level="small" color={9}>
              {project}
            </Text.Text>
          )}
          <Text.Text level="tiny" color={9}>
            {count}
          </Text.Text>
        </Header.Group>
      </div>
    </div>
  );
};

interface PinnedProps extends Pick<HeadingProps, "onOpenChange"> {}

/**
 * The heading of the first group on screen once its own place has scrolled away. The
 * list draws only what is near the screen, so it no longer draws that heading.
 */
export const Pinned = ({ onOpenChange }: PinnedProps): ReactElement | null => {
  const { data, items, itemHeight = 0 } = List.useData<EntryKey>();
  const [first] = items;
  if (first == null || isHeadingKey(first.key)) return null;
  const index = data.slice(0, first.index).findLastIndex(isHeadingKey);
  const key = data.at(index);
  if (index === -1 || key == null || !isHeadingKey(key)) return null;
  return (
    <div className={CSS.BE(B, "pinned")}>
      <Heading
        itemKey={key}
        translate={index * itemHeight}
        onOpenChange={onOpenChange}
      />
    </div>
  );
};
