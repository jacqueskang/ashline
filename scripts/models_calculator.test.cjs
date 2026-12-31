const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');
const { execFileSync } = require('node:child_process');

const root = path.join(__dirname, '..');
const wasmPath = path.join(root, 'site/models/ashline.wasm');
const runtimePath = path.join(root, 'site/models/wasm_exec.js');
const sourcePath = path.join(root, 'site/models/models.js');
const packPath = path.join(root, 'site/intel/v1/models.json');

class Element {
  constructor(id = '') {
    this.id = id;
    this.value = '';
    this.textContent = '';
    this.hidden = false;
    this.checked = false;
    this.disabled = false;
    this.children = [];
    this.dataset = {};
    this.attributes = {};
    this.listeners = {};
    this.className = '';
    this.classList = { add() {}, remove() {} };
    this.style = {};
  }
  replaceChildren(...children) { this.children = children; }
  append(...children) { this.children.push(...children); }
  addEventListener(name, callback) { this.listeners[name] = callback; }
  setAttribute(name, value) { this.attributes[name] = value; }
  getAttribute(name) { return this.attributes[name]; }
  scrollIntoView() {}
  select() {}
  remove() {}
  closest() { return null; }
}

function createHarness(ashlineWasm) {
  const elements = new Map();
  const getElement = (id) => {
    if (!elements.has(id)) elements.set(id, new Element(id));
    return elements.get(id);
  };
  const document = {
    readyState: 'loading',
    getElementById: getElement,
    createElement: (tag) => new Element(tag),
    createDocumentFragment: () => new Element('fragment'),
    querySelector: () => ({ replaceChildren() {}, append() {} }),
    querySelectorAll: () => [],
    addEventListener() {},
    body: new Element('body'),
  };
  const history = { replaceState(_state, _title, url) { window.location.href = new URL(url, window.location.href).href; } };
  const window = {
    location: { href: 'https://ashline.test/models/?calls=10&in=100&out=10&cache=50', get pathname() { return new URL(this.href).pathname; }, get search() { return new URL(this.href).search; }, get hash() { return new URL(this.href).hash; } },
    history,
    isSecureContext: false,
    setTimeout,
  };
  const context = {
    console,
    document,
    window,
    URL,
    URLSearchParams,
    Intl,
    Number,
    Math,
    Object,
    Array,
    Set,
    Map,
    String,
    fetch: async () => ({ ok: true, text: async () => JSON.stringify(context.__pack) }),
    navigator: {},
    ashlineWasm,
  };
  vm.runInNewContext(`globalThis.module = { exports: {} }; globalThis.process = { env: { ASHLINE_MODELS_TEST: '1' } }; ${fs.readFileSync(sourcePath, 'utf8')} globalThis.__ashlineTest = globalThis.module.exports;`, context, { filename: sourcePath });
  return { api: context.__ashlineTest, getElement, window, context };
}

async function loadRealWasm() {
  if (!fs.existsSync(wasmPath) || !fs.existsSync(runtimePath)) {
    execFileSync(path.join(root, 'scripts/build_wasm.sh'), [], { cwd: root, stdio: 'inherit' });
  }
  const runtimeSource = fs.readFileSync(runtimePath, 'utf8');
  const runtimeContext = vm.createContext({
    require,
    fs,
    performance: require('node:perf_hooks').performance,
    crypto: require('node:crypto').webcrypto,
    TextEncoder: require('node:util').TextEncoder,
    TextDecoder: require('node:util').TextDecoder,
    setTimeout,
    clearTimeout,
    console,
  });
  runtimeContext.WebAssembly = WebAssembly;
  vm.runInContext(`${runtimeSource}; globalThis.go = new Go();`, runtimeContext, { filename: runtimePath });
  const bytes = fs.readFileSync(wasmPath);
  const { instance } = await vm.runInContext(`WebAssembly.instantiate(new Uint8Array(${JSON.stringify([...bytes])}), go.importObject)`, runtimeContext);
  void runtimeContext.go.run(instance);
  await new Promise((resolve, reject) => {
    const deadline = Date.now() + 5000;
    const wait = () => runtimeContext.ashlineWasm ? resolve() : Date.now() > deadline ? reject(new Error('WASM startup timed out')) : setTimeout(wait, 5);
    wait();
  });
  return runtimeContext.ashlineWasm;
}

