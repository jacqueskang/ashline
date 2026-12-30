(() => {
  'use strict';

  const DATA_URL = '../intel/v1/models.json';
  const MAX_COMPARE = 4;
  const POPULAR_ANCHORS = ['claude-sonnet-5-6', 'claude-opus-5-6', 'gpt-5.6', 'gemini-3.8-flash'];
  const CORE_PROVIDERS = new Set(['openai', 'anthropic', 'google']);
  const PROVIDER_PREFIXES = {
    anthropic: ['claude'],
    openai: ['gpt', 'o1', 'o3', 'o4', 'chatgpt'],
    google: ['gemini', 'gemma'],
    deepseek: ['deepseek'],
    mistral: ['mistral', 'ministral', 'magistral', 'codestral', 'devstral', 'pixtral'],
    xai: ['grok'],
    moonshotai: ['kimi'],
  };
  const FOREIGN_ONLY_PREFIXES = ['zai-', 'llama', 'qwen'];
  const SPECIALIZED_VARIANT_RE = /(?:-healthcare|-preview|-translate|deep-research)/i;
  const DIRECT_EXCLUDED = new Set(['bedrock', 'vertex', 'azure', 'openrouter', 'deepinfra', 'fireworks', 'together']);
  const RATIO_SHARES = { '3:1': [0.75, 0.25], '10:1': [10 / 11, 1 / 11], '1:1': [0.5, 0.5], '1:3': [0.25, 0.75] };
  const providerNames = {
    alibaba: 'Alibaba (Qwen)', anthropic: 'Anthropic', azure: 'Microsoft Foundry',
    bedrock: 'Amazon Bedrock', deepinfra: 'DeepInfra', deepseek: 'DeepSeek',
    fireworks: 'Fireworks', google: 'Google', groq: 'Groq', meta: 'Meta',
    mistral: 'Mistral', moonshotai: 'Moonshot AI', openai: 'OpenAI',
    openrouter: 'OpenRouter', together: 'Together AI', vertex: 'Google Vertex AI', xai: 'xAI',
  };
  const elements = {};
  let pack = null;
  let entries = [];
  let selected = [];
  let ratioKey = '3:1';
  let cachePct = 0;
  let diffOnly = false;
  let batchOnly = false;
  let sortAscending = true;

  function byId(id) {
    const node = document.getElementById(id);
    if (!node) throw new Error(`Missing comparison element: ${id}`);
    return node;
  }
  function text(node, value) { node.textContent = value; }
  function providerLabel(id) { return providerNames[id] || id || '—'; }
  function hasPrices(spec) { return Number.isFinite(spec?.input_per_1m) && Number.isFinite(spec?.output_per_1m); }
  function hasCacheDiscount(spec) { return spec.supports_prompt_caching === true && Number.isFinite(spec.cached_input_per_1m); }
  function computeBlended(spec, key = ratioKey, pct = cachePct) {
    const [inShare, outShare] = RATIO_SHARES[key] || RATIO_SHARES['3:1'];
    const cacheSupported = hasCacheDiscount(spec);
    const c = cacheSupported ? Math.min(90, Math.max(0, Number(pct) || 0)) / 100 : 0;
    const effectiveIn = (1 - c) * spec.input_per_1m + c * (cacheSupported ? spec.cached_input_per_1m : spec.input_per_1m);
    return inShare * effectiveIn + outShare * spec.output_per_1m;
  }
  function money(value) {
    if (!Number.isFinite(value)) return '—';
    return new Intl.NumberFormat('en-US', { style: 'currency', currency: 'USD', maximumFractionDigits: value < 1 ? 4 : 2 }).format(value);
  }
  function compact(value) {
    if (!Number.isFinite(value)) return '—';
    return `${new Intl.NumberFormat('en-US', { notation: 'compact', maximumFractionDigits: 1 }).format(value)} tokens`;
  }
  function isDirectProvider(provider) { return !DIRECT_EXCLUDED.has(provider); }
  function isSpecializedVariant(id) { return SPECIALIZED_VARIANT_RE.test(id); }
  function isThirdPartyHostedOnDirect(provider, id) {
    const lower = id.toLowerCase();
    if (FOREIGN_ONLY_PREFIXES.some((pfx) => lower.startsWith(pfx))) return true;
    for (const [owner, prefixes] of Object.entries(PROVIDER_PREFIXES)) {
      if (owner === provider) continue;
      if (prefixes.some((pfx) => lower === pfx || lower.startsWith(`${pfx}-`) || lower.startsWith(`${pfx}.`))) {
        return true;
      }
    }
    return false;
  }
  function priceDiffBadge(targetSpec, anchorSpec) {
    const base = computeBlended(anchorSpec);
    const val = computeBlended(targetSpec);
    if (!Number.isFinite(base) || base <= 0 || !Number.isFinite(val)) return null;
    const pct = ((val - base) / base) * 100;
    if (Math.abs(pct) < 0.5) return { label: 'Same price', cls: 'badge-same' };
    if (pct < 0) return { label: `${Math.round(pct)}% cheaper`, cls: 'badge-cheaper' };
    return { label: `+${Math.round(pct)}% pricier`, cls: 'badge-pricier' };
  }
  function findSameTierCompetitors(anchorId, limit = MAX_COMPARE - 1) {
    const anchor = pack?.models?.[anchorId];
    if (!anchor || limit <= 0) return [];
    const anchorBlended = computeBlended(anchor);
    const pickBest = (pool) => {
      const byProvider = new Map();
      for (const item of pool) {
        const [id, spec] = item;
        const existing = byProvider.get(spec.provider);
        if (!existing) { byProvider.set(spec.provider, item); continue; }
        const [exId, exSpec] = existing;
        const nativeA = !isThirdPartyHostedOnDirect(spec.provider, id);
        const nativeB = !isThirdPartyHostedOnDirect(exSpec.provider, exId);
        if (nativeA !== nativeB) {
          if (nativeA) byProvider.set(spec.provider, item);
          continue;
        }
        const relA = spec.release_date || '';
        const relB = exSpec.release_date || '';
        if (relA !== relB) {
          if (relA > relB) byProvider.set(spec.provider, item);
          continue;
        }
        const diffA = Math.abs(computeBlended(spec) - anchorBlended);
        const diffB = Math.abs(computeBlended(exSpec) - anchorBlended);
        if (diffA < diffB || (diffA === diffB && id.localeCompare(exId, 'en-US') < 0)) {
          byProvider.set(spec.provider, item);
        }
      }
      return [...byProvider.values()].sort((a, b) => computeBlended(a[1]) - computeBlended(b[1]) || a[0].localeCompare(b[0], 'en-US'));
    };
    const rankAndPick = (reps) => {
      const core = reps.filter(([, spec]) => CORE_PROVIDERS.has(spec.provider));
      const others = reps.filter(([, spec]) => !CORE_PROVIDERS.has(spec.provider));
      return [...core, ...others].slice(0, limit).sort((a, b) => computeBlended(a[1]) - computeBlended(b[1]) || a[0].localeCompare(b[0], 'en-US'));
    };
    const eligible = entries.filter(([id, spec]) =>
      id !== anchorId &&
      spec.tier === anchor.tier &&
      spec.provider !== anchor.provider &&
      isDirectProvider(spec.provider) &&
      spec.status !== 'deprecated' &&
      !spec.lossless_replacement
    );
    const generalReps = pickBest(eligible.filter(([id]) => !isSpecializedVariant(id)));
    let chosen = rankAndPick(generalReps);
    if (chosen.length < limit) {
      const usedProviders = new Set(chosen.map(([, spec]) => spec.provider));
      const fallback = rankAndPick(pickBest(eligible.filter(([, spec]) => !usedProviders.has(spec.provider))));
      for (const item of fallback) {
        if (chosen.length >= limit) break;
        chosen.push(item);
      }
      chosen.sort((a, b) => computeBlended(a[1]) - computeBlended(b[1]) || a[0].localeCompare(b[0], 'en-US'));
    }
    return chosen.map(([id]) => id);
  }
  function defaultAnchorModel() {
    for (const candidate of POPULAR_ANCHORS) {
      if (pack?.models?.[candidate] && hasPrices(pack.models[candidate])) return candidate;
    }
    const directActive = entries.find(([, spec]) => spec.status !== 'deprecated' && isDirectProvider(spec.provider));
    return directActive?.[0] || entries[0]?.[0] || '';
  }
  function populateAnchorSelect() {
    if (!elements.anchorModelSelect) return;
    elements.anchorModelSelect.replaceChildren();
    if (Array.isArray(elements.anchorModelSelect.options)) elements.anchorModelSelect.options.length = 0;
    const directActive = entries.filter(([, spec]) => spec.status !== 'deprecated' && isDirectProvider(spec.provider))
      .sort(([idA, a], [idB, b]) => providerLabel(a.provider).localeCompare(providerLabel(b.provider), 'en-US') || idA.localeCompare(idB, 'en-US'));
    const restActive = entries.filter(([, spec]) => spec.status !== 'deprecated' && !isDirectProvider(spec.provider))
      .sort(([idA, a], [idB, b]) => providerLabel(a.provider).localeCompare(providerLabel(b.provider), 'en-US') || idA.localeCompare(idB, 'en-US'));
    for (const [id, spec] of [...directActive, ...restActive]) {
      addOption(elements.anchorModelSelect, id, `${id} · ${providerLabel(spec.provider)} · ${spec.tier || '—'}`);
    }
    elements.anchorModelSelect.disabled = entries.length === 0;
    if (selected[0] && pack?.models?.[selected[0]]) elements.anchorModelSelect.value = selected[0];
  }
  function renderQuickPicks() {
    if (!elements.anchorQuickPicks) return;
    const picks = POPULAR_ANCHORS.filter((id) => pack?.models?.[id] && hasPrices(pack.models[id]));
    if (!picks.length) {
      picks.push(...entries.filter(([, spec]) => spec.status !== 'deprecated' && isDirectProvider(spec.provider)).slice(0, 4).map(([id]) => id));
    }
    elements.anchorQuickPicks.replaceChildren(...picks.map((id) => {
      const btn = el('button', 'quick-pick-btn', id);
      btn.type = 'button';
      btn.setAttribute('aria-pressed', String(selected[0] === id));
      btn.addEventListener('click', () => selectAnchorModel(id));
      return btn;
    }));
  }
  function selectAnchorModel(anchorId) {
    if (!pack?.models?.[anchorId]) return;
    selected = [anchorId, ...findSameTierCompetitors(anchorId)];
    render();
  }
  function el(tag, className, value) {
    const node = document.createElement(tag);
    if (className) node.className = className;
    if (value !== undefined) node.textContent = value;
    return node;
  }
  function formatPrice(spec, field) { return Number.isFinite(spec[field]) ? money(spec[field]) : '—'; }
  function setRatio(key, shouldRender = true) {
    if (!RATIO_SHARES[key]) return;
    ratioKey = key;
    document.querySelectorAll('[data-ratio]').forEach((button) => button.setAttribute('aria-pressed', String(button.dataset.ratio === key)));
    if (shouldRender) render();
  }
  function setCache(value) {
    cachePct = Math.min(90, Math.max(0, Number(value) || 0));
    elements.cacheRate.value = String(cachePct);
    text(elements.cacheRateValue, `${cachePct}%`);
    render();
  }
  function getSelectedIdsFromUrl() {
    const params = new URLSearchParams(window.location.search);
    const ids = (params.get('models') || '').split(',').filter((id, index, all) => pack.models[id] && all.indexOf(id) === index);
    if (ids.length) {
      selected = ids.slice(0, MAX_COMPARE);
      return;
    }
    const baseId = params.get('base') || params.get('model');
    if (baseId && pack.models[baseId]) {
      selected = [baseId, ...findSameTierCompetitors(baseId)];
      return;
    }
    selected = [];
  }
  function updateUrlParam(url, key, value, defaultValue) {
    if (value === defaultValue) url.searchParams.delete(key);
    else url.searchParams.set(key, value);
  }
  function syncUrl() {
    const url = new URL(window.location.href);
    updateUrlParam(url, 'models', selected.join(','), '');
    updateUrlParam(url, 'ratio', ratioKey, '3:1');
    updateUrlParam(url, 'cache', String(cachePct), '0');
    updateUrlParam(url, 'provider', elements.tableProvider.value, 'all');
    updateUrlParam(url, 'tier', elements.tableTier.value, 'all');
    updateUrlParam(url, 'q', elements.tableSearch.value.trim(), '');
    updateUrlParam(url, 'deprecated', elements.filterDeprecated.checked ? '1' : '', '');
    updateUrlParam(url, 'direct', elements.filterDirectOnly.checked ? '1' : '', '');
    updateUrlParam(url, 'batch', elements.filterBatch.checked ? '1' : '', '');
    window.history.replaceState(null, '', `${url.pathname}${url.search}${url.hash}`);
  }
  function restoreUrlState() {
    const params = new URLSearchParams(window.location.search);
    ratioKey = RATIO_SHARES[params.get('ratio')] ? params.get('ratio') : '3:1';
    const cacheParam = params.get('cache');
    const rawCache = cacheParam !== null && /^\d+$/.test(cacheParam) ? Number(cacheParam) : 0;
    cachePct = Number.isFinite(rawCache) ? Math.min(90, Math.max(0, rawCache)) : 0;
    elements.cacheRate.value = String(cachePct);
    text(elements.cacheRateValue, `${cachePct}%`);
    elements.tableProvider.value = params.get('provider') && [...elements.tableProvider.options].some((option) => option.value === params.get('provider')) ? params.get('provider') : 'all';
    elements.tableTier.value = ['flagship', 'mid', 'mini', 'nano', 'reasoning'].includes(params.get('tier')) ? params.get('tier') : 'all';
    elements.tableSearch.value = params.get('q') || '';
    elements.filterDeprecated.checked = params.get('deprecated') === '1';
    elements.filterDirectOnly.checked = params.has('direct') ? params.get('direct') === '1' : false;
    batchOnly = params.get('batch') === '1';
    elements.filterBatch.checked = batchOnly;
    getSelectedIdsFromUrl();
    setRatio(ratioKey, false);
  }
  function addOption(select, value, label) {
    const option = el('option', '', label);
    option.value = value;
    select.append(option);
  }
  function populateProviders() {
    elements.tableProvider.replaceChildren();
    if (Array.isArray(elements.tableProvider.options)) elements.tableProvider.options.length = 0;
    addOption(elements.tableProvider, 'all', 'All providers');
    [...new Set(entries.map(([, spec]) => spec.provider))].sort((a, b) => providerLabel(a).localeCompare(providerLabel(b), 'en-US')).forEach((provider) => addOption(elements.tableProvider, provider, providerLabel(provider)));
  }
  function filteredEntries() {
    const needle = elements.tableSearch.value.trim().toLowerCase();
    return entries.filter(([id, spec]) => {
      if (!elements.filterDeprecated.checked && spec.status === 'deprecated') return false;
      if (elements.tableProvider.value !== 'all' && spec.provider !== elements.tableProvider.value) return false;
      if (elements.tableTier.value !== 'all' && spec.tier !== elements.tableTier.value) return false;
      if (elements.filterCaching.checked && spec.supports_prompt_caching !== true) return false;
      if (elements.filterBatch.checked && spec.supports_batch !== true) return false;
      if (elements.filterReasoning.checked && spec.supports_reasoning !== true) return false;
      if (elements.filterTools.checked && spec.supports_tool_calling !== true) return false;
      if (elements.filterStructured.checked && spec.supports_structured_outputs !== true) return false;
      if (elements.filterDirectOnly.checked && !isDirectProvider(spec.provider)) return false;
      if (batchOnly && spec.supports_batch !== true) return false;
      return !needle || `${id} ${spec.provider} ${spec.canonical_model || ''} ${(spec.best_for_tags || []).join(' ')}`.toLowerCase().includes(needle);
    });
  }
  function createCompareCheckbox(id) {
    const checkbox = el('input', 'compare-check');
    checkbox.type = 'checkbox';
    checkbox.checked = selected.includes(id);
    checkbox.setAttribute('aria-label', `Compare ${id}`);
    checkbox.disabled = !checkbox.checked && selected.length >= MAX_COMPARE;
    if (checkbox.disabled) checkbox.title = 'Max 4 models selected';
    checkbox.addEventListener('change', () => selectFromTable(id, checkbox.checked));
    return checkbox;
  }
  function toggleSelected(id, checked) {
    if (checked && !selected.includes(id) && selected.length < MAX_COMPARE) selected.push(id);
    if (!checked) selected = selected.filter((item) => item !== id);
    render();
  }
  function hostsFor(canonical) {
    return entries.filter(([, spec]) => canonical && spec.canonical_model === canonical);
  }
  function compareProviders(canonical) {
    return [...new Set(hostsFor(canonical).map(([, spec]) => spec.provider))].map(providerLabel);
  }
  function cacheDiscountPct(spec) {
    if (!hasCacheDiscount(spec) || !spec.input_per_1m) return null;
    return (1 - spec.cached_input_per_1m / spec.input_per_1m) * 100;
  }
  function renderModelTable() {
    const rows = filteredEntries();
    const sortKey = elements.tableSort.value;
    rows.sort((a, b) => {
      let diff;
      if (sortKey === 'name') diff = a[0].localeCompare(b[0], 'en-US');
      else if (sortKey === 'context') diff = (a[1].max_context_tokens || 0) - (b[1].max_context_tokens || 0);
      else if (sortKey === 'input' || sortKey === 'output') diff = a[1][`${sortKey}_per_1m`] - b[1][`${sortKey}_per_1m`];
      else diff = computeBlended(a[1]) - computeBlended(b[1]);
      return (sortAscending ? diff : -diff) || a[0].localeCompare(b[0], 'en-US');
    });
    elements.modelRows.replaceChildren();
    if (!rows.length) {
      const row = el('tr'); const cell = el('td', 'empty-state', 'No models match these filters.'); cell.colSpan = 8; row.append(cell); elements.modelRows.append(row);
    }
    for (const [id, spec] of rows) {
      const row = el('tr');
      const checkCell = el('td'); checkCell.append(createCompareCheckbox(id)); row.append(checkCell);
      const modelCell = el('td'); modelCell.className = 'model-name'; modelCell.append(el('span', '', id));
      if (spec.status === 'deprecated') modelCell.append(el('span', 'deprecated-badge', 'Deprecated'));
      const hosts = hostsFor(spec.canonical_model);
      if (hosts.length >= 2) {
        const hostButton = el('button', 'host-count', `${hosts.length} hosts`); hostButton.type = 'button'; hostButton.addEventListener('click', () => compareHosts(spec.canonical_model)); modelCell.append(hostButton);
        const hostSummary = el('span', 'model-subtext', [...new Set(hosts.map(([, host]) => providerLabel(host.provider)))].join(' · ')); modelCell.append(hostSummary);
      }
      row.append(modelCell);
      const providerCell = el('td'); providerCell.append(el('span', '', providerLabel(spec.provider)), el('span', 'model-subtext', spec.tier || '—')); row.append(providerCell);
      const blended = el('td', 'price-value', money(computeBlended(spec))); row.append(blended);
      const inputCell = el('td', 'price-value', formatPrice(spec, 'input_per_1m'));
      if (hasCacheDiscount(spec)) inputCell.append(el('span', 'model-subtext', `Cached: ${money(spec.cached_input_per_1m)}`)); row.append(inputCell);
      row.append(el('td', 'price-value', formatPrice(spec, 'output_per_1m')));
      const capabilityCell = el('td'); capabilityCell.append(el('span', '', compact(spec.max_context_tokens)));
      const badges = el('span', 'capability-list');
      if (spec.supports_prompt_caching === true) badges.append(el('span', 'cap-badge', 'Cache'));
      if (spec.supports_batch === true) badges.append(el('span', 'cap-badge', 'Batch'));
      if (spec.supports_tool_calling === true) badges.append(el('span', 'cap-badge', 'Tools'));
      if (spec.supports_structured_outputs === true) badges.append(el('span', 'cap-badge', 'JSON'));
      if (spec.supports_reasoning === true) badges.append(el('span', 'cap-badge', 'Reasoning'));
      capabilityCell.append(badges); row.append(capabilityCell);
      const actionCell = el('td'); const link = el('a', 'sim-link', 'Simulate →'); link.href = `../models/?model=${encodeURIComponent(id)}`; actionCell.append(link); row.append(actionCell);
      elements.modelRows.append(row);
    }
    text(elements.tableCount, `Showing ${rows.length.toLocaleString('en-US')} of ${entries.length.toLocaleString('en-US')} models · Prices are in USD per 1 million tokens.`);
  }
  function makeButton(label, className, handler) {
    const button = el('button', className, label); button.type = 'button'; button.addEventListener('click', handler); return button;
  }
  function renderTray() {
    elements.compareTray.replaceChildren();
    if (selected.length < 2) {
      elements.compareTray.append(el('span', 'tray-prompt', 'Select 2–4 models below to compare side-by-side'));
      const quick = el('div', 'preset-actions');
      [['flagship', 'Compare top models'], ['budget', 'Compare lower-cost models'], ['reasoning', 'Compare reasoning models']].forEach(([preset, label]) => quick.append(makeButton(label, '', () => applyPreset(preset))));
      elements.compareTray.append(quick);
    }
    if (selected.length >= 1) {
      const chips = el('div', 'selected-chips');
      for (const id of selected) {
        const chip = el('span', 'model-chip', id);
        chip.append(makeButton('×', 'chip-remove', () => toggleSelected(id, false)));
        chips.append(chip);
      }
      elements.compareTray.append(chips);
    }
    if (selected.length >= 2) {
      const actions = el('div', 'tray-actions');
      const label = el('label', 'diff-toggle'); const checkbox = el('input'); checkbox.type = 'checkbox'; checkbox.id = 'diffOnly'; checkbox.checked = diffOnly;
      checkbox.addEventListener('change', () => { diffOnly = checkbox.checked; renderMatrix(); });
      label.append(checkbox, document.createTextNode('Show differences only'));
      actions.append(label);
      const copy = makeButton('Copy compare link', 'btn btn-secondary btn-sm', copyCompareLink);
      copy.id = 'copyCompareLink';
      actions.append(copy, makeButton('Clear', 'btn btn-secondary btn-sm', () => { selected = []; render(); }));
      elements.compareTray.append(actions);
    }
  }
  function quickCompareIds(name) {
    const eligible = entries.filter(([, spec]) => spec.status !== 'deprecated' && isDirectProvider(spec.provider) &&
      (name === 'flagship' ? spec.tier === 'flagship' : name === 'budget' ? ['mini', 'nano'].includes(spec.tier) : spec.supports_reasoning === true));
    const candidates = [];
    const providers = new Set();
    for (const item of eligible) {
      if (providers.has(item[1].provider)) continue;
      candidates.push(item); providers.add(item[1].provider);
      if (candidates.length === 3) break;
    }
    return candidates.map(([id]) => id);
  }
  function applyPreset(name) {
    selected = quickCompareIds(name);
    render();
  }
  function compareHosts(canonical) {
    selected = hostsFor(canonical).sort((a, b) => computeBlended(a[1]) - computeBlended(b[1]) || a[0].localeCompare(b[0], 'en-US')).slice(0, MAX_COMPARE).map(([id]) => id);
    render();
  }
  function selectFromTable(id, checked) {
    if (checked && selected.length >= MAX_COMPARE && !selected.includes(id)) return;
    toggleSelected(id, checked);
  }
  function cellValue(rowName, spec, id) {
    switch (rowName) {
      case 'Provider': return providerLabel(spec.provider);
      case 'Tier': return spec.tier || '—';
      case 'Status': return spec.status === 'deprecated' ? `Deprecated (${spec.deprecated_date || 'date unavailable'})` : 'Active';
      case 'Release date': return spec.release_date || '—';
      case 'Region scope': return spec.region_scope || '—';
      case 'Best for': return spec.best_for_tags?.join(', ') || '—';
      case 'Blended / 1M': return money(computeBlended(spec));
      case 'Input / 1M': return money(spec.input_per_1m);
      case 'Output / 1M': return money(spec.output_per_1m);
      case 'Long-context tier': return Number.isFinite(spec.long_context_threshold_tokens)
        ? `>${compact(spec.long_context_threshold_tokens)} (${money(spec.long_context_input_per_1m)} / ${money(spec.long_context_output_per_1m)})`
        : '—';
      case 'Cached input / 1M': {
        const discount = cacheDiscountPct(spec);
        return discount === null ? '—' : `${money(spec.cached_input_per_1m)} (-${new Intl.NumberFormat('en-US', { maximumFractionDigits: 1 }).format(discount)}%)`;
      }
      case 'Cache write / 1M': return formatPrice(spec, 'cache_write_per_1m');
      case 'Min cache tokens': return Number.isFinite(spec.min_cache_tokens) ? `${spec.min_cache_tokens.toLocaleString('en-US')} tok` : '—';
      case 'Batch API': return typeof spec.supports_batch === 'boolean' ? (spec.supports_batch ? (Number.isFinite(spec.batch_discount_pct) ? `Yes (-${new Intl.NumberFormat('en-US').format(spec.batch_discount_pct)}%)` : 'Yes') : 'No') : '—';
      case 'Max context': return compact(spec.max_context_tokens);
      case 'Reasoning': return typeof spec.supports_reasoning === 'boolean' ? (spec.supports_reasoning ? (spec.reasoning_effort_levels?.length ? `Yes (${spec.reasoning_effort_levels.join(' / ')})` : 'Yes') : 'No') : '—';
      case 'Tool calling': return typeof spec.supports_tool_calling === 'boolean' ? (spec.supports_tool_calling ? 'Yes' : 'No') : '—';
      case 'Structured outputs': return typeof spec.supports_structured_outputs === 'boolean' ? (spec.supports_structured_outputs ? 'Yes' : 'No') : '—';
      case 'Supported APIs': return spec.supported_apis?.join(', ') || '—';
      case 'Lossless replacement': return spec.lossless_replacement || '—';
      case 'Downgrade candidates': return spec.downgrade_candidates?.length ? `${spec.downgrade_candidates.join(', ')} (verify quality)` : '—';
      case 'Cross-cloud hosting': return spec.canonical_model ? compareProviders(spec.canonical_model).join(', ') : 'Single host';
      default: return id;
    }
  }
  function appendCellValue(cell, rowName, value, spec) {
    if (rowName === 'Lossless replacement' && value !== '—' && selected.length < MAX_COMPARE && pack.models[value]) {
      const button = makeButton(value, 'host-button', () => toggleSelected(value, true)); cell.append(button); return;
    }
    if (rowName === 'Lossless replacement' && value !== '—') {
      cell.textContent = value; return;
    }
    if (rowName === 'Downgrade candidates' && spec.downgrade_candidates?.length) {
      cell.append(document.createTextNode(spec.downgrade_candidates.join(', ')), el('span', 'subtle', '(verify quality)')); return;
    }
    if (rowName === 'Cross-cloud hosting' && spec.canonical_model) {
      const hosts = hostsFor(spec.canonical_model);
      if (hosts.length < 2) { cell.textContent = 'Single host'; return; }
      const otherHosts = hosts.filter(([id]) => !selected.includes(id));
      const providers = [...new Set(hosts.map(([, host]) => providerLabel(host.provider)))];
      cell.append(el('span', '', providers.join(' · ')));
      const hostPrices = otherHosts.map(([, host]) => `${providerLabel(host.provider)} ${money(computeBlended(host))}`);
      if (hostPrices.length) cell.append(el('span', 'subtle', hostPrices.join(' · ')));
      cell.append(makeButton('Compare hosts', 'host-button', () => compareHosts(spec.canonical_model))); return;
    }
    if (rowName === 'Blended / 1M' && cachePct > 0 && !hasCacheDiscount(spec)) {
      cell.append(document.createTextNode(value), el('span', 'subtle', '(no cache)')); return;
    }
    cell.textContent = value;
  }
  function renderMatrix() {
    const showMatrix = selected.length >= 2;
    elements.compareMatrixWrap.hidden = !showMatrix;
    if (!showMatrix) return;
    const specs = selected.map((id) => pack.models[id]);
    const thead = elements.compareMatrix.querySelector('thead'); const tbody = elements.compareMatrix.querySelector('tbody');
    const headRow = el('tr'); headRow.append(el('th', '', 'Spec'));
    selected.forEach((id, index) => {
      const cell = el('th');
      if (index === 0) {
        cell.className = 'matrix-col-anchor';
        cell.append(el('span', 'matrix-badge badge-anchor', 'YOUR MODEL'));
      } else {
        const diff = priceDiffBadge(specs[index], specs[0]);
        if (diff) cell.append(el('span', `matrix-badge ${diff.cls}`, diff.label));
      }
      const model = el('span', 'matrix-model', id);
      model.append(makeButton('×', 'matrix-remove', () => toggleSelected(id, false))); cell.append(model);
      const links = el('div', 'matrix-links'); const link = el('a', '', 'Simulate →'); link.href = `../models/?model=${encodeURIComponent(id)}`; links.append(link); cell.append(links); headRow.append(cell);
    });
    thead.replaceChildren(headRow); tbody.replaceChildren();
    const groups = [
      ['Overview', ['Provider', 'Tier', 'Status', 'Release date', 'Region scope', 'Best for']],
      ['Pricing (USD / 1M)', ['Blended / 1M', 'Input / 1M', 'Output / 1M', 'Long-context tier', 'Cached input / 1M', 'Cache write / 1M', 'Min cache tokens', 'Batch API']],
      ['Capabilities & Limits', ['Max context', 'Reasoning', 'Tool calling', 'Structured outputs', 'Supported APIs']],
      ['Optimization & Hosting', ['Lossless replacement', 'Downgrade candidates', 'Cross-cloud hosting']],
    ];
    for (const [groupName, rowNames] of groups) {
      const dataRows = rowNames.map((name) => {
        const values = specs.map((spec, index) => cellValue(name, spec, selected[index]));
        const normalized = values.map((value) => String(value).trim().replace(/\s+/g, ' ').toLowerCase());
        if (name === 'Cross-cloud hosting') normalized.splice(0, normalized.length, ...specs.map((spec) => spec.canonical_model || ''));
        return { name, values, normalized, hidden: diffOnly && normalized.every((value) => value === normalized[0]) };
      });
      const visibleRows = dataRows.filter((row) => !row.hidden);
      if (!visibleRows.length) continue;
      const groupRow = el('tr', 'group-row'); const groupCell = el('th', '', groupName); groupCell.colSpan = selected.length + 1; groupRow.append(groupCell); tbody.append(groupRow);
      for (const item of visibleRows) {
        const row = el('tr'); row.append(el('td', '', item.name));
        const numericValues = item.name === 'Blended / 1M' ? specs.map((spec) => computeBlended(spec))
          : item.name === 'Input / 1M' ? specs.map((spec) => spec.input_per_1m)
            : item.name === 'Output / 1M' ? specs.map((spec) => spec.output_per_1m)
              : item.name === 'Cached input / 1M' ? specs.map((spec) => spec.cached_input_per_1m)
                : item.name === 'Max context' ? specs.map((spec) => spec.max_context_tokens) : [];
        const numeric = numericValues.filter(Number.isFinite);
        const highlight = numeric.length >= 2 && Math.min(...numeric) !== Math.max(...numeric);
        const bestValue = item.name === 'Max context' ? Math.max(...numeric) : Math.min(...numeric);
        item.values.forEach((value, index) => {
          const cell = el('td');
          if (highlight && Number.isFinite(numericValues[index]) && numericValues[index] === bestValue) cell.classList.add('cell-best');
          appendCellValue(cell, item.name, value, specs[index]); row.append(cell);
        });
        tbody.append(row);
      }
    }
    const actionRow = el('tr'); actionRow.append(el('td', '', 'Action'));
    selected.forEach((id) => { const cell = el('td'); const link = el('a', 'btn btn-primary btn-sm', 'Simulate →'); link.href = `../models/?model=${encodeURIComponent(id)}`; cell.append(link); actionRow.append(cell); });
    tbody.append(actionRow);
  }
  function renderCloudHosts() {
    if (!elements.cloudHostsSection || !elements.cloudHostsRows) return;
    const anchorId = selected[0];
    const anchor = anchorId ? pack?.models?.[anchorId] : null;
    const canonical = anchor?.canonical_model;
    const hosts = canonical ? hostsFor(canonical).sort((a, b) => computeBlended(a[1]) - computeBlended(b[1]) || a[0].localeCompare(b[0], 'en-US')) : [];
    if (hosts.length < 2) {
      elements.cloudHostsSection.hidden = true;
      elements.cloudHostsRows.replaceChildren();
      return;
    }
    elements.cloudHostsSection.hidden = false;
    text(elements.cloudHostsTitle, `Same model on other cloud hosts (${canonical})`);
    text(elements.cloudHostsSubtitle, `${hosts.length} hosting options sorted by estimated blended cost.`);
    elements.cloudHostsRows.replaceChildren(...hosts.map(([id, spec]) => {
      const row = el('tr');
      row.append(el('td', '', providerLabel(spec.provider)));
      row.append(el('td', 'model-name', id));
      row.append(el('td', 'price-value', money(computeBlended(spec))));
      row.append(el('td', 'price-value', `${formatPrice(spec, 'input_per_1m')} / ${formatPrice(spec, 'output_per_1m')}`));
      const diffCell = el('td');
      if (id === anchorId) {
        diffCell.append(el('span', 'matrix-badge badge-anchor', 'Current'));
      } else {
        const diff = priceDiffBadge(spec, anchor);
        if (diff) diffCell.append(el('span', `matrix-badge ${diff.cls}`, diff.label));
        else diffCell.textContent = '—';
      }
      row.append(diffCell);
      const actionCell = el('td');
      const link = el('a', 'sim-link', 'Simulate →');
      link.href = `../models/?model=${encodeURIComponent(id)}`;
      actionCell.append(link);
      row.append(actionCell);
      return row;
    }));
  }
  function render() {
    if (!pack) return;
    document.querySelectorAll('[data-ratio]').forEach((button) => button.setAttribute('aria-pressed', String(button.dataset.ratio === ratioKey)));
    if (elements.anchorModelSelect && selected[0] && pack.models[selected[0]]) elements.anchorModelSelect.value = selected[0];
    renderQuickPicks(); renderTray(); renderMatrix(); renderCloudHosts(); renderModelTable(); syncUrl();
  }
  async function copyCompareLink() {
    syncUrl();
    const button = elements.compareTray.querySelector('#copyCompareLink');
    try {
      await navigator.clipboard.writeText(window.location.href);
      if (button) { text(button, 'Link copied'); window.setTimeout(() => text(button, 'Copy compare link'), 1400); }
    } catch { if (button) { text(button, 'Copy failed'); window.setTimeout(() => text(button, 'Copy compare link'), 1400); } }
  }
  function initElements() {
    ['packMeta', 'loadError', 'retryLoad', 'anchorModelSelect', 'anchorQuickPicks', 'cacheRate', 'cacheRateValue', 'compareTray', 'compareMatrixWrap', 'compareMatrix', 'cloudHostsSection', 'cloudHostsTitle', 'cloudHostsSubtitle', 'cloudHostsRows', 'tableSearch', 'tableProvider', 'tableTier', 'tableSort', 'sortDirection', 'filterCaching', 'filterBatch', 'filterReasoning', 'filterTools', 'filterStructured', 'filterDirectOnly', 'filterDeprecated', 'modelRows', 'tableCount'].forEach((id) => { elements[id] = byId(id); });
    elements.tableProvider.value ||= 'all';
    elements.tableTier.value ||= 'all';
    elements.tableSort.value ||= 'blended';
  }
  function bindEvents() {
    elements.anchorModelSelect.addEventListener('change', () => selectAnchorModel(elements.anchorModelSelect.value));
    document.querySelectorAll('[data-ratio]').forEach((button) => button.addEventListener('click', () => setRatio(button.dataset.ratio)));
    elements.cacheRate.addEventListener('input', () => setCache(elements.cacheRate.value));
    elements.tableSearch.addEventListener('input', render);
    ['tableProvider', 'tableTier', 'tableSort', 'filterCaching', 'filterBatch', 'filterReasoning', 'filterTools', 'filterStructured', 'filterDirectOnly', 'filterDeprecated'].forEach((id) => elements[id].addEventListener('change', () => {
      batchOnly = elements.filterBatch.checked;
      render();
    }));
    elements.sortDirection.addEventListener('click', () => { sortAscending = !sortAscending; text(elements.sortDirection, sortAscending ? 'Lowest price first ↑' : 'Highest price first ↓'); render(); });
    elements.retryLoad.addEventListener('click', loadPack);
  }
  async function loadPack() {
    elements.loadError.hidden = true;
    text(elements.packMeta, 'Loading current model pricing…');
    try {
      const response = await fetch(DATA_URL, { cache: 'no-cache' });
      if (!response.ok) throw new Error(`Pricing pack returned HTTP ${response.status}`);
      const data = await response.json();
      if (!data || data.schema_version !== '1' || !data.models) throw new Error('Pricing pack has an unsupported shape');
      pack = data;
      entries = Object.entries(pack.models).filter(([, spec]) => spec && typeof spec.provider === 'string' && hasPrices(spec)).sort(([a], [b]) => a.localeCompare(b, 'en-US'));
      populateProviders(); restoreUrlState();
      const params = new URLSearchParams(window.location.search);
      if (!params.has('direct')) elements.filterDirectOnly.checked = true;
      if (!selected.length) {
        const anchorId = defaultAnchorModel();
        if (anchorId) selected = [anchorId, ...findSameTierCompetitors(anchorId)];
      }
      populateAnchorSelect();
      render();
      const generated = pack.generated_at ? new Date(pack.generated_at) : null;
      const updated = generated && !Number.isNaN(generated.getTime()) ? generated.toLocaleString('en-US') : 'date unavailable';
      text(elements.packMeta, `Pricing pack ${pack.pack_version || 'unknown'} · ${entries.length.toLocaleString('en-US')} models · Updated ${updated} · USD`);
    } catch (error) {
      console.error('Unable to load Ashline model pricing:', error);
      elements.loadError.hidden = false; text(elements.packMeta, 'Pricing data unavailable');
    }
  }
  function start() { initElements(); bindEvents(); loadPack(); }
  if (typeof module !== 'undefined' && module.exports && typeof process !== 'undefined' && process.env.ASHLINE_COMPARE_TEST === '1') {
    module.exports = {
      MAX_COMPARE, RATIO_SHARES, computeBlended, isDirectProvider, compareProviders, cacheDiscountPct, compareHosts, filteredEntries, render, renderMatrix, restoreUrlState, loadPack, setTestData(data) {
        pack = data; entries = Object.entries(data.models).filter(([, spec]) => hasPrices(spec)).sort(([a], [b]) => a.localeCompare(b, 'en-US'));
      },
      setSelected(ids) { selected = ids.filter((id) => pack.models[id]).slice(0, MAX_COMPARE); render(); },
      renderModelTable,
      populateProviders,
      syncUrl,
      applyPreset, quickCompareIds, createCompareCheckbox,
      findSameTierCompetitors, selectAnchorModel, renderCloudHosts, priceDiffBadge,
      toggleSelected, selectFromTable, getState() { return { selected: [...selected], ratioKey, cachePct, pack, entries }; }, initElements,
      updateUrlParam,
      setDiffOnly(checked) { diffOnly = Boolean(checked); renderTray(); renderMatrix(); },
    };
  }
  if (typeof document !== 'undefined') {
    if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', start, { once: true });
    else start();
  }
})();