const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');

const root = path.join(__dirname, '..');
const sourcePath = path.join(root, 'docs/compare/compare.js');
const packPath = path.join(root, 'cli/internal/intel/snapshot.v1.json');

class Element {
  constructor(id = '') {
    this.id = id; this.tagName = id; this.value = ''; this.textContent = ''; this.hidden = false; this.checked = false;
    this.children = []; this.dataset = {}; this.attributes = {}; this.listeners = {};
    this.className = ''; this.classList = { add() {}, remove() {} }; this.options = []; this.colSpan = 1;
  }
  append(...items) {
    this.children.push(...items);
    for (const item of items) if (item?.tagName === 'option') this.options.push(item);
  }
  prepend(...items) { this.children.unshift(...items); }
  replaceChildren(...items) { this.children = items; }
  addEventListener(name, callback) { this.listeners[name] = callback; }
  setAttribute(name, value) { this.attributes[name] = value; }
  getAttribute(name) { return this.attributes[name]; }
  querySelector(selector) {
    if (selector === 'thead') return this.thead;
    if (selector === 'tbody') return this.tbody;
    return this.children.find((child) => `#${child.id}` === selector) || null;
  }
  querySelectorAll() { return []; }
  get lastElementChild() { return this.children.at(-1); }
}

function createHarness(startUrl = 'https://ashline.test/compare/') {
  const elements = new Map();
  const getElement = (id) => { if (!elements.has(id)) elements.set(id, new Element(id)); return elements.get(id); };
  const ratioButtons = ['3:1', '10:1', '1:1', '1:3'].map((ratio) => { const button = new Element('button'); button.dataset.ratio = ratio; return button; });
  const matrix = getElement('compareMatrix'); matrix.thead = new Element('thead'); matrix.tbody = new Element('tbody');
  matrix.querySelector = (selector) => selector === 'thead' ? matrix.thead : selector === 'tbody' ? matrix.tbody : null;
  const document = {
    readyState: 'loading', getElementById: getElement, createElement: (tag) => new Element(tag), createTextNode: (text) => ({ tagName: '#text', textContent: text }),
    querySelectorAll: (selector) => selector === '[data-ratio]' ? ratioButtons : [], addEventListener() {},
  };
  const window = {
    location: { href: startUrl, get pathname() { return new URL(this.href).pathname; }, get search() { return new URL(this.href).search; }, get hash() { return new URL(this.href).hash; } },
    history: { replaceState(_state, _title, url) { window.location.href = new URL(url, window.location.href).href; } },
  };
  const context = { document, window, URL, URLSearchParams, Intl, Number, Math, Object, Array, Set, Map, String, console, process: { env: { ASHLINE_COMPARE_TEST: '1' } }, module: { exports: {} } };
  vm.runInNewContext(fs.readFileSync(sourcePath, 'utf8'), context, { filename: sourcePath });
  return { api: context.module.exports, document, getElement, window };
}

const pack = JSON.parse(fs.readFileSync(packPath, 'utf8'));
function sampleSpec(overrides = {}) {
  return { provider: 'openai', tier: 'flagship', input_per_1m: 4, output_per_1m: 12, supports_prompt_caching: true, cached_input_per_1m: 1, ...overrides };
}

