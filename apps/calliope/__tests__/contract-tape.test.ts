import { readdirSync, readFileSync } from "node:fs";
import { mkdtemp, rm } from "node:fs/promises";
import type { Server } from "node:http";
import { tmpdir } from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { RequestLog, witnessSink } from "@forge/stellar-core-ts";
import type { Transport } from "@forge/stellar-core-ts/kafkatopics";
import { FixtureBlobStore } from "../src/blob-store.js";
import { FixtureChaosDial } from "../src/chaos-client.js";
import { FocusRegister, handleTelemetryMessage } from "../src/focus-register.js";
import { LocalEngineStore } from "../src/local-store.js";
import { makeBackend } from "../src/mcp/backend.js";
import { ConsciousnessPublisher } from "../src/mcp/consciousness-emit.js";
import { createSidecarServer } from "../src/mcp/sidecar.js";
import type { SidecarBackend } from "../src/mcp/sidecar.js";
import type { TelemetryProducerLike } from "../src/aglaia-ingest.js";
import type { RevisionDeltaRow, RevisionRow } from "../src/revision-store.js";
import { serveDoor } from "./rest-door.js";

const PINNED = "2026-12-03T12:00:00.000Z";
const WITNESS_TOPIC = "calliope._ops.calls";
const TAPE_DIR = fileURLToPath(new URL("../../../contract/tape/", import.meta.url));
const REPO_ROOT = fileURLToPath(new URL("../../../", import.meta.url));
const SETTLE_MS = 15;
const RECORDED_HEADERS = [
  "allow",
  "idempotent-replayed",
  "preference-applied",
  "access-control-allow-origin",
  "access-control-allow-private-network",
  "vary",
];

type Json = null | boolean | number | string | Json[] | { [key: string]: Json };

interface TapeEmit {
  topic: string;
  key: string | null;
  value: Json;
}

interface TapeRequest {
  method: string;
  path: string;
  query: Record<string, string>;
  headers: Record<string, string>;
  body?: Json;
  raw_body?: string;
}

interface TapeResponse {
  status: number;
  content_type?: string;
  headers?: Record<string, string>;
  body: Json;
}

interface TapeStep {
  request?: TapeRequest;
  focus_message?: Json;
  response?: TapeResponse;
  emits?: TapeEmit[];
}

interface TapeSetup {
  seed?: { revisions?: RevisionRow[]; deltas?: RevisionDeltaRow[] };
  faults?: { telemetry?: string };
  state?: "ready" | "booting" | "failed";
}

interface TapeCase {
  id: string;
  note: string;
  env: Record<string, string>;
  setup?: TapeSetup;
  steps: TapeStep[];
}

interface TapeFile {
  door?: "rest" | "sidecar";
  cases: TapeCase[];
}

interface Observed {
  status: number;
  content_type: string;
  headers: Record<string, string>;
  body: Json;
}

const PLACEHOLDERS: Record<string, RegExp> = {
  "<<instant>>":
    /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})$/,
  "<<uuid>>": /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/,
  "<<hex64>>": /^[0-9a-f]{64}$/,
  "<<hex32>>": /^[0-9a-f]{32}$/,
};

const isRecord = (v: unknown): v is Record<string, unknown> =>
  typeof v === "object" && v !== null && !Array.isArray(v);

const render = (v: unknown): string => JSON.stringify(v) ?? "undefined";

/** The differences between a recorded value and an observed one. */
function diff(want: unknown, got: unknown, at: string): string[] {
  if (typeof want === "string") {
    if (want === "<<any>>") {
      return got === undefined ? [`${at}: want a value, got none`] : [];
    }
    const rule = PLACEHOLDERS[want];
    if (rule !== undefined) {
      return typeof got === "string" && rule.test(got)
        ? []
        : [`${at}: want ${want}, got ${render(got)}`];
    }
  }
  if (Array.isArray(want)) {
    if (!Array.isArray(got) || got.length !== want.length) {
      return [`${at}: want ${render(want)}, got ${render(got)}`];
    }
    return want.flatMap((w: unknown, i) =>
      diff(w, got[i], `${at}[${String(i)}]`),
    );
  }
  if (isRecord(want)) {
    if (!isRecord(got)) return [`${at}: want ${render(want)}, got ${render(got)}`];
    const keys = new Set([...Object.keys(want), ...Object.keys(got)]);
    return [...keys].flatMap((k) => {
      if (!(k in want)) return [`${at}.${k}: unexpected ${render(got[k])}`];
      if (!(k in got)) return [`${at}.${k}: missing, want ${render(want[k])}`];
      return diff(want[k], got[k], `${at}.${k}`);
    });
  }
  return Object.is(want, got) ? [] : [`${at}: want ${render(want)}, got ${render(got)}`];
}

