import { describe, expect, it } from "vitest";
import {
  CONSUMER_GROUP,
  FocusRegister,
  handleTelemetryMessage,
  resolveBootstrap,
} from "../src/focus-register.js";
import { look as lookVerb, unpin } from "../src/mcp/tools.js";
import { isBodyPointer, type BodyPointer } from "../src/types.js";
import { MemoryBodies } from "./helpers/memory-bodies.js";
import { look } from "../src/mcp/tools.js";

const pointer = (over?: Partial<BodyPointer>): BodyPointer => ({
  kind: "body",
  node: "n1",
  section: "s1",
  offsetFrom: 0,
  offsetTo: 6,
  text: "stable",
  ts: "2026-08-13T00:00:00.000Z",
  ...over,
});

/**
 * One wire message: a COMPLETE A15 envelope, as charon's contract producer
 * builds it. The envelope's required fields (`v`, `ts`, `nodeId`,
 * `eventId`) are not optional on this topic — the fold reads through the
 * contract's generated decode, so a fixture missing them is not a message
 * the topic can carry.
 */
const msg = (over: Record<string, unknown>): string =>
  JSON.stringify({
    v: 1,
    ts: "2026-08-13T00:00:00.000Z",
    nodeId: "n1",
    eventId: "e1",
    ...over,
  });

describe("the BodyPointer mirror — pinned against theia 058", () => {
  it("accepts the well-formed shape and tolerates unknown kinds", () => {
    expect(isBodyPointer(pointer())).toBe(true);
    const future: unknown = { ...pointer(), kind: "star-card" };
    expect(() => isBodyPointer(future)).not.toThrow();
    expect(isBodyPointer(future)).toBe(false);
    expect(isBodyPointer(null)).toBe(false);
    expect(isBodyPointer({ ...pointer(), offsetFrom: "0" })).toBe(false);
  });
});

describe("FocusRegister — the LWW broadcast slot", () => {
  it("is last-write-wins and reads never mutate", () => {
    const reg = new FocusRegister();
    expect(reg.current()).toBeNull();
    reg.set(pointer({ section: "first" }), "t1");
    reg.set(pointer({ section: "second" }), "t2");
    expect(reg.current()?.pointer.section).toBe("second");
    reg.current();
    reg.current();
    expect(reg.current()?.pointer.section).toBe("second");
    expect(reg.current()?.receivedAt).toBe("t2");
  });
});

describe("handleTelemetryMessage — the pure fold", () => {
  const now = () => new Date("2026-08-13T12:00:00.000Z");

  it("folds a selection-change carrying a valid pointer", () => {
    const reg = new FocusRegister();
    handleTelemetryMessage(
      reg,
      msg({ type: "selection-change", pointer: pointer() }),
      now,
    );
    expect(reg.current()?.pointer.section).toBe("s1");
    expect(reg.current()?.receivedAt).toBe("2026-08-13T12:00:00.000Z");
  });

  it("is last-write-wins across messages — one event per message", () => {
    const reg = new FocusRegister();
    for (const section of ["a", "b"]) {
      handleTelemetryMessage(
        reg,
        msg({ type: "selection-change", pointer: pointer({ section }) }),
        now,
      );
    }
    expect(reg.current()?.pointer.section).toBe("b");
  });

  it("ignores a JSON ARRAY — no producer on this topic writes one", () => {
    const reg = new FocusRegister();
    handleTelemetryMessage(
      reg,
      JSON.stringify([{ type: "selection-change", pointer: pointer() }]),
      now,
    );
    expect(reg.current()).toBeNull();
  });

  it("ignores other events, pointerless selections, guard failures, malformed JSON", () => {
    const reg = new FocusRegister();
    handleTelemetryMessage(reg, msg({ type: "doc-change" }), now);
    handleTelemetryMessage(
      reg,
      msg({ type: "selection-change", from: 1, to: 5 }),
      now,
    );
    handleTelemetryMessage(
      reg,
      msg({ type: "selection-change", pointer: { kind: "star-card" } }),
      now,
    );
    handleTelemetryMessage(reg, "{not json", now);
    handleTelemetryMessage(reg, undefined, now);
    handleTelemetryMessage(reg, "", now);
    expect(reg.current()).toBeNull();
  });

  it("TOLERATES a type it has never heard of — never throws, never folds", () => {
    const reg = new FocusRegister();
    reg.set(pointer({ section: "held" }), "t0");
    for (const type of ["cursor-warp", "doc-change", "session-start"]) {
      expect(() => {
        handleTelemetryMessage(reg, msg({ type, pointer: pointer() }), now);
      }).not.toThrow();
    }
    expect(reg.current()?.pointer.section).toBe("held");
  });

  it("TOLERATES a pointer kind it does not know", () => {
    const reg = new FocusRegister();
    handleTelemetryMessage(
      reg,
      msg({
        type: "selection-change",
        pointer: { ...pointer(), kind: "star-card" },
      }),
      now,
    );
    expect(reg.current()).toBeNull();
  });

  it("skips a record the contract refuses rather than throwing", () => {
    const reg = new FocusRegister();
    for (const missing of ["v", "ts", "nodeId", "eventId"]) {
      const wire = Object.fromEntries(
        Object.entries(
          JSON.parse(
            msg({ type: "selection-change", pointer: pointer() }),
          ) as Record<string, unknown>,
        ).filter(([k]) => k !== missing),
      );
      expect(() => {
        handleTelemetryMessage(reg, JSON.stringify(wire), now);
      }).not.toThrow();
    }
    expect(reg.current()).toBeNull();
  });
});

