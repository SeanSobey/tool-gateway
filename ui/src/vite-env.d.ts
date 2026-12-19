/// <reference types="vite/client" />

interface ImportMetaEnv {
  /** "mock" (default) or "http". */
  readonly VITE_API_MODE?: string;
}

interface ImportMeta {
  readonly env: ImportMetaEnv;
}

declare module '*.svg?raw' {
  const content: string;
  export default content;
}