/** An emitted value as a document: a 63-bit `source_id` is a raw integer on the wire and a decimal string here. */
function parseEmitted(value: string | null | undefined): Json {
  if (value === null || value === undefined) return null;
  return JSON.parse(
    value.replace(/"source_id":(\d{16,})/g, '"source_id":"$1"'),
  ) as Json;
}

function expandBody(body: Json): unknown {
  if (isRecord(body) && Object.keys(body).length === 1 && "$file" in body) {
    const file = body.$file;
    if (typeof file === "string") {
      return JSON.parse(readFileSync(path.join(REPO_ROOT, file), "utf8")) as unknown;
    }
  }
  return body;
}

function loadTape(): { file: string; tape: TapeFile }[] {
  return readdirSync(TAPE_DIR)
    .filter((f) => f.endsWith(".json"))
    .sort()
    .map((f) => ({
      file: f,
      tape: JSON.parse(readFileSync(path.join(TAPE_DIR, f), "utf8")) as TapeFile,
    }));
}

async function observe(
  base: string,
  r: TapeRequest,
  opId: string,
): Promise<Observed> {
  const query = new URLSearchParams(r.query).toString();
  const url = `${base}${r.path.replace("<<op>>", opId)}${query === "" ? "" : `?${query}`}`;
  const headers: Record<string, string> = { ...r.headers };
  let body: string | undefined;
  if (r.raw_body !== undefined) {
    body = r.raw_body;
  } else if (r.body !== undefined) {
    body = JSON.stringify(r.body);
    if (!Object.keys(headers).some((k) => k.toLowerCase() === "content-type")) {
      headers["Content-Type"] = "application/json";
    }
  }
  const res = await fetch(url, { method: r.method, headers, body });
  const text = await res.text();
  const contentType = (res.headers.get("content-type") ?? "")
    .split(";")[0]
    ?.trim()
    .toLowerCase() ?? "";
  const seen: Record<string, string> = {};
  for (const name of RECORDED_HEADERS) {
    const v = res.headers.get(name);
    if (v !== null) seen[name] = v;
  }
  let parsed: Json = text;
  if (contentType.includes("json")) {
    try {
      parsed = JSON.parse(text) as Json;
    } catch {
      parsed = text;
    }
  }
  return {
    status: res.status,
    content_type: contentType,
    headers: seen,
    body: parsed,
  };
}

interface Running {
  base: string;
  emitted: TapeEmit[];
  focus: FocusRegister | undefined;
  stop: () => Promise<void>;
}

async function startRest(setup: TapeSetup, env: Record<string, string>): Promise<Running> {
  const emitted: TapeEmit[] = [];
  const transport: Transport = {
    produce: (topic, key, value) => {
      emitted.push({ topic, key, value: parseEmitted(value) });
    },
  };
  const sink = witnessSink({
    star: "calliope",
    bootstrap: "tape:1",
    env: {},
    transport,
    write: () => undefined,
    warn: () => undefined,
  });
  const witness = {
    log: new RequestLog("calliope", { sink: sink.sink }),
    close: () => sink.close(),
  };
  const backend = makeBackend("fixture");
  const revisions = backend.revisions;
  if (revisions === undefined) throw new Error("fixture backend has no revisions");
  for (const row of setup.seed?.revisions ?? []) await revisions.importRevision(row);
  for (const row of setup.seed?.deltas ?? []) await revisions.importDelta(row);
  const fault = setup.faults?.telemetry;
  const telemetry: TelemetryProducerLike = {
    send: ({ messages }) => {
      if (fault !== undefined) return Promise.reject(new Error(fault));
      for (const m of messages) {
        emitted.push({
          topic: m.topic,
          key: m.key ?? null,
          value: parseEmitted(m.value),
        });
      }
      return Promise.resolve();
    },
  };
  const focus = new FocusRegister();
  const served = await serveDoor(
    {
      witness,
      revisions,
      chaos: backend.chaos,
      tags: backend.tags,
      focus,
      containers: backend.containers,
      consciousness: new ConsciousnessPublisher(transport, {
        now: () => new Date(PINNED),
      }),
      telemetry,
    },
    env,
  );
  return {
    base: served.base,
    emitted,
    focus,
    stop: () => served.rest.close(),
  };
}

