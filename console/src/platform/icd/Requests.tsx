// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/icd/Requests.css";

import { bus, icd } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import type { Status } from "@synnaxlabs/lyra/status";
import { ICD as PICD } from "@synnaxlabs/pluto";
import { deep, type payload } from "@synnaxlabs/x";
import type { ReactElement, RefObject } from "react";

import { CSS } from "@/platform/css";
import { useRequiredIdentifier } from "@/platform/icd/Details";
import { type FormatForm, useFormats } from "@/platform/icd/Formats";
import { FormattedInput } from "@/platform/icd/FormattedField";
import { availableName } from "@/platform/icd/inferred";
import { OpenInEditor } from "@/platform/icd/OpenInEditor";
import { OpenValues } from "@/platform/icd/OpenValues";
import { RepliesField } from "@/platform/icd/Replies";
import { removeMessage } from "@/platform/icd/sources";
import { formatTyped, mergeTyped, parseTyped } from "@/platform/icd/typed";
import { request, statusOf } from "@/platform/icd/write/write";
import { Task } from "@/platform/task";

const ENTRIES = deep.path<{ config: { entries: bus.ReadEntry[] } }>().config.entries;

/**
 * @returns how many reads, start requests, and requests of entries use the message of
 * an ICD.
 */
const uses = (
  entries: bus.ReadEntry[],
  icdKey: icd.Key,
  message: icd.MessageKey,
): number =>
  entries
    .filter((e) => e.icd === icdKey)
    .reduce(
      (n, e) =>
        n +
        e.messages.filter((r) => r.message === message).length +
        (e.startRequest?.message === message ? 1 : 0) +
        e.requests.filter((r) => r.message.message === message).length,
      0,
    );

type RowKind = "start" | "request" | "new";

const SELECT_PLACEHOLDERS: Record<RowKind, string> = {
  start: "None",
  request: "None",
  new: "Pick a message",
};

interface RequestRowProps {
  /** The label of the row, such as "Request 2". */
  label: string;
  kind: RowKind;
  /** The key of the entry. */
  entry: string;
  icdKey: icd.Key;
  /** The open form of the ICD of the entry. */
  form: FormatForm;
  /** The format of a message that typed bytes make. */
  format: payload.Format;
  /** The write of the request in the task form. Absent when the row holds none. */
  path?: deep.Path<icd.WriteMessage>;
  /** The write of the request. Absent when the row holds none. */
  value?: icd.WriteMessage;
  /** Called with the write of the row, or undefined when it is cleared. */
  onChange: (value: icd.WriteMessage | undefined) => void;
  /** The key of each message that the task made. */
  made: RefObject<Set<string>>;
  /** The rate field of a request. */
  rate?: ReactElement;
  /** The status that the Core gives the request. */
  status?: Status.Crude;
}

/**
 * A request of an entry: an ICD message to pick, and the bytes that it sends. Typed
 * bytes change the bytes of the request's message, for every task that sends it, when
 * no other read or request of the task uses the message. Otherwise they give the
 * request a message that sends them. A message that the task made leaves its ICD once
 * no entry uses it.
 */
