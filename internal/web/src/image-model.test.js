import test from "node:test";
import assert from "node:assert/strict";
import { MAX_SIDE, planImage, imageFileName } from "./image-model.js";

test("normal content is rendered completely at 2x or the device ratio", () => {
  assert.deepEqual(planImage(800, 600, 1), { scale: 2, width: 800, height: 600, fullHeight: 600, truncated: false });
  assert.equal(planImage(800, 600, 3).scale, 3);
});

test("very tall content is cut at the canvas limit and flagged", () => {
  const plan = planImage(900, 100000, 1);
  assert.equal(plan.truncated, true);
  assert.equal(plan.fullHeight, 100000);
  assert.ok(plan.height * plan.scale <= MAX_SIDE);
  assert.ok(plan.height * plan.scale > MAX_SIDE - plan.scale);
});

test("very wide content lowers the scale instead of exceeding the width limit", () => {
  const plan = planImage(12000, 400, 2);
  assert.ok(plan.width * plan.scale <= MAX_SIDE);
  assert.equal(plan.truncated, false);
});

test("file names come from the title and stay valid", () => {
  assert.equal(imageFileName("Rechnung 2026"), "Rechnung 2026.png");
  assert.equal(imageFileName('a/b\\c:d*e?"f<g>h|i'), "a b c d e f g h i.png");
  assert.equal(imageFileName("  "), "Eintrag.png");
  assert.equal(imageFileName(undefined), "Eintrag.png");
  assert.equal(imageFileName(".hidden"), "hidden.png");
  assert.ok(imageFileName("x".repeat(500)).length <= 84);
});
