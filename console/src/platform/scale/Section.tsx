// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/scale/Section.css";

import { type channel, resource, type scale, task } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Channel, Scale } from "@synnaxlabs/pluto";
import { type closedBounds, deep, strings, uuid } from "@synnaxlabs/x";
import { type ReactElement, useEffect, useState } from "react";

import { CSS } from "@/platform/css";
import { Editor } from "@/platform/scale/Editor";
import { LiveValue } from "@/platform/scale/LiveValue";
import { OpenInLibrary } from "@/platform/scale/OpenInLibrary";
import { Task } from "@/platform/task";

const CLASS = "scale-section";

const DEFAULT_RANGE: closedBounds.ClosedBounds = { lower: 0, upper: 10 };

interface FactsProps {
  scale: scale.Scale;
  /** How many other inputs of the task use the scale. */
  otherInputs: number;
}

/** Which sensor the scale is for, when its calibration is due, and what shares it. */
const Facts = ({ scale: s, otherInputs }: FactsProps): ReactElement | null => {
  const key = Task.useKey();
  const due = Scale.useDue(s);
  const self = key == null ? null : resource.idToString(task.resourceID(key));
  const otherTasks = (s.uses ?? []).filter(
    (use) => resource.idToString(use) !== self,
  ).length;
  const sharing = [
    ...(otherInputs > 0 ? [strings.count(otherInputs, "other input")] : []),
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

interface DiscardProps {
  scale: scale.Key;
  onDone: () => void;
}

/** Deletes a scale that the user created here and left, once no task uses it. */
const Discard = ({ scale: key, onDone }: DiscardProps): null => {
  const { data } = Scale.useResult({ key, includeUses: true });
  const { update: remove } = Scale.useDelete();
  const unused = data?.uses?.length === 0;
  useEffect(() => {
    if (!unused) return;
    remove(key);
    onDone();
  }, [unused, key]);
  return null;
};

export interface SectionProps {
  /** The scale of the input. */
  path: deep.Target<scale.Key | undefined>;
  /** The channel that the input writes, or 0 while it has none. */
  channel: channel.Key;
  /** The name of the channel until it exists. A new scale takes the channel's name. */
  defaultName: string;
  /** The unit that the input reads in, or empty when nobody knows it. */
  unit?: string;
  /** The readings that the input can give, for the two points of a new scale. */
  range?: closedBounds.ClosedBounds;
  /** The scale of each input of the task that has one. */
  scales: scale.Key[];
}

/**
 * How the reading of an input becomes the value of its channel. The fields of the scale
 * save to the scale itself. The header shows the newest value while the task runs.
 */
export const Section = ({
  path,
  channel,
  defaultName,
  unit = "",
  range = DEFAULT_RANGE,
  scales,
}: SectionProps): ReactElement => {
  const { set, remove } = Form.useContext();
  const handleError = Status.useErrorHandler();
  const picked = Form.useFieldValue(path, { optional: true }) ?? undefined;
  const isRunning = Task.useIsRunning();
  const isPreview = Task.useIsPreview();
  const isDrifted = Task.useDrifted();
  const { data: main } = Channel.useResult(channel === 0 ? null : { key: channel });
  const result = Scale.useResult(
    picked == null ? null : { key: picked, includeUses: true },
  );
  const { updateAsync: create } = Scale.useCreate();
  // The scale that the user created here, as it was created.
  const [created, setCreated] = useState<Scale.Draft & { key: scale.Key }>();
  const [discarded, setDiscarded] = useState<scale.Key>();
  const current = picked == null ? undefined : result.data;
  const handleChange = (next?: scale.Key): void => {
    // A new scale that nobody edited is not worth keeping.
    if (created != null && created.key === picked && current != null) {
      const { uses: _, ...now } = current;
      if (deep.equal(now, created)) setDiscarded(created.key);
    }
    if (next == null) remove(path);
    else set(path, next);
  };
  const handleCreate = (term: string): void =>
    handleError(async () => {
      const name = term === "" ? (main?.name ?? defaultName) : term;
      const next = { key: uuid.create(), ...Scale.createDraft(name, unit, range) };
      if ((await create(next)) === false) return;
      handleChange(next.key);
      setCreated(next);
    }, "Failed to create scale");
  let problem: Pick<Input.ItemProps, "helpText" | "status"> = {};
  if (picked != null && result.variant === "error")
    problem = { status: "error", helpText: result.status.message };
  else if (current != null && !Scale.fits(current, unit))
    problem = {
      status: "warning",
      helpText: `${current.name} takes ${current.inputUnit}, but this input reads ${unit}`,
    };
  // Until a redeploy, the value can come from another scale, in another unit.
  const valueUnit = isDrifted ? "" : (current?.outputUnit ?? unit);
  return (
    <Form.Section
      title="Scaling"
      actions={
        isRunning &&
        channel !== 0 && <LiveValue key={channel} channel={channel} unit={valueUnit} />
      }
    >
      <Input.Item label="Scale" padHelpText={false} {...problem}>
        <Flex.Box x align="center" gap="small" className={CSS.BE(CLASS, "picker")}>
          <Scale.Picker
            value={picked}
            onChange={handleChange}
            onCreate={handleCreate}
            inputUnit={unit}
            preview={isPreview}
          />
          {picked != null && <OpenInLibrary scale={picked} />}
        </Flex.Box>
        {current != null && (
          <Facts
            scale={current}
            otherInputs={scales.filter((key) => key === picked).length - 1}
          />
        )}
      </Input.Item>
      {current != null && (
        <Editor
          key={current.key}
          scale={current.key}
          autoFocus={current.key === created?.key}
        />
      )}
      {discarded != null && (
        <Discard
          key={discarded}
          scale={discarded}
          onDone={() => setDiscarded(undefined)}
        />
      )}
    </Form.Section>
  );
};
