import test from "node:test";
import assert from "node:assert/strict";
import { MAX_AREA, MAX_PART_PX, MAX_SIDE, planImage, sliceWindows, splitIntoParts, imageFileName } from "./image-model.js";

const lines = (count, height = 20, top = 24) => Array.from({ length: count }, (_, i) => ({ top: top + i * height, bottom: top + (i + 1) * height, line: height }));

test("normal content is rendered at 2x or the device ratio with parts below the Teams limit", () => {
  const plan = planImage(800, 1);
  assert.equal(plan.scale, 2);
  assert.equal(plan.maxHeight * plan.scale <= MAX_PART_PX, true);
  assert.equal(planImage(800, 3).scale, 3);
});

test("very wide content lowers the scale so a full part stays within the canvas limits", () => {
  const plan = planImage(12000, 2);
  assert.ok(plan.width * plan.scale <= MAX_SIDE);
  assert.ok(plan.width * plan.scale * plan.maxHeight * plan.scale <= MAX_AREA);
});

test("short content stays one part", () => {
  const atoms = lines(30);
  assert.deepEqual(splitIntoParts(atoms, 24 + 30 * 20 + 24, 4800), { parts: [{ from: 0, to: 30 }], truncated: false });
});

test("long content breaks between atoms and every part fits the limit", () => {
  const atoms = lines(1000);
  const total = 24 + 1000 * 20 + 24;
  const { parts, truncated } = splitIntoParts(atoms, total, 4776, 20);
  assert.equal(truncated, false);
  assert.ok(parts.length > 3);
  assert.equal(parts[0].from, 0);
  assert.equal(parts.at(-1).to, 1000);
  parts.forEach((part, i) => {
    if (i) assert.equal(part.from, parts[i - 1].to);
    assert.ok(24 + atoms[part.to - 1].bottom - atoms[part.from].top + 24 <= 4776);
  });
});

test("an atom taller than a part is cut between its lines", () => {
  const atoms = [{ top: 24, bottom: 24 + 10000, line: 25 }];
  const { parts } = splitIntoParts(atoms, 10048, 4800, 20);
  assert.equal(parts.length, 3);
  parts.forEach((part, i) => { if (i) assert.equal(part.cut.start, parts[i - 1].cut.end); });
  parts.forEach(part => assert.ok(part.cut.end - part.cut.start <= 4800));
  parts.slice(1, -1).forEach(part => assert.equal((part.cut.end - part.cut.start) % 25, 0));
  assert.equal(parts.at(-1).cut.end, 10048);
});

test("more than the maximum number of parts is cut off and flagged", () => {
  const { parts, truncated } = splitIntoParts(lines(5000), 100048, 4776, 20);
  assert.equal(parts.length, 20);
  assert.equal(truncated, true);
});

test("slice windows cover the whole height without gaps", () => {
  const windows = sliceWindows(20000, 24, 18, 4800);
  assert.equal(windows[0].start, 0);
  assert.equal(windows.at(-1).end, 20000);
  windows.forEach((w, i) => { if (i) assert.equal(w.start, windows[i - 1].end); assert.ok(w.end - w.start <= 4800); });
});

test("file names come from the title, stay valid and number the parts", () => {
  assert.equal(imageFileName("Rechnung 2026"), "Rechnung 2026.png");
  assert.equal(imageFileName('a/b\\c:d*e?"f<g>h|i'), "a b c d e f g h i.png");
  assert.equal(imageFileName("  "), "Eintrag.png");
  assert.equal(imageFileName(undefined), "Eintrag.png");
  assert.equal(imageFileName(".hidden"), "hidden.png");
  assert.ok(imageFileName("x".repeat(500)).length <= 84);
  assert.equal(imageFileName("Code", 2, 3), "Code-2von3.png");
  assert.equal(imageFileName("Code", 1, 1), "Code.png");
});
