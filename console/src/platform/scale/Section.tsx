// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/scale/Section.css";

import { channel, resource, type scale, status, task } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Channel, Scale, Synnax } from "@synnaxlabs/pluto";
import { type closedBounds, curve, DataType, deep, strings } from "@synnaxlabs/x";
import { type ReactElement, useEffect, useState } from "react";

import { CSS } from "@/platform/css";
import { Editor } from "@/platform/scale/Editor";
import {
  LiveValue,
  type LiveValueProps,
  type NextScale,
} from "@/platform/scale/LiveValue";
import { OpenInLibrary } from "@/platform/scale/OpenInLibrary";
import { Tare } from "@/platform/scale/Tare";
import { Task } from "@/platform/task";

const CLASS = "scale-section";

const DEFAULT_RANGE: closedBounds.ClosedBounds = { lower: 0, upper: 10 };

interface FactsProps {
  scale: scale.Scale;
  /** How many other channels of the task use the scale. */
  otherChannels: number;
}

/** Which sensor the scale is for, when its calibration is due, and what shares it. */
const Facts = ({ scale: s, otherChannels }: FactsProps): ReactElement | null => {
  const key = Task.useKey();
  const due = Scale.useDue(s);
  const self = key == null ? null : resource.idToString(task.resourceID(key));
  const otherTasks = (s.uses ?? []).filter(
    (use) => resource.idToString(use) !== self,
  ).length;
  const sharing = [
    ...(otherChannels > 0 ? [strings.count(otherChannels, "other channel")] : []),
    ...(otherTasks > 0 ? [strings.count(otherTasks, "other task")] : []),
  ];
  if (s.serialNumber === "" && due == null && sharing.length === 0) return null;
  return (
    <Flex.Box x wrap empty className={CSS.BE(CLASS, "facts")}>
      {s.serialNumber !== "" && (
        <Text.Text level="small" color={9}>
          Serial number {s.serialNumber}
        </Text.Text>
      )}
      {due != null && (
        <Text.Text level="small" color={9} status={due.overdue ? "warning" : undefined}>
          {due.overdue ? `Calibration was due ${due.date}` : `Due ${due.date}`}
        </Text.Text>
      )}
      {sharing.length > 0 && (
        <Text.Text level="small" color={9}>
          Shared with {strings.naturalLanguageJoin(sharing)}
        </Text.Text>
      )}
    </Flex.Box>
  );
};

/** @returns whether nothing uses a scale and nobody edited it since its create. */
const isStray = ({ uses, ...now }: scale.Scale, created: scale.Scale): boolean =>
  uses?.length === 0 && deep.equal(now, created);

interface RemoveUnitProps {
  channel: channel.Channel;
}

/**
 * Offers to take the unit off a channel. A deploy keeps it, since it cannot know that
 * the unit came from a scale that the user removed.
 */
const RemoveUnit = ({ channel: ch }: RemoveUnitProps): ReactElement | null => {
  const taskKey = Task.useKey();
  const canEdit = Access.useUpdateGranted(channel.resourceID(ch.key));
  const { update, variant } = Channel.useEdit({
    // The Core refuses the change until it holds the edit that drops the scale.
    beforeUpdate: async ({ client, data }) => {
      if (taskKey != null) await client.tasks.settled(taskKey);
      return data;
    },
  });
  if (!canEdit || ch.unit === "") return null;
  return (
    <Input.Item label="Unit" padHelpText={false}>
      <Flex.Box x align="center" gap="medium" className={CSS.BE(CLASS, "unit")}>
        <Text.Text level="small" color={9}>
          New samples are still in {ch.unit}
        </Text.Text>
        <Button.Button
          size="small"
          variant="outlined"
          status={status.keepVariants(variant, "loading")}
          onClick={() => update({ key: ch.key, unit: "" })}
        >
          Remove unit
        </Button.Button>
      </Flex.Box>
    </Input.Item>
  );
};

interface DiscardProps {
  /** The scale, as it was created. */
  created: scale.Scale;
  onDone: () => void;
}

/**
 * Deletes a scale that the user created here and left, once no task uses it. An edit
 * from anywhere keeps the scale.
 */
