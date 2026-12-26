// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/enumeration/CreatePrompt.css";

import type { enumeration } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import { Enumeration } from "@synnaxlabs/pluto";
import { deep, uuid } from "@synnaxlabs/x";
import { type PropsWithChildren, type ReactElement, useState } from "react";

import { CSS } from "@/platform/css";
import { Modals } from "@/platform/modals";

/** Applies one edit of the entries table to the entries. */
const apply = (
  entries: enumeration.Entry[],
  { changed, added, removed }: Enumeration.Edit,
): enumeration.Entry[] => [
  ...entries
    .filter(({ key }) => !removed.includes(key))
    .map((e) => changed.find(({ key }) => key === e.key) ?? e),
  ...added,
];

const Create = ({
  close,
  name: initialName,
  entries: initialEntries,
}: Modals.ContentProps<
  Enumeration.CreatePromptParams,
  enumeration.Key
>): ReactElement => {
  const [name, setName] = useState(initialName);
  const [entries, setEntries] = useState(initialEntries);
  const handleMove = (from: number, to: number): void =>
    setEntries((prev) => {
      const next = prev.filter((_, i) => i !== from);
      next.splice(to, 0, prev[from]);
      return next;
    });
  // Held with its name, so an answer for an earlier name never marks a later one.
  const [refused, setRefused] = useState<{ name: string; message: string }>();
  const trimmed = name.trim();
  const error = refused?.name === trimmed ? refused.message : undefined;
  const handleError = Status.useErrorHandler();
  const { updateAsync, variant } = Enumeration.useCreate({
    beforeUpdate: async ({ client, data }) => {
      const message = await Enumeration.checkNewName(client, data.name);
      if (message == null) return true;
      setRefused({ name: data.name, message });
      return false;
    },
  });
  const loading = variant === "loading";
  Modals.useBusy(loading);
  Modals.useUnsaved(() => name !== initialName || !deep.equal(entries, initialEntries));
  const handleCreate = (): void => {
    if (trimmed === "")
      return setRefused({ name: trimmed, message: "Name is required" });
    const key = uuid.create();
    handleError(async () => {
      if ((await updateAsync({ key, name: trimmed, entries })) !== false) close(key);
    }, "Failed to create enumeration");
  };
  return (
    <Modal.Frame className={CSS.BE("enumeration", "create")}>
      <Modal.Header icon={<Icon.Enumeration />}>Enumeration.Create</Modal.Header>
      <Modal.Body>
        <Input.Item
          className={CSS.BE("enumeration", "create-name")}
          showLabel={false}
          helpText={error}
          status={error == null ? undefined : "error"}
          padHelpText
        >
          <Input.Text
            value={name}
            onChange={setName}
            placeholder="Enumeration name"
            aria-label="Enumeration name"
            variant="text"
            autoFocus
            selectOnFocus
            level="h3"
            full="x"
          />
        </Input.Item>
        <Enumeration.Table
          value={entries}
          onChange={(edit) => setEntries((prev) => apply(prev, edit))}
          onMove={handleMove}
        />
      </Modal.Body>
      <Modal.Footer>
        <Nav.Bar.End>
          <Button.Button
            variant="filled"
            status={loading ? "loading" : undefined}
            onClick={handleCreate}
            command={Shortcut.SUBMIT_COMMAND}
            shortcut
          >
            Create
          </Button.Button>
        </Nav.Bar.End>
      </Modal.Footer>
    </Modal.Frame>
  );
};

const useCreateModal = Modals.createPrompt<
  enumeration.Key,
  Enumeration.CreatePromptParams
>(Create);

/** Gives the forms below it the modal that creates an enumeration. */
export const CreatePromptProvider = ({ children }: PropsWithChildren): ReactElement => {
  const prompt = useCreateModal();
  return (
    <Enumeration.CreatePromptProvider value={prompt}>
      {children}
    </Enumeration.CreatePromptProvider>
  );
};
