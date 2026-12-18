const DAY = 864e5;

const pad = n => String(n).padStart(2, "0");
const absolute = d => `${pad(d.getDate())}.${pad(d.getMonth() + 1)}.${d.getFullYear()}`;
const clock = d => `${pad(d.getHours())}:${pad(d.getMinutes())}`;
// Calendar days in the local time zone; UTC arithmetic keeps daylight-saving changes out of the count.
const dayNumber = d => Math.floor(Date.UTC(d.getFullYear(), d.getMonth(), d.getDate()) / DAY);

// German relative creation date for the overview; `now` is injectable for tests.
export function relativeDate(value, now = new Date()) {
  const d = new Date(value);
  const current = new Date(now);
  const elapsed = current - d;
  if (!Number.isFinite(elapsed) || elapsed < 60e3) return "gerade eben";
  const minutes = Math.floor(elapsed / 60e3);
  if (minutes < 60) return `vor ${minutes} ${minutes === 1 ? "Minute" : "Minuten"}`;
  const days = dayNumber(current) - dayNumber(d);
  if (days === 0) {
    const hours = Math.floor(minutes / 60);
    return `vor ${hours} ${hours === 1 ? "Stunde" : "Stunden"}`;
  }
  if (days === 1) return `Gestern, ${clock(d)}`;
  if (days < 7) return `vor ${days} Tagen`;
  return absolute(d);
}
