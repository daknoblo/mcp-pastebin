// Guesses the format of pasted text. Rules (rules.json) and cases (cases.json)
// are shared with the server fallback in internal/detect/detect.go.
import rules from "../../detect/rules.json" with { type: "json" };

const languages = rules.languages.map(lang => ({
  name: lang.name,
  patterns: lang.patterns.map(p => ({ re: new RegExp(p.re, p.i ? "gmi" : "gm"), w: p.w, max: p.max || 2 })),
}));

const shebangRe = /^#!\s*(?:\S*\/)?(?:env\s+(?:-S\s+)?)?([\w.-]+)/;
const fenceRe = /^\s*(?:```|~~~)/;
const headingRe = /^#{1,6}[ \t]+\S/m;
const listRe = /^[ \t]*(?:[-*+]|\d{1,3}[.)])[ \t]+\S/gm;
const linkRe = /\[[^\]\n]+\]\([^)\s]+\)/;
const tableRe = /^[ \t]*\|.+\|[ \t]*\n[ \t]*\|?[ \t]*:?-{3,}:?[ \t]*(?:\|[ \t]*:?-{3,}:?[ \t]*)*\|?[ \t]*$/m;
const boldRe = /\*\*[^*\n]+\*\*|__[^_\n]+__/;
const inlineCodeRe = /`[^`\n]+`/;
const quoteRe = /^>[ \t]+\S/m;
const yamlRuleRe = /^(?:---|\.\.\.)\s*$/;
const yamlItemRe = /^\s*-\s+\S/;
const yamlKeyRe = /^[ \t]*[A-Za-z_][\w.-]*:(?:[ \t]+\S.*)?[ \t]*$/;
const commentRe = /^\s*#/;
const indentedRe = /^[ \t]+\S/;
const codeEndRe = /[;{]\s*$/;
const codeCloseRe = /^\s*[})\]]+[;,]?\s*$/;
const proseStartRe = /^[A-Za-zÄÖÜäöüß]/;
const proseCodeRe = /[{};=<>$|&~\\[\]]|\w\(/;
const proseEndRe = /[.!?:,;]$/;

// The head of a text decides its format; keeps huge pastes cheap.
const MAX_SCAN = 64 * 1024;
const TEXT = { format: "text", language: "" };

function markdownKinds(text, fences) {
  let n = fences >= 2 ? 2 : 0;
  if (headingRe.test(text)) n++;
  if ((text.match(listRe) || []).length >= 2) n++;
  if (linkRe.test(text)) n++;
  if (tableRe.test(text)) n += 2;
  if (boldRe.test(text)) n++;
  if (inlineCodeRe.test(text)) n++;
  if (quoteRe.test(text)) n++;
  return n;
}

function bestLanguage(text) {
  let best = "", top = 0;
  for (const lang of languages) {
    let score = 0;
    for (const p of lang.patterns) score += Math.min((text.match(p.re) || []).length, p.max) * p.w;
    if (score > top) { best = lang.name; top = score; }
  }
  return [best, top];
}

// Share of non-empty lines that read like a German or English sentence.
function proseRatio(lines) {
  let total = 0, sentences = 0;
  for (const raw of lines) {
    const line = raw.trim();
    if (!line) continue;
    total++;
    if (!proseStartRe.test(line) || proseCodeRe.test(line)) continue;
    const words = line.split(/\s+/).length;
    if (words >= 7 || (words >= 5 && proseEndRe.test(line))) sentences++;
  }
  return total ? sentences / total : 0;
}

function looksLikeYAML(lines) {
  let keys = 0, nested = false, count = 0;
  for (const l of lines) {
    if (!l.trim() || commentRe.test(l)) continue;
    count++;
    if (yamlRuleRe.test(l)) continue;
    if (yamlItemRe.test(l)) nested = nested || indentedRe.test(l);
    else if (yamlKeyRe.test(l)) { keys++; nested = nested || indentedRe.test(l); }
    else return false;
  }
  return count >= 3 && keys >= 3 && nested;
}

function structural(lines) {
  const codey = lines.filter(l => codeEndRe.test(l) || codeCloseRe.test(l)).length;
  return lines.length >= 3 && codey >= 3 && codey / lines.length >= 0.3;
}

function validJSON(text) {
  try { JSON.parse(text); return true; } catch { return false; }
}

// Returns { format: "text" | "markdown" | "code", language } where language is
// a CodeMirror/chroma language name for code and "" otherwise. Rich text is
// decided by the clipboard, not here.
export function detect(content) {
  const text = content.slice(0, MAX_SCAN).replace(/\r\n?/g, "\n");
  const trimmed = text.trim();
  if (!trimmed) return TEXT;
  const shebang = shebangRe.exec(trimmed);
  if (shebang) return { format: "code", language: rules.shebang[shebang[1].replace(/[\d.]+$/, "")] || "" };
  if (trimmed.length >= 5 && /^[{[]/.test(trimmed) && /[}\]]$/.test(trimmed) && validJSON(trimmed)) return { format: "code", language: "JSON" };

  const lines = text.split("\n");
  const outside = [];
  let fences = 0, inFence = false;
  for (const line of lines) {
    if (fenceRe.test(line)) { fences++; inFence = !inFence; continue; }
    if (!inFence) outside.push(line);
  }
  const prose = outside.join("\n");
  const [codeText, codeLines] = fences >= 2 ? [prose, outside] : [text, lines];
  const md = markdownKinds(prose, fences);
  const [best, score] = bestLanguage(codeText);
  const ratio = proseRatio(codeLines);

  if (md >= 3) return { format: "markdown", language: "" };
  if (score >= rules.min_score && ratio < 0.5 && (md < 2 || score >= 2 * rules.min_score)) return { format: "code", language: best };
  if (looksLikeYAML(lines)) return { format: "code", language: "YAML" };
  const nonEmpty = lines.filter(l => l.trim());
  if (md >= 2 || (nonEmpty.length >= 2 && /^#{1,6}[ \t]+\S/.test(nonEmpty[0]))) return { format: "markdown", language: "" };
  if (structural(nonEmpty) && ratio < 0.3) return { format: "code", language: "" };
  return TEXT;
}
