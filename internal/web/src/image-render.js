import { toBlob } from "html-to-image";
import { planImage, splitIntoParts } from "./image-model.js";

const SLACK = 16;
const NO_IMAGE = "Das Bild konnte in diesem Browser nicht erzeugt werden. Der Inhalt ist für ein Bild möglicherweise zu groß.";

function box(width) {
  const host = document.createElement("div");
  host.setAttribute("aria-hidden", "true");
  host.inert = true;
  Object.assign(host.style, { position: "fixed", left: "-100000px", top: "0", pointerEvents: "none" });
  host.style.width = `${width}px`;
  document.body.append(host);
  return host;
}
function display(el) {
  return getComputedStyle(el).display;
}
// Vertical extent of an element; inline wrappers around block children (Chroma's <code>) report their children's.
function extent(el) {
  if (display(el) !== "inline" || !el.children.length) return el.getBoundingClientRect();
  let top = Infinity;
  let bottom = -Infinity;
  for (const child of el.children) {
    const rect = child.getBoundingClientRect();
    top = Math.min(top, rect.top);
    bottom = Math.max(bottom, rect.bottom);
  }
  return { top, bottom };
}
function lineHeight(el) {
  const style = getComputedStyle(el);
  const line = parseFloat(style.lineHeight);
  return Number.isFinite(line) ? line : parseFloat(style.fontSize) * 1.2 || 1;
}
// A container can be cut between its children when they are all blocks and it holds no loose text.
function splittable(el) {
  if (!el.children.length) return false;
  for (const child of el.childNodes) {
    if (child.nodeType === Node.TEXT_NODE && child.textContent.trim()) return false;
    // Chroma wraps its block-level lines in an inline <code>.
    if (child.nodeType === Node.ELEMENT_NODE && display(child) === "inline" && !splittable(child)) return false;
  }
  return true;
}
function childIndex(el) {
  return Array.prototype.indexOf.call(el.parentNode.childNodes, el);
}
function resolve(root, path) {
  return path.reduce((node, index) => node.childNodes[index], root);
}

// Gives every line of plain text its own block and wraps loose inline content at the top level in
// blocks, so that the content can be cut between lines and paragraphs.
function normalise(root, plainText) {
  if (plainText !== null) {
    const lines = plainText.split("\n");
    if (lines.length > 1 && lines.at(-1) === "") lines.pop();
    root.replaceChildren(...lines.map(text => {
      const line = document.createElement("div");
      if (text) line.textContent = text.replace(/\r$/, "");
      else line.append(document.createElement("br"));
      return line;
    }));
    return;
  }
  let run = [];
  const flush = () => {
    if (run.some(node => node.nodeType !== Node.TEXT_NODE || node.textContent.trim())) {
      const wrapper = document.createElement("div");
      run[0].before(wrapper);
      wrapper.append(...run);
    }
    run = [];
  };
  for (const node of [...root.childNodes]) {
    const inline = node.nodeType === Node.TEXT_NODE || (node.nodeType === Node.ELEMENT_NODE && display(node) === "inline");
    if (inline) run.push(node);
    else flush();
  }
  flush();
}

// Indivisible blocks of the content: top-level blocks, and the children of any block that alone
// is taller than a part (code lines, list items, table rows, paragraphs of a quote).
function collectAtoms(root, available) {
  const base = root.getBoundingClientRect().top;
  const atoms = [];
  const visit = el => {
    if (display(el) === "none") return;
    const rect = extent(el);
    if (rect.bottom - rect.top > available && splittable(el)) {
      for (const child of el.children) visit(child);
      return;
    }
    atoms.push({ path: pathOf(root, el), top: rect.top - base, bottom: rect.bottom - base, line: lineHeight(el) });
  };
  for (const child of root.children) visit(child);
  return atoms;
}
function pathOf(root, el) {
  const path = [];
  for (let node = el; node !== root; node = node.parentNode) path.unshift(childIndex(node));
  return path;
}

