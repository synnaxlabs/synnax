// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/task/Form.css";

import {
  DisconnectedError,
  PathError,
  type project,
  type rack,
  type Synnax,
  task,
} from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Status } from "@synnaxlabs/lyra/status";
import { Access, Synnax as PSynnax, Task } from "@synnaxlabs/pluto";
import { caseconv, deep, errors, narrow, patch, primitive } from "@synnaxlabs/x";
import { createContext, type FC, useContext, useEffect, useRef, useState } from "react";
import * as z from "zod";

import { Analytics } from "@/platform/analytics";
import { CSS } from "@/platform/css";
import { Errors } from "@/platform/errors";
import type { Panel } from "@/platform/panel";
import { Section } from "@/platform/section";
import { ChannelSlotsProvider } from "@/platform/task/channelSlots";
import { assertPasses, checkConfig } from "@/platform/task/check";
import { Controls } from "@/platform/task/controls";
import { isFailureCurrent, useDeploys } from "@/platform/task/deploys";
import { Rack } from "@/platform/task/Rack";
import {
  ConfigFieldError,
  fieldErrorsZ,
  formPath,
  type SaveRule,
} from "@/platform/task/types";
import { useConfirmDeploy } from "@/platform/task/useConfirmDeploy";
import { useDeploy } from "@/platform/task/useDeploy";
import { useStatus } from "@/platform/task/useStatus";
import { UtilityButtons } from "@/platform/task/UtilityButtons";
import { Session } from "@/session";

export interface OnConfigure<Config extends z.ZodType = z.ZodType> {
  /**
   * @param openProject - The open project, in which a channel path is read.
   */
  (
    client: Synnax,
    config: z.infer<Config>,
    name: string,
    key: task.Key,
    openProject?: project.Key,
  ): Promise<[z.infer<Config>, rack.Key]>;
}

/** Sends the edits that a form holds. Resolves false when an edit stays unsent. */
type Flush = () => Promise<boolean>;

/** A form nested in a task form. */
interface Nested {
  flush: Flush;
  settled?: () => Promise<void>;
}

const NestedContext = createContext<Set<Nested> | null>(null);
NestedContext.displayName = "Task.NestedContext";

/**
 * Sends the edits of a form nested in a task form before each save and deploy of the
 * task, so the Core holds what the task names. An edit that stays unsent stops the
 * deploy.
 * @param settled - Resolves once the cache holds what the sent edits changed. Pass it
 * when they change the config hash of the task, which a deploy pins its start to. A
 * save does not wait for it, as the change stream can be slow.
 */
export const useFlushFirst = (flush: Flush, settled?: () => Promise<void>): void => {
  const forms = useContext(NestedContext);
  if (forms == null) throw new Error("useFlushFirst must be called inside a task form");
  useEffect(() => {
    const nested = { flush, settled };
    forms.add(nested);
    return () => {
      forms.delete(nested);
    };
  }, [forms, flush, settled]);
};

export interface getInitialValuesParams {
  client: Synnax;
  deviceKey?: string;
  /** The devices the task starts on, deviceKey included. */
  deviceKeys: string[];
  config?: unknown;
}

export interface GetInitialValues<S extends task.Schemas = task.Schemas> {
  (
    params: getInitialValuesParams,
  ): Task.InitialValues<S> | Promise<Task.InitialValues<S>>;
}

export interface FormTabProps {
  taskKey: task.Key;
}

export interface DeployParams {
  client: Synnax;
  key: task.Key;
  /** Keeps the deploy from starting the task once it aborts. */
  signal: AbortSignal;
  /** The open project, in which a channel path is read. */
  openProject?: project.Key;
  options?: task.ProvisionOptions;
}

/** The form of a task type, with the deploy of its tasks. */
export interface TaskForm extends FC<FormTabProps> {
  /**
   * Deploys and starts the stored task as Start in the form does, with no form open.
   * It does not ask about the programs that the deploy affects.
   * @returns false when the signal aborted before the start command went out.
   * @throws {ConfigFieldError} if the config fails a check of the form.
   */
  deploy: (params: DeployParams) => Promise<boolean>;
}

export interface Forms extends Record<
  string,
  Panel.LazyComponent<FormTabProps, TaskForm>
> {}

