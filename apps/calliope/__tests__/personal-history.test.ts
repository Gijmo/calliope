import { afterEach, describe, expect, it } from "vitest";
import {
  CODE_PERSONAL_HISTORY_DENIED,
  ENV_PERSONAL_HISTORY_GUARD,
  personalHistory,
} from "@forge/stellar-core-ts/rest";
import { STAR } from "../src/mcp/rest.js";
import { recordingWitness, serveDoor, toolRecords } from "./rest-door.js";

const closers: (() => Promise<void>)[] = [];
afterEach(async () => {
  for (const c of closers.splice(0)) await c();
});

/** What the waypoint writes for a verified Kairos token. */
const caller = (sub: string, cls: string): Record<string, string> => ({
  "x-kairos-sub": sub,
  "x-kairos-class": cls,
});
const GUEST = caller("spiffe://notusmi.com/human/guest", "human");
const ROB = caller("spiffe://notusmi.com/human/robfischer1", "human");
const SESSION = caller(
  "spiffe://notusmi.com/session/00000000-0000-4000-8000-000000000001",
  "interactive_session",
);

async function door(env: Record<string, string> = {}) {
  const w = recordingWitness();
  const { rest, base } = await serveDoor({ witness: w.witness }, env);
  closers.push(() => rest.close());
  return { base, got: w.got };
}

describe("calliope refuses a human who is not Rob, in the star itself", () => {
  it("declares itself a personal-history star", () => {
    expect(personalHistory(STAR)).toBe(true);
  });

  it.each([
    ["GET", "/v1/list_tags"],
    ["GET", "/v1/search?query=x"],
    ["GET", "/v1/read_container?container=c"],
    ["POST", "/v1/create_note"],
    ["GET", "/openapi.json"],
  ])(
    "%s %s: 403 personal_history_denied, no verb runs",
    async (method, path) => {
      const { base, got } = await door();
      const res = await fetch(`${base}${path}`, {
        method,
        headers: { "Content-Type": "application/json", ...GUEST },
        body: method === "POST" ? JSON.stringify({ title: "T" }) : undefined,
      });
      expect(res.status).toBe(403);
      expect(res.headers.get("X-Star")).toBe(STAR);
      const r = (await res.json()) as { code: string; detail: string };
      expect(r.code).toBe(CODE_PERSONAL_HISTORY_DENIED);
      expect(r.detail).toContain(
        '"spiffe://notusmi.com/human/guest" is not Rob — no grant opens it (R31, data.personal_history)',
      );
      expect(toolRecords(got)).toHaveLength(0);
    },
  );

  it.each([
    ["Rob", ROB],
    ["a session", SESSION],
    ["an unattributed call", {}],
  ])("%s reaches the verb", async (_name, headers) => {
    const { base, got } = await door();
    const res = await fetch(`${base}/v1/list_tags`, { headers });
    expect(res.status).toBe(200);
    expect(toolRecords(got).map((r) => r.verb)).toContain("list_tags");
  });

  it("the document carries x-personal-history", async () => {
    const { base } = await door();
    const spec = await fetch(`${base}/openapi.json`);
    const doc = (await spec.json()) as Record<string, unknown>;
    expect(doc["x-personal-history"]).toBe(true);
  });

  it("the rollback switch serves the guest and keeps the mark", async () => {
    const { base } = await door({ [ENV_PERSONAL_HISTORY_GUARD]: "off" });
    const res = await fetch(`${base}/v1/list_tags`, { headers: GUEST });
    expect(res.status).toBe(200);
    const spec = await fetch(`${base}/openapi.json`);
    const doc = (await spec.json()) as Record<string, unknown>;
    expect(doc["x-personal-history"]).toBe(true);
  });
});
