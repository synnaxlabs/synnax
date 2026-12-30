// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/window/Settings.css";

import { installation } from "@synnaxlabs/client/installation/internal";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Size } from "@synnaxlabs/x";
import { type PropsWithChildren, type ReactElement, useState } from "react";

import { Change } from "@/change";
import { Core } from "@/core";
import { CSS } from "@/css";
import { Native } from "@/native";
import { Card, Message } from "@/window/Card";
import { ErrorText } from "@/window/ErrorText";
import { Field, type FormProps, Note, Section } from "@/window/Field";
import { Network } from "@/window/Network";
import { Prompt } from "@/window/Prompt";

// In gigabytes. The Core takes a whole number of megabytes in 32 bits.
const RESERVES = { lower: 0, upper: 4294967 };

/** @returns whether the Core would stop saving at once with the new reserve. */
const isReserveTooLarge = (
  { diskReserve }: Core.Settings,
  { state }: Core.Snapshot,
): boolean =>
  diskReserve != null &&
  state?.disk != null &&
  diskReserve >= state.disk.free.megabytes;

const Reserve = ({ used, value, onChange }: FormProps): ReactElement | null => {
  const core = Native.useCore();
  const { diskReserve } = value;
  if (diskReserve == null) return null;
  let note: ReactElement | undefined;
  if (isReserveTooLarge(Core.diffSettings(used, value), core))
    note = (
      <Note status="error">
        {`The disk has only ${core.state?.disk?.free.toString("semantic")} free.`}
      </Note>
    );
  else if (diskReserve === 0)
    note = <Note status="warning">The data can then fill the whole disk.</Note>;
  return (
    <Field
      label="Free space to keep"
      description="The Core stops saving data below this"
      note={note}
    >
      <Input.Numeric
        aria-label="Free space to keep"
        className={CSS.BE("settings", "number")}
        value={Size.megabytes(diskReserve).gigabytes}
        onChange={(size) =>
          onChange({ diskReserve: Math.round(Size.gigabytes(size).megabytes) })
        }
        bounds={RESERVES}
        showDragHandle={false}
        unit="GB"
        endContent="GB"
      />
    </Field>
  );
};

interface CheckProps {
  label: string;
  description: string;
  note?: ReactElement;
  value?: boolean;
  onChange: (value: boolean) => void;
}

const Check = ({ value = false, onChange, ...rest }: CheckProps): ReactElement => (
  <Field {...rest}>
    <Input.Checkbox
      aria-label={rest.label}
      className={CSS.BE("settings", "check")}
      value={value}
      onChange={onChange}
    />
  </Field>
);

interface FolderProps {
  /** The path of the folder with the data of the Core. */
  data: string;
}

/** Where the data is. The save leaves it out, because a move is a change of its own. */
const Folder = ({ data }: FolderProps): ReactElement => {
  const { chooseFolder } = Native.useBridge();
  const core = Native.useCore();
  const { move, request } = core;
  let note: ReactElement | undefined;
  if (move != null && Core.isMoving(core))
    note = (
      <Change.Progress
        className={CSS.BE("settings", "note")}
        {...Core.measureMove(move)}
      />
    );
  else if (request?.change.type === "move")
    note = <Change.Failure center={false} className={CSS.BE("settings", "note")} />;
  return (
    <Field label="Folder" description={data} note={note}>
      <Button.Button
        disabled={Core.isWaiting(core) || !Core.isSettled(core)}
        onClick={chooseFolder}
      >
        Move…
      </Button.Button>
    </Field>
  );
};

const Form = ({ data, ...props }: FormProps & FolderProps): ReactElement => {
  const { value, onChange } = props;
  return (
    <>
      <Network {...props} />
      <Section title="Data">
        <Folder data={data} />
        <Reserve {...props} />
      </Section>
      <Section title="General">
        <Check
          label="Built-in Driver"
          description="Runs the hardware on this computer"
          value={value.driver}
          onChange={(driver) => onChange({ driver })}
        />
        <Check
          label="Updates from the Console"
          description="Lets a Synnax administrator update the Core"
          note={
            value.consoleUpdates && value.encryption === false ? (
              <Note status="warning">This needs TLS.</Note>
            ) : undefined
          }
          value={value.consoleUpdates}
          onChange={(consoleUpdates) => onChange({ consoleUpdates })}
        />
        <Check
          label="Detailed log"
          description="Adds detail, to find a problem"
          value={value.verbose}
          onChange={(verbose) => onChange({ verbose })}
        />
      </Section>
    </>
  );
};

/** Says why the page has no settings to change. */
const Unreadable = (): ReactElement => {
  const { state } = Native.useCore();
  const cause = state?.cause?.type === "config_invalid" ? state.cause : undefined;
  return (
    <>
      <Card>
        <Message color={9}>
          {cause == null
            ? "The Core did not report its settings. An administrator can change them in the settings file."
            : "The Core can't read its settings. An administrator must correct the settings file."}
        </Message>
      </Card>
      {cause != null && <ErrorText>{cause.message}</ErrorText>}
    </>
  );
};

interface HeadProps {
  close: () => void;
}

