const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');

const sourcePath = path.join(__dirname, '..', 'docs', 'models', 'models.js');
const source = fs.readFileSync(sourcePath, 'utf8');
const script = `globalThis.module = { exports: {} };\nglobalThis.process = { env: { ASHLINE_MODELS_TEST: '1' } };\n${source}\nglobalThis.__ashlineTest = { ...globalThis.module.exports, getEntries: () => modelEntries, getPack: () => pack };`;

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

function createHarness(model) {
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
    location: { href: 'https://ashline.test/models/?model=openai/model&calls=10&in=100&out=10&cache=50', get pathname() { return new URL(this.href).pathname; }, get search() { return new URL(this.href).search; }, get hash() { return new URL(this.href).hash; } },
    history,
    isSecureContext: false,
    setTimeout,
  };
  const pack = { schema_version: '1', currency: 'USD', pack_version: 'test', generated_at: '2026-12-26T00:00:00Z', models: model };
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
    fetch: async () => ({ ok: true, json: async () => pack }),
    navigator: {},
  };
  context.__testPack = pack;
  context.fetch = async () => ({ ok: true, json: async () => context.__testPack });
  vm.runInNewContext(script, context, { filename: sourcePath });
  return { api: context.__ashlineTest, getElement, window, elements, context };
}

const dataset = {
  'openai/model': {
    provider: 'openai', input_per_1m: 10, output_per_1m: 20,
    cached_input_per_1m: 1, supports_prompt_caching: true,
    canonical_model: 'shared-model', supports_tool_calling: true,
    supports_structured_outputs: true, supports_reasoning: true,
    reasoning_effort_levels: ['low', 'high'], max_context_tokens: 200000,
    min_cache_tokens: 1024, status: 'active', region_scope: 'global',
    downgrade_candidates: [],
  },
  'together/model': {
    provider: 'together', input_per_1m: 2, output_per_1m: 4, cached_input_per_1m: 2,
    canonical_model: 'shared-model', supports_prompt_caching: false,
    supports_batch: true, batch_discount_pct: 50, region_scope: 'regional',
  },
  'bedrock/model': {
    provider: 'bedrock', input_per_1m: 8, output_per_1m: 18,
    cached_input_per_1m: 3, supports_prompt_caching: true,
    canonical_model: 'shared-model',
  },
  'anthropic/deprecated': {
    provider: 'anthropic', input_per_1m: 0.1, output_per_1m: 0.2,
    canonical_model: 'retired', status: 'deprecated',
  },
};

