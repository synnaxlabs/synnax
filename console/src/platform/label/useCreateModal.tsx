// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type label, status, UnexpectedError } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Label, Synnax } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Modals } from "@/platform/modals";

export interface CreateModalParams {
  /** The name the new label starts with. */
  name?: string;
}

const Create = ({
  close,
  name = "",
}: Modals.ContentProps<CreateModalParams, label.Key>): ReactElement => {
  const client = Synnax.use();
  const { form, save, variant } = Label.useCreateForm({
    query: null,
    initialValues: { ...Label.ZERO_CREATE_FORM_VALUES, name },
    afterSave: ({ value }) => {
      const { key } = value();
      if (key == null) throw new UnexpectedError("Label key is null");
      close(key);
    },
  });
  Modals.useBusy(variant === "loading");
  return (
    <Modal.Frame>
      <Modal.Header icon={<Icon.Label />}>Label.Create</Modal.Header>
      <Modal.Body>
        <Form.Form<typeof Label.createFormSchema> {...form}>
          <Label.Fields variant="text" level="h3" autoFocus />
        </Form.Form>
      </Modal.Body>
      <Modal.Footer>
        <Nav.Bar.End>
          <Button.Button
            variant="filled"
            status={status.keepVariants(variant, "loading")}
            disabled={client == null}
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

/** Opens a dialog that creates a label, and resolves with its key. */
export const useCreateModal = Modals.createPrompt<label.Key, CreateModalParams>(Create);
