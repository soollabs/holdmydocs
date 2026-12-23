// Run with: node --test test/ui/oauth.test.cjs
const { test } = require('node:test');
const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');
const { hmdT } = require('./strings.cjs');
const source = readFileSync(path.join(__dirname, '../../internal/web/web/static/oauth.js'), 'utf8');
const components = require('../../internal/web/web/static/components.js');

function consentFixture() {
  const state = { scope: true, admin: false, all: false, selected: false };
  const approve = { disabled: true };
  const validation = {}, namespaces = {}, warning = {}, checkbox = {}, events = {};
  const list = { querySelectorAll: () => [checkbox] };
  const form = {
    querySelector(selector) {
      if (selector === 'button[value="approve"]') return approve;
      if (selector === 'input[name="scope"]:checked') return state.scope || state.admin ? {} : null;
      if (selector === 'input[name="scope"][value="admin"]:checked') return state.admin ? {} : null;
      if (selector === 'input[name="namespace_mode"]:checked') return { value: state.all ? 'all' : 'selected' };
      if (selector === 'input[name="namespace"]:checked') return state.selected ? {} : null;
      throw Error(selector);
    },
    addEventListener(event, callback) { events[event] = callback; }
  };
  const nodes = {
    'oauth-consent-form': form, 'oauth-consent-validation': validation,
    'oauth-namespace-access': namespaces, 'oauth-admin-warning': warning, 'oauth-namespace-list': list
  };
  vm.runInNewContext(source, { window: { HMDComponents: components, hmdT }, document: { getElementById: id => nodes[id], querySelectorAll: () => [] } });
  function submit(value) {
    let prevented = false;
    events.submit({ submitter: value ? { value } : null, preventDefault() { prevented = true; } });
    return prevented;
  }
  return { state, approve, validation, namespaces, warning, checkbox, list, change: events.change, submit };
}

test('consent needs actions and explicit namespace access; denial is always available', () => {
  const f = consentFixture();
  assert.equal(f.approve.disabled, true);
  assert.equal(f.submit('approve'), true);
  assert.equal(f.submit(null), true);
  assert.equal(f.submit('deny'), false);
  f.state.selected = true;
  f.change();
  assert.equal(f.approve.disabled, false);
  assert.equal(f.submit('approve'), false);
  f.state.scope = false;
  f.change();
  assert.equal(f.approve.disabled, true);
  assert.equal(f.submit('deny'), false);
});

test('all namespaces hides inactive choices and restores them when narrowed', () => {
  const f = consentFixture();
  f.state.all = true;
  f.change();
  assert.equal(f.approve.disabled, false);
  assert.equal(f.list.hidden, true);
  assert.equal(f.checkbox.disabled, true);
  f.state.all = false;
  f.change();
  assert.equal(f.approve.disabled, true);
  assert.equal(f.list.hidden, false);
  assert.equal(f.checkbox.disabled, false);
});

test('removing administrator access never silently grants all namespaces', () => {
  const f = consentFixture();
  f.state.admin = true;
  f.change();
  assert.equal(f.approve.disabled, false);
  assert.equal(f.namespaces.hidden, true);
  assert.equal(f.warning.hidden, false);
  assert.match(f.validation.textContent, /unrestricted/);
  f.state.admin = false;
  f.change();
  assert.equal(f.state.all, false);
  assert.equal(f.namespaces.hidden, false);
  assert.equal(f.warning.hidden, true);
  assert.equal(f.approve.disabled, true);
});

test('per-namespace role selectors enable only for checked namespaces when write scope is selected', () => {
  const state = { scope: true, write: true, admin: false, all: false, checked: new Set(['notes']) };
  const approve = { disabled: true };
  const validation = {}, namespaces = {}, warning = {}, events = {};
  const notesSelect = { dataset: { namespaceRole: 'notes' }, disabled: true };
  const workSelect = { dataset: { namespaceRole: 'work' }, disabled: true };
  const list = {
    querySelectorAll(selector) {
      if (selector === 'input') return [];
      if (selector === 'select[data-namespace-role]') return [notesSelect, workSelect];
      if (selector === 'input[name="namespace"]:checked') return Array.from(state.checked).map(value => ({ value }));
      return [];
    }
  };
  const form = {
    querySelector(selector) {
      if (selector === 'button[value="approve"]') return approve;
      if (selector === 'input[name="scope"]:checked') return state.scope ? {} : null;
      if (selector === 'input[name="scope"][value="admin"]:checked') return state.admin ? {} : null;
      if (selector === 'input[name="scope"][value="write"]:checked') return state.write ? {} : null;
      if (selector === 'input[name="namespace_mode"]:checked') return { value: state.all ? 'all' : 'selected' };
      if (selector === 'input[name="namespace"]:checked') return state.checked.size ? {} : null;
      throw Error(selector);
    },
    addEventListener(event, callback) { events[event] = callback; }
  };
  const nodes = {
    'oauth-consent-form': form, 'oauth-consent-validation': validation,
    'oauth-namespace-access': namespaces, 'oauth-admin-warning': warning, 'oauth-namespace-list': list
  };
  vm.runInNewContext(source, { window: { HMDComponents: components, hmdT }, document: { getElementById: id => nodes[id], querySelectorAll: () => [] } });
  assert.equal(notesSelect.disabled, false);
  assert.equal(workSelect.disabled, true);
  state.write = false;
  events.change();
  assert.equal(notesSelect.disabled, true);
});

for (const mode of ['available', 'denied', 'absent']) {
  test(`credential copy handles ${mode} clipboard without retaining a second secret`, async () => {
    const events = {}, status = {}, copied = [];
    const input = { value: 'synthetic-credential', focus() { this.focused = true; }, select() { this.selected = true; } };
    const button = { hidden: true, dataset: { oauthCopy: 'credential' }, addEventListener(name, callback) { events[name] = callback; } };
    vm.runInNewContext(source, {
      window: { HMDComponents: components, hmdT },
      document: {
        getElementById: id => id === 'credential' ? input : null,
        querySelector: () => status,
        querySelectorAll: selector => selector === '.oauth-page details' ? [] : [button]
      },
      navigator: {
        clipboard: mode === 'absent' ? undefined : { writeText: async value => {
          if (mode === 'denied') throw Error('denied');
          copied.push(value);
        } }
      }
    });
    assert.equal(button.hidden, false);
    await events.click();
    if (mode === 'available') assert.deepEqual(copied, [input.value]);
    else {
      assert.equal(input.focused, true);
      assert.equal(input.selected, true);
    }
    assert.equal(status.textContent.includes(input.value), false);
  });
}
