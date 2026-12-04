import { readdirSync, readFileSync } from "node:fs";
import { mkdtemp, rm } from "node:fs/promises";
import type { Server } from "node:http";
import { tmpdir } from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { RequestLog, witnessSink } from "@forge/stellar-core-ts";
import type { Transport } from "@forge/stellar-core-ts/kafkatopics";
import { FixtureBlobStore } from "../src/blob-store.js";
import { FixtureChaosDial } from "../src/chaos-client.js";
import type { ChaosOp } from "../src/chaos-client.js";
import {
  FocusRegister,
  handleTelemetryMessage,
} from "../src/focus-register.js";
import { LocalEngineStore } from "../src/local-store.js";
import { makeBackend } from "../src/mcp/backend.js";
import type { Backend } from "../src/mcp/backend.js";
import { ConsciousnessPublisher } from "../src/mcp/consciousness-emit.js";
import { createSidecarServer } from "../src/mcp/sidecar.js";
import type { SidecarBackend } from "../src/mcp/sidecar.js";
import type { TelemetryProducerLike } from "../src/aglaia-ingest.js";
import type {
  RevisionDeltaRow,
  RevisionRow,
  RevisionStore,
} from "../src/revision-store.js";
import { serveDoor } from "./rest-door.js";

const PINNED = "2026-12-03T12:00:00.000Z";
const WITNESS_TOPIC = "calliope._ops.calls";
const TAPE_URL = new URL("../../../contract/tape/", import.meta.url);
const TAPE_DIR = fileURLToPath(TAPE_URL);
const REPO_ROOT = fileURLToPath(new URL("../../../", import.meta.url));
const FLUSH_TURNS = 3;
const SCHEMA_FILE = "tape.schema.json";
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

interface TapeFaults {
  chaos_admit?: Json[] | null;
  held_blobs?: "fail" | null;
  jti?: string | null;
  drop_blob?: string;
}