async function startSidecar(setup: TapeSetup): Promise<Running & { server: Server; root: string; store: LocalEngineStore }> {
  const root = await mkdtemp(path.join(tmpdir(), "contract-tape-"));
  const store = new LocalEngineStore(
    root,
    { blobs: new FixtureBlobStore(), dial: new FixtureChaosDial() },
    { pool: null, watch: false },
  );
  const state = setup.state ?? "ready";
  const backend: SidecarBackend = {
    state: () => state,
    ports: () => (state === "ready" ? { pg: 1, chaos: 2 } : null),
    ready: () =>
      state === "ready"
        ? Promise.resolve(store)
        : state === "failed"
          ? Promise.reject(new Error("store_error: the engine failed to boot: refused"))
          : new Promise<LocalEngineStore>(() => undefined),
    root: store.root,
  };
  const server = createSidecarServer(backend);
  await new Promise<void>((resolve) => {
    server.listen(0, "127.0.0.1", resolve);
  });
  const address = server.address();
  if (address === null || typeof address !== "object") throw new Error("no address");
  return {
    base: `http://127.0.0.1:${String(address.port)}`,
    emitted: [],
    focus: undefined,
    server,
    root,
    store,
    stop: async () => {
      store.close();
      await new Promise((resolve) => server.close(resolve));
      await rm(root, { recursive: true, force: true });
    },
  };
}

function settle(): Promise<void> {
  return new Promise((resolve) => {
    setTimeout(resolve, SETTLE_MS);
  });
}

function emitsMatch(want: TapeEmit[], got: TapeEmit[]): string[] {
  const witnessed = want.some((e) => e.topic === WITNESS_TOPIC);
  const actual = witnessed ? got : got.filter((e) => e.topic !== WITNESS_TOPIC);
  return diff(want, actual, "emits");
}

async function runCase(
  c: TapeCase,
  door: "rest" | "sidecar",
): Promise<string[]> {
  const problems: string[] = [];
  const saved = new Map<string, string | undefined>();
  const clear = ["AGLAIA_TAG_SEED", ...Object.keys(c.env)];
  for (const k of clear) {
    saved.set(k, process.env[k]);
    Reflect.deleteProperty(process.env, k);
  }
  for (const [k, v] of Object.entries(c.env)) process.env[k] = v;
  const running =
    door === "sidecar"
      ? await startSidecar(c.setup ?? {})
      : await startRest(c.setup ?? {}, c.env);
  try {
    let opId = "";
    for (const [i, step] of c.steps.entries()) {
      running.emitted.length = 0;
      if (step.focus_message !== undefined) {
        if (running.focus === undefined) throw new Error("no focus register");
        handleTelemetryMessage(
          running.focus,
          JSON.stringify(step.focus_message),
          () => new Date(),
        );
        continue;
      }
      if (step.request === undefined) throw new Error(`${c.id}#${String(i)}: no request`);
      const got = await observe(running.base, step.request, opId);
      await settle();
      if (got.status === 202 && isRecord(got.body) && typeof got.body.id === "string") {
        opId = got.body.id;
      }
      const issues: string[] = [];
      const want = step.response;
      if (want === undefined) {
        issues.push("no recorded response");
      } else {
        const observed: Record<string, unknown> = {
          status: got.status,
          content_type: got.content_type,
          headers: got.headers,
          body: got.body,
        };
        const expected: Record<string, unknown> = {
          status: want.status,
          content_type: want.content_type ?? "",
          headers: want.headers ?? {},
          body: expandBody(want.body),
        };
        issues.push(...diff(expected, observed, "response"));
      }
      if (step.emits !== undefined) {
        issues.push(...emitsMatch(step.emits, running.emitted));
      }
      if (issues.length > 0) {
        problems.push(`step ${String(i)}: ${issues.join("; ")}`);
        const witnessed = step.emits !== undefined;
        process.stdout.write(
          `TAPE|${c.id}|${String(i)}|${JSON.stringify({
            status: got.status,
            content_type: got.content_type,
            headers: got.headers,
            body: got.body,
            emits: running.emitted.filter(
              (e) => witnessed || e.topic !== WITNESS_TOPIC,
            ),
          })}\n`,
        );
      }
    }
  } finally {
    await running.stop();
    for (const [k, v] of saved) {
      if (v === undefined) Reflect.deleteProperty(process.env, k);
      else process.env[k] = v;
    }
  }
  return problems;
}

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["Date"], now: new Date(PINNED) });
});

afterEach(() => {
  vi.useRealTimers();
});

for (const { file, tape } of loadTape()) {
  describe(`contract tape: ${file}`, () => {
    for (const c of tape.cases) {
      it(c.id, async () => {
        expect(await runCase(c, tape.door ?? "rest")).toEqual([]);
      });
    }
  });
}
