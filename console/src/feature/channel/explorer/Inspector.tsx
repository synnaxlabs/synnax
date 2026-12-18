// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, resource } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { useSpinner } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Channel as PChannel, Panel } from "@synnaxlabs/pluto";
import { type ReactElement, useRef } from "react";

import { Channel } from "@/platform/channel";
import { CSS } from "@/platform/css";
import { Tree } from "@/platform/tree";
import { UsedBy } from "@/platform/used-by";
import { Session } from "@/session";

type Selected = Pick<channel.Channel, "key" | "name">;

interface UsesProps {
  item: Selected;
  isSelected: () => boolean;
}

const Uses = ({ item, isSelected }: UsesProps): ReactElement => {
  const store = Session.useStore();
  const panel = Panel.useKey();
  const tab = Panel.useTabKey();
  const { current, refresh, activate } = PChannel.useInspector(item.key, () => {
    const visible = Session.Panel.selectVisibleTabs(store.getState());
    return visible?.panel === panel && visible.tabs.includes(tab) && isSelected();
  });
  const edit = Channel.useCalculatedModal();
  const addStatus = Status.useAdder();
  const spinning = useSpinner(current == null);
  const button = useRef<HTMLButtonElement>(null);
  const content = () => {
    if (spinning) return <Text.Text level="small">Loading uses…</Text.Text>;
    if (current == null) return null;
    if (current instanceof Error)
      return (
        <Status.Summary
          variant="error"
          level="small"
          message="Failed to load the uses"
          description={current.message}
        />
      );
    switch (current.variant) {
      case "unused":
        return <UsedBy.List kind="channel" uses={[]} />;
      case "unavailable":
        return <Text.Text level="small">Channel unavailable.</Text.Text>;
      case "hidden":
        return <Text.Text level="small">Used by records you cannot see.</Text.Text>;
      case "unresolved":
        return (
          <Text.Text level="small">
            Could not find the records that use this channel.
          </Text.Text>
        );
      case "used":
        return (
          <UsedBy.Rows
            rows={current.rows}
            action={({ resource: { id }, direction }, open) => {
              if (direction == null || (id.type !== "calculation" && open == null))
                return;
              return () =>
                void activate(
                  { id, direction },
                  (record, output) => {
                    if (record.id.type !== "calculation") open?.(record);
                    else if (output != null && output > 0) edit({ channelKey: output });
                    else
                      addStatus({
                        variant: "error",
                        name: record.name,
                        message: "Failed to open calculation",
                        description:
                          "Could not verify the output channel. Refresh the channel uses and try again.",
                      });
                  },
                  () => button.current?.focus(),
                );
            }}
          />
        );
    }
  };
  const retry = current instanceof Error || current?.variant === "unresolved";
  return (
    <>
      <Flex.Box x align="center">
        <Text.Text grow overflow="fade">
          {item.name}
        </Text.Text>
        <Button.Button
          ref={button}
          variant="text"
          size="small"
          aria-label={retry ? "Retry" : "Refresh uses"}
          tooltip={retry ? "Retry" : "Refresh uses"}
          onClick={refresh}
        >
          {retry ? "Retry" : <Icon.Refresh />}
        </Button.Button>
      </Flex.Box>
      {content()}
    </>
  );
};

interface InspectorProps extends Pick<UsesProps, "isSelected"> {
  count: number;
  item?: Selected;
}

const Inspector = ({ count, item, isSelected }: InspectorProps): ReactElement => (
  <Flex.Box
    y
    className={CSS.BE("channel-explorer", "inspector")}
    aria-label="Channel inspector"
  >
    {item != null ? (
      <Uses key={item.key} item={item} isSelected={isSelected} />
    ) : (
      <Text.Text>
        {count > 1
          ? `${count} channels selected`
          : "Select a channel to see what uses it."}
      </Text.Text>
    )}
  </Flex.Box>
);

const isChannel = (id: resource.ID) => id.type === "channel";

export const TreeSelection = ({
  state,
  ids,
  current,
}: Tree.SelectionProps): ReactElement => {
  const channels = ids.filter(isChannel);
  const [row] = Tree.useResources(state, channels.length === 1 ? channels : []);
  return (
    <Inspector
      count={channels.length}
      item={row == null ? undefined : { key: Number(row.id.key), name: row.name }}
      isSelected={() => {
        const shown = current().filter(isChannel);
        return shown.length === 1 && shown[0].key === row?.id.key;
      }}
    />
  );
};

interface ListSelectionProps {
  list: PChannel.UseListReturn;
}

export const ListSelection = ({ list }: ListSelectionProps): ReactElement => {
  const selected = Select.useSelected<channel.Key>();
  const { getState } = Select.useContext<channel.Key>();
  const keys = new Set(selected.length === 0 ? [] : list.data);
  const shown = selected.filter((key) => keys.has(key));
  const item = List.useItem<channel.Key, channel.Channel>(
    shown.length === 1 ? shown[0] : 0,
  );
  return (
    <Inspector
      count={shown.length}
      item={item}
      isSelected={() => {
        const { value } = getState();
        if (!Array.isArray(value)) return false;
        const visible = value.filter((key) => keys.has(key));
        return visible.length === 1 && visible[0] === item?.key;
      }}
    />
  );
};