describe("look — read the register, verify the witness", () => {
  it("answers { focus: null } on an empty register — not an error", async () => {
    const client = new MemoryBodies();
    expect(await look(client, new FocusRegister())).toEqual({
      focus: null,
      pins: [],
    });
  });

  it("drift none: the excerpt still exists in the live block", async () => {
    const client = new MemoryBodies({
      n1: [{ text: "stable prose here" }],
    });
    const body = await client.readBody("n1");
    const sec = body[0];
    if (sec === undefined) throw new Error("seed failed");
    const reg = new FocusRegister();
    reg.set(pointer({ section: sec.id }), "t1");
    const r = await look(client, reg);
    expect(r.focus?.drift).toBe("none");
    expect(r.focus?.pointer.text).toBe("stable");
    expect(r.focus?.current_text).toBeUndefined();
  });

  it("drift drifted: the excerpt is gone from the block — current text included", async () => {
    const client = new MemoryBodies({
      n1: [{ text: "totally rewritten paragraph" }],
    });
    const body = await client.readBody("n1");
    const sec = body[0];
    if (sec === undefined) throw new Error("seed failed");
    const reg = new FocusRegister();
    reg.set(pointer({ section: sec.id }), "t1");
    const r = await look(client, reg);
    expect(r.focus?.drift).toBe("drifted");
    expect(r.focus?.current_text).toBe("totally rewritten paragraph");
  });

  it("drift gone: the block no longer resolves", async () => {
    const client = new MemoryBodies({ n1: [{ text: "anything" }] });
    const reg = new FocusRegister();
    reg.set(pointer({ section: "no-such-block" }), "t1");
    const r = await look(client, reg);
    expect(r.focus?.drift).toBe("gone");
    expect(r.focus?.current_text).toBeUndefined();
  });

  it("reading the verb does not consume the focus", async () => {
    const client = new MemoryBodies({ n1: [{ text: "stable" }] });
    const body = await client.readBody("n1");
    const sec = body[0];
    if (sec === undefined) throw new Error("seed failed");
    const reg = new FocusRegister();
    reg.set(pointer({ section: sec.id }), "t1");
    await look(client, reg);
    const again = await look(client, reg);
    expect(again.focus).not.toBeNull();
  });
});

describe("the pin store — stack, dedupe, unpin", () => {
  const now = () => new Date("2026-08-13T12:00:00.000Z");

  it("stacks pins in arrival order and dedupes redeliveries", () => {
    const reg = new FocusRegister();
    reg.pin("p1", pointer({ section: "a" }), "t1");
    reg.pin("p2", pointer({ section: "b" }), "t2");
    reg.pin("p1", pointer({ section: "z" }), "t3");
    expect(reg.pins().map((p) => p.pinId)).toEqual(["p1", "p2"]);
    expect(reg.pins()[0]?.pointer.section).toBe("a");
  });

  it("unpin removes exactly one; reads never mutate; focus is independent", () => {
    const reg = new FocusRegister();
    reg.set(pointer({ section: "live" }), "t0");
    reg.pin("p1", pointer({ section: "a" }), "t1");
    reg.pin("p2", pointer({ section: "b" }), "t2");
    reg.pins();
    reg.pins();
    expect(reg.unpin("p1")).toBe(true);
    expect(reg.unpin("p1")).toBe(false);
    expect(reg.pins().map((p) => p.pinId)).toEqual(["p2"]);
    expect(reg.current()?.pointer.section).toBe("live");
    reg.set(pointer({ section: "moved-on" }), "t9");
    expect(reg.pins().map((p) => p.pinId)).toEqual(["p2"]);
  });

  it("the fold accepts pointer-pin events and ignores malformed ones", () => {
    const reg = new FocusRegister();
    handleTelemetryMessage(
      reg,
      msg({
        type: "pointer-pin",
        pinId: "p1",
        pointer: pointer({ section: "a" }),
      }),
      now,
    );
    handleTelemetryMessage(
      reg,
      msg({ type: "pointer-pin", pointer: pointer() }),
      now,
    );
    handleTelemetryMessage(
      reg,
      msg({ type: "pointer-pin", pinId: "", pointer: pointer() }),
      now,
    );
    handleTelemetryMessage(
      reg,
      msg({ type: "pointer-pin", pinId: "px", pointer: { k: 1 } }),
      now,
    );
    expect(reg.pins().map((p) => p.pinId)).toEqual(["p1"]);
  });

  it("pins ONLY on pointer-pin — another type carrying a pinId is not a pin", () => {
    const reg = new FocusRegister();
    for (const type of ["doc-change", "session-end", "cursor-warp"]) {
      handleTelemetryMessage(
        reg,
        msg({ type, pinId: "forged", pointer: pointer() }),
        now,
      );
    }
    expect(reg.pins()).toEqual([]);
  });
});

