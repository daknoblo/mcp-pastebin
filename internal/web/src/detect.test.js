import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { detect } from "./detect.js";

const cases = JSON.parse(readFileSync(new URL("../../detect/cases.json", import.meta.url), "utf8"));

for (const c of cases) {
  test(`erkennt: ${c.name}`, () => {
    assert.deepEqual(detect(c.content), { format: c.format, language: c.language });
  });
}
