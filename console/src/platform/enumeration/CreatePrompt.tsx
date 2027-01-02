// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/enumeration/CreatePrompt.css";

import { type enumeration, UnexpectedError } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Enumeration } from "@synnaxlabs/pluto";
import { deep } from "@synnaxlabs/x";
import type { PropsWithChildren, ReactElement } from "react";

import { CSS } from "@/platform/css";
import { Modals } from "@/platform/modals";

const path = Enumeration.createFormPath;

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
  const { form, save, variant } = Enumeration.useCreateForm({
    query: null,
    initialValues: { name: initialName, entries: initialEntries },
    afterSave: ({ value }) => {
      const { key } = value();
      if (key == null) throw new UnexpectedError("Enumeration key is null");
      close(key);
    },
  });
  const entries = Form.useFieldValue<enumeration.Entry[]>(path.entries, { ctx: form });
  const setEntries = (next: enumeration.Entry[]): void => form.set(path.entries, next);
  const handleMove = (from: number, to: number): void => {
    const next = entries.filter((_, i) => i !== from);
    next.splice(to, 0, entries[from]);
    setEntries(next);
  };
  const loading = variant === "loading";
  Modals.useBusy(loading);
  Modals.useUnsaved(() => {
    const { name, entries } = form.value();
    return name !== initialName || !deep.equal(entries, initialEntries);
  });
  return (
    <Modal.Frame className={CSS.BE("enumeration", "create")}>
      <Modal.Header icon={<Icon.Enumeration />}>Enumeration.Create</Modal.Header>
      <Modal.Body>
        <Form.Form<typeof Enumeration.createFormSchema> {...form}>
          <Form.Field
            path={path.name}
            className={CSS.BE("enumeration", "create-name")}
            showLabel={false}
          >
            {(p) => (
              <Input.Text
                placeholder="Enumeration name"
                aria-label="Enumeration name"
                variant="text"
                autoFocus
                selectOnFocus
                level="h3"
                full="x"
                {...p}
              />
            )}
          </Form.Field>
        </Form.Form>
        <Enumeration.Table
          value={entries}
          onChange={(edit) => setEntries(apply(form.value().entries, edit))}
          onMove={handleMove}
        />
      </Modal.Body>
      <Modal.Footer>
        <Nav.Bar.End>
          <Button.Button
            variant="filled"
            status={loading ? "loading" : undefined}
            onClick={() => save()}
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
