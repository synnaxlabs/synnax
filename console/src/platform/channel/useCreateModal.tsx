// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/channel/CreateModal.css";

import { group, project, type resource, status } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Select } from "@synnaxlabs/lyra/select";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Channel, Telem } from "@synnaxlabs/pluto";
import { type ReactElement, useRef, useState } from "react";

import { Analytics } from "@/platform/analytics";
import { CalculatedForm } from "@/platform/channel/CalculatedForm";
import { DescriptionInput } from "@/platform/channel/DescriptionInput";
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
import { PRIMARY_HELP, SelectPrimary } from "@/platform/channel/SelectPrimary";
import { CSS } from "@/platform/css";
import { Modals } from "@/platform/modals";
import { Session } from "@/session";

/** The height of the calculated kind in pixels, so a change of kind moves no field. */
const FULL_HEIGHT = 655;

const path = Channel.formPath;
const calculatedPath = Channel.calculatedFormPath;

/** What gives a new channel its values. */
export type Kind = "data" | "virtual" | "calculated";

export interface CreateParams {
  /**
   * The folder that the new channel sits in. Absent, it sits at the top of the open
   * project.
   */
  group?: group.Key;
  /** The kind that the dialog opens with, "data" by default. */
  kind?: Kind;
}

interface KindFieldProps extends Input.Control<Kind> {}

const KindField = ({ value, onChange }: KindFieldProps): ReactElement => (
  <Input.Item label="Kind">
    {/* Tab reaches each kind and Enter picks it, so the buttons take no keys of their
        own, and the keys of an open picker stay with the picker. */}
    <Select.Buttons<Kind> value={value} onChange={onChange} keysActive={false}>
      <Select.Item itemKey="data">
        <Icon.Channel />
        Data
      </Select.Item>
      <Select.Item itemKey="virtual">
        <Icon.Virtual />
        Virtual
      </Select.Item>
      <Select.Item itemKey="calculated">
        <Icon.Calculation />
        Calculated
      </Select.Item>
    </Select.Buttons>
  </Input.Item>
);

/** Copies the fields that every kind has, which sit at one path in both forms. */
const copyShared = (
  { get }: Pick<Form.ContextValue, "get">,
  { batch, set }: Pick<Form.ContextValue, "batch" | "set">,
): void =>
  batch(() => {
    for (const shared of [path.name, path.group, path.description])
      set(shared, get(shared).value);
  });

/** @returns the record that gives the expression its project. */
const editorResource = (
  folder?: group.Key | null,
  open?: project.Key,
): resource.ID | undefined => {
  if (folder != null) return group.resourceID(folder);
  return open == null ? undefined : project.resourceID(open);
};

const CalculationFields = (): ReactElement => {
  const operation = Form.useFieldValue(calculatedPath.operations[0].type, {
    optional: true,
  });
  return (
    <>
      <Form.Field
        path={calculatedPath.expression}
        className={CSS.BE("channel-create", "expression")}
        grow
      >
        {(p) => <ExpressionEditor {...p} />}
      </Form.Field>
      <Flex.Box x className={CSS.B("operations")} align="start">
        <Form.Field path={calculatedPath.operations[0].type} label="Operation">
          {(p) => <SelectOperation {...p} />}
        </Form.Field>
        {resets(operation) && (
          <>
            <Form.Field
              path={calculatedPath.operations[0].duration}
              label="Window"
              helpText={WINDOW_HELP}
              className={CSS.BE("operations", "window")}
            >
              {(p) => <WindowInput {...p} />}
            </Form.Field>
            <Form.Field
              path={calculatedPath.operations[0].reset}
              label="Reset channel"
              helpText={RESET_HELP}
              grow
            >
              {(p) => <SelectReset {...p} grow />}
            </Form.Field>
          </>
        )}
      </Flex.Box>
      <Form.Field
        path={calculatedPath.primary}
        label="Primary input"
        className={CSS.BE("channel-create", "primary")}
        helpText={PRIMARY_HELP}
      >
        {(p) => <SelectPrimary {...p} full="x" />}
      </Form.Field>
    </>
  );
};

