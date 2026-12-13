// Works out the factory finish of a device's enclosure. DeviceColor describes
// the front glass, so it is not consulted.

// Enclosure codes read from real devices over paired Wi-Fi, by product type.
const OBSERVED_ENCLOSURE_CODES = {
  'iPhone15,3': {'3': 'Gold'}, // Gold iPhone 14 Pro Max, retail SKU MQ893
  'iPhone19,7': {'6': 'Burgundy'}, // Burgundy iPhone 18 Pro Max, retail SKU MJYD4
};

const HEX_COLOR = /^#[0-9a-f]{6}$/i;
const SALES_MODEL = /^([a-z0-9]{5})(?:[a-z]{1,3}\/a)?$/i;

const text = value => (typeof value === 'string' ? value.trim() : '');

function normalizeFinishName(name) {
  const plain = name.toLowerCase().replace('(product)', '').replace('grey', 'gray');
  return plain.replace(/[^a-z0-9]/g, '');
}

function mix(hex, toward, amount) {
  let mixed = '#';
  for (let at = 1; at < 7; at += 2) {
    const channel = Number.parseInt(hex.slice(at, at + 2), 16);
    mixed += Math.round(channel + (toward - channel) * amount).toString(16).padStart(2, '0');
  }
  return mixed;
}

function reportedSwatch(swatches, enclosure, reportedHex) {
  if (reportedHex) return swatches.find(([, hex]) => hex === reportedHex);
  const wanted = normalizeFinishName(enclosure);
  return swatches.find(([name]) => normalizeFinishName(name) === wanted);
}

function soldFinish(product, modelNumber) {
  const sku = SALES_MODEL.exec(modelNumber)?.[1]?.toUpperCase();
  return sku ? skusByProduct.get(product)?.get(sku) : '';
}

function observedFinish(product, enclosure) {
  const codes = OBSERVED_ENCLOSURE_CODES[product];
  return codes && Object.hasOwn(codes, enclosure) ? codes[enclosure] : '';
}

export function deviceFinish(device) {
  const product = text(device?.productType);
  const swatches = swatchesByProduct.get(product);
  if (!swatches) return null;

  const enclosure = text(device?.enclosureColor);
  const reportedHex = HEX_COLOR.test(enclosure) ? enclosure.toLowerCase() : '';
  let swatch = reportedSwatch(swatches, enclosure, reportedHex);
  if (!swatch) {
    const fallback = soldFinish(product, text(device?.modelNumber)) || observedFinish(product, enclosure);
    swatch = swatches.find(([name]) => name === fallback);
  }

  const rim = reportedHex || swatch?.[1];
  if (!rim) return null;
  return {name: swatch?.[0] || '', rim, highlight: mix(rim, 255, 0.31), shadow: mix(rim, 0, 0.43)};
}

