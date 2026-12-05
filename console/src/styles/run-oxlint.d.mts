export type Diagnostic = { code: string; severity: string; filename: string; message: string };

export const CONSOLE: string;
export const PLUGIN: string;
export function runOxlint(args: string[]): Diagnostic[];
export function scratchDir(): {
  path: string;
  write: (name: string, text: string) => string;
  remove: () => void;
};
