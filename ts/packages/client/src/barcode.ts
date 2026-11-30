/**
 * Decodes the capture time from a test pattern frame of the reference server.
 * The layout is defined in go/media/pattern.go: a row of square blocks one
 * block from the top-left corner, block size width/80; two start markers
 * (white, black), 48 bits of Unix milliseconds, an 8-bit checksum.
 */
export const BARCODE_COLUMNS = 80;

export interface Pixels {
  width: number;
  height: number;
  data: Uint8ClampedArray | Uint8Array;
}

export function decodeBarcode(img: Pixels): number | null {
  const block = img.width / BARCODE_COLUMNS;
  const y = Math.floor(block * 1.5);
  const bit = (i: number) => {
    const x = Math.floor(block * (i + 1) + block / 2);
    const o = (y * img.width + x) * 4;
    return (img.data[o] + img.data[o + 1] + img.data[o + 2]) / 3 > 128;
  };
  if (!bit(0) || bit(1)) return null;
  let ms = 0;
  for (let i = 0; i < 48; i++) ms = ms * 2 + (bit(2 + i) ? 1 : 0);
  let sum = 0;
  let rest = ms;
  for (let i = 0; i < 6; i++) {
    sum = (sum + (rest % 256)) % 256;
    rest = Math.floor(rest / 256);
  }
  let want = 0;
  for (let i = 0; i < 8; i++) want = want * 2 + (bit(50 + i) ? 1 : 0);
  return sum === want ? ms : null;
}