function main() {
  const harness = createHarness();
  const { api } = harness;
  const spec = sampleSpec();
  assert.equal(api.computeBlended(spec, '3:1', 0), 6);
  assert.equal(api.computeBlended(spec, '10:1', 0), (10 / 11) * 4 + (1 / 11) * 12);
  assert.equal(api.computeBlended(spec, '1:1', 0), 8);
  assert.equal(api.computeBlended(spec, '1:3', 0), 10);
  assert.equal(api.computeBlended(spec, '3:1', 50), 4.875);
  assert.equal(api.computeBlended(spec, '1:1', 50), 7.25);
  assert.equal(api.computeBlended(sampleSpec({ supports_prompt_caching: false }), '3:1', 80), 6);
  const cacheWriteExcluded = api.computeBlended({ ...sampleSpec(), cache_write_per_1m: 99 }, '3:1', 0);
  assert.equal(cacheWriteExcluded, 6, 'cache writes are not included in blended price');

  const deprecated = Object.entries(pack.models).find(([, model]) => model.status === 'deprecated');
  assert.ok(deprecated, 'snapshot should include deprecated models');
  api.setTestData(pack);
  const filterHarness = createHarness();
  const filterApi = filterHarness.api;
  filterApi.setTestData(pack); filterApi.initElements();
  filterApi.populateProviders();
  filterHarness.getElement('tableProvider').value = 'all'; filterHarness.getElement('tableTier').value = 'all';
  assert.ok(!filterApi.filteredEntries().some(([id]) => id === deprecated[0]));
  filterHarness.getElement('filterDeprecated').checked = true;
  assert.ok(filterApi.filteredEntries().some(([id]) => id === deprecated[0]));
  filterHarness.getElement('filterDeprecated').checked = false;
  filterHarness.getElement('filterCaching').checked = true;
  assert.ok(filterApi.filteredEntries().every(([, model]) => model.supports_prompt_caching === true));
  filterHarness.getElement('filterCaching').checked = false;
  filterHarness.getElement('filterBatch').checked = true;
  assert.ok(filterApi.filteredEntries().every(([, model]) => model.supports_batch === true));
  filterHarness.getElement('filterBatch').checked = false;
  filterHarness.getElement('filterReasoning').checked = true;
  assert.ok(filterApi.filteredEntries().every(([, model]) => model.supports_reasoning === true));
  filterHarness.getElement('filterReasoning').checked = false;
  filterHarness.getElement('filterTools').checked = true;
  assert.ok(filterApi.filteredEntries().every(([, model]) => model.supports_tool_calling === true));
  filterHarness.getElement('filterTools').checked = false;
  filterHarness.getElement('filterStructured').checked = true;
  assert.ok(filterApi.filteredEntries().every(([, model]) => model.supports_structured_outputs === true));
  filterHarness.getElement('filterStructured').checked = false;
  filterHarness.getElement('filterDirectOnly').checked = true;
  assert.ok(filterApi.filteredEntries().every(([, model]) => filterApi.isDirectProvider(model.provider)));

  const dom = createHarness(); const domApi = dom.api;
  domApi.setTestData(pack); domApi.initElements();
  const ids = Object.keys(pack.models).filter((id) => Number.isFinite(pack.models[id].input_per_1m) && Number.isFinite(pack.models[id].output_per_1m));
  const fifthId = ids.find((id) => !ids.slice(0, 4).includes(id));
  assert.ok(ids.length >= 5);
  const flagshipIds = domApi.quickCompareIds('flagship');
  assert.ok(flagshipIds.length >= 2 && flagshipIds.length <= 3);
  assert.ok(new Set(flagshipIds.map((id) => pack.models[id].provider)).size === flagshipIds.length, 'quick comparisons sample distinct direct providers');
  domApi.setSelected(ids.slice(0, 2));
  assert.equal(dom.getElement('compareMatrixWrap').hidden, false);
  domApi.setSelected(ids.slice(0, 4));
  assert.equal(domApi.getState().selected.length, 4);
  domApi.selectFromTable(fifthId, true);
  assert.equal(domApi.getState().selected.length, 4, 'selecting a fifth model is ignored');
  domApi.renderModelTable();
  const fifthRow = dom.getElement('modelRows').children.find((row) => row.children?.[1]?.children?.[0]?.textContent === fifthId);
  assert.ok(fifthRow, `model table should render ${fifthId}`);
  assert.equal(fifthRow.children[0].children[0].disabled, true, 'unchecked compare checkbox is disabled at the selection limit');
  const identical = createHarness();
  const identicalApi = identical.api;
  const identicalPack = { schema_version: '1', models: { first: sampleSpec(), second: sampleSpec({ provider: 'openai' }) } };
  identicalApi.setTestData(identicalPack); identicalApi.initElements(); identicalApi.setSelected(['first', 'second']);
  identicalApi.setDiffOnly(true);
  assert.ok(!identical.getElement('compareMatrix').tbody.children.some((row) => row.className === 'group-row' && row.children?.[0]?.textContent === 'Overview'));

  const multiHost = Object.values(pack.models).find((model) => model.canonical_model && Object.values(pack.models).filter((candidate) => candidate.canonical_model === model.canonical_model).length >= 2);
  assert.ok(multiHost, 'snapshot should include multi-host canonical models');
  const hostsHarness = createHarness(); const hostsApi = hostsHarness.api; hostsApi.setTestData(pack); hostsApi.initElements(); hostsApi.compareHosts(multiHost.canonical_model);
  const expectedHosts = Object.entries(pack.models).filter(([, model]) => model.canonical_model === multiHost.canonical_model).sort((a, b) => hostsApi.computeBlended(a[1]) - hostsApi.computeBlended(b[1])).slice(0, 4).map(([id]) => id);
  assert.deepEqual([...hostsApi.getState().selected], expectedHosts);
  assert.equal(new Set(hostsApi.compareProviders(multiHost.canonical_model)).size, hostsApi.compareProviders(multiHost.canonical_model).length);

  const deprecatedId = deprecated[0];
  const urlHarness = createHarness(`https://ashline.test/compare/?models=${encodeURIComponent(`${ids[0]},${deprecatedId}`)}&ratio=10%3A1&cache=50`);
  const urlApi = urlHarness.api; urlApi.setTestData(pack); urlApi.initElements();
  urlApi.populateProviders();
  urlHarness.getElement('tableTier').value = 'all';
  urlApi.restoreUrlState();
  assert.deepEqual([...urlApi.getState().selected], [ids[0], deprecatedId]);
  assert.equal(urlApi.getState().ratioKey, '10:1');
  assert.equal(urlApi.getState().cachePct, 50);
  urlHarness.getElement('filterBatch').checked = true;
  urlApi.syncUrl();
  const sharedUrl = new URL(urlHarness.window.location.href);
  assert.equal(sharedUrl.searchParams.get('models'), `${ids[0]},${deprecatedId}`);
  assert.equal(sharedUrl.searchParams.get('ratio'), '10:1');
  assert.equal(sharedUrl.searchParams.get('cache'), '50');
  assert.equal(sharedUrl.searchParams.get('batch'), '1');

  // Anchor-model competitor matching & cloud hosts table tests.
  const anchorHarness = createHarness('https://ashline.test/compare/?base=claude-opus-5-6');
  const anchorApi = anchorHarness.api;
  anchorApi.setTestData(pack); anchorApi.initElements(); anchorApi.populateProviders();
  anchorApi.restoreUrlState();
  const comps = anchorApi.findSameTierCompetitors('claude-opus-5-6');
  assert.ok(comps.length >= 1 && comps.length <= 3, 'should return up to 3 same-tier competitors');
  assert.ok(comps.every((id) => pack.models[id].provider !== 'anthropic'));
  assert.ok(comps.every((id) => pack.models[id].tier === pack.models['claude-opus-5-6'].tier));
  assert.ok(comps.every((id) => pack.models[id].status !== 'deprecated'));
  assert.ok(comps.every((id) => anchorApi.isDirectProvider(pack.models[id].provider)));
  assert.equal(new Set(comps.map((id) => pack.models[id].provider)).size, comps.length, 'distinct providers');
  assert.equal(anchorApi.getState().selected[0], 'claude-opus-5-6');

  // Core providers (openai, google) are prioritized for claude-sonnet-5-6, and native models beat third-party hosted ones.
  const sonnetComps = anchorApi.findSameTierCompetitors('claude-sonnet-5-6');
  const sonnetProviders = sonnetComps.map((id) => pack.models[id].provider);
  assert.ok(sonnetProviders.includes('openai'), `expected openai in claude-sonnet-5-6 comps, got ${sonnetComps.join(', ')}`);
  assert.ok(sonnetProviders.includes('google'), `expected google in claude-sonnet-5-6 comps, got ${sonnetComps.join(', ')}`);
  assert.ok(!sonnetComps.includes('zai-glm-5-4'), `should not pick third-party hosted zai-glm-5-4 when mistral-large-4 exists, got ${sonnetComps.join(', ')}`);
  anchorApi.renderMatrix();
  const headerCells = anchorHarness.getElement('compareMatrix').thead.children[0].children;
  assert.equal(headerCells[1].className, 'matrix-col-anchor');
  assert.equal(headerCells[1].children[0].textContent, 'YOUR MODEL');
  assert.ok(headerCells[2].children[0].textContent.match(/cheaper|pricier|Same price/));

  // Price diff badge edge cases.
  assert.equal(anchorApi.priceDiffBadge(sampleSpec({ input_per_1m: 4, output_per_1m: 12 }), sampleSpec({ input_per_1m: 4, output_per_1m: 12 })).label, 'Same price');
  assert.equal(anchorApi.priceDiffBadge(sampleSpec({ input_per_1m: 2, output_per_1m: 6 }), sampleSpec({ input_per_1m: 4, output_per_1m: 12 })).label, '-50% cheaper');
  assert.equal(anchorApi.priceDiffBadge(sampleSpec({ input_per_1m: 5, output_per_1m: 15 }), sampleSpec({ input_per_1m: 4, output_per_1m: 12 })).label, '+25% pricier');

  // Cloud hosts table renders for multi-host canonical models.
  const multiHostId = Object.keys(pack.models).find((id) => pack.models[id].canonical_model === multiHost.canonical_model);
  hostsApi.selectAnchorModel(multiHostId);
  assert.equal(hostsHarness.getElement('cloudHostsSection').hidden, false);
  assert.ok(hostsHarness.getElement('cloudHostsRows').children.length >= 2);

  console.log('compare page unit tests passed');
}

main();