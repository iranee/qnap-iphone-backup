import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
import vm from 'node:vm';

const scriptUrl = new URL('../webui/js/qrcode.js', import.meta.url);
const sharedUrl = new URL('../../../../../shared/webui/js/qrcode.js', import.meta.url);
const source = fs.readFileSync(scriptUrl, 'utf8');

function load(withHook) {
  const window = withHook ? { __IPHONEBACKUP_QR_TEST__: true } : {};
  vm.runInContext(source, vm.createContext({ window, Uint8Array, Error, Math, String, Infinity }));
  return window;
}

const QR = load(false).IPhoneBackupQR;
const hooked = load(true).IPhoneBackupQR;

// ---------------------------------------------------------------------------
// Independent verification decoder. Nothing below reads a function or a table
// from the script under test: GF(256) uses shift-and-add multiplication, the
// block layout is written out in the ISO/IEC 18004 Table 9 form, the alignment
// centres and module counts come from closed formulas.
// ---------------------------------------------------------------------------

// Level M, per version: [EC codewords per block, [block count, data codewords per block], ...]
const BLOCKS_M = [null,
  [10, [1, 16]], [16, [1, 28]], [26, [1, 44]], [18, [2, 32]], [24, [2, 43]],
  [16, [4, 27]], [18, [4, 31]], [22, [2, 38], [2, 39]], [22, [3, 36], [2, 37]], [26, [4, 43], [1, 44]],
  [30, [1, 50], [4, 51]], [22, [6, 36], [2, 37]], [22, [8, 37], [1, 38]], [24, [4, 40], [5, 41]], [24, [5, 41], [5, 42]],
  [28, [7, 45], [3, 46]], [28, [10, 46], [1, 47]], [26, [9, 43], [4, 44]], [26, [3, 44], [11, 45]], [26, [3, 41], [13, 42]]];
// Byte-mode capacity at level M from the capacity table of the standard, versions 1-20
const BYTE_CAPACITY_M = [null, 14, 26, 42, 62, 84, 106, 122, 152, 180, 213, 251, 287, 331, 362, 412, 450, 504, 560, 624, 666];
const REMAINDER_BITS = [null, 0, 7, 7, 7, 7, 7, 0, 0, 0, 0, 0, 0, 0, 3, 3, 3, 3, 3, 3, 3];
const FORMAT_M = [0x5412, 0x5125, 0x5E7C, 0x5B4B, 0x45F9, 0x40CE, 0x4F97, 0x4AA0];
const VERSION_INFO = { 7: 0x07C94, 8: 0x085BC, 9: 0x09A99, 10: 0x0A4D3, 11: 0x0BBF6, 12: 0x0C762, 13: 0x0D847,
  14: 0x0E60D, 15: 0x0F928, 16: 0x10B78, 17: 0x1145D, 18: 0x12A17, 19: 0x13532, 20: 0x149A6 };
const MASKS = [
  (r, c) => (r + c) % 2 === 0,
  (r, c) => r % 2 === 0,
  (r, c) => c % 3 === 0,
  (r, c) => (r + c) % 3 === 0,
  (r, c) => (Math.floor(r / 2) + Math.floor(c / 3)) % 2 === 0,
  (r, c) => (r * c) % 2 + (r * c) % 3 === 0,
  (r, c) => ((r * c) % 2 + (r * c) % 3) % 2 === 0,
  (r, c) => ((r + c) % 2 + (r * c) % 3) % 2 === 0];

function gmul(a, b) {
  let product = 0;
  for (; b; b >>= 1) {
    if (b & 1) product ^= a;
    a <<= 1;
    if (a & 0x100) a ^= 0x11D;
  }
  return product;
}

function syndromes(block, count) {
  const out = [];
  for (let i = 0, alpha = 1; i < count; i++, alpha = gmul(alpha, 2)) {
    let value = 0;
    for (const codeword of block) value = gmul(value, alpha) ^ codeword;
    out.push(value);
  }
  return out;
}

