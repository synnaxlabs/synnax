// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/channel/CalculatedModal.css";

import { group, project, type resource, status } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Channel } from "@synnaxlabs/pluto";
import { useRef, useState } from "react";

import { Analytics } from "@/platform/analytics";
import { CalculatedForm } from "@/platform/channel/CalculatedForm";
import { DescriptionField } from "@/platform/channel/DescriptionField";
import { ExpressionEditor } from "@/platform/channel/ExpressionEditor";
import { FolderSelect } from "@/platform/channel/FolderSelect";
import {
  RESET_HELP,
  resets,
  SelectOperation,
  SelectReset,
  WINDOW_HELP,
  WindowInput,
} from "@/platform/channel/OperationFields";
import { SelectPrimary } from "@/platform/channel/SelectPrimary";
import { CSS } from "@/platform/css";
import { Modals } from "@/platform/modals";
import { Session } from "@/session";

const CLASS = "channel-edit-calculated";

const path = Channel.calculatedFormPath;

export interface CalculatedModalParams {
  /** The folder of the channel. Absent, it sits at the top of the open project. */
  group?: group.Key;
}

const NAME_INPUT_PROPS: Partial<Input.TextProps> = {
  autoFocus: true,
  level: "h2",
  variant: "text",
  placeholder: "Channel name",
  "aria-label": "Channel name",
};

/** @returns the record that gives the expression its project. */
const editorResource = (
  folder?: group.Key | null,
  open?: project.Key,
): resource.ID | undefined => {
  if (folder != null) return group.resourceID(folder);
  return open == null ? undefined : project.resourceID(open);
};

const Calculated = ({
  group: initialFolder,
  close,
}: Modals.ContentProps<CalculatedModalParams, void>) => {
  const { capture } = Analytics.use();
  const nameRef = useRef<HTMLInputElement>(null);
  const open = Session.Project.useSelectOptionalSelected();
  const initialValues = { ...Channel.ZERO_CALCULATED_FORM_VALUES, project: open };
  const {
    form,
    variant,
    save,
    status: stat,
  } = Channel.useCalculatedForm({
    query: null,
    initialValues: { ...initialValues, group: initialFolder },
    afterSave: ({ reset, get }) => {
      capture("channel_created", { calculated: true });
      if (!createMore) {
        close();
        return;
      }
      // The next channel goes into the same folder.
      reset({ ...initialValues, group: get(path.group).value });
      nameRef.current?.focus();
    },
  });
  Modals.useBusy(variant === "loading");
  const [createMore, setCreateMore] = useState(false);
  const operationType = Form.useFieldValue(path.operations[0].type, {
    optional: true,
    ctx: form,
  });
  const folder = Form.useFieldValue(path.group, { optional: true, ctx: form });
  return (
    <Modal.Frame className={CSS.B(CLASS)}>
      <Modal.Header icon={<Icon.Channel />}>Channel.Create.Calculated</Modal.Header>
      <Modal.Body justify="start" className={CSS.BE(CLASS, "body")}>
        <CalculatedForm {...form} resource={editorResource(folder, open)}>
          <Form.TextField
            path={path.name}
            showLabel={false}
            padHelpText={false}
            inputProps={{ ...NAME_INPUT_PROPS, ref: nameRef }}
          />
          <Form.Field path={path.group} label="Folder">
            {({ value, onChange }) => (
              <FolderSelect value={value} onChange={onChange} project={open} />
            )}
          </Form.Field>
          <Form.Field path={path.expression} grow>
            {(p) => <ExpressionEditor {...p} />}
          </Form.Field>
          <Flex.Box x className={CSS.B("operations")} align="start">
            <Form.Field path={path.operations[0].type} label="Operation">
              {(p) => <SelectOperation {...p} />}
            </Form.Field>
            {resets(operationType) && (
              <>
                <Form.Field
                  path={path.operations[0].duration}
                  label="Window"
                  helpText={WINDOW_HELP}
                  className={CSS.BE("operations", "window")}
                >
                  {(p) => <WindowInput {...p} />}
                </Form.Field>
                <Form.Field
                  path={path.operations[0].reset}
                  label="Reset channel"
                  helpText={RESET_HELP}
                  grow
                >
                  {(p) => <SelectReset {...p} grow />}
                </Form.Field>
              </>
            )}
          </Flex.Box>
          <Form.Field path={path.primary} label="Primary input">
            {(p) => <SelectPrimary {...p} full="x" />}
          </Form.Field>
          <DescriptionField />
        </CalculatedForm>
      </Modal.Body>
      <Modal.Footer>
        <Nav.Bar.Start>
          {variant !== "success" && <Status.Summary status={stat} center={false} />}
        </Nav.Bar.Start>
        <Nav.Bar.End align="center" gap="large">
          <Flex.Box x align="center" gap="small">
            <Input.Switch value={createMore} onChange={setCreateMore} />
            <Text.Text color={9}>Create more</Text.Text>
          </Flex.Box>
          <Flex.Box x align="center">
            <Button.Button
              status={status.keepVariants(variant, "loading")}
              command={Shortcut.SUBMIT_COMMAND}
              shortcut
              variant="filled"
              onClick={() => save()}
            >
              Create
            </Button.Button>
          </Flex.Box>
        </Nav.Bar.End>
      </Modal.Footer>
    </Modal.Frame>
  );
};

export const useCalculatedModal = Modals.create<CalculatedModalParams>(Calculated);
