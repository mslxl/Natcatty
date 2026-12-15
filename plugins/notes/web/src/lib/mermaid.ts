export const MERMAID_SECURITY_CONFIG = {
  securityLevel: "strict",
  maxTextSize: 50000,
  maxEdges: 500,
  flowchart: {
    htmlLabels: false,
  },
  sequence: {
    useMaxWidth: true,
  },
} as const;

export function neutralizeMermaidMath(source: string): string {
  return source.replaceAll("$$", String.raw`\$\$`);
}
