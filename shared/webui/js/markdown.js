const ENTITIES = {'&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;'};
const escapeHTML = text => text.replace(/[&<>"']/g, character => ENTITIES[character]);

const FENCE = /^\s*```/;
const HEADING = /^(#{1,3})[ \t]+(.+?)(?:[ \t]+#+)?[ \t]*$/;
const RULE = /^\s*(?:-{3,}|\*{3,}|_{3,})\s*$/;
const QUOTE = /^\s*&gt; ?/;
const BULLET = /^\s*[-*+][ \t]+(.*)$/;
const NUMBER = /^\s*\d{1,9}[.)][ \t]+(.*)$/;
const startsBlock = line => [FENCE, HEADING, RULE, QUOTE, BULLET, NUMBER].some(rule => rule.test(line));

const bold = text => text.replace(/\*\*([^*\n]+)\*\*/g, '<strong>$1</strong>');

function inline(text) {
  const held = [];
  const hold = html => `\u0000${held.push(html) - 1}\u0000`;
  text = text.replace(/`([^`\n]+)`/g, (_, code) => hold(`<code>${code}</code>`));
  text = text.replace(/!?\[([^\]\n]+)\]\((https?:\/\/[^\s()\u0000]+)\)/gi, (_, label, url) => hold(`<a href="${url}" target="_blank" rel="noopener noreferrer">${bold(label)}</a>`));
  text = bold(text);
  while (/\u0000\d+\u0000/.test(text)) text = text.replace(/\u0000(\d+)\u0000/g, (_, index) => held[index]);
  return text;
}

function blocks(lines, shift) {
  const out = [];
  for (let i = 0; i < lines.length;) {
    const line = lines[i];
    if (!line.trim()) { i++; continue; }
    if (FENCE.test(line)) {
      const code = [];
      for (i++; i < lines.length && !FENCE.test(lines[i]); i++) code.push(lines[i]);
      i++;
      out.push(`<pre><code>${code.join('\n')}</code></pre>`);
      continue;
    }
    const heading = HEADING.exec(line);
    if (heading) {
      const level = Math.min(6, heading[1].length + shift);
      out.push(`<h${level}>${inline(heading[2])}</h${level}>`);
      i++;
      continue;
    }
    if (RULE.test(line)) { out.push('<hr>'); i++; continue; }
    if (QUOTE.test(line)) {
      const quoted = [];
      for (; i < lines.length && QUOTE.test(lines[i]); i++) quoted.push(lines[i].replace(QUOTE, ''));
      out.push(`<blockquote>${blocks(quoted, shift)}</blockquote>`);
      continue;
    }
    const list = BULLET.test(line) ? ['ul', BULLET] : NUMBER.test(line) ? ['ol', NUMBER] : null;
    if (list) {
      const items = [];
      for (; i < lines.length && list[1].test(lines[i]); i++) items.push(`<li>${inline(list[1].exec(lines[i])[1])}</li>`);
      out.push(`<${list[0]}>${items.join('')}</${list[0]}>`);
      continue;
    }
    const text = [];
    for (; i < lines.length && lines[i].trim() && !startsBlock(lines[i]); i++) text.push(lines[i].trim());
    out.push(`<p>${inline(text.join('\n'))}</p>`);
  }
  return out.join('');
}

export function renderMarkdown(source, shift = 0) {
  const text = escapeHTML(String(source ?? '').replace(/\u0000/g, '').replace(/\r\n?/g, '\n'));
  return blocks(text.split('\n'), Math.max(0, Math.min(3, Number(shift) || 0)));
}
