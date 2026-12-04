// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type rack, type resource, type status, task } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import { Rack, Task } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import {
  ContextMenu as TaskContextMenu,
  type MenuItemKey,
} from "@/feature/task/ContextMenu";
import { Palette } from "@/platform/palette";
import { Panel } from "@/platform/panel";
import { Search } from "@/platform/search";
import { Task as PlatformTask } from "@/platform/task";

interface State {
  variant: status.Variant;
  message: string;
}

/**
 * The state a person scans a list of tasks for: running, or something wrong. A task
 * that is stopped or not deployed shows nothing on its row.
 */
const rowState = (tsk: task.Task | undefined): State | null => {
  const s = tsk?.status;
  if (s == null) return null;
  if (s.variant === "error") return { variant: "error", message: "Error" };
  if (s.variant === "warning") return { variant: "warning", message: "Warning" };
  if (s.variant === "loading") return { variant: "loading", message: s.message };
  if (s.details.running) return { variant: "success", message: "Running" };
  return null;
};

/** The full state of a task, for its pane. */
const paneState = (tsk: task.Task): status.Status | null => {
  const s = tsk.status;
  if (s == null) return null;
  if (s.variant === "error" || s.variant === "warning" || s.variant === "loading")
    return s;
  if (s.details.running) return { ...s, variant: "success", message: "Running" };
  if (s.variant === "disabled") return s;
  return { ...s, variant: "disabled", message: "Stopped", description: "" };
};

const dataSavingOf = (config: unknown): boolean | null =>
  config != null && typeof config === "object" && "dataSavingDisabled" in config
    ? config.dataSavingDisabled !== true
    : null;

const sampleRateOf = (config: unknown): number | null =>
  config != null &&
  typeof config === "object" &&
  "sampleRate" in config &&
  typeof config.sampleRate === "number"
    ? config.sampleRate
    : null;

const channelCountOf = (config: unknown): number | null =>
  config != null &&
  typeof config === "object" &&
  "channels" in config &&
  Array.isArray(config.channels)
    ? config.channels.length
    : null;

/** "4 channels at 100 Hz", or as much of it as the task has. */
const channelsOf = (channels: number, sampleRate: number | null): string => {
  const count = Search.count(channels, "channel");
  return sampleRate == null ? count : `${count} at ${sampleRate} Hz`;
};

const ICON = <Icon.Task />;

const useActions = (item: resource.Resource): Palette.Action[] => {
  const tsk = Task.useResult({ key: item.id.key }).data;
  const { getPlotChannels } = PlatformTask.useRegistry();
  const plot = PlatformTask.usePlot();
  const open = Panel.useOpenResource();
  const [enter, beside] = Search.useOpenActions(item, open, "Configure");
  const rename = Search.useRenameAction(item, Task.useRename(), "Task", String);
  const plotChannels = tsk == null ? undefined : getPlotChannels(tsk.type);
  if (tsk == null || plotChannels == null)
    return [enter, beside, rename].filter((a) => a != null);
  const plotTask: Palette.Action = {
    slot: "alt",
    label: "Plot",
    onClick: () =>
      plot([{ key: tsk.key, name: tsk.name, config: tsk.config, plotChannels }]),
  };
  return [enter, beside, plotTask, rename].filter((a) => a != null);
};

const Content = ({ item, ...rest }: Search.ContentProps): ReactElement => {
  const tsk = Task.useResult({ key: item.id.key }).data;
  const { getIcon } = PlatformTask.useRegistry();
  const state = rowState(tsk);
  return (
    <Search.Row
      {...rest}
      name={item.name}
      icon={tsk == null ? ICON : getIcon(tsk.type)}
    >
      {state != null && (
        <Status.Summary level="small" variant={state.variant} message={state.message} />
      )}
    </Search.Row>
  );
};

const RackName = ({ rackKey }: { rackKey: rack.Key }): ReactElement | null => {
  const rck = Rack.useResult({ key: rackKey }).data;
  if (rck == null) return null;
  return <Search.Entry icon={<Icon.Rack />}>{rck.name}</Search.Entry>;
};

const Fields = ({ tsk }: { tsk: task.Task }): ReactElement => {
  const state = paneState(tsk);
  const dataSaving = dataSavingOf(tsk.config);
  const sampleRate = sampleRateOf(tsk.config);
  const channels = channelCountOf(tsk.config);
  return (
    <Search.Fields
      fields={[
        { value: state == null ? null : <Search.State status={state} /> },
        { value: task.drifted(tsk.payload) ? <Search.Drifted /> : null },
        { value: tsk.rack === 0 ? null : <RackName rackKey={tsk.rack} /> },
        {
          value:
            channels == null ? null : (
              <Search.Entry icon={<Icon.Channel />}>
                {channelsOf(channels, sampleRate)}
              </Search.Entry>
            ),
        },
        // Saving is the default, so only its absence is worth a line.
        {
          value:
            dataSaving === false ? (
              <Search.Entry icon={<Icon.DatabaseOff />}>Data saving off</Search.Entry>
            ) : null,
        },
      ]}
    />
  );
};

const Pane = ({ item }: Search.PartProps): ReactElement => {
  const tsk = Task.useResult({ key: item.id.key }).data;
  const { getIcon, parseType } = PlatformTask.useRegistry();
  const actions = useActions(item);
  return (
    <>
      <Search.Detail
        icon={tsk == null ? ICON : getIcon(tsk.type)}
        title={item.name}
        aside={tsk == null ? undefined : parseType(tsk.type)}
      >
        {tsk != null && <Fields tsk={tsk} />}
      </Search.Detail>
      <Palette.ActionBar actions={actions} />
    </>
  );
};

const REPLACED_ITEMS: MenuItemKey[] = ["edit", "plot"];

/** Start and Stop live in the menu, never on a quick key. */
const ContextMenu = ({ item }: Search.PartProps): ReactElement => {
  const actions = useActions(item);
  return (
    <TaskContextMenu
      keys={[item.id.key]}
      primaryMenuItems={<Palette.ActionItems actions={actions} />}
      replacedItems={REPLACED_ITEMS}
    />
  );
};

const ListItem = Search.createListItem({ Content, Pane, ContextMenu });

export const SEARCH_LIST_ITEMS: Search.ListItems = { task: ListItem };
