// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, impact, PathError } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Divider } from "@synnaxlabs/lyra/divider";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Channel as PChannel, Flux, Project, Synnax } from "@synnaxlabs/pluto";
import { type ReactElement, useState } from "react";

import { ContextMenu, type MenuItemKey } from "@/feature/channel/ContextMenu";
import { Open } from "@/feature/channel/open";
import { Channel } from "@/platform/channel";
import { Core } from "@/platform/core";
import { CSS } from "@/platform/css";
import { Impact } from "@/platform/impact";
import { RecordPage } from "@/platform/record-page";

export interface PartProps {
  ch: channel.Channel;
  canEdit: boolean;
}

/** @returns what the name field shows for a name that the Core refused, or null. */
const nameRefusal = (error: unknown): string | null =>
  // The path of a rename starts with the place of the channel in the request.
  PathError.matchExact(error) && error.path.at(-1) === "name"
    ? Flux.refusalText("name", error.error.message)
    : null;

const Name = ({ ch, canEdit }: PartProps): ReactElement => {
  const plan = Impact.useDialog();
  const handleError = Status.useErrorHandler();
  // The refused text stays in the input, so the user can correct it.
  const [refused, setRefused] = useState<{ name: string; message: string } | null>(
    null,
  );
  const handleChange = (name: string): void => {
    if (name === ch.name) {
      setRefused(null);
      return;
    }
    const issue = channel.nameZ.safeParse(name).error?.issues[0]?.message;
    if (issue != null) {
      setRefused({ name, message: issue });
      return;
    }
    handleError(async () => {
      setRefused(null);
      await plan({
        change: impact.renameChannel(ch.key, name),
        names: [ch.name],
        onRefused: (error) => {
          const message = nameRefusal(error);
          if (message == null) return false;
          setRefused({ name, message });
          return true;
        },
      });
    }, `Failed to rename ${ch.name}`);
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
        value={refused?.name ?? ch.name}
        onChange={handleChange}
        disabled={!canEdit}
        onlyChangeOnBlur
        resetOnBlurIfEmpty
      />
    </Input.Item>
  );
};

const Description = ({ ch, canEdit }: PartProps): ReactElement | null => {
  const stored = ch.payload.description ?? "";
  // The text stays in the input until the Core stores it, so a failure loses no edit.
  const [draft, setDraft] = useState<{ text: string; message?: string } | null>(null);
  const { update } = PChannel.useEdit({
    afterSuccess: ({ data }) =>
      setDraft((prev) => (prev?.text === data.description ? null : prev)),
    afterFailure: ({ data }) =>
      setDraft((prev) =>
        prev != null && prev.text === data.description
          ? { ...prev, message: "Not saved. Edit the description to try again." }
          : prev,
      ),
  });
  const handleChange = (text: string): void => {
    if (text === stored) {
      setDraft(null);
      return;
    }
    const message = PChannel.descriptionZ.safeParse(text).error?.issues[0]?.message;
    setDraft({ text, message });
    if (message == null) update({ key: ch.key, description: text });
  };
  if (!canEdit) return stored === "" ? null : <Text.Text color={9}>{stored}</Text.Text>;
  return (
    <Input.Item
      helpText={draft?.message}
      status={draft?.message != null ? "error" : "success"}
    >
      <Channel.DescriptionInput
        variant="text"
        placeholder="Add a description"
        value={draft?.text ?? stored}
        onChange={handleChange}
        onlyChangeOnBlur
        className={CSS.BE("channel-overview", "description")}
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

const REPLACED_ITEMS: MenuItemKey[] = ["open"];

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
    <Menu.Dialog>
      <MoreMenu ch={ch} />
    </Menu.Dialog>
  </Dialog.Frame>
);

const VIEWS: Record<Open.View, { label: string; icon: Icon.ReactElement }> = {
  plot: { label: "Plot", icon: <Icon.LinePlot /> },
  log: { label: "Log", icon: <Icon.Log /> },
  video: { label: "Video", icon: <Icon.Video /> },
};

interface RootProps {
  ch: channel.Channel;
}

/** Where a channel in no folder sits: its project, or Global. */
const Root = ({ ch: { project } }: RootProps): ReactElement => {
  const { data } = Project.useResult(project == null ? null : { key: project });
  const name = project == null ? "Global" : (data?.name ?? "No folder");
  return (
    <>
      {data == null ? <Icon.Group /> : <Icon.Project />}
      {name}
    </>
  );
};

/** The folder of the channel, on the line where the page of a range has its parents. */
const Folder = ({ ch, canEdit }: PartProps): ReactElement => {
  const client = Synnax.use();
  const handleError = Status.useErrorHandler();
  const folder = PChannel.useFolder(ch);
  if (!canEdit)
    return (
      <Text.Text
        color={9}
        gap="small"
        overflow="fade"
        className={CSS.BE("channel-overview", "folder")}
      >
        {folder == null ? (
          <Root ch={ch} />
        ) : (
          <>
            <Icon.Group />
            {folder}
          </>
        )}
      </Text.Text>
    );
  return (
    <div className={CSS.BE("channel-overview", "folder-select")}>
      <Channel.FolderSelect
        value={ch.group ?? undefined}
        onChange={(next) =>
          handleError(async () => {
            await client?.channels.setGroup([ch.key], next ?? null);
          }, `Failed to change the folder of ${ch.name}`)
        }
        triggerProps={FOLDER_TRIGGER_PROPS}
        noneLabel={<Root ch={ch} />}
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
              open({ key: String(ch.key), id, name: ch.name }, { newView: true })
            }
          >
            {view.icon}
            {view.label}
          </Button.Button>
          <Divider.Divider y />
          <Core.CopyLinkToolbarButton
            name={ch.name}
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
      <Description ch={ch} canEdit={canEdit} />
    </RecordPage.Header>
  );
};
