import test from "node:test";
import assert from "node:assert/strict";
import { significantlyChanged, snippet, SNIPPET_LENGTH } from "./title-model.js";

test("snippet limits length without splitting surrogate pairs", () => {
  const text = "a".repeat(SNIPPET_LENGTH - 1) + "😀";
  assert.equal(snippet(text).length, SNIPPET_LENGTH - 1);
  assert.equal(snippet("kurz"), "kurz");
});

test("only substantial edits regenerate a typed title", () => {
  const base = "Rechnung für Webhosting 2026\n".repeat(10);
  assert.equal(significantlyChanged("", base), true);
  assert.equal(significantlyChanged(base, base + "noch ein Satz"), false);
  assert.equal(significantlyChanged(base, "Ganz anderer Text".repeat(20)), true);
  assert.equal(significantlyChanged(base, base + "x".repeat(500)), true);
});
