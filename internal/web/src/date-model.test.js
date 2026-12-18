import test from "node:test";
import assert from "node:assert/strict";
import { relativeDate } from "./date-model.js";

// Local-time constructor: the expectations hold in any time zone.
const at = (y, mo, d, h = 0, mi = 0, s = 0) => new Date(y, mo - 1, d, h, mi, s);
const now = at(2026, 12, 18, 14, 30, 0);
const rel = (created, clock = now) => relativeDate(created, clock);

test("under a minute and future timestamps read as just now", () => {
  assert.equal(rel(at(2026, 12, 18, 14, 30, 0)), "gerade eben");
  assert.equal(rel(at(2026, 12, 18, 14, 29, 1)), "gerade eben");
  assert.equal(rel(at(2026, 12, 18, 14, 35)), "gerade eben");
  assert.equal(rel(at(2027, 1, 3)), "gerade eben");
  assert.equal(relativeDate("kein Datum", now), "gerade eben");
});

test("minutes use singular and plural", () => {
  assert.equal(rel(at(2026, 12, 18, 14, 29, 0)), "vor 1 Minute");
  assert.equal(rel(at(2026, 12, 18, 14, 3, 0)), "vor 27 Minuten");
  assert.equal(rel(at(2026, 12, 18, 13, 30, 1)), "vor 59 Minuten");
});

test("hours within today use singular and plural", () => {
  assert.equal(rel(at(2026, 12, 18, 13, 30, 0)), "vor 1 Stunde");
  assert.equal(rel(at(2026, 12, 18, 13, 0, 0)), "vor 1 Stunde");
  assert.equal(rel(at(2026, 12, 18, 12, 29, 0)), "vor 2 Stunden");
  assert.equal(rel(at(2026, 12, 18, 0, 5, 0)), "vor 14 Stunden");
});

test("calendar yesterday shows the time, also less than 24 hours after midnight", () => {
  assert.equal(rel(at(2026, 12, 17, 14, 17)), "Gestern, 14:17");
  assert.equal(rel(at(2026, 12, 17, 0, 0)), "Gestern, 00:00");
  const early = at(2026, 12, 18, 0, 10);
  assert.equal(rel(at(2026, 12, 17, 23, 50), early), "vor 20 Minuten");
  assert.equal(rel(at(2026, 12, 17, 22, 0), early), "Gestern, 22:00");
  assert.equal(rel(at(2026, 12, 17, 0, 5), at(2026, 12, 18, 23, 59)), "Gestern, 00:05");
});

test("two to six days use plural days by calendar day", () => {
  assert.equal(rel(at(2026, 12, 16, 23, 59)), "vor 2 Tagen");
  assert.equal(rel(at(2026, 12, 15, 14, 17)), "vor 3 Tagen");
  assert.equal(rel(at(2026, 12, 12, 0, 0)), "vor 6 Tagen");
  assert.equal(rel(at(2026, 12, 1, 12), at(2026, 12, 3, 8)), "vor 2 Tagen");
});

test("seven days and older show the date without time, including the year", () => {
  assert.equal(rel(at(2026, 12, 11, 23, 59)), "11.12.2026");
  assert.equal(rel(at(2026, 12, 8, 9, 5)), "08.12.2026");
  assert.equal(rel(at(2025, 3, 1, 9, 5)), "01.03.2025");
});

test("month and year boundaries count calendar days", () => {
  assert.equal(rel(at(2026, 12, 31, 22, 0), at(2027, 1, 1, 9, 0)), "Gestern, 22:00");
  assert.equal(rel(at(2026, 12, 29, 22, 0), at(2027, 1, 1, 9, 0)), "vor 3 Tagen");
  assert.equal(rel(at(2026, 2, 27, 10, 0), at(2026, 3, 1, 10, 0)), "vor 2 Tagen");
});
