// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { icd } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Select } from "@synnaxlabs/lyra/select";
import type { ReactElement } from "react";

import type { Option } from "@/platform/icd/reuse/fits";

/** The value of the select that chooses a new message. */
const NEW_MESSAGE = "new";

export interface MessageSelectProps {
  /** The title of the fields whose message the select picks. */
  title: string;
  options: Option[];
  /** The key of the message shown, or undefined for a new message. */
  value?: icd.MessageKey;
  /** Called with the key of the picked message, or null for a new message. */
  onChange: (choice: icd.MessageKey | null) => void;
}

/** Picks one of options, or a new message, for the fields of a shape. */
export const MessageSelect = ({
  title,
  options,
  value,
  onChange,
}: MessageSelectProps): ReactElement => {
  const choose = (next: string) => onChange(next === NEW_MESSAGE ? null : next);
  return (
    <Select.Simple<string>
      resourceName="message"
      searchHidden
      allowNone={false}
      value={value ?? NEW_MESSAGE}
      onChange={choose}
      // The select can show a message other than the choice, so picking the shown one
      // still makes it the choice.
      onReselect={choose}
      variant="floating"
      triggerProps={{ variant: "shadow", "aria-label": `Message of ${title}` }}
      footer={
        <Select.Item<string>
          itemKey={NEW_MESSAGE}
          textValue="Create message"
          label="New message"
        >
          <Icon.Add />
          Create message
        </Select.Item>
      }
    >
      {options.map(({ name, fit: { message } }) => (
        <Select.Item<string> key={message.key} itemKey={message.key}>
          {`${message.name} of ${name}`}
        </Select.Item>
      ))}
    </Select.Simple>
  );
};
