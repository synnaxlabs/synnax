// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { icd } from "@synnaxlabs/client";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { ICD as PICD } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import type { FormatForm } from "@/platform/icd/Formats";

const TRIGGER_PROPS = { placeholder: "None" } as const;

export interface RepliesFieldProps {
  /** The key of the message in its ICD. */
  message: icd.MessageKey;
  /** The form of the ICD, when it is not the enclosing form. */
  ctx?: FormatForm;
}

/**
 * Picks the messages of an ICD that answer a message when a task sends it as a request.
 * The task waits for one of them, or for the reply time, before it sends the next
 * request.
 */
export const RepliesField = ({ message, ctx }: RepliesFieldProps): ReactElement => {
  const enclosing = PForm.useContext();
  const form = ctx ?? enclosing;
  const path = PICD.formPath.messages[message].replies;
  const replies = PForm.useFieldValue(path, { ctx, optional: true }) ?? [];
  const messages = PForm.useFieldValue(PICD.formPath.messages, { ctx });
  return (
    <Input.Item label="Replies" padHelpText={false}>
      <Select.Simple<icd.MessageKey>
        multiple
        resourceName="reply"
        value={replies}
        onChange={(next) => form.set(path, next)}
        triggerProps={TRIGGER_PROPS}
        preview={form.mode === "preview"}
      >
        {messages
          .filter(({ key }) => key !== message)
          .map(({ key, name }) => (
            <Select.Item key={key} itemKey={key}>
              {name}
            </Select.Item>
          ))}
      </Select.Simple>
    </Input.Item>
  );
};
