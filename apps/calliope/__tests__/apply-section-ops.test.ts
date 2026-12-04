/**
 * A11 — the `apply_section_ops` tool wrapper: wire ops decode (snake_case)
 * into the store's {@link SectionOp} and the store's answer maps back.
 */
import { describe, expect, it } from "vitest";
import { applySectionOps } from "../src/mcp/tools.js";
import type { SectionOp } from "../src/types.js";

function recorder() {
  const batches: { nodeId: string; ops: SectionOp[] }[] = [];
  const client = {
    applySectionOps: (nodeId: string, ops: SectionOp[]) => {
      batches.push({ nodeId, ops });
      return Promise.resolve({
        sections: [{ id: "s1", text: "t", orderKey: "a0" }],
        applied: [{ id: "s1", orderKey: "a0" }],
      });
    },
  };
  return { client, batches };
}

describe("apply_section_ops tool", () => {
  it("decodes wire ops (snake_case) and hands the batch to the store", async () => {
    const { client, batches } = recorder();
    const result = await applySectionOps(client, "n1", [
      { op: "update", section_id: "b", text: "beta edited" },
      { op: "update", section_id: "c", text: "moved", order_key: "09" },
      { op: "add", text: "wedged", order_key: "015" },
      { op: "delete", section_id: "a" },
      { op: "reorder", section_id: "d", order_key: "9" },
    ]);
    expect(batches).toEqual([
      {
        nodeId: "n1",
        ops: [
          { op: "update", sectionId: "b", text: "beta edited" },
          { op: "update", sectionId: "c", text: "moved", orderKey: "09" },
          { op: "add", text: "wedged", orderKey: "015" },
          { op: "delete", sectionId: "a" },
          { op: "reorder", sectionId: "d", orderKey: "9" },
        ],
      },
    ]);
    expect(result).toEqual({
      sections: [{ id: "s1", text: "t", orderKey: "a0" }],
      applied: [{ id: "s1", orderKey: "a0" }],
    });
  });

  it("rejects a malformed wire op naming the index and field, applying nothing", async () => {
    const { client, batches } = recorder();
    await expect(
      applySectionOps(client, "n1", [{ op: "add", text: "no key" }]),
    ).rejects.toThrow(/op\[0\].*order_key/);
    await expect(
      applySectionOps(client, "n1", [{ op: "delete" }]),
    ).rejects.toThrow(/op\[0\].*section_id/);
    expect(batches).toEqual([]);
  });
});
