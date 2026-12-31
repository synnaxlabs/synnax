// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import type { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Task } from "@/platform/task";

export interface ChannelFieldProps extends Task.ChannelFieldProps {
  path: deep.Target<channel.Key>;
  namePath: deep.Target<string>;
}

/**
 * The channel that a task binds to a field of a message, with its name below it. The
 * trees show no channel names, so the name also renames a channel that exists.
 */
export const ChannelField = (props: ChannelFieldProps): ReactElement => {
  const { path, namePath, skipped } = props;
  const { set } = Form.useContext();
  const key = Form.useFieldValue(path);
  const name = Form.useFieldValue(namePath);
  return (
    <>
      <Task.ChannelField {...props} />
      {key !== 0 && (
        <Task.ChannelNameField
          label="Name"
          channel={key}
          path={path}
          name={name}
          onNameChange={(next) => set(namePath, next)}
          skipped={skipped}
        />
      )}
    </>
  );
};
