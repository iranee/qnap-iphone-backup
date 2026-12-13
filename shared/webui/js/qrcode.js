(function () {
  'use strict';

  var MAX_VERSION = 20;
  // 纠错级别 M：每块纠错码字数、分块数、总码字数，下标 = 版本号 - 1（ISO/IEC 18004 表 9）
  var EC_PER_BLOCK = [10, 16, 26, 18, 24, 16, 18, 22, 22, 26, 30, 22, 22, 24, 24, 28, 28, 26, 26, 26];
  var BLOCK_COUNT = [1, 1, 1, 2, 2, 4, 4, 4, 5, 5, 5, 8, 9, 9, 10, 10, 11, 13, 14, 16];
  var TOTAL_CODEWORDS = [26, 44, 70, 100, 134, 172, 196, 242, 292, 346, 404, 466, 532, 581, 655, 733, 815, 901, 991, 1085];
  // 对齐图形中心坐标，下标 = 版本号 - 1（ISO/IEC 18004 附录 E）
  var ALIGNMENT = [
    [], [6, 18], [6, 22], [6, 26], [6, 30], [6, 34],
    [6, 22, 38], [6, 24, 42], [6, 26, 46], [6, 28, 50], [6, 30, 54], [6, 32, 58], [6, 34, 62],
    [6, 26, 46, 66], [6, 26, 48, 70], [6, 26, 50, 74], [6, 30, 54, 78], [6, 30, 56, 82], [6, 30, 58, 86], [6, 34, 62, 90]
  ];

  var GF_EXP = new Uint8Array(510);
  var GF_LOG = new Uint8Array(256);

  (function () {
    var value = 1;
    var i;
    for (i = 0; i < 255; i++) {
      GF_EXP[i] = value;
      GF_EXP[i + 255] = value;
      GF_LOG[value] = i;
      value <<= 1;
      if (value & 0x100) value ^= 0x11D;
    }
  })();

  function gfMul(a, b) {
    return a === 0 || b === 0 ? 0 : GF_EXP[GF_LOG[a] + GF_LOG[b]];
  }

  // 生成多项式 (x - α^0)(x - α^1)…(x - α^(degree-1))，省略最高次项系数 1，高次在前
  function rsDivisor(degree) {
    var result = new Uint8Array(degree);
    var root = 1;
    var i;
    var j;
    result[degree - 1] = 1;
    for (i = 0; i < degree; i++) {
      for (j = 0; j < degree; j++) {
        result[j] = gfMul(result[j], root);
        if (j + 1 < degree) result[j] ^= result[j + 1];
      }
      root = gfMul(root, 2);
    }
    return result;
  }

  function rsRemainder(data, divisor) {
    var degree = divisor.length;
    var result = new Uint8Array(degree);
    var factor;
    var i;
    var j;
    for (i = 0; i < data.length; i++) {
      factor = data[i] ^ result[0];
      for (j = 0; j + 1 < degree; j++) result[j] = result[j + 1];
      result[degree - 1] = 0;
      for (j = 0; j < degree; j++) result[j] ^= gfMul(divisor[j], factor);
    }
    return result;
  }

  function utf8Bytes(text) {
    var out = [];
    var code;
    var next;
    var i;
    for (i = 0; i < text.length; i++) {
      code = text.charCodeAt(i);
      if (code >= 0xD800 && code <= 0xDBFF && i + 1 < text.length) {
        next = text.charCodeAt(i + 1);
        if (next >= 0xDC00 && next <= 0xDFFF) {
          code = 0x10000 + ((code - 0xD800) << 10) + (next - 0xDC00);
          i++;
        }
      }
      if (code >= 0xD800 && code <= 0xDFFF) code = 0xFFFD;
      if (code < 0x80) {
        out.push(code);
      } else if (code < 0x800) {
        out.push(0xC0 | (code >> 6), 0x80 | (code & 0x3F));
      } else if (code < 0x10000) {
        out.push(0xE0 | (code >> 12), 0x80 | ((code >> 6) & 0x3F), 0x80 | (code & 0x3F));
      } else {
        out.push(0xF0 | (code >> 18), 0x80 | ((code >> 12) & 0x3F), 0x80 | ((code >> 6) & 0x3F), 0x80 | (code & 0x3F));
      }
    }
    return out;
  }

  function dataCodewordCount(version) {
    return TOTAL_CODEWORDS[version - 1] - EC_PER_BLOCK[version - 1] * BLOCK_COUNT[version - 1];
  }

  function countBits(version) {
    return version < 10 ? 8 : 16;
  }

  function pickVersion(byteLength) {
    var version;
    for (version = 1; version <= MAX_VERSION; version++) {
      if (4 + countBits(version) + byteLength * 8 <= dataCodewordCount(version) * 8) return version;
    }
    throw new Error('QR code payload too long: ' + byteLength + ' bytes');
  }

  function dataCodewords(bytes, version) {
    var capacity = dataCodewordCount(version);
    var out = new Uint8Array(capacity);
    var bitLength = 0;
    var pad = 0xEC;
    var i;

    function put(value, length) {
      var k;
      for (k = length - 1; k >= 0; k--) {
        if ((value >>> k) & 1) out[bitLength >>> 3] |= 0x80 >>> (bitLength & 7);
        bitLength++;
      }
    }

    put(4, 4);
    put(bytes.length, countBits(version));
    for (i = 0; i < bytes.length; i++) put(bytes[i], 8);
    put(0, Math.min(4, capacity * 8 - bitLength));
    for (i = (bitLength + 7) >>> 3; i < capacity; i++) {
      out[i] = pad;
      pad ^= 0xFD;
    }
    return out;
  }

  function interleavedCodewords(data, version) {
    var blocks = BLOCK_COUNT[version - 1];
    var ecLength = EC_PER_BLOCK[version - 1];
    var total = TOTAL_CODEWORDS[version - 1];
    var shortLength = Math.floor(total / blocks) - ecLength;
    var shortCount = blocks - total % blocks;
    var divisor = rsDivisor(ecLength);
    var dataBlocks = [];
    var ecBlocks = [];
    var out = new Uint8Array(total);
    var offset = 0;
    var position = 0;
    var length;
    var b;
    var i;
    for (b = 0; b < blocks; b++) {
      length = shortLength + (b < shortCount ? 0 : 1);
      dataBlocks.push(data.subarray(offset, offset + length));
      ecBlocks.push(rsRemainder(dataBlocks[b], divisor));
      offset += length;
    }
    for (i = 0; i <= shortLength; i++) {
      for (b = 0; b < blocks; b++) {
        if (i < dataBlocks[b].length) out[position++] = dataBlocks[b][i];
      }
    }
    for (i = 0; i < ecLength; i++) {
      for (b = 0; b < blocks; b++) out[position++] = ecBlocks[b][i];
    }
    return out;
  }

  // BCH(15,5)，生成多项式 0x537，结果再异或 0x5412；纠错级别 M 的两位指示符为 00
  function formatBits(mask) {
    var remainder = mask;
    var i;
    for (i = 0; i < 10; i++) remainder = (remainder << 1) ^ ((remainder >>> 9) * 0x537);
    return ((mask << 10) | remainder) ^ 0x5412;
  }

  // BCH(18,6)，生成多项式 0x1F25
  function versionBits(version) {
    var remainder = version;
    var i;
    for (i = 0; i < 12; i++) remainder = (remainder << 1) ^ ((remainder >>> 11) * 0x1F25);
    return (version << 12) | remainder;
  }

  function setFunction(matrix, x, y, dark) {
    var index = y * matrix.size + x;
    matrix.modules[index] = dark ? 1 : 0;
    matrix.reserved[index] = 1;
  }

  function drawFinder(matrix, cx, cy) {
    var dx;
    var dy;
    var x;
    var y;
    var distance;
    for (dy = -4; dy <= 4; dy++) {
      for (dx = -4; dx <= 4; dx++) {
        x = cx + dx;
        y = cy + dy;
        if (x < 0 || y < 0 || x >= matrix.size || y >= matrix.size) continue;
        distance = Math.max(Math.abs(dx), Math.abs(dy));
        setFunction(matrix, x, y, distance !== 2 && distance !== 4);
      }
    }
  }

  function drawAlignment(matrix, cx, cy) {
    var dx;
    var dy;
    for (dy = -2; dy <= 2; dy++) {
      for (dx = -2; dx <= 2; dx++) {
        setFunction(matrix, cx + dx, cy + dy, Math.max(Math.abs(dx), Math.abs(dy)) !== 1);
      }
    }
  }

  function drawFormat(matrix, mask) {
    var bits = formatBits(mask);
    var size = matrix.size;
    var i;

    function bit(k) {
      return (bits >>> k) & 1;
    }

    for (i = 0; i <= 5; i++) setFunction(matrix, 8, i, bit(i));
    setFunction(matrix, 8, 7, bit(6));
    setFunction(matrix, 8, 8, bit(7));
    setFunction(matrix, 7, 8, bit(8));
    for (i = 9; i < 15; i++) setFunction(matrix, 14 - i, 8, bit(i));
    for (i = 0; i < 8; i++) setFunction(matrix, size - 1 - i, 8, bit(i));
    for (i = 8; i < 15; i++) setFunction(matrix, 8, size - 15 + i, bit(i));
    setFunction(matrix, 8, size - 8, 1);
  }

  function drawFunctionPatterns(matrix, version) {
    var size = matrix.size;
    var centres = ALIGNMENT[version - 1];
    var last = centres.length - 1;
    var bits;
    var dark;
    var a;
    var b;
    var i;
    var j;
    for (i = 0; i < size; i++) {
      setFunction(matrix, 6, i, i % 2 === 0);
      setFunction(matrix, i, 6, i % 2 === 0);
    }
    drawFinder(matrix, 3, 3);
    drawFinder(matrix, size - 4, 3);
    drawFinder(matrix, 3, size - 4);
    for (i = 0; i <= last; i++) {
      for (j = 0; j <= last; j++) {
        if ((i === 0 && j === 0) || (i === 0 && j === last) || (i === last && j === 0)) continue;
        drawAlignment(matrix, centres[i], centres[j]);
      }
    }
    drawFormat(matrix, 0);
    if (version >= 7) {
      bits = versionBits(version);
      for (i = 0; i < 18; i++) {
        dark = (bits >>> i) & 1;
        a = size - 11 + i % 3;
        b = Math.floor(i / 3);
        setFunction(matrix, a, b, dark);
        setFunction(matrix, b, a, dark);
      }
    }
  }

  function placeCodewords(matrix, codewords) {
    var size = matrix.size;
    var bitCount = codewords.length * 8;
    var bitIndex = 0;
    var right;
    var vertical;
    var upward;
    var x;
    var y;
    var j;
    for (right = size - 1; right >= 1; right -= 2) {
      if (right === 6) right = 5;
      upward = ((right + 1) & 2) === 0;
      for (vertical = 0; vertical < size; vertical++) {
        y = upward ? size - 1 - vertical : vertical;
        for (j = 0; j < 2; j++) {
          x = right - j;
          if (matrix.reserved[y * size + x] || bitIndex >= bitCount) continue;
          matrix.modules[y * size + x] = (codewords[bitIndex >>> 3] >>> (7 - (bitIndex & 7))) & 1;
          bitIndex++;
        }
      }
    }
  }

  function maskBit(mask, x, y) {
    switch (mask) {
      case 0: return (x + y) % 2 === 0;
      case 1: return y % 2 === 0;
      case 2: return x % 3 === 0;
      case 3: return (x + y) % 3 === 0;
      case 4: return (Math.floor(y / 2) + Math.floor(x / 3)) % 2 === 0;
      case 5: return (x * y) % 2 + (x * y) % 3 === 0;
      case 6: return ((x * y) % 2 + (x * y) % 3) % 2 === 0;
      default: return ((x + y) % 2 + (x * y) % 3) % 2 === 0;
    }
  }

  function applyMask(matrix, mask) {
    var size = matrix.size;
    var x;
    var y;
    for (y = 0; y < size; y++) {
      for (x = 0; x < size; x++) {
        if (!matrix.reserved[y * size + x] && maskBit(mask, x, y)) matrix.modules[y * size + x] ^= 1;
      }
    }
  }

  // line 两端各带 4 个浅色模块（静区）；规则一：同色连续 5 个起 3 分每多 1 个加 1 分；规则三：1:1:3:1:1 且任一侧有 4 个浅色模块记 40 分
  function linePenalty(line, size) {
    var score = 0;
    var run = 0;
    var colour = -1;
    var i;
    for (i = 4; i < size + 4; i++) {
      if (line[i] === colour) {
        run++;
        if (run === 5) score += 3;
        else if (run > 5) score++;
      } else {
        colour = line[i];
        run = 1;
      }
    }
    for (i = 4; i + 7 <= size + 4; i++) {
      if (line[i] && !line[i + 1] && line[i + 2] && line[i + 3] && line[i + 4] && !line[i + 5] && line[i + 6]) {
        if (!(line[i - 4] || line[i - 3] || line[i - 2] || line[i - 1])) score += 40;
        if (!(line[i + 7] || line[i + 8] || line[i + 9] || line[i + 10])) score += 40;
      }
    }
    return score;
  }

  function penalty(matrix) {
    var size = matrix.size;
    var modules = matrix.modules;
    var line = new Uint8Array(size + 8);
    var score = 0;
    var dark = 0;
    var colour;
    var index;
    var a;
    var b;
    for (a = 0; a < size; a++) {
      for (b = 0; b < size; b++) line[b + 4] = modules[a * size + b];
      score += linePenalty(line, size);
      for (b = 0; b < size; b++) line[b + 4] = modules[b * size + a];
      score += linePenalty(line, size);
    }
    for (a = 0; a < size; a++) {
      for (b = 0; b < size; b++) {
        index = a * size + b;
        colour = modules[index];
        dark += colour;
        if (a + 1 < size && b + 1 < size && colour === modules[index + 1] && colour === modules[index + size] && colour === modules[index + size + 1]) score += 3;
      }
    }
    // 规则四：深色占比每偏离 50% 满 5 个百分点记 10 分
    return score + Math.floor(Math.abs(dark * 20 - size * size * 10) / (size * size)) * 10;
  }

  function build(text, forcedMask) {
    var bytes = utf8Bytes(String(text));
    var version = pickVersion(bytes.length);
    var size = 17 + 4 * version;
    var matrix = { size: size, modules: new Uint8Array(size * size), reserved: new Uint8Array(size * size) };
    var best = -1;
    var bestScore = Infinity;
    var score;
    var mask;
    drawFunctionPatterns(matrix, version);
    placeCodewords(matrix, interleavedCodewords(dataCodewords(bytes, version), version));
    if (forcedMask >= 0 && forcedMask <= 7) {
      best = forcedMask;
    } else {
      for (mask = 0; mask < 8; mask++) {
        applyMask(matrix, mask);
        drawFormat(matrix, mask);
        score = penalty(matrix);
        if (score < bestScore) {
          bestScore = score;
          best = mask;
        }
        applyMask(matrix, mask);
      }
    }
    applyMask(matrix, best);
    drawFormat(matrix, best);
    return { size: size, modules: matrix.modules, version: version, mask: best };
  }

  function encode(text) {
    var result = build(text, -1);
    return { size: result.size, modules: result.modules };
  }

  function escapeXml(value) {
    return String(value)
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;')
      .replace(/'/g, '&#39;');
  }

  function svg(text, label) {
    var code = encode(text);
    var size = code.size;
    var side = size + 8;
    var path = '';
    var start;
    var x;
    var y;
    for (y = 0; y < size; y++) {
      for (x = 0; x < size; x++) {
        if (!code.modules[y * size + x]) continue;
        start = x;
        while (x + 1 < size && code.modules[y * size + x + 1]) x++;
        path += 'M' + (start + 4) + ' ' + (y + 4) + 'h' + (x - start + 1) + 'v1h-' + (x - start + 1) + 'z';
      }
    }
    return '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ' + side + ' ' + side + '" role="img" aria-label="' +
      escapeXml(label === undefined || label === null ? '' : label) + '" shape-rendering="crispEdges">' +
      '<rect width="' + side + '" height="' + side + '" fill="#fff"/>' +
      '<path fill="#000" d="' + path + '"/></svg>';
  }

  var api = { encode: encode, svg: svg };

  if (window.__IPHONEBACKUP_QR_TEST__ === true) {
    api._test = {
      rs: function (data, ecLength) {
        return rsRemainder(data, rsDivisor(ecLength));
      },
      formatBits: formatBits,
      versionBits: versionBits,
      build: build
    };
  }

  window.IPhoneBackupQR = api;
})();
