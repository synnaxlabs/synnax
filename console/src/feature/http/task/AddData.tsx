// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/http/task/AddData.css";

import { type http, type icd, status } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { type json, math } from "@synnaxlabs/x";
import pluralize from "pluralize";
import { type ReactNode, useEffect, useRef, useState } from "react";

import { Server } from "@/feature/http/server";
import { httpOf, messageName } from "@/feature/http/task/request";
import { CSS } from "@/platform/css";
import { ICD } from "@/platform/icd";
import { Modals } from "@/platform/modals";

/** A JSON message that an endpoint reads. */
export interface HeldMessage {
  /** The position of the read of the message in the reads of the endpoint. */
  read: number;
  name: string;
  match?: icd.JSONMatch;
  /** The pointers of the fields of the message that the endpoint reads. */
  pointers: string[];
}

/** An endpoint whose response Add data shows, with the request that it sends. */
export interface Source extends Server.SampleRequest {
  key: string;
  /** The JSON messages that the endpoint reads, in the order of its reads. */
  messages: HeldMessage[];
}

/** The values picked from the response of one endpoint. */
export interface Addition {
  /** The position of the read of the endpoint whose message takes the values. */
  read: number;
  fields: json.InferredField[];
  /** The pointer of the timestamp that indexes the values. */
  index?: string;
}

/** What Add data adds to each endpoint, by the key of the endpoint. */
export type Additions = Map<string, Addition>;

export interface Params {
  device: http.server.Server;
  sources: Source[];
  /** The key of the endpoint whose response shows first. */
  initial: string;
}

/** @returns the name of an endpoint, such as `GET /status`. */
const nameOf = ({ message }: Pick<Server.SampleRequest, "message">): string =>
  messageName(httpOf(message));

type Sampled =
  | { variant: "loading" }
  | { variant: "success"; data: icd.ShapesResponse }
  | { variant: "error"; status: status.Status };

const NOT_JSON =
  "The response is not JSON, so it has no values to pick. Add fields by hand.";
const NO_VALUES = "The response has no values to pick. Add fields by hand.";

const NO_MESSAGE: ICD.Picker.Block = {
  note: "No message of the endpoint takes this response. Add a message that does.",
  lock: { checked: false, label: "No message" },
};

/** What the endpoint takes of the shape of its response. */
interface Taken {
  /** The pointers that the message of the response reads. */
  pointers: Set<string>;
  /** The position of the read of the message of the response. */
  read?: number;
  /** Why a pick cannot take the values of the response. */
  block?: ICD.Picker.Block;
}

const takenOf = ({ messages }: Source, shape: json.Shape): Taken => {
  const route = ICD.route(shape, messages, ({ pointers }) => pointers);
  const { message } = route;
  if (message == null)
    return { pointers: new Set(), block: ICD.Picker.blockOf(route) ?? NO_MESSAGE };
  return { pointers: new Set(message.pointers), read: message.read };
};

/**
 * @returns the pointer of the timestamp that a pick takes with it. A message that reads
 * fields keeps its index.
 */
const indexOf = (shape: json.Shape, taken: Taken): string | undefined =>
  taken.pointers.size === 0 ? shape.index : undefined;

/**
 * @returns the index that a pick takes only with other values. A response whose only
 * value is its index can pick the index alone.
 */
const lockedIndex = (shape: json.Shape, taken: Taken): string | undefined =>
  shape.fields.length > 1 ? indexOf(shape, taken) : undefined;

/** @returns the pointers of the fields of the shape that a pick can take. */
const freePointers = (shape: json.Shape, taken: Taken): string[] => {
  if (taken.block != null) return [];
  const locked = lockedIndex(shape, taken);
  return shape.fields
    .map(({ pointer }) => pointer)
    .filter((p) => p !== locked && !taken.pointers.has(p));
};

/** @returns what a pick of pointers adds, or undefined when it adds nothing. */
const additionOf = (
  shape: json.Shape,
  taken: Taken,
  pointers: Iterable<string>,
): Addition | undefined => {
  const locked = lockedIndex(shape, taken);
  const picked = new Set([...pointers].filter((p) => p !== locked));
  if (picked.size === 0 || taken.read == null) return undefined;
  const index = indexOf(shape, taken);
  return {
    read: taken.read,
    index,
    fields: shape.fields.filter(
      ({ pointer }) => picked.has(pointer) || pointer === index,
    ),
  };
};