interface TapeStep {
  request?: TapeRequest;
  focus_message?: Json;
  fault?: TapeFaults;
  chaos?: ChaosOp[];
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

interface Hooks {
  dial: FixtureChaosDial;
  blobs: FixtureBlobStore;
  scope: string;
  jti: { fault: string | null };
}

interface Running {
  base: string;
  emitted: TapeEmit[];
  focus: FocusRegister | undefined;
  hooks: Hooks | undefined;
  requiresEmits: boolean;
  stop: () => Promise<void>;
}

type Rule = (v: unknown) => boolean;

function text(re: RegExp): Rule {
  return (v) => typeof v === "string" && re.test(v);
}

const PLACEHOLDERS: Record<string, Rule> = {
  "<<instant>>": text(/^\d{4}-\d\d-\d\dT[\d:.]+(Z|[+-]\d\d:\d\d)$/),
  "<<uuid>>": text(/^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$/),
  "<<hex64>>": text(/^[0-9a-f]{64}$/),
  "<<hex32>>": text(/^[0-9a-f]{32}$/),
  "<<ip>>": text(/^(::ffff:)?(\d{1,3}\.){3}\d{1,3}$|^[0-9a-f:]+$/i),
  "<<listener>>": text(/^plaintext:\d+$/),
  "<<number>>": (v) => typeof v === "number" && Number.isFinite(v),
  "<<string>>": (v) => typeof v === "string" && v !== "",
  "<<any>>": (v) => v !== undefined,
};

function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

function render(v: unknown): string {
  return v === undefined ? "undefined" : JSON.stringify(v);
}

function mismatch(want: unknown, got: unknown, at: string): string[] {
  return [`${at}: want ${render(want)}, got ${render(got)}`];
}

function diffList(want: unknown[], got: unknown, at: string): string[] {
  if (!Array.isArray(got) || got.length !== want.length) {
    return mismatch(want, got, at);
  }
  return want.flatMap((w, i) => diff(w, got[i], `${at}[${String(i)}]`));
}

function diffRecord(
  want: Record<string, unknown>,
  got: unknown,
  at: string,
): string[] {
  if (!isRecord(got)) return mismatch(want, got, at);
  const keys = new Set([...Object.keys(want), ...Object.keys(got)]);
  return [...keys].flatMap((k) => {
    if (!(k in want)) return [`${at}.${k}: unexpected ${render(got[k])}`];
    if (!(k in got)) return [`${at}.${k}: missing, want ${render(want[k])}`];
    return diff(want[k], got[k], `${at}.${k}`);
  });
}

function diffScalar(want: unknown, got: unknown, at: string): string[] {
  return Object.is(want, got) ? [] : mismatch(want, got, at);
}

function diffPlaceholder(want: string, got: unknown, at: string): string[] {
  const rule = PLACEHOLDERS[want];
  if (rule === undefined) return diffScalar(want, got, at);
  return rule(got) ? [] : mismatch(want, got, at);
}

/** The differences between a recorded value and an observed one. */
function diff(want: unknown, got: unknown, at: string): string[] {
  if (typeof want === "string") return diffPlaceholder(want, got, at);
  if (Array.isArray(want)) return diffList(want, got, at);
  if (isRecord(want)) return diffRecord(want, got, at);
  return diffScalar(want, got, at);
}

/** An emitted value as a document; a 63-bit source_id is a raw integer on
 *  the wire and a decimal string here. */
function parseEmitted(value: string | null | undefined): Json {
  if (value === null || value === undefined) return null;
  const quoted = value.replace(/"source_id":(\d{16,})/g, '"source_id":"$1"');
  return JSON.parse(quoted) as Json;
}

function expandBody(body: Json): unknown {
  if (!isRecord(body) || Object.keys(body).length !== 1) return body;
  const file = body.$file;
  if (typeof file !== "string") return body;
  const text = readFileSync(path.join(REPO_ROOT, file), "utf8");
  return JSON.parse(text) as unknown;
}

function loadTape(): { file: string; tape: TapeFile }[] {
  return readdirSync(TAPE_DIR)
    .filter((f) => f.endsWith(".json") && f !== SCHEMA_FILE)
    .sort()
    .map((file) => {
      const text = readFileSync(path.join(TAPE_DIR, file), "utf8");
      return { file, tape: JSON.parse(text) as TapeFile };
    });
}

function mediaType(raw: string | null): string {
  return (raw ?? "").split(";")[0]?.trim().toLowerCase() ?? "";
}

function parseBody(text: string, contentType: string): Json {
  if (!contentType.includes("json")) return text;
  try {
    return JSON.parse(text) as Json;
  } catch {
    return text;
  }
}

function hasContentType(headers: Record<string, string>): boolean {
  return Object.keys(headers).some((k) => k.toLowerCase() === "content-type");
}

function requestInit(r: TapeRequest): RequestInit {
  const headers: Record<string, string> = { ...r.headers };
  let body: string | undefined;
  if (r.raw_body !== undefined) {
    body = r.raw_body;
  } else if (r.body !== undefined) {
    body = JSON.stringify(r.body);
    if (!hasContentType(headers)) headers["Content-Type"] = "application/json";
  }
  return { method: r.method, headers, body };
}

async function observe(
  base: string,
  r: TapeRequest,
  opId: string,
): Promise<Observed> {
  const query = new URLSearchParams(r.query).toString();
  const suffix = query === "" ? "" : `?${query}`;
  const url = `${base}${r.path.replace("<<op>>", opId)}${suffix}`;
  const res = await fetch(url, requestInit(r));
  const text = await res.text();
  const contentType = mediaType(res.headers.get("content-type"));
  const seen: Record<string, string> = {};
  for (const name of RECORDED_HEADERS) {
    const v = res.headers.get(name);
    if (v !== null) seen[name] = v;
  }
  return {
    status: res.status,
    content_type: contentType,
    headers: seen,
    body: parseBody(text, contentType),
  };
}

function emitter(emitted: TapeEmit[]): Transport {
  return {
    produce: (topic, key, value) => {
      emitted.push({ topic, key, value: parseEmitted(value) });
    },
  };
}

function telemetryDouble(
  emitted: TapeEmit[],
  fault: string | undefined,
): TelemetryProducerLike {
  return {
    send: ({ messages }) => {
      if (fault !== undefined) return Promise.reject(new Error(fault));
      for (const m of messages) {
        const value = parseEmitted(m.value);
        emitted.push({ topic: m.topic, key: m.key ?? null, value });
      }
      return Promise.resolve();
    },
  };
}

function fixtureHooks(backend: Backend, revisions: RevisionStore): Hooks {
  const dial = backend.chaos?.dial;
  const blobs = backend.containers?.blobs;
  if (!(dial instanceof FixtureChaosDial)) throw new Error("no fixture dial");
  if (!(blobs instanceof FixtureBlobStore)) throw new Error("no fixture blobs");
  const jti: { fault: string | null } = { fault: null };
  const claim = revisions.claimJti.bind(revisions);
  revisions.claimJti = (id, exp) => {
    if (jti.fault !== null) return Promise.reject(new Error(jti.fault));
    return claim(id, exp);
  };
  return { dial, blobs, scope: backend.chaos?.scope ?? "notes", jti };
}

function applyFault(hooks: Hooks, fault: TapeFaults): void {
  if (fault.chaos_admit !== undefined) {
    hooks.dial.refuseWith = fault.chaos_admit;
  }
  if (fault.held_blobs !== undefined) {
    hooks.dial.failHeldBlobs = fault.held_blobs === "fail";
  }
  if (fault.jti !== undefined) hooks.jti.fault = fault.jti;
  if (fault.drop_blob !== undefined) hooks.blobs.reapIds([fault.drop_blob]);
}

async function applyHooks(running: Running, step: TapeStep): Promise<void> {
  const hooks = running.hooks;
  if (hooks === undefined) throw new Error("no fixture hooks");
  if (step.fault !== undefined) applyFault(hooks, step.fault);
  if (step.chaos !== undefined) await hooks.dial.admit(step.chaos, hooks.scope);
}

async function startRest(
  setup: TapeSetup,
  env: Record<string, string>,
): Promise<Running> {
  const emitted: TapeEmit[] = [];
  const transport = emitter(emitted);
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
  if (revisions === undefined) throw new Error("no revision store");
  const hooks = fixtureHooks(backend, revisions);
  for (const row of setup.seed?.revisions ?? []) {
    await revisions.importRevision(row);
  }
  for (const row of setup.seed?.deltas ?? []) {
    await revisions.importDelta(row);
  }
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
      telemetry: telemetryDouble(emitted, setup.faults?.telemetry),
    },
    env,
  );
  return {
    base: served.base,
    emitted,
    focus,
    hooks,
    requiresEmits: true,
    stop: () => served.rest.close(),
  };
}

