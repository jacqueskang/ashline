(() => {
  'use strict';

  const DATA_URL = '../intel/v1/models.json';
  const MAX_SAFE_TOKENS = Number.MAX_SAFE_INTEGER;
  const CACHE_ELIGIBILITY_EPSILON = 1e-9;
  const presets = {
    support: { models: ['gpt-4.1-mini', 'gpt-4o-2024-08-06', 'gpt-4o'], calls: 100000, avgIn: 4000, avgOut: 300, cache: 0 },
    rag: { models: ['claude-3-5-sonnet-20241022', 'claude-sonnet-4-6', 'claude-sonnet-4-5'], calls: 50000, avgIn: 12000, avgOut: 800, cache: 10 },
    coding: { models: ['claude-opus-4-1-20250805', 'claude-fable-5'], calls: 30000, avgIn: 20000, avgOut: 1500, cache: 20 },
  };
  const providerNames = {
    anthropic: 'Anthropic', azure: 'Microsoft Foundry', bedrock: 'Amazon Bedrock',
    deepinfra: 'DeepInfra', deepseek: 'DeepSeek', fireworks: 'Fireworks', google: 'Google',
    groq: 'Groq', mistral: 'Mistral', moonshotai: 'Moonshot AI', openai: 'OpenAI',
    openrouter: 'OpenRouter', together: 'Together AI', vertex: 'Google Vertex AI', xai: 'xAI',
  };
  const elements = {};
  let pack = null;
  let modelEntries = [];
  let sortAscending = true;

  function byId(id) {
    const element = document.getElementById(id);
    if (!element) throw new Error(`Missing calculator element: ${id}`);
    return element;
  }

  function initElements() {
    [
      'packMeta', 'loadError', 'retryLoad', 'calculatorForm', 'providerFilter', 'modelSearch', 'modelSelect',
      'modelPriceHint', 'calls', 'avgIn', 'avgOut', 'cachePct', 'cacheValue', 'totalIn', 'totalOut',
      'copyShare', 'copyStatus', 'currencyBadge', 'baselineCost', 'uncachedCost', 'cachedCost', 'outputCost',
      'modelCapabilities', 'providerComparison', 'providerComparisonRows', 'tierOne', 'tierTwo',
      'tableProvider', 'tableSearch', 'tableSort', 'sortDirection', 'filterCaching', 'filterTools',
      'filterStructured', 'filterReasoning', 'pricingRows', 'tableCount',
    ].forEach((id) => { elements[id] = byId(id); });
  }

  function text(element, value) {
    element.textContent = value;
  }

  function money(value) {
    const safeValue = Number.isFinite(value) ? Math.max(0, value) : 0;
    return new Intl.NumberFormat(undefined, { style: 'currency', currency: pack?.currency || 'USD', maximumFractionDigits: safeValue < 1 ? 4 : 2 }).format(safeValue);
  }

  function formatCompact(value) {
    if (!Number.isFinite(value) || value < 0) return '0';
    return new Intl.NumberFormat(undefined, { notation: 'compact', maximumFractionDigits: 2 }).format(value);
  }

  function safeNumber(element) {
    const raw = element.value.trim();
    if (raw === '') return 0;
    const value = Number(raw);
    if (!Number.isFinite(value) || value < 0) return 0;
    return Math.min(Math.floor(value), MAX_SAFE_TOKENS);
  }

  function safeMultiply(left, right) {
    const product = left * right;
    return Number.isFinite(product) ? Math.min(product, MAX_SAFE_TOKENS) : MAX_SAFE_TOKENS;
  }

  function hasPrices(spec) {
    return spec && Number.isFinite(spec.input_per_1m) && spec.input_per_1m >= 0 &&
      Number.isFinite(spec.output_per_1m) && spec.output_per_1m >= 0;
  }

  function estimateMonthlyCost(spec, totalIn, totalOut, cacheRate) {
    if (!hasPrices(spec)) return null;
    const cachedIn = totalIn * cacheRate;
    const uncachedIn = totalIn - cachedIn;
    const cachedRate = spec.supports_prompt_caching === true && Number.isFinite(spec.cached_input_per_1m) && spec.cached_input_per_1m >= 0
      ? spec.cached_input_per_1m
      : spec.input_per_1m;
    const cost = (uncachedIn * spec.input_per_1m + cachedIn * cachedRate + totalOut * spec.output_per_1m) / 1e6;
    return Number.isFinite(cost) ? Math.max(0, cost) : null;
  }

  function percentSaved(savings, baseline) {
    return baseline > 0 ? Math.min(100, Math.max(0, (savings / baseline) * 100)) : 0;
  }

  function addOption(select, value, label) {
    const option = document.createElement('option');
    option.value = value;
    option.textContent = label;
    select.append(option);
  }

  function populateProviderFilters() {
    const selectedProvider = elements.providerFilter.value;
    const selectedTableProvider = elements.tableProvider.value;
    elements.providerFilter.replaceChildren();
    elements.tableProvider.replaceChildren();
    addOption(elements.providerFilter, 'all', 'All providers');
    addOption(elements.tableProvider, 'all', 'All providers');
    const providers = [...new Set(modelEntries.map(([, spec]) => spec.provider))].sort();
    for (const provider of providers) {
      const label = providerNames[provider] || provider;
      addOption(elements.providerFilter, provider, label);
      addOption(elements.tableProvider, provider, label);
    }
    elements.providerFilter.value = providers.includes(selectedProvider) ? selectedProvider : 'all';
    elements.tableProvider.value = providers.includes(selectedTableProvider) ? selectedTableProvider : 'all';
  }

  function filteredModels(provider, query) {
    const needle = query.trim().toLowerCase();
    return modelEntries.filter(([model, spec]) =>
      (provider === 'all' || spec.provider === provider) &&
      (!needle || `${model} ${spec.provider}`.toLowerCase().includes(needle)));
  }

  function populateModelSelect(preferredModel) {
    const current = preferredModel || elements.modelSelect.value;
    const results = filteredModels(elements.providerFilter.value, elements.modelSearch.value);
    elements.modelSelect.replaceChildren();
    for (const [model, spec] of results) {
      addOption(elements.modelSelect, model, `${model} · ${providerNames[spec.provider] || spec.provider}`);
    }
    elements.modelSelect.disabled = results.length === 0;
    if (!results.length) {
      addOption(elements.modelSelect, '', 'No matching priced models');
      return;
    }
    elements.modelSelect.value = results.some(([model]) => model === current) ? current : results[0][0];
    updateCalculator();
  }

  function getInputs() {
    const calls = safeNumber(elements.calls);
    const averageInput = safeNumber(elements.avgIn);
    const averageOutput = safeNumber(elements.avgOut);
    return {
      calls,
      totalIn: safeMultiply(calls, averageInput),
      totalOut: safeMultiply(calls, averageOutput),
      cachePct: Math.min(90, Math.max(0, safeNumber(elements.cachePct))),
    };
  }

  function currentSpec() {
    return pack?.models?.[elements.modelSelect.value] || null;
  }

  function canonicalModelId(spec, modelId) {
    return typeof spec.canonical_model === 'string' && spec.canonical_model.trim()
      ? spec.canonical_model.trim().toLowerCase()
      : modelId.toLowerCase();
  }

  function entryCanonicalId([modelId, spec]) {
    return canonicalModelId(spec, modelId);
  }

  function providerLabel(provider) {
    return providerNames[provider] || provider;
  }

  function createBadge(label, extraClass = '') {
    const badge = document.createElement('span');
    badge.className = `capability-badge${extraClass ? ` ${extraClass}` : ''}`;
    badge.textContent = label;
    return badge;
  }

  function renderCapabilities(spec) {
    const badges = [];
    if (Number.isFinite(spec.max_context_tokens) && spec.max_context_tokens > 0) badges.push(`Context: ${formatCompact(spec.max_context_tokens)}`);
    if (Number.isFinite(spec.min_cache_tokens) && spec.min_cache_tokens > 0) badges.push(`Min cache: ${spec.min_cache_tokens.toLocaleString()} tok`);
    if (spec.supports_prompt_caching === true) badges.push('Caching');
    if (spec.supports_tool_calling === true) badges.push('Tools');
    if (spec.supports_structured_outputs === true) badges.push('JSON Schema');
    if (spec.supports_reasoning === true) {
      const levels = Array.isArray(spec.reasoning_effort_levels) ? spec.reasoning_effort_levels : [];
      badges.push(levels.length ? `Reasoning: ${levels.join('/')}` : 'Reasoning');
    }
    if (spec.supports_batch === true) badges.push('Batch');
    if (spec.region_scope) badges.push(`Region: ${spec.region_scope}`);
    if (spec.status === 'deprecated') badges.push('Deprecated');
    elements.modelCapabilities.replaceChildren(...badges.map((label) => createBadge(label, label === 'Deprecated' ? 'badge-warning' : '')));
  }

  function renderProviderComparison(spec, model, inputs, currentCost) {
    const canonicalId = canonicalModelId(spec, model);
    const candidates = modelEntries
      .filter((entry) => entryCanonicalId(entry) === canonicalId &&
        (typeof spec.canonical_model !== 'string' || !spec.canonical_model.trim() || entry[1].canonical_model === spec.canonical_model))
      .filter((entry) => hasPrices(entry[1]))
      .sort((a, b) => a[1].provider.localeCompare(b[1].provider) || a[0].localeCompare(b[0]));
    const eligible = candidates.filter(([, candidate]) => candidate.status !== 'deprecated');
    // Deduplicate same-provider dated snapshots by (provider, region_scope), preferring the selected ID, then the shortest ID.
    const byProviderRegion = new Map();
    for (const entry of eligible) {
      const [id, candidate] = entry;
      const key = `${candidate.provider}\0${candidate.region_scope || ''}`;
      const prev = byProviderRegion.get(key);
      if (!prev || id === model || (prev[0] !== model && id.length < prev[0].length)) {
        byProviderRegion.set(key, entry);
      }
    }
    const deduped = [...byProviderRegion.values()]
      .sort((a, b) => a[1].provider.localeCompare(b[1].provider) || (a[1].region_scope || '').localeCompare(b[1].region_scope || '') || a[0].localeCompare(b[0]));
    if (!spec.canonical_model || new Set(deduped.map(([, candidate]) => candidate.provider)).size < 2) {
      elements.providerComparison.hidden = true;
      elements.providerComparisonRows.replaceChildren();
      return;
    }
    const baselineIsUsable = spec.status !== 'deprecated' && candidates.some(([id]) => id === model);
    const rows = deduped.map(([id, candidate]) => {
      const candidateCacheRate = candidate.supports_prompt_caching === true ? inputs.cachePct / 100 : 0;
      const cost = estimateMonthlyCost(candidate, inputs.totalIn, inputs.totalOut, candidateCacheRate);
      if (cost === null) return null;
      const averageInput = inputs.calls > 0 ? inputs.totalIn / inputs.calls : 0;
      const cacheWarning = candidate.supports_prompt_caching === true && Number.isFinite(candidate.min_cache_tokens) && averageInput + CACHE_ELIGIBILITY_EPSILON < candidate.min_cache_tokens;
      const difference = baselineIsUsable ? cost - currentCost : null;
      const row = document.createElement('tr');
      const provider = document.createElement('td');
      const regionTag = candidate.region_scope ? ` (${candidate.region_scope})` : '';
      provider.textContent = `${providerLabel(candidate.provider)}${regionTag}${id === model ? ' · selected' : ''}`;
      const monthly = document.createElement('td');
      monthly.textContent = money(cost);
      const diff = document.createElement('td');
      if (difference === null) diff.textContent = 'No baseline (deprecated)';
      else if (Math.abs(difference) < 0.0000001) diff.textContent = 'Current';
      else diff.textContent = `${difference < 0 ? '−' : '+'}${money(Math.abs(difference))} (${difference < 0 ? '−' : '+'}${(Math.abs(difference) / (currentCost || 1) * 100).toFixed(1)}%)`;
      diff.className = difference === null ? '' : difference < -0.0000001 ? 'cost-lower' : difference > 0.0000001 ? 'cost-higher' : '';
      const features = document.createElement('td');
      const featureBadges = [];
      featureBadges.push(createBadge(candidate.supports_prompt_caching !== true ? 'No caching' : cacheWarning ? `Min cache ${candidate.min_cache_tokens.toLocaleString()} tok` : 'Caching', candidate.supports_prompt_caching !== true || cacheWarning ? 'badge-warning' : ''));
      if (candidate.supports_batch === true) featureBadges.push(createBadge('Batch'));
      if (candidate.region_scope) featureBadges.push(createBadge(candidate.region_scope));
      features.append(...featureBadges);
      row.append(provider, monthly, diff, features);
      return row;
    }).filter(Boolean);
    elements.providerComparisonRows.replaceChildren(...rows);
    elements.providerComparison.hidden = rows.length < 2;
  }

  function makeAction(tier, title, savings, baseline, detail) {
    if (!Number.isFinite(savings) || savings <= 0) return null;
    const card = document.createElement('article');
    card.className = `action-card ${tier === 1 ? 'tier-one-card' : 'tier-two-card'}`;
    const top = document.createElement('div');
    top.className = 'action-topline';
    const name = document.createElement('span');
    name.className = 'action-name';
    name.textContent = title;
    const value = document.createElement('span');
    value.className = 'action-savings';
    value.textContent = `${money(savings)} / mo · ${percentSaved(savings, baseline).toFixed(1)}%`;
    const description = document.createElement('p');
    description.className = 'action-detail';
    description.textContent = detail;
    top.append(name, value);
    card.append(top, description);
    return card;
  }

  function makeNoticeAction(title, badgeText, detail) {
    const card = document.createElement('article');
    card.className = 'action-card tier-one-card warning-card';
    const top = document.createElement('div');
    top.className = 'action-topline';
    const name = document.createElement('span');
    name.className = 'action-name';
    name.textContent = title;
    const badge = document.createElement('span');
    badge.className = 'action-savings action-warning';
    badge.textContent = badgeText;
    const description = document.createElement('p');
    description.className = 'action-detail';
    description.textContent = detail;
    top.append(name, badge);
    card.append(top, description);
    return card;
  }

  function renderActions(spec, model, totalIn, totalOut, cacheRate, baseline) {
    const tierOne = [];
    const replacementId = spec.lossless_replacement;
    const replacement = replacementId ? pack.models[replacementId] : null;
    let addedLosslessUpgrade = false;
    if (replacement && hasPrices(replacement)) {
      const cost = estimateMonthlyCost(replacement, totalIn, totalOut, replacement.supports_prompt_caching === true ? cacheRate : 0);
      if (cost !== null && baseline - cost > 0) {
        tierOne.push(makeAction(1, `Lossless replacement · ${replacementId}`, baseline - cost, baseline,
          `Estimated replacement spend ${money(cost)} / month at the same token volume and cache-hit assumption. Verify provider/model compatibility.`));
        addedLosslessUpgrade = true;
      }
    }

    if (spec.status === 'deprecated' && !addedLosslessUpgrade) {
      const when = spec.deprecated_at ? ` (${spec.deprecated_at})` : '';
      const badge = spec.deprecated_at ? `Deprecated · ${spec.deprecated_at}` : 'Deprecated';
      const dest = replacementId || 'a supported replacement model';
      tierOne.unshift(makeNoticeAction(
        `Migrate deprecated model · ${model}`,
        badge,
        `${model} is marked deprecated${when}. Migrate to ${dest} and verify behavior before the provider removes access.`,
      ));
    }

    const cachedRate = spec.supports_prompt_caching === true && Number.isFinite(spec.cached_input_per_1m) ? spec.cached_input_per_1m : spec.input_per_1m;
    const averageInput = safeNumber(elements.avgIn);
    const cacheMinimumMet = !Number.isFinite(spec.min_cache_tokens) || averageInput + CACHE_ELIGIBILITY_EPSILON >= spec.min_cache_tokens;
    if (spec.supports_prompt_caching === true && cachedRate < spec.input_per_1m && cacheRate < 0.5 && cacheMinimumMet) {
      const targetRate = 0.5;
      const targetCost = estimateMonthlyCost(spec, totalIn, totalOut, targetRate);
      if (targetCost !== null && baseline - targetCost > 0) {
        tierOne.push(makeAction(1, 'Increase prompt cache hit rate to 50%', baseline - targetCost, baseline,
          `Illustrative incremental saving against your current ${(cacheRate * 100).toFixed(0)}% hit rate. Assumes 50% of input tokens can use the listed cached-input rate.`));
      }
    }

    const discount = spec.batch_discount_pct;
    if (spec.supports_batch === true && Number.isFinite(discount) && discount > 0 && discount <= 100) {
      const savings = baseline * (discount / 100);
      tierOne.push(makeAction(1, `Batch API · ${discount}% listed discount`, savings, baseline,
        'Applies only to eligible asynchronous or non-interactive workloads; confirm current provider terms.'));
    }

    const tierTwo = (Array.isArray(spec.downgrade_candidates) ? spec.downgrade_candidates : [])
      .map((candidateId) => {
        const candidate = pack.models[candidateId];
        if (!candidate || !hasPrices(candidate)) return null;
        if (Number.isFinite(candidate.max_context_tokens) && safeNumber(elements.avgIn) > candidate.max_context_tokens) return null;
        if (spec.supports_tool_calling === true && candidate.supports_tool_calling !== true) return null;
        if (spec.supports_structured_outputs === true && candidate.supports_structured_outputs !== true) return null;
        const cost = estimateMonthlyCost(candidate, totalIn, totalOut, candidate.supports_prompt_caching === true ? cacheRate : 0);
        if (cost === null || baseline - cost <= 0) return null;
        return { id: candidateId, cost, savings: baseline - cost };
      })
      .filter(Boolean)
      .sort((a, b) => b.savings - a.savings)
      .map((candidate) => makeAction(2, `Candidate · ${candidate.id}`, candidate.savings, baseline,
        `Estimated spend ${money(candidate.cost)} / month. Test representative prompts and outputs for quality before switching.`));

    drawActionList(elements.tierOne, tierOne.filter(Boolean), 'No lower-risk savings rule with a positive estimate is available for this model and usage. Try another model or use ashline analyze to inspect real logs for retries and unattributed calls.');
    drawActionList(elements.tierTwo, tierTwo.filter(Boolean), 'No cheaper downgrade candidate is listed for this model.');
  }

  function drawActionList(container, cards, emptyMessage) {
    container.replaceChildren();
    if (!cards.length) {
      const empty = document.createElement('p');
      empty.className = 'empty-state';
      empty.textContent = emptyMessage;
      container.append(empty);
      return;
    }
    container.append(...cards);
  }

  function updateCalculator() {
    const model = elements.modelSelect.value;
    const spec = currentSpec();
    if (!spec || !hasPrices(spec)) return;
    const { totalIn, totalOut, cachePct } = getInputs();
    const cacheRate = cachePct / 100;
    const uncachedTokens = totalIn * (1 - cacheRate);
    const cachedTokens = totalIn * cacheRate;
    const cachedRate = spec.supports_prompt_caching === true && Number.isFinite(spec.cached_input_per_1m) ? spec.cached_input_per_1m : spec.input_per_1m;
    const uncachedCost = uncachedTokens * spec.input_per_1m / 1e6;
    const cachedCost = cachedTokens * cachedRate / 1e6;
    const outputCost = totalOut * spec.output_per_1m / 1e6;
    const baseline = estimateMonthlyCost(spec, totalIn, totalOut, cacheRate);

    text(elements.cacheValue, `${cachePct}%`);
    text(elements.totalIn, `${formatCompact(totalIn)} tokens`);
    text(elements.totalOut, `${formatCompact(totalOut)} tokens`);
    text(elements.baselineCost, money(baseline));
    text(elements.uncachedCost, money(uncachedCost));
    text(elements.cachedCost, money(cachedCost));
    text(elements.outputCost, money(outputCost));
    text(elements.currencyBadge, pack.currency || 'USD');
    text(elements.modelPriceHint, `Input ${money(spec.input_per_1m)} / 1M · Output ${money(spec.output_per_1m)} / 1M${spec.supports_prompt_caching === true && Number.isFinite(spec.cached_input_per_1m) ? ` · Cached ${money(spec.cached_input_per_1m)} / 1M` : ''}`);
    renderCapabilities(spec);
    renderProviderComparison(spec, model, getInputs(), baseline);
    renderActions(spec, model, totalIn, totalOut, cacheRate, baseline);
    syncUrl();
  }

  function syncUrl() {
    const url = new URL(window.location.href);
    const values = {
      model: elements.modelSelect.value,
      calls: String(safeNumber(elements.calls)),
      in: String(safeNumber(elements.avgIn)),
      out: String(safeNumber(elements.avgOut)),
      cache: String(Math.min(90, safeNumber(elements.cachePct))),
    };
    for (const [key, value] of Object.entries(values)) url.searchParams.set(key, value);
    window.history.replaceState(null, '', `${url.pathname}${url.search}${url.hash}`);
  }

  function restoreUrlState() {
    const params = new URLSearchParams(window.location.search);
    const model = params.get('model');
    if (model && pack.models[model]) {
      elements.providerFilter.value = 'all';
      elements.modelSearch.value = '';
      populateModelSelect(model);
    }
    const hasUsageParams = ['calls', 'in', 'out', 'cache'].some((key) => params.has(key));
    if (!model && !hasUsageParams) return;
    const numberParams = [['calls', elements.calls, 100000], ['in', elements.avgIn, 4000], ['out', elements.avgOut, 400], ['cache', elements.cachePct, 0]];
    for (const [key, element, fallback] of numberParams) {
      const raw = params.get(key);
      if (raw !== null && raw.trim() !== '' && Number.isFinite(Number(raw)) && Number(raw) >= 0) {
        element.value = String(Math.min(Math.floor(Number(raw)), key === 'cache' ? 90 : MAX_SAFE_TOKENS));
      } else if (raw !== null) {
        element.value = String(fallback);
      }
    }
  }

  function applyPreset(name) {
    const preset = presets[name];
    if (!preset) return;
    const model = preset.models.find((candidate) => pack.models[candidate]) || modelEntries[0]?.[0];
    if (!model) return;
    elements.providerFilter.value = 'all';
    elements.modelSearch.value = '';
    elements.calls.value = String(preset.calls);
    elements.avgIn.value = String(preset.avgIn);
    elements.avgOut.value = String(preset.avgOut);
    elements.cachePct.value = String(preset.cache);
    document.querySelectorAll('[data-preset]').forEach((button) => {
      const selected = button.dataset.preset === name;
      button.setAttribute('aria-pressed', String(selected));
    });
    populateModelSelect(model);
  }

  function renderPricingTable() {
    const provider = elements.tableProvider.value;
    const needle = elements.tableSearch.value.trim().toLowerCase();
    const sortBy = elements.tableSort.value;
    const modelFilter = elements.modelSearch.value.trim().toLowerCase();
    const rows = modelEntries.filter(([model, spec]) =>
      (provider === 'all' || spec.provider === provider) &&
      (!needle || `${model} ${spec.provider}`.toLowerCase().includes(needle)) &&
      (!modelFilter || `${model} ${spec.provider}`.toLowerCase().includes(modelFilter)) &&
      (!elements.filterCaching.checked || spec.supports_prompt_caching === true) &&
      (!elements.filterTools.checked || spec.supports_tool_calling === true) &&
      (!elements.filterStructured.checked || spec.supports_structured_outputs === true) &&
      (!elements.filterReasoning.checked || spec.supports_reasoning === true));
    rows.sort((a, b) => {
      let result = sortBy === 'name' ? a[0].localeCompare(b[0]) : (a[1][sortBy === 'output' ? 'output_per_1m' : 'input_per_1m'] - b[1][sortBy === 'output' ? 'output_per_1m' : 'input_per_1m']);
      if (!sortAscending) result *= -1;
      return result || a[0].localeCompare(b[0]);
    });
    elements.pricingRows.replaceChildren();
    renderPricingTableHeader();
    if (!rows.length) {
      const row = document.createElement('tr');
      const cell = document.createElement('td');
      cell.colSpan = 6;
      cell.className = 'empty-state';
      cell.textContent = 'No models match these filters.';
      row.append(cell);
      elements.pricingRows.append(row);
    } else {
      const fragment = document.createDocumentFragment();
      for (const [model, spec] of rows) {
        const row = document.createElement('tr');
        row.tabIndex = 0;
        row.dataset.model = model;
        const values = [
          [model, 'model-name'],
          [providerLabel(spec.provider), 'provider-name'],
          [money(spec.input_per_1m), ''],
          [Number.isFinite(spec.cached_input_per_1m) ? money(spec.cached_input_per_1m) : '—', ''],
          [money(spec.output_per_1m), ''],
        ];
        for (const [value, className] of values) {
          const cell = document.createElement('td');
          cell.textContent = value;
          if (className) cell.className = className;
          row.append(cell);
        }
        const capabilityCell = document.createElement('td');
        const badges = [];
        if (spec.supports_prompt_caching === true) badges.push(createBadge('Caching'));
        if (spec.supports_tool_calling === true) badges.push(createBadge('Tools'));
        if (spec.supports_structured_outputs === true) badges.push(createBadge('JSON Schema'));
        if (spec.supports_reasoning === true) badges.push(createBadge('Reasoning'));
        if (spec.status === 'deprecated') badges.push(createBadge('Deprecated', 'badge-warning'));
        capabilityCell.append(...badges);
        row.append(capabilityCell);
        fragment.append(row);
      }
      elements.pricingRows.append(fragment);
    }
    text(elements.tableCount, `Showing ${rows.length.toLocaleString()} of ${modelEntries.length.toLocaleString()} models · Prices per 1M tokens in ${pack.currency || 'USD'}.`);
  }

  function renderPricingTableHeader() {
    const thead = document.querySelector('.pricing-section .pricing-table thead');
    if (!thead) return;
    const headers = ['Model', 'Provider', 'Input / 1M', 'Cached input / 1M', 'Output / 1M', 'Capabilities'];
    thead.replaceChildren();
    const row = document.createElement('tr');
    headers.forEach((label) => {
      const cell = document.createElement('th');
      cell.scope = 'col';
      cell.textContent = label;
      row.append(cell);
    });
    thead.append(row);
  }

  function selectTableModel(model) {
    elements.providerFilter.value = 'all';
    elements.modelSearch.value = '';
    populateModelSelect(model);
    document.getElementById('calculatorForm').scrollIntoView({ behavior: 'smooth', block: 'start' });
  }

  async function copyText(value) {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(value);
      return;
    }
    const temporary = document.createElement('textarea');
    temporary.value = value;
    temporary.setAttribute('readonly', '');
    temporary.style.position = 'fixed';
    temporary.style.opacity = '0';
    document.body.append(temporary);
    temporary.select();
    const copied = document.execCommand('copy');
    temporary.remove();
    if (!copied) throw new Error('Clipboard access is unavailable');
  }

  async function copyShareLink() {
    syncUrl();
    try {
      await copyText(window.location.href);
      text(elements.copyStatus, 'Link copied');
    } catch {
      text(elements.copyStatus, 'Could not copy. Copy the URL from your address bar.');
    }
  }

  function bindEvents() {
    document.querySelectorAll('[data-preset]').forEach((button) => button.addEventListener('click', () => applyPreset(button.dataset.preset)));
    ['calls', 'avgIn', 'avgOut', 'cachePct'].forEach((id) => elements[id].addEventListener('input', updateCalculator));
    elements.providerFilter.addEventListener('change', () => populateModelSelect());
    elements.modelSearch.addEventListener('input', () => populateModelSelect());
    elements.modelSelect.addEventListener('change', updateCalculator);
    elements.copyShare.addEventListener('click', copyShareLink);
    elements.tableProvider.addEventListener('change', renderPricingTable);
    elements.tableSearch.addEventListener('input', renderPricingTable);
    elements.tableSort.addEventListener('change', renderPricingTable);
    ['filterCaching', 'filterTools', 'filterStructured', 'filterReasoning'].forEach((id) => {
      elements[id].addEventListener('change', renderPricingTable);
    });
    elements.sortDirection.addEventListener('click', () => {
      sortAscending = !sortAscending;
      text(elements.sortDirection, sortAscending ? 'Ascending ↑' : 'Descending ↓');
      elements.sortDirection.setAttribute('aria-label', sortAscending ? 'Toggle sort direction (ascending)' : 'Toggle sort direction (descending)');
      renderPricingTable();
    });
    elements.pricingRows.addEventListener('click', (event) => {
      const row = event.target.closest('tr[data-model]');
      if (row) selectTableModel(row.dataset.model);
    });
    elements.pricingRows.addEventListener('keydown', (event) => {
      if (event.key !== 'Enter' && event.key !== ' ') return;
      const row = event.target.closest('tr[data-model]');
      if (!row) return;
      event.preventDefault();
      selectTableModel(row.dataset.model);
    });
    document.querySelectorAll('[data-copy]').forEach((button) => button.addEventListener('click', async () => {
      const original = button.textContent;
      try {
        await copyText(button.dataset.copy);
        text(button, 'Copied');
        window.setTimeout(() => text(button, original), 1400);
      } catch {
        text(button, 'Copy failed');
        window.setTimeout(() => text(button, original), 1400);
      }
    }));
    elements.retryLoad.addEventListener('click', loadPack);
    elements.calculatorForm.addEventListener('submit', (event) => event.preventDefault());
  }

  async function loadPack() {
    elements.loadError.hidden = true;
    elements.modelSelect.disabled = true;
    text(elements.packMeta, 'Loading current model pricing…');
    try {
      const response = await fetch(DATA_URL, { cache: 'no-cache' });
      if (!response.ok) throw new Error(`Pricing pack returned HTTP ${response.status}`);
      const data = await response.json();
      if (!data || data.schema_version !== '1' || !data.models || typeof data.models !== 'object') throw new Error('Pricing pack has an unsupported shape');
      pack = data;
      modelEntries = Object.entries(pack.models)
        .filter(([, spec]) => spec && typeof spec.provider === 'string' && hasPrices(spec))
        .sort(([a], [b]) => a.localeCompare(b));
      if (!modelEntries.length) throw new Error('Pricing pack has no priced models');
      populateProviderFilters();
      const params = new URLSearchParams(window.location.search);
      const requestedModel = params.get('model');
      if (requestedModel && pack.models[requestedModel]) {
        populateModelSelect(requestedModel);
        restoreUrlState();
        updateCalculator();
      } else {
        applyPreset('support');
      }
      renderPricingTable();
      const generated = pack.generated_at ? new Date(pack.generated_at) : null;
      const updated = generated && !Number.isNaN(generated.getTime()) ? generated.toLocaleString() : 'date unavailable';
      text(elements.packMeta, `Pricing pack ${pack.pack_version || 'unknown'} · ${modelEntries.length} models · Updated ${updated} · ${pack.currency || 'USD'}`);
      elements.loadError.hidden = true;
    } catch (error) {
      console.error('Unable to initialize Ashline model calculator:', error);
      if (pack) {
        elements.loadError.hidden = true;
        text(elements.packMeta, 'Pricing loaded, but the calculator could not be initialized. See the browser console for details.');
        return;
      }
      console.error('Unable to load Ashline model pricing:', error);
      elements.loadError.hidden = false;
      text(elements.packMeta, 'Pricing data unavailable');
      drawActionList(elements.tierOne, [], 'Pricing data is unavailable.');
      drawActionList(elements.tierTwo, [], 'Pricing data is unavailable.');
      elements.modelSelect.disabled = true;
    }
  }

  function start() {
    try {
      initElements();
      bindEvents();
      loadPack();
    } catch (error) {
      console.error('Unable to initialize Ashline calculator:', error);
    }
  }

  if (typeof module !== 'undefined' && module.exports && typeof process !== 'undefined' && process.env.ASHLINE_MODELS_TEST === '1') {
    module.exports = {
      estimateMonthlyCost,
      canonicalModelId,
      entryCanonicalId,
      renderProviderComparison,
      renderCapabilities,
      renderPricingTable,
      start,
      initElements,
      updateCalculator,
      setTestData(data) {
        pack = data;
        modelEntries = Object.entries(data.models).filter(([, spec]) => spec && typeof spec.provider === 'string' && hasPrices(spec));
      },
    };
  }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', start, { once: true });
  else start();
})();