// Puts each class instance of original, such as a DataType, back in copy, where
// structuredClone made it a plain object.
const keepInstances = (original: unknown, copy: unknown): void => {
  const keep = (v: unknown, set: (v: unknown) => void, next: unknown): void => {
    if (narrow.isObject(v) && !narrow.isPlainObject(v)) set(v);
    else keepInstances(v, next);
  };
  if (Array.isArray(original) && Array.isArray(copy))
    for (const [i, v] of original.entries()) keep(v, (c) => (copy[i] = c), copy[i]);
  else if (narrow.isPlainObject(original) && narrow.isPlainObject(copy))
    for (const [k, v] of Object.entries(original)) {
      if (k === "__proto__" || k === "constructor" || k === "prototype") continue;
      keep(v, (c) => (copy[k] = c), copy[k]);
    }
};

const copyConfig = <T,>(config: T): T => {
  const copy = deep.copy(config);
  keepInstances(config, copy);
  return copy;
};

const useDefaultRedeployTooltip = (): undefined => undefined;

const PARTS_FORMAT = new Intl.ListFormat("en", { type: "disjunction" });

/**
 * Returns the tooltip of Redeploy for a task that an edit to one of parts also changes,
 * such as "its device".
 */
export const redeployTooltip = (parts: string[]): string =>
  `${PARTS_FORMAT.format(["This task", ...parts])} changed since deploy. Redeploy to apply.`;

/** Returns the tooltip of Redeploy for a task that an edit to its device changes. */
export const useDeviceRedeployTooltip = (): string => redeployTooltip(["its device"]);

export interface WrapFormParams<S extends task.Schemas = task.Schemas> {
  Properties?: FC<{}>;
  Form: FC<{}>;
  type: z.infer<S["type"]>;
  /**
   * Fills in the config before a deploy, which then makes the channels that the
   * config leaves out.
   */
  onConfigure?: OnConfigure<S["config"]>;
  /**
   * Checks a config against what its device is, for a deploy with no form open. The
   * open form runs the same checks on every edit.
   * @throws {ConfigFieldError} if the config fails a check.
   */
  checkDevice?: (client: Synnax, config: z.infer<S["config"]>) => Promise<void>;
  schemas: S;
  /**
   * Checks the config from the first deploy on, as a check the form runs on every edit.
   * A deploy starts only when no field shows an error, so a warning never blocks one.
   * Keep the shape schemas lax: a field whose value fails its shape schema stays
   * unsent.
   */
  deployConfigZ: z.ZodType;
  /**
   * Shows the errors of the rule from the time the form opens. The form holds an edit
   * to the fields of the rule until they pass it, since the Core refuses to save them.
   */
  saveRule?: SaveRule<z.infer<S["config"]>>;
  showHeader?: boolean;
  showControls?: boolean;
  /**
   * Returns the tooltip of Redeploy, such as one that names the records the task uses.
   * Runs under the form. Undefined keeps the default text.
   */
  useRedeployTooltip?: () => string | undefined;
}

const Header = () => (
  <div className={CSS.BE("task-configure", "header")}>
    <PForm.Field
      path={formPath.name}
      showLabel={false}
      padHelpText={false}
      className={CSS.BE("task-configure", "name")}
    >
      {(p) => (
        <Input.Text
          variant="text"
          level="h2"
          onlyChangeOnBlur
          aria-label="Name"
          {...p}
        />
      )}
    </PForm.Field>
    <div className={CSS.BE("task-configure", "rack")}>
      <Rack />
    </div>
    <div className={CSS.BE("task-configure", "actions")}>
      <UtilityButtons />
    </div>
  </div>
);

interface FieldErrors {
  /** Clears the errors that the form shows. */
  clear: () => void;
  /** Shows the message on the field at a camelCase path under the config. */
  show: (path: string, message: string) => void;
}

/**
 * Shows each field error of the task status on its config field. Each new status
 * replaces the errors of the last one, and leaves a status that replaced one alone. The
 * Driver names a field by its snake_case config path, with list indexes.
 */
const useFieldErrors = <Z extends z.ZodType>(
  form: PForm.ContextValue<Z>,
  configZ: z.ZodType,
): FieldErrors => {
  const status = useStatus(form);
  const shown = useRef<{ target: deep.Target<unknown>; message: string }[]>([]);
  const show = (path: string, message: string) => {
    const raw = [String(formPath.config), path].join(deep.SEPARATOR);
    const target = deep.target(deep.resolvePath(raw, form.value()));
    form.setStatus(target, { variant: "error", message });
    shown.current.push({ target, message });
  };
  const clear = () => {
    for (const { target, message } of shown.current) {
      const state = form.get(target, { optional: true });
      if (state == null || state.status.message === message) form.clearStatus(target);
    }
    shown.current = [];
  };
  useEffect(() => {
    clear();
    const data = status?.details.data;
    if (!narrow.isObject(data) || !("errors" in data)) return;
    for (const { path, message } of fieldErrorsZ.parse(data).errors) {
      const converted = caseconv.snakeToCamelPath(path.split(deep.SEPARATOR), {
        schema: configZ,
      });
      show(converted.path.join(deep.SEPARATOR), message);
    }
  }, [status, form, configZ, clear, show]);
  return { clear, show };
};

