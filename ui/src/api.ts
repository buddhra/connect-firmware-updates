// The service layer. This module's own routes are reached through the typed
// client `make client` generates from openapi.json, bound onto the client the
// host handed over, so every call carries the person's session. Sending the
// file to the printer and the flash verb (`core.command.flash`) are the
// core's own operations on the same client: the core checks the person's
// permissions for both.
import type { ModuleHost } from '@prusa/connect-ui/slots';
import { bind, type components } from 'firmware-updates-client';

import type { Run, RunItem, RunState, Seen } from './bulk.ts';

export type Offer = components['schemas']['Offer'];
export type Status = components['schemas']['Status'];
export type Staged = components['schemas']['Staged'];
export type RunAnswer = components['schemas']['RunAnswer'];
export type QueueAnswer = components['schemas']['QueueAnswer'];
export type QueueEntry = components['schemas']['QueueEntry'];

/** The role that carries operate and configure on one printer. */
const QUEUE_ROLE = 'manager';
export type Channel = 'stable' | 'beta';

/** The path a printer's record keeps its state under. */
const STATE_PATH = '/state';

/** The flash, as the state vocabulary names it. */
const FLASH_VERB = 'core.command.flash';

export interface Api {
  status(models: readonly string[], signal?: AbortSignal): Promise<Status>;
  setChannel(device: string, channel: Channel | ''): Promise<void>;
  refresh(): Promise<void>;
  /** Downloads into the server's storage and copies to the printer's USB drive. Answers the path on the printer. */
  transfer(
    deviceId: string,
    model: string,
    offer: NonNullable<Offer>,
  ): Promise<string>;
  /** Downloads one image into the server's storage. The module checks it there; a file that fails is refused. */
  stage(model: string, tag: string): Promise<Staged>;
  /** Copies a staged image to the printer's USB drive. Answers the path on the printer. */
  send(deviceId: string, staged: Staged): Promise<string>;
  /** Sends `core.command.flash` for a file on the printer's USB drive. The printer restarts. */
  flash(deviceId: string, path: string): Promise<void>;
  /** Every printer this person sees, read now from the server, by id. */
  seen(): Promise<Map<string, Seen & { kind: string }>>;
  /** For each device kind, the states the server says a flash is sent from. A kind it names none for is absent. */
  flashStates(): Promise<Map<string, string[]>>;
  /** The newest bulk run, and whether a page is driving it. */
  run(): Promise<RunAnswer>;
  /** Records a bulk run. Rejects while another page drives a different one. */
  saveRun(run: { id: string; state: RunState; items: RunItem[] }): Promise<Run>;
  /** Tells a printer it is no longer ready for a job, so none starts during an update. */
  cancelReady(deviceId: string): Promise<void>;
  /** The printers queued for an update when they are next free. */
  queue(): Promise<QueueAnswer>;
  /** Queues printers. The answer names the ones that were not taken, and why. */
  enqueue(devices: readonly string[]): Promise<QueueAnswer>;
  /** Cancels a queued update that has not begun, or forgets one that has ended. */
  dequeue(deviceId: string): Promise<QueueAnswer>;
  /**
   * Lets this module update one printer by itself: the manager role and the
   * flash, on that printer alone, written as the person. Only the printer's
   * owner or an administrator can.
   */
  grantQueue(deviceId: string, subject: string): Promise<void>;
  /** Takes both back, and tells the module so. */
  revokeQueue(deviceId: string, subject: string): Promise<void>;
}