const Discard = ({ created, onDone }: DiscardProps): null => {
  const { key } = created;
  const { data } = Scale.useResult({ key, includeUses: true });
  const { update: remove } = Scale.useDelete();
  const stray = data != null && isStray(data, created);
  useEffect(() => {
    if (!stray) return;
    remove(key);
    onDone();
  }, [stray, key]);
  return null;
};

/** Where a task keeps what the section edits. */
export interface Paths {
  /** The scale of the input or output. */
  path: deep.Target<scale.Key | undefined>;
  /** Where the input saves its raw readings. Absent for an output. */
  rawPath?: deep.Target<scale.RawReadings | undefined>;
}

/** Turns raw readings on, and names the channel that saves them. */
const RawReadings = ({ rawPath }: Required<Pick<Paths, "rawPath">>): ReactElement => {
  const { set, remove } = Form.useContext();
  const raw = Form.useFieldValue(rawPath, { optional: true }) ?? undefined;
  const isPreview = Task.useIsPreview();
  // A box that is cleared and checked again keeps its channel.
  const [last, setLast] = useState<scale.RawReadings>({ channel: 0 });
  const handleChange = (save: boolean): void => {
    if (save) return set(rawPath, last);
    if (raw != null) setLast(raw);
    remove(rawPath);
  };
  return (
    <Input.Item label="Save raw reading" padHelpText={false}>
      <Flex.Box x align="center" gap="medium" className={CSS.BE(CLASS, "raw")}>
        <Input.Checkbox
          value={raw != null}
          onChange={handleChange}
          preview={isPreview}
        />
        {raw != null && (
          <Task.ChannelName
            channel={raw.channel}
            path={deep.present(rawPath).channel}
            level="p"
            color={10}
          />
        )}
      </Flex.Box>
    </Input.Item>
  );
};

interface LiveInputProps
  extends Omit<LiveValueProps, "raw">, Required<Pick<Paths, "rawPath">> {}

/** The live value of an input, after its raw reading when the task saves it. */
const LiveInput = ({ rawPath, ...rest }: LiveInputProps): ReactElement => {
  const { channel: raw = 0 } = Form.useFieldValue(rawPath, { optional: true }) ?? {};
  return <LiveValue key={raw} raw={raw === 0 ? undefined : raw} {...rest} />;
};

export interface SectionProps extends Paths {
  /** Holds the channel of the input, or the command channel of the output. */
  channelPath: deep.Target<channel.Key>;
  /** The channel that holds the state of an output. The header shows its value. */
  stateChannel?: channel.Key;
  /** The unit of the signal before the scale, or empty when nobody knows it. */
  unit?: string;
  /** The values that the signal can take, for the two points of a new scale. */
  range?: closedBounds.ClosedBounds;
  /** The scale of each channel of the task that has one. */
  scales: scale.Key[];
  /** The task can tare its float channels. */
  tareable?: boolean;
  /** The task skips the channel, so the user can clear its tare but not take one. */
  skipped?: boolean;
  /**
   * Where the task keeps the data type of a channel that a deploy creates. The first
   * scale sets it to float64, so the channel keeps the fraction of its values.
   */
  dataTypePath?: deep.Target<string | undefined>;
}

/**
 * How the raw reading of an input becomes the value of its channel, or how a command
 * becomes the signal of an output. The fields of the scale save to the scale itself.
 * The header shows the newest value while the task runs, and the raw reading behind it
 * when the task saves it.
 */
