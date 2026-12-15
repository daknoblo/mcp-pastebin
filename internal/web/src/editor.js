import { basicSetup } from "codemirror";
import { Compartment, EditorState } from "@codemirror/state";
import { EditorView, keymap } from "@codemirror/view";
import { indentWithTab } from "@codemirror/commands";
import { HighlightStyle, LanguageDescription, syntaxHighlighting } from "@codemirror/language";
import { languages } from "@codemirror/language-data";
import { tags } from "@lezer/highlight";
import { applySourceChanges, normalizeLines } from "./source-model.js";

export const availableLanguages = languages;

const german = {
  "Control character": "Steuerzeichen", "Folded lines": "Eingeklappte Zeilen",
  "Unfold": "Aufklappen", "Fold line": "Zeile einklappen", "Unfold line": "Zeile aufklappen",
  "Go to line": "Zu Zeile springen", "go": "Los", "Find": "Suchen",
  "Replace": "Ersetzen", "next": "Weiter", "previous": "Zurück", "all": "Alle",
  "match case": "Groß-/Kleinschreibung", "by word": "Ganze Wörter",
  "regexp": "Regulärer Ausdruck", "replace": "Ersetzen", "replace all": "Alle ersetzen",
  "close": "Schließen", "No matches": "Keine Treffer", "replaced $ matches": "$ Treffer ersetzt",
  "replaced match on line $": "Treffer in Zeile $ ersetzt", "on line": "in Zeile",
};

function guess(source) {
  if (/^\s*package\s+\w+/m.test(source)) return "Go";
  if (/^\s*(?:from\s+\w+\s+import|def\s+\w+\(|import\s+\w+\s*$)/m.test(source)) return "Python";
  if (/^\s*</.test(source)) return "HTML";
  if (/^\s*[\[{]/.test(source)) {
    try { JSON.parse(source); return "JSON"; } catch { /* Other languages can start with a brace. */ }
  }
  if (/\b(?:const|let|function|console\.log)\b/.test(source)) return "JavaScript";
  if (/^\s*(?:SELECT|INSERT INTO|CREATE TABLE)\b/im.test(source)) return "SQL";
  if (/^#!.*(?:ba)?sh/.test(source)) return "Shell";
  if (/^\s*(?:public\s+class|using\s+System)/m.test(source)) return "C#";
  return "";
}

export function createEditor(parent, hint, hooks = {}) {
  let raw = "", pasted = null, filename = "", choice = "auto", generation = 0;
  const language = new Compartment();
  const colors = HighlightStyle.define([
    { tag: [tags.keyword, tags.modifier, tags.operatorKeyword], color: "var(--cp-accent)" },
    { tag: [tags.string, tags.regexp], color: "var(--cp-success)" },
    { tag: [tags.number, tags.bool, tags.typeName, tags.function(tags.variableName)], color: "var(--cp-link)" },
    { tag: [tags.comment, tags.meta], color: "var(--cp-text-soft)", fontStyle: "italic" },
  ]);
  const view = new EditorView({
    parent,
    state: EditorState.create({
      extensions: [
        basicSetup,
        keymap.of([indentWithTab]),
        EditorState.tabSize.of(4),
        EditorState.phrases.of(german),
        EditorView.cspNonce.of(document.querySelector('meta[name="csp-nonce"]').content),
        EditorView.contentAttributes.of({ "aria-label": "Quelltext eingeben", spellcheck: "false" }),
        EditorView.theme({
          "&": { color: "var(--cp-text)", backgroundColor: "var(--cp-surface)" },
          ".cm-content": { caretColor: "var(--cp-accent)", padding: "16px 0" },
          ".cm-cursor, .cm-dropCursor": { borderLeftColor: "var(--cp-accent)" },
          ".cm-gutters": { backgroundColor: "var(--cp-surface-soft)", color: "var(--cp-text-soft)", borderColor: "var(--cp-border)" },
          ".cm-activeLine, .cm-activeLineGutter": { backgroundColor: "var(--cp-accent-soft)" },
          "&.cm-focused .cm-selectionBackground, .cm-selectionBackground, ::selection": { backgroundColor: "var(--cp-highlight)" },
          ".cm-panels, .cm-tooltip": { color: "var(--cp-text)", backgroundColor: "var(--cp-surface-soft)", borderColor: "var(--cp-border)" },
        }),
        syntaxHighlighting(colors),
        language.of([]),
        EditorView.updateListener.of(update => {
          if (!update.docChanged) return;
          const changes = [];
          update.changes.iterChanges((from, to, _fromB, _toB, inserted) => {
            changes.push({ from, to, text: inserted.toString() });
          });
          raw = applySourceChanges(raw, changes, pasted);
          pasted = null;
          hooks.onChange?.();
        }),
        EditorView.domEventHandlers({
          paste(event) {
            const text = event.clipboardData?.getData("text/plain");
            if (text === undefined) return false;
            event.preventDefault();
            pasted = text;
            view.dispatch(view.state.replaceSelection(normalizeLines(text)));
            hooks.onPaste?.();
            return true;
          },
        }),
      ],
    }),
  });
  async function setLanguage(next = choice) {
    choice = next;
    const request = ++generation;
    const name = next === "auto" ? guess(raw) : next;
    const desc = (next === "auto" && filename && LanguageDescription.matchFilename(languages, filename)) ||
      (name ? LanguageDescription.matchLanguageName(languages, name, true) : null);
    hint.textContent = next === "auto" ? (desc ? `Erkannt: ${desc.name}` : "Erkennung beim Speichern") : "";
    if (!desc) {
      view.dispatch({ effects: language.reconfigure([]) });
      return;
    }
    const support = await desc.load();
    if (request === generation) view.dispatch({ effects: language.reconfigure(support) });
  }
  return {
    view,
    getText: () => raw,
    setText(text, name = "") {
      view.dispatch({ changes: { from: 0, to: view.state.doc.length, insert: normalizeLines(text) } });
      raw = text;
      filename = name;
      return setLanguage();
    },
    setLanguage,
  };
}
