import { deflateSync } from 'node:zlib';

// Real image bytes, built in-process — the suite ships no binary fixtures and
// adds no imaging dependency (the API's own sharp stays the API's business).
// The PNGs are hand-assembled to the spec: signature + IHDR + one IDAT of
// filter-0 scanlines + IEND. That is all any decoder needs, and it keeps the
// fixtures deterministic down to the byte.

const CRC_TABLE = new Int32Array(256).map((_, n) => {
  let c = n;
  for (let k = 0; k < 8; k += 1) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
  return c;
});

function crc32(buf: Buffer): number {
  let c = ~0;
  for (const byte of buf) c = CRC_TABLE[(c ^ byte) & 0xff]! ^ (c >>> 8);
  return ~c >>> 0;
}

function chunk(type: string, data: Buffer): Buffer {
  const length = Buffer.alloc(4);
  length.writeUInt32BE(data.length);
  const body = Buffer.concat([Buffer.from(type, 'latin1'), data]);
  const crc = Buffer.alloc(4);
  crc.writeUInt32BE(crc32(body));
  return Buffer.concat([length, body, crc]);
}

function pngChunked(width: number, height: number, idat: Buffer): Buffer {
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(width, 0);
  ihdr.writeUInt32BE(height, 4);
  ihdr[8] = 8; // bit depth
  ihdr[9] = 2; // colour type: truecolour RGB
  return Buffer.concat([
    Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    chunk('IHDR', ihdr),
    chunk('IDAT', idat),
    chunk('IEND', Buffer.alloc(0)),
  ]);
}

/** A flat-colour PNG of the given size. */
export function pngBytes(width: number, height: number, colour: [number, number, number] = [58, 160, 255]): Buffer {
  const stride = width * 3;
  const raw = Buffer.alloc(height * (stride + 1));
  for (let y = 0; y < height; y += 1) {
    const row = raw.subarray(y * (stride + 1) + 1);
    for (let x = 0; x < width; x += 1) row.set(colour, x * 3); // filter byte stays 0
  }
  return pngChunked(width, height, deflateSync(raw));
}

/**
 * A PNG whose IHDR declares `width`×`height` but whose IDAT holds nonsense.
 * The pixel-count guard reads the header BEFORE decoding, so this is refused
 * as a bomb; if the order ever regressed it would be refused as undecodable —
 * the two refusals are how the test pins the ORDER, not just the outcome.
 */
export function oversizedPng(width: number, height: number): Buffer {
  return pngChunked(width, height, deflateSync(Buffer.from('not scanlines at all')));
}

// Two flat-colour baseline JPEGs (8×8), embedded literally because a JPEG
// encoder is not something this file should carry. Generated once with any
// encoder; their bytes never change.
export const jpegGreen: Buffer = Buffer.from(
  '/9j/2wBDAAYEBQYFBAYGBQYHBwYIChAKCgkJChQODwwQFxQYGBcUFhYaHSUfGhsjHBYWICwgIyYnKSopGR8tMC0oMCUoKSj/2wBDAQcHBwoIChMKChMoGhYaKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCj/wAARCAAIAAgDASIAAhEBAxEB/8QAFQABAQAAAAAAAAAAAAAAAAAAAAT/xAAUEAEAAAAAAAAAAAAAAAAAAAAA/8QAFQEBAQAAAAAAAAAAAAAAAAAABQf/xAAUEQEAAAAAAAAAAAAAAAAAAAAA/9oADAMBAAIRAxEAPwCQAQnL/9k=',
  'base64',
);

export const jpegRed: Buffer = Buffer.from(
  '/9j/2wBDAAYEBQYFBAYGBQYHBwYIChAKCgkJChQODwwQFxQYGBcUFhYaHSUfGhsjHBYWICwgIyYnKSopGR8tMC0oMCUoKSj/2wBDAQcHBwoIChMKChMoGhYaKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCj/wAARCAAIAAgDASIAAhEBAxEB/8QAFQABAQAAAAAAAAAAAAAAAAAAAAb/xAAUEAEAAAAAAAAAAAAAAAAAAAAA/8QAFQEBAQAAAAAAAAAAAAAAAAAABgf/xAAUEQEAAAAAAAAAAAAAAAAAAAAA/9oADAMBAAIRAxEAPwCQADlaf//Z',
  'base64',
);