// Renders `node` (the displayed content) as PNG parts of at most MAX_PART_PX px each. The parts are
// planned once; `blob(i)` renders part i on first use and caches it.
export function createImageSession(node, background) {
  let cancelled = false;
  const blobs = [];
  let state = null;

  function stage(spec, scratch = false) {
    const { master, atoms, size, width } = state;
    const host = box(size.width);
    const view = document.createElement("div");
    Object.assign(view.style, { width: `${size.width}px`, overflow: "hidden", backgroundColor: background });
    const clone = master.cloneNode(true);
    Object.assign(clone.style, { width: `${width}px`, boxSizing: "border-box", overflow: "visible", maxWidth: "none" });
    view.append(clone);
    host.append(view);
    if (atoms.length) {
      const kept = new Set();
      for (let i = spec.from; i < spec.to; i++) {
        for (let el = resolve(clone, atoms[i].path); el && el !== clone; el = el.parentNode) kept.add(el);
      }
      const leaves = new Set(atoms.slice(spec.from, spec.to).map(atom => resolve(clone, atom.path)));
      const walk = parent => {
        for (const child of [...parent.children]) {
          if (!kept.has(child)) child.remove();
          else if (!leaves.has(child)) walk(child);
        }
      };
      walk(clone);
    }
    let height = Math.ceil(clone.getBoundingClientRect().height);
    if (spec.cut && !scratch) {
      const end = Math.min(spec.cut.end, height);
      clone.style.marginTop = `-${spec.cut.start}px`;
      height = Math.max(1, Math.ceil(end - spec.cut.start));
    }
    view.style.height = `${height}px`;
    return { host, view, height };
  }

  const plan = (async () => {
    await document.fonts?.ready;
    const size = planImage(node.scrollWidth, window.devicePixelRatio);
    const width = node.getBoundingClientRect().width;
    const master = node.cloneNode(true);
    master.removeAttribute("id");
    const plainText = node.classList.contains("plain") ? node.textContent : null;
    Object.assign(master.style, { width: `${width}px`, boxSizing: "border-box", overflow: "visible", maxWidth: "none" });
    const host = box(size.width);
    host.append(master);
    let atoms = [];
    let parts;
    let truncated;
    try {
      normalise(master, plainText);
      const total = master.scrollHeight;
      let limit = size.maxHeight - SLACK;
      state = { master, atoms, size, width };
      for (let attempt = 0; attempt < 6; attempt++) {
        const first = master.firstElementChild?.getBoundingClientRect().top - master.getBoundingClientRect().top || 0;
        const last = master.lastElementChild?.getBoundingClientRect().bottom;
        const tail = last === undefined ? 0 : master.getBoundingClientRect().bottom - last;
        atoms = collectAtoms(master, Math.max(1, limit - first - tail));
        state.atoms = atoms;
        ({ parts, truncated } = splitIntoParts(atoms, total, limit));
        // Margins and padding can differ slightly from the estimate: measure the real parts.
        let over = 0;
        for (const spec of parts) {
          if (spec.cut) continue;
          const { host: probe, height } = stage(spec, true);
          probe.remove();
          over = Math.max(over, height - size.maxHeight);
        }
        if (over <= 0) break;
        limit -= over + SLACK;
      }
    } finally {
      host.remove();
    }
    state.parts = parts;
    return { count: parts.length, truncated };
  })();
  plan.catch(() => {});

  async function render(index) {
    const { count } = await plan;
    if (index >= count) throw new Error("Unbekannter Bildteil.");
    if (cancelled) throw new Error("Abgebrochen.");
    const { host, view, height } = stage(state.parts[index]);
    try {
      const blob = await toBlob(view, {
        pixelRatio: state.size.scale,
        width: state.size.width,
        height,
        backgroundColor: background,
        skipFonts: true,
      });
      if (!blob) throw new Error(NO_IMAGE);
      return blob;
    } finally {
      host.remove();
    }
  }

  return {
    plan: () => plan.then(({ count, truncated }) => ({ count, truncated })),
    blob: index => (blobs[index] ??= render(index)),
    ready: index => blobs[index] !== undefined,
    cancel: () => { cancelled = true; },
    get cancelled() { return cancelled; },
  };
}
