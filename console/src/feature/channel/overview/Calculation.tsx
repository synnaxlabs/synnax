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
import { type ReactElement, type ReactNode, useState } from "react";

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
const PRIMARY_TRIGGER_PROPS = { "aria-label": "Primary input" } as const;

interface PartProps {
  name: string;
  children: ReactNode;
}

const Part = ({ name, children }: PartProps): ReactElement => (
  <RecordPage.Field name={<RecordPage.FieldName>{name}</RecordPage.FieldName>}>
    {children}
  </RecordPage.Field>
);

interface ChannelPartProps {
  name: string;
  channelKey: channel.Key;
}

const ChannelPart = ({ name, channelKey }: ChannelPartProps): ReactElement => {
  const result = PChannel.useResultName({ key: channelKey });
  return (
    <Part name={name}>
      <Text.Text overflow="fade" className={PLAIN_CLASS}>
        {Flux.isDeleted(result) ? PChannel.DELETED_TEXT : result.data}
      </Text.Text>
    </Part>
  );
};

const Operation = ({ op }: { op: calculation.Operation }): ReactElement => (
  <>
    <Part name="Operation">
      <Text.Text className={PLAIN_CLASS}>{Channel.OPERATION_NAMES[op.type]}</Text.Text>
    </Part>
    {op.type !== "derivative" && op.duration != null && !op.duration.isZero && (
      <Part name="Window">
        <Text.Text className={PLAIN_CLASS}>{op.duration.toString()}</Text.Text>
      </Part>
    )}
    {op.type !== "derivative" && op.reset != null && (
      <ChannelPart name="Reset channel" channelKey={op.reset} />
    )}
  </>
);

const EditedLines = (): ReactElement => {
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
          {(p) => <Channel.SelectOperation {...p} wrap />}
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
                <div className={CSS.BE("channel-overview", "channel")}>
                  <Channel.SelectReset {...p} triggerProps={RESET_TRIGGER_PROPS} grow />
                </div>
              )}
            </Form.Field>
          </Part>
        </>
      )}
      <Part name="Primary input">
        <Form.Field
          path={path.primary}
          showLabel={false}
          helpText={Channel.PRIMARY_HELP}
          padHelpText={false}
          className={VALUE_CLASS}
        >
          {(p) => (
            <div className={CSS.BE("channel-overview", "channel")}>
              <Channel.SelectPrimary {...p} triggerProps={PRIMARY_TRIGGER_PROPS} grow />
            </div>
          )}
        </Form.Field>
      </Part>
    </RecordPage.Fields>
  );
};

/** The inputs whose unit changed since the numbers of the expression were written. */
const Units = (): ReactElement => {
  const { set } = Form.useContext();
  const uses = Form.useFieldValue<channel.UnitUse[]>(path.units);
  return (
    <Channel.UnitUses
      uses={uses}
      onFollow={(key) =>
        set(
          path.units,
          uses.filter((u) => u.channel !== key),
        )
      }
      className={CSS.BE("channel-overview", "units")}
    />
  );
};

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
  return (
    <RecordPage.Section {...TITLE_PROPS}>
      <Channel.CalculatedForm {...form} resource={channel.resourceID(channelKey)}>
        <div className={CSS.BE("channel-overview", "code")}>
          <Form.Field path={path.expression} showLabel={false} padHelpText={false}>
            {(p) => <Channel.ExpressionEditor {...p} autoFocus plain />}
          </Form.Field>
        </div>
        <Units />
        <div
          className={CSS.cls(
            CSS.BE("channel-overview", "lines"),
            CSS.BEM("channel-overview", "lines", "edit"),
          )}
        >
          <EditedLines />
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
          <Button.Button
            variant="text"
            disabled={variant === "loading"}
            onClick={onClose}
          >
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
      </Channel.CalculatedForm>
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
  const {
    expression,
    operations: [op],
    primary,
  } = calc;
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
        <Code.Preview code={expression} language={Arc.NAME} />
      </div>
      {(op != null || primary != null) && (
        <div className={CSS.BE("channel-overview", "lines")}>
          <RecordPage.Fields>
            {op != null && <Operation op={op} />}
            {primary != null && (
              <ChannelPart name="Primary input" channelKey={primary} />
            )}
          </RecordPage.Fields>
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
