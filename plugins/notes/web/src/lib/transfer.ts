import { dataUrlBlob } from "./assets";
import { sanitizeHTML } from "./security";

export function imageFiles(files: Iterable<File>): File[] {
  return [...files].filter(
    (file) => file.type === "" || file.type.startsWith("image/"),
  );
}

export async function insertImageFiles(
  files: Iterable<File>,
  insert: (file: File) => Promise<void>,
): Promise<number> {
  const images = imageFiles(files);
  for (const image of images) {
    await insert(image);
  }
  return images.length;
}

export async function uploadAndInsertImage(
  file: Blob,
  mimeHint: string,
  upload: (file: Blob, mimeHint: string) => Promise<string>,
  insert: (ref: string) => void,
): Promise<string> {
  const ref = await upload(file, mimeHint);
  insert(ref);
  return ref;
}

export async function preparePastedHTML(
  source: string,
  upload: (blob: Blob) => Promise<string>,
): Promise<string> {
  const parsed = new DOMParser().parseFromString(sanitizeHTML(source), "text/html");
  for (const image of parsed.querySelectorAll("img")) {
    const src = image.getAttribute("src");
    if (!src?.startsWith("data:image/")) {
      continue;
    }
    const ref = await upload(dataUrlBlob(src));
    image.setAttribute("src", ref);
  }
  return parsed.body.innerHTML;
}