const RequestRow = ({
  label,
  kind,
  entry,
  icdKey,
  form,
  format,
  path,
  value,
  onChange,
  made,
  rate,
  status,
}: RequestRowProps): ReactElement => {
  const ctx = PForm.useContext();
  const isPreview = Task.useIsPreview();
  const messages = PForm.useFieldValue(PICD.formPath.messages, { ctx: form });
  const identifier = useRequiredIdentifier();
  const message = messages.find(({ key }) => key === value?.message);
  const typed = message == null ? null : formatTyped(message.payload, identifier);
  const set = (next: icd.WriteMessage | undefined) => {
    const left = value?.message;
    onChange(next);
    if (left == null || left === next?.message || !made.current.has(left)) return;
    if (uses(ctx.get(ENTRIES).value, icdKey, left) > 0) return;
    made.current.delete(left);
    removeMessage(form, left);
  };
  const handlePick = (key: icd.MessageKey | null) => {
    const picked = messages.find((m) => m.key === key);
    set(picked == null ? undefined : request(picked));
  };
  const handleType = (bytes: icd.Payload | undefined) => {
    if (bytes == null) return set(undefined);
    // Typed bytes change a message in place only when no other read or request of the
    // task uses it, so they never change what another part of the task sends.
    if (
      message != null &&
      typed != null &&
      uses(ctx.get(ENTRIES).value, icdKey, message.key) === 1
    ) {
      form.set(
        PICD.formPath.messages[message.key].payload,
        mergeTyped(message.payload, bytes),
      );
      return;
    }
    const text = formatTyped(bytes, identifier);
    const same = messages.find(
      (m) =>
        m.payload.format === bytes.format &&
        formatTyped(m.payload, identifier) === text,
    );
    if (same != null) return set(request(same));
    const reads = ctx.get(ENTRIES[entry].messages).value;
    const created = icd.messageZ.parse({
      name: availableName(kind === "start" ? "Start request" : "Request", messages),
      payload: bytes,
      // No request waits for the answer to a start request.
      replies:
        message?.replies ??
        (kind !== "start" && reads.length === 1 ? [reads[0].message] : []),
      replyTime: message?.replyTime,
    });
    form.insert(PICD.formPath.messages, created, messages.at(-1)?.key);
    made.current.add(created.key);
    set(request(created));
  };
  return (
    <>
      <Input.Item
        label={label}
        padHelpText={false}
        helpText={status?.message}
        status={status?.variant}
      >
        <Flex.Box x align="center">
          <Select.Simple<icd.MessageKey>
            resourceName="message"
            value={value?.message}
            onChange={handlePick}
            allowNone={kind === "start"}
            preview={isPreview}
            shrink={0}
            triggerProps={{
              placeholder: SELECT_PLACEHOLDERS[kind],
              "aria-label": `${label} message`,
            }}
          >
            {messages.map(({ key, name }) => (
              <Select.Item key={key} itemKey={key}>
                {name}
              </Select.Item>
            ))}
          </Select.Simple>
          {message != null && (
            <OpenInEditor icdKey={icdKey} message={message.key} iconOnly />
          )}
          {(message == null || typed != null) && (
            <FormattedInput<icd.Payload>
              label={`${label} bytes`}
              showLabel={false}
              value={message?.payload}
              onChange={handleType}
              placeholder="None"
              optional
              preview={isPreview}
              format={(p) => formatTyped(p, identifier) ?? ""}
              parse={(text) =>
                parseTyped(message?.payload.format ?? format, text, identifier)
              }
            />
          )}
          {rate}
          {kind === "request" && !isPreview && (
            <Button.Button
              variant="text"
              size="small"
              tooltip={`Remove ${label.toLowerCase()}`}
              aria-label={`Remove ${label.toLowerCase()}`}
              onClick={() => set(undefined)}
            >
              <Icon.Close />
            </Button.Button>
          )}
        </Flex.Box>
      </Input.Item>
      {message != null && path != null && typed == null && (
        <OpenValues path={path} message={message} />
      )}
      {message != null && kind === "request" && (
        <RepliesField message={message.key} ctx={form} />
      )}
    </>
  );
};

export interface RequestsProps {
  /** The key of the entry. */
  entry: string;
  /** The format of a message that typed bytes make. */
  format: payload.Format;
  /** The key of each message that the task made. */
  made: RefObject<Set<string>>;
}

/**
 * The start request of an entry, which the task sends each time the connection opens,
 * and the requests that it sends at their rates, one at a time. Each request is an ICD
 * message: a user picks one, or types the bytes to send, which makes one.
 */
export const Requests = ({
  entry,
  format,
  made,
}: RequestsProps): ReactElement | null => {
  const ctx = PForm.useContext();
  const isPreview = Task.useIsPreview();
  const path = ENTRIES[entry];
  const icdKey = PForm.useFieldValue(path.icd);
  const start = PForm.useFieldValue(path.startRequest, { optional: true });
  const requests = PForm.useFieldValue(path.requests);
  const startStatuses = PForm.useStatuses(path.startRequest);
  const requestStatuses = PForm.useStatuses(path.requests);
  const form = useFormats().get(icdKey);
  if (form == null) return null;
  const shared = { entry, icdKey, form, format, made };
  const list = PForm.fieldListUtils(ctx, path.requests);
  return (
    <PForm.Section title="Requests">
      <RequestRow
        {...shared}
        label="Start request"
        kind="start"
        path={start == null ? undefined : deep.present(path.startRequest)}
        value={start ?? undefined}
        status={statusOf(startStatuses, deep.present(path.startRequest))}
        onChange={(write) => ctx.set(path.startRequest, write)}
      />
      {requests.map(({ key, message }, i) => {
        const label = `Request ${i + 1}`;
        return (
          <RequestRow
            key={key}
            {...shared}
            label={label}
            kind="request"
            path={path.requests[key].message}
            value={message}
            status={statusOf(requestStatuses, path.requests[key].message)}
            onChange={(write) => {
              if (write == null) list.remove(key);
              else ctx.set(path.requests[key].message, write);
            }}
            rate={
              <div className={CSS.BE("request", "rate")}>
                <PForm.NumericField
                  path={path.requests[key].rate}
                  label="Rate"
                  showLabel={false}
                  showHelpText={false}
                  inputProps={{
                    endContent: "Hz",
                    "aria-label": `${label} rate`,
                    className: CSS.BE("request", "rate-input"),
                  }}
                />
              </div>
            }
          />
        );
      })}
      {!isPreview && (
        <RequestRow
          {...shared}
          label="Add request"
          kind="new"
          onChange={(write) => {
            if (write != null) list.push(bus.requestZ.parse({ message: write }));
          }}
        />
      )}
    </PForm.Section>
  );
};