function gf2Mod(value, generator) {
  const degree = 31 - Math.clz32(generator);
  for (let top = 31 - Math.clz32(value); top >= degree; top = 31 - Math.clz32(value)) value ^= generator << (top - degree);
  return value;
}

function alignmentCentres(version) {
  if (version === 1) return [];
  const count = Math.floor(version / 7) + 2;
  const step = Math.floor((version * 4 + count * 2 + 1) / (count * 2 - 2)) * 2;
  const out = [6];
  for (let i = count - 2, position = 4 * version + 10; i >= 0; i--, position -= step) out[i + 1] = position;
  return out;
}

function rawDataModules(version) {
  let modules = (16 * version + 128) * version + 64;
  if (version >= 2) {
    const count = Math.floor(version / 7) + 2;
    modules -= (25 * count - 10) * count - 55;
  }
  return version >= 7 ? modules - 36 : modules;
}

function functionMap(version) {
  const size = 17 + 4 * version;
  const map = Array.from({ length: size }, () => new Array(size).fill(false));
  const mark = (row, col, height, width) => {
    for (let r = row; r < row + height; r++) for (let c = col; c < col + width; c++) map[r][c] = true;
  };
  mark(0, 0, 9, 9);
  mark(0, size - 8, 9, 8);
  mark(size - 8, 0, 8, 9);
  mark(6, 0, 1, size);
  mark(0, 6, size, 1);
  const centres = alignmentCentres(version);
  for (const r of centres) for (const c of centres) {
    if ((r === 6 && c === 6) || (r === 6 && c === size - 7) || (r === size - 7 && c === 6)) continue;
    mark(r - 2, c - 2, 5, 5);
  }
  if (version >= 7) {
    mark(size - 11, 0, 3, 6);
    mark(0, size - 11, 6, 3);
  }
  return map;
}

function formatCells(size) {
  const first = [[8, 0], [8, 1], [8, 2], [8, 3], [8, 4], [8, 5], [8, 7], [8, 8], [7, 8], [5, 8], [4, 8], [3, 8], [2, 8], [1, 8], [0, 8]];
  const second = [];
  for (let k = 1; k <= 7; k++) second.push([size - k, 8]);
  for (let k = 8; k >= 1; k--) second.push([8, size - k]);
  return [first, second];
}

function readFormat(code) {
  const word = cells => cells.reduce((acc, [r, c]) => acc * 2 + code.modules[r * code.size + c], 0);
  return formatCells(code.size).map(word);
}

function readVersionInfo(code) {
  const { size, modules } = code;
  let bottomLeft = 0, topRight = 0;
  for (let i = 17; i >= 0; i--) {
    const a = size - 11 + i % 3, b = Math.floor(i / 3);
    bottomLeft = bottomLeft * 2 + modules[a * size + b];
    topRight = topRight * 2 + modules[b * size + a];
  }
  return [bottomLeft, topRight];
}

