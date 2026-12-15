export const SNIPPET_LENGTH = 4000;
export const MIN_TYPED_LENGTH = 20;

export function snippet(text) {
  const cut = text.slice(0, SNIPPET_LENGTH);
  return /[\ud800-\udbff]$/.test(cut) ? cut.slice(0, -1) : cut;
}

// Typing regenerates an automatic title only after a substantial change, so a
// proposal does not flicker on every pause.
export function significantlyChanged(previous, next) {
  if (!previous.trim()) return true;
  const a = previous.slice(0, SNIPPET_LENGTH), b = next.slice(0, SNIPPET_LENGTH);
  const shorter = Math.min(a.length, b.length);
  let prefix = 0;
  while (prefix < shorter && a[prefix] === b[prefix]) prefix++;
  return Math.abs(a.length - b.length) >= Math.max(200, a.length / 2) || prefix < shorter / 2;
}
