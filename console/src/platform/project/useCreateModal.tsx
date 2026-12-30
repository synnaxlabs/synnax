// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type panel, status, UnexpectedError } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { type Flux, Panel, Project, Synnax } from "@synnaxlabs/pluto";

import { Modals } from "@/platform/modals";
import { Selector } from "@/platform/selector";
import { Session } from "@/session";

const path = Project.formPath;

const Create = ({ close }: Modals.ContentProps<Record<never, never>, void>) => {
  const client = Synnax.use();
  const dispatch = Session.useDispatch();

  const { update: createPanel } = Panel.useCreate({
    afterOptimistic: ({ data: { key } }: Flux.AfterOptimisticParams<panel.Panel>) => {
      dispatch(Session.Panel.select({ key }));
    },
  });

  const { form, save, variant } = Project.useForm({
    query: null,
    initialValues: { handle: "", name: "" },
    afterSave: ({ value }) => {
      const { key } = value();
      if (key == null) throw new UnexpectedError("Project key is null");
      dispatch(Session.Project.select(key));
      createPanel({
        name: "New panel",
        project: key,
        root: { variant: "leaf", tabs: [Selector.createEmptyTab()] },
      });
      close();
    },
  });
  Modals.useBusy(variant === "loading");

  return (
    <Modal.Frame>
      <Modal.Header icon={<Icon.Project />}>Project.Create</Modal.Header>
      <Modal.Body>
        <Form.Form<typeof Project.formSchema> {...form}>
          <Form.Field path={path.name} showLabel={false} padHelpText={false}>
            {(p) => (
              <Input.Text
                placeholder="Project name"
                aria-label="Project name"
                variant="text"
                autoFocus
                level="h3"
                {...p}
              />
            )}
          </Form.Field>
        </Form.Form>
      </Modal.Body>
      <Modal.Footer>
        <Nav.Bar.End>
          <Button.Button
            type="submit"
            variant="filled"
            form="create-project"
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

export const useCreateModal = Modals.create(Create);
