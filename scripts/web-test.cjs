const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');
const vm = require('node:vm');

const source = fs.readFileSync(path.join(__dirname, '..', 'web', 'js', 'app.js'), 'utf8');

function makePage(protocol, fetchImpl) {
  const elements = new Map();
  function element(id) {
    if (!elements.has(id)) {
      elements.set(id, {
        id, innerHTML: '', textContent: '', value: '', style: {}, children: [],
        classList: { add() {}, remove() {} }, appendChild(child) { this.children.push(child); }
      });
    }
    return elements.get(id);
  }
  let ready;
  const document = {
    body: { prepend(child) { this.banner = child; } },
    addEventListener(name, fn) { if (name === 'DOMContentLoaded') ready = fn; },
    createElement(tag) { return { tag, textContent: '', onclick: null }; },
    getElementById: element,
    querySelector(selector) { return selector === '#nodes_tbody td' ? element('first-cell') : null; }
  };
  const context = {
    document, location: { protocol, search: '', reload() {} },
    fetch: fetchImpl,
    URLSearchParams,
    setTimeout() { return 1; }, clearTimeout() {},
    Math, console
  };
  vm.runInNewContext(source, context, { filename: 'app.js' });
  return { elements, document, ready: () => ready() };
}

test('hosted health failure shows service unavailable without demo results', async () => {
  const calls = [];
  const page = makePage('https:', async (url) => {
    calls.push(url);
    throw new Error('offline');
  });

  await page.ready();

  assert.deepEqual(calls, ['/api/health']);
  assert.match(page.elements.get('nodes_tbody').innerHTML, /Service unavailable\. No checks have been run\./);
  assert.equal(page.elements.get('first-cell').children.length, 1);
  assert.equal(page.document.body.banner, undefined);
  assert.doesNotMatch(page.elements.get('nodes_tbody').innerHTML, /result_at1/);
});

test('file URL starts the local simulated demo without calling the backend', async () => {
  let called = false;
  const page = makePage('file:', async () => { called = true; throw new Error('unexpected'); });

  await page.ready();

  assert.equal(called, false);
  assert.equal(page.document.body.banner.textContent, 'Demo Mode — Simulated Results');
  assert.match(page.elements.get('nodes_tbody').innerHTML, /result_at1/);
});
