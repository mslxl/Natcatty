export const IR_LIMIT_BYTES = 128 * 1024;

const encoder = new TextEncoder();

export function modeForBody(body: string): "ir" | "sv" {
  return encoder.encode(body).byteLength <= IR_LIMIT_BYTES ? "ir" : "sv";
}
