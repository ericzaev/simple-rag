// An Image marker in Chunk or answer text (ADR 0007): exactly `![](image:<uuid>)`, lowercase uuid.
export const imageMarker = /!\[\]\(image:([0-9a-f-]{36})\)/

// Text with its markers split out, in order: plain text keeps `text`, a marker becomes `image` (its id).
export function splitImages(text: string) {
  return text.split(new RegExp(imageMarker.source, 'g'))
    .map((s, i): { text?: string, image?: string } => (i % 2 ? { image: s } : { text: s }))
    .filter(p => p.image || p.text)
}
