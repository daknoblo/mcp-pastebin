// "Für Teams kopieren": turns an entry into the small HTML subset that Microsoft Teams keeps when
// it is pasted into the message box (no classes, colours, styles, scripts or images) and cuts it into
// parts that fit one message. Everything here is DOM-free so that node can test it.

// Limits and specifications for Microsoft Teams, https://learn.microsoft.com/en-us/microsoftteams/limits-specifications-teams
// (checked 2026-12-18): the page now names "approximately 100 KB" per chat or channel post (80 KB
// recommended for reliable delivery) and 24 KB for an e-mail to a channel; earlier revisions said
// about 28 KB per message. The owner asked for that conservative figure, so entries above
// TEAMS_MESSAGE_LIMIT are cut into parts below TEAMS_PART_LIMIT bytes of HTML.
export const TEAMS_MESSAGE_LIMIT = 28 * 1024;
export const TEAMS_PART_LIMIT = 24 * 1024;
// Room for the "(Teil 2/3)" line that heads every part of a split entry.
const HEADER_RESERVE = 64;

const VOID = new Set(["br", "hr", "img", "input", "meta", "link", "area", "base", "col", "embed", "source", "track", "wbr"]);
const RAW_TEXT = new Set(["script", "style"]);
const SKIP = new Set(["script", "style", "iframe", "object", "embed", "template", "svg", "math", "head", "title", "noscript", "textarea", "select", "button", "audio", "video", "canvas"]);
const BLOCK = new Set(["p", "div", "h1", "h2", "h3", "h4", "h5", "h6", "ul", "ol", "li", "pre", "blockquote", "table", "thead", "tbody", "tfoot", "tr", "td", "th", "hr", "section", "article", "header", "footer", "main", "nav", "aside", "figure", "figcaption", "details", "summary", "dl", "dt", "dd", "address", "form", "fieldset", "center", "caption"]);
const ENTITIES = {
  amp: "&", lt: "<", gt: ">", quot: "\"", apos: "'", nbsp: "\u00a0", hellip: "…", mdash: "—", ndash: "–", lsquo: "‘", rsquo: "’", ldquo: "“", rdquo: "”",
  laquo: "«", raquo: "»", bull: "•", middot: "·", copy: "©", reg: "®", trade: "™", euro: "€", deg: "°", times: "×", divide: "÷", sect: "§", para: "¶",
  auml: "ä", ouml: "ö", uuml: "ü", Auml: "Ä", Ouml: "Ö", Uuml: "Ü", szlig: "ß", larr: "←", rarr: "→", uarr: "↑", darr: "↓", check: "✓",
};

function decode(text) {
  if (!text.includes("&")) return text;
  return text.replace(/&(#x[0-9a-f]+|#\d+|[a-z][a-z0-9]*);?/gi, (match, name) => {
    if (name[0] === "#") {
      const code = name[1].toLowerCase() === "x" ? parseInt(name.slice(2), 16) : parseInt(name.slice(1), 10);
      return code > 0 && code <= 0x10ffff && !(code >= 0xd800 && code <= 0xdfff) ? String.fromCodePoint(code) : "\ufffd";
    }
    return Object.hasOwn(ENTITIES, name) ? ENTITIES[name] : match;
  });
}

