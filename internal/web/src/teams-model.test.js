import test from "node:test";
import assert from "node:assert/strict";
import { buildTeamsParts, htmlToBlocks, parseHtml, safeHref, sizeOf, toHtml, TEAMS_PART_LIMIT } from "./teams-model.js";

const html = (entry, options) => buildTeamsParts(entry, options).parts.map(part => part.html).join("");
const bytes = text => new TextEncoder().encode(text).length;
const markdown = source => ({ type: "markdown", html: source });

test("Markdown HTML keeps headings, lists, table, code, links, quote and task items", () => {
  const source = `<h1>Titel</h1><h2>Zwei</h2><h4>Vier</h4>
<p>Text mit <strong>fett</strong>, <em>kursiv</em>, <del>weg</del>, <code>x := 1</code> und <a href="https://example.com/a?b=1&amp;c=2" rel="nofollow">Link</a>.</p>
<ul>
<li>eins
<ul><li>verschachtelt</li></ul></li>
<li><p>lose</p><p>Absatz</p></li>
</ul>
<ol start="3"><li>drei</li><li>vier</li></ol>
<ul><li><input checked="" disabled="" type="checkbox"> erledigt</li><li><input disabled="" type="checkbox"> offen</li></ul>
<blockquote><p>Zitat</p></blockquote>
<hr>
<table><thead><tr><th>A</th><th style="text-align:right">B</th></tr></thead><tbody><tr><td>1</td><td>2 &lt; 3</td></tr></tbody></table>
<div class="highlight"><pre class="chroma"><code class="language-go" data-lang="go"><span class="kn">package</span> <span class="nx">main</span>
<span class="kd">func</span> <span class="nf">main</span><span class="p">()</span> <span class="p">{</span>
	<span class="nx">x</span> <span class="o">:=</span> <span class="s">&#34;a&#34;</span>
<span class="p">}</span>
</code></pre></div>`;
  const { parts, hasCode } = buildTeamsParts(markdown(source));
  assert.equal(parts.length, 1);
  assert.equal(hasCode, true);
  assert.equal(parts[0].html, [
    "<h1>Titel</h1><h2>Zwei</h2><h3>Vier</h3>",
    "<p>Text mit <b>fett</b>, <i>kursiv</i>, <s>weg</s>, <code>x := 1</code> und <a href=\"https://example.com/a?b=1&amp;c=2\">Link</a>.</p>",
    "<ul><li>eins<ul><li>verschachtelt</li></ul></li><li>lose<br>Absatz</li></ul>",
    "<ol start=\"3\"><li>drei</li><li>vier</li></ol>",
    "<ul><li>☑ erledigt</li><li>☐ offen</li></ul>",
    "<blockquote><p>Zitat</p></blockquote>",
    "<hr>",
    "<table><tr><th>A</th><th>B</th></tr><tr><td>1</td><td>2 &lt; 3</td></tr></table>",
    "<pre><code>package main\nfunc main() {\n\tx := \"a\"\n}</code></pre>",
  ].join(""));
  assert.match(parts[0].plain, /^Titel\n\nZwei\n\nVier\n\nText mit fett, kursiv, weg, x := 1 und Link \(https:\/\/example\.com\/a\?b=1&c=2\)\./);
  assert.match(parts[0].plain, /- eins\n {2}- verschachtelt\n- lose\n {2}Absatz\n\n3\. drei\n4\. vier\n\n- ☑ erledigt\n- ☐ offen\n\n> Zitat\n\n---\n\nA \| B\n1 \| 2 < 3\n\npackage main\nfunc main\(\) \{\n\tx := "a"\n\}$/);
});

test("rich text loses styles, classes, scripts and images", () => {
  const source = `<div class="x" style="color:red"><p style="font-size:30px">Hallo <span style="font-weight:bold" class="c">Welt</span> <font color="red">rot</font><script>alert(1)</script></p><img src="data:image/png;base64,AAAA" alt="Bild"> <style>p{color:red}</style><u>unter</u><p></p><p>&nbsp;</p></div><h6 class="k">klein</h6>`;
  const out = html({ type: "rich", html: source });
  assert.equal(out, "<p>Hallo Welt rot</p><p>Bild unter</p><h3>klein</h3>");
});

test("dangerous links are removed but their text stays", () => {
  const out = html(markdown(`<p><a href="javascript:alert(1)">a</a> <a href=" JaVa\tScript:alert(1)">b</a> <a href="data:text/html,x">c</a> <a href="/relativ">d</a> <a href="ftp://x/y">e</a> <a href="mailto:a@b.de">f</a> <a href="http://ok.de/">g</a></p>`));
  assert.equal(out, "<p>a b c d e <a href=\"mailto:a@b.de\">f</a> <a href=\"http://ok.de/\">g</a></p>");
  assert.equal(safeHref("javascript:1"), "");
  assert.equal(safeHref("https://x.de"), "https://x.de");
});