export const apiOn = (host: ModuleHost): Api => {
  const routes = bind(host.client);
  const until = (signal?: AbortSignal): AbortSignal =>
    signal === undefined ? host.signal : AbortSignal.any([signal, host.signal]);

  const stage: Api['stage'] = (model, tag) =>
    routes.stageFirmware({ body: { model, tag } }, until());

  const send: Api['send'] = async (deviceId, staged) => {
    const sent = await host.client.sendDeviceFile(
      {
        path: { device_id: deviceId },
        body: {
          storage: staged.storage,
          source: staged.path,
          path: `usb/${staged.printer_file}`,
          replace: true,
        },
      },
      until(),
    );
    const landed = (sent as { path?: string }).path;

    return landed !== undefined && landed !== ''
      ? landed
      : `/usb/${staged.printer_file}`;
  };

  return {
    status: (models, signal) =>
      routes.readFirmwareStatus(
        { query: { models: models.join(',') } },
        until(signal),
      ),
    setChannel: async (device, channel) => {
      await routes.setFirmwareChannel(
        { path: { id: device }, body: { channel } },
        until(),
      );
    },
    seen: async () => {
      const all = new Map<string, Seen & { kind: string }>();
      for (let offset = 0; ;) {
        const page = await host.client.listDevices(
          { query: { limit: 200, offset } },
          until(),
        );
        const items = page.items ?? [];
        for (const device of items) {
          const state = device.state[STATE_PATH];
          all.set(device.id, {
            kind: device.kind,
            connected: device.connected,
            state: typeof state === 'string' ? state : undefined,
            firmware: device.firmware,
            capabilities: device.capabilities,
            verbs: device.verbs,
          });
        }
        offset += items.length;
        if (items.length === 0 || offset >= page.total) break;
      }

      return all;
    },
    flashStates: async () => {
      const answer = await host.client.getDeviceStateVocabulary({}, until());
      const byKind = new Map<string, string[]>();
      for (const entry of answer.items ?? []) {
        // A state lists the verbs it accepts. A kind may also name the verb
        // on a transition, which is read the same way.
        const from = [
          ...(entry.states ?? [])
            .filter((state) => (state.accepts ?? []).includes(FLASH_VERB))
            .map((state) => state.state),
          ...(entry.transitions ?? [])
            .filter((transition) => transition.verb === FLASH_VERB)
            .map((transition) => transition.from),
        ];
        const held = byKind.get(entry.kind) ?? [];
        if (from.length > 0)
          byKind.set(entry.kind, [...new Set([...held, ...from])]);
      }

      return byKind;
    },
    run: () => routes.readFirmwareRun({}, until()),
    saveRun: async (run) => {
      const answer = await routes.writeFirmwareRun({ body: run }, until());
      if (answer.run === null) throw new Error('the run was not kept');

      return answer.run;
    },
    refresh: async () => {
      await routes.refreshFirmwareReleases({}, until());
    },
    stage,
    send,
    transfer: async (deviceId, model, offer) =>
      send(deviceId, await stage(model, offer.tag)),
    cancelReady: async (deviceId) => {
      await host.client.sendDeviceCommand(
        {
          path: { device_id: deviceId },
          body: { verb: 'core.command.cancel_printer_ready', args: {} },
        },
        until(),
      );
    },
    queue: () => routes.readFirmwareQueue({}, until()),
    enqueue: (devices) =>
      routes.queueFirmware({ body: { devices: [...devices] } }, until()),
    dequeue: (deviceId) =>
      routes.cancelQueuedFirmware({ path: { device: deviceId } }, until()),
    grantQueue: async (deviceId, subject) => {
      await host.client.writeGrant(
        {
          path: { object_type: 'device', object_id: deviceId },
          body: { relation: QUEUE_ROLE, subject },
        },
        until(),
      );
      await host.client.writeDeviceVerbGrant(
        {
          path: { object_id: deviceId },
          body: { subject, verb: FLASH_VERB },
        },
        until(),
      );
    },
    revokeQueue: async (deviceId, subject) => {
      // Each grant is taken back on its own: one that is already gone must
      // not keep the other. A person who may not administer the printer is
      // refused, and then the module is not told the grants are gone.
      const refused = (err: unknown): boolean => {
        const status = (err as { status?: unknown } | null)?.status;

        return status === 401 || status === 403;
      };
      // Counted, not flagged: both calls write it from a callback.
      const denied: unknown[] = [];
      await host.client
        .withdrawDeviceVerbGrant(
          {
            path: { object_id: deviceId },
            query: { verb: FLASH_VERB, subject },
          },
          until(),
        )
        .catch((err: unknown) => {
          if (refused(err)) denied.push(err);
        });
      await host.client
        .withdrawGrant(
          {
            path: { object_type: 'device', object_id: deviceId },
            query: { relation: QUEUE_ROLE, subject },
          },
          until(),
        )
        .catch((err: unknown) => {
          if (refused(err)) denied.push(err);
        });
      if (denied.length > 0)
        throw new Error('not allowed to withdraw the grants');
      await routes.releaseQueuedFirmware(
        { path: { device: deviceId } },
        until(),
      );
    },
    flash: async (deviceId, path) => {
      await host.client.sendDeviceCommand(
        {
          path: { device_id: deviceId },
          body: {
            verb: 'core.command.flash',
            args: { path: path.startsWith('/') ? path : `/${path}` },
          },
        },
        until(),
      );
    },
  };
};
