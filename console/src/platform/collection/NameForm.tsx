// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { status } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Input } from "@synnaxlabs/lyra/input";
import { Status } from "@synnaxlabs/lyra/status";
import { uuid } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import {
  CreateActions,
  CreateFrame,
  useCreate,
  useCreateKeyDown,
} from "@/platform/collection/Table";

export interface NameFormProps {
  /** The kind of the item, such as "scale". */
  kind: string;
  /** Creates the item. Resolves to false when it created nothing. */
  onCreate: (key: string, name: string) => Promise<unknown>;
  /** The status of the create request, which shows on the confirm button. */
  status?: status.Variant;
  /** Called once the {@link Table} lists the new item. */
  onCreated: (key: string) => void;
}

/** The create item of a {@link Table} whose items start with only a name. */
export const NameForm = ({
  kind,
  onCreate,
  status,
  onCreated,
}: NameFormProps): ReactElement => {
  const { close, creating, created } = useCreate();
  const handleError = Status.useErrorHandler();
  const [name, setName] = useState("");
  const handleSave = (): void => {
    const trimmed = name.trim();
    if (trimmed === "" || status === "loading") return;
    const key = uuid.create();
    creating(key);
    handleError(async () => {
      if ((await onCreate(key, trimmed)) === false) return;
      // The new item lists at the top, so the caller can open it and move the focus.
      created(key);
      close();
      onCreated(key);
    }, `Failed to create ${kind}`);
  };
  const onKeyDown = useCreateKeyDown(handleSave);
  const label = `${kind[0].toUpperCase()}${kind.slice(1)} name`;
  return (
    <CreateFrame>
      <Flex.Box x align="center" gap="medium">
        <Input.Text
          value={name}
          onChange={setName}
          placeholder={label}
          aria-label={label}
          autoFocus
          grow
          onKeyDown={onKeyDown}
        />
        <CreateActions onSave={handleSave} status={status} />
      </Flex.Box>
    </CreateFrame>
  );
};
