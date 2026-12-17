// Browsers cap canvas size: Chromium and Safari 16384 px per side, plus an area limit.
export const MAX_SIDE = 16384;
export const MAX_AREA = 64 * 1024 * 1024;
export const MIN_SCALE = 2;
// Microsoft Teams cuts pasted images taller than 10,000 px, so every part stays below that.
export const MAX_PART_PX = 9600;
export const MAX_PARTS = 20;

// Chooses the scale for an image of the given CSS width: at least MIN_SCALE (or the device ratio)
// unless a full-height part would exceed the canvas limits. `maxHeight` is the tallest part in CSS px.
export function planImage(width, deviceRatio = 1, partPx = MAX_PART_PX) {
  width = Math.max(1, Math.ceil(width));
  let scale = Math.max(MIN_SCALE, Number.isFinite(deviceRatio) ? deviceRatio : 1);
  scale = Math.min(scale, MAX_SIDE / width, MAX_AREA / (width * partPx));
  scale = Math.max(scale, 0.1);
  return { scale, width, maxHeight: Math.max(1, Math.floor(partPx / scale)) };
}

// Windows for cutting a block taller than `limit` into pieces: `total` is the height of the whole
// image, `head` the space above the block and `line` its line height, so cuts fall between lines.
export function sliceWindows(total, head, line, limit) {
  const lineHeight = line >= 1 ? line : 1;
  const first = Math.min(limit, head + Math.max(1, Math.floor((limit - head) / lineHeight)) * lineHeight);
  const step = Math.min(limit, Math.max(1, Math.floor(limit / lineHeight)) * lineHeight);
  const windows = [];
  let start = 0;
  let end = Math.min(total, first);
  while (start < total) {
    windows.push({ start, end });
    start = end;
    end = Math.min(total, start + step);
  }
  return windows;
}

// Splits content into parts of at most `limit` CSS px. `atoms` are the indivisible blocks or lines
// in document order ({top, bottom, line} relative to the content box); `total` is the content height.
// Parts break between atoms; an atom taller than a part is cut into `cut` windows instead.
// `truncated` is set when more than `maxParts` would be needed.
export function splitIntoParts(atoms, total, limit, maxParts = MAX_PARTS) {
  if (!atoms.length) return { parts: [{ from: 0, to: 0 }], truncated: false };
  const head = Math.max(0, atoms[0].top);
  const tail = Math.max(0, total - atoms[atoms.length - 1].bottom);
  const available = Math.max(1, limit - head - tail);
  const parts = [];
  let truncated = false;
  let i = 0;
  while (i < atoms.length) {
    if (parts.length >= maxParts) { truncated = true; break; }
    const atom = atoms[i];
    if (atom.bottom - atom.top > available) {
      for (const cut of sliceWindows(head + atom.bottom - atom.top + tail, head, atom.line, limit)) {
        if (parts.length >= maxParts) { truncated = true; break; }
        parts.push({ from: i, to: i + 1, cut });
      }
      i++;
      continue;
    }
    let j = i + 1;
    while (j < atoms.length && atoms[j].bottom - atom.top <= available) j++;
    parts.push({ from: i, to: j });
    i = j;
  }
  return { parts, truncated };
}

// Safe download name for the PNG fallback: the entry title without characters that file
// systems reject. Parts of a split image get "-<n>von<count>" appended.
export function imageFileName(title, index = 1, count = 1) {
  const base = String(title ?? "")
    .replace(/[\u0000-\u001f\u007f\\/:*?"<>|]+/g, " ")
    .replace(/\s+/g, " ")
    .trim()
    .replace(/^\.+/, "")
    .slice(0, 80)
    .trim();
  return `${base || "Eintrag"}${count > 1 ? `-${index}von${count}` : ""}.png`;
}