/* Finish swatches derived from AppleDB commit bda656943206f2b12c51e46983c3e7de2985df55,
MIT (c) 2022 emiyl. See third-party-notices.txt.

Legacy sales SKU data derived from https://raw.githubusercontent.com/pbakondy/ios-device-list/b50e6818ae5d24c80bef0594a4c43da58f58ceb1/

The MIT License (MIT)

Copyright (c) 2016 Peter Bakondy

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.

Additional sales SKU data derived from https://raw.githubusercontent.com/MoshiCoCo/Apple-Monitor/fda1c24d20f269ef4fbd01ff37001d056385d66f/

MIT License

Copyright (c) 2022 Moshi

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.

Current sales SKUs are from public product listings at apple.com and apple.com.cn.
*/
const swatchGroups = [
  [["iPad1,1", "iPod1,1", "iPod2,1", "iPod3,1"], [["Black", "#000000"]]],
  [["iPad11,1", "iPad11,2"], [["Gold", "#e8bca7"], ["Silver", "#cacbcd"], ["Space Gray", "#5d5e62"]]],
  [["iPad11,3", "iPad11,4"], [["Gold", "#e6b8a3"], ["Silver", "#c5c6c7"], ["Space Gray", "#525359"]]],
  [["iPad11,6", "iPad11,7"], [["Gold", "#eec1ae"], ["Silver", "#c7c7c9"], ["Space Gray", "#535458"]]],
  [["iPad12,1", "iPad12,2"], [["Silver", "#cccdcf"], ["Space Gray", "#515155"]]],
  [["iPad13,1", "iPad13,2"], [["Green", "#b1c3ad"], ["Rose Gold", "#dab0a8"], ["Silver", "#b7b8b9"], ["Sky Blue", "#adbecb"], ["Space Gray", "#3e3f42"]]],
  [["iPad13,10", "iPad13,11", "iPad13,8", "iPad13,9"], [["Silver", "#b4b5b6"], ["Space Gray", "#343539"]]],
  [["iPad13,16", "iPad13,17"], [["Blue", "#648394"], ["Pink", "#b1a19c"], ["Purple", "#9695ab"], ["Space Gray", "#3e3c44"], ["Starlight", "#ccc6bf"]]],
  [["iPad13,18", "iPad13,19", "iPad15,7", "iPad15,8"], [["Blue", "#627e9c"], ["Pink", "#be4d5f"], ["Silver", "#d0d1d3"], ["Yellow", "#cdb546"]]],
  [["iPad13,4", "iPad13,5", "iPad13,6", "iPad13,7"], [["Silver", "#b4b5b6"], ["Space Gray", "#38383d"]]],
  [["iPad14,1", "iPad14,2"], [["Pink", "#cab8b8"], ["Purple", "#9898ab"], ["Space Gray", "#585858"], ["Starlight", "#cec8b8"]]],
  [["iPad14,10", "iPad14,11", "iPad14,8", "iPad14,9", "iPad16,10", "iPad16,11", "iPad16,8", "iPad16,9"], [["Blue", "#bbcfd0"], ["Purple", "#cac1cd"], ["Space Gray", "#5b5a5c"], ["Starlight", "#cac4ba"]]],
  [["iPad14,3", "iPad14,4"], [["Silver", "#b4b5b6"], ["Space Gray", "#4d4c4f"]]],
  [["iPad14,5", "iPad14,6"], [["Silver", "#b8b8b8"], ["Space Gray", "#484848"]]],
  [["iPad15,3", "iPad15,4", "iPad15,5", "iPad15,6"], [["Blue", "#aac0c1"], ["Purple", "#c4bdc9"], ["Space Gray", "#515052"], ["Starlight", "#c2bbb1"]]],
  [["iPad16,1", "iPad16,2"], [["Blue", "#9fb6b8"], ["Purple", "#c4bcc8"], ["Space Gray", "#555456"], ["Starlight", "#ccc5bc"]]],
  [["iPad16,3", "iPad16,4", "iPad16,5", "iPad16,6", "iPad17,1", "iPad17,2", "iPad17,3", "iPad17,4"], [["Silver", "#bebfc0"], ["Space Black", "#262326"]]],
  [["iPad19,1", "iPad19,2"], [["Midnight", "#393e42"], ["Starlight", "#ccc5bc"]]],
  [["iPad2,1", "iPad2,2", "iPad2,3", "iPad2,4"], [["Black", "#000000"], ["White", "#f5f5f6"]]],
  [["iPad2,5", "iPad2,6", "iPad2,7"], [["Black & Slate", "#414245"], ["Space Gray", "#404246"], ["White & Silver", "#a2a3a4"]]],
  [["iPad3,1", "iPad3,2", "iPad3,3", "iPad3,4", "iPad3,5", "iPad3,6"], [["Black", "#000000"], ["White", "#f4f4f4"]]],
  [["iPad4,1", "iPad4,2", "iPad4,3"], [["Silver", "#c4c6c5"], ["Space Gray", "#717075"]]],
  [["iPad4,4", "iPad4,5", "iPad4,6"], [["Silver", "#cbcdcc"], ["Space Gray", "#a6a8ab"]]],
  [["iPad4,7", "iPad4,8", "iPad4,9"], [["Gold", "#d2bba9"], ["Silver", "#d5d7d8"], ["Space Gray", "#a4a5ab"]]],
  [["iPad5,1", "iPad5,2"], [["Gold", "#d7c5ae"], ["Silver", "#d5d7d6"], ["Space Gray", "#b3b3b3"]]],
  [["iPad5,3", "iPad5,4"], [["Gold", "#d0b9a7"], ["Silver", "#cfd0d2"], ["Space Gray", "#9d9ea3"]]],
  [["iPad6,11", "iPad6,12"], [["Gold", "#e7d0b5"], ["Silver", "#d0d1d3"], ["Space Gray", "#a1a2a7"]]],
  [["iPad6,3", "iPad6,4"], [["Gold", "#d5bfa8"], ["Rose Gold", "#e0b8b0"], ["Silver", "#96979d"], ["Space Gray", "#919298"]]],
  [["iPad6,7", "iPad6,8"], [["Gold", "#d7c1a9"], ["Silver", "#cfd1d0"], ["Space Gray", "#95999b"]]],
  [["iPad7,1", "iPad7,2"], [["Gold", "#d4bca1"], ["Silver", "#cacbcd"], ["Space Gray", "#919298"]]],
  [["iPad7,11", "iPad7,12"], [["Gold", "#eec3ae"], ["Silver", "#cbcccd"], ["Space Gray", "#505155"]]],
  [["iPad7,3", "iPad7,4"], [["Gold", "#d2b99e"], ["Rose Gold", "#ddb3ad"], ["Silver", "#cbcccd"], ["Space Gray", "#8f9195"]]],
  [["iPad7,5", "iPad7,6"], [["Gold", "#eec1ac"], ["Silver", "#d8d8da"], ["Space Gray", "#a8a9ae"]]],
  [["iPad8,1", "iPad8,2", "iPad8,3", "iPad8,4"], [["Silver", "#c4c4c6"], ["Space Gray", "#434448"]]],
  [["iPad8,10", "iPad8,9"], [["Silver", "#969798"], ["Space Gray", "#333438"]]],
  [["iPad8,11", "iPad8,12"], [["Silver", "#919293"], ["Space Gray", "#343539"]]],
  [["iPad8,5", "iPad8,6", "iPad8,7", "iPad8,8"], [["Silver", "#b8b8ba"], ["Space Gray", "#383838"]]],
  [["iPhone1,1"], [["Black", "#b3b9bb"]]],
  [["iPhone1,2", "iPhone2,1"], [["Black", "#000000"], ["White", "#f1f1f3"]]],
  [["iPhone10,1", "iPhone10,2", "iPhone10,4", "iPhone10,5"], [["(PRODUCT)RED", "#bb0f30"], ["Gold", "#f4e8df"], ["Silver", "#e9eaec"], ["Space Gray", "#262628"]]],
  [["iPhone10,3", "iPhone10,6"], [["Silver", "#e3e3e1"], ["Space Gray", "#26272c"]]],
  [["iPhone11,2", "iPhone11,4", "iPhone11,6"], [["Gold", "#fbdbc4"], ["Silver", "#e4e4e2"], ["Space Gray", "#222329"]]],
  [["iPhone11,8"], [["(PRODUCT)RED", "#9a0114"], ["Black", "#212123"], ["Blue", "#45ace7"], ["Coral", "#fd624e"], ["White", "#f9f9f9"], ["Yellow", "#f7cf49"]]],
  [["iPhone12,1"], [["(PRODUCT)RED", "#b6062a"], ["Black", "#1e1e1e"], ["Green", "#abddca"], ["Purple", "#d7d1e0"], ["White", "#fbf9f2"], ["Yellow", "#fee581"]]],
  [["iPhone12,3", "iPhone12,5"], [["Gold", "#f4d2b9"], ["Midnight Green", "#414a46"], ["Silver", "#e0e0d8"], ["Space Gray", "#3a3839"]]],
  [["iPhone12,8"], [["(PRODUCT)RED", "#af0125"], ["Black", "#1d1d1f"], ["White", "#f1f1f1"]]],
  [["iPhone13,1", "iPhone13,2"], [["(PRODUCT)RED", "#df3434"], ["Black", "#221c24"], ["Blue", "#033356"], ["Green", "#ddf4d8"], ["Purple", "#afa9df"], ["White", "#fdf4f4"]]],
  [["iPhone13,3", "iPhone13,4"], [["Gold", "#fcefd9"], ["Graphite", "#494846"], ["Pacific Blue", "#304b55"], ["Silver", "#f3f4f0"]]],
  [["iPhone14,2", "iPhone14,3"], [["Alpine Green", "#546554"], ["Gold", "#f6e4c7"], ["Graphite", "#4c4c4a"], ["Sierra Blue", "#93a9c0"], ["Silver", "#f1f1e7"]]],
  [["iPhone14,4", "iPhone14,5"], [["(PRODUCT)RED", "#96060d"], ["Blue", "#235d7b"], ["Green", "#334434"], ["Midnight", "#151d23"], ["Pink", "#fcddd8"], ["Starlight", "#f9f4ee"]]],
  [["iPhone14,6"], [["(PRODUCT)RED", "#a10415"], ["Midnight", "#161e24"], ["Starlight", "#f7f2ee"]]],
  [["iPhone14,7", "iPhone14,8"], [["(PRODUCT)RED", "#f80628"], ["Blue", "#a8b8c8"], ["Midnight", "#192928"], ["Purple", "#e8d8e8"], ["Starlight", "#f8f8e7"], ["Yellow", "#f8d868"]]],
  [["iPhone15,2", "iPhone15,3"], [["Deep Purple", "#595261"], ["Gold", "#f3e6cc"], ["Silver", "#f0f2f2"], ["Space Black", "#3b3937"]]],
  [["iPhone15,4", "iPhone15,5"], [["Black", "#4e4f4e"], ["Blue", "#f3f8f8"], ["Green", "#f3f8e8"], ["Pink", "#fce8e8"], ["Yellow", "#fcfbe4"]]],
  [["iPhone16,1", "iPhone16,2"], [["Black Titanium", "#464646"], ["Blue Titanium", "#545a66"], ["Natural Titanium", "#a6a29b"], ["White Titanium", "#eeeae6"]]],
  [["iPhone17,1", "iPhone17,2"], [["Black Titanium", "#4f4f4f"], ["Desert Titanium", "#ebd8c8"], ["Natural Titanium", "#cbc7c0"], ["White Titanium", "#ececea"]]],
  [["iPhone17,3", "iPhone17,4"], [["Black", "#464747"], ["Pink", "#f1a8d8"], ["Teal", "#afd4d2"], ["Ultramarine", "#94a6f1"], ["White", "#f7f7f5"]]],
  [["iPhone17,5"], [["Black", "#404040"], ["White", "#f6f6f4"]]],
  [["iPhone18,1", "iPhone18,2"], [["Cosmic Orange", "#f8833e"], ["Deep Blue", "#4a5680"], ["Silver", "#e7e7e7"]]],
  [["iPhone18,3"], [["Black", "#464747"], ["Lavender", "#e7d7f2"], ["Mist Blue", "#a6bddd"], ["Sage", "#bac79c"], ["White", "#f7f7f5"]]],
  [["iPhone18,4"], [["Cloud White", "#fcfcfc"], ["Light Gold", "#faf2e5"], ["Sky Blue", "#e5f2fa"], ["Space Black", "#0e0e0e"]]],
  [["iPhone18,5"], [["Black", "#404040"], ["Soft Pink", "#fce7e6"], ["White", "#f6f6f4"]]],
  [["iPhone19,2", "iPhone19,3", "iPhone19,7"], [["Black", "#3c3c3c"], ["Burgundy", "#4d1822"], ["Glacier", "#e8f2fe"], ["Silver", "#f7f7f7"]]],
  [["iPhone19,4"], [["Night Sky", "#394452"], ["Star White", "#f7f6f5"]]],
  [["iPhone3,1"], [["Black", "#000000"], ["White", "#ebebeb"]]],
  [["iPhone3,2", "iPhone3,3", "iPhone4,1"], [["Black", "#000000"], ["White", "#ededed"]]],
  [["iPhone5,1", "iPhone5,2"], [["Black & Slate", "#273037"], ["White & Silver", "#cbcdcc"]]],
  [["iPhone5,3", "iPhone5,4"], [["Blue", "#40b0ea"], ["Green", "#98e467"], ["Pink", "#ff6c6c"], ["White", "#f0f0f2"], ["Yellow", "#ffef6f"]]],
  [["iPhone6,1", "iPhone6,2"], [["Gold", "#cdbca8"], ["Silver", "#c9cbca"], ["Space Gray", "#757577"]]],
  [["iPhone7,1", "iPhone7,2"], [["Gold", "#d5beaa"], ["Silver", "#dcdddf"], ["Space Gray", "#9d9ea3"]]],
  [["iPhone8,1", "iPhone8,2"], [["Gold", "#dac2aa"], ["Rose Gold", "#e2b7b2"], ["Silver", "#d9d9db"], ["Space Gray", "#a9aaaf"]]],
  [["iPhone8,4"], [["Gold", "#dbc3ab"], ["Rose Gold", "#ddb3b0"], ["Silver", "#ccccce"], ["Space Gray", "#9f9ea5"]]],
  [["iPhone9,1", "iPhone9,2", "iPhone9,3", "iPhone9,4"], [["(PRODUCT)RED", "#ae2531"], ["Black", "#222326"], ["Gold", "#e8ceb7"], ["Jet Black", "#000000"], ["Rose Gold", "#e6bab6"], ["Silver", "#cccdcf"]]],
  [["iPod4,1"], [["Black", "#000000"], ["White", "#f5f5f5"]]],
  [["iPod5,1"], [["(PRODUCT)RED", "#e92b2c"], ["Black & Slate", "#333a44"], ["Blue", "#30cbeb"], ["Pink", "#f6797c"], ["Space Gray", "#717173"], ["White & Silver", "#cccdcd"], ["Yellow", "#c6c832"]]],
  [["iPod7,1"], [["(PRODUCT)RED", "#ed3033"], ["Blue", "#3278cf"], ["Gold", "#e1cdb5"], ["Pink", "#f83789"], ["Silver", "#cbcdcc"], ["Space Gray", "#606065"]]],
  [["iPod9,1"], [["(PRODUCT)RED", "#f2343b"], ["Blue", "#367dd1"], ["Gold", "#e0ccb5"], ["Pink", "#f23b8b"], ["Silver", "#cbcbcb"], ["Space Gray", "#57565c"]]],
];
const skuGroups = [
  ["iPad1,1", [["Black", ["MB292", "MB293", "MB294", "MC349", "MC496", "MC497"]]]],
  ["iPad11,1", [["Gold", ["MUQY2", "MUU62"]], ["Silver", ["MUQX2", "MUU52"]], ["Space Gray", ["MUQW2", "MUU32"]]]],
  ["iPad11,2", [["Gold", ["MUX72", "MUXE2", "MUXH2", "MUXP2"]], ["Silver", ["MUX62", "MUXD2", "MUXG2", "MUXN2"]], ["Space Gray", ["MUX52", "MUXC2", "MUXF2", "MUXM2"]]]],
  ["iPad11,3", [["Gold", ["MUUL2", "MUUT2"]], ["Silver", ["MUUK2", "MUUR2"]], ["Space Gray", ["MUUJ2", "MUUQ2"]]]],
  ["iPad11,4", [["Gold", ["MV0F2", "MV0Q2", "MV172", "MV1G2"]], ["Silver", ["MV0E2", "MV0P2", "MV162", "MV1F2"]], ["Space Gray", ["MV0D2", "MV0N2", "MV152", "MV1D2"]]]],
  ["iPad11,6", [["Gold", ["MYLC2", "MYLF2"]], ["Silver", ["MYLA2", "MYLE2"]], ["Space Gray", ["MYL92", "MYLD2"]]]],
  ["iPad11,7", [["Gold", ["MYMK2", "MYMN2", "MYN62", "MYN92"]], ["Silver", ["MYMJ2", "MYMM2", "MYN52", "MYN82"]], ["Space Gray", ["MYMH2", "MYML2", "MYN32", "MYN72"]]]],
  ["iPad12,1", [["Silver", ["MK2L3", "MK2P3"]], ["Space Gray", ["MK2K3", "MK2N3"]]]],
  ["iPad12,2", [["Silver", ["MK493", "MK4H3", "MK673", "MK6A3"]], ["Space Gray", ["MK473", "MK4E3", "MK663", "MK693"]]]],
  ["iPad13,1", [["Green", ["MYFR2", "MYG02"]], ["Rose Gold", ["MYFP2", "MYFX2"]], ["Silver", ["MYFN2", "MYFW2"]], ["Sky Blue", ["MYFQ2", "MYFY2"]], ["Space Gray", ["MYFM2", "MYFT2"]]]],
  ["iPad13,16", [["Blue", ["MM9E3", "MM9N3"]], ["Pink", ["MM9D3", "MM9M3"]], ["Purple", ["MME23", "MME63"]], ["Space Gray", ["MM9C3", "MM9L3"]], ["Starlight", ["MM9F3", "MM9P3"]]]],
  ["iPad13,17", [["Blue", ["MM6U3", "MM733", "MM773", "MM7G3"]], ["Pink", ["MM6T3", "MM723", "MM7F3", "MM9M3"]], ["Purple", ["MME23", "MME63", "MME93", "MMED3"]], ["Space Gray", ["MM6R3", "MM713", "MM753", "MM7E3"]], ["Starlight", ["MM6V3", "MM743", "MM783", "MM7H3"]]]],
  ["iPad13,2", [["Green", ["MYH12", "MYH72", "MYJ22", "MYJ72"]], ["Rose Gold", ["MYGY2", "MYH52", "MYJ02", "MYJ52"]], ["Silver", ["MYGX2", "MYH42", "MYHY2", "MYJ42"]], ["Sky Blue", ["MYH02", "MYH62", "MYJ12", "MYJ62"]], ["Space Gray", ["MYGW2", "MYH22", "MYHX2", "MYJ32"]]]],
  ["iPad14,1", [["Pink", ["MLWL3", "MLWR3"]], ["Purple", ["MK7R3", "MK7X3"]], ["Space Gray", ["MK7M3", "MK7T3"]], ["Starlight", ["MK7P3", "MK7V3"]]]],
  ["iPad14,2", [["Pink", ["MLX43", "MLX93"]], ["Purple", ["MK8E3", "MK8K3"]], ["Space Gray", ["MK893", "MK8F3"]], ["Starlight", ["MK8C3", "MK8H3"]]]],
  ["iPad15,7", [["Blue", ["MD4A4", "MD4H4", "MD4Y4"]], ["Pink", ["MD4E4", "MD4P4", "MD5C4"]], ["Silver", ["MD3Y4", "MD4G4", "MD4Q4"]], ["Yellow", ["MD4D4", "MD4J4", "MD5A4"]]]],
  ["iPad15,8", [["Blue", ["MD7G4", "MD7L4", "MD7Q4", "MD7V4", "MD8E4", "MDAJ4"]], ["Pink", ["MD7J4", "MD7N4", "MD7T4", "MD7X4", "MD8C4", "MD8G4"]], ["Silver", ["MD7F4", "MD7K4", "MD7P4", "MD7U4", "MD7Y4", "MD8D4"]], ["Yellow", ["MD7H4", "MD7M4", "MD7R4", "MD7W4", "MD8A4", "MD8F4"]]]],
  ["iPad16,10", [["Blue", ["MH5P4", "MH5V4", "MH604", "MH644"]], ["Purple", ["MH5T4", "MH5X4", "MH624", "MHDK4"]], ["Space Gray", ["MH5N4", "MH5U4", "MH5Y4", "MH634"]], ["Starlight", ["MH5Q4", "MH5W4", "MH614", "MH654"]]]],
  ["iPad16,11", [["Blue", ["MH9E4", "MH9J4", "MH9N4", "MH9T4", "MH9X4", "MHC24", "MHC64", "MHCA4"]], ["Purple", ["MH9G4", "MH9L4", "MH9Q4", "MH9V4", "MHC04", "MHC44", "MHC84", "MHCD4"]], ["Space Gray", ["MH9D4", "MH9H4", "MH9M4", "MH9R4", "MH9W4", "MHC14", "MHC54", "MHC94"]], ["Starlight", ["MH9F4", "MH9K4", "MH9P4", "MH9U4", "MH9Y4", "MHC34", "MHC74", "MHCC4"]]]],
  ["iPad16,8", [["Blue", ["MH314", "MH364", "MH3C4", "MH3H4"]], ["Purple", ["MH344", "MH394", "MH3E4", "MH3K4"]], ["Space Gray", ["MH304", "MH354", "MH3A4", "MH3G4"]], ["Starlight", ["MH334", "MH374", "MH3D4", "MH3J4"]]]],
  ["iPad16,9", [["Blue", ["MH794", "MH7E4", "MH7J4", "MH7N4", "MH8C4", "MH8G4", "MH8M4", "MH8R4"]], ["Purple", ["MH7C4", "MH7G4", "MH7L4", "MH7Q4", "MH8E4", "MH8J4", "MH8P4", "MH8U4"]], ["Space Gray", ["MH784", "MH7D4", "MH7H4", "MH7M4", "MH8A4", "MH8F4", "MH8K4", "MH8Q4"]], ["Starlight", ["MH7A4", "MH7F4", "MH7K4", "MH7P4", "MH8D4", "MH8H4", "MH8N4", "MH8T4"]]]],
  ["iPad17,1", [["Silver", ["MDWL4", "MDWN4", "MDWQ4", "MDWT4", "MDWV4", "MDWX4"]], ["Space Black", ["MDWK4", "MDWM4", "MDWP4", "MDWR4", "MDWU4", "MDWW4"]]]],
  ["iPad17,2", [["Silver", ["ME2P4", "ME2T4", "ME2V4", "ME2X4", "ME6A4", "ME6D4", "ME6F4", "ME6H4", "ME6K4", "ME6M4", "ME6P4", "ME6R4"]], ["Space Black", ["ME2N4", "ME2Q4", "ME2U4", "ME2W4", "ME2Y4", "ME6C4", "ME6E4", "ME6G4", "ME6J4", "ME6L4", "ME6N4", "ME6Q4"]]]],
  ["iPad17,3", [["Silver", ["MDYK4", "MDYM4", "MDYP4", "MDYR4", "MDYU4", "MDYW4"]], ["Space Black", ["MDYJ4", "MDYL4", "MDYN4", "MDYQ4", "MDYT4", "MDYV4"]]]],
  ["iPad17,4", [["Silver", ["ME7X4", "ME8C4", "ME8F4", "ME8H4", "ME8K4", "ME8N4", "ME8Q4", "ME8T4", "ME8V4", "ME8X4", "ME9C4", "ME9D4"]], ["Space Black", ["ME7W4", "ME7Y4", "ME8D4", "ME8G4", "ME8J4", "ME8M4", "ME8P4", "ME8R4", "ME8U4", "ME8W4", "ME8Y4", "ME9A4"]]]],
  ["iPad19,1", [["Midnight", ["MJ6F4", "MJ6Q4", "MJ6V4", "MJ6X4", "ML2Q4"]], ["Starlight", ["MJ6J4", "MJ6R4", "MJ6W4", "MJ6Y4", "ML2T4"]]]],
  ["iPad19,2", [["Midnight", ["MJ674", "MJ6C4", "MJ6H4", "MJ6M4", "MJ704", "MJ744", "MJ784", "MJ794", "MJ7A4", "ML2W4", "ML344"]], ["Starlight", ["MJ684", "MJ6D4", "MJ6K4", "MJ6P4", "MJ714", "MJ754", "MJ7C4", "ML2X4", "ML364"]]]],
  ["iPad2,1", [["Black", ["MC769", "MC770", "MC916"]], ["White", ["MC979", "MC980", "MC981", "MD002"]]]],
  ["iPad2,2", [["Black", ["MC773", "MC774", "MC775", "MC957"]], ["White", ["MC982", "MC983", "MC984", "MC992"]]]],
  ["iPad2,3", [["Black", ["MC755", "MC763", "MC764"]], ["White", ["MC985", "MC986", "MC987"]]]],
  ["iPad2,4", [["Black", ["MC954", "MC960", "MC988"]], ["White", ["MC989"]]]],
  ["iPad3,1", [["Black", ["MC705", "MC706", "MC707", "MD333", "MD334", "MD335"]], ["White", ["MD328", "MD329", "MD330", "MD336", "MD337", "MD338"]]]],
  ["iPad3,2", [["Black", ["MC733", "MC744", "MC756"]], ["White", ["MD363", "MD364", "MD365"]]]],
  ["iPad3,3", [["Black", ["MD366", "MD367", "MD368", "MD404", "MD405", "MD406"]], ["White", ["MD369", "MD370", "MD371", "MD407", "MD408", "MD409"]]]],
  ["iPad3,4", [["Black", ["MD510", "MD511", "MD512", "ME392"]], ["White", ["MD513", "MD514", "MD515", "ME393"]]]],
  ["iPad3,5", [["Black", ["MD516", "MD517", "MD518", "MD944", "ME400", "MG932"]], ["White", ["MD519", "MD520", "MD521", "ME401", "MG942"]]]],
  ["iPad3,6", [["Black", ["MD522", "MD523", "MD524", "ME195", "ME196", "ME197", "ME406", "ME410"]], ["White", ["MD525", "MD526", "MD527", "ME198", "ME199", "ME200", "ME407", "ME411"]]]],
  ["iPad4,1", [["Silver", ["MD788", "MD789", "MD790", "ME906"]], ["Space Gray", ["MD785", "MD786", "MD787", "ME898"]]]],
  ["iPad4,2", [["Silver", ["MD794", "MD795", "MD796", "ME988", "ME997", "ME999", "MF012", "MF013", "MF018", "MF019", "MF021", "MF025", "MF027", "MF029", "MF502", "MF527", "MF529", "MF532", "MF539", "MF563"]], ["Space Gray", ["MD791", "MD792", "MD793", "ME987", "ME991", "ME993", "MF003", "MF004", "MF009", "MF010", "MF015", "MF016", "MF020", "MF024", "MF026", "MF028", "MF496", "MF520", "MF534", "MF558"]]]],
  ["iPad4,3", [["Silver", ["MF230", "MF233", "MF234", "MF236"]], ["Space Gray", ["MD797", "MD798", "MD799", "MF235"]]]],
  ["iPad4,4", [["Silver", ["ME279", "ME280", "ME281", "ME860"]], ["Space Gray", ["ME276", "ME277", "ME278", "ME856"]]]],
  ["iPad4,5", [["Silver", ["ME814", "ME818", "ME824", "ME832", "ME840", "MF074", "MF075", "MF076", "MF083", "MF084", "MF085", "MF089", "MF090", "MF091", "MF120", "MF121", "MF123", "MF544", "MF569", "MF580", "MF594"]], ["Space Gray", ["ME800", "ME820", "ME828", "ME836", "MF066", "MF069", "MF070", "MF078", "MF080", "MF081", "MF082", "MF086", "MF087", "MF088", "MF116", "MF117", "MF118", "MF519", "MF552", "MF575", "MF585"]]]],
  ["iPad4,6", [["Silver", ["MF244", "MF246", "MF248", "MF252"]], ["Space Gray", ["MF243", "MF245", "MF247", "MF251"]]]],
  ["iPad4,7", [["Gold", ["MGY92", "MGYE2", "MGYK2"]], ["Silver", ["MGGT2", "MGNV2", "MGP42"]], ["Space Gray", ["MGGQ2", "MGNR2", "MGP32"]]]],
  ["iPad4,8", [["Gold", ["MH0F2", "MH392", "MH3G2", "MH3N2"]], ["Silver", ["MH382", "MH3F2", "MH3M2"]], ["Space Gray", ["MH372", "MH3E2", "MH3L2"]]]],
  ["iPad4,9", [["Gold", ["MGYN2", "MGYR2", "MGYU2", "MGYW2", "MGYY2", "MH012"]], ["Silver", ["MGHW2", "MGJ12", "MGJ32", "MGPW2", "MGQ12", "MGQ32"]], ["Space Gray", ["MGHV2", "MGJ02", "MGJ22", "MGPV2", "MGQ02", "MGQ22"]]]],
  ["iPad5,1", [["Gold", ["MK6L2", "MK9J2", "MK9Q2", "MNY32"]], ["Silver", ["MK6K2", "MK9H2", "MK9P2", "MNY22"]], ["Space Gray", ["MK6J2", "MK9G2", "MK9N2", "MNY12"]]]],
  ["iPad5,2", [["Gold", ["MK712", "MK752", "MK782", "MK882", "MK8C2", "MK8F2", "MNWG2", "MNWR2"]], ["Silver", ["MK702", "MK732", "MK772", "MK7X2", "MK872", "MK8A2", "MK8E2", "MNWF2", "MNWQ2"]], ["Space Gray", ["MK722", "MK762", "MK7L2", "MK862", "MK892", "MK8D2", "MNWP2"]]]],
  ["iPad5,3", [["Gold", ["MH0W2", "MH182", "MH1J2", "MNV72"]], ["Silver", ["MGKM2", "MGLW2", "MGTY2", "MNV62"]], ["Space Gray", ["MGKL2", "MGL12", "MGTX2", "MNV22"]]]],
  ["iPad5,4", [["Gold", ["MH172", "MH1C2", "MH1G2", "MH2D2", "MH2P2", "MH2W2", "MH332", "MHWP2", "MNW32"]], ["Silver", ["MGHC2", "MGHY2", "MGK02", "MGWM2", "MH2N2", "MH2V2", "MH322", "MNW22"]], ["Space Gray", ["MGGX2", "MGH62", "MGHX2", "MGJY2", "MGWL2", "MH2M2", "MH2U2", "MH312", "MNW12"]]]],
  ["iPad6,11", [["Gold", ["MPGT2", "MPGW2"]], ["Silver", ["MP2G2", "MP2J2"]], ["Space Gray", ["MP2F2", "MP2H2"]]]],
  ["iPad6,12", [["Gold", ["MPG42", "MPG52", "MPGA2", "MPGC2"]], ["Silver", ["MP1L2", "MP252", "MP272", "MP2E2"]], ["Space Gray", ["MP1J2", "MP242", "MP262", "MP2D2"]]]],
  ["iPad6,3", [["Gold", ["MLMQ2", "MLMX2", "MLN12"]], ["Rose Gold", ["MM172", "MM1A2"]], ["Silver", ["MLMP2", "MLMW2", "MLN02"]], ["Space Gray", ["MLMN2", "MLMV2", "MLMY2"]]]],
  ["iPad6,4", [["Gold", ["MLPY2", "MLQ52", "MLQ82"]], ["Rose Gold", ["MLYJ2", "MLYL2", "MLYM2"]], ["Silver", ["MLPX2", "MLQ42", "MLQ72"]], ["Space Gray", ["MLPW2", "MLQ32", "MLQ62"]]]],
  ["iPad6,7", [["Gold", ["ML0H2", "ML0R2", "ML0V2"]], ["Silver", ["ML0G2", "ML0Q2", "ML0U2"]], ["Space Gray", ["ML0F2", "ML0N2", "ML0T2"]]]],
  ["iPad6,8", [["Gold", ["ML2K2", "ML2N2", "ML3P2", "ML3Q2", "ML3Z2", "ML412"]], ["Silver", ["ML2J2", "ML2M2", "ML3N2", "ML3O2", "ML3W2"]], ["Space Gray", ["ML2I2", "ML2L2", "ML3K2", "ML3T2"]]]],
  ["iPad7,1", [["Gold", ["MP6J2", "MPL12", "MQDD2"]], ["Silver", ["MP6H2", "MPL02", "MQDC2"]], ["Space Gray", ["MP6G2", "MPKY2", "MQDA2"]]]],
  ["iPad7,11", [["Gold", ["MW762", "MW792"]], ["Silver", ["MW752", "MW782"]], ["Space Gray", ["MW742", "MW772"]]]],
  ["iPad7,12", [["Gold", ["MW6D2", "MW6G2", "MW6R2", "MW6V2", "MW6Y2", "MW722"]], ["Silver", ["MW6C2", "MW6F2", "MW6Q2", "MW6U2", "MW6X2", "MW712"]], ["Space Gray", ["MW6A2", "MW6E2", "MW6P2", "MW6T2", "MW6W2", "MW702"]]]],
  ["iPad7,2", [["Gold", ["MPA62", "MPLL2", "MQEF2"]], ["Silver", ["MPA52", "MPLK2", "MQEE2"]], ["Space Gray", ["MPA42", "MPLJ2", "MQED2"]]]],
  ["iPad7,3", [["Gold", ["MPF12", "MPGK2", "MQDX2"]], ["Rose Gold", ["MPF22", "MPGL2", "MQDY2"]], ["Silver", ["MPF02", "MPGJ2", "MQDW2"]], ["Space Gray", ["MPDY2", "MPGH2", "MQDT2"]]]],
  ["iPad7,4", [["Gold", ["MPHJ2", "MPMG2", "MQF12"]], ["Rose Gold", ["MPHK2", "MPMH2", "MQF22"]], ["Silver", ["MPHH2", "MPMF2", "MQF02"]], ["Space Gray", ["MPHG2", "MPME2", "MQEY2"]]]],
  ["iPad7,5", [["Gold", ["MRJN2", "MRJP2"]], ["Silver", ["MR7G2", "MR7K2"]], ["Space Gray", ["MR7F2", "MR7J2"]]]],
  ["iPad7,6", [["Gold", ["MRM52", "MRM82"]], ["Silver", ["MR702", "MR7D2"]], ["Space Gray", ["MR6Y2", "MR7C2"]]]],
  ["iPad8,1", [["Silver", ["MTXP2", "MTXR2", "MTXU2"]], ["Space Gray", ["MTXN2", "MTXQ2", "MTXT2"]]]],
  ["iPad8,10", [["Silver", ["MXE52", "MXE72", "MXE92", "MXEX2", "MXF02", "MXF22", "MY2W2", "MY342"]], ["Space Gray", ["MXE42", "MXE62", "MXE82", "MXEW2", "MXEY2", "MXF12", "MY2V2", "MY332"]]]],
  ["iPad8,11", [["Silver", ["MXAU2", "MXAW2", "MXAY2", "MY2J2"]], ["Space Gray", ["MXAT2", "MXAV2", "MXAX2", "MY2H2"]]]],
  ["iPad8,12", [["Silver", ["MXF62", "MXF82", "MXFA2", "MXFY2", "MXG12", "MXG32", "MY3D2", "MY3K2"]], ["Space Gray", ["MXF52", "MXF72", "MXF92", "MXFX2", "MXG02", "MXG22", "MY3C2", "MY3J2"]]]],
  ["iPad8,2", [["Silver", ["MTXW2"]], ["Space Gray", ["MTXV2"]]]],
  ["iPad8,3", [["Silver", ["MU0U2", "MU0X2", "MU0Y2", "MU172", "MU1C2", "MU1D2", "MU1M2", "MU1T2", "MU1U2"]], ["Space Gray", ["MU0M2", "MU0Q2", "MU0T2", "MU102", "MU152", "MU162", "MU1F2", "MU1J2", "MU1K2"]]]],
  ["iPad8,4", [["Silver", ["MU222", "MU272", "MU282"]], ["Space Gray", ["MU1V2", "MU1Y2", "MU202"]]]],
  ["iPad8,5", [["Silver", ["MTEM2", "MTFN2", "MTFQ2"]], ["Space Gray", ["MTEL2", "MTFL2", "MTFP2"]]]],
  ["iPad8,6", [["Silver", ["MTFT2"]], ["Space Gray", ["MTFR2"]]]],
  ["iPad8,7", [["Silver", ["MTHP2", "MTHT2", "MTHU2", "MTJ62", "MTJ92", "MTJA2", "MTJJ2", "MTJM2", "MTJN2"]], ["Space Gray", ["MTHJ2", "MTHM2", "MTHN2", "MTHV2", "MTHY2", "MTJ02", "MTJD2", "MTJG2", "MTJH2"]]]],
  ["iPad8,8", [["Silver", ["MTJV2", "MTJY2", "MTL02"]], ["Space Gray", ["MTJP2", "MTJT2", "MTJU2"]]]],
  ["iPad8,9", [["Silver", ["MXDD2", "MXDF2", "MXDH2", "MY252"]], ["Space Gray", ["MXDC2", "MXDE2", "MXDG2", "MY232"]]]],
  ["iPhone1,1", [["Black", ["MA501", "MA712", "MB384"]]]],
  ["iPhone1,2", [["Black", ["MB046", "MB048", "MB489", "MB490", "MB496", "MB497", "MB631", "MB639", "MB702", "MB704", "MB757", "MC176"]], ["White", ["MB499", "MB500", "MB501", "MB632", "MB705"]]]],
  ["iPhone10,1", [["(PRODUCT)RED", ["MRRK2", "MRRL2", "MRRR2", "MRRT2", "MRRW2", "MRRX2"]], ["Gold", ["MQ6M2", "MQ742", "MQ772", "MQ7A2", "MQ7H2", "MQ802", "MQ832", "MQ862"]], ["Silver", ["MQ6L2", "MQ732", "MQ762", "MQ792", "MQ7G2", "MQ7Y2", "MQ822", "MQ852"]], ["Space Gray", ["MQ6K2", "MQ722", "MQ752", "MQ782", "MQ7F2", "MQ7X2", "MQ812", "MQ842", "MX132"]]]],
  ["iPhone10,2", [["(PRODUCT)RED", ["MRT72", "MRT82", "MRTG2", "MRTH2", "MRTJ2", "MRTK2"]], ["Gold", ["MQ8F2", "MQ8J2", "MQ982", "MQ9C2", "MQ9F2", "MQ9J2", "MQ9M2", "MQ9Q2"]], ["Silver", ["MQ8E2", "MQ8H2", "MQ972", "MQ9A2", "MQ9E2", "MQ9H2", "MQ9L2", "MQ9P2"]], ["Space Gray", ["MQ8D2", "MQ8G2", "MQ962", "MQ992", "MQ9D2", "MQ9G2", "MQ9K2", "MQ9N2"]]]],
  ["iPhone10,3", [["Silver", ["MQA62", "MQA92", "MQAY2", "MQC22", "MQCL2", "MQCP2", "MQCT2", "MQCW2"]], ["Space Gray", ["MQA52", "MQA82", "MQAX2", "MQC12", "MQCK2", "MQCN2", "MQCR2", "MQCV2"]]]],
  ["iPhone10,4", [["(PRODUCT)RED", ["MRRM2", "MRRN2", "MRRP2", "MRRQ2", "MRRU2", "MRRV2"]], ["Gold", ["MQ6J2", "MQ6X2", "MQ712", "MQ7E2", "MQ7T2", "MQ7W2"]], ["Silver", ["MQ6H2", "MQ6W2", "MQ702", "MQ7D2", "MQ7R2", "MQ7V2"]], ["Space Gray", ["MQ6G2", "MQ6V2", "MQ6Y2", "MQ7C2", "MQ7Q2", "MQ7U2"]]]],
  ["iPhone10,5", [["(PRODUCT)RED", ["MRT92", "MRTA2", "MRTC2", "MRTD2", "MRTE2", "MRTF2"]], ["Gold", ["MQ8N2", "MQ8R2", "MQ8V2", "MQ8Y2", "MQ922", "MQ952"]], ["Silver", ["MQ8M2", "MQ8Q2", "MQ8U2", "MQ8X2", "MQ912", "MQ942"]], ["Space Gray", ["MQ8L2", "MQ8P2", "MQ8T2", "MQ8W2", "MQ902", "MQ932"]]]],
  ["iPhone10,6", [["Silver", ["MQAD2", "MQAG2", "MQAK2", "MQAN2", "MQAR2", "MQAV2"]], ["Space Gray", ["MQAC2", "MQAF2", "MQAJ2", "MQAM2", "MQAQ2", "MQAU2"]]]],
  ["iPhone11,2", [["Gold", ["MT8L2", "MT8P2", "MT8T2", "MT8W2", "MT902", "MT932", "MT962", "MT992", "MT9D2", "MT9G2", "MT9K2", "MT9N2", "MT9R2", "MT9V2", "MT9Y2", "MTA22", "MTA92", "MTAF2", "MTAJ2", "MTAQ2", "MTAV2", "MTAY2", "MTE22", "MTE52"]], ["Silver", ["MT8K2", "MT8N2", "MT8R2", "MT8V2", "MT8Y2", "MT922", "MT952", "MT982", "MT9C2", "MT9F2", "MT9J2", "MT9M2", "MT9Q2", "MT9U2", "MT9X2", "MTA12", "MTA82", "MTAD2", "MTAH2", "MTAN2", "MTAU2", "MTAX2", "MTE12", "MTE42"]], ["Space Gray", ["MT8J2", "MT8M2", "MT8Q2", "MT8U2", "MT8X2", "MT912", "MT942", "MT972", "MT9A2", "MT9E2", "MT9H2", "MT9L2", "MT9P2", "MT9T2", "MT9W2", "MTA02", "MTA72", "MTAA2", "MTAG2", "MTAL2", "MTAR2", "MTAW2", "MTE02", "MTE32"]]]],
  ["iPhone11,4", [["Gold", ["MT7D2", "MT7G2"]], ["Space Gray", ["MT7E2"]]]],
  ["iPhone11,6", [["Gold", ["3D879", "3D897", "MT522", "MT552", "MT582", "MT5C2", "MT5F2", "MT5J2", "MT5M2", "MT5Q2", "MT5U2", "MT5X2", "MT612", "MT642", "MT672", "MT6A2", "MT6E2", "MT6H2", "MT6L2", "MT6P2", "MT6T2", "MT6W2", "MT702", "MT732", "MT762", "MT792"]], ["Silver", ["MT512", "MT542", "MT572", "MT5A2", "MT5E2", "MT5H2", "MT5L2", "MT5P2", "MT5T2", "MT5W2", "MT602", "MT632", "MT662", "MT692", "MT6D2", "MT6G2", "MT6K2", "MT6N2", "MT6R2", "MT6V2", "MT6Y2", "MT722", "MT752", "MT782"]], ["Space Gray", ["MT502", "MT532", "MT562", "MT592", "MT5D2", "MT5G2", "MT5K2", "MT5N2", "MT5R2", "MT5V2", "MT5Y2", "MT622", "MT652", "MT682", "MT6C2", "MT6F2", "MT6J2", "MT6M2", "MT6Q2", "MT6U2", "MT6X2", "MT712", "MT742", "MT772"]]]],
  ["iPhone11,8", [["(PRODUCT)RED", ["MRY62", "MRYE2", "MRYM2", "MT062", "MT0N2", "MT0X2", "MT142", "MT1D2", "MT1L2", "MT2G2", "MT2N2", "MT2V2", "MT322", "MT382", "MT3F2", "MT3M2", "MT3V2", "MT422", "MT492", "MT4J2", "MT4V2"]], ["Black", ["MRY42", "MRY92", "MRYJ2", "MT002", "MT0G2", "MT0V2", "MT122", "MT192", "MT1H2", "MT2E2", "MT2L2", "MT2T2", "MT302", "MT362", "MT3D2", "MT3K2", "MT3T2", "MT402", "MT472", "MT4G2", "MT4R2"]], ["Blue", ["MRYA2", "MRYH2", "MRYQ2", "MT0E2", "MT0U2", "MT112", "MT182", "MT1G2", "MT1Q2", "MT2K2", "MT2R2", "MT2Y2", "MT352", "MT3C2", "MT3J2", "MT3R2", "MT3Y2", "MT462", "MT4F2", "MT4Q2", "MT4Y2"]], ["Coral", ["MRY82", "MRYG2", "MRYP2", "MT0A2", "MT0T2", "MT102", "MT172", "MT1F2", "MT1P2", "MT2J2", "MT2Q2", "MT2X2", "MT342", "MT3A2", "MT3H2", "MT3Q2", "MT3X2", "MT452", "MT4D2", "MT4N2", "MT4X2"]], ["White", ["MRY52", "MRYD2", "MRYL2", "MT032", "MT0J2", "MT0W2", "MT132", "MT1A2", "MT1J2", "MT2F2", "MT2M2", "MT2U2", "MT312", "MT372", "MT3E2", "MT3L2", "MT3U2", "MT412", "MT482", "MT4H2", "MT4U2"]], ["Yellow", ["MRY72", "MRYF2", "MRYN2", "MT082", "MT0Q2", "MT0Y2", "MT162", "MT1E2", "MT1M2", "MT2H2", "MT2P2", "MT2W2", "MT332", "MT392", "MT3G2", "MT3N2", "MT3W2", "MT442", "MT4A2", "MT4L2", "MT4W2"]]]],
  ["iPhone12,1", [["(PRODUCT)RED", ["MWHV2", "MWJ22", "MWJ92", "MWJG2", "MWJN2", "MWJV2", "MWK22", "MWK92", "MWKH2", "MWKP2", "MWKW2", "MWL32", "MWL92", "MWLG2", "MWLN2", "MWLV2", "MWM32", "MWM92", "MWN22", "MWN92", "MWNH2"]], ["Black", ["MWHT2", "MWJ02", "MWJ62", "MWJE2", "MWJL2", "MWJT2", "MWK02", "MWK72", "MWKF2", "MWKM2", "MWKU2", "MWL12", "MWL72", "MWLE2", "MWLL2", "MWLT2", "MWM02", "MWM72", "MWN02", "MWN72", "MWNF2"]], ["Green", ["MWHY2", "MWJ52", "MWJD2", "MWJK2", "MWJR2", "MWJY2", "MWK62", "MWKE2", "MWKL2", "MWKT2", "MWL02", "MWL62", "MWLD2", "MWLK2", "MWLR2", "MWLY2", "MWM62", "MWMD2", "MWN62", "MWNE2", "MWNL2"]], ["Purple", ["MWHX2", "MWJ42", "MWJC2", "MWJJ2", "MWJQ2", "MWJX2", "MWK52", "MWKD2", "MWKK2", "MWKR2", "MWKY2", "MWL52", "MWLC2", "MWLJ2", "MWLQ2", "MWLX2", "MWM52", "MWMC2", "MWN52", "MWND2", "MWNK2"]], ["White", ["MWHU2", "MWJ12", "MWJ72", "MWJF2", "MWJM2", "MWJU2", "MWK12", "MWK82", "MWKG2", "MWKN2", "MWKV2", "MWL22", "MWL82", "MWLF2", "MWLM2", "MWLU2", "MWM22", "MWM82", "MWN12", "MWN82", "MWNG2"]], ["Yellow", ["MWHW2", "MWJ32", "MWJA2", "MWJH2", "MWJP2", "MWJW2", "MWK32", "MWKC2", "MWKJ2", "MWKQ2", "MWKX2", "MWL42", "MWLA2", "MWLH2", "MWLP2", "MWLW2", "MWM42", "MWMA2", "MWN32", "MWNC2", "MWNJ2"]]]],
  ["iPhone12,3", [["Gold", ["MW9E2", "MW9J2", "MW9N2", "MW9T2", "MW9X2", "MWA42", "MWA82", "MWAE2", "MWAJ2", "MWAQ2", "MWAV2", "MWC02", "MWC52", "MWC92", "MWCF2", "MWCK2", "MWCP2", "MWCU2", "MWDC2", "MWDG2", "MWDL2"]], ["Midnight Green", ["MW9F2", "MW9K2", "MW9P2", "MW9U2", "MW9Y2", "MWA52", "MWA92", "MWAF2", "MWAL2", "MWAR2", "MWAW2", "MWC12", "MWC62", "MWCC2", "MWCG2", "MWCL2", "MWCQ2", "MWCV2", "MWDD2", "MWDH2", "MWDM2"]], ["Silver", ["MW9D2", "MW9H2", "MW9M2", "MW9R2", "MW9W2", "MWA32", "MWA72", "MWAD2", "MWAH2", "MWAP2", "MWAU2", "MWAY2", "MWC32", "MWC82", "MWCE2", "MWCJ2", "MWCN2", "MWCT2", "MWDA2", "MWDF2", "MWDK2"]], ["Space Gray", ["MW9C2", "MW9G2", "MW9L2", "MW9Q2", "MW9V2", "MWA12", "MWA62", "MWAA2", "MWAG2", "MWAM2", "MWAT2", "MWAX2", "MWC22", "MWC72", "MWCH2", "MWCM2", "MWCR2", "MWD92", "MWDE2", "MWDJ2"]]]],
  ["iPhone12,5", [["Gold", ["MWEX2", "MWF32", "MWF72", "MWFC2", "MWFG2", "MWFL2", "MWFQ2", "MWFV2", "MWG02", "MWG42", "MWG82", "MWGD2", "MWGH2", "MWGM2", "MWGR2", "MWH12", "MWH62", "MWHA2", "MWHG2", "MWHL2", "MWHQ2"]], ["Midnight Green", ["MWF02", "MWF42", "MWF82", "MWFD2", "MWFH2", "MWFM2", "MWFR2", "MWFW2", "MWG12", "MWG52", "MWG92", "MWGE2", "MWGJ2", "MWGN2", "MWGT2", "MWH22", "MWH72", "MWHC2", "MWHH2", "MWHM2", "MWHR2"]], ["Silver", ["MWEW2", "MWF22", "MWF62", "MWFA2", "MWFF2", "MWFK2", "MWFP2", "MWFU2", "MWFY2", "MWG32", "MWG72", "MWGC2", "MWGG2", "MWGL2", "MWGQ2", "MWH02", "MWH52", "MWH92", "MWHF2", "MWHK2", "MWHP2"]], ["Space Gray", ["MWEV2", "MWF12", "MWF52", "MWF92", "MWFE2", "MWFJ2", "MWFN2", "MWFT2", "MWFX2", "MWG22", "MWG62", "MWGA2", "MWGF2", "MWGK2", "MWGP2", "MWGY2", "MWH42", "MWH82", "MWHD2", "MWHJ2", "MWHN2"]]]],
  ["iPhone12,8", [["(PRODUCT)RED", ["MHGR3", "MHGY3", "MX9C2", "MX9F2", "MX9J2", "MX9M2", "MX9Q2", "MX9U2", "MXAP2", "MXCK2", "MXCN2", "MXCR2", "MXCV2", "MXCY2", "MXD22", "MXD82", "MXVD2", "MXVG2", "MXVK2", "MXVN2", "MXVR2", "MXVV2", "MXW22"]], ["Black", ["MHGP3", "MHGT3", "MHGW3", "MX992", "MX9D2", "MX9G2", "MX9K2", "MX9N2", "MX9R2", "MXAM2", "MXCH2", "MXCL2", "MXCP2", "MXCT2", "MXCW2", "MXD02", "MXD62", "MXVA2", "MXVE2", "MXVH2", "MXVL2", "MXVP2", "MXVT2", "MXW02"]], ["White", ["MHGQ3", "MHGU3", "MHGX3", "MX9A2", "MX9E2", "MX9H2", "MX9L2", "MX9P2", "MX9T2", "MXAN2", "MXCJ2", "MXCM2", "MXCQ2", "MXCU2", "MXCX2", "MXD12", "MXD72", "MXVC2", "MXVF2", "MXVJ2", "MXVM2", "MXVQ2", "MXVU2", "MXW12"]]]],
  ["iPhone13,1", [["(PRODUCT)RED", ["MG623", "MG673", "MG6D3", "MG6J3", "MG6P3", "MG6W3", "MG723", "MG773", "MG7D3", "MG7J3", "MG7P3", "MG7V3", "MG813", "MG863", "MG8C3", "MG8H3", "MG8N3", "MG8U3", "MGAE3", "MGDN3", "MGDU3", "MGE03", "MGE53", "MGEC3"]], ["Black", ["MG603", "MG653", "MG6A3", "MG6G3", "MG6M3", "MG6U3", "MG703", "MG753", "MG7A3", "MG7G3", "MG7M3", "MG7T3", "MG7Y3", "MG843", "MG8F3", "MG8L3", "MG8R3", "MGA03", "MGDJ3", "MGDR3", "MGDX3", "MGE33", "MGE93"]], ["Blue", ["MG633", "MG683", "MG6E3", "MG6K3", "MG6Q3", "MG6X3", "MG733", "MG783", "MG7E3", "MG7K3", "MG7Q3", "MG7W3", "MG823", "MG873", "MG8D3", "MG8J3", "MG8P3", "MG8V3", "MGAP3", "MGDP3", "MGDV3", "MGE13", "MGE63", "MGED3"]], ["Green", ["MG643", "MG693", "MG6F3", "MG6L3", "MG6T3", "MG6Y3", "MG743", "MG793", "MG7F3", "MG7L3", "MG7R3", "MG7X3", "MG833", "MG883", "MG8E3", "MG8K3", "MG8Q3", "MG8W3", "MGAV3", "MGDQ3", "MGDW3", "MGE23", "MGE73", "MGEE3"]], ["Purple", ["MJNL3", "MJNN3", "MJNR3", "MJNT3", "MJNW3", "MJNX3", "MJNY3", "MJQ03", "MJQ13", "MJQ23", "MJQ33", "MJQ43", "MJQ53", "MJQ63", "MJQ73", "MJQ83", "MJQ93", "MJQA3", "MJQC3", "MJQD3", "MJQE3", "MJQF3", "MJQG3", "MJQH3"]], ["White", ["MG613", "MG663", "MG6C3", "MG6H3", "MG6N3", "MG6V3", "MG713", "MG763", "MG7C3", "MG7H3", "MG7N3", "MG7U3", "MG803", "MG853", "MG8A3", "MG8G3", "MG8M3", "MG8T3", "MGA63", "MGDM3", "MGDT3", "MGDY3", "MGE43", "MGEA3"]]]],
  ["iPhone13,2", [["(PRODUCT)RED", ["MGEH3", "MGEU3", "MGF13", "MGF63", "MGFC3", "MGFH3", "MGFN3", "MGFW3", "MGG23", "MGG73", "MGGD3", "MGGJ3", "MGGP3", "MGGW3", "MGH33", "MGH83", "MGHE3", "MGHK3", "MGHQ3", "MGHW3", "MGJ23", "MGJ73", "MGJD3", "MGJJ3"]], ["Black", ["MGEF3", "MGER3", "MGEX3", "MGF43", "MGF93", "MGFF3", "MGFL3", "MGFR3", "MGG03", "MGG53", "MGGA3", "MGGG3", "MGGM3", "MGGU3", "MGH13", "MGH63", "MGHC3", "MGHH3", "MGHN3", "MGHU3", "MGJ03", "MGJ53", "MGJA3", "MGJG3"]], ["Blue", ["MGEK3", "MGEV3", "MGF23", "MGF73", "MGFD3", "MGFJ3", "MGFP3", "MGFX3", "MGG33", "MGG83", "MGGE3", "MGGK3", "MGGQ3", "MGGX3", "MGH43", "MGH93", "MGHF3", "MGHL3", "MGHR3", "MGHX3", "MGJ33", "MGJ83", "MGJE3", "MGJK3"]], ["Green", ["MGEQ3", "MGEW3", "MGF33", "MGF83", "MGFE3", "MGFK3", "MGFQ3", "MGFY3", "MGG43", "MGG93", "MGGF3", "MGGL3", "MGGT3", "MGGY3", "MGH53", "MGHA3", "MGHG3", "MGHM3", "MGHT3", "MGHY3", "MGJ43", "MGJ93", "MGJF3", "MGJL3"]], ["Purple", ["MJMX3", "MJMY3", "MJN03", "MJN13", "MJN23", "MJN33", "MJN43", "MJN53", "MJN63", "MJN73", "MJN83", "MJN93", "MJNA3", "MJNC3", "MJND3", "MJNE3", "MJNF3", "MJNG3", "MJNH3", "MJNJ3", "MJNK3", "MJNM3", "MJNP3", "MJNQ3"]], ["White", ["MGEG3", "MGET3", "MGF03", "MGF53", "MGFA3", "MGFG3", "MGFM3", "MGFT3", "MGG13", "MGG63", "MGGC3", "MGGH3", "MGGN3", "MGGV3", "MGH23", "MGH73", "MGHD3", "MGHJ3", "MGHP3", "MGHV3", "MGJ13", "MGJ63", "MGJC3", "MGJH3"]]]],
  ["iPhone13,3", [["Gold", ["MGJP3", "MGJU3", "MGJY3", "MGK33", "MGK73", "MGKE3", "MGKJ3", "MGKN3", "MGKT3", "MGKX3", "MGL33", "MGL73", "MGLC3", "MGLG3", "MGLL3", "MGLQ3", "MGLV3", "MGM23", "MGM73", "MGMC3", "MGMH3", "MGMM3", "MGMR3", "MGMW3"]], ["Graphite", ["MGJM3", "MGJR3", "MGJW3", "MGK13", "MGK53", "MGKA3", "MGKG3", "MGKL3", "MGKQ3", "MGKV3", "MGL03", "MGL53", "MGL93", "MGLE3", "MGLJ3", "MGLN3", "MGLT3", "MGLX3", "MGM53", "MGM93", "MGMF3", "MGMK3", "MGMP3", "MGMU3"]], ["Pacific Blue", ["MGJQ3", "MGJV3", "MGK03", "MGK43", "MGK93", "MGKF3", "MGKK3", "MGKP3", "MGKU3", "MGKY3", "MGL43", "MGL83", "MGLD3", "MGLH3", "MGLM3", "MGLR3", "MGLW3", "MGM43", "MGM83", "MGMD3", "MGMJ3", "MGMN3", "MGMT3", "MGMX3"]], ["Silver", ["MGJN3", "MGJT3", "MGJX3", "MGK23", "MGK63", "MGKC3", "MGKH3", "MGKM3", "MGKR3", "MGKW3", "MGL23", "MGL63", "MGLA3", "MGLF3", "MGLK3", "MGLP3", "MGLU3", "MGLY3", "MGM63", "MGMA3", "MGMG3", "MGML3", "MGMQ3", "MGMV3"]]]],
  ["iPhone13,4", [["Gold", ["MG903", "MG943", "MG983", "MG9D3", "MG9H3", "MG9M3", "MG9R3", "MG9W3", "MGA33", "MGAA3", "MGAM3", "MGAW3", "MGC23", "MGC63", "MGCC3", "MGCH3", "MGCM3", "MGCR3", "MGCW3", "MGD13", "MGD53", "MGD93", "MGDE3", "MGDK3"]], ["Graphite", ["MG8X3", "MG923", "MG963", "MG9A3", "MG9F3", "MG9K3", "MG9P3", "MG9U3", "MG9Y3", "MGA73", "MGAH3", "MGAR3", "MGC03", "MGC43", "MGC93", "MGCF3", "MGCK3", "MGCP3", "MGCU3", "MGCY3", "MGD33", "MGD73", "MGDC3", "MGDG3"]], ["Pacific Blue", ["MG913", "MG953", "MG993", "MG9E3", "MG9J3", "MG9N3", "MG9T3", "MG9X3", "MGA43", "MGAF3", "MGAQ3", "MGAX3", "MGC33", "MGC73", "MGCE3", "MGCJ3", "MGCN3", "MGCT3", "MGCX3", "MGD23", "MGD63", "MGDA3", "MGDF3", "MGDL3"]], ["Silver", ["MG8Y3", "MG933", "MG973", "MG9C3", "MG9G3", "MG9L3", "MG9Q3", "MG9V3", "MGA23", "MGA93", "MGAJ3", "MGAU3", "MGC13", "MGC53", "MGCA3", "MGCG3", "MGCL3", "MGCQ3", "MGCV3", "MGD03", "MGD43", "MGD83", "MGDD3", "MGDH3"]]]],
  ["iPhone14,2", [["Alpine Green", ["MNDN3", "MNDP3", "MNDQ3", "MNDR3", "MNDT3", "MNDU3", "MNDV3", "MNDW3", "MNE23", "MNE33", "MNE43", "MNE53"]], ["Gold", ["MLT73", "MLTH3", "MLTM3", "MLTR3", "MLTY3", "MLU43", "MLUC3", "MLVC3", "MLVK3", "MLVQ3", "MLVY3"]], ["Graphite", ["MLT53", "MLT93", "MLTF3", "MLTK3", "MLTP3", "MLTW3", "MLU13", "MLU93", "MLV93", "MLVE3", "MLVH3", "MLVV3"]], ["Sierra Blue", ["MLT83", "MLTE3", "MLTJ3", "MLTN3", "MLTT3", "MLU03", "MLU73", "MLUD3", "MLVD3", "MLVP3", "MLVU3", "MLW03"]], ["Silver", ["MLT63", "MLTC3", "MLTG3", "MLTL3", "MLTQ3", "MLTX3", "MLU33", "MLUA3", "MLVA3", "MLVF3", "MLVN3", "MLVW3"]]]],
  ["iPhone14,3", [["Alpine Green", ["MNCK3", "MNCL3", "MNCM3", "MNCN3", "MNCP3", "MNCQ3", "MNCR3", "MNCT3", "MNCY3", "MND03", "MND13", "MND23"]], ["Gold", ["MLH63", "MLHA3", "MLHF3", "MLHK3", "MLKN3", "MLKU3", "MLKY3", "MLL43", "MLL83", "MLLD3", "MLLH3", "MLLM3"]], ["Graphite", ["MLH43", "MLH83", "MLHD3", "MLHH3", "MLKL3", "MLKR3", "MLKW3", "MLL23", "MLL63", "MLLA3", "MLLF3", "MLLK3"]], ["Sierra Blue", ["MLH73", "MLHC3", "MLHG3", "MLHL3", "MLKP3", "MLKV3", "MLL03", "MLL53", "MLL93", "MLLE3", "MLLJ3", "MLLN3"]], ["Silver", ["MLH53", "MLH93", "MLHE3", "MLHJ3", "MLKM3", "MLKT3", "MLKX3", "MLL33", "MLL73", "MLLC3", "MLLG3", "MLLL3"]]]],
  ["iPhone14,4", [["(PRODUCT)RED", ["MLDF3", "MLDL3", "MLDR3", "MLHQ3", "MLHW3", "MLJ23", "MLK33", "MLK83", "MLKE3"]], ["Blue", ["MLDG3", "MLDM3", "MLDT3", "MLHR3", "MLHX3", "MLJ33", "MLK43", "MLK93", "MLKF3"]], ["Green", ["MNF53", "MNF63", "MNF73", "MNF83", "MNF93", "MNFA3", "MNFF3", "MNFG3", "MNFH3"]], ["Midnight", ["MLDC3", "MLDH3", "MLDN3", "MLHM3", "MLHT3", "MLHY3", "MLK03", "MLK53", "MLKA3"]], ["Pink", ["MLDE3", "MLDK3", "MLDQ3", "MLHP3", "MLHV3", "MLJ13", "MLK23", "MLK73", "MLKD3"]], ["Starlight", ["MLDD3", "MLDJ3", "MLDP3", "MLHN3", "MLHU3", "MLJ03", "MLK13", "MLK63", "MLKC3"]]]],
  ["iPhone14,5", [["(PRODUCT)RED", ["MLDX3", "MLE33", "MLEA3", "MLMQ3", "MLN03", "MLN53", "MLPJ3", "MLQ93", "MLQF3"]], ["Blue", ["MLDY3", "MLE43", "MLEC3", "MLMT3", "MLN13", "MLN83", "MLPK3", "MLQA3", "MLQG3"]], ["Green", ["MNG93", "MNGA3", "MNGC3", "MNGD3", "MNGE3", "MNGF3", "MNGK3", "MNGL3", "MNGM3"]], ["Midnight", ["MLDU3", "MLE03", "MLE63", "MLML3", "MLN23", "MLPF3", "MLQ63", "MLQC3"]], ["Pink", ["MLDW3", "MLE23", "MLE93", "MLMN3", "MLMY3", "MLN43", "MLPH3", "MLQ83", "MLQE3"]], ["Starlight", ["MLDV3", "MLE13", "MLE73", "MLMM3", "MLMX3", "MLN33", "MLPG3", "MLQ73", "MLQD3"]]]],
  ["iPhone14,6", [["(PRODUCT)RED", ["MMWX3", "MMX13", "MMX43", "MMX73", "MMXA3", "MMXE3", "MMXH3", "MMXL3", "MMXP3", "MMYE3", "MMYH3", "MMYL3"]], ["Midnight", ["MMWV3", "MMWY3", "MMX23", "MMX53", "MMX83", "MMXC3", "MMXF3", "MMXJ3", "MMXM3", "MMYC3", "MMYF3", "MMYJ3"]], ["Starlight", ["MMWW3", "MMX03", "MMX33", "MMX63", "MMX93", "MMXD3", "MMXG3", "MMXK3", "MMXN3", "MMYD3", "MMYG3", "MMYK3"]]]],
  ["iPhone14,7", [["(PRODUCT)RED", ["MPV63", "MPV73", "MPVA3", "MPWE3", "MPWF3", "MPWH3", "MPXD3", "MPXE3", "MPXG3"]], ["Blue", ["MPVG3", "MPVH3", "MPVN3", "MPWL3", "MPWM3", "MPWP3", "MPXK3", "MPXL3", "MPXN3"]], ["Midnight", ["MPU93", "MPUA3", "MPUF3", "MPVU3", "MPVV3", "MPVX3", "MPWT3", "MPWU3", "MPWW3"]], ["Purple", ["MPUW3", "MPUX3", "MPV03", "MPW73", "MPW83", "MPWA3", "MPX63", "MPX73", "MPX93"]], ["Starlight", ["MPUJ3", "MPUN3", "MPUR3", "MPW13", "MPW23", "MPW43", "MPX03", "MPX13", "MPX33"]]]],
  ["iPhone14,8", [["(PRODUCT)RED", ["MQ393", "MQ3F3", "MQ3P3", "MQ3V3", "MQ413", "MQ473", "MQ513", "MQ573", "MQ5F3"]], ["Blue", ["MQ3A3", "MQ3G3", "MQ3Q3", "MQ3W3", "MQ423", "MQ493", "MQ523", "MQ583", "MQ5G3"]], ["Midnight", ["MQ353", "MQ3C3", "MQ3H3", "MQ3R3", "MQ3X3", "MQ433", "MQ4X3", "MQ533", "MQ593"]], ["Purple", ["MQ373", "MQ3E3", "MQ3K3", "MQ3U3", "MQ403", "MQ463", "MQ503", "MQ563", "MQ5E3"]], ["Starlight", ["MQ363", "MQ3D3", "MQ3J3", "MQ3T3", "MQ3Y3", "MQ443", "MQ4Y3", "MQ553", "MQ5D3"]]]],
  ["iPhone15,2", [["Deep Purple", ["MQ0D3", "MQ0E3", "MQ0G3", "MQ1C3", "MQ1D3", "MQ1F3", "MQ263", "MQ273", "MQ293", "MQ2Y3", "MQ303", "MQ323"]], ["Gold", ["MQ053", "MQ063", "MQ083", "MQ143", "MQ163", "MQ183", "MQ203", "MQ213", "MQ233", "MQ2R3", "MQ2T3", "MQ2V3"]], ["Silver", ["MPXY3", "MQ003", "MQ023", "MQ0W3", "MQ0X3", "MQ103", "MQ1R3", "MQ1U3", "MQ1W3", "MQ2K3", "MQ2L3", "MQ2N3"]], ["Space Black", ["MPXR3", "MPXT3", "MPXV3", "MQ0M3", "MQ0N3", "MQ0T3", "MQ1J3", "MQ1K3", "MQ1M3", "MQ2D3", "MQ2E3", "MQ2G3"]]]],
  ["iPhone15,3", [["Deep Purple", ["MQ863", "MQ8A3", "MQ8G3", "MQ8M3", "MQ8R3", "MQ8W3", "MQ913", "MQ953", "MQ9T3", "MQ9X3", "MQAM3", "MQC53"]], ["Gold", ["MQ853", "MQ893", "MQ8F3", "MQ8L3", "MQ8Q3", "MQ8V3", "MQ903", "MQ943", "MQ9R3", "MQ9W3", "MQAJ3", "MQC43"]], ["Silver", ["MQ843", "MQ883", "MQ8E3", "MQ8J3", "MQ8P3", "MQ8U3", "MQ8Y3", "MQ933", "MQ9Q3", "MQ9V3", "MQAH3", "MQC33"]], ["Space Black", ["MQ833", "MQ873", "MQ8D3", "MQ8H3", "MQ8N3", "MQ8T3", "MQ8X3", "MQ923", "MQ9P3", "MQ9U3", "MQAF3", "MQC23"]]]],
  ["iPhone16,1", [["Black Titanium", ["MTQ43", "MTQ83", "MTQD3", "MTQH3"]], ["Blue Titanium", ["MTQ73", "MTQC3", "MTQG3", "MTQL3"]], ["Natural Titanium", ["MTQ63", "MTQA3", "MTQF3", "MTQK3"]], ["White Titanium", ["MTQ53", "MTQ93", "MTQE3", "MTQJ3"]]]],
  ["iPhone17,1", [["Black Titanium", ["MYMV3", "MYN03", "MYN43", "MYN83", "MYND3", "MYNH3", "MYNM3", "MYNR3"]], ["Desert Titanium", ["MYMX3", "MYN23", "MYN63", "MYNA3", "MYNF3", "MYNK3", "MYNP3", "MYNW3"]], ["Natural Titanium", ["MYLR3", "MYLW3", "MYM43", "MYM83", "MYMY3", "MYN33", "MYN73", "MYNC3", "MYNG3", "MYNL3", "MYNQ3", "MYNX3"]], ["White Titanium", ["MYMW3", "MYN13", "MYN53", "MYN93", "MYNE3", "MYNJ3", "MYNN3", "MYNT3"]]]],
  ["iPhone17,2", [["Black Titanium", ["MYWG3", "MYWL3", "MYWQ3", "MYWV3", "MYX03", "MYX43"]], ["Desert Titanium", ["MYWJ3", "MYWN3", "MYWT3", "MYWX3", "MYX23", "MYX63"]], ["Natural Titanium", ["MYTQ3", "MYTX3", "MYW23", "MYWK3", "MYWP3", "MYWU3", "MYWY3", "MYX33", "MYX73"]], ["White Titanium", ["MYWH3", "MYWM3", "MYWR3", "MYWW3", "MYX13", "MYX53"]]]],
  ["iPhone17,3", [["Black", ["MYAP3", "MYDQ3", "MYEV3"]], ["Pink", ["MYAR3", "MYDT3", "MYEX3"]], ["Teal", ["MYAW3", "MYDV3", "MYF03"]], ["Ultramarine", ["MYAT3", "MYDU3", "MYEY3"]], ["White", ["MYAQ3", "MYDR3", "MYEW3"]]]],
  ["iPhone18,3", [["Black", ["MG464", "MG4E4", "MG674", "MG6D4", "MG6J4", "MG6P4", "MG6W4", "MG724"]], ["Lavender", ["MG494", "MG4J4", "MG6A4", "MG6G4", "MG6M4", "MG6U4", "MG704", "MG754"]], ["Mist Blue", ["MG484", "MG4H4", "MG694", "MG6F4", "MG6L4", "MG6T4", "MG6Y4", "MG744"]], ["Sage", ["MG4A4", "MG4Q4", "MG6C4", "MG6H4", "MG6N4", "MG6V4", "MG714", "MG764"]], ["White", ["MG474", "MG4F4", "MG684", "MG6E4", "MG6K4", "MG6Q4", "MG6X4", "MG734"]]]],
  ["iPhone18,4", [["Cloud White", ["MG194", "MG1G4", "MG1N4", "MG284", "MG2D4", "MG2H4", "MG2M4", "MG2T4", "MG2X4", "MG334", "MG394", "MG3E4"]], ["Light Gold", ["MG1A4", "MG1H4", "MG1P4", "MG294", "MG2E4", "MG2J4", "MG2N4", "MG2U4", "MG2Y4", "MG344", "MG3A4", "MG3F4"]], ["Sky Blue", ["MG1D4", "MG1J4", "MG1Q4", "MG2A4", "MG2F4", "MG2K4", "MG2P4", "MG2V4", "MG304", "MG364", "MG3C4", "MG3G4"]], ["Space Black", ["MG184", "MG1E4", "MG1L4", "MG274", "MG2C4", "MG2G4", "MG2L4", "MG2Q4", "MG2W4", "MG314", "MG374", "MG3D4"]]]],
  ["iPhone18,5", [["Black", ["MHRN4", "MHRR4", "MHRV4", "MHRY4", "MHU44", "MHU74"]], ["Soft Pink", ["MHRQ4", "MHRU4", "MHRX4", "MHU34", "MHU64", "MHUA4"]], ["White", ["MHRP4", "MHRT4", "MHRW4", "MHU04", "MHU54", "MHU94"]]]],
  ["iPhone19,2", [["Black", ["MJQ34", "MJQ74", "MJQC4", "MJQG4", "MJR54", "MJR94", "MJRF4", "MJRK4", "MJRP4", "MJRU4", "MJRY4", "MJT34", "MJT74", "MJTC4", "MJTG4", "MJTL4"]], ["Burgundy", ["MJQ54", "MJQ94", "MJQE4", "MJQJ4", "MJR74", "MJRD4", "MJRH4", "MJRM4", "MJRR4", "MJRW4", "MJT14", "MJT54", "MJT94", "MJTE4", "MJTJ4", "MJTN4"]], ["Glacier", ["MJQ64", "MJQA4", "MJQF4", "MJQK4", "MJR84", "MJRE4", "MJRJ4", "MJRN4", "MJRT4", "MJRX4", "MJT24", "MJT64", "MJTA4", "MJTF4", "MJTK4", "MJTP4"]], ["Silver", ["MJQ44", "MJQ84", "MJQD4", "MJQH4", "MJR64", "MJRC4", "MJRG4", "MJRL4", "MJRQ4", "MJRV4", "MJT04", "MJT44", "MJT84", "MJTD4", "MJTH4", "MJTM4"]]]],
  ["iPhone19,3", [["Black", ["MJW44", "MJW84", "MJWD4", "MJWH4"]], ["Burgundy", ["MJW64", "MJWA4", "MJWF4", "MJWK4"]], ["Glacier", ["MJW74", "MJWC4", "MJWG4", "MJWL4"]], ["Silver", ["MJW54", "MJW94", "MJWE4", "MJWJ4"]]]],
  ["iPhone19,4", [["Night Sky", ["MK1F4", "MK1H4", "MK1L4", "MK1R4", "MK254", "MK274", "MK294", "MK2C4", "MK2E4", "MK2G4", "MK2J4", "MK2L4", "MK2N4", "MK2Q4", "MK2U4", "MK2W4"]], ["Star White", ["MK1E4", "MK1G4", "MK1J4", "MK1Q4", "MK244", "MK264", "MK284", "MK2A4", "MK2D4", "MK2F4", "MK2H4", "MK2K4", "MK2M4", "MK2P4", "MK2T4", "MK2V4"]]]],
  ["iPhone19,7", [["Black", ["MJX54", "MJX94", "MJXE4", "MJXJ4", "MJXN4", "MJXT4", "MJXX4", "MJY24", "MJY64", "MJYA4", "MJYF4", "MJYK4"]], ["Burgundy", ["MJX74", "MJXC4", "MJXG4", "MJXL4", "MJXQ4", "MJXV4", "MJY04", "MJY44", "MJY84", "MJYD4", "MJYH4", "MJYM4"]], ["Glacier", ["MJX84", "MJXD4", "MJXH4", "MJXM4", "MJXR4", "MJXW4", "MJY14", "MJY54", "MJY94", "MJYE4", "MJYJ4", "MJYN4"]], ["Silver", ["MJX64", "MJXA4", "MJXF4", "MJXK4", "MJXP4", "MJXU4", "MJXY4", "MJY34", "MJY74", "MJYC4", "MJYG4", "MJYL4"]]]],
  ["iPhone2,1", [["Black", ["MB715", "MB717", "MB719", "MB735", "MB737", "MC131", "MC133", "MC135", "MC137", "MC139", "MC141", "MC143", "MC158", "MC555", "MC637", "MC640"]], ["White", ["MB716", "MB718", "MB736", "MB738", "MC132", "MC134", "MC136", "MC138", "MC140", "MC144", "MC160"]]]],
  ["iPhone3,1", [["Black", ["MC318", "MC319", "MC603", "MC605", "MC608", "MC610", "MD126", "MD127", "MD128"]], ["White", ["MC536", "MC537", "MC604", "MC606", "MC607", "MC609", "MC611", "MD196", "MD197", "MD198"]]]],
  ["iPhone3,2", [["Black", ["MD128", "ME798"]], ["White", ["ME799"]]]],
  ["iPhone3,3", [["Black", ["MC676", "MC678", "MD146", "MD439", "MD873", "ME639"]], ["White", ["MC677", "MC679", "MD200", "MD440", "MD874"]]]],
  ["iPhone4,1", [["Black", ["MC918", "MC919", "MC922", "MC923", "MD234", "MD235", "MD236", "MD241", "MD242", "MD243", "MD251", "MD254", "MD257", "MD258", "MD259", "MD261", "MD269", "MD270", "MD276", "MD278", "MD280", "MD377", "MD379", "MD381", "MD865", "ME259", "ME804", "MF257", "MF259", "MF261", "MF263", "MF265", "MF267", "MF269"]], ["White", ["MC920", "MC921", "MC924", "MC925", "MD237", "MD239", "MD240", "MD244", "MD245", "MD246", "MD260", "MD262", "MD271", "MD272", "MD277", "MD279", "MD281", "MD378", "MD380", "MD382", "MD866", "MD920", "ME805", "MF258", "MF260", "MF262", "MF264", "MF266", "MF268", "MF270"]]]],
  ["iPhone5,3", [["Blue", ["ME507", "ME531", "ME543", "MF136", "MF151"]], ["Green", ["ME496", "ME508", "ME544", "ME568", "MF137", "MF152"]], ["Pink", ["ME509", "ME533", "ME545", "MF133", "MF138", "MF153"]], ["White", ["ME493", "ME505", "ME541", "ME565", "MF134", "MF149"]], ["Yellow", ["ME506", "MF135", "MGF12"]]]],
  ["iPhone5,4", [["Blue", ["ME501", "ME555", "ME561", "MF156", "MF323", "MF333", "MG0T2", "MG1U2", "MG902"]], ["Green", ["ME502", "ME556", "MF095", "MF157", "MF324", "MF329", "MG912"]], ["Pink", ["ME503", "ME557", "MF158", "MF330", "MG922"]], ["White", ["ME499", "ME553", "MF154", "MF321", "MF326", "MG0Q2", "MG1Q2", "MG8X2"]], ["Yellow", ["ME554", "MF155", "MF322", "MF327", "MG0R2", "MG1R2", "MG8Y2"]]]],
  ["iPhone6,1", [["Gold", ["ME298", "ME301", "ME304", "ME307", "ME310", "ME313", "ME325", "ME328", "ME331", "ME334", "ME337", "ME340", "ME343", "ME346", "ME349"]], ["Silver", ["ME297", "ME300", "ME303", "ME306", "ME309", "ME312", "ME324", "ME327", "ME330", "ME333", "ME336", "ME339", "ME342", "ME345", "ME348", "ME436", "MF359"]], ["Space Gray", ["ME296", "ME299", "ME302", "ME305", "ME308", "ME311", "ME323", "ME326", "ME329", "ME332", "ME335", "ME338", "ME341", "ME344", "ME347", "MF384", "MF797"]]]],
  ["iPhone6,2", [["Gold", ["ME434", "ME437", "ME440", "MF354", "MF357", "MF360", "MF363", "MF398"]], ["Silver", ["ME433", "ME436", "ME439", "MF353", "MF356", "MF362"]], ["Space Gray", ["ME432", "ME435", "ME438", "MF352", "MF355", "MF358"]]]],
  ["iPhone7,1", [["Gold", ["MGAA2", "MGAF2", "MGAK2", "MGAN2", "MGAR2", "MGAW2", "MGC12", "MGC42", "MGC72", "MGCM2", "MGCQ2", "MGCU2", "MGCX2"]], ["Silver", ["MGA92", "MGAE2", "MGAJ2", "MGAM2", "MGAQ2", "MGAV2", "MGC02", "MGC32", "MGC62", "MGC92", "MGCL2", "MGCP2", "MGCT2"]], ["Space Gray", ["MGA82", "MGAC2", "MGAH2", "MGAL2", "MGAP2", "MGAU2", "MGAX2", "MGC22", "MGC52", "MGCK2", "MGCN2", "MGCR2"]]]],
  ["iPhone7,2", [["Gold", ["MG3D2", "MG3G2", "MG3L2", "MG492", "MG4E2", "MG4J2", "MG4Q2", "MG4V2", "MG502", "MG562", "MG5Y2", "MG622", "MG652", "MG6C2", "MG6J2", "MG842", "MQ3E2"]], ["Silver", ["MG3C2", "MG3F2", "MG3K2", "MG482", "MG4C2", "MG4H2", "MG4P2", "MG4X2", "MG552", "MG5C2", "MG5X2", "MG612", "MG642", "MG6A2", "MG6H2", "MG7W2", "MG822"]], ["Space Gray", ["MG3A2", "MG3E2", "MG3H2", "MG472", "MG4A2", "MG4F2", "MG4N2", "MG4R2", "MG4W2", "MG542", "MG5A2", "MG5H2", "MG5W2", "MG602", "MG632", "MG692", "MG6G2", "MQ3D2", "MQ462"]]]],
  ["iPhone8,1", [["Gold", ["MKQ72", "MKQC2", "MKQG2", "MKQL2", "MKQQ2", "MKQV2", "MKR12", "MKR52", "MKR92", "MKRE2", "MKRJ2", "MKRP2", "MKRW2", "MKT12", "MKT52", "MKT92", "MKTE2", "MKTJ2", "ML7E2", "ML7J2", "ML7N2", "MN0P2", "MN112", "MN172", "MN1K2", "MN1U2", "MN1Y2"]], ["Rose Gold", ["MKQ82", "MKQD2", "MKQH2", "MKQM2", "MKQR2", "MKQW2", "MKR22", "MKR62", "MKRA2", "MKRF2", "MKRK2", "MKRQ2", "MKRX2", "MKT22", "MKT62", "MKTA2", "MKTF2", "MKTK2", "ML7F2", "ML7K2", "ML7P2", "MN0V2", "MN122", "MN192", "MN1L2", "MN1V2", "MN202"]], ["Silver", ["MKQ62", "MKQA2", "MKQF2", "MKQK2", "MKQP2", "MKQU2", "MKQY2", "MKR42", "MKR82", "MKRD2", "MKRH2", "MKRM2", "MKRT2", "MKT02", "MKT42", "MKT82", "MKTD2", "MKTH2", "ML7D2", "ML7H2", "ML7M2", "MN0N2", "MN0X2", "MN162", "MN1G2", "MN1Q2", "MN1X2", "NKQJ2"]], ["Space Gray", ["MKQ52", "MKQ92", "MKQE2", "MKQJ2", "MKQN2", "MKQT2", "MKQX2", "MKR32", "MKR72", "MKRC2", "MKRG2", "MKRL2", "MKRR2", "MKRY2", "MKT32", "MKT72", "MKTC2", "MKTG2", "ML7C2", "ML7G2", "ML7L2", "MN0M2", "MN0W2", "MN132", "MN1E2", "MN1M2", "MN1W2"]]]],
  ["iPhone8,2", [["Gold", ["MKTN2", "MKTT2", "MKTX2", "MKU32", "MKU82", "MKUF2", "MKUN2", "MKUV2", "MKV12", "MKV62", "MKVD2", "MKVH2", "MKVQ2", "MKVX2", "MKW22", "MKW72", "MKWD2", "MKWH2", "ML6D2", "ML6H2", "ML6M2", "MN2X2"]], ["Rose Gold", ["MKTP2", "MKTU2", "MKTY2", "MKU52", "MKU92", "MKUG2", "MKUP2", "MKUW2", "MKV22", "MKV72", "MKVE2", "MKVJ2", "MKVU2", "MKVY2", "MKW82", "MKWE2", "ML6E2", "ML6J2", "ML6N2", "MN2Y2"]], ["Silver", ["MKTM2", "MKTR2", "MKTW2", "MKU22", "MKU72", "MKUE2", "MKUJ2", "MKUU2", "MKUY2", "MKV52", "MKV92", "MKVG2", "MKVP2", "MKVW2", "MKW12", "MKW62", "MKWC2", "MKWG2", "ML6C2", "ML6G2", "ML6L2"]], ["Space Gray", ["MKTL2", "MKTQ2", "MKTV2", "MKU12", "MKU62", "MKUD2", "MKUH2", "MKUQ2", "MKUX2", "MKV32", "MKV82", "MKVF2", "MKVN2", "MKVV2", "MKW02", "MKW52", "MKW92", "MKWF2", "ML642", "ML6A2", "ML6F2", "ML6K2", "MN2V2"]]]],
  ["iPhone8,4", [["Gold", ["MLXH2", "MLXK2", "MLXM2", "MLXP2", "MLXW2", "MLXY2", "MLY12", "MLY32", "MLY52", "MLY72", "MLY92", "MLYC2", "MP7V2", "MP802", "MP842", "MP882", "MP8D2", "MP8H2", "MP8M2", "MP8R2", "MP952", "MP992", "MP9E2", "MP9J2"]], ["Rose Gold", ["MLXJ2", "MLXL2", "MLXN2", "MLXQ2", "MLXX2", "MLY02", "MLY22", "MLY42", "MLY62", "MLY82", "MLYA2", "MLYD2", "MP7W2", "MP812", "MP852", "MP892", "MP8E2", "MP8J2", "MP8N2", "MP8T2", "MP962", "MP9A2", "MP9F2", "MP9K2"]], ["Silver", ["MLLM2", "MLLP2", "MLLV2", "MLLX2", "MLM02", "MLM32", "MLM52", "MLM72", "MLMC2", "MLME2", "MLMG2", "MLMJ2", "MP7U2", "MP7Y2", "MP832", "MP872", "MP8C2", "MP8G2", "MP8L2", "MP8Q2", "MP942", "MP982", "MP9D2", "MP9H2"]], ["Space Gray", ["MLLL2", "MLLN2", "MLLU2", "MLLW2", "MLLY2", "MLM22", "MLM42", "MLM62", "MLMA2", "MLMD2", "MLMF2", "MLMH2", "MP7T2", "MP7X2", "MP822", "MP862", "MP8A2", "MP8F2", "MP8K2", "MP8P2", "MP932", "MP972", "MP9C2", "MP9G2"]]]],
  ["iPhone9,1", [["(PRODUCT)RED", ["MPRH2", "MPRJ2", "MPRL2", "MPRM2", "MPRT2", "MPRU2", "MPRV2", "MPRW2"]], ["Black", ["MN8G2", "MN8L2", "MN8R2", "MNAC2", "MNAJ2", "MNAQ2", "MNAY2", "MNC32", "MNC82", "MNCE2", "MNCK2", "MNCQ2", "MNGQ2", "MNGX2"]], ["Gold", ["MN8J2", "MN8N2", "MN8U2", "MN992", "MNAE2", "MNAL2", "MNAV2", "MNC12", "MNC52", "MNCA2", "MNCG2", "MNCM2", "MNCT2", "MNH02"]], ["Jet Black", ["MN8Q2", "MN8W2", "MNAP2", "MNAX2", "MNC72", "MNCD2", "MNCP2", "MNCV2"]], ["Rose Gold", ["MN8K2", "MN8P2", "MN8V2", "MN9A2", "MNAF2", "MNAM2", "MNAW2", "MNC22", "MNC62", "MNCC2", "MNCJ2", "MNCN2", "MNCU2", "MNH12"]], ["Silver", ["MN8H2", "MN8M2", "MN8T2", "MN8Y2", "MN932", "MN982", "MNAD2", "MNAK2", "MNAU2", "MNC02", "MNC42", "MNC92", "MNCF2", "MNCL2", "MNCR2"]]]],
  ["iPhone9,2", [["(PRODUCT)RED", ["MPQV2", "MPQW2", "MPR02", "MPR12", "MPR52", "MPR62", "MPR92", "MPRA2"]], ["Black", ["MN482", "MN4E2", "MN5T2", "MN5Y2", "MN642", "MN692", "MN6F2", "MN6L2", "MNFP2", "MNFV2", "MNQH2", "MNR12", "MNR52", "MNR92", "MNRJ2"]], ["Gold", ["MN4A2", "MN4J2", "MN5V2", "MN612", "MN662", "MN6C2", "MN6H2", "MN6N2", "MNFR2", "MNQK2", "MNR32", "MNR72", "MNRC2", "MNRL2"]], ["Jet Black", ["MN4D2", "MN4L2", "MN5X2", "MN632", "MN682", "MN6E2", "MN6K2", "MN6Q2", "MQU22"]], ["Rose Gold", ["MN4C2", "MN4K2", "MN5W2", "MN622", "MN672", "MN6D2", "MN6J2", "MN6P2", "MNFT2", "MNFY2", "MNQL2", "MNR42", "MNR82", "MNRD2", "MNRM2"]], ["Silver", ["MN492", "MN4F2", "MN5U2", "MN602", "MN652", "MN6A2", "MN6G2", "MN6M2", "MNFQ2", "MNQJ2", "MNR22", "MNR62", "MNRA2", "MNRK2"]]]],
  ["iPhone9,3", [["(PRODUCT)RED", ["MPRN2", "MPRP2", "MPRQ2", "MPRR2"]], ["Black", ["MN8X2", "MN922", "MN972", "MN9D2", "MN9H2", "MN9N2", "MN9U2", "MN9Y2", "MNA62"]], ["Gold", ["MN902", "MN942", "MN9F2", "MN9K2", "MN9Q2", "MN9W2", "MNA32", "MNA82"]], ["Jet Black", ["MN962", "MN9C2", "MN9M2", "MN9T2", "MNA52", "MNAA2", "MQTR2", "MQTX2"]], ["Rose Gold", ["MN912", "MN952", "MN9G2", "MN9L2", "MN9R2", "MN9X2", "MNA42", "MNA92"]], ["Silver", ["MN8Y2", "MN9E2", "MN9J2", "MN9P2", "MN9V2", "MNA02", "MNA72"]]]],
  ["iPhone9,4", [["(PRODUCT)RED", ["MPQW2", "MPQY2", "MPR72", "MPR82"]], ["Black", ["MN4M2", "MN4W2", "MN522", "MN592", "MN5G2", "MN5M2", "MNQM2", "MNQR2", "MNQW2"]], ["Gold", ["MN4Q2", "MN4Y2", "MN552", "MN5D2", "MN5J2", "MN5P2", "MNQP2", "MNQU2", "MNQY2"]], ["Jet Black", ["MN4V2", "MN512", "MN572", "MN5F2", "MN5L2", "MN5R2"]], ["Rose Gold", ["MN4U2", "MN562", "MN5E2", "MN5K2", "MN5Q2", "MNQQ2", "MNQV2", "MNR02"]], ["Silver", ["MN4P2", "MN4X2", "MN502", "MN532", "MN5C2", "MN5H2", "MN5N2", "MNQN2", "MNQT2", "MNQX2"]]]],
  ["iPod1,1", [["Black", ["MA623", "MA624", "MA627", "MA628", "MA839", "MB376"]]]],
  ["iPod2,1", [["Black", ["MB525", "MB528", "MB529", "MB531", "MB532", "MB533", "MB534", "MC086"]]]],
  ["iPod3,1", [["Black", ["MC008", "MC011"]]]],
  ["iPod4,1", [["Black", ["MC540", "MC544", "MC547", "ME178"]], ["White", ["MD057", "MD058", "MD059", "ME179"]]]],
  ["iPod5,1", [["(PRODUCT)RED", ["MD749", "MD750", "MGG72"]], ["Blue", ["MD717", "MD718", "MGG32"]], ["Pink", ["MC903", "MC904", "MGFY2"]], ["Space Gray", ["ME978", "ME979", "MGG82"]], ["Yellow", ["MD714", "MD715", "MGG12"]]]],
  ["iPod7,1", [["(PRODUCT)RED", ["MKH82", "MKHN2", "MKJ22", "MKWW2"]], ["Blue", ["MKH22", "MKHE2", "MKHV2", "MKWP2"]], ["Gold", ["MKH02", "MKHC2", "MKHT2", "MKWM2"]], ["Pink", ["MKGW2", "MKGX2", "MKHQ2", "MKWK2"]], ["Silver", ["MKH42", "MKHJ2", "MKHX2", "MKWR2"]], ["Space Gray", ["MKH62", "MKHL2", "MKJ02", "MKWU2"]]]],
  ["iPod9,1", [["(PRODUCT)RED", ["MVHX2", "MVJ72", "MVJF2"]], ["Blue", ["MVHU2", "MVJ32", "MVJC2"]], ["Gold", ["MVHT2", "MVJ22", "MVJ92"]], ["Pink", ["MVHR2", "MVHY2", "MVJ82"]], ["Silver", ["MVHV2", "MVJ52", "MVJD2"]], ["Space Gray", ["MVHW2", "MVJ62", "MVJE2"]]]],
];
const swatchesByProduct = new Map();
for (const [products, swatches] of swatchGroups) {
  for (const product of products) swatchesByProduct.set(product, swatches);
}

const skusByProduct = new Map();
for (const [product, finishes] of skuGroups) {
  const finishBySku = new Map();
  for (const [name, skus] of finishes) {
    for (const sku of skus) finishBySku.set(sku, name);
  }
  skusByProduct.set(product, finishBySku);
}
