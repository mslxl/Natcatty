import { mkdir } from "node:fs/promises";
import { dirname } from "node:path";

import { buildMermaid, mermaidOutfile } from "./mermaid-bundle.mjs";

await mkdir(dirname(mermaidOutfile), { recursive: true });
await buildMermaid();