const Head = ({ close }: HeadProps): ReactElement => {
  const { platform, showSettings } = Native.useBridge();
  const windows = platform === "windows";
  return (
    <Flex.Box x align="center" gap="small" className={CSS.BE("settings", "head")}>
      <Button.Button
        variant="text"
        size="small"
        textColor={9}
        tooltip="Back"
        aria-label="Back"
        onClick={close}
      >
        <Icon.Arrow.Left />
      </Button.Button>
      <Text.Text level="h5" weight={500} color={11} grow>
        Settings
      </Text.Text>
      <Button.Button
        variant="text"
        size="small"
        textColor={9}
        onClick={showSettings}
        tooltip={windows ? "Open in Notepad" : "Show in Finder"}
      >
        {windows ? <Change.Shield /> : <Icon.Folder />}
        {windows ? "Open settings file" : "Show settings file"}
      </Button.Button>
    </Flex.Box>
  );
};

const Page = ({ close, children }: HeadProps & PropsWithChildren): ReactElement => (
  <div className={CSS.B("settings")}>
    <Head close={close} />
    {children}
  </div>
);

interface SummaryProps {
  changes: Core.Settings;
  saving: boolean;
}

/** What the page says beside its buttons. */
const Summary = ({ changes, saving }: SummaryProps): ReactElement => {
  const core = Native.useCore();
  const { variant, title } = Core.describe(core);
  if (Core.isMoving(core))
    return (
      <Text.Text level="small" status="warning" overflow="wrap">
        Save once the data has moved.
      </Text.Text>
    );
  if (variant === "loading")
    return <Status.Summary level="small" variant={variant} message={title} />;
  if (saving)
    return <Status.Summary level="small" variant="loading" message="Saving" />;
  if (core.condition === "held" && Core.mustRestart(changes))
    return (
      <Text.Text level="small" status="warning" overflow="wrap">
        An administrator stopped the Core. Start it first.
      </Text.Text>
    );
  const interrupted = Core.listInterrupted(core);
  if (interrupted.length > 0 && Core.mustRestart(changes))
    return (
      <Text.Text level="small" status="warning">
        Interrupts {installation.countRecordings(interrupted)}
      </Text.Text>
    );
  return (
    <Text.Text level="small" color={9}>
      Not saved yet
    </Text.Text>
  );
};

const START_AFTER: Core.Condition[] = ["held", "stopped", "crashed", "failed"];

export interface SettingsProps {
  /** What the person changed and did not save. */
  edits: Core.Settings;
  onEdit: (edits: Core.Settings) => void;
  close: () => void;
}

/** Changes the settings of the Core, with one question and one restart for all. */
export const Settings = ({ edits, onEdit, close }: SettingsProps): ReactElement => {
  const core = Native.useCore();
  // A Core that restarts has no state for a moment. The page then keeps the last one.
  const [last, setLast] = useState(core.state);
  if (core.state != null && core.state !== last) setLast(core.state);
  const state = core.state ?? last;
  const used = Core.readSettings(state);
  const [confirming, setConfirming] = useState(false);
  if (state == null || used == null)
    return (
      <Page close={close}>
        <Unreadable />
      </Page>
    );
  const changes = Core.diffSettings(used, edits);
  const changed = Object.keys(changes).length > 0;
  const restarts = Core.mustRestart(changes);
  const interrupted = Core.listInterrupted(core);
  const asks = restarts && interrupted.length > 0;
  if (confirming && !asks) setConfirming(false);
  const waiting = Core.isWaiting(core);
  const asked = core.request?.change.type === "set";
  const saving = waiting && asked;
  const change = { type: "set", ...changes } as const;
  const label = START_AFTER.includes(core.condition)
    ? "Save and start"
    : "Save and restart";

  if (confirming) {
    const stop = (): void => setConfirming(false);
    return (
      <Prompt
        icon={<Icon.Settings />}
        message={`Interrupt ${installation.countRecordings(interrupted)} to change the settings?`}
        detail={`Recording stops when the Core restarts.${installation.describeLeftStopped(interrupted)}`}
        activities={interrupted}
        onCancel={stop}
      >
        <Button.Button onClick={stop} autoFocus>
          Cancel
        </Button.Button>
        <Change.Button change={change} variant="filled" status="error" onAsk={stop}>
          Save and restart
        </Change.Button>
      </Prompt>
    );
  }

  const blocked =
    !changed ||
    isReserveTooLarge(changes, core) ||
    Core.describe(core).variant === "loading" ||
    Core.isMoving(core) ||
    (restarts && core.condition === "held");
  return (
    <Page close={close}>
      <div className={CSS.BE("settings", "page")}>
        <Form
          data={state.data}
          used={used}
          value={{ ...used, ...changes }}
          onChange={(next) => onEdit({ ...changes, ...next })}
        />
      </div>
      {(changed || saving) && (
        <div className={CSS.BE("settings", "foot")}>
          {asked && <Change.Failure center={false} />}
          <Flex.Box x align="center" justify="between" gap="medium">
            <Summary changes={changes} saving={saving} />
            <Flex.Box x gap="small" className={CSS.BE("settings", "actions")}>
              <Button.Button disabled={waiting || !changed} onClick={() => onEdit({})}>
                Discard
              </Button.Button>
              {asks ? (
                <Button.Button
                  variant="filled"
                  disabled={waiting || blocked}
                  onClick={() => setConfirming(true)}
                >
                  {label}
                </Button.Button>
              ) : (
                <Change.Button change={change} variant="filled" disabled={blocked}>
                  {restarts || !changed ? label : "Save"}
                </Change.Button>
              )}
            </Flex.Box>
          </Flex.Box>
        </div>
      )}
    </Page>
  );
};