function decode(code) {
  const { size, modules } = code;
  assert.ok(modules instanceof Uint8Array, 'modules is a Uint8Array');
  assert.equal(modules.length, size * size);
  assert.ok(modules.every(v => v === 0 || v === 1), 'modules hold only 0/1');
  const version = (size - 17) / 4;
  assert.ok(Number.isInteger(version) && version >= 1 && version <= 20, 'size maps to a version 1-20');

  const [formatA, formatB] = readFormat(code);
  assert.equal(formatA, formatB, 'both format copies agree');
  const format = formatA ^ 0x5412;
  assert.equal(gf2Mod(format, 0x537), 0, 'format information is a valid BCH(15,5) codeword');
  const level = ['M', 'L', 'H', 'Q'][format >> 13];
  const mask = (format >> 10) & 7;

  if (version >= 7) {
    const [bottomLeft, topRight] = readVersionInfo(code);
    assert.equal(bottomLeft, topRight, 'both version copies agree');
    assert.equal(gf2Mod(bottomLeft, 0x1F25), 0, 'version information is a valid BCH(18,6) codeword');
    assert.equal(bottomLeft >> 12, version, 'version information matches the symbol size');
  }

  const fn = functionMap(version);
  const [ecLength, ...groups] = BLOCKS_M[version];
  const dataLengths = groups.flatMap(([count, length]) => new Array(count).fill(length));
  const totalCodewords = dataLengths.reduce((sum, length) => sum + length + ecLength, 0);
  assert.equal(totalCodewords, Math.floor(rawDataModules(version) / 8), 'block table agrees with the module-count formula');
  assert.equal(rawDataModules(version) % 8, REMAINDER_BITS[version]);

  const bits = [];
  for (let col = size - 1, upward = true; col > 0; col -= 2, upward = !upward) {
    if (col === 6) col--;
    for (let k = 0; k < size; k++) {
      const r = upward ? size - 1 - k : k;
      for (const c of [col, col - 1]) if (!fn[r][c]) bits.push(modules[r * size + c] ^ (MASKS[mask](r, c) ? 1 : 0));
    }
  }
  assert.equal(bits.length, rawDataModules(version), 'data region has the expected number of modules');
  assert.ok(bits.slice(totalCodewords * 8).every(bit => bit === 0), 'remainder bits are zero before masking');

  const codewords = [];
  for (let i = 0; i < totalCodewords; i++) codewords.push(parseInt(bits.slice(i * 8, i * 8 + 8).join(''), 2));

  const blocks = dataLengths.map(() => []);
  let next = 0;
  for (let i = 0; i < Math.max(...dataLengths); i++) dataLengths.forEach((length, b) => { if (i < length) blocks[b].push(codewords[next++]); });
  for (let i = 0; i < ecLength; i++) blocks.forEach(block => block.push(codewords[next++]));
  assert.equal(next, totalCodewords);
  blocks.forEach((block, b) => {
    assert.equal(block.length, dataLengths[b] + ecLength);
    assert.ok(syndromes(block, ecLength).every(value => value === 0), 'Reed-Solomon syndromes of block ' + b + ' are all zero');
  });

  const data = blocks.flatMap((block, b) => block.slice(0, dataLengths[b]));
  const stream = data.map(value => value.toString(2).padStart(8, '0')).join('');
  let position = 0;
  const take = length => { const value = parseInt(stream.slice(position, position + length), 2); position += length; return value; };
  assert.equal(take(4), 0b0100, 'mode indicator is byte mode');
  const length = take(version < 10 ? 8 : 16);
  assert.ok(position + length * 8 <= stream.length, 'character count fits the symbol');
  const bytes = new Uint8Array(length);
  for (let i = 0; i < length; i++) bytes[i] = take(8);
  const terminator = Math.min(4, stream.length - position);
  if (terminator) assert.equal(take(terminator), 0, 'terminator is zero');
  const alignment = (8 - position % 8) % 8;
  if (alignment) assert.equal(take(alignment), 0, 'bit padding is zero');
  for (let pad = 0xEC; position < stream.length; pad ^= 0xFD) assert.equal(take(8), pad, 'pad codewords alternate EC/11');

  return { version, level, mask, bytes, data, codewords, text: new TextDecoder('utf-8', { fatal: true }).decode(bytes) };
}

