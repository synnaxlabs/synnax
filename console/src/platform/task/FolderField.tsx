// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/task/FolderField.css";

import { Form } from "@synnaxlabs/lyra/form";
import type { ReactElement } from "react";

import { Channel } from "@/platform/channel";
import { CSS } from "@/platform/css";
import { formPath } from "@/platform/task/types";

/** Selects the folder of the channels that deploying the task creates. */
export const FolderField = (): ReactElement => {
  const { set, remove } = Form.useContext();
  const project = Form.useFieldValue(formPath.project, { optional: true });
  return (
    <Form.Field path={formPath.channelGroup} label="Folder" padHelpText={false}>
      {({ value }) => (
        <Channel.FolderSelect
          value={value ?? undefined}
          onChange={(next) =>
            next == null
              ? remove(formPath.channelGroup)
              : set(formPath.channelGroup, next)
          }
          project={project ?? undefined}
          inProject
          triggerProps={{
            variant: "shadow",
            className: CSS.BE("task", "folder"),
          }}
        />
      )}
    </Form.Field>
  );
};