const SaveCheck = ({ schema }: { schema: z.ZodType }): null => {
  PForm.useCheck(formPath.config, schema);
  return null;
};

/**
 * Makes the channels that the config of a stored task leaves out.
 * @throws {ConfigFieldError} if the Core refuses a field of the config.
 */
const provision = async (
  client: Synnax,
  key: task.Key,
  configZ: z.ZodType,
  options?: task.ProvisionOptions,
): Promise<void> => {
  try {
    await client.tasks.provision(key, [], options);
  } catch (e) {
    if (!(e instanceof PathError) || e.path[0] !== "config")
      throw errors.fromUnknown(e);
    const { path } = caseconv.snakeToCamelPath(e.path.slice(1), { schema: configZ });
    throw new ConfigFieldError(path.join(deep.SEPARATOR), e.error.message);
  }
};

export const wrapForm = <S extends task.Schemas = task.Schemas>({
  Properties,
  Form,
  schemas,
  type,
  deployConfigZ,
  saveRule,
  onConfigure,
  checkDevice,
  showHeader = true,
  showControls = true,
  useRedeployTooltip = useDefaultRedeployTooltip,
}: WrapFormParams<S>): TaskForm => {
  const useForm = Task.createForm<S>({
    schemas,
    linked: saveRule && [
      {
        paths: saveRule.paths.map((path) => `${String(formPath.config)}.${path}`),
        check: ({ value, issues }) => saveRule.check({ value: value.config, issues }),
      },
    ],
  });
  const saveZ = saveRule && z.any().check(saveRule.check);
  const TaskControls = (props: Omit<Controls.ControlsProps, "redeployTooltip">) => {
    const redeployTooltip = useRedeployTooltip();
    return <Controls.Controls {...props} redeployTooltip={redeployTooltip} />;
  };
  const Wrapped: FC<FormTabProps> = ({ taskKey }) => {
    const client = PSynnax.use();
    const openProject = Session.Project.useSelectOptionalSelected();
    const handleError = Status.useErrorHandler();
    const { capture } = Analytics.use();
    const [nested] = useState(() => new Set<Nested>());
    const flushNested = async () =>
      await Promise.all([...nested].map((form) => form.flush()));
    const settleNested = async () =>
      await Promise.all([...nested].map(async (form) => await form.settled?.()));
    const { form, flush } = useForm({
      query: { key: taskKey },
      beforeSend: flushNested,
    });
    const { clear, show } = useFieldErrors<Task.FormSchema<S>>(form, schemas.config);

    // The form saves on every edit, so a subject who cannot write the task gets it
    // read-only rather than fields that revert once the save is refused.
    const canEdit = Access.useUpdateGranted(task.resourceID(taskKey));

    const deployChecked = useRef(false);
    const deploys = useDeploys();
    const runDeploy = useDeploy();
    const confirmDeploy = useConfirmDeploy();

    const failure = deploys.failureOf(taskKey);
    useEffect(() => {
      if (failure == null || !(failure.error instanceof ConfigFieldError)) return;
      if (!isFailureCurrent(failure, form.value())) return;
      show(failure.error.path, failure.error.message);
      return clear;
    }, [failure, form, show, clear]);

    const deploy = async (signal: AbortSignal) => {
      if (client == null) throw new DisconnectedError();
      // A start replaces the field errors of the last one.
      clear();
      if (canEdit) {
        const [flushed, others] = await Promise.all([flush(), flushNested()]);
        if (!flushed || !others.every(Boolean)) return;
        await settleNested();
        if (!deployChecked.current) {
          form.addCheck(formPath.config, deployConfigZ);
          deployChecked.current = true;
        }
        await form.validateAsync();
        // A check adds error statuses without failing validateAsync.
        if (form.getStatuses().some(({ variant }) => variant === "error")) {
          PForm.focusFirstError(form);
          return;
        }
        if (onConfigure != null) {
          const { config, name, rack } = form.value();
          // The form's values are the cached task, and onConfigure changes its config.
          const [newConfig, newRack] = await onConfigure(
            client,
            copyConfig(config),
            name,
            taskKey,
            openProject,
          );
          // Another client can edit the task while onConfigure runs, so only the
          // values onConfigure changed are written.
          form.batch(() => {
            PForm.setChanged(form, formPath.config, config, newConfig);
            if (primitive.isNonZero(newRack))
              PForm.setChanged(form, formPath.rack, rack, newRack);
          });
          if (!(await flush())) return;
          await settleNested();
          await client.tasks.settled(taskKey);
        }
        const options = await confirmDeploy(client, [taskKey]);
        if (options == null || signal.aborted) return;
        await provision(client, taskKey, schemas.config, options);
      }
      if (signal.aborted) return;
      // A pinned start runs only the config this form shows. The Driver refuses it
      // when another client changed the config since.
      await client.tasks.executeCommand({
        task: taskKey,
        type: "start",
        configHash: form.value().configHash,
        pinned: true,
      });
      capture("task_started", { type });
    };

    const handleDeploy = () => {
      void runDeploy(taskKey, { deploy, read: () => form.value() });
    };

    const handleStop = () => {
      // A Stop while a start configures cancels the start.
      deploys.cancel(taskKey);
      handleError(async () => {
        if (client == null) throw new DisconnectedError();
        await client.tasks.executeCommand({ task: taskKey, type: "stop" });
      }, "Failed to stop task");
    };

    return (
      <Flex.Box
        y
        className={CSS.cls(CSS.B("task-configure"), CSS.BM("task-configure", type))}
        grow
        empty
      >
        <Flex.Box grow>
          <PForm.Form<Task.FormSchema<S>>
            {...form}
            mode={canEdit ? "normal" : "preview"}
          >
            {saveZ != null && <SaveCheck schema={saveZ} />}
            {showHeader && <Header />}
            {Properties != null && (
              <Flex.Box className={CSS.B("task-properties")} x wrap>
                <Properties />
              </Flex.Box>
            )}
            <Section.Section
              x
              className={CSS.B("task-channel-form-container")}
              grow
              empty
            >
              <Errors.SuspenseBoundary>
                <NestedContext value={nested}>
                  <ChannelSlotsProvider taskKey={taskKey}>
                    <Form />
                  </ChannelSlotsProvider>
                </NestedContext>
              </Errors.SuspenseBoundary>
            </Section.Section>
            {showControls && (
              <TaskControls
                configuring={deploys.isActive(taskKey)}
                failure={failure}
                onDeploy={handleDeploy}
                onStop={handleStop}
              />
            )}
          </PForm.Form>
        </Flex.Box>
      </Flex.Box>
    );
  };
  Wrapped.displayName = `Form(${Form.displayName ?? Form.name})`;
  return Object.assign(Wrapped, {
    deploy: async ({
      client,
      key,
      signal,
      openProject,
      options,
    }: DeployParams): Promise<boolean> => {
      // An open form can hold an edit that the Core has not stored yet.
      await client.tasks.settled(key);
      const {
        name,
        rack,
        config: stored,
        configHash: checkedHash,
      } = await client.tasks.retrieve({ key });
      const config = checkConfig<S["config"]>(schemas.config, stored);
      assertPasses(deployConfigZ, config);
      await checkDevice?.(client, config);
      const [newConfig, newRack] =
        (await onConfigure?.(client, copyConfig(config), name, key, openProject)) ?? [];
      // No form shows an edit that lands while the checks and onConfigure run, and no
      // check saw it.
      await client.tasks.settled(key);
      if ((await client.tasks.retrieve({ key })).configHash !== checkedHash)
        throw new Error("The task changed while it deployed");
      if (newConfig != null) {
        const changes: task.Action[] = patch
          .diff(schemas.config, config, newConfig)
          .map((action) => patch.prefix(action, ["config"]));
        if (primitive.isNonZero(newRack) && newRack !== rack)
          changes.push(task.set({ path: ["rack"], value: newRack }));
        if (changes.length > 0) await client.tasks.dispatch(key, changes);
        await client.tasks.settled(key);
      }
      await provision(client, key, schemas.config, options);
      if (signal.aborted) return false;
      const { configHash } = await client.tasks.retrieve({ key });
      await client.tasks.executeCommand({
        task: key,
        type: "start",
        configHash,
        pinned: true,
      });
      return true;
    },
  });
};