// Independent scorer for the four mask penalty rules; rows and columns are scanned as strings.
function penaltyScore(code) {
  const { size, modules } = code;
  const rows = [];
  for (let r = 0; r < size; r++) rows.push(Array.from(modules.subarray(r * size, (r + 1) * size)).join(''));
  const cols = [];
  for (let c = 0; c < size; c++) cols.push(rows.map(row => row[c]).join(''));
  let score = 0;
  for (const line of rows.concat(cols)) {
    for (const run of line.match(/0+|1+/g)) if (run.length >= 5) score += run.length - 2;
    const padded = '0000' + line + '0000';
    for (const pattern of ['00001011101', '10111010000']) {
      for (let at = padded.indexOf(pattern); at >= 0; at = padded.indexOf(pattern, at + 1)) score += 40;
    }
  }
  for (let r = 0; r + 1 < size; r++) for (let c = 0; c + 1 < size; c++) {
    if (rows[r][c] === rows[r][c + 1] && rows[r][c] === rows[r + 1][c] && rows[r][c] === rows[r + 1][c + 1]) score += 3;
  }
  const dark = modules.reduce((sum, value) => sum + value, 0);
  return score + Math.trunc(Math.abs(2 * dark - size * size) * 10 / (size * size)) * 10;
}

function randomAscii(length, seed) {
  let state = seed >>> 0;
  let out = '';
  for (let i = 0; i < length; i++) {
    state = (Math.imul(state, 1664525) + 1013904223) >>> 0;
    out += String.fromCharCode(0x20 + (state >>> 8) % 95);
  }
  return out;
}

const byteLength = text => new TextEncoder().encode(text).length;
const hex = bytes => Array.from(bytes, value => value.toString(16).toUpperCase().padStart(2, '0')).join(' ');
const bitString = (value, width) => value.toString(2).padStart(width, '0');

function roundTrip(text, expectedVersion) {
  const code = QR.encode(text);
  const decoded = decode(code);
  assert.equal(decoded.level, 'M');
  assert.equal(decoded.text, text);
  assert.deepEqual(Array.from(decoded.bytes), Array.from(new TextEncoder().encode(text)));
  if (expectedVersion) assert.equal(decoded.version, expectedVersion);
  return decoded;
}

// ---------------------------------------------------------------------------

