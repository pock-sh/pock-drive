// Web Worker entry: runs rosetta off the main thread.
//
//   const worker = new Worker(new URL("@pock-sh/rosetta/worker", import.meta.url), { type: "module" });
//
// Use it through ./worker-client.js (`RosettaWorker`). Messages are
// `{id, type, ...args}` and replies `{id, ok, value}` or `{id, ok: false, error}`;
// output bytes are transferred, not copied.
import { Rosetta, RosettaError } from "./index.js";

let rosetta = null;
const documents = new Map();
const editors = new Map();
let nextHandle = 1;
const editorFor = (id) => {
  const entry = editors.get(id);
  if (!entry) throw new Error("editor is closed");
  return entry.editor;
};

const handlers = {
  async load({ wasmUrl }) {
    rosetta = await Rosetta.load(wasmUrl);
    return true;
  },
  async open({ bytes, options, files }) {
    const doc = await rosetta.open(bytes, options, files);
    const id = nextHandle++; documents.set(id, doc); return id;
  },
  edit({ document }) {
    const doc = documents.get(document);
    if (!doc) throw new Error("document is closed");
    const id = nextHandle++; editors.set(id, { document, editor: doc.edit() }); return id;
  },
  applyEdit: ({ editor, ops }) => editorFor(editor).apply(ops),
  editLayer: ({ editor }) => editorFor(editor).layer(),
  closeEditor({ editor }) { editors.get(editor)?.editor.close(); editors.delete(editor); },
  closeDocument({ document }) {
    for (const [id, value] of editors) if (value.document === document) { value.editor.close(); editors.delete(id); }
    documents.get(document)?.close(); documents.delete(document);
  },
  about: () => rosetta.about(),
  detect: ({ name, head }) => rosetta.detect(name, head),
  capabilities: ({ format }) => rosetta.capabilities(format),
  encodeKtx2: ({ image, request }) => rosetta.encodeKtx2(image, request),
  derive: ({ bytes, request, files }) => rosetta.derive(bytes, request, files),
  inspect: ({ bytes, request, files }) => rosetta.inspect(bytes, request, files),
};

self.onmessage = async ({ data }) => {
  const { id, type } = data;
  try {
    if (type !== "load" && !rosetta) throw new Error("call load first");
    const handler = handlers[type];
    if (!handler) throw new Error(`unknown message type ${type}`);
    const value = await handler(data);
    const transfer = value instanceof Uint8Array ? [value.buffer] : Array.isArray(value) ? value.filter((o) => o.ok && o.bytes?.buffer).map((o) => o.bytes.buffer) : value?.bytes?.buffer ? [value.bytes.buffer] : [];
    self.postMessage({ id, ok: true, value }, transfer);
  } catch (e) {
    const error = e instanceof RosettaError ? { kind: "RosettaError", error: e.error } : { kind: e?.name ?? "Error", message: String(e?.message ?? e) };
    self.postMessage({ id, ok: false, error });
  }
};