/**
 * @returns the number of values that an addition picks, without its index unless the
 * index is its only value.
 */
const countOf = ({ fields, index }: Addition): number =>
  fields.length === 1 ? 1 : fields.filter(({ pointer }) => pointer !== index).length;

interface ResponseValuesProps {
  source: Source;
  response: icd.ShapesResponse;
  value: Addition | undefined;
  onChange: (value: Addition | undefined) => void;
}

/** The values of the response of an endpoint, to pick from. */
const ResponseValues = ({ source, response, value, onChange }: ResponseValuesProps) => {
  const sample = response.samples.at(0);
  const shape = response.shapes.at(0);
  const note = sample?.truncated === true ? "Shown in part" : undefined;
  if (shape == null || shape.fields.length === 0)
    return (
      <>
        <ICD.Picker.PaneHeader title={nameOf(source)} note={note} />
        <ICD.Picker.Notice message={sample?.format === "json" ? NO_VALUES : NOT_JSON} />
        {sample != null && (
          <pre className={CSS.BE("http-add-data", "payload")}>{sample.payload}</pre>
        )}
      </>
    );
  const taken = takenOf(source, shape);
  const locked = lockedIndex(shape, taken);
  const free = freePointers(shape, taken);
  const picked = value == null ? [] : value.fields.map(({ pointer }) => pointer);
  const values = shape.fields.map((f): ICD.Picker.Value => {
    let lock: ICD.Picker.Lock | undefined;
    if (taken.block != null) lock = taken.block.lock;
    else if (f.pointer === locked) lock = ICD.Picker.INDEX;
    else if (taken.pointers.has(f.pointer)) lock = ICD.Picker.TAKEN;
    return {
      key: f.pointer,
      name: f.pointer === "" ? "Whole response" : f.pointer,
      sample: f.sample,
      dataType: ICD.VALUE_TYPES[ICD.readKind(f)],
      lock,
    };
  });
  return (
    <>
      <ICD.Picker.PaneHeader
        title={nameOf(source)}
        note={note}
        free={free.length}
        picked={value == null ? 0 : countOf(value)}
        onPickAll={() => onChange(additionOf(shape, taken, free))}
        onClear={() => onChange(undefined)}
      />
      <ICD.Picker.Values
        noun="Field"
        groups={[{ key: "response", note: taken.block?.note, values }]}
        value={picked}
        onChange={(keys) => onChange(additionOf(shape, taken, keys))}
      />
    </>
  );
};

/** The scan task that sends the requests. */
interface Listing {
  scanTask: Server.ScanTask;
}

type AddDataProps = Modals.ContentProps<Params, Additions>;

/**
 * Sends the request of each endpoint that the user selects once, and lists the values
 * of its response. Resolves with what the picks add to each endpoint.
 */