test('both web UI copies are byte-identical and keep the conservative script style', { skip: !fs.existsSync(sharedUrl) && 'shared web UI copy is not present' }, () => {
  assert.ok(fs.readFileSync(scriptUrl).equals(fs.readFileSync(sharedUrl)));
  assert.ok(!source.includes('\r'), 'LF line endings');
  assert.match(source, /^\(function \(\) \{\n {2}'use strict';\n/);
  assert.doesNotMatch(source, /=>|\b(?:let|const|class|import|export|async|await)\b|\?\.|\?\?|`|\.\.\./);
});

test('the script puts exactly one object on window and hides its internals without the test hook', () => {
  const plain = load(false);
  assert.deepEqual(Object.keys(plain), ['IPhoneBackupQR']);
  assert.deepEqual(Object.keys(plain.IPhoneBackupQR).sort(), ['encode', 'svg']);
  assert.deepEqual(Object.keys(QR.encode('a')).sort(), ['modules', 'size']);
  assert.deepEqual(Object.keys(load(true).IPhoneBackupQR).sort(), ['_test', 'encode', 'svg']);
});

test('the verification tables agree with each other for versions 1-20', () => {
  for (let version = 1; version <= 20; version++) {
    const [ecLength, ...groups] = BLOCKS_M[version];
    const blocks = groups.reduce((sum, [count]) => sum + count, 0);
    const data = groups.reduce((sum, [count, length]) => sum + count * length, 0);
    assert.equal(data + blocks * ecLength, Math.floor(rawDataModules(version) / 8), 'total codewords, version ' + version);
    assert.equal(Math.floor((data * 8 - 4 - (version < 10 ? 8 : 16)) / 8), BYTE_CAPACITY_M[version], 'byte capacity, version ' + version);
    const fn = functionMap(version);
    assert.equal(fn.flat().filter(reserved => !reserved).length, rawDataModules(version), 'data modules, version ' + version);
  }
  assert.deepEqual(alignmentCentres(2), [6, 18]);
  assert.deepEqual(alignmentCentres(7), [6, 22, 38]);
  assert.deepEqual(alignmentCentres(14), [6, 26, 46, 66]);
  assert.deepEqual(alignmentCentres(20), [6, 34, 62, 90]);
  for (const word of FORMAT_M) assert.equal(gf2Mod(word ^ 0x5412, 0x537), 0);
  for (const version of Object.keys(VERSION_INFO)) {
    assert.equal(gf2Mod(VERSION_INFO[version], 0x1F25), 0);
    assert.equal(VERSION_INFO[version] >> 12, Number(version));
  }
});

test('Reed-Solomon matches the ISO/IEC 18004 Annex I vector ("01234567", version 1-M)', () => {
  const data = [0x10, 0x20, 0x0C, 0x56, 0x61, 0x80, 0xEC, 0x11, 0xEC, 0x11, 0xEC, 0x11, 0xEC, 0x11, 0xEC, 0x11];
  const expected = 'A5 24 D4 C1 ED 36 C7 87 2C 55';
  assert.equal(hex(hooked._test.rs(data, 10)), expected);
  assert.equal(hex(hooked._test.rs(Uint8Array.from(data), 10)), expected);
  const reference = data.concat(expected.split(' ').map(value => parseInt(value, 16)));
  assert.ok(syndromes(reference, 10).every(value => value === 0), 'the verification syndromes accept the reference block');
  reference[3] ^= 0x40;
  assert.ok(syndromes(reference, 10).some(value => value !== 0), 'and reject a damaged block');
});

test('Reed-Solomon output has zero syndromes for every EC length used at level M', () => {
  for (const ecLength of [10, 16, 18, 22, 24, 26, 28, 30]) {
    const data = Array.from(randomAscii(51, ecLength), char => char.charCodeAt(0) ^ 0x80);
    const ec = Array.from(hooked._test.rs(data, ecLength));
    assert.equal(ec.length, ecLength);
    assert.ok(syndromes(data.concat(ec), ecLength).every(value => value === 0), 'EC length ' + ecLength);
  }
});

test('format information matches the fixed values of the standard', () => {
  assert.equal(bitString(hooked._test.formatBits(0), 15), '101010000010010');
  assert.equal(bitString(hooked._test.formatBits(5), 15), '100000011001110');
  for (let mask = 0; mask < 8; mask++) {
    assert.equal(hooked._test.formatBits(mask), FORMAT_M[mask], 'mask ' + mask);
    const code = hooked._test.build('http://192.168.1.50:18787/', mask);
    assert.deepEqual(readFormat(code), [FORMAT_M[mask], FORMAT_M[mask]], 'both copies in the symbol, mask ' + mask);
  }
  assert.deepEqual(readFormat(hooked._test.build('A', 0)).map(word => bitString(word, 15)), ['101010000010010', '101010000010010']);
  assert.deepEqual(readFormat(hooked._test.build('A', 5)).map(word => bitString(word, 15)), ['100000011001110', '100000011001110']);
});

test('version information matches the fixed values of the standard', () => {
  assert.equal(bitString(hooked._test.versionBits(7), 18), '000111110010010100');
  for (let version = 7; version <= 20; version++) {
    assert.equal(hooked._test.versionBits(version), VERSION_INFO[version], 'version ' + version);
    const code = QR.encode(randomAscii(BYTE_CAPACITY_M[version], version));
    assert.equal(code.size, 17 + 4 * version);
    assert.deepEqual(readVersionInfo(code), [VERSION_INFO[version], VERSION_INFO[version]], 'both copies in the symbol, version ' + version);
  }
  assert.deepEqual(readVersionInfo(QR.encode(randomAscii(122, 1))).map(word => bitString(word, 18)), ['000111110010010100', '000111110010010100']);
});

const chineseUrl = 'https://nas.example.com:18787/#设备/我的 iPhone 备份';
const roundTripCases = [
  ['1 byte', 'a', 1],
  ['empty string', '', 1],
  ['14 bytes exactly fill version 1', 'http://a.bc/de', 1],
  ['15 bytes move up to version 2', 'http://a.bc/def', 2],
  ['LAN address', 'http://192.168.1.50:18787/', 2],
  ['address with a fragment', 'https://nas.example.com:18787/#devs', 3],
  ['address with Chinese text', chineseUrl, 4],
  ['emoji outside the BMP', 'https://nas.example.com/#\u{1F4F1}备份', 0],
  ['100 random ASCII bytes', randomAscii(100, 100), 6],
  ['200 random ASCII bytes', randomAscii(200, 200), 10],
  ['300 random ASCII bytes', randomAscii(300, 300), 13],
  ['600 random ASCII bytes', randomAscii(600, 600), 19]
];
for (const [name, text, version] of roundTripCases) {
  test('independent decode round trip: ' + name, () => {
    const decoded = roundTrip(text, version);
    assert.equal(decoded.bytes.length, byteLength(text));
  });
}

test('round trip case lengths are what their names say', () => {
  assert.equal(byteLength('http://a.bc/de'), 14);
  assert.equal(byteLength('http://a.bc/def'), 15);
  assert.equal(byteLength('http://192.168.1.50:18787/'), 26);
  assert.ok(byteLength(chineseUrl) > chineseUrl.length);
  for (const length of [100, 200, 300, 600]) assert.equal(byteLength(randomAscii(length, length)), length);
});

test('every version 1-20 decodes at its exact capacity and one byte past the previous capacity', () => {
  const seen = new Set();
  for (let version = 1; version <= 20; version++) {
    const full = roundTrip(randomAscii(BYTE_CAPACITY_M[version], 7000 + version), version);
    assert.equal(full.data.length * 8 - 4 - (version < 10 ? 8 : 16) - full.bytes.length * 8 < 8, true);
    seen.add(full.version);
    if (version > 1) roundTrip(randomAscii(BYTE_CAPACITY_M[version - 1] + 1, 8000 + version), version);
  }
  assert.equal(seen.size, 20);
});

test('all eight masks decode on every version 1-20', () => {
  for (let version = 1; version <= 20; version++) {
    const text = randomAscii(BYTE_CAPACITY_M[version] - (version % 5), 9000 + version);
    const unmasked = new Set();
    for (let mask = 0; mask < 8; mask++) {
      const built = hooked._test.build(text, mask);
      assert.equal(built.version, version);
      assert.equal(built.mask, mask);
      const decoded = decode(built);
      assert.equal(decoded.mask, mask);
      assert.equal(decoded.level, 'M');
      assert.equal(decoded.text, text);
      unmasked.add(decoded.codewords.join(','));
    }
    assert.equal(unmasked.size, 1, 'every mask carries the same codeword sequence, version ' + version);
  }
});

test('the chosen mask has the lowest penalty under an independent scorer', () => {
  const texts = ['a', 'http://192.168.1.50:18787/', chineseUrl, randomAscii(100, 1), randomAscii(200, 2), randomAscii(300, 3), randomAscii(600, 4)];
  for (let i = 0; i < 24; i++) texts.push(randomAscii(1 + i * 9, 500 + i));
  const chosen = new Set();
  for (const text of texts) {
    const scores = [];
    for (let mask = 0; mask < 8; mask++) scores.push(penaltyScore(hooked._test.build(text, mask)));
    const code = QR.encode(text);
    const mask = decode(code).mask;
    assert.equal(mask, scores.indexOf(Math.min(...scores)), 'first mask with the minimum score, scores ' + scores.join(','));
    assert.equal(penaltyScore(code), scores[mask]);
    assert.deepEqual(Array.from(code.modules), Array.from(hooked._test.build(text, mask).modules));
    chosen.add(mask);
  }
  assert.ok(chosen.size >= 4, 'the selection is not stuck on one mask: ' + Array.from(chosen).join(','));
});

test('the penalty scorer itself follows the four rules on hand-made patterns', () => {
  const make = rows => ({ size: rows.length, modules: Uint8Array.from(rows.join(''), char => Number(char)) });
  const checker = ['10101', '01010', '10101', '01010', '10101'];
  assert.equal(penaltyScore(make(checker)), 0);
  assert.equal(penaltyScore(make(['11111', '01010', '10101', '01010', '10101'])), 3 + 20, 'run of five, 60% dark');
  assert.equal(penaltyScore(make(['11101', '11010', '10101', '01010', '10101'])), 3 + 20, 'one 2x2 block, 60% dark');
  const tail = ['0101010', '1010101', '0101010', '1010101', '0101010', '1010101'];
  assert.equal(penaltyScore(make(['1111111'].concat(tail))), 5 + 10, 'run of seven, 57% dark');
  assert.equal(penaltyScore(make(['1011101'].concat(tail))), 80, 'finder-like run with light on both sides');
});

test('structure: size, finder patterns, separators, timing, alignment and the dark module', () => {
  const finder = ['1111111', '1000001', '1011101', '1011101', '1011101', '1000001', '1111111'];
  for (const version of [1, 2, 6, 7, 13, 14, 20]) {
    const code = QR.encode(randomAscii(BYTE_CAPACITY_M[version], 300 + version));
    const size = code.size;
    const at = (r, c) => code.modules[r * size + c];
    assert.equal(size, 17 + 4 * version);
    assert.equal(code.modules.length, size * size);
    for (const [row, col] of [[0, 0], [0, size - 7], [size - 7, 0]]) {
      for (let r = 0; r < 7; r++) for (let c = 0; c < 7; c++) assert.equal(at(row + r, col + c), Number(finder[r][c]), 'finder at ' + row + ',' + col);
    }
    for (let i = 0; i < 8; i++) {
      for (const [r, c] of [[7, i], [i, 7], [7, size - 1 - i], [i, size - 8], [size - 8, i], [size - 1 - i, 7]]) assert.equal(at(r, c), 0, 'separator at ' + r + ',' + c);
    }
    for (let i = 8; i <= size - 9; i++) {
      assert.equal(at(6, i), (i + 1) % 2, 'horizontal timing at ' + i);
      assert.equal(at(i, 6), (i + 1) % 2, 'vertical timing at ' + i);
    }
    assert.equal(at(4 * version + 9, 8), 1, 'dark module');
    assert.equal(at(size - 8, 8), 1, 'dark module sits right of the lower-left separator');
    const centres = alignmentCentres(version);
    let patterns = 0;
    for (const r of centres) for (const c of centres) {
      if ((r === 6 && c === 6) || (r === 6 && c === size - 7) || (r === size - 7 && c === 6)) continue;
      patterns++;
      for (let dr = -2; dr <= 2; dr++) for (let dc = -2; dc <= 2; dc++) {
        assert.equal(at(r + dr, c + dc), Math.max(Math.abs(dr), Math.abs(dc)) === 1 ? 0 : 1, 'alignment at ' + r + ',' + c);
      }
    }
    assert.equal(patterns, version === 1 ? 0 : centres.length * centres.length - 3);
  }
});

test('the verification decoder rejects damaged symbols', () => {
  const code = QR.encode('http://192.168.1.50:18787/');
  const flip = (r, c) => { const modules = Uint8Array.from(code.modules); modules[r * code.size + c] ^= 1; return { size: code.size, modules }; };
  assert.throws(() => decode(flip(code.size - 1, code.size - 1)), /syndromes/);
  assert.throws(() => decode(flip(12, 15)), /syndromes/);
  assert.throws(() => decode(flip(8, 2)), /format/);
  const big = QR.encode(randomAscii(130, 5));
  const modules = Uint8Array.from(big.modules);
  modules[2 * big.size + big.size - 10] ^= 1;
  assert.throws(() => decode({ size: big.size, modules }), /version/);
});

test('UTF-8 conversion handles surrogate pairs and replaces lone surrogates', () => {
  assert.deepEqual(Array.from(decode(QR.encode('\u{1F4F1}')).bytes), [0xF0, 0x9F, 0x93, 0xB1]);
  assert.deepEqual(Array.from(decode(QR.encode('é€')).bytes), [0xC3, 0xA9, 0xE2, 0x82, 0xAC]);
  assert.deepEqual(Array.from(decode(QR.encode('a\uD800b')).bytes), [0x61, 0xEF, 0xBF, 0xBD, 0x62]);
  assert.deepEqual(Array.from(decode(QR.encode('\uDC00')).bytes), [0xEF, 0xBF, 0xBD]);
});

test('input that does not fit version 20-M throws an Error', () => {
  assert.equal(roundTrip(randomAscii(666, 666), 20).bytes.length, 666);
  assert.equal(roundTrip('中'.repeat(222), 20).bytes.length, 666);
  assert.throws(() => QR.encode(randomAscii(667, 667)), Error);
  assert.throws(() => QR.encode('中'.repeat(223)), Error);
  assert.throws(() => QR.encode(randomAscii(5000, 1)), Error);
  assert.throws(() => QR.svg(randomAscii(667, 667), 'x'), Error);
});

test('encoding is deterministic', () => {
  const a = QR.encode(chineseUrl), b = QR.encode(chineseUrl);
  assert.deepEqual(Array.from(a.modules), Array.from(b.modules));
  assert.notEqual(a.modules, b.modules);
});

test('svg() draws the same modules with a 4-module quiet zone, black on white, one path, escaped label', () => {
  const text = 'https://nas.example.com:18787/#devs';
  const code = QR.encode(text);
  const svg = QR.svg(text, 'Scan <this> & "that" \'now\'');
  const side = code.size + 8;
  assert.match(svg, /^<svg xmlns="http:\/\/www\.w3\.org\/2000\/svg" [^>]*>.*<\/svg>$/);
  assert.equal(/viewBox="([^"]*)"/.exec(svg)[1], '0 0 ' + side + ' ' + side);
  assert.ok(svg.includes(' role="img"'));
  assert.equal(/aria-label="([^"]*)"/.exec(svg)[1], 'Scan &lt;this&gt; &amp; &quot;that&quot; &#39;now&#39;');
  assert.equal(svg.split('<path').length - 1, 1, 'one path');
  assert.equal(svg.split('<svg').length - 1, 1);
  assert.ok(svg.includes('<rect width="' + side + '" height="' + side + '" fill="#fff"/>'));
  assert.deepEqual(svg.match(/fill="[^"]*"/g), ['fill="#fff"', 'fill="#000"']);
  assert.doesNotMatch(svg, /currentColor|var\(|style=|class=/);
  assert.ok(!svg.includes('\n'));

  const d = /<path fill="#000" d="([^"]*)"\/>/.exec(svg)[1];
  const drawn = new Uint8Array(code.size * code.size);
  let consumed = 0;
  for (const match of d.matchAll(/M(\d+) (\d+)h(\d+)v1h-(\d+)z/g)) {
    consumed += match[0].length;
    const [x, y, width, back] = match.slice(1).map(Number);
    assert.equal(width, back);
    assert.ok(x >= 4 && y >= 4 && x + width <= code.size + 4 && y < code.size + 4, 'path stays out of the quiet zone');
    for (let i = 0; i < width; i++) {
      assert.equal(drawn[(y - 4) * code.size + x - 4 + i], 0, 'runs do not overlap');
      drawn[(y - 4) * code.size + x - 4 + i] = 1;
    }
  }
  assert.equal(consumed, d.length, 'the path contains only horizontal runs');
  assert.deepEqual(Array.from(drawn), Array.from(code.modules));
  assert.equal(decode({ size: code.size, modules: drawn }).text, text);

  assert.equal(/aria-label="([^"]*)"/.exec(QR.svg('a'))[1], '');
  assert.equal(/viewBox="([^"]*)"/.exec(QR.svg('a', 'x'))[1], '0 0 29 29');
});