export const Section = ({
  path,
  rawPath,
  channelPath,
  stateChannel,
  unit = "",
  range = DEFAULT_RANGE,
  scales,
  tareable = false,
  skipped = false,
  dataTypePath,
}: SectionProps): ReactElement => {
  const client = Synnax.use();
  const taskKey = Task.useKey();
  const { set, remove } = Form.useContext();
  const channelKey = Form.useFieldValue(channelPath);
  const planned = Task.usePlannedChannelName(channelPath);
  const picked = Form.useFieldValue(path, { optional: true }) ?? undefined;
  const isRunning = Task.useIsRunning();
  const isPreview = Task.useIsPreview();
  const isDrifted = Task.useDrifted();
  const tare = Form.useFieldValue(Task.formPath.tares).find(
    (t) => t.channel === channelKey,
  );
  const { data: main } = Channel.useResult(
    channelKey === 0 ? null : { key: channelKey },
  );
  const result = Scale.useResult(
    picked == null ? null : { key: picked, includeUses: true },
  );
  // The scale that the user created here, as it was created.
  const [created, setCreated] = useState<scale.Scale>();
  const [discarded, setDiscarded] = useState<scale.Scale>();
  // The channel whose scale the user removed here.
  const [cleared, setCleared] = useState<channel.Key>();
  const current = picked == null ? undefined : result.data;
  // The Core refuses to delete a scale until it holds the edit that drops it.
  const discard = async (s: scale.Scale): Promise<void> => {
    if (client == null || taskKey == null) return;
    await client.tasks.settled(taskKey);
    setDiscarded(s);
  };
  const handleChange = (next?: scale.Key): void => {
    setCleared(next == null ? channelKey : undefined);
    if (next == null) remove(path);
    else {
      set(path, next);
      if (picked == null && dataTypePath != null)
        set(dataTypePath, DataType.FLOAT64.toString());
    }
    if (created != null && created.key === picked) void discard(created);
  };
  const { update: create } = Scale.useCreate({
    afterSuccess: ({ data }) => {
      handleChange(data.key);
      setCreated(data);
    },
  });
  const handleCreate = (term: string): void => {
    const mainName = main == null ? "" : channel.displayName(main);
    const source = term || mainName || planned || "";
    const name = strings.trimSpace(source) || "Untitled";
    create(Scale.createDraft(name, unit, range));
  };
  const isMismatched = current != null && !Scale.fits(current, unit);
  let problem: Pick<Input.ItemProps, "helpText" | "status"> = {};
  if (picked != null && result.variant === "error")
    problem = { status: "error", helpText: result.status.message };
  else if (isMismatched)
    problem = {
      status: "warning",
      helpText: `${current.name} takes ${current.rawUnit}, but this signal is in ${unit}`,
    };
  // Until a redeploy, the value can come from another scale, in another unit.
  const units = isDrifted
    ? { unit: "" }
    : {
        unit: current?.scaledUnit ?? unit,
        rawUnit: unit === "" ? current?.rawUnit : unit,
      };
  let next: NextScale | undefined;
  if (isDrifted && picked == null) next = { unit };
  else if (isDrifted && current != null && !isMismatched) {
    // A curve that the user is still typing gives no value.
    const { data } = curve.curveZ.safeParse(current.curve);
    if (data != null) next = { curve: data, unit: current.scaledUnit };
  }
  const shown = stateChannel ?? channelKey;
  const live = { channel: shown, ...units };
  return (
    <Form.Section
      title="Scaling"
      actions={
        isRunning &&
        shown !== 0 &&
        (rawPath == null ? (
          <LiveValue key={shown} {...live} />
        ) : (
          <LiveInput
            key={shown}
            rawPath={rawPath}
            next={next}
            tare={tare?.offset}
            {...live}
          />
        ))
      }
    >
      <Input.Item label="Library scale" padHelpText={false} {...problem}>
        <Flex.Box x align="center" gap="small" className={CSS.BE(CLASS, "picker")}>
          <Scale.Picker
            value={picked}
            onChange={handleChange}
            onCreate={handleCreate}
            rawUnit={unit}
            preview={isPreview}
          />
          {picked != null && <OpenInLibrary scale={picked} />}
        </Flex.Box>
        {current != null && (
          <Facts
            scale={current}
            otherChannels={scales.filter((key) => key === picked).length - 1}
          />
        )}
      </Input.Item>
      {cleared === channelKey && picked == null && unit === "" && main != null && (
        <RemoveUnit channel={main} />
      )}
      {current != null && (
        <Editor
          key={current.key}
          scale={current.key}
          autoFocus={current.key === created?.key}
          rawUnitUnknown={unit === ""}
        />
      )}
      {tareable && main?.dataType.isFloat === true && (
        <Tare channel={main.key} tare={tare} unit={units.unit} skipped={skipped} />
      )}
      {rawPath != null && <RawReadings key={channelKey} rawPath={rawPath} />}
      {discarded != null && (
        <Discard
          key={discarded.key}
          created={discarded}
          onDone={() => setDiscarded(undefined)}
        />
      )}
    </Form.Section>
  );
};