function sidecarBackend(
  state: "ready" | "booting" | "failed",
  store: LocalEngineStore,
): SidecarBackend {
  const failure = new Error("store_error: the engine failed to boot: refused");
  const never = new Promise<LocalEngineStore>(() => undefined);
  const ready = {
    ready: Promise.resolve(store),
    booting: never,
    failed: Promise.reject(failure),
  };
  ready.failed.catch(() => undefined);
  return {
    state: () => state,
    ports: () => (state === "ready" ? { pg: 1, chaos: 2 } : null),
    ready: () => ready[state],
    root: store.root,
  };
}

async function startSidecar(setup: TapeSetup): Promise<Running> {
  const root = await mkdtemp(path.join(tmpdir(), "contract-tape-"));
  const facet = { blobs: new FixtureBlobStore(), dial: new FixtureChaosDial() };
  const store = new LocalEngineStore(root, facet, { pool: null, watch: false });
  const backend = sidecarBackend(setup.state ?? "ready", store);
  const server: Server = createSidecarServer(backend);
  await new Promise<void>((resolve) => {
    server.listen(0, "127.0.0.1", resolve);
  });
  const address = server.address();
  if (address === null || typeof address !== "object") {
    throw new Error("no address");
  }
  return {
    base: `http://127.0.0.1:${String(address.port)}`,
    emitted: [],
    focus: undefined,
    hooks: undefined,
    requiresEmits: false,
    stop: async () => {
      store.close();
      await new Promise((resolve) => server.close(resolve));
      await rm(root, { recursive: true, force: true });
    },
  };
}

async function flush(): Promise<void> {
  for (let i = 0; i < FLUSH_TURNS; i += 1) {
    await new Promise<void>((resolve) => {
      setImmediate(resolve);
    });
  }
}

function emitsDiff(want: TapeEmit[], got: TapeEmit[]): string[] {
  const witnessed = want.some((e) => e.topic === WITNESS_TOPIC);
  const actual = witnessed ? got : got.filter((e) => e.topic !== WITNESS_TOPIC);
  return diff(want, actual, "emits");
}

function metricsDiff(names: unknown, body: Json): string[] {
  if (!Array.isArray(names) || typeof body !== "string") {
    return ["response.body: want metrics text"];
  }
  const lines = body.split("\n").filter((l) => l.startsWith("# TYPE "));
  const have = new Set(lines.map((l) => l.split(" ")[2]));
  return names
    .filter((n) => typeof n !== "string" || !have.has(n))
    .map((n) => `response.body: missing metric ${render(n)}`);
}

