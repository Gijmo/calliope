import { sequence } from "../../src/order-key.js";
import type { NoteBodies, Section, SectionInput } from "../../src/types.js";

/** An in-memory {@link NoteBodies}: per-node sections, replaced on every save.
 *  For tests of verbs that take a body surface but do not exercise the tree. */
export class MemoryBodies implements NoteBodies {
  readonly #bodies = new Map<string, Section[]>();
  #seq = 0;

  constructor(seed?: Record<string, readonly SectionInput[]>) {
    for (const [nodeId, sections] of Object.entries(seed ?? {})) {
      this.#bodies.set(nodeId, this.#materialize(nodeId, sections));
    }
  }

  readBody(nodeId: string): Promise<Section[]> {
    return Promise.resolve([...(this.#bodies.get(nodeId) ?? [])]);
  }

  saveBody(nodeId: string, sections: SectionInput[]): Promise<void> {
    this.#bodies.set(nodeId, this.#materialize(nodeId, sections));
    return Promise.resolve();
  }

  #materialize(nodeId: string, sections: readonly SectionInput[]): Section[] {
    return sequence(sections.length).map((orderKey, i) => ({
      id: `${nodeId}#${String(this.#seq++)}`,
      text: sections[i]?.text ?? "",
      orderKey,
    }));
  }
}