const AddData = ({ device, sources, initial, close }: AddDataProps) => {
  const [selected, setSelected] = useState(initial);
  const [additions, setAdditions] = useState<Additions>(() => new Map());
  const { result, listen, follow, reads } = ICD.Picker.useListen<Listing, Sampled>(
    async (client) => ({ scanTask: await Server.retrieveScanTask(client, device) }),
    { message: "Failed to send requests", name: device.name },
    [device.key],
  );
  const listing = result.data;
  const active = sources.find(({ key }) => key === selected) ?? sources.at(0);
  const activeSample = active == null ? undefined : reads.get(active.key);

  // The scan task runs one command at a time, so each request waits for the one before
  // it. The deadline of its reply then starts when the Driver can send it.
  const queue = useRef<Promise<void>>(Promise.resolve());
  const sendNow = async (source: Source, scanTask: Server.ScanTask) => {
    try {
      const data = await follow(
        async () => await Server.sample(scanTask, device, source),
      );
      if (data != null) reads.set(source.key, { variant: "success", data });
    } catch (e) {
      reads.set(source.key, {
        variant: "error",
        status: status.fromException(e, {
          message: "Failed to send request",
          name: nameOf(source),
        }),
      });
    }
  };
  const send = async (source: Source, scanTask: Server.ScanTask) => {
    reads.set(source.key, { variant: "loading" });
    const sent = queue.current.then(async () => await sendNow(source, scanTask));
    queue.current = sent;
    await sent;
  };
  useEffect(() => {
    if (active != null && listing != null && activeSample == null)
      void send(active, listing.scanTask);
  }, [active, listing, activeSample, send]);

  const setAddition = (key: string, addition: Addition | undefined) =>
    setAdditions((prev) => {
      const next = new Map(prev);
      if (addition == null) next.delete(key);
      else next.set(key, addition);
      return next;
    });

  const handlePick = (key: string) => {
    const source = sources.find((s) => s.key === key);
    const sampled = reads.get(key);
    setSelected(key);
    if (source == null || sampled?.variant !== "success") return;
    const shape = sampled.data.shapes.at(0);
    if (shape == null) return;
    const taken = takenOf(source, shape);
    const free = freePointers(shape, taken);
    const addition = additions.get(key);
    const all = addition != null && countOf(addition) === free.length;
    setAddition(key, all ? undefined : additionOf(shape, taken, free));
  };

  const items = sources.map((source): ICD.Picker.TreeItem => {
    const addition = additions.get(source.key);
    const count = addition == null ? 0 : countOf(addition);
    const sampled = reads.get(source.key);
    const shape =
      sampled?.variant === "success" ? sampled.data.shapes.at(0) : undefined;
    const free = shape == null ? 0 : freePointers(shape, takenOf(source, shape)).length;
    let picked: ICD.Picker.TreeItem["picked"] = "none";
    if (count > 0) picked = count === free ? "all" : "some";
    return {
      key: source.key,
      name: nameOf(source),
      meta: count > 0 ? `${count} selected` : "",
      picked,
      disabled: free === 0 && count === 0,
      loading: sampled?.variant === "loading",
    };
  });

  let pane: ReactNode;
  if (active == null) pane = <ICD.Picker.Notice message="The task has no endpoints." />;
  else if (result.variant === "error")
    pane = <Status.Summary center status={result.status} />;
  else if (activeSample?.variant === "success")
    pane = (
      <ResponseValues
        key={active.key}
        source={active}
        response={activeSample.data}
        value={additions.get(active.key)}
        onChange={(addition) => setAddition(active.key, addition)}
      />
    );
  else if (activeSample?.variant === "error")
    pane = <Status.Summary center status={activeSample.status} />;
  else pane = <ICD.Picker.PaneSkeleton noun="Field" title={nameOf(active)} />;

  const sending = result.variant === "loading" || activeSample?.variant === "loading";
  let statusText = "";
  if (sending) statusText = "Sending the request";
  else if (activeSample?.variant === "success") statusText = "Response received";
  else if (activeSample?.variant === "error") statusText = "Request failed";

  const count = math.sum([...additions.values()].map(countOf));
  const endpoints = pluralize("endpoint", additions.size, true);
  return (
    <ICD.Picker.Root value="endpoints" className={CSS.B("http-add-data")}>
      <Modal.Header icon={<Icon.Logo.HTTP />}>{["Add data", device.name]}</Modal.Header>
      <ICD.Picker.Bar />
      <ICD.Picker.Frame
        itemKey="endpoints"
        hint="Select the values to read. Each one becomes a field of the message format."
      >
        <ICD.Picker.Status
          status={statusText}
          loading={sending}
          listenLabel="Send the request again"
          onListen={() => {
            if (active == null || listing == null) listen();
            else void send(active, listing.scanTask);
          }}
        />
        <ICD.Picker.Side>
          <ICD.Picker.SideList>
            <ICD.Picker.Tree
              nodes={sources.map(({ key }) => ({ key }))}
              items={items}
              active={active?.key ?? null}
              onActivate={setSelected}
              onPick={handlePick}
              emptyContent={<ICD.Picker.Notice message="The task has no endpoints." />}
            />
          </ICD.Picker.SideList>
        </ICD.Picker.Side>
        <ICD.Picker.Pane>{pane}</ICD.Picker.Pane>
      </ICD.Picker.Frame>
      <ICD.Picker.Footer
        counts={[["field", count]]}
        idle="field"
        onAdd={() => close(additions)}
        onCancel={() => close()}
      >
        {count > 0 && (
          <Text.Text level="small" color={10}>
            {`${pluralize("value", count, true)} from ${endpoints} selected`}
          </Text.Text>
        )}
      </ICD.Picker.Footer>
    </ICD.Picker.Root>
  );
};

/**
 * A hook that opens a dialog of the responses of the endpoints of a task. It resolves
 * with what the picks add to each endpoint, or null when the user closes it.
 */
export const useAddData = Modals.createPrompt<Additions, Params>(AddData);
