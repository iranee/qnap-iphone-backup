import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
import vm from 'node:vm';

const read = name => fs.readFileSync(new URL('../webui/' + name, import.meta.url), 'utf8');
const app = read('js/app.js'), workflow = read('js/workflow.js'), css = read('css/app.css');

function rowFunction() {
  const line = app.split('\n').find(text => text.startsWith('const row='));
  assert.ok(line, '找不到行组件');
  const context = vm.createContext({ esc: value => String(value), ic: name => `<i>${name}</i>` });
  vm.runInContext(line + '\nglobalThis.row=row;', context);
  return context.row;
}

const rule = selector => {
  const at = css.indexOf(selector + '{');
  assert.notEqual(at, -1, '找不到样式规则 ' + selector);
  return css.slice(at + selector.length + 1, css.indexOf('}', at));
};

test('保存位置的三处值行都标成最多两行', () => {
  assert.match(app, /row\(T\('保存位置'\),\{v:esc\(c\.storage\?\.displayLabel\|\|t\('尚未选择'\)\),a:'store',c:'two',/);
  const inSheets = workflow.match(/row\(T\('保存位置'\),\{[^}]*\}\)/g) || [];
  assert.equal(inSheets.length, 2);
  for (const text of inSheets) assert.match(text, /,c:'two'\}\)$/);
});

test('行组件只在指定时附加样式类，其余行的标记不变', () => {
  const row = rowFunction();
  assert.equal(row('保存位置', { v: '卷 / 目录', c: 'two' }), '<div class="rw two" ><div class="rx ">保存位置</div><span class="rv">卷 / 目录</span></div>');
  assert.equal(row('备份模式', { v: '保留多个版本' }), '<div class="rw" ><div class="rx ">备份模式</div><span class="rv">保留多个版本</span></div>');
  assert.match(row('保存位置', { v: '卷', a: 'store', c: 'two' }), /^<div class="rw tap two" data-a="store" role="button" tabindex="0">/);
});

test('两行样式让值向左占满剩余宽度并限制在两行以内', () => {
  const value = rule('.rw.two>.rv');
  for (const part of ['flex:1 1 auto', 'min-width:0', 'max-width:none', 'word-break:break-all', 'display:-webkit-box', '-webkit-box-orient:vertical', '-webkit-line-clamp:2', 'overflow:hidden']) {
    assert.ok(value.split(';').includes(part), '值缺少 ' + part);
  }
  const title = rule('.rw.two>.rx');
  for (const part of ['flex:0 1 auto', 'min-width:auto', 'word-break:keep-all']) assert.ok(title.split(';').includes(part), '标题缺少 ' + part);
  assert.ok(css.indexOf('.rw.two>.rv{') > css.indexOf('.rv{color:var(--t2);text-align:right;max-width:55%;overflow-wrap:anywhere}'), '两行规则要排在通用值样式之后');
  assert.equal(css.split('.rw.two').length - 1, 2);
});
