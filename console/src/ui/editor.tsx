import { autocompletion, closeBrackets, completionKeymap } from "@codemirror/autocomplete";
import { defaultKeymap, history, historyKeymap } from "@codemirror/commands";
import { PostgreSQL, sql } from "@codemirror/lang-sql";
import { bracketMatching, HighlightStyle, syntaxHighlighting } from "@codemirror/language";
import { Compartment, EditorState, Prec } from "@codemirror/state";
import { drawSelection, EditorView, keymap, lineNumbers } from "@codemirror/view";
import { tags } from "@lezer/highlight";
import { type Ref, useEffect, useEffectEvent, useImperativeHandle, useRef } from "react";

const colours = HighlightStyle.define([
  { tag: [tags.keyword, tags.typeName], color: "var(--primary)" },
  { tag: [tags.string, tags.special(tags.string)], color: "var(--code-text)" },
  { tag: [tags.number, tags.bool, tags.null], color: "var(--code-number)" },
  { tag: tags.comment, color: "var(--muted-foreground)", fontStyle: "italic" },
]);

const look = EditorView.theme({
  "&": { fontSize: "13px" },
  "&.cm-focused": { outline: "none" },
  ".cm-scroller": { fontFamily: "var(--font-mono)", lineHeight: "1.6", minHeight: "10rem", maxHeight: "24rem" },
  ".cm-content": { caretColor: "var(--foreground)", padding: "0.75rem 0" },
  ".cm-cursor": { borderLeftColor: "var(--foreground)" },
  ".cm-gutters": { background: "transparent", color: "var(--muted-foreground)", border: "none" },
  "&.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground, .cm-selectionBackground": { background: "var(--accent)" },
  ".cm-tooltip": { background: "var(--popover)", border: "1px solid var(--border)", borderRadius: "var(--radius)" },
  ".cm-tooltip.cm-tooltip-autocomplete > ul > li[aria-selected]": { background: "var(--accent)", color: "var(--accent-foreground)" },
});

export interface EditorHandle {
  /** What is selected, or everything, and where it begins. */
  chosen: () => { text: string; from: number };
  /** Puts the cursor somewhere, and the editor in focus. */
  goTo: (place: number) => void;
  replace: (text: string) => void;
}

interface EditorProps {
  label: string;
  value: string;
  onChange: (text: string) => void;
  onSelect: (some: boolean) => void;
  /** Ctrl+Enter, or Cmd+Enter on a Mac. */
  onRun: () => void;
  /** Tables with their columns, for completion. */
  schema: Record<string, string[]>;
  ref: Ref<EditorHandle>;
}

/** An editor for SQL. Tab leaves it, as it does every other field. */
export function Editor({ label, value, onChange, onSelect, onRun, schema, ref }: EditorProps) {
  const place = useRef<HTMLDivElement>(null);
  const view = useRef<EditorView>(null);
  const language = useRef(new Compartment());
  const changed = useEffectEvent(onChange);
  const selected = useEffectEvent(onSelect);
  const run = useEffectEvent(onRun);
  const first = useEffectEvent(() => ({ value, label }));

  useEffect(() => {
    if (!place.current) return;
    const { value: doc, label: name } = first();
    const made = new EditorView({
      parent: place.current,
      state: EditorState.create({
        doc,
        extensions: [
          Prec.highest(keymap.of([{ key: "Mod-Enter", run: () => (run(), true) }])),
          lineNumbers(),
          history(),
          drawSelection(),
          bracketMatching(),
          closeBrackets(),
          autocompletion(),
          keymap.of([...completionKeymap, ...defaultKeymap, ...historyKeymap]),
          language.current.of(sql({ dialect: PostgreSQL })),
          syntaxHighlighting(colours),
          look,
          EditorView.lineWrapping,
          EditorView.contentAttributes.of({ "aria-label": name, spellcheck: "false" }),
          EditorView.updateListener.of((update) => {
            if (update.docChanged) changed(update.state.doc.toString());
            if (update.selectionSet || update.docChanged) selected(!update.state.selection.main.empty);
          }),
        ],
      }),
    });
    view.current = made;
    return () => made.destroy();
  }, []);

  useImperativeHandle(
    ref,
    () => ({
      chosen: () => {
        const state = view.current?.state;
        if (!state) return { text: "", from: 0 };
        const { from, to, empty } = state.selection.main;
        return empty ? { text: state.doc.toString(), from: 0 } : { text: state.sliceDoc(from, to), from };
      },
      goTo: (at) => {
        view.current?.dispatch({ selection: { anchor: Math.min(at, view.current.state.doc.length) }, scrollIntoView: true });
        view.current?.focus();
      },
      replace: (text) => {
        view.current?.dispatch({ changes: { from: 0, to: view.current.state.doc.length, insert: text }, selection: { anchor: text.length } });
        view.current?.focus();
      },
    }),
    [],
  );

  useEffect(() => {
    view.current?.dispatch({ effects: language.current.reconfigure(sql({ dialect: PostgreSQL, schema })) });
  }, [schema]);

  return <div ref={place} className="rounded-md border border-input bg-card focus-within:outline-2 focus-within:outline-offset-2 focus-within:outline-ring" />;
}