test("code keeps tabs and indentation in one pre block with a bold title line", () => {
  const content = "def f():\n\tif x:\n\t\treturn \"<a>\" & 1\n    spaces\n";
  const { parts } = buildTeamsParts({ type: "code", title: "Mein Skript", language: "Python", content });
  assert.equal(parts[0].html, "<p><b>Mein Skript (Python)</b></p><pre><code>def f():\n\tif x:\n\t\treturn \"&lt;a&gt;\" &amp; 1\n    spaces</code></pre>");
  assert.equal(parts[0].plain, "Mein Skript (Python)\n\ndef f():\n\tif x:\n\t\treturn \"<a>\" & 1\n    spaces");
  assert.equal(html({ type: "code", title: "", language: "auto", content: "x" }), "<pre><code>x</code></pre>");
});

test("plain text keeps paragraphs, line breaks, indentation and links URLs", () => {
  const out = html({ type: "text", content: "Erste Zeile\n\tEingerückt  doppelt\r\n\r\nSiehe https://example.com/pfad?a=1&b=2), danach\njavascript:alert(1) bleibt Text <b>\n" });
  assert.equal(out, "<p>Erste Zeile<br>\u00a0\u00a0\u00a0\u00a0Eingerückt \u00a0doppelt</p><p>Siehe <a href=\"https://example.com/pfad?a=1&amp;b=2\">https://example.com/pfad?a=1&amp;b=2</a>), danach<br>javascript:alert(1) bleibt Text &lt;b&gt;</p>");
});

test("output never contains class, style, script or image markup", () => {
  const dirty = `<p class="a" style="b" onclick="x()" id="i">t</p><svg><script>1</script></svg><iframe src="x"></iframe><table class="t"><tr style="x"><td class="c" colspan="2">z</td></tr></table><ol class="o" start="2"><li class="l">x</li></ol><img src="x.png"><pre class="chroma"><code><span class="kn" style="color:red">a</span></code></pre>`;
  const out = html(markdown(dirty));
  assert.doesNotMatch(out, /class=|style=|onclick|id=|<script|<img|<svg|<iframe|<span|colspan/i);
  assert.match(out, /<ol start="2"><li>x<\/li><\/ol>/);
});

test("parser handles implied end tags, comments and entities", () => {
  const blocks = htmlToBlocks("<!-- c --><p>eins<p>zwei &amp; &#228; &auml; &unbekannt;<ul><li>a<li>b</ul><table><tr><td>1<td>2<tr><td>3</table></p>");
  assert.equal(blocks.map(toHtml).join(""), "<p>eins</p><p>zwei &amp; ä ä &amp;unbekannt;</p><ul><li>a</li><li>b</li></ul><table><tr><td>1</td><td>2</td></tr><tr><td>3</td></tr></table>");
  assert.deepEqual(parseHtml("<p>a</p></div></p>").length, 1);
});

// Pairs of start/end tags must nest, so that every part is a valid, closed fragment.
function assertBalanced(fragment) {
  const stack = [];
  for (const match of fragment.matchAll(/<(\/?)([a-z0-9]+)[^>]*>/g)) {
    if (["br", "hr"].includes(match[2])) continue;
    if (match[1]) assert.equal(stack.pop(), match[2], `unbalanced ${match[2]}`);
    else stack.push(match[2]);
  }
  assert.deepEqual(stack, []);
}
const textOfHtml = fragment => parseHtml(fragment).map(function text(node) { return typeof node === "string" ? node : node.tag === "br" ? "\n" : node.children.map(text).join(""); }).join("");

test("short entries are one part without a part label", () => {
  const { parts } = buildTeamsParts({ type: "text", content: "kurz" });
  assert.equal(parts.length, 1);
  assert.equal(parts[0].html, "<p>kurz</p>");
});

test("long code is cut at line breaks into closed pre blocks below the limit", () => {
  const lines = Array.from({ length: 4000 }, (_, i) => `\tline ${i} <tag> & "ü" ${"x".repeat(i % 40)}`);
  const content = lines.join("\n");
  const { parts } = buildTeamsParts({ type: "code", title: "Lang", language: "Go", content });
  assert.ok(parts.length > 3);
  const joined = [];
  parts.forEach((part, index) => {
    assert.ok(bytes(part.html) < TEAMS_PART_LIMIT, `part ${index + 1}: ${bytes(part.html)}`);
    assert.ok(part.html.startsWith(`<p><b>(Teil ${index + 1}/${parts.length})</b></p>`));
    assertBalanced(part.html);
    const pre = /<pre><code>([\s\S]*)<\/code><\/pre>$/.exec(part.html);
    assert.ok(pre, "ends with a closed code block");
    joined.push(textOfHtml(pre[0]));
  });
  assert.equal(joined.join("\n"), content);
  assert.equal(parts.every(part => !part.html.endsWith("\n</code></pre>")), true);
});