async function main() {
  const harness = createHarness(dataset);
  const { api, getElement } = harness;
  api.initElements();
  const cachedTraffic = api.estimateMonthlyCost(dataset['openai/model'], 100000, 20000, 0.5);
  assert.equal(cachedTraffic, 0.95, 'caching prices apply to cached input traffic');
  const uncachedModel = { ...dataset['together/model'], supports_prompt_caching: false };
  const uncachedProviderCost = api.estimateMonthlyCost(uncachedModel, 100000, 20000, 0.5);
  assert.equal(uncachedProviderCost, 0.28, 'a cached rate is only applied when the provider advertises caching support');
  assert.equal(api.entryCanonicalId(['openai/model', dataset['openai/model']]), 'shared-model');

  api.setTestData({ schema_version: '1', currency: 'USD', pack_version: 'test', models: dataset });
  getElement('calls').value = '10';
  getElement('avgIn').value = '10000';
  getElement('avgOut').value = '2000';
  getElement('cachePct').value = '50';
  getElement('modelSelect').value = 'openai/model';
  api.updateCalculator();
  const comparison = getElement('providerComparison');
  const rows = getElement('providerComparisonRows');
  assert.equal(comparison.hidden, false, 'shared model providers should render comparison');
  assert.equal(rows.children.length, 3, 'comparison only includes entries sharing exact canonical id');
  assert.ok(rows.children.some((row) => row.children[0].textContent.includes('Together AI')));
  const together = rows.children.find((row) => row.children[0].textContent.includes('Together AI'));
  assert.equal(together.children[1].textContent, '$0.28');
  assert.ok(together.children[3].children.some((badge) => badge.textContent === 'No caching'));
  assert.ok(rows.children.every((row) => !row.children[0].textContent.includes('deprecated')));

  api.setTestData({ schema_version: '1', currency: 'USD', models: {
    'cloud/current': { provider: 'bedrock', input_per_1m: 10, output_per_1m: 20, canonical_model: 'cloud-model', supports_prompt_caching: false },
    'vertex/cloud-model': { provider: 'vertex', input_per_1m: 5, output_per_1m: 10, canonical_model: 'cloud-model', supports_prompt_caching: false },
    'azure/cloud-model': { provider: 'azure', input_per_1m: 6, output_per_1m: 12, canonical_model: 'cloud-model', supports_prompt_caching: false },
  } });
  getElement('modelSelect').value = 'cloud/current';
  api.updateCalculator();
  assert.equal(getElement('providerComparisonRows').children.length, 3, 'cloud-hosted model variants compare by canonical id');
  getElement('avgIn').value = '20000';
  api.updateCalculator();
  assert.match(getElement('providerComparisonRows').children[0].children[1].textContent, /\$/);
  assert.match(harness.window.location.href, /in=20000/);
  api.setTestData({ schema_version: '1', currency: 'USD', models: dataset });
  getElement('modelSelect').value = 'openai/model';
  api.updateCalculator();

  const capabilities = getElement('modelCapabilities').children.map((badge) => badge.textContent);
  assert.ok(capabilities.includes('Context: 200K'));
  assert.ok(capabilities.includes('Min cache: 1,024 tok'));
  assert.ok(capabilities.includes('Tools'));
  assert.ok(capabilities.includes('JSON Schema'));
  assert.ok(capabilities.includes('Reasoning: low/high'));
  assert.ok(capabilities.includes('Region: global'));

  api.setTestData({ schema_version: '1', currency: 'USD', models: {
    'openai/gpt-4o': { provider: 'openai', input_per_1m: 3, output_per_1m: 6, canonical_model: 'deprecated-family', status: 'deprecated' },
    'vertex/gpt-4o': { provider: 'vertex', input_per_1m: 2, output_per_1m: 4, canonical_model: 'deprecated-family', status: 'active' },
    'azure/gpt-4o': { provider: 'azure', input_per_1m: 2.5, output_per_1m: 5, canonical_model: 'deprecated-family', status: 'active' },
  } });
  getElement('modelSelect').value = 'openai/gpt-4o';
  getElement('calls').value = '1';
  getElement('avgIn').value = '1000';
  getElement('avgOut').value = '100';
  getElement('cachePct').value = '0';
  api.updateCalculator();
  assert.equal(getElement('providerComparisonRows').children.length, 2, 'deprecated provider entries are omitted from comparison');
  assert.ok(getElement('providerComparisonRows').children.every((row) => row.children[2].textContent.includes('No baseline (deprecated)')));

  api.setTestData({ schema_version: '1', currency: 'USD', models: {
    'source/current': { provider: 'source', input_per_1m: 10, output_per_1m: 20, supports_prompt_caching: true, cached_input_per_1m: 1, min_cache_tokens: 1024, downgrade_candidates: ['candidate/small'], supports_tool_calling: true },
    'candidate/small': { provider: 'source', input_per_1m: 1, output_per_1m: 2, max_context_tokens: 4096, supports_tool_calling: false },
  } });
  getElement('modelSelect').value = 'source/current';
  getElement('calls').value = '1';
  getElement('avgIn').value = '512';
  getElement('avgOut').value = '10';
  getElement('cachePct').value = '0';
  api.updateCalculator();
  assert.equal(getElement('tierOne').children.length, 1, 'cache suggestions respect minimum-cache threshold');
  assert.equal(getElement('tierTwo').children[0].textContent, 'No cheaper downgrade candidate is listed for this model.', 'candidate lacking used tools is excluded');

  api.setTestData({ schema_version: '1', currency: 'USD', models: {
    'source/large-context': { provider: 'source', input_per_1m: 10, output_per_1m: 20, downgrade_candidates: ['candidate/small-context'] },
    'candidate/small-context': { provider: 'source', input_per_1m: 1, output_per_1m: 2, max_context_tokens: 4096 },
  } });
  getElement('modelSelect').value = 'source/large-context';
  getElement('avgIn').value = '8192';
  api.updateCalculator();
  assert.equal(getElement('tierTwo').children[0].textContent, 'No cheaper downgrade candidate is listed for this model.', 'candidate smaller than average input context is excluded');

  api.setTestData({ schema_version: '1', currency: 'USD', models: {
    'openai/without-reasoning': { provider: 'openai', input_per_1m: 1, output_per_1m: 2, supports_prompt_caching: true },
    'together/without-reasoning': { provider: 'together', input_per_1m: 1, output_per_1m: 2, supports_prompt_caching: true },
  } });

  getElement('filterCaching').checked = true;
  getElement('filterTools').checked = false;
  getElement('filterStructured').checked = false;
  getElement('filterReasoning').checked = false;
  api.renderPricingTable();
  assert.equal(getElement('pricingRows').children.length, 1, 'caching filter keeps only caching-capable entries');
  getElement('filterCaching').checked = false;
  getElement('filterTools').checked = true;
  api.renderPricingTable();
  assert.equal(getElement('pricingRows').children.length, 1, 'tool filter only includes models that declare tool support');
  getElement('filterTools').checked = false;
  getElement('filterReasoning').checked = true;
  api.renderPricingTable();
  assert.equal(getElement('pricingRows').children.length, 1, 'reasoning filter uses explicit support declarations across updated dataset');
  getElement('filterReasoning').checked = false;
  getElement('filterCaching').checked = false;
  api.setTestData({ schema_version: '1', currency: 'USD', models: {
    'openai/unsupported-cache': { provider: 'openai', input_per_1m: 10, output_per_1m: 1, cached_input_per_1m: 0.1, supports_prompt_caching: false },
    'together/no-cache-rate': { provider: 'together', input_per_1m: 10, output_per_1m: 1, supports_prompt_caching: false },
  } });
  getElement('filterTools').checked = false;
  api.renderPricingTable();
  assert.equal(getElement('pricingRows').children.length, 1, 'filter reset returns all matching models for the selected provider');
  const currentCostWithoutCaching = api.estimateMonthlyCost({ ...dataset['openai/model'], supports_prompt_caching: false }, 100000, 20000, 0.5);
  assert.equal(currentCostWithoutCaching, 1.4, 'even when a cache rate is present, unsupported caching bills at the full input rate');
  getElement('modelSelect').value = 'openai/model';
  getElement('calls').value = '10';
  getElement('avgIn').value = '10000';
  getElement('avgOut').value = '2000';
  getElement('cachePct').value = '50';
  api.setTestData({ schema_version: '1', currency: 'USD', models: dataset });
  api.updateCalculator();

  assert.match(harness.window.location.href, /model=openai%2Fmodel/);
  assert.match(harness.window.location.href, /cache=50/);

  api.setTestData({ schema_version: '1', currency: 'USD', models: {
    'gpt-4o': { provider: 'openai', input_per_1m: 2.5, output_per_1m: 10, canonical_model: 'gpt-4o' },
    'gpt-4o-2024-08-06': { provider: 'openai', input_per_1m: 2.5, output_per_1m: 10, canonical_model: 'gpt-4o' },
    'gpt-4o-2024-11-20': { provider: 'openai', input_per_1m: 2.5, output_per_1m: 10, canonical_model: 'gpt-4o' },
    'azure/gpt-4o': { provider: 'azure', input_per_1m: 2.5, output_per_1m: 10, canonical_model: 'gpt-4o', region_scope: 'global' },
    'azure/eu.gpt-4o': { provider: 'azure', input_per_1m: 2.75, output_per_1m: 11, canonical_model: 'gpt-4o', region_scope: 'regional' },
  } });
  getElement('modelSelect').value = 'gpt-4o';
  api.updateCalculator();
  assert.equal(getElement('providerComparisonRows').children.length, 3, 'same-provider dated snapshots are deduplicated while distinct regions stay separate');

  api.setTestData({ schema_version: '1', currency: 'USD', models: {
    'gpt-4o-mini': { provider: 'openai', input_per_1m: 0.15, output_per_1m: 0.6, canonical_model: 'gpt-4o-mini', status: 'deprecated', deprecated_at: '2027-01-14' },
  } });
  getElement('modelSelect').value = 'gpt-4o-mini';
  api.updateCalculator();
  assert.equal(getElement('tierOne').children.length, 1, 'deprecated model renders a Tier 1 migration notice card');
  assert.ok(getElement('tierOne').children[0].children[0].children[0].textContent.includes('Migrate deprecated model · gpt-4o-mini'));
  assert.ok(getElement('tierOne').children[0].children[0].children[1].textContent.includes('2027-01-14'));

  console.log('models calculator tests passed');
}

main().catch((error) => {
  console.error(error);
  process.exitCode = 1;
});
