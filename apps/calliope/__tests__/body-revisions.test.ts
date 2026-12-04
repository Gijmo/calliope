import { describe, expect, it } from "vitest";
import { readBodyAt, readBodyRevisions } from "../src/mcp/tools.js";
import type { RevisionMeta } from "../src/types.js";

const REVISIONS: RevisionMeta[] = [
  {
    revision: "r2",
    kind: "edit",
    authoredBy: "human",
    kafkaOffset: null,
    sections: 2,
  },
  {
    revision: "r1",
    kind: "save",
    authoredBy: "human",
    kafkaOffset: null,
    sections: 2,
  },
];

describe("read_body_revisions / read_body_at handlers", () => {
  it("pass the store's write-events and reconstruction through the tool layer", async () => {
    const calls: unknown[][] = [];
    const client = {
      readRevisions: (nodeId: string, limit?: number) => {
        calls.push([nodeId, limit]);
        return Promise.resolve(REVISIONS);
      },
      readRevisionAt: (nodeId: string, revision: string) => {
        calls.push([nodeId, revision]);
        return Promise.resolve([
          { id: "s1", text: "a", orderKey: "a0" },
          { id: "s2", text: "b", orderKey: "a1" },
        ]);
      },
    };
    expect(await readBodyRevisions(client, "n1", 5)).toEqual({
      revisions: REVISIONS,
    });
    const at = await readBodyAt(client, "n1", "r1");
    expect(at.revision).toBe("r1");
    expect(at.sections).toEqual([
      { id: "s1", text: "a", orderKey: "a0" },
      { id: "s2", text: "b", orderKey: "a1" },
    ]);
    expect(calls).toEqual([
      ["n1", 5],
      ["n1", "r1"],
    ]);
  });
});