function responseDiff(want: TapeResponse | undefined, got: Observed): string[] {
  if (want === undefined) return [];
  const body = expandBody(want.body);
  const names = isRecord(body) ? body.$metric_names : undefined;
  const expected = {
    status: want.status,
    content_type: want.content_type ?? "",
    headers: want.headers ?? {},
    body: names === undefined ? body : got.body,
  };
  const extra = names === undefined ? [] : metricsDiff(names, got.body);
  return [...diff(expected, got, "response"), ...extra];
}

const unrecorded: string[] = [];

function report(id: string, i: number, got: Observed, emits: TapeEmit[]): void {
  const line = JSON.stringify({ ...got, emits });
  unrecorded.push(`TAPE|${id}|${String(i)}|${line}`);
}

function feedFocus(running: Running, message: Json): void {
  if (running.focus === undefined) throw new Error("no focus register");
  const raw = JSON.stringify(message);
  handleTelemetryMessage(running.focus, raw, () => new Date());
}

function opIdOf(got: Observed, previous: string): string {
  if (got.status !== 202 || !isRecord(got.body)) return previous;
  const id = got.body.id;
  return typeof id === "string" ? id : previous;
}

async function runStep(
  running: Running,
  c: TapeCase,
  i: number,
  opId: string,
): Promise<{ problem: string | undefined; opId: string }> {
  const step = c.steps[i];
  if (step?.request === undefined) throw new Error(`${c.id}#${String(i)}`);
  running.emitted.length = 0;
  const got = await observe(running.base, step.request, opId);
  await flush();
  const next = opIdOf(got, opId);
  const issues = responseDiff(step.response, got);
  if (step.emits !== undefined) {
    issues.push(...emitsDiff(step.emits, running.emitted));
  }
  const complete =
    step.response !== undefined &&
    (step.emits !== undefined || !running.requiresEmits);
  if (issues.length === 0 && complete) {
    return { problem: undefined, opId: next };
  }
  const witnessed = step.emits !== undefined;
  const emits = running.emitted.filter(
    (e) => witnessed || e.topic !== WITNESS_TOPIC,
  );
  report(c.id, i, got, emits);
  if (issues.length === 0) return { problem: undefined, opId: next };
  return { problem: `step ${String(i)}: ${issues.join("; ")}`, opId: next };
}

async function runSteps(running: Running, c: TapeCase): Promise<string[]> {
  const problems: string[] = [];
  let opId = "";
  for (const [i, step] of c.steps.entries()) {
    if (step.focus_message !== undefined) {
      feedFocus(running, step.focus_message);
      continue;
    }
    if (step.fault !== undefined || step.chaos !== undefined) {
      await applyHooks(running, step);
      continue;
    }
    const out = await runStep(running, c, i, opId);
    opId = out.opId;
    if (out.problem !== undefined) problems.push(out.problem);
  }
  return problems;
}

function patchEnv(env: Record<string, string>): () => void {
  const saved = new Map<string, string | undefined>();
  for (const k of ["AGLAIA_TAG_SEED", ...Object.keys(env)]) {
    saved.set(k, process.env[k]);
    Reflect.deleteProperty(process.env, k);
  }
  for (const [k, v] of Object.entries(env)) process.env[k] = v;
  return () => {
    for (const [k, v] of saved) {
      if (v === undefined) Reflect.deleteProperty(process.env, k);
      else process.env[k] = v;
    }
  };
}

function start(c: TapeCase, door: "rest" | "sidecar"): Promise<Running> {
  const setup = c.setup ?? {};
  if (door === "sidecar") return startSidecar(setup);
  return startRest(setup, c.env);
}

async function runCase(
  c: TapeCase,
  door: "rest" | "sidecar",
): Promise<string[]> {
  const restore = patchEnv(c.env);
  const running = await start(c, door);
  try {
    return await runSteps(running, c);
  } finally {
    await running.stop();
    restore();
  }
}

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["Date"], now: new Date(PINNED) });
});

afterEach(() => {
  vi.useRealTimers();
});

for (const { file, tape } of loadTape()) {
  for (const c of tape.cases) {
    it(`${file}: ${c.id}`, async () => {
      expect(await runCase(c, tape.door ?? "rest")).toEqual([]);
    });
  }
}

it("every step carries its recorded response", () => {
  if (unrecorded.length > 0) expect.fail(unrecorded.join("\n"));
});
