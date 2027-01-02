// Copyright 2027 Synnax Labs, Inc.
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
import type { deep } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { Channel } from "@/platform/channel";
import { numberedHelpText, usePlannedChannelName } from "@/platform/task/channelSlots";
import { formPath } from "@/platform/task/types";
import { useIsPreview } from "@/platform/task/useIsPreview";

const LABEL_PROPS = { label: "Name", padHelpText: false } as const;

/** @returns the props of the label and of the input of a field that holds the name. */
const useProps = (path: deep.Target<channel.Key>, name: string) => {
  const planned = usePlannedChannelName(path);
  const project = Form.useFieldValue(formPath.project, { optional: true });
  const [isEdited, setIsEdited] = useState(false);
  const folders = Channel.useFolders(
    isEdited || Channel.splitPath(name).folder !== "",
    project ?? undefined,
  );
  const created = Channel.newFolder(folders, name);
  const helpText =
    created == null ? numberedHelpText(name, planned) : `Creates folder ${created}`;
  return {
    item: { ...LABEL_PROPS, ...(helpText != null && { helpText }) },
    // The task has a Name field too.
    input: {
      folders,
      planned,
      onFocus: () => setIsEdited(true),
      "aria-label": "Channel name",
    },
  };
};

export interface NewChannelNameFieldProps extends Input.Control<string> {
  /** Holds the key of the channel. The Core names a new channel by its path. */
  path: deep.Target<channel.Key>;
}

/**
 * Names a channel that deploying creates, with the folder it goes in. When the name is
 * empty, the Core names it.
 */
export const NewChannelNameField = ({
  path,
  value,
  onChange,
}: NewChannelNameFieldProps): ReactElement => {
  const { item, input } = useProps(path, value);
  const isPreview = useIsPreview();
  return (
    <Input.Item {...item}>
      <Channel.PathInput
        {...input}
        value={value}
        onChange={onChange}
        disabled={isPreview}
      />
    </Input.Item>
  );
};

export interface NewChannelNameFormFieldProps extends Pick<
  NewChannelNameFieldProps,
  "path"
> {
  namePath: deep.Target<string | undefined>;
}

/** A {@link NewChannelNameField} that keeps the name at namePath in the form. */
export const NewChannelNameFormField = ({
  path,
  namePath,
}: NewChannelNameFormFieldProps): ReactElement => {
  const name = Form.useFieldValue(namePath, { optional: true }) ?? "";
  const { item, input } = useProps(path, name);
  return (
    <Form.Field path={namePath} {...item}>
      {({ value, onChange, preview }) => (
        <Channel.PathInput
          {...input}
          value={value ?? ""}
          onChange={onChange}
          preview={preview}
        />
      )}
    </Form.Field>
  );
};