// A tolerant parser for the already sanitised HTML of an entry: elements, text and attributes.
// It closes the elements HTML closes implicitly (<p>, <li>, <tr>, <td>) and ignores stray end tags.
export function parseHtml(source) {
  const root = { tag: "#root", attrs: {}, children: [] };
  const stack = [root];
  const top = () => stack[stack.length - 1];
  const closeTo = (tags, stops) => {
    for (let i = stack.length - 1; i > 0; i--) {
      if (stops.has(stack[i].tag)) return;
      if (tags.has(stack[i].tag)) { stack.length = i; return; }
    }
  };
  const P_CLOSERS = new Set(["p", "div", "h1", "h2", "h3", "h4", "h5", "h6", "ul", "ol", "pre", "blockquote", "table", "hr", "li", "dl", "section", "article", "form"]);
  const open = (tag, attrs, selfClosing) => {
    if (P_CLOSERS.has(tag) && top().tag === "p") stack.pop();
    if (tag === "li") closeTo(new Set(["li"]), new Set(["ul", "ol"]));
    if (tag === "td" || tag === "th") closeTo(new Set(["td", "th"]), new Set(["tr", "table"]));
    if (tag === "tr") closeTo(new Set(["tr"]), new Set(["table"]));
    const node = { tag, attrs, children: [] };
    top().children.push(node);
    if (!VOID.has(tag) && !selfClosing) stack.push(node);
  };
  const end = tag => {
    for (let i = stack.length - 1; i > 0; i--) {
      if (stack[i].tag === tag) { stack.length = i; return; }
    }
  };
  const pattern = /<!--[\s\S]*?-->|<![^>]*>|<\?[^>]*>|<\/([a-zA-Z][^\s/>]*)[^>]*>|<([a-zA-Z][^\s/>]*)((?:"[^"]*"|'[^']*'|[^>"'])*)>/g;
  let last = 0;
  let match;
  const text = value => {
    if (value) top().children.push(decode(value));
  };
  while ((match = pattern.exec(source))) {
    text(source.slice(last, match.index));
    last = pattern.lastIndex;
    if (match[1]) end(match[1].toLowerCase());
    else if (match[2]) {
      const tag = match[2].toLowerCase();
      const attrs = {};
      for (const attr of match[3].matchAll(/([^\s"'<>/=]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>`]+)))?/g)) {
        attrs[attr[1].toLowerCase()] = decode(attr[2] ?? attr[3] ?? attr[4] ?? "");
      }
      open(tag, attrs, /\/\s*$/.test(match[3]));
      if (RAW_TEXT.has(tag)) {
        const closing = new RegExp(`</${tag}[^>]*>`, "i").exec(source.slice(last));
        last = closing ? last + closing.index + closing[0].length : source.length;
        pattern.lastIndex = last;
        end(tag);
      }
    }
  }
  text(source.slice(last));
  return root.children;
}

// ---- Output tree: strings and {tag, attrs, children} with a tiny tag set ----

const el = (tag, children = [], attrs = {}) => ({ tag, attrs, children });
const isEl = node => typeof node !== "string";

function textOf(node) {
  if (typeof node === "string") return node;
  if (node.tag === "br") return "\n";
  if (SKIP.has(node.tag)) return "";
  return node.children.map(textOf).join("");
}

export function safeHref(value) {
  const href = String(value ?? "").trim();
  // Control characters and whitespace inside the scheme are a classic way to smuggle "javascript:".
  const scheme = /^([a-z][a-z0-9+.-]*):/i.exec(href.replace(/[\u0000-\u0020\u007f-\u009f]+/g, ""));
  if (!scheme) return "";
  return /^(https?|mailto)$/i.test(scheme[1]) && /^(https?:\/\/[^\s]|mailto:[^\s])/i.test(href) ? href : "";
}

function mergeText(nodes) {
  const out = [];
  for (const node of nodes) {
    if (typeof node === "string" && typeof out.at(-1) === "string") out[out.length - 1] += node;
    else out.push(node);
  }
  return out;
}
// Collapses whitespace like a browser does, drops leading/trailing blanks and blanks around <br>.
function tidy(nodes) {
  const merged = mergeText(nodes).map(node => (typeof node === "string" ? node.replace(/[ \t\n\r\f]+/g, " ") : node));
  const out = [];
  for (let i = 0; i < merged.length; i++) {
    let node = merged[i];
    if (typeof node === "string") {
      if (i === 0 || merged[i - 1].tag === "br") node = node.replace(/^ /, "");
      if (i === merged.length - 1 || merged[i + 1].tag === "br") node = node.replace(/ $/, "");
      if (!node) continue;
    } else if (node.tag === "br" && (!out.length || out.at(-1).tag === "br")) continue;
    out.push(node);
  }
  while (out.at(-1)?.tag === "br") out.pop();
  return out.every(node => typeof node === "string" && /^[\s\u00a0]*$/.test(node)) ? [] : out;
}

function inline(nodes, out = []) {
  for (const node of nodes) {
    if (typeof node === "string") { out.push(node); continue; }
    const { tag } = node;
    if (SKIP.has(tag)) continue;
    if (tag === "br") out.push(el("br"));
    else if (tag === "b" || tag === "strong" || tag === "i" || tag === "em" || tag === "s" || tag === "del" || tag === "strike") {
      const kids = inline(node.children);
      if (kids.some(kid => typeof kid !== "string" || kid.trim())) {
        out.push(el(tag === "strong" ? "b" : tag === "em" ? "i" : tag === "del" || tag === "strike" ? "s" : tag, kids));
      }
    } else if (tag === "a") {
      const href = safeHref(node.attrs.href);
      const kids = inline(node.children);
      if (href && kids.length) out.push(el("a", kids, { href }));
      else out.push(...kids);
    } else if (tag === "code") {
      const text = textOf(node).replace(/\s+/g, " ");
      if (text.trim()) out.push(el("code", [text]));
    } else if (tag === "img") {
      if (node.attrs.alt) out.push(node.attrs.alt);
    } else if (tag === "input") {
      if ((node.attrs.type || "").toLowerCase() === "checkbox") out.push("checked" in node.attrs ? "☑ " : "☐ ");
    } else if (BLOCK.has(tag)) {
      out.push(el("br"), ...inline(node.children), el("br"));
    } else inline(node.children, out);
  }
  return out;
}

function headingTag(tag) {
  return tag === "h1" || tag === "h2" ? tag : "h3";
}

const BLOCK_OUT = new Set(["p", "h1", "h2", "h3", "ul", "ol", "pre", "blockquote", "table", "hr"]);

// Content of a list item: inline text plus nested blocks; paragraphs inside become lines.
function itemContent(children) {
  const out = [];
  let run = [];
  const startLine = () => {
    if (out.length && !BLOCK_OUT.has(out.at(-1).tag)) out.push(el("br"));
  };
  const append = kids => {
    if (!kids.length) return;
    startLine();
    out.push(...kids);
  };
  const flush = () => {
    append(tidy(inline(run)));
    run = [];
  };
  for (const node of children) {
    if (typeof node === "string" || !BLOCK.has(node.tag) || SKIP.has(node.tag)) run.push(node);
    else if (node.tag === "p" || node.tag === "div" || /^h[1-6]$/.test(node.tag)) {
      flush();
      const kids = tidy(inline(node.children));
      append(/^h[1-6]$/.test(node.tag) && kids.length ? [el("b", kids)] : kids);
    } else {
      flush();
      out.push(...blocks([node]));
    }
  }
  flush();
  return out;
}

function list(node) {
  const items = [];
  let loose = [];
  const flushLoose = () => {
    const content = itemContent(loose);
    loose = [];
    if (content.length) items.push(el("li", content));
  };
  for (const child of node.children) {
    if (typeof child !== "string" && child.tag === "li") { flushLoose(); const content = itemContent(child.children); if (content.length) items.push(el("li", content)); }
    else loose.push(child);
  }
  flushLoose();
  if (!items.length) return [];
  const attrs = {};
  const start = node.tag === "ol" ? parseInt(node.attrs.start, 10) : NaN;
  if (Number.isInteger(start) && start !== 1 && start > 0 && start < 100000) attrs.start = String(start);
  return [el(node.tag === "ol" ? "ol" : "ul", items, attrs)];
}

function table(node) {
  const rows = [];
  const collect = parent => {
    for (const child of parent.children) {
      if (typeof child === "string" || SKIP.has(child.tag)) continue;
      if (child.tag === "tr") {
        const cells = child.children
          .filter(cell => typeof cell !== "string" && (cell.tag === "td" || cell.tag === "th"))
          .map(cell => el(cell.tag, tidy(inline(cell.children))));
        if (cells.length) rows.push(el("tr", cells));
      } else if (child.tag === "thead" || child.tag === "tbody" || child.tag === "tfoot") collect(child);
    }
  };
  collect(node);
  return rows.length ? [el("table", rows)] : [];
}

function preBlock(text) {
  const code = text.replace(/\r\n?/g, "\n").replace(/\n$/, "");
  return code ? [el("pre", [el("code", [code])])] : [];
}

// Block-level conversion of DOM nodes; loose inline content becomes paragraphs.
function blocks(nodes) {
  const out = [];
  let run = [];
  const flush = () => {
    const kids = tidy(inline(run));
    run = [];
    if (kids.length) out.push(el("p", kids));
  };
  for (const node of nodes) {
    if (typeof node === "string" || (!BLOCK.has(node.tag) && !SKIP.has(node.tag))) { run.push(node); continue; }
    if (SKIP.has(node.tag)) continue;
    flush();
    const { tag } = node;
    if (tag === "p") {
      const kids = tidy(inline(node.children));
      if (kids.length) out.push(el("p", kids));
    } else if (/^h[1-6]$/.test(tag)) {
      const kids = tidy(inline(node.children));
      if (kids.length) out.push(el(headingTag(tag), kids));
    } else if (tag === "ul" || tag === "ol") out.push(...list(node));
    else if (tag === "blockquote") {
      const kids = blocks(node.children);
      if (kids.length) out.push(el("blockquote", kids));
    } else if (tag === "pre") out.push(...preBlock(textOf(node)));
    else if (tag === "hr") out.push(el("hr"));
    else if (tag === "table") out.push(...table(node));
    else out.push(...blocks(node.children));
  }
  flush();
  return out;
}

export function htmlToBlocks(html) {
  return blocks(parseHtml(html));
}

// Plain text entry: paragraphs and line breaks stay, indentation is kept with non-breaking spaces, URLs become links.
function linkify(line) {
  const out = [];
  let last = 0;
  for (const match of line.matchAll(/https?:\/\/[^\s<>"']+/gi)) {
    let url = match[0];
    while (/[.,;:!?)\]}»“”‘’]$/.test(url) && !(url.endsWith(")") && url.includes("("))) url = url.slice(0, -1);
    if (!safeHref(url)) continue;
    if (match.index > last) out.push(line.slice(last, match.index));
    out.push(el("a", [url], { href: url }));
    last = match.index + url.length;
  }
  if (last < line.length) out.push(line.slice(last));
  return out;
}
function preserveBlanks(text) {
  const lead = /^[ \t]*/.exec(text)[0];
  const rest = text.slice(lead.length).replace(/ {2,}/g, run => ` ${"\u00a0".repeat(run.length - 1)}`);
  return lead.replace(/\t/g, "\u00a0".repeat(4)).replace(/ /g, "\u00a0") + rest;
}
export function textToBlocks(text) {
  const normalised = text.replace(/\r\n?|\n/g, "\n").replace(/^\n+|\s+$/g, "");
  if (!normalised.trim()) return [];
  return normalised.split(/\n[ \t]*\n(?:[ \t]*\n)*/).map(paragraph => {
    const kids = [];
    paragraph.split("\n").forEach((line, index) => {
      if (index) kids.push(el("br"));
      kids.push(...linkify(preserveBlanks(line.replace(/\s+$/, ""))));
    });
    return el("p", kids);
  });
}

// ---- Serialisation ----

function escapeText(text) {
  return text.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
}
function escapeAttr(text) {
  return escapeText(text).replace(/"/g, "&quot;");
}
function openTag(node) {
  const attrs = Object.entries(node.attrs).map(([name, value]) => ` ${name}="${escapeAttr(value)}"`).join("");
  return `<${node.tag}${attrs}>`;
}
export function toHtml(node) {
  if (typeof node === "string") return escapeText(node);
  if (node.tag === "br" || node.tag === "hr") return `<${node.tag}>`;
  return `${openTag(node)}${node.children.map(toHtml).join("")}</${node.tag}>`;
}

function inlinePlain(nodes) {
  return nodes.map(node => {
    if (typeof node === "string") return node;
    if (node.tag === "br") return "\n";
    const text = inlinePlain(node.children);
    return node.tag === "a" && text !== node.attrs.href ? `${text} (${node.attrs.href})` : text;
  }).join("");
}
function blockPlain(node, depth = 0) {
  const pad = "  ".repeat(depth);
  switch (node.tag) {
    case "ul":
    case "ol": {
      let number = parseInt(node.attrs.start, 10) || 1;
      return node.children.map(item => {
        const marker = node.tag === "ul" ? "- " : `${number++}. `;
        const lead = [];
        const nested = [];
        for (const child of item.children) {
          if (typeof child !== "string" && (child.tag === "ul" || child.tag === "ol")) nested.push(blockPlain(child, depth + 1));
          else if (typeof child !== "string" && BLOCK_OUT.has(child.tag)) nested.push(blockPlain(child, depth + 1).replace(/^/gm, "  "));
          else lead.push(child);
        }
        const text = inlinePlain(lead).replace(/\n/g, `\n${pad}${" ".repeat(marker.length)}`);
        return [`${pad}${marker}${text}`, ...nested].join("\n");
      }).join("\n");
    }
    case "blockquote":
      return node.children.map(child => blockPlain(child)).join("\n\n").replace(/^/gm, "> ");
    case "pre":
      return inlinePlain(node.children);
    case "hr":
      return "---";
    case "table":
      return node.children.map(row => row.children.map(cell => inlinePlain(cell.children).replace(/\n/g, " ")).join(" | ")).join("\n");
    default:
      return inlinePlain(node.children);
  }
}
export function toPlain(nodes) {
  return nodes.map(node => blockPlain(node)).join("\n\n");
}

// ---- Splitting ----

function byteLength(text) {
  let bytes = 0;
  for (let i = 0; i < text.length; i++) {
    const code = text.charCodeAt(i);
    if (code < 0x80) bytes += 1;
    else if (code < 0x800) bytes += 2;
    else if (code >= 0xd800 && code <= 0xdbff) { bytes += 4; i++; } else bytes += 3;
  }
  return bytes;
}
const sizes = new WeakMap();
export function sizeOf(node) {
  if (typeof node === "string") return byteLength(escapeText(node));
  let size = sizes.get(node);
  if (size === undefined) {
    size = byteLength(toHtml(node));
    sizes.set(node, size);
  }
  return size;
}

// Cuts text into pieces whose escaped size is at most `limit`: after the last line break that fits,
// else after the last blank, else (a single very long word) anywhere.
function splitText(text, limit) {
  const out = [];
  let from = 0;
  while (from < text.length) {
    let bytes = 0;
    let to = from;
    while (to < text.length) {
      const code = text.codePointAt(to);
      const width = code === 38 ? 5 : code === 60 || code === 62 ? 4 : code < 0x80 ? 1 : code < 0x800 ? 2 : code < 0x10000 ? 3 : 4;
      if (bytes + width > limit) break;
      bytes += width;
      to += code > 0xffff ? 2 : 1;
    }
    if (to >= text.length) { out.push(text.slice(from)); break; }
    let cut = text.lastIndexOf("\n", to - 1) + 1;
    if (cut <= from) {
      cut = 0;
      for (let i = to - 1; i > from; i--) {
        if (text[i] === " " || text[i] === "\t") { cut = i + 1; break; }
      }
    }
    if (cut <= from) cut = to > from ? to : from + (text.codePointAt(from) > 0xffff ? 2 : 1);
    out.push(text.slice(from, cut));
    from = cut;
  }
  return out;
}

// A node cut into pieces that each fit `limit` as a closed element of the same kind. Children are
// packed greedily; a child that is too large is cut itself. Code is cut at line breaks only.
function splitNode(node, limit) {
  if (sizeOf(node) <= limit) return [{ node, units: 1 }];
  if (typeof node === "string") {
    const pieces = splitText(node, limit);
    return pieces.map((piece, index) => ({ node: piece, units: index === pieces.length - 1 ? 1 : 0 }));
  }
  if (node.tag === "pre") {
    const wrapper = byteLength("<pre><code></code></pre>");
    const pieces = splitText(textOf(node), Math.max(16, limit - wrapper));
    return pieces.map((piece, index) => ({ node: el("pre", [el("code", [piece.replace(/\n$/, "")])]), units: index === pieces.length - 1 ? 1 : 0 }));
  }
  if (VOID.has(node.tag) || !node.children.length) return [{ node, units: 1 }];
  const header = node.tag === "table" && node.children.length > 1 && node.children[0].children.every(cell => cell.tag === "th") ? node.children[0] : null;
  const body = header ? node.children.slice(1) : node.children;
  const overhead = byteLength(openTag(node)) + byteLength(`</${node.tag}>`) + (header ? sizeOf(header) : 0);
  const budget = Math.max(16, limit - overhead - (node.tag === "ol" ? 24 : 0));
  const pieces = body.flatMap(child => splitNode(child, budget));
  const groups = [];
  let current = null;
  for (const piece of pieces) {
    const size = sizeOf(piece.node);
    if (!current || current.size + size > budget) groups.push(current = { nodes: [], size: 0, units: 0 });
    current.nodes.push(piece.node);
    current.size += size;
    current.units += piece.units;
  }
  let consumed = 0;
  const start = node.tag === "ol" ? parseInt(node.attrs.start, 10) || 1 : 1;
  return groups.map((group, index) => {
    const attrs = { ...node.attrs };
    if (node.tag === "ol" && index > 0) attrs.start = String(start + consumed);
    consumed += group.units;
    const children = header && index > 0 ? [header, ...group.nodes] : group.nodes;
    return { node: el(node.tag, children, attrs), units: 1 };
  });
}

// Headings and the title line of a code entry stay with the block that follows them.
const keepsWithNext = node => node.keep || /^h[1-3]$/.test(node.tag);

// Packs top-level blocks into parts of at most `limit` bytes of HTML.
export function splitBlocks(nodes, limit) {
  const atoms = [];
  let held = [];
  let heldSize = 0;
  for (const block of nodes) {
    if (keepsWithNext(block) && heldSize + sizeOf(block) < limit / 2) {
      held.push(block);
      heldSize += sizeOf(block);
      continue;
    }
    const pieces = splitNode(block, limit - heldSize).map(piece => piece.node);
    atoms.push([...held, pieces[0]], ...pieces.slice(1).map(piece => [piece]));
    held = [];
    heldSize = 0;
  }
  if (held.length) atoms.push(held);
  const parts = [];
  let current = null;
  for (const atom of atoms) {
    const size = atom.reduce((sum, node) => sum + sizeOf(node), 0);
    if (!current || current.size + size > limit) parts.push(current = { nodes: [], size: 0 });
    current.nodes.push(...atom);
    current.size += size;
  }
  return parts.map(part => part.nodes);
}

// ---- Entry to clipboard parts ----

function headline(entry) {
  const title = String(entry.title ?? "").trim();
  const language = String(entry.language ?? "").trim();
  const label = language && language.toLowerCase() !== "auto" ? language : "";
  const text = title && label ? `${title} (${label})` : title || label;
  return text ? { ...el("p", [el("b", [text])]), keep: true } : null;
}

// Returns {parts: [{html, plain}], hasCode}. HTML up to `max` bytes is one part; above that, several
// parts each start with "(Teil n/m)" and stay below `limit` bytes of HTML.
export function buildTeamsParts(entry, { limit = TEAMS_PART_LIMIT, max = TEAMS_MESSAGE_LIMIT } = {}) {
  let blocksOfEntry;
  if (entry.type === "code") {
    const head = headline(entry);
    blocksOfEntry = [...(head ? [head] : []), ...preBlock(entry.content ?? "")];
  } else if (entry.type === "text") blocksOfEntry = textToBlocks(entry.content ?? "");
  else blocksOfEntry = htmlToBlocks(entry.html ?? "");
  const hasCode = blocksOfEntry.some(function find(node) { return node.tag === "pre" || (isEl(node) && node.children.some(kid => isEl(kid) && find(kid))); });
  const total = blocksOfEntry.reduce((sum, node) => sum + sizeOf(node), 0);
  if (total <= max) {
    return { parts: [{ html: blocksOfEntry.map(toHtml).join(""), plain: toPlain(blocksOfEntry) }], hasCode };
  }
  const groups = splitBlocks(blocksOfEntry, limit - HEADER_RESERVE);
  const count = groups.length;
  return {
    hasCode,
    parts: groups.map((group, index) => {
      const label = `(Teil ${index + 1}/${count})`;
      return {
        html: `<p><b>${label}</b></p>${group.map(toHtml).join("")}`,
        plain: `${label}\n\n${toPlain(group)}`,
      };
    }),
  };
}
