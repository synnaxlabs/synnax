// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/range/Create.css";

import { type ranger, TimeStamp } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Theming } from "@synnaxlabs/lyra/theming";
import { Color, Ranger, Synnax } from "@synnaxlabs/pluto";
import { primitive, type StringTimeRange, uuid } from "@synnaxlabs/x";
import { type ReactElement, useEffect, useRef, useState } from "react";
import type { z } from "zod";

import { Analytics } from "@/platform/analytics";
import { CSS } from "@/platform/css";
import { Label } from "@/platform/label";
import { Modals } from "@/platform/modals";

const path = Ranger.createFormPath;

export type CreateModalParams = Omit<
  Partial<z.infer<typeof Ranger.createFormSchema>>,
  "key"
>;

// A parent is a range, but "Range" alone would not say which one, so this trigger
// names itself. It reads as content, like the timeline above it.
const PARENT_TRIGGER_PROPS = { placeholder: "Parent range", variant: "text" as const };

interface TimelineFieldProps {
  /** Runs when the user goes to the time or changes it. */
  onEdit: () => void;
}

const TimelineField = ({ onEdit }: TimelineFieldProps): ReactElement => {
  const parentKey = Form.useFieldValue(path.parent);
  const parent = Ranger.useResult(
    primitive.isNonZero(parentKey) ? { key: parentKey } : null,
  );
  const parentRange = parent.data?.timeRange.string;
  return (
    <Form.Field
      path={path.timeRange}
      showLabel={false}
      padHelpText={false}
      onChange={onEdit}
      onFocus={onEdit}
    >
      {(p) => (
        <Ranger.Timeline level="h4" variant="shadow" parent={parentRange} {...p} />
      )}
    </Form.Field>
  );
};

const Create = ({
  close,
  ...params
}: Modals.ContentProps<CreateModalParams, ranger.Key>) => {
  const [now] = useState(() => String(TimeStamp.now().valueOf()));
  const { capture } = Analytics.use();

  const client = Synnax.use();
  const { form, save, variant } = Ranger.useCreateForm({
    query: null,
    autoSave: false,
    initialValues: {
      key: uuid.create(),
      name: "",
      labels: [],
      timeRange: { start: now, end: Ranger.UNSET },
      parent: "",
      ...params,
    },
    afterSave: (form) => {
      capture("range_created", {});
      close(form.value().key);
    },
  });
  Modals.useBusy(variant === "loading");
  const { colors } = Theming.use();

  // The caller can suggest a better time while the dialog is open. The time stays once
  // the user edits it, selects another parent, or saves.
  const { timeRange } = params;
  const keepTime = useRef(false);
  const handleKeepTime = () => {
    keepTime.current = true;
  };
  useEffect(() => {
    if (timeRange == null || keepTime.current) return;
    form.set(path.timeRange, timeRange, { markTouched: false });
  }, [timeRange]);

  return (
    <Modal.Frame className={CSS.B("range-create-layout")}>
      <Modal.Header icon={<Icon.Range />}>Range.Create</Modal.Header>
      <Modal.Body>
        <Form.Form<typeof Ranger.createFormSchema> {...form}>
          <Flex.Box y gap="huge">
            <Form.Field path={path.name} showLabel={false} padHelpText={false}>
              {(p) => (
                <Input.Text
                  autoFocus
                  level="h2"
                  variant="text"
                  placeholder="Range name"
                  aria-label="Range name"
                  {...p}
                />
              )}
            </Form.Field>
            <TimelineField onEdit={handleKeepTime} />
            <Flex.Box x align="center">
              <Form.Field
                path={path.parent}
                visible
                showLabel={false}
                showHelpText={false}
                onChange={handleKeepTime}
              >
                {({ onChange, value }) => (
                  <Ranger.Select
                    className={CSS.BE("range-create-layout", "parent")}
                    value={value}
                    // Clearing the selection reports null, but the schema types an
                    // absent parent as "". Null fails validation on a field that
                    // hides itself when null, so the save would stall unexplained.
                    onChange={(v: string | null) => onChange(v ?? "")}
                    icon={<Ranger.ParentIcon />}
                    triggerProps={PARENT_TRIGGER_PROPS}
                    allowNone
                  />
                )}
              </Form.Field>
              <Form.Field path={path.color} showLabel={false} showHelpText={false}>
                {(p) => (
                  <Color.Swatch
                    variant="shadow"
                    fallback={colors.gray.l8}
                    tooltip="Color"
                    aria-label="Color"
                    {...p}
                  />
                )}
              </Form.Field>
              <Form.Field path={path.labels} showLabel={false} showHelpText={false}>
                {(p) => <Label.SelectMultiple {...p} />}
              </Form.Field>
            </Flex.Box>
          </Flex.Box>
        </Form.Form>
      </Modal.Body>
      <Modal.Footer>
        <Nav.Bar.End>
          <Button.Button
            variant="filled"
            onClick={() => {
              handleKeepTime();
              save();
            }}
            disabled={client == null}
            status={variant}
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

/** Opens a dialog that creates a range, and resolves with its key. */
export const useCreateModal = Modals.createPrompt<ranger.Key, CreateModalParams>(
  Create,
);

interface CreateChildParams {
  parent: ranger.Key;
  /** The time of the parent. */
  parentTime: StringTimeRange;
}

const CreateChild = ({
  parent,
  parentTime,
  ...rest
}: Modals.ContentProps<CreateChildParams, ranger.Key>): ReactElement => {
  const [now] = useState(() => TimeStamp.now());
  // The children do not change the time of the child of a running range.
  const running = Ranger.getStage(parentTime, now) === "in_progress";
  const { data } = Ranger.useResultList(
    running
      ? null
      : {
          where: { parents: [parent] },
          order: { field: "time_range_start", descending: false },
        },
  );
  // Only the first answer sets the time. A later one can hold the new child itself.
  const [children, setChildren] = useState(data);
  if (children == null && data != null) setChildren(data);
  const timeRange = Ranger.childTimeRange(
    parentTime,
    children?.map((child) => child.timeRange) ?? [],
    now,
  );
  return <Create {...rest} parent={parent} timeRange={timeRange.string} />;
};

const useOpenCreateChild = Modals.createPrompt<ranger.Key, CreateChildParams>(
  CreateChild,
);

/**
 * Returns a function that opens a dialog to create a child of a range, with a time
 * inside the range that its other children leave free. The dialog opens at once. When
 * the children are not in the cache, it shows the time of the parent until they load,
 * and keeps it if they do not load.
 */
export const useCreateChildModal = (): ((
  parent: ranger.Range,
) => Promise<ranger.Key | null>) => {
  const open = useOpenCreateChild();
  return ({ key, timeRange }) => open({ parent: key, parentTime: timeRange.string });
};
