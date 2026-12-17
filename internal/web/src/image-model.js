// Browsers cap canvas size: Chromium and Safari 16384 px per side, plus an area limit.
export const MAX_SIDE = 16384;
export const MAX_AREA = 64 * 1024 * 1024;
export const MIN_SCALE = 2;

// Chooses scale and output size for an image of the given CSS size. The scale is at least
// MIN_SCALE (or the device ratio) unless the width alone would exceed the canvas limit; content
// that is still too tall is cut and reported via `truncated`.
export function planImage(width, height, deviceRatio = 1) {
  width = Math.max(1, Math.ceil(width));
  height = Math.max(1, Math.ceil(height));
  let scale = Math.max(MIN_SCALE, Number.isFinite(deviceRatio) ? deviceRatio : 1);
  scale = Math.min(scale, MAX_SIDE / width, Math.sqrt(MAX_AREA / width));
  scale = Math.max(scale, 0.1);
  const maxHeight = Math.floor(Math.min(MAX_SIDE, MAX_AREA / (width * scale)) / scale);
  const truncated = height > maxHeight;
  return { scale, width, height: truncated ? maxHeight : height, fullHeight: height, truncated };
}

// Safe download name for the PNG fallback: the entry title without characters that
// file systems reject.
export function imageFileName(title) {
  const base = String(title ?? "")
    .replace(/[\u0000-\u001f\u007f\\/:*?"<>|]+/g, " ")
    .replace(/\s+/g, " ")
    .trim()
    .replace(/^\.+/, "")
    .slice(0, 80)
    .trim();
  return `${base || "Eintrag"}.png`;
}
