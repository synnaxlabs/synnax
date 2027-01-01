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
import {
  usePlannedChannelName,
  useSavedChannelName,
} from "@/platform/task/channelSlots";
import { formPath } from "@/platform/task/types";
import { useIsPreview } from "@/platform/task/useIsPreview";

const LABEL_PROPS = { label: "Name", padHelpText: false } as const;

interface Paths {
  /** Holds the key of the channel. The Core names a new channel by its path. */
  path: deep.Target<channel.Key>;
  /** Holds the typed name. */
  namePath: deep.Target<string | undefined>;
}

/** @returns the props of the label and of the input of a field that holds the name. */
const useProps = ({ path, namePath }: Paths, name: string) => {
  const planned = usePlannedChannelName(path);
  const saved = useSavedChannelName(path, namePath, name);
  const project = Form.useFieldValue(formPath.project, { optional: true });
  const [isEdited, setIsEdited] = useState(false);
  const folders = Channel.useFolders(
    isEdited || Channel.splitPath(name).folder !== "",
    project ?? undefined,
  );
  const created = Channel.newFolder(folders, name, saved);
  // A path that ends at a folder leaves the name to the Core, which the input shows.
  const isOther =
    saved != null && saved !== name && Channel.splitPath(name).name !== "";
  let helpText: string | undefined;
  if (created != null) helpText = `Creates folder ${created}`;
  else if (isOther) helpText = `Saves as ${saved}`;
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

export interface NewChannelNameFieldProps extends Input.Control<string>, Paths {}

/**
 * Names a channel that deploying creates, with the folder it goes in. When the name is
 * empty, the Core names it.
 */
export const NewChannelNameField = ({
  path,
  namePath,
  value,
  onChange,
}: NewChannelNameFieldProps): ReactElement => {
  const { item, input } = useProps({ path, namePath }, value);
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

/** A {@link NewChannelNameField} that keeps the name at namePath in the form. */
export const NewChannelNameFormField = ({ path, namePath }: Paths): ReactElement => {
  const name = Form.useFieldValue(namePath, { optional: true }) ?? "";
  const { item, input } = useProps({ path, namePath }, name);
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