async function main() {
  const wasm = await loadRealWasm();
  const rawPack = fs.readFileSync(packPath, 'utf8');
  const pack = JSON.parse(rawPack);
  assert.equal(wasm.loadPack(rawPack).ok, true);

  const cacheResult = JSON.parse(wasm.evaluate(JSON.stringify({ model: 'gpt-4o', calls: 10, avg_in: 10000, avg_out: 2000, cache_pct: 50 })));
  assert.equal(cacheResult.breakdown.total_in, 100000);
  assert.ok(cacheResult.breakdown.total_usd > 0);
  const comparisonResult = JSON.parse(wasm.evaluate(JSON.stringify({ model: 'deepinfra/kimi-k3', calls: 10, avg_in: 10000, avg_out: 2000, cache_pct: 50 })));
  assert.ok(comparisonResult.provider_comparison.length > 1);
  assert.ok(!cacheResult.tier_one.concat(cacheResult.tier_two).some((rec) => ['excessive_retries', 'cross_provider_switch'].includes(rec.rule_id)));

  const large = JSON.parse(wasm.evaluate(JSON.stringify({ model: 'deepinfra/kimi-k3', calls: 100000000, avg_in: 1000, avg_out: 100, cache_pct: 0 })));
  assert.equal(large.breakdown.total_in, 100000000000);
  assert.ok(Number.isFinite(large.breakdown.total_usd));
  const largeCached = JSON.parse(wasm.evaluate(JSON.stringify({ model: 'azure/gpt-4o', calls: 1, avg_in: 100000000000000, avg_out: 0, cache_pct: 50 })));
  assert.ok(Number.isFinite(largeCached.breakdown.cached_usd));

  const harness = createHarness(wasm);
  const { api, getElement, window } = harness;
  api.initElements();
  harness.context.__pack = pack;
  getElement('calls').value = '10';
  getElement('avgIn').value = '10000';
  getElement('avgOut').value = '2000';
  getElement('cachePct').value = '50';
  getElement('modelSelect').value = 'deepinfra/kimi-k3';
  api.setTestData(pack, rawPack);
  api.updateCalculator();
  assert.equal(getElement('totalIn').textContent, '100K tokens');
  assert.match(window.location.href, /model=deepinfra%2Fkimi-k3/);

  const collectText = (node) => {
    if (!node) return '';
    return [node.textContent || '', ...(node.children || []).map(collectText)].join(' ');
  };

  getElement('modelSelect').value = 'gpt-4o-mini';
  getElement('calls').value = '100';
  getElement('avgIn').value = '4000';
  getElement('avgOut').value = '100';
  api.updateCalculator();
  const deprecatedRecommendation = getElement('tierOne').children.find((card) => {
    const content = collectText(card);
    return content.includes('Migrate deprecated model') && content.includes('ASH102');
  });
  assert.ok(deprecatedRecommendation);
  assert.ok(deprecatedRecommendation.children[0].children[0].children.every((node) => node.textContent !== 'Deprecated'));

  const deepseek = Object.keys(pack.models).find((id) => id.includes('deepseek-r1-0528') && id.startsWith('together/'));
  if (deepseek) {
    const response = JSON.parse(wasm.evaluate(JSON.stringify({ model: deepseek, calls: 100000, avg_in: 4000, avg_out: 1000, cache_pct: 0 })));
    assert.ok(response.breakdown.total_usd > 0);
  }

  const reasoningModel = Object.keys(pack.models).find((id) => {
    const spec = pack.models[id];
    return spec?.supports_reasoning === true && Array.isArray(spec.reasoning_effort_levels) && spec.reasoning_effort_levels.length >= 2;
  });
  assert.ok(reasoningModel, 'expected at least one reasoning model with effort levels in models.json');
  const reasoningResult = JSON.parse(wasm.evaluate(JSON.stringify({
    model: reasoningModel,
    calls: 50000,
    avg_in: 4000,
    avg_out: 800,
    cache_pct: 0,
    reasoning_pct: 85,
    reasoning_effort: 'high',
  })));
  assert.ok(reasoningResult.breakdown.reasoning_output_usd > 0);
  const overthinking = reasoningResult.tier_two.find((rec) => rec.rule_id === 'overthinking_effort');
  assert.ok(overthinking, `expected overthinking_effort recommendation for ${reasoningModel}`);
  assert.equal(overthinking.rule_code, 'ASH202');
  assert.ok(!overthinking.title.includes('(unattributed)'));
  assert.ok(!overthinking.detail.includes('(unattributed)'));

  const longCtxPack = JSON.parse(rawPack);
  longCtxPack.models['long-ctx-test'] = {
    provider: 'google',
    tier: 'flagship',
    input_per_1m: 1.25,
    output_per_1m: 10,
    release_date: '2026-06-15',
    status: 'deprecated',
    deprecated_date: '2027-01-15',
    long_context_threshold_tokens: 200000,
    long_context_input_per_1m: 2.5,
    long_context_output_per_1m: 15,
    lossless_replacement: 'gpt-4o',
    downgrade_candidates: ['gpt-4o-mini'],
  };
  const findBySwitchModel = (node, target) => {
    if (!node) return null;
    if (node.dataset && node.dataset.switchModel === target) return node;
    for (const child of node.children || []) {
      const found = findBySwitchModel(child, target);
      if (found) return found;
    }
    return null;
  };
  api.setTestData(longCtxPack, JSON.stringify(longCtxPack));
  getElement('modelSelect').value = 'long-ctx-test';
  getElement('calls').value = '100';
  getElement('avgIn').value = '250000';
  getElement('avgOut').value = '1000';
  api.updateCalculator();
  assert.equal(getElement('modelDetailsPanel').hidden, false);
  assert.equal(getElement('modelDetailsTitle').textContent, 'Current model');
  assert.ok(getElement('modelDetailsSubtitle').textContent.includes('long-ctx-test'));
  assert.equal(getElement('modelStatusBadge').textContent, 'Deprecated');
  const detailsText = collectText(getElement('modelDetailsBody'));
  assert.ok(detailsText.includes('2026-06-15'));
  assert.ok(detailsText.includes('2027-01-15'));
  assert.ok(detailsText.includes('$2.50'));
  assert.ok(detailsText.includes('$15.00'));
  assert.ok(detailsText.includes('Long-context tier'));
  assert.match(getElement('modelPriceHint').textContent, /Long-context tier active/);
  const longCtxEval = JSON.parse(wasm.evaluate(JSON.stringify({
    model: 'long-ctx-test',
    calls: 100,
    avg_in: 250000,
    avg_out: 1000,
    cache_pct: 0,
  })));
  assert.ok(longCtxEval.tier_one.some((rec) => rec.rule_id === 'long_context_tier_cliff' && rec.rule_code === 'ASH106'));

  // Clicking a lossless_replacement button switches the selected model and updates details.
  const upgradeBtn = findBySwitchModel(getElement('modelDetailsBody'), 'gpt-4o');
  assert.ok(upgradeBtn, 'expected clickable button for lossless_replacement gpt-4o');
  assert.equal(typeof upgradeBtn.listeners.click, 'function');
  upgradeBtn.listeners.click();
  assert.equal(getElement('modelSelect').value, 'gpt-4o');
  assert.equal(getElement('modelDetailsTitle').textContent, 'Current model');
  assert.ok(getElement('modelDetailsSubtitle').textContent.includes('gpt-4o'));

  // Active models keep their status in the selected-model panel.
  const activeModel = Object.keys(longCtxPack.models).find((id) => longCtxPack.models[id]?.status !== 'deprecated');
  assert.ok(activeModel, 'expected at least one active model in pack');
  getElement('modelSelect').value = activeModel;
  getElement('avgIn').value = '4000';
  api.updateCalculator();
  assert.equal(getElement('modelStatusBadge').textContent, 'Active');

  console.log('models calculator real WASM tests passed');
}

main().catch((error) => {
  console.error(error);
  process.exitCode = 1;
});
