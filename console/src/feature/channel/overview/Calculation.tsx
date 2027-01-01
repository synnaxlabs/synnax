// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { calculation, channel, status } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Arc, Calculation, Channel as PChannel, Flux } from "@synnaxlabs/pluto";
import { type CSSProperties, type ReactElement, type ReactNode, useState } from "react";

import { Channel } from "@/platform/channel";
import { Code } from "@/platform/code";
import { CSS } from "@/platform/css";
import { RecordPage } from "@/platform/record-page";

const path = PChannel.calculatedFormPath;
const operationPath = path.operations[0];

const TITLE_PROPS = { title: "Calculation", icon: <Icon.Calculation /> } as const;
const VALUE_CLASS = CSS.BE("record-page", "field-value");
const PLAIN_CLASS = CSS.cls(VALUE_CLASS, CSS.BE("channel-overview", "plain"));
const RESET_TRIGGER_PROPS = {
  "aria-label": "Reset channel",
  placeholder: "None",
} as const;

interface PartProps {
  name: string;
  children: ReactNode;
}

const Part = ({ name, children }: PartProps): ReactElement => (
  <RecordPage.Field name={<RecordPage.FieldName>{name}</RecordPage.FieldName>}>
    {children}
  </RecordPage.Field>
);

const ResetName = ({ channelKey }: { channelKey: channel.Key }): ReactElement => {
  const name = PChannel.useResultName({ key: channelKey });
  return (
    <Part name="Reset channel">
      <Text.Text overflow="fade" className={PLAIN_CLASS}>
        {Flux.isDeleted(name) ? PChannel.DELETED_TEXT : name.data}
      </Text.Text>
    </Part>
  );
};

const Operation = ({ op }: { op: calculation.Operation }): ReactElement => (
  <RecordPage.Fields>
    <Part name="Operation">
      <Text.Text className={PLAIN_CLASS}>{Channel.OPERATION_NAMES[op.type]}</Text.Text>
    </Part>
    {op.type !== "derivative" && op.duration != null && !op.duration.isZero && (
      <Part name="Window">
        <Text.Text className={PLAIN_CLASS}>{op.duration.toString()}</Text.Text>
      </Part>
    )}
    {op.type !== "derivative" && op.reset != null && (
      <ResetName channelKey={op.reset} />
    )}
  </RecordPage.Fields>
);

const EditedOperation = (): ReactElement => {
  const type = Form.useFieldValue<Channel.OperationType>(operationPath.type, {
    optional: true,
  });
  return (
    <RecordPage.Fields>
      <Part name="Operation">
        <Form.Field
          path={operationPath.type}
          showLabel={false}
          padHelpText={false}
          className={VALUE_CLASS}
        >
          {(p) => <Channel.SelectOperation {...p} />}
        </Form.Field>
      </Part>
      {Channel.resets(type) && (
        <>
          <Part name="Window">
            <Form.Field
              path={operationPath.duration}
              showLabel={false}
              helpText={Channel.WINDOW_HELP}
              className={VALUE_CLASS}
            >
              {(p) => (
                <div className={CSS.BE("channel-overview", "window")}>
                  <Channel.WindowInput {...p} />
                </div>
              )}
            </Form.Field>
          </Part>
          <Part name="Reset channel">
            <Form.Field
              path={operationPath.reset}
              showLabel={false}
              helpText={Channel.RESET_HELP}
              className={VALUE_CLASS}
            >
              {(p) => (
                <div className={CSS.BE("channel-overview", "reset")}>
                  <Channel.SelectReset {...p} triggerProps={RESET_TRIGGER_PROPS} grow />
                </div>
              )}
            </Form.Field>
          </Part>
        </>
      )}
    </RecordPage.Fields>
  );
};

const MIN_LINES = 3;
const MAX_LINES = 24;

interface EditorProps {
  channelKey: channel.Key;
  onClose: () => void;
}

/** The edit mode of the section. Nothing changes the channel before Save. */
const Editor = ({ channelKey, onClose }: EditorProps): ReactElement => {
  const {
    form,
    save,
    variant,
    status: stat,
  } = PChannel.useCalculatedForm({ query: { key: channelKey }, afterSave: onClose });
  const expression = Form.useFieldValue(path.expression, { ctx: form });
  const lines = Math.min(Math.max(expression.split("\n").length, MIN_LINES), MAX_LINES);
  return (
    <RecordPage.Section {...TITLE_PROPS}>
      <Form.Form<typeof PChannel.calculatedFormSchema> {...form}>
        <div
          className={CSS.BE("channel-overview", "code")}
          style={{ "--console-lines": lines } as CSSProperties}
        >
          <Form.Field path={path.expression} showLabel={false} padHelpText={false}>
            {(p) => (
              <Channel.ExpressionEditor
                {...p}
                stored
                autoFocus
                plain
                resource={channel.resourceID(channelKey)}
              />
            )}
          </Form.Field>
        </div>
        <div
          className={CSS.cls(
            CSS.BE("channel-overview", "operation"),
            CSS.BEM("channel-overview", "operation", "edit"),
          )}
        >
          <EditedOperation />
        </div>
        <Flex.Box
          x
          align="end"
          justify="end"
          className={CSS.BE("channel-overview", "footer")}
        >
          {variant === "error" && (
            <Status.Summary
              status={stat}
              center={false}
              className={CSS.BE("channel-overview", "failure")}
            />
          )}
          <Button.Button variant="text" onClick={onClose}>
            Cancel
          </Button.Button>
          <Button.Button
            variant="filled"
            command={Shortcut.SUBMIT_COMMAND}
            shortcut
            status={status.keepVariants(variant, "loading")}
            onClick={() => save()}
          >
            Save
          </Button.Button>
        </Flex.Box>
      </Form.Form>
    </RecordPage.Section>
  );
};

interface SectionProps {
  channelKey: channel.Key;
  calc: calculation.Calculation;
}

const Section = ({ channelKey, calc }: SectionProps): ReactElement => {
  const canEdit = Access.useUpdateGranted(calculation.resourceID(calc.key));
  const [editing, setEditing] = useState(false);
  if (editing)
    return <Editor channelKey={channelKey} onClose={() => setEditing(false)} />;
  const [op] = calc.operations;
  return (
    <RecordPage.Section
      {...TITLE_PROPS}
      actions={
        canEdit && (
          <Button.Button
            variant="text"
            size="small"
            textColor={9}
            tooltip="Edit calculation"
            tooltipLocation="left"
            onClick={() => setEditing(true)}
          >
            <Icon.Edit />
          </Button.Button>
        )
      }
    >
      <div className={CSS.BE("channel-overview", "code")}>
        <Code.Preview code={calc.expression} language={Arc.NAME} />
      </div>
      {op != null && (
        <div className={CSS.BE("channel-overview", "operation")}>
          <Operation op={op} />
        </div>
      )}
    </RecordPage.Section>
  );
};

interface CalculationSectionProps {
  ch: channel.Channel;
}

/**
 * The calculation that writes a channel. It reads as plain text until the user presses
 * Edit calculation.
 */
export const CalculationSection = ({
  ch,
}: CalculationSectionProps): ReactElement | null => {
  const { calculation: key } = ch.payload;
  const calc = Calculation.useResult(key == null ? null : { key }).data;
  return calc == null ? null : <Section channelKey={ch.key} calc={calc} />;
};
