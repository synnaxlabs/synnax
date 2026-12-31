// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Divider } from "@synnaxlabs/lyra/divider";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Text } from "@synnaxlabs/lyra/text";
import { Channel as PChannel, Project } from "@synnaxlabs/pluto";
import { type ReactElement, useState } from "react";

import { ContextMenu, type MenuItemKey } from "@/feature/channel/ContextMenu";
import { Open } from "@/feature/channel/open";
import { Channel } from "@/platform/channel";
import { Core } from "@/platform/core";
import { CSS } from "@/platform/css";
import { RecordPage } from "@/platform/record-page";

export interface PartProps {
  ch: channel.Channel;
  canEdit: boolean;
}

const nameZ = PChannel.formSchema.shape.name;

const Name = ({ ch, canEdit }: PartProps): ReactElement => {
  const shown = channel.displayName(ch);
  // The refused text stays in the input, so the user can correct it.
  const [refused, setRefused] = useState<{ name: string; message: string } | null>(
    null,
  );
  const { update } = PChannel.useRename();
  const handleChange = (text: string): void => {
    const { data: name, error } = nameZ.safeParse(text);
    if (error != null) {
      setRefused({ name: text, message: error.issues[0].message });
      return;
    }
    setRefused(null);
    if (name !== shown) update({ key: ch.key, name });
  };
  return (
    <Input.Item
      helpText={refused?.message}
      status={refused != null ? "error" : "success"}
      className={CSS.BE("record-page", "name")}
    >
      <Input.Text
        variant="text"
        level="h1"
        placeholder="Name"
        aria-label="Name"
        value={refused?.name ?? shown}
        onChange={handleChange}
        disabled={!canEdit}
        onlyChangeOnBlur
        resetOnBlurIfEmpty
      />
    </Input.Item>
  );
};

const FOLDER_TRIGGER_PROPS = {
  variant: "text",
  size: "small",
  icon: <Icon.Group />,
  hideCaret: true,
  textColor: 9,
  "aria-label": "Folder",
  clearable: false,
  className: CSS.BE("channel-overview", "folder-trigger"),
} as const;

const REPLACED_ITEMS: MenuItemKey[] = ["open", "plot"];

const MoreMenu = ({ ch }: Pick<PartProps, "ch">): ReactElement => {
  const { close } = Dialog.useContext();
  return (
    // An item acts on its own click before the menu closes.
    <div onClick={close}>
      <ContextMenu keys={[ch.key]} replacedItems={REPLACED_ITEMS} />
    </div>
  );
};

const More = ({ ch }: Pick<PartProps, "ch">): ReactElement => (
  <Dialog.Frame>
    <Dialog.Trigger
      hideCaret
      variant="text"
      textColor={9}
      tooltip="More"
      tooltipLocation="bottom"
      aria-label="More"
    >
      <Icon.KebabMenu />
    </Dialog.Trigger>
    <Menu.Dialog aria-label="Channel actions">
      <MoreMenu ch={ch} />
    </Menu.Dialog>
  </Dialog.Frame>
);

const VIEWS: Record<Open.View, { label: string; icon: Icon.ReactElement }> = {
  plot: { label: "Plot", icon: <Icon.LinePlot /> },
  log: { label: "Log", icon: <Icon.Log /> },
  video: { label: "Video", icon: <Icon.Video /> },
};

/** @returns where a channel in no folder sits: the name of its project, or Global. */
const useRootName = ({ project }: channel.Channel): string => {
  const { data } = Project.useResult(project == null ? null : { key: project });
  if (project == null) return "Global";
  return data?.name ?? "No folder";
};

/** The folder of the channel, on the line where the page of a range has its parents. */
const Folder = ({ ch, canEdit }: PartProps): ReactElement => {
  const move = Channel.useMoveToFolder();
  const folder = PChannel.useFolder(ch);
  const root = useRootName(ch);
  if (!canEdit)
    return (
      <Text.Text
        color={9}
        gap="small"
        overflow="fade"
        className={CSS.BE("channel-overview", "folder")}
      >
        <Icon.Group />
        {folder ?? root}
      </Text.Text>
    );
  return (
    <div className={CSS.BE("channel-overview", "folder-select")}>
      <Channel.FolderSelect
        value={ch.group ?? undefined}
        onChange={(next) => move([ch], next)}
        project={ch.project}
        triggerProps={FOLDER_TRIGGER_PROPS}
        noneLabel={root}
      />
    </div>
  );
};

export const Header = ({ ch, canEdit }: PartProps): ReactElement => {
  const open = Open.use();
  const id = channel.resourceID(ch.key);
  const view = VIEWS[Open.viewOf(ch.payload)];
  return (
    <RecordPage.Header
      crumbs={<Folder ch={ch} canEdit={canEdit} />}
      actions={
        <>
          <Button.Button
            variant="outlined"
            gap="small"
            onClick={() =>
              open(
                { key: String(ch.key), id, name: channel.displayName(ch) },
                { newView: true },
              )
            }
          >
            {view.icon}
            {view.label}
          </Button.Button>
          <Divider.Divider y />
          <Core.CopyLinkToolbarButton
            name={channel.displayName(ch)}
            resourceID={id}
            tooltip="Copy link"
            tooltipLocation="bottom"
            textColor={9}
          />
          <More ch={ch} />
        </>
      }
    >
      <Name ch={ch} canEdit={canEdit} />
    </RecordPage.Header>
  );
};