describe("look with pins + the unpin verb", () => {
  it("three pins all resolve, arrival order, per-pin drift", async () => {
    const client = new MemoryBodies({
      n1: [{ text: "stable prose here" }],
    });
    const body = await client.readBody("n1");
    const sec = body[0];
    if (sec === undefined) throw new Error("seed failed");
    const reg = new FocusRegister();
    reg.pin("p1", pointer({ section: sec.id, text: "stable" }), "t1");
    reg.pin("p2", pointer({ section: sec.id, text: "vanished words" }), "t2");
    reg.pin("p3", pointer({ section: "no-such-block", text: "x" }), "t3");
    const r = await lookVerb(client, reg);
    expect(r.pins.map((p) => p.pin_id)).toEqual(["p1", "p2", "p3"]);
    expect(r.pins.map((p) => p.drift)).toEqual(["none", "drifted", "gone"]);
    expect(r.pins[1]?.current_text).toBe("stable prose here");
    expect(reg.pins().length).toBe(3);
  });

  it("unpin clears one pin; unknown id is a structured miss", () => {
    const reg = new FocusRegister();
    reg.pin("p1", pointer(), "t1");
    expect(unpin(reg, "p1")).toEqual({ removed: true, pin_id: "p1" });
    expect(unpin(reg, "p1")).toMatchObject({ code: "not_found" });
    expect(unpin(reg, "never")).toMatchObject({ code: "not_found" });
  });
});

describe("pointer-live-clear (030 / Look At This F7)", () => {
  const now = () => new Date("2026-08-13T12:00:00.000Z");

  it("retires the ambient slot; pins survive; idempotent on empty", () => {
    const reg = new FocusRegister();
    reg.set(pointer({ section: "ambient" }), "t0");
    reg.pin("p1", pointer({ section: "pinned" }), "t1");
    handleTelemetryMessage(reg, msg({ type: "pointer-live-clear" }), now);
    expect(reg.current()).toBeNull();
    expect(reg.pins().map((p) => p.pinId)).toEqual(["p1"]);
    handleTelemetryMessage(reg, msg({ type: "pointer-live-clear" }), now);
    expect(reg.current()).toBeNull();
    handleTelemetryMessage(
      reg,
      msg({ type: "selection-change", pointer: pointer() }),
      now,
    );
    expect(reg.current()?.pointer.section).toBe("s1");
  });
});

describe("the pointer's capture moment is an instant or the event is skipped", () => {
  it("drops a selection or pin whose ts is not an RFC 3339 date-time", () => {
    const reg = new FocusRegister();
    const now = () => new Date("2026-08-13T12:00:00.000Z");
    for (const ts of ["", "yesterday", "1760000000", "2026-08-13T00:00:00"]) {
      handleTelemetryMessage(
        reg,
        msg({ type: "selection-change", pointer: pointer({ ts }) }),
        now,
      );
      handleTelemetryMessage(
        reg,
        msg({ type: "pointer-pin", pinId: "p", pointer: pointer({ ts }) }),
        now,
      );
    }
    expect(reg.current()).toBeNull();
    expect(reg.pins()).toEqual([]);
  });
});

describe("the consumer's group and bootstrap", () => {
  it("joins the one calliope-focus-register group", () => {
    expect(CONSUMER_GROUP).toBe("calliope-focus-register");
  });

  it("falls back to the pantheon redpanda listener when KAFKA_BOOTSTRAP is unset or blank", () => {
    expect(resolveBootstrap({})).toBe("redpanda:29092");
    expect(resolveBootstrap({ KAFKA_BOOTSTRAP: "" })).toBe("redpanda:29092");
    expect(resolveBootstrap({ KAFKA_BOOTSTRAP: "   " })).toBe("redpanda:29092");
  });

  it("takes a set KAFKA_BOOTSTRAP, trimmed", () => {
    expect(resolveBootstrap({ KAFKA_BOOTSTRAP: " b:9092 " })).toBe("b:9092");
  });
});