const Create = ({
  close,
  group: initialFolder,
  kind: initialKind = "data",
}: Modals.ContentProps<CreateParams, void>) => {
  const { capture } = Analytics.use();
  const nameRef = useRef<HTMLInputElement>(null);
  const [createMore, setCreateMore] = useState(false);
  const [isCalculated, setIsCalculated] = useState(initialKind === "calculated");
  const open = Session.Project.useSelectOptionalSelected();
  const placed = { project: open, group: initialFolder };
  // Each kind keeps its own fields, so a person who tries another kind loses nothing.
  const stored = Channel.useForm({
    query: null,
    initialValues: {
      ...Channel.ZERO_FORM_VALUES,
      ...placed,
      virtual: initialKind === "virtual",
    },
    afterSave: ({ reset, get }) => {
      capture("channel_created", { calculated: false });
      if (!createMore) {
        close();
        return;
      }
      // The next channel has the same kind and goes into the same folder.
      reset({
        ...Channel.ZERO_FORM_VALUES,
        project: open,
        group: get(path.group).value,
        virtual: get(path.virtual).value,
      });
      nameRef.current?.focus();
    },
  });
  const calculated = Channel.useCalculatedForm({
    query: null,
    initialValues: { ...Channel.ZERO_CALCULATED_FORM_VALUES, ...placed },
    afterSave: ({ reset, get }) => {
      capture("channel_created", { calculated: true });
      if (!createMore) {
        close();
        return;
      }
      reset({
        ...Channel.ZERO_CALCULATED_FORM_VALUES,
        project: open,
        group: get(calculatedPath.group).value,
      });
      nameRef.current?.focus();
    },
  });
  const { variant, status: stat, save } = isCalculated ? calculated : stored;
  Modals.useBusy(variant === "loading");
  const isVirtual = Form.useFieldValue(path.virtual, { ctx: stored.form });
  const calculatedFolder = Form.useFieldValue(calculatedPath.group, {
    optional: true,
    ctx: calculated.form,
  });
  const storedKind: Kind = isVirtual ? "virtual" : "data";
  const handleKindChange = (kind: Kind): void => {
    // The end of a save closes or clears the dialog, and it knows only its own kind.
    if (variant === "loading") return;
    const toCalculated = kind === "calculated";
    if (toCalculated && !isCalculated) copyShared(stored.form, calculated.form);
    else if (!toCalculated && isCalculated) copyShared(calculated.form, stored.form);
    if (!toCalculated) stored.form.set(path.virtual, kind === "virtual");
    setIsCalculated(toCalculated);
  };
  // One tree holds the fields of every kind, so a change of kind keeps the shared ones
  // in place, with the focus.
  const fields = (
    <>
      <Form.TextField
        path={path.name}
        showLabel={false}
        padHelpText={false}
        className={CSS.BE("channel-create", "name")}
        inputProps={{
          ref: nameRef,
          autoFocus: true,
          level: "h2",
          variant: "text",
          placeholder: "Channel name",
          "aria-label": "Channel name",
        }}
      />
      <Form.Field<string>
        path={path.description}
        showLabel={false}
        padHelpText={false}
        className={CSS.BE("channel-create", "description")}
      >
        {(p) => <DescriptionInput {...p} />}
      </Form.Field>
      <Flex.Box x gap="large">
        <KindField
          value={isCalculated ? "calculated" : storedKind}
          onChange={handleKindChange}
        />
        <Form.Field path={path.group} label="Folder" grow>
          {({ value, onChange }) => (
            <FolderSelect value={value} onChange={onChange} project={open} />
          )}
        </Form.Field>
      </Flex.Box>
      {isCalculated ? (
        <CalculatedForm
          {...calculated.form}
          resource={editorResource(calculatedFolder, open)}
        >
          <CalculationFields />
        </CalculatedForm>
      ) : (
        <Form.Field path={path.dataType} label="Data type">
          {(p) => <Telem.SelectDataType {...p} hideDataTypes={[]} full="x" />}
        </Form.Field>
      )}
    </>
  );
  return (
    <Modal.Frame className={CSS.B("channel", "create")} fullHeight={FULL_HEIGHT}>
      <Modal.Header icon={<Icon.Channel />}>Channel.Create</Modal.Header>
      <Modal.Body justify="start">
        {isCalculated ? (
          <Form.Form<typeof Channel.calculatedFormSchema> {...calculated.form}>
            {fields}
          </Form.Form>
        ) : (
          <Form.Form<typeof Channel.formSchema> {...stored.form}>{fields}</Form.Form>
        )}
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
          <Button.Button
            status={status.keepVariants(variant, "loading")}
            variant="filled"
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