test("a single code line longer than a part is cut inside the line", () => {
  const { parts } = buildTeamsParts({ type: "code", content: `${"a&".repeat(30000)}\nende` });
  assert.ok(parts.length >= 3);
  for (const part of parts) assert.ok(bytes(part.html) < TEAMS_PART_LIMIT);
  assert.equal(parts.map(part => textOfHtml(/<pre>[\s\S]*<\/pre>/.exec(part.html)[0])).join(""), `${"a&".repeat(30000)}\nende`);
});

test("long Markdown is cut between blocks, list items and table rows; order and closing are kept", () => {
  const items = Array.from({ length: 700 }, (_, i) => `<li>Punkt ${i} ${"wort ".repeat(10)}<ul><li>unter ${i}</li></ul></li>`).join("");
  const rows = Array.from({ length: 600 }, (_, i) => `<tr><td>zelle ${i}</td><td>${"y".repeat(20)}</td></tr>`).join("");
  const paragraphs = Array.from({ length: 500 }, (_, i) => `<p>Absatz ${i} ${"text ".repeat(20)}</p>`).join("");
  const source = `<h1>Anfang</h1><ol start="5">${items}</ol><table><thead><tr><th>Name</th><th>Wert</th></tr></thead><tbody>${rows}</tbody></table>${paragraphs}<blockquote>${paragraphs}</blockquote>`;
  const { parts } = buildTeamsParts(markdown(source));
  assert.ok(parts.length > 4);
  let ordered = "";
  parts.forEach((part, index) => {
    assert.ok(bytes(part.html) < TEAMS_PART_LIMIT);
    assert.ok(part.html.startsWith(`<p><b>(Teil ${index + 1}/${parts.length})</b></p>`));
    assertBalanced(part.html);
    ordered += part.html.replace(/^<p><b>\(Teil \d+\/\d+\)<\/b><\/p>/, "");
  });
  const itemNumbers = [...ordered.matchAll(/Punkt (\d+) /g)].map(m => Number(m[1]));
  assert.deepEqual(itemNumbers, Array.from({ length: 700 }, (_, i) => i));
  assert.deepEqual([...ordered.matchAll(/zelle (\d+)</g)].map(m => Number(m[1])), Array.from({ length: 600 }, (_, i) => i));
  assert.equal([...ordered.matchAll(/Absatz (\d+) /g)].length, 1000);
  assert.ok(parts.slice(1).some(part => part.html.includes("<tr><th>Name</th><th>Wert</th></tr>")), "table header repeats");
  assert.ok(parts.some(part => /<ol start="\d+">/.test(part.html) && part.html.includes("Punkt ")), "numbering continues");
  assert.match(parts[0].html, /<ol start="5"><li>Punkt 0 /);
});

test("a paragraph larger than a part is cut at blanks with formatting kept closed", () => {
  const long = `<p>${"<b>fett und lang </b>".repeat(4000)}${"wort ".repeat(8000)}</p>`;
  const { parts } = buildTeamsParts(markdown(long));
  assert.ok(parts.length > 3);
  for (const part of parts) {
    assert.ok(bytes(part.html) < TEAMS_PART_LIMIT);
    assertBalanced(part.html);
  }
  const words = parts.map(part => textOfHtml(part.html).replace(/^\(Teil \d+\/\d+\)/, "")).join("");
  assert.equal(words.replace(/\s+/g, " ").trim(), `${"fett und lang ".repeat(4000)}${"wort ".repeat(8000)}`.trim());
});

test("size accounting matches the serialised bytes", () => {
  const [block] = htmlToBlocks("<p>ä€😀 &amp; <b>x</b></p>");
  assert.equal(sizeOf(block), bytes(toHtml(block)));
});

test("a heading or code title is never left alone at the end of a part", () => {
  const filler = Array.from({ length: 30 }, (_, i) => `<p>${"wort ".repeat(40)}${i}</p>`).join("");
  const source = `${filler}<h2>Kapitel</h2><pre><code>${"zeile\n".repeat(5000)}</code></pre>`;
  const { parts } = buildTeamsParts(markdown(source), { limit: 8000, max: 8000 });
  parts.forEach((part, index) => {
    assert.ok(bytes(part.html) < 8000, `part ${index + 1}`);
    assert.doesNotMatch(part.html, /<h2>Kapitel<\/h2>$/);
  });
  assert.ok(parts.some(part => part.html.includes("<h2>Kapitel</h2><pre>")));
  const code = buildTeamsParts({ type: "code", title: "T", language: "Go", content: "x\n".repeat(30000) });
  assert.ok(code.parts[0].html.startsWith("<p><b>(Teil 1/"));
  assert.match(code.parts[0].html, /<\/b><\/p><p><b>T \(Go\)<\/b><\/p><pre><code>x\n/);
});
