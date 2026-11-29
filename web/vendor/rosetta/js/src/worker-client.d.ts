import type { DeriveOutput, DeriveRequest, Format, InspectCall, Inspection, Ktx2Report, Ktx2Request, Output, SourceFiles, OpenOptions, UsdEditOp, UsdEditResult } from "./index.js";

export class RosettaWorker {
  static create(wasmUrl?: string | URL, options?: { workerUrl?: string | URL }): Promise<RosettaWorker>;
  about(): Promise<Record<string, unknown>>;
  detect(name: string | null | undefined, head: Uint8Array | ArrayBuffer): Promise<Record<string, unknown>>;
  capabilities(format?: Format): Promise<Record<string, unknown>>;
  encodeKtx2(image: Uint8Array | ArrayBuffer, request: Ktx2Request): Promise<Output<Ktx2Report>>;
  derive(source: Uint8Array | ArrayBuffer | Blob, request: DeriveRequest, options?: { transfer?: boolean; files?: SourceFiles }): Promise<DeriveOutput[]>;
  inspect(source: Uint8Array | ArrayBuffer | Blob, request?: InspectCall, options?: { transfer?: boolean; files?: SourceFiles }): Promise<Inspection>;
  open(source: Uint8Array | ArrayBuffer | Blob, options?: OpenOptions, files?: SourceFiles): Promise<WorkerDocument>;
  terminate(): void;
}

export interface WorkerDocument {
  edit(): Promise<WorkerEditor>;
  close(): Promise<void>;
}
export interface WorkerEditor {
  apply(ops: UsdEditOp[] | string): Promise<UsdEditResult>;
  layer(): Promise<Uint8Array>;
  close(): Promise<void>;
}
